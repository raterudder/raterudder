package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/raterudder/raterudder/pkg/controller"
	"github.com/raterudder/raterudder/pkg/ess"
	"github.com/raterudder/raterudder/pkg/feats"
	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/types"
	"github.com/raterudder/raterudder/pkg/utility"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
)

// historyMockStorage extends verify usage and allows returning data
type historyMockStorage struct {
	*mockStorage
	actions []types.Action
	prices  []types.Price
	err     error

	lastStart time.Time
	lastEnd   time.Time
}

func (m *historyMockStorage) GetActionHistory(ctx context.Context, siteID string, start, end time.Time) ([]types.Action, error) {
	m.lastStart = start
	m.lastEnd = end
	if m.err != nil {
		return nil, m.err
	}
	var result []types.Action
	for _, a := range m.actions {
		if !a.Timestamp.Before(start) && a.Timestamp.Before(end) {
			result = append(result, a)
		}
	}
	return result, nil
}

func (m *historyMockStorage) GetLatestAction(ctx context.Context, siteID string) (*types.Action, error) {
	if m.err != nil {
		return nil, m.err
	}
	var latest *types.Action
	for i := range m.actions {
		if latest == nil || m.actions[i].Timestamp.After(latest.Timestamp) {
			a := m.actions[i]
			latest = &a
		}
	}
	return latest, nil
}

func (m *historyMockStorage) GetPriceHistory(ctx context.Context, provider string, start, end time.Time) ([]types.Price, error) {
	m.lastStart = start
	m.lastEnd = end
	return m.prices, m.err
}

func withDefaultSiteID(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("siteID") == "" {
			q.Set("siteID", types.SiteIDNone)
			r.URL.RawQuery = q.Encode()
		}
		h.ServeHTTP(w, r)
	})
}

func setupTestServer(t *testing.T) (http.Handler, *historyMockStorage, *mockStorage) {
	mockU := &mockUtility{}
	mockSBase := &mockStorage{}
	mockSBase.On("GetSettings", mock.Anything, types.SiteIDNone).Return(types.Settings{UtilityProvider: "test"}, types.CurrentSettingsVersion, time.Time{}, nil)
	mockSBase.On("GetFeatureConfig", mock.Anything, "production").Return(feats.Config{}, time.Time{}, nil).Maybe()

	mockS := &historyMockStorage{
		mockStorage: mockSBase,
	}

	mockE := &mockESS{}
	mockP := ess.NewMap()
	mockP.SetSystem(types.SiteIDNone, mockE)

	mockUMap := utility.NewMap(nil)
	mockUMap.SetProvider(types.SiteIDNone, mockU)

	testTime := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)

	srv := &Server{
		utilities:          mockUMap,
		ess:                mockP,
		storage:            mockS,
		listenAddr:         ":8080",
		controller:         controller.NewController(),
		bypassAuth:         true,
		generalRateLimit:   rate.Every(time.Minute / 30),
		generalBurst:       30,
		sensitiveRateLimit: rate.Every(time.Minute / 5),
		sensitiveBurst:     5,
		nowFunc:            func() time.Time { return testTime },
	}

	return withDefaultSiteID(srv.setupHandler()), mockS, mockSBase
}

func setupTestEnergyServer(t *testing.T) (http.Handler, *mockStorage) {
	mockS := &mockStorage{}
	mockS.On("GetFeatureConfig", mock.Anything, "production").Return(feats.Config{}, time.Time{}, nil).Maybe()
	testTime := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
	srv := &Server{
		storage:            mockS,
		bypassAuth:         true,
		controller:         controller.NewController(),
		generalRateLimit:   rate.Every(time.Minute / 30),
		generalBurst:       30,
		sensitiveRateLimit: rate.Every(time.Minute / 5),
		sensitiveBurst:     5,
		nowFunc:            func() time.Time { return testTime },
	}
	return withDefaultSiteID(srv.setupHandler()), mockS
}

func TestHandleHistoryPrices(t *testing.T) {
	t.Run("Parse Dates", func(t *testing.T) {
		handler, _, _ := setupTestServer(t)
		tests := []struct {
			name       string
			start      string
			end        string
			statusCode int
			errMsg     string
		}{
			{
				name:       "Invalid Start String",
				start:      "invalid",
				end:        time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC).Format(time.RFC3339),
				statusCode: http.StatusBadRequest,
				errMsg:     "invalid start time",
			},
			{
				name:       "Invalid End String",
				start:      time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC).Add(-time.Hour).Format(time.RFC3339),
				end:        "invalid",
				statusCode: http.StatusBadRequest,
				errMsg:     "invalid end time",
			},
			{
				name:       "End Before Start",
				start:      time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC).Format(time.RFC3339),
				end:        time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC).Add(-time.Hour).Format(time.RFC3339),
				statusCode: http.StatusBadRequest,
				errMsg:     "start time must be before end time",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				q := make(url.Values)
				q.Set("start", tt.start)
				q.Set("end", tt.end)
				u := "/api/history/prices?" + q.Encode()

				req := httptest.NewRequest("GET", u, nil)
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, req)
				resp := w.Result()
				assert.Equal(t, tt.statusCode, resp.StatusCode)
				if tt.statusCode != http.StatusOK {
					var errResp struct {
						Error string `json:"error"`
					}
					require.NoError(t, json.NewDecoder(w.Body).Decode(&errResp))
					assert.Contains(t, errResp.Error, tt.errMsg)
				}
			})
		}
	})

	t.Run("Parse Dates Default", func(t *testing.T) {
		handler, mockS, _ := setupTestServer(t)
		req := httptest.NewRequest("GET", "/api/history/prices", nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		resp := w.Result()

		assert.Equal(t, http.StatusOK, resp.StatusCode)

		now := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
		assert.Equal(t, now, mockS.lastEnd)
		assert.Equal(t, now.Add(-24*time.Hour), mockS.lastStart)
	})

	t.Run("Validate 25 Hour Limit", func(t *testing.T) {
		handler, _, _ := setupTestServer(t)
		testTime := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)

		// 25 hours (e.g., daylight saving time fall-back day) is allowed
		q := make(url.Values)
		q.Set("start", testTime.Add(-25*time.Hour).Format(time.RFC3339))
		q.Set("end", testTime.Format(time.RFC3339))
		req := httptest.NewRequest("GET", "/api/history/prices?"+q.Encode(), nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Result().StatusCode)

		// Exceeding 25 hours is rejected
		q.Set("start", testTime.Add(-26*time.Hour).Format(time.RFC3339))
		req = httptest.NewRequest("GET", "/api/history/prices?"+q.Encode(), nil)
		w = httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		resp := w.Result()
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		var errResp struct {
			Error string `json:"error"`
		}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&errResp))
		assert.Contains(t, errResp.Error, "time range cannot exceed 25 hours")
	})

	t.Run("Fetch Prices Data", func(t *testing.T) {
		handler, mockS, _ := setupTestServer(t)
		now := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
		expectedPrices := []types.Price{
			{
				Provider:                      "test-provider",
				TSStart:                       now.Add(-30 * time.Minute),
				TSEnd:                         now,
				DollarsPerKWH:                 0.12,
				GridUseDollarsPerKWH:          0.05,
				GenerationCreditDollarsPerKWH: 0.08,
				SeparateGenerationCredit:      true,
			},
		}
		mockS.prices = expectedPrices
		mockS.err = nil

		start := now.Add(-time.Hour)
		end := now

		q := make(url.Values)
		q.Set("start", start.Format(time.RFC3339))
		q.Set("end", end.Format(time.RFC3339))
		u := "/api/history/prices?" + q.Encode()

		req := httptest.NewRequest("GET", u, nil)
		w := httptest.NewRecorder()

		handler.ServeHTTP(w, req)

		resp := w.Result()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		var prices []types.Price
		err := json.NewDecoder(resp.Body).Decode(&prices)
		require.NoError(t, err)
		if assert.Len(t, prices, 1) {
			assert.Equal(t, expectedPrices[0].Provider, prices[0].Provider)
			assert.Equal(t, expectedPrices[0].DollarsPerKWH, prices[0].DollarsPerKWH)
			assert.Equal(t, expectedPrices[0].GridUseDollarsPerKWH, prices[0].GridUseDollarsPerKWH)
			assert.Equal(t, expectedPrices[0].GenerationCreditDollarsPerKWH, prices[0].GenerationCreditDollarsPerKWH)
			assert.Equal(t, expectedPrices[0].SeparateGenerationCredit, prices[0].SeparateGenerationCredit)
		}

		assert.WithinDuration(t, start, mockS.lastStart, time.Second)
		assert.WithinDuration(t, end, mockS.lastEnd, time.Second)
	})

	t.Run("Fetch Prices Data Error", func(t *testing.T) {
		handler, mockS, _ := setupTestServer(t)
		now := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
		mockS.prices = nil
		mockS.err = fmt.Errorf("storage error")

		start := now.Add(-time.Hour)
		end := now

		q := make(url.Values)
		q.Set("start", start.Format(time.RFC3339))
		q.Set("end", end.Format(time.RFC3339))
		u := "/api/history/prices?" + q.Encode()

		req := httptest.NewRequest("GET", u, nil)
		w := httptest.NewRecorder()

		handler.ServeHTTP(w, req)

		resp := w.Result()
		require.Equal(t, http.StatusInternalServerError, resp.StatusCode)

		var errResp struct {
			Error string `json:"error"`
		}
		err := json.NewDecoder(resp.Body).Decode(&errResp)
		require.NoError(t, err)
		assert.Contains(t, errResp.Error, "failed to get prices")
	})

	t.Run("Cache Control Today", func(t *testing.T) {
		handler, _, _ := setupTestServer(t)
		now := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
		start := now.Add(-time.Hour)
		q := make(url.Values)
		q.Set("start", start.Format(time.RFC3339))
		q.Set("end", now.Format(time.RFC3339))
		u := "/api/history/prices?" + q.Encode()

		req := httptest.NewRequest("GET", u, nil)
		w := httptest.NewRecorder()

		handler.ServeHTTP(w, req)

		resp := w.Result()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, "private, max-age=60", resp.Header.Get("Cache-Control"))
	})

	t.Run("Cache Control Past", func(t *testing.T) {
		handler, _, _ := setupTestServer(t)
		now := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
		end := now.Add(-25 * time.Hour)
		start := end.Add(-time.Hour)

		q := make(url.Values)
		q.Set("start", start.Format(time.RFC3339))
		q.Set("end", end.Format(time.RFC3339))
		u := "/api/history/prices?" + q.Encode()

		req := httptest.NewRequest("GET", u, nil)
		w := httptest.NewRecorder()

		handler.ServeHTTP(w, req)

		resp := w.Result()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, "private, max-age=86400", resp.Header.Get("Cache-Control"))
	})
}

