package controller

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"time"

	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/types"
)

const (
	// vppMinFullCapacitySOC is the minimum state of charge (99.0%) considered approximately full
	// when entering the VPP lead-time preparation window. If the battery enters this window below
	// 99.0% SOC, ESS firmware takes autonomous control to execute an emergency grid top-up to 100%
	// regardless of tariff rates. Standby is withheld below this threshold so the planner reflects
	// actual hardware dispatch rather than proposing unrealistic idle trajectories during expensive rates.
	vppMinFullCapacitySOC = 99.0

	// chargeCompletionBufferDuration (20 minutes, or 1 standard 20-minute interval) is the maximum
	// wait duration allowed before starting an emergency reserve deficit recharge.
	//
	// WARNING: This duration must never exceed 1-2 planning periods (and at 1 period / 20 minutes,
	// computeInitialDeficitWait only needs to inspect lastAction). Because RateRudder only persists the
	// most recent action (typically ~20 minutes ago), setting chargeCompletionBufferDuration to 3+ periods
	// (e.g. 60 minutes) would mean each new plan only sees 20 minutes of prior wait from lastAction and
	// allows delaying another 20-40 minutes—perpetually rolling the delay forward every poll and never
	// charging the battery. Keeping this at 20 minutes also ensures a user-configured 1-hour reserve window
	// is not unexpectedly delayed by 40 minutes before charging begins.
	chargeCompletionBufferDuration = 20 * time.Minute

	// planScoreTieEpsilon ($1e-6) is the floating-point tie-breaker tolerance when comparing
	// total horizon plan scores across candidate modes, allowing sub-mill-dollar holding and
	// survival buffer penalties (~$1e-4) to steer timing while breaking true floating-point ties deterministically.
	planScoreTieEpsilon = 1e-6

	// step0LoadToStandbyHysteresisDollars ($0.0025, or 0.25¢) is the minimum total-horizon score
	// improvement required to flip step 0 from BatteryModeLoad to BatteryModeStandby when continuing
	// Load is both allowed and valid. Requiring a small positive margin to leave self-consumption
	// prevents 20-minute Load <-> Standby flapping on razor's-edge NEM 2.0 or narrow-spread tariffs
	// (and tiny cloud-dip blips) without ever trapping a site in Standby when Load is better.
	step0LoadToStandbyHysteresisDollars = 0.0025

	// solarExportReserveMarginPct is the minimum SOC margin (in % SOC) required above the reserve floor
	// to initiate or sustain direct solar export (BatteryModeLoad + SolarModeExport). Because direct solar
	// export routes all solar to the grid while the battery covers household load, requiring a 5% buffer
	// prevents entering solar export when only 1–2% above reserve and immediately hitting the reserve floor.
	solarExportReserveMarginPct = 5.0

	// reserveDeficitChargeTolerancePct is the SOC tolerance (1.05% SOC) below interval.minSOC required
	// before triggering emergency reserve grid top-ups and hard deficit trajectory pruning for planned
	// reserve step-ups or active discharging. Allowing 1.05% tolerance prevents 1% BMS quantization
	// drift from triggering nuisance grid top-ups while preventing the optimizer from intentionally
	// draining below a downstream period's reserve floor.
	reserveDeficitChargeTolerancePct = 1.05

	// initialReserveDriftTolerancePct is the SOC tolerance (5.05% SOC) below step 0's minSOC tolerated
	// when the battery is already resting below its current reserve at the start of planning (e.g.
	// overnight standby tare or Powerwall firmware hysteresis drifting 1–3% below reserve). This avoids
	// forcing ineffective nuisance grid top-ups for small resting drift while still promptly triggering
	// active recovery once drift exceeds 5.05% (e.g. < 14.95% on a 20% reserve).
	initialReserveDriftTolerancePct = 5.05

	// almostFullSOC is the SOC threshold (98.0%) at or above which a battery is considered nearly full
	// for initiating a new grid charge, pruning redundant Standby holds, and detecting full solar refills.
	almostFullSOC = 98.0

	// dominatedPeriodPriceGapDollars is the minimum price difference ($/kWh) required to flag a
	// HoldThenCheaperExport or ExportThenCostlierHold sequence as dominated.
	dominatedPeriodPriceGapDollars = 0.005

	// targetTimelineBlocks is the target maximum number of timeline blocks after adaptive price-band merging
	// on a standard ~24-hour dynamic hourly tariff horizon (such as ComEd or Ameren).
	targetTimelineBlocks = 10

	// targetTimelineBlocksExtendedHorizon is the target maximum number of timeline blocks when
	// selectPlanningHorizonEnd extends the planning horizon past 26 hours (up to 34 hours) to include
	// the full Day 2 peak window and trailing off-peak valley. Allocating 2 extra blocks for those
	// appended Day 2 regimes prevents the greedy price-band merger from coalescing distinct Day 1
	// blocks just to fit the extended tail into the 24-hour block budget.
	targetTimelineBlocksExtendedHorizon = 12

	// maxPriceBandMergeDollars ($0.06/kWh) is the maximum rate difference allowed when merging adjacent
	// blocks toward targetTimelineBlocks. Blocks separated by more than $0.06/kWh are never merged so that
	// true wholesale price spikes remain isolated from adjacent off-peak or shoulder hours.
	maxPriceBandMergeDollars = 0.06
)

// timelineBlock represents a contiguous segment of timeline periods that share
// compatible tariff rates and operational constraints (same reserve floor, VPP state, and solar window).
type timelineBlock struct {
	startIdx             int     // Inclusive start interval index in timeline
	endIdx               int     // Inclusive end interval index in timeline
	durationHours        float64 // Total duration across [startIdx..endIdx] in hours
	minSOC               float64 // Active reserve floor (%) across this block
	avgImportRate        float64 // Duration-weighted average import rate ($/kWh)
	minImportRate        float64 // Lowest period import rate ($/kWh) inside the block
	maxImportRate        float64 // Highest period import rate ($/kWh) inside the block
	maxExportRate        float64 // Highest period solar export / generation credit rate ($/kWh) inside the block
	minExportRate        float64 // Lowest period solar export / generation credit rate ($/kWh) inside the block
	maxBatteryExportRate float64 // Highest period battery export rate ($/kWh) inside the block
	minBatteryExportRate float64 // Lowest period battery export rate ($/kWh) inside the block
	netSolarKWH          float64 // Total (solarKWH - loadKWH) across the block
	buyAllSellAll        bool    // True if prices in this block use Buy-All / Sell-All dual metering
	isLowestPrice        bool    // True if this block contains the horizon-wide minimum import rate
	isHighestPrice       bool    // True if this block contains the horizon-wide maximum import rate (when spread is material)
}

type blockActionType int

const (
	blockActionLoad blockActionType = iota
	blockActionStandby
	blockActionDirectSolarExport
	blockActionCharge
	blockActionExport
)

func (t blockActionType) String() string {
	switch t {
	case blockActionLoad:
		return "Load"
	case blockActionStandby:
		return "Standby"
	case blockActionDirectSolarExport:
		return "DirectSolarExport"
	case blockActionCharge:
		return "Charge"
	case blockActionExport:
		return "Export"
	default:
		return "Unknown"
	}
}

// blockActionChoice specifies the canonical dispatch strategy for a single timelineBlock.
// Rather than branching at every 20-minute interval, each timelineBlock selects one canonical choice
// and expandBlockAction places any charging or exporting into a single contiguous sub-window.
type blockActionChoice struct {
	actionType           blockActionType
	targetSOC            float64 // Target ceiling SOC for blockActionCharge, ending floor SOC for blockActionExport / blockActionDirectSolarExport, or discharge-to-Standby floor SOC for blockActionStandby
	useSolarExportPrefix bool    // For blockActionExport: if true, run DirectSolarExport before the battery export tail
}

func sameBlockChoice(a, b blockActionChoice) bool {
	return a.actionType == b.actionType &&
		math.Abs(a.targetSOC-b.targetSOC) < planScoreTieEpsilon &&
		a.useSolarExportPrefix == b.useSolarExportPrefix
}

// isReserveRecoveryCharge reports whether c is a grid-charge choice targeting only
// the block's active reserve floor rather than a higher discretionary SOC target.
func (c blockActionChoice) isReserveRecoveryCharge(blockMinSOC float64) bool {
	return c.actionType == blockActionCharge && c.targetSOC <= blockMinSOC+socTargetTolerancePct
}

// canUpgradeToReserveRecovery reports whether c is eligible to be upgraded to a
// reserve-recovery charge when an unrecovered reserve deficit occurs inside the block.
func (c blockActionChoice) canUpgradeToReserveRecovery() bool {
	return c.actionType == blockActionLoad
}

// getHardOverride checks whether a specific interval is governed by a non-negotiable operational
// override (grid outage, active VPP event, mandatory 2-hour VPP firmware lock, step-0 active EV
// charging standby, or negative/free electricity import rate).
// Both buildTimelineBlocks (via hasHardSplit) and expandBlockAction call this function as the single
// source of truth so that every hard override boundary splits adjacent intervals into separate blocks.
func getHardOverride(
	stepIdx int,
	choice blockActionChoice,
	startState planState,
	timeline []planInterval,
	vppEvents []vppAnchor,
	settings types.Settings,
	currentStatus types.SystemStatus,
	defaultSolarMode types.SolarMode,
	history []types.EnergyStats,
) (actionCandidate, bool) {
	it := timeline[stepIdx]
	if currentStatus.GridUnavailable {
		return actionCandidate{
			batteryMode: types.BatteryModeLoad,
			solarMode:   defaultSolarMode,
			reason:      types.ActionReasonGridUnavailable,
			description: "Grid unavailable. Discharging battery to power home backup circuits.",
		}, true
	}
	// Active VPP event or mandatory 2-hour firmware preparation window
	for _, vpp := range vppEvents {
		if !it.startTime.Before(vpp.eventStart) && it.startTime.Before(vpp.eventEnd) {
			targetSOC := vpp.vppSoc
			if !vpp.mandatory {
				targetSOC = it.minSOC
			}
			if startState.soc <= targetSOC {
				desc := "VPP Target SOC reached. Preserving reserve in standby."
				if vpp.mandatory {
					desc = "Mandatory VPP Target SOC reached. Preserving reserve in standby."
				}
				return actionCandidate{
					batteryMode:        types.BatteryModeStandby,
					solarMode:          defaultSolarMode,
					reason:             types.ActionReasonVPPActive,
					description:        desc,
					overrideReserveSOC: targetSOC,
				}, true
			}
			batMode := types.BatteryModeLoad
			if (settings.ManageTOUSchedules && settings.GridExportBatteries) || vpp.price > 0 {
				batMode = types.BatteryModeExport
			}
			return actionCandidate{
				batteryMode:        batMode,
				solarMode:          defaultSolarMode,
				reason:             types.ActionReasonVPPActive,
				description:        "VPP Event Active.",
				targetSOC:          targetSOC,
				overrideReserveSOC: targetSOC,
			}, true
		}
		if vpp.mandatory {
			takeover := vpp.eventStart.Add(-vppStandbyLeadTime)
			if !it.startTime.Before(takeover) && it.startTime.Before(vpp.eventStart) {
				if startState.soc < vppMinFullCapacitySOC && settings.GridChargeBatteries && !currentStatus.BatteryChargingDisabled {
					return actionCandidate{
						batteryMode: types.BatteryModeChargeAny,
						solarMode:   defaultSolarMode,
						reason:      types.ActionReasonVPPPrep,
						description: "VPP Prep emergency top-up.",
						targetSOC:   100,
					}, true
				}
				return actionCandidate{
					batteryMode: types.BatteryModeStandby,
					solarMode:   defaultSolarMode,
					reason:      types.ActionReasonVPPPrep,
					description: "VPP Standby Lock.",
				}, true
			}
		}
	}
	// Step 0 active EV charging: lock into Standby when the block would otherwise discharge
	// (Load / DirectSolarExport) or sit in normal Standby, so the home battery does not dump
	// into the EV. Allow blockActionCharge and blockActionExport to bypass EV standby when the
	// planner must start charging or exporting immediately at step 0 (e.g. when a full hour of
	// charging is required before an upcoming rate increase).
	if stepIdx == 0 && choice.actionType != blockActionCharge && choice.actionType != blockActionExport && IsEVStandbyEligible(settings, timeline[0].startTime) {
		isEV := false
		if timeline[0].hasStepZeroEVEval {
			isEV = timeline[0].stepZeroEVActive
		} else {
			isEV, _ = DetectEVCharging(context.Background(), currentStatus.HomeKW, history, settings)
		}
		if isEV {
			return actionCandidate{
				batteryMode: types.BatteryModeStandby,
				solarMode:   defaultSolarMode,
				reason:      types.ActionReasonEVChargingStandby,
				description: "EV Charging Active. Standby to protect battery.",
			}, true
		}
	}
	// Negative or free import price (<= $0.00/kWh)
	if it.importRate <= 0.0 {
		return actionCandidate{
			batteryMode: types.BatteryModeChargeAny,
			solarMode:   defaultSolarMode,
			reason:      types.ActionReasonAlwaysChargeBelowThreshold,
			description: "Price below threshold. Charging battery from grid.",
			targetSOC:   100,
		}, true
	}
	return actionCandidate{}, false
}

// buildTimelineBlocks segments the 20-minute planning timeline into ~6-10 contiguous timeline blocks
// separated by hard operational boundaries (VPP, active EV, reserve step-up/down, negative price)
// and groups similar tariff intervals within a configurable price band.
func buildTimelineBlocks(
	ctx context.Context,
	timeline []planInterval,
	vppEvents []vppAnchor,
	settings types.Settings,
	currentStatus types.SystemStatus,
	history []types.EnergyStats,
) []timelineBlock {
	if len(timeline) == 0 {
		return nil
	}
	if !timeline[0].hasStepZeroEVEval && IsEVStandbyEligible(settings, timeline[0].startTime) {
		isEV, _ := DetectEVCharging(ctx, currentStatus.HomeKW, history, settings)
		timeline[0].hasStepZeroEVEval = true
		timeline[0].stepZeroEVActive = isEV
	}

	// 1. Identify hard override / boundary changes between adjacent intervals that must never be merged.
	// Calling getHardOverride on i and i+1 guarantees that every hard override window (VPP prep, VPP active,
	// step-0 EV standby, negative/free import rate) starts and ends on a block boundary.
	//
	// Why hardcoding blockActionLoad and soc=100 is safe here:
	//   - blockActionLoad: In getHardOverride, choice.actionType is only inspected at stepIdx == 0
	//     to allow blockActionCharge and blockActionExport to bypass EV standby. Probing with blockActionLoad
	//     ensures that when EV charging is active right now, getHardOverride(0) returns EVChargingStandby while
	//     getHardOverride(1) does not, splitting step 0 into its own 1-interval block (startIdx: 0, endIdx: 0,
	//     since startIdx and endIdx are both inclusive). That way, if the solver picks Load/Standby on block 0,
	//     only interval 0 is locked into EV standby while interval 1+ can resume normal Load; and if the solver
	//     picks Charge/Export on block 0, expandBlockAction passes the real choice so interval 0 can still charge/export.
	//   - soc=100: In getHardOverride, startState.soc only affects whether a VPP prep interval
	//     returns ChargeAny vs Standby (both with ActionReasonVPPPrep) and whether a VPP active interval returns
	//     Export/Load vs Standby (both with ActionReasonVPPActive and overrideReserveSOC = targetSOC). Using a
	//     fixed probe SOC detects every VPP window entry/exit boundary (via reason and overrideReserveSOC changes)
	//     without needing the simulated trajectory SOC upfront, while expandBlockAction advances simState step-by-step
	//     within the override block to handle mid-window SOC transitions.
	hardSplitReason := func(i int) string {
		if i+1 >= len(timeline) {
			return "endOfTimeline"
		}

		// Reserve floor step-up or step-down
		if math.Abs(timeline[i].minSOC-timeline[i+1].minSOC) > socTargetTolerancePct {
			return fmt.Sprintf("minSOC(%.0f->%.0f)", timeline[i].minSOC, timeline[i+1].minSOC)
		}

		probeChoice := blockActionChoice{actionType: blockActionLoad}
		probeState := planState{soc: 100.0}
		ovA, okA := getHardOverride(i, probeChoice, probeState, timeline, vppEvents, settings, currentStatus, types.SolarModeAny, history)
		ovB, okB := getHardOverride(i+1, probeChoice, probeState, timeline, vppEvents, settings, currentStatus, types.SolarModeAny, history)
		if okA != okB || ovA.batteryMode != ovB.batteryMode || ovA.reason != ovB.reason || ovA.overrideReserveSOC != ovB.overrideReserveSOC {
			tagA := "none"
			if okA {
				tagA = string(ovA.reason)
			}
			tagB := "none"
			if okB {
				tagB = string(ovB.reason)
			}
			return fmt.Sprintf("override(%s->%s)", tagA, tagB)
		}
		return ""
	}
	hasHardSplit := func(i int) bool {
		return hardSplitReason(i) != ""
	}

	// 2. Initial grouping by identical prices (within $0.001/kWh) and hard splits.
	// On flat or standard 2/3-tier TOU tariffs, this naturally yields 4-8 exact blocks with zero price loss.
	type initialBlock struct {
		startIdx int
		endIdx   int
	}
	var initBlocks []initialBlock
	start := 0
	for i := range timeline {
		split := hasHardSplit(i)
		if !split && i+1 < len(timeline) {
			samePrice := isSamePrice(timeline[i].importRate, timeline[i].exportRate, timeline[i+1].importRate, timeline[i+1].exportRate) &&
				math.Abs(timeline[i].batteryExportRate-timeline[i+1].batteryExportRate) <= priceEpsilonForEquality &&
				timeline[i].price.BuyAllSellAll == timeline[i+1].price.BuyAllSellAll
			if !samePrice {
				split = true
			}
		}
		if split || i == len(timeline)-1 {
			initBlocks = append(initBlocks, initialBlock{startIdx: start, endIdx: i})
			start = i + 1
		}
	}

	// 3. Adaptive merging for hourly dynamic tariffs (e.g. ComEd / Ameren).
	computeBlockStats := func(ib initialBlock) timelineBlock {
		var durHrs, impWeighted, netSolar float64
		minImp := math.MaxFloat64
		maxImp := -math.MaxFloat64
		minExp := math.MaxFloat64
		maxExp := -math.MaxFloat64
		minBatExp := math.MaxFloat64
		maxBatExp := -math.MaxFloat64
		for k := ib.startIdx; k <= ib.endIdx; k++ {
			d := timeline[k].durationHours
			durHrs += d
			impWeighted += timeline[k].importRate * d
			netSolar += timeline[k].solarKWH - timeline[k].loadKWH
			if timeline[k].importRate < minImp {
				minImp = timeline[k].importRate
			}
			if timeline[k].importRate > maxImp {
				maxImp = timeline[k].importRate
			}
			if timeline[k].exportRate < minExp {
				minExp = timeline[k].exportRate
			}
			if timeline[k].exportRate > maxExp {
				maxExp = timeline[k].exportRate
			}
			batExp := timeline[k].batteryExportRate
			if batExp < minBatExp {
				minBatExp = batExp
			}
			if batExp > maxBatExp {
				maxBatExp = batExp
			}
		}
		avgImp := minImp
		if durHrs > 0 {
			avgImp = impWeighted / durHrs
		}
		return timelineBlock{
			startIdx:             ib.startIdx,
			endIdx:               ib.endIdx,
			durationHours:        durHrs,
			minSOC:               timeline[ib.startIdx].minSOC,
			avgImportRate:        avgImp,
			minImportRate:        minImp,
			maxImportRate:        maxImp,
			minExportRate:        minExp,
			maxExportRate:        maxExp,
			minBatteryExportRate: minBatExp,
			maxBatteryExportRate: maxBatExp,
			netSolarKWH:          netSolar,
			buyAllSellAll:        timeline[ib.startIdx].price.BuyAllSellAll,
		}
	}

	blocks := make([]timelineBlock, len(initBlocks))
	for idx, ib := range initBlocks {
		blocks[idx] = computeBlockStats(ib)
	}

	// When selectPlanningHorizonEnd extends the timeline past 26 hours to capture a Day 2 peak window
	// and its post-peak off-peak valley, allow targetTimelineBlocksExtendedHorizon (12) blocks so the
	// extra Day 2 peak + valley regimes at the tail do not force the merger to collapse Day 1 blocks.
	totalTimelineHours := timeline[len(timeline)-1].endTime.Sub(timeline[0].startTime).Hours()
	effectiveTargetBlocks := targetTimelineBlocks
	if totalTimelineHours > 26.0 {
		effectiveTargetBlocks = targetTimelineBlocksExtendedHorizon
	}

	// Repeatedly merge adjacent compatible blocks with the smallest price gap until effectiveTargetBlocks is reached,
	// stopping early if the smallest gap exceeds maxPriceBandMergeDollars.
	initBlocksCount := len(initBlocks)
	numPriceMerged := 0
	maxPriceDiffMerged := 0.0
	for len(blocks) > effectiveTargetBlocks {
		bestPair := -1
		minDiff := math.MaxFloat64
		for k := 0; k < len(blocks)-1; k++ {
			if hasHardSplit(blocks[k].endIdx) || blocks[k].buyAllSellAll != blocks[k+1].buyAllSellAll {
				continue
			}
			diff := max(
				math.Abs(blocks[k].avgImportRate-blocks[k+1].avgImportRate),
				max(
					math.Abs(blocks[k].maxExportRate-blocks[k+1].maxExportRate),
					math.Abs(blocks[k].maxBatteryExportRate-blocks[k+1].maxBatteryExportRate),
				),
			)
			if diff < minDiff {
				minDiff = diff
				bestPair = k
			}
		}
		if bestPair == -1 || minDiff > maxPriceBandMergeDollars {
			break // No further safe merges possible
		}
		numPriceMerged++
		if minDiff > maxPriceDiffMerged {
			maxPriceDiffMerged = minDiff
		}
		merged := initialBlock{startIdx: blocks[bestPair].startIdx, endIdx: blocks[bestPair+1].endIdx}
		blocks[bestPair] = computeBlockStats(merged)
		blocks = append(blocks[:bestPair+1], blocks[bestPair+2:]...)
	}

	// Second pass for long non-peak blocks: when the block count is below targetTimelineBlocks, split long
	// off-peak/shoulder blocks around the daytime solar window (into at most pre-solar, midday solar, and
	// post-solar segments) so multi-hour TOU off-peak blocks (e.g. a 12h daytime Off-Peak or 18h overnight-to-afternoon
	// Off-Peak) and flat-rate horizons can switch modes when solar starts or ends. Peak blocks (isHighestPrice)
	// are not split here because expandBlockAction already manages intra-block transitions (banking solar ->
	// DirectSolarExport -> end-of-peak battery Export) while keeping a unified TOU schedule period across sunset.
	globalMinImport, globalMaxImport := calculateTimelinePriceRange(timeline)
	minSpread := minDeficitPriceSpread(settings)
	numSplitBlocks := 0
	splitOnFirstSun := 0
	splitOnFirstNetSun := 0
	splitOnLastSun := 0
	splitOnLastNetSun := 0
	splitInHalf := 0
	if len(blocks) < targetTimelineBlocks && totalTimelineHours >= 12.0 {
		flatHorizon := len(blocks) <= 2
		var splitBlocks []timelineBlock
		for idx, b := range blocks {
			remainingBlocks := len(blocks) - idx - 1
			isPeakBlock := globalMaxImport-globalMinImport >= priceMaterialityThresholdDollars && b.maxImportRate >= globalMaxImport-priceMaterialityThresholdDollars
			if len(splitBlocks)+1+remainingBlocks >= targetTimelineBlocks || b.durationHours < 5.0 || isPeakBlock {
				splitBlocks = append(splitBlocks, b)
				continue
			}
			firstSun, lastSun := -1, -1
			firstNetSun, lastNetSun := -1, -1
			for k := b.startIdx; k <= b.endIdx; k++ {
				if timeline[k].solarKWH >= minSignificantSolarKW*timeline[k].durationHours {
					if firstSun == -1 {
						firstSun = k
					}
					lastSun = k
				}
				if timeline[k].solarKWH > timeline[k].loadKWH+minSignificantSolarKW*timeline[k].durationHours {
					if firstNetSun == -1 {
						firstNetSun = k
					}
					lastNetSun = k
				}
			}
			if firstSun != -1 && (b.durationHours >= 8.0 || firstNetSun != -1) {
				// Start the solar block directly at firstSun (without backward padding) so the dark morning hour
				// before sunrise stays in the pre-solar block (e.g. holding in Standby or finishing an overnight
				// charge) rather than being forced into the daytime block's Load/DirectSolarExport mode while dark.
				// We do pad the end by 1 hour after lastSun because continuing Load or SolarModeExport for an extra
				// hour after sunset has identical physics when solarKWH is zero and avoids an unnecessary dusk split.
				solarStart := firstSun
				padEnd := lastSun
				var postDur float64
				for padEnd < b.endIdx && postDur+timeline[padEnd+1].durationHours <= 1.0+1e-6 {
					padEnd++
					postDur += timeline[padEnd].durationHours
				}
				// If a daytime TOU block starts/ends near sunrise/sunset so the solar window
				// reaches the block boundary, fall back to splitting where net solar (solarKWH > loadKWH)
				// starts or ends when the dark/net-load tail is at least 1 hour long.
				usedFirstNetSun := false
				if solarStart == b.startIdx && firstNetSun > b.startIdx {
					var netPreDur float64
					for k := b.startIdx; k < firstNetSun; k++ {
						netPreDur += timeline[k].durationHours
					}
					if netPreDur >= 1.0-1e-6 {
						solarStart = firstNetSun
						usedFirstNetSun = true
					}
				}
				usedLastNetSun := false
				if padEnd == b.endIdx && lastNetSun != -1 && lastNetSun < b.endIdx {
					var netPostDur float64
					for k := lastNetSun + 1; k <= b.endIdx; k++ {
						netPostDur += timeline[k].durationHours
					}
					if netPostDur >= 1.0-1e-6 {
						padEnd = lastNetSun
						usedLastNetSun = true
					}
				}
				if solarStart > b.startIdx || padEnd < b.endIdx {
					numSplitBlocks++
				}
				if solarStart > b.startIdx {
					if usedFirstNetSun {
						splitOnFirstNetSun++
					} else {
						splitOnFirstSun++
					}
					splitBlocks = append(splitBlocks, computeBlockStats(initialBlock{startIdx: b.startIdx, endIdx: solarStart - 1}))
				}
				splitBlocks = append(splitBlocks, computeBlockStats(initialBlock{startIdx: solarStart, endIdx: padEnd}))
				if padEnd < b.endIdx {
					if usedLastNetSun {
						splitOnLastNetSun++
					} else {
						splitOnLastSun++
					}
					splitBlocks = append(splitBlocks, computeBlockStats(initialBlock{startIdx: padEnd + 1, endIdx: b.endIdx}))
				}
			} else if flatHorizon && b.durationHours >= 12.0 {
				// No significant solar in this long flat-rate block: split off the initial ~2h window
				// (so any step-0 reserve recovery does not span the whole day) and split the remainder in half.
				firstCut := b.startIdx
				dur := timeline[firstCut].durationHours
				for firstCut+1 < b.endIdx-2 && dur+timeline[firstCut+1].durationHours <= 2.0+1e-6 {
					firstCut++
					dur += timeline[firstCut].durationHours
				}
				midCut := (firstCut + 1 + b.endIdx) / 2
				splitBlocks = append(splitBlocks, computeBlockStats(initialBlock{startIdx: b.startIdx, endIdx: firstCut}))
				if midCut > firstCut && midCut < b.endIdx {
					numSplitBlocks++
					splitInHalf++
					splitBlocks = append(splitBlocks, computeBlockStats(initialBlock{startIdx: firstCut + 1, endIdx: midCut}))
					splitBlocks = append(splitBlocks, computeBlockStats(initialBlock{startIdx: midCut + 1, endIdx: b.endIdx}))
				} else if firstCut < b.endIdx {
					numSplitBlocks++
					splitInHalf++
					splitBlocks = append(splitBlocks, computeBlockStats(initialBlock{startIdx: firstCut + 1, endIdx: b.endIdx}))
				}
			} else {
				splitBlocks = append(splitBlocks, b)
			}
		}
		blocks = splitBlocks
	}

	finalBlocksCount := len(blocks)
	logAttrs := []any{
		slog.Int("initBlocksCount", initBlocksCount),
		slog.Float64("totalTimelineHours", totalTimelineHours),
		slog.Int("numPriceMerged", numPriceMerged),
		slog.Float64("maxPriceDiffMerged", maxPriceDiffMerged),
		slog.Int("numSplitBlocks", numSplitBlocks),
		slog.Int("splitOnFirstSun", splitOnFirstSun),
		slog.Int("splitOnFirstNetSun", splitOnFirstNetSun),
		slog.Int("splitOnLastSun", splitOnLastSun),
		slog.Int("splitOnLastNetSun", splitOnLastNetSun),
		slog.Int("splitInHalf", splitInHalf),
		slog.Int("finalBlocksCount", finalBlocksCount),
		slog.Int("targetBlocks", targetTimelineBlocks),
		slog.Int("effectiveTargetBlocks", effectiveTargetBlocks),
	}
	if len(blocks) > targetTimelineBlocks {
		splitCauses := make([]string, 0, len(blocks)-1)
		for k := 0; k < len(blocks)-1; k++ {
			endIdx := blocks[k].endIdx
			cause := hardSplitReason(endIdx)
			if cause == "" {
				diff := max(
					math.Abs(blocks[k].avgImportRate-blocks[k+1].avgImportRate),
					max(
						math.Abs(blocks[k].maxExportRate-blocks[k+1].maxExportRate),
						math.Abs(blocks[k].maxBatteryExportRate-blocks[k+1].maxBatteryExportRate),
					),
				)
				cause = fmt.Sprintf("priceGap($%.3f)", diff)
			}
			splitCauses = append(splitCauses, fmt.Sprintf("b%d->b%d(idx=%d,%s):%s",
				k, k+1, endIdx, timeline[endIdx].endTime.Format("15:04"), cause))
		}
		log.Ctx(ctx).DebugContext(ctx, "timeline blocks exceeded target count",
			append(logAttrs,
				slog.Int("blockCount", len(blocks)),
				slog.Any("splitCauses", splitCauses),
			)...,
		)
	} else {
		log.Ctx(ctx).DebugContext(ctx, "timeline blocks built", logAttrs...)
	}

	// 4. Global price extrema tagging for block-level pre-filtering (isBlockActionAllowed).
	for idx := range blocks {
		if blocks[idx].minImportRate <= globalMinImport+priceEpsilonForEquality {
			blocks[idx].isLowestPrice = true
		}
		if globalMaxImport-globalMinImport >= minSpread && blocks[idx].maxImportRate >= globalMaxImport-priceMaterialityThresholdDollars {
			blocks[idx].isHighestPrice = true
		}
	}

	return blocks
}

