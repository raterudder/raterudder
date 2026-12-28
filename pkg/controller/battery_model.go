package controller

import (
	"context"
	"log/slog"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/types"
)

const (
	// batteryModelMinSamples is the minimum number of clean multi-hour discharge or charge
	// blocks required before overriding the static baseline efficiency parameters.
	batteryModelMinSamples = 10

	// batteryModelMinFitR2 is the minimum ordinary-least-squares R² required on the
	// MAD-trimmed blocks before accepting learned discharge or charge parameters.
	batteryModelMinFitR2 = 0.80

	// batteryModelMinEffBound and batteryModelMaxEffBound bound learned one-way AC/DC
	// efficiencies. Values slightly above 1.0 (up to 1.06) are physically valid when a
	// battery's true usable capacity per 100% SOC exceeds its nominal nameplate capacity
	// (e.g., Enphase IQ 5P or Tesla PW3 with reserve headroom).
	batteryModelMinEffBound = 0.80
	batteryModelMaxEffBound = 1.06

	// batteryModelRawMinEff and batteryModelRawMaxEff reject implausible raw OLS slopes
	// before Bayesian shrinkage toward the baseline prior.
	batteryModelRawMinEff = 0.70
	batteryModelRawMaxEff = 1.15

	// batteryModelMaxBlockHours caps contiguous block length when aggregating hourly
	// telemetry into multi-hour OLS samples to keep both sample count and SOC delta resolution high.
	batteryModelMaxBlockHours = 6

	// batteryModelMaxFixedOverheadFraction caps learned fixed discharge inverter/BMS overhead
	// as a fraction of battery capacity per hour (1.5% cap/hr = 450 W on a 30 kWh system).
	batteryModelMaxFixedOverheadFraction = 0.015

	// batteryModelMinNegInterceptFraction rejects discharge OLS fits whose raw or shrunk
	// intercept is more negative than -1.0% cap/hr (a sign of corrupted SOC calibration).
	batteryModelMinNegInterceptFraction = -0.01

	// Clean hourly block-selection thresholds.
	batteryModelMinReserveFloorSOC  = 2.0  // Floor (%) below which reserve-edge SOC readings are excluded
	batteryModelReserveMarginSOC    = 1.0  // Buffer (%) above reserve floor to avoid reserve-clamping bias
	batteryModelMaxDischargeSOC     = 99.5 // Exclude top-of-charge saturation during discharge blocks
	batteryModelMaxChargeSOC        = 99.0 // Exclude CV taper/saturation near 100% during charge blocks
	batteryModelMaxOppositeFlowKWH  = 0.02 // Max opposite-direction energy (kWh/hr) for a pure charge/discharge hour
	batteryModelMinDischargeHourKWH = 0.25 // Minimum metered discharge energy (kWh/hr) per hour and block average
	batteryModelMinChargeHourKWH    = 0.50 // Minimum metered charge energy (kWh/hr) per hour
	batteryModelMinChargeBlockAvgKW = 0.40 // Minimum block-average charge rate (kW)
	batteryModelMinBlockSOCDeltaKW  = 0.05 // Minimum implied SOC power delta (kW) to filter quantization noise

	// MAD outlier trimming parameters.
	batteryModelMADSigmaMultiplier    = 3.5    // Reject blocks beyond 3.5 robust standard deviations
	batteryModelMADToStdDevScale      = 1.4826 // Consistency factor converting MAD to Gaussian sigma
	batteryModelDischargeMADFloorFrac = 0.015  // Minimum discharge residual MAD floor as fraction of cap/hr
	batteryModelChargeMADFloorRatio   = 0.06   // Minimum charge ratio (y/x) MAD floor

	// Ridge / Bayesian shrinkage priors toward baseline parameters.
	batteryModelDischargePriorSamples      = 12.0 // Pseudo-observations anchoring discharge slope to 1/baselineEff
	batteryModelDischargePriorRateFraction = 0.04 // Characteristic C-rate (4%/hr) scaling the discharge slope prior
	batteryModelDischargeInterceptPriorWt  = 3.0  // Pseudo-observations shrinking fixed discharge overhead toward 0 kW
	batteryModelChargePriorSamples         = 10.0 // Pseudo-observations anchoring charge efficiency to baselineEff
	batteryModelChargePriorRateFraction    = 0.15 // Characteristic C-rate (15%/hr) scaling the charge slope prior

	// batteryHeaterMinFlaggedHours is the minimum number of clean hours with HadBatteryHeating
	// required before marking a site as having an active resistive battery heater.
	batteryHeaterMinFlaggedHours = 2

	// batteryHeaterDefaultTriggerTempC is the fallback outdoor temperature threshold (°C) used
	// when a site has flagged heating hours but fewer than 2 matching weather readings.
	batteryHeaterDefaultTriggerTempC = 5.0

	// batteryHeaterMinTriggerTempC and heaterMaxTriggerTempC clamp the learned outdoor trigger
	// temperature (°C) to physically plausible LFP heating thresholds (35–46°F).
	batteryHeaterMinTriggerTempC = 2.0
	batteryHeaterMaxTriggerTempC = 8.0

	// batteryHeaterTriggerMarginC adds a 1°C safety margin above the 85th-percentile outdoor
	// temperature of observed heating hours to account for overnight thermal lag.
	batteryHeaterTriggerMarginC = 1.0

	// batteryHeaterPeakPriorCapFrac is the Bayesian prior for full-on resistive heater power as
	// a fraction of battery capacity per hour (2.6% cap/hr ≈ 390 W per 15 kWh unit).
	batteryHeaterPeakPriorCapFrac = 0.026
	batteryHeaterPeakPriorWeight  = 3.0
	batteryHeaterMinPeakCapFrac   = 0.015
	batteryHeaterMaxPeakCapFrac   = 0.045

	// batteryHeaterMaxSampleCapFrac rejects implausible single-hour excess drain samples above
	// 8% cap/hr (e.g. 2.4 kW on a 30 kWh battery) when estimating heater power.
	batteryHeaterMaxSampleCapFrac = 0.08

	// batteryHeaterBurstHours is the front-loaded resistive warmup duration (0.50h = 30 min)
	// shared between active heating at step 0 and upcoming cold morning warmups.
	batteryHeaterBurstHours = 0.50

	// batteryHeaterMorningStartHour and heaterMorningEndHour define the local morning cold-start
	// warmup window (06:00–08:59 local) where ~84% of FranklinWH heating cycles occur.
	batteryHeaterMorningStartHour = 6
	batteryHeaterMorningEndHour   = 9

	// Cold-start pre-heat stall learning and thermal soak parameters.
	// When an outdoor battery cold-soaks below TriggerTempC, commanding ChargeAny triggers a
	// resistive pre-heat phase during which DC charging is stalled (0 kW net SOC gain) until
	// the cells warm above the BMS charge-under-temperature cutoff.
	batteryPreHeatStallPriorHours  = 0.50 // 30 min Bayesian prior for cold (0..TriggerTempC) pre-heat stall
	batteryPreHeatStallPriorWeight = 1.0  // 1 pseudo-observation so 1-2 real cold stalls adapt rapidly
	batteryPreHeatStallMinHours    = 0.33 // 20 min minimum modeled pre-heat stall
	batteryPreHeatStallMaxHours    = 2.00 // 120 min maximum modeled pre-heat stall (empirical fleet max ~120m)
	batteryPreHeatSubZeroFallback  = 0.75 // 45 min Bayesian prior for sub-zero (<0°C) pre-heat stall
	batteryColdSoakThresholdHours  = 5.50 // weighted idle cold hours before pack requires pre-heating (empirically calibrated)
	batteryColdSoakSubZeroMult     = 1.25 // faster thermal cooling rate when ambient < 0°C (~4.4h sub-zero vs 5.5h above freezing)
	batteryThermalActiveCRate      = 0.06 // minimum C-rate (e.g. 1.8 kW on 30 kWh) generating meaningful cell self-heating
	batteryThermalActiveMinKW      = 1.00 // floor (kW) on active thermal self-heating power threshold
)

