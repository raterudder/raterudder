package main

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestKnownPriceCutoff(t *testing.T) {
	t.Run("ComEdBeforeAndAfter1330ET", func(t *testing.T) {
		chi, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)
		settings := types.Settings{UtilityProvider: "comed", UtilityRate: "comed_besh"}

		// 12:00 CT = 13:00 ET (before 13:30 ET PJM publication) -> end of today
		before := time.Date(2026, 7, 15, 12, 0, 0, 0, chi)
		assert.Equal(t, time.Date(2026, 7, 16, 0, 0, 0, 0, chi), knownPriceCutoff(settings, before, chi))

		// 12:40 CT = 13:40 ET (after 13:30 ET PJM publication) -> end of tomorrow
		after := time.Date(2026, 7, 15, 12, 40, 0, 0, chi)
		assert.Equal(t, time.Date(2026, 7, 17, 0, 0, 0, 0, chi), knownPriceCutoff(settings, after, chi))
	})

	t.Run("OctopusAgileBeforeAndAfter1600UK", func(t *testing.T) {
		lon, err := time.LoadLocation("Europe/London")
		require.NoError(t, err)
		settings := types.Settings{UtilityProvider: "octopus", UtilityRate: "octopus_agile"}

		before := time.Date(2026, 7, 15, 15, 30, 0, 0, lon)
		assert.Equal(t, time.Date(2026, 7, 15, 23, 0, 0, 0, lon), knownPriceCutoff(settings, before, lon))

		after := time.Date(2026, 7, 15, 16, 0, 0, 0, lon)
		assert.Equal(t, time.Date(2026, 7, 16, 23, 0, 0, 0, lon), knownPriceCutoff(settings, after, lon))
	})

	t.Run("ERCOTBeforeAndAfter1330CT", func(t *testing.T) {
		chi, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)
		settings := types.Settings{UtilityProvider: "ercot", UtilityRate: "ercot_rt"}

		before := time.Date(2026, 7, 15, 13, 0, 0, 0, chi)
		assert.Equal(t, time.Date(2026, 7, 16, 0, 0, 0, 0, chi), knownPriceCutoff(settings, before, chi))

		after := time.Date(2026, 7, 15, 13, 30, 0, 0, chi)
		assert.Equal(t, time.Date(2026, 7, 17, 0, 0, 0, 0, chi), knownPriceCutoff(settings, after, chi))
	})
}

func TestBuildPricesAt(t *testing.T) {
	t.Run("ComEdUsesDayAheadEstimatesForTodayAndTomorrowAfter1330ET", func(t *testing.T) {
		chi, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)

		// 14:00 CT = 15:00 ET (after PJM 13:30 ET publication) -> both today & tomorrow DA known
		pollTime := time.Date(2026, 7, 15, 14, 20, 0, 0, chi)
		hourStart := time.Date(2026, 7, 15, 14, 0, 0, 0, chi)

		var stored []types.Price
		dayAhead := make(map[int64]float64)
		dayStart := time.Date(2026, 7, 15, 0, 0, 0, 0, chi)
		for i := 0; i < 48; i++ {
			ts := dayStart.Add(time.Duration(i) * time.Hour)
			stored = append(stored, types.Price{
				TSStart:              ts.UTC(),
				TSEnd:                ts.Add(time.Hour).UTC(),
				DollarsPerKWH:        0.99, // settled RT price (should be replaced by DA est for future hours)
				GridUseDollarsPerKWH: 0.05,
			})
			dayAhead[ts.Unix()] = 0.11
		}

		action := types.Action{
			Timestamp: pollTime,
			CurrentPrice: &types.Price{
				TSStart:              hourStart.UTC(),
				TSEnd:                hourStart.Add(time.Hour).UTC(),
				DollarsPerKWH:        0.22,
				GridUseDollarsPerKWH: 0.05,
			},
		}
		settings := types.Settings{UtilityProvider: "comed", UtilityRate: "comed_besh"}

		cur, future, err := buildPricesAt(context.Background(), nil, stored, dayAhead, action, pollTime, chi, settings)
		require.NoError(t, err)
		assert.InDelta(t, 0.22, cur.DollarsPerKWH, 1e-6)
		// 15:00 today through 23:00 tomorrow = 33 future hours, all using DA estimate 0.11 + grid fee 0.05
		require.Len(t, future, 33)
		assert.Equal(t, time.Date(2026, 7, 15, 15, 0, 0, 0, chi), future[0].TSStart)
		assert.InDelta(t, 0.11, future[0].DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.05, future[0].GridUseDollarsPerKWH, 1e-6)
		assert.Equal(t, time.Date(2026, 7, 16, 23, 0, 0, 0, chi), future[len(future)-1].TSStart)
		assert.InDelta(t, 0.11, future[len(future)-1].DollarsPerKWH, 1e-6)
	})

	t.Run("HalfHourTimezoneAndSeparateGenerationCredit", func(t *testing.T) {
		adl, err := time.LoadLocation("Australia/Adelaide")
		require.NoError(t, err)

		// 14:20 local time in UTC+9:30
		pollTime := time.Date(2026, 7, 15, 14, 20, 0, 0, adl)
		hourStart := time.Date(2026, 7, 15, 14, 0, 0, 0, adl)

		// Build historical prices strictly up to pollTime with SeparateGenerationCredit
		var stored []types.Price
		prevDay := time.Date(2026, 7, 14, 0, 0, 0, 0, adl)
		for i := 0; i < 48; i++ {
			ts := prevDay.Add(time.Duration(i) * time.Hour)
			if ts.After(pollTime) {
				break
			}
			stored = append(stored, types.Price{
				TSStart:                       ts.UTC(),
				TSEnd:                         ts.Add(time.Hour).UTC(),
				DollarsPerKWH:                 0.25,
				SeparateGenerationCredit:      true,
				GenerationCreditDollarsPerKWH: 0.08,
			})
		}

		action := types.Action{
			Timestamp: pollTime,
			CurrentPrice: &types.Price{
				TSStart:                       hourStart.UTC(),
				TSEnd:                         hourStart.Add(time.Hour).UTC(),
				DollarsPerKWH:                 0.30,
				SeparateGenerationCredit:      true,
				GenerationCreditDollarsPerKWH: 0.09,
			},
		}

		settings := types.Settings{
			UtilityProvider: "comed",
			UtilityRate:     "comed_besh",
		}

		cur, future, err := buildPricesAt(context.Background(), nil, stored, nil, action, pollTime, adl, settings)
		require.NoError(t, err)
		assert.Equal(t, hourStart, cur.TSStart)
		assert.Equal(t, "Australia/Adelaide", cur.TSStart.Location().String())
		require.NotEmpty(t, future)

		// FillMissingFuturePrices starts from nowHourStart (14:00 local, not 14:30 from UTC Truncate)
		// when knownFuture is empty, followed by 15:00 local.
		if assert.GreaterOrEqual(t, len(future), 2) {
			assert.Equal(t, 14, future[0].TSStart.In(adl).Hour())
			assert.Equal(t, 0, future[0].TSStart.In(adl).Minute())
			assert.Equal(t, 15, future[1].TSStart.In(adl).Hour())
			assert.Equal(t, 0, future[1].TSStart.In(adl).Minute())
		}
		assert.True(t, future[0].SeparateGenerationCredit)
		assert.InDelta(t, 0.08, future[0].GenerationCreditDollarsPerKWH, 1e-6)
	})
}
