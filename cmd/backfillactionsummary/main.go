package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/levenlabs/go-lflag"
	"github.com/raterudder/raterudder/internal/sitedebug"
	"github.com/raterudder/raterudder/pkg/common"
	"github.com/raterudder/raterudder/pkg/server"
	"github.com/raterudder/raterudder/pkg/storage"
	"github.com/raterudder/raterudder/pkg/types"
)

const actionLookbackPad = 2 * time.Hour

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	siteFlag := lflag.String("site", "", "Comma-separated site IDs to backfill (empty = all sites)")
	startMonthFlag := lflag.String("start", "", "Earliest month to backfill in YYYY-MM format (optional)")
	endMonthFlag := lflag.String("end", "", "Latest month to backfill in YYYY-MM format, inclusive (optional)")
	forceFlag := lflag.Bool("force", false, "Recompute and merge DailyActionSummary entries even if all energy days are already covered")
	dryRunFlag := lflag.Bool("dry-run", true, "Print planned updates without writing to Firestore (pass --dry-run=false to write)")

	sitedebug.EnsureDefaultDBEnv()
	db := storage.Configured()

	var (
		siteListStr, startMonth, endMonth string
		force, dryRun                     bool
	)
	lflag.Do(func() {
		siteListStr = strings.TrimSpace(*siteFlag)
		startMonth = strings.TrimSpace(*startMonthFlag)
		endMonth = strings.TrimSpace(*endMonthFlag)
		force = *forceFlag
		dryRun = *dryRunFlag
	})
	lflag.Configure()

	defer func() {
		_ = db.Close()
	}()

	if startMonth != "" {
		if _, err := time.Parse("2006-01", startMonth); err != nil {
			return fmt.Errorf("invalid --start month %q (expected YYYY-MM): %w", startMonth, err)
		}
	}
	if endMonth != "" {
		if _, err := time.Parse("2006-01", endMonth); err != nil {
			return fmt.Errorf("invalid --end month %q (expected YYYY-MM): %w", endMonth, err)
		}
	}
	if startMonth != "" && endMonth != "" && startMonth > endMonth {
		return fmt.Errorf("--start (%s) must be <= --end (%s)", startMonth, endMonth)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	projectID := os.Getenv("FIRESTORE_PROJECT_ID")
	database := os.Getenv("FIRESTORE_DATABASE")
	if database == "" {
		database = "(default)"
	}
	emulator := os.Getenv("FIRESTORE_EMULATOR_HOST")
	fmt.Printf("Target Firestore: project=%q database=%q emulator=%q dryRun=%v\n",
		projectID, database, emulator, dryRun)
	if dryRun {
		fmt.Println("DRY RUN enabled (pass --dry-run=false to apply writes)")
	}

	if err := db.Ping(ctx); err != nil {
		return fmt.Errorf("failed to ping database: %w", err)
	}

	explicitSites := siteListStr != ""
	siteIDs, err := resolveSiteIDs(ctx, db, siteListStr)
	if err != nil {
		return fmt.Errorf("failed to resolve sites: %w", err)
	}

	fmt.Printf("Processing %d site(s)...\n", len(siteIDs))

	var totalMonthsUpdated, totalMonthsSkipped, totalErrors int
	for _, siteID := range siteIDs {
		if ctx.Err() != nil {
			fmt.Fprintf(os.Stderr, "Interrupted: %v\n", ctx.Err())
			totalErrors++
			break
		}
		if explicitSites {
			if _, err := db.GetSite(ctx, siteID); err != nil {
				fmt.Fprintf(os.Stderr, "[%s] ERROR: site lookup failed: %v\n", siteID, err)
				totalErrors++
				continue
			}
		}
		updated, skipped, err := backfillSite(ctx, db, siteID, startMonth, endMonth, force, dryRun)
		totalMonthsUpdated += updated
		totalMonthsSkipped += skipped
		if err != nil {
			fmt.Fprintf(os.Stderr, "[%s] ERROR: %v\n", siteID, err)
			totalErrors++
		}
	}

	fmt.Printf("\nDone: sites=%d monthsUpdated=%d monthsSkipped=%d errors=%d dryRun=%v\n",
		len(siteIDs), totalMonthsUpdated, totalMonthsSkipped, totalErrors, dryRun)
	if totalErrors > 0 {
		return fmt.Errorf("completed with %d error(s)", totalErrors)
	}
	return nil
}

