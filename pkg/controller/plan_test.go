package controller

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBuildPlanningTimeline tests the timeline construction, midnight synthesis,
// price alignment, and load/solar model integration.
func TestBuildPlanningTimeline(t *testing.T) {
	t.Parallel()

	chicagoLoc, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)

	now := time.Date(2026, 6, 15, 10, 15, 0, 0, chicagoLoc)

	c := NewController()
	ctx := context.Background()

	t.Run("ContiguousHourlyPrices_BuildsFullHorizon", func(t *testing.T) {
		t.Parallel()

		currentPrice := types.Price{
			TSStart:              time.Date(2026, 6, 15, 10, 0, 0, 0, chicagoLoc),
			TSEnd:                time.Date(2026, 6, 15, 11, 0, 0, 0, chicagoLoc),
			DollarsPerKWH:        0.08,
			GridUseDollarsPerKWH: 0.04,
		}

		var futurePrices []types.Price
		for h := 11; h < 34; h++ {
			day := 15
			hour := h
			if hour >= 24 {
				day = 16
				hour -= 24
			}
			futurePrices = append(futurePrices, types.Price{
				TSStart:              time.Date(2026, 6, day, hour, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 6, day, hour+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        0.10,
				GridUseDollarsPerKWH: 0.04,
			})
		}

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50,
			TimeLocation:       "America/Chicago",
		}

		settings := types.Settings{
			MinBatterySOC: 20,
		}

		timeline, simParams, _, err := c.buildPlanningTimeline(ctx, now, currentPrice, futurePrices, nil, nil, settings, status, nil)
		require.NoError(t, err)
		require.NotEmpty(t, timeline)
		assert.Equal(t, "none", simParams.DetectedShift)

		// With >=40m interval splitting, now (10:15) to top of hour (11:00) is 45m (>= 40m), splitting off 20m at 10:35
		assert.Equal(t, now, timeline[0].startTime)
		assert.Equal(t, time.Date(2026, 6, 15, 10, 35, 0, 0, chicagoLoc), timeline[0].endTime)
		assert.InDelta(t, 20.0/60.0, timeline[0].durationHours, 0.01)

		// Remaining 10:35 to 11:00 is 25m (< 40m)
		if len(timeline) > 1 {
			assert.InDelta(t, 25.0/60.0, timeline[1].durationHours, 0.01)
			assert.Equal(t, time.Date(2026, 6, 15, 10, 35, 0, 0, chicagoLoc), timeline[1].startTime)
			assert.Equal(t, time.Date(2026, 6, 15, 11, 0, 0, 0, chicagoLoc), timeline[1].endTime)
		}
		// Subsequent intervals should be 20-minute blocks (:20, :40, :00)
		if len(timeline) > 2 {
			assert.InDelta(t, 20.0/60.0, timeline[2].durationHours, 0.01)
			assert.Equal(t, time.Date(2026, 6, 15, 11, 0, 0, 0, chicagoLoc), timeline[2].startTime)
			assert.Equal(t, time.Date(2026, 6, 15, 11, 20, 0, 0, chicagoLoc), timeline[2].endTime)
		}
		if len(timeline) > 3 {
			assert.InDelta(t, 20.0/60.0, timeline[3].durationHours, 0.01)
			assert.Equal(t, time.Date(2026, 6, 15, 11, 20, 0, 0, chicagoLoc), timeline[3].startTime)
			assert.Equal(t, time.Date(2026, 6, 15, 11, 40, 0, 0, chicagoLoc), timeline[3].endTime)
		}
	})

	t.Run("RateSplitsHourDownTheMiddle_BuildsTwo30MinuteIntervals", func(t *testing.T) {
		t.Parallel()

		startHour := time.Date(2026, 6, 15, 14, 0, 0, 0, chicagoLoc)
		// 14:00 to 14:30 is $0.10, 14:30 to 15:00 is $0.40 (rate splits hour down the middle)
		halfHourPrice1 := types.Price{
			TSStart:       startHour,
			TSEnd:         startHour.Add(30 * time.Minute),
			DollarsPerKWH: 0.10,
		}
		future30MinPrices := []types.Price{
			{
				TSStart:       startHour.Add(30 * time.Minute),
				TSEnd:         startHour.Add(60 * time.Minute),
				DollarsPerKWH: 0.40,
			},
			{
				TSStart:       startHour.Add(60 * time.Minute),
				TSEnd:         startHour.Add(5 * time.Hour),
				DollarsPerKWH: 0.15,
			},
		}

		timeline, _, _, err := c.buildPlanningTimeline(ctx, startHour, halfHourPrice1, future30MinPrices, nil, nil, types.Settings{MinBatterySOC: 20}, types.SystemStatus{BatteryCapacityKWH: 13.5}, nil)
		require.NoError(t, err)
		require.True(t, len(timeline) >= 2)

		// Hour 14:00 must be split into exactly 2 thirty-minute evaluations
		assert.Equal(t, startHour, timeline[0].startTime)
		assert.Equal(t, startHour.Add(30*time.Minute), timeline[0].endTime)
		assert.InDelta(t, 0.5, timeline[0].durationHours, 0.01)

		assert.Equal(t, startHour.Add(30*time.Minute), timeline[1].startTime)
		assert.Equal(t, startHour.Add(60*time.Minute), timeline[1].endTime)
		assert.InDelta(t, 0.5, timeline[1].durationHours, 0.01)
	})

	t.Run("RateSplitsAt45Minutes_SplitsLongSegment", func(t *testing.T) {
		t.Parallel()

		startHour := time.Date(2026, 6, 15, 14, 0, 0, 0, chicagoLoc)
		// Rate splits at :45 (14:00 to 14:45 is $0.10, 14:45 to 15:00 is $0.50)
		rate45Price := types.Price{
			TSStart:       startHour,
			TSEnd:         startHour.Add(45 * time.Minute),
			DollarsPerKWH: 0.10,
		}
		futurePrices := []types.Price{
			{
				TSStart:       startHour.Add(45 * time.Minute),
				TSEnd:         startHour.Add(60 * time.Minute),
				DollarsPerKWH: 0.50,
			},
			{
				TSStart:       startHour.Add(60 * time.Minute),
				TSEnd:         startHour.Add(5 * time.Hour),
				DollarsPerKWH: 0.15,
			},
		}

		timeline, _, _, err := c.buildPlanningTimeline(ctx, startHour, rate45Price, futurePrices, nil, nil, types.Settings{MinBatterySOC: 20}, types.SystemStatus{BatteryCapacityKWH: 13.5}, nil)
		require.NoError(t, err)
		require.True(t, len(timeline) >= 3)

		// 14:00 to 14:45 is 45m (>= 40m), so it chops off 20m into 14:00-14:20 (20m) and 14:20-14:45 (25m) intervals
		assert.Equal(t, startHour, timeline[0].startTime)
		assert.Equal(t, startHour.Add(20*time.Minute), timeline[0].endTime)
		assert.InDelta(t, 20.0/60.0, timeline[0].durationHours, 0.01)

		assert.Equal(t, startHour.Add(20*time.Minute), timeline[1].startTime)
		assert.Equal(t, startHour.Add(45*time.Minute), timeline[1].endTime)
		assert.InDelta(t, 25.0/60.0, timeline[1].durationHours, 0.01)

		assert.Equal(t, startHour.Add(45*time.Minute), timeline[2].startTime)
		assert.Equal(t, startHour.Add(60*time.Minute), timeline[2].endTime)
		assert.InDelta(t, 15.0/60.0, timeline[2].durationHours, 0.01)
	})

	t.Run("ShortInterval_MergesWhenSamePriceAndUnder40Minutes", func(t *testing.T) {
		t.Parallel()

		// Run at 10:55 (5m before hour top) with uniform price continuing through 18:00
		runTime := time.Date(2026, 6, 15, 10, 55, 0, 0, chicagoLoc)
		currentPrice := types.Price{
			TSStart:       time.Date(2026, 6, 15, 10, 0, 0, 0, chicagoLoc),
			TSEnd:         time.Date(2026, 6, 15, 18, 0, 0, 0, chicagoLoc),
			DollarsPerKWH: 0.10,
		}

		timeline, _, _, err := c.buildPlanningTimeline(ctx, runTime, currentPrice, nil, nil, nil, types.Settings{MinBatterySOC: 20}, types.SystemStatus{BatteryCapacityKWH: 13.5}, nil)
		require.NoError(t, err)
		require.NotEmpty(t, timeline)

		// 10:55 to 11:00 is 5m (< 10m). Price continues to 18:00, so it merges with 11:00-11:20 -> 10:55 to 11:20 (25m <= 40m)
		assert.Equal(t, runTime, timeline[0].startTime)
		assert.Equal(t, time.Date(2026, 6, 15, 11, 20, 0, 0, chicagoLoc), timeline[0].endTime)
		assert.InDelta(t, 25.0/60.0, timeline[0].durationHours, 0.01)
	})

	t.Run("ShortInterval_DoesNotMergeAcrossVPPEventBoundary", func(t *testing.T) {
		t.Parallel()

		// Run at 10:55 (5m before hour top) with uniform price continuing through 18:00,
		// but a VPP event starts at 11:00.
		runTime := time.Date(2026, 6, 15, 10, 55, 0, 0, chicagoLoc)
		currentPrice := types.Price{
			TSStart:       time.Date(2026, 6, 15, 10, 0, 0, 0, chicagoLoc),
			TSEnd:         time.Date(2026, 6, 15, 18, 0, 0, 0, chicagoLoc),
			DollarsPerKWH: 0.10,
		}
		status := types.SystemStatus{
			BatteryCapacityKWH: 13.5,
			VPPEvents: []types.VPPEvent{
				{
					TSStart:       time.Date(2026, 6, 15, 11, 0, 0, 0, chicagoLoc),
					TSEnd:         time.Date(2026, 6, 15, 13, 0, 0, 0, chicagoLoc),
					DollarsPerKWH: 2.0,
				},
			},
		}

		vppSettings := types.Settings{MinBatterySOC: 20}
		vppEvents := extractVPPAnchors(runTime, status, vppSettings)
		timeline, _, _, err := c.buildPlanningTimeline(ctx, runTime, currentPrice, nil, nil, nil, vppSettings, status, vppEvents)
		require.NoError(t, err)
		require.NotEmpty(t, timeline)

		// 10:55 to 11:00 is 5m (< 10m). Although price is unchanged, 11:00 is a VPP event boundary so it must NOT merge across it.
		assert.Equal(t, runTime, timeline[0].startTime)
		assert.Equal(t, time.Date(2026, 6, 15, 11, 0, 0, 0, chicagoLoc), timeline[0].endTime)
		assert.InDelta(t, 5.0/60.0, timeline[0].durationHours, 0.01)
	})

	t.Run("ShortInterval_DoesNotMergeAcrossUpcomingPriceChange", func(t *testing.T) {
		t.Parallel()

		// Run at 10:55 (5m before hour top) where current price ends at 11:00 and next price begins at 11:00
		runTime := time.Date(2026, 6, 15, 10, 55, 0, 0, chicagoLoc)
		currentPrice := types.Price{
			TSStart:       time.Date(2026, 6, 15, 10, 0, 0, 0, chicagoLoc),
			TSEnd:         time.Date(2026, 6, 15, 11, 0, 0, 0, chicagoLoc),
			DollarsPerKWH: 0.10,
		}
		futurePrices := []types.Price{
			{
				TSStart:       time.Date(2026, 6, 15, 11, 0, 0, 0, chicagoLoc),
				TSEnd:         time.Date(2026, 6, 15, 15, 0, 0, 0, chicagoLoc),
				DollarsPerKWH: 0.40,
			},
		}

		timeline, _, _, err := c.buildPlanningTimeline(ctx, runTime, currentPrice, futurePrices, nil, nil, types.Settings{MinBatterySOC: 20}, types.SystemStatus{BatteryCapacityKWH: 13.5}, nil)
		require.NoError(t, err)
		require.NotEmpty(t, timeline)

		// 10:55 to 11:00 is 5m (< 10m). It must NOT merge across the 11:00 price boundary into the 11:00-15:00 period.
		assert.Equal(t, runTime, timeline[0].startTime)
		assert.Equal(t, time.Date(2026, 6, 15, 11, 0, 0, 0, chicagoLoc), timeline[0].endTime)
		assert.InDelta(t, 5.0/60.0, timeline[0].durationHours, 0.01)
	})

	t.Run("ShortInterval_MergesAcrossConsecutiveHourlyPriceStructsWithSameRate", func(t *testing.T) {
		t.Parallel()

		// Run at 10:55 (5m before hour top) where current price ends at 11:00 and next hourly price struct
		// begins at 11:00 with the exact same import rate, export rate, and minSOC.
		runTime := time.Date(2026, 6, 15, 10, 55, 0, 0, chicagoLoc)
		currentPrice := types.Price{
			TSStart:       time.Date(2026, 6, 15, 10, 0, 0, 0, chicagoLoc),
			TSEnd:         time.Date(2026, 6, 15, 11, 0, 0, 0, chicagoLoc),
			DollarsPerKWH: 0.10,
		}
		futurePrices := []types.Price{
			{
				TSStart:       time.Date(2026, 6, 15, 11, 0, 0, 0, chicagoLoc),
				TSEnd:         time.Date(2026, 6, 15, 15, 0, 0, 0, chicagoLoc),
				DollarsPerKWH: 0.10,
			},
		}

		timeline, _, _, err := c.buildPlanningTimeline(ctx, runTime, currentPrice, futurePrices, nil, nil, types.Settings{MinBatterySOC: 20}, types.SystemStatus{BatteryCapacityKWH: 13.5}, nil)
		require.NoError(t, err)
		require.NotEmpty(t, timeline)

		// 10:55 to 11:00 is 5m (< 10m). Since rate/minSOC do not change at 11:00, it merges with 11:00-11:20 -> 10:55 to 11:20 (25m)
		assert.Equal(t, runTime, timeline[0].startTime)
		assert.Equal(t, time.Date(2026, 6, 15, 11, 20, 0, 0, chicagoLoc), timeline[0].endTime)
		assert.InDelta(t, 25.0/60.0, timeline[0].durationHours, 0.01)
	})

	t.Run("ComEdMidnightTruncation_PlansOverAvailableHours", func(t *testing.T) {
		t.Parallel()

		// Prices truncate at midnight (10:15 to midnight = 13.75 hours ahead, >= 4h minimum)
		currentPrice := types.Price{
			TSStart:              time.Date(2026, 6, 15, 10, 0, 0, 0, chicagoLoc),
			TSEnd:                time.Date(2026, 6, 15, 11, 0, 0, 0, chicagoLoc),
			DollarsPerKWH:        0.07,
			GridUseDollarsPerKWH: 0.04,
		}

		var futurePrices []types.Price
		for h := 11; h < 24; h++ {
			futurePrices = append(futurePrices, types.Price{
				TSStart:              time.Date(2026, 6, 15, h, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 6, 15, h+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        0.09,
				GridUseDollarsPerKWH: 0.04,
			})
		}

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50,
			TimeLocation:       "America/Chicago",
		}

		settings := types.Settings{
			MinBatterySOC: 20,
		}

		timeline, _, _, err := c.buildPlanningTimeline(ctx, now, currentPrice, futurePrices, nil, nil, settings, status, nil)
		require.NoError(t, err)

		// Timeline should plan over available hours up to midnight without synthesizing fake future prices
		lastInterval := timeline[len(timeline)-1]
		assert.Equal(t, time.Date(2026, 6, 16, 0, 0, 0, 0, chicagoLoc), lastInterval.endTime,
			"timeline should end at midnight without synthesizing past known prices")
	})

	t.Run("InsufficientHorizon_ErrorsOut", func(t *testing.T) {
		t.Parallel()

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50,
			TimeLocation:       "America/Chicago",
		}
		settings := types.Settings{
			MinBatterySOC: 20,
		}

		// Only 2 hours of pricing data (now 10:15 to 12:00) < 4h minimum
		shortPrice := types.Price{
			TSStart:       time.Date(2026, 6, 15, 10, 0, 0, 0, chicagoLoc),
			TSEnd:         time.Date(2026, 6, 15, 11, 0, 0, 0, chicagoLoc),
			DollarsPerKWH: 0.10,
		}
		shortFuture := []types.Price{
			{
				TSStart:       time.Date(2026, 6, 15, 11, 0, 0, 0, chicagoLoc),
				TSEnd:         time.Date(2026, 6, 15, 12, 0, 0, 0, chicagoLoc),
				DollarsPerKWH: 0.12,
			},
		}

		timeline, _, _, err := c.buildPlanningTimeline(ctx, now, shortPrice, shortFuture, nil, nil, settings, status, nil)
		assert.Error(t, err)
		assert.Nil(t, timeline)
		assert.ErrorContains(t, err, "insufficient pricing horizon")
	})

	t.Run("MissingPricesFallback_ErrorsOut", func(t *testing.T) {
		t.Parallel()

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50,
			TimeLocation:       "America/Chicago",
		}
		settings := types.Settings{
			MinBatterySOC: 20,
		}

		// Empty prices
		timeline, _, _, err := c.buildPlanningTimeline(ctx, now, types.Price{}, nil, nil, nil, settings, status, nil)
		assert.Error(t, err)
		assert.Nil(t, timeline)
		assert.ErrorContains(t, err, "insufficient pricing horizon")
	})

	t.Run("VPPEventBoundary_SplitsIntervalsCleanly", func(t *testing.T) {
		t.Parallel()

		currentPrice := types.Price{
			TSStart:              time.Date(2026, 6, 15, 14, 0, 0, 0, chicagoLoc),
			TSEnd:                time.Date(2026, 6, 15, 15, 0, 0, 0, chicagoLoc),
			DollarsPerKWH:        0.10,
			GridUseDollarsPerKWH: 0.04,
		}
		futurePrices := []types.Price{
			{
				TSStart:              time.Date(2026, 6, 15, 15, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 6, 15, 16, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        0.12,
				GridUseDollarsPerKWH: 0.04,
			},
			{
				TSStart:              time.Date(2026, 6, 15, 16, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 6, 15, 17, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        0.14,
				GridUseDollarsPerKWH: 0.04,
			},
			{
				TSStart:              time.Date(2026, 6, 15, 17, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 6, 15, 18, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        0.14,
				GridUseDollarsPerKWH: 0.04,
			},
			{
				TSStart:              time.Date(2026, 6, 15, 18, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 6, 15, 19, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        0.10,
				GridUseDollarsPerKWH: 0.04,
			},
		}

		vppStart := time.Date(2026, 6, 15, 16, 30, 0, 0, chicagoLoc)
		vppEnd := time.Date(2026, 6, 15, 18, 30, 0, 0, chicagoLoc)
		status := types.SystemStatus{
			Timestamp:          time.Date(2026, 6, 15, 14, 0, 0, 0, chicagoLoc),
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50,
			TimeLocation:       "America/Chicago",
			VPPEvents: []types.VPPEvent{
				{
					TSStart:   vppStart,
					TSEnd:     vppEnd,
					VPPSoc:    20,
					Mandatory: true,
				},
			},
		}

		vppSettings := types.Settings{MinBatterySOC: 20}
		vppEvents := extractVPPAnchors(status.Timestamp, status, vppSettings)
		timeline, _, _, err := c.buildPlanningTimeline(ctx, status.Timestamp, currentPrice, futurePrices, nil, nil, vppSettings, status, vppEvents)
		require.NoError(t, err)

		// Verify that an interval boundary cleanly matches VPP prep deadline (14:30) and VPP start (16:30)
		has1430Boundary := false
		has1630Boundary := false
		deadline1430 := vppStart.Add(-2 * time.Hour)
		for _, interval := range timeline {
			if interval.endTime.Equal(deadline1430) {
				has1430Boundary = true
			}
			if interval.endTime.Equal(vppStart) {
				has1630Boundary = true
			}
		}
		assert.True(t, has1430Boundary, "Timeline must split at VPP prep deadline (14:30)")
		assert.True(t, has1630Boundary, "Timeline must split at VPP event start (16:30)")
	})

	t.Run("ZeroPrice_PreservedWithoutFallback", func(t *testing.T) {
		t.Parallel()

		zeroPrice := types.Price{
			TSStart:              time.Date(2026, 6, 15, 10, 0, 0, 0, chicagoLoc),
			TSEnd:                time.Date(2026, 6, 15, 11, 0, 0, 0, chicagoLoc),
			DollarsPerKWH:        0.0,
			GridUseDollarsPerKWH: 0.0,
		}

		var futurePrices []types.Price
		for h := 11; h < 15; h++ {
			futurePrices = append(futurePrices, types.Price{
				TSStart:              time.Date(2026, 6, 15, h, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 6, 15, h+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        0.0,
				GridUseDollarsPerKWH: 0.0,
			})
		}

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50,
			TimeLocation:       "America/Chicago",
		}

		timeline, _, _, err := c.buildPlanningTimeline(ctx, now, zeroPrice, futurePrices, nil, nil, types.Settings{MinBatterySOC: 20}, status, nil)
		require.NoError(t, err)
		require.NotEmpty(t, timeline)
		assert.Equal(t, 0.0, timeline[0].importRate, "Zero price (e.g. Texas Free Nights) must be preserved as 0.0 without artificial fallback")
		assert.Equal(t, 0.0, timeline[1].importRate, "Future zero price must also be preserved as 0.0")
	})

	t.Run("ExportCredit_SameForSolarAndBattery_NotZeroedForNEM", func(t *testing.T) {
		t.Parallel()

		nem2Settings := types.Settings{
			GridExportBatteries: true,
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "nem2",
			},
		}

		peakPrice := types.Price{
			TSStart:       now,
			TSEnd:         now.Add(time.Hour),
			DollarsPerKWH: 0.65, // Peak retail rate
		}

		credit := peakPrice.ExportRateDollars(nem2Settings, nil)
		assert.Equal(t, 0.65, credit, "Export credit must reflect tariff value and not be zeroed out for NEM")

		// BatteryModeExport / blockActionExport is gated when ManageTOUSchedules is false
		block := timelineBlock{startIdx: 0, endIdx: 0, minExportRate: credit, maxExportRate: credit, minBatteryExportRate: credit, maxBatteryExportRate: credit, avgImportRate: 0.65, minSOC: 20}
		timeline := []planInterval{{startTime: now, endTime: now.Add(time.Hour), importRate: 0.65, exportRate: credit, batteryExportRate: credit, minSOC: 20}}
		allowed := isBlockActionAllowed(
			0,
			block,
			blockActionChoice{actionType: blockActionExport},
			[]timelineBlock{block},
			planState{energyKWH: 10.0, soc: 80.0, capacityKWH: 13.5},
			nil,
			postHorizonValuation{},
			nem2Settings,
			types.SystemStatus{},
			timeline,
			nil,
		)
		assert.False(t, allowed, "blockActionExport is gated when ManageTOUSchedules is false")
	})

	t.Run("NetMeteringRider_NegativeAdjustment_PreservesNegativeRate", func(t *testing.T) {
		t.Parallel()

		nemSettings := types.Settings{
			GridExportSolar: true,
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringCredits: true,
			},
		}

		riderPrice := types.Price{
			TSStart:                           now,
			TSEnd:                             now.Add(time.Hour),
			DollarsPerKWH:                     0.02,
			GridUseDollarsPerKWH:              0.01,
			GenerationAdjustmentDollarsPerKWH: -0.0402, // Negative rider
		}

		credit := riderPrice.ExportRateDollars(nemSettings, []types.Price{riderPrice})
		assert.InDelta(t, -0.0102, credit, 0.0001, "Tariff charging for surplus export must preserve negative export credit to enable curtailment")
	})

	t.Run("OverlappingNowPrice_PrioritizesNowPrice", func(t *testing.T) {
		t.Parallel()

		runNow := time.Date(2026, 6, 15, 14, 15, 0, 0, chicagoLoc)
		currentPrice := types.Price{
			TSStart:              runNow,
			TSEnd:                runNow.Add(15 * time.Minute), // 14:15 - 14:30
			DollarsPerKWH:        0.35,
			GridUseDollarsPerKWH: 0.05,
		}

		// Future prices has an hourly block covering 14:00 - 15:00 at cheap price
		var futurePrices []types.Price
		futurePrices = append(futurePrices, types.Price{
			TSStart:              time.Date(2026, 6, 15, 14, 0, 0, 0, chicagoLoc),
			TSEnd:                time.Date(2026, 6, 15, 15, 0, 0, 0, chicagoLoc),
			DollarsPerKWH:        0.05,
			GridUseDollarsPerKWH: 0.05,
		})
		for h := 15; h < 24; h++ {
			futurePrices = append(futurePrices, types.Price{
				TSStart:              time.Date(2026, 6, 15, h, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 6, 15, h+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        0.10,
				GridUseDollarsPerKWH: 0.05,
			})
		}

		status := types.SystemStatus{
			Timestamp:          runNow,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50,
			TimeLocation:       "America/Chicago",
		}

		timeline, _, _, err := c.buildPlanningTimeline(ctx, runNow, currentPrice, futurePrices, nil, nil, types.Settings{MinBatterySOC: 20}, status, nil)
		require.NoError(t, err)
		require.NotEmpty(t, timeline)

		// First interval must use the real-time nowPrice (0.35 + 0.05 = 0.40), not the future price (0.05 + 0.05 = 0.10)
		assert.Equal(t, runNow, timeline[0].startTime)
		assert.Equal(t, runNow.Add(15*time.Minute), timeline[0].endTime)
		assert.InDelta(t, 0.40, timeline[0].importRate, 0.001)
	})

	t.Run("UpcomingPriceStart_ClampsIntervalEnd", func(t *testing.T) {
		t.Parallel()

		runNow := time.Date(2026, 6, 15, 14, 0, 0, 0, chicagoLoc)
		currentPrice := types.Price{
			TSStart:              runNow,
			TSEnd:                runNow.Add(time.Hour), // 14:00 - 15:00
			DollarsPerKWH:        0.10,
			GridUseDollarsPerKWH: 0.05,
		}

		// Sub-hourly price starting at 14:20
		futurePrices := []types.Price{
			{
				TSStart:              time.Date(2026, 6, 15, 14, 20, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 6, 15, 15, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        0.45,
				GridUseDollarsPerKWH: 0.05,
			},
		}
		for h := 15; h < 24; h++ {
			futurePrices = append(futurePrices, types.Price{
				TSStart:              time.Date(2026, 6, 15, h, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 6, 15, h+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        0.10,
				GridUseDollarsPerKWH: 0.05,
			})
		}

		status := types.SystemStatus{
			Timestamp:          runNow,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50,
			TimeLocation:       "America/Chicago",
		}

		timeline, _, _, err := c.buildPlanningTimeline(ctx, runNow, currentPrice, futurePrices, nil, nil, types.Settings{MinBatterySOC: 20}, status, nil)
		require.NoError(t, err)
		require.NotEmpty(t, timeline)

		// First interval must be clamped to 14:20 because the sub-hourly price starts then
		assert.Equal(t, runNow, timeline[0].startTime)
		assert.Equal(t, time.Date(2026, 6, 15, 14, 20, 0, 0, chicagoLoc), timeline[0].endTime)
		assert.InDelta(t, 0.15, timeline[0].importRate, 0.001)

		// Second interval starts at 14:20 with the higher rate (0.45 + 0.05 = 0.50)
		assert.Equal(t, time.Date(2026, 6, 15, 14, 20, 0, 0, chicagoLoc), timeline[1].startTime)
		assert.InDelta(t, 0.50, timeline[1].importRate, 0.001)
	})

	t.Run("SolarCapacityBufferMinutes_ShiftsSolarProfile", func(t *testing.T) {
		t.Parallel()

		// Run at 00:00 so all subsequent intervals in the day are projected without immediate telemetry override
		runNow := time.Date(2026, 6, 15, 0, 0, 0, 0, chicagoLoc)
		currentPrice := types.Price{
			TSStart:       runNow,
			TSEnd:         runNow.Add(time.Hour),
			DollarsPerKWH: 0.10,
		}
		var futurePrices []types.Price
		for h := 1; h < 24; h++ {
			futurePrices = append(futurePrices, types.Price{
				TSStart:       time.Date(2026, 6, 15, h, 0, 0, 0, chicagoLoc),
				TSEnd:         time.Date(2026, 6, 15, h+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH: 0.10,
			})
		}

		// Generate 14 days of solar history:
		// Hour 9: 2.0 kWh, Hour 10: 4.0 kWh, Hour 14: 6.0 kWh, Hour 15: 4.0 kWh
		var history []types.EnergyStats
		for d := 1; d <= 14; d++ {
			day := runNow.Add(time.Duration(-d*24) * time.Hour)
			for h := range 24 {
				solar := 0.0
				switch h {
				case 9:
					solar = 2.0
				case 10:
					solar = 4.0
				case 14:
					solar = 6.0
				case 15:
					solar = 4.0
				}
				history = append(history, types.EnergyStats{
					TSHourStart: time.Date(day.Year(), day.Month(), day.Day(), h, 0, 0, 0, chicagoLoc),
					SolarKWH:    solar,
					HomeKWH:     1.0,
				})
			}
		}

		status := types.SystemStatus{
			Timestamp:          runNow,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50,
			TimeLocation:       "America/Chicago",
		}

		// Aggressive (0 min buffer)
		timelineAgg, _, _, err := c.buildPlanningTimeline(ctx, runNow, currentPrice, futurePrices, history, nil, types.Settings{
			OptimizationProfile: "aggressive",
		}, status, nil)
		require.NoError(t, err)

		// Balanced (15 min buffer)
		timelineBal, _, _, err := c.buildPlanningTimeline(ctx, runNow, currentPrice, futurePrices, history, nil, types.Settings{
			OptimizationProfile: "balanced",
		}, status, nil)
		require.NoError(t, err)

		// Conservative (30 min buffer)
		timelineCons, _, _, err := c.buildPlanningTimeline(ctx, runNow, currentPrice, futurePrices, history, nil, types.Settings{
			OptimizationProfile: "conservative",
		}, status, nil)
		require.NoError(t, err)

		// Find interval starting at 10:00 (duration 20m = 1/3 hr)
		// Aggressive (0m shift): 4.0 * (20/60) = 1.333 kWh
		// Balanced (0m shift): 4.0 * (20/60) = 1.333 kWh
		// Conservative (20m shift): ((2/3)*4.0 + (1/3)*2.0) = 3.333 kWh/hr -> 3.333 * (20/60) = 1.111 kWh
		var intAgg10, intBal10, intCons10 *planInterval
		for i := range timelineAgg {
			if timelineAgg[i].startTime.Hour() == 10 && timelineAgg[i].startTime.Minute() == 0 {
				intAgg10 = &timelineAgg[i]
				break
			}
		}
		for i := range timelineBal {
			if timelineBal[i].startTime.Hour() == 10 && timelineBal[i].startTime.Minute() == 0 {
				intBal10 = &timelineBal[i]
				break
			}
		}
		for i := range timelineCons {
			if timelineCons[i].startTime.Hour() == 10 && timelineCons[i].startTime.Minute() == 0 {
				intCons10 = &timelineCons[i]
				break
			}
		}

		require.NotNil(t, intAgg10)
		require.NotNil(t, intBal10)
		require.NotNil(t, intCons10)

		assert.InDelta(t, 4.0*(20.0/60.0), intAgg10.solarKWH, 0.05, "aggressive should have unshifted solar at hour 10")
		assert.InDelta(t, 4.0*(20.0/60.0), intBal10.solarKWH, 0.05, "balanced should have unshifted solar at hour 10")
		assert.InDelta(t, (10.0/3.0)*(20.0/60.0), intCons10.solarKWH, 0.05, "conservative should have 20m shifted solar at hour 10")

		// In afternoon at Hour 15 (Hour 14 is 6.0, Hour 15 is 4.0, peak solar is hour 14):
		// Buffer is only applied in morning ramp up to peak solar (h <= peakSolarHour).
		// Afternoon hours remain unshifted at the true forecast (4.0 * 20/60).
		var intCons15 *planInterval
		for i := range timelineCons {
			if timelineCons[i].startTime.Hour() == 15 && timelineCons[i].startTime.Minute() == 0 {
				intCons15 = &timelineCons[i]
				break
			}
		}
		require.NotNil(t, intCons15)
		assert.InDelta(t, 4.0*(20.0/60.0), intCons15.solarKWH, 0.05, "conservative should keep unshifted solar in afternoon after peak solar")
	})

	t.Run("DepressedLiveSolar_DepressesNextTwoPeriods", func(t *testing.T) {
		t.Parallel()

		runNow := time.Date(2026, 6, 15, 12, 0, 0, 0, chicagoLoc)
		currentPrice := types.Price{
			TSStart:       runNow,
			TSEnd:         runNow.Add(time.Hour),
			DollarsPerKWH: 0.10,
		}
		var futurePrices []types.Price
		for h := 13; h < 24; h++ {
			futurePrices = append(futurePrices, types.Price{
				TSStart:       time.Date(2026, 6, 15, h, 0, 0, 0, chicagoLoc),
				TSEnd:         time.Date(2026, 6, 15, h+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH: 0.10,
			})
		}

		// 14 days of history with 0.6 kWh at hour 7, 3.0 kWh at hour 8, and 6.0 kWh at hours 12 and 13
		var history []types.EnergyStats
		for d := 1; d <= 14; d++ {
			day := runNow.Add(time.Duration(-d*24) * time.Hour)
			for h := range 24 {
				solar := 0.0
				switch h {
				case 7:
					solar = 0.6
				case 8:
					solar = 3.0
				case 12, 13:
					solar = 6.0
				}
				history = append(history, types.EnergyStats{
					TSHourStart: time.Date(day.Year(), day.Month(), day.Day(), h, 0, 0, 0, chicagoLoc),
					SolarKWH:    solar,
					HomeKWH:     1.0,
				})
			}
		}

		// 1. Live solar at 12:00 is 1.2 kW (< 25% of 6.0 kW predicted at idx == 0)
		status := types.SystemStatus{
			Timestamp:          runNow,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50,
			SolarKW:            1.2,
			TimeLocation:       "America/Chicago",
		}

		timeline, _, _, err := c.buildPlanningTimeline(ctx, runNow, currentPrice, futurePrices, history, nil, types.Settings{
			OptimizationProfile: "aggressive",
		}, status, nil)
		require.NoError(t, err)
		if assert.GreaterOrEqual(t, len(timeline), 4) {
			// idx 0 (12:00-12:20), idx 1 (12:20-12:40), idx 2 (12:40-13:00) should all be depressed to 1.2 kW * (1/3 h) = 0.4 kWh
			assert.InDelta(t, 1.2*(20.0/60.0), timeline[0].solarKWH, 0.05)
			assert.InDelta(t, 1.2*(20.0/60.0), timeline[1].solarKWH, 0.05)
			assert.InDelta(t, 1.2*(20.0/60.0), timeline[2].solarKWH, 0.05)
			// idx 3 (13:00-13:20) should return to normal predicted solar: 6.0 kW * (1/3 h) = 2.0 kWh
			assert.InDelta(t, 6.0*(20.0/60.0), timeline[3].solarKWH, 0.05)
		}

		// 2. Morning ramp at 07:45 AM: live solar is 0.60 kW (100% of hour 7's 0.60 kW forecast, NOT depressed),
		// while hour 8's forecast is 3.00 kW (> 4x 0.60 kW). Intervals idx 1 (08:00-08:20) and idx 2 (08:20-08:40)
		// must NOT be depressed to 0.60 kW.
		morningNow := time.Date(2026, 6, 15, 7, 45, 0, 0, chicagoLoc)
		morningPrice := types.Price{
			TSStart:       time.Date(2026, 6, 15, 7, 0, 0, 0, chicagoLoc),
			TSEnd:         time.Date(2026, 6, 15, 8, 0, 0, 0, chicagoLoc),
			DollarsPerKWH: 0.10,
		}
		var morningFuturePrices []types.Price
		for h := 8; h < 20; h++ {
			morningFuturePrices = append(morningFuturePrices, types.Price{
				TSStart:       time.Date(2026, 6, 15, h, 0, 0, 0, chicagoLoc),
				TSEnd:         time.Date(2026, 6, 15, h+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH: 0.10,
			})
		}
		morningStatus := types.SystemStatus{
			Timestamp:          morningNow,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50,
			SolarKW:            0.60,
			TimeLocation:       "America/Chicago",
		}
		morningTimeline, _, _, err := c.buildPlanningTimeline(ctx, morningNow, morningPrice, morningFuturePrices, history, nil, types.Settings{
			OptimizationProfile: "aggressive",
		}, morningStatus, nil)
		require.NoError(t, err)
		if assert.GreaterOrEqual(t, len(morningTimeline), 3) {
			// idx 0 (07:45-08:00, 15m): 0.60 kW * 0.25h = 0.15 kWh
			assert.InDelta(t, 0.60*0.25, morningTimeline[0].solarKWH, 0.02)
			// idx 1 (08:00-08:20, 20m) and idx 2 (08:20-08:40, 20m): must remain at hour 8's 3.0 kW * (1/3h) = 1.0 kWh
			assert.InDelta(t, 3.0*(20.0/60.0), morningTimeline[1].solarKWH, 0.05)
			assert.InDelta(t, 3.0*(20.0/60.0), morningTimeline[2].solarKWH, 0.05)
		}
	})

	t.Run("FlexiblePostPeakHorizon_ExtendsPastDay2PeakIntoOffPeakValley", func(t *testing.T) {
		t.Parallel()

		// TOU tariff with Peak 14:00-19:00 ($0.45/kWh) and Off-Peak ($0.10/kWh) otherwise.
		// Case 1: now = 16:00 Day 1 (mid-peak) with 36h of prices -> defaultEnd (16:00 Day 2) lands mid-peak,
		// so buildPlanningTimeline extends the horizon to 20:00 Day 2 (1 hour after Day 2's 14:00-19:00 Peak).
		priceForHour := func(ts time.Time) types.Price {
			h := ts.Hour()
			rate := 0.10
			if h >= 14 && h < 19 {
				rate = 0.45
			}
			return types.Price{
				TSStart:       ts,
				TSEnd:         ts.Add(time.Hour),
				DollarsPerKWH: rate,
			}
		}

		t1600 := time.Date(2026, 6, 15, 16, 0, 0, 0, chicagoLoc)
		var future1600 []types.Price
		for i := 1; i < 36; i++ {
			future1600 = append(future1600, priceForHour(t1600.Add(time.Duration(i)*time.Hour)))
		}
		status1600 := types.SystemStatus{
			Timestamp:          t1600,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50,
			TimeLocation:       "America/Chicago",
		}
		tl1600, _, model1600, err := c.buildPlanningTimeline(ctx, t1600, priceForHour(t1600), future1600, nil, nil, types.Settings{MinBatterySOC: 20}, status1600, nil)
		require.NoError(t, err)
		require.NotEmpty(t, tl1600)
		expectedEnd1600 := time.Date(2026, 6, 16, 20, 0, 0, 0, chicagoLoc)
		assert.Equal(t, expectedEnd1600, tl1600[len(tl1600)-1].endTime,
			"When 24h lands mid-peak (16:00 Day 2), horizon must extend to 1 hour after Peak (20:00 Day 2 = 28h)")
		ph1600 := c.buildPostHorizonValuation(tl1600, future1600, types.Settings{MinBatterySOC: 20}, status1600, model1600)
		assert.InDelta(t, 0.10, ph1600.knownPostHorizonRate, 0.001,
			"Post-horizon valuation after extending past Day 2 Peak must see purely Off-Peak ($0.10/kWh) rates")

		// Case 2: now = 11:00 Day 1 (within 4h before Peak) with 36h of prices -> defaultEnd (11:00 Day 2) is 3h before
		// Day 2's 14:00-19:00 Peak, so horizon extends to 20:00 Day 2 (29h) rather than ending right before Peak.
		t1100 := time.Date(2026, 6, 15, 11, 0, 0, 0, chicagoLoc)
		var future1100 []types.Price
		for i := 1; i < 36; i++ {
			future1100 = append(future1100, priceForHour(t1100.Add(time.Duration(i)*time.Hour)))
		}
		status1100 := types.SystemStatus{
			Timestamp:          t1100,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50,
			TimeLocation:       "America/Chicago",
		}
		tl1100, _, _, err := c.buildPlanningTimeline(ctx, t1100, priceForHour(t1100), future1100, nil, nil, types.Settings{MinBatterySOC: 20}, status1100, nil)
		require.NoError(t, err)
		require.NotEmpty(t, tl1100)
		assert.Equal(t, expectedEnd1600, tl1100[len(tl1100)-1].endTime,
			"When 24h lands within 4h before Day 2 Peak (11:00 Day 2), horizon must extend to 20:00 Day 2 (29h)")

		// Case 3: now = 21:00 Day 1 (already in post-peak Off-Peak valley) -> defaultEnd (21:00 Day 2) is 2h after Peak
		// and 17h before Day 3 Peak, so horizon remains at 24h (21:00 Day 2).
		t2100 := time.Date(2026, 6, 15, 21, 0, 0, 0, chicagoLoc)
		var future2100 []types.Price
		for i := 1; i < 36; i++ {
			future2100 = append(future2100, priceForHour(t2100.Add(time.Duration(i)*time.Hour)))
		}
		status2100 := types.SystemStatus{
			Timestamp:          t2100,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50,
			TimeLocation:       "America/Chicago",
		}
		tl2100, _, _, err := c.buildPlanningTimeline(ctx, t2100, priceForHour(t2100), future2100, nil, nil, types.Settings{MinBatterySOC: 20}, status2100, nil)
		require.NoError(t, err)
		require.NotEmpty(t, tl2100)
		assert.Equal(t, t2100.Add(24*time.Hour), tl2100[len(tl2100)-1].endTime,
			"When 24h already sits in the post-peak Off-Peak valley (21:00 Day 2), horizon must stay at 24h")

		// Case 4: Full c.Plan(...) at t1600 (16:00 Day 1) with 36h of prices:
		// Solver optimizes across the extended 28h timeline through 20:00 Day 2 (so it preserves battery for
		// the 16:00-19:00 Day 2 Peak rather than dumping at 15:40-16:00 Day 2), and truncates the returned
		// plan.Periods back to 24 hours (ending at 16:00 Day 2).
		planSettings := types.Settings{
			MinBatterySOC:       20,
			GridChargeBatteries: true,
			GridExportBatteries: true,
			GridExportSolar:     true,
			ManageTOUSchedules:  true,
			OptimizationProfile: "balanced",
		}
		_, plan1600, err := c.Plan(ctx, status1600, priceForHour(t1600), future1600, nil, nil, planSettings, nil)
		require.NoError(t, err)
		require.NotEmpty(t, plan1600.Periods)
		assert.Equal(t, 24, plan1600.HorizonHours, "Returned Plan.HorizonHours must be truncated to 24 hours")
		assert.Equal(t, t1600.Add(24*time.Hour), plan1600.Periods[len(plan1600.Periods)-1].TSEnd,
			"Returned Plan.Periods must be truncated at now + 24h (16:00 Day 2)")
	})

	t.Run("StepZeroEVStandbyEvaluationCachedAndAdaptiveFallback", func(t *testing.T) {
		now := time.Date(2026, 6, 15, 22, 15, 0, 0, chicagoLoc)
		hourStart := now.Truncate(time.Hour)
		currentPrice := types.Price{TSStart: hourStart, TSEnd: hourStart.Add(time.Hour), DollarsPerKWH: 0.20, GridUseDollarsPerKWH: 0.05}
		var futurePrices []types.Price
		for h := 1; h <= 24; h++ {
			ts := hourStart.Add(time.Duration(h) * time.Hour)
			futurePrices = append(futurePrices, types.Price{TSStart: ts, TSEnd: ts.Add(time.Hour), DollarsPerKWH: 0.05, GridUseDollarsPerKWH: 0.01})
		}

		// 7 days of completed history with two 11.4 kW sessions at 01:00-02:00 -> adaptive 6.8 / 5.4 kW.
		var history []types.EnergyStats
		startDate := time.Date(2026, 6, 8, 0, 0, 0, 0, chicagoLoc)
		for ts := startDate; ts.Before(hourStart); ts = ts.Add(time.Hour) {
			load := 0.8
			dayOffset := int(ts.Sub(startDate).Hours()) / 24
			if (dayOffset == 1 || dayOffset == 3) && (ts.Hour() == 1 || ts.Hour() == 2) {
				load = 11.4
			}
			history = append(history, types.EnergyStats{TSHourStart: ts, TimeLocation: "America/Chicago", HomeKWH: load})
		}
		settings := types.Settings{MinBatterySOC: 20, EVChargingStandby: true}
		status := types.SystemStatus{Timestamp: now, BatteryCapacityKWH: 13.5, BatterySOC: 75, HomeKW: 5.6, TimeLocation: "America/Chicago"}

		// Full 7-day history adapts to 6.8 kW -> 5.6 kW sets cached stepZeroEVActive = false.
		tlAdaptive, _, _, err := c.buildPlanningTimeline(ctx, now, currentPrice, futurePrices, history, nil, settings, status, nil)
		require.NoError(t, err)
		require.NotEmpty(t, tlAdaptive)
		assert.True(t, tlAdaptive[0].hasStepZeroEVEval)
		assert.False(t, tlAdaptive[0].stepZeroEVActive, "5.6 kW must cache stepZeroEVActive=false on 6.8 kW site")

		// Same history truncated to < 72h keeps default 4.8 kW -> 5.6 kW sets cached stepZeroEVActive = true.
		shortHist := history[len(history)-48:]
		tlShort, _, _, err := c.buildPlanningTimeline(ctx, now, currentPrice, futurePrices, shortHist, nil, settings, status, nil)
		require.NoError(t, err)
		require.NotEmpty(t, tlShort)
		assert.True(t, tlShort[0].hasStepZeroEVEval)
		assert.True(t, tlShort[0].stepZeroEVActive, "5.6 kW must cache stepZeroEVActive=true when history < 72h")

		// Synthetic 24h forward-stamped history (e.g. TestPlanHistory) has empty completedHistory:
		// BuildHourlyEnergyModel must fall back to history so load/solar forecasts do not collapse,
		// while detectEVChargingWithThresholds must still evaluate against completedHistory only.
		var forwardHistory []types.EnergyStats
		for k := range 24 {
			ts := hourStart.Add(time.Duration(k) * time.Hour)
			solar := 0.0
			if ts.Hour() >= 10 && ts.Hour() <= 15 {
				solar = 3.5
			}
			forwardHistory = append(forwardHistory, types.EnergyStats{
				TSHourStart:  ts,
				TimeLocation: "America/Chicago",
				HomeKWH:      4.2,
				SolarKWH:     solar,
			})
		}
		forwardStatus := status
		forwardStatus.Timestamp = hourStart
		forwardStatus.HomeKW = 4.9
		tlForward, _, forwardProfiles, err := c.buildPlanningTimeline(ctx, hourStart, currentPrice, futurePrices, forwardHistory, nil, settings, forwardStatus, nil)
		require.NoError(t, err)
		require.NotEmpty(t, tlForward)
		assert.InDelta(t, 4.2, findTimeProfileByHour(forwardProfiles, 12).AvgHomeLoadKWH, 0.01,
			"forward-only history fallback must preserve modeled load instead of 0.5 kWh empty default")
		assert.Greater(t, findTimeProfileByHour(forwardProfiles, 12).AvgSolarKWH, 1.0,
			"forward-only history fallback must preserve modeled solar instead of 0.0 kWh empty default")
		var middayInterval *planInterval
		for i := range tlForward {
			if tlForward[i].startTime.Hour() == 12 {
				middayInterval = &tlForward[i]
				break
			}
		}
		require.NotNil(t, middayInterval)
		assert.InDelta(t, 4.2, middayInterval.loadKWH/middayInterval.durationHours, 0.01)
		assert.Greater(t, middayInterval.solarKWH/middayInterval.durationHours, 1.0)
		assert.True(t, tlForward[0].hasStepZeroEVEval)
		assert.True(t, tlForward[0].stepZeroEVActive,
			"live EV baseline must evaluate against empty completedHistory (1.0 kW default), not future 4.2 kWh hours")
	})

	t.Run("planner solar uncertainty cushion keeps expectedSolarKWH unbiased", func(t *testing.T) {
		loc, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)
		now := time.Date(2026, 8, 15, 6, 0, 0, 0, loc)
		h12 := time.Date(2026, 8, 15, 12, 0, 0, 0, loc)

		// 3 prior days of midday solar (hours 11 and 12 identical per day so Conservative's 20-min
		// morning SolarCapacityBufferMinutes ramp shift does not confound expectedSolarKWH at hour 12;
		// varied across days so calculateSolarClippingCap does not detect an artificial clipping plateau).
		var history []types.EnergyStats
		var weather []types.Weather
		priorSolars := []float64{5.5, 6.0, 6.5}
		for d := 3; d >= 1; d-- {
			day := now.AddDate(0, 0, -d)
			dayMidnight := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc)
			dayH11 := dayMidnight.Add(11 * time.Hour)
			dayH12 := dayMidnight.Add(12 * time.Hour)
			sKWH := priorSolars[3-d]
			history = append(history,
				types.EnergyStats{TSHourStart: dayH11, TimeLocation: "America/Chicago", SolarKWH: sKWH, HomeKWH: 1.0, GridExportKWH: sKWH - 1.0},
				types.EnergyStats{TSHourStart: dayH12, TimeLocation: "America/Chicago", SolarKWH: sKWH, HomeKWH: 1.0, GridExportKWH: sKWH - 1.0},
			)
			weather = append(weather, types.Weather{
				TSDayStart:   dayMidnight,
				TimeLocation: "America/Chicago",
				Latitude:     41.88,
				Longitude:    -87.63,
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: dayH11, GHI: 650, DNI: 600, DHI: 100, TemperatureC: 25, CloudCoverPercent: 20},
					{TSHourStart: dayH12, GHI: 650, DNI: 600, DHI: 100, TemperatureC: 25, CloudCoverPercent: 20},
				},
			})
		}
		// Target day hours 11 and 12 have high DHI (300 W/m²) and wide model GHI spread (250 W/m²)
		todayMidnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
		h11 := todayMidnight.Add(11 * time.Hour)
		weather = append(weather, types.Weather{
			TSDayStart:   todayMidnight,
			TimeLocation: "America/Chicago",
			Latitude:     41.88,
			Longitude:    -87.63,
			ForecastHours: []types.HourlyWeather{
				{TSHourStart: h11, GHI: 500, DNI: 220, DHI: 300, TemperatureC: 25, CloudCoverPercent: 60},
				{TSHourStart: h12, GHI: 500, DNI: 220, DHI: 300, TemperatureC: 25, CloudCoverPercent: 60},
			},
			ModelForecasts: map[string][]types.HourlyWeatherMetrics{
				"ncep_nbm_conus": {{GHI: 625, DNI: 350, DHI: 275}, {GHI: 625, DNI: 350, DHI: 275}},
				"ecmwf_ifs025":   {{GHI: 375, DNI: 100, DHI: 325}, {GHI: 375, DNI: 100, DHI: 325}},
			},
		})

		currentPrice := types.Price{TSStart: now, TSEnd: now.Add(time.Hour), DollarsPerKWH: 0.10}
		var futurePrices []types.Price
		for k := range 12 {
			ts := now.Add(time.Duration(k) * time.Hour)
			futurePrices = append(futurePrices, types.Price{TSStart: ts, TSEnd: ts.Add(time.Hour), DollarsPerKWH: 0.10})
		}
		status := types.SystemStatus{
			Timestamp:             now,
			BatterySOC:            50,
			BatteryCapacityKWH:    13.5,
			MaxBatteryChargeKW:    5,
			MaxBatteryDischargeKW: 5,
		}

		c := NewController()
		aggSettings := types.Settings{ESSTimeZone: "America/Chicago", OptimizationProfile: "aggressive", Location: &types.SiteLocation{Latitude: 41.88, Longitude: -87.63}}
		consSettings := types.Settings{ESSTimeZone: "America/Chicago", OptimizationProfile: "conservative", Location: &types.SiteLocation{Latitude: 41.88, Longitude: -87.63}}

		tlAgg, _, _, err := c.buildPlanningTimeline(ctx, now, currentPrice, futurePrices, history, weather, aggSettings, status, nil)
		require.NoError(t, err)
		tlCons, _, _, err := c.buildPlanningTimeline(ctx, now, currentPrice, futurePrices, history, weather, consSettings, status, nil)
		require.NoError(t, err)

		var ivAgg, ivCons *planInterval
		for i := range tlAgg {
			if tlAgg[i].startTime.Equal(h12) {
				ivAgg = &tlAgg[i]
			}
		}
		for i := range tlCons {
			if tlCons[i].startTime.Equal(h12) {
				ivCons = &tlCons[i]
			}
		}
		require.NotNil(t, ivAgg)
		require.NotNil(t, ivCons)

		assert.Greater(t, ivAgg.expectedSolarKWH, 1.5)
		assert.InDelta(t, ivAgg.expectedSolarKWH, ivCons.expectedSolarKWH, 1e-6, "unbiased expectedSolarKWH must be identical across optimization profiles")
		assert.Greater(t, ivCons.solarUncertaintyKWH, 0.5, "high DHI + wide ModelGHISpread must produce significant solarUncertaintyKWH")
		assert.InDelta(t, ivAgg.expectedSolarKWH, ivAgg.solarKWH, 1e-6, "aggressive profile (0.0 factor) applies zero planner cushion")
		assert.InDelta(t, ivCons.expectedSolarKWH-0.75*ivCons.solarUncertaintyKWH, ivCons.solarKWH, 1e-4, "conservative profile (0.75 factor) cushions planner solarKWH by 0.75x uncertainty")

		// Balanced profile (0.5 factor) applies 0.5x uncertainty cushion
		balSettings := types.Settings{ESSTimeZone: "America/Chicago", OptimizationProfile: "balanced", Location: &types.SiteLocation{Latitude: 41.88, Longitude: -87.63}}
		tlBal, _, _, err := c.buildPlanningTimeline(ctx, now, currentPrice, futurePrices, history, weather, balSettings, status, nil)
		require.NoError(t, err)
		var ivBal *planInterval
		for i := range tlBal {
			if tlBal[i].startTime.Equal(h12) {
				ivBal = &tlBal[i]
			}
		}
		require.NotNil(t, ivBal)
		assert.InDelta(t, ivBal.expectedSolarKWH, ivAgg.expectedSolarKWH, 1e-6)
		assert.InDelta(t, ivBal.expectedSolarKWH-0.5*ivBal.solarUncertaintyKWH, ivBal.solarKWH, 1e-4, "balanced profile applies 0.5x uncertainty cushion")

		// Morning ramp check at hour 11 (hour 10 has 0 solar, so Conservative's 20-min SolarCapacityBufferMinutes
		// shifts planningSolarKWH downward without biasing expectedSolarKWH or double-penalizing with uncertainty).
		var ivAgg11, ivCons11 *planInterval
		for i := range tlAgg {
			if tlAgg[i].startTime.Equal(h11) {
				ivAgg11 = &tlAgg[i]
			}
		}
		for i := range tlCons {
			if tlCons[i].startTime.Equal(h11) {
				ivCons11 = &tlCons[i]
			}
		}
		require.NotNil(t, ivAgg11)
		require.NotNil(t, ivCons11)
		assert.InDelta(t, ivAgg11.expectedSolarKWH, ivCons11.expectedSolarKWH, 1e-6, "SolarCapacityBufferMinutes must not bias expectedSolarKWH on morning ramp hours")
		assert.InDelta(t, min(ivAgg11.expectedSolarKWH*(2.0/3.0), ivCons11.expectedSolarKWH-0.75*ivCons11.solarUncertaintyKWH), ivCons11.solarKWH, 1e-3, "morning ramp planningSolarKWH must take min(shifted, expected-cushion) without double-penalizing")

		// End-to-end Controller.Plan propagates unbiased SolarKWH and SolarUncertaintyKWH into Action.Plan.Periods
		_, planOut, err := c.Plan(ctx, status, currentPrice, futurePrices, history, weather, consSettings, nil)
		require.NoError(t, err)
		var period12 *types.PlanPeriod
		for i := range planOut.Periods {
			if planOut.Periods[i].TSStart.Equal(h12) {
				period12 = &planOut.Periods[i]
				break
			}
		}
		require.NotNil(t, period12)
		assert.InDelta(t, ivCons.expectedSolarKWH, period12.SolarKWH, 1e-4, "PlanPeriod.SolarKWH must store unbiased expected solar")
		assert.InDelta(t, ivCons.solarUncertaintyKWH, period12.SolarUncertaintyKWH, 1e-4, "PlanPeriod.SolarUncertaintyKWH must be stored on plan")
	})

	t.Run("step0 live solar zeroes uncertainty and step0SolarDepressed rescales idx 1-2 uncertainty", func(t *testing.T) {
		loc, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)
		now := time.Date(2026, 8, 15, 11, 0, 0, 0, loc)
		var history []types.EnergyStats
		var weather []types.Weather
		for d := 3; d >= 1; d-- {
			day := now.AddDate(0, 0, -d)
			dayMidnight := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc)
			for _, hr := range []int{11, 12, 13} {
				ts := dayMidnight.Add(time.Duration(hr) * time.Hour)
				history = append(history, types.EnergyStats{TSHourStart: ts, TimeLocation: "America/Chicago", SolarKWH: 6.0, HomeKWH: 1.0, GridExportKWH: 5.0})
			}
			weather = append(weather, types.Weather{
				TSDayStart:   dayMidnight,
				TimeLocation: "America/Chicago",
				Latitude:     41.88,
				Longitude:    -87.63,
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: dayMidnight.Add(11 * time.Hour), GHI: 650, DNI: 600, DHI: 100, TemperatureC: 25, CloudCoverPercent: 20},
					{TSHourStart: dayMidnight.Add(12 * time.Hour), GHI: 650, DNI: 600, DHI: 100, TemperatureC: 25, CloudCoverPercent: 20},
					{TSHourStart: dayMidnight.Add(13 * time.Hour), GHI: 650, DNI: 600, DHI: 100, TemperatureC: 25, CloudCoverPercent: 20},
				},
			})
		}
		todayMidnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
		weather = append(weather, types.Weather{
			TSDayStart:   todayMidnight,
			TimeLocation: "America/Chicago",
			Latitude:     41.88,
			Longitude:    -87.63,
			ForecastHours: []types.HourlyWeather{
				{TSHourStart: todayMidnight.Add(11 * time.Hour), GHI: 500, DNI: 220, DHI: 300, TemperatureC: 25, CloudCoverPercent: 80},
				{TSHourStart: todayMidnight.Add(12 * time.Hour), GHI: 500, DNI: 220, DHI: 300, TemperatureC: 25, CloudCoverPercent: 80},
				{TSHourStart: todayMidnight.Add(13 * time.Hour), GHI: 500, DNI: 220, DHI: 300, TemperatureC: 25, CloudCoverPercent: 80},
			},
			ModelForecasts: map[string][]types.HourlyWeatherMetrics{
				"ncep_nbm_conus": {{GHI: 625, DNI: 350, DHI: 275}, {GHI: 625, DNI: 350, DHI: 275}, {GHI: 625, DNI: 350, DHI: 275}},
				"ecmwf_ifs025":   {{GHI: 375, DNI: 100, DHI: 325}, {GHI: 375, DNI: 100, DHI: 325}, {GHI: 375, DNI: 100, DHI: 325}},
			},
		})
		currentPrice := types.Price{TSStart: now, TSEnd: now.Add(time.Hour), DollarsPerKWH: 0.10}
		var futurePrices []types.Price
		for k := range 6 {
			ts := now.Add(time.Duration(k) * time.Hour)
			futurePrices = append(futurePrices, types.Price{TSStart: ts, TSEnd: ts.Add(time.Hour), DollarsPerKWH: 0.10})
		}
		// Live solar is 0.5 kW (< 25% of predicted ~5 kW), triggering step0SolarDepressed
		status := types.SystemStatus{Timestamp: now, SolarKW: 0.5, BatterySOC: 50, BatteryCapacityKWH: 13.5, MaxBatteryChargeKW: 5, MaxBatteryDischargeKW: 5}
		c := NewController()
		settings := types.Settings{ESSTimeZone: "America/Chicago", OptimizationProfile: "conservative", Location: &types.SiteLocation{Latitude: 41.88, Longitude: -87.63}}
		tl, _, _, err := c.buildPlanningTimeline(ctx, now, currentPrice, futurePrices, history, weather, settings, status, nil)
		require.NoError(t, err)
		require.GreaterOrEqual(t, len(tl), 3)
		assert.Equal(t, 0.0, tl[0].solarUncertaintyKWH, "observed live step0 must have zero forecast uncertainty")
		assert.LessOrEqual(t, tl[1].solarUncertaintyKWH, tl[1].expectedSolarKWH*maxSolarUncertaintyFraction+1e-6, "depressed idx=1 uncertainty must be proportionally rescaled")
		assert.Greater(t, tl[1].solarKWH, 0.0, "depressed idx=1 planningSolarKWH must remain positive after proportional rescaling")
	})

	t.Run("post horizon context cushions solar uncertainty", func(t *testing.T) {
		loc, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)
		// Timeline ends at 10:00 so post-horizon covers midday solar hours 10:00..14:00
		t0 := time.Date(2026, 8, 15, 9, 0, 0, 0, loc)
		timeline := []planInterval{{startTime: t0, endTime: t0.Add(time.Hour), durationHours: 1, importRate: 0.10}}
		var model []TimeProfile
		for h := range 24 {
			solar := 0.0
			unc := 0.0
			if h >= 10 && h <= 14 {
				solar = 4.0
				unc = 1.4
			}
			model = append(model, TimeProfile{Hour: h, AvgSolarKWH: solar, SolarUncertaintyKWH: unc, AvgHomeLoadKWH: 2.0, ExpectedHomeLoadKWH: 2.0})
		}
		c := NewController()
		aggCtx := c.buildPostHorizonValuation(timeline, nil, types.Settings{OptimizationProfile: "aggressive"}, types.SystemStatus{}, model)
		consCtx := c.buildPostHorizonValuation(timeline, nil, types.Settings{OptimizationProfile: "conservative"}, types.SystemStatus{}, model)
		assert.Greater(t, aggCtx.postHorizonSolarSurplusKWH, consCtx.postHorizonSolarSurplusKWH, "conservative profile must cushion post-horizon solar surplus by SolarUncertaintyKWH")
	})

	t.Run("SymmetricTimeDecayedLiveHomeKWBlendingAndPhantomSolarGuard", func(t *testing.T) {
		t.Parallel()
		c := NewController()
		loc, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)
		now := time.Date(2026, 6, 15, 12, 0, 0, 0, loc)

		var hist []types.EnergyStats
		for d := 10; d >= 1; d-- {
			day := now.AddDate(0, 0, -d)
			for h := range 24 {
				ts := time.Date(day.Year(), day.Month(), day.Day(), h, 0, 0, 0, loc)
				hist = append(hist, types.EnergyStats{TSHourStart: ts, TimeLocation: loc.String(), HomeKWH: 2.0, SolarKWH: 3.0})
			}
		}
		var prices []types.Price
		for h := range 24 {
			ts := now.Add(time.Duration(h) * time.Hour)
			prices = append(prices, types.Price{TSStart: ts, TSEnd: ts.Add(time.Hour), DollarsPerKWH: 0.15})
		}
		baseSettings := types.Settings{ESSTimeZone: loc.String(), MinBatterySOC: 20}

		// 1. Upward blend decays exponentially across [0, 2.0h) and stops at >= 2.0h.
		statusHigh := types.SystemStatus{Timestamp: now, TimeLocation: loc.String(), BatteryCapacityKWH: 13.5, HomeKW: 5.0}
		tlHigh, _, _, err := c.buildPlanningTimeline(ctx, now, prices[0], prices[1:], hist, nil, baseSettings, statusHigh, nil)
		require.NoError(t, err)
		require.True(t, len(tlHigh) >= 10)
		rate0 := tlHigh[0].loadKWH / tlHigh[0].durationHours
		rate1 := tlHigh[1].loadKWH / tlHigh[1].durationHours
		rateLate := tlHigh[6].loadKWH / tlHigh[6].durationHours // 2.0h ahead
		assert.Greater(t, rate0, rate1, "live HomeKW blend must decay over time")
		assert.Greater(t, rate1, 2.2, "second 20m interval must still reflect decayed upward live load")
		assert.InDelta(t, 2.0, rateLate, 0.15, "intervals >= 2.0h ahead must not be blended with live HomeKW")

		// 2. Symmetric downward blend lowers default strategy, while conservative strategy preserves forecast floor.
		statusLow := types.SystemStatus{Timestamp: now, TimeLocation: loc.String(), BatteryCapacityKWH: 13.5, HomeKW: 0.5}
		tlLow, _, _, err := c.buildPlanningTimeline(ctx, now, prices[0], prices[1:], hist, nil, baseSettings, statusLow, nil)
		require.NoError(t, err)
		assert.Less(t, tlLow[0].loadKWH/tlLow[0].durationHours, 1.5, "default strategy must blend symmetrically downward when HomeKW < forecast")

		consSettings := baseSettings
		consSettings.HomeLoadPredictionStrategy = "conservative"
		tlConsLow, _, _, err := c.buildPlanningTimeline(ctx, now, prices[0], prices[1:], hist, nil, consSettings, statusLow, nil)
		require.NoError(t, err)
		assert.InDelta(t, 2.0, tlConsLow[0].loadKWH/tlConsLow[0].durationHours, 0.15, "conservative strategy must not blend downward below forecast")

		// 3. Phantom solar guard on idx==0: when HomeKW > SolarKW > 0, timeline[0].loadKWH >= timeline[0].solarKWH.
		statusPhantom := types.SystemStatus{Timestamp: now, TimeLocation: loc.String(), BatteryCapacityKWH: 13.5, HomeKW: 4.5, SolarKW: 4.0}
		tlPhantom, _, _, err := c.buildPlanningTimeline(ctx, now, prices[0], prices[1:], hist, nil, baseSettings, statusPhantom, nil)
		require.NoError(t, err)
		assert.GreaterOrEqual(t, tlPhantom[0].loadKWH, tlPhantom[0].solarKWH, "idx==0 must not project phantom solar surplus when live HomeKW > SolarKW")

		// 4. Nighttime EV standby active skips live blending across all intervals (including sub-30s boundary skip at 19:59:45 -> 20:00:00 across a tariff boundary).
		evSettings := baseSettings
		evSettings.EVChargingStandby = true
		nowPreEV := time.Date(2026, 6, 15, 19, 59, 45, 0, loc)
		var evPrices []types.Price
		for h := range 24 {
			ts := time.Date(2026, 6, 15, 19+h, 0, 0, 0, loc)
			rate := 0.10
			if h == 0 {
				rate = 0.25 // force tariff boundary at 20:00 so 15s remainder is skipped instead of merged
			}
			evPrices = append(evPrices, types.Price{TSStart: ts, TSEnd: ts.Add(time.Hour), DollarsPerKWH: rate})
		}
		statusEV := types.SystemStatus{Timestamp: nowPreEV, TimeLocation: loc.String(), BatteryCapacityKWH: 13.5, HomeKW: 11.0}
		tlEV, _, _, err := c.buildPlanningTimeline(ctx, nowPreEV, evPrices[0], evPrices[1:], hist, nil, evSettings, statusEV, nil)
		require.NoError(t, err)
		require.NotEmpty(t, tlEV)
		assert.True(t, tlEV[0].stepZeroEVActive, "sub-30s skip into 20:00 must evaluate EV standby as active")
		assert.InDelta(t, 2.0, tlEV[0].loadKWH/tlEV[0].durationHours, 0.25, "active EV standby must skip live HomeKW blending")
	})

	t.Run("SplitsMidHourRemaindersOver30MinutesWhilePreserving30MinutePeriods", func(t *testing.T) {
		t.Parallel()
		c := NewController()
		loc, err := time.LoadLocation("America/New_York")
		require.NoError(t, err)
		settings := types.Settings{ESSTimeZone: loc.String(), MinBatterySOC: 5}
		status := types.SystemStatus{TimeLocation: loc.String(), BatteryCapacityKWH: 13.5}

		// 1. 37-minute remainder (07:23-08:00) splits into 20m (07:23-07:43) + 17m (07:43-08:00).
		now37 := time.Date(2026, 12, 7, 7, 23, 0, 0, loc)
		var hourlyPrices []types.Price
		for h := 7; h < 31; h++ {
			ts := time.Date(2026, 12, 7, h, 0, 0, 0, loc)
			hourlyPrices = append(hourlyPrices, types.Price{TSStart: ts, TSEnd: ts.Add(time.Hour), DollarsPerKWH: 0.30})
		}
		status.Timestamp = now37
		tl37, _, _, err := c.buildPlanningTimeline(ctx, now37, hourlyPrices[0], hourlyPrices[1:], nil, nil, settings, status, nil)
		require.NoError(t, err)
		if assert.GreaterOrEqual(t, len(tl37), 3) {
			assert.Equal(t, 20*time.Minute, tl37[0].endTime.Sub(tl37[0].startTime))
			assert.Equal(t, 17*time.Minute, tl37[1].endTime.Sub(tl37[1].startTime))
			assert.Equal(t, 20*time.Minute, tl37[2].endTime.Sub(tl37[2].startTime))
		}

		// 2. 31-minute remainder (07:29-08:00) splits into 20m (07:29-07:49) + 11m (07:49-08:00).
		now31 := time.Date(2026, 12, 7, 7, 29, 0, 0, loc)
		status.Timestamp = now31
		tl31, _, _, err := c.buildPlanningTimeline(ctx, now31, hourlyPrices[0], hourlyPrices[1:], nil, nil, settings, status, nil)
		require.NoError(t, err)
		if assert.GreaterOrEqual(t, len(tl31), 2) {
			assert.Equal(t, 20*time.Minute, tl31[0].endTime.Sub(tl31[0].startTime))
			assert.Equal(t, 11*time.Minute, tl31[1].endTime.Sub(tl31[1].startTime))
		}

		// 3. 30-minute tariff periods stay intact (not split into 20m + 10m).
		now30 := time.Date(2026, 12, 7, 7, 0, 0, 0, loc)
		var halfHourPrices []types.Price
		for i := range 48 {
			ts := now30.Add(time.Duration(i) * 30 * time.Minute)
			halfHourPrices = append(halfHourPrices, types.Price{TSStart: ts, TSEnd: ts.Add(30 * time.Minute), DollarsPerKWH: 0.20})
		}
		status.Timestamp = now30
		tl30, _, _, err := c.buildPlanningTimeline(ctx, now30, halfHourPrices[0], halfHourPrices[1:], nil, nil, settings, status, nil)
		require.NoError(t, err)
		if assert.GreaterOrEqual(t, len(tl30), 2) {
			assert.Equal(t, 30*time.Minute, tl30[0].endTime.Sub(tl30[0].startTime))
			assert.Equal(t, 30*time.Minute, tl30[1].endTime.Sub(tl30[1].startTime))
		}
	})
}

// TestExtractVPPAnchors tests the extraction of VPP events and prep deadlines across the horizon.
func TestExtractVPPAnchors(t *testing.T) {
	t.Parallel()

	chicagoLoc, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)

	now := time.Date(2026, 6, 15, 8, 0, 0, 0, chicagoLoc)

	t.Run("MultipleVPPEventsInHorizon", func(t *testing.T) {
		t.Parallel()

		vppStart1 := time.Date(2026, 6, 15, 16, 0, 0, 0, chicagoLoc)
		vppEnd1 := time.Date(2026, 6, 15, 19, 0, 0, 0, chicagoLoc)

		vppStart2 := time.Date(2026, 6, 15, 20, 0, 0, 0, chicagoLoc)
		vppEnd2 := time.Date(2026, 6, 15, 22, 0, 0, 0, chicagoLoc)

		status := types.SystemStatus{
			Timestamp: now,
			VPPEvents: []types.VPPEvent{
				{
					TSStart:   vppStart2,
					TSEnd:     vppEnd2,
					VPPSoc:    25,
					Mandatory: true,
				},
				{
					TSStart:   vppStart1,
					TSEnd:     vppEnd1,
					VPPSoc:    20,
					Mandatory: false,
				},
			},
		}

		// Default balanced profile has 20-minute VPPChargingBufferMinutes; events must be sorted chronologically
		vppEvents := extractVPPAnchors(now, status, types.Settings{})
		require.Len(t, vppEvents, 2)

		// First VPP is optional, so deadline is event start minus 20m buffer
		assert.Equal(t, vppStart1.Add(-20*time.Minute), vppEvents[0].deadline)
		assert.Equal(t, 20.0, vppEvents[0].vppSoc)
		assert.False(t, vppEvents[0].mandatory)
		assert.Equal(t, []time.Time{vppStart1.Add(-20 * time.Minute), vppStart1, vppEnd1}, vppEvents[0].boundaries)

		// Second VPP is mandatory, so deadline is 2 hours before event start (vppStandbyLeadTime)
		assert.Equal(t, vppStart2.Add(-2*time.Hour), vppEvents[1].deadline)
		assert.Equal(t, 25.0, vppEvents[1].vppSoc)
		assert.True(t, vppEvents[1].mandatory)
		assert.Equal(t, []time.Time{vppStart2.Add(-2 * time.Hour), vppStart2, vppEnd2}, vppEvents[1].boundaries)
	})

	t.Run("FiltersOutEventsOutsideHorizonAndLeadWindow", func(t *testing.T) {
		t.Parallel()

		flexHorizonEnd := now.Add(maxFlexibleHorizonHours * time.Hour)
		extendedWindowStart := now.Add((maxPlanningHorizonHours + 4) * time.Hour)
		status := types.SystemStatus{
			Timestamp: now,
			VPPEvents: []types.VPPEvent{
				{TSStart: now.Add(-2 * time.Hour), TSEnd: now},                                                               // Already ended
				{TSStart: flexHorizonEnd.Add(vppStandbyLeadTime), TSEnd: flexHorizonEnd.Add(vppStandbyLeadTime + time.Hour)}, // Starts at/after maxFlexibleHorizonHours + 2h lead window
				{TSStart: now.Add(2 * time.Hour), TSEnd: now.Add(4 * time.Hour), OptOut: true},                               // Opted out
				{TSStart: now.Add(2 * time.Hour), TSEnd: now.Add(4 * time.Hour)},                                             // Inside base 24h horizon
				{TSStart: extendedWindowStart, TSEnd: extendedWindowStart.Add(2 * time.Hour)},                                // Inside 24h..34h extended horizon window
			},
		}

		vppEvents := extractVPPAnchors(now, status, types.Settings{})
		if assert.Len(t, vppEvents, 2) {
			assert.Equal(t, now.Add(2*time.Hour), vppEvents[0].eventStart)
			assert.Equal(t, extendedWindowStart, vppEvents[1].eventStart)
		}

		// When selectPlanningHorizonEnd keeps a 24h timeline, filterVPPAnchorsToTimeline drops the 28h anchor;
		// when extended to 30h, both anchors are retained.
		shortTimeline := []planInterval{{startTime: now, endTime: now.Add(maxPlanningHorizonHours * time.Hour)}}
		shortFiltered := filterVPPAnchorsToTimeline(append([]vppAnchor(nil), vppEvents...), shortTimeline)
		if assert.Len(t, shortFiltered, 1) {
			assert.Equal(t, now.Add(2*time.Hour), shortFiltered[0].eventStart)
		}
		extendedTimeline := []planInterval{{startTime: now, endTime: now.Add(30 * time.Hour)}}
		extendedFiltered := filterVPPAnchorsToTimeline(append([]vppAnchor(nil), vppEvents...), extendedTimeline)
		assert.Len(t, extendedFiltered, 2)
	})
}

// TestBuildPostHorizonValuation tests post-horizon rate blending, net load slice ordering, and solar surplus calculation.
func TestBuildPostHorizonValuation(t *testing.T) {
	t.Parallel()

	chicagoLoc, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)

	now := time.Date(2026, 6, 15, 8, 0, 0, 0, chicagoLoc)
	ctx := context.Background()
	c := NewController()

	t.Run("KnownPostHorizonRate_UsesFuturePriceAfterHorizon", func(t *testing.T) {
		t.Parallel()

		tEnd := now.Add(6 * time.Hour)
		timeline := []planInterval{
			{startTime: now, endTime: tEnd, importRate: 0.10},
		}

		futurePrices := []types.Price{
			{
				TSStart:              tEnd,
				TSEnd:                tEnd.Add(time.Hour),
				DollarsPerKWH:        0.22,
				GridUseDollarsPerKWH: 0.03,
			},
			{
				TSStart:              tEnd.Add(time.Hour),
				TSEnd:                tEnd.Add(2 * time.Hour),
				DollarsPerKWH:        0.28,
				GridUseDollarsPerKWH: 0.07,
			},
		}

		ph := c.buildPostHorizonValuation(timeline, futurePrices, types.Settings{}, types.SystemStatus{}, nil)
		// First hour import rate: 0.22 + 0.03 = 0.25
		// Second hour import rate: 0.28 + 0.07 = 0.35
		// Average over post-horizon rollup window: (0.25 + 0.35) / 2 = 0.30
		assert.InDelta(t, 0.30, ph.knownPostHorizonRate, 0.001, "must average full ImportRateDollars() across post-horizon rollup window")
	})

	t.Run("KnownPostHorizonRate_FallsBackToLatestTimelineRate", func(t *testing.T) {
		t.Parallel()

		tEnd := now.Add(6 * time.Hour)
		timeline := []planInterval{
			{startTime: now, endTime: now.Add(3 * time.Hour), importRate: 0.10},
			{startTime: now.Add(3 * time.Hour), endTime: tEnd, importRate: 0.14},
		}

		// No future prices after horizon
		ph := c.buildPostHorizonValuation(timeline, nil, types.Settings{}, types.SystemStatus{}, nil)
		assert.InDelta(t, 0.14, ph.knownPostHorizonRate, 0.001, "must fall back to latest timeline rate")
	})

	t.Run("PostHorizonLoadForecast", func(t *testing.T) {
		t.Parallel()

		tEnd := time.Date(2026, 7, 10, 6, 0, 0, 0, chicagoLoc)
		timeline := []planInterval{
			{startTime: tEnd.Add(-6 * time.Hour), endTime: tEnd, importRate: 0.10},
		}

		mockModel := make([]TimeProfile, 24)
		for h := range 24 {
			mockModel[h] = TimeProfile{Hour: h, AvgHomeLoadKWH: 1.5}
		}

		ph := c.buildPostHorizonValuation(timeline, nil, types.Settings{}, types.SystemStatus{}, mockModel)
		// 4 hours * 1.5 kWh/hour = 6.0 kWh
		if assert.Len(t, ph.postHorizonSlices, 4) {
			var totalLoad float64
			for _, s := range ph.postHorizonSlices {
				totalLoad += s.loadKWH
			}
			assert.InDelta(t, 6.0, totalLoad, 0.001, "must forecast 4 hours of home consumption from model")
		}

		// When ExpectedHomeLoadKWH is populated, post-horizon valuation (>= 6h ahead) uses it instead of AvgHomeLoadKWH
		expectedModel := make([]TimeProfile, 24)
		for h := range 24 {
			expectedModel[h] = TimeProfile{Hour: h, AvgHomeLoadKWH: 1.5, ExpectedHomeLoadKWH: 2.25}
		}
		phExp := c.buildPostHorizonValuation(timeline, nil, types.Settings{}, types.SystemStatus{}, expectedModel)
		if assert.Len(t, phExp.postHorizonSlices, 4) {
			var totalLoad float64
			for _, s := range phExp.postHorizonSlices {
				totalLoad += s.loadKWH
			}
			assert.InDelta(t, 9.0, totalLoad, 0.001, "post-horizon valuation must use ExpectedHomeLoadKWH when available")
		}

		// Verify net load (AvgHomeLoadKWH - AvgSolarKWH) paired with per-hour futurePrices and sorted by rate descending
		solarModel := make([]TimeProfile, 24)
		for h := range 24 {
			solar := 0.0
			if h >= 8 && h < 14 {
				solar = 3.0 // Net solar surplus during 08:00-14:00
			}
			solarModel[h] = TimeProfile{Hour: h, AvgHomeLoadKWH: 1.0, AvgSolarKWH: solar}
		}
		postPrices := []types.Price{
			{TSStart: tEnd, TSEnd: tEnd.Add(time.Hour), DollarsPerKWH: 0.10},                        // 06:00-07:00: $0.10, netLoad 1.0
			{TSStart: tEnd.Add(time.Hour), TSEnd: tEnd.Add(2 * time.Hour), DollarsPerKWH: 0.30},     // 07:00-08:00: $0.30, netLoad 1.0
			{TSStart: tEnd.Add(2 * time.Hour), TSEnd: tEnd.Add(8 * time.Hour), DollarsPerKWH: 0.30}, // 08:00-14:00: $0.30, netLoad <= 0 (sunny)
		}
		solarPH := c.buildPostHorizonValuation(timeline, postPrices, types.Settings{}, types.SystemStatus{}, solarModel)
		if assert.Len(t, solarPH.postHorizonSlices, 2, "sunny post-horizon hours with net solar surplus must not create net load slices") {
			assert.InDelta(t, 0.30, solarPH.postHorizonSlices[0].importRate, 1e-6, "highest-rate post-horizon net load hour must be ordered first")
			assert.InDelta(t, 1.0, solarPH.postHorizonSlices[0].loadKWH, 1e-6)
			assert.InDelta(t, 0.10, solarPH.postHorizonSlices[1].importRate, 1e-6)
			assert.InDelta(t, 1.0, solarPH.postHorizonSlices[1].loadKWH, 1e-6)
		}

		// Verify brand-new site with no energy history (BuildHourlyEnergyModel returns 24 profiles at the 0.09 kWh standby floor)
		// falls back to defaultPostHorizonLoadKWH (6.0 kWh / 4h = 1.5 kWh/hr) paired with post-horizon rates
		emptyModel, _, _, _ := c.BuildHourlyEnergyModel(ctx, tEnd.Add(-6*time.Hour), nil, nil, types.Settings{})
		coldStartPH := c.buildPostHorizonValuation(timeline, postPrices, types.Settings{}, types.SystemStatus{}, emptyModel)
		if assert.Len(t, coldStartPH.postHorizonSlices, 4, "brand-new site with empty energy history must still populate 4 default load slices") {
			assert.InDelta(t, 0.30, coldStartPH.postHorizonSlices[0].importRate, 1e-6)
			assert.InDelta(t, 1.5, coldStartPH.postHorizonSlices[0].loadKWH, 1e-6)
			assert.InDelta(t, 0.10, coldStartPH.postHorizonSlices[3].importRate, 1e-6)
			assert.InDelta(t, 1.5, coldStartPH.postHorizonSlices[3].loadKWH, 1e-6)
		}
	})

	t.Run("NegativeRates_FloorsPostHorizonRateAtZero", func(t *testing.T) {
		t.Parallel()

		t0 := time.Date(2026, 7, 10, 2, 0, 0, 0, chicagoLoc)
		timeline := []planInterval{
			{startTime: t0, endTime: t0.Add(2 * time.Hour), durationHours: 2.0, importRate: -0.05, loadKWH: 2.0},
			{startTime: t0.Add(2 * time.Hour), endTime: t0.Add(6 * time.Hour), durationHours: 4.0, importRate: 0.06, loadKWH: 4.0},
			{startTime: t0.Add(6 * time.Hour), endTime: t0.Add(8 * time.Hour), durationHours: 2.0, importRate: -0.03, loadKWH: 2.0},
		}

		ph := c.buildPostHorizonValuation(timeline, nil, types.Settings{}, types.SystemStatus{}, nil)
		assert.Equal(t, 0.0, ph.knownPostHorizonRate, "Negative post-horizon rate must be floored at 0.0")
	})

	t.Run("PostHorizonSolarSurplus_TracksMinExportRateAndAvoidsVPPLeak", func(t *testing.T) {
		t.Parallel()

		tEnd := time.Date(2026, 12, 27, 9, 0, 0, 0, chicagoLoc)
		timeline := []planInterval{
			{
				startTime:     tEnd.Add(-time.Hour),
				endTime:       tEnd,
				durationHours: 1.0,
				importRate:    0.1556,
				exportRate:    2.00, // Simulated VPP override on last timeline interval
				loadKWH:       1.0,
				solarKWH:      0.5,
				price: types.Price{
					TSStart:                       tEnd.Add(-time.Hour),
					TSEnd:                         tEnd,
					DollarsPerKWH:                 0.1556,
					SeparateGenerationCredit:      true,
					GenerationCreditDollarsPerKWH: 0.1556,
				},
			},
		}
		sunnyModel := make([]TimeProfile, 24)
		for h := range 24 {
			solar := 0.0
			if h >= 9 && h <= 13 {
				solar = 2.5
			}
			sunnyModel[h] = TimeProfile{Hour: h, AvgHomeLoadKWH: 1.0, AvgSolarKWH: solar}
		}

		// 1. Overlapping futurePrices with varying export rates (including negative export):
		// tracks the minimum export rate across post-horizon solar-surplus hours.
		postPrices := []types.Price{
			{TSStart: tEnd, TSEnd: tEnd.Add(time.Hour), DollarsPerKWH: 0.1556, SeparateGenerationCredit: true, GenerationCreditDollarsPerKWH: 0.1556},
			{TSStart: tEnd.Add(time.Hour), TSEnd: tEnd.Add(2 * time.Hour), DollarsPerKWH: 0.1556, SeparateGenerationCredit: true, GenerationCreditDollarsPerKWH: -0.02},
			{TSStart: tEnd.Add(2 * time.Hour), TSEnd: tEnd.Add(4 * time.Hour), DollarsPerKWH: 0.1556, SeparateGenerationCredit: true, GenerationCreditDollarsPerKWH: 0.2708},
		}
		phNeg := c.buildPostHorizonValuation(timeline, postPrices, types.Settings{GridExportSolar: true}, types.SystemStatus{}, sunnyModel)
		assert.True(t, phNeg.hasPostHorizonSolarSurplus, "sunny post-horizon hours must set hasPostHorizonSolarSurplus")
		assert.InDelta(t, -0.02, phNeg.postHorizonMinSolarExportRate, 1e-6, "must track minimum export rate including negative rates")

		// 2. When futurePrices is empty, fallback uses lastTL.price.ExportRateDollars ($0.1556), NOT VPP-overridden exportRate ($2.00).
		phFallback := c.buildPostHorizonValuation(timeline, nil, types.Settings{GridExportSolar: true}, types.SystemStatus{}, sunnyModel)
		assert.True(t, phFallback.hasPostHorizonSolarSurplus)
		assert.InDelta(t, 0.1556, phFallback.postHorizonMinSolarExportRate, 1e-6, "fallback must not leak VPP override from timeline.exportRate")

		// 3. Cloudy/dark post-horizon model (solar <= load) must leave hasPostHorizonSolarSurplus false.
		darkModel := make([]TimeProfile, 24)
		for h := range 24 {
			darkModel[h] = TimeProfile{Hour: h, AvgHomeLoadKWH: 1.0, AvgSolarKWH: 0.5}
		}
		phDark := c.buildPostHorizonValuation(timeline, postPrices, types.Settings{GridExportSolar: true}, types.SystemStatus{}, darkModel)
		assert.False(t, phDark.hasPostHorizonSolarSurplus, "post-horizon without net solar surplus must not set hasPostHorizonSolarSurplus")
		assert.True(t, phDark.hasPostHorizonSolar, "raw solar generation > 0.05 kW must still set hasPostHorizonSolar for BuyAllSellAll")

		// 4. Single-hour tiny solar blip (60 Wh surplus offset by subsequent dark load so postHorizonSolarSurplusKWH == 0)
		// must NOT set hasPostHorizonSolarSurplus.
		blipModel := make([]TimeProfile, 24)
		for h := range 24 {
			solar := 0.0
			if h == 9 {
				solar = 1.06 // 0.06 kWh blip above 1.0 kWh load, eaten by hours 10-12
			}
			blipModel[h] = TimeProfile{Hour: h, AvgHomeLoadKWH: 1.0, AvgSolarKWH: solar}
		}
		phBlip := c.buildPostHorizonValuation(timeline, postPrices, types.Settings{GridExportSolar: true}, types.SystemStatus{}, blipModel)
		assert.False(t, phBlip.hasPostHorizonSolarSurplus, "tiny 60 Wh blip offset to 0 net surplus must not set hasPostHorizonSolarSurplus")
		assert.Equal(t, 0.0, phBlip.postHorizonSolarSurplusKWH)

		// 5. Flat NEM ("highest", "lowest", "none") and expired futurePrices filtering:
		// An expired peak price ($0.99) before timeline[0].startTime must be ignored by allPrices.
		expiredPeak := types.Price{
			TSStart:       tEnd.Add(-3 * time.Hour),
			TSEnd:         tEnd.Add(-2 * time.Hour),
			DollarsPerKWH: 0.99,
		}
		nemPrices := []types.Price{
			expiredPeak,
			{TSStart: tEnd, TSEnd: tEnd.Add(2 * time.Hour), DollarsPerKWH: 0.1494},
			{TSStart: tEnd.Add(2 * time.Hour), TSEnd: tEnd.Add(4 * time.Hour), DollarsPerKWH: 0.2708},
		}
		flatNEMHigh := types.Settings{
			GridExportSolar:              true,
			UtilityRateOptions:           types.UtilityRateOptions{NetMeteringCredits: true},
			SolarNetMeteringCreditsValue: "highest",
		}
		phNEMHigh := c.buildPostHorizonValuation(timeline, nemPrices, flatNEMHigh, types.SystemStatus{}, sunnyModel)
		assert.True(t, phNEMHigh.hasPostHorizonSolarSurplus)
		assert.InDelta(t, 0.2708, phNEMHigh.postHorizonMinSolarExportRate, 1e-6, "highest NEM must exclude expired $0.99 price and use active $0.2708")

		flatNEMLow := flatNEMHigh
		flatNEMLow.SolarNetMeteringCreditsValue = "lowest"
		phNEMLow := c.buildPostHorizonValuation(timeline, nemPrices, flatNEMLow, types.SystemStatus{}, sunnyModel)
		assert.InDelta(t, 0.1494, phNEMLow.postHorizonMinSolarExportRate, 1e-6, "lowest NEM must pick $0.1494")

		flatNEMNone := flatNEMHigh
		flatNEMNone.SolarNetMeteringCreditsValue = "none"
		phNEMNone := c.buildPostHorizonValuation(timeline, nemPrices, flatNEMNone, types.SystemStatus{}, sunnyModel)
		assert.InDelta(t, 0.0, phNEMNone.postHorizonMinSolarExportRate, 1e-6, "none NEM must value export at $0.00")

		// 6. SolarUncertaintyCushionFactor suppresses borderline post-horizon surplus, and nil model leaves both flags false.
		borderlineModel := make([]TimeProfile, 24)
		for h := range 24 {
			borderlineModel[h] = TimeProfile{Hour: h, AvgHomeLoadKWH: 1.0, AvgSolarKWH: 1.4, SolarUncertaintyKWH: 1.0}
		}
		phCushioned := c.buildPostHorizonValuation(timeline, postPrices, types.Settings{GridExportSolar: true, OptimizationProfile: "balanced"}, types.SystemStatus{}, borderlineModel)
		assert.False(t, phCushioned.hasPostHorizonSolarSurplus, "uncertainty cushion (0.5x) must suppress borderline post-horizon surplus")

		phNilModel := c.buildPostHorizonValuation(timeline, postPrices, types.Settings{GridExportSolar: true}, types.SystemStatus{}, nil)
		assert.False(t, phNilModel.hasPostHorizonSolarSurplus)
		assert.False(t, phNilModel.hasPostHorizonSolar)

		// 7. futurePrices overlapping timeline[0].startTime (e.g. day-ahead hourly price overridden by active
		// 5-min real-time nowPrice) must be excluded from allPrices so flat-NEM export valuation matches buildPlanningTimeline.
		overriddenNowPrice := types.Price{
			TSStart:       timeline[0].startTime,
			TSEnd:         timeline[0].endTime,
			DollarsPerKWH: 0.88,
		}
		phOverridden := c.buildPostHorizonValuation(timeline, append([]types.Price{overriddenNowPrice}, nemPrices...), flatNEMHigh, types.SystemStatus{}, sunnyModel)
		assert.InDelta(t, 0.2708, phOverridden.postHorizonMinSolarExportRate, 1e-6, "overridden futurePrice overlapping now must be excluded from allPrices")
	})
}

func TestResolveRoundTripEfficiency(t *testing.T) {
	t.Parallel()

	t.Run("SanitizeAndDefaultForACCoupled", func(t *testing.T) {
		t.Parallel()
		status := types.SystemStatus{DCCoupled: false}
		assert.Equal(t, defaultRoundTripEfficiency, resolveRoundTripEfficiency(0, status))
		assert.Equal(t, defaultRoundTripEfficiency, resolveRoundTripEfficiency(-0.5, status))
		assert.Equal(t, defaultRoundTripEfficiency, resolveRoundTripEfficiency(1.05, status))
		assert.Equal(t, defaultRoundTripEfficiency, resolveRoundTripEfficiency(math.NaN(), status))
		assert.Equal(t, 0.88, resolveRoundTripEfficiency(0.88, status))
		assert.Equal(t, 0.90, resolveRoundTripEfficiency(0.90, status))
		assert.Equal(t, 0.97, resolveRoundTripEfficiency(0.97, status))
		assert.Equal(t, 1.0, resolveRoundTripEfficiency(1.0, status))
	})

	t.Run("DCCoupledUsesMaxOfEffAndDCCoupledDefault", func(t *testing.T) {
		t.Parallel()
		status := types.SystemStatus{DCCoupled: true}
		assert.Equal(t, defaultDCCoupledRoundTripEfficiency, resolveRoundTripEfficiency(0, status))
		assert.Equal(t, defaultDCCoupledRoundTripEfficiency, resolveRoundTripEfficiency(-0.5, status))
		assert.Equal(t, defaultDCCoupledRoundTripEfficiency, resolveRoundTripEfficiency(1.05, status))
		assert.Equal(t, defaultDCCoupledRoundTripEfficiency, resolveRoundTripEfficiency(math.NaN(), status))
		assert.Equal(t, defaultDCCoupledRoundTripEfficiency, resolveRoundTripEfficiency(0.88, status))
		assert.Equal(t, defaultDCCoupledRoundTripEfficiency, resolveRoundTripEfficiency(0.90, status))
		assert.Equal(t, defaultDCCoupledRoundTripEfficiency, resolveRoundTripEfficiency(0.96, status))
		assert.Equal(t, 0.98, resolveRoundTripEfficiency(0.98, status))
		assert.Equal(t, 1.0, resolveRoundTripEfficiency(1.0, status))
	})
}

// TestStepPhysics tests the physical energy flows, round-trip efficiency losses, and accounting.
func TestStepPhysics(t *testing.T) {
	t.Parallel()

	interval := planInterval{
		durationHours:     1.0,
		importRate:        0.10,
		exportRate:        0.05,
		batteryExportRate: 0.05,
		loadKWH:           2.0,
		solarKWH:          0.0,
		minSOC:            20,
	}

	settings := types.Settings{
		MinBatterySOC:      20,
		ManageTOUSchedules: true,
	}

	initialState := planState{
		energyKWH:   10.0,
		soc:         (10.0 / 13.5) * 100.0,
		capacityKWH: 13.5,
	}

	t.Run("ChargeAny_AppliesRoundTripLosses", func(t *testing.T) {
		t.Parallel()

		action := actionCandidate{
			batteryMode: types.BatteryModeChargeAny,
			solarMode:   types.SolarModeAny,
		}

		roundTripEff := 0.90
		oneWayEff := math.Sqrt(roundTripEff)

		nextState, metrics := stepPhysics(initialState, action, interval, settings, roundTripEff)

		// Battery should have gained energy clamped by max charge rate (5 kW * 1h * sqrt(0.90))
		expectedGain := 3.5 // remaining capacity is 13.5 - 10.0 = 3.5 kWh
		assert.InDelta(t, 13.5, nextState.energyKWH, 0.01)

		// Grid import should cover home load (2 kWh) + battery grid charge (3.5 / sqrt(0.90))
		expectedGridCharge := expectedGain / oneWayEff
		assert.InDelta(t, 2.0+expectedGridCharge, metrics.gridImportKWH, 0.05)
	})

	t.Run("Load_SuppliesHomeLoadDownToReserve", func(t *testing.T) {
		t.Parallel()

		action := actionCandidate{
			batteryMode: types.BatteryModeLoad,
			solarMode:   types.SolarModeAny,
		}

		roundTripEff := 0.90
		oneWayEff := math.Sqrt(roundTripEff)

		nextState, metrics := stepPhysics(initialState, action, interval, settings, roundTripEff)

		// Battery supplied 2 kWh of home load: delta E = -2.0 / sqrt(0.90)
		expectedLoss := 2.0 / oneWayEff
		assert.InDelta(t, 10.0-expectedLoss, nextState.energyKWH, 0.01)

		// Zero grid import needed because battery covered full load
		assert.InDelta(t, 0.0, metrics.gridImportKWH, 0.001)
	})

	t.Run("DirectSolarExport_HomeLoadFromBattery", func(t *testing.T) {
		t.Parallel()

		sunnyInterval := interval
		sunnyInterval.solarKWH = 4.0
		exportSettings := settings
		exportSettings.GridExportSolar = true

		action := actionCandidate{
			batteryMode: types.BatteryModeLoad,
			solarMode:   types.SolarModeExport,
		}

		_, metrics := stepPhysics(initialState, action, sunnyInterval, exportSettings, 0.90)

		// 100% of solar (4 kWh) exported to grid
		assert.InDelta(t, 4.0, metrics.gridExportKWH, 0.01)
		// Zero grid import because battery supplied home load
		assert.InDelta(t, 0.0, metrics.gridImportKWH, 0.01)
	})

	t.Run("DirectSolarExport_HomeLoadServedBySolarFirstOnStandby", func(t *testing.T) {
		t.Parallel()

		sunnyInterval := interval
		sunnyInterval.solarKWH = 4.0
		exportSettings := settings
		exportSettings.GridExportSolar = true

		action := actionCandidate{
			batteryMode: types.BatteryModeStandby,
			solarMode:   types.SolarModeExport,
		}

		nextState, metrics := stepPhysics(initialState, action, sunnyInterval, exportSettings, 0.90)

		// Surplus solar (4 kWh solar - 2 kWh home load = 2 kWh) exported to grid behind bidirectional meter
		assert.InDelta(t, 2.0, metrics.gridExportKWH, 0.01)
		// Zero grid import because solar supplied home load first
		assert.InDelta(t, 0.0, metrics.gridImportKWH, 0.01)
		// Battery energy unchanged
		assert.InDelta(t, initialState.energyKWH, nextState.energyKWH, 0.01)
	})

	t.Run("SolarExportCurtailed_WhenSolarModeNoExport", func(t *testing.T) {
		t.Parallel()

		sunnyInterval := interval
		sunnyInterval.solarKWH = 4.0

		action := actionCandidate{
			batteryMode: types.BatteryModeStandby,
			solarMode:   types.SolarModeNoExport, // Explicit SolarModeNoExport
		}

		nextState, metrics := stepPhysics(initialState, action, sunnyInterval, settings, 0.90)

		// Solar export must be 0 because SolarMode is NoExport
		assert.InDelta(t, 0.0, metrics.gridExportKWH, 0.01)
		// Home served from solar (2 kWh), remaining solar (2 kWh) charged into battery
		assert.InDelta(t, 0.0, metrics.gridImportKWH, 0.01)
		assert.Greater(t, nextState.energyKWH, initialState.energyKWH)
	})

	t.Run("ZeroDuration_ReturnsUnchangedState", func(t *testing.T) {
		t.Parallel()

		zeroInterval := interval
		zeroInterval.durationHours = 0.0

		action := actionCandidate{
			batteryMode: types.BatteryModeChargeAny,
			solarMode:   types.SolarModeAny,
		}

		nextState, metrics := stepPhysics(initialState, action, zeroInterval, settings, 0.90)

		assert.InDelta(t, initialState.energyKWH, nextState.energyKWH, 0.001)
		assert.InDelta(t, initialState.soc, nextState.soc, 0.001)
		assert.InDelta(t, 0.0, metrics.gridImportKWH, 0.001)
	})

	t.Run("BatteryExportDump_CreditsWholesaleRate", func(t *testing.T) {
		t.Parallel()

		dumpInterval := interval
		dumpInterval.exportRate = 0.15 // Export rate
		dumpInterval.batteryExportRate = 0.15
		dumpInterval.loadKWH = 1.0 // 1 kW home load

		exportSettings := settings
		exportSettings.GridExportBatteries = true

		action := actionCandidate{
			batteryMode: types.BatteryModeExport,
			solarMode:   types.SolarModeAny,
		}

		// Battery starts with 10 kWh, reserve is 20% (2.7 kWh). Usable is 7.3 kWh.
		// Max discharge is 5 kW * 1h = 5 kWh.
		// Home takes 1 kWh, remaining 4 kWh is exported to grid.
		_, metrics := stepPhysics(initialState, action, dumpInterval, exportSettings, 0.90)

		assert.InDelta(t, 4.0, metrics.gridExportKWH, 0.01)
		// Gross export credits must use ExportRate (4.0 * 0.15 = $0.60)
		assert.InDelta(t, 0.60, metrics.grossExportCreditDollars, 0.01)
	})

	t.Run("BatteryExport_PrioritizesBatteryForHomeLoadAndDirectExportsSolar", func(t *testing.T) {
		t.Parallel()

		// Case A: Home load (2 kW) < max battery discharge (5 kW), Solar = 3 kW
		// Battery covers full 2 kW home load + exports remaining 3 kW.
		// Solar (3 kW) direct exports 100% to grid. Total export = 6 kW. Grid import = 0.
		sunnyInterval := interval
		sunnyInterval.loadKWH = 2.0
		sunnyInterval.solarKWH = 3.0

		exportAction := actionCandidate{
			batteryMode: types.BatteryModeExport,
			solarMode:   types.SolarModeAny,
		}

		_, metricsA := stepPhysics(initialState, exportAction, sunnyInterval, settings, 0.90)
		assert.InDelta(t, 2.0, metricsA.batSuppliedHomeKWH, 0.01, "Battery must cover home load first")
		assert.InDelta(t, 3.0, metricsA.solarExportKWH, 0.01, "100% of solar should direct export")
		assert.InDelta(t, 3.0, metricsA.batExportKWH, 0.01, "Remaining battery discharge should export to grid")
		assert.InDelta(t, 6.0, metricsA.gridExportKWH, 0.01, "Total grid export should be solar + battery export")
		assert.InDelta(t, 0.0, metricsA.gridImportKWH, 0.01)

		// Case B: Home load (7 kW) > max battery discharge (5 kW), Solar = 4 kW
		// Battery covers 5 kW of home load (max discharge).
		// Solar covers remaining 2 kW home load + exports remaining 2 kW.
		// Total export = 2 kW. Grid import = 0.
		heavyInterval := interval
		heavyInterval.loadKWH = 7.0
		heavyInterval.solarKWH = 4.0

		_, metricsB := stepPhysics(initialState, exportAction, heavyInterval, settings, 0.90)
		assert.InDelta(t, 5.0, metricsB.batSuppliedHomeKWH, 0.01, "Battery supplies max discharge to home load")
		assert.InDelta(t, 2.0, metricsB.solarExportKWH, 0.01, "Remaining solar exports to grid")
		assert.InDelta(t, 0.0, metricsB.batExportKWH, 0.01, "No remaining battery capacity to export")
		assert.InDelta(t, 2.0, metricsB.gridExportKWH, 0.01)
		assert.InDelta(t, 0.0, metricsB.gridImportKWH, 0.01)

		// Case C: Home load (10 kW) > battery (5 kW) + solar (3 kW)
		// Battery covers 5 kW, Solar covers 3 kW. Remaining 2 kW pulls from grid.
		// Total export = 0. Grid import = 2 kW.
		extremeInterval := interval
		extremeInterval.loadKWH = 10.0
		extremeInterval.solarKWH = 3.0

		_, metricsC := stepPhysics(initialState, exportAction, extremeInterval, settings, 0.90)
		assert.InDelta(t, 5.0, metricsC.batSuppliedHomeKWH, 0.01)
		assert.InDelta(t, 0.0, metricsC.solarExportKWH, 0.01)
		assert.InDelta(t, 0.0, metricsC.gridExportKWH, 0.01)
		assert.InDelta(t, 2.0, metricsC.gridImportKWH, 0.01, "Remaining home load beyond battery + solar pulls from grid")
	})

	t.Run("ChargeAny_BehindMeter_SolarChargesBatteryFirst", func(t *testing.T) {
		t.Parallel()

		sunnyInterval := interval
		sunnyInterval.solarKWH = 4.0
		sunnyInterval.loadKWH = 1.0

		action := actionCandidate{
			batteryMode: types.BatteryModeChargeAny,
			solarMode:   types.SolarModeExport,
		}

		exportSettings := settings
		exportSettings.GridExportSolar = true

		// Battery starts with 10.0 kWh (capacity 13.5 kWh, room = 3.5 kWh)
		nextState, metrics := stepPhysics(initialState, action, sunnyInterval, exportSettings, 0.90)

		// Home takes 1 kWh solar. Surplus solar is 3 kWh.
		// All 3 kWh surplus solar charges battery (3.0 * sqrt(0.90) = 2.846 kWh stored).
		// Since battery still has room (3.5 kWh room), 0 kWh solar is exported!
		assert.InDelta(t, 0.0, metrics.gridExportKWH, 0.01, "No solar export when battery is charging behind bidirectional meter")
		assert.InDelta(t, 13.5, nextState.energyKWH, 0.01)
		assert.Greater(t, nextState.energyKWH, initialState.energyKWH)
	})

	t.Run("ChargeAny_ClampsGridChargeToTargetSOC", func(t *testing.T) {
		t.Parallel()

		// Start with 20% SOC (2.7 kWh on a 13.5 kWh battery)
		lowState := planState{
			energyKWH:   2.7,
			soc:         20.0,
			capacityKWH: 13.5,
			maxChargeKW: 10.0, // High enough to charge 10 kWh in 1 hour if not clamped
		}

		action := actionCandidate{
			batteryMode: types.BatteryModeChargeAny,
			solarMode:   types.SolarModeAny,
			targetSOC:   60, // Clamp grid charging to 60% SOC (8.1 kWh)
		}

		roundTripEff := 0.90
		oneWayEff := math.Sqrt(roundTripEff)

		nextState, metrics := stepPhysics(lowState, action, interval, settings, roundTripEff)

		// Target limit is 13.5 * 0.60 = 8.1 kWh. Room is 8.1 - 2.7 = 5.4 kWh.
		assert.InDelta(t, 8.1, nextState.energyKWH, 0.05, "Battery energy must clamp at 60% target SOC")
		assert.InDelta(t, 60.0, nextState.soc, 0.5, "Ending SOC must match target SOC")

		// Grid import should cover home load (2 kWh) + battery grid charge (5.4 / oneWayEff)
		expectedGridCharge := 5.4 / oneWayEff
		assert.InDelta(t, 2.0+expectedGridCharge, metrics.gridImportKWH, 0.05)
	})

	t.Run("ChargeAny_ZeroChargeWhenAlreadyAtOrAboveTargetSOC", func(t *testing.T) {
		t.Parallel()

		// Start with 70% SOC (9.45 kWh on a 13.5 kWh battery)
		highState := planState{
			energyKWH:   9.45,
			soc:         70.0,
			capacityKWH: 13.5,
			maxChargeKW: 5.0,
		}

		action := actionCandidate{
			batteryMode: types.BatteryModeChargeAny,
			solarMode:   types.SolarModeAny,
			targetSOC:   60, // Target is 60%, but battery is already at 70%
		}

		nextState, metrics := stepPhysics(highState, action, interval, settings, 0.90)

		// Zero grid energy charged into battery
		assert.InDelta(t, 0.0, metrics.gridChargeKWH, 0.001, "No grid charging when already above target SOC")
		assert.InDelta(t, 9.45, nextState.energyKWH, 0.01)
		assert.InDelta(t, 70.0, nextState.soc, 0.1)

		// Home load (2 kWh) is imported from grid
		assert.InDelta(t, 2.0, metrics.gridImportKWH, 0.01)
	})

	t.Run("ChargeAny_FullTargetSOCOn100", func(t *testing.T) {
		t.Parallel()

		// Start with 20% SOC (2.7 kWh)
		lowState := planState{
			energyKWH:   2.7,
			soc:         20.0,
			capacityKWH: 13.5,
			maxChargeKW: 5.0,
		}

		action := actionCandidate{
			batteryMode: types.BatteryModeChargeAny,
			solarMode:   types.SolarModeAny,
			targetSOC:   100,
		}

		roundTripEff := 0.90
		oneWayEff := math.Sqrt(roundTripEff)

		nextState, metrics := stepPhysics(lowState, action, interval, settings, roundTripEff)

		// Max charge is 5 kW * 1h = 5 kWh from grid -> 5 * oneWayEff added to battery
		expectedGain := 5.0 * oneWayEff
		assert.InDelta(t, 2.7+expectedGain, nextState.energyKWH, 0.05)
		assert.InDelta(t, 2.0+5.0, metrics.gridImportKWH, 0.05)
	})

	t.Run("ChargeAny_SurplusSolarChargesPastTargetSOCToCapacity", func(t *testing.T) {
		t.Parallel()

		// Start at 50% SOC (6.75 kWh). Grid targetSOC is 60% (8.1 kWh).
		// Huge surplus solar of 8 kW for 1 hour (9 kW solar - 1 kW load).
		solarInterval := interval
		solarInterval.loadKWH = 1.0
		solarInterval.solarKWH = 9.0

		action := actionCandidate{
			batteryMode: types.BatteryModeChargeAny,
			solarMode:   types.SolarModeAny,
			targetSOC:   60,
		}

		nextState, metrics := stepPhysics(planState{energyKWH: 6.75, soc: 50.0, capacityKWH: 13.5, maxChargeKW: 10.0}, action, solarInterval, settings, 0.90)
		// Surplus solar is not curtailed; it charges the battery past 60% towards 100% capacity
		assert.Greater(t, nextState.soc, 60.0, "Surplus solar must not be curtailed and should charge battery past grid targetSOC")
		assert.InDelta(t, 0.0, metrics.gridImportKWH, 0.001, "No grid import needed when solar surplus covers battery charging")
	})

	t.Run("NegativeHomeLoad_ClampedToZero", func(t *testing.T) {
		t.Parallel()

		negLoadInterval := interval
		negLoadInterval.loadKWH = -2.0
		negLoadInterval.solarKWH = 0.0

		action := actionCandidate{
			batteryMode: types.BatteryModeStandby,
			solarMode:   types.SolarModeAny,
		}

		_, metrics := stepPhysics(initialState, action, negLoadInterval, settings, 0.90)
		assert.InDelta(t, 0.0, metrics.gridImportKWH, 0.001)
	})

	t.Run("VPPActive_ClampsDischargeToTargetSOC", func(t *testing.T) {
		t.Parallel()

		stateAt45 := planState{
			energyKWH:      13.5 * 0.45,
			soc:            45.0,
			capacityKWH:    13.5,
			maxDischargeKW: 5.0,
		}

		vppAction := actionCandidate{
			batteryMode:        types.BatteryModeLoad,
			reason:             types.ActionReasonVPPActive,
			targetSOC:          40, // VPP contracted reserve is 40%
			overrideReserveSOC: 40.0,
		}

		bigLoadInterval := interval
		bigLoadInterval.loadKWH = 5.0 // Big load trying to discharge 5 kWh

		nextState, _ := stepPhysics(stateAt45, vppAction, bigLoadInterval, settings, 0.90)
		// Battery must not discharge below 40% target SOC
		assert.InDelta(t, 40.0, nextState.soc, 0.5, "Active VPP event must not discharge below contracted TargetSOC")
	})

	t.Run("VPPActive_ExportMode_ClampsDischargeToTargetSOC", func(t *testing.T) {
		t.Parallel()

		stateAt45 := planState{
			energyKWH:      13.5 * 0.45,
			soc:            45.0,
			capacityKWH:    13.5,
			maxDischargeKW: 5.0,
		}

		vppExportAction := actionCandidate{
			batteryMode:        types.BatteryModeExport,
			reason:             types.ActionReasonVPPActive,
			targetSOC:          40, // VPP contracted reserve is 40%
			overrideReserveSOC: 40.0,
		}

		exportSettings := settings
		exportSettings.GridExportBatteries = true

		exportInterval := interval
		exportInterval.exportRate = 0.50
		exportInterval.batteryExportRate = 0.50
		exportInterval.loadKWH = 0.0 // No home load; pure export

		nextState, metrics := stepPhysics(stateAt45, vppExportAction, exportInterval, exportSettings, 0.90)
		// Battery must discharge down to 40% (not 40% + 5% buffer)
		assert.InDelta(t, 40.0, nextState.soc, 0.5, "Active VPP event must discharge down to contracted TargetSOC without 5% buffer")
		assert.Greater(t, metrics.gridExportKWH, 0.0)
	})

	t.Run("KirchhoffPowerBalance_HoldsAcrossAllModes", func(t *testing.T) {
		t.Parallel()

		modes := []types.BatteryMode{
			types.BatteryModeChargeAny,
			types.BatteryModeLoad,
			types.BatteryModeExport,
			types.BatteryModeStandby,
		}

		testInterval := planInterval{
			durationHours:     1.0,
			importRate:        0.20,
			exportRate:        0.08,
			batteryExportRate: 0.08,
			loadKWH:           3.0,
			solarKWH:          2.5,
			minSOC:            20,
		}

		exportSettings := settings
		exportSettings.GridExportSolar = true
		exportSettings.GridExportBatteries = true
		exportSettings.GridChargeBatteries = true

		for _, mode := range modes {
			action := actionCandidate{
				batteryMode: mode,
				solarMode:   types.SolarModeAny,
			}
			nextState, metrics := stepPhysics(initialState, action, testInterval, exportSettings, 0.90)

			// AC power balance at site POI meter:
			// NetGridKW = GridImportKW - GridExportKW
			// Kirchhoff: NetGridKW == HomeKW - (SolarKW - SolarCurtailedKW) + BatChargeKW - BatDischargeKW
			oneWayEff := math.Sqrt(0.90)
			batDischargeKWH := metrics.batSuppliedHomeKWH + metrics.batExportKWH
			batChargeKWH := max(0.0, (nextState.energyKWH-initialState.energyKWH+(batDischargeKWH/oneWayEff))/oneWayEff)
			gridImportKW := metrics.gridImportKWH / testInterval.durationHours
			gridExportKW := metrics.gridExportKWH / testInterval.durationHours
			netGridKW := gridImportKW - gridExportKW

			effectiveSolarKW := (testInterval.solarKWH / testInterval.durationHours) - metrics.solarCurtailedKW
			expectedNetGridKW := (testInterval.loadKWH / testInterval.durationHours) - effectiveSolarKW + (batChargeKWH-batDischargeKWH)/testInterval.durationHours

			assert.InDelta(t, expectedNetGridKW, netGridKW, 0.001, "Kirchhoff POI meter balance violated for mode %s", mode)
		}
	})

	t.Run("VPPActive_TargetSOC5_DischargesToMinimumReserve", func(t *testing.T) {
		t.Parallel()

		stateAt20 := planState{
			energyKWH:      13.5 * 0.20,
			soc:            20.0,
			capacityKWH:    13.5,
			maxDischargeKW: 5.0,
		}

		vppMinAction := actionCandidate{
			batteryMode:        types.BatteryModeExport,
			reason:             types.ActionReasonVPPActive,
			targetSOC:          5, // Contracted target is 5% minimum
			overrideReserveSOC: 5.0,
		}

		exportSettings := settings
		exportSettings.GridExportBatteries = true

		exportInterval := interval
		exportInterval.exportRate = 1.00
		exportInterval.batteryExportRate = 1.00
		exportInterval.loadKWH = 0.0

		nextState, metrics := stepPhysics(stateAt20, vppMinAction, exportInterval, exportSettings, 0.90)
		assert.InDelta(t, 5.0, nextState.soc, 0.5, "Active VPP event with target 5% must discharge down to 5% rather than halting at customer reserve (20%)")
		assert.Greater(t, metrics.gridExportKWH, 0.0)
	})

	t.Run("StepPhysics_NaNResilience", func(t *testing.T) {
		t.Parallel()

		nanState := planState{
			energyKWH:      math.NaN(),
			soc:            math.NaN(),
			capacityKWH:    math.NaN(),
			maxChargeKW:    math.NaN(),
			maxDischargeKW: math.NaN(),
		}

		nanInterval := planInterval{
			durationHours: math.NaN(),
			loadKWH:       math.NaN(),
			solarKWH:      math.NaN(),
			minSOC:        math.NaN(),
		}

		action := actionCandidate{
			batteryMode: types.BatteryModeStandby,
			solarMode:   types.SolarModeAny,
		}

		nextState, metrics := stepPhysics(nanState, action, nanInterval, settings, math.NaN())
		assert.False(t, math.IsNaN(nextState.capacityKWH), "Capacity must not be NaN")
		assert.False(t, math.IsNaN(metrics.costDollars), "Cost must not be NaN")
	})

	t.Run("Export_HonorsTargetSOCFloor", func(t *testing.T) {
		t.Parallel()

		lowReserveInterval := interval
		lowReserveInterval.minSOC = 5.0
		lowReserveInterval.loadKWH = 0.0
		lowReserveInterval.exportRate = 0.25
		lowReserveInterval.batteryExportRate = 0.25

		exportSettings := settings
		exportSettings.MinBatterySOC = 5.0
		exportSettings.GridExportBatteries = true

		// Start at 50% SOC (6.75 kWh on 13.5 kWh battery) with 5 kW max discharge for 1 hour:
		// Unclamped discharge would drain 5.0 / sqrt(0.90) = 5.27 kWh (down to ~11% SOC),
		// but targetSOC = 40 must clamp ending SOC at 40.0% (5.40 kWh).
		stateAt50 := planState{
			energyKWH:      13.5 * 0.50,
			soc:            50.0,
			capacityKWH:    13.5,
			maxDischargeKW: 5.0,
		}
		action := actionCandidate{
			batteryMode: types.BatteryModeExport,
			solarMode:   types.SolarModeAny,
			targetSOC:   40,
		}

		nextState, metrics := stepPhysics(stateAt50, action, lowReserveInterval, exportSettings, 0.90)
		assert.InDelta(t, 40.0, nextState.soc, 0.01, "BatteryModeExport must stop discharging at action.targetSOC (40%) even when interval.minSOC is 5%")
		assert.InDelta(t, 13.5*0.10*math.Sqrt(0.90), metrics.batExportKWH, 0.01)
	})

	t.Run("Export_TargetBelowMinSOC_UsesMinSOC", func(t *testing.T) {
		t.Parallel()

		exportInterval := interval
		exportInterval.minSOC = 20.0
		exportInterval.loadKWH = 0.0
		exportInterval.exportRate = 0.25
		exportInterval.batteryExportRate = 0.25

		exportSettings := settings
		exportSettings.MinBatterySOC = 20.0
		exportSettings.GridExportBatteries = true

		stateAt30 := planState{
			energyKWH:      13.5 * 0.30,
			soc:            30.0,
			capacityKWH:    13.5,
			maxDischargeKW: 5.0,
		}
		// Non-VPP export with targetSOC = 10 (< interval.minSOC = 20) must still clamp at minSOC (20%)
		action := actionCandidate{
			batteryMode: types.BatteryModeExport,
			solarMode:   types.SolarModeAny,
			targetSOC:   10,
		}

		nextState, _ := stepPhysics(stateAt30, action, exportInterval, exportSettings, 0.90)
		assert.InDelta(t, 20.0, nextState.soc, 0.01, "Non-VPP BatteryModeExport must never discharge below interval.minSOC (20%) even if targetSOC is 10")
	})

	t.Run("SeparateBatteryExport_And_BuyAllSellAll", func(t *testing.T) {
		t.Parallel()

		// 1. Separate battery export ($0.00) vs solar export ($0.25)
		sepInterval := planInterval{
			startTime:         interval.startTime,
			endTime:           interval.endTime,
			durationHours:     1.0,
			importRate:        0.15,
			exportRate:        0.25,
			batteryExportRate: 0.00,
			loadKWH:           1.0,
			solarKWH:          3.0,
			minSOC:            20.0,
			price: types.Price{
				DollarsPerKWH:                        0.15,
				GenerationCreditDollarsPerKWH:        0.25,
				SeparateGenerationCredit:             true,
				BatteryGenerationCreditDollarsPerKWH: 0.00,
				SeparateBatteryGenerationCredit:      true,
			},
		}
		stateAt80 := planState{
			energyKWH:      10.8,
			soc:            80.0,
			capacityKWH:    13.5,
			maxChargeKW:    5.0,
			maxDischargeKW: 5.0,
		}
		// In BatteryModeExport (max 5 kW discharge): 1 kWh goes to home load, 4 kWh battery exports to grid,
		// and all 3 kWh of solar exports to grid. Only the 3 kWh of solar earns $0.25 ($0.75); the 4 kWh of
		// battery export earns $0.00.
		_, sepMetrics := stepPhysics(stateAt80, actionCandidate{
			batteryMode: types.BatteryModeExport,
			solarMode:   types.SolarModeAny,
			targetSOC:   20,
		}, sepInterval, settings, 0.90)
		assert.InDelta(t, 3.0, sepMetrics.solarExportKWH, 1e-6)
		assert.InDelta(t, 4.0, sepMetrics.batExportKWH, 1e-6)
		assert.InDelta(t, 0.75, sepMetrics.grossExportCreditDollars, 1e-6)
		assert.InDelta(t, 0.0, sepMetrics.grossImportCostDollars, 1e-6)

		// 2. Buy-All / Sell-All (Austin Energy VoS $0.1289, retail $0.1168, battery export $0.00)
		// With 5 kWh solar and 2 kWh home load in BatteryModeLoad on a 50% battery:
		// 2 kWh solar -> home, 3 kWh solar -> battery (0 exported).
		// All 5 kWh solar earns $0.1289 ($0.6445), and all 5 kWh consumed on-site (2 home + 3 battery) pays $0.1168 ($0.5840).
		vosInterval := planInterval{
			startTime:         interval.startTime,
			endTime:           interval.endTime,
			durationHours:     1.0,
			importRate:        0.1168,
			exportRate:        0.1289,
			batteryExportRate: 0.00,
			loadKWH:           2.0,
			solarKWH:          5.0,
			minSOC:            20.0,
			price: types.Price{
				DollarsPerKWH:                        0.1168,
				GenerationCreditDollarsPerKWH:        0.1289,
				SeparateGenerationCredit:             true,
				BatteryGenerationCreditDollarsPerKWH: 0.00,
				SeparateBatteryGenerationCredit:      true,
				BuyAllSellAll:                        true,
			},
		}
		stateAt50 := planState{
			energyKWH:      6.75,
			soc:            50.0,
			capacityKWH:    13.5,
			maxChargeKW:    5.0,
			maxDischargeKW: 5.0,
		}
		_, vosMetrics := stepPhysics(stateAt50, actionCandidate{
			batteryMode: types.BatteryModeLoad,
			solarMode:   types.SolarModeAny,
		}, vosInterval, settings, 0.90)
		assert.InDelta(t, 0.0, vosMetrics.solarExportKWH, 1e-6)
		assert.InDelta(t, 5.0*0.1289, vosMetrics.grossExportCreditDollars, 1e-6)
		assert.InDelta(t, 5.0*0.1168, vosMetrics.grossImportCostDollars, 1e-6)
		assert.InDelta(t, 5.0*(0.1168-0.1289), vosMetrics.costDollars, 1e-6)
	})

	t.Run("MaxGridExportKW_CapsBatteryAndSolarExportWithoutCappingHomeLoad", func(t *testing.T) {
		t.Parallel()

		// Dual-battery system: 20 kW max discharge, 11 kW max grid export.
		// Battery starts at 28 kWh / 30 kWh (93.3%), reserve 20% (6 kWh).
		// Interval: 2 kWh home load, 3 kWh solar generation -> solar uses 3 kW of the 11 kW grid export cap,
		// leaving 8 kW of grid export capacity for battery export, while battery still covers 2 kW home load.
		limitedState := planState{
			energyKWH:       28.0,
			soc:             (28.0 / 30.0) * 100.0,
			capacityKWH:     30.0,
			maxChargeKW:     16.0,
			maxDischargeKW:  20.0,
			maxGridExportKW: 11.0,
		}
		limitedInterval := planInterval{
			durationHours:     1.0,
			importRate:        0.25,
			exportRate:        0.30,
			batteryExportRate: 0.30,
			loadKWH:           2.0,
			solarKWH:          3.0,
			minSOC:            20.0,
		}
		exportSettings := settings
		exportSettings.GridExportBatteries = true
		exportSettings.GridExportSolar = true

		_, metrics := stepPhysics(limitedState, actionCandidate{
			batteryMode: types.BatteryModeExport,
			solarMode:   types.SolarModeAny,
			targetSOC:   20.0,
		}, limitedInterval, exportSettings, 0.90)

		assert.InDelta(t, 2.0, metrics.batSuppliedHomeKWH, 1e-6, "Battery covers full home load behind the meter")
		assert.InDelta(t, 3.0, metrics.solarExportKWH, 1e-6, "Solar exports 3 kWh")
		assert.InDelta(t, 8.0, metrics.batExportKWH, 1e-6, "Battery export capped at remaining 8 kW grid export headroom")
		assert.InDelta(t, 11.0, metrics.gridExportKWH, 1e-6, "Total grid export capped at 11 kW")
		assert.InDelta(t, 0.0, metrics.solarCurtailedKW, 1e-6)

		// If solar itself exceeds 11 kW (14 kW solar, 2 kW home load covered by battery), excess 3 kW solar is curtailed
		// and battery export is 0.
		highSolarInterval := limitedInterval
		highSolarInterval.solarKWH = 14.0
		_, highSolarMetrics := stepPhysics(limitedState, actionCandidate{
			batteryMode: types.BatteryModeExport,
			solarMode:   types.SolarModeAny,
			targetSOC:   20.0,
		}, highSolarInterval, exportSettings, 0.90)
		assert.InDelta(t, 11.0, highSolarMetrics.solarExportKWH, 1e-6)
		assert.InDelta(t, 0.0, highSolarMetrics.batExportKWH, 1e-6)
		assert.InDelta(t, 11.0, highSolarMetrics.gridExportKWH, 1e-6)
		assert.InDelta(t, 3.0, highSolarMetrics.solarCurtailedKW, 1e-6)
	})

	t.Run("MaxGridImportKW_CapsGridChargingAfterHomeLoad", func(t *testing.T) {
		t.Parallel()

		// 16 kW max battery charge, 9 kW max grid import.
		// With 2 kW unmet home load and 0 solar, grid charging is capped at 9 - 2 = 7 kW.
		limitedState := planState{
			energyKWH:       6.0,
			soc:             20.0,
			capacityKWH:     30.0,
			maxChargeKW:     16.0,
			maxDischargeKW:  20.0,
			maxGridImportKW: 9.0,
		}
		chargeInterval := planInterval{
			durationHours: 1.0,
			importRate:    0.05,
			loadKWH:       2.0,
			solarKWH:      0.0,
			minSOC:        20.0,
		}
		_, metrics := stepPhysics(limitedState, actionCandidate{
			batteryMode: types.BatteryModeChargeAny,
			solarMode:   types.SolarModeAny,
			targetSOC:   100.0,
		}, chargeInterval, settings, 0.90)
		assert.InDelta(t, 7.0, metrics.gridChargeKWH, 1e-6, "Grid charge must leave room for 2 kW home load under 9 kW grid import limit")
		assert.InDelta(t, 9.0, metrics.gridImportKWH, 1e-6, "Total grid import capped at 9 kW")

		// With 5 kW solar and 2 kW home load, 3 kW surplus solar charges behind the meter and grid charge can pull full 9 kW.
		sunnyChargeInterval := chargeInterval
		sunnyChargeInterval.solarKWH = 5.0
		_, sunnyMetrics := stepPhysics(limitedState, actionCandidate{
			batteryMode: types.BatteryModeChargeAny,
			solarMode:   types.SolarModeAny,
			targetSOC:   100.0,
		}, sunnyChargeInterval, settings, 0.90)
		assert.InDelta(t, 9.0, sunnyMetrics.gridChargeKWH, 1e-6, "Solar charges behind the meter while grid import uses full 9 kW cap")
		assert.InDelta(t, 9.0, sunnyMetrics.gridImportKWH, 1e-6)
	})

	t.Run("LearnedBatteryModelAppliesDischargeOverheadAndAsymmetricEff", func(t *testing.T) {
		bm := BatteryModel{
			EffectiveCapacityKWH: 30.0,
			DischargeEff:         0.85,
			DischargeFixedKW:     0.15,
			ChargeEff:            0.92,
			Source:               "learned",
		}
		state := planState{
			energyKWH:      18.0, // 60% SOC
			soc:            60.0,
			capacityKWH:    30.0,
			maxChargeKW:    10.0,
			maxDischargeKW: 10.0,
			batteryModel:   bm,
		}
		settings := types.Settings{MinBatterySOC: 20.0}

		// 1. Active BatteryModeLoad discharge subtracts load/DischargeEff + DischargeFixedKW*dHours.
		loadInt := planInterval{durationHours: 1.0, importRate: 0.30, loadKWH: 1.70, solarKWH: 0.0, minSOC: 20.0}
		nextLoad, loadMet := stepPhysics(state, actionCandidate{
			batteryMode: types.BatteryModeLoad,
			solarMode:   types.SolarModeAny,
		}, loadInt, settings, 0.90)
		assert.InDelta(t, 1.70, loadMet.batSuppliedHomeKWH, 1e-6)
		// Expected drain: 1.70 / 0.85 + 0.15 = 2.15 kWh -> 18.0 - 2.15 = 15.85 kWh
		assert.InDelta(t, 15.85, nextLoad.energyKWH, 1e-6)
		assert.Equal(t, bm, nextLoad.batteryModel, "batteryModel must propagate across simulation steps")

		// 2. Solar-covered BatteryModeLoad (no active discharge) does NOT subtract DischargeFixedKW.
		sunnyInt := planInterval{durationHours: 1.0, importRate: 0.30, loadKWH: 1.0, solarKWH: 1.0, minSOC: 20.0}
		nextSunny, sunnyMet := stepPhysics(state, actionCandidate{
			batteryMode: types.BatteryModeLoad,
			solarMode:   types.SolarModeAny,
		}, sunnyInt, settings, 0.90)
		assert.Zero(t, sunnyMet.batSuppliedHomeKWH)
		assert.InDelta(t, 18.0, nextSunny.energyKWH, 1e-6, "idle solar-covered load must not incur active-discharge fixed overhead")

		// 3. Standby does NOT subtract DischargeFixedKW.
		nextStandby, _ := stepPhysics(state, actionCandidate{
			batteryMode: types.BatteryModeStandby,
			solarMode:   types.SolarModeAny,
		}, loadInt, settings, 0.90)
		assert.InDelta(t, 18.0, nextStandby.energyKWH, 1e-6, "standby must not incur active-discharge fixed overhead")

		// 4. BatteryModeExport with both load and grid export subtracts DischargeFixedKW once (not twice).
		exportState := state
		exportState.maxGridExportKW = 2.0
		nextExp, expMet := stepPhysics(exportState, actionCandidate{
			batteryMode: types.BatteryModeExport,
			solarMode:   types.SolarModeAny,
		}, loadInt, settings, 0.90)
		assert.InDelta(t, 1.70, expMet.batSuppliedHomeKWH, 1e-6)
		assert.InDelta(t, 2.0, expMet.batExportKWH, 1e-6)
		expectedExpDrain := (1.70+2.0)/0.85 + 0.15
		assert.InDelta(t, 18.0-expectedExpDrain, nextExp.energyKWH, 1e-6)

		// 5. BatteryModeChargeAny uses ChargeEff (0.92), distinct from DischargeEff (0.85).
		chgInt := planInterval{durationHours: 1.0, importRate: 0.10, loadKWH: 0.0, solarKWH: 0.0, minSOC: 20.0}
		nextChg, chgMet := stepPhysics(state, actionCandidate{
			batteryMode: types.BatteryModeChargeAny,
			solarMode:   types.SolarModeAny,
			targetSOC:   100.0,
		}, chgInt, settings, 0.90)
		assert.InDelta(t, 10.0, chgMet.gridChargeKWH, 1e-6)
		assert.InDelta(t, 18.0+10.0*0.92, nextChg.energyKWH, 1e-6)
	})

	t.Run("LearnedBatteryModelNearReserveAndSolarCharge", func(t *testing.T) {
		bm := BatteryModel{
			EffectiveCapacityKWH: 30.0,
			DischargeEff:         0.85,
			DischargeFixedKW:     0.15,
			ChargeEff:            0.92,
			Source:               "learned",
		}
		settings := types.Settings{MinBatterySOC: 20.0} // reserve = 6.0 kWh

		// 1. Usable energy (0.10 kWh) <= fixedOverheadKWH (0.15 kWh): must deliver 0 and never drop below reserve.
		nearReserve := planState{
			energyKWH:      6.10,
			soc:            6.10 / 30.0 * 100.0,
			capacityKWH:    30.0,
			maxChargeKW:    10.0,
			maxDischargeKW: 10.0,
			batteryModel:   bm,
		}
		loadInt := planInterval{durationHours: 1.0, importRate: 0.30, loadKWH: 1.0, solarKWH: 0.0, minSOC: 20.0}
		nextNear, nearMet := stepPhysics(nearReserve, actionCandidate{
			batteryMode: types.BatteryModeLoad,
			solarMode:   types.SolarModeAny,
		}, loadInt, settings, 0.90)
		assert.Zero(t, nearMet.batSuppliedHomeKWH)
		assert.InDelta(t, 1.0, nearMet.gridImportKWH, 1e-6)
		assert.InDelta(t, 6.10, nextNear.energyKWH, 1e-6, "battery must not discharge or dip below reserve when usable <= fixedOverheadKWH")

		// 2. Solar charging (solarToBatKWH) uses ChargeEff (0.92) rather than DischargeEff (0.85).
		nearFull := planState{
			energyKWH:      28.16, // 1.84 kWh room -> requires 1.84 / 0.92 = 2.0 kWh solar to reach 30.0 kWh
			soc:            28.16 / 30.0 * 100.0,
			capacityKWH:    30.0,
			maxChargeKW:    10.0,
			maxDischargeKW: 10.0,
			batteryModel:   bm,
		}
		solarChgInt := planInterval{durationHours: 1.0, importRate: 0.20, exportRate: 0.10, loadKWH: 1.0, solarKWH: 5.0, minSOC: 20.0}
		nextSolChg, solChgMet := stepPhysics(nearFull, actionCandidate{
			batteryMode: types.BatteryModeLoad,
			solarMode:   types.SolarModeAny,
		}, solarChgInt, settings, 0.90)
		assert.InDelta(t, 30.0, nextSolChg.energyKWH, 1e-6)
		// 5.0 solar - 1.0 home - 2.0 solarToBat = 2.0 solarExport
		assert.InDelta(t, 2.0, solChgMet.solarExportKWH, 1e-6)

		// 3. Direct solar export (BatteryModeLoad + SolarModeExport) respects fixedOverheadKWH in Kirchhoff split:
		// usable = 1.0 kWh, usableForDelivery = 1.0 - 0.15 = 0.85 kWh -> maxBatDischarge = 0.85 * 0.85 = 0.7225 kWh.
		// With 1.0 kWh load and 1.0 kWh solar, solar must cover the remaining 0.2775 kWh of home load and export 0.7225 kWh.
		tightState := planState{
			energyKWH:      7.0, // 1.0 kWh above 6.0 kWh reserve
			soc:            7.0 / 30.0 * 100.0,
			capacityKWH:    30.0,
			maxChargeKW:    10.0,
			maxDischargeKW: 10.0,
			batteryModel:   bm,
		}
		directExpInt := planInterval{durationHours: 1.0, importRate: 0.30, exportRate: 0.25, loadKWH: 1.0, solarKWH: 1.0, minSOC: 20.0}
		nextDirect, directMet := stepPhysics(tightState, actionCandidate{
			batteryMode: types.BatteryModeLoad,
			solarMode:   types.SolarModeExport,
		}, directExpInt, settings, 0.90)
		assert.InDelta(t, 0.7225, directMet.batSuppliedHomeKWH, 1e-6)
		assert.InDelta(t, 0.7225, directMet.solarExportKWH, 1e-6)
		assert.Zero(t, directMet.gridImportKWH)
		assert.InDelta(t, 6.0, nextDirect.energyKWH, 1e-6, "battery drains right to 6.0 kWh reserve including 0.15 kWh overhead")
	})

	t.Run("LearnedHeaterModelAppliesMorningBurstAndActiveHeating", func(t *testing.T) {
		hm := BatteryHeaterModel{
			Detected:     true,
			TriggerTempC: 5.0,
			PeakPowerKW:  0.80,
			FlaggedHours: 10,
		}
		t0 := time.Date(2026, 11, 20, 6, 0, 0, 0, time.UTC)
		state := planState{
			time:           t0,
			energyKWH:      18.0, // 60% SOC on 30 kWh
			soc:            60.0,
			capacityKWH:    30.0,
			maxChargeKW:    10.0,
			maxDischargeKW: 10.0,
			heaterModel:    hm,
			planStartTime:  t0,
		}
		settings := types.Settings{MinBatterySOC: 20.0}

		// 1. Cold morning (06:00, 1°C < 5°C) standby drains 0.80 * 0.50h = 0.40 kWh from battery SOC.
		coldInt := planInterval{
			startTime:     t0,
			endTime:       t0.Add(30 * time.Minute),
			durationHours: 0.50,
			importRate:    0.20,
			loadKWH:       0.5,
			minSOC:        20.0,
			tempC:         1.0,
			hasTemp:       true,
		}
		nextStby, _ := stepPhysics(state, actionCandidate{
			batteryMode: types.BatteryModeStandby,
			solarMode:   types.SolarModeAny,
		}, coldInt, settings, 0.90)
		assert.InDelta(t, 17.60, nextStby.energyKWH, 1e-6, "cold morning standby must deduct 0.40 kWh warmup burst")
		assert.InDelta(t, 0.50, nextStby.heaterState.MorningBurstUsedHours, 1e-6)

		// 2. Subsequent cold morning step (06:30) has exhausted the 0.50h burst -> 0 heater drain.
		coldInt2 := coldInt
		coldInt2.startTime = t0.Add(30 * time.Minute)
		coldInt2.endTime = t0.Add(60 * time.Minute)
		nextStby2, _ := stepPhysics(nextStby, actionCandidate{
			batteryMode: types.BatteryModeStandby,
			solarMode:   types.SolarModeAny,
		}, coldInt2, settings, 0.90)
		assert.InDelta(t, 17.60, nextStby2.energyKWH, 1e-6, "exhausted morning burst must not double-fire")

		// 3. Charging during cold morning burst diverts heaterEnergyKWH (0.40 kWh) before storing at chargeEff,
		// and keeps heaterFromGridKWH separate from gridChargeKWH (no bogus battery wear on blanket power).
		chgInt := coldInt
		chgInt.loadKWH = 0.0
		nextChg, chgMet := stepPhysics(state, actionCandidate{
			batteryMode: types.BatteryModeChargeAny,
			solarMode:   types.SolarModeAny,
			targetSOC:   100.0,
		}, chgInt, settings, 0.90)
		oneWayEff := math.Sqrt(0.90)
		// Max grid pull in 0.5h at 10 kW is 5.0 kWh: 0.40 kWh powers blanket, 4.60 kWh charges battery cells.
		assert.InDelta(t, 4.60, chgMet.gridChargeKWH, 1e-6, "gridChargeKWH must exclude resistive blanket power")
		assert.InDelta(t, 5.0, chgMet.gridImportKWH, 1e-6, "gridImportKWH includes both battery charge and blanket power")
		assert.InDelta(t, 18.0+4.60*oneWayEff, nextChg.energyKWH, 1e-6)

		// 4. Grid-connected battery sitting AT reserve (20% = 6.0 kWh) must NOT drain below reserve
		// to power the heater — remainder routes to gridImportKWH (preventing false reserve deficits).
		atReserve := state
		atReserve.energyKWH = 6.0
		atReserve.soc = 20.0
		nextResStby, resStbyMet := stepPhysics(atReserve, actionCandidate{
			batteryMode: types.BatteryModeStandby,
			solarMode:   types.SolarModeAny,
		}, coldInt, settings, 0.90)
		assert.InDelta(t, 6.0, nextResStby.energyKWH, 1e-6, "grid-connected heater must not drain battery below reserve")
		assert.InDelta(t, 0.5+0.40, resStbyMet.gridImportKWH, 1e-6, "heater power at reserve pulls from AC grid")

		// 5. Off-grid (ActionReasonGridUnavailable) drains battery SOC even at reserve.
		nextOffGrid, offGridMet := stepPhysics(atReserve, actionCandidate{
			batteryMode: types.BatteryModeStandby,
			solarMode:   types.SolarModeAny,
			reason:      types.ActionReasonGridUnavailable,
		}, coldInt, settings, 0.90)
		assert.InDelta(t, 5.60, nextOffGrid.energyKWH, 1e-6, "off-grid heater must draw from battery")
		assert.InDelta(t, 0.5, offGridMet.gridImportKWH, 1e-6)

		// 6. ChargeAny already at targetSOC (roomInBatKWH == 0) must report gridChargeKWH == 0
		// while still routing blanket energy to gridImportKWH.
		nextAtTarget, atTargetMet := stepPhysics(state, actionCandidate{
			batteryMode: types.BatteryModeChargeAny,
			solarMode:   types.SolarModeAny,
			targetSOC:   60.0,
		}, chgInt, settings, 0.90)
		assert.Zero(t, atTargetMet.gridChargeKWH, "ChargeAny at targetSOC must not report bogus gridChargeKWH for heater")
		assert.InDelta(t, 0.40, atTargetMet.gridImportKWH, 1e-6)
		assert.InDelta(t, 18.0, nextAtTarget.energyKWH, 1e-6)

		// 7. VPP event lowering overrideReserveSOC below minSOC (10% = 3.0 kWh < 20% = 6.0 kWh):
		// heater uses the lower effectiveLoadReserveKWH floor instead of stranding energy and double-importing.
		vppState := state
		vppState.energyKWH = 3.40 // 0.40 kWh above 10% VPP floor, below 20% normal reserve
		vppState.soc = 3.40 / 30.0 * 100.0
		nextVPP, vppMet := stepPhysics(vppState, actionCandidate{
			batteryMode:        types.BatteryModeExport,
			solarMode:          types.SolarModeAny,
			overrideReserveSOC: 10.0,
		}, chgInt, settings, 0.90)
		assert.InDelta(t, 3.0, nextVPP.energyKWH, 1e-6, "VPP overrideReserveSOC allows battery to cover heater down to 10% floor")
		assert.InDelta(t, 0.0, vppMet.gridImportKWH, 1e-9, "must not double-import heater energy when battery covers it down to VPP floor")
	})

	t.Run("LearnedChargeRateModelAndInitialHeatingChargeStall", func(t *testing.T) {
		t0 := time.Date(2026, 12, 11, 11, 0, 0, 0, time.UTC)
		crm := BatteryChargeRateModel{
			Learned:    true,
			BinsKW:     [5]float64{2.0, 6.0, 9.0, 12.0, 14.0},
			WarmBaseKW: 14.0,
		}
		hm := BatteryHeaterModel{
			Detected:     true,
			TriggerTempC: 6.0,
			PeakPowerKW:  0.60,
		}
		state := planState{
			time:            t0,
			planStartTime:   t0,
			energyKWH:       15.0,
			soc:             50.0,
			capacityKWH:     30.0,
			maxChargeKW:     16.0,
			maxDischargeKW:  20.0,
			heaterModel:     hm,
			chargeRateModel: crm,
		}
		settings := types.Settings{MinBatterySOC: 50.0, GridChargeBatteries: true}
		stepHrs := 1.0 / 3.0 // 20-minute interval

		// 1. Cold interval (2°C 6h-min) without active heating -> uses learned 6.0 kW (2.0 kWh in 20m), NOT 16 kW nameplate.
		coldInt := planInterval{
			startTime:     t0,
			endTime:       t0.Add(20 * time.Minute),
			durationHours: stepHrs,
			importRate:    0.20,
			minSOC:        50.0,
			tempC:         4.0,
			hasTemp:       true,
			tempMin6hC:    2.0,
			hasTempMin6h:  true,
		}
		nextCold, metCold := stepPhysics(state, actionCandidate{
			batteryMode: types.BatteryModeChargeAny,
			solarMode:   types.SolarModeAny,
			targetSOC:   100.0,
		}, coldInt, settings, 0.90)
		assert.InDelta(t, 2.0, metCold.gridChargeKWH, 1e-6, "must charge at learned 6.0 kW (2.0 kWh/20m), not 16 kW nameplate")
		assert.Equal(t, 16.0, nextCold.maxChargeKW, "nextState must preserve nameplate maxChargeKW for later warmer intervals")

		// 2. Warm interval (18°C 6h-min) after cold interval -> uses learned 14.0 kW (4.67 kWh in 20m).
		warmInt := coldInt
		warmInt.startTime = t0.Add(20 * time.Minute)
		warmInt.endTime = t0.Add(40 * time.Minute)
		warmInt.tempC = 18.0
		warmInt.tempMin6hC = 18.0
		_, metWarm := stepPhysics(nextCold, actionCandidate{
			batteryMode: types.BatteryModeChargeAny,
			solarMode:   types.SolarModeAny,
			targetSOC:   100.0,
		}, warmInt, settings, 0.90)
		assert.InDelta(t, 14.0*stepHrs, metWarm.gridChargeKWH, 1e-6)

		// 3. Active initialHeating=true at step 0 (0..20m < 30m warmup burst) stalls DC gridChargeKWH to 0
		// while still pulling heater energy (0.60 kW * 1/3h = 0.20 kWh) from grid.
		heatingState := state
		heatingState.initialHeating = true
		nextHeat, metHeat := stepPhysics(heatingState, actionCandidate{
			batteryMode: types.BatteryModeChargeAny,
			solarMode:   types.SolarModeAny,
			targetSOC:   100.0,
		}, coldInt, settings, 0.90)
		assert.Zero(t, metHeat.gridChargeKWH, "step-0 active BMS heating must stall DC battery charging")
		assert.InDelta(t, 0.60*stepHrs, metHeat.gridImportKWH, 1e-6, "heater blanket still draws power from grid")
		assert.InDelta(t, 15.0, nextHeat.energyKWH, 1e-6)

		// 4. Step 1 (20..40m) overlaps remaining 10m of 30m warmup burst -> activeChargeHours = 10m (1/6h),
		// so battery charges at 6.0 kW * (1/6h) = 1.0 kWh while heater draws 0.60 kW * (1/6h) = 0.10 kWh.
		coldIntStep1 := coldInt
		coldIntStep1.startTime = t0.Add(20 * time.Minute)
		coldIntStep1.endTime = t0.Add(40 * time.Minute)
		_, metHeat1 := stepPhysics(nextHeat, actionCandidate{
			batteryMode: types.BatteryModeChargeAny,
			solarMode:   types.SolarModeAny,
			targetSOC:   100.0,
		}, coldIntStep1, settings, 0.90)
		assert.InDelta(t, 1.0, metHeat1.gridChargeKWH, 1e-6, "step-1 partial warmup allows half-interval charging (10m @ 6kW)")
		assert.InDelta(t, 1.10, metHeat1.gridImportKWH, 1e-6, "step-1 grid import includes 1.0 kWh charge + 0.10 kWh remaining warmup heater")

		// 5. Solar DC charging during step-0 initialHeating is also stalled (only heater draws from solar).
		sunnyColdInt := coldInt
		sunnyColdInt.solarKWH = 2.0
		nextSunHeat, metSunHeat := stepPhysics(heatingState, actionCandidate{
			batteryMode: types.BatteryModeLoad,
			solarMode:   types.SolarModeAny,
		}, sunnyColdInt, settings, 0.90)
		assert.InDelta(t, 15.0, nextSunHeat.energyKWH, 1e-6, "step-0 initialHeating must stall DC solar battery charging too")
		assert.InDelta(t, 2.0-0.60*stepHrs, metSunHeat.solarExportKWH, 1e-6, "excess solar beyond heater draw exports to grid")
	})

	t.Run("AnticipatoryColdSoakPreHeatStallAndActiveReset", func(t *testing.T) {
		t0 := time.Date(2026, 12, 20, 21, 0, 0, 0, time.UTC)
		stepHrs := 1.0 / 3.0
		hm := BatteryHeaterModel{
			Detected:                 true,
			HasHeater:                true,
			TriggerTempC:             5.0,
			PeakPowerKW:              0.90,
			PreHeatStallHours:        1.0, // 60 min stall
			PreHeatStallSubZeroHours: 1.0,
			PreHeatStallColdHours:    0.5,
			StallEpisodes:            2,
			FlaggedHours:             10,
		}
		st := planState{
			time:           t0,
			energyKWH:      12.0,
			soc:            40.0,
			capacityKWH:    30.0,
			maxChargeKW:    15.0,
			maxDischargeKW: 15.0,
			heaterModel:    hm,
			planStartTime:  t0,
		}
		coldSubZero := planInterval{
			startTime:     t0,
			endTime:       t0.Add(20 * time.Minute),
			durationHours: stepHrs,
			importRate:    0.10,
			exportRate:    0.05,
			minSOC:        20.0,
			tempC:         -4.0,
			hasTemp:       true,
			tempMin6hC:    -4.0,
			hasTempMin6h:  true,
		}

		// 1. While warm (idleColdHours=0), charging immediately flows without pre-heat stall.
		warmNext, warmMet := stepPhysics(st, actionCandidate{
			batteryMode: types.BatteryModeChargeAny,
			solarMode:   types.SolarModeAny,
			targetSOC:   100.0,
		}, coldSubZero, settings, 0.90)
		assert.Greater(t, warmMet.gridChargeKWH, 4.0, "warm battery should charge immediately without pre-heat stall")
		assert.Zero(t, warmNext.preHeatRemainingHours)

		// 2. Sitting idle in sub-zero (-4°C) for 14 steps (4.67h * 1.25x = 5.83h >= 5.5h) triggers pre-heat stall.
		soaked := st
		for i := range 14 {
			it := coldSubZero
			it.startTime = t0.Add(time.Duration(i*20) * time.Minute)
			it.endTime = it.startTime.Add(20 * time.Minute)
			soaked, _ = stepPhysics(soaked, actionCandidate{
				batteryMode: types.BatteryModeStandby,
				solarMode:   types.SolarModeAny,
			}, it, settings, 0.90)
		}
		assert.InDelta(t, 1.0, soaked.preHeatRemainingHours, 1e-6, "cold-soaked battery must anticipate 1.0h pre-heat stall")

		// 3. First 3 ChargeAny steps (60 min) are stalled on resistive heating; 4th step charges normally.
		cur := soaked
		for i := range 3 {
			it := coldSubZero
			it.startTime = t0.Add(time.Duration((14+i)*20) * time.Minute)
			it.endTime = it.startTime.Add(20 * time.Minute)
			var m intervalMetrics
			cur, m = stepPhysics(cur, actionCandidate{
				batteryMode: types.BatteryModeChargeAny,
				solarMode:   types.SolarModeAny,
				targetSOC:   100.0,
			}, it, settings, 0.90)
			assert.Zero(t, m.gridChargeKWH, "pre-heat stall step %d should deliver 0 DC charge", i)
			assert.InDelta(t, 0.90*stepHrs, m.gridImportKWH, 1e-6, "pre-heat stall step %d should draw heater power", i)
		}
		assert.InDelta(t, 0.0, cur.preHeatRemainingHours, 1e-6)

		it4 := coldSubZero
		it4.startTime = t0.Add(3 * time.Hour)
		it4.endTime = it4.startTime.Add(20 * time.Minute)
		_, m4 := stepPhysics(cur, actionCandidate{
			batteryMode: types.BatteryModeChargeAny,
			solarMode:   types.SolarModeAny,
			targetSOC:   100.0,
		}, it4, settings, 0.90)
		assert.Greater(t, m4.gridChargeKWH, 4.0, "step after pre-heat completes should charge at full power")

		// 4. Non-resetting step-0 heating timer: after 20m in prev hour + 20m in current hour = 40m elapsed of 60m stall -> 20m remains.
		now := t0.Add(20 * time.Minute) // 21:20 (20m into current hour)
		lastAct := &types.Action{
			Timestamp:    t0, // 21:00
			SystemStatus: types.SystemStatus{BatteryHeating: true},
		}
		hist := []types.EnergyStats{
			{TSHourStart: t0.Add(-1 * time.Hour), HadBatteryHeating: true, PreHeatStallMinutes: 20},
		}
		_, rem := estimateInitialThermalState(now, types.SystemStatus{BatteryHeating: true}, lastAct, hist, nil, hm, -4.0, true)
		assert.InDelta(t, 1.0/3.0, rem, 0.02, "step-0 active heating should subtract elapsed heating duration without double-counting across hour boundary")

		// 5. Historical per-hour weather cold soak: 5 idle hours at -3°C (5 * 1.25 = 6.25h >= 5.5h) even if current temp is +2°C.
		histWeather := []types.Weather{{
			TSDayStart: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC),
			ForecastHours: []types.HourlyWeather{
				{TSHourStart: t0.Add(-5 * time.Hour), TemperatureC: -3.0},
				{TSHourStart: t0.Add(-4 * time.Hour), TemperatureC: -3.0},
				{TSHourStart: t0.Add(-3 * time.Hour), TemperatureC: -3.0},
				{TSHourStart: t0.Add(-2 * time.Hour), TemperatureC: -3.0},
				{TSHourStart: t0.Add(-1 * time.Hour), TemperatureC: -3.0},
			},
		}}
		coldIdleHist := []types.EnergyStats{
			{TSHourStart: t0.Add(-5 * time.Hour), BatteryChargedKWH: 0.1, BatteryUsedKWH: 0.1},
			{TSHourStart: t0.Add(-4 * time.Hour), BatteryChargedKWH: 0.1, BatteryUsedKWH: 0.1},
			{TSHourStart: t0.Add(-3 * time.Hour), BatteryChargedKWH: 0.1, BatteryUsedKWH: 0.1},
			{TSHourStart: t0.Add(-2 * time.Hour), BatteryChargedKWH: 0.1, BatteryUsedKWH: 0.1},
			{TSHourStart: t0.Add(-1 * time.Hour), BatteryChargedKWH: 0.1, BatteryUsedKWH: 0.1},
		}
		idleH, remCold := estimateInitialThermalState(t0, types.SystemStatus{BatteryCapacityKWH: 30}, nil, coldIdleHist, histWeather, hm, 2.0, true)
		assert.GreaterOrEqual(t, idleH, 5.5, "5 sub-zero idle hours at 1.25x weight should accumulate 6.25h cold soak")
		assert.InDelta(t, 0.5, remCold, 1e-6, "cold-soaked battery at +2°C should arm cold-bin pre-heat stall")

		// 6. Just-finished ChargeAny pre-heat (BatteryHeating cleared while BatteryKW < activeThermalKW) must return (0, 0).
		justFinishedNow := t0.Add(3 * time.Minute) // 21:03
		justFinishedLastAct := &types.Action{
			Timestamp:    t0.Add(-19 * time.Minute), // 20:41
			BatteryMode:  types.BatteryModeChargeAny,
			SystemStatus: types.SystemStatus{BatteryHeating: true, BatteryKW: -0.87, BatteryCapacityKWH: 30},
		}
		idleDone, remDone := estimateInitialThermalState(justFinishedNow, types.SystemStatus{BatteryCapacityKWH: 30, BatteryKW: 0.05}, justFinishedLastAct, coldIdleHist, histWeather, hm, -2.0, true)
		assert.Zero(t, idleDone, "just-finished ChargeAny pre-heat must clear idleColdHours")
		assert.Zero(t, remDone, "just-finished ChargeAny pre-heat must clear preHeatRemainingHours")

		// 7. Passive Standby, Paused, or DryRun heating in lastAction must NOT clear cold soak when history shows long cold soak.
		standbyLastAct := *justFinishedLastAct
		standbyLastAct.BatteryMode = types.BatteryModeStandby
		idleStandby, remStandby := estimateInitialThermalState(justFinishedNow, types.SystemStatus{BatteryCapacityKWH: 30, BatteryKW: 0.05}, &standbyLastAct, coldIdleHist, histWeather, hm, -2.0, true)
		assert.GreaterOrEqual(t, idleStandby, 5.5, "Standby heating in lastAction must not bypass cold-soak check")
		assert.InDelta(t, 1.0, remStandby, 1e-6)

		pausedLastAct := *justFinishedLastAct
		pausedLastAct.Paused = true
		idlePaused, remPaused := estimateInitialThermalState(justFinishedNow, types.SystemStatus{BatteryCapacityKWH: 30, BatteryKW: 0.05}, &pausedLastAct, coldIdleHist, histWeather, hm, -2.0, true)
		assert.GreaterOrEqual(t, idlePaused, 5.5, "Paused ChargeAny heating in lastAction must not bypass cold-soak check")
		assert.InDelta(t, 1.0, remPaused, 1e-6)

		dryRunLastAct := *justFinishedLastAct
		dryRunLastAct.DryRun = true
		idleDryRun, remDryRun := estimateInitialThermalState(justFinishedNow, types.SystemStatus{BatteryCapacityKWH: 30, BatteryKW: 0.05}, &dryRunLastAct, coldIdleHist, histWeather, hm, -2.0, true)
		assert.GreaterOrEqual(t, idleDryRun, 5.5, "DryRun ChargeAny heating in lastAction must not bypass cold-soak check")
		assert.InDelta(t, 1.0, remDryRun, 1e-6)

		// 8. Active heating at :05 past the hour with just-completed hour unsynced bridges the 1h sync lag without double-counting.
		unsyncedNow := t0.Add(5 * time.Minute) // 21:05 (hour 20:00-21:00 unsynced, hour 19:00-20:00 synced with 20m stall)
		unsyncedLastAct := &types.Action{
			Timestamp:    t0.Add(-15 * time.Minute), // 20:45
			SystemStatus: types.SystemStatus{BatteryHeating: true},
		}
		unsyncedHist := []types.EnergyStats{
			{TSHourStart: t0.Add(-2 * time.Hour), HadBatteryHeating: true, PreHeatStallMinutes: 20},
		}
		_, remUnsynced := estimateInitialThermalState(unsyncedNow, types.SystemStatus{BatteryHeating: true}, unsyncedLastAct, unsyncedHist, nil, hm, -4.0, true)
		assert.InDelta(t, 1.0/3.0, remUnsynced, 0.02, "unsynced just-completed hour should bridge 1h lag and credit 20m prior stall + 20m lastAction")

		// 9. Synced non-heating hour at expectedEnd-1h must stop the walk (never bridge over a non-heating hour).
		nonHeatingGapHist := []types.EnergyStats{
			{TSHourStart: t0.Add(-2 * time.Hour), HadBatteryHeating: true, PreHeatStallMinutes: 40},
			{TSHourStart: t0.Add(-1 * time.Hour), HadBatteryHeating: false, PreHeatStallMinutes: 0},
		}
		_, remNonHeat := estimateInitialThermalState(unsyncedNow, types.SystemStatus{BatteryHeating: true}, unsyncedLastAct, nonHeatingGapHist, nil, hm, -4.0, true)
		assert.InDelta(t, 2.0/3.0, remNonHeat, 0.02, "synced non-heating hour must stop elapsed walk and only credit 20m from lastAction")
	})

	t.Run("PreHeat_InitialHeatingStandbyDoesNotZeroOrReEnter", func(t *testing.T) {
		t0 := time.Date(2026, 12, 20, 4, 0, 0, 0, time.UTC)
		stepHrs := 1.0 / 3.0
		hm := BatteryHeaterModel{
			Detected:                 true,
			HasHeater:                true,
			TriggerTempC:             5.0,
			PeakPowerKW:              0.90,
			PreHeatStallHours:        1.0,
			PreHeatStallSubZeroHours: 1.0,
			PreHeatStallColdHours:    0.5,
			StallEpisodes:            2,
			FlaggedHours:             10,
		}
		st := planState{
			time:                  t0,
			energyKWH:             12.0,
			soc:                   40.0,
			capacityKWH:           30.0,
			maxChargeKW:           15.0,
			maxDischargeKW:        15.0,
			heaterModel:           hm,
			initialHeating:        true,
			preHeatRemainingHours: 1.0,
			planStartTime:         t0,
		}
		it0 := planInterval{
			startTime:     t0,
			endTime:       t0.Add(20 * time.Minute),
			durationHours: stepHrs,
			importRate:    0.10,
			exportRate:    0.05,
			minSOC:        20.0,
			tempC:         -4.0,
			hasTemp:       true,
			tempMin6hC:    -4.0,
			hasTempMin6h:  true,
		}

		// Standby during initialHeating should decrement preHeatRemainingHours proportionally (1.0 -> 2/3), NOT zero it.
		s1, _ := stepPhysics(st, actionCandidate{batteryMode: types.BatteryModeStandby, solarMode: types.SolarModeAny}, it0, settings, 0.90)
		assert.InDelta(t, 2.0/3.0, s1.preHeatRemainingHours, 1e-6, "Standby with active heater must not zero preHeatRemainingHours")

		// Finish remaining 40m of pre-heat via ChargeAny; initialHeating must be cleared so step 3 charges cleanly.
		cur := s1
		for i := 1; i <= 2; i++ {
			it := it0
			it.startTime = t0.Add(time.Duration(i*20) * time.Minute)
			it.endTime = it.startTime.Add(20 * time.Minute)
			var m intervalMetrics
			cur, m = stepPhysics(cur, actionCandidate{batteryMode: types.BatteryModeChargeAny, solarMode: types.SolarModeAny, targetSOC: 100.0}, it, settings, 0.90)
			assert.Zero(t, m.gridChargeKWH, "remaining pre-heat step %d must stay stalled", i)
		}
		assert.Zero(t, cur.preHeatRemainingHours)
		assert.False(t, cur.initialHeating, "initialHeating must clear once preHeatRemainingHours finishes")
		assert.Greater(t, cur.heaterState.MorningBurstUsedHours, 0.0, "early-morning pre-heat must credit MorningBurstUsedHours")

		// Next step at 05:00 must charge immediately without legacy initialHeating re-entry.
		it3 := it0
		it3.startTime = t0.Add(time.Hour)
		it3.endTime = it3.startTime.Add(20 * time.Minute)
		_, m3 := stepPhysics(cur, actionCandidate{batteryMode: types.BatteryModeChargeAny, solarMode: types.SolarModeAny, targetSOC: 100.0}, it3, settings, 0.90)
		assert.Greater(t, m3.gridChargeKWH, 4.0, "step after pre-heat must charge at full power")
	})

	t.Run("PreHeat_SolarExportDisabledTinySolarAndWarmThaw", func(t *testing.T) {
		t0 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
		stepHrs := 1.0 / 3.0
		hm := BatteryHeaterModel{
			Detected:                 true,
			HasHeater:                true,
			TriggerTempC:             5.0,
			PeakPowerKW:              0.90,
			PreHeatStallHours:        1.0,
			PreHeatStallSubZeroHours: 1.0,
			PreHeatStallColdHours:    0.5,
			StallEpisodes:            2,
			FlaggedHours:             10,
		}
		st := planState{
			time:                  t0,
			energyKWH:             12.0,
			soc:                   40.0,
			capacityKWH:           30.0,
			maxChargeKW:           15.0,
			maxDischargeKW:        15.0,
			heaterModel:           hm,
			preHeatRemainingHours: 1.0,
			idleColdHours:         3.0,
			planStartTime:         t0,
		}
		coldSunny := planInterval{
			startTime:     t0,
			endTime:       t0.Add(20 * time.Minute),
			durationHours: stepHrs,
			importRate:    0.15,
			exportRate:    0.05,
			minSOC:        20.0,
			solarKWH:      2.0,
			loadKWH:       0.5,
			tempC:         -2.0,
			hasTemp:       true,
		}

		// SolarModeExport must NOT trigger solar pre-heat stall.
		sExp, _ := stepPhysics(st, actionCandidate{batteryMode: types.BatteryModeStandby, solarMode: types.SolarModeExport}, coldSunny, settings, 0.90)
		assert.InDelta(t, 1.0, sExp.preHeatRemainingHours, 1e-6, "SolarModeExport must not consume preHeatRemainingHours")

		// BatteryModeExport must NOT trigger solar pre-heat stall.
		sBatExp, _ := stepPhysics(st, actionCandidate{batteryMode: types.BatteryModeExport, solarMode: types.SolarModeAny}, coldSunny, settings, 0.90)
		assert.InDelta(t, 1.0, sBatExp.preHeatRemainingHours, 1e-6, "BatteryModeExport must not clear preHeatRemainingHours via discharge")

		// Tiny solar surplus (0.01 kWh = 0.03 kW < minSolarGenerationKW 0.05 kW) must NOT trigger solar pre-heat stall.
		tinySolar := coldSunny
		tinySolar.solarKWH = 0.51
		tinySolar.loadKWH = 0.50
		sTiny, _ := stepPhysics(st, actionCandidate{batteryMode: types.BatteryModeStandby, solarMode: types.SolarModeAny}, tinySolar, settings, 0.90)
		assert.InDelta(t, 1.0, sTiny.preHeatRemainingHours, 1e-6, "tiny solar surplus must not trigger pre-heat")

		// Light discharge (1.2 kW < 0.08*30 kW = 2.4 kW) must NOT clear preHeatRemainingHours.
		lightLoad := coldSunny
		lightLoad.solarKWH = 0
		lightLoad.loadKWH = 0.4 // 1.2 kW over 20m
		sLight, _ := stepPhysics(st, actionCandidate{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny}, lightLoad, settings, 0.90)
		assert.InDelta(t, 1.0, sLight.preHeatRemainingHours, 1e-6, "light discharge must not clear armed preHeatRemainingHours")

		// Warm ambient (>= TriggerTempC) thaws idleColdHours and clears stale preHeatRemainingHours.
		warmIt := coldSunny
		warmIt.solarKWH = 0
		warmIt.loadKWH = 0.2
		warmIt.tempC = 8.0
		curWarm := st
		for range 6 {
			curWarm, _ = stepPhysics(curWarm, actionCandidate{batteryMode: types.BatteryModeStandby, solarMode: types.SolarModeAny}, warmIt, settings, 0.90)
		}
		assert.Less(t, curWarm.idleColdHours, batteryColdSoakThresholdHours, "warm ambient must decay idleColdHours")
		assert.Zero(t, curWarm.preHeatRemainingHours, "warm ambient thaw must clear stale preHeatRemainingHours")
	})
}

// TestCalculateTerminalValuation tests ending battery valuation (replacement cost vs banked credit).
func TestCalculateTerminalValuation(t *testing.T) {
	t.Parallel()

	settings := types.Settings{
		MinBatterySOC: 20,
	}

	postHorizon := postHorizonValuation{
		knownPostHorizonRate: 0.08,
		postHorizonSlices: []postHorizonLoadSlice{
			{loadKWH: defaultPostHorizonLoadKWH, importRate: 0.08},
		},
	}

	capacityKWH := 13.5
	roundTripEff := 0.90

	t.Run("EndingBelowReserve_PenalizedByRechargeCost", func(t *testing.T) {
		t.Parallel()

		// Ending at 15% SOC (target is 25% with 5% buffer)
		finalState := planState{
			energyKWH: capacityKWH * 0.15,
			soc:       15,
		}

		valuation := calculateTerminalValuation(finalState, postHorizon, settings, nil, capacityKWH, roundTripEff)
		assert.True(t, valuation > 0, "ending below reserve must produce a positive penalty cost")
	})

	t.Run("EndingAboveReserve_CreditedForBankedEnergy", func(t *testing.T) {
		t.Parallel()

		// Ending at 80% SOC (surplus energy banked in battery)
		finalState := planState{
			energyKWH: capacityKWH * 0.80,
			soc:       80,
		}

		valuation := calculateTerminalValuation(finalState, postHorizon, settings, nil, capacityKWH, roundTripEff)
		assert.True(t, valuation < 0, "ending above reserve must produce a negative cost (credit)")
	})

	t.Run("UsesLearnedBatteryModelEfficienciesToPreserveAntiHoarding", func(t *testing.T) {
		t.Parallel()
		// With learned DischargeEff = 0.82 (< sqrt(0.90)*0.95 = 0.901), terminal Tier 1 credit
		// must use 0.82 * 0.95 * R (strictly less than in-horizon discharge saving 0.82 * R),
		// preserving the 5% anti-hoarding invariant.
		bm := BatteryModel{
			EffectiveCapacityKWH: capacityKWH,
			DischargeEff:         0.82,
			ChargeEff:            0.91,
			Source:               "learned",
		}
		targetEnergy := capacityKWH * 0.20
		finalState := planState{
			energyKWH:    targetEnergy + 1.0, // 1.0 kWh DC banked above reserve
			soc:          (targetEnergy + 1.0) / capacityKWH * 100.0,
			batteryModel: bm,
		}
		val := calculateTerminalValuation(finalState, postHorizon, settings, nil, capacityKWH, roundTripEff)
		expectedCredit := 1.0 * postHorizon.knownPostHorizonRate * 0.82 * terminalTier1DiscountFactor
		assert.InDelta(t, -expectedCredit, val, 1e-6)
		assert.Less(t, -val, 1.0*postHorizon.knownPostHorizonRate*0.82, "terminal credit must stay strictly below in-horizon discharge saving")
	})

	t.Run("TerminalValuation_StrictConcavityAndPenalty", func(t *testing.T) {
		t.Parallel()

		// 1. Deficit penalty rate >= $1.00/kWh
		deficitState := planState{
			energyKWH: capacityKWH * 0.10, // 10% below 20% reserve
			soc:       10,
		}
		penaltyVal := calculateTerminalValuation(deficitState, postHorizon, settings, nil, capacityKWH, roundTripEff)
		deficitKWH := (capacityKWH * 0.20) - (capacityKWH * 0.10)
		assert.GreaterOrEqual(t, penaltyVal, deficitKWH*1.0, "Deficit penalty rate must be at least $1.00/kWh")

		// 2. Strict concavity: marginal value of first 4 hours of load displacement > marginal value of excess
		// With default avgLoadKW = 1.5, 4 hours = 6.0 kWh of surplus.
		targetEnergy := capacityKWH * 0.20 // 2.7 kWh
		stateAtPeakCap := planState{
			energyKWH: targetEnergy + 6.0,
			soc:       ((targetEnergy + 6.0) / capacityKWH) * 100.0,
		}
		stateAtExcess := planState{
			energyKWH: targetEnergy + 8.0,
			soc:       ((targetEnergy + 8.0) / capacityKWH) * 100.0,
		}
		stateAtReserve := planState{
			energyKWH: targetEnergy,
			soc:       20.0,
		}

		valReserve := calculateTerminalValuation(stateAtReserve, postHorizon, settings, nil, capacityKWH, roundTripEff)
		valPeakCap := calculateTerminalValuation(stateAtPeakCap, postHorizon, settings, nil, capacityKWH, roundTripEff)
		valExcess := calculateTerminalValuation(stateAtExcess, postHorizon, settings, nil, capacityKWH, roundTripEff)

		marginalCreditFirst6KWH := (-valPeakCap - -valReserve) / 6.0
		marginalCreditExcess2KWH := (-valExcess - -valPeakCap) / 2.0

		assert.Greater(t, marginalCreditFirst6KWH, marginalCreditExcess2KWH, "Terminal credit must exhibit strict concavity (diminishing returns)")
	})

	t.Run("FreeNights_ZeroPostHorizonRate_DoesNotCreditEndingAboveReserve", func(t *testing.T) {
		t.Parallel()

		zeroPostHorizon := postHorizonValuation{
			knownPostHorizonRate: 0.0, // Free nights / weekends ahead
		}

		peakTimeline := []planInterval{
			{
				importRate: 0.35, // High rate at end of horizon
				minSOC:     20.0,
			},
		}

		surplusState := planState{
			energyKWH: capacityKWH * 0.80, // 80% SOC (surplus above 20% reserve)
			soc:       80.0,
		}

		valuation := calculateTerminalValuation(surplusState, zeroPostHorizon, settings, peakTimeline, capacityKWH, roundTripEff)
		assert.InDelta(t, 0.0, valuation, 0.0001, "Free post-horizon electricity ($0) must not be overridden with timeline rate to credit surplus energy")
	})

	t.Run("EndingWithinReserveTolerance_NoPenaltyOrCredit", func(t *testing.T) {
		t.Parallel()

		// Ending at 19.95% SOC when target reserve is 20.0% (within 0.1% tolerance)
		finalState := planState{
			energyKWH: capacityKWH * 0.1995,
			soc:       19.95,
		}

		valuation := calculateTerminalValuation(finalState, postHorizon, settings, nil, capacityKWH, roundTripEff)
		assert.Equal(t, 0.0, valuation, "ending within 0.1% reserve tolerance must produce zero penalty or credit")
	})

	t.Run("ScheduledTOUReserveDeficit_ValuedAtReplacementRate", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 6, 15, 22, 0, 0, 0, time.UTC)
		// Lowest reserve on the timeline is 20% (Off-Peak), and the last interval is Super Off-Peak with 90% minSOC.
		// Even if settings.MinBatterySOC is left at a stale 60% from Simple mode before the user switched to
		// variable reserve, calculateTerminalValuation must use the lowest minSOC on the timeline (20%) as
		// baseReserveSOC and the final interval's minSOC (90%) as targetReserveSOC.
		sopTimeline := []planInterval{
			{startTime: now.Add(-time.Hour), endTime: now, minSOC: 20.0, importRate: 0.12},
			{startTime: now, endTime: now.Add(time.Hour), minSOC: 90.0, importRate: 0.055},
		}
		// Ending at 40% SOC (above timeline lowest reserve 20%, but below scheduled TOU reserve 90%)
		finalState := planState{
			energyKWH: capacityKWH * 0.40,
			soc:       40.0,
		}
		chargeSettings := settings
		chargeSettings.MinBatterySOC = 60.0 // Stale Simple-mode value that must be ignored
		chargeSettings.GridChargeBatteries = true

		valuation := calculateTerminalValuation(finalState, postHorizon, chargeSettings, sopTimeline, capacityKWH, roundTripEff)
		// Deficit is (90% - 40%) * capacityKWH in stored DC energy, requiring deficitKWH / oneWayEff of AC grid import
		deficitKWH := (0.90 - 0.40) * capacityKWH
		expectedCost := (deficitKWH / math.Sqrt(roundTripEff)) * postHorizon.knownPostHorizonRate
		assert.InDelta(t, expectedCost, valuation, 1e-4, "ending below scheduled TOU reserve with grid charging enabled must be valued at replacement rate using timeline minSOC")
	})

	t.Run("ScheduledTOUReserveDeficit_NoGridCharge_UsesBaseReserveNoCliff", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 12, 21, 14, 20, 0, 0, time.UTC)
		// Stepped reserve: 15% during On-Peak, 20% overnight, 40% during 14:00-16:00 at horizon end.
		// With GridChargeBatteries=false, ending at 30% (above baseReserve=15%, below final minSOC=40%)
		// must NOT incur a $1.00/kWh emergency deficit penalty; instead it must be credited smoothly
		// above baseReserve=15% via post-horizon slices.
		steppedTimeline := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), minSOC: 15.0, importRate: 0.3206},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), minSOC: 20.0, importRate: 0.2847},
			{startTime: now.Add(2 * time.Hour), endTime: now.Add(3 * time.Hour), minSOC: 40.0, importRate: 0.2847},
		}
		noChargeSettings := settings
		noChargeSettings.GridChargeBatteries = false
		noChargeSettings.MinBatterySOC = 15.0

		finalState := planState{
			energyKWH: capacityKWH * 0.30,
			soc:       30.0,
		}
		ph := postHorizonValuation{
			knownPostHorizonRate: 0.31,
			postHorizonSlices: []postHorizonLoadSlice{
				{loadKWH: 4.0, importRate: 0.3206},
			},
		}

		valuation := calculateTerminalValuation(finalState, ph, noChargeSettings, steppedTimeline, capacityKWH, roundTripEff)
		// Energy above baseReserve (15%) is 15% of capacityKWH, valued negatively (credit) at Tier 1 slice rate.
		assert.Less(t, valuation, 0.0, "ending above base reserve with GridChargeBatteries=false must receive banked credit, not a penalty")
		oneWayEff := math.Sqrt(roundTripEff)
		expectedCredit := -(capacityKWH * 0.15) * (0.3206 * oneWayEff * terminalTier1DiscountFactor)
		assert.InDelta(t, expectedCredit, valuation, 1e-4)
	})

	t.Run("BaseReserveDeficit_NoGridCharge_StillPenalized", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 12, 21, 14, 20, 0, 0, time.UTC)
		steppedTimeline := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), minSOC: 15.0, importRate: 0.3206},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), minSOC: 40.0, importRate: 0.2847},
		}
		noChargeSettings := settings
		noChargeSettings.GridChargeBatteries = false
		noChargeSettings.MinBatterySOC = 15.0

		// Ending at 12% (< baseReserve 15% - 0.75% tolerance) must still incur the emergency deficit penalty.
		finalState := planState{
			energyKWH: capacityKWH * 0.12,
			soc:       12.0,
		}

		valuation := calculateTerminalValuation(finalState, postHorizon, noChargeSettings, steppedTimeline, capacityKWH, roundTripEff)
		oneWayEff := math.Sqrt(roundTripEff)
		deficitKWH := (0.15 - 0.12) * capacityKWH
		expectedPenalty := (deficitKWH / oneWayEff) * minReserveDeficitPenaltyDollarsPerKWH
		assert.InDelta(t, expectedPenalty, valuation, 1e-4, "ending below base emergency reserve must still incur the $1.00/kWh deficit penalty")
	})

	t.Run("ScheduledTOUReserveDeficit_ChargingDisabled_UsesBaseReserve", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 12, 21, 14, 20, 0, 0, time.UTC)
		steppedTimeline := []planInterval{
			{startTime: now, endTime: now.Add(time.Hour), minSOC: 15.0, importRate: 0.3206},
			{startTime: now.Add(time.Hour), endTime: now.Add(2 * time.Hour), minSOC: 40.0, importRate: 0.2847},
		}
		chargeEnabledSettings := settings
		chargeEnabledSettings.GridChargeBatteries = true
		chargeEnabledSettings.MinBatterySOC = 15.0

		finalState := planState{
			energyKWH:        capacityKWH * 0.30,
			soc:              30.0,
			chargingDisabled: true,
		}
		ph := postHorizonValuation{
			knownPostHorizonRate: 0.31,
			postHorizonSlices:    []postHorizonLoadSlice{{loadKWH: 4.0, importRate: 0.3206}},
		}

		valuation := calculateTerminalValuation(finalState, ph, chargeEnabledSettings, steppedTimeline, capacityKWH, roundTripEff)
		assert.Less(t, valuation, 0.0, "when chargingDisabled=true, elevated final minSOC must not penalize ending above baseReserve")
	})

	t.Run("NegativePostHorizonRate_DoesNotPenalizeStoredEnergy", func(t *testing.T) {
		t.Parallel()

		negPostHorizon := postHorizonValuation{
			knownPostHorizonRate: -0.05,
		}
		surplusState := planState{
			energyKWH: capacityKWH * 0.80,
			soc:       80.0,
		}

		valuation := calculateTerminalValuation(surplusState, negPostHorizon, settings, nil, capacityKWH, roundTripEff)
		assert.InDelta(t, 0.0, valuation, 1e-6, "Negative post-horizon rate must be floored at 0.0 so banked energy is never penalized")
	})

	t.Run("PerHourPostHorizonSlices_ValuesEachSliceAtConsumptionRate", func(t *testing.T) {
		t.Parallel()

		oneWayEff := math.Sqrt(roundTripEff)
		targetEnergy := capacityKWH * 0.20 // 2.7 kWh (usable capacity = 10.8 kWh)
		slicePostHorizon := postHorizonValuation{
			knownPostHorizonRate:       0.25, // Higher 4h mean than lowest slice (0.10)
			postHorizonSolarSurplusKWH: 6.8,  // Leaves 10.8 - 6.8 = 4.0 kWh of Tier 2 headroom after morning load drains
			postHorizonSlices: []postHorizonLoadSlice{
				{loadKWH: 1.0, importRate: 0.30},
				{loadKWH: 2.0, importRate: 0.10},
			},
		}

		// 1. 2.5 kWh DC above reserve:
		// - Slice 0 (1.0 kWh AC load) consumes 1.0 / oneWayEff kWh DC, displacing 1.0 kWh AC at $0.30
		// - Remaining (2.5 - 1.0/oneWayEff) kWh DC is credited at $0.10 * oneWayEff (with 0.95 Tier 1 discount)
		state25 := planState{
			energyKWH: targetEnergy + 2.5,
			soc:       ((targetEnergy + 2.5) / capacityKWH) * 100.0,
		}
		val25 := calculateTerminalValuation(state25, slicePostHorizon, settings, nil, capacityKWH, roundTripEff)
		remAfterSlice0 := 2.5 - (1.0 / oneWayEff)
		expected25 := -((1.0 * 0.30 * terminalTier1DiscountFactor) + (remAfterSlice0 * 0.10 * oneWayEff * terminalTier1DiscountFactor))
		assert.InDelta(t, expected25, val25, 1e-6, "Each post-horizon slice must be valued at the rate of the hour when it is consumed")

		// 2. 6.5 kWh DC above reserve:
		// - 3.0 / oneWayEff kWh DC covered by Tier 1 slices (displacing 1.0 kWh AC @ $0.30 + 2.0 kWh AC @ $0.10)
		// - Remaining (6.5 - 3.0/oneWayEff) kWh DC <= unfilledBySolarKWH (10.8 - 6.8 = 4.0 kWh), credited at Tier 2 replacementRate ($0.25 * oneWayEff * 0.95 * 0.70)
		state65 := planState{
			energyKWH: targetEnergy + 6.5,
			soc:       ((targetEnergy + 6.5) / capacityKWH) * 100.0,
		}
		val65 := calculateTerminalValuation(state65, slicePostHorizon, settings, nil, capacityKWH, roundTripEff)
		tier1Full := (1.0 * 0.30 * terminalTier1DiscountFactor) + (2.0 * 0.10 * terminalTier1DiscountFactor)
		tier2Rate := 0.25 * oneWayEff * terminalTier1DiscountFactor * terminalSurplusDiscountFactor
		remAfterTier1 := 6.5 - (3.0 / oneWayEff)
		expected65 := -(tier1Full + remAfterTier1*tier2Rate)
		assert.InDelta(t, expected65, val65, 1e-6, "Tier 2 must value surplus at replacementRate and not double-subtract postHorizonLoadKWH from unfilledBySolarKWH")
	})

	t.Run("BuyAllSellAll_PrioritizesAvoidedSolarRechargeBeforePostHorizonSlices", func(t *testing.T) {
		t.Parallel()
		targetEnergy := capacityKWH * 0.20 // 2.7 kWh
		vosPrice := types.Price{
			DollarsPerKWH: 0.1168,
			BuyAllSellAll: true,
		}
		sunnyTL := []planInterval{
			{durationHours: 1.0, price: vosPrice, importRate: 0.1168, solarKWH: 3.0, minSOC: 20.0},
		}
		// Dark post-horizon slices (6.0 kWh load) that would completely exhaust a small 2.0 kWh DC delta
		// and apply the 0.95 * oneWayEff (~0.901x) haircut if evaluated before BuyAllSellAll.
		darkPostHorizon := postHorizonValuation{
			knownPostHorizonRate: 0.1168,
			postHorizonSlices: []postHorizonLoadSlice{
				{loadKWH: 6.0, importRate: 0.1168},
			},
		}
		vosSettings := settings
		vosSettings.GridExportSolar = true

		stateSmallDelta := planState{
			energyKWH: targetEnergy + 2.0,
			soc:       ((targetEnergy + 2.0) / capacityKWH) * 100.0,
		}
		valSolarSite := calculateTerminalValuation(stateSmallDelta, darkPostHorizon, vosSettings, sunnyTL, capacityKWH, roundTripEff)
		assert.InDelta(t, -(2.0 * 0.1168), valSolarSite, 1e-6,
			"BuyAllSellAll solar site must credit retained DC energy at replacementRate (1.0x) even when postHorizonSlices would exhaust remainingKWH")

		// Battery-only site (zero solar in timeline and post-horizon) falls through to normal Tier 1 slice valuation.
		darkTL := []planInterval{
			{durationHours: 1.0, price: vosPrice, importRate: 0.1168, solarKWH: 0.0, minSOC: 20.0},
		}
		valBatOnly := calculateTerminalValuation(stateSmallDelta, darkPostHorizon, vosSettings, darkTL, capacityKWH, roundTripEff)
		assert.InDelta(t, -(2.0 * 0.1168 * math.Sqrt(roundTripEff) * terminalTier1DiscountFactor), valBatOnly, 1e-6,
			"Battery-only BuyAllSellAll site without solar uses standard postHorizonSlices valuation")
	})

	t.Run("NEM2_SolarSiteValuesRetainedEnergyAtSolarExportFloor", func(t *testing.T) {
		t.Parallel()
		targetEnergy := capacityKWH * 0.20 // 2.7 kWh
		nem2Price := types.Price{
			DollarsPerKWH:                 0.22558,
			SeparateGenerationCredit:      true,
			GenerationCreditDollarsPerKWH: 0.21328,
		}
		sunnyTL := []planInterval{
			{durationHours: 1.0, price: nem2Price, importRate: 0.22558, exportRate: 0.21328, solarKWH: 3.0, minSOC: 20.0},
		}
		offPeakPostHorizon := postHorizonValuation{
			knownPostHorizonRate:       0.22558,
			postHorizonSolarSurplusKWH: 4.0,
			postHorizonSlices: []postHorizonLoadSlice{
				{loadKWH: 2.0, importRate: 0.22558},
			},
		}
		nem2Settings := settings
		nem2Settings.GridExportSolar = true

		// 6.0 kWh above reserve exceeds Tier 1 slice (2.0 kWh) and spills into Tier 2.
		// Under NEM 2.0 (0.21328 > 0.22558 * 0.90 = 0.2030), floor rate is min(0.21328/sqrt(0.90), 0.22558) = 0.22482,
		// beating Off-Peak discharge (0.22558 * sqrt(0.90) = 0.2140) while staying below grid-charge cost.
		stateLargeDelta := planState{
			energyKWH: targetEnergy + 6.0,
			soc:       ((targetEnergy + 6.0) / capacityKWH) * 100.0,
		}
		expectedFloor := min(0.21328/math.Sqrt(roundTripEff), 0.22558)
		valNEM2 := calculateTerminalValuation(stateLargeDelta, offPeakPostHorizon, nem2Settings, sunnyTL, capacityKWH, roundTripEff)
		assert.InDelta(t, -(6.0 * expectedFloor), valNEM2, 1e-6,
			"NEM 2.0 solar site must apply solar-export replacement floor across both Tier 1 and Tier 2")

		// When post-horizon slices include a higher Peak rate ($0.411), Tier 1 must preserve the higher Peak credit.
		peakPostHorizon := postHorizonValuation{
			knownPostHorizonRate: 0.22558,
			postHorizonSlices: []postHorizonLoadSlice{
				{loadKWH: 2.0, importRate: 0.41099},
			},
		}
		oneWay := math.Sqrt(roundTripEff)
		tier1DC := 2.0 / oneWay
		expectedPeakPlusFloor := -(tier1DC*0.41099*oneWay*terminalTier1DiscountFactor + (6.0-tier1DC)*expectedFloor)
		valPeakSlice := calculateTerminalValuation(stateLargeDelta, peakPostHorizon, nem2Settings, sunnyTL, capacityKWH, roundTripEff)
		assert.InDelta(t, expectedPeakPlusFloor, valPeakSlice, 1e-6,
			"NEM 2.0 solar floor must not cap higher post-horizon Peak slice valuation")

		// NEM 3.0 / low-export ($0.02 export << $0.22558 * 0.90) falls through to standard Tier 1 / Tier 2 valuation.
		nem3TL := []planInterval{
			{durationHours: 1.0, price: nem2Price, importRate: 0.22558, exportRate: 0.02, solarKWH: 3.0, minSOC: 20.0},
		}
		valNEM3 := calculateTerminalValuation(stateLargeDelta, offPeakPostHorizon, nem2Settings, nem3TL, capacityKWH, roundTripEff)
		assert.Greater(t, valNEM3, valNEM2,
			"Low-export NEM 3.0 site must not receive NEM 2.0 solar-export terminal floor")

		// Battery-only NEM 2.0 site (zero solar) also falls through to standard Tier 1 / Tier 2 valuation.
		darkTL := []planInterval{
			{durationHours: 1.0, price: nem2Price, importRate: 0.22558, exportRate: 0.21328, solarKWH: 0.0, minSOC: 20.0},
		}
		valBatOnly := calculateTerminalValuation(stateLargeDelta, offPeakPostHorizon, nem2Settings, darkTL, capacityKWH, roundTripEff)
		assert.InDelta(t, valNEM3, valBatOnly, 1e-6,
			"Battery-only NEM 2.0 site without solar must use standard Tier 1 / Tier 2 valuation")

		// Cloudy/high-load NEM 2.0 day where solar never exceeds home load (zero solar surplus) must NOT trigger NEM floor.
		cloudyNoSurplusTL := []planInterval{
			{durationHours: 1.0, price: nem2Price, importRate: 0.22558, exportRate: 0.21328, loadKWH: 1.5, solarKWH: 0.5, minSOC: 20.0},
		}
		valCloudy := calculateTerminalValuation(stateLargeDelta, offPeakPostHorizon, nem2Settings, cloudyNoSurplusTL, capacityKWH, roundTripEff)
		assert.InDelta(t, valNEM3, valCloudy, 1e-6,
			"Cloudy NEM 2.0 day with zero solar surplus (solarKWH <= loadKWH) must not apply NEM solar-export floor")

		// Learned ChargeEff > 1.0 (e.g. 1.05) on a 34h horizon must cap nemSolarFloorRate at
		// replacementRate * df(34h) / chargeEff so it stays strictly below discounted grid-charge cost.
		tl34h := []planInterval{
			{durationHours: 34.0, price: nem2Price, importRate: 0.40, exportRate: 0.42, loadKWH: 1.0, solarKWH: 5.0, minSOC: 20.0},
		}
		stateHighChgEff := stateLargeDelta
		stateHighChgEff.batteryModel = BatteryModel{
			EffectiveCapacityKWH: capacityKWH,
			ChargeEff:            1.05,
			DischargeEff:         0.90,
		}
		postHigh := postHorizonValuation{knownPostHorizonRate: 0.40}
		valHighChgEff := calculateTerminalValuation(stateHighChgEff, postHigh, nem2Settings, tl34h, capacityKWH, roundTripEff)
		maxSafeGridCharge := 0.40 * horizonDiscountFactor(34.0) / 1.05
		assert.GreaterOrEqual(t, valHighChgEff, -(6.0*maxSafeGridCharge)-1e-6,
			"NEM terminal floor with ChargeEff > 1.0 on 34h horizon must never exceed discounted grid-charge cost")
	})

	t.Run("NEM2_PostHorizonOnlySolarSurplus_AppliesSolarExportFloor", func(t *testing.T) {
		t.Parallel()
		targetEnergy := capacityKWH * 0.20
		nem2Price := types.Price{
			DollarsPerKWH:                 0.1556,
			SeparateGenerationCredit:      true,
			GenerationCreditDollarsPerKWH: 0.1556,
		}
		// Cloudy in-horizon timeline with zero solar surplus (solarKWH <= loadKWH).
		cloudyTL := []planInterval{
			{durationHours: 1.0, price: nem2Price, importRate: 0.1556, exportRate: 0.1556, loadKWH: 1.5, solarKWH: 0.5, minSOC: 20.0},
		}
		stateLargeDelta := planState{
			energyKWH: targetEnergy + 6.0,
			soc:       ((targetEnergy + 6.0) / capacityKWH) * 100.0,
		}
		nem2Settings := settings
		nem2Settings.GridExportSolar = true

		// Post-horizon sunny 1:1 NEM ($0.1556 export > $0.1556 * 0.90) must activate solarExportFloorRate.
		postSunnyNEM := postHorizonValuation{
			knownPostHorizonRate:          0.1556,
			postHorizonSolarSurplusKWH:    4.0,
			postHorizonMinSolarExportRate: 0.1556,
			hasPostHorizonSolarSurplus:    true,
			postHorizonSlices:             []postHorizonLoadSlice{{loadKWH: 2.0, importRate: 0.1556}},
		}
		valPostSunny := calculateTerminalValuation(stateLargeDelta, postSunnyNEM, nem2Settings, cloudyTL, capacityKWH, roundTripEff)
		expectedFloor := min(0.1556/math.Sqrt(roundTripEff), 0.1556)
		assert.InDelta(t, -(6.0 * expectedFloor), valPostSunny, 1e-6,
			"Post-horizon-only NEM solar surplus must activate solarExportFloorRate to prevent horizon-boundary cliffs")

		// Post-horizon sunny NEM 3.0 ($0.02 export << $0.1556 * 0.90) must NOT activate solarExportFloorRate.
		postSunnyNEM3 := postSunnyNEM
		postSunnyNEM3.postHorizonMinSolarExportRate = 0.02
		valPostNEM3 := calculateTerminalValuation(stateLargeDelta, postSunnyNEM3, nem2Settings, cloudyTL, capacityKWH, roundTripEff)
		assert.Greater(t, valPostNEM3, valPostSunny,
			"Low-export post-horizon solar surplus (NEM 3.0) must not activate solarExportFloorRate")

		// Learned ChargeEff > 1.0 on a 34h horizon with post-horizon-only solar surplus stays capped below grid-charge cost.
		cloudy34h := []planInterval{
			{durationHours: 34.0, price: nem2Price, importRate: 0.40, exportRate: 0.42, loadKWH: 1.5, solarKWH: 0.5, minSOC: 20.0},
		}
		stateHighChg := stateLargeDelta
		stateHighChg.batteryModel = BatteryModel{EffectiveCapacityKWH: capacityKWH, ChargeEff: 1.05, DischargeEff: 0.90}
		postHigh34 := postHorizonValuation{
			knownPostHorizonRate:          0.40,
			postHorizonSolarSurplusKWH:    4.0,
			postHorizonMinSolarExportRate: 0.42,
			hasPostHorizonSolarSurplus:    true,
		}
		val34 := calculateTerminalValuation(stateHighChg, postHigh34, nem2Settings, cloudy34h, capacityKWH, roundTripEff)
		maxSafeGridCharge := 0.40 * horizonDiscountFactor(34.0) / 1.05
		assert.GreaterOrEqual(t, val34, -(6.0*maxSafeGridCharge)-1e-6,
			"Post-horizon-only NEM floor with ChargeEff > 1.0 on 34h horizon must never exceed discounted grid-charge cost")

		// BuyAllSellAll with post-horizon raw solar (even when postHorizonSolarSurplusKWH == 0) values retained DC at replacementRate.
		basaPrice := types.Price{DollarsPerKWH: 0.1556, BuyAllSellAll: true}
		darkBasaTL := []planInterval{
			{durationHours: 1.0, price: basaPrice, importRate: 0.1556, exportRate: 0.1556, loadKWH: 1.0, solarKWH: 0.0, minSOC: 20.0},
		}
		postRawSolar := postHorizonValuation{knownPostHorizonRate: 0.1556, hasPostHorizonSolar: true}
		valBasa := calculateTerminalValuation(stateLargeDelta, postRawSolar, nem2Settings, darkBasaTL, capacityKWH, roundTripEff)
		assert.InDelta(t, -(6.0 * 0.1556), valBasa, 1e-6,
			"BuyAllSellAll with post-horizon raw solar must value retained DC energy at replacementRate")

		// Day-1 high-export in-horizon solar ($0.20) + Day-2 low-export post-horizon solar ($0.02, hasPostHorizonSolarSurplus=true):
		// Terminal valuation must evaluate against post-horizon's $0.02 export rate, not Day-1's $0.20 rate.
		sunnyDay1TL := []planInterval{
			{durationHours: 1.0, price: nem2Price, importRate: 0.1556, exportRate: 0.20, loadKWH: 0.5, solarKWH: 3.0, minSOC: 20.0},
		}
		valMixedPostLow := calculateTerminalValuation(stateLargeDelta, postSunnyNEM3, nem2Settings, sunnyDay1TL, capacityKWH, roundTripEff)
		assert.InDelta(t, valPostNEM3, valMixedPostLow, 1e-6,
			"Terminal valuation must use post-horizon low export rate ($0.02) when post-horizon has real solar surplus")
	})
}

// TestFinalizeDecisionAndPlan tests the synthesis of Decision and types.Plan from a winning path.
func TestFinalizeDecisionAndPlan(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 6, 15, 8, 0, 0, 0, time.UTC)
	currentPrice := types.Price{
		TSStart:       now,
		TSEnd:         now.Add(time.Hour),
		DollarsPerKWH: 0.12,
	}

	status := types.SystemStatus{
		BatteryCapacityKWH: 13.5,
		BatterySOC:         50,
	}

	timeline := []planInterval{
		{
			startTime:     now,
			endTime:       now.Add(time.Hour),
			durationHours: 1.0,
			price:         currentPrice,
			minSOC:        20,
		},
		{
			startTime:     now.Add(time.Hour),
			endTime:       now.Add(2 * time.Hour),
			durationHours: 1.0,
			price: types.Price{
				TSStart:       now.Add(time.Hour),
				TSEnd:         now.Add(2 * time.Hour),
				DollarsPerKWH: 0.45,
			},
			minSOC: 20,
		},
	}

	winningPath := &planPath{
		actions: []actionCandidate{
			{
				batteryMode: types.BatteryModeChargeAny,
				solarMode:   types.SolarModeAny,
				reason:      types.ActionReasonDeficitChargeNow,
				description: "Pre-charging from grid.",
				targetSOC:   95,
			},
			{
				batteryMode: types.BatteryModeLoad,
				solarMode:   types.SolarModeAny,
				reason:      types.ActionReasonSufficientBattery,
				description: "Covering peak load.",
				targetSOC:   20,
			},
		},
		states: []planState{
			{time: now, soc: 50, energyKWH: 6.75},
			{time: now.Add(time.Hour), soc: 85, energyKWH: 11.47},
			{time: now.Add(2 * time.Hour), soc: 70, energyKWH: 9.45},
		},
		metrics: []intervalMetrics{
			{gridImportKWH: 5.0, costDollars: 0.60, grossImportCostDollars: 0.60},
			{gridImportKWH: 0.0, costDollars: 0.00, grossImportCostDollars: 0.00},
		},
		totalCost: 0.60,
	}

	t.Run("ConstructsImmediateDecision", func(t *testing.T) {
		t.Parallel()

		decision, plan := finalizeDecisionAndPlan(ctx, winningPath, timeline, postHorizonValuation{}, status, nil, currentPrice, now, types.Settings{GridChargeBatteries: true}, nil, nil)

		assert.Equal(t, types.BatteryModeChargeAny, decision.Action.BatteryMode)
		assert.Equal(t, types.SolarModeAny, decision.Action.SolarMode)
		assert.Equal(t, types.ActionReasonDeficitChargeNow, decision.Action.Reason)
		assert.Equal(t, 95, decision.Action.ChargeToSOC)

		assert.Len(t, plan.Periods, 2)
		assert.InDelta(t, 0.60, plan.TotalProjectedCost, 0.01)
		require.NotNil(t, decision.Action.Plan, "Action.Plan must be populated")
		assert.Equal(t, plan.Periods, decision.Action.Plan.Periods)
	})

	t.Run("PopulatesPlanPeriodSchedule", func(t *testing.T) {
		t.Parallel()

		_, plan := finalizeDecisionAndPlan(ctx, winningPath, timeline, postHorizonValuation{}, status, nil, currentPrice, now, types.Settings{GridChargeBatteries: true}, nil, nil)
		require.NotNil(t, plan)
		require.Len(t, plan.Periods, 2)

		p0 := plan.Periods[0]
		assert.Equal(t, now, p0.TSStart)
		assert.Equal(t, now.Add(time.Hour), p0.TSEnd)
		assert.Equal(t, types.BatteryModeChargeAny, p0.BatteryMode)
		assert.Equal(t, 50.0, p0.StartSOC)
		assert.Equal(t, 85.0, p0.EndSOC)
		assert.Equal(t, 20.0, p0.ReserveSOC)

		p1 := plan.Periods[1]
		assert.Equal(t, types.BatteryModeLoad, p1.BatteryMode)
		assert.Equal(t, 85.0, p1.StartSOC)
		assert.Equal(t, 70.0, p1.EndSOC)
		assert.Equal(t, 20.0, p1.ReserveSOC)
	})

	t.Run("StandbyFloorsFractionalSOC", func(t *testing.T) {
		t.Parallel()

		fractionalStatus := types.SystemStatus{
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50.8,
		}

		standbyPath := &planPath{
			actions: []actionCandidate{
				{
					batteryMode: types.BatteryModeStandby,
					solarMode:   types.SolarModeAny,
					reason:      types.ActionReasonAlwaysChargeBelowThreshold,
				},
			},
			states: []planState{
				{time: now, soc: 50.8, energyKWH: 13.5 * 0.508},
			},
			metrics: []intervalMetrics{
				{gridImportKWH: 1.0},
			},
		}

		decision, _ := finalizeDecisionAndPlan(ctx, standbyPath, timeline[:1], postHorizonValuation{}, fractionalStatus, nil, currentPrice, now, types.Settings{}, nil, nil)
		assert.Equal(t, 0, decision.Action.ChargeToSOC, "Standby mode must not set ChargeToSOC; target SOC is implied")
	})

	t.Run("VPPActive_PreservesContractedReserveSOC", func(t *testing.T) {
		t.Parallel()

		vppPath := &planPath{
			actions: []actionCandidate{
				{
					batteryMode:        types.BatteryModeExport,
					reason:             types.ActionReasonVPPActive,
					targetSOC:          5,
					overrideReserveSOC: 5.0,
				},
			},
			states:  winningPath.states[:2],
			metrics: winningPath.metrics[:1],
		}

		decision, _ := finalizeDecisionAndPlan(ctx, vppPath, timeline[:1], postHorizonValuation{}, status, nil, currentPrice, now, types.Settings{MinBatterySOC: 20}, nil, nil)
		assert.Equal(t, 5, decision.Action.ChargeToSOC, "Active VPP event with targetSOC=5 must preserve contracted reserve rather than overwriting with minSOC")
	})

	t.Run("CeilsFractionalTargetSOC", func(t *testing.T) {
		t.Parallel()

		fractionalTargetPath := &planPath{
			actions: []actionCandidate{
				{
					batteryMode: types.BatteryModeChargeAny,
					solarMode:   types.SolarModeAny,
					reason:      types.ActionReasonVPPPrep,
					description: "Pre-charging for VPP.",
					targetSOC:   64.2,
				},
				{
					batteryMode: types.BatteryModeStandby,
					solarMode:   types.SolarModeAny,
					reason:      types.ActionReasonVPPPrep,
					description: "Standby lock.",
					targetSOC:   65,
				},
			},
			states: []planState{
				{time: now, soc: 40, energyKWH: 5.4},
				{time: now.Add(time.Hour), soc: 64.2, energyKWH: 8.667},
				{time: now.Add(2 * time.Hour), soc: 100, energyKWH: 13.5},
			},
			metrics: []intervalMetrics{
				{gridImportKWH: 3.5, costDollars: 0.42, grossImportCostDollars: 0.42},
				{gridImportKWH: 0.0, costDollars: 0.00, grossImportCostDollars: 0.00},
			},
			totalCost: 0.42,
		}

		decision, _ := finalizeDecisionAndPlan(ctx, fractionalTargetPath, timeline, postHorizonValuation{}, status, nil, currentPrice, now, types.Settings{GridChargeBatteries: true}, nil, nil)

		assert.Equal(t, types.BatteryModeChargeAny, decision.Action.BatteryMode)
		assert.Equal(t, 65, decision.Action.ChargeToSOC, "Fractional targetSOC (64.2%) must be rounded up via math.Ceil to 65%")
	})

	t.Run("DischargeAtPeak_AssignsReasonWhenDischargingAtPeakRate", func(t *testing.T) {
		t.Parallel()

		peakTimeline := []planInterval{
			{
				startTime:     now,
				endTime:       now.Add(time.Hour),
				durationHours: 1.0,
				importRate:    0.45,
				minSOC:        20.0,
			},
			{
				startTime:     now.Add(time.Hour),
				endTime:       now.Add(2 * time.Hour),
				durationHours: 1.0,
				importRate:    0.15,
				minSOC:        20.0,
			},
		}

		peakPath := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeLoad, reason: types.ActionReasonSufficientBattery},
				{batteryMode: types.BatteryModeLoad, reason: types.ActionReasonSufficientBattery},
			},
			states: []planState{
				{time: now, soc: 80.0, energyKWH: 10.8},
				{time: now.Add(time.Hour), soc: 60.0, energyKWH: 8.1},
				{time: now.Add(2 * time.Hour), soc: 40.0, energyKWH: 5.4},
			},
			metrics: []intervalMetrics{
				{batSuppliedHomeKWH: 2.0},
				{batSuppliedHomeKWH: 2.0},
			},
		}

		decision, plan := finalizeDecisionAndPlan(ctx, peakPath, peakTimeline, postHorizonValuation{}, status, nil, currentPrice, now, types.Settings{}, nil, nil)
		assert.Equal(t, types.BatteryModeLoad, decision.Action.BatteryMode)
		assert.Equal(t, types.ActionReasonDischargeAtPeak, decision.Action.Reason, "Step 0 at peak rate ($0.45) must be labeled DischargeAtPeak")
		assert.Contains(t, decision.Action.Description, "peak rate")
		assert.Equal(t, types.ActionReasonDischargeAtPeak, plan.Periods[0].Reason)
		assert.Equal(t, types.ActionReasonSufficientBattery, plan.Periods[1].Reason, "Step 1 off-peak ($0.15) must be labeled standard SufficientBattery")
	})

	t.Run("WaitingToCharge_AssignsReasonWhenStandbyBeforeScheduledCharge", func(t *testing.T) {
		t.Parallel()

		chargeTimeline := []planInterval{
			{
				startTime:     now,
				endTime:       now.Add(time.Hour),
				durationHours: 1.0,
				importRate:    0.15,
				minSOC:        20.0,
			},
			{
				startTime:     now.Add(time.Hour),
				endTime:       now.Add(2 * time.Hour),
				durationHours: 1.0,
				importRate:    0.08,
				minSOC:        20.0,
			},
		}

		chargePath := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeStandby, reason: types.ActionReasonDeficitSaveForPeak},
				{batteryMode: types.BatteryModeChargeAny, reason: types.ActionReasonDeficitChargeNow, targetSOC: 100},
			},
			states: []planState{
				{time: now, soc: 30.0, energyKWH: 4.05},
				{time: now.Add(time.Hour), soc: 30.0, energyKWH: 4.05},
				{time: now.Add(2 * time.Hour), soc: 80.0, energyKWH: 10.8},
			},
			metrics: []intervalMetrics{
				{gridImportKWH: 1.0},
				{gridImportKWH: 5.0},
			},
		}

		decision, plan := finalizeDecisionAndPlan(ctx, chargePath, chargeTimeline, postHorizonValuation{}, status, nil, currentPrice, now, types.Settings{GridChargeBatteries: true}, nil, nil)
		assert.Equal(t, types.BatteryModeStandby, decision.Action.BatteryMode)
		assert.Equal(t, types.ActionReasonWaitingToCharge, decision.Action.Reason, "Standby before scheduled cheaper charge must be labeled WaitingToCharge")
		assert.Contains(t, decision.Action.Description, "Waiting to charge at")
		assert.Equal(t, types.ActionReasonWaitingToCharge, plan.Periods[0].Reason)

		// If a non-Standby mode (e.g. DirectSolarExport) occurs between Standby and a later ChargeAny,
		// Step 0 Standby must NOT be labeled WaitingToCharge; it is holding for the intervening export window.
		solarExportThenChargeTimeline := []planInterval{
			{
				startTime:         now,
				endTime:           now.Add(time.Hour),
				durationHours:     1.0,
				importRate:        0.15,
				exportRate:        0.05,
				batteryExportRate: 0.05,
				minSOC:            20.0,
			},
			{
				startTime:         now.Add(time.Hour),
				endTime:           now.Add(2 * time.Hour),
				durationHours:     1.0,
				importRate:        0.15,
				exportRate:        0.25,
				batteryExportRate: 0.25,
				solarKWH:          4.0,
				minSOC:            20.0,
			},
			{
				startTime:         now.Add(2 * time.Hour),
				endTime:           now.Add(3 * time.Hour),
				durationHours:     1.0,
				importRate:        0.08,
				exportRate:        0.05,
				batteryExportRate: 0.05,
				minSOC:            20.0,
			},
		}
		solarExportThenChargePath := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeStandby},
				{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeExport},
				{batteryMode: types.BatteryModeChargeAny, targetSOC: 100},
			},
			states: []planState{
				{time: now, soc: 50.0, energyKWH: 6.75},
				{time: now.Add(time.Hour), soc: 50.0, energyKWH: 6.75},
				{time: now.Add(2 * time.Hour), soc: 35.0, energyKWH: 4.725},
				{time: now.Add(3 * time.Hour), soc: 80.0, energyKWH: 10.8},
			},
			metrics: []intervalMetrics{
				{gridImportKWH: 1.0},
				{batSuppliedHomeKWH: 1.5, solarExportKWH: 4.0},
				{gridImportKWH: 6.0},
			},
		}
		decIntervening, _ := finalizeDecisionAndPlan(ctx, solarExportThenChargePath, solarExportThenChargeTimeline, postHorizonValuation{}, status, nil, currentPrice, now, types.Settings{
			GridChargeBatteries: true,
			GridExportSolar:     true,
		}, nil, nil)
		assert.Equal(t, types.ActionReasonArbitrageHoldExport, decIntervening.Action.Reason,
			"Standby -> DirectSolarExport -> ChargeAny must be labeled ArbitrageHoldExport rather than WaitingToCharge")
	})

	t.Run("SufficientBatteryTillCharge_AssignsReasonWhenLoadCanReachCharge", func(t *testing.T) {
		t.Parallel()

		reachTimeline := []planInterval{
			{
				startTime:     now,
				endTime:       now.Add(time.Hour),
				durationHours: 1.0,
				importRate:    0.15,
				minSOC:        20.0,
			},
			{
				startTime:     now.Add(time.Hour),
				endTime:       now.Add(2 * time.Hour),
				durationHours: 1.0,
				importRate:    0.08,
				minSOC:        20.0,
			},
		}

		reachPath := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeLoad, reason: types.ActionReasonSufficientBattery},
				{batteryMode: types.BatteryModeChargeAny, reason: types.ActionReasonDeficitChargeNow, targetSOC: 100},
			},
			states: []planState{
				{time: now, soc: 80.0, energyKWH: 10.8},
				{time: now.Add(time.Hour), soc: 60.0, energyKWH: 8.1}, // well above reserve (20%)
				{time: now.Add(2 * time.Hour), soc: 100.0, energyKWH: 13.5},
			},
			metrics: []intervalMetrics{
				{batSuppliedHomeKWH: 2.0},
				{gridImportKWH: 5.0},
			},
		}

		decision, plan := finalizeDecisionAndPlan(ctx, reachPath, reachTimeline, postHorizonValuation{}, status, nil, currentPrice, now, types.Settings{GridChargeBatteries: true}, nil, nil)
		assert.Equal(t, types.BatteryModeLoad, decision.Action.BatteryMode)
		assert.Equal(t, types.ActionReasonSufficientBatteryTillCharge, decision.Action.Reason, "Discharging when battery easily reaches scheduled charge must be labeled SufficientBatteryTillCharge")
		assert.Contains(t, decision.Action.Description, "Sufficient battery to reach scheduled charge")
		assert.Equal(t, types.ActionReasonSufficientBatteryTillCharge, plan.Periods[0].Reason)

		// When a future interval before the scheduled grid charge has a higher minSOC (50%) and the battery
		// drops to 45% (above step 0's 20% minSOC, but below interval 1's 50% minSOC), it does not cleanly
		// stay above reserve until the charge and must NOT be labeled SufficientBatteryTillCharge.
		stepUpReserveTimeline := []planInterval{
			{
				startTime:     now,
				endTime:       now.Add(time.Hour),
				durationHours: 1.0,
				importRate:    0.15,
				minSOC:        20.0,
			},
			{
				startTime:     now.Add(time.Hour),
				endTime:       now.Add(2 * time.Hour),
				durationHours: 1.0,
				importRate:    0.15,
				minSOC:        50.0,
			},
			{
				startTime:     now.Add(2 * time.Hour),
				endTime:       now.Add(3 * time.Hour),
				durationHours: 1.0,
				importRate:    0.08,
				minSOC:        20.0,
			},
		}
		stepUpReservePath := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeLoad, reason: types.ActionReasonSufficientBattery},
				{batteryMode: types.BatteryModeLoad, reason: types.ActionReasonSufficientBattery},
				{batteryMode: types.BatteryModeChargeAny, reason: types.ActionReasonDeficitChargeNow, targetSOC: 100},
			},
			states: []planState{
				{time: now, soc: 80.0, energyKWH: 10.8},
				{time: now.Add(time.Hour), soc: 55.0, energyKWH: 7.425},
				{time: now.Add(2 * time.Hour), soc: 45.0, energyKWH: 6.075}, // Below interval 1's 50% minSOC
				{time: now.Add(3 * time.Hour), soc: 100.0, energyKWH: 13.5},
			},
			metrics: []intervalMetrics{
				{batSuppliedHomeKWH: 3.0},
				{batSuppliedHomeKWH: 1.2},
				{gridImportKWH: 7.5},
			},
		}
		decStepUp, _ := finalizeDecisionAndPlan(ctx, stepUpReservePath, stepUpReserveTimeline, postHorizonValuation{}, status, nil, currentPrice, now, types.Settings{GridChargeBatteries: true}, nil, nil)
		assert.Equal(t, types.ActionReasonSufficientBattery, decStepUp.Action.Reason, "Must not assign SufficientBatteryTillCharge when battery drops below an intermediate interval's higher minSOC")
	})

	t.Run("ArbitrageHoldExport_AssignsReasonWhenStandbyAheadOfHighExportWindow", func(t *testing.T) {
		t.Parallel()

		exportTimeline := []planInterval{
			{
				startTime:         now,
				endTime:           now.Add(time.Hour),
				durationHours:     1.0,
				importRate:        0.12,
				exportRate:        0.04,
				batteryExportRate: 0.04,
				minSOC:            20.0,
			},
			{
				startTime:         now.Add(4 * time.Hour),
				endTime:           now.Add(5 * time.Hour),
				durationHours:     1.0,
				importRate:        0.40,
				exportRate:        0.75, // massive export rate
				batteryExportRate: 0.75,
				minSOC:            20.0,
			},
		}

		exportPath := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeStandby, reason: types.ActionReasonDeficitSaveForPeak},
				{batteryMode: types.BatteryModeExport, reason: types.ActionReasonDirectExport},
			},
			states: []planState{
				{time: now, soc: 80.0, energyKWH: 10.8},
				{time: now.Add(time.Hour), soc: 80.0, energyKWH: 10.8},
				{time: now.Add(5 * time.Hour), soc: 25.0, energyKWH: 3.375},
			},
			metrics: []intervalMetrics{
				{gridImportKWH: 1.0},
				{batExportKWH: 6.0},
			},
		}

		decision, plan := finalizeDecisionAndPlan(ctx, exportPath, exportTimeline, postHorizonValuation{}, status, nil, currentPrice, now, types.Settings{
			GridExportBatteries: true,
			ManageTOUSchedules:  true,
		}, nil, nil)
		assert.Equal(t, types.BatteryModeStandby, decision.Action.BatteryMode)
		assert.Equal(t, types.ActionReasonArbitrageHoldExport, decision.Action.Reason, "Standby ahead of lucrative grid export window must be labeled ArbitrageHoldExport")
		assert.Contains(t, decision.Action.Description, "upcoming export window")
		assert.Equal(t, types.ActionReasonArbitrageHoldExport, plan.Periods[0].Reason)
	})

	t.Run("TruePeak_AssignsDischargeAtPeak_EvenWhenChargeScheduled", func(t *testing.T) {
		t.Parallel()

		// 17:00 TOU Peak ($0.55/kWh), followed by midnight charge ($0.08/kWh).
		// Spread is 0.47 >= 0.10 minPeakRateSpreadDollars.
		peakTimeline := []planInterval{
			{
				startTime:     now,
				endTime:       now.Add(time.Hour),
				durationHours: 1.0,
				importRate:    0.55,
				minSOC:        20.0,
			},
			{
				startTime:     now.Add(6 * time.Hour),
				endTime:       now.Add(7 * time.Hour),
				durationHours: 1.0,
				importRate:    0.08,
				minSOC:        20.0,
			},
		}

		peakPath := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeLoad, reason: types.ActionReasonSufficientBattery},
				{batteryMode: types.BatteryModeChargeAny, reason: types.ActionReasonDeficitChargeNow, targetSOC: 100},
			},
			states: []planState{
				{time: now, soc: 80.0, energyKWH: 10.8},
				{time: now.Add(time.Hour), soc: 60.0, energyKWH: 8.1},
				{time: now.Add(7 * time.Hour), soc: 100.0, energyKWH: 13.5},
			},
			metrics: []intervalMetrics{
				{batSuppliedHomeKWH: 2.0},
				{gridImportKWH: 5.0},
			},
		}

		decision, plan := finalizeDecisionAndPlan(ctx, peakPath, peakTimeline, postHorizonValuation{}, status, nil, types.Price{DollarsPerKWH: 0.55}, now, types.Settings{
			GridChargeBatteries: true,
		}, nil, nil)
		assert.Equal(t, types.BatteryModeLoad, decision.Action.BatteryMode)
		assert.Equal(t, types.ActionReasonDischargeAtPeak, decision.Action.Reason, "During a genuine TOU peak, reason must be DischargeAtPeak rather than SufficientBatteryTillCharge")
		assert.Contains(t, decision.Action.Description, "Discharging battery to power home during peak rate")
		assert.Equal(t, types.ActionReasonDischargeAtPeak, plan.Periods[0].Reason)
	})

	t.Run("ArbitrageChargeExport_RequiresActualExportInPlan", func(t *testing.T) {
		t.Parallel()

		// High solar forecast tomorrow, but 100% of solar is self-consumed by heavy home load (0 export).
		// Pre-charging overnight to avoid peak imports must NOT be mislabeled as ArbitrageChargeExport.
		arbTimeline := []planInterval{
			{
				startTime:     now,
				endTime:       now.Add(time.Hour),
				durationHours: 1.0,
				importRate:    0.10,
				minSOC:        20.0,
			},
			{
				startTime:         now.Add(4 * time.Hour),
				endTime:           now.Add(5 * time.Hour),
				durationHours:     1.0,
				importRate:        0.40,
				exportRate:        0.25, // export rate > 0.10 + 0.05
				batteryExportRate: 0.25,
				solarKWH:          6.0, // high solar
				minSOC:            20.0,
			},
		}

		arbPath := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeChargeAny, reason: types.ActionReasonDeficitChargeNow, targetSOC: 100},
				{batteryMode: types.BatteryModeLoad, reason: types.ActionReasonDischargeAtPeak},
			},
			states: []planState{
				{time: now, soc: 20.0, energyKWH: 2.7},
				{time: now.Add(time.Hour), soc: 80.0, energyKWH: 10.8},
				{time: now.Add(5 * time.Hour), soc: 40.0, energyKWH: 5.4},
			},
			metrics: []intervalMetrics{
				{gridImportKWH: 8.1},
				// Zero grid export! Home consumes all solar.
				{batSuppliedHomeKWH: 4.0, gridExportKWH: 0.0},
			},
		}

		decision, plan := finalizeDecisionAndPlan(ctx, arbPath, arbTimeline, postHorizonValuation{}, status, nil, types.Price{DollarsPerKWH: 0.10}, now, types.Settings{
			GridChargeBatteries: true,
			GridExportSolar:     true,
		}, nil, nil)
		assert.Equal(t, types.BatteryModeChargeAny, decision.Action.BatteryMode)
		assert.Equal(t, types.ActionReasonDeficitChargeNow, decision.Action.Reason, "Must label as DeficitChargeNow when no actual solar export occurs in the plan")
		assert.Contains(t, decision.Action.Description, "Pre-charging for upcoming peak rates")
		assert.Equal(t, types.ActionReasonDeficitChargeNow, plan.Periods[0].Reason)
	})

	t.Run("BatteryAtReserve_AbnormalUsage", func(t *testing.T) {
		t.Parallel()

		chicagoLoc, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)
		nowChicago := time.Date(2026, 9, 15, 14, 0, 0, 0, chicagoLoc)

		reserveTimeline := []planInterval{
			{
				startTime:     nowChicago,
				endTime:       nowChicago.Add(time.Hour),
				durationHours: 1.0,
				importRate:    0.15,
				minSOC:        20.0,
			},
		}

		reservePath := &planPath{
			actions: []actionCandidate{
				{
					batteryMode: types.BatteryModeLoad,
					reason:      types.ActionReasonBatteryAtReserve,
					description: "Battery is at reserve.",
				},
			},
			states: []planState{
				{time: nowChicago, soc: 20.0, energyKWH: 2.7},
				{time: nowChicago.Add(time.Hour), soc: 20.0, energyKWH: 2.7},
			},
			metrics: []intervalMetrics{
				{gridImportKWH: 1.5},
			},
		}

		// Mock history with high usage in last 2 hours
		history := []types.EnergyStats{
			{
				TSHourStart: nowChicago.Add(-2 * time.Hour),
				HomeKWH:     3.0,
			},
			{
				TSHourStart: nowChicago.Add(-1 * time.Hour),
				HomeKWH:     3.0,
			},
		}

		// Model has Q3 of 0.5 kWh for each hour (total Q3 = 1.0 kWh)
		// Total recent load = 6.0 kWh -> delta = 5.0 kWh >= 1.0 abnormal threshold
		model := []TimeProfile{
			{Hour: 12, P75HomeLoadKWH: 0.5},
			{Hour: 13, P75HomeLoadKWH: 0.5},
			{Hour: 14, P75HomeLoadKWH: 0.5},
		}

		reserveStatus := types.SystemStatus{
			BatteryCapacityKWH: 13.5,
			BatterySOC:         20.0,
		}

		decision, _ := finalizeDecisionAndPlan(ctx, reservePath, reserveTimeline, postHorizonValuation{}, reserveStatus, nil, currentPrice, nowChicago, types.Settings{MinBatterySOC: 20}, history, model)

		assert.Equal(t, types.BatteryModeLoad, decision.Action.BatteryMode)
		assert.Equal(t, types.ActionReasonBatteryAtReserve, decision.Action.Reason)
		assert.True(t, decision.Action.RecentHomeUsageAbnormal)
		assert.InDelta(t, 6.0, decision.Action.RecentHomeUsageKWH, 0.01)
		assert.InDelta(t, 1.0, decision.Action.Q3HomeUsageKWH, 0.01)
		assert.Equal(t, "Battery is at reserve. Recent usage was well above normal. Home powered from solar/grid.", decision.Action.Description)
	})

	t.Run("ChronologicalNextEvent_PeakDischargeBeforeAfternoonSolarExport", func(t *testing.T) {
		t.Parallel()

		// Step 0: Overnight pre-charge at $0.05/kWh
		// Step 1: Morning peak at $0.35/kWh where battery discharges to cover home load
		// Step 2: Afternoon solar surplus exports to grid at $0.12/kWh
		// Chronological event lookup must see the Step 1 morning peak discharge first and label
		// Step 0 as DeficitChargeNow ("Pre-charging for upcoming peak rates.") rather than ArbitrageChargeExport.
		chronoTimeline := []planInterval{
			{
				startTime:     now,
				endTime:       now.Add(time.Hour),
				durationHours: 1.0,
				importRate:    0.05,
				minSOC:        20.0,
			},
			{
				startTime:     now.Add(time.Hour),
				endTime:       now.Add(2 * time.Hour),
				durationHours: 1.0,
				importRate:    0.35,
				price: types.Price{
					TSStart:       now.Add(time.Hour),
					TSEnd:         now.Add(2 * time.Hour),
					DollarsPerKWH: 0.35,
				},
				minSOC: 20.0,
			},
			{
				startTime:         now.Add(6 * time.Hour),
				endTime:           now.Add(7 * time.Hour),
				durationHours:     1.0,
				importRate:        0.15,
				exportRate:        0.12,
				batteryExportRate: 0.12,
				solarKWH:          5.0,
				minSOC:            20.0,
			},
		}

		chronoPath := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeChargeAny, reason: types.ActionReasonDeficitChargeNow, targetSOC: 80},
				{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny, reason: types.ActionReasonDischargeAtPeak},
				{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny, reason: types.ActionReasonSufficientBattery},
			},
			states: []planState{
				{time: now, soc: 20.0, energyKWH: 2.7},
				{time: now.Add(time.Hour), soc: 80.0, energyKWH: 10.8},
				{time: now.Add(2 * time.Hour), soc: 50.0, energyKWH: 6.75},
				{time: now.Add(7 * time.Hour), soc: 100.0, energyKWH: 13.5},
			},
			metrics: []intervalMetrics{
				{gridImportKWH: 8.1},
				{batSuppliedHomeKWH: 4.0},
				{solarExportKWH: 2.0, gridExportKWH: 2.0},
			},
		}

		decision, _ := finalizeDecisionAndPlan(ctx, chronoPath, chronoTimeline, postHorizonValuation{}, status, nil, types.Price{DollarsPerKWH: 0.05}, now, types.Settings{
			GridChargeBatteries: true,
			GridExportSolar:     true,
		}, nil, nil)
		assert.Equal(t, types.BatteryModeChargeAny, decision.Action.BatteryMode)
		assert.Equal(t, types.ActionReasonDeficitChargeNow, decision.Action.Reason, "Must label as DeficitChargeNow when morning peak discharge occurs before afternoon solar export")
		assert.Equal(t, "Pre-charging for upcoming peak rates.", decision.Action.Description)
	})

	t.Run("TargetReserveCharge_PrioritizedOverFutureSolarExport", func(t *testing.T) {
		t.Parallel()

		// Step 0: Charging to target reserve (targetSOC == minSOC == 30%)
		// Step 1: Afternoon solar export
		reserveChargeTimeline := []planInterval{
			{
				startTime:     now,
				endTime:       now.Add(time.Hour),
				durationHours: 1.0,
				importRate:    0.05,
				minSOC:        30.0,
			},
			{
				startTime:         now.Add(4 * time.Hour),
				endTime:           now.Add(5 * time.Hour),
				durationHours:     1.0,
				importRate:        0.20,
				exportRate:        0.15,
				batteryExportRate: 0.15,
				solarKWH:          5.0,
				minSOC:            30.0,
			},
		}

		reserveChargePath := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeChargeAny, reason: types.ActionReasonDeficitChargeNow, targetSOC: 30},
				{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny, reason: types.ActionReasonSufficientBattery},
			},
			states: []planState{
				{time: now, soc: 15.0, energyKWH: 2.025},
				{time: now.Add(time.Hour), soc: 30.0, energyKWH: 4.05},
				{time: now.Add(5 * time.Hour), soc: 100.0, energyKWH: 13.5},
			},
			metrics: []intervalMetrics{
				{gridImportKWH: 2.2},
				{solarExportKWH: 1.5, gridExportKWH: 1.5},
			},
		}

		decision, _ := finalizeDecisionAndPlan(ctx, reserveChargePath, reserveChargeTimeline, postHorizonValuation{}, status, nil, types.Price{DollarsPerKWH: 0.05}, now, types.Settings{
			GridChargeBatteries: true,
			GridExportSolar:     true,
		}, nil, nil)
		assert.Equal(t, types.BatteryModeChargeAny, decision.Action.BatteryMode)
		assert.Equal(t, types.ActionReasonDeficitChargeNow, decision.Action.Reason)
		assert.Equal(t, "Charging battery to target reserve.", decision.Action.Description)
	})

	t.Run("ColdBatteryLockoutDescriptionAndGuards", func(t *testing.T) {
		t.Parallel()
		tl := []planInterval{
			{startTime: now, endTime: now.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.04, minSOC: 20.0},
			{startTime: now.Add(4 * time.Hour), endTime: now.Add(5 * time.Hour), durationHours: 1.0, importRate: 0.14, loadKWH: 2.0, minSOC: 20.0},
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeChargeAny, reason: types.ActionReasonDeficitChargeNow, targetSOC: 62},
				{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny, reason: types.ActionReasonSufficientBattery},
			},
			states: []planState{
				{time: now, soc: 28.7, energyKWH: 15.0 * 0.287},
				{time: now.Add(20 * time.Minute), soc: 28.7, energyKWH: 15.0 * 0.287},
				{time: now.Add(5 * time.Hour), soc: 20.0, energyKWH: 15.0 * 0.20},
			},
			metrics: []intervalMetrics{{gridImportKWH: 0.2}, {batSuppliedHomeKWH: 1.5}},
		}
		coldStatus := types.SystemStatus{
			BatterySOC:         28.7,
			BatteryCapacityKWH: 15.0,
			BatteryKW:          -0.018,
			BatteryUnderTemp:   true,
			BatteryHeating:     false,
		}
		coldSettings := types.Settings{GridChargeBatteries: true, MinBatterySOC: 20.0}

		// 1. First poll (no prior ChargeAny) -> still says "Pre-heating cold battery before charging."
		decFirst, _ := finalizeDecisionAndPlan(ctx, path, tl, postHorizonValuation{}, coldStatus, nil, types.Price{DollarsPerKWH: 0.04}, now, coldSettings, nil, nil)
		assert.Contains(t, decFirst.Action.Description, "Pre-heating cold battery before charging.")

		// 2. Sustained non-heating lockout (20m after prior under-temp ChargeAny with headroom and 0% gain) -> lockout description.
		prevLockout := &types.Action{
			Timestamp:   now.Add(-20 * time.Minute),
			BatteryMode: types.BatteryModeChargeAny,
			ChargeToSOC: 62,
			SystemStatus: types.SystemStatus{
				BatterySOC:         28.7,
				BatteryCapacityKWH: 15.0,
				BatteryUnderTemp:   true,
				BatteryHeating:     false,
			},
		}
		decLockout, _ := finalizeDecisionAndPlan(ctx, path, tl, postHorizonValuation{}, coldStatus, prevLockout, types.Price{DollarsPerKWH: 0.04}, now, coldSettings, nil, nil)
		assert.Contains(t, decLockout.Action.Description, "Battery too cold to charge; waiting for battery to warm up.")

		// 3. Rapid retry (< 10m) must not misclassify as lockout.
		prevRecent := *prevLockout
		prevRecent.Timestamp = now.Add(-5 * time.Minute)
		decRecent, _ := finalizeDecisionAndPlan(ctx, path, tl, postHorizonValuation{}, coldStatus, &prevRecent, types.Price{DollarsPerKWH: 0.04}, now, coldSettings, nil, nil)
		assert.Contains(t, decRecent.Action.Description, "Pre-heating cold battery before charging.")

		// 4. Headroom guard: previous poll already at its ChargeToSOC ceiling (28.7% vs 30%) must not misclassify as lockout.
		prevAtCeiling := *prevLockout
		prevAtCeiling.ChargeToSOC = 30
		decCeiling, _ := finalizeDecisionAndPlan(ctx, path, tl, postHorizonValuation{}, coldStatus, &prevAtCeiling, types.Price{DollarsPerKWH: 0.04}, now, coldSettings, nil, nil)
		assert.Contains(t, decCeiling.Action.Description, "Pre-heating cold battery before charging.")

		// 5. Active heating (BatteryHeating=true) always reports pre-heating.
		heatingStatus := coldStatus
		heatingStatus.BatteryHeating = true
		decHeating, _ := finalizeDecisionAndPlan(ctx, path, tl, postHorizonValuation{}, heatingStatus, prevLockout, types.Price{DollarsPerKWH: 0.04}, now, coldSettings, nil, nil)
		assert.Contains(t, decHeating.Action.Description, "Pre-heating cold battery before charging.")

		// 6. Dry-run previous action, disabled charging, or saturated grid-import cap must not report lockout.
		prevDryRun := *prevLockout
		prevDryRun.DryRun = true
		decDryRun, _ := finalizeDecisionAndPlan(ctx, path, tl, postHorizonValuation{}, coldStatus, &prevDryRun, types.Price{DollarsPerKWH: 0.04}, now, coldSettings, nil, nil)
		assert.Contains(t, decDryRun.Action.Description, "Pre-heating cold battery before charging.")

		disabledStatus := coldStatus
		disabledStatus.BatteryChargingDisabled = true
		decDisabled, _ := finalizeDecisionAndPlan(ctx, path, tl, postHorizonValuation{}, disabledStatus, prevLockout, types.Price{DollarsPerKWH: 0.04}, now, coldSettings, nil, nil)
		assert.Contains(t, decDisabled.Action.Description, "Pre-heating cold battery before charging.")

		cappedStatus := coldStatus
		cappedStatus.MaxGridImportKW = 5.0
		cappedStatus.HomeKW = 4.8
		decCapped, _ := finalizeDecisionAndPlan(ctx, path, tl, postHorizonValuation{}, cappedStatus, prevLockout, types.Price{DollarsPerKWH: 0.04}, now, coldSettings, nil, nil)
		assert.Contains(t, decCapped.Action.Description, "Pre-heating cold battery before charging.")
	})
}

// TestPlanScenarios executes end-to-end multi-hour deterministic scenarios across various utilities and operating modes.
func TestPlanScenarios(t *testing.T) {
	t.Parallel()

	chicagoLoc, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)

	laLoc, err := time.LoadLocation("America/Los_Angeles")
	require.NoError(t, err)

	nyLoc, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)

	c := NewController()
	ctx := context.Background()

	t.Run("ComEd_SummerHeatwave_PeakDischarge", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 7, 20, 8, 0, 0, 0, chicagoLoc)

		currentPrice := types.Price{
			TSStart:              now,
			TSEnd:                now.Add(time.Hour),
			DollarsPerKWH:        0.06,
			GridUseDollarsPerKWH: 0.04,
		}

		var futurePrices []types.Price
		for h := 9; h < 32; h++ {
			day := 20
			hour := h
			if hour >= 24 {
				day = 21
				hour -= 24
			}
			rate := 0.08
			if hour >= 17 && hour <= 19 {
				rate = 0.85 // 5pm - 7pm peak price spike!
			} else if hour >= 0 && hour <= 6 {
				rate = 0.04 // overnight off-peak
			}
			futurePrices = append(futurePrices, types.Price{
				TSStart:              time.Date(2026, 7, day, hour, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 7, day, hour+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        rate,
				GridUseDollarsPerKWH: 0.04,
			})
		}

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50,
			TimeLocation:       "America/Chicago",
		}

		settings := types.Settings{
			MinBatterySOC:       20,
			GridChargeBatteries: true,
			GridExportSolar:     true,
		}

		decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, nil)
		require.NoError(t, err)
		require.NotNil(t, plan)
		assert.NotEmpty(t, decision.Action.Description)

		// Verify that during the 5pm-7pm spike hours, battery discharges to cover home load
		spikeStart := time.Date(2026, 7, 20, 17, 0, 0, 0, chicagoLoc)
		foundSpikeDischarge := false
		for _, period := range plan.Periods {
			if period.TSStart.Equal(spikeStart) {
				assert.Equal(t, types.BatteryModeLoad, period.BatteryMode, "must discharge battery during $0.85/kWh price spike")
				foundSpikeDischarge = true
				break
			}
		}
		assert.True(t, foundSpikeDischarge)
	})

	t.Run("ComEd_NegativePrice_UnconditionalCharge", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 4, 10, 13, 0, 0, 0, chicagoLoc)

		// Delivered rate is negative: -0.05 + 0.03 = -0.02
		currentPrice := types.Price{
			TSStart:              now,
			TSEnd:                now.Add(time.Hour),
			DollarsPerKWH:        -0.05,
			GridUseDollarsPerKWH: 0.03,
		}

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         40,
			TimeLocation:       "America/Chicago",
		}

		settings := types.Settings{
			MinBatterySOC:       20,
			GridChargeBatteries: true,
			GridExportSolar:     true,
		}

		var futurePrices []types.Price
		for h := 14; h < 18; h++ {
			futurePrices = append(futurePrices, types.Price{
				TSStart:              time.Date(2026, 4, 10, h, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 4, 10, h+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        0.10,
				GridUseDollarsPerKWH: 0.03,
			})
		}

		decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, nil)
		require.NoError(t, err)
		require.NotNil(t, plan)

		// Must unconditionally charge
		assert.Equal(t, types.BatteryModeChargeAny, decision.Action.BatteryMode)
		assert.Equal(t, types.ActionReasonAlwaysChargeBelowThreshold, decision.Action.Reason)
		assert.Equal(t, 100, decision.Action.ChargeToSOC)
	})

	t.Run("Ameren_MidnightPriceTruncation_PlansOverAvailableHours", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 5, 12, 11, 0, 0, 0, chicagoLoc)

		currentPrice := types.Price{
			TSStart:              now,
			TSEnd:                now.Add(time.Hour),
			DollarsPerKWH:        0.07,
			GridUseDollarsPerKWH: 0.04,
		}

		// Prices truncate at midnight
		var futurePrices []types.Price
		for h := 12; h < 24; h++ {
			futurePrices = append(futurePrices, types.Price{
				TSStart:              time.Date(2026, 5, 12, h, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 5, 12, h+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        0.08,
				GridUseDollarsPerKWH: 0.04,
			})
		}

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50,
			TimeLocation:       "America/Chicago",
		}

		settings := types.Settings{
			MinBatterySOC:       20,
			GridChargeBatteries: true,
		}

		decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, nil)
		require.NoError(t, err)
		require.NotNil(t, plan)
		assert.NotEmpty(t, decision.Action.Description)

		// Horizon plans over available hours ending at midnight (May 13th 00:00)
		lastPeriod := plan.Periods[len(plan.Periods)-1]
		assert.Equal(t, time.Date(2026, 5, 13, 0, 0, 0, 0, chicagoLoc), lastPeriod.TSEnd)
	})

	t.Run("PGE_EELEC_SummerSolarSurplus_4to9pmPeak", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 8, 1, 8, 0, 0, 0, laLoc)

		currentPrice := types.Price{
			TSStart:              now,
			TSEnd:                now.Add(time.Hour),
			DollarsPerKWH:        0.28,
			GridUseDollarsPerKWH: 0.05,
		}

		var futurePrices []types.Price
		for h := 9; h < 32; h++ {
			day := 1
			hour := h
			if hour >= 24 {
				day = 2
				hour -= 24
			}
			rate := 0.28 // off-peak
			if hour >= 16 && hour < 21 {
				rate = 0.62 // 4pm - 9pm peak!
			}
			futurePrices = append(futurePrices, types.Price{
				TSStart:              time.Date(2026, 8, day, hour, 0, 0, 0, laLoc),
				TSEnd:                time.Date(2026, 8, day, hour+1, 0, 0, 0, laLoc),
				DollarsPerKWH:        rate,
				GridUseDollarsPerKWH: 0.05,
			})
		}

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50,
			TimeLocation:       "America/Los_Angeles",
		}

		settings := types.Settings{
			MinBatterySOC:       20,
			GridChargeBatteries: true,
			GridExportSolar:     true,
		}

		decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, nil)
		require.NoError(t, err)
		require.NotNil(t, plan)
		assert.NotEmpty(t, decision.Action.Description)

		// 4pm - 9pm should discharge battery to avoid $0.67 delivered grid import
		peakTime := time.Date(2026, 8, 1, 16, 0, 0, 0, laLoc)
		foundPeakDischarge := false
		for _, p := range plan.Periods {
			if p.TSStart.Equal(peakTime) {
				assert.Equal(t, types.BatteryModeLoad, p.BatteryMode)
				foundPeakDischarge = true
				break
			}
		}
		assert.True(t, foundPeakDischarge)
	})

	t.Run("SCE_TOUDPRIME_DirectSolarExport_ManageTOU", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 7, 10, 12, 0, 0, 0, laLoc)

		currentPrice := types.Price{
			TSStart:              now,
			TSEnd:                now.Add(time.Hour),
			DollarsPerKWH:        0.22,
			GridUseDollarsPerKWH: 0.04,
		}

		var futurePrices []types.Price
		for h := 13; h < 24; h++ {
			p := types.Price{
				TSStart:                       time.Date(2026, 7, 10, h, 0, 0, 0, laLoc),
				TSEnd:                         time.Date(2026, 7, 10, h+1, 0, 0, 0, laLoc),
				DollarsPerKWH:                 0.22,
				GridUseDollarsPerKWH:          0.04,
				SeparateGenerationCredit:      true,
				GenerationCreditDollarsPerKWH: 0.40, // High solar export credit!
			}
			futurePrices = append(futurePrices, p)
		}

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         65,
			TimeLocation:       "America/Los_Angeles",
			SolarKW:            4.5,
			HomeKW:             1.2,
		}

		settings := types.Settings{
			MinBatterySOC:      20,
			GridExportSolar:    true,
			ManageTOUSchedules: true, // Direct solar export enabled!
		}

		decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, nil)
		require.NoError(t, err)
		require.NotNil(t, plan)

		// When direct solar export is active, solar mode can be SolarModeExport
		assert.NotEmpty(t, decision.Action.Description)
	})

	t.Run("SingleVPPEvent_Reaches100PctAtTMinus2h", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 8, 15, 10, 0, 0, 0, chicagoLoc)

		vppStart := time.Date(2026, 8, 15, 16, 0, 0, 0, chicagoLoc) // 4:00 PM
		vppEnd := time.Date(2026, 8, 15, 19, 0, 0, 0, chicagoLoc)   // 7:00 PM

		currentPrice := types.Price{
			TSStart:              now,
			TSEnd:                now.Add(time.Hour),
			DollarsPerKWH:        0.10,
			GridUseDollarsPerKWH: 0.04,
		}

		var futurePrices []types.Price
		for h := 11; h < 24; h++ {
			futurePrices = append(futurePrices, types.Price{
				TSStart:              time.Date(2026, 8, 15, h, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 8, 15, h+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        0.10,
				GridUseDollarsPerKWH: 0.04,
			})
		}

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         40,
			TimeLocation:       "America/Chicago",
			VPPEvents: []types.VPPEvent{
				{
					TSStart:   vppStart,
					TSEnd:     vppEnd,
					VPPSoc:    20,
					Mandatory: true,
				},
			},
		}

		settings := types.Settings{
			MinBatterySOC:       20,
			GridChargeBatteries: true,
			GridExportBatteries: true,
		}

		decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, nil)
		require.NoError(t, err)
		require.NotNil(t, plan)
		assert.NotEmpty(t, decision.Action.Description)

		// Between 2:00 PM (T-2h) and 4:00 PM (event start), battery must be in Standby
		standbyTime := time.Date(2026, 8, 15, 14, 0, 0, 0, chicagoLoc)
		for _, p := range plan.Periods {
			if p.TSStart.Equal(standbyTime) {
				assert.Equal(t, types.BatteryModeStandby, p.BatteryMode, "must hold Standby 2 hours before VPP event")
				assert.Equal(t, types.ActionReasonVPPPrep, p.Reason)
			}
			if p.TSStart.Equal(vppStart) {
				assert.Equal(t, types.ActionReasonVPPActive, p.Reason, "must discharge during VPP event")
			}
		}
	})

	t.Run("TeslaElectric_ERCOT_SuperSpikeDump", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 8, 10, 16, 0, 0, 0, chicagoLoc)

		// Wholesale export rate surges to $2.50/kWh!
		currentPrice := types.Price{
			TSStart:                       now,
			TSEnd:                         now.Add(time.Hour),
			DollarsPerKWH:                 0.18,
			GridUseDollarsPerKWH:          0.04,
			SeparateGenerationCredit:      true,
			GenerationCreditDollarsPerKWH: 2.50,
		}

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         80,
			TimeLocation:       "America/Chicago",
		}

		settings := types.Settings{
			ManageTOUSchedules:  true,
			MinBatterySOC:       20,
			GridExportBatteries: true,
		}

		var futurePrices []types.Price
		for h := 18; h < 22; h++ {
			futurePrices = append(futurePrices, types.Price{
				TSStart:              time.Date(2026, 8, 10, h, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 8, 10, h+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        0.12,
				GridUseDollarsPerKWH: 0.04,
			})
		}

		decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, nil)
		require.NoError(t, err)
		require.NotNil(t, plan)

		// Super-spike dumps battery to grid
		assert.Equal(t, types.BatteryModeExport, decision.Action.BatteryMode)
		assert.Equal(t, types.ActionReasonDirectExport, decision.Action.Reason)
	})

	t.Run("EVCharging_ActiveSession_EnforcesStandby", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 6, 15, 23, 0, 0, 0, chicagoLoc)

		currentPrice := types.Price{
			TSStart:              now,
			TSEnd:                now.Add(time.Hour),
			DollarsPerKWH:        0.06,
			GridUseDollarsPerKWH: 0.04,
		}

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         75,
			HomeKW:             8.2, // EV charger drawing 8.2 kW!
			TimeLocation:       "America/Chicago",
		}

		settings := types.Settings{
			MinBatterySOC:     20,
			EVChargingStandby: true,
		}

		var futurePrices []types.Price
		for h := range 4 {
			futurePrices = append(futurePrices, types.Price{
				TSStart:              time.Date(2026, 6, 16, h, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 6, 16, h+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        0.06,
				GridUseDollarsPerKWH: 0.04,
			})
		}

		decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, nil)
		require.NoError(t, err)
		require.NotNil(t, plan)

		assert.Equal(t, types.BatteryModeStandby, decision.Action.BatteryMode)
		assert.Equal(t, types.ActionReasonEVChargingStandby, decision.Action.Reason)
	})

	t.Run("EVChargingStandby_SustainedEveningHVACAndPartialHourHistory", func(t *testing.T) {
		t.Parallel()

		buildEveningStandbyPrices := func(now time.Time) (types.Price, []types.Price) {
			hourStart := now.Truncate(time.Hour)
			curPrice := types.Price{
				TSStart:              hourStart,
				TSEnd:                hourStart.Add(time.Hour),
				DollarsPerKWH:        0.25,
				GridUseDollarsPerKWH: 0.05,
			}
			var future []types.Price
			for h := 1; h <= 24; h++ {
				ts := hourStart.Add(time.Duration(h) * time.Hour)
				future = append(future, types.Price{
					TSStart:              ts,
					TSEnd:                ts.Add(time.Hour),
					DollarsPerKWH:        0.04,
					GridUseDollarsPerKWH: 0.01,
				})
			}
			return curPrice, future
		}

		t.Run("SustainedEveningHVACNotFalseTriggered", func(t *testing.T) {
			now := time.Date(2026, 6, 15, 22, 20, 0, 0, chicagoLoc)
			currentPrice, futurePrices := buildEveningStandbyPrices(now)

			// 3 days where 17:00-22:00 sits around 4.5 kWh sustained AC (< 4.8 kW); at 22:20 HomeKW = 5.2 kW
			// is only a +0.7 kW step (< 3.5 kW), so EVChargingStandby must NOT activate.
			var history []types.EnergyStats
			start := time.Date(2026, 6, 13, 0, 0, 0, 0, chicagoLoc)
			for ts := start; ts.Before(time.Date(2026, 6, 15, 22, 0, 0, 0, chicagoLoc)); ts = ts.Add(time.Hour) {
				load := 0.8
				if ts.Hour() >= 17 && ts.Hour() <= 22 {
					load = 4.5
				}
				history = append(history, types.EnergyStats{
					TSHourStart:  ts,
					TimeLocation: "America/Chicago",
					HomeKWH:      load,
				})
			}

			status := types.SystemStatus{
				Timestamp:          now,
				BatteryCapacityKWH: 13.5,
				BatterySOC:         75,
				HomeKW:             5.2,
				TimeLocation:       "America/Chicago",
			}
			settings := types.Settings{
				MinBatterySOC:     20,
				EVChargingStandby: true,
			}

			decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, history, nil, settings, nil)
			require.NoError(t, err)
			require.NotNil(t, plan)
			assert.Equal(t, types.BatteryModeLoad, decision.Action.BatteryMode)
			assert.NotEqual(t, types.ActionReasonEVChargingStandby, decision.Action.Reason)
		})

		t.Run("PartialCurrentHourBucketExcludedFromBaseline", func(t *testing.T) {
			now := time.Date(2026, 6, 15, 22, 40, 0, 0, chicagoLoc)
			currentPrice, futurePrices := buildEveningStandbyPrices(now)

			// Prior completed hours: 16:00-17:00 at 0.9 kWh, 18:00-21:00 at 8.0 kWh (prior session),
			// PLUS an in-progress partial bucket at 22:00 with 4.6 kWh. Without excluding 22:00,
			// baselines would be [0.9, 4.6] (median 4.6 kW), shrinking 8.0 kW step to 3.4 < 3.5 kW.
			var history []types.EnergyStats
			start := time.Date(2026, 6, 14, 0, 0, 0, 0, chicagoLoc)
			for ts := start; ts.Before(time.Date(2026, 6, 15, 22, 0, 0, 0, chicagoLoc)); ts = ts.Add(time.Hour) {
				load := 0.9
				if ts.Day() == 15 && ts.Hour() >= 18 && ts.Hour() <= 21 {
					load = 8.0
				}
				history = append(history, types.EnergyStats{
					TSHourStart:  ts,
					TimeLocation: "America/Chicago",
					HomeKWH:      load,
				})
			}
			history = append(history, types.EnergyStats{
				TSHourStart:  time.Date(2026, 6, 15, 22, 0, 0, 0, chicagoLoc),
				TimeLocation: "America/Chicago",
				HomeKWH:      4.6,
			})

			status := types.SystemStatus{
				Timestamp:          now,
				BatteryCapacityKWH: 13.5,
				BatterySOC:         75,
				HomeKW:             8.0,
				TimeLocation:       "America/Chicago",
			}
			settings := types.Settings{
				MinBatterySOC:     20,
				EVChargingStandby: true,
			}

			decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, history, nil, settings, nil)
			require.NoError(t, err)
			require.NotNil(t, plan)
			assert.Equal(t, types.BatteryModeStandby, decision.Action.BatteryMode)
			assert.Equal(t, types.ActionReasonEVChargingStandby, decision.Action.Reason)
		})
	})

	t.Run("EVChargingStandby_FastChargerSite_IgnoresSub68KWApplianceSpike", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 6, 15, 22, 15, 0, 0, chicagoLoc)
		hourStart := now.Truncate(time.Hour)
		currentPrice := types.Price{
			TSStart:              hourStart,
			TSEnd:                hourStart.Add(time.Hour),
			DollarsPerKWH:        0.25,
			GridUseDollarsPerKWH: 0.05,
		}
		var futurePrices []types.Price
		for h := 1; h <= 24; h++ {
			ts := hourStart.Add(time.Duration(h) * time.Hour)
			futurePrices = append(futurePrices, types.Price{
				TSStart:              ts,
				TSEnd:                ts.Add(time.Hour),
				DollarsPerKWH:        0.04,
				GridUseDollarsPerKWH: 0.01,
			})
		}

		// 7 days of completed history with 0.8 kWh base and two 11.4 kWh nights at 01:00-02:00 (>= 4 core hours -> 6.8 / 5.4 kW).
		var history []types.EnergyStats
		startDate := time.Date(2026, 6, 8, 0, 0, 0, 0, chicagoLoc)
		for ts := startDate; ts.Before(hourStart); ts = ts.Add(time.Hour) {
			load := 0.8
			dayOffset := int(ts.Sub(startDate).Hours()) / 24
			if (dayOffset == 1 || dayOffset == 3) && (ts.Hour() == 1 || ts.Hour() == 2) {
				load = 11.4
			}
			history = append(history, types.EnergyStats{
				TSHourStart:  ts,
				TimeLocation: "America/Chicago",
				HomeKWH:      load,
			})
		}

		settings := types.Settings{
			MinBatterySOC:     20,
			EVChargingStandby: true,
		}

		// 5.6 kW appliance spike must NOT enter EVChargingStandby on a 6.8 kW fast-charger site.
		applianceStatus := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         75,
			HomeKW:             5.6,
			TimeLocation:       "America/Chicago",
		}
		decision, plan, err := c.Plan(ctx, applianceStatus, currentPrice, futurePrices, history, nil, settings, nil)
		require.NoError(t, err)
		require.NotNil(t, plan)
		assert.Equal(t, types.BatteryModeLoad, decision.Action.BatteryMode)
		assert.NotEqual(t, types.ActionReasonEVChargingStandby, decision.Action.Reason)

		// 11.2 kW actual EV charge MUST still enter EVChargingStandby.
		evStatus := applianceStatus
		evStatus.HomeKW = 11.2
		decision, plan, err = c.Plan(ctx, evStatus, currentPrice, futurePrices, history, nil, settings, nil)
		require.NoError(t, err)
		require.NotNil(t, plan)
		assert.Equal(t, types.BatteryModeStandby, decision.Action.BatteryMode)
		assert.Equal(t, types.ActionReasonEVChargingStandby, decision.Action.Reason)
	})

	t.Run("ConEd_NY_StrictReserveFloor_HeavyWinterLoad", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 1, 15, 18, 0, 0, 0, nyLoc)

		currentPrice := types.Price{
			TSStart:              now,
			TSEnd:                now.Add(time.Hour),
			DollarsPerKWH:        0.35,
			GridUseDollarsPerKWH: 0.08,
		}

		// Battery is at 35% (exactly at the 35% reserve floor)
		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         35,
			HomeKW:             4.5,
			TimeLocation:       "America/New_York",
		}

		settings := types.Settings{
			MinBatterySOC: 35,
		}

		var futurePrices []types.Price
		for h := 19; h < 23; h++ {
			futurePrices = append(futurePrices, types.Price{
				TSStart:              time.Date(2026, 1, 15, h, 0, 0, 0, nyLoc),
				TSEnd:                time.Date(2026, 1, 15, h+1, 0, 0, 0, nyLoc),
				DollarsPerKWH:        0.35,
				GridUseDollarsPerKWH: 0.08,
			})
		}

		decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, nil)
		require.NoError(t, err)
		require.NotNil(t, plan)

		// Must protect reserve floor
		assert.Equal(t, types.ActionReasonBatteryAtReserve, decision.Action.Reason)
	})

	t.Run("MultiVPP_BackToBackEvents", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 8, 20, 8, 0, 0, 0, chicagoLoc)

		vpp1Start := time.Date(2026, 8, 20, 12, 0, 0, 0, chicagoLoc)
		vpp1End := time.Date(2026, 8, 20, 14, 0, 0, 0, chicagoLoc)

		vpp2Start := time.Date(2026, 8, 20, 19, 0, 0, 0, chicagoLoc)
		vpp2End := time.Date(2026, 8, 20, 21, 0, 0, 0, chicagoLoc)

		currentPrice := types.Price{
			TSStart:              now,
			TSEnd:                now.Add(time.Hour),
			DollarsPerKWH:        0.08,
			GridUseDollarsPerKWH: 0.04,
		}

		var futurePrices []types.Price
		for h := 9; h < 24; h++ {
			futurePrices = append(futurePrices, types.Price{
				TSStart:              time.Date(2026, 8, 20, h, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 8, 20, h+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        0.08,
				GridUseDollarsPerKWH: 0.04,
			})
		}

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         100,
			TimeLocation:       "America/Chicago",
			VPPEvents: []types.VPPEvent{
				{
					TSStart:   vpp1Start,
					TSEnd:     vpp1End,
					VPPSoc:    30,
					Mandatory: true,
				},
				{
					TSStart:   vpp2Start,
					TSEnd:     vpp2End,
					VPPSoc:    30,
					Mandatory: true,
				},
			},
		}

		settings := types.Settings{
			MinBatterySOC:       20,
			GridChargeBatteries: true,
			GridExportBatteries: true,
		}

		decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, nil)
		require.NoError(t, err)
		require.NotNil(t, plan)
		assert.NotEmpty(t, decision.Action.Description)

		// Check that both VPP events have their 2-hour standby lock before event start
		// Event 1 lock: 10:00 AM (12:00 - 2h)
		// Event 2 lock: 17:00 PM (19:00 - 2h)
		lock1Time := time.Date(2026, 8, 20, 10, 0, 0, 0, chicagoLoc)
		lock2Time := time.Date(2026, 8, 20, 17, 0, 0, 0, chicagoLoc)

		for _, p := range plan.Periods {
			if p.TSStart.Equal(lock1Time) || p.TSStart.Equal(lock2Time) {
				assert.Equal(t, types.BatteryModeStandby, p.BatteryMode, "must hold Standby 2h before VPP event at %s", p.TSStart)
				assert.Equal(t, types.ActionReasonVPPPrep, p.Reason)
			}
			if p.TSStart.Equal(vpp1Start) || p.TSStart.Equal(vpp2Start) {
				assert.Equal(t, types.ActionReasonVPPActive, p.Reason, "must discharge during VPP event at %s", p.TSStart)
			}
		}
	})

	t.Run("WinterLowSolar_DeficitPreCharging", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 1, 20, 3, 0, 0, 0, chicagoLoc)

		currentPrice := types.Price{
			TSStart:              now,
			TSEnd:                now.Add(time.Hour),
			DollarsPerKWH:        0.04,
			GridUseDollarsPerKWH: 0.04,
		}

		var futurePrices []types.Price
		for h := 4; h < 24; h++ {
			rate := 0.08
			if h >= 17 && h <= 20 {
				rate = 0.50
			}
			futurePrices = append(futurePrices, types.Price{
				TSStart:              time.Date(2026, 1, 20, h, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 1, 20, h+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        rate,
				GridUseDollarsPerKWH: 0.04,
			})
		}

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         25,
			HomeKW:             1.5,
			TimeLocation:       "America/Chicago",
		}

		settings := types.Settings{
			MinBatterySOC:       20,
			GridChargeBatteries: true,
		}

		decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, nil)
		require.NoError(t, err)
		require.NotNil(t, plan)

		assert.Equal(t, types.BatteryModeChargeAny, decision.Action.BatteryMode)
		assert.Equal(t, types.ActionReasonDeficitChargeNow, decision.Action.Reason)
	})

	t.Run("ZeroExportCurtailment_ChargesFromSolar", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 6, 20, 12, 0, 0, 0, chicagoLoc)

		currentPrice := types.Price{
			TSStart:              now,
			TSEnd:                now.Add(time.Hour),
			DollarsPerKWH:        0.12,
			GridUseDollarsPerKWH: 0.04,
		}

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50,
			SolarKW:            6.0,
			HomeKW:             1.0,
			TimeLocation:       "America/Chicago",
		}

		settings := types.Settings{
			MinBatterySOC:   20,
			GridExportSolar: false,
		}

		var futurePrices []types.Price
		for h := 13; h < 17; h++ {
			futurePrices = append(futurePrices, types.Price{
				TSStart:              time.Date(2026, 6, 20, h, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 6, 20, h+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        0.12,
				GridUseDollarsPerKWH: 0.04,
			})
		}

		decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, nil)
		require.NoError(t, err)
		require.NotNil(t, plan)

		assert.Equal(t, types.BatteryModeLoad, decision.Action.BatteryMode)
	})

	t.Run("Plan_FiltersFaultsPausedAndStaleActions", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 5, 10, 14, 0, 0, 0, chicagoLoc)
		currentPrice := types.Price{
			TSStart:              now,
			TSEnd:                now.Add(time.Hour),
			DollarsPerKWH:        0.04,
			GridUseDollarsPerKWH: 0.02,
		}

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50.0,
			MaxBatteryChargeKW: 5.0,
			HomeKW:             1.5,
			TimeLocation:       "America/Chicago",
		}

		settings := types.Settings{
			MinBatterySOC:       20,
			GridChargeBatteries: true,
		}

		// 14:00-17:00 is flat off-peak ($0.06 delivered), followed by 17:00-20:00 peak ($0.47 delivered).
		// When lastAction is nil, the planner waits in Standby at 14:00 and charges later in the flat block.
		// When lastAction is a valid active ChargeAny, isContinuingCharge anchors the charge at step 0.
		futurePrices := []types.Price{
			{
				TSStart:              now.Add(time.Hour),
				TSEnd:                now.Add(2 * time.Hour),
				DollarsPerKWH:        0.04,
				GridUseDollarsPerKWH: 0.02,
			},
			{
				TSStart:              now.Add(2 * time.Hour),
				TSEnd:                now.Add(3 * time.Hour),
				DollarsPerKWH:        0.04,
				GridUseDollarsPerKWH: 0.02,
			},
			{
				TSStart:              now.Add(3 * time.Hour),
				TSEnd:                now.Add(6 * time.Hour),
				DollarsPerKWH:        0.45,
				GridUseDollarsPerKWH: 0.02,
			},
		}

		// Baseline: When lastAction is valid ChargeAny, step-0 continuity maintains ChargeAny
		validCharge := &types.Action{
			BatteryMode: types.BatteryModeChargeAny,
			Timestamp:   now.Add(-15 * time.Minute),
		}
		decValid, _, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, validCharge)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeChargeAny, decValid.Action.BatteryMode)

		// 1. Fault action is filtered -> treated as nil -> chooses BatteryModeStandby (WaitingToCharge)
		faultAction := &types.Action{
			BatteryMode: types.BatteryModeChargeAny,
			Fault:       true,
			Timestamp:   now.Add(-15 * time.Minute),
		}
		decFault, _, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, faultAction)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeStandby, decFault.Action.BatteryMode)

		// 2. Paused action is filtered -> chooses BatteryModeStandby
		pausedAction := &types.Action{
			BatteryMode: types.BatteryModeChargeAny,
			Paused:      true,
			Timestamp:   now.Add(-15 * time.Minute),
		}
		decPaused, _, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, pausedAction)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeStandby, decPaused.Action.BatteryMode)

		// 3. BatteryModeNoChange is filtered -> chooses BatteryModeStandby
		noChangeAction := &types.Action{
			BatteryMode: types.BatteryModeNoChange,
			Timestamp:   now.Add(-15 * time.Minute),
		}
		decNoChange, _, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, noChangeAction)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeStandby, decNoChange.Action.BatteryMode)

		// 4. Stale action (>90m) is filtered -> chooses BatteryModeStandby
		staleAction := &types.Action{
			BatteryMode: types.BatteryModeChargeAny,
			Timestamp:   now.Add(-95 * time.Minute),
		}
		decStale, _, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, staleAction)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeStandby, decStale.Action.BatteryMode)
	})

	t.Run("ProfileComparison_ConservativeVsAggressive", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 7, 10, 16, 0, 0, 0, chicagoLoc)

		currentPrice := types.Price{
			TSStart:              now,
			TSEnd:                now.Add(time.Hour),
			DollarsPerKWH:        0.30,
			GridUseDollarsPerKWH: 0.04,
		}

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         28,
			HomeKW:             2.0,
			TimeLocation:       "America/Chicago",
		}

		settingsConservative := types.Settings{
			MinBatterySOC:       20,
			OptimizationProfile: "conservative",
			GridChargeBatteries: true,
		}

		var futurePrices []types.Price
		for h := 17; h < 21; h++ {
			futurePrices = append(futurePrices, types.Price{
				TSStart:              time.Date(2026, 7, 10, h, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 7, 10, h+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        0.30,
				GridUseDollarsPerKWH: 0.04,
			})
		}

		// Even with Conservative profile (10% ReserveBufferPercent), when the battery is at 28% SOC
		// above the 20% MinBatterySOC physical reserve with no higher future rate ahead, it must
		// discharge down to the 20% reserve rather than locking into batteryAtReserve at 30%.
		decisionCons, planCons, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settingsConservative, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeLoad, decisionCons.Action.BatteryMode)
		assert.Equal(t, types.ActionReasonSufficientBattery, decisionCons.Action.Reason)
		require.NotEmpty(t, planCons.Periods)
		assert.InDelta(t, 20.0, planCons.Periods[len(planCons.Periods)-1].EndSOC, 0.5,
			"Conservative plan must discharge down to the 20% physical reserve floor when covering load")

		settingsAggressive := types.Settings{
			MinBatterySOC:       20,
			OptimizationProfile: "aggressive",
			GridChargeBatteries: true,
		}

		decisionAggr, planAggr, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settingsAggressive, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeLoad, decisionAggr.Action.BatteryMode)
		assert.Equal(t, types.ActionReasonSufficientBattery, decisionAggr.Action.Reason)
		require.NotEmpty(t, planAggr.Periods)
		assert.InDelta(t, 20.0, planAggr.Periods[len(planAggr.Periods)-1].EndSOC, 0.5)
	})

	t.Run("TailEndBatteryDump_BeforeNightRatePlummet", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 8, 25, 19, 0, 0, 0, chicagoLoc)

		currentPrice := types.Price{
			TSStart:                       now,
			TSEnd:                         now.Add(time.Hour),
			DollarsPerKWH:                 0.15,
			GridUseDollarsPerKWH:          0.04,
			SeparateGenerationCredit:      true,
			GenerationCreditDollarsPerKWH: 0.45,
		}

		var futurePrices []types.Price
		for h := 20; h < 24; h++ {
			futurePrices = append(futurePrices, types.Price{
				TSStart:                       time.Date(2026, 8, 25, h, 0, 0, 0, chicagoLoc),
				TSEnd:                         time.Date(2026, 8, 25, h+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:                 0.08,
				GridUseDollarsPerKWH:          0.04,
				SeparateGenerationCredit:      true,
				GenerationCreditDollarsPerKWH: 0.03,
			})
		}

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         85,
			TimeLocation:       "America/Chicago",
		}

		settings := types.Settings{
			ManageTOUSchedules:  true,
			MinBatterySOC:       20,
			GridExportBatteries: true,
		}

		decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, nil)
		require.NoError(t, err)
		require.NotNil(t, plan)

		assert.Equal(t, types.BatteryModeExport, decision.Action.BatteryMode)
		assert.Equal(t, types.ActionReasonDirectExport, decision.Action.Reason)
	})

	t.Run("FastTrackDelay_StartsChargeImmediately", func(t *testing.T) {
		t.Parallel()

		// 7:50 AM: 10 minutes before an 8:00 AM charge window.
		// Off-peak rate ($0.05) is identical at 7:50 and 8:00. Peak ($0.50) begins at 9:00 AM.
		// Battery needs charging to survive the upcoming 9:00 AM peak.
		now := time.Date(2026, 8, 25, 7, 50, 0, 0, chicagoLoc)

		currentPrice := types.Price{
			TSStart:              now,
			TSEnd:                time.Date(2026, 8, 25, 8, 0, 0, 0, chicagoLoc),
			DollarsPerKWH:        0.05,
			GridUseDollarsPerKWH: 0.02,
		}

		futurePrices := []types.Price{
			{
				TSStart:              time.Date(2026, 8, 25, 8, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 8, 25, 9, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        0.05,
				GridUseDollarsPerKWH: 0.02,
			},
			{
				TSStart:              time.Date(2026, 8, 25, 9, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 8, 25, 11, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        0.50,
				GridUseDollarsPerKWH: 0.05,
			},
			{
				TSStart:              time.Date(2026, 8, 25, 11, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 8, 25, 24, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        0.10,
				GridUseDollarsPerKWH: 0.02,
			},
		}

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 10.0,
			BatterySOC:         50,
			MaxBatteryChargeKW: 5.0,
			HomeKW:             3.5,
			TimeLocation:       "America/Chicago",
		}

		settings := types.Settings{
			MinBatterySOC:       20,
			GridChargeBatteries: true,
		}

		lastAction := &types.Action{
			BatteryMode: types.BatteryModeStandby,
		}

		decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, lastAction)
		require.NoError(t, err)
		require.NotNil(t, plan)

		assert.Equal(t, types.BatteryModeChargeAny, decision.Action.BatteryMode,
			"must fast-track charge immediately at 7:50 AM instead of delaying to 8:00 AM due to 20-25 min polling cycle")
		assert.Equal(t, types.ActionReasonDeficitChargeNow, decision.Action.Reason,
			"reason must reflect underlying deficit charge need")
		assert.Contains(t, decision.Action.Description, "Pre-charging",
			"description must explain why the battery is charging")
	})

	t.Run("FlatOffPeak_DelaysChargingJustInTimeBeforePeak", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 7, 20, 0, 0, 0, 0, chicagoLoc) // Midnight 00:00

		currentPrice := types.Price{
			TSStart:              now,
			TSEnd:                now.Add(time.Hour),
			DollarsPerKWH:        0.04,
			GridUseDollarsPerKWH: 0.02,
		}

		var futurePrices []types.Price
		for h := 1; h < 24; h++ {
			rate := 0.04 // Flat off-peak overnight ($0.06 delivered)
			if h >= 6 && h < 10 {
				rate = 0.45 // Morning peak ($0.47 delivered)
			} else if h >= 10 {
				rate = 0.08
			}
			futurePrices = append(futurePrices, types.Price{
				TSStart:              time.Date(2026, 7, 20, h, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 7, 20, h+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        rate,
				GridUseDollarsPerKWH: 0.02,
			})
		}

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50.0,
			MaxBatteryChargeKW: 5.0,
			HomeKW:             1.5,
			SolarKW:            0.0,
			TimeLocation:       "America/Chicago",
		}

		settings := types.Settings{
			MinBatterySOC:       20,
			GridChargeBatteries: true,
		}

		decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, nil)
		require.NoError(t, err)
		require.NotNil(t, plan)

		// At midnight, planner should standby and wait rather than charging 6 hours prematurely
		assert.Equal(t, types.BatteryModeStandby, decision.Action.BatteryMode,
			"must standby at midnight instead of charging early when off-peak rate is flat until 6 AM")

		// Later in the night (closer to 6 AM), plan periods must schedule the charge
		foundPlannedCharge := false
		for _, p := range plan.Periods {
			if p.TSStart.Hour() >= 4 && p.TSStart.Hour() < 6 && p.BatteryMode == types.BatteryModeChargeAny {
				foundPlannedCharge = true
				break
			}
		}
		assert.True(t, foundPlannedCharge, "must schedule charging just-in-time in the hours leading up to 6 AM peak")
	})

	t.Run("VPPPrep_MultiHourCharging_SelectsCheapestHoursNeededToReachTarget", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 8, 15, 10, 0, 0, 0, chicagoLoc)      // 10:00 AM
		vppStart := time.Date(2026, 8, 15, 16, 0, 0, 0, chicagoLoc) // 4:00 PM (16:00)
		vppEnd := time.Date(2026, 8, 15, 19, 0, 0, 0, chicagoLoc)   // 7:00 PM (19:00)
		deadline := time.Date(2026, 8, 15, 14, 0, 0, 0, chicagoLoc) // 2:00 PM (14:00, 2h standby lead time)

		currentPrice := types.Price{
			TSStart:              now,
			TSEnd:                now.Add(time.Hour),
			DollarsPerKWH:        0.18, // 10:00 - 11:00: $0.18
			GridUseDollarsPerKWH: 0.02,
		}

		var futurePrices []types.Price
		for h := 11; h < 24; h++ {
			var rate float64
			switch h {
			case 11:
				rate = 0.18 // 11:00 - 12:00: $0.18
			case 12:
				rate = 0.12 // 12:00 - 13:00: $0.12 (2nd cheapest window!)
			case 13:
				rate = 0.10 // 13:00 - 14:00: $0.10 (cheapest, but only 1 hour!)
			case 14, 15:
				rate = 0.15 // 14:00 - 16:00: 2h standby lock
			case 16, 17, 18:
				rate = 0.50 // 16:00 - 19:00: VPP active event
			default:
				rate = 0.10
			}
			futurePrices = append(futurePrices, types.Price{
				TSStart:              time.Date(2026, 8, 15, h, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 8, 15, h+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        rate,
				GridUseDollarsPerKWH: 0.02,
			})
		}

		// Battery starts at 30% SOC (needs 2 full hours of 5 kW charging to reach 100%)
		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         30.0,
			MaxBatteryChargeKW: 5.0,
			HomeKW:             1.0,
			SolarKW:            0.0,
			TimeLocation:       "America/Chicago",
			VPPEvents: []types.VPPEvent{
				{
					TSStart:   vppStart,
					TSEnd:     vppEnd,
					VPPSoc:    20,
					Mandatory: true,
				},
			},
		}

		settings := types.Settings{
			MinBatterySOC:       20,
			GridChargeBatteries: true,
			GridExportBatteries: true,
		}

		decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, nil)
		require.NoError(t, err)
		require.NotNil(t, plan)

		// At 10:00 AM, controller should standby and wait for cheaper upcoming hours (12:00 and 13:00)
		assert.Equal(t, types.BatteryModeStandby, decision.Action.BatteryMode,
			"must standby at 10:00 AM when cheaper pre-VPP charging hours exist ahead")

		// Periods 12:00-13:00 ($0.12) and 13:00-14:00 ($0.10) must BOTH be scheduled for charging
		// because the cheapest 1-hour window ($0.10) alone is insufficient to reach 100% by deadline
		chargedHour12 := false
		chargedHour13 := false
		standbyAtDeadline := false
		for _, p := range plan.Periods {
			if p.TSStart.Hour() == 12 && p.BatteryMode == types.BatteryModeChargeAny {
				chargedHour12 = true
			}
			if p.TSStart.Hour() == 13 && p.BatteryMode == types.BatteryModeChargeAny {
				chargedHour13 = true
			}
			if p.TSStart.Equal(deadline) && p.BatteryMode == types.BatteryModeStandby {
				standbyAtDeadline = true
				assert.GreaterOrEqual(t, p.StartSOC, 99.0, "must reach full 100%% SOC by 14:00 deadline")
			}
		}
		assert.True(t, chargedHour12, "must charge during 12:00-13:00 to satisfy 2-hour charging requirement")
		assert.True(t, chargedHour13, "must charge during 13:00-14:00 (cheapest hour)")
		assert.True(t, standbyAtDeadline, "must hold Standby at 14:00 deadline with battery at 100%%")
	})

	t.Run("VPPPrep_WithUpcomingSolar_ChargesOnlyToSolarHeadroomTarget", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 8, 15, 9, 0, 0, 0, chicagoLoc)
		currentPrice := types.Price{
			TSStart:              now,
			TSEnd:                now.Add(time.Hour),
			DollarsPerKWH:        0.06,
			GridUseDollarsPerKWH: 0.02,
		}

		vppStart := time.Date(2026, 8, 15, 13, 0, 0, 0, chicagoLoc)
		vppEnd := time.Date(2026, 8, 15, 15, 0, 0, 0, chicagoLoc)

		var futurePrices []types.Price
		for h := 10; h < 34; h++ {
			rate := 0.06
			if h >= 13 && h < 15 {
				rate = 0.50
			}
			futurePrices = append(futurePrices, types.Price{
				TSStart:              time.Date(2026, 8, 15, h, 0, 0, 0, chicagoLoc),
				TSEnd:                time.Date(2026, 8, 15, h+1, 0, 0, 0, chicagoLoc),
				DollarsPerKWH:        rate,
				GridUseDollarsPerKWH: 0.02,
			})
		}

		// Battery starts at 20% SOC (15.0 kWh capacity, 3.0 kWh energy)
		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 15.0,
			BatterySOC:         20.0,
			MaxBatteryChargeKW: 8.0,
			HomeKW:             0.5,
			SolarKW:            1.0,
			TimeLocation:       "America/Chicago",
			VPPEvents: []types.VPPEvent{
				{
					TSStart:   vppStart,
					TSEnd:     vppEnd,
					VPPSoc:    20,
					Mandatory: true,
				},
			},
		}

		// Historical baseline showing ~4.0 kWh solar per hour from 9:00 to 11:00 (before 11:00 T-2h deadline)
		var history []types.EnergyStats
		for d := 1; d <= 7; d++ {
			day := now.AddDate(0, 0, -d)
			for h := range 24 {
				solar := 0.0
				if h >= 9 && h < 11 {
					solar = 4.0
				}
				history = append(history, types.EnergyStats{
					TSHourStart:  time.Date(day.Year(), day.Month(), day.Day(), h, 0, 0, 0, chicagoLoc),
					HomeKWH:      0.5,
					SolarKWH:     solar,
					TimeLocation: "America/Chicago",
				})
			}
		}

		settings := types.Settings{
			MinBatterySOC:       20,
			GridChargeBatteries: true,
			GridExportBatteries: true,
		}

		decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, history, nil, settings, nil)
		require.NoError(t, err)
		require.NotNil(t, plan)

		// Controller at 9:00 AM charges from 9:00-10:20 up to ~86% (absorbing both grid power and 9:00-10:20 solar),
		// leaving ~14% headroom for the remaining 10:20-11:00 solar so the battery reaches 100% by the 11:00 T-2h deadline.
		assert.Equal(t, types.BatteryModeChargeAny, decision.Action.BatteryMode)
		assert.Less(t, decision.Action.ChargeToSOC, 90, "chargeToSOC must leave headroom for remaining daytime solar")

		// Verify that at VPP start (13:00), battery reaches 100% thanks to daytime solar
		var vppPeriod *types.PlanPeriod
		for i := range plan.Periods {
			if plan.Periods[i].TSStart.Equal(vppStart) {
				vppPeriod = &plan.Periods[i]
				break
			}
		}
		require.NotNil(t, vppPeriod, "VPP event period must exist in plan")
		assert.GreaterOrEqual(t, vppPeriod.StartSOC, 99.0, "battery must reach full SOC by VPP start")
	})

	t.Run("ReturnsSimulationParams", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 7, 20, 12, 0, 0, 0, chicagoLoc)
		currentPrice := types.Price{
			TSStart:       now,
			TSEnd:         now.Add(time.Hour),
			DollarsPerKWH: 0.10,
		}
		var futurePrices []types.Price
		for h := 1; h <= 24; h++ {
			futurePrices = append(futurePrices, types.Price{
				TSStart:       now.Add(time.Duration(h) * time.Hour),
				TSEnd:         now.Add(time.Duration(h+1) * time.Hour),
				DollarsPerKWH: 0.10,
			})
		}
		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         50,
			TimeLocation:       "America/Chicago",
		}
		settings := types.Settings{
			MinBatterySOC: 20,
		}
		var history []types.EnergyStats
		for d := 1; d <= 7; d++ {
			for h := range 24 {
				history = append(history, types.EnergyStats{
					TSHourStart:  now.AddDate(0, 0, -d).Truncate(24 * time.Hour).Add(time.Duration(h) * time.Hour),
					HomeKWH:      1.5,
					SolarKWH:     0.5,
					TimeLocation: "America/Chicago",
				})
			}
		}

		decision, _, err := c.Plan(ctx, status, currentPrice, futurePrices, history, nil, settings, nil)
		require.NoError(t, err)
		assert.Equal(t, "none", decision.SimulationParams.DetectedShift)
		assert.Equal(t, decision.SimulationParams, decision.Action.SimulationParams)
	})

	t.Run("PrioritizesContiguousChargingOverFragmented", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 7, 20, 0, 0, 0, 0, chicagoLoc)

		currentPrice := types.Price{
			TSStart:              now,
			TSEnd:                now.Add(time.Hour),
			DollarsPerKWH:        0.05,
			GridUseDollarsPerKWH: 0.02,
		}

		var futurePrices []types.Price
		for h := 1; h <= 12; h++ {
			rate := 0.05 // Flat off-peak overnight (01:00 - 06:00)
			if h >= 7 && h <= 10 {
				rate = 0.50 // Peak morning window
			}
			futurePrices = append(futurePrices, types.Price{
				TSStart:              now.Add(time.Duration(h) * time.Hour),
				TSEnd:                now.Add(time.Duration(h+1) * time.Hour),
				DollarsPerKWH:        rate,
				GridUseDollarsPerKWH: 0.02,
			})
		}

		status := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 13.5,
			BatterySOC:         20.0,
			MaxBatteryChargeKW: 3.3,
			HomeKW:             1.5,
			SolarKW:            0.0,
			TimeLocation:       "America/Chicago",
		}

		settings := types.Settings{
			MinBatterySOC:       20,
			GridChargeBatteries: true,
			GridExportSolar:     true,
			ManageTOUSchedules:  true,
		}

		decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, nil)
		require.NoError(t, err)
		require.NotNil(t, plan)
		assert.NotEmpty(t, decision.Action.Description)

		// Collect all charging intervals
		var chargePeriods []types.PlanPeriod
		for _, p := range plan.Periods {
			if p.BatteryMode == types.BatteryModeChargeAny {
				chargePeriods = append(chargePeriods, p)
			}
		}

		require.GreaterOrEqual(t, len(chargePeriods), 2, "must schedule charging intervals to cover peak")
		// Verify that all charge intervals are strictly contiguous (no gaps / start-stop chattering)
		for i := 1; i < len(chargePeriods); i++ {
			assert.Equal(t, chargePeriods[i-1].TSEnd, chargePeriods[i].TSStart, "charging intervals must be contiguous without alternating fragmentation")
		}
	})

	t.Run("BatteryAtReserve_AbnormalUsage", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 9, 20, 20, 15, 0, 0, nyLoc) // 8:15 PM

		currentPrice := types.Price{
			TSStart:              time.Date(2026, 9, 20, 20, 0, 0, 0, nyLoc),
			TSEnd:                time.Date(2026, 9, 20, 21, 0, 0, 0, nyLoc),
			DollarsPerKWH:        0.12,
			GridUseDollarsPerKWH: 0.04,
		}

		var futurePrices []types.Price
		for h := 21; h < 45; h++ {
			day := 20
			hour := h
			if hour >= 24 {
				day = 21
				hour -= 24
			}
			futurePrices = append(futurePrices, types.Price{
				TSStart:              time.Date(2026, 9, day, hour, 0, 0, 0, nyLoc),
				TSEnd:                time.Date(2026, 9, day, hour+1, 0, 0, 0, nyLoc),
				DollarsPerKWH:        0.12,
				GridUseDollarsPerKWH: 0.04,
			})
		}

		// Historical baseline for the past 4 weeks: 1.0 kWh per hour
		var history []types.EnergyStats
		for week := 1; week <= 4; week++ {
			dayStart := now.Add(time.Duration(-week*7*24) * time.Hour).Truncate(24 * time.Hour)
			for h := range 24 {
				history = append(history, types.EnergyStats{
					TSHourStart:  dayStart.Add(time.Duration(h) * time.Hour),
					HomeKWH:      1.0,
					TimeLocation: "America/New_York",
				})
			}
		}

		// Recent completed hours today: high usage spike (e.g. heavy cooking / appliance use)
		// Hour 18 (6pm-7pm): 3.5 kWh
		// Hour 19 (7pm-8pm): 4.0 kWh
		history = append(history,
			types.EnergyStats{
				TSHourStart:  time.Date(2026, 9, 20, 18, 0, 0, 0, nyLoc),
				HomeKWH:      3.5,
				TimeLocation: "America/New_York",
			},
			types.EnergyStats{
				TSHourStart:  time.Date(2026, 9, 20, 19, 0, 0, 0, nyLoc),
				HomeKWH:      4.0,
				TimeLocation: "America/New_York",
			},
		)

		status := types.SystemStatus{
			Timestamp:          now,
			TimeLocation:       "America/New_York",
			BatteryCapacityKWH: 13.5,
			BatterySOC:         20.0, // Exactly at reserve
			HomeKW:             2.5,
			SolarKW:            0.0,
		}

		settings := types.Settings{
			MinBatterySOC:       20,
			GridChargeBatteries: false,
			GridExportSolar:     true,
			ManageTOUSchedules:  true,
		}

		decision, _, err := c.Plan(ctx, status, currentPrice, futurePrices, history, nil, settings, nil)
		require.NoError(t, err)
		assert.Equal(t, types.ActionReasonBatteryAtReserve, decision.Action.Reason)
		assert.True(t, decision.Action.RecentHomeUsageAbnormal)
		assert.Equal(t, "Battery is at reserve. Recent usage was well above normal. Home powered from solar/grid.", decision.Action.Description)
		assert.GreaterOrEqual(t, decision.Action.RecentHomeUsageKWH, 7.0)
		assert.Greater(t, decision.Action.Q3HomeUsageKWH, 0.0)
		assert.Greater(t, decision.Action.RecentHomeUsageKWH, decision.Action.Q3HomeUsageKWH)

		// Verify RecentHomeUsageKWH and Q3HomeUsageKWH are always included even when not at reserve
		statusNonReserve := status
		statusNonReserve.BatterySOC = 60.0
		decisionNonReserve, _, err := c.Plan(ctx, statusNonReserve, currentPrice, futurePrices, history, nil, settings, nil)
		require.NoError(t, err)
		assert.NotEqual(t, types.ActionReasonBatteryAtReserve, decisionNonReserve.Action.Reason)
		assert.True(t, decisionNonReserve.Action.RecentHomeUsageAbnormal)
		assert.GreaterOrEqual(t, decisionNonReserve.Action.RecentHomeUsageKWH, 7.0)
		assert.Greater(t, decisionNonReserve.Action.Q3HomeUsageKWH, 0.0)

		// Verify normal usage history yields RecentHomeUsageAbnormal == false and standard description
		historyNormal := history[:len(history)-2] // exclude recent spike hours
		historyNormal = append(historyNormal,
			types.EnergyStats{
				TSHourStart:  time.Date(2026, 9, 20, 18, 0, 0, 0, nyLoc),
				HomeKWH:      1.0,
				TimeLocation: "America/New_York",
			},
			types.EnergyStats{
				TSHourStart:  time.Date(2026, 9, 20, 19, 0, 0, 0, nyLoc),
				HomeKWH:      1.0,
				TimeLocation: "America/New_York",
			},
		)
		decisionNormal, _, err := c.Plan(ctx, status, currentPrice, futurePrices, historyNormal, nil, settings, nil)
		require.NoError(t, err)
		assert.Equal(t, types.ActionReasonBatteryAtReserve, decisionNormal.Action.Reason)
		assert.False(t, decisionNormal.Action.RecentHomeUsageAbnormal)
		assert.Equal(t, "Battery is at reserve. Home powered from solar/grid.", decisionNormal.Action.Description)
	})

	t.Run("BatteryRestingAtReserve_ToleranceSuppressesSpuriousDeficitCharge", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 10, 3, 18, 30, 0, 0, nyLoc)
		currentPrice := types.Price{
			TSStart:       now.Truncate(time.Hour),
			TSEnd:         now.Truncate(time.Hour).Add(time.Hour),
			DollarsPerKWH: 0.105,
		}
		var futurePrices []types.Price
		for h := 1; h < 24; h++ {
			tStep := now.Add(time.Duration(h) * time.Hour)
			futurePrices = append(futurePrices, types.Price{
				TSStart:       tStep,
				TSEnd:         tStep.Add(time.Hour),
				DollarsPerKWH: 0.105,
			})
		}

		// Battery is at 19.789% (resting just below 20% reserve due to normal BMS discretization/tare)
		status := types.SystemStatus{
			Timestamp:          now,
			TimeLocation:       "America/New_York",
			BatteryCapacityKWH: 15.0,
			BatterySOC:         19.789,
			HomeKW:             0.389,
			SolarKW:            0.167,
		}

		settings := types.Settings{
			MinBatterySOC:       20,
			GridChargeBatteries: true, // Grid charging allowed
			GridExportSolar:     true,
			ManageTOUSchedules:  true,
		}

		decision, _, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, nil)
		require.NoError(t, err)

		// Must NOT command BatteryModeChargeAny or DeficitCharge
		assert.NotEqual(t, types.BatteryModeChargeAny, decision.Action.BatteryMode)
		assert.NotEqual(t, types.ActionReasonDeficitChargeNow, decision.Action.Reason)
		assert.Equal(t, types.ActionReasonBatteryAtReserve, decision.Action.Reason)
		assert.Equal(t, "Battery is at reserve. Home powered from solar/grid.", decision.Action.Description)
	})

	t.Run("Franklin_FullBatteryMorningBeforePeak_DischargesLoadNotStandbyForSolarExport", func(t *testing.T) {
		t.Parallel()

		// At 6:01 AM EDT:
		// Battery is at 99.26% SOC (effectively 100% full).
		// Current 6:00 AM import rate is $0.10481/kWh, export rate is $0.024/kWh.
		// Upcoming 7:00 AM peak rate is $0.31443/kWh, export rate is $0.094/kWh.
		// Daytime solar will generate 25+ kWh (peaking at ~5-6 kW), more than enough to refill the battery.
		//
		// RateRudder must NOT hold the battery in Standby to "refill for $0.09/kWh export" while buying
		// $0.105/kWh grid power. The battery has plenty of energy to cover morning load before the 7 AM peak,
		// and solar will easily refill to 100% anyway.
		now := time.Date(2026, 10, 5, 6, 1, 0, 0, nyLoc)

		currentPrice := types.Price{
			TSStart:       time.Date(2026, 10, 5, 6, 0, 0, 0, nyLoc),
			TSEnd:         time.Date(2026, 10, 5, 7, 0, 0, 0, nyLoc),
			DollarsPerKWH: 0.10481,
		}

		var futurePrices []types.Price
		for h := 7; h < 30; h++ {
			day := 5
			hour := h
			if hour >= 24 {
				day = 6
				hour -= 24
			}
			rate := 0.10481
			exportRate := 0.024
			if hour >= 7 && hour < 11 {
				rate = 0.31443
				exportRate = 0.094
			} else if hour >= 11 && hour < 17 {
				rate = 0.15000
				exportRate = 0.094
			} else if hour >= 17 && hour < 20 {
				rate = 0.31443
				exportRate = 0.094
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
			Timestamp:          now,
			TimeLocation:       "America/New_York",
			BatteryCapacityKWH: 15.0,
			BatterySOC:         99.26,
			HomeKW:             0.45,
			SolarKW:            0.0,
		}

		settings := types.Settings{
			MinBatterySOC:       20,
			GridChargeBatteries: true,
			GridExportSolar:     true,
			ManageTOUSchedules:  true,
		}

		// Mock 7 days of solar history showing 25 kWh daytime solar
		var history []types.EnergyStats
		for d := 1; d <= 7; d++ {
			for h := range 24 {
				solar := 0.0
				if h >= 8 && h <= 16 {
					solar = 4.0 // ~36 kWh solar per day
				}
				history = append(history, types.EnergyStats{
					TSHourStart:  now.AddDate(0, 0, -d).Truncate(24 * time.Hour).Add(time.Duration(h) * time.Hour),
					HomeKWH:      0.45,
					SolarKWH:     solar,
					TimeLocation: "America/New_York",
				})
			}
		}

		decision, plan, err := c.Plan(ctx, status, currentPrice, futurePrices, history, nil, settings, nil)
		require.NoError(t, err)
		require.NotNil(t, plan)

		// Must discharge to cover load (BatteryModeLoad)
		assert.Equal(t, types.BatteryModeLoad, decision.Action.BatteryMode,
			"Must discharge battery to cover load at 6 AM; must not stand by and import grid at $0.10/kWh to export at $0.09/kWh")
		// Also verify that even when preceding action was Standby (e.g. overnight idle hold or upcoming export hold),
		// step-0 inertia does not trap the full battery in Standby while off-peak home load is present.
		lastActStandby := &types.Action{
			BatteryMode: types.BatteryModeStandby,
			Reason:      types.ActionReasonArbitrageHoldExport,
			Timestamp:   now.Add(-20 * time.Minute),
		}
		decWithStandby, _, err := c.Plan(ctx, status, currentPrice, futurePrices, history, nil, settings, lastActStandby)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeLoad, decWithStandby.Action.BatteryMode,
			"Preceding Standby must not block transitioning to BatteryModeLoad when battery is full and off-peak load is present")
	})

	t.Run("WeekendModerateSpread_ChargesAtSuperOffPeakAndDischargesDuringDaytimeOffPeak", func(t *testing.T) {
		t.Parallel()

		nyLoc, err := time.LoadLocation("America/New_York")
		require.NoError(t, err)

		// Friday evening 5:30 PM EDT:
		// - Friday 6:00 PM - 7:00 PM is weekday On-Peak ($0.3144/kWh)
		// - Friday 10:00 PM - Saturday 5:00 AM is Super Off-Peak ($0.05500/kWh)
		// - Saturday 5:00 AM - 10:00 PM is weekend Off-Peak ($0.10481/kWh, no weekend On-Peak)
		// Weekend spread ($0.10481 - $0.05500 = $0.04981) is profitable to pre-charge for,
		// but is below minPeakRateSpreadDollars ($0.10).
		friEvening := time.Date(2026, 10, 9, 17, 30, 0, 0, nyLoc)

		rateForHour := func(ts time.Time) float64 {
			h := ts.Hour()
			if h >= 22 || h < 5 {
				return 0.05500
			}
			if ts.Weekday() != time.Saturday && ts.Weekday() != time.Sunday && h == 18 {
				return 0.31440
			}
			return 0.10481
		}

		friHourStart := time.Date(2026, 10, 9, 17, 0, 0, 0, nyLoc)
		currentPrice := types.Price{
			TSStart:       friHourStart,
			TSEnd:         friHourStart.Add(time.Hour),
			DollarsPerKWH: rateForHour(friHourStart),
		}
		var futurePrices []types.Price
		for h := 1; h <= 48; h++ {
			ts := friHourStart.Add(time.Duration(h) * time.Hour)
			futurePrices = append(futurePrices, types.Price{
				TSStart:       ts,
				TSEnd:         ts.Add(time.Hour),
				DollarsPerKWH: rateForHour(ts),
			})
		}

		var history []types.EnergyStats
		for d := 1; d <= 7; d++ {
			for h := range 24 {
				solar := 0.0
				if h >= 9 && h <= 15 {
					solar = 1.0 // Modest 7 kWh/day solar vs ~38 kWh/day load (net deficit)
				}
				history = append(history, types.EnergyStats{
					TSHourStart:  friHourStart.AddDate(0, 0, -d).Truncate(24 * time.Hour).Add(time.Duration(h) * time.Hour),
					HomeKWH:      1.6,
					SolarKWH:     solar,
					TimeLocation: "America/New_York",
				})
			}
		}

		settings := types.Settings{
			MinBatterySOC:       20,
			OptimizationProfile: "conservative",
			GridChargeBatteries: true,
			GridExportSolar:     false,
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringCredits: true,
			},
			SolarNetMeteringCreditsValue: "none",
		}

		friStatus := types.SystemStatus{
			Timestamp:             friEvening,
			TimeLocation:          "America/New_York",
			BatteryCapacityKWH:    15.0,
			BatterySOC:            34.0,
			MaxBatteryChargeKW:    8.0,
			MaxBatteryDischargeKW: 10.0,
			HomeKW:                1.6,
		}

		_, friPlan, err := c.Plan(ctx, friStatus, currentPrice, futurePrices, history, nil, settings, nil)
		require.NoError(t, err)
		require.NotEmpty(t, friPlan.Periods)

		// Verify Friday night charges at $0.055 and Saturday morning (5:00 AM onwards) discharges in BatteryModeLoad
		// all the way down to the 20% physical reserve (not stopping at 30% despite Conservative's 10% ReserveBufferPercent).
		sawSuperOffPeakCharge := false
		minSatAfternoonSOC := 100.0
		satMorningTime := time.Date(2026, 10, 10, 5, 0, 0, 0, nyLoc)
		for _, p := range friPlan.Periods {
			if p.ImportDollars <= 0.056 && p.BatteryMode == types.BatteryModeChargeAny {
				sawSuperOffPeakCharge = true
			}
			if !p.TSStart.Before(satMorningTime) {
				if p.EndSOC < minSatAfternoonSOC {
					minSatAfternoonSOC = p.EndSOC
				}
				if p.StartSOC > 21.0 {
					assert.Equal(t, types.BatteryModeLoad, p.BatteryMode,
						"Saturday (%s) at $0.10481/kWh must discharge down to 20%% reserve, not stay stuck in Standby", p.TSStart.Format(time.RFC3339))
					assert.NotEqual(t, types.ActionReasonBatteryAtReserve, p.Reason,
						"Saturday (%s, StartSOC=%.1f%%) must not report batteryAtReserve while above 20%% reserve", p.TSStart.Format(time.RFC3339), p.StartSOC)
				}
			}
		}
		assert.True(t, sawSuperOffPeakCharge, "Must schedule grid charging during Friday night Super Off-Peak ($0.055/kWh)")
		assert.InDelta(t, 20.0, minSatAfternoonSOC, 0.5, "Saturday trajectory under Conservative must discharge down to the 20% physical reserve, not stop at 30%")

		// Also verify at 4:03 AM Saturday (57 minutes before the 5:00 AM rate increase) at 70.0% SOC
		// with lastAction = Standby (waitingToCharge): the planner must begin charging immediately at 4:03 AM
		// rather than procrastinating until 4:23 AM (the final 37 minutes before 5:00 AM).
		prePeakTime := time.Date(2026, 10, 10, 4, 3, 0, 0, nyLoc)
		prePeakStatus := friStatus
		prePeakStatus.Timestamp = prePeakTime
		prePeakStatus.BatterySOC = 70.0
		prePeakPrice := types.Price{
			TSStart:       time.Date(2026, 10, 10, 4, 0, 0, 0, nyLoc),
			TSEnd:         satMorningTime,
			DollarsPerKWH: 0.05500,
		}
		lastActWaiting := &types.Action{
			BatteryMode:  types.BatteryModeStandby,
			Reason:       types.ActionReasonWaitingToCharge,
			Timestamp:    prePeakTime.Add(-20 * time.Minute),
			CurrentPrice: &types.Price{DollarsPerKWH: 0.05500},
		}
		prePeakDec, _, err := c.Plan(ctx, prePeakStatus, prePeakPrice, futurePrices, history, nil, settings, lastActWaiting)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeChargeAny, prePeakDec.Action.BatteryMode,
			"At 4:03 AM (70.0%% SOC), planner must start charging immediately rather than waiting until 4:23 AM")
		assert.Equal(t, 100, prePeakDec.Action.ChargeToSOC)

		// Also verify step-0 execution at 5:00 AM Saturday when entering from overnight Standby at 100% SOC
		satStatus := friStatus
		satStatus.Timestamp = satMorningTime
		satStatus.BatterySOC = 100.0
		satPrice := types.Price{
			TSStart:       satMorningTime,
			TSEnd:         satMorningTime.Add(time.Hour),
			DollarsPerKWH: 0.10481,
		}
		lastActStandby := &types.Action{
			BatteryMode:  types.BatteryModeStandby,
			Reason:       types.ActionReasonDeficitSaveForPeak,
			Timestamp:    satMorningTime.Add(-20 * time.Minute),
			CurrentPrice: &types.Price{DollarsPerKWH: 0.05500},
		}
		satDec, _, err := c.Plan(ctx, satStatus, satPrice, futurePrices, history, nil, settings, lastActStandby)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeLoad, satDec.Action.BatteryMode,
			"At 5:00 AM Saturday, battery must transition out of overnight Standby into BatteryModeLoad")
		assert.NotEqual(t, types.ActionReasonDischargeAtPeak, satDec.Action.Reason,
			"Weekend Off-Peak ($0.10481/kWh) should not be mislabeled as DischargeAtPeak")
	})

	t.Run("AfternoonOnPeak_DischargesRatherThanHoldingInStandbyForNextDayDirectSolarExport", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		c := NewController()

		nyLoc, err := time.LoadLocation("America/New_York")
		require.NoError(t, err)

		// 2-tier TOU tariff:
		// - Off-Peak (20:00 - 12:00): $0.20754/kWh import, $0.20254/kWh export
		// - On-Peak  (12:00 - 20:00): $0.29982/kWh import, $0.29482/kWh export
		// At 3:03 PM during On-Peak with 39.1% SOC on a 30 kWh battery (30% MinBatterySOC, MinBatteryExportDiff=$0.10),
		// holding 39.1% SOC in Standby during today's On-Peak (importing at $0.29982/kWh) would allow tomorrow's mild
		// morning solar to reach ~44.6% SOC by noon and unlock DirectSolarExport during tomorrow's On-Peak ($0.29482/kWh).
		// Without in-horizon time discounting or peak Standby pruning, that ~1% Day-2 round-trip efficiency edge beat
		// immediate Day-1 On-Peak self-consumption by ~$0.008. The planner must instead discharge immediately during
		// today's On-Peak and only enter Standby once Off-Peak begins at 8:00 PM.
		priceForHour := func(ts time.Time) types.Price {
			h := ts.In(nyLoc).Hour()
			imp := 0.20754
			periodName := "Off-Peak"
			if h >= 12 && h < 20 {
				imp = 0.29982
				periodName = "On-Peak"
			}
			return types.Price{
				TSStart:                           ts,
				TSEnd:                             ts.Add(time.Hour),
				DollarsPerKWH:                     imp,
				GenerationAdjustmentDollarsPerKWH: -0.005,
				PeriodName:                        periodName,
			}
		}

		t1503 := time.Date(2026, 11, 16, 15, 3, 0, 0, nyLoc)
		t1500 := time.Date(2026, 11, 16, 15, 0, 0, 0, nyLoc)
		var futurePrices []types.Price
		for i := 1; i <= 48; i++ {
			futurePrices = append(futurePrices, priceForHour(t1500.Add(time.Duration(i)*time.Hour)))
		}

		hourlyLoad := [24]float64{
			0.66, 0.63, 0.39, 0.30, 0.36, 0.51,
			0.75, 0.84, 0.93, 0.81, 0.66, 0.60,
			0.60, 0.57, 0.51, 0.42, 0.54, 0.72,
			0.60, 0.54, 0.42, 0.51, 0.69, 0.69,
		}
		hourlySolar := [24]float64{
			0.00, 0.00, 0.00, 0.00, 0.00, 0.00,
			0.00, 0.27, 0.81, 1.14, 1.08, 1.59,
			1.38, 0.81, 0.45, 0.21, 0.00, 0.00,
			0.00, 0.00, 0.00, 0.00, 0.00, 0.00,
		}
		var history []types.EnergyStats
		for d := 1; d <= 7; d++ {
			dayStart := time.Date(t1503.Year(), t1503.Month(), t1503.Day(), 0, 0, 0, 0, nyLoc).AddDate(0, 0, -d)
			for h := range 24 {
				history = append(history, types.EnergyStats{
					TSHourStart:  dayStart.Add(time.Duration(h) * time.Hour),
					HomeKWH:      hourlyLoad[h],
					SolarKWH:     hourlySolar[h],
					TimeLocation: "America/New_York",
				})
			}
		}

		settings := types.Settings{
			OptimizationProfile:                     "balanced",
			MinBatterySOC:                           30.0,
			GridChargeBatteries:                     true,
			GridExportSolar:                         true,
			GridExportBatteries:                     true,
			ManageTOUSchedules:                      true,
			MinBatteryExportDifferenceDollarsPerKWH: 0.10,
			MinBatterySOCPeriods: []types.MinBatterySOCPeriod{
				{UtilityPeriodName: "On-Peak", MinBatterySOC: 30},
				{UtilityPeriodName: "Off-Peak", MinBatterySOC: 30},
			},
		}
		status := types.SystemStatus{
			Timestamp:             t1503,
			TimeLocation:          "America/New_York",
			BatteryCapacityKWH:    30.0,
			BatterySOC:            40.0,
			BatteryAboveMinSOC:    true,
			MaxBatteryChargeKW:    16.0,
			MaxBatteryDischargeKW: 20.0,
			HomeKW:                0.37,
			SolarKW:               0.21,
		}

		dec, plan, err := c.Plan(ctx, status, priceForHour(t1500), futurePrices, history, nil, settings, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeLoad, dec.Action.BatteryMode,
			"At 3:03 PM during On-Peak ($0.29982/kWh), battery must discharge rather than holding in Standby for tomorrow's equal-price On-Peak")
		assert.NotEqual(t, types.ActionReasonArbitrageHoldExport, dec.Action.Reason)

		t2000 := time.Date(2026, 11, 16, 20, 0, 0, 0, nyLoc)
		sawOffPeakStandby := false
		for _, p := range plan.Periods {
			if p.TSEnd.Before(t2000) || p.TSEnd.Equal(t2000) {
				assert.Equal(t, types.BatteryModeLoad, p.BatteryMode,
					"All remaining Day-1 On-Peak intervals (%s) must stay in BatteryModeLoad", p.TSStart.In(nyLoc).Format("15:04"))
			} else if p.TSStart.Equal(t2000) {
				sawOffPeakStandby = true
				assert.Equal(t, types.BatteryModeStandby, p.BatteryMode,
					"At 8:00 PM Off-Peak ($0.20754/kWh), battery must hold remaining SOC in Standby for tomorrow's On-Peak")
			}
		}
		assert.True(t, sawOffPeakStandby)

		// Also verify Finding 1's counterexample at 4:20 PM (SOC = 35.5%) with stronger Day-2 solar (2.5 kWh at 13:00),
		// where Eversource CT Rate 7's $0.09228/kWh spread (< $0.10 minPeakRateSpreadDollars) leaves isHighestPrice == false
		// and Day-2 DirectSolarExport would otherwise beat a 2% horizon discount by ~$0.037. General dominance pruning in
		// isBlockActionAllowed still eliminates Day-1 On-Peak Standby deterministically.
		t1620 := time.Date(2026, 11, 16, 16, 20, 0, 0, nyLoc)
		t1600Curr := time.Date(2026, 11, 16, 16, 0, 0, 0, nyLoc)
		var future1620 []types.Price
		for i := 1; i <= 30; i++ {
			future1620 = append(future1620, priceForHour(t1600Curr.Add(time.Duration(i)*time.Hour)))
		}
		var historyStrongerDay2Solar []types.EnergyStats
		for _, h := range history {
			if h.TSHourStart.In(nyLoc).Hour() == 13 {
				h.SolarKWH = 2.50
			}
			historyStrongerDay2Solar = append(historyStrongerDay2Solar, h)
		}
		status1620 := status
		status1620.Timestamp = t1620
		status1620.BatterySOC = 35.5
		dec1620, _, err := c.Plan(ctx, status1620, priceForHour(t1600Curr), future1620, historyStrongerDay2Solar, nil, settings, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeLoad, dec1620.Action.BatteryMode,
			"At 4:20 PM On-Peak ($0.29982/kWh, <$0.10 TOU spread), battery must still discharge rather than entering Standby for stronger Day-2 solar export")

		// Also verify that even when a higher critical-peak price ($0.45/kWh) exists late on Day 2
		// (satisfying maxImportRate > block.minImportRate so Standby is permitted as a candidate in isBlockActionAllowed),
		// smooth post-16h horizon discounting still chooses BatteryModeLoad today when battery energy only spans
		// equal-price $0.29982/kWh windows before a zero-load late spike.
		futureWithZeroLoadSpike := make([]types.Price, len(futurePrices))
		copy(futureWithZeroLoadSpike, futurePrices)
		// Hour +29 (20:00-21:00 on Day 2) set to $0.45/kWh; make hour 20 load negligible so the spike adds no demand.
		var historyZero20 []types.EnergyStats
		for _, h := range history {
			if h.TSHourStart.In(nyLoc).Hour() == 20 {
				h.HomeKWH = 0.01
			}
			historyZero20 = append(historyZero20, h)
		}
		futureWithZeroLoadSpike[28].DollarsPerKWH = 0.45
		decBelowCeiling, _, err := c.Plan(ctx, status, priceForHour(t1500), futureWithZeroLoadSpike, historyZero20, nil, settings, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeLoad, decBelowCeiling.Action.BatteryMode,
			"Even when a higher late-horizon rate permits Standby as a candidate, post-16h time discounting must prefer immediate discharge over holding for tomorrow's equal-price DirectSolarExport")
	})

	t.Run("PeakStandbyEdgeCases_HoldsWhenVPPSlightlyHigherPriceExportSpikeOrMinSOCStepUpAhead", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		c := NewController()

		nyLoc, err := time.LoadLocation("America/New_York")
		require.NoError(t, err)

		buildFlatLoadHistory := func(ref time.Time, hourlyLoadKWH float64) []types.EnergyStats {
			var hist []types.EnergyStats
			for d := 1; d <= 7; d++ {
				dayStart := time.Date(ref.Year(), ref.Month(), ref.Day(), 0, 0, 0, 0, nyLoc).AddDate(0, 0, -d)
				for h := range 24 {
					hist = append(hist, types.EnergyStats{
						TSHourStart:  dayStart.Add(time.Duration(h) * time.Hour),
						HomeKWH:      hourlyLoadKWH,
						TimeLocation: "America/New_York",
					})
				}
			}
			return hist
		}

		// Edge Case 1: Upcoming VPP event later during Peak.
		// At 2:00 PM during On-Peak ($0.30/kWh) with 45% SOC on a 13.5 kWh battery (20% minSOC, GridChargeBatteries=false)
		// and a $2.00/kWh VPP event from 6:00 PM - 8:00 PM, Standby must be allowed and chosen at 2:00 PM so battery
		// energy is preserved for the VPP event rather than draining on $0.30/kWh home load.
		t1400 := time.Date(2026, 11, 15, 14, 0, 0, 0, nyLoc)
		var vppFuture []types.Price
		for i := 1; i <= 24; i++ {
			ts := t1400.Add(time.Duration(i) * time.Hour)
			imp := 0.12
			if ts.Hour() >= 12 && ts.Hour() < 20 {
				imp = 0.30
			}
			vppFuture = append(vppFuture, types.Price{
				TSStart:       ts,
				TSEnd:         ts.Add(time.Hour),
				DollarsPerKWH: imp,
			})
		}
		vppSettings := types.Settings{
			OptimizationProfile: "balanced",
			MinBatterySOC:       20.0,
			GridChargeBatteries: false,
			GridExportBatteries: true,
			ManageTOUSchedules:  true,
		}
		vppStatus := types.SystemStatus{
			Timestamp:             t1400,
			TimeLocation:          "America/New_York",
			BatteryCapacityKWH:    13.5,
			BatterySOC:            45.0,
			BatteryAboveMinSOC:    true,
			MaxBatteryChargeKW:    5.0,
			MaxBatteryDischargeKW: 5.0,
			HomeKW:                1.5,
			VPPEvents: []types.VPPEvent{
				{
					Description:   "Peak VPP Event",
					TSStart:       time.Date(2026, 11, 15, 18, 0, 0, 0, nyLoc),
					TSEnd:         time.Date(2026, 11, 15, 20, 0, 0, 0, nyLoc),
					VPPSoc:        10.0,
					DollarsPerKWH: 2.00,
				},
			},
		}
		decVPP, _, err := c.Plan(ctx, vppStatus, types.Price{TSStart: t1400, TSEnd: t1400.Add(time.Hour), DollarsPerKWH: 0.30}, vppFuture, buildFlatLoadHistory(t1400, 1.5), nil, vppSettings, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeStandby, decVPP.Action.BatteryMode,
			"During Peak ($0.30/kWh), planner must hold in Standby when an upcoming $2.00/kWh VPP event needs the battery")

		// Edge Case 2: Upcoming slightly higher price ($0.305/kWh vs $0.285/kWh, both within the $0.03 isHighestPrice band).
		// With scarce battery (30% SOC, 20% minSOC -> 1.35 kWh usable, GridChargeBatteries=false) and 2.0 kW load,
		// the planner must hold in Standby during the $0.285/kWh hour to discharge during the $0.305/kWh hours.
		t1600 := time.Date(2026, 11, 15, 16, 0, 0, 0, nyLoc)
		var subPeakFuture []types.Price
		for i := 1; i <= 24; i++ {
			ts := t1600.Add(time.Duration(i) * time.Hour)
			imp := 0.08
			if i == 1 || i == 2 { // 17:00-19:00
				imp = 0.305
			}
			subPeakFuture = append(subPeakFuture, types.Price{
				TSStart:       ts,
				TSEnd:         ts.Add(time.Hour),
				DollarsPerKWH: imp,
			})
		}
		scarceStatus := types.SystemStatus{
			Timestamp:             t1600,
			TimeLocation:          "America/New_York",
			BatteryCapacityKWH:    13.5,
			BatterySOC:            30.0,
			BatteryAboveMinSOC:    true,
			MaxBatteryChargeKW:    5.0,
			MaxBatteryDischargeKW: 5.0,
			HomeKW:                2.0,
		}
		noChargeSettings := types.Settings{
			OptimizationProfile: "balanced",
			MinBatterySOC:       20.0,
			GridChargeBatteries: false,
		}
		decSubPeak, _, err := c.Plan(ctx, scarceStatus, types.Price{TSStart: t1600, TSEnd: t1600.Add(time.Hour), DollarsPerKWH: 0.285}, subPeakFuture, buildFlatLoadHistory(t1600, 2.0), nil, noChargeSettings, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeStandby, decSubPeak.Action.BatteryMode,
			"Planner must allow and choose Standby at $0.285/kWh when a slightly higher $0.305/kWh peak hour immediately follows")

		// Edge Case 3: Upcoming lucrative wholesale export spike ($0.65/kWh) while import sits at Peak ceiling ($0.30/kWh).
		var exportSpikeFuture []types.Price
		for i := 1; i <= 24; i++ {
			ts := t1600.Add(time.Duration(i) * time.Hour)
			imp := 0.10
			exp := 0.05
			if i <= 3 { // 17:00-20:00 peak import $0.30/kWh
				imp = 0.30
				exp = 0.10
			}
			if i == 2 { // 18:00-19:00 export spike $0.65/kWh
				exp = 0.65
			}
			exportSpikeFuture = append(exportSpikeFuture, types.Price{
				TSStart:                       ts,
				TSEnd:                         ts.Add(time.Hour),
				DollarsPerKWH:                 imp,
				SeparateGenerationCredit:      true,
				GenerationCreditDollarsPerKWH: exp,
			})
		}
		exportSettings := types.Settings{
			OptimizationProfile: "balanced",
			MinBatterySOC:       20.0,
			GridChargeBatteries: false,
			GridExportBatteries: true,
			GridExportSolar:     true,
			ManageTOUSchedules:  true,
		}
		exportStatus := scarceStatus
		exportStatus.BatterySOC = 35.0
		currPeakNoSpike := types.Price{
			TSStart:                       t1600,
			TSEnd:                         t1600.Add(time.Hour),
			DollarsPerKWH:                 0.30,
			SeparateGenerationCredit:      true,
			GenerationCreditDollarsPerKWH: 0.10,
		}
		decExportSpike, _, err := c.Plan(ctx, exportStatus, currPeakNoSpike, exportSpikeFuture, buildFlatLoadHistory(t1600, 1.5), nil, exportSettings, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeStandby, decExportSpike.Action.BatteryMode,
			"Planner must hold in Standby during $0.30/kWh Peak when a $0.65/kWh battery export spike follows")

		// Edge Case 4: Upcoming higher minSOC reserve step-up immediately after Peak.
		// At 7:00 PM during Peak ($0.30/kWh, minSOC=20%) with 48% SOC, when 8:00 PM steps minSOC up to 50% at $0.26/kWh
		// (where discharging below 48% at $0.30/kWh and immediately grid-recharging at $0.26/kWh + $0.02 wear at 90% RTE loses money),
		// Standby must be allowed and chosen at 7:00 PM.
		t1900 := time.Date(2026, 11, 15, 19, 0, 0, 0, nyLoc)
		var stepUpFuture []types.Price
		for i := 1; i <= 24; i++ {
			ts := t1900.Add(time.Duration(i) * time.Hour)
			imp := 0.26
			periodName := "Shoulder"
			if ts.Hour() >= 0 && ts.Hour() < 12 {
				imp = 0.10
				periodName = "Off-Peak"
			} else if ts.Hour() >= 12 && ts.Hour() < 20 {
				imp = 0.30
				periodName = "On-Peak"
			}
			stepUpFuture = append(stepUpFuture, types.Price{
				TSStart:       ts,
				TSEnd:         ts.Add(time.Hour),
				DollarsPerKWH: imp,
				PeriodName:    periodName,
			})
		}
		stepUpSettings := types.Settings{
			OptimizationProfile: "balanced",
			MinBatterySOC:       20.0,
			GridChargeBatteries: true,
			MinBatterySOCPeriods: []types.MinBatterySOCPeriod{
				{UtilityPeriodName: "On-Peak", MinBatterySOC: 20},
				{UtilityPeriodName: "Shoulder", MinBatterySOC: 50},
				{UtilityPeriodName: "Off-Peak", MinBatterySOC: 20},
			},
		}
		stepUpStatus := scarceStatus
		stepUpStatus.Timestamp = t1900
		stepUpStatus.BatterySOC = 48.0
		curr1900 := types.Price{TSStart: t1900, TSEnd: t1900.Add(time.Hour), DollarsPerKWH: 0.30, PeriodName: "On-Peak"}
		decStepUp, _, err := c.Plan(ctx, stepUpStatus, curr1900, stepUpFuture, buildFlatLoadHistory(t1900, 2.0), nil, stepUpSettings, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeStandby, decStepUp.Action.BatteryMode,
			"Planner must hold 48%% SOC in Standby at $0.30/kWh On-Peak rather than draining further before an 8:00 PM 50%% minSOC step-up at $0.26/kWh")

		// Edge Case 5: Day-2 VPP event beyond 26h (now + 27h..29h) inside an extended 30h horizon.
		// At 3:00 PM Day 1 during On-Peak ($0.35/kWh) with GridChargeBatteries=false, cloudy Day 2 (0 solar),
		// and a $2.00/kWh VPP event at 6:00 PM - 8:00 PM Day 2 (now + 27h..29h), extractVPPAnchors must retain
		// the Day-2 VPP anchor so Standby is permitted and chosen during Day-1 On-Peak.
		t1500Day1 := time.Date(2026, 11, 15, 15, 0, 0, 0, nyLoc)
		var day2VPPFuture []types.Price
		for i := 1; i <= 30; i++ {
			ts := t1500Day1.Add(time.Duration(i) * time.Hour)
			imp := 0.10
			if ts.Hour() >= 12 && ts.Hour() < 20 {
				imp = 0.35
			}
			day2VPPFuture = append(day2VPPFuture, types.Price{
				TSStart:       ts,
				TSEnd:         ts.Add(time.Hour),
				DollarsPerKWH: imp,
			})
		}
		day2VPPStatus := vppStatus
		day2VPPStatus.Timestamp = t1500Day1
		day2VPPStatus.BatterySOC = 55.0
		day2VPPStatus.VPPEvents = []types.VPPEvent{
			{
				Description:   "Next-Day Evening VPP Event",
				TSStart:       time.Date(2026, 11, 16, 18, 0, 0, 0, nyLoc),
				TSEnd:         time.Date(2026, 11, 16, 20, 0, 0, 0, nyLoc),
				VPPSoc:        10.0,
				DollarsPerKWH: 2.00,
			},
		}
		decDay2VPP, _, err := c.Plan(ctx, day2VPPStatus, types.Price{TSStart: t1500Day1, TSEnd: t1500Day1.Add(time.Hour), DollarsPerKWH: 0.35}, day2VPPFuture, buildFlatLoadHistory(t1500Day1, 1.5), nil, vppSettings, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeStandby, decDay2VPP.Action.BatteryMode,
			"Planner must hold in Standby during Day-1 $0.35/kWh On-Peak when a $2.00/kWh Day-2 VPP event (now + 27h) needs unrefillable battery energy")

		// Edge Case 6: Dynamic-pricing pre-charge within 16h does not procrastinate into a costlier hour.
		// At 00:00 ($0.300/kWh) with 01:00-14:00 at $0.340/kWh, 14:00-15:00 (t=14h) at $0.304/kWh, and 15:00-19:00 Peak at $0.580/kWh,
		// keeping [0, 16h] undiscounted ensures the planner charges immediately at 00:00 ($0.300/kWh) rather than waiting to pay $0.304/kWh at 14:00.
		t0000 := time.Date(2026, 11, 16, 0, 0, 0, 0, nyLoc)
		var dynPreChargeFuture []types.Price
		for i := 1; i <= 24; i++ {
			ts := t0000.Add(time.Duration(i) * time.Hour)
			imp := 0.340
			switch {
			case i == 14:
				imp = 0.304
			case i >= 15 && i < 19:
				imp = 0.580
			case i >= 19:
				imp = 0.340
			}
			dynPreChargeFuture = append(dynPreChargeFuture, types.Price{
				TSStart:       ts,
				TSEnd:         ts.Add(time.Hour),
				DollarsPerKWH: imp,
			})
		}
		var dynHistory []types.EnergyStats
		for d := 1; d <= 7; d++ {
			dayStart := time.Date(t0000.Year(), t0000.Month(), t0000.Day(), 0, 0, 0, 0, nyLoc).AddDate(0, 0, -d)
			for h := range 24 {
				load := 0.2
				if h >= 15 && h < 19 {
					load = 1.1 // ~4.4 kWh total peak load, requiring ~1 hour of 5 kW pre-charging
				}
				dynHistory = append(dynHistory, types.EnergyStats{
					TSHourStart:  dayStart.Add(time.Duration(h) * time.Hour),
					HomeKWH:      load,
					TimeLocation: "America/New_York",
				})
			}
		}
		dynStatus := types.SystemStatus{
			Timestamp:             t0000,
			TimeLocation:          "America/New_York",
			BatteryCapacityKWH:    13.5,
			BatterySOC:            20.0,
			BatteryAboveMinSOC:    false,
			MaxBatteryChargeKW:    5.0,
			MaxBatteryDischargeKW: 5.0,
			HomeKW:                0.2,
		}
		dynSettings := types.Settings{
			OptimizationProfile: "balanced",
			MinBatterySOC:       20.0,
			GridChargeBatteries: true,
		}
		decDyn, _, err := c.Plan(ctx, dynStatus, types.Price{TSStart: t0000, TSEnd: t0000.Add(time.Hour), DollarsPerKWH: 0.300}, dynPreChargeFuture, dynHistory, nil, dynSettings, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeChargeAny, decDyn.Action.BatteryMode,
			"Planner must pre-charge immediately at 00:00 ($0.300/kWh) rather than procrastinating into a costlier $0.304/kWh hour at t=14h")
	})

	t.Run("SeparateBatteryExport_SolarExportsButBatteryDoesNotDump", func(t *testing.T) {
		t.Parallel()
		ctLoc, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)
		tStart := time.Date(2026, 10, 15, 13, 0, 0, 0, ctLoc)

		mkPrice := func(ts time.Time) types.Price {
			h := ts.Hour()
			imp := 0.10
			exp := 0.08
			if h >= 13 && h < 17 {
				imp = 0.25
				exp = 0.38 // High solar export rate, but battery export pays $0.00
			}
			return types.Price{
				TSStart:                              ts,
				TSEnd:                                ts.Add(time.Hour),
				DollarsPerKWH:                        imp,
				GenerationCreditDollarsPerKWH:        exp,
				SeparateGenerationCredit:             true,
				BatteryGenerationCreditDollarsPerKWH: 0.00,
				SeparateBatteryGenerationCredit:      true,
			}
		}
		currP := mkPrice(tStart)
		var futP []types.Price
		for h := 1; h <= 30; h++ {
			futP = append(futP, mkPrice(tStart.Add(time.Duration(h)*time.Hour)))
		}
		var hist []types.EnergyStats
		for d := 1; d <= 5; d++ {
			day := time.Date(tStart.Year(), tStart.Month(), tStart.Day(), 0, 0, 0, 0, ctLoc).AddDate(0, 0, -d)
			for h := range 24 {
				sol := 0.0
				if h >= 9 && h < 17 {
					sol = 4.0
				}
				hist = append(hist, types.EnergyStats{
					TSHourStart:  day.Add(time.Duration(h) * time.Hour),
					HomeKWH:      0.8,
					SolarKWH:     sol,
					TimeLocation: "America/Chicago",
				})
			}
		}
		st := types.SystemStatus{
			Timestamp:             tStart,
			TimeLocation:          "America/Chicago",
			BatteryCapacityKWH:    13.5,
			BatterySOC:            85.0,
			BatteryAboveMinSOC:    true,
			MaxBatteryChargeKW:    5.0,
			MaxBatteryDischargeKW: 5.0,
			HomeKW:                0.8,
			SolarKW:               4.0,
		}
		cfg := types.Settings{
			OptimizationProfile: "balanced",
			MinBatterySOC:       20.0,
			GridChargeBatteries: true,
			GridExportSolar:     true,
			GridExportBatteries: true,
			ManageTOUSchedules:  true,
		}
		dec, plan, err := c.Plan(ctx, st, currP, futP, hist, nil, cfg, nil)
		require.NoError(t, err)
		assert.Equal(t, types.SolarModeExport, dec.Action.SolarMode, "Sunny $0.38 solar export block should use DirectSolarExport")
		for _, pp := range plan.Periods {
			assert.NotEqual(t, types.BatteryModeExport, pp.BatteryMode, "BatteryModeExport must never be scheduled when batteryExportRate is $0.00")
		}
	})

	t.Run("BuyAllSellAll_FlatRate_HoldsFullBatteryInStandby", func(t *testing.T) {
		t.Parallel()
		ctLoc, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)

		var hist []types.EnergyStats
		baseDay := time.Date(2026, 10, 15, 0, 0, 0, 0, ctLoc)
		for d := 1; d <= 5; d++ {
			day := baseDay.AddDate(0, 0, -d)
			for h := range 24 {
				sol := 0.0
				if h >= 9 && h < 17 {
					sol = 3.5
				}
				hist = append(hist, types.EnergyStats{
					TSHourStart:  day.Add(time.Duration(h) * time.Hour),
					HomeKWH:      0.9,
					SolarKWH:     sol,
					TimeLocation: "America/Chicago",
				})
			}
		}
		cfg := types.Settings{
			OptimizationProfile: "balanced",
			MinBatterySOC:       20.0,
			GridChargeBatteries: true,
			GridExportSolar:     true,
			GridExportBatteries: true,
			ManageTOUSchedules:  true,
		}
		mkFlatVoS := func(ts time.Time) types.Price {
			return types.Price{
				TSStart:                              ts,
				TSEnd:                                ts.Add(time.Hour),
				DollarsPerKWH:                        0.11680,
				GenerationCreditDollarsPerKWH:        0.1289,
				SeparateGenerationCredit:             true,
				BatteryGenerationCreditDollarsPerKWH: 0.00,
				SeparateBatteryGenerationCredit:      true,
				BuyAllSellAll:                        true,
			}
		}

		// Check 100%, 50%, and 35% initial SOC (35% exercises low-SOC terminal valuation before postHorizonSlices)
		// across morning (06:00), midday (12:00), sunset (18:00), and midnight (00:00): across all 24 hours of the plan,
		// the battery must never discharge below its starting SOC on a flat BuyAllSellAll solar tariff (no Pass 2 Standby
		// shedding and no end-of-horizon terminal-valuation drain).
		for _, initSOC := range []float64{100.0, 50.0, 35.0} {
			for _, startHour := range []int{0, 6, 12, 18} {
				tNow := baseDay.Add(time.Duration(startHour) * time.Hour)
				currP := mkFlatVoS(tNow)
				var futP []types.Price
				for h := 1; h <= 30; h++ {
					futP = append(futP, mkFlatVoS(tNow.Add(time.Duration(h)*time.Hour)))
				}
				solNow := 0.0
				if startHour >= 9 && startHour < 17 {
					solNow = 3.5
				}
				st := types.SystemStatus{
					Timestamp:             tNow,
					TimeLocation:          "America/Chicago",
					BatteryCapacityKWH:    13.5,
					BatterySOC:            initSOC,
					BatteryAboveMinSOC:    true,
					MaxBatteryChargeKW:    5.0,
					MaxBatteryDischargeKW: 5.0,
					HomeKW:                0.9,
					SolarKW:               solNow,
				}
				dec, plan, err := c.Plan(ctx, st, currP, futP, hist, nil, cfg, nil)
				require.NoError(t, err)
				if solNow == 0 {
					assert.Equal(t, types.BatteryModeStandby, dec.Action.BatteryMode,
						"At dark startHour=%d initSOC=%.0f on flat BuyAllSellAll tariff, battery must hold in Standby", startHour, initSOC)
					assert.Equal(t, types.ActionReasonHoldSimilarPrice, dec.Action.Reason,
						"Flat BuyAllSellAll Standby should report ActionReasonHoldSimilarPrice rather than DeficitSaveForPeak")
				}
				for idx, pp := range plan.Periods {
					assert.GreaterOrEqual(t, pp.EndSOC, initSOC-0.5,
						"At startHour=%d initSOC=%.0f period=%d on flat BuyAllSellAll tariff, battery should never discharge", startHour, initSOC, idx)
					assert.NotEqual(t, types.BatteryModeExport, pp.BatteryMode)
					assert.NotEqual(t, types.SolarModeExport, pp.SolarMode)
				}
			}
		}

		// Battery-only home (0 solar in history and live status) on flat BuyAllSellAll tariff:
		// With no solar recharge to avoid, Standby is pruned and BatteryModeLoad self-consumption is used normally.
		var noSolarHist []types.EnergyStats
		for d := 1; d <= 5; d++ {
			day := baseDay.AddDate(0, 0, -d)
			for h := range 24 {
				noSolarHist = append(noSolarHist, types.EnergyStats{
					TSHourStart:  day.Add(time.Duration(h) * time.Hour),
					HomeKWH:      0.9,
					SolarKWH:     0.0,
					TimeLocation: "America/Chicago",
				})
			}
		}
		tDusk := baseDay.Add(18 * time.Hour)
		var futNoSol []types.Price
		for h := 1; h <= 30; h++ {
			futNoSol = append(futNoSol, mkFlatVoS(tDusk.Add(time.Duration(h)*time.Hour)))
		}
		decNoSol, _, err := c.Plan(ctx, types.SystemStatus{
			Timestamp:             tDusk,
			TimeLocation:          "America/Chicago",
			BatteryCapacityKWH:    13.5,
			BatterySOC:            80.0,
			BatteryAboveMinSOC:    true,
			MaxBatteryChargeKW:    5.0,
			MaxBatteryDischargeKW: 5.0,
			HomeKW:                0.9,
			SolarKW:               0.0,
		}, mkFlatVoS(tDusk), futNoSol, noSolarHist, nil, cfg, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeLoad, decNoSol.Action.BatteryMode,
			"Battery-only home without solar on flat BuyAllSellAll tariff should not be locked in Standby")
	})

	t.Run("BuyAllSellAll_TOU_PreservesBatteryForOnPeakOnly", func(t *testing.T) {
		t.Parallel()
		ctLoc, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)
		// Start Wednesday 22:00 CT (Off-Peak $0.10311) with 65% SOC remaining
		tNow := time.Date(2026, 10, 14, 22, 0, 0, 0, ctLoc)

		mkTOUVoS := func(ts time.Time) types.Price {
			h := ts.Hour()
			wd := ts.Weekday() >= time.Monday && ts.Weekday() <= time.Friday
			imp := 0.10311 // Off-Peak
			if wd {
				if h >= 15 && h < 18 {
					imp = 0.15788 // On-Peak
				} else if (h >= 7 && h < 15) || (h >= 18 && h < 22) {
					imp = 0.11680 // Mid-Peak
				}
			}
			return types.Price{
				TSStart:                              ts,
				TSEnd:                                ts.Add(time.Hour),
				DollarsPerKWH:                        imp,
				GenerationCreditDollarsPerKWH:        0.1289,
				SeparateGenerationCredit:             true,
				BatteryGenerationCreditDollarsPerKWH: 0.00,
				SeparateBatteryGenerationCredit:      true,
				BuyAllSellAll:                        true,
			}
		}
		currP := mkTOUVoS(tNow)
		var futP []types.Price
		for h := 1; h <= 30; h++ {
			futP = append(futP, mkTOUVoS(tNow.Add(time.Duration(h)*time.Hour)))
		}
		var hist []types.EnergyStats
		for d := 1; d <= 5; d++ {
			day := time.Date(tNow.Year(), tNow.Month(), tNow.Day(), 0, 0, 0, 0, ctLoc).AddDate(0, 0, -d)
			for h := range 24 {
				sol := 0.0
				if h >= 9 && h < 17 {
					sol = 3.0
				}
				load := 1.0
				if h >= 15 && h < 18 {
					load = 2.5
				}
				hist = append(hist, types.EnergyStats{
					TSHourStart:  day.Add(time.Duration(h) * time.Hour),
					HomeKWH:      load,
					SolarKWH:     sol,
					TimeLocation: "America/Chicago",
				})
			}
		}
		st := types.SystemStatus{
			Timestamp:             tNow,
			TimeLocation:          "America/Chicago",
			BatteryCapacityKWH:    13.5,
			BatterySOC:            65.0,
			BatteryAboveMinSOC:    true,
			MaxBatteryChargeKW:    5.0,
			MaxBatteryDischargeKW: 5.0,
			HomeKW:                1.0,
			SolarKW:               0.0,
		}
		cfg := types.Settings{
			OptimizationProfile: "balanced",
			MinBatterySOC:       20.0,
			GridChargeBatteries: true,
			GridExportSolar:     true,
			GridExportBatteries: true,
			ManageTOUSchedules:  true,
		}
		dec, plan, err := c.Plan(ctx, st, currP, futP, hist, nil, cfg, nil)
		require.NoError(t, err)
		assert.NotEqual(t, types.BatteryModeLoad, dec.Action.BatteryMode,
			"At 22:00 Off-Peak ($0.10311), battery should not discharge stored energy that would have to be refilled at Mid-Peak ($0.11680) solar")
		sawOnPeakLoad := false
		for _, pp := range plan.Periods {
			assert.NotEqual(t, types.BatteryModeExport, pp.BatteryMode)
			if pp.TSStart.In(ctLoc).Hour() >= 15 && pp.TSStart.In(ctLoc).Hour() < 18 && pp.BatteryMode == types.BatteryModeLoad {
				sawOnPeakLoad = true
			}
		}
		assert.True(t, sawOnPeakLoad, "Battery should discharge to cover home load during On-Peak 15:00-18:00 ($0.15788)")
	})

	t.Run("NEM2_EV2A_HoldsOffPeakAndDischargesPeak", func(t *testing.T) {
		t.Parallel()
		ptLoc, err := time.LoadLocation("America/Los_Angeles")
		require.NoError(t, err)
		// Midnight PST on a winter day under PG&E EV2-A NEM 2.0
		tNow := time.Date(2026, 11, 28, 0, 0, 0, 0, ptLoc)

		mkEV2A := func(ts time.Time, nem3 bool) types.Price {
			h := ts.Hour()
			imp := 0.22558 // Off-Peak (00:00-15:00)
			if h >= 16 && h < 21 {
				imp = 0.41099 // On-Peak (16:00-21:00)
			} else if h == 15 || h >= 21 {
				imp = 0.39428 // Partial Peak (15:00-16:00, 21:00-24:00)
			}
			exp := imp - 0.01230 // NEM 2.0 NBC
			if nem3 {
				exp = 0.02
			}
			return types.Price{
				TSStart:                       ts,
				TSEnd:                         ts.Add(time.Hour),
				DollarsPerKWH:                 imp,
				SeparateGenerationCredit:      true,
				GenerationCreditDollarsPerKWH: exp,
			}
		}

		var futNEM2, futNEM3 []types.Price
		for h := 1; h <= 36; h++ {
			futNEM2 = append(futNEM2, mkEV2A(tNow.Add(time.Duration(h)*time.Hour), false))
			futNEM3 = append(futNEM3, mkEV2A(tNow.Add(time.Duration(h)*time.Hour), true))
		}

		// Winter solar (~4.5 kWh net surplus) and moderate evening load (~5.5 kWh across 15:00-24:00)
		var hist []types.EnergyStats
		for d := 1; d <= 5; d++ {
			day := time.Date(tNow.Year(), tNow.Month(), tNow.Day(), 0, 0, 0, 0, ptLoc).AddDate(0, 0, -d)
			for h := range 24 {
				sol := 0.0
				switch h {
				case 9:
					sol = 1.2
				case 10:
					sol = 2.0
				case 11:
					sol = 2.8
				case 12:
					sol = 2.7
				case 13:
					sol = 2.6
				case 14:
					sol = 2.0
				case 15:
					sol = 0.9
				}
				load := 0.6
				if h >= 10 && h < 15 {
					load = 1.2
				}
				hist = append(hist, types.EnergyStats{
					TSHourStart:  day.Add(time.Duration(h) * time.Hour),
					HomeKWH:      load,
					SolarKWH:     sol,
					TimeLocation: "America/Los_Angeles",
				})
			}
		}

		cfg := types.Settings{
			OptimizationProfile: "balanced",
			MinBatterySOC:       20.0,
			GridChargeBatteries: true,
			GridExportSolar:     true,
			GridExportBatteries: false,
			ManageTOUSchedules:  true,
		}

		// 1. Partial-solar winter day starting at 62% SOC at midnight:
		// Must hold in Standby through Off-Peak (no overnight drain, no unnecessary grid-charge) and discharge at Peak.
		st62 := types.SystemStatus{
			Timestamp:             tNow,
			TimeLocation:          "America/Los_Angeles",
			BatteryCapacityKWH:    15.0,
			BatterySOC:            62.0,
			BatteryAboveMinSOC:    true,
			MaxBatteryChargeKW:    5.0,
			MaxBatteryDischargeKW: 5.0,
			HomeKW:                0.6,
			SolarKW:               0.0,
		}
		dec62, plan62, err := c.Plan(ctx, st62, mkEV2A(tNow, false), futNEM2, hist, nil, cfg, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeStandby, dec62.Action.BatteryMode,
			"NEM 2.0 EV2-A at midnight (62%% SOC) must hold in Standby instead of draining during Off-Peak")
		for _, p := range plan62.Periods {
			lt := p.TSStart.In(ptLoc)
			if lt.Day() == tNow.Day() && lt.Hour() < 9 {
				assert.Equal(t, types.BatteryModeStandby, p.BatteryMode,
					"Dark Off-Peak period %s must hold in Standby on NEM 2.0", lt.Format("15:04"))
			}
			if lt.Day() == tNow.Day() && lt.Hour() < 15 {
				assert.NotEqual(t, types.BatteryModeChargeAny, p.BatteryMode,
					"Off-Peak period %s must not unnecessarily grid-charge on NEM 2.0", lt.Format("15:04"))
				assert.GreaterOrEqual(t, p.EndSOC, p.StartSOC-0.01,
					"Off-Peak period %s must not discharge battery on NEM 2.0", lt.Format("15:04"))
			}
			if lt.Day() == tNow.Day() && lt.Hour() >= 15 {
				assert.Equal(t, types.BatteryModeLoad, p.BatteryMode,
					"Partial/On-Peak period %s must discharge battery on NEM 2.0", lt.Format("15:04"))
			}
		}

		// 2. Starting at 100% SOC at midnight on a sunny NEM 2.0 day:
		// Must still hold in Standby through Off-Peak so daytime solar exports directly instead of cycling the battery.
		st100 := st62
		st100.BatterySOC = 100.0
		dec100, _, err := c.Plan(ctx, st100, mkEV2A(tNow, false), futNEM2, hist, nil, cfg, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeStandby, dec100.Action.BatteryMode,
			"NEM 2.0 EV2-A at 100%% SOC must hold in Standby overnight rather than cycling battery for Off-Peak solar")

		// 3. Low SOC (20%) on a heavy-peak winter day where solar won't cover Peak:
		// Must still grid-charge during Off-Peak to cover On-Peak.
		var heavyHist []types.EnergyStats
		for _, h := range hist {
			if h.TSHourStart.In(ptLoc).Hour() >= 15 {
				h.HomeKWH = 1.8
			}
			if h.TSHourStart.In(ptLoc).Hour() >= 9 && h.TSHourStart.In(ptLoc).Hour() <= 15 {
				h.SolarKWH *= 0.25
			}
			heavyHist = append(heavyHist, h)
		}
		st20 := st62
		st20.BatterySOC = 20.0
		st20.BatteryAboveMinSOC = false
		_, planLow, err := c.Plan(ctx, st20, mkEV2A(tNow, false), futNEM2, heavyHist, nil, cfg, nil)
		require.NoError(t, err)
		hasGridCharge := false
		for _, p := range planLow.Periods {
			if p.BatteryMode == types.BatteryModeChargeAny {
				hasGridCharge = true
				break
			}
		}
		assert.True(t, hasGridCharge,
			"NEM 2.0 EV2-A with low SOC and insufficient winter solar must still grid-charge during Off-Peak for Peak")

		// 4. Control check: identical 62% SOC scenario under NEM 3.0 ($0.02 export) should NOT be forced into Standby all night.
		decNEM3, _, err := c.Plan(ctx, st62, mkEV2A(tNow, true), futNEM3, hist, nil, cfg, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeLoad, decNEM3.Action.BatteryMode,
			"NEM 3.0 ($0.02 export) with surplus carry-over SOC should still allow Off-Peak self-consumption")

		// 5. Flat-rate 1:1 NEM solar site (e.g., PG&E E-1 NEM 2.0: $0.40 import / $0.388 export all day):
		// Must hold in Standby overnight and report ActionReasonHoldSimilarPrice.
		mkFlatNEM2 := func(ts time.Time) types.Price {
			return types.Price{
				TSStart:                       ts,
				TSEnd:                         ts.Add(time.Hour),
				DollarsPerKWH:                 0.40,
				SeparateGenerationCredit:      true,
				GenerationCreditDollarsPerKWH: 0.388,
			}
		}
		var futFlat []types.Price
		for h := 1; h <= 36; h++ {
			futFlat = append(futFlat, mkFlatNEM2(tNow.Add(time.Duration(h)*time.Hour)))
		}
		decFlat, _, err := c.Plan(ctx, st62, mkFlatNEM2(tNow), futFlat, hist, nil, cfg, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeStandby, decFlat.Action.BatteryMode,
			"Flat-rate NEM 2.0 solar site must hold in Standby overnight instead of cycling at RTE loss")
		assert.Equal(t, types.ActionReasonHoldSimilarPrice, decFlat.Action.Reason,
			"Flat-rate NEM 2.0 Standby should report ActionReasonHoldSimilarPrice")
	})

	t.Run("GridExportLimit_WidensBatteryExportWindow", func(t *testing.T) {
		t.Parallel()

		// 30 kWh dual-battery system starting at 100% SOC (24 kWh usable above 20% reserve),
		// with 20 kW max battery discharge and a 2-hour high export window ($0.50/kWh).
		// Without an export cap, 20 kW discharge can dump 24 kWh in < 1.5h (finishing cleanly in the tail).
		// With MaxGridExportKW = 11 kW, exporting 24 kWh requires starting earlier across all 2 hours.
		ctLoc, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)
		tNow := time.Date(2026, 7, 20, 17, 0, 0, 0, ctLoc)

		currP := types.Price{
			TSStart:                              tNow,
			TSEnd:                                tNow.Add(time.Hour),
			DollarsPerKWH:                        0.10,
			GenerationCreditDollarsPerKWH:        0.50,
			SeparateGenerationCredit:             true,
			BatteryGenerationCreditDollarsPerKWH: 0.50,
			SeparateBatteryGenerationCredit:      true,
		}
		var futP []types.Price
		for i := 1; i < 24; i++ {
			ts := tNow.Add(time.Duration(i) * time.Hour)
			imp := 0.10
			exp := 0.05
			if i == 1 {
				// 2nd hour of the $0.50 export spike (hours 17:00-19:00)
				exp = 0.50
			}
			futP = append(futP, types.Price{
				TSStart:                              ts,
				TSEnd:                                ts.Add(time.Hour),
				DollarsPerKWH:                        imp,
				GenerationCreditDollarsPerKWH:        exp,
				SeparateGenerationCredit:             true,
				BatteryGenerationCreditDollarsPerKWH: exp,
				SeparateBatteryGenerationCredit:      true,
			})
		}

		st := types.SystemStatus{
			Timestamp:             tNow,
			TimeLocation:          "America/Chicago",
			BatteryCapacityKWH:    30.0,
			BatterySOC:            100.0,
			BatteryAboveMinSOC:    true,
			MaxBatteryChargeKW:    16.0,
			MaxBatteryDischargeKW: 20.0,
			MaxGridExportKW:       11.0,
			HomeKW:                0.5,
		}
		cfg := types.Settings{
			MinBatterySOC:       20.0,
			GridExportSolar:     true,
			GridExportBatteries: true,
			ManageTOUSchedules:  true,
		}

		dec, plan, err := c.Plan(ctx, st, currP, futP, nil, nil, cfg, nil)
		require.NoError(t, err)
		assert.Equal(t, types.BatteryModeExport, dec.Action.BatteryMode, "11 kW grid export cap requires exporting immediately at 17:00 across the 2h spike")
		require.NotEmpty(t, plan.Periods)
		for _, pp := range plan.Periods {
			if pp.DurationHours > 0 {
				assert.LessOrEqual(t, pp.GridExportKWH/pp.DurationHours, 11.0+1e-6, "Planned grid export rate must not exceed MaxGridExportKW")
			}
		}
	})

	t.Run("LearnedBatteryOverheadIncreasesPrePeakChargeTarget", func(t *testing.T) {
		// 30 kWh site at 11:00 (last off-peak hour at $0.10 before an 8-hour 12:00-20:00 peak at $0.45)
		// with 54% SOC and 35% reserve (~5.7 kWh nominal above reserve) and 0.65 kWh/hr home load (5.2 kWh peak load).
		// Under static baseline (sqrt(0.90)=0.949, 0W overhead), 5.2 / 0.949 = 5.48 kWh < 5.7 kWh -> no grid charge needed.
		// Under learned Franklin-style overhead (DischargeEff=0.86, DischargeFixedKW=0.15 kW),
		// 5.2 / 0.86 + 8*0.15 = 7.25 kWh > 5.7 kWh -> planner must grid-charge before peak!
		loc := time.UTC
		now := time.Date(2026, 11, 23, 11, 0, 0, 0, loc)
		priceAt := func(ts time.Time) types.Price {
			rate := 0.10
			if ts.Hour() >= 12 && ts.Hour() < 20 {
				rate = 0.45
			}
			return types.Price{TSStart: ts, TSEnd: ts.Add(time.Hour), DollarsPerKWH: rate}
		}
		currP := priceAt(now)
		var futP []types.Price
		for i := 1; i <= 24; i++ {
			futP = append(futP, priceAt(now.Add(time.Duration(i)*time.Hour)))
		}

		// Build 20 days of identical 0.65 kWh/hr home load history, comparing:
		// (A) no SOC telemetry (baseline battery model) vs
		// (B) clean discharge/charge SOC telemetry reflecting DischargeEff=0.86, FixedKW=0.15, ChargeEff=0.90.
		var baseHist, learnedHist []types.EnergyStats
		for d := 20; d >= 1; d-- {
			day := now.Truncate(24*time.Hour).AddDate(0, 0, -d)
			disLoad := 0.65
			// Vary discharge load on non-peak hours (20:00-23:00) so OLS separates slope & intercept
			// while keeping 12:00-19:00 home load identical at 0.65 kWh/hr across both histories.
			altLoad := 0.5 + 0.5*float64(d%6)
			soc := 90.0
			for h := range 24 {
				ts := day.Add(time.Duration(h) * time.Hour)
				home := disLoad
				if h >= 20 {
					home = altLoad
				}
				baseHist = append(baseHist, types.EnergyStats{
					TSHourStart: ts,
					HomeKWH:     home,
				})
				if h >= 12 && h < 16 {
					deltaKWH := home/0.86 + 0.15
					endSOC := soc - (deltaKWH/30.0)*100.0
					learnedHist = append(learnedHist, types.EnergyStats{
						TSHourStart:    ts,
						HomeKWH:        home,
						BatteryUsedKWH: home,
						MinBatterySOC:  endSOC,
						MaxBatterySOC:  soc,
					})
					soc = endSOC
				} else if h >= 20 {
					deltaKWH := home/0.86 + 0.15
					endSOC := soc - (deltaKWH/30.0)*100.0
					learnedHist = append(learnedHist, types.EnergyStats{
						TSHourStart:    ts,
						HomeKWH:        home,
						BatteryUsedKWH: home,
						MinBatterySOC:  endSOC,
						MaxBatterySOC:  soc,
					})
					soc = endSOC
				} else {
					learnedHist = append(learnedHist, types.EnergyStats{
						TSHourStart: ts,
						HomeKWH:     home,
					})
				}
			}
		}

		st := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 30.0,
			BatterySOC:         54.0,
			MaxBatteryChargeKW: 10.0,
			HomeKW:             0.65,
		}
		cfg := types.Settings{
			MinBatterySOC:       35.0,
			GridChargeBatteries: true,
			GridExportSolar:     true,
			ManageTOUSchedules:  true,
		}

		decBase, planBase, err := c.Plan(ctx, st, currP, futP, baseHist, nil, cfg, nil)
		require.NoError(t, err)
		decLearned, planLearned, err := c.Plan(ctx, st, currP, futP, learnedHist, nil, cfg, nil)
		require.NoError(t, err)

		assert.Zero(t, decBase.SimulationParams.BatteryDischargeEfficiency, "baseline model omits learned efficiency params")
		assert.Greater(t, decLearned.SimulationParams.BatteryDischargeEfficiency, 0.80)
		assert.Less(t, decLearned.SimulationParams.BatteryDischargeEfficiency, 0.92)
		assert.Greater(t, decLearned.SimulationParams.BatteryDischargeFixedKW, 0.08)

		require.NotEmpty(t, planBase.Periods)
		require.NotEmpty(t, planLearned.Periods)
		assert.Equal(t, types.BatteryModeChargeAny, decLearned.Action.BatteryMode,
			"learned discharge overhead must trigger pre-peak grid charging at 11:00")
		assert.Greater(t, planLearned.Periods[0].EndSOC, planBase.Periods[0].EndSOC,
			"learned discharge overhead must produce a higher pre-peak SOC than static baseline")
	})

	t.Run("LearnedHeaterModelPopulatesParamsAndAccountsForColdMorning", func(t *testing.T) {
		loc := time.UTC
		now := time.Date(2026, 11, 20, 6, 0, 0, 0, loc)
		priceAt := func(ts time.Time) types.Price {
			rate := 0.20
			if ts.Hour() >= 12 && ts.Hour() < 20 {
				rate = 0.45
			}
			return types.Price{TSStart: ts, TSEnd: ts.Add(time.Hour), DollarsPerKWH: rate}
		}
		currP := priceAt(now)
		var futP []types.Price
		for i := 1; i <= 24; i++ {
			futP = append(futP, priceAt(now.Add(time.Duration(i)*time.Hour)))
		}

		// 10 days of cold history with 5 flagged morning heating hours (~0.80 kW extra drain on 30 kWh).
		var hist []types.EnergyStats
		var weather []types.Weather
		for d := 10; d >= 1; d-- {
			day := now.Truncate(24*time.Hour).AddDate(0, 0, -d)
			weather = append(weather, makeWeatherDay(day, 1.0))
			for h := range 24 {
				ts := day.Add(time.Duration(h) * time.Hour)
				es := types.EnergyStats{TSHourStart: ts, HomeKWH: 0.70}
				if d <= 5 && h == 7 {
					es.HadBatteryHeating = true
					es.MinBatterySOC = 57.3
					es.MaxBatterySOC = 60.0
				}
				hist = append(hist, es)
			}
		}
		weather = append(weather, makeWeatherDay(now.Truncate(24*time.Hour), 0.0), makeWeatherDay(now.Truncate(24*time.Hour).AddDate(0, 0, 1), 0.0))

		st := types.SystemStatus{
			Timestamp:          now,
			BatteryCapacityKWH: 30.0,
			BatterySOC:         60.0,
			MaxBatteryChargeKW: 10.0,
			HomeKW:             0.70,
			BatteryHeating:     true,
		}
		cfg := types.Settings{
			MinBatterySOC:       20.0,
			GridChargeBatteries: true,
			GridExportSolar:     true,
			ManageTOUSchedules:  true,
		}

		dec, plan, err := c.Plan(ctx, st, currP, futP, hist, weather, cfg, nil)
		require.NoError(t, err)
		assert.Greater(t, dec.SimulationParams.BatteryHeaterPowerKW, 0.5)
		assert.InDelta(t, 2.0, dec.SimulationParams.BatteryHeaterTriggerTempC, 0.5)
		require.NotEmpty(t, plan.Periods)
	})
}

func BenchmarkPlan(b *testing.B) {
	c := NewController()
	ctx := context.Background()
	now := time.Date(2026, 7, 20, 8, 0, 0, 0, time.UTC)

	currentPrice := types.Price{
		TSStart:              now,
		TSEnd:                now.Add(time.Hour),
		DollarsPerKWH:        0.08,
		GridUseDollarsPerKWH: 0.04,
	}

	futurePrices := make([]types.Price, 24)
	for i := range 24 {
		tStep := now.Add(time.Duration(i) * time.Hour)
		rate := 0.08
		if i >= 9 && i <= 12 {
			rate = 0.45 // peak
		}
		futurePrices[i] = types.Price{
			TSStart:              tStep,
			TSEnd:                tStep.Add(time.Hour),
			DollarsPerKWH:        rate,
			GridUseDollarsPerKWH: 0.04,
		}
	}

	status := types.SystemStatus{
		Timestamp:          now,
		BatteryCapacityKWH: 13.5,
		BatterySOC:         50.0,
		HomeKW:             1.5,
		SolarKW:            0.0,
	}

	settings := types.Settings{
		MinBatterySOC:       20,
		GridChargeBatteries: true,
	}

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _, err := c.Plan(ctx, status, currentPrice, futurePrices, nil, nil, settings, nil)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPlan_FullScenario(b *testing.B) {
	c := NewController()
	ctx := context.Background()
	now := time.Date(2026, 7, 20, 8, 0, 0, 0, time.UTC)

	currentPrice := types.Price{
		TSStart:              now,
		TSEnd:                now.Add(time.Hour),
		DollarsPerKWH:        0.08,
		GridUseDollarsPerKWH: 0.04,
	}

	futurePrices := make([]types.Price, 24)
	for i := range 24 {
		tStep := now.Add(time.Duration(i) * time.Hour)
		rate := 0.08
		if i >= 9 && i <= 13 {
			rate = 0.50 // peak
		}
		futurePrices[i] = types.Price{
			TSStart:              tStep,
			TSEnd:                tStep.Add(time.Hour),
			DollarsPerKWH:        rate,
			GridUseDollarsPerKWH: 0.04,
		}
	}

	// 24 hours of mock history and weather
	history := make([]types.EnergyStats, 24)
	var forecastHours []types.HourlyWeather
	for i := range 24 {
		tStep := now.Add(time.Duration(i) * time.Hour)
		solar := 0.0
		if i >= 2 && i <= 10 {
			solar = 4.0 // 4 kW solar generation mid-day
		}
		history[i] = types.EnergyStats{
			TSHourStart: tStep,
			HomeKWH:     1.8,
			SolarKWH:    solar,
		}
		forecastHours = append(forecastHours, types.HourlyWeather{
			TSHourStart: tStep,
			GTI:         100.0 * solar,
		})
	}

	weather := []types.Weather{
		{
			TSDayStart:    now.Truncate(24 * time.Hour),
			ForecastHours: forecastHours,
		},
	}

	status := types.SystemStatus{
		Timestamp:          now,
		BatteryCapacityKWH: 13.5,
		BatterySOC:         35.0,
		HomeKW:             1.8,
		SolarKW:            0.0,
	}

	settings := types.Settings{
		MinBatterySOC:       20,
		GridChargeBatteries: true,
		GridExportSolar:     true,
		ManageTOUSchedules:  true,
		GridExportBatteries: true,
	}

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _, err := c.Plan(ctx, status, currentPrice, futurePrices, history, weather, settings, nil)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func TestStepWearCostDollars(t *testing.T) {
	t.Parallel()

	roundTripEff := 0.90
	oneWayEff := math.Sqrt(roundTripEff)
	settings := types.Settings{
		OptimizationProfile:                     "balanced",
		MinBatteryExportDifferenceDollarsPerKWH: 0.07,
	}
	wear := getWearRates(settings, settings.GetOptimizationParams())

	t.Run("BatteryExportWear_CapsWearAtProfileDefaultAndAllowsLowerUserMargins", func(t *testing.T) {
		t.Parallel()

		// With balanced profile (gridCharge = $0.02, batteryExportDegradation = $0.03) and MinBatteryExportDifference = $0.07:
		// - exportGatePerKWH = $0.07 (gating grid-charge-to-export cycles)
		// - batteryExportPerKWH = $0.03 - $0.02 = $0.01 (physical export-half wear on BatteryModeExport)
		assert.InDelta(t, 0.07, wear.exportGatePerKWH, 1e-6)
		assert.InDelta(t, 0.005, wear.solarExportPerKWH, 1e-6)
		assert.InDelta(t, 0.02, wear.gridChargePerKWH, 1e-6)
		assert.InDelta(t, 0.01, wear.batteryExportPerKWH, 1e-6)

		cand := actionCandidate{batteryMode: types.BatteryModeExport, solarMode: types.SolarModeAny}
		metrics := intervalMetrics{batExportKWH: 4.0}
		cost := stepWearCostDollars(cand, metrics, roundTripEff, wear)
		assert.InDelta(t, (4.0/roundTripEff)*0.01, cost, 1e-6)

		// Unset (0) uses profile defaults (e.g., conservative: BatteryExportDegradation = $0.04, GridChargeDegradation = $0.02 -> batteryExportPerKWH = $0.02)
		consSettings := types.Settings{OptimizationProfile: "conservative"}
		consWear := getWearRates(consSettings, consSettings.GetOptimizationParams())
		assert.InDelta(t, 0.04, consWear.exportGatePerKWH, 1e-6)
		assert.InDelta(t, 0.02, consWear.arbitrageGatePerKWH, 1e-6)
		assert.InDelta(t, 0.02, consWear.batteryExportPerKWH, 1e-6, "Conservative profile must charge $0.02/kWh export wear ($0.04 full-cycle - $0.02 grid charge)")

		// User-supplied MinBatteryExportDifference ($0.01) below profile default ($0.03) lowers exportGatePerKWH to $0.01
		// and lowers batteryExportPerKWH to solarExportPerKWH ($0.005) while keeping unset gridChargePerKWH at $0.02.
		lowExportSettings := types.Settings{OptimizationProfile: "balanced", MinBatteryExportDifferenceDollarsPerKWH: 0.01}
		lowExportWear := getWearRates(lowExportSettings, lowExportSettings.GetOptimizationParams())
		assert.InDelta(t, 0.01, lowExportWear.exportGatePerKWH, 1e-6)
		assert.InDelta(t, 0.005, lowExportWear.batteryExportPerKWH, 1e-6)
		assert.InDelta(t, 0.02, lowExportWear.gridChargePerKWH, 1e-6)
		assert.InDelta(t, 0.02, lowExportWear.arbitrageGatePerKWH, 1e-6)

		// User-supplied MinArbitrageDifference ($0.01) below profile default ($0.02) lowers arbitrageGatePerKWH and
		// gridChargePerKWH to $0.01 without inflating batteryExportPerKWH above its $0.01 default.
		lowArbSettings := types.Settings{OptimizationProfile: "balanced", MinArbitrageDifferenceDollarsPerKWH: 0.01}
		lowArbWear := getWearRates(lowArbSettings, lowArbSettings.GetOptimizationParams())
		assert.InDelta(t, 0.01, lowArbWear.arbitrageGatePerKWH, 1e-6)
		assert.InDelta(t, 0.01, lowArbWear.gridChargePerKWH, 1e-6)
		assert.InDelta(t, 0.03, lowArbWear.exportGatePerKWH, 1e-6)
		assert.InDelta(t, 0.01, lowArbWear.batteryExportPerKWH, 1e-6)

		// Lowering both (MinArbitrageDifference = $0.01, MinBatteryExportDifference = $0.02) yields $0.02 round-trip wear ($0.01 + $0.01).
		bothLowerSettings := types.Settings{
			OptimizationProfile:                     "balanced",
			MinArbitrageDifferenceDollarsPerKWH:     0.01,
			MinBatteryExportDifferenceDollarsPerKWH: 0.02,
		}
		bothLowerWear := getWearRates(bothLowerSettings, bothLowerSettings.GetOptimizationParams())
		chargeCand := actionCandidate{batteryMode: types.BatteryModeChargeAny}
		roundTripLowerWear := stepWearCostDollars(chargeCand, intervalMetrics{gridChargeKWH: 1.0}, roundTripEff, bothLowerWear) +
			stepWearCostDollars(cand, intervalMetrics{batExportKWH: roundTripEff}, roundTripEff, bothLowerWear)
		assert.InDelta(t, 0.02, roundTripLowerWear, 1e-6)

		// Ultra-low user margins ($0.002, below SolarExportDegradation = $0.005) step solarExportPerKWH and batteryExportPerKWH down too.
		ultraLowSettings := types.Settings{
			OptimizationProfile:                     "balanced",
			MinArbitrageDifferenceDollarsPerKWH:     0.002,
			MinBatteryExportDifferenceDollarsPerKWH: 0.002,
		}
		ultraLowWear := getWearRates(ultraLowSettings, ultraLowSettings.GetOptimizationParams())
		assert.InDelta(t, 0.002, ultraLowWear.gridChargePerKWH, 1e-6)
		assert.InDelta(t, 0.002, ultraLowWear.solarExportPerKWH, 1e-6)
		assert.InDelta(t, 0.002, ultraLowWear.batteryExportPerKWH, 1e-6)
	})

	t.Run("GridCharge_AlwaysPaysPhysicalWearNotArbitrageGate", func(t *testing.T) {
		t.Parallel()

		cand := actionCandidate{batteryMode: types.BatteryModeChargeAny}
		chargeAC := 2.70 / oneWayEff

		// Even when MinArbitrageDifferenceDollarsPerKWH ($0.05) > GridChargeDegradationDollarsPerKWH ($0.02),
		// stepWearCostDollars must only charge physical gridChargePerKWH ($0.02), while arbitrageGatePerKWH ($0.05)
		// is reserved for eligibility gating.
		arbSettings := types.Settings{
			OptimizationProfile:                 "balanced",
			MinArbitrageDifferenceDollarsPerKWH: 0.05,
		}
		arbWear := getWearRates(arbSettings, arbSettings.GetOptimizationParams())
		assert.InDelta(t, 0.02, arbWear.gridChargePerKWH, 1e-6)
		assert.InDelta(t, 0.05, arbWear.arbitrageGatePerKWH, 1e-6)

		cost := stepWearCostDollars(cand, intervalMetrics{gridChargeKWH: chargeAC}, roundTripEff, arbWear)
		assert.InDelta(t, chargeAC*arbWear.gridChargePerKWH, cost, 1e-6,
			"Grid charging must incur physical gridChargePerKWH wear (without roundTripEff discounting) rather than the user's MinArbitrageDifference eligibility threshold")

		// Verify a 1.0 kWh AC grid-charge -> 0.90 kWh AC export round-trip cycle incurs the full $0.03/kWh balanced cycle wear
		exportCand := actionCandidate{batteryMode: types.BatteryModeExport, solarMode: types.SolarModeAny}
		roundTripWear := stepWearCostDollars(cand, intervalMetrics{gridChargeKWH: 1.0}, roundTripEff, arbWear) +
			stepWearCostDollars(exportCand, intervalMetrics{batExportKWH: roundTripEff}, roundTripEff, arbWear)
		assert.InDelta(t, 0.03, roundTripWear, 1e-6,
			"Full 1 kWh AC grid-charge to 0.90 kWh AC export cycle must incur the full $0.03/kWh balanced degradation cost")
	})
}

func TestStepPenaltyCost(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 7, 15, 14, 0, 0, 0, time.UTC)
	capacityKWH := 13.5

	t.Run("HoldingPenaltyScalesWithEnergyAndDuration", func(t *testing.T) {
		t.Parallel()

		interval := planInterval{
			startTime:     now,
			endTime:       now.Add(time.Hour),
			durationHours: 1.0,
			minSOC:        20.0,
		}

		chargeNextState := planState{energyKWH: 6.0, capacityKWH: capacityKWH}
		costCharge := stepPenaltyCost(chargeNextState, interval)
		expectedHolding := 6.0 * 1.0 * batteryHoldingCostPerHourPerKWH
		assert.InDelta(t, expectedHolding, costCharge, 1e-7)

		exportNextState := planState{energyKWH: 2.7, capacityKWH: capacityKWH}
		costExport := stepPenaltyCost(exportNextState, interval)
		expectedExportHolding := 2.7 * 1.0 * batteryHoldingCostPerHourPerKWH
		assert.InDelta(t, expectedExportHolding, costExport, 1e-7)
	})
}

func TestHorizonDiscountFactor(t *testing.T) {
	t.Parallel()

	t.Run("UndiscountedWithinIntradaySingleCycleWindowAndForNonPositiveOrNaNHours", func(t *testing.T) {
		t.Parallel()

		assert.InDelta(t, 1.0, horizonDiscountFactor(0.0), 1e-9)
		assert.InDelta(t, 1.0, horizonDiscountFactor(12.0), 1e-9)
		assert.InDelta(t, 1.0, horizonDiscountFactor(horizonDiscountStartHours), 1e-9)
		assert.InDelta(t, 1.0, horizonDiscountFactor(-2.0), 1e-9)
		assert.InDelta(t, 1.0, horizonDiscountFactor(math.NaN()), 1e-9)
	})

	t.Run("DecaysSmoothlyBeyond16HoursAndRemainsAboveTerminalDiscountThroughMaxFlexibleHorizon", func(t *testing.T) {
		t.Parallel()

		df20 := horizonDiscountFactor(20.0)
		df24 := horizonDiscountFactor(24.0)
		df34 := horizonDiscountFactor(float64(maxFlexibleHorizonHours))

		assert.InDelta(t, math.Sqrt(horizonDiscountFactor24h), df20, 1e-9)
		assert.InDelta(t, horizonDiscountFactor24h, df24, 1e-9)
		assert.Less(t, df20, 1.0)
		assert.Less(t, df24, df20)
		assert.Less(t, df34, df24)
		assert.Greater(t, df34, terminalTier1DiscountFactor,
			"In-horizon discount at maxFlexibleHorizonHours (34h) must stay strictly above terminalTier1DiscountFactor (0.95) so post-horizon energy is never overvalued relative to late-horizon intervals")
	})
}

func TestInterpolateHorizonLoadKWH(t *testing.T) {
	t.Parallel()

	t.Run("NearTermUsesAvgHomeLoadKWHAndRampsLinearlyToExpectedHomeLoadKWH", func(t *testing.T) {
		t.Parallel()

		profile := TimeProfile{
			Hour:                14,
			AvgHomeLoadKWH:      1.0,
			ExpectedHomeLoadKWH: 2.0,
		}

		// <= 1.0h uses AvgHomeLoadKWH directly
		assert.InDelta(t, 1.0, interpolateHorizonLoadKWH(profile, 0.0), 1e-9)
		assert.InDelta(t, 1.0, interpolateHorizonLoadKWH(profile, 1.0), 1e-9)
		// Midpoint between 1.0h and 3.0h is 2.0h -> 50% blend (1.5 kWh/hr)
		assert.InDelta(t, 1.5, interpolateHorizonLoadKWH(profile, 2.0), 1e-9)
		// >= 3.0h converges to ExpectedHomeLoadKWH
		assert.InDelta(t, 2.0, interpolateHorizonLoadKWH(profile, 3.0), 1e-9)
		assert.InDelta(t, 2.0, interpolateHorizonLoadKWH(profile, 12.0), 1e-9)
	})

	t.Run("FallsBackToAvgHomeLoadKWHWhenExpectedHomeLoadKWHUnsetOrInvalid", func(t *testing.T) {
		t.Parallel()

		profile := TimeProfile{
			Hour:           14,
			AvgHomeLoadKWH: 1.4,
		}
		assert.InDelta(t, 1.4, interpolateHorizonLoadKWH(profile, 0.0), 1e-9)
		assert.InDelta(t, 1.4, interpolateHorizonLoadKWH(profile, 10.0), 1e-9)

		// Negative hoursAhead (e.g. partial current hour or clock skew) uses AvgHomeLoadKWH
		skewProfile := TimeProfile{Hour: 14, AvgHomeLoadKWH: 1.2, ExpectedHomeLoadKWH: 2.4}
		assert.InDelta(t, 1.2, interpolateHorizonLoadKWH(skewProfile, -0.5), 1e-9)
		assert.InDelta(t, 1.2, interpolateHorizonLoadKWH(skewProfile, math.NaN()), 1e-9)

		// Negative, NaN, or infinite ExpectedHomeLoadKWH falls back safely to AvgHomeLoadKWH
		assert.InDelta(t, 1.4, interpolateHorizonLoadKWH(TimeProfile{Hour: 14, AvgHomeLoadKWH: 1.4, ExpectedHomeLoadKWH: -1.0}, 10.0), 1e-9)
		assert.InDelta(t, 1.4, interpolateHorizonLoadKWH(TimeProfile{Hour: 14, AvgHomeLoadKWH: 1.4, ExpectedHomeLoadKWH: math.NaN()}, 10.0), 1e-9)
		assert.InDelta(t, 1.4, interpolateHorizonLoadKWH(TimeProfile{Hour: 14, AvgHomeLoadKWH: 1.4, ExpectedHomeLoadKWH: math.Inf(1)}, 10.0), 1e-9)
	})
}

func TestResolvePlanActionReason(t *testing.T) {
	base := time.Date(2026, 12, 21, 13, 0, 0, 0, time.UTC)

	t.Run("SufficientBattery_SolarCoveringLoadWithBatteryOnStandby", func(t *testing.T) {
		timeline := []planInterval{
			{
				startTime:     base,
				endTime:       base.Add(20 * time.Minute),
				durationHours: 1.0 / 3.0,
				importRate:    0.20,
				solarKWH:      0.13,
				loadKWH:       0.12,
				minSOC:        50,
			},
			{
				startTime:     base.Add(20 * time.Minute),
				endTime:       base.Add(40 * time.Minute),
				durationHours: 1.0 / 3.0,
				importRate:    0.20,
				minSOC:        50,
			},
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
				{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny},
			},
			states: []planState{{soc: 78}, {soc: 78}, {soc: 77}},
			metrics: []intervalMetrics{
				{batSuppliedHomeKWH: 0},
				{batSuppliedHomeKWH: 0.2},
			},
		}
		reason, desc, _ := resolvePlanActionReason(path, 0, timeline, postHorizonValuation{}, types.Settings{}, defaultRoundTripEfficiency, 0.20, 0.20)
		assert.Equal(t, types.ActionReasonSufficientBattery, reason)
		assert.Equal(t, "Solar covering household load; battery on standby.", desc)
	})

	t.Run("SufficientBattery_SolarCoveringLoadAndChargingBattery", func(t *testing.T) {
		timeline := []planInterval{
			{
				startTime:     base,
				endTime:       base.Add(20 * time.Minute),
				durationHours: 1.0 / 3.0,
				importRate:    0.20,
				solarKWH:      0.50,
				loadKWH:       0.12,
				minSOC:        50,
			},
		}
		path := &planPath{
			actions: []actionCandidate{{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny}},
			states:  []planState{{soc: 78}, {soc: 80}},
			metrics: []intervalMetrics{{batSuppliedHomeKWH: 0}},
		}
		reason, desc, _ := resolvePlanActionReason(path, 0, timeline, postHorizonValuation{}, types.Settings{}, defaultRoundTripEfficiency, 0.20, 0.20)
		assert.Equal(t, types.ActionReasonSufficientBattery, reason)
		assert.Equal(t, "Solar covering household load and charging battery.", desc)
	})

	t.Run("SufficientBattery_DischargingBatteryWhenNoSolar", func(t *testing.T) {
		timeline := []planInterval{
			{
				startTime:     base,
				endTime:       base.Add(20 * time.Minute),
				durationHours: 1.0 / 3.0,
				importRate:    0.20,
				solarKWH:      0,
				loadKWH:       0.30,
				minSOC:        50,
			},
		}
		path := &planPath{
			actions: []actionCandidate{{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny}},
			states:  []planState{{soc: 78}, {soc: 76}},
			metrics: []intervalMetrics{{batSuppliedHomeKWH: 0.30}},
		}
		reason, desc, _ := resolvePlanActionReason(path, 0, timeline, postHorizonValuation{}, types.Settings{}, defaultRoundTripEfficiency, 0.20, 0.20)
		assert.Equal(t, types.ActionReasonSufficientBattery, reason)
		assert.Equal(t, "Discharging battery to cover household load.", desc)
	})

	t.Run("SufficientBattery_DoesNotClaimSolarCoversLoadWhenGridImportingOrBatterySupplying", func(t *testing.T) {
		timeline := []planInterval{
			{
				startTime:     base,
				endTime:       base.Add(20 * time.Minute),
				durationHours: 1.0 / 3.0,
				importRate:    0.20,
				solarKWH:      0.06,
				loadKWH:       0.30,
				minSOC:        50,
			},
		}
		// Small solar (0.18 kW) + battery supplying 0.24 kWh (0.72 kW) -> battery is discharging
		batPath := &planPath{
			actions: []actionCandidate{{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny}},
			states:  []planState{{soc: 78}, {soc: 77}},
			metrics: []intervalMetrics{{batSuppliedHomeKWH: 0.08}}, // 0.24 kW > 0.05 kW
		}
		_, descBat, _ := resolvePlanActionReason(batPath, 0, timeline, postHorizonValuation{}, types.Settings{}, defaultRoundTripEfficiency, 0.20, 0.20)
		assert.Equal(t, "Discharging battery to cover household load.", descBat)

		// Small solar + grid importing -> must not claim solar covers load
		gridPath := &planPath{
			actions: []actionCandidate{{batteryMode: types.BatteryModeLoad, solarMode: types.SolarModeAny}},
			states:  []planState{{soc: 51}, {soc: 50}},
			metrics: []intervalMetrics{{batSuppliedHomeKWH: 0.0, gridImportKWH: 0.24}},
		}
		_, descGrid, _ := resolvePlanActionReason(gridPath, 0, timeline, postHorizonValuation{}, types.Settings{}, defaultRoundTripEfficiency, 0.20, 0.20)
		assert.Equal(t, "Discharging battery to cover household load.", descGrid)
	})

	t.Run("Standby_PostHorizonSolarSurplusAndNarrowSpread_ReportsHoldSimilarPrice", func(t *testing.T) {
		timeline := []planInterval{
			{
				startTime:     base,
				endTime:       base.Add(20 * time.Minute),
				durationHours: 1.0 / 3.0,
				importRate:    0.1494,
				exportRate:    0.1556,
				solarKWH:      0.0,
				loadKWH:       0.50,
				minSOC:        15,
			},
			{
				startTime:     base.Add(20 * time.Minute),
				endTime:       base.Add(40 * time.Minute),
				durationHours: 1.0 / 3.0,
				importRate:    0.1556,
				exportRate:    0.1556,
				solarKWH:      0.20,
				loadKWH:       0.60,
				minSOC:        15,
			},
		}
		path := &planPath{
			actions: []actionCandidate{
				{batteryMode: types.BatteryModeStandby, solarMode: types.SolarModeAny},
				{batteryMode: types.BatteryModeStandby, solarMode: types.SolarModeAny},
			},
			states:  []planState{{soc: 71}, {soc: 71}, {soc: 71}},
			metrics: []intervalMetrics{{gridImportKWH: 0.50}, {gridImportKWH: 0.40}},
		}
		postSunny := postHorizonValuation{
			knownPostHorizonRate:          0.1556,
			postHorizonSolarSurplusKWH:    4.0,
			postHorizonMinSolarExportRate: 0.1556,
			hasPostHorizonSolarSurplus:    true,
		}
		sett := types.Settings{GridExportSolar: true}
		reason, _, _ := resolvePlanActionReason(path, 0, timeline, postSunny, sett, 0.90, 0.1556, 0.1494)
		assert.Equal(t, types.ActionReasonHoldSimilarPrice, reason,
			"Standby driven by post-horizon NEM solar surplus on a narrow ($0.0062) spread must report HoldSimilarPrice")

		// Narrow spread where peak*RTE > importRate ($0.05 -> $0.075 at 90% RTE: $0.0675 > $0.05) must report DeficitSaveForPeak, NOT HoldSimilarPrice.
		lowRateTL := []planInterval{
			{startTime: base, endTime: base.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.05, exportRate: 0.05, loadKWH: 0.50, minSOC: 15},
			{startTime: base.Add(20 * time.Minute), endTime: base.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.075, exportRate: 0.075, loadKWH: 0.50, minSOC: 15},
		}
		postLow := postHorizonValuation{knownPostHorizonRate: 0.05, postHorizonSolarSurplusKWH: 4.0, postHorizonMinSolarExportRate: 0.05, hasPostHorizonSolarSurplus: true}
		reasonPeak, _, _ := resolvePlanActionReason(path, 0, lowRateTL, postLow, sett, 0.90, 0.075, 0.05)
		assert.Equal(t, types.ActionReasonDeficitSaveForPeak, reasonPeak,
			"Narrow spread exceeding RTE loss ($0.05 -> $0.075) must report DeficitSaveForPeak, not HoldSimilarPrice")

		// DC-coupled (96% RTE) on $0.15 -> $0.175 ($0.175*0.96 = $0.168 > $0.15) must report DeficitSaveForPeak.
		dcTL := []planInterval{
			{startTime: base, endTime: base.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.15, exportRate: 0.15, loadKWH: 0.50, minSOC: 15},
			{startTime: base.Add(20 * time.Minute), endTime: base.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.175, exportRate: 0.175, loadKWH: 0.50, minSOC: 15},
		}
		reasonDC, _, _ := resolvePlanActionReason(path, 0, dcTL, postSunny, sett, 0.96, 0.175, 0.15)
		assert.Equal(t, types.ActionReasonDeficitSaveForPeak, reasonDC,
			"DC-coupled 96% RTE on $0.15 -> $0.175 must report DeficitSaveForPeak")

		// Reserve step-up (state.soc <= next minSOC + 5%) takes precedence over HoldSimilarPrice.
		stepUpTL := []planInterval{
			{startTime: base, endTime: base.Add(20 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1494, exportRate: 0.1556, loadKWH: 0.50, minSOC: 15},
			{startTime: base.Add(20 * time.Minute), endTime: base.Add(40 * time.Minute), durationHours: 1.0 / 3.0, importRate: 0.1556, exportRate: 0.1556, loadKWH: 0.50, minSOC: 70},
		}
		reasonStepUp, descStepUp, _ := resolvePlanActionReason(path, 0, stepUpTL, postSunny, sett, 0.90, 0.1556, 0.1494)
		assert.Equal(t, types.ActionReasonDeficitSaveForPeak, reasonStepUp)
		assert.Contains(t, descStepUp, "reserve target")

		// Material post-horizon peak ($0.55) must report DeficitSaveForPeak rather than HoldSimilarPrice.
		postPeak := postHorizonValuation{
			knownPostHorizonRate:          0.1556,
			postHorizonSolarSurplusKWH:    4.0,
			postHorizonMinSolarExportRate: 0.1556,
			hasPostHorizonSolarSurplus:    true,
			postHorizonSlices:             []postHorizonLoadSlice{{loadKWH: 1.5, importRate: 0.55}},
		}
		reasonPostPeak, _, _ := resolvePlanActionReason(path, 0, timeline, postPeak, sett, 0.90, 0.1556, 0.1494)
		assert.Equal(t, types.ActionReasonDeficitSaveForPeak, reasonPostPeak,
			"Standby ahead of a material post-horizon peak ($0.55) must report DeficitSaveForPeak, not HoldSimilarPrice")
	})
}