// solarExportOrLoadCandForStep returns DirectSolarExport (BatteryModeLoad + SolarModeExport) for
// intervals at or after solarExportStartIdx when hasSolarExport is true, and normal self-consumption
// (BatteryModeLoad + defaultSolarMode) otherwise. Keeping SolarModeExport through the
// remainder of the block after solarExportStartIdx avoids an unnecessary hardware TOU schedule split at sunset
// (when solarKWH is zero and stepPhysics is identical between SolarModeExport and SolarModeAny).
func solarExportOrLoadCandForStep(
	step int,
	solarExportStartIdx int,
	hasSolarExport bool,
	defaultSolarMode types.SolarMode,
) actionCandidate {
	if hasSolarExport && step >= solarExportStartIdx {
		return actionCandidate{
			batteryMode: types.BatteryModeLoad,
			solarMode:   types.SolarModeExport,
		}
	}
	return actionCandidate{
		batteryMode: types.BatteryModeLoad,
		solarMode:   defaultSolarMode,
	}
}

// findSolarExportStartIdx finds the earliest interval index s in [block.startIdx .. block.endIdx]
// where a block can transition from normal self-consumption (BatteryModeLoad + defaultSolarMode, which
// allows surplus rooftop solar to charge the battery) into DirectSolarExport (BatteryModeLoad + SolarModeExport,
// where the battery covers home load and 100% of solar exports to the grid).
// Returns (s, true) if a viable start index is found, or (0, false) if DirectSolarExport cannot be sustained.
//
// Why this is done inside expandBlockAction rather than splitting blocks in the outer solver:
// Just as blockActionCharge splits a block into (Standby -> ChargeAny) and blockActionExport splits a block
// into (Load -> Export), finding the transition index s here allows a single peak block (e.g. 1 PM - 8 PM)
// that starts with insufficient battery SOC to first bank rooftop solar in BatteryModeLoad for a few intervals
// and then automatically switch to DirectSolarExport once enough energy is stored to survive the remainder of
// the block plus requiredEndSOC—without needing to recursively split and re-merge timelineBlock structs in
// critiqueBlockPlan or duplicate logic between blockActionDirectSolarExport and blockActionExport.
func findSolarExportStartIdx(
	block timelineBlock,
	startState planState,
	timeline []planInterval,
	settings types.Settings,
	defaultSolarMode types.SolarMode,
	requiredEndSOC float64,
	effRT float64,
	lastAction *types.Action,
) (int, bool) {
	if !settings.ManageTOUSchedules || !settings.GridExportSolar || block.maxExportRate <= 0 {
		return 0, false
	}

	targetEndSOC := max(requiredEndSOC, block.minSOC)

	// Simulate pure self-consumption across the block to establish the
	// baseline grid import and maximum reachable ending SOC if all surplus solar is banked.
	pureSt := startState
	var pureGridImportKWH float64
	for k := block.startIdx; k <= block.endIdx; k++ {
		cand := solarExportOrLoadCandForStep(k, 0, false, defaultSolarMode)
		var m intervalMetrics
		pureSt, m = stepPhysics(pureSt, cand, timeline[k], settings, effRT)
		pureGridImportKWH += m.gridImportKWH
	}
	if pureSt.soc < targetEndSOC-socTargetTolerancePct {
		return 0, false
	}

	isContinuingSolarExport := block.startIdx == 0 && lastAction != nil && lastAction.SolarMode == types.SolarModeExport

	prefixSt := startState
	var prefixGridImportKWH float64
	for s := block.startIdx; s <= block.endIdx; s++ {
		minSolarKW := minSignificantSolarKW
		if isContinuingSolarExport && s == block.startIdx {
			minSolarKW = minSolarGenerationKW
		}
		simSt := prefixSt
		simGridImportKWH := prefixGridImportKWH
		marginOK := true
		hasSunnyExport := false
		for k := s; k <= block.endIdx; k++ {
			cand := solarExportOrLoadCandForStep(k, s, true, defaultSolarMode)
			if cand.solarMode == types.SolarModeExport && timeline[k].solarKWH >= minSolarKW*timeline[k].durationHours {
				if simSt.soc <= timeline[k].minSOC+solarExportReserveMarginPct {
					marginOK = false
					break
				}
				hasSunnyExport = true
			}
			var m intervalMetrics
			simSt, m = stepPhysics(simSt, cand, timeline[k], settings, effRT)
			simGridImportKWH += m.gridImportKWH
			if simGridImportKWH > pureGridImportKWH+0.01 {
				break
			}
		}
		if marginOK && hasSunnyExport &&
			simSt.soc >= targetEndSOC-socTargetTolerancePct &&
			simGridImportKWH <= pureGridImportKWH+0.01 {
			return s, true
		}
		var pm intervalMetrics
		prefixSt, pm = stepPhysics(prefixSt, actionCandidate{batteryMode: types.BatteryModeLoad, solarMode: defaultSolarMode}, timeline[s], settings, effRT)
		prefixGridImportKWH += pm.gridImportKWH
	}

	return 0, false
}

const (
	// pass2TopSkeletonCount is the maximum number of distinct Pass 1 actionType skeletons
	// (including the Pass 1 winner) refined through Pass 2 so competing regimes compare at
	// their optimized continuous targets rather than coarse Pass 1 approximations.
	pass2TopSkeletonCount = 5

	// pass2RunnerUpMaxScoreGapDollars caps Pass 2 refinement to runner-up skeletons whose
	// coarse Pass 1 score is within $0.25 of the Pass 1 winner.
	pass2RunnerUpMaxScoreGapDollars = 0.25
)

type planSkeletonCandidate struct {
	choices []blockActionChoice
	score   float64
}

func sameBlockSkeleton(a, b []blockActionChoice) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].actionType != b[i].actionType || a[i].useSolarExportPrefix != b[i].useSolarExportPrefix {
			return false
		}
		if (a[i].actionType == blockActionStandby && a[i].targetSOC > 0) !=
			(b[i].actionType == blockActionStandby && b[i].targetSOC > 0) {
			return false
		}
	}
	return true
}

// planSearchScratch holds reusable trajectory, window, and choice buffers for a single
// searchOptimalPlanBlocks invocation so Pass 1 and Pass 2 avoid per-trial heap allocations
// while concurrent Plan calls remain completely isolated.
type planSearchScratch struct {
	trialActions        []actionCandidate
	trialStates         []planState
	trialMetrics        []intervalMetrics
	tiedPositions       []int
	blockActs           []actionCandidate
	nextBlockActs       []actionCandidate
	peekActs            []actionCandidate
	peekStates          []planState
	stepStatesBuf       []planState
	currentStates       []planState
	bestStates          []planState
	initActs            []actionCandidate
	initStates          []planState
	initMetrics         []intervalMetrics
	coarseGridC         []float64
	coarseGridE         []float64
	blockEntry          []planState
	blockDrained        []float64
	blockHasSolar       []bool
	candidateTypes      []blockActionChoice
	baseTrial           []blockActionChoice
	bestChoices         []blockActionChoice
	pairedTrials        [][2]blockActionChoice
	variantChoices      [][]blockActionChoice
	choicePool          []blockActionChoice
	choicePoolUsed      int
	upcomingHigherPeaks []int
	upcomingPeaksCapKWH float64
	topSkeletons        []planSkeletonCandidate
}

func newPlanSearchScratch(numIntervals, numBlocks int) *planSearchScratch {
	poolCap := 24 * max(1, numBlocks)
	return &planSearchScratch{
		trialActions:        make([]actionCandidate, 0, numIntervals),
		trialStates:         make([]planState, 0, numIntervals+1),
		trialMetrics:        make([]intervalMetrics, 0, numIntervals),
		tiedPositions:       make([]int, 0, numIntervals),
		blockActs:           make([]actionCandidate, 0, numIntervals),
		nextBlockActs:       make([]actionCandidate, 0, numIntervals),
		peekActs:            make([]actionCandidate, 0, numIntervals),
		peekStates:          make([]planState, 0, numIntervals+1),
		stepStatesBuf:       make([]planState, numIntervals+1),
		currentStates:       make([]planState, 0, numIntervals+1),
		bestStates:          make([]planState, 0, numIntervals+1),
		initActs:            make([]actionCandidate, 0, numIntervals),
		initStates:          make([]planState, 0, numIntervals+1),
		initMetrics:         make([]intervalMetrics, 0, numIntervals),
		coarseGridC:         make([]float64, 0, 16),
		coarseGridE:         make([]float64, 0, 16),
		blockEntry:          make([]planState, numBlocks),
		blockDrained:        make([]float64, numBlocks),
		blockHasSolar:       make([]bool, numBlocks),
		candidateTypes:      make([]blockActionChoice, 0, 48),
		baseTrial:           make([]blockActionChoice, numBlocks),
		bestChoices:         make([]blockActionChoice, numBlocks),
		pairedTrials:        make([][2]blockActionChoice, 0, 128),
		variantChoices:      make([][]blockActionChoice, 0, 16),
		choicePool:          make([]blockActionChoice, poolCap),
		upcomingHigherPeaks: make([]int, 0, numIntervals),
	}
}

func (s *planSearchScratch) resetVariants() {
	s.variantChoices = s.variantChoices[:0]
	s.choicePoolUsed = 0
}

func (s *planSearchScratch) recordSkeleton(choices []blockActionChoice, score float64) {
	if len(choices) == 0 || math.IsInf(score, 0) || math.IsNaN(score) {
		return
	}
	for i := range s.topSkeletons {
		if sameBlockSkeleton(s.topSkeletons[i].choices, choices) {
			if score < s.topSkeletons[i].score-planScoreTieEpsilon {
				s.topSkeletons[i].score = score
				copy(s.topSkeletons[i].choices, choices)
				for i > 0 && s.topSkeletons[i].score < s.topSkeletons[i-1].score {
					s.topSkeletons[i], s.topSkeletons[i-1] = s.topSkeletons[i-1], s.topSkeletons[i]
					i--
				}
			}
			return
		}
	}
	if len(s.topSkeletons) >= pass2TopSkeletonCount && score >= s.topSkeletons[len(s.topSkeletons)-1].score-planScoreTieEpsilon {
		return
	}
	var slot int
	if len(s.topSkeletons) < pass2TopSkeletonCount {
		copied := make([]blockActionChoice, len(choices))
		copy(copied, choices)
		s.topSkeletons = append(s.topSkeletons, planSkeletonCandidate{choices: copied, score: score})
		slot = len(s.topSkeletons) - 1
	} else {
		slot = len(s.topSkeletons) - 1
		if cap(s.topSkeletons[slot].choices) < len(choices) {
			s.topSkeletons[slot].choices = make([]blockActionChoice, len(choices))
		} else {
			s.topSkeletons[slot].choices = s.topSkeletons[slot].choices[:len(choices)]
		}
		copy(s.topSkeletons[slot].choices, choices)
		s.topSkeletons[slot].score = score
	}
	for slot > 0 && s.topSkeletons[slot].score < s.topSkeletons[slot-1].score {
		s.topSkeletons[slot], s.topSkeletons[slot-1] = s.topSkeletons[slot-1], s.topSkeletons[slot]
		slot--
	}
}

func (s *planSearchScratch) cloneChoices(src []blockActionChoice) []blockActionChoice {
	n := len(src)
	if n == 0 {
		return nil
	}
	if s.choicePoolUsed+n > len(s.choicePool) {
		newLen := max(len(s.choicePool)*2, s.choicePoolUsed+n)
		newPool := make([]blockActionChoice, newLen)
		copy(newPool, s.choicePool[:s.choicePoolUsed])
		s.choicePool = newPool
	}
	dst := s.choicePool[s.choicePoolUsed : s.choicePoolUsed+n : s.choicePoolUsed+n]
	s.choicePoolUsed += n
	copy(dst, src)
	return dst
}

// findBestBatteryRateWindowsInto scans all contiguous K-interval windows in [startIdx .. endIdx] and
// appends into dst[:0] the start indices of all windows whose average import rate (when importRate is
// true) or average battery export rate (when importRate is false) is within priceEpsilonForEquality
// of the block's best K-window rate.
func findBestBatteryRateWindowsInto(dst []int, timeline []planInterval, startIdx, endIdx, K int, importRate bool) []int {
	numWindows := endIdx - K + 1 - startIdx + 1
	if numWindows <= 0 || K <= 0 {
		return dst[:0]
	}
	var avgStack [128]float64
	var avgs []float64
	if numWindows <= len(avgStack) {
		avgs = avgStack[:numWindows]
	} else {
		avgs = make([]float64, numWindows)
	}
	var sum float64
	for t := startIdx; t < startIdx+K; t++ {
		if importRate {
			sum += timeline[t].importRate
		} else {
			sum += timeline[t].batteryExportRate
		}
	}
	invK := 1.0 / float64(K)
	bestAvg := sum * invK
	avgs[0] = bestAvg
	for i := 1; i < numWindows; i++ {
		addIdx := startIdx + i + K - 1
		remIdx := startIdx + i - 1
		if importRate {
			sum += timeline[addIdx].importRate - timeline[remIdx].importRate
		} else {
			sum += timeline[addIdx].batteryExportRate - timeline[remIdx].batteryExportRate
		}
		avg := sum * invK
		avgs[i] = avg
		if (importRate && avg < bestAvg) || (!importRate && avg > bestAvg) {
			bestAvg = avg
		}
	}
	tiedPositions := dst[:0]
	for i, avg := range avgs {
		if (importRate && avg <= bestAvg+priceEpsilonForEquality) || (!importRate && avg >= bestAvg-priceEpsilonForEquality) {
			tiedPositions = append(tiedPositions, startIdx+i)
		}
	}
	return tiedPositions
}

// expandBlockAction expands a single canonical blockActionChoice for a timeline block into concrete
// interval actionCandidates (reusing dst's backing array when cap(dst) >= L and reusing *tiedBuf
// for contiguous K-window rate scans), enforcing strictly contiguous charging or exporting windows.
func expandBlockAction(
	dst []actionCandidate,
	tiedBuf *[]int,
	block timelineBlock,
	choice blockActionChoice,
	startState planState,
	timeline []planInterval,
	vppEvents []vppAnchor,
	settings types.Settings,
	currentStatus types.SystemStatus,
	lastAction *types.Action,
	history []types.EnergyStats,
) []actionCandidate {
	L := block.endIdx - block.startIdx + 1
	if L <= 0 {
		return dst[:0]
	}
	var actions []actionCandidate
	if cap(dst) >= L {
		actions = dst[:L]
	} else {
		actions = make([]actionCandidate, L)
	}
	var localTied []int
	if tiedBuf == nil {
		tiedBuf = &localTied
	}
	defaultSolarMode := types.SolarModeAny
	if !settings.GridExportSolar || block.maxExportRate < 0 {
		defaultSolarMode = types.SolarModeNoExport
	}

	// Because buildTimelineBlocks (hasHardSplit) splits on every boundary where a hard override window
	// starts or ends, if block.startIdx is governed by a hard override then the entire block belongs to
	// that override window. We still evaluate getHardOverride at each interval i while advancing simState
	// so that SOC-dependent transitions within a multi-interval VPP window (e.g. VPPPrep switching from
	// ChargeAny to Standby once simState.soc reaches 99%, or VPPActive switching from Export/Load to Standby
	// once simState.soc reaches targetSOC) occur on the exact interval where the threshold is crossed.
	if _, ok := getHardOverride(block.startIdx, choice, startState, timeline, vppEvents, settings, currentStatus, defaultSolarMode, history); ok {
		effRT := resolveRoundTripEfficiency(settings.GetOptimizationParams().RoundTripEfficiency, currentStatus)
		simState := startState
		for i := range L {
			ov, _ := getHardOverride(block.startIdx+i, choice, simState, timeline, vppEvents, settings, currentStatus, defaultSolarMode, history)
			actions[i] = ov
			simState, _ = stepPhysics(simState, ov, timeline[block.startIdx+i], settings, effRT)
		}
		return actions
	}

	// Note: For normal (non-override) block actions below, reason and description are intentionally left
	// unset here; resolvePlanActionReason in finalizeDecisionAndPlan populates the contextual reason and
	// homeowner-facing description once the full winning trajectory is finalized.
	switch choice.actionType {
	case blockActionLoad:
		for i := range L {
			actions[i] = actionCandidate{
				batteryMode: types.BatteryModeLoad,
				solarMode:   defaultSolarMode,
			}
		}

	case blockActionStandby:
		// By default (targetSOC <= 0 in Pass 1), hold the entire block in Standby. When Pass 2 sets a positive
		// targetSOC floor to shed excess battery energy before an upcoming solar/peak cycle, discharge in
		// BatteryModeLoad at the start of the block down to floorSOC and hold the remainder in Standby.
		if choice.targetSOC <= 0 {
			for i := range L {
				actions[i] = actionCandidate{
					batteryMode: types.BatteryModeStandby,
					solarMode:   defaultSolarMode,
				}
			}
			break
		}
		effRT := resolveRoundTripEfficiency(settings.GetOptimizationParams().RoundTripEfficiency, currentStatus)
		floorSOC := max(choice.targetSOC, block.minSOC)
		simState := startState
		for i := range L {
			if simState.soc <= floorSOC+socTargetTolerancePct {
				for j := i; j < L; j++ {
					actions[j] = actionCandidate{
						batteryMode: types.BatteryModeStandby,
						solarMode:   defaultSolarMode,
					}
				}
				break
			}
			step := block.startIdx + i
			loadCand := actionCandidate{
				batteryMode: types.BatteryModeLoad,
				solarMode:   defaultSolarMode,
			}
			nextState, _ := stepPhysics(simState, loadCand, timeline[step], settings, effRT)
			if nextState.soc >= floorSOC-socTargetTolerancePct {
				actions[i] = loadCand
				simState = nextState
			} else {
				for j := i; j < L; j++ {
					actions[j] = actionCandidate{
						batteryMode: types.BatteryModeStandby,
						solarMode:   defaultSolarMode,
					}
				}
				break
			}
		}

	case blockActionDirectSolarExport:
		effRT := resolveRoundTripEfficiency(settings.GetOptimizationParams().RoundTripEfficiency, currentStatus)
		floorSOC := max(choice.targetSOC, block.minSOC)
		solarExportStartIdx, hasSolarExport := findSolarExportStartIdx(block, startState, timeline, settings, defaultSolarMode, floorSOC, effRT, lastAction)
		for i := range L {
			actions[i] = solarExportOrLoadCandForStep(block.startIdx+i, solarExportStartIdx, hasSolarExport, defaultSolarMode)
		}

	case blockActionCharge:
		// 1. Calculate the maximum physically reachable SOC across the block (testState.soc) if all L
		// intervals charge at full power. Note that stepPhysics caps SOC at 100.0%, so on a typical multi-hour
		// off-peak block (e.g. an 8-hour overnight block of L=24 intervals), testState.soc hits 100% after just
		// a few intervals and effectiveTarget = min(choice.targetSOC, testState.soc) equals choice.targetSOC
		// (so step 2 below finds a short window K << L). Clamping to testState.soc only comes into play when
		// the block is so short or inverter-power-limited (e.g. a 1-hour block where charging all L=3 intervals
		// only raises SOC from 20% to 55%) that even charging for the entire block cannot reach choice.targetSOC.
		initialSOC := currentStatus.BatterySOC
		if block.startIdx == 0 {
			initialSOC = startState.soc
		}
		initialMinSOC := block.minSOC
		if len(timeline) > 0 {
			initialMinSOC = timeline[0].minSOC
		}
		deficitFloor := reserveDeficitFloorSOC(block.minSOC, initialSOC, initialMinSOC)
		inReserveDeficit := startState.soc < deficitFloor
		chargingDisabled := startState.chargingDisabled || currentStatus.BatteryChargingDisabled
		if chargingDisabled || (inReserveDeficit && !settings.GridChargeBatteries) || choice.targetSOC <= startState.soc+socTargetTolerancePct {
			for i := range L {
				actions[i] = actionCandidate{batteryMode: types.BatteryModeStandby, solarMode: defaultSolarMode}
			}
			break
		}

		effRT := resolveRoundTripEfficiency(settings.GetOptimizationParams().RoundTripEfficiency, currentStatus)
		testState := startState
		for k := block.startIdx; k <= block.endIdx; k++ {
			cand := actionCandidate{batteryMode: types.BatteryModeChargeAny, solarMode: defaultSolarMode, targetSOC: 100}
			testState, _ = stepPhysics(testState, cand, timeline[k], settings, effRT)
		}
		effectiveTarget := min(choice.targetSOC, testState.soc)

		// If the battery enters the block already at or above effectiveTarget (e.g. after prior solar gain
		// or when Pass 2 tests a lower targetSOC candidate) or if charging is disabled so no SOC can be
		// added, no ChargeAny intervals are needed; hold the block in Standby. During an active reserve
		// deficit with grid charging enabled, or when pre-heating makes meaningful thermal progress toward
		// charging in a subsequent block, keep ChargeAny active even if testState.soc did not rise yet.
		madePreHeatProgress := settings.GridChargeBatteries &&
			startState.preHeatRemainingHours > 1e-6 &&
			testState.preHeatRemainingHours < startState.preHeatRemainingHours-1e-6
		if effectiveTarget <= startState.soc+socTargetTolerancePct &&
			!madePreHeatProgress &&
			(!inReserveDeficit || !settings.GridChargeBatteries) {
			for i := range L {
				actions[i] = actionCandidate{batteryMode: types.BatteryModeStandby, solarMode: defaultSolarMode}
			}
			break
		}

		// 2. Find the smallest contiguous window length K (1..L) and start index bestStart that reaches effectiveTarget.
		// Intervals outside [bestStart .. bestStart+K-1] rest in Standby (where behind-the-meter solar still charges
		// the battery during stepPhysics).
		chosenK := L
		chosenStart := block.startIdx
		isPurePreHeat := effectiveTarget <= startState.soc+socTargetTolerancePct && madePreHeatProgress
		chosenTarget := max(effectiveTarget, min(choice.targetSOC, block.minSOC))
		if isPurePreHeat {
			// Dispatch a real ChargeToSOC above current SOC so ESS hardware triggers heating/charging
			// and does not prematurely cap SOC if pre-heating finishes faster than modeled.
			chosenTarget = max(choice.targetSOC, block.minSOC)
		}

		isContinuingCharge := block.startIdx == 0 && lastAction != nil && lastAction.BatteryMode == types.BatteryModeChargeAny
		hasVPPAhead := false
		for _, vpp := range vppEvents {
			if vpp.eventStart.After(timeline[block.startIdx].startTime) {
				hasVPPAhead = true
				break
			}
		}

		// Pure pre-heat block: the entire block is consumed by pre-heating (SOC does not rise above
		// startState.soc + tolerance), so the normal SOC-target window search in the else branch would
		// stop prematurely at K=1. Instead, find the smallest window K (starting at 0 so Standby-only
		// thaw/solar progress does not emit a pointless ChargeAny interval) that achieves the full
		// thermal progress (testState.preHeatRemainingHours):
		// - During an active reserve deficit, keep all L intervals starting at block.startIdx so
		//   validateTrajectoryStates does not reject leading/trailing deficit Standby intervals.
		// - When continuing an active charge/heating session, front-load at block.startIdx to avoid
		//   interrupting the heater and letting the battery cool.
		// - Otherwise, tail-align at block.endIdx-K+1 so pre-heating flows contiguously into Block b+1
		//   without a cooling gap (intentionally skipping the else branch's warming-block temperature
		//   tie-breaker, which adds a 40m buffer before block.endIdx).
		if isPurePreHeat {
			if !inReserveDeficit {
				frontLoadPreHeat := isContinuingCharge || (block.startIdx == 0 && currentStatus.BatteryHeating)
				for K := 0; K <= L; K++ {
					bestStart := block.endIdx - K + 1
					if frontLoadPreHeat {
						bestStart = block.startIdx
					}
					st := startState
					for k := block.startIdx; k <= block.endIdx; k++ {
						cand := actionCandidate{batteryMode: types.BatteryModeStandby, solarMode: defaultSolarMode}
						if k >= bestStart && k < bestStart+K {
							cand = actionCandidate{batteryMode: types.BatteryModeChargeAny, solarMode: defaultSolarMode, targetSOC: chosenTarget}
						}
						st, _ = stepPhysics(st, cand, timeline[k], settings, effRT)
					}
					if st.preHeatRemainingHours <= testState.preHeatRemainingHours+1e-6 {
						chosenK = K
						chosenStart = bestStart
						break
					}
				}
			}
		} else {

			// Inspect block temperatures to detect cold-exposed blocks where delaying charging to the
			// tail of an equal-rate window risks cold-soaking into a BMS pre-heat stall.
			var blockMinTempC, startTempC, endTempC float64
			hasBlockTemp, hasStartTemp, hasEndTemp := false, false, false
			for k := block.startIdx; k <= block.endIdx; k++ {
				if timeline[k].hasTemp {
					t := timeline[k].tempC
					if !hasBlockTemp || t < blockMinTempC {
						blockMinTempC = t
						hasBlockTemp = true
					}
					if !hasStartTemp {
						startTempC = t
						hasStartTemp = true
					}
					endTempC = t
					hasEndTemp = true
				}
			}
			isColdBlock := startState.preHeatRemainingHours > 0 ||
				(startState.heaterModel.Detected && hasBlockTemp && blockMinTempC < startState.heaterModel.TriggerTempC)

			for K := 1; K <= L; K++ {
				// Note: buildTimelineBlocks never merges intervals that differ by more than maxPriceBandMergeDollars
				// so any materially more expensive hour is already in a separate block. Within a merged
				// dynamic-tariff block (spread <= $0.06/kWh), sliding this K-interval window locks onto the cheapest
				// sub-window (e.g. the cheapest hour plus the cheaper of its two neighbors if K > 3) while keeping
				// charging contiguous.
				tiedPositions := findBestBatteryRateWindowsInto(*tiedBuf, timeline, block.startIdx, block.endIdx, K, true)
				*tiedBuf = tiedPositions
				// Tie-breaking among equal-rate windows:
				// - If the battery enters the block in an active reserve deficit (startState.soc < block.minSOC),
				//   charging must begin immediately at block.startIdx (or at step 1 only when block.startIdx == 0
				//   and step 0 fits within the 20-minute initial reserve deferral buffer).
				// - If an active grid charge session is already underway at step 0, or when a VPP event is ahead,
				//   break ties to the earliest tied position (tiedPositions[0]).
				// - On cold-exposed blocks (where ambient temp < heaterModel.TriggerTempC or pre-heating is active):
				//   * If already actively heating at step 0, or if the block is cooling/flat (e.g. overnight),
				//     front-load to tiedPositions[0] to finish active heating or avoid cold-soaking into a
				//     60-80m BMS pre-heat stall.
				//   * If the block is warming significantly (daytime cold block), pick the warmest tied window
				//     that leaves a completion safety margin before block.endIdx.
				// - Otherwise (warm weather or indoor battery), prefer the latest tied window (just-in-time charging
				//   minimizes high-SOC holding time) that finishes 1-2 intervals (20-40m) before block.endIdx.
				bestStart := tiedPositions[len(tiedPositions)-1]
				if inReserveDeficit {
					bestStart = block.startIdx
					// check to see if it's beneficial to wait 1 period, assuming we haven't
					// already waited
					// tiedPositions is ordered by timeline so is the 1st index is the cheapest
					// and cheaper than 0th index than it should be the first element in the slice
					if !isContinuingCharge && block.startIdx == 0 && tiedPositions[0] == 1 {
						initialWait := computeInitialDeficitWait(startState, timeline, lastAction)
						waiting := timeline[0].endTime.Sub(timeline[0].startTime) + initialWait
						if initialWait < chargeCompletionBufferDuration && waiting <= chargeCompletionBufferDuration+time.Minute {
							bestStart = 1
						}
					}
				} else if isContinuingCharge || choice.targetSOC <= block.minSOC || hasVPPAhead {
					bestStart = tiedPositions[0]
				} else if isColdBlock {
					isWarmingBlock := hasStartTemp && hasEndTemp && endTempC > startTempC+2.0
					if (block.startIdx == 0 && currentStatus.BatteryHeating) ||
						!isWarmingBlock {
						bestStart = tiedPositions[0]
					} else {
						// Since the K-window simulation already accounts for PreHeatStallHours via stepPhysics,
						// reserve a modest completion uncertainty margin (~40m) rather than double-counting stallH.
						stepDurH := timeline[block.endIdx].durationHours
						if stepDurH <= 0 {
							stepDurH = 1.0 / 3.0
						}
						marginSteps := max(1, int(math.Round((40.0/60.0)/stepDurH)))
						coldBufferSteps := min(marginSteps, L-K)
						bestStart = tiedPositions[0]
						bestAvgTemp := -math.MaxFloat64
						for _, pos := range tiedPositions {
							if pos+K-1 > block.endIdx-coldBufferSteps {
								continue
							}
							var sumT float64
							var cntT int
							for s := pos; s < pos+K; s++ {
								if timeline[s].hasTemp {
									sumT += timeline[s].tempC
									cntT++
								}
							}
							if cntT > 0 {
								avgT := sumT / float64(cntT)
								if avgT > bestAvgTemp+0.1 {
									bestAvgTemp = avgT
									bestStart = pos
								}
							}
						}
					}
				} else {
					bufferSteps := min(2, L-K)
					for _, tiedPosition := range slices.Backward(tiedPositions) {
						if tiedPosition+K-1 <= block.endIdx-bufferSteps {
							bestStart = tiedPosition
							break
						}
					}
				}

				// Simulate K intervals at bestStart (with Standby before and after) to verify whether effectiveTarget
				// is reached across the block (accounting for both pre-window and post-window solar gain).
				st := startState
				peakReached := st.soc
				windowEndSOC := effectiveTarget
				windowEndPreHeat := st.preHeatRemainingHours
				windowReachedReserve := !inReserveDeficit
				for k := block.startIdx; k <= block.endIdx; k++ {
					cand := actionCandidate{batteryMode: types.BatteryModeStandby, solarMode: defaultSolarMode}
					if k >= bestStart && k < bestStart+K {
						cand = actionCandidate{batteryMode: types.BatteryModeChargeAny, solarMode: defaultSolarMode, targetSOC: max(effectiveTarget, min(choice.targetSOC, block.minSOC))}
					}
					st, _ = stepPhysics(st, cand, timeline[k], settings, effRT)
					if k == bestStart+K-1 {
						windowEndSOC = min(effectiveTarget, st.soc)
						windowEndPreHeat = st.preHeatRemainingHours
						windowReachedReserve = st.soc >= block.minSOC-reserveDeficitChargeTolerancePct
					}
					if st.soc > peakReached {
						peakReached = st.soc
					}
				}
				// When pre-heating made progress, do not exit early before pre-heating reaches the full-block
				// thermal progress (avoids stopping prematurely when testState.soc barely exceeds startSOC+0.5%).
				preHeatComplete := !madePreHeatProgress || windowEndPreHeat <= testState.preHeatRemainingHours+1e-6
				// if we already hit effectiveTarget (using a tight tolerance when targeting 100% so Charge(100%)
				// does not stop 0.5% short when another interval in the same block can finish to 100%), stop searching.
				targetTol := socTargetTolerancePct
				if effectiveTarget >= 100.0-socTargetTolerancePct {
					targetTol = 0.05
				}
				if windowReachedReserve && preHeatComplete && (windowEndSOC >= effectiveTarget-targetTol || peakReached >= 100.0-targetTol) {
					chosenK = K
					chosenStart = bestStart
					chosenTarget = max(windowEndSOC, min(choice.targetSOC, block.minSOC))
					break
				}
			}
			// When pre-heating consumed almost the entire block so even all L intervals could not reach
			// choice.targetSOC (including inReserveDeficit fall-through), keep choice.targetSOC for
			// hardware dispatch so charging is not capped early if pre-heating finishes faster than modeled.
			if madePreHeatProgress && chosenK == L && testState.soc < choice.targetSOC-socTargetTolerancePct {
				chosenTarget = max(choice.targetSOC, block.minSOC)
			}
		}

		// Intervals outside the contiguous K-step charge window [chosenStart .. chosenStart+chosenK-1]
		// hold in BatteryModeStandby so the battery does not immediately discharge newly charged energy.
		for i := range L {
			step := block.startIdx + i
			if step >= chosenStart && step < chosenStart+chosenK {
				actions[i] = actionCandidate{
					batteryMode: types.BatteryModeChargeAny,
					solarMode:   defaultSolarMode,
					targetSOC:   chosenTarget,
				}
			} else {
				actions[i] = actionCandidate{
					batteryMode: types.BatteryModeStandby,
					solarMode:   defaultSolarMode,
				}
			}
		}

	case blockActionExport:
		// In an export block, non-export intervals run prefixCandForStep: either normal self-consumption
		// (BatteryModeLoad) or DirectSolarExport (BatteryModeLoad + SolarModeExport) during sunny intervals
		// from solarExportStartIdx onward when useSolarExportPrefix is true.
		// Using findSolarExportStartIdx ensures that if the battery enters a sunny peak block too low to survive
		// the block while exporting all solar, it first charges from solar in BatteryModeLoad and switches to
		// DirectSolarExport once sufficient energy is banked, before any contiguous BatteryModeExport tail.
		effRT := resolveRoundTripEfficiency(settings.GetOptimizationParams().RoundTripEfficiency, currentStatus)
		floorSOC := max(choice.targetSOC, block.minSOC)
		solarExportStartIdx := 0
		hasSolarExport := false
		if choice.useSolarExportPrefix {
			solarExportStartIdx, hasSolarExport = findSolarExportStartIdx(block, startState, timeline, settings, defaultSolarMode, floorSOC, effRT, lastAction)
		}
		prefixCandForStep := func(step int) actionCandidate {
			return solarExportOrLoadCandForStep(step, solarExportStartIdx, hasSolarExport, defaultSolarMode)
		}

		// Simulate prefix mode across the block to find endLoadSOC (the ending SOC if no battery export is performed).
		st := startState
		for k := block.startIdx; k <= block.endIdx; k++ {
			st, _ = stepPhysics(st, prefixCandForStep(k), timeline[k], settings, effRT)
		}
		endLoadSOC := st.soc

		if endLoadSOC <= floorSOC+socTargetTolerancePct {
			// Home load alone drains the battery down to or below floorSOC; run prefixCandForStep across the entire block.
			for i := range L {
				actions[i] = prefixCandForStep(block.startIdx + i)
			}
			break
		}

		// Find the smallest contiguous window length K (1..L) of BatteryModeExport that reaches floorSOC.
		chosenK := L
		chosenStart := block.startIdx
		isContinuingExport := block.startIdx == 0 && lastAction != nil && lastAction.BatteryMode == types.BatteryModeExport
		isSuperSpike := block.maxBatteryExportRate > block.avgImportRate+priceMaterialityThresholdDollars

		for K := 1; K <= L; K++ {
			tiedPositions := findBestBatteryRateWindowsInto(*tiedBuf, timeline, block.startIdx, block.endIdx, K, false)
			*tiedBuf = tiedPositions
			// Tie-breaking among windows that share the block's highest average export rate:
			// - Default to the latest tied position (tiedPositions[len(tiedPositions)-1]) so on a normal TOU peak
			//   block (where exportRate <= importRate), the battery covers peak home load first and dumps remaining
			//   surplus at the tail of the highest-export-rate window.
			// - When continuing an already-active battery export session at step 0 or during a wholesale export
			//   super-spike (maxExportRate > avgImportRate + $0.03/kWh), break ties to tiedPositions[0] (the earliest
			//   window among those tied for maxAvgExp) so the active export continues or the spike is captured right away.
			bestS := tiedPositions[len(tiedPositions)-1]
			if isContinuingExport || isSuperSpike {
				bestS = tiedPositions[0]
			}

			simSt := startState
			for k := block.startIdx; k <= block.endIdx; k++ {
				c := prefixCandForStep(k)
				if k >= bestS && k < bestS+K {
					c = actionCandidate{batteryMode: types.BatteryModeExport, solarMode: defaultSolarMode, targetSOC: floorSOC}
				}
				simSt, _ = stepPhysics(simSt, c, timeline[k], settings, effRT)
			}
			if simSt.soc <= floorSOC+socTargetTolerancePct {
				chosenK = K
				chosenStart = bestS
				break
			}
		}

		for i := range L {
			step := block.startIdx + i
			if step >= chosenStart && step < chosenStart+chosenK {
				actions[i] = actionCandidate{
					batteryMode: types.BatteryModeExport,
					solarMode:   defaultSolarMode,
					targetSOC:   floorSOC,
				}
			} else {
				actions[i] = prefixCandForStep(step)
			}
		}

	default:
		clear(actions)
	}

	return actions
}

