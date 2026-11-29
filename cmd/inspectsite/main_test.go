package main

import (
	"bytes"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPrintActionHistory(t *testing.T) {
	t.Run("FormatsLocalTimezoneModesFlagsRatesAndErrors", func(t *testing.T) {
		chi, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)

		start := time.Date(2026, 7, 15, 0, 0, 0, 0, chi)
		end := start.AddDate(0, 0, 1)
		utcTS := time.Date(2026, 7, 15, 19, 20, 0, 0, time.UTC)

		settings := types.Settings{
			Location: &types.SiteLocation{TimeZone: "America/Chicago"},
		}
		actions := []types.Action{
			{
				Timestamp:   utcTS,
				BatteryMode: types.BatteryModeChargeAny,
				SolarMode:   types.SolarModeAny,
				ChargeToSOC: 80,
				ReserveSOC:  20,
				Reason:      types.ActionReasonDeficitChargeNow,
				Description: "Charging from grid",
				Failed:      true,
				Error:       "timeout",
				CurrentPrice: &types.Price{
					TSStart:                       utcTS.Truncate(time.Hour),
					TSEnd:                         utcTS.Truncate(time.Hour).Add(time.Hour),
					DollarsPerKWH:                 0.12,
					SeparateGenerationCredit:      true,
					GenerationCreditDollarsPerKWH: 0.05,
					PeriodName:                    "Off-Peak",
				},
				SystemStatus: types.SystemStatus{
					Timestamp:  utcTS,
					BatterySOC: 35.5,
					HomeKW:     2.4,
					SolarKW:    1.1,
				},
			},
		}

		var buf bytes.Buffer
		printActionHistory(&buf, actions, settings, chi, start, end)
		out := buf.String()

		assert.Contains(t, out, "2026-07-15 14:20 CDT")
		assert.Contains(t, out, "[!  ]")
		assert.Contains(t, out, "ChargeAny")
		assert.Contains(t, out, "Tgt: 80%")
		assert.Contains(t, out, "SOC: 35.5% (min 20%)")
		assert.Contains(t, out, "Imp:$0.1200 Exp:$0.0500 [Off-Peak]")
		assert.Contains(t, out, "ERR: timeout")
	})
}
