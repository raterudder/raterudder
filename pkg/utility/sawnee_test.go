package utility

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSawneeUtility(t *testing.T) {
	t.Run("Schedule H Seasonal WPCA and Legacy Solar Fallback", func(t *testing.T) {
		u := &genericTOU{}
		settings := types.Settings{
			UtilityProvider: "sawnee",
			UtilityRate:     "sawnee_h",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "solar",
			},
		}
		require.NoError(t, u.ApplySettings(context.Background(), settings))

		// Summer (May - September): $0.0767 base + $0.03725 WPCA = $0.11395/kWh
		// Post-May 1, 2026 instantaneous export (NEM-18): $0.0379/kWh
		for _, hour := range []int{2, 7, 12, 18, 23} {
			p, err := u.priceForTime(time.Date(2026, time.June, 15, hour, 0, 0, 0, etLocation))
			if assert.NoError(t, err) {
				assert.InDelta(t, 0.11395, p.DollarsPerKWH, 1e-6)
				assert.Zero(t, p.GridUseDollarsPerKWH)
				assert.Empty(t, p.PeriodName)
				assert.True(t, p.SeparateGenerationCredit)
				assert.InDelta(t, 0.0379, p.GenerationCreditDollarsPerKWH, 1e-6)
			}
		}

		// May and September also use Summer WPCA ($0.11395/kWh)
		pMay, err := u.priceForTime(time.Date(2026, time.May, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.11395, pMay.DollarsPerKWH, 1e-6)
		}
		pSep, err := u.priceForTime(time.Date(2026, time.September, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.11395, pSep.DollarsPerKWH, 1e-6)
		}

		// Winter (Jan - Apr & Oct - Dec): $0.0767 base + $0.0320 WPCA = $0.1087/kWh
		// Pre-May 1, 2026 instantaneous export (NEM-17): $0.0348/kWh
		pFeb, err := u.priceForTime(time.Date(2026, time.February, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.1087, pFeb.DollarsPerKWH, 1e-6)
			assert.True(t, pFeb.SeparateGenerationCredit)
			assert.InDelta(t, 0.0348, pFeb.GenerationCreditDollarsPerKWH, 1e-6)
		}
		pNov, err := u.priceForTime(time.Date(2026, time.November, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.1087, pNov.DollarsPerKWH, 1e-6)
			assert.True(t, pNov.SeparateGenerationCredit)
			assert.InDelta(t, 0.0379, pNov.GenerationCreditDollarsPerKWH, 1e-6)
		}

		periods, err := u.GetPeriods(context.Background())
		require.NoError(t, err)
		assert.Empty(t, periods)
	})

	t.Run("Schedule TU-28 Rate with Seasonal WPCA", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "sawnee",
			UtilityRate:     "sawnee_tu",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "instantaneous",
			},
		})
		require.NoError(t, err)

		periods, err := u.GetPeriods(context.Background())
		require.NoError(t, err)
		names := make(map[string]bool)
		for _, p := range periods {
			names[p.Name] = true
		}
		assert.True(t, names["On-Peak"])
		assert.True(t, names["Off-Peak"])

		// Summer Mon, Jun 15, 2026
		summerMon := time.Date(2026, time.June, 15, 0, 0, 0, 0, etLocation)

		// Summer Peak: 3:00 PM ($0.335 + $0.03725 = $0.37225)
		p, err := u.priceForTime(summerMon.Add(15 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.37225, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "On-Peak", p.PeriodName)
		}

		// Summer Off-Peak: 10:00 AM ($0.0445 + $0.03725 = $0.08175)
		p, err = u.priceForTime(summerMon.Add(10 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.08175, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", p.PeriodName)
		}

		// Weekend: Sat, Jun 20, 2026 at 3:00 PM ($0.08175)
		p, err = u.priceForTime(time.Date(2026, time.June, 20, 15, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.08175, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", p.PeriodName)
		}

		// Holiday: July 4, 2026 at 3:00 PM ($0.08175)
		p, err = u.priceForTime(time.Date(2026, time.July, 4, 15, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.08175, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", p.PeriodName)
		}

		// May & September Weekdays at 3:00 PM: Off-Peak with Summer WPCA ($0.08175)
		p, err = u.priceForTime(time.Date(2026, time.May, 18, 15, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.08175, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", p.PeriodName)
		}
		p, err = u.priceForTime(time.Date(2026, time.September, 14, 15, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.08175, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", p.PeriodName)
		}

		// Winter (Jan-Apr & Oct-Dec): Off-Peak with Winter WPCA ($0.0445 + $0.0320 = $0.0765)
		p, err = u.priceForTime(time.Date(2026, time.March, 10, 15, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.0765, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", p.PeriodName)
		}
		p, err = u.priceForTime(time.Date(2026, time.November, 10, 15, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.0765, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", p.PeriodName)
		}
	})

	t.Run("Schedule CPPR-14 Rate with Seasonal WPCA", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "sawnee",
			UtilityRate:     "sawnee_cpp",
		})
		require.NoError(t, err)

		summerMon := time.Date(2026, time.June, 15, 0, 0, 0, 0, etLocation)

		// Summer Peak: 3:00 PM ($0.286 + $0.03725 = $0.32325)
		p, err := u.priceForTime(summerMon.Add(15 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.32325, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "On-Peak", p.PeriodName)
		}

		// Summer Off-Peak: 10:00 AM ($0.0425 + $0.03725 = $0.07975)
		p, err = u.priceForTime(summerMon.Add(10 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.07975, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", p.PeriodName)
		}

		// May Weekday at 3:00 PM: Summer Off-Peak ($0.07975)
		p, err = u.priceForTime(time.Date(2026, time.May, 18, 15, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.07975, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", p.PeriodName)
		}

		// Holiday July 4, 2026 at 3:00 PM: Summer Off-Peak ($0.07975)
		p, err = u.priceForTime(time.Date(2026, time.July, 4, 15, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.07975, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", p.PeriodName)
		}

		// Winter Off-Peak: Oct 15, 2026 at 3:00 PM ($0.0425 + $0.0320 = $0.0745)
		p, err = u.priceForTime(time.Date(2026, time.October, 15, 15, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.0745, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", p.PeriodName)
		}
	})

	t.Run("Schedule PEV-11 Level 2 Default and Level 1 Charger Windows", func(t *testing.T) {
		// Default (empty RateClass -> level_2: 08:00 - 23:00 Weekday On-Peak year-round, no holiday exclusions)
		uLevel2 := &genericTOU{}
		require.NoError(t, uLevel2.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "sawnee",
			UtilityRate:     "sawnee_pev",
		}))

		// Winter Weekday (Thu, Jan 1, 2026 - New Year's Day is NOT excluded on PEV-11)
		pWinter7am, err := uLevel2.priceForTime(time.Date(2026, time.January, 1, 7, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.0765, pWinter7am.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", pWinter7am.PeriodName)
		}
		pWinter8am, err := uLevel2.priceForTime(time.Date(2026, time.January, 1, 8, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.3120, pWinter8am.DollarsPerKWH, 1e-6)
			assert.Equal(t, "On-Peak", pWinter8am.PeriodName)
		}
		pWinter9pm, err := uLevel2.priceForTime(time.Date(2026, time.January, 1, 21, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.3120, pWinter9pm.DollarsPerKWH, 1e-6)
			assert.Equal(t, "On-Peak", pWinter9pm.PeriodName)
		}
		pWinter11pm, err := uLevel2.priceForTime(time.Date(2026, time.January, 1, 23, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.0765, pWinter11pm.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", pWinter11pm.PeriodName)
		}

		// Summer Weekday Holiday (Mon, Sep 7, 2026 - Labor Day is NOT excluded on PEV-11)
		pSummerPeak, err := uLevel2.priceForTime(time.Date(2026, time.September, 7, 21, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.31725, pSummerPeak.DollarsPerKWH, 1e-6)
			assert.Equal(t, "On-Peak", pSummerPeak.PeriodName)
		}
		pSummerOffPeak, err := uLevel2.priceForTime(time.Date(2026, time.September, 7, 23, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.08175, pSummerOffPeak.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", pSummerOffPeak.PeriodName)
		}

		// Summer Weekend (Sat, Jun 20, 2026 at 2:00 PM -> Off-Peak all day)
		pWeekend, err := uLevel2.priceForTime(time.Date(2026, time.June, 20, 14, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.08175, pWeekend.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", pWeekend.PeriodName)
		}

		// Level 1 charger (08:00 - 20:00 Weekday On-Peak)
		uLevel1 := &genericTOU{}
		require.NoError(t, uLevel1.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "sawnee",
			UtilityRate:     "sawnee_pev",
			UtilityRateOptions: types.UtilityRateOptions{
				RateClass: "level_1",
			},
		}))

		pL1At7pm, err := uLevel1.priceForTime(time.Date(2026, time.June, 15, 19, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.31725, pL1At7pm.DollarsPerKWH, 1e-6)
			assert.Equal(t, "On-Peak", pL1At7pm.PeriodName)
		}
		pL1At8pm, err := uLevel1.priceForTime(time.Date(2026, time.June, 15, 20, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.08175, pL1At8pm.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", pL1At8pm.PeriodName)
		}
	})

	t.Run("NEM-17 to NEM-18 Transition and 1:1 Monthly Netting", func(t *testing.T) {
		// Instantaneous Netting (default): $0.0348/kWh through 2026-04-30, $0.0379/kWh from 2026-05-01
		uInst := &genericTOU{}
		instSettings := types.Settings{
			UtilityProvider: "sawnee",
			UtilityRate:     "sawnee_tu",
		}
		require.NoError(t, uInst.ApplySettings(context.Background(), instSettings))

		pApr30, err := uInst.priceForTime(time.Date(2026, time.April, 30, 23, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.True(t, pApr30.SeparateGenerationCredit)
			assert.InDelta(t, 0.0348, pApr30.GenerationCreditDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0348, pApr30.ExportRateDollars(instSettings, nil), 1e-6)
		}

		pMay1, err := uInst.priceForTime(time.Date(2026, time.May, 1, 0, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.True(t, pMay1.SeparateGenerationCredit)
			assert.InDelta(t, 0.0379, pMay1.GenerationCreditDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0379, pMay1.ExportRateDollars(instSettings, nil), 1e-6)
		}

		// Pre-2024-01-02 Monthly Netting ("net"): omits SeparateGenerationCredit and credits retail Base + WPCA 1:1
		uNet := &genericTOU{}
		netSettings := types.Settings{
			UtilityProvider: "sawnee",
			UtilityRate:     "sawnee_h",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "net",
			},
		}
		require.NoError(t, uNet.ApplySettings(context.Background(), netSettings))

		pNetWinter, err := uNet.priceForTime(time.Date(2026, time.March, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.False(t, pNetWinter.SeparateGenerationCredit)
			assert.Zero(t, pNetWinter.GenerationCreditDollarsPerKWH)
			assert.InDelta(t, 0.1087, pNetWinter.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.1087, pNetWinter.ExportRateDollars(netSettings, nil), 1e-6)
		}

		pNetSummer, err := uNet.priceForTime(time.Date(2026, time.July, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.False(t, pNetSummer.SeparateGenerationCredit)
			assert.Zero(t, pNetSummer.GenerationCreditDollarsPerKWH)
			assert.InDelta(t, 0.11395, pNetSummer.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.11395, pNetSummer.ExportRateDollars(netSettings, nil), 1e-6)
		}
	})

	t.Run("Provider Catalog Options", func(t *testing.T) {
		info := sawneeUtilityInfo()
		if assert.Len(t, info.Rates, 4) {
			for _, rate := range info.Rates {
				hasNetMetering := false
				hasRateClass := false
				for _, opt := range rate.Options {
					if opt.Field == "netMeteringScheme" {
						hasNetMetering = true
						assert.Equal(t, "instantaneous", opt.Default)
					}
					if opt.Field == "rateClass" {
						hasRateClass = true
						assert.Equal(t, "level_2", opt.Default)
					}
				}
				assert.True(t, hasNetMetering, "expected netMeteringScheme on %s", rate.ID)
				assert.Equal(t, rate.ID == "sawnee_pev", hasRateClass, "unexpected rateClass presence on %s", rate.ID)
			}
		}
	})

	t.Run("2027 Forward Continuity", func(t *testing.T) {
		for rateID, wantSummerPeak := range map[string]float64{
			"sawnee_h":   0.11395,
			"sawnee_tu":  0.37225,
			"sawnee_cpp": 0.32325,
			"sawnee_pev": 0.31725,
		} {
			u := &genericTOU{}
			require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
				UtilityProvider: "sawnee",
				UtilityRate:     rateID,
			}))
			p, err := u.priceForTime(time.Date(2027, time.June, 14, 15, 0, 0, 0, etLocation))
			if assert.NoError(t, err) {
				assert.InDelta(t, wantSummerPeak, p.DollarsPerKWH, 1e-6, "rate %s summer peak", rateID)
				assert.True(t, p.SeparateGenerationCredit, "rate %s separate export", rateID)
				assert.InDelta(t, 0.0379, p.GenerationCreditDollarsPerKWH, 1e-6, "rate %s export credit", rateID)
			}
			pDec, err := u.priceForTime(time.Date(2027, time.December, 31, 23, 0, 0, 0, etLocation))
			require.NoError(t, err, "rate %s year-end 2027", rateID)
			assert.Greater(t, pDec.DollarsPerKWH, 0.0)
		}
	})
}
