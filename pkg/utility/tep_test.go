package utility

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetTEPHolidays(t *testing.T) {
	t.Run("2026 observed holidays", func(t *testing.T) {
		// In 2026: July 4 is Saturday -> observed Friday July 3
		holidays2026 := getTEPHolidays(2026)
		assert.Contains(t, holidays2026, "2026-01-01")
		assert.Contains(t, holidays2026, "2026-05-25")
		assert.Contains(t, holidays2026, "2026-07-03")
		assert.NotContains(t, holidays2026, "2026-07-04")
		assert.Contains(t, holidays2026, "2026-09-07")
		assert.Contains(t, holidays2026, "2026-11-26")
		assert.Contains(t, holidays2026, "2026-12-25")
		// Veterans Day and MLK Day are not off-peak holidays on TEP tariffs
		assert.NotContains(t, holidays2026, "2026-01-19")
		assert.NotContains(t, holidays2026, "2026-11-11")
	})

	t.Run("Saturday New Year's Day shifts into preceding December", func(t *testing.T) {
		// Jan 1, 2028 is Saturday -> observed Friday Dec 31, 2027
		holidays2027 := getTEPHolidays(2027)
		assert.Contains(t, holidays2027, "2027-12-31")
		// Christmas 2027 (Dec 25) is Saturday -> observed Friday Dec 24, 2027
		assert.Contains(t, holidays2027, "2027-12-24")
		assert.NotContains(t, holidays2027, "2027-12-25")
	})

	t.Run("Sunday holiday shifts to Monday", func(t *testing.T) {
		// July 4, 2027 is Sunday -> observed Monday July 5, 2027
		holidays2027 := getTEPHolidays(2027)
		assert.Contains(t, holidays2027, "2027-07-05")
		assert.NotContains(t, holidays2027, "2027-07-04")
	})
}

