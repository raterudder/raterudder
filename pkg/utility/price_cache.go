package utility

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/raterudder/raterudder/pkg/storage"
	"github.com/raterudder/raterudder/pkg/types"
	"golang.org/x/sync/singleflight"
)

const (
	defaultPriceCacheRetention    = 30 * 24 * time.Hour
	defaultCooldownCacheRetention = 24 * time.Hour
)

// priceStateCache provides a thread-safe, two-tier (in-memory L1 + Firestore L2)
// cache of types.PriceState records keyed by (partition, TSStart.Unix()).
//
// Design invariants:
//   - All returned Price and PriceState values are defensive copies with TSStart
//     and TSEnd normalized to displayLoc.
//   - In-memory L1 retains only slots within [now - retention, +inf) to bound
//     memory usage. Historical queries older than retention are returned directly
//     from DB/API loads without being dropped by L1 pruning.
//   - Persist diffs incoming states against last-persisted L1 state so
//     unchanged records are never redundantly upserted.
//   - Cooldowns are tracked centrally and pruned to avoid unbounded growth.
type priceStateCache struct {
	db                         storage.Database
	utilityID                  func(partition string) string
	displayLoc                 *time.Location
	slotDuration               time.Duration
	retention                  time.Duration
	unconfirmedRefreshInterval time.Duration
	nowFunc                    func() time.Time

	mu        sync.Mutex
	slots     map[string]map[int64]types.PriceState
	persisted map[string]map[int64]types.PriceState
	cooldowns map[string]time.Time
	sfGroup   singleflight.Group
}

func newPriceStateCache(
	db storage.Database,
	utilityID func(partition string) string,
	displayLoc *time.Location,
	slotDuration time.Duration,
	nowFunc func() time.Time,
) *priceStateCache {
	return &priceStateCache{
		db:           db,
		utilityID:    utilityID,
		displayLoc:   displayLoc,
		slotDuration: slotDuration,
		retention:    defaultPriceCacheRetention,
		nowFunc:      nowFunc,
		slots:        make(map[string]map[int64]types.PriceState),
		persisted:    make(map[string]map[int64]types.PriceState),
		cooldowns:    make(map[string]time.Time),
	}
}

func (c *priceStateCache) now() time.Time {
	if c.nowFunc != nil {
		return c.nowFunc()
	}
	return time.Now()
}

func (c *priceStateCache) retentionWindow() time.Duration {
	if c.retention > 0 {
		return c.retention
	}
	return defaultPriceCacheRetention
}

func (c *priceStateCache) normalizeState(ps types.PriceState) types.PriceState {
	if c.displayLoc != nil {
		ps.TSStart = ps.TSStart.In(c.displayLoc)
		ps.TSEnd = ps.TSEnd.In(c.displayLoc)
	}
	if ps.SubDollarsPerKWH != nil {
		ps.SubDollarsPerKWH = slices.Clone(ps.SubDollarsPerKWH)
	}
	return ps
}

// priceStateMateriallyEqual reports whether two PriceState records have identical
// persisted fields. When unconfirmedRefreshInterval > 0 and both records are
// unconfirmed, a TSUpdated advance of at least unconfirmedRefreshInterval is
// treated as a material change so TSUpdated in Firestore stays fresh for
// cross-instance cooldowns (preventing other instances from repeatedly fetching
// the upstream API when delayed/in-progress samples haven't changed yet).
func priceStateMateriallyEqual(prev, next types.PriceState, unconfirmedRefreshInterval time.Duration) bool {
	if !prev.Price.Equal(next.Price) ||
		prev.Confirmed != next.Confirmed ||
		prev.OrigEstDollarsPerKWH != next.OrigEstDollarsPerKWH ||
		!slices.Equal(prev.SubDollarsPerKWH, next.SubDollarsPerKWH) {
		return false
	}
	if unconfirmedRefreshInterval > 0 && !prev.Confirmed && next.TSUpdated.Sub(prev.TSUpdated) >= unconfirmedRefreshInterval {
		return false
	}
	return true
}

func (c *priceStateCache) pruneLocked(now time.Time) {
	cutoff := now.Add(-c.retentionWindow()).Unix()
	for part, partMap := range c.slots {
		for ts := range partMap {
			if ts < cutoff {
				delete(partMap, ts)
			}
		}
		if len(partMap) == 0 {
			delete(c.slots, part)
		}
	}
	for part, partMap := range c.persisted {
		for ts := range partMap {
			if ts < cutoff {
				delete(partMap, ts)
			}
		}
		if len(partMap) == 0 {
			delete(c.persisted, part)
		}
	}
	cdCutoff := now.Add(-defaultCooldownCacheRetention)
	for k, ts := range c.cooldowns {
		if ts.Before(cdCutoff) {
			delete(c.cooldowns, k)
		}
	}
}