func resolveSiteIDs(ctx context.Context, db storage.Database, siteListStr string) ([]string, error) {
	if siteListStr != "" {
		parts := strings.Split(siteListStr, ",")
		seen := make(map[string]struct{}, len(parts))
		ids := make([]string, 0, len(parts))
		for _, p := range parts {
			id := strings.TrimSpace(p)
			if id == "" {
				continue
			}
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
		if len(ids) == 0 {
			return nil, fmt.Errorf("site flag contained no valid site IDs")
		}
		return ids, nil
	}

	sites, err := db.ListSites(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list sites: %w", err)
	}
	seen := make(map[string]struct{}, len(sites))
	ids := make([]string, 0, len(sites))
	for _, s := range sites {
		if s.ID == "" {
			continue
		}
		if _, dup := seen[s.ID]; dup {
			continue
		}
		seen[s.ID] = struct{}{}
		ids = append(ids, s.ID)
	}
	slices.Sort(ids)
	return ids, nil
}

func backfillSite(
	ctx context.Context,
	db storage.Database,
	siteID string,
	startMonth, endMonth string,
	force, dryRun bool,
) (updated, skipped int, err error) {
	settings, _, _, err := db.GetSettings(ctx, siteID)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to get settings: %w", err)
	}

	var siteLoc *time.Location
	if settings.ESSTimeZone != "" {
		siteLoc = settings.TimeLocation()
	}

	queryLoc := siteLoc
	if queryLoc == nil {
		queryLoc = time.UTC
	}
	queryStart := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if startMonth != "" {
		t, parseErr := time.ParseInLocation("2006-01", startMonth, queryLoc)
		if parseErr != nil {
			return 0, 0, fmt.Errorf("failed to parse start month: %w", parseErr)
		}
		// Pad 1 day earlier so GetHistorySummaries never misses a month due to TZ offset.
		queryStart = t.AddDate(0, 0, -1)
	}
	queryEnd := time.Now().UTC().AddDate(0, 1, 2)
	if endMonth != "" {
		t, parseErr := time.ParseInLocation("2006-01", endMonth, queryLoc)
		if parseErr != nil {
			return 0, 0, fmt.Errorf("failed to parse end month: %w", parseErr)
		}
		// Pad 2 days past end of endMonth and rely on exact monthKey > endMonth filtering.
		queryEnd = t.AddDate(0, 1, 2)
	}

	summaries, err := db.GetHistorySummaries(ctx, siteID, queryStart, queryEnd)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to get history summaries: %w", err)
	}
	if len(summaries) == 0 {
		return 0, 0, nil
	}

	for _, summary := range summaries {
		if ctx.Err() != nil {
			return updated, skipped, ctx.Err()
		}
		if len(summary.Energy) == 0 {
			skipped++
			continue
		}

		effectiveLoc := resolveEffectiveLocation(siteLoc, summary)
		if effectiveLoc == nil {
			fmt.Fprintf(os.Stderr, "[%s] WARNING: skipping summary with unknown timezone\n", siteID)
			skipped++
			continue
		}

		monthKey, err := resolveSummaryMonthKey(summary, effectiveLoc)
		if err != nil {
			return updated, skipped, err
		}
		if monthKey == "" {
			skipped++
			continue
		}
		if startMonth != "" && monthKey < startMonth {
			skipped++
			continue
		}
		if endMonth != "" && monthKey > endMonth {
			skipped++
			continue
		}

		if !force && allEnergyDaysSummarized(summary, effectiveLoc) {
			skipped++
			continue
		}

		minStart, maxEnd := energyDateBounds(summary.Energy, effectiveLoc)
		if minStart.IsZero() || !minStart.Before(maxEnd) {
			skipped++
			continue
		}

		// Pad prior to minStart so getShadowIgnoredFraction sees cross-midnight state.
		actions, err := db.GetActionHistory(ctx, siteID, minStart.Add(-actionLookbackPad), maxEnd)
		if err != nil {
			return updated, skipped, fmt.Errorf("failed to get action history for month %s: %w", monthKey, err)
		}
		slices.SortFunc(actions, func(a, b types.Action) int {
			return a.Timestamp.Compare(b.Timestamp)
		})

		actionSummaries := server.BuildDailyActionSummaries(summary.Energy, actions, effectiveLoc)
		if len(actionSummaries) == 0 {
			skipped++
			continue
		}

		if dryRun {
			fmt.Printf("[%s] %s: would write %d DailyActionSummary days (from %d actions across %d energy days, tz=%s)\n",
				siteID, monthKey, len(actionSummaries), len(actions), len(summary.Energy), effectiveLoc.String())
			updated++
			continue
		}

		if _, parseErr := time.Parse("2006-01", monthKey); parseErr != nil {
			return updated, skipped, fmt.Errorf("invalid month key %q: %w", monthKey, parseErr)
		}
		_, err = db.UpdateHistorySummary(ctx, siteID, monthKey, types.HistorySummary{
			Actions: actionSummaries,
		})
		if err != nil {
			return updated, skipped, fmt.Errorf("failed to update history summary for month %s: %w", monthKey, err)
		}
		fmt.Printf("[%s] %s: wrote %d DailyActionSummary days (from %d actions, tz=%s)\n",
			siteID, monthKey, len(actionSummaries), len(actions), effectiveLoc.String())
		updated++
	}

	return updated, skipped, nil
}

