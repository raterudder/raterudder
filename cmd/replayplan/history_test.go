package main

import (
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMergeCombinedHistory(t *testing.T) {
	t.Run("DeduplicatesWeatherAndEnergyInPositiveOffsetTimezone", func(t *testing.T) {
		syd, err := time.LoadLocation("Australia/Sydney")
		require.NoError(t, err)

		// 2026-07-15 00:00 AEST is 2026-07-14 14:00 UTC.
		localMidnight := time.Date(2026, 7, 15, 0, 0, 0, 0, syd)
		utcMidnightSameDay := localMidnight.UTC()

		summaries := []types.HistorySummary{
			{
				Weather: []types.Weather{
					{
						TSDayStart:    localMidnight,
						TimeLocation:  "Australia/Sydney",
						ForecastHours: make([]types.HourlyWeather, 12),
					},
				},
				Energy: []types.DailyEnergyStats{
					{
						TSDayStart:   localMidnight,
						TimeLocation: "Australia/Sydney",
						Hourly:       make([]types.EnergyStats, 10),
					},
				},
			},
		}
		unsummarizedWeather := []types.Weather{
			{
				// Returned from Firestore in UTC without TimeLocation set
				TSDayStart:    utcMidnightSameDay,
				ForecastHours: make([]types.HourlyWeather, 24),
			},
		}
		unsummarizedEnergy := []types.DailyEnergyStats{
			{
				TSDayStart: utcMidnightSameDay,
				Hourly:     make([]types.EnergyStats, 24),
			},
		}

		merged := mergeCombinedHistory(summaries, unsummarizedEnergy, unsummarizedWeather, syd)
		if assert.Len(t, merged.weather, 1) {
			assert.Len(t, merged.weather[0].ForecastHours, 24)
		}
		if assert.Len(t, merged.energy, 1) {
			assert.Len(t, merged.energy[0].Hourly, 24)
		}
	})
}

func TestSliceForPoll(t *testing.T) {
	t.Run("FiltersFutureWeatherAndEnergyAfterPollTime", func(t *testing.T) {
		chi, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)

		pollTime := time.Date(2026, 7, 15, 10, 20, 0, 0, chi)
		day0 := time.Date(2026, 7, 15, 0, 0, 0, 0, chi)
		day1 := day0.AddDate(0, 0, 1)
		day2 := day0.AddDate(0, 0, 2)

		h := combinedHistory{
			energy: []types.DailyEnergyStats{
				{
					TSDayStart:   day0,
					TimeLocation: "America/Chicago",
					Hourly: []types.EnergyStats{
						{TSHourStart: day0.Add(9 * time.Hour).UTC()},
						{TSHourStart: day0.Add(11 * time.Hour).UTC()},
					},
				},
				{
					TSDayStart:   day1,
					TimeLocation: "America/Chicago",
					Hourly: []types.EnergyStats{
						{TSHourStart: day1.Add(1 * time.Hour).UTC()},
					},
				},
			},
			weather: []types.Weather{
				{TSDayStart: day0, TimeLocation: "America/Chicago"},
				{TSDayStart: day1, TimeLocation: "America/Chicago"},
				{TSDayStart: day2, TimeLocation: "America/Chicago"},
			},
		}

		energy, weather := h.sliceForPoll(pollTime, chi)
		if assert.Len(t, energy, 1) {
			assert.Equal(t, 9, energy[0].TSHourStart.Hour())
			assert.Equal(t, "America/Chicago", energy[0].TSHourStart.Location().String())
		}
		assert.Len(t, weather, 2, "only today and tomorrow weather should be visible at pollTime")
	})
}
