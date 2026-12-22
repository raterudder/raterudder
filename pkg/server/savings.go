package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/raterudder/raterudder/pkg/common"
	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/types"
	"go.opentelemetry.io/otel/attribute"
)

const (
	maxSavingsPeriods    = 3
	maxSavingsWindowDays = 35

	// shadowWarmupLookbackDays is the number of days fetched prior to the earliest
	// requested period so shadowSOC can warm up and converge before scoring begins.
	shadowWarmupLookbackDays = 2

	// nextDayValuationLookaheadDays is the number of days (24h) fetched after the end
	// of the latest requested period to value end-of-period stored energy differences
	// and 24-hour flat net metering credits.
	nextDayValuationLookaheadDays = 1

	// defaultRoundTripEfficiency is the fallback battery round-trip efficiency (90%, or ~94.9% one-way)
	// used when OptimizationParams.RoundTripEfficiency is unset/invalid or when the lookback window
	// has fewer than minEfficiencyInferenceCycles of charge/discharge telemetry.
	defaultRoundTripEfficiency = 0.90

	// minInferredRoundTripEfficiency is the lower bound (70%) when clamping empirical round-trip
	// efficiency inferred from telemetry. Realized efficiency includes not only continuous BMS
	// idle draw, but also the inverter efficiency curve at light home loads where fixed active
	// inverter switching power makes up a larger portion of total load.
	minInferredRoundTripEfficiency = 0.70

	// minEfficiencyInferenceCycles is the minimum number of full battery capacity equivalents
	// (2 * capacityKWH) of both charging and discharging required before trusting empirical
	// round-trip efficiency over defaultRoundTripEfficiency, preventing SOC rounding noise
	// on partial cycles from skewing the estimate.
	minEfficiencyInferenceCycles = 2.0

	// forcedExportMaxHomeOrImportKWH (50 Wh) is the maximum SolarToHomeKWH or GridImportKWH
	// meter noise allowed when identifying an interval where RateRudder forced pure solar export
	// to the grid while discharging the battery to cover home load.
	forcedExportMaxHomeOrImportKWH = 0.05

	// forcedExportMaxBatteryChargeKWH (10 Wh) is the maximum SolarToBatteryKWH allowed when
	// identifying forced solar export, confirming solar bypassed the battery to export.
	forcedExportMaxBatteryChargeKWH = 0.01

	// forcedExportMinActiveFlowKWH (100 Wh) is the minimum SolarToGridKWH and BatteryToHomeKWH
	// required to confirm active solar export and battery discharge during forced solar export.
	forcedExportMinActiveFlowKWH = 0.10

	// minDefaultInitialSOC is the minimum fallback starting SOC (%) when no telemetry
	// MinBatterySOC/MaxBatterySOC is available at the start of the warmup window.
	minDefaultInitialSOC = 20.0

	// defaultValuationCapacityKWH is the fallback battery capacity (kWh) used in
	// calculateNextDayValuationPrice when batteryCapacityKWH is unset.
	defaultValuationCapacityKWH = 12.5

	// idleBatteryMaxFlowKWH (50 Wh) is the maximum hourly charge or discharge energy
	// (BatteryChargedKWH and BatteryUsedKWH) treated as an idle battery when checking
	// whether both actual and shadow batteries are resting at reserve.
	idleBatteryMaxFlowKWH = 0.05

	// reserveConvergenceToleranceSOC (0.5%) is the tight SOC tolerance around minSOC
	// within which active actual and shadow batteries snap together at the reserve floor.
	reserveConvergenceToleranceSOC = 0.5

	// idleReserveConvergenceToleranceSOC (1.5%) is the wider SOC tolerance around minSOC
	// when the battery is idle (<= idleBatteryMaxFlowKWH). ESS BMS controllers (e.g., Enphase
	// and FranklinWH) frequently stop discharging 1% to 1.5% above or below the nominal reserve
	// target due to SOC hysteresis and standby drift.
	idleReserveConvergenceToleranceSOC = 1.5

	// fullBatteryConvergenceSOC (98.5%) is the SOC threshold at the top of the battery
	// (100% - idleReserveConvergenceToleranceSOC) where both actual and shadow batteries are
	// considered full and snapped together, since ESS BMS controllers often taper or stop
	// charging at 98.5%-99% SOC rather than reporting a full 100.0%.
	fullBatteryConvergenceSOC = 100.0 - idleReserveConvergenceToleranceSOC
)

// savingsPeriod defines a [Start, End) time window for savings calculation.
type savingsPeriod struct {
	Start time.Time
	End   time.Time
}

// parseSavingsPeriods parses a semicolon-delimited list of comma-separated RFC3339 start,end pairs
// (e.g., "2026-10-11T00:00:00Z,2026-10-12T00:00:00Z;2026-10-05T00:00:00Z,2026-10-12T00:00:00Z").
func parseSavingsPeriods(r *http.Request, defaultStart, defaultEnd time.Time) ([]savingsPeriod, error) {
	raw := strings.TrimSpace(r.URL.Query().Get("savingsPeriods"))
	if raw == "" {
		return []savingsPeriod{{Start: defaultStart, End: defaultEnd}}, nil
	}
	parts := strings.Split(raw, ";")
	periods := make([]savingsPeriod, 0, len(parts))
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		bounds := strings.Split(part, ",")
		if len(bounds) != 2 {
			return nil, fmt.Errorf("invalid savingsPeriod %d: expected start,end", i)
		}
		start, err := time.Parse(time.RFC3339, strings.TrimSpace(bounds[0]))
		if err != nil {
			return nil, fmt.Errorf("invalid start time in savingsPeriod %d: %w", i, err)
		}
		end, err := time.Parse(time.RFC3339, strings.TrimSpace(bounds[1]))
		if err != nil {
			return nil, fmt.Errorf("invalid end time in savingsPeriod %d: %w", i, err)
		}
		periods = append(periods, savingsPeriod{Start: start, End: end})
	}
	if err := validateSavingsPeriods(periods); err != nil {
		return nil, err
	}
	return periods, nil
}

func validateSavingsPeriods(periods []savingsPeriod) error {
	if len(periods) == 0 {
		return fmt.Errorf("at least one savings period is required")
	}
	if len(periods) > maxSavingsPeriods {
		return fmt.Errorf("cannot request more than %d savings periods", maxSavingsPeriods)
	}

	minStart := periods[0].Start
	maxEnd := periods[0].End
	for i, p := range periods {
		if p.Start.IsZero() || p.End.IsZero() {
			return fmt.Errorf("savings period %d start and end are required", i)
		}
		if !p.Start.Before(p.End) {
			return fmt.Errorf("savings period %d start must be before end", i)
		}
		if p.Start.Before(minStart) {
			minStart = p.Start
		}
		if p.End.After(maxEnd) {
			maxEnd = p.End
		}
	}

	// Allow an extra hour to account for daylight saving time fall-back days.
	if maxEnd.Sub(minStart) > maxSavingsWindowDays*24*time.Hour+time.Hour {
		return fmt.Errorf("total savings period range cannot exceed %d days", maxSavingsWindowDays)
	}

	// Require every pair of periods to be either nested within one another or contiguous.
	for i := 0; i < len(periods); i++ {
		for j := i + 1; j < len(periods); j++ {
			a := periods[i]
			b := periods[j]
			aInB := !a.Start.Before(b.Start) && !a.End.After(b.End)
			bInA := !b.Start.Before(a.Start) && !b.End.After(a.End)
			contiguous := a.End.Sub(b.Start).Abs() <= time.Second || b.End.Sub(a.Start).Abs() <= time.Second
			if !aInB && !bInA && !contiguous {
				return fmt.Errorf("savings periods must be contiguous or nested within one another")
			}
		}
	}
	return nil
}

func accumulateSavingsStats(dst *types.SavingsStats, src types.SavingsStats) {
	dst.HomeUsed += src.HomeUsed
	dst.SolarGenerated += src.SolarGenerated
	dst.GridImported += src.GridImported
	dst.GridExported += src.GridExported
	dst.BatteryUsed += src.BatteryUsed
	dst.Cost += src.Cost
	dst.Credit += src.Credit
	dst.AvoidedCost += src.AvoidedCost
	dst.ChargingCost += src.ChargingCost
	dst.SolarSavings += src.SolarSavings
	dst.BatterySavings += src.BatterySavings
	dst.TotalSavingsDollars += src.TotalSavingsDollars
	dst.SolarAndBatterySavingsDollars += src.SolarAndBatterySavingsDollars
	dst.RateRudderSavingsDollars += src.RateRudderSavingsDollars
	dst.SelfConsumptionCostDollars += src.SelfConsumptionCostDollars
	dst.SelfConsumptionCreditDollars += src.SelfConsumptionCreditDollars
	dst.GridOnlyCostDollars += src.GridOnlyCostDollars
	dst.StoredEnergyValueDollars += src.StoredEnergyValueDollars
	if src.Estimated {
		dst.Estimated = true
	}
}

