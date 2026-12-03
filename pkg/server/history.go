package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/raterudder/raterudder/pkg/common"
	"github.com/raterudder/raterudder/pkg/controller"
	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/types"
	"go.opentelemetry.io/otel/attribute"
)

// HistoryEnergyRes represents the response for the history energy endpoint.
type HistoryEnergyRes struct {
	Energy  []types.EnergyStats `json:"energy"`
	Weather []WeatherRes        `json:"weather"`
}

func (s *Server) handleHistoryEnergy(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	siteID := s.getSiteID(r)

	// Get Date from query
	dateStr := r.URL.Query().Get("date")
	var targetDate time.Time
	if dateStr == "" {
		targetDate = s.now()
		dateStr = targetDate.Format("2006-01-02")
	} else {
		var err error
		targetDate, err = time.Parse("2006-01-02", dateStr)
		if err != nil {
			writeJSONError(w, "invalid date format, use YYYY-MM-DD", http.StatusBadRequest)
			return
		}
	}

	// Get Settings and Location
	settings, _, err := s.getSettingsWithMigration(ctx, siteID)
	if err != nil {
		log.Ctx(ctx).ErrorContext(ctx, "failed to get settings", slog.Any("error", err))
		writeJSONError(w, "failed to get settings", http.StatusInternalServerError)
		return
	}

	// add a day because if today is the 8th locally it might be the 9th in UTC
	// but the frontend will send the 8th to the backend which means targetDate
	// will be the 8th and then we'll only end up fetching data for the 7th
	end := targetDate.AddDate(0, 0, 1)
	// we have to go back x+1 days because in UTC time, which we parsed from the user
	// input might be actually a day ahead of the user's local time
	start := targetDate.AddDate(0, 0, -forecastHistoryDays-1)

	// Fetch combined history
	allStats, weatherHistory, err := s.getCombinedHistory(ctx, siteID, settings, start, end, nil)
	if err != nil {
		log.Ctx(ctx).ErrorContext(ctx, "failed to get combined history", slog.Any("error", err))
		writeJSONError(w, "failed to get energy history", http.StatusInternalServerError)
		return
	}

	flatEnergy := flattenDailyEnergyStats(allStats)

	loc := settings.TimeLocation()

	// Calculate Improved Solar
	// NOTE: We pass s.now().In(loc) (the real-world current time in the site's timezone) here
	// because the solar calibration needs to know the true current hour. This allows it to
	// exclude the current in-progress hour (which only has partial generation telemetry) so
	// that it doesn't skew learned solar efficiencies.
	var improvedSolarMap map[int64]controller.WeatherSolar
	if settings.Location != nil {
		improvedSolarMap, _ = controller.CalculateWeatherSolar(ctx, s.now().In(loc), flatEnergy, weatherHistory, *settings.Location)
	}

	var targetDateLocal time.Time
	targetDateLocal, err = time.ParseInLocation("2006-01-02", dateStr, loc)
	if err != nil {
		targetDateLocal = targetDate.In(loc)
	}
	// NOTE: We pass targetDateLocal (local midnight of the target day) as the 'now' parameter here.
	// The energy model uses 'now' as the starting point to scan forward 24 hours of prediction.
	// By starting at local midnight of the target day, all 24 hours evaluated fall on the target day.
	// If we passed s.now() instead, the model would produce a forecast starting from the current hour,
	// which would shift/misalign the predicted hours on the history page graph.
	// Filter out target date and future date records from the energy history passed to the prediction model.
	// This prevents data leakage (using actual load from the target day to predict the target day).
	var priorEnergy []types.EnergyStats
	for _, h := range flatEnergy {
		hLoc := common.LoadLocationOr(h.TimeLocation, loc)
		if !h.TSHourStart.IsZero() && h.TSHourStart.In(hLoc).Before(targetDateLocal) {
			priorEnergy = append(priorEnergy, h)
		}
	}

	model := s.controller.BuildHourlyLoadModel(ctx, targetDateLocal, priorEnergy, weatherHistory, settings.Settings)

	// Filter results for the target day
	dayStats := make([]types.EnergyStats, 0, 24)
	for _, day := range allStats {
		dayLoc := common.LoadLocationOr(day.TimeLocation, loc)
		if day.TSDayStart.In(dayLoc).Format("2006-01-02") == dateStr {
			for _, h := range day.Hourly {
				hLoc := common.LoadLocationOr(h.TimeLocation, dayLoc)
				h.TSHourStart = h.TSHourStart.In(hLoc)
				dayStats = append(dayStats, h)
			}
		}
	}

	dayWeather := make([]WeatherRes, 0, 24)
	for _, w := range weatherHistory {
		if w.TSDayStart.Format("2006-01-02") != dateStr {
			continue
		}
		for _, h := range w.ForecastHours {
			wr := WeatherRes{
				TSHourStart:  h.TSHourStart.In(loc),
				TemperatureC: h.TemperatureC,
				SnowfallCM:   h.SnowfallCM,
			}
			if improved, ok := improvedSolarMap[h.TSHourStart.Unix()]; ok {
				wr.ImprovedSolarGeneration = improved.SolarKWH
				wr.SnowDepthCM = improved.SnowDepth
				wr.TempFactor = improved.TempFactor
				wr.SnowFactor = improved.SnowFactor
				wr.Irradiance = improved.Irradiance
			}
			localHourTime := h.TSHourStart.In(loc).Truncate(time.Hour)
			for _, profile := range model {
				if (!profile.TSHourStart.IsZero() && profile.TSHourStart.Equal(localHourTime)) || profile.Hour == localHourTime.Hour() {
					wr.ImprovedHomeLoad = profile.AvgHomeLoadKWH
					break
				}
			}
			dayWeather = append(dayWeather, wr)
		}
	}

	res := HistoryEnergyRes{
		Energy:  dayStats,
		Weather: dayWeather,
	}

	w.Header().Set("Content-Type", "application/json")
	// Cache historical data for 24 hours if it's in the past
	if end.Before(truncateDay(s.now())) {
		w.Header().Set("Cache-Control", "private, max-age=86400")
	} else {
		w.Header().Set("Cache-Control", "private, max-age=300")
	}

	if err := json.NewEncoder(w).Encode(res); err != nil {
		panic(http.ErrAbortHandler)
	}
}

