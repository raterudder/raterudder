package utility

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPSEGUtility(t *testing.T) {
	t.Run("Provider Metadata ListUtilities PreviewSite and 1-to-1 Net Metering", func(t *testing.T) {
		info := psegUtilityInfo()
		assert.Equal(t, "pseg", info.ID)
		assert.Equal(t, "Public Service Electric and Gas (PSE&G)", info.Name)
		assert.False(t, info.Hidden)

		if assert.Len(t, info.Rates, 3) {
			assert.Equal(t, "pseg_rs", info.Rates[0].ID)
			assert.Equal(t, "Residential Service (RS)", info.Rates[0].Name)
			assert.Equal(t, "pseg_rs_tou_3p", info.Rates[1].ID)
			assert.Equal(t, "Residential Time-of-Use 3-Period (RS-TOU 3P)", info.Rates[1].Name)
			assert.Equal(t, "pseg_rlm", info.Rates[2].ID)
			assert.Equal(t, "Residential Load Management (RLM - Legacy)", info.Rates[2].Name)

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
			if u.ID == "pseg" {
				uCopy := u
				found = &uCopy
				break
			}
		}
		if assert.NotNil(t, found, "expected pseg in Configured(nil).ListUtilities()") {
			assert.Equal(t, "Public Service Electric and Gas (PSE&G)", found.Name)
			assert.Len(t, found.Rates, 3)
		}

		previewRS, err := m.PreviewSite(ctx, types.Settings{
			UtilityProvider: "pseg",
			UtilityRate:     "pseg_rs",
		})
		require.NoError(t, err)
		rsPeriods, err := previewRS.GetPeriods(ctx)
		require.NoError(t, err)
		assert.Empty(t, rsPeriods, "flat pseg_rs schedule must return empty GetPeriods")

		siteTOU, err := m.Site(ctx, "mock-site-pseg-tou", types.Settings{
			UtilityProvider: "pseg",
			UtilityRate:     "pseg_rs_tou_3p",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringCredits: true,
			},
		})
		require.NoError(t, err)
		touPeriods, err := siteTOU.GetPeriods(ctx)
		require.NoError(t, err)
		names := make(map[string]bool)
		for _, p := range touPeriods {
			names[p.Name] = true
		}
		assert.True(t, names["On-Peak"])
		assert.True(t, names["Mid-Peak"])
		assert.True(t, names["Off-Peak"])
	})

	t.Run("Rate Schedule RS Across All 2026 and 2027 Windows", func(t *testing.T) {
		u := &genericTOU{}
		require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pseg",
			UtilityRate:     "pseg_rs",
		}))

		settings := types.Settings{
			UtilityProvider: "pseg",
			UtilityRate:     "pseg_rs",
		}

		// Jan-Feb 2026 (with -$0.005328/kWh Sheet 81 credit): $0.253216/kWh
		pJan, err := u.priceForTime(time.Date(2026, time.January, 15, 14, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.253216, pJan.DollarsPerKWH, 1e-6)
		assert.Zero(t, pJan.GridUseDollarsPerKWH)
		assert.False(t, pJan.SeparateGenerationCredit)
		assert.InDelta(t, 0.253216, pJan.ExportRateDollars(settings, nil), 1e-6)
		assert.Empty(t, pJan.PeriodName)

		pFebEnd, err := u.priceForTime(time.Date(2026, time.February, 28, 23, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.253216, pFebEnd.DollarsPerKWH, 1e-6)

		// Mar-May 2026 ($0.00/kWh Sheet 81 reconciliation): $0.258544/kWh
		pMarStart, err := u.priceForTime(time.Date(2026, time.March, 1, 0, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.258544, pMarStart.DollarsPerKWH, 1e-6)

		pMayEnd, err := u.priceForTime(time.Date(2026, time.May, 31, 23, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.258544, pMayEnd.DollarsPerKWH, 1e-6)

		// Jun 1 - Jul 14, 2026 (NJ BPU Order ER25040190): $0.280858/kWh
		pJunStart, err := u.priceForTime(time.Date(2026, time.June, 1, 0, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.280858, pJunStart.DollarsPerKWH, 1e-6)

		pJul14End, err := u.priceForTime(time.Date(2026, time.July, 14, 23, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.280858, pJul14End.DollarsPerKWH, 1e-6)

		// Jul 15 - Sep 30, 2026 (transmission update): $0.285647/kWh
		pJul15Start, err := u.priceForTime(time.Date(2026, time.July, 15, 0, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.285647, pJul15Start.DollarsPerKWH, 1e-6)

		pSep30End, err := u.priceForTime(time.Date(2026, time.September, 30, 23, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.285647, pSep30End.DollarsPerKWH, 1e-6)

		// Oct-Dec 2026 (Tariff No. 17 Non-Summer): $0.253231/kWh
		pOct1Start, err := u.priceForTime(time.Date(2026, time.October, 1, 0, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.253231, pOct1Start.DollarsPerKWH, 1e-6)

		// Jan-May 2027 (Non-Summer): $0.253231/kWh
		pFeb2027, err := u.priceForTime(time.Date(2027, time.February, 15, 12, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.253231, pFeb2027.DollarsPerKWH, 1e-6)

		// Jun-Sep 2027 (Summer Tier 1): $0.286007/kWh
		pJul2027, err := u.priceForTime(time.Date(2027, time.July, 20, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.286007, pJul2027.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.286007, pJul2027.ExportRateDollars(settings, nil), 1e-6)

		// Oct-Dec 2027 (Non-Summer): $0.253231/kWh
		pNov2027, err := u.priceForTime(time.Date(2027, time.November, 10, 18, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.253231, pNov2027.DollarsPerKWH, 1e-6)
	})

	t.Run("Rate Schedule RS-TOU 3P Windows Rates Weekends and Net Metering", func(t *testing.T) {
		u := &genericTOU{}
		require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pseg",
			UtilityRate:     "pseg_rs_tou_3p",
		}))

		settings := types.Settings{
			UtilityProvider: "pseg",
			UtilityRate:     "pseg_rs_tou_3p",
		}

		// 1. Jan-Feb 2026: Weekday Tue Jan 20, 2026 ($0.379461 / $0.259896 / $0.099462)
		janOffPeak, err := u.priceForTime(time.Date(2026, time.January, 20, 5, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", janOffPeak.PeriodName)
		assert.InDelta(t, 0.099462, janOffPeak.DollarsPerKWH, 1e-6)
		assert.False(t, janOffPeak.SeparateGenerationCredit)
		assert.InDelta(t, 0.099462, janOffPeak.ExportRateDollars(settings, nil), 1e-6)

		janMidMorning, err := u.priceForTime(time.Date(2026, time.January, 20, 6, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Mid-Peak", janMidMorning.PeriodName)
		assert.InDelta(t, 0.259896, janMidMorning.DollarsPerKWH, 1e-6)

		janMidAfternoon, err := u.priceForTime(time.Date(2026, time.January, 20, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Mid-Peak", janMidAfternoon.PeriodName)
		assert.InDelta(t, 0.259896, janMidAfternoon.DollarsPerKWH, 1e-6)

		janOnPeakStart, err := u.priceForTime(time.Date(2026, time.January, 20, 16, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", janOnPeakStart.PeriodName)
		assert.InDelta(t, 0.379461, janOnPeakStart.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.379461, janOnPeakStart.ExportRateDollars(settings, nil), 1e-6)

		janOnPeakEnd, err := u.priceForTime(time.Date(2026, time.January, 20, 20, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", janOnPeakEnd.PeriodName)
		assert.InDelta(t, 0.379461, janOnPeakEnd.DollarsPerKWH, 1e-6)

		janLateMid, err := u.priceForTime(time.Date(2026, time.January, 20, 21, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Mid-Peak", janLateMid.PeriodName)
		assert.InDelta(t, 0.259896, janLateMid.DollarsPerKWH, 1e-6)

		// Weekend Sat Jan 24, 2026: 00:00-06:00 Off-Peak, 06:00-24:00 Mid-Peak (no On-Peak at 17:00)
		satOffPeak, err := u.priceForTime(time.Date(2026, time.January, 24, 3, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", satOffPeak.PeriodName)
		assert.InDelta(t, 0.099462, satOffPeak.DollarsPerKWH, 1e-6)

		satEveningMid, err := u.priceForTime(time.Date(2026, time.January, 24, 17, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Mid-Peak", satEveningMid.PeriodName)
		assert.InDelta(t, 0.259896, satEveningMid.DollarsPerKWH, 1e-6)

		// 2. Mar-May 2026: Wed Apr 15, 2026 ($0.384789 / $0.265224 / $0.104790)
		aprOnPeak, err := u.priceForTime(time.Date(2026, time.April, 15, 17, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", aprOnPeak.PeriodName)
		assert.InDelta(t, 0.384789, aprOnPeak.DollarsPerKWH, 1e-6)

		aprMidPeak, err := u.priceForTime(time.Date(2026, time.April, 15, 12, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Mid-Peak", aprMidPeak.PeriodName)
		assert.InDelta(t, 0.265224, aprMidPeak.DollarsPerKWH, 1e-6)

		aprOffPeak, err := u.priceForTime(time.Date(2026, time.April, 15, 2, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", aprOffPeak.PeriodName)
		assert.InDelta(t, 0.104790, aprOffPeak.DollarsPerKWH, 1e-6)

		// 3. Jun 1 - Jul 14, 2026: Mon Jun 15, 2026 ($0.591895 / $0.260739 / $0.095615)
		junOnPeak, err := u.priceForTime(time.Date(2026, time.June, 15, 17, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", junOnPeak.PeriodName)
		assert.InDelta(t, 0.591895, junOnPeak.DollarsPerKWH, 1e-6)

		junMidPeak, err := u.priceForTime(time.Date(2026, time.June, 15, 10, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Mid-Peak", junMidPeak.PeriodName)
		assert.InDelta(t, 0.260739, junMidPeak.DollarsPerKWH, 1e-6)

		junOffPeak, err := u.priceForTime(time.Date(2026, time.June, 15, 4, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", junOffPeak.PeriodName)
		assert.InDelta(t, 0.095615, junOffPeak.DollarsPerKWH, 1e-6)

		// 4. Jul 15 - Sep 30, 2026: Wed Jul 15, 2026 ($0.602850 / $0.266216 / $0.095615)
		julOnPeak, err := u.priceForTime(time.Date(2026, time.July, 15, 17, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", julOnPeak.PeriodName)
		assert.InDelta(t, 0.602850, julOnPeak.DollarsPerKWH, 1e-6)

		julMidPeak, err := u.priceForTime(time.Date(2026, time.July, 15, 10, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Mid-Peak", julMidPeak.PeriodName)
		assert.InDelta(t, 0.266216, julMidPeak.DollarsPerKWH, 1e-6)

		julOffPeak, err := u.priceForTime(time.Date(2026, time.July, 15, 4, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", julOffPeak.PeriodName)
		assert.InDelta(t, 0.095615, julOffPeak.DollarsPerKWH, 1e-6)

		// 5. Oct 2026 - May 2027 & Oct-Dec 2027 Non-Summer: ($0.382736 / $0.260048 / $0.102011)
		octOnPeak, err := u.priceForTime(time.Date(2026, time.October, 15, 18, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", octOnPeak.PeriodName)
		assert.InDelta(t, 0.382736, octOnPeak.DollarsPerKWH, 1e-6)

		octMidPeak, err := u.priceForTime(time.Date(2026, time.October, 15, 12, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Mid-Peak", octMidPeak.PeriodName)
		assert.InDelta(t, 0.260048, octMidPeak.DollarsPerKWH, 1e-6)

		octOffPeak, err := u.priceForTime(time.Date(2026, time.October, 15, 1, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", octOffPeak.PeriodName)
		assert.InDelta(t, 0.102011, octOffPeak.DollarsPerKWH, 1e-6)

		mar2027OnPeak, err := u.priceForTime(time.Date(2027, time.March, 10, 17, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", mar2027OnPeak.PeriodName)
		assert.InDelta(t, 0.382736, mar2027OnPeak.DollarsPerKWH, 1e-6)

		nov2027OnPeak, err := u.priceForTime(time.Date(2027, time.November, 10, 17, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", nov2027OnPeak.PeriodName)
		assert.InDelta(t, 0.382736, nov2027OnPeak.DollarsPerKWH, 1e-6)

		// 6. Jun-Sep 2027 Summer: ($0.603865 / $0.266204 / $0.095133)
		jul2027OnPeak, err := u.priceForTime(time.Date(2027, time.July, 20, 18, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", jul2027OnPeak.PeriodName)
		assert.InDelta(t, 0.603865, jul2027OnPeak.DollarsPerKWH, 1e-6)

		jul2027MidPeak, err := u.priceForTime(time.Date(2027, time.July, 20, 12, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Mid-Peak", jul2027MidPeak.PeriodName)
		assert.InDelta(t, 0.266204, jul2027MidPeak.DollarsPerKWH, 1e-6)

		jul2027OffPeak, err := u.priceForTime(time.Date(2027, time.July, 20, 3, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", jul2027OffPeak.PeriodName)
		assert.InDelta(t, 0.095133, jul2027OffPeak.DollarsPerKWH, 1e-6)
	})

	t.Run("RS-TOU 3P Six PJM NERC Holidays and Weekend Shifts", func(t *testing.T) {
		assert.Equal(t, []string{
			"2026-01-01", // New Year's Day (Thursday)
			"2026-05-25", // Memorial Day (Monday)
			"2026-07-03", // Independence Day observed (Saturday Jul 4 -> Friday Jul 3)
			"2026-09-07", // Labor Day (Monday)
			"2026-11-26", // Thanksgiving Day (Thursday)
			"2026-12-25", // Christmas Day (Friday)
		}, getPSEGHolidays(2026))

		assert.Equal(t, []string{
			"2027-01-01", // New Year's Day (Friday)
			"2027-05-31", // Memorial Day (Monday)
			"2027-07-05", // Independence Day observed (Sunday Jul 4 -> Monday Jul 5)
			"2027-09-06", // Labor Day (Monday)
			"2027-11-25", // Thanksgiving Day (Thursday)
			"2027-12-24", // Christmas Day observed (Saturday Dec 25 -> Friday Dec 24)
			"2027-12-31", // 2028 New Year's Day observed (Saturday Jan 1, 2028 -> Friday Dec 31, 2027)
		}, getPSEGHolidays(2027))

		u := &genericTOU{}
		require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pseg",
			UtilityRate:     "pseg_rs_tou_3p",
		}))

		// Observed Independence Day Friday 2026-07-03: 17:00 is Mid-Peak ($0.260739), 03:00 stays Off-Peak ($0.095615)
		pJul3PeakHour, err := u.priceForTime(time.Date(2026, time.July, 3, 17, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Mid-Peak", pJul3PeakHour.PeriodName)
		assert.InDelta(t, 0.260739, pJul3PeakHour.DollarsPerKWH, 1e-6)

		pJul3Overnight, err := u.priceForTime(time.Date(2026, time.July, 3, 3, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pJul3Overnight.PeriodName)
		assert.InDelta(t, 0.095615, pJul3Overnight.DollarsPerKWH, 1e-6)

		// Non-PJM holiday MLK Day Monday 2026-01-19 & Christmas Eve Thursday 2026-12-24 remain On-Peak at 17:00
		pMLK2026, err := u.priceForTime(time.Date(2026, time.January, 19, 17, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pMLK2026.PeriodName)
		assert.InDelta(t, 0.379461, pMLK2026.DollarsPerKWH, 1e-6)

		pXmasEve2026, err := u.priceForTime(time.Date(2026, time.December, 24, 17, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pXmasEve2026.PeriodName)
		assert.InDelta(t, 0.382736, pXmasEve2026.DollarsPerKWH, 1e-6)

		// Observed Independence Day Monday 2027-07-05 -> Mid-Peak ($0.266204) at 17:00
		pJul52027, err := u.priceForTime(time.Date(2027, time.July, 5, 17, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Mid-Peak", pJul52027.PeriodName)
		assert.InDelta(t, 0.266204, pJul52027.DollarsPerKWH, 1e-6)

		// Observed Christmas Day Friday 2027-12-24 -> Mid-Peak ($0.260048) at 17:00, Off-Peak ($0.102011) at 02:00
		pDec242027, err := u.priceForTime(time.Date(2027, time.December, 24, 17, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Mid-Peak", pDec242027.PeriodName)
		assert.InDelta(t, 0.260048, pDec242027.DollarsPerKWH, 1e-6)

		pDec242027Night, err := u.priceForTime(time.Date(2027, time.December, 24, 2, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pDec242027Night.PeriodName)
		assert.InDelta(t, 0.102011, pDec242027Night.DollarsPerKWH, 1e-6)

		// Observed 2028 New Year's Day Friday 2027-12-31 -> Mid-Peak ($0.260048) at 17:00
		pDec312027, err := u.priceForTime(time.Date(2027, time.December, 31, 17, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Mid-Peak", pDec312027.PeriodName)
		assert.InDelta(t, 0.260048, pDec312027.DollarsPerKWH, 1e-6)
	})

	t.Run("Rate Schedule RLM Fixed EST Windows Holidays and DST Coverage", func(t *testing.T) {
		u := &genericTOU{}
		require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pseg",
			UtilityRate:     "pseg_rlm",
		}))

		// Verify all periods uniformly use estLocation (UTC-5) for Start, End, and LocationPtr
		fees := psegPeriods("pseg_rlm", []int{2026, 2027})
		require.NotEmpty(t, fees)
		for _, p := range fees {
			assert.Same(t, estLocation, p.LocationPtr)
			assert.Equal(t, "EST", p.Start.Location().String())
			assert.Equal(t, "EST", p.End.Location().String())
		}

		namedPeriods, err := u.GetPeriods(context.Background())
		require.NoError(t, err)
		require.NotEmpty(t, namedPeriods)

		// Verify 24-hour namedPeriodsCoverDay across spring DST, July 15 transition, fall DST, and 2027
		assert.True(t, namedPeriodsCoverDay(namedPeriods, time.Date(2026, time.March, 8, 12, 0, 0, 0, etLocation)))
		assert.True(t, namedPeriodsCoverDay(namedPeriods, time.Date(2026, time.July, 15, 12, 0, 0, 0, etLocation)))
		assert.True(t, namedPeriodsCoverDay(namedPeriods, time.Date(2026, time.November, 1, 12, 0, 0, 0, etLocation)))
		assert.True(t, namedPeriodsCoverDay(namedPeriods, time.Date(2027, time.March, 14, 12, 0, 0, 0, etLocation)))
		assert.True(t, namedPeriodsCoverDay(namedPeriods, time.Date(2027, time.November, 7, 12, 0, 0, 0, etLocation)))

		// 1. Winter EST (Tue Jan 20, 2026): On-Peak 07:00-21:00 EST ($0.407671 / $0.116265)
		pWinter6amEST, err := u.priceForTime(time.Date(2026, time.January, 20, 6, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pWinter6amEST.PeriodName)
		assert.InDelta(t, 0.116265, pWinter6amEST.DollarsPerKWH, 1e-6)

		pWinter7amEST, err := u.priceForTime(time.Date(2026, time.January, 20, 7, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pWinter7amEST.PeriodName)
		assert.InDelta(t, 0.407671, pWinter7amEST.DollarsPerKWH, 1e-6)

		pWinter8pmEST, err := u.priceForTime(time.Date(2026, time.January, 20, 20, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pWinter8pmEST.PeriodName)
		assert.InDelta(t, 0.407671, pWinter8pmEST.DollarsPerKWH, 1e-6)

		pWinter9pmEST, err := u.priceForTime(time.Date(2026, time.January, 20, 21, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pWinter9pmEST.PeriodName)
		assert.InDelta(t, 0.116265, pWinter9pmEST.DollarsPerKWH, 1e-6)

		// 2. Mar-May 2026 EDT (Wed Apr 15, 2026): 07:00 EDT (=06:00 EST) is Off-Peak; 08:00-22:00 EDT (=07:00-21:00 EST) is On-Peak ($0.412999 / $0.121593)
		pApr7amEDT, err := u.priceForTime(time.Date(2026, time.April, 15, 7, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pApr7amEDT.PeriodName)
		assert.InDelta(t, 0.121593, pApr7amEDT.DollarsPerKWH, 1e-6)

		pApr8amEDT, err := u.priceForTime(time.Date(2026, time.April, 15, 8, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pApr8amEDT.PeriodName)
		assert.InDelta(t, 0.412999, pApr8amEDT.DollarsPerKWH, 1e-6)

		pApr9pmEDT, err := u.priceForTime(time.Date(2026, time.April, 15, 21, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pApr9pmEDT.PeriodName)
		assert.InDelta(t, 0.412999, pApr9pmEDT.DollarsPerKWH, 1e-6)

		pApr10pmEDT, err := u.priceForTime(time.Date(2026, time.April, 15, 22, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pApr10pmEDT.PeriodName)
		assert.InDelta(t, 0.121593, pApr10pmEDT.DollarsPerKWH, 1e-6)

		// 3. Jun 1 - Jul 14, 2026 EDT ($0.502249 / $0.106948) and weekday holiday (Fri Jul 3, 2026 stays On-Peak)
		pJul3HolidayPeak, err := u.priceForTime(time.Date(2026, time.July, 3, 12, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pJul3HolidayPeak.PeriodName)
		assert.InDelta(t, 0.502249, pJul3HolidayPeak.DollarsPerKWH, 1e-6)

		pJunOffPeak, err := u.priceForTime(time.Date(2026, time.June, 15, 7, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pJunOffPeak.PeriodName)
		assert.InDelta(t, 0.106948, pJunOffPeak.DollarsPerKWH, 1e-6)

		// 4. Jul 15 - Sep 30, 2026 EDT ($0.516343 / $0.106948) including Labor Day Mon Sep 7, 2026 On-Peak
		pLaborDayPeak, err := u.priceForTime(time.Date(2026, time.September, 7, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pLaborDayPeak.PeriodName)
		assert.InDelta(t, 0.516343, pLaborDayPeak.DollarsPerKWH, 1e-6)

		pAugWeekend, err := u.priceForTime(time.Date(2026, time.August, 15, 14, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pAugWeekend.PeriodName)
		assert.InDelta(t, 0.106948, pAugWeekend.DollarsPerKWH, 1e-6)

		// 5. Oct 2026 - May 2027 & Oct-Dec 2027 Non-Summer ($0.409477 / $0.117321) including Christmas Fri Dec 25, 2026 On-Peak
		pXmasPeak, err := u.priceForTime(time.Date(2026, time.December, 25, 12, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pXmasPeak.PeriodName)
		assert.InDelta(t, 0.409477, pXmasPeak.DollarsPerKWH, 1e-6)

		pDecOffPeak, err := u.priceForTime(time.Date(2026, time.December, 25, 21, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pDecOffPeak.PeriodName)
		assert.InDelta(t, 0.117321, pDecOffPeak.DollarsPerKWH, 1e-6)

		pDec312027Peak, err := u.priceForTime(time.Date(2027, time.December, 31, 10, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pDec312027Peak.PeriodName)
		assert.InDelta(t, 0.409477, pDec312027Peak.DollarsPerKWH, 1e-6)

		// 6. Jun-Sep 2027 Summer ($0.517145 / $0.106317): 08:00-22:00 EDT On-Peak
		pJul2027EDT7am, err := u.priceForTime(time.Date(2027, time.July, 20, 7, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pJul2027EDT7am.PeriodName)
		assert.InDelta(t, 0.106317, pJul2027EDT7am.DollarsPerKWH, 1e-6)

		pJul2027EDT8am, err := u.priceForTime(time.Date(2027, time.July, 20, 8, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pJul2027EDT8am.PeriodName)
		assert.InDelta(t, 0.517145, pJul2027EDT8am.DollarsPerKWH, 1e-6)

		pJul2027EDT9pm, err := u.priceForTime(time.Date(2027, time.July, 20, 21, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pJul2027EDT9pm.PeriodName)
		assert.InDelta(t, 0.517145, pJul2027EDT9pm.DollarsPerKWH, 1e-6)

		pJul2027EDT10pm, err := u.priceForTime(time.Date(2027, time.July, 20, 22, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pJul2027EDT10pm.PeriodName)
		assert.InDelta(t, 0.106317, pJul2027EDT10pm.DollarsPerKWH, 1e-6)
	})
}
