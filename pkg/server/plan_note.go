package server

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/raterudder/raterudder/pkg/feats"
	"github.com/raterudder/raterudder/pkg/types"
)

var ffPlanNotes = feats.Bool("planNotes", true)

func clearActionPlanNotes(actions []types.Action) {
	for i := range actions {
		if actions[i].Plan != nil && actions[i].Plan.Note != nil {
			planCopy := *actions[i].Plan
			planCopy.Note = nil
			actions[i].Plan = &planCopy
		}
	}
}

// planNoteInvalidationRule declaratively defines what later actions invalidate a
// retrospective PlanNote when looking back during an active window (e.g., at 4 PM
// for a 12-8 PM peak). Kept in Go rather than persisted in Firestore so rules stay
// retroactively updatable without bloating stored action documents.
type planNoteInvalidationRule struct {
	batteryModes            []types.BatteryMode
	solarModes              []types.SolarMode
	reasons                 []types.ActionReason
	invalidateOnAbnormalUse bool
	noRetrospective         bool
}

var commonInvalidatingReasons = []types.ActionReason{
	types.ActionReasonEmergencyMode,
	types.ActionReasonVPPActive,
	types.ActionReasonGridUnavailable,
	types.ActionReasonHasAlarms,
	types.ActionReasonMissingBattery,
}

var planNoteInvalidationRules = map[types.PlanNoteKind]planNoteInvalidationRule{
	types.PlanNoteSkippedPeakCharge: {
		batteryModes:            []types.BatteryMode{types.BatteryModeChargeAny},
		reasons:                 commonInvalidatingReasons,
		invalidateOnAbnormalUse: true,
	},
	types.PlanNoteSolarExpectedForPeak: {
		batteryModes:            []types.BatteryMode{types.BatteryModeChargeAny},
		reasons:                 commonInvalidatingReasons,
		invalidateOnAbnormalUse: true,
	},
	types.PlanNoteSkippedBatteryExport: {
		batteryModes: []types.BatteryMode{types.BatteryModeExport},
		reasons:      commonInvalidatingReasons,
	},
	types.PlanNotePartialPeakCharge: {
		reasons:                 commonInvalidatingReasons,
		invalidateOnAbnormalUse: true,
	},
	types.PlanNoteSkippedSolarExport: {
		batteryModes:    []types.BatteryMode{types.BatteryModeExport},
		solarModes:      []types.SolarMode{types.SolarModeExport},
		reasons:         commonInvalidatingReasons,
		noRetrospective: true,
	},
}

func isPlanNoteInvalidatedBy(note *types.PlanNote, laterAction types.Action) bool {
	if note == nil {
		return false
	}
	if laterAction.Paused || laterAction.Fault || laterAction.SystemStatus.GridUnavailable || laterAction.SystemStatus.EmergencyMode {
		return true
	}
	rule, ok := planNoteInvalidationRules[note.Kind]
	if !ok {
		return false
	}
	if rule.invalidateOnAbnormalUse && laterAction.RecentHomeUsageAbnormal {
		return true
	}
	if len(rule.batteryModes) > 0 && slices.Contains(rule.batteryModes, laterAction.BatteryMode) {
		return true
	}
	if len(rule.solarModes) > 0 && slices.Contains(rule.solarModes, laterAction.SolarMode) {
		return true
	}
	if len(rule.reasons) > 0 && slices.Contains(rule.reasons, laterAction.Reason) {
		return true
	}
	return false
}

// resolveActivePlanNote returns the single active PlanNote to display at `now`,
// checking latestAction.Plan.Note first and falling back to the most recent
// non-invalidated earlier note from `earlierActions` whose [WindowStart, WindowEnd)
// covers `now`. Actions in `earlierActions` are expected in chronological order.
func resolveActivePlanNote(
	latestAction *types.Action,
	earlierActions []types.Action,
	settings types.Settings,
	loc *time.Location,
	now time.Time,
) *types.PlanNote {
	if latestAction == nil {
		return nil
	}
	if loc == nil {
		loc = time.UTC
	}
	nowLocal := now.In(loc)

	if latestAction.Plan != nil && latestAction.Plan.Note != nil {
		if !isPlanNoteInvalidatedBy(latestAction.Plan.Note, *latestAction) {
			return populatePlanNoteText(latestAction.Plan.Note, settings, loc, nowLocal)
		}
	}

	// Retrospective lookup: find the most recent earlier note whose window is active now.
	for i := len(earlierActions) - 1; i >= 0; i-- {
		act := &earlierActions[i]
		if act.Plan == nil || act.Plan.Note == nil {
			continue
		}
		note := act.Plan.Note
		if rule, ok := planNoteInvalidationRules[note.Kind]; ok && rule.noRetrospective {
			continue
		}
		if note.WindowStart.IsZero() || note.WindowEnd.IsZero() {
			continue
		}
		if nowLocal.Before(note.WindowStart) || !nowLocal.Before(note.WindowEnd) {
			continue
		}

		// Verify no action after this note (up to and including latestAction) invalidated it.
		invalidated := isPlanNoteInvalidatedBy(note, *latestAction)
		for j := i + 1; !invalidated && j < len(earlierActions); j++ {
			if isPlanNoteInvalidatedBy(note, earlierActions[j]) {
				invalidated = true
			}
		}
		if invalidated {
			return nil
		}

		return populatePlanNoteText(note, settings, loc, nowLocal)
	}

	return nil
}

