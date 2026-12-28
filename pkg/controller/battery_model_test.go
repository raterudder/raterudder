package controller

import (
	"context"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func makeSyntheticDischargeBlock(
	start time.Time,
	hours int,
	capKWH, startSOC, loadKW, trueDisEff, trueFixedKW float64,
) []types.EnergyStats {
	out := make([]types.EnergyStats, 0, hours)
	soc := startSOC
	for h := 0; h < hours; h++ {
		deltaKWH := loadKW/trueDisEff + trueFixedKW
		endSOC := soc - (deltaKWH/capKWH)*100.0
		out = append(out, types.EnergyStats{
			TSHourStart:    start.Add(time.Duration(h) * time.Hour),
			MinBatterySOC:  endSOC,
			MaxBatterySOC:  soc,
			BatteryUsedKWH: loadKW,
			HomeKWH:        loadKW,
		})
		soc = endSOC
	}
	return out
}

func makeSyntheticChargeBlock(
	start time.Time,
	hours int,
	capKWH, startSOC, chargeKW, trueChgEff float64,
) []types.EnergyStats {
	out := make([]types.EnergyStats, 0, hours)
	soc := startSOC
	for h := 0; h < hours; h++ {
		deltaKWH := chargeKW * trueChgEff
		endSOC := soc + (deltaKWH/capKWH)*100.0
		out = append(out, types.EnergyStats{
			TSHourStart:       start.Add(time.Duration(h) * time.Hour),
			MinBatterySOC:     soc,
			MaxBatterySOC:     endSOC,
			BatteryChargedKWH: chargeKW,
			HomeKWH:           0.5,
		})
		soc = endSOC
	}
	return out
}

func TestBaselineBatteryModel(t *testing.T) {
	t.Run("ACDefault", func(t *testing.T) {
		status := types.SystemStatus{BatteryCapacityKWH: 30.0, DCCoupled: false}
		m := BaselineBatteryModel(0.90, status)
		assert.Equal(t, "baseline", m.Source)
		assert.Equal(t, 30.0, m.EffectiveCapacityKWH)
		assert.InDelta(t, math.Sqrt(0.90), m.DischargeEff, 1e-9)
		assert.InDelta(t, math.Sqrt(0.90), m.ChargeEff, 1e-9)
		assert.Zero(t, m.DischargeFixedKW)
	})

	t.Run("DCCoupledFloor", func(t *testing.T) {
		status := types.SystemStatus{BatteryCapacityKWH: 13.5, DCCoupled: true}
		m := BaselineBatteryModel(0.90, status)
		assert.Equal(t, "baseline", m.Source)
		assert.InDelta(t, math.Sqrt(0.96), m.DischargeEff, 1e-9)
		assert.InDelta(t, math.Sqrt(0.96), m.ChargeEff, 1e-9)
	})

	t.Run("InvalidEfficiencyFallsBack", func(t *testing.T) {
		status := types.SystemStatus{BatteryCapacityKWH: 15.0}
		m := BaselineBatteryModel(math.NaN(), status)
		assert.InDelta(t, math.Sqrt(defaultRoundTripEfficiency), m.DischargeEff, 1e-9)
		assert.InDelta(t, math.Sqrt(defaultRoundTripEfficiency), m.ChargeEff, 1e-9)
	})

	t.Run("ZeroValueResolveEfficienciesFallback", func(t *testing.T) {
		var zero BatteryModel
		chg, dis, fixed := zero.resolveEfficiencies(0.90)
		assert.InDelta(t, math.Sqrt(0.90), chg, 1e-9)
		assert.InDelta(t, math.Sqrt(0.90), dis, 1e-9)
		assert.Zero(t, fixed)
	})
}

func TestLearnBatteryModel(t *testing.T) {
	ctx := context.Background()
	baseStart := time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)

	t.Run("EmptyAndSparseHistoryFallsBackToBaseline", func(t *testing.T) {
		status := types.SystemStatus{BatteryCapacityKWH: 30.0}
		settings := types.Settings{MinBatterySOC: 20.0}

		mEmpty := LearnBatteryModel(ctx, nil, status, settings)
		assert.Equal(t, "baseline", mEmpty.Source)
		assert.Zero(t, mEmpty.DischargeSamples)
		assert.Zero(t, mEmpty.ChargeSamples)

		// Fewer than batteryModelMinSamples (10) blocks
		var sparse []types.EnergyStats
		for d := 0; d < 5; d++ {
			sparse = append(sparse, makeSyntheticDischargeBlock(
				baseStart.AddDate(0, 0, d).Add(12*time.Hour), 4, 30.0, 90.0, 1.0+0.3*float64(d), 0.85, 0.15,
			)...)
		}
		mSparse := LearnBatteryModel(ctx, sparse, status, settings)
		assert.Equal(t, "baseline", mSparse.Source)
		assert.Zero(t, mSparse.DischargeSamples)

		// Zero capacity guard
		mZeroCap := LearnBatteryModel(ctx, sparse, types.SystemStatus{BatteryCapacityKWH: 0}, settings)
		assert.Equal(t, "baseline", mZeroCap.Source)
	})

	t.Run("LearnsDischargeOverheadAndAsymmetricEfficiencies", func(t *testing.T) {
		status := types.SystemStatus{BatteryCapacityKWH: 30.0}
		settings := types.Settings{MinBatterySOC: 20.0}

		const (
			trueDisEff  = 0.87
			trueFixedKW = 0.15
			trueChgEff  = 0.91
		)
		var history []types.EnergyStats
		for d := 0; d < 24; d++ {
			day := baseStart.AddDate(0, 0, d)
			// Varied discharge loads (0.5..3.5 kW) so slope and intercept separate cleanly
			disLoadKW := 0.5 + 0.5*float64(d%7)
			history = append(history, makeSyntheticDischargeBlock(
				day.Add(12*time.Hour), 4, 30.0, 90.0, disLoadKW, trueDisEff, trueFixedKW,
			)...)
			// Varied charge rates (2.0..6.0 kW)
			chgKW := 2.0 + 0.8*float64(d%6)
			history = append(history, makeSyntheticChargeBlock(
				day.Add(1*time.Hour), 3, 30.0, 25.0, chgKW, trueChgEff,
			)...)
		}

		m := LearnBatteryModel(ctx, history, status, settings)
		assert.Equal(t, "learned", m.Source)
		assert.GreaterOrEqual(t, m.DischargeSamples, 20)
		assert.GreaterOrEqual(t, m.ChargeSamples, 20)
		assert.InDelta(t, trueDisEff, m.DischargeEff, 0.03)
		assert.InDelta(t, trueFixedKW, m.DischargeFixedKW, 0.04)
		assert.InDelta(t, trueChgEff, m.ChargeEff, 0.03)
	})

	t.Run("LearnsOverProvisionedCapacityAboveOne", func(t *testing.T) {
		status := types.SystemStatus{BatteryCapacityKWH: 10.0}
		settings := types.Settings{MinBatterySOC: 20.0}

		var history []types.EnergyStats
		for d := 0; d < 24; d++ {
			day := baseStart.AddDate(0, 0, d)
			disLoadKW := 0.4 + 0.25*float64(d%6)
			history = append(history, makeSyntheticDischargeBlock(
				day.Add(14*time.Hour), 3, 10.0, 95.0, disLoadKW, 1.04, 0.0,
			)...)
			chgKW := 1.0 + 0.4*float64(d%5)
			history = append(history, makeSyntheticChargeBlock(
				day.Add(2*time.Hour), 2, 10.0, 25.0, chgKW, 1.03,
			)...)
		}

		m := LearnBatteryModel(ctx, history, status, settings)
		assert.Equal(t, "learned", m.Source)
		assert.Greater(t, m.DischargeEff, 1.0)
		assert.LessOrEqual(t, m.DischargeEff, batteryModelMaxEffBound)
		assert.Greater(t, m.ChargeEff, 0.99)
		assert.LessOrEqual(t, m.ChargeEff, batteryModelMaxEffBound)
	})

	t.Run("IgnoresHeatingOutageEmergencyAndVPPFlags", func(t *testing.T) {
		status := types.SystemStatus{BatteryCapacityKWH: 30.0}
		settings := types.Settings{MinBatterySOC: 20.0}

		var history []types.EnergyStats
		for d := 0; d < 18; d++ {
			day := baseStart.AddDate(0, 0, d)
			disLoadKW := 0.6 + 0.4*float64(d%6)
			history = append(history, makeSyntheticDischargeBlock(
				day.Add(12*time.Hour), 4, 30.0, 90.0, disLoadKW, 0.88, 0.14,
			)...)
		}
		// Add heavily corrupted blocks marked with operational anomaly flags
		flags := []func(*types.EnergyStats){
			func(h *types.EnergyStats) { h.HadBatteryHeating = true },
			func(h *types.EnergyStats) { h.HadGridUnavailable = true },
			func(h *types.EnergyStats) { h.HadEmergencyMode = true },
			func(h *types.EnergyStats) { h.HadVPPActive = true },
		}
		for i, setFlag := range flags {
			day := baseStart.AddDate(0, 0, 20+i)
			bad := makeSyntheticDischargeBlock(day.Add(12*time.Hour), 4, 30.0, 90.0, 1.0, 0.40, 2.5)
			for k := range bad {
				setFlag(&bad[k])
			}
			history = append(history, bad...)
		}

		m := LearnBatteryModel(ctx, history, status, settings)
		assert.Equal(t, "blended", m.Source)
		assert.Equal(t, 18, m.DischargeSamples)
		assert.InDelta(t, 0.88, m.DischargeEff, 0.03)
		assert.InDelta(t, 0.14, m.DischargeFixedKW, 0.04)
	})

	t.Run("RobustAgainstCorruptedOutlierBlocks", func(t *testing.T) {
		status := types.SystemStatus{BatteryCapacityKWH: 30.0}
		settings := types.Settings{MinBatterySOC: 20.0}

		var history []types.EnergyStats
		for d := 0; d < 20; d++ {
			day := baseStart.AddDate(0, 0, d)
			disLoadKW := 0.5 + 0.5*float64(d%6)
			history = append(history, makeSyntheticDischargeBlock(
				day.Add(12*time.Hour), 4, 30.0, 90.0, disLoadKW, 0.88, 0.12,
			)...)
		}
		// Inject 3 unflagged corrupted telemetry blocks (wild SOC jump)
		for i := 0; i < 3; i++ {
			day := baseStart.AddDate(0, 0, 21+i)
			history = append(history, makeSyntheticDischargeBlock(
				day.Add(12*time.Hour), 4, 30.0, 90.0, 1.0, 0.35, 1.5,
			)...)
		}

		m := LearnBatteryModel(ctx, history, status, settings)
		assert.Equal(t, "blended", m.Source)
		assert.Equal(t, 20, m.DischargeSamples, "MAD filter must drop the 3 corrupted outlier blocks")
		assert.InDelta(t, 0.88, m.DischargeEff, 0.03)
		assert.InDelta(t, 0.12, m.DischargeFixedKW, 0.04)
	})

	t.Run("RejectsNoisyLowR2Data", func(t *testing.T) {
		status := types.SystemStatus{BatteryCapacityKWH: 30.0}
		settings := types.Settings{MinBatterySOC: 20.0}

		var history []types.EnergyStats
		// Uncorrelated SOC deltas relative to metered energy -> R² << 0.80
		effPattern := []float64{0.60, 1.25, 0.72, 1.18, 0.65, 1.22}
		for d := 0; d < 18; d++ {
			day := baseStart.AddDate(0, 0, d)
			disLoadKW := 1.0 + 0.3*float64(d%5)
			history = append(history, makeSyntheticDischargeBlock(
				day.Add(12*time.Hour), 4, 30.0, 90.0, disLoadKW, effPattern[d%len(effPattern)], 0.0,
			)...)
		}

		m := LearnBatteryModel(ctx, history, status, settings)
		assert.Equal(t, "baseline", m.Source)
		assert.Zero(t, m.DischargeSamples)
	})

	t.Run("ClampsExtremeFixedOverheadToCapacityCap", func(t *testing.T) {
		status := types.SystemStatus{BatteryCapacityKWH: 30.0}
		settings := types.Settings{MinBatterySOC: 20.0}

		// Synthetic 0.90 kW fixed overhead exceeds 1.5% * 30 kWh = 0.45 kW cap
		var history []types.EnergyStats
		for d := 0; d < 20; d++ {
			day := baseStart.AddDate(0, 0, d)
			disLoadKW := 0.5 + 0.4*float64(d%6)
			history = append(history, makeSyntheticDischargeBlock(
				day.Add(12*time.Hour), 3, 30.0, 92.0, disLoadKW, 0.92, 0.90,
			)...)
		}

		m := LearnBatteryModel(ctx, history, status, settings)
		assert.Equal(t, "blended", m.Source)
		assert.LessOrEqual(t, m.DischargeFixedKW, batteryModelMaxFixedOverheadFraction*30.0+1e-9)
		assert.GreaterOrEqual(t, m.DischargeEff, batteryModelMinEffBound)
		assert.LessOrEqual(t, m.DischargeEff, batteryModelMaxEffBound)
	})

	t.Run("UnsortedHistoryProducesIdenticalModel", func(t *testing.T) {
		status := types.SystemStatus{BatteryCapacityKWH: 30.0}
		settings := types.Settings{MinBatterySOC: 20.0}

		var history []types.EnergyStats
		for d := 0; d < 18; d++ {
			day := baseStart.AddDate(0, 0, d)
			history = append(history, makeSyntheticDischargeBlock(
				day.Add(12*time.Hour), 4, 30.0, 90.0, 0.5+0.4*float64(d%6), 0.87, 0.14,
			)...)
		}
		reversed := slices.Clone(history)
		slices.Reverse(reversed)

		m1 := LearnBatteryModel(ctx, history, status, settings)
		m2 := LearnBatteryModel(ctx, reversed, status, settings)
		assert.Equal(t, m1, m2)
	})

	t.Run("BoundaryExclusionNearReserveAndFullSOC", func(t *testing.T) {
		status := types.SystemStatus{BatteryCapacityKWH: 30.0}
		settings := types.Settings{MinBatterySOC: 35.0}

		// Discharge blocks that touch 35.5% (<= minReserveSOC+1.0 = 36%) must be excluded
		var history []types.EnergyStats
		for d := 0; d < 16; d++ {
			day := baseStart.AddDate(0, 0, d)
			history = append(history, makeSyntheticDischargeBlock(
				day.Add(12*time.Hour), 3, 30.0, 42.0, 1.0, 0.85, 0.15,
			)...)
		}
		m := LearnBatteryModel(ctx, history, status, settings)
		assert.Equal(t, "baseline", m.Source)
		assert.Zero(t, m.DischargeSamples)
	})

	t.Run("ChargeOnlyBlendedOutliersAndBoundaryExclusion", func(t *testing.T) {
		status := types.SystemStatus{BatteryCapacityKWH: 30.0}
		settings := types.Settings{MinBatterySOC: 20.0}

		// 18 clean charge blocks (true ChargeEff = 0.90) + 3 corrupted charge outlier blocks.
		var history []types.EnergyStats
		for d := 0; d < 18; d++ {
			day := baseStart.AddDate(0, 0, d)
			chgKW := 2.0 + 0.8*float64(d%6)
			history = append(history, makeSyntheticChargeBlock(
				day.Add(1*time.Hour), 3, 30.0, 25.0, chgKW, 0.90,
			)...)
		}
		for i := 0; i < 3; i++ {
			day := baseStart.AddDate(0, 0, 20+i)
			history = append(history, makeSyntheticChargeBlock(
				day.Add(1*time.Hour), 3, 30.0, 25.0, 3.0, 0.35,
			)...)
		}

		m := LearnBatteryModel(ctx, history, status, settings)
		assert.Equal(t, "blended", m.Source)
		assert.Zero(t, m.DischargeSamples)
		assert.Equal(t, 18, m.ChargeSamples, "MAD filter must drop the 3 corrupted charge outlier blocks")
		assert.InDelta(t, 0.90, m.ChargeEff, 0.03)
		assert.InDelta(t, math.Sqrt(defaultRoundTripEfficiency), m.DischargeEff, 1e-9, "discharge must stay at baseline")

		// Noisy low-R² charge data must fall back to baseline.
		var noisyChg []types.EnergyStats
		effPattern := []float64{0.55, 1.30, 0.65, 1.25, 0.60, 1.28}
		for d := 0; d < 18; d++ {
			day := baseStart.AddDate(0, 0, d)
			chgKW := 2.0 + 0.5*float64(d%5)
			noisyChg = append(noisyChg, makeSyntheticChargeBlock(
				day.Add(1*time.Hour), 3, 30.0, 25.0, chgKW, effPattern[d%len(effPattern)],
			)...)
		}
		mNoisy := LearnBatteryModel(ctx, noisyChg, status, settings)
		assert.Equal(t, "baseline", mNoisy.Source)
		assert.Zero(t, mNoisy.ChargeSamples)

		// Charge blocks reaching MaxBatterySOC >= 99.0% must be excluded.
		var nearFullChg []types.EnergyStats
		for d := 0; d < 16; d++ {
			day := baseStart.AddDate(0, 0, d)
			nearFullChg = append(nearFullChg, makeSyntheticChargeBlock(
				day.Add(1*time.Hour), 2, 30.0, 96.0, 1.5, 0.85,
			)...)
		}
		mNearFull := LearnBatteryModel(ctx, nearFullChg, status, settings)
		assert.Equal(t, "baseline", mNearFull.Source)
		assert.Zero(t, mNearFull.ChargeSamples)
	})

	t.Run("NegativeInterceptClampedOrRejected", func(t *testing.T) {
		status := types.SystemStatus{BatteryCapacityKWH: 30.0}
		settings := types.Settings{MinBatterySOC: 20.0}

		// Slight negative intercept (-0.12 kW, within [-0.01*30 = -0.30, 0)) must clamp to 0 and re-solve slope.
		var slightNeg []types.EnergyStats
		for d := 0; d < 20; d++ {
			day := baseStart.AddDate(0, 0, d)
			disLoadKW := 1.0 + 0.5*float64(d%6)
			slightNeg = append(slightNeg, makeSyntheticDischargeBlock(
				day.Add(12*time.Hour), 3, 30.0, 90.0, disLoadKW, 0.90, -0.12,
			)...)
		}
		mClamped := LearnBatteryModel(ctx, slightNeg, status, settings)
		assert.Equal(t, "blended", mClamped.Source)
		assert.Zero(t, mClamped.DischargeFixedKW, "small negative intercept must clamp to 0")
		assert.GreaterOrEqual(t, mClamped.DischargeEff, batteryModelMinEffBound)
		assert.LessOrEqual(t, mClamped.DischargeEff, batteryModelMaxEffBound)

		// Strongly negative intercept (-0.60 kW < -0.01*30 = -0.30 kW) must reject the fit and fall back to baseline.
		var strongNeg []types.EnergyStats
		for d := 0; d < 20; d++ {
			day := baseStart.AddDate(0, 0, d)
			disLoadKW := 1.5 + 0.5*float64(d%6)
			strongNeg = append(strongNeg, makeSyntheticDischargeBlock(
				day.Add(12*time.Hour), 3, 30.0, 90.0, disLoadKW, 0.85, -0.60,
			)...)
		}
		mRejected := LearnBatteryModel(ctx, strongNeg, status, settings)
		assert.Equal(t, "baseline", mRejected.Source)
		assert.Zero(t, mRejected.DischargeSamples)
	})

	t.Run("IsolatedSingleHoursIgnoredAndLongRunsSplit", func(t *testing.T) {
		status := types.SystemStatus{BatteryCapacityKWH: 30.0}
		settings := types.Settings{MinBatterySOC: 20.0}

		// 18 isolated 1-hour discharge records separated by 2-hour gaps -> 0 multi-hour blocks -> baseline.
		var isolated []types.EnergyStats
		for i := 0; i < 18; i++ {
			isolated = append(isolated, makeSyntheticDischargeBlock(
				baseStart.Add(time.Duration(i*3)*time.Hour), 1, 30.0, 90.0, 1.0+0.3*float64(i%5), 0.85, 0.15,
			)...)
		}
		mIso := LearnBatteryModel(ctx, isolated, status, settings)
		assert.Equal(t, "baseline", mIso.Source)
		assert.Zero(t, mIso.DischargeSamples)

		// 6 contiguous 10-hour runs split at batteryModelMaxBlockHours (6h + 4h = 2 blocks/run = 12 blocks >= 10).
		var longRuns []types.EnergyStats
		for d := 0; d < 6; d++ {
			day := baseStart.AddDate(0, 0, d)
			longRuns = append(longRuns, makeSyntheticDischargeBlock(
				day.Add(10*time.Hour), 10, 30.0, 95.0, 0.4+0.2*float64(d), 0.88, 0.12,
			)...)
		}
		mSplit := LearnBatteryModel(ctx, longRuns, status, settings)
		assert.Equal(t, "blended", mSplit.Source)
		assert.Equal(t, 12, mSplit.DischargeSamples, "six 10-hour runs must split into twelve 6h+4h blocks")
	})
}