// expandAndStepBlockPlanInto expands all timeline block choices into scratch.trialActions and
// computes scratch.trialStates and scratch.trialMetrics in a single forward stepPhysics pass.
func expandAndStepBlockPlanInto(
	scratch *planSearchScratch,
	choices []blockActionChoice,
	blocks []timelineBlock,
	initial planState,
	timeline []planInterval,
	vppEvents []vppAnchor,
	settings types.Settings,
	currentStatus types.SystemStatus,
	lastAction *types.Action,
	roundTripEff float64,
	history []types.EnergyStats,
) ([]actionCandidate, []planState, []intervalMetrics) {
	totalSteps := 0
	for b := range blocks {
		if L := blocks[b].endIdx - blocks[b].startIdx + 1; L > 0 {
			totalSteps += L
		}
	}
	if cap(scratch.trialActions) < totalSteps {
		scratch.trialActions = make([]actionCandidate, totalSteps)
	}
	actions := scratch.trialActions[:totalSteps]

	if cap(scratch.trialStates) < totalSteps+1 {
		scratch.trialStates = make([]planState, totalSteps+1)
	}
	states := scratch.trialStates[:totalSteps+1]

	if cap(scratch.trialMetrics) < totalSteps {
		scratch.trialMetrics = make([]intervalMetrics, totalSteps)
	}
	metrics := scratch.trialMetrics[:totalSteps]

	states[0] = initial
	pos := 0
	for b := range blocks {
		L := blocks[b].endIdx - blocks[b].startIdx + 1
		if L <= 0 {
			continue
		}
		expanded := expandBlockAction(actions[pos:pos+L:pos+L], &scratch.tiedPositions, blocks[b], choices[b], states[pos], timeline, vppEvents, settings, currentStatus, lastAction, history)
		for i := range L {
			states[pos+i+1], metrics[pos+i] = stepPhysics(states[pos+i], expanded[i], timeline[pos+i], settings, roundTripEff)
		}
		pos += L
	}

	scratch.trialActions = actions
	scratch.trialStates = states
	scratch.trialMetrics = metrics
	return actions, states, metrics
}

// expandBlockPlan expands a full slice of timeline block choices into an interval-level action schedule
// across the entire planning timeline.
func expandBlockPlan(
	choices []blockActionChoice,
	blocks []timelineBlock,
	initial planState,
	timeline []planInterval,
	vppEvents []vppAnchor,
	settings types.Settings,
	currentStatus types.SystemStatus,
	lastAction *types.Action,
	roundTripEff float64,
	history []types.EnergyStats,
) []actionCandidate {
	full := make([]actionCandidate, 0, len(timeline))
	var tiedBuf []int
	st := initial
	for b := range blocks {
		L := blocks[b].endIdx - blocks[b].startIdx + 1
		if L <= 0 {
			continue
		}
		offset := len(full)
		if cap(full) < offset+L {
			grown := make([]actionCandidate, offset, offset+L)
			copy(grown, full)
			full = grown
		}
		full = full[:offset+L]
		expanded := expandBlockAction(full[offset:offset+L:offset+L], &tiedBuf, blocks[b], choices[b], st, timeline, vppEvents, settings, currentStatus, lastAction, history)
		for i, act := range expanded {
			st, _ = stepPhysics(st, act, timeline[offset+i], settings, roundTripEff)
		}
	}
	return full
}

// isBlockActionAllowed verifies fast block-level pre-conditions for whether a candidate blockActionChoice
// is physically and economically viable in a given timelineBlock before running a full 72-step simulation.
func isBlockActionAllowed(
	blockIdx int,
	block timelineBlock,
	cand blockActionChoice,
	blocks []timelineBlock,
	startState planState,
	vppEvents []vppAnchor,
	postHorizon postHorizonValuation,
	settings types.Settings,
	currentStatus types.SystemStatus,
	timeline []planInterval,
	lastAction *types.Action,
) bool {
	if cand.actionType == blockActionLoad {
		return true
	}
	knownPostHorizonRate := postHorizon.maxImportRate()
	optParams := settings.GetOptimizationParams()
	effRT := resolveRoundTripEfficiency(optParams.RoundTripEfficiency, currentStatus)
	wear := getWearRates(settings, optParams)
	isFlatNEM := settings.UtilityRateOptions.IsFlatNetMetering()

	blockStart := timeline[block.startIdx].startTime

	hasVPPAhead := false
	for _, vpp := range vppEvents {
		if vpp.eventStart.After(blockStart) {
			hasVPPAhead = true
			break
		}
	}

	switch cand.actionType {
	case blockActionCharge:
		if !settings.GridChargeBatteries || startState.chargingDisabled {
			return false
		}
		isContinuingCharge := blockIdx == 0 && lastAction != nil && lastAction.BatteryMode == types.BatteryModeChargeAny
		initialSOC := currentStatus.BatterySOC
		if block.startIdx == 0 {
			initialSOC = startState.soc
		}
		initialMinSOC := block.minSOC
		if len(timeline) > 0 {
			initialMinSOC = timeline[0].minSOC
		}
		deficitFloor := reserveDeficitFloorSOC(block.minSOC, initialSOC, initialMinSOC)
		almostFullLimit := max(almostFullSOC, deficitFloor)
		if hasVPPAhead || isContinuingCharge {
			almostFullLimit = max(almostFullLimit, vppMinFullCapacitySOC)
		}
		if (blockIdx == 0 || block.minImportRate >= 0) &&
			(startState.soc >= almostFullLimit || cand.targetSOC <= startState.soc+socTargetTolerancePct) {
			return false
		}
		// Never grid-charge during an active VPP event window.
		for _, vpp := range vppEvents {
			if !blockStart.Before(vpp.eventStart) && blockStart.Before(vpp.eventEnd) {
				return false
			}
		}
		// A charge target below the block's active reserve floor is never valid.
		if cand.targetSOC < block.minSOC-socTargetTolerancePct {
			return false
		}
		// Reserve deficit recovery (targetSOC == minSOC) is allowed in any block whenever SOC is below reserve.
		if cand.isReserveRecoveryCharge(block.minSOC) {
			return startState.soc < deficitFloor
		}
		// Discretionary arbitrage charging is forbidden in the horizon's highest-price block.
		if block.isHighestPrice {
			return false
		}
		// Require at least one downstream block, post-horizon rate, or VPP event that clears the
		// minimum price-spread hurdle over this block's minimum import rate.
		hasArbitrageAhead := false
		cumNetKWH := block.netSolarKWH
		_, dischargeEff, dischargeFixedKW := startState.batteryModel.resolveEfficiencies(effRT)
		cumDisHours := 0.0
		for j := blockIdx + 1; j < len(blocks); j++ {
			// if we are going to hit reserve, then this isn't arbitrage and instead it's deficit avoidance which
			// is a smaller gate
			cumNetKWH += blocks[j].netSolarKWH
			if blocks[j].netSolarKWH < 0 {
				cumDisHours += blocks[j].durationHours
			}
			usableKWH := max(0.0, (startState.soc-blocks[j].minSOC)/100.0*startState.capacityKWH-dischargeFixedKW*cumDisHours)
			willHitDeficit := -cumNetKWH >= usableKWH*dischargeEff
			requiredImportGate := wear.arbitrageGatePerKWH
			if willHitDeficit {
				requiredImportGate = wear.gridChargePerKWH
			}
			if blocks[j].maxImportRate-block.minImportRate >= requiredImportGate-priceEpsilonForEquality ||
				(settings.GridExportBatteries && blocks[j].maxBatteryExportRate-block.minImportRate >= wear.exportGatePerKWH-priceEpsilonForEquality) {
				hasArbitrageAhead = true
				break
			}
		}
		if !hasArbitrageAhead && knownPostHorizonRate-block.minImportRate >= wear.arbitrageGatePerKWH-priceEpsilonForEquality {
			hasArbitrageAhead = true
		}
		if hasArbitrageAhead {
			return true
		}
		return hasVPPAhead

	case blockActionExport:
		if !settings.ManageTOUSchedules || !settings.GridExportBatteries || isFlatNEM {
			return false
		}
		blockMaxBatExp := block.maxBatteryExportRate
		if blockMaxBatExp <= 0 || startState.soc <= block.minSOC+socTargetTolerancePct {
			return false
		}
		if cand.useSolarExportPrefix {
			if !settings.GridExportSolar {
				return false
			}
			// A hybrid DirectSolarExport -> Export block is only allowed if DirectSolarExport
			// itself is allowed in this block at the same target floor.
			choice := blockActionChoice{actionType: blockActionDirectSolarExport, targetSOC: cand.targetSOC}
			if !isBlockActionAllowed(blockIdx, block, choice, blocks, startState, vppEvents, postHorizon, settings, currentStatus, timeline, lastAction) {
				return false
			}
		}

		minHorizonImportRate := block.minImportRate
		minHorizonExportRate := blockMaxBatExp
		maxHorizonExportRate := blockMaxBatExp
		for _, b := range blocks {
			if b.minImportRate < minHorizonImportRate {
				minHorizonImportRate = b.minImportRate
			}
			bMaxBatExp := b.maxBatteryExportRate
			if bMaxBatExp < minHorizonExportRate {
				minHorizonExportRate = bMaxBatExp
			}
			if bMaxBatExp > maxHorizonExportRate {
				maxHorizonExportRate = bMaxBatExp
			}
		}
		// Never export battery energy during the lowest-price block, below the cheapest horizon import rate,
		// or at the lowest export tier of a multi-tier export tariff unless a wholesale export super-spike
		// (batteryExportRate > avgImportRate + $0.03/kWh) occurs within the block.
		isSuperSpike := blockMaxBatExp > block.avgImportRate+priceMaterialityThresholdDollars
		isLowestExportTier := maxHorizonExportRate-minHorizonExportRate >= priceMaterialityThresholdDollars &&
			blockMaxBatExp <= minHorizonExportRate+priceEpsilonForEquality
		isLessThanMinImport := (minHorizonImportRate > 0 && blockMaxBatExp < minHorizonImportRate)
		if !isSuperSpike && (block.isLowestPrice || isLowestExportTier || isLessThanMinImport) {
			return false
		}
		if startState.soc <= block.minSOC+socTargetTolerancePct {
			return false
		}
		return true

	case blockActionDirectSolarExport:
		if !settings.ManageTOUSchedules || !settings.GridExportSolar || isFlatNEM || block.buyAllSellAll {
			return false
		}

		if block.maxExportRate <= 0 {
			return false
		}
		minHorizonImportRate := block.minImportRate
		minHorizonExportRate := block.maxExportRate
		maxHorizonExportRate := block.maxExportRate
		for _, b := range blocks {
			if b.minImportRate < minHorizonImportRate {
				minHorizonImportRate = b.minImportRate
			}
			if b.maxExportRate < minHorizonExportRate {
				minHorizonExportRate = b.maxExportRate
			}
			if b.maxExportRate > maxHorizonExportRate {
				maxHorizonExportRate = b.maxExportRate
			}
		}
		// Never export solar in the lowest export tier, the lowest import price, or
		// if the export rate is lower than the minimum import rate
		isLowestExportTier := maxHorizonExportRate-minHorizonExportRate >= priceMaterialityThresholdDollars &&
			block.maxExportRate <= minHorizonExportRate+priceEpsilonForEquality
		isLessThanMinImport := (minHorizonImportRate > 0 && block.maxExportRate < minHorizonImportRate)
		if block.isLowestPrice || isLowestExportTier || isLessThanMinImport {
			return false
		}
		// Because expandBlockAction (via findSolarExportStartIdx) can bank surplus solar in normal
		// BatteryModeLoad during the early intervals of a block before switching to SolarModeExport,
		// a block that enters at minSOC is still eligible if its sunny intervals provide enough
		// positiveNetSolarKWH to lift SOC above minSOC + solarExportReserveMarginPct.
		// When continuing an already-active SolarModeExport session at block 0, allow trickle daylight
		// (>= minSolarGenerationKW) to sustain export as long as SOC remains above the reserve margin.
		isContinuingSolarExport := blockIdx == 0 && lastAction != nil && lastAction.SolarMode == types.SolarModeExport
		var hasSignificantSolar, hasTrickleSolar bool
		var positiveNetSolarKWH float64
		for k := block.startIdx; k <= block.endIdx; k++ {
			if timeline[k].solarKWH >= minSignificantSolarKW*timeline[k].durationHours {
				hasSignificantSolar = true
			} else if isContinuingSolarExport && timeline[k].solarKWH >= minSolarGenerationKW*timeline[k].durationHours {
				hasTrickleSolar = true
			}
			if net := timeline[k].solarKWH - timeline[k].loadKWH; net > 0 {
				positiveNetSolarKWH += net
			}
		}
		requiredFloorSOC := max(cand.targetSOC, block.minSOC)
		if hasSignificantSolar {
			maxReachableSOC := startState.soc + (positiveNetSolarKWH*math.Sqrt(effRT)/startState.capacityKWH)*100.0
			if maxReachableSOC <= block.minSOC+solarExportReserveMarginPct || maxReachableSOC < requiredFloorSOC-socTargetTolerancePct {
				return false
			}
			return true
		}
		if hasTrickleSolar && startState.soc > block.minSOC+solarExportReserveMarginPct && startState.soc >= requiredFloorSOC-socTargetTolerancePct {
			return true
		}
		return false

	case blockActionStandby:
		solarRechargeAvoidance := blockSolarRechargeAvoidance(blockIdx, block, blocks, startState, timeline, postHorizon, settings, effRT)

		// Disallow holding in Standby on any block when no VPP event, no higher import rate
		// (in downstream blocks or post-horizon slices), no export rate exceeding this block's
		// minimum import rate, no Buy-All/Sell-All or NEM solar recharge avoidance, and no downstream
		// reserve floor step-up where recharging later would cost at least as much as importing now
		// (or grid charging is disabled) lies ahead. When a downstream reserve floor step-up is the
		// SOLE justification for Standby (e.g., On-Peak 20% -> Off-Peak 40% on a narrow-spread tariff),
		// scope Standby strictly to that reserve floor: partial-Load Standby may not target a floor
		// above maxStepUpMinSOC, and full-block Standby (targetSOC <= 0) is only allowed when already
		// at/below maxStepUpMinSOC or when discharging even the first interval would breach it.
		hasNonStepUpReason, maxStepUpMinSOC := standbyStepUpFloorCap(
			blockIdx, block, blocks, startState, timeline, hasVPPAhead, solarRechargeAvoidance,
			knownPostHorizonRate, settings, wear, effRT,
		)
		if !hasNonStepUpReason {
			if maxStepUpMinSOC <= 0 {
				return false
			}
			if cand.targetSOC > 0 {
				if cand.targetSOC > maxStepUpMinSOC+socTargetTolerancePct {
					return false
				}
			} else if startState.soc > maxStepUpMinSOC+socTargetTolerancePct {
				if block.startIdx >= len(timeline) {
					return false
				}
				defaultSolarMode := types.SolarModeAny
				if !settings.GridExportSolar || block.maxExportRate < 0 {
					defaultSolarMode = types.SolarModeNoExport
				}
				nextState, _ := stepPhysics(startState, actionCandidate{
					batteryMode: types.BatteryModeLoad,
					solarMode:   defaultSolarMode,
				}, timeline[block.startIdx], settings, effRT)
				if nextState.soc >= maxStepUpMinSOC-socTargetTolerancePct {
					return false
				}
			}
		}
		if blockIdx == 0 && startState.soc >= almostFullSOC && !block.isHighestPrice && !hasVPPAhead {
			// 1. If solar already covers load in every interval of Block 0, BatteryModeLoad keeps the
			// nearly-full battery at ~100% SOC without idling in Standby. (On multi-hour or 24h flat blocks,
			// block.netSolarKWH >= 0 can still hide dark overnight intervals where Load would drain the battery.)
			if block.netSolarKWH >= 0 {
				hasNetLoadStep := false
				if solarRechargeAvoidance {
					for k := block.startIdx; k <= block.endIdx; k++ {
						if timeline[k].loadKWH > timeline[k].solarKWH+1e-6 {
							hasNetLoadStep = true
							break
						}
					}
				}
				if !hasNetLoadStep {
					return false
				}
			}
			// 2. Otherwise, holding a >=98% battery in Standby during an off-peak/shoulder block is only worthwhile if:
			//   (a) A more expensive block is ahead and intervening solar will not simply refill the battery
			//       back to 100% SOC for free (cumNetKWH < 0),
			//   (b) A sunny block is ahead with an export rate higher than the current import rate, or
			//   (c) Buy-All / Sell-All or NEM solar recharge avoidance makes holding at 100% SOC cheaper than cycling.
			hasUnrefilledPeakAhead := false
			hasProfitableSolarOverflowAhead := solarRechargeAvoidance
			canDirectSolarExport := settings.ManageTOUSchedules && !isFlatNEM
			canBatteryExport := settings.GridExportBatteries && settings.ManageTOUSchedules && !isFlatNEM
			var cumNetKWH float64
			for j := 1; j < len(blocks); j++ {
				cumNetKWH += blocks[j].netSolarKWH
				if blocks[j].maxImportRate > block.avgImportRate+priceMaterialityThresholdDollars && cumNetKWH < 0 {
					hasUnrefilledPeakAhead = true
				}
				if (canBatteryExport && blocks[j].maxBatteryExportRate > block.avgImportRate+priceMaterialityThresholdDollars) ||
					(settings.GridExportSolar && !blocks[j].buyAllSellAll &&
						blockHasExportableSolarAbove(blocks[j], timeline, canDirectSolarExport, block.avgImportRate+priceMaterialityThresholdDollars)) {
					hasProfitableSolarOverflowAhead = true
				}
			}
			if !hasUnrefilledPeakAhead && !hasProfitableSolarOverflowAhead {
				return false
			}
		}
		return true

	case blockActionLoad:
		return true
	}
	return true
}

