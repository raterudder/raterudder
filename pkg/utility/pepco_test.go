package utility

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPepcoDC(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)

	getPriceForTime := func(periods []types.UtilityFeesPeriod, target time.Time) types.Price {
		start := time.Date(target.Year(), target.Month(), target.Day(), target.Hour(), 0, 0, 0, target.Location())
		p := types.Price{
			Provider:      "tou",
			TSStart:       start,
			TSEnd:         start.Add(time.Hour),
			DollarsPerKWH: 0,
		}
		res, err := types.ApplyUtilityFeesPeriods(p, periods)
		require.NoError(t, err)
		return res
	}

	t.Run("pepco_dc_r residential rate across 2025-2027 windows", func(t *testing.T) {
		periods := pepcoDCPeriods("pepco_dc_r", types.UtilityRateOptions{}, []int{2025, 2026, 2027})

		// 2025 preserved baseline: Winter $0.19487, Summer $0.18930
		p2025Winter := getPriceForTime(periods, time.Date(2025, time.January, 15, 12, 0, 0, 0, ny))
		assert.InDelta(t, 0.19487, p2025Winter.DollarsPerKWH, 1e-7)
		assert.False(t, p2025Winter.SeparateGenerationCredit)
		assert.Zero(t, p2025Winter.GridUseDollarsPerKWH)

		p2025Summer := getPriceForTime(periods, time.Date(2025, time.July, 15, 12, 0, 0, 0, ny))
		assert.InDelta(t, 0.18930, p2025Summer.DollarsPerKWH, 1e-7)

		p2025Nov := getPriceForTime(periods, time.Date(2025, time.November, 15, 12, 0, 0, 0, ny))
		assert.InDelta(t, 0.19487, p2025Nov.DollarsPerKWH, 1e-7)

		// January 15, 2026 (Jan-May 2026 Winter SOS $0.13597 + $0.00320 Admin + $0.0603812 Non-Gen): $0.1995512
		pJan2026 := getPriceForTime(periods, time.Date(2026, time.January, 15, 12, 0, 0, 0, ny))
		assert.InDelta(t, 0.1995512, pJan2026.DollarsPerKWH, 1e-7)

		// June 15, 2026 (June 2026 SOS deferral $0.12800 + $0.00320 Admin + $0.0603812 Non-Gen): $0.1915812
		pJun2026 := getPriceForTime(periods, time.Date(2026, time.June, 15, 12, 0, 0, 0, ny))
		assert.InDelta(t, 0.1915812, pJun2026.DollarsPerKWH, 1e-7)

		// July 15, 2026 (Order No. 22869 Summer SOS $0.14238 + $0.00440 Admin + $0.0603812 Non-Gen): $0.2071612
		pJul2026 := getPriceForTime(periods, time.Date(2026, time.July, 15, 12, 0, 0, 0, ny))
		assert.InDelta(t, 0.2071612, pJul2026.DollarsPerKWH, 1e-7)

		// November 15, 2026 (Order No. 22869 Winter SOS $0.14795 + $0.00440 Admin + $0.0603812 Non-Gen): $0.2127312
		pNov2026 := getPriceForTime(periods, time.Date(2026, time.November, 15, 12, 0, 0, 0, ny))
		assert.InDelta(t, 0.2127312, pNov2026.DollarsPerKWH, 1e-7)

		// December 15, 2026 (FC 1017 $0.01837 transmission => $0.0595112 Non-Gen + $0.14795 + $0.00440): $0.2118612
		pDec2026 := getPriceForTime(periods, time.Date(2026, time.December, 15, 12, 0, 0, 0, ny))
		assert.InDelta(t, 0.2118612, pDec2026.DollarsPerKWH, 1e-7)

		// 2027 Winter & Summer (carrying $0.01837 transmission and Order No. 22869 SOS)
		pJan2027 := getPriceForTime(periods, time.Date(2027, time.January, 15, 12, 0, 0, 0, ny))
		assert.InDelta(t, 0.2118612, pJan2027.DollarsPerKWH, 1e-7)

		pJul2027 := getPriceForTime(periods, time.Date(2027, time.July, 15, 12, 0, 0, 0, ny))
		assert.InDelta(t, 0.2062912, pJul2027.DollarsPerKWH, 1e-7)
	})

	t.Run("GetPeriods TOU and non-TOU for Pepco DC", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pepco_dc",
			UtilityRate:     "pepco_dc_r",
		})
		require.NoError(t, err)
		periods, err := u.GetPeriods(context.Background())
		require.NoError(t, err)
		assert.Empty(t, periods)

		err = u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pepco_dc",
			UtilityRate:     "pepco_dc_r_piv",
		})
		require.NoError(t, err)
		periods, err = u.GetPeriods(context.Background())
		require.NoError(t, err)
		if assert.NotEmpty(t, periods) {
			assert.Equal(t, "On-Peak", periods[0].Name)
		}
	})

	t.Run("pepco_dc_r_piv plug-in vehicle rates and schedules across 2025-2027", func(t *testing.T) {
		periods := pepcoDCPeriods("pepco_dc_r_piv", types.UtilityRateOptions{}, []int{2025, 2026, 2027})

		// 2025 preserved baseline: Summer Monday July 14, 2025 ($0.29314 On-Peak, $0.14707 Off-Peak)
		p2025SumOn := getPriceForTime(periods, time.Date(2025, time.July, 14, 14, 0, 0, 0, ny))
		assert.InDelta(t, 0.29314, p2025SumOn.DollarsPerKWH, 1e-7)
		p2025SumOff := getPriceForTime(periods, time.Date(2025, time.July, 14, 8, 0, 0, 0, ny))
		assert.InDelta(t, 0.14707, p2025SumOff.DollarsPerKWH, 1e-7)

		// 2025 preserved baseline: Winter Monday January 13, 2025 ($0.36010 On-Peak, $0.14870 Off-Peak)
		p2025WinOn := getPriceForTime(periods, time.Date(2025, time.January, 13, 14, 0, 0, 0, ny))
		assert.InDelta(t, 0.36010, p2025WinOn.DollarsPerKWH, 1e-7)
		p2025WinOff := getPriceForTime(periods, time.Date(2025, time.January, 13, 8, 0, 0, 0, ny))
		assert.InDelta(t, 0.14870, p2025WinOff.DollarsPerKWH, 1e-7)

		// January 2026 Weekday (Monday January 12, 2026): $0.3513912 On-Peak (12:00-20:00), $0.1571212 Off-Peak
		pJan2026On := getPriceForTime(periods, time.Date(2026, time.January, 12, 14, 0, 0, 0, ny))
		assert.InDelta(t, 0.3513912, pJan2026On.DollarsPerKWH, 1e-7)
		pJan2026Off := getPriceForTime(periods, time.Date(2026, time.January, 12, 8, 0, 0, 0, ny))
		assert.InDelta(t, 0.1571212, pJan2026Off.DollarsPerKWH, 1e-7)

		// June 2026 Deferral Weekday (Monday June 15, 2026) & Juneteenth Holiday (Friday June 19, 2026)
		pJun2026On := getPriceForTime(periods, time.Date(2026, time.June, 15, 14, 0, 0, 0, ny))
		assert.InDelta(t, 0.2849412, pJun2026On.DollarsPerKWH, 1e-7)
		pJun2026Off := getPriceForTime(periods, time.Date(2026, time.June, 15, 20, 0, 0, 0, ny))
		assert.InDelta(t, 0.1536212, pJun2026Off.DollarsPerKWH, 1e-7)
		pJun2026Hol := getPriceForTime(periods, time.Date(2026, time.June, 19, 14, 0, 0, 0, ny))
		assert.InDelta(t, 0.1536212, pJun2026Hol.DollarsPerKWH, 1e-7)

		// July 2026 Summer Weekday (Monday July 13, 2026), Weekend (Saturday July 18, 2026), & Observed Independence Day (Friday July 3, 2026)
		pJul2026On := getPriceForTime(periods, time.Date(2026, time.July, 13, 14, 0, 0, 0, ny))
		assert.InDelta(t, 0.3110012, pJul2026On.DollarsPerKWH, 1e-7)
		pJul2026Off := getPriceForTime(periods, time.Date(2026, time.July, 13, 8, 0, 0, 0, ny))
		assert.InDelta(t, 0.1649312, pJul2026Off.DollarsPerKWH, 1e-7)
		pJul2026WE := getPriceForTime(periods, time.Date(2026, time.July, 18, 14, 0, 0, 0, ny))
		assert.InDelta(t, 0.1649312, pJul2026WE.DollarsPerKWH, 1e-7)
		pJul2026Hol := getPriceForTime(periods, time.Date(2026, time.July, 3, 14, 0, 0, 0, ny))
		assert.InDelta(t, 0.1649312, pJul2026Hol.DollarsPerKWH, 1e-7)

		// November 2026 Winter Weekday (Monday November 16, 2026) & Thanksgiving Holiday (Thursday November 26, 2026)
		pNov2026On := getPriceForTime(periods, time.Date(2026, time.November, 16, 14, 0, 0, 0, ny))
		assert.InDelta(t, 0.3779612, pNov2026On.DollarsPerKWH, 1e-7)
		pNov2026Off := getPriceForTime(periods, time.Date(2026, time.November, 16, 11, 0, 0, 0, ny))
		assert.InDelta(t, 0.1665612, pNov2026Off.DollarsPerKWH, 1e-7)
		pNov2026Hol := getPriceForTime(periods, time.Date(2026, time.November, 26, 14, 0, 0, 0, ny))
		assert.InDelta(t, 0.1665612, pNov2026Hol.DollarsPerKWH, 1e-7)

		// December 2026 Winter Weekday (Monday December 14, 2026) with lowered $0.01837/kWh transmission
		pDec2026On := getPriceForTime(periods, time.Date(2026, time.December, 14, 14, 0, 0, 0, ny))
		assert.InDelta(t, 0.3770912, pDec2026On.DollarsPerKWH, 1e-7)
		pDec2026Off := getPriceForTime(periods, time.Date(2026, time.December, 14, 21, 0, 0, 0, ny))
		assert.InDelta(t, 0.1656912, pDec2026Off.DollarsPerKWH, 1e-7)

		// 2027 Winter & Summer Weekdays and Observed Dec 31, 2027 New Year's Holiday
		pJan2027On := getPriceForTime(periods, time.Date(2027, time.January, 11, 14, 0, 0, 0, ny))
		assert.InDelta(t, 0.3770912, pJan2027On.DollarsPerKWH, 1e-7)
		pJan2027Off := getPriceForTime(periods, time.Date(2027, time.January, 11, 8, 0, 0, 0, ny))
		assert.InDelta(t, 0.1656912, pJan2027Off.DollarsPerKWH, 1e-7)
		pJul2027On := getPriceForTime(periods, time.Date(2027, time.July, 12, 14, 0, 0, 0, ny))
		assert.InDelta(t, 0.3101312, pJul2027On.DollarsPerKWH, 1e-7)
		pJul2027Off := getPriceForTime(periods, time.Date(2027, time.July, 12, 8, 0, 0, 0, ny))
		assert.InDelta(t, 0.1640612, pJul2027Off.DollarsPerKWH, 1e-7)
		pDec312027Hol := getPriceForTime(periods, time.Date(2027, time.December, 31, 14, 0, 0, 0, ny))
		assert.InDelta(t, 0.1656912, pDec312027Hol.DollarsPerKWH, 1e-7)
	})

	t.Run("Applying Settings and 1:1 Net Metering via genericTOU", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pepco_dc",
			UtilityRate:     "pepco_dc_r_piv",
		})
		require.NoError(t, err)
		assert.Equal(t, "pepco_dc_r_piv", u.Name())

		p, err := u.priceForTime(time.Date(2026, time.December, 14, 14, 0, 0, 0, ny))
		require.NoError(t, err)
		assert.InDelta(t, 0.3770912, p.DollarsPerKWH, 1e-7)
		assert.False(t, p.SeparateGenerationCredit)
		assert.False(t, p.SeparateBatteryGenerationCredit)
		assert.Zero(t, p.GridUseDollarsPerKWH)
	})
}
