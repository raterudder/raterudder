package controller

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDetectPlanNote(t *testing.T) {
	ctx := context.Background()
	loc := time.FixedZone("EST", -5*3600)
	base := time.Date(2026, 11, 30, 10, 0, 0, 0, loc)

	makeInterval := func(offsetHours, durHours int, imp, exp, solar, load, minSOC float64) planInterval {
		start := base.Add(time.Duration(offsetHours) * time.Hour)
		return planInterval{
			startTime:         start,
			endTime:           start.Add(time.Duration(durHours) * time.Hour),
			durationHours:     float64(durHours),
			importRate:        imp,
			exportRate:        exp,
			batteryExportRate: exp,
			solarKWH:          solar,
			expectedSolarKWH:  solar,
			loadKWH:           load,
			minSOC:            minSOC,
		}
	}

	t.Run("SkippedPeakCharge_Wear", func(t *testing.T) {
		timeline := []planInterval{
			makeInterval(0, 2, 0.2075, 0.2025, 0.2, 1.0, 35),
			makeInterval(2, 4, 0.2998, 0.2948, 0.0, 3.0, 35),
			makeInterval(6, 4, 0.2998, 0.2948, 0.0, 2.0, 35),
		}
		bm := BatteryModel{
			ChargeEff:        0.974,
			DischargeEff:     0.924,
			DischargeFixedKW: 0.14,
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeLoad},
				{batteryMode: types.BatteryModeLoad},
				{batteryMode: types.BatteryModeLoad},
			},
			states: []planState{
				{soc: 35, batteryModel: bm},
				{soc: 35, batteryModel: bm},
				{soc: 35, batteryModel: bm},
				{soc: 35, batteryModel: bm},
			},
			metrics: []intervalMetrics{
				{gridImportKWH: 0.8},
				{gridImportKWH: 3.0},
				{gridImportKWH: 2.0},
			},
		}
		settings := types.Settings{
			GridChargeBatteries: true,
			OptimizationProfile: "balanced",
		}

		note := detectPlanNote(ctx, path, timeline, types.SystemStatus{BatterySOC: 35}, types.ActionReasonBatteryAtReserve, settings, base)
		require.NotNil(t, note)
		assert.Equal(t, types.PlanNoteSkippedPeakCharge, note.Kind)
		assert.Equal(t, types.PlanNoteCauseWear, note.Cause)
		assert.Equal(t, timeline[1].startTime, note.WindowStart)
		assert.Equal(t, timeline[2].endTime, note.WindowEnd)
		assert.Empty(t, note.Summary, "Summary must remain empty at write time")
		assert.Empty(t, note.Description, "Description must remain empty at write time")
	})

	t.Run("SkippedPeakCharge_Efficiency", func(t *testing.T) {
		// Narrow spread (0.20 -> 0.25) cannot overcome round-trip + fixed inverter losses
		timeline := []planInterval{
			makeInterval(0, 2, 0.20, 0.19, 0.0, 1.0, 35),
			makeInterval(2, 6, 0.25, 0.24, 0.0, 3.0, 35),
		}
		bm := BatteryModel{
			ChargeEff:        0.95,
			DischargeEff:     0.90,
			DischargeFixedKW: 0.15,
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeLoad},
				{batteryMode: types.BatteryModeLoad},
			},
			states: []planState{
				{soc: 35, batteryModel: bm},
				{soc: 35, batteryModel: bm},
				{soc: 35, batteryModel: bm},
			},
			metrics: []intervalMetrics{
				{gridImportKWH: 1.0},
				{gridImportKWH: 3.0},
			},
		}
		settings := types.Settings{GridChargeBatteries: true}

		note := detectPlanNote(ctx, path, timeline, types.SystemStatus{BatterySOC: 35}, types.ActionReasonBatteryAtReserve, settings, base)
		require.NotNil(t, note)
		assert.Equal(t, types.PlanNoteSkippedPeakCharge, note.Kind)
		assert.Equal(t, types.PlanNoteCauseEfficiency, note.Cause)
	})

	t.Run("SkippedPeakCharge_Margin", func(t *testing.T) {
		timeline := []planInterval{
			makeInterval(0, 2, 0.20, 0.19, 0.0, 1.0, 35),
			makeInterval(2, 4, 0.28, 0.27, 0.0, 4.0, 35),
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeLoad},
				{batteryMode: types.BatteryModeLoad},
			},
			states: []planState{
				{soc: 35},
				{soc: 35},
				{soc: 35},
			},
			metrics: []intervalMetrics{
				{gridImportKWH: 1.0},
				{gridImportKWH: 4.0},
			},
		}
		settings := types.Settings{
			GridChargeBatteries:                 true,
			MinArbitrageDifferenceDollarsPerKWH: 0.12,
		}

		note := detectPlanNote(ctx, path, timeline, types.SystemStatus{BatterySOC: 35}, types.ActionReasonBatteryAtReserve, settings, base)
		require.NotNil(t, note)
		assert.Equal(t, types.PlanNoteSkippedPeakCharge, note.Kind)
		assert.Equal(t, types.PlanNoteCauseMargin, note.Cause)
	})

	t.Run("SolarExpectedForPeak", func(t *testing.T) {
		timeline := []planInterval{
			makeInterval(0, 4, 0.15, 0.10, 12.0, 2.0, 20),
			makeInterval(4, 4, 0.40, 0.10, 0.0, 6.0, 20),
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeLoad},
				{batteryMode: types.BatteryModeLoad},
			},
			states: []planState{
				{soc: 25},
				{soc: 78},
				{soc: 35},
			},
			metrics: []intervalMetrics{
				{gridImportKWH: 0.0},
				{gridImportKWH: 0.0},
			},
		}
		settings := types.Settings{GridChargeBatteries: true}

		note := detectPlanNote(ctx, path, timeline, types.SystemStatus{BatterySOC: 25}, types.ActionReasonBatteryAtReserve, settings, base)
		require.NotNil(t, note)
		assert.Equal(t, types.PlanNoteSolarExpectedForPeak, note.Kind)
		assert.Equal(t, 78, note.TargetSOC)
		assert.Equal(t, timeline[1].startTime, note.WindowStart)
		assert.Equal(t, timeline[1].endTime, note.WindowEnd)
	})

	t.Run("SkippedBatteryExport_NeededForLoad", func(t *testing.T) {
		// Export window ($0.35 exp >= $0.35 imp) skipped because a later peak import ($0.50) is even higher.
		timeline := []planInterval{
			makeInterval(0, 2, 0.15, 0.05, 0.0, 1.0, 20),
			makeInterval(2, 3, 0.35, 0.35, 0.0, 1.0, 20),
			makeInterval(5, 3, 0.50, 0.10, 0.0, 5.0, 20),
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeStandby},
				{batteryMode: types.BatteryModeStandby},
				{batteryMode: types.BatteryModeLoad},
			},
			states: []planState{
				{soc: 80},
				{soc: 80},
				{soc: 80},
				{soc: 30},
			},
			metrics: []intervalMetrics{
				{gridImportKWH: 1.0},
				{gridImportKWH: 1.0},
				{batSuppliedHomeKWH: 5.0},
			},
		}
		settings := types.Settings{
			GridChargeBatteries: false,
			GridExportBatteries: true,
		}

		note := detectPlanNote(ctx, path, timeline, types.SystemStatus{BatterySOC: 80}, types.ActionReasonDeficitSaveForPeak, settings, base)
		require.NotNil(t, note)
		assert.Equal(t, types.PlanNoteSkippedBatteryExport, note.Kind)
		assert.Equal(t, types.PlanNoteCauseNeededForLoad, note.Cause)
		assert.Equal(t, timeline[1].startTime, note.WindowStart)
		assert.Equal(t, timeline[1].endTime, note.WindowEnd)
	})

	t.Run("SkippedBatteryExport_IgnoredWhenExportBelowWindowImport", func(t *testing.T) {
		// Export ($0.17) is materially below import ($0.29) in the same window -> obvious, no note.
		timeline := []planInterval{
			makeInterval(0, 2, 0.10, 0.05, 0.0, 1.0, 20),
			makeInterval(2, 4, 0.29, 0.17, 0.0, 5.0, 20),
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeStandby},
				{batteryMode: types.BatteryModeLoad},
			},
			states:  []planState{{soc: 80}, {soc: 80}, {soc: 30}},
			metrics: []intervalMetrics{{gridImportKWH: 1.0}, {batSuppliedHomeKWH: 5.0}},
		}
		note := detectPlanNote(ctx, path, timeline, types.SystemStatus{BatterySOC: 80}, types.ActionReasonDeficitSaveForPeak, types.Settings{GridExportBatteries: true}, base)
		assert.Nil(t, note)
	})

	t.Run("PartialPeakCharge", func(t *testing.T) {
		timeline := []planInterval{
			makeInterval(0, 2, 0.20, 0.19, 0.0, 1.0, 35),
			makeInterval(2, 6, 0.35, 0.30, 0.0, 4.0, 35),
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeChargeAny, targetSOC: 54},
				{batteryMode: types.BatteryModeLoad},
			},
			states: []planState{
				{soc: 35},
				{soc: 54},
				{soc: 35},
			},
			metrics: []intervalMetrics{
				{gridChargeKWH: 5.0},
				{batSuppliedHomeKWH: 4.0, gridImportKWH: 0.0},
			},
		}
		settings := types.Settings{GridChargeBatteries: true}

		note := detectPlanNote(ctx, path, timeline, types.SystemStatus{BatterySOC: 35}, types.ActionReasonDeficitChargeNow, settings, base)
		require.NotNil(t, note)
		assert.Equal(t, types.PlanNotePartialPeakCharge, note.Kind)
		assert.Equal(t, 54, note.TargetSOC)
	})

	t.Run("NoNoteWhenPausedOrEmergencyOrGridChargeDisabled", func(t *testing.T) {
		timeline := []planInterval{
			makeInterval(0, 2, 0.20, 0.19, 0.0, 1.0, 35),
			makeInterval(2, 4, 0.35, 0.30, 0.0, 4.0, 35),
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeLoad},
				{batteryMode: types.BatteryModeLoad},
			},
			states: []planState{{soc: 35}, {soc: 35}, {soc: 35}},
			metrics: []intervalMetrics{
				{gridImportKWH: 1.0},
				{gridImportKWH: 4.0},
			},
		}

		assert.Nil(t, detectPlanNote(ctx, path, timeline, types.SystemStatus{BatterySOC: 35}, types.ActionReasonBatteryAtReserve, types.Settings{GridChargeBatteries: true, Pause: true}, base))
		assert.Nil(t, detectPlanNote(ctx, path, timeline, types.SystemStatus{BatterySOC: 35, EmergencyMode: true}, types.ActionReasonEmergencyMode, types.Settings{GridChargeBatteries: true}, base))
		assert.Nil(t, detectPlanNote(ctx, path, timeline, types.SystemStatus{BatterySOC: 35}, types.ActionReasonBatteryAtReserve, types.Settings{GridChargeBatteries: false}, base))
	})

	t.Run("NoNoteWhenBatteryFullBeforePeak", func(t *testing.T) {
		timeline := []planInterval{
			makeInterval(0, 2, 0.20, 0.19, 0.0, 1.0, 20),
			makeInterval(2, 6, 0.45, 0.40, 0.0, 15.0, 20),
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeStandby},
				{batteryMode: types.BatteryModeLoad},
			},
			states: []planState{
				{soc: 100},
				{soc: 100},
				{soc: 20},
			},
			metrics: []intervalMetrics{
				{gridImportKWH: 1.0},
				{gridImportKWH: 4.0},
			},
		}
		note := detectPlanNote(ctx, path, timeline, types.SystemStatus{BatterySOC: 100}, types.ActionReasonDeficitSaveForPeak, types.Settings{GridChargeBatteries: true}, base)
		assert.Nil(t, note, "must not emit skippedPeakCharge when battery is already at 100% before peak")
	})

	t.Run("ThreeTierTOUAnchorsToTruePeak", func(t *testing.T) {
		// Off-Peak ($0.10) -> Mid-Peak ($0.25) -> On-Peak ($0.50) -> Mid-Peak ($0.25)
		// with a high MinArbitrageDifference ($0.45) so On-Peak is skipped for Margin.
		timeline := []planInterval{
			makeInterval(0, 2, 0.10, 0.09, 0.0, 1.0, 20),
			makeInterval(2, 4, 0.25, 0.24, 0.0, 2.0, 20),
			makeInterval(6, 4, 0.50, 0.45, 0.0, 5.0, 20),
			makeInterval(10, 2, 0.25, 0.24, 0.0, 1.0, 20),
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeLoad},
				{batteryMode: types.BatteryModeLoad},
				{batteryMode: types.BatteryModeLoad},
				{batteryMode: types.BatteryModeLoad},
			},
			states: []planState{{soc: 20}, {soc: 20}, {soc: 20}, {soc: 20}, {soc: 20}},
			metrics: []intervalMetrics{
				{gridImportKWH: 1.0},
				{gridImportKWH: 2.0},
				{gridImportKWH: 5.0},
				{gridImportKWH: 1.0},
			},
		}
		note := detectPlanNote(ctx, path, timeline, types.SystemStatus{BatterySOC: 20}, types.ActionReasonBatteryAtReserve, types.Settings{
			GridChargeBatteries:                 true,
			MinArbitrageDifferenceDollarsPerKWH: 0.45,
		}, base)
		require.NotNil(t, note)
		assert.Equal(t, types.PlanNoteSkippedPeakCharge, note.Kind)
		assert.Equal(t, types.PlanNoteCauseMargin, note.Cause)
		assert.Equal(t, timeline[2].startTime, note.WindowStart, "must anchor to true On-Peak tier, not Mid-Peak shoulder")
		assert.Equal(t, timeline[2].endTime, note.WindowEnd)
	})

	t.Run("SkippedPeakCharge_ReturnsNilWhenProfitableAfterWear", func(t *testing.T) {
		// Huge spread ($0.10 -> $0.50) is profitable well past wear; if the optimizer still
		// didn't charge for another complex reason, do not emit a misleading wear note.
		timeline := []planInterval{
			makeInterval(0, 2, 0.10, 0.09, 0.0, 1.0, 20),
			makeInterval(2, 4, 0.50, 0.45, 0.0, 5.0, 20),
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeLoad},
				{batteryMode: types.BatteryModeLoad},
			},
			states:  []planState{{soc: 20}, {soc: 20}, {soc: 20}},
			metrics: []intervalMetrics{{gridImportKWH: 1.0}, {gridImportKWH: 5.0}},
		}
		note := detectPlanNote(ctx, path, timeline, types.SystemStatus{BatterySOC: 20}, types.ActionReasonBatteryAtReserve, types.Settings{GridChargeBatteries: true}, base)
		assert.Nil(t, note, "must return nil rather than falsely blaming wear when spread beats wear")
	})

	t.Run("SkippedBatteryExport_NotEmittedAtReserveWhenAlreadyInWindow", func(t *testing.T) {
		// Already inside export window (index 0) and at reserve -> cannot pre-charge or export
		timeline := []planInterval{
			makeInterval(0, 3, 0.20, 0.45, 0.0, 1.0, 35),
			makeInterval(3, 3, 0.15, 0.05, 0.0, 1.0, 35),
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeLoad},
				{batteryMode: types.BatteryModeLoad},
			},
			states:  []planState{{soc: 35}, {soc: 35}, {soc: 35}},
			metrics: []intervalMetrics{{gridImportKWH: 1.0}, {gridImportKWH: 1.0}},
		}
		settings := types.Settings{GridChargeBatteries: true, GridExportBatteries: true}
		note := detectPlanNote(ctx, path, timeline, types.SystemStatus{BatterySOC: 35}, types.ActionReasonBatteryAtReserve, settings, base)
		assert.Nil(t, note)
	})

	t.Run("SkippedBatteryExport_NotEmittedWhenAlreadyInWindow", func(t *testing.T) {
		// Already in export window (index 0): do not emit shifting poll-timestamp start times;
		// retrospective resolution carries the pre-window note cleanly into the active window.
		timeline := []planInterval{
			makeInterval(0, 3, 0.45, 0.14, 3.0, 1.0, 20),
			makeInterval(3, 3, 0.10, 0.05, 0.0, 1.0, 20),
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeLoad},
				{batteryMode: types.BatteryModeLoad},
			},
			states:  []planState{{soc: 80}, {soc: 80}, {soc: 70}},
			metrics: []intervalMetrics{{gridImportKWH: 0.0}, {gridImportKWH: 0.0}},
		}
		settings := types.Settings{GridExportBatteries: true}
		note := detectPlanNote(ctx, path, timeline, types.SystemStatus{BatterySOC: 80}, types.ActionReasonSufficientBattery, settings, base)
		assert.Nil(t, note)
	})

	t.Run("SkippedBatteryExport_ThreeTierAnchorsToTrueExportPeak", func(t *testing.T) {
		// Off-Peak $0.05 -> Mid-Peak $0.15 -> On-Peak $0.45 -> Off-Peak $0.05
		// with MinBatteryExportDifference ($0.40) so On-Peak export is skipped for Margin.
		timeline := []planInterval{
			makeInterval(0, 2, 0.10, 0.05, 0.0, 1.0, 20),
			makeInterval(2, 4, 0.10, 0.15, 0.0, 1.0, 20),
			makeInterval(6, 3, 0.10, 0.45, 0.0, 1.0, 20),
			makeInterval(9, 2, 0.10, 0.05, 0.0, 1.0, 20),
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeStandby},
				{batteryMode: types.BatteryModeStandby},
				{batteryMode: types.BatteryModeStandby},
				{batteryMode: types.BatteryModeStandby},
			},
			states:  []planState{{soc: 80}, {soc: 80}, {soc: 80}, {soc: 80}, {soc: 80}},
			metrics: []intervalMetrics{{}, {}, {}, {}},
		}
		settings := types.Settings{
			GridExportBatteries:                     true,
			MinBatteryExportDifferenceDollarsPerKWH: 0.40,
		}
		note := detectPlanNote(ctx, path, timeline, types.SystemStatus{BatterySOC: 80}, types.ActionReasonDeficitSaveForPeak, settings, base)
		require.NotNil(t, note)
		assert.Equal(t, types.PlanNoteSkippedBatteryExport, note.Kind)
		assert.Equal(t, types.PlanNoteCauseMargin, note.Cause)
		assert.Equal(t, timeline[2].startTime, note.WindowStart, "must anchor to true On-Peak export tier, not Mid-Peak")
		assert.Equal(t, timeline[2].endTime, note.WindowEnd)
	})

	t.Run("PartialPeakCharge_NotEmittedWhenAtReserve", func(t *testing.T) {
		timeline := []planInterval{
			makeInterval(0, 2, 0.20, 0.19, 0.0, 1.0, 35),
			makeInterval(2, 4, 0.35, 0.30, 5.0, 4.0, 35),
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeChargeAny, targetSOC: 35},
				{batteryMode: types.BatteryModeLoad},
			},
			states:  []planState{{soc: 30}, {soc: 35}, {soc: 35}},
			metrics: []intervalMetrics{{gridChargeKWH: 1.0}, {gridImportKWH: 0.0}},
		}
		settings := types.Settings{GridChargeBatteries: true}
		note := detectPlanNote(ctx, path, timeline, types.SystemStatus{BatterySOC: 30}, types.ActionReasonDeficitChargeNow, settings, base)
		assert.Nil(t, note, "must not emit partialPeakCharge when peakStartSOC is at reserve")
	})

	t.Run("SkippedBatteryExport_MarginBlocksFullChargeDespiteIncidentalTailExport", func(t *testing.T) {
		// Off-Peak $0.2075 -> On-Peak $0.2998 import / $0.2948 export (spread $0.0873 < $0.10 MinExportDiff).
		// Battery pre-charged to 78% for peak load (not 100%) and schedules a small leftover-SOC export tail.
		timeline := []planInterval{
			makeInterval(0, 2, 0.2075, 0.2025, 0.5, 0.5, 50),
			makeInterval(2, 6, 0.2998, 0.2948, 0.5, 3.0, 50),
			makeInterval(8, 2, 0.2998, 0.2948, 0.0, 0.5, 50),
			makeInterval(10, 4, 0.2075, 0.2025, 0.0, 1.0, 50),
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeLoad},
				{batteryMode: types.BatteryModeLoad},
				{batteryMode: types.BatteryModeExport, targetSOC: 50},
				{batteryMode: types.BatteryModeLoad},
			},
			states:  []planState{{soc: 78}, {soc: 78}, {soc: 58}, {soc: 50}, {soc: 50}},
			metrics: []intervalMetrics{{}, {batSuppliedHomeKWH: 2.5}, {batExportKWH: 1.5}, {}},
		}
		settings := types.Settings{
			GridChargeBatteries:                     true,
			GridExportBatteries:                     true,
			MinBatteryExportDifferenceDollarsPerKWH: 0.10,
		}
		note := detectPlanNote(ctx, path, timeline, types.SystemStatus{BatterySOC: 78}, types.ActionReasonSufficientBattery, settings, base)
		require.NotNil(t, note)
		assert.Equal(t, types.PlanNoteSkippedBatteryExport, note.Kind)
		assert.Equal(t, types.PlanNoteCauseMargin, note.Cause)
		assert.Equal(t, 78, note.TargetSOC)
		assert.Equal(t, timeline[1].startTime, note.WindowStart)
		assert.Equal(t, timeline[2].endTime, note.WindowEnd)
	})

	t.Run("SkippedSolarExport_DeferredToEndOfPeakBatteryExport", func(t *testing.T) {
		timeline := []planInterval{
			makeInterval(0, 1, 0.2998, 0.2948, 0.4, 0.35, 50),
			makeInterval(1, 5, 0.2998, 0.2948, 0.0, 2.0, 50),
			makeInterval(6, 1, 0.2998, 0.2948, 0.0, 0.3, 50),
			makeInterval(7, 4, 0.2075, 0.2025, 0.0, 1.0, 50),
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
				{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
				{batteryMode: types.BatteryModeExport, solarMode: types.SolarModeAny, targetSOC: 50},
				{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
			},
			states:  []planState{{soc: 78}, {soc: 78}, {soc: 59}, {soc: 50}, {soc: 50}},
			metrics: []intervalMetrics{{}, {batSuppliedHomeKWH: 2.0}, {batExportKWH: 2.0}, {}},
		}
		settings := types.Settings{
			GridExportSolar:     true,
			GridExportBatteries: true,
			ManageTOUSchedules:  true,
		}
		note := detectPlanNote(ctx, path, timeline, types.SystemStatus{BatterySOC: 78}, types.ActionReasonSufficientBattery, settings, base)
		require.NotNil(t, note)
		assert.Equal(t, types.PlanNoteSkippedSolarExport, note.Kind)
		assert.Equal(t, types.PlanNoteCauseDeferredExport, note.Cause)
		assert.Equal(t, timeline[2].startTime, note.WindowStart)
		assert.Equal(t, timeline[2].endTime, note.WindowEnd)
	})

	t.Run("SkippedSolarExport_LowSolarOutput", func(t *testing.T) {
		timeline := []planInterval{
			makeInterval(0, 1, 0.2998, 0.2948, 0.35, 0.4, 50),
			makeInterval(1, 5, 0.2998, 0.2948, 0.0, 2.0, 50),
			makeInterval(6, 4, 0.2075, 0.2025, 0.0, 1.0, 50),
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
				{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
				{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
			},
			states:  []planState{{soc: 75}, {soc: 74}, {soc: 55}, {soc: 50}},
			metrics: []intervalMetrics{{}, {batSuppliedHomeKWH: 2.0}, {}},
		}
		settings := types.Settings{
			GridExportSolar:    true,
			ManageTOUSchedules: true,
		}
		note := detectPlanNote(ctx, path, timeline, types.SystemStatus{BatterySOC: 75}, types.ActionReasonSufficientBattery, settings, base)
		require.NotNil(t, note)
		assert.Equal(t, types.PlanNoteSkippedSolarExport, note.Kind)
		assert.Equal(t, types.PlanNoteCauseLowSolar, note.Cause)
	})

	t.Run("SkippedSolarExport_NeededForLoad", func(t *testing.T) {
		timeline := []planInterval{
			makeInterval(0, 1, 0.2998, 0.2948, 1.5, 0.4, 50),
			makeInterval(1, 5, 0.2998, 0.2948, 0.0, 5.0, 50),
			makeInterval(6, 4, 0.2075, 0.2025, 0.0, 1.0, 50),
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
				{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
				{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
			},
			states:  []planState{{soc: 60}, {soc: 65}, {soc: 50}, {soc: 50}},
			metrics: []intervalMetrics{{}, {batSuppliedHomeKWH: 5.0}, {}},
		}
		settings := types.Settings{
			GridExportSolar:    true,
			ManageTOUSchedules: true,
		}
		note := detectPlanNote(ctx, path, timeline, types.SystemStatus{BatterySOC: 60}, types.ActionReasonSufficientBattery, settings, base)
		require.NotNil(t, note)
		assert.Equal(t, types.PlanNoteSkippedSolarExport, note.Kind)
		assert.Equal(t, types.PlanNoteCauseNeededForLoad, note.Cause)
	})

	t.Run("SkippedSolarExport_NotEmittedWhenDarkOrAlreadyExporting", func(t *testing.T) {
		settings := types.Settings{
			GridExportSolar:    true,
			ManageTOUSchedules: true,
		}
		// Dark interval (0 solar)
		darkTimeline := []planInterval{
			makeInterval(0, 1, 0.2998, 0.2948, 0.0, 0.4, 50),
			makeInterval(1, 4, 0.2075, 0.2025, 0.0, 1.0, 50),
		}
		darkPath := &planPath{
			actions: []actionCandidate{{batteryMode: types.BatteryModeLoad}, {batteryMode: types.BatteryModeLoad}},
			states:  []planState{{soc: 75}, {soc: 70}, {soc: 60}},
			metrics: []intervalMetrics{{}, {}},
		}
		assert.Nil(t, detectPlanNote(ctx, darkPath, darkTimeline, types.SystemStatus{BatterySOC: 75}, types.ActionReasonSufficientBattery, settings, base))

		// Already exporting solar
		sunnyTimeline := []planInterval{
			makeInterval(0, 1, 0.2998, 0.2948, 1.5, 0.4, 50),
			makeInterval(1, 4, 0.2075, 0.2025, 0.0, 1.0, 50),
		}
		exportingPath := &planPath{
			actions: []actionCandidate{{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeExport}, {batteryMode: types.BatteryModeLoad}},
			states:  []planState{{soc: 75}, {soc: 73}, {soc: 60}},
			metrics: []intervalMetrics{{solarExportKWH: 1.5}, {}},
		}
		assert.Nil(t, detectPlanNote(ctx, exportingPath, sunnyTimeline, types.SystemStatus{BatterySOC: 75}, types.ActionReasonDirectExport, settings, base))

		// Low-FIT TOU tariff (peak export $0.08 < min import $0.15): DirectSolarExport is never eligible
		lowFitTimeline := []planInterval{
			makeInterval(0, 1, 0.40, 0.08, 1.5, 0.4, 50),
			makeInterval(1, 4, 0.15, 0.03, 0.0, 1.0, 50),
		}
		lowFitPath := &planPath{
			actions: []actionCandidate{{batteryMode: types.BatteryModeLoad}, {batteryMode: types.BatteryModeLoad}},
			states:  []planState{{soc: 75}, {soc: 78}, {soc: 60}},
			metrics: []intervalMetrics{{}, {}},
		}
		assert.Nil(t, detectPlanNote(ctx, lowFitPath, lowFitTimeline, types.SystemStatus{BatterySOC: 75}, types.ActionReasonSufficientBattery, settings, base))

		// SolarModeExport scheduled later in same peak window + BatteryModeExport tail -> must not emit DeferredExport
		rampingTimeline := []planInterval{
			makeInterval(0, 1, 0.2998, 0.2948, 0.3, 0.4, 50),
			makeInterval(1, 2, 0.2998, 0.2948, 2.0, 0.8, 50),
			makeInterval(3, 1, 0.2998, 0.2948, 0.0, 0.4, 50),
			makeInterval(4, 4, 0.2075, 0.2025, 0.0, 1.0, 50),
		}
		rampingPath := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
				{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeExport},
				{batteryMode: types.BatteryModeExport, solarMode: types.SolarModeAny, targetSOC: 50},
				{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
			},
			states:  []planState{{soc: 75}, {soc: 74}, {soc: 65}, {soc: 50}, {soc: 50}},
			metrics: []intervalMetrics{{}, {}, {batExportKWH: 1.5}, {}},
		}
		assert.Nil(t, detectPlanNote(ctx, rampingPath, rampingTimeline, types.SystemStatus{BatterySOC: 75}, types.ActionReasonSufficientBattery, settings, base))

		// Pre-window import exceeds export rate -> hasScheduledExport must NOT falsely blame MinBatteryExportDifference
		invertedTimeline := []planInterval{
			makeInterval(0, 2, 0.30, 0.20, 0.0, 0.5, 50),
			makeInterval(2, 2, 0.25, 0.25, 0.0, 0.5, 50),
			makeInterval(4, 4, 0.10, 0.05, 0.0, 1.0, 50),
		}
		invertedPath := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeLoad},
				{batteryMode: types.BatteryModeExport, targetSOC: 50},
				{batteryMode: types.BatteryModeLoad},
			},
			states:  []planState{{soc: 78}, {soc: 75}, {soc: 50}, {soc: 50}},
			metrics: []intervalMetrics{{}, {batExportKWH: 1.5}, {}},
		}
		invertedSettings := types.Settings{
			GridChargeBatteries:                     true,
			GridExportBatteries:                     true,
			MinBatteryExportDifferenceDollarsPerKWH: 0.10,
		}
		assert.Nil(t, detectPlanNote(ctx, invertedPath, invertedTimeline, types.SystemStatus{BatterySOC: 78}, types.ActionReasonSufficientBattery, invertedSettings, base))
	})

	t.Run("DisabledByFeatureFlag", func(t *testing.T) {
		timeline := []planInterval{
			makeInterval(0, 2, 0.20, 0.19, 0.0, 1.0, 35),
			makeInterval(2, 4, 0.35, 0.30, 0.0, 4.0, 35),
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeLoad},
				{batteryMode: types.BatteryModeLoad},
			},
			states:  []planState{{soc: 35}, {soc: 35}, {soc: 35}},
			metrics: []intervalMetrics{{gridImportKWH: 1.0}, {gridImportKWH: 4.0}},
		}
		disabledCtx := ffPlanNotes.With(ctx, false)
		note := detectPlanNote(disabledCtx, path, timeline, types.SystemStatus{BatterySOC: 35}, types.ActionReasonBatteryAtReserve, types.Settings{GridChargeBatteries: true}, base)
		assert.Nil(t, note, "must return nil when planNotes feature flag is disabled")
	})
}