// Deprecated: handleHistorySavings is superseded by handleHistoryActionsAndSavings.
func (s *Server) handleHistorySavings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	siteID := s.getSiteID(r)
	start, end, err := s.parseTimeRange(r)
	if err != nil {
		writeJSONError(w, fmt.Sprintf("invalid time range: %v", err), http.StatusBadRequest)
		return
	}

	var siteIDs []string
	if siteID == SiteIDAll {
		sites := s.getAllUserSites(r)
		siteIDs = make([]string, len(sites))
		for i, site := range sites {
			siteIDs[i] = site.ID
		}
	} else {
		siteIDs = []string{siteID}
	}

	var totalSavings types.SavingsStats
	totalSavings.Timestamp = start
	totalSavings.EndTimestamp = end
	for _, id := range siteIDs {
		periodStats, _, err := s.getSiteSavings(ctx, id, end, end, []savingsPeriod{{Start: start, End: end}})
		if err != nil {
			log.Ctx(ctx).ErrorContext(ctx, "failed to get site savings", slog.String("siteID", id), slog.Any("error", err))
			writeJSONError(w, "failed to calculate savings", http.StatusInternalServerError)
			return
		}
		if len(periodStats) > 0 {
			accumulateSavingsStats(&totalSavings, periodStats[0])
		}
	}

	w.Header().Set("Content-Type", "application/json")

	// Set Cache-Control
	today := truncateDay(s.now())
	if end.Before(today) {
		w.Header().Set("Cache-Control", "private, max-age=86400")
	} else {
		w.Header().Set("Cache-Control", "private, max-age=60")
	}

	if err := json.NewEncoder(w).Encode(totalSavings); err != nil {
		panic(http.ErrAbortHandler)
	}
}

// getCombinedEnergyHistory fetches energy history across [historyStart, historyEnd) by combining
// monthly history_summary documents with unsummarized daily energy_history documents, along with
// any precomputed DailyActionSummary records from the fetched history_summary documents.
func (s *Server) getCombinedEnergyHistory(
	ctx context.Context,
	siteID string,
	historyStart, historyEnd time.Time,
) ([]types.DailyEnergyStats, map[string]types.DailyActionSummary, error) {
	if !historyStart.Before(historyEnd) {
		return nil, nil, nil
	}
	baseLoc := historyStart.Location()
	if baseLoc == nil {
		baseLoc = time.UTC
	}
	todayStart := truncateDay(s.now().In(baseLoc))

	var summaries []types.HistorySummary
	// Only query monthly summaries if the requested window starts before today.
	if historyStart.Before(todayStart) {
		var err error
		summaries, err = s.storage.GetHistorySummaries(ctx, siteID, historyStart, historyEnd)
		if err != nil {
			log.Ctx(ctx).WarnContext(ctx, "failed to get history summaries for savings, falling back to energy history", slog.String("siteID", siteID), slog.Any("error", err))
		}
	}

	var combinedEnergy []types.DailyEnergyStats
	var earliestSummaryStart time.Time
	var latestSummaryEnd time.Time
	actionSummaries := make(map[string]types.DailyActionSummary)

	energyDayStart := func(day types.DailyEnergyStats) time.Time {
		if !day.TSDayStart.IsZero() {
			return day.TSDayStart
		}
		if len(day.Hourly) > 0 {
			return day.Hourly[0].TSHourStart
		}
		return time.Time{}
	}

	resolveDayLocation := func(day types.DailyEnergyStats) *time.Location {
		if day.TimeLocation != "" {
			return common.LoadLocationOr(day.TimeLocation, baseLoc)
		}
		ts := energyDayStart(day)
		if baseLoc == time.UTC && !ts.IsZero() && ts.Location() != nil && ts.Location() != time.UTC {
			return ts.Location()
		}
		return baseLoc
	}

	dayBounds := func(day types.DailyEnergyStats) (time.Time, time.Time, *time.Location) {
		dLoc := resolveDayLocation(day)
		dStart := truncateDay(energyDayStart(day).In(dLoc))
		dEnd := dStart.AddDate(0, 0, 1)
		if len(day.Hourly) > 0 {
			if lastEnd := day.Hourly[len(day.Hourly)-1].TSHourStart.Add(time.Hour); lastEnd.After(dEnd) {
				dEnd = lastEnd
			}
		}
		return dStart, dEnd, dLoc
	}

	// Collect overlapping summary days before local today, trimming days outside [historyStart, historyEnd).
	for _, summary := range summaries {
		for _, day := range summary.Energy {
			if energyDayStart(day).IsZero() {
				continue
			}
			dStart, dEnd, dLoc := dayBounds(day)
			localTodayStart := truncateDay(s.now().In(dLoc))
			if !dStart.Before(localTodayStart) {
				continue
			}
			if !dEnd.After(historyStart) || !dStart.Before(historyEnd) {
				continue
			}
			combinedEnergy = append(combinedEnergy, day)
			if earliestSummaryStart.IsZero() || dStart.Before(earliestSummaryStart) {
				earliestSummaryStart = dStart
			}
			dayNextMidnight := dStart.AddDate(0, 0, 1)
			if latestSummaryEnd.IsZero() || dayNextMidnight.After(latestSummaryEnd) {
				latestSummaryEnd = dayNextMidnight
			}
		}
		for _, actDay := range summary.Actions {
			if actDay.TSDayStart.IsZero() {
				continue
			}
			dLoc := common.LoadLocationOr(actDay.TimeLocation, baseLoc)
			dayInLoc := actDay.TSDayStart.In(dLoc)
			localTodayStart := truncateDay(s.now().In(dLoc))
			if dayInLoc.Before(localTodayStart) {
				actionSummaries[dayInLoc.Format("2006-01-02")] = actDay
			}
		}
	}

	fetchRange := func(rangeStart, rangeEnd time.Time) error {
		if !rangeStart.Before(rangeEnd) {
			return nil
		}
		unsummarized, err := s.storage.GetEnergyHistory(ctx, siteID, rangeStart, rangeEnd)
		if err != nil {
			if len(combinedEnergy) == 0 {
				return err
			}
			log.Ctx(ctx).WarnContext(ctx, "failed to get unsummarized energy history for savings", slog.String("siteID", siteID), slog.Any("error", err))
			return nil
		}
		for _, day := range unsummarized {
			if energyDayStart(day).IsZero() {
				continue
			}
			dStart, dEnd, _ := dayBounds(day)
			if !dEnd.After(historyStart) || !dStart.Before(historyEnd) {
				continue
			}
			combinedEnergy = append(combinedEnergy, day)
		}
		return nil
	}

	if earliestSummaryStart.IsZero() {
		if err := fetchRange(historyStart, historyEnd); err != nil {
			return nil, nil, err
		}
	} else {
		// Fill leading unsummarized day gap before earliestSummaryStart.
		if historyStart.Before(earliestSummaryStart) {
			leadingEnd := earliestSummaryStart
			if historyEnd.Before(leadingEnd) {
				leadingEnd = historyEnd
			}
			if err := fetchRange(historyStart, leadingEnd); err != nil {
				return nil, nil, err
			}
		}
		// Fill trailing unsummarized day gap after latestSummaryEnd.
		trailingStart := latestSummaryEnd
		if trailingStart.Before(historyStart) {
			trailingStart = historyStart
		}
		if trailingStart.Before(historyEnd) {
			if err := fetchRange(trailingStart, historyEnd); err != nil {
				return nil, nil, err
			}
		}
	}

	slices.SortFunc(combinedEnergy, func(a, b types.DailyEnergyStats) int {
		return energyDayStart(a).Compare(energyDayStart(b))
	})

	// de-duplicate in case we had a bit of overlap
	if len(combinedEnergy) > 0 {
		seen := make(map[string]int)
		var deduped []types.DailyEnergyStats
		for _, day := range combinedEnergy {
			dLoc := resolveDayLocation(day)
			dateStr := energyDayStart(day).In(dLoc).Format("2006-01-02")
			if idx, ok := seen[dateStr]; ok {
				if len(day.Hourly) >= len(deduped[idx].Hourly) {
					deduped[idx] = day
				}
			} else {
				seen[dateStr] = len(deduped)
				deduped = append(deduped, day)
			}
		}
		combinedEnergy = deduped
	}

	return combinedEnergy, actionSummaries, nil
}

// resolveDirectSolarToHomeKWH returns the solar energy that directly served home load during the interval.
// When source-to-destination breakdown fields are populated on EnergyStats, we use subStat.SolarToHomeKWH
// so intra-hour solar/load mismatch (e.g., a 10 kW oven spike for 15 minutes during a 3 kWh solar hour)
// is preserved instead of assuming uniform 1-hour overlap min(SolarKWH, HomeKWH).
// The only exception is when RateRudder forces pure solar export (exporting all solar to the grid while
// discharging the battery to cover home load with zero grid import), where native Self-Consumption would
// have routed min(SolarKWH, effectiveHomeKWH) directly to the home.
func resolveDirectSolarToHomeKWH(subStat types.EnergyStats, effectiveHomeKWH float64) float64 {
	if subStat.SolarToHomeKWH > 0 || subStat.SolarToBatteryKWH > 0 || subStat.SolarToGridKWH > 0 {
		forcedSolarExport := subStat.SolarToHomeKWH <= forcedExportMaxHomeOrImportKWH &&
			subStat.SolarToBatteryKWH <= forcedExportMaxBatteryChargeKWH &&
			subStat.SolarToGridKWH > forcedExportMinActiveFlowKWH &&
			subStat.BatteryToHomeKWH > forcedExportMinActiveFlowKWH &&
			subStat.GridImportKWH <= forcedExportMaxHomeOrImportKWH
		if !forcedSolarExport {
			return max(0, min(subStat.SolarKWH, min(effectiveHomeKWH, subStat.SolarToHomeKWH)))
		}
	}
	return min(subStat.SolarKWH, effectiveHomeKWH)
}