// BatteryModel holds physical battery conversion parameters for SOC simulation.
// When learned from site history, DischargeEff and ChargeEff absorb any systematic offset
// between nominal nameplate capacity and true usable energy per 100% SOC, while
// DischargeFixedKW captures constant inverter/BMS parasitic draw during active discharge.
type BatteryModel struct {
	EffectiveCapacityKWH float64
	DischargeEff         float64
	DischargeFixedKW     float64
	ChargeEff            float64

	Source           string
	DischargeSamples int
	ChargeSamples    int
}

// BaselineBatteryModel returns the static physics fallback matching resolveRoundTripEfficiency.
func BaselineBatteryModel(roundTripEff float64, currentStatus types.SystemStatus) BatteryModel {
	effRT := resolveRoundTripEfficiency(roundTripEff, currentStatus)
	oneWayEff := math.Sqrt(effRT)
	return BatteryModel{
		EffectiveCapacityKWH: currentStatus.BatteryCapacityKWH,
		DischargeEff:         oneWayEff,
		ChargeEff:            oneWayEff,
		Source:               "baseline",
	}
}

// resolveEfficiencies returns the effective one-way charge efficiency, discharge efficiency,
// and fixed discharge overhead (kW) for stepPhysics. A zero-value BatteryModel falls back to
// symmetric sqrt(roundTripEff) with zero fixed overhead so direct callers of stepPhysics remain
// backwards-compatible.
func (m BatteryModel) resolveEfficiencies(roundTripEff float64) (chargeEff, dischargeEff, dischargeFixedKW float64) {
	if m.ChargeEff > 0 && m.DischargeEff > 0 {
		return m.ChargeEff, m.DischargeEff, max(0.0, m.DischargeFixedKW)
	}
	oneWayEff := math.Sqrt(sanitizeRoundTripEfficiency(roundTripEff))
	return oneWayEff, oneWayEff, 0.0
}

// LearnBatteryModel fits per-site discharge efficiency, fixed discharge inverter/BMS overhead,
// and charge efficiency from completed hourly energy history using MAD-trimmed OLS with
// ridge/Bayesian shrinkage toward the static baseline prior.
//
// It requires only hourly EnergyStats (no 20-minute action polling or standby drift estimation)
// and safely falls back to BaselineBatteryModel whenever history is sparse, noisy (R² < 0.80),
// or out of physical bounds.
func LearnBatteryModel(
	ctx context.Context,
	history []types.EnergyStats,
	currentStatus types.SystemStatus,
	settings types.Settings,
) BatteryModel {
	model := BaselineBatteryModel(settings.GetOptimizationParams().RoundTripEfficiency, currentStatus)
	capKWH := currentStatus.BatteryCapacityKWH
	if capKWH <= 0 || math.IsNaN(capKWH) || len(history) == 0 {
		return model
	}

	sorted := slices.Clone(history)
	slices.SortFunc(sorted, func(a, b types.EnergyStats) int {
		return a.TSHourStart.Compare(b.TSHourStart)
	})

	// Collect pure discharge hours away from reserve and 100% SOC edges where BMS clamping
	// or cell-balancing plateaus distort the linear relationship between SOC delta and kWh.
	minReserveSOC := max(settings.MinBatterySOC, batteryModelMinReserveFloorSOC)
	disX, disY := collectBatteryModelBlocks(sorted, capKWH, batteryModelMinDischargeHourKWH, false, func(h types.EnergyStats) bool {
		return h.BatteryChargedKWH < batteryModelMaxOppositeFlowKWH &&
			h.SolarToBatteryKWH < batteryModelMaxOppositeFlowKWH &&
			h.BatteryUsedKWH >= batteryModelMinDischargeHourKWH &&
			h.MinBatterySOC > minReserveSOC+batteryModelReserveMarginSOC &&
			h.MaxBatterySOC < batteryModelMaxDischargeSOC
	})
	fitBatteryDischarge(disX, disY, &model)

	// Collect pure charge hours below the 99% CV taper region (charge rate is typically
	// high enough that fixed overhead is negligible, so fitBatteryCharge uses zero intercept).
	chgX, chgY := collectBatteryModelBlocks(sorted, capKWH, batteryModelMinChargeBlockAvgKW, true, func(h types.EnergyStats) bool {
		return h.BatteryUsedKWH < batteryModelMaxOppositeFlowKWH &&
			h.BatteryChargedKWH >= batteryModelMinChargeHourKWH &&
			h.MaxBatterySOC < batteryModelMaxChargeSOC
	})
	fitBatteryCharge(chgX, chgY, &model)

	// Track whether both directions were learned, only one direction fell back to baseline,
	// or neither had enough clean data.
	if model.DischargeSamples > 0 && model.ChargeSamples > 0 {
		model.Source = "learned"
	} else if model.DischargeSamples+model.ChargeSamples > 0 {
		model.Source = "blended"
	}

	if model.Source != "baseline" {
		log.Ctx(ctx).DebugContext(ctx, "learned per-site battery model",
			slog.String("source", model.Source),
			slog.Float64("dischargeEff", model.DischargeEff),
			slog.Float64("dischargeFixedKW", model.DischargeFixedKW),
			slog.Float64("chargeEff", model.ChargeEff),
			slog.Int("dischargeSamples", model.DischargeSamples),
			slog.Int("chargeSamples", model.ChargeSamples),
		)
	}

	return model
}