// blockHasExportableSolarAbove reports whether block contains any interval with solar that can
// actually be exported to the grid at an export rate strictly above minExportRate. Under
// SolarModeAny (canDirectSolarExport == false), solar only exports when generation exceeds on-site
// load; under DirectSolarExport (canDirectSolarExport == true, i.e. ManageTOUSchedules && !flatNEM),
// the battery covers load so meaningful solar (>= minSignificantSolarKW) exports even when solar <= load.
func blockHasExportableSolarAbove(block timelineBlock, timeline []planInterval, canDirectSolarExport bool, minExportRate float64) bool {
	if len(timeline) == 0 {
		return false
	}
	startIdx := max(0, block.startIdx)
	endIdx := min(block.endIdx, len(timeline)-1)
	for k := startIdx; k <= endIdx; k++ {
		iv := timeline[k]
		if iv.exportRate <= minExportRate {
			continue
		}
		if iv.solarKWH > iv.loadKWH+minSolarGenerationKW*iv.durationHours {
			return true
		}
		if canDirectSolarExport && iv.solarKWH >= minSignificantSolarKW*iv.durationHours {
			return true
		}
	}
	return false
}

// blockSolarRechargeAvoidance reports whether holding in Standby on a non-peak solar block is
// justified because solar recharge under Buy-All / Sell-All or high-export Net Metering (e.g.,
// NEM 1.0/2.0) costs more than importing at block.minImportRate * modelRTE.
func blockSolarRechargeAvoidance(
	blockIdx int,
	block timelineBlock,
	blocks []timelineBlock,
	startState planState,
	timeline []planInterval,
	postHorizon postHorizonValuation,
	settings types.Settings,
	effRT float64,
) bool {
	if !settings.GridExportSolar || block.isHighestPrice {
		return false
	}
	chargeEff, dischargeEff, _ := startState.batteryModel.resolveEfficiencies(effRT)
	modelRTE := chargeEff * dischargeEff
	if block.buyAllSellAll {
		if !hasTimelineSolar(timeline) && !postHorizon.hasPostHorizonSolar && postHorizon.postHorizonSolarSurplusKWH <= 0 {
			return false
		}
		if postHorizon.maxImportRate() > block.minImportRate*modelRTE+priceEpsilonForEquality {
			return true
		}
		for j := blockIdx + 1; j < len(blocks); j++ {
			if blocks[j].maxImportRate > block.minImportRate*modelRTE+priceEpsilonForEquality {
				return true
			}
		}
		return false
	}
	_, ok := solarExportBeatsBatteryCycle(timeline, postHorizon, settings, block.minImportRate, chargeEff, dischargeEff)
	return ok
}

// standbyStepUpFloorCap evaluates why blockActionStandby may be allowed on blockIdx.
// It returns hasNonStepUpReason=true when VPP, solarRechargeAvoidance, or a higher future/post-horizon
// import or export rate independently justifies Standby (no step-up ceiling applies). Otherwise it
// returns maxStepUpMinSOC as the highest downstream minSOC (> block.minSOC) whose recharge cost
// justifies holding above that floor.
func standbyStepUpFloorCap(
	blockIdx int,
	block timelineBlock,
	blocks []timelineBlock,
	startState planState,
	timeline []planInterval,
	hasVPPAhead bool,
	solarRechargeAvoidance bool,
	knownPostHorizonRate float64,
	settings types.Settings,
	wear wearRates,
	effRT float64,
) (hasNonStepUpReason bool, maxStepUpMinSOC float64) {
	if hasVPPAhead || solarRechargeAvoidance || knownPostHorizonRate > block.minImportRate+priceEpsilonForEquality {
		return true, 0
	}
	chargeEff, dischargeEff, _ := startState.batteryModel.resolveEfficiencies(effRT)
	modelRTE := sanitizeRoundTripEfficiency(chargeEff * dischargeEff)
	canGridRecharge := settings.GridChargeBatteries && !startState.chargingDisabled
	isFlatNEM := settings.UtilityRateOptions.IsFlatNetMetering()
	canDirectSolarExport := settings.ManageTOUSchedules && !isFlatNEM
	canBatteryExport := settings.GridExportBatteries && settings.ManageTOUSchedules && !isFlatNEM
	for j := blockIdx + 1; j < len(blocks); j++ {
		if blocks[j].maxImportRate > block.minImportRate+priceEpsilonForEquality ||
			(canBatteryExport && blocks[j].maxBatteryExportRate > block.minImportRate+priceEpsilonForEquality) ||
			(settings.GridExportSolar && !blocks[j].buyAllSellAll &&
				blockHasExportableSolarAbove(blocks[j], timeline, canDirectSolarExport, block.minImportRate+priceEpsilonForEquality)) {
			return true, 0
		}
		if blocks[j].minSOC > block.minSOC+socTargetTolerancePct &&
			(!canGridRecharge || (blocks[j].maxImportRate+wear.gridChargePerKWH)/modelRTE >= block.minImportRate-priceEpsilonForEquality) {
			if blocks[j].minSOC > maxStepUpMinSOC {
				maxStepUpMinSOC = blocks[j].minSOC
			}
		}
	}
	return false, maxStepUpMinSOC
}

// computeInitialDeficitWait checks whether the previous action (lastAction) was already in a
// reserve deficit without charging. Because lastAction represents the preceding planning period
// (~20 minutes, roughly matching chargeCompletionBufferDuration), if the battery was already below
// its reserve floor on lastAction and did not charge, it has exhausted its 1-period deferral buffer
// and must begin charging immediately at step 0.
func computeInitialDeficitWait(initial planState, timeline []planInterval, lastAction *types.Action) time.Duration {
	if len(timeline) == 0 || initial.soc >= timeline[0].minSOC-initialReserveDriftTolerancePct {
		return 0
	}
	if lastAction != nil && lastAction.BatteryMode != types.BatteryModeChargeAny &&
		lastAction.ReserveSOC > lastAction.SystemStatus.BatterySOC+initialReserveDriftTolerancePct {
		return chargeCompletionBufferDuration
	}
	return 0
}

// validateCandidateTrajectory checks full-trajectory economic and dominance guardrails,
// rejecting dominated or unprofitable schedules early during Pass 1 and Pass 2 search.
func validateCandidateTrajectory(
	actions []actionCandidate,
	timeline []planInterval,
	settings types.Settings,
	wear wearRates,
	roundTripEff float64,
	initialState planState,
	initialDeficitWait time.Duration,
) (bool, string) {
	if len(actions) != len(timeline) {
		return false, "length mismatch"
	}
	states := make([]planState, len(timeline)+1)
	metrics := make([]intervalMetrics, len(timeline))
	states[0] = initialState

	for i := range timeline {
		states[i+1], metrics[i] = stepPhysics(states[i], actions[i], timeline[i], settings, roundTripEff)
	}

	return validateTrajectoryStates(actions, states, metrics, timeline, settings, wear, initialState, initialDeficitWait)
}

// validateTrajectoryStates checks full-trajectory economic and dominance guardrails on precomputed
// actions, states, and metrics without running stepPhysics or allocating slices.
func validateTrajectoryStates(
	actions []actionCandidate,
	states []planState,
	metrics []intervalMetrics,
	timeline []planInterval,
	settings types.Settings,
	wear wearRates,
	initialState planState,
	initialDeficitWait time.Duration,
) (bool, string) {
	if len(actions) != len(timeline) || len(states) != len(timeline)+1 || len(metrics) != len(timeline) {
		return false, "length mismatch"
	}

	var hasExport, hasSolarExport, hasCharge bool
	firstChargeIdx := -1
	for i := range actions {
		switch actions[i].batteryMode {
		case types.BatteryModeExport:
			hasExport = true
		case types.BatteryModeChargeAny:
			if !hasCharge {
				firstChargeIdx = i
				hasCharge = true
			}
		case types.BatteryModeLoad:
			if actions[i].solarMode == types.SolarModeExport {
				hasSolarExport = true
			}
		}
	}

	// 1. Export dominance and future-reserve checks:
	// - HoldThenCheaperExport: Holding battery energy in Standby at import rate I,
	//   only to export that battery energy later (before any recharge or full solar refill) at rate E < I - $0.005/kWh
	//   (or below the export gate when Standby imported from the grid).
	//   Discharging to cover load at i and exporting less at j is strictly superior.
	// - ExportThenCostlierHold: Exporting battery energy at rate E, only to sit in Standby above reserve
	//   later (before any recharge or full solar refill) at import rate I > E + $0.005/kWh.
	//   Saving that battery energy at i to cover load at j is strictly superior.
	// - ExportBelowFutureReserve: Exporting battery energy below a downstream interval's minSOC reserve floor
	//   before any profitable grid recharge or full solar refill can recover it.
	// marginalExportRate returns the export rate earned by the marginal kWh of battery discharge
	// during a BatteryModeExport interval: batteryExportRate whenever battery energy is directly
	// exported to the grid (batExportKWH > 0), or solar exportRate when battery discharge only
	// covers household load so rooftop solar can export (batExportKWH == 0 && solarExportKWH > 0).
	marginalExportRate := func(idx int) float64 {
		if metrics[idx].batExportKWH <= 1e-6 && metrics[idx].solarExportKWH > 1e-6 {
			return timeline[idx].exportRate
		}
		return timeline[idx].batteryExportRate
	}

	if hasExport || hasSolarExport {
		for i := range timeline {
			if actions[i].batteryMode == types.BatteryModeStandby &&
				actions[i].reason != types.ActionReasonVPPPrep &&
				actions[i].reason != types.ActionReasonVPPActive &&
				actions[i].reason != types.ActionReasonEVChargingStandby &&
				states[i].soc > timeline[i].minSOC+1.0 {
				standbyImportedFromGrid := metrics[i].gridImportKWH > minSolarGenerationKW*timeline[i].durationHours
				// Track the lowest SOC reached after Standby interval i so we can distinguish between exporting
				// net solar surplus added after Standby (states[j+1].soc >= minSOCSinceStandby, which only requires
				// exportRate >= importRate) versus exporting into the battery cushion that was held at grid-import
				// expense during Standby (states[j+1].soc < minSOCSinceStandby, which requires wear.exportGatePerKWH).
				minSOCSinceStandby := states[i+1].soc
				for j := i + 1; j < len(timeline); j++ {
					if actions[j].reason == types.ActionReasonVPPPrep || actions[j].reason == types.ActionReasonVPPActive {
						break
					}
					// Break if the trajectory hits a capacity boundary that decouples earlier and later decisions:
					// - Lower boundary: hitting the reserve floor (minSOC), or starting a new grid charge (ChargeAny).
					// - Upper boundary: rooftop solar refilling the battery to full (states[j+1].soc >= almostFullSOC
					//   with states[j+1].soc > states[j].soc, where states[j+1] is the ending SOC of interval j).
					//   Requiring states[j+1].soc > states[j].soc ensures we only break when solar actually refills
					//   the battery to >=98%, not when the battery was already sitting at >=98% in Standby.
					if states[j].soc <= max(timeline[i].minSOC, timeline[j].minSOC)+1.0 ||
						(actions[j].batteryMode == types.BatteryModeChargeAny && metrics[j].gridChargeKWH > minSignificantBatteryPowerKW*timeline[j].durationHours) ||
						(states[j+1].soc > states[j].soc && states[j+1].soc >= almostFullSOC) {
						break
					}
					if actions[j].batteryMode == types.BatteryModeExport {
						minExportDiff := -dominatedPeriodPriceGapDollars
						if standbyImportedFromGrid && states[j+1].soc < minSOCSinceStandby-socTargetTolerancePct {
							minExportDiff = wear.exportGatePerKWH - priceEpsilonForEquality
						}
						if marginalExportRate(j)-timeline[i].importRate < minExportDiff {
							return false, "HoldThenCheaperExport"
						}
					} else if actions[j].batteryMode == types.BatteryModeLoad &&
						actions[j].solarMode == types.SolarModeExport &&
						metrics[j].batSuppliedHomeKWH > minSignificantBatteryPowerKW*timeline[j].durationHours &&
						metrics[j].solarExportKWH > minSolarGenerationKW*timeline[j].durationHours {
						minExportDiff := -dominatedPeriodPriceGapDollars
						if standbyImportedFromGrid && states[j+1].soc < minSOCSinceStandby-socTargetTolerancePct {
							minExportDiff = wear.solarExportPerKWH - priceEpsilonForEquality
						}
						if timeline[j].exportRate-timeline[i].importRate < minExportDiff {
							return false, "HoldThenCheaperExport"
						}
					}
					if states[j+1].soc < minSOCSinceStandby {
						minSOCSinceStandby = states[j+1].soc
					}
					if states[j+1].soc <= max(timeline[i].minSOC, timeline[j].minSOC)+1.0 {
						break
					}
				}
			}

			if hasExport && actions[i].batteryMode == types.BatteryModeExport &&
				actions[i].reason != types.ActionReasonVPPActive {
				expRateI := marginalExportRate(i)
				for j := i + 1; j < len(timeline); j++ {
					if actions[j].reason == types.ActionReasonVPPPrep || actions[j].reason == types.ActionReasonVPPActive {
						break
					}
					// Reject exports that leave a subsequent interval below its reserve floor before a profitable
					// grid-recharge window (exportRate - importRate >= wear.exportGatePerKWH) or full solar refill.
					if settings.GridChargeBatteries && !initialState.chargingDisabled &&
						expRateI-timeline[j].importRate >= wear.exportGatePerKWH-priceEpsilonForEquality {
						break
					}
					if timeline[j].minSOC > timeline[i].minSOC && states[j].soc < timeline[j].minSOC-socTargetTolerancePct {
						return false, "ExportBelowFutureReserve"
					}
					if actions[j].batteryMode == types.BatteryModeChargeAny ||
						(states[j+1].soc > states[j].soc && states[j+1].soc >= almostFullSOC) {
						break
					}
					if actions[j].batteryMode == types.BatteryModeStandby &&
						states[j].soc > timeline[j].minSOC+1.0 {
						minExportDiff := -dominatedPeriodPriceGapDollars
						if metrics[j].gridImportKWH > minSolarGenerationKW*timeline[j].durationHours {
							minExportDiff = wear.exportGatePerKWH - priceEpsilonForEquality
						}
						if expRateI-timeline[j].importRate < minExportDiff {
							return false, "ExportThenCostlierHold"
						}
					}
				}
			}
		}
	}

	// 2. Unprofitable Grid Charge <-> Battery Export hurdle:
	// Whenever a trajectory charges from the grid and later dumps battery energy to the grid,
	// or dumps battery energy to the grid and later charges from the grid before a full solar refill,
	// the export rate must beat the grid charge rate by at least wear.exportGatePerKWH
	// (MinBatteryExportDifference when set, otherwise BatteryExportDegradation).
	if hasExport && hasCharge {
		hasPriorCharge := false
		var maxPriorChargeRate float64
		var preChargeSOC float64
		for i := range timeline {
			if actions[i].batteryMode == types.BatteryModeExport &&
				actions[i].reason != types.ActionReasonVPPActive &&
				actions[i].reason != types.ActionReasonVPPPrep &&
				metrics[i].batExportKWH > minSignificantBatteryPowerKW*timeline[i].durationHours &&
				hasPriorCharge {
				if timeline[i].batteryExportRate-maxPriorChargeRate < wear.exportGatePerKWH-priceEpsilonForEquality {
					return false, "UnprofitableGridChargeToExport"
				}
			}
			if actions[i].batteryMode == types.BatteryModeChargeAny &&
				actions[i].reason != types.ActionReasonVPPPrep &&
				actions[i].reason != types.ActionReasonVPPActive &&
				metrics[i].gridChargeKWH > minSignificantBatteryPowerKW*timeline[i].durationHours {
				if !hasPriorCharge {
					hasPriorCharge = true
					maxPriorChargeRate = timeline[i].importRate
					preChargeSOC = states[i].soc
				} else {
					if timeline[i].importRate > maxPriorChargeRate {
						maxPriorChargeRate = timeline[i].importRate
					}
					if states[i].soc < preChargeSOC {
						preChargeSOC = states[i].soc
					}
				}
			} else if hasPriorCharge &&
				(actions[i].reason == types.ActionReasonVPPPrep ||
					((actions[i].batteryMode != types.BatteryModeExport || actions[i].reason == types.ActionReasonVPPActive) &&
						states[i+1].soc < states[i].soc &&
						states[i+1].soc <= min(preChargeSOC, timeline[i].minSOC)+1.0)) {
				// Reset on mandatory VPP preparation windows (which decouple prior charges for the required
				// 100% VPP target) or once household load / active VPP discharge drains the battery back down
				// to (or below) both preChargeSOC and the period's minSOC floor. Requiring min(preChargeSOC, minSOC)
				// ensures that neither a temporary elevated minSOC reserve window nor partial daytime/non-mandatory-VPP
				// discharge down to preChargeSOC (while still sitting above minSOC) prematurely clears hasPriorCharge
				// while grid-charged energy remains available to export.
				hasPriorCharge = false
				maxPriorChargeRate = 0
				preChargeSOC = 0
			}
		}
		for i := range timeline {
			if actions[i].batteryMode == types.BatteryModeExport &&
				actions[i].reason != types.ActionReasonVPPActive &&
				metrics[i].batExportKWH > minSignificantBatteryPowerKW*timeline[i].durationHours {
				for j := i + 1; j < len(timeline); j++ {
					if actions[j].reason == types.ActionReasonVPPPrep || actions[j].reason == types.ActionReasonVPPActive {
						break
					}
					if actions[j].batteryMode == types.BatteryModeChargeAny &&
						metrics[j].gridChargeKWH > minSignificantBatteryPowerKW*timeline[j].durationHours {
						if timeline[i].batteryExportRate-timeline[j].importRate < wear.exportGatePerKWH-priceEpsilonForEquality {
							return false, "UnprofitableExportToGridCharge"
						}
					}
					// Once the battery refills to >= almostFullSOC (whether from solar or from a grid charge at j
					// that already passed the export gate check above), hitting full capacity decouples export i
					// from any subsequent grid charges after j.
					if states[j+1].soc > states[j].soc && states[j+1].soc >= almostFullSOC {
						break
					}
				}
			}
		}
	}

	// 3. Reserve deficit recovery enforcement:
	// Whenever grid charging is enabled and an interval i starts and ends below its active reserve floor
	// (timeline[i].minSOC - reserveDeficitChargeTolerancePct), the plan must actively charge (BatteryModeChargeAny)
	// in that interval unless:
	//   (a) Step i is controlled by a hard override (GridUnavailable, EVChargingStandby, VPPActive, VPPPrep), or
	//   (b) No unresolved earlier grid charge is blocking the grace window (i.e., we did not interrupt an
	//       active deficit charge or under-charge below timeline[i].minSOC without subsequently discharging
	//       to a reserve floor), and either charging begins within chargeCompletionBufferDuration of
	//       deficitStartIdx (respecting initialDeficitWait when the deficit started at step 0) or solar
	//       recovers timeline[i].minSOC within 2*chargeCompletionBufferDuration (1 additional 20-minute interval).
	// This rejects plans that stop charging before reaching minSOC or under-charge right into a reserve step-up,
	// while allowing plans that stay in continuous BatteryModeChargeAny when minSOC is physically unreachable
	// and allowing an unrelated earlier grid charge (e.g., overnight pre-charge followed by morning discharge)
	// to use the same solar-recovery grace window on a downstream reserve step-up as a non-charging plan.
	if len(timeline) > 0 && settings.GridChargeBatteries && !initialState.chargingDisabled {
		deficitStartIdx := -1
		var priorCharge priorChargeState
		initialSOC := initialState.soc
		initialMinSOC := timeline[0].minSOC
		for i := range timeline {
			if !timeline[i].isReserveDeficitStep(states[i], states[i+1], actions[i], initialSOC, initialMinSOC) {
				deficitStartIdx = -1
				priorCharge.update(actions[i], states[i], states[i+1], timeline[i], initialSOC, initialMinSOC)
				continue
			}
			if deficitStartIdx == -1 {
				deficitStartIdx = i
			}
			if !priorCharge.blocksDeficitGrace() {
				waitOffset := time.Duration(0)
				if deficitStartIdx == 0 {
					waitOffset = initialDeficitWait
				}
				if deficitStartIdx != 0 || waitOffset < chargeCompletionBufferDuration {
					deficitStartTime := timeline[deficitStartIdx].startTime
					if isDeficitRecoveredInBuffer(i, 0, actions, states, timeline, deficitStartTime, waitOffset, initialSOC, initialMinSOC) {
						priorCharge.update(actions[i], states[i], states[i+1], timeline[i], initialSOC, initialMinSOC)
						continue
					}
				}
				if i == 0 {
					if firstChargeIdx == -1 {
						return false, "DeficitNeverRecharged"
					}
					return false, "ExceededMaxReserveDeficitWait"
				}
			}
			return false, "UnrecoveredReserveDeficit"
		}
	}

	// 4. Abandoned pure pre-heat ChargeAny rejection:
	// Reject any contiguous ChargeAny run that ends before the end of the horizon with zero net SOC
	// gain while pre-heat stall was active, unless it is protected by a hard override (VPPPrep or
	// AlwaysChargeBelowThreshold) or a reserve deficit anywhere in the run. This prevents short
	// isolated pre-heat blocks (e.g., 05:48-06:00 before a multi-hour Standby/Load gap) from gaming
	// MorningBurstUsedHours without ever delivering battery charge.
	if hasCharge {
		for i := 0; i < len(timeline); {
			if actions[i].batteryMode != types.BatteryModeChargeAny {
				i++
				continue
			}
			runStart := i
			for i < len(timeline) && actions[i].batteryMode == types.BatteryModeChargeAny {
				i++
			}
			runEnd := i - 1
			if runEnd >= len(timeline)-1 {
				continue
			}
			if states[runStart].preHeatRemainingHours <= 1e-6 {
				continue
			}
			if states[runEnd+1].soc > states[runStart].soc+socTargetTolerancePct {
				continue
			}
			exempt := false
			for k := runStart; k <= runEnd; k++ {
				floorSOC := reserveDeficitFloorSOC(timeline[k].minSOC, initialState.soc, timeline[0].minSOC)
				if actions[k].reason == types.ActionReasonVPPPrep ||
					actions[k].reason == types.ActionReasonAlwaysChargeBelowThreshold ||
					states[k].soc < floorSOC || states[k+1].soc < floorSOC {
					exempt = true
					break
				}
			}
			if !exempt {
				return false, "AbandonedPurePreHeat"
			}
		}
	}

	return true, ""
}

// reserveDeficitFloorSOC returns the SOC threshold below which an interval with intervalMinSOC
// is considered in an actionable reserve deficit requiring grid recovery.
//
// Normally this is intervalMinSOC - reserveDeficitChargeTolerancePct (1.05%) so the planner
// cannot intentionally discharge or export below a future reserve step-up. However, when the
// battery is already resting at step 0 slightly below its current reserve (within
// initialReserveDriftTolerancePct = 5.05% due to overnight standby tare or ESS firmware
// hysteresis), we tolerate that existing passive drift on intervals at or below initialMinSOC
// rather than forcing ineffective nuisance grid charges.
func reserveDeficitFloorSOC(intervalMinSOC, initialSOC, initialMinSOC float64) float64 {
	strictFloor := intervalMinSOC - reserveDeficitChargeTolerancePct
	if intervalMinSOC <= initialMinSOC &&
		initialSOC < strictFloor &&
		initialSOC >= initialMinSOC-initialReserveDriftTolerancePct {
		return initialMinSOC - initialReserveDriftTolerancePct
	}
	return strictFloor
}

// isReserveDeficitExemptAction reports whether an interval action is exempt from
// reserve deficit grid-charge enforcement (either because it already charges from
// the grid or because a hard operational override controls the interval).
func isReserveDeficitExemptAction(act actionCandidate) bool {
	return act.batteryMode == types.BatteryModeChargeAny ||
		act.reason == types.ActionReasonGridUnavailable ||
		act.reason == types.ActionReasonEVChargingStandby ||
		act.reason == types.ActionReasonVPPActive ||
		act.reason == types.ActionReasonVPPPrep
}

// isReserveDeficitStep reports whether an interval starts and ends below its active
// reserve deficit floor without an exempt action (grid charging or a hard override).
func (it planInterval) isReserveDeficitStep(startState, endState planState, act actionCandidate, initialSOC, initialMinSOC float64) bool {
	floorSOC := reserveDeficitFloorSOC(it.minSOC, initialSOC, initialMinSOC)
	return startState.soc < floorSOC &&
		endState.soc < floorSOC &&
		!isReserveDeficitExemptAction(act)
}

// hasReserveDeficitStep reports whether any interval in b starts and ends in an
// unexempt reserve deficit across the precomputed actions and states.
func (b timelineBlock) hasReserveDeficitStep(acts []actionCandidate, states []planState, timeline []planInterval) bool {
	if len(timeline) == 0 || len(states) == 0 {
		return false
	}
	initialSOC := states[0].soc
	initialMinSOC := timeline[0].minSOC
	for tIdx := b.startIdx; tIdx <= b.endIdx; tIdx++ {
		if timeline[tIdx].isReserveDeficitStep(states[tIdx], states[tIdx+1], acts[tIdx], initialSOC, initialMinSOC) {
			return true
		}
	}
	return false
}

// isDeficitRecoveredInBuffer reports whether a deficit at actions[stepOffset]
// (corresponding to timeline[baseIdx+stepOffset]) starts charging within
// chargeCompletionBufferDuration of deficitStartTime (plus waitOffset) or recovers
// at or above timeline[baseIdx+stepOffset].minSOC within 2*chargeCompletionBufferDuration.
func isDeficitRecoveredInBuffer(
	stepOffset int,
	baseIdx int,
	actions []actionCandidate,
	states []planState,
	timeline []planInterval,
	deficitStartTime time.Time,
	waitOffset time.Duration,
	initialSOC float64,
	initialMinSOC float64,
) bool {
	requiredMinSOC := reserveDeficitFloorSOC(timeline[baseIdx+stepOffset].minSOC, initialSOC, initialMinSOC)
	for j := stepOffset + 1; j < len(actions); j++ {
		tIdx := baseIdx + j
		if timeline[tIdx].startTime.Sub(deficitStartTime)+waitOffset > chargeCompletionBufferDuration+time.Minute {
			break
		}
		if actions[j].batteryMode == types.BatteryModeChargeAny ||
			(timeline[tIdx].endTime.Sub(deficitStartTime)+waitOffset <= 2*chargeCompletionBufferDuration+time.Minute &&
				states[j+1].soc >= requiredMinSOC) {
			return true
		}
	}
	return false
}

// priorChargeState tracks whether a prior grid charge is still coupled to
// downstream reserve-deficit intervals. While active, the reserve-deficit
// grace window is blocked so the planner cannot stop a deficit charge early,
// under-charge right into a higher minSOC step-up, or discharge past a
// pre-peak Standby floor to exploit a downstream solar grace window.
//
// Once a non-export Load interval under net load actually exhausts the battery
// down to its active minSOC reserve floor (endState.soc <= minSOC + 0.1), the
// earlier grid charge has been fully consumed and physically decoupled from
// any later reserve step-up.
type priorChargeState struct {
	active         bool
	endedInDeficit bool
}

