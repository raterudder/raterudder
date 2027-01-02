package utility

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPacificPowerRates(t *testing.T) {
	t.Run("Oregon Schedule 4 flat rate with Schedule 135 net metering", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pacific_power",
			UtilityRate:     "pacific_power_or_4",
		})
		require.NoError(t, err)

		p2026, err := u.priceForTime(time.Date(2026, time.July, 15, 18, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.14240, p2026.DollarsPerKWH, 1e-6)
		assert.False(t, p2026.SeparateGenerationCredit)

		p2027, err := u.priceForTime(time.Date(2027, time.January, 20, 9, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.14240, p2027.DollarsPerKWH, 1e-6)
		assert.False(t, p2027.SeparateGenerationCredit)

		periods, err := u.GetPeriods(context.Background())
		require.NoError(t, err)
		assert.Empty(t, periods)
	})

	t.Run("Oregon Schedule 4 plus Schedule 201 TOU across weekdays, weekends, and holidays", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pacific_power",
			UtilityRate:     "pacific_power_or_4_tou",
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

		// Weekday boundary checks: 16:00 Off-Peak, 17:00-20:00 On-Peak, 21:00 Off-Peak
		pWeekdayBefore, err := u.priceForTime(time.Date(2026, time.August, 12, 16, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.10393, pWeekdayBefore.DollarsPerKWH, 1e-6)
		assert.False(t, pWeekdayBefore.SeparateGenerationCredit)

		pWeekdayPeak, err := u.priceForTime(time.Date(2026, time.August, 12, 17, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.28724, pWeekdayPeak.DollarsPerKWH, 1e-6)

		pWeekdayAfter, err := u.priceForTime(time.Date(2026, time.August, 12, 21, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.10393, pWeekdayAfter.DollarsPerKWH, 1e-6)

		// Weekend (Saturday) and Holiday (Christmas Day, New Year's Day) still apply daily 17:00-21:00 On-Peak
		pWeekendPeak, err := u.priceForTime(time.Date(2026, time.August, 15, 19, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.28724, pWeekendPeak.DollarsPerKWH, 1e-6)

		pChristmasPeak, err := u.priceForTime(time.Date(2026, time.December, 25, 18, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.28724, pChristmasPeak.DollarsPerKWH, 1e-6)

		pNewYears2027Peak, err := u.priceForTime(time.Date(2027, time.January, 1, 20, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.28724, pNewYears2027Peak.DollarsPerKWH, 1e-6)
	})

	t.Run("Washington Schedule 16 flat rate with Schedule 135 net metering", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pacific_power",
			UtilityRate:     "pacific_power_wa_16",
		})
		require.NoError(t, err)

		p2026, err := u.priceForTime(time.Date(2026, time.May, 10, 14, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12114, p2026.DollarsPerKWH, 1e-6)
		assert.False(t, p2026.SeparateGenerationCredit)

		p2027, err := u.priceForTime(time.Date(2027, time.November, 15, 19, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12114, p2027.DollarsPerKWH, 1e-6)
		assert.False(t, p2027.SeparateGenerationCredit)

		periods, err := u.GetPeriods(context.Background())
		require.NoError(t, err)
		assert.Empty(t, periods)
	})

	t.Run("Washington Schedule 19 TOU across summer and winter windows, weekends, and holidays", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pacific_power",
			UtilityRate:     "pacific_power_wa_19_tou",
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

		// Summer (Jun-Sep): On-Peak 14:00-22:00 daily; morning 07:00 is Off-Peak
		pSummerMorningOff, err := u.priceForTime(time.Date(2026, time.July, 4, 7, 0, 0, 0, ptLocation)) // July 4 Saturday
		require.NoError(t, err)
		assert.InDelta(t, 0.09869, pSummerMorningOff.DollarsPerKWH, 1e-6)
		assert.False(t, pSummerMorningOff.SeparateGenerationCredit)

		pSummerBeforePeak, err := u.priceForTime(time.Date(2026, time.July, 4, 13, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.09869, pSummerBeforePeak.DollarsPerKWH, 1e-6)

		pSummerPeakStart, err := u.priceForTime(time.Date(2026, time.July, 4, 14, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.15174, pSummerPeakStart.DollarsPerKWH, 1e-6)

		pSummerPeakEnd, err := u.priceForTime(time.Date(2026, time.September, 7, 21, 0, 0, 0, ptLocation)) // Labor Day
		require.NoError(t, err)
		assert.InDelta(t, 0.15174, pSummerPeakEnd.DollarsPerKWH, 1e-6)

		pSummerAfterPeak, err := u.priceForTime(time.Date(2026, time.September, 7, 22, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.09869, pSummerAfterPeak.DollarsPerKWH, 1e-6)

		// Winter (Oct-May): On-Peak 06:00-08:00 and 16:00-22:00 daily
		pWinterMorningPeak, err := u.priceForTime(time.Date(2026, time.November, 26, 6, 0, 0, 0, ptLocation)) // Thanksgiving
		require.NoError(t, err)
		assert.InDelta(t, 0.15174, pWinterMorningPeak.DollarsPerKWH, 1e-6)

		pWinterMiddayOff, err := u.priceForTime(time.Date(2026, time.November, 26, 8, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.09869, pWinterMiddayOff.DollarsPerKWH, 1e-6)

		pWinterAfternoonOff, err := u.priceForTime(time.Date(2027, time.February, 14, 15, 0, 0, 0, ptLocation)) // Sunday
		require.NoError(t, err)
		assert.InDelta(t, 0.09869, pWinterAfternoonOff.DollarsPerKWH, 1e-6)

		pWinterEveningPeak, err := u.priceForTime(time.Date(2027, time.February, 14, 16, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.15174, pWinterEveningPeak.DollarsPerKWH, 1e-6)

		pWinterLateOff, err := u.priceForTime(time.Date(2027, time.February, 14, 22, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.09869, pWinterLateOff.DollarsPerKWH, 1e-6)
	})

	t.Run("California Schedule D before and after 2027-01-12 S-98 sunset with NB-136 and legacy NEM-35", func(t *testing.T) {
		// Empty NetMeteringScheme defaults to nb_136
		uDefault := &genericTOU{}
		err := uDefault.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pacific_power",
			UtilityRate:     "pacific_power_ca_d",
		})
		require.NoError(t, err)

		// 2026 & 2027-01-11 23:00 (pre-sunset): $0.20216/kWh import, NB-136 export $0.09492 On-Peak / $0.07007 Off-Peak
		p2026PeakExport, err := uDefault.priceForTime(time.Date(2026, time.October, 10, 18, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.20216, p2026PeakExport.DollarsPerKWH, 1e-6)
		if assert.True(t, p2026PeakExport.SeparateGenerationCredit) {
			assert.InDelta(t, 0.09492, p2026PeakExport.GenerationCreditDollarsPerKWH, 1e-6)
		}

		pPreSunsetLastHour, err := uDefault.priceForTime(time.Date(2027, time.January, 11, 23, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.20216, pPreSunsetLastHour.DollarsPerKWH, 1e-6)
		if assert.True(t, pPreSunsetLastHour.SeparateGenerationCredit) {
			assert.InDelta(t, 0.07007, pPreSunsetLastHour.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// 2027-01-12 00:00 (post-sunset): $0.19192/kWh import, NB-136 export unchanged
		pPostSunsetFirstHour, err := uDefault.priceForTime(time.Date(2027, time.January, 12, 0, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.19192, pPostSunsetFirstHour.DollarsPerKWH, 1e-6)
		if assert.True(t, pPostSunsetFirstHour.SeparateGenerationCredit) {
			assert.InDelta(t, 0.07007, pPostSunsetFirstHour.GenerationCreditDollarsPerKWH, 1e-6)
		}

		pPostSunsetPeakExport, err := uDefault.priceForTime(time.Date(2027, time.January, 12, 17, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.19192, pPostSunsetPeakExport.DollarsPerKWH, 1e-6)
		if assert.True(t, pPostSunsetPeakExport.SeparateGenerationCredit) {
			assert.InDelta(t, 0.09492, pPostSunsetPeakExport.GenerationCreditDollarsPerKWH, 1e-6)
		}

		periods, err := uDefault.GetPeriods(context.Background())
		require.NoError(t, err)
		assert.Empty(t, periods)

		// Explicit "nb_136" matches default
		uNB136 := &genericTOU{}
		err = uNB136.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pacific_power",
			UtilityRate:     "pacific_power_ca_d",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "nb_136",
			},
		})
		require.NoError(t, err)
		pExplicitNB136, err := uNB136.priceForTime(time.Date(2027, time.January, 12, 20, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.19192, pExplicitNB136.DollarsPerKWH, 1e-6)
		if assert.True(t, pExplicitNB136.SeparateGenerationCredit) {
			assert.InDelta(t, 0.09492, pExplicitNB136.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Legacy NEM-35 ("net"): 1:1 net metering
		uNet := &genericTOU{}
		err = uNet.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pacific_power",
			UtilityRate:     "pacific_power_ca_d",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "net",
			},
		})
		require.NoError(t, err)
		pNetPre, err := uNet.priceForTime(time.Date(2027, time.January, 11, 18, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.20216, pNetPre.DollarsPerKWH, 1e-6)
		assert.False(t, pNetPre.SeparateGenerationCredit)

		pNetPost, err := uNet.priceForTime(time.Date(2027, time.January, 12, 18, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.19192, pNetPost.DollarsPerKWH, 1e-6)
		assert.False(t, pNetPost.SeparateGenerationCredit)
	})

	t.Run("California Schedule DT TOU before and after 2027-01-12 S-98 sunset with NB-136 and legacy NEM-35", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pacific_power",
			UtilityRate:     "pacific_power_ca_dt",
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

		// Pre-sunset (2026 & 2027-01-11): $0.27116 On-Peak (17:00-21:00 daily), $0.18469 Off-Peak
		pPrePeakWeekend, err := u.priceForTime(time.Date(2027, time.January, 10, 17, 0, 0, 0, ptLocation)) // Sunday
		require.NoError(t, err)
		assert.InDelta(t, 0.27116, pPrePeakWeekend.DollarsPerKWH, 1e-6)
		if assert.True(t, pPrePeakWeekend.SeparateGenerationCredit) {
			assert.InDelta(t, 0.09492, pPrePeakWeekend.GenerationCreditDollarsPerKWH, 1e-6)
		}

		pPreOffLastHour, err := u.priceForTime(time.Date(2027, time.January, 11, 23, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.18469, pPreOffLastHour.DollarsPerKWH, 1e-6)
		if assert.True(t, pPreOffLastHour.SeparateGenerationCredit) {
			assert.InDelta(t, 0.07007, pPreOffLastHour.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Post-sunset (eff. 2027-01-12): $0.26092 On-Peak, $0.17445 Off-Peak
		pPostOffFirstHour, err := u.priceForTime(time.Date(2027, time.January, 12, 0, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.17445, pPostOffFirstHour.DollarsPerKWH, 1e-6)
		if assert.True(t, pPostOffFirstHour.SeparateGenerationCredit) {
			assert.InDelta(t, 0.07007, pPostOffFirstHour.GenerationCreditDollarsPerKWH, 1e-6)
		}

		pPostPeak, err := u.priceForTime(time.Date(2027, time.January, 12, 20, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.26092, pPostPeak.DollarsPerKWH, 1e-6)
		if assert.True(t, pPostPeak.SeparateGenerationCredit) {
			assert.InDelta(t, 0.09492, pPostPeak.GenerationCreditDollarsPerKWH, 1e-6)
		}

		pPostOffAfterPeak, err := u.priceForTime(time.Date(2027, time.January, 12, 21, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.17445, pPostOffAfterPeak.DollarsPerKWH, 1e-6)
		if assert.True(t, pPostOffAfterPeak.SeparateGenerationCredit) {
			assert.InDelta(t, 0.07007, pPostOffAfterPeak.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Legacy NEM-35 ("net"): 1:1 net metering
		uNet := &genericTOU{}
		err = uNet.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pacific_power",
			UtilityRate:     "pacific_power_ca_dt",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "net",
			},
		})
		require.NoError(t, err)
		pNetPeak, err := uNet.priceForTime(time.Date(2027, time.January, 12, 18, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.26092, pNetPeak.DollarsPerKWH, 1e-6)
		assert.False(t, pNetPeak.SeparateGenerationCredit)
	})

	t.Run("Continuous hourly GetConfirmedPrices coverage across seasonal, year-end, and mid-month transitions", func(t *testing.T) {
		ctx := context.Background()
		info := pacificPowerUtilityInfo()
		require.Len(t, info.Rates, 6)

		transitionWindows := []struct {
			start time.Time
			end   time.Time
		}{
			{
				start: time.Date(2026, time.May, 30, 0, 0, 0, 0, ptLocation),
				end:   time.Date(2026, time.June, 3, 0, 0, 0, 0, ptLocation),
			},
			{
				start: time.Date(2026, time.September, 29, 0, 0, 0, 0, ptLocation),
				end:   time.Date(2026, time.October, 3, 0, 0, 0, 0, ptLocation),
			},
			{
				start: time.Date(2026, time.December, 30, 0, 0, 0, 0, ptLocation),
				end:   time.Date(2027, time.January, 3, 0, 0, 0, 0, ptLocation),
			},
			{
				start: time.Date(2027, time.January, 10, 0, 0, 0, 0, ptLocation),
				end:   time.Date(2027, time.January, 14, 0, 0, 0, 0, ptLocation),
			},
			{
				start: time.Date(2027, time.May, 30, 0, 0, 0, 0, ptLocation),
				end:   time.Date(2027, time.June, 3, 0, 0, 0, 0, ptLocation),
			},
		}

		for _, rate := range info.Rates {
			schemes := []string{""}
			if len(rate.Options) > 0 {
				schemes = nil
				for _, choice := range rate.Options[0].Choices {
					schemes = append(schemes, choice.Value)
				}
			}

			for _, scheme := range schemes {
				u := &genericTOU{}
				err := u.ApplySettings(ctx, types.Settings{
					UtilityProvider: "pacific_power",
					UtilityRate:     rate.ID,
					UtilityRateOptions: types.UtilityRateOptions{
						NetMeteringScheme: scheme,
					},
				})
				require.NoError(t, err)

				for _, w := range transitionWindows {
					prices, err := u.GetConfirmedPrices(ctx, w.start, w.end)
					require.NoError(t, err)
					if assert.NotEmpty(t, prices) {
						assert.Equal(t, w.start, prices[0].TSStart)
						assert.Equal(t, w.end, prices[len(prices)-1].TSEnd)
						for i := 1; i < len(prices); i++ {
							assert.Equal(t, prices[i-1].TSEnd, prices[i].TSStart)
							assert.Greater(t, prices[i].DollarsPerKWH, 0.0)
						}
					}
				}
			}
		}
	})
}
