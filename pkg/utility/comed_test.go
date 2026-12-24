package utility

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/storage/storagemock"
	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestComEd(t *testing.T) {
	t.Run("GetPeriods returns nil nil", func(t *testing.T) {
		s := &SiteFees{}
		periods, err := s.GetPeriods(context.Background())
		require.NoError(t, err)
		assert.Nil(t, periods)
	})

	t.Run("GetCurrentPrice Parsing", func(t *testing.T) {
		// Mock server returning a sample response
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Return JSON mimicking ComEd 5-min feed
			// Two entries in the same hour: 2.0 and 3.0 -> Average 2.5
			// timestamps: 1706227200000 (00:00), 1706227500000 (00:05)
			response := `[
			{"millisUTC":"1706227500000","price":"2.0"},
			{"millisUTC":"1706227800000","price":"3.0"}
		]`
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(response))
		}))
		defer ts.Close()

		c := newBaseComEdHourly(nil)
		c.apiURL = ts.URL
		c.client = ts.Client()

		ctx := context.Background()
		price, err := c.GetCurrentPrice(ctx)
		require.NoError(t, err)

		assert.Equal(t, 0.025, price.DollarsPerKWH) // 2.5 cents = 0.025 dollars

		// Takes timestamp of the hour start
		// 1706227200000 is 2024-01-26 00:00:00 UTC
		// CT is UTC-6 (Standard) or UTC-5 (Daylight). Jan is Standard (UTC-6).
		// So 2024-01-25 18:00:00 CT.
		expectedTime := time.UnixMilli(1706227200000).In(ctLocation)
		assert.Equal(t, expectedTime, price.TSStart)
	})

	t.Run("Caching", func(t *testing.T) {
		requests := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests++
			_, _ = w.Write([]byte(`[{"millisUTC":"1706227200000","price":"2.0"}]`))
		}))
		defer ts.Close()

		c := newBaseComEdHourly(nil)
		c.apiURL = ts.URL
		c.client = ts.Client()
		c.nowFunc = func() time.Time { return time.UnixMilli(1706227200000).Add(5 * time.Minute) }

		// First call
		_, err := c.GetCurrentPrice(context.Background())
		require.NoError(t, err)
		assert.Equal(t, 1, requests)

		// Second call (immediate)
		_, err = c.GetCurrentPrice(context.Background())
		require.NoError(t, err)
		assert.Equal(t, 1, requests, "expected cached response")
	})

	t.Run("Concurrency singleflight", func(t *testing.T) {
		requests := 0
		doneCh := make(chan struct{})

		// The mock server will block until we signal it to continue, ensuring that
		// concurrent requests definitely overlap in time.
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests++
			<-doneCh
			_, _ = w.Write([]byte(`[{"millisUTC":"1706227200000","price":"2.0"}]`))
		}))
		defer ts.Close()

		c := newBaseComEdHourly(nil)
		c.apiURL = ts.URL
		c.client = ts.Client()

		// Run multiple concurrent requests
		numGoroutines := 5
		type result struct {
			price types.Price
			err   error
		}
		resCh := make(chan result, numGoroutines)

		for i := 0; i < numGoroutines; i++ {
			go func() {
				price, err := c.GetCurrentPrice(context.Background())
				resCh <- result{price: price, err: err}
			}()
		}

		// Give them a moment to start and block on the mock server
		time.Sleep(100 * time.Millisecond)

		// Close doneCh to unblock the mock server handler
		close(doneCh)

		// Collect results
		for i := 0; i < numGoroutines; i++ {
			res := <-resCh
			require.NoError(t, res.err)
			assert.Equal(t, 0.02, res.price.DollarsPerKWH)
		}

		assert.Equal(t, 1, requests, "expected only 1 request to the API due to singleflight")
	})

	t.Run("GetFuturePrices No PJM", func(t *testing.T) {
		c := newBaseComEdHourly(nil)
		c.apiURL = "http://example.com" // irrelevant
		c.client = &http.Client{}

		prices, err := c.GetFuturePrices(context.Background())
		require.NoError(t, err)
		assert.Nil(t, prices)
	})

	t.Run("GetFuturePrices PJM Mock", func(t *testing.T) {
		// PJM prices are filtered to be after the current hour
		now := time.Now().In(etLocation).Truncate(time.Hour)
		time1 := now.Add(time.Hour)
		time2 := now.Add(2 * time.Hour)

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/da_hrl_lmps" {
				t.Errorf("expected path /api/v1/da_hrl_lmps, got %s", r.URL.Path)
			}
			if r.Header.Get("Ocp-Apim-Subscription-Key") != "test-key" {
				t.Errorf("missing or wrong api key header")
			}

			// Valid response captured from actual API
			response := fmt.Sprintf(`[
				{
					"datetime_beginning_ept": "%s",
					"total_lmp_da": 34.999970
				},
				{
					"datetime_beginning_ept": "%s",
					"total_lmp_da": 19.775851
				}
			]`, time1.Format("2006-01-02T15:04:05"), time2.Format("2006-01-02T15:04:05"))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(response))
		}))
		defer ts.Close()

		c := newBaseComEdHourly(nil)
		c.pjmAPIKey = "test-key"
		c.pjmAPIURL = ts.URL + "/api/v1/da_hrl_lmps" // Mock server address
		c.client = ts.Client()

		prices, err := c.GetFuturePrices(context.Background())
		require.NoError(t, err)
		require.Len(t, prices, 2)

		// Verification
		// Item 1: 00:00 EPT. 34.999970 $/MWh -> 0.03499997 $/kWh
		// 0.03499997 $/kWh x (1.0124 * 1.0002 * 1.0406) -> 0.03687996331265578 $/kWh
		assert.InDelta(t, 0.03687996331265578, prices[0].DollarsPerKWH, 0.0000001)

		// Time check
		assert.Equal(t, time1.Unix(), prices[0].TSStart.Unix())
		assert.Equal(t, time1.Add(time.Hour).Unix(), prices[0].TSEnd.Unix())
		assert.Equal(t, ctLocation, prices[0].TSStart.Location())
		assert.Equal(t, ctLocation, prices[0].TSEnd.Location())
	})

	t.Run("Integration Real API", func(t *testing.T) {
		if testing.Short() {
			t.Skip("skipping live ComEd API integration test in short mode")
		}
		if os.Getenv("RATERUDDER_LIVE_API_TESTS") != "1" {
			t.Skip("skipping live ComEd API integration test: set RATERUDDER_LIVE_API_TESTS=1 to run")
		}

		c := newBaseComEdHourly(nil)
		c.apiURL = "https://hourlypricing.comed.com/api?"
		c.client = &http.Client{Timeout: 10 * time.Second}

		price, err := retryLiveAPIIntegration(t, "comed", func() (types.Price, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			return c.GetCurrentPrice(ctx)
		})
		require.NoError(t, err)

		// Basic sanity checks
		assert.False(t, price.TSStart.IsZero())
	})

	t.Run("GetConfirmedPrices", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			now := time.Now().UTC()

			makeEntry := func(t time.Time, price string) string {
				ms := t.UnixMilli()
				return fmt.Sprintf(`{"millisUTC":"%d","price":"%s"}`, ms, price)
			}

			var entries []string

			// 1. Valid Past Hour (2 hours ago) - 12 entries
			// 0, 5, 10, ..., 55 minutes past the hour = 12 entries
			validStart := now.Add(-2 * time.Hour).Truncate(time.Hour)
			for i := 0; i < 12; i++ {
				t := validStart.Add(time.Duration(i*5) * time.Minute)
				entries = append(entries, makeEntry(t, "2.0"))
			}

			// 2. Partial Past Hour (3 hours ago) - 10 entries
			// Missing two entries but includes the 55-min one to pass duration check
			partialStart := now.Add(-3 * time.Hour).Truncate(time.Hour)
			for i := 0; i < 9; i++ {
				t := partialStart.Add(time.Duration(i*5) * time.Minute)
				entries = append(entries, makeEntry(t, "3.0"))
			}
			entries = append(entries, makeEntry(partialStart.Add(55*time.Minute), "3.0"))

			// 3. Almost Full Past Hour (4 hours ago) - 11 entries
			// Missing one entry but includes the 55-min one to pass duration check
			almostFullStart := now.Add(-4 * time.Hour).Truncate(time.Hour)
			for i := 0; i < 10; i++ {
				t := almostFullStart.Add(time.Duration(i*5) * time.Minute)
				entries = append(entries, makeEntry(t, "5.0"))
			}
			entries = append(entries, makeEntry(almostFullStart.Add(55*time.Minute), "5.0"))

			// 4. Future Hour (1 hour ahead) - 12 entries
			// Should be ignored even if full because it's in the future
			futureStart := now.Add(1 * time.Hour).Truncate(time.Hour)
			for i := 0; i < 12; i++ {
				t := futureStart.Add(time.Duration(i*5) * time.Minute)
				entries = append(entries, makeEntry(t, "4.0"))
			}

			jsonStr := fmt.Sprintf("[%s]", strings.Join(entries, ","))

			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(jsonStr))
		}))
		defer ts.Close()

		c := newBaseComEdHourly(nil)
		c.apiURL = ts.URL
		c.client = ts.Client()

		ctx := context.Background()
		now := time.Now()
		// Request broad range covering everything
		prices, err := c.GetConfirmedPrices(ctx, now.AddDate(0, 0, -1), now.AddDate(0, 0, 1))
		require.NoError(t, err)

		// Assertions:
		// - Future (1h ahead) should be ignored.
		// - Partial (3h ago) should be accepted (has 10).
		// - Valid (2h ago) should be accepted (has 12).
		// - Almost Full (4h ago) should be accepted (has 11).
		assert.Len(t, prices, 3)

		// Sort prices by time to make identification easier
		sort.Slice(prices, func(i, j int) bool {
			return prices[i].TSStart.Before(prices[j].TSStart)
		})

		// 4h ago (Almost Full)
		assert.InDelta(t, 0.05, prices[0].DollarsPerKWH, 0.0001)
		assert.Equal(t, now.Add(-4*time.Hour).Truncate(time.Hour).Unix(), prices[0].TSStart.Unix())

		// 3h ago (Partial)
		assert.InDelta(t, 0.03, prices[1].DollarsPerKWH, 0.0001)
		assert.Equal(t, now.Add(-3*time.Hour).Truncate(time.Hour).Unix(), prices[1].TSStart.Unix())

		// 2h ago (Valid)
		assert.InDelta(t, 0.02, prices[2].DollarsPerKWH, 0.0001)
		assert.Equal(t, now.Add(-2*time.Hour).Truncate(time.Hour).Unix(), prices[2].TSStart.Unix())
	})

	t.Run("DB Caching", func(t *testing.T) {
		m := &storagemock.MockDatabase{}
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`[{"millisUTC":"1706227200000","price":"2.0"}]`))
		}))
		defer ts.Close()

		c := configuredComEdHourly(m)
		c.apiURL = ts.URL
		c.client = ts.Client()

		ctx := context.Background()
		start := time.UnixMilli(1706227200000).In(ctLocation)
		end := start.Add(time.Hour)
		c.nowFunc = func() time.Time { return start.Add(4 * time.Hour) }

		// 1. Test GetConfirmedPrices - DB Empty -> API -> DB Upsert
		m.On("GetUtilityPrices", mock.Anything, "comed", start, end).Return([]types.PriceState{}, nil).Once()
		m.On("UpsertUtilityPrices", mock.Anything, "comed", mock.MatchedBy(func(p []types.PriceState) bool {
			return len(p) == 1 && p[0].Price.DollarsPerKWH == 0.02
		}), 0).Return(nil).Once()

		prices, err := c.GetConfirmedPrices(ctx, start, end)
		require.NoError(t, err)
		assert.Len(t, prices, 1)
		m.AssertExpectations(t)

		// 2. Test GetConfirmedPrices - DB Full
		// Clear memory cache to force DB check
		c.cache.ClearPartition("")
		m.On("GetUtilityPrices", mock.Anything, "comed", start, end).Return([]types.PriceState{
			{Price: prices[0], Confirmed: true, TSUpdated: time.Now()},
		}, nil)

		prices2, err := c.GetConfirmedPrices(ctx, start, end)
		require.NoError(t, err)
		assert.Len(t, prices2, 1)
		assert.Equal(t, prices[0].DollarsPerKWH, prices2[0].DollarsPerKWH)
		m.AssertExpectations(t)

		// 3. Test GetConfirmedPrices - Memory Cache
		// No GetUtilityPrices call expected
		prices3, err := c.GetConfirmedPrices(ctx, start, end)
		require.NoError(t, err)
		assert.Len(t, prices3, 1)
		assert.Equal(t, prices[0].DollarsPerKWH, prices3[0].DollarsPerKWH)
		m.AssertExpectations(t)

		// 4. Test GetConfirmedPrices - Partial Memory Cache
		// 1 hour in cache, fetch 2 hours
		end2 := start.Add(2 * time.Hour)
		c.cache.ClearPartition("")
		c.cache.StoreMemory("", []types.PriceState{{Price: prices[0], Confirmed: true}})

		// DB mock should start from `start.Add(time.Hour)`
		m.On("GetUtilityPrices", mock.Anything, "comed", start.Add(time.Hour), end2).Return([]types.PriceState{
			{Price: types.Price{TSStart: start.Add(time.Hour), DollarsPerKWH: 0.05}, Confirmed: true, TSUpdated: time.Now()},
		}, nil)

		prices4, err := c.GetConfirmedPrices(ctx, start, end2)
		require.NoError(t, err)
		assert.Len(t, prices4, 2)
		assert.Equal(t, prices[0].DollarsPerKWH, prices4[0].DollarsPerKWH)
		assert.Equal(t, 0.05, prices4[1].DollarsPerKWH)
		m.AssertExpectations(t)
	})

	t.Run("GetConfirmedPrices Future Window Cache Hits Across 10 Polls", func(t *testing.T) {
		m := &storagemock.MockDatabase{}
		baseNow := time.Date(2026, time.October, 7, 14, 25, 10, 0, ctLocation)
		currentNow := baseNow
		syncStart := baseNow.Truncate(time.Hour).Add(-2 * time.Hour) // 12:00 CT
		clampedEnd := baseNow.Truncate(time.Hour)                    // 14:00 CT

		var httpCalls atomic.Int32
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpCalls.Add(1)
			var entries []string
			for i := 0; i < 12; i++ {
				t1 := syncStart.Add(time.Duration(i*5) * time.Minute)
				entries = append(entries, fmt.Sprintf(`{"millisUTC":"%d","price":"2.0"}`, t1.UnixMilli()))
				t2 := syncStart.Add(time.Hour + time.Duration(i*5)*time.Minute)
				entries = append(entries, fmt.Sprintf(`{"millisUTC":"%d","price":"3.0"}`, t2.UnixMilli()))
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("[" + strings.Join(entries, ",") + "]"))
		}))
		defer ts.Close()

		c := configuredComEdHourly(m)
		c.apiURL = ts.URL
		c.client = ts.Client()
		c.nowFunc = func() time.Time { return currentNow }

		m.On("GetUtilityPrices", mock.Anything, "comed", syncStart, clampedEnd).Return([]types.PriceState{}, nil).Once()
		m.On("UpsertUtilityPrices", mock.Anything, "comed", mock.MatchedBy(func(p []types.PriceState) bool {
			return len(p) == 2 && p[0].Confirmed && p[1].Confirmed
		}), 0).Return(nil).Once()

		ctx := context.Background()
		for i := 0; i < 10; i++ {
			currentNow = baseNow.Add(time.Duration(i) * time.Second)
			prices, err := c.GetConfirmedPrices(ctx, syncStart, currentNow.Add(12*time.Hour))
			require.NoError(t, err)
			if assert.Len(t, prices, 2) {
				assert.InDelta(t, 0.02, prices[0].DollarsPerKWH, 1e-6)
				assert.InDelta(t, 0.03, prices[1].DollarsPerKWH, 1e-6)
			}
		}

		assert.Equal(t, int32(1), httpCalls.Load(), "expected 1 HTTP call and 9 memory hits across 10 now+12h polls")
		m.AssertExpectations(t)
	})

	t.Run("GetConfirmedPrices Concurrent Workers Distinct Seconds Singleflight", func(t *testing.T) {
		baseNow := time.Date(2026, time.October, 7, 14, 25, 10, 0, ctLocation)
		syncStart := baseNow.Truncate(time.Hour).Add(-time.Hour) // 13:00 CT

		var httpCalls atomic.Int32
		startedCh := make(chan struct{})
		releaseCh := make(chan struct{})
		var startOnce sync.Once

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpCalls.Add(1)
			startOnce.Do(func() { close(startedCh) })
			<-releaseCh

			var entries []string
			for i := 0; i < 12; i++ {
				sampleTS := syncStart.Add(time.Duration(i*5) * time.Minute)
				entries = append(entries, fmt.Sprintf(`{"millisUTC":"%d","price":"4.0"}`, sampleTS.UnixMilli()))
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("[" + strings.Join(entries, ",") + "]"))
		}))
		defer ts.Close()

		c := newBaseComEdHourly(nil)
		c.apiURL = ts.URL
		c.client = ts.Client()
		c.nowFunc = func() time.Time { return baseNow }

		const workers = 5
		type workerResult struct {
			prices []types.Price
			err    error
		}
		resCh := make(chan workerResult, workers)

		for i := 0; i < workers; i++ {
			workerIdx := i
			go func() {
				// Each worker runs at a distinct second offset (and alternates UTC vs CT locations)
				workerStart := syncStart.Add(time.Duration(workerIdx) * time.Second)
				workerEnd := baseNow.Add(time.Duration(workerIdx)*time.Second + 12*time.Hour)
				if workerIdx%2 == 1 {
					workerStart = workerStart.UTC()
					workerEnd = workerEnd.UTC()
				}
				prices, err := c.GetConfirmedPrices(context.Background(), workerStart, workerEnd)
				resCh <- workerResult{prices: prices, err: err}
			}()
		}

		<-startedCh
		time.Sleep(50 * time.Millisecond)
		close(releaseCh)

		for i := 0; i < workers; i++ {
			res := <-resCh
			require.NoError(t, res.err)
			if assert.Len(t, res.prices, 1) {
				assert.InDelta(t, 0.04, res.prices[0].DollarsPerKWH, 1e-6)
				assert.Equal(t, syncStart.Unix(), res.prices[0].TSStart.Unix())
			}
		}

		assert.Equal(t, int32(1), httpCalls.Load(), "expected 5 concurrent workers across distinct seconds to share 1 singleflight fetch")
	})

	t.Run("GetConfirmedPrices Five Minute Horizon Clamping And Empty Range", func(t *testing.T) {
		m := &storagemock.MockDatabase{}
		// At 14:04:30 CT, hour 13:00-14:00 ended < 5 minutes ago, so clamped end is 13:00 CT
		nowBeforeBuffer := time.Date(2026, time.October, 7, 14, 4, 30, 0, ctLocation)
		hour13 := time.Date(2026, time.October, 7, 13, 0, 0, 0, ctLocation)

		var httpCalls atomic.Int32
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))
		}))
		defer ts.Close()

		c := configuredComEdHourly(m)
		c.apiURL = ts.URL
		c.client = ts.Client()
		c.nowFunc = func() time.Time { return nowBeforeBuffer }

		prices, err := c.GetConfirmedPrices(context.Background(), hour13, nowBeforeBuffer.Add(12*time.Hour))
		require.NoError(t, err)
		assert.Empty(t, prices)
		assert.Equal(t, int32(0), httpCalls.Load())
		m.AssertNotCalled(t, "GetUtilityPrices")
	})

	t.Run("GetConfirmedPrices Requires Every Hour In Range Confirmed In DB", func(t *testing.T) {
		m := &storagemock.MockDatabase{}
		nowCT := time.Date(2026, time.October, 7, 14, 25, 0, 0, ctLocation)
		hour12 := time.Date(2026, time.October, 7, 12, 0, 0, 0, ctLocation)
		hour13 := hour12.Add(time.Hour)
		hour14 := hour13.Add(time.Hour)

		var httpCalls atomic.Int32
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpCalls.Add(1)
			var entries []string
			for i := 0; i < 12; i++ {
				sampleTS := hour13.Add(time.Duration(i*5) * time.Minute)
				entries = append(entries, fmt.Sprintf(`{"millisUTC":"%d","price":"5.0"}`, sampleTS.UnixMilli()))
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("[" + strings.Join(entries, ",") + "]"))
		}))
		defer ts.Close()

		c := configuredComEdHourly(m)
		c.apiURL = ts.URL
		c.client = ts.Client()
		c.nowFunc = func() time.Time { return nowCT }

		// DB only has hour 12 confirmed and is missing hour 13 completely
		m.On("GetUtilityPrices", mock.Anything, "comed", hour12, hour14).Return([]types.PriceState{
			{
				Price:     types.Price{Provider: "comed_besh", TSStart: hour12, TSEnd: hour13, DollarsPerKWH: 0.02},
				Confirmed: true,
				TSUpdated: nowCT.Add(-time.Hour),
			},
		}, nil).Once()
		m.On("UpsertUtilityPrices", mock.Anything, "comed", mock.MatchedBy(func(p []types.PriceState) bool {
			return len(p) == 1 && p[0].TSStart.Equal(hour13) && p[0].Confirmed
		}), 0).Return(nil).Once()

		prices, err := c.GetConfirmedPrices(context.Background(), hour12, nowCT.Add(12*time.Hour))
		require.NoError(t, err)
		if assert.Len(t, prices, 2) {
			assert.InDelta(t, 0.02, prices[0].DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.05, prices[1].DollarsPerKWH, 1e-6)
		}
		assert.Equal(t, int32(1), httpCalls.Load())
		m.AssertExpectations(t)
	})

	t.Run("GetConfirmedPrices Two Minute Cooldown For Unconfirmed Past Hour", func(t *testing.T) {
		m := &storagemock.MockDatabase{}
		currentNow := time.Date(2026, time.October, 7, 14, 10, 0, 0, ctLocation)
		hour12 := time.Date(2026, time.October, 7, 12, 0, 0, 0, ctLocation)
		hour13 := hour12.Add(time.Hour)
		hour14 := hour13.Add(time.Hour)

		var httpCalls atomic.Int32
		var fullSamples atomic.Bool
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpCalls.Add(1)
			var entries []string
			for i := 0; i < 12; i++ {
				t12 := hour12.Add(time.Duration(i*5) * time.Minute)
				entries = append(entries, fmt.Sprintf(`{"millisUTC":"%d","price":"2.0"}`, t12.UnixMilli()))
			}
			sampleCount13 := 10
			if fullSamples.Load() {
				sampleCount13 = 12
			}
			for i := 0; i < sampleCount13; i++ {
				t13 := hour13.Add(time.Duration(i*5) * time.Minute)
				entries = append(entries, fmt.Sprintf(`{"millisUTC":"%d","price":"6.0"}`, t13.UnixMilli()))
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("[" + strings.Join(entries, ",") + "]"))
		}))
		defer ts.Close()

		c := configuredComEdHourly(m)
		c.apiURL = ts.URL
		c.client = ts.Client()
		c.nowFunc = func() time.Time { return currentNow }

		m.On("GetUtilityPrices", mock.Anything, "comed", hour12, hour14).Return([]types.PriceState{}, nil).Once()
		var firstUpsert []types.PriceState
		m.On("UpsertUtilityPrices", mock.Anything, "comed", mock.Anything, 0).Run(func(args mock.Arguments) {
			firstUpsert = args.Get(2).([]types.PriceState)
		}).Return(nil).Once()

		ctx := context.Background()
		// 1. Initial poll at 14:10:00 confirms hour 12, leaves hour 13 unconfirmed (10 < 12 samples)
		prices1, err := c.GetConfirmedPrices(ctx, hour12, currentNow.Add(12*time.Hour))
		require.NoError(t, err)
		require.Len(t, prices1, 1)
		assert.Equal(t, int32(1), httpCalls.Load())

		// 2. Repeated polls within 2 minutes skip ComEd API and DB calls
		for _, offset := range []time.Duration{15 * time.Second, 45 * time.Second, 90 * time.Second, 119 * time.Second} {
			currentNow = time.Date(2026, time.October, 7, 14, 10, 0, 0, ctLocation).Add(offset)
			pricesRetry, retryErr := c.GetConfirmedPrices(ctx, hour12, currentNow.Add(12*time.Hour))
			require.NoError(t, retryErr)
			assert.Len(t, pricesRetry, 1)
		}
		assert.Equal(t, int32(1), httpCalls.Load(), "expected repeated fetches within 2 minutes to be skipped")

		// 3. A cold instance reading the fresh unconfirmed DB state within 2 minutes also skips API fetch
		cCold := configuredComEdHourly(m)
		cCold.apiURL = ts.URL
		cCold.client = ts.Client()
		cCold.nowFunc = func() time.Time { return currentNow }
		m.On("GetUtilityPrices", mock.Anything, "comed", hour12, hour14).Return(firstUpsert, nil).Once()
		coldPrices, err := cCold.GetConfirmedPrices(ctx, hour12, currentNow.Add(12*time.Hour))
		require.NoError(t, err)
		assert.Len(t, coldPrices, 1)
		assert.Equal(t, int32(1), httpCalls.Load(), "expected cold instance within 2-minute DB cooldown to skip API fetch")

		// 4. After 2 minutes elapse and remaining samples arrive, hour 13 is fetched and confirmed
		fullSamples.Store(true)
		currentNow = time.Date(2026, time.October, 7, 14, 12, 1, 0, ctLocation)
		m.On("GetUtilityPrices", mock.Anything, "comed", hour13, hour14).Return(firstUpsert[1:], nil).Once()
		m.On("UpsertUtilityPrices", mock.Anything, "comed", mock.MatchedBy(func(p []types.PriceState) bool {
			return len(p) == 1 && p[0].TSStart.Equal(hour13) && p[0].Confirmed
		}), 0).Return(nil).Once()

		pricesAfterCooldown, err := c.GetConfirmedPrices(ctx, hour12, currentNow.Add(12*time.Hour))
		require.NoError(t, err)
		if assert.Len(t, pricesAfterCooldown, 2) {
			assert.InDelta(t, 0.02, pricesAfterCooldown[0].DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06, pricesAfterCooldown[1].DollarsPerKWH, 1e-6)
		}
		assert.Equal(t, int32(2), httpCalls.Load())
		m.AssertExpectations(t)
	})

	t.Run("GetConfirmedPrices Historical Replay Full Past Range", func(t *testing.T) {
		nowCT := time.Date(2026, time.October, 10, 14, 25, 0, 0, ctLocation)
		// Mirrors cmd/replayplan/main.go: GetConfirmedPrices(ctx, hourStart, tomorrowEnd.Add(2*time.Hour))
		replayDay := time.Date(2026, time.October, 5, 0, 0, 0, 0, ctLocation)
		replayEnd := replayDay.AddDate(0, 0, 2).Add(2 * time.Hour) // 50 hours, all preceding nowCT

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var entries []string
			for h := replayDay; h.Before(replayEnd); h = h.Add(time.Hour) {
				for i := 0; i < 12; i++ {
					sampleTS := h.Add(time.Duration(i*5) * time.Minute)
					entries = append(entries, fmt.Sprintf(`{"millisUTC":"%d","price":"2.5"}`, sampleTS.UnixMilli()))
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("[" + strings.Join(entries, ",") + "]"))
		}))
		defer ts.Close()

		c := newBaseComEdHourly(nil)
		c.apiURL = ts.URL
		c.client = ts.Client()
		c.nowFunc = func() time.Time { return nowCT }

		prices, err := c.GetConfirmedPrices(context.Background(), replayDay, replayEnd)
		require.NoError(t, err)
		assert.Len(t, prices, 50)
	})

	t.Run("GetFuturePrices DB Caching", func(t *testing.T) {
		m := &storagemock.MockDatabase{}
		now := time.Now().In(ctLocation)
		futureEpt := now.Add(24 * time.Hour).Format("2006-01-02T15:04:05")

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = fmt.Fprintf(w, `[{"datetime_beginning_ept":"%s","total_lmp_da":10.0}]`, futureEpt)
		}))
		defer ts.Close()

		c := configuredComEdHourly(m)
		c.pjmAPIURL = ts.URL
		c.pjmAPIKey = "dummy" // Ensure logic isn't skipped
		c.client = ts.Client()

		ctx := context.Background()

		m.On("GetUtilityPrices", mock.Anything, "comed", now.Truncate(time.Hour).Add(-time.Hour), now.Truncate(time.Hour).Add(48*time.Hour)).Return([]types.PriceState{
			{Price: types.Price{TSStart: now, DollarsPerKWH: 0.0105009}, Confirmed: false, TSUpdated: time.Now()}, // Using a stable price for test
		}, nil).Once()
		m.On("UpsertUtilityPrices", mock.Anything, "comed", mock.MatchedBy(func(p []types.PriceState) bool {
			return len(p) > 0
		}), 0).Return(nil).Once()

		futures, err := c.GetFuturePrices(ctx)
		require.NoError(t, err)
		assert.NotEmpty(t, futures)
		m.AssertExpectations(t)

		// 2. DB Full ( >= 11 ) -> Use DB
		// Clear memory cache to force DB check
		c.cache.ClearPartition("")
		c.cache.ClearCooldown("future")

		var dbPrices []types.PriceState
		for i := 0; i < 11; i++ {
			dbPrices = append(dbPrices, types.PriceState{
				Price:     types.Price{TSStart: now.Truncate(time.Hour).Add(time.Duration(i+1) * time.Hour), DollarsPerKWH: 0.05},
				Confirmed: false,
				TSUpdated: time.Now(),
			})
		}
		m.On("GetUtilityPrices", mock.Anything, "comed", now.Truncate(time.Hour).Add(-time.Hour), now.Truncate(time.Hour).Add(48*time.Hour)).Return(dbPrices, nil).Once()

		futures2, err := c.GetFuturePrices(ctx)
		require.NoError(t, err)
		assert.Len(t, futures2, 11)
		assert.Equal(t, 0.05, futures2[0].DollarsPerKWH)
		m.AssertExpectations(t)
	})

	t.Run("GetFuturePrices Memory Caching", func(t *testing.T) {
		m := &storagemock.MockDatabase{}
		c := configuredComEdHourly(m)
		c.pjmAPIKey = "dummy"

		now := time.Now().In(ctLocation).Truncate(time.Hour)
		var prices []types.Price
		for i := 0; i < 11; i++ {
			prices = append(prices, types.Price{
				TSStart:       now.Add(time.Duration(i+1) * time.Hour),
				DollarsPerKWH: 0.10,
			})
		}

		c.cache.StoreMemory("", pricesToStates(prices, false, time.Now()))
		c.cache.MarkCooldown("future")
		c.recordRecentPriceStates([]types.PriceState{
			{Price: types.Price{TSStart: now.Add(-time.Hour), DollarsPerKWH: 0.10}, Confirmed: true, TSUpdated: time.Now()},
			{Price: types.Price{TSStart: now, DollarsPerKWH: 0.10}, Confirmed: false, TSUpdated: time.Now()},
		})

		// GetFuturePrices should return from memory without calling DB when recentPriceStates are also cached
		ctx := context.Background()
		futures, err := c.GetFuturePrices(ctx)
		require.NoError(t, err)
		assert.Len(t, futures, 12)
		assert.Equal(t, 0.10, futures[0].DollarsPerKWH)

		// Assert no DB calls were made
		m.AssertNotCalled(t, "GetUtilityPrices")
	})

	t.Run("GetFuturePrices Hybrid Caching", func(t *testing.T) {
		m := &storagemock.MockDatabase{}
		c := configuredComEdHourly(m)
		c.pjmAPIKey = "dummy"

		// Use a fixed time for stability
		loc := ctLocation
		now := time.Now().In(loc).Truncate(time.Hour)
		nowHour := now

		// 1. Setup memory cache with 5 prices starting from now
		var cachedPrices []types.Price
		for i := 0; i < 5; i++ {
			pStart := nowHour.Add(time.Duration(i) * time.Hour)
			cachedPrices = append(cachedPrices, types.Price{
				TSStart:       pStart,
				TSEnd:         pStart.Add(time.Hour),
				DollarsPerKWH: 0.10,
			})
		}
		c.cache.StoreMemory("", pricesToStates(cachedPrices, false, now))

		// 2. Expect DB query to start AFTER the cached prices (at the 6th hour)
		// latestFutureHour is nowHour + 4h, so dbStart is nowHour + 5h
		expectedDBStart := nowHour.Add(5 * time.Hour)

		// Setup DB with 6 more prices
		var dbPrices []types.PriceState
		for i := 0; i < 6; i++ {
			pStart := expectedDBStart.Add(time.Duration(i) * time.Hour)
			dbPrices = append(dbPrices, types.PriceState{
				Price: types.Price{
					TSStart:       pStart,
					TSEnd:         pStart.Add(time.Hour),
					DollarsPerKWH: 0.20,
				},
				Confirmed: false,
				TSUpdated: time.Now(),
			})
		}

		m.On("GetUtilityPrices", mock.Anything, "comed", expectedDBStart, nowHour.Add(48*time.Hour)).Return(dbPrices, nil).Once()
		// Since recentPriceStates for [nowHour - 1h, nowHour] were not cached, adjustFuturePrices fetches them from Firestore directly
		m.On("GetUtilityPrices", mock.Anything, "comed", nowHour.Add(-time.Hour), nowHour.Add(time.Hour)).Return([]types.PriceState{}, nil).Once()

		// 3. Execution should return 11 prices (5 cached + 6 DB)
		ctx := context.Background()
		futures, err := c.GetFuturePrices(ctx)
		require.NoError(t, err)
		require.Len(t, futures, 11)

		// First 5 should be 0.10 (cached)
		for i := 0; i < 5; i++ {
			assert.Equal(t, 0.10, futures[i].DollarsPerKWH, "expected cached price for index %d", i)
		}
		// Next 6 should be 0.20 (DB)
		for i := 5; i < 11; i++ {
			assert.Equal(t, 0.20, futures[i].DollarsPerKWH, "expected DB price for index %d", i)
		}

		m.AssertExpectations(t)
	})

	t.Run("ComEd BESH BES BEST Fees", func(t *testing.T) {
		// BESH Fees
		// Test getComEdAdditionalFees for BESH (before and after June 2026)
		opts := types.UtilityRateOptions{
			RateClass:            ComEdRateClassSingleFamilyResidenceWithoutElectricSpaceHeat,
			VariableDeliveryRate: false,
		}
		fees, err := getComEdAdditionalFees(opts)
		require.NoError(t, err)
		assert.NotEmpty(t, fees)

		// Find transmission services charge (PSC) for BESH Jan-Dec 2026 and 2027 PMC/HPEA/delivery riders
		var pscJanMay, pscJune2026, pscSept2026 *types.UtilityFeesPeriod
		var mpccJanMay, mpccJune2026, pmc2027 *types.UtilityFeesPeriod
		var hpeaJan, hpeaJune, hpeaAug, hpeaSept, hpeaOct, hpeaNov, hpeaDec, hpeaJan2027 *types.UtilityFeesPeriod
		var cfra2027, rea2027, eepp2027 *types.UtilityFeesPeriod

		for i := range fees {
			f := &fees[i]
			if strings.Contains(f.Description, "Transmission Services Charge (PSC)") {
				if f.Start.Year() == 2026 && f.Start.Month() == time.January {
					pscJanMay = f
				} else if f.Start.Year() == 2026 && f.Start.Month() == time.June {
					pscJune2026 = f
				} else if f.Start.Year() == 2026 && f.Start.Month() == time.September {
					pscSept2026 = f
				}
			}
			if strings.Contains(f.Description, "Miscellaneous Procurement Components Charge (MPCC)") {
				if f.Start.Year() == 2026 && f.Start.Month() == time.January {
					mpccJanMay = f
				} else if f.Start.Year() == 2026 && f.Start.Month() == time.June {
					mpccJune2026 = f
				}
			}
			if strings.Contains(f.Description, "(PMC) (2027)") {
				pmc2027 = f
			}
			if strings.Contains(f.Description, "Rider CFRA") && f.Start.Year() == 2027 {
				cfra2027 = f
			}
			if strings.Contains(f.Description, "Rider REA") {
				rea2027 = f
			}
			if strings.Contains(f.Description, "Rider EEPP") && f.Start.Year() == 2027 {
				eepp2027 = f
			}
			if strings.Contains(f.Description, "Hourly Purchased Electricity Adjustment (HPEA)") {
				if f.Start.Year() == 2026 && f.Start.Month() == time.January {
					hpeaJan = f
				} else if f.Start.Year() == 2026 && f.Start.Month() == time.June {
					hpeaJune = f
				} else if f.Start.Year() == 2026 && f.Start.Month() == time.August {
					hpeaAug = f
				} else if f.Start.Year() == 2026 && f.Start.Month() == time.September {
					hpeaSept = f
				} else if f.Start.Year() == 2026 && f.Start.Month() == time.October {
					hpeaOct = f
				} else if f.Start.Year() == 2026 && f.Start.Month() == time.November {
					hpeaNov = f
				} else if f.Start.Year() == 2026 && f.Start.Month() == time.December {
					hpeaDec = f
				} else if f.Start.Year() == 2027 && f.Start.Month() == time.January {
					hpeaJan2027 = f
				}
			}
		}

		if assert.NotNil(t, pscJanMay) {
			assert.InDelta(t, 0.01083, pscJanMay.DollarsPerKWH, 0.00001)
			assert.False(t, pscJanMay.GridAdditional)
		}
		if assert.NotNil(t, pscJune2026) {
			assert.InDelta(t, 0.01074, pscJune2026.DollarsPerKWH, 0.00001)
			assert.False(t, pscJune2026.GridAdditional)
		}
		if assert.NotNil(t, pscSept2026) {
			assert.InDelta(t, 0.01073, pscSept2026.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation), pscSept2026.End)
			assert.False(t, pscSept2026.GridAdditional)
		}
		if assert.NotNil(t, mpccJanMay) {
			assert.InDelta(t, 0.00062, mpccJanMay.DollarsPerKWH, 0.00001)
			assert.False(t, mpccJanMay.GridAdditional)
		}
		if assert.NotNil(t, mpccJune2026) {
			assert.InDelta(t, 0.00134, mpccJune2026.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation), mpccJune2026.End)
			assert.False(t, mpccJune2026.GridAdditional)
		}
		if assert.NotNil(t, pmc2027) {
			assert.InDelta(t, 0.00297, pmc2027.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation), pmc2027.Start)
			assert.Equal(t, time.Date(2028, time.January, 1, 0, 0, 0, 0, ctLocation), pmc2027.End)
			assert.False(t, pmc2027.GridAdditional)
		}
		if assert.NotNil(t, cfra2027) {
			assert.InDelta(t, -0.01272, cfra2027.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation), cfra2027.Start)
			assert.Equal(t, time.Date(2028, time.January, 1, 0, 0, 0, 0, ctLocation), cfra2027.End)
			assert.True(t, cfra2027.GridAdditional)
		}
		if assert.NotNil(t, rea2027) {
			assert.InDelta(t, 0.00516, rea2027.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2026, time.December, 1, 0, 0, 0, 0, ctLocation), rea2027.Start)
			assert.Equal(t, time.Date(2028, time.January, 1, 0, 0, 0, 0, ctLocation), rea2027.End)
			assert.True(t, rea2027.GridAdditional)
		}
		if assert.NotNil(t, eepp2027) {
			assert.InDelta(t, 0.00333, eepp2027.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation), eepp2027.Start)
			assert.Equal(t, time.Date(2028, time.January, 1, 0, 0, 0, 0, ctLocation), eepp2027.End)
			assert.True(t, eepp2027.GridAdditional)
		}
		if assert.NotNil(t, hpeaJan) {
			assert.InDelta(t, 0.00743, hpeaJan.DollarsPerKWH, 0.00001)
			assert.False(t, hpeaJan.GridAdditional)
		}
		if assert.NotNil(t, hpeaJune) {
			assert.InDelta(t, -0.00191, hpeaJune.DollarsPerKWH, 0.00001)
			assert.False(t, hpeaJune.GridAdditional)
		}
		if assert.NotNil(t, hpeaAug) {
			assert.InDelta(t, -0.00376, hpeaAug.DollarsPerKWH, 0.00001)
			assert.False(t, hpeaAug.GridAdditional)
		}
		if assert.NotNil(t, hpeaSept) {
			assert.InDelta(t, 0.00385, hpeaSept.DollarsPerKWH, 0.00001)
			assert.False(t, hpeaSept.GridAdditional)
		}
		if assert.NotNil(t, hpeaOct) {
			assert.InDelta(t, -0.02296, hpeaOct.DollarsPerKWH, 0.00001)
			assert.False(t, hpeaOct.GridAdditional)
		}
		if assert.NotNil(t, hpeaNov) {
			assert.InDelta(t, 0.01193, hpeaNov.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2026, time.December, 1, 0, 0, 0, 0, ctLocation), hpeaNov.End)
			assert.False(t, hpeaNov.GridAdditional)
		}
		if assert.NotNil(t, hpeaDec) {
			assert.InDelta(t, -0.02346, hpeaDec.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2026, time.December, 1, 0, 0, 0, 0, ctLocation), hpeaDec.Start)
			assert.Equal(t, time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation), hpeaDec.End)
			assert.False(t, hpeaDec.GridAdditional)
		}
		if assert.NotNil(t, hpeaJan2027) {
			assert.InDelta(t, 0.00131, hpeaJan2027.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation), hpeaJan2027.Start)
			assert.Equal(t, time.Date(2028, time.January, 1, 0, 0, 0, 0, ctLocation), hpeaJan2027.End)
			assert.False(t, hpeaJan2027.GridAdditional)
		}

		// BES Fees
		besFees, err := getComEdBESFees(opts)
		require.NoError(t, err)
		assert.NotEmpty(t, besFees)

		var pscBESJanMay, pscBESJune2026, pscBESSept2026, pscBES2027 *types.UtilityFeesPeriod
		var peaJan, peaJune, peaAug, peaSept, peaOct, peaNov, peaDec, peaJan2027 *types.UtilityFeesPeriod
		var pecSummerJuneAug, pecSummerSept, pecNonsummerJanMay, pecNonsummerOctDec, pec2027 *types.UtilityFeesPeriod

		for i := range besFees {
			f := &besFees[i]
			if strings.Contains(f.Description, "Transmission Services Charge (PSC)") {
				if f.Start.Year() == 2026 && f.Start.Month() == time.January {
					pscBESJanMay = f
				} else if f.Start.Year() == 2026 && f.Start.Month() == time.June {
					pscBESJune2026 = f
				} else if f.Start.Year() == 2026 && f.Start.Month() == time.September {
					pscBESSept2026 = f
				} else if f.Start.Year() == 2027 && f.Start.Month() == time.January {
					pscBES2027 = f
				}
			}
			if strings.Contains(f.Description, "Purchased Electricity Adjustment (PEA)") {
				if f.Start.Year() == 2026 && f.Start.Month() == time.January {
					peaJan = f
				} else if f.Start.Year() == 2026 && f.Start.Month() == time.June {
					peaJune = f
				} else if f.Start.Year() == 2026 && f.Start.Month() == time.August {
					peaAug = f
				} else if f.Start.Year() == 2026 && f.Start.Month() == time.September {
					peaSept = f
				} else if f.Start.Year() == 2026 && f.Start.Month() == time.October {
					peaOct = f
				} else if f.Start.Year() == 2026 && f.Start.Month() == time.November {
					peaNov = f
				} else if f.Start.Year() == 2026 && f.Start.Month() == time.December {
					peaDec = f
				} else if f.Start.Year() == 2027 && f.Start.Month() == time.January {
					peaJan2027 = f
				}
			}
			if strings.Contains(f.Description, "Electricity Supply Charge (PEC)") {
				if strings.Contains(f.Description, "Summer June-Aug") {
					pecSummerJuneAug = f
				} else if strings.Contains(f.Description, "Summer Sept") {
					pecSummerSept = f
				} else if strings.Contains(f.Description, "Nonsummer Jan-May") {
					pecNonsummerJanMay = f
				} else if strings.Contains(f.Description, "Nonsummer Oct") {
					pecNonsummerOctDec = f
				} else if f.Start.Year() == 2027 && f.Start.Month() == time.January {
					pec2027 = f
				}
			}
		}

		if assert.NotNil(t, pscBESJanMay) {
			assert.InDelta(t, 0.01819, pscBESJanMay.DollarsPerKWH, 0.00001)
		}
		if assert.NotNil(t, pscBESJune2026) {
			assert.InDelta(t, 0.01722, pscBESJune2026.DollarsPerKWH, 0.00001)
		}
		if assert.NotNil(t, pscBESSept2026) {
			assert.InDelta(t, 0.01723, pscBESSept2026.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation), pscBESSept2026.End)
		}
		if assert.NotNil(t, pscBES2027) {
			assert.InDelta(t, 0.01687, pscBES2027.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation), pscBES2027.Start)
			assert.Equal(t, time.Date(2028, time.January, 1, 0, 0, 0, 0, ctLocation), pscBES2027.End)
			assert.False(t, pscBES2027.GridAdditional)
		}
		if assert.NotNil(t, peaJan) {
			assert.InDelta(t, 0.00357, peaJan.DollarsPerKWH, 0.00001)
		}
		if assert.NotNil(t, peaJune) {
			assert.InDelta(t, 0.00230, peaJune.DollarsPerKWH, 0.00001)
		}
		if assert.NotNil(t, peaAug) {
			assert.InDelta(t, -0.00142, peaAug.DollarsPerKWH, 0.00001)
		}
		if assert.NotNil(t, peaSept) {
			assert.InDelta(t, -0.00087, peaSept.DollarsPerKWH, 0.00001)
		}
		if assert.NotNil(t, peaOct) {
			assert.InDelta(t, -0.01551, peaOct.DollarsPerKWH, 0.00001)
		}
		if assert.NotNil(t, peaNov) {
			assert.InDelta(t, 0.03758, peaNov.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2026, time.December, 1, 0, 0, 0, 0, ctLocation), peaNov.End)
			assert.False(t, peaNov.GridAdditional)
		}
		if assert.NotNil(t, peaDec) {
			assert.InDelta(t, -0.00542, peaDec.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2026, time.December, 1, 0, 0, 0, 0, ctLocation), peaDec.Start)
			assert.Equal(t, time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation), peaDec.End)
			assert.False(t, peaDec.GridAdditional)
		}
		if assert.NotNil(t, peaJan2027) {
			assert.InDelta(t, 0.01233, peaJan2027.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation), peaJan2027.Start)
			assert.Equal(t, time.Date(2028, time.January, 1, 0, 0, 0, 0, ctLocation), peaJan2027.End)
			assert.False(t, peaJan2027.GridAdditional)
		}
		if assert.NotNil(t, pecSummerJuneAug) {
			assert.InDelta(t, 0.08677, pecSummerJuneAug.DollarsPerKWH, 0.00001)
		}
		if assert.NotNil(t, pecSummerSept) {
			assert.InDelta(t, 0.08678, pecSummerSept.DollarsPerKWH, 0.00001)
		}
		if assert.NotNil(t, pecNonsummerJanMay) {
			assert.InDelta(t, 0.07841, pecNonsummerJanMay.DollarsPerKWH, 0.00001)
		}
		if assert.NotNil(t, pecNonsummerOctDec) {
			assert.InDelta(t, 0.08241, pecNonsummerOctDec.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation), pecNonsummerOctDec.End)
		}
		if assert.NotNil(t, pec2027) {
			assert.InDelta(t, 0.08471, pec2027.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation), pec2027.Start)
			assert.Equal(t, time.Date(2028, time.January, 1, 0, 0, 0, 0, ctLocation), pec2027.End)
			assert.False(t, pec2027.GridAdditional)
		}

		// BEST Fees
		bestFees, err := getComEdBESTFees(opts)
		require.NoError(t, err)
		assert.NotEmpty(t, bestFees)

		var mpecBESTSummerJuneAug, mdppecBESTSummerJuneAug, epecBESTSummerJuneAug, opecBESTSummerJuneAug *types.UtilityFeesPeriod
		var mpecBESTSummerSept, mdppecBESTSummerSept, epecBESTSummerSept, opecBESTSummerSept *types.UtilityFeesPeriod
		var mpecBESTNonsummer, mdppecBESTNonsummer, epecBESTNonsummer, opecBESTNonsummer *types.UtilityFeesPeriod
		var mpecBEST2027, mdppecBEST2027, epecBEST2027, opecBEST2027 *types.UtilityFeesPeriod
		var pjmBEST, pjmBEST2027, tpeaBESTJanSep, tpeaBESTOct, tpeaBESTNov, tpeaBESTDec, tpeaBESTJan2027 *types.UtilityFeesPeriod

		for i := range bestFees {
			f := &bestFees[i]
			if strings.Contains(f.Description, "PJM Capacity & Transmission") {
				if f.Start.Year() == 2026 {
					pjmBEST = f
				} else if f.Start.Year() == 2027 {
					pjmBEST2027 = f
				}
			}
			if strings.Contains(f.Description, "Adjustment Factor (TPEA)") {
				if f.Start.Year() == 2026 && f.Start.Month() == time.January {
					tpeaBESTJanSep = f
				} else if f.Start.Year() == 2026 && f.Start.Month() == time.October {
					tpeaBESTOct = f
				} else if f.Start.Year() == 2026 && f.Start.Month() == time.November {
					tpeaBESTNov = f
				} else if f.Start.Year() == 2026 && f.Start.Month() == time.December {
					tpeaBESTDec = f
				} else if f.Start.Year() == 2027 && f.Start.Month() == time.January {
					tpeaBESTJan2027 = f
				}
			}
			if strings.Contains(f.Description, "BEST Summer Morning") {
				if strings.Contains(f.Description, "June-Aug") {
					mpecBESTSummerJuneAug = f
				} else if strings.Contains(f.Description, "Sept") {
					mpecBESTSummerSept = f
				}
			}
			if strings.Contains(f.Description, "BEST Summer Mid-Day") {
				if strings.Contains(f.Description, "June-Aug") {
					mdppecBESTSummerJuneAug = f
				} else if strings.Contains(f.Description, "Sept") {
					mdppecBESTSummerSept = f
				}
			}
			if strings.Contains(f.Description, "BEST Summer Evening") {
				if strings.Contains(f.Description, "June-Aug") {
					epecBESTSummerJuneAug = f
				} else if strings.Contains(f.Description, "Sept") {
					epecBESTSummerSept = f
				}
			}
			if strings.Contains(f.Description, "BEST Summer Overnight") {
				if strings.Contains(f.Description, "June-Aug") {
					opecBESTSummerJuneAug = f
				} else if strings.Contains(f.Description, "Sept") {
					opecBESTSummerSept = f
				}
			}
			if strings.Contains(f.Description, "BEST Nonsummer Morning") {
				if f.Start.Year() == 2026 && f.Start.Month() == time.October {
					mpecBESTNonsummer = f
				} else if f.Start.Year() == 2027 && f.Start.Month() == time.January {
					mpecBEST2027 = f
				}
			}
			if strings.Contains(f.Description, "BEST Nonsummer Mid-Day") {
				if f.Start.Year() == 2026 && f.Start.Month() == time.October {
					mdppecBESTNonsummer = f
				} else if f.Start.Year() == 2027 && f.Start.Month() == time.January {
					mdppecBEST2027 = f
				}
			}
			if strings.Contains(f.Description, "BEST Nonsummer Evening") {
				if f.Start.Year() == 2026 && f.Start.Month() == time.October {
					epecBESTNonsummer = f
				} else if f.Start.Year() == 2027 && f.Start.Month() == time.January {
					epecBEST2027 = f
				}
			}
			if strings.Contains(f.Description, "BEST Nonsummer Overnight") {
				if f.Start.Year() == 2026 && f.Start.Month() == time.October {
					opecBESTNonsummer = f
				} else if f.Start.Year() == 2027 && f.Start.Month() == time.January {
					opecBEST2027 = f
				}
			}
		}

		if assert.NotNil(t, pjmBEST) {
			assert.InDelta(t, 0.01875, pjmBEST.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation), pjmBEST.End)
		}
		if assert.NotNil(t, pjmBEST2027) {
			assert.InDelta(t, 0.02054, pjmBEST2027.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation), pjmBEST2027.Start)
			assert.Equal(t, time.Date(2028, time.January, 1, 0, 0, 0, 0, ctLocation), pjmBEST2027.End)
			assert.False(t, pjmBEST2027.GridAdditional)
		}
		if assert.NotNil(t, tpeaBESTJanSep) {
			assert.InDelta(t, 0.0, tpeaBESTJanSep.DollarsPerKWH, 0.00001)
		}
		if assert.NotNil(t, tpeaBESTOct) {
			assert.InDelta(t, 0.00110, tpeaBESTOct.DollarsPerKWH, 0.00001)
		}
		if assert.NotNil(t, tpeaBESTNov) {
			assert.InDelta(t, 0.00460, tpeaBESTNov.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2026, time.December, 1, 0, 0, 0, 0, ctLocation), tpeaBESTNov.End)
			assert.False(t, tpeaBESTNov.GridAdditional)
		}
		if assert.NotNil(t, tpeaBESTDec) {
			assert.InDelta(t, 0.01441, tpeaBESTDec.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2026, time.December, 1, 0, 0, 0, 0, ctLocation), tpeaBESTDec.Start)
			assert.Equal(t, time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation), tpeaBESTDec.End)
			assert.False(t, tpeaBESTDec.GridAdditional)
		}
		if assert.NotNil(t, tpeaBESTJan2027) {
			assert.InDelta(t, 0.00047, tpeaBESTJan2027.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation), tpeaBESTJan2027.Start)
			assert.Equal(t, time.Date(2028, time.January, 1, 0, 0, 0, 0, ctLocation), tpeaBESTJan2027.End)
			assert.False(t, tpeaBESTJan2027.GridAdditional)
		}
		if assert.NotNil(t, mpecBESTSummerJuneAug) {
			assert.InDelta(t, 0.03778, mpecBESTSummerJuneAug.DollarsPerKWH, 0.00001)
		}
		if assert.NotNil(t, mdppecBESTSummerJuneAug) {
			assert.InDelta(t, 0.16594, mdppecBESTSummerJuneAug.DollarsPerKWH, 0.00001)
		}
		if assert.NotNil(t, epecBESTSummerJuneAug) {
			assert.InDelta(t, 0.05793, epecBESTSummerJuneAug.DollarsPerKWH, 0.00001)
		}
		if assert.NotNil(t, opecBESTSummerJuneAug) {
			assert.InDelta(t, 0.02829, opecBESTSummerJuneAug.DollarsPerKWH, 0.00001)
		}
		if assert.NotNil(t, mpecBESTSummerSept) {
			assert.InDelta(t, 0.03778, mpecBESTSummerSept.DollarsPerKWH, 0.00001)
		}
		if assert.NotNil(t, mdppecBESTSummerSept) {
			assert.InDelta(t, 0.16596, mdppecBESTSummerSept.DollarsPerKWH, 0.00001)
		}
		if assert.NotNil(t, epecBESTSummerSept) {
			assert.InDelta(t, 0.05793, epecBESTSummerSept.DollarsPerKWH, 0.00001)
		}
		if assert.NotNil(t, opecBESTSummerSept) {
			assert.InDelta(t, 0.02830, opecBESTSummerSept.DollarsPerKWH, 0.00001)
		}
		if assert.NotNil(t, mpecBESTNonsummer) {
			assert.InDelta(t, 0.04656, mpecBESTNonsummer.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation), mpecBESTNonsummer.End)
		}
		if assert.NotNil(t, mdppecBESTNonsummer) {
			assert.InDelta(t, 0.14700, mdppecBESTNonsummer.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation), mdppecBESTNonsummer.End)
		}
		if assert.NotNil(t, epecBESTNonsummer) {
			assert.InDelta(t, 0.06009, epecBESTNonsummer.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation), epecBESTNonsummer.End)
		}
		if assert.NotNil(t, opecBESTNonsummer) {
			assert.InDelta(t, 0.03394, opecBESTNonsummer.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation), opecBESTNonsummer.End)
		}
		if assert.NotNil(t, mpecBEST2027) {
			assert.InDelta(t, 0.04963, mpecBEST2027.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2028, time.January, 1, 0, 0, 0, 0, ctLocation), mpecBEST2027.End)
		}
		if assert.NotNil(t, mdppecBEST2027) {
			assert.InDelta(t, 0.18210, mdppecBEST2027.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2028, time.January, 1, 0, 0, 0, 0, ctLocation), mdppecBEST2027.End)
		}
		if assert.NotNil(t, epecBEST2027) {
			assert.InDelta(t, 0.06120, epecBEST2027.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2028, time.January, 1, 0, 0, 0, 0, ctLocation), epecBEST2027.End)
		}
		if assert.NotNil(t, opecBEST2027) {
			assert.InDelta(t, 0.03804, opecBEST2027.DollarsPerKWH, 0.00001)
			assert.Equal(t, time.Date(2028, time.January, 1, 0, 0, 0, 0, ctLocation), opecBEST2027.End)
		}

		// Verify exact full BESH, BES, and BEST supply (DollarsPerKWH), delivery (GridUseDollarsPerKWH),
		// import (ImportRateDollars), and export (ExportRateDollars) totals from Oct 2026 through Dec 2027.
		// Pre-Dec 2026 single-family non-electric heat delivery multiplier:
		// 1.0090 (IDUF) + 0.06551 (TPAF) + 0.007668 (RBAFD) = 1.082178, plus $0.00062/kWh (DGRAD).
		wantBESPreDecDeliveryDollarsPerKWH := 0.05698*1.082178 + 0.00062
		wantBESTPreDecMidDayDeliveryDollarsPerKWH := 0.10712*1.082178 + 0.00062

		// Dec 2026 single-family non-electric heat delivery multiplier:
		// 1.0217 (IDUF) + 0.029432 (TPAF) + 0.003745 (RBAFD) = 1.054877, plus $0.00062/kWh (DGRAD)
		// plus riders (-0.00457 CFRA + 0.00516 REA + 0.00369 EEPP = +0.00428).
		wantDec2026RidersDollarsPerKWH := -0.00457 + 0.00516 + 0.00369
		wantBESDec2026DeliveryDollarsPerKWH := 0.05698*1.054877 + 0.00062 + wantDec2026RidersDollarsPerKWH
		wantBESTDec2026MidDayDeliveryDollarsPerKWH := 0.10712*1.054877 + 0.00062 + wantDec2026RidersDollarsPerKWH
		wantBESTDec2026NightDeliveryDollarsPerKWH := 0.02984*1.054877 + 0.00062 + wantDec2026RidersDollarsPerKWH

		// 2027 single-family non-electric heat delivery multiplier:
		// 1.0200 (IDUF) + 0.053600 (TPAF) - 0.014386 (RBAFD) = 1.059214, plus $0.00093/kWh (DGRAD)
		// plus mandatory volumetric delivery riders: -0.01272 (CFRA) + 0.00516 (REA) + 0.00333 (EEPP) = -0.00423.
		wantDeliveryRiders2027 := -0.01272 + 0.00516 + 0.00333
		wantBESDelivery2027DollarsPerKWH := 0.05906*1.059214 + 0.00093 + wantDeliveryRiders2027
		wantBESTMidDayDelivery2027DollarsPerKWH := 0.11183*1.059214 + 0.00093 + wantDeliveryRiders2027
		wantBESTNightDelivery2027DollarsPerKWH := 0.02984*1.059214 + 0.00093 + wantDeliveryRiders2027

		t.Run("comed_besh Dec 2026 and Q1 2027 import and export prices", func(t *testing.T) {
			beshSettings := types.Settings{
				UtilityProvider:    "comed",
				UtilityRate:        "comed_besh",
				UtilityRateOptions: opts,
			}
			fullNEMSettings := types.Settings{
				UtilityProvider: "comed",
				UtilityRate:     "comed_besh",
				UtilityRateOptions: types.UtilityRateOptions{
					RateClass:            ComEdRateClassSingleFamilyResidenceWithoutElectricSpaceHeat,
					VariableDeliveryRate: false,
					NetMeteringCredits:   true,
				},
			}
			sf := &SiteFees{}
			require.NoError(t, sf.ApplySettings(context.Background(), beshSettings))

			// Nov 2026 BESH supply adder = 0.01073 (PSC) + 0.00134 (MPCC) + 0.01193 (Nov HPEA) = +0.02400
			novStart := time.Date(2026, time.November, 30, 23, 0, 0, 0, ctLocation)
			pNov, err := sf.applyFees(types.Price{
				Provider:      "comed_besh",
				TSStart:       novStart,
				TSEnd:         novStart.Add(time.Hour),
				DollarsPerKWH: 0.04000,
			})
			require.NoError(t, err)
			assert.InDelta(t, 0.06400, pNov.DollarsPerKWH, 1e-6)
			assert.InDelta(t, wantBESPreDecDeliveryDollarsPerKWH, pNov.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06400+wantBESPreDecDeliveryDollarsPerKWH, pNov.ImportRateDollars(), 1e-6)
			assert.InDelta(t, 0.06400, pNov.ExportRateDollars(beshSettings, nil), 1e-6)

			// Dec 2026 (at 2026-12-01 00:00 CT transition):
			// BESH supply adder = 0.01073 (PSC) + 0.00134 (MPCC) - 0.02346 (Dec HPEA) = -0.01139
			// With $0.04000/kWh HEC -> supply = $0.02861/kWh
			decStart := time.Date(2026, time.December, 1, 0, 0, 0, 0, ctLocation)
			pDec, err := sf.applyFees(types.Price{
				Provider:      "comed_besh",
				TSStart:       decStart,
				TSEnd:         decStart.Add(time.Hour),
				DollarsPerKWH: 0.04000,
			})
			require.NoError(t, err)
			assert.InDelta(t, 0.02861, pDec.DollarsPerKWH, 1e-6)
			assert.InDelta(t, wantBESDec2026DeliveryDollarsPerKWH, pDec.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.02861+wantBESDec2026DeliveryDollarsPerKWH, pDec.ImportRateDollars(), 1e-6)
			assert.InDelta(t, 0.02861, pDec.ExportRateDollars(beshSettings, nil), 1e-6)
			assert.InDelta(t, 0.02861+wantBESDec2026DeliveryDollarsPerKWH, pDec.ExportRateDollars(fullNEMSettings, nil), 1e-6)

			// Jan 2027 (eff. 2027-01-01 CT):
			// BESH supply adder = 0.00297 (PMC) + 0.00131 (Jan 2027 HPEA) = +0.00428
			// With $0.04000/kWh HEC -> supply = $0.04428/kWh
			q1Start := time.Date(2027, time.February, 15, 14, 0, 0, 0, ctLocation)
			pQ1, err := sf.applyFees(types.Price{
				Provider:      "comed_besh",
				TSStart:       q1Start,
				TSEnd:         q1Start.Add(time.Hour),
				DollarsPerKWH: 0.04000,
			})
			require.NoError(t, err)
			assert.InDelta(t, 0.04428, pQ1.DollarsPerKWH, 1e-6)
			assert.InDelta(t, wantBESDelivery2027DollarsPerKWH, pQ1.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.04428+wantBESDelivery2027DollarsPerKWH, pQ1.ImportRateDollars(), 1e-6)
			assert.InDelta(t, 0.04428, pQ1.ExportRateDollars(beshSettings, nil), 1e-6)
			assert.InDelta(t, 0.04428+wantBESDelivery2027DollarsPerKWH, pQ1.ExportRateDollars(fullNEMSettings, nil), 1e-6)

			// H2 2027 carry-forward continuity (2027-07-15 and 2027-12-15)
			for _, ts := range []time.Time{
				time.Date(2027, time.July, 15, 14, 0, 0, 0, ctLocation),
				time.Date(2027, time.December, 15, 14, 0, 0, 0, ctLocation),
			} {
				pH2, err := sf.applyFees(types.Price{
					Provider:      "comed_besh",
					TSStart:       ts,
					TSEnd:         ts.Add(time.Hour),
					DollarsPerKWH: 0.04000,
				})
				require.NoError(t, err)
				assert.InDelta(t, 0.04428, pH2.DollarsPerKWH, 1e-6)
				assert.InDelta(t, wantBESDelivery2027DollarsPerKWH, pH2.GridUseDollarsPerKWH, 1e-6)
			}

			// Low-price hour edge case (Dec 2026): $0.00500/kWh HEC + (-$0.01139/kWh adder) = -$0.00639/kWh
			// Net supply and Rider POGNM export credit become negative while delivery remains non-creditable.
			pLowHour, err := sf.applyFees(types.Price{
				Provider:      "comed_besh",
				TSStart:       decStart.Add(2 * time.Hour),
				TSEnd:         decStart.Add(3 * time.Hour),
				DollarsPerKWH: 0.00500,
			})
			require.NoError(t, err)
			assert.InDelta(t, -0.00639, pLowHour.DollarsPerKWH, 1e-6)
			assert.InDelta(t, -0.00639, pLowHour.ExportRateDollars(beshSettings, nil), 1e-6)
			assert.InDelta(t, -0.00639+wantBESDec2026DeliveryDollarsPerKWH, pLowHour.ImportRateDollars(), 1e-6)
		})

		t.Run("comed_bes Dec 2026 and Q1 2027 import and export prices", func(t *testing.T) {
			besSettings := types.Settings{
				UtilityProvider:    "comed",
				UtilityRate:        "comed_bes",
				UtilityRateOptions: opts,
			}
			fullNEMSettings := types.Settings{
				UtilityProvider: "comed",
				UtilityRate:     "comed_bes",
				UtilityRateOptions: types.UtilityRateOptions{
					RateClass:            ComEdRateClassSingleFamilyResidenceWithoutElectricSpaceHeat,
					VariableDeliveryRate: false,
					NetMeteringCredits:   true,
				},
			}
			uBES := &genericTOU{}
			require.NoError(t, uBES.ApplySettings(context.Background(), besSettings))

			// Oct 2026 BES supply = 0.01723 (PSC) + 0.08241 (PEC) - 0.01551 (Oct PEA) = 0.08413
			pBESOct, err := uBES.priceForTime(time.Date(2026, time.October, 15, 14, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.08413, pBESOct.DollarsPerKWH, 1e-6)
			assert.InDelta(t, wantBESPreDecDeliveryDollarsPerKWH, pBESOct.GridUseDollarsPerKWH, 1e-6)

			// Nov 2026 BES supply = 0.01723 (PSC) + 0.08241 (PEC) + 0.03758 (Nov PEA) = 0.13722
			pBESNov, err := uBES.priceForTime(time.Date(2026, time.November, 15, 14, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.13722, pBESNov.DollarsPerKWH, 1e-6)
			assert.InDelta(t, wantBESPreDecDeliveryDollarsPerKWH, pBESNov.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.13722+wantBESPreDecDeliveryDollarsPerKWH, pBESNov.ImportRateDollars(), 1e-6)
			assert.InDelta(t, 0.13722, pBESNov.ExportRateDollars(besSettings, nil), 1e-6)

			// Dec 2026 BES supply = 0.01723 (PSC) + 0.08241 (PEC) - 0.00542 (Dec PEA) = 0.09422
			pBESDec, err := uBES.priceForTime(time.Date(2026, time.December, 15, 14, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.09422, pBESDec.DollarsPerKWH, 1e-6)
			assert.InDelta(t, wantBESDec2026DeliveryDollarsPerKWH, pBESDec.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.09422+wantBESDec2026DeliveryDollarsPerKWH, pBESDec.ImportRateDollars(), 1e-6)
			assert.InDelta(t, 0.09422, pBESDec.ExportRateDollars(besSettings, nil), 1e-6)
			assert.InDelta(t, 0.09422+wantBESDec2026DeliveryDollarsPerKWH, pBESDec.ExportRateDollars(fullNEMSettings, nil), 1e-6)

			// Jan 2027 BES supply = 0.01687 (PSC) + 0.08471 (PEC) + 0.01233 (Jan 2027 PEA) = 0.11391
			// Total import = 0.11391 + 0.05925717884 = $0.173167/kWh
			pBESJan2027, err := uBES.priceForTime(time.Date(2027, time.January, 15, 14, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.11391, pBESJan2027.DollarsPerKWH, 1e-6)
			assert.InDelta(t, wantBESDelivery2027DollarsPerKWH, pBESJan2027.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.173167, pBESJan2027.ImportRateDollars(), 1e-6)
			assert.InDelta(t, 0.11391, pBESJan2027.ExportRateDollars(besSettings, nil), 1e-6)
			assert.InDelta(t, 0.173167, pBESJan2027.ExportRateDollars(fullNEMSettings, nil), 1e-6)

			// H2 2027 carry-forward continuity (2027-07-15 and 2027-12-15)
			for _, ts := range []time.Time{
				time.Date(2027, time.July, 15, 14, 0, 0, 0, ctLocation),
				time.Date(2027, time.December, 15, 14, 0, 0, 0, ctLocation),
			} {
				pBESH2, err := uBES.priceForTime(ts)
				require.NoError(t, err)
				assert.InDelta(t, 0.11391, pBESH2.DollarsPerKWH, 1e-6)
				assert.InDelta(t, wantBESDelivery2027DollarsPerKWH, pBESH2.GridUseDollarsPerKWH, 1e-6)
				assert.InDelta(t, 0.173167, pBESH2.ImportRateDollars(), 1e-6)
			}
		})

		t.Run("comed_best Dec 2026 and Q1 2027 import and export prices", func(t *testing.T) {
			bestSettings := types.Settings{
				UtilityProvider:    "comed",
				UtilityRate:        "comed_best",
				UtilityRateOptions: opts,
			}
			fullNEMSettings := types.Settings{
				UtilityProvider: "comed",
				UtilityRate:     "comed_best",
				UtilityRateOptions: types.UtilityRateOptions{
					RateClass:          ComEdRateClassSingleFamilyResidenceWithoutElectricSpaceHeat,
					NetMeteringCredits: true,
				},
			}
			uBEST := &genericTOU{}
			require.NoError(t, uBEST.ApplySettings(context.Background(), bestSettings))

			// Oct 2026 BEST Mid-Day supply = 0.01875 (PJM) + 0.00110 (Oct TPEA) + 0.14700 (MDPPEC) = 0.16685
			pBESTOct, err := uBEST.priceForTime(time.Date(2026, time.October, 15, 14, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.16685, pBESTOct.DollarsPerKWH, 1e-6)
			assert.InDelta(t, wantBESTPreDecMidDayDeliveryDollarsPerKWH, pBESTOct.GridUseDollarsPerKWH, 1e-6)

			// Nov 2026 BEST Mid-Day supply = 0.01875 (PJM) + 0.00460 (Nov TPEA) + 0.14700 (MDPPEC) = 0.17035
			pBESTNov, err := uBEST.priceForTime(time.Date(2026, time.November, 15, 14, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.17035, pBESTNov.DollarsPerKWH, 1e-6)
			assert.InDelta(t, wantBESTPreDecMidDayDeliveryDollarsPerKWH, pBESTNov.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.17035+wantBESTPreDecMidDayDeliveryDollarsPerKWH, pBESTNov.ImportRateDollars(), 1e-6)
			assert.InDelta(t, 0.17035, pBESTNov.ExportRateDollars(bestSettings, nil), 1e-6)

			// Dec 2026 BEST Mid-Day supply = 0.01875 (PJM) + 0.01441 (Dec TPEA) + 0.14700 (MDPPEC) = 0.18016
			pBESTDecMidDay, err := uBEST.priceForTime(time.Date(2026, time.December, 15, 14, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.18016, pBESTDecMidDay.DollarsPerKWH, 1e-6)
			assert.InDelta(t, wantBESTDec2026MidDayDeliveryDollarsPerKWH, pBESTDecMidDay.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.18016+wantBESTDec2026MidDayDeliveryDollarsPerKWH, pBESTDecMidDay.ImportRateDollars(), 1e-6)
			assert.InDelta(t, 0.18016, pBESTDecMidDay.ExportRateDollars(bestSettings, nil), 1e-6)
			assert.InDelta(t, 0.18016+wantBESTDec2026MidDayDeliveryDollarsPerKWH, pBESTDecMidDay.ExportRateDollars(fullNEMSettings, nil), 1e-6)

			// Dec 2026 BEST Overnight supply = 0.01875 (PJM) + 0.01441 (Dec TPEA) + 0.03394 (OPEC) = 0.06710
			pBESTDecNight, err := uBEST.priceForTime(time.Date(2026, time.December, 15, 2, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.06710, pBESTDecNight.DollarsPerKWH, 1e-6)
			assert.InDelta(t, wantBESTDec2026NightDeliveryDollarsPerKWH, pBESTDecNight.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06710+wantBESTDec2026NightDeliveryDollarsPerKWH, pBESTDecNight.ImportRateDollars(), 1e-6)
			assert.InDelta(t, 0.06710, pBESTDecNight.ExportRateDollars(bestSettings, nil), 1e-6)

			// Jan 2027 BEST Mid-Day supply = 0.02054 (PJM/MPCC) + 0.00047 (Jan 2027 TPEA) + 0.18210 (MDPPEC) = 0.20311
			// Total import = 0.20311 + 0.11515190162 = $0.318262/kWh
			pBESTQ1MidDay, err := uBEST.priceForTime(time.Date(2027, time.February, 15, 14, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.20311, pBESTQ1MidDay.DollarsPerKWH, 1e-6)
			assert.InDelta(t, wantBESTMidDayDelivery2027DollarsPerKWH, pBESTQ1MidDay.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.318262, pBESTQ1MidDay.ImportRateDollars(), 1e-6)
			assert.InDelta(t, 0.20311, pBESTQ1MidDay.ExportRateDollars(bestSettings, nil), 1e-6)
			assert.InDelta(t, 0.318262, pBESTQ1MidDay.ExportRateDollars(fullNEMSettings, nil), 1e-6)

			// Jan 2027 BEST Overnight supply = 0.02054 (PJM/MPCC) + 0.00047 (Jan 2027 TPEA) + 0.03804 (OPEC) = 0.05905
			// Total import = 0.05905 + 0.02830694576 = $0.087357/kWh
			pBESTQ1Night, err := uBEST.priceForTime(time.Date(2027, time.January, 15, 2, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.05905, pBESTQ1Night.DollarsPerKWH, 1e-6)
			assert.InDelta(t, wantBESTNightDelivery2027DollarsPerKWH, pBESTQ1Night.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.087357, pBESTQ1Night.ImportRateDollars(), 1e-6)
			assert.InDelta(t, 0.05905, pBESTQ1Night.ExportRateDollars(bestSettings, nil), 1e-6)
			assert.InDelta(t, 0.087357, pBESTQ1Night.ExportRateDollars(fullNEMSettings, nil), 1e-6)

			// H2 2027 carry-forward continuity (2027-07-15 and 2027-12-15)
			for _, ts := range []time.Time{
				time.Date(2027, time.July, 15, 14, 0, 0, 0, ctLocation),
				time.Date(2027, time.December, 15, 14, 0, 0, 0, ctLocation),
			} {
				pBESTH2MidDay, err := uBEST.priceForTime(ts)
				require.NoError(t, err)
				assert.InDelta(t, 0.20311, pBESTH2MidDay.DollarsPerKWH, 1e-6)
				assert.InDelta(t, wantBESTMidDayDelivery2027DollarsPerKWH, pBESTH2MidDay.GridUseDollarsPerKWH, 1e-6)
				assert.InDelta(t, 0.318262, pBESTH2MidDay.ImportRateDollars(), 1e-6)
			}

			// Verify 2027 TOU delivery for non-default residential rate classes (Info Sheet 67/67.1)
			mfNoHeatBest := &genericTOU{}
			require.NoError(t, mfNoHeatBest.ApplySettings(context.Background(), types.Settings{
				UtilityProvider: "comed",
				UtilityRate:     "comed_best",
				UtilityRateOptions: types.UtilityRateOptions{
					RateClass: ComEdRateClassMultiFamilyResidenceWithoutElectricSpaceHeat,
				},
			}))
			pMFMidDay, err := mfNoHeatBest.priceForTime(time.Date(2027, time.January, 15, 14, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			wantMF2027MidDayDelivery := 0.09063*(1.0200+0.053600-0.004787) + 0.00093 + wantDeliveryRiders2027
			assert.InDelta(t, wantMF2027MidDayDelivery, pMFMidDay.GridUseDollarsPerKWH, 1e-6)
		})
	})

	t.Run("ComEd Delivery Pre-Dec 2026 Preservation", func(t *testing.T) {
		preDecStart := time.Date(2026, time.January, 1, 0, 0, 0, 0, ctLocation)
		preDecEnd := time.Date(2026, time.December, 1, 0, 0, 0, 0, ctLocation)
		checkFixedPreDec := func(t *testing.T, rateClass string, wantDFCAdjDollarsPerKWH float64) {
			t.Helper()
			fees, err := getComEdDeliveryFees(types.UtilityRateOptions{
				RateClass:            rateClass,
				VariableDeliveryRate: false,
			})
			require.NoError(t, err)
			var preDec *types.UtilityFeesPeriod
			for i := range fees {
				if fees[i].Description == "Distribution Facilities Charge - DFC & ADJ" && fees[i].Start.Equal(preDecStart) {
					preDec = &fees[i]
				}
				if strings.Contains(fees[i].Description, "Rider ") {
					assert.False(t, fees[i].Start.Before(preDecEnd), "rider %s must not apply before Dec 1, 2026", fees[i].Description)
				}
			}
			if assert.NotNil(t, preDec) {
				assert.Equal(t, preDecEnd, preDec.End)
				assert.True(t, preDec.GridAdditional)
				assert.InDelta(t, wantDFCAdjDollarsPerKWH, preDec.DollarsPerKWH, 1e-9)
			}
		}

		checkFixedPreDec(t, ComEdRateClassSingleFamilyResidenceWithoutElectricSpaceHeat, 0.05698*(1.0090+0.06551+0.007668)+0.00062)
		checkFixedPreDec(t, ComEdRateClassMultiFamilyResidenceWithoutElectricSpaceHeat, 0.04354*(1.0090+0.06551+0.011682)+0.00062)
		checkFixedPreDec(t, ComEdRateClassSingleFamilyResidenceWithElectricSpaceHeat, 0.02712*(1.0090+0.06551+0.069810)+0.00062)
		checkFixedPreDec(t, ComEdRateClassMultiFamilyResidenceWithElectricSpaceHeat, 0.02576*(1.0090+0.06551+0.064486)+0.00062)
	})

	t.Run("ComEd Delivery Dec 2026 and Jan 2027 Fixed and DTOD All Rate Classes", func(t *testing.T) {
		decStart := time.Date(2026, time.December, 1, 0, 0, 0, 0, ctLocation)
		jan2027Start := time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation)
		jan2028End := time.Date(2028, time.January, 1, 0, 0, 0, 0, ctLocation)

		findDFC := func(t *testing.T, fees []types.UtilityFeesPeriod, desc string, start, end time.Time) float64 {
			t.Helper()
			matches := 0
			var val float64
			for _, f := range fees {
				if f.Description == desc && f.Start.Equal(start) && f.End.Equal(end) {
					assert.True(t, f.GridAdditional)
					val = f.DollarsPerKWH
					matches++
				}
			}
			require.Equal(t, 1, matches, "expected exactly 1 period for %s [%v, %v)", desc, start, end)
			return val
		}

		verifyClass := func(
			t *testing.T,
			rateClass string,
			decMult, mult2027 float64,
			fixed2026, fixed2027 float64,
			morn2026, mid2026, eve2026, night2026 float64,
			morn2027, mid2027, eve2027, night2027 float64,
		) {
			t.Helper()
			fixedFees, err := getComEdDeliveryFees(types.UtilityRateOptions{
				RateClass:            rateClass,
				VariableDeliveryRate: false,
			})
			require.NoError(t, err)
			assert.InDelta(t, fixed2026*decMult+0.00062, findDFC(t, fixedFees, "Distribution Facilities Charge - DFC & ADJ", decStart, jan2027Start), 1e-9)
			assert.InDelta(t, fixed2027*mult2027+0.00093, findDFC(t, fixedFees, "Distribution Facilities Charge - DFC & ADJ", jan2027Start, jan2028End), 1e-9)

			dtodFees, err := getComEdDeliveryFees(types.UtilityRateOptions{
				RateClass:            rateClass,
				VariableDeliveryRate: true,
			})
			require.NoError(t, err)
			// Dec 2026 DTOD
			assert.InDelta(t, morn2026*decMult+0.00062, findDFC(t, dtodFees, "TOU Distribution Facilities Charge (Morning) - DFC & ADJ", decStart, jan2027Start), 1e-9)
			assert.InDelta(t, mid2026*decMult+0.00062, findDFC(t, dtodFees, "TOU Distribution Facilities Charge (Mid Day) - DFC & ADJ", decStart, jan2027Start), 1e-9)
			assert.InDelta(t, eve2026*decMult+0.00062, findDFC(t, dtodFees, "TOU Distribution Facilities Charge (Evening) - DFC & ADJ", decStart, jan2027Start), 1e-9)
			assert.InDelta(t, night2026*decMult+0.00062, findDFC(t, dtodFees, "TOU Distribution Facilities Charge (Night) - DFC & ADJ", decStart, jan2027Start), 1e-9)
			// 2027 MYRP DTOD
			assert.InDelta(t, morn2027*mult2027+0.00093, findDFC(t, dtodFees, "TOU Distribution Facilities Charge (Morning) - DFC & ADJ", jan2027Start, jan2028End), 1e-9)
			assert.InDelta(t, mid2027*mult2027+0.00093, findDFC(t, dtodFees, "TOU Distribution Facilities Charge (Mid Day) - DFC & ADJ", jan2027Start, jan2028End), 1e-9)
			assert.InDelta(t, eve2027*mult2027+0.00093, findDFC(t, dtodFees, "TOU Distribution Facilities Charge (Evening) - DFC & ADJ", jan2027Start, jan2028End), 1e-9)
			assert.InDelta(t, night2027*mult2027+0.00093, findDFC(t, dtodFees, "TOU Distribution Facilities Charge (Night) - DFC & ADJ", jan2027Start, jan2028End), 1e-9)
		}

		// Single-family non-electric heat (negative 2027 RBAFD -0.014386)
		verifyClass(t, ComEdRateClassSingleFamilyResidenceWithoutElectricSpaceHeat,
			1.0217+0.029432+0.003745, 1.0200+0.053600-0.014386,
			0.05698, 0.05906,
			0.04009, 0.10712, 0.03747, 0.02984,
			0.04250, 0.11183, 0.03747, 0.02984,
		)
		// Multi-family non-electric heat (negative 2027 RBAFD -0.004787)
		verifyClass(t, ComEdRateClassMultiFamilyResidenceWithoutElectricSpaceHeat,
			1.0217+0.029432+0.007750, 1.0200+0.053600-0.004787,
			0.04354, 0.04510,
			0.03073, 0.08689, 0.02856, 0.02251,
			0.03258, 0.09063, 0.02856, 0.02251,
		)
		// Single-family electric heat
		verifyClass(t, ComEdRateClassSingleFamilyResidenceWithElectricSpaceHeat,
			1.0217+0.029432+0.061625, 1.0200+0.053600+0.019333,
			0.02712, 0.02811,
			0.01999, 0.05329, 0.01890, 0.01550,
			0.02121, 0.05567, 0.01890, 0.01550,
		)
		// Multi-family electric heat
		verifyClass(t, ComEdRateClassMultiFamilyResidenceWithElectricSpaceHeat,
			1.0217+0.029432+0.052267, 1.0200+0.053600+0.009489,
			0.02576, 0.02668,
			0.01925, 0.04975, 0.01823, 0.01512,
			0.02041, 0.05194, 0.01823, 0.01512,
		)
	})

	t.Run("ComEd Delivery Mandatory Riders CFRA REA EEPP", func(t *testing.T) {
		decStart := time.Date(2026, time.December, 1, 0, 0, 0, 0, ctLocation)
		jan2027Start := time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation)
		jan2028End := time.Date(2028, time.January, 1, 0, 0, 0, 0, ctLocation)

		verifyRiders := func(t *testing.T, opts types.UtilityRateOptions) {
			t.Helper()
			fees, err := getComEdDeliveryFees(opts)
			require.NoError(t, err)

			var cfraDec, cfra2027, rea, eeppDec, eepp2027 *types.UtilityFeesPeriod
			for i := range fees {
				f := &fees[i]
				switch {
				case strings.Contains(f.Description, "Rider CFRA") && f.Start.Equal(decStart):
					cfraDec = f
				case strings.Contains(f.Description, "Rider CFRA") && f.Start.Equal(jan2027Start):
					cfra2027 = f
				case strings.Contains(f.Description, "Rider REA"):
					rea = f
				case strings.Contains(f.Description, "Rider EEPP") && f.Start.Equal(decStart):
					eeppDec = f
				case strings.Contains(f.Description, "Rider EEPP") && f.Start.Equal(jan2027Start):
					eepp2027 = f
				}
			}
			if assert.NotNil(t, cfraDec) {
				assert.Equal(t, jan2027Start, cfraDec.End)
				assert.True(t, cfraDec.GridAdditional)
				assert.InDelta(t, -0.00457, cfraDec.DollarsPerKWH, 1e-9)
			}
			if assert.NotNil(t, cfra2027) {
				assert.Equal(t, jan2028End, cfra2027.End)
				assert.True(t, cfra2027.GridAdditional)
				assert.InDelta(t, -0.01272, cfra2027.DollarsPerKWH, 1e-9)
			}
			if assert.NotNil(t, rea) {
				assert.Equal(t, decStart, rea.Start)
				assert.Equal(t, jan2028End, rea.End)
				assert.True(t, rea.GridAdditional)
				assert.InDelta(t, 0.00516, rea.DollarsPerKWH, 1e-9)
			}
			if assert.NotNil(t, eeppDec) {
				assert.Equal(t, jan2027Start, eeppDec.End)
				assert.True(t, eeppDec.GridAdditional)
				assert.InDelta(t, 0.00369, eeppDec.DollarsPerKWH, 1e-9)
			}
			if assert.NotNil(t, eepp2027) {
				assert.Equal(t, jan2028End, eepp2027.End)
				assert.True(t, eepp2027.GridAdditional)
				assert.InDelta(t, 0.00333, eepp2027.DollarsPerKWH, 1e-9)
			}
		}

		verifyRiders(t, types.UtilityRateOptions{RateClass: ComEdRateClassSingleFamilyResidenceWithoutElectricSpaceHeat, VariableDeliveryRate: false})
		verifyRiders(t, types.UtilityRateOptions{RateClass: ComEdRateClassMultiFamilyResidenceWithoutElectricSpaceHeat, VariableDeliveryRate: true})
		verifyRiders(t, types.UtilityRateOptions{RateClass: ComEdRateClassSingleFamilyResidenceWithElectricSpaceHeat, VariableDeliveryRate: false})
		verifyRiders(t, types.UtilityRateOptions{RateClass: ComEdRateClassMultiFamilyResidenceWithElectricSpaceHeat, VariableDeliveryRate: true})
	})

	t.Run("ComEd 2028-01-01 Horizon Continuity", func(t *testing.T) {
		opts := types.UtilityRateOptions{
			RateClass:            ComEdRateClassSingleFamilyResidenceWithoutElectricSpaceHeat,
			VariableDeliveryRate: false,
		}
		lastHour2027 := time.Date(2027, time.December, 31, 23, 0, 0, 0, ctLocation)
		want2027FixedDelivery := 0.05906*(1.0200+0.053600-0.014386) + 0.00093 - 0.01272 + 0.00516 + 0.00333
		want2027NightDelivery := 0.02984*(1.0200+0.053600-0.014386) + 0.00093 - 0.01272 + 0.00516 + 0.00333

		// comed_besh at 2027-12-31 23:00 CT
		sf := &SiteFees{}
		require.NoError(t, sf.ApplySettings(context.Background(), types.Settings{
			UtilityProvider:    "comed",
			UtilityRate:        "comed_besh",
			UtilityRateOptions: opts,
		}))
		pBESH, err := sf.applyFees(types.Price{
			Provider:      "comed_besh",
			TSStart:       lastHour2027,
			TSEnd:         lastHour2027.Add(time.Hour),
			DollarsPerKWH: 0.04000,
		})
		require.NoError(t, err)
		assert.InDelta(t, 0.04428, pBESH.DollarsPerKWH, 1e-6)
		assert.InDelta(t, want2027FixedDelivery, pBESH.GridUseDollarsPerKWH, 1e-6)

		// comed_bes at 2027-12-31 23:00 CT
		uBES := &genericTOU{}
		require.NoError(t, uBES.ApplySettings(context.Background(), types.Settings{
			UtilityProvider:    "comed",
			UtilityRate:        "comed_bes",
			UtilityRateOptions: opts,
		}))
		pBES, err := uBES.priceForTime(lastHour2027)
		require.NoError(t, err)
		assert.InDelta(t, 0.11391, pBES.DollarsPerKWH, 1e-6)
		assert.InDelta(t, want2027FixedDelivery, pBES.GridUseDollarsPerKWH, 1e-6)

		// comed_best at 2027-12-31 23:00 CT (Overnight)
		uBEST := &genericTOU{}
		require.NoError(t, uBEST.ApplySettings(context.Background(), types.Settings{
			UtilityProvider:    "comed",
			UtilityRate:        "comed_best",
			UtilityRateOptions: opts,
		}))
		pBEST, err := uBEST.priceForTime(lastHour2027)
		require.NoError(t, err)
		assert.InDelta(t, 0.05905, pBEST.DollarsPerKWH, 1e-6)
		assert.InDelta(t, want2027NightDelivery, pBEST.GridUseDollarsPerKWH, 1e-6)
	})

	t.Run("GetCurrentPrice API Down Memory Fallback", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer ts.Close()

		now := time.Now()
		c := newBaseComEdHourly(nil)
		c.apiURL = ts.URL
		c.client = ts.Client()
		c.cache.StoreMemory("", []types.PriceState{
			{
				Price: types.Price{
					Provider:      "comed_besh",
					TSStart:       now.Add(-90 * time.Minute),
					TSEnd:         now.Add(-30 * time.Minute),
					DollarsPerKWH: 0.045,
				},
				Confirmed: true,
			},
		})
		c.cache.MarkCooldownAt("current", now.Add(-10*time.Minute))

		price, err := c.GetCurrentPrice(context.Background())
		require.NoError(t, err)
		assert.Equal(t, 0.045, price.DollarsPerKWH)
	})

	t.Run("GetCurrentPrice API Down DB Fallback", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer ts.Close()

		m := &storagemock.MockDatabase{}
		now := time.Now().In(ctLocation)

		c := configuredComEdHourly(m)
		c.apiURL = ts.URL
		c.client = ts.Client()

		dbStart := now.Add(-6 * time.Hour).Truncate(time.Hour)
		dbPrices := []types.PriceState{
			{
				Price: types.Price{
					Provider:      "comed_besh",
					TSStart:       now.Truncate(time.Hour).Add(-1 * time.Hour),
					TSEnd:         now.Truncate(time.Hour),
					DollarsPerKWH: 0.055,
				},
				Confirmed: true,
				TSUpdated: now.Add(-45 * time.Minute),
			},
		}

		dbEnd := now.Truncate(time.Hour).Add(time.Hour)
		m.On("GetUtilityPrices", mock.Anything, "comed", mock.MatchedBy(func(t time.Time) bool {
			return t.After(dbStart.Add(-5*time.Second)) && t.Before(dbStart.Add(5*time.Second))
		}), mock.MatchedBy(func(t time.Time) bool {
			return t.After(dbEnd.Add(-5*time.Second)) && t.Before(dbEnd.Add(5*time.Second))
		})).Return(dbPrices, nil).Once()

		price, err := c.GetCurrentPrice(context.Background())
		require.NoError(t, err)
		assert.Equal(t, 0.055, price.DollarsPerKWH)
		m.AssertExpectations(t)
	})

	t.Run("GetCurrentPrice API Down Stale Cache No Fallback", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer ts.Close()

		now := time.Now()
		c := newBaseComEdHourly(nil)
		c.apiURL = ts.URL
		c.client = ts.Client()
		c.cache.StoreMemory("", []types.PriceState{
			{
				Price: types.Price{
					Provider:      "comed_besh",
					TSStart:       now.Add(-3 * time.Hour),
					TSEnd:         now.Add(-2 * time.Hour),
					DollarsPerKWH: 0.045,
				},
				Confirmed: true,
			},
		})
		c.cache.MarkCooldownAt("current", now.Add(-10*time.Minute))

		_, err := c.GetCurrentPrice(context.Background())
		assert.Error(t, err)
		assert.ErrorContains(t, err, "comed api returned status: 500")
	})

	t.Run("OrigEstDollarsPerKWH and SubDollarsPerKWH", func(t *testing.T) {
		m := &storagemock.MockDatabase{}
		start := time.UnixMilli(1706227200000).In(ctLocation)
		end := start.Add(time.Hour)

		// Return 5-minute entries out of chronological order to verify sorting
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			response := fmt.Sprintf(`[
				{"millisUTC":"%d","price":"3.5"},
				{"millisUTC":"%d","price":"2.5"}
			]`, start.Add(10*time.Minute).UnixMilli(), start.Add(5*time.Minute).UnixMilli())
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(response))
		}))
		defer ts.Close()

		c := configuredComEdHourly(m)
		c.apiURL = ts.URL
		c.client = ts.Client()

		ctx := context.Background()

		// 1. DB currently has an unconfirmed day-ahead estimate (0.042) with no SubDollarsPerKWH
		m.On("GetUtilityPrices", mock.Anything, "comed", start, end).Return([]types.PriceState{
			{
				Price:     types.Price{TSStart: start, TSEnd: end, DollarsPerKWH: 0.042},
				Confirmed: false,
				TSUpdated: start.Add(-12 * time.Hour),
			},
		}, nil).Once()

		var upserted []types.PriceState
		m.On("UpsertUtilityPrices", mock.Anything, "comed", mock.Anything, 0).Run(func(args mock.Arguments) {
			upserted = args.Get(2).([]types.PriceState)
		}).Return(nil).Once()

		prices, err := c.GetConfirmedPrices(ctx, start, end)
		require.NoError(t, err)
		require.Len(t, prices, 1)
		assert.InDelta(t, 0.03, prices[0].DollarsPerKWH, 0.0001)

		if assert.Len(t, upserted, 1) {
			assert.InDelta(t, 0.03, upserted[0].DollarsPerKWH, 0.0001)
			assert.InDelta(t, 0.042, upserted[0].OrigEstDollarsPerKWH, 0.0001)
			assert.Equal(t, []float64{0.025, 0.035}, upserted[0].SubDollarsPerKWH)
			assert.True(t, upserted[0].Confirmed)
		}
		m.AssertExpectations(t)

		// 2. If a fresh instance reads a PriceState that already has OrigEstDollarsPerKWH set, it preserves it
		c2 := configuredComEdHourly(m)
		c2.apiURL = ts.URL
		c2.client = ts.Client()

		m.On("GetUtilityPrices", mock.Anything, "comed", start, end).Return([]types.PriceState{
			{
				Price:                types.Price{TSStart: start, TSEnd: end, DollarsPerKWH: 0.025},
				Confirmed:            false,
				OrigEstDollarsPerKWH: 0.042,
				SubDollarsPerKWH:     []float64{0.025},
				TSUpdated:            start.Add(5 * time.Minute),
			},
		}, nil).Once()

		var upserted2 []types.PriceState
		m.On("UpsertUtilityPrices", mock.Anything, "comed", mock.Anything, 0).Run(func(args mock.Arguments) {
			upserted2 = args.Get(2).([]types.PriceState)
		}).Return(nil).Once()

		_, err = c2.GetConfirmedPrices(ctx, start, end)
		require.NoError(t, err)
		if assert.Len(t, upserted2, 1) {
			assert.InDelta(t, 0.03, upserted2[0].DollarsPerKWH, 0.0001)
			assert.InDelta(t, 0.042, upserted2[0].OrigEstDollarsPerKWH, 0.0001)
			assert.Equal(t, []float64{0.025, 0.035}, upserted2[0].SubDollarsPerKWH)
		}
		m.AssertExpectations(t)
	})

	t.Run("GetCurrentPrice Intra-Hour Whole-Hour Prediction", func(t *testing.T) {
		ctx := context.Background()
		now := time.Now().In(ctLocation)
		nowHour := now.Truncate(time.Hour)
		prevHour := nowHour.Add(-2 * time.Hour)

		t.Run("Upward Spike Reverts Toward OrigEst While Storing Raw SubDollarsPerKWH", func(t *testing.T) {
			m := &storagemock.MockDatabase{}

			// ComEd API returns:
			// - A completed confirmed hour (prevHour, 2 hours ago) with 12 samples of 3.0 cents ($0.03)
			// - Current in-progress hour (nowHour) with k=2 samples: 4.0 cents ($0.04) and 16.0 cents ($0.16)
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var entries []string
				for i := 0; i < 12; i++ {
					sampleTime := prevHour.Add(time.Duration(i*5) * time.Minute)
					entries = append(entries, fmt.Sprintf(`{"millisUTC":"%d","price":"3.0"}`, sampleTime.UnixMilli()))
				}
				entries = append(entries,
					fmt.Sprintf(`{"millisUTC":"%d","price":"4.0"}`, nowHour.Add(5*time.Minute).UnixMilli()),
					fmt.Sprintf(`{"millisUTC":"%d","price":"16.0"}`, nowHour.Add(10*time.Minute).UnixMilli()),
				)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte("[" + strings.Join(entries, ",") + "]"))
			}))
			defer ts.Close()

			c := configuredComEdHourly(m)
			c.apiURL = ts.URL
			c.client = ts.Client()

			// DB has unconfirmed day-ahead estimates for prevHour ($0.05) and nowHour ($0.04)
			m.On("GetUtilityPrices", mock.Anything, "comed", mock.Anything, mock.Anything).Return([]types.PriceState{
				{
					Price:     types.Price{TSStart: prevHour, TSEnd: prevHour.Add(time.Hour), DollarsPerKWH: 0.05},
					Confirmed: false,
					TSUpdated: nowHour.Add(-12 * time.Hour),
				},
				{
					Price:     types.Price{TSStart: nowHour, TSEnd: nowHour.Add(time.Hour), DollarsPerKWH: 0.04},
					Confirmed: false,
					TSUpdated: nowHour.Add(-12 * time.Hour),
				},
			}, nil).Once()

			var upserted []types.PriceState
			m.On("UpsertUtilityPrices", mock.Anything, "comed", mock.Anything, 0).Run(func(args mock.Arguments) {
				upserted = args.Get(2).([]types.PriceState)
			}).Return(nil).Once()

			price, err := c.GetCurrentPrice(ctx)
			require.NoError(t, err)

			// Expected whole-hour prediction for nowHour:
			// k = 2, r = 10, sumSoFar = 0.04 + 0.16 = 0.20, latestSample = 0.16, E_t = 0.04
			// Since 0.16 > 0.04, c = 3.5 -> predRem = (3.5*0.16 + 10*0.04) / 13.5 = 0.96 / 13.5 = 0.0711111...
			// predHour = (0.20 + 10 * 0.0711111...) / 12 = 0.9111111... / 12 = 0.0759259...
			expectedPred := (0.20 + 10.0*((3.5*0.16+10.0*0.04)/13.5)) / 12.0
			assert.InDelta(t, expectedPred, price.DollarsPerKWH, 0.000001)

			if assert.Len(t, upserted, 2) {
				// 1. Confirmed past hour MUST keep exact arithmetic mean ($0.03), never altered byOrigEst ($0.05)
				assert.True(t, upserted[0].Confirmed)
				assert.InDelta(t, 0.03, upserted[0].DollarsPerKWH, 0.000001)
				assert.InDelta(t, 0.05, upserted[0].OrigEstDollarsPerKWH, 0.000001)
				assert.Len(t, upserted[0].SubDollarsPerKWH, 12)

				// 2. Unconfirmed current hour stores predicted whole-hour DollarsPerKWH alongside raw SubDollarsPerKWH
				assert.False(t, upserted[1].Confirmed)
				assert.InDelta(t, expectedPred, upserted[1].DollarsPerKWH, 0.000001)
				assert.InDelta(t, 0.04, upserted[1].OrigEstDollarsPerKWH, 0.000001)
				assert.Equal(t, []float64{0.04, 0.16}, upserted[1].SubDollarsPerKWH)
			}
			m.AssertExpectations(t)

			// 3. Another Cloud Run instance reading that fresh unconfirmed DB record (< 2m old)
			// immediately gets the predicted whole-hour price without calling the ComEd API.
			c2 := configuredComEdHourly(m)
			c2.apiURL = "http://invalid-should-not-be-called"
			m.On("GetUtilityPrices", mock.Anything, "comed", mock.Anything, mock.Anything).Return(upserted, nil).Once()

			cachedPrice, err := c2.GetCurrentPrice(ctx)
			require.NoError(t, err)
			assert.InDelta(t, expectedPred, cachedPrice.DollarsPerKWH, 0.000001)
			m.AssertExpectations(t)
		})

		t.Run("Calm Below-Estimate Hour Persists And Suppresses False Alarm Peak", func(t *testing.T) {
			m := &storagemock.MockDatabase{}

			// ComEd API returns k=2 calm samples of 3.0 cents ($0.03) during a $0.12 day-ahead forecast peak
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				response := fmt.Sprintf(`[
					{"millisUTC":"%d","price":"3.0"},
					{"millisUTC":"%d","price":"3.0"}
				]`, nowHour.Add(5*time.Minute).UnixMilli(), nowHour.Add(10*time.Minute).UnixMilli())
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(response))
			}))
			defer ts.Close()

			c := configuredComEdHourly(m)
			c.apiURL = ts.URL
			c.client = ts.Client()

			m.On("GetUtilityPrices", mock.Anything, "comed", mock.Anything, mock.Anything).Return([]types.PriceState{
				{
					Price:     types.Price{TSStart: nowHour, TSEnd: nowHour.Add(time.Hour), DollarsPerKWH: 0.12},
					Confirmed: false,
					TSUpdated: nowHour.Add(-12 * time.Hour),
				},
			}, nil).Once()

			var upserted []types.PriceState
			m.On("UpsertUtilityPrices", mock.Anything, "comed", mock.Anything, 0).Run(func(args mock.Arguments) {
				upserted = args.Get(2).([]types.PriceState)
			}).Return(nil).Once()

			price, err := c.GetCurrentPrice(ctx)
			require.NoError(t, err)

			// k = 2, r = 10, sumSoFar = 0.06, latestSample = 0.03 <= E_t (0.12) -> c = 18.0
			// predRem = (18.0*0.03 + 10.0*0.12) / 28.0 = 1.74 / 28.0 = 0.062142857...
			// predHour = (0.06 + 10.0 * 0.062142857...) / 12.0 = 0.0567857...
			expectedPred := (0.06 + 10.0*((18.0*0.03+10.0*0.12)/28.0)) / 12.0
			assert.InDelta(t, expectedPred, price.DollarsPerKWH, 0.000001)
			if assert.Len(t, upserted, 1) {
				assert.False(t, upserted[0].Confirmed)
				assert.InDelta(t, expectedPred, upserted[0].DollarsPerKWH, 0.000001)
				assert.InDelta(t, 0.12, upserted[0].OrigEstDollarsPerKWH, 0.000001)
				assert.Equal(t, []float64{0.03, 0.03}, upserted[0].SubDollarsPerKWH)
			}
			m.AssertExpectations(t)
		})

		t.Run("Sudden Mid-Hour Negative Spike Reverts Fast With c=3.5", func(t *testing.T) {
			m := &storagemock.MockDatabase{}

			// ComEd API returns k=2 samples where hour starts positive (+2.0c = $0.02)
			// and then suddenly spikes negative (-4.0c = -$0.04) under a normal $0.02 day-ahead estimate.
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				response := fmt.Sprintf(`[
					{"millisUTC":"%d","price":"2.0"},
					{"millisUTC":"%d","price":"-4.0"}
				]`, nowHour.Add(5*time.Minute).UnixMilli(), nowHour.Add(10*time.Minute).UnixMilli())
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(response))
			}))
			defer ts.Close()

			c := configuredComEdHourly(m)
			c.apiURL = ts.URL
			c.client = ts.Client()

			m.On("GetUtilityPrices", mock.Anything, "comed", mock.Anything, mock.Anything).Return([]types.PriceState{
				{
					Price:     types.Price{TSStart: nowHour, TSEnd: nowHour.Add(time.Hour), DollarsPerKWH: 0.02},
					Confirmed: false,
					TSUpdated: nowHour.Add(-12 * time.Hour),
				},
			}, nil).Once()

			var upserted []types.PriceState
			m.On("UpsertUtilityPrices", mock.Anything, "comed", mock.Anything, 0).Run(func(args mock.Arguments) {
				upserted = args.Get(2).([]types.PriceState)
			}).Return(nil).Once()

			price, err := c.GetCurrentPrice(ctx)
			require.NoError(t, err)

			// k = 2, r = 10, sumSoFar = 0.02 + (-0.04) = -0.02
			// sub[0] = 0.02 >= 0 and latestSample = -0.04 < 0 -> sudden mid-hour negative drop uses c = 3.5, targetEst = 0.02
			// predRem = (3.5*(-0.04) + 10.0*0.02) / 13.5 = 0.06 / 13.5
			// predHour = (-0.02 + 10.0 * (0.06 / 13.5)) / 12.0
			expectedPred := (-0.02 + 10.0*((3.5*(-0.04)+10.0*0.02)/13.5)) / 12.0
			assert.InDelta(t, expectedPred, price.DollarsPerKWH, 0.000001)
			if assert.Len(t, upserted, 1) {
				assert.False(t, upserted[0].Confirmed)
				assert.InDelta(t, expectedPred, upserted[0].DollarsPerKWH, 0.000001)
				assert.Equal(t, []float64{0.02, -0.04}, upserted[0].SubDollarsPerKWH)
			}
			m.AssertExpectations(t)
		})

		t.Run("Hour Starting Negative Uses Moderate Reversion c=8.0 And Caps Target At 3 Cents", func(t *testing.T) {
			m := &storagemock.MockDatabase{}

			// ComEd API returns k=2 negative samples (-3.0c and -5.0c) while day-ahead OrigEst was an
			// inflated $0.15/kWh peak (e.g., winter polar vortex wind curtailment).
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				response := fmt.Sprintf(`[
					{"millisUTC":"%d","price":"-3.0"},
					{"millisUTC":"%d","price":"-5.0"}
				]`, nowHour.Add(5*time.Minute).UnixMilli(), nowHour.Add(10*time.Minute).UnixMilli())
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(response))
			}))
			defer ts.Close()

			c := configuredComEdHourly(m)
			c.apiURL = ts.URL
			c.client = ts.Client()

			m.On("GetUtilityPrices", mock.Anything, "comed", mock.Anything, mock.Anything).Return([]types.PriceState{
				{
					Price:     types.Price{TSStart: nowHour, TSEnd: nowHour.Add(time.Hour), DollarsPerKWH: 0.15},
					Confirmed: false,
					TSUpdated: nowHour.Add(-12 * time.Hour),
				},
			}, nil).Once()

			var upserted []types.PriceState
			m.On("UpsertUtilityPrices", mock.Anything, "comed", mock.Anything, 0).Run(func(args mock.Arguments) {
				upserted = args.Get(2).([]types.PriceState)
			}).Return(nil).Once()

			price, err := c.GetCurrentPrice(ctx)
			require.NoError(t, err)

			// k = 2, r = 10, sumSoFar = -0.03 + (-0.05) = -0.08
			// sub[0] = -0.03 < 0 and latestSample = -0.05 < 0 -> c = 8.0, targetEst capped at min(0.15, 0.03) = 0.03
			// predRem = (8.0*(-0.05) + 10.0*0.03) / 18.0 = -0.10 / 18.0
			expectedPred := (-0.08 + 10.0*((8.0*(-0.05)+10.0*0.03)/18.0)) / 12.0
			assert.InDelta(t, expectedPred, price.DollarsPerKWH, 0.000001)
			if assert.Len(t, upserted, 1) {
				assert.False(t, upserted[0].Confirmed)
				assert.InDelta(t, expectedPred, upserted[0].DollarsPerKWH, 0.000001)
				assert.InDelta(t, 0.15, upserted[0].OrigEstDollarsPerKWH, 0.000001)
				assert.Equal(t, []float64{-0.03, -0.05}, upserted[0].SubDollarsPerKWH)
			}
			m.AssertExpectations(t)
		})
	})

	t.Run("GetFuturePrices Raw Storage and On-The-Fly Error Adjustment", func(t *testing.T) {
		ctx := context.Background()
		now := time.Now().In(ctLocation)
		nowHour := now.Truncate(time.Hour)
		prevHour := nowHour.Add(-time.Hour)

		// Helper to convert desired ComEd BESH $/kWh back to PJM total_lmp_da ($/MWh)
		hecFactor := (1.0 / 1000.0) * 1.0124 * 1.0002 * (1.0 + 0.0406)
		toLMP := func(dollarsPerKWH float64) float64 {
			return dollarsPerKWH / hecFactor
		}

		t.Run("Negative Error Persistence And Peak-To-OffPeak Ratio Scaling With Raw DB Storage", func(t *testing.T) {
			m := &storagemock.MockDatabase{}

			// PJM Day-Ahead schedule for L = 0..5:
			// L=0 (nowHour): $0.10/kWh
			// L=1 (+1h):     $0.10/kWh (same peak level -> scale = 1.0)
			// L=2 (+2h):     $0.10/kWh (same peak level -> scale = 1.0)
			// L=3 (+3h):     $0.025/kWh (off-peak level -> scale = 0.025 / 0.10 = 0.25)
			// L=4 (+4h):     $0.10/kWh (scale = 1.0)
			// L=5 (+5h):     $0.10/kWh (beyond 4h horizon -> unadjusted $0.10)
			rawEst := []float64{0.10, 0.10, 0.10, 0.025, 0.10, 0.10}
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var items []string
				for i, est := range rawEst {
					tEPT := nowHour.Add(time.Duration(i) * time.Hour).In(etLocation)
					items = append(items, fmt.Sprintf(`{"datetime_beginning_ept":"%s","total_lmp_da":%.8f}`,
						tEPT.Format("2006-01-02T15:04:05"), toLMP(est)))
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte("[" + strings.Join(items, ",") + "]"))
			}))
			defer ts.Close()

			c := configuredComEdHourly(m)
			c.pjmAPIURL = ts.URL
			c.pjmAPIKey = "test-key"
			c.client = ts.Client()

			// DB returns:
			// - prevHour (t-1): Confirmed actual $0.04 vs OrigEst $0.10 -> e_{-1} = -0.06 -> e0Prior = 0.75 * (-0.06) = -0.045
			// - nowHour (t): Unconfirmed with k=3 samples of $0.04 vs OrigEst $0.10 -> e0Obs = -0.06, w_3 = 3/(3+3) = 0.5
			//   -> e0 = 0.5*(-0.06) + 0.5*(-0.045) = -0.0525
			curPredStored := predictWholeHourPrice(0.04, []float64{0.04, 0.04, 0.04}, 0.10)
			m.On("GetUtilityPrices", mock.Anything, "comed", prevHour, nowHour.Add(48*time.Hour)).Return([]types.PriceState{
				{
					Price:                types.Price{TSStart: prevHour, TSEnd: nowHour, DollarsPerKWH: 0.04},
					Confirmed:            true,
					OrigEstDollarsPerKWH: 0.10,
					SubDollarsPerKWH:     []float64{0.04, 0.04, 0.04, 0.04, 0.04, 0.04, 0.04, 0.04, 0.04, 0.04, 0.04, 0.04},
					TSUpdated:            now,
				},
				{
					Price:                types.Price{TSStart: nowHour, TSEnd: nowHour.Add(time.Hour), DollarsPerKWH: curPredStored},
					Confirmed:            false,
					OrigEstDollarsPerKWH: 0.10,
					SubDollarsPerKWH:     []float64{0.04, 0.04, 0.04},
					TSUpdated:            now,
				},
			}, nil).Once()

			var upsertedFuture []types.PriceState
			m.On("UpsertUtilityPrices", mock.Anything, "comed", mock.Anything, 0).Run(func(args mock.Arguments) {
				upsertedFuture = args.Get(2).([]types.PriceState)
			}).Return(nil).Once()

			futures, err := c.GetFuturePrices(ctx)
			require.NoError(t, err)
			require.Len(t, futures, 6)

			// 1. Verify that UpsertUtilityPrices stored the RAW unadjusted PJM prices for L=1..5
			if assert.Len(t, upsertedFuture, 5) {
				for i, u := range upsertedFuture {
					assert.InDelta(t, rawEst[i+1], u.DollarsPerKWH, 0.000001, "DB must store raw PJM price at L=%d", i+1)
					assert.False(t, u.Confirmed)
				}
			}

			// 2. Verify that c.cache also holds the RAW unadjusted PJM prices
			cachedStates := c.cache.GetRange("", nowHour, nowHour.Add(48*time.Hour))
			require.Len(t, cachedStates, 6)
			for i, rawPS := range cachedStates {
				rawPrice := rawPS.DollarsPerKWH
				if rawPS.OrigEstDollarsPerKWH != 0 {
					rawPrice = rawPS.OrigEstDollarsPerKWH
				}
				assert.InDelta(t, rawEst[i], rawPrice, 0.000001, "memory cache must store raw PJM price at L=%d", i)
			}

			// 3. Verify that the returned slice has on-the-fly adjustments applied:
			// e0 = -0.0525, negWeights = [0.75, 0.45, 0.30, 0.20]
			e0 := -0.0525
			// L=0: matches predictWholeHourPrice for nowHour
			assert.InDelta(t, curPredStored, futures[0].DollarsPerKWH, 0.000001)
			// L=1: 0.10 + 0.75 * (-0.0525) * 1.0
			assert.InDelta(t, 0.10+0.75*e0, futures[1].DollarsPerKWH, 0.000001)
			// L=2: 0.10 + 0.45 * (-0.0525) * 1.0
			assert.InDelta(t, 0.10+0.45*e0, futures[2].DollarsPerKWH, 0.000001)
			// L=3 (off-peak $0.025, scale = 0.025 / 0.10 = 0.25): 0.025 + 0.30 * (-0.0525 * 0.25)
			assert.InDelta(t, 0.025+0.30*(e0*0.25), futures[3].DollarsPerKWH, 0.000001)
			// L=4: 0.10 + 0.20 * (-0.0525) * 1.0
			assert.InDelta(t, 0.10+0.20*e0, futures[4].DollarsPerKWH, 0.000001)
			// L=5: unadjusted raw PJM price ($0.10)
			assert.InDelta(t, 0.10, futures[5].DollarsPerKWH, 0.000001)

			m.AssertExpectations(t)
		})

		t.Run("Positive Spike Clamping At 8 Cents And Rapid Decay plus Dynamic Intra-Hour Update", func(t *testing.T) {
			m := &storagemock.MockDatabase{}
			c := configuredComEdHourly(m)
			c.pjmAPIKey = "test-key"

			// Populate c.cachedFuture with 12 raw PJM hours at $0.05/kWh
			var cachedRaw []types.Price
			for i := 0; i < 12; i++ {
				hStart := nowHour.Add(time.Duration(i) * time.Hour)
				cachedRaw = append(cachedRaw, types.Price{
					Provider:      "comed_besh",
					TSStart:       hStart,
					TSEnd:         hStart.Add(time.Hour),
					DollarsPerKWH: 0.05,
				})
			}
			c.cache.StoreMemory("", pricesToStates(cachedRaw, false, now))
			c.cache.MarkCooldownAt("future", now)

			// Case A: At top of hour (k=0 samples in nowHour), prevHour had a massive +$0.25/kWh spike
			// ($0.30 actual vs $0.05 OrigEst).
			// Clamped at +$0.08 -> e0Prior = 0.35 * 0.08 = +0.028.
			c.recordRecentPriceStates([]types.PriceState{
				{
					Price:                types.Price{TSStart: prevHour, TSEnd: nowHour, DollarsPerKWH: 0.30},
					Confirmed:            true,
					OrigEstDollarsPerKWH: 0.05,
					TSUpdated:            now,
				},
			})

			futuresA, err := c.GetFuturePrices(ctx)
			require.NoError(t, err)
			require.Len(t, futuresA, 12)

			// At k=0:
			// L=0 (nowHour): 0.05 + e0Prior (0.028) = 0.078
			// L=1 (+1h):     0.05 + 0.35 * 0.028 = 0.0598
			// L=2 (+2h):     0.05 + 0.15 * 0.028 = 0.0542
			// L=3 (+3h):     0.05 + 0.05 * 0.028 = 0.0514
			// L=4 (+4h):     0.05 + 0.00 * 0.028 = 0.0500
			assert.InDelta(t, 0.05+0.028, futuresA[0].DollarsPerKWH, 0.000001)
			assert.InDelta(t, 0.05+0.35*0.028, futuresA[1].DollarsPerKWH, 0.000001)
			assert.InDelta(t, 0.05+0.15*0.028, futuresA[2].DollarsPerKWH, 0.000001)
			assert.InDelta(t, 0.05+0.05*0.028, futuresA[3].DollarsPerKWH, 0.000001)
			assert.InDelta(t, 0.05, futuresA[4].DollarsPerKWH, 0.000001)

			// Case B: Now 3 five-minute samples arrive in nowHour where the spike has subsided
			// to $0.03/kWh (below the $0.05 estimate!).
			// Without re-fetching PJM, GetFuturePrices dynamically updates using the new state:
			// e0Obs = 0.03 - 0.05 = -0.02, w_3 = 0.5 -> e0 = 0.5*(-0.02) + 0.5*(0.028) = +0.004
			c.recordRecentPriceStates([]types.PriceState{
				{
					Price:                types.Price{TSStart: nowHour, TSEnd: nowHour.Add(time.Hour), DollarsPerKWH: 0.03},
					Confirmed:            false,
					OrigEstDollarsPerKWH: 0.05,
					SubDollarsPerKWH:     []float64{0.03, 0.03, 0.03},
					TSUpdated:            now,
				},
			})

			futuresB, err := c.GetFuturePrices(ctx)
			require.NoError(t, err)
			require.Len(t, futuresB, 12)

			expectedL0 := predictWholeHourPrice(0.03, []float64{0.03, 0.03, 0.03}, 0.05)
			assert.InDelta(t, expectedL0, futuresB[0].DollarsPerKWH, 0.000001)
			assert.InDelta(t, 0.05+0.35*0.004, futuresB[1].DollarsPerKWH, 0.000001)
			assert.InDelta(t, 0.05+0.15*0.004, futuresB[2].DollarsPerKWH, 0.000001)
		})

		t.Run("Direct Firestore Lookup When Uncached And Negative OrigEstDollarsPerKWH", func(t *testing.T) {
			// Verify that if recentPriceStates is not cached (e.g. cold Cloud Run request
			// hitting PJM directly or when cachedFuture is used after recentPriceStates is empty),
			// adjustFuturePrices queries Firestore directly for [nowHour-1h, nowHour+1h).
			// Also verify that negative OrigEstDollarsPerKWH is properly handled (since != 0 is checked).
			m := &storagemock.MockDatabase{}
			c := configuredComEdHourly(m)
			c.pjmAPIKey = "test-key"
			now := time.Now().In(ctLocation)
			nowHour := now.Truncate(time.Hour)
			prevHour := nowHour.Add(-time.Hour)

			// Seed cachedFuture directly (simulating a hit where recentPriceStates was empty)
			// with negative day-ahead estimate (-$0.01/kWh) for nowHour and L=1, and $0.02/kWh thereafter.
			var cached []types.Price
			for i := 0; i < 12; i++ {
				est := 0.02
				if i <= 1 {
					est = -0.01
				}
				cached = append(cached, types.Price{
					Provider:      "comed_besh",
					TSStart:       nowHour.Add(time.Duration(i) * time.Hour),
					TSEnd:         nowHour.Add(time.Duration(i+1) * time.Hour),
					DollarsPerKWH: est,
				})
			}
			c.cache.StoreMemory("", pricesToStates(cached, false, now))
			c.cache.MarkCooldownAt("future", now)

			// Mock Firestore returning prevHour and nowHour with negative OrigEstDollarsPerKWH (-0.01)
			// and actual prices even more negative (-0.03), so error = -0.03 - (-0.01) = -0.02.
			dbRecent := []types.PriceState{
				{
					Price:                types.Price{TSStart: prevHour, TSEnd: nowHour, DollarsPerKWH: -0.03},
					Confirmed:            true,
					OrigEstDollarsPerKWH: -0.01,
					TSUpdated:            now,
				},
				{
					Price:                types.Price{TSStart: nowHour, TSEnd: nowHour.Add(time.Hour), DollarsPerKWH: -0.03},
					Confirmed:            false,
					OrigEstDollarsPerKWH: -0.01,
					SubDollarsPerKWH:     []float64{-0.03, -0.03, -0.03},
					TSUpdated:            now,
				},
			}
			m.On("GetUtilityPrices", mock.Anything, "comed", prevHour, nowHour.Add(time.Hour)).Return(dbRecent, nil).Once()

			futures, err := c.GetFuturePrices(ctx)
			require.NoError(t, err)
			require.Len(t, futures, 12)

			// L=0 (nowHour): predictWholeHourPrice with negative OrigEst (-0.01) and negative samples (-0.03):
			// targetEst = min(-0.01, 0.03) = -0.01, c = 8.0, w = 8/(8+9) = 8/17
			// remPred = (8/17)*(-0.03) + (9/17)*(-0.01)
			expectedL0 := predictWholeHourPrice(-0.03, []float64{-0.03, -0.03, -0.03}, -0.01)
			assert.InDelta(t, expectedL0, futures[0].DollarsPerKWH, 0.000001)

			// ePrev = 0.75*(-0.03 - (-0.01)) = 0.75*(-0.02) = -0.015
			// e0Obs = -0.03 - (-0.01) = -0.02, w_3 = 3/(3+3) = 0.5
			// e0 = 0.5*(-0.02) + 0.5*(-0.015) = -0.0175
			// L=1: scale = max(-0.01, 0.015) / max(-0.01, 0.030) = 0.5 -> eEff = -0.0175 * 0.5
			// L=2: scale = max(0.02, 0.015) / max(-0.01, 0.030) = 2/3 -> eEff = -0.0175 * (2/3)
			// Since eEff < 0, negative decay weights (0.75 for L=1, 0.45 for L=2) apply:
			assert.InDelta(t, -0.01+0.75*(-0.0175*0.5), futures[1].DollarsPerKWH, 0.000001)
			assert.InDelta(t, 0.02+0.45*(-0.0175*(0.02/0.03)), futures[2].DollarsPerKWH, 0.000001)

			m.AssertExpectations(t)
		})

		t.Run("Prior Peak Hour Error Scaled Before Propagating To Off-Peak Future Hours", func(t *testing.T) {
			m := &storagemock.MockDatabase{}
			c := configuredComEdHourly(m)
			c.pjmAPIKey = "test-key"

			// prevHour had a large false-alarm Day-Ahead peak ($0.18 est vs $0.04 actual -> ePrev = -$0.14).
			// nowHour transitions to a much lower Day-Ahead estimate ($0.05), followed by $0.035 (L=1) and $0.035 (L=2).
			// Without scaling e0Prior to nowHour's baseline, e0Prior (-$0.105) would be divided by eRef ($0.05)
			// instead of prevHour's $0.18, over-subtracting from L=1 and dragging it negative.
			rawPrices := []types.Price{
				{Provider: "comed_besh", TSStart: nowHour, TSEnd: nowHour.Add(time.Hour), DollarsPerKWH: 0.05},
				{Provider: "comed_besh", TSStart: nowHour.Add(time.Hour), TSEnd: nowHour.Add(2 * time.Hour), DollarsPerKWH: 0.035},
				{Provider: "comed_besh", TSStart: nowHour.Add(2 * time.Hour), TSEnd: nowHour.Add(3 * time.Hour), DollarsPerKWH: 0.035},
			}
			c.cache.StoreMemory("", pricesToStates(rawPrices, false, now))
			c.cache.MarkCooldownAt("future", now)

			c.recordRecentPriceStates([]types.PriceState{
				{
					Price:                types.Price{TSStart: prevHour, TSEnd: nowHour, DollarsPerKWH: 0.04},
					Confirmed:            true,
					OrigEstDollarsPerKWH: 0.18,
					TSUpdated:            now,
				},
			})

			// Case A: k = 0 samples in nowHour.
			// Raw e0Prior = 0.75 * (0.04 - 0.18) = -0.105.
			// Scaled to nowHour ($0.05 / $0.18): e0PriorScaled = -0.105 * (0.05 / 0.18).
			// L=0: 0.05 + e0PriorScaled * 1.0 = 0.05 + (-0.105) * (0.05 / 0.18).
			// L=1: scale = 0.035 / 0.05 -> telescopes to (-0.105) * (0.035 / 0.18), decay = 0.75.
			// L=2: scale = 0.035 / 0.05 -> telescopes to (-0.105) * (0.035 / 0.18), decay = 0.45.
			futuresA, err := c.GetFuturePrices(ctx)
			require.NoError(t, err)
			require.Len(t, futuresA, 3)

			rawPrior := 0.75 * (0.04 - 0.18)
			scaledPrior := rawPrior * (0.05 / 0.18)
			assert.InDelta(t, 0.05+scaledPrior, futuresA[0].DollarsPerKWH, 0.000001)
			assert.InDelta(t, 0.035+0.75*(rawPrior*(0.035/0.18)), futuresA[1].DollarsPerKWH, 0.000001)
			assert.InDelta(t, 0.035+0.45*(rawPrior*(0.035/0.18)), futuresA[2].DollarsPerKWH, 0.000001)
			assert.Greater(t, futuresA[1].DollarsPerKWH, 0.015, "L=1 must not be dragged negative by unscaled prior peak error")

			// Case B: k = 1 sample arrives in nowHour at $0.032 (e0Obs = 0.032 - 0.05 = -0.018).
			// w_1 = 1 / (1 + 3) = 0.25 -> e0 = 0.25 * (-0.018) + 0.75 * scaledPrior.
			c.recordRecentPriceStates([]types.PriceState{
				{
					Price:                types.Price{TSStart: nowHour, TSEnd: nowHour.Add(time.Hour), DollarsPerKWH: 0.032},
					Confirmed:            false,
					OrigEstDollarsPerKWH: 0.05,
					SubDollarsPerKWH:     []float64{0.032},
					TSUpdated:            now,
				},
			})

			futuresB, err := c.GetFuturePrices(ctx)
			require.NoError(t, err)
			require.Len(t, futuresB, 3)

			e0B := 0.25*(0.032-0.05) + 0.75*scaledPrior
			assert.InDelta(t, 0.035+0.75*(e0B*(0.035/0.05)), futuresB[1].DollarsPerKWH, 0.000001)

			// Case C: Peak ($0.18) transitioning directly into a sub-baseline nowHour ($0.01 < $0.030).
			// priorScale uses $0.030 floor on numerator so L=0 and L=1 telescope cleanly to 0.015 / 0.18
			// without double-dampening.
			c2 := configuredComEdHourly(m)
			c2.pjmAPIKey = "test-key"
			lowPrices := []types.Price{
				{Provider: "comed_besh", TSStart: nowHour, TSEnd: nowHour.Add(time.Hour), DollarsPerKWH: 0.01},
				{Provider: "comed_besh", TSStart: nowHour.Add(time.Hour), TSEnd: nowHour.Add(2 * time.Hour), DollarsPerKWH: 0.01},
			}
			c2.cache.StoreMemory("", pricesToStates(lowPrices, false, now))
			c2.cache.MarkCooldownAt("future", now)
			c2.recordRecentPriceStates([]types.PriceState{
				{
					Price:                types.Price{TSStart: prevHour, TSEnd: nowHour, DollarsPerKWH: 0.04},
					Confirmed:            true,
					OrigEstDollarsPerKWH: 0.18,
					TSUpdated:            now,
				},
			})

			futuresC, err := c2.GetFuturePrices(ctx)
			require.NoError(t, err)
			require.Len(t, futuresC, 2)

			assert.InDelta(t, 0.01+rawPrior*(0.015/0.18), futuresC[0].DollarsPerKWH, 0.000001)
			assert.InDelta(t, 0.01+0.75*(rawPrior*(0.015/0.18)), futuresC[1].DollarsPerKWH, 0.000001)
		})
	})

	t.Run("GetConfirmedPrices Mid-Hour Historical End Overlap Semantics", func(t *testing.T) {
		ctx := context.Background()
		nowCT := time.Date(2026, time.July, 15, 14, 20, 0, 0, ctLocation)
		h10 := time.Date(2026, time.July, 14, 10, 0, 0, 0, ctLocation)
		h11 := h10.Add(time.Hour)
		h14Today := time.Date(2026, time.July, 15, 14, 0, 0, 0, ctLocation)

		c := newBaseComEdHourly(nil)
		c.nowFunc = func() time.Time { return nowCT }
		c.cache.StoreMemory("", []types.PriceState{
			{Price: types.Price{TSStart: h10, TSEnd: h11, DollarsPerKWH: 0.04}, Confirmed: true},
			{Price: types.Price{TSStart: h11, TSEnd: h11.Add(time.Hour), DollarsPerKWH: 0.05}, Confirmed: true},
		})

		// Mid-hour historical end [10:00, 10:30) includes the overlapping 10:00-11:00 hour
		prices, err := c.GetConfirmedPrices(ctx, h10, h10.Add(30*time.Minute))
		require.NoError(t, err)
		if assert.Len(t, prices, 1) {
			assert.Equal(t, h10, prices[0].TSStart)
			assert.InDelta(t, 0.04, prices[0].DollarsPerKWH, 1e-6)
		}

		// Sub-hour range [10:15, 10:45) includes the overlapping 10:00-11:00 hour
		prices, err = c.GetConfirmedPrices(ctx, h10.Add(15*time.Minute), h10.Add(45*time.Minute))
		require.NoError(t, err)
		if assert.Len(t, prices, 1) {
			assert.Equal(t, h10, prices[0].TSStart)
		}

		// Multi-hour range ending mid-hour [10:00, 11:15) includes both 10:00 and 11:00
		prices, err = c.GetConfirmedPrices(ctx, h10, h11.Add(15*time.Minute))
		require.NoError(t, err)
		if assert.Len(t, prices, 2) {
			assert.Equal(t, h10, prices[0].TSStart)
			assert.Equal(t, h11, prices[1].TSStart)
		}

		// Empty and inverted mid-hour ranges return empty without fetching
		empty, err := c.GetConfirmedPrices(ctx, h10.Add(15*time.Minute), h10.Add(15*time.Minute))
		require.NoError(t, err)
		assert.Empty(t, empty)

		inverted, err := c.GetConfirmedPrices(ctx, h10.Add(30*time.Minute), h10.Add(15*time.Minute))
		require.NoError(t, err)
		assert.Empty(t, inverted)

		// Mid-hour end inside the current in-progress hour is still clamped to maxEnd (14:00)
		inProgress, err := c.GetConfirmedPrices(ctx, h14Today, h14Today.Add(15*time.Minute))
		require.NoError(t, err)
		assert.Empty(t, inProgress)
	})

	t.Run("GetFuturePrices At 23:00 CT Does Not Duplicate NowHour From DB", func(t *testing.T) {
		ctx := context.Background()
		nowCT := time.Date(2026, time.July, 15, 23, 10, 0, 0, ctLocation)
		nowHour := nowCT.Truncate(time.Hour) // 23:00 CT

		m := &storagemock.MockDatabase{}
		c := configuredComEdHourly(m)
		c.pjmAPIKey = "FAKE_PJM_KEY"
		c.nowFunc = func() time.Time { return nowCT }
		// Pre-seed cache with only nowHour (23:00 CT)
		c.cache.StoreMemory("", []types.PriceState{
			{Price: types.Price{Provider: "comed_besh", TSStart: nowHour, TSEnd: nowHour.Add(time.Hour), DollarsPerKWH: 0.04}},
		})

		// DB returns 22:00, 23:00, and 12 hours of tomorrow
		dbRows := []types.PriceState{
			{Price: types.Price{Provider: "comed_besh", TSStart: nowHour.Add(-time.Hour).UTC(), TSEnd: nowHour.UTC(), DollarsPerKWH: 0.03}, Confirmed: true, OrigEstDollarsPerKWH: 0.03},
			{Price: types.Price{Provider: "comed_besh", TSStart: nowHour.UTC(), TSEnd: nowHour.Add(time.Hour).UTC(), DollarsPerKWH: 0.04}, Confirmed: false, OrigEstDollarsPerKWH: 0.04},
		}
		for i := 1; i <= 12; i++ {
			ts := nowHour.Add(time.Duration(i) * time.Hour)
			dbRows = append(dbRows, types.PriceState{
				Price:     types.Price{Provider: "comed_besh", TSStart: ts.UTC(), TSEnd: ts.Add(time.Hour).UTC(), DollarsPerKWH: 0.05},
				Confirmed: false,
			})
		}
		m.On("GetUtilityPrices", mock.Anything, "comed", nowHour.Add(-time.Hour), nowHour.Add(48*time.Hour)).Return(dbRows, nil).Once()

		futures, err := c.GetFuturePrices(ctx)
		require.NoError(t, err)
		// Must have 13 distinct hours (23:00 + 12 tomorrow hours), NOT 14 with duplicate 23:00!
		if assert.Len(t, futures, 13) {
			assert.Equal(t, ctLocation, futures[0].TSStart.Location())
			assert.True(t, futures[0].TSStart.Equal(nowHour))
			assert.True(t, futures[1].TSStart.Equal(nowHour.Add(time.Hour)))
		}
		m.AssertExpectations(t)
	})

	t.Run("GetCurrentPrice Does Not Wipe OrigEst On Transient DB Read Error", func(t *testing.T) {
		ctx := context.Background()
		nowCT := time.Date(2026, time.July, 15, 14, 10, 0, 0, ctLocation)
		nowHour := nowCT.Truncate(time.Hour)
		start := nowCT.Add(-6 * time.Hour).Truncate(time.Hour)
		dbEnd := nowHour.Add(time.Hour)

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `[{"millisUTC":"%d","price":"5.0"}]`, nowHour.Add(5*time.Minute).UnixMilli())
		}))
		defer ts.Close()

		m := &storagemock.MockDatabase{}
		// Simulate transient DB read failure
		m.On("GetUtilityPrices", mock.Anything, "comed", start, dbEnd).Return([]types.PriceState{}, fmt.Errorf("firestore timeout")).Once()
		// UpsertUtilityPrices must NOT be called with OrigEstDollarsPerKWH == 0!

		c := configuredComEdHourly(m)
		c.apiURL = ts.URL
		c.client = ts.Client()
		c.nowFunc = func() time.Time { return nowCT }

		p, err := c.GetCurrentPrice(ctx)
		require.NoError(t, err)
		assert.InDelta(t, 0.05, p.DollarsPerKWH, 1e-6)
		m.AssertNotCalled(t, "UpsertUtilityPrices", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		m.AssertExpectations(t)
	})

	t.Run("GetConfirmedPrices Caches In L1 On Transient DB Read Error", func(t *testing.T) {
		ctx := context.Background()
		nowCT := time.Date(2026, time.July, 15, 14, 10, 0, 0, ctLocation)
		h10 := time.Date(2026, time.July, 15, 10, 0, 0, 0, ctLocation)
		h12 := time.Date(2026, time.July, 15, 12, 0, 0, 0, ctLocation)

		apiCalls := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			apiCalls++
			w.Header().Set("Content-Type", "application/json")
			var items []string
			for _, h := range []time.Time{h10, h10.Add(time.Hour)} {
				for m := 0; m < 12; m++ {
					items = append(items, fmt.Sprintf(`{"millisUTC":"%d","price":"4.0"}`, h.Add(time.Duration(m)*5*time.Minute).UnixMilli()))
				}
			}
			_, _ = w.Write([]byte("[" + strings.Join(items, ",") + "]"))
		}))
		defer ts.Close()

		m := &storagemock.MockDatabase{}
		m.On("GetUtilityPrices", mock.Anything, "comed", h10, h12).Return([]types.PriceState{}, fmt.Errorf("firestore timeout")).Once()

		c := configuredComEdHourly(m)
		c.apiURL = ts.URL
		c.client = ts.Client()
		c.nowFunc = func() time.Time { return nowCT }

		prices, err := c.GetConfirmedPrices(ctx, h10, h12)
		require.NoError(t, err)
		require.Len(t, prices, 2)
		assert.Equal(t, 1, apiCalls)
		m.AssertNotCalled(t, "UpsertUtilityPrices", mock.Anything, mock.Anything, mock.Anything, mock.Anything)

		// Second call must hit L1 cache without calling Firestore or ComEd API again
		prices2, err := c.GetConfirmedPrices(ctx, h10, h12)
		require.NoError(t, err)
		require.Len(t, prices2, 2)
		assert.Equal(t, 1, apiCalls)
		m.AssertExpectations(t)
	})

	t.Run("GetFuturePrices Does Not Overwrite Concurrent Real-Time Samples", func(t *testing.T) {
		ctx := context.Background()
		nowCT := time.Date(2026, time.July, 15, 14, 10, 0, 0, ctLocation)
		nowHour := nowCT.Truncate(time.Hour)
		nextHour := nowHour.Add(time.Hour)

		m := &storagemock.MockDatabase{}
		c := configuredComEdHourly(m)
		c.pjmAPIKey = "test-key"
		c.nowFunc = func() time.Time { return nowCT }

		// PJM server simulates a concurrent GetCurrentPrice populating nowHour in L1
		// after GetFuturePrices loaded a stale day-ahead-only row from Firestore.
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c.recordRecentPriceStates([]types.PriceState{
				{
					Price:                types.Price{TSStart: nowHour, TSEnd: nextHour, DollarsPerKWH: 0.06},
					Confirmed:            false,
					OrigEstDollarsPerKWH: 0.08,
					SubDollarsPerKWH:     []float64{0.04},
					TSUpdated:            nowCT,
				},
			})
			w.Header().Set("Content-Type", "application/json")
			locET, _ := time.LoadLocation("America/New_York")
			_, _ = fmt.Fprintf(w, `[
				{"datetime_beginning_ept":"%s","total_lmp_da":80.0},
				{"datetime_beginning_ept":"%s","total_lmp_da":90.0}
			]`, nowHour.In(locET).Format("2006-01-02T15:04:05"), nextHour.In(locET).Format("2006-01-02T15:04:05"))
		}))
		defer ts.Close()
		c.pjmAPIURL = ts.URL
		c.client = ts.Client()

		// DB initially has a day-ahead-only row for nowHour (no SubDollarsPerKWH)
		staleDBNow := types.PriceState{
			Price:     types.Price{TSStart: nowHour, TSEnd: nextHour, DollarsPerKWH: 0.08},
			Confirmed: false,
			TSUpdated: nowCT.Add(-time.Hour),
		}
		m.On("GetUtilityPrices", mock.Anything, "comed", nowHour.Add(-time.Hour), nowHour.Add(48*time.Hour)).Return([]types.PriceState{staleDBNow}, nil).Once()
		// Upsert must only write nextHour, never overwriting nowHour with SubDollarsPerKWH == nil
		m.On("UpsertUtilityPrices", mock.Anything, "comed", mock.MatchedBy(func(states []types.PriceState) bool {
			for _, s := range states {
				if s.TSStart.Equal(nowHour) && len(s.SubDollarsPerKWH) == 0 {
					return false
				}
			}
			return len(states) == 1 && states[0].TSStart.Equal(nextHour)
		}), mock.Anything).Return(nil).Once()

		futures, err := c.GetFuturePrices(ctx)
		require.NoError(t, err)
		require.Len(t, futures, 2)

		slot, ok := c.cache.GetSlot("", nowHour)
		require.True(t, ok)
		assert.Equal(t, []float64{0.04}, slot.SubDollarsPerKWH, "nowHour real-time samples must survive concurrent GetFuturePrices")
		m.AssertExpectations(t)
	})
}