func (p *priorChargeState) update(act actionCandidate, startState, endState planState, it planInterval, initialSOC, initialMinSOC float64) {
	floorSOC := reserveDeficitFloorSOC(it.minSOC, initialSOC, initialMinSOC)
	if act.batteryMode == types.BatteryModeChargeAny {
		p.active = true
		p.endedInDeficit = endState.soc < floorSOC
		return
	}
	if !p.active {
		return
	}
	if endState.soc >= floorSOC {
		p.endedInDeficit = false
	}
	if !p.endedInDeficit &&
		act.batteryMode == types.BatteryModeLoad &&
		act.solarMode != types.SolarModeExport &&
		it.loadKWH > it.solarKWH+1e-6 &&
		endState.soc < startState.soc-1e-6 &&
		endState.soc <= it.minSOC+0.1 {
		*p = priorChargeState{}
	}
}

func (p priorChargeState) blocksDeficitGrace() bool {
	return p.active
}

// hasUnrecoveredBlockDeficit reports whether a simulated block (spanning blockLen steps starting at
// block.startIdx, optionally followed by buffer-window lookahead steps in checkActs/checkStates)
// contains any reserve deficit step that stays unrecovered past chargeCompletionBufferDuration.
func hasUnrecoveredBlockDeficit(
	block timelineBlock,
	blockLen int,
	checkActs []actionCandidate,
	checkStates []planState,
	timeline []planInterval,
	priorCharge priorChargeState,
	priorDeficitStartIdx int,
	initialDeficitWait time.Duration,
	initialSOC float64,
	initialMinSOC float64,
) bool {
	pc := priorCharge
	deficitStartIdx := priorDeficitStartIdx
	for idx := range blockLen {
		tIdx := block.startIdx + idx
		act := checkActs[idx]
		if !timeline[tIdx].isReserveDeficitStep(checkStates[idx], checkStates[idx+1], act, initialSOC, initialMinSOC) {
			deficitStartIdx = -1
		} else {
			if deficitStartIdx == -1 {
				deficitStartIdx = tIdx
			}
			waitOffset := time.Duration(0)
			if deficitStartIdx == 0 {
				waitOffset = initialDeficitWait
			}
			if pc.blocksDeficitGrace() ||
				(deficitStartIdx == 0 && waitOffset >= chargeCompletionBufferDuration) ||
				!isDeficitRecoveredInBuffer(idx, block.startIdx, checkActs, checkStates, timeline, timeline[deficitStartIdx].startTime, waitOffset, initialSOC, initialMinSOC) {
				return true
			}
		}
		pc.update(act, checkStates[idx], checkStates[idx+1], timeline[tIdx], initialSOC, initialMinSOC)
	}
	return false
}

// scoreCandidateTrajectory evaluates the exact physical economics, wear,
// VPP deficit score, and terminal battery valuation for a candidate action schedule.
func scoreCandidateTrajectory(
	actions []actionCandidate,
	timeline []planInterval,
	initial planState,
	vppEvents []vppAnchor,
	postHorizon postHorizonValuation,
	settings types.Settings,
	roundTripEff float64,
) (score float64, totalPhysicalCost float64, states []planState, metrics []intervalMetrics) {
	states = make([]planState, len(timeline)+1)
	metrics = make([]intervalMetrics, len(timeline))
	states[0] = initial
	optParams := settings.GetOptimizationParams()
	wear := getWearRates(settings, optParams)
	for i := range timeline {
		states[i+1], metrics[i] = stepPhysics(states[i], actions[i], timeline[i], settings, roundTripEff)
	}
	score, totalPhysicalCost = scoreTrajectoryStates(actions, states, metrics, timeline, initial, vppEvents, postHorizon, settings, wear, roundTripEff, nil)
	return score, totalPhysicalCost, states, metrics
}

// countUpcomingHigherPeaks returns the number of distinct materially higher-priced import peaks
// (capped at maxUpcomingHigherPeaksCount) occurring after timeline[idx] before any materially
// cheaper import rate or sustained net solar refill (>= 50% of battery capacity) resets the cycle.
// Exiting a peak requires the rate to drop back to <= baseRate + priceEpsilonForEquality so noisy
// hourly plateaus hovering near highThreshold are not double-counted.
func countUpcomingHigherPeaks(idx int, timeline []planInterval, capacityKWH float64) int {
	if idx < 0 || idx+1 >= len(timeline) {
		return 0
	}
	baseRate := timeline[idx].importRate
	highThreshold := baseRate + priceMaterialityThresholdDollars - priceEpsilonForEquality
	lowThreshold := baseRate - priceMaterialityThresholdDollars + priceEpsilonForEquality
	solarResetKWH := capacityKWH * 0.5
	peaks := 0
	inPeak := false
	var netSolarBalanceKWH float64
	for p := idx + 1; p < len(timeline); p++ {
		rate := timeline[p].importRate
		if rate <= lowThreshold {
			break
		}
		if rate >= highThreshold {
			if !inPeak {
				peaks++
				inPeak = true
				if peaks >= maxUpcomingHigherPeaksCount {
					break
				}
			}
			continue
		}
		if inPeak {
			if rate <= baseRate+priceEpsilonForEquality {
				inPeak = false
			} else {
				continue
			}
		}
		netSolarBalanceKWH = max(0.0, netSolarBalanceKWH+timeline[p].solarKWH-timeline[p].loadKWH)
		if solarResetKWH > 0 && netSolarBalanceKWH >= solarResetKWH {
			break
		}
	}
	return peaks
}

func populateUpcomingHigherPeaksInto(dst []int, timeline []planInterval, capacityKWH float64) []int {
	if cap(dst) < len(timeline) {
		dst = make([]int, len(timeline))
	} else {
		dst = dst[:len(timeline)]
	}
	for i := range timeline {
		dst[i] = countUpcomingHigherPeaks(i, timeline, capacityKWH)
	}
	return dst
}

// scoreTrajectoryStates evaluates the exact physical economics, wear, VPP deficit score, and
// terminal battery valuation from precomputed actions, states, and metrics without running stepPhysics.
// When upcomingHigherPeaks has length len(timeline), it is used for O(1) pre-peak tie-break lookups.
func scoreTrajectoryStates(
	actions []actionCandidate,
	states []planState,
	metrics []intervalMetrics,
	timeline []planInterval,
	initial planState,
	vppEvents []vppAnchor,
	postHorizon postHorizonValuation,
	settings types.Settings,
	wear wearRates,
	roundTripEff float64,
	upcomingHigherPeaks []int,
) (score float64, totalPhysicalCost float64) {
	hasPrecomputedPeaks := len(upcomingHigherPeaks) == len(timeline)
	var discountedPhysicalCost, wearSum, penaltySum, elapsedHours float64
	for i := range timeline {
		totalPhysicalCost += metrics[i].costDollars
		dur := max(0.0, timeline[i].durationHours)
		midHours := elapsedHours + 0.5*dur
		elapsedHours += dur
		discountedPhysicalCost += metrics[i].costDollars * horizonDiscountFactor(midHours)
		wearSum += stepWearCostDollars(actions[i], metrics[i], roundTripEff, wear)
		penaltySum += stepPenaltyCost(states[i+1], timeline[i])
		if metrics[i].batSuppliedHomeKWH > 1e-9 {
			var upcomingPeaks int
			if hasPrecomputedPeaks {
				upcomingPeaks = upcomingHigherPeaks[i]
			} else {
				upcomingPeaks = countUpcomingHigherPeaks(i, timeline, initial.capacityKWH)
			}
			if upcomingPeaks > 0 {
				penaltySum += metrics[i].batSuppliedHomeKWH * float64(upcomingPeaks) * prePeakDischargeTieBreakDollarsPerKWH
			}
		}
	}

	// Mandatory VPP deadline deficit score
	var vppDeficitSOC int
	if len(vppEvents) > 0 && settings.GridChargeBatteries && !initial.chargingDisabled {
		chargeEff, _, _ := initial.batteryModel.resolveEfficiencies(roundTripEff)
		for _, vpp := range vppEvents {
			if vpp.mandatory {
				for i := range timeline {
					if timeline[i].endTime.Equal(vpp.deadline) || (timeline[i].startTime.Before(vpp.deadline) && timeline[i].endTime.After(vpp.deadline)) {
						vppDeficitSOC += calculateVPPDeficitSOC(initial, states[i+1], vpp.deadline, chargeEff, settings.GridChargeBatteries, timeline)
					}
				}
			}
		}
	}

	termVal := calculateTerminalValuation(states[len(timeline)], postHorizon, settings, timeline, initial.capacityKWH, roundTripEff)

	score = discountedPhysicalCost + wearSum + penaltySum + termVal
	if vppDeficitSOC > 0 {
		// ensure we heavily penalize missing charging for a mandatory vpp event
		score += float64(vppDeficitSOC) * 1000.0
	}

	return score, totalPhysicalCost
}

// estimatePairedBlockStartState approximates the starting state of block b (stateB) after applying
// pt[0] at an earlier block a (a < b). This allows isBlockActionAllowed(b, ...) to evaluate pt[1]
// accurately before running a full trajectory simulation (e.g., allowing Export at b when Charge at a
// raises SOC above minSOC, or allowing a second Charge at b when Charge at a cannot physically reach
// 98% SOC on its own).
func estimatePairedBlockStartState(
	a, b int,
	pt [2]blockActionChoice,
	blocks []timelineBlock,
	currentChoices []blockActionChoice,
	currentStates []planState,
	initialState planState,
	roundTripEff float64,
	timeline []planInterval,
) planState {
	stateA := initialState
	if blocks[a].startIdx < len(currentStates) {
		stateA = currentStates[blocks[a].startIdx]
	}
	stateB := initialState
	if blocks[b].startIdx < len(currentStates) {
		stateB = currentStates[blocks[b].startIdx]
	}

	chargeEff, dischargeEff, dischargeFixedKW := initialState.batteryModel.resolveEfficiencies(roundTripEff)
	switch pt[0].actionType {
	case blockActionCharge:
		if pt[1].actionType == blockActionCharge {
			nameplateMaxChargeKW := resolveBatteryPowerKW(initialState.maxChargeKW, initialState.capacityKWH)
			maxGridImportKW := resolveGridLimitKW(initialState.maxGridImportKW)
			var maxChargeKWH float64
			remPreHeat := max(0.0, stateA.preHeatRemainingHours)
			if initialState.chargeRateModel.Learned && len(timeline) > blocks[a].endIdx {
				for k := blocks[a].startIdx; k <= blocks[a].endIdx; k++ {
					dH := timeline[k].durationHours
					if remPreHeat > 0 {
						used := min(dH, remPreHeat)
						remPreHeat -= used
						dH -= used
					}
					if dH <= 0 {
						continue
					}
					effKW := initialState.chargeRateModel.EffectiveMaxChargeKW(nameplateMaxChargeKW, timeline[k].tempMin6hC, timeline[k].hasTempMin6h)
					if maxGridImportKW > 0 && maxGridImportKW < effKW {
						effKW = maxGridImportKW
					}
					maxChargeKWH += effKW * dH
				}
			} else {
				maxChargeKW := nameplateMaxChargeKW
				if maxGridImportKW > 0 && maxGridImportKW < maxChargeKW {
					maxChargeKW = maxGridImportKW
				}
				activeHours := max(0.0, blocks[a].durationHours-remPreHeat)
				maxChargeKWH = maxChargeKW * activeHours
			}
			maxGainSOC := (maxChargeKWH * chargeEff / initialState.capacityKWH) * 100.0
			simSOCB := min(pt[0].targetSOC, stateA.soc+maxGainSOC)
			for k := a + 1; k < b; k++ {
				if currentChoices[k].actionType == blockActionLoad && blocks[k].netSolarKWH < 0 {
					drainKWH := -blocks[k].netSolarKWH/dischargeEff + dischargeFixedKW*blocks[k].durationHours
					drainSOC := (drainKWH / initialState.capacityKWH) * 100.0
					simSOCB = max(blocks[k].minSOC, simSOCB-drainSOC)
				}
			}
			stateB.soc = simSOCB
		} else {
			stateB.soc = max(stateB.soc, pt[0].targetSOC)
		}
	case blockActionStandby:
		socSaved := 0.0
		if blocks[a].endIdx+1 < len(currentStates) {
			socSaved = max(0.0, stateA.soc-currentStates[blocks[a].endIdx+1].soc)
		}
		stateB.soc = min(100.0, max(stateB.soc+socSaved, stateA.soc))
	case blockActionLoad:
		simSOCB := stateA.soc
		for k := a; k < b; k++ {
			if (k == a || currentChoices[k].actionType == blockActionLoad) && blocks[k].netSolarKWH < 0 {
				drainKWH := -blocks[k].netSolarKWH/dischargeEff + dischargeFixedKW*blocks[k].durationHours
				drainSOC := (drainKWH / initialState.capacityKWH) * 100.0
				simSOCB = max(blocks[k].minSOC, simSOCB-drainSOC)
			}
		}
		stateB.soc = min(stateB.soc, simSOCB)
	case blockActionExport:
		endASOC := stateA.soc
		if blocks[a].endIdx+1 < len(currentStates) {
			endASOC = currentStates[blocks[a].endIdx+1].soc
		}
		socDrop := max(0.0, endASOC-pt[0].targetSOC)
		stateB.soc = max(0.0, min(stateB.soc-socDrop, pt[0].targetSOC))
	}
	return stateB
}