// collectBatteryModelBlocks aggregates contiguous clean hourly stats into 2..6 hour blocks
// and returns per-hour average metered energy (xs, kW) and nominal SOC energy delta (ys, kW).
//
// Aggregating across 2..6 consecutive hours dramatically reduces 1% integer SOC quantization
// noise (which is 0.3 kWh on a 30 kWh battery) while keeping enough independent blocks for OLS.
func collectBatteryModelBlocks(
	sorted []types.EnergyStats,
	capKWH, minAvgKW float64,
	isCharge bool,
	match func(types.EnergyStats) bool,
) (xs, ys []float64) {
	for i, j := 0, 0; i < len(sorted); i = max(j, i+1) {
		// Extend [i, j) across contiguous 1-hour records free of heating, outages,
		// emergency backup, or VPP events that distort normal SOC-to-energy ratios.
		for j = i; j < len(sorted) &&
			!sorted[j].HadBatteryHeating &&
			!sorted[j].HadBatteryUnderTemp &&
			!sorted[j].HadGridUnavailable &&
			!sorted[j].HadEmergencyMode &&
			!sorted[j].HadVPPActive &&
			match(sorted[j]) &&
			(j == i || sorted[j].TSHourStart.Sub(sorted[j-1].TSHourStart) == time.Hour); j++ {
		}
		// Slice the clean run into non-overlapping 2..6 hour segments (skipping 1-hour runs
		// where single-hour SOC quantization error dominates).
		for p := i; p+1 < j; {
			k := min(batteryModelMaxBlockHours, j-p)
			seg := sorted[p : p+k]
			p += k

			// Because the run is strictly monotonic (pure discharge or pure charge),
			// MaxBatterySOC of the first hour and MinBatterySOC of the last hour give the
			// full end-to-end SOC sweep across the k-hour block (and vice versa for charging).
			sumEnergyKWH := 0.0
			socDeltaPct := seg[0].MaxBatterySOC - seg[k-1].MinBatterySOC
			if isCharge {
				socDeltaPct = seg[k-1].MaxBatterySOC - seg[0].MinBatterySOC
			}
			for _, h := range seg {
				if isCharge {
					sumEnergyKWH += h.BatteryChargedKWH
				} else {
					sumEnergyKWH += h.BatteryUsedKWH
				}
			}
			avgMeteredKW := sumEnergyKWH / float64(k)
			avgSOCDeltaKW := (socDeltaPct / 100.0) * capKWH / float64(k)
			if avgMeteredKW >= minAvgKW && avgSOCDeltaKW > batteryModelMinBlockSOCDeltaKW {
				xs = append(xs, avgMeteredKW)
				ys = append(ys, avgSOCDeltaKW)
			}
		}
	}
	return xs, ys
}

// fitBatteryDischarge fits y = DischargeFixedKW + (1 / DischargeEff) * x on MAD-trimmed
// discharge blocks with ridge shrinkage toward (a=0, b=1/baselineDischargeEff).
//
// Here x is metered AC discharge power (kW) and y is nominal battery SOC drain rate (kW).
// Fitting an intercept captures constant inverter/BMS self-consumption that disproportionately
// affects low-load peak windows, while the slope 1/DischargeEff absorbs both proportional
// conversion loss and any systematic offset between nameplate and true usable capacity.
func fitBatteryDischarge(xs, ys []float64, model *BatteryModel) {
	capKWH := model.EffectiveCapacityKWH
	// Pass 1: initial OLS fit to compute per-block residuals for MAD outlier rejection.
	_, _, _, _, a0, b0, ok := batteryOLSStats(xs, ys)
	if !ok {
		return
	}
	tx, ty := filterBatterySamplesByMAD(xs, ys, batteryModelDischargeMADFloorFrac*capKWH, func(x, y float64) float64 {
		return y - (a0 + b0*x)
	})
	// Pass 2: verify trimmed data still has enough samples, positive slope, plausible
	// intercept, and strong linear fit (R² >= 0.80) before overriding baseline.
	sx, sy, sxx, sxy, a0, b0, ok := batteryOLSStats(tx, ty)
	if !ok || b0 <= 0 || a0 < batteryModelMinNegInterceptFraction*capKWH || !batteryFitR2AtLeast(tx, ty, sy, a0, b0) {
		return
	}

	// Solve the ridge-regularized 2x2 normal equations minimizing:
	//   Σ(y - a - b*x)² + w_a*(a - 0)² + w_b*(b - priorSlope)²
	// This prevents overfitting on sites with narrow load variance while letting strong,
	// well-separated multi-week data dominate.
	priorRateKW := batteryModelDischargePriorRateFraction * capKWH
	priorSlopeWeight := batteryModelDischargePriorSamples * priorRateKW * priorRateKW
	priorSlope := 1.0 / model.DischargeEff
	a00 := float64(len(tx)) + batteryModelDischargeInterceptPriorWt
	a11 := sxx + priorSlopeWeight
	r1 := sxy + priorSlopeWeight*priorSlope
	det := a00*a11 - sx*sx
	if det <= 1e-12 {
		return
	}
	fixedKW := (sy*a11 - sx*r1) / det
	slope := (a00*r1 - sy*sx) / det
	if fixedKW < batteryModelMinNegInterceptFraction*capKWH {
		return
	}

	// If the shrunk intercept hits the [0, 1.5% cap/hr] bounds, re-solve the 1D slope
	// conditioned on the clamped fixedKW so the total predicted drain stays unbiased.
	clampedFixedKW := min(max(fixedKW, 0.0), batteryModelMaxFixedOverheadFraction*capKWH)
	if clampedFixedKW != fixedKW {
		fixedKW = clampedFixedKW
		slope = (sxy - fixedKW*sx + priorSlopeWeight*priorSlope) / (sxx + priorSlopeWeight)
	}
	if slope <= 0 {
		return
	}
	rawEff := 1.0 / slope
	if rawEff < batteryModelRawMinEff || rawEff > batteryModelRawMaxEff {
		return
	}
	model.DischargeEff = min(max(rawEff, batteryModelMinEffBound), batteryModelMaxEffBound)
	model.DischargeFixedKW = fixedKW
	model.DischargeSamples = len(tx)
}

// fitBatteryCharge fits zero-intercept y = ChargeEff * x on MAD-trimmed charge blocks
// with ridge shrinkage toward the baseline charge efficiency prior.
//
// Charging typically occurs at high power (grid charge or strong solar), where SOC delta
// scales nearly linearly through the origin and adding a free intercept is poorly identified.
func fitBatteryCharge(xs, ys []float64, model *BatteryModel) {
	// Trim outlier blocks using the per-block efficiency ratio (y / x) via MAD.
	tx, ty := filterBatterySamplesByMAD(xs, ys, batteryModelChargeMADFloorRatio, func(x, y float64) float64 {
		return y / x
	})
	if len(tx) < batteryModelMinSamples {
		return
	}
	_, sy, sxx, sxy, _, _, _ := batteryOLSStats(tx, ty)
	if sxx <= 1e-9 {
		return
	}
	// Check raw zero-intercept OLS slope and R² before applying Bayesian shrinkage.
	rawEff := sxy / sxx
	if rawEff < batteryModelRawMinEff || rawEff > batteryModelRawMaxEff || !batteryFitR2AtLeast(tx, ty, sy, 0.0, rawEff) {
		return
	}
	// Shrink slope toward baseline ChargeEff: (Σxy + w*prior) / (Σx² + w).
	priorRateKW := batteryModelChargePriorRateFraction * model.EffectiveCapacityKWH
	priorWeight := batteryModelChargePriorSamples * priorRateKW * priorRateKW
	shrunkEff := (sxy + priorWeight*model.ChargeEff) / (sxx + priorWeight)
	model.ChargeEff = min(max(shrunkEff, batteryModelMinEffBound), batteryModelMaxEffBound)
	model.ChargeSamples = len(tx)
}

// batteryOLSStats accumulates sufficient statistics (Σx, Σy, Σx², Σxy) and computes the
// ordinary least squares intercept and slope for y = intercept + slope*x.
// Returns ok=false if fewer than batteryModelMinSamples points exist or x has zero variance.
func batteryOLSStats(xs, ys []float64) (sx, sy, sxx, sxy, intercept, slope float64, ok bool) {
	for i := range xs {
		sx += xs[i]
		sy += ys[i]
		sxx += xs[i] * xs[i]
		sxy += xs[i] * ys[i]
	}
	n := float64(len(xs))
	if len(xs) >= batteryModelMinSamples && n*sxx-sx*sx > 1e-9 {
		slope = (n*sxy - sx*sy) / (n*sxx - sx*sx)
		intercept = (sy - slope*sx) / n
		ok = true
	}
	return
}