// inferRoundTripEfficiency estimates the battery's realized round-trip efficiency across the window
// when at least minEfficiencyInferenceCycles of charge and discharge telemetry are present, adjusting for
// any net change in stored SOC between the first and last hour and clamping between
// minInferredRoundTripEfficiency and defaultRTEff.
func inferRoundTripEfficiency(energyStats []types.EnergyStats, capacityKWH, defaultRTEff float64) float64 {
	if defaultRTEff <= 0 || defaultRTEff > 1.0 {
		defaultRTEff = defaultRoundTripEfficiency
	}
	if capacityKWH <= 0 || len(energyStats) == 0 {
		return defaultRTEff
	}
	var totalCharged, totalUsed float64
	var startSOC, endSOC float64
	hasStartSOC := false
	for _, st := range energyStats {
		totalCharged += st.BatteryChargedKWH
		totalUsed += st.BatteryUsedKWH
		if st.MinBatterySOC > 0 || st.MaxBatterySOC > 0 {
			if !hasStartSOC {
				hasStartSOC = true
				// Hourly EnergyStats only records the min and max SOC reached during the hour, not the
				// exact start-of-hour instant. For the start of the hour, if the battery net-charged
				// (BatteryChargedKWH > BatteryUsedKWH), SOC rose over the hour so it entered at MinBatterySOC;
				// if it net-discharged or sat idle (<=), SOC fell or drifted down so it entered at MaxBatterySOC.
				if st.BatteryChargedKWH > st.BatteryUsedKWH && st.MinBatterySOC > 0 {
					startSOC = st.MinBatterySOC
				} else if st.MaxBatterySOC > 0 {
					startSOC = st.MaxBatterySOC
				} else {
					startSOC = st.MinBatterySOC
				}
			}
			// For the end of the hour, the opposite holds: if the battery net-charged
			// (BatteryChargedKWH > BatteryUsedKWH), SOC rose over the hour and finished at MaxBatterySOC;
			// if it net-discharged or sat idle (<=), SOC fell or drifted down and finished at MinBatterySOC.
			if st.BatteryChargedKWH > st.BatteryUsedKWH && st.MaxBatterySOC > 0 {
				endSOC = st.MaxBatterySOC
			} else if st.MinBatterySOC > 0 {
				endSOC = st.MinBatterySOC
			} else if st.MaxBatterySOC > 0 {
				endSOC = st.MaxBatterySOC
			}
		}
	}
	if totalCharged >= minEfficiencyInferenceCycles*capacityKWH && totalUsed >= minEfficiencyInferenceCycles*capacityKWH {
		netSOCDeltaKWH := 0.0
		if hasStartSOC {
			netSOCDeltaKWH = (endSOC - startSOC) / 100.0 * capacityKWH
		}
		obs := (totalUsed + netSOCDeltaKWH*math.Sqrt(defaultRTEff)) / totalCharged
		// Realized efficiency includes not only BMS idle draw, but also the inverter efficiency
		// curve at low home loads where fixed active inverter switching power takes up a larger
		// portion of overall load (especially on multi-inverter systems serving light loads).
		// Clamp to minInferredRoundTripEfficiency rather than falling back to defaultRTEff.
		if obs > 0 && obs < defaultRTEff {
			return max(minInferredRoundTripEfficiency, obs)
		}
	}
	return defaultRTEff
}

// actionReserveSOC extracts the active battery reserve SOC percentage from an Action when present.
// It checks:
//  1. Explicit Action.ReserveSOC (recorded on new actions)
//  2. Plan.Periods[0].ReserveSOC (recorded on PlanMode actions)
//  3. SystemStatus.BatterySOC when the controller is holding at ActionReasonBatteryAtReserve (legacy Decide actions)
func actionReserveSOC(a types.Action) (float64, bool) {
	if a.ReserveSOC > 0 && a.ReserveSOC <= 100 {
		return a.ReserveSOC, true
	}
	if a.Plan != nil && len(a.Plan.Periods) > 0 && a.Plan.Periods[0].ReserveSOC > 0 && a.Plan.Periods[0].ReserveSOC <= 100 {
		return a.Plan.Periods[0].ReserveSOC, true
	}
	if a.Reason == types.ActionReasonBatteryAtReserve && a.BatteryMode != types.BatteryModeChargeAny && a.SystemStatus.BatterySOC > 0 && a.SystemStatus.BatterySOC <= 100 {
		return math.Round(a.SystemStatus.BatterySOC), true
	}
	return 0, false
}

// inferDailyBaselineReserve infers the daily baseline reserve SOC for the shadow battery from historical
// actions in each local day bucket across [lookbackStart, maxEnd). Taking the daily median across actions
// matches the user's normal daytime reserve (identical to the highest reserve in a standard 2-tier setup
// where the user only lowers reserve during a 4-8h peak export window) while rejecting brief overnight
// 90%-100% charge-forcing spikes or temporary 5% peak-export dips.
func inferDailyBaselineReserve(
	lookbackStart, maxEnd time.Time,
	periods []savingsPeriod,
	siteLoc *time.Location,
	actions []types.Action,
	actionSummaries map[string]types.DailyActionSummary,
	fallbackMinSOC float64,
) func(time.Time) float64 {
	dayBuckets := buildDailySavingsPeriods(lookbackStart, maxEnd, periods, siteLoc)
	dayReserves := make([]float64, len(dayBuckets))
	dayHasObs := make([]bool, len(dayBuckets))

	seedSOC := fallbackMinSOC
	foundSeed := false

	for i, db := range dayBuckets {
		var vals []float64
		for _, a := range actions {
			if !a.Timestamp.Before(db.Start) && a.Timestamp.Before(db.End) {
				if r, ok := actionReserveSOC(a); ok {
					vals = append(vals, r)
				}
			}
		}
		if len(vals) > 0 {
			sort.Float64s(vals)
			med := vals[len(vals)/2]
			dayReserves[i] = med
			dayHasObs[i] = true
			if !foundSeed {
				seedSOC = med
				foundSeed = true
			}
		} else if sum, ok := actionSummaries[db.Start.In(siteLoc).Format("2006-01-02")]; ok && sum.BaselineReserveSOC > 0 && sum.BaselineReserveSOC <= 100 {
			dayReserves[i] = sum.BaselineReserveSOC
			dayHasObs[i] = true
			if !foundSeed {
				seedSOC = sum.BaselineReserveSOC
				foundSeed = true
			}
		}
	}

	if !foundSeed {
		for _, a := range actions {
			if r, ok := actionReserveSOC(a); ok {
				seedSOC = r
				break
			}
		}
	}

	cur := seedSOC
	for i := range dayBuckets {
		if dayHasObs[i] {
			cur = dayReserves[i]
		} else {
			dayReserves[i] = cur
		}
	}

	return func(ts time.Time) float64 {
		for i, db := range dayBuckets {
			if !ts.Before(db.Start) && ts.Before(db.End) {
				return dayReserves[i]
			}
		}
		return cur
	}
}

// stepShadowSelfConsumption simulates one interval of pure solar + battery self-consumption.
// Excess solar charges the battery up to 100% SOC (with oneWayEff) and exports the rest only if gridExportSolar is true.
// Net home load deficit discharges the battery down to minSOC (with oneWayEff) and imports any remaining deficit from the grid.
func stepShadowSelfConsumption(
	shadowSOC float64,
	homeKWH, solarKWH, directSolarToHomeKWH float64,
	minSOC, capacityKWH, oneWayEff float64,
	gridExportSolar bool,
) (nextShadowSOC, shadowImportKWH, shadowExportKWH float64) {
	if capacityKWH <= 0 {
		return shadowSOC, 0, 0
	}
	if oneWayEff <= 0 || oneWayEff > 1.0 {
		oneWayEff = math.Sqrt(defaultRoundTripEfficiency)
	}
	if minSOC < 0 {
		minSOC = 0
	} else if minSOC > 100 {
		minSOC = 100
	}

	shadowEnergyKWH := max(0, min(capacityKWH, (shadowSOC/100.0)*capacityKWH))
	reserveKWH := (minSOC / 100.0) * capacityKWH

	solarToHomeKWH := max(0, min(solarKWH, min(homeKWH, directSolarToHomeKWH)))
	solarSurplusKWH := max(0, solarKWH-solarToHomeKWH)

	if solarSurplusKWH > 0 {
		roomInBatKWH := max(0, capacityKWH-shadowEnergyKWH)
		solarToBatKWH := min(solarSurplusKWH, roomInBatKWH/oneWayEff)
		shadowEnergyKWH += solarToBatKWH * oneWayEff
		if gridExportSolar {
			shadowExportKWH = solarSurplusKWH - solarToBatKWH
		}
	}

	unmetHomeLoadKWH := max(0, homeKWH-solarToHomeKWH)
	if unmetHomeLoadKWH > 0 {
		usableBatEnergyKWH := max(0, shadowEnergyKWH-reserveKWH)
		maxBatDischargeKWH := usableBatEnergyKWH * oneWayEff
		batSuppliedHomeKWH := min(unmetHomeLoadKWH, maxBatDischargeKWH)
		shadowEnergyKWH -= batSuppliedHomeKWH / oneWayEff
		shadowImportKWH = unmetHomeLoadKWH - batSuppliedHomeKWH
	}

	nextShadowSOC = max(0, min(100, (shadowEnergyKWH/capacityKWH)*100.0))
	return nextShadowSOC, shadowImportKWH, shadowExportKWH
}

