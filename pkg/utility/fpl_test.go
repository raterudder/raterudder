package utility

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFPLHolidays(t *testing.T) {
	t.Run("Independence Day observed shifts", func(t *testing.T) {
		// 2026 July 4th is Saturday -> observed Friday July 3rd
		holidays2026 := getFPLHolidays(2026)
		if assert.Contains(t, holidays2026, "2026-07-03") {
			assert.NotContains(t, holidays2026, "2026-07-04")
		}

		// 2027 July 4th is Sunday -> observed Monday July 5th
		holidays2027 := getFPLHolidays(2027)
		if assert.Contains(t, holidays2027, "2027-07-05") {
			assert.NotContains(t, holidays2027, "2027-07-04")
		}

		// 2025 July 4th is Friday -> remains Friday July 4th
		holidays2025 := getFPLHolidays(2025)
		assert.Contains(t, holidays2025, "2025-07-04")
	})

	t.Run("Labor Day first Monday in September", func(t *testing.T) {
		// 2026 Labor Day is Sep 7
		holidays2026 := getFPLHolidays(2026)
		assert.Contains(t, holidays2026, "2026-09-07")

		// 2027 Labor Day is Sep 6
		holidays2027 := getFPLHolidays(2027)
		assert.Contains(t, holidays2027, "2027-09-06")
	})
}