func (s *Server) handleHistoryPrices(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	siteID := s.getSiteID(r)
	start, end, err := s.parseTimeRange(r)
	if err != nil {
		writeJSONError(w, fmt.Sprintf("invalid time range: %v", err), http.StatusBadRequest)
		return
	}

	prices, err := s.storage.GetPriceHistory(ctx, siteID, start, end)
	if err != nil {
		log.Ctx(ctx).ErrorContext(ctx, "failed to get prices", slog.Any("error", err))
		writeJSONError(w, "failed to get prices", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")

	// Set Cache-Control headers
	// If the range ends before today (midnight today), cache for 24 hours.
	// Otherwise, cache for 1 minute.
	today := truncateDay(s.now())
	if end.Before(today) {
		w.Header().Set("Cache-Control", "private, max-age=86400")
	} else {
		w.Header().Set("Cache-Control", "private, max-age=60")
	}

	if err := json.NewEncoder(w).Encode(prices); err != nil {
		panic(http.ErrAbortHandler)
	}
}

func (s *Server) handleHistoryActions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	siteID := s.getSiteID(r)
	start, end, err := s.parseTimeRange(r)
	if err != nil {
		writeJSONError(w, fmt.Sprintf("invalid time range: %v", err), http.StatusBadRequest)
		return
	}

	actions, err := s.storage.GetActionHistory(ctx, siteID, start, end)
	if err != nil {
		log.Ctx(ctx).ErrorContext(ctx, "failed to get actions", slog.String("siteID", siteID), slog.Any("error", err))
		writeJSONError(w, "failed to get actions", http.StatusInternalServerError)
		return
	}
	loadActionPlans(ctx, actions)
	s.populateHistoryPlanNotes(ctx, siteID, actions)

	w.Header().Set("Content-Type", "application/json")

	// Set Cache-Control headers
	// If the range ends before today (midnight today), cache for 24 hours.
	// Otherwise, cache for 1 minute.
	today := truncateDay(s.now())
	if end.Before(today) {
		w.Header().Set("Cache-Control", "private, max-age=86400")
	} else {
		w.Header().Set("Cache-Control", "private, max-age=60")
	}

	if err := json.NewEncoder(w).Encode(actions); err != nil {
		panic(http.ErrAbortHandler)
	}
}

func (s *Server) handleHistoryActionsAndSavings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	siteID := s.getSiteID(r)
	start, end, err := s.parseTimeRange(r)
	if err != nil {
		writeJSONError(w, fmt.Sprintf("invalid time range: %v", err), http.StatusBadRequest)
		return
	}

	periods, err := parseSavingsPeriods(r, start, end)
	if err != nil {
		writeJSONError(w, fmt.Sprintf("invalid savingsPeriods: %v", err), http.StatusBadRequest)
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

	totalPeriodStats := make([]types.SavingsStats, len(periods))
	for i, p := range periods {
		totalPeriodStats[i].Timestamp = p.Start
		totalPeriodStats[i].EndTimestamp = p.End
	}

	var allActions []types.Action
	var singleSiteSettings types.Settings

	for _, id := range siteIDs {
		var sitePeriodStats []types.SavingsStats
		var actions []types.Action
		var err error
		if siteID != SiteIDAll {
			settingsCtx, settingsSpan := serverTracer.Start(ctx, "getSettingsWithMigration")
			var sv settingsWithVersion
			sv, _, err = s.getSettingsWithMigration(settingsCtx, id)
			settingsSpan.End()
			if err == nil {
				singleSiteSettings = sv.Settings
				sitePeriodStats, actions, err = s.getSiteSavingsWithSettings(ctx, id, sv, start, end, periods)
			}
		} else {
			sitePeriodStats, actions, err = s.getSiteSavings(ctx, id, end, end, periods)
		}
		if err != nil {
			log.Ctx(ctx).ErrorContext(ctx, "failed to get savings for site", slog.String("siteID", id), slog.Any("error", err))
			writeJSONError(w, fmt.Sprintf("failed to get savings for site %s", id), http.StatusInternalServerError)
			return
		}
		for i := range sitePeriodStats {
			accumulateSavingsStats(&totalPeriodStats[i], sitePeriodStats[i])
		}
		if siteID != SiteIDAll {
			allActions = actions
		}
	}

	if siteID != SiteIDAll && len(allActions) > 0 {
		loadActionPlans(ctx, allActions)
		notesCtx, notesSpan := serverTracer.Start(ctx, "populateHistoryPlanNotes")
		s.populateHistoryPlanNotesWithSettings(notesCtx, allActions, singleSiteSettings)
		notesSpan.End()
	}

	if len(totalPeriodStats) > 0 {
		totalSavings = totalPeriodStats[0]
	}

	resp := struct {
		Actions        []types.Action       `json:"actions"`
		Savings        types.SavingsStats   `json:"savings"`
		SavingsPeriods []types.SavingsStats `json:"savingsPeriods,omitempty"`
	}{
		Actions:        allActions,
		Savings:        totalSavings,
		SavingsPeriods: totalPeriodStats,
	}

	w.Header().Set("Content-Type", "application/json")

	// Set Cache-Control
	today := truncateDay(s.now())
	if end.Before(today) {
		w.Header().Set("Cache-Control", "private, max-age=86400")
	} else {
		w.Header().Set("Cache-Control", "private, max-age=60")
	}

	_, encodeSpan := serverTracer.Start(ctx, "encodeResponse")
	encodeSpan.SetAttributes(attribute.Int("actionCount", len(allActions)))
	err = json.NewEncoder(w).Encode(resp)
	encodeSpan.End()
	if err != nil {
		panic(http.ErrAbortHandler)
	}
}

func (s *Server) parseTimeRange(r *http.Request) (time.Time, time.Time, error) {
	q := r.URL.Query()
	startStr := q.Get("start")
	endStr := q.Get("end")

	if startStr == "" || endStr == "" {
		// Default to last 24 hours if not specified
		end := s.now()
		start := end.Add(-24 * time.Hour)
		return start, end, nil
	}

	start, err := time.Parse(time.RFC3339, startStr)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("invalid start time: %w", err)
	}

	end, err := time.Parse(time.RFC3339, endStr)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("invalid end time: %w", err)
	}

	if end.Before(start) {
		return time.Time{}, time.Time{}, fmt.Errorf("start time must be before end time")
	}

	// Allow up to 25 hours to account for daylight saving time fall-back days.
	if end.Sub(start) > 25*time.Hour {
		return time.Time{}, time.Time{}, fmt.Errorf("time range cannot exceed 25 hours")
	}

	return start, end, nil
}

