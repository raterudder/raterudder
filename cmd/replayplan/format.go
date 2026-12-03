package main

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/raterudder/raterudder/internal/sitedebug"
	"github.com/raterudder/raterudder/pkg/types"
)

func printReplayHeader(
	w io.Writer,
	siteID string,
	loc *time.Location,
	start, end time.Time,
	pollCount int,
	settingsRes sitedebug.SiteSettingsResult,
	overridesApplied []string,
	features map[string]bool,
	featureRelease string,
) {
	s := settingsRes.Settings
	_, _ = fmt.Fprintf(w, "=== REPLAYING PLAN FOR SITE %s (%s) ===\n", siteID, loc.String())
	_, _ = fmt.Fprintf(w, "Window:         %s to %s (%d polls)\n",
		start.Format("2006-01-02 15:04 MST"), end.Format("2006-01-02 15:04 MST"), pollCount)
	if settingsRes.Migrated {
		_, _ = fmt.Fprintf(w, "Settings Ver:   %d -> %d (migrated in-memory)\n", settingsRes.OriginalVersion, settingsRes.MigratedVersion)
	}
	_, _ = fmt.Fprintf(w, "Utility:        %s (Rate: %s) | ESS: %s | Paused=%v | DryRun=%v\n",
		s.UtilityProvider, s.UtilityRate, s.ESS, s.Pause, s.DryRun)
	_, _ = fmt.Fprintf(w, "Settings:       MinSOC=%.1f%% | Periods=%s | ExportMargin=$%.4f | ArbDiff=$%.4f | Profile=%s\n",
		s.MinBatterySOC,
		sitedebug.FormatMinBatterySOCPeriods(s.MinBatterySOCPeriods),
		s.MinBatteryExportDifferenceDollarsPerKWH,
		s.MinArbitrageDifferenceDollarsPerKWH,
		s.OptimizationProfile,
	)
	if len(overridesApplied) > 0 {
		_, _ = fmt.Fprintf(w, "Overrides:      %s\n", strings.Join(overridesApplied, ", "))
	}
	if len(features) > 0 {
		names := make([]string, 0, len(features))
		for k := range features {
			names = append(names, k)
		}
		slices.Sort(names)
		parts := make([]string, 0, len(names))
		for _, k := range names {
			parts = append(parts, fmt.Sprintf("%s=%v", k, features[k]))
		}
		_, _ = fmt.Fprintf(w, "Features (%s): %s\n", featureRelease, strings.Join(parts, ", "))
	}
	_, _ = fmt.Fprintln(w)
}

func actionDiffers(recorded, replayed types.Action) bool {
	// During Pause or active VPP, the backend still runs Plan for forecast generation
	// and then intentionally overrides the recorded Action's mode/reason.
	if recorded.Paused || recorded.Reason == types.ActionReasonVPPActive || recorded.SystemStatus.VPPActive {
		return false
	}
	return recorded.BatteryMode != replayed.BatteryMode ||
		recorded.SolarMode != replayed.SolarMode ||
		recorded.Reason != replayed.Reason ||
		recorded.ChargeToSOC != replayed.ChargeToSOC
}

func printPollComparison(
	w io.Writer,
	fullTS string,
	recorded types.Action,
	replayed types.Action,
	curPrice types.Price,
	futurePrices []types.Price,
	settings types.Settings,
) {
	recSummary := fmt.Sprintf("%-9s %-8s Tgt:%s (%-26s)",
		sitedebug.FormatBatteryMode(recorded.BatteryMode),
		sitedebug.FormatSolarMode(recorded.SolarMode),
		formatTargetSOC(recorded.ChargeToSOC),
		truncateStr(string(recorded.Reason), 26),
	)
	if recorded.Paused {
		recSummary = fmt.Sprintf("PAUSED                   (%-26s)", truncateStr(recorded.Description, 26))
	} else if recorded.Reason == types.ActionReasonVPPActive {
		recSummary = fmt.Sprintf("VPP_ACTIVE               (%-26s)", truncateStr(recorded.Description, 26))
	}

	newSummary := fmt.Sprintf("%-9s %-8s Tgt:%s (%-26s)",
		sitedebug.FormatBatteryMode(replayed.BatteryMode),
		sitedebug.FormatSolarMode(replayed.SolarMode),
		formatTargetSOC(replayed.ChargeToSOC),
		truncateStr(string(replayed.Reason), 26),
	)

	diffMarker := " "
	if actionDiffers(recorded, replayed) {
		diffMarker = "*"
	}

	minSOC := replayed.ReserveSOC
	if minSOC == 0 {
		minSOC = recorded.ReserveSOC
	}

	_, _ = fmt.Fprintf(w, "[%s] %s SOC:%5.1f%% (min %2.0f%%) Home:%5.2fkW | Imp:$%.4f Exp:$%.4f | Recorded: %s | Replayed: %s\n",
		fullTS,
		diffMarker,
		recorded.SystemStatus.BatterySOC,
		minSOC,
		recorded.SystemStatus.HomeKW,
		curPrice.ImportRateDollars(),
		curPrice.ExportRateDollars(settings, futurePrices),
		recSummary,
		newSummary,
	)
}

func printPollDetails(
	w io.Writer,
	fullTS string,
	recorded types.Action,
	replayed types.Action,
	replayedPlan *types.Plan,
	loc *time.Location,
	maxPeriods int,
	showRecordedPlan bool,
) {
	if simStr := sitedebug.FormatSimulationParams(replayed.SimulationParams); simStr != "" {
		_, _ = fmt.Fprintf(w, "  Replayed SimParams: %s\n", simStr)
	}
	if showRecordedPlan {
		if recSim := sitedebug.FormatSimulationParams(recorded.SimulationParams); recSim != "" {
			_, _ = fmt.Fprintf(w, "  Recorded SimParams: %s\n", recSim)
		}
		if recorded.Plan == nil && recorded.HasPlan() {
			if err := recorded.LoadPlan(); err != nil {
				_, _ = fmt.Fprintf(w, "  warning: failed to load recorded plan at %s: %v\n", fullTS, err)
			}
		}
		if recorded.Plan != nil && len(recorded.Plan.Periods) > 0 {
			_, _ = fmt.Fprintf(w, "  --- Recorded Firestore Plan at %s (%d periods) ---\n", fullTS, len(recorded.Plan.Periods))
			sitedebug.FormatPlan(w, recorded.Plan, loc, maxPeriods)
		}
	}
	periodCount := 0
	if replayedPlan != nil {
		periodCount = len(replayedPlan.Periods)
	}
	_, _ = fmt.Fprintf(w, "  --- Replayed Plan at %s (%d periods) ---\n", fullTS, periodCount)
	sitedebug.FormatPlan(w, replayedPlan, loc, maxPeriods)
}

func formatTargetSOC(soc int) string {
	if soc <= 0 {
		return "   -"
	}
	return fmt.Sprintf("%3d%%", soc)
}

func truncateStr(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}