// resolveEffectiveLocation returns siteLoc if known, otherwise infers a non-empty
// IANA location from summary.Energy or summary.Weather records.
func resolveEffectiveLocation(siteLoc *time.Location, summary types.HistorySummary) *time.Location {
	if siteLoc != nil {
		return siteLoc
	}
	for _, day := range summary.Energy {
		if day.TimeLocation != "" {
			if loc := common.LoadLocationOr(day.TimeLocation, nil); loc != nil {
				return loc
			}
		}
	}
	for _, w := range summary.Weather {
		if w.TimeLocation != "" {
			if loc := common.LoadLocationOr(w.TimeLocation, nil); loc != nil {
				return loc
			}
		}
	}
	for _, day := range summary.Energy {
		if !day.TSDayStart.IsZero() && day.TSDayStart.Location() != nil {
			return day.TSDayStart.Location()
		}
	}
	return nil
}

// resolveSummaryMonthKey determines the Firestore history_summary document ID ("YYYY-MM").
// UpdateHistorySummary stores TSMonthStart as UTC midnight of the 1st of the document ID month,
// so TSMonthStart must be formatted in UTC (never shifted to siteLoc, which would turn
// 2026-11-01T00:00:00Z into 2026-10-31 in US timezones). It also cross-checks against
// summary.Energy's local month to guard against writing to the wrong document.
func resolveSummaryMonthKey(summary types.HistorySummary, siteLoc *time.Location) (string, error) {
	if siteLoc == nil {
		siteLoc = time.UTC
	}
	var energyMonth string
	for _, day := range summary.Energy {
		if !day.TSDayStart.IsZero() {
			dLoc := common.LoadLocationOr(day.TimeLocation, siteLoc)
			if dLoc == nil {
				dLoc = time.UTC
			}
			energyMonth = day.TSDayStart.In(dLoc).Format("2006-01")
			break
		}
	}

	if !summary.TSMonthStart.IsZero() {
		tsMonth := summary.TSMonthStart.UTC().Format("2006-01")
		if energyMonth != "" && tsMonth != energyMonth {
			return "", fmt.Errorf("history_summary month mismatch: TSMonthStart=%s (UTC %s) vs Energy[0]=%s",
				summary.TSMonthStart.Format(time.RFC3339), tsMonth, energyMonth)
		}
		return tsMonth, nil
	}
	return energyMonth, nil
}

func allEnergyDaysSummarized(summary types.HistorySummary, siteLoc *time.Location) bool {
	if siteLoc == nil {
		siteLoc = time.UTC
	}
	have := make(map[string]struct{}, len(summary.Actions))
	for _, a := range summary.Actions {
		if a.TSDayStart.IsZero() {
			continue
		}
		dLoc := common.LoadLocationOr(a.TimeLocation, siteLoc)
		if dLoc == nil {
			dLoc = time.UTC
		}
		have[a.TSDayStart.In(dLoc).Format("2006-01-02")] = struct{}{}
	}
	for _, e := range summary.Energy {
		if e.TSDayStart.IsZero() {
			continue
		}
		dLoc := common.LoadLocationOr(e.TimeLocation, siteLoc)
		if dLoc == nil {
			dLoc = time.UTC
		}
		if _, ok := have[e.TSDayStart.In(dLoc).Format("2006-01-02")]; !ok {
			return false
		}
	}
	return true
}

func energyDateBounds(energy []types.DailyEnergyStats, siteLoc *time.Location) (time.Time, time.Time) {
	if siteLoc == nil {
		siteLoc = time.UTC
	}
	var minStart, maxEnd time.Time
	for _, day := range energy {
		if day.TSDayStart.IsZero() {
			continue
		}
		dLoc := common.LoadLocationOr(day.TimeLocation, siteLoc)
		if dLoc == nil {
			dLoc = time.UTC
		}
		dayStart := day.TSDayStart.In(dLoc)
		dayStart = time.Date(dayStart.Year(), dayStart.Month(), dayStart.Day(), 0, 0, 0, 0, dLoc)
		dayEnd := dayStart.AddDate(0, 0, 1)
		if minStart.IsZero() || dayStart.Before(minStart) {
			minStart = dayStart
		}
		if maxEnd.IsZero() || dayEnd.After(maxEnd) {
			maxEnd = dayEnd
		}
	}
	return minStart, maxEnd
}
