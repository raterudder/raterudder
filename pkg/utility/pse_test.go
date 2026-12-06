package utility

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPSEUtility(t *testing.T) {
	t.Run("Provider Metadata and Net Metering Options", func(t *testing.T) {
		info := pseUtilityInfo()
		assert.Equal(t, "pse", info.ID)
		if assert.Len(t, info.Rates, 3) {
			assert.Equal(t, "pse_7", info.Rates[0].ID)
			if assert.Len(t, info.Rates[0].Options, 1) {
				assert.Equal(t, "netMeteringCredits", info.Rates[0].Options[0].Field)
				assert.Equal(t, true, info.Rates[0].Options[0].Default)
			}

			assert.Equal(t, "pse_307", info.Rates[1].ID)
			assert.Nil(t, info.Rates[1].Options, "pse_307 is excluded from Schedule 150 net metering")

			assert.Equal(t, "pse_327", info.Rates[2].ID)
			assert.Nil(t, info.Rates[2].Options, "pse_327 is excluded from Schedule 150 net metering")
		}
	})

	t.Run("Schedule 7 Rates and Export Credits", func(t *testing.T) {
		settings := types.Settings{
			UtilityProvider: "pse",
			UtilityRate:     "pse_7",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringCredits: true,
			},
		}
		u := &genericTOU{}
		require.NoError(t, u.ApplySettings(context.Background(), settings))

		// [2026-01-01, 2026-01-29): Summary 2026-01-01 -> $0.176523/kWh
		p, err := u.priceForTime(time.Date(2026, time.January, 15, 12, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.176523, p.DollarsPerKWH, 1e-6)
			assert.False(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.176523, p.ExportRateDollars(settings, []types.Price{p}), 1e-6)
		}

		// Last hour before Jan 29 MYRP step (2026-01-28 23:00 PT) -> $0.176523/kWh
		p, err = u.priceForTime(time.Date(2026, time.January, 28, 23, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.176523, p.DollarsPerKWH, 1e-6)
		}

		// [2026-01-29, 2026-02-01): Summary 2026-01-29 -> $0.185104/kWh
		p, err = u.priceForTime(time.Date(2026, time.January, 29, 0, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.185104, p.DollarsPerKWH, 1e-6)
		}

		// [2026-02-01, 2026-05-01): Summary 2026-02-01 ($0.141598 + $0.043506) -> $0.185104/kWh
		p, err = u.priceForTime(time.Date(2026, time.March, 25, 12, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.185104, p.DollarsPerKWH, 1e-6)
		}

		// [2026-05-01, 2026-10-01): Summary 2026-05-01 ($0.141598 + $0.045867) -> $0.187465/kWh
		p, err = u.priceForTime(time.Date(2026, time.June, 15, 12, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.187465, p.DollarsPerKWH, 1e-6)
		}

		// Effective Oct 1, 2026 ($0.141598 + $0.047521): $0.189119/kWh
		p, err = u.priceForTime(time.Date(2026, time.October, 15, 12, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.189119, p.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.189119, p.ExportRateDollars(settings, []types.Price{p}), 1e-6)
		}

		// 2027 continuity: $0.189119/kWh
		p, err = u.priceForTime(time.Date(2027, time.February, 15, 12, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.189119, p.DollarsPerKWH, 1e-6)
		}

		periods, err := u.GetPeriods(context.Background())
		require.NoError(t, err)
		assert.Empty(t, periods)
	})

	t.Run("Schedule 307 TOU Prices, Weekday Peaks, and Zero Exports", func(t *testing.T) {
		settings := types.Settings{
			UtilityProvider: "pse",
			UtilityRate:     "pse_307",
		}
		u := &genericTOU{}
		require.NoError(t, u.ApplySettings(context.Background(), settings))

		periods, err := u.GetPeriods(context.Background())
		require.NoError(t, err)
		names := make(map[string]bool)
		for _, p := range periods {
			names[p.Name] = true
		}
		assert.True(t, names["On-Peak"])
		assert.True(t, names["Off-Peak"])

		// Window 1 [2026-01-01, 2026-01-29): Tue, Jan 20, 2026
		jan20Tue := time.Date(2026, time.January, 20, 0, 0, 0, 0, ptLocation)
		p, err := u.priceForTime(jan20Tue.Add(8 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.548575, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0, p.GenerationCreditDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0, p.ExportRateDollars(settings, []types.Price{p}), 1e-6)
			assert.InDelta(t, 0.0, p.BatteryExportRateDollars(settings, []types.Price{p}), 1e-6)
		}
		p, err = u.priceForTime(jan20Tue.Add(12 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.148065, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0, p.ExportRateDollars(settings, []types.Price{p}), 1e-6)
		}

		// Window 2 [2026-01-29, 2026-02-01): Thu, Jan 29, 2026 & Sat, Jan 31, 2026
		jan29Thu := time.Date(2026, time.January, 29, 0, 0, 0, 0, ptLocation)
		p, err = u.priceForTime(jan29Thu.Add(8 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.578367, p.DollarsPerKWH, 1e-6)
		}
		p, err = u.priceForTime(jan29Thu.Add(12 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.154119, p.DollarsPerKWH, 1e-6)
		}
		// Saturday, Jan 31, 2026 at 8:00 AM & 6:00 PM -> Off-Peak ($0.154119), NOT On-Peak
		jan31Sat := time.Date(2026, time.January, 31, 0, 0, 0, 0, ptLocation)
		p, err = u.priceForTime(jan31Sat.Add(8 * time.Hour))
		if assert.NoError(t, err) {
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.InDelta(t, 0.154119, p.DollarsPerKWH, 1e-6)
		}
		p, err = u.priceForTime(jan31Sat.Add(18 * time.Hour))
		if assert.NoError(t, err) {
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.InDelta(t, 0.154119, p.DollarsPerKWH, 1e-6)
		}

		// Window 3 [2026-02-01, 2026-05-01): base + $0.043506
		// Winter Tue, Feb 10, 2026 -> $0.575951 Peak / $0.151703 Off-Peak
		feb10Tue := time.Date(2026, time.February, 10, 0, 0, 0, 0, ptLocation)
		p, err = u.priceForTime(feb10Tue.Add(17 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.575951, p.DollarsPerKWH, 1e-6)
		}
		p, err = u.priceForTime(feb10Tue.Add(12 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.151703, p.DollarsPerKWH, 1e-6)
		}
		// Summer Wed, Apr 15, 2026 -> $0.378692 Peak (5pm-8pm) / $0.151703 Off-Peak (8am morning is Off-Peak in summer)
		apr15Wed := time.Date(2026, time.April, 15, 0, 0, 0, 0, ptLocation)
		p, err = u.priceForTime(apr15Wed.Add(18 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.378692, p.DollarsPerKWH, 1e-6)
		}
		p, err = u.priceForTime(apr15Wed.Add(8 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.151703, p.DollarsPerKWH, 1e-6)
		}

		// Window 4 [2026-05-01, 2026-10-01): base + $0.045867
		// Summer Mon, Jun 15, 2026 -> $0.381053 Peak / $0.154064 Off-Peak
		jun15Mon := time.Date(2026, time.June, 15, 0, 0, 0, 0, ptLocation)
		p, err = u.priceForTime(jun15Mon.Add(18 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.381053, p.DollarsPerKWH, 1e-6)
		}
		p, err = u.priceForTime(jun15Mon.Add(12 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.154064, p.DollarsPerKWH, 1e-6)
		}
		// Summer Sat, Jun 20, 2026 at 6:00 PM -> Off-Peak ($0.154064)
		p, err = u.priceForTime(time.Date(2026, time.June, 20, 18, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.InDelta(t, 0.154064, p.DollarsPerKWH, 1e-6)
		}

		// Window 5 [2026-10-01, 2027-01-01): base + $0.047521
		// Winter Thu, Oct 15, 2026 -> $0.579966 Peak / $0.155718 Off-Peak
		oct15Thu := time.Date(2026, time.October, 15, 0, 0, 0, 0, ptLocation)
		p, err = u.priceForTime(oct15Thu.Add(8 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.579966, p.DollarsPerKWH, 1e-6)
		}
		p, err = u.priceForTime(oct15Thu.Add(12 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.155718, p.DollarsPerKWH, 1e-6)
		}
		// Winter Sat, Oct 17, 2026 at 8:00 AM -> Off-Peak ($0.155718)
		p, err = u.priceForTime(time.Date(2026, time.October, 17, 8, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.InDelta(t, 0.155718, p.DollarsPerKWH, 1e-6)
		}
	})

	t.Run("Schedule 327 TOU Prices, Saturday Off-Peak, and Zero Exports", func(t *testing.T) {
		settings := types.Settings{
			UtilityProvider: "pse",
			UtilityRate:     "pse_327",
		}
		u := &genericTOU{}
		require.NoError(t, u.ApplySettings(context.Background(), settings))

		// Window 1 [2026-01-01, 2026-01-29): Tue, Jan 20, 2026
		jan20Tue := time.Date(2026, time.January, 20, 0, 0, 0, 0, ptLocation)
		p, err := u.priceForTime(jan20Tue.Add(8 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.521191, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0, p.GenerationCreditDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0, p.ExportRateDollars(settings, []types.Price{p}), 1e-6)
		}
		p, err = u.priceForTime(jan20Tue.Add(12 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.165866, p.DollarsPerKWH, 1e-6)
		}
		p, err = u.priceForTime(jan20Tue.Add(2 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.117218, p.DollarsPerKWH, 1e-6)
		}

		// Window 2 [2026-01-29, 2026-02-01): Thu, Jan 29, 2026
		jan29Thu := time.Date(2026, time.January, 29, 0, 0, 0, 0, ptLocation)
		p, err = u.priceForTime(jan29Thu.Add(8 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.549497, p.DollarsPerKWH, 1e-6)
		}
		p, err = u.priceForTime(jan29Thu.Add(12 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.173010, p.DollarsPerKWH, 1e-6)
		}
		p, err = u.priceForTime(jan29Thu.Add(23 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.121464, p.DollarsPerKWH, 1e-6)
		}

		// Window 3 [2026-02-01, 2026-05-01): base + $0.043506
		// Winter Tue, Feb 10, 2026 -> $0.547081 Peak / $0.170594 Off-Peak / $0.119048 Super Off-Peak
		feb10Tue := time.Date(2026, time.February, 10, 0, 0, 0, 0, ptLocation)
		p, err = u.priceForTime(feb10Tue.Add(8 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.547081, p.DollarsPerKWH, 1e-6)
		}
		p, err = u.priceForTime(feb10Tue.Add(12 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.170594, p.DollarsPerKWH, 1e-6)
		}
		p, err = u.priceForTime(feb10Tue.Add(2 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.119048, p.DollarsPerKWH, 1e-6)
		}
		// Summer Wed, Apr 15, 2026 -> $0.315345 Peak / $0.165561 Off-Peak / $0.119048 Super Off-Peak
		apr15Wed := time.Date(2026, time.April, 15, 0, 0, 0, 0, ptLocation)
		p, err = u.priceForTime(apr15Wed.Add(8 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.315345, p.DollarsPerKWH, 1e-6)
		}
		p, err = u.priceForTime(apr15Wed.Add(12 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.165561, p.DollarsPerKWH, 1e-6)
		}
		p, err = u.priceForTime(apr15Wed.Add(6 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.119048, p.DollarsPerKWH, 1e-6)
		}

		// Window 4 [2026-05-01, 2026-10-01): base + $0.045867
		// Summer Mon, Jun 15, 2026 -> $0.317706 Peak / $0.167922 Off-Peak / $0.121409 Super Off-Peak
		jun15Mon := time.Date(2026, time.June, 15, 0, 0, 0, 0, ptLocation)
		p, err = u.priceForTime(jun15Mon.Add(8 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.317706, p.DollarsPerKWH, 1e-6)
		}
		p, err = u.priceForTime(jun15Mon.Add(12 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.167922, p.DollarsPerKWH, 1e-6)
		}
		p, err = u.priceForTime(jun15Mon.Add(2 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.121409, p.DollarsPerKWH, 1e-6)
		}
		// Summer Saturday, Jun 20, 2026: 23:00-07:00 Super Off-Peak ($0.121409), 07:00-23:00 Off-Peak ($0.167922)
		jun20Sat := time.Date(2026, time.June, 20, 0, 0, 0, 0, ptLocation)
		for _, hr := range []int{0, 6, 23} {
			p, err = u.priceForTime(jun20Sat.Add(time.Duration(hr) * time.Hour))
			if assert.NoError(t, err) {
				assert.Equal(t, "Super Off-Peak", p.PeriodName)
				assert.InDelta(t, 0.121409, p.DollarsPerKWH, 1e-6)
			}
		}
		for _, hr := range []int{7, 8, 12, 18, 22} {
			p, err = u.priceForTime(jun20Sat.Add(time.Duration(hr) * time.Hour))
			if assert.NoError(t, err) {
				assert.Equal(t, "Off-Peak", p.PeriodName)
				assert.InDelta(t, 0.167922, p.DollarsPerKWH, 1e-6)
			}
		}

		// Window 5 [2026-10-01, 2027-01-01): base + $0.047521
		// Winter Thu, Oct 15, 2026 -> $0.551096 Peak / $0.174609 Off-Peak / $0.123063 Super Off-Peak
		oct15Thu := time.Date(2026, time.October, 15, 0, 0, 0, 0, ptLocation)
		p, err = u.priceForTime(oct15Thu.Add(8 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.551096, p.DollarsPerKWH, 1e-6)
		}
		p, err = u.priceForTime(oct15Thu.Add(12 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.174609, p.DollarsPerKWH, 1e-6)
		}
		p, err = u.priceForTime(oct15Thu.Add(2 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.123063, p.DollarsPerKWH, 1e-6)
		}
		// Winter Saturday, Oct 17, 2026: 02:00 Super Off-Peak ($0.123063), 08:00 & 18:00 Off-Peak ($0.174609)
		oct17Sat := time.Date(2026, time.October, 17, 0, 0, 0, 0, ptLocation)
		p, err = u.priceForTime(oct17Sat.Add(2 * time.Hour))
		if assert.NoError(t, err) {
			assert.Equal(t, "Super Off-Peak", p.PeriodName)
			assert.InDelta(t, 0.123063, p.DollarsPerKWH, 1e-6)
		}
		p, err = u.priceForTime(oct17Sat.Add(8 * time.Hour))
		if assert.NoError(t, err) {
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.InDelta(t, 0.174609, p.DollarsPerKWH, 1e-6)
		}
	})

	t.Run("Holidays and Shifted Holiday Exclusions", func(t *testing.T) {
		u307 := &genericTOU{}
		require.NoError(t, u307.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pse",
			UtilityRate:     "pse_307",
		}))

		// MLK Day (Jan 19, 2026, in [2026-01-01, 2026-01-29) window): Mon, Jan 19 at 8:00 AM -> Off-Peak ($0.148065)
		p, err := u307.priceForTime(time.Date(2026, time.January, 19, 8, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.InDelta(t, 0.148065, p.DollarsPerKWH, 1e-6)
		}

		// Independence Day holiday shifting: July 4, 2026 is Saturday, so Friday, July 3rd is observed!
		// Fri, Jul 3, 2026 at 6:00 PM (in [2026-05-01, 2026-10-01) window) -> Off-Peak ($0.154064)
		p, err = u307.priceForTime(time.Date(2026, time.July, 3, 18, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.InDelta(t, 0.154064, p.DollarsPerKWH, 1e-6)
		}

		// Native American Heritage Day (Friday after Thanksgiving): Fri, Nov 27, 2026 at 8:00 AM -> Off-Peak ($0.155718)
		p, err = u307.priceForTime(time.Date(2026, time.November, 27, 8, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.InDelta(t, 0.155718, p.DollarsPerKWH, 1e-6)
		}

		// Verify Schedule 327 holiday preserves Super Off-Peak (23:00-07:00) and Off-Peak (07:00-23:00)
		u327 := &genericTOU{}
		require.NoError(t, u327.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pse",
			UtilityRate:     "pse_327",
		}))
		p, err = u327.priceForTime(time.Date(2026, time.November, 27, 2, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.Equal(t, "Super Off-Peak", p.PeriodName)
			assert.InDelta(t, 0.123063, p.DollarsPerKWH, 1e-6)
		}
		p, err = u327.priceForTime(time.Date(2026, time.November, 27, 8, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.InDelta(t, 0.174609, p.DollarsPerKWH, 1e-6)
		}
	})

	t.Run("2027 Schedule 307 and 327 Continuity", func(t *testing.T) {
		s307 := types.Settings{
			UtilityProvider: "pse",
			UtilityRate:     "pse_307",
		}
		u := &genericTOU{}
		require.NoError(t, u.ApplySettings(context.Background(), s307))

		// Tue, Feb 9, 2027 at 8:00 AM PT -> Winter On-Peak ($0.579966)
		p, err := u.priceForTime(time.Date(2027, time.February, 9, 8, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.579966, p.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0, p.ExportRateDollars(s307, []types.Price{p}), 1e-6)
		}
		// Tue, Jun 15, 2027 at 6:00 PM PT -> Summer On-Peak ($0.382707)
		p, err = u.priceForTime(time.Date(2027, time.June, 15, 18, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.382707, p.DollarsPerKWH, 1e-6)
		}
		// Sat, Jun 19, 2027 at 6:00 PM PT -> Summer Off-Peak ($0.155718)
		p, err = u.priceForTime(time.Date(2027, time.June, 19, 18, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.155718, p.DollarsPerKWH, 1e-6)
		}

		s327 := types.Settings{
			UtilityProvider: "pse",
			UtilityRate:     "pse_327",
		}
		require.NoError(t, u.ApplySettings(context.Background(), s327))

		// Tue, Feb 9, 2027: Winter Peak $0.551096, Winter Off-Peak $0.174609, Super Off-Peak $0.123063
		p, err = u.priceForTime(time.Date(2027, time.February, 9, 8, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.551096, p.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0, p.ExportRateDollars(s327, []types.Price{p}), 1e-6)
		}
		p, err = u.priceForTime(time.Date(2027, time.February, 9, 12, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.174609, p.DollarsPerKWH, 1e-6)
		}
		p, err = u.priceForTime(time.Date(2027, time.February, 9, 2, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.123063, p.DollarsPerKWH, 1e-6)
		}

		// Tue, Jun 15, 2027: Summer Peak $0.319360, Summer Off-Peak $0.169576
		p, err = u.priceForTime(time.Date(2027, time.June, 15, 8, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.319360, p.DollarsPerKWH, 1e-6)
		}
		p, err = u.priceForTime(time.Date(2027, time.June, 15, 12, 0, 0, 0, ptLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.169576, p.DollarsPerKWH, 1e-6)
		}
	})

	t.Run("Mid-Month and Window Transition Continuity", func(t *testing.T) {
		boundaries := []time.Time{
			time.Date(2026, time.January, 29, 0, 0, 0, 0, ptLocation),
			time.Date(2026, time.February, 1, 0, 0, 0, 0, ptLocation),
			time.Date(2026, time.April, 1, 0, 0, 0, 0, ptLocation),
			time.Date(2026, time.May, 1, 0, 0, 0, 0, ptLocation),
			time.Date(2026, time.October, 1, 0, 0, 0, 0, ptLocation),
			time.Date(2027, time.January, 1, 0, 0, 0, 0, ptLocation),
		}

		for _, rateID := range []string{"pse_7", "pse_307", "pse_327"} {
			u := &genericTOU{
				nowFunc: func() time.Time {
					return time.Date(2026, time.December, 5, 17, 0, 0, 0, ptLocation)
				},
			}
			require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
				UtilityProvider: "pse",
				UtilityRate:     rateID,
			}))

			for _, boundary := range boundaries {
				start := boundary.Add(-24 * time.Hour)
				end := boundary.Add(24 * time.Hour)
				prices, err := u.GetConfirmedPrices(context.Background(), start, end)
				require.NoError(t, err, "rate %s boundary %v", rateID, boundary)
				require.Len(t, prices, 48, "expected 48 contiguous hourly prices for %s across %v", rateID, boundary)
				for i, p := range prices {
					expectedStart := start.Add(time.Duration(i) * time.Hour)
					assert.True(t, p.TSStart.Equal(expectedStart), "%s boundary %v hour %d start mismatch", rateID, boundary, i)
					assert.True(t, p.TSEnd.Equal(expectedStart.Add(time.Hour)), "%s boundary %v hour %d end mismatch", rateID, boundary, i)
					assert.Greater(t, p.DollarsPerKWH, 0.10, "%s boundary %v hour %d positive import price", rateID, boundary, i)
				}
			}

			future, err := u.GetFuturePrices(context.Background())
			require.NoError(t, err, "GetFuturePrices for %s", rateID)
			assert.Len(t, future, 48, "expected 48 future hourly prices for %s", rateID)
		}
	})

	t.Run("Pre-2026 Fallback Window", func(t *testing.T) {
		winterWed := time.Date(2025, time.January, 15, 0, 0, 0, 0, ptLocation)
		summerMon := time.Date(2025, time.June, 16, 0, 0, 0, 0, ptLocation)

		// pse_7: $0.176523/kWh across winter and summer with 1:1 net metering
		s7 := types.Settings{
			UtilityProvider: "pse",
			UtilityRate:     "pse_7",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringCredits: true,
			},
		}
		u7 := &genericTOU{
			periods: psePeriods("pse_7", s7.UtilityRateOptions, []int{2025}),
		}
		p, err := u7.priceForTime(winterWed.Add(12 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.176523, p.DollarsPerKWH, 1e-6)
			assert.False(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.176523, p.ExportRateDollars(s7, []types.Price{p}), 1e-6)
		}
		p, err = u7.priceForTime(summerMon.Add(12 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.176523, p.DollarsPerKWH, 1e-6)
			assert.False(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.176523, p.ExportRateDollars(s7, []types.Price{p}), 1e-6)
		}

		// pse_307: $0.548575 Winter Peak, $0.362354 Summer Peak, $0.148065 Off-Peak ($0.00/kWh export)
		s307 := types.Settings{
			UtilityProvider: "pse",
			UtilityRate:     "pse_307",
		}
		u307 := &genericTOU{
			periods: psePeriods("pse_307", s307.UtilityRateOptions, []int{2025}),
		}
		p, err = u307.priceForTime(winterWed.Add(8 * time.Hour))
		if assert.NoError(t, err) {
			assert.Equal(t, "On-Peak", p.PeriodName)
			assert.InDelta(t, 0.548575, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0, p.GenerationCreditDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0, p.ExportRateDollars(s307, []types.Price{p}), 1e-6)
		}
		p, err = u307.priceForTime(winterWed.Add(12 * time.Hour))
		if assert.NoError(t, err) {
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.InDelta(t, 0.148065, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0, p.GenerationCreditDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0, p.ExportRateDollars(s307, []types.Price{p}), 1e-6)
		}
		p, err = u307.priceForTime(summerMon.Add(18 * time.Hour))
		if assert.NoError(t, err) {
			assert.Equal(t, "On-Peak", p.PeriodName)
			assert.InDelta(t, 0.362354, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0, p.GenerationCreditDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0, p.ExportRateDollars(s307, []types.Price{p}), 1e-6)
		}
		p, err = u307.priceForTime(summerMon.Add(8 * time.Hour))
		if assert.NoError(t, err) {
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.InDelta(t, 0.148065, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0, p.GenerationCreditDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0, p.ExportRateDollars(s307, []types.Price{p}), 1e-6)
		}

		// pse_327: $0.521191 Winter Peak, $0.165866 Winter Off-Peak, $0.302481 Summer Peak,
		// $0.161116 Summer Off-Peak, $0.117218 Super Off-Peak ($0.00/kWh export)
		s327 := types.Settings{
			UtilityProvider: "pse",
			UtilityRate:     "pse_327",
		}
		u327 := &genericTOU{
			periods: psePeriods("pse_327", s327.UtilityRateOptions, []int{2025}),
		}
		p, err = u327.priceForTime(winterWed.Add(8 * time.Hour))
		if assert.NoError(t, err) {
			assert.Equal(t, "On-Peak", p.PeriodName)
			assert.InDelta(t, 0.521191, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0, p.GenerationCreditDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0, p.ExportRateDollars(s327, []types.Price{p}), 1e-6)
		}
		p, err = u327.priceForTime(winterWed.Add(12 * time.Hour))
		if assert.NoError(t, err) {
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.InDelta(t, 0.165866, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0, p.GenerationCreditDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0, p.ExportRateDollars(s327, []types.Price{p}), 1e-6)
		}
		p, err = u327.priceForTime(winterWed.Add(2 * time.Hour))
		if assert.NoError(t, err) {
			assert.Equal(t, "Super Off-Peak", p.PeriodName)
			assert.InDelta(t, 0.117218, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0, p.GenerationCreditDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0, p.ExportRateDollars(s327, []types.Price{p}), 1e-6)
		}
		p, err = u327.priceForTime(summerMon.Add(8 * time.Hour))
		if assert.NoError(t, err) {
			assert.Equal(t, "On-Peak", p.PeriodName)
			assert.InDelta(t, 0.302481, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0, p.GenerationCreditDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0, p.ExportRateDollars(s327, []types.Price{p}), 1e-6)
		}
		p, err = u327.priceForTime(summerMon.Add(12 * time.Hour))
		if assert.NoError(t, err) {
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.InDelta(t, 0.161116, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0, p.GenerationCreditDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0, p.ExportRateDollars(s327, []types.Price{p}), 1e-6)
		}
		p, err = u327.priceForTime(summerMon.Add(2 * time.Hour))
		if assert.NoError(t, err) {
			assert.Equal(t, "Super Off-Peak", p.PeriodName)
			assert.InDelta(t, 0.117218, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0, p.GenerationCreditDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0, p.ExportRateDollars(s327, []types.Price{p}), 1e-6)
		}
	})
}
