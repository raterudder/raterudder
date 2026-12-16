package utility

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJCPLUtility(t *testing.T) {
	t.Run("Provider Metadata ListUtilities PreviewSite and 1-to-1 Net Metering", func(t *testing.T) {
		info := jcplUtilityInfo()
		assert.Equal(t, "jcpl", info.ID)
		assert.Equal(t, "Jersey Central Power & Light (JCP&L)", info.Name)
		assert.False(t, info.Hidden)

		if assert.Len(t, info.Rates, 2) {
			assert.Equal(t, "jcpl_rs", info.Rates[0].ID)
			assert.Equal(t, "Residential Service (RS)", info.Rates[0].Name)
			assert.Equal(t, "jcpl_rt", info.Rates[1].ID)
			assert.Equal(t, "Residential Time-of-Day (RT)", info.Rates[1].Name)

			for _, rate := range info.Rates {
				if assert.Len(t, rate.Options, 1) {
					assert.Equal(t, "netMeteringCredits", rate.Options[0].Field)
					assert.Equal(t, "Net Metering", rate.Options[0].Name)
					assert.Equal(t, types.UtilityOptionTypeSwitch, rate.Options[0].Type)
					assert.Equal(t, true, rate.Options[0].Default)
					assert.True(t, rate.Options[0].Hidden)
				}
			}
		}

		ctx := context.Background()
		m := Configured(nil)
		var found *types.UtilityProviderInfo
		for _, u := range m.ListUtilities() {
			if u.ID == "jcpl" {
				uCopy := u
				found = &uCopy
				break
			}
		}
		if assert.NotNil(t, found, "expected jcpl in Configured(nil).ListUtilities()") {
			assert.Equal(t, "Jersey Central Power & Light (JCP&L)", found.Name)
			assert.Len(t, found.Rates, 2)
		}

		previewRS, err := m.PreviewSite(ctx, types.Settings{
			UtilityProvider: "jcpl",
			UtilityRate:     "jcpl_rs",
		})
		require.NoError(t, err)
		rsPeriods, err := previewRS.GetPeriods(ctx)
		require.NoError(t, err)
		assert.Empty(t, rsPeriods, "flat jcpl_rs schedule must return empty GetPeriods")

		siteRT, err := m.Site(ctx, "mock-site-jcpl-rt", types.Settings{
			UtilityProvider: "jcpl",
			UtilityRate:     "jcpl_rt",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringCredits: true,
			},
		})
		require.NoError(t, err)
		rtPeriods, err := siteRT.GetPeriods(ctx)
		require.NoError(t, err)
		names := make(map[string]bool)
		for _, p := range rtPeriods {
			names[p.Name] = true
		}
		assert.True(t, names["On-Peak"])
		assert.True(t, names["Off-Peak"])
	})

	t.Run("Service Classification RS Across All 2026 and 2027 Seasonal Windows", func(t *testing.T) {
		u := &genericTOU{}
		require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "jcpl",
			UtilityRate:     "jcpl_rs",
		}))

		settings := types.Settings{
			UtilityProvider: "jcpl",
			UtilityRate:     "jcpl_rs",
		}

		// Jan-May 2026 Winter: $0.214305/kWh
		pJan2026, err := u.priceForTime(time.Date(2026, time.January, 15, 14, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.214305, pJan2026.DollarsPerKWH, 1e-6)
		assert.Zero(t, pJan2026.GridUseDollarsPerKWH)
		assert.False(t, pJan2026.SeparateGenerationCredit)
		assert.InDelta(t, 0.214305, pJan2026.ExportRateDollars(settings, nil), 1e-6)
		assert.Empty(t, pJan2026.PeriodName)

		pMayEnd2026, err := u.priceForTime(time.Date(2026, time.May, 31, 23, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.214305, pMayEnd2026.DollarsPerKWH, 1e-6)

		// Jun-Sep 2026 Summer (Tier 1 <= 600 kWh/mo): $0.189056/kWh
		pJunStart2026, err := u.priceForTime(time.Date(2026, time.June, 1, 0, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.189056, pJunStart2026.DollarsPerKWH, 1e-6)
		assert.Zero(t, pJunStart2026.GridUseDollarsPerKWH)
		assert.False(t, pJunStart2026.SeparateGenerationCredit)
		assert.InDelta(t, 0.189056, pJunStart2026.ExportRateDollars(settings, nil), 1e-6)
		assert.Empty(t, pJunStart2026.PeriodName)

		pSepEnd2026, err := u.priceForTime(time.Date(2026, time.September, 30, 23, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.189056, pSepEnd2026.DollarsPerKWH, 1e-6)

		// Oct-Dec 2026 Winter: $0.214305/kWh
		pOctStart2026, err := u.priceForTime(time.Date(2026, time.October, 1, 0, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.214305, pOctStart2026.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.214305, pOctStart2026.ExportRateDollars(settings, nil), 1e-6)

		// Jan-May 2027 Winter: $0.214305/kWh
		pFeb2027, err := u.priceForTime(time.Date(2027, time.February, 15, 12, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.214305, pFeb2027.DollarsPerKWH, 1e-6)

		// Jun-Sep 2027 Summer: $0.189056/kWh
		pJul2027, err := u.priceForTime(time.Date(2027, time.July, 20, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.189056, pJul2027.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.189056, pJul2027.ExportRateDollars(settings, nil), 1e-6)

		// Oct-Dec 2027 Winter: $0.214305/kWh
		pNov2027, err := u.priceForTime(time.Date(2027, time.November, 10, 18, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.214305, pNov2027.DollarsPerKWH, 1e-6)
	})

	t.Run("Service Classification RT Fixed EST Windows Holidays and DST Coverage", func(t *testing.T) {
		u := &genericTOU{}
		require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "jcpl",
			UtilityRate:     "jcpl_rt",
		}))

		settings := types.Settings{
			UtilityProvider: "jcpl",
			UtilityRate:     "jcpl_rt",
		}

		// Verify all periods uniformly use estLocation (UTC-5) for Start, End, and LocationPtr
		fees := jcplPeriods("jcpl_rt", []int{2026, 2027})
		require.NotEmpty(t, fees)
		for _, p := range fees {
			assert.Same(t, estLocation, p.LocationPtr)
			assert.Equal(t, "EST", p.Start.Location().String())
			assert.Equal(t, "EST", p.End.Location().String())
		}

		namedPeriods, err := u.GetPeriods(context.Background())
		require.NoError(t, err)
		require.NotEmpty(t, namedPeriods)

		// Verify 24-hour namedPeriodsCoverDay across spring/fall DST transitions and seasonal boundaries
		assert.True(t, namedPeriodsCoverDay(namedPeriods, time.Date(2026, time.March, 8, 12, 0, 0, 0, etLocation)))
		assert.True(t, namedPeriodsCoverDay(namedPeriods, time.Date(2026, time.June, 1, 12, 0, 0, 0, etLocation)))
		assert.True(t, namedPeriodsCoverDay(namedPeriods, time.Date(2026, time.October, 1, 12, 0, 0, 0, etLocation)))
		assert.True(t, namedPeriodsCoverDay(namedPeriods, time.Date(2026, time.November, 1, 12, 0, 0, 0, etLocation)))
		assert.True(t, namedPeriodsCoverDay(namedPeriods, time.Date(2027, time.March, 14, 12, 0, 0, 0, etLocation)))
		assert.True(t, namedPeriodsCoverDay(namedPeriods, time.Date(2027, time.November, 7, 12, 0, 0, 0, etLocation)))

		// 1. Winter EST (Tue Jan 20, 2026): On-Peak 08:00-20:00 EST ($0.259626 / $0.169245)
		pWinter7amEST, err := u.priceForTime(time.Date(2026, time.January, 20, 7, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pWinter7amEST.PeriodName)
		assert.InDelta(t, 0.169245, pWinter7amEST.DollarsPerKWH, 1e-6)
		assert.Zero(t, pWinter7amEST.GridUseDollarsPerKWH)
		assert.False(t, pWinter7amEST.SeparateGenerationCredit)
		assert.InDelta(t, 0.169245, pWinter7amEST.ExportRateDollars(settings, nil), 1e-6)

		pWinter8amEST, err := u.priceForTime(time.Date(2026, time.January, 20, 8, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pWinter8amEST.PeriodName)
		assert.InDelta(t, 0.259626, pWinter8amEST.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.259626, pWinter8amEST.ExportRateDollars(settings, nil), 1e-6)

		pWinter7pmEST, err := u.priceForTime(time.Date(2026, time.January, 20, 19, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pWinter7pmEST.PeriodName)
		assert.InDelta(t, 0.259626, pWinter7pmEST.DollarsPerKWH, 1e-6)

		pWinter8pmEST, err := u.priceForTime(time.Date(2026, time.January, 20, 20, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pWinter8pmEST.PeriodName)
		assert.InDelta(t, 0.169245, pWinter8pmEST.DollarsPerKWH, 1e-6)

		// 2. Winter EDT (Wed Apr 15, 2026): 08:00 EDT (=07:00 EST) Off-Peak; 09:00-21:00 EDT (=08:00-20:00 EST) On-Peak ($0.259626 / $0.169245)
		pApr8amEDT, err := u.priceForTime(time.Date(2026, time.April, 15, 8, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pApr8amEDT.PeriodName)
		assert.InDelta(t, 0.169245, pApr8amEDT.DollarsPerKWH, 1e-6)

		pApr9amEDT, err := u.priceForTime(time.Date(2026, time.April, 15, 9, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pApr9amEDT.PeriodName)
		assert.InDelta(t, 0.259626, pApr9amEDT.DollarsPerKWH, 1e-6)

		pApr8pmEDT, err := u.priceForTime(time.Date(2026, time.April, 15, 20, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pApr8pmEDT.PeriodName)
		assert.InDelta(t, 0.259626, pApr8pmEDT.DollarsPerKWH, 1e-6)

		pApr9pmEDT, err := u.priceForTime(time.Date(2026, time.April, 15, 21, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pApr9pmEDT.PeriodName)
		assert.InDelta(t, 0.169245, pApr9pmEDT.DollarsPerKWH, 1e-6)

		// 3. Summer EDT (Tue Jul 14, 2026): 09:00-21:00 EDT On-Peak ($0.279174 / $0.161175)
		pJul8amEDT, err := u.priceForTime(time.Date(2026, time.July, 14, 8, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pJul8amEDT.PeriodName)
		assert.InDelta(t, 0.161175, pJul8amEDT.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.161175, pJul8amEDT.ExportRateDollars(settings, nil), 1e-6)

		pJul9amEDT, err := u.priceForTime(time.Date(2026, time.July, 14, 9, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pJul9amEDT.PeriodName)
		assert.InDelta(t, 0.279174, pJul9amEDT.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.279174, pJul9amEDT.ExportRateDollars(settings, nil), 1e-6)

		pJul8pmEDT, err := u.priceForTime(time.Date(2026, time.July, 14, 20, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pJul8pmEDT.PeriodName)
		assert.InDelta(t, 0.279174, pJul8pmEDT.DollarsPerKWH, 1e-6)

		pJul9pmEDT, err := u.priceForTime(time.Date(2026, time.July, 14, 21, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pJul9pmEDT.PeriodName)
		assert.InDelta(t, 0.161175, pJul9pmEDT.DollarsPerKWH, 1e-6)

		// 4. Weekends remain Off-Peak in both Winter and Summer
		pWinterWeekend, err := u.priceForTime(time.Date(2026, time.January, 24, 14, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pWinterWeekend.PeriodName)
		assert.InDelta(t, 0.169245, pWinterWeekend.DollarsPerKWH, 1e-6)

		pSummerWeekend, err := u.priceForTime(time.Date(2026, time.August, 15, 14, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pSummerWeekend.PeriodName)
		assert.InDelta(t, 0.161175, pSummerWeekend.DollarsPerKWH, 1e-6)

		// 5. Weekday holidays stay On-Peak (no holiday exclusions)
		pJul3HolidayPeak, err := u.priceForTime(time.Date(2026, time.July, 3, 12, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pJul3HolidayPeak.PeriodName)
		assert.InDelta(t, 0.279174, pJul3HolidayPeak.DollarsPerKWH, 1e-6)

		pLaborDayPeak, err := u.priceForTime(time.Date(2026, time.September, 7, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pLaborDayPeak.PeriodName)
		assert.InDelta(t, 0.279174, pLaborDayPeak.DollarsPerKWH, 1e-6)

		pXmasPeak, err := u.priceForTime(time.Date(2026, time.December, 25, 12, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pXmasPeak.PeriodName)
		assert.InDelta(t, 0.259626, pXmasPeak.DollarsPerKWH, 1e-6)

		pNewYears2027Peak, err := u.priceForTime(time.Date(2027, time.January, 1, 10, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pNewYears2027Peak.PeriodName)
		assert.InDelta(t, 0.259626, pNewYears2027Peak.DollarsPerKWH, 1e-6)

		// 6. Summer 2027 EDT (Tue Jul 20, 2027): 09:00-21:00 EDT On-Peak ($0.279174 / $0.161175)
		pJul2027EDT8am, err := u.priceForTime(time.Date(2027, time.July, 20, 8, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pJul2027EDT8am.PeriodName)
		assert.InDelta(t, 0.161175, pJul2027EDT8am.DollarsPerKWH, 1e-6)

		pJul2027EDT9am, err := u.priceForTime(time.Date(2027, time.July, 20, 9, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pJul2027EDT9am.PeriodName)
		assert.InDelta(t, 0.279174, pJul2027EDT9am.DollarsPerKWH, 1e-6)

		pJul2027EDT8pm, err := u.priceForTime(time.Date(2027, time.July, 20, 20, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pJul2027EDT8pm.PeriodName)
		assert.InDelta(t, 0.279174, pJul2027EDT8pm.DollarsPerKWH, 1e-6)

		pJul2027EDT9pm, err := u.priceForTime(time.Date(2027, time.July, 20, 21, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pJul2027EDT9pm.PeriodName)
		assert.InDelta(t, 0.161175, pJul2027EDT9pm.DollarsPerKWH, 1e-6)

		// 7. Oct-Dec 2027 Winter EST (Wed Nov 10, 2027): 08:00-20:00 EST On-Peak ($0.259626 / $0.169245)
		pNov2027EST8am, err := u.priceForTime(time.Date(2027, time.November, 10, 8, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pNov2027EST8am.PeriodName)
		assert.InDelta(t, 0.259626, pNov2027EST8am.DollarsPerKWH, 1e-6)

		pNov2027EST8pm, err := u.priceForTime(time.Date(2027, time.November, 10, 20, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pNov2027EST8pm.PeriodName)
		assert.InDelta(t, 0.169245, pNov2027EST8pm.DollarsPerKWH, 1e-6)
	})
}