// critiqueBlockPlan executes Pass 1 of the solver: starting from an all-Load baseline, it
// iteratively tests all valid single-block (O(M)) and paired-block (O(M^2)) modifications, adopting
// the best modification in each round until no modification improves total horizon score.
func critiqueBlockPlan(
	ctx context.Context,
	blocks []timelineBlock,
	timeline []planInterval,
	initialState planState,
	vppEvents []vppAnchor,
	postHorizon postHorizonValuation,
	settings types.Settings,
	currentStatus types.SystemStatus,
	lastAction *types.Action,
	initialDeficitWait time.Duration,
	history []types.EnergyStats,
	scratch *planSearchScratch,
) ([]blockActionChoice, float64) {
	if scratch == nil {
		scratch = newPlanSearchScratch(len(timeline), len(blocks))
	}
	scratch.topSkeletons = scratch.topSkeletons[:0]
	scratch.upcomingHigherPeaks = populateUpcomingHigherPeaksInto(scratch.upcomingHigherPeaks[:0], timeline, initialState.capacityKWH)
	scratch.upcomingPeaksCapKWH = initialState.capacityKWH
	optParams := settings.GetOptimizationParams()
	roundTripEff := resolveRoundTripEfficiency(optParams.RoundTripEfficiency, currentStatus)
	wear := getWearRates(settings, optParams)

	// Start with all blocks defaulting to self-consumption (blockActionLoad).
	currentChoices := make([]blockActionChoice, len(blocks))
	for b := range currentChoices {
		currentChoices[b] = blockActionChoice{actionType: blockActionLoad}
	}

	contiguousBlocks := len(blocks) > 0 && blocks[0].startIdx == 0 && blocks[len(blocks)-1].endIdx == len(timeline)-1
	for k := 0; contiguousBlocks && k < len(blocks); k++ {
		if blocks[k].startIdx < 0 || blocks[k].endIdx < blocks[k].startIdx || blocks[k].endIdx >= len(timeline) ||
			(k > 0 && blocks[k].startIdx != blocks[k-1].endIdx+1) {
			contiguousBlocks = false
		}
	}

	if cap(scratch.stepStatesBuf) < len(timeline)+1 {
		scratch.stepStatesBuf = make([]planState, len(timeline)+1)
	} else {
		scratch.stepStatesBuf = scratch.stepStatesBuf[:len(timeline)+1]
	}
	if cap(scratch.blockEntry) < len(blocks) {
		scratch.blockEntry = make([]planState, len(blocks))
	}
	blockEntryStates := scratch.blockEntry[:len(blocks)]
	if cap(scratch.blockDrained) < len(blocks) {
		scratch.blockDrained = make([]float64, len(blocks))
	}
	blockDrainedSOC := scratch.blockDrained[:len(blocks)]

	// ensureReserveRecoveryBlocks returns a copy of tc where any Load block k (excluding skipIdxA and skipIdxB)
	// containing a reserve deficit step that remains unrecovered past chargeCompletionBufferDuration (when grid
	// charging is enabled) is upgraded to a reserve recovery charge (blockActionCharge, targetSOC = blocks[k].minSOC),
	// and any previously added reserve-only recovery block whose deficit was eliminated by an upstream change is
	// reverted to blockActionLoad. When allowAvoidable is false, downstream deficits that were caused solely by
	// discharging battery energy in an earlier cheaper-or-equal Load block (where Standby is allowed) are left
	// unmasked so Pass 1 holds energy in Standby rather than cycling Load -> GridCharge at the same rate.
	ensureReserveRecoveryBlocks := func(tc []blockActionChoice, tcActs []actionCandidate, tcStates []planState, skipIdxA, skipIdxB int, allowAvoidable bool) ([]blockActionChoice, bool) {
		if !settings.GridChargeBatteries || initialState.chargingDisabled {
			return tc, false
		}
		hasPrecomputed := contiguousBlocks && len(tcActs) == len(timeline) && len(tcStates) == len(timeline)+1
		if hasPrecomputed {
			needCheck := false
			for k := range blocks {
				if k == skipIdxA || k == skipIdxB {
					continue
				}
				if tc[k].isReserveRecoveryCharge(blocks[k].minSOC) ||
					(tc[k].canUpgradeToReserveRecovery() && blocks[k].hasReserveDeficitStep(tcActs, tcStates, timeline)) {
					needCheck = true
					break
				}
			}
			if !needCheck {
				return tc, false
			}
		}

		simulateBlock := func(block timelineBlock, choice blockActionChoice, startState planState, priorDeficitStartIdx int, startPriorCharge priorChargeState) ([]actionCandidate, []planState, planState, int, priorChargeState) {
			expanded := expandBlockAction(scratch.blockActs, &scratch.tiedPositions, block, choice, startState, timeline, vppEvents, settings, currentStatus, lastAction, history)
			scratch.blockActs = expanded
			stepStates := scratch.stepStatesBuf[:len(expanded)+1]
			stepStates[0] = startState
			blockDeficitStartIdx := priorDeficitStartIdx
			pc := startPriorCharge
			deficitPriorCharge := startPriorCharge
			for idx, act := range expanded {
				tIdx := block.startIdx + idx
				stepStates[idx+1], _ = stepPhysics(stepStates[idx], act, timeline[tIdx], settings, roundTripEff)
				if !timeline[tIdx].isReserveDeficitStep(stepStates[idx], stepStates[idx+1], act, initialState.soc, timeline[0].minSOC) {
					blockDeficitStartIdx = -1
				} else if blockDeficitStartIdx == -1 {
					blockDeficitStartIdx = tIdx
					deficitPriorCharge = pc
				}
				pc.update(act, stepStates[idx], stepStates[idx+1], timeline[tIdx], initialState.soc, timeline[0].minSOC)
			}
			return expanded, stepStates, stepStates[len(expanded)], blockDeficitStartIdx, deficitPriorCharge
		}

		poolStart := scratch.choicePoolUsed
		tcRec := scratch.cloneChoices(tc)
		changed := false
		blockStartState := initialState
		var priorCharge priorChargeState
		deficitStartIdx := -1
		decoupleIdx := 0
		for k := range blocks {
			blockEntryStates[k] = blockStartState
			blockDrainedSOC[k] = 0
			wasRecoveryCharge := false
			if k != skipIdxA && k != skipIdxB && tcRec[k].isReserveRecoveryCharge(blocks[k].minSOC) {
				tcRec[k] = blockActionChoice{actionType: blockActionLoad}
				wasRecoveryCharge = true
			}
			expanded, stepStates, endState, blockDeficitStartIdx, deficitPriorCharge := simulateBlock(blocks[k], tcRec[k], blockStartState, deficitStartIdx, priorCharge)
			if k != skipIdxA && k != skipIdxB && tcRec[k].canUpgradeToReserveRecovery() {
				checkActs := expanded
				checkStates := stepStates
				if blockDeficitStartIdx != -1 &&
					!deficitPriorCharge.blocksDeficitGrace() &&
					blocks[k].endIdx+1 < len(timeline) {
					peekWait := time.Duration(0)
					if blockDeficitStartIdx == 0 {
						peekWait = initialDeficitWait
					}
					peekStartTime := timeline[blockDeficitStartIdx].startTime
					if (blockDeficitStartIdx != 0 || peekWait < chargeCompletionBufferDuration) &&
						timeline[blocks[k].endIdx+1].startTime.Sub(peekStartTime)+peekWait <= chargeCompletionBufferDuration+time.Minute {
						checkActs = append(scratch.peekActs[:0], expanded...)
						checkStates = append(scratch.peekStates[:0], stepStates...)
						peekState := endState
						for nextB := k + 1; nextB < len(blocks); nextB++ {
							if timeline[blocks[nextB].startIdx].startTime.Sub(peekStartTime)+peekWait > chargeCompletionBufferDuration+time.Minute {
								break
							}
							nextExp := expandBlockAction(scratch.nextBlockActs, &scratch.tiedPositions, blocks[nextB], tcRec[nextB], peekState, timeline, vppEvents, settings, currentStatus, lastAction, history)
							scratch.nextBlockActs = nextExp
							for idx, act := range nextExp {
								tIdx := blocks[nextB].startIdx + idx
								if timeline[tIdx].startTime.Sub(peekStartTime)+peekWait > chargeCompletionBufferDuration+time.Minute {
									break
								}
								peekState, _ = stepPhysics(peekState, act, timeline[tIdx], settings, roundTripEff)
								checkActs = append(checkActs, act)
								checkStates = append(checkStates, peekState)
							}
						}
						scratch.peekActs = checkActs
						scratch.peekStates = checkStates
					}
				}
				avoidableByEarlierHold := false
				if !allowAvoidable && k > 0 && blockStartState.soc < blocks[k].minSOC {
					var drainedCheaperSOC float64
					standbyChoice := blockActionChoice{actionType: blockActionStandby}
					for j := decoupleIdx; j < k; j++ {
						if blockDrainedSOC[j] > 0 &&
							blocks[j].avgImportRate <= blocks[k].minImportRate+priceEpsilonForEquality &&
							isBlockActionAllowed(j, blocks[j], standbyChoice, blocks, blockEntryStates[j], vppEvents, postHorizon, settings, currentStatus, timeline, lastAction) {
							drainedCheaperSOC += blockDrainedSOC[j]
						}
					}
					if drainedCheaperSOC >= blocks[k].minSOC-blockStartState.soc+socTargetTolerancePct {
						avoidableByEarlierHold = true
					}
				}
				if !avoidableByEarlierHold && hasUnrecoveredBlockDeficit(blocks[k], len(expanded), checkActs, checkStates, timeline, priorCharge, deficitStartIdx, initialDeficitWait, initialState.soc, timeline[0].minSOC) {
					cand := blockActionChoice{actionType: blockActionCharge, targetSOC: blocks[k].minSOC}
					if isBlockActionAllowed(k, blocks[k], cand, blocks, blockStartState, vppEvents, postHorizon, settings, currentStatus, timeline, lastAction) {
						tcRec[k] = cand
						if !wasRecoveryCharge {
							changed = true
						}
						expanded, stepStates, endState, blockDeficitStartIdx, _ = simulateBlock(blocks[k], tcRec[k], blockStartState, deficitStartIdx, priorCharge)
					} else if wasRecoveryCharge {
						changed = true
					}
				} else if wasRecoveryCharge {
					changed = true
				}
			}
			if (tcRec[k].actionType == blockActionLoad || (tcRec[k].actionType == blockActionStandby && tcRec[k].targetSOC > 0)) &&
				blockStartState.soc > endState.soc+socTargetTolerancePct {
				blockDrainedSOC[k] = blockStartState.soc - endState.soc
			}
			if tcRec[k].actionType == blockActionExport || endState.soc >= almostFullSOC {
				decoupleIdx = k + 1
			}
			for idx, act := range expanded {
				tIdx := blocks[k].startIdx + idx
				priorCharge.update(act, stepStates[idx], stepStates[idx+1], timeline[tIdx], initialState.soc, timeline[0].minSOC)
			}
			deficitStartIdx = blockDeficitStartIdx
			blockStartState = endState
		}
		if !changed {
			scratch.choicePoolUsed = poolStart
		}
		return tcRec, changed
	}

	// Evaluate the initial all-Load baseline. An all-Load schedule has no battery exports, so the only
	// reason it can fail validateCandidateTrajectory is an unrecovered reserve deficit (e.g. starting below
	// minSOC or encountering a downstream minSOC step-up). If invalid, immediately try repairing the baseline
	// with ensureReserveRecoveryBlocks so Pass 1 starts from a valid reserve-compliant schedule.
	baseActs, baseStates, baseMetrics := expandAndStepBlockPlanInto(scratch, currentChoices, blocks, initialState, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history)
	scratch.currentStates = append(scratch.currentStates[:0], baseStates...)
	baseValid, baseValidReason := validateTrajectoryStates(baseActs, baseStates, baseMetrics, timeline, settings, wear, initialState, initialDeficitWait)
	baseScore, _ := scoreTrajectoryStates(baseActs, baseStates, baseMetrics, timeline, initialState, vppEvents, postHorizon, settings, wear, roundTripEff, scratch.upcomingHigherPeaks)
	if !baseValid {
		scratch.resetVariants()
		if tcRec, ok := ensureReserveRecoveryBlocks(currentChoices, baseActs, baseStates, -1, -1, false); ok {
			recActs, recStates, recMetrics := expandAndStepBlockPlanInto(scratch, tcRec, blocks, initialState, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history)
			if recValid, recReason := validateTrajectoryStates(recActs, recStates, recMetrics, timeline, settings, wear, initialState, initialDeficitWait); recValid {
				copy(currentChoices, tcRec)
				scratch.currentStates = append(scratch.currentStates[:0], recStates...)
				baseScore, _ = scoreTrajectoryStates(recActs, recStates, recMetrics, timeline, initialState, vppEvents, postHorizon, settings, wear, roundTripEff, scratch.upcomingHigherPeaks)
				baseValid = true
				baseValidReason = recReason
			} else {
				log.Ctx(ctx).DebugContext(ctx, "plan baseline still invalid after forced recovery",
					slog.Bool("valid", recValid),
					slog.String("baseValidReason", recReason),
				)
			}
		}
	}
	currentStates := scratch.currentStates
	currentScore := math.MaxFloat64
	if baseValid {
		currentScore = baseScore
		scratch.recordSkeleton(currentChoices, currentScore)
	}

	// On high-export NEM / Buy-All-Sell-All solar sites where holding non-peak blocks in Standby
	// avoids round-trip cycling losses, blocks with no materially higher peak ahead (flat/narrow-spread
	// weekend horizons or 3+-block post-peak off-peak tails such as Friday evening -> Saturday) do not
	// trigger appendInterveningOffPeakHolds. 1- and 2-block Standby mutations from all-Load only shift
	// discharge into cheaper/discounted later blocks and get trapped in the all-Load local optimum.
	// Evaluate a single post-peak/flat Standby seed (stepping state forward block-by-block and only
	// flipping blocks with no higher peak ahead where solar recharge avoidance holds and SOC > reserve)
	// and adopt it when strictly better than the baseline by at least Pass 1's $0.001 improvement gate.
	hasSolarAvoidance := false
	for b := range blocks {
		if blockSolarRechargeAvoidance(b, blocks[b], blocks, initialState, timeline, postHorizon, settings, roundTripEff) {
			hasSolarAvoidance = true
			break
		}
	}
	if hasSolarAvoidance && len(blocks) > 0 {
		seedChoices := make([]blockActionChoice, len(blocks))
		standbyCand := blockActionChoice{actionType: blockActionStandby}
		seedState := initialState
		standbyBlocksInSeed := 0
		for b := range blocks {
			choice := blockActionChoice{actionType: blockActionLoad}
			hasPeakOrBatExportAhead := false
			for p := b + 1; p < len(blocks); p++ {
				if blocks[p].isHighestPrice ||
					(settings.GridExportBatteries && blocks[p].maxBatteryExportRate > blocks[b].avgImportRate+priceMaterialityThresholdDollars) {
					hasPeakOrBatExportAhead = true
					break
				}
			}
			if !blocks[b].isHighestPrice &&
				!hasPeakOrBatExportAhead &&
				seedState.soc > blocks[b].minSOC+reserveFloorToleranceSOC &&
				blockHasNetLoadInterval(blocks[b], timeline) &&
				blockSolarRechargeAvoidance(b, blocks[b], blocks, seedState, timeline, postHorizon, settings, roundTripEff) &&
				isBlockActionAllowed(b, blocks[b], standbyCand, blocks, seedState, vppEvents, postHorizon, settings, currentStatus, timeline, lastAction) {
				choice = standbyCand
				standbyBlocksInSeed++
			}
			seedChoices[b] = choice
			expanded := expandBlockAction(scratch.blockActs, &scratch.tiedPositions, blocks[b], choice, seedState, timeline, vppEvents, settings, currentStatus, lastAction, history)
			scratch.blockActs = expanded
			for idx, act := range expanded {
				seedState, _ = stepPhysics(seedState, act, timeline[blocks[b].startIdx+idx], settings, roundTripEff)
			}
		}
		// Only seed when 3+ blocks flip to Standby; 1- and 2-block Standby schedules are already
		// reachable by Pass 1's single and paired critique rounds alongside Export/Charge candidates.
		if standbyBlocksInSeed >= 3 {
			seedActs, seedStates, seedMetrics := expandAndStepBlockPlanInto(scratch, seedChoices, blocks, initialState, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history)
			seedValid, _ := validateTrajectoryStates(seedActs, seedStates, seedMetrics, timeline, settings, wear, initialState, initialDeficitWait)
			if !seedValid {
				scratch.resetVariants()
				if tcRec, ok := ensureReserveRecoveryBlocks(seedChoices, seedActs, seedStates, -1, -1, false); ok {
					recActs, recStates, recMetrics := expandAndStepBlockPlanInto(scratch, tcRec, blocks, initialState, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history)
					if recValid, _ := validateTrajectoryStates(recActs, recStates, recMetrics, timeline, settings, wear, initialState, initialDeficitWait); recValid {
						copy(seedChoices, tcRec)
						seedActs, seedStates, seedMetrics = recActs, recStates, recMetrics
						seedValid = true
					}
				}
			}
			if seedValid {
				seedScore, _ := scoreTrajectoryStates(seedActs, seedStates, seedMetrics, timeline, initialState, vppEvents, postHorizon, settings, wear, roundTripEff, scratch.upcomingHigherPeaks)
				scratch.recordSkeleton(seedChoices, seedScore)
				if !baseValid || seedScore <= currentScore-0.001 {
					copy(currentChoices, seedChoices)
					scratch.currentStates = append(scratch.currentStates[:0], seedStates...)
					currentStates = scratch.currentStates
					currentScore = seedScore
					baseValid = true
					baseValidReason = ""
				}
			}
		}
	}

	log.Ctx(ctx).DebugContext(ctx, "plan baseline evaluated",
		slog.Bool("valid", baseValid),
		slog.String("baseValidReason", baseValidReason),
		slog.Float64("baselineScoreDollars", currentScore),
	)

	// appendInterveningOffPeakHolds bridges 1-block and 2-block mutations across multi-block horizons.
	// When we test charging or holding in Standby at holdBlockIdx to prepare for a downstream peak block,
	// any intermediate Load blocks k (holdBlockIdx < k < limitIdx) would otherwise immediately discharge
	// that battery energy before the peak arrives. It appends up to two variants of tc to scratch.variantChoices:
	//   - Variant 1 (tcGate): Switches consecutive Load blocks k after holdBlockIdx to Standby only while
	//     their import rate does not clear `gate` over holdBlockIdx's rate (stopping at the first intermediate
	//     block that is expensive enough to profitably discharge, e.g. when a large battery can cover both a
	//     shoulder block and a peak block).
	//   - Variant 2 (tcAll): Switches ALL consecutive Load blocks k after holdBlockIdx (up to limitIdx) that
	//     sit ahead of a materially more expensive block p > k to Standby, preserving finite battery energy
	//     past intermediate shoulder blocks so it reaches the highest peak.
	appendInterveningOffPeakHolds := func(tc []blockActionChoice, holdBlockIdx, limitIdx int) {
		if holdBlockIdx+1 >= limitIdx || tc[holdBlockIdx+1].actionType != blockActionLoad {
			return
		}
		poolStart := scratch.choicePoolUsed
		tcGate := scratch.cloneChoices(tc)
		tcAll := scratch.cloneChoices(tc)
		changedGate := false
		changedAll := false
		allDiffersFromGate := false
		gateStopped := false
		isChargeBlock := tc[holdBlockIdx].actionType == blockActionCharge
		refCost := blocks[holdBlockIdx].avgImportRate
		gate := priceMaterialityThresholdDollars
		if isChargeBlock {
			refCost = blocks[holdBlockIdx].minImportRate
			gate = wear.arbitrageGatePerKWH
		}
		for k := holdBlockIdx + 1; k < limitIdx; k++ {
			if tc[k].actionType != blockActionLoad {
				break
			}
			hasHigherPeakAhead := false
			for p := k + 1; p < len(blocks); p++ {
				if blocks[p].maxImportRate > blocks[k].avgImportRate+priceMaterialityThresholdDollars ||
					(settings.GridExportBatteries && blocks[p].maxBatteryExportRate > blocks[k].avgImportRate+priceMaterialityThresholdDollars) {
					hasHigherPeakAhead = true
					break
				}
			}
			if !hasHigherPeakAhead {
				break
			}
			tcAll[k] = blockActionChoice{actionType: blockActionStandby}
			changedAll = true
			// continue to change gate in lockstep with all until // when we hit a
			// shoulder rate and then we stop changing gate but continue to change all
			// until the peak
			if !gateStopped && blocks[k].avgImportRate-refCost < gate {
				tcGate[k] = blockActionChoice{actionType: blockActionStandby}
				changedGate = true
			} else {
				gateStopped = true
				allDiffersFromGate = true
			}
		}
		if !changedGate && !changedAll {
			scratch.choicePoolUsed = poolStart
			return
		}
		if changedGate {
			scratch.variantChoices = append(scratch.variantChoices, tcGate)
		}
		if changedAll && (!changedGate || allDiffersFromGate) {
			scratch.variantChoices = append(scratch.variantChoices, tcAll)
		}
	}

	// Precompute per-block solar presence once so dark blocks do not generate redundant
	// blockActionDirectSolarExport candidates or paired trials.
	if cap(scratch.blockHasSolar) < len(blocks) {
		scratch.blockHasSolar = make([]bool, len(blocks))
	}
	blockHasSolar := scratch.blockHasSolar[:len(blocks)]
	clear(blockHasSolar)
	for b := range blocks {
		for k := blocks[b].startIdx; k <= blocks[b].endIdx; k++ {
			if timeline[k].solarKWH >= minSolarGenerationKW*timeline[k].durationHours {
				blockHasSolar[b] = true
				break
			}
		}
	}

	// predefine slices with large enough backing arrays
	candidateTypes := scratch.candidateTypes[:0]
	addCandidate := func(c blockActionChoice) {
		for _, existing := range candidateTypes {
			if sameBlockChoice(existing, c) {
				return
			}
		}
		candidateTypes = append(candidateTypes, c)
	}
	if cap(scratch.baseTrial) < len(currentChoices) {
		scratch.baseTrial = make([]blockActionChoice, len(currentChoices))
	}
	baseTrial := scratch.baseTrial[:len(currentChoices)]
	if cap(scratch.bestChoices) < len(currentChoices) {
		scratch.bestChoices = make([]blockActionChoice, len(currentChoices))
	}
	bestIterChoices := scratch.bestChoices[:len(currentChoices)]
	pairedTrials := scratch.pairedTrials[:0]
	addPairedTrial := func(pair [2]blockActionChoice) {
		for _, existing := range pairedTrials {
			if sameBlockChoice(existing[0], pair[0]) && sameBlockChoice(existing[1], pair[1]) {
				return
			}
		}
		pairedTrials = append(pairedTrials, pair)
	}
	// Iterative single-block & paired-block critique loop (up to 5 rounds).
	maxCritiqueIters := 5
	for iter := range maxCritiqueIters {
		bestIterScore := currentScore
		foundImprovement := false

		evaluateVariantBatch := func(skipA, skipB int) {
			numBase := len(scratch.variantChoices)
			for i := range numBase {
				trialChoices := scratch.variantChoices[i]
				trialActs, trialStates, trialMetrics := expandAndStepBlockPlanInto(scratch, trialChoices, blocks, initialState, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history)
				if tcRec, ok := ensureReserveRecoveryBlocks(trialChoices, trialActs, trialStates, skipA, skipB, false); ok {
					scratch.variantChoices = append(scratch.variantChoices, tcRec)
				}
				if valid, _ := validateTrajectoryStates(trialActs, trialStates, trialMetrics, timeline, settings, wear, initialState, initialDeficitWait); valid {
					score, _ := scoreTrajectoryStates(trialActs, trialStates, trialMetrics, timeline, initialState, vppEvents, postHorizon, settings, wear, roundTripEff, scratch.upcomingHigherPeaks)
					scratch.recordSkeleton(trialChoices, score)
					if score < bestIterScore-planScoreTieEpsilon {
						bestIterScore = score
						copy(bestIterChoices, trialChoices)
						scratch.bestStates = append(scratch.bestStates[:0], trialStates...)
						foundImprovement = true
					}
				}
			}
			for i := numBase; i < len(scratch.variantChoices); i++ {
				trialChoices := scratch.variantChoices[i]
				trialActs, trialStates, trialMetrics := expandAndStepBlockPlanInto(scratch, trialChoices, blocks, initialState, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history)
				if valid, _ := validateTrajectoryStates(trialActs, trialStates, trialMetrics, timeline, settings, wear, initialState, initialDeficitWait); valid {
					score, _ := scoreTrajectoryStates(trialActs, trialStates, trialMetrics, timeline, initialState, vppEvents, postHorizon, settings, wear, roundTripEff, scratch.upcomingHigherPeaks)
					scratch.recordSkeleton(trialChoices, score)
					if score < bestIterScore-planScoreTieEpsilon {
						bestIterScore = score
						copy(bestIterChoices, trialChoices)
						scratch.bestStates = append(scratch.bestStates[:0], trialStates...)
						foundImprovement = true
					}
				}
			}
		}

		// 1. Single-block trials: test replacing one block's action at a time.

		for b := range blocks {
			minSOC := blocks[b].minSOC
			blockStartState := initialState
			if blocks[b].startIdx < len(currentStates) {
				blockStartState = currentStates[blocks[b].startIdx]
			}
			canDirectSolarExport := settings.ManageTOUSchedules && settings.GridExportSolar && !blocks[b].buyAllSellAll && blockHasSolar[b]
			candidateTypes = candidateTypes[:0]
			addCandidate(blockActionChoice{actionType: blockActionLoad})
			addCandidate(blockActionChoice{actionType: blockActionStandby})
			if canDirectSolarExport {
				addCandidate(blockActionChoice{actionType: blockActionDirectSolarExport, targetSOC: minSOC})
			}
			addCandidate(blockActionChoice{actionType: blockActionCharge, targetSOC: 100})
			addCandidate(blockActionChoice{actionType: blockActionCharge, targetSOC: 75})
			addCandidate(blockActionChoice{actionType: blockActionCharge, targetSOC: 50})
			// Add relative coarse targets (+5% and +15%) above max(startSOC, minSOC) so Pass 1 can
			// discover small deficit top-ups before Pass 2 refines the exact targetSOC. Without a
			// small relative target, charging to a static 50%/75% floor before a sunny day overcharges
			// excess energy that only earns low solar export rates, causing Pass 1 to reject ChargeAny.
			chargeBaseSOC := max(blockStartState.soc, minSOC)
			smallRelTarget := math.Ceil(chargeBaseSOC + 5.0)
			if smallRelTarget > chargeBaseSOC+socTargetTolerancePct && smallRelTarget < 100.0 {
				addCandidate(blockActionChoice{actionType: blockActionCharge, targetSOC: smallRelTarget})
			}
			relTarget := math.Round((chargeBaseSOC+15.0)/5.0) * 5.0
			if relTarget > chargeBaseSOC+5.0 && relTarget < 100.0 {
				addCandidate(blockActionChoice{actionType: blockActionCharge, targetSOC: relTarget})
			}
			addCandidate(blockActionChoice{actionType: blockActionExport, targetSOC: minSOC, useSolarExportPrefix: false})
			addCandidate(blockActionChoice{actionType: blockActionExport, targetSOC: minSOC, useSolarExportPrefix: true})
			if minSOC > 0 {
				addCandidate(blockActionChoice{actionType: blockActionCharge, targetSOC: minSOC})
			}
			addExportFloorCandidates := func(floor float64) {
				if canDirectSolarExport {
					addCandidate(blockActionChoice{actionType: blockActionDirectSolarExport, targetSOC: floor})
				}
				addCandidate(blockActionChoice{actionType: blockActionExport, targetSOC: floor, useSolarExportPrefix: false})
				addCandidate(blockActionChoice{actionType: blockActionExport, targetSOC: floor, useSolarExportPrefix: true})
			}
			// Always include a midpoint export floor (e.g. 55%-60% when minSOC is 10%-20%, or 75% when minSOC is 50%)
			// even when minSOC is constant across the horizon, so Pass 1 can discover partial battery exports during
			// mid-peak export spikes without draining the battery to minSOC before the peak concludes.
			midExportFloor := math.Round(((minSOC+100.0)/2.0)/5.0) * 5.0
			if midExportFloor > minSOC+5.0 && midExportFloor < 100.0-5.0 {
				addExportFloorCandidates(midExportFloor)
			}
			// When a downstream block steps up minSOC (e.g. from 5% during peak to 20% or 85% post-peak) or an
			// earlier block holds battery energy in Standby (setting minSOCSinceStandby > minSOC),
			// validateCandidateTrajectory's ExportBelowFutureReserve / HoldThenCheaperExport /
			// UnrecoveredReserveDeficit checks can reject export candidates that drain all the way to minSOC.
			// Including each downstream minSOC step-up (covering >80% reserves too), standbyFloor, and coarse
			// floors {20, 40, 60, 80} ensures Pass 1 can discover a compliant delayed-start DirectSolarExport or
			// BatteryModeExport floor that Pass 2 can then fine-tune across minSOC..100%.
			hasHigherExportFloor := false
			for j := b + 1; j < len(blocks); j++ {
				if blocks[j].minSOC > minSOC+socTargetTolerancePct {
					hasHigherExportFloor = true
					if blocks[j].minSOC < 100.0-socTargetTolerancePct {
						addExportFloorCandidates(blocks[j].minSOC)
					}
				}
			}
			for j := 0; j < b; j++ {
				if currentChoices[j].actionType == blockActionStandby {
					hasHigherExportFloor = true
					if blocks[j].endIdx+1 < len(currentStates) {
						standbyFloor := math.Ceil(currentStates[blocks[j].endIdx+1].soc)
						if standbyFloor > minSOC+socTargetTolerancePct && standbyFloor < 100.0-socTargetTolerancePct {
							addExportFloorCandidates(standbyFloor)
						}
					}
				}
			}
			if hasHigherExportFloor {
				for _, coarseFloor := range []float64{20, 40, 60, 80} {
					if coarseFloor > minSOC+5.0 && math.Abs(coarseFloor-midExportFloor) > 5.0 {
						addExportFloorCandidates(coarseFloor)
					}
				}
			}
			// Allow Pass 1 to discover partial-Load Standby (discharge down to a floor, then hold
			// the remainder of the block in Standby) when a multi-interval block starts above
			// its reserve floor (e.g., entering a peak or pre-peak block that is too large to cover in
			// full without depleting energy needed for a downstream peak or minSOC step-up).
			// Also cover sunny-then-load blocks (netSolarKWH >= 0 with evening net-load intervals)
			// and narrow cushions (minSOC < startSOC <= minSOC + 5%) whenever a downstream minSOC
			// step-up exists, since full-block Standby is gated off above the step-up floor.
			// Include downstream minSOC step-ups, the midpoint of [minSOC, startSOC], and 10%-step coarse
			// floors deduplicated within 2% SOC so narrow cushions (e.g., 15%->31%) are always covered.
			allowPartialStandby := blocks[b].endIdx > blocks[b].startIdx &&
				((blocks[b].netSolarKWH < 0 && blockStartState.soc > minSOC+5.0) ||
					(hasHigherExportFloor && blockStartState.soc > minSOC+socTargetTolerancePct && blockHasNetLoadInterval(blocks[b], timeline)))
			if allowPartialStandby {
				var standbyFloorBuf [12]float64
				for _, floor := range appendAdaptiveStandbyFloorsInto(standbyFloorBuf[:0], b, blocks, minSOC, blockStartState.soc, true) {
					candidateTypes = append(candidateTypes, blockActionChoice{
						actionType: blockActionStandby,
						targetSOC:  floor,
					})
				}
			}
			for _, cand := range candidateTypes {
				// skip any candidates that are equal to the existing block
				if sameBlockChoice(cand, currentChoices[b]) {
					continue
				}
				if !isBlockActionAllowed(b, blocks[b], cand, blocks, blockStartState, vppEvents, postHorizon, settings, currentStatus, timeline, lastAction) {
					continue
				}
				copy(baseTrial, currentChoices)
				baseTrial[b] = cand

				// In addition to testing baseTrial directly, when cand charges or holds energy at block b,
				// also test variants that hold subsequent off-peak Load blocks in Standby so the energy is
				// not drained before the upcoming peak, as well as variants that recover any downstream
				// reserve deficits.
				scratch.resetVariants()
				scratch.variantChoices = append(scratch.variantChoices, baseTrial)
				if (cand.actionType == blockActionCharge && !cand.isReserveRecoveryCharge(minSOC)) ||
					cand.actionType == blockActionStandby {
					appendInterveningOffPeakHolds(baseTrial, b, len(blocks))
				}
				evaluateVariantBatch(b, -1)
			}
		}

		// 2. Paired-block trials: test coupled block modifications (a < b) that neither block would adopt alone,
		// such as pre-charging in block a to export in block b, holding in Standby in block a to export or charge
		// in block b, or splitting a large charge across two cheap blocks (a and b).
		canGridCharge := settings.GridChargeBatteries && !initialState.chargingDisabled
		canBatteryExport := settings.ManageTOUSchedules && settings.GridExportBatteries && !settings.UtilityRateOptions.IsFlatNetMetering()
		for a := 0; a < len(blocks)-1; a++ {
			for b := a + 1; b < len(blocks); b++ {
				minSOCA := blocks[a].minSOC
				minSOCB := blocks[b].minSOC
				midExportFloorB := math.Round(((minSOCB+100.0)/2.0)/5.0) * 5.0
				pairedTrials = pairedTrials[:0]
				if canBatteryExport {
					if canGridCharge {
						pairedTrials = append(pairedTrials,
							// Charge at a + Export at b
							[2]blockActionChoice{
								{actionType: blockActionCharge, targetSOC: 100},
								{actionType: blockActionExport, targetSOC: minSOCB, useSolarExportPrefix: false},
							},
							[2]blockActionChoice{
								{actionType: blockActionCharge, targetSOC: 100},
								{actionType: blockActionExport, targetSOC: minSOCB, useSolarExportPrefix: true},
							},
							[2]blockActionChoice{
								{actionType: blockActionCharge, targetSOC: 50},
								{actionType: blockActionExport, targetSOC: minSOCB, useSolarExportPrefix: false},
							},
							[2]blockActionChoice{
								{actionType: blockActionCharge, targetSOC: 50},
								{actionType: blockActionExport, targetSOC: minSOCB, useSolarExportPrefix: true},
							},
							// Export at a + Charge at b
							[2]blockActionChoice{
								{actionType: blockActionExport, targetSOC: minSOCA, useSolarExportPrefix: false},
								{actionType: blockActionCharge, targetSOC: 100},
							},
							[2]blockActionChoice{
								{actionType: blockActionExport, targetSOC: minSOCA, useSolarExportPrefix: true},
								{actionType: blockActionCharge, targetSOC: 100},
							},
							[2]blockActionChoice{
								{actionType: blockActionExport, targetSOC: minSOCA, useSolarExportPrefix: false},
								{actionType: blockActionCharge, targetSOC: 50},
							},
							[2]blockActionChoice{
								{actionType: blockActionExport, targetSOC: minSOCA, useSolarExportPrefix: true},
								{actionType: blockActionCharge, targetSOC: 50},
							},
							[2]blockActionChoice{
								{actionType: blockActionExport, targetSOC: minSOCA, useSolarExportPrefix: false},
								{actionType: blockActionCharge, targetSOC: minSOCB},
							},
							[2]blockActionChoice{
								{actionType: blockActionExport, targetSOC: minSOCA, useSolarExportPrefix: true},
								{actionType: blockActionCharge, targetSOC: minSOCB},
							},
						)
					}
					pairedTrials = append(pairedTrials,
						// Standby hold at a + Export at b
						[2]blockActionChoice{
							{actionType: blockActionStandby},
							{actionType: blockActionExport, targetSOC: minSOCB, useSolarExportPrefix: false},
						},
						[2]blockActionChoice{
							{actionType: blockActionStandby},
							{actionType: blockActionExport, targetSOC: minSOCB, useSolarExportPrefix: true},
						},
					)
				}
				if canGridCharge {
					pairedTrials = append(pairedTrials,
						// Multi-block charging: Charge at a + Charge at b.
						// Note on {Charge 100, Charge 75/50}: targetSOC on a block is a ceiling (expandBlockAction clamps
						// to the maximum SOC physically reachable during the block). When block a is short or inverter-power
						// limited (e.g. a 1-hour cheapest dynamic block that can only raise SOC from 20% to 40%), setting
						// targetSOC: 100 at a charges at full power for the entire cheapest hour, and targetSOC: 75/50 at b
						// finishes the partial charge in the second-cheapest block (or recharges after an intervening Load
						// block between a and b drained the battery).
						[2]blockActionChoice{
							{actionType: blockActionCharge, targetSOC: 100},
							{actionType: blockActionCharge, targetSOC: 100},
						},
						[2]blockActionChoice{
							{actionType: blockActionCharge, targetSOC: 100},
							{actionType: blockActionCharge, targetSOC: 75},
						},
						[2]blockActionChoice{
							{actionType: blockActionCharge, targetSOC: 50},
							{actionType: blockActionCharge, targetSOC: 100},
						},
						[2]blockActionChoice{
							{actionType: blockActionCharge, targetSOC: 100},
							{actionType: blockActionCharge, targetSOC: 50},
						},
						// Charge at a + Standby/Load at b
						[2]blockActionChoice{
							{actionType: blockActionCharge, targetSOC: 100},
							{actionType: blockActionStandby},
						},
						[2]blockActionChoice{
							{actionType: blockActionCharge, targetSOC: 75},
							{actionType: blockActionStandby},
						},
						[2]blockActionChoice{
							{actionType: blockActionCharge, targetSOC: 50},
							{actionType: blockActionStandby},
						},
						[2]blockActionChoice{
							{actionType: blockActionCharge, targetSOC: 100},
							{actionType: blockActionLoad},
						},
						[2]blockActionChoice{
							{actionType: blockActionCharge, targetSOC: 75},
							{actionType: blockActionLoad},
						},
						[2]blockActionChoice{
							{actionType: blockActionCharge, targetSOC: 50},
							{actionType: blockActionLoad},
						},
						// Standby/Load at a + Charge at b (Waiting to charge or shifting charge to cheaper block)
						[2]blockActionChoice{
							{actionType: blockActionStandby},
							{actionType: blockActionCharge, targetSOC: 100},
						},
						[2]blockActionChoice{
							{actionType: blockActionStandby},
							{actionType: blockActionCharge, targetSOC: 75},
						},
						[2]blockActionChoice{
							{actionType: blockActionStandby},
							{actionType: blockActionCharge, targetSOC: 50},
						},
						[2]blockActionChoice{
							{actionType: blockActionLoad},
							{actionType: blockActionCharge, targetSOC: 100},
						},
						[2]blockActionChoice{
							{actionType: blockActionLoad},
							{actionType: blockActionCharge, targetSOC: 75},
						},
						[2]blockActionChoice{
							{actionType: blockActionLoad},
							{actionType: blockActionCharge, targetSOC: 50},
						},
						// Multi-block reserve recharge: Charge at a + Charge at b
						[2]blockActionChoice{
							{actionType: blockActionCharge, targetSOC: minSOCA},
							{actionType: blockActionCharge, targetSOC: minSOCB},
						},
						// Standby hold at a + Reserve recharge at b
						[2]blockActionChoice{
							{actionType: blockActionStandby},
							{actionType: blockActionCharge, targetSOC: minSOCB},
						},
					)
				}
				// Standby/Load swap between a and b (shifting Standby hold to cheaper block)
				pairedTrials = append(pairedTrials,
					[2]blockActionChoice{
						{actionType: blockActionStandby},
						{actionType: blockActionLoad},
					},
					[2]blockActionChoice{
						{actionType: blockActionLoad},
						{actionType: blockActionStandby},
					},
				)
				// Partial-Load Standby at a + Standby at b: when block a is a pricier multi-interval net-load
				// block that cannot be full Load (e.g., due to a downstream minSOC step-up) and block b is a
				// cheaper downstream block currently draining battery in Load, allow Pass 1 to shift discharge
				// from b into a partial discharge at a.
				hasStepUpAfterA := false
				for j := a + 1; j < len(blocks); j++ {
					if blocks[j].minSOC > minSOCA+socTargetTolerancePct {
						hasStepUpAfterA = true
						break
					}
				}
				if currentChoices[b].actionType == blockActionLoad &&
					blocks[a].avgImportRate > blocks[b].avgImportRate+priceEpsilonForEquality &&
					blocks[a].endIdx > blocks[a].startIdx &&
					blocks[a].startIdx < len(currentStates) &&
					((blocks[a].netSolarKWH < 0 && currentStates[blocks[a].startIdx].soc > minSOCA+5.0) ||
						(hasStepUpAfterA && currentStates[blocks[a].startIdx].soc > minSOCA+socTargetTolerancePct && blockHasNetLoadInterval(blocks[a], timeline))) {
					var pairFloorBuf [6]float64
					for _, floor := range appendAdaptiveStandbyFloorsInto(pairFloorBuf[:0], a, blocks, minSOCA, currentStates[blocks[a].startIdx].soc, false) {
						pairedTrials = append(pairedTrials, [2]blockActionChoice{
							{actionType: blockActionStandby, targetSOC: floor},
							{actionType: blockActionStandby},
						})
					}
				}
				stateA := initialState
				if blocks[a].startIdx < len(currentStates) {
					stateA = currentStates[blocks[a].startIdx]
				}
				// Charge or full Standby at a + partial-Load Standby at b: when block b is a pricier
				// multi-interval net-load block (e.g., Off-Peak between Super Off-Peak and On-Peak) that
				// is too large to cover in full without depleting energy needed for a downstream peak or
				// minSOC step-up, allow Pass 1 to pair charging to 100% or holding in full Standby at a
				// with discharging down to a coarse floor in b and holding the rest.
				if blocks[b].avgImportRate > blocks[a].avgImportRate+priceEpsilonForEquality &&
					blocks[b].netSolarKWH < 0 &&
					blocks[b].endIdx > blocks[b].startIdx {
					for _, coarseFloor := range []float64{20, 40, 60, 80} {
						if coarseFloor > minSOCB+5.0 {
							pairedTrials = append(pairedTrials, [2]blockActionChoice{
								{actionType: blockActionCharge, targetSOC: 100},
								{actionType: blockActionStandby, targetSOC: coarseFloor},
							})
							if stateA.soc > coarseFloor+socTargetTolerancePct || blocks[a].netSolarKWH > 0 {
								pairedTrials = append(pairedTrials, [2]blockActionChoice{
									{actionType: blockActionStandby},
									{actionType: blockActionStandby, targetSOC: coarseFloor},
								})
							}
						}
					}
				}
				// Pair Charge(100%/50%) or Standby at a with DirectSolarExport at b when block b has solar and
				// profitable solar export (including minSOCB, midpoint, and exact downstream minSOC step-ups so
				// delayed-start solar export can be discovered alongside pre-charging/holding and fine-tuned in Pass 2).
				canDirectSolarExportB := settings.ManageTOUSchedules && settings.GridExportSolar &&
					!settings.UtilityRateOptions.IsFlatNetMetering() && !blocks[b].buyAllSellAll &&
					blockHasSolar[b] &&
					blockHasExportableSolarAbove(blocks[b], timeline, true, blocks[a].minImportRate+priceEpsilonForEquality)
				if canDirectSolarExportB {
					addDirectSolarExportPairs := func(floor float64) {
						addPairedTrial([2]blockActionChoice{
							{actionType: blockActionCharge, targetSOC: 100},
							{actionType: blockActionDirectSolarExport, targetSOC: floor},
						})
						addPairedTrial([2]blockActionChoice{
							{actionType: blockActionCharge, targetSOC: 50},
							{actionType: blockActionDirectSolarExport, targetSOC: floor},
						})
						addPairedTrial([2]blockActionChoice{
							{actionType: blockActionStandby},
							{actionType: blockActionDirectSolarExport, targetSOC: floor},
						})
					}
					addDirectSolarExportPairs(minSOCB)
					if midExportFloorB > minSOCB+5.0 && midExportFloorB < 100.0-5.0 {
						addDirectSolarExportPairs(midExportFloorB)
					}
					for j := b + 1; j < len(blocks); j++ {
						if blocks[j].minSOC > minSOCB+socTargetTolerancePct && blocks[j].minSOC < 100.0-socTargetTolerancePct {
							addDirectSolarExportPairs(blocks[j].minSOC)
						}
					}
				}
				// Try exporting down to the midpoint between minSOCB and 100% after charging or holding at a
				// so a mid-peak export at b can preserve half the battery for later peak load. (Export at a +
				// Charge at b does not need a midpoint trial here because block a already has its starting SOC
				// and tests midExportFloor in the single-block loop.)
				if canBatteryExport && midExportFloorB > minSOCB+5.0 && midExportFloorB < 100.0-5.0 {
					pairedTrials = append(pairedTrials,
						[2]blockActionChoice{
							{actionType: blockActionCharge, targetSOC: 100},
							{actionType: blockActionExport, targetSOC: midExportFloorB, useSolarExportPrefix: false},
						},
						[2]blockActionChoice{
							{actionType: blockActionCharge, targetSOC: 100},
							{actionType: blockActionExport, targetSOC: midExportFloorB, useSolarExportPrefix: true},
						},

						[2]blockActionChoice{
							{actionType: blockActionStandby},
							{actionType: blockActionExport, targetSOC: midExportFloorB, useSolarExportPrefix: false},
						},
						[2]blockActionChoice{
							{actionType: blockActionStandby},
							{actionType: blockActionExport, targetSOC: midExportFloorB, useSolarExportPrefix: true},
						},
					)
				}
				standbyFloorA := math.Ceil(stateA.soc)
				if standbyFloorA > minSOCB+socTargetTolerancePct && standbyFloorA < 100.0-socTargetTolerancePct {
					if canDirectSolarExportB {
						addPairedTrial([2]blockActionChoice{
							{actionType: blockActionStandby},
							{actionType: blockActionDirectSolarExport, targetSOC: standbyFloorA},
						})
					}
					if canBatteryExport {
						pairedTrials = append(pairedTrials,
							[2]blockActionChoice{
								{actionType: blockActionStandby},
								{actionType: blockActionExport, targetSOC: standbyFloorA, useSolarExportPrefix: false},
							},
							[2]blockActionChoice{
								{actionType: blockActionStandby},
								{actionType: blockActionExport, targetSOC: standbyFloorA, useSolarExportPrefix: true},
							},
						)
					}
				}
				// in the case of variable SOC, we try a bunch of different SOCs targets for export
				if canBatteryExport && len(settings.MinBatterySOCPeriods) > 0 {
					for _, coarseFloor := range []float64{20, 40, 60, 80} {
						if coarseFloor > minSOCB+5.0 && math.Abs(coarseFloor-midExportFloorB) > 5.0 {
							pairedTrials = append(pairedTrials,
								[2]blockActionChoice{
									{actionType: blockActionCharge, targetSOC: 100},
									{actionType: blockActionExport, targetSOC: coarseFloor, useSolarExportPrefix: false},
								},
								[2]blockActionChoice{
									{actionType: blockActionCharge, targetSOC: 100},
									{actionType: blockActionExport, targetSOC: coarseFloor, useSolarExportPrefix: true},
								},
								[2]blockActionChoice{
									{actionType: blockActionStandby},
									{actionType: blockActionExport, targetSOC: coarseFloor, useSolarExportPrefix: false},
								},
								[2]blockActionChoice{
									{actionType: blockActionStandby},
									{actionType: blockActionExport, targetSOC: coarseFloor, useSolarExportPrefix: true},
								},
							)
						}
						if coarseFloor > minSOCA+5.0 {
							pairedTrials = append(pairedTrials,
								[2]blockActionChoice{
									{actionType: blockActionExport, targetSOC: coarseFloor, useSolarExportPrefix: false},
									{actionType: blockActionCharge, targetSOC: 100},
								},
								[2]blockActionChoice{
									{actionType: blockActionExport, targetSOC: coarseFloor, useSolarExportPrefix: true},
									{actionType: blockActionCharge, targetSOC: 100},
								},
								[2]blockActionChoice{
									{actionType: blockActionExport, targetSOC: coarseFloor, useSolarExportPrefix: false},
									{actionType: blockActionCharge, targetSOC: minSOCB},
								},
								[2]blockActionChoice{
									{actionType: blockActionExport, targetSOC: coarseFloor, useSolarExportPrefix: true},
									{actionType: blockActionCharge, targetSOC: minSOCB},
								},
							)
						}
					}
				}
				for _, pt := range pairedTrials {
					// Skip paired trials that do not modify both blocks (already covered by single-block trials),
					// unless pt[0] is Charge/Standby and uses b > a+1 as the stop index for holdInterveningOffPeakBlocks
					// or a > 0 as the stop index for holding preceding Load blocks (0..a-1).
					sameA := sameBlockChoice(pt[0], currentChoices[a])
					sameB := sameBlockChoice(pt[1], currentChoices[b])
					if sameA && sameB {
						continue
					}
					if sameA && (b == a+1 || (pt[0].actionType != blockActionCharge && pt[0].actionType != blockActionStandby)) {
						continue
					}
					if sameB &&
						(b == a+1 || (pt[0].actionType != blockActionCharge && pt[0].actionType != blockActionStandby)) &&
						(a == 0 || pt[0].actionType != blockActionCharge) {
						continue
					}
					if !isBlockActionAllowed(a, blocks[a], pt[0], blocks, stateA, vppEvents, postHorizon, settings, currentStatus, timeline, lastAction) {
						continue
					}
					stateB := estimatePairedBlockStartState(a, b, pt, blocks, currentChoices, currentStates, initialState, roundTripEff, timeline)
					if !isBlockActionAllowed(b, blocks[b], pt[1], blocks, stateB, vppEvents, postHorizon, settings, currentStatus, timeline, lastAction) {
						continue
					}
					copy(baseTrial, currentChoices)
					baseTrial[a] = pt[0]
					baseTrial[b] = pt[1]
					scratch.resetVariants()
					scratch.variantChoices = append(scratch.variantChoices, baseTrial)
					// When testing a charge at block a > 0, also test holding in Standby across preceding Load blocks
					// (0..a-1) that are allowed to Standby so the battery does not drain to reserve at a lower rate
					// and force extra grid charging at a.
					if pt[0].actionType == blockActionCharge && a > 0 {
						poolStart := scratch.choicePoolUsed
						tcHold := scratch.cloneChoices(baseTrial)
						hasPrecedingLoad := false
						standbyCand := blockActionChoice{actionType: blockActionStandby}
						for k := 0; k < a; k++ {
							if tcHold[k].actionType != blockActionLoad {
								continue
							}
							stateK := initialState
							if blocks[k].startIdx < len(currentStates) {
								stateK = currentStates[blocks[k].startIdx]
							}
							if isBlockActionAllowed(k, blocks[k], standbyCand, blocks, stateK, vppEvents, postHorizon, settings, currentStatus, timeline, lastAction) {
								tcHold[k] = standbyCand
								hasPrecedingLoad = true
							}
						}
						if hasPrecedingLoad {
							scratch.variantChoices = append(scratch.variantChoices, tcHold)
						} else {
							scratch.choicePoolUsed = poolStart
						}
					}
					// Also test holding intervening cheaper Load blocks (a+1 .. b-1) in Standby so energy charged or held in a
					// does not discharge before reaching block b.
					if (pt[0].actionType == blockActionCharge && !pt[0].isReserveRecoveryCharge(minSOCA)) ||
						pt[0].actionType == blockActionStandby {
						appendInterveningOffPeakHolds(baseTrial, a, b)
					}
					// When block b is a Charge or Standby block, also test holding intervening cheaper Load blocks after b.
					if (pt[1].actionType == blockActionCharge && !pt[1].isReserveRecoveryCharge(minSOCB)) ||
						pt[1].actionType == blockActionStandby {
						appendInterveningOffPeakHolds(baseTrial, b, len(blocks))
					}
					evaluateVariantBatch(a, b)
				}
			}
		}

		if foundImprovement && (currentScore-bestIterScore >= 0.001) {
			savedDollars := currentScore - bestIterScore
			currentScore = bestIterScore
			copy(currentChoices, bestIterChoices)
			scratch.currentStates = append(scratch.currentStates[:0], scratch.bestStates...)
			currentStates = scratch.currentStates
			log.Ctx(ctx).DebugContext(ctx, "plan critique round accepted",
				slog.Int("round", iter+1),
				slog.Float64("newScoreDollars", currentScore),
				slog.Float64("costSavedDollars", savedDollars),
			)
		} else {
			break
		}
	}

	scratch.candidateTypes = candidateTypes[:0]
	scratch.pairedTrials = pairedTrials[:0]

	if currentScore == math.MaxFloat64 {
		curActs, curStates, _ := expandAndStepBlockPlanInto(scratch, currentChoices, blocks, initialState, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history)
		scratch.resetVariants()
		if tcRec, ok := ensureReserveRecoveryBlocks(currentChoices, curActs, curStates, -1, -1, true); ok {
			recActs, recStates, recMetrics := expandAndStepBlockPlanInto(scratch, tcRec, blocks, initialState, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history)
			if valid, _ := validateTrajectoryStates(recActs, recStates, recMetrics, timeline, settings, wear, initialState, initialDeficitWait); valid {
				copy(currentChoices, tcRec)
				currentScore, _ = scoreTrajectoryStates(recActs, recStates, recMetrics, timeline, initialState, vppEvents, postHorizon, settings, wear, roundTripEff, scratch.upcomingHigherPeaks)
			}
		}
	}

	if currentScore == math.MaxFloat64 {
		log.Ctx(ctx).WarnContext(ctx, "critiqueBlockPlan found no valid trajectory; falling back to baseline choices",
			slog.String("baseValidReason", baseValidReason),
		)
	}

	return currentChoices, currentScore
}