func (s *Server) populateHistoryPlanNotes(ctx context.Context, siteID string, actions []types.Action) {
	if !actionsHavePlanNote(actions) {
		return
	}
	if !ffPlanNotes.Enabled(ctx) {
		clearActionPlanNotes(actions)
		return
	}
	var settings types.Settings
	if siteID != "" && siteID != SiteIDAll {
		if sv, _, err := s.getSettingsWithMigration(ctx, siteID); err == nil {
			settings = sv.Settings
		}
	}
	s.populateHistoryPlanNotesWithSettings(ctx, actions, settings)
}

func (s *Server) populateHistoryPlanNotesWithSettings(ctx context.Context, actions []types.Action, settings types.Settings) {
	if !actionsHavePlanNote(actions) {
		return
	}
	if !ffPlanNotes.Enabled(ctx) {
		clearActionPlanNotes(actions)
		return
	}
	var loc *time.Location
	if settings.ESSTimeZone != "" {
		loc = settings.TimeLocation()
	}
	if loc == nil {
		for i := len(actions) - 1; i >= 0; i-- {
			if actions[i].SystemStatus.TimeLocation != "" {
				if l, err := time.LoadLocation(actions[i].SystemStatus.TimeLocation); err == nil {
					loc = l
					break
				}
			}
			if !actions[i].SystemTimestamp.IsZero() && actions[i].SystemTimestamp.Location() != nil {
				loc = actions[i].SystemTimestamp.Location()
				break
			}
		}
	}
	if loc == nil {
		loc = time.UTC
	}
	populateActionPlanNotes(actions, settings, loc, s.now())
}

func actionsHavePlanNote(actions []types.Action) bool {
	for i := range actions {
		if actions[i].Plan != nil && actions[i].Plan.Note != nil {
			return true
		}
	}
	return false
}

func loadActionPlans(ctx context.Context, actions []types.Action) {
	if len(actions) == 0 {
		return
	}
	_, span := serverTracer.Start(ctx, "loadActionPlans")
	defer span.End()
	loadedCount := 0
	for i := range actions {
		if actions[i].Plan == nil && actions[i].HasPlan() {
			if err := actions[i].LoadPlan(); err != nil {
				log.Ctx(ctx).WarnContext(ctx, "failed to load action plan", slog.Time("timestamp", actions[i].Timestamp), slog.Any("error", err))
				continue
			}
			loadedCount++
		}
	}
	span.SetAttributes(attribute.Int("loadedCount", loadedCount))
}