// batteryFitR2AtLeast reports whether the linear model y = intercept + slope*x achieves
// coefficient of determination R² = 1 - SSE/SST >= batteryModelMinFitR2.
func batteryFitR2AtLeast(xs, ys []float64, sumY, intercept, slope float64) bool {
	meanY := sumY / float64(len(ys))
	sse, sst := 0.0, 0.0
	for i := range xs {
		resid := ys[i] - (intercept + slope*xs[i])
		diff := ys[i] - meanY
		sse += resid * resid
		sst += diff * diff
	}
	return sst > 1e-9 && 1.0-sse/sst >= batteryModelMinFitR2
}

// filterBatterySamplesByMAD removes outlier blocks whose score (e.g. OLS residual or charge
// ratio) deviates from the median by more than 3.5 robust standard deviations (1.4826 * MAD),
// floored at minFloor so tight, low-noise sites do not over-trim valid points.
func filterBatterySamplesByMAD(
	xs, ys []float64,
	minFloor float64,
	score func(x, y float64) float64,
) (tx, ty []float64) {
	if len(xs) < batteryModelMinSamples {
		return nil, nil
	}
	scores := make([]float64, len(xs))
	for i := range xs {
		scores[i] = score(xs[i], ys[i])
	}
	med := medianSortedOrCopy(scores)
	for i, v := range scores {
		scores[i] = math.Abs(v - med)
	}
	threshold := max(batteryModelMADSigmaMultiplier*batteryModelMADToStdDevScale*medianSortedOrCopy(scores), minFloor)
	for i, dev := range scores {
		if dev <= threshold {
			tx = append(tx, xs[i])
			ty = append(ty, ys[i])
		}
	}
	return tx, ty
}

// BatteryHeaterModel holds per-site learned cold-weather and resistive battery heater parameters.
type BatteryHeaterModel struct {
	Detected                 bool    // True when site is cold-exposed (HadBatteryHeating or HadBatteryUnderTemp observed)
	HasHeater                bool    // True when active resistive battery heating (HadBatteryHeating) was observed
	TriggerTempC             float64 // Outdoor temperature threshold (°C) below which cold heating/soak applies
	PeakPowerKW              float64 // Full-on resistive heater power draw (kW); 0 when HasHeater is false
	PreHeatStallHours        float64 // Headline learned pre-heat stall duration (hours) for reporting
	PreHeatStallColdHours    float64 // Learned pre-heat stall duration (hours) for 0°C <= temp < TriggerTempC
	PreHeatStallSubZeroHours float64 // Learned pre-heat stall duration (hours) for temp < 0°C (>= PreHeatStallColdHours)
	StallEpisodes            int     // Total observed stall episodes across both temperature bins
	FlaggedHours             int     // Total clean heating/under-temp flagged hours
}

// BatteryHeaterState carries per-day morning warmup accounting across forward simulation steps.
type BatteryHeaterState struct {
	MorningBurstDay       int
	MorningBurstUsedHours float64
}

