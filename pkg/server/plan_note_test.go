package server

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPopulatePlanNoteText(t *testing.T) {
	loc := time.FixedZone("EST", -5*3600)
	winStart := time.Date(2026, 11, 30, 12, 0, 0, 0, loc)
	winEnd := time.Date(2026, 11, 30, 20, 0, 0, 0, loc)
	beforeWin := time.Date(2026, 11, 30, 10, 0, 0, 0, loc)
	duringWin := time.Date(2026, 11, 30, 16, 0, 0, 0, loc)

	t.Run("NilInputReturnsNil", func(t *testing.T) {
		assert.Nil(t, populatePlanNoteText(nil, types.Settings{}, loc, beforeWin))
	})

	t.Run("SkippedPeakCharge_Wear_BeforeAndDuringWindow", func(t *testing.T) {
		inBefore := types.PlanNote{
			Kind:        types.PlanNoteSkippedPeakCharge,
			Cause:       types.PlanNoteCauseWear,
			WindowStart: winStart,
			WindowEnd:   winEnd,
		}
		noteBefore := populatePlanNoteText(&inBefore, types.Settings{OptimizationProfile: "balanced"}, loc, beforeWin)
		require.NotNil(t, noteBefore)
		assert.Empty(t, inBefore.Summary, "input PlanNote must not be mutated")
		assert.Empty(t, inBefore.Description, "input PlanNote must not be mutated")
		assert.Equal(t, "Skipping 12 PM peak pre-charge (savings too small)", noteBefore.Summary)
		assert.Contains(t, noteBefore.Description, "12-8 PM peak isn't scheduled")
		assert.Contains(t, noteBefore.Description, "Balanced profile")

		noteDuring := populatePlanNoteText(&inBefore, types.Settings{OptimizationProfile: "balanced"}, loc, duringWin)
		require.NotNil(t, noteDuring)
		assert.Equal(t, "Skipped 12 PM peak pre-charge (savings too small)", noteDuring.Summary)
		assert.Contains(t, noteDuring.Description, "12-8 PM peak was skipped")
	})

	t.Run("SkippedPeakCharge_EfficiencyAndMargin", func(t *testing.T) {
		noteEff := populatePlanNoteText(&types.PlanNote{
			Kind:        types.PlanNoteSkippedPeakCharge,
			Cause:       types.PlanNoteCauseEfficiency,
			WindowStart: winStart,
			WindowEnd:   winEnd,
		}, types.Settings{}, loc, beforeWin)
		require.NotNil(t, noteEff)
		assert.Contains(t, noteEff.Summary, "not cost-effective")
		assert.Contains(t, noteEff.Description, "battery charging and discharging losses")

		noteMargin := populatePlanNoteText(&types.PlanNote{
			Kind:        types.PlanNoteSkippedPeakCharge,
			Cause:       types.PlanNoteCauseMargin,
			WindowStart: winStart,
			WindowEnd:   winEnd,
		}, types.Settings{}, loc, beforeWin)
		require.NotNil(t, noteMargin)
		assert.Contains(t, noteMargin.Summary, "below your minimum savings")
		assert.Contains(t, noteMargin.Description, "Minimum Arbitrage Difference")
	})

	t.Run("SolarExpectedForPeak_WithNonZeroMinutes", func(t *testing.T) {
		startHalf := time.Date(2026, 11, 30, 12, 30, 0, 0, loc)
		endHalf := time.Date(2026, 11, 30, 19, 30, 0, 0, loc)
		note := populatePlanNoteText(&types.PlanNote{
			Kind:        types.PlanNoteSolarExpectedForPeak,
			WindowStart: startHalf,
			WindowEnd:   endHalf,
			TargetSOC:   75,
		}, types.Settings{}, loc, beforeWin)
		require.NotNil(t, note)
		assert.Equal(t, "Skipping grid charge (solar expected to reach 75% by 12:30 PM)", note.Summary)
		assert.Contains(t, note.Description, "12:30-7:30 PM peak")
	})

	t.Run("SkippedBatteryExport_NeededForLoad", func(t *testing.T) {
		expStart := time.Date(2026, 11, 30, 16, 0, 0, 0, loc)
		expEnd := time.Date(2026, 11, 30, 19, 0, 0, 0, loc)
		note := populatePlanNoteText(&types.PlanNote{
			Kind:        types.PlanNoteSkippedBatteryExport,
			Cause:       types.PlanNoteCauseNeededForLoad,
			WindowStart: expStart,
			WindowEnd:   expEnd,
		}, types.Settings{}, loc, beforeWin)
		require.NotNil(t, note)
		assert.Equal(t, "Skipping 4 PM battery export (saving power for home use)", note.Summary)
		assert.Contains(t, note.Description, "during 4-7 PM")
	})

	t.Run("PartialPeakCharge", func(t *testing.T) {
		note := populatePlanNoteText(&types.PlanNote{
			Kind:        types.PlanNotePartialPeakCharge,
			WindowStart: winStart,
			WindowEnd:   winEnd,
			TargetSOC:   54,
		}, types.Settings{}, loc, beforeWin)
		require.NotNil(t, note)
		assert.Equal(t, "Charging to 54% for 12 PM peak (enough for forecasted use)", note.Summary)
		assert.Contains(t, note.Description, "stops at 54%")
	})

	t.Run("SkippedBatteryExport_MarginCappedPreCharge", func(t *testing.T) {
		noteBefore := populatePlanNoteText(&types.PlanNote{
			Kind:        types.PlanNoteSkippedBatteryExport,
			Cause:       types.PlanNoteCauseMargin,
			WindowStart: winStart,
			WindowEnd:   winEnd,
			TargetSOC:   78,
		}, types.Settings{}, loc, beforeWin)
		require.NotNil(t, noteBefore)
		assert.Equal(t, "Capping 12 PM peak prep at 78% (below export margin)", noteBefore.Summary)
		assert.Contains(t, noteBefore.Description, "won't top off to 100%")

		noteDuring := populatePlanNoteText(&types.PlanNote{
			Kind:        types.PlanNoteSkippedBatteryExport,
			Cause:       types.PlanNoteCauseMargin,
			WindowStart: winStart,
			WindowEnd:   winEnd,
			TargetSOC:   78,
		}, types.Settings{}, loc, duringWin)
		require.NotNil(t, noteDuring)
		assert.Equal(t, "Capped 12 PM peak prep at 78% (below export margin)", noteDuring.Summary)
		assert.Contains(t, noteDuring.Description, "didn't top off to 100%")
	})

	t.Run("SkippedSolarExport_Causes", func(t *testing.T) {
		expStart := time.Date(2026, 11, 30, 19, 40, 0, 0, loc)
		expEnd := time.Date(2026, 11, 30, 20, 0, 0, 0, loc)
		deferred := populatePlanNoteText(&types.PlanNote{
			Kind:        types.PlanNoteSkippedSolarExport,
			Cause:       types.PlanNoteCauseDeferredExport,
			WindowStart: expStart,
			WindowEnd:   expEnd,
		}, types.Settings{}, loc, duringWin)
		require.NotNil(t, deferred)
		assert.Equal(t, "Solar powering home (saving export for 7:40 PM)", deferred.Summary)
		assert.Contains(t, deferred.Description, "7:40 PM")

		lowSolar := populatePlanNoteText(&types.PlanNote{
			Kind:        types.PlanNoteSkippedSolarExport,
			Cause:       types.PlanNoteCauseLowSolar,
			WindowStart: duringWin,
			WindowEnd:   winEnd,
		}, types.Settings{}, loc, duringWin)
		require.NotNil(t, lowSolar)
		assert.Equal(t, "Using solar for home (low solar output)", lowSolar.Summary)
		assert.Contains(t, lowSolar.Description, "too low")

		needed := populatePlanNoteText(&types.PlanNote{
			Kind:        types.PlanNoteSkippedSolarExport,
			Cause:       types.PlanNoteCauseNeededForLoad,
			WindowStart: duringWin,
			WindowEnd:   winEnd,
		}, types.Settings{}, loc, duringWin)
		require.NotNil(t, needed)
		assert.Equal(t, "Using solar for home (saving battery for peak)", needed.Summary)
		assert.Contains(t, needed.Description, "preserve battery charge")
	})

	t.Run("UnknownKindOrCauseLeavesTextEmpty", func(t *testing.T) {
		unknownCause := populatePlanNoteText(&types.PlanNote{
			Kind:        types.PlanNoteSkippedPeakCharge,
			Cause:       types.PlanNoteCause("unknown"),
			WindowStart: winStart,
			WindowEnd:   winEnd,
		}, types.Settings{}, loc, beforeWin)
		require.NotNil(t, unknownCause)
		assert.Empty(t, unknownCause.Summary)
		assert.Empty(t, unknownCause.Description)

		unknownKind := populatePlanNoteText(&types.PlanNote{
			Kind:        types.PlanNoteKind("unknown"),
			WindowStart: winStart,
			WindowEnd:   winEnd,
		}, types.Settings{}, loc, beforeWin)
		require.NotNil(t, unknownKind)
		assert.Empty(t, unknownKind.Summary)
		assert.Empty(t, unknownKind.Description)
	})
}