func TestHandleHistoryActions(t *testing.T) {
	t.Run("Parse Dates", func(t *testing.T) {
		handler, _, _ := setupTestServer(t)
		tests := []struct {
			name       string
			start      string
			end        string
			statusCode int
			errMsg     string
		}{
			{
				name:       "Invalid Start String",
				start:      "invalid",
				end:        time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC).Format(time.RFC3339),
				statusCode: http.StatusBadRequest,
				errMsg:     "invalid start time",
			},
			{
				name:       "Invalid End String",
				start:      time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC).Add(-time.Hour).Format(time.RFC3339),
				end:        "invalid",
				statusCode: http.StatusBadRequest,
				errMsg:     "invalid end time",
			},
			{
				name:       "End Before Start",
				start:      time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC).Format(time.RFC3339),
				end:        time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC).Add(-time.Hour).Format(time.RFC3339),
				statusCode: http.StatusBadRequest,
				errMsg:     "start time must be before end time",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				q := make(url.Values)
				q.Set("start", tt.start)
				q.Set("end", tt.end)
				u := "/api/history/actions?" + q.Encode()

				req := httptest.NewRequest("GET", u, nil)
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, req)
				resp := w.Result()
				assert.Equal(t, tt.statusCode, resp.StatusCode)
				if tt.statusCode != http.StatusOK {
					var errResp struct {
						Error string `json:"error"`
					}
					require.NoError(t, json.NewDecoder(w.Body).Decode(&errResp))
					assert.Contains(t, errResp.Error, tt.errMsg)
				}
			})
		}
	})

	t.Run("Parse Dates Default", func(t *testing.T) {
		handler, mockS, _ := setupTestServer(t)
		req := httptest.NewRequest("GET", "/api/history/actions", nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		resp := w.Result()

		assert.Equal(t, http.StatusOK, resp.StatusCode)

		now := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
		assert.Equal(t, now, mockS.lastEnd)
		assert.Equal(t, now.Add(-24*time.Hour), mockS.lastStart)
	})

	t.Run("Validate 25 Hour Limit", func(t *testing.T) {
		handler, _, _ := setupTestServer(t)
		testTime := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)

		// 25 hours (e.g., daylight saving time fall-back day) is allowed
		q := make(url.Values)
		q.Set("start", testTime.Add(-25*time.Hour).Format(time.RFC3339))
		q.Set("end", testTime.Format(time.RFC3339))
		req := httptest.NewRequest("GET", "/api/history/actions?"+q.Encode(), nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Result().StatusCode)

		// Exceeding 25 hours is rejected
		q.Set("start", testTime.Add(-26*time.Hour).Format(time.RFC3339))
		req = httptest.NewRequest("GET", "/api/history/actions?"+q.Encode(), nil)
		w = httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		resp := w.Result()
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		var errResp struct {
			Error string `json:"error"`
		}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&errResp))
		assert.Contains(t, errResp.Error, "time range cannot exceed 25 hours")
	})

	t.Run("Fetch Actions Data", func(t *testing.T) {
		handler, mockS, _ := setupTestServer(t)
		now := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
		expectedActions := []types.Action{
			{
				Timestamp:         now.Add(-30 * time.Minute),
				BatteryMode:       types.BatteryModeChargeAny,
				SolarMode:         types.SolarModeAny,
				TargetBatteryMode: types.BatteryModeStandby,
				TargetSolarMode:   types.SolarModeNoExport,
				Reason:            types.ActionReasonSufficientBattery,
				Description:       "Solar charging",
				DryRun:            true,
				Fault:             false,
				Failed:            false,
				Paused:            false,
				Error:             "",
			},
		}
		mockS.actions = expectedActions
		mockS.err = nil

		start := now.Add(-time.Hour)
		end := now

		q := make(url.Values)
		q.Set("start", start.Format(time.RFC3339))
		q.Set("end", end.Format(time.RFC3339))
		u := "/api/history/actions?" + q.Encode()

		req := httptest.NewRequest("GET", u, nil)
		w := httptest.NewRecorder()

		handler.ServeHTTP(w, req)

		resp := w.Result()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		var actions []types.Action
		err := json.NewDecoder(resp.Body).Decode(&actions)
		require.NoError(t, err)
		if assert.Len(t, actions, 1) {
			assert.Equal(t, expectedActions[0].BatteryMode, actions[0].BatteryMode)
			assert.Equal(t, expectedActions[0].SolarMode, actions[0].SolarMode)
			assert.Equal(t, expectedActions[0].TargetBatteryMode, actions[0].TargetBatteryMode) //nolint:staticcheck // verify deprecated field compatibility
			assert.Equal(t, expectedActions[0].TargetSolarMode, actions[0].TargetSolarMode)     //nolint:staticcheck // verify deprecated field compatibility
			assert.Equal(t, expectedActions[0].Reason, actions[0].Reason)
			assert.Equal(t, expectedActions[0].Description, actions[0].Description)
			assert.Equal(t, expectedActions[0].DryRun, actions[0].DryRun)
			assert.Equal(t, expectedActions[0].Fault, actions[0].Fault)
			assert.Equal(t, expectedActions[0].Failed, actions[0].Failed)
			assert.Equal(t, expectedActions[0].Paused, actions[0].Paused)
			assert.Equal(t, expectedActions[0].Error, actions[0].Error)
		}

		assert.WithinDuration(t, start, mockS.lastStart, time.Second)
		assert.WithinDuration(t, end, mockS.lastEnd, time.Second)
	})

	t.Run("Fetch Actions Data Error", func(t *testing.T) {
		handler, mockS, _ := setupTestServer(t)
		now := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
		mockS.actions = nil
		mockS.err = fmt.Errorf("storage error")

		start := now.Add(-time.Hour)
		end := now

		q := make(url.Values)
		q.Set("start", start.Format(time.RFC3339))
		q.Set("end", end.Format(time.RFC3339))
		u := "/api/history/actions?" + q.Encode()

		req := httptest.NewRequest("GET", u, nil)
		w := httptest.NewRecorder()

		handler.ServeHTTP(w, req)

		resp := w.Result()
		require.Equal(t, http.StatusInternalServerError, resp.StatusCode)

		var errResp struct {
			Error string `json:"error"`
		}
		err := json.NewDecoder(resp.Body).Decode(&errResp)
		require.NoError(t, err)
		assert.Contains(t, errResp.Error, "failed to get actions")
	})

	t.Run("Cache Control Today", func(t *testing.T) {
		handler, _, _ := setupTestServer(t)
		now := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
		start := now.Add(-time.Hour)
		q := make(url.Values)
		q.Set("start", start.Format(time.RFC3339))
		q.Set("end", now.Format(time.RFC3339))
		u := "/api/history/actions?" + q.Encode()

		req := httptest.NewRequest("GET", u, nil)
		w := httptest.NewRecorder()

		handler.ServeHTTP(w, req)

		resp := w.Result()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, "private, max-age=60", resp.Header.Get("Cache-Control"))
	})

	t.Run("Cache Control Past", func(t *testing.T) {
		handler, _, _ := setupTestServer(t)
		now := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
		end := now.Add(-25 * time.Hour)
		start := end.Add(-time.Hour)

		q := make(url.Values)
		q.Set("start", start.Format(time.RFC3339))
		q.Set("end", end.Format(time.RFC3339))
		u := "/api/history/actions?" + q.Encode()

		req := httptest.NewRequest("GET", u, nil)
		w := httptest.NewRecorder()

		handler.ServeHTTP(w, req)

		resp := w.Result()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, "private, max-age=86400", resp.Header.Get("Cache-Control"))
	})
}

