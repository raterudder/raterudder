package sitedebug

import (
	"bytes"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFormatBatteryMode(t *testing.T) {
	t.Run("AllKnownModes", func(t *testing.T) {
		assert.Equal(t, "NoChange", FormatBatteryMode(types.BatteryModeNoChange))
		assert.Equal(t, "Standby", FormatBatteryMode(types.BatteryModeStandby))
		assert.Equal(t, "ChargeAny", FormatBatteryMode(types.BatteryModeChargeAny))
		assert.Equal(t, "Load", FormatBatteryMode(types.BatteryModeLoad))
		assert.Equal(t, "Export", FormatBatteryMode(types.BatteryModeExport))
		assert.Equal(t, "Mode(99)", FormatBatteryMode(types.BatteryMode(99)))
	})
}

func TestFormatSolarMode(t *testing.T) {
	t.Run("AllKnownModes", func(t *testing.T) {
		assert.Equal(t, "NoChange", FormatSolarMode(types.SolarModeNoChange))
		assert.Equal(t, "NoExport", FormatSolarMode(types.SolarModeNoExport))
		assert.Equal(t, "Any", FormatSolarMode(types.SolarModeAny))
		assert.Equal(t, "Export", FormatSolarMode(types.SolarModeExport))
		assert.Equal(t, "Solar(99)", FormatSolarMode(types.SolarMode(99)))
	})
}

func TestFormatActionFlags(t *testing.T) {
	t.Run("CombinesActiveMarkers", func(t *testing.T) {
		assert.Equal(t, "-", FormatActionFlags(types.Action{}))
		assert.Equal(t, "PF!DVHC", FormatActionFlags(types.Action{
			Paused: true,
			Fault:  true,
			Failed: true,
			DryRun: true,
			SystemStatus: types.SystemStatus{
				VPPActive:        true,
				BatteryHeating:   true,
				BatteryUnderTemp: true,
			},
		}))
	})
}

func TestFormatSettings(t *testing.T) {
	t.Run("IncludesMigrationAuthOptionsAndFeatures", func(t *testing.T) {
		chi, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)

		res := SiteSettingsResult{
			Settings: types.Settings{
				Release:             "production",
				UpdateGroup:         4,
				Pause:               false,
				DryRun:              true,
				ESS:                 "tesla",
				UtilityProvider:     "comed",
				UtilityRate:         "comed_besh",
				OptimizationProfile: "balanced",
				MinBatterySOC:       20,
				UtilityRateOptions: types.UtilityRateOptions{
					NetMeteringScheme: "nem2",
					EVCredit:          true,
				},
				ESSAuthStatus: types.ESSAuthStatus{
					ConsecutiveFailures: 2,
					LastAttempt:         time.Date(2026, 7, 15, 18, 0, 0, 0, time.UTC),
				},
			},
			OriginalVersion: 19,
			MigratedVersion: types.CurrentSettingsVersion,
			Migrated:        true,
			UpdatedAt:       time.Date(2026, 7, 15, 19, 0, 0, 0, time.UTC),
		}

		var buf bytes.Buffer
		FormatSettings(&buf, "site1", res, map[string]bool{"notifications": true}, "production", chi)
		out := buf.String()

		assert.Contains(t, out, "19 -> 21 (migrated in-memory)")
		assert.Contains(t, out, "CDT")
		assert.Contains(t, out, "DryRun=true")
		assert.Contains(t, out, "UpdateGroup: 4")
		assert.Contains(t, out, "Failures=2")
		assert.Contains(t, out, "NetMeteringScheme=nem2")
		assert.Contains(t, out, "Features (production): notifications=true")
	})
}

func TestFormatPlan(t *testing.T) {
	t.Run("FormatsSummaryAndPeriodsInLocation", func(t *testing.T) {
		chi, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)
		ts := time.Date(2026, 7, 15, 19, 0, 0, 0, time.UTC)

		plan := &types.Plan{
			HorizonHours:       24,
			TotalProjectedCost: 1.25,
			TotalExportCredits: 0.40,
			NetEconomicBenefit: 0.85,
			Periods: []types.PlanPeriod{
				{
					TSStart:       ts,
					TSEnd:         ts.Add(20 * time.Minute),
					BatteryMode:   types.BatteryModeChargeAny,
					SolarMode:     types.SolarModeAny,
					StartSOC:      25,
					EndSOC:        35,
					ReserveSOC:    20,
					ImportDollars: 0.12,
					ExportDollars: 0.05,
					Reason:        types.ActionReasonDeficitChargeNow,
				},
			},
		}

		var buf bytes.Buffer
		FormatPlan(&buf, plan, chi, 10)
		out := buf.String()

		assert.Contains(t, out, "Horizon=24h")
		assert.Contains(t, out, "14:00-14:20")
		assert.Contains(t, out, "ChargeAny")
		assert.Contains(t, out, "Any")
	})
}
