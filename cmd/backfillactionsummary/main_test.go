package main

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/storage/storagemock"
	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestResolveSummaryMonthKey(t *testing.T) {
	chi, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)
	syd, err := time.LoadLocation("Australia/Sydney")
	require.NoError(t, err)

	t.Run("NegativeUTCOffsetDoesNotShiftMonthBackwards", func(t *testing.T) {
		summary := types.HistorySummary{
			TSMonthStart: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
			Energy: []types.DailyEnergyStats{
				{
					TSDayStart:   time.Date(2026, 11, 1, 0, 0, 0, 0, chi),
					TimeLocation: "America/Chicago",
				},
			},
		}
		key, err := resolveSummaryMonthKey(summary, chi)
		require.NoError(t, err)
		assert.Equal(t, "2026-11", key)
	})

	t.Run("PositiveUTCOffsetPreservesMonth", func(t *testing.T) {
		summary := types.HistorySummary{
			TSMonthStart: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
			Energy: []types.DailyEnergyStats{
				{
					TSDayStart:   time.Date(2026, 11, 1, 0, 0, 0, 0, syd),
					TimeLocation: "Australia/Sydney",
				},
			},
		}
		key, err := resolveSummaryMonthKey(summary, syd)
		require.NoError(t, err)
		assert.Equal(t, "2026-11", key)
	})

	t.Run("MismatchBetweenTSMonthStartAndEnergyReturnsError", func(t *testing.T) {
		summary := types.HistorySummary{
			TSMonthStart: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
			Energy: []types.DailyEnergyStats{
				{
					TSDayStart:   time.Date(2026, 11, 2, 0, 0, 0, 0, chi),
					TimeLocation: "America/Chicago",
				},
			},
		}
		_, err := resolveSummaryMonthKey(summary, chi)
		if !assert.Error(t, err) {
			return
		}
		assert.ErrorContains(t, err, "month mismatch")
	})

	t.Run("ZeroTSMonthStartFallsBackToEnergyMonth", func(t *testing.T) {
		summary := types.HistorySummary{
			Energy: []types.DailyEnergyStats{
				{
					TSDayStart:   time.Date(2026, 11, 5, 0, 0, 0, 0, chi),
					TimeLocation: "America/Chicago",
				},
			},
		}
		key, err := resolveSummaryMonthKey(summary, chi)
		require.NoError(t, err)
		assert.Equal(t, "2026-11", key)
	})
}

func TestAllEnergyDaysSummarized(t *testing.T) {
	chi, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)
	d1 := time.Date(2026, 11, 1, 0, 0, 0, 0, chi)
	d2 := time.Date(2026, 11, 2, 0, 0, 0, 0, chi)

	t.Run("TrueWhenAllNonZeroDaysPresent", func(t *testing.T) {
		summary := types.HistorySummary{
			Energy: []types.DailyEnergyStats{
				{TSDayStart: d1, TimeLocation: "America/Chicago"},
				{}, // zero TSDayStart should be ignored
			},
			Actions: []types.DailyActionSummary{
				{TSDayStart: d1, TimeLocation: "America/Chicago"},
			},
		}
		assert.True(t, allEnergyDaysSummarized(summary, chi))
	})

	t.Run("FalseWhenAnyEnergyDayMissing", func(t *testing.T) {
		summary := types.HistorySummary{
			Energy: []types.DailyEnergyStats{
				{TSDayStart: d1, TimeLocation: "America/Chicago"},
				{TSDayStart: d2, TimeLocation: "America/Chicago"},
			},
			Actions: []types.DailyActionSummary{
				{TSDayStart: d1, TimeLocation: "America/Chicago"},
			},
		}
		assert.False(t, allEnergyDaysSummarized(summary, chi))
	})
}

func TestEnergyDateBounds(t *testing.T) {
	chi, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)

	t.Run("CoversDSTFallBack25HourDay", func(t *testing.T) {
		dstDay := time.Date(2026, 11, 1, 0, 0, 0, 0, chi)
		minStart, maxEnd := energyDateBounds([]types.DailyEnergyStats{
			{TSDayStart: dstDay, TimeLocation: "America/Chicago"},
		}, chi)
		assert.Equal(t, dstDay, minStart)
		assert.Equal(t, 25*time.Hour, maxEnd.Sub(minStart))
	})
}

func TestBackfillSite(t *testing.T) {
	chi, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)
	d1 := time.Date(2026, 11, 10, 0, 0, 0, 0, chi)
	d1End := d1.AddDate(0, 0, 1)

	t.Run("WritesComputedActionSummariesToCorrectMonthDoc", func(t *testing.T) {
		db := &storagemock.MockDatabase{}
		db.On("GetSettings", mock.Anything, "site1").Return(
			types.Settings{ESSTimeZone: "America/Chicago"}, 1, time.Time{}, nil,
		).Once()
		db.On("GetHistorySummaries", mock.Anything, "site1", mock.Anything, mock.Anything).Return(
			[]types.HistorySummary{
				{
					TSMonthStart: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
					Energy: []types.DailyEnergyStats{
						{
							TSDayStart:   d1,
							TimeLocation: "America/Chicago",
							Hourly:       []types.EnergyStats{{TSHourStart: d1.Add(10 * time.Hour)}},
						},
					},
				},
			}, nil,
		).Once()
		db.On("GetActionHistory", mock.Anything, "site1", d1.Add(-actionLookbackPad), d1End).Return(
			[]types.Action{
				{
					Timestamp:    d1.Add(10 * time.Hour),
					BatteryMode:  types.BatteryModeLoad,
					SolarMode:    types.SolarModeAny,
					ReserveSOC:   25,
					SystemStatus: types.SystemStatus{BatteryCapacityKWH: 13.5},
				},
			}, nil,
		).Once()
		db.On("UpdateHistorySummary", mock.Anything, "site1", "2026-11", mock.MatchedBy(func(hs types.HistorySummary) bool {
			return len(hs.Actions) == 1 &&
				hs.Actions[0].BaselineReserveSOC == 25 &&
				hs.Actions[0].BatteryCapacityKWH == 13.5 &&
				hs.Actions[0].TimeLocation == "America/Chicago"
		})).Return(types.HistorySummary{}, nil).Once()

		updated, skipped, err := backfillSite(context.Background(), db, "site1", "2026-11", "2026-11", false, false)
		require.NoError(t, err)
		assert.Equal(t, 1, updated)
		assert.Equal(t, 0, skipped)
		db.AssertExpectations(t)
	})

	t.Run("DryRunDoesNotWrite", func(t *testing.T) {
		db := &storagemock.MockDatabase{}
		db.On("GetSettings", mock.Anything, "site1").Return(
			types.Settings{ESSTimeZone: "America/Chicago"}, 1, time.Time{}, nil,
		).Once()
		db.On("GetHistorySummaries", mock.Anything, "site1", mock.Anything, mock.Anything).Return(
			[]types.HistorySummary{
				{
					TSMonthStart: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
					Energy: []types.DailyEnergyStats{
						{TSDayStart: d1, TimeLocation: "America/Chicago"},
					},
				},
			}, nil,
		).Once()
		db.On("GetActionHistory", mock.Anything, "site1", d1.Add(-actionLookbackPad), d1End).Return(
			[]types.Action{}, nil,
		).Once()

		updated, skipped, err := backfillSite(context.Background(), db, "site1", "2026-11", "2026-11", false, true)
		require.NoError(t, err)
		assert.Equal(t, 1, updated)
		assert.Equal(t, 0, skipped)
		db.AssertNotCalled(t, "UpdateHistorySummary", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	})
}