func TestHandleHistoryActionsAndSavings(t *testing.T) {
	t.Run("Parse Dates", func(t *testing.T) {
		handler, _, _ := setupTestServer(t)
		tests := []struct {
			name       string
			start      string
			end        string
			statusCode int
			errMsg     string
		}{
			{
				name:       "Invalid Start String",
				start:      "invalid",
				end:        time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC).Format(time.RFC3339),
				statusCode: http.StatusBadRequest,
				errMsg:     "invalid start time",
			},
			{
				name:       "Invalid End String",
				start:      time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC).Add(-time.Hour).Format(time.RFC3339),
				end:        "invalid",
				statusCode: http.StatusBadRequest,
				errMsg:     "invalid end time",
			},
			{
				name:       "End Before Start",
				start:      time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC).Format(time.RFC3339),
				end:        time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC).Add(-time.Hour).Format(time.RFC3339),
				statusCode: http.StatusBadRequest,
				errMsg:     "start time must be before end time",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				q := make(url.Values)
				q.Set("start", tt.start)
				q.Set("end", tt.end)
				u := "/api/history/actionsAndSavings?" + q.Encode()

				req := httptest.NewRequest("GET", u, nil)
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, req)
				resp := w.Result()
				assert.Equal(t, tt.statusCode, resp.StatusCode)
				if tt.statusCode != http.StatusOK {
					var errResp struct {
						Error string `json:"error"`
					}
					require.NoError(t, json.NewDecoder(w.Body).Decode(&errResp))
					assert.Contains(t, errResp.Error, tt.errMsg)
				}
			})
		}
	})

	t.Run("Parse Dates Default", func(t *testing.T) {
		handler, mockS, mockSBase := setupTestServer(t)
		mockSBase.On("GetHistorySummaries", mock.Anything, types.SiteIDNone, mock.Anything, mock.Anything).Return([]types.HistorySummary{}, nil).Once()
		mockSBase.On("GetEnergyHistory", mock.Anything, types.SiteIDNone, mock.Anything, mock.Anything).Return([]types.DailyEnergyStats{}, nil).Once()

		req := httptest.NewRequest("GET", "/api/history/actionsAndSavings", nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		resp := w.Result()

		assert.Equal(t, http.StatusOK, resp.StatusCode)

		now := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
		assert.Equal(t, now, mockS.lastEnd)
		assert.Equal(t, now.Add(-24*time.Hour).AddDate(0, 0, -shadowWarmupLookbackDays), mockS.lastStart)
	})

	t.Run("Validate 25 Hour Limit", func(t *testing.T) {
		handler, _, mockSBase := setupTestServer(t)
		mockSBase.On("GetHistorySummaries", mock.Anything, types.SiteIDNone, mock.Anything, mock.Anything).Return([]types.HistorySummary{}, nil).Once()
		mockSBase.On("GetEnergyHistory", mock.Anything, types.SiteIDNone, mock.Anything, mock.Anything).Return([]types.DailyEnergyStats{}, nil).Once()
		testTime := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)

		// 25 hours (e.g., daylight saving time fall-back day) is allowed
		q := make(url.Values)
		q.Set("start", testTime.Add(-25*time.Hour).Format(time.RFC3339))
		q.Set("end", testTime.Format(time.RFC3339))
		req := httptest.NewRequest("GET", "/api/history/actionsAndSavings?"+q.Encode(), nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Result().StatusCode)

		// Exceeding 25 hours is rejected
		q.Set("start", testTime.Add(-26*time.Hour).Format(time.RFC3339))
		req = httptest.NewRequest("GET", "/api/history/actionsAndSavings?"+q.Encode(), nil)
		w = httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		resp := w.Result()
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		var errResp struct {
			Error string `json:"error"`
		}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&errResp))
		assert.Contains(t, errResp.Error, "time range cannot exceed 25 hours")
	})

	t.Run("Fetch Actions and Savings Data", func(t *testing.T) {
		handler, mockS, mockSBase := setupTestServer(t)
		now := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
		start := now.Add(-time.Hour)
		end := now

		// Mock actions and prices via fields in historyMockStorage.
		// Include a past action before lookbackStart (start - 24h) so hasBefore is true,
		// preventing the fallback query from duplicating actions.
		expectedActions := []types.Action{
			{
				Timestamp:    start.Add(-25 * time.Hour),
				BatteryMode:  types.BatteryModeStandby,
				SystemStatus: types.SystemStatus{BatteryCapacityKWH: 10.0},
			},
			{
				Timestamp:    now.Add(-30 * time.Minute),
				BatteryMode:  types.BatteryModeChargeAny,
				Reason:       types.ActionReasonSufficientBattery,
				Description:  "Solar charging",
				SystemStatus: types.SystemStatus{BatteryCapacityKWH: 10.0},
			},
		}
		mockS.actions = expectedActions
		mockS.prices = []types.Price{
			{TSStart: start, TSEnd: end, DollarsPerKWH: 0.10},
		}
		mockS.err = nil

		// Mock GetHistorySummaries & GetEnergyHistory on the embedded mockStorage
		mockSBase.On("GetHistorySummaries", mock.Anything, types.SiteIDNone, mock.Anything, mock.Anything).Return([]types.HistorySummary{}, nil).Once()
		mockSBase.On("GetEnergyHistory", mock.Anything, types.SiteIDNone, mock.Anything, mock.Anything).Return([]types.DailyEnergyStats{
			{
				TSDayStart: start,
				Hourly: []types.EnergyStats{
					{TSHourStart: start, HomeKWH: 10, GridImportKWH: 10},
				},
			},
		}, nil).Once()

		q := make(url.Values)
		q.Set("start", start.Format(time.RFC3339))
		q.Set("end", end.Format(time.RFC3339))
		u := "/api/history/actionsAndSavings?" + q.Encode()

		req := httptest.NewRequest("GET", u, nil)
		w := httptest.NewRecorder()

		handler.ServeHTTP(w, req)

		resp := w.Result()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		var res struct {
			Actions []types.Action     `json:"actions"`
			Savings types.SavingsStats `json:"savings"`
		}
		err := json.NewDecoder(resp.Body).Decode(&res)
		require.NoError(t, err)

		// Assert actions are returned and filtered correctly (the past action is filtered out)
		if assert.Len(t, res.Actions, 1) {
			assert.Equal(t, expectedActions[1].BatteryMode, res.Actions[0].BatteryMode)
		}

		// Assert savings statistics
		assert.Equal(t, 1.0, res.Savings.Cost) // 10 kWh * 0.10
		assert.Equal(t, 10.0, res.Savings.HomeUsed)
	})

	t.Run("Fetch Actions and Savings Data Error", func(t *testing.T) {
		handler, mockS, _ := setupTestServer(t)
		now := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
		start := now.Add(-time.Hour)
		end := now

		// Mock error via historyMockStorage field
		mockS.actions = nil
		mockS.prices = nil
		mockS.err = fmt.Errorf("storage error")

		q := make(url.Values)
		q.Set("start", start.Format(time.RFC3339))
		q.Set("end", end.Format(time.RFC3339))
		u := "/api/history/actionsAndSavings?" + q.Encode()

		req := httptest.NewRequest("GET", u, nil)
		w := httptest.NewRecorder()

		handler.ServeHTTP(w, req)

		resp := w.Result()
		require.Equal(t, http.StatusInternalServerError, resp.StatusCode)

		var errResp struct {
			Error string `json:"error"`
		}
		err := json.NewDecoder(resp.Body).Decode(&errResp)
		require.NoError(t, err)
		assert.Contains(t, errResp.Error, "failed to get savings")
	})

	t.Run("Fetch Actions and Savings Data ALL Sites", func(t *testing.T) {
		srv, priv := setupOIDCTest(t)
		defer srv.Close()
		provider, err := oidc.NewProvider(context.Background(), srv.URL)
		require.NoError(t, err)
		validToken := generateTestToken(t, srv.URL, priv, "user@example.com", "user-1")

		mockStore := &mockStorage{}
		mockUtilities := utility.NewMap(mockStore)
		start := time.Date(2026, 6, 5, 0, 0, 0, 0, time.UTC)
		nowTime := start.Add(12 * time.Hour)
		s := &Server{
			storage:        mockStore,
			utilities:      mockUtilities,
			nowFunc:        func() time.Time { return nowTime },
			featsEvaluator: feats.NewEvaluator(feats.Config{}),
			featsFetchedAt: nowTime,
			oidcAudiences:  map[string]string{"google": "test-audience"},
			oidcVerifiers: map[string]tokenVerifier{
				"google": provider.Verifier(&oidc.Config{ClientID: "test-audience"}).Verify,
			},
		}

		end := start.Add(24 * time.Hour).UTC()

		startQuery := start.AddDate(0, 0, -shadowWarmupLookbackDays)
		endQuery := end.AddDate(0, 0, nextDayValuationLookaheadDays)

		mockStore.On("GetUser", mock.Anything, "google:user-1").Return(types.User{
			ID:    "google:user-1",
			Email: "user@example.com",
			Sites: []types.UserSite{{ID: "site1"}, {ID: "site2"}},
		}, nil).Once()
		mockStore.On("GetSite", mock.Anything, "site1").Return(types.Site{
			ID:          "site1",
			Permissions: []types.SitePermissions{{UserID: "google:user-1"}},
		}, nil).Once()
		mockStore.On("GetSite", mock.Anything, "site2").Return(types.Site{
			ID:          "site2",
			Permissions: []types.SitePermissions{{UserID: "google:user-1"}},
		}, nil).Once()

		// Site 1 data
		mockStore.On("GetPriceHistory", mock.Anything, "site1", mock.MatchedBy(func(t time.Time) bool {
			return t.Equal(startQuery)
		}), mock.MatchedBy(func(t time.Time) bool {
			return t.Equal(endQuery)
		})).Return([]types.Price{
			{TSStart: start, TSEnd: start.Add(time.Hour), DollarsPerKWH: 0.10},
		}, nil)
		mockStore.On("GetHistorySummaries", mock.Anything, "site1", mock.Anything, mock.Anything).Return([]types.HistorySummary{}, nil)
		mockStore.On("GetEnergyHistory", mock.Anything, "site1", mock.Anything, mock.Anything).Return([]types.DailyEnergyStats{
			{TSDayStart: start, Hourly: []types.EnergyStats{{TSHourStart: start, HomeKWH: 10, GridImportKWH: 10}}},
		}, nil)
		mockStore.On("GetActionHistory", mock.Anything, "site1", mock.Anything, mock.Anything).Return([]types.Action{
			{Timestamp: start, SystemStatus: types.SystemStatus{BatteryCapacityKWH: 10.0}},
		}, nil)
		mockStore.On("GetSettings", mock.Anything, "site1").Return(types.Settings{}, types.CurrentSettingsVersion, time.Time{}, nil)

		// Site 2 data
		mockStore.On("GetPriceHistory", mock.Anything, "site2", mock.MatchedBy(func(t time.Time) bool {
			return t.Equal(startQuery)
		}), mock.MatchedBy(func(t time.Time) bool {
			return t.Equal(endQuery)
		})).Return([]types.Price{
			{TSStart: start, TSEnd: start.Add(time.Hour), DollarsPerKWH: 0.20},
		}, nil)
		mockStore.On("GetHistorySummaries", mock.Anything, "site2", mock.Anything, mock.Anything).Return([]types.HistorySummary{}, nil)
		mockStore.On("GetEnergyHistory", mock.Anything, "site2", mock.Anything, mock.Anything).Return([]types.DailyEnergyStats{
			{TSDayStart: start, Hourly: []types.EnergyStats{{TSHourStart: start, HomeKWH: 20, GridImportKWH: 20}}},
		}, nil)
		mockStore.On("GetActionHistory", mock.Anything, "site2", mock.Anything, mock.Anything).Return([]types.Action{
			{Timestamp: start, SystemStatus: types.SystemStatus{BatteryCapacityKWH: 10.0}},
		}, nil)
		mockStore.On("GetSettings", mock.Anything, "site2").Return(types.Settings{}, types.CurrentSettingsVersion, time.Time{}, nil)

		req := httptest.NewRequest("GET", "/api/history/actionsAndSavings?siteID=ALL&start="+start.Format(time.RFC3339)+"&end="+end.Format(time.RFC3339), nil)
		req.AddCookie(&http.Cookie{Name: authTokenCookie, Value: validToken})

		rr := httptest.NewRecorder()
		s.authMiddleware(http.HandlerFunc(s.handleHistoryActionsAndSavings)).ServeHTTP(rr, req)

		assert.Equal(t, http.StatusOK, rr.Code)

		var resp struct {
			Actions []types.Action     `json:"actions"`
			Savings types.SavingsStats `json:"savings"`
		}
		err = json.Unmarshal(rr.Body.Bytes(), &resp)
		require.NoError(t, err)

		// Site 1 cost: 10 * 0.10 = 1.00
		// Site 2 cost: 20 * 0.20 = 4.00
		// Total: 5.00
		assert.Equal(t, 5.00, resp.Savings.Cost)
		assert.Equal(t, 30.0, resp.Savings.HomeUsed) // 10 + 20
		assert.Empty(t, resp.Savings.HourlyDebugging)
		assert.Empty(t, resp.Actions) // siteID = ALL should not return actions
		mockStore.AssertExpectations(t)
	})

	t.Run("Fetch Actions and Savings Data ALL Sites Excludes Revoked Site", func(t *testing.T) {
		srv, priv := setupOIDCTest(t)
		defer srv.Close()
		provider, err := oidc.NewProvider(context.Background(), srv.URL)
		require.NoError(t, err)
		validToken := generateTestToken(t, srv.URL, priv, "user@example.com", "user-1")

		mockStore := &mockStorage{}
		mockUtilities := utility.NewMap(mockStore)
		start := time.Date(2026, 6, 5, 0, 0, 0, 0, time.UTC)
		end := start.Add(24 * time.Hour).UTC()
		nowTime := start.Add(12 * time.Hour)
		s := &Server{
			storage:        mockStore,
			utilities:      mockUtilities,
			nowFunc:        func() time.Time { return nowTime },
			featsEvaluator: feats.NewEvaluator(feats.Config{}),
			featsFetchedAt: nowTime,
			oidcAudiences:  map[string]string{"google": "test-audience"},
			oidcVerifiers: map[string]tokenVerifier{
				"google": provider.Verifier(&oidc.Config{ClientID: "test-audience"}).Verify,
			},
		}

		startQuery := start.AddDate(0, 0, -shadowWarmupLookbackDays)
		endQuery := end.AddDate(0, 0, nextDayValuationLookaheadDays)

		// User.Sites contains both "own-site" and "revoked-site",
		// while "revoked-site" Site.Permissions contains only "google:site-owner".
		mockStore.On("GetUser", mock.Anything, "google:user-1").Return(types.User{
			ID:    "google:user-1",
			Email: "user@example.com",
			Sites: []types.UserSite{{ID: "own-site"}, {ID: "revoked-site"}},
		}, nil).Twice()
		mockStore.On("GetSite", mock.Anything, "own-site").Return(types.Site{
			ID:          "own-site",
			Permissions: []types.SitePermissions{{UserID: "google:user-1"}},
		}, nil).Once()
		mockStore.On("GetSite", mock.Anything, "revoked-site").Return(types.Site{
			ID:          "revoked-site",
			Permissions: []types.SitePermissions{{UserID: "google:site-owner"}},
		}, nil).Twice()

		// own-site costs $1.00 (10 kWh * $0.10); revoked-site would cost $50.00 (100 kWh * $0.50) if queried
		mockStore.On("GetPriceHistory", mock.Anything, "own-site", mock.MatchedBy(func(t time.Time) bool {
			return t.Equal(startQuery)
		}), mock.MatchedBy(func(t time.Time) bool {
			return t.Equal(endQuery)
		})).Return([]types.Price{
			{TSStart: start, TSEnd: start.Add(time.Hour), DollarsPerKWH: 0.10},
		}, nil).Once()
		mockStore.On("GetHistorySummaries", mock.Anything, "own-site", mock.Anything, mock.Anything).Return([]types.HistorySummary{}, nil).Once()
		mockStore.On("GetEnergyHistory", mock.Anything, "own-site", mock.Anything, mock.Anything).Return([]types.DailyEnergyStats{
			{TSDayStart: start, Hourly: []types.EnergyStats{{TSHourStart: start, HomeKWH: 10, GridImportKWH: 10}}},
		}, nil).Once()
		mockStore.On("GetActionHistory", mock.Anything, "own-site", mock.Anything, mock.Anything).Return([]types.Action{
			{Timestamp: start, SystemStatus: types.SystemStatus{BatteryCapacityKWH: 10.0}},
		}, nil).Once()
		mockStore.On("GetSettings", mock.Anything, "own-site").Return(types.Settings{}, types.CurrentSettingsVersion, time.Time{}, nil).Once()

		handler := s.authMiddleware(http.HandlerFunc(s.handleHistoryActionsAndSavings))

		// 1. Direct request to ?siteID=revoked-site must return 403 Forbidden.
		directReq := httptest.NewRequest("GET", "/api/history/actionsAndSavings?siteID=revoked-site&start="+start.Format(time.RFC3339)+"&end="+end.Format(time.RFC3339), nil)
		directReq.AddCookie(&http.Cookie{Name: authTokenCookie, Value: validToken})
		directRR := httptest.NewRecorder()
		handler.ServeHTTP(directRR, directReq)
		assert.Equal(t, http.StatusForbidden, directRR.Code)

		// 2. GET /api/history/actionsAndSavings?siteID=ALL must exclude "revoked-site".
		allReq := httptest.NewRequest("GET", "/api/history/actionsAndSavings?siteID=ALL&start="+start.Format(time.RFC3339)+"&end="+end.Format(time.RFC3339), nil)
		allReq.AddCookie(&http.Cookie{Name: authTokenCookie, Value: validToken})
		allRR := httptest.NewRecorder()
		handler.ServeHTTP(allRR, allReq)
		require.Equal(t, http.StatusOK, allRR.Code)

		var resp struct {
			Actions []types.Action     `json:"actions"`
			Savings types.SavingsStats `json:"savings"`
		}
		require.NoError(t, json.Unmarshal(allRR.Body.Bytes(), &resp))
		assert.Equal(t, 1.00, resp.Savings.Cost)
		assert.Equal(t, 10.0, resp.Savings.HomeUsed)
		assert.Empty(t, resp.Actions)
		mockStore.AssertNotCalled(t, "GetSettings", mock.Anything, "revoked-site")
		mockStore.AssertExpectations(t)
	})

	t.Run("Fetch Actions and Savings Data ALL Sites Empty User Sites", func(t *testing.T) {
		srv, priv := setupOIDCTest(t)
		defer srv.Close()
		provider, err := oidc.NewProvider(context.Background(), srv.URL)
		require.NoError(t, err)
		validToken := generateTestToken(t, srv.URL, priv, "user@example.com", "user-empty")

		mockStore := &mockStorage{}
		mockUtilities := utility.NewMap(mockStore)
		start := time.Date(2026, 6, 5, 0, 0, 0, 0, time.UTC)
		end := start.Add(24 * time.Hour).UTC()
		nowTime := start.Add(12 * time.Hour)
		s := &Server{
			storage:        mockStore,
			utilities:      mockUtilities,
			nowFunc:        func() time.Time { return nowTime },
			featsEvaluator: feats.NewEvaluator(feats.Config{}),
			featsFetchedAt: nowTime,
			oidcAudiences:  map[string]string{"google": "test-audience"},
			oidcVerifiers: map[string]tokenVerifier{
				"google": provider.Verifier(&oidc.Config{ClientID: "test-audience"}).Verify,
			},
		}

		mockStore.On("GetUser", mock.Anything, "google:user-empty").Return(types.User{
			ID:    "google:user-empty",
			Email: "user@example.com",
			Sites: nil,
		}, nil).Once()

		req := httptest.NewRequest("GET", "/api/history/actionsAndSavings?siteID=ALL&start="+start.Format(time.RFC3339)+"&end="+end.Format(time.RFC3339), nil)
		req.AddCookie(&http.Cookie{Name: authTokenCookie, Value: validToken})
		rr := httptest.NewRecorder()
		s.authMiddleware(http.HandlerFunc(s.handleHistoryActionsAndSavings)).ServeHTTP(rr, req)

		require.Equal(t, http.StatusOK, rr.Code)
		var resp struct {
			Actions []types.Action     `json:"actions"`
			Savings types.SavingsStats `json:"savings"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
		assert.Equal(t, 0.0, resp.Savings.Cost)
		assert.Equal(t, 0.0, resp.Savings.HomeUsed)
		mockStore.AssertNotCalled(t, "GetSite", mock.Anything, mock.Anything)
		mockStore.AssertExpectations(t)
	})

	t.Run("SavingsPeriods Validation Errors", func(t *testing.T) {
		handler, _, _ := setupTestServer(t)
		base := time.Date(2026, 6, 5, 0, 0, 0, 0, time.UTC)
		end := base.Add(24 * time.Hour)

		t.Run("Malformed Pair", func(t *testing.T) {
			q := make(url.Values)
			q.Set("start", base.Format(time.RFC3339))
			q.Set("end", end.Format(time.RFC3339))
			q.Set("savingsPeriods", "invalid-pair")
			req := httptest.NewRequest("GET", "/api/history/actionsAndSavings?"+q.Encode(), nil)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "expected start,end")
		})

		t.Run("More Than 3 Periods", func(t *testing.T) {
			p1 := fmt.Sprintf("%s,%s", base.Format(time.RFC3339), end.Format(time.RFC3339))
			p2 := fmt.Sprintf("%s,%s", base.AddDate(0, 0, -1).Format(time.RFC3339), end.Format(time.RFC3339))
			p3 := fmt.Sprintf("%s,%s", base.AddDate(0, 0, -2).Format(time.RFC3339), end.Format(time.RFC3339))
			p4 := fmt.Sprintf("%s,%s", base.AddDate(0, 0, -3).Format(time.RFC3339), end.Format(time.RFC3339))
			q := make(url.Values)
			q.Set("start", base.Format(time.RFC3339))
			q.Set("end", end.Format(time.RFC3339))
			q.Set("savingsPeriods", fmt.Sprintf("%s;%s;%s;%s", p1, p2, p3, p4))
			req := httptest.NewRequest("GET", "/api/history/actionsAndSavings?"+q.Encode(), nil)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "cannot request more than 3 savings periods")
		})

		t.Run("Disjoint Periods", func(t *testing.T) {
			p1 := fmt.Sprintf("%s,%s", base.Format(time.RFC3339), end.Format(time.RFC3339))
			p2 := fmt.Sprintf("%s,%s", base.AddDate(0, 0, -5).Format(time.RFC3339), base.AddDate(0, 0, -4).Format(time.RFC3339))
			q := make(url.Values)
			q.Set("start", base.Format(time.RFC3339))
			q.Set("end", end.Format(time.RFC3339))
			q.Set("savingsPeriods", fmt.Sprintf("%s;%s", p1, p2))
			req := httptest.NewRequest("GET", "/api/history/actionsAndSavings?"+q.Encode(), nil)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "must be contiguous or nested")
		})

		t.Run("Range Exceeds 35 Days", func(t *testing.T) {
			p1 := fmt.Sprintf("%s,%s", base.AddDate(0, 0, -40).Format(time.RFC3339), end.Format(time.RFC3339))
			q := make(url.Values)
			q.Set("start", base.Format(time.RFC3339))
			q.Set("end", end.Format(time.RFC3339))
			q.Set("savingsPeriods", p1)
			req := httptest.NewRequest("GET", "/api/history/actionsAndSavings?"+q.Encode(), nil)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "cannot exceed 35 days")
		})
	})

	t.Run("Nested SavingsPeriods 1D 7D 30D", func(t *testing.T) {
		handler, mockS, mockSBase := setupTestServer(t)
		dayStart := time.Date(2026, 6, 5, 0, 0, 0, 0, time.UTC)
		dayEnd := dayStart.Add(24 * time.Hour)
		weekStart := dayEnd.AddDate(0, 0, -7)
		monthStart := dayEnd.AddDate(0, 0, -30)

		mockS.actions = []types.Action{
			{
				Timestamp:    dayStart.Add(6 * time.Hour),
				BatteryMode:  types.BatteryModeLoad,
				Reason:       types.ActionReasonDischargeAtPeak,
				SystemStatus: types.SystemStatus{BatteryCapacityKWH: 13.5},
			},
		}
		mockS.prices = []types.Price{
			{TSStart: monthStart.Add(time.Hour), TSEnd: monthStart.Add(2 * time.Hour), DollarsPerKWH: 0.20},
			{TSStart: weekStart.Add(time.Hour), TSEnd: weekStart.Add(2 * time.Hour), DollarsPerKWH: 0.20},
			{TSStart: dayStart.Add(time.Hour), TSEnd: dayStart.Add(2 * time.Hour), DollarsPerKWH: 0.20},
		}
		mockS.err = nil

		mockSBase.On("GetHistorySummaries", mock.Anything, types.SiteIDNone, mock.Anything, mock.Anything).Return([]types.HistorySummary{
			{
				Energy: []types.DailyEnergyStats{
					{
						TSDayStart: monthStart,
						Hourly: []types.EnergyStats{
							{TSHourStart: monthStart.Add(time.Hour), HomeKWH: 5, SolarKWH: 5, SolarToHomeKWH: 5},
						},
					},
					{
						TSDayStart: weekStart,
						Hourly: []types.EnergyStats{
							{TSHourStart: weekStart.Add(time.Hour), HomeKWH: 5, SolarKWH: 5, SolarToHomeKWH: 5},
						},
					},
				},
			},
		}, nil).Once()

		lookbackStart := monthStart.AddDate(0, 0, -shadowWarmupLookbackDays)
		fetchEnd := dayEnd.AddDate(0, 0, nextDayValuationLookaheadDays)
		mockSBase.On("GetEnergyHistory", mock.Anything, types.SiteIDNone, lookbackStart, monthStart).Return([]types.DailyEnergyStats{}, nil).Once()
		mockSBase.On("GetEnergyHistory", mock.Anything, types.SiteIDNone, weekStart.AddDate(0, 0, 1), fetchEnd).Return([]types.DailyEnergyStats{
			{
				TSDayStart: dayStart,
				Hourly: []types.EnergyStats{
					{TSHourStart: dayStart.Add(time.Hour), HomeKWH: 5, SolarKWH: 5, SolarToHomeKWH: 5},
				},
			},
		}, nil).Once()

		periodsParam := fmt.Sprintf("%s,%s;%s,%s;%s,%s",
			dayStart.Format(time.RFC3339), dayEnd.Format(time.RFC3339),
			weekStart.Format(time.RFC3339), dayEnd.Format(time.RFC3339),
			monthStart.Format(time.RFC3339), dayEnd.Format(time.RFC3339),
		)

		q := make(url.Values)
		q.Set("start", dayStart.Format(time.RFC3339))
		q.Set("end", dayEnd.Format(time.RFC3339))
		q.Set("savingsPeriods", periodsParam)

		req := httptest.NewRequest("GET", "/api/history/actionsAndSavings?"+q.Encode(), nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		var res struct {
			Actions        []types.Action       `json:"actions"`
			Savings        types.SavingsStats   `json:"savings"`
			SavingsPeriods []types.SavingsStats `json:"savingsPeriods"`
		}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&res))

		if assert.Len(t, res.Actions, 1) {
			assert.Equal(t, types.ActionReasonDischargeAtPeak, res.Actions[0].Reason)
		}
		if assert.Len(t, res.SavingsPeriods, 3) {
			// Day: 5 kWh * $0.20 = $1.00
			assert.InDelta(t, 1.00, res.SavingsPeriods[0].TotalSavingsDollars, 0.001)
			// Last 7D: Day + weekStart = 10 kWh * $0.20 = $2.00
			assert.InDelta(t, 2.00, res.SavingsPeriods[1].TotalSavingsDollars, 0.001)
			// Last 30D: Day + weekStart + monthStart = 15 kWh * $0.20 = $3.00
			assert.InDelta(t, 3.00, res.SavingsPeriods[2].TotalSavingsDollars, 0.001)
		}
		assert.InDelta(t, 1.00, res.Savings.TotalSavingsDollars, 0.001)
	})

	t.Run("Fetch Actions and Savings ALL Sites with SavingsPeriods", func(t *testing.T) {
		mockStore := &mockStorage{}
		mockUtilities := utility.NewMap(mockStore)
		dayStart := time.Date(2026, 6, 5, 0, 0, 0, 0, time.UTC)
		dayEnd := dayStart.Add(24 * time.Hour)
		weekStart := dayEnd.AddDate(0, 0, -7)
		s := &Server{
			storage:    mockStore,
			utilities:  mockUtilities,
			bypassAuth: true,
			nowFunc:    func() time.Time { return dayStart.Add(12 * time.Hour) },
		}

		for _, id := range []string{"site1", "site2"} {
			mockStore.On("GetSettings", mock.Anything, id).Return(types.Settings{MinBatterySOC: 20}, types.CurrentSettingsVersion, time.Time{}, nil)
			mockStore.On("GetPriceHistory", mock.Anything, id, mock.Anything, mock.Anything).Return([]types.Price{
				{TSStart: weekStart.Add(time.Hour), TSEnd: weekStart.Add(2 * time.Hour), DollarsPerKWH: 0.20},
				{TSStart: dayStart.Add(time.Hour), TSEnd: dayStart.Add(2 * time.Hour), DollarsPerKWH: 0.20},
			}, nil)
			mockStore.On("GetHistorySummaries", mock.Anything, id, mock.Anything, mock.Anything).Return([]types.HistorySummary{
				{
					Energy: []types.DailyEnergyStats{
						{
							TSDayStart: weekStart,
							Hourly: []types.EnergyStats{
								{TSHourStart: weekStart.Add(time.Hour), HomeKWH: 5, SolarKWH: 5, SolarToHomeKWH: 5},
							},
						},
					},
				},
			}, nil)
			mockStore.On("GetEnergyHistory", mock.Anything, id, mock.Anything, mock.Anything).Return([]types.DailyEnergyStats{
				{
					TSDayStart: dayStart,
					Hourly: []types.EnergyStats{
						{TSHourStart: dayStart.Add(time.Hour), HomeKWH: 5, SolarKWH: 5, SolarToHomeKWH: 5},
					},
				},
			}, nil)
			mockStore.On("GetActionHistory", mock.Anything, id, mock.Anything, mock.Anything).Return([]types.Action{
				{
					Timestamp:    dayStart.Add(time.Hour),
					SystemStatus: types.SystemStatus{BatteryCapacityKWH: 13.5},
				},
			}, nil)
		}

		periodsParam := fmt.Sprintf("%s,%s;%s,%s",
			dayStart.Format(time.RFC3339), dayEnd.Format(time.RFC3339),
			weekStart.Format(time.RFC3339), dayEnd.Format(time.RFC3339),
		)

		q := make(url.Values)
		q.Set("siteID", "ALL")
		q.Set("start", dayStart.Format(time.RFC3339))
		q.Set("end", dayEnd.Format(time.RFC3339))
		q.Set("savingsPeriods", periodsParam)

		req, _ := http.NewRequest("GET", "/api/history/actionsAndSavings?"+q.Encode(), nil)
		ctx := req.Context()
		ctx = context.WithValue(ctx, siteIDContextKey, SiteIDAll)
		ctx = context.WithValue(ctx, allUserSitesContextKey, []types.UserSite{{ID: "site1"}, {ID: "site2"}})
		req = req.WithContext(ctx)

		rr := httptest.NewRecorder()
		s.handleHistoryActionsAndSavings(rr, req)
		require.Equal(t, http.StatusOK, rr.Code)

		var resp struct {
			Actions        []types.Action       `json:"actions"`
			Savings        types.SavingsStats   `json:"savings"`
			SavingsPeriods []types.SavingsStats `json:"savingsPeriods"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
		assert.Empty(t, resp.Actions)
		if assert.Len(t, resp.SavingsPeriods, 2) {
			// Site 1 + Site 2 on Day: $1.00 + $1.00 = $2.00
			assert.InDelta(t, 2.00, resp.SavingsPeriods[0].TotalSavingsDollars, 0.001)
			// Site 1 + Site 2 on 7D: $2.00 + $2.00 = $4.00
			assert.InDelta(t, 4.00, resp.SavingsPeriods[1].TotalSavingsDollars, 0.001)
		}
		assert.InDelta(t, 2.00, resp.Savings.TotalSavingsDollars, 0.001)
	})

	t.Run("US Site Evening After UTC Midnight Emits Zero Warnings", func(t *testing.T) {
		chicagoLoc, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)

		// 2026-06-06 02:00 UTC is 2026-06-05 21:00 CDT (still Friday evening in Chicago)
		nowUTC := time.Date(2026, 6, 6, 2, 0, 0, 0, time.UTC)
		localToday := time.Date(2026, 6, 5, 0, 0, 0, 0, chicagoLoc)
		localYesterday := localToday.AddDate(0, 0, -1)
		dayEnd := localToday.AddDate(0, 0, 1)

		mockStore := &mockStorage{}
		mockStore.On("GetSettings", mock.Anything, types.SiteIDNone).Return(types.Settings{
			UtilityProvider: "test",
			MinBatterySOC:   20,
			ESSTimeZone:     chicagoLoc.String(),
			Location: &types.SiteLocation{
				Latitude:  41.8781,
				Longitude: -87.6298,
			},
		}, types.CurrentSettingsVersion, time.Time{}, nil).Once()

		mockStore.On("GetPriceHistory", mock.Anything, types.SiteIDNone, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: localYesterday.Add(12 * time.Hour), TSEnd: localYesterday.Add(13 * time.Hour), DollarsPerKWH: 0.20},
			{TSStart: localToday.Add(12 * time.Hour), TSEnd: localToday.Add(13 * time.Hour), DollarsPerKWH: 0.20},
		}, nil).Once()

		mockStore.On("GetActionHistory", mock.Anything, types.SiteIDNone, mock.Anything, mock.Anything).Return([]types.Action{
			{
				Timestamp:    localToday.Add(12 * time.Hour),
				SystemStatus: types.SystemStatus{BatteryCapacityKWH: 13.5, TimeLocation: chicagoLoc.String()},
			},
		}, nil).Once()

		// Frontend sends UTC ISO timestamps (toISOString) for the local day window
		expectedLookback := localToday.AddDate(0, 0, -shadowWarmupLookbackDays)
		expectedFetchEnd := dayEnd.AddDate(0, 0, nextDayValuationLookaheadDays)

		mockStore.On("GetHistorySummaries", mock.Anything, types.SiteIDNone, mock.MatchedBy(func(s time.Time) bool {
			return s.Equal(expectedLookback) && s.Location().String() == chicagoLoc.String()
		}), mock.MatchedBy(func(e time.Time) bool {
			return e.Equal(expectedFetchEnd)
		})).Return([]types.HistorySummary{
			{
				Energy: []types.DailyEnergyStats{
					{
						TSDayStart:   localYesterday.UTC(),
						TimeLocation: chicagoLoc.String(),
						Hourly:       []types.EnergyStats{{TSHourStart: localYesterday.Add(12 * time.Hour).UTC(), HomeKWH: 5, SolarKWH: 5, SolarToHomeKWH: 5}},
					},
				},
			},
		}, nil).Once()

		// Leading gap [expectedLookback, localYesterday) and trailing gap [localToday, expectedFetchEnd)
		mockStore.On("GetEnergyHistory", mock.Anything, types.SiteIDNone, expectedLookback, localYesterday).Return([]types.DailyEnergyStats{}, nil).Once()
		mockStore.On("GetEnergyHistory", mock.Anything, types.SiteIDNone, localToday, expectedFetchEnd).Return([]types.DailyEnergyStats{
			{
				TSDayStart:   localToday,
				TimeLocation: chicagoLoc.String(),
				Hourly:       []types.EnergyStats{{TSHourStart: localToday.Add(12 * time.Hour), HomeKWH: 5, SolarKWH: 5, SolarToHomeKWH: 5}},
			},
		}, nil).Once()

		mockU := &mockUtility{}
		mockU.On("ApplySettings", mock.Anything, mock.Anything).Return(nil)
		mockU.On("GetFuturePrices", mock.Anything).Return([]types.Price{}, nil)
		mockUtilities := utility.NewMap(mockStore)
		mockUtilities.SetProvider(types.SiteIDNone, mockU)

		srv := &Server{
			storage:    mockStore,
			utilities:  mockUtilities,
			bypassAuth: true,
			nowFunc:    func() time.Time { return nowUTC },
		}

		var warnBuf bytes.Buffer
		warnLogger := slog.New(slog.NewJSONHandler(&warnBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))

		q := make(url.Values)
		q.Set("start", localToday.UTC().Format(time.RFC3339))
		q.Set("end", dayEnd.UTC().Format(time.RFC3339))

		req := httptest.NewRequest("GET", "/api/history/actionsAndSavings?"+q.Encode(), nil)
		ctx := context.WithValue(req.Context(), siteIDContextKey, types.SiteIDNone)
		req = req.WithContext(log.With(ctx, warnLogger))
		rr := httptest.NewRecorder()

		srv.handleHistoryActionsAndSavings(rr, req)
		require.Equal(t, http.StatusOK, rr.Code)
		assert.Empty(t, warnBuf.String(), "must emit zero warnings during US evening hours after UTC midnight")

		var resp struct {
			Savings types.SavingsStats `json:"savings"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
		assert.InDelta(t, 1.00, resp.Savings.TotalSavingsDollars, 0.001)
		mockStore.AssertExpectations(t)
	})

	t.Run("Single Site ActionHistory Failure Returns 500 Without Cache-Control", func(t *testing.T) {
		mockStore := &mockStorage{}
		now := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
		pastStart := now.AddDate(0, 0, -2)
		pastEnd := pastStart.Add(24 * time.Hour)

		mockStore.On("GetSettings", mock.Anything, "site1").Return(types.Settings{}, types.CurrentSettingsVersion, time.Time{}, nil)
		mockStore.On("GetPriceHistory", mock.Anything, "site1", mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: pastStart, TSEnd: pastStart.Add(time.Hour), DollarsPerKWH: 0.15},
		}, nil)
		mockStore.On("GetHistorySummaries", mock.Anything, "site1", mock.Anything, mock.Anything).Return([]types.HistorySummary{}, nil)
		mockStore.On("GetEnergyHistory", mock.Anything, "site1", mock.Anything, mock.Anything).Return([]types.DailyEnergyStats{
			{TSDayStart: pastStart, Hourly: []types.EnergyStats{{TSHourStart: pastStart, HomeKWH: 5, GridImportKWH: 5}}},
		}, nil)
		mockStore.On("GetActionHistory", mock.Anything, "site1", mock.Anything, mock.Anything).Return([]types.Action(nil), fmt.Errorf("action history stream failed"))

		s := &Server{
			storage:    mockStore,
			utilities:  utility.NewMap(mockStore),
			bypassAuth: true,
			nowFunc:    func() time.Time { return now },
		}

		q := make(url.Values)
		q.Set("siteID", "site1")
		q.Set("start", pastStart.Format(time.RFC3339))
		q.Set("end", pastEnd.Format(time.RFC3339))
		req := httptest.NewRequest("GET", "/api/history/actionsAndSavings?"+q.Encode(), nil)
		req = req.WithContext(context.WithValue(req.Context(), siteIDContextKey, "site1"))
		rr := httptest.NewRecorder()

		s.handleHistoryActionsAndSavings(rr, req)
		assert.Equal(t, http.StatusInternalServerError, rr.Code)
		assert.Empty(t, rr.Header().Get("Cache-Control"))
		assert.Contains(t, rr.Body.String(), "failed to get savings")
	})

	t.Run("UsesActionSummariesToSkipHistoricalActionFetches", func(t *testing.T) {
		mockStore := &mockStorage{}
		now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
		todayStart := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
		todayEnd := todayStart.Add(24 * time.Hour)
		weekStart := todayStart.AddDate(0, 0, -6)
		lookbackStart := weekStart.AddDate(0, 0, -2) // 2 days warmup before weekStart

		// Populate HistorySummary.Energy and HistorySummary.Actions for prior days,
		// intentionally leaving a 1-day offline gap mid-window to verify we still
		// advance past latestSummaryActionDay instead of falling back to lookbackStart.
		var sumEnergy []types.DailyEnergyStats
		var sumActions []types.DailyActionSummary
		var prices []types.Price
		gapDay := weekStart.AddDate(0, 0, 1)
		for d := lookbackStart; d.Before(todayStart); d = d.AddDate(0, 0, 1) {
			prices = append(prices, types.Price{
				TSStart:       d.Add(10 * time.Hour),
				TSEnd:         d.Add(11 * time.Hour),
				DollarsPerKWH: 0.20,
			})
			if d.Equal(gapDay) {
				continue
			}
			sumEnergy = append(sumEnergy, types.DailyEnergyStats{
				TSDayStart: d,
				Hourly: []types.EnergyStats{
					{TSHourStart: d.Add(10 * time.Hour), HomeKWH: 2.0, GridImportKWH: 2.0, MinBatterySOC: 20, MaxBatterySOC: 20},
				},
			})
			sumActions = append(sumActions, types.DailyActionSummary{
				TSDayStart:         d,
				BaselineReserveSOC: 20,
				BatteryCapacityKWH: 13.5,
			})
		}
		prices = append(prices, types.Price{
			TSStart:       todayStart.Add(10 * time.Hour),
			TSEnd:         todayStart.Add(11 * time.Hour),
			DollarsPerKWH: 0.20,
		})

		mockStore.On("GetSettings", mock.Anything, "site1").Return(types.Settings{
			ESSTimeZone:   "UTC",
			MinBatterySOC: 20,
		}, types.CurrentSettingsVersion, time.Time{}, nil)
		mockStore.On("GetPriceHistory", mock.Anything, "site1", mock.Anything, mock.Anything).Return(prices, nil)
		mockStore.On("GetHistorySummaries", mock.Anything, "site1", mock.Anything, mock.Anything).Return([]types.HistorySummary{
			{
				TSMonthStart: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
				Energy:       sumEnergy,
				Actions:      sumActions,
			},
		}, nil)
		mockStore.On("GetEnergyHistory", mock.Anything, "site1", todayStart, mock.Anything).Return([]types.DailyEnergyStats{
			{
				TSDayStart: todayStart,
				Hourly: []types.EnergyStats{
					{TSHourStart: todayStart.Add(10 * time.Hour), HomeKWH: 1.5, GridImportKWH: 1.5, MinBatterySOC: 20, MaxBatterySOC: 20},
				},
			},
		}, nil)

		// Crucially, GetActionHistory must only be called starting at todayStart-1h (NOT lookbackStart!).
		mockStore.On("GetActionHistory", mock.Anything, "site1", todayStart.Add(-time.Hour), todayEnd).Return([]types.Action{
			{
				Timestamp:    todayStart.Add(10 * time.Hour),
				BatteryMode:  types.BatteryModeLoad,
				ReserveSOC:   20,
				SystemStatus: types.SystemStatus{BatteryCapacityKWH: 13.5, BatterySOC: 20},
			},
		}, nil).Once()

		s := &Server{
			storage:    mockStore,
			utilities:  utility.NewMap(mockStore),
			bypassAuth: true,
			nowFunc:    func() time.Time { return now },
		}

		q := make(url.Values)
		q.Set("siteID", "site1")
		q.Set("start", todayStart.Format(time.RFC3339))
		q.Set("end", todayEnd.Format(time.RFC3339))
		q.Set("savingsPeriods", fmt.Sprintf("%s,%s;%s,%s",
			todayStart.Format(time.RFC3339), todayEnd.Format(time.RFC3339),
			weekStart.Format(time.RFC3339), todayEnd.Format(time.RFC3339),
		))
		req := httptest.NewRequest("GET", "/api/history/actionsAndSavings?"+q.Encode(), nil)
		req = req.WithContext(context.WithValue(req.Context(), siteIDContextKey, "site1"))
		rr := httptest.NewRecorder()

		s.handleHistoryActionsAndSavings(rr, req)
		require.Equal(t, http.StatusOK, rr.Code)

		var resp struct {
			Actions        []types.Action       `json:"actions"`
			Savings        types.SavingsStats   `json:"savings"`
			SavingsPeriods []types.SavingsStats `json:"savingsPeriods"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
		assert.Len(t, resp.Actions, 1)
		if assert.Len(t, resp.SavingsPeriods, 2) {
			assert.InDelta(t, 1.5, resp.SavingsPeriods[0].HomeUsed, 0.01)
			assert.InDelta(t, 11.5, resp.SavingsPeriods[1].HomeUsed, 0.01) // 5 prior non-gap days * 2.0 + today 1.5
		}
		mockStore.AssertExpectations(t)
	})

	t.Run("SiteIDAllSkipsGetActionHistoryWhenFullySummarized", func(t *testing.T) {
		mockStore := &mockStorage{}
		now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
		pastStart := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
		pastEnd := pastStart.Add(24 * time.Hour)
		lookbackStart := pastStart.AddDate(0, 0, -2)

		var sumEnergy []types.DailyEnergyStats
		var sumActions []types.DailyActionSummary
		var prices []types.Price
		for d := lookbackStart; d.Before(pastEnd); d = d.AddDate(0, 0, 1) {
			sumEnergy = append(sumEnergy, types.DailyEnergyStats{
				TSDayStart: d,
				Hourly: []types.EnergyStats{
					{TSHourStart: d.Add(10 * time.Hour), HomeKWH: 2.0, GridImportKWH: 2.0, MinBatterySOC: 20, MaxBatterySOC: 20},
				},
			})
			// Vary capacity across days to also ensure deterministic selection of latest day's capacity.
			capKWH := 13.5
			if d.Equal(pastStart) {
				capKWH = 27.0
			}
			sumActions = append(sumActions, types.DailyActionSummary{
				TSDayStart:         d,
				BaselineReserveSOC: 20,
				BatteryCapacityKWH: capKWH,
			})
			prices = append(prices, types.Price{
				TSStart:       d.Add(10 * time.Hour),
				TSEnd:         d.Add(11 * time.Hour),
				DollarsPerKWH: 0.20,
			})
		}

		mockStore.On("GetSettings", mock.Anything, "site1").Return(types.Settings{
			ESSTimeZone:   "UTC",
			MinBatterySOC: 20,
		}, types.CurrentSettingsVersion, time.Time{}, nil)
		mockStore.On("GetPriceHistory", mock.Anything, "site1", mock.Anything, mock.Anything).Return(prices, nil)
		mockStore.On("GetHistorySummaries", mock.Anything, "site1", mock.Anything, mock.Anything).Return([]types.HistorySummary{
			{
				TSMonthStart: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
				Energy:       sumEnergy,
				Actions:      sumActions,
			},
		}, nil)
		mockStore.On("GetEnergyHistory", mock.Anything, "site1", mock.Anything, mock.Anything).Return([]types.DailyEnergyStats{}, nil).Maybe()

		s := &Server{
			storage:    mockStore,
			utilities:  utility.NewMap(mockStore),
			bypassAuth: true,
			nowFunc:    func() time.Time { return now },
		}

		q := make(url.Values)
		q.Set("siteID", SiteIDAll)
		q.Set("start", pastStart.Format(time.RFC3339))
		q.Set("end", pastEnd.Format(time.RFC3339))
		req := httptest.NewRequest("GET", "/api/history/actionsAndSavings?"+q.Encode(), nil)
		ctx := context.WithValue(req.Context(), siteIDContextKey, SiteIDAll)
		ctx = context.WithValue(ctx, allUserSitesContextKey, []types.UserSite{{ID: "site1"}})
		req = req.WithContext(ctx)
		rr := httptest.NewRecorder()

		s.handleHistoryActionsAndSavings(rr, req)
		require.Equal(t, http.StatusOK, rr.Code)
		mockStore.AssertNotCalled(t, "GetActionHistory", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		mockStore.AssertExpectations(t)
	})
}