// GetSlot returns a defensive copy of the cached PriceState for the given partition and start time.
func (c *priceStateCache) GetSlot(partition string, tsStart time.Time) (types.PriceState, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.slots == nil {
		return types.PriceState{}, false
	}
	partMap := c.slots[partition]
	if len(partMap) == 0 {
		return types.PriceState{}, false
	}
	ps, ok := partMap[tsStart.Unix()]
	if !ok {
		return types.PriceState{}, false
	}
	return c.normalizeState(ps), true
}

// GetRange returns sorted defensive copies of all cached PriceStates in [start, end).
func (c *priceStateCache) GetRange(partition string, start, end time.Time) []types.PriceState {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.slots == nil {
		return nil
	}
	partMap := c.slots[partition]
	if len(partMap) == 0 {
		return nil
	}
	var out []types.PriceState
	for _, ps := range partMap {
		if !ps.TSStart.Before(start) && ps.TSStart.Before(end) {
			out = append(out, c.normalizeState(ps))
		}
	}
	slices.SortFunc(out, func(a, b types.PriceState) int {
		return a.TSStart.Compare(b.TSStart)
	})
	return out
}

// GetPricesInRange returns all cached prices in [start, end) and reports whether every
// slotDuration step in [checkStart, checkEnd) is present in memory (and confirmed when
// requireConfirmed is true).
func (c *priceStateCache) GetPricesInRange(
	partition string,
	start, end, checkStart, checkEnd time.Time,
	requireConfirmed bool,
) ([]types.Price, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.slots == nil {
		return nil, false
	}
	partMap := c.slots[partition]
	if len(partMap) == 0 {
		return nil, false
	}
	return filterAndCheckSlotMap(partMap, start, end, checkStart, checkEnd, c.slotDuration, c.displayLoc, requireConfirmed)
}

// LatestSlotBefore returns the latest cached PriceState with TSStart in [minStart, maxStart).
func (c *priceStateCache) LatestSlotBefore(partition string, minStart, maxStart time.Time) (types.PriceState, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.slots == nil {
		return types.PriceState{}, false
	}
	partMap := c.slots[partition]
	if len(partMap) == 0 {
		return types.PriceState{}, false
	}
	var latest types.PriceState
	var found bool
	for _, ps := range partMap {
		if !ps.TSStart.Before(minStart) && ps.TSStart.Before(maxStart) {
			if !found || ps.TSStart.After(latest.TSStart) {
				latest = ps
				found = true
			}
		}
	}
	if !found {
		return types.PriceState{}, false
	}
	return c.normalizeState(latest), true
}

// isPriceStateDowngrade reports whether next would regress existing by either
// downgrading a confirmed slot to unconfirmed or wiping observed sub-period
// samples on an unconfirmed slot.
func isPriceStateDowngrade(existing, next types.PriceState) bool {
	if existing.Confirmed && !next.Confirmed {
		return true
	}
	if !existing.Confirmed && !next.Confirmed && len(existing.SubDollarsPerKWH) > 0 && len(next.SubDollarsPerKWH) == 0 {
		return true
	}
	return false
}

// StoreMemory stores states in L1 (for slots within the retention window) and prunes expired entries.
// Confirmed L1 slots are never downgraded to unconfirmed, and unconfirmed slots with sub-period
// samples are never overwritten by 0-sample states.
func (c *priceStateCache) StoreMemory(partition string, states []types.PriceState) {
	if len(states) == 0 {
		return
	}
	now := c.now()
	cutoff := now.Add(-c.retentionWindow()).Unix()

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.slots == nil {
		c.slots = make(map[string]map[int64]types.PriceState)
	}
	partMap := c.slots[partition]
	if partMap == nil {
		partMap = make(map[int64]types.PriceState, len(states))
		c.slots[partition] = partMap
	}
	for _, ps := range states {
		ts := ps.TSStart.Unix()
		if ts < cutoff {
			continue
		}
		if existing, ok := partMap[ts]; ok && isPriceStateDowngrade(existing, ps) {
			continue
		}
		partMap[ts] = ps
	}
	c.pruneLocked(now)
}

// ClearPartition removes all in-memory and persisted-tracking entries for a partition.
func (c *priceStateCache) ClearPartition(partition string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.slots, partition)
	delete(c.persisted, partition)
}

