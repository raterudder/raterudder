package utility

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/storage/storagemock"
	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestPriceStateCache(t *testing.T) {
	t.Run("StoreMemory And GetSlot Defensive Copies And TZ Normalization", func(t *testing.T) {
		now := time.Date(2026, time.July, 15, 12, 0, 0, 0, ctLocation)
		c := newPriceStateCache(nil, func(p string) string { return "test_" + p }, ctLocation, time.Hour, func() time.Time { return now })

		slotUTC := time.Date(2026, time.July, 15, 15, 0, 0, 0, time.UTC)
		inputSubs := []float64{0.03, 0.04}
		c.StoreMemory("zoneA", []types.PriceState{
			{
				Price: types.Price{
					Provider:      "test",
					TSStart:       slotUTC,
					TSEnd:         slotUTC.Add(time.Hour),
					DollarsPerKWH: 0.035,
				},
				Confirmed:        false,
				SubDollarsPerKWH: inputSubs,
			},
		})

		got, ok := c.GetSlot("zoneA", slotUTC)
		require.True(t, ok)
		assert.Equal(t, ctLocation, got.TSStart.Location())
		assert.Equal(t, ctLocation, got.TSEnd.Location())
		assert.Equal(t, []float64{0.03, 0.04}, got.SubDollarsPerKWH)

		// Mutate returned slice to ensure GetSlot cloned it
		got.SubDollarsPerKWH[1] = 888.0
		got2, ok := c.GetSlot("zoneA", slotUTC)
		require.True(t, ok)
		assert.Equal(t, []float64{0.03, 0.04}, got2.SubDollarsPerKWH)
	})

	t.Run("StoreMemory Protects Confirmed Against Downgrade", func(t *testing.T) {
		now := time.Date(2026, time.July, 15, 12, 0, 0, 0, ctLocation)
		c := newPriceStateCache(nil, func(string) string { return "test" }, ctLocation, time.Hour, func() time.Time { return now })

		ts := time.Date(2026, time.July, 15, 10, 0, 0, 0, ctLocation)
		c.StoreMemory("", []types.PriceState{
			{
				Price:     types.Price{TSStart: ts, TSEnd: ts.Add(time.Hour), DollarsPerKWH: 0.05},
				Confirmed: true,
			},
		})

		// Attempt to downgrade confirmed slot with unconfirmed price
		c.StoreMemory("", []types.PriceState{
			{
				Price:     types.Price{TSStart: ts, TSEnd: ts.Add(time.Hour), DollarsPerKWH: 0.99},
				Confirmed: false,
			},
		})

		got, ok := c.GetSlot("", ts)
		require.True(t, ok)
		assert.True(t, got.Confirmed)
		assert.InDelta(t, 0.05, got.DollarsPerKWH, 1e-9)
	})

	t.Run("Retention Pruning Bounds Memory Without Dropping Historical DB Loads", func(t *testing.T) {
		ctx := context.Background()
		now := time.Date(2026, time.July, 15, 12, 0, 0, 0, ctLocation)
		mockDB := &storagemock.MockDatabase{}
		c := newPriceStateCache(mockDB, func(p string) string { return "test_" + p }, ctLocation, time.Hour, func() time.Time { return now })

		oldStart := now.AddDate(0, 0, -45).Truncate(time.Hour)
		oldEnd := oldStart.Add(2 * time.Hour)
		dbRows := []types.PriceState{
			{Price: types.Price{TSStart: oldStart.UTC(), TSEnd: oldStart.Add(time.Hour).UTC(), DollarsPerKWH: 0.04}, Confirmed: true},
			{Price: types.Price{TSStart: oldStart.Add(time.Hour).UTC(), TSEnd: oldEnd.UTC(), DollarsPerKWH: 0.06}, Confirmed: true},
		}
		mockDB.On("GetUtilityPrices", mock.Anything, "test_p1", oldStart, oldEnd).Return(dbRows, nil).Once()

		loaded, err := c.LoadDB(ctx, "p1", oldStart, oldEnd)
		require.NoError(t, err)
		if assert.Len(t, loaded, 2) {
			assert.Equal(t, ctLocation, loaded[0].TSStart.Location())
			assert.InDelta(t, 0.04, loaded[0].DollarsPerKWH, 1e-9)
			assert.InDelta(t, 0.06, loaded[1].DollarsPerKWH, 1e-9)
		}

		// Older than 30 days must NOT remain in L1 memory
		_, inMem := c.GetSlot("p1", oldStart)
		assert.False(t, inMem, "slots older than retention must not be retained in L1")

		// Verify recent slot is retained and later evicted when clock advances > 30 days
		recent := now.Add(-time.Hour).Truncate(time.Hour)
		c.StoreMemory("p1", []types.PriceState{
			{Price: types.Price{TSStart: recent, TSEnd: recent.Add(time.Hour), DollarsPerKWH: 0.07}, Confirmed: true},
		})
		_, ok := c.GetSlot("p1", recent)
		assert.True(t, ok)

		now = now.AddDate(0, 0, 31)
		c.StoreMemory("p1", []types.PriceState{
			{Price: types.Price{TSStart: now, TSEnd: now.Add(time.Hour), DollarsPerKWH: 0.08}, Confirmed: true},
		})
		_, stillInMem := c.GetSlot("p1", recent)
		assert.False(t, stillInMem, "expired slot must be pruned once clock advances past retention")

		mockDB.AssertExpectations(t)
	})

	t.Run("Persist Diffs Unchanged Protects Confirmed And Refreshes Partial Sample Cooldown", func(t *testing.T) {
		ctx := context.Background()
		now := time.Date(2026, time.July, 15, 12, 0, 0, 0, ctLocation)
		mockDB := &storagemock.MockDatabase{}
		c := newPriceStateCache(mockDB, func(string) string { return "comed" }, ctLocation, time.Hour, func() time.Time { return now })
		c.unconfirmedRefreshInterval = 2 * time.Minute

		h1 := time.Date(2026, time.July, 15, 10, 0, 0, 0, ctLocation)
		h2 := h1.Add(time.Hour)

		// 1. Initial persist writes both slots
		initial := []types.PriceState{
			{Price: types.Price{TSStart: h1, TSEnd: h2, DollarsPerKWH: 0.05}, Confirmed: true, TSUpdated: now},
			{Price: types.Price{TSStart: h2, TSEnd: h2.Add(time.Hour), DollarsPerKWH: 0.06}, Confirmed: false, TSUpdated: now, SubDollarsPerKWH: []float64{0.06, 0.06}},
		}
		mockDB.On("UpsertUtilityPrices", mock.Anything, "comed", mock.MatchedBy(func(s []types.PriceState) bool {
			return len(s) == 2
		}), 0).Return(nil).Once()
		require.NoError(t, c.Persist(ctx, "", initial))

		// 2. Identical persist 1 minute later (< 2m) performs 0 DB writes
		now = now.Add(time.Minute)
		same := []types.PriceState{
			{Price: types.Price{TSStart: h1, TSEnd: h2, DollarsPerKWH: 0.05}, Confirmed: true, TSUpdated: now},
			{Price: types.Price{TSStart: h2, TSEnd: h2.Add(time.Hour), DollarsPerKWH: 0.06}, Confirmed: false, TSUpdated: now, SubDollarsPerKWH: []float64{0.06, 0.06}},
		}
		require.NoError(t, c.Persist(ctx, "", same))

		// 3. Attempting to downgrade confirmed h1 to unconfirmed is skipped; h2 after >= 2m IS refreshed
		now = now.Add(2 * time.Minute)
		update := []types.PriceState{
			{Price: types.Price{TSStart: h1, TSEnd: h2, DollarsPerKWH: 0.99}, Confirmed: false, TSUpdated: now},
			{Price: types.Price{TSStart: h2, TSEnd: h2.Add(time.Hour), DollarsPerKWH: 0.06}, Confirmed: false, TSUpdated: now, SubDollarsPerKWH: []float64{0.06, 0.06}},
		}
		mockDB.On("UpsertUtilityPrices", mock.Anything, "comed", mock.MatchedBy(func(s []types.PriceState) bool {
			return len(s) == 1 && s[0].TSStart.Equal(h2)
		}), 0).Return(nil).Once()
		require.NoError(t, c.Persist(ctx, "", update))

		// Verify L1 slots were populated by Persist and confirmed h1 was not downgraded
		gotH1, ok := c.GetSlot("", h1)
		require.True(t, ok)
		assert.True(t, gotH1.Confirmed)
		assert.InDelta(t, 0.05, gotH1.DollarsPerKWH, 1e-9)

		gotH2, ok := c.GetSlot("", h2)
		require.True(t, ok)
		assert.InDelta(t, 0.06, gotH2.DollarsPerKWH, 1e-9)

		mockDB.AssertExpectations(t)
	})

	t.Run("Persist Populates L1 When DB Is Nil Or Upsert Fails", func(t *testing.T) {
		ctx := context.Background()
		now := time.Date(2026, time.July, 15, 12, 0, 0, 0, ctLocation)
		h1 := time.Date(2026, time.July, 15, 10, 0, 0, 0, ctLocation)
		oldSlot := now.AddDate(0, 0, -45).Truncate(time.Hour)

		// 1. Nil DB: Persist still populates L1 for recent slots and skips >retention slots
		nilDBCache := newPriceStateCache(nil, func(string) string { return "test" }, ctLocation, time.Hour, func() time.Time { return now })
		require.NoError(t, nilDBCache.Persist(ctx, "", []types.PriceState{
			{Price: types.Price{TSStart: h1, TSEnd: h1.Add(time.Hour), DollarsPerKWH: 0.05}, Confirmed: true},
			{Price: types.Price{TSStart: oldSlot, TSEnd: oldSlot.Add(time.Hour), DollarsPerKWH: 0.02}, Confirmed: true},
		}))
		got, ok := nilDBCache.GetSlot("", h1)
		require.True(t, ok)
		assert.InDelta(t, 0.05, got.DollarsPerKWH, 1e-9)
		_, oldInMem := nilDBCache.GetSlot("", oldSlot)
		assert.False(t, oldInMem, "slots older than retention must not be stored in L1 by Persist")

		// 2. Failing DB upsert: L1 is still populated, but persisted tracking is NOT updated so next call retries DB
		mockDB := &storagemock.MockDatabase{}
		c := newPriceStateCache(mockDB, func(string) string { return "test" }, ctLocation, time.Hour, func() time.Time { return now })
		states := []types.PriceState{
			{Price: types.Price{TSStart: h1, TSEnd: h1.Add(time.Hour), DollarsPerKWH: 0.07}, Confirmed: true},
		}
		mockDB.On("UpsertUtilityPrices", mock.Anything, "test", mock.Anything, 0).Return(assert.AnError).Once()
		require.Error(t, c.Persist(ctx, "", states))

		gotAfterErr, ok := c.GetSlot("", h1)
		require.True(t, ok, "L1 must still be populated even if DB upsert fails")
		assert.InDelta(t, 0.07, gotAfterErr.DollarsPerKWH, 1e-9)

		mockDB.On("UpsertUtilityPrices", mock.Anything, "test", mock.Anything, 0).Return(nil).Once()
		require.NoError(t, c.Persist(ctx, "", states), "subsequent Persist must retry DB after prior upsert error")
		mockDB.AssertExpectations(t)
	})

	t.Run("GetPricesInRange DST Transitions And RequireConfirmed", func(t *testing.T) {
		springDay := time.Date(2026, time.March, 8, 0, 0, 0, 0, ctLocation)
		springEnd := springDay.AddDate(0, 0, 1) // 23 elapsed hours
		c := newPriceStateCache(nil, func(string) string { return "test" }, ctLocation, time.Hour, func() time.Time { return springEnd })

		var states []types.PriceState
		for i := 0; i < 23; i++ {
			ts := springDay.Add(time.Duration(i) * time.Hour)
			states = append(states, types.PriceState{
				Price:     types.Price{TSStart: ts, TSEnd: ts.Add(time.Hour), DollarsPerKWH: 0.01 * float64(i+1)},
				Confirmed: i < 22, // last hour unconfirmed
			})
		}
		c.StoreMemory("", states)

		prices, coveredAll := c.GetPricesInRange("", springDay, springEnd, springDay, springEnd, false)
		assert.True(t, coveredAll)
		assert.Len(t, prices, 23)

		_, coveredConfirmed := c.GetPricesInRange("", springDay, springEnd, springDay, springEnd, true)
		assert.False(t, coveredConfirmed, "last hour is unconfirmed so requireConfirmed must be false")

		latest, found := c.LatestSlotBefore("", springDay, springDay.Add(5*time.Hour))
		require.True(t, found)
		assert.Equal(t, springDay.Add(4*time.Hour), latest.TSStart)
	})

	t.Run("Cooldowns Expiration And Pruning", func(t *testing.T) {
		now := time.Date(2026, time.July, 15, 12, 0, 0, 0, ctLocation)
		c := newPriceStateCache(nil, func(string) string { return "test" }, ctLocation, time.Hour, func() time.Time { return now })

		_, cooling := c.InCooldown("future", 5*time.Minute)
		assert.False(t, cooling)

		c.MarkCooldown("future")
		ts, cooling := c.InCooldown("future", 5*time.Minute)
		assert.True(t, cooling)
		assert.Equal(t, now, ts)

		now = now.Add(5 * time.Minute)
		_, cooling = c.InCooldown("future", 5*time.Minute)
		assert.False(t, cooling)

		// Advance past 24h and mark another key -> old cooldown is pruned
		now = now.Add(25 * time.Hour)
		c.MarkCooldown("other")
		assert.True(t, c.LastCooldown("future").IsZero(), "stale cooldown older than 24h must be pruned")
	})

	t.Run("LoadDB Prefers More SubSamples And Protects Against Sample Wipe", func(t *testing.T) {
		ctx := context.Background()
		now := time.Date(2026, time.July, 15, 14, 0, 10, 0, ctLocation)
		h14 := now.Truncate(time.Hour)
		m := &storagemock.MockDatabase{}
		c := newPriceStateCache(m, func(string) string { return "comed" }, ctLocation, time.Hour, func() time.Time { return now })

		// L1 has day-ahead-only slot with a newer TSUpdated than the DB record
		c.StoreMemory("", []types.PriceState{
			{
				Price:     types.Price{TSStart: h14, TSEnd: h14.Add(time.Hour), DollarsPerKWH: 0.08},
				Confirmed: false,
				TSUpdated: h14.Add(5 * time.Second),
			},
		})

		// DB has an unconfirmed record with 1 real-time sample and an older TSUpdated
		dbRecord := types.PriceState{
			Price:                types.Price{TSStart: h14, TSEnd: h14.Add(time.Hour), DollarsPerKWH: 0.06},
			Confirmed:            false,
			OrigEstDollarsPerKWH: 0.08,
			SubDollarsPerKWH:     []float64{0.05},
			TSUpdated:            h14.Add(1 * time.Second),
		}
		m.On("GetUtilityPrices", mock.Anything, "comed", h14, h14.Add(time.Hour)).Return([]types.PriceState{dbRecord}, nil).Once()

		loaded, err := c.LoadDB(ctx, "", h14, h14.Add(time.Hour))
		require.NoError(t, err)
		require.Len(t, loaded, 1)

		slot, ok := c.GetSlot("", h14)
		require.True(t, ok)
		assert.Equal(t, []float64{0.05}, slot.SubDollarsPerKWH, "LoadDB must promote record with more SubDollarsPerKWH even if TSUpdated is older")
		assert.InDelta(t, 0.06, slot.DollarsPerKWH, 1e-9)

		// Attempting to StoreMemory or Persist a 0-sample unconfirmed state must not wipe SubDollarsPerKWH
		downgrade := types.PriceState{
			Price:     types.Price{TSStart: h14, TSEnd: h14.Add(time.Hour), DollarsPerKWH: 0.08},
			Confirmed: false,
			TSUpdated: now,
		}
		c.StoreMemory("", []types.PriceState{downgrade})
		slot, ok = c.GetSlot("", h14)
		require.True(t, ok)
		assert.Equal(t, []float64{0.05}, slot.SubDollarsPerKWH, "StoreMemory must not wipe SubDollarsPerKWH on unconfirmed slot")

		require.NoError(t, c.Persist(ctx, "", []types.PriceState{downgrade}))
		slot, ok = c.GetSlot("", h14)
		require.True(t, ok)
		assert.Equal(t, []float64{0.05}, slot.SubDollarsPerKWH, "Persist must not wipe SubDollarsPerKWH on unconfirmed slot")
		m.AssertNotCalled(t, "UpsertUtilityPrices", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		m.AssertExpectations(t)
	})

	t.Run("Concurrent Access Race Free", func(t *testing.T) {
		ctx := context.Background()
		now := time.Date(2026, time.July, 15, 12, 0, 0, 0, ctLocation)
		c := newPriceStateCache(nil, func(p string) string { return "test_" + p }, ctLocation, time.Hour, func() time.Time { return now })

		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				part := "zoneA"
				if id%2 == 1 {
					part = "zoneB"
				}
				ts := now.Add(time.Duration(id%6) * time.Hour).Truncate(time.Hour)
				for j := 0; j < 25; j++ {
					c.StoreMemory(part, []types.PriceState{
						{
							Price:            types.Price{TSStart: ts, TSEnd: ts.Add(time.Hour), DollarsPerKWH: 0.05},
							Confirmed:        j%2 == 0,
							SubDollarsPerKWH: []float64{0.05},
						},
					})
					_, _ = c.GetSlot(part, ts)
					_ = c.GetRange(part, now.Add(-time.Hour), now.Add(8*time.Hour))
					_, _ = c.GetPricesInRange(part, now, now.Add(4*time.Hour), now, now.Add(4*time.Hour), false)
					_, _ = c.LatestSlotBefore(part, now.Add(-time.Hour), now.Add(8*time.Hour))
					c.MarkCooldown("cd_" + part)
					_, _ = c.InCooldown("cd_"+part, 5*time.Minute)
					_ = c.Persist(ctx, part, nil)
				}
			}(i)
		}
		wg.Wait()
	})
}