// LearnBatteryHeaterModel detects whether a site has an active resistive battery heater from
// completed hourly EnergyStats (via HadBatteryHeating) and hourly ambient weather.
//
// Indoor/garage batteries with zero heating flags and ESS platforms without a heating flag
// remain Detected=false with zero impact on planning.
func LearnBatteryHeaterModel(
	ctx context.Context,
	history []types.EnergyStats,
	batteryModel BatteryModel,
	weather []types.Weather,
	settings types.Settings,
) BatteryHeaterModel {
	var hm BatteryHeaterModel
	capKWH := batteryModel.EffectiveCapacityKWH
	if capKWH <= 0 || math.IsNaN(capKWH) || math.IsInf(capKWH, 0) || len(history) == 0 {
		return hm
	}

	tempByHour := make(map[int64]float64, len(weather)*24)
	for _, w := range weather {
		for _, hw := range w.ForecastHours {
			if !math.IsNaN(hw.TemperatureC) && !math.IsInf(hw.TemperatureC, 0) {
				tempByHour[hw.TSHourStart.Truncate(time.Hour).UTC().Unix()] = hw.TemperatureC
			}
		}
	}

	_, dischargeEff, dischargeFixedKW := batteryModel.resolveEfficiencies(settings.GetOptimizationParams().RoundTripEfficiency)
	// Use the base MinBatterySOC floor rather than evaluating MinBatterySOCPeriods (which requires
	// per-hour historical Price periods). Hours clamped at a higher period reserve either draw heater
	// power via BatteryChargedKWH (>= 0.02, filtered out) or have zero SOC drop (extraKW <= 0, ignored),
	// and P75 + Bayesian shrinkage toward priorPeakKW absorbs occasional partial-hour clamping.
	minReserveSOC := max(settings.MinBatterySOC, batteryModelMinReserveFloorSOC)

	sorted := make([]types.EnergyStats, len(history))
	copy(sorted, history)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].TSHourStart.Before(sorted[j].TSHourStart)
	})

	// isValidDirectStallHour filters out historical non-heating BMS cold lockouts (PreHeatStallMinutes > 0
	// with HadBatteryHeating == false) while preserving genuine single-poll hour-boundary spills (<= 25m)
	// immediately preceding a HadBatteryHeating == true hour (e.g., 21:48 [C] -> 22:08 [HC]).
	isValidDirectStallHour := func(idx int) bool {
		h := sorted[idx]
		if h.PreHeatStallMinutes <= 0 || h.HadGridUnavailable || h.HadEmergencyMode || h.HadVPPActive {
			return false
		}
		if h.HadBatteryHeating {
			return true
		}
		if h.PreHeatStallMinutes <= 25 && idx+1 < len(sorted) {
			nextH := sorted[idx+1]
			dt := nextH.TSHourStart.Sub(h.TSHourStart)
			if dt > 0 && dt <= 90*time.Minute &&
				!nextH.HadGridUnavailable && !nextH.HadEmergencyMode && !nextH.HadVPPActive &&
				nextH.HadBatteryHeating &&
				(nextH.PreHeatStallMinutes > 0 || max(0.0, nextH.BatteryChargedKWH-nextH.SolarToBatteryKWH) > 0.2) {
				return true
			}
		}
		return false
	}

	var heatingTemps, underTempTemps, flaggedExtras []float64
	var heatingFlaggedHours int
	hasModernStallTelemetry := false
	for i := 0; i < len(sorted); i++ {
		h := sorted[i]
		if isValidDirectStallHour(i) {
			hasModernStallTelemetry = true
		}
		if (!h.HadBatteryHeating && !h.HadBatteryUnderTemp) || h.HadGridUnavailable || h.HadEmergencyMode || h.HadVPPActive {
			continue
		}
		hm.FlaggedHours++
		tempC, hasTemp := tempByHour[h.TSHourStart.Truncate(time.Hour).UTC().Unix()]
		if h.HadBatteryHeating {
			heatingFlaggedHours++
			if hasTemp {
				heatingTemps = append(heatingTemps, tempC)
			}
		} else if hasTemp {
			underTempTemps = append(underTempTemps, tempC)
		}

		// Estimate full-on heater draw (kW) on mid-SOC non-charging hours where HadBatteryHeating
		// is active and SOC delta is free of reserve/full clamping and solar/grid charge mixing.
		if !h.HadBatteryHeating {
			continue
		}
		inMidSOC := h.MinBatterySOC > minReserveSOC+batteryModelReserveMarginSOC && h.MaxBatterySOC < batteryModelMaxDischargeSOC
		if !inMidSOC || h.BatteryChargedKWH >= batteryModelMaxOppositeFlowKWH || h.SolarToBatteryKWH >= batteryModelMaxOppositeFlowKWH {
			continue
		}
		var extraKW float64
		if h.BatteryUsedKWH >= batteryModelMinDischargeHourKWH {
			actualKW := ((h.MaxBatterySOC - h.MinBatterySOC) / 100.0) * capKWH
			extraKW = actualKW - (dischargeFixedKW + h.BatteryUsedKWH/dischargeEff)
		} else if h.BatteryUsedKWH < 0.10 {
			actualKW := ((h.MaxBatterySOC - h.MinBatterySOC) / 100.0) * capKWH
			extraKW = actualKW
		}
		if extraKW > 0 && extraKW < batteryHeaterMaxSampleCapFrac*capKWH {
			flaggedExtras = append(flaggedExtras, extraKW)
		}
	}

	// Extract cold-start pre-heat stall episode durations binned by ambient temperature (<0°C vs >=0°C).
	// Prefer direct PreHeatStallMinutes when modern heated telemetry is present; only fall back to contiguous
	// HadBatteryHeating runs when no hour in history has valid heated PreHeatStallMinutes.
	var subZeroStallEpisodes, coldStallEpisodes []float64
	recordEpisode := func(stallH float64, minTempC float64, hasTemp bool) {
		if hasTemp && minTempC < 0 {
			subZeroStallEpisodes = append(subZeroStallEpisodes, stallH)
		} else {
			coldStallEpisodes = append(coldStallEpisodes, stallH)
		}
	}
	for i := 0; i < len(sorted); {
		h := sorted[i]
		isDirect := isValidDirectStallHour(i)
		isLegacyHeat := !hasModernStallTelemetry && h.HadBatteryHeating
		if (!isDirect && !isLegacyHeat) || h.HadGridUnavailable || h.HadEmergencyMode || h.HadVPPActive ||
			(isLegacyHeat && h.BatteryChargedKWH >= 0.15*capKWH) {
			i++
			continue
		}
		j := i + 1
		directMins := h.PreHeatStallMinutes
		epMinTemp, epHasTemp := tempByHour[h.TSHourStart.Truncate(time.Hour).UTC().Unix()]
		netGridCharge := max(0.0, h.BatteryChargedKWH-h.SolarToBatteryKWH)
		hasGridCharge := netGridCharge > 0.2
		stalledHours := 0
		if isLegacyHeat && h.BatteryChargedKWH < 0.15*capKWH {
			stalledHours = 1
		}
		for j < len(sorted) {
			prevH := sorted[j-1]
			nextH := sorted[j]
			dt := nextH.TSHourStart.Sub(prevH.TSHourStart)
			if dt <= 0 || dt > 90*time.Minute {
				break
			}
			if nextH.HadGridUnavailable || nextH.HadEmergencyMode || nextH.HadVPPActive {
				break
			}
			if isDirect {
				// Only heated hours can continue an active direct episode; an unheated boundary
				// spill may start an episode (at i) but must not bridge two separate episodes.
				if !nextH.HadBatteryHeating || nextH.PreHeatStallMinutes <= 0 {
					break
				}
				directMins += nextH.PreHeatStallMinutes
			} else {
				if !nextH.HadBatteryHeating {
					break
				}
				nextNetGrid := max(0.0, nextH.BatteryChargedKWH-nextH.SolarToBatteryKWH)
				if nextNetGrid > 0.2 {
					hasGridCharge = true
				}
				if nextH.BatteryChargedKWH < 0.15*capKWH {
					stalledHours++
				} else {
					// Active full-rate charging while heating: do not count subsequent full-rate hours as stalled.
					j++
					break
				}
			}
			if t, ok := tempByHour[nextH.TSHourStart.Truncate(time.Hour).UTC().Unix()]; ok {
				if !epHasTemp || t < epMinTemp {
					epMinTemp = t
					epHasTemp = true
				}
			}
			j++
		}
		// For legacy runs, require net grid charging (excluding solar) in or immediately following the run.
		if !isDirect && !hasGridCharge && j < len(sorted) {
			dt := sorted[j].TSHourStart.Sub(sorted[j-1].TSHourStart)
			if dt > 0 && dt <= 90*time.Minute && max(0.0, sorted[j].BatteryChargedKWH-sorted[j].SolarToBatteryKWH) > 0.5 {
				hasGridCharge = true
			}
		}

		if isDirect && directMins >= 15 {
			stallH := min(max(float64(directMins)/60.0, batteryPreHeatStallMinHours), batteryPreHeatStallMaxHours)
			recordEpisode(stallH, epMinTemp, epHasTemp)
		} else if !isDirect && hasGridCharge && stalledHours >= 1 {
			var stallH float64
			if stalledHours == 1 {
				stallH = batteryPreHeatStallPriorHours
			} else {
				stallH = min(batteryPreHeatStallMaxHours, float64(stalledHours-1)*0.67+0.33)
			}
			recordEpisode(stallH, epMinTemp, epHasTemp)
		}
		i = j
	}

	if hm.FlaggedHours < batteryHeaterMinFlaggedHours {
		return hm
	}
	hm.Detected = true
	hm.HasHeater = heatingFlaggedHours >= batteryHeaterMinFlaggedHours

	// Prefer HadBatteryHeating temperatures for TriggerTempC so deep-freeze standby under-temp hours
	// do not drag the trigger threshold down; fall back to under-temp temperatures if no heater hours exist.
	hm.TriggerTempC = batteryHeaterDefaultTriggerTempC
	triggerTemps := heatingTemps
	if len(triggerTemps) < 2 {
		triggerTemps = underTempTemps
	}
	if len(triggerTemps) >= 2 {
		hm.TriggerTempC = min(max(linearPercentile(triggerTemps, 0.85)+batteryHeaterTriggerMarginC, batteryHeaterMinTriggerTempC), batteryHeaterMaxTriggerTempC)
	}

	if hm.HasHeater {
		priorPeakKW := batteryHeaterPeakPriorCapFrac * capKWH
		if len(flaggedExtras) > 0 {
			obsPeakKW := linearPercentile(flaggedExtras, 0.75)
			n := float64(len(flaggedExtras))
			shrunkKW := (n*obsPeakKW + batteryHeaterPeakPriorWeight*priorPeakKW) / (n + batteryHeaterPeakPriorWeight)
			hm.PeakPowerKW = min(max(shrunkKW, batteryHeaterMinPeakCapFrac*capKWH), batteryHeaterMaxPeakCapFrac*capKWH)
		} else {
			hm.PeakPowerKW = priorPeakKW
		}
	}

	// Shrink each temperature bin independently toward its physical prior, then enforce monotonicity
	// (sub-zero stall >= above-freezing cold stall) so a mild stall never degrades sub-zero predictions.
	hm.StallEpisodes = len(subZeroStallEpisodes) + len(coldStallEpisodes)
	hm.PreHeatStallColdHours = batteryPreHeatStallPriorHours
	if len(coldStallEpisodes) > 0 {
		obsColdH := linearPercentile(coldStallEpisodes, 0.75)
		n := float64(len(coldStallEpisodes))
		shrunkCold := (n*obsColdH + batteryPreHeatStallPriorWeight*batteryPreHeatStallPriorHours) / (n + batteryPreHeatStallPriorWeight)
		hm.PreHeatStallColdHours = min(max(shrunkCold, batteryPreHeatStallMinHours), batteryPreHeatStallMaxHours)
	}
	hm.PreHeatStallSubZeroHours = max(batteryPreHeatSubZeroFallback, hm.PreHeatStallColdHours)
	if len(subZeroStallEpisodes) > 0 {
		obsSubZeroH := linearPercentile(subZeroStallEpisodes, 0.75)
		n := float64(len(subZeroStallEpisodes))
		shrunkSubZero := (n*obsSubZeroH + batteryPreHeatStallPriorWeight*batteryPreHeatSubZeroFallback) / (n + batteryPreHeatStallPriorWeight)
		hm.PreHeatStallSubZeroHours = min(max(shrunkSubZero, hm.PreHeatStallColdHours), batteryPreHeatStallMaxHours)
	}
	if len(subZeroStallEpisodes) > 0 {
		hm.PreHeatStallHours = hm.PreHeatStallSubZeroHours
	} else {
		hm.PreHeatStallHours = hm.PreHeatStallColdHours
	}

	log.Ctx(ctx).DebugContext(ctx, "learned per-site battery heater model",
		slog.Bool("hasHeater", hm.HasHeater),
		slog.Float64("triggerTempC", hm.TriggerTempC),
		slog.Float64("peakPowerKW", hm.PeakPowerKW),
		slog.Float64("preHeatStallColdHours", hm.PreHeatStallColdHours),
		slog.Float64("preHeatStallSubZeroHours", hm.PreHeatStallSubZeroHours),
		slog.Int("stallEpisodes", hm.StallEpisodes),
		slog.Int("flaggedHours", hm.FlaggedHours),
		slog.Int("powerSamples", len(flaggedExtras)),
	)

	return hm
}