func makeWeatherDay(day time.Time, tempC float64) types.Weather {
	hrs := make([]types.HourlyWeather, 24)
	for h := 0; h < 24; h++ {
		hrs[h] = types.HourlyWeather{
			TSHourStart:  day.Add(time.Duration(h) * time.Hour),
			TemperatureC: tempC,
		}
	}
	return types.Weather{TSDayStart: day, ForecastHours: hrs}
}

func TestLearnBatteryHeaterModel(t *testing.T) {
	ctx := context.Background()
	baseDay := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	status30 := types.SystemStatus{BatteryCapacityKWH: 30.0}
	settings := types.Settings{MinBatterySOC: 20.0}
	bm30 := BaselineBatteryModel(0.90, status30)

	t.Run("NoFlaggedHoursAndIndoorColdSiteRemainUndetected", func(t *testing.T) {
		var history []types.EnergyStats
		var weather []types.Weather
		for d := 0; d < 10; d++ {
			day := baseDay.AddDate(0, 0, d)
			weather = append(weather, makeWeatherDay(day, -3.0))
			for h := 0; h < 24; h++ {
				history = append(history, types.EnergyStats{
					TSHourStart:    day.Add(time.Duration(h) * time.Hour),
					MinBatterySOC:  60.0,
					MaxBatterySOC:  62.0,
					BatteryUsedKWH: 0.6,
				})
			}
		}
		hm := LearnBatteryHeaterModel(ctx, history, bm30, weather, settings)
		assert.False(t, hm.Detected)
		assert.Zero(t, hm.FlaggedHours)
		assert.Zero(t, hm.PeakPowerKW)
	})

	t.Run("SingleFlaggedHourBelowThresholdRemainsUndetected", func(t *testing.T) {
		history := []types.EnergyStats{
			{
				TSHourStart:       baseDay.Add(7 * time.Hour),
				MinBatterySOC:     55.0,
				MaxBatterySOC:     60.0,
				BatteryUsedKWH:    0.6,
				HadBatteryHeating: true,
			},
		}
		hm := LearnBatteryHeaterModel(ctx, history, bm30, []types.Weather{makeWeatherDay(baseDay, 1.0)}, settings)
		assert.False(t, hm.Detected)
		assert.Equal(t, 1, hm.FlaggedHours)
	})

	t.Run("LearnsTriggerTempAndShrunkPeakPowerFromFlaggedHours", func(t *testing.T) {
		// 6 flagged cold discharge hours with ~0.78 kW extra drain on a 30 kWh battery (2 units * ~390 W).
		var history []types.EnergyStats
		var weather []types.Weather
		temps := []float64{-1.0, 0.5, 1.5, 2.5, 4.0, 5.0}
		for i, tempC := range temps {
			day := baseDay.AddDate(0, 0, i)
			weather = append(weather, makeWeatherDay(day, tempC))
			usedKWH := 0.80
			expectedBaseDropKWH := usedKWH / bm30.DischargeEff
			actualDropKWH := expectedBaseDropKWH + 0.78
			endSOC := 70.0 - (actualDropKWH/30.0)*100.0
			history = append(history, types.EnergyStats{
				TSHourStart:       day.Add(7 * time.Hour),
				MinBatterySOC:     endSOC,
				MaxBatterySOC:     70.0,
				BatteryUsedKWH:    usedKWH,
				HadBatteryHeating: true,
			})
		}

		hm := LearnBatteryHeaterModel(ctx, history, bm30, weather, settings)
		assert.True(t, hm.Detected)
		assert.Equal(t, 6, hm.FlaggedHours)
		// P85 of [-1, 0.5, 1.5, 2.5, 4, 5] is 4.25 -> +1.0 margin = 5.25°C.
		assert.InDelta(t, 5.25, hm.TriggerTempC, 0.05)
		assert.InDelta(t, 0.78, hm.PeakPowerKW, 0.05)
	})

	t.Run("SmallNTwoFlaggedHoursInterpolatesPercentile", func(t *testing.T) {
		// With exactly 2 flagged hours (1.0°C and 5.0°C), linear interpolation at P85 gives 4.4°C (+1 = 5.4°C),
		// not the minimum 1.0°C (+1 = 2.0°C).
		day0 := baseDay
		day1 := baseDay.AddDate(0, 0, 1)
		weather := []types.Weather{makeWeatherDay(day0, 1.0), makeWeatherDay(day1, 5.0)}
		history := []types.EnergyStats{
			{TSHourStart: day0.Add(7 * time.Hour), MinBatterySOC: 50, MaxBatterySOC: 53, BatteryUsedKWH: 0.0, HadBatteryHeating: true},
			{TSHourStart: day1.Add(7 * time.Hour), MinBatterySOC: 50, MaxBatterySOC: 54, BatteryUsedKWH: 0.0, HadBatteryHeating: true},
		}
		hm := LearnBatteryHeaterModel(ctx, history, bm30, weather, settings)
		assert.True(t, hm.Detected)
		assert.InDelta(t, 5.4, hm.TriggerTempC, 0.05, "n=2 P85 must linearly interpolate rather than returning minimum")
	})

	t.Run("StandbyFlaggedHoursAndAnomalyFiltering", func(t *testing.T) {
		// Standby flagged hours (BatteryUsedKWH < 0.10, no solar-to-battery) contribute power samples,
		// while outage/emergency/VPP/solar-charging hours are excluded.
		day0 := baseDay
		day1 := baseDay.AddDate(0, 0, 1)
		day2 := baseDay.AddDate(0, 0, 2)
		weather := []types.Weather{makeWeatherDay(day0, 2.0), makeWeatherDay(day1, 3.0), makeWeatherDay(day2, 2.0)}
		history := []types.EnergyStats{
			// Clean standby flagged hours: 3% SOC drop on 30 kWh = 0.90 kW
			{TSHourStart: day0.Add(7 * time.Hour), MinBatterySOC: 57, MaxBatterySOC: 60, HadBatteryHeating: true},
			{TSHourStart: day1.Add(7 * time.Hour), MinBatterySOC: 57, MaxBatterySOC: 60, HadBatteryHeating: true},
			// SolarToBatteryKWH >= 0.02 -> excluded from power samples (still counted as flagged hour)
			{TSHourStart: day2.Add(7 * time.Hour), MinBatterySOC: 50, MaxBatterySOC: 60, SolarToBatteryKWH: 0.5, HadBatteryHeating: true},
			// Outage / Emergency / VPP -> skipped completely
			{TSHourStart: day2.Add(8 * time.Hour), MinBatterySOC: 30, MaxBatterySOC: 60, HadBatteryHeating: true, HadGridUnavailable: true},
			{TSHourStart: day2.Add(9 * time.Hour), MinBatterySOC: 30, MaxBatterySOC: 60, HadBatteryHeating: true, HadEmergencyMode: true},
			{TSHourStart: day2.Add(10 * time.Hour), MinBatterySOC: 30, MaxBatterySOC: 60, HadBatteryHeating: true, HadVPPActive: true},
		}
		hm := LearnBatteryHeaterModel(ctx, history, bm30, weather, settings)
		assert.True(t, hm.Detected)
		assert.Equal(t, 3, hm.FlaggedHours, "outage/emergency/VPP hours must be skipped")
		assert.InDelta(t, (2*0.90+3*0.78)/5.0, hm.PeakPowerKW, 0.02)
	})

	t.Run("InvalidCapacityAndNaNWeatherGuards", func(t *testing.T) {
		badBM := BatteryModel{EffectiveCapacityKWH: math.NaN()}
		hm := LearnBatteryHeaterModel(ctx, []types.EnergyStats{{HadBatteryHeating: true}, {HadBatteryHeating: true}}, badBM, nil, settings)
		assert.False(t, hm.Detected)

		// NaN weather temperatures fall back to heaterDefaultTriggerTempC (5.0°C)
		nanWeather := []types.Weather{makeWeatherDay(baseDay, math.NaN()), makeWeatherDay(baseDay.AddDate(0, 0, 1), math.Inf(1))}
		hist := []types.EnergyStats{
			{TSHourStart: baseDay.Add(7 * time.Hour), HadBatteryHeating: true},
			{TSHourStart: baseDay.AddDate(0, 0, 1).Add(7 * time.Hour), HadBatteryHeating: true},
		}
		hmNaN := LearnBatteryHeaterModel(ctx, hist, bm30, nanWeather, settings)
		assert.True(t, hmNaN.Detected)
		assert.Equal(t, batteryHeaterDefaultTriggerTempC, hmNaN.TriggerTempC)
		assert.InDelta(t, batteryHeaterPeakPriorCapFrac*30.0, hmNaN.PeakPowerKW, 1e-6)
	})

	t.Run("LearnsPreHeatStallDurationAndUnderTempDetection", func(t *testing.T) {
		day0 := baseDay
		day1 := baseDay.AddDate(0, 0, 1)
		weather := []types.Weather{
			makeWeatherDay(day0, -3.0),
			makeWeatherDay(day1, -2.0),
		}
		// Site has HadBatteryUnderTemp + two 80-minute direct pre-heat stall episodes spanning 2 hours each.
		hist := []types.EnergyStats{
			{TSHourStart: day0.Add(4 * time.Hour), HadBatteryHeating: true, HadBatteryUnderTemp: true, PreHeatStallMinutes: 60},
			{TSHourStart: day0.Add(5 * time.Hour), HadBatteryHeating: true, PreHeatStallMinutes: 20, BatteryChargedKWH: 5.0},
			{TSHourStart: day1.Add(4 * time.Hour), HadBatteryHeating: true, HadBatteryUnderTemp: true, PreHeatStallMinutes: 60},
			{TSHourStart: day1.Add(5 * time.Hour), HadBatteryHeating: true, PreHeatStallMinutes: 20, BatteryChargedKWH: 5.0},
		}
		hm := LearnBatteryHeaterModel(ctx, hist, bm30, weather, settings)
		assert.True(t, hm.Detected)
		assert.True(t, hm.HasHeater)
		assert.Equal(t, 2, hm.StallEpisodes)
		// Two 1.333h sub-zero episodes shrunk toward 0.75h sub-zero prior (weight 1.0): (2*1.333 + 0.75) / 3 ≈ 1.139h.
		assert.InDelta(t, 1.139, hm.PreHeatStallSubZeroHours, 0.03)
		assert.Greater(t, hm.EffectivePreHeatStallHours(-3.0, true), 1.0)
		assert.Zero(t, hm.EffectivePreHeatStallHours(10.0, true), "warm ambient >= TriggerTempC must return 0 stall")

		// Under-temp-only history (no HadBatteryHeating yet) still detects cold exposure without hallucinating a heater draw.
		underTempOnly := []types.EnergyStats{
			{TSHourStart: day0.Add(22 * time.Hour), HadBatteryUnderTemp: true},
			{TSHourStart: day0.Add(23 * time.Hour), HadBatteryUnderTemp: true},
		}
		hmUT := LearnBatteryHeaterModel(ctx, underTempOnly, bm30, weather, settings)
		assert.True(t, hmUT.Detected)
		assert.False(t, hmUT.HasHeater, "under-temp-only site without HadBatteryHeating must not set HasHeater")
		assert.Zero(t, hmUT.PeakPowerKW, "under-temp-only site must not hallucinate heater kW draw")
		assert.Equal(t, 0, hmUT.StallEpisodes)
		assert.InDelta(t, batteryPreHeatSubZeroFallback, hmUT.EffectivePreHeatStallHours(-2.0, true), 1e-6)
		assert.InDelta(t, batteryPreHeatStallPriorHours, hmUT.EffectivePreHeatStallHours(1.0, true), 1e-6)
		assert.Zero(t, hmUT.EffectivePreHeatStallHours(2.0, true), "at/above TriggerTempC (2°C) must return 0")
	})

	t.Run("PreHeatStallBinsMonotonicAndLegacyFallbackGated", func(t *testing.T) {
		day0 := baseDay
		day1 := baseDay.AddDate(0, 0, 1)
		day2 := baseDay.AddDate(0, 0, 2)
		weather := []types.Weather{
			makeWeatherDay(day0, -5.0),
			makeWeatherDay(day1, 2.0),
			makeWeatherDay(day2, 2.0),
		}
		// One 80m sub-zero stall and two 20m mild-cold stalls: mild stalls must not shrink the sub-zero bin.
		hist := []types.EnergyStats{
			{TSHourStart: day0.Add(4 * time.Hour), HadBatteryHeating: true, PreHeatStallMinutes: 60},
			{TSHourStart: day0.Add(5 * time.Hour), HadBatteryHeating: true, PreHeatStallMinutes: 20, BatteryChargedKWH: 5.0},
			{TSHourStart: day1.Add(4 * time.Hour), HadBatteryHeating: true, PreHeatStallMinutes: 20, BatteryChargedKWH: 5.0},
			{TSHourStart: day2.Add(4 * time.Hour), HadBatteryHeating: true, PreHeatStallMinutes: 20, BatteryChargedKWH: 5.0},
		}
		hm := LearnBatteryHeaterModel(ctx, hist, bm30, weather, settings)
		assert.Greater(t, hm.PreHeatStallSubZeroHours, 1.0, "sub-zero stall must stay > 60m despite mild 20m stalls")
		assert.Less(t, hm.PreHeatStallColdHours, 0.5, "mild-cold stall should shrink below 0.5h prior")
		assert.GreaterOrEqual(t, hm.PreHeatStallSubZeroHours, hm.PreHeatStallColdHours)

		// Legacy fallback only runs when no modern PreHeatStallMinutes exist, and ignores solar-charged or non-stalled heating hours.
		legacyHist := []types.EnergyStats{
			{TSHourStart: day0.Add(4 * time.Hour), HadBatteryHeating: true, BatteryChargedKWH: 1.0},                         // stalled (< 0.15*30=4.5 kWh)
			{TSHourStart: day0.Add(5 * time.Hour), HadBatteryHeating: true, BatteryChargedKWH: 8.0},                         // grid charge started
			{TSHourStart: day1.Add(4 * time.Hour), HadBatteryHeating: true, BatteryChargedKWH: 8.0, SolarToBatteryKWH: 8.0}, // solar-only, not grid charge
			{TSHourStart: day1.Add(5 * time.Hour), HadBatteryHeating: true, BatteryChargedKWH: 10.0},
		}
		hmLegacy := LearnBatteryHeaterModel(ctx, legacyHist, bm30, weather, settings)
		assert.Equal(t, 1, hmLegacy.StallEpisodes, "only the genuine stalled-then-grid-charged legacy episode should count")
	})

	t.Run("FiltersNonHeatingLockoutAndPreservesBoundarySpill", func(t *testing.T) {
		day0 := baseDay
		day1 := baseDay.AddDate(0, 0, 1)
		weather := []types.Weather{
			makeWeatherDay(day0, -5.0),
			makeWeatherDay(day1, -4.0),
		}

		// Multi-hour non-heating lockout (PreHeatStallMinutes=60, HadBatteryHeating=false) running
		// directly into a morning heating hour (HadBatteryHeating=true, PreHeatStallMinutes=40):
		// only the heated 40m hour may count, NOT the 180m of preceding non-heating lockout.
		lockoutIntoMorning := []types.EnergyStats{
			{TSHourStart: day0.Add(4 * time.Hour), HadBatteryUnderTemp: true, HadBatteryHeating: false, PreHeatStallMinutes: 60},
			{TSHourStart: day0.Add(5 * time.Hour), HadBatteryUnderTemp: true, HadBatteryHeating: false, PreHeatStallMinutes: 60},
			{TSHourStart: day0.Add(6 * time.Hour), HadBatteryUnderTemp: true, HadBatteryHeating: false, PreHeatStallMinutes: 60},
			{TSHourStart: day0.Add(7 * time.Hour), HadBatteryUnderTemp: true, HadBatteryHeating: true, PreHeatStallMinutes: 40},
		}
		hmFiltered := LearnBatteryHeaterModel(ctx, lockoutIntoMorning, bm30, weather, settings)
		assert.Equal(t, 1, hmFiltered.StallEpisodes)
		assert.Less(t, hmFiltered.PreHeatStallSubZeroHours, 1.0, "non-heating lockout hours must not be summed into the morning heater hour")

		// Non-heating lockout rows alone must NOT suppress legacy HadBatteryHeating fallback.
		lockoutWithLegacy := []types.EnergyStats{
			{TSHourStart: day0.Add(1 * time.Hour), HadBatteryUnderTemp: true, HadBatteryHeating: false, PreHeatStallMinutes: 60},
			{TSHourStart: day0.Add(2 * time.Hour), HadBatteryUnderTemp: true, HadBatteryHeating: false, PreHeatStallMinutes: 60},
			{TSHourStart: day1.Add(4 * time.Hour), HadBatteryHeating: true, BatteryChargedKWH: 1.0},
			{TSHourStart: day1.Add(5 * time.Hour), HadBatteryHeating: true, BatteryChargedKWH: 8.0},
		}
		hmLegacyFallback := LearnBatteryHeaterModel(ctx, lockoutWithLegacy, bm30, weather, settings)
		assert.Equal(t, 1, hmLegacyFallback.StallEpisodes, "discarded non-heating lockout rows must not suppress legacy fallback")

		// Single-poll boundary spill (20m in h21 with HadBatteryHeating=false) immediately followed
		// by h22 with HadBatteryHeating=true and PreHeatStallMinutes=0 (active charging resumed) must be preserved.
		boundarySpill := []types.EnergyStats{
			{TSHourStart: day0.Add(21 * time.Hour), HadBatteryUnderTemp: true, HadBatteryHeating: false, PreHeatStallMinutes: 20},
			{TSHourStart: day0.Add(22 * time.Hour), HadBatteryHeating: true, PreHeatStallMinutes: 0, BatteryChargedKWH: 5.0},
		}
		hmBoundary := LearnBatteryHeaterModel(ctx, boundarySpill, bm30, weather, settings)
		assert.Equal(t, 1, hmBoundary.StallEpisodes, "single-poll boundary spill into a heated hour must be preserved")

		// Non-heating 20m lockout before a passive morning heater hour (0 stall, 0 grid charge) must NOT count.
		passiveMorning := []types.EnergyStats{
			{TSHourStart: day0.Add(5 * time.Hour), HadBatteryUnderTemp: true, HadBatteryHeating: false, PreHeatStallMinutes: 20},
			{TSHourStart: day0.Add(6 * time.Hour), HadBatteryHeating: true, PreHeatStallMinutes: 0, BatteryChargedKWH: 0.0},
		}
		hmPassive := LearnBatteryHeaterModel(ctx, passiveMorning, bm30, weather, settings)
		assert.Equal(t, 0, hmPassive.StallEpisodes, "lockout before passive morning heating with no charge/stall must not count")

		// Unheated boundary spill between two heated episodes must not chain them into a single episode.
		twoEpisodes := []types.EnergyStats{
			{TSHourStart: day0.Add(1 * time.Hour), HadBatteryHeating: true, PreHeatStallMinutes: 40},
			{TSHourStart: day0.Add(2 * time.Hour), HadBatteryUnderTemp: true, HadBatteryHeating: false, PreHeatStallMinutes: 20},
			{TSHourStart: day0.Add(3 * time.Hour), HadBatteryHeating: true, PreHeatStallMinutes: 40},
		}
		hmTwo := LearnBatteryHeaterModel(ctx, twoEpisodes, bm30, weather, settings)
		assert.Equal(t, 2, hmTwo.StallEpisodes, "unheated boundary spill must start the second episode, not bridge into the first")
	})
}

