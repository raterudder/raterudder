package utility

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestXcelNSPHolidays(t *testing.T) {
	t.Run("Check NSP holidays 2026", func(t *testing.T) {
		holidays := getXcelNSPHolidays(2026)
		assert.Contains(t, holidays, "2026-01-01") // New Year's Day
		assert.Contains(t, holidays, "2026-04-03") // Good Friday
		assert.Contains(t, holidays, "2026-05-25") // Memorial Day
		assert.Contains(t, holidays, "2026-07-03") // Independence Day (shifts to Friday)
		assert.Contains(t, holidays, "2026-09-07") // Labor Day
		assert.Contains(t, holidays, "2026-11-26") // Thanksgiving
		assert.Contains(t, holidays, "2026-12-25") // Christmas Day
	})
}

func TestXcelWIHolidays(t *testing.T) {
	t.Run("Check Wisconsin holidays 2026", func(t *testing.T) {
		holidays := getXcelWIHolidays(2026)
		assert.Contains(t, holidays, "2026-11-27") // Friday after Thanksgiving
		assert.Contains(t, holidays, "2026-12-24") // Christmas Eve
		assert.Contains(t, holidays, "2026-12-31") // New Year's Eve
	})
}

func TestXcelCOHolidays(t *testing.T) {
	t.Run("Check Colorado holidays 2026", func(t *testing.T) {
		holidays := getXcelCOHolidays(2026)
		assert.Contains(t, holidays, "2026-01-19") // MLK Day
		assert.Contains(t, holidays, "2026-02-16") // Presidents' Day
		assert.Contains(t, holidays, "2026-06-19") // Juneteenth
		assert.Contains(t, holidays, "2026-10-12") // Columbus Day
		assert.Contains(t, holidays, "2026-11-11") // Veterans Day
	})
}

func TestXcelMichiganPeakHours(t *testing.T) {
	t.Run("Michigan Option 1", func(t *testing.T) {
		opt := getXcelMIPeakHours("1")
		assert.Equal(t, 9, opt.HourStart)
		assert.Equal(t, 21, opt.HourEnd)
	})
	t.Run("Michigan Option 2", func(t *testing.T) {
		opt := getXcelMIPeakHours("2")
		assert.Equal(t, 8, opt.HourStart)
		assert.Equal(t, 20, opt.HourEnd)
	})
}