// EffectivePreHeatStallHours returns the expected cold-start pre-heat stall duration (hours)
// before DC battery charging can proceed at the given ambient temperature.
// Returns 0 when the site is not cold-exposed or when ambient temperature is at/above TriggerTempC.
func (hm BatteryHeaterModel) EffectivePreHeatStallHours(tempC float64, hasTemp bool) float64 {
	if !hm.Detected {
		return 0
	}
	validTemp := hasTemp && !math.IsNaN(tempC) && !math.IsInf(tempC, 0)
	if validTemp && hm.TriggerTempC > 0 && tempC >= hm.TriggerTempC {
		return 0
	}
	var stallH float64
	if validTemp && tempC < 0 {
		stallH = hm.PreHeatStallSubZeroHours
		if stallH <= 0 {
			stallH = max(hm.PreHeatStallHours, batteryPreHeatSubZeroFallback)
		}
	} else {
		stallH = hm.PreHeatStallColdHours
		if stallH <= 0 {
			stallH = hm.PreHeatStallHours
		}
		if stallH <= 0 {
			stallH = batteryPreHeatStallPriorHours
		}
	}
	return min(max(stallH, batteryPreHeatStallMinHours), batteryPreHeatStallMaxHours)
}

// batteryThermalActiveThresholdKW returns the minimum average charge/discharge power (kW)
// that generates enough internal cell heat to prevent cold soak for a given battery capacity.
func batteryThermalActiveThresholdKW(capacityKWH float64) float64 {
	return max(batteryThermalActiveMinKW, batteryThermalActiveCRate*capacityKWH)
}

// HeaterPowerKW returns the modeled resistive heater draw (kW) for a simulation interval
// and the updated per-day HeaterState.
//
// Active heating at step 0 (initialHeating=true) and upcoming cold morning warmups
// (06:00–08:59 local when tempC < TriggerTempC) share a single per-day heaterBurstHours
// budget so morning heating never double-fires. The budget resets on each local calendar day.
func (hm BatteryHeaterModel) HeaterPowerKW(
	localTime time.Time,
	durationHours, elapsedHours float64,
	initialHeating bool,
	tempC float64,
	hasTemp bool,
	st BatteryHeaterState,
) (float64, BatteryHeaterState) {
	if !hm.Detected || hm.PeakPowerKW <= 0 || durationHours <= 0 || math.IsNaN(durationHours) || math.IsInf(durationHours, 0) {
		return 0, st
	}
	dayKey := localTime.Year()*1000 + localTime.YearDay()
	if st.MorningBurstDay != dayKey {
		st.MorningBurstDay = dayKey
		st.MorningBurstUsedHours = 0
	}

	hour := localTime.Hour()
	if initialHeating && elapsedHours >= 0 && elapsedHours < batteryHeaterBurstHours {
		remHours := min(durationHours, batteryHeaterBurstHours-elapsedHours)
		if hour >= batteryHeaterMorningStartHour-1 && hour < batteryHeaterMorningEndHour {
			st.MorningBurstUsedHours = min(batteryHeaterBurstHours, st.MorningBurstUsedHours+remHours)
		}
		return hm.PeakPowerKW * (remHours / durationHours), st
	}

	validTemp := hasTemp && !math.IsNaN(tempC) && !math.IsInf(tempC, 0)
	if validTemp && tempC < hm.TriggerTempC &&
		hour >= batteryHeaterMorningStartHour && hour < batteryHeaterMorningEndHour &&
		st.MorningBurstUsedHours < batteryHeaterBurstHours {
		remHours := min(durationHours, batteryHeaterBurstHours-st.MorningBurstUsedHours)
		st.MorningBurstUsedHours += remHours
		return hm.PeakPowerKW * (remHours / durationHours), st
	}

	return 0, st
}

// linearPercentile returns the linearly interpolated p-th percentile (p in [0, 1]) of vals.
func linearPercentile(vals []float64, p float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	cp := make([]float64, len(vals))
	copy(cp, vals)
	sort.Float64s(cp)
	pos := p * float64(len(cp)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return cp[lo]
	}
	return cp[lo] + (pos-float64(lo))*(cp[hi]-cp[lo])
}