// InCooldown reports whether key was marked within the last duration d.
func (c *priceStateCache) InCooldown(key string, d time.Duration) (time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cooldowns == nil {
		return time.Time{}, false
	}
	ts, ok := c.cooldowns[key]
	if !ok || ts.IsZero() {
		return time.Time{}, false
	}
	if c.now().Sub(ts) < d {
		return ts, true
	}
	return ts, false
}

// LastCooldown returns the last recorded timestamp for key (zero if unset).
func (c *priceStateCache) LastCooldown(key string) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cooldowns == nil {
		return time.Time{}
	}
	return c.cooldowns[key]
}

// MarkCooldown records the current time for key.
func (c *priceStateCache) MarkCooldown(key string) {
	c.MarkCooldownAt(key, c.now())
}

// MarkCooldownAt records a specific timestamp for key.
func (c *priceStateCache) MarkCooldownAt(key string, t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cooldowns == nil {
		c.cooldowns = make(map[string]time.Time)
	}
	c.cooldowns[key] = t
	c.pruneLocked(c.now())
}

// ClearCooldown deletes key from the cooldown map.
func (c *priceStateCache) ClearCooldown(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.cooldowns, key)
}

// LoadDB performs a single batched Firestore query for [start, end), normalizes
// timestamps to displayLoc, caches recent slots into L1 and persisted tracking,
// and returns the full normalized slice (including slots older than L1 retention).
func (c *priceStateCache) LoadDB(ctx context.Context, partition string, start, end time.Time) ([]types.PriceState, error) {
	if c.db == nil || !start.Before(end) {
		return nil, nil
	}
	dbPrices, err := c.db.GetUtilityPrices(ctx, c.utilityID(partition), start, end)
	if err != nil {
		return nil, err
	}
	if len(dbPrices) == 0 {
		return nil, nil
	}

	out := make([]types.PriceState, len(dbPrices))
	for i, ps := range dbPrices {
		out[i] = c.normalizeState(ps)
	}

	now := c.now()
	cutoff := now.Add(-c.retentionWindow()).Unix()

	c.mu.Lock()
	if c.slots == nil {
		c.slots = make(map[string]map[int64]types.PriceState)
	}
	if c.persisted == nil {
		c.persisted = make(map[string]map[int64]types.PriceState)
	}
	slotMap := c.slots[partition]
	if slotMap == nil {
		slotMap = make(map[int64]types.PriceState, len(out))
		c.slots[partition] = slotMap
	}
	persMap := c.persisted[partition]
	if persMap == nil {
		persMap = make(map[int64]types.PriceState, len(out))
		c.persisted[partition] = persMap
	}
	for _, ps := range dbPrices {
		ts := ps.TSStart.Unix()
		if ts < cutoff {
			continue
		}
		// Never downgrade an already-confirmed persisted record with an unconfirmed DB snapshot.
		if existing, ok := persMap[ts]; !ok || !existing.Confirmed || ps.Confirmed {
			persMap[ts] = ps
		}
		// Never downgrade an already-confirmed L1 slot, and for unconfirmed slots do not regress
		// newer TSUpdated or more SubDollarsPerKWH samples already in memory.
		existing, hasExisting := slotMap[ts]
		if !hasExisting {
			slotMap[ts] = ps
		} else if existing.Confirmed {
			if ps.Confirmed {
				slotMap[ts] = ps
			}
		} else if ps.Confirmed ||
			len(ps.SubDollarsPerKWH) > len(existing.SubDollarsPerKWH) ||
			(len(ps.SubDollarsPerKWH) == len(existing.SubDollarsPerKWH) && !ps.TSUpdated.Before(existing.TSUpdated)) {
			slotMap[ts] = ps
		}
	}
	c.pruneLocked(now)
	c.mu.Unlock()

	return out, nil
}