// coarseSOCGridInto appends coarse SOC candidates from minSOC to maxSOC into dst[:0], including minSOC
// and every multiple of 10% in (minSOC, maxSOC] so standard reserve boundaries (20%, 40%, 50%, etc.)
// are always evaluated even when minSOC is not a multiple of 10% (e.g. 5% or 25%).
// appendAdaptiveStandbyFloorsInto populates dst (up to its capacity) with deduplicated partial-Load
// Standby floor candidates for blockIdx: downstream minSOC step-ups, the midpoint of [minSOC, startSOC],
// and optional 10%-step coarse floors when includeCoarse is true.
func blockHasNetLoadInterval(block timelineBlock, timeline []planInterval) bool {
	for k := block.startIdx; k <= block.endIdx && k < len(timeline); k++ {
		if timeline[k].loadKWH > timeline[k].solarKWH+1e-6 {
			return true
		}
	}
	return false
}

func appendAdaptiveStandbyFloorsInto(
	dst []float64,
	blockIdx int,
	blocks []timelineBlock,
	minSOC, startSOC float64,
	includeCoarse bool,
) []float64 {
	floors := dst[:0]
	addFloor := func(floor float64) {
		if len(floors) >= cap(floors) ||
			floor <= minSOC+socTargetTolerancePct ||
			floor >= startSOC-socTargetTolerancePct {
			return
		}
		for _, existing := range floors {
			if math.Abs(existing-floor) <= 2.0 {
				return
			}
		}
		floors = append(floors, floor)
	}
	for j := blockIdx + 1; j < len(blocks); j++ {
		if blocks[j].minSOC > minSOC+socTargetTolerancePct {
			addFloor(blocks[j].minSOC)
		}
	}
	midFloor := math.Round(((minSOC+startSOC)/2.0)/5.0) * 5.0
	if midFloor <= minSOC+socTargetTolerancePct || midFloor >= startSOC-socTargetTolerancePct {
		midFloor = (minSOC + startSOC) / 2.0
	}
	addFloor(midFloor)
	if includeCoarse {
		for _, coarseFloor := range []float64{20, 30, 40, 50, 60, 70, 80} {
			addFloor(coarseFloor)
		}
	}
	return floors
}

func coarseSOCGridInto(dst []float64, minSOC, maxSOC float64) []float64 {
	grid := append(dst[:0], minSOC)
	firstTen := math.Ceil((minSOC+socTargetTolerancePct)/10.0) * 10.0
	for v := firstTen; v <= maxSOC; v += 10.0 {
		grid = append(grid, v)
	}
	if grid[len(grid)-1] < maxSOC-socTargetTolerancePct {
		grid = append(grid, maxSOC)
	}
	return grid
}