func TestHeaterPowerKW(t *testing.T) {
	hm := BatteryHeaterModel{
		Detected:     true,
		TriggerTempC: 5.0,
		PeakPowerKW:  0.80,
		FlaggedHours: 10,
	}

	t.Run("NoDoubleFiringWhenActiveHeatingStartsAt0700", func(t *testing.T) {
		loc := time.UTC
		t0 := time.Date(2026, 11, 20, 7, 0, 0, 0, loc)
		var st BatteryHeaterState
		totalEnergyKWH := 0.0
		stepHrs := 1.0 / 3.0 // 20-minute intervals

		// 6 consecutive 20-min steps (07:00..09:00) with initialHeating=true and temp=1°C (< 5°C).
		// Must consume exactly 0.50h * 0.80 kW = 0.40 kWh total, NOT double-fire a second burst!
		for i := 0; i < 6; i++ {
			ts := t0.Add(time.Duration(i*20) * time.Minute)
			var kw float64
			kw, st = hm.HeaterPowerKW(ts, stepHrs, float64(i)*stepHrs, true, 1.0, true, st)
			totalEnergyKWH += kw * stepHrs
			switch i {
			case 0:
				assert.InDelta(t, 0.80, kw, 1e-9, "step 0 (0..20m) gets full peak power")
			case 1:
				assert.InDelta(t, 0.40, kw, 1e-9, "step 1 (20..40m) gets prorated remaining 10m = 0.5 * peak")
			default:
				assert.Zero(t, kw, "steps >= 2 must be 0 kW (no second morning burst)")
			}
		}
		assert.InDelta(t, 0.40, totalEnergyKWH, 1e-9)
	})

	t.Run("NonUTCTimezoneUsesLocalMorningWindow", func(t *testing.T) {
		chicago, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)

		// 07:00 UTC is 01:00 CST (not morning) -> must NOT trigger morning burst.
		t1amCST := time.Date(2026, 11, 20, 7, 0, 0, 0, time.UTC).In(chicago)
		kw1, st := hm.HeaterPowerKW(t1amCST, 1.0/3.0, 2.0, false, 0.0, true, BatteryHeaterState{})
		assert.Zero(t, kw1)

		// 13:00 UTC is 07:00 CST (morning) -> MUST trigger morning burst.
		t7amCST := time.Date(2026, 11, 20, 13, 0, 0, 0, time.UTC).In(chicago)
		kw7, _ := hm.HeaterPowerKW(t7amCST, 1.0/3.0, 8.0, false, 0.0, true, st)
		assert.InDelta(t, 0.80, kw7, 1e-9)
	})

	t.Run("MultiDayResetAcrossCalendarDays", func(t *testing.T) {
		day1 := time.Date(2026, 11, 20, 6, 0, 0, 0, time.UTC)
		day2 := time.Date(2026, 11, 21, 6, 0, 0, 0, time.UTC)

		// Exhaust Day 1's 0.50h burst
		kw1, st := hm.HeaterPowerKW(day1, 0.50, 1.0, false, 0.0, true, BatteryHeaterState{})
		assert.InDelta(t, 0.80, kw1, 1e-9)
		kw1After, st := hm.HeaterPowerKW(day1.Add(30*time.Minute), 0.50, 1.5, false, 0.0, true, st)
		assert.Zero(t, kw1After)

		// Day 2 morning resets budget and fires again
		kw2, _ := hm.HeaterPowerKW(day2, 0.50, 25.0, false, 0.0, true, st)
		assert.InDelta(t, 0.80, kw2, 1e-9, "morning burst budget must reset on Day 2")
	})

	t.Run("WarmTempMissingTempAndInvalidDurationGuards", func(t *testing.T) {
		tMorning := time.Date(2026, 11, 20, 7, 0, 0, 0, time.UTC)

		// Warm temp (>= TriggerTempC) -> 0
		kwWarm, _ := hm.HeaterPowerKW(tMorning, 1.0/3.0, 1.0, false, 10.0, true, BatteryHeaterState{})
		assert.Zero(t, kwWarm)

		// Missing temp -> morning burst is 0, but active initialHeating still works
		kwNoTemp, _ := hm.HeaterPowerKW(tMorning, 1.0/3.0, 1.0, false, 0.0, false, BatteryHeaterState{})
		assert.Zero(t, kwNoTemp)
		kwActiveNoTemp, _ := hm.HeaterPowerKW(tMorning, 1.0/3.0, 0.0, true, 0.0, false, BatteryHeaterState{})
		assert.InDelta(t, 0.80, kwActiveNoTemp, 1e-9)

		// NaN temp / zero duration / NaN duration -> 0
		kwNaNTemp, _ := hm.HeaterPowerKW(tMorning, 1.0/3.0, 1.0, false, math.NaN(), true, BatteryHeaterState{})
		assert.Zero(t, kwNaNTemp)
		kwZeroDur, _ := hm.HeaterPowerKW(tMorning, 0.0, 0.0, true, 0.0, true, BatteryHeaterState{})
		assert.Zero(t, kwZeroDur)
		kwNaNDur, _ := hm.HeaterPowerKW(tMorning, math.NaN(), 0.0, true, 0.0, true, BatteryHeaterState{})
		assert.Zero(t, kwNaNDur)
	})
}