// getSiteSavings calculates savings across one or more periods using a continuous
// Shadow Self-Consumption simulation.
func (s *Server) getSiteSavings(
	ctx context.Context,
	siteID string,
	actionStart, actionEnd time.Time,
	periods []savingsPeriod,
) ([]types.SavingsStats, []types.Action, error) {
	settings, _, err := s.getSettingsWithMigration(ctx, siteID)
	if err != nil {
		return nil, nil, err
	}
	return s.getSiteSavingsWithSettings(ctx, siteID, settings, actionStart, actionEnd, periods)
}

func (s *Server) getSiteSavingsWithSettings(
	ctx context.Context,
	siteID string,
	settings settingsWithVersion,
	actionStart, actionEnd time.Time,
	periods []savingsPeriod,
) ([]types.SavingsStats, []types.Action, error) {
	if len(periods) == 0 {
		periods = []savingsPeriod{{Start: actionStart, End: actionEnd}}
	}

	minStart := periods[0].Start
	maxEnd := periods[0].End
	for _, p := range periods {
		if p.Start.Before(minStart) {
			minStart = p.Start
		}
		if p.End.After(maxEnd) {
			maxEnd = p.End
		}
	}

	fallbackLoc := minStart.Location()
	if fallbackLoc == nil {
		fallbackLoc = time.UTC
	}
	siteLoc := common.LoadLocationOr(settings.ESSTimeZone, fallbackLoc)

	// Cap lookback at shadowWarmupLookbackDays prior to the earliest period to warm up shadowSOC.
	lookbackStart := minStart.In(siteLoc).AddDate(0, 0, -shadowWarmupLookbackDays)
	// Look ahead nextDayValuationLookaheadDays past maxEnd for next-day stored energy valuation and 24h net metering.
	fetchEnd := maxEnd.In(siteLoc).AddDate(0, 0, nextDayValuationLookaheadDays)

	priceCtx, priceSpan := serverTracer.Start(ctx, "getPriceHistory")
	prices, err := s.storage.GetPriceHistory(priceCtx, siteID, lookbackStart, fetchEnd)
	priceSpan.SetAttributes(attribute.Int("priceCount", len(prices)))
	priceSpan.End()
	if err != nil {
		return nil, nil, err
	}

	// for net metering we need future prices to determine the export credits
	if settings.UtilityRateOptions.IsFlatNetMetering() && fetchEnd.After(s.now()) {
		needFuture := true
		for _, p := range prices {
			if p.Contains(fetchEnd.Add(-time.Hour)) {
				needFuture = false
				break
			}
		}
		if needFuture && s.utilities != nil {
			futureCtx, futureSpan := serverTracer.Start(ctx, "getFuturePrices")
			u, err := s.utilities.Site(futureCtx, siteID, settings.Settings)
			if err != nil {
				log.Ctx(futureCtx).ErrorContext(futureCtx, "failed to get utility for site", slog.String("siteID", siteID), slog.Any("error", err))
			} else {
				futurePrices, err := u.GetFuturePrices(futureCtx)
				if err == nil {
					prices = append(prices, futurePrices...)
				}
			}
			futureSpan.End()
		}
	}

	energyCtx, energySpan := serverTracer.Start(ctx, "getCombinedEnergyHistory")
	energyStatsDaily, actionSummaries, err := s.getCombinedEnergyHistory(energyCtx, siteID, lookbackStart, fetchEnd)
	energySpan.SetAttributes(
		attribute.Int("dayCount", len(energyStatsDaily)),
		attribute.Int("actionSummaryDayCount", len(actionSummaries)),
	)
	energySpan.End()
	if err != nil {
		return nil, nil, err
	}

	var energyStats []types.EnergyStats
	for _, day := range energyStatsDaily {
		for _, h := range day.Hourly {
			if !h.TSHourStart.Before(lookbackStart) && h.TSHourStart.Before(fetchEnd) {
				energyStats = append(energyStats, h)
			}
		}
	}
	slices.SortFunc(energyStats, func(a, b types.EnergyStats) int {
		return a.TSHourStart.Compare(b.TSHourStart)
	})

	if settings.ESSTimeZone == "" {
		for _, day := range energyStatsDaily {
			if day.TimeLocation != "" {
				siteLoc = common.LoadLocationOr(day.TimeLocation, siteLoc)
				break
			}
		}
	}

	actionQueryEnd := actionEnd
	if maxEnd.After(actionQueryEnd) {
		actionQueryEnd = maxEnd
	}
	// Advance actionQueryStart past summarized days (matching latestSummaryEnergyDay),
	// while still ensuring we fetch raw actions for the requested [actionStart, actionEnd) timeline.
	actionQueryStart := lookbackStart
	if len(actionSummaries) > 0 {
		var latestSummaryActionDay time.Time
		for _, sum := range actionSummaries {
			if sum.TSDayStart.IsZero() {
				continue
			}
			dLoc := common.LoadLocationOr(sum.TimeLocation, siteLoc)
			d := truncateDay(sum.TSDayStart.In(dLoc))
			if latestSummaryActionDay.IsZero() || d.After(latestSummaryActionDay) {
				latestSummaryActionDay = d
			}
		}
		if !latestSummaryActionDay.IsZero() {
			nextUnsummarizedDay := latestSummaryActionDay.AddDate(0, 0, 1)
			if nextUnsummarizedDay.After(actionQueryStart) {
				actionQueryStart = nextUnsummarizedDay
			}
			if actionStart.Before(actionEnd) && actionStart.Before(actionQueryStart) {
				actionQueryStart = actionStart
			}
			// If summaries already cover through actionQueryEnd, we only need raw actions for [actionStart, actionEnd).
			if !nextUnsummarizedDay.Before(actionQueryEnd) && actionStart.Before(actionEnd) {
				actionQueryStart = actionStart
				actionQueryEnd = actionEnd
			}
			// Pad by 1 hour before actionQueryStart so getShadowIgnoredFraction sees
			// the last action prior to midnight for cross-midnight paused/ignored state.
			if actionQueryStart.Before(actionQueryEnd) && actionQueryStart.After(lookbackStart) {
				if padded := actionQueryStart.Add(-time.Hour); padded.After(lookbackStart) {
					actionQueryStart = padded
				} else {
					actionQueryStart = lookbackStart
				}
			}
		}
	}

	var actions []types.Action
	if actionQueryStart.Before(actionQueryEnd) {
		actionCtx, actionSpan := serverTracer.Start(ctx, "getActionHistory")
		actions, err = s.storage.GetActionHistory(actionCtx, siteID, actionQueryStart, actionQueryEnd)
		actionSpan.SetAttributes(attribute.Int("actionCount", len(actions)))
		actionSpan.End()
		if err != nil {
			log.Ctx(ctx).ErrorContext(ctx, "failed to get action history for new savings", slog.String("siteID", siteID), slog.Any("error", err))
			return nil, nil, fmt.Errorf("failed to get action history: %w", err)
		}
		sort.Slice(actions, func(i, j int) bool {
			return actions[i].Timestamp.Before(actions[j].Timestamp)
		})
	}

	if settings.ESSTimeZone == "" && len(actions) > 0 && actions[len(actions)-1].SystemStatus.TimeLocation != "" {
		siteLoc = common.LoadLocationOr(actions[len(actions)-1].SystemStatus.TimeLocation, siteLoc)
	}

	var latestActionWithPlan types.Action
	for i := len(actions) - 1; i >= 0; i-- {
		if !actions[i].HasPlan() {
			continue
		}
		if err := actions[i].LoadPlan(); err != nil {
			log.Ctx(ctx).WarnContext(ctx, "failed to load action plan for savings", slog.String("siteID", siteID), slog.Any("error", err))
			continue
		}
		if actions[i].Plan != nil && len(actions[i].Plan.Periods) > 0 {
			latestActionWithPlan = actions[i]
			break
		}
	}

	var filteredActions []types.Action
	var capacityKWH float64
	var latestCapDate string
	for dayKey, sum := range actionSummaries {
		if sum.BatteryCapacityKWH > 0 && dayKey > latestCapDate {
			latestCapDate = dayKey
			capacityKWH = sum.BatteryCapacityKWH
		}
	}
	for i := range actions {
		if !actions[i].Timestamp.Before(actionStart) && actions[i].Timestamp.Before(actionEnd) {
			filteredActions = append(filteredActions, actions[i])
		}
		if actions[i].SystemStatus.BatteryCapacityKWH > 0 {
			capacityKWH = actions[i].SystemStatus.BatteryCapacityKWH
		}
	}

	if capacityKWH <= 0 && len(actions) == 0 && len(energyStats) > 0 {
		log.Ctx(ctx).DebugContext(ctx, "no actions in savings window, falling back to latest action for battery capacity",
			slog.String("siteID", siteID),
			slog.Time("lookbackStart", lookbackStart),
			slog.Time("actionQueryEnd", actionQueryEnd),
		)
		latestAction, err := s.storage.GetLatestAction(ctx, siteID)
		if err != nil {
			log.Ctx(ctx).ErrorContext(ctx, "failed to get latest action for savings", slog.String("siteID", siteID), slog.Any("error", err))
			return nil, nil, fmt.Errorf("failed to get latest action: %w", err)
		}
		if latestAction != nil && latestAction.SystemStatus.BatteryCapacityKWH > 0 {
			capacityKWH = latestAction.SystemStatus.BatteryCapacityKWH
		}
	}

	if capacityKWH <= 0 {
		if len(actions) > 0 {
			log.Ctx(ctx).ErrorContext(ctx, "missing battery capacity on actions for savings calculation", slog.String("siteID", siteID), slog.Int("actionsCount", len(actions)))
		}
		results := make([]types.SavingsStats, len(periods))
		for i, p := range periods {
			results[i] = types.SavingsStats{
				Timestamp:    p.Start,
				EndTimestamp: p.End,
			}
		}
		return results, filteredActions, nil
	}
	_, simSpan := serverTracer.Start(ctx, "simulateSavings")
	simSpan.SetAttributes(
		attribute.Int("periodCount", len(periods)),
		attribute.Int("hourCount", len(energyStats)),
		attribute.Int("actionCount", len(actions)),
		attribute.Int("filteredActionCount", len(filteredActions)),
	)
	defer simSpan.End()

	optParams := settings.GetOptimizationParams()
	rtEff := inferRoundTripEfficiency(energyStats, capacityKWH, optParams.RoundTripEfficiency)
	oneWayEff := math.Sqrt(rtEff)

	baselineReserveForTime := inferDailyBaselineReserve(
		lookbackStart,
		maxEnd,
		periods,
		siteLoc,
		actions,
		actionSummaries,
		settings.MinBatterySOC,
	)

	initialSOC := max(baselineReserveForTime(lookbackStart), minDefaultInitialSOC)
	for _, stat := range energyStats {
		if stat.MinBatterySOC > 0 || stat.MaxBatterySOC > 0 {
			// Hourly EnergyStats only records the min and max SOC reached during the hour, not the
			// exact start-of-hour instant. For initialSOC (the start of the first hour), if the battery
			// net-charged (BatteryChargedKWH > BatteryUsedKWH), SOC rose over the hour so it started at
			// MinBatterySOC; if it net-discharged or sat idle (<=), SOC fell or drifted down so it
			// started at MaxBatterySOC.
			if stat.BatteryChargedKWH > stat.BatteryUsedKWH && stat.MinBatterySOC > 0 {
				initialSOC = stat.MinBatterySOC
			} else if stat.MaxBatterySOC > 0 {
				initialSOC = stat.MaxBatterySOC
			} else {
				initialSOC = stat.MinBatterySOC
			}
			break
		}
	}

	actualSOC := initialSOC
	shadowSOC := initialSOC

	dailyPeriods := buildDailySavingsPeriods(minStart, maxEnd, periods, siteLoc)
	dailyTrackers := make([]dailySavingsTracker, len(dailyPeriods))
	for i, dp := range dailyPeriods {
		dailyTrackers[i].period = dp
		dailyTrackers[i].stats.Timestamp = dp.Start
		dailyTrackers[i].stats.EndTimestamp = dp.End
	}

	var allIntervals []savingsSubInterval

	for _, stat := range energyStats {
		ts := stat.TSHourStart.Truncate(time.Hour)

		// Collect all price intervals starting within [ts, ts+1h). We check TSStart bounds
		// rather than p.Contains(ts) so we capture all sub-hourly intervals (e.g., 12:30-13:00)
		// instead of only the interval containing the start-of-hour instant ts.
		var hourPrices []types.Price
		for _, p := range prices {
			if !p.TSStart.Before(ts) && p.TSStart.Before(ts.Add(time.Hour)) {
				hourPrices = append(hourPrices, p)
			}
		}

		var intervals []savingsSubInterval
		if len(hourPrices) > 1 {
			sort.Slice(hourPrices, func(i, j int) bool {
				return hourPrices[i].TSStart.Before(hourPrices[j].TSStart)
			})
			for _, hp := range hourPrices {
				dur := hp.TSEnd.Sub(hp.TSStart).Hours()
				scaledStat := types.EnergyStats{
					TSHourStart:          hp.TSStart,
					MinBatterySOC:        stat.MinBatterySOC,
					MaxBatterySOC:        stat.MaxBatterySOC,
					BatteryChargedKWH:    stat.BatteryChargedKWH * dur,
					BatteryUsedKWH:       stat.BatteryUsedKWH * dur,
					SolarKWH:             stat.SolarKWH * dur,
					HomeKWH:              stat.HomeKWH * dur,
					GridExportKWH:        stat.GridExportKWH * dur,
					GridImportKWH:        stat.GridImportKWH * dur,
					VPPExportKWH:         stat.VPPExportKWH * dur,
					BatteryToHomeKWH:     stat.BatteryToHomeKWH * dur,
					SolarToHomeKWH:       stat.SolarToHomeKWH * dur,
					SolarToBatteryKWH:    stat.SolarToBatteryKWH * dur,
					SolarToGridKWH:       stat.SolarToGridKWH * dur,
					BatteryToGridKWH:     stat.BatteryToGridKWH * dur,
					Alarms:               stat.Alarms,
					HadBatteryHeating:    stat.HadBatteryHeating,
					HadBatteryUnderTemp:  stat.HadBatteryUnderTemp,
					PreHeatStallMinutes:  int(math.Round(float64(stat.PreHeatStallMinutes) * dur)),
					HadVPPActive:         stat.HadVPPActive,
					HadGridUnavailable:   stat.HadGridUnavailable,
					HadEmergencyMode:     stat.HadEmergencyMode,
					HadSolarNoExport:     stat.HadSolarNoExport,
					ObservedGridChargeKW: stat.ObservedGridChargeKW,
				}
				intervals = append(intervals, savingsSubInterval{
					stat:                   scaledStat,
					price:                  hp,
					duration:               dur,
					gridImportPrice:        hp.ImportRateDollars(),
					gridExportPrice:        hp.ExportRateDollars(settings.Settings, prices),
					gridBatteryExportPrice: hp.BatteryExportRateDollars(settings.Settings, prices),
					buyAllSellAll:          hp.BuyAllSellAll,
				})
			}
		} else if len(hourPrices) > 0 {
			currentPrice := hourPrices[0]
			intervals = append(intervals, savingsSubInterval{
				stat:                   stat,
				price:                  currentPrice,
				duration:               1.0,
				gridImportPrice:        currentPrice.ImportRateDollars(),
				gridExportPrice:        currentPrice.ExportRateDollars(settings.Settings, prices),
				gridBatteryExportPrice: currentPrice.BatteryExportRateDollars(settings.Settings, prices),
				buyAllSellAll:          currentPrice.BuyAllSellAll,
			})
		} else {
			continue
		}

		hourStartSOC := actualSOC
		hourEndSOC := actualSOC
		// Anchor hourEndSOC to reported SOC telemetry each hour so cumulative inverter
		// conversion losses, BMS standby draw, and meter rounding do not cause actualSOC
		// to drift over multi-day windows.
		if stat.MinBatterySOC > 0 || stat.MaxBatterySOC > 0 {
			// Hourly EnergyStats only records the min and max SOC reached during the hour, not the
			// exact end-of-hour instant. For hourEndSOC (the end of the hour), if the battery
			// net-charged (BatteryChargedKWH > BatteryUsedKWH), SOC rose over the hour and finished at
			// MaxBatterySOC; if it net-discharged or sat idle (<=), SOC fell or drifted down and
			// finished at MinBatterySOC.
			if stat.BatteryChargedKWH > stat.BatteryUsedKWH && stat.MaxBatterySOC > 0 {
				hourEndSOC = stat.MaxBatterySOC
			} else if stat.MinBatterySOC > 0 {
				hourEndSOC = stat.MinBatterySOC
			} else if stat.MaxBatterySOC > 0 {
				hourEndSOC = stat.MaxBatterySOC
			}
		} else {
			hourEndSOC = max(0, min(100, actualSOC+(stat.BatteryChargedKWH-stat.BatteryUsedKWH)/capacityKWH*100.0))
		}
		var cumDur float64

		for _, interval := range intervals {
			allIntervals = append(allIntervals, interval)
			subStat := interval.stat
			subTS := subStat.TSHourStart

			if !subTS.Before(maxEnd) {
				// Interval is in the post-maxEnd lookahead window (used only for next-day valuation).
				continue
			}

			prevActualSOC := actualSOC
			prevShadowSOC := shadowSOC

			cumDur += interval.duration
			if cumDur > 1.0 {
				cumDur = 1.0
			}
			actualSOC = hourStartSOC + cumDur*(hourEndSOC-hourStartSOC)

			effectiveHomeKWH := max(subStat.HomeKWH, subStat.SolarToHomeKWH+subStat.BatteryToHomeKWH)
			directSolarToHomeKWH := resolveDirectSolarToHomeKWH(subStat, effectiveHomeKWH)
			minSOC := baselineReserveForTime(subTS)

			var ignoredFraction float64
			if !subTS.Before(actionQueryStart) && subTS.Before(actionQueryEnd) {
				ignoredFraction = getShadowIgnoredFraction(subTS, time.Duration(interval.duration*float64(time.Hour)), actions)
			} else if sum, ok := actionSummaries[subTS.In(siteLoc).Format("2006-01-02")]; ok && len(sum.HourlyIgnoredFraction) > 0 {
				ignoredFraction = sum.HourlyIgnoredFraction[stat.TSHourStart.Unix()]
			}
			// TODO: We do not specifically account for increased bonus credits/income from VPP event
			// participation yet; VPP exports are skipped
			if subStat.VPPExportKWH > 0 {
				ignoredFraction = 1.0
			}
			activeFraction := 1.0 - ignoredFraction

			simShadowSOC, simImportKWH, simExportKWH := stepShadowSelfConsumption(
				prevShadowSOC,
				effectiveHomeKWH,
				subStat.SolarKWH,
				directSolarToHomeKWH,
				minSOC,
				capacityKWH,
				oneWayEff,
				settings.GridExportSolar,
			)

			// TODO: Some sites have non-backed-up subpanels (e.g., EV chargers or heavy appliances wired
			// upstream of the battery backup panel) or inverter discharge limits where grid import occurs
			// even while the battery is in normal self-consumption mode with ample SOC above reserve.
			// Today stepShadowSelfConsumption assumes the shadow battery can discharge to cover all
			// unmetHomeLoadKWH up to its usable energy; consider modeling non-backed-up load or max discharge power.

			// Mirror passive BMS standby self-discharge when both real and shadow batteries are completely idle.
			if subStat.BatteryChargedKWH == 0 && subStat.BatteryUsedKWH == 0 && actualSOC < prevActualSOC && simShadowSOC == prevShadowSOC {
				simShadowSOC = max(min(minSOC, actualSOC), simShadowSOC+(actualSOC-prevActualSOC))
			}

			// Natural convergence sync: when both real and shadow batteries are empty at reserve or full,
			// snap simShadowSOC to actualSOC to prevent efficiency approximation or BMS hysteresis drift.
			idleAtReserve := subStat.BatteryChargedKWH <= idleBatteryMaxFlowKWH && subStat.BatteryUsedKWH <= idleBatteryMaxFlowKWH &&
				math.Abs(actualSOC-minSOC) <= idleReserveConvergenceToleranceSOC && math.Abs(simShadowSOC-minSOC) <= idleReserveConvergenceToleranceSOC
			if (math.Abs(actualSOC-minSOC) <= reserveConvergenceToleranceSOC && math.Abs(simShadowSOC-minSOC) <= reserveConvergenceToleranceSOC) ||
				idleAtReserve ||
				(actualSOC >= fullBatteryConvergenceSOC && simShadowSOC >= fullBatteryConvergenceSOC) {
				simShadowSOC = actualSOC
			}

			// Legacy EnergyStats records (or ESS integrations that only report total meter export
			// GridExportKWH without split SolarToGridKWH / BatteryToGridKWH telemetry) leave both
			// split fields at 0. When that happens, infer the split by attributing up to net solar
			// surplus (SolarKWH - SolarToHomeKWH - SolarToBatteryKWH) to solar export and any
			// remaining GridExportKWH to battery export.
			solarExportKWH := subStat.SolarToGridKWH
			batExportKWH := subStat.BatteryToGridKWH
			if solarExportKWH == 0 && batExportKWH == 0 && subStat.GridExportKWH > 0 {
				maxSolarSurplus := max(0, subStat.SolarKWH-subStat.SolarToHomeKWH-subStat.SolarToBatteryKWH)
				solarExportKWH = min(subStat.GridExportKWH, maxSolarSurplus)
				batExportKWH = max(0, subStat.GridExportKWH-solarExportKWH)
			}

			shadowImportKWH := activeFraction*simImportKWH + ignoredFraction*subStat.GridImportKWH
			shadowSolarExportKWH := activeFraction*simExportKWH + ignoredFraction*solarExportKWH
			shadowBatExportKWH := ignoredFraction * batExportKWH
			shadowExportKWH := shadowSolarExportKWH + shadowBatExportKWH
			rawShadowSOC := prevShadowSOC + activeFraction*(simShadowSOC-prevShadowSOC) + ignoredFraction*(actualSOC-prevActualSOC)
			effectiveFloorSOC := min(minSOC, actualSOC)
			// TODO: When an ignored interval (such as a VPP export event) drains the actual battery
			// more than the shadow battery had stored, we currently force the shadow battery to buy
			// that shortfall during the VPP export interval at that interval's import price.
			// This is a simple approximation, not entirely accurate: in reality, the ESS in native
			// self-consumption mode would force a grid charge ahead of the VPP event (typically up
			// to ~2 hours before the event starts) rather than during the VPP export interval itself.
			if ignoredFraction > 0 && rawShadowSOC < effectiveFloorSOC {
				shortfallSOC := effectiveFloorSOC - rawShadowSOC
				shadowImportKWH += ((shortfallSOC / 100.0) * capacityKWH) / oneWayEff
				rawShadowSOC = effectiveFloorSOC
			}
			shadowSOC = max(0, min(100, rawShadowSOC))
			deltaRRKWH := ((actualSOC - prevActualSOC) - (shadowSOC - prevShadowSOC)) / 100.0 * capacityKWH

			for dIdx := range dailyTrackers {
				dt := &dailyTrackers[dIdx]
				if !subTS.Before(dt.period.Start) && subTS.Before(dt.period.End) {
					if !dt.hasStarted {
						dt.hasStarted = true
						dt.batteryCapacityKWH = capacityKWH
					}
					dt.lastIntervalEnd = subTS.Add(time.Duration(interval.duration * float64(time.Hour)))
					dt.endBatterySOC = actualSOC
					dt.endShadowSOC = shadowSOC
					dt.storedEnergyDeltaKWH += deltaRRKWH

					dt.stats.HomeUsed += effectiveHomeKWH
					dt.stats.SolarGenerated += subStat.SolarKWH
					dt.stats.GridImported += subStat.GridImportKWH
					dt.stats.GridExported += subStat.GridExportKWH
					dt.stats.BatteryUsed += subStat.BatteryUsedKWH

					if interval.buyAllSellAll {
						solarConsumedOnSiteKWH := max(0, subStat.SolarKWH-solarExportKWH)
						shadowSolarConsumedOnSiteKWH := max(0, subStat.SolarKWH-shadowSolarExportKWH)
						dt.stats.Cost += (solarConsumedOnSiteKWH + subStat.GridImportKWH) * interval.gridImportPrice
						dt.stats.Credit += subStat.SolarKWH*interval.gridExportPrice + batExportKWH*interval.gridBatteryExportPrice
						dt.stats.GridOnlyCostDollars += effectiveHomeKWH * interval.gridImportPrice
						dt.stats.SelfConsumptionCostDollars += (shadowSolarConsumedOnSiteKWH + shadowImportKWH) * interval.gridImportPrice
						dt.stats.SelfConsumptionCreditDollars += subStat.SolarKWH*interval.gridExportPrice + shadowBatExportKWH*interval.gridBatteryExportPrice
						dt.stats.SolarSavings += subStat.SolarKWH * interval.gridExportPrice
						dt.stats.AvoidedCost += subStat.BatteryToHomeKWH * interval.gridImportPrice
					} else {
						dt.stats.Cost += subStat.GridImportKWH * interval.gridImportPrice
						if interval.price.SeparateBatteryGenerationCredit {
							dt.stats.Credit += solarExportKWH*interval.gridExportPrice + batExportKWH*interval.gridBatteryExportPrice
						} else {
							dt.stats.Credit += subStat.GridExportKWH * interval.gridExportPrice
						}
						dt.stats.GridOnlyCostDollars += effectiveHomeKWH * interval.gridImportPrice
						dt.stats.SelfConsumptionCostDollars += shadowImportKWH * interval.gridImportPrice
						if interval.price.SeparateBatteryGenerationCredit {
							dt.stats.SelfConsumptionCreditDollars += shadowSolarExportKWH*interval.gridExportPrice + shadowBatExportKWH*interval.gridBatteryExportPrice
						} else {
							dt.stats.SelfConsumptionCreditDollars += shadowExportKWH * interval.gridExportPrice
						}
						dt.stats.SolarSavings += subStat.SolarToHomeKWH * interval.gridImportPrice
						dt.stats.AvoidedCost += subStat.BatteryToHomeKWH * interval.gridImportPrice
					}
					break
				}
			}
		}
	}

	// Finalize per-day SavingsStats and roll up into requested SavingsPeriods.
	// TODO: Consider using controller.BuildHourlyEnergyModel to forecast next-day load and solar
	// when evaluating current-day windows if a 24h plan is not available.
	for dIdx := range dailyTrackers {
		dt := &dailyTrackers[dIdx]
		if dt.hasStarted {
			valPeriod := dt.period
			hasNextDayIntervals := false
			for _, iv := range allIntervals {
				if !iv.stat.TSHourStart.Before(dt.period.End) {
					hasNextDayIntervals = true
					break
				}
			}
			if !hasNextDayIntervals && !dt.lastIntervalEnd.IsZero() && dt.lastIntervalEnd.Before(valPeriod.End) {
				valPeriod.End = dt.lastIntervalEnd
			}
			dt.nextDayValuationDollarsPerKWH = calculateNextDayValuationPrice(
				valPeriod,
				allIntervals,
				latestActionWithPlan,
				*dt,
				prices,
				oneWayEff,
				baselineReserveForTime(valPeriod.End),
				settings.GridExportSolar,
			)
		}
		finalizeSavingsStats(&dt.stats, dt.storedEnergyDeltaKWH, dt.nextDayValuationDollarsPerKWH)
	}

	results := make([]types.SavingsStats, len(periods))
	for pIdx, p := range periods {
		results[pIdx] = rollupDailySavingsStats(p, dailyTrackers)
	}

	return results, filteredActions, nil
}