// Per-site temperature-binned battery charge-rate model parameters.
//
// The learner is intentionally ESS-agnostic: instead of hardcoding vendor-specific cold-derating
// curves, each site's observed mid-SOC grid-charge power (EnergyStats.ObservedGridChargeKW) is
// shrunk toward its learned warm baseline (warmBaseKW) using one of two regimes:
//
//   - Standard regime (heaterDetected == false): used for indoor/conditioned installs and ESS
//     platforms without thermal telemetry. Requires at least chargeRateMinSamplesStandard (2) clean
//     samples before activating and uses a stronger Bayesian prior weight
//     (chargeRateStandardPriorWeight = 1.5 pseudo-observations) so a single noisy cold interval
//     cannot falsely derate an indoor battery, while sustained outdoor cold derating or
//     above-nameplate warm rates still converge cleanly within a few sessions.
//
//   - Aggressive regime (heaterDetected == true): used when LearnBatteryHeaterModel has observed
//     resistive battery heating on the site, which strongly indicates an outdoor or unheated-garage
//     installation exposed to ambient cold. Activates from the very first clean observation
//     (chargeRateMinSamplesAggressive = 1) with a lighter cold-bin prior weight
//     (chargeRateAggressivePriorWeight = 0.5) so cold-exposed batteries adapt immediately after
//     1–2 cold charge sessions rather than under-charging through multiple cold snaps.
const (
	// chargeRateNumBins is the number of 5°C outdoor temperature bins bounded by the thresholds below:
	// [0] <0°C, [1] 0–5°C, [2] 5–10°C, [3] 10–15°C, [4] >=15°C.
	chargeRateNumBins        = 5
	chargeRateBinSubZeroMaxC = 0.0
	chargeRateBinColdMaxC    = 5.0
	chargeRateBinCoolMaxC    = 10.0
	chargeRateBinMildMaxC    = 15.0
	// chargeRateTempLookbackHours is the trailing window (hours) over which the minimum outdoor
	// temperature is taken to capture battery thermal soak lag after cold nights.
	chargeRateTempLookbackHours = 6

	// Bayesian shrinkage prior weights (in pseudo-observations toward warmBaseKW / nameplate).
	chargeRateStandardPriorWeight   = 1.5
	chargeRateAggressivePriorWeight = 0.5

	// Minimum clean observed grid-charge hours required before the site curve activates.
	chargeRateMinSamplesStandard   = 2
	chargeRateMinSamplesAggressive = 1

	// Physical clamping bounds relative to nameplate MaxBatteryChargeKW.
	// chargeRateMinFrac (5%) preserves near-zero sub-freezing BMS lockouts without dividing by zero;
	// chargeRateMaxFrac (135%) accommodates ESS platforms whose real steady-state grid-charge rate
	// exceeds the conservative nameplate estimate (e.g. +17% on AC-coupled packs);
	// chargeRateWarmBaseMinFrac (25%) prevents anomalous warm samples from collapsing the baseline.
	chargeRateMinFrac         = 0.05
	chargeRateMaxFrac         = 1.35
	chargeRateWarmBaseMinFrac = 0.25
)

// BatteryChargeRateModel holds a per-site learned, ESS-agnostic temperature-binned
// max battery charge rate (kW) across 5 outdoor temperature bins:
// [0] <0°C, [1] 0–5°C, [2] 5–10°C, [3] 10–15°C, [4] >=15°C.
type BatteryChargeRateModel struct {
	Learned     bool
	BinsKW      [chargeRateNumBins]float64
	WarmBaseKW  float64
	SampleCount int
	Aggressive  bool
}

func chargeRateTempBin(tempC float64) int {
	switch {
	case tempC < chargeRateBinSubZeroMaxC:
		return 0
	case tempC < chargeRateBinColdMaxC:
		return 1
	case tempC < chargeRateBinCoolMaxC:
		return 2
	case tempC < chargeRateBinMildMaxC:
		return 3
	default:
		return 4
	}
}

// trailingMinTempC returns the minimum outdoor temperature (°C) in [hourUnix-lookbackHours .. hourUnix]
// from tempByHour to capture battery thermal soak lag after cold nights.
func trailingMinTempC(tempByHour map[int64]float64, hourUnix int64, lookbackHours int) (float64, bool) {
	found := false
	minT := 0.0
	for h := 0; h <= lookbackHours; h++ {
		if t, ok := tempByHour[hourUnix-int64(h)*3600]; ok && !math.IsNaN(t) && !math.IsInf(t, 0) {
			if !found || t < minT {
				minT = t
				found = true
			}
		}
	}
	return minT, found
}

// isotonicNonDecreasing runs the Pool Adjacent Violators Algorithm (PAVA) so colder temperature
// bins never predict a higher max charge rate than warmer bins. Inversions can happen in real
// site data due to small-sample noise (e.g. a warmed-up session in 0–5°C vs. a cold-start in
// 5–10°C) or differential Bayesian shrinkage (1 sample in 0–5°C pulled toward warmBaseKW vs.
// 10 samples in 5–10°C). PAVA scans left-to-right and merges any adjacent violating blocks using
// their weighted average until the curve is non-decreasing.
func isotonicNonDecreasing(vals, weights []float64) []float64 {
	type block struct {
		start, end  int
		weightedSum float64
		totalWeight float64
	}
	blocks := make([]block, 0, len(vals))
	for i := range vals {
		w := weights[i]
		if w <= 0 {
			w = 1e-6
		}
		blocks = append(blocks, block{start: i, end: i, weightedSum: vals[i] * w, totalWeight: w})
		for len(blocks) >= 2 {
			b1 := blocks[len(blocks)-2]
			b2 := blocks[len(blocks)-1]
			if b1.weightedSum/b1.totalWeight > b2.weightedSum/b2.totalWeight {
				blocks[len(blocks)-2] = block{
					start:       b1.start,
					end:         b2.end,
					weightedSum: b1.weightedSum + b2.weightedSum,
					totalWeight: b1.totalWeight + b2.totalWeight,
				}
				blocks = blocks[:len(blocks)-1]
			} else {
				break
			}
		}
	}
	out := make([]float64, len(vals))
	for _, b := range blocks {
		mean := b.weightedSum / b.totalWeight
		for i := b.start; i <= b.end; i++ {
			out[i] = mean
		}
	}
	return out
}