// populateActionPlanNotes formats Plan.Note text on all actions in place (copying
// Plan and Note pointers so callers' originals are never mutated). On the latest
// action by timestamp, invalidated notes are cleared and retrospective resolution
// at `now` is applied if it lacks a note while inside an active earlier window.
func populateActionPlanNotes(actions []types.Action, settings types.Settings, loc *time.Location, now time.Time) {
	if len(actions) == 0 {
		return
	}
	if loc == nil {
		loc = time.UTC
	}

	// Track the chronologically latest action without reordering the caller's slice.
	latestIdx := 0
	for i := 1; i < len(actions); i++ {
		if actions[i].Timestamp.After(actions[latestIdx].Timestamp) {
			latestIdx = i
		}
	}

	for i := range actions {
		if actions[i].Plan != nil && actions[i].Plan.Note != nil {
			planCopy := *actions[i].Plan
			if isPlanNoteInvalidatedBy(actions[i].Plan.Note, actions[i]) {
				planCopy.Note = nil
				actions[i].Plan = &planCopy
				continue
			}
			refTime := actions[i].Timestamp
			if refTime.IsZero() {
				refTime = now
			}
			planCopy.Note = populatePlanNoteText(actions[i].Plan.Note, settings, loc, refTime.In(loc))
			actions[i].Plan = &planCopy
		}
	}

	// For the latest action, also check retrospective resolution at `now`.
	latest := &actions[latestIdx]
	if latest.Plan == nil || latest.Plan.Note == nil {
		earlier := make([]types.Action, 0, len(actions)-1)
		for i := range actions {
			if i != latestIdx && !actions[i].Timestamp.After(latest.Timestamp) {
				earlier = append(earlier, actions[i])
			}
		}
		slices.SortFunc(earlier, func(a, b types.Action) int {
			return a.Timestamp.Compare(b.Timestamp)
		})
		if retro := resolveActivePlanNote(latest, earlier, settings, loc, now); retro != nil {
			var planCopy types.Plan
			if latest.Plan != nil {
				planCopy = *latest.Plan
			}
			planCopy.Note = retro
			latest.Plan = &planCopy
		}
	}
}

func formatCompactTime(t time.Time, loc *time.Location) string {
	if t.IsZero() {
		return ""
	}
	tl := t.In(loc)
	if tl.Minute() == 0 {
		return tl.Format("3 PM")
	}
	return tl.Format("3:04 PM")
}

func formatCompactWindow(start, end time.Time, loc *time.Location) string {
	if start.IsZero() {
		return ""
	}
	sl := start.In(loc)
	if end.IsZero() {
		return formatCompactTime(sl, loc)
	}
	el := end.In(loc)
	startMeridiem := sl.Format("PM")
	endMeridiem := el.Format("PM")
	if startMeridiem == endMeridiem {
		var startPart string
		if sl.Minute() == 0 {
			startPart = sl.Format("3")
		} else {
			startPart = sl.Format("3:04")
		}
		return fmt.Sprintf("%s-%s", startPart, formatCompactTime(el, loc))
	}
	return fmt.Sprintf("%s-%s", formatCompactTime(sl, loc), formatCompactTime(el, loc))
}

func formatOptimizationProfileName(profile string) string {
	switch strings.ToLower(strings.TrimSpace(profile)) {
	case "conservative":
		return "Conservative"
	case "aggressive":
		return "Aggressive"
	default:
		return "Balanced"
	}
}