type dailySavingsTracker struct {
	period                        savingsPeriod
	stats                         types.SavingsStats
	hasStarted                    bool
	lastIntervalEnd               time.Time
	endBatterySOC                 float64
	endShadowSOC                  float64
	batteryCapacityKWH            float64
	storedEnergyDeltaKWH          float64
	nextDayValuationDollarsPerKWH float64
}

type savingsSubInterval struct {
	stat                   types.EnergyStats
	price                  types.Price
	duration               float64
	gridImportPrice        float64
	gridExportPrice        float64
	gridBatteryExportPrice float64
	buyAllSellAll          bool
}

func calculateNextDayValuationPrice(
	p savingsPeriod,
	allIntervals []savingsSubInterval,
	latestActionWithPlan types.Action,
	dt dailySavingsTracker,
	prices []types.Price,
	oneWayEff float64,
	reserveSOC float64,
	gridExportSolar bool,
) float64 {
	if oneWayEff <= 0 || oneWayEff > 1.0 {
		oneWayEff = math.Sqrt(defaultRoundTripEfficiency)
	}
	nextDayEnd := p.End.Add(24 * time.Hour)
	capKWH := dt.batteryCapacityKWH
	if capKWH <= 0 {
		capKWH = defaultValuationCapacityKWH
	}
	if reserveSOC < 0 || reserveSOC > 100 {
		reserveSOC = minDefaultInitialSOC
	}

	// The marginal value of the stored energy difference between the actual and shadow batteries
	// depends on where that specific [lowSOC, highSOC] band sits in the battery:
	//   - If both batteries are high enough to cover overnight load without hitting reserveSOC and
	//     both refill to 100% from midday solar, the extra energy in highSOC only produces extra
	//     midday solar export (or $0 curtailment if export is disabled), not avoided retail imports.
	//   - If the lower battery drains to reserveSOC during overnight/morning load while the higher
	//     battery continues discharging, the band avoids retail grid imports during those load hours.
	// Ordering lowSOC <= highSOC keeps initialDiffDCKWH > 0 and valueDiffDollars >= 0 so
	// simulateValuationWindow always returns a positive $/kWh unit rate for the [lowSOC, highSOC]
	// band, which finalizeSavingsStats then multiplies by the signed storedEnergyDeltaKWH.
	lowSOC := max(reserveSOC, min(dt.endBatterySOC, dt.endShadowSOC))
	highSOC := max(lowSOC, max(dt.endBatterySOC, dt.endShadowSOC))
	type valuationInterval struct {
		loadKWH       float64
		solarKWH      float64
		importPrice   float64
		exportPrice   float64
		buyAllSellAll bool
	}

	// storedEnergyDeltaKWH is measured in DC battery SOC kWh, which yields oneWayEff kWh
	// of AC energy when discharged to cover home load or exported. Simulate two self-consumption
	// trajectories starting from lowSOC and highSOC across the next 24h so morning drain to
	// reserve, midday solar refill/curtailment, and afternoon peak discharge are weighted at
	// the exact hours and prices where the two trajectories converge.
	simulateValuationWindow := func(intervals []valuationInterval) (float64, bool) {
		var grossLoadCost, grossLoadKWH float64
		var nextLoadCost, nextLoadKWH float64
		var totalSolarSurplus float64
		for _, iv := range intervals {
			grossLoadCost += iv.loadKWH * iv.importPrice
			grossLoadKWH += iv.loadKWH
			netLoad := max(0, iv.loadKWH-iv.solarKWH)
			solarSurplus := max(0, iv.solarKWH-iv.loadKWH)
			nextLoadCost += netLoad * iv.importPrice
			nextLoadKWH += netLoad
			totalSolarSurplus += solarSurplus
		}
		if grossLoadKWH <= 0 && totalSolarSurplus <= 0 {
			return 0, false
		}

		dMax := max(0.1, ((100.0-reserveSOC)/100.0)*capKWH)
		dLow := max(0, min(dMax, ((lowSOC-reserveSOC)/100.0)*capKWH))
		dHigh := max(dLow, min(dMax, ((highSOC-reserveSOC)/100.0)*capKWH))
		// simulateValuationWindow returns a $/kWh rate (valueDiffDollars / initialDiffDCKWH).
		// When endBatterySOC and endShadowSOC are equal (or both at/below reserveSOC) at the end
		// of a day, dHigh == dLow would cause a division by zero and we still need a valid $/kWh
		// valuation rate for this day in case an earlier paused/ignored transition left a non-zero
		// storedEnergyDeltaKWH or rollupDailySavingsStats uses this day's rate to value a multi-day
		// period's cumulative delta. Falling back to [0, dMax] (empty at reserveSOC vs full at 100% SOC)
		// evaluates the average $/kWh value across the full usable battery capacity over the next 24h.
		if dHigh-dLow <= 1e-6 {
			dLow = 0
			dHigh = dMax
		}
		initialDiffDCKWH := dHigh - dLow

		var valueDiffDollars float64
		for _, iv := range intervals {
			solarSurplus := max(0, iv.solarKWH-iv.loadKWH)
			if solarSurplus > 0 {
				chargeLowDC := min(solarSurplus*oneWayEff, max(0, dMax-dLow))
				chargeHighDC := min(solarSurplus*oneWayEff, max(0, dMax-dHigh))
				dLow += chargeLowDC
				dHigh += chargeHighDC
				convergedSolarDC := max(0, chargeLowDC-chargeHighDC)
				if gridExportSolar {
					if iv.buyAllSellAll {
						valueDiffDollars += (convergedSolarDC / oneWayEff) * iv.importPrice
					} else {
						valueDiffDollars += convergedSolarDC * iv.exportPrice * oneWayEff
					}
				}
			}
			netLoad := max(0, iv.loadKWH-iv.solarKWH)
			if netLoad > 0 {
				disLowDC := min(netLoad/oneWayEff, dLow)
				disHighDC := min(netLoad/oneWayEff, dHigh)
				dLow -= disLowDC
				dHigh -= disHighDC
				convergedLoadDC := max(0, disHighDC-disLowDC)
				valueDiffDollars += convergedLoadDC * iv.importPrice * oneWayEff
			}
		}

		// If the highSOC and lowSOC trajectories have not fully converged by the end of the 24h
		// lookahead window (because neither battery ever hit 100% full or drained to reserveSOC),
		// remDCKWH is the remaining unconverged DC energy difference still stored in the battery.
		// Value that remaining inventory at the window's load-weighted average import price
		// (scaled by oneWayEff), since it will eventually discharge to offset future home load.
		remDCKWH := max(0, dHigh-dLow)
		if remDCKWH > 0 {
			avgLoadImp := 0.0
			if nextLoadKWH > 0 {
				avgLoadImp = nextLoadCost / nextLoadKWH
			} else if grossLoadKWH > 0 {
				avgLoadImp = grossLoadCost / grossLoadKWH
			}
			valueDiffDollars += remDCKWH * avgLoadImp * oneWayEff
		}

		return valueDiffDollars / initialDiffDCKWH, true
	}

	// 1. Check actual next-24h intervals [p.End, p.End + 24h)
	var actualValIntervals []valuationInterval
	for _, iv := range allIntervals {
		ts := iv.stat.TSHourStart
		if !ts.Before(p.End) && ts.Before(nextDayEnd) {
			homeKWH := max(iv.stat.HomeKWH, iv.stat.SolarToHomeKWH+iv.stat.BatteryToHomeKWH)
			actualValIntervals = append(actualValIntervals, valuationInterval{
				loadKWH:       homeKWH,
				solarKWH:      iv.stat.SolarKWH,
				importPrice:   iv.gridImportPrice,
				exportPrice:   iv.gridExportPrice,
				buyAllSellAll: iv.buyAllSellAll,
			})
		}
	}
	if val, ok := simulateValuationWindow(actualValIntervals); ok {
		return val
	}

	// 2. Check latestActionWithPlan future periods (only when p.End is near/within the plan horizon)
	if latestActionWithPlan.Plan != nil && len(latestActionWithPlan.Plan.Periods) > 0 {
		planBuyAllSellAll := len(prices) > 0 && prices[len(prices)-1].BuyAllSellAll
		evalPlanWindow := func(filter func(types.PlanPeriod) bool) (float64, bool) {
			var planValIntervals []valuationInterval
			for _, pp := range latestActionWithPlan.Plan.Periods {
				if !filter(pp) {
					continue
				}
				planValIntervals = append(planValIntervals, valuationInterval{
					loadKWH:       pp.LoadKWH,
					solarKWH:      pp.SolarKWH,
					importPrice:   pp.ImportDollars,
					exportPrice:   pp.ExportDollars,
					buyAllSellAll: planBuyAllSellAll,
				})
			}
			return simulateValuationWindow(planValIntervals)
		}

		if val, ok := evalPlanWindow(func(pp types.PlanPeriod) bool {
			return !pp.TSStart.Before(p.End) && pp.TSStart.Before(nextDayEnd)
		}); ok {
			return val
		}
		planStart := latestActionWithPlan.Plan.Periods[0].TSStart
		if !p.End.Before(planStart) {
			if val, ok := evalPlanWindow(func(types.PlanPeriod) bool { return true }); ok {
				return val
			}
		}
	}

	// 3. Fallback to the period's own load-weighted average import price
	if dt.stats.HomeUsed > 0 && dt.stats.GridOnlyCostDollars > 0 {
		return (dt.stats.GridOnlyCostDollars / dt.stats.HomeUsed) * oneWayEff
	}

	// 4. Fallback to simple average import price in the period
	var priceSum float64
	var priceCount int
	for _, pr := range prices {
		if !pr.TSStart.Before(p.Start) && pr.TSStart.Before(p.End) {
			priceSum += pr.ImportRateDollars()
			priceCount++
		}
	}
	if priceCount > 0 {
		return (priceSum / float64(priceCount)) * oneWayEff
	}
	return 0
}

