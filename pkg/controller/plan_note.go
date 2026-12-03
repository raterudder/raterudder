package controller

import (
	"context"
	"math"
	"time"

	"github.com/raterudder/raterudder/pkg/feats"
	"github.com/raterudder/raterudder/pkg/types"
)

var ffPlanNotes = feats.Bool("planNotes", true)

const (
	minPlanNoteUncoveredPeakKWH    = 0.5
	minPlanNoteSolarRefillKWH      = 0.5
	minPlanNoteSolarSOCGainPct     = 15.0
	maxPlanNoteSolarStartAboveRes  = 15.0
	minPlanNotePartialChargeGain   = 5.0
	maxPlanNotePartialChargeSOC    = 90.0
	minPlanNoteSavingsDollars      = 0.01
	horizonEdgeTruncationLeadHours = 12 * time.Hour
)

// detectPlanNote evaluates the winning plan trajectory and returns at most one
// high-priority structured PlanNote explaining a non-obvious strategic decision
// (e.g., skipping peak pre-charge, relying on forecasted solar, skipping battery
// export, or capping a pre-charge below 100%).
//
// Summary and Description are intentionally left empty here so json omitempty
// keeps prose out of Firestore; the server populates them on read.
func detectPlanNote(
	ctx context.Context,
	winningPath *planPath,
	timeline []planInterval,
	initialStatus types.SystemStatus,
	immediateReason types.ActionReason,
	settings types.Settings,
	now time.Time,
) *types.PlanNote {
	if !ffPlanNotes.Enabled(ctx) {
		return nil
	}
	if winningPath == nil || len(winningPath.actions) == 0 || len(winningPath.states) == 0 || len(timeline) == 0 {
		return nil
	}
	if settings.Pause ||
		initialStatus.EmergencyMode ||
		initialStatus.GridUnavailable ||
		initialStatus.VPPActive ||
		initialStatus.BatteryChargingDisabled {
		return nil
	}
	switch immediateReason {
	case types.ActionReasonEmergencyMode,
		types.ActionReasonGridUnavailable,
		types.ActionReasonVPPActive,
		types.ActionReasonVPPPrep,
		types.ActionReasonHasAlarms,
		types.ActionReasonMissingBattery:
		return nil
	}

	planDisplayEnd := now.Add(time.Duration(maxPlanningHorizonHours) * time.Hour)
	limit := min(len(winningPath.actions), len(timeline))
	for limit > 0 && !timeline[limit-1].startTime.Before(planDisplayEnd) {
		limit--
	}
	if limit < 2 {
		return nil
	}

	batteryModel := winningPath.states[0].batteryModel
	optParams := settings.GetOptimizationParams()
	chargeEff, dischargeEff, dischargeFixedKW := batteryModel.resolveEfficiencies(optParams.RoundTripEfficiency)

	peakStartIdx, peakEndIdx, hasPeak := findNextPeakBlock(timeline, limit)

	// Priority 1 & 2: Upcoming peak with no pre-peak grid charge scheduled
	if hasPeak && settings.GridChargeBatteries {
		hasPrePeakCharge := false
		cheapestPrePeakRate := timeline[0].importRate
		var prePeakSolarKWH float64
		for i := 0; i < peakStartIdx; i++ {
			if winningPath.actions[i].batteryMode == types.BatteryModeChargeAny {
				hasPrePeakCharge = true
			}
			if timeline[i].importRate < cheapestPrePeakRate {
				cheapestPrePeakRate = timeline[i].importRate
			}
			prePeakSolarKWH += timeline[i].expectedSolarKWH
		}

		var peakImportKWH, peakActiveHours, peakImportCost float64
		for i := peakStartIdx; i < peakEndIdx; i++ {
			if i < len(winningPath.metrics) && winningPath.metrics[i].gridImportKWH > 0 {
				imp := winningPath.metrics[i].gridImportKWH
				peakImportKWH += imp
				peakImportCost += imp * timeline[i].importRate
				peakActiveHours += timeline[i].durationHours
			}
		}

		if !hasPrePeakCharge {
			// Priority 1: Skipped pre-charging despite uncovered peak grid imports
			// Only emit when the battery actually had remaining headroom before peak
			// (not already full at 100% SOC).
			hasChargeHeadroom := peakStartIdx < len(winningPath.states) &&
				winningPath.states[peakStartIdx].soc < 100.0-socTargetTolerancePct
			if peakImportKWH >= minPlanNoteUncoveredPeakKWH && hasChargeHeadroom {
				weightedPeakRate := peakImportCost / peakImportKWH
				batNeededKWH := peakImportKWH/dischargeEff + dischargeFixedKW*peakActiveHours
				gridChargeKWH := batNeededKWH / chargeEff
				grossSavings := peakImportCost - gridChargeKWH*cheapestPrePeakRate

				wear := getWearRates(settings, optParams)
				wearCost := batNeededKWH * wear.gridChargePerKWH

				var cause types.PlanNoteCause
				if settings.MinArbitrageDifferenceDollarsPerKWH > 0 &&
					(weightedPeakRate-cheapestPrePeakRate) < settings.MinArbitrageDifferenceDollarsPerKWH {
					cause = types.PlanNoteCauseMargin
				} else if grossSavings < minPlanNoteSavingsDollars {
					cause = types.PlanNoteCauseEfficiency
				} else if grossSavings <= wearCost {
					cause = types.PlanNoteCauseWear
				}

				if cause != "" {
					return &types.PlanNote{
						Kind:        types.PlanNoteSkippedPeakCharge,
						Cause:       cause,
						WindowStart: timeline[peakStartIdx].startTime,
						WindowEnd:   timeline[peakEndIdx-1].endTime,
					}
				}
			}

			// Priority 2: Relying on forecasted solar instead of grid charging
			// Only emit when starting near reserve and expecting a meaningful solar refill.
			if prePeakSolarKWH >= minPlanNoteSolarRefillKWH && peakStartIdx < len(winningPath.states) {
				startSOC := winningPath.states[0].soc
				peakStartSOC := winningPath.states[peakStartIdx].soc
				if startSOC <= timeline[0].minSOC+maxPlanNoteSolarStartAboveRes &&
					peakStartSOC >= startSOC+minPlanNoteSolarSOCGainPct {
					return &types.PlanNote{
						Kind:        types.PlanNoteSolarExpectedForPeak,
						WindowStart: timeline[peakStartIdx].startTime,
						WindowEnd:   timeline[peakEndIdx-1].endTime,
						TargetSOC:   int(math.Round(peakStartSOC)),
					}
				}
			}
		}
	}

	// Priority 3: Skipped battery export during an upcoming high-export window
	if settings.GridExportBatteries {
		if note := detectSkippedBatteryExportNote(winningPath, timeline, limit, settings, chargeEff, dischargeEff, dischargeFixedKW); note != nil {
			return note
		}
	}

	// Priority 4: Partial / capped pre-charge below 100% that covers peak load.
	// Only emit while actively charging upward toward peak (not 19h ahead during waitingToCharge
	// and never when SOC is decreasing before peak).
	if hasPeak && winningPath.actions[0].batteryMode == types.BatteryModeChargeAny && peakStartIdx < len(winningPath.states) {
		var peakImportKWH float64
		for i := peakStartIdx; i < peakEndIdx; i++ {
			if i < len(winningPath.metrics) {
				peakImportKWH += winningPath.metrics[i].gridImportKWH
			}
		}
		startSOC := winningPath.states[0].soc
		peakStartSOC := winningPath.states[peakStartIdx].soc
		if peakImportKWH < minPlanNoteUncoveredPeakKWH &&
			peakStartSOC <= maxPlanNotePartialChargeSOC &&
			peakStartSOC >= startSOC+minPlanNotePartialChargeGain &&
			peakStartSOC > timeline[peakStartIdx].minSOC+minPlanNotePartialChargeGain {
			return &types.PlanNote{
				Kind:        types.PlanNotePartialPeakCharge,
				WindowStart: timeline[peakStartIdx].startTime,
				WindowEnd:   timeline[peakEndIdx-1].endTime,
				TargetSOC:   int(math.Round(peakStartSOC)),
			}
		}
	}

	return nil
}

