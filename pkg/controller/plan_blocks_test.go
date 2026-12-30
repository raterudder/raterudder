package controller

import (
	"bytes"
	"context"
	"log/slog"
	"math"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildTimelineBlocks(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)
	baseSettings := types.Settings{
		OptimizationProfile: "balanced",
	}

	t.Run("AdaptiveBanding_ComEdHourlyPricing", func(t *testing.T) {
		t.Parallel()
		timeline := make([]planInterval, 48)
		for i := range 48 {
			ti := now.Add(time.Duration(i*30) * time.Minute)
			rate := 0.05 + 0.35*math.Sin(float64(i)/48.0*math.Pi)
			timeline[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(30 * time.Minute),
				durationHours:     0.5,
				importRate:        rate,
				exportRate:        rate * 0.9,
				batteryExportRate: rate * 0.9,
				solarKWH:          0.0,
				loadKWH:           0.5,
				minSOC:            20.0,
			}
		}

		blocks := buildTimelineBlocks(ctx, timeline, nil, baseSettings, types.SystemStatus{}, nil)
		assert.GreaterOrEqual(t, len(blocks), 4, "Should build at least 4 blocks")
		assert.LessOrEqual(t, len(blocks), 16, "Should coalesce to <= 16 blocks (target ~10)")

		totalIntervals := 0
		for _, b := range blocks {
			totalIntervals += (b.endIdx - b.startIdx + 1)
		}
		assert.Equal(t, 48, totalIntervals, "All intervals must be partitioned without gaps")
	})

	t.Run("HardBoundaries_VPP_Reserve", func(t *testing.T) {
		t.Parallel()
		timeline := make([]planInterval, 24)
		for i := range 24 {
			ti := now.Add(time.Duration(i) * time.Hour)
			minSOC := 20.0
			if i >= 12 {
				minSOC = 50.0 // Reserve change at i=12
			}
			timeline[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(1 * time.Hour),
				durationHours:     1.0,
				importRate:        0.15,
				exportRate:        0.12,
				batteryExportRate: 0.12,
				solarKWH:          0.0,
				loadKWH:           0.5,
				minSOC:            minSOC,
			}
		}

		vppDeadline := now.Add(6 * time.Hour)
		vppEvents := []vppAnchor{
			{eventStart: now.Add(4 * time.Hour), eventEnd: now.Add(6 * time.Hour), deadline: vppDeadline, mandatory: true},
		}

		blocks := buildTimelineBlocks(ctx, timeline, vppEvents, baseSettings, types.SystemStatus{}, nil)

		hasVPPBoundary := false
		hasReserveBoundary := false

		for _, b := range blocks {
			if b.endIdx == 3 || b.startIdx == 4 || b.endIdx == 5 || b.startIdx == 6 {
				hasVPPBoundary = true
			}
			if b.startIdx == 12 {
				hasReserveBoundary = true
			}
		}

		assert.True(t, hasVPPBoundary, "Must split block at VPP event boundary")
		assert.True(t, hasReserveBoundary, "Must split block at reserve change boundary")
	})

	t.Run("HardBoundaries_StepZeroActiveEV", func(t *testing.T) {
		t.Parallel()
		nightNow := time.Date(2026, 6, 15, 22, 0, 0, 0, time.UTC)
		evSettings := baseSettings
		evSettings.EVChargingStandby = true
		timelineEV := make([]planInterval, 6)
		for i := range 6 {
			ti := nightNow.Add(time.Duration(i*30) * time.Minute)
			timelineEV[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(30 * time.Minute),
				durationHours:     0.5,
				importRate:        0.15,
				exportRate:        0.12,
				batteryExportRate: 0.12,
				minSOC:            20.0,
			}
		}
		statusEV := types.SystemStatus{HomeKW: 9.5} // Large EV draw
		blocksEV := buildTimelineBlocks(ctx, timelineEV, nil, evSettings, statusEV, nil)
		if assert.Len(t, blocksEV, 2) {
			// Inclusive [0..0] is 1 period long (timelineEV[0]), and [1..5] covers the remaining 5 periods
			assert.Equal(t, 0, blocksEV[0].startIdx)
			assert.Equal(t, 0, blocksEV[0].endIdx, "Step 0 active EV charging must trigger its own 1-period block boundary")
			assert.InDelta(t, 0.5, blocksEV[0].durationHours, 1e-6)
			assert.Equal(t, 1, blocksEV[1].startIdx)
			assert.Equal(t, 5, blocksEV[1].endIdx)
		}
	})

	t.Run("HardBoundaries_NegativePrice", func(t *testing.T) {
		t.Parallel()
		timeline := make([]planInterval, 6)
		rates := []float64{0.10, 0.10, -0.02, -0.02, 0.10, 0.10}
		for i := range 6 {
			ti := now.Add(time.Duration(i*30) * time.Minute)
			timeline[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(30 * time.Minute),
				durationHours:     0.5,
				importRate:        rates[i],
				exportRate:        rates[i] * 0.9,
				batteryExportRate: rates[i] * 0.9,
				minSOC:            20.0,
			}
		}
		blocks := buildTimelineBlocks(ctx, timeline, nil, baseSettings, types.SystemStatus{}, nil)
		require.NotEmpty(t, blocks)
		hasNegativeBlock := false
		for _, b := range blocks {
			if b.startIdx == 2 && b.endIdx == 3 {
				hasNegativeBlock = true
				assert.LessOrEqual(t, b.maxImportRate, 0.0)
			}
		}
		assert.True(t, hasNegativeBlock, "Negative price intervals must form their own isolated timeline block")
	})

	t.Run("ExceedsTargetBlocks_LogsSplitCauses", func(t *testing.T) {
		t.Parallel()
		// Create 12 intervals with alternating reserve floors (20% and 50%) plus a negative price at interval 0
		// so that every interval boundary is a hard split and len(blocks) == 12 > targetTimelineBlocks (10).
		timeline := make([]planInterval, 12)
		for i := range 12 {
			ti := now.Add(time.Duration(i*30) * time.Minute)
			minSOC := 20.0
			if i%2 == 1 {
				minSOC = 50.0
			}
			rate := 0.15
			if i == 0 {
				rate = -0.05
			}
			timeline[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(30 * time.Minute),
				durationHours:     0.5,
				importRate:        rate,
				exportRate:        0.05,
				batteryExportRate: 0.05,
				minSOC:            minSOC,
			}
		}

		var logBuf bytes.Buffer
		debugCtx := log.With(ctx, slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
		blocks := buildTimelineBlocks(debugCtx, timeline, nil, baseSettings, types.SystemStatus{}, nil)
		assert.Len(t, blocks, 12)
		assert.Contains(t, logBuf.String(), "timeline blocks exceeded target count")
		assert.Contains(t, logBuf.String(), "initBlocksCount=12")
		assert.Contains(t, logBuf.String(), "finalBlocksCount=12")
		assert.Contains(t, logBuf.String(), "minSOC(20->50)")
	})

	t.Run("SecondPass_SplitsFlatRateDayWithAndWithoutSolar", func(t *testing.T) {
		t.Parallel()

		// 1. Flat-rate 24h timeline with daytime solar (09:00-16:00):
		// Second pass must split at solar start (09:00) and 1h-padded solar end (17:00) into 3 blocks.
		timelineSolar := make([]planInterval, 24)
		for i := range 24 {
			ti := now.Add(time.Duration(i) * time.Hour)
			solar := 0.0
			if i >= 9 && i <= 15 {
				solar = 2.0
			}
			timelineSolar[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(time.Hour),
				durationHours:     1.0,
				importRate:        0.12,
				exportRate:        0.05,
				batteryExportRate: 0.05,
				solarKWH:          solar,
				loadKWH:           0.8,
				minSOC:            20.0,
			}
		}
		var solarLogBuf bytes.Buffer
		solarDebugCtx := log.With(ctx, slog.New(slog.NewTextHandler(&solarLogBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
		blocksSolar := buildTimelineBlocks(solarDebugCtx, timelineSolar, nil, baseSettings, types.SystemStatus{}, nil)
		if assert.Len(t, blocksSolar, 3) {
			assert.Equal(t, 0, blocksSolar[0].startIdx)
			assert.Equal(t, 8, blocksSolar[0].endIdx, "Pre-solar block must end immediately before solar starts (idx 8 = 08:00-09:00)")
			assert.Equal(t, 9, blocksSolar[1].startIdx)
			assert.Equal(t, 16, blocksSolar[1].endIdx, "Solar block must include 1 hour after solar ends (idx 16 = 16:00-17:00)")
			assert.Equal(t, 17, blocksSolar[2].startIdx)
			assert.Equal(t, 23, blocksSolar[2].endIdx)
			assert.Contains(t, solarLogBuf.String(), "timeline blocks built")
			assert.Contains(t, solarLogBuf.String(), "initBlocksCount=1")
			assert.Contains(t, solarLogBuf.String(), "numSplitBlocks=1")
			assert.Contains(t, solarLogBuf.String(), "splitOnFirstSun=1")
			assert.Contains(t, solarLogBuf.String(), "splitOnLastSun=1")
			assert.Contains(t, solarLogBuf.String(), "finalBlocksCount=3")
		}

		// 2. Flat-rate 24h timeline without solar:
		// Second pass must split into 3 segments (an initial ~2h segment plus two halves).
		timelineNoSolar := make([]planInterval, 24)
		for i := range 24 {
			ti := now.Add(time.Duration(i) * time.Hour)
			timelineNoSolar[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(time.Hour),
				durationHours:     1.0,
				importRate:        0.12,
				exportRate:        0.05,
				batteryExportRate: 0.05,
				solarKWH:          0.0,
				loadKWH:           0.8,
				minSOC:            20.0,
			}
		}
		blocksNoSolar := buildTimelineBlocks(ctx, timelineNoSolar, nil, baseSettings, types.SystemStatus{}, nil)
		if assert.Len(t, blocksNoSolar, 3) {
			assert.InDelta(t, 2.0, blocksNoSolar[0].durationHours, 0.5)
			assert.Equal(t, 23, blocksNoSolar[2].endIdx)
		}

		// 3. Multi-block TOU horizon (3 initial blocks: 12h daytime Off-Peak 06:00-18:00, 4h On-Peak 18:00-22:00,
		// 8h overnight Off-Peak 22:00-06:00) where daytime solar exceeds load from 08:00-16:00 and drops below
		// load from 16:00-18:00. Second pass must split the 12h daytime Off-Peak block around the net-solar window.
		timelineTOU := make([]planInterval, 24)
		touStart := time.Date(2026, 6, 15, 6, 0, 0, 0, time.UTC)
		for i := range 24 {
			ti := touStart.Add(time.Duration(i) * time.Hour)
			rate := 0.12
			if i >= 12 && i < 16 {
				rate = 0.35 // 18:00-22:00 On-Peak
			}
			solar := 0.0
			if i >= 1 && i <= 10 {
				solar = 0.3 // Weak early/late sun at 07:00 and 16:00
			}
			if i >= 2 && i <= 9 {
				solar = 3.0 // Net-positive solar 08:00-16:00 (idx 2..9)
			}
			timelineTOU[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(time.Hour),
				durationHours:     1.0,
				importRate:        rate,
				exportRate:        0.05,
				batteryExportRate: 0.05,
				solarKWH:          solar,
				loadKWH:           1.0,
				minSOC:            20.0,
			}
		}
		blocksTOU := buildTimelineBlocks(ctx, timelineTOU, nil, baseSettings, types.SystemStatus{}, nil)
		if assert.Len(t, blocksTOU, 5) {
			assert.Equal(t, 0, blocksTOU[0].startIdx)
			assert.Equal(t, 1, blocksTOU[0].endIdx, "Pre-solar block must end immediately before significant solar starts (idx 0..1 = 06:00-08:00)")
			assert.Equal(t, 2, blocksTOU[1].startIdx)
			assert.Equal(t, 10, blocksTOU[1].endIdx, "Solar block must start at significant solar and include 1 hour after solar ends (idx 2..10 = 08:00-17:00)")
			assert.Equal(t, 11, blocksTOU[2].startIdx)
			assert.Equal(t, 11, blocksTOU[2].endIdx, "Post-solar block before Peak must cover the trailing dark hour (idx 11 = 17:00-18:00)")
		}
	})
}

func TestExpandBlockAction(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)
	settings := types.Settings{
		GridChargeBatteries: true,
		GridExportBatteries: true,
		GridExportSolar:     true,
		ManageTOUSchedules:  true,
		OptimizationProfile: "balanced",
	}
	state20 := planState{soc: 20.0, energyKWH: 13.5 * 0.20, capacityKWH: 13.5, time: now}
	state80 := planState{soc: 80.0, energyKWH: 13.5 * 0.80, capacityKWH: 13.5, time: now}

	t.Run("BlockCharge_PlacesWindowAtCheapest", func(t *testing.T) {
		t.Parallel()
		timeline := make([]planInterval, 6)
		rates := []float64{0.20, 0.20, 0.05, 0.05, 0.20, 0.20}
		for i := range 6 {
			ti := now.Add(time.Duration(i*20) * time.Minute)
			timeline[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(20 * time.Minute),
				durationHours:     1.0 / 3.0,
				importRate:        rates[i],
				exportRate:        rates[i] * 0.8,
				batteryExportRate: rates[i] * 0.8,
				solarKWH:          0.0,
				loadKWH:           0.2,
				minSOC:            20.0,
			}
		}
		block := timelineBlock{startIdx: 0, endIdx: 5, durationHours: 2.0, minSOC: 20.0, minImportRate: 0.05, avgImportRate: 0.15, maxImportRate: 0.20}

		acts := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionCharge, targetSOC: 30.0}, state20, timeline, nil, settings, types.SystemStatus{}, nil, nil)
		require.Len(t, acts, 6)

		hasChargeInCheapest := false
		for i := 2; i <= 3; i++ {
			if acts[i].batteryMode == types.BatteryModeChargeAny {
				hasChargeInCheapest = true
			}
		}
		assert.True(t, hasChargeInCheapest, "Charging must be placed in cheapest intervals (indices 2-3)")
		assert.Equal(t, types.BatteryModeStandby, acts[0].batteryMode, "More expensive interval 0 should be Standby")
	})

	t.Run("BlockCharge_BuffersBeforeBlockEndOnTies", func(t *testing.T) {
		t.Parallel()
		timeline := make([]planInterval, 6)
		for i := range 6 {
			ti := now.Add(time.Duration(i*20) * time.Minute)
			timeline[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(20 * time.Minute),
				durationHours:     1.0 / 3.0,
				importRate:        0.10,
				exportRate:        0.08,
				batteryExportRate: 0.08,
				solarKWH:          0.0,
				loadKWH:           0.2,
				minSOC:            20.0,
			}
		}
		block := timelineBlock{startIdx: 0, endIdx: 5, durationHours: 2.0, minSOC: 20.0, minImportRate: 0.10, avgImportRate: 0.10, maxImportRate: 0.10}

		acts := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionCharge, targetSOC: 30.0}, state20, timeline, nil, settings, types.SystemStatus{}, nil, nil)
		require.Len(t, acts, 6)

		assert.NotEqual(t, types.BatteryModeChargeAny, acts[5].batteryMode, "End-of-block buffering must leave interval at the end free")
	})

	t.Run("BlockCharge_StepZeroContinuity", func(t *testing.T) {
		t.Parallel()
		timeline := make([]planInterval, 4)
		for i := range 4 {
			ti := now.Add(time.Duration(i*20) * time.Minute)
			timeline[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(20 * time.Minute),
				durationHours:     1.0 / 3.0,
				importRate:        0.10,
				exportRate:        0.08,
				batteryExportRate: 0.08,
				solarKWH:          0.0,
				loadKWH:           0.2,
				minSOC:            20.0,
			}
		}
		block := timelineBlock{startIdx: 0, endIdx: 3, durationHours: 4.0 / 3.0, minSOC: 20.0, minImportRate: 0.10, avgImportRate: 0.10}
		lastAct := &types.Action{BatteryMode: types.BatteryModeChargeAny}

		acts := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionCharge, targetSOC: 30.0}, state20, timeline, nil, settings, types.SystemStatus{}, lastAct, nil)
		require.Len(t, acts, 4)
		assert.Equal(t, types.BatteryModeChargeAny, acts[0].batteryMode, "Step 0 must continue charging without interruption when rates are tied")

		// If step 0 rate turns higher than a later interval in the block, window search must pick the cheaper window
		timeline[0].importRate = 0.15
		timeline[1].importRate = 0.05
		actsCheaperLater := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionCharge, targetSOC: 30.0}, state20, timeline, nil, settings, types.SystemStatus{}, lastAct, nil)
		require.Len(t, actsCheaperLater, 4)
		assert.Equal(t, types.BatteryModeStandby, actsCheaperLater[0].batteryMode, "Must not lock onto step 0 when a later interval in the block is cheaper")
		assert.Equal(t, types.BatteryModeChargeAny, actsCheaperLater[1].batteryMode, "Must place charge in the cheaper interval")
	})

	t.Run("BlockExport_WithLoadPrefix_And_WithDirectSolarExportPrefix", func(t *testing.T) {
		t.Parallel()
		timeline := make([]planInterval, 4)
		for i := range 4 {
			ti := now.Add(time.Duration(i*20) * time.Minute)
			timeline[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(20 * time.Minute),
				durationHours:     1.0 / 3.0,
				importRate:        0.35,
				exportRate:        0.30,
				batteryExportRate: 0.30,
				solarKWH:          0.0,
				loadKWH:           0.5,
				minSOC:            20.0,
			}
		}
		block := timelineBlock{startIdx: 0, endIdx: 3, durationHours: 4.0 / 3.0, minSOC: 20.0, avgImportRate: 0.35, minExportRate: 0.30, maxExportRate: 0.30, minBatteryExportRate: 0.30, maxBatteryExportRate: 0.30}

		actsLoadPre := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionExport, targetSOC: 40.0, useSolarExportPrefix: false}, state80, timeline, nil, settings, types.SystemStatus{}, nil, nil)
		require.Len(t, actsLoadPre, 4)
		assert.Equal(t, types.BatteryModeLoad, actsLoadPre[0].batteryMode)
		assert.Equal(t, types.BatteryModeExport, actsLoadPre[3].batteryMode)

		timelineSolar := make([]planInterval, 4)
		copy(timelineSolar, timeline)
		for i := range 4 {
			timelineSolar[i].solarKWH = 2.0
		}
		actsDSEPre := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionExport, targetSOC: 60.0, useSolarExportPrefix: true}, state80, timelineSolar, nil, settings, types.SystemStatus{}, nil, nil)
		require.Len(t, actsDSEPre, 4)
		assert.Equal(t, types.BatteryModeLoad, actsDSEPre[0].batteryMode)
		assert.Equal(t, types.SolarModeExport, actsDSEPre[0].solarMode, "Prefix must run DirectSolarExport when enabled")
		assert.Equal(t, types.BatteryModeExport, actsDSEPre[3].batteryMode)
	})

	t.Run("BlockDirectSolarExport_BanksSolarBeforeExportingToSurvivePeak", func(t *testing.T) {
		t.Parallel()
		// 6-interval peak block: intervals 0..3 are sunny (2.5 kWh solar, 0.5 kWh load),
		// intervals 4..5 are dark evening peak (0.0 kWh solar, 1.5 kWh load).
		// Starting at 22% SOC (minSOC = 20%), the battery does not have enough charge to survive
		// intervals 4..5 if it exports all solar from interval 0. It must charge from solar in
		// BatteryModeLoad + SolarModeAny for the early intervals and then switch to SolarModeExport
		// for the remaining sunny intervals once enough energy is banked.
		timeline := make([]planInterval, 6)
		for i := range 6 {
			ti := now.Add(time.Duration(i*20) * time.Minute)
			solar := 2.5
			load := 0.5
			if i >= 4 {
				solar = 0.0
				load = 1.5
			}
			timeline[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(20 * time.Minute),
				durationHours:     1.0 / 3.0,
				importRate:        0.35,
				exportRate:        0.30,
				batteryExportRate: 0.30,
				solarKWH:          solar,
				loadKWH:           load,
				minSOC:            20.0,
			}
		}
		block := timelineBlock{
			startIdx:             0,
			endIdx:               5,
			durationHours:        2.0,
			minSOC:               20.0,
			avgImportRate:        0.35,
			maxExportRate:        0.30,
			minBatteryExportRate: 0.30,
			maxBatteryExportRate: 0.30,
		}
		stateLow := planState{soc: 22.0, energyKWH: 13.5 * 0.22, capacityKWH: 13.5, time: now}
		acts := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionDirectSolarExport, targetSOC: 20.0}, stateLow, timeline, nil, settings, types.SystemStatus{}, nil, nil)
		require.Len(t, acts, 6)
		assert.Equal(t, types.BatteryModeLoad, acts[0].batteryMode)
		assert.Equal(t, types.SolarModeAny, acts[0].solarMode, "Early interval must bank solar in SolarModeAny when battery cannot yet survive the peak block")
		assert.Equal(t, types.SolarModeExport, acts[3].solarMode, "Later sunny interval must switch to SolarModeExport once enough energy is banked to survive the block")
	})

	t.Run("BlockCharge_HeadroomClampedForSolarSurplus", func(t *testing.T) {
		t.Parallel()
		timeline := make([]planInterval, 8)
		for i := range 8 {
			ti := now.Add(time.Duration(i*30) * time.Minute)
			solar := 0.0
			if i >= 4 && i < 6 {
				solar = 3.0 // 3.0 kWh solar in intervals 4-5
			}
			timeline[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(30 * time.Minute),
				durationHours:     0.5,
				importRate:        0.10,
				exportRate:        0.08,
				batteryExportRate: 0.08,
				solarKWH:          solar,
				loadKWH:           0.2,
				minSOC:            20.0,
			}
		}
		vppEvents := []vppAnchor{
			{eventStart: now.Add(4 * time.Hour), eventEnd: now.Add(6 * time.Hour), deadline: now.Add(4 * time.Hour)},
		}
		block := timelineBlock{startIdx: 0, endIdx: 5, durationHours: 3.0, minSOC: 20.0, minImportRate: 0.10, avgImportRate: 0.10}
		acts := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionCharge, targetSOC: 100.0}, state20, timeline, vppEvents, settings, types.SystemStatus{}, nil, nil)
		require.Len(t, acts, 6)
		for _, act := range acts {
			if act.batteryMode == types.BatteryModeChargeAny {
				assert.Less(t, act.targetSOC, 100.0, "Pre-charge target must be clamped to reserve headroom for daytime solar surplus")
			}
		}
	})

	t.Run("ActiveEVCharging_LocksLoadIntoStandby_ButAllowsChargeToBypass", func(t *testing.T) {
		t.Parallel()
		// 3:00 AM timestamp (eligible for EV standby) with active EV load (10 kW)
		evTime := time.Date(2026, 6, 15, 3, 0, 0, 0, time.UTC)
		timeline := []planInterval{
			{
				startTime:         evTime,
				endTime:           evTime.Add(20 * time.Minute),
				durationHours:     1.0 / 3.0,
				importRate:        0.05,
				exportRate:        0.04,
				batteryExportRate: 0.04,
				solarKWH:          0.0,
				loadKWH:           3.33,
				minSOC:            20.0,
			},
		}
		block := timelineBlock{startIdx: 0, endIdx: 0, durationHours: 1.0 / 3.0, minSOC: 20.0, minImportRate: 0.05, avgImportRate: 0.05}
		evSettings := types.Settings{EVChargingStandby: true}
		evStatus := types.SystemStatus{HomeKW: 10.0}

		loadActs := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionLoad}, state80, timeline, nil, evSettings, evStatus, nil, nil)
		require.Len(t, loadActs, 1)
		assert.Equal(t, types.BatteryModeStandby, loadActs[0].batteryMode, "Load block must be overridden to Standby during active EV charging")
		assert.Equal(t, types.ActionReasonEVChargingStandby, loadActs[0].reason)

		chargeActs := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionCharge, targetSOC: 100.0}, state20, timeline, nil, evSettings, evStatus, nil, nil)
		require.Len(t, chargeActs, 1)
		assert.Equal(t, types.BatteryModeChargeAny, chargeActs[0].batteryMode, "Charge block must bypass EV charging standby when charging is required")
	})

	t.Run("ActiveEVCharging_UsesHistoryForAdaptiveThreshold", func(t *testing.T) {
		t.Parallel()
		evTime := time.Date(2026, 7, 10, 3, 0, 0, 0, time.UTC)
		timeline := []planInterval{
			{
				startTime:         evTime,
				endTime:           evTime.Add(20 * time.Minute),
				durationHours:     1.0 / 3.0,
				importRate:        0.05,
				exportRate:        0.04,
				batteryExportRate: 0.04,
				loadKWH:           1.87,
				minSOC:            20.0,
			},
		}
		block := timelineBlock{startIdx: 0, endIdx: 0, durationHours: 1.0 / 3.0, minSOC: 20.0, minImportRate: 0.05, avgImportRate: 0.05}
		evSettings := types.Settings{EVChargingStandby: true}

		// 7-day history with 11.2 kW 48A charger overnight sessions raises adaptive threshold to 6.8 / 5.4 kW.
		baseTime := evTime.AddDate(0, 0, -7).Truncate(24 * time.Hour)
		var history []types.EnergyStats
		for d := range 7 {
			for h := range 24 {
				load := 0.8
				if (d == 1 || d == 3) && (h == 1 || h == 2) {
					load = 11.2
				}
				history = append(history, types.EnergyStats{
					TSHourStart: baseTime.AddDate(0, 0, d).Add(time.Duration(h) * time.Hour),
					HomeKWH:     load,
				})
			}
		}

		// 5.6 kW mid-tier appliance is NOT EV charging once history raises the threshold.
		midLoadStatus := types.SystemStatus{HomeKW: 5.6}
		midActs := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionLoad}, state80, timeline, nil, evSettings, midLoadStatus, nil, history)
		require.Len(t, midActs, 1)
		assert.Equal(t, types.BatteryModeLoad, midActs[0].batteryMode, "5.6 kW load should stay in Load on a 48A charger site when history is passed")

		// 9.6 kW active EV draw IS overridden to EV Standby.
		highEVStatus := types.SystemStatus{HomeKW: 9.6}
		evActs := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionLoad}, state80, timeline, nil, evSettings, highEVStatus, nil, history)
		require.Len(t, evActs, 1)
		assert.Equal(t, types.BatteryModeStandby, evActs[0].batteryMode)
		assert.Equal(t, types.ActionReasonEVChargingStandby, evActs[0].reason)
	})

	t.Run("VPPPrepBlock_TransitionsFromChargeToStandbyMidBlock", func(t *testing.T) {
		t.Parallel()
		// 2-interval mandatory VPP preparation block (1 hour before eventStart) starting at 90% SOC:
		// Interval 0 charges the battery from 90% to 100% SOC (>= 99% vppMinFullCapacitySOC),
		// so Interval 1 must transition from ChargeAny ("VPP Prep emergency top-up.") to Standby ("VPP Standby Lock.").
		vppEventStart := now.Add(1 * time.Hour)
		vppEvents := []vppAnchor{
			{
				eventStart: vppEventStart,
				eventEnd:   vppEventStart.Add(2 * time.Hour),
				deadline:   vppEventStart.Add(-vppStandbyLeadTime),
				mandatory:  true,
				vppSoc:     20.0,
			},
		}
		timeline := []planInterval{
			{
				startTime:         now,
				endTime:           now.Add(30 * time.Minute),
				durationHours:     0.5,
				importRate:        0.15,
				exportRate:        0.05,
				batteryExportRate: 0.05,
				minSOC:            20.0,
			},
			{
				startTime:         now.Add(30 * time.Minute),
				endTime:           now.Add(60 * time.Minute),
				durationHours:     0.5,
				importRate:        0.15,
				exportRate:        0.05,
				batteryExportRate: 0.05,
				minSOC:            20.0,
			},
		}
		block := timelineBlock{startIdx: 0, endIdx: 1, durationHours: 1.0, minSOC: 20.0, minImportRate: 0.15, avgImportRate: 0.15}
		state90 := planState{soc: 90.0, energyKWH: 13.5 * 0.90, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}

		acts := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionLoad}, state90, timeline, vppEvents, settings, types.SystemStatus{}, nil, nil)
		require.Len(t, acts, 2)
		assert.Equal(t, types.BatteryModeChargeAny, acts[0].batteryMode, "Interval 0 at 90% SOC must perform VPP Prep emergency top-up")
		assert.Equal(t, types.ActionReasonVPPPrep, acts[0].reason)
		assert.Equal(t, types.BatteryModeStandby, acts[1].batteryMode, "Interval 1 after reaching 100% SOC must switch to VPP Standby Lock")
		assert.Equal(t, types.ActionReasonVPPPrep, acts[1].reason)
	})

	t.Run("BlockCharge_ReserveDeficitRecoveryHoldsStandbyAfterCharge", func(t *testing.T) {
		t.Parallel()
		timeline := make([]planInterval, 4)
		for i := range 4 {
			ti := now.Add(time.Duration(i*20) * time.Minute)
			timeline[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(20 * time.Minute),
				durationHours:     1.0 / 3.0,
				importRate:        0.12,
				exportRate:        0.05,
				batteryExportRate: 0.05,
				solarKWH:          0.0,
				loadKWH:           0.2,
				minSOC:            20.0,
			}
		}
		block := timelineBlock{startIdx: 0, endIdx: 3, durationHours: 4.0 / 3.0, minSOC: 20.0, minImportRate: 0.12, avgImportRate: 0.12, maxImportRate: 0.12}
		stateDeficit := planState{soc: 15.0, energyKWH: 13.5 * 0.15, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}

		acts := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionCharge, targetSOC: 20.0}, stateDeficit, timeline, nil, settings, types.SystemStatus{}, nil, nil)
		require.Len(t, acts, 4)
		assert.Equal(t, types.BatteryModeChargeAny, acts[0].batteryMode, "Interval 0 must recharge reserve deficit to minSOC")
		for i := 1; i < 4; i++ {
			assert.Equal(t, types.BatteryModeStandby, acts[i].batteryMode, "Non-charging intervals in blockActionCharge must hold in BatteryModeStandby")
		}
	})

	t.Run("DirectSolarExport_ManageTOUSchedules", func(t *testing.T) {
		t.Parallel()
		timeline := make([]planInterval, 3)
		for i := range 3 {
			ti := now.Add(time.Duration(i) * time.Hour)
			timeline[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(time.Hour),
				durationHours:     1.0,
				importRate:        0.35,
				exportRate:        0.25,
				batteryExportRate: 0.25,
				solarKWH:          4.0,
				loadKWH:           1.0,
				minSOC:            20.0,
			}
		}
		block := timelineBlock{startIdx: 0, endIdx: 2, durationHours: 3.0, minSOC: 20.0, minImportRate: 0.35, avgImportRate: 0.35, maxImportRate: 0.35, minExportRate: 0.25, maxExportRate: 0.25, minBatteryExportRate: 0.25, maxBatteryExportRate: 0.25}
		stateFull := planState{soc: 90.0, energyKWH: 13.5 * 0.90, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}

		// When ManageTOUSchedules is true, findSolarExportStartIdx returns (0, true) and DirectSolarExport exports solar.
		touSettings := settings
		touSettings.ManageTOUSchedules = true
		touSettings.GridExportSolar = true
		startIdx, found := findSolarExportStartIdx(block, stateFull, timeline, touSettings, types.SolarModeAny, 20.0, 0.90, nil)
		assert.True(t, found)
		assert.Equal(t, 0, startIdx)

		touActs := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionDirectSolarExport, targetSOC: 20.0}, stateFull, timeline, nil, touSettings, types.SystemStatus{}, nil, nil)
		require.Len(t, touActs, 3)
		for i := range 3 {
			assert.Equal(t, types.SolarModeExport, touActs[i].solarMode)
		}

		// When ManageTOUSchedules is false, findSolarExportStartIdx returns (0, false) and solar export is not scheduled.
		noTouSettings := touSettings
		noTouSettings.ManageTOUSchedules = false
		startIdxNoTOU, foundNoTOU := findSolarExportStartIdx(block, stateFull, timeline, noTouSettings, types.SolarModeAny, 20.0, 0.90, nil)
		assert.False(t, foundNoTOU)
		assert.Equal(t, 0, startIdxNoTOU)

		noTouActs := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionDirectSolarExport, targetSOC: 20.0}, stateFull, timeline, nil, noTouSettings, types.SystemStatus{}, nil, nil)
		require.Len(t, noTouActs, 3)
		for i := range 3 {
			assert.Equal(t, types.SolarModeAny, noTouActs[i].solarMode, "When ManageTOUSchedules is false, solar mode must fall back to default SolarModeAny")
		}

		// Trickle solar (< 0.5 kW minSignificantSolarKW, >= 0.05 kW minSolarGenerationKW) followed by dark evening:
		// Disallowed when initiating a new solar export, but sustained at step 0 when continuing an active SolarModeExport
		// session with SOC safely above minSOC + solarExportReserveMarginPct.
		trickleTimeline := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.35, exportRate: 0.25, batteryExportRate: 0.25, solarKWH: 0.25, loadKWH: 0.5, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.35, exportRate: 0.25, batteryExportRate: 0.25, solarKWH: 0.15, loadKWH: 0.5, minSOC: 20.0},
			{startTime: now.Add(2 * time.Hour), endTime: now.Add(3 * time.Hour), durationHours: 1.0, importRate: 0.35, exportRate: 0.25, batteryExportRate: 0.25, solarKWH: 0.0, loadKWH: 0.5, minSOC: 20.0},
		}
		_, foundFreshTrickle := findSolarExportStartIdx(block, stateFull, trickleTimeline, touSettings, types.SolarModeAny, 20.0, 0.90, nil)
		assert.False(t, foundFreshTrickle, "Trickle solar (< 0.5 kW) must not initiate a new DirectSolarExport without prior SolarModeExport")

		lastSolarExport := &types.Action{BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeExport}
		contIdx, foundContTrickle := findSolarExportStartIdx(block, stateFull, trickleTimeline, touSettings, types.SolarModeAny, 20.0, 0.90, lastSolarExport)
		assert.True(t, foundContTrickle, "Continuing SolarModeExport at block 0 must sustain export during overcast trickle solar (>= 0.05 kW)")
		assert.Equal(t, 0, contIdx)

		contActs := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionDirectSolarExport, targetSOC: 20.0}, stateFull, trickleTimeline, nil, touSettings, types.SystemStatus{}, lastSolarExport, nil)
		if assert.Len(t, contActs, 3) {
			for i := range 3 {
				assert.Equal(t, types.SolarModeExport, contActs[i].solarMode)
			}
		}

		// Near-reserve SOC (<= minSOC + 5%) must exit SolarModeExport even when continuing.
		stateNearReserve := planState{soc: 24.0, energyKWH: 13.5 * 0.24, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}
		_, foundLowSOC := findSolarExportStartIdx(block, stateNearReserve, trickleTimeline, touSettings, types.SolarModeAny, 20.0, 0.90, lastSolarExport)
		assert.False(t, foundLowSOC, "Continuing SolarModeExport must stop when SOC drops within solarExportReserveMarginPct of minSOC")

		// Zero solar after sunset (< minSolarGenerationKW) must exit SolarModeExport even when continuing.
		darkTimeline := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.35, exportRate: 0.25, batteryExportRate: 0.25, solarKWH: 0.0, loadKWH: 0.5, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.35, exportRate: 0.25, batteryExportRate: 0.25, solarKWH: 0.0, loadKWH: 0.5, minSOC: 20.0},
			{startTime: now.Add(2 * time.Hour), endTime: now.Add(3 * time.Hour), durationHours: 1.0, importRate: 0.35, exportRate: 0.25, batteryExportRate: 0.25, solarKWH: 0.0, loadKWH: 0.5, minSOC: 20.0},
		}
		_, foundDark := findSolarExportStartIdx(block, stateFull, darkTimeline, touSettings, types.SolarModeAny, 20.0, 0.90, lastSolarExport)
		assert.False(t, foundDark, "Post-sunset zero solar must exit SolarModeExport")
	})

	t.Run("Standby_PartialLoadDownToTargetSOCFloor", func(t *testing.T) {
		t.Parallel()
		// 4 intervals, each draining ~5% SOC (0.94868 kWh AC load on a 20 kWh pack at 90% RTE).
		timeline := make([]planInterval, 4)
		for i := range 4 {
			ti := now.Add(time.Duration(i*20) * time.Minute)
			timeline[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(20 * time.Minute),
				durationHours:     1.0 / 3.0,
				importRate:        0.20,
				exportRate:        0.15,
				batteryExportRate: 0.15,
				loadKWH:           0.94868,
				minSOC:            20.0,
			}
		}
		block := timelineBlock{startIdx: 0, endIdx: 3, durationHours: 4.0 / 3.0, minSOC: 20.0, minImportRate: 0.20, avgImportRate: 0.20, maxImportRate: 0.20}
		start45 := planState{soc: 45.0, energyKWH: 20.0 * 0.45, capacityKWH: 20.0, maxChargeKW: 10.0, maxDischargeKW: 10.0, time: now}

		// 1. Default targetSOC == 0 holds the entire block in BatteryModeStandby.
		fullStandbyActs := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionStandby}, start45, timeline, nil, settings, types.SystemStatus{}, nil, nil)
		require.Len(t, fullStandbyActs, 4)
		for i := range 4 {
			assert.Equal(t, types.BatteryModeStandby, fullStandbyActs[i].batteryMode)
		}

		// 2. targetSOC == 35.0% discharges in BatteryModeLoad for the first 2 intervals (45% -> 40% -> 35%)
		// and holds in BatteryModeStandby for the remaining 2 intervals.
		partialStandbyActs := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionStandby, targetSOC: 35.0}, start45, timeline, nil, settings, types.SystemStatus{}, nil, nil)
		if assert.Len(t, partialStandbyActs, 4) {
			assert.Equal(t, types.BatteryModeLoad, partialStandbyActs[0].batteryMode)
			assert.Equal(t, types.BatteryModeLoad, partialStandbyActs[1].batteryMode)
			assert.Equal(t, types.BatteryModeStandby, partialStandbyActs[2].batteryMode)
			assert.Equal(t, types.BatteryModeStandby, partialStandbyActs[3].batteryMode)
		}
	})

	t.Run("BlockCharge_ReserveDeficitStaysActiveUnderImportCapAndRespectsStandbyGuards", func(t *testing.T) {
		t.Parallel()
		// 3x20m block where 6.0 kW home load (2.0 kWh per 20m) saturates a 5.0 kW MaxGridImportKW cap,
		// preventing testState.soc from rising above 15.0% (< 20.0% minSOC).
		timeline := make([]planInterval, 3)
		for i := range 3 {
			ti := now.Add(time.Duration(i*20) * time.Minute)
			timeline[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(20 * time.Minute),
				durationHours:     1.0 / 3.0,
				importRate:        0.12,
				exportRate:        0.05,
				batteryExportRate: 0.05,
				loadKWH:           2.0,
				minSOC:            20.0,
			}
		}
		block := timelineBlock{startIdx: 0, endIdx: 2, durationHours: 1.0, minSOC: 20.0, minImportRate: 0.12, avgImportRate: 0.12, maxImportRate: 0.12}
		cappedDeficitState := planState{
			soc:             14.0,
			energyKWH:       13.5 * 0.14,
			capacityKWH:     13.5,
			maxChargeKW:     5.0,
			maxDischargeKW:  5.0,
			maxGridImportKW: 5.0,
			time:            now,
		}

		// 1. Eligible deficit recovery keeps ChargeAny across all intervals despite 0% simulated SOC gain.
		cappedActs := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionCharge, targetSOC: 20.0}, cappedDeficitState, timeline, nil, settings, types.SystemStatus{}, nil, nil)
		if assert.Len(t, cappedActs, 3) {
			for i := range 3 {
				assert.Equal(t, types.BatteryModeChargeAny, cappedActs[i].batteryMode, "Import-capped deficit recovery must keep ChargeAny at interval %d", i)
				assert.InDelta(t, 20.0, cappedActs[i].targetSOC, 0.01)
			}
		}

		// 2. Keep Standby when GridChargeBatteries is false.
		noGridCharge := settings
		noGridCharge.GridChargeBatteries = false
		noGridActs := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionCharge, targetSOC: 20.0}, cappedDeficitState, timeline, nil, noGridCharge, types.SystemStatus{}, nil, nil)
		if assert.Len(t, noGridActs, 3) {
			for i := range 3 {
				assert.Equal(t, types.BatteryModeStandby, noGridActs[i].batteryMode)
			}
		}

		// 3. Keep Standby when chargingDisabled is true (on state or status).
		disabledState := cappedDeficitState
		disabledState.chargingDisabled = true
		disabledActs := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionCharge, targetSOC: 20.0}, disabledState, timeline, nil, settings, types.SystemStatus{}, nil, nil)
		if assert.Len(t, disabledActs, 3) {
			for i := range 3 {
				assert.Equal(t, types.BatteryModeStandby, disabledActs[i].batteryMode)
			}
		}
		statusDisabledActs := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionCharge, targetSOC: 20.0}, cappedDeficitState, timeline, nil, settings, types.SystemStatus{BatteryChargingDisabled: true}, nil, nil)
		if assert.Len(t, statusDisabledActs, 3) {
			for i := range 3 {
				assert.Equal(t, types.BatteryModeStandby, statusDisabledActs[i].batteryMode)
			}
		}

		// 4. Keep Standby when choice.targetSOC does not exceed startState.soc + socTargetTolerancePct.
		lowTargetActs := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionCharge, targetSOC: 14.0}, cappedDeficitState, timeline, nil, settings, types.SystemStatus{}, nil, nil)
		if assert.Len(t, lowTargetActs, 3) {
			for i := range 3 {
				assert.Equal(t, types.BatteryModeStandby, lowTargetActs[i].batteryMode)
			}
		}
	})

	t.Run("BlockCharge_PurePreHeatDoesNotCollapseToStandby", func(t *testing.T) {
		t.Parallel()
		// 57-minute cheap block (3 intervals) < 60-minute preHeatRemainingHours -> SOC does not rise in the block,
		// but preHeatRemainingHours drops from 1.0h to ~0.05h. expandBlockAction must keep ChargeAny with a real targetSOC.
		shortTL := make([]planInterval, 3)
		for i := range 3 {
			ti := now.Add(time.Duration(i*19) * time.Minute)
			shortTL[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(19 * time.Minute),
				durationHours:     19.0 / 60.0,
				importRate:        0.1035,
				exportRate:        0.0671,
				batteryExportRate: 0.0671,
				loadKWH:           0.4,
				minSOC:            20.0,
				tempC:             -2.0,
				hasTemp:           true,
			}
		}
		shortBlock := timelineBlock{startIdx: 0, endIdx: 2, durationHours: 57.0 / 60.0, minSOC: 20.0, minImportRate: 0.1035, avgImportRate: 0.1035, maxImportRate: 0.1035}
		hm := BatteryHeaterModel{Detected: true, HasHeater: true, TriggerTempC: 5.5, PeakPowerKW: 0.45, PreHeatStallHours: 1.0}
		coldState := planState{
			soc:                   46.0,
			energyKWH:             30.0 * 0.46,
			capacityKWH:           30.0,
			maxChargeKW:           16.0,
			maxDischargeKW:        16.0,
			heaterModel:           hm,
			preHeatRemainingHours: 1.0,
			idleColdHours:         6.0,
			time:                  now,
		}
		acts := expandBlockAction(nil, nil, shortBlock, blockActionChoice{actionType: blockActionCharge, targetSOC: 60.0}, coldState, shortTL, nil, settings, types.SystemStatus{}, nil, nil)
		if assert.Len(t, acts, 3) {
			for i := range 3 {
				assert.Equal(t, types.BatteryModeChargeAny, acts[i].batteryMode, "pure pre-heat interval %d must stay ChargeAny", i)
				assert.InDelta(t, 60.0, acts[i].targetSOC, 1e-6, "pure pre-heat must dispatch choice.targetSOC, not startSOC")
			}
		}

		// When GridChargeBatteries is false, pure pre-heat must still collapse to Standby.
		noGrid := settings
		noGrid.GridChargeBatteries = false
		noGridActs := expandBlockAction(nil, nil, shortBlock, blockActionChoice{actionType: blockActionCharge, targetSOC: 60.0}, coldState, shortTL, nil, noGrid, types.SystemStatus{}, nil, nil)
		if assert.Len(t, noGridActs, 3) {
			for i := range 3 {
				assert.Equal(t, types.BatteryModeStandby, noGridActs[i].batteryMode)
			}
		}

		// When inReserveDeficit is true on a pure pre-heat block, all intervals stay ChargeAny from startIdx.
		deficitState := coldState
		deficitState.soc = 15.0
		deficitState.energyKWH = 30.0 * 0.15
		deficitActs := expandBlockAction(nil, nil, shortBlock, blockActionChoice{actionType: blockActionCharge, targetSOC: 60.0}, deficitState, shortTL, nil, settings, types.SystemStatus{}, nil, nil)
		if assert.Len(t, deficitActs, 3) {
			for i := range 3 {
				assert.Equal(t, types.BatteryModeChargeAny, deficitActs[i].batteryMode)
			}
		}

		// Near-pure pre-heat (testState.soc barely above startSOC+0.5%) must not break early or cap
		// ChargeToSOC at ~46.6%; it must use all L intervals and keep choice.targetSOC (60%).
		nearPureState := coldState
		nearPureState.preHeatRemainingHours = 54.0 / 60.0 // 54m stall in 57m block -> ~3m charging (~+2.5% or +0.6% at lower maxChargeKW)
		nearPureState.maxChargeKW = 4.0
		nearPureActs := expandBlockAction(nil, nil, shortBlock, blockActionChoice{actionType: blockActionCharge, targetSOC: 60.0}, nearPureState, shortTL, nil, settings, types.SystemStatus{}, nil, nil)
		if assert.Len(t, nearPureActs, 3) {
			for i := range 3 {
				assert.Equal(t, types.BatteryModeChargeAny, nearPureActs[i].batteryMode, "near-pure pre-heat interval %d must stay ChargeAny", i)
				assert.InDelta(t, 60.0, nearPureActs[i].targetSOC, 1e-6, "near-pure pre-heat must preserve choice.targetSOC for hardware dispatch")
			}
		}

		// When Standby alone clears preHeatRemainingHours (ambient thaw above TriggerTempC) and no
		// SOC can be added, K=0 emits all Standby rather than a pointless K=1 ChargeAny.
		thawTL := make([]planInterval, 3)
		copy(thawTL, shortTL)
		for i := range thawTL {
			thawTL[i].tempC = 10.0
		}
		zeroChargeState := coldState
		zeroChargeState.maxChargeKW = 0.0
		thawActs := expandBlockAction(nil, nil, shortBlock, blockActionChoice{actionType: blockActionCharge, targetSOC: 60.0}, zeroChargeState, thawTL, nil, settings, types.SystemStatus{}, nil, nil)
		if assert.Len(t, thawActs, 3) {
			for i := range 3 {
				assert.Equal(t, types.BatteryModeStandby, thawActs[i].batteryMode, "Standby-only thaw must not emit pointless ChargeAny")
			}
		}
	})

	t.Run("BlockCharge_ReserveDeficitReachesMinSOCBeforeBreakingOnSolarPeakAndPreservesDeferral", func(t *testing.T) {
		t.Parallel()
		// 1. Late-block solar reaches 100% SOC (peakReached == 100%), while starting at 15% SOC below a 50% minSOC.
		// On a 13.5 kWh battery at 5 kW (30m steps), K=1 only reaches ~32.5% SOC (< 48.95%), whereas K=2 reaches ~50% SOC.
		// expandBlockAction must not break at K=1 on peakReached, and must stop at K=2 so intervals 2..5 stay in Standby for solar.
		sunnyTimeline := make([]planInterval, 6)
		for i := range 6 {
			ti := now.Add(time.Duration(i*30) * time.Minute)
			solar := 0.0
			if i >= 4 {
				solar = 5.0
			}
			sunnyTimeline[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(30 * time.Minute),
				durationHours:     0.5,
				importRate:        0.10,
				exportRate:        0.05,
				batteryExportRate: 0.05,
				solarKWH:          solar,
				loadKWH:           0.2,
				minSOC:            50.0,
			}
		}
		sunnyBlock := timelineBlock{startIdx: 0, endIdx: 5, durationHours: 3.0, minSOC: 50.0, minImportRate: 0.10, avgImportRate: 0.10, maxImportRate: 0.10}
		deficit14 := planState{soc: 14.0, energyKWH: 13.5 * 0.14, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}
		sunnyDeficit := planState{soc: 15.0, energyKWH: 13.5 * 0.15, capacityKWH: 13.5, maxChargeKW: 6.5, maxDischargeKW: 5.0, time: now}

		sunnyActs := expandBlockAction(nil, nil, sunnyBlock, blockActionChoice{actionType: blockActionCharge, targetSOC: 100.0}, sunnyDeficit, sunnyTimeline, nil, settings, types.SystemStatus{}, nil, nil)
		if assert.Len(t, sunnyActs, 6) {
			assert.Equal(t, types.BatteryModeChargeAny, sunnyActs[0].batteryMode)
			assert.Equal(t, types.BatteryModeChargeAny, sunnyActs[1].batteryMode, "Must continue charging through interval 1 until minSOC (50%%) is reached despite late-block solar hitting 100%%")
			assert.Equal(t, types.BatteryModeStandby, sunnyActs[2].batteryMode, "Once minSOC is reached and late-block solar hits 100%%, remaining intervals hold in Standby for solar")
		}

		// 2. Single-period deferral preserved when step 1 is cheaper within chargeCompletionBufferDuration and reaches minSOC.
		deferTimeline := []planInterval{
			{startTime: now, endTime: now.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.20, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.2, minSOC: 20.0},
			{startTime: now.Add(20 * time.Minute), endTime: now.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.05, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.2, minSOC: 20.0},
			{startTime: now.Add(40 * time.Minute), endTime: now.Add(60 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.05, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.2, minSOC: 20.0},
		}
		deferBlock := timelineBlock{startIdx: 0, endIdx: 2, durationHours: 1.0, minSOC: 20.0, minImportRate: 0.05, avgImportRate: 0.10, maxImportRate: 0.20}
		deferActs := expandBlockAction(nil, nil, deferBlock, blockActionChoice{actionType: blockActionCharge, targetSOC: 20.0}, deficit14, deferTimeline, nil, settings, types.SystemStatus{}, nil, nil)
		if assert.Len(t, deferActs, 3) {
			assert.Equal(t, types.BatteryModeStandby, deferActs[0].batteryMode, "Step 0 may defer 20 minutes to capture cheaper step 1 rate")
			assert.Equal(t, types.BatteryModeChargeAny, deferActs[1].batteryMode, "Step 1 must recharge to minSOC")
			assert.Equal(t, types.BatteryModeStandby, deferActs[2].batteryMode)
		}

		// 2b. Sub-minute boundary sliver at step 0 with cheaper step 1: defers when initialWait == 0,
		// but charges immediately at step 0 when lastAction already exhausted the 20-minute deficit wait.
		sliverStart := now.Add(-45 * time.Second)
		sliverTimeline := []planInterval{
			{startTime: sliverStart, endTime: now, durationHours: 45.0 / 3600.0, importRate: 0.13, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.02, minSOC: 20.0},
			{startTime: now, endTime: now.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.10, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.2, minSOC: 20.0},
			{startTime: now.Add(20 * time.Minute), endTime: now.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.10, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.2, minSOC: 20.0},
		}
		sliverBlock := timelineBlock{startIdx: 0, endIdx: 2, durationHours: 45.0/3600.0 + 2.0/3.0, minSOC: 20.0, minImportRate: 0.10, avgImportRate: 0.11, maxImportRate: 0.13}
		deficitAtSliver := deficit14
		deficitAtSliver.time = sliverStart

		freshSliverActs := expandBlockAction(nil, nil, sliverBlock, blockActionChoice{actionType: blockActionCharge, targetSOC: 20.0}, deficitAtSliver, sliverTimeline, nil, settings, types.SystemStatus{}, nil, nil)
		if assert.Len(t, freshSliverActs, 3) {
			assert.Equal(t, types.BatteryModeStandby, freshSliverActs[0].batteryMode, "Fresh deficit with initialWait == 0 may defer across 45s sliver")
			assert.Equal(t, types.BatteryModeChargeAny, freshSliverActs[1].batteryMode)
		}

		exhaustedLastAct := &types.Action{
			Timestamp:    sliverStart.Add(-20 * time.Minute),
			BatteryMode:  types.BatteryModeStandby,
			ReserveSOC:   20.0,
			SystemStatus: types.SystemStatus{BatterySOC: 14.0},
		}
		exhaustedSliverActs := expandBlockAction(nil, nil, sliverBlock, blockActionChoice{actionType: blockActionCharge, targetSOC: 20.0}, deficitAtSliver, sliverTimeline, nil, settings, types.SystemStatus{}, exhaustedLastAct, nil)
		if assert.Len(t, exhaustedSliverActs, 3) {
			assert.Equal(t, types.BatteryModeChargeAny, exhaustedSliverActs[0].batteryMode, "Exhausted 20m initialWait must charge immediately on 45s step-0 sliver")
		}

		// 3. Continuous ChargeAny across all intervals when inverter limits prevent reaching minSOC inside the block.
		unreachTimeline := make([]planInterval, 3)
		copy(unreachTimeline, deferTimeline)
		for i := range unreachTimeline {
			unreachTimeline[i].minSOC = 80.0
		}
		unreachBlock := timelineBlock{startIdx: 0, endIdx: 2, durationHours: 1.0, minSOC: 80.0, minImportRate: 0.05, avgImportRate: 0.10, maxImportRate: 0.20}
		largePackDeficit := planState{soc: 15.0, energyKWH: 27.0 * 0.15, capacityKWH: 27.0, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}
		unreachActs := expandBlockAction(nil, nil, unreachBlock, blockActionChoice{actionType: blockActionCharge, targetSOC: 80.0}, largePackDeficit, unreachTimeline, nil, settings, types.SystemStatus{}, nil, nil)
		if assert.Len(t, unreachActs, 3) {
			for i := range 3 {
				assert.Equal(t, types.BatteryModeChargeAny, unreachActs[i].batteryMode, "Inverter-limited unreachable minSOC must keep continuous ChargeAny at interval %d", i)
			}
		}
	})

	t.Run("FusedExpandAndStepInto_ReusesScratchAndMatchesExpandBlockPlan", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		rates := []float64{0.06, 0.05, 0.06, 0.14, 0.14, 0.14, 0.35, 0.40, 0.35}
		solars := []float64{0.0, 0.0, 0.0, 1.5, 1.8, 1.2, 0.2, 0.0, 0.0}
		timeline := make([]planInterval, len(rates))
		for i := range rates {
			ti := now.Add(time.Duration(i*20) * time.Minute)
			timeline[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(20 * time.Minute),
				durationHours:     1.0 / 3.0,
				importRate:        rates[i],
				exportRate:        rates[i] - 0.02,
				batteryExportRate: rates[i] - 0.02,
				solarKWH:          solars[i],
				loadKWH:           0.4,
				minSOC:            20.0,
			}
		}
		blocks := buildTimelineBlocks(ctx, timeline, nil, settings, types.SystemStatus{}, nil)
		require.GreaterOrEqual(t, len(blocks), 3)

		choices := make([]blockActionChoice, len(blocks))
		choices[0] = blockActionChoice{actionType: blockActionCharge, targetSOC: 85.0}
		for b := 1; b < len(blocks)-1; b++ {
			choices[b] = blockActionChoice{actionType: blockActionStandby, targetSOC: 60.0}
		}
		choices[len(blocks)-1] = blockActionChoice{actionType: blockActionExport, targetSOC: 25.0, useSolarExportPrefix: true}

		initSt := planState{soc: 35.0, energyKWH: 13.5 * 0.35, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}
		effRT := resolveRoundTripEfficiency(settings.GetOptimizationParams().RoundTripEfficiency, types.SystemStatus{})

		wantActs := expandBlockPlan(choices, blocks, initSt, timeline, nil, settings, types.SystemStatus{}, nil, effRT, nil)
		_, _, wantStates, wantMetrics := scoreCandidateTrajectory(wantActs, timeline, initSt, nil, postHorizonValuation{}, settings, effRT)

		scratch := newPlanSearchScratch(len(timeline), len(blocks))
		firstActsPtr := &scratch.trialActions[:1][0]
		firstStatesPtr := &scratch.trialStates[:1][0]
		firstMetricsPtr := &scratch.trialMetrics[:1][0]

		gotActs, gotStates, gotMetrics := expandAndStepBlockPlanInto(scratch, choices, blocks, initSt, timeline, nil, settings, types.SystemStatus{}, nil, effRT, nil)
		assert.Equal(t, wantActs, gotActs)
		assert.Equal(t, wantStates, gotStates)
		assert.Equal(t, wantMetrics, gotMetrics)
		if assert.NotEmpty(t, gotActs) && assert.NotEmpty(t, gotStates) && assert.NotEmpty(t, gotMetrics) {
			assert.Same(t, firstActsPtr, &gotActs[0], "expandAndStepBlockPlanInto must reuse scratch.trialActions backing array")
			assert.Same(t, firstStatesPtr, &gotStates[0], "expandAndStepBlockPlanInto must reuse scratch.trialStates backing array")
			assert.Same(t, firstMetricsPtr, &gotMetrics[0], "expandAndStepBlockPlanInto must reuse scratch.trialMetrics backing array")
		}
	})

	t.Run("ColdExposedOvernightBlockFrontLoadsChargingWhileWarm", func(t *testing.T) {
		now := time.Date(2026, 12, 20, 21, 0, 0, 0, time.UTC)
		settings := types.Settings{
			GridChargeBatteries: true,
			MinBatterySOC:       20.0,
		}
		// 9-hour flat-rate overnight block (27 x 20m intervals) cooling from 0°C at 21:00 to -5°C at 06:00.
		timeline := make([]planInterval, 27)
		for i := range timeline {
			tempC := 0.0 - 5.0*float64(i)/26.0
			timeline[i] = planInterval{
				startTime:     now.Add(time.Duration(i*20) * time.Minute),
				endTime:       now.Add(time.Duration((i+1)*20) * time.Minute),
				durationHours: 1.0 / 3.0,
				importRate:    0.10,
				exportRate:    0.05,
				minSOC:        20.0,
				loadKWH:       0.5,
				tempC:         tempC,
				hasTemp:       true,
				tempMin6hC:    tempC,
				hasTempMin6h:  true,
			}
		}
		block := timelineBlock{
			startIdx:      0,
			endIdx:        26,
			avgImportRate: 0.10,
			minSOC:        20.0,
		}
		choice := blockActionChoice{actionType: blockActionCharge, targetSOC: 70.0}

		// Cold-exposed site (heaterModel.Detected=true) entering warm -> front-loads at index 0 (21:00).
		coldSiteState := planState{
			time:           now,
			soc:            40.0,
			energyKWH:      12.0,
			capacityKWH:    30.0,
			maxChargeKW:    15.0,
			maxDischargeKW: 15.0,
			heaterModel: BatteryHeaterModel{
				Detected:                 true,
				HasHeater:                true,
				TriggerTempC:             5.0,
				PeakPowerKW:              0.80,
				PreHeatStallHours:        1.0,
				PreHeatStallSubZeroHours: 1.0,
				PreHeatStallColdHours:    0.5,
			},
			planStartTime: now,
		}
		coldActs := expandBlockAction(nil, nil, block, choice, coldSiteState, timeline, nil, settings, types.SystemStatus{}, nil, nil)
		assert.Equal(t, types.BatteryModeChargeAny, coldActs[0].batteryMode, "cold-exposed overnight block should front-load charging at 21:00 before cold soak")

		// Warming daytime cold block (-4°C -> +6°C) should place charging in the warmest window with margin, even if step 0 has BatteryUnderTemp.
		warmTimeline := make([]planInterval, 18) // 6 hours at 20m
		for i := range 18 {
			ti := now.Add(time.Duration(i*20) * time.Minute)
			tempC := -4.0 + 10.0*(float64(i)/17.0)
			warmTimeline[i] = planInterval{
				startTime:     ti,
				endTime:       ti.Add(20 * time.Minute),
				durationHours: 1.0 / 3.0,
				importRate:    0.10,
				exportRate:    0.05,
				minSOC:        20.0,
				tempC:         tempC,
				hasTemp:       true,
			}
		}
		warmBlock := timelineBlock{startIdx: 0, endIdx: 17, durationHours: 6.0, minSOC: 20.0, minImportRate: 0.10, avgImportRate: 0.10, maxImportRate: 0.10}
		warmActs := expandBlockAction(nil, nil, warmBlock, choice, coldSiteState, warmTimeline, nil, settings, types.SystemStatus{BatteryUnderTemp: true}, nil, nil)
		assert.NotEqual(t, types.BatteryModeChargeAny, warmActs[0].batteryMode, "warming cold block should wait for warmer window rather than front-loading at -4°C")
		assert.NotEqual(t, types.BatteryModeChargeAny, warmActs[17].batteryMode, "warming cold block should leave completion margin before block end")

		// Indoor site (heaterModel.Detected=false) -> preserves just-in-time tail placement.
		indoorState := coldSiteState
		indoorState.heaterModel = BatteryHeaterModel{}
		indoorActs := expandBlockAction(nil, nil, block, choice, indoorState, timeline, nil, settings, types.SystemStatus{}, nil, nil)
		assert.Equal(t, types.BatteryModeStandby, indoorActs[0].batteryMode, "indoor site should keep just-in-time charging at end of overnight block")
	})

	t.Run("Charge100UsesTightStopTolerance", func(t *testing.T) {
		t.Parallel()
		// Starting at 76.1% on a 13.5 kWh battery with 10 kW charge (~23.4% SOC per 20m at 94.87% one-way eff),
		// K=1 reaches ~99.5% (within the general 0.5% socTargetTolerancePct, but short of 100%).
		// When targeting 100%, expandBlockAction must use a second interval in the same block to reach 100.0%.
		t0 := time.Date(2026, 10, 19, 19, 0, 0, 0, time.UTC)
		tl := []planInterval{
			{startTime: t0, endTime: t0.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.06, exportRate: 0.02, loadKWH: 0.17, minSOC: 20.0},
			{startTime: t0.Add(20 * time.Minute), endTime: t0.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.06, exportRate: 0.02, loadKWH: 0.17, minSOC: 20.0},
			{startTime: t0.Add(40 * time.Minute), endTime: t0.Add(60 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.06, exportRate: 0.02, loadKWH: 0.17, minSOC: 20.0},
		}
		block := timelineBlock{startIdx: 0, endIdx: 2, durationHours: 1.0, minSOC: 20.0, minImportRate: 0.06, avgImportRate: 0.06, maxImportRate: 0.06}
		st := planState{
			time:           t0,
			soc:            76.1,
			energyKWH:      13.5 * 0.761,
			capacityKWH:    13.5,
			maxChargeKW:    10.0,
			maxDischargeKW: 5.0,
		}
		cfg := types.Settings{GridChargeBatteries: true, OptimizationProfile: "balanced"}
		acts := expandBlockAction(nil, nil, block, blockActionChoice{actionType: blockActionCharge, targetSOC: 100.0}, st, tl, nil, cfg, types.SystemStatus{}, nil, nil)
		require.Len(t, acts, 3)
		chargeCount := 0
		for _, a := range acts {
			if a.batteryMode == types.BatteryModeChargeAny {
				chargeCount++
			}
		}
		assert.Equal(t, 2, chargeCount, "Charge(100%) must use 2 intervals to finish to 100.0% rather than stopping at ~99.5%")
	})
}

func TestIsBlockActionAllowed(t *testing.T) {
	t.Parallel()

	settings := types.Settings{
		GridChargeBatteries: true,
		GridExportBatteries: true,
		GridExportSolar:     true,
		ManageTOUSchedules:  true,
		OptimizationProfile: "balanced",
	}
	var vppEvents []vppAnchor
	postHorizon := postHorizonValuation{}
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	blockCheap := timelineBlock{
		startIdx:       0,
		endIdx:         2,
		minImportRate:  0.05,
		avgImportRate:  0.05,
		maxImportRate:  0.05,
		minSOC:         20.0,
		durationHours:  1.0,
		isLowestPrice:  true,
		isHighestPrice: false,
	}
	blockExpensive := timelineBlock{
		startIdx:             3,
		endIdx:               5,
		minImportRate:        0.40,
		avgImportRate:        0.40,
		maxImportRate:        0.40,
		minExportRate:        0.35,
		maxExportRate:        0.35,
		minBatteryExportRate: 0.35,
		maxBatteryExportRate: 0.35,
		minSOC:               20.0,
		durationHours:        1.0,
		netSolarKWH:          5.0,
		isLowestPrice:        false,
		isHighestPrice:       true,
	}
	blocks := []timelineBlock{blockCheap, blockExpensive}
	baseTimeline := make([]planInterval, 6)
	for i := range 6 {
		ti := now.Add(time.Duration(i*20) * time.Minute)
		imp := 0.05
		exp := 0.04
		solar := 0.0
		if i >= 3 {
			imp = 0.40
			exp = 0.35
			solar = 2.0
		}
		baseTimeline[i] = planInterval{
			startTime:         ti,
			endTime:           ti.Add(20 * time.Minute),
			durationHours:     1.0 / 3.0,
			importRate:        imp,
			exportRate:        exp,
			batteryExportRate: exp,
			solarKWH:          solar,
			loadKWH:           0.3,
			minSOC:            20.0,
		}
	}

	t.Run("Charge_AllowedWhenArbitrageAhead", func(t *testing.T) {
		t.Parallel()
		state := planState{soc: 25.0, capacityKWH: 13.5, time: now}
		allowed := isBlockActionAllowed(0, blockCheap, blockActionChoice{actionType: blockActionCharge, targetSOC: 100}, blocks, state, vppEvents, postHorizon, settings, types.SystemStatus{}, baseTimeline, nil)
		assert.True(t, allowed, "Charging in cheap block should be allowed when expensive block is ahead")

		// Verify arbitrageGatePerKWH is compared against the raw (non-RTE-adjusted) rate difference:
		// Block 0 import = $0.20, Block 1 import = $0.25, MinArbitrageDifference = $0.05 (raw spread = $0.05 >= $0.05).
		arbSettings := settings
		arbSettings.MinArbitrageDifferenceDollarsPerKWH = 0.05
		b0 := timelineBlock{startIdx: 0, endIdx: 2, minImportRate: 0.20, avgImportRate: 0.20, maxImportRate: 0.20, minSOC: 20.0, durationHours: 1.0, isLowestPrice: true}
		b1 := timelineBlock{startIdx: 3, endIdx: 5, minImportRate: 0.25, avgImportRate: 0.25, maxImportRate: 0.25, minSOC: 20.0, durationHours: 1.0, isHighestPrice: true}
		assert.True(t, isBlockActionAllowed(0, b0, blockActionChoice{actionType: blockActionCharge, targetSOC: 100}, []timelineBlock{b0, b1}, state, nil, postHorizonValuation{knownPostHorizonRate: 0.20}, arbSettings, types.SystemStatus{}, baseTimeline, nil),
			"Arbitrage gate must compare raw rate spread ($0.25 - $0.20 = $0.05 >= $0.05) without dividing import rate by RTE")
	})

	t.Run("Charge_DisallowedWhenGridChargeDisabled", func(t *testing.T) {
		t.Parallel()
		noGridCharge := settings
		noGridCharge.GridChargeBatteries = false
		state := planState{soc: 25.0, capacityKWH: 13.5, time: now}
		allowed := isBlockActionAllowed(0, blockCheap, blockActionChoice{actionType: blockActionCharge, targetSOC: 100}, blocks, state, vppEvents, postHorizon, noGridCharge, types.SystemStatus{}, baseTimeline, nil)
		assert.False(t, allowed, "Charging must be disallowed when GridChargeBatteries is false")
	})

	t.Run("Charge_DisallowedInHighestPriceBlock", func(t *testing.T) {
		t.Parallel()
		state := planState{soc: 25.0, capacityKWH: 13.5, time: now}
		allowed := isBlockActionAllowed(1, blockExpensive, blockActionChoice{actionType: blockActionCharge, targetSOC: 100}, blocks, state, vppEvents, postHorizon, settings, types.SystemStatus{}, baseTimeline, nil)
		assert.False(t, allowed, "Charging must be disallowed in the highest price block")
	})

	t.Run("Export_AllowedWhenProfitableAndAboveMinSOC", func(t *testing.T) {
		t.Parallel()
		state := planState{soc: 80.0, capacityKWH: 13.5, time: now}
		allowed := isBlockActionAllowed(1, blockExpensive, blockActionChoice{actionType: blockActionExport, targetSOC: 20.0}, blocks, state, vppEvents, postHorizon, settings, types.SystemStatus{}, baseTimeline, nil)
		assert.True(t, allowed, "Export should be allowed in expensive block with high SOC")
	})

	t.Run("Export_DisallowedInLowestPriceBlock", func(t *testing.T) {
		t.Parallel()
		state := planState{soc: 80.0, capacityKWH: 13.5, time: now}
		allowed := isBlockActionAllowed(0, blockCheap, blockActionChoice{actionType: blockActionExport, targetSOC: 20.0}, blocks, state, vppEvents, postHorizon, settings, types.SystemStatus{}, baseTimeline, nil)
		assert.False(t, allowed, "Export must be disallowed in lowest price block")
	})

	t.Run("Export_DisallowedWhenSOCAtMinSOC", func(t *testing.T) {
		t.Parallel()
		state := planState{soc: 20.0, capacityKWH: 13.5, time: now}
		allowed := isBlockActionAllowed(1, blockExpensive, blockActionChoice{actionType: blockActionExport, targetSOC: 20.0}, blocks, state, vppEvents, postHorizon, settings, types.SystemStatus{}, baseTimeline, nil)
		assert.False(t, allowed, "Export must be disallowed when starting SOC is at or below minSOC")
	})

	t.Run("DirectSolarExport_AllowedWithAdequateSolarAndSOC", func(t *testing.T) {
		t.Parallel()
		state := planState{soc: 50.0, capacityKWH: 13.5, time: now}
		allowed := isBlockActionAllowed(1, blockExpensive, blockActionChoice{actionType: blockActionDirectSolarExport}, blocks, state, vppEvents, postHorizon, settings, types.SystemStatus{}, baseTimeline, nil)
		assert.True(t, allowed, "DirectSolarExport should be allowed when solar is present and SOC above reserve margin")
	})

	t.Run("DirectSolarExport_DisallowedWithInsufficientSolar", func(t *testing.T) {
		t.Parallel()
		noSolarBlock := blockExpensive
		noSolarBlock.netSolarKWH = 0.0
		noSolarTimeline := make([]planInterval, len(baseTimeline))
		copy(noSolarTimeline, baseTimeline)
		for i := range noSolarTimeline {
			noSolarTimeline[i].solarKWH = 0.0
		}
		state := planState{soc: 50.0, capacityKWH: 13.5, time: now}
		allowed := isBlockActionAllowed(1, noSolarBlock, blockActionChoice{actionType: blockActionDirectSolarExport}, blocks, state, vppEvents, postHorizon, settings, types.SystemStatus{}, noSolarTimeline, nil)
		assert.False(t, allowed, "DirectSolarExport must be disallowed when there is no solar")

		// Trickle solar (0.24 kW, < 0.5 kW minSignificantSolarKW and >= 0.05 kW minSolarGenerationKW) in Block 0 (On-Peak):
		peakBlock0 := blockExpensive
		peakBlock0.startIdx = 0
		peakBlock0.endIdx = 2
		offPeakBlock1 := blockCheap
		offPeakBlock1.startIdx = 3
		offPeakBlock1.endIdx = 5
		peakFirstBlocks := []timelineBlock{peakBlock0, offPeakBlock1}
		trickleTimeline := make([]planInterval, len(baseTimeline))
		copy(trickleTimeline, baseTimeline)
		for i := range 3 {
			trickleTimeline[i].importRate = 0.40
			trickleTimeline[i].exportRate = 0.35
			trickleTimeline[i].batteryExportRate = 0.35
			trickleTimeline[i].solarKWH = 0.08 // 0.24 kW over 20m
		}
		for i := 3; i < 6; i++ {
			trickleTimeline[i].importRate = 0.05
			trickleTimeline[i].exportRate = 0.04
			trickleTimeline[i].batteryExportRate = 0.04
			trickleTimeline[i].solarKWH = 0.0
		}

		lastSolarExport := &types.Action{BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeExport}
		assert.False(t, isBlockActionAllowed(0, peakBlock0, blockActionChoice{actionType: blockActionDirectSolarExport}, peakFirstBlocks, state, vppEvents, postHorizon, settings, types.SystemStatus{}, trickleTimeline, nil),
			"Trickle solar (< 0.5 kW) must not initiate a new DirectSolarExport when lastAction is nil")
		assert.True(t, isBlockActionAllowed(0, peakBlock0, blockActionChoice{actionType: blockActionDirectSolarExport}, peakFirstBlocks, state, vppEvents, postHorizon, settings, types.SystemStatus{}, trickleTimeline, lastSolarExport),
			"Continuing an active SolarModeExport at block 0 must be allowed with trickle solar (>= 0.05 kW) and sufficient SOC")
		assert.True(t, isBlockActionAllowed(0, peakBlock0, blockActionChoice{actionType: blockActionExport, targetSOC: 20.0, useSolarExportPrefix: true}, peakFirstBlocks, state, vppEvents, postHorizon, settings, types.SystemStatus{}, trickleTimeline, lastSolarExport),
			"Hybrid DirectSolarExport->Export prefix must also remain allowed when continuing an active SolarModeExport at block 0")
		assert.False(t, isBlockActionAllowed(1, peakBlock0, blockActionChoice{actionType: blockActionDirectSolarExport}, []timelineBlock{offPeakBlock1, peakBlock0}, state, vppEvents, postHorizon, settings, types.SystemStatus{}, trickleTimeline, lastSolarExport),
			"Trickle-solar continuation only applies at blockIdx == 0, never to downstream blocks")
		assert.False(t, isBlockActionAllowed(0, blockCheap, blockActionChoice{actionType: blockActionDirectSolarExport}, blocks, state, vppEvents, postHorizon, settings, types.SystemStatus{}, trickleTimeline, lastSolarExport),
			"Continuing SolarModeExport must still be disallowed once an off-peak / lowest-price block begins")
		stateNearReserve := planState{soc: 24.0, capacityKWH: 13.5, time: now}
		assert.False(t, isBlockActionAllowed(0, peakBlock0, blockActionChoice{actionType: blockActionDirectSolarExport}, peakFirstBlocks, stateNearReserve, vppEvents, postHorizon, settings, types.SystemStatus{}, trickleTimeline, lastSolarExport),
			"Continuing SolarModeExport with trickle solar must be disallowed when SOC is at or below minSOC + solarExportReserveMarginPct")
	})

	t.Run("Charge_DisallowedDuringActiveVPPEvent", func(t *testing.T) {
		t.Parallel()
		activeVPP := []vppAnchor{
			{eventStart: now, eventEnd: now.Add(2 * time.Hour), mandatory: true},
		}
		state := planState{soc: 25.0, capacityKWH: 13.5, time: now}
		allowed := isBlockActionAllowed(0, blockCheap, blockActionChoice{actionType: blockActionCharge, targetSOC: 100}, blocks, state, activeVPP, postHorizon, settings, types.SystemStatus{}, baseTimeline, nil)
		assert.False(t, allowed, "Grid charging must be disallowed during active VPP event window")
	})

	t.Run("Charge_AllowedForReserveDeficit", func(t *testing.T) {
		t.Parallel()
		stateInDeficit := planState{soc: 10.0, capacityKWH: 13.5, time: now}
		// In a high-price block without arbitrage, charging to minSOC is allowed to recover from reserve deficit
		allowed := isBlockActionAllowed(1, blockExpensive, blockActionChoice{actionType: blockActionCharge, targetSOC: 20.0}, blocks, stateInDeficit, vppEvents, postHorizon, settings, types.SystemStatus{}, baseTimeline, nil)
		assert.True(t, allowed, "Charging to minSOC must be allowed to recover from reserve deficit even in expensive block")
	})

	t.Run("Charge_AllowedForNegativePrice", func(t *testing.T) {
		t.Parallel()
		negBlock := timelineBlock{
			startIdx:      0,
			endIdx:        1,
			minImportRate: -0.02,
			maxImportRate: -0.01,
			minSOC:        20.0,
		}
		timelineNeg := []planInterval{
			{startTime: now, endTime: now.Add(30 * time.Minute), importRate: -0.02, minSOC: 20.0},
			{startTime: now.Add(30 * time.Minute), endTime: now.Add(time.Hour), importRate: -0.01, minSOC: 20.0},
		}
		state := planState{soc: 50.0, capacityKWH: 13.5, time: now}
		allowed := isBlockActionAllowed(0, negBlock, blockActionChoice{actionType: blockActionCharge, targetSOC: 100}, []timelineBlock{negBlock}, state, vppEvents, postHorizon, settings, types.SystemStatus{}, timelineNeg, nil)
		assert.True(t, allowed, "Charging must be allowed when price is negative")
	})

	t.Run("Standby_AlmostFullAllowedBeforePeakAndForProfitableSolarOverflow", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		c := NewController()
		state98 := planState{
			soc:            98.0,
			energyKWH:      13.5 * 0.98,
			capacityKWH:    13.5,
			maxChargeKW:    5.0,
			maxDischargeKW: 5.0,
			time:           now,
		}

		// Case 1: Almost-full battery (98% SOC) 1 hour before a heavy Peak block that needs the full battery.
		// Standby must be allowed (and chosen) in Block 0 to preserve the battery for the upcoming peak.
		timelinePrePeak := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.10, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 2.0, solarKWH: 0.0, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(4 * time.Hour), durationHours: 3.0, importRate: 0.40, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 10.5, solarKWH: 0.0, minSOC: 20.0},
		}
		blocksPrePeak := buildTimelineBlocks(ctx, timelinePrePeak, nil, settings, types.SystemStatus{}, nil)
		require.Len(t, blocksPrePeak, 2)
		allowedPrePeak := isBlockActionAllowed(0, blocksPrePeak[0], blockActionChoice{actionType: blockActionStandby}, blocksPrePeak, state98, nil, postHorizonValuation{knownPostHorizonRate: 0.10}, settings, types.SystemStatus{}, timelinePrePeak, nil)
		assert.True(t, allowedPrePeak, "Standby must be allowed at 98% SOC when an upcoming unrefilled peak block needs the battery")

		pathPrePeak := c.searchOptimalPlanBlocks(ctx, timelinePrePeak, state98, nil, postHorizonValuation{knownPostHorizonRate: 0.10}, settings, types.SystemStatus{}, nil, nil)
		require.NotEmpty(t, pathPrePeak.actions)
		assert.Equal(t, types.BatteryModeStandby, pathPrePeak.actions[0].batteryMode, "Planner must hold 98% battery in Standby during $0.10/kWh hour to cover the upcoming $0.40/kWh peak")

		// Case 2: Almost-full battery (98% SOC) with ManageTOUSchedules=false before a sunny block whose export rate
		// ($0.28/kWh) exceeds the current import rate ($0.08/kWh). Standby must be allowed (and chosen) so the
		// battery stays near 100% SOC and excess solar overflows to the grid at $0.28/kWh.
		noTOUSettings := settings
		noTOUSettings.ManageTOUSchedules = false
		timelineSolarOverflow := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.08, exportRate: 0.08, batteryExportRate: 0.08, loadKWH: 1.5, solarKWH: 0.0, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(4 * time.Hour), durationHours: 3.0, importRate: 0.15, exportRate: 0.28, batteryExportRate: 0.28, loadKWH: 1.5, solarKWH: 12.0, minSOC: 20.0},
		}
		blocksSolarOverflow := buildTimelineBlocks(ctx, timelineSolarOverflow, nil, noTOUSettings, types.SystemStatus{}, nil)
		require.Len(t, blocksSolarOverflow, 2)
		allowedOverflow := isBlockActionAllowed(0, blocksSolarOverflow[0], blockActionChoice{actionType: blockActionStandby}, blocksSolarOverflow, state98, nil, postHorizonValuation{knownPostHorizonRate: 0.08}, noTOUSettings, types.SystemStatus{}, timelineSolarOverflow, nil)
		assert.True(t, allowedOverflow, "Standby must be allowed at 98% SOC when ManageTOUSchedules is false and upcoming solar overflow exports at a higher rate")

		pathOverflow := c.searchOptimalPlanBlocks(ctx, timelineSolarOverflow, state98, nil, postHorizonValuation{knownPostHorizonRate: 0.08}, noTOUSettings, types.SystemStatus{}, nil, nil)
		require.NotEmpty(t, pathOverflow.actions)
		assert.Equal(t, types.BatteryModeStandby, pathOverflow.actions[0].batteryMode, "Planner must hold 98% battery in Standby at $0.08/kWh so upcoming solar overflows at $0.28/kWh")
	})

	t.Run("Export_DisallowedOn3TierTOUOffPeakAndRequiresValidSolarPrefix", func(t *testing.T) {
		t.Parallel()
		// 3-tier TOU tariff:
		// - Super Off-Peak (Block 0): import $0.055, export $0.024 (isLowestPrice = true)
		// - Off-Peak (Block 1): import $0.105, export $0.024 (isLowestPrice = false, but export $0.024 < minHorizonImport $0.055 and is at the lowest export tier)
		// - On-Peak (Block 2): import $0.314, export $0.094 (isHighestPrice = true, dark evening block with 0 solar)
		threeTierBlocks := []timelineBlock{
			{startIdx: 0, endIdx: 0, minImportRate: 0.055, avgImportRate: 0.055, maxImportRate: 0.055, minExportRate: 0.024, maxExportRate: 0.024, minBatteryExportRate: 0.024, maxBatteryExportRate: 0.024, minSOC: 20.0, durationHours: 1.0, isLowestPrice: true},
			{startIdx: 1, endIdx: 1, minImportRate: 0.105, avgImportRate: 0.105, maxImportRate: 0.105, minExportRate: 0.024, maxExportRate: 0.024, minBatteryExportRate: 0.024, maxBatteryExportRate: 0.024, minSOC: 20.0, durationHours: 1.0, netSolarKWH: 3.0},
			{startIdx: 2, endIdx: 2, minImportRate: 0.314, avgImportRate: 0.314, maxImportRate: 0.314, minExportRate: 0.094, maxExportRate: 0.094, minBatteryExportRate: 0.094, maxBatteryExportRate: 0.094, minSOC: 20.0, durationHours: 1.0, isHighestPrice: true},
		}
		state80 := planState{soc: 80.0, capacityKWH: 13.5, time: now}

		assert.False(t, isBlockActionAllowed(1, threeTierBlocks[1], blockActionChoice{actionType: blockActionExport, targetSOC: 20.0}, threeTierBlocks, state80, nil, postHorizonValuation{knownPostHorizonRate: 0.055}, settings, types.SystemStatus{}, baseTimeline, nil),
			"Battery export must be disallowed in Off-Peak when export rate ($0.024) is below minHorizonImportRate ($0.055) and at the lowest export tier")
		assert.False(t, isBlockActionAllowed(1, threeTierBlocks[1], blockActionChoice{actionType: blockActionDirectSolarExport, targetSOC: 20.0}, threeTierBlocks, state80, nil, postHorizonValuation{knownPostHorizonRate: 0.055}, settings, types.SystemStatus{}, baseTimeline, nil),
			"Direct solar export must be disallowed in Off-Peak when export rate ($0.024) is below minHorizonImportRate ($0.055) and at the lowest export tier")

		// In On-Peak (Block 2, dark with 0 solar), normal battery export is allowed, but useSolarExportPrefix: true is disallowed because DirectSolarExport is disallowed without solar.
		assert.True(t, isBlockActionAllowed(2, threeTierBlocks[2], blockActionChoice{actionType: blockActionExport, targetSOC: 20.0, useSolarExportPrefix: false}, threeTierBlocks, state80, nil, postHorizonValuation{knownPostHorizonRate: 0.055}, settings, types.SystemStatus{}, baseTimeline, nil))
		assert.False(t, isBlockActionAllowed(2, threeTierBlocks[2], blockActionChoice{actionType: blockActionExport, targetSOC: 20.0, useSolarExportPrefix: true}, threeTierBlocks, state80, nil, postHorizonValuation{knownPostHorizonRate: 0.055}, settings, types.SystemStatus{}, baseTimeline, nil),
			"Hybrid DirectSolarExport->Export prefix must be disallowed when DirectSolarExport itself is disallowed in the block")
	})

	t.Run("Charge_DisallowedWhenAlreadyAlmostFullInLaterBlockOrTargetBelowMinSOC", func(t *testing.T) {
		t.Parallel()
		state96 := planState{soc: 96.0, capacityKWH: 13.5, time: now}
		state98 := planState{soc: 98.0, capacityKWH: 13.5, time: now}
		// At 96% SOC (< 98% almostFullSOC), charging is allowed.
		assert.True(t, isBlockActionAllowed(0, blockCheap, blockActionChoice{actionType: blockActionCharge, targetSOC: 100.0}, []timelineBlock{blockCheap, blockExpensive}, state96, nil, postHorizonValuation{knownPostHorizonRate: 0.40}, settings, types.SystemStatus{}, baseTimeline, nil),
			"Grid charging must be allowed at 96%% SOC (< 98%% almostFullSOC)")
		// At 98% SOC (>= 98% almostFullSOC), starting a new charge is disallowed, but continuing an active charge at block 0 is allowed up to 99%.
		assert.False(t, isBlockActionAllowed(1, blockCheap, blockActionChoice{actionType: blockActionCharge, targetSOC: 100.0}, []timelineBlock{blockCheap, blockCheap, blockExpensive}, state98, nil, postHorizonValuation{knownPostHorizonRate: 0.40}, settings, types.SystemStatus{}, baseTimeline, nil),
			"Grid charging must be disallowed in future block when battery already enters at >= 98%% SOC")
		assert.False(t, isBlockActionAllowed(0, blockCheap, blockActionChoice{actionType: blockActionCharge, targetSOC: 100.0}, []timelineBlock{blockCheap, blockExpensive}, state98, nil, postHorizonValuation{knownPostHorizonRate: 0.40}, settings, types.SystemStatus{}, baseTimeline, nil),
			"Starting a new grid charge at block 0 must be disallowed at >= 98%% SOC")
		assert.True(t, isBlockActionAllowed(0, blockCheap, blockActionChoice{actionType: blockActionCharge, targetSOC: 100.0}, []timelineBlock{blockCheap, blockExpensive}, state98, nil, postHorizonValuation{knownPostHorizonRate: 0.40}, settings, types.SystemStatus{}, baseTimeline, &types.Action{BatteryMode: types.BatteryModeChargeAny}),
			"Continuing an active grid charge at block 0 must be allowed at 98%% SOC (up to 99%%)")

		// When block.minSOC is 80%, a candidate charge with targetSOC = 50% (< minSOC) must be disallowed (Bug D).
		highReserveBlock := blockCheap
		highReserveBlock.minSOC = 80.0
		state20 := planState{soc: 20.0, capacityKWH: 13.5, time: now}
		assert.False(t, isBlockActionAllowed(0, highReserveBlock, blockActionChoice{actionType: blockActionCharge, targetSOC: 50.0}, []timelineBlock{highReserveBlock, blockExpensive}, state20, nil, postHorizonValuation{knownPostHorizonRate: 0.40}, settings, types.SystemStatus{}, baseTimeline, nil),
			"Candidate charge targetSOC (50%%) below block.minSOC (80%%) must be disallowed")
		assert.True(t, isBlockActionAllowed(0, highReserveBlock, blockActionChoice{actionType: blockActionCharge, targetSOC: 80.0}, []timelineBlock{highReserveBlock, blockExpensive}, state20, nil, postHorizonValuation{knownPostHorizonRate: 0.40}, settings, types.SystemStatus{}, baseTimeline, nil),
			"Candidate charge targetSOC == block.minSOC (80%%) must be allowed when in reserve deficit")
	})

	t.Run("Standby_PeakCeilingPruningAndExceptions", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		state40 := planState{soc: 40.0, energyKWH: 12.0, capacityKWH: 30.0, maxChargeKW: 16.0, maxDischargeKW: 20.0, time: now}
		peakSettings := settings
		peakSettings.MinBatterySOC = 30.0
		peakTimeline := []planInterval{
			{startTime: now, endTime: now.Add(5 * time.Hour), durationHours: 5.0, importRate: 0.29982, exportRate: 0.29482, batteryExportRate: 0.29482, loadKWH: 2.2, minSOC: 30.0},
			{startTime: now.Add(5 * time.Hour), endTime: now.Add(21 * time.Hour), durationHours: 16.0, importRate: 0.20754, exportRate: 0.20254, batteryExportRate: 0.20254, loadKWH: 4.0, solarKWH: 2.0, minSOC: 30.0},
			{startTime: now.Add(21 * time.Hour), endTime: now.Add(29 * time.Hour), durationHours: 8.0, importRate: 0.29982, exportRate: 0.29482, batteryExportRate: 0.29482, loadKWH: 4.0, solarKWH: 3.0, minSOC: 30.0},
		}
		// Build blocks through buildTimelineBlocks: on Eversource CT Rate 7 ($0.29982 - $0.20754 = $0.09228 < $0.10 minPeakRateSpreadDollars),
		// isHighestPrice is false on all blocks, proving Standby pruning does not rely on isHighestPrice.
		equalPeakBlocks := buildTimelineBlocks(ctx, peakTimeline, nil, peakSettings, types.SystemStatus{}, nil)
		require.Len(t, equalPeakBlocks, 3)
		assert.False(t, equalPeakBlocks[0].isHighestPrice, "Spread < $0.10 leaves isHighestPrice false")

		// 1. Disallowed when already at the horizon's highest import rate with equal next-day peak, no VPP, no export spike, and flat minSOC.
		assert.False(t, isBlockActionAllowed(0, equalPeakBlocks[0], blockActionChoice{actionType: blockActionStandby}, equalPeakBlocks, state40, nil, postHorizonValuation{knownPostHorizonRate: 0.20754}, peakSettings, types.SystemStatus{}, peakTimeline, nil),
			"Standby must be disallowed at the horizon's highest import ceiling even when isHighestPrice is false")

		// Also disallowed on a flat tariff ($0.22/kWh import, $0.08/kWh export) with no VPP or reserve step-up ahead.
		flatTimeline := []planInterval{
			{startTime: now, endTime: now.Add(6 * time.Hour), durationHours: 6.0, importRate: 0.22, exportRate: 0.08, batteryExportRate: 0.08, loadKWH: 3.0, minSOC: 30.0},
			{startTime: now.Add(6 * time.Hour), endTime: now.Add(12 * time.Hour), durationHours: 6.0, importRate: 0.22, exportRate: 0.08, batteryExportRate: 0.08, loadKWH: 3.0, solarKWH: 4.0, minSOC: 30.0},
		}
		flatBlocks := buildTimelineBlocks(ctx, flatTimeline, nil, peakSettings, types.SystemStatus{}, nil)
		require.NotEmpty(t, flatBlocks)
		assert.False(t, isBlockActionAllowed(0, flatBlocks[0], blockActionChoice{actionType: blockActionStandby}, flatBlocks, state40, nil, postHorizonValuation{knownPostHorizonRate: 0.22}, peakSettings, types.SystemStatus{}, flatTimeline, nil),
			"Standby must be disallowed on a flat tariff when no higher rate, export spike, minSOC step-up, or VPP event lies ahead")

		// 2. Allowed when a VPP event lies ahead.
		upcomingVPP := []vppAnchor{
			{eventStart: now.Add(3 * time.Hour), eventEnd: now.Add(5 * time.Hour), deadline: now.Add(time.Hour), vppSoc: 10.0, price: 2.0},
		}
		assert.True(t, isBlockActionAllowed(0, equalPeakBlocks[0], blockActionChoice{actionType: blockActionStandby}, equalPeakBlocks, state40, upcomingVPP, postHorizonValuation{knownPostHorizonRate: 0.20754}, peakSettings, types.SystemStatus{}, peakTimeline, nil),
			"Standby must be allowed during a peak block when an upcoming VPP event requires preserving battery SOC")

		// 3. Allowed when a slightly higher import rate lies ahead, including inside a merged dynamic-tariff block
		// where block.minImportRate ($0.260) < downstream maxImportRate ($0.284) < block.avgImportRate ($0.285).
		// With 11 initial blocks (> targetTimelineBlocks = 10), buildTimelineBlocks merges the closest pair
		// (intervals 0 and 1: |$0.310 - $0.260| = $0.050 <= $0.06) into Block 0 while leaving intervals 2..10 distinct.
		mergedDynTimeline := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.310, exportRate: 0.05, batteryExportRate: 0.05, solarKWH: 3.0, loadKWH: 0.5, minSOC: 30.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.260, exportRate: 0.05, batteryExportRate: 0.05, solarKWH: 0.0, loadKWH: 2.5, minSOC: 30.0},
			{startTime: now.Add(2 * time.Hour), endTime: now.Add(3 * time.Hour), durationHours: 1.0, importRate: 0.284, exportRate: 0.15, batteryExportRate: 0.15, solarKWH: 0.0, loadKWH: 2.0, minSOC: 30.0},
		}
		for k := 3; k < 11; k++ {
			imp := 0.09
			if k%2 == 1 {
				imp = 0.18 // |$0.18 - $0.09| = $0.09 > $0.06 maxPriceBandMergeDollars, and < $0.260
			}
			mergedDynTimeline = append(mergedDynTimeline, planInterval{
				startTime:         now.Add(time.Duration(k) * time.Hour),
				endTime:           now.Add(time.Duration(k+1) * time.Hour),
				durationHours:     1.0,
				importRate:        imp,
				exportRate:        0.05,
				batteryExportRate: 0.05,
				loadKWH:           1.0,
				minSOC:            30.0,
			})
		}
		mergedDynBlocks := buildTimelineBlocks(ctx, mergedDynTimeline, nil, peakSettings, types.SystemStatus{}, nil)
		if assert.Len(t, mergedDynBlocks, 10) {
			assert.Equal(t, 0, mergedDynBlocks[0].startIdx)
			assert.Equal(t, 1, mergedDynBlocks[0].endIdx)
			assert.Greater(t, mergedDynBlocks[0].avgImportRate, mergedDynBlocks[1].maxImportRate, "Merged Block 0 avgImportRate ($0.285) exceeds Block 1 maxImportRate ($0.284)")
			assert.Greater(t, mergedDynBlocks[1].maxImportRate, mergedDynBlocks[0].minImportRate, "Block 1 maxImportRate ($0.284) exceeds Block 0 minImportRate ($0.260)")
			assert.True(t, isBlockActionAllowed(0, mergedDynBlocks[0], blockActionChoice{actionType: blockActionStandby}, mergedDynBlocks, state40, nil, postHorizonValuation{knownPostHorizonRate: 0.10}, peakSettings, types.SystemStatus{}, mergedDynTimeline, nil),
				"Standby must be allowed on a merged dynamic-tariff block when downstream maxImportRate exceeds block.minImportRate")
		}

		// Also allowed when a 1-hour post-horizon spike (masked in the 4-hour knownPostHorizonRate average) exceeds block.minImportRate via postHorizon.maxImportRate().
		postHorizonWithSpike := postHorizonValuation{
			knownPostHorizonRate: 0.185,
			postHorizonSlices: []postHorizonLoadSlice{
				{loadKWH: 1.5, importRate: 0.56},
				{loadKWH: 1.5, importRate: 0.06},
				{loadKWH: 1.5, importRate: 0.06},
				{loadKWH: 1.5, importRate: 0.06},
			},
		}
		assert.InDelta(t, 0.56, postHorizonWithSpike.maxImportRate(), 1e-6)
		assert.True(t, isBlockActionAllowed(0, equalPeakBlocks[0], blockActionChoice{actionType: blockActionStandby}, equalPeakBlocks, state40, nil, postHorizonWithSpike, peakSettings, types.SystemStatus{}, peakTimeline, nil),
			"Standby must be allowed when postHorizon.maxImportRate() captures a 1-hour post-horizon spike exceeding current import rate")

		// 4. Allowed when a downstream block has an export rate exceeding the current peak import rate AND export is enabled;
		// disallowed when both GridExportSolar and GridExportBatteries are false.
		exportSpikeBlocks := []timelineBlock{
			equalPeakBlocks[0],
			{startIdx: 1, endIdx: 1, minImportRate: 0.29982, avgImportRate: 0.29982, maxImportRate: 0.29982, minExportRate: 0.55, maxExportRate: 0.55, minBatteryExportRate: 0.55, maxBatteryExportRate: 0.55, minSOC: 30.0, durationHours: 1.0},
		}
		assert.True(t, isBlockActionAllowed(0, exportSpikeBlocks[0], blockActionChoice{actionType: blockActionStandby}, exportSpikeBlocks, state40, nil, postHorizonValuation{knownPostHorizonRate: 0.20754}, peakSettings, types.SystemStatus{}, peakTimeline[:2], nil),
			"Standby must be allowed during peak when an upcoming wholesale export spike exceeds the peak import rate")
		noExportSettings := peakSettings
		noExportSettings.GridExportSolar = false
		noExportSettings.GridExportBatteries = false
		assert.False(t, isBlockActionAllowed(0, exportSpikeBlocks[0], blockActionChoice{actionType: blockActionStandby}, exportSpikeBlocks, state40, nil, postHorizonValuation{knownPostHorizonRate: 0.20754}, noExportSettings, types.SystemStatus{}, peakTimeline[:2], nil),
			"Downstream export spike must not enable Standby when both GridExportSolar and GridExportBatteries are disabled")

		// 5. Downstream minSOC step-up: disallowed during peak when recharging in the cheaper
		// downstream block ((maxImportRate + gridChargePerKWH) / effRT) is cheaper than importing during peak,
		// but allowed when the downstream block is the same price, tight-spread (cycling loses money),
		// or when GridChargeBatteries is false.
		reserveStepUpBlocks := []timelineBlock{
			{startIdx: 0, endIdx: 0, minImportRate: 0.29982, avgImportRate: 0.29982, maxImportRate: 0.29982, minExportRate: 0.29482, maxExportRate: 0.29482, minBatteryExportRate: 0.29482, maxBatteryExportRate: 0.29482, minSOC: 25.0, durationHours: 5.0},
			{startIdx: 1, endIdx: 1, minImportRate: 0.20754, avgImportRate: 0.20754, maxImportRate: 0.20754, minExportRate: 0.20254, maxExportRate: 0.20254, minBatteryExportRate: 0.20254, maxBatteryExportRate: 0.20254, minSOC: 50.0, durationHours: 16.0, isLowestPrice: true},
		}
		assert.False(t, isBlockActionAllowed(0, reserveStepUpBlocks[0], blockActionChoice{actionType: blockActionStandby}, reserveStepUpBlocks, state40, nil, postHorizonValuation{knownPostHorizonRate: 0.20754}, peakSettings, types.SystemStatus{}, peakTimeline[:2], nil),
			"Standby must be disallowed during peak when recharging in the cheaper downstream minSOC step-up block is cheaper than peak import")

		noGridChargeSettings := peakSettings
		noGridChargeSettings.GridChargeBatteries = false
		assert.True(t, isBlockActionAllowed(0, reserveStepUpBlocks[0], blockActionChoice{actionType: blockActionStandby}, reserveStepUpBlocks, state40, nil, postHorizonValuation{knownPostHorizonRate: 0.20754}, noGridChargeSettings, types.SystemStatus{}, peakTimeline[:2], nil),
			"Standby must remain allowed for a downstream minSOC step-up when GridChargeBatteries is disabled")

		tightSpreadTimeline := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.23, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 1.0, minSOC: 25.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.20, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 1.0, minSOC: 50.0},
		}
		tightSpreadBlocks := []timelineBlock{
			{startIdx: 0, endIdx: 0, minImportRate: 0.23, avgImportRate: 0.23, maxImportRate: 0.23, minExportRate: 0.05, maxExportRate: 0.05, minSOC: 25.0, durationHours: 1.0},
			{startIdx: 1, endIdx: 1, minImportRate: 0.20, avgImportRate: 0.20, maxImportRate: 0.20, minExportRate: 0.05, maxExportRate: 0.05, minSOC: 50.0, durationHours: 1.0},
		}
		assert.True(t, isBlockActionAllowed(0, tightSpreadBlocks[0], blockActionChoice{actionType: blockActionStandby}, tightSpreadBlocks, state40, nil, postHorizonValuation{knownPostHorizonRate: 0.20}, peakSettings, types.SystemStatus{}, tightSpreadTimeline, nil),
			"Standby must be allowed for a tight-spread downstream minSOC step-up where recharging after RTE+wear costs more than importing now")

		samePriceTimeline := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.20754, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 1.0, minSOC: 25.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.20754, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 1.0, minSOC: 50.0},
		}
		samePriceStepUpBlocks := []timelineBlock{
			{startIdx: 0, endIdx: 0, minImportRate: 0.20754, avgImportRate: 0.20754, maxImportRate: 0.20754, minExportRate: 0.05, maxExportRate: 0.05, minSOC: 25.0, durationHours: 1.0},
			{startIdx: 1, endIdx: 1, minImportRate: 0.20754, avgImportRate: 0.20754, maxImportRate: 0.20754, minExportRate: 0.05, maxExportRate: 0.05, minSOC: 50.0, durationHours: 1.0},
		}
		assert.True(t, isBlockActionAllowed(0, samePriceStepUpBlocks[0], blockActionChoice{actionType: blockActionStandby}, samePriceStepUpBlocks, state40, nil, postHorizonValuation{knownPostHorizonRate: 0.20754}, peakSettings, types.SystemStatus{}, samePriceTimeline, nil),
			"Standby must be allowed when a same-price downstream block has a higher minSOC reserve floor")
	})

	t.Run("Standby_BuyAllSellAll_GatedOnSolarAndNonPeak", func(t *testing.T) {
		t.Parallel()
		vosSettings := types.Settings{
			MinBatterySOC:   20.0,
			GridExportSolar: true,
		}
		vosPrice := types.Price{
			DollarsPerKWH:                        0.1168,
			GenerationCreditDollarsPerKWH:        0.1289,
			SeparateGenerationCredit:             true,
			BatteryGenerationCreditDollarsPerKWH: 0.00,
			SeparateBatteryGenerationCredit:      true,
			BuyAllSellAll:                        true,
		}
		sunnyTimeline := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, price: vosPrice, importRate: 0.1168, exportRate: 0.1289, batteryExportRate: 0.0, loadKWH: 1.0, solarKWH: 0.0, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, price: vosPrice, importRate: 0.1168, exportRate: 0.1289, batteryExportRate: 0.0, loadKWH: 1.0, solarKWH: 3.5, minSOC: 20.0},
		}
		flatBlocks := []timelineBlock{
			{startIdx: 0, endIdx: 0, durationHours: 1.0, minSOC: 20.0, minImportRate: 0.1168, avgImportRate: 0.1168, maxImportRate: 0.1168, minExportRate: 0.1289, maxExportRate: 0.1289, buyAllSellAll: true, isLowestPrice: true, netSolarKWH: -1.0},
			{startIdx: 1, endIdx: 1, durationHours: 1.0, minSOC: 20.0, minImportRate: 0.1168, avgImportRate: 0.1168, maxImportRate: 0.1168, minExportRate: 0.1289, maxExportRate: 0.1289, buyAllSellAll: true, isLowestPrice: true, netSolarKWH: 2.5},
		}
		state60 := planState{soc: 60.0, capacityKWH: 13.5, energyKWH: 8.1}
		state100 := planState{soc: 100.0, capacityKWH: 13.5, energyKWH: 13.5}

		// 1. Flat rate with solar: Standby allowed at both 60% and 100% SOC
		assert.True(t, isBlockActionAllowed(0, flatBlocks[0], blockActionChoice{actionType: blockActionStandby}, flatBlocks, state60, nil, postHorizonValuation{knownPostHorizonRate: 0.1168}, vosSettings, types.SystemStatus{}, sunnyTimeline, nil))
		assert.True(t, isBlockActionAllowed(0, flatBlocks[0], blockActionChoice{actionType: blockActionStandby}, flatBlocks, state100, nil, postHorizonValuation{knownPostHorizonRate: 0.1168}, vosSettings, types.SystemStatus{}, sunnyTimeline, nil))

		// 2. Battery-only site (zero solar across timeline): Standby disallowed on flat rate
		darkTimeline := []planInterval{sunnyTimeline[0], sunnyTimeline[0]}
		darkTimeline[1].startTime = now.Add(time.Hour)
		darkTimeline[1].endTime = now.Add(2 * time.Hour)
		darkBlocks := []timelineBlock{flatBlocks[0], flatBlocks[0]}
		darkBlocks[1].startIdx = 1
		darkBlocks[1].endIdx = 1
		assert.False(t, isBlockActionAllowed(0, darkBlocks[0], blockActionChoice{actionType: blockActionStandby}, darkBlocks, state60, nil, postHorizonValuation{knownPostHorizonRate: 0.1168}, vosSettings, types.SystemStatus{}, darkTimeline, nil),
			"Battery-only BuyAllSellAll site with zero solar should prune Standby on a flat rate")

		// 3. TOU On-Peak (isHighestPrice == true, $0.15788) followed by Mid-Peak ($0.1168): Standby disallowed during On-Peak
		touPeakBlocks := []timelineBlock{
			{startIdx: 0, endIdx: 0, durationHours: 1.0, minSOC: 20.0, minImportRate: 0.15788, avgImportRate: 0.15788, maxImportRate: 0.15788, minExportRate: 0.1289, maxExportRate: 0.1289, buyAllSellAll: true, isHighestPrice: true, netSolarKWH: -1.0},
			{startIdx: 1, endIdx: 1, durationHours: 1.0, minSOC: 20.0, minImportRate: 0.1168, avgImportRate: 0.1168, maxImportRate: 0.1168, minExportRate: 0.1289, maxExportRate: 0.1289, buyAllSellAll: true, netSolarKWH: 2.5},
		}
		assert.False(t, isBlockActionAllowed(0, touPeakBlocks[0], blockActionChoice{actionType: blockActionStandby}, touPeakBlocks, state60, nil, postHorizonValuation{knownPostHorizonRate: 0.10311}, vosSettings, types.SystemStatus{}, sunnyTimeline, nil),
			"BuyAllSellAll TOU On-Peak block must not allow Standby when no higher rate/VPP/minSOC lies ahead")
	})

	t.Run("Standby_NEM2_GatedOnSolarAndNonPeak", func(t *testing.T) {
		t.Parallel()
		nemSettings := types.Settings{
			MinBatterySOC:   20.0,
			GridExportSolar: true,
		}
		nemOffPeak := types.Price{
			DollarsPerKWH:                 0.22558,
			SeparateGenerationCredit:      true,
			GenerationCreditDollarsPerKWH: 0.21328,
		}
		nemOnPeak := types.Price{
			DollarsPerKWH:                 0.41099,
			SeparateGenerationCredit:      true,
			GenerationCreditDollarsPerKWH: 0.39869,
		}
		// Sunny Off-Peak block (netSolarKWH >= 0 overall, but contains a dark overnight net-load interval)
		sunnyTimeline := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, price: nemOffPeak, importRate: 0.22558, exportRate: 0.21328, batteryExportRate: 0.21328, loadKWH: 1.0, solarKWH: 0.0, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, price: nemOffPeak, importRate: 0.22558, exportRate: 0.21328, batteryExportRate: 0.21328, loadKWH: 1.0, solarKWH: 4.0, minSOC: 20.0},
			{startTime: now.Add(2 * time.Hour), endTime: now.Add(3 * time.Hour), durationHours: 1.0, price: nemOnPeak, importRate: 0.41099, exportRate: 0.39869, batteryExportRate: 0.39869, loadKWH: 1.5, solarKWH: 0.0, minSOC: 20.0},
		}
		touBlocks := []timelineBlock{
			{startIdx: 0, endIdx: 1, durationHours: 2.0, minSOC: 20.0, minImportRate: 0.22558, avgImportRate: 0.22558, maxImportRate: 0.22558, minExportRate: 0.21328, maxExportRate: 0.21328, isLowestPrice: true, netSolarKWH: 2.0},
			{startIdx: 2, endIdx: 2, durationHours: 1.0, minSOC: 20.0, minImportRate: 0.41099, avgImportRate: 0.41099, maxImportRate: 0.41099, minExportRate: 0.39869, maxExportRate: 0.39869, isHighestPrice: true, netSolarKWH: -1.5},
		}
		state100 := planState{soc: 100.0, capacityKWH: 15.0, energyKWH: 15.0}

		// 1. At 100% SOC on a sunny NEM 2.0 Off-Peak block with dark overnight load, Standby must be allowed.
		assert.True(t, isBlockActionAllowed(0, touBlocks[0], blockActionChoice{actionType: blockActionStandby}, touBlocks, state100, nil, postHorizonValuation{knownPostHorizonRate: 0.22558}, nemSettings, types.SystemStatus{}, sunnyTimeline, nil),
			"NEM 2.0 Off-Peak block at 100%% SOC with dark net-load step must allow Standby")

		// 2. Under NEM 3.0 ($0.02 export) at 100% SOC with netSolarKWH >= 0, Standby is pruned (solar refills for free).
		nem3Timeline := []planInterval{sunnyTimeline[0], sunnyTimeline[1], sunnyTimeline[2]}
		nem3Timeline[0].exportRate = 0.02
		nem3Timeline[1].exportRate = 0.02
		nem3Blocks := []timelineBlock{touBlocks[0], touBlocks[1]}
		nem3Blocks[0].minExportRate = 0.02
		nem3Blocks[0].maxExportRate = 0.02
		assert.False(t, isBlockActionAllowed(0, nem3Blocks[0], blockActionChoice{actionType: blockActionStandby}, nem3Blocks, state100, nil, postHorizonValuation{knownPostHorizonRate: 0.22558}, nemSettings, types.SystemStatus{}, nem3Timeline, nil),
			"NEM 3.0 Off-Peak block at 100%% SOC with netSolarKWH >= 0 must prune Standby")

		// 3. On-Peak block (isHighestPrice == true) must still disallow Standby.
		assert.False(t, isBlockActionAllowed(1, touBlocks[1], blockActionChoice{actionType: blockActionStandby}, touBlocks, state100, nil, postHorizonValuation{knownPostHorizonRate: 0.22558}, nemSettings, types.SystemStatus{}, sunnyTimeline, nil),
			"NEM 2.0 On-Peak block must not allow Standby when no higher rate lies ahead")
	})

	t.Run("DirectSolarExport_RequiredFloorSOCAndTrickleGuard", func(t *testing.T) {
		t.Parallel()
		sett := types.Settings{
			ManageTOUSchedules: true,
			GridExportSolar:    true,
			MinBatterySOC:      10.0,
		}
		blocks := []timelineBlock{
			{startIdx: 0, endIdx: 0, durationHours: 1.0, minSOC: 10.0, minImportRate: 0.05, avgImportRate: 0.05, maxImportRate: 0.05, minExportRate: 0.02, maxExportRate: 0.02, isLowestPrice: true},
			{startIdx: 1, endIdx: 1, durationHours: 1.0, minSOC: 10.0, minImportRate: 0.30, avgImportRate: 0.30, maxImportRate: 0.30, minExportRate: 0.25, maxExportRate: 0.25, isHighestPrice: true},
		}
		// Significant solar (2.0 kWh) with 1.0 kWh load => +1.0 kWh net solar (~6.3% SOC on 15 kWh battery at ~95% sqrt(eff)).
		tlSig := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.05, exportRate: 0.02, loadKWH: 1.0, solarKWH: 0.0, minSOC: 10.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.30, exportRate: 0.25, loadKWH: 1.0, solarKWH: 2.0, minSOC: 10.0},
		}
		state50 := planState{soc: 50.0, capacityKWH: 15.0, energyKWH: 7.5}

		// Reachable targetSOC (55% <= ~56.3% maxReachableSOC) is allowed; unreachable targetSOC (80%) is rejected.
		assert.True(t, isBlockActionAllowed(1, blocks[1], blockActionChoice{actionType: blockActionDirectSolarExport, targetSOC: 55.0}, blocks, state50, nil, postHorizonValuation{knownPostHorizonRate: 0.05}, sett, types.SystemStatus{}, tlSig, nil),
			"DirectSolarExport should be allowed when targetSOC is within maxReachableSOC")
		assert.False(t, isBlockActionAllowed(1, blocks[1], blockActionChoice{actionType: blockActionDirectSolarExport, targetSOC: 80.0}, blocks, state50, nil, postHorizonValuation{knownPostHorizonRate: 0.05}, sett, types.SystemStatus{}, tlSig, nil),
			"DirectSolarExport must be pruned when targetSOC exceeds maxReachableSOC")

		// Continuing trickle solar at block 0 (0.08 kWh in 1h: >= minSolarGenerationKW=0.05, < minSignificantSolarKW=0.10):
		// allowed when startState.soc >= requiredFloorSOC, rejected when targetSOC > startState.soc.
		trickleBlocks := []timelineBlock{
			{startIdx: 0, endIdx: 0, durationHours: 1.0, minSOC: 10.0, minImportRate: 0.30, avgImportRate: 0.30, maxImportRate: 0.30, minExportRate: 0.25, maxExportRate: 0.25, isHighestPrice: true},
			{startIdx: 1, endIdx: 1, durationHours: 1.0, minSOC: 10.0, minImportRate: 0.05, avgImportRate: 0.05, maxImportRate: 0.05, minExportRate: 0.02, maxExportRate: 0.02, isLowestPrice: true},
		}
		tlTrickle := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.30, exportRate: 0.25, loadKWH: 1.0, solarKWH: 0.08, minSOC: 10.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.05, exportRate: 0.02, loadKWH: 1.0, solarKWH: 0.0, minSOC: 10.0},
		}
		lastAct := &types.Action{SolarMode: types.SolarModeExport}
		assert.True(t, isBlockActionAllowed(0, trickleBlocks[0], blockActionChoice{actionType: blockActionDirectSolarExport, targetSOC: 50.0}, trickleBlocks, state50, nil, postHorizonValuation{knownPostHorizonRate: 0.05}, sett, types.SystemStatus{}, tlTrickle, lastAct),
			"Continuing trickle DirectSolarExport should be allowed when startState.soc meets targetSOC")
		assert.False(t, isBlockActionAllowed(0, trickleBlocks[0], blockActionChoice{actionType: blockActionDirectSolarExport, targetSOC: 60.0}, trickleBlocks, state50, nil, postHorizonValuation{knownPostHorizonRate: 0.05}, sett, types.SystemStatus{}, tlTrickle, lastAct),
			"Continuing trickle DirectSolarExport must be rejected when targetSOC exceeds startState.soc")
	})

	t.Run("Charge_AllowedAt98SOCFor100PercentReserveDeficit", func(t *testing.T) {
		t.Parallel()
		fullReserveBlock := blockExpensive
		fullReserveBlock.startIdx = 0
		fullReserveBlock.endIdx = 2
		fullReserveBlock.minSOC = 100.0
		fullReserveTimeline := make([]planInterval, 3)
		for i := range 3 {
			ti := now.Add(time.Duration(i*20) * time.Minute)
			fullReserveTimeline[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(20 * time.Minute),
				durationHours:     1.0 / 3.0,
				importRate:        0.40,
				exportRate:        0.05,
				batteryExportRate: 0.05,
				loadKWH:           0.3,
				minSOC:            100.0,
			}
		}

		// 94.0% and 94.8% SOC (< 100.0 - 5.05 = 94.95%) are substantial step-0 reserve deficits and must be allowed to charge to 100%.
		state94 := planState{soc: 94.0, capacityKWH: 13.5, time: now}
		state948 := planState{soc: 94.8, capacityKWH: 13.5, time: now}
		assert.True(t, isBlockActionAllowed(0, fullReserveBlock, blockActionChoice{actionType: blockActionCharge, targetSOC: 100.0}, []timelineBlock{fullReserveBlock}, state94, nil, postHorizonValuation{}, settings, types.SystemStatus{}, fullReserveTimeline, nil),
			"94.0%% SOC deficit on a 100%% reserve block must be allowed to charge")
		assert.True(t, isBlockActionAllowed(0, fullReserveBlock, blockActionChoice{actionType: blockActionCharge, targetSOC: 100.0}, []timelineBlock{fullReserveBlock}, state948, nil, postHorizonValuation{}, settings, types.SystemStatus{}, fullReserveTimeline, nil),
			"94.8%% SOC deficit (< 94.95%%) on a 100%% reserve block must be allowed to charge")

		// 98.0% and 99.0% SOC (>= 94.95%, within initialReserveDriftTolerancePct) must remain disallowed to avoid nuisance top-ups.
		state98 := planState{soc: 98.0, capacityKWH: 13.5, time: now}
		state99 := planState{soc: 99.0, capacityKWH: 13.5, time: now}
		assert.False(t, isBlockActionAllowed(0, fullReserveBlock, blockActionChoice{actionType: blockActionCharge, targetSOC: 100.0}, []timelineBlock{fullReserveBlock}, state98, nil, postHorizonValuation{}, settings, types.SystemStatus{}, fullReserveTimeline, nil),
			"98.0%% SOC within 5.05%% initial drift tolerance of 100%% reserve must remain disallowed")
		assert.False(t, isBlockActionAllowed(0, fullReserveBlock, blockActionChoice{actionType: blockActionCharge, targetSOC: 100.0}, []timelineBlock{fullReserveBlock}, state99, nil, postHorizonValuation{}, settings, types.SystemStatus{}, fullReserveTimeline, nil),
			"99.0%% SOC within 5.05%% initial drift tolerance of 100%% reserve must remain disallowed")

		// Normal 20% reserve block at 98.0% SOC must still be pruned by almostFullSOC.
		assert.False(t, isBlockActionAllowed(0, blockCheap, blockActionChoice{actionType: blockActionCharge, targetSOC: 100.0}, blocks, state98, nil, postHorizonValuation{knownPostHorizonRate: 0.40}, settings, types.SystemStatus{}, baseTimeline, nil),
			"98.0%% SOC on a 20%% reserve block must still be pruned by almostFullSOC")
	})

	t.Run("Charge_LearnedBatteryOverheadTriggersDeficitGate", func(t *testing.T) {
		t.Parallel()
		// Configure an arbitrage hurdle ($0.10) higher than the $0.06 price spread ($0.20 -> $0.26),
		// while the deficit-avoidance gate (gridChargePerKWH = $0.02) IS cleared by $0.06.
		// Battery has 45% SOC on 30 kWh with 20% reserve -> 7.5 kWh usable nominal.
		// Downstream 8h peak block has netSolarKWH = -6.8 kWh:
		// - Baseline (sqrt(0.90)=0.9487, 0W overhead): usable AC = 7.5 * 0.9487 = 7.115 kWh > 6.8 kWh -> no deficit -> pruned!
		// - Learned (DischargeEff=0.85, DischargeFixedKW=0.15 kW): usable AC = (7.5 - 8*0.15) * 0.85 = 5.355 kWh < 6.8 kWh -> deficit -> allowed!
		defSettings := settings
		defSettings.MinArbitrageDifferenceDollarsPerKWH = 0.10
		bOff := timelineBlock{
			startIdx:      0,
			endIdx:        2,
			durationHours: 1.0,
			minSOC:        20.0,
			minImportRate: 0.20,
			maxImportRate: 0.20,
			netSolarKWH:   0.0,
		}
		bPeak := timelineBlock{
			startIdx:             3,
			endIdx:               26,
			durationHours:        8.0,
			minSOC:               20.0,
			minImportRate:        0.26,
			maxImportRate:        0.26,
			maxBatteryExportRate: 0.05,
			netSolarKWH:          -6.8,
			isHighestPrice:       true,
		}
		pairBlocks := []timelineBlock{bOff, bPeak}
		cand := blockActionChoice{actionType: blockActionCharge, targetSOC: 80.0}

		baseState := planState{soc: 45.0, capacityKWH: 30.0, time: now}
		assert.False(t, isBlockActionAllowed(0, bOff, cand, pairBlocks, baseState, nil, postHorizonValuation{knownPostHorizonRate: 0.20}, defSettings, types.SystemStatus{}, baseTimeline, nil),
			"baseline efficiency should not hit deficit and must be pruned by $0.10 arbitrage gate")

		learnedState := baseState
		learnedState.batteryModel = BatteryModel{
			EffectiveCapacityKWH: 30.0,
			DischargeEff:         0.85,
			DischargeFixedKW:     0.15,
			ChargeEff:            0.90,
			Source:               "learned",
		}
		assert.True(t, isBlockActionAllowed(0, bOff, cand, pairBlocks, learnedState, nil, postHorizonValuation{knownPostHorizonRate: 0.20}, defSettings, types.SystemStatus{}, baseTimeline, nil),
			"learned discharge overhead must flip willHitDeficit=true and unlock deficit-avoidance charging")
	})

	t.Run("Standby_StepUpOnly_ScopedToDownstreamReserve", func(t *testing.T) {
		t.Parallel()

		// NEM 2.0 On-Peak ($0.3162, minSOC 20%) followed by Off-Peak ($0.2862, minSOC 40%).
		// Recharging at Off-Peak (($0.2862 + $0.02)/0.90 = $0.3402 >= $0.3162) justifies holding
		// only up to the 40% Off-Peak floor — never full-block Standby at 79.5% SOC or partial
		// Standby floors above 40%.
		st := types.Settings{
			GridChargeBatteries: true,
			GridExportSolar:     true,
			OptimizationProfile: "balanced",
			MinBatterySOC:       20.0,
		}
		tPeak := time.Date(2026, 12, 21, 18, 40, 0, 0, time.UTC)
		tl := []planInterval{
			{startTime: tPeak, endTime: tPeak.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.3162, exportRate: 0.3039, loadKWH: 0.30, minSOC: 20.0},
			{startTime: tPeak.Add(20 * time.Minute), endTime: tPeak.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.3162, exportRate: 0.3039, loadKWH: 0.30, minSOC: 20.0},
			{startTime: tPeak.Add(40 * time.Minute), endTime: tPeak.Add(60 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.2862, exportRate: 0.2739, loadKWH: 0.30, minSOC: 40.0},
		}
		bPeak := timelineBlock{
			startIdx: 0, endIdx: 1, durationHours: 2.0 / 3.0,
			minSOC: 20.0, minImportRate: 0.3162, maxImportRate: 0.3162, avgImportRate: 0.3162,
			maxExportRate: 0.3039, netSolarKWH: -0.60, isHighestPrice: true,
		}
		bOff := timelineBlock{
			startIdx: 2, endIdx: 2, durationHours: 1.0 / 3.0,
			minSOC: 40.0, minImportRate: 0.2862, maxImportRate: 0.2862, avgImportRate: 0.2862,
			maxExportRate: 0.2739, netSolarKWH: -0.30, isHighestPrice: false,
		}
		blocks := []timelineBlock{bPeak, bOff}

		highSOC := planState{soc: 79.5, energyKWH: 0.795 * 13.6, capacityKWH: 13.6, maxChargeKW: 5.0, maxDischargeKW: 5.0}
		assert.False(t, isBlockActionAllowed(0, bPeak, blockActionChoice{actionType: blockActionStandby}, blocks, highSOC, nil, postHorizonValuation{knownPostHorizonRate: 0.2862}, st, types.SystemStatus{}, tl, nil),
			"full-block Standby during On-Peak must be disallowed at 79.5% SOC when Off-Peak reserve step-up is 40%")
		assert.False(t, isBlockActionAllowed(0, bPeak, blockActionChoice{actionType: blockActionStandby, targetSOC: 60.0}, blocks, highSOC, nil, postHorizonValuation{knownPostHorizonRate: 0.2862}, st, types.SystemStatus{}, tl, nil),
			"partial-Load Standby floor above downstream 40% step-up must be disallowed during On-Peak")
		assert.True(t, isBlockActionAllowed(0, bPeak, blockActionChoice{actionType: blockActionStandby, targetSOC: 40.0}, blocks, highSOC, nil, postHorizonValuation{knownPostHorizonRate: 0.2862}, st, types.SystemStatus{}, tl, nil),
			"partial-Load Standby targeting the 40% downstream step-up must remain allowed")

		// At 41% SOC, discharging even the first 20m interval (~2.3% SOC) breaches 40%, so full-block Standby is allowed.
		nearStepUp := planState{soc: 41.0, energyKWH: 0.41 * 13.6, capacityKWH: 13.6, maxChargeKW: 5.0, maxDischargeKW: 5.0}
		assert.True(t, isBlockActionAllowed(0, bPeak, blockActionChoice{actionType: blockActionStandby}, blocks, nearStepUp, nil, postHorizonValuation{knownPostHorizonRate: 0.2862}, st, types.SystemStatus{}, tl, nil),
			"full-block Standby must be allowed when even 1 interval of Load would breach the 40% downstream step-up")

		// At 39% SOC (already below the 40% step-up), full-block Standby is allowed.
		belowStepUp := planState{soc: 39.0, energyKWH: 0.39 * 13.6, capacityKWH: 13.6, maxChargeKW: 5.0, maxDischargeKW: 5.0}
		assert.True(t, isBlockActionAllowed(0, bPeak, blockActionChoice{actionType: blockActionStandby}, blocks, belowStepUp, nil, postHorizonValuation{knownPostHorizonRate: 0.2862}, st, types.SystemStatus{}, tl, nil),
			"full-block Standby must be allowed when already at or below the 40% downstream step-up")
	})

	t.Run("Standby_DownstreamExportRate_RequiresExportableSolar", func(t *testing.T) {
		t.Parallel()
		// Flat $0.1556 import with NEM Credit Val=highest setting Exp=$0.2708 on every block.
		tStart := time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC)
		mkTL := func(sol1, load1 float64) []planInterval {
			return []planInterval{
				{startTime: tStart, endTime: tStart.Add(time.Hour), durationHours: 1.0, importRate: 0.1556, exportRate: 0.2708, loadKWH: 1.0, solarKWH: 0.0, minSOC: 15.0},
				{startTime: tStart.Add(time.Hour), endTime: tStart.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.1556, exportRate: 0.2708, loadKWH: load1, solarKWH: sol1, minSOC: 15.0},
			}
		}
		mkBlocks := func(sol1, load1 float64) []timelineBlock {
			return []timelineBlock{
				{startIdx: 0, endIdx: 0, durationHours: 1.0, minSOC: 15.0, minImportRate: 0.1556, avgImportRate: 0.1556, maxImportRate: 0.1556, maxExportRate: 0.2708, netSolarKWH: -1.0},
				{startIdx: 1, endIdx: 1, durationHours: 1.0, minSOC: 15.0, minImportRate: 0.1556, avgImportRate: 0.1556, maxImportRate: 0.1556, maxExportRate: 0.2708, netSolarKWH: sol1 - load1},
			}
		}
		stNoTOU := types.Settings{MinBatterySOC: 15.0, GridExportSolar: true, ManageTOUSchedules: false}
		stTOU := types.Settings{MinBatterySOC: 15.0, GridExportSolar: true, ManageTOUSchedules: true}
		state70 := planState{soc: 70.0, energyKWH: 0.70 * 15.0, capacityKWH: 15.0, maxChargeKW: 5.0, maxDischargeKW: 5.0}

		// 1. Dark downstream block (solarKWH == 0) must NOT unlock Standby even when maxExportRate ($0.2708) > minImportRate ($0.1556).
		darkTL := mkTL(0.0, 1.0)
		darkBlocks := mkBlocks(0.0, 1.0)
		assert.False(t, isBlockActionAllowed(0, darkBlocks[0], blockActionChoice{actionType: blockActionStandby}, darkBlocks, state70, nil, postHorizonValuation{knownPostHorizonRate: 0.1556}, stNoTOU, types.SystemStatus{}, darkTL, nil),
			"Dark downstream block with high NEM export credit must not unlock Standby (ManageTOU=false)")
		assert.False(t, isBlockActionAllowed(0, darkBlocks[0], blockActionChoice{actionType: blockActionStandby}, darkBlocks, state70, nil, postHorizonValuation{knownPostHorizonRate: 0.1556}, stTOU, types.SystemStatus{}, darkTL, nil),
			"Dark downstream block with high NEM export credit must not unlock Standby (ManageTOU=true)")

		// 2. Partial solar (0 < solarKWH <= loadKWH, e.g. 0.5 kW solar vs 1.0 kW load):
		// Disallowed when ManageTOU=false (SolarModeAny cannot export when solar <= load),
		// Allowed when ManageTOU=true (DirectSolarExport can export solar while battery covers load).
		partialTL := mkTL(0.5, 1.0)
		partialBlocks := mkBlocks(0.5, 1.0)
		assert.False(t, isBlockActionAllowed(0, partialBlocks[0], blockActionChoice{actionType: blockActionStandby}, partialBlocks, state70, nil, postHorizonValuation{knownPostHorizonRate: 0.1556}, stNoTOU, types.SystemStatus{}, partialTL, nil),
			"Partial solar (solar <= load) must not unlock Standby when ManageTOU=false")
		assert.True(t, isBlockActionAllowed(0, partialBlocks[0], blockActionChoice{actionType: blockActionStandby}, partialBlocks, state70, nil, postHorizonValuation{knownPostHorizonRate: 0.1556}, stTOU, types.SystemStatus{}, partialTL, nil),
			"Partial solar (>= minSignificantSolarKW) must still unlock Standby for DirectSolarExport when ManageTOU=true")

		// 3. Net solar surplus (solarKWH > loadKWH) unlocks Standby under both ManageTOU=false and ManageTOU=true.
		surplusTL := mkTL(2.0, 1.0)
		surplusBlocks := mkBlocks(2.0, 1.0)
		assert.True(t, isBlockActionAllowed(0, surplusBlocks[0], blockActionChoice{actionType: blockActionStandby}, surplusBlocks, state70, nil, postHorizonValuation{knownPostHorizonRate: 0.1556}, stNoTOU, types.SystemStatus{}, surplusTL, nil),
			"Downstream net solar surplus must unlock Standby")

		// 4. Flat NEM with ManageTOU=true forbids DirectSolarExport, so partial solar (solar <= load) must NOT unlock Standby.
		stFlatNEMTOU := stTOU
		stFlatNEMTOU.UtilityRateOptions.NetMeteringCredits = true
		assert.False(t, isBlockActionAllowed(0, partialBlocks[0], blockActionChoice{actionType: blockActionStandby}, partialBlocks, state70, nil, postHorizonValuation{knownPostHorizonRate: 0.1556}, stFlatNEMTOU, types.SystemStatus{}, partialTL, nil),
			"Flat NEM with ManageTOU=true must not unlock Standby on partial solar (DirectSolarExport is forbidden)")

		// 5. Merged block with low-export sunny interval ($0.05) + high-export dark interval ($0.2708):
		// No single interval has BOTH exportable solar and exportRate > $0.1556, so Standby must be disallowed.
		mergedTL := []planInterval{
			{startTime: tStart, endTime: tStart.Add(time.Hour), durationHours: 1.0, importRate: 0.1556, exportRate: 0.05, loadKWH: 1.0, solarKWH: 0.0, minSOC: 15.0},
			{startTime: tStart.Add(time.Hour), endTime: tStart.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.1556, exportRate: 0.05, loadKWH: 1.0, solarKWH: 3.0, minSOC: 15.0},
			{startTime: tStart.Add(2 * time.Hour), endTime: tStart.Add(3 * time.Hour), durationHours: 1.0, importRate: 0.1556, exportRate: 0.2708, loadKWH: 1.0, solarKWH: 0.0, minSOC: 15.0},
		}
		mergedBlocks := []timelineBlock{
			{startIdx: 0, endIdx: 0, durationHours: 1.0, minSOC: 15.0, minImportRate: 0.1556, avgImportRate: 0.1556, maxImportRate: 0.1556, maxExportRate: 0.05, netSolarKWH: -1.0},
			{startIdx: 1, endIdx: 2, durationHours: 2.0, minSOC: 15.0, minImportRate: 0.1556, avgImportRate: 0.1556, maxImportRate: 0.1556, maxExportRate: 0.2708, netSolarKWH: 1.0},
		}
		assert.False(t, isBlockActionAllowed(0, mergedBlocks[0], blockActionChoice{actionType: blockActionStandby}, mergedBlocks, state70, nil, postHorizonValuation{knownPostHorizonRate: 0.1556}, stTOU, types.SystemStatus{}, mergedTL, nil),
			"Merged block with low-export sunny interval + high-export dark interval must not unlock Standby")

		// 6. Post-horizon-only solar surplus allows Standby via isBlockActionAllowed,
		// and Day-1 high-export in-horizon solar is NOT suppressed by a Day-2 negative post-horizon export dip.
		postSunny := postHorizonValuation{
			knownPostHorizonRate:          0.1556,
			postHorizonSolarSurplusKWH:    4.0,
			postHorizonMinSolarExportRate: 0.1556,
			hasPostHorizonSolarSurplus:    true,
		}
		assert.True(t, isBlockActionAllowed(0, darkBlocks[0], blockActionChoice{actionType: blockActionStandby}, darkBlocks, state70, nil, postSunny, stNoTOU, types.SystemStatus{}, darkTL, nil),
			"Cloudy in-horizon + sunny post-horizon NEM must allow Standby")
		postNeg := postHorizonValuation{
			knownPostHorizonRate:          0.1556,
			postHorizonSolarSurplusKWH:    4.0,
			postHorizonMinSolarExportRate: -0.02,
			hasPostHorizonSolarSurplus:    true,
		}
		assert.True(t, isBlockActionAllowed(0, surplusBlocks[0], blockActionChoice{actionType: blockActionStandby}, surplusBlocks, state70, nil, postNeg, stNoTOU, types.SystemStatus{}, surplusTL, nil),
			"Day-1 high-export in-horizon solar must not be suppressed by a Day-2 negative post-horizon export dip")

		// 7. At 98% SOC (>= almostFullSOC), ManageTOU=true + partial solar (0.5 <= 1.0) at high export ($0.2708)
		// must still allow Standby for upcoming DirectSolarExport (consistent with <98% SOC).
		state98 := planState{soc: 98.0, energyKWH: 0.98 * 15.0, capacityKWH: 15.0, maxChargeKW: 5.0, maxDischargeKW: 5.0}
		assert.True(t, isBlockActionAllowed(0, partialBlocks[0], blockActionChoice{actionType: blockActionStandby}, partialBlocks, state98, nil, postHorizonValuation{knownPostHorizonRate: 0.1556}, stTOU, types.SystemStatus{}, partialTL, nil),
			"At 98% SOC with ManageTOU=true, partial solar at high export rate must allow Standby for DirectSolarExport")

		// 8. Dark downstream block with maxBatteryExportRate > minImportRate must NOT unlock Standby when
		// ManageTOUSchedules=false or IsFlatNetMetering()=true.
		darkBatExpBlocks := mkBlocks(0.0, 1.0)
		darkBatExpBlocks[1].maxBatteryExportRate = 0.2708
		stBatExpNoTOU := stNoTOU
		stBatExpNoTOU.GridExportBatteries = true
		assert.False(t, isBlockActionAllowed(0, darkBatExpBlocks[0], blockActionChoice{actionType: blockActionStandby}, darkBatExpBlocks, state70, nil, postHorizonValuation{knownPostHorizonRate: 0.1556}, stBatExpNoTOU, types.SystemStatus{}, darkTL, nil),
			"GridExportBatteries with ManageTOU=false must not unlock Standby on a dark block")
		stBatExpFlatNEM := stFlatNEMTOU
		stBatExpFlatNEM.GridExportBatteries = true
		assert.False(t, isBlockActionAllowed(0, darkBatExpBlocks[0], blockActionChoice{actionType: blockActionStandby}, darkBatExpBlocks, state70, nil, postHorizonValuation{knownPostHorizonRate: 0.1556}, stBatExpFlatNEM, types.SystemStatus{}, darkTL, nil),
			"GridExportBatteries on flat NEM must not unlock Standby on a dark block")
	})
}

func TestValidateCandidateTrajectory(t *testing.T) {
	t.Parallel()

	settings := types.Settings{
		GridChargeBatteries: true,
		GridExportBatteries: true,
		GridExportSolar:     true,
		ManageTOUSchedules:  true,
		OptimizationProfile: "balanced",
	}
	wear := wearRates{exportGatePerKWH: 0.05, arbitrageGatePerKWH: 0.05}
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	t.Run("Rejects_HoldThenCheaperExport", func(t *testing.T) {
		t.Parallel()
		// Interval 0: expensive import rate ($0.40), action Standby with home load importing from grid
		// Interval 1: cheaper export rate ($0.20), action Export
		timeline := []planInterval{
			{startTime: now, endTime: now.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.40, exportRate: 0.35, batteryExportRate: 0.35, loadKWH: 1.0, minSOC: 20.0},
			{startTime: now.Add(20 * time.Minute), endTime: now.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.25, exportRate: 0.20, batteryExportRate: 0.20, loadKWH: 0.2, minSOC: 20.0},
		}
		actions := []actionCandidate{
			{batteryMode: types.BatteryModeStandby},
			{batteryMode: types.BatteryModeExport, targetSOC: 20.0},
		}
		state := planState{soc: 80.0, energyKWH: 13.5 * 0.80, capacityKWH: 13.5, time: now}
		valid, reason := validateCandidateTrajectory(actions, timeline, settings, wear, 0.90, state, 0)
		assert.False(t, valid, "Should reject HoldThenCheaperExport")
		assert.Equal(t, "HoldThenCheaperExport", reason)
	})

	t.Run("Rejects_ExportThenCostlierHold", func(t *testing.T) {
		t.Parallel()
		// Interval 0: export at $0.20
		// Interval 1: standby hold at high import rate ($0.45)
		timeline := []planInterval{
			{startTime: now, endTime: now.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.25, exportRate: 0.20, batteryExportRate: 0.20, loadKWH: 0.2, minSOC: 20.0},
			{startTime: now.Add(20 * time.Minute), endTime: now.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.45, exportRate: 0.40, batteryExportRate: 0.40, loadKWH: 1.0, minSOC: 20.0},
		}
		actions := []actionCandidate{
			{batteryMode: types.BatteryModeExport, targetSOC: 20.0},
			{batteryMode: types.BatteryModeStandby},
		}
		state := planState{soc: 80.0, energyKWH: 13.5 * 0.80, capacityKWH: 13.5, time: now}
		valid, reason := validateCandidateTrajectory(actions, timeline, settings, wear, 0.90, state, 0)
		assert.False(t, valid, "Should reject ExportThenCostlierHold")
		assert.Equal(t, "ExportThenCostlierHold", reason)
	})

	t.Run("Rejects_UnprofitableGridChargeToExport", func(t *testing.T) {
		t.Parallel()
		// Grid charge at $0.20, export at $0.21. With wear.exportGatePerKWH = 0.05, raw spread ($0.01) is below gate!
		timeline := []planInterval{
			{startTime: now, endTime: now.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.20, exportRate: 0.15, batteryExportRate: 0.15, loadKWH: 0.1, minSOC: 20.0},
			{startTime: now.Add(20 * time.Minute), endTime: now.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.25, exportRate: 0.21, batteryExportRate: 0.21, loadKWH: 0.1, minSOC: 20.0},
		}
		actions := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, targetSOC: 100.0},
			{batteryMode: types.BatteryModeExport, targetSOC: 20.0},
		}
		state := planState{soc: 25.0, energyKWH: 13.5 * 0.25, capacityKWH: 13.5, time: now}
		valid, reason := validateCandidateTrajectory(actions, timeline, settings, wear, 0.90, state, 0)
		assert.False(t, valid, "Should reject UnprofitableGridChargeToExport")
		assert.Equal(t, "UnprofitableGridChargeToExport", reason)

		// Grid charge at $0.40, export at $0.46 with exportGatePerKWH = $0.05:
		// Raw spread is $0.06 >= $0.05 (even though $0.46 - $0.40/0.90 = $0.0156 < $0.05 if RTE were applied to the gate).
		timelineRawSpread := []planInterval{
			{startTime: now, endTime: now.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.40, exportRate: 0.15, batteryExportRate: 0.15, loadKWH: 0.1, minSOC: 20.0},
			{startTime: now.Add(20 * time.Minute), endTime: now.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.50, exportRate: 0.46, batteryExportRate: 0.46, loadKWH: 0.1, minSOC: 20.0},
		}
		validRaw, reasonRaw := validateCandidateTrajectory(actions, timelineRawSpread, settings, wear, 0.90, state, 0)
		assert.True(t, validRaw, "Export gate must compare raw rate spread ($0.46 - $0.40 = $0.06 >= $0.05) without dividing charge rate by RTE: "+reasonRaw)

		// Case A (minSOC > preChargeSOC): Grid charge from 20% (preChargeSOC = 20%) to ~65% at $0.20,
		// then drain in Load to an elevated 50% minSOC window, then drop minSOC to 20% and export (50% -> 20%) at $0.21.
		// Because 50% > min(preChargeSOC=20%, minSOC=50%) + 1.0, hasPriorCharge must NOT reset at interval 1.
		timelineElevatedMinSOC := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.20, exportRate: 0.15, batteryExportRate: 0.15, loadKWH: 0.1, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.25, exportRate: 0.15, batteryExportRate: 0.15, loadKWH: 3.0, minSOC: 50.0},
			{startTime: now.Add(2 * time.Hour), endTime: now.Add(3 * time.Hour), durationHours: 1.0, importRate: 0.25, exportRate: 0.21, batteryExportRate: 0.21, loadKWH: 0.1, minSOC: 20.0},
		}
		actionsElevatedMinSOC := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, targetSOC: 65.0},
			{batteryMode: types.BatteryModeLoad},
			{batteryMode: types.BatteryModeExport, targetSOC: 20.0},
		}
		state20 := planState{soc: 20.0, energyKWH: 13.5 * 0.20, capacityKWH: 13.5, maxChargeKW: 10.0, maxDischargeKW: 10.0, time: now}
		validElev, reasonElev := validateCandidateTrajectory(actionsElevatedMinSOC, timelineElevatedMinSOC, settings, wear, 0.90, state20, 0)
		assert.False(t, validElev, "Drain to elevated 50%% minSOC must not clear hasPriorCharge when preChargeSOC was 20%%")
		assert.Equal(t, "UnprofitableGridChargeToExport", reasonElev)

		// Case B (preChargeSOC > minSOC): Battery starts at 40% (above 30% minSOC), grid-charges to 55% at $0.2075,
		// then daytime Load drains it back to ~40% (<= preChargeSOC + 1.0, but still 10% above the 30% minSOC floor),
		// and finally exports 40% -> 30% at $0.2948 (spread $0.0873 < $0.10 exportGatePerKWH).
		// Because 40% > min(preChargeSOC=40%, minSOC=30%) + 1.0, hasPriorCharge must NOT reset and the export must be rejected.
		wear10Cents := wearRates{exportGatePerKWH: 0.10, arbitrageGatePerKWH: 0.03}
		timelineDrainToPreCharge := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.2075, exportRate: 0.2025, batteryExportRate: 0.2025, loadKWH: 0.1, minSOC: 30.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.2998, exportRate: 0.2948, batteryExportRate: 0.2948, loadKWH: 4.2, minSOC: 30.0},
			{startTime: now.Add(2 * time.Hour), endTime: now.Add(3 * time.Hour), durationHours: 1.0, importRate: 0.2998, exportRate: 0.2948, batteryExportRate: 0.2948, loadKWH: 0.1, minSOC: 30.0},
		}
		actionsDrainToPreCharge := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, targetSOC: 55.0},
			{batteryMode: types.BatteryModeLoad},
			{batteryMode: types.BatteryModeExport, targetSOC: 30.0},
		}
		state40 := planState{soc: 40.0, energyKWH: 30.0 * 0.40, capacityKWH: 30.0, maxChargeKW: 10.0, maxDischargeKW: 10.0, time: now}
		validPre, reasonPre := validateCandidateTrajectory(actionsDrainToPreCharge, timelineDrainToPreCharge, settings, wear10Cents, 0.90, state40, 0)
		assert.False(t, validPre, "Drain back to preChargeSOC (40%%) while still above minSOC (30%%) must not clear hasPriorCharge")
		assert.Equal(t, "UnprofitableGridChargeToExport", reasonPre)

		// Case C: When Load drains the battery all the way down to min(preChargeSOC, minSOC) (30%),
		// a subsequent free solar refill (30% -> 60%) and export (60% -> 30%) is decoupled and accepted.
		timelineFullDrainSolarRefill := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.2075, exportRate: 0.2025, batteryExportRate: 0.2025, loadKWH: 0.1, minSOC: 30.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.2998, exportRate: 0.2948, batteryExportRate: 0.2948, loadKWH: 8.0, minSOC: 30.0},
			{startTime: now.Add(2 * time.Hour), endTime: now.Add(3 * time.Hour), durationHours: 1.0, importRate: 0.2998, exportRate: 0.2948, batteryExportRate: 0.2948, loadKWH: 0.2, solarKWH: 10.0, minSOC: 30.0},
			{startTime: now.Add(3 * time.Hour), endTime: now.Add(4 * time.Hour), durationHours: 1.0, importRate: 0.2998, exportRate: 0.2948, batteryExportRate: 0.2948, loadKWH: 0.1, minSOC: 30.0},
		}
		actionsFullDrainSolarRefill := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, targetSOC: 55.0},
			{batteryMode: types.BatteryModeLoad},
			{batteryMode: types.BatteryModeLoad},
			{batteryMode: types.BatteryModeExport, targetSOC: 30.0},
		}
		validFullDrain, reasonFullDrain := validateCandidateTrajectory(actionsFullDrainSolarRefill, timelineFullDrainSolarRefill, settings, wear10Cents, 0.90, state40, 0)
		assert.True(t, validFullDrain, "Draining to min(preChargeSOC, minSOC) (30%%) before solar refill must clear hasPriorCharge: "+reasonFullDrain)

		// Case D: Forced VPP exports (vpp.price == 0, ambient batteryExportRate below charge rate + exportGatePerKWH)
		// after off-peak pre-charging, VPPPrep emergency top-up, or negative-price charging must be exempted.
		timelineNegBeforeVPP := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: -0.02, exportRate: 0.01, batteryExportRate: 0.01, loadKWH: 0.2, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.25, exportRate: 0.01, batteryExportRate: 0.01, loadKWH: 0.2, minSOC: 20.0},
		}
		actionsNegBeforeVPP := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, reason: types.ActionReasonAlwaysChargeBelowThreshold, targetSOC: 100.0},
			{batteryMode: types.BatteryModeExport, reason: types.ActionReasonVPPActive, targetSOC: 20.0},
		}
		validNegVPP, reasonNegVPP := validateCandidateTrajectory(actionsNegBeforeVPP, timelineNegBeforeVPP, settings, wear, 0.90, state20, 0)
		assert.True(t, validNegVPP, "Negative-price charge before zero-price VPP export must be valid: "+reasonNegVPP)

		// Case E: Mandatory VPPPrep clears hasPriorCharge (and VPPPrep emergency top-up does not set hasPriorCharge),
		// decoupling mandatory 100% VPP pre-charging from post-VPP exports.
		timelineMandatoryVPP := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.20, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.2, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.30, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.2, minSOC: 20.0},
			{startTime: now.Add(2 * time.Hour), endTime: now.Add(3 * time.Hour), durationHours: 1.0, importRate: 0.35, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.2, minSOC: 20.0},
			{startTime: now.Add(3 * time.Hour), endTime: now.Add(4 * time.Hour), durationHours: 1.0, importRate: 0.25, exportRate: 0.22, batteryExportRate: 0.22, loadKWH: 0.2, minSOC: 20.0},
		}
		actionsMandatoryVPP := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, targetSOC: 90.0},
			{batteryMode: types.BatteryModeChargeAny, reason: types.ActionReasonVPPPrep, targetSOC: 100.0},
			{batteryMode: types.BatteryModeExport, reason: types.ActionReasonVPPActive, targetSOC: 50.0},
			{batteryMode: types.BatteryModeExport, targetSOC: 20.0},
		}
		validMandVPP, reasonMandVPP := validateCandidateTrajectory(actionsMandatoryVPP, timelineMandatoryVPP, settings, wear, 0.90, state20, 0)
		assert.True(t, validMandVPP, "Mandatory VPPPrep must decouple prior charges and emergency top-ups from VPP and post-VPP exports: "+reasonMandVPP)

		// Case F: Non-mandatory VPPActive export:
		// - Partial discharge above min(preChargeSOC, minSOC) + 1.0 keeps hasPriorCharge set so later discretionary
		//   exports below wear.exportGatePerKWH are still rejected.
		// - Full discharge down to <= min(preChargeSOC, minSOC) + 1.0 clears hasPriorCharge so a subsequent solar
		//   refill + export is accepted.
		timelineNonMandPartialVPP := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.20, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.1, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.25, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.1, minSOC: 20.0},
			{startTime: now.Add(2 * time.Hour), endTime: now.Add(3 * time.Hour), durationHours: 1.0, importRate: 0.25, exportRate: 0.22, batteryExportRate: 0.22, loadKWH: 0.1, minSOC: 20.0},
		}
		actionsNonMandPartialVPP := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, targetSOC: 80.0},
			{batteryMode: types.BatteryModeExport, reason: types.ActionReasonVPPActive, targetSOC: 50.0},
			{batteryMode: types.BatteryModeExport, targetSOC: 20.0},
		}
		state20SlowDis := planState{soc: 20.0, energyKWH: 13.5 * 0.20, capacityKWH: 13.5, maxChargeKW: 10.0, maxDischargeKW: 4.0, time: now}
		validPartialVPP, reasonPartialVPP := validateCandidateTrajectory(actionsNonMandPartialVPP, timelineNonMandPartialVPP, settings, wear, 0.90, state20SlowDis, 0)
		assert.False(t, validPartialVPP, "Partial non-mandatory VPP discharge (~80%% -> ~50%% > 21%%) must keep hasPriorCharge set for later discretionary export")
		assert.Equal(t, "UnprofitableGridChargeToExport", reasonPartialVPP)

		timelineNonMandFullDrainVPP := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.20, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.1, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.25, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.1, minSOC: 20.0},
			{startTime: now.Add(2 * time.Hour), endTime: now.Add(3 * time.Hour), durationHours: 1.0, importRate: 0.25, exportRate: 0.22, batteryExportRate: 0.22, loadKWH: 0.2, solarKWH: 8.0, minSOC: 20.0},
			{startTime: now.Add(3 * time.Hour), endTime: now.Add(4 * time.Hour), durationHours: 1.0, importRate: 0.25, exportRate: 0.22, batteryExportRate: 0.22, loadKWH: 0.1, minSOC: 20.0},
		}
		actionsNonMandFullDrainVPP := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, targetSOC: 80.0},
			{batteryMode: types.BatteryModeExport, reason: types.ActionReasonVPPActive, targetSOC: 20.0},
			{batteryMode: types.BatteryModeLoad},
			{batteryMode: types.BatteryModeExport, targetSOC: 20.0},
		}
		validFullVPP, reasonFullVPP := validateCandidateTrajectory(actionsNonMandFullDrainVPP, timelineNonMandFullDrainVPP, settings, wear, 0.90, state20, 0)
		assert.True(t, validFullVPP, "Non-mandatory VPP discharge down to min(preChargeSOC, minSOC) (20%%) must clear hasPriorCharge before solar refill: "+reasonFullVPP)
	})

	t.Run("Rejects_UnprofitableExportToGridCharge", func(t *testing.T) {
		t.Parallel()
		wear4Cents := wearRates{exportGatePerKWH: 0.04, arbitrageGatePerKWH: 0.02}
		state80 := planState{soc: 80.0, energyKWH: 13.5 * 0.80, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}

		// 1. Export at $0.0940 followed by grid charge at $0.05503 (raw spread $0.03897 < $0.04 gate) -> rejected.
		timelineBelowGate := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.31443, exportRate: 0.0940, batteryExportRate: 0.0940, loadKWH: 0.5, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.05503, exportRate: 0.02375, batteryExportRate: 0.02375, loadKWH: 0.5, minSOC: 40.0},
		}
		actionsExportThenCharge := []actionCandidate{
			{batteryMode: types.BatteryModeExport, targetSOC: 20.0},
			{batteryMode: types.BatteryModeChargeAny, targetSOC: 60.0},
		}
		validBelow, reasonBelow := validateCandidateTrajectory(actionsExportThenCharge, timelineBelowGate, settings, wear4Cents, 0.90, state80, 0)
		assert.False(t, validBelow, "Should reject UnprofitableExportToGridCharge when exportRate - importRate < exportGatePerKWH")
		assert.Equal(t, "UnprofitableExportToGridCharge", reasonBelow)

		// 2. Export at $0.1000 followed by grid charge at $0.05503 (raw spread $0.04497 >= $0.04 gate) -> accepted.
		timelineAboveGate := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.31443, exportRate: 0.1000, batteryExportRate: 0.1000, loadKWH: 0.5, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.05503, exportRate: 0.02375, batteryExportRate: 0.02375, loadKWH: 0.5, minSOC: 40.0},
		}
		validAbove, reasonAbove := validateCandidateTrajectory(actionsExportThenCharge, timelineAboveGate, settings, wear4Cents, 0.90, state80, 0)
		assert.True(t, validAbove, "Spread of $0.045/kWh must clear $0.04/kWh exportGatePerKWH: "+reasonAbove)

		// 3. Intervening full solar refill (to >= 98% SOC in BatteryModeLoad) decouples the earlier export from a later grid charge.
		timelineSolarRefill := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.31443, exportRate: 0.0940, batteryExportRate: 0.0940, loadKWH: 0.5, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(4 * time.Hour), durationHours: 3.0, importRate: 0.10481, exportRate: 0.02375, batteryExportRate: 0.02375, loadKWH: 0.5, solarKWH: 15.0, minSOC: 20.0},
			{startTime: now.Add(4 * time.Hour), endTime: now.Add(6 * time.Hour), durationHours: 2.0, importRate: 0.31443, exportRate: 0.0940, batteryExportRate: 0.0940, loadKWH: 8.0, minSOC: 20.0},
			{startTime: now.Add(6 * time.Hour), endTime: now.Add(7 * time.Hour), durationHours: 1.0, importRate: 0.05503, exportRate: 0.02375, batteryExportRate: 0.02375, loadKWH: 0.5, minSOC: 40.0},
		}
		actionsWithSolarRefill := []actionCandidate{
			{batteryMode: types.BatteryModeExport, targetSOC: 20.0},
			{batteryMode: types.BatteryModeLoad},
			{batteryMode: types.BatteryModeLoad},
			{batteryMode: types.BatteryModeChargeAny, targetSOC: 80.0},
		}
		validRefill, reasonRefill := validateCandidateTrajectory(actionsWithSolarRefill, timelineSolarRefill, settings, wear4Cents, 0.90, state80, 0)
		assert.True(t, validRefill, "Full solar refill between export and later grid charge must decouple the cycle: "+reasonRefill)
	})

	t.Run("Accepts_ProfitableArbitrageTrajectory", func(t *testing.T) {
		t.Parallel()
		// Grid charge at $0.05, export at $0.40. Margin is huge.
		timeline := []planInterval{
			{startTime: now, endTime: now.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.05, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 0.1, minSOC: 20.0},
			{startTime: now.Add(20 * time.Minute), endTime: now.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.45, exportRate: 0.40, batteryExportRate: 0.40, loadKWH: 0.1, minSOC: 20.0},
		}
		actions := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, targetSOC: 100.0},
			{batteryMode: types.BatteryModeExport, targetSOC: 20.0},
		}
		state := planState{soc: 25.0, energyKWH: 13.5 * 0.25, capacityKWH: 13.5, time: now}
		valid, reason := validateCandidateTrajectory(actions, timeline, settings, wear, 0.90, state, 0)
		assert.True(t, valid, "Should accept highly profitable arbitrage trajectory: "+reason)
	})

	t.Run("HoldThenCheaperExport_And_ExportThenCostlierHold_EnforceExportGateWithoutSummingWear", func(t *testing.T) {
		t.Parallel()
		// User configured MinBatteryExportDifference = $0.07/kWh with BatteryExportDegradation = $0.05/kWh.
		// getWearRates must set exportGatePerKWH = $0.07/kWh (without summing them to $0.12/kWh).
		exportGateSettings := settings
		exportGateSettings.MinBatteryExportDifferenceDollarsPerKWH = 0.07
		wearGate := getWearRates(exportGateSettings, exportGateSettings.GetOptimizationParams())
		assert.InDelta(t, 0.07, wearGate.exportGatePerKWH, 1e-6)

		state80 := planState{soc: 80.0, energyKWH: 13.5 * 0.80, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}

		// 1. Spread $0.0438/kWh ($0.5038 export - $0.4600 import) is below $0.07/kWh exportGatePerKWH -> rejected.
		timelineBelowGate := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.4600, exportRate: 0.4600, batteryExportRate: 0.4600, loadKWH: 1.5, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.5900, exportRate: 0.5038, batteryExportRate: 0.5038, loadKWH: 1.0, minSOC: 20.0},
		}
		actionsHoldExport := []actionCandidate{
			{batteryMode: types.BatteryModeStandby},
			{batteryMode: types.BatteryModeExport, targetSOC: 20.0},
		}
		validBelow, reasonBelow := validateCandidateTrajectory(actionsHoldExport, timelineBelowGate, exportGateSettings, wearGate, 0.90, state80, 0)
		assert.False(t, validBelow)
		assert.Equal(t, "HoldThenCheaperExport", reasonBelow)

		// 2. Spread $0.0800/kWh ($0.6700 export - $0.5900 import) clears $0.07/kWh exportGatePerKWH -> accepted.
		timelineAboveGate := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.5900, exportRate: 0.5000, batteryExportRate: 0.5000, loadKWH: 1.5, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.5900, exportRate: 0.6700, batteryExportRate: 0.6700, loadKWH: 1.0, minSOC: 20.0},
		}
		validAbove, reasonAbove := validateCandidateTrajectory(actionsHoldExport, timelineAboveGate, exportGateSettings, wearGate, 0.90, state80, 0)
		assert.True(t, validAbove, "Spread of $0.08/kWh must clear $0.07/kWh export gate without adding degradation on top: "+reasonAbove)

		// 3. Single-period export that drains all the way to minSOC (states[j+1].soc == 20.0% <= minSOC+1.0)
		// after a Standby interval with light net grid import (0.08 kWh in 20m) must still be rejected by
		// HoldThenCheaperExport when exportRate - importRate ($0.29482 - $0.20754 = $0.08728) < exportGatePerKWH ($0.09).
		eversourceGateSettings := settings
		eversourceGateSettings.MinBatteryExportDifferenceDollarsPerKWH = 0.09
		eversourceWear := getWearRates(eversourceGateSettings, eversourceGateSettings.GetOptimizationParams())
		stateNearReserve := planState{soc: 22.5, energyKWH: 30.0 * 0.225, capacityKWH: 30.0, maxChargeKW: 10.0, maxDischargeKW: 10.0, time: now}
		timelineDrainToReserve := []planInterval{
			{startTime: now, endTime: now.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.20754, exportRate: 0.20254, batteryExportRate: 0.20254, loadKWH: 0.27, solarKWH: 0.19, minSOC: 20.0},
			{startTime: now.Add(20 * time.Minute), endTime: now.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.29982, exportRate: 0.29482, batteryExportRate: 0.29482, loadKWH: 0.16, solarKWH: 0.0, minSOC: 20.0},
		}
		validDrain, reasonDrain := validateCandidateTrajectory(actionsHoldExport, timelineDrainToReserve, eversourceGateSettings, eversourceWear, 0.90, stateNearReserve, 0)
		assert.False(t, validDrain, "Export step that finishes at minSOC must not bypass HoldThenCheaperExport")
		assert.Equal(t, "HoldThenCheaperExport", reasonDrain)

		// 4. Tracking minSOCSinceStandby: When interval 0 holds in Standby at 35% SOC (importing from the grid),
		// interval 1 charges from free rooftop solar to 55% SOC, and interval 2 covers peak load down to 45% SOC
		// (so minSOCSinceStandby remains 35%), exporting only the net solar surplus down to 35% in interval 3
		// is allowed even when exportRate - importRate ($0.08728) < exportGatePerKWH ($0.09), whereas exporting
		// below minSOCSinceStandby (down to 25%) dips into the Standby cushion and is rejected.
		state35 := planState{soc: 35.0, energyKWH: 30.0 * 0.35, capacityKWH: 30.0, maxChargeKW: 10.0, maxDischargeKW: 10.0, time: now}
		timelineSolarSurplusAfterStandby := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.20754, exportRate: 0.20254, batteryExportRate: 0.20254, loadKWH: 0.50, solarKWH: 0.0, minSOC: 25.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.20754, exportRate: 0.20254, batteryExportRate: 0.20254, loadKWH: 0.50, solarKWH: 7.0, minSOC: 25.0},
			{startTime: now.Add(2 * time.Hour), endTime: now.Add(3 * time.Hour), durationHours: 1.0, importRate: 0.29982, exportRate: 0.29482, batteryExportRate: 0.29482, loadKWH: 2.50, solarKWH: 0.0, minSOC: 25.0},
			{startTime: now.Add(3 * time.Hour), endTime: now.Add(4 * time.Hour), durationHours: 1.0, importRate: 0.29982, exportRate: 0.29482, batteryExportRate: 0.29482, loadKWH: 0.30, solarKWH: 0.0, minSOC: 25.0},
		}
		actionsExportOnlySolarSurplus := []actionCandidate{
			{batteryMode: types.BatteryModeStandby},
			{batteryMode: types.BatteryModeLoad},
			{batteryMode: types.BatteryModeLoad},
			{batteryMode: types.BatteryModeExport, targetSOC: 35.0},
		}
		validSolarSurplus, reasonSolarSurplus := validateCandidateTrajectory(actionsExportOnlySolarSurplus, timelineSolarSurplusAfterStandby, eversourceGateSettings, eversourceWear, 0.90, state35, 0)
		assert.True(t, validSolarSurplus, "Exporting only net solar surplus down to minSOCSinceStandby (35%%) must be allowed: "+reasonSolarSurplus)

		actionsExportIntoStandbyCushion := []actionCandidate{
			{batteryMode: types.BatteryModeStandby},
			{batteryMode: types.BatteryModeLoad},
			{batteryMode: types.BatteryModeLoad},
			{batteryMode: types.BatteryModeExport, targetSOC: 25.0},
		}
		validIntoCushion, reasonIntoCushion := validateCandidateTrajectory(actionsExportIntoStandbyCushion, timelineSolarSurplusAfterStandby, eversourceGateSettings, eversourceWear, 0.90, state35, 0)
		assert.False(t, validIntoCushion, "Exporting below minSOCSinceStandby (dipping into Standby cushion) must still be rejected when spread < exportGatePerKWH")
		assert.Equal(t, "HoldThenCheaperExport", reasonIntoCushion)
	})

	t.Run("EnforcesReserveDeficitRecovery_AndAllowsContinuousChargeWhenMinSOCUnreachable", func(t *testing.T) {
		t.Parallel()
		state20 := planState{soc: 20.0, energyKWH: 13.5 * 0.20, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}

		// 1. Stopping ChargeAny at ~53% SOC inside an 80% minSOC window must be rejected as UnrecoveredReserveDeficit.
		timeline80 := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.10, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 0.5, minSOC: 80.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.10, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 0.5, minSOC: 80.0},
		}
		actionsStopEarly := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, targetSOC: 50.0},
			{batteryMode: types.BatteryModeLoad},
		}
		validStop, reasonStop := validateCandidateTrajectory(actionsStopEarly, timeline80, settings, wear, 0.90, state20, 0)
		assert.False(t, validStop)
		assert.Equal(t, "UnrecoveredReserveDeficit", reasonStop)

		// 2. Failing to charge during a future minSOC step-up (20% -> 50% in hour 1) must be rejected as UnrecoveredReserveDeficit.
		timelineFutureStepUp := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.10, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 0.5, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.10, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 0.5, minSOC: 50.0},
		}
		actionsIgnoreFuture := []actionCandidate{
			{batteryMode: types.BatteryModeLoad},
			{batteryMode: types.BatteryModeLoad},
		}
		validFuture, reasonFuture := validateCandidateTrajectory(actionsIgnoreFuture, timelineFutureStepUp, settings, wear, 0.90, state20, 0)
		assert.False(t, validFuture)
		assert.Equal(t, "UnrecoveredReserveDeficit", reasonFuture)

		// 3. Impossible-to-reach minSOC (minSOC = 100% in a single 1-hour window starting at 20% SOC, where 5 kW
		// charging on a 13.5 kWh battery only reaches ~55% SOC): continuous ChargeAny must be allowed!
		timelineUnreachable := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.10, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 0.5, minSOC: 100.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.10, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 0.5, minSOC: 20.0},
		}
		actionsContinuousCharge := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, targetSOC: 100.0},
			{batteryMode: types.BatteryModeLoad},
		}
		validUnreach, reasonUnreach := validateCandidateTrajectory(actionsContinuousCharge, timelineUnreachable, settings, wear, 0.90, state20, 0)
		assert.True(t, validUnreach, "Continuous ChargeAny during an unreachable minSOC window must be allowed: "+reasonUnreach)
	})

	t.Run("SeparateBatteryExport_MarginalAndDirectSolarExportDominance", func(t *testing.T) {
		t.Parallel()
		state60 := planState{soc: 60.0, energyKWH: 8.1, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0}

		// 1. Standby at $0.20 followed by BatteryModeExport dumping battery (batExportKWH > 0) where solar export is $0.35
		//    but battery export is $0.05 -> must be rejected as HoldThenCheaperExport!
		tlBatDump := []planInterval{
			{
				startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0,
				importRate: 0.20, exportRate: 0.10, batteryExportRate: 0.05, loadKWH: 2.0, minSOC: 20.0,
				price: types.Price{SeparateBatteryGenerationCredit: true},
			},
			{
				startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0,
				importRate: 0.25, exportRate: 0.35, batteryExportRate: 0.05, loadKWH: 1.0, solarKWH: 2.0, minSOC: 20.0,
				price: types.Price{SeparateBatteryGenerationCredit: true},
			},
		}
		actsBatDump := []actionCandidate{
			{batteryMode: types.BatteryModeStandby, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeExport, solarMode: types.SolarModeAny, targetSOC: 20.0},
		}
		validDump, reasonDump := validateCandidateTrajectory(actsBatDump, tlBatDump, settings, wear, 0.90, state60, 0)
		assert.False(t, validDump)
		assert.Equal(t, "HoldThenCheaperExport", reasonDump)

		// 2. Standby at $0.20 followed by DirectSolarExport (BatteryModeLoad + SolarModeExport) where solar exportRate
		//    is only $0.15 (< $0.20) -> must also be rejected as HoldThenCheaperExport!
		tlCheaperSolarExp := []planInterval{
			{
				startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0,
				importRate: 0.20, exportRate: 0.10, batteryExportRate: 0.00, loadKWH: 2.0, minSOC: 20.0,
				price: types.Price{SeparateBatteryGenerationCredit: true},
			},
			{
				startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0,
				importRate: 0.20, exportRate: 0.15, batteryExportRate: 0.00, loadKWH: 2.0, solarKWH: 3.0, minSOC: 20.0,
				price: types.Price{SeparateBatteryGenerationCredit: true},
			},
		}
		actsCheaperSolarExp := []actionCandidate{
			{batteryMode: types.BatteryModeStandby, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeExport},
		}
		validSolExp, reasonSolExp := validateCandidateTrajectory(actsCheaperSolarExp, tlCheaperSolarExp, settings, wear, 0.90, state60, 0)
		assert.False(t, validSolExp)
		assert.Equal(t, "HoldThenCheaperExport", reasonSolExp)

		// 3. Standby at $0.20 followed by DirectSolarExport where solar exportRate is $0.35 (clears solarExportPerKWH hurdle)
		//    even though batteryExportRate is $0.00 -> must be ALLOWED!
		tlProfitableSolarExp := []planInterval{
			tlCheaperSolarExp[0],
			{
				startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0,
				importRate: 0.25, exportRate: 0.35, batteryExportRate: 0.00, loadKWH: 2.0, solarKWH: 3.0, minSOC: 20.0,
				price: types.Price{SeparateBatteryGenerationCredit: true},
			},
		}
		validProfSol, reasonProfSol := validateCandidateTrajectory(actsCheaperSolarExp, tlProfitableSolarExp, settings, wear, 0.90, state60, 0)
		assert.True(t, validProfSol, "Profitable DirectSolarExport should be allowed when batteryExportRate is $0: "+reasonProfSol)
	})

	t.Run("FutureReserveStepUp_BufferMeasuredFromDeficitStart", func(t *testing.T) {
		t.Parallel()
		settings := types.Settings{
			GridChargeBatteries: true,
			MinBatterySOC:       5.0,
		}
		wear := wearRates{}
		t0 := time.Date(2026, 11, 20, 8, 43, 0, 0, time.UTC)
		t0900 := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
		state115 := planState{soc: 11.5, energyKWH: 15.0 * 0.115, capacityKWH: 15.0, maxChargeKW: 8.0, maxDischargeKW: 10.0, time: t0}

		// Step 0 (08:43-09:00): On-Peak minSOC=5% (NOT in deficit: 11.5% -> 11.4%).
		// Step 1 (09:00-09:20): Off-Peak minSOC=15% (deficit begins here: 11.4% -> 13.4% < 13.95%).
		// Step 2 (09:20-09:40): Solar recovers SOC from 13.4% -> 15.5% (>= 13.95%), starting 20m after deficit began.
		tlSolarRecovers := []planInterval{
			{startTime: t0, endTime: t0900, durationHours: 17.0 / 60.0, importRate: 0.3144, exportRate: 0.0940, loadKWH: 0.53, solarKWH: 0.52, minSOC: 5.0},
			{startTime: t0900, endTime: t0900.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 0.65, solarKWH: 0.97, minSOC: 15.0},
			{startTime: t0900.Add(20 * time.Minute), endTime: t0900.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 0.65, solarKWH: 0.97, minSOC: 15.0},
		}
		allLoad := []actionCandidate{
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
		}
		valid, reason := validateCandidateTrajectory(allLoad, tlSolarRecovers, settings, wear, 0.90, state115, 0)
		assert.True(t, valid, "Future 09:00 reserve step-up that recovers via solar in 09:20-09:40 must be valid: "+reason)

		// If solar does NOT recover until 09:40-10:00 (40m after 09:00 deficit began, > 20m buffer), must still be rejected.
		tlSlowRecovery := []planInterval{
			tlSolarRecovers[0],
			{startTime: t0900, endTime: t0900.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 0.65, solarKWH: 0.70, minSOC: 15.0},
			{startTime: t0900.Add(20 * time.Minute), endTime: t0900.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 0.65, solarKWH: 0.70, minSOC: 15.0},
			{startTime: t0900.Add(40 * time.Minute), endTime: t0900.Add(60 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 0.65, solarKWH: 2.00, minSOC: 15.0},
		}
		allLoad4 := append(allLoad, actionCandidate{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny})
		validSlow, reasonSlow := validateCandidateTrajectory(allLoad4, tlSlowRecovery, settings, wear, 0.90, state115, 0)
		assert.False(t, validSlow)
		assert.Equal(t, "UnrecoveredReserveDeficit", reasonSlow)

		// Step-0 deficit with exhausted initialDeficitWait (20m) must still be rejected (no perpetual deferral),
		// even when step 0 is a short 45-second partial interval.
		tlStep0Deficit := tlSolarRecovers[1:]
		state95At0900 := planState{soc: 9.5, energyKWH: 15.0 * 0.095, capacityKWH: 15.0, maxChargeKW: 8.0, maxDischargeKW: 10.0, time: t0900}
		validExhausted, reasonExhausted := validateCandidateTrajectory(allLoad[:2], tlStep0Deficit, settings, wear, 0.90, state95At0900, chargeCompletionBufferDuration)
		assert.False(t, validExhausted)
		assert.Equal(t, "DeficitNeverRecharged", reasonExhausted)

		tlShortStep0 := []planInterval{
			{startTime: t0900.Add(-45 * time.Second), endTime: t0900, durationHours: 45.0 / 3600.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 0.02, solarKWH: 0.01, minSOC: 15.0},
			{startTime: t0900, endTime: t0900.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 0.65, solarKWH: 0.97, minSOC: 15.0},
		}
		actsShortStep0 := []actionCandidate{
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeChargeAny, solarMode: types.SolarModeAny},
		}
		validShort, reasonShort := validateCandidateTrajectory(actsShortStep0, tlShortStep0, settings, wear, 0.90, state95At0900, chargeCompletionBufferDuration)
		assert.False(t, validShort)
		assert.Equal(t, "ExceededMaxReserveDeficitWait", reasonShort)

		// End-to-end block search on a 45-second boundary sliver with a cheaper step-1 rate ($0.1048 vs $0.1300)
		// and exhausted initialDeficitWait must charge immediately at step 0 without critiqueBlockPlan fallback.
		cSliver := NewController()
		sliverStart := t0900.Add(-45 * time.Second)
		tlSliverCheaperStep1 := []planInterval{
			{startTime: sliverStart, endTime: t0900, durationHours: 45.0 / 3600.0, importRate: 0.1300, exportRate: 0.0238, batteryExportRate: 0.0238, loadKWH: 0.02, solarKWH: 0.01, minSOC: 15.0},
			{startTime: t0900, endTime: t0900.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.0238, batteryExportRate: 0.0238, loadKWH: 0.65, solarKWH: 0.20, minSOC: 15.0},
			{startTime: t0900.Add(20 * time.Minute), endTime: t0900.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.0238, batteryExportRate: 0.0238, loadKWH: 0.65, solarKWH: 0.20, minSOC: 15.0},
		}
		stateSliver := state95At0900
		stateSliver.time = sliverStart
		lastActExhausted := &types.Action{
			Timestamp:    sliverStart.Add(-20 * time.Minute),
			BatteryMode:  types.BatteryModeStandby,
			ReserveSOC:   15.0,
			SystemStatus: types.SystemStatus{BatterySOC: 9.5},
		}
		sliverBlocks := buildTimelineBlocks(context.Background(), tlSliverCheaperStep1, nil, settings, types.SystemStatus{}, nil)
		_, sliverScore := critiqueBlockPlan(context.Background(), sliverBlocks, tlSliverCheaperStep1, stateSliver, nil, postHorizonValuation{knownPostHorizonRate: 0.1048}, settings, types.SystemStatus{}, lastActExhausted, chargeCompletionBufferDuration, nil, nil)
		assert.Less(t, sliverScore, math.MaxFloat64, "critiqueBlockPlan must find a valid trajectory on a 45s deficit sliver with exhausted wait")
		sliverPath := cSliver.searchOptimalPlanBlocks(context.Background(), tlSliverCheaperStep1, stateSliver, nil, postHorizonValuation{knownPostHorizonRate: 0.1048}, settings, types.SystemStatus{BatteryCapacityKWH: 15.0, BatterySOC: 9.5}, lastActExhausted, nil)
		if assert.NotEmpty(t, sliverPath.actions) {
			assert.Equal(t, types.BatteryModeChargeAny, sliverPath.actions[0].batteryMode, "Must recharge immediately on 45s boundary sliver when initialDeficitWait is exhausted")
			validSliverPath, reasonSliverPath := validateCandidateTrajectory(sliverPath.actions, tlSliverCheaperStep1, settings, wear, 0.90, stateSliver, chargeCompletionBufferDuration)
			assert.True(t, validSliverPath, "Selected sliver plan must pass trajectory validation: "+reasonSliverPath)
		}

		// Reserve-window-end loophole: dropping minSOC from 50% -> 5% at k=i+1 must NOT count as recovering timeline[i]'s 50% deficit.
		state25 := planState{soc: 25.0, energyKWH: 15.0 * 0.25, capacityKWH: 15.0, maxChargeKW: 8.0, maxDischargeKW: 10.0, time: t0900}
		tlDropMinSOC := []planInterval{
			{startTime: t0900, endTime: t0900.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 0.50, solarKWH: 0.50, minSOC: 50.0},
			{startTime: t0900.Add(20 * time.Minute), endTime: t0900.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 0.50, solarKWH: 0.50, minSOC: 5.0},
		}
		validDrop, reasonDrop := validateCandidateTrajectory(allLoad[:2], tlDropMinSOC, settings, wear, 0.90, state25, 0)
		assert.False(t, validDrop)
		assert.Equal(t, "DeficitNeverRecharged", reasonDrop)

		// Coarse 60m recovery interval (endTime 80m > 41m after deficitStartTime) must be rejected.
		tlCoarseRecovery := []planInterval{
			tlSolarRecovers[0],
			tlSolarRecovers[1],
			{startTime: t0900.Add(20 * time.Minute), endTime: t0900.Add(80 * time.Minute), durationHours: 1.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 1.95, solarKWH: 2.91, minSOC: 15.0},
		}
		validCoarse, reasonCoarse := validateCandidateTrajectory(allLoad, tlCoarseRecovery, settings, wear, 0.90, state115, 0)
		assert.False(t, validCoarse)
		assert.Equal(t, "UnrecoveredReserveDeficit", reasonCoarse)
	})

	t.Run("ExemptsGridUnavailableDuringReserveDeficit", func(t *testing.T) {
		t.Parallel()
		outageTimeline := []planInterval{
			{startTime: now, endTime: now.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.15, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.5, minSOC: 20.0},
			{startTime: now.Add(20 * time.Minute), endTime: now.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.15, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.5, minSOC: 20.0},
			{startTime: now.Add(40 * time.Minute), endTime: now.Add(60 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.15, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.5, minSOC: 20.0},
		}
		outageActs := []actionCandidate{
			{batteryMode: types.BatteryModeLoad, reason: types.ActionReasonGridUnavailable},
			{batteryMode: types.BatteryModeLoad, reason: types.ActionReasonGridUnavailable},
			{batteryMode: types.BatteryModeLoad, reason: types.ActionReasonGridUnavailable},
		}
		stateBelowReserve := planState{soc: 12.0, energyKWH: 13.5 * 0.12, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}
		valid, reason := validateCandidateTrajectory(outageActs, outageTimeline, settings, wear, 0.90, stateBelowReserve, 0)
		assert.True(t, valid, "Grid outage actions (ActionReasonGridUnavailable) must be exempt from reserve deficit rejection: "+reason)
		assert.Empty(t, reason)
	})

	t.Run("ValidateTrajectoryStates_MatchesWrapperAndRejectsLengthMismatch", func(t *testing.T) {
		t.Parallel()
		timeline := []planInterval{
			{startTime: now, endTime: now.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.40, exportRate: 0.35, batteryExportRate: 0.35, loadKWH: 1.0, minSOC: 20.0},
			{startTime: now.Add(20 * time.Minute), endTime: now.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.25, exportRate: 0.20, batteryExportRate: 0.20, loadKWH: 0.2, minSOC: 20.0},
		}
		state := planState{soc: 80.0, energyKWH: 13.5 * 0.80, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}

		dominatedActs := []actionCandidate{
			{batteryMode: types.BatteryModeStandby},
			{batteryMode: types.BatteryModeExport, targetSOC: 20.0},
		}
		_, _, domStates, domMetrics := scoreCandidateTrajectory(dominatedActs, timeline, state, nil, postHorizonValuation{}, settings, 0.90)
		gotValid, gotReason := validateTrajectoryStates(dominatedActs, domStates, domMetrics, timeline, settings, wear, state, 0)
		wantValid, wantReason := validateCandidateTrajectory(dominatedActs, timeline, settings, wear, 0.90, state, 0)
		assert.Equal(t, wantValid, gotValid)
		assert.Equal(t, wantReason, gotReason)

		validActs := []actionCandidate{
			{batteryMode: types.BatteryModeLoad},
			{batteryMode: types.BatteryModeLoad},
		}
		_, _, okStates, okMetrics := scoreCandidateTrajectory(validActs, timeline, state, nil, postHorizonValuation{}, settings, 0.90)
		okValid, okReason := validateTrajectoryStates(validActs, okStates, okMetrics, timeline, settings, wear, state, 0)
		assert.True(t, okValid)
		assert.Empty(t, okReason)

		badValid, badReason := validateTrajectoryStates(validActs, okStates[:2], okMetrics, timeline, settings, wear, state, 0)
		assert.False(t, badValid)
		assert.Equal(t, "length mismatch", badReason)
	})

	t.Run("PriorGridCharge_AllowsDecoupledSolarGrace_RejectsUnderChargeAndInterruptedCharge", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 26, 4, 20, 0, 0, time.UTC)
		gridSettings := types.Settings{
			GridChargeBatteries: true,
			MinBatterySOC:       5.0,
		}
		wear := wearRates{}

		// 1. Overnight grid charge (50% -> 85%) followed by heavy morning discharge (85% -> 20% -> 5%)
		//    and a downstream 5% -> 20% reserve step-up that solar recovers in 2 intervals (40m).
		//    Must be ALLOWED just like a non-charging plan.
		state50 := planState{soc: 50.0, energyKWH: 7.5, capacityKWH: 15.0, maxChargeKW: 8.0, maxDischargeKW: 10.0, time: t0}
		tlOvernightThenSolarStepUp := []planInterval{
			{startTime: t0, endTime: t0.Add(40 * time.Minute), durationHours: 2.0 / 3.0, importRate: 0.055, exportRate: 0.0238, loadKWH: 2.0, minSOC: 40.0},
			{startTime: t0.Add(40 * time.Minute), endTime: t0.Add(160 * time.Minute), durationHours: 2.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 15.0, minSOC: 20.0},
			{startTime: t0.Add(160 * time.Minute), endTime: t0.Add(220 * time.Minute), durationHours: 1.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 4.0, minSOC: 5.0},
			{startTime: t0.Add(220 * time.Minute), endTime: t0.Add(240 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 1.1, solarKWH: 2.5, minSOC: 20.0},
			{startTime: t0.Add(240 * time.Minute), endTime: t0.Add(260 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 1.1, solarKWH: 2.5, minSOC: 20.0},
		}
		actsChargeThenSolar := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, solarMode: types.SolarModeAny, targetSOC: 100.0},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
		}
		validDecoupled, reasonDecoupled := validateCandidateTrajectory(actsChargeThenSolar, tlOvernightThenSolarStepUp, gridSettings, wear, 0.90, state50, 0)
		assert.True(t, validDecoupled, "Decoupled overnight ChargeAny must allow solar-recovery grace window on downstream reserve step-up: "+reasonDecoupled)

		// 2. Milder morning: overnight ChargeAny reaches ~85%, then morning load drains to ~10%
		//    WITHOUT ever hitting a reserve floor (stays above 20% in interval 1 and above 5% in
		//    interval 2). Because the overnight charge is still coupled to the 20% step-up, it must
		//    NOT exploit the solar grace window (so the planner properly targets the 20% floor).
		tlMildMorning := []planInterval{
			tlOvernightThenSolarStepUp[0],
			{startTime: t0.Add(40 * time.Minute), endTime: t0.Add(160 * time.Minute), durationHours: 2.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 8.5, minSOC: 20.0},
			{startTime: t0.Add(160 * time.Minute), endTime: t0.Add(220 * time.Minute), durationHours: 1.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 2.0, minSOC: 5.0},
			tlOvernightThenSolarStepUp[3],
			tlOvernightThenSolarStepUp[4],
		}
		validMild, reasonMild := validateCandidateTrajectory(actsChargeThenSolar, tlMildMorning, gridSettings, wear, 0.90, state50, 0)
		assert.False(t, validMild, "Coupled overnight ChargeAny that never hit a reserve floor must not exploit the downstream solar grace window")
		assert.Equal(t, "UnrecoveredReserveDeficit", reasonMild)

		// 3. Under-charging right before a step-up (ChargeAny to 15% in a 5% window immediately before a 20%
		//    step-up that recovers via solar in 40m) must STILL be rejected as UnrecoveredReserveDeficit.
		state5 := planState{soc: 5.0, energyKWH: 0.75, capacityKWH: 15.0, maxChargeKW: 8.0, maxDischargeKW: 10.0, time: t0}
		tlUnderCharge := []planInterval{
			{startTime: t0, endTime: t0.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.055, exportRate: 0.0238, loadKWH: 0.5, minSOC: 5.0},
			{startTime: t0.Add(20 * time.Minute), endTime: t0.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 1.0, solarKWH: 1.6, minSOC: 20.0},
			{startTime: t0.Add(40 * time.Minute), endTime: t0.Add(60 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 1.0, solarKWH: 2.0, minSOC: 20.0},
		}
		actsUnderCharge := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, solarMode: types.SolarModeAny, targetSOC: 15.0},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
		}
		validUnder, reasonUnder := validateCandidateTrajectory(actsUnderCharge, tlUnderCharge, gridSettings, wear, 0.90, state5, 0)
		assert.False(t, validUnder, "Intentionally under-charging to 15%% right before a 20%% step-up must not exploit the solar grace window")
		assert.Equal(t, "UnrecoveredReserveDeficit", reasonUnder)

		// 4. Interrupting an active deficit charge (ChargeAny 20% -> 50% inside an 80% window, pausing for
		//    20m Load, then resuming ChargeAny 50% -> 80%) must STILL be rejected as UnrecoveredReserveDeficit.
		state20 := planState{soc: 20.0, energyKWH: 3.0, capacityKWH: 15.0, maxChargeKW: 8.0, maxDischargeKW: 10.0, time: t0}
		tlInterrupt := []planInterval{
			{startTime: t0, endTime: t0.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.10, exportRate: 0.02, loadKWH: 0.5, minSOC: 80.0},
			{startTime: t0.Add(20 * time.Minute), endTime: t0.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.10, exportRate: 0.02, loadKWH: 0.5, minSOC: 80.0},
			{startTime: t0.Add(40 * time.Minute), endTime: t0.Add(60 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.10, exportRate: 0.02, loadKWH: 0.5, minSOC: 80.0},
		}
		actsInterrupt := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, solarMode: types.SolarModeAny, targetSOC: 50.0},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeChargeAny, solarMode: types.SolarModeAny, targetSOC: 80.0},
		}
		validInterrupt, reasonInterrupt := validateCandidateTrajectory(actsInterrupt, tlInterrupt, gridSettings, wear, 0.90, state20, 0)
		assert.False(t, validInterrupt, "Pausing an active reserve-deficit ChargeAny before reaching minSOC must be rejected even if ChargeAny resumes 20m later")
		assert.Equal(t, "UnrecoveredReserveDeficit", reasonInterrupt)

		// 5. Overnight ChargeAny followed by morning drain and a 5% -> 20% step-up with NO solar recovery
		//    must STILL be rejected as UnrecoveredReserveDeficit.
		tlCloudyStepUp := []planInterval{
			tlOvernightThenSolarStepUp[0],
			tlOvernightThenSolarStepUp[1],
			tlOvernightThenSolarStepUp[2],
			{startTime: t0.Add(220 * time.Minute), endTime: t0.Add(240 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 1.1, solarKWH: 0.5, minSOC: 20.0},
			{startTime: t0.Add(240 * time.Minute), endTime: t0.Add(260 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 1.1, solarKWH: 0.5, minSOC: 20.0},
		}
		validCloudy, reasonCloudy := validateCandidateTrajectory(actsChargeThenSolar, tlCloudyStepUp, gridSettings, wear, 0.90, state50, 0)
		assert.False(t, validCloudy, "Downstream reserve step-up without solar recovery must still be rejected")
		assert.Equal(t, "UnrecoveredReserveDeficit", reasonCloudy)

		// 6. Non-discharging Load at/below minSOC after ChargeAny must NOT falsely decouple priorCharge
		//    (both when ChargeAny stops at minSOC and when it stops within initialReserveDriftTolerancePct).
		state16 := planState{soc: 16.0, energyKWH: 2.4, capacityKWH: 15.0, maxChargeKW: 8.0, maxDischargeKW: 10.0, time: t0}
		tlNoOpLoad := []planInterval{
			{startTime: t0, endTime: t0.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.055, exportRate: 0.0238, loadKWH: 0.5, minSOC: 20.0},
			{startTime: t0.Add(20 * time.Minute), endTime: t0.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 1.0, minSOC: 20.0},
			{startTime: t0.Add(40 * time.Minute), endTime: t0.Add(60 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 0.6, solarKWH: 2.0, minSOC: 30.0},
			{startTime: t0.Add(60 * time.Minute), endTime: t0.Add(80 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 0.6, solarKWH: 2.2, minSOC: 30.0},
		}
		actsDriftNoOp := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, solarMode: types.SolarModeAny, targetSOC: 18.0},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
		}
		validDriftNoOp, reasonDriftNoOp := validateCandidateTrajectory(actsDriftNoOp, tlNoOpLoad, gridSettings, wear, 0.90, state16, 0)
		assert.False(t, validDriftNoOp, "Non-discharging Load below minSOC (within drift tolerance) must not decouple priorCharge")
		assert.Equal(t, "UnrecoveredReserveDeficit", reasonDriftNoOp)

		actsExactFloorNoOp := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, solarMode: types.SolarModeAny, targetSOC: 20.0},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
		}
		validExactNoOp, reasonExactNoOp := validateCandidateTrajectory(actsExactFloorNoOp, tlNoOpLoad, gridSettings, wear, 0.90, state5, 0)
		assert.False(t, validExactNoOp, "Non-discharging Load already at minSOC (20%% -> 20%%) must not decouple priorCharge")
		assert.Equal(t, "UnrecoveredReserveDeficit", reasonExactNoOp)

		// 7. DirectSolarExport (BatteryModeLoad + SolarModeExport) draining battery to minSOC under
		//    loadKWH > solarKWH > 0 must NOT decouple priorCharge to unlock a downstream solar grace window.
		tlDirectSolarExportDrain := []planInterval{
			{startTime: t0, endTime: t0.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.055, exportRate: 0.0238, loadKWH: 0.5, minSOC: 20.0},
			{startTime: t0.Add(20 * time.Minute), endTime: t0.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.12, loadKWH: 2.5, solarKWH: 2.0, minSOC: 20.0},
			{startTime: t0.Add(40 * time.Minute), endTime: t0.Add(60 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 0.6, solarKWH: 2.0, minSOC: 35.0},
			{startTime: t0.Add(60 * time.Minute), endTime: t0.Add(80 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1048, exportRate: 0.0238, loadKWH: 0.6, solarKWH: 2.5, minSOC: 35.0},
		}
		actsDirectSolarDrain := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, solarMode: types.SolarModeAny, targetSOC: 30.0},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeExport},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
		}
		validDSE, reasonDSE := validateCandidateTrajectory(actsDirectSolarDrain, tlDirectSolarExportDrain, gridSettings, wear, 0.90, state16, 0)
		assert.False(t, validDSE, "DirectSolarExport draining to minSOC must not decouple priorCharge")
		assert.Equal(t, "UnrecoveredReserveDeficit", reasonDSE)
	})

	t.Run("AbandonedPurePreHeatRejectedWithExemptions", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 25, 5, 48, 0, 0, time.UTC)
		gridSettings := types.Settings{GridChargeBatteries: true, MinBatterySOC: 20.0}
		wear := wearRates{}
		hm := BatteryHeaterModel{Detected: true, HasHeater: true, TriggerTempC: 5.0, PeakPowerKW: 0.30, PreHeatStallHours: 1.0}
		coldState := planState{
			soc:                   27.5,
			energyKWH:             15.0 * 0.275,
			capacityKWH:           15.0,
			maxChargeKW:           8.0,
			maxDischargeKW:        10.0,
			heaterModel:           hm,
			preHeatRemainingHours: 1.0,
			idleColdHours:         6.0,
			time:                  t0,
		}
		tl := []planInterval{
			{startTime: t0, endTime: t0.Add(12 * time.Minute), durationHours: 0.2, importRate: 0.0431, exportRate: 0.0067, loadKWH: 0.1, minSOC: 20.0, tempC: -5.0, hasTemp: true},
			{startTime: t0.Add(12 * time.Minute), endTime: t0.Add(32 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.0735, exportRate: 0.0263, loadKWH: 0.2, minSOC: 20.0, tempC: -5.0, hasTemp: true},
			{startTime: t0.Add(32 * time.Minute), endTime: t0.Add(52 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.0735, exportRate: 0.0263, loadKWH: 0.2, minSOC: 20.0, tempC: -5.0, hasTemp: true},
		}

		// 1. Isolated 12m ChargeAny (0% SOC gain) followed by Standby -> rejected.
		actsAbandoned := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, solarMode: types.SolarModeAny, targetSOC: 38.0},
			{batteryMode: types.BatteryModeStandby, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeStandby, solarMode: types.SolarModeAny},
		}
		valid, reason := validateCandidateTrajectory(actsAbandoned, tl, gridSettings, wear, 0.90, coldState, 0)
		assert.False(t, valid, "abandoned pure pre-heat ChargeAny followed by Standby must be rejected")
		assert.Equal(t, "AbandonedPurePreHeat", reason)

		// 2. Contiguous ChargeAny run that completes pre-heat and adds SOC -> valid.
		tlContig := []planInterval{
			{startTime: t0, endTime: t0.Add(30 * time.Minute), durationHours: 0.5, importRate: 0.04, exportRate: 0.005, loadKWH: 0.2, minSOC: 20.0, tempC: -5.0, hasTemp: true},
			{startTime: t0.Add(30 * time.Minute), endTime: t0.Add(90 * time.Minute), durationHours: 1.0, importRate: 0.04, exportRate: 0.005, loadKWH: 0.4, minSOC: 20.0, tempC: -5.0, hasTemp: true},
			{startTime: t0.Add(90 * time.Minute), endTime: t0.Add(120 * time.Minute), durationHours: 0.5, importRate: 0.12, exportRate: 0.01, loadKWH: 0.3, minSOC: 20.0, tempC: -5.0, hasTemp: true},
		}
		actsContig := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, solarMode: types.SolarModeAny, targetSOC: 60.0},
			{batteryMode: types.BatteryModeChargeAny, solarMode: types.SolarModeAny, targetSOC: 60.0},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
		}
		validContig, reasonContig := validateCandidateTrajectory(actsContig, tlContig, gridSettings, wear, 0.90, coldState, 0)
		assert.True(t, validContig, "contiguous pre-heat into charging must remain valid, got %s", reasonContig)

		// 3. Hard overrides (AlwaysChargeBelowThreshold, VPPPrep) must be exempt.
		actsNegPrice := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, solarMode: types.SolarModeAny, targetSOC: 100.0, reason: types.ActionReasonAlwaysChargeBelowThreshold},
			{batteryMode: types.BatteryModeStandby, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeStandby, solarMode: types.SolarModeAny},
		}
		validNeg, reasonNeg := validateCandidateTrajectory(actsNegPrice, tl, gridSettings, wear, 0.90, coldState, 0)
		assert.True(t, validNeg, "AlwaysChargeBelowThreshold must be exempt, got %s", reasonNeg)

		actsVPP := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, solarMode: types.SolarModeAny, targetSOC: 100.0, reason: types.ActionReasonVPPPrep},
			{batteryMode: types.BatteryModeExport, solarMode: types.SolarModeAny, reason: types.ActionReasonVPPActive},
			{batteryMode: types.BatteryModeStandby, solarMode: types.SolarModeAny},
		}
		validVPP, reasonVPP := validateCandidateTrajectory(actsVPP, tl, gridSettings, wear, 0.90, coldState, 0)
		assert.True(t, validVPP, "VPPPrep must be exempt, got %s", reasonVPP)

		// 4. Mid-run reserve step-up deficit must be exempt (runStart is above minSOC, runStart+1 steps up).
		tlStepUp := []planInterval{
			{startTime: t0, endTime: t0.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.04, exportRate: 0.005, loadKWH: 0.1, minSOC: 20.0, tempC: -5.0, hasTemp: true},
			{startTime: t0.Add(20 * time.Minute), endTime: t0.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.04, exportRate: 0.005, loadKWH: 0.1, minSOC: 50.0, tempC: -5.0, hasTemp: true},
			{startTime: t0.Add(40 * time.Minute), endTime: t0.Add(60 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.08, exportRate: 0.01, loadKWH: 0.1, minSOC: 20.0, tempC: -5.0, hasTemp: true},
		}
		actsStepUp := []actionCandidate{
			{batteryMode: types.BatteryModeChargeAny, solarMode: types.SolarModeAny, targetSOC: 50.0},
			{batteryMode: types.BatteryModeChargeAny, solarMode: types.SolarModeAny, targetSOC: 50.0},
			{batteryMode: types.BatteryModeStandby, solarMode: types.SolarModeAny},
		}
		validStepUp, reasonStepUp := validateCandidateTrajectory(actsStepUp, tlStepUp, gridSettings, wear, 0.90, coldState, 0)
		assert.True(t, validStepUp, "mid-run reserve step-up deficit must be exempt, got %s", reasonStepUp)

		// 5. Passive overnight drift at step 0 (18% SOC on 20% minSOC, within initialReserveDriftTolerancePct)
		//    is NOT an actionable reserve deficit, so an abandoned pure pre-heat run must still be rejected.
		driftState := coldState
		driftState.soc = 18.0
		driftState.energyKWH = 15.0 * 0.18
		validDrift, reasonDrift := validateCandidateTrajectory(actsAbandoned, tl, gridSettings, wear, 0.90, driftState, 0)
		assert.False(t, validDrift, "passive step-0 drift below minSOC must not exempt an abandoned pure pre-heat")
		assert.Equal(t, "AbandonedPurePreHeat", reasonDrift)
	})
}

func TestScoreCandidateTrajectory(t *testing.T) {
	t.Parallel()

	t.Run("EqualGridPrices_PrefersSoonerBatteryDeficitWhileKeepingPhysicalCostUndiscounted", func(t *testing.T) {
		t.Parallel()

		settings := types.Settings{
			OptimizationProfile: "balanced",
			MinBatterySOC:       30.0,
		}
		// 20-hour separation between two equal-price $0.30/kWh blocks (with a 20-hour zero-load overnight gap).
		// Usable battery (1.0 kWh DC at 100% RTE) can cover either Block 0 OR Block 2, leaving the other block
		// to import 1.0 kWh from the grid at $0.30/kWh.
		timeline := []planInterval{
			{durationHours: 1.0, importRate: 0.30, exportRate: 0.10, batteryExportRate: 0.10, loadKWH: 1.0, minSOC: 30.0},
			{durationHours: 19.0, importRate: 0.20, exportRate: 0.10, batteryExportRate: 0.10, loadKWH: 0.0, minSOC: 30.0},
			{durationHours: 1.0, importRate: 0.30, exportRate: 0.10, batteryExportRate: 0.10, loadKWH: 1.0, minSOC: 30.0},
		}
		initial := planState{
			soc:            40.0,
			energyKWH:      4.0, // 3.0 kWh reserve + 1.0 kWh usable
			capacityKWH:    10.0,
			maxChargeKW:    5.0,
			maxDischargeKW: 5.0,
		}
		postHorizon := postHorizonValuation{knownPostHorizonRate: 0.20}

		// Trajectory A: Discharge now (battery hits 30% reserve deficit in step 0; grid import deferred to step 2 at t=20.5h).
		soonerDeficitActs := []actionCandidate{
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeStandby, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
		}
		// Trajectory B: Standby now (imports 1.0 kWh at t=0.5h; battery hits 30% reserve deficit later in step 2).
		laterDeficitActs := []actionCandidate{
			{batteryMode: types.BatteryModeStandby, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeStandby, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
		}

		scoreSooner, physSooner, statesSooner, _ := scoreCandidateTrajectory(soonerDeficitActs, timeline, initial, nil, postHorizon, settings, 1.0)
		scoreLater, physLater, statesLater, _ := scoreCandidateTrajectory(laterDeficitActs, timeline, initial, nil, postHorizon, settings, 1.0)

		assert.InDelta(t, 0.30, physSooner, 1e-6, "Reported physical cost must remain undiscounted")
		assert.InDelta(t, 0.30, physLater, 1e-6, "Reported physical cost must remain undiscounted")
		assert.InDelta(t, 30.0, statesSooner[1].soc, 1e-6, "Sooner-deficit path hits 30% reserve in step 0")
		assert.InDelta(t, 30.0, statesLater[3].soc, 1e-6, "Later-deficit path hits 30% reserve in step 2")

		expectedDiscountDelta := 0.30 * (horizonDiscountFactor(0.5) - horizonDiscountFactor(20.5))
		expectedHoldingDelta := 1.0 * 20.0 * batteryHoldingCostPerHourPerKWH
		assert.InDelta(t, expectedDiscountDelta+expectedHoldingDelta, scoreLater-scoreSooner, 1e-6,
			"Score must prefer sooner battery deficit by both the 20-hour time-discount spread and holding penalty")
		assert.Less(t, scoreSooner, scoreLater)
	})

	t.Run("EqualExportRates_PrefersSoonerExportRevenueOverNextDayExport", func(t *testing.T) {
		t.Parallel()

		settings := types.Settings{
			OptimizationProfile:                     "balanced",
			MinBatterySOC:                           30.0,
			GridExportBatteries:                     true,
			ManageTOUSchedules:                      true,
			MinArbitrageDifferenceDollarsPerKWH:     0.0,
			MinBatteryExportDifferenceDollarsPerKWH: 0.0,
		}
		timeline := []planInterval{
			{durationHours: 1.0, importRate: 0.35, exportRate: 0.30, batteryExportRate: 0.30, loadKWH: 0.0, minSOC: 30.0},
			{durationHours: 21.0, importRate: 0.20, exportRate: 0.10, batteryExportRate: 0.10, loadKWH: 0.0, minSOC: 30.0},
			{durationHours: 1.0, importRate: 0.35, exportRate: 0.30, batteryExportRate: 0.30, loadKWH: 0.0, minSOC: 30.0},
		}
		initial := planState{
			soc:            40.0,
			energyKWH:      4.0,
			capacityKWH:    10.0,
			maxChargeKW:    5.0,
			maxDischargeKW: 5.0,
		}
		postHorizon := postHorizonValuation{knownPostHorizonRate: 0.20}

		earlyExportActs := []actionCandidate{
			{batteryMode: types.BatteryModeExport, solarMode: types.SolarModeAny, targetSOC: 30.0},
			{batteryMode: types.BatteryModeStandby, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeStandby, solarMode: types.SolarModeAny},
		}
		lateExportActs := []actionCandidate{
			{batteryMode: types.BatteryModeStandby, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeStandby, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeExport, solarMode: types.SolarModeAny, targetSOC: 30.0},
		}

		scoreEarly, physEarly, _, _ := scoreCandidateTrajectory(earlyExportActs, timeline, initial, nil, postHorizon, settings, 1.0)
		scoreLate, physLate, _, _ := scoreCandidateTrajectory(lateExportActs, timeline, initial, nil, postHorizon, settings, 1.0)

		assert.InDelta(t, -0.30, physEarly, 1e-6, "Undiscounted physical export credit must be -$0.30")
		assert.InDelta(t, -0.30, physLate, 1e-6, "Undiscounted physical export credit must be -$0.30")
		assert.Less(t, scoreEarly, scoreLate, "Score must strictly prefer capturing equal-rate export revenue today over waiting >16h until tomorrow")
	})

	t.Run("ScoreTrajectoryStates_MatchesWrapperWithMandatoryVPP", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
		settings := types.Settings{
			OptimizationProfile: "balanced",
			MinBatterySOC:       20.0,
			GridChargeBatteries: true,
			GridExportBatteries: true,
		}
		timeline := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.12, exportRate: 0.08, batteryExportRate: 0.08, loadKWH: 0.8, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.35, exportRate: 0.30, batteryExportRate: 0.30, loadKWH: 1.2, minSOC: 20.0},
		}
		initial := planState{
			time:           now,
			soc:            35.0,
			energyKWH:      13.5 * 0.35,
			capacityKWH:    13.5,
			maxChargeKW:    5.0,
			maxDischargeKW: 5.0,
		}
		vpp := []vppAnchor{
			{
				eventStart: now.Add(2 * time.Hour),
				eventEnd:   now.Add(4 * time.Hour),
				deadline:   now.Add(time.Hour),
				mandatory:  true,
			},
		}
		postHorizon := postHorizonValuation{knownPostHorizonRate: 0.15}
		acts := []actionCandidate{
			{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
			{batteryMode: types.BatteryModeExport, solarMode: types.SolarModeAny, targetSOC: 20.0},
		}
		wantScore, wantPhys, states, metrics := scoreCandidateTrajectory(acts, timeline, initial, vpp, postHorizon, settings, 0.90)
		wear := getWearRates(settings, settings.GetOptimizationParams())
		gotScore, gotPhys := scoreTrajectoryStates(acts, states, metrics, timeline, initial, vpp, postHorizon, settings, wear, 0.90, nil)
		assert.Equal(t, wantScore, gotScore)
		assert.Equal(t, wantPhys, gotPhys)
	})

	t.Run("PrePeakEqualRateTie_PrefersHoldingIntoPeakOverPrePeakDischarge", func(t *testing.T) {
		t.Parallel()

		// 3-tier TOU straddling a morning On-Peak:
		// - 03:00-06:00 (3h): Off-Peak $0.1480 (minSOC 50%)
		// - 06:00-09:00 (3h): On-Peak  $0.3339 (minSOC 30%)
		// - 09:00-11:00 (2h): Off-Peak $0.1480 (minSOC 30%)
		// - 11:00-13:00 (2h): Discount $0.1085 (minSOC 30%)
		// Battery starts at 95% of 28 kWh (26.6 kWh, 18.2 kWh usable above 30% reserve).
		// On-Peak consumes 13.5 kWh, leaving 4.7 kWh surplus that can either be discharged
		// at 03:00-06:00 ($0.1480) or held into On-Peak and discharged at 09:00-11:00 ($0.1480).
		// Both trajectories have identical physical cost, wear, and ending SOC; the tie-breaker
		// must prefer holding through On-Peak to preserve free cushion against peak load spikes.
		t0 := time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)
		var timeline []planInterval
		for h := range 10 {
			ts := t0.Add(time.Duration(h) * time.Hour)
			var imp, load float64
			minSOC := 30.0
			switch {
			case h < 3: // 03:00-06:00 Pre-peak Off-Peak
				imp = 0.1480
				minSOC = 50.0
				load = 3.0
			case h < 6: // 06:00-09:00 On-Peak
				imp = 0.3339
				load = 4.5
			case h < 8: // 09:00-11:00 Post-peak Off-Peak
				imp = 0.1480
				load = 4.5
			default: // 11:00-13:00 Discount
				imp = 0.1085
				load = 4.5
			}
			timeline = append(timeline, planInterval{
				startTime:         ts,
				endTime:           ts.Add(time.Hour),
				durationHours:     1.0,
				importRate:        imp,
				exportRate:        0.0394,
				batteryExportRate: 0.0394,
				loadKWH:           load,
				minSOC:            minSOC,
			})
		}

		initial := planState{
			time:           t0,
			soc:            95.0,
			energyKWH:      28.0 * 0.95,
			capacityKWH:    28.0,
			maxChargeKW:    15.0,
			maxDischargeKW: 15.0,
		}
		settings := types.Settings{
			OptimizationProfile: "balanced",
			MinBatterySOC:       30.0,
			GridChargeBatteries: false,
		}
		postHorizon := postHorizonValuation{knownPostHorizonRate: 0.1085}

		// Trajectory A: Discharge 3 kWh pre-peak at 03:00 ($0.1480), hold 04:00-06:00, discharge peak & post-peak.
		prePeakDischargeActs := make([]actionCandidate, len(timeline))
		for i := range prePeakDischargeActs {
			prePeakDischargeActs[i] = actionCandidate{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny}
		}
		prePeakDischargeActs[1].batteryMode = types.BatteryModeStandby
		prePeakDischargeActs[2].batteryMode = types.BatteryModeStandby

		// Trajectory B: Hold Standby 03:00-06:00, discharge peak & leftover post-peak at 09:00-11:00 ($0.1480).
		holdUntilPeakActs := make([]actionCandidate, len(timeline))
		for i := range holdUntilPeakActs {
			holdUntilPeakActs[i] = actionCandidate{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny}
		}
		holdUntilPeakActs[0].batteryMode = types.BatteryModeStandby
		holdUntilPeakActs[1].batteryMode = types.BatteryModeStandby
		holdUntilPeakActs[2].batteryMode = types.BatteryModeStandby

		scorePre, physPre, _, _ := scoreCandidateTrajectory(prePeakDischargeActs, timeline, initial, nil, postHorizon, settings, 1.0)
		scoreHold, physHold, _, _ := scoreCandidateTrajectory(holdUntilPeakActs, timeline, initial, nil, postHorizon, settings, 1.0)
		assert.InDelta(t, physPre, physHold, 1e-6, "Pre-peak and post-peak equal-rate discharge must tie on physical cost")
		assert.Less(t, scoreHold, scorePre, "Tie-breaker must prefer holding through On-Peak over discharging surplus pre-peak")

		c := NewController()
		path := c.searchOptimalPlanBlocks(context.Background(), timeline, initial, nil, postHorizon, settings, types.SystemStatus{Timestamp: t0}, nil, nil)
		require.Len(t, path.actions, len(timeline))
		for h := range 3 {
			assert.Equal(t, types.BatteryModeStandby, path.actions[h].batteryMode, "Pre-peak Off-Peak hour %d must hold in Standby", h)
		}
		assert.Equal(t, types.BatteryModeLoad, path.actions[3].batteryMode, "On-Peak must discharge in Load")
		assert.Equal(t, types.BatteryModeLoad, path.actions[6].batteryMode, "Post-peak Off-Peak must discharge remaining surplus in Load")
	})

	t.Run("PrePeakNoEqualPostPeak_StillDischargesExcessPrePeak", func(t *testing.T) {
		t.Parallel()

		// When post-peak immediately drops to a cheaper Discount rate ($0.1085 vs $0.1480, -$0.0395/kWh),
		// discharging surplus pre-peak saves real money ($0.0395/kWh >> $0.001/kWh tie-breaker) and must
		// still be chosen over holding surplus into the cheaper Discount tier.
		t0 := time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)
		var timeline []planInterval
		for h := range 8 {
			ts := t0.Add(time.Duration(h) * time.Hour)
			var imp, load float64
			minSOC := 30.0
			switch {
			case h < 3: // 03:00-06:00 Pre-peak Off-Peak
				imp = 0.1480
				minSOC = 50.0
				load = 3.0
			case h < 6: // 06:00-09:00 On-Peak
				imp = 0.3339
				load = 4.5
			default: // 09:00-11:00 Immediately Discount (no equal-rate post-peak Off-Peak)
				imp = 0.1085
				load = 4.5
			}
			timeline = append(timeline, planInterval{
				startTime:         ts,
				endTime:           ts.Add(time.Hour),
				durationHours:     1.0,
				importRate:        imp,
				exportRate:        0.0394,
				batteryExportRate: 0.0394,
				loadKWH:           load,
				minSOC:            minSOC,
			})
		}
		initial := planState{
			time:           t0,
			soc:            95.0,
			energyKWH:      28.0 * 0.95,
			capacityKWH:    28.0,
			maxChargeKW:    15.0,
			maxDischargeKW: 15.0,
		}
		settings := types.Settings{
			OptimizationProfile: "balanced",
			MinBatterySOC:       30.0,
			GridChargeBatteries: false,
		}
		postHorizon := postHorizonValuation{knownPostHorizonRate: 0.1085}

		c := NewController()
		path := c.searchOptimalPlanBlocks(context.Background(), timeline, initial, nil, postHorizon, settings, types.SystemStatus{Timestamp: t0}, nil, nil)
		require.Len(t, path.actions, len(timeline))
		assert.Equal(t, types.BatteryModeLoad, path.actions[0].batteryMode,
			"Excess battery above peak need must still discharge pre-peak when post-peak immediately drops to a cheaper rate")
	})
	t.Run("TwoTierDoublePeak34hHorizon_HoldsThroughMorningPeak", func(t *testing.T) {
		t.Parallel()

		// 34h 2-tier double-peak TOU (3 peaks in horizon: Day 1 AM 06:00-09:00, Day 1 PM 17:00-20:00,
		// Day 2 AM 06:00-09:00 at $0.35; Off-Peak $0.15 all other hours, no cheaper Discount tier).
		// Pre-Peak-1 (03:00-06:00) must still prefer holding through Peak 1 rather than discharging
		// surplus pre-peak and cancelling out due to an overly low peak-count cap.
		t0 := time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)
		var timeline []planInterval
		for h := range 34 {
			ts := t0.Add(time.Duration(h) * time.Hour)
			hr := ts.Hour()
			imp := 0.15
			load := 2.0
			if (hr >= 6 && hr < 9) || (hr >= 17 && hr < 20) {
				imp = 0.35
				load = 3.0
			}
			timeline = append(timeline, planInterval{
				startTime:         ts,
				endTime:           ts.Add(time.Hour),
				durationHours:     1.0,
				importRate:        imp,
				exportRate:        0.04,
				batteryExportRate: 0.04,
				loadKWH:           load,
				minSOC:            20.0,
			})
		}
		initial := planState{
			time:           t0,
			soc:            80.0,
			energyKWH:      20.0 * 0.80, // 16 kWh total, 12 kWh usable above 20% reserve (Peak 1 needs 9 kWh, leaving 3 kWh surplus)
			capacityKWH:    20.0,
			maxChargeKW:    10.0,
			maxDischargeKW: 10.0,
		}
		settings := types.Settings{
			OptimizationProfile: "balanced",
			MinBatterySOC:       20.0,
			GridChargeBatteries: false,
		}
		postHorizon := postHorizonValuation{knownPostHorizonRate: 0.15}

		c := NewController()
		path := c.searchOptimalPlanBlocks(context.Background(), timeline, initial, nil, postHorizon, settings, types.SystemStatus{Timestamp: t0}, nil, nil)
		require.Len(t, path.actions, len(timeline))
		for h := range 3 {
			assert.Equal(t, types.BatteryModeStandby, path.actions[h].batteryMode, "Pre-Peak-1 Off-Peak hour %d must hold in Standby on 34h 3-peak horizon", h)
		}
		assert.Equal(t, types.BatteryModeLoad, path.actions[3].batteryMode, "Day 1 AM On-Peak must discharge in Load")
	})
}

func TestCountUpcomingHigherPeaks(t *testing.T) {
	t.Parallel()

	t.Run("BoundaryInputs_ReturnZero", func(t *testing.T) {
		t.Parallel()
		tl := []planInterval{{importRate: 0.15}, {importRate: 0.35}}
		assert.Equal(t, 0, countUpcomingHigherPeaks(-1, tl, 20.0))
		assert.Equal(t, 0, countUpcomingHigherPeaks(1, tl, 20.0))
		assert.Equal(t, 0, countUpcomingHigherPeaks(0, nil, 20.0))
		assert.Equal(t, 1, countUpcomingHigherPeaks(0, tl, 0.0), "capacityKWH=0 disables solar reset without panicking")
	})

	t.Run("FlatRate_ReturnsZero", func(t *testing.T) {
		t.Parallel()
		tl := []planInterval{
			{importRate: 0.15},
			{importRate: 0.15},
			{importRate: 0.15},
		}
		assert.Equal(t, 0, countUpcomingHigherPeaks(0, tl, 20.0))
	})

	t.Run("ThreeTierTOU_DistinguishesPrePeakFromPostPeak", func(t *testing.T) {
		t.Parallel()
		tl := []planInterval{
			{importRate: 0.1480}, // 0: pre-peak Off-Peak
			{importRate: 0.3339}, // 1: On-Peak
			{importRate: 0.3339}, // 2: On-Peak
			{importRate: 0.1480}, // 3: post-peak Off-Peak
			{importRate: 0.1085}, // 4: Discount (cycle reset)
			{importRate: 0.1480}, // 5: next Off-Peak
			{importRate: 0.3339}, // 6: next On-Peak
		}
		assert.Equal(t, 1, countUpcomingHigherPeaks(0, tl, 28.0), "pre-peak Off-Peak sees 1 upcoming peak before Discount reset")
		assert.Equal(t, 0, countUpcomingHigherPeaks(1, tl, 28.0), "On-Peak has no higher upcoming peak")
		assert.Equal(t, 0, countUpcomingHigherPeaks(3, tl, 28.0), "post-peak Off-Peak resets at Discount before next peak")
		assert.Equal(t, 1, countUpcomingHigherPeaks(4, tl, 28.0), "Discount sees upcoming higher tier")
	})

	t.Run("TwoTierThreePeaks_DoesNotCancelBeforeCap", func(t *testing.T) {
		t.Parallel()
		tl := []planInterval{
			{importRate: 0.15}, // 0: before peak 1, 2, 3
			{importRate: 0.35}, // 1: peak 1
			{importRate: 0.15}, // 2: between peak 1 & peak 2
			{importRate: 0.35}, // 3: peak 2
			{importRate: 0.15}, // 4: between peak 2 & peak 3
			{importRate: 0.35}, // 5: peak 3
		}
		assert.Equal(t, 3, countUpcomingHigherPeaks(0, tl, 20.0), "pre-Peak-1 sees all 3 peaks without premature cap")
		assert.Equal(t, 0, countUpcomingHigherPeaks(1, tl, 20.0), "peak 1 itself has no strictly higher peak")
		assert.Equal(t, 2, countUpcomingHigherPeaks(2, tl, 20.0), "post-Peak-1 sees 2 remaining peaks (strictly less than pre-Peak-1)")
		assert.Equal(t, 1, countUpcomingHigherPeaks(4, tl, 20.0))
	})

	t.Run("HourlyPlateauOscillation_CountsAsSinglePeak", func(t *testing.T) {
		t.Parallel()
		tl := []planInterval{
			{importRate: 0.050}, // 0: base off-peak
			{importRate: 0.080}, // 1: enters peak (+$0.030)
			{importRate: 0.078}, // 2: minor jitter (+$0.028, still above baseRate)
			{importRate: 0.081}, // 3: still same peak plateau
			{importRate: 0.050}, // 4: returns to baseRate (exits peak)
			{importRate: 0.085}, // 5: distinct second peak
		}
		assert.Equal(t, 2, countUpcomingHigherPeaks(0, tl, 20.0), "oscillating plateau [1..3] counts as 1 peak plus distinct peak at [5]")
		assert.Equal(t, 1, countUpcomingHigherPeaks(0, tl[:4], 20.0), "oscillating plateau alone counts as exactly 1 peak")
	})

	t.Run("MajorSolarRefill_ResetsUpcomingPeakCountAndDeductsInterveningLoad", func(t *testing.T) {
		t.Parallel()
		tlRefill := []planInterval{
			{importRate: 0.15, loadKWH: 1.0, solarKWH: 0.0}, // 0: morning Off-Peak
			{importRate: 0.15, loadKWH: 1.0, solarKWH: 8.0}, // 1: +7 kWh net solar (>= 50% of 13.5 kWh)
			{importRate: 0.35, loadKWH: 2.0, solarKWH: 0.0}, // 2: evening On-Peak
		}
		assert.Equal(t, 0, countUpcomingHigherPeaks(0, tlRefill, 13.5), "major solar refill (>=50% capacity) resets cycle before evening peak")

		// Separated small solar bursts with intervening net load (+4, -6 -> 0, +3 -> 3 < 6.75) must not falsely reset.
		tlInterrupted := []planInterval{
			{importRate: 0.15, loadKWH: 1.0, solarKWH: 0.0}, // 0: morning Off-Peak
			{importRate: 0.15, loadKWH: 1.0, solarKWH: 5.0}, // 1: +4 kWh net solar
			{importRate: 0.15, loadKWH: 6.0, solarKWH: 0.0}, // 2: -6 kWh net load drains balance back to 0
			{importRate: 0.15, loadKWH: 1.0, solarKWH: 4.0}, // 3: +3 kWh net solar (< 6.75 kWh)
			{importRate: 0.35, loadKWH: 2.0, solarKWH: 0.0}, // 4: evening On-Peak
		}
		assert.Equal(t, 1, countUpcomingHigherPeaks(0, tlInterrupted, 13.5), "intervening net load prevents false solar refill reset")
	})
}

func TestEstimatePairedBlockStartState(t *testing.T) {
	t.Parallel()

	initialState := planState{
		soc:            20.0,
		energyKWH:      20.0 * 0.20,
		capacityKWH:    20.0,
		maxChargeKW:    5.0,
		maxDischargeKW: 5.0,
	}
	roundTripEff := 1.0 // Use 1.0 so one-way efficiency is 1.0 for exact arithmetic checks.

	t.Run("ChargeAtA_NonChargeAtB_RaisesStateBToTargetSOC", func(t *testing.T) {
		t.Parallel()
		blocks := []timelineBlock{
			{startIdx: 0, endIdx: 0, durationHours: 2.0, minSOC: 20.0},
			{startIdx: 1, endIdx: 1, durationHours: 2.0, minSOC: 20.0},
		}
		currentChoices := []blockActionChoice{
			{actionType: blockActionLoad},
			{actionType: blockActionLoad},
		}
		currentStates := []planState{
			{soc: 20.0},
			{soc: 20.0},
			{soc: 20.0},
		}
		pt := [2]blockActionChoice{
			{actionType: blockActionCharge, targetSOC: 100.0},
			{actionType: blockActionExport, targetSOC: 20.0},
		}
		stateB := estimatePairedBlockStartState(0, 1, pt, blocks, currentChoices, currentStates, initialState, roundTripEff, nil)
		assert.InDelta(t, 100.0, stateB.soc, 1e-6, "Charge at a paired with Export at b should raise stateB.soc to pt[0].targetSOC")
	})

	t.Run("ChargeAtA_ChargeAtB_RespectsPowerLimitAndInterveningLoadDrain", func(t *testing.T) {
		t.Parallel()
		// 20 kWh battery with 5 kW maxChargeKW:
		// - Block 0 (1h): can gain at most 5 kWh = +25% SOC (from 20% to 45% SOC), even though targetSOC is 100%.
		// - Block 1 (intervening Load block): netSolarKWH = -2.0 kWh (-10% SOC drain, reducing 45% to 35% SOC).
		// - Block 2 (second Charge block): enters at 35% SOC.
		blocks := []timelineBlock{
			{startIdx: 0, endIdx: 0, durationHours: 1.0, minSOC: 20.0},
			{startIdx: 1, endIdx: 1, durationHours: 1.0, minSOC: 20.0, netSolarKWH: -2.0},
			{startIdx: 2, endIdx: 2, durationHours: 1.0, minSOC: 20.0},
		}
		currentChoices := []blockActionChoice{
			{actionType: blockActionLoad},
			{actionType: blockActionLoad},
			{actionType: blockActionLoad},
		}
		currentStates := []planState{
			{soc: 20.0},
			{soc: 20.0},
			{soc: 20.0},
			{soc: 20.0},
		}
		pt := [2]blockActionChoice{
			{actionType: blockActionCharge, targetSOC: 100.0},
			{actionType: blockActionCharge, targetSOC: 75.0},
		}
		stateB := estimatePairedBlockStartState(0, 2, pt, blocks, currentChoices, currentStates, initialState, roundTripEff, nil)
		assert.InDelta(t, 35.0, stateB.soc, 1e-6, "Second Charge block should see power-limited gain (+25%) minus intervening Load drain (-10%)")
	})

	t.Run("ChargeAtA_ChargeAtB_RespectsMaxGridImportKWLimit", func(t *testing.T) {
		t.Parallel()
		// 20 kWh battery with 10 kW maxChargeKW, but MaxGridImportKW is 4.0 kW:
		// - Block 0 (1h): gains at most 4 kWh = +20% SOC (from 20% to 40% SOC).
		blocks := []timelineBlock{
			{startIdx: 0, endIdx: 0, durationHours: 1.0, minSOC: 20.0},
			{startIdx: 1, endIdx: 1, durationHours: 1.0, minSOC: 20.0},
		}
		currentChoices := []blockActionChoice{
			{actionType: blockActionLoad},
			{actionType: blockActionLoad},
		}
		currentStates := []planState{
			{soc: 20.0},
			{soc: 20.0},
			{soc: 20.0},
		}
		gridLimitedInit := initialState
		gridLimitedInit.maxChargeKW = 10.0
		gridLimitedInit.maxGridImportKW = 4.0
		pt := [2]blockActionChoice{
			{actionType: blockActionCharge, targetSOC: 100.0},
			{actionType: blockActionCharge, targetSOC: 100.0},
		}
		stateB := estimatePairedBlockStartState(0, 1, pt, blocks, currentChoices, currentStates, gridLimitedInit, roundTripEff, nil)
		assert.InDelta(t, 40.0, stateB.soc, 1e-6, "Second Charge block should see gain limited by MaxGridImportKW (+20% to 40%)")
	})

	t.Run("ChargeAtA_ChargeAtB_SubtractsPreHeatRemainingHours", func(t *testing.T) {
		t.Parallel()
		// 1h Block 0 with 1.0h preHeatRemainingHours yields 0 active charge hours -> stateB.soc stays at 46% (not 100%).
		blocks := []timelineBlock{
			{startIdx: 0, endIdx: 0, durationHours: 1.0, minSOC: 20.0},
			{startIdx: 1, endIdx: 1, durationHours: 2.0, minSOC: 20.0},
		}
		currentChoices := []blockActionChoice{
			{actionType: blockActionStandby},
			{actionType: blockActionStandby},
		}
		coldStart := initialState
		coldStart.soc = 46.0
		coldStart.preHeatRemainingHours = 1.0
		currentStates := []planState{coldStart, coldStart, coldStart}
		pt := [2]blockActionChoice{
			{actionType: blockActionCharge, targetSOC: 100.0},
			{actionType: blockActionCharge, targetSOC: 75.0},
		}
		stateB := estimatePairedBlockStartState(0, 1, pt, blocks, currentChoices, currentStates, coldStart, roundTripEff, nil)
		assert.InDelta(t, 46.0, stateB.soc, 1e-6, "pure pre-heat Block 0 must not overestimate SOC gain into Block 1")
	})

	t.Run("StandbyAtA_PreservesStateASOCIntoBlockB", func(t *testing.T) {
		t.Parallel()
		blocks := []timelineBlock{
			{startIdx: 0, endIdx: 0, durationHours: 1.0, minSOC: 20.0},
			{startIdx: 1, endIdx: 1, durationHours: 1.0, minSOC: 20.0},
		}
		currentChoices := []blockActionChoice{
			{actionType: blockActionLoad},
			{actionType: blockActionLoad},
		}
		currentStates := []planState{
			{soc: 65.0},
			{soc: 20.0},
			{soc: 20.0},
		}
		pt := [2]blockActionChoice{
			{actionType: blockActionStandby},
			{actionType: blockActionExport, targetSOC: 20.0},
		}
		stateB := estimatePairedBlockStartState(0, 1, pt, blocks, currentChoices, currentStates, initialState, roundTripEff, nil)
		assert.InDelta(t, 65.0, stateB.soc, 1e-6, "Standby at a should preserve stateA.soc (65%) into stateB")
	})

	t.Run("LoadAtA_DrainsStateAToBlockB", func(t *testing.T) {
		t.Parallel()
		// Current trajectory had Standby at Block 0 (keeping SOC at 60%).
		// Testing Load at Block 0 (with -4.0 kWh net load = -20% SOC on 20 kWh battery) reduces stateB.soc from 60% to 40%.
		blocks := []timelineBlock{
			{startIdx: 0, endIdx: 0, durationHours: 1.0, minSOC: 20.0, netSolarKWH: -4.0},
			{startIdx: 1, endIdx: 1, durationHours: 1.0, minSOC: 20.0},
		}
		currentChoices := []blockActionChoice{
			{actionType: blockActionStandby},
			{actionType: blockActionLoad},
		}
		currentStates := []planState{
			{soc: 60.0},
			{soc: 60.0},
			{soc: 40.0},
		}
		pt := [2]blockActionChoice{
			{actionType: blockActionLoad},
			{actionType: blockActionStandby},
		}
		stateB := estimatePairedBlockStartState(0, 1, pt, blocks, currentChoices, currentStates, initialState, roundTripEff, nil)
		assert.InDelta(t, 40.0, stateB.soc, 1e-6, "Switching Block 0 from Standby to Load should drain stateB.soc by 20% (to 40%)")
	})

	t.Run("ExportAtA_LowersStateBSOCToExportFloor", func(t *testing.T) {
		t.Parallel()
		blocks := []timelineBlock{
			{startIdx: 0, endIdx: 0, durationHours: 1.0, minSOC: 20.0},
			{startIdx: 1, endIdx: 1, durationHours: 1.0, minSOC: 50.0},
		}
		currentChoices := []blockActionChoice{
			{actionType: blockActionLoad},
			{actionType: blockActionLoad},
		}
		currentStates := []planState{
			{soc: 80.0},
			{soc: 70.0},
			{soc: 60.0},
		}
		pt := [2]blockActionChoice{
			{actionType: blockActionExport, targetSOC: 20.0},
			{actionType: blockActionCharge, targetSOC: 50.0},
		}
		stateB := estimatePairedBlockStartState(0, 1, pt, blocks, currentChoices, currentStates, initialState, roundTripEff, nil)
		assert.InDelta(t, 20.0, stateB.soc, 1e-6, "Exporting down to 20% at Block 0 should lower stateB.soc to 20% so reserve recovery Charge at Block 1 is allowed")
	})
}

func TestCritiqueBlockPlan(t *testing.T) {
	t.Parallel()

	settings := types.Settings{
		GridChargeBatteries: true,
		GridExportBatteries: true,
		GridExportSolar:     true,
		ManageTOUSchedules:  true,
		OptimizationProfile: "balanced",
	}
	now := time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)
	// 4 intervals of 30 min (2 hours total). Block 0: cheap ($0.05), Block 1: expensive ($0.50)
	timeline := make([]planInterval, 4)
	for i := range 4 {
		ti := now.Add(time.Duration(i*30) * time.Minute)
		rate := 0.05
		exp := 0.04
		if i >= 2 {
			rate = 0.50
			exp = 0.45
		}
		timeline[i] = planInterval{
			startTime:         ti,
			endTime:           ti.Add(30 * time.Minute),
			durationHours:     0.5,
			importRate:        rate,
			exportRate:        exp,
			batteryExportRate: exp,
			solarKWH:          0.0,
			loadKWH:           0.5,
			minSOC:            20.0,
		}
	}
	blocks := []timelineBlock{
		{startIdx: 0, endIdx: 1, minImportRate: 0.05, avgImportRate: 0.05, maxImportRate: 0.05, minExportRate: 0.04, maxExportRate: 0.04, minBatteryExportRate: 0.04, maxBatteryExportRate: 0.04, minSOC: 20.0, durationHours: 1.0, isLowestPrice: true},
		{startIdx: 2, endIdx: 3, minImportRate: 0.50, avgImportRate: 0.50, maxImportRate: 0.50, minExportRate: 0.45, maxExportRate: 0.45, minBatteryExportRate: 0.45, maxBatteryExportRate: 0.45, minSOC: 20.0, durationHours: 1.0, isHighestPrice: true},
	}
	state := planState{soc: 20.0, energyKWH: 13.5 * 0.20, capacityKWH: 13.5, time: now}

	ctx := context.Background()
	winningChoices, score := critiqueBlockPlan(ctx, blocks, timeline, state, nil, postHorizonValuation{}, settings, types.SystemStatus{}, nil, 0, nil, nil)
	require.Len(t, winningChoices, 2)

	assert.Equal(t, blockActionCharge, winningChoices[0].actionType, "Critique should switch block 0 to Charge")
	assert.True(t, winningChoices[1].actionType == blockActionExport || winningChoices[1].actionType == blockActionLoad, "Critique should choose Export or Load for block 1")
	assert.Less(t, score, 2.0, "Score should reflect substantial savings from arbitrage")

	t.Run("HoldsInterveningOffPeakBlockAfterChargeAndFindsMidExportFloor", func(t *testing.T) {
		t.Parallel()

		// 3-block scenario starting at 20% SOC (minSOC = 20%):
		// - Block 0 (Super Off-Peak): $0.05/kWh import, 3h, 0.4 kWh load (charges to 100%).
		// - Block 1 (Intervening Off-Peak): $0.07/kWh import, 2h, 3.0 kWh load (must be held in Standby so charged energy is not drained before Peak).
		// - Block 2 (On-Peak): $0.50/kWh import, $0.45/kWh export, 2h, 1.0 kWh load (must export/cover peak using the energy charged in Block 0).
		timeline3 := []planInterval{
			{startTime: now, endTime: now.Add(3 * time.Hour), durationHours: 3.0, importRate: 0.05, exportRate: 0.02, batteryExportRate: 0.02, loadKWH: 0.4, minSOC: 20.0},
			{startTime: now.Add(3 * time.Hour), endTime: now.Add(5 * time.Hour), durationHours: 2.0, importRate: 0.07, exportRate: 0.02, batteryExportRate: 0.02, loadKWH: 3.0, minSOC: 20.0},
			{startTime: now.Add(5 * time.Hour), endTime: now.Add(7 * time.Hour), durationHours: 2.0, importRate: 0.50, exportRate: 0.45, batteryExportRate: 0.45, loadKWH: 1.0, minSOC: 20.0},
		}
		blocks3 := []timelineBlock{
			{startIdx: 0, endIdx: 0, minImportRate: 0.05, avgImportRate: 0.05, maxImportRate: 0.05, minExportRate: 0.02, maxExportRate: 0.02, minBatteryExportRate: 0.02, maxBatteryExportRate: 0.02, minSOC: 20.0, durationHours: 3.0, isLowestPrice: true},
			{startIdx: 1, endIdx: 1, minImportRate: 0.07, avgImportRate: 0.07, maxImportRate: 0.07, minExportRate: 0.02, maxExportRate: 0.02, minBatteryExportRate: 0.02, maxBatteryExportRate: 0.02, minSOC: 20.0, durationHours: 2.0},
			{startIdx: 2, endIdx: 2, minImportRate: 0.50, avgImportRate: 0.50, maxImportRate: 0.50, minExportRate: 0.45, maxExportRate: 0.45, minBatteryExportRate: 0.45, maxBatteryExportRate: 0.45, minSOC: 20.0, durationHours: 2.0, isHighestPrice: true},
		}
		state20 := planState{soc: 20.0, energyKWH: 13.5 * 0.20, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}

		win3, _ := critiqueBlockPlan(ctx, blocks3, timeline3, state20, nil, postHorizonValuation{knownPostHorizonRate: 0.05}, settings, types.SystemStatus{}, nil, 0, nil, nil)
		require.Len(t, win3, 3)
		assert.Equal(t, blockActionCharge, win3[0].actionType, "Block 0 must charge during Super Off-Peak")
		assert.Equal(t, blockActionStandby, win3[1].actionType, "Intervening Off-Peak Block 1 must be held in Standby to preserve charged energy for On-Peak")
		assert.Equal(t, blockActionExport, win3[2].actionType, "Block 2 must be allowed to Export because simulated block startState (after Block 0 charge) is > minSOC even though initial.soc == minSOC")
	})

	t.Run("RecoversMultiBlockReserveDeficitAndAllowsUnreachableMinSOC", func(t *testing.T) {
		t.Parallel()
		c := NewController()

		// 1. Multi-block 80% reserve deficit on a 27 kWh battery (5 kW maxChargeKW = ~17.5% SOC/hr, requiring >3 hours
		// across 3 distinct dynamic-rate blocks to recover from 20% to 80% SOC).
		timeline80 := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.08, exportRate: 0.03, batteryExportRate: 0.03, loadKWH: 0.5, minSOC: 80.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.14, exportRate: 0.03, batteryExportRate: 0.03, loadKWH: 0.5, minSOC: 80.0},
			{startTime: now.Add(2 * time.Hour), endTime: now.Add(4 * time.Hour), durationHours: 2.0, importRate: 0.09, exportRate: 0.03, batteryExportRate: 0.03, loadKWH: 1.0, minSOC: 80.0},
		}
		state27kWh := planState{soc: 20.0, energyKWH: 27.0 * 0.20, capacityKWH: 27.0, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}
		path80 := c.searchOptimalPlanBlocks(ctx, timeline80, state27kWh, nil, postHorizonValuation{knownPostHorizonRate: 0.10}, settings, types.SystemStatus{}, nil, nil)
		require.NotNil(t, path80)
		require.Len(t, path80.states, 4)
		assert.GreaterOrEqual(t, path80.states[3].soc, 80.0-reserveDeficitChargeTolerancePct,
			"Planner must charge across all 3 blocks until the 80%% reserve floor is reached")

		// 2. Impossible-to-reach 100% minSOC in a 1-hour window starting at 20% SOC:
		// Solver must stay in continuous ChargeAny during the 1-hour window and not reject the plan.
		timelineImpossible := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.12, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 0.5, minSOC: 100.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.12, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 0.5, minSOC: 20.0},
		}
		pathImp := c.searchOptimalPlanBlocks(ctx, timelineImpossible, state27kWh, nil, postHorizonValuation{knownPostHorizonRate: 0.12}, settings, types.SystemStatus{}, nil, nil)
		require.NotNil(t, pathImp)
		require.Len(t, pathImp.actions, 2)
		assert.Equal(t, types.BatteryModeChargeAny, pathImp.actions[0].batteryMode,
			"Planner must stay in continuous ChargeAny when minSOC (100%%) cannot be physically reached within the 1-hour window")
	})

	t.Run("HoldsAcrossMultipleCheapOvernightBlocksBeforeMorningPeak", func(t *testing.T) {
		t.Parallel()
		// Two cheap overnight blocks ($0.045/kWh and $0.052/kWh, separated by export rate difference)
		// followed by a $0.12/kWh morning peak, with GridChargeBatteries = false and starting SOC = 45% (minSOC = 20%).
		// Holding in Standby across BOTH cheap blocks is required so the battery does not drain at $0.045-$0.052/kWh
		// before the $0.12/kWh morning peak arrives.
		noChargeSettings := settings
		noChargeSettings.GridChargeBatteries = false
		timelineOvernight := []planInterval{
			{startTime: now, endTime: now.Add(2 * time.Hour), durationHours: 2.0, importRate: 0.045, exportRate: 0.02, batteryExportRate: 0.02, loadKWH: 3.5, minSOC: 20.0},
			{startTime: now.Add(2 * time.Hour), endTime: now.Add(4 * time.Hour), durationHours: 2.0, importRate: 0.052, exportRate: 0.09, batteryExportRate: 0.09, loadKWH: 3.5, minSOC: 20.0},
			{startTime: now.Add(4 * time.Hour), endTime: now.Add(6 * time.Hour), durationHours: 2.0, importRate: 0.120, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 3.5, minSOC: 20.0},
		}
		blocksOvernight := []timelineBlock{
			{startIdx: 0, endIdx: 0, minImportRate: 0.045, avgImportRate: 0.045, maxImportRate: 0.045, minExportRate: 0.02, maxExportRate: 0.02, minBatteryExportRate: 0.02, maxBatteryExportRate: 0.02, minSOC: 20.0, durationHours: 2.0, isLowestPrice: true},
			{startIdx: 1, endIdx: 1, minImportRate: 0.052, avgImportRate: 0.052, maxImportRate: 0.052, minExportRate: 0.09, maxExportRate: 0.09, minBatteryExportRate: 0.09, maxBatteryExportRate: 0.09, minSOC: 20.0, durationHours: 2.0},
			{startIdx: 2, endIdx: 2, minImportRate: 0.120, avgImportRate: 0.120, maxImportRate: 0.120, minExportRate: 0.04, maxExportRate: 0.04, minBatteryExportRate: 0.04, maxBatteryExportRate: 0.04, minSOC: 20.0, durationHours: 2.0, isHighestPrice: true},
		}
		state45 := planState{soc: 45.0, energyKWH: 13.5 * 0.45, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}
		winOvernight, _ := critiqueBlockPlan(ctx, blocksOvernight, timelineOvernight, state45, nil, postHorizonValuation{knownPostHorizonRate: 0.05}, noChargeSettings, types.SystemStatus{}, nil, 0, nil, nil)
		require.Len(t, winOvernight, 3)
		assert.Equal(t, blockActionStandby, winOvernight[0].actionType, "Block 0 ($0.045) must hold in Standby")
		assert.Equal(t, blockActionStandby, winOvernight[1].actionType, "Block 1 ($0.052) must also hold in Standby so battery energy reaches the $0.120 morning peak")
		assert.Equal(t, blockActionLoad, winOvernight[2].actionType, "Block 2 ($0.120 peak) must discharge in Load")
	})

	t.Run("SolverNativelySelectsCheaperChargeAndHoldBlocksWithoutValidationRules", func(t *testing.T) {
		t.Parallel()
		c := NewController()

		// 1. WaitForCheaperBlockInsteadOfCostlierCharge:
		// Block 0 ($0.058/kWh, 1h), Block 1 ($0.042/kWh, 2h), Block 2 ($0.068/kWh off-peak, 2h), Block 3 ($0.35/kWh peak, 2h).
		// Starting at 25% SOC (minSOC = 20%) with a partial peak load (3.0 kWh in Block 3, requiring ~45% SOC),
		// the solver must not charge in Block 0 ($0.058), must charge in the cheaper Block 1 ($0.042), must hold in Standby
		// through Block 2 ($0.068, where discharging $0.042/0.90 + $0.025 wear = $0.0717/kWh energy would be unprofitable),
		// and must discharge in Block 3 ($0.35)—without needing ChargeThenCheaperHold or UnprofitableGridChargeToLoad validation rules.
		noExportSettings := settings
		noExportSettings.GridExportBatteries = false
		timeline4 := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.058, exportRate: 0.02, batteryExportRate: 0.02, loadKWH: 0.5, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(3 * time.Hour), durationHours: 2.0, importRate: 0.042, exportRate: 0.02, batteryExportRate: 0.02, loadKWH: 1.0, minSOC: 20.0},
			{startTime: now.Add(3 * time.Hour), endTime: now.Add(5 * time.Hour), durationHours: 2.0, importRate: 0.068, exportRate: 0.02, batteryExportRate: 0.02, loadKWH: 3.0, minSOC: 20.0},
			{startTime: now.Add(5 * time.Hour), endTime: now.Add(7 * time.Hour), durationHours: 2.0, importRate: 0.350, exportRate: 0.02, batteryExportRate: 0.02, loadKWH: 3.0, minSOC: 20.0},
		}
		state25 := planState{soc: 25.0, energyKWH: 13.5 * 0.25, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}
		path4 := c.searchOptimalPlanBlocks(ctx, timeline4, state25, nil, postHorizonValuation{knownPostHorizonRate: 0.05}, noExportSettings, types.SystemStatus{}, nil, nil)
		require.NotNil(t, path4)
		require.Len(t, path4.actions, 4)
		assert.NotEqual(t, types.BatteryModeChargeAny, path4.actions[0].batteryMode,
			"Solver must not grid-charge in costlier Block 0 ($0.058) when cheaper Block 1 ($0.042) follows")
		assert.Equal(t, types.BatteryModeChargeAny, path4.actions[1].batteryMode,
			"Solver must grid-charge in the cheaper Block 1 ($0.042)")
		assert.Equal(t, types.BatteryModeStandby, path4.actions[2].batteryMode,
			"Solver must hold in Standby through intermediate Block 2 ($0.100) so the partial charge reaches the $0.350 Peak")
		assert.Equal(t, types.BatteryModeLoad, path4.actions[3].batteryMode,
			"Solver must discharge in Block 3 ($0.350 Peak)")

		// 2. ShiftStandbyHoldToCheaperBlock:
		// With GridChargeBatteries = false and starting SOC = 45% (minSOC = 20%, enough for only ONE 2h block of 3.0 kWh load),
		// Block 0 ($0.09/kWh, 2h), Block 1 ($0.05/kWh, 2h), Block 2 ($0.25/kWh peak, 2h):
		// Even if seeded with {Standby, Load, Load} (holding at $0.09 and discharging at $0.05), critiqueBlockPlan's
		// {Load, Standby} swap pair must shift the Standby hold to the cheaper Block 1 ($0.05) and discharge in Block 0 ($0.09).
		noChargeSettings := noExportSettings
		noChargeSettings.GridChargeBatteries = false
		timelineSwap := []planInterval{
			{startTime: now, endTime: now.Add(2 * time.Hour), durationHours: 2.0, importRate: 0.09, exportRate: 0.02, batteryExportRate: 0.02, loadKWH: 3.0, minSOC: 20.0},
			{startTime: now.Add(2 * time.Hour), endTime: now.Add(4 * time.Hour), durationHours: 2.0, importRate: 0.05, exportRate: 0.02, batteryExportRate: 0.02, loadKWH: 3.0, minSOC: 20.0},
			{startTime: now.Add(4 * time.Hour), endTime: now.Add(6 * time.Hour), durationHours: 2.0, importRate: 0.25, exportRate: 0.02, batteryExportRate: 0.02, loadKWH: 0.5, minSOC: 20.0},
		}
		blocksSwap := buildTimelineBlocks(ctx, timelineSwap, nil, noChargeSettings, types.SystemStatus{}, nil)
		require.Len(t, blocksSwap, 3)
		state45 := planState{soc: 45.0, energyKWH: 13.5 * 0.45, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}
		winSwap, _ := critiqueBlockPlan(ctx, blocksSwap, timelineSwap, state45, nil, postHorizonValuation{knownPostHorizonRate: 0.05}, noChargeSettings, types.SystemStatus{}, nil, 0, nil, nil)
		require.Len(t, winSwap, 3)
		assert.Equal(t, blockActionLoad, winSwap[0].actionType, "Solver must discharge in costlier Block 0 ($0.09)")
		assert.Equal(t, blockActionStandby, winSwap[1].actionType, "Solver must shift Standby hold to cheaper Block 1 ($0.05)")
	})

	t.Run("StandbyFloorExportCandidate_ExportsSolarSurplusAboveIntermediateStandbySOC", func(t *testing.T) {
		t.Parallel()

		// When Block 0 holds in Standby at 43.2% SOC (an intermediate SOC between coarse floors 40% and 60%)
		// with grid import at $0.21/kWh to save battery energy for Block 3's $0.45/kWh evening peak load,
		// Block 1 adds +11.9% net solar (43.2% -> 55.1%), and Block 2 has a $0.29/kWh export rate where
		// $0.29 - $0.21 = $0.08/kWh is below MinBatteryExportDifference = $0.10/kWh:
		// - Exporting down to 30% or 40% in Block 2 is rejected by HoldThenCheaperExport (< 43.2% minSOCSinceStandby).
		// - Exporting down to 60%, 65%, or 80% in Block 2 is above 55.1% SOC (zero export).
		// critiqueBlockPlan must include standbyFloor = math.Ceil(43.2) = 44.0% so Pass 1 discovers
		// blockActionExport at Block 2 and exports the solar surplus down to ~44.0% while preserving
		// the 43.2% -> 30.0% cushion for Block 3's $0.45/kWh evening peak load.
		standbyExpSettings := settings
		standbyExpSettings.MinBatterySOC = 30.0
		standbyExpSettings.MinBatteryExportDifferenceDollarsPerKWH = 0.10
		timelineStandbyExp := []planInterval{
			{startTime: now, endTime: now.Add(2 * time.Hour), durationHours: 2.0, importRate: 0.21, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 2.0, minSOC: 30.0},
			{startTime: now.Add(2 * time.Hour), endTime: now.Add(4 * time.Hour), durationHours: 2.0, importRate: 0.21, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.5, solarKWH: 2.2, minSOC: 30.0},
			{startTime: now.Add(4 * time.Hour), endTime: now.Add(6 * time.Hour), durationHours: 2.0, importRate: 0.30, exportRate: 0.29, batteryExportRate: 0.29, loadKWH: 0.1, minSOC: 30.0},
			{startTime: now.Add(6 * time.Hour), endTime: now.Add(8 * time.Hour), durationHours: 2.0, importRate: 0.45, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 2.0, minSOC: 30.0},
		}
		blocksStandbyExp := []timelineBlock{
			{startIdx: 0, endIdx: 0, minImportRate: 0.21, avgImportRate: 0.21, maxImportRate: 0.21, minExportRate: 0.05, maxExportRate: 0.05, minBatteryExportRate: 0.05, maxBatteryExportRate: 0.05, minSOC: 30.0, durationHours: 2.0, isLowestPrice: true, netSolarKWH: -2.0},
			{startIdx: 1, endIdx: 1, minImportRate: 0.21, avgImportRate: 0.21, maxImportRate: 0.21, minExportRate: 0.05, maxExportRate: 0.05, minBatteryExportRate: 0.05, maxBatteryExportRate: 0.05, minSOC: 30.0, durationHours: 2.0, isLowestPrice: true, netSolarKWH: 1.7},
			{startIdx: 2, endIdx: 2, minImportRate: 0.30, avgImportRate: 0.30, maxImportRate: 0.30, minExportRate: 0.29, maxExportRate: 0.29, minBatteryExportRate: 0.29, maxBatteryExportRate: 0.29, minSOC: 30.0, durationHours: 2.0, netSolarKWH: -0.1},
			{startIdx: 3, endIdx: 3, minImportRate: 0.45, avgImportRate: 0.45, maxImportRate: 0.45, minExportRate: 0.05, maxExportRate: 0.05, minBatteryExportRate: 0.05, maxBatteryExportRate: 0.05, minSOC: 30.0, durationHours: 2.0, isHighestPrice: true, netSolarKWH: -2.0},
		}
		initStandbyExp := planState{soc: 43.2, energyKWH: 13.5 * 0.432, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}
		winStandbyExp, _ := critiqueBlockPlan(ctx, blocksStandbyExp, timelineStandbyExp, initStandbyExp, nil, postHorizonValuation{knownPostHorizonRate: 0.21}, standbyExpSettings, types.SystemStatus{}, nil, 0, nil, nil)
		require.Len(t, winStandbyExp, 4)
		assert.Equal(t, blockActionStandby, winStandbyExp[0].actionType, "Block 0 must hold in Standby at 43.2% SOC")
		assert.Equal(t, blockActionExport, winStandbyExp[2].actionType, "Block 2 must discover blockActionExport via standbyFloor (44.0%)")
		assert.InDelta(t, 44.0, winStandbyExp[2].targetSOC, 0.1, "Block 2 export floor must match math.Ceil(43.2) = 44.0%")
		assert.Equal(t, blockActionLoad, winStandbyExp[3].actionType, "Block 3 must discharge the preserved 44.0% -> 30.0% cushion to cover $0.45/kWh load")
	})

	t.Run("PairedChargeHoldTrial_DoesNotForceDominatedStandbyOnPrecedingPeakBlock", func(t *testing.T) {
		t.Parallel()

		// Day-1 Peak Block 0 ($0.35/kWh) -> Overnight Off-Peak Block 1 ($0.08/kWh) -> Day-2 Peak Block 2 ($0.35/kWh).
		// When Pass 2 tests paired {Charge at Block 1, Load/Export at Block 2} under tcHold, Block 0 ($0.35/kWh ceiling)
		// must NOT be rewritten from Load to Standby—it must discharge existing battery energy during Day-1 Peak first.
		noExportSettings := settings
		noExportSettings.GridExportBatteries = false
		timelinePeakThenCharge := []planInterval{
			{startTime: now, endTime: now.Add(2 * time.Hour), durationHours: 2.0, importRate: 0.35, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 2.0, minSOC: 20.0},
			{startTime: now.Add(2 * time.Hour), endTime: now.Add(4 * time.Hour), durationHours: 2.0, importRate: 0.08, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.5, minSOC: 20.0},
			{startTime: now.Add(4 * time.Hour), endTime: now.Add(6 * time.Hour), durationHours: 2.0, importRate: 0.35, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 3.0, minSOC: 20.0},
		}
		blocksPeakThenCharge := buildTimelineBlocks(ctx, timelinePeakThenCharge, nil, noExportSettings, types.SystemStatus{}, nil)
		require.Len(t, blocksPeakThenCharge, 3)
		assert.False(t, isBlockActionAllowed(0, blocksPeakThenCharge[0], blockActionChoice{actionType: blockActionStandby}, blocksPeakThenCharge, planState{soc: 35.0, energyKWH: 13.5 * 0.35, capacityKWH: 13.5, time: now}, nil, postHorizonValuation{knownPostHorizonRate: 0.08}, noExportSettings, types.SystemStatus{}, timelinePeakThenCharge, nil))

		state35 := planState{soc: 35.0, energyKWH: 13.5 * 0.35, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}
		win, _ := critiqueBlockPlan(ctx, blocksPeakThenCharge, timelinePeakThenCharge, state35, nil, postHorizonValuation{knownPostHorizonRate: 0.08}, noExportSettings, types.SystemStatus{}, nil, 0, nil, nil)
		require.Len(t, win, 3)
		assert.Equal(t, blockActionLoad, win[0].actionType, "Day-1 Peak Block 0 must discharge in Load rather than being forced into Standby by tcHold")
		assert.Equal(t, blockActionCharge, win[1].actionType, "Overnight Block 1 must grid-charge for Day-2 Peak")
		assert.Equal(t, blockActionLoad, win[2].actionType, "Day-2 Peak Block 2 must discharge in Load")
	})

	t.Run("ContinuesDirectSolarExportDuringOvercastPeakDipUntilSunset", func(t *testing.T) {
		t.Parallel()
		c := NewController()

		touSettings := settings
		touSettings.MinBatterySOC = 30.0
		touSettings.MinBatteryExportDifferenceDollarsPerKWH = 0.10

		// Receding two-tier TOU peak horizon (On-Peak $0.30 import / $0.295 export, Off-Peak $0.2075 import / $0.2025 export):
		// - Poll 1 (sunny start >= 0.5 kW): interval 0 has 1.2 kW solar, intervals 1..2 have 0.30 kW overcast solar,
		//   intervals 3..4 are post-sunset (0.0 kW), interval 5 is Off-Peak.
		poll1Start := time.Date(2026, 11, 10, 13, 0, 0, 0, time.UTC)
		buildHorizon := func(fromIdx int) []planInterval {
			full := []planInterval{
				{startTime: poll1Start, endTime: poll1Start.Add(time.Hour), durationHours: 1.0, importRate: 0.30, exportRate: 0.295, batteryExportRate: 0.295, solarKWH: 1.20, loadKWH: 0.40, minSOC: 30.0},
				{startTime: poll1Start.Add(time.Hour), endTime: poll1Start.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.30, exportRate: 0.295, batteryExportRate: 0.295, solarKWH: 0.30, loadKWH: 0.40, minSOC: 30.0},
				{startTime: poll1Start.Add(2 * time.Hour), endTime: poll1Start.Add(3 * time.Hour), durationHours: 1.0, importRate: 0.30, exportRate: 0.295, batteryExportRate: 0.295, solarKWH: 0.20, loadKWH: 0.40, minSOC: 30.0},
				{startTime: poll1Start.Add(3 * time.Hour), endTime: poll1Start.Add(4 * time.Hour), durationHours: 1.0, importRate: 0.30, exportRate: 0.295, batteryExportRate: 0.295, solarKWH: 0.0, loadKWH: 0.50, minSOC: 30.0},
				{startTime: poll1Start.Add(4 * time.Hour), endTime: poll1Start.Add(5 * time.Hour), durationHours: 1.0, importRate: 0.30, exportRate: 0.295, batteryExportRate: 0.295, solarKWH: 0.0, loadKWH: 0.50, minSOC: 30.0},
				{startTime: poll1Start.Add(5 * time.Hour), endTime: poll1Start.Add(15 * time.Hour), durationHours: 10.0, importRate: 0.2075, exportRate: 0.2025, batteryExportRate: 0.2025, solarKWH: 0.0, loadKWH: 3.00, minSOC: 30.0},
			}
			return full[fromIdx:]
		}

		state45 := planState{soc: 45.0, energyKWH: 30.0 * 0.45, capacityKWH: 30.0, maxChargeKW: 10.0, maxDischargeKW: 10.0, time: poll1Start}
		path1 := c.searchOptimalPlanBlocks(ctx, buildHorizon(0), state45, nil, postHorizonValuation{knownPostHorizonRate: 0.2075}, touSettings, types.SystemStatus{}, nil, nil)
		require.NotNil(t, path1)
		if assert.NotEmpty(t, path1.actions) {
			assert.Equal(t, types.BatteryModeLoad, path1.actions[0].batteryMode)
			assert.Equal(t, types.SolarModeExport, path1.actions[0].solarMode, "Sunny peak interval (>= 0.5 kW) must initiate DirectSolarExport")
		}

		// Poll 2 (1 hour later, overcast 0.30 kW / 0.20 kW < 0.5 kW): continuing from Poll 1 keeps SolarModeExport active.
		state43 := planState{soc: 43.0, energyKWH: 30.0 * 0.43, capacityKWH: 30.0, maxChargeKW: 10.0, maxDischargeKW: 10.0, time: poll1Start.Add(time.Hour)}
		lastAct1 := &types.Action{
			Timestamp:   poll1Start,
			BatteryMode: path1.actions[0].batteryMode,
			SolarMode:   path1.actions[0].solarMode,
		}
		path2 := c.searchOptimalPlanBlocks(ctx, buildHorizon(1), state43, nil, postHorizonValuation{knownPostHorizonRate: 0.2075}, touSettings, types.SystemStatus{}, lastAct1, nil)
		require.NotNil(t, path2)
		if assert.NotEmpty(t, path2.actions) {
			assert.Equal(t, types.BatteryModeLoad, path2.actions[0].batteryMode)
			assert.Equal(t, types.SolarModeExport, path2.actions[0].solarMode, "Overcast mid-peak dip (0.30 kW) must continue SolarModeExport when lastAction exported solar")
		}

		// Poll 3 (3 hours later, post-sunset 0.0 kW): exits SolarModeExport cleanly while preserving tail BatteryModeExport.
		state40 := planState{soc: 40.0, energyKWH: 30.0 * 0.40, capacityKWH: 30.0, maxChargeKW: 10.0, maxDischargeKW: 10.0, time: poll1Start.Add(3 * time.Hour)}
		lastAct2 := &types.Action{
			Timestamp:   poll1Start.Add(2 * time.Hour),
			BatteryMode: path2.actions[0].batteryMode,
			SolarMode:   path2.actions[0].solarMode,
		}
		path3 := c.searchOptimalPlanBlocks(ctx, buildHorizon(3), state40, nil, postHorizonValuation{knownPostHorizonRate: 0.2075}, touSettings, types.SystemStatus{}, lastAct2, nil)
		require.NotNil(t, path3)
		if assert.Len(t, path3.actions, 3) {
			assert.Equal(t, types.BatteryModeLoad, path3.actions[0].batteryMode)
			assert.Equal(t, types.SolarModeAny, path3.actions[0].solarMode, "Post-sunset (0.0 kW) must exit SolarModeExport")
			assert.Equal(t, types.BatteryModeExport, path3.actions[1].batteryMode, "Tail of On-Peak must still dump surplus battery")
		}
	})

	t.Run("RecoversMidBlockDeficitsInSunnyLoadBlocksAndStepUpsWhilePreservingBufferSolarRecovery", func(t *testing.T) {
		t.Parallel()
		c := NewController()

		// 1. Initial SOC deficit (12% < 20% minSOC) in a sunny block where the first two 20m intervals are dark
		// (40m > chargeCompletionBufferDuration) and later intervals have strong solar lifting block-end SOC to 100%.
		sunnyDeficitTimeline := make([]planInterval, 6)
		for i := range 6 {
			ti := now.Add(time.Duration(i*20) * time.Minute)
			solar := 0.0
			if i >= 2 {
				solar = 4.0
			}
			sunnyDeficitTimeline[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(20 * time.Minute),
				durationHours:     1.0 / 3.0,
				importRate:        0.15,
				exportRate:        0.05,
				batteryExportRate: 0.05,
				solarKWH:          solar,
				loadKWH:           0.3,
				minSOC:            20.0,
			}
		}
		sunnyBlocks := buildTimelineBlocks(ctx, sunnyDeficitTimeline, nil, settings, types.SystemStatus{}, nil)
		state12 := planState{soc: 12.0, energyKWH: 13.5 * 0.12, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}
		winSunny, sunnyScore := critiqueBlockPlan(ctx, sunnyBlocks, sunnyDeficitTimeline, state12, nil, postHorizonValuation{knownPostHorizonRate: 0.15}, settings, types.SystemStatus{}, nil, 0, nil, nil)
		assert.Less(t, sunnyScore, math.MaxFloat64, "critiqueBlockPlan must find a valid recovery plan for sunny initial deficit")
		if assert.NotEmpty(t, winSunny) {
			assert.Equal(t, blockActionCharge, winSunny[0].actionType, "Sunny Load block with unrecovered early deficit steps must upgrade to Charge")
		}

		// 2. Downstream minSOC step-up (20% -> 50%) on a sunny block with dark early steps and sunny late steps.
		stepUpTimeline := make([]planInterval, 7)
		stepUpTimeline[0] = planInterval{
			startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0,
			importRate: 0.12, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 1.0, minSOC: 20.0,
		}
		for i := range 6 {
			ti := now.Add(time.Hour + time.Duration(i*20)*time.Minute)
			solar := 0.0
			if i >= 2 {
				solar = 4.0
			}
			stepUpTimeline[i+1] = planInterval{
				startTime: ti, endTime: ti.Add(20 * time.Minute), durationHours: 1.0 / 3.0,
				importRate: 0.18, exportRate: 0.04, batteryExportRate: 0.04, solarKWH: solar, loadKWH: 0.3, minSOC: 50.0,
			}
		}
		stepUpBlocks := buildTimelineBlocks(ctx, stepUpTimeline, nil, settings, types.SystemStatus{}, nil)
		require.Len(t, stepUpBlocks, 2)
		state25 := planState{soc: 25.0, energyKWH: 13.5 * 0.25, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}
		winStepUp, stepUpScore := critiqueBlockPlan(ctx, stepUpBlocks, stepUpTimeline, state25, nil, postHorizonValuation{knownPostHorizonRate: 0.12}, settings, types.SystemStatus{}, nil, 0, nil, nil)
		assert.Less(t, stepUpScore, math.MaxFloat64, "critiqueBlockPlan must find a valid plan for downstream sunny minSOC step-up")
		assert.True(t, winStepUp[0].actionType == blockActionCharge || winStepUp[1].actionType == blockActionCharge,
			"Planner must schedule grid recovery before or at the start of the sunny minSOC step-up")
		pathStepUp := c.searchOptimalPlanBlocks(ctx, stepUpTimeline, state25, nil, postHorizonValuation{knownPostHorizonRate: 0.12}, settings, types.SystemStatus{}, nil, nil)
		require.NotNil(t, pathStepUp)
		validStepUp, reasonStepUp := validateCandidateTrajectory(pathStepUp.actions, stepUpTimeline, settings, getWearRates(settings, settings.GetOptimizationParams()), 0.90, state25, 0)
		assert.True(t, validStepUp, "Optimized trajectory for sunny step-up must be valid: "+reasonStepUp)

		// 3. Deficit that recovers from solar within chargeCompletionBufferDuration (two 10m intervals: 0..10m dark,
		// 10..20m sunny lifting SOC above 20% by minute 20) stays in Load without unnecessary grid charging.
		fastSolarTimeline := []planInterval{
			{startTime: now, endTime: now.Add(10 * time.Minute), durationHours: 10.0 / 60.0, importRate: 0.20, exportRate: 0.05, batteryExportRate: 0.05, solarKWH: 0.0, loadKWH: 0.1, minSOC: 20.0},
			{startTime: now.Add(10 * time.Minute), endTime: now.Add(20 * time.Minute), durationHours: 10.0 / 60.0, importRate: 0.20, exportRate: 0.05, batteryExportRate: 0.05, solarKWH: 1.5, loadKWH: 0.1, minSOC: 20.0},
			{startTime: now.Add(20 * time.Minute), endTime: now.Add(40 * time.Minute), durationHours: 20.0 / 60.0, importRate: 0.20, exportRate: 0.05, batteryExportRate: 0.05, solarKWH: 1.5, loadKWH: 0.2, minSOC: 20.0},
		}
		fastSolarBlocks := buildTimelineBlocks(ctx, fastSolarTimeline, nil, settings, types.SystemStatus{}, nil)
		state16 := planState{soc: 16.0, energyKWH: 13.5 * 0.16, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}
		winFastSolar, fastSolarScore := critiqueBlockPlan(ctx, fastSolarBlocks, fastSolarTimeline, state16, nil, postHorizonValuation{knownPostHorizonRate: 0.20}, settings, types.SystemStatus{}, nil, 0, nil, nil)
		assert.Less(t, fastSolarScore, math.MaxFloat64)
		if assert.NotEmpty(t, winFastSolar) {
			assert.Equal(t, blockActionLoad, winFastSolar[0].actionType, "Solar recovery within 20m buffer must preserve Load without forcing grid charge")
		}
	})

	t.Run("HandlesImportCapsOutagesAnd100PercentReserveDeficitsWithoutFallback", func(t *testing.T) {
		t.Parallel()
		c := NewController()

		// 1. Grid import cap saturating Block 0 (6.0 kW load vs 5.0 kW MaxGridImportKW) during an initial deficit,
		// followed by lighter load in Block 1 where recovery finishes.
		capTimeline := []planInterval{
			{startTime: now, endTime: now.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.10, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 2.0, minSOC: 20.0},
			{startTime: now.Add(20 * time.Minute), endTime: now.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.10, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 2.0, minSOC: 20.0},
			{startTime: now.Add(40 * time.Minute), endTime: now.Add(60 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.10, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 2.0, minSOC: 20.0},
			{startTime: now.Add(60 * time.Minute), endTime: now.Add(80 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.18, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 0.2, minSOC: 20.0},
			{startTime: now.Add(80 * time.Minute), endTime: now.Add(100 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.18, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 0.2, minSOC: 20.0},
		}
		capStatus := types.SystemStatus{MaxGridImportKW: 5.0}
		capBlocks := buildTimelineBlocks(ctx, capTimeline, nil, settings, capStatus, nil)
		require.Len(t, capBlocks, 2)
		capState := planState{soc: 14.0, energyKWH: 13.5 * 0.14, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, maxGridImportKW: 5.0, time: now}
		winCap, capScore := critiqueBlockPlan(ctx, capBlocks, capTimeline, capState, nil, postHorizonValuation{knownPostHorizonRate: 0.10}, settings, capStatus, nil, 0, nil, nil)
		assert.Less(t, capScore, math.MaxFloat64, "Import-capped initial deficit must produce a valid trajectory")
		if assert.Len(t, winCap, 2) {
			assert.Equal(t, blockActionCharge, winCap[0].actionType)
			assert.Equal(t, blockActionCharge, winCap[1].actionType)
		}
		pathCap := c.searchOptimalPlanBlocks(ctx, capTimeline, capState, nil, postHorizonValuation{knownPostHorizonRate: 0.10}, settings, capStatus, nil, nil)
		if assert.Len(t, pathCap.actions, 5) {
			for i := range 4 {
				assert.Equal(t, types.BatteryModeChargeAny, pathCap.actions[i].batteryMode, "Must maintain ChargeAny across import-capped intervals and into Block 1 recovery")
			}
			assert.GreaterOrEqual(t, pathCap.states[5].soc, 20.0-reserveDeficitChargeTolerancePct)
		}

		// 2. Grid outage (GridUnavailable) while battery is below reserve floor (10% < 20% minSOC).
		outageStatus := types.SystemStatus{GridUnavailable: true}
		outageBlocks := buildTimelineBlocks(ctx, timeline, nil, settings, outageStatus, nil)
		outageState := planState{soc: 10.0, energyKWH: 13.5 * 0.10, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}
		_, outageScore := critiqueBlockPlan(ctx, outageBlocks, timeline, outageState, nil, postHorizonValuation{knownPostHorizonRate: 0.10}, settings, outageStatus, nil, 0, nil, nil)
		assert.Less(t, outageScore, math.MaxFloat64, "Grid outage below reserve must not fail all trajectories in critiqueBlockPlan")
		pathOutage := c.searchOptimalPlanBlocks(ctx, timeline, outageState, nil, postHorizonValuation{knownPostHorizonRate: 0.10}, settings, outageStatus, nil, nil)
		if assert.Len(t, pathOutage.actions, len(timeline)) {
			for i, act := range pathOutage.actions {
				assert.Equal(t, types.BatteryModeLoad, act.batteryMode, "Outage interval %d must stay in Load", i)
				assert.Equal(t, types.ActionReasonGridUnavailable, act.reason)
			}
		}

		// 3. 100% reserve floor with 94.2% SOC (< 94.95%) recharges to 100%, while 97.5% SOC (>= 94.95%) stays in Load.
		fullReserveSettings := settings
		fullReserveSettings.MinBatterySOC = 100.0
		fullReserveTimeline := make([]planInterval, 4)
		copy(fullReserveTimeline, timeline)
		for i := range fullReserveTimeline {
			fullReserveTimeline[i].minSOC = 100.0
		}
		fullReserveBlocks := buildTimelineBlocks(ctx, fullReserveTimeline, nil, fullReserveSettings, types.SystemStatus{}, nil)
		state942 := planState{soc: 94.2, energyKWH: 13.5 * 0.942, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}
		win942, score942 := critiqueBlockPlan(ctx, fullReserveBlocks, fullReserveTimeline, state942, nil, postHorizonValuation{knownPostHorizonRate: 0.05}, fullReserveSettings, types.SystemStatus{}, nil, 0, nil, nil)
		assert.Less(t, score942, math.MaxFloat64, "94.2%% SOC on 100%% reserve must find a valid recovery plan")
		if assert.NotEmpty(t, win942) {
			assert.Equal(t, blockActionCharge, win942[0].actionType)
		}
		path942 := c.searchOptimalPlanBlocks(ctx, fullReserveTimeline, state942, nil, postHorizonValuation{knownPostHorizonRate: 0.05}, fullReserveSettings, types.SystemStatus{}, nil, nil)
		if assert.NotEmpty(t, path942.actions) {
			assert.Equal(t, types.BatteryModeChargeAny, path942.actions[0].batteryMode)
			assert.GreaterOrEqual(t, path942.states[1].soc, 99.5)
		}

		state975 := planState{soc: 97.5, energyKWH: 13.5 * 0.975, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}
		win975, score975 := critiqueBlockPlan(ctx, fullReserveBlocks, fullReserveTimeline, state975, nil, postHorizonValuation{knownPostHorizonRate: 0.05}, fullReserveSettings, types.SystemStatus{}, nil, 0, nil, nil)
		assert.Less(t, score975, math.MaxFloat64)
		if assert.NotEmpty(t, win975) {
			assert.Equal(t, blockActionLoad, win975[0].actionType, "97.5%% SOC within initial drift tolerance of 100%% reserve must stay in Load")
		}
	})

	t.Run("ZeroPriceVPPEvent_PreChargesOffPeakAndHandlesNegativePricesWithoutFallback", func(t *testing.T) {
		t.Parallel()
		c := NewController()
		vppSettings := settings
		vppSettings.GridExportBatteries = true
		vppSettings.GridExportSolar = true
		vppSettings.ManageTOUSchedules = true
		wear := getWearRates(vppSettings, vppSettings.GetOptimizationParams())

		// 1. Mandatory VPP event with zero explicit VPP price (vpp.price == 0, ambient exportRate = $0.05/kWh):
		// Timeline spans 2h off-peak ($0.10/kWh), 2h mandatory VPPPrep ($0.25/kWh), and 2h active VPP ($0.35/kWh import, $0.05/kWh export).
		// critiqueBlockPlan must find a valid trajectory (score < MaxFloat64) that pre-charges during the $0.10 off-peak block
		// rather than falling back to all-Load and relying on $0.25 VPPPrep emergency top-up.
		vppStart := now.Add(4 * time.Hour)
		mandVPP := []vppAnchor{
			{
				eventStart: vppStart,
				eventEnd:   vppStart.Add(2 * time.Hour),
				deadline:   now.Add(2 * time.Hour),
				mandatory:  true,
				vppSoc:     20.0,
				price:      0.0,
			},
		}
		mandTimeline := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.10, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.5, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.10, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.5, minSOC: 20.0},
			{startTime: now.Add(2 * time.Hour), endTime: now.Add(3 * time.Hour), durationHours: 1.0, importRate: 0.25, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.5, minSOC: 20.0},
			{startTime: now.Add(3 * time.Hour), endTime: now.Add(4 * time.Hour), durationHours: 1.0, importRate: 0.25, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.5, minSOC: 20.0},
			{startTime: now.Add(4 * time.Hour), endTime: now.Add(5 * time.Hour), durationHours: 1.0, importRate: 0.35, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.5, minSOC: 20.0},
			{startTime: now.Add(5 * time.Hour), endTime: now.Add(6 * time.Hour), durationHours: 1.0, importRate: 0.35, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.5, minSOC: 20.0},
		}
		state40 := planState{soc: 40.0, energyKWH: 13.5 * 0.40, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}
		status40 := types.SystemStatus{BatteryCapacityKWH: 13.5, BatterySOC: 40.0}
		mandBlocks := buildTimelineBlocks(ctx, mandTimeline, mandVPP, vppSettings, status40, nil)
		winMand, mandScore := critiqueBlockPlan(ctx, mandBlocks, mandTimeline, state40, mandVPP, postHorizonValuation{knownPostHorizonRate: 0.10}, vppSettings, status40, nil, 0, nil, nil)
		assert.Less(t, mandScore, math.MaxFloat64, "Mandatory zero-price VPP event must produce a valid score without fallback")
		if assert.NotEmpty(t, winMand) {
			assert.Equal(t, blockActionCharge, winMand[0].actionType, "Must pre-charge during cheaper $0.10/kWh off-peak block before mandatory VPP prep")
		}
		pathMand := c.searchOptimalPlanBlocks(ctx, mandTimeline, state40, mandVPP, postHorizonValuation{knownPostHorizonRate: 0.10}, vppSettings, status40, nil, nil)
		if assert.Len(t, pathMand.actions, 6) {
			assert.Equal(t, types.BatteryModeChargeAny, pathMand.actions[0].batteryMode)
			assert.GreaterOrEqual(t, pathMand.states[2].soc, vppMinFullCapacitySOC, "Must reach full capacity before VPPPrep takeover")
			assert.Equal(t, types.BatteryModeExport, pathMand.actions[4].batteryMode)
			assert.Equal(t, types.ActionReasonVPPActive, pathMand.actions[4].reason)
			validMandPath, reasonMandPath := validateCandidateTrajectory(pathMand.actions, mandTimeline, vppSettings, wear, 0.90, state40, 0)
			assert.True(t, validMandPath, "Final mandatory VPP trajectory must be valid: "+reasonMandPath)
		}

		// 2. Negative import price (-$0.02/kWh) followed by non-mandatory zero-price VPP export ($0.01/kWh export, < $0.05 export gate):
		negVPP := []vppAnchor{
			{
				eventStart: now.Add(time.Hour),
				eventEnd:   now.Add(2 * time.Hour),
				deadline:   now.Add(time.Hour),
				mandatory:  false,
				vppSoc:     20.0,
				price:      0.0,
			},
		}
		negTimeline := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: -0.02, exportRate: 0.01, batteryExportRate: 0.01, loadKWH: 0.3, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.25, exportRate: 0.01, batteryExportRate: 0.01, loadKWH: 0.5, minSOC: 20.0},
		}
		negBlocks := buildTimelineBlocks(ctx, negTimeline, negVPP, vppSettings, status40, nil)
		_, negScore := critiqueBlockPlan(ctx, negBlocks, negTimeline, state40, negVPP, postHorizonValuation{knownPostHorizonRate: 0.10}, vppSettings, status40, nil, 0, nil, nil)
		assert.Less(t, negScore, math.MaxFloat64, "Negative-price charge before zero-price VPP export must not fail all trajectories")
	})

	t.Run("SharedScratchReuse_MatchesFreshCritiqueWithReserveRecovery", func(t *testing.T) {
		t.Parallel()
		stepUpSettings := settings
		stepUpSettings.MinBatterySOC = 20.0
		tlA := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.06, exportRate: 0.03, batteryExportRate: 0.03, loadKWH: 0.8, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.11, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 1.2, minSOC: 50.0},
			{startTime: now.Add(2 * time.Hour), endTime: now.Add(3 * time.Hour), durationHours: 1.0, importRate: 0.36, exportRate: 0.30, batteryExportRate: 0.30, loadKWH: 1.5, minSOC: 20.0},
		}
		blocksA := buildTimelineBlocks(ctx, tlA, nil, stepUpSettings, types.SystemStatus{}, nil)
		initA := planState{soc: 22.0, energyKWH: 13.5 * 0.22, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}

		tlB := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.10, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 0.5, minSOC: 40.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.28, exportRate: 0.22, batteryExportRate: 0.22, loadKWH: 1.0, minSOC: 20.0},
		}
		blocksB := buildTimelineBlocks(ctx, tlB, nil, stepUpSettings, types.SystemStatus{}, nil)
		initB := planState{soc: 15.0, energyKWH: 13.5 * 0.15, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}

		scratch := newPlanSearchScratch(len(tlA), len(blocksA))
		gotChoicesA, gotScoreA := critiqueBlockPlan(ctx, blocksA, tlA, initA, nil, postHorizonValuation{knownPostHorizonRate: 0.12}, stepUpSettings, types.SystemStatus{}, nil, 0, nil, scratch)
		gotChoicesB, gotScoreB := critiqueBlockPlan(ctx, blocksB, tlB, initB, nil, postHorizonValuation{knownPostHorizonRate: 0.10}, stepUpSettings, types.SystemStatus{}, nil, 0, nil, scratch)

		wantChoicesA, wantScoreA := critiqueBlockPlan(ctx, blocksA, tlA, initA, nil, postHorizonValuation{knownPostHorizonRate: 0.12}, stepUpSettings, types.SystemStatus{}, nil, 0, nil, nil)
		wantChoicesB, wantScoreB := critiqueBlockPlan(ctx, blocksB, tlB, initB, nil, postHorizonValuation{knownPostHorizonRate: 0.10}, stepUpSettings, types.SystemStatus{}, nil, 0, nil, nil)

		assert.Equal(t, wantChoicesA, gotChoicesA)
		assert.Equal(t, wantScoreA, gotScoreA)
		assert.Equal(t, wantChoicesB, gotChoicesB)
		assert.Equal(t, wantScoreB, gotScoreB)
	})

	t.Run("ReserveRecoveryHelpers_ClassificationAndDeficitDetection", func(t *testing.T) {
		t.Parallel()
		assert.True(t, (blockActionChoice{actionType: blockActionCharge, targetSOC: 20.0}).isReserveRecoveryCharge(20.0))
		assert.True(t, (blockActionChoice{actionType: blockActionCharge, targetSOC: 20.0 + socTargetTolerancePct}).isReserveRecoveryCharge(20.0))
		assert.False(t, (blockActionChoice{actionType: blockActionCharge, targetSOC: 20.0 + socTargetTolerancePct + 0.1}).isReserveRecoveryCharge(20.0))
		assert.False(t, (blockActionChoice{actionType: blockActionLoad, targetSOC: 20.0}).isReserveRecoveryCharge(20.0))

		assert.True(t, (blockActionChoice{actionType: blockActionLoad}).canUpgradeToReserveRecovery())
		assert.False(t, (blockActionChoice{actionType: blockActionStandby}).canUpgradeToReserveRecovery())
		assert.False(t, (blockActionChoice{actionType: blockActionCharge, targetSOC: 20.0}).canUpgradeToReserveRecovery())
		assert.False(t, (blockActionChoice{actionType: blockActionExport, targetSOC: 20.0}).canUpgradeToReserveRecovery())

		it20 := planInterval{startTime: now, endTime: now.Add(20 * time.Minute), durationHours: 1.0 / 3.0, minSOC: 20.0}
		deficitSt := planState{soc: 18.5}
		withinTolSt := planState{soc: 20.0 - reserveDeficitChargeTolerancePct + 0.05}
		loadAct := actionCandidate{batteryMode: types.BatteryModeLoad}
		chargeAct := actionCandidate{batteryMode: types.BatteryModeChargeAny}
		outageAct := actionCandidate{batteryMode: types.BatteryModeLoad, reason: types.ActionReasonGridUnavailable}

		assert.True(t, it20.isReserveDeficitStep(deficitSt, deficitSt, loadAct, 20.0, 20.0))
		assert.False(t, it20.isReserveDeficitStep(deficitSt, withinTolSt, loadAct, 20.0, 20.0), "Recovering into tolerance by end of step clears deficit")
		assert.False(t, it20.isReserveDeficitStep(withinTolSt, deficitSt, loadAct, 20.0, 20.0), "Starting within tolerance is not an entire-step deficit")
		assert.False(t, it20.isReserveDeficitStep(deficitSt, deficitSt, chargeAct, 20.0, 20.0), "Active grid charge is exempt")
		assert.False(t, it20.isReserveDeficitStep(deficitSt, deficitSt, outageAct, 20.0, 20.0), "Hard override reason is exempt")
		// Passive initial drift within initialReserveDriftTolerancePct (5.05%) at step 0 is tolerated;
		// deeper drift (> 5.05%, e.g. 14.5% on a 20% reserve) must trigger reserve deficit recovery.
		assert.False(t, it20.isReserveDeficitStep(planState{soc: 17.3}, planState{soc: 17.3}, loadAct, 17.3, 20.0), "Resting 2.7% drift at step 0 is tolerated")
		assert.True(t, it20.isReserveDeficitStep(planState{soc: 14.5}, planState{soc: 14.5}, loadAct, 14.5, 20.0), "Substantial 5.5% drift at step 0 triggers deficit recovery")

		blk := timelineBlock{startIdx: 0, endIdx: 1, minSOC: 20.0}
		tl := []planInterval{it20, it20}
		actsNoDeficit := []actionCandidate{chargeAct, loadAct}
		statesRecovered := []planState{deficitSt, withinTolSt, withinTolSt}
		assert.False(t, blk.hasReserveDeficitStep(actsNoDeficit, statesRecovered, tl))

		actsDeficit := []actionCandidate{loadAct, loadAct}
		statesDeficit := []planState{withinTolSt, deficitSt, deficitSt}
		assert.True(t, blk.hasReserveDeficitStep(actsDeficit, statesDeficit, tl))
	})

	t.Run("NarrowBandPartialStandbyFloor_DischargesPeakDownToDownstreamReserve", func(t *testing.T) {
		t.Parallel()
		// Reproduces narrow [minSOC=15%, startSOC=31%] On-Peak block followed by an overnight 20% reserve
		// step-up and a morning Off-Peak block with GridChargeBatteries=true where recharging at Off-Peak
		// ($0.2847 + RTE + wear > $0.3206) is uneconomical. Full Load on On-Peak drains below 20% (~17.6%),
		// forcing an uneconomical 20% reserve recovery charge at 21:00. Pass 1's adaptive Standby floors
		// (downstream 20% + midpoint 25%) must allow partial On-Peak discharge down to ~20% rather than
		// holding all of On-Peak in Standby and discharging Off-Peak.
		st := types.Settings{
			GridChargeBatteries: true,
			GridExportBatteries: false,
			GridExportSolar:     true,
			MinBatterySOC:       15.0,
		}
		var tl []planInterval
		// 16:00-21:00 On-Peak ($0.3206, minSOC 15%), 15 x 20min intervals, 0.38 kWh load each (~13.5% SOC on 42 kWh)
		tPeak := time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC)
		for i := range 15 {
			ts := tPeak.Add(time.Duration(i*20) * time.Minute)
			tl = append(tl, planInterval{
				startTime: ts, endTime: ts.Add(20 * time.Minute), durationHours: 1.0 / 3.0,
				importRate: 0.3206, exportRate: 0.10, batteryExportRate: 0.10,
				loadKWH: 0.38, minSOC: 15.0,
			})
		}
		// 21:00-07:00 Overnight Off-Peak ($0.2847, minSOC 20%), 30 x 20min intervals
		tNight := tPeak.Add(5 * time.Hour)
		for i := range 30 {
			ts := tNight.Add(time.Duration(i*20) * time.Minute)
			tl = append(tl, planInterval{
				startTime: ts, endTime: ts.Add(20 * time.Minute), durationHours: 1.0 / 3.0,
				importRate: 0.2847, exportRate: 0.09, batteryExportRate: 0.09,
				loadKWH: 0.30, minSOC: 20.0,
			})
		}
		// 07:00-11:00 Morning Off-Peak ($0.2847, minSOC 20%), 12 x 20min intervals
		tMorn := tNight.Add(10 * time.Hour)
		for i := range 12 {
			ts := tMorn.Add(time.Duration(i*20) * time.Minute)
			tl = append(tl, planInterval{
				startTime: ts, endTime: ts.Add(20 * time.Minute), durationHours: 1.0 / 3.0,
				importRate: 0.2847, exportRate: 0.08, batteryExportRate: 0.08,
				loadKWH: 0.50, solarKWH: 0.20, minSOC: 20.0,
			})
		}
		blocks := buildTimelineBlocks(ctx, tl, nil, st, types.SystemStatus{}, nil)
		initSt := planState{
			time: tPeak, soc: 31.1, energyKWH: 42.0 * 0.311, capacityKWH: 42.0,
			maxChargeKW: 10.0, maxDischargeKW: 10.0,
		}
		post := postHorizonValuation{
			knownPostHorizonRate: 0.3206,
			postHorizonSlices:    []postHorizonLoadSlice{{loadKWH: 4.0, importRate: 0.3206}},
		}
		choices, _ := critiqueBlockPlan(ctx, blocks, tl, initSt, nil, post, st, types.SystemStatus{}, nil, 0, nil, nil)
		require.NotEmpty(t, choices)
		// Block 0 (16:00-21:00 On-Peak) must choose partial-Load Standby with a positive floor near 20%
		// (not pure Standby and not full Load which violates the 20% overnight step-up).
		assert.Equal(t, blockActionStandby, choices[0].actionType, "On-Peak block must select partial-Load Standby to respect the 20%% overnight step-up")
		assert.InDelta(t, 20.0, choices[0].targetSOC, 6.0, "On-Peak partial-Load Standby floor must target the ~20%% downstream reserve")
	})

	t.Run("PartialStandbyFloor_GeneratedForSunnyThenLoadAndNarrowStepUpBlocks", func(t *testing.T) {
		t.Parallel()

		st := types.Settings{
			GridChargeBatteries: true,
			GridExportSolar:     true,
			OptimizationProfile: "balanced",
			MinBatterySOC:       20.0,
		}
		// Case 1: Sunny-then-load On-Peak block (netSolarKWH >= 0) followed by 40% Off-Peak step-up.
		// Midday solar fills to 100%, then evening load would drain below 40% under full Load;
		// Pass 1 must still generate partial-Load Standby targeting 40% even though netSolarKWH >= 0.
		t0 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
		var tlSunny []planInterval
		for i := range 9 { // 12:00-15:00: +1.0 kWh net solar/interval (+9.0 kWh total)
			ts := t0.Add(time.Duration(i*20) * time.Minute)
			tlSunny = append(tlSunny, planInterval{
				startTime: ts, endTime: ts.Add(20 * time.Minute), durationHours: 1.0 / 3.0,
				importRate: 0.3162, exportRate: 0.05, loadKWH: 0.20, solarKWH: 1.20, minSOC: 20.0,
			})
		}
		for i := 9; i < 24; i++ { // 15:00-20:00: -0.57 kWh net load/interval (-8.55 kWh total -> netSolarKWH = +0.45 >= 0)
			ts := t0.Add(time.Duration(i*20) * time.Minute)
			tlSunny = append(tlSunny, planInterval{
				startTime: ts, endTime: ts.Add(20 * time.Minute), durationHours: 1.0 / 3.0,
				importRate: 0.3162, exportRate: 0.05, loadKWH: 0.57, minSOC: 20.0,
			})
		}
		for i := 24; i < 36; i++ { // 20:00-00:00 Off-Peak ($0.2862, minSOC 40%)
			ts := t0.Add(time.Duration(i*20) * time.Minute)
			tlSunny = append(tlSunny, planInterval{
				startTime: ts, endTime: ts.Add(20 * time.Minute), durationHours: 1.0 / 3.0,
				importRate: 0.2862, exportRate: 0.05, loadKWH: 0.30, minSOC: 40.0,
			})
		}
		blocksSunny := []timelineBlock{
			{
				startIdx: 0, endIdx: 23, durationHours: 8.0,
				minSOC: 20.0, minImportRate: 0.3162, maxImportRate: 0.3162, avgImportRate: 0.3162,
				maxExportRate: 0.05, netSolarKWH: 0.45, isHighestPrice: true,
			},
			{
				startIdx: 24, endIdx: 35, durationHours: 4.0,
				minSOC: 40.0, minImportRate: 0.2862, maxImportRate: 0.2862, avgImportRate: 0.2862,
				maxExportRate: 0.05, netSolarKWH: -3.60, isHighestPrice: false,
			},
		}
		initSunny := planState{time: t0, soc: 60.0, energyKWH: 0.60 * 13.6, capacityKWH: 13.6, maxChargeKW: 5.0, maxDischargeKW: 5.0}
		postSunny := postHorizonValuation{knownPostHorizonRate: 0.2862}
		choicesSunny, _ := critiqueBlockPlan(ctx, blocksSunny, tlSunny, initSunny, nil, postSunny, st, types.SystemStatus{}, nil, 0, nil, nil)
		require.NotEmpty(t, choicesSunny)
		assert.Equal(t, blockActionStandby, choicesSunny[0].actionType, "sunny-then-load On-Peak block must select partial-Load Standby to protect 40%% Off-Peak reserve")
		assert.InDelta(t, 40.0, choicesSunny[0].targetSOC, 1.0, "sunny-then-load On-Peak partial-Load Standby must target the 40%% step-up")

		// Case 2: Narrow cushion (minSOC=37%, startSOC=41.5% <= minSOC+5%) before 40% Off-Peak step-up.
		tNarrow := time.Date(2026, 12, 21, 18, 0, 0, 0, time.UTC)
		var tlNarrow []planInterval
		for i := range 6 {
			ts := tNarrow.Add(time.Duration(i*20) * time.Minute)
			tlNarrow = append(tlNarrow, planInterval{
				startTime: ts, endTime: ts.Add(20 * time.Minute), durationHours: 1.0 / 3.0,
				importRate: 0.3162, exportRate: 0.05, loadKWH: 0.15, minSOC: 37.0,
			})
		}
		for i := 6; i < 12; i++ {
			ts := tNarrow.Add(time.Duration(i*20) * time.Minute)
			tlNarrow = append(tlNarrow, planInterval{
				startTime: ts, endTime: ts.Add(20 * time.Minute), durationHours: 1.0 / 3.0,
				importRate: 0.2862, exportRate: 0.05, loadKWH: 0.30, minSOC: 40.0,
			})
		}
		blocksNarrow := buildTimelineBlocks(ctx, tlNarrow, nil, st, types.SystemStatus{}, nil)
		require.Len(t, blocksNarrow, 2)
		initNarrow := planState{time: tNarrow, soc: 41.5, energyKWH: 0.415 * 13.6, capacityKWH: 13.6, maxChargeKW: 5.0, maxDischargeKW: 5.0}
		choicesNarrow, _ := critiqueBlockPlan(ctx, blocksNarrow, tlNarrow, initNarrow, nil, postSunny, st, types.SystemStatus{}, nil, 0, nil, nil)
		require.NotEmpty(t, choicesNarrow)
		assert.Equal(t, blockActionStandby, choicesNarrow[0].actionType, "narrow cushion On-Peak block must select partial-Load Standby to protect 40%% Off-Peak reserve")
		assert.InDelta(t, 40.0, choicesNarrow[0].targetSOC, 1.0, "narrow cushion On-Peak partial-Load Standby must target the 40%% step-up")
	})

	t.Run("LowSOCSmallMorningDeficitTopUpBeforeSunnyDay", func(t *testing.T) {
		t.Parallel()
		// Regression test for low-SOC (~19.5%) short Super Off-Peak window ($0.1233) before an
		// expensive morning Off-Peak window ($0.4657) with a small deficit (~0.34 kWh), followed
		// by strong midday solar that fills the battery to 100% and exports at $0.0576.
		// Pass 1 must discover ChargeAny via a small relative target (+5%) instead of rejecting
		// static 50%/75%/100% targets due to overcharge export losses, and Pass 2 must refine
		// the target to ~22%-24% to cover the morning deficit cleanly.
		st := types.Settings{
			MinBatterySOC:       10.0,
			GridChargeBatteries: true,
			GridExportBatteries: false,
			GridExportSolar:     true,
			ManageTOUSchedules:  false,
			OptimizationProfile: "balanced",
		}
		t0 := time.Date(2026, 12, 23, 5, 43, 0, 0, time.UTC)
		var tl []planInterval
		// Block 0: 05:43-06:00 Super Off-Peak ($0.1233)
		tl = append(tl, planInterval{
			startTime: t0, endTime: t0.Add(17 * time.Minute), durationHours: 17.0 / 60.0,
			importRate: 0.1233, exportRate: 0.0861, loadKWH: 0.26, solarKWH: 0.0, minSOC: 10.0,
		})
		// Block 1: 06:00-10:00 Off-Peak ($0.4657) — 06:00-08:00 net deficit, 08:00-10:00 solar ramp
		b1Start := time.Date(2026, 12, 23, 6, 0, 0, 0, time.UTC)
		b1Loads := []float64{0.34, 0.33, 0.33, 0.36, 0.36, 0.36, 0.35, 0.35, 0.35, 0.33, 0.33, 0.33}
		b1Solar := []float64{0.00, 0.00, 0.00, 0.14, 0.14, 0.14, 0.58, 0.58, 0.58, 1.13, 1.13, 1.13}
		for i := range b1Loads {
			ts := b1Start.Add(time.Duration(i*20) * time.Minute)
			tl = append(tl, planInterval{
				startTime: ts, endTime: ts.Add(20 * time.Minute), durationHours: 1.0 / 3.0,
				importRate: 0.4657, exportRate: 0.0750, loadKWH: b1Loads[i], solarKWH: b1Solar[i], minSOC: 10.0,
			})
		}
		// Block 2: 10:00-14:00 Super Off-Peak ($0.1233) — strong solar fills battery to 100% and exports at $0.0576
		b2Start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
		for i := range 12 {
			ts := b2Start.Add(time.Duration(i*20) * time.Minute)
			tl = append(tl, planInterval{
				startTime: ts, endTime: ts.Add(20 * time.Minute), durationHours: 1.0 / 3.0,
				importRate: 0.1233, exportRate: 0.0576, loadKWH: 0.40, solarKWH: 1.72, minSOC: 10.0,
			})
		}
		// Block 3: 14:00-16:00 Off-Peak ($0.4657) — afternoon solar surplus
		b3Start := time.Date(2026, 12, 23, 14, 0, 0, 0, time.UTC)
		for i := range 6 {
			ts := b3Start.Add(time.Duration(i*20) * time.Minute)
			tl = append(tl, planInterval{
				startTime: ts, endTime: ts.Add(20 * time.Minute), durationHours: 1.0 / 3.0,
				importRate: 0.4657, exportRate: 0.0600, loadKWH: 0.36, solarKWH: 1.20, minSOC: 10.0,
			})
		}
		// Block 4: 16:00-21:00 On-Peak ($0.5238)
		b4Start := time.Date(2026, 12, 23, 16, 0, 0, 0, time.UTC)
		for i := range 15 {
			ts := b4Start.Add(time.Duration(i*20) * time.Minute)
			tl = append(tl, planInterval{
				startTime: ts, endTime: ts.Add(20 * time.Minute), durationHours: 1.0 / 3.0,
				importRate: 0.5238, exportRate: 0.0900, loadKWH: 0.42, solarKWH: 0.0, minSOC: 10.0,
			})
		}

		blocks := buildTimelineBlocks(ctx, tl, nil, st, types.SystemStatus{}, nil)
		require.GreaterOrEqual(t, len(blocks), 5)
		bm := BatteryModel{
			EffectiveCapacityKWH: 15.0,
			ChargeEff:            0.93,
			DischargeEff:         0.98,
			DischargeFixedKW:     0.05,
			Source:               "learned",
		}
		initSt := planState{
			time:           t0,
			soc:            19.5,
			energyKWH:      0.195 * 15.0,
			capacityKWH:    15.0,
			maxChargeKW:    8.0,
			maxDischargeKW: 8.0,
			batteryModel:   bm,
		}
		postH := postHorizonValuation{knownPostHorizonRate: 0.4657}
		choices, _ := critiqueBlockPlan(ctx, blocks, tl, initSt, nil, postH, st, types.SystemStatus{}, nil, 0, nil, nil)
		require.NotEmpty(t, choices)
		assert.Equal(t, blockActionCharge, choices[0].actionType, "Pass 1 must discover small morning deficit top-up instead of staying in Standby")

		_, refined := optimizeBlockTargets(ctx, choices, blocks, tl, initSt, nil, postH, st, types.SystemStatus{}, nil, 0, nil, nil)
		require.NotNil(t, refined)
		require.Len(t, refined.actions, len(tl))
		assert.Equal(t, types.BatteryModeChargeAny, refined.actions[0].batteryMode)
		assert.GreaterOrEqual(t, refined.actions[0].targetSOC, 21.0)
		assert.LessOrEqual(t, refined.actions[0].targetSOC, 24.5, "Pass 2 must refine targetSOC below Pass 1's 25%% candidate to just cover the morning deficit")
		assert.GreaterOrEqual(t, refined.states[1].soc, 21.0)
		assert.LessOrEqual(t, refined.states[1].soc, 24.5, "Refined step-0 ending SOC must avoid overcharging before midday solar")
		for i := 1; i <= 6; i++ {
			assert.Less(t, refined.metrics[i].gridImportKWH, 0.05, "morning $0.4657 interval %d should not import significantly after top-up (endSOC=%.1f%%)", i, refined.states[i+1].soc)
		}
	})

	t.Run("OvernightCharge_AllowsDownstreamSolarStepUpRecoveryAfterMorningDrain", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 26, 4, 20, 0, 0, time.UTC)
		var tl []planInterval
		add := func(startMin, count int, imp, exp, loadKWH, solarKWH, minSOC float64) {
			for i := range count {
				s := t0.Add(time.Duration(startMin+i*20) * time.Minute)
				tl = append(tl, planInterval{
					startTime:         s,
					endTime:           s.Add(20 * time.Minute),
					durationHours:     1.0 / 3.0,
					importRate:        imp,
					exportRate:        exp,
					batteryExportRate: exp,
					loadKWH:           loadKWH,
					solarKWH:          solarKWH,
					minSOC:            minSOC,
				})
			}
		}
		// 04:20-05:00 Super Off-Peak ($0.055, min 50%)
		add(0, 2, 0.0550, 0.0238, 2.0, 0.0, 50.0)
		// 05:00-07:00 Heavy cold-morning Off-Peak ($0.1048, min 20%) — drains battery to 20% even from 85%+
		add(40, 6, 0.1048, 0.0238, 4.0, 0.0, 20.0)
		// 07:00-11:00 Off-Peak ($0.1048, min 5%) — drains 20% -> 5%, then slight solar lift to ~6%
		add(160, 11, 0.1048, 0.0238, 2.0, 0.0, 5.0)
		add(380, 1, 0.1048, 0.0238, 1.65, 1.80, 5.0)
		// 11:00-13:00 Off-Peak ($0.1048, min 20%) — solar recovers 6% -> 14% -> 22% in 40m and fills battery
		add(400, 6, 0.1048, 0.0238, 1.1, 2.5, 20.0)

		st := types.Settings{
			GridChargeBatteries:                     true,
			GridExportBatteries:                     true,
			GridExportSolar:                         true,
			ManageTOUSchedules:                      true,
			MinBatterySOC:                           5.0,
			MinArbitrageDifferenceDollarsPerKWH:     0.02,
			MinBatteryExportDifferenceDollarsPerKWH: 0.02,
			OptimizationProfile:                     "balanced",
		}
		initSt := planState{
			time:           t0,
			soc:            53.3,
			energyKWH:      0.533 * 15.0,
			capacityKWH:    15.0,
			maxChargeKW:    8.0,
			maxDischargeKW: 10.0,
		}
		blocks := buildTimelineBlocks(ctx, tl, nil, st, types.SystemStatus{BatteryCapacityKWH: 15.0}, nil)
		require.Len(t, blocks, 4)

		choices, _ := critiqueBlockPlan(ctx, blocks, tl, initSt, nil, postHorizonValuation{knownPostHorizonRate: 0.1048}, st, types.SystemStatus{BatteryCapacityKWH: 15.0}, nil, 0, nil, nil)
		require.Len(t, choices, 4)
		assert.Equal(t, blockActionCharge, choices[0].actionType, "Overnight Super Off-Peak must continue charging above 50%% reserve when morning drain decouples the 11:00 AM solar-recovered step-up")
		assert.Equal(t, blockActionLoad, choices[2].actionType, "07:00-11:00 block must stay in Load (discharging 20%% -> 5%%) rather than being forced to Standby")
		assert.Equal(t, blockActionLoad, choices[3].actionType, "11:00-13:00 block must recover via solar in Load without forcing a grid charge")
	})

	t.Run("NEM1_MultiBlockNarrowSpread_StandbySeedAvoidsLoadLocalOptimum", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 26, 9, 40, 0, 0, time.UTC)
		var tl []planInterval
		add := func(startMin, count int, imp, exp, loadKWH, solarKWH float64) {
			for i := range count {
				s := t0.Add(time.Duration(startMin+i*20) * time.Minute)
				tl = append(tl, planInterval{
					startTime:         s,
					endTime:           s.Add(20 * time.Minute),
					durationHours:     1.0 / 3.0,
					importRate:        imp,
					exportRate:        exp,
					batteryExportRate: exp,
					loadKWH:           loadKWH,
					solarKWH:          solarKWH,
					minSOC:            15.0,
				})
			}
		}
		// 4+ block weekend 1:1 NEM horizon ($0.1556 Off-Peak / $0.1494 Super Off-Peak):
		// Block 0: 09:40-10:40 brief morning sun ($0.1556)
		add(0, 1, 0.1556, 0.1556, 0.49, 0.92)
		add(20, 2, 0.1556, 0.1556, 0.60, 0.23)
		// Block 1: 10:40-17:00 cloudy daytime ($0.1556)
		add(60, 19, 0.1556, 0.1556, 0.65, 0.20)
		// Block 2: 17:00-00:00 dark evening ($0.1556)
		add(440, 21, 0.1556, 0.1556, 0.75, 0.0)
		// Block 3: 00:00-05:00 dark overnight Super Off-Peak ($0.1494)
		add(860, 15, 0.1494, 0.1556, 0.50, 0.0)
		// Block 4: 05:00-09:00 next morning ($0.1556)
		add(1160, 12, 0.1556, 0.1556, 0.65, 0.25)
		// Block 5: 09:00-10:00 next day solar surplus ($0.1556)
		add(1400, 3, 0.1556, 0.1556, 0.65, 0.87)

		st := types.Settings{
			GridChargeBatteries: true,
			GridExportBatteries: false,
			GridExportSolar:     true,
			ManageTOUSchedules:  false,
			MinBatterySOC:       15.0,
			OptimizationProfile: "balanced",
		}
		postH := postHorizonValuation{
			knownPostHorizonRate:          0.1556,
			postHorizonSolarSurplusKWH:    4.0,
			postHorizonMinSolarExportRate: 0.1556,
			hasPostHorizonSolarSurplus:    true,
			postHorizonSlices:             []postHorizonLoadSlice{{loadKWH: 1.5, importRate: 0.1556}},
		}
		blocks := buildTimelineBlocks(ctx, tl, nil, st, types.SystemStatus{BatteryCapacityKWH: 27.0}, nil)
		require.GreaterOrEqual(t, len(blocks), 4, "scenario must split into 4+ blocks to exercise the Standby seed")

		// 1. At 71% SOC (well above 15% reserve), Standby seed must beat the all-Load local optimum.
		init71 := planState{
			time:           t0,
			soc:            71.3,
			energyKWH:      0.713 * 27.0,
			capacityKWH:    27.0,
			maxChargeKW:    5.0,
			maxDischargeKW: 5.0,
			batteryModel:   BatteryModel{EffectiveCapacityKWH: 27.0, ChargeEff: 0.949, DischargeEff: 0.929, DischargeFixedKW: 0.12},
		}
		choices71, path71 := critiqueBlockPlan(ctx, blocks, tl, init71, nil, postH, st, types.SystemStatus{BatteryCapacityKWH: 27.0, BatterySOC: 71.3}, nil, 0, nil, nil)
		require.NotNil(t, path71)
		for b := range choices71 {
			if blockHasNetLoadInterval(blocks[b], tl) {
				assert.Equal(t, blockActionStandby, choices71[b].actionType,
					"net-load block %d must hold in Standby instead of getting trapped in all-Load local optimum", b)
			}
		}

		// 2. At 15% SOC (already at reserve) on a dark/cloudy morning without initial solar lift,
		// standbySeed must keep blocks in Load (BatteryAtReserve) rather than flipping to Standby on tie noise.
		tlDark := make([]planInterval, len(tl))
		copy(tlDark, tl)
		tlDark[0].solarKWH = 0.0
		blocksDark := buildTimelineBlocks(ctx, tlDark, nil, st, types.SystemStatus{BatteryCapacityKWH: 27.0}, nil)
		init15 := init71
		init15.soc = 15.0
		init15.energyKWH = 0.15 * 27.0
		choices15, _ := critiqueBlockPlan(ctx, blocksDark, tlDark, init15, nil, postH, st, types.SystemStatus{BatteryCapacityKWH: 27.0, BatterySOC: 15.0}, nil, 0, nil, nil)
		assert.Equal(t, blockActionLoad, choices15[0].actionType,
			"Battery already at reserve on dark block must stay in Load rather than flipping to Standby on tie noise")

		// 3. Friday evening Peak ($0.2708) followed by 4 weekend Off-Peak blocks ($0.1556 / $0.1494):
		// Block 0 (On-Peak) must discharge in Load while all post-peak net-load blocks hold in Standby.
		var friTL []planInterval
		addFri := func(startMin, count int, imp, exp, loadKWH, solarKWH float64) {
			for i := range count {
				s := t0.Add(time.Duration(startMin+i*20) * time.Minute)
				friTL = append(friTL, planInterval{
					startTime:         s,
					endTime:           s.Add(20 * time.Minute),
					durationHours:     1.0 / 3.0,
					importRate:        imp,
					exportRate:        exp,
					batteryExportRate: exp,
					loadKWH:           loadKWH,
					solarKWH:          solarKWH,
					minSOC:            15.0,
				})
			}
		}
		// 17:00-20:00 Friday On-Peak ($0.2708)
		addFri(0, 9, 0.2708, 0.2708, 0.65, 0.0)
		// 20:00-00:00 Friday evening Off-Peak ($0.1556)
		addFri(180, 12, 0.1556, 0.2708, 0.70, 0.0)
		// 00:00-05:00 Saturday Super Off-Peak ($0.1494)
		addFri(420, 15, 0.1494, 0.2708, 0.50, 0.0)
		// 05:00-09:00 Saturday morning Off-Peak ($0.1556)
		addFri(720, 12, 0.1556, 0.2708, 0.65, 0.20)
		// 09:00-15:00 Saturday midday solar surplus ($0.1556)
		addFri(960, 18, 0.1556, 0.2708, 0.65, 1.05)

		friBlocks := buildTimelineBlocks(ctx, friTL, nil, st, types.SystemStatus{BatteryCapacityKWH: 27.0}, nil)
		require.GreaterOrEqual(t, len(friBlocks), 4)
		choicesFri, pathFri := critiqueBlockPlan(ctx, friBlocks, friTL, init71, nil, postH, st, types.SystemStatus{BatteryCapacityKWH: 27.0, BatterySOC: 71.3}, nil, 0, nil, nil)
		require.NotNil(t, pathFri)
		assert.Equal(t, blockActionLoad, choicesFri[0].actionType, "Friday On-Peak block must discharge in Load")
		for b := 1; b < len(choicesFri); b++ {
			if blockHasNetLoadInterval(friBlocks[b], friTL) {
				assert.Equal(t, blockActionStandby, choicesFri[b].actionType,
					"Post-peak weekend off-peak block %d must hold in Standby rather than getting trapped in Load", b)
			}
		}

		// 4. standbySeed reserve-recovery repair path: starting below a Step-0 elevated minSOC (30% vs 50%)
		// before stepping down to 15% on subsequent Standby blocks must recover reserve in Block 0 and hold Standby afterward.
		tlRec := make([]planInterval, len(tlDark))
		copy(tlRec, tlDark)
		for i := range 3 {
			tlRec[i].minSOC = 50.0
		}
		blocksRec := buildTimelineBlocks(ctx, tlRec, nil, st, types.SystemStatus{BatteryCapacityKWH: 27.0}, nil)
		init30 := init71
		init30.soc = 30.0
		init30.energyKWH = 0.30 * 27.0
		choicesRec, pathRec := critiqueBlockPlan(ctx, blocksRec, tlRec, init30, nil, postH, st, types.SystemStatus{BatteryCapacityKWH: 27.0, BatterySOC: 30.0}, nil, 0, nil, nil)
		require.NotNil(t, pathRec)
		assert.Equal(t, blockActionCharge, choicesRec[0].actionType, "Block 0 in reserve deficit must recover to 50% minSOC")
		assert.Equal(t, blockActionStandby, choicesRec[2].actionType, "Post-recovery dark off-peak block must hold in Standby")

		// 5. 3-tier post-peak weekend ($0.50 Peak -> $0.35 Fri Off-Peak -> $0.15 Sat Super Off-Peak -> $0.35 Sat Off-Peak):
		// Dropping !hasHigherPeakAhead ensures the cheaper $0.15 valley joins Standby instead of inverted Standby($0.35)->Load($0.15)->Standby($0.35).
		var threeTierTL []planInterval
		add3 := func(startMin, count int, imp, exp, loadKWH, solarKWH float64) {
			for i := range count {
				s := t0.Add(time.Duration(startMin+i*20) * time.Minute)
				threeTierTL = append(threeTierTL, planInterval{
					startTime:         s,
					endTime:           s.Add(20 * time.Minute),
					durationHours:     1.0 / 3.0,
					importRate:        imp,
					exportRate:        exp,
					batteryExportRate: exp,
					loadKWH:           loadKWH,
					solarKWH:          solarKWH,
					minSOC:            15.0,
				})
			}
		}
		add3(0, 6, 0.50, 0.49, 0.65, 0.0)     // Fri Peak ($0.50)
		add3(120, 12, 0.35, 0.34, 0.70, 0.0)  // Fri Off-Peak ($0.35)
		add3(360, 15, 0.15, 0.34, 0.55, 0.0)  // Sat Super Off-Peak ($0.15)
		add3(660, 12, 0.35, 0.34, 0.65, 0.20) // Sat Morning Off-Peak ($0.35)
		add3(900, 12, 0.35, 0.34, 0.65, 1.10) // Sat Midday Solar ($0.35)

		stNoGridChg := st
		stNoGridChg.GridChargeBatteries = false
		threeTierBlocks := buildTimelineBlocks(ctx, threeTierTL, nil, stNoGridChg, types.SystemStatus{BatteryCapacityKWH: 27.0}, nil)
		require.GreaterOrEqual(t, len(threeTierBlocks), 4)
		post3 := postHorizonValuation{
			knownPostHorizonRate:          0.35,
			postHorizonSolarSurplusKWH:    4.0,
			postHorizonMinSolarExportRate: 0.34,
			hasPostHorizonSolarSurplus:    true,
		}
		choices3, path3 := critiqueBlockPlan(ctx, threeTierBlocks, threeTierTL, init71, nil, post3, stNoGridChg, types.SystemStatus{BatteryCapacityKWH: 27.0, BatterySOC: 71.3}, nil, 0, nil, nil)
		require.NotNil(t, path3)
		assert.Equal(t, blockActionLoad, choices3[0].actionType, "Friday $0.50 Peak must discharge in Load")
		for b := 1; b < len(choices3); b++ {
			if blockHasNetLoadInterval(threeTierBlocks[b], threeTierTL) {
				assert.Equal(t, blockActionStandby, choices3[b].actionType,
					"3-tier post-peak block %d (including $0.15 valley) must hold in Standby", b)
			}
		}
	})

	t.Run("RecordSkeletonAndSameBlockSkeleton", func(t *testing.T) {
		t.Parallel()
		// sameBlockSkeleton ignores targetSOC on Charge/Export, distinguishes useSolarExportPrefix,
		// and distinguishes full Standby (targetSOC == 0) from partial-Load Standby (targetSOC > 0).
		assert.True(t, sameBlockSkeleton(
			[]blockActionChoice{{actionType: blockActionCharge, targetSOC: 100}, {actionType: blockActionExport, targetSOC: 20, useSolarExportPrefix: false}},
			[]blockActionChoice{{actionType: blockActionCharge, targetSOC: 50}, {actionType: blockActionExport, targetSOC: 60, useSolarExportPrefix: false}},
		))
		assert.False(t, sameBlockSkeleton(
			[]blockActionChoice{{actionType: blockActionExport, targetSOC: 20, useSolarExportPrefix: false}},
			[]blockActionChoice{{actionType: blockActionExport, targetSOC: 20, useSolarExportPrefix: true}},
		))
		assert.False(t, sameBlockSkeleton(
			[]blockActionChoice{{actionType: blockActionStandby, targetSOC: 0}},
			[]blockActionChoice{{actionType: blockActionStandby, targetSOC: 60}},
		))
		assert.True(t, sameBlockSkeleton(
			[]blockActionChoice{{actionType: blockActionStandby, targetSOC: 40}},
			[]blockActionChoice{{actionType: blockActionStandby, targetSOC: 60}},
		))

		scratch := newPlanSearchScratch(4, 2)
		// Empty, NaN, and Inf inputs must be ignored.
		scratch.recordSkeleton(nil, 1.0)
		scratch.recordSkeleton([]blockActionChoice{{actionType: blockActionLoad}}, math.NaN())
		scratch.recordSkeleton([]blockActionChoice{{actionType: blockActionLoad}}, math.Inf(1))
		assert.Empty(t, scratch.topSkeletons)

		// Record 6 distinct skeletons; only top pass2TopSkeletonCount (5) survive sorted ascending.
		s1 := []blockActionChoice{{actionType: blockActionLoad}, {actionType: blockActionLoad}}
		s2 := []blockActionChoice{{actionType: blockActionStandby}, {actionType: blockActionLoad}}
		s3 := []blockActionChoice{{actionType: blockActionStandby, targetSOC: 50}, {actionType: blockActionLoad}}
		s4 := []blockActionChoice{{actionType: blockActionCharge, targetSOC: 100}, {actionType: blockActionLoad}}
		s5 := []blockActionChoice{{actionType: blockActionExport, targetSOC: 20}, {actionType: blockActionLoad}}
		s6 := []blockActionChoice{{actionType: blockActionDirectSolarExport, targetSOC: 20}, {actionType: blockActionLoad}}
		scratch.recordSkeleton(s1, 3.0)
		scratch.recordSkeleton(s2, 2.0)
		scratch.recordSkeleton(s3, 4.0)
		scratch.recordSkeleton(s4, 1.5)
		scratch.recordSkeleton(s5, 1.0)
		scratch.recordSkeleton(s6, 2.5) // evicts s3 (4.0)

		// Verify copy isolation: mutating caller slice must not mutate stored skeleton.
		s5[0].actionType = blockActionLoad
		if assert.Len(t, scratch.topSkeletons, pass2TopSkeletonCount) {
			assert.InDelta(t, 1.0, scratch.topSkeletons[0].score, 1e-9)
			assert.Equal(t, blockActionExport, scratch.topSkeletons[0].choices[0].actionType)
			assert.InDelta(t, 1.5, scratch.topSkeletons[1].score, 1e-9)
			assert.InDelta(t, 2.0, scratch.topSkeletons[2].score, 1e-9)
			assert.InDelta(t, 2.5, scratch.topSkeletons[3].score, 1e-9)
			assert.InDelta(t, 3.0, scratch.topSkeletons[4].score, 1e-9)
		}

		// Updating an existing skeleton with a strictly better score re-sorts it to #0.
		scratch.recordSkeleton([]blockActionChoice{{actionType: blockActionCharge, targetSOC: 50}, {actionType: blockActionLoad}}, 0.5)
		if assert.Len(t, scratch.topSkeletons, pass2TopSkeletonCount) {
			assert.InDelta(t, 0.5, scratch.topSkeletons[0].score, 1e-9)
			assert.Equal(t, blockActionCharge, scratch.topSkeletons[0].choices[0].actionType)
			assert.InDelta(t, 50.0, scratch.topSkeletons[0].choices[0].targetSOC, 1e-9)
		}
	})
}

func TestOptimizeBlockTargets(t *testing.T) {
	t.Parallel()

	settings := types.Settings{
		GridChargeBatteries: true,
		GridExportBatteries: true,
		GridExportSolar:     true,
		ManageTOUSchedules:  true,
		OptimizationProfile: "balanced",
	}
	now := time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)
	timeline := make([]planInterval, 4)
	for i := range 4 {
		ti := now.Add(time.Duration(i*30) * time.Minute)
		rate := 0.05
		exp := 0.04
		if i >= 2 {
			rate = 0.50
			exp = 0.45
		}
		timeline[i] = planInterval{
			startTime:         ti,
			endTime:           ti.Add(30 * time.Minute),
			durationHours:     0.5,
			importRate:        rate,
			exportRate:        exp,
			batteryExportRate: exp,
			solarKWH:          0.0,
			loadKWH:           0.5,
			minSOC:            20.0,
		}
	}
	blocks := []timelineBlock{
		{startIdx: 0, endIdx: 1, minImportRate: 0.05, avgImportRate: 0.05, maxImportRate: 0.05, minSOC: 20.0, durationHours: 1.0, isLowestPrice: true},
		{startIdx: 2, endIdx: 3, minImportRate: 0.50, avgImportRate: 0.50, maxImportRate: 0.50, minExportRate: 0.45, maxExportRate: 0.45, minBatteryExportRate: 0.45, maxBatteryExportRate: 0.45, minSOC: 20.0, durationHours: 1.0, isHighestPrice: true},
	}
	state := planState{soc: 20.0, energyKWH: 13.5 * 0.20, capacityKWH: 13.5, time: now}
	choices := []blockActionChoice{
		{actionType: blockActionCharge, targetSOC: 100.0},
		{actionType: blockActionExport, targetSOC: 20.0},
	}

	ctx := context.Background()
	_, path := optimizeBlockTargets(ctx, choices, blocks, timeline, state, nil, postHorizonValuation{}, settings, types.SystemStatus{}, nil, 0, nil, nil)
	require.NotNil(t, path)
	require.Len(t, path.actions, 4)

	assert.Equal(t, types.BatteryModeChargeAny, path.actions[0].batteryMode)
	assert.Equal(t, types.BatteryModeExport, path.actions[3].batteryMode)

	t.Run("PicksMinimalTargetNeededForPeakLoadAvoidingOvercharge", func(t *testing.T) {
		t.Parallel()

		noExportSettings := types.Settings{
			GridChargeBatteries: true,
			GridExportBatteries: false,
			ManageTOUSchedules:  true,
			OptimizationProfile: "balanced",
			MinBatterySOC:       20.0,
		}
		// Block 0: off-peak $0.05/kWh, load 0.1 kWh.
		// Block 1: peak $0.40/kWh, load 1.0 kWh (only needs ~1.1 kWh from battery = ~28% SOC).
		// Overcharging to 100% (13.5 kWh) would waste grid charge energy and cycle wear.
		timelineLoad := make([]planInterval, 4)
		for i := range 4 {
			ti := now.Add(time.Duration(i*30) * time.Minute)
			rate := 0.05
			load := 0.1
			if i >= 2 {
				rate = 0.40
				load = 0.5
			}
			timelineLoad[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(30 * time.Minute),
				durationHours:     0.5,
				importRate:        rate,
				exportRate:        0.02,
				batteryExportRate: 0.02,
				solarKWH:          0.0,
				loadKWH:           load,
				minSOC:            20.0,
			}
		}
		blocksLoad := []timelineBlock{
			{startIdx: 0, endIdx: 1, minImportRate: 0.05, avgImportRate: 0.05, maxImportRate: 0.05, minSOC: 20.0, durationHours: 1.0, isLowestPrice: true},
			{startIdx: 2, endIdx: 3, minImportRate: 0.40, avgImportRate: 0.40, maxImportRate: 0.40, minSOC: 20.0, durationHours: 1.0, isHighestPrice: true},
		}
		choicesLoad := []blockActionChoice{
			{actionType: blockActionCharge, targetSOC: 100.0},
			{actionType: blockActionLoad, targetSOC: 20.0},
		}

		_, pathLoad := optimizeBlockTargets(ctx, choicesLoad, blocksLoad, timelineLoad, state, nil, postHorizonValuation{}, noExportSettings, types.SystemStatus{}, nil, 0, nil, nil)
		require.NotNil(t, pathLoad)
		maxSOC := 0.0
		for _, st := range pathLoad.states {
			if st.soc > maxSOC {
				maxSOC = st.soc
			}
		}
		assert.Less(t, maxSOC, 80.0, "Planner should optimize charge target to cover load without overcharging to 100%")
	})

	t.Run("PurePreHeatBlockFollowsContiguousChargeTargetOnTie", func(t *testing.T) {
		t.Parallel()
		// Block 0 (05:00-06:00, 1h, $0.1035) is a pure pre-heat block (preHeatRemainingHours = 1.0h).
		// Block 1 (06:00-08:00, 2h, $0.1269) charges to cover Block 2 peak (13:00-19:00, $0.2981).
		// Pass 2 must NOT shrink Block 0's targetSOC down to startSOC+2% (48%) on an exact score tie;
		// it must keep Block 0's targetSOC aligned with Block 1's optimized target (~60-70%).
		ctx := context.Background()
		t0 := time.Date(2026, 12, 24, 5, 0, 0, 0, time.UTC)
		hm := BatteryHeaterModel{Detected: true, HasHeater: true, TriggerTempC: 5.5, PeakPowerKW: 0.45, PreHeatStallHours: 1.0}
		coldInit := planState{
			soc:                   46.0,
			energyKWH:             30.0 * 0.46,
			capacityKWH:           30.0,
			maxChargeKW:           16.0,
			maxDischargeKW:        16.0,
			heaterModel:           hm,
			preHeatRemainingHours: 1.0,
			idleColdHours:         6.0,
			time:                  t0,
		}
		tl := []planInterval{
			{startTime: t0, endTime: t0.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1035, exportRate: 0.0671, batteryExportRate: 0.0671, loadKWH: 0.5, minSOC: 20.0, tempC: -2.0, hasTemp: true},
			{startTime: t0.Add(20 * time.Minute), endTime: t0.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1035, exportRate: 0.0671, batteryExportRate: 0.0671, loadKWH: 0.5, minSOC: 20.0, tempC: -2.0, hasTemp: true},
			{startTime: t0.Add(40 * time.Minute), endTime: t0.Add(60 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1035, exportRate: 0.0671, batteryExportRate: 0.0671, loadKWH: 0.5, minSOC: 20.0, tempC: -2.0, hasTemp: true},
			{startTime: t0.Add(60 * time.Minute), endTime: t0.Add(120 * time.Minute), durationHours: 1.0, importRate: 0.1269, exportRate: 0.0797, batteryExportRate: 0.0797, loadKWH: 1.0, minSOC: 20.0, tempC: -2.0, hasTemp: true},
			{startTime: t0.Add(120 * time.Minute), endTime: t0.Add(360 * time.Minute), durationHours: 4.0, importRate: 0.2981, exportRate: 0.1802, batteryExportRate: 0.1802, loadKWH: 12.0, minSOC: 20.0, tempC: 0.0, hasTemp: true},
		}
		blks := []timelineBlock{
			{startIdx: 0, endIdx: 2, minImportRate: 0.1035, avgImportRate: 0.1035, maxImportRate: 0.1035, minSOC: 20.0, durationHours: 1.0, isLowestPrice: true},
			{startIdx: 3, endIdx: 3, minImportRate: 0.1269, avgImportRate: 0.1269, maxImportRate: 0.1269, minSOC: 20.0, durationHours: 1.0},
			{startIdx: 4, endIdx: 4, minImportRate: 0.2981, avgImportRate: 0.2981, maxImportRate: 0.2981, minSOC: 20.0, durationHours: 4.0, isHighestPrice: true},
		}
		noExpSettings := settings
		noExpSettings.GridExportBatteries = false
		ch := []blockActionChoice{
			{actionType: blockActionCharge, targetSOC: 100.0},
			{actionType: blockActionCharge, targetSOC: 100.0},
			{actionType: blockActionLoad},
		}
		_, path := optimizeBlockTargets(ctx, ch, blks, tl, coldInit, nil, postHorizonValuation{}, noExpSettings, types.SystemStatus{}, nil, 0, nil, nil)
		require.NotNil(t, path)
		require.Len(t, path.actions, len(tl))
		assert.Equal(t, types.BatteryModeChargeAny, path.actions[0].batteryMode)
		assert.Equal(t, types.BatteryModeChargeAny, path.actions[3].batteryMode)
		assert.GreaterOrEqual(t, path.actions[0].targetSOC, path.actions[3].targetSOC-socTargetTolerancePct,
			"pure pre-heat Block 0 targetSOC (%.1f%%) must stay aligned with Block 1 targetSOC (%.1f%%)", path.actions[0].targetSOC, path.actions[3].targetSOC)
		assert.Greater(t, path.actions[0].targetSOC, 55.0, "pure pre-heat Block 0 must not shrink to startSOC+2%% on an exact tie")

		// Near-pure pre-heat Block 0 (preHeatRemainingHours = 54m in 60m block -> ~+0.8% SOC gain)
		// must also align up to Block 1's targetSOC instead of hitting a 0.5% cliff.
		nearPureInit := coldInit
		nearPureInit.preHeatRemainingHours = 54.0 / 60.0
		nearPureInit.maxChargeKW = 3.0
		_, pathNear := optimizeBlockTargets(ctx, ch, blks, tl, nearPureInit, nil, postHorizonValuation{}, noExpSettings, types.SystemStatus{}, nil, 0, nil, nil)
		require.NotNil(t, pathNear)
		require.Len(t, pathNear.actions, len(tl))
		assert.Equal(t, types.BatteryModeChargeAny, pathNear.actions[0].batteryMode)
		assert.Equal(t, types.BatteryModeChargeAny, pathNear.actions[3].batteryMode)
		assert.GreaterOrEqual(t, pathNear.actions[0].targetSOC, pathNear.actions[3].targetSOC-socTargetTolerancePct,
			"near-pure pre-heat Block 0 targetSOC (%.1f%%) must align with Block 1 targetSOC (%.1f%%)", pathNear.actions[0].targetSOC, pathNear.actions[3].targetSOC)
	})

	t.Run("CollapsedPreHeatBlockNotResurrectedByAlignment", func(t *testing.T) {
		t.Parallel()
		// Block 0 (05:00-06:00, $0.25 expensive, ambient thaw tempC=10°C >= TriggerTempC=5.5°C)
		// is passed in as blockActionCharge, which Pass 2 collapses to Standby (targetSOC <= startSOC).
		// Even though Standby reduces preHeatRemainingHours (via ambient thaw) while SOC stays flat,
		// post-loop alignment MUST NOT resurrect Block 0 as ChargeAny with Block 1's targetSOC.
		ctx := context.Background()
		t0 := time.Date(2026, 12, 24, 5, 0, 0, 0, time.UTC)
		hm := BatteryHeaterModel{Detected: true, HasHeater: true, TriggerTempC: 5.5, PeakPowerKW: 0.45, PreHeatStallHours: 1.0}
		coldInit := planState{
			soc:                   46.0,
			energyKWH:             30.0 * 0.46,
			capacityKWH:           30.0,
			maxChargeKW:           16.0,
			maxDischargeKW:        16.0,
			heaterModel:           hm,
			preHeatRemainingHours: 1.0,
			idleColdHours:         6.0,
			time:                  t0,
		}
		tl := []planInterval{
			{startTime: t0, endTime: t0.Add(30 * time.Minute), durationHours: 0.5, importRate: 0.25, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.5, minSOC: 20.0, tempC: 10.0, hasTemp: true},
			{startTime: t0.Add(30 * time.Minute), endTime: t0.Add(60 * time.Minute), durationHours: 0.5, importRate: 0.25, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 0.5, minSOC: 20.0, tempC: 10.0, hasTemp: true},
			{startTime: t0.Add(60 * time.Minute), endTime: t0.Add(180 * time.Minute), durationHours: 2.0, importRate: 0.08, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 1.0, minSOC: 20.0, tempC: 10.0, hasTemp: true},
			{startTime: t0.Add(180 * time.Minute), endTime: t0.Add(420 * time.Minute), durationHours: 4.0, importRate: 0.35, exportRate: 0.05, batteryExportRate: 0.05, loadKWH: 12.0, minSOC: 20.0, tempC: 10.0, hasTemp: true},
		}
		blks := []timelineBlock{
			{startIdx: 0, endIdx: 1, minImportRate: 0.25, avgImportRate: 0.25, maxImportRate: 0.25, minSOC: 20.0, durationHours: 1.0},
			{startIdx: 2, endIdx: 2, minImportRate: 0.08, avgImportRate: 0.08, maxImportRate: 0.08, minSOC: 20.0, durationHours: 2.0, isLowestPrice: true},
			{startIdx: 3, endIdx: 3, minImportRate: 0.35, avgImportRate: 0.35, maxImportRate: 0.35, minSOC: 20.0, durationHours: 4.0, isHighestPrice: true},
		}
		noExpSettings := settings
		noExpSettings.GridExportBatteries = false
		ch := []blockActionChoice{
			{actionType: blockActionCharge, targetSOC: 100.0},
			{actionType: blockActionCharge, targetSOC: 100.0},
			{actionType: blockActionLoad},
		}
		_, path := optimizeBlockTargets(ctx, ch, blks, tl, coldInit, nil, postHorizonValuation{}, noExpSettings, types.SystemStatus{}, nil, 0, nil, nil)
		require.NotNil(t, path)
		require.Len(t, path.actions, len(tl))
		assert.Equal(t, types.BatteryModeStandby, path.actions[0].batteryMode, "collapsed expensive Block 0 must stay Standby, not be resurrected by alignment")
		assert.Equal(t, types.BatteryModeStandby, path.actions[1].batteryMode, "collapsed expensive Block 0 must stay Standby")
		assert.Equal(t, types.BatteryModeChargeAny, path.actions[2].batteryMode, "cheap Block 1 must still charge")
	})

	t.Run("PreservesPostPeakReserveAfterMiddayCloudDipAndPartialAfternoonSolar", func(t *testing.T) {
		t.Parallel()

		// Scenario:
		// Block 0 (midday peak with cloud dip): import $0.35, export $0.30, minSOC 20%, solar 0 kWh, load 0.5 kWh.
		// Block 1 (late afternoon with partial solar recovery): import $0.15, export $0.05, minSOC 20%, solar 1.5 kWh, load 0.5 kWh (net +1.0 kWh solar).
		// Block 2 (post-peak evening with reserve step-up to 50%): import $0.15, export $0.05, minSOC 50%, solar 0 kWh, load 1.0 kWh, GridChargeBatteries = false.
		// Starting at 80% SOC (10.8 kWh of 13.5 kWh), exporting all the way down to 20% during the midday cloud dip
		// would leave the battery unable to reach the 50% post-peak reserve even after the +1.0 kWh afternoon solar recovery.
		// The solver must optimize the midday export floor so that Block 2 enters at >= 50% SOC and covers the expensive load.
		cloudDipSettings := types.Settings{
			GridChargeBatteries: false,
			GridExportBatteries: true,
			ManageTOUSchedules:  true,
			OptimizationProfile: "balanced",
			MinBatterySOC:       20.0,
		}
		timelineCloud := []planInterval{
			{
				startTime:         now,
				endTime:           now.Add(1 * time.Hour),
				durationHours:     1.0,
				importRate:        0.35,
				exportRate:        0.30,
				batteryExportRate: 0.30,
				solarKWH:          0.0,
				loadKWH:           0.5,
				minSOC:            20.0,
			},
			{
				startTime:         now.Add(1 * time.Hour),
				endTime:           now.Add(2 * time.Hour),
				durationHours:     1.0,
				importRate:        0.15,
				exportRate:        0.05,
				batteryExportRate: 0.05,
				solarKWH:          1.5,
				loadKWH:           0.5,
				minSOC:            20.0,
			},
			{
				startTime:         now.Add(2 * time.Hour),
				endTime:           now.Add(3 * time.Hour),
				durationHours:     1.0,
				importRate:        0.15,
				exportRate:        0.05,
				batteryExportRate: 0.05,
				solarKWH:          0.0,
				loadKWH:           1.0,
				minSOC:            50.0,
			},
		}
		blocksCloud := []timelineBlock{
			{startIdx: 0, endIdx: 0, minImportRate: 0.35, avgImportRate: 0.35, maxImportRate: 0.35, minExportRate: 0.30, maxExportRate: 0.30, minBatteryExportRate: 0.30, maxBatteryExportRate: 0.30, minSOC: 20.0, durationHours: 1.0, isHighestPrice: true},
			{startIdx: 1, endIdx: 1, minImportRate: 0.15, avgImportRate: 0.15, maxImportRate: 0.15, minExportRate: 0.05, maxExportRate: 0.05, minBatteryExportRate: 0.05, maxBatteryExportRate: 0.05, minSOC: 20.0, durationHours: 1.0},
			{startIdx: 2, endIdx: 2, minImportRate: 0.15, avgImportRate: 0.15, maxImportRate: 0.15, minExportRate: 0.05, maxExportRate: 0.05, minBatteryExportRate: 0.05, maxBatteryExportRate: 0.05, minSOC: 50.0, durationHours: 1.0},
		}
		startStateCloud := planState{soc: 80.0, energyKWH: 13.5 * 0.80, capacityKWH: 13.5, time: now}
		choicesCloud := []blockActionChoice{
			{actionType: blockActionExport, targetSOC: 50.0},
			{actionType: blockActionLoad, targetSOC: 20.0},
			{actionType: blockActionLoad, targetSOC: 50.0},
		}

		_, pathCloud := optimizeBlockTargets(ctx, choicesCloud, blocksCloud, timelineCloud, startStateCloud, nil, postHorizonValuation{}, cloudDipSettings, types.SystemStatus{}, nil, 0, nil, nil)
		require.NotNil(t, pathCloud)
		require.Len(t, pathCloud.states, 4)

		// Interval 2 starts at states[2] and has minSOC = 50.0%.
		assert.GreaterOrEqual(t, pathCloud.states[2].soc, 50.0-socTargetTolerancePct,
			"Solver must choose an export floor during midday cloud dip that still reaches the 50%% post-peak reserve after partial afternoon solar")
	})

	t.Run("OptimizesSecondExportBlockWhenChargeBlockAlsoPresent", func(t *testing.T) {
		t.Parallel()

		// When a plan has a Charge block (Block 0) AND two Export blocks (Block 1 and Block 2)
		// followed by a post-peak reserve step-up to 50% in Block 3, the 1D refinement loop must run
		// after the 2D (Block 0, Block 1) search so that Block 2's export floor is also raised from 20% to >= 50%.
		multiExportSettings := types.Settings{
			GridChargeBatteries: true,
			GridExportBatteries: true,
			ManageTOUSchedules:  true,
			OptimizationProfile: "balanced",
			MinBatterySOC:       20.0,
		}
		timelineMulti := []planInterval{
			{
				startTime:         now,
				endTime:           now.Add(2 * time.Hour),
				durationHours:     2.0,
				importRate:        0.05,
				exportRate:        0.02,
				batteryExportRate: 0.02,
				loadKWH:           0.2,
				minSOC:            20.0,
			},
			{
				startTime:         now.Add(2 * time.Hour),
				endTime:           now.Add(3 * time.Hour),
				durationHours:     1.0,
				importRate:        0.35,
				exportRate:        0.30,
				batteryExportRate: 0.30,
				loadKWH:           0.2,
				minSOC:            20.0,
			},
			{
				startTime:         now.Add(3 * time.Hour),
				endTime:           now.Add(4 * time.Hour),
				durationHours:     1.0,
				importRate:        0.45,
				exportRate:        0.40,
				batteryExportRate: 0.40,
				loadKWH:           0.2,
				minSOC:            20.0,
			},
			{
				startTime:         now.Add(4 * time.Hour),
				endTime:           now.Add(5 * time.Hour),
				durationHours:     1.0,
				importRate:        0.20,
				exportRate:        0.05,
				batteryExportRate: 0.05,
				loadKWH:           0.5,
				minSOC:            50.0,
			},
		}
		blocksMulti := []timelineBlock{
			{startIdx: 0, endIdx: 0, minImportRate: 0.05, avgImportRate: 0.05, maxImportRate: 0.05, minExportRate: 0.02, maxExportRate: 0.02, minBatteryExportRate: 0.02, maxBatteryExportRate: 0.02, minSOC: 20.0, durationHours: 2.0, isLowestPrice: true},
			{startIdx: 1, endIdx: 1, minImportRate: 0.35, avgImportRate: 0.35, maxImportRate: 0.35, minExportRate: 0.30, maxExportRate: 0.30, minBatteryExportRate: 0.30, maxBatteryExportRate: 0.30, minSOC: 20.0, durationHours: 1.0},
			{startIdx: 2, endIdx: 2, minImportRate: 0.45, avgImportRate: 0.45, maxImportRate: 0.45, minExportRate: 0.40, maxExportRate: 0.40, minBatteryExportRate: 0.40, maxBatteryExportRate: 0.40, minSOC: 20.0, durationHours: 1.0, isHighestPrice: true},
			{startIdx: 3, endIdx: 3, minImportRate: 0.20, avgImportRate: 0.20, maxImportRate: 0.20, minExportRate: 0.05, maxExportRate: 0.05, minBatteryExportRate: 0.05, maxBatteryExportRate: 0.05, minSOC: 50.0, durationHours: 1.0},
		}
		startStateMulti := planState{soc: 50.0, energyKWH: 13.5 * 0.50, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}
		choicesMulti := []blockActionChoice{
			{actionType: blockActionCharge, targetSOC: 100.0},
			{actionType: blockActionExport, targetSOC: 80.0},
			{actionType: blockActionExport, targetSOC: 20.0}, // Initial target 20% violates Block 3's 50% reserve unless 1D loop optimizes Block 2
			{actionType: blockActionLoad, targetSOC: 50.0},
		}

		_, pathMulti := optimizeBlockTargets(ctx, choicesMulti, blocksMulti, timelineMulti, startStateMulti, nil, postHorizonValuation{}, multiExportSettings, types.SystemStatus{}, nil, 0, nil, nil)
		require.NotNil(t, pathMulti)
		require.Len(t, pathMulti.states, 5)
		assert.GreaterOrEqual(t, pathMulti.states[3].soc, 50.0-socTargetTolerancePct,
			"Second Export block (Block 2) must be optimized by 1D search to preserve >= 50%% SOC for Block 3 even when a Charge block is also present")
	})

	t.Run("Step0ComparisonDebugLog_RespectsDefaultSolarMode", func(t *testing.T) {
		t.Parallel()

		// When GridExportSolar is false and step 0 has surplus solar with the battery already at 100% SOC,
		// the step-0 comparison debug log must set defaultSolarMode (SolarModeNoExport) on the trial candidates
		// so Load at step 0 matches the winning Load trajectory score rather than simulating illegal solar export.
		noSolarExportSettings := types.Settings{
			GridChargeBatteries: false,
			GridExportBatteries: false,
			GridExportSolar:     false,
			OptimizationProfile: "balanced",
			MinBatterySOC:       20.0,
		}
		timelineNoExport := []planInterval{
			{
				startTime:         now,
				endTime:           now.Add(1 * time.Hour),
				durationHours:     1.0,
				importRate:        0.20,
				exportRate:        0.30,
				batteryExportRate: 0.30,
				solarKWH:          5.0,
				loadKWH:           0.5,
				minSOC:            20.0,
			},
		}
		blocksNoExport := []timelineBlock{
			{startIdx: 0, endIdx: 0, minImportRate: 0.20, avgImportRate: 0.20, maxImportRate: 0.20, minExportRate: 0.30, maxExportRate: 0.30, minBatteryExportRate: 0.30, maxBatteryExportRate: 0.30, minSOC: 20.0, durationHours: 1.0},
		}
		fullState := planState{soc: 100.0, energyKWH: 13.5, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0, time: now}
		choicesNoExport := []blockActionChoice{
			{actionType: blockActionLoad},
		}

		var logBuf bytes.Buffer
		debugCtx := log.With(ctx, slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
		optChoices, optPath := optimizeBlockTargets(debugCtx, choicesNoExport, blocksNoExport, timelineNoExport, fullState, nil, postHorizonValuation{}, noSolarExportSettings, types.SystemStatus{}, nil, 0, nil, nil)
		finalizeOptimizedPlanPath(debugCtx, optChoices, optPath, blocksNoExport, timelineNoExport, fullState, nil, postHorizonValuation{}, noSolarExportSettings, types.SystemStatus{}, nil, 0, nil, nil)

		assert.Contains(t, logBuf.String(), "Load:$0.001(+$0.000)",
			"Step-0 Load comparison candidate must use SolarModeNoExport (curtailing solar, $0.001 holding cost) rather than zero-value SolarModeUnspec (exporting 4.5 kWh * $0.30 = -$1.349)")
	})

	t.Run("Fine2PercentTargetSOCStep_AvoidsSolarOverflowAndPeakOverExport", func(t *testing.T) {
		t.Parallel()

		// Scenario:
		// - Block 0 (morning cheap grid charge): $0.24/kWh import, $0.02/kWh export, 2.0h.
		// - Block 1 (afternoon tail solar before peak): $0.24/kWh import, $0.02/kWh export, 1.0h, net solar +0.35 kWh (~1.8% SOC on 18 kWh battery).
		// - Block 2 (peak export): $0.59/kWh import, $0.50/kWh export, 1.0h, load 0.2 kWh.
		// - Block 3 (late peak load-only): $0.59/kWh import, $0.08/kWh export, 1.0h, load 0.32 kWh (~1.9% SOC on 18 kWh battery).
		// With 2% target-SOC quantization (targetSOCStepPct = 2.0):
		// 1. Block 0 charges to 98% (not 100%) so Block 1's +0.35 kWh solar fills the battery to ~99.8% with 0.00 kWh spilled at $0.02/kWh.
		// 2. Block 2 exports down to 17% (minF=15% + 2% step, instead of 15% or 20% under 5% quantization) so Block 3's 0.32 kWh peak load is covered down to the 15% reserve with 0.00 kWh peak grid import.
		fineSettings := types.Settings{
			GridChargeBatteries: true,
			GridExportBatteries: true,
			GridExportSolar:     true,
			ManageTOUSchedules:  true,
			OptimizationProfile: "balanced",
			MinBatterySOC:       15.0,
		}
		timelineFine := []planInterval{
			{startTime: now, endTime: now.Add(2 * time.Hour), durationHours: 2.0, importRate: 0.24, exportRate: 0.02, batteryExportRate: 0.02, loadKWH: 0.2, solarKWH: 0.0, minSOC: 15.0},
			{startTime: now.Add(2 * time.Hour), endTime: now.Add(3 * time.Hour), durationHours: 1.0, importRate: 0.24, exportRate: 0.02, batteryExportRate: 0.02, loadKWH: 0.2, solarKWH: 0.55, minSOC: 15.0},
			{startTime: now.Add(3 * time.Hour), endTime: now.Add(4 * time.Hour), durationHours: 1.0, importRate: 0.59, exportRate: 0.50, batteryExportRate: 0.50, loadKWH: 0.2, solarKWH: 0.0, minSOC: 15.0},
			{startTime: now.Add(4 * time.Hour), endTime: now.Add(5 * time.Hour), durationHours: 1.0, importRate: 0.59, exportRate: 0.08, batteryExportRate: 0.08, loadKWH: 0.32, solarKWH: 0.0, minSOC: 15.0},
		}
		blocksFine := []timelineBlock{
			{startIdx: 0, endIdx: 0, minImportRate: 0.24, avgImportRate: 0.24, maxImportRate: 0.24, minExportRate: 0.02, maxExportRate: 0.02, minBatteryExportRate: 0.02, maxBatteryExportRate: 0.02, minSOC: 15.0, durationHours: 2.0, isLowestPrice: true},
			{startIdx: 1, endIdx: 1, minImportRate: 0.24, avgImportRate: 0.24, maxImportRate: 0.24, minExportRate: 0.02, maxExportRate: 0.02, minBatteryExportRate: 0.02, maxBatteryExportRate: 0.02, minSOC: 15.0, durationHours: 1.0, netSolarKWH: 0.35, isLowestPrice: true},
			{startIdx: 2, endIdx: 2, minImportRate: 0.59, avgImportRate: 0.59, maxImportRate: 0.59, minExportRate: 0.50, maxExportRate: 0.50, minBatteryExportRate: 0.50, maxBatteryExportRate: 0.50, minSOC: 15.0, durationHours: 1.0, isHighestPrice: true},
			{startIdx: 3, endIdx: 3, minImportRate: 0.59, avgImportRate: 0.59, maxImportRate: 0.59, minExportRate: 0.08, maxExportRate: 0.08, minBatteryExportRate: 0.08, maxBatteryExportRate: 0.08, minSOC: 15.0, durationHours: 1.0, isHighestPrice: true},
		}
		state18kWh := planState{soc: 50.0, energyKWH: 9.0, capacityKWH: 18.0, maxChargeKW: 15.0, maxDischargeKW: 18.0, time: now}
		choicesFine := []blockActionChoice{
			{actionType: blockActionCharge, targetSOC: 100.0},
			{actionType: blockActionLoad, targetSOC: 15.0},
			{actionType: blockActionExport, targetSOC: 15.0},
			{actionType: blockActionLoad, targetSOC: 15.0},
		}

		_, pathFine := optimizeBlockTargets(ctx, choicesFine, blocksFine, timelineFine, state18kWh, nil, postHorizonValuation{knownPostHorizonRate: 0.24}, fineSettings, types.SystemStatus{}, nil, 0, nil, nil)
		require.NotNil(t, pathFine)
		require.Len(t, pathFine.metrics, 4)
		assert.InDelta(t, 98.0, pathFine.actions[0].targetSOC, 0.1,
			"2%% step must allow charging to 98%% so +0.35 kWh afternoon solar is banked without overflow")
		assert.InDelta(t, 0.0, pathFine.metrics[1].gridExportKWH, 0.01,
			"No solar should overflow to the grid at $0.02/kWh in Block 1")
		assert.InDelta(t, 17.0, pathFine.actions[2].targetSOC, 0.1,
			"2%% step must allow exporting down to 17%% (15%% + 2%%) so Block 3's 0.32 kWh peak load is covered without importing at $0.59/kWh")
		assert.InDelta(t, 0.0, pathFine.metrics[3].gridImportKWH, 0.01,
			"Late peak Block 3 must have zero grid import")
	})

	t.Run("TwoPass1DRefinement_EliminatesSplitOvernightPreChargeAfterMorningSolarBlockRefinesTo98", func(t *testing.T) {
		t.Parallel()

		// Scenario:
		// - 30 kWh battery (16 kW max charge, 20 kW max discharge, 30% minSOC) starting at 42.1% SOC at 20:00.
		// - Block 0 (20:00-07:20, 34 intervals of 20m): Off-Peak ($0.20754/kWh import, $0.20254/kWh export), no solar.
		// - Block 1 (07:20-12:00, 14 intervals of 20m): Off-Peak ($0.20754/kWh import, $0.20254/kWh export) with morning solar:
		//     * 07:20-09:00: solar <= load
		//     * 09:00-10:00: solar 0.50 kWh, load 0.20 kWh (+0.30 kWh net solar/interval -> +2.8% SOC)
		//     * 10:00-11:00: solar 0.54 kWh, load 0.17 kWh (+0.37 kWh net solar/interval)
		//     * 11:00-12:00: solar 0.48 kWh, load 0.16 kWh (+0.32 kWh net solar/interval; 11:20-12:00 buffer adds +2.0% SOC)
		// - Block 2 (12:00-20:00, 24 intervals of 20m): On-Peak ($0.29984/kWh import, $0.29484/kWh export).
		//
		// In Pass 1 (critiqueBlockPlan), coarse targets {50%, 75%, 100%} cause {Block 0: Standby, Block 1: Charge(100)}
		// to grid-charge to 100% by 11:20 and spill the 11:20-12:00 solar, so Pass 1 adopts a split charge
		// {Block 0: Charge(75), Block 1: Charge(100), Block 2: Export(30)}.
		// In Pass 2 (optimizeBlockTargets):
		// - Pass 1 of the 1D loop lowers Block 0 to 60% (while Block 1 is still at 100%) and then lowers Block 1 from 100% to 98%.
		// - Pass 2 of the 1D loop re-evaluates Block 0 now that Block 1 is at 98%, dropping Block 0 to 30% (Standby, zero grid charge)
		//   so all grid charging occurs in a single contiguous 10:00-11:20 window in Block 1 before 11:20-12:00 solar tops up 98% -> 100%.
		splitSettings := types.Settings{
			GridChargeBatteries: true,
			GridExportBatteries: true,
			GridExportSolar:     true,
			ManageTOUSchedules:  true,
			OptimizationProfile: "balanced",
			MinBatterySOC:       30.0,
		}
		t2000 := time.Date(2026, 11, 8, 20, 0, 0, 0, time.UTC)
		timelineSplit := make([]planInterval, 72)
		for i := range 72 {
			ts := t2000.Add(time.Duration(i*20) * time.Minute)
			imp := 0.20754
			exp := 0.20254
			sol := 0.0
			load := 0.20
			switch {
			case i >= 34 && i < 36: // 07:20-08:00
				sol = 0.09
				load = 0.28
			case i >= 36 && i < 39: // 08:00-09:00
				sol = 0.23
				load = 0.23
			case i >= 39 && i < 42: // 09:00-10:00
				sol = 0.50
				load = 0.20
			case i >= 42 && i < 45: // 10:00-11:00
				sol = 0.54
				load = 0.17
			case i >= 45 && i < 48: // 11:00-12:00
				sol = 0.48
				load = 0.16
			case i >= 48: // 12:00-20:00 On-Peak
				imp = 0.29984
				exp = 0.29484
				load = 0.16
				if i < 57 { // 12:00-15:00
					sol = 0.35
				} else if i >= 60 { // 16:00-20:00
					load = 0.22
				}
			}
			timelineSplit[i] = planInterval{
				startTime:         ts,
				endTime:           ts.Add(20 * time.Minute),
				durationHours:     20.0 / 60.0,
				importRate:        imp,
				exportRate:        exp,
				batteryExportRate: exp,
				solarKWH:          sol,
				loadKWH:           load,
				minSOC:            30.0,
			}
		}

		status30kWh := types.SystemStatus{
			BatteryCapacityKWH:    30.0,
			BatterySOC:            42.1,
			MaxBatteryChargeKW:    16.0,
			MaxBatteryDischargeKW: 20.0,
			DCCoupled:             false,
		}
		initSplit := planState{
			time:           t2000,
			soc:            42.1,
			energyKWH:      30.0 * 0.421,
			capacityKWH:    30.0,
			maxChargeKW:    16.0,
			maxDischargeKW: 20.0,
		}
		blocksSplit := buildTimelineBlocks(ctx, timelineSplit, nil, splitSettings, status30kWh, nil)
		require.Len(t, blocksSplit, 3)

		postHorizonSplit := postHorizonValuation{knownPostHorizonRate: 0.20754}
		winningChoices, _ := critiqueBlockPlan(ctx, blocksSplit, timelineSplit, initSplit, nil, postHorizonSplit, splitSettings, status30kWh, nil, 0, nil, nil)
		require.Len(t, winningChoices, 3)
		assert.Equal(t, blockActionCharge, winningChoices[0].actionType, "Pass 1 initially adopts a split pre-charge in Block 0")
		assert.Equal(t, blockActionCharge, winningChoices[1].actionType, "Pass 1 schedules main pre-peak charge in Block 1")

		_, pathSplit := optimizeBlockTargets(ctx, winningChoices, blocksSplit, timelineSplit, initSplit, nil, postHorizonSplit, splitSettings, status30kWh, nil, 0, nil, nil)
		require.NotNil(t, pathSplit)
		require.Len(t, pathSplit.actions, 72)

		// Block 0 (intervals 0..33, 20:00-07:20) must have zero ChargeAny intervals after Pass 2's second 1D pass.
		for i := blocksSplit[0].startIdx; i <= blocksSplit[0].endIdx; i++ {
			assert.Equal(t, types.BatteryModeStandby, pathSplit.actions[i].batteryMode,
				"Block 0 interval %d (%s) must remain in Standby without an early 07:00 AM split charge",
				i, timelineSplit[i].startTime.Format("15:04"))
		}

		// Block 1 (intervals 34..47, 07:20-12:00) must grid-charge contiguously in 10:00-11:20 (intervals 42..45) to 98%
		// and let 11:20-12:00 solar (intervals 46..47) top up 98% -> 100% in Standby.
		for i := 42; i <= 45; i++ {
			assert.Equal(t, types.BatteryModeChargeAny, pathSplit.actions[i].batteryMode,
				"Interval %d (%s) should be part of the contiguous morning ChargeAny window",
				i, timelineSplit[i].startTime.Format("15:04"))
			assert.InDelta(t, 98.0, pathSplit.actions[i].targetSOC, 0.1)
		}
		assert.InDelta(t, 98.0, pathSplit.states[46].soc, 0.2, "Grid charging must stop at 98%% at 11:20")
		assert.InDelta(t, 100.0, pathSplit.states[48].soc, 0.2, "11:20-12:00 free solar must finish charging 98%% -> 100%%")
	})

	t.Run("StandbyFloorOptimization_DischargesExcessOffPeakBatteryAndHoldsExactPeakNeed", func(t *testing.T) {
		t.Parallel()

		// Simulate an evening Off-Peak -> morning solar Off-Peak -> afternoon On-Peak TOU horizon
		// with low Off-Peak solar export (Off-Peak $0.20754 import / $0.04 export, On-Peak $0.29984 import / $0.29484 export,
		// MinSOC = 30.0%, MinBatteryExportDifference = $0.10/kWh).
		// Starting at 41.7% SOC at 20:00:
		// - Block 0 (20:00-08:00, 36 intervals, dark Off-Peak): has enough overnight load to drain 41.7% -> 30.0%.
		// - Block 1 (08:00-12:00, 12 intervals, sunny Off-Peak): morning solar adds +9.3% SOC.
		// - Block 2 (12:00-20:00, 24 intervals, On-Peak): home load consumes -13.4% SOC (while sunny 12:00-17:00
		//   intervals run DirectSolarExport).
		// Because Off-Peak export ($0.04) is well below Off-Peak import * RTE ($0.187) and morning solar (+9.3%)
		// is 4.1% short of On-Peak load (-13.4%), Block 0 only needs to hold ~34.1% SOC in Standby overnight.
		// Optimizing Block 0's Standby floor SOC must discharge the excess 41.7% -> 34.1% in BatteryModeLoad
		// during the early evening, hold ~34.1% in Standby overnight, and finish On-Peak at 30.0% reserve rather
		// than holding all 41.7% overnight and stranding 37.6% SOC at the end of On-Peak.
		c := NewController()
		t2000 := time.Date(2026, 11, 8, 20, 0, 0, 0, time.UTC)
		timelineStandby := make([]planInterval, 72)
		for i := range 72 {
			ti := t2000.Add(time.Duration(i*20) * time.Minute)
			imp := 0.20754
			exp := 0.04
			var load float64
			solar := 0.0
			switch {
			case i < 36: // 20:00 - 08:00 Off-Peak
				load = 0.22
			case i < 39: // 08:00 - 09:00 Off-Peak (solar matches load)
				load = 0.23
				solar = 0.23
			case i < 48: // 09:00 - 12:00 Off-Peak (+9.3% net solar across 9 intervals)
				load = 0.18
				solar = 0.5068
			case i < 51: // 12:00 - 13:00 On-Peak
				imp = 0.29984
				exp = 0.29484
				load = 0.15
				solar = 0.44
			case i < 54: // 13:00 - 14:00 On-Peak
				imp = 0.29984
				exp = 0.29484
				load = 0.15
				solar = 0.27
			case i < 57: // 14:00 - 15:00 On-Peak
				imp = 0.29984
				exp = 0.29484
				load = 0.15
				solar = 0.14
			case i < 60: // 15:00 - 16:00 On-Peak
				imp = 0.29984
				exp = 0.29484
				load = 0.14
				solar = 0.08
			case i < 63: // 16:00 - 17:00 On-Peak
				imp = 0.29984
				exp = 0.29484
				load = 0.15
				solar = 0.01
			default: // 17:00 - 20:00 On-Peak (dark, ~0.175 kWh load/step)
				imp = 0.29984
				exp = 0.29484
				load = 0.175
				solar = 0.0
			}
			timelineStandby[i] = planInterval{
				startTime:         ti,
				endTime:           ti.Add(20 * time.Minute),
				durationHours:     1.0 / 3.0,
				importRate:        imp,
				exportRate:        exp,
				batteryExportRate: exp,
				loadKWH:           load,
				solarKWH:          solar,
				minSOC:            30.0,
				price: types.Price{
					TSStart:                       ti,
					TSEnd:                         ti.Add(20 * time.Minute),
					DollarsPerKWH:                 imp,
					SeparateGenerationCredit:      true,
					GenerationCreditDollarsPerKWH: exp,
				},
			}
		}

		standbySettings := settings
		standbySettings.MinBatterySOC = 30.0
		standbySettings.MinBatteryExportDifferenceDollarsPerKWH = 0.10
		standbyStatus := types.SystemStatus{
			Timestamp:             t2000,
			BatteryCapacityKWH:    30.0,
			BatterySOC:            41.7,
			MaxBatteryChargeKW:    10.0,
			MaxBatteryDischargeKW: 10.0,
		}
		initStandby := planState{
			soc:            41.7,
			energyKWH:      30.0 * 0.417,
			capacityKWH:    30.0,
			maxChargeKW:    10.0,
			maxDischargeKW: 10.0,
			time:           t2000,
		}

		postHorizonPrices := []types.Price{
			{
				TSStart:       t2000.Add(24 * time.Hour),
				TSEnd:         t2000.Add(28 * time.Hour),
				DollarsPerKWH: 0.20754,
			},
		}
		postHorizon := c.buildPostHorizonValuation(timelineStandby, postHorizonPrices, standbySettings, standbyStatus, nil)
		pathStandby := c.searchOptimalPlanBlocks(ctx, timelineStandby, initStandby, nil, postHorizon, standbySettings, standbyStatus, nil, nil)
		require.NotNil(t, pathStandby)
		require.Len(t, pathStandby.actions, 72)

		// Step 0 (20:00) must discharge excess battery in BatteryModeLoad rather than sitting in Standby at 41.7%.
		assert.Equal(t, types.BatteryModeLoad, pathStandby.actions[0].batteryMode,
			"Step 0 must discharge excess battery in BatteryModeLoad down to the Standby floor")
		// Overnight tail of Block 0 (before 08:00 AM, index 35) must hold in BatteryModeStandby around ~34% SOC.
		assert.Equal(t, types.BatteryModeStandby, pathStandby.actions[35].batteryMode,
			"Late overnight intervals in Block 0 must hold in BatteryModeStandby to save energy for On-Peak")
		assert.InDelta(t, 34.0, pathStandby.states[36].soc, 1.0,
			"Battery must enter 08:00 AM around ~34%% SOC rather than holding all 41.7%% overnight")
		// End of On-Peak (20:00, index 72) must land right at the 30.0% reserve floor without stranding ~37.6% SOC.
		assert.InDelta(t, 30.0, pathStandby.states[72].soc, 1.0,
			"Battery must finish On-Peak at ~30.0%% reserve floor with no stranded excess")

		// Rolling-horizon check at 21:20 (after 4 intervals of Load have drained SOC from 41.7% down to 38.6%,
		// which sits inside the (30%, 40%] coarse grid bin): optimizeBlockTargets must still find the ~34.0%
		// Standby floor rather than saturating at >=40% and reverting Step 0 to Standby prematurely.
		t2120 := t2000.Add(80 * time.Minute)
		timeline2120 := timelineStandby[4:]
		status2120 := standbyStatus
		status2120.Timestamp = t2120
		status2120.BatterySOC = 38.6
		init2120 := initStandby
		init2120.time = t2120
		init2120.soc = 38.6
		init2120.energyKWH = 30.0 * 0.386
		path2120 := c.searchOptimalPlanBlocks(ctx, timeline2120, init2120, nil, postHorizon, standbySettings, status2120, nil, nil)
		require.NotNil(t, path2120)
		require.Len(t, path2120.actions, 68)
		assert.Equal(t, types.BatteryModeLoad, path2120.actions[0].batteryMode,
			"At 21:20 (38.6%% SOC), Step 0 must continue discharging in BatteryModeLoad toward ~34.1%% floor")
		assert.Equal(t, types.BatteryModeStandby, path2120.actions[31].batteryMode,
			"Late overnight intervals before 08:00 AM must hold in BatteryModeStandby")
		assert.InDelta(t, 34.0, path2120.states[32].soc, 1.0,
			"Battery must enter 08:00 AM around ~34%% SOC from the 21:20 rolling poll")
		assert.InDelta(t, 30.0, path2120.states[68].soc, 1.0,
			"Battery must finish On-Peak at ~30.0%% reserve floor from the 21:20 rolling poll")
	})

	t.Run("BuyAllSellAll_DoesNotShedStandbySOCToMakeRoomForSolar", func(t *testing.T) {
		t.Parallel()
		vosPrice := types.Price{
			DollarsPerKWH:                        0.1168,
			GenerationCreditDollarsPerKWH:        0.1289,
			SeparateGenerationCredit:             true,
			BatteryGenerationCreditDollarsPerKWH: 0.00,
			SeparateBatteryGenerationCredit:      true,
			BuyAllSellAll:                        true,
		}
		tl := []planInterval{
			// Dark block 0 (3h, 1 kWh/h load) followed by sunny block 1 (3h, 4 kWh/h solar, 1 kWh/h load)
			{startTime: now, endTime: now.Add(3 * time.Hour), durationHours: 3.0, price: vosPrice, importRate: 0.1168, exportRate: 0.1289, batteryExportRate: 0.0, loadKWH: 3.0, solarKWH: 0.0, minSOC: 20.0},
			{startTime: now.Add(3 * time.Hour), endTime: now.Add(6 * time.Hour), durationHours: 3.0, price: vosPrice, importRate: 0.1168, exportRate: 0.1289, batteryExportRate: 0.0, loadKWH: 3.0, solarKWH: 12.0, minSOC: 20.0},
		}
		blks := []timelineBlock{
			{startIdx: 0, endIdx: 0, durationHours: 3.0, minSOC: 20.0, minImportRate: 0.1168, avgImportRate: 0.1168, maxImportRate: 0.1168, minExportRate: 0.1289, maxExportRate: 0.1289, buyAllSellAll: true, isLowestPrice: true, netSolarKWH: -3.0},
			{startIdx: 1, endIdx: 1, durationHours: 3.0, minSOC: 20.0, minImportRate: 0.1168, avgImportRate: 0.1168, maxImportRate: 0.1168, minExportRate: 0.1289, maxExportRate: 0.1289, buyAllSellAll: true, isLowestPrice: true, netSolarKWH: 9.0},
		}
		init60 := planState{time: now, soc: 60.0, energyKWH: 8.1, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0}
		vosCfg := types.Settings{MinBatterySOC: 20.0, GridExportSolar: true}
		postH := postHorizonValuation{knownPostHorizonRate: 0.1168}

		choices := []blockActionChoice{
			{actionType: blockActionStandby, targetSOC: 0},
			{actionType: blockActionStandby, targetSOC: 0},
		}
		_, path := optimizeBlockTargets(ctx, choices, blks, tl, init60, nil, postH, vosCfg, types.SystemStatus{}, nil, 0, nil, nil)
		require.NotNil(t, path)
		assert.Equal(t, types.BatteryModeStandby, path.actions[0].batteryMode,
			"Pass 2 optimizeBlockTargets must not shed Standby SOC into Load to make room for solar on BuyAllSellAll")
		assert.InDelta(t, 60.0, path.states[1].soc, 0.01)
	})

	t.Run("NEM2_DoesNotShedStandbySOCToMakeRoomForSolar", func(t *testing.T) {
		t.Parallel()
		nem2Price := types.Price{
			DollarsPerKWH:                 0.22558,
			SeparateGenerationCredit:      true,
			GenerationCreditDollarsPerKWH: 0.21328,
		}
		tl := []planInterval{
			// Dark Off-Peak block 0 (3h, 1 kWh/h load) followed by sunny Off-Peak block 1 (3h, 4 kWh/h solar, 1 kWh/h load)
			{startTime: now, endTime: now.Add(3 * time.Hour), durationHours: 3.0, price: nem2Price, importRate: 0.22558, exportRate: 0.21328, batteryExportRate: 0.21328, loadKWH: 3.0, solarKWH: 0.0, minSOC: 20.0},
			{startTime: now.Add(3 * time.Hour), endTime: now.Add(6 * time.Hour), durationHours: 3.0, price: nem2Price, importRate: 0.22558, exportRate: 0.21328, batteryExportRate: 0.21328, loadKWH: 3.0, solarKWH: 12.0, minSOC: 20.0},
		}
		blks := []timelineBlock{
			{startIdx: 0, endIdx: 0, durationHours: 3.0, minSOC: 20.0, minImportRate: 0.22558, avgImportRate: 0.22558, maxImportRate: 0.22558, minExportRate: 0.21328, maxExportRate: 0.21328, isLowestPrice: true, netSolarKWH: -3.0},
			{startIdx: 1, endIdx: 1, durationHours: 3.0, minSOC: 20.0, minImportRate: 0.22558, avgImportRate: 0.22558, maxImportRate: 0.22558, minExportRate: 0.21328, maxExportRate: 0.21328, isLowestPrice: true, netSolarKWH: 9.0},
		}
		init60 := planState{time: now, soc: 60.0, energyKWH: 8.1, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0}
		nem2Cfg := types.Settings{MinBatterySOC: 20.0, GridExportSolar: true}
		postH := postHorizonValuation{knownPostHorizonRate: 0.22558}

		choices := []blockActionChoice{
			{actionType: blockActionStandby, targetSOC: 0},
			{actionType: blockActionStandby, targetSOC: 0},
		}
		_, path := optimizeBlockTargets(ctx, choices, blks, tl, init60, nil, postH, nem2Cfg, types.SystemStatus{}, nil, 0, nil, nil)
		require.NotNil(t, path)
		assert.Equal(t, types.BatteryModeStandby, path.actions[0].batteryMode,
			"Pass 2 optimizeBlockTargets must not shed Standby SOC into Load to make room for solar on NEM 2.0")
		assert.InDelta(t, 60.0, path.states[1].soc, 0.01)

		// 3-tier TOU NEM 2.0 (Mid-Peak $0.30 -> On-Peak $0.55 -> dark Super Off-Peak $0.15):
		// Starting at 100% SOC in Mid-Peak (not lowest-price), partial-Load Standby must STILL be allowed
		// so excess SOC discharges during $0.30 Mid-Peak down to exact $0.55 On-Peak need rather than
		// being stranded into $0.15 Super Off-Peak.
		c3 := NewController()
		t06 := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
		var tl3 []planInterval
		for i := range 48 { // 16 hours in 20-min steps (06:00-22:00)
			ti := t06.Add(time.Duration(i*20) * time.Minute)
			h := ti.Hour()
			imp, exp, load, sol := 0.30, 0.29, 0.60, 0.0
			if h == 12 { // brief midday solar surplus at $0.29 export (> $0.30 * 0.90 = $0.27)
				sol = 0.75
			}
			if h >= 16 && h < 21 {
				imp, exp, load, sol = 0.55, 0.54, 0.50, 0.0
			} else if h >= 21 {
				imp, exp, load, sol = 0.15, 0.14, 0.30, 0.0
			}
			tl3 = append(tl3, planInterval{
				startTime:         ti,
				endTime:           ti.Add(20 * time.Minute),
				durationHours:     1.0 / 3.0,
				importRate:        imp,
				exportRate:        exp,
				batteryExportRate: exp,
				loadKWH:           load,
				solarKWH:          sol,
				minSOC:            20.0,
				price: types.Price{
					TSStart:                       ti,
					TSEnd:                         ti.Add(20 * time.Minute),
					DollarsPerKWH:                 imp,
					SeparateGenerationCredit:      true,
					GenerationCreditDollarsPerKWH: exp,
				},
			})
		}
		init100 := planState{time: t06, soc: 100.0, energyKWH: 15.0, capacityKWH: 15.0, maxChargeKW: 5.0, maxDischargeKW: 5.0}
		st100 := types.SystemStatus{Timestamp: t06, BatteryCapacityKWH: 15.0, BatterySOC: 100.0, MaxBatteryChargeKW: 5.0, MaxBatteryDischargeKW: 5.0}
		postSuperOff := postHorizonValuation{knownPostHorizonRate: 0.15}
		path3 := c3.searchOptimalPlanBlocks(ctx, tl3, init100, nil, postSuperOff, nem2Cfg, st100, nil, nil)
		require.NotNil(t, path3)
		hasMidPeakLoad, hasMidPeakStandby := false, false
		for idx := range 30 {
			if path3.actions[idx].batteryMode == types.BatteryModeLoad {
				hasMidPeakLoad = true
			}
			if path3.actions[idx].batteryMode == types.BatteryModeStandby {
				hasMidPeakStandby = true
			}
		}
		assert.True(t, hasMidPeakLoad,
			"3-tier NEM 2.0 Mid-Peak at 100%% SOC must discharge excess SOC during Mid-Peak rather than stranding into $0.15 Super Off-Peak")
		assert.True(t, hasMidPeakStandby,
			"3-tier NEM 2.0 Mid-Peak must hold enough SOC in Standby to protect 16:00-21:00 On-Peak")
		assert.LessOrEqual(t, path3.states[45].soc, 25.0,
			"Battery must finish On-Peak near 20%% reserve rather than stranding excess SOC into $0.15 Super Off-Peak")
		for idx := 30; idx < 45; idx++ {
			assert.InDelta(t, 0.0, path3.metrics[idx].gridImportKWH, 0.01,
				"On-Peak interval %d must have zero grid import", idx)
		}
	})

	t.Run("ChargeAndPartialStandby_PrePeakOffPeakExceedsFullCapacity", func(t *testing.T) {
		t.Parallel()
		c := NewController()

		// 3-tier TOU tariff where Super Off-Peak ($0.055) -> Off-Peak ($0.1048) arbitrage is profitable,
		// but the 2h Off-Peak block (05:00-07:00, ~66% SOC load) + 2h On-Peak block (07:00-09:00, ~24% SOC load)
		// + post-peak 20% Off-Peak reserve floor exceeds 100% battery capacity (~110% > 100%).
		// The solver must NOT fall back to charging only ~44% and holding the entire 05:00-07:00 block in Standby;
		// instead it must pair Charge(~98-100%) in Super Off-Peak with partial-Load Standby in 05:00-07:00
		// (discharging down to ~44%, then holding Standby until 07:00 On-Peak).
		t0 := time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)
		var tl []planInterval
		addIntervals := func(startHr, count int, imp, exp, loadKWH, solarKWH, minSOC float64) {
			base := t0.Add(time.Duration(startHr) * time.Hour)
			for i := range count {
				s := base.Add(time.Duration(i*20) * time.Minute)
				tl = append(tl, planInterval{
					startTime:         s,
					endTime:           s.Add(20 * time.Minute),
					durationHours:     20.0 / 60.0,
					importRate:        imp,
					exportRate:        exp,
					batteryExportRate: exp,
					loadKWH:           loadKWH,
					solarKWH:          solarKWH,
					minSOC:            minSOC,
				})
			}
		}
		// 00:00-05:00 Super Off-Peak (15 intervals, minSOC 40%)
		addIntervals(0, 15, 0.0550, 0.0238, 0.70, 0.0, 40.0)
		// 05:00-07:00 Off-Peak (6 intervals, minSOC 20%, 1.60 kWh/20m = 9.6 kWh ~ 67% SOC on 15 kWh battery)
		addIntervals(5, 6, 0.1048, 0.0238, 1.60, 0.0, 20.0)
		// 07:00-09:00 On-Peak (6 intervals, minSOC 5%, 0.60 kWh/20m = 3.6 kWh ~ 25% SOC)
		addIntervals(7, 6, 0.3144, 0.0940, 0.60, 0.0, 5.0)
		// 09:00-12:00 Post-Peak Off-Peak (9 intervals, minSOC 20%, sunny refill)
		addIntervals(9, 9, 0.1048, 0.0238, 0.60, 2.00, 20.0)

		sett := types.Settings{
			GridChargeBatteries:                 true,
			GridExportBatteries:                 false,
			GridExportSolar:                     true,
			MinBatterySOC:                       5.0,
			MinArbitrageDifferenceDollarsPerKWH: 0.02,
			OptimizationProfile:                 "balanced",
			ManageTOUSchedules:                  true,
		}
		status := types.SystemStatus{
			Timestamp:             t0,
			BatterySOC:            45.0,
			BatteryCapacityKWH:    15.0,
			MaxBatteryChargeKW:    8.0,
			MaxBatteryDischargeKW: 10.0,
		}
		initSt := planState{
			time:           t0,
			soc:            45.0,
			energyKWH:      15.0 * 0.45,
			capacityKWH:    15.0,
			maxChargeKW:    8.0,
			maxDischargeKW: 10.0,
		}
		postH := postHorizonValuation{knownPostHorizonRate: 0.1048}

		path := c.searchOptimalPlanBlocks(ctx, tl, initSt, nil, postH, sett, status, nil, nil)
		require.NotNil(t, path)
		require.Len(t, path.actions, len(tl))

		// Must charge nearly full during Super Off-Peak (00:00-05:00) so battery enters 05:00 at >= 95% SOC.
		assert.GreaterOrEqual(t, path.states[15].soc, 95.0,
			"Must charge nearly full during Super Off-Peak to cover as much of 05:00-07:00 Off-Peak as possible")
		// Must discharge in BatteryModeLoad at the start of 05:00-07:00 Off-Peak and switch to Standby before 07:00.
		assert.Equal(t, types.BatteryModeLoad, path.actions[15].batteryMode,
			"05:00 Off-Peak start must discharge in BatteryModeLoad")
		assert.Equal(t, types.BatteryModeStandby, path.actions[20].batteryMode,
			"06:40 Off-Peak tail must hold in Standby to preserve energy for 07:00-09:00 On-Peak")
		// Must preserve enough SOC at 07:00 to cover On-Peak without grid import and meet the 20% 09:00 reserve.
		assert.GreaterOrEqual(t, path.states[21].soc, 40.0,
			"Must enter 07:00 On-Peak with enough SOC to cover peak load")
		for idx := 21; idx < 27; idx++ {
			assert.InDelta(t, 0.0, path.metrics[idx].gridImportKWH, 0.01,
				"On-Peak interval %d must have zero grid import", idx)
		}
		assert.GreaterOrEqual(t, path.states[28].soc, 20.0,
			"Must meet the 20%% Off-Peak reserve floor once 09:00 solar starts")

		// Cloudy-day 05:00 rolling poll (zero solar anywhere in the horizon, starting at 98% SOC):
		// Single-block partial-Load Standby must still discharge early 05:00-07:00 intervals and hold the tail.
		tlCloudy := make([]planInterval, len(tl)-15)
		copy(tlCloudy, tl[15:])
		for i := range tlCloudy {
			tlCloudy[i].solarKWH = 0.0
		}
		status05 := status
		status05.Timestamp = tlCloudy[0].startTime
		status05.BatterySOC = 98.0
		init05 := initSt
		init05.time = tlCloudy[0].startTime
		init05.soc = 98.0
		init05.energyKWH = 15.0 * 0.98

		pathCloudy := c.searchOptimalPlanBlocks(ctx, tlCloudy, init05, nil, postH, sett, status05, nil, nil)
		require.NotNil(t, pathCloudy)
		require.Len(t, pathCloudy.actions, len(tlCloudy))
		assert.Equal(t, types.BatteryModeLoad, pathCloudy.actions[0].batteryMode,
			"Cloudy 05:00 poll at 98%% SOC must discharge early Off-Peak intervals in BatteryModeLoad")
		assert.Equal(t, types.BatteryModeStandby, pathCloudy.actions[5].batteryMode,
			"Cloudy 05:00 poll must hold late 06:40 Off-Peak interval in Standby to protect On-Peak")
		assert.GreaterOrEqual(t, pathCloudy.states[6].soc, 40.0,
			"Cloudy 05:00 poll must preserve enough SOC entering 07:00 On-Peak")
		for idx := 6; idx < 12; idx++ {
			assert.InDelta(t, 0.0, pathCloudy.metrics[idx].gridImportKWH, 0.01,
				"Cloudy On-Peak interval %d must have zero grid import", idx)
		}
	})

	t.Run("StandbyAndPartialStandby_NearlyFullSuperOffPeakPreservesForPricierOffPeak", func(t *testing.T) {
		t.Parallel()
		c := NewController()

		// 3-tier TOU tariff starting at 00:43 in Super Off-Peak ($0.0550) at 98.1% SOC with lastAction=Standby
		// (so blockActionCharge is disallowed in Block 0 because SOC >= almostFullSOC and not continuing charge).
		// Block 1 (05:00-07:00 Off-Peak, $0.1048) has large 20-min loads (2.63 kWh) that exceed full capacity when
		// combined with Block 2 (07:00-09:00 On-Peak, $0.3144), and afternoon solar refills to 100% at $0.0238 export.
		// Pass 1 must pair full Standby in Block 0 with partial-Load Standby in Block 1 (rather than trapping in
		// partial-Load Standby in Block 0 + full Standby in Block 1).
		t0 := time.Date(2026, 12, 28, 0, 43, 0, 0, time.UTC)
		var tl []planInterval
		// Truncated 17-min opening step [00] 00:43-01:00 (0.83 kWh ~ 5.8% SOC)
		tl = append(tl, planInterval{
			startTime:         t0,
			endTime:           time.Date(2026, 12, 28, 1, 0, 0, 0, time.UTC),
			durationHours:     17.0 / 60.0,
			importRate:        0.0550,
			exportRate:        0.0238,
			batteryExportRate: 0.0238,
			loadKWH:           0.83,
			solarKWH:          0.0,
			minSOC:            40.0,
		})
		addIntervals := func(startHr, count int, imp, exp, loadKWH, solarKWH, minSOC float64) {
			base := time.Date(2026, 12, 28, startHr, 0, 0, 0, time.UTC)
			for i := range count {
				s := base.Add(time.Duration(i*20) * time.Minute)
				tl = append(tl, planInterval{
					startTime:         s,
					endTime:           s.Add(20 * time.Minute),
					durationHours:     20.0 / 60.0,
					importRate:        imp,
					exportRate:        exp,
					batteryExportRate: exp,
					loadKWH:           loadKWH,
					solarKWH:          solarKWH,
					minSOC:            minSOC,
				})
			}
		}
		// 01:00-05:00 Super Off-Peak (12 intervals, minSOC 40%)
		addIntervals(1, 12, 0.0550, 0.0238, 0.85, 0.0, 40.0)
		// 05:00-07:00 Off-Peak (6 intervals, minSOC 20%, 2.63 kWh/20m)
		addIntervals(5, 6, 0.1048, 0.0238, 2.63, 0.0, 20.0)
		// 07:00-09:00 On-Peak (6 intervals, minSOC 5%, 1.15 kWh/20m)
		addIntervals(7, 6, 0.3144, 0.0940, 1.15, 0.05, 5.0)
		// 09:00-10:00 Post-Peak Off-Peak (3 intervals, minSOC 5%, net load)
		addIntervals(9, 3, 0.1048, 0.0238, 0.90, 0.68, 5.0)
		// 10:00-16:00 Sunny midday Off-Peak (18 intervals, minSOC 20%, refills battery to 100%)
		addIntervals(10, 18, 0.1048, 0.0238, 0.85, 2.50, 20.0)

		sett := types.Settings{
			GridChargeBatteries:                     true,
			GridExportBatteries:                     true,
			GridExportSolar:                         true,
			MinBatterySOC:                           5.0,
			MinArbitrageDifferenceDollarsPerKWH:     0.02,
			MinBatteryExportDifferenceDollarsPerKWH: 0.02,
			OptimizationProfile:                     "balanced",
			ManageTOUSchedules:                      true,
		}
		status := types.SystemStatus{
			Timestamp:             t0,
			BatterySOC:            98.1,
			BatteryCapacityKWH:    15.0,
			MaxBatteryChargeKW:    8.0,
			MaxBatteryDischargeKW: 10.0,
		}
		initSt := planState{
			time:           t0,
			soc:            98.1,
			energyKWH:      15.0 * 0.981,
			capacityKWH:    15.0,
			maxChargeKW:    8.0,
			maxDischargeKW: 10.0,
		}
		lastAct := &types.Action{
			Timestamp:   t0.Add(-20 * time.Minute),
			BatteryMode: types.BatteryModeStandby,
			SolarMode:   types.SolarModeAny,
		}
		postH := postHorizonValuation{knownPostHorizonRate: 0.1048}

		path := c.searchOptimalPlanBlocks(ctx, tl, initSt, nil, postH, sett, status, lastAct, nil)
		require.NotNil(t, path)
		require.Len(t, path.actions, len(tl))

		// Every Super Off-Peak interval (00:43-05:00, indices 0..12) must remain in Standby at 98.1% SOC.
		for idx := range 13 {
			assert.Equal(t, types.BatteryModeStandby, path.actions[idx].batteryMode,
				"Super Off-Peak interval %d must hold in Standby rather than discharging ahead of $0.1048 Off-Peak Standby", idx)
		}
		assert.InDelta(t, 98.1, path.states[13].soc, 0.1,
			"Battery must enter 05:00 Off-Peak at full 98.1%% SOC")
		// 05:00-07:00 Off-Peak (indices 13..18) must partially discharge in Load and hold the tail in Standby.
		assert.Equal(t, types.BatteryModeLoad, path.actions[13].batteryMode,
			"05:00 Off-Peak start must discharge in BatteryModeLoad")
		assert.Equal(t, types.BatteryModeStandby, path.actions[18].batteryMode,
			"06:40 Off-Peak tail must hold in Standby to protect 07:00-09:00 On-Peak")
		// 07:00-09:00 On-Peak (indices 19..24) must have zero grid import and no premature battery export.
		for idx := 19; idx < 25; idx++ {
			assert.InDelta(t, 0.0, path.metrics[idx].gridImportKWH, 0.01,
				"On-Peak interval %d must have zero grid import", idx)
		}
	})

	t.Run("DelayedStartDirectSolarExportPreservesPostPeakReserve", func(t *testing.T) {
		t.Parallel()
		c := NewController()
		ctx := context.Background()
		t0 := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)

		var tl []planInterval
		addIntervals := func(startHour, count int, imp, exp, load, solar, minSOC float64) {
			for i := range count {
				ts := t0.Add(time.Duration(startHour)*time.Hour + time.Duration(i*20)*time.Minute)
				tl = append(tl, planInterval{
					startTime:         ts,
					endTime:           ts.Add(20 * time.Minute),
					durationHours:     1.0 / 3.0,
					importRate:        imp,
					exportRate:        exp,
					batteryExportRate: exp,
					loadKWH:           load,
					solarKWH:          solar,
					minSOC:            minSOC,
				})
			}
		}

		// 00:00-05:00 Super Off-Peak (15 intervals, minSOC 40%)
		addIntervals(0, 15, 0.05, 0.02, 0.40, 0.0, 40.0)
		// 05:00-07:00 Mid-Peak (6 intervals, minSOC 20%, $0.25 import > $0.20 peak export, 9.0 kWh total load)
		addIntervals(5, 6, 0.25, 0.02, 1.50, 0.0, 20.0)
		// 07:00-09:00 On-Peak (6 intervals, minSOC 5%, 3.0 kWh load, 2.1 kWh solar at $0.20/kWh export)
		// Exporting all 2.1 kWh of solar even from 100% SOC at 05:00 would drop 09:00 below the 20%
		// post-peak reserve, so Pass 1 must discover a delayed-start DirectSolarExport floor (>= 20%)
		// paired with Super Off-Peak pre-charging.
		addIntervals(7, 6, 0.30, 0.20, 0.50, 0.35, 5.0)
		// 09:00-12:00 Post-Peak Mid-Peak (9 intervals, minSOC 20%, $0.22 import > $0.20 peak export,
		// load == solar so 09:00 reserve is binding and recharging from grid at 09:00 is unprofitable).
		addIntervals(9, 9, 0.22, 0.02, 0.50, 0.50, 20.0)

		sett := types.Settings{
			GridChargeBatteries:                 true,
			GridExportBatteries:                 false,
			GridExportSolar:                     true,
			MinBatterySOC:                       5.0,
			MinArbitrageDifferenceDollarsPerKWH: 0.02,
			OptimizationProfile:                 "balanced",
			ManageTOUSchedules:                  true,
		}
		status := types.SystemStatus{
			Timestamp:             t0,
			BatterySOC:            50.0,
			BatteryCapacityKWH:    15.0,
			MaxBatteryChargeKW:    8.0,
			MaxBatteryDischargeKW: 10.0,
		}
		initSt := planState{
			time:           t0,
			soc:            50.0,
			energyKWH:      15.0 * 0.50,
			capacityKWH:    15.0,
			maxChargeKW:    8.0,
			maxDischargeKW: 10.0,
		}
		postH := postHorizonValuation{knownPostHorizonRate: 0.10}

		path := c.searchOptimalPlanBlocks(ctx, tl, initSt, nil, postH, sett, status, nil, nil)
		require.NotNil(t, path)
		require.Len(t, path.actions, len(tl))

		// Must export some On-Peak solar (delayed-start DirectSolarExport) rather than giving up all peak solar export.
		var peakSolarExportCount int
		var peakExportKWH float64
		for idx := 21; idx < 27; idx++ {
			if path.actions[idx].solarMode == types.SolarModeExport {
				peakSolarExportCount++
			}
			peakExportKWH += path.metrics[idx].gridExportKWH
			assert.InDelta(t, 0.0, path.metrics[idx].gridImportKWH, 0.01,
				"On-Peak interval %d must have zero grid import", idx)
		}
		assert.Greater(t, peakSolarExportCount, 0, "Must export solar during at least part of On-Peak")
		assert.Less(t, peakSolarExportCount, 6, "Must delay solar export start rather than exporting all 6 On-Peak intervals")
		assert.NotEqual(t, types.SolarModeExport, path.actions[21].solarMode,
			"First On-Peak interval must keep solar in battery rather than exporting immediately")
		assert.Equal(t, types.SolarModeExport, path.actions[26].solarMode,
			"Last On-Peak interval must export solar once delayed-start threshold is reached")
		assert.Greater(t, peakExportKWH, 0.2, "Must export meaningful On-Peak solar kWh")

		// Must preserve the 20% post-peak reserve floor entering 09:00.
		assert.GreaterOrEqual(t, path.states[27].soc, 19.5,
			"Must stay at or above the 20%% post-peak reserve at 09:00")
	})

	t.Run("PairedChargeAndDelayedDirectSolarExportAbove80Reserve", func(t *testing.T) {
		t.Parallel()
		c := NewController()
		ctx := context.Background()
		t0 := time.Date(2026, 11, 20, 4, 0, 0, 0, time.UTC)

		var tl []planInterval
		addIntervals := func(offsetHours, count int, imp, exp, load, solar, minSOC float64) {
			for i := range count {
				ts := t0.Add(time.Duration(offsetHours)*time.Hour + time.Duration(i*20)*time.Minute)
				tl = append(tl, planInterval{
					startTime:         ts,
					endTime:           ts.Add(20 * time.Minute),
					durationHours:     1.0 / 3.0,
					importRate:        imp,
					exportRate:        exp,
					batteryExportRate: exp,
					loadKWH:           load,
					solarKWH:          solar,
					minSOC:            minSOC,
				})
			}
		}

		// 04:00-07:00 Super Off-Peak (9 intervals, minSOC 85%, starting at 85% SOC).
		// Because On-Peak solar == load (0.50 == 0.50), pre-charging here alone is unprofitable;
		// it only pays off when paired with DirectSolarExport in 07:00-09:00.
		addIntervals(0, 9, 0.05, 0.02, 0.30, 0.0, 85.0)
		// 07:00-09:00 On-Peak (6 intervals, minSOC 5%, load == solar == 0.50 kWh/20m = 3.0 kWh total).
		// Exporting all 3.0 kWh of solar even from 100% SOC would drop 09:00 below the 85% (> 80%)
		// post-peak reserve, so Pass 1 must pair Charge(100%) with DirectSolarExport(85%).
		addIntervals(3, 6, 0.30, 0.25, 0.50, 0.50, 5.0)
		// 09:00-12:00 Post-Peak (9 intervals, minSOC 85%, $0.28 import > $0.25 peak export, load == solar).
		addIntervals(5, 9, 0.28, 0.02, 0.50, 0.50, 85.0)

		sett := types.Settings{
			GridChargeBatteries:                 true,
			GridExportBatteries:                 false,
			GridExportSolar:                     true,
			MinBatterySOC:                       5.0,
			MinArbitrageDifferenceDollarsPerKWH: 0.02,
			OptimizationProfile:                 "balanced",
			ManageTOUSchedules:                  true,
		}
		status := types.SystemStatus{
			Timestamp:             t0,
			BatterySOC:            85.0,
			BatteryCapacityKWH:    15.0,
			MaxBatteryChargeKW:    8.0,
			MaxBatteryDischargeKW: 10.0,
		}
		initSt := planState{
			time:           t0,
			soc:            85.0,
			energyKWH:      15.0 * 0.85,
			capacityKWH:    15.0,
			maxChargeKW:    8.0,
			maxDischargeKW: 10.0,
		}
		postH := postHorizonValuation{knownPostHorizonRate: 0.05}

		path := c.searchOptimalPlanBlocks(ctx, tl, initSt, nil, postH, sett, status, nil, nil)
		require.NotNil(t, path)
		require.Len(t, path.actions, len(tl))

		// Must pre-charge above 85% during 04:00-07:00 to fund delayed-start On-Peak solar export.
		assert.Greater(t, path.states[9].soc, 90.0,
			"Must pair Super Off-Peak pre-charging with On-Peak DirectSolarExport")

		// Must export a delayed subset of On-Peak intervals (not 0, not all 6) with zero On-Peak grid import.
		var peakSolarExportCount int
		var peakExportKWH float64
		for idx := 9; idx < 15; idx++ {
			if path.actions[idx].solarMode == types.SolarModeExport {
				peakSolarExportCount++
			}
			peakExportKWH += path.metrics[idx].gridExportKWH
			assert.InDelta(t, 0.0, path.metrics[idx].gridImportKWH, 0.01,
				"On-Peak interval %d must have zero grid import", idx)
		}
		assert.Greater(t, peakSolarExportCount, 0, "Must export solar during part of On-Peak")
		assert.Less(t, peakSolarExportCount, 6, "Must delay solar export start to preserve the 85%% reserve")
		assert.NotEqual(t, types.SolarModeExport, path.actions[9].solarMode,
			"First On-Peak interval must keep solar in battery")
		assert.Equal(t, types.SolarModeExport, path.actions[14].solarMode,
			"Last On-Peak interval must export solar")
		assert.Greater(t, peakExportKWH, 1.0, "Must export meaningful On-Peak solar kWh")

		// Must preserve the 85% (> 80%) post-peak reserve entering 09:00.
		assert.GreaterOrEqual(t, path.states[15].soc, 84.5,
			"Must stay at or above the 85%% post-peak reserve at 09:00")
	})

	t.Run("SharedScratchReuse_DoesNotAliasReturnedPlanPathSlices", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		t0 := time.Date(2026, 6, 15, 6, 0, 0, 0, time.UTC)

		tl1 := []planInterval{
			{startTime: t0, endTime: t0.Add(time.Hour), durationHours: 1.0, importRate: 0.08, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 1.2, minSOC: 20.0},
			{startTime: t0.Add(time.Hour), endTime: t0.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.08, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 0.3, solarKWH: 4.5, minSOC: 20.0},
			{startTime: t0.Add(2 * time.Hour), endTime: t0.Add(3 * time.Hour), durationHours: 1.0, importRate: 0.35, exportRate: 0.30, batteryExportRate: 0.30, loadKWH: 1.0, minSOC: 20.0},
		}
		blocks1 := []timelineBlock{
			{startIdx: 0, endIdx: 0, durationHours: 1.0, minSOC: 20.0, avgImportRate: 0.08, minImportRate: 0.08, maxImportRate: 0.08, maxExportRate: 0.04, maxBatteryExportRate: 0.04, netSolarKWH: -1.2},
			{startIdx: 1, endIdx: 1, durationHours: 1.0, minSOC: 20.0, avgImportRate: 0.08, minImportRate: 0.08, maxImportRate: 0.08, maxExportRate: 0.04, maxBatteryExportRate: 0.04, netSolarKWH: 4.2},
			{startIdx: 2, endIdx: 2, durationHours: 1.0, minSOC: 20.0, avgImportRate: 0.35, minImportRate: 0.35, maxImportRate: 0.35, maxExportRate: 0.30, maxBatteryExportRate: 0.30, netSolarKWH: -1.0},
		}
		choices1 := []blockActionChoice{
			{actionType: blockActionStandby},
			{actionType: blockActionLoad},
			{actionType: blockActionExport, targetSOC: 20.0},
		}
		init1 := planState{time: t0, soc: 85.0, energyKWH: 13.5 * 0.85, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0}
		post1 := postHorizonValuation{knownPostHorizonRate: 0.08}

		_, wantPath1 := optimizeBlockTargets(ctx, choices1, blocks1, tl1, init1, nil, post1, settings, types.SystemStatus{}, nil, 0, nil, nil)

		scratch := newPlanSearchScratch(len(tl1), len(blocks1))
		_, gotPath1 := optimizeBlockTargets(ctx, choices1, blocks1, tl1, init1, nil, post1, settings, types.SystemStatus{}, nil, 0, nil, scratch)
		snapshotActs1 := append([]actionCandidate(nil), gotPath1.actions...)
		snapshotStates1 := append([]planState(nil), gotPath1.states...)
		snapshotMetrics1 := append([]intervalMetrics(nil), gotPath1.metrics...)

		// Reuse the same scratch arena on a completely different Charge + Export plan and confirm gotPath1 is untouched.
		choices2 := []blockActionChoice{
			{actionType: blockActionCharge, targetSOC: 100.0},
			{actionType: blockActionDirectSolarExport, targetSOC: 20.0},
			{actionType: blockActionExport, targetSOC: 20.0},
		}
		init2 := planState{time: t0, soc: 25.0, energyKWH: 13.5 * 0.25, capacityKWH: 13.5, maxChargeKW: 5.0, maxDischargeKW: 5.0}
		_, gotPath2 := optimizeBlockTargets(ctx, choices2, blocks1, tl1, init2, nil, post1, settings, types.SystemStatus{}, nil, 0, nil, scratch)
		_, wantPath2 := optimizeBlockTargets(ctx, choices2, blocks1, tl1, init2, nil, post1, settings, types.SystemStatus{}, nil, 0, nil, nil)

		assert.Equal(t, wantPath1, gotPath1)
		assert.Equal(t, snapshotActs1, gotPath1.actions, "Reusing planSearchScratch must not mutate prior planPath.actions")
		assert.Equal(t, snapshotStates1, gotPath1.states, "Reusing planSearchScratch must not mutate prior planPath.states")
		assert.Equal(t, snapshotMetrics1, gotPath1.metrics, "Reusing planSearchScratch must not mutate prior planPath.metrics")
		assert.Equal(t, wantPath2, gotPath2)
	})

	t.Run("StandbyFloor_EndDropGuard_AllowsStealingFromCheaperDownstreamLoad", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		t0 := time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC)

		// Block 0: On-Peak ($0.3206/kWh, minSOC 15%), 5h in Pass 1 Standby (targetSOC=0)
		// Block 1: Off-Peak ($0.2847/kWh, minSOC 20%), 4h in Pass 1 Load draining 31% -> 20% (no solar)
		// Pass 2 must allow shifting discharge from cheaper Block 1 ($0.2847) into pricier Block 0 ($0.3206)
		// even though endDropSOC < blockDropSOC and solarGainSOC == 0.
		var tl []planInterval
		for i := range 15 {
			ts := t0.Add(time.Duration(i*20) * time.Minute)
			tl = append(tl, planInterval{
				startTime: ts, endTime: ts.Add(20 * time.Minute), durationHours: 1.0 / 3.0,
				importRate: 0.3206, exportRate: 0.10, batteryExportRate: 0.10,
				loadKWH: 0.38, minSOC: 15.0,
			})
		}
		for i := range 12 {
			ts := t0.Add(5*time.Hour + time.Duration(i*20)*time.Minute)
			tl = append(tl, planInterval{
				startTime: ts, endTime: ts.Add(20 * time.Minute), durationHours: 1.0 / 3.0,
				importRate: 0.2847, exportRate: 0.08, batteryExportRate: 0.08,
				loadKWH: 0.40, minSOC: 20.0,
			})
		}
		blocks := []timelineBlock{
			{startIdx: 0, endIdx: 14, durationHours: 5.0, minSOC: 15.0, avgImportRate: 0.3206, minImportRate: 0.3206, maxImportRate: 0.3206, maxExportRate: 0.10, maxBatteryExportRate: 0.10, netSolarKWH: -5.7},
			{startIdx: 15, endIdx: 26, durationHours: 4.0, minSOC: 20.0, avgImportRate: 0.2847, minImportRate: 0.2847, maxImportRate: 0.2847, maxExportRate: 0.08, maxBatteryExportRate: 0.08, netSolarKWH: -4.8},
		}
		initChoices := []blockActionChoice{
			{actionType: blockActionStandby},
			{actionType: blockActionLoad},
		}
		noChargeSettings := settings
		noChargeSettings.GridChargeBatteries = false
		noChargeSettings.MinBatterySOC = 15.0
		initSt := planState{
			time: t0, soc: 31.1, energyKWH: 42.0 * 0.311, capacityKWH: 42.0,
			maxChargeKW: 10.0, maxDischargeKW: 10.0,
		}
		post := postHorizonValuation{
			knownPostHorizonRate: 0.2847,
			postHorizonSlices:    []postHorizonLoadSlice{{loadKWH: 4.0, importRate: 0.2847}},
		}

		_, path := optimizeBlockTargets(ctx, initChoices, blocks, tl, initSt, nil, post, noChargeSettings, types.SystemStatus{}, nil, 0, nil, nil)
		require.Len(t, path.actions, len(tl))
		var peakDischargeKWH float64
		for i := range 15 {
			peakDischargeKWH += path.metrics[i].batSuppliedHomeKWH
		}
		assert.Greater(t, peakDischargeKWH, 3.0, "Pass 2 must shift discharge from cheaper Off-Peak Load into pricier On-Peak Standby")
	})

	t.Run("StandbyFloor_EndDropGuard_BlocksStealingFromEqualOrPricierDownstreamLoad", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		t0 := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)

		// Block 0: Off-Peak ($0.28/kWh) in Pass 1 Standby (t=0..16h, undiscounted)
		// Block 1: Solar recharge + Equal/Pricier Peak ($0.28/kWh) at t=17..23h (horizon-discounted < 1.0)
		// Pass 2 must NOT steal battery discharge from Block 1 (same or higher import rate) just because
		// Block 1 is >16h away and horizon-discounted.
		var tl []planInterval
		// 6h Off-Peak at $0.28 (Standby)
		for i := range 6 {
			ts := t0.Add(time.Duration(i) * time.Hour)
			tl = append(tl, planInterval{
				startTime: ts, endTime: ts.Add(time.Hour), durationHours: 1.0,
				importRate: 0.28, exportRate: 0.05, batteryExportRate: 0.05,
				loadKWH: 1.0, minSOC: 20.0,
			})
		}
		// 12h intermediate Standby/solar (small solar +1.5 kWh, does not hit 100%)
		for i := 6; i < 18; i++ {
			ts := t0.Add(time.Duration(i) * time.Hour)
			sol := 0.0
			if i == 12 {
				sol = 2.0
			}
			tl = append(tl, planInterval{
				startTime: ts, endTime: ts.Add(time.Hour), durationHours: 1.0,
				importRate: 0.28, exportRate: 0.05, batteryExportRate: 0.05,
				loadKWH: 0.5, solarKWH: sol, minSOC: 20.0,
			})
		}
		// 6h downstream Load at same rate $0.28 (t=18..24h, horizon-discounted)
		for i := 18; i < 24; i++ {
			ts := t0.Add(time.Duration(i) * time.Hour)
			tl = append(tl, planInterval{
				startTime: ts, endTime: ts.Add(time.Hour), durationHours: 1.0,
				importRate: 0.28, exportRate: 0.05, batteryExportRate: 0.05,
				loadKWH: 1.5, minSOC: 20.0,
			})
		}
		blocks := []timelineBlock{
			{startIdx: 0, endIdx: 5, durationHours: 6.0, minSOC: 20.0, avgImportRate: 0.28, minImportRate: 0.28, maxImportRate: 0.28, maxExportRate: 0.05, maxBatteryExportRate: 0.05, netSolarKWH: -6.0},
			{startIdx: 6, endIdx: 17, durationHours: 12.0, minSOC: 20.0, avgImportRate: 0.28, minImportRate: 0.28, maxImportRate: 0.28, maxExportRate: 0.05, maxBatteryExportRate: 0.05, netSolarKWH: -4.0},
			{startIdx: 18, endIdx: 23, durationHours: 6.0, minSOC: 20.0, avgImportRate: 0.28, minImportRate: 0.28, maxImportRate: 0.28, maxExportRate: 0.05, maxBatteryExportRate: 0.05, netSolarKWH: -9.0},
		}
		initChoices := []blockActionChoice{
			{actionType: blockActionStandby},
			{actionType: blockActionStandby},
			{actionType: blockActionLoad},
		}
		noChargeSettings := settings
		noChargeSettings.GridChargeBatteries = false
		// Battery starts at 50% (6.75 kWh, 4.05 kWh usable above 20%); solar adds ~1.4 kWh, total ~5.45 kWh < 9 kWh
		// downstream Load demand, so any discharge in Block 0 steals directly from Block 2's equal-rate Load.
		initSt := planState{
			time: t0, soc: 50.0, energyKWH: 13.5 * 0.50, capacityKWH: 13.5,
			maxChargeKW: 5.0, maxDischargeKW: 5.0,
		}
		post := postHorizonValuation{
			knownPostHorizonRate: 0.28,
			postHorizonSlices:    []postHorizonLoadSlice{{loadKWH: 4.0, importRate: 0.28}},
		}

		_, path := optimizeBlockTargets(ctx, initChoices, blocks, tl, initSt, nil, post, noChargeSettings, types.SystemStatus{}, nil, 0, nil, nil)
		require.Len(t, path.actions, len(tl))
		for i := range 6 {
			assert.Equal(t, types.BatteryModeStandby, path.actions[i].batteryMode,
				"Pass 2 must not steal discharge from an equal-price downstream Load block (interval %d)", i)
		}
	})

	t.Run("SteppedMinSOCNoGridCharge_DischargesOnPeakNotOffPeak", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		c := &Controller{}
		// End-to-end reproduction of stepped MinSOCPeriods (00:00-14:00=20%, 14:00-16:00=40%, 16:00-24:00=15%)
		// with GridChargeBatteries=false starting at 14:20 (horizon ending at 14:40 tomorrow inside the 40% period).
		t0 := time.Date(2026, 12, 21, 14, 20, 0, 0, time.UTC)
		var tl []planInterval
		for i := range 73 {
			ts := t0.Add(time.Duration(i*20) * time.Minute)
			hr := ts.Hour()
			imp := 0.2847
			exp := 0.08
			minSOC := 20.0
			load := 0.33
			sol := 0.0
			switch {
			case hr >= 14 && hr < 15:
				imp, exp, minSOC, load, sol = 0.2847, 0.0727, 40.0, 0.34, 0.45
			case hr >= 15 && hr < 16:
				imp, exp, minSOC, load, sol = 0.2985, 0.0810, 40.0, 0.34, 0.23
			case hr >= 16 && hr < 21:
				imp, exp, minSOC, load = 0.3206, 0.1017, 15.0, 0.37
			case hr >= 21:
				imp, exp, minSOC, load = 0.2985, 0.1013, 15.0, 0.31
			case hr >= 0 && hr < 7:
				imp, exp, minSOC, load = 0.2847, 0.0980, 20.0, 0.28
			case hr >= 7 && hr < 11:
				imp, exp, minSOC, load, sol = 0.2847, 0.0800, 20.0, 0.65, 0.35
			case hr >= 11 && hr < 14:
				imp, exp, minSOC, load, sol = 0.2847, 0.0720, 20.0, 0.50, 1.50
			}
			tl = append(tl, planInterval{
				startTime: ts, endTime: ts.Add(20 * time.Minute), durationHours: 1.0 / 3.0,
				importRate: imp, exportRate: exp, batteryExportRate: exp,
				loadKWH: load, solarKWH: sol, minSOC: minSOC,
			})
		}
		noChargeSettings := types.Settings{
			GridChargeBatteries: false,
			GridExportBatteries: true,
			GridExportSolar:     true,
			MinBatterySOC:       15.0,
		}
		initSt := planState{
			time: t0, soc: 30.7, energyKWH: 42.0 * 0.307, capacityKWH: 42.0,
			maxChargeKW: 10.0, maxDischargeKW: 10.0,
		}
		post := postHorizonValuation{
			knownPostHorizonRate: 0.315,
			postHorizonSlices: []postHorizonLoadSlice{
				{loadKWH: 3.0, importRate: 0.3206},
				{loadKWH: 1.0, importRate: 0.2985},
			},
		}

		path := c.searchOptimalPlanBlocks(ctx, tl, initSt, nil, post, noChargeSettings, types.SystemStatus{}, nil, nil)
		require.Len(t, path.actions, len(tl))
		var peakDischargeKWH, morningOffPeakDischargeKWH float64
		for i, it := range tl {
			hr := it.startTime.Hour()
			if hr >= 16 && hr < 21 {
				peakDischargeKWH += path.metrics[i].batSuppliedHomeKWH
			}
			if hr >= 7 && hr < 11 {
				morningOffPeakDischargeKWH += path.metrics[i].batSuppliedHomeKWH
			}
		}
		assert.Greater(t, peakDischargeKWH, 4.0, "Must discharge battery during On-Peak ($0.3206/kWh)")
		assert.InDelta(t, 0.0, morningOffPeakDischargeKWH, 0.1, "Must not hold through On-Peak to discharge during cheaper morning Off-Peak ($0.2847/kWh)")
	})

	t.Run("Step0_LoadToStandbyHysteresis_RetainsLoadOnSubQuarterCentNoise", func(t *testing.T) {
		t.Parallel()
		c := NewController()

		// Razor's-edge non-peak block where Standby beats Load by ~$0.001 (< $0.0025):
		// - Without lastAction, optimizeBlockTargets selects Standby.
		// - With lastAction = BatteryModeLoad, step-0 hysteresis retains Load to avoid flapping.
		// - When Standby beats Load by a material spread (>= $0.0025), step 0 switches to Standby even with lastAction = Load.
		st := types.Settings{
			GridChargeBatteries: true,
			GridExportSolar:     true,
			OptimizationProfile: "balanced",
			MinBatterySOC:       20.0,
		}
		t0 := time.Date(2026, 12, 21, 15, 0, 0, 0, time.UTC)
		// Block 0: 1 x 20m Off-Peak interval ($0.2862, 0.07 kWh net load); Block 1: 3 x 20m On-Peak ($0.3162).
		// Saving 0.07 kWh from $0.2862 to $0.3162 saves only ~$0.0015 (< $0.0025).
		tlNoise := []planInterval{
			{startTime: t0, endTime: t0.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.2862, exportRate: 0.2739, loadKWH: 0.17, solarKWH: 0.10, minSOC: 20.0},
			{startTime: t0.Add(20 * time.Minute), endTime: t0.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.3162, exportRate: 0.3039, loadKWH: 0.50, minSOC: 20.0},
			{startTime: t0.Add(40 * time.Minute), endTime: t0.Add(60 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.3162, exportRate: 0.3039, loadKWH: 0.50, minSOC: 20.0},
			{startTime: t0.Add(60 * time.Minute), endTime: t0.Add(80 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.3162, exportRate: 0.3039, loadKWH: 0.50, minSOC: 20.0},
		}
		initSt := planState{
			time: t0, soc: 30.0, energyKWH: 0.30 * 13.6, capacityKWH: 13.6,
			maxChargeKW: 5.0, maxDischargeKW: 5.0,
		}
		post := postHorizonValuation{knownPostHorizonRate: 0.2862}
		prevLoad := &types.Action{
			Timestamp:   t0.Add(-20 * time.Minute),
			BatteryMode: types.BatteryModeLoad,
			SolarMode:   types.SolarModeAny,
		}

		pathNoPrev := c.searchOptimalPlanBlocks(ctx, tlNoise, initSt, nil, post, st, types.SystemStatus{}, nil, nil)
		require.NotEmpty(t, pathNoPrev.actions)
		assert.Equal(t, types.BatteryModeStandby, pathNoPrev.actions[0].batteryMode,
			"without lastAction, Standby must be chosen when it beats Load")

		pathWithPrevLoad := c.searchOptimalPlanBlocks(ctx, tlNoise, initSt, nil, post, st, types.SystemStatus{}, prevLoad, nil)
		require.NotEmpty(t, pathWithPrevLoad.actions)
		assert.Equal(t, types.BatteryModeLoad, pathWithPrevLoad.actions[0].batteryMode,
			"with lastAction=Load, sub-$0.0025 Standby advantage must retain Load instead of flapping")

		// Material spread: On-Peak $0.55 vs Off-Peak $0.2862 on 0.20 kWh net load saves ~$0.05 (>> $0.0025).
		tlMaterial := make([]planInterval, len(tlNoise))
		copy(tlMaterial, tlNoise)
		tlMaterial[0].loadKWH = 0.30
		for i := 1; i < len(tlMaterial); i++ {
			tlMaterial[i].importRate = 0.55
		}
		pathMaterial := c.searchOptimalPlanBlocks(ctx, tlMaterial, initSt, nil, post, st, types.SystemStatus{}, prevLoad, nil)
		require.NotEmpty(t, pathMaterial.actions)
		assert.Equal(t, types.BatteryModeStandby, pathMaterial.actions[0].batteryMode,
			"material Standby savings (>= $0.0025) must still switch from Load to Standby immediately")

		// A blockActionCharge refined down to zero ChargeAny intervals (pure Standby) must also
		// respect step-0 Load->Standby hysteresis when lastAction=Load.
		blocksNoise := buildTimelineBlocks(ctx, tlNoise, nil, st, types.SystemStatus{}, nil)
		chargeChoices := make([]blockActionChoice, len(blocksNoise))
		chargeChoices[0] = blockActionChoice{actionType: blockActionCharge, targetSOC: 30.0}
		for i := 1; i < len(chargeChoices); i++ {
			chargeChoices[i] = blockActionChoice{actionType: blockActionLoad}
		}
		optZeroChoices, optZeroPath := optimizeBlockTargets(ctx, chargeChoices, blocksNoise, tlNoise, initSt, nil, post, st, types.SystemStatus{}, prevLoad, 0, nil, nil)
		pathZeroCharge := finalizeOptimizedPlanPath(ctx, optZeroChoices, optZeroPath, blocksNoise, tlNoise, initSt, nil, post, st, types.SystemStatus{}, prevLoad, 0, nil, nil)
		require.NotEmpty(t, pathZeroCharge.actions)
		assert.Equal(t, types.BatteryModeLoad, pathZeroCharge.actions[0].batteryMode,
			"zero-charge blockActionCharge (pure Standby) must retain Load on sub-$0.0025 advantage")
	})
}

// TestPlanConstraintMechanisms evaluates the elimination of arbitrary penalties in favor of
// exact constraint enforcement and multi-objective strike evaluation across synthetic real-world edge cases.
func TestPlanConstraintMechanisms(t *testing.T) {
	t.Parallel()

	c := NewController()
	ctx := context.Background()
	now := time.Date(2026, 8, 10, 10, 0, 0, 0, time.UTC)

	t.Run("ReserveDeficit_RechargesImmediatelyWithoutArtificialPenalty", func(t *testing.T) {
		t.Parallel()

		// Battery starts in deficit at 10% SOC; user's configured reserve floor is 25%.
		initSt := planState{
			time:        now,
			energyKWH:   13.5 * 0.10,
			soc:         10.0,
			capacityKWH: 13.5,
		}
		status := types.SystemStatus{
			BatteryCapacityKWH: 13.5,
			BatterySOC:         10.0,
		}
		sett := types.Settings{
			MinBatterySOC:       25.0,
			GridChargeBatteries: true,
		}

		timeline := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.12, loadKWH: 1.0, minSOC: 25.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.12, loadKWH: 1.0, minSOC: 25.0},
		}

		path := c.searchOptimalPlanBlocks(ctx, timeline, initSt, nil, postHorizonValuation{}, sett, status, nil, nil)
		require.NotEmpty(t, path.actions)

		// Must choose ChargeAny immediately at step 0 to restore backup reserve
		assert.Equal(t, types.BatteryModeChargeAny, path.actions[0].batteryMode)

		// Total physical cost must reflect true physical kWh bought from the grid (unmet load + battery charge),
		// without any artificial Big-M or 3x deficit penalty markups.
		assert.Less(t, path.totalCost, 10.0, "Total cost must be pure electricity cost, not inflated by penalty amounts")
	})

	t.Run("ReserveDeficit_DefersGridChargeWhenNextIntervalIsMateriallyCheaper", func(t *testing.T) {
		t.Parallel()

		// Battery starts in deficit at 14.1% SOC (< 25% minSOC) during the final 20 minutes of an On-Peak window
		// ($0.2998/kWh) right before the Off-Peak tariff drops to $0.2075/kWh in the next interval.
		// Rather than forcing a deficit grid-charge at the peak rate for 20 minutes, the planner must wait in
		// Load (batteryAtReserve) or Standby at step 0 and recharge at the cheaper Off-Peak rate at step 1.
		initSt := planState{
			time:           now,
			energyKWH:      30.0 * 0.141,
			soc:            14.1,
			capacityKWH:    30.0,
			maxChargeKW:    16.0,
			maxDischargeKW: 20.0,
		}
		status := types.SystemStatus{
			BatteryCapacityKWH:    30.0,
			BatterySOC:            14.1,
			MaxBatteryChargeKW:    16.0,
			MaxBatteryDischargeKW: 20.0,
		}
		sett := types.Settings{
			MinBatterySOC:       25.0,
			GridChargeBatteries: true,
		}

		timeline := []planInterval{
			{startTime: now, endTime: now.Add(20 * time.Minute), durationHours: 20.0 / 60.0, importRate: 0.2998, exportRate: 0.2948, batteryExportRate: 0.2948, loadKWH: 0.2, minSOC: 25.0},
			{startTime: now.Add(20 * time.Minute), endTime: now.Add(40 * time.Minute), durationHours: 20.0 / 60.0, importRate: 0.2075, exportRate: 0.2025, batteryExportRate: 0.2025, loadKWH: 0.2, minSOC: 25.0},
			{startTime: now.Add(40 * time.Minute), endTime: now.Add(time.Hour), durationHours: 20.0 / 60.0, importRate: 0.2075, exportRate: 0.2025, batteryExportRate: 0.2025, loadKWH: 0.2, minSOC: 25.0},
		}

		path := c.searchOptimalPlanBlocks(ctx, timeline, initSt, nil, postHorizonValuation{knownPostHorizonRate: 0.2075}, sett, status, nil, nil)
		require.Len(t, path.actions, 3)

		assert.NotEqual(t, types.BatteryModeChargeAny, path.actions[0].batteryMode,
			"Must defer reserve grid charging during the final 20m of On-Peak ($0.2998/kWh) when Off-Peak ($0.2075/kWh) starts next")
		assert.Equal(t, types.BatteryModeChargeAny, path.actions[1].batteryMode,
			"Must recharge to reserve as soon as the cheaper Off-Peak rate begins at step 1")
	})

	t.Run("VPPEvent_ReachesFullChargeWithoutBigMDollarInflation", func(t *testing.T) {
		t.Parallel()

		initSt := planState{
			time:        now,
			energyKWH:   13.5 * 0.60,
			soc:         60.0,
			capacityKWH: 13.5,
		}
		status := types.SystemStatus{
			BatteryCapacityKWH: 13.5,
			BatterySOC:         60.0,
		}
		sett := types.Settings{
			MinBatterySOC:       20.0,
			GridChargeBatteries: true,
		}

		vppStart := now.Add(4 * time.Hour)
		vppDeadline := now.Add(2 * time.Hour) // Lead time of 2 hours
		vppEvents := []vppAnchor{
			{
				eventStart: vppStart,
				eventEnd:   vppStart.Add(2 * time.Hour),
				deadline:   vppDeadline,
				mandatory:  true,
				vppSoc:     20.0,
			},
		}

		timeline := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.10, loadKWH: 0.8, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 0.10, loadKWH: 0.8, minSOC: 20.0},
			{startTime: now.Add(2 * time.Hour), endTime: now.Add(3 * time.Hour), durationHours: 1.0, importRate: 0.15, loadKWH: 0.8, minSOC: 20.0},
			{startTime: now.Add(3 * time.Hour), endTime: now.Add(4 * time.Hour), durationHours: 1.0, importRate: 0.15, loadKWH: 0.8, minSOC: 20.0},
		}

		path := c.searchOptimalPlanBlocks(ctx, timeline, initSt, vppEvents, postHorizonValuation{}, sett, status, nil, nil)
		require.NotEmpty(t, path.actions)

		// Must pre-charge to reach full capacity by VPP preparation window
		assert.Equal(t, types.BatteryModeChargeAny, path.actions[0].batteryMode)

		// Final score and totalCost must be realistic financial dollars (< $5.00), not distorted by $1,000+ Big-M penalties
		assert.Less(t, path.bestScore, 10.0, "Score must not include $1,000+ Big-M penalty values")
		assert.Less(t, path.totalCost, 10.0, "Physical cost must reflect real electricity costs only")
	})

	t.Run("ExtremePriceSpike_ZeroPenaltyDistortion", func(t *testing.T) {
		t.Parallel()

		// Extreme real-world ComEd spike scenario ($4.50/kWh peak)
		initSt := planState{
			time:        now,
			energyKWH:   13.5 * 0.15,
			soc:         15.0, // starts slightly below 20% reserve
			capacityKWH: 13.5,
		}
		status := types.SystemStatus{
			BatteryCapacityKWH: 13.5,
			BatterySOC:         15.0,
		}
		sett := types.Settings{
			MinBatterySOC:       20.0,
			GridChargeBatteries: true,
		}

		timeline := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), durationHours: 1.0, importRate: 0.05, loadKWH: 1.0, minSOC: 20.0},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), durationHours: 1.0, importRate: 4.50, loadKWH: 2.0, minSOC: 20.0},
		}

		path := c.searchOptimalPlanBlocks(ctx, timeline, initSt, nil, postHorizonValuation{}, sett, status, nil, nil)
		require.NotEmpty(t, path.actions)

		// Step 0 charges cheaply ($0.05/kWh) to restore reserve and prepare for spike
		assert.Equal(t, types.BatteryModeChargeAny, path.actions[0].batteryMode)
		// Step 1 discharges to shield home from the $4.50/kWh spike
		assert.Equal(t, types.BatteryModeLoad, path.actions[1].batteryMode)
	})

	t.Run("EversourceRate7_NoonDirectSolarExport", func(t *testing.T) {
		t.Parallel()

		nyLoc, err := time.LoadLocation("America/New_York")
		require.NoError(t, err)

		nowNoon := time.Date(2026, 10, 5, 12, 0, 0, 0, nyLoc)
		currentPrice := types.Price{
			TSStart:                       nowNoon,
			TSEnd:                         nowNoon.Add(time.Hour),
			DollarsPerKWH:                 0.29982,
			GenerationCreditDollarsPerKWH: 0.25962,
			SeparateGenerationCredit:      true,
		}

		var futurePrices []types.Price
		for h := 13; h < 36; h++ {
			day := 5
			hour := h
			if hour >= 24 {
				day = 6
				hour -= 24
			}
			rate := 0.20754
			exportRate := 0.16734
			if hour >= 12 && hour < 20 {
				rate = 0.29982
				exportRate = 0.25962
			}
			futurePrices = append(futurePrices, types.Price{
				TSStart:                       time.Date(2026, 10, day, hour, 0, 0, 0, nyLoc),
				TSEnd:                         time.Date(2026, 10, day, hour+1, 0, 0, 0, nyLoc),
				DollarsPerKWH:                 rate,
				GenerationCreditDollarsPerKWH: exportRate,
				SeparateGenerationCredit:      true,
			})
		}

		status := types.SystemStatus{
			Timestamp:          nowNoon,
			TimeLocation:       "America/New_York",
			BatteryCapacityKWH: 30.0,
			BatterySOC:         76.5,
			HomeKW:             0.32,
			SolarKW:            4.1,
		}

		settings := types.Settings{
			MinBatterySOC:      5,
			GridExportSolar:    true,
			ManageTOUSchedules: true,
		}

		// Mock history with typical solar and home load
		var history []types.EnergyStats
		for d := 1; d <= 7; d++ {
			for h := range 24 {
				solar := 0.0
				if h >= 8 && h <= 17 {
					solar = 4.0
				}
				history = append(history, types.EnergyStats{
					TSHourStart:  nowNoon.AddDate(0, 0, -d).Truncate(24 * time.Hour).Add(time.Duration(h) * time.Hour),
					HomeKWH:      0.32,
					SolarKWH:     solar,
					TimeLocation: "America/New_York",
				})
			}
		}

		lastAction := &types.Action{
			BatteryMode: types.BatteryModeLoad,
			SolarMode:   types.SolarModeAny,
			CurrentPrice: &types.Price{
				DollarsPerKWH:                 0.20754,
				GenerationCreditDollarsPerKWH: 0.16734,
				SeparateGenerationCredit:      true,
			},
		}

		decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, history, nil, settings, lastAction)
		require.NoError(t, err)
		require.NotNil(t, plan)

		sched := BuildTOUSchedule(&plan, nowNoon, nyLoc)
		require.NotNil(t, sched)
		require.Len(t, sched.Periods, 3)

		// TOU Period 0: Morning off-peak self-consumption
		assert.Equal(t, 0, sched.Periods[0].StartHour)
		assert.Equal(t, 12, sched.Periods[0].EndHour)
		assert.False(t, sched.Periods[0].Peak)
		assert.Equal(t, types.SolarModeAny, sched.Periods[0].SolarMode)

		// TOU Period 1: Afternoon peak (12:00 to 20:00) with direct solar export
		assert.Equal(t, 12, sched.Periods[1].StartHour)
		assert.Equal(t, 20, sched.Periods[1].EndHour)
		assert.True(t, sched.Periods[1].Peak)
		assert.Equal(t, types.BatteryModeLoad, sched.Periods[1].BatteryMode)
		assert.Equal(t, types.SolarModeExport, sched.Periods[1].SolarMode)

		// TOU Period 2: Evening off-peak self-consumption
		assert.Equal(t, 20, sched.Periods[2].StartHour)
		assert.Equal(t, 24, sched.Periods[2].EndHour)
		assert.False(t, sched.Periods[2].Peak)

		assert.Equal(t, types.BatteryModeLoad, decision.Action.BatteryMode, "Battery should discharge to cover home load")
		assert.Equal(t, types.SolarModeExport, decision.Action.SolarMode, "Solar should export starting at noon")
	})

	t.Run("MorningPeakBatteryExport_RefilledByMiddaySurplusSolar", func(t *testing.T) {
		t.Parallel()

		nyLoc, err := time.LoadLocation("America/New_York")
		require.NoError(t, err)

		// Start at 15:00 in the afternoon so that by tomorrow morning's 07:00-09:00 peak,
		// tonight's 22:00-05:00 super-off-peak window is in the past (i < stepIdx) and
		// tomorrow night's 22:00 super-off-peak window is beyond the 24h horizon + 4h post-horizon window.
		// Midday surplus solar (10:00-13:00 at $0.02375/kWh export credit) refills the battery.
		startAfternoon := time.Date(2026, 10, 13, 15, 0, 0, 0, nyLoc)

		priceForHour := func(t time.Time) types.Price {
			h := t.Hour()
			imp := 0.10481
			exp := 0.02375
			if h >= 22 || h < 5 {
				imp = 0.05500
				exp = 0.02375
			} else if (h >= 7 && h < 9) || (h >= 13 && h < 19) {
				imp = 0.31443
				exp = 0.09400
			}
			return types.Price{
				TSStart:                       t,
				TSEnd:                         t.Add(time.Hour),
				DollarsPerKWH:                 imp,
				SeparateGenerationCredit:      true,
				GenerationCreditDollarsPerKWH: exp,
			}
		}

		currentPrice := priceForHour(startAfternoon)
		var futurePrices []types.Price
		for i := 1; i < 25; i++ {
			futurePrices = append(futurePrices, priceForHour(startAfternoon.Add(time.Duration(i)*time.Hour)))
		}

		status := types.SystemStatus{
			Timestamp:             startAfternoon,
			TimeLocation:          "America/New_York",
			BatteryCapacityKWH:    15.0,
			BatterySOC:            95.0,
			MaxBatteryChargeKW:    8.0,
			MaxBatteryDischargeKW: 10.0,
		}

		settings := types.Settings{
			OptimizationProfile: "balanced",
			MinBatterySOC:       20.0,
			GridChargeBatteries: true,
			GridExportSolar:     true,
			GridExportBatteries: true,
			ManageTOUSchedules:  true,
		}

		var history []types.EnergyStats
		for d := 1; d <= 7; d++ {
			dayStart := startAfternoon.AddDate(0, 0, -d).Truncate(24 * time.Hour)
			for h := range 24 {
				solar := 0.0
				if h >= 10 && h < 16 {
					solar = 6.0
				}
				history = append(history, types.EnergyStats{
					TSHourStart:  dayStart.Add(time.Duration(h) * time.Hour),
					HomeKWH:      1.0,
					SolarKWH:     solar,
					TimeLocation: "America/New_York",
				})
			}
		}

		_, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, history, nil, settings, nil)
		require.NoError(t, err)
		require.NotNil(t, plan)

		morningPeakStart := time.Date(2026, 10, 14, 7, 0, 0, 0, nyLoc)
		morningPeakEnd := time.Date(2026, 10, 14, 9, 0, 0, 0, nyLoc)
		foundMorningExport := false
		for _, p := range plan.Periods {
			if !p.TSStart.Before(morningPeakStart) && p.TSStart.Before(morningPeakEnd) {
				if p.BatteryMode == types.BatteryModeExport {
					foundMorningExport = true
					break
				}
			}
		}
		assert.True(t, foundMorningExport, "Expected BatteryModeExport during 07:00-09:00 morning peak when midday surplus solar refills the battery")
	})

	t.Run("PeakBatteryExport_DelayedToEndOfPeakWindow", func(t *testing.T) {
		t.Parallel()

		nyLoc, err := time.LoadLocation("America/New_York")
		require.NoError(t, err)

		// Start at 12:00 PM at the beginning of a 12:00 PM - 8:00 PM flat peak period ($0.149/kWh import & export,
		// $0.055/kWh off-peak) with afternoon solar (12:00 PM - 5:00 PM).
		// Battery starts at 51% SOC on a 27 kWh pack (10 kW max discharge).
		// Rather than dumping from 51% -> 20% at 12:00 PM, the plan must stay in BatteryModeLoad through the afternoon
		// (absorbing surplus solar and covering afternoon peak load) and delay BatteryModeExport until the end of
		// the peak period (after 6:00 PM).
		nowNoon := time.Date(2026, 10, 14, 12, 0, 0, 0, nyLoc)

		priceForHour := func(ts time.Time) types.Price {
			h := ts.Hour()
			imp := 0.055
			exp := 0.055
			if h >= 12 && h < 20 {
				imp = 0.149
				exp = 0.149
			}
			return types.Price{
				TSStart:                       ts,
				TSEnd:                         ts.Add(time.Hour),
				DollarsPerKWH:                 imp,
				SeparateGenerationCredit:      true,
				GenerationCreditDollarsPerKWH: exp,
			}
		}

		currentPrice := priceForHour(nowNoon)
		var futurePrices []types.Price
		for i := 1; i < 28; i++ {
			futurePrices = append(futurePrices, priceForHour(nowNoon.Add(time.Duration(i)*time.Hour)))
		}

		status := types.SystemStatus{
			Timestamp:             nowNoon,
			TimeLocation:          "America/New_York",
			BatteryCapacityKWH:    27.0,
			BatterySOC:            51.0,
			BatteryAboveMinSOC:    true,
			MaxBatteryChargeKW:    10.0,
			MaxBatteryDischargeKW: 10.0,
			SolarKW:               3.0,
			HomeKW:                0.5,
		}

		settings := types.Settings{
			OptimizationProfile: "balanced",
			MinBatterySOC:       20.0,
			GridChargeBatteries: true,
			GridExportSolar:     false,
			GridExportBatteries: true,
			ManageTOUSchedules:  true,
		}

		var history []types.EnergyStats
		for d := 1; d <= 7; d++ {
			dayStart := nowNoon.AddDate(0, 0, -d).Truncate(24 * time.Hour)
			for h := range 24 {
				solar := 0.0
				if h >= 9 && h < 17 {
					solar = 3.0
				}
				history = append(history, types.EnergyStats{
					TSHourStart:  dayStart.Add(time.Duration(h) * time.Hour),
					HomeKWH:      0.5,
					SolarKWH:     solar,
					TimeLocation: "America/New_York",
				})
			}
		}

		lastAction := &types.Action{
			BatteryMode: types.BatteryModeLoad,
			SolarMode:   types.SolarModeAny,
			CurrentPrice: &types.Price{
				DollarsPerKWH: 0.055,
			},
		}

		decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, history, nil, settings, lastAction)
		require.NoError(t, err)
		require.NotNil(t, plan)

		// Immediate decision at 12:00 PM must be BatteryModeLoad, NOT an early BatteryModeExport dump
		assert.Equal(t, types.BatteryModeLoad, decision.Action.BatteryMode,
			"Must remain in BatteryModeLoad at 12:00 PM rather than dumping the battery at the start of peak")

		sixPM := time.Date(2026, 10, 14, 18, 0, 0, 0, nyLoc)
		eightPM := time.Date(2026, 10, 14, 20, 0, 0, 0, nyLoc)
		foundLatePeakExport := false
		for _, p := range plan.Periods {
			if p.TSStart.Before(sixPM) && p.TSEnd.Before(sixPM.Add(time.Minute)) {
				assert.NotEqual(t, types.BatteryModeExport, p.BatteryMode,
					"Must not schedule BatteryModeExport before 6:00 PM (period %s - %s)",
					p.TSStart.Format("15:04"), p.TSEnd.Format("15:04"))
			}
			if !p.TSStart.Before(sixPM) && p.TSStart.Before(eightPM) && p.BatteryMode == types.BatteryModeExport {
				foundLatePeakExport = true
			}
		}
		assert.True(t, foundLatePeakExport,
			"Must schedule BatteryModeExport in the final hours of the peak period (6:00 PM - 8:00 PM)")
	})

	t.Run("ThreeTierTOD_ClampsExportToPostPeakReserveAndPreservesOffPeakLoad", func(t *testing.T) {
		t.Parallel()

		nyLoc, err := time.LoadLocation("America/New_York")
		require.NoError(t, err)

		// Three-tier TOD schedule modeled after Rutherford Electric TOD:
		// - Super Off-Peak (22:00 - 05:00): $0.0550/kWh import, $0.0238/kWh export, MinSOC = 40%
		// - Off-Peak (05:00 - 07:00, 09:00 - 13:00, 19:00 - 22:00): $0.1048/kWh import, $0.0238/kWh export, MinSOC = 20%
		// - On-Peak (07:00 - 09:00, 13:00 - 19:00): $0.3144/kWh import, $0.0940/kWh export, MinSOC = 5%
		priceForHour := func(ts time.Time) types.Price {
			h := ts.In(nyLoc).Hour()
			imp := 0.10481
			exp := 0.02375
			periodName := "Off-Peak"
			if h >= 22 || h < 5 {
				imp = 0.05503
				exp = 0.02375
				periodName = "Super Off-Peak"
			} else if (h >= 7 && h < 9) || (h >= 13 && h < 19) {
				imp = 0.31443
				exp = 0.0940
				periodName = "On-Peak"
			}
			return types.Price{
				TSStart:                       ts,
				TSEnd:                         ts.Add(time.Hour),
				DollarsPerKWH:                 imp,
				SeparateGenerationCredit:      true,
				GenerationCreditDollarsPerKWH: exp,
				PeriodName:                    periodName,
			}
		}

		settings := types.Settings{
			OptimizationProfile:                     "balanced",
			MinBatterySOC:                           5.0,
			GridChargeBatteries:                     true,
			GridExportSolar:                         true,
			GridExportBatteries:                     true,
			ManageTOUSchedules:                      true,
			MinBatteryExportDifferenceDollarsPerKWH: 0.02,
			MinBatterySOCPeriods: []types.MinBatterySOCPeriod{
				{UtilityPeriodName: "On-Peak", MinBatterySOC: 5},
				{UtilityPeriodName: "Off-Peak", MinBatterySOC: 20},
				{UtilityPeriodName: "Super Off-Peak", MinBatterySOC: 40},
			},
		}

		buildHistory := func(refTime time.Time) []types.EnergyStats {
			var history []types.EnergyStats
			for d := 1; d <= 7; d++ {
				dayStart := time.Date(refTime.Year(), refTime.Month(), refTime.Day(), 0, 0, 0, 0, nyLoc).AddDate(0, 0, -d)
				for h := range 24 {
					solar := 0.0
					switch h {
					case 9:
						solar = 1.5
					case 10:
						solar = 3.0
					case 11, 12, 13, 14:
						solar = 4.2
					case 15:
						solar = 3.0
					case 16:
						solar = 1.5
					}
					load := 0.8
					if h >= 19 && h < 22 {
						load = 1.5
					}
					history = append(history, types.EnergyStats{
						TSHourStart:  dayStart.Add(time.Duration(h) * time.Hour),
						HomeKWH:      load,
						SolarKWH:     solar,
						TimeLocation: "America/New_York",
					})
				}
			}
			return history
		}

		// Case 1: At 06:00 AM (Off-Peak $0.1048/kWh before 07:00-09:00 On-Peak $0.0940/kWh export),
		// battery at 90% SOC must stay in BatteryModeLoad (not Standby holding for a lower-rate export).
		t0600 := time.Date(2026, 10, 19, 6, 0, 0, 0, nyLoc)
		var future0600 []types.Price
		for i := 1; i < 28; i++ {
			future0600 = append(future0600, priceForHour(t0600.Add(time.Duration(i)*time.Hour)))
		}
		status0600 := types.SystemStatus{
			Timestamp:             t0600,
			TimeLocation:          "America/New_York",
			BatteryCapacityKWH:    13.5,
			BatterySOC:            90.0,
			BatteryAboveMinSOC:    true,
			MaxBatteryChargeKW:    6.6,
			MaxBatteryDischargeKW: 8.0,
			HomeKW:                0.8,
		}
		dec0600, plan0600, err := c.Plan(ctx, status0600, priceForHour(t0600), future0600, buildHistory(t0600), nil, settings, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeLoad, dec0600.Action.BatteryMode,
			"At 06:00 Off-Peak ($0.1048/kWh), battery must cover home load rather than entering Standby for a $0.0940/kWh export")
		assert.Empty(t, findDominatedPlanPeriods(plan0600), "Plan at 06:00 must not contain dominated Standby/Export periods")

		// Verify morning peak export in the plan is delayed to 08:00-09:00 and clamped to >= 20% (09:00 Off-Peak reserve)
		t0700 := time.Date(2026, 10, 19, 7, 0, 0, 0, nyLoc)
		t0800 := time.Date(2026, 10, 19, 8, 0, 0, 0, nyLoc)
		t0900 := time.Date(2026, 10, 19, 9, 0, 0, 0, nyLoc)
		foundMorningExport := false
		for _, p := range plan0600.Periods {
			if !p.TSStart.Before(t0700) && p.TSEnd.Before(t0800.Add(time.Minute)) {
				assert.Equal(t, types.BatteryModeLoad, p.BatteryMode,
					"Early morning peak (07:00-08:00) must stay in BatteryModeLoad before late-window export")
			}
			if !p.TSStart.Before(t0800) && p.TSStart.Before(t0900) && p.BatteryMode == types.BatteryModeExport {
				foundMorningExport = true
				assert.GreaterOrEqual(t, p.EndSOC, 19.5,
					"Morning peak export must stop at >= 20%% SOC so it does not trigger a 09:00 Off-Peak deficit recharge")
			}
		}
		assert.True(t, foundMorningExport, "Plan must schedule late-morning peak export (08:00-09:00)")

		// Case 2a: At 18:20 with $0.0940/kWh On-Peak export and $0.05503/kWh Super Off-Peak import,
		// exporting down to 55% SOC requires recharging from the grid at 22:00 ($0.05503/kWh).
		// - Under default balanced wear (MinBatteryExportDifference = 0 -> $0.0300/kWh cycle wear),
		//   90% RTE ($0.0940 * 0.90 - $0.05503 = $0.02957/kWh) minus $0.0300/kWh wear is a net loss
		//   (-$0.00043/kWh), keeping 18:20 in BatteryModeLoad.
		// - When the user lowers MinBatteryExportDifference to $0.02/kWh (below the $0.0300/kWh default),
		//   cycle wear drops to $0.0250/kWh (< $0.02957/kWh), allowing surplus export above the 19:00-22:00 Off-Peak load floor.
		t1820 := time.Date(2026, 10, 19, 18, 20, 0, 0, nyLoc)
		t1800 := time.Date(2026, 10, 19, 18, 0, 0, 0, nyLoc)
		var future1820 []types.Price
		for i := 1; i < 28; i++ {
			future1820 = append(future1820, priceForHour(t1800.Add(time.Duration(i)*time.Hour)))
		}
		status1820 := types.SystemStatus{
			Timestamp:             t1820,
			TimeLocation:          "America/New_York",
			BatteryCapacityKWH:    13.5,
			BatterySOC:            92.0,
			BatteryAboveMinSOC:    true,
			MaxBatteryChargeKW:    6.6,
			MaxBatteryDischargeKW: 8.0,
			HomeKW:                0.8,
		}
		defaultWearSettings := settings
		defaultWearSettings.MinBatteryExportDifferenceDollarsPerKWH = 0
		dec1820Default, plan1820Default, err := c.Plan(ctx, status1820, priceForHour(t1800), future1820, buildHistory(t1820), nil, defaultWearSettings, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeLoad, dec1820Default.Action.BatteryMode,
			"At 18:20 On-Peak with default balanced wear ($0.03/kWh), exporting energy that must be grid-recharged is unprofitable after 90%% RTE")
		assert.Empty(t, findDominatedPlanPeriods(plan1820Default), "Plan at 18:20 (default wear) must not contain dominated Standby/Export periods")

		dec1820, plan1820, err := c.Plan(ctx, status1820, priceForHour(t1800), future1820, buildHistory(t1820), nil, settings, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeExport, dec1820.Action.BatteryMode,
			"At 18:20 On-Peak with user-lowered MinBatteryExportDifference ($0.02/kWh), battery must export surplus above Off-Peak load")
		assert.Greater(t, dec1820.Action.ChargeToSOC, 45,
			"Evening peak export with $0.02/kWh margin must still preserve energy to cover 19:00-22:00 Off-Peak load")
		assert.Empty(t, findDominatedPlanPeriods(plan1820), "Plan at 18:20 ($0.02 margin) must not contain dominated Standby/Export periods")

		// Case 2b: When On-Peak export is $0.100/kWh (still below $0.10481/kWh Off-Peak import, but
		// profitable to recharge at $0.05503/kWh Super Off-Peak: $0.100 * 0.90 - $0.05503 = $0.03497 > $0.0300 wear):
		// - With MinBatteryExportDifference = $0.02/kWh (raw spread $0.04497 >= $0.02), BatteryModeExport
		//   is scheduled at 18:20 and clamped to ChargeToSOC > 45% to preserve 19:00-22:00 Off-Peak load.
		// - With MinBatteryExportDifference = $0.05/kWh (raw spread $0.04497 < $0.05), UnprofitableExportToGridCharge
		//   blocks exporting energy that forces a 22:00 Super Off-Peak grid charge.
		price1800HigherExp := priceForHour(t1800)
		price1800HigherExp.GenerationCreditDollarsPerKWH = 0.100
		dec1820Profitable, plan1820Profitable, err := c.Plan(ctx, status1820, price1800HigherExp, future1820, buildHistory(t1820), nil, settings, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeExport, dec1820Profitable.Action.BatteryMode,
			"At 18:20 On-Peak ($0.100/kWh export), battery must export surplus energy above 19:00-22:00 Off-Peak load requirement")
		assert.Greater(t, dec1820Profitable.Action.ChargeToSOC, 45,
			"Evening peak export ChargeToSOC must preserve energy above 20%% reserve to cover 19:00-22:00 Off-Peak load")
		assert.Empty(t, findDominatedPlanPeriods(plan1820Profitable), "Plan at 18:20 ($0.100 export) must not contain dominated Standby/Export periods")

		settingsHigherExportGate := settings
		settingsHigherExportGate.MinBatteryExportDifferenceDollarsPerKWH = 0.05
		dec1820Gated, _, err := c.Plan(ctx, status1820, price1800HigherExp, future1820, buildHistory(t1820), nil, settingsHigherExportGate, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeLoad, dec1820Gated.Action.BatteryMode,
			"When MinBatteryExportDifference ($0.05/kWh) exceeds raw export-to-grid-charge spread ($0.100 - $0.05503 = $0.045/kWh), UnprofitableExportToGridCharge must prevent export")

		// Case 3: At 19:00 (start of Off-Peak at 58% SOC) and 22:00 (start of Super Off-Peak at 20% SOC with 40% reserve):
		// - With default balanced wear ($0.03/kWh), at 22:00 it charges only above the 40% reserve (~45% SOC) to cover
		//   05:00-09:00 morning load without over-charging for unprofitable morning export.
		// - With user-lowered MinBatteryExportDifference = $0.02/kWh, at 22:00 it charges to 100% SOC to maximize
		//   profitable 07:00-09:00 On-Peak export while still landing at the 20% Off-Peak reserve by 09:00.
		t1900 := time.Date(2026, 10, 19, 19, 0, 0, 0, nyLoc)
		var future1900 []types.Price
		for i := 1; i < 28; i++ {
			future1900 = append(future1900, priceForHour(t1900.Add(time.Duration(i)*time.Hour)))
		}
		status1900 := types.SystemStatus{
			Timestamp:             t1900,
			TimeLocation:          "America/New_York",
			BatteryCapacityKWH:    13.5,
			BatterySOC:            58.0,
			BatteryAboveMinSOC:    true,
			MaxBatteryChargeKW:    6.6,
			MaxBatteryDischargeKW: 8.0,
			HomeKW:                1.5,
		}
		dec1900Default, plan1900Default, err := c.Plan(ctx, status1900, priceForHour(t1900), future1900, buildHistory(t1900), nil, defaultWearSettings, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeLoad, dec1900Default.Action.BatteryMode,
			"At 19:00 Off-Peak ($0.1048/kWh) with 58%% SOC, battery must supply home load rather than idling in Standby")

		t2200 := time.Date(2026, 10, 19, 22, 0, 0, 0, nyLoc)
		t0500Next := time.Date(2026, 10, 20, 5, 0, 0, 0, nyLoc)
		t0900Next := time.Date(2026, 10, 20, 9, 0, 0, 0, nyLoc)
		maxOvernightDefaultSOC := 0.0
		socAt0900Default := -1.0
		for _, p := range plan1900Default.Periods {
			if !p.TSStart.Before(t2200) && p.TSStart.Before(t0500Next) && p.BatteryMode == types.BatteryModeChargeAny {
				if p.EndSOC > maxOvernightDefaultSOC {
					maxOvernightDefaultSOC = p.EndSOC
				}
			}
			if p.TSStart.Equal(t0900Next) {
				socAt0900Default = p.StartSOC
			}
		}
		assert.Greater(t, maxOvernightDefaultSOC, 42.0,
			"Super Off-Peak (22:00-05:00) must recharge above the 40%% reserve target (~43%%-45%% SOC) to cover 05:00-09:00 morning load")
		assert.Less(t, maxOvernightDefaultSOC, 50.0,
			"With default $0.03/kWh wear, Super Off-Peak (22:00-05:00) must not over-charge above 50%% SOC for an unprofitable $0.0940/kWh morning export")
		assert.InDelta(t, 19.0, socAt0900Default, 1.2,
			"By 09:00 (after 07:00-09:00 On-Peak), battery must land near the 20%% Off-Peak reserve (within solar recovery tolerance)")

		dec1900, plan1900, err := c.Plan(ctx, status1900, priceForHour(t1900), future1900, buildHistory(t1900), nil, settings, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeLoad, dec1900.Action.BatteryMode)
		maxOvernightEndSOC := 0.0
		socAt0900 := -1.0
		for _, p := range plan1900.Periods {
			if !p.TSStart.Before(t2200) && p.TSStart.Before(t0500Next) && p.BatteryMode == types.BatteryModeChargeAny {
				if p.EndSOC > maxOvernightEndSOC {
					maxOvernightEndSOC = p.EndSOC
				}
			}
			if p.TSStart.Equal(t0900Next) {
				socAt0900 = p.StartSOC
			}
		}
		assert.GreaterOrEqual(t, maxOvernightEndSOC, 99.5,
			"With user-lowered MinBatteryExportDifference ($0.02/kWh), Super Off-Peak (22:00-05:00) must charge to 100%% SOC for profitable morning export")
		assert.InDelta(t, 20.0, socAt0900, 1.0,
			"By 09:00 (after 07:00-09:00 On-Peak export), battery must be at the 20%% Off-Peak reserve to leave 80%% headroom for 09:00-13:00 free Off-Peak solar (+68%% SOC)")

		// Case 4: At 07:00 AM (start of 07:00-09:00 On-Peak window) when 09:00-10:00 Off-Peak has net load
		// before 10:00 solar kicks in (producing a fractional post-peak export floor reqSOC ~ 29.1%),
		// continuous float64 targetSOC ensures BatteryModeExport is deferred to the final 08:40-09:00 peak
		// interval rather than front-loaded to 07:00-07:20 due to math.Ceil integer rounding asymmetry.
		var future0700 []types.Price
		for i := 1; i < 28; i++ {
			future0700 = append(future0700, priceForHour(t0700.Add(time.Duration(i)*time.Hour)))
		}
		historyFractionalFloor := buildHistory(t0700)
		for i := range historyFractionalFloor {
			switch historyFractionalFloor[i].TSHourStart.In(nyLoc).Hour() {
			case 9:
				historyFractionalFloor[i].HomeKWH = 1.67
				historyFractionalFloor[i].SolarKWH = 0.50
			case 11, 12:
				historyFractionalFloor[i].SolarKWH = 6.50
			}
		}
		status0700 := types.SystemStatus{
			Timestamp:             t0700,
			TimeLocation:          "America/New_York",
			BatteryCapacityKWH:    13.5,
			BatterySOC:            58.0,
			BatteryAboveMinSOC:    true,
			MaxBatteryChargeKW:    6.6,
			MaxBatteryDischargeKW: 8.0,
			HomeKW:                0.8,
		}
		dec0700, plan0700, err := c.Plan(ctx, status0700, priceForHour(t0700), future0700, historyFractionalFloor, nil, settings, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeLoad, dec0700.Action.BatteryMode,
			"At 07:00 On-Peak with 58%% SOC and a fractional post-peak floor, battery must cover load first and defer export to 08:40-09:00")
		t0840 := time.Date(2026, 10, 19, 8, 40, 0, 0, nyLoc)
		found0840Export := false
		for _, p := range plan0700.Periods {
			if !p.TSStart.Before(t0700) && p.TSEnd.Before(t0840.Add(time.Minute)) {
				assert.Equal(t, types.BatteryModeLoad, p.BatteryMode,
					"07:00-08:40 On-Peak intervals must remain in BatteryModeLoad before the 08:40-09:00 export")
			}
			if !p.TSStart.Before(t0840) && p.TSStart.Before(t0900) && p.BatteryMode == types.BatteryModeExport {
				found0840Export = true
			}
		}
		assert.True(t, found0840Export, "Plan at 07:00 must schedule surplus export in the final 08:40-09:00 peak interval")
	})

	t.Run("SmallMinBatteryExportDifference_DoesNotSubsidizeExportBelowPhysicalWear", func(t *testing.T) {
		t.Parallel()

		// Regression test: setting MinBatteryExportDifferenceDollarsPerKWH = $0.01 (smaller than
		// balanced GridChargeDegradation = $0.02) while leaving MinArbitrageDifference unset ($0.02 default)
		// must clamp batteryExportPerKWH at solarExportPerKWH ($0.005, never negative) and retain $0.02
		// gridChargePerKWH on the grid-refill step.
		// Scenario:
		// - Hour 0: Export rate = $0.08/kWh, Import rate = $0.20/kWh, Battery at 80% SOC.
		// - Hour 1: Refill import rate = $0.06/kWh (post-RTE cost = $0.06/0.90 = $0.0667/kWh).
		// - Hour 2+: Expensive load ($0.30/kWh) that requires the battery to refill at Hour 1 if it exports at Hour 0.
		// Even though the raw spread ($0.08 - $0.06 = $0.02) passes the $0.01 export gate,
		// the refill + wear cost ($0.0667 refill + $0.0222 grid-charge wear + $0.0056 export wear = $0.0944/kWh)
		// exceeds the $0.08/kWh export rate, so the DP rejects the export+refill cycle unless the user also
		// lowers MinArbitrageDifference below the post-RTE profit margin.
		loc := time.UTC
		now := time.Date(2026, 10, 19, 18, 0, 0, 0, loc)
		currentPrice := types.Price{
			TSStart:                       now,
			TSEnd:                         now.Add(time.Hour),
			DollarsPerKWH:                 0.20,
			SeparateGenerationCredit:      true,
			GenerationCreditDollarsPerKWH: 0.08,
		}
		var futurePrices []types.Price
		for h := 1; h < 24; h++ {
			ts := now.Add(time.Duration(h) * time.Hour)
			imp := 0.30
			exp := 0.02
			if h == 1 {
				imp = 0.06
			}
			futurePrices = append(futurePrices, types.Price{
				TSStart:                       ts,
				TSEnd:                         ts.Add(time.Hour),
				DollarsPerKWH:                 imp,
				SeparateGenerationCredit:      true,
				GenerationCreditDollarsPerKWH: exp,
			})
		}
		var history []types.EnergyStats
		for d := 1; d <= 7; d++ {
			dayStart := now.AddDate(0, 0, -d).Truncate(24 * time.Hour)
			for h := range 24 {
				ts := dayStart.Add(time.Duration(h) * time.Hour)
				load := 0.5
				if h >= 2 && h <= 8 {
					load = 1.5
				}
				history = append(history, types.EnergyStats{
					TSHourStart:  ts,
					HomeKWH:      load,
					SolarKWH:     0.0,
					TimeLocation: "UTC",
				})
			}
		}

		settings := types.Settings{
			MinBatterySOC:                           20.0,
			GridChargeBatteries:                     true,
			GridExportSolar:                         true,
			GridExportBatteries:                     true,
			ManageTOUSchedules:                      true,
			OptimizationProfile:                     "balanced",
			MinBatteryExportDifferenceDollarsPerKWH: 0.01,
		}
		status := types.SystemStatus{
			Timestamp:             now,
			TimeLocation:          "UTC",
			BatteryCapacityKWH:    13.5,
			BatterySOC:            80.0,
			BatteryAboveMinSOC:    true,
			MaxBatteryChargeKW:    10.0,
			MaxBatteryDischargeKW: 5.0,
			HomeKW:                0.5,
		}

		c := NewController()
		dec, planOnlyExportLow, err := c.Plan(ctx, status, currentPrice, futurePrices, history, nil, settings, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeLoad, dec.Action.BatteryMode,
			"Battery must not export at $0.08/kWh when grid refill + default $0.02 grid-charge wear exceeds $0.08/kWh")
		for _, p := range planOnlyExportLow.Periods {
			if p.TSStart.Before(now.Add(time.Hour)) {
				assert.NotEqual(t, types.BatteryModeExport, p.BatteryMode,
					"No Hour-0 interval may export when default $0.02 grid-charge wear makes export+refill unprofitable")
			}
		}

		// When the user explicitly lowers BOTH MinArbitrageDifference ($0.005) and MinBatteryExportDifference ($0.005)
		// so total cycle wear ($0.01/kWh) is below the $0.0133/kWh post-RTE cash gain, Hour 0 schedules BatteryModeExport.
		bothLowSettings := settings
		bothLowSettings.MinArbitrageDifferenceDollarsPerKWH = 0.005
		bothLowSettings.MinBatteryExportDifferenceDollarsPerKWH = 0.005
		_, planBothLow, err := c.Plan(ctx, status, currentPrice, futurePrices, history, nil, bothLowSettings, nil)
		require.NoError(t, err)
		foundHour0Export := false
		for _, p := range planBothLow.Periods {
			if p.TSStart.Before(now.Add(time.Hour)) && p.BatteryMode == types.BatteryModeExport {
				foundHour0Export = true
				break
			}
		}
		assert.True(t, foundHour0Export,
			"Hour 0 must schedule BatteryModeExport when both user-supplied margins ($0.005) lower total cycle wear below the $0.0133/kWh post-RTE profit")
	})

	t.Run("HigherFutureMinSOC_OffersStandbyToAvoidSamePriceRechargeCycle", func(t *testing.T) {
		t.Parallel()

		stepUpSettings := types.Settings{
			GridChargeBatteries: true,
			OptimizationProfile: "balanced",
			MinBatterySOC:       60.0,
		}
		// Step 0 has minSOC = 60% at $0.12/kWh; Step 1 steps up to minSOC = 75% at the same $0.12/kWh import rate.
		// When currentSOC is 72% (above 60% current minSOC, but at/below the 75% upcoming minSOC + reserve buffer),
		// blockActionStandby is allowed and expands to BatteryModeStandby so the battery can hold its 72% SOC rather than
		// discharging to 60% at $0.12/kWh and immediately recharging from the grid at $0.12/kWh in Step 1.
		timeline := []planInterval{
			{durationHours: 1.0, importRate: 0.12, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 1.5, minSOC: 60.0},
			{durationHours: 1.0, importRate: 0.12, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 1.5, minSOC: 75.0},
		}
		st := planState{
			soc:            72.0,
			energyKWH:      0.72 * 13.5,
			capacityKWH:    13.5,
			maxChargeKW:    5.0,
			maxDischargeKW: 5.0,
		}
		blocks := buildTimelineBlocks(ctx, timeline, nil, stepUpSettings, types.SystemStatus{}, nil)
		require.Len(t, blocks, 2)
		allowed := isBlockActionAllowed(0, blocks[0], blockActionChoice{actionType: blockActionStandby}, blocks, st, nil, postHorizonValuation{}, stepUpSettings, types.SystemStatus{}, timeline, nil)
		assert.True(t, allowed, "Must allow blockActionStandby when upcoming minSOC is higher")
		actions := expandBlockAction(nil, nil, blocks[0], blockActionChoice{actionType: blockActionStandby}, st, timeline, nil, stepUpSettings, types.SystemStatus{}, nil, nil)
		require.NotEmpty(t, actions)
		assert.Equal(t, types.BatteryModeStandby, actions[0].batteryMode)
	})

	t.Run("MinArbitrageDifference_GatesArbitrageCandidateWithoutBlockingReserveCharge", func(t *testing.T) {
		t.Parallel()

		// Off-peak $0.10/kWh -> Peak $0.125/kWh: raw spread is $0.125 - $0.10 = $0.025/kWh,
		// which exceeds balanced GridChargeDegradation ($0.02/kWh) but is below MinArbitrageDifference ($0.03/kWh).
		arbSettings := types.Settings{
			GridChargeBatteries:                 true,
			OptimizationProfile:                 "balanced",
			MinBatterySOC:                       20.0,
			MinArbitrageDifferenceDollarsPerKWH: 0.03,
		}
		timeline := []planInterval{
			{durationHours: 1.0, importRate: 0.10, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 0.5, minSOC: 20.0},
			{durationHours: 1.0, importRate: 0.125, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 2.0, minSOC: 20.0},
		}
		blocks := buildTimelineBlocks(ctx, timeline, nil, arbSettings, types.SystemStatus{}, nil)
		require.Len(t, blocks, 2)

		// Above reserve with sufficient energy to survive peak (50% SOC -> ~30% > 20% minSOC):
		// true arbitrage candidate must be suppressed because spread ($0.025) < $0.03 MinArbitrageDifference.
		aboveReserveState := planState{
			soc:            50.0,
			energyKWH:      0.50 * 13.5,
			capacityKWH:    13.5,
			maxChargeKW:    5.0,
			maxDischargeKW: 5.0,
		}
		allowedAbove := isBlockActionAllowed(0, blocks[0], blockActionChoice{actionType: blockActionCharge, targetSOC: 100.0}, blocks, aboveReserveState, nil, postHorizonValuation{}, arbSettings, types.SystemStatus{}, timeline, nil)
		assert.False(t, allowedAbove, "Must not allow true arbitrage Charge when battery survives peak and spread is below MinArbitrageDifferenceDollarsPerKWH")

		// Above reserve right now (25% SOC), but 2.5 kWh of cumulative load will drain the battery below 20% minSOC
		// during the upcoming peak block: deficit-avoidance charge must be allowed because spread ($0.025) >= $0.02 GridChargeDegradation.
		deficitAheadState := aboveReserveState
		deficitAheadState.soc = 25.0
		deficitAheadState.energyKWH = 0.25 * 13.5
		allowedDeficitAhead := isBlockActionAllowed(0, blocks[0], blockActionChoice{actionType: blockActionCharge, targetSOC: 100.0}, blocks, deficitAheadState, nil, postHorizonValuation{}, arbSettings, types.SystemStatus{}, timeline, nil)
		assert.True(t, allowedDeficitAhead, "Must allow deficit-avoidance Charge when battery will hit minSOC during peak and spread clears GridChargeDegradation")

		// Below reserve (10% SOC < 20% minSOC): reserve recovery candidate must still be offered
		belowReserveState := aboveReserveState
		belowReserveState.soc = 10.0
		belowReserveState.energyKWH = 0.10 * 13.5
		allowedBelow := isBlockActionAllowed(0, blocks[0], blockActionChoice{actionType: blockActionCharge, targetSOC: 20.0}, blocks, belowReserveState, nil, postHorizonValuation{}, arbSettings, types.SystemStatus{}, timeline, nil)
		assert.True(t, allowedBelow, "Must allow reserve charge when below minSOC regardless of MinArbitrageDifferenceDollarsPerKWH")

		actions := expandBlockAction(nil, nil, blocks[0], blockActionChoice{actionType: blockActionCharge, targetSOC: 20.0}, belowReserveState, timeline, nil, arbSettings, types.SystemStatus{}, nil, nil)
		require.NotEmpty(t, actions)
		assert.Equal(t, types.BatteryModeChargeAny, actions[0].batteryMode)
		assert.InDelta(t, 20.0, actions[0].targetSOC, 0.01)

		// Narrow spread ($0.10 -> $0.115 = $0.015/kWh, below balanced GridChargeDegradation = $0.02/kWh):
		// - Disallowed when MinArbitrageDifference is unset (0 -> $0.02 default).
		// - Allowed when user explicitly lowers MinArbitrageDifference to $0.01/kWh.
		narrowTimeline := []planInterval{
			{durationHours: 1.0, importRate: 0.10, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 0.5, minSOC: 20.0},
			{durationHours: 1.0, importRate: 0.115, exportRate: 0.04, batteryExportRate: 0.04, loadKWH: 2.0, minSOC: 20.0},
		}
		defaultArbSettings := arbSettings
		defaultArbSettings.MinArbitrageDifferenceDollarsPerKWH = 0
		narrowBlocks := buildTimelineBlocks(ctx, narrowTimeline, nil, defaultArbSettings, types.SystemStatus{}, nil)
		require.Len(t, narrowBlocks, 2)
		assert.False(t, isBlockActionAllowed(0, narrowBlocks[0], blockActionChoice{actionType: blockActionCharge, targetSOC: 100.0}, narrowBlocks, aboveReserveState, nil, postHorizonValuation{}, defaultArbSettings, types.SystemStatus{}, narrowTimeline, nil),
			"Must reject $0.015/kWh arbitrage spread under default $0.02/kWh balanced threshold")

		lowArbSettings := arbSettings
		lowArbSettings.MinArbitrageDifferenceDollarsPerKWH = 0.01
		assert.True(t, isBlockActionAllowed(0, narrowBlocks[0], blockActionChoice{actionType: blockActionCharge, targetSOC: 100.0}, narrowBlocks, aboveReserveState, nil, postHorizonValuation{}, lowArbSettings, types.SystemStatus{}, narrowTimeline, nil),
			"Must allow $0.015/kWh arbitrage spread when user lowers MinArbitrageDifference to $0.01/kWh")
	})

	t.Run("ReserveDeficitCheaperLookahead_CapsWaitAt40MinutesAndChecksWindowStart", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		c := NewController()
		chiLoc, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)

		// Subcase A: Descending prices every 20 minutes ($0.160 -> $0.120 -> $0.080 -> $0.040).
		// Without a cumulative deficit wait cap, the planner would stay in deficit across all 3 steps (60 minutes).
		// With the 20-minute (chargeCompletionBufferDuration) cap, the plan can wait at most 1 step (20 minutes)
		// before being forced to start charging in step 1.
		t0100 := time.Date(2026, 10, 20, 1, 0, 0, 0, chiLoc)
		settings := types.Settings{
			OptimizationProfile: "balanced",
			MinBatterySOC:       10.0,
			GridChargeBatteries: true,
			MinBatterySOCPeriods: []types.MinBatterySOCPeriod{
				{Hours: []types.UtilityHourPeriod{{HourStart: 1, HourEnd: 6}}, MinBatterySOC: 50},
			},
		}
		timeline := []planInterval{
			{startTime: t0100, endTime: t0100.Add(20 * time.Minute), durationHours: 20.0 / 60.0, importRate: 0.160, exportRate: 0.020, batteryExportRate: 0.020, loadKWH: 0.3, minSOC: 50.0, price: types.Price{TSStart: t0100, TSEnd: t0100.Add(time.Hour), DollarsPerKWH: 0.160}},
			{startTime: t0100.Add(20 * time.Minute), endTime: t0100.Add(40 * time.Minute), durationHours: 20.0 / 60.0, importRate: 0.120, exportRate: 0.020, batteryExportRate: 0.020, loadKWH: 0.3, minSOC: 50.0, price: types.Price{TSStart: t0100, TSEnd: t0100.Add(time.Hour), DollarsPerKWH: 0.120}},
			{startTime: t0100.Add(40 * time.Minute), endTime: t0100.Add(60 * time.Minute), durationHours: 20.0 / 60.0, importRate: 0.080, exportRate: 0.020, batteryExportRate: 0.020, loadKWH: 0.3, minSOC: 50.0, price: types.Price{TSStart: t0100, TSEnd: t0100.Add(time.Hour), DollarsPerKWH: 0.080}},
			{startTime: t0100.Add(60 * time.Minute), endTime: t0100.Add(80 * time.Minute), durationHours: 20.0 / 60.0, importRate: 0.040, exportRate: 0.020, batteryExportRate: 0.020, loadKWH: 0.3, minSOC: 50.0, price: types.Price{TSStart: t0100.Add(time.Hour), TSEnd: t0100.Add(2 * time.Hour), DollarsPerKWH: 0.040}},
		}
		initial := planState{
			time:           t0100,
			energyKWH:      4.05,
			soc:            30.0,
			capacityKWH:    13.5,
			maxChargeKW:    5.0,
			maxDischargeKW: 5.0,
		}
		status0100 := types.SystemStatus{
			Timestamp:          t0100,
			TimeLocation:       "America/Chicago",
			BatteryCapacityKWH: 13.5,
			BatterySOC:         30.0,
		}
		vppEvents := extractVPPAnchors(t0100, status0100, settings)
		postHorizon := c.buildPostHorizonValuation(timeline, nil, settings, status0100, nil)
		pathAtStart := c.searchOptimalPlanBlocks(ctx, timeline, initial, vppEvents, postHorizon, settings, status0100, nil, nil)
		if assert.Len(t, pathAtStart.actions, 4) {
			assert.Equal(t, types.BatteryModeChargeAny, pathAtStart.actions[1].batteryMode,
				"After waiting 20 minutes (step 0) for a cheaper rate, step 1 must begin recharging even if later steps are cheaper still")
		}

		// Subcase B: Last action was already in a reserve deficit (SOC 30% < ReserveSOC 50%) and chose not to charge.
		// Even though the next interval is cheaper ($0.040 vs $0.060), computeInitialDeficitWait detects that lastAction
		// already deferred charging during a deficit and forces immediate charging at step 0.
		t0145 := time.Date(2026, 10, 20, 1, 45, 0, 0, chiLoc)
		timeline0145 := []planInterval{
			{startTime: t0145, endTime: t0145.Add(15 * time.Minute), durationHours: 15.0 / 60.0, importRate: 0.060, exportRate: 0.020, batteryExportRate: 0.020, loadKWH: 0.25, minSOC: 50.0, price: types.Price{TSStart: t0100, TSEnd: t0100.Add(time.Hour), DollarsPerKWH: 0.060}},
			{startTime: t0145.Add(15 * time.Minute), endTime: t0145.Add(35 * time.Minute), durationHours: 20.0 / 60.0, importRate: 0.040, exportRate: 0.020, batteryExportRate: 0.020, loadKWH: 0.30, minSOC: 50.0, price: types.Price{TSStart: t0100.Add(time.Hour), TSEnd: t0100.Add(2 * time.Hour), DollarsPerKWH: 0.040}},
		}
		initial0145 := initial
		initial0145.time = t0145
		status0145 := status0100
		status0145.Timestamp = t0145
		lastActDeficit := &types.Action{
			Timestamp:    t0145.Add(-20 * time.Minute),
			BatteryMode:  types.BatteryModeStandby,
			ReserveSOC:   50.0,
			SystemStatus: types.SystemStatus{BatterySOC: 30.0},
		}
		pathAt0145 := c.searchOptimalPlanBlocks(ctx, timeline0145, initial0145, vppEvents, postHorizon, settings, status0145, lastActDeficit, nil)
		if assert.NotEmpty(t, pathAt0145.actions) {
			assert.Equal(t, types.BatteryModeChargeAny, pathAt0145.actions[0].batteryMode,
				"When lastAction was already in reserve deficit without charging, step 0 must charge immediately rather than delaying again")
		}
	})

	t.Run("VPPDeficitSOC_DirectCalculation", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
		lowState := planState{
			soc:         20.0,
			capacityKWH: 13.5,
			maxChargeKW: 5.0,
			time:        now,
		}
		disabledState := lowState
		disabledState.chargingDisabled = true

		// Directly verify calculateVPPDeficitScore returns 0 when gridChargeBatteries is false
		score := calculateVPPDeficitSOC(lowState, lowState, now.Add(time.Hour), 0.95, false, nil)
		assert.Equal(t, 0, score)

		// Directly verify calculateVPPDeficitScore returns 0 when chargingDisabled is true
		scoreDisabled := calculateVPPDeficitSOC(disabledState, lowState, now.Add(time.Hour), 0.95, true, nil)
		assert.Equal(t, 0, scoreDisabled)

		// When grid charging is enabled and battery has a deficit from physically reachable target,
		// deficit score equals ceil(targetSOC - candidateState.soc).
		candStateDeficit := lowState
		candStateDeficit.soc = 20.0
		// Max charge energy in 1 hr: 5 kW * 1h * 0.95 = 4.75 kWh = 35.185% -> reachable target = 55.185%
		// Deficit = 55.185 - 20 = 35.185 -> ceil = 36
		scoreDeficit := calculateVPPDeficitSOC(lowState, candStateDeficit, now.Add(time.Hour), 0.95, true, nil)
		assert.Equal(t, 36, scoreDeficit)

		// With a cold-derated chargeRateModel (2.5 kW at 2°C instead of 5 kW nameplate), reachable target drops to 37.59% -> deficit = 18.
		coldState := lowState
		coldState.chargeRateModel = BatteryChargeRateModel{
			Learned:    true,
			BinsKW:     [5]float64{2.0, 2.5, 4.0, 5.0, 5.0},
			WarmBaseKW: 5.0,
		}
		coldTL := []planInterval{{
			startTime:     now,
			endTime:       now.Add(time.Hour),
			durationHours: 1.0,
			tempMin6hC:    2.0,
			hasTempMin6h:  true,
		}}
		scoreCold := calculateVPPDeficitSOC(coldState, candStateDeficit, now.Add(time.Hour), 0.95, true, coldTL)
		assert.Equal(t, 18, scoreCold)
	})

	t.Run("EversourceRate7_SolarChargesOffPeakAndExportsExcessAtEndOfPeakToReserveFloor", func(t *testing.T) {
		t.Parallel()

		nyLoc, err := time.LoadLocation("America/New_York")
		require.NoError(t, err)

		// Eversource CT Rate 7:
		// - Off-Peak (20:00 - 12:00): $0.20754/kWh import, $0.20254/kWh export, MinSOC = 50%
		// - On-Peak (12:00 - 20:00): $0.29982/kWh import, $0.29482/kWh export, MinSOC = 25%
		// Grid-charging at Off-Peak to export at On-Peak has a raw spread of
		// $0.29482 - $0.20754 = $0.08728/kWh, which is below MinBatteryExportDifference = $0.09/kWh.
		// Therefore:
		// 1. At 11:00 AM (with 85% SOC from morning solar, above the ~68% SOC needed for peak load + 50% off-peak reserve),
		//    the planner must NOT grid-charge to 100% for battery export, instead charging from free surplus solar.
		// 2. During 12:00 PM - 5:00 PM On-Peak, the planner runs DirectSolarExport (BatteryModeLoad + SolarModeExport).
		// 3. At 7:00 PM (end of On-Peak), the planner exports excess solar-charged battery energy down to the
		//    upcoming 8:00 PM 50% Off-Peak reserve floor (never below 50%, avoiding any 8:00 PM recovery grid charge).
		priceForHour := func(ts time.Time) types.Price {
			h := ts.In(nyLoc).Hour()
			imp := 0.20754
			exp := 0.20254
			periodName := "Off-Peak"
			if h >= 12 && h < 20 {
				imp = 0.29982
				exp = 0.29482
				periodName = "On-Peak"
			}
			return types.Price{
				TSStart:                       ts,
				TSEnd:                         ts.Add(time.Hour),
				DollarsPerKWH:                 imp,
				SeparateGenerationCredit:      true,
				GenerationCreditDollarsPerKWH: exp,
				PeriodName:                    periodName,
			}
		}

		t1100 := time.Date(2026, 10, 15, 11, 0, 0, 0, nyLoc)
		var future1100 []types.Price
		for i := 1; i < 28; i++ {
			future1100 = append(future1100, priceForHour(t1100.Add(time.Duration(i)*time.Hour)))
		}
		var history []types.EnergyStats
		for d := 1; d <= 7; d++ {
			dayStart := time.Date(t1100.Year(), t1100.Month(), t1100.Day(), 0, 0, 0, 0, nyLoc).AddDate(0, 0, -d)
			for h := range 24 {
				solar := 0.0
				if h >= 8 && h < 17 {
					solar = 6.0
				}
				history = append(history, types.EnergyStats{
					TSHourStart:  dayStart.Add(time.Duration(h) * time.Hour),
					HomeKWH:      0.5,
					SolarKWH:     solar,
					TimeLocation: "America/New_York",
				})
			}
		}

		settings := types.Settings{
			OptimizationProfile:                     "balanced",
			MinBatterySOC:                           25.0,
			GridChargeBatteries:                     true,
			GridExportSolar:                         true,
			GridExportBatteries:                     true,
			ManageTOUSchedules:                      true,
			MinArbitrageDifferenceDollarsPerKWH:     0.03,
			MinBatteryExportDifferenceDollarsPerKWH: 0.09,
			MinBatterySOCPeriods: []types.MinBatterySOCPeriod{
				{UtilityPeriodName: "Off-Peak", MinBatterySOC: 50},
				{UtilityPeriodName: "On-Peak", MinBatterySOC: 25},
			},
		}

		status1100 := types.SystemStatus{
			Timestamp:             t1100,
			TimeLocation:          "America/New_York",
			BatteryCapacityKWH:    30.0,
			BatterySOC:            68.0,
			BatteryAboveMinSOC:    true,
			MaxBatteryChargeKW:    16.0,
			MaxBatteryDischargeKW: 20.0,
			HomeKW:                0.5,
			SolarKW:               6.0,
		}

		dec1100, plan1100, err := c.Plan(ctx, status1100, priceForHour(t1100), future1100, history, nil, settings, nil)
		require.NoError(t, err)
		assert.NotEqual(t, types.BatteryModeChargeAny, dec1100.Action.BatteryMode,
			"At 11:00 AM with 68%% SOC, must not grid-charge for battery export when spread ($0.0873/kWh) < MinBatteryExportDifference ($0.09/kWh)")

		t1200 := time.Date(2026, 10, 15, 12, 0, 0, 0, nyLoc)
		t1600 := time.Date(2026, 10, 15, 16, 0, 0, 0, nyLoc)
		t1900 := time.Date(2026, 10, 15, 19, 0, 0, 0, nyLoc)
		t2000 := time.Date(2026, 10, 15, 20, 0, 0, 0, nyLoc)
		sawDirectSolarExport := false
		saw7PMBatteryExport := false
		minEndSOCBefore8PM := 100.0
		for _, p := range plan1100.Periods {
			if !p.TSStart.Before(t1200) && p.TSStart.Before(t1600) && p.SolarMode == types.SolarModeExport {
				sawDirectSolarExport = true
			}
			if !p.TSStart.Before(t1900) && p.TSStart.Before(t2000) && p.BatteryMode == types.BatteryModeExport {
				saw7PMBatteryExport = true
			}
			if !p.TSStart.Before(t1900) && !p.TSEnd.After(t2000) && p.EndSOC < minEndSOCBefore8PM {
				minEndSOCBefore8PM = p.EndSOC
			}
			if !p.TSStart.Before(t2000) && p.TSStart.Before(t2000.Add(2*time.Hour)) {
				assert.NotEqual(t, types.BatteryModeChargeAny, p.BatteryMode,
					"Must not trigger an 8:00 PM recovery grid charge after 7:00 PM battery export")
			}
		}
		assert.True(t, sawDirectSolarExport, "Must schedule DirectSolarExport during sunny On-Peak hours")
		assert.True(t, saw7PMBatteryExport, "Must export excess solar-charged battery energy during the final hour of On-Peak (7:00 PM - 8:00 PM)")
		assert.GreaterOrEqual(t, minEndSOCBefore8PM, 49.5, "7:00 PM battery export must stop at the 50%% Off-Peak reserve floor")

		// 4. Early morning (06:40 AM) with flat 20% MinSOC, light solar, and SOC just above reserve (21.5%):
		// When MinBatteryExportDifference is $0.09/kWh (> $0.0873/kWh spread), the planner must discharge in
		// BatteryModeLoad (sufficientBattery) rather than holding in Standby (arbitrageHoldExport) while importing
		// from the grid to save energy for a single-interval end-of-peak export to 20.0%.
		t0640 := time.Date(2026, 10, 15, 6, 40, 0, 0, nyLoc)
		t0600 := time.Date(2026, 10, 15, 6, 0, 0, 0, nyLoc)
		var future0640 []types.Price
		for i := 1; i < 28; i++ {
			future0640 = append(future0640, priceForHour(t0600.Add(time.Duration(i)*time.Hour)))
		}
		var fallHistory []types.EnergyStats
		for d := 1; d <= 7; d++ {
			dayStart := time.Date(t0640.Year(), t0640.Month(), t0640.Day(), 0, 0, 0, 0, nyLoc).AddDate(0, 0, -d)
			for h := range 24 {
				solar := 0.0
				switch h {
				case 8:
					solar = 0.6
				case 9:
					solar = 1.3
				case 10:
					solar = 1.7
				case 11:
					solar = 2.5
				case 12, 13:
					solar = 1.6
				case 14, 15:
					solar = 0.9
				case 16:
					solar = 0.2
				}
				fallHistory = append(fallHistory, types.EnergyStats{
					TSHourStart:  dayStart.Add(time.Duration(h) * time.Hour),
					HomeKWH:      0.6,
					SolarKWH:     solar,
					TimeLocation: "America/New_York",
				})
			}
		}
		flat20Settings := settings
		flat20Settings.MinBatterySOC = 20.0
		// Raise MinArbitrageDifference above the $0.0923/kWh import spread so the test isolates
		// HoldThenCheaperExport ($0.0873/kWh export spread < $0.09/kWh ExportMargin) rather than
		// triggering a small profitable pre-charge for the $0.2998/kWh On-Peak load deficit.
		flat20Settings.MinArbitrageDifferenceDollarsPerKWH = 0.10
		flat20Settings.MinBatterySOCPeriods = []types.MinBatterySOCPeriod{
			{UtilityPeriodName: "Off-Peak", MinBatterySOC: 20},
			{UtilityPeriodName: "On-Peak", MinBatterySOC: 20},
		}
		status0640 := status1100
		status0640.Timestamp = t0640
		status0640.BatterySOC = 21.5
		status0640.HomeKW = 1.0
		status0640.SolarKW = 0.0

		dec0640, _, err := c.Plan(ctx, status0640, priceForHour(t0600), future0640, fallHistory, nil, flat20Settings, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeLoad, dec0640.Action.BatteryMode,
			"At 06:40 AM with 21.5%% SOC and ExportMargin=$0.09, must discharge in BatteryModeLoad rather than holding in Standby for a $0.2948 export")
		assert.Equal(t, types.ActionReasonSufficientBattery, dec0640.Action.Reason)
	})

	t.Run("HighReserveThinSpreadDiscoversSmallDeficitChargeInPass1", func(t *testing.T) {
		// Regression for high-reserve (50% MinSOC) site on a thin TOU spread (e.g. $0.2075 -> $0.2998)
		// where peak deficit only needs ~65% SOC (~15% above reserve). Previously Pass 1 only tested
		// {50%, 75%, 100%}, so 75% overcharged enough to lose to baseline and Pass 2 never ran.
		nyLoc, err := time.LoadLocation("America/New_York")
		require.NoError(t, err)
		t1000 := time.Date(2026, 12, 11, 10, 0, 0, 0, nyLoc)

		priceAt := func(ts time.Time) types.Price {
			hr := ts.In(nyLoc).Hour()
			imp, exp, name := 0.2075, 0.2025, "Off-Peak"
			if hr >= 12 && hr < 20 {
				imp, exp, name = 0.2998, 0.2948, "On-Peak"
			}
			return types.Price{
				TSStart:                       ts,
				TSEnd:                         ts.Add(time.Hour),
				DollarsPerKWH:                 imp,
				SeparateGenerationCredit:      true,
				GenerationCreditDollarsPerKWH: exp,
				PeriodName:                    name,
			}
		}
		var future []types.Price
		for i := 1; i < 28; i++ {
			future = append(future, priceAt(t1000.Add(time.Duration(i)*time.Hour)))
		}
		// 7 days of steady 0.65 kWh/hr home load and zero solar -> 8h peak needs ~5.2 kWh (~17% of 30 kWh -> ~67% SOC).
		var hist []types.EnergyStats
		for d := 1; d <= 7; d++ {
			day := time.Date(t1000.Year(), t1000.Month(), t1000.Day(), 0, 0, 0, 0, nyLoc).AddDate(0, 0, -d)
			for h := range 24 {
				hist = append(hist, types.EnergyStats{
					TSHourStart:  day.Add(time.Duration(h) * time.Hour),
					HomeKWH:      0.65,
					TimeLocation: "America/New_York",
				})
			}
		}
		settings := types.Settings{
			OptimizationProfile: "balanced",
			MinBatterySOC:       50.0,
			GridChargeBatteries: true,
			GridExportSolar:     false,
			GridExportBatteries: false,
			ManageTOUSchedules:  true,
		}
		status := types.SystemStatus{
			Timestamp:             t1000,
			TimeLocation:          "America/New_York",
			BatteryCapacityKWH:    30.0,
			BatterySOC:            50.5,
			BatteryAboveMinSOC:    true,
			MaxBatteryChargeKW:    16.0,
			MaxBatteryDischargeKW: 20.0,
			HomeKW:                0.65,
		}
		_, plan, err := c.Plan(ctx, status, priceAt(t1000), future, hist, nil, settings, nil)
		require.NoError(t, err)
		sawPrePeakCharge := false
		for _, p := range plan.Periods {
			if p.TSStart.Before(t1000.Add(2*time.Hour)) && p.BatteryMode == types.BatteryModeChargeAny {
				sawPrePeakCharge = true
				break
			}
		}
		assert.True(t, sawPrePeakCharge, "Pass 1 must discover small pre-peak deficit charge above 50%% reserve on thin TOU spread")
	})
}

func BenchmarkSearchOptimalPlanBlocks(b *testing.B) {
	c := NewController()
	ctx := context.Background()
	now := time.Date(2026, 7, 20, 8, 0, 0, 0, time.UTC)

	b.Run("TOUPeak", func(b *testing.B) {
		timeline := make([]planInterval, 24)
		for i := range 24 {
			tStep := now.Add(time.Duration(i) * time.Hour)
			rate := 0.08
			if i >= 9 && i <= 12 {
				rate = 0.45 // peak
			}
			timeline[i] = planInterval{
				startTime:         tStep,
				endTime:           tStep.Add(time.Hour),
				durationHours:     1.0,
				importRate:        rate,
				exportRate:        0.05,
				batteryExportRate: 0.05,
				loadKWH:           1.5,
				solarKWH:          0.0,
				minSOC:            20.0,
			}
		}

		initialState := planState{
			energyKWH:   13.5 * 0.5,
			soc:         50.0,
			capacityKWH: 13.5,
		}

		status := types.SystemStatus{
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50.0,
		}

		settings := types.Settings{
			MinBatterySOC:       20,
			GridChargeBatteries: true,
		}

		b.ResetTimer()
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = c.searchOptimalPlanBlocks(ctx, timeline, initialState, nil, postHorizonValuation{}, settings, status, nil, nil)
		}
	})

	b.Run("DynamicTariffSolarReserveStepUp", func(b *testing.B) {
		// 72 x 20-minute intervals (24h horizon) with dynamic hourly rates, midday solar exports,
		// afternoon/evening peak spike, and a post-peak reserve step-up from 20% to 50% SOC.
		hourlyImport := [24]float64{
			0.072, 0.068, 0.085, 0.110, // 08:00-12:00 morning valley & shoulder
			0.135, 0.148, 0.162, 0.195, // 12:00-16:00 sunny afternoon ramp
			0.340, 0.420, 0.390, 0.280, // 16:00-20:00 evening peak spike
			0.140, 0.115, 0.095, 0.082, // 20:00-00:00 post-peak (50% reserve step-up)
			0.064, 0.058, 0.055, 0.060, // 00:00-04:00 overnight valley (50% reserve)
			0.075, 0.098, 0.145, 0.180, // 04:00-08:00 morning ramp
		}
		timeline := make([]planInterval, 72)
		for i := range 72 {
			tStep := now.Add(time.Duration(i*20) * time.Minute)
			hourIdx := i / 3
			hourOfDay := tStep.Hour()
			imp := hourlyImport[hourIdx]
			exp := max(0.03, imp-0.035)
			var solarKWH float64
			if hourOfDay >= 9 && hourOfDay < 17 {
				solarKWH = 1.6 // 4.8 kW daytime solar
			}
			loadKWH := 0.45
			if hourOfDay >= 17 && hourOfDay < 22 {
				loadKWH = 0.95
			}
			minSOC := 20.0
			if hourOfDay >= 20 || hourOfDay < 6 {
				minSOC = 50.0
			}
			timeline[i] = planInterval{
				startTime:         tStep,
				endTime:           tStep.Add(20 * time.Minute),
				durationHours:     1.0 / 3.0,
				importRate:        imp,
				exportRate:        exp,
				batteryExportRate: exp,
				loadKWH:           loadKWH,
				solarKWH:          solarKWH,
				minSOC:            minSOC,
			}
		}

		initialState := planState{
			time:           now,
			energyKWH:      27.0 * 0.35,
			soc:            35.0,
			capacityKWH:    27.0,
			maxChargeKW:    10.0,
			maxDischargeKW: 10.0,
			planStartTime:  now,
		}

		status := types.SystemStatus{
			Timestamp:             now,
			BatteryCapacityKWH:    27.0,
			BatterySOC:            35.0,
			BatteryAboveMinSOC:    true,
			MaxBatteryChargeKW:    10.0,
			MaxBatteryDischargeKW: 10.0,
		}

		settings := types.Settings{
			OptimizationProfile: "balanced",
			MinBatterySOC:       20.0,
			GridChargeBatteries: true,
			GridExportSolar:     true,
			GridExportBatteries: true,
			ManageTOUSchedules:  true,
			MinBatterySOCPeriods: []types.MinBatterySOCPeriod{
				{
					Hours:         []types.UtilityHourPeriod{{HourStart: 20, HourEnd: 6}},
					MinBatterySOC: 50.0,
				},
			},
		}

		postHorizon := postHorizonValuation{knownPostHorizonRate: 0.16}

		b.ResetTimer()
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = c.searchOptimalPlanBlocks(ctx, timeline, initialState, nil, postHorizon, settings, status, nil, nil)
		}
	})
}