func TestLearnBatteryChargeRateModel(t *testing.T) {
	ctx := context.Background()
	baseDay := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	makeWeatherDay := func(day time.Time, tempC float64) types.Weather {
		hours := make([]types.HourlyWeather, 24)
		for h := 0; h < 24; h++ {
			hours[h] = types.HourlyWeather{
				TSHourStart:  day.Add(time.Duration(h) * time.Hour),
				TemperatureC: tempC,
			}
		}
		return types.Weather{TSDayStart: day, ForecastHours: hours}
	}

	t.Run("NoSamplesOrInvalidNameplateReturnsUnlearned", func(t *testing.T) {
		m := LearnBatteryChargeRateModel(ctx, nil, nil, 16.0, false)
		assert.False(t, m.Learned)
		assert.Equal(t, 16.0, m.EffectiveMaxChargeKW(16.0, 2.0, true))

		mBad := LearnBatteryChargeRateModel(ctx, []types.EnergyStats{{ObservedGridChargeKW: 8.0}}, nil, 0, true)
		assert.False(t, mBad.Learned)
	})

	t.Run("AggressiveHeaterDetectedAdaptsFromSingleColdObservation", func(t *testing.T) {
		// One clean cold observation at 2°C with 8.0 kW on a 16.0 kW nameplate pack:
		// - Standard (heaterDetected=false) requires >= 2 samples -> stays unlearned.
		// - Aggressive (heaterDetected=true) activates on 1 sample with smaller prior weight (0.5)
		//   and propagates the cold derating down to <0°C.
		w := []types.Weather{makeWeatherDay(baseDay, 2.0)}
		hist := []types.EnergyStats{
			{TSHourStart: baseDay.Add(10 * time.Hour), ObservedGridChargeKW: 8.0},
		}

		std := LearnBatteryChargeRateModel(ctx, hist, w, 16.0, false)
		assert.False(t, std.Learned, "standard mode must require >= 2 samples")

		agg := LearnBatteryChargeRateModel(ctx, hist, w, 16.0, true)
		assert.True(t, agg.Learned)
		assert.True(t, agg.Aggressive)
		assert.Equal(t, 1, agg.SampleCount)
		// (1*8.0 + 0.5*16.0) / 1.5 = 10.67 kW
		assert.InDelta(t, 10.67, agg.EffectiveMaxChargeKW(16.0, 2.0, true), 0.1)
		// Propagated downward to <0°C (<= 0-5°C bin)
		assert.LessOrEqual(t, agg.EffectiveMaxChargeKW(16.0, -5.0, true), agg.EffectiveMaxChargeKW(16.0, 2.0, true)+1e-9)
		// Warm bin stays near nameplate
		assert.InDelta(t, 16.0, agg.EffectiveMaxChargeKW(16.0, 20.0, true), 0.1)
	})

	t.Run("TrailingSixHourMinTempCapturesColdSoak", func(t *testing.T) {
		// Nighttime hours 04:00..09:00 are -2°C, then 10:00 warms to +6°C.
		// Trailing 6h-min at 10:00 is -2°C (bin 0: <0°C), NOT +6°C (bin 2: 5-10°C).
		hours := make([]types.HourlyWeather, 24)
		for h := 0; h < 24; h++ {
			temp := 6.0
			if h < 10 {
				temp = -2.0
			}
			hours[h] = types.HourlyWeather{
				TSHourStart:  baseDay.Add(time.Duration(h) * time.Hour),
				TemperatureC: temp,
			}
		}
		w := []types.Weather{{TSDayStart: baseDay, ForecastHours: hours}}
		hist := []types.EnergyStats{
			{TSHourStart: baseDay.Add(10 * time.Hour), ObservedGridChargeKW: 3.0},
			{TSHourStart: baseDay.Add(11 * time.Hour), ObservedGridChargeKW: 3.0},
		}
		m := LearnBatteryChargeRateModel(ctx, hist, w, 16.0, true)
		assert.True(t, m.Learned)
		assert.Less(t, m.EffectiveMaxChargeKW(16.0, -2.0, true), 6.0, "cold-soaked samples must land in <0°C bin")
	})

	t.Run("MonotonicCurveInterpolatesAndCapturesAboveNameplateRate", func(t *testing.T) {
		// Tesla-like site: nameplate 6.6 kW, observed 7.74 kW (+17%) in warm weather,
		// and 3.0 kW at 2°C (cold LFP). Middle bins (5-15°C) interpolate monotonically.
		d0 := baseDay
		d1 := baseDay.AddDate(0, 0, 1)
		w := []types.Weather{makeWeatherDay(d0, 20.0), makeWeatherDay(d1, 2.0)}
		hist := []types.EnergyStats{
			{TSHourStart: d0.Add(10 * time.Hour), ObservedGridChargeKW: 7.74},
			{TSHourStart: d0.Add(11 * time.Hour), ObservedGridChargeKW: 7.74},
			{TSHourStart: d0.Add(12 * time.Hour), ObservedGridChargeKW: 7.74},
			{TSHourStart: d1.Add(10 * time.Hour), ObservedGridChargeKW: 3.0},
			{TSHourStart: d1.Add(11 * time.Hour), ObservedGridChargeKW: 3.0},
			{TSHourStart: d1.Add(12 * time.Hour), ObservedGridChargeKW: 3.0},
		}
		m := LearnBatteryChargeRateModel(ctx, hist, w, 6.6, false)
		assert.True(t, m.Learned)
		assert.Greater(t, m.EffectiveMaxChargeKW(6.6, 20.0, true), 7.0, "must learn above-nameplate rate up to 1.35x")
		assert.Less(t, m.EffectiveMaxChargeKW(6.6, 2.0, true), 5.0, "must learn cold derating")
		// Monotonic non-decreasing across all 5 bins
		for i := 1; i < len(m.BinsKW); i++ {
			assert.LessOrEqual(t, m.BinsKW[i-1], m.BinsKW[i]+1e-9)
		}
	})

	t.Run("IgnoresHeatingOutageEmergencyVPPAndSensorSpikes", func(t *testing.T) {
		w := []types.Weather{makeWeatherDay(baseDay, 2.0)}
		hist := []types.EnergyStats{
			{TSHourStart: baseDay.Add(6 * time.Hour), ObservedGridChargeKW: 0.4, HadBatteryHeating: true},
			{TSHourStart: baseDay.Add(7 * time.Hour), ObservedGridChargeKW: 1.0, HadGridUnavailable: true},
			{TSHourStart: baseDay.Add(8 * time.Hour), ObservedGridChargeKW: 1.0, HadEmergencyMode: true},
			{TSHourStart: baseDay.Add(9 * time.Hour), ObservedGridChargeKW: 1.0, HadVPPActive: true},
			{TSHourStart: baseDay.Add(10 * time.Hour), ObservedGridChargeKW: 50.0}, // > 2x nameplate spike
			{TSHourStart: baseDay.Add(11 * time.Hour), ObservedGridChargeKW: 2.0, HadBatteryUnderTemp: true},
		}
		m := LearnBatteryChargeRateModel(ctx, hist, w, 16.0, true)
		assert.False(t, m.Learned, "all dirty/spike samples must be excluded")
	})

	t.Run("PAVAMergesViolatingBinsAndSmoothlyInterpolatesToWarmBase", func(t *testing.T) {
		// Colder bin (0-5°C) observes 10 kW while warmer bin (5-10°C) observes 6 kW -> PAVA must pool them.
		d0 := baseDay
		d1 := baseDay.AddDate(0, 0, 1)
		w := []types.Weather{makeWeatherDay(d0, 2.0), makeWeatherDay(d1, 7.0)}
		hist := []types.EnergyStats{
			{TSHourStart: d0.Add(10 * time.Hour), ObservedGridChargeKW: 10.0},
			{TSHourStart: d0.Add(11 * time.Hour), ObservedGridChargeKW: 10.0},
			{TSHourStart: d1.Add(10 * time.Hour), ObservedGridChargeKW: 6.0},
			{TSHourStart: d1.Add(11 * time.Hour), ObservedGridChargeKW: 6.0},
		}
		m := LearnBatteryChargeRateModel(ctx, hist, w, 16.0, true)
		assert.True(t, m.Learned)
		// Bins 1 and 2 must be pooled to the same monotonic value, and bin 3 (10-15°C) smoothly ramps toward warmBaseKW (16.0).
		assert.InDelta(t, m.BinsKW[1], m.BinsKW[2], 1e-6, "PAVA must pool violating adjacent bins")
		assert.Greater(t, m.BinsKW[3], m.BinsKW[2], "unobserved intermediate bin 3 must interpolate smoothly toward warmBaseKW")
		assert.Less(t, m.BinsKW[3], m.BinsKW[4], "unobserved intermediate bin 3 must remain below warmBaseKW")
	})

	t.Run("WarmSentinelRejectedAndUntempedAndFallbackHandled", func(t *testing.T) {
		// Warm-weather 0.05 kW sentinel (e.g. ESS-side grid-charge disabled) must be rejected so it never collapses warmBaseKW.
		wWarm := []types.Weather{makeWeatherDay(baseDay, 20.0)}
		warmBlocked := []types.EnergyStats{
			{TSHourStart: baseDay.Add(10 * time.Hour), ObservedGridChargeKW: 0.05},
			{TSHourStart: baseDay.Add(11 * time.Hour), ObservedGridChargeKW: 0.05},
		}
		mBlocked := LearnBatteryChargeRateModel(ctx, warmBlocked, wWarm, 16.0, false)
		assert.False(t, mBlocked.Learned, "warm-weather near-zero observations must be rejected")

		// Untemped observations (no weather) still learn warm baseline and handle hasTemp=false / NaN temp.
		untemped := []types.EnergyStats{
			{TSHourStart: baseDay.Add(10 * time.Hour), ObservedGridChargeKW: 7.74},
			{TSHourStart: baseDay.Add(11 * time.Hour), ObservedGridChargeKW: 7.74},
		}
		mUntemped := LearnBatteryChargeRateModel(ctx, untemped, nil, 6.6, false)
		assert.True(t, mUntemped.Learned)
		assert.Greater(t, mUntemped.EffectiveMaxChargeKW(6.6, 0, false), 7.0)
		assert.InDelta(t, mUntemped.WarmBaseKW, mUntemped.EffectiveMaxChargeKW(6.6, math.NaN(), true), 1e-6)
		assert.InDelta(t, mUntemped.WarmBaseKW, mUntemped.EffectiveMaxChargeKW(6.6, math.Inf(1), true), 1e-6)
	})
}