// findNextPeakBlock returns the [startIdx, endIdx) indices of the next contiguous
// true-peak block strictly after step 0. Anchoring to the horizon's maximum import
// rate prevents 3-tier TOU mid-peak shoulders or small dynamic-rate drifts from
// swallowing the real peak tier into one oversized window.
func findNextPeakBlock(timeline []planInterval, limit int) (startIdx, endIdx int, found bool) {
	currentImportRate := timeline[0].importRate
	maxImportRate := currentImportRate
	for i := 1; i < limit; i++ {
		if timeline[i].importRate > maxImportRate {
			maxImportRate = timeline[i].importRate
		}
	}
	if maxImportRate <= currentImportRate+priceMaterialityThresholdDollars {
		return 0, 0, false
	}

	peakThreshold := maxImportRate - priceMaterialityThresholdDollars
	for i := 1; i < limit; i++ {
		if timeline[i].importRate >= peakThreshold {
			startIdx = i
			endIdx = i + 1
			for endIdx < limit && timeline[endIdx].importRate >= peakThreshold {
				endIdx++
			}
			// Ignore far-horizon peak slivers truncated at the 24h planning boundary.
			if endIdx == limit && timeline[startIdx].startTime.Sub(timeline[0].startTime) >= horizonEdgeTruncationLeadHours {
				return 0, 0, false
			}
			return startIdx, endIdx, true
		}
	}
	return 0, 0, false
}