// isShadowIgnoredAction returns true when the interval is under a pause, emergency mode,
// grid outage, or active VPP dispatch. Note that ActionReasonVPPPrep is intentionally NOT
// ignored here so RateRudder gets credit for pre-charging during cheap off-peak hours ahead
// of a VPP event rather than forcing a charge at expensive pre-event/event rates.
func isShadowIgnoredAction(a types.Action) bool {
	return a.Paused ||
		a.Reason == types.ActionReasonEmergencyMode ||
		a.SystemStatus.EmergencyMode ||
		a.Reason == types.ActionReasonGridUnavailable ||
		a.SystemStatus.GridUnavailable ||
		a.Reason == types.ActionReasonVPPActive ||
		a.SystemStatus.VPPActive
}

// getShadowIgnoredFraction calculates the fraction of the interval [hStart, hStart+dur)
// where the system was paused, in emergency mode (storm hedge), in a grid outage, or in a VPP event.
func getShadowIgnoredFraction(hStart time.Time, dur time.Duration, actions []types.Action) float64 {
	if dur <= 0 || len(actions) == 0 {
		return 0
	}
	hEnd := hStart.Add(dur)
	ignoredDuration := time.Duration(0)

	var lastStateIgnored bool
	var lastActionTime time.Time

	for _, a := range actions {
		if a.Timestamp.Before(hStart) {
			lastStateIgnored = isShadowIgnoredAction(a)
			lastActionTime = a.Timestamp
		} else if a.Timestamp.Before(hEnd) {
			if lastStateIgnored {
				startPeriod := hStart
				if lastActionTime.After(hStart) {
					startPeriod = lastActionTime
				}
				ignoredDuration += a.Timestamp.Sub(startPeriod)
			}
			lastStateIgnored = isShadowIgnoredAction(a)
			lastActionTime = a.Timestamp
		} else {
			break
		}
	}

	if lastStateIgnored {
		startPeriod := hStart
		if lastActionTime.After(hStart) {
			startPeriod = lastActionTime
		}
		if startPeriod.Before(hEnd) {
			ignoredDuration += hEnd.Sub(startPeriod)
		}
	}

	return max(0, min(1, float64(ignoredDuration)/float64(dur)))
}

