package utility

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPPLUtilityInfo(t *testing.T) {
	info := pplUtilityInfo()
	assert.Equal(t, "ppl", info.ID)
	assert.Equal(t, "PPL Electric Utilities", info.Name)
	assert.False(t, info.Hidden)

	t.Run("Rates and Hidden Net Metering Option", func(t *testing.T) {
		if assert.Len(t, info.Rates, 2) {
			assert.Equal(t, "ppl_rs", info.Rates[0].ID)
			assert.Equal(t, "Residential Service (Rate RS)", info.Rates[0].Name)
			if assert.Len(t, info.Rates[0].Options, 1) {
				assert.Equal(t, "netMeteringCredits", info.Rates[0].Options[0].Field)
				assert.Equal(t, "Net Metering", info.Rates[0].Options[0].Name)
				assert.Equal(t, types.UtilityOptionTypeSwitch, info.Rates[0].Options[0].Type)
				assert.Equal(t, true, info.Rates[0].Options[0].Default)
				assert.True(t, info.Rates[0].Options[0].Hidden)
			}

			assert.Equal(t, "ppl_tou", info.Rates[1].ID)
			assert.Equal(t, "Time-of-Use Default Service (Rate RS TOU)", info.Rates[1].Name)
			if assert.Len(t, info.Rates[1].Options, 1) {
				assert.Equal(t, "netMeteringCredits", info.Rates[1].Options[0].Field)
				assert.Equal(t, "Net Metering", info.Rates[1].Options[0].Name)
				assert.Equal(t, types.UtilityOptionTypeSwitch, info.Rates[1].Options[0].Type)
				assert.Equal(t, true, info.Rates[1].Options[0].Default)
				assert.True(t, info.Rates[1].Options[0].Hidden)
			}
		}
	})

	t.Run("ListUtilities and Site Registration", func(t *testing.T) {
		ctx := context.Background()
		m := Configured(nil)
		var found *types.UtilityProviderInfo
		for _, u := range m.ListUtilities() {
			if u.ID == "ppl" {
				uCopy := u
				found = &uCopy
				break
			}
		}
		if assert.NotNil(t, found, "expected ppl in Configured(nil).ListUtilities()") {
			assert.Equal(t, "PPL Electric Utilities", found.Name)
			assert.Len(t, found.Rates, 2)
		}

		rsSite, err := m.Site(ctx, "mock-site-ppl-rs", types.Settings{
			UtilityProvider: "ppl",
			UtilityRate:     "ppl_rs",
		})
		require.NoError(t, err)
		rsPeriods, err := rsSite.GetPeriods(ctx)
		require.NoError(t, err)
		assert.Empty(t, rsPeriods, "flat ppl_rs rate should have empty GetPeriods")

		touSite, err := m.Site(ctx, "mock-site-ppl-tou", types.Settings{
			UtilityProvider: "ppl",
			UtilityRate:     "ppl_tou",
		})
		require.NoError(t, err)
		touPeriods, err := touSite.GetPeriods(ctx)
		require.NoError(t, err)
		names := make(map[string]bool)
		for _, p := range touPeriods {
			names[p.Name] = true
		}
		assert.True(t, names["On-Peak"])
		assert.True(t, names["Off-Peak"])
	})
}