// detectSkippedBatteryExportNote checks whether an upcoming high-export window
// has no BatteryModeExport scheduled despite GridExportBatteries being enabled.
func detectSkippedBatteryExportNote(
	winningPath *planPath,
	timeline []planInterval,
	limit int,
	settings types.Settings,
	chargeEff, dischargeEff, dischargeFixedKW float64,
) *types.PlanNote {
	minImportRate := timeline[0].importRate
	minExportRate := timeline[0].batteryExportRate
	maxHorizonExportRate := timeline[0].batteryExportRate
	for i := 1; i < limit; i++ {
		if timeline[i].importRate < minImportRate {
			minImportRate = timeline[i].importRate
		}
		if timeline[i].batteryExportRate < minExportRate {
			minExportRate = timeline[i].batteryExportRate
		}
		if timeline[i].batteryExportRate > maxHorizonExportRate {
			maxHorizonExportRate = timeline[i].batteryExportRate
		}
	}
	if maxHorizonExportRate <= minExportRate+priceMaterialityThresholdDollars || maxHorizonExportRate <= minImportRate {
		return nil
	}

	// Anchor to the next upcoming true peak export tier. If step 0 is already
	// inside the export peak tier, return nil so WindowStart never drifts with
	// each 20-minute poll (retrospective resolution carries the pre-window note).
	exportThreshold := maxHorizonExportRate - priceMaterialityThresholdDollars
	if timeline[0].batteryExportRate >= exportThreshold {
		return nil
	}
	expStartIdx := -1
	expEndIdx := -1
	for i := 1; i < limit; i++ {
		if timeline[i].batteryExportRate >= exportThreshold {
			expStartIdx = i
			expEndIdx = i + 1
			for expEndIdx < limit && timeline[expEndIdx].batteryExportRate >= exportThreshold {
				expEndIdx++
			}
			if expEndIdx == limit && timeline[expStartIdx].startTime.Sub(timeline[0].startTime) >= horizonEdgeTruncationLeadHours {
				return nil
			}
			break
		}
	}
	if expStartIdx < 0 {
		return nil
	}

	// Check if BatteryModeExport is already scheduled in this window
	var maxExportRate float64
	var maxWindowImportRate float64
	var windowHours float64
	var dischargesForLoad bool
	var maxLoadImportRate float64
	for i := expStartIdx; i < expEndIdx; i++ {
		if winningPath.actions[i].batteryMode == types.BatteryModeExport {
			return nil
		}
		if timeline[i].batteryExportRate > maxExportRate {
			maxExportRate = timeline[i].batteryExportRate
		}
		if timeline[i].importRate > maxWindowImportRate {
			maxWindowImportRate = timeline[i].importRate
		}
		windowHours += timeline[i].durationHours
		if i < len(winningPath.metrics) && winningPath.metrics[i].batSuppliedHomeKWH > minSignificantBatteryPowerKW*timeline[i].durationHours {
			dischargesForLoad = true
			if timeline[i].importRate > maxLoadImportRate {
				maxLoadImportRate = timeline[i].importRate
			}
		}
	}

	// Only relevant when export rate is at least as high as the window's import rate;
	// if exporting pays less than importing in the same window, using battery for home
	// load first is obvious and shouldn't generate a note.
	if maxExportRate < maxWindowImportRate-priceMaterialityThresholdDollars {
		return nil
	}

	// Only relevant if battery has usable energy above reserve at window start,
	// or if grid charging is enabled and there is pre-window time to charge.
	hasUsableEnergy := false
	if expStartIdx < len(winningPath.states) {
		if winningPath.states[expStartIdx].soc > timeline[expStartIdx].minSOC+5.0 {
			hasUsableEnergy = true
		}
	}
	if !hasUsableEnergy && (!settings.GridChargeBatteries || expStartIdx == 0) {
		return nil
	}

	// Restrict replacement/charge cost to pre-window intervals when available;
	// when already inside the export window (expStartIdx == 0), fall back to horizon minImportRate.
	preWindowMinImport := minImportRate
	if expStartIdx > 0 {
		preWindowMinImport = timeline[0].importRate
		for i := 1; i < expStartIdx; i++ {
			if timeline[i].importRate < preWindowMinImport {
				preWindowMinImport = timeline[i].importRate
			}
		}
	}

	// Also check if battery is preserved for a later higher-import peak
	for i := expEndIdx; i < limit; i++ {
		if i < len(winningPath.metrics) &&
			winningPath.metrics[i].batSuppliedHomeKWH > minSignificantBatteryPowerKW*timeline[i].durationHours &&
			timeline[i].importRate >= maxExportRate {
			dischargesForLoad = true
			if timeline[i].importRate > maxLoadImportRate {
				maxLoadImportRate = timeline[i].importRate
			}
		}
	}

	wear := getWearRates(settings, settings.GetOptimizationParams())
	var cause types.PlanNoteCause
	if dischargesForLoad && maxLoadImportRate >= maxExportRate {
		cause = types.PlanNoteCauseNeededForLoad
	} else if settings.MinBatteryExportDifferenceDollarsPerKWH > 0 &&
		(maxExportRate-preWindowMinImport) < settings.MinBatteryExportDifferenceDollarsPerKWH {
		cause = types.PlanNoteCauseMargin
	} else {
		// Check 1 kWh export round-trip economics
		batNeededKWH := 1.0/dischargeEff + dischargeFixedKW*min(1.0, windowHours)
		gridChargeKWH := batNeededKWH / chargeEff
		exportProfit := maxExportRate - gridChargeKWH*preWindowMinImport
		exportWearCost := batNeededKWH * (wear.gridChargePerKWH + wear.batteryExportPerKWH)
		if exportProfit < minPlanNoteSavingsDollars {
			cause = types.PlanNoteCauseEfficiency
		} else if exportProfit <= exportWearCost {
			cause = types.PlanNoteCauseWear
		}
	}
	if cause == "" {
		return nil
	}

	return &types.PlanNote{
		Kind:        types.PlanNoteSkippedBatteryExport,
		Cause:       cause,
		WindowStart: timeline[expStartIdx].startTime,
		WindowEnd:   timeline[expEndIdx-1].endTime,
	}
}
