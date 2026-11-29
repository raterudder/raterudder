package main

import (
	"testing"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSettingOverridesApply(t *testing.T) {
	t.Run("AppliesValidOverrides", func(t *testing.T) {
		settings := types.Settings{
			MinBatterySOC: 20,
			MinBatterySOCPeriods: []types.MinBatterySOCPeriod{
				{UtilityPeriodName: "On-Peak", MinBatterySOC: 20},
			},
		}
		o := settingOverrides{
			minSOC:              "30",
			periodMinSOC:        "on-peak=25,Off-Peak=50",
			exportMargin:        "0.05",
			arbitrageDiff:       "0.04",
			gridCharge:          "true",
			gridExportBatteries: "false",
			gridExportSolar:     "true",
			optimizationProfile: "aggressive",
			evStandby:           "true",
			manageTOU:           "true",
			homeLoadStrategy:    "conservative",
		}

		applied, err := o.apply(&settings)
		require.NoError(t, err)
		assert.Len(t, applied, 12)
		assert.Equal(t, 30.0, settings.MinBatterySOC)
		if assert.Len(t, settings.MinBatterySOCPeriods, 2) {
			assert.Equal(t, 25.0, settings.MinBatterySOCPeriods[0].MinBatterySOC)
			assert.Equal(t, "Off-Peak", settings.MinBatterySOCPeriods[1].UtilityPeriodName)
			assert.Equal(t, 50.0, settings.MinBatterySOCPeriods[1].MinBatterySOC)
		}
		assert.Equal(t, "aggressive", settings.OptimizationProfile)
		assert.Equal(t, "conservative", settings.HomeLoadPredictionStrategy)
		assert.True(t, settings.EVChargingStandby)
		assert.True(t, settings.ManageTOUSchedules)
	})

	t.Run("RejectsInvalidOptimizationProfile", func(t *testing.T) {
		settings := types.Settings{}
		_, err := (settingOverrides{optimizationProfile: "turbo"}).apply(&settings)
		assert.ErrorContains(t, err, "invalid --optimization-profile")
	})
}
