package utility

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetTECOHolidays(t *testing.T) {
	t.Run("2026 observed holidays and Saturday July 4 shift", func(t *testing.T) {
		holidays := getTECOHolidays(2026)
		assert.Equal(t, []string{
			"2026-01-01", // New Year's Day (Thu)
			"2026-05-25", // Memorial Day (Mon)
			"2026-07-03", // Independence Day (Sat Jul 4 -> observed Fri Jul 3)
			"2026-09-07", // Labor Day (Mon)
			"2026-11-26", // Thanksgiving Day (Thu)
			"2026-12-25", // Christmas Day (Fri)
		}, holidays)
	})

	t.Run("2027 observed holidays include Sunday July 4, Saturday Christmas, and Saturday 2028 New Year shift", func(t *testing.T) {
		holidays := getTECOHolidays(2027)
		assert.Equal(t, []string{
			"2027-01-01", // New Year's Day (Fri)
			"2027-05-31", // Memorial Day (Mon)
			"2027-07-05", // Independence Day (Sun Jul 4 -> observed Mon Jul 5)
			"2027-09-06", // Labor Day (Mon)
			"2027-11-25", // Thanksgiving Day (Thu)
			"2027-12-24", // Christmas Day (Sat Dec 25 -> observed Fri Dec 24)
			"2027-12-31", // New Year's Day 2028 (Sat Jan 1, 2028 -> observed Fri Dec 31, 2027)
		}, holidays)
	})
}

func TestTECOUtilityInfo(t *testing.T) {
	t.Run("Registered in ListUtilities with hidden netMeteringCredits default true", func(t *testing.T) {
		m := Configured(nil)
		var found *types.UtilityProviderInfo
		for _, u := range m.ListUtilities() {
			if u.ID == "teco" {
				uCopy := u
				found = &uCopy
				break
			}
		}
		require.NotNil(t, found, "expected teco provider in ListUtilities")
		assert.Equal(t, "Tampa Electric (TECO)", found.Name)
		assert.False(t, found.Hidden)

		if assert.Len(t, found.Rates, 2) {
			assert.Equal(t, "teco_rs", found.Rates[0].ID)
			assert.Equal(t, "Residential Service (RS)", found.Rates[0].Name)
			assert.Equal(t, "teco_rsvp1", found.Rates[1].ID)
			assert.Equal(t, "Residential Variable Pricing (RSVP-1 / Energy Planner)", found.Rates[1].Name)

			for _, rate := range found.Rates {
				if assert.Len(t, rate.Options, 1) {
					opt := rate.Options[0]
					assert.Equal(t, "netMeteringCredits", opt.Field)
					assert.Equal(t, types.UtilityOptionTypeSwitch, opt.Type)
					assert.Equal(t, true, opt.Default)
					assert.True(t, opt.Hidden)
				}
			}
		}
	})

	t.Run("Map.Site resolves teco_rs and teco_rsvp1", func(t *testing.T) {
		ctx := context.Background()
		m := Configured(nil)

		uRS, err := m.Site(ctx, "site-teco-rs", types.Settings{
			UtilityProvider: "teco",
			UtilityRate:     "teco_rs",
		})
		require.NoError(t, err)
		assert.NotNil(t, uRS)

		uRSVP1, err := m.Site(ctx, "site-teco-rsvp1", types.Settings{
			UtilityProvider: "teco",
			UtilityRate:     "teco_rsvp1",
		})
		require.NoError(t, err)
		assert.NotNil(t, uRSVP1)
	})
}