func TestXcelPricing(t *testing.T) {
	t.Run("Colorado TOU pricing across 2026 effective windows and 2027", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_co_tou",
		})
		require.NoError(t, err)

		// Pre-July 2026 summer: 17:00-21:00 MT weekday on-peak ($0.16430), 16:00 off-peak ($0.08218)
		pJunOff, err := u.priceForTime(time.Date(2026, time.June, 15, 16, 0, 0, 0, mtLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.08218, pJunOff.DollarsPerKWH, 1e-6)

		pJunPeak, err := u.priceForTime(time.Date(2026, time.June, 15, 18, 0, 0, 0, mtLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.16430, pJunPeak.DollarsPerKWH, 1e-6)

		// Effective 2026-07-01 summer: 16:00 is off-peak ($0.13408), 18:00 is on-peak ($0.36254)
		pJulOff, err := u.priceForTime(time.Date(2026, time.July, 15, 16, 0, 0, 0, mtLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.13408, pJulOff.DollarsPerKWH, 1e-6)

		pJulPeak, err := u.priceForTime(time.Date(2026, time.July, 15, 18, 0, 0, 0, mtLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.36254, pJulPeak.DollarsPerKWH, 1e-6)

		// Effective 2026-10-01 through 2026-10-18 winter: $0.31431 on-peak, $0.12590 off-peak
		pOct1Peak, err := u.priceForTime(time.Date(2026, time.October, 15, 18, 0, 0, 0, mtLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.31431, pOct1Peak.DollarsPerKWH, 1e-6)

		pOct1Off, err := u.priceForTime(time.Date(2026, time.October, 15, 14, 0, 0, 0, mtLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12590, pOct1Off.DollarsPerKWH, 1e-6)

		// Effective 2026-10-19 winter and 2027 summer/winter
		pOct19Peak, err := u.priceForTime(time.Date(2026, time.October, 20, 18, 0, 0, 0, mtLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.31559, pOct19Peak.DollarsPerKWH, 1e-6)

		pOct19Off, err := u.priceForTime(time.Date(2026, time.October, 20, 14, 0, 0, 0, mtLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12718, pOct19Off.DollarsPerKWH, 1e-6)

		p2027SummerPeak, err := u.priceForTime(time.Date(2027, time.July, 15, 18, 0, 0, 0, mtLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.36441, p2027SummerPeak.DollarsPerKWH, 1e-6)

		p2027SummerOff, err := u.priceForTime(time.Date(2027, time.July, 15, 14, 0, 0, 0, mtLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.14501, p2027SummerOff.DollarsPerKWH, 1e-6)
	})

	t.Run("Minnesota Standard and Heating with interim surcharge, stepped riders, and monthly fuel", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mn_standard",
		})
		require.NoError(t, err)

		// January 2026 (pre-April baseline): $0.11364 * 1.0714 + $0.01568
		pJan, err := u.priceForTime(time.Date(2026, time.January, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.11364*1.0714+0.01568, pJan.DollarsPerKWH, 1e-6)

		// April 2026 (+$0.006415 TCR + $0.001371 RDF = +$0.007786/kWh)
		pApr, err := u.priceForTime(time.Date(2026, time.April, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.11364*1.0714+0.02499+0.007786, pApr.DollarsPerKWH, 1e-6)

		// May 2026 (+2.463% RES -> 1.09603 multiplier, +$0.007786/kWh riders)
		pMay, err := u.priceForTime(time.Date(2026, time.May, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.11364*1.09603+0.02695+0.007786, pMay.DollarsPerKWH, 1e-6)

		// June 2026 (+$0.000410 STUR -> +$0.008196/kWh riders)
		pJun, err := u.priceForTime(time.Date(2026, time.June, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.13069*1.09603+0.02973+0.008196, pJun.DollarsPerKWH, 1e-6)

		// July 2026: $0.13069 * 1.09603 + $0.02927 + $0.008196
		pJul, err := u.priceForTime(time.Date(2026, time.July, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.13069*1.09603+0.02927+0.008196, pJul.DollarsPerKWH, 1e-6)

		// August 2026 (+$0.001397 CIP -> +$0.009593/kWh riders)
		pAug, err := u.priceForTime(time.Date(2026, time.August, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.13069*1.09603+0.02780+0.009593, pAug.DollarsPerKWH, 1e-6)

		// October 2026 negative fuel factor (-$0.00179/kWh) + $0.009593/kWh riders
		pOct, err := u.priceForTime(time.Date(2026, time.October, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.11364*1.09603-0.00179+0.009593, pOct.DollarsPerKWH, 1e-6)

		// November 2026 ($0.01926/kWh), December 2026 ($0.02162/kWh), and February 2027 ($0.03094/kWh)
		pNov, err := u.priceForTime(time.Date(2026, time.November, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.11364*1.09603+0.01926+0.009593, pNov.DollarsPerKWH, 1e-6)

		pDec, err := u.priceForTime(time.Date(2026, time.December, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.11364*1.09603+0.02162+0.009593, pDec.DollarsPerKWH, 1e-6)

		p2027, err := u.priceForTime(time.Date(2027, time.February, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.11364*1.09603+0.03094+0.009593, p2027.DollarsPerKWH, 1e-6)

		uHeat := &genericTOU{}
		err = uHeat.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mn_tou_heating",
		})
		require.NoError(t, err)

		pHeatPeak, err := uHeat.priceForTime(time.Date(2027, time.January, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.13577*1.09603+0.03002+0.009593, pHeatPeak.DollarsPerKWH, 1e-6)

		pHeatOff, err := uHeat.priceForTime(time.Date(2027, time.January, 15, 22, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.05171*1.09603+0.03002+0.009593, pHeatOff.DollarsPerKWH, 1e-6)
	})

	t.Run("North Dakota Standard and TOU pre-Oct 2026, Oct-Dec fuel, and riders", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_nd_tou_heating",
		})
		require.NoError(t, err)

		// Pre-2026-10-01 periods preserved unchanged
		pSummerOff, err := u.priceForTime(time.Date(2026, time.July, 15, 22, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.04365, pSummerOff.DollarsPerKWH, 1e-6)

		pSummerPeak, err := u.priceForTime(time.Date(2026, time.July, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.18180, pSummerPeak.DollarsPerKWH, 1e-6)

		// October 2026: base + $0.02341 fuel + $0.004962 riders
		pOctPeak, err := u.priceForTime(time.Date(2026, time.October, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12418+0.02341+0.004962, pOctPeak.DollarsPerKWH, 1e-6)

		// December 2026 through 2027: base + $0.02092 fuel + $0.004962 riders
		p2027WinterPeak, err := u.priceForTime(time.Date(2027, time.January, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12418+0.02092+0.004962, p2027WinterPeak.DollarsPerKWH, 1e-6)

		uStd := &genericTOU{}
		require.NoError(t, uStd.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_nd_standard",
		}))

		pStdMar, err := uStd.priceForTime(time.Date(2026, time.March, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.07937, pStdMar.DollarsPerKWH, 1e-6)

		pStdOct, err := uStd.priceForTime(time.Date(2026, time.October, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.07937+0.02341+0.004962, pStdOct.DollarsPerKWH, 1e-6)

		pStdNov, err := uStd.priceForTime(time.Date(2026, time.November, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.07937+0.03332+0.004962, pStdNov.DollarsPerKWH, 1e-6)

		pStdDec, err := uStd.priceForTime(time.Date(2026, time.December, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.07937+0.02092+0.004962, pStdDec.DollarsPerKWH, 1e-6)
	})

	t.Run("South Dakota Standard and TOD pre-July, post-July EL25-024, Oct-Dec fuel, and 2027 EL26-025/EL26-022 riders", func(t *testing.T) {
		ctx := context.Background()
		const (
			sdOct2026Adder = 0.01449 - 0.005125 // +$0.009365/kWh
			sdNov2026Adder = 0.02026 - 0.005125 // +$0.015135/kWh
			sdDec2026Adder = 0.02220 - 0.005125 // +$0.017075/kWh
			sd2027Adder    = 0.02220 - 0.004384 // +$0.017816/kWh
		)

		u := &genericTOU{}
		err := u.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_sd_standard",
		})
		require.NoError(t, err)

		pPreJulWinter, err := u.priceForTime(time.Date(2026, time.February, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.09585, pPreJulWinter.DollarsPerKWH, 1e-6)

		pPreJulSummer, err := u.priceForTime(time.Date(2026, time.June, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.11153, pPreJulSummer.DollarsPerKWH, 1e-6)

		pPostJulSummer, err := u.priceForTime(time.Date(2026, time.July, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.13655, pPostJulSummer.DollarsPerKWH, 1e-6)

		// October 2026: $0.12096 + $0.01449 fuel - $0.005125 net riders
		pOctWinter, err := u.priceForTime(time.Date(2026, time.October, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12096+sdOct2026Adder, pOctWinter.DollarsPerKWH, 1e-6)

		// November 2026: $0.12096 + $0.02026 fuel - $0.005125 net riders
		pNovWinter, err := u.priceForTime(time.Date(2026, time.November, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12096+sdNov2026Adder, pNovWinter.DollarsPerKWH, 1e-6)

		// December 2026: $0.12096 + $0.02220 fuel - $0.005125 net riders
		pDecWinter, err := u.priceForTime(time.Date(2026, time.December, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12096+sdDec2026Adder, pDecWinter.DollarsPerKWH, 1e-6)

		// 2027: carried $0.02220 fuel - $0.004384 net riders (+$0.017816/kWh)
		p2027Winter, err := u.priceForTime(time.Date(2027, time.January, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.138776, p2027Winter.DollarsPerKWH, 1e-6)

		p2027Summer, err := u.priceForTime(time.Date(2027, time.July, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.154366, p2027Summer.DollarsPerKWH, 1e-6)

		// Continuous hourly rollover across 2026-11-30 -> 2026-12-01 (fuel transition)
		novDecPrices, err := u.GetConfirmedPrices(
			ctx,
			time.Date(2026, time.November, 30, 0, 0, 0, 0, ctLocation),
			time.Date(2026, time.December, 2, 0, 0, 0, 0, ctLocation),
		)
		require.NoError(t, err)
		if assert.Len(t, novDecPrices, 48) {
			assert.InDelta(t, 0.12096+sdNov2026Adder, novDecPrices[23].DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.12096+sdDec2026Adder, novDecPrices[24].DollarsPerKWH, 1e-6)
		}

		// Continuous hourly rollover across 2026-12-31 -> 2027-01-01 (2027 rider transition)
		decJanPrices, err := u.GetConfirmedPrices(
			ctx,
			time.Date(2026, time.December, 31, 0, 0, 0, 0, ctLocation),
			time.Date(2027, time.January, 2, 0, 0, 0, 0, ctLocation),
		)
		require.NoError(t, err)
		if assert.Len(t, decJanPrices, 48) {
			assert.InDelta(t, 0.12096+sdDec2026Adder, decJanPrices[23].DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.138776, decJanPrices[24].DollarsPerKWH, 1e-6)
		}

		uTOU := &genericTOU{}
		err = uTOU.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_sd_tou",
		})
		require.NoError(t, err)

		pTOUPreJul, err := uTOU.priceForTime(time.Date(2026, time.June, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.21806, pTOUPreJul.DollarsPerKWH, 1e-6)

		pTOUPostJulPeak, err := uTOU.priceForTime(time.Date(2026, time.July, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.24724, pTOUPostJulPeak.DollarsPerKWH, 1e-6)

		pTOUPostJulOff, err := uTOU.priceForTime(time.Date(2026, time.July, 15, 22, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.06210, pTOUPostJulOff.DollarsPerKWH, 1e-6)

		pTOUNovPeak, err := uTOU.priceForTime(time.Date(2026, time.November, 16, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.20738+sdNov2026Adder, pTOUNovPeak.DollarsPerKWH, 1e-6)

		pTOUDecPeak, err := uTOU.priceForTime(time.Date(2026, time.December, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.20738+sdDec2026Adder, pTOUDecPeak.DollarsPerKWH, 1e-6)

		pTOU2027WinterPeak, err := uTOU.priceForTime(time.Date(2027, time.January, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.225196, pTOU2027WinterPeak.DollarsPerKWH, 1e-6)

		pTOU2027SummerPeak, err := uTOU.priceForTime(time.Date(2027, time.July, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.265056, pTOU2027SummerPeak.DollarsPerKWH, 1e-6)

		pTOU2027WinterOff, err := uTOU.priceForTime(time.Date(2027, time.January, 15, 22, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.079916, pTOU2027WinterOff.DollarsPerKWH, 1e-6)

		pTOU2027SummerOff, err := uTOU.priceForTime(time.Date(2027, time.July, 15, 22, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.079916, pTOU2027SummerOff.DollarsPerKWH, 1e-6)

		// Continuous hourly rollover for TOU across 2026-12-31 -> 2027-01-01
		touDecJanPrices, err := uTOU.GetConfirmedPrices(
			ctx,
			time.Date(2026, time.December, 31, 0, 0, 0, 0, ctLocation),
			time.Date(2027, time.January, 2, 0, 0, 0, 0, ctLocation),
		)
		require.NoError(t, err)
		if assert.Len(t, touDecJanPrices, 48) {
			assert.InDelta(t, 0.06210+sdDec2026Adder, touDecJanPrices[23].DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.079916, touDecJanPrices[24].DollarsPerKWH, 1e-6)
		}

		uTOUHeat := &genericTOU{}
		err = uTOUHeat.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_sd_tou_heating",
		})
		require.NoError(t, err)

		pHeatDecPeak, err := uTOUHeat.priceForTime(time.Date(2026, time.December, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.19427+sdDec2026Adder, pHeatDecPeak.DollarsPerKWH, 1e-6)

		pHeat2027WinterPeak, err := uTOUHeat.priceForTime(time.Date(2027, time.January, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.212086, pHeat2027WinterPeak.DollarsPerKWH, 1e-6)

		pHeat2027SummerPeak, err := uTOUHeat.priceForTime(time.Date(2027, time.July, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.265056, pHeat2027SummerPeak.DollarsPerKWH, 1e-6)

		pHeat2027Off, err := uTOUHeat.priceForTime(time.Date(2027, time.January, 15, 22, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.06210+sd2027Adder, pHeat2027Off.DollarsPerKWH, 1e-6)
	})

	t.Run("Michigan TOU and Standard supply, Oct 1 EWR, Nov 1 PSCR, and 2027 U-22084 PSCR", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mi_tou",
			UtilityRateOptions: types.UtilityRateOptions{
				PeakPeriodOption: "3", // 8 AM - 8 PM
			},
		})
		require.NoError(t, err)

		// Pre-Oct 1, 2026: $0.0581 - $0.01009 = $0.04801
		pJul, err := u.priceForTime(time.Date(2026, time.July, 15, 9, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.1607, pJul.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.04801, pJul.GridUseDollarsPerKWH, 1e-6)

		// Oct 1 - Oct 31, 2026: $0.0581 + $0.008 - $0.01009 = $0.05601
		pOct, err := u.priceForTime(time.Date(2026, time.October, 15, 9, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.1607, pOct.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.05601, pOct.GridUseDollarsPerKWH, 1e-6)

		// Nov 1 - Dec 31, 2026: $0.0581 + $0.008 - $0.02500 = $0.04110
		pNov, err := u.priceForTime(time.Date(2026, time.November, 16, 9, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.1607, pNov.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.04110, pNov.GridUseDollarsPerKWH, 1e-6)

		// 2027 (MPSC Case U-22084 PSCR -$0.00740/kWh): $0.0581 + $0.008 - $0.00740 = $0.05870
		p2027, err := u.priceForTime(time.Date(2027, time.March, 15, 9, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.1607, p2027.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.05870, p2027.GridUseDollarsPerKWH, 1e-6)
	})

	t.Run("Wisconsin Standard supply and delivery across 2026 and 2027 step rates", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_wi_standard",
		})
		require.NoError(t, err)

		target := time.Date(2026, time.July, 15, 12, 0, 0, 0, ctLocation)
		p, err := u.priceForTime(target)
		require.NoError(t, err)
		assert.InDelta(t, 0.097900, p.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.065500, p.GridUseDollarsPerKWH, 1e-6)

		p2027Winter, err := u.priceForTime(time.Date(2027, time.January, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.088500, p2027Winter.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.077400, p2027Winter.GridUseDollarsPerKWH, 1e-6)

		p2027Summer, err := u.priceForTime(time.Date(2027, time.July, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.101300, p2027Summer.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.077400, p2027Summer.GridUseDollarsPerKWH, 1e-6)
	})

	t.Run("Texas TOU peak surcharge, monthly fuel factor, and PUCT riders", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_tx_tou",
		})
		require.NoError(t, err)

		// January 2026: Fuel $0.016221 + EECRF $0.001382 + DCRF $0.005740 = $0.023343
		pJan, err := u.priceForTime(time.Date(2026, time.January, 15, 14, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.082251, pJan.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.023343, pJan.GridUseDollarsPerKWH, 1e-6)

		// July 9, 2026 (after Apr 1 GCRR $0.003117, before Jul 10 TCRF):
		// Fuel $0.009824 + EECRF $0.001382 + DCRF $0.005740 + GCRR $0.003117 = $0.020063
		pJul9, err := u.priceForTime(time.Date(2026, time.July, 9, 14, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.25826, pJul9.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.020063, pJul9.GridUseDollarsPerKWH, 1e-6)

		// July 15, 2026 (after Jul 10 TCRF $0.004428): $0.020063 + $0.004428 = $0.024491
		pJul15, err := u.priceForTime(time.Date(2026, time.July, 15, 14, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.25826, pJul15.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.024491, pJul15.GridUseDollarsPerKWH, 1e-6)
	})

	t.Run("Texas Standard service, monthly fuel factor, and 2027 carry-forward", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_tx_standard",
		})
		require.NoError(t, err)

		pJul, err := u.priceForTime(time.Date(2026, time.July, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.114967, pJul.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.024491, pJul.GridUseDollarsPerKWH, 1e-6)

		// November 2026: Fuel $0.018083 + $0.014667 riders = $0.032750
		pNov, err := u.priceForTime(time.Date(2026, time.November, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.098842, pNov.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.032750, pNov.GridUseDollarsPerKWH, 1e-6)

		// December 2026 (Docket 59422 -$0.005140/kWh TCRF refund): $0.032750 - $0.005140 = $0.027610
		pDec, err := u.priceForTime(time.Date(2026, time.December, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.098842, pDec.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.027610, pDec.GridUseDollarsPerKWH, 1e-6)

		// January 1, 2027 refund expires: back to $0.032750
		p2027Jan1, err := u.priceForTime(time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.098842, p2027Jan1.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.032750, p2027Jan1.GridUseDollarsPerKWH, 1e-6)

		p2027, err := u.priceForTime(time.Date(2027, time.February, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.098842, p2027.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.032750, p2027.GridUseDollarsPerKWH, 1e-6)
	})

	t.Run("Colorado Schedule R and Schedule R-OO across 2026 effective windows and 2027", func(t *testing.T) {
		ctx := context.Background()

		rSettings := types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_co_r",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringCredits: true,
			},
		}
		uR := &genericTOU{}
		require.NoError(t, uR.ApplySettings(ctx, rSettings))

		pRJul, err := uR.priceForTime(time.Date(2026, time.July, 15, 12, 0, 0, 0, mtLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.17253, pRJul.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.17253, pRJul.ExportRateDollars(rSettings, nil), 1e-6)

		pROct1, err := uR.priceForTime(time.Date(2026, time.October, 15, 12, 0, 0, 0, mtLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.15695, pROct1.DollarsPerKWH, 1e-6)

		pROct19, err := uR.priceForTime(time.Date(2026, time.October, 20, 12, 0, 0, 0, mtLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.15823, pROct19.DollarsPerKWH, 1e-6)

		pR2027Summer, err := uR.priceForTime(time.Date(2027, time.July, 15, 12, 0, 0, 0, mtLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.17705, pR2027Summer.DollarsPerKWH, 1e-6)

		rOOSettings := types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_co_r_oo",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringCredits: true,
			},
		}
		uROO := &genericTOU{}
		require.NoError(t, uROO.ApplySettings(ctx, rOOSettings))

		pROOJul, err := uROO.priceForTime(time.Date(2026, time.July, 15, 12, 0, 0, 0, mtLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.17666, pROOJul.DollarsPerKWH, 1e-6)

		pROOOct1, err := uROO.priceForTime(time.Date(2026, time.October, 15, 12, 0, 0, 0, mtLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.15493, pROOOct1.DollarsPerKWH, 1e-6)

		pROOOct19, err := uROO.priceForTime(time.Date(2026, time.October, 20, 12, 0, 0, 0, mtLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.15621, pROOOct19.DollarsPerKWH, 1e-6)

		pROO2027Summer, err := uROO.priceForTime(time.Date(2027, time.July, 15, 12, 0, 0, 0, mtLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.18590, pROO2027Summer.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.18590, pROO2027Summer.ExportRateDollars(rOOSettings, nil), 1e-6)
	})

	t.Run("Minnesota 3-Period TOU and Space Heating schedules", func(t *testing.T) {
		ctx := context.Background()

		u3P := &genericTOU{}
		require.NoError(t, u3P.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mn_tou_3p",
		}))

		// August 2026 weekday: fuel $0.02780 + riders $0.009593 = $0.037393, multiplier 1.09603
		pAugOff, err := u3P.priceForTime(time.Date(2026, time.August, 18, 2, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pAugOff.PeriodName)
		assert.InDelta(t, 0.07479*1.09603+0.02780+0.009593, pAugOff.DollarsPerKWH, 1e-6)

		pAugMid, err := u3P.priceForTime(time.Date(2026, time.August, 18, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.Equal(t, "Mid-Peak", pAugMid.PeriodName)
		assert.InDelta(t, 0.13468*1.09603+0.02780+0.009593, pAugMid.DollarsPerKWH, 1e-6)

		pAugPeak, err := u3P.priceForTime(time.Date(2026, time.August, 18, 19, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pAugPeak.PeriodName)
		assert.InDelta(t, 0.21329*1.09603+0.02780+0.009593, pAugPeak.DollarsPerKWH, 1e-6)

		// Weekend 19:00 is Mid-Peak; 02:00 is Off-Peak
		pAugSunEvening, err := u3P.priceForTime(time.Date(2026, time.August, 16, 19, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.Equal(t, "Mid-Peak", pAugSunEvening.PeriodName)
		assert.InDelta(t, 0.13468*1.09603+0.02780+0.009593, pAugSunEvening.DollarsPerKWH, 1e-6)

		// NSP Holiday (Labor Day 2026-09-07): 19:00 is Mid-Peak, 02:00 is Off-Peak
		pLaborDayEvening, err := u3P.priceForTime(time.Date(2026, time.September, 7, 19, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.Equal(t, "Mid-Peak", pLaborDayEvening.PeriodName)
		assert.InDelta(t, 0.13468*1.09603+0.02448+0.009593, pLaborDayEvening.DollarsPerKWH, 1e-6)

		// Winter 2027 on standard 3P TOU: $0.17314 On-Peak, $0.11485 Mid-Peak, $0.07479 Off-Peak, Jan 2027 fuel $0.03002
		pJanPeak, err := u3P.priceForTime(time.Date(2027, time.January, 15, 19, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pJanPeak.PeriodName)
		assert.InDelta(t, 0.17314*1.09603+0.03002+0.009593, pJanPeak.DollarsPerKWH, 1e-6)

		pJanMid, err := u3P.priceForTime(time.Date(2027, time.January, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.Equal(t, "Mid-Peak", pJanMid.PeriodName)
		assert.InDelta(t, 0.11485*1.09603+0.03002+0.009593, pJanMid.DollarsPerKWH, 1e-6)

		// Winter Space Heating 3P TOU (A74): $0.06537 base across all named periods
		u3PHeat := &genericTOU{}
		require.NoError(t, u3PHeat.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mn_tou_3p_heating",
		}))

		expectedWinterHeat := 0.06537*1.09603 + 0.03002 + 0.009593
		pHeatOff, err := u3PHeat.priceForTime(time.Date(2027, time.January, 15, 2, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pHeatOff.PeriodName)
		assert.InDelta(t, expectedWinterHeat, pHeatOff.DollarsPerKWH, 1e-6)

		pHeatMid, err := u3PHeat.priceForTime(time.Date(2027, time.January, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.Equal(t, "Mid-Peak", pHeatMid.PeriodName)
		assert.InDelta(t, expectedWinterHeat, pHeatMid.DollarsPerKWH, 1e-6)

		pHeatPeak, err := u3PHeat.priceForTime(time.Date(2027, time.January, 15, 19, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pHeatPeak.PeriodName)
		assert.InDelta(t, expectedWinterHeat, pHeatPeak.DollarsPerKWH, 1e-6)

		// GetPeriods and namedPeriodsCoverDay cover 00:00-24:00 in winter on xcel_mn_tou_3p_heating
		namedPeriods, err := u3PHeat.GetPeriods(ctx)
		require.NoError(t, err)
		assert.NotEmpty(t, namedPeriods)
		assert.True(t, namedPeriodsCoverDay(namedPeriods, time.Date(2027, time.January, 15, 12, 0, 0, 0, ctLocation)))
	})

	t.Run("Wisconsin TOU 2027 step rates and peak period options 1 through 5", func(t *testing.T) {
		ctx := context.Background()

		// Option 2 (8:30 a.m. - 8:30 p.m.) sub-hourly boundaries and 2027 step rates
		uOpt2 := &genericTOU{}
		require.NoError(t, uOpt2.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_wi_tou",
			UtilityRateOptions: types.UtilityRateOptions{
				PeakPeriodOption: "2",
			},
		}))

		p2026Peak, err := uOpt2.priceForTime(time.Date(2026, time.July, 15, 8, 45, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.185500, p2026Peak.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.065500, p2026Peak.GridUseDollarsPerKWH, 1e-6)

		p2026OffBefore, err := uOpt2.priceForTime(time.Date(2026, time.July, 15, 8, 15, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.037500, p2026OffBefore.DollarsPerKWH, 1e-6)

		p2027SummerPeak, err := uOpt2.priceForTime(time.Date(2027, time.July, 15, 20, 15, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.190900, p2027SummerPeak.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.077400, p2027SummerPeak.GridUseDollarsPerKWH, 1e-6)

		p2027SummerOff, err := uOpt2.priceForTime(time.Date(2027, time.July, 15, 20, 45, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.037700, p2027SummerOff.DollarsPerKWH, 1e-6)

		p2027WinterPeak, err := uOpt2.priceForTime(time.Date(2027, time.January, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.163100, p2027WinterPeak.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.077400, p2027WinterPeak.GridUseDollarsPerKWH, 1e-6)

		// Option 2 splits 08:00-09:00 and 20:00-21:00 into 30-minute intervals (26 intervals across 24 hours)
		opt2Prices, err := uOpt2.GetConfirmedPrices(
			ctx,
			time.Date(2027, time.July, 15, 0, 0, 0, 0, ctLocation),
			time.Date(2027, time.July, 16, 0, 0, 0, 0, ctLocation),
		)
		require.NoError(t, err)
		assert.Len(t, opt2Prices, 26)

		// Verify Options 1, 3, 4, and 5 peak windows
		assert.Equal(t, types.UtilityHourPeriod{HourStart: 9, HourEnd: 21}, getXcelWIPeakHours("1"))
		assert.Equal(t, types.UtilityHourPeriod{HourStart: 8, HourEnd: 20}, getXcelWIPeakHours("3"))
		assert.Equal(t, types.UtilityHourPeriod{HourStart: 7, MinuteStart: 30, HourEnd: 19, MinuteEnd: 30}, getXcelWIPeakHours("4"))
		assert.Equal(t, types.UtilityHourPeriod{HourStart: 7, HourEnd: 19}, getXcelWIPeakHours("5"))
	})

	t.Run("Continuous confirmed prices across mid-month, DST, and 2027 boundaries", func(t *testing.T) {
		ctx := context.Background()

		// CO mid-month Oct 19, 2026 transition
		uCO := &genericTOU{}
		require.NoError(t, uCO.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_co_tou",
		}))
		coPrices, err := uCO.GetConfirmedPrices(
			ctx,
			time.Date(2026, time.October, 18, 0, 0, 0, 0, mtLocation),
			time.Date(2026, time.October, 20, 0, 0, 0, 0, mtLocation),
		)
		require.NoError(t, err)
		assert.Len(t, coPrices, 48)

		// TX mid-month Jul 10, 2026 TCRF transition
		uTX := &genericTOU{}
		require.NoError(t, uTX.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_tx_tou",
		}))
		txPrices, err := uTX.GetConfirmedPrices(
			ctx,
			time.Date(2026, time.July, 9, 0, 0, 0, 0, ctLocation),
			time.Date(2026, time.July, 11, 0, 0, 0, 0, ctLocation),
		)
		require.NoError(t, err)
		assert.Len(t, txPrices, 48)

		// MI Nov 1, 2026 PSCR + Fall Back DST transition (25 hours on Nov 1)
		uMI := &genericTOU{}
		require.NoError(t, uMI.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mi_tou",
		}))
		miPrices, err := uMI.GetConfirmedPrices(
			ctx,
			time.Date(2026, time.October, 31, 0, 0, 0, 0, ctLocation),
			time.Date(2026, time.November, 2, 0, 0, 0, 0, ctLocation),
		)
		require.NoError(t, err)
		assert.Len(t, miPrices, 49)

		// MN 2026 -> 2027 year-end rollover
		uMN := &genericTOU{}
		require.NoError(t, uMN.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mn_tou",
		}))
		mnPrices, err := uMN.GetConfirmedPrices(
			ctx,
			time.Date(2026, time.December, 31, 0, 0, 0, 0, ctLocation),
			time.Date(2027, time.January, 2, 0, 0, 0, 0, ctLocation),
		)
		require.NoError(t, err)
		if assert.Len(t, mnPrices, 48) {
			assert.InDelta(t, 0.05171*1.09603+0.02162+0.009593, mnPrices[23].DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.05171*1.09603+0.03002+0.009593, mnPrices[24].DollarsPerKWH, 1e-6)
		}

		// ND Dec 1, 2026 monthly fuel transition ($0.03332 -> $0.02092)
		uND := &genericTOU{}
		require.NoError(t, uND.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_nd_tou",
		}))
		ndPrices, err := uND.GetConfirmedPrices(
			ctx,
			time.Date(2026, time.November, 30, 0, 0, 0, 0, ctLocation),
			time.Date(2026, time.December, 2, 0, 0, 0, 0, ctLocation),
		)
		require.NoError(t, err)
		if assert.Len(t, ndPrices, 48) {
			assert.InDelta(t, 0.04365+0.03332+0.004962, ndPrices[23].DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.04365+0.02092+0.004962, ndPrices[24].DollarsPerKWH, 1e-6)
		}
	})

	t.Run("North Dakota December 2026 and 2027 carry-forward fuel across all 4 ND plans", func(t *testing.T) {
		ctx := context.Background()
		const ndDecFuelAndRiders = 0.02092 + 0.004962

		uStd := &genericTOU{}
		require.NoError(t, uStd.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_nd_standard",
		}))
		pStdDec26, err := uStd.priceForTime(time.Date(2026, time.December, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.07937+ndDecFuelAndRiders, pStdDec26.DollarsPerKWH, 1e-6)

		pStdJan27, err := uStd.priceForTime(time.Date(2027, time.January, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.07937+ndDecFuelAndRiders, pStdJan27.DollarsPerKWH, 1e-6)

		pStdJul27, err := uStd.priceForTime(time.Date(2027, time.July, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.09536+ndDecFuelAndRiders, pStdJul27.DollarsPerKWH, 1e-6)

		uStdHeat := &genericTOU{}
		require.NoError(t, uStdHeat.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_nd_standard_heating",
		}))
		pStdHeatNov26, err := uStdHeat.priceForTime(time.Date(2026, time.November, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.07236+0.03332+0.004962, pStdHeatNov26.DollarsPerKWH, 1e-6)

		pStdHeatDec26, err := uStdHeat.priceForTime(time.Date(2026, time.December, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.07236+ndDecFuelAndRiders, pStdHeatDec26.DollarsPerKWH, 1e-6)

		pStdHeatFeb27, err := uStdHeat.priceForTime(time.Date(2027, time.February, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.07236+ndDecFuelAndRiders, pStdHeatFeb27.DollarsPerKWH, 1e-6)

		uTOU := &genericTOU{}
		require.NoError(t, uTOU.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_nd_tou",
		}))
		pTOUDec26Peak, err := uTOU.priceForTime(time.Date(2026, time.December, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.13908+ndDecFuelAndRiders, pTOUDec26Peak.DollarsPerKWH, 1e-6)

		pTOUDec26Off, err := uTOU.priceForTime(time.Date(2026, time.December, 15, 22, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.04365+ndDecFuelAndRiders, pTOUDec26Off.DollarsPerKWH, 1e-6)

		pTOUJul27Peak, err := uTOU.priceForTime(time.Date(2027, time.July, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.18180+ndDecFuelAndRiders, pTOUJul27Peak.DollarsPerKWH, 1e-6)

		uTOUHeat := &genericTOU{}
		require.NoError(t, uTOUHeat.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_nd_tou_heating",
		}))
		pTOUHeatDec26Peak, err := uTOUHeat.priceForTime(time.Date(2026, time.December, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12418+ndDecFuelAndRiders, pTOUHeatDec26Peak.DollarsPerKWH, 1e-6)

		pTOUHeatDec27Peak, err := uTOUHeat.priceForTime(time.Date(2027, time.December, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12418+ndDecFuelAndRiders, pTOUHeatDec27Peak.DollarsPerKWH, 1e-6)
	})

	t.Run("Minnesota 2027 monthly fuel factors across all 12 months, all 6 plans, and future carry-forward", func(t *testing.T) {
		ctx := context.Background()
		const (
			mnMultiplier = 1.09603
			mnRiders     = 0.009593
			mnWinterBase = 0.11364
			mnSummerBase = 0.13069
		)

		uStd := &genericTOU{}
		require.NoError(t, uStd.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mn_standard",
		}))

		pJan, err := uStd.priceForTime(time.Date(2027, time.January, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, mnWinterBase*mnMultiplier+0.03002+mnRiders, pJan.DollarsPerKWH, 1e-6)

		pFeb, err := uStd.priceForTime(time.Date(2027, time.February, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, mnWinterBase*mnMultiplier+0.03094+mnRiders, pFeb.DollarsPerKWH, 1e-6)

		pMar, err := uStd.priceForTime(time.Date(2027, time.March, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, mnWinterBase*mnMultiplier+0.02903+mnRiders, pMar.DollarsPerKWH, 1e-6)

		pApr, err := uStd.priceForTime(time.Date(2027, time.April, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, mnWinterBase*mnMultiplier+0.03070+mnRiders, pApr.DollarsPerKWH, 1e-6)

		pMay, err := uStd.priceForTime(time.Date(2027, time.May, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, mnWinterBase*mnMultiplier+0.03222+mnRiders, pMay.DollarsPerKWH, 1e-6)

		pJun, err := uStd.priceForTime(time.Date(2027, time.June, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, mnSummerBase*mnMultiplier+0.03102+mnRiders, pJun.DollarsPerKWH, 1e-6)

		pJul, err := uStd.priceForTime(time.Date(2027, time.July, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, mnSummerBase*mnMultiplier+0.03157+mnRiders, pJul.DollarsPerKWH, 1e-6)

		pAug, err := uStd.priceForTime(time.Date(2027, time.August, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, mnSummerBase*mnMultiplier+0.03099+mnRiders, pAug.DollarsPerKWH, 1e-6)

		pSep, err := uStd.priceForTime(time.Date(2027, time.September, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, mnSummerBase*mnMultiplier+0.02852+mnRiders, pSep.DollarsPerKWH, 1e-6)

		pOct, err := uStd.priceForTime(time.Date(2027, time.October, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, mnWinterBase*mnMultiplier+0.02788+mnRiders, pOct.DollarsPerKWH, 1e-6)

		pNov, err := uStd.priceForTime(time.Date(2027, time.November, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, mnWinterBase*mnMultiplier+0.02737+mnRiders, pNov.DollarsPerKWH, 1e-6)

		pDec, err := uStd.priceForTime(time.Date(2027, time.December, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, mnWinterBase*mnMultiplier+0.02897+mnRiders, pDec.DollarsPerKWH, 1e-6)

		// Verify remaining 5 Minnesota residential schedules pick up 2027 monthly fuel factors
		uStdHeat := &genericTOU{}
		require.NoError(t, uStdHeat.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mn_standard_heating",
		}))
		pStdHeatMay, err := uStdHeat.priceForTime(time.Date(2027, time.May, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.06537*mnMultiplier+0.03222+mnRiders, pStdHeatMay.DollarsPerKWH, 1e-6)

		uTOU := &genericTOU{}
		require.NoError(t, uTOU.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mn_tou",
		}))
		pTOUJulPeak, err := uTOU.priceForTime(time.Date(2027, time.July, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.25879*mnMultiplier+0.03157+mnRiders, pTOUJulPeak.DollarsPerKWH, 1e-6)

		uTOUHeat := &genericTOU{}
		require.NoError(t, uTOUHeat.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mn_tou_heating",
		}))
		pTOUHeatNovPeak, err := uTOUHeat.priceForTime(time.Date(2027, time.November, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.13577*mnMultiplier+0.02737+mnRiders, pTOUHeatNovPeak.DollarsPerKWH, 1e-6)

		u3P := &genericTOU{}
		require.NoError(t, u3P.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mn_tou_3p",
		}))
		p3PAugPeak, err := u3P.priceForTime(time.Date(2027, time.August, 18, 19, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.21329*mnMultiplier+0.03099+mnRiders, p3PAugPeak.DollarsPerKWH, 1e-6)

		u3PHeat := &genericTOU{}
		require.NoError(t, u3PHeat.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mn_tou_3p_heating",
		}))
		p3PHeatDecMid, err := u3PHeat.priceForTime(time.Date(2027, time.December, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.06537*mnMultiplier+0.02897+mnRiders, p3PHeatDecMid.DollarsPerKWH, 1e-6)

		// Future years carry 2027 December ($0.02897/kWh) forward
		assert.InDelta(t, 0.02897, getXcelMNFuelDollarsPerKWH(2028, time.January), 1e-6)
		assert.InDelta(t, 0.02897, getXcelMNFuelDollarsPerKWH(2028, time.July), 1e-6)
	})
}

func TestXcelExportRates(t *testing.T) {
	t.Run("Minnesota Occasional Delivery pre-April, post-April A51, and 2027", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mn_standard",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "mn_occasional",
			},
		})
		require.NoError(t, err)

		pMar, err := u.priceForTime(time.Date(2026, time.March, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pMar.SeparateGenerationCredit) {
			assert.InDelta(t, 0.0360, pMar.GenerationCreditDollarsPerKWH, 1e-6)
		}

		pApr, err := u.priceForTime(time.Date(2026, time.April, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pApr.SeparateGenerationCredit) {
			assert.InDelta(t, 0.03572, pApr.GenerationCreditDollarsPerKWH, 1e-6)
		}

		pJul, err := u.priceForTime(time.Date(2026, time.July, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pJul.SeparateGenerationCredit) {
			assert.InDelta(t, 0.03794, pJul.GenerationCreditDollarsPerKWH, 1e-6)
		}

		p2027Winter, err := u.priceForTime(time.Date(2027, time.January, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, p2027Winter.SeparateGenerationCredit) {
			assert.InDelta(t, 0.03572, p2027Winter.GenerationCreditDollarsPerKWH, 1e-6)
		}
	})

	t.Run("Minnesota Time of Delivery pre-April, post-April A52, and 2027", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mn_tou",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "mn_time_of_delivery",
			},
		})
		require.NoError(t, err)

		pMarPeak, err := u.priceForTime(time.Date(2026, time.March, 16, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pMarPeak.SeparateGenerationCredit) {
			assert.InDelta(t, 0.0527, pMarPeak.GenerationCreditDollarsPerKWH, 1e-6)
		}

		pAprPeak, err := u.priceForTime(time.Date(2026, time.April, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pAprPeak.SeparateGenerationCredit) {
			assert.InDelta(t, 0.04307, pAprPeak.GenerationCreditDollarsPerKWH, 1e-6)
		}

		pAprOff, err := u.priceForTime(time.Date(2026, time.April, 15, 22, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pAprOff.SeparateGenerationCredit) {
			assert.InDelta(t, 0.03186, pAprOff.GenerationCreditDollarsPerKWH, 1e-6)
		}

		pJulPeak, err := u.priceForTime(time.Date(2026, time.July, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pJulPeak.SeparateGenerationCredit) {
			assert.InDelta(t, 0.05143, pJulPeak.GenerationCreditDollarsPerKWH, 1e-6)
		}

		pJulOff, err := u.priceForTime(time.Date(2026, time.July, 15, 22, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pJulOff.SeparateGenerationCredit) {
			assert.InDelta(t, 0.03065, pJulOff.GenerationCreditDollarsPerKWH, 1e-6)
		}

		p2027SummerPeak, err := u.priceForTime(time.Date(2027, time.July, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, p2027SummerPeak.SeparateGenerationCredit) {
			assert.InDelta(t, 0.05143, p2027SummerPeak.GenerationCreditDollarsPerKWH, 1e-6)
		}
	})

	t.Run("Michigan DG-1 Supply plus PSCR and 1:1 Net Metering", func(t *testing.T) {
		uStd := &genericTOU{}
		err := uStd.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mi_standard",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "mi_dg",
			},
		})
		require.NoError(t, err)

		// Pre-Nov 1, 2026: $0.09425 - $0.01009 = $0.08416
		pStdOct, err := uStd.priceForTime(time.Date(2026, time.October, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pStdOct.SeparateGenerationCredit) {
			assert.InDelta(t, 0.08416, pStdOct.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Nov 1 - Dec 31, 2026: $0.09425 - $0.02500 = $0.06925
		pStdNov, err := uStd.priceForTime(time.Date(2026, time.November, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pStdNov.SeparateGenerationCredit) {
			assert.InDelta(t, 0.06925, pStdNov.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// 2027 (MPSC Case U-22084 PSCR -$0.00740/kWh): $0.09425 - $0.00740 = $0.08685
		pStd2027, err := uStd.priceForTime(time.Date(2027, time.March, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pStd2027.SeparateGenerationCredit) {
			assert.InDelta(t, 0.08685, pStd2027.GenerationCreditDollarsPerKWH, 1e-6)
		}

		uTOU := &genericTOU{}
		err = uTOU.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mi_tou",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "mi_dg",
				PeakPeriodOption:  "3", // 8 AM - 8 PM
			},
		})
		require.NoError(t, err)

		pTOUOctPeak, err := uTOU.priceForTime(time.Date(2026, time.October, 15, 9, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pTOUOctPeak.SeparateGenerationCredit) {
			assert.InDelta(t, 0.15061, pTOUOctPeak.GenerationCreditDollarsPerKWH, 1e-6)
		}

		pTOUNovPeak, err := uTOU.priceForTime(time.Date(2026, time.November, 16, 9, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pTOUNovPeak.SeparateGenerationCredit) {
			assert.InDelta(t, 0.13570, pTOUNovPeak.GenerationCreditDollarsPerKWH, 1e-6)
		}

		pTOUNovOff, err := uTOU.priceForTime(time.Date(2026, time.November, 16, 22, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pTOUNovOff.SeparateGenerationCredit) {
			assert.InDelta(t, 0.01520, pTOUNovOff.GenerationCreditDollarsPerKWH, 1e-6)
		}

		pTOU2027Peak, err := uTOU.priceForTime(time.Date(2027, time.March, 15, 9, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pTOU2027Peak.SeparateGenerationCredit) {
			assert.InDelta(t, 0.1607-0.00740, pTOU2027Peak.GenerationCreditDollarsPerKWH, 1e-6)
		}

		uNet := &genericTOU{}
		err = uNet.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mi_standard",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "net",
			},
		})
		require.NoError(t, err)

		pNet, err := uNet.priceForTime(time.Date(2026, time.November, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.False(t, pNet.SeparateGenerationCredit)
	})

	t.Run("Wisconsin PG-2B 09:00-21:00 NSP-holiday weekday peaks and seasonal credits", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_wi_tou",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "wi_pg2b",
			},
		})
		require.NoError(t, err)

		// 8 AM weekday is off-peak ($0.041632) under 09:00-21:00 window
		p8AM, err := u.priceForTime(time.Date(2026, time.July, 15, 8, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, p8AM.SeparateGenerationCredit) {
			assert.InDelta(t, 0.041632, p8AM.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// 10 AM summer weekday is on-peak ($0.064768)
		pSummerPeak, err := u.priceForTime(time.Date(2026, time.July, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pSummerPeak.SeparateGenerationCredit) {
			assert.InDelta(t, 0.064768, pSummerPeak.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// July 3, 2026 (observed Independence Day NSP holiday) is off-peak ($0.041632)
		pHoliday, err := u.priceForTime(time.Date(2026, time.July, 3, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pHoliday.SeparateGenerationCredit) {
			assert.InDelta(t, 0.041632, pHoliday.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Friday after Thanksgiving (2026-11-27) is on-peak ($0.051916) under NSP holiday calendar
		pBlackFriday, err := u.priceForTime(time.Date(2026, time.November, 27, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pBlackFriday.SeparateGenerationCredit) {
			assert.InDelta(t, 0.051916, pBlackFriday.GenerationCreditDollarsPerKWH, 1e-6)
		}

		p2027WinterPeak, err := u.priceForTime(time.Date(2027, time.January, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, p2027WinterPeak.SeparateGenerationCredit) {
			assert.InDelta(t, 0.051916, p2027WinterPeak.GenerationCreditDollarsPerKWH, 1e-6)
		}
	})

	t.Run("North Dakota Net Energy Billing", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_nd_standard",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "nd_net_energy_billing",
			},
		})
		require.NoError(t, err)

		target := time.Date(2026, time.July, 15, 12, 0, 0, 0, ctLocation)
		p, err := u.priceForTime(target)
		require.NoError(t, err)
		if assert.True(t, p.SeparateGenerationCredit) {
			assert.InDelta(t, 0.03646, p.GenerationCreditDollarsPerKWH, 1e-6)
		}
	})

	t.Run("North Dakota Time of Day Purchase summer on-peak", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_nd_tou",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "nd_time_of_day_purchase",
			},
		})
		require.NoError(t, err)

		target := time.Date(2026, time.July, 15, 10, 0, 0, 0, ctLocation) // 10 AM weekday (on-peak)
		p, err := u.priceForTime(target)
		require.NoError(t, err)
		if assert.True(t, p.SeparateGenerationCredit) {
			assert.InDelta(t, 0.05143, p.GenerationCreditDollarsPerKWH, 1e-6)
		}
	})

	t.Run("North Dakota Time of Day Purchase winter off-peak", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_nd_tou",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "nd_time_of_day_purchase",
			},
		})
		require.NoError(t, err)

		target := time.Date(2026, time.December, 15, 22, 0, 0, 0, ctLocation) // 10 PM winter weekday (off-peak)
		p, err := u.priceForTime(target)
		require.NoError(t, err)
		if assert.True(t, p.SeparateGenerationCredit) {
			assert.InDelta(t, 0.03186, p.GenerationCreditDollarsPerKWH, 1e-6)
		}
	})

	t.Run("South Dakota Occasional Delivery", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_sd_standard",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "sd_occasional",
			},
		})
		require.NoError(t, err)

		target := time.Date(2026, time.July, 15, 12, 0, 0, 0, ctLocation)
		p, err := u.priceForTime(target)
		require.NoError(t, err)
		if assert.True(t, p.SeparateGenerationCredit) {
			assert.InDelta(t, 0.0316, p.GenerationCreditDollarsPerKWH, 1e-6)
		}
	})

	t.Run("South Dakota Time of Delivery on-peak", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_sd_tou",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "sd_time_of_delivery",
			},
		})
		require.NoError(t, err)

		target := time.Date(2026, time.July, 15, 10, 0, 0, 0, ctLocation) // 10 AM weekday
		p, err := u.priceForTime(target)
		require.NoError(t, err)
		if assert.True(t, p.SeparateGenerationCredit) {
			assert.InDelta(t, 0.0397, p.GenerationCreditDollarsPerKWH, 1e-6)
		}
	})

	t.Run("South Dakota Time of Delivery off-peak", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_sd_tou",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "sd_time_of_delivery",
			},
		})
		require.NoError(t, err)

		target := time.Date(2026, time.July, 15, 23, 0, 0, 0, ctLocation) // 11 PM weekday
		p, err := u.priceForTime(target)
		require.NoError(t, err)
		if assert.True(t, p.SeparateGenerationCredit) {
			assert.InDelta(t, 0.0272, p.GenerationCreditDollarsPerKWH, 1e-6)
		}
	})

	t.Run("Texas Net Billing monthly factors and 2027 carry-forward", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_tx_standard",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "tx_net_billing",
			},
		})
		require.NoError(t, err)

		// January (defined)
		pJan, err := u.priceForTime(time.Date(2026, time.January, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pJan.SeparateGenerationCredit) {
			assert.InDelta(t, 0.016221, pJan.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// July (defined)
		pJuly, err := u.priceForTime(time.Date(2026, time.July, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pJuly.SeparateGenerationCredit) {
			assert.InDelta(t, 0.009824, pJuly.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// August (defined)
		pAug, err := u.priceForTime(time.Date(2026, time.August, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pAug.SeparateGenerationCredit) {
			assert.InDelta(t, 0.009824, pAug.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// September (defined)
		pSep, err := u.priceForTime(time.Date(2026, time.September, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pSep.SeparateGenerationCredit) {
			assert.InDelta(t, 0.018083, pSep.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// October (defined)
		pOct, err := u.priceForTime(time.Date(2026, time.October, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pOct.SeparateGenerationCredit) {
			assert.InDelta(t, 0.018083, pOct.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// November (defined)
		pNov, err := u.priceForTime(time.Date(2026, time.November, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pNov.SeparateGenerationCredit) {
			assert.InDelta(t, 0.018083, pNov.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// December (explicit $0.018083/kWh) and 2027 carry-forward
		pDec, err := u.priceForTime(time.Date(2026, time.December, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pDec.SeparateGenerationCredit) {
			assert.InDelta(t, 0.018083, pDec.GenerationCreditDollarsPerKWH, 1e-6)
		}

		p2027Jan, err := u.priceForTime(time.Date(2027, time.January, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, p2027Jan.SeparateGenerationCredit) {
			assert.InDelta(t, 0.018083, p2027Jan.GenerationCreditDollarsPerKWH, 1e-6)
		}

		p2027Jul, err := u.priceForTime(time.Date(2027, time.July, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, p2027Jul.SeparateGenerationCredit) {
			assert.InDelta(t, 0.018083, p2027Jul.GenerationCreditDollarsPerKWH, 1e-6)
		}
	})

	t.Run("Minnesota Section 9 A57 3-Period TOU Delivery export credits", func(t *testing.T) {
		u := &genericTOU{}
		require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mn_tou_3p",
		}))

		// Summer weekday: 02:00 Off-Peak ($0.02330), 12:00 Mid-Peak ($0.04171), 19:00 On-Peak ($0.05262)
		pSumOff, err := u.priceForTime(time.Date(2026, time.July, 15, 2, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pSumOff.SeparateGenerationCredit) {
			assert.InDelta(t, 0.02330, pSumOff.GenerationCreditDollarsPerKWH, 1e-6)
		}

		pSumMid, err := u.priceForTime(time.Date(2026, time.July, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pSumMid.SeparateGenerationCredit) {
			assert.InDelta(t, 0.04171, pSumMid.GenerationCreditDollarsPerKWH, 1e-6)
		}

		pSumPeak, err := u.priceForTime(time.Date(2026, time.July, 15, 19, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pSumPeak.SeparateGenerationCredit) {
			assert.InDelta(t, 0.05262, pSumPeak.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// NSP Holiday (2026-07-03): 19:00 is Mid-Peak ($0.04171)
		pSumHoliday, err := u.priceForTime(time.Date(2026, time.July, 3, 19, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pSumHoliday.SeparateGenerationCredit) {
			assert.InDelta(t, 0.04171, pSumHoliday.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Winter weekday: 02:00 Off-Peak ($0.02629), 12:00 Mid-Peak ($0.03840), 19:00 On-Peak ($0.04354)
		pWinOff, err := u.priceForTime(time.Date(2027, time.January, 15, 2, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pWinOff.SeparateGenerationCredit) {
			assert.InDelta(t, 0.02629, pWinOff.GenerationCreditDollarsPerKWH, 1e-6)
		}

		pWinMid, err := u.priceForTime(time.Date(2027, time.January, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pWinMid.SeparateGenerationCredit) {
			assert.InDelta(t, 0.03840, pWinMid.GenerationCreditDollarsPerKWH, 1e-6)
		}

		pWinPeak, err := u.priceForTime(time.Date(2027, time.January, 15, 19, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pWinPeak.SeparateGenerationCredit) {
			assert.InDelta(t, 0.04354, pWinPeak.GenerationCreditDollarsPerKWH, 1e-6)
		}
	})

	t.Run("Minnesota Section 9 Average Retail A50 and A60 and Net Metering A53 A54 A58", func(t *testing.T) {
		ctx := context.Background()

		// A50 Average Retail on standard/2p plans: $0.17656 summer, $0.14998 winter
		uA50 := &genericTOU{}
		require.NoError(t, uA50.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mn_standard",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "mn_average_retail",
			},
		}))
		pA50Sum, err := uA50.priceForTime(time.Date(2026, time.July, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pA50Sum.SeparateGenerationCredit) {
			assert.InDelta(t, 0.17656, pA50Sum.GenerationCreditDollarsPerKWH, 1e-6)
		}
		pA50Win, err := uA50.priceForTime(time.Date(2027, time.January, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pA50Win.SeparateGenerationCredit) {
			assert.InDelta(t, 0.14998, pA50Win.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// A60 Average Retail on 3-period TOU plans: $0.31910/$0.15634/$0.08231 summer, $0.28919/$0.13770/$0.07568 winter
		uA60 := &genericTOU{}
		require.NoError(t, uA60.ApplySettings(ctx, types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mn_tou_3p",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "mn_average_retail",
			},
		}))
		pA60SumPeak, err := uA60.priceForTime(time.Date(2026, time.July, 15, 19, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pA60SumPeak.SeparateGenerationCredit) {
			assert.InDelta(t, 0.31910, pA60SumPeak.GenerationCreditDollarsPerKWH, 1e-6)
		}
		pA60SumMid, err := uA60.priceForTime(time.Date(2026, time.July, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pA60SumMid.SeparateGenerationCredit) {
			assert.InDelta(t, 0.15634, pA60SumMid.GenerationCreditDollarsPerKWH, 1e-6)
		}
		pA60SumOff, err := uA60.priceForTime(time.Date(2026, time.July, 15, 2, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pA60SumOff.SeparateGenerationCredit) {
			assert.InDelta(t, 0.08231, pA60SumOff.GenerationCreditDollarsPerKWH, 1e-6)
		}
		pA60WinPeak, err := uA60.priceForTime(time.Date(2027, time.January, 15, 19, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pA60WinPeak.SeparateGenerationCredit) {
			assert.InDelta(t, 0.28919, pA60WinPeak.GenerationCreditDollarsPerKWH, 1e-6)
		}
		pA60WinMid, err := uA60.priceForTime(time.Date(2027, time.January, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pA60WinMid.SeparateGenerationCredit) {
			assert.InDelta(t, 0.13770, pA60WinMid.GenerationCreditDollarsPerKWH, 1e-6)
		}
		pA60WinOff, err := uA60.priceForTime(time.Date(2027, time.January, 15, 2, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		if assert.True(t, pA60WinOff.SeparateGenerationCredit) {
			assert.InDelta(t, 0.07568, pA60WinOff.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// A53 Monthly Net Metering ("net") on standard service and A54/A58 ("tou_net") on TOU service
		a53Settings := types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mn_standard",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "net",
			},
		}
		uA53 := &genericTOU{}
		require.NoError(t, uA53.ApplySettings(ctx, a53Settings))
		pA53, err := uA53.priceForTime(time.Date(2026, time.August, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.False(t, pA53.SeparateGenerationCredit)
		assert.InDelta(t, pA53.ImportRateDollars(), pA53.ExportRateDollars(a53Settings, nil), 1e-6)

		a58Settings := types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_mn_tou_3p",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "tou_net",
			},
		}
		uA58 := &genericTOU{}
		require.NoError(t, uA58.ApplySettings(ctx, a58Settings))
		pA58Peak, err := uA58.priceForTime(time.Date(2026, time.August, 18, 19, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.False(t, pA58Peak.SeparateGenerationCredit)
		assert.InDelta(t, pA58Peak.ImportRateDollars(), pA58Peak.ExportRateDollars(a58Settings, nil), 1e-6)
	})

	t.Run("Wisconsin Schedule Pg-1 1:1 net energy billing on standard and TOU", func(t *testing.T) {
		ctx := context.Background()

		wiStdNetSettings := types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_wi_standard",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "net",
			},
		}
		uStd := &genericTOU{}
		require.NoError(t, uStd.ApplySettings(ctx, wiStdNetSettings))
		pStd2027, err := uStd.priceForTime(time.Date(2027, time.July, 15, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.False(t, pStd2027.SeparateGenerationCredit)
		assert.InDelta(t, 0.101300+0.077400, pStd2027.ExportRateDollars(wiStdNetSettings, nil), 1e-6)

		wiTOUNetSettings := types.Settings{
			UtilityProvider: "xcel",
			UtilityRate:     "xcel_wi_tou",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "tou_net",
			},
		}
		uTOU := &genericTOU{}
		require.NoError(t, uTOU.ApplySettings(ctx, wiTOUNetSettings))

		pTOU2026Peak, err := uTOU.priceForTime(time.Date(2026, time.July, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.False(t, pTOU2026Peak.SeparateGenerationCredit)
		assert.InDelta(t, 0.0, pTOU2026Peak.GridUseDollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.185500+0.065500, pTOU2026Peak.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.185500+0.065500, pTOU2026Peak.ExportRateDollars(wiTOUNetSettings, nil), 1e-6)

		pTOU2027Peak, err := uTOU.priceForTime(time.Date(2027, time.July, 15, 10, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.False(t, pTOU2027Peak.SeparateGenerationCredit)
		assert.InDelta(t, 0.0, pTOU2027Peak.GridUseDollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.190900+0.077400, pTOU2027Peak.ExportRateDollars(wiTOUNetSettings, nil), 1e-6)

		pTOU2027Off, err := uTOU.priceForTime(time.Date(2027, time.July, 15, 22, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.037700+0.077400, pTOU2027Off.ExportRateDollars(wiTOUNetSettings, nil), 1e-6)
	})

	t.Run("All Xcel rate plans and option choices maintain single base period coverage", func(t *testing.T) {
		info := xcelUtilityInfo()
		assert.Len(t, info.Rates, 22)

		sampleTimes := []time.Time{
			time.Date(2026, time.March, 16, 10, 0, 0, 0, ctLocation),
			time.Date(2026, time.July, 15, 8, 45, 0, 0, ctLocation),
			time.Date(2026, time.October, 15, 19, 0, 0, 0, ctLocation),
			time.Date(2026, time.December, 15, 19, 0, 0, 0, ctLocation),
			time.Date(2027, time.January, 15, 2, 0, 0, 0, ctLocation),
			time.Date(2027, time.July, 15, 19, 0, 0, 0, ctLocation),
		}

		for _, rate := range info.Rates {
			optionVariants := []types.UtilityRateOptions{{}}
			for _, opt := range rate.Options {
				for _, ch := range opt.Choices {
					switch opt.Field {
					case "netMeteringScheme":
						optionVariants = append(optionVariants, types.UtilityRateOptions{NetMeteringScheme: ch.Value})
					case "peakPeriodOption":
						optionVariants = append(optionVariants, types.UtilityRateOptions{PeakPeriodOption: ch.Value})
					}
				}
			}

			for _, opts := range optionVariants {
				periods, err := rate.GetFees(opts)
				require.NoError(t, err, "GetFees failed for %s (%+v)", rate.ID, opts)
				require.NotEmpty(t, periods)

				var hasSolar bool
				var namedImport []types.TimePeriod
				for _, p := range periods {
					if p.SeparateGenerationCredit {
						hasSolar = true
					}
					if !p.SeparateGenerationCredit && !p.SeparateBatteryGenerationCredit && !p.GridAdditional && p.Name != "" {
						namedImport = append(namedImport, p.TimePeriod)
					}
				}
				if len(namedImport) > 0 {
					assert.True(t, namedPeriodsCoverDay(namedImport, time.Date(2027, time.January, 15, 0, 0, 0, 0, periods[0].LocationPtr)),
						"named import periods must cover 24h in winter 2027 for %s (%+v)", rate.ID, opts)
				}

				for _, ts := range sampleTimes {
					var baseCount, solarCount int
					for i := range periods {
						ok, _, err := periods[i].Contains(ts)
						require.NoError(t, err)
						if !ok {
							continue
						}
						if periods[i].SeparateGenerationCredit {
							solarCount++
						} else if !periods[i].SeparateBatteryGenerationCredit && !periods[i].GridAdditional {
							baseCount++
						}
					}
					assert.Equal(t, 1, baseCount, "expected 1 base period for %s (%+v) at %v", rate.ID, opts, ts)
					if hasSolar {
						assert.Equal(t, 1, solarCount, "expected 1 solar period for %s (%+v) at %v", rate.ID, opts, ts)
					}
				}
			}
		}
	})
}