func TestHandleHistoryEnergy(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		handler, mockS := setupTestEnergyServer(t)
		targetDate := "2023-10-27"
		d, err := time.Parse("2006-01-02", targetDate)
		require.NoError(t, err)

		mockS.On("GetSettings", mock.Anything, types.SiteIDNone).Return(types.Settings{
			ESSTimeZone: "UTC",
			Location: &types.SiteLocation{
				Latitude:  41.8781,
				Longitude: -87.6298,
			},
		}, types.CurrentSettingsVersion, time.Time{}, nil).Once()

		mockS.On("GetHistorySummaries", mock.Anything, types.SiteIDNone, mock.Anything, mock.Anything).Return([]types.HistorySummary{
			{
				Energy: []types.DailyEnergyStats{
					{TSDayStart: d, Hourly: []types.EnergyStats{{TSHourStart: d, SolarKWH: 5.2, MaxBatterySOC: 85.0}}},
				},
				Weather: []types.Weather{
					{
						TSDayStart: d,
						ForecastHours: []types.HourlyWeather{
							{TSHourStart: d, TemperatureC: 15, DNI: 500, DHI: 100},
						},
					},
				},
			},
		}, nil).Once()

		// Energy History (d+1 to d+2)
		mockS.On("GetEnergyHistory", mock.Anything, types.SiteIDNone, d.AddDate(0, 0, 1), d.AddDate(0, 0, 2)).Return([]types.DailyEnergyStats{}, nil).Once()

		// Weather (d+1 to d+3)
		mockS.On("GetWeather", mock.Anything, types.SiteIDNone, d.AddDate(0, 0, 1), d.AddDate(0, 0, 3)).Return([]types.Weather{}, nil).Once()

		req := httptest.NewRequest("GET", "/api/history/energy?date="+targetDate, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var res HistoryEnergyRes
		err = json.Unmarshal(w.Body.Bytes(), &res)
		require.NoError(t, err)

		if assert.Len(t, res.Energy, 1) {
			assert.Equal(t, 5.2, res.Energy[0].SolarKWH)
			assert.Equal(t, 85.0, res.Energy[0].MaxBatterySOC)
		}
		if assert.Len(t, res.Weather, 1) {
			assert.Equal(t, d.Unix(), res.Weather[0].TSHourStart.Unix())
		}
	})

	t.Run("Invalid Date", func(t *testing.T) {
		handler, _ := setupTestEnergyServer(t)
		req := httptest.NewRequest("GET", "/api/history/energy?date=invalid", nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "invalid date format")
	})

	t.Run("Energy Cache Control Today", func(t *testing.T) {
		handler, mockS := setupTestEnergyServer(t)
		// End time is now, which overlaps with the current day, meaning cache should be short (5 mins)
		now := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
		targetDate := now.Format("2006-01-02")
		today := truncateDay(now)

		mockS.On("GetSettings", mock.Anything, types.SiteIDNone).Return(types.Settings{
			ESSTimeZone: "UTC",
			Location: &types.SiteLocation{
				Latitude:  41.8781,
				Longitude: -87.6298,
			},
		}, types.CurrentSettingsVersion, time.Time{}, nil).Once()

		mockS.On("GetHistorySummaries", mock.Anything, types.SiteIDNone, mock.Anything, mock.Anything).Return([]types.HistorySummary{
			{
				Energy: []types.DailyEnergyStats{
					{
						TSDayStart: today,
						Hourly: []types.EnergyStats{
							{TSHourStart: today, SolarKWH: 5.2, MaxBatterySOC: 85.0},
						},
					},
				},
				Weather: []types.Weather{
					{
						ForecastHours: []types.HourlyWeather{
							{TSHourStart: today, TemperatureC: 15, DNI: 500, DHI: 100},
						},
					},
				},
			},
		}, nil).Once()

		mockS.On("GetEnergyHistory", mock.Anything, types.SiteIDNone, today.AddDate(0, 0, 1), today.AddDate(0, 0, 2)).Return([]types.DailyEnergyStats{}, nil).Once()

		mockS.On("GetWeather", mock.Anything, types.SiteIDNone, today.AddDate(0, 0, 1), today.AddDate(0, 0, 3)).Return([]types.Weather{}, nil).Once()

		req := httptest.NewRequest("GET", "/api/history/energy?date="+targetDate, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "private, max-age=300", w.Header().Get("Cache-Control"))
	})

	t.Run("Energy Cache Control Past", func(t *testing.T) {
		handler, mockS := setupTestEnergyServer(t)
		// End time is in the past, so data is final and can be cached longer (24 hrs)
		past := time.Date(2026, 6, 3, 12, 0, 0, 0, time.UTC)
		targetDate := past.Format("2006-01-02")
		d, err := time.Parse("2006-01-02", targetDate)
		require.NoError(t, err)
		dUTC := d.UTC()

		mockS.On("GetSettings", mock.Anything, types.SiteIDNone).Return(types.Settings{
			ESSTimeZone: "UTC",
			Location: &types.SiteLocation{
				Latitude:  41.8781,
				Longitude: -87.6298,
			},
		}, types.CurrentSettingsVersion, time.Time{}, nil).Once()

		mockS.On("GetHistorySummaries", mock.Anything, types.SiteIDNone, mock.Anything, mock.Anything).Return([]types.HistorySummary{
			{
				Energy: []types.DailyEnergyStats{
					{
						TSDayStart: dUTC,
						Hourly:     []types.EnergyStats{{TSHourStart: dUTC, SolarKWH: 5.2, MaxBatterySOC: 85.0}},
					},
				},
				Weather: []types.Weather{
					{
						ForecastHours: []types.HourlyWeather{
							{TSHourStart: dUTC, TemperatureC: 15, DNI: 500, DHI: 100},
						},
					},
				},
			},
		}, nil).Once()

		mockS.On("GetEnergyHistory", mock.Anything, types.SiteIDNone, dUTC.AddDate(0, 0, 1), dUTC.AddDate(0, 0, 2)).Return([]types.DailyEnergyStats{}, nil).Once()

		mockS.On("GetWeather", mock.Anything, types.SiteIDNone, dUTC.AddDate(0, 0, 1), dUTC.AddDate(0, 0, 3)).Return([]types.Weather{}, nil).Once()

		req := httptest.NewRequest("GET", "/api/history/energy?date="+targetDate, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "private, max-age=86400", w.Header().Get("Cache-Control"))
	})

	t.Run("NoDataLeakage", func(t *testing.T) {
		handler, mockS := setupTestEnergyServer(t)
		targetDate := "2026-06-05" // Friday
		d, err := time.Parse("2006-01-02", targetDate)
		require.NoError(t, err)

		mockS.On("GetSettings", mock.Anything, types.SiteIDNone).Return(types.Settings{
			ESSTimeZone: "UTC",
			Location: &types.SiteLocation{
				Latitude:  41.8781,
				Longitude: -87.6298,
			},
		}, types.CurrentSettingsVersion, time.Time{}, nil).Once()

		// Prior Friday (May 29) has load 1.0, Target Friday (June 5) has load 10.0
		priorFriday := d.AddDate(0, 0, -7)

		mockS.On("GetHistorySummaries", mock.Anything, types.SiteIDNone, mock.Anything, mock.Anything).Return([]types.HistorySummary{
			{
				Energy: []types.DailyEnergyStats{
					{
						TSDayStart: priorFriday,
						Hourly: []types.EnergyStats{
							{TSHourStart: priorFriday.Add(12 * time.Hour), HomeKWH: 1.0},
						},
					},
					{
						TSDayStart: d,
						Hourly: []types.EnergyStats{
							{TSHourStart: d.Add(12 * time.Hour), HomeKWH: 10.0},
						},
					},
				},
				Weather: []types.Weather{
					{
						TSDayStart: d,
						ForecastHours: []types.HourlyWeather{
							{TSHourStart: d.Add(12 * time.Hour), TemperatureC: 15, DNI: 500, DHI: 100},
						},
					},
				},
			},
		}, nil).Once()

		// Energy History (d+1 to d+2)
		mockS.On("GetEnergyHistory", mock.Anything, types.SiteIDNone, d.AddDate(0, 0, 1), d.AddDate(0, 0, 2)).Return([]types.DailyEnergyStats{}, nil).Once()

		// Weather (d+1 to d+3)
		mockS.On("GetWeather", mock.Anything, types.SiteIDNone, d.AddDate(0, 0, 1), d.AddDate(0, 0, 3)).Return([]types.Weather{}, nil).Once()

		req := httptest.NewRequest("GET", "/api/history/energy?date="+targetDate, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var res HistoryEnergyRes
		err = json.Unmarshal(w.Body.Bytes(), &res)
		require.NoError(t, err)

		// If the leak is fixed, June 5th's load of 10.0 KWH is excluded.
		// The predicted load for hour 12 should be 1.0 KWH (from May 29th) rather than 5.5 KWH.
		if assert.Len(t, res.Weather, 1) {
			assert.InDelta(t, 1.0, res.Weather[0].ImprovedHomeLoad, 0.001)
		}
	})

	t.Run("US Site Evening After UTC Midnight Resolves Site Timezone With Zero Warnings", func(t *testing.T) {
		chicagoLoc, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)

		// 2026-06-06 02:00 UTC is 2026-06-05 21:00 CDT: 2026-06-05 is still local today!
		nowUTC := time.Date(2026, 6, 6, 2, 0, 0, 0, time.UTC)
		localToday := time.Date(2026, 6, 5, 0, 0, 0, 0, chicagoLoc)
		localYesterday := localToday.AddDate(0, 0, -1)

		mockS := &mockStorage{}
		mockS.On("GetFeatureConfig", mock.Anything, "production").Return(feats.Config{}, time.Time{}, nil).Maybe()
		mockS.On("GetSettings", mock.Anything, types.SiteIDNone).Return(types.Settings{
			ESSTimeZone: chicagoLoc.String(),
			Location: &types.SiteLocation{
				Latitude:  41.8781,
				Longitude: -87.6298,
			},
		}, types.CurrentSettingsVersion, time.Time{}, nil).Once()

		expectedStart := localToday.AddDate(0, 0, -forecastHistoryDays)
		expectedEnd := localToday.AddDate(0, 0, 1)

		mockS.On("GetHistorySummaries", mock.Anything, types.SiteIDNone, mock.MatchedBy(func(s time.Time) bool {
			return s.Equal(expectedStart) && s.Location().String() == chicagoLoc.String()
		}), mock.MatchedBy(func(e time.Time) bool {
			return e.Equal(expectedEnd)
		})).Return([]types.HistorySummary{
			{
				Energy: []types.DailyEnergyStats{
					{
						TSDayStart:   localYesterday.UTC(),
						TimeLocation: chicagoLoc.String(),
						Hourly:       []types.EnergyStats{{TSHourStart: localYesterday.Add(12 * time.Hour).UTC(), HomeKWH: 2.0}},
					},
				},
				Weather: []types.Weather{
					{
						TSDayStart:    localYesterday.UTC(),
						TimeLocation:  chicagoLoc.String(),
						ForecastHours: []types.HourlyWeather{{TSHourStart: localYesterday.Add(12 * time.Hour).UTC(), TemperatureC: 20}},
					},
				},
			},
		}, nil).Once()

		// Because localYesterday is archived and localToday is still in progress, unsummarized fetch starts at localToday
		// and emits zero behind-schedule warnings.
		mockS.On("GetEnergyHistory", mock.Anything, types.SiteIDNone, localToday, expectedEnd.AddDate(0, 0, 1)).Return([]types.DailyEnergyStats{
			{
				TSDayStart:   localToday,
				TimeLocation: chicagoLoc.String(),
				Hourly:       []types.EnergyStats{{TSHourStart: localToday.Add(20 * time.Hour), SolarKWH: 1.5, HomeKWH: 3.0}},
			},
		}, nil).Once()
		mockS.On("GetWeather", mock.Anything, types.SiteIDNone, localToday, expectedEnd.AddDate(0, 0, 2)).Return([]types.Weather{
			{
				TSDayStart:    localToday,
				TimeLocation:  chicagoLoc.String(),
				ForecastHours: []types.HourlyWeather{{TSHourStart: localToday.Add(20 * time.Hour), TemperatureC: 24, DNI: 100}},
			},
		}, nil).Once()

		srv := &Server{
			storage:            mockS,
			bypassAuth:         true,
			controller:         controller.NewController(),
			generalRateLimit:   rate.Every(time.Minute / 30),
			generalBurst:       30,
			sensitiveRateLimit: rate.Every(time.Minute / 5),
			sensitiveBurst:     5,
			nowFunc:            func() time.Time { return nowUTC },
		}

		var warnBuf bytes.Buffer
		warnLogger := slog.New(slog.NewJSONHandler(&warnBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))

		req := httptest.NewRequest("GET", "/api/history/energy?date=2026-06-05", nil)
		ctx := context.WithValue(req.Context(), siteIDContextKey, types.SiteIDNone)
		req = req.WithContext(log.With(ctx, warnLogger))
		w := httptest.NewRecorder()

		srv.handleHistoryEnergy(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "private, max-age=300", w.Header().Get("Cache-Control"), "local today must use short 5-minute cache even after UTC midnight")
		assert.Empty(t, warnBuf.String(), "must emit zero behind warnings during US evening hours after UTC midnight")

		var res HistoryEnergyRes
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &res))
		assert.Len(t, res.Energy, 1)
		assert.Len(t, res.Weather, 1)
		mockS.AssertExpectations(t)
	})

	t.Run("LoadModelMatchesEnergyModelAndPreservesSolar", func(t *testing.T) {
		handler, mockS := setupTestEnergyServer(t)
		targetDate := "2026-06-04"
		d, err := time.Parse("2006-01-02", targetDate)
		require.NoError(t, err)

		siteLoc := types.SiteLocation{
			Latitude:  41.88,
			Longitude: -87.63,
		}
		settings := types.Settings{
			ESSTimeZone: "UTC",
			Location:    &siteLoc,
		}
		mockS.On("GetSettings", mock.Anything, types.SiteIDNone).Return(settings, types.CurrentSettingsVersion, time.Time{}, nil).Once()

		var energyDays []types.DailyEnergyStats
		var weatherDays []types.Weather
		var priorEnergy []types.EnergyStats
		for offset := -10; offset <= 0; offset++ {
			dayStart := d.AddDate(0, 0, offset)
			var dayHourly []types.EnergyStats
			var forecastHours []types.HourlyWeather
			for h := 0; h < 24; h++ {
				ts := dayStart.Add(time.Duration(h) * time.Hour)
				var solar, dni, dhi float64
				if h >= 14 && h <= 21 { // daytime in Chicago (UTC hours 14..21)
					solar = 5.4
					dni = 700.0
					dhi = 120.0
				}
				st := types.EnergyStats{
					TSHourStart:   ts,
					TimeLocation:  "UTC",
					HomeKWH:       1.4 + 0.2*float64(h%6),
					SolarKWH:      solar,
					GridExportKWH: max(0.0, solar-1.8),
					MaxBatterySOC: 80.0,
				}
				dayHourly = append(dayHourly, st)
				if offset < 0 {
					priorEnergy = append(priorEnergy, st)
				}
				forecastHours = append(forecastHours, types.HourlyWeather{
					TSHourStart:  ts,
					TemperatureC: 24.0,
					DNI:          dni,
					DHI:          dhi,
				})
			}
			energyDays = append(energyDays, types.DailyEnergyStats{
				TSDayStart:   dayStart,
				TimeLocation: "UTC",
				Hourly:       dayHourly,
			})
			weatherDays = append(weatherDays, types.Weather{
				TSDayStart:    dayStart,
				TimeLocation:  "UTC",
				Latitude:      siteLoc.Latitude,
				Longitude:     siteLoc.Longitude,
				ForecastHours: forecastHours,
			})
		}

		mockS.On("GetHistorySummaries", mock.Anything, types.SiteIDNone, mock.Anything, mock.Anything).Return([]types.HistorySummary{
			{
				Energy:  energyDays,
				Weather: weatherDays,
			},
		}, nil).Once()
		mockS.On("GetEnergyHistory", mock.Anything, types.SiteIDNone, d.AddDate(0, 0, 1), d.AddDate(0, 0, 2)).Return([]types.DailyEnergyStats{}, nil).Once()
		mockS.On("GetWeather", mock.Anything, types.SiteIDNone, d.AddDate(0, 0, 1), d.AddDate(0, 0, 3)).Return([]types.Weather{}, nil).Once()

		req := httptest.NewRequest("GET", "/api/history/energy?date="+targetDate, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		var res HistoryEnergyRes
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &res))

		ctrl := controller.NewController()
		fullModel, _, _, _ := ctrl.BuildHourlyEnergyModel(context.Background(), d, priorEnergy, weatherDays, settings)
		loadModel := ctrl.BuildHourlyLoadModel(context.Background(), d, priorEnergy, weatherDays, settings)
		require.Len(t, loadModel, 24)

		if assert.Len(t, res.Weather, 24) {
			hasPositiveSolar := false
			for h := 0; h < 24; h++ {
				assert.Equal(t, fullModel[h].AvgHomeLoadKWH, loadModel[h].AvgHomeLoadKWH)
				assert.InDelta(t, fullModel[h].AvgHomeLoadKWH, res.Weather[h].ImprovedHomeLoad, 1e-9)
				if res.Weather[h].ImprovedSolarGeneration > 0 {
					hasPositiveSolar = true
				}
			}
			assert.True(t, hasPositiveSolar, "expected ImprovedSolarGeneration to remain populated from CalculateWeatherSolar")
		}
	})
}