func TestComEdUtilityInfo(t *testing.T) {
	info := comEdUtilityInfo()

	assert.Equal(t, "comed", info.ID)
	assert.Equal(t, "Commonwealth Edison (ComEd)", info.Name)
	require.Len(t, info.Rates, 3, "comed should have exactly 3 rates")

	// BESH rate
	rateBESH := info.Rates[0]
	assert.Equal(t, "comed_besh", rateBESH.ID)
	assert.NotEmpty(t, rateBESH.Name)
	require.Len(t, rateBESH.Options, 3, "comed_besh should have exactly 3 options")

	t.Run("BESH RateClass option", func(t *testing.T) {
		opt := rateBESH.Options[0]
		assert.Equal(t, "rateClass", opt.Field)
		assert.Equal(t, types.UtilityOptionTypeSelect, opt.Type)
		require.Len(t, opt.Choices, 4, "rateClass should have 4 choices")

		choiceValues := make([]string, len(opt.Choices))
		for i, c := range opt.Choices {
			choiceValues[i] = c.Value
		}
		assert.Contains(t, choiceValues, ComEdRateClassSingleFamilyResidenceWithoutElectricSpaceHeat)
		assert.Contains(t, choiceValues, ComEdRateClassMultiFamilyResidenceWithoutElectricSpaceHeat)
		assert.Contains(t, choiceValues, ComEdRateClassSingleFamilyResidenceWithElectricSpaceHeat)
		assert.Contains(t, choiceValues, ComEdRateClassMultiFamilyResidenceWithElectricSpaceHeat)

		assert.Equal(t, ComEdRateClassSingleFamilyResidenceWithoutElectricSpaceHeat, opt.Default)
	})

	t.Run("BESH VariableDeliveryRate option", func(t *testing.T) {
		opt := rateBESH.Options[1]
		assert.Equal(t, "variableDeliveryRate", opt.Field)
		assert.Equal(t, types.UtilityOptionTypeSwitch, opt.Type)
		assert.NotEmpty(t, opt.Description)
		assert.Equal(t, false, opt.Default)
	})

	// BES rate
	rateBES := info.Rates[1]
	assert.Equal(t, "comed_bes", rateBES.ID)
	assert.NotEmpty(t, rateBES.Name)
	require.Len(t, rateBES.Options, 3, "comed_bes should have exactly 3 options")

	// BEST rate
	rateBEST := info.Rates[2]
	assert.Equal(t, "comed_best", rateBEST.ID)
	assert.NotEmpty(t, rateBEST.Name)
	require.Len(t, rateBEST.Options, 3, "comed_best should have exactly 3 options")

	t.Run("BEST VariableDeliveryRate hidden option", func(t *testing.T) {
		opt := rateBEST.Options[1]
		assert.Equal(t, "variableDeliveryRate", opt.Field)
		assert.Equal(t, types.UtilityOptionTypeSwitch, opt.Type)
		assert.True(t, opt.Hidden)
		assert.Equal(t, true, opt.Default)
	})
}
