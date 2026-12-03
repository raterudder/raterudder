package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/levenlabs/go-lflag"
	"github.com/raterudder/raterudder/internal/sitedebug"
	"github.com/raterudder/raterudder/pkg/storage"
	"github.com/raterudder/raterudder/pkg/types"
)

func main() {
	siteFlag := lflag.String("site", "", "Site ID to inspect (required)")
	daysFlag := lflag.Int("days", 3, "Number of past days of action history to fetch (default: 3)")
	startFlag := lflag.String("start", "", "Start date (YYYY-MM-DD) in site local timezone (optional)")
	endFlag := lflag.String("end", "", "End date (YYYY-MM-DD) inclusive in site local timezone (optional)")
	settingsOnlyFlag := lflag.Bool("settings-only", false, "Only print site settings without action history")
	featuresEnvFlag := lflag.String("features-env", "", "Override Firestore features/{env} document to load (default: settings.Release or 'production')")
	showPlanFlag := lflag.Bool("show-plan", false, "Print the latest action's stored Plan schedule")
	maxPeriodsFlag := lflag.Int("max-periods", 36, "Maximum number of plan periods to print with --show-plan (default: 36)")

	sitedebug.EnsureDefaultDBEnv()

	db := storage.Configured()
	lflag.Configure()

	var (
		siteID, startDateStr, endDateStr, featuresEnv string
		days, maxPeriods                              int
		settingsOnly, showPlan                        bool
	)

	lflag.Do(func() {
		siteID = strings.TrimSpace(*siteFlag)
		days = *daysFlag
		startDateStr = strings.TrimSpace(*startFlag)
		endDateStr = strings.TrimSpace(*endFlag)
		settingsOnly = *settingsOnlyFlag
		featuresEnv = strings.TrimSpace(*featuresEnvFlag)
		showPlan = *showPlanFlag
		maxPeriods = *maxPeriodsFlag
	})

	if siteID == "" {
		fmt.Fprintln(os.Stderr, "Error: --site flag is required.")
		fmt.Fprintf(os.Stderr, "Usage: %s --site <siteID> [--days=3] [--start=YYYY-MM-DD] [--end=YYYY-MM-DD] [--settings-only] [--show-plan]\n", os.Args[0])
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

	_, features, featureRelease, featErr := sitedebug.LoadSiteFeatures(ctx, db, siteID, featuresEnv, settings.Release, nil)
	if featErr != nil {
		fmt.Fprintf(os.Stderr, "Warning: %v (showing registered defaults)\n", featErr)
	}

	latestAction, err := db.GetLatestAction(ctx, siteID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to get latest action: %v\n", err)
	}

	var statusLoc string
	var statusTS time.Time
	if latestAction != nil {
		normalized, _ := sitedebug.NormalizeActionLocation(*latestAction, settings)
		latestAction = &normalized
		statusLoc = latestAction.SystemStatus.TimeLocation
		statusTS = latestAction.SystemStatus.Timestamp
	}
	loc := sitedebug.ResolveLocation(statusLoc, statusTS, settings)

	sitedebug.FormatSettings(os.Stdout, siteID, settingsRes, features, featureRelease, loc)

	if latestAction != nil {
		if simStr := sitedebug.FormatSimulationParams(latestAction.SimulationParams); simStr != "" {
			fmt.Printf("Latest SimParams: %s (at %s)\n", simStr, latestAction.Timestamp.In(loc).Format("2006-01-02 15:04 MST"))
		}
		if showPlan {
			if latestAction.Plan == nil && latestAction.HasPlan() {
				if err := latestAction.LoadPlan(); err != nil {
					fmt.Fprintf(os.Stderr, "warning: failed to load latest action plan: %v\n", err)
				}
			}
			fmt.Printf("\n=== LATEST ACTION PLAN (%s) ===\n", latestAction.Timestamp.In(loc).Format("2006-01-02 15:04 MST"))
			sitedebug.FormatPlan(os.Stdout, latestAction.Plan, loc, maxPeriods)
		}
	}

	if settingsOnly {
		return
	}

	now := time.Now().In(loc)
	start, end, err := sitedebug.ResolveDateWindow(now, "", startDateStr, endDateStr, days, false)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Invalid date range: %v\n", err)
		os.Exit(1)
	}

	actions, err := db.GetActionHistory(ctx, siteID, start, end)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to get action history: %v\n", err)
		os.Exit(1)
	}

	printActionHistory(os.Stdout, actions, settings, loc, start, end)
}

func printActionHistory(
	w io.Writer,
	actions []types.Action,
	settings types.Settings,
	loc *time.Location,
	start, end time.Time,
) {
	_, _ = fmt.Fprintf(w, "\n=== ACTION HISTORY (%d entries in %s, %s to %s) ===\n",
		len(actions), loc.String(), start.Format("2006-01-02 15:04 MST"), end.Format("2006-01-02 15:04 MST"))

	if len(actions) == 0 {
		_, _ = fmt.Fprintln(w, "No actions found in the specified window.")
		return
	}

	_, _ = fmt.Fprintln(w, "Flags: P=Paused, F=Fault, !=Failed, D=DryRun, V=VPPActive")
	for _, raw := range actions {
		a, _ := sitedebug.NormalizeActionLocation(raw, settings)
		t := a.Timestamp.In(loc)
		soc := a.SystemStatus.BatterySOC
		impRate := 0.0
		expRate := 0.0
		periodName := ""
		if a.CurrentPrice != nil {
			impRate = a.CurrentPrice.ImportRateDollars()
			expRate = a.CurrentPrice.ExportRateDollars(settings, nil)
			periodName = a.CurrentPrice.PeriodName
		}

		modeStr := sitedebug.FormatBatteryMode(a.BatteryMode)
		solarStr := sitedebug.FormatSolarMode(a.SolarMode)
		reasonStr := string(a.Reason)
		if reasonStr == "" {
			reasonStr = "-"
		}

		targetStr := "   -"
		if a.ChargeToSOC > 0 {
			targetStr = fmt.Sprintf("%3d%%", a.ChargeToSOC)
		}

		periodTag := ""
		if periodName != "" {
			periodTag = fmt.Sprintf(" [%s]", periodName)
		}

		desc := a.Description
		if a.Failed && a.Error != "" && !strings.Contains(desc, a.Error) {
			desc = fmt.Sprintf("%s (ERR: %s)", desc, a.Error)
		}

		_, _ = fmt.Fprintf(w, "[%s] [%-3s] %-9s %-8s Tgt:%s | SOC:%5.1f%% (min %2.0f%%) Home:%5.2fkW Sol:%4.2fkW | Imp:$%6.4f Exp:$%6.4f%s | %-24s | %s\n",
			t.Format("2006-01-02 15:04 MST"),
			sitedebug.FormatActionFlags(a),
			modeStr,
			solarStr,
			targetStr,
			soc,
			a.ReserveSOC,
			a.SystemStatus.HomeKW,
			a.SystemStatus.SolarKW,
			impRate,
			expRate,
			periodTag,
			reasonStr,
			desc,
		)
	}
}