// buildDailySavingsPeriods slices the overall range [minStart, maxEnd) into contiguous,
// non-overlapping 1-day savingsPeriod buckets in the site's local timezone (siteLoc).
//
// Why this exists:
// Callers typically request overlapping multi-day windows in a single call—for example:
//   - Period 0 (Today):        [Oct 13 00:00, Oct 14 00:00)
//   - Period 1 (Last 7 Days):  [Oct 07 00:00, Oct 14 00:00)
//   - Period 2 (Last 30 Days): [Sep 14 00:00, Oct 14 00:00)
//
// Instead of tracking those 3 overlapping windows separately during the simulation,
// buildDailySavingsPeriods turns [Sep 14 00:00, Oct 14 00:00) into 30 individual 1-day
// buckets ([Sep 14, Sep 15), [Sep 15, Sep 16), ..., [Oct 13, Oct 14)). Each 1-day bucket
// can be cached independently in Firestore and rolled up via rollupDailySavingsStats into
// any of the requested periods (Today = last 1 bucket, 7d = last 7 buckets, 30d = all 30 buckets).
//
// How it works:
//  1. Collects daily cut points by stepping 1 calendar day at a time from minStart to maxEnd
//     in siteLoc (using AddDate(0, 0, 1) so 23h/25h DST transition days stay aligned to local midnight).
//  2. Also inserts every explicit p.Start and p.End from periods into the cut-point set so no
//     bucket ever straddles the boundary of a requested period.
//  3. Sorts the unique cut points and pairs adjacent timestamps (splits[i], splits[i+1]) into
//     contiguous [Start, End) buckets.
func buildDailySavingsPeriods(minStart, maxEnd time.Time, periods []savingsPeriod, siteLoc *time.Location) []savingsPeriod {
	if siteLoc == nil {
		siteLoc = time.UTC
	}
	// splitSet deduplicates cut points by UnixNano timestamp.
	splitSet := make(map[int64]time.Time)
	addSplit := func(t time.Time) {
		if !t.Before(minStart) && !t.After(maxEnd) {
			splitSet[t.UnixNano()] = t.In(siteLoc)
		}
	}

	// 1. Add outer bounds and step 1 local calendar day at a time across [minStart, maxEnd).
	addSplit(minStart)
	addSplit(maxEnd)
	for cur := minStart.In(siteLoc); cur.Before(maxEnd); {
		next := cur.AddDate(0, 0, 1)
		if !next.After(cur) {
			next = cur.Add(24 * time.Hour)
		}
		if next.Before(maxEnd) {
			addSplit(next)
		}
		cur = next
	}

	// 2. Include all explicit period start/end boundaries so every requested period aligns
	// with exact bucket boundaries.
	for _, p := range periods {
		addSplit(p.Start)
		addSplit(p.End)
	}

	// 3. Sort cut points chronologically and pair adjacent points into [splits[i], splits[i+1]) buckets.
	splits := make([]time.Time, 0, len(splitSet))
	for _, t := range splitSet {
		splits = append(splits, t)
	}
	slices.SortFunc(splits, func(a, b time.Time) int {
		return a.Compare(b)
	})

	if len(splits) < 2 {
		return []savingsPeriod{{Start: minStart, End: maxEnd}}
	}

	daily := make([]savingsPeriod, 0, len(splits)-1)
	for i := 0; i < len(splits)-1; i++ {
		if splits[i].Before(splits[i+1]) {
			daily = append(daily, savingsPeriod{
				Start: splits[i],
				End:   splits[i+1],
			})
		}
	}
	return daily
}