func TestPPLHolidays(t *testing.T) {
	t.Run("2026 Ten Observed TOU Holidays Excluding MLK Day", func(t *testing.T) {
		holidays2026 := getPPLHolidays(2026)
		assert.Equal(t, []string{
			"2026-01-01", // New Year's Day (Thursday)
			"2026-02-16", // Presidents' Day (Monday)
			"2026-04-03", // Good Friday (Friday)
			"2026-05-25", // Memorial Day (Monday)
			"2026-07-03", // Independence Day observed (Saturday Jul 4 -> Friday Jul 3)
			"2026-09-07", // Labor Day (Monday)
			"2026-11-26", // Thanksgiving Day (Thursday)
			"2026-11-27", // Day after Thanksgiving (Friday)
			"2026-12-24", // Christmas Eve (Thursday)
			"2026-12-25", // Christmas Day (Friday)
		}, holidays2026)
		assert.NotContains(t, holidays2026, "2026-01-19", "Martin Luther King Jr. Day must not be excluded as a PPL TOU holiday")
		assert.NotContains(t, holidays2026, "2026-07-04")
	})

	t.Run("2027 Observed Holidays Including Distinct Christmas Eve Christmas Day and 2028 New Years Shift", func(t *testing.T) {
		holidays2027 := getPPLHolidays(2027)
		assert.Equal(t, []string{
			"2027-01-01", // New Year's Day (Friday)
			"2027-02-15", // Presidents' Day (Monday)
			"2027-03-26", // Good Friday (Friday)
			"2027-05-31", // Memorial Day (Monday)
			"2027-07-05", // Independence Day observed (Sunday Jul 4 -> Monday Jul 5)
			"2027-09-06", // Labor Day (Monday)
			"2027-11-25", // Thanksgiving Day (Thursday)
			"2027-11-26", // Day after Thanksgiving (Friday)
			"2027-12-24", // Christmas Eve (Friday)
			"2027-12-27", // Christmas Day observed (Saturday Dec 25 -> Monday Dec 27)
			"2027-12-31", // 2028 New Year's Day observed (Saturday Jan 1, 2028 -> Friday Dec 31, 2027)
		}, holidays2027)
		assert.NotContains(t, holidays2027, "2027-01-18", "Martin Luther King Jr. Day must not be excluded as a PPL TOU holiday")
		assert.NotContains(t, holidays2027, "2027-12-25")
	})

	t.Run("Christmas Weekend Edge Cases", func(t *testing.T) {
		// 2028: Dec 24 is Sunday -> Friday Dec 22; Dec 25 is Monday -> Monday Dec 25
		eve2028, day2028 := pplChristmasHolidays(2028)
		assert.Equal(t, "2028-12-22", eve2028.Format("2006-01-02"))
		assert.Equal(t, "2028-12-25", day2028.Format("2006-01-02"))

		// 2033: Dec 24 is Saturday -> Friday Dec 23; Dec 25 is Sunday -> Monday Dec 26
		eve2033, day2033 := pplChristmasHolidays(2033)
		assert.Equal(t, "2033-12-23", eve2033.Format("2006-01-02"))
		assert.Equal(t, "2033-12-26", day2033.Format("2006-01-02"))
	})
}