func TestTEPPeriods(t *testing.T) {
	u := &genericTOU{}

	t.Run("Demand TOU (TRRESDT) rates and windows", func(t *testing.T) {
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "tep",
			UtilityRate:     "tep_trresdt",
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

		// Pre-2026-10-15 (+1.8886% LFCR): (Delivery + BaseSupply + PPFAC + TCA) * 1.018886 + DSMS
		// Summer weekday On-Peak: Wed, July 15, 2026 at 3:00 PM (15:00) -> $0.144403
		p, err := u.priceForTime(time.Date(2026, time.July, 15, 15, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.144403, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "On-Peak", p.PeriodName)

		// Summer weekday Off-Peak before 3 PM: Wed, July 15, 2026 at 2:00 PM (14:00) -> $0.072195
		p, err = u.priceForTime(time.Date(2026, time.July, 15, 14, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.072195, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Off-Peak", p.PeriodName)

		// Summer weekday Off-Peak at 7 PM: Wed, July 15, 2026 at 7:00 PM (19:00) -> $0.072195
		p, err = u.priceForTime(time.Date(2026, time.July, 15, 19, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.072195, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Off-Peak", p.PeriodName)

		// Summer weekend: Sat, July 18, 2026 at 4:00 PM -> Off-Peak $0.072195
		p, err = u.priceForTime(time.Date(2026, time.July, 18, 16, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.072195, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Off-Peak", p.PeriodName)

		// Summer observed Independence Day holiday: Fri, July 3, 2026 at 4:00 PM -> Off-Peak $0.072195
		p, err = u.priceForTime(time.Date(2026, time.July, 3, 16, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.072195, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Off-Peak", p.PeriodName)

		// Early October Winter BEFORE 2026-10-15 LFCR reset (+1.8886% LFCR): Wed, Oct 14, 2026
		p, err = u.priceForTime(time.Date(2026, time.October, 14, 7, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.083808, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "On-Peak", p.PeriodName)

		p, err = u.priceForTime(time.Date(2026, time.October, 14, 23, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.075221, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Off-Peak", p.PeriodName)

		// From 2026-10-15 through 2026-11-30 (+2.6336% LFCR, 2023 base schedules):
		// Exact midnight boundary Thu, Oct 15, 2026 at 12:00 AM -> Off-Peak $0.075750
		p, err = u.priceForTime(time.Date(2026, time.October, 15, 0, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.075750, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Off-Peak", p.PeriodName)

		// Morning On-Peak 6:00 AM - 9:00 AM -> $0.084400
		p, err = u.priceForTime(time.Date(2026, time.October, 15, 7, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.084400, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "On-Peak", p.PeriodName)

		// Midday Off-Peak 12:00 PM -> $0.075750
		p, err = u.priceForTime(time.Date(2026, time.October, 15, 12, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.075750, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Off-Peak", p.PeriodName)

		// Evening On-Peak 6:00 PM - 9:00 PM -> $0.084400
		p, err = u.priceForTime(time.Date(2026, time.October, 15, 19, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.084400, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "On-Peak", p.PeriodName)

		// Winter Thanksgiving Holiday: Thu, Nov 26, 2026 at 7:00 PM -> Off-Peak $0.075750
		p, err = u.priceForTime(time.Date(2026, time.November, 26, 19, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.075750, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Off-Peak", p.PeriodName)

		// Veterans Day is NOT a TEP off-peak holiday: Wed, Nov 11, 2026 at 7:00 PM -> On-Peak $0.084400
		p, err = u.priceForTime(time.Date(2026, time.November, 11, 19, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.084400, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "On-Peak", p.PeriodName)

		// December 2026 (Decision No. 82251 base schedules, +$0.001539 DSMS, +$0.002319 TCA, +2.6336% LFCR):
		// Exact midnight boundary Tue, Dec 1, 2026 at 12:00 AM -> Off-Peak $0.079595
		p, err = u.priceForTime(time.Date(2026, time.December, 1, 0, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.079595, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Off-Peak", p.PeriodName)

		// Winter On-Peak ($0.035457 base supply) -> $0.087322
		p, err = u.priceForTime(time.Date(2026, time.December, 16, 7, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.087322, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "On-Peak", p.PeriodName)

		// 2027 Winter & Summer (Decision No. 82251 base schedules, +$0.001539 DSMS, +$0.006022 TCA, +2.6336% LFCR):
		// Exact midnight boundary Fri, Jan 1, 2027 at 12:00 AM -> Off-Peak $0.083395
		p, err = u.priceForTime(time.Date(2027, time.January, 1, 0, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.083395, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Off-Peak", p.PeriodName)

		p, err = u.priceForTime(time.Date(2027, time.January, 20, 7, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.091123, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "On-Peak", p.PeriodName)

		p, err = u.priceForTime(time.Date(2027, time.July, 14, 15, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.145645, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "On-Peak", p.PeriodName)

		p, err = u.priceForTime(time.Date(2027, time.July, 14, 14, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.080673, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Off-Peak", p.PeriodName)
	})

	t.Run("Time-of-Use (TRREST) rates", func(t *testing.T) {
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "tep",
			UtilityRate:     "tep_trrest",
		})
		require.NoError(t, err)

		// Pre-2026-10-15 (+1.8886% LFCR):
		// Summer On-Peak: $0.194328
		p, err := u.priceForTime(time.Date(2026, time.July, 15, 16, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.194328, p.DollarsPerKWH, 1e-6)

		// Summer Off-Peak: $0.122120
		p, err = u.priceForTime(time.Date(2026, time.July, 15, 10, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.122120, p.DollarsPerKWH, 1e-6)

		// Early October Winter On-Peak before 2026-10-15: $0.133733
		p, err = u.priceForTime(time.Date(2026, time.October, 14, 7, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.133733, p.DollarsPerKWH, 1e-6)

		// Early October Winter Off-Peak before 2026-10-15: $0.125146
		p, err = u.priceForTime(time.Date(2026, time.October, 14, 12, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.125146, p.DollarsPerKWH, 1e-6)

		// From 2026-10-15 through 2026-11-30 (+2.6336% LFCR, 2023 base schedules):
		// Winter On-Peak: $0.134690
		p, err = u.priceForTime(time.Date(2026, time.November, 12, 7, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.134690, p.DollarsPerKWH, 1e-6)

		// Winter Off-Peak: $0.126040
		p, err = u.priceForTime(time.Date(2026, time.November, 12, 12, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.126040, p.DollarsPerKWH, 1e-6)

		// December 2026 (Decision No. 82251 base schedules, +$0.001539 DSMS, +$0.002319 TCA):
		// Winter On-Peak: $0.147094
		p, err = u.priceForTime(time.Date(2026, time.December, 16, 7, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.147094, p.DollarsPerKWH, 1e-6)

		// Winter Off-Peak: $0.139367
		p, err = u.priceForTime(time.Date(2026, time.December, 16, 12, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.139367, p.DollarsPerKWH, 1e-6)

		// 2027 (Decision No. 82251 base schedules, +$0.001539 DSMS, +$0.006022 TCA):
		// 2027 Winter On-Peak: $0.150894
		p, err = u.priceForTime(time.Date(2027, time.January, 20, 7, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.150894, p.DollarsPerKWH, 1e-6)

		// 2027 Winter Off-Peak: $0.143167
		p, err = u.priceForTime(time.Date(2027, time.January, 20, 12, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.143167, p.DollarsPerKWH, 1e-6)

		// 2027 Summer On-Peak: $0.205417
		p, err = u.priceForTime(time.Date(2027, time.July, 14, 16, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.205417, p.DollarsPerKWH, 1e-6)

		// 2027 Summer Off-Peak: $0.140444
		p, err = u.priceForTime(time.Date(2027, time.July, 14, 10, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.140444, p.DollarsPerKWH, 1e-6)
	})

	t.Run("Peak Demand (TRRESD) rates and demand period names", func(t *testing.T) {
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "tep",
			UtilityRate:     "tep_trresd",
		})
		require.NoError(t, err)

		// Pre-2026-10-15 (+1.8886% LFCR):
		// Summer On-Peak: $0.087901
		p, err := u.priceForTime(time.Date(2026, time.July, 15, 16, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.087901, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "On-Peak", p.PeriodName)

		// Summer Off-Peak: $0.087901
		p, err = u.priceForTime(time.Date(2026, time.July, 15, 10, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.087901, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Off-Peak", p.PeriodName)

		// Early October Winter On-Peak before 2026-10-15: $0.083745
		p, err = u.priceForTime(time.Date(2026, time.October, 14, 19, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.083745, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "On-Peak", p.PeriodName)

		// From 2026-10-15 through 2026-11-30 (+2.6336% LFCR, 2023 base schedules):
		// Winter On-Peak: $0.084336
		p, err = u.priceForTime(time.Date(2026, time.November, 12, 19, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.084336, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "On-Peak", p.PeriodName)

		// December 2026 (Decision No. 82251 flat year-round supply, +$0.001539 DSMS, +$0.002319 TCA):
		// Winter On-Peak: $0.090719
		p, err = u.priceForTime(time.Date(2026, time.December, 16, 19, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.090719, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "On-Peak", p.PeriodName)

		// 2027 (Decision No. 82251 flat year-round supply, +$0.001539 DSMS, +$0.006022 TCA):
		// 2027 Winter On-Peak: $0.094520
		p, err = u.priceForTime(time.Date(2027, time.January, 20, 19, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.094520, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "On-Peak", p.PeriodName)

		// 2027 Summer On-Peak: $0.094520
		p, err = u.priceForTime(time.Date(2027, time.July, 14, 16, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.094520, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "On-Peak", p.PeriodName)
	})

	t.Run("Basic (TRRES) rates", func(t *testing.T) {
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "tep",
			UtilityRate:     "tep_trres",
		})
		require.NoError(t, err)

		periods, err := u.GetPeriods(context.Background())
		require.NoError(t, err)
		assert.Empty(t, periods)

		// Pre-2026-10-15 (+1.8886% LFCR):
		// Jan 2026 Winter: $0.126705
		p, err := u.priceForTime(time.Date(2026, time.January, 15, 12, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.126705, p.DollarsPerKWH, 1e-6)

		// Summer 2026: $0.130861
		p, err = u.priceForTime(time.Date(2026, time.July, 15, 12, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.130861, p.DollarsPerKWH, 1e-6)

		// Early October Winter before 2026-10-15: $0.126705
		p, err = u.priceForTime(time.Date(2026, time.October, 14, 12, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.126705, p.DollarsPerKWH, 1e-6)

		// From 2026-10-15 through 2026-11-30 (+2.6336% LFCR, 2023 base schedules):
		p, err = u.priceForTime(time.Date(2026, time.October, 15, 12, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.127610, p.DollarsPerKWH, 1e-6)

		// December 2026 (Decision No. 82251 flat year-round supply, +$0.001539 DSMS, +$0.002319 TCA):
		p, err = u.priceForTime(time.Date(2026, time.December, 16, 12, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.142153, p.DollarsPerKWH, 1e-6)

		// 2027 (Decision No. 82251 flat year-round supply, +$0.001539 DSMS, +$0.006022 TCA):
		p, err = u.priceForTime(time.Date(2027, time.January, 20, 12, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.145954, p.DollarsPerKWH, 1e-6)

		p, err = u.priceForTime(time.Date(2027, time.July, 14, 12, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.145954, p.DollarsPerKWH, 1e-6)
	})

	t.Run("Demand Super Off-Peak EV (TRDSOTE) rates and Map.Site integration", func(t *testing.T) {
		m := NewMap(nil)
		siteUtil, err := m.Site(context.Background(), "site1", types.Settings{
			UtilityProvider: "tep",
			UtilityRate:     "tep_trdsote",
		})
		require.NoError(t, err)
		require.NotNil(t, siteUtil)

		err = u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "tep",
			UtilityRate:     "tep_trdsote",
		})
		require.NoError(t, err)

		// Pre-2026-10-15 (+1.8886% LFCR):
		// Summer On-Peak: Wed, July 15, 2026 at 4:00 PM -> $0.144403
		p, err := u.priceForTime(time.Date(2026, time.July, 15, 16, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.144403, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "On-Peak", p.PeriodName)

		// Summer Off-Peak: Wed, July 15, 2026 at 12:00 PM -> $0.072195
		p, err = u.priceForTime(time.Date(2026, time.July, 15, 12, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.072195, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Off-Peak", p.PeriodName)

		// Summer Super Off-Peak (10 PM - 5 AM daily):
		// Wed, July 15, 2026 at 10:00 PM -> $0.063648
		p, err = u.priceForTime(time.Date(2026, time.July, 15, 22, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.063648, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Super Off-Peak", p.PeriodName)

		// Sat, July 18, 2026 at 2:00 AM -> Super Off-Peak $0.063648
		p, err = u.priceForTime(time.Date(2026, time.July, 18, 2, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.063648, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Super Off-Peak", p.PeriodName)

		// Summer holiday (Fri, July 3, 2026): daytime 4:00 PM is Off-Peak, night 11:00 PM is Super Off-Peak
		p, err = u.priceForTime(time.Date(2026, time.July, 3, 16, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.072195, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Off-Peak", p.PeriodName)

		p, err = u.priceForTime(time.Date(2026, time.July, 3, 23, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.063648, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Super Off-Peak", p.PeriodName)

		// Early October Winter Super Off-Peak before 2026-10-15: Wed, Oct 14, 2026 at 11:00 PM -> $0.062801
		p, err = u.priceForTime(time.Date(2026, time.October, 14, 23, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.062801, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Super Off-Peak", p.PeriodName)

		// From 2026-10-15 through 2026-11-30 (+2.6336% LFCR, 2023 base schedules):
		// Winter Super Off-Peak: Thu, Oct 15, 2026 at 12:00 AM -> $0.063239
		p, err = u.priceForTime(time.Date(2026, time.October, 15, 0, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.063239, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Super Off-Peak", p.PeriodName)

		// Winter On-Peak: Thu, Nov 12, 2026 at 7:00 AM -> $0.084400
		p, err = u.priceForTime(time.Date(2026, time.November, 12, 7, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.084400, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "On-Peak", p.PeriodName)

		// Winter Off-Peak: Thu, Nov 12, 2026 at 12:00 PM -> $0.075750
		p, err = u.priceForTime(time.Date(2026, time.November, 12, 12, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.075750, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Off-Peak", p.PeriodName)

		// December 2026 (Decision No. 82251 base schedules; TRDSOTE retains $0.039694 Winter On-Peak base supply per Schedule 111-TRDSOTE):
		// Winter On-Peak: Wed, Dec 16, 2026 at 7:00 AM -> $0.091671
		p, err = u.priceForTime(time.Date(2026, time.December, 16, 7, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.091671, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "On-Peak", p.PeriodName)

		// Winter Off-Peak: Wed, Dec 16, 2026 at 12:00 PM -> $0.079595
		p, err = u.priceForTime(time.Date(2026, time.December, 16, 12, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.079595, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Off-Peak", p.PeriodName)

		// Winter Super Off-Peak: Wed, Dec 16, 2026 at 11:00 PM and 4:00 AM -> $0.068420
		p, err = u.priceForTime(time.Date(2026, time.December, 16, 23, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.068420, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Super Off-Peak", p.PeriodName)

		p, err = u.priceForTime(time.Date(2026, time.December, 16, 4, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.068420, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Super Off-Peak", p.PeriodName)

		// Winter boundary: 5:00 AM is Off-Peak (Super Off-Peak ends at 5:00 AM) -> $0.079595
		p, err = u.priceForTime(time.Date(2026, time.December, 16, 5, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.079595, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Off-Peak", p.PeriodName)

		// 2027 (Decision No. 82251 base schedules, +$0.001539 DSMS, +$0.006022 TCA):
		// 2027 Winter On-Peak ($0.039694 base supply): Wed, Jan 20, 2027 at 7:00 AM -> $0.095471
		p, err = u.priceForTime(time.Date(2027, time.January, 20, 7, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.095471, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "On-Peak", p.PeriodName)

		// 2027 Winter Super Off-Peak: Wed, Jan 20, 2027 at 11:00 PM -> $0.072221
		p, err = u.priceForTime(time.Date(2027, time.January, 20, 23, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.072221, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Super Off-Peak", p.PeriodName)

		// 2027 Summer Super Off-Peak: Wed, July 14, 2027 at 10:00 PM -> $0.072983
		p, err = u.priceForTime(time.Date(2027, time.July, 14, 22, 0, 0, 0, mstLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.072983, p.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Super Off-Peak", p.PeriodName)
	})

	t.Run("Rider-14 RCP Export Cohorts vs Rider-4 Net Metering", func(t *testing.T) {
		t.Run("Legacy rcp and empty netMeteringScheme step down on 2026-10-01", func(t *testing.T) {
			// Legacy "rcp": $0.0513/kWh through 2026-09-30, stepping to $0.0462/kWh on 2026-10-01
			err := u.ApplySettings(context.Background(), types.Settings{
				UtilityProvider: "tep",
				UtilityRate:     "tep_trresdt",
				UtilityRateOptions: types.UtilityRateOptions{
					NetMeteringScheme: "rcp",
				},
			})
			require.NoError(t, err)

			p, err := u.priceForTime(time.Date(2026, time.January, 15, 12, 0, 0, 0, mstLocation))
			require.NoError(t, err)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0513, p.GenerationCreditDollarsPerKWH, 1e-6)

			p, err = u.priceForTime(time.Date(2026, time.September, 30, 23, 0, 0, 0, mstLocation))
			require.NoError(t, err)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0513, p.GenerationCreditDollarsPerKWH, 1e-6)

			p, err = u.priceForTime(time.Date(2026, time.October, 1, 0, 0, 0, 0, mstLocation))
			require.NoError(t, err)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0462, p.GenerationCreditDollarsPerKWH, 1e-6)

			p, err = u.priceForTime(time.Date(2027, time.June, 15, 12, 0, 0, 0, mstLocation))
			require.NoError(t, err)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0462, p.GenerationCreditDollarsPerKWH, 1e-6)

			// Empty netMeteringScheme also steps down from $0.0513/kWh to $0.0462/kWh on 2026-10-01
			err = u.ApplySettings(context.Background(), types.Settings{
				UtilityProvider: "tep",
				UtilityRate:     "tep_trresdt",
			})
			require.NoError(t, err)

			p, err = u.priceForTime(time.Date(2026, time.July, 15, 12, 0, 0, 0, mstLocation))
			require.NoError(t, err)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0513, p.GenerationCreditDollarsPerKWH, 1e-6)

			p, err = u.priceForTime(time.Date(2026, time.November, 12, 12, 0, 0, 0, mstLocation))
			require.NoError(t, err)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0462, p.GenerationCreditDollarsPerKWH, 1e-6)
		})

		t.Run("Locked 10-year RCP cohorts rcp_2026 through rcp_2018", func(t *testing.T) {
			info := tepUtilityInfo()
			require.NotEmpty(t, info.Rates)
			var choiceValues []string
			var defaultValue any
			for _, opt := range info.Rates[0].Options {
				if opt.Field == "netMeteringScheme" {
					defaultValue = opt.Default
					for _, c := range opt.Choices {
						choiceValues = append(choiceValues, c.Value)
					}
				}
			}
			assert.Equal(t, "rcp_2026", defaultValue)
			assert.Equal(t, []string{
				"rcp_2026",
				"rcp_2025",
				"rcp_2024",
				"rcp_2023",
				"rcp_2022",
				"rcp_2021",
				"rcp_2019",
				"rcp_2018",
				"net",
			}, choiceValues)

			verifyLockedCohort := func(t *testing.T, scheme string, expectedDollarsPerKWH float64) {
				t.Helper()
				err := u.ApplySettings(context.Background(), types.Settings{
					UtilityProvider: "tep",
					UtilityRate:     "tep_trresdt",
					UtilityRateOptions: types.UtilityRateOptions{
						NetMeteringScheme: scheme,
					},
				})
				require.NoError(t, err)

				for _, ts := range []time.Time{
					time.Date(2026, time.July, 15, 12, 0, 0, 0, mstLocation),
					time.Date(2026, time.October, 15, 12, 0, 0, 0, mstLocation),
					time.Date(2027, time.October, 15, 12, 0, 0, 0, mstLocation),
				} {
					p, err := u.priceForTime(ts)
					require.NoError(t, err)
					assert.True(t, p.SeparateGenerationCredit, "cohort %s at %v", scheme, ts)
					assert.InDelta(t, expectedDollarsPerKWH, p.GenerationCreditDollarsPerKWH, 1e-6, "cohort %s at %v", scheme, ts)
				}
			}

			t.Run("rcp_2026", func(t *testing.T) { verifyLockedCohort(t, "rcp_2026", 0.0462) })
			t.Run("rcp_2025", func(t *testing.T) { verifyLockedCohort(t, "rcp_2025", 0.0513) })
			t.Run("rcp_2024", func(t *testing.T) { verifyLockedCohort(t, "rcp_2024", 0.0570) })
			t.Run("rcp_2023", func(t *testing.T) { verifyLockedCohort(t, "rcp_2023", 0.0633) })
			t.Run("rcp_2022", func(t *testing.T) { verifyLockedCohort(t, "rcp_2022", 0.0703) })
			t.Run("rcp_2021", func(t *testing.T) { verifyLockedCohort(t, "rcp_2021", 0.0781) })
			t.Run("rcp_2020", func(t *testing.T) { verifyLockedCohort(t, "rcp_2020", 0.0868) })
			t.Run("rcp_2019", func(t *testing.T) { verifyLockedCohort(t, "rcp_2019", 0.0868) })
			t.Run("rcp_2018", func(t *testing.T) { verifyLockedCohort(t, "rcp_2018", 0.0964) })
		})

		t.Run("Rider-4 Net Metering (net)", func(t *testing.T) {
			err := u.ApplySettings(context.Background(), types.Settings{
				UtilityProvider: "tep",
				UtilityRate:     "tep_trresdt",
				UtilityRateOptions: types.UtilityRateOptions{
					NetMeteringScheme: "net",
				},
			})
			require.NoError(t, err)

			for _, ts := range []time.Time{
				time.Date(2026, time.July, 15, 12, 0, 0, 0, mstLocation),
				time.Date(2026, time.November, 12, 12, 0, 0, 0, mstLocation),
				time.Date(2027, time.June, 15, 12, 0, 0, 0, mstLocation),
			} {
				p, err := u.priceForTime(ts)
				require.NoError(t, err)
				assert.False(t, p.SeparateGenerationCredit)
				assert.Equal(t, 0.0, p.GenerationCreditDollarsPerKWH)
			}
		})
	})

	t.Run("Hourly continuity across 2026-10-01 RCP, 2026-10-15 LFCR, 2026-12-01 GRC, and 2027-01-01 TCA transitions", func(t *testing.T) {
		ctx := context.Background()
		oct1Start := time.Date(2026, time.September, 30, 0, 0, 0, 0, mstLocation)
		oct1End := time.Date(2026, time.October, 2, 0, 0, 0, 0, mstLocation)
		oct15Start := time.Date(2026, time.October, 14, 0, 0, 0, 0, mstLocation)
		oct15End := time.Date(2026, time.October, 16, 0, 0, 0, 0, mstLocation)
		dec1Start := time.Date(2026, time.November, 30, 0, 0, 0, 0, mstLocation)
		dec1End := time.Date(2026, time.December, 2, 0, 0, 0, 0, mstLocation)
		jan1Start := time.Date(2026, time.December, 31, 0, 0, 0, 0, mstLocation)
		jan1End := time.Date(2027, time.January, 2, 0, 0, 0, 0, mstLocation)

		verifyWindow := func(t *testing.T, prices []types.Price, expectNamed bool) {
			t.Helper()
			if assert.Len(t, prices, 48) {
				assert.Greater(t, prices[24].DollarsPerKWH, prices[0].DollarsPerKWH)
				for _, p := range prices {
					assert.Greater(t, p.DollarsPerKWH, 0.0)
					if expectNamed {
						assert.NotEmpty(t, p.PeriodName)
					} else {
						assert.Empty(t, p.PeriodName)
					}
				}
			}
		}

		verifyPlanContinuity := func(t *testing.T, rateID string, expectNamed bool) {
			t.Helper()
			err := u.ApplySettings(ctx, types.Settings{
				UtilityProvider: "tep",
				UtilityRate:     rateID,
			})
			require.NoError(t, err)

			oct1Prices, err := u.GetConfirmedPrices(ctx, oct1Start, oct1End)
			require.NoError(t, err)
			if assert.Len(t, oct1Prices, 48) {
				assert.InDelta(t, 0.0513, oct1Prices[23].GenerationCreditDollarsPerKWH, 1e-6)
				assert.InDelta(t, 0.0462, oct1Prices[24].GenerationCreditDollarsPerKWH, 1e-6)
			}

			oct15Prices, err := u.GetConfirmedPrices(ctx, oct15Start, oct15End)
			require.NoError(t, err)
			verifyWindow(t, oct15Prices, expectNamed)

			dec1Prices, err := u.GetConfirmedPrices(ctx, dec1Start, dec1End)
			require.NoError(t, err)
			verifyWindow(t, dec1Prices, expectNamed)

			jan1Prices, err := u.GetConfirmedPrices(ctx, jan1Start, jan1End)
			require.NoError(t, err)
			verifyWindow(t, jan1Prices, expectNamed)
		}

		t.Run("tep_trresdt", func(t *testing.T) { verifyPlanContinuity(t, "tep_trresdt", true) })
		t.Run("tep_trdsote", func(t *testing.T) { verifyPlanContinuity(t, "tep_trdsote", true) })
		t.Run("tep_trrest", func(t *testing.T) { verifyPlanContinuity(t, "tep_trrest", true) })
		t.Run("tep_trresd", func(t *testing.T) { verifyPlanContinuity(t, "tep_trresd", true) })
		t.Run("tep_trres", func(t *testing.T) { verifyPlanContinuity(t, "tep_trres", false) })
	})
}