func TestResolveActivePlanNote(t *testing.T) {
	loc := time.FixedZone("EST", -5*3600)
	winStart := time.Date(2026, 11, 30, 12, 0, 0, 0, loc)
	winEnd := time.Date(2026, 11, 30, 20, 0, 0, 0, loc)
	morningTS := time.Date(2026, 11, 30, 10, 0, 0, 0, loc)
	laterMorningTS := time.Date(2026, 11, 30, 11, 0, 0, 0, loc)
	afternoonTS := time.Date(2026, 11, 30, 16, 0, 0, 0, loc)

	morningNote := &types.PlanNote{
		Kind:        types.PlanNoteSkippedPeakCharge,
		Cause:       types.PlanNoteCauseWear,
		WindowStart: winStart,
		WindowEnd:   winEnd,
	}

	t.Run("RetrospectiveNoteReturnedDuringActivePeak", func(t *testing.T) {
		earlier := []types.Action{
			{
				Timestamp:   morningTS,
				BatteryMode: types.BatteryModeLoad,
				Reason:      types.ActionReasonBatteryAtReserve,
				Plan:        &types.Plan{Note: morningNote},
			},
		}
		latest := &types.Action{
			Timestamp:   afternoonTS,
			BatteryMode: types.BatteryModeLoad,
			Reason:      types.ActionReasonBatteryAtReserve,
			Plan:        &types.Plan{},
		}

		resolved := resolveActivePlanNote(latest, earlier, types.Settings{OptimizationProfile: "balanced"}, loc, afternoonTS)
		require.NotNil(t, resolved)
		assert.Equal(t, types.PlanNoteSkippedPeakCharge, resolved.Kind)
		assert.Contains(t, resolved.Summary, "Skipped 12 PM peak pre-charge")
	})

	t.Run("InvalidatedWhenLaterChargeOccurred", func(t *testing.T) {
		earlier := []types.Action{
			{
				Timestamp:   morningTS,
				BatteryMode: types.BatteryModeLoad,
				Reason:      types.ActionReasonBatteryAtReserve,
				Plan:        &types.Plan{Note: morningNote},
			},
			{
				Timestamp:   laterMorningTS,
				BatteryMode: types.BatteryModeChargeAny,
				Reason:      types.ActionReasonDeficitChargeNow,
			},
		}
		latest := &types.Action{
			Timestamp:   afternoonTS,
			BatteryMode: types.BatteryModeLoad,
			Reason:      types.ActionReasonBatteryAtReserve,
			Plan:        &types.Plan{},
		}

		resolved := resolveActivePlanNote(latest, earlier, types.Settings{}, loc, afternoonTS)
		assert.Nil(t, resolved, "must suppress stale skippedPeakCharge after a later ChargeAny")
	})

	t.Run("InvalidatedWhenAbnormalUsageActive", func(t *testing.T) {
		earlier := []types.Action{
			{
				Timestamp:   morningTS,
				BatteryMode: types.BatteryModeLoad,
				Reason:      types.ActionReasonBatteryAtReserve,
				Plan:        &types.Plan{Note: morningNote},
			},
		}
		latest := &types.Action{
			Timestamp:               afternoonTS,
			BatteryMode:             types.BatteryModeLoad,
			Reason:                  types.ActionReasonBatteryAtReserve,
			RecentHomeUsageAbnormal: true,
			Plan:                    &types.Plan{},
		}

		resolved := resolveActivePlanNote(latest, earlier, types.Settings{}, loc, afternoonTS)
		assert.Nil(t, resolved, "must suppress retrospective note when abnormal usage is active")
	})

	t.Run("InvalidatedWhenEmergencyModeOccurred", func(t *testing.T) {
		earlier := []types.Action{
			{
				Timestamp:   morningTS,
				BatteryMode: types.BatteryModeLoad,
				Reason:      types.ActionReasonBatteryAtReserve,
				Plan:        &types.Plan{Note: morningNote},
			},
			{
				Timestamp:   laterMorningTS,
				BatteryMode: types.BatteryModeNoChange,
				Reason:      types.ActionReasonEmergencyMode,
			},
		}
		latest := &types.Action{
			Timestamp:   afternoonTS,
			BatteryMode: types.BatteryModeLoad,
			Reason:      types.ActionReasonSufficientBattery,
			Plan:        &types.Plan{},
		}

		resolved := resolveActivePlanNote(latest, earlier, types.Settings{}, loc, afternoonTS)
		assert.Nil(t, resolved, "must suppress stale skippedPeakCharge after manual emergencyMode")
	})

	t.Run("InvalidatedWhenPausedOrOutageOccurred", func(t *testing.T) {
		earlierPaused := []types.Action{
			{Timestamp: morningTS, BatteryMode: types.BatteryModeLoad, Plan: &types.Plan{Note: morningNote}},
			{Timestamp: laterMorningTS, Paused: true},
		}
		latest := &types.Action{Timestamp: afternoonTS, BatteryMode: types.BatteryModeLoad, Plan: &types.Plan{}}
		assert.Nil(t, resolveActivePlanNote(latest, earlierPaused, types.Settings{}, loc, afternoonTS))

		earlierOutage := []types.Action{
			{Timestamp: morningTS, BatteryMode: types.BatteryModeLoad, Plan: &types.Plan{Note: morningNote}},
			{Timestamp: laterMorningTS, SystemStatus: types.SystemStatus{GridUnavailable: true}},
		}
		assert.Nil(t, resolveActivePlanNote(latest, earlierOutage, types.Settings{}, loc, afternoonTS))
	})

	t.Run("SkippedSolarExportNotCarriedRetrospectively", func(t *testing.T) {
		solarNote := &types.PlanNote{
			Kind:        types.PlanNoteSkippedSolarExport,
			Cause:       types.PlanNoteCauseLowSolar,
			WindowStart: time.Date(2026, 11, 30, 13, 0, 0, 0, loc),
			WindowEnd:   winEnd,
		}
		earlier := []types.Action{
			{
				Timestamp:   time.Date(2026, 11, 30, 13, 20, 0, 0, loc),
				BatteryMode: types.BatteryModeLoad,
				SolarMode:   types.SolarModeAny,
				Reason:      types.ActionReasonSufficientBattery,
				Plan:        &types.Plan{Note: solarNote},
			},
		}
		// After sunset (18:00), latest action has no note -> must NOT carry lowSolar note into dark hours.
		eveningTS := time.Date(2026, 11, 30, 18, 0, 0, 0, loc)
		latest := &types.Action{
			Timestamp:   eveningTS,
			BatteryMode: types.BatteryModeLoad,
			SolarMode:   types.SolarModeAny,
			Reason:      types.ActionReasonSufficientBattery,
			Plan:        &types.Plan{},
		}
		resolved := resolveActivePlanNote(latest, earlier, types.Settings{}, loc, eveningTS)
		assert.Nil(t, resolved, "skippedSolarExport must not be carried retrospectively after solar stops")
	})
}