// optimizeBlockTargets executes Pass 2 of the solver: it refines the continuous targetSOC on winning
// Charge blocks and floorSOC on winning Export/Standby blocks via a coarse (10%) to fine (2%/5%) search,
// returning the refined block choices and raw optimized trajectory prior to step-0 finalization.
func optimizeBlockTargets(
	ctx context.Context,
	winningChoices []blockActionChoice,
	blocks []timelineBlock,
	timeline []planInterval,
	initial planState,
	vppEvents []vppAnchor,
	postHorizon postHorizonValuation,
	settings types.Settings,
	currentStatus types.SystemStatus,
	lastAction *types.Action,
	initialDeficitWait time.Duration,
	history []types.EnergyStats,
	scratch *planSearchScratch,
) ([]blockActionChoice, *planPath) {
	if scratch == nil {
		scratch = newPlanSearchScratch(len(timeline), len(blocks))
	}
	if len(scratch.upcomingHigherPeaks) != len(timeline) || scratch.upcomingPeaksCapKWH != initial.capacityKWH {
		scratch.upcomingHigherPeaks = populateUpcomingHigherPeaksInto(scratch.upcomingHigherPeaks[:0], timeline, initial.capacityKWH)
		scratch.upcomingPeaksCapKWH = initial.capacityKWH
	}
	optParams := settings.GetOptimizationParams()
	roundTripEff := resolveRoundTripEfficiency(optParams.RoundTripEfficiency, currentStatus)
	wear := getWearRates(settings, optParams)

	choices := make([]blockActionChoice, len(winningChoices))
	copy(choices, winningChoices)
	if cap(scratch.baseTrial) < len(choices) {
		scratch.baseTrial = make([]blockActionChoice, len(choices))
	}
	trialChoices := scratch.baseTrial[:len(choices)]

	// 1. Identify active Charge and Export (or DirectSolarExport) blocks in the winning Pass 1 plan.
	// Prefer blockActionExport when both are present, falling back to blockActionDirectSolarExport so
	// coupled Charge + DirectSolarExport plans also get joint 2D (C, E) refinement.
	chargeBlockIdx := -1
	chargeCount := 0
	exportBlockIdx := -1
	directSolarExportBlockIdx := -1
	for b := range blocks {
		if choices[b].actionType == blockActionCharge {
			chargeCount++
			if chargeBlockIdx == -1 {
				chargeBlockIdx = b
			}
		}
		if choices[b].actionType == blockActionExport && exportBlockIdx == -1 {
			exportBlockIdx = b
		}
		if choices[b].actionType == blockActionDirectSolarExport && directSolarExportBlockIdx == -1 {
			directSolarExportBlockIdx = b
		}
	}
	if exportBlockIdx == -1 {
		exportBlockIdx = directSolarExportBlockIdx
	}
	// If multiple Charge blocks exist and the first is a pure pre-heat block (no SOC gain above tolerance),
	// prefer the first Charge block that actually adds SOC for the 2D joint (C, E) search.
	if chargeCount > 1 && exportBlockIdx != -1 {
		if _, initStates, _ := expandAndStepBlockPlanInto(scratch, choices, blocks, initial, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history); len(initStates) > 0 {
			for b := range blocks {
				if choices[b].actionType != blockActionCharge || len(initStates) <= blocks[b].endIdx+1 {
					continue
				}
				if initStates[blocks[b].endIdx+1].soc > initStates[blocks[b].startIdx].soc+socTargetTolerancePct {
					chargeBlockIdx = b
					break
				}
			}
		}
	}

	// 2. Joint 2D search when the plan contains both a Charge block and an Export block.
	// Evaluating (C, E) pairs jointly ensures coupled intermediate optima (e.g., Charge to 60% and Export down to 30%,
	// or Export down to 55% before an overnight Charge) are discovered directly without one variable's initial value masking the other.
	fineOffsets := []float64{-8, -6, -5, -4, -2, 0, 2, 4, 5, 6, 8}
	if chargeBlockIdx != -1 && exportBlockIdx != -1 {
		minC := blocks[chargeBlockIdx].minSOC
		maxC := 100.0
		minE := blocks[exportBlockIdx].minSOC
		maxE := 100.0

		bestScore := math.MaxFloat64
		initialC := choices[chargeBlockIdx].targetSOC
		initialE := choices[exportBlockIdx].targetSOC
		bestC := initialC
		bestE := initialE
		bestBlockMinSOC := initialE

		computeExportBlockMinSOC := func(E float64, states []planState) float64 {
			blockMinSOC := E
			if len(states) > blocks[exportBlockIdx].endIdx+1 {
				blockMinSOC = states[blocks[exportBlockIdx].startIdx].soc
				for idx := blocks[exportBlockIdx].startIdx + 1; idx <= blocks[exportBlockIdx].endIdx+1; idx++ {
					if states[idx].soc < blockMinSOC {
						blockMinSOC = states[idx].soc
					}
				}
			}
			return blockMinSOC
		}

		isBetterJointPair := func(score, E float64, states []planState) (bool, float64) {
			blockMinSOC := computeExportBlockMinSOC(E, states)
			if score < bestScore-planScoreTieEpsilon {
				return true, blockMinSOC
			}
			if math.Abs(score-bestScore) <= planScoreTieEpsilon {
				dist := math.Abs(E - blockMinSOC)
				bestDist := math.Abs(bestE - bestBlockMinSOC)
				if dist < bestDist-socTargetTolerancePct || (math.Abs(dist-bestDist) <= socTargetTolerancePct && E > bestE) {
					return true, blockMinSOC
				}
			}
			return false, blockMinSOC
		}

		// Seed bestScore with Pass 1's winning (initialC, initialE) so non-10%-multiple floors
		// (e.g. an 85% downstream reserve or standbyFloor) can never be overwritten by a worse
		// coarse-grid candidate.
		startSOCAtCharge := -1.0
		if initActs, initStates, initMetrics := expandAndStepBlockPlanInto(scratch, choices, blocks, initial, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history); initActs != nil {
			if chargeBlockIdx < exportBlockIdx && len(initStates) > blocks[chargeBlockIdx].startIdx {
				startSOCAtCharge = initStates[blocks[chargeBlockIdx].startIdx].soc
			}
			if valid, _ := validateTrajectoryStates(initActs, initStates, initMetrics, timeline, settings, wear, initial, initialDeficitWait); valid {
				initScore, _ := scoreTrajectoryStates(initActs, initStates, initMetrics, timeline, initial, vppEvents, postHorizon, settings, wear, roundTripEff, scratch.upcomingHigherPeaks)
				bestScore = initScore
				bestBlockMinSOC = computeExportBlockMinSOC(initialE, initStates)
			}
		}

		// Coarse 10% 2D grid
		gridC := coarseSOCGridInto(scratch.coarseGridC, minC, maxC)
		scratch.coarseGridC = gridC
		gridE := coarseSOCGridInto(scratch.coarseGridE, minE, maxE)
		scratch.coarseGridE = gridE
		for _, C := range gridC {
			if startSOCAtCharge >= 0 && C > minC && C <= startSOCAtCharge+socTargetTolerancePct {
				continue
			}
			for _, E := range gridE {
				if bestScore < math.MaxFloat64 && C == initialC && E == initialE {
					continue
				}
				copy(trialChoices, choices)
				trialChoices[chargeBlockIdx].targetSOC = C
				trialChoices[exportBlockIdx].targetSOC = E

				acts, states, metrics := expandAndStepBlockPlanInto(scratch, trialChoices, blocks, initial, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history)
				valid, _ := validateTrajectoryStates(acts, states, metrics, timeline, settings, wear, initial, initialDeficitWait)
				if !valid {
					continue
				}
				score, _ := scoreTrajectoryStates(acts, states, metrics, timeline, initial, vppEvents, postHorizon, settings, wear, roundTripEff, scratch.upcomingHigherPeaks)
				if better, blockMinSOC := isBetterJointPair(score, E, states); better {
					bestScore = score
					bestC = C
					bestE = E
					bestBlockMinSOC = blockMinSOC
				}
			}
		}

		// Fine 2%/5% local refinement around (coarseC, coarseE)
		coarseC, coarseE := bestC, bestE
		prevC := math.NaN()
		for _, dC := range fineOffsets {
			C := min(maxC, max(minC, coarseC+dC))
			if C == prevC {
				continue
			}
			prevC = C
			prevE := math.NaN()
			for _, dE := range fineOffsets {
				E := min(100.0, max(minE, coarseE+dE))
				if E == prevE {
					continue
				}
				prevE = E
				if bestScore < math.MaxFloat64 && C == coarseC && E == coarseE {
					continue
				}
				copy(trialChoices, choices)
				trialChoices[chargeBlockIdx].targetSOC = C
				trialChoices[exportBlockIdx].targetSOC = E

				acts, states, metrics := expandAndStepBlockPlanInto(scratch, trialChoices, blocks, initial, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history)
				valid, _ := validateTrajectoryStates(acts, states, metrics, timeline, settings, wear, initial, initialDeficitWait)
				if !valid {
					continue
				}
				score, _ := scoreTrajectoryStates(acts, states, metrics, timeline, initial, vppEvents, postHorizon, settings, wear, roundTripEff, scratch.upcomingHigherPeaks)
				if better, blockMinSOC := isBetterJointPair(score, E, states); better {
					bestScore = score
					bestC = C
					bestE = E
					bestBlockMinSOC = blockMinSOC
				}
			}
		}

		choices[chargeBlockIdx].targetSOC = bestC
		choices[exportBlockIdx].targetSOC = bestE
		log.Ctx(ctx).DebugContext(ctx, "plan block charge and export targets optimized jointly",
			slog.Int("chargeBlockIdx", chargeBlockIdx),
			slog.Float64("chargeTargetSOC", bestC),
			slog.Int("exportBlockIdx", exportBlockIdx),
			slog.Float64("exportFloorSOC", bestE),
			slog.Float64("bestScoreDollars", bestScore),
			slog.Float64("initialChargeTargetSOC", initialC),
			slog.Float64("initialExportFloorSOC", initialE),
		)
	}

	// Single-block 1D line searches (coarse 10% -> fine 2%/5% refinement) across all Charge and Export blocks.
	// Seeding bestScore at choices[b].targetSOC preserves any joint 2D optimum while still optimizing additional blocks.
	// Run up to 2 passes so that when a downstream block's target is refined in pass 1 (e.g. a morning solar Charge
	// block stepping down from 100% to 98% to leave headroom for late-block solar), an earlier Charge block can
	// re-evaluate in pass 2 and drop unnecessary pre-charging.
	for range 2 {
		changed := false
		for b := range blocks {
			switch choices[b].actionType {
			case blockActionCharge:
				minC := blocks[b].minSOC
				maxC := 100.0
				bestScore := math.MaxFloat64
				initialC := choices[b].targetSOC
				bestC := initialC
				startSOCAtCharge := -1.0
				if initActs, initStates, initMetrics := expandAndStepBlockPlanInto(scratch, choices, blocks, initial, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history); len(initActs) > 0 {
					if len(initStates) > blocks[b].startIdx {
						startSOCAtCharge = initStates[blocks[b].startIdx].soc
					}
					if valid, _ := validateTrajectoryStates(initActs, initStates, initMetrics, timeline, settings, wear, initial, initialDeficitWait); valid {
						bestScore, _ = scoreTrajectoryStates(initActs, initStates, initMetrics, timeline, initial, vppEvents, postHorizon, settings, wear, roundTripEff, scratch.upcomingHigherPeaks)
					}
				}

				isBetterChargeTarget := func(score, C float64, acts []actionCandidate, states []planState) bool {
					if score < bestScore-planScoreTieEpsilon {
						return true
					}
					if math.Abs(score-bestScore) > planScoreTieEpsilon || C >= bestC {
						return false
					}
					// On exact score ties, do not shrink an active pure pre-heat block's targetSOC
					// down to startSOC+1% (which would cap hardware charging if pre-heating finishes
					// early and prevent PreHeatStallMinutes tracking). Keep at least startSOC+10%.
					if len(states) > blocks[b].endIdx+1 && len(acts) > blocks[b].endIdx {
						startSt := states[blocks[b].startIdx]
						endSt := states[blocks[b].endIdx+1]
						hasActiveCharge := false
						for k := blocks[b].startIdx; k <= blocks[b].endIdx; k++ {
							if acts[k].batteryMode == types.BatteryModeChargeAny {
								hasActiveCharge = true
								break
							}
						}
						isPurePreHeatCand := hasActiveCharge &&
							startSt.preHeatRemainingHours > 1e-6 &&
							endSt.preHeatRemainingHours < startSt.preHeatRemainingHours-1e-6 &&
							endSt.soc <= startSt.soc+socTargetTolerancePct
						if isPurePreHeatCand && C < min(100.0, startSt.soc+10.0) {
							return false
						}
					}
					return true
				}

				gridC := coarseSOCGridInto(scratch.coarseGridC, minC, maxC)
				scratch.coarseGridC = gridC
				for _, C := range gridC {
					if startSOCAtCharge >= 0 && C > minC && C <= startSOCAtCharge+socTargetTolerancePct {
						continue
					}
					if bestScore < math.MaxFloat64 && C == initialC {
						continue
					}
					copy(trialChoices, choices)
					trialChoices[b].targetSOC = C
					acts, states, metrics := expandAndStepBlockPlanInto(scratch, trialChoices, blocks, initial, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history)
					valid, _ := validateTrajectoryStates(acts, states, metrics, timeline, settings, wear, initial, initialDeficitWait)
					if !valid {
						continue
					}
					score, _ := scoreTrajectoryStates(acts, states, metrics, timeline, initial, vppEvents, postHorizon, settings, wear, roundTripEff, scratch.upcomingHigherPeaks)
					if isBetterChargeTarget(score, C, acts, states) {
						bestScore = score
						bestC = C
					}
				}
				// Fine 2%/5% search around coarseC, preferring lower targetSOC on exact ties.
				coarseC := bestC
				prevC := math.NaN()
				for _, dT := range fineOffsets {
					C := min(maxC, max(minC, coarseC+dT))
					if C == prevC {
						continue
					}
					prevC = C
					if bestScore < math.MaxFloat64 && C == coarseC {
						continue
					}
					copy(trialChoices, choices)
					trialChoices[b].targetSOC = C
					acts, states, metrics := expandAndStepBlockPlanInto(scratch, trialChoices, blocks, initial, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history)
					valid, _ := validateTrajectoryStates(acts, states, metrics, timeline, settings, wear, initial, initialDeficitWait)
					if !valid {
						continue
					}
					score, _ := scoreTrajectoryStates(acts, states, metrics, timeline, initial, vppEvents, postHorizon, settings, wear, roundTripEff, scratch.upcomingHigherPeaks)
					if isBetterChargeTarget(score, C, acts, states) {
						bestScore = score
						bestC = C
					}
				}
				if initialC != bestC {
					choices[b].targetSOC = bestC
					changed = true
					log.Ctx(ctx).DebugContext(ctx, "plan charge block target optimized",
						slog.Int("blockIdx", b),
						slog.Float64("targetSOC", bestC),
						slog.Float64("initialTargetSOC", initialC),
						slog.Float64("bestScoreDollars", bestScore),
					)
				}

			case blockActionExport, blockActionDirectSolarExport, blockActionStandby:
				minE := blocks[b].minSOC
				maxE := 100.0
				bestScore := math.MaxFloat64
				tInitActs, tInitStates, tInitMetrics := expandAndStepBlockPlanInto(scratch, choices, blocks, initial, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history)
				scratch.initActs = append(scratch.initActs[:0], tInitActs...)
				initActs := scratch.initActs
				var initStates []planState
				var initMetrics []intervalMetrics
				if len(initActs) > 0 {
					if valid, _ := validateTrajectoryStates(tInitActs, tInitStates, tInitMetrics, timeline, settings, wear, initial, initialDeficitWait); valid {
						bestScore, _ = scoreTrajectoryStates(tInitActs, tInitStates, tInitMetrics, timeline, initial, vppEvents, postHorizon, settings, wear, roundTripEff, scratch.upcomingHigherPeaks)
						scratch.initStates = append(scratch.initStates[:0], tInitStates...)
						initStates = scratch.initStates
						scratch.initMetrics = append(scratch.initMetrics[:0], tInitMetrics...)
						initMetrics = scratch.initMetrics
					}
				}
				initialE := choices[b].targetSOC
				standbyInTier2 := false
				allowCollapseToFullStandby := true
				if choices[b].actionType == blockActionStandby {
					if blocks[b].startIdx >= len(initStates) || len(timeline) == 0 || blocks[b].buyAllSellAll {
						// Under Buy-All / Sell-All, solar generation earns VoS whether exported or stored, while
						// solar recharging the battery incurs retail consumption charges plus round-trip efficiency
						// loss. Never shed Standby battery SOC just to "make room" for incoming solar.
						continue
					}
					startSOC := initStates[blocks[b].startIdx].soc
					if startSOC <= minE+socTargetTolerancePct {
						continue
					}
					maxE = min(100.0, math.Ceil(startSOC))
					// Respect the same downstream reserve step-up ceiling enforced by Pass 1 so Pass 2
					// cannot escalate a step-up-only partial-Load Standby floor above maxStepUpMinSOC
					// or collapse it back into full-block Standby.
					hasVPPAhead := false
					for _, vpp := range vppEvents {
						if blocks[b].startIdx < len(timeline) && vpp.eventStart.After(timeline[blocks[b].startIdx].startTime) {
							hasVPPAhead = true
							break
						}
					}
					blockStartSt := initStates[blocks[b].startIdx]
					solarAvoid := blockSolarRechargeAvoidance(b, blocks[b], blocks, blockStartSt, timeline, postHorizon, settings, roundTripEff)
					hasNonStepUpReason, maxStepUpMinSOC := standbyStepUpFloorCap(
						b, blocks[b], blocks, blockStartSt, timeline, hasVPPAhead, solarAvoid,
						postHorizon.maxImportRate(), settings, wear, roundTripEff,
					)
					if !hasNonStepUpReason && maxStepUpMinSOC > 0 {
						if maxStepUpMinSOC < maxE {
							maxE = maxStepUpMinSOC
						}
						allowCollapseToFullStandby = startSOC <= maxStepUpMinSOC+socTargetTolerancePct
						if maxE <= minE+socTargetTolerancePct {
							continue
						}
					}
					_, dischargeEff, _ := initial.batteryModel.resolveEfficiencies(roundTripEff)
					var tier1LoadKWH float64
					for _, slice := range postHorizon.postHorizonSlices {
						tier1LoadKWH += slice.loadKWH / dischargeEff
					}
					// Match calculateTerminalValuation's Tier 1 anchor: use the final interval's minSOC when
					// grid charging is enabled, or the lowest minSOC across the timeline when disabled.
					tier1BaseSOC := timeline[len(timeline)-1].minSOC
					if !settings.GridChargeBatteries || initial.chargingDisabled {
						tier1BaseSOC = timeline[0].minSOC
						for _, it := range timeline[1:] {
							if it.minSOC < tier1BaseSOC {
								tier1BaseSOC = it.minSOC
							}
						}
					}
					tier1CeilingSOC := tier1BaseSOC + (tier1LoadKWH/initial.capacityKWH)*100.0
					initEndSOC := initStates[len(initStates)-1].soc
					var solarGainSOC, cheaperDownstreamLoadKWH float64
					hitFullSolar := false
					for k := blocks[b].endIdx + 1; k < len(initActs) && k+1 < len(initStates); k++ {
						if initActs[k].batteryMode != types.BatteryModeChargeAny && initStates[k+1].soc > initStates[k].soc {
							solarGainSOC += initStates[k+1].soc - initStates[k].soc
							if initStates[k+1].soc >= almostFullSOC {
								hitFullSolar = true
							}
						}
						if k < len(initMetrics) &&
							initMetrics[k].batSuppliedHomeKWH > 1e-4 &&
							timeline[k].importRate < blocks[b].minImportRate-priceEpsilonForEquality {
							cheaperDownstreamLoadKWH += initMetrics[k].batSuppliedHomeKWH
						}
					}
					hasCheaperDownstreamLoad := cheaperDownstreamLoadKWH > 1e-4
					standbyInTier2 = !hitFullSolar && initEndSOC > tier1CeilingSOC+socTargetTolerancePct
					if initialE <= 0 {
						if solarGainSOC <= socTargetTolerancePct && !hasCheaperDownstreamLoad {
							continue
						}
						// Do not liquidate multi-day battery cushion sitting in Tier 2 of terminal valuation
						// (above the 4-hour postHorizonSlices Tier 1 window, where terminalSurplusDiscountFactor = 0.70
						// applies a 30% haircut meant to discourage grid overcharging) unless downstream solar caps at 100%
						// or a strictly cheaper downstream Load interval is already discharging battery (in which case
						// isBetterExportFloor still prevents reducing initEndSOC).
						if standbyInTier2 && !hasCheaperDownstreamLoad {
							continue
						}
						cheaperDownstreamLoadSOC := 0.0
						if initial.capacityKWH > 0 && dischargeEff > 0 {
							cheaperDownstreamLoadSOC = ((cheaperDownstreamLoadKWH / dischargeEff) / initial.capacityKWH) * 100.0
						}
						minE = max(minE, math.Floor(startSOC-(solarGainSOC+cheaperDownstreamLoadSOC)))
						if startSOC <= minE+socTargetTolerancePct {
							continue
						}
						initialE = maxE
					}
				}
				bestE := initialE
				bestBlockMinSOC := initialE
				if len(initStates) > blocks[b].endIdx+1 {
					bestBlockMinSOC = initStates[blocks[b].startIdx].soc
					for idx := blocks[b].startIdx + 1; idx <= blocks[b].endIdx+1; idx++ {
						if initStates[idx].soc < bestBlockMinSOC {
							bestBlockMinSOC = initStates[idx].soc
						}
					}
				}

				postHorizonMaxImport := postHorizon.maxImportRate()
				initHitFull := false
				if choices[b].actionType == blockActionStandby {
					for k := blocks[b].endIdx + 1; k < len(initActs) && k+1 < len(initStates); k++ {
						if initActs[k].batteryMode != types.BatteryModeChargeAny && initStates[k+1].soc >= almostFullSOC {
							initHitFull = true
							break
						}
					}
				}

				isBetterExportFloor := func(score, E float64, states []planState, metrics []intervalMetrics) (bool, float64) {
					if choices[b].actionType == blockActionStandby &&
						(choices[b].targetSOC <= 0 || E < initialE-socTargetTolerancePct) &&
						len(states) == len(initStates) && len(states) > blocks[b].endIdx+1 {
						endDropSOC := initStates[len(initStates)-1].soc - states[len(states)-1].soc
						// Never liquidate multi-day Tier 2 battery cushion by lowering ending SOC (shifting
						// discharge away from cheaper downstream Load keeps endDropSOC <= tolerance).
						if standbyInTier2 && endDropSOC > socTargetTolerancePct {
							return false, 0
						}
						// Use maxImportRate() rather than knownPostHorizonRate (a 4-hour average) so partial
						// Standby discharge does not drain SOC needed for a 1-hour post-horizon price spike.
						if blocks[b].minImportRate < postHorizonMaxImport-priceEpsilonForEquality &&
							endDropSOC > socTargetTolerancePct {
							return false, 0
						}
						// Ensure partial Load in a Standby block only sheds excess battery that would otherwise
						// remain unused at the end of the horizon (or be capped at 100% by solar), OR shifts
						// discharge away from strictly cheaper downstream Load intervals — never stealing
						// battery discharge from equal-price or more-expensive downstream Load/Export/Charge/SolarExport intervals.
						if !initHitFull {
							blockDropSOC := initStates[blocks[b].endIdx+1].soc - states[blocks[b].endIdx+1].soc
							if endDropSOC < blockDropSOC-socTargetTolerancePct {
								stoleFromSameOrPricier := false
								if len(metrics) == len(initMetrics) {
									for k := blocks[b].endIdx + 1; k < len(metrics); k++ {
										if initMetrics[k].batSuppliedHomeKWH-metrics[k].batSuppliedHomeKWH > 1e-4 &&
											timeline[k].importRate >= blocks[b].minImportRate-priceEpsilonForEquality {
											stoleFromSameOrPricier = true
											break
										}
										if initMetrics[k].batExportKWH-metrics[k].batExportKWH > 1e-4 &&
											timeline[k].batteryExportRate >= blocks[b].minImportRate-priceEpsilonForEquality {
											stoleFromSameOrPricier = true
											break
										}
										if metrics[k].gridChargeKWH-initMetrics[k].gridChargeKWH > 1e-4 &&
											(timeline[k].importRate+wear.gridChargePerKWH)/roundTripEff >= blocks[b].minImportRate-priceEpsilonForEquality {
											stoleFromSameOrPricier = true
											break
										}
										if initMetrics[k].solarExportKWH-metrics[k].solarExportKWH > 1e-4 &&
											timeline[k].exportRate >= blocks[b].minImportRate-priceEpsilonForEquality {
											stoleFromSameOrPricier = true
											break
										}
									}
								} else {
									stoleFromSameOrPricier = true
								}
								if stoleFromSameOrPricier {
									return false, 0
								}
							}
						}
					}
					blockMinSOC := E
					if len(states) > blocks[b].endIdx+1 {
						blockMinSOC = states[blocks[b].startIdx].soc
						for idx := blocks[b].startIdx + 1; idx <= blocks[b].endIdx+1; idx++ {
							if states[idx].soc < blockMinSOC {
								blockMinSOC = states[idx].soc
							}
						}
					}
					if score < bestScore-planScoreTieEpsilon {
						return true, blockMinSOC
					}
					if math.Abs(score-bestScore) <= planScoreTieEpsilon {
						dist := math.Abs(E - blockMinSOC)
						bestDist := math.Abs(bestE - bestBlockMinSOC)
						if dist < bestDist-socTargetTolerancePct || (math.Abs(dist-bestDist) <= socTargetTolerancePct && E > bestE) {
							return true, blockMinSOC
						}
					}
					return false, blockMinSOC
				}

				gridE := coarseSOCGridInto(scratch.coarseGridE, minE, maxE)
				scratch.coarseGridE = gridE
				canSkipInitialE := bestScore < math.MaxFloat64 && (choices[b].actionType != blockActionStandby || choices[b].targetSOC > 0)
				for _, E := range gridE {
					if canSkipInitialE && E == initialE {
						continue
					}
					copy(trialChoices, choices)
					trialChoices[b].targetSOC = E
					acts, states, metrics := expandAndStepBlockPlanInto(scratch, trialChoices, blocks, initial, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history)
					valid, _ := validateTrajectoryStates(acts, states, metrics, timeline, settings, wear, initial, initialDeficitWait)
					if !valid {
						continue
					}
					score, _ := scoreTrajectoryStates(acts, states, metrics, timeline, initial, vppEvents, postHorizon, settings, wear, roundTripEff, scratch.upcomingHigherPeaks)
					if better, blockMinSOC := isBetterExportFloor(score, E, states, metrics); better {
						bestScore = score
						bestE = E
						bestBlockMinSOC = blockMinSOC
					}
				}
				// Fine 2%/5% search around coarseE, preferring higher floorSOC on exact ties.
				coarseE := bestE
				prevE := math.NaN()
				for _, dF := range fineOffsets {
					E := min(maxE, max(minE, coarseE+dF))
					if E == prevE {
						continue
					}
					prevE = E
					if bestScore < math.MaxFloat64 && E == coarseE {
						continue
					}
					copy(trialChoices, choices)
					trialChoices[b].targetSOC = E
					acts, states, metrics := expandAndStepBlockPlanInto(scratch, trialChoices, blocks, initial, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history)
					valid, _ := validateTrajectoryStates(acts, states, metrics, timeline, settings, wear, initial, initialDeficitWait)
					if !valid {
						continue
					}
					score, _ := scoreTrajectoryStates(acts, states, metrics, timeline, initial, vppEvents, postHorizon, settings, wear, roundTripEff, scratch.upcomingHigherPeaks)
					if better, blockMinSOC := isBetterExportFloor(score, E, states, metrics); better {
						bestScore = score
						bestE = E
						bestBlockMinSOC = blockMinSOC
					}
				}
				if initialE != bestE {
					if choices[b].actionType == blockActionStandby && allowCollapseToFullStandby && bestE >= maxE-socTargetTolerancePct {
						choices[b].targetSOC = 0
					} else {
						choices[b].targetSOC = bestE
						changed = true
						log.Ctx(ctx).DebugContext(ctx, "plan export block target optimized",
							slog.Int("blockIdx", b),
							slog.Float64("floorSOC", bestE),
							slog.Float64("initialFloorSOC", initialE),
							slog.Float64("bestScoreDollars", bestScore),
						)
					}
				}
			}
		}
		if !changed {
			break
		}
	}

	// 3. Final trajectory execution and pre-heat-limited target alignment.
	winActs, winStates, winMetrics := expandAndStepBlockPlanInto(scratch, choices, blocks, initial, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history)
	score, totalPhys := scoreTrajectoryStates(winActs, winStates, winMetrics, timeline, initial, vppEvents, postHorizon, settings, wear, roundTripEff, scratch.upcomingHigherPeaks)

	finalActs := make([]actionCandidate, len(winActs))
	copy(finalActs, winActs)
	finalStates := make([]planState, len(winStates))
	copy(finalStates, winStates)
	finalMetrics := make([]intervalMetrics, len(winMetrics))
	copy(finalMetrics, winMetrics)

	// Align any active pre-heat-limited Charge block's targetSOC up to an immediately following
	// Charge block's optimized targetSOC so hardware does not cap SOC early if pre-heating finishes
	// faster than modeled. Each candidate alignment is expanded, validated, and only adopted when
	// it preserves the block's modeled end SOC (proving the block was pre-heat/rate-limited) and
	// does not worsen the trajectory score.
	for b := len(blocks) - 2; b >= 0; b-- {
		if choices[b].actionType != blockActionCharge || choices[b+1].actionType != blockActionCharge ||
			choices[b].targetSOC >= choices[b+1].targetSOC ||
			len(finalStates) <= blocks[b].endIdx+1 || len(finalActs) <= blocks[b].endIdx {
			continue
		}
		startSt := finalStates[blocks[b].startIdx]
		endSt := finalStates[blocks[b].endIdx+1]
		if choices[b].targetSOC <= startSt.soc+socTargetTolerancePct ||
			startSt.preHeatRemainingHours <= 1e-6 ||
			endSt.preHeatRemainingHours >= startSt.preHeatRemainingHours-1e-6 {
			continue
		}
		hasActiveCharge := false
		for k := blocks[b].startIdx; k <= blocks[b].endIdx; k++ {
			if finalActs[k].batteryMode == types.BatteryModeChargeAny {
				hasActiveCharge = true
				break
			}
		}
		if !hasActiveCharge {
			continue
		}
		copy(trialChoices, choices)
		trialChoices[b].targetSOC = choices[b+1].targetSOC
		aActs, aStates, aMetrics := expandAndStepBlockPlanInto(scratch, trialChoices, blocks, initial, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history)
		if len(aStates) <= blocks[b].endIdx+1 || aStates[blocks[b].endIdx+1].soc > endSt.soc+socTargetTolerancePct {
			continue
		}
		if valid, _ := validateTrajectoryStates(aActs, aStates, aMetrics, timeline, settings, wear, initial, initialDeficitWait); !valid {
			continue
		}
		aScore, aPhys := scoreTrajectoryStates(aActs, aStates, aMetrics, timeline, initial, vppEvents, postHorizon, settings, wear, roundTripEff, scratch.upcomingHigherPeaks)
		if aScore <= score+planScoreTieEpsilon {
			choices[b].targetSOC = trialChoices[b].targetSOC
			copy(finalActs, aActs)
			copy(finalStates, aStates)
			copy(finalMetrics, aMetrics)
			score, totalPhys = aScore, aPhys
		}
	}

	return choices, &planPath{
		actions:   finalActs,
		states:    finalStates,
		metrics:   finalMetrics,
		timeline:  timeline,
		vppEvents: vppEvents,
		totalCost: totalPhys,
		bestScore: score,
	}
}

func finalizeOptimizedPlanPath(
	ctx context.Context,
	choices []blockActionChoice,
	path *planPath,
	blocks []timelineBlock,
	timeline []planInterval,
	initial planState,
	vppEvents []vppAnchor,
	postHorizon postHorizonValuation,
	settings types.Settings,
	currentStatus types.SystemStatus,
	lastAction *types.Action,
	initialDeficitWait time.Duration,
	history []types.EnergyStats,
	scratch *planSearchScratch,
) *planPath {
	if path == nil {
		return nil
	}
	if scratch == nil {
		scratch = newPlanSearchScratch(len(timeline), len(blocks))
	}
	if len(scratch.upcomingHigherPeaks) != len(timeline) || scratch.upcomingPeaksCapKWH != initial.capacityKWH {
		scratch.upcomingHigherPeaks = populateUpcomingHigherPeaksInto(scratch.upcomingHigherPeaks[:0], timeline, initial.capacityKWH)
		scratch.upcomingPeaksCapKWH = initial.capacityKWH
	}
	optParams := settings.GetOptimizationParams()
	roundTripEff := resolveRoundTripEfficiency(optParams.RoundTripEfficiency, currentStatus)
	wear := getWearRates(settings, optParams)
	if cap(scratch.baseTrial) < len(choices) {
		scratch.baseTrial = make([]blockActionChoice, len(choices))
	}
	trialChoices := scratch.baseTrial[:len(choices)]
	finalActs := path.actions
	finalStates := path.states
	finalMetrics := path.metrics
	score := path.bestScore
	totalPhys := path.totalCost

	// Step-0 Load -> Standby hysteresis: when the previous poll (lastAction) was Load and the
	// optimizer wants to flip a pure-Standby Block 0 (either blockActionStandby, or a
	// blockActionCharge refined down to zero charging intervals) to Standby with the same solar
	// mode, require at least step0LoadToStandbyHysteresisDollars ($0.0025) of total-horizon score
	// improvement over keeping Load on Block 0 (when Load is valid). Checking hasChargeInBlock0
	// ensures hysteresis never cancels a scheduled blockActionCharge whose WaitingToCharge prefix
	// emits Standby at step 0 before charging later in Block 0.
	isPureStandbyBlock0 := len(blocks) > 0 && choices[0].actionType == blockActionStandby
	if len(blocks) > 0 && choices[0].actionType == blockActionCharge && blocks[0].endIdx < len(finalActs) {
		hasChargeInBlock0 := false
		for k := blocks[0].startIdx; k <= blocks[0].endIdx; k++ {
			if finalActs[k].batteryMode == types.BatteryModeChargeAny {
				hasChargeInBlock0 = true
				break
			}
		}
		isPureStandbyBlock0 = !hasChargeInBlock0
	}
	if lastAction != nil && len(blocks) > 0 && len(finalActs) > 0 && isPureStandbyBlock0 {
		prevMode := lastAction.BatteryMode
		currMode := finalActs[0].batteryMode
		sameSolar := lastAction.SolarMode == finalActs[0].solarMode || lastAction.SolarMode == types.SolarModeNoChange
		if prevMode == types.BatteryModeLoad && currMode == types.BatteryModeStandby && sameSolar {
			keepChoice := blockActionChoice{actionType: blockActionLoad}
			copy(trialChoices, choices)
			trialChoices[0] = keepChoice
			keepActs, keepStates, keepMetrics := expandAndStepBlockPlanInto(scratch, trialChoices, blocks, initial, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history)
			if len(keepActs) == len(finalActs) &&
				keepActs[0].batteryMode == types.BatteryModeLoad &&
				keepActs[0].solarMode == finalActs[0].solarMode {
				if valid, _ := validateTrajectoryStates(keepActs, keepStates, keepMetrics, timeline, settings, wear, initial, initialDeficitWait); valid {
					keepScore, keepPhys := scoreTrajectoryStates(keepActs, keepStates, keepMetrics, timeline, initial, vppEvents, postHorizon, settings, wear, roundTripEff, scratch.upcomingHigherPeaks)
					if keepScore-score < step0LoadToStandbyHysteresisDollars {
						log.Ctx(ctx).DebugContext(ctx, "plan step 0 hysteresis retained load mode",
							slog.Any("retainedMode", prevMode),
							slog.Any("candidateMode", currMode),
							slog.Float64("retainedScoreDollars", keepScore),
							slog.Float64("candidateScoreDollars", score),
							slog.Float64("scoreDeltaDollars", keepScore-score),
						)
						choices[0] = keepChoice
						copy(finalActs, keepActs)
						copy(finalStates, keepStates)
						copy(finalMetrics, keepMetrics)
						score = keepScore
						totalPhys = keepPhys
					}
				}
			}
		}
	}

	if len(blocks) > 0 && len(finalActs) > 0 {
		defaultSolarMode := types.SolarModeAny
		if !settings.GridExportSolar || blocks[0].maxExportRate < 0 {
			defaultSolarMode = types.SolarModeNoExport
		}
		step0Modes := []struct {
			name   string
			choice blockActionChoice
			cand   actionCandidate
		}{
			{"Load", blockActionChoice{actionType: blockActionLoad}, actionCandidate{batteryMode: types.BatteryModeLoad, solarMode: defaultSolarMode}},
			{"Standby", blockActionChoice{actionType: blockActionStandby}, actionCandidate{batteryMode: types.BatteryModeStandby, solarMode: defaultSolarMode}},
			{"ChargeAny", blockActionChoice{actionType: blockActionCharge, targetSOC: 100}, actionCandidate{batteryMode: types.BatteryModeChargeAny, solarMode: defaultSolarMode}},
			{"Export", blockActionChoice{actionType: blockActionExport, targetSOC: blocks[0].minSOC}, actionCandidate{batteryMode: types.BatteryModeExport, solarMode: defaultSolarMode}},
			{"DirectSolarExport", blockActionChoice{actionType: blockActionDirectSolarExport}, actionCandidate{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeExport}},
		}
		modeDeltas := make([]string, 0, len(step0Modes))
		for _, m := range step0Modes {
			copy(trialChoices, choices)
			trialChoices[0] = m.choice
			tActs, _, _ := expandAndStepBlockPlanInto(scratch, trialChoices, blocks, initial, timeline, vppEvents, settings, currentStatus, lastAction, roundTripEff, history)
			if len(tActs) > 0 {
				tActs[0] = m.cand
			}
			if cap(scratch.trialStates) < len(timeline)+1 {
				scratch.trialStates = make([]planState, len(timeline)+1)
			}
			tStates := scratch.trialStates[:len(timeline)+1]
			if cap(scratch.trialMetrics) < len(timeline) {
				scratch.trialMetrics = make([]intervalMetrics, len(timeline))
			}
			tMetrics := scratch.trialMetrics[:len(timeline)]
			tStates[0] = initial
			for i := range timeline {
				tStates[i+1], tMetrics[i] = stepPhysics(tStates[i], tActs[i], timeline[i], settings, roundTripEff)
			}
			scratch.trialStates = tStates
			scratch.trialMetrics = tMetrics
			sc, _ := scoreTrajectoryStates(tActs, tStates, tMetrics, timeline, initial, vppEvents, postHorizon, settings, wear, roundTripEff, scratch.upcomingHigherPeaks)
			modeDeltas = append(modeDeltas, fmt.Sprintf("%s:$%.3f(+$%.3f)", m.name, sc, max(0.0, sc-score)))
		}
		log.Ctx(ctx).DebugContext(ctx, "plan step 0 modes compared",
			slog.Float64("winningScoreDollars", score),
			slog.Any("step0ModeScores", modeDeltas),
		)
	}

	path.totalCost = totalPhys
	path.bestScore = score
	return path
}

// searchOptimalPlanBlocks is the two-pass timeline-block-based plan search engine.
// Pass 1 segments the 20-minute timeline into 6-10 timeline blocks and iteratively critiques
// single-block and paired-block action choices. Pass 2 tunes continuous targetSOC and floorSOC
// thresholds on the winning Charge and Export blocks.
func (c *Controller) searchOptimalPlanBlocks(
	ctx context.Context,
	timeline []planInterval,
	initial planState,
	vppEvents []vppAnchor,
	postHorizon postHorizonValuation,
	settings types.Settings,
	currentStatus types.SystemStatus,
	lastAction *types.Action,
	history []types.EnergyStats,
) *planPath {
	if len(timeline) == 0 {
		return &planPath{}
	}

	refTime := initial.time
	if !timeline[0].startTime.IsZero() {
		refTime = timeline[0].startTime
	}
	lastAction = sanitizeLastAction(lastAction, refTime)
	initial.maxChargeKW = resolveBatteryPowerKW(initial.maxChargeKW, initial.capacityKWH)
	initial.maxDischargeKW = resolveBatteryPowerKW(initial.maxDischargeKW, initial.capacityKWH)
	if initial.maxGridImportKW == 0 && currentStatus.MaxGridImportKW > 0 {
		initial.maxGridImportKW = currentStatus.MaxGridImportKW
	}
	if initial.maxGridExportKW == 0 && currentStatus.MaxGridExportKW > 0 {
		initial.maxGridExportKW = currentStatus.MaxGridExportKW
	}
	initial.maxGridImportKW = resolveGridLimitKW(initial.maxGridImportKW)
	initial.maxGridExportKW = resolveGridLimitKW(initial.maxGridExportKW)

	initialDeficitWait := computeInitialDeficitWait(initial, timeline, lastAction)

	// 1. Build timeline blocks
	blocks := buildTimelineBlocks(ctx, timeline, vppEvents, settings, currentStatus, history)
	log.Ctx(ctx).DebugContext(ctx, "plan timeline blocks built",
		slog.Int("timelineIntervals", len(timeline)),
		slog.Int("timelineBlocks", len(blocks)),
		slog.Float64("initialSOC", initial.soc),
	)

	if len(blocks) == 0 {
		return &planPath{}
	}

	scratch := newPlanSearchScratch(len(timeline), len(blocks))

	// 2. Pass 1: Critique loop
	winningChoices, winningScore := critiqueBlockPlan(ctx, blocks, timeline, initial, vppEvents, postHorizon, settings, currentStatus, lastAction, initialDeficitWait, history, scratch)

	// 3. Pass 2: Target SOC line search across the Pass 1 winner and top distinct runner-up skeletons,
	// comparing raw optimized scores before applying step-0 Load->Standby hysteresis once on the winner.
	bestChoices, bestPath := optimizeBlockTargets(ctx, winningChoices, blocks, timeline, initial, vppEvents, postHorizon, settings, currentStatus, lastAction, initialDeficitWait, history, scratch)
	for _, cand := range scratch.topSkeletons {
		if sameBlockSkeleton(cand.choices, winningChoices) {
			continue
		}
		if cand.score > winningScore+pass2RunnerUpMaxScoreGapDollars {
			break
		}
		candChoices, candPath := optimizeBlockTargets(ctx, cand.choices, blocks, timeline, initial, vppEvents, postHorizon, settings, currentStatus, lastAction, initialDeficitWait, history, scratch)
		if candPath != nil && candPath.bestScore < bestPath.bestScore-planScoreTieEpsilon {
			bestChoices = candChoices
			bestPath = candPath
		}
	}
	return finalizeOptimizedPlanPath(ctx, bestChoices, bestPath, blocks, timeline, initial, vppEvents, postHorizon, settings, currentStatus, lastAction, initialDeficitWait, history, scratch)
}