// populatePlanNoteText returns a new PlanNote with Summary and Description
// rendered using site timezone, optimization profile, and current time `now`
// for natural tense, without mutating the input PlanNote.
func populatePlanNoteText(note *types.PlanNote, settings types.Settings, loc *time.Location, now time.Time) *types.PlanNote {
	if note == nil {
		return nil
	}
	if loc == nil {
		loc = time.UTC
	}
	out := *note
	nowLocal := now.In(loc)
	inOrPastWindow := !out.WindowStart.IsZero() && !nowLocal.Before(out.WindowStart.In(loc))

	startStr := formatCompactTime(out.WindowStart, loc)
	windowStr := formatCompactWindow(out.WindowStart, out.WindowEnd, loc)
	profileName := formatOptimizationProfileName(settings.OptimizationProfile)

	switch out.Kind {
	case types.PlanNoteSkippedPeakCharge:
		switch out.Cause {
		case types.PlanNoteCauseEfficiency:
			if inOrPastWindow {
				out.Summary = fmt.Sprintf("Skipped %s peak pre-charge (not cost-effective)", startStr)
				out.Description = fmt.Sprintf("Grid pre-charge for the %s peak was skipped because off-peak savings wouldn't have covered battery charging and discharging losses.", windowStr)
			} else {
				out.Summary = fmt.Sprintf("Skipping %s peak pre-charge (not cost-effective)", startStr)
				out.Description = fmt.Sprintf("Grid pre-charge for the %s peak isn't scheduled because off-peak savings wouldn't cover battery charging and discharging losses.", windowStr)
			}
		case types.PlanNoteCauseMargin:
			if inOrPastWindow {
				out.Summary = fmt.Sprintf("Skipped %s peak pre-charge (below your minimum savings)", startStr)
				out.Description = fmt.Sprintf("Grid pre-charge for the %s peak was skipped because the rate difference was below your Minimum Arbitrage Difference setting.", windowStr)
			} else {
				out.Summary = fmt.Sprintf("Skipping %s peak pre-charge (below your minimum savings)", startStr)
				out.Description = fmt.Sprintf("Grid pre-charge for the %s peak isn't scheduled because the rate difference is below your Minimum Arbitrage Difference setting.", windowStr)
			}
		case types.PlanNoteCauseWear:
			if inOrPastWindow {
				out.Summary = fmt.Sprintf("Skipped %s peak pre-charge (savings too small)", startStr)
				out.Description = fmt.Sprintf("Grid pre-charge for the %s peak was skipped because the small savings weren't worth the extra battery wear on your %s profile.", windowStr, profileName)
			} else {
				out.Summary = fmt.Sprintf("Skipping %s peak pre-charge (savings too small)", startStr)
				out.Description = fmt.Sprintf("Grid pre-charge for the %s peak isn't scheduled because the small savings aren't worth the extra battery wear on your %s profile.", windowStr, profileName)
			}
		default:
			slog.Warn("unknown plan note cause", slog.String("kind", string(out.Kind)), slog.String("cause", string(out.Cause)))
		}

	case types.PlanNoteSolarExpectedForPeak:
		if inOrPastWindow {
			out.Summary = fmt.Sprintf("Skipped grid charge (solar expected to cover %s peak)", startStr)
			out.Description = fmt.Sprintf("Grid pre-charge was skipped earlier because forecasted solar was expected to recharge your battery to ~%d%% before the %s peak.", out.TargetSOC, windowStr)
		} else {
			out.Summary = fmt.Sprintf("Skipping grid charge (solar expected to reach %d%% by %s)", out.TargetSOC, startStr)
			out.Description = fmt.Sprintf("Forecasted solar is expected to recharge your battery to ~%d%% before the %s peak, so grid charging isn't needed.", out.TargetSOC, windowStr)
		}

	case types.PlanNoteSkippedBatteryExport:
		switch out.Cause {
		case types.PlanNoteCauseNeededForLoad:
			if inOrPastWindow {
				out.Summary = fmt.Sprintf("Skipped %s battery export (saved power for home use)", startStr)
				out.Description = fmt.Sprintf("Battery export during %s was skipped so your battery could cover more expensive home usage instead.", windowStr)
			} else {
				out.Summary = fmt.Sprintf("Skipping %s battery export (saving power for home use)", startStr)
				out.Description = fmt.Sprintf("Battery export during %s isn't scheduled because using that energy to power your home saves more.", windowStr)
			}
		case types.PlanNoteCauseEfficiency:
			if inOrPastWindow {
				out.Summary = fmt.Sprintf("Skipped %s battery export (not cost-effective)", startStr)
				out.Description = fmt.Sprintf("Battery export during %s was skipped because export credits wouldn't have covered battery charging and discharging losses.", windowStr)
			} else {
				out.Summary = fmt.Sprintf("Skipping %s battery export (not cost-effective)", startStr)
				out.Description = fmt.Sprintf("Battery export during %s isn't scheduled because export credits wouldn't cover battery charging and discharging losses.", windowStr)
			}
		case types.PlanNoteCauseMargin:
			if out.TargetSOC > 0 {
				if inOrPastWindow {
					out.Summary = fmt.Sprintf("Capped %s peak prep at %d%% (below export margin)", startStr, out.TargetSOC)
					out.Description = fmt.Sprintf("Grid charging for the %s peak didn't top off to 100%% for battery export because the export spread was below your Minimum Export Difference setting.", windowStr)
				} else {
					out.Summary = fmt.Sprintf("Capping %s peak prep at %d%% (below export margin)", startStr, out.TargetSOC)
					out.Description = fmt.Sprintf("Grid charging for the %s peak won't top off to 100%% for battery export because the export spread is below your Minimum Export Difference setting.", windowStr)
				}
			} else if inOrPastWindow {
				out.Summary = fmt.Sprintf("Skipped %s battery export (below your minimum margin)", startStr)
				out.Description = fmt.Sprintf("Battery export during %s was skipped because the export rate was below your Minimum Export Difference setting.", windowStr)
			} else {
				out.Summary = fmt.Sprintf("Skipping %s battery export (below your minimum margin)", startStr)
				out.Description = fmt.Sprintf("Battery export during %s isn't scheduled because the export rate is below your Minimum Export Difference setting.", windowStr)
			}
		case types.PlanNoteCauseWear:
			if inOrPastWindow {
				out.Summary = fmt.Sprintf("Skipped %s battery export (savings too small)", startStr)
				out.Description = fmt.Sprintf("Battery export during %s was skipped because the small return wasn't worth the extra battery wear on your %s profile.", windowStr, profileName)
			} else {
				out.Summary = fmt.Sprintf("Skipping %s battery export (savings too small)", startStr)
				out.Description = fmt.Sprintf("Battery export during %s isn't scheduled because the small return isn't worth the extra battery wear on your %s profile.", windowStr, profileName)
			}
		default:
			slog.Warn("unknown plan note cause", slog.String("kind", string(out.Kind)), slog.String("cause", string(out.Cause)))
		}

	case types.PlanNotePartialPeakCharge:
		if inOrPastWindow {
			out.Summary = fmt.Sprintf("Charged to %d%% for %s peak (sized for forecasted use)", out.TargetSOC, startStr)
			out.Description = fmt.Sprintf("Pre-charging stopped at %d%% because that was projected to cover your %s peak usage down to reserve.", out.TargetSOC, windowStr)
		} else {
			out.Summary = fmt.Sprintf("Charging to %d%% for %s peak (enough for forecasted use)", out.TargetSOC, startStr)
			out.Description = fmt.Sprintf("Pre-charging stops at %d%% because that's enough to cover your forecasted %s peak usage without buying extra grid power.", out.TargetSOC, windowStr)
		}

	case types.PlanNoteSkippedSolarExport:
		switch out.Cause {
		case types.PlanNoteCauseDeferredExport:
			out.Summary = fmt.Sprintf("Solar powering home (saving export for %s)", startStr)
			out.Description = fmt.Sprintf("Solar is powering your home directly instead of exporting to avoid battery inverter losses, with surplus battery energy scheduled to export at %s.", startStr)
		case types.PlanNoteCauseLowSolar:
			out.Summary = "Using solar for home (low solar output)"
			out.Description = "Direct solar export isn't active because current solar output is too low to outweigh battery discharge losses, so solar is powering your home directly."
		case types.PlanNoteCauseNeededForLoad:
			out.Summary = "Using solar for home (saving battery for peak)"
			out.Description = "Direct solar export is paused so solar can cover your home and preserve battery charge for the rest of the peak period."
		default:
			slog.Warn("unknown plan note cause", slog.String("kind", string(out.Kind)), slog.String("cause", string(out.Cause)))
		}

	default:
		slog.Warn("unknown plan note kind", slog.String("kind", string(out.Kind)), slog.String("cause", string(out.Cause)))
	}
	return &out
}