// Persist updates L1 memory (for slots within the retention window) and upserts
// only new or materially changed PriceStates to Firestore, diffing against L1
// persisted tracking. Confirmed slots are never downgraded to unconfirmed.
func (c *priceStateCache) Persist(
	ctx context.Context,
	partition string,
	states []types.PriceState,
) error {
	if len(states) == 0 {
		return nil
	}

	now := c.now()
	cutoff := now.Add(-c.retentionWindow()).Unix()

	c.mu.Lock()
	if c.slots == nil {
		c.slots = make(map[string]map[int64]types.PriceState)
	}
	slotMap := c.slots[partition]
	if slotMap == nil {
		slotMap = make(map[int64]types.PriceState, len(states))
		c.slots[partition] = slotMap
	}
	persMap := c.persisted[partition]

	var toUpsert []types.PriceState
	for _, ps := range states {
		ts := ps.TSStart.Unix()
		if existing, ok := slotMap[ts]; ok && isPriceStateDowngrade(existing, ps) {
			continue
		}
		if ts >= cutoff {
			slotMap[ts] = ps
		}

		if c.db == nil {
			continue
		}
		if prev, hasPrev := persMap[ts]; hasPrev {
			if isPriceStateDowngrade(prev, ps) {
				continue
			}
			if priceStateMateriallyEqual(prev, ps, c.unconfirmedRefreshInterval) {
				continue
			}
		}
		toUpsert = append(toUpsert, ps)
	}
	c.pruneLocked(now)
	c.mu.Unlock()

	if c.db == nil || len(toUpsert) == 0 {
		return nil
	}

	if err := c.db.UpsertUtilityPrices(ctx, c.utilityID(partition), toUpsert, 0); err != nil {
		return err
	}

	now = c.now()
	cutoff = now.Add(-c.retentionWindow()).Unix()
	c.mu.Lock()
	if c.persisted == nil {
		c.persisted = make(map[string]map[int64]types.PriceState)
	}
	if c.persisted[partition] == nil {
		c.persisted[partition] = make(map[int64]types.PriceState, len(toUpsert))
	}
	for _, ps := range toUpsert {
		ts := ps.TSStart.Unix()
		if ts < cutoff {
			continue
		}
		if !ps.Confirmed {
			if existing, ok := c.persisted[partition][ts]; ok && existing.Confirmed {
				continue
			}
		}
		c.persisted[partition][ts] = ps
	}
	c.pruneLocked(now)
	c.mu.Unlock()

	return nil
}

// filterAndCheckSlotMap filters a timestamp-keyed map of PriceStates to [start, end)
// and verifies that every slotDuration step in [checkStart, checkEnd) is present
// (and Confirmed when requireConfirmed is true).
func filterAndCheckSlotMap(
	byTS map[int64]types.PriceState,
	start, end, checkStart, checkEnd time.Time,
	slotDuration time.Duration,
	displayLoc *time.Location,
	requireConfirmed bool,
) ([]types.Price, bool) {
	allCovered := true
	slotStart := checkStart
	slotEnd := checkEnd
	if displayLoc != nil {
		slotStart = slotStart.In(displayLoc)
		slotEnd = slotEnd.In(displayLoc)
	}
	if slotDuration > 0 {
		slotStart = slotStart.Truncate(slotDuration)
	}
	if !slotStart.Before(slotEnd) || slotDuration <= 0 {
		allCovered = false
	} else {
		for t := slotStart; t.Before(slotEnd); t = t.Add(slotDuration) {
			ps, ok := byTS[t.Unix()]
			if !ok || (requireConfirmed && !ps.Confirmed) {
				allCovered = false
				break
			}
		}
	}

	var out []types.Price
	for _, ps := range byTS {
		if !ps.TSStart.Before(start) && ps.TSStart.Before(end) {
			p := ps.Price
			if displayLoc != nil {
				p.TSStart = p.TSStart.In(displayLoc)
				p.TSEnd = p.TSEnd.In(displayLoc)
			}
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b types.Price) int {
		return a.TSStart.Compare(b.TSStart)
	})
	return out, allCovered
}

// filterAndCheckStateSlice builds a local map from states (later entries win unless
// downgrading confirmed) and runs filterAndCheckSlotMap.
func filterAndCheckStateSlice(
	states []types.PriceState,
	start, end, checkStart, checkEnd time.Time,
	slotDuration time.Duration,
	displayLoc *time.Location,
	requireConfirmed bool,
) ([]types.Price, bool) {
	byTS := make(map[int64]types.PriceState, len(states))
	for _, ps := range states {
		ts := ps.TSStart.Unix()
		if existing, ok := byTS[ts]; ok && existing.Confirmed && !ps.Confirmed {
			continue
		}
		byTS[ts] = ps
	}
	return filterAndCheckSlotMap(byTS, start, end, checkStart, checkEnd, slotDuration, displayLoc, requireConfirmed)
}

func pricesToStates(prices []types.Price, confirmed bool, updatedAt time.Time) []types.PriceState {
	out := make([]types.PriceState, len(prices))
	for i, p := range prices {
		out[i] = types.PriceState{
			Price:     p,
			Confirmed: confirmed,
			TSUpdated: updatedAt,
		}
	}
	return out
}

func statesByUnix(states []types.PriceState) map[int64]types.PriceState {
	if len(states) == 0 {
		return nil
	}
	m := make(map[int64]types.PriceState, len(states))
	for _, ps := range states {
		m[ps.TSStart.Unix()] = ps
	}
	return m
}
