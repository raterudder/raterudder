package main

import (
	"context"
	"slices"
	"time"

	"github.com/raterudder/raterudder/internal/sitedebug"
	"github.com/raterudder/raterudder/pkg/storage"
	"github.com/raterudder/raterudder/pkg/types"
)

// forecastHistoryDays matches pkg/server/forecast.go (forecastHistoryDays = 35).
const forecastHistoryDays = 35

type combinedHistory struct {
	energy  []types.DailyEnergyStats
	weather []types.Weather
}

// loadCombinedHistory loads monthly HistorySummary records plus unsummarized daily
// energy and weather documents covering the lookback window needed for every poll
// in [start, end), and deduplicates them in the site's local timezone.
func loadCombinedHistory(
	ctx context.Context,
	db storage.Database,
	siteID string,
	start, end time.Time,
	loc *time.Location,
) combinedHistory {
	// Fetch starting from the 1st of the month containing (start - forecastHistoryDays),
	// matching Server.getCombinedHistory which keeps full monthly summaries overlapping
	// [todayStart - 35d, now).
	earliestLookback := sitedebug.TruncateDay(start.In(loc)).AddDate(0, 0, -forecastHistoryDays)
	histStart := time.Date(earliestLookback.Year(), earliestLookback.Month(), 1, 0, 0, 0, 0, loc)

	summaries, _ := db.GetHistorySummaries(ctx, siteID, histStart, end)
	unsummarizedEnergy, _ := db.GetEnergyHistory(ctx, siteID, histStart, end.AddDate(0, 0, 1))
	unsummarizedWeather, _ := db.GetWeather(ctx, siteID, histStart, end.AddDate(0, 0, 3))

	return mergeCombinedHistory(summaries, unsummarizedEnergy, unsummarizedWeather, loc)
}

func mergeCombinedHistory(
	summaries []types.HistorySummary,
	unsummarizedEnergy []types.DailyEnergyStats,
	unsummarizedWeather []types.Weather,
	loc *time.Location,
) combinedHistory {
	if loc == nil {
		loc = time.UTC
	}

	var allDays []types.DailyEnergyStats
	var allWeather []types.Weather
	for _, s := range summaries {
		allDays = append(allDays, s.Energy...)
		allWeather = append(allWeather, s.Weather...)
	}
	allDays = append(allDays, unsummarizedEnergy...)
	allWeather = append(allWeather, unsummarizedWeather...)

	slices.SortFunc(allDays, func(a, b types.DailyEnergyStats) int {
		return a.TSDayStart.Compare(b.TSDayStart)
	})
	slices.SortFunc(allWeather, func(a, b types.Weather) int {
		return a.TSDayStart.Compare(b.TSDayStart)
	})

	// Deduplicate daily energy stats by local date, preferring the entry with more hourly records.
	seenEnergy := make(map[string]int)
	var dedupedDays []types.DailyEnergyStats
	for _, day := range allDays {
		dLoc := resolveRecordLocation(day.TimeLocation, loc)
		dateKey := day.TSDayStart.In(dLoc).Format("2006-01-02")
		if idx, ok := seenEnergy[dateKey]; ok {
			if len(day.Hourly) >= len(dedupedDays[idx].Hourly) {
				dedupedDays[idx] = day
			}
		} else {
			seenEnergy[dateKey] = len(dedupedDays)
			dedupedDays = append(dedupedDays, day)
		}
	}

	// Deduplicate daily weather by local date (using TimeLocation -> loc so UTC+ timezones
	// do not shift midnight into the previous UTC calendar date).
	seenWeather := make(map[string]int)
	var dedupedWeather []types.Weather
	for _, w := range allWeather {
		wLoc := resolveRecordLocation(w.TimeLocation, loc)
		dateKey := w.TSDayStart.In(wLoc).Format("2006-01-02")
		if idx, ok := seenWeather[dateKey]; ok {
			if len(w.ForecastHours) >= len(dedupedWeather[idx].ForecastHours) {
				dedupedWeather[idx] = w
			}
		} else {
			seenWeather[dateKey] = len(dedupedWeather)
			dedupedWeather = append(dedupedWeather, w)
		}
	}

	return combinedHistory{
		energy:  dedupedDays,
		weather: dedupedWeather,
	}
}

// sliceForPoll returns the energy and weather history slices visible to the backend
// at pollTime, matching Server.getCombinedHistory:
//   - Lower bound: 1st of the month containing (todayStart - 35 days)
//   - Energy upper bound: hourly records starting before pollTime (and day < todayStart + 1d)
//   - Weather upper bound: days before todayStart + 2d (today + tomorrow)
func (h combinedHistory) sliceForPoll(pollTime time.Time, loc *time.Location) ([]types.EnergyStats, []types.Weather) {
	if loc == nil {
		loc = time.UTC
	}
	pollLocal := pollTime.In(loc)
	todayStart := sitedebug.TruncateDay(pollLocal)
	lookbackStart := todayStart.AddDate(0, 0, -forecastHistoryDays)
	summaryMonthStart := time.Date(lookbackStart.Year(), lookbackStart.Month(), 1, 0, 0, 0, 0, loc)
	energyDayEnd := todayStart.AddDate(0, 0, 1)
	weatherDayEnd := todayStart.AddDate(0, 0, 2)

	var energyOut []types.EnergyStats
	for _, d := range h.energy {
		dLoc := resolveRecordLocation(d.TimeLocation, loc)
		dDay := d.TSDayStart.In(dLoc)
		dDayNorm := time.Date(dDay.Year(), dDay.Month(), dDay.Day(), 0, 0, 0, 0, loc)
		if dDayNorm.Before(summaryMonthStart) || !dDayNorm.Before(energyDayEnd) {
			continue
		}
		for _, hr := range d.Hourly {
			if hr.TSHourStart.Before(pollLocal) {
				hrLoc := resolveRecordLocation(hr.TimeLocation, dLoc)
				hr.TSHourStart = hr.TSHourStart.In(hrLoc)
				energyOut = append(energyOut, hr)
			}
		}
	}

	var weatherOut []types.Weather
	for _, w := range h.weather {
		wLoc := resolveRecordLocation(w.TimeLocation, loc)
		wDay := w.TSDayStart.In(wLoc)
		wDayNorm := time.Date(wDay.Year(), wDay.Month(), wDay.Day(), 0, 0, 0, 0, loc)
		if wDayNorm.Before(summaryMonthStart) || !wDayNorm.Before(weatherDayEnd) {
			continue
		}
		weatherOut = append(weatherOut, w)
	}

	return energyOut, weatherOut
}

func resolveRecordLocation(tz string, fallback *time.Location) *time.Location {
	if tz != "" {
		if l := types.LoadLocation(tz); l != nil {
			return l
		}
	}
	if fallback != nil {
		return fallback
	}
	return time.UTC
}
