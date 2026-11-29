package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/levenlabs/go-lflag"
	"github.com/raterudder/raterudder/internal/sitedebug"
	"github.com/raterudder/raterudder/pkg/controller"
	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/storage"
	"github.com/raterudder/raterudder/pkg/types"
	"github.com/raterudder/raterudder/pkg/utility"
)

func main() {
	siteFlag := lflag.String("site", "", "Site ID to replay (required)")
	dateFlag := lflag.String("date", "", "Single local date (YYYY-MM-DD) to replay (optional)")
	startFlag := lflag.String("start", "", "Start date (YYYY-MM-DD) for replay window (optional)")
	endFlag := lflag.String("end", "", "End date (YYYY-MM-DD) inclusive for replay window (optional)")
	daysFlag := lflag.Int("days", 1, "Number of past days to replay if --date/--start not set (default: 1)")
	detailAtFlag := lflag.String("detail-at", "", "Comma-separated HH:MM (or YYYY-MM-DD HH:MM, or 'all') timestamps to print full horizon schedule")
	maxPeriodsFlag := lflag.Int("max-periods", 36, "Maximum number of horizon periods to print per detailed schedule (default: 36)")
	showRecordedPlanFlag := lflag.Bool("show-recorded-plan", false, "Also print the recorded Firestore plan.Periods at --detail-at timestamps")
	chainActionsFlag := lflag.Bool("chain-actions", true, "Feed each replayed action as lastAction into the next poll (false uses recorded previous action)")
	verboseLogsFlag := lflag.Bool("verbose-logs", false, "Emit structured slog output from controller.Plan (default: false)")
	featuresEnvFlag := lflag.String("features-env", "", "Override Firestore features/{env} document to load (default: settings.Release or 'production')")
	featOverrideFlag := lflag.String("feat", "", "Override feature flags, e.g. 'flagA=true,flagB=false' (optional)")

	// Optional setting overrides
	minSOCFlag := lflag.String("min-soc", "", "Override settings.MinBatterySOC (optional)")
	periodMinSOCFlag := lflag.String("period-min-soc", "", "Override MinBatterySOCPeriods, e.g. 'On-Peak=20,Off-Peak=50' (optional)")
	exportMarginDollarsFlag := lflag.String("export-margin", "", "Override settings.MinBatteryExportDifferenceDollarsPerKWH (optional)")
	arbitrageDiffDollarsFlag := lflag.String("arbitrage-diff", "", "Override settings.MinArbitrageDifferenceDollarsPerKWH (optional)")
	gridChargeFlag := lflag.String("grid-charge", "", "Override settings.GridChargeBatteries ('true' or 'false')")
	gridExportBatteriesFlag := lflag.String("grid-export-batteries", "", "Override settings.GridExportBatteries ('true' or 'false')")
	gridExportSolarFlag := lflag.String("grid-export-solar", "", "Override settings.GridExportSolar ('true' or 'false')")
	optimizationProfileFlag := lflag.String("optimization-profile", "", "Override settings.OptimizationProfile ('conservative', 'balanced', or 'aggressive')")
	evStandbyFlag := lflag.String("ev-standby", "", "Override settings.EVChargingStandby ('true' or 'false')")
	manageTOUFlag := lflag.String("manage-tou", "", "Override settings.ManageTOUSchedules ('true' or 'false')")
	homeLoadStrategyFlag := lflag.String("home-load-strategy", "", "Override settings.HomeLoadPredictionStrategy ('default' or 'conservative')")

	sitedebug.EnsureDefaultDBEnv()

	db := storage.Configured()
	uMap := utility.Configured(db)
	lflag.Configure()

	var (
		siteID, dateStr, startDateStr, endDateStr string
		detailAtStr, featuresEnv, featOverrideStr string
		days, maxPeriods                          int
		showRecordedPlan, chainActions            bool
		verboseLogs                               bool
		overrides                                 settingOverrides
	)

	lflag.Do(func() {
		siteID = strings.TrimSpace(*siteFlag)
		dateStr = strings.TrimSpace(*dateFlag)
		startDateStr = strings.TrimSpace(*startFlag)
		endDateStr = strings.TrimSpace(*endFlag)
		days = *daysFlag
		detailAtStr = strings.TrimSpace(*detailAtFlag)
		maxPeriods = *maxPeriodsFlag
		showRecordedPlan = *showRecordedPlanFlag
		chainActions = *chainActionsFlag
		verboseLogs = *verboseLogsFlag
		featuresEnv = strings.TrimSpace(*featuresEnvFlag)
		featOverrideStr = strings.TrimSpace(*featOverrideFlag)
		overrides = settingOverrides{
			minSOC:              strings.TrimSpace(*minSOCFlag),
			periodMinSOC:        strings.TrimSpace(*periodMinSOCFlag),
			exportMargin:        strings.TrimSpace(*exportMarginDollarsFlag),
			arbitrageDiff:       strings.TrimSpace(*arbitrageDiffDollarsFlag),
			gridCharge:          strings.TrimSpace(*gridChargeFlag),
			gridExportBatteries: strings.TrimSpace(*gridExportBatteriesFlag),
			gridExportSolar:     strings.TrimSpace(*gridExportSolarFlag),
			optimizationProfile: strings.TrimSpace(*optimizationProfileFlag),
			evStandby:           strings.TrimSpace(*evStandbyFlag),
			manageTOU:           strings.TrimSpace(*manageTOUFlag),
			homeLoadStrategy:    strings.TrimSpace(*homeLoadStrategyFlag),
		}
	})

	if !verboseLogs {
		log.SetDefaultLogLevel(slog.LevelError)
	}

	if siteID == "" {
		fmt.Fprintln(os.Stderr, "Error: --site flag is required.")
		fmt.Fprintf(os.Stderr, "Usage: %s --site=<siteID> [--date=YYYY-MM-DD] [--detail-at=HH:MM,HH:MM]\n", os.Args[0])
		os.Exit(1)
	}

	featOverrides, err := sitedebug.ParseFeatureOverrides(featOverrideStr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Invalid --feat flag: %v\n", err)
		os.Exit(1)
	}

	ctx := context.Background()
	defer func() {
		_ = db.Close()
	}()

	if err := db.Ping(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to ping database: %v\n", err)
		os.Exit(1)
	}

	settingsRes, err := sitedebug.LoadSiteSettings(ctx, db, siteID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to fetch settings for site %q: %v\n", siteID, err)
		os.Exit(1)
	}
	settings := settingsRes.Settings

	overridesApplied, err := overrides.apply(&settings)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error applying overrides: %v\n", err)
		os.Exit(1)
	}
	settingsRes.Settings = settings

	ctx, features, featureRelease, featErr := sitedebug.LoadSiteFeatures(ctx, db, siteID, featuresEnv, settings.Release, featOverrides)
	if featErr != nil {
		fmt.Fprintf(os.Stderr, "Warning: %v\n", featErr)
	}

	latestAction, _ := db.GetLatestAction(ctx, siteID)
	var statusLoc string
	var statusTS time.Time
	if latestAction != nil {
		normalized, _ := sitedebug.NormalizeActionLocation(*latestAction, settings)
		statusLoc = normalized.SystemStatus.TimeLocation
		statusTS = normalized.SystemStatus.Timestamp
	}
	loc := sitedebug.ResolveLocation(statusLoc, statusTS, settings)

	now := time.Now().In(loc)
	start, end, err := sitedebug.ResolveDateWindow(now, dateStr, startDateStr, endDateStr, days, true)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Invalid date range: %v\n", err)
		os.Exit(1)
	}

	u, err := uMap.Site(ctx, siteID, settings)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to initialize utility (%s): %v (using stored prices)\n", settings.UtilityProvider, err)
	}

	// Fetch actions including 2 hours before start so we have the prior action for the first poll.
	allActions, err := db.GetActionHistory(ctx, siteID, start.Add(-2*time.Hour), end)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to fetch action history: %v\n", err)
		os.Exit(1)
	}

	var prevRecordedAction *types.Action
	var actions []types.Action
	for i := range allActions {
		a, _ := sitedebug.NormalizeActionLocation(allActions[i], settings)
		if a.Timestamp.Before(start) {
			prevCopy := a
			prevRecordedAction = &prevCopy
		} else {
			actions = append(actions, a)
		}
	}

	if len(actions) == 0 {
		fmt.Printf("No actions found for site %s in window [%s, %s) (%s).\n",
			siteID, start.Format("2006-01-02 15:04 MST"), end.Format("2006-01-02 15:04 MST"), loc.String())
		return
	}

	hist := loadCombinedHistory(ctx, db, siteID, start, end, loc)
	storedPrices, _ := db.GetPriceHistory(ctx, siteID, start.Add(-168*time.Hour), end.Add(48*time.Hour))

	var dayAheadEstByUnix map[int64]float64
	if isComEdRealTime(settings) {
		if utilPrices, err := db.GetUtilityPrices(ctx, "comed", start, end.Add(48*time.Hour)); err == nil && len(utilPrices) > 0 {
			dayAheadEstByUnix = make(map[int64]float64, len(utilPrices))
			for _, ps := range utilPrices {
				if ps.OrigEstDollarsPerKWH != 0 {
					dayAheadEstByUnix[ps.TSStart.Unix()] = ps.OrigEstDollarsPerKWH
				}
			}
		}
	}

	detailSet, detailAll := parseDetailAt(detailAtStr)

	printReplayHeader(os.Stdout, siteID, loc, start, end, len(actions), settingsRes, overridesApplied, features, featureRelease)

	c := controller.NewController()
	simLastAction := prevRecordedAction

	for i, a := range actions {
		pollLoc := sitedebug.ResolveLocation(a.SystemStatus.TimeLocation, a.SystemStatus.Timestamp, settings)
		pollTime := a.SystemStatus.Timestamp
		if pollTime.IsZero() {
			pollTime = a.Timestamp
		}
		pollTime = pollTime.In(pollLoc)

		hhmm := pollTime.Format("15:04")
		fullTS := pollTime.Format("2006-01-02 15:04")
		displayTS := pollTime.Format("2006-01-02 15:04 MST")

		if a.Reason == types.ActionReasonHasAlarms || a.Reason == types.ActionReasonGridUnavailable || a.Reason == types.ActionReasonEmergencyMode {
			fmt.Printf("[%s] SOC:%5.1f%% | Skipped fault/outage poll (%s: %s)\n",
				displayTS, a.SystemStatus.BatterySOC, a.Reason, a.Description)
			continue
		}

		curPrice, futurePrices, err := buildPricesAt(ctx, u, storedPrices, dayAheadEstByUnix, a, pollTime, pollLoc, settings)
		if err != nil {
			fmt.Printf("[%s] SOC:%5.1f%% | Price build error: %v\n", displayTS, a.SystemStatus.BatterySOC, err)
			continue
		}

		energyHist, weatherHist := hist.sliceForPoll(pollTime, pollLoc)

		lastAct := simLastAction
		if !chainActions {
			if i == 0 {
				lastAct = prevRecordedAction
			} else {
				prev := actions[i-1]
				lastAct = &prev
			}
		}

		status := a.SystemStatus
		status.Timestamp = pollTime
		status.TimeLocation = pollLoc.String()

		dec, plan, err := c.Plan(ctx, status, curPrice, futurePrices, energyHist, weatherHist, settings, lastAct)
		if err != nil {
			fmt.Printf("[%s] SOC:%5.1f%% | Plan error: %v\n", displayTS, a.SystemStatus.BatterySOC, err)
			continue
		}

		replayedAct := dec.Action
		replayedAct.SimulationParams = dec.SimulationParams
		if replayedAct.ReserveSOC == 0 {
			replayedAct.ReserveSOC = settings.GetMinBatterySOC(ctx, pollTime, pollLoc, curPrice)
		}
		replayedAct.Timestamp = pollTime
		replayedAct.SystemTimestamp = pollTime
		replayedAct.CurrentPrice = &curPrice
		simLastAction = &replayedAct

		printPollComparison(os.Stdout, displayTS, a, replayedAct, curPrice, futurePrices, settings)

		if detailAll || detailSet[hhmm] || detailSet[fullTS] {
			printPollDetails(os.Stdout, displayTS, a, replayedAct, &plan, pollLoc, maxPeriods, showRecordedPlan)
		}
	}
}

func parseDetailAt(spec string) (map[string]bool, bool) {
	detailSet := make(map[string]bool)
	if spec == "" {
		return detailSet, false
	}
	if strings.EqualFold(spec, "all") {
		return detailSet, true
	}
	for _, tok := range strings.Split(spec, ",") {
		tok = strings.TrimSpace(tok)
		if tok != "" {
			detailSet[tok] = true
		}
	}
	return detailSet, false
}