func TestPPLPeriods(t *testing.T) {
	t.Run("Rate RS Flat Windows Across 2026 and 2027", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "ppl",
			UtilityRate:     "ppl_rs",
		})
		require.NoError(t, err)

		periods, err := u.GetPeriods(context.Background())
		require.NoError(t, err)
		assert.Empty(t, periods)

		t.Run("Jan to May 2026 Fallback Window", func(t *testing.T) {
			p, err := u.priceForTime(time.Date(2026, time.February, 18, 17, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.19110, p.DollarsPerKWH, 1e-6)
			assert.False(t, p.SeparateGenerationCredit)
			assert.False(t, p.SeparateBatteryGenerationCredit)
			assert.Zero(t, p.GridUseDollarsPerKWH)
		})

		t.Run("June 2026 Window", func(t *testing.T) {
			p, err := u.priceForTime(time.Date(2026, time.June, 15, 15, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.19304, p.DollarsPerKWH, 1e-6)
			assert.False(t, p.SeparateGenerationCredit)
		})

		t.Run("July to September 2026 Supplement 2 Window", func(t *testing.T) {
			p, err := u.priceForTime(time.Date(2026, time.August, 12, 15, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.19236, p.DollarsPerKWH, 1e-6)
			assert.False(t, p.SeparateGenerationCredit)
		})

		t.Run("October to November 2026 Supplement 3 Distribution Step", func(t *testing.T) {
			pSepEnd, err := u.priceForTime(time.Date(2026, time.September, 30, 23, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.19236, pSepEnd.DollarsPerKWH, 1e-6)

			pOctStart, err := u.priceForTime(time.Date(2026, time.October, 1, 0, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.19254, pOctStart.DollarsPerKWH, 1e-6)

			pNovEnd, err := u.priceForTime(time.Date(2026, time.November, 30, 23, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.19254, pNovEnd.DollarsPerKWH, 1e-6)
		})

		t.Run("December 2026 Supplement 5 GSC-1 and Supplement 6 TSC", func(t *testing.T) {
			pDecStart, err := u.priceForTime(time.Date(2026, time.December, 1, 0, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.20603, pDecStart.DollarsPerKWH, 1e-6)
			assert.False(t, pDecStart.SeparateGenerationCredit)

			pDecEnd, err := u.priceForTime(time.Date(2026, time.December, 31, 23, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.20603, pDecEnd.DollarsPerKWH, 1e-6)
		})

		t.Run("2027 Supplement 7 SDER and Supplement 8 USR Distribution Step", func(t *testing.T) {
			pJanStart, err := u.priceForTime(time.Date(2027, time.January, 1, 0, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.21381, pJanStart.DollarsPerKWH, 1e-6)
			assert.False(t, pJanStart.SeparateGenerationCredit)

			pSpring2027, err := u.priceForTime(time.Date(2027, time.March, 15, 17, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.21381, pSpring2027.DollarsPerKWH, 1e-6)

			pSummer2027, err := u.priceForTime(time.Date(2027, time.July, 15, 15, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.21381, pSummer2027.DollarsPerKWH, 1e-6)

			pDec2027, err := u.priceForTime(time.Date(2027, time.December, 31, 23, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.21381, pDec2027.DollarsPerKWH, 1e-6)
		})
	})

	t.Run("Rate RS TOU Windows Peak Hours and Holidays Across 2026 and 2027", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "ppl",
			UtilityRate:     "ppl_tou",
		})
		require.NoError(t, err)

		periods, err := u.GetPeriods(context.Background())
		require.NoError(t, err)
		require.NotEmpty(t, periods)
		assert.True(t, namedPeriodsCoverDay(periods, time.Date(2026, time.November, 28, 12, 0, 0, 0, etLocation)))
		assert.True(t, namedPeriodsCoverDay(periods, time.Date(2027, time.July, 15, 12, 0, 0, 0, etLocation)))

		t.Run("Jan to May 2026 Winter Peak 16 to 20 and MLK Weekday On-Peak", func(t *testing.T) {
			// MLK Day (Monday, Jan 19, 2026) is NOT a PPL TOU holiday -> 17:00 is On-Peak ($0.20143/kWh)
			pMLKPeak, err := u.priceForTime(time.Date(2026, time.January, 19, 17, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.20143, pMLKPeak.DollarsPerKWH, 1e-6)
			assert.False(t, pMLKPeak.SeparateGenerationCredit)

			// Regular winter weekday (Wednesday, Feb 18, 2026):
			// 15:00 is Off-Peak ($0.18144), 16:00-19:59 is On-Peak ($0.20143), 20:00 is Off-Peak ($0.18144)
			pBefore, err := u.priceForTime(time.Date(2026, time.February, 18, 15, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.18144, pBefore.DollarsPerKWH, 1e-6)

			pPeakStart, err := u.priceForTime(time.Date(2026, time.February, 18, 16, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.20143, pPeakStart.DollarsPerKWH, 1e-6)

			pPeakEnd, err := u.priceForTime(time.Date(2026, time.February, 18, 19, 30, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.20143, pPeakEnd.DollarsPerKWH, 1e-6)

			pAfter, err := u.priceForTime(time.Date(2026, time.February, 18, 20, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.18144, pAfter.DollarsPerKWH, 1e-6)

			// Presidents' Day (Monday, Feb 16, 2026) and Good Friday (Friday, Apr 3, 2026) -> Off-Peak
			pPres, err := u.priceForTime(time.Date(2026, time.February, 16, 17, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.18144, pPres.DollarsPerKWH, 1e-6)

			pGoodFri, err := u.priceForTime(time.Date(2026, time.April, 3, 17, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.18144, pGoodFri.DollarsPerKWH, 1e-6)
		})

		t.Run("June 2026 Summer Peak 14 to 18", func(t *testing.T) {
			// Monday, June 15, 2026: 13:00 Off-Peak ($0.18361), 14:00-17:59 On-Peak ($0.23790), 18:00 Off-Peak ($0.18361)
			pBefore, err := u.priceForTime(time.Date(2026, time.June, 15, 13, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.18361, pBefore.DollarsPerKWH, 1e-6)

			pPeak, err := u.priceForTime(time.Date(2026, time.June, 15, 14, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.23790, pPeak.DollarsPerKWH, 1e-6)

			pAfter, err := u.priceForTime(time.Date(2026, time.June, 15, 18, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.18361, pAfter.DollarsPerKWH, 1e-6)

			// Saturday, June 20, 2026 at 15:00 -> Off-Peak
			pSat, err := u.priceForTime(time.Date(2026, time.June, 20, 15, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.18361, pSat.DollarsPerKWH, 1e-6)
		})

		t.Run("July to September 2026 Supplement 2 and Observed July 4 Holiday", func(t *testing.T) {
			// Wednesday, Jul 15, 2026: 15:00 On-Peak ($0.23699), 10:00 Off-Peak ($0.18297)
			pPeak, err := u.priceForTime(time.Date(2026, time.July, 15, 15, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.23699, pPeak.DollarsPerKWH, 1e-6)

			pOffPeak, err := u.priceForTime(time.Date(2026, time.July, 15, 10, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.18297, pOffPeak.DollarsPerKWH, 1e-6)

			// Observed Independence Day (Friday, Jul 3, 2026 at 15:00) -> Off-Peak ($0.18297)
			pJul3, err := u.priceForTime(time.Date(2026, time.July, 3, 15, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.18297, pJul3.DollarsPerKWH, 1e-6)
		})

		t.Run("October to November 2026 Supplement 3 and Thanksgiving Holidays", func(t *testing.T) {
			// Wednesday, Nov 18, 2026: 15:00 On-Peak ($0.23717), 19:00 Off-Peak ($0.18315)
			pPeak, err := u.priceForTime(time.Date(2026, time.November, 18, 15, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.23717, pPeak.DollarsPerKWH, 1e-6)

			pOffPeak, err := u.priceForTime(time.Date(2026, time.November, 18, 19, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.18315, pOffPeak.DollarsPerKWH, 1e-6)

			// Thanksgiving (Thursday, Nov 26, 2026) and Day after Thanksgiving (Friday, Nov 27, 2026) -> Off-Peak
			pThanksgiving, err := u.priceForTime(time.Date(2026, time.November, 26, 15, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.18315, pThanksgiving.DollarsPerKWH, 1e-6)

			pBlackFriday, err := u.priceForTime(time.Date(2026, time.November, 27, 15, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.18315, pBlackFriday.DollarsPerKWH, 1e-6)
		})

		t.Run("December 2026 and Jan to May 2027 Winter TOU", func(t *testing.T) {
			// Tuesday, Dec 1, 2026: 15:00 Off-Peak ($0.19611), 17:00 On-Peak ($0.22003)
			pDecOff, err := u.priceForTime(time.Date(2026, time.December, 1, 15, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.19611, pDecOff.DollarsPerKWH, 1e-6)

			pDecPeak, err := u.priceForTime(time.Date(2026, time.December, 1, 17, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.22003, pDecPeak.DollarsPerKWH, 1e-6)

			// Christmas Eve (Thursday, Dec 24, 2026) and Christmas Day (Friday, Dec 25, 2026) -> Off-Peak
			pXmasEve, err := u.priceForTime(time.Date(2026, time.December, 24, 17, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.19611, pXmasEve.DollarsPerKWH, 1e-6)

			pXmasDay, err := u.priceForTime(time.Date(2026, time.December, 25, 17, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.19611, pXmasDay.DollarsPerKWH, 1e-6)

			// Jan 1, 2027 midnight boundary: Dec 31 23:00 stays $0.19611, Jan 1 00:00 steps to $0.20389
			pDecEnd, err := u.priceForTime(time.Date(2026, time.December, 31, 23, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.19611, pDecEnd.DollarsPerKWH, 1e-6)

			pJanStart, err := u.priceForTime(time.Date(2027, time.January, 1, 0, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.20389, pJanStart.DollarsPerKWH, 1e-6)

			// New Year's Day (Friday, Jan 1, 2027 at 17:00) is a PPL TOU holiday -> Off-Peak ($0.20389)
			pNewYears2027, err := u.priceForTime(time.Date(2027, time.January, 1, 17, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.20389, pNewYears2027.DollarsPerKWH, 1e-6)

			// Wednesday, Mar 17, 2027: 17:00 On-Peak ($0.22781), 14:00 Off-Peak ($0.20389)
			pMarPeak, err := u.priceForTime(time.Date(2027, time.March, 17, 17, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.22781, pMarPeak.DollarsPerKWH, 1e-6)

			pMarOff, err := u.priceForTime(time.Date(2027, time.March, 17, 14, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.20389, pMarOff.DollarsPerKWH, 1e-6)
		})

		t.Run("June to November 2027 Summer TOU and December 2027 Holiday Shifts", func(t *testing.T) {
			// Wednesday, Jul 14, 2027: 15:00 On-Peak ($0.25464), 19:00 Off-Peak ($0.20062)
			pSumPeak, err := u.priceForTime(time.Date(2027, time.July, 14, 15, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.25464, pSumPeak.DollarsPerKWH, 1e-6)

			pSumOff, err := u.priceForTime(time.Date(2027, time.July, 14, 19, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.20062, pSumOff.DollarsPerKWH, 1e-6)

			// Observed Independence Day (Monday, Jul 5, 2027 at 15:00) -> Off-Peak ($0.20062)
			pJul5, err := u.priceForTime(time.Date(2027, time.July, 5, 15, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.20062, pJul5.DollarsPerKWH, 1e-6)

			// December 2027: regular Tuesday Dec 14 at 17:00 is On-Peak ($0.22781)
			pDec2027Peak, err := u.priceForTime(time.Date(2027, time.December, 14, 17, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.22781, pDec2027Peak.DollarsPerKWH, 1e-6)

			// Friday Dec 24 (Christmas Eve), Monday Dec 27 (Christmas Day observed), and Friday Dec 31 (2028 New Year's Day observed) -> Off-Peak ($0.20389)
			pEve2027, err := u.priceForTime(time.Date(2027, time.December, 24, 17, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.20389, pEve2027.DollarsPerKWH, 1e-6)

			pXmasObs2027, err := u.priceForTime(time.Date(2027, time.December, 27, 17, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.20389, pXmasObs2027.DollarsPerKWH, 1e-6)

			pNYObs2027, err := u.priceForTime(time.Date(2027, time.December, 31, 17, 0, 0, 0, etLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.20389, pNYObs2027.DollarsPerKWH, 1e-6)
		})

		t.Run("DST Transitions and Forward Continuity", func(t *testing.T) {
			ctx := context.Background()

			// Spring-forward DST day in America/New_York (Sunday, March 8, 2026: 23 hours)
			springPrices, err := u.GetConfirmedPrices(
				ctx,
				time.Date(2026, time.March, 8, 0, 0, 0, 0, etLocation),
				time.Date(2026, time.March, 9, 0, 0, 0, 0, etLocation),
			)
			require.NoError(t, err)
			if assert.Len(t, springPrices, 23) {
				for _, sp := range springPrices {
					assert.False(t, sp.SeparateGenerationCredit)
					assert.InDelta(t, 0.18144, sp.DollarsPerKWH, 1e-6)
				}
			}

			// Fall-back DST day in America/New_York (Sunday, November 1, 2026: 25 hours)
			fallPrices, err := u.GetConfirmedPrices(
				ctx,
				time.Date(2026, time.November, 1, 0, 0, 0, 0, etLocation),
				time.Date(2026, time.November, 2, 0, 0, 0, 0, etLocation),
			)
			require.NoError(t, err)
			if assert.Len(t, fallPrices, 25) {
				for _, fp := range fallPrices {
					assert.False(t, fp.SeparateGenerationCredit)
					assert.InDelta(t, 0.18315, fp.DollarsPerKWH, 1e-6)
				}
			}

			// Dec 1, 2026 midnight boundary transition (Nov 30 23:00 -> Dec 1 00:00)
			boundaryPrices, err := u.GetConfirmedPrices(
				ctx,
				time.Date(2026, time.November, 30, 23, 0, 0, 0, etLocation),
				time.Date(2026, time.December, 1, 1, 0, 0, 0, etLocation),
			)
			require.NoError(t, err)
			if assert.Len(t, boundaryPrices, 2) {
				assert.InDelta(t, 0.18315, boundaryPrices[0].DollarsPerKWH, 1e-6)
				assert.InDelta(t, 0.19611, boundaryPrices[1].DollarsPerKWH, 1e-6)
			}

			// 180-day forward continuity across [2026-11-28, 2027-05-27]
			forwardStart := time.Date(2026, time.November, 28, 0, 0, 0, 0, etLocation)
			forwardPrices, err := u.GetConfirmedPrices(ctx, forwardStart, forwardStart.AddDate(0, 0, 180))
			require.NoError(t, err)
			assert.NotEmpty(t, forwardPrices)
		})
	})

	t.Run("Prior Year Fallback and Unknown Plan Panic", func(t *testing.T) {
		periods2025 := pplPeriods("ppl_rs", types.UtilityRateOptions{}, []int{2025})
		if assert.Len(t, periods2025, 3) {
			assert.InDelta(t, 0.19110, periods2025[0].DollarsPerKWH, 1e-6)
		}

		assert.PanicsWithValue(t, "unknown ppl plan: invalid", func() {
			pplPeriods("invalid", types.UtilityRateOptions{}, []int{2026})
		})
	})
}