func TestTECOPeriods(t *testing.T) {
	t.Run("RS Flat Rate 2026 Storm Surcharge, Aug 2026 Transition, and 2027 Rates", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "teco",
			UtilityRate:     "teco_rs",
		})
		require.NoError(t, err)

		// Jan 1 - Jul 31, 2026: $0.15897/kWh (includes storm surcharge).
		pJan2026, err := u.priceForTime(time.Date(2026, time.January, 1, 0, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.15897, pJan2026.DollarsPerKWH, 1e-6)
		assert.False(t, pJan2026.SeparateGenerationCredit)
		assert.Zero(t, pJan2026.GridUseDollarsPerKWH)

		pJul31, err := u.priceForTime(time.Date(2026, time.July, 31, 23, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.15897, pJul31.DollarsPerKWH, 1e-6)

		// Exact clip boundary at 2026-08-01T00:00:00 ET -> $0.13902/kWh.
		pAug1, err := u.priceForTime(time.Date(2026, time.August, 1, 0, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.13902, pAug1.DollarsPerKWH, 1e-6)
		assert.False(t, pAug1.SeparateGenerationCredit)
		assert.Zero(t, pAug1.GridUseDollarsPerKWH)

		pDec31, err := u.priceForTime(time.Date(2026, time.December, 31, 23, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.13902, pDec31.DollarsPerKWH, 1e-6)

		// 2027-01-01..2027-12-31: $0.13683/kWh.
		pJan2027, err := u.priceForTime(time.Date(2027, time.January, 1, 0, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.13683, pJan2027.DollarsPerKWH, 1e-6)
		assert.False(t, pJan2027.SeparateGenerationCredit)
		assert.Zero(t, pJan2027.GridUseDollarsPerKWH)

		pDec2027, err := u.priceForTime(time.Date(2027, time.December, 31, 23, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.13683, pDec2027.DollarsPerKWH, 1e-6)

		// Flat rate should return no named TOU periods.
		periods, err := u.GetPeriods(context.Background())
		require.NoError(t, err)
		assert.Empty(t, periods)
	})

	t.Run("RSVP-1 Named Periods Cover 24 Hours", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "teco",
			UtilityRate:     "teco_rsvp1",
		})
		require.NoError(t, err)

		periods, err := u.GetPeriods(context.Background())
		require.NoError(t, err)
		names := make(map[string]bool)
		for _, p := range periods {
			names[p.Name] = true
		}
		assert.True(t, names["P1"])
		assert.True(t, names["P2"])
		assert.True(t, names["P3"])
		assert.True(t, namedPeriodsCoverDay(periods, time.Date(2026, time.January, 15, 0, 0, 0, 0, etLocation)))
		assert.True(t, namedPeriodsCoverDay(periods, time.Date(2026, time.July, 15, 0, 0, 0, 0, etLocation)))
		assert.True(t, namedPeriodsCoverDay(periods, time.Date(2026, time.August, 15, 0, 0, 0, 0, etLocation)))
		assert.True(t, namedPeriodsCoverDay(periods, time.Date(2027, time.January, 15, 0, 0, 0, 0, etLocation)))
		assert.True(t, namedPeriodsCoverDay(periods, time.Date(2027, time.July, 15, 0, 0, 0, 0, etLocation)))
		assert.True(t, namedPeriodsCoverDay(periods, time.Date(2027, time.December, 31, 0, 0, 0, 0, etLocation)))
	})

	t.Run("RSVP-1 2026 Jan-Jul Storm Surcharge Window (Winter and Summer)", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "teco",
			UtilityRate:     "teco_rsvp1",
		})
		require.NoError(t, err)

		// --- Winter Weekday (Thursday, Feb 12, 2026): P1 23-05, P2 05-06 & 10-23, P3 06-10 ---
		pWinterP1Early, err := u.priceForTime(time.Date(2026, time.February, 12, 4, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.13039, pWinterP1Early.DollarsPerKWH, 1e-6)
		assert.False(t, pWinterP1Early.SeparateGenerationCredit)
		assert.Zero(t, pWinterP1Early.GridUseDollarsPerKWH)

		// Winter weekday 05:00-06:00 is P2 (ends P1 at 05:00 on weekdays).
		pWinterWeekday5AM, err := u.priceForTime(time.Date(2026, time.February, 12, 5, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.15096, pWinterWeekday5AM.DollarsPerKWH, 1e-6)

		pWinterWeekdayP3, err := u.priceForTime(time.Date(2026, time.February, 12, 7, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.23855, pWinterWeekdayP3.DollarsPerKWH, 1e-6)
		assert.False(t, pWinterWeekdayP3.SeparateGenerationCredit)
		assert.Zero(t, pWinterWeekdayP3.GridUseDollarsPerKWH)

		pWinterWeekdayP2Midday, err := u.priceForTime(time.Date(2026, time.February, 12, 12, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.15096, pWinterWeekdayP2Midday.DollarsPerKWH, 1e-6)

		pWinterWeekdayP1Late, err := u.priceForTime(time.Date(2026, time.February, 12, 23, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.13039, pWinterWeekdayP1Late.DollarsPerKWH, 1e-6)

		// --- Winter Weekend (Saturday, Feb 14, 2026): P1 23-06, P2 06-23 ---
		// Winter weekend 05:00-06:00 is P1 (ends P1 at 06:00 on weekends).
		pWinterWeekend5AM, err := u.priceForTime(time.Date(2026, time.February, 14, 5, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.13039, pWinterWeekend5AM.DollarsPerKWH, 1e-6)

		pWinterWeekend8AM, err := u.priceForTime(time.Date(2026, time.February, 14, 8, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.15096, pWinterWeekend8AM.DollarsPerKWH, 1e-6)

		// --- Summer Weekday (Wednesday, Jul 15, 2026): P1 23-06, P2 06-13 & 18-23, P3 13-18 ---
		pSummerP1, err := u.priceForTime(time.Date(2026, time.July, 15, 5, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.13039, pSummerP1.DollarsPerKWH, 1e-6)

		pSummerP2Morning, err := u.priceForTime(time.Date(2026, time.July, 15, 10, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.15096, pSummerP2Morning.DollarsPerKWH, 1e-6)

		pSummerP3, err := u.priceForTime(time.Date(2026, time.July, 15, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.23855, pSummerP3.DollarsPerKWH, 1e-6)

		pSummerP2Evening, err := u.priceForTime(time.Date(2026, time.July, 15, 18, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.15096, pSummerP2Evening.DollarsPerKWH, 1e-6)

		// --- Summer Observed Holiday (Friday, Jul 3, 2026): P1 23-06, P2 06-23 (no P3) ---
		pHolidayAfternoon, err := u.priceForTime(time.Date(2026, time.July, 3, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.15096, pHolidayAfternoon.DollarsPerKWH, 1e-6)
	})

	t.Run("RSVP-1 2026 Aug-Dec Post-Storm Surcharge Window", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "teco",
			UtilityRate:     "teco_rsvp1",
		})
		require.NoError(t, err)

		// Exact clip boundary at 2026-08-01T00:00:00 ET (Saturday -> P1 $0.11044/kWh).
		pAug1Midnight, err := u.priceForTime(time.Date(2026, time.August, 1, 0, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.11044, pAug1Midnight.DollarsPerKWH, 1e-6)

		// Summer weekday (Monday, Aug 3, 2026): P1 $0.11044, P2 $0.13101, P3 $0.21860.
		pAugP1, err := u.priceForTime(time.Date(2026, time.August, 3, 5, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.11044, pAugP1.DollarsPerKWH, 1e-6)

		pAugP2, err := u.priceForTime(time.Date(2026, time.August, 3, 12, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.13101, pAugP2.DollarsPerKWH, 1e-6)

		pAugP3, err := u.priceForTime(time.Date(2026, time.August, 3, 14, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.21860, pAugP3.DollarsPerKWH, 1e-6)

		// Winter weekday (Tuesday, Nov 10, 2026): P3 06-10 -> $0.21860, P2 05-06 -> $0.13101.
		pNovP2, err := u.priceForTime(time.Date(2026, time.November, 10, 5, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.13101, pNovP2.DollarsPerKWH, 1e-6)

		pNovP3, err := u.priceForTime(time.Date(2026, time.November, 10, 8, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.21860, pNovP3.DollarsPerKWH, 1e-6)
	})

	t.Run("RSVP-1 2027 Rates and Shifted New Year Holiday on 2027-12-31", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "teco",
			UtilityRate:     "teco_rsvp1",
		})
		require.NoError(t, err)

		// Winter weekday (Wednesday, Jan 13, 2027): P1 $0.11584, P2 $0.12959, P3 $0.20217.
		p2027P1, err := u.priceForTime(time.Date(2027, time.January, 13, 4, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.11584, p2027P1.DollarsPerKWH, 1e-6)

		p2027P2Early, err := u.priceForTime(time.Date(2027, time.January, 13, 5, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12959, p2027P2Early.DollarsPerKWH, 1e-6)

		p2027P3, err := u.priceForTime(time.Date(2027, time.January, 13, 8, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.20217, p2027P3.DollarsPerKWH, 1e-6)

		// Summer weekday (Wednesday, Jul 14, 2027): P3 13:00-18:00 -> $0.20217.
		p2027SummerP3, err := u.priceForTime(time.Date(2027, time.July, 14, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.20217, p2027SummerP3.DollarsPerKWH, 1e-6)

		// Summer observed holiday (Monday, Jul 5, 2027): P2 at 15:00 -> $0.12959.
		p2027Jul5, err := u.priceForTime(time.Date(2027, time.July, 5, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12959, p2027Jul5.DollarsPerKWH, 1e-6)

		// Friday, Dec 31, 2027 (observed New Year's Day 2028): holiday schedule applies!
		// 05:00-06:00 is P1 ($0.11584) and 08:00-09:00 is P2 ($0.12959, not P3).
		pDec31At5AM, err := u.priceForTime(time.Date(2027, time.December, 31, 5, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.11584, pDec31At5AM.DollarsPerKWH, 1e-6)

		pDec31At8AM, err := u.priceForTime(time.Date(2027, time.December, 31, 8, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12959, pDec31At8AM.DollarsPerKWH, 1e-6)
	})

	t.Run("RSVP-1 DST Transitions in Eastern Time", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "teco",
			UtilityRate:     "teco_rsvp1",
		})
		require.NoError(t, err)

		// Spring forward: Sunday, March 8, 2026 (01:00 EST -> 03:00 EDT; weekend P1 23-06, P2 06-23).
		pSpringBefore, err := u.priceForTime(time.Date(2026, time.March, 8, 1, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.13039, pSpringBefore.DollarsPerKWH, 1e-6)

		pSpringAfter, err := u.priceForTime(time.Date(2026, time.March, 8, 3, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.13039, pSpringAfter.DollarsPerKWH, 1e-6)

		pSpringP2, err := u.priceForTime(time.Date(2026, time.March, 8, 6, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.15096, pSpringP2.DollarsPerKWH, 1e-6)

		// Fall back: Sunday, November 1, 2026 (01:00 EDT & 01:00 EST; weekend P1 23-06, P2 06-23).
		fallBackStart := time.Date(2026, time.November, 1, 4, 0, 0, 0, time.UTC) // 00:00 EDT
		for offset := range 8 {
			ts := fallBackStart.Add(time.Duration(offset) * time.Hour).In(etLocation)
			p, err := u.priceForTime(ts)
			require.NoError(t, err)
			if ts.Hour() < 6 {
				assert.InDelta(t, 0.11044, p.DollarsPerKWH, 1e-6)
			} else {
				assert.InDelta(t, 0.13101, p.DollarsPerKWH, 1e-6)
			}
		}
	})
}