func TestPopulateActionPlanNotes(t *testing.T) {
	loc := time.FixedZone("EST", -5*3600)
	winStart := time.Date(2026, 11, 30, 12, 0, 0, 0, loc)
	winEnd := time.Date(2026, 11, 30, 20, 0, 0, 0, loc)
	morningTS := time.Date(2026, 11, 30, 10, 0, 0, 0, loc)
	afternoonTS := time.Date(2026, 11, 30, 16, 0, 0, 0, loc)

	t.Run("DoesNotMutateOriginalPointersAndHandlesUnsortedActions", func(t *testing.T) {
		origNote := &types.PlanNote{
			Kind:        types.PlanNoteSkippedPeakCharge,
			Cause:       types.PlanNoteCauseWear,
			WindowStart: winStart,
			WindowEnd:   winEnd,
		}
		origPlan := &types.Plan{Note: origNote}
		// Deliberately reverse-chronological order
		actions := []types.Action{
			{Timestamp: afternoonTS, BatteryMode: types.BatteryModeLoad, Reason: types.ActionReasonBatteryAtReserve, Plan: &types.Plan{}},
			{Timestamp: morningTS, BatteryMode: types.BatteryModeLoad, Reason: types.ActionReasonBatteryAtReserve, Plan: origPlan},
		}

		populateActionPlanNotes(actions, types.Settings{OptimizationProfile: "balanced"}, loc, afternoonTS)

		// Original pointer must not be mutated
		assert.Empty(t, origNote.Summary)
		assert.Empty(t, origNote.Description)

		// Morning action formatted in pre-window tense
		require.NotNil(t, actions[1].Plan.Note)
		assert.Contains(t, actions[1].Plan.Note.Summary, "Skipping 12 PM peak pre-charge")

		// Afternoon (latest) action gets retrospective past-tense note
		require.NotNil(t, actions[0].Plan.Note)
		assert.Contains(t, actions[0].Plan.Note.Summary, "Skipped 12 PM peak pre-charge")
	})

	t.Run("ClearsInvalidatedNoteOnLatestAction", func(t *testing.T) {
		note := &types.PlanNote{
			Kind:        types.PlanNoteSkippedPeakCharge,
			Cause:       types.PlanNoteCauseWear,
			WindowStart: winStart,
			WindowEnd:   winEnd,
		}
		actions := []types.Action{
			{
				Timestamp:               morningTS,
				BatteryMode:             types.BatteryModeLoad,
				Reason:                  types.ActionReasonBatteryAtReserve,
				RecentHomeUsageAbnormal: true,
				Plan:                    &types.Plan{Note: note},
			},
		}
		populateActionPlanNotes(actions, types.Settings{}, loc, morningTS)
		assert.Nil(t, actions[0].Plan.Note)
	})

	t.Run("FeatureFlagDisabledClearsStoredNotes", func(t *testing.T) {
		origNote := &types.PlanNote{
			Kind:        types.PlanNoteSkippedPeakCharge,
			Cause:       types.PlanNoteCauseWear,
			WindowStart: winStart,
			WindowEnd:   winEnd,
		}
		actions := []types.Action{
			{Timestamp: morningTS, BatteryMode: types.BatteryModeLoad, Plan: &types.Plan{Note: origNote}},
		}
		srv := &Server{nowFunc: func() time.Time { return morningTS }}
		disabledCtx := ffPlanNotes.With(context.Background(), false)
		srv.populateHistoryPlanNotesWithSettings(disabledCtx, actions, types.Settings{})
		assert.Nil(t, actions[0].Plan.Note, "disabled planNotes flag must clear stored notes")
	})
}