func finalizeSavingsStats(st *types.SavingsStats, storedEnergyDeltaKWH, nextDayValuationDollarsPerKWH float64) {
	clampNearZero := func(v float64) float64 {
		if math.Abs(v) < 1e-9 {
			return 0
		}
		return v
	}

	storedEnergyDeltaKWH = clampNearZero(storedEnergyDeltaKWH)
	st.StoredEnergyValueDollars = clampNearZero(storedEnergyDeltaKWH * nextDayValuationDollarsPerKWH)

	actualNetCost := st.Cost - st.Credit
	selfConsumptionNetCost := st.SelfConsumptionCostDollars - st.SelfConsumptionCreditDollars

	st.SolarAndBatterySavingsDollars = clampNearZero(st.GridOnlyCostDollars - selfConsumptionNetCost)
	st.RateRudderSavingsDollars = clampNearZero((selfConsumptionNetCost - actualNetCost) + st.StoredEnergyValueDollars)
	st.TotalSavingsDollars = clampNearZero(st.SolarAndBatterySavingsDollars + st.RateRudderSavingsDollars)
	st.BatterySavings = clampNearZero(st.TotalSavingsDollars - st.SolarSavings)
}

// rollupDailySavingsStats aggregates per-day trackers within [p.Start, p.End) into a single period SavingsStats.
func rollupDailySavingsStats(p savingsPeriod, dailyTrackers []dailySavingsTracker) types.SavingsStats {
	agg := types.SavingsStats{
		Timestamp:    p.Start,
		EndTimestamp: p.End,
	}
	var storedEnergyDeltaKWH float64
	var nextDayValuationDollarsPerKWH float64
	for _, dt := range dailyTrackers {
		if dt.stats.Timestamp.Before(p.Start.Add(-time.Minute)) || dt.stats.EndTimestamp.After(p.End.Add(time.Minute)) {
			continue
		}
		agg.HomeUsed += dt.stats.HomeUsed
		agg.SolarGenerated += dt.stats.SolarGenerated
		agg.GridImported += dt.stats.GridImported
		agg.GridExported += dt.stats.GridExported
		agg.BatteryUsed += dt.stats.BatteryUsed
		agg.Cost += dt.stats.Cost
		agg.Credit += dt.stats.Credit
		agg.GridOnlyCostDollars += dt.stats.GridOnlyCostDollars
		agg.SelfConsumptionCostDollars += dt.stats.SelfConsumptionCostDollars
		agg.SelfConsumptionCreditDollars += dt.stats.SelfConsumptionCreditDollars
		agg.SolarSavings += dt.stats.SolarSavings
		agg.AvoidedCost += dt.stats.AvoidedCost
		storedEnergyDeltaKWH += dt.storedEnergyDeltaKWH
		if dt.stats.Estimated {
			agg.Estimated = true
		}
		if dt.batteryCapacityKWH > 0 {
			nextDayValuationDollarsPerKWH = dt.nextDayValuationDollarsPerKWH
		}
	}
	finalizeSavingsStats(&agg, storedEnergyDeltaKWH, nextDayValuationDollarsPerKWH)
	return agg
}