// LearnBatteryChargeRateModel learns a per-site, ESS-agnostic temperature-binned max charge rate
// curve from completed hourly EnergyStats.ObservedGridChargeKW and hourly ambient weather.
//
// When heaterDetected is true (site has observed resistive battery heating), the model uses a
// smaller Bayesian prior weight (more aggressive cold-bin adaptation) and activates from the very
// first clean observation so cold-exposed batteries adapt rapidly without any hardcoded ESS curve.
func LearnBatteryChargeRateModel(
	ctx context.Context,
	history []types.EnergyStats,
	weather []types.Weather,
	nameplateMaxChargeKW float64,
	heaterDetected bool,
) BatteryChargeRateModel {
	var m BatteryChargeRateModel
	if nameplateMaxChargeKW <= 0 || math.IsNaN(nameplateMaxChargeKW) || math.IsInf(nameplateMaxChargeKW, 0) || len(history) == 0 {
		return m
	}

	tempByHour := make(map[int64]float64, len(weather)*24)
	for _, w := range weather {
		for _, hw := range w.ForecastHours {
			if !math.IsNaN(hw.TemperatureC) && !math.IsInf(hw.TemperatureC, 0) {
				tempByHour[hw.TSHourStart.Truncate(time.Hour).UTC().Unix()] = hw.TemperatureC
			}
		}
	}

	var binObs [chargeRateNumBins][]float64
	var warmObs, mildObs, untempedObs []float64
	totalSamples := 0

	for _, h := range history {
		if h.ObservedGridChargeKW <= 0 || math.IsNaN(h.ObservedGridChargeKW) || math.IsInf(h.ObservedGridChargeKW, 0) {
			continue
		}
		if h.HadGridUnavailable || h.HadEmergencyMode || h.HadVPPActive || h.HadBatteryHeating || h.HadBatteryUnderTemp {
			continue
		}
		obsKW := h.ObservedGridChargeKW
		// Reject implausible sensor spikes above 2x nameplate.
		if obsKW > 2.0*nameplateMaxChargeKW {
			continue
		}
		hourUnix := h.TSHourStart.Truncate(time.Hour).UTC().Unix()
		tempEff, hasTemp := trailingMinTempC(tempByHour, hourUnix, chargeRateTempLookbackHours)
		// Reject near-zero observations (e.g. 0.05 kW sentinel from ESS-side grid-charge blocking)
		// unless outdoor weather is known and cold (< chargeRateBinColdMaxC), so warm-weather
		// command rejections can never poison warmBaseKW or collapse all bins via PAVA.
		if obsKW < chargeRateMinFrac*nameplateMaxChargeKW && (!hasTemp || tempEff >= chargeRateBinColdMaxC) {
			continue
		}
		totalSamples++
		if hasTemp {
			b := chargeRateTempBin(tempEff)
			binObs[b] = append(binObs[b], obsKW)
			if tempEff >= chargeRateBinMildMaxC {
				warmObs = append(warmObs, obsKW)
			} else if tempEff >= chargeRateBinCoolMaxC {
				mildObs = append(mildObs, obsKW)
			}
		} else {
			untempedObs = append(untempedObs, obsKW)
		}
	}

	minSamples := chargeRateMinSamplesStandard
	if heaterDetected {
		minSamples = chargeRateMinSamplesAggressive
	}
	if totalSamples < minSamples {
		return m
	}

	// 1. Estimate per-site warm baseline shrunk toward nameplate.
	baseObs := warmObs
	if len(baseObs) == 0 {
		baseObs = mildObs
	}
	if len(baseObs) == 0 && len(untempedObs) > 0 {
		baseObs = untempedObs
	}
	warmBaseKW := nameplateMaxChargeKW
	if len(baseObs) > 0 {
		med := linearPercentile(baseObs, 0.5)
		n := float64(len(baseObs))
		warmBaseKW = (n*med + chargeRateStandardPriorWeight*nameplateMaxChargeKW) / (n + chargeRateStandardPriorWeight)
	}
	warmBaseKW = min(max(warmBaseKW, chargeRateWarmBaseMinFrac*nameplateMaxChargeKW), chargeRateMaxFrac*nameplateMaxChargeKW)

	// 2. Estimate each temperature bin shrunk toward warmBaseKW.
	wCold := chargeRateStandardPriorWeight
	if heaterDetected {
		wCold = chargeRateAggressivePriorWeight
	}
	binVals := make([]float64, chargeRateNumBins)
	binWeights := make([]float64, chargeRateNumBins)
	for b := 0; b < chargeRateNumBins; b++ {
		if n := len(binObs[b]); n > 0 {
			med := linearPercentile(binObs[b], 0.5)
			wp := wCold
			if b == chargeRateNumBins-1 {
				wp = chargeRateStandardPriorWeight
			}
			binVals[b] = (float64(n)*med + wp*warmBaseKW) / (float64(n) + wp)
			binWeights[b] = float64(n) + wp
		} else {
			binVals[b] = warmBaseKW
			binWeights[b] = 0.1
		}
	}

	// 3. Propagate coldest observed bin downward to empty colder bins and linearly interpolate
	// interior empty bins so cold derating never jumps back up to nameplate on unseen cold bins.
	coldestObs := -1
	for b := 0; b < chargeRateNumBins; b++ {
		if len(binObs[b]) > 0 {
			coldestObs = b
			break
		}
	}
	if coldestObs > 0 && coldestObs < len(binVals) {
		coldestVal := binVals[coldestObs]
		for b := 0; b < coldestObs; b++ {
			binVals[b] = coldestVal
			binWeights[b] = 0.5
		}
	}
	for b := 0; b < chargeRateNumBins; b++ {
		if len(binObs[b]) > 0 {
			continue
		}
		lo, hi := -1, -1
		for i := b - 1; i >= 0; i-- {
			if len(binObs[i]) > 0 {
				lo = i
				break
			}
		}
		for i := b + 1; i < chargeRateNumBins; i++ {
			if len(binObs[i]) > 0 {
				hi = i
				break
			}
		}
		if lo >= 0 && lo < len(binVals) && hi >= 0 && hi < len(binVals) {
			frac := float64(b-lo) / float64(hi-lo)
			binVals[b] = binVals[lo] + frac*(binVals[hi]-binVals[lo])
			binWeights[b] = 0.5
		} else if lo >= 0 && lo < len(binVals) && hi == -1 && b < chargeRateNumBins-1 {
			// Anchor to warmBaseKW at the warmest bin so unobserved intermediate bins ramp smoothly
			// instead of jumping discontinuously from a cold bin straight to warmBaseKW.
			hi = chargeRateNumBins - 1
			frac := float64(b-lo) / float64(hi-lo)
			binVals[b] = binVals[lo] + frac*(warmBaseKW-binVals[lo])
			binWeights[b] = 0.5
		}
	}

	// 4. Enforce non-decreasing monotonicity across temperature bins and clamp to physical bounds.
	mono := isotonicNonDecreasing(binVals, binWeights)
	minKW := chargeRateMinFrac * nameplateMaxChargeKW
	maxKW := chargeRateMaxFrac * nameplateMaxChargeKW
	for b := 0; b < chargeRateNumBins; b++ {
		m.BinsKW[b] = min(max(mono[b], minKW), maxKW)
	}
	m.Learned = true
	m.WarmBaseKW = m.BinsKW[chargeRateNumBins-1]
	m.SampleCount = totalSamples
	m.Aggressive = heaterDetected

	log.Ctx(ctx).DebugContext(ctx, "learned per-site battery charge rate model",
		slog.Bool("aggressive", m.Aggressive),
		slog.Int("samples", m.SampleCount),
		slog.Float64("binSubZeroKW", m.BinsKW[0]),
		slog.Float64("bin0to5KW", m.BinsKW[1]),
		slog.Float64("bin5to10KW", m.BinsKW[2]),
		slog.Float64("bin10to15KW", m.BinsKW[3]),
		slog.Float64("binWarmKW", m.BinsKW[4]),
	)

	return m
}

// EffectiveMaxChargeKW returns the modeled max battery charge power (kW) for the given trailing
// 6-hour minimum outdoor temperature, falling back to nameplateKW when no site curve is learned.
func (m BatteryChargeRateModel) EffectiveMaxChargeKW(nameplateKW, tempMin6hC float64, hasTemp bool) float64 {
	if !m.Learned {
		return nameplateKW
	}
	if !hasTemp || math.IsNaN(tempMin6hC) || math.IsInf(tempMin6hC, 0) {
		if m.WarmBaseKW > 0 {
			return m.WarmBaseKW
		}
		return nameplateKW
	}
	kw := m.BinsKW[chargeRateTempBin(tempMin6hC)]
	if kw <= 0 {
		return nameplateKW
	}
	return kw
}