func TestFPLRates(t *testing.T) {
	u := &genericTOU{}

	t.Run("RS-1 Flat Rate 2026 Standard Months", func(t *testing.T) {
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "fpl",
			UtilityRate:     "fpl_rs1",
		})
		require.NoError(t, err)

		// Standard 2026 months (Jan-Aug, Oct-Dec) should be $0.12298/kWh.
		p, err := u.priceForTime(time.Date(2026, time.July, 15, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12298, p.DollarsPerKWH, 1e-6)

		p2, err := u.priceForTime(time.Date(2026, time.October, 1, 0, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12298, p2.DollarsPerKWH, 1e-6)

		p3, err := u.priceForTime(time.Date(2026, time.December, 15, 2, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12298, p3.DollarsPerKWH, 1e-6)

		periods, err := u.GetPeriods(context.Background())
		require.NoError(t, err)
		assert.Empty(t, periods)
	})

	t.Run("RS-1 September 2026 Storm Refund", func(t *testing.T) {
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "fpl",
			UtilityRate:     "fpl_rs1",
		})
		require.NoError(t, err)

		// September 2026 applies -$0.00797/kWh storm refund -> $0.11501/kWh.
		pStart, err := u.priceForTime(time.Date(2026, time.September, 1, 0, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.11501, pStart.DollarsPerKWH, 1e-6)

		pEnd, err := u.priceForTime(time.Date(2026, time.September, 30, 23, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.11501, pEnd.DollarsPerKWH, 1e-6)
	})

	t.Run("RS-1 2027 Finalized Windows", func(t *testing.T) {
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "fpl",
			UtilityRate:     "fpl_rs1",
		})
		require.NoError(t, err)

		// January 2027: $0.12701/kWh.
		pJan, err := u.priceForTime(time.Date(2027, time.January, 15, 12, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12701, pJan.DollarsPerKWH, 1e-6)

		// February-July 2027 (SoBRA Tranche A): $0.12739/kWh.
		pFeb, err := u.priceForTime(time.Date(2027, time.February, 1, 0, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12739, pFeb.DollarsPerKWH, 1e-6)

		pJul, err := u.priceForTime(time.Date(2027, time.July, 31, 23, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12739, pJul.DollarsPerKWH, 1e-6)

		// August-December 2027 (SoBRA Tranche B): $0.12778/kWh.
		pAug, err := u.priceForTime(time.Date(2027, time.August, 1, 0, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12778, pAug.DollarsPerKWH, 1e-6)

		pDec, err := u.priceForTime(time.Date(2027, time.December, 31, 23, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.12778, pDec.DollarsPerKWH, 1e-6)
	})

	t.Run("RTR-1 TOU Rate 2026 Standard Months", func(t *testing.T) {
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "fpl",
			UtilityRate:     "fpl_rtr1",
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

		// --- Summer (April 1 - August 31 & October 1 - October 31) ---
		// 1. Summer weekday On-Peak (Wednesday, July 15, 2026 at 3:00 PM) -> 26.934¢
		p, err := u.priceForTime(time.Date(2026, time.July, 15, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.26934, p.DollarsPerKWH, 1e-6)

		// 2. Summer weekday Off-Peak (Wednesday, July 15, 2026 at 10:00 AM) -> 6.043¢
		p, err = u.priceForTime(time.Date(2026, time.July, 15, 10, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.06043, p.DollarsPerKWH, 1e-6)

		// 3. Summer weekend Off-Peak (Saturday, July 18, 2026 at 3:00 PM) -> 6.043¢
		p, err = u.priceForTime(time.Date(2026, time.July, 18, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.06043, p.DollarsPerKWH, 1e-6)

		// 4. Summer Holiday Off-Peak (Independence Day observed Friday, Jul 3, 2026 at 3:00 PM) -> 6.043¢
		p, err = u.priceForTime(time.Date(2026, time.July, 3, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.06043, p.DollarsPerKWH, 1e-6)

		// 5. October Summer weekday On-Peak (Thursday, Oct 15, 2026 at 3:00 PM) -> 26.934¢
		p, err = u.priceForTime(time.Date(2026, time.October, 15, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.26934, p.DollarsPerKWH, 1e-6)

		// --- Winter (January 1 - March 31 & November 1 - December 31) ---
		// 6. Winter weekday Morning On-Peak (Tuesday, Dec 15, 2026 at 8:00 AM) -> 26.934¢
		p, err = u.priceForTime(time.Date(2026, time.December, 15, 8, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.26934, p.DollarsPerKWH, 1e-6)

		// 7. Winter weekday Evening On-Peak (Tuesday, Dec 15, 2026 at 8:00 PM / 20:00) -> 26.934¢
		p, err = u.priceForTime(time.Date(2026, time.December, 15, 20, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.26934, p.DollarsPerKWH, 1e-6)

		// 8. Winter weekday Off-Peak (Tuesday, Dec 15, 2026 at 12:00 PM) -> 6.043¢
		p, err = u.priceForTime(time.Date(2026, time.December, 15, 12, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.06043, p.DollarsPerKWH, 1e-6)

		// 9. Winter weekend Off-Peak (Saturday, Dec 19, 2026 at 8:00 AM) -> 6.043¢
		p, err = u.priceForTime(time.Date(2026, time.December, 19, 8, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.06043, p.DollarsPerKWH, 1e-6)

		// 10. Winter Holiday Off-Peak (Christmas Day Friday, Dec 25, 2026 at 8:00 AM) -> 6.043¢
		p, err = u.priceForTime(time.Date(2026, time.December, 25, 8, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.06043, p.DollarsPerKWH, 1e-6)
	})

	t.Run("RTR-1 September 2026 Storm Refund", func(t *testing.T) {
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "fpl",
			UtilityRate:     "fpl_rtr1",
		})
		require.NoError(t, err)

		// Summer weekday On-Peak (Wednesday, Sep 9, 2026 at 3:00 PM) -> 26.137¢
		p, err := u.priceForTime(time.Date(2026, time.September, 9, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.26137, p.DollarsPerKWH, 1e-6)

		// Summer weekday Off-Peak (Wednesday, Sep 9, 2026 at 10:00 AM) -> 5.246¢
		p, err = u.priceForTime(time.Date(2026, time.September, 9, 10, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.05246, p.DollarsPerKWH, 1e-6)

		// Summer Holiday Off-Peak (Labor Day Monday, Sep 7, 2026 at 3:00 PM) -> 5.246¢
		p, err = u.priceForTime(time.Date(2026, time.September, 7, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.05246, p.DollarsPerKWH, 1e-6)
	})

	t.Run("RTR-1 2027 January Window", func(t *testing.T) {
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "fpl",
			UtilityRate:     "fpl_rtr1",
		})
		require.NoError(t, err)

		// Winter weekday Morning On-Peak (Wednesday, Jan 13, 2027 at 8:00 AM) -> 28.195¢
		p, err := u.priceForTime(time.Date(2027, time.January, 13, 8, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.28195, p.DollarsPerKWH, 1e-6)

		// Winter weekday Evening On-Peak (Wednesday, Jan 13, 2027 at 7:00 PM) -> 28.195¢
		p, err = u.priceForTime(time.Date(2027, time.January, 13, 19, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.28195, p.DollarsPerKWH, 1e-6)

		// Winter weekday Off-Peak (Wednesday, Jan 13, 2027 at 12:00 PM) -> 6.080¢
		p, err = u.priceForTime(time.Date(2027, time.January, 13, 12, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.06080, p.DollarsPerKWH, 1e-6)

		// Winter Holiday Off-Peak (New Year's Day Friday, Jan 1, 2027 at 8:00 AM) -> 6.080¢
		p, err = u.priceForTime(time.Date(2027, time.January, 1, 8, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.06080, p.DollarsPerKWH, 1e-6)
	})

	t.Run("RTR-1 2027 SoBRA Tranche A Window", func(t *testing.T) {
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "fpl",
			UtilityRate:     "fpl_rtr1",
		})
		require.NoError(t, err)

		// Feb-Mar Winter weekday Morning On-Peak (Wednesday, Feb 10, 2027 at 8:00 AM) -> 28.345¢
		p, err := u.priceForTime(time.Date(2027, time.February, 10, 8, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.28345, p.DollarsPerKWH, 1e-6)

		// Feb-Mar Winter weekday Off-Peak (Wednesday, Feb 10, 2027 at 2:00 PM) -> 6.071¢
		p, err = u.priceForTime(time.Date(2027, time.February, 10, 14, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.06071, p.DollarsPerKWH, 1e-6)

		// Apr-Jul Summer weekday On-Peak (Wednesday, May 12, 2027 at 3:00 PM) -> 28.345¢
		p, err = u.priceForTime(time.Date(2027, time.May, 12, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.28345, p.DollarsPerKWH, 1e-6)

		// Apr-Jul Summer Holiday Off-Peak (Independence Day observed Monday, Jul 5, 2027 at 3:00 PM) -> 6.071¢
		p, err = u.priceForTime(time.Date(2027, time.July, 5, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.06071, p.DollarsPerKWH, 1e-6)
	})

	t.Run("RTR-1 2027 SoBRA Tranche B Window", func(t *testing.T) {
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "fpl",
			UtilityRate:     "fpl_rtr1",
		})
		require.NoError(t, err)

		// Aug-Oct Summer weekday On-Peak (Wednesday, Aug 18, 2027 at 3:00 PM) -> 28.491¢
		p, err := u.priceForTime(time.Date(2027, time.August, 18, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.28491, p.DollarsPerKWH, 1e-6)

		// Aug-Oct Summer Holiday Off-Peak (Labor Day Monday, Sep 6, 2027 at 3:00 PM) -> 6.063¢
		p, err = u.priceForTime(time.Date(2027, time.September, 6, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.06063, p.DollarsPerKWH, 1e-6)

		// Nov-Dec Winter weekday Evening On-Peak (Tuesday, Nov 16, 2027 at 7:00 PM) -> 28.491¢
		p, err = u.priceForTime(time.Date(2027, time.November, 16, 19, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.28491, p.DollarsPerKWH, 1e-6)

		// Nov-Dec Winter weekday Off-Peak (Tuesday, Nov 16, 2027 at 2:00 PM) -> 6.063¢
		p, err = u.priceForTime(time.Date(2027, time.November, 16, 14, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.06063, p.DollarsPerKWH, 1e-6)
	})

	t.Run("Post-2027 Carries SoBRA Tranche B Forward", func(t *testing.T) {
		rs1Periods := fplPeriods("fpl_rs1", types.UtilityRateOptions{}, []int{2028})
		if assert.Len(t, rs1Periods, 1) {
			assert.InDelta(t, 0.12778, rs1Periods[0].DollarsPerKWH, 1e-6)
			assert.Empty(t, rs1Periods[0].Name)
		}

		rtr1Periods := fplPeriods("fpl_rtr1", types.UtilityRateOptions{}, []int{2028})
		u2028 := &genericTOU{periods: rtr1Periods}

		// Summer weekday On-Peak (Wednesday, Jul 12, 2028 at 3:00 PM) -> 28.491¢
		pOn, err := u2028.priceForTime(time.Date(2028, time.July, 12, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.28491, pOn.DollarsPerKWH, 1e-6)

		// Winter weekday Off-Peak (Wednesday, Jan 12, 2028 at 2:00 PM) -> 6.063¢
		pOff, err := u2028.priceForTime(time.Date(2028, time.January, 12, 14, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.06063, pOff.DollarsPerKWH, 1e-6)
	})
}

func TestFPLMetadata(t *testing.T) {
	info := fplUtilityInfo()
	assert.Equal(t, "fpl", info.ID)
	assert.Equal(t, "Florida Power & Light (FPL)", info.Name)
	if assert.Len(t, info.Rates, 2) {
		assert.Equal(t, "fpl_rs1", info.Rates[0].ID)
		if assert.Len(t, info.Rates[0].Options, 1) {
			assert.Equal(t, "netMeteringCredits", info.Rates[0].Options[0].Field)
			assert.Equal(t, true, info.Rates[0].Options[0].Default)
			assert.True(t, info.Rates[0].Options[0].Hidden)
		}
		assert.Equal(t, "fpl_rtr1", info.Rates[1].ID)
		if assert.Len(t, info.Rates[1].Options, 1) {
			assert.Equal(t, "netMeteringCredits", info.Rates[1].Options[0].Field)
			assert.Equal(t, true, info.Rates[1].Options[0].Default)
			assert.True(t, info.Rates[1].Options[0].Hidden)
		}
	}
}
