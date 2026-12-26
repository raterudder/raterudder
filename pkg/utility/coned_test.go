package utility

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConEdPeriods(t *testing.T) {
	ctx := context.Background()

	t.Run("SC 1 Rate I Flat Tier 1 Effective Date Transitions Zonal Pricing and Rider R 1:1 Export", func(t *testing.T) {
		// Default empty location resolves to NYC (NYISO Zone J)
		settingsNYC := types.Settings{
			UtilityProvider: "coned",
			UtilityRate:     "coned_sc1_rate1",
		}
		u := &genericTOU{}
		require.NoError(t, u.ApplySettings(ctx, settingsNYC))

		nycR25_2026 := 0.005155 + 0.005041 - 0.003745      // $0.006451/kWh
		nycR25MidDec2026 := 0.004426 + 0.005041 - 0.015476 // -$0.006009/kWh
		nycR26 := 0.024207
		nycR26Jan2027 := 0.020669

		// January 2026 baseline ($0.16107/kWh delivery) right before Feb 1, 2026 RY1 cutover
		pJan, err := u.priceForTime(time.Date(2026, time.January, 31, 23, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.False(t, pJan.SeparateGenerationCredit)
		assert.InDelta(t, 0.0, pJan.GridUseDollarsPerKWH, 1e-6)
		expectedJanNYC := 0.16107 + 0.115526 + nycR25_2026 + nycR26
		assert.InDelta(t, expectedJanNYC, pJan.DollarsPerKWH, 1e-6)
		assert.InDelta(t, expectedJanNYC, pJan.ImportRateDollars(), 1e-6)
		assert.InDelta(t, expectedJanNYC, pJan.ExportRateDollars(settingsNYC, nil), 1e-6)
		assert.InDelta(t, expectedJanNYC, pJan.BatteryExportRateDollars(settingsNYC, nil), 1e-6)

		// Rate Year 1 effective February 1, 2026 at 00:00 ET ($0.16402/kWh delivery)
		pFeb, err := u.priceForTime(time.Date(2026, time.February, 1, 0, 0, 0, 0, etLocation))
		require.NoError(t, err)
		expectedRY1NYC := 0.16402 + 0.115526 + nycR25_2026 + nycR26
		assert.InDelta(t, expectedRY1NYC, pFeb.DollarsPerKWH, 1e-6)
		assert.InDelta(t, expectedRY1NYC, pFeb.ExportRateDollars(settingsNYC, nil), 1e-6)

		// Rate Year 2 effective January 1, 2027 at 00:00 ET ($0.17246/kWh delivery + Trip 15 MSC + Dec 15 Rule 25 + Jan 2027 Rule 26)
		p2027, err := u.priceForTime(time.Date(2027, time.January, 1, 0, 0, 0, 0, etLocation))
		require.NoError(t, err)
		expectedRY2NYC := 0.17246 + 0.117262 + nycR25MidDec2026 + nycR26Jan2027
		assert.InDelta(t, expectedRY2NYC, p2027.DollarsPerKWH, 1e-6)
		assert.InDelta(t, expectedRY2NYC, p2027.ExportRateDollars(settingsNYC, nil), 1e-6)

		// Westchester (NYISO Zone I)
		settingsWestchester := types.Settings{
			UtilityProvider: "coned",
			UtilityRate:     "coned_sc1_rate1",
			UtilityRateOptions: types.UtilityRateOptions{
				Location: "westchester",
			},
		}
		require.NoError(t, u.ApplySettings(ctx, settingsWestchester))
		westR25_2026 := 0.005155 + 0.005041 + 0.014722 // $0.024918/kWh
		westR26 := 0.024307
		pWest, err := u.priceForTime(time.Date(2026, time.July, 15, 14, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.16402+0.094260+westR25_2026+westR26, pWest.DollarsPerKWH, 1e-6)

		// Upper Westchester (NYISO Zone H)
		settingsUpperWestchester := types.Settings{
			UtilityProvider: "coned",
			UtilityRate:     "coned_sc1_rate1",
			UtilityRateOptions: types.UtilityRateOptions{
				Location: "upper_westchester",
			},
		}
		require.NoError(t, u.ApplySettings(ctx, settingsUpperWestchester))
		pUpperWest, err := u.priceForTime(time.Date(2026, time.July, 15, 14, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.16402+0.089572+westR25_2026+westR26, pUpperWest.DollarsPerKWH, 1e-6)
	})

	t.Run("SC 1 Rate III Voluntary TOU Daily Peaks Summer Super-Peak Capacity Holidays and Transitions", func(t *testing.T) {
		settingsNYC := types.Settings{
			UtilityProvider: "coned",
			UtilityRate:     "coned_sc1_rate3",
			UtilityRateOptions: types.UtilityRateOptions{
				Location: "nyc",
			},
		}
		u := &genericTOU{}
		require.NoError(t, u.ApplySettings(ctx, settingsNYC))

		nycRiders2026 := (0.005155 + 0.005041 - 0.003745) + 0.024207    // $0.030658/kWh
		nycRidersJan2027 := (0.004426 + 0.005041 - 0.015476) + 0.020669 // $0.014660/kWh

		// January 2026 Winter On-Peak ($0.1305 delivery) & Off-Peak ($0.0249 delivery)
		// New Year's Day (Thursday Jan 1, 2026) still bills On-Peak from 08:00-24:00 per Leaf 389.1 ("including holidays")
		pJanHolPeak, err := u.priceForTime(time.Date(2026, time.January, 1, 10, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pJanHolPeak.PeriodName)
		assert.InDelta(t, 0.1305+0.074331+nycRiders2026, pJanHolPeak.DollarsPerKWH, 1e-6)

		pJanOffPeak, err := u.priceForTime(time.Date(2026, time.January, 15, 7, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pJanOffPeak.PeriodName)
		assert.InDelta(t, 0.0249+0.068771+nycRiders2026, pJanOffPeak.DollarsPerKWH, 1e-6)

		// RY1 Winter after Feb 1, 2026 ($0.1711 On-Peak, $0.0522 Off-Peak)
		pFebOnPeak, err := u.priceForTime(time.Date(2026, time.February, 1, 8, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pFebOnPeak.PeriodName)
		assert.InDelta(t, 0.1711+0.074331+nycRiders2026, pFebOnPeak.DollarsPerKWH, 1e-6)

		// Summer Weekday (Wednesday July 15, 2026):
		// 00:00-08:00 Off-Peak, 08:00-14:00 On-Peak, 14:00-18:00 Super-Peak (+$0.79957 MSC-Capacity), 18:00-24:00 On-Peak
		pSumOff, err := u.priceForTime(time.Date(2026, time.July, 15, 3, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pSumOff.PeriodName)
		assert.InDelta(t, 0.0522+0.068771+nycRiders2026, pSumOff.DollarsPerKWH, 1e-6)

		pSumMorningOn, err := u.priceForTime(time.Date(2026, time.July, 15, 13, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pSumMorningOn.PeriodName)
		assert.InDelta(t, 0.2786+0.074331+nycRiders2026, pSumMorningOn.DollarsPerKWH, 1e-6)

		pSumSuperPeak, err := u.priceForTime(time.Date(2026, time.July, 15, 14, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Super-Peak", pSumSuperPeak.PeriodName)
		expectedNYCSuperPeak := 0.2786 + 0.074331 + 0.79957 + nycRiders2026
		assert.InDelta(t, expectedNYCSuperPeak, pSumSuperPeak.DollarsPerKWH, 1e-6)
		assert.InDelta(t, expectedNYCSuperPeak, pSumSuperPeak.ExportRateDollars(settingsNYC, nil), 1e-6)

		pSumEveningOn, err := u.priceForTime(time.Date(2026, time.July, 15, 18, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pSumEveningOn.PeriodName)
		assert.InDelta(t, 0.2786+0.074331+nycRiders2026, pSumEveningOn.DollarsPerKWH, 1e-6)

		// Summer Weekend (Saturday July 18, 2026 at 15:00 ET): On-Peak without weekday Super-Peak MSC-Capacity
		pSumWeekend, err := u.priceForTime(time.Date(2026, time.July, 18, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pSumWeekend.PeriodName)
		assert.InDelta(t, 0.2786+0.074331+nycRiders2026, pSumWeekend.DollarsPerKWH, 1e-6)

		// Labor Day (Monday Sep 7, 2026 at 15:00 ET): Rate III includes holidays in weekday Super-Peak / On-Peak
		pLaborDaySuper, err := u.priceForTime(time.Date(2026, time.September, 7, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Super-Peak", pLaborDaySuper.PeriodName)
		assert.InDelta(t, expectedNYCSuperPeak, pLaborDaySuper.DollarsPerKWH, 1e-6)

		// RY2 Summer 2027 in Upper Westchester (Zone H): $0.2930 delivery + $0.081820 Trip 15 MSC + $0.32504 Super-Peak Cap + Jan 2027 Westchester riders
		settingsUpperWest := types.Settings{
			UtilityProvider: "coned",
			UtilityRate:     "coned_sc1_rate3",
			UtilityRateOptions: types.UtilityRateOptions{
				Location: "upper_westchester",
			},
		}
		require.NoError(t, u.ApplySettings(ctx, settingsUpperWest))
		westRidersJan2027 := (0.004426 + 0.005041 + 0.024209) + 0.020669 // $0.054345/kWh
		p2027SuperWest, err := u.priceForTime(time.Date(2027, time.July, 14, 16, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Super-Peak", p2027SuperWest.PeriodName)
		assert.InDelta(t, 0.2930+0.081820+0.32504+westRidersJan2027, p2027SuperWest.DollarsPerKWH, 1e-6)

		// Re-apply NYC for RY2 Winter 2027 check
		require.NoError(t, u.ApplySettings(ctx, settingsNYC))
		p2027WinOn, err := u.priceForTime(time.Date(2027, time.November, 10, 19, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", p2027WinOn.PeriodName)
		assert.InDelta(t, 0.1800+0.083888+nycRidersJan2027, p2027WinOn.DollarsPerKWH, 1e-6)
	})

	t.Run("SC 1 Rate IV Optional Demand-Based 001IPP TOU Supply Surcharges and Unshifted Six Calendar Holidays", func(t *testing.T) {
		settingsNYC := types.Settings{
			UtilityProvider: "coned",
			UtilityRate:     "coned_sc1_rate4",
			UtilityRateOptions: types.UtilityRateOptions{
				Location: "nyc",
			},
		}
		u := &genericTOU{}
		require.NoError(t, u.ApplySettings(ctx, settingsNYC))

		nycR25_2026 := 0.005155 + 0.005041 - 0.003745      // $0.006451/kWh
		nycR25MidDec2026 := 0.004426 + 0.005041 - 0.015476 // -$0.006009/kWh
		nycR26Rate4 := 0.01841
		nycR26Rate4MidDec2026 := 0.014388
		nycR26Rate4Jan2027 := 0.016869
		expectedNYCRate4Off2026 := 0.070885 + nycR25_2026 + nycR26Rate4
		expectedNYCRate4Peak2026 := 0.248837 + nycR25_2026 + nycR26Rate4
		expectedNYCRate4OffMidDec2026 := 0.080299 + nycR25MidDec2026 + nycR26Rate4MidDec2026
		expectedNYCRate4PeakJan2027 := 0.231074 + nycR25MidDec2026 + nycR26Rate4Jan2027

		// Weekday 12:00-20:00 On-Peak vs 11:00 / 20:00 Off-Peak
		pPrePeak, err := u.priceForTime(time.Date(2026, time.August, 12, 11, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pPrePeak.PeriodName)
		assert.InDelta(t, expectedNYCRate4Off2026, pPrePeak.DollarsPerKWH, 1e-6)

		pPeak, err := u.priceForTime(time.Date(2026, time.August, 12, 12, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pPeak.PeriodName)
		assert.InDelta(t, expectedNYCRate4Peak2026, pPeak.DollarsPerKWH, 1e-6)
		assert.InDelta(t, expectedNYCRate4Peak2026, pPeak.ExportRateDollars(settingsNYC, nil), 1e-6)

		pPostPeak, err := u.priceForTime(time.Date(2026, time.August, 12, 20, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pPostPeak.PeriodName)
		assert.InDelta(t, expectedNYCRate4Off2026, pPostPeak.DollarsPerKWH, 1e-6)

		// Six exact calendar holidays (New Year's Day, Memorial Day, Independence Day, Labor Day,
		// Thanksgiving, Christmas) are Off-Peak all day:
		pJanHol, err := u.priceForTime(time.Date(2026, time.January, 1, 14, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pJanHol.PeriodName)
		assert.InDelta(t, expectedNYCRate4Off2026, pJanHol.DollarsPerKWH, 1e-6)

		pMemDay, err := u.priceForTime(time.Date(2026, time.May, 25, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pMemDay.PeriodName)
		assert.InDelta(t, expectedNYCRate4Off2026, pMemDay.DollarsPerKWH, 1e-6)

		pLaborDay, err := u.priceForTime(time.Date(2026, time.September, 7, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pLaborDay.PeriodName)
		assert.InDelta(t, expectedNYCRate4Off2026, pLaborDay.DollarsPerKWH, 1e-6)

		pThanksgiving, err := u.priceForTime(time.Date(2026, time.November, 26, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pThanksgiving.PeriodName)
		assert.InDelta(t, expectedNYCRate4Off2026, pThanksgiving.DollarsPerKWH, 1e-6)

		pXmas, err := u.priceForTime(time.Date(2026, time.December, 25, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "Off-Peak", pXmas.PeriodName)
		assert.InDelta(t, expectedNYCRate4OffMidDec2026, pXmas.DollarsPerKWH, 1e-6)

		// Unshifted calendar holiday rule: July 4, 2026 falls on Saturday, so Friday July 3, 2026 remains On-Peak!
		pJul3, err := u.priceForTime(time.Date(2026, time.July, 3, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pJul3.PeriodName)
		assert.InDelta(t, expectedNYCRate4Peak2026, pJul3.DollarsPerKWH, 1e-6)

		// Similarly, July 4, 2027 falls on Sunday, so Monday July 5, 2027 remains 2027 On-Peak!
		pJul5_2027, err := u.priceForTime(time.Date(2027, time.July, 5, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pJul5_2027.PeriodName)
		assert.InDelta(t, expectedNYCRate4PeakJan2027, pJul5_2027.DollarsPerKWH, 1e-6)

		// MLK Day (Monday Jan 19, 2026) is NOT one of the 6 Con Edison holidays -> On-Peak
		pMLK, err := u.priceForTime(time.Date(2026, time.January, 19, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pMLK.PeriodName)
		assert.InDelta(t, expectedNYCRate4Peak2026, pMLK.DollarsPerKWH, 1e-6)

		// NYC 2027 Rate IV On-Peak (Trip 15 MSC + Dec 15 Rule 25 + Jan 2027 Rule 26)
		pNYC2027, err := u.priceForTime(time.Date(2027, time.April, 14, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pNYC2027.PeriodName)
		assert.InDelta(t, expectedNYCRate4PeakJan2027, pNYC2027.DollarsPerKWH, 1e-6)

		// Westchester (Zone I) in 2027: $0.159893 On-Peak MSC + $0.033676 Rule 25 + $0.016869 Rule 26
		settingsWest := types.Settings{
			UtilityProvider: "coned",
			UtilityRate:     "coned_sc1_rate4",
			UtilityRateOptions: types.UtilityRateOptions{
				Location: "westchester",
			},
		}
		require.NoError(t, u.ApplySettings(ctx, settingsWest))
		westR25MidDec2026 := 0.004426 + 0.005041 + 0.024209
		pWest2027, err := u.priceForTime(time.Date(2027, time.April, 14, 15, 0, 0, 0, etLocation))
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", pWest2027.PeriodName)
		assert.InDelta(t, 0.159893+westR25MidDec2026+0.016869, pWest2027.DollarsPerKWH, 1e-6)
	})

	t.Run("DST Transitions 24-Hour Period Coverage and Invalid Option Errors", func(t *testing.T) {
		u := &genericTOU{}
		require.NoError(t, u.ApplySettings(ctx, types.Settings{
			UtilityProvider: "coned",
			UtilityRate:     "coned_sc1_rate3",
		}))

		// Spring-forward Sunday March 8, 2026 (23 hours)
		springStart := time.Date(2026, time.March, 8, 0, 0, 0, 0, etLocation)
		springEnd := time.Date(2026, time.March, 9, 0, 0, 0, 0, etLocation)
		springPrices, err := u.GetConfirmedPrices(ctx, springStart, springEnd)
		require.NoError(t, err)
		assert.Len(t, springPrices, 23)

		// Fall-back Sunday November 1, 2026 (25 hours)
		fallStart := time.Date(2026, time.November, 1, 0, 0, 0, 0, etLocation)
		fallEnd := time.Date(2026, time.November, 2, 0, 0, 0, 0, etLocation)
		fallPrices, err := u.GetConfirmedPrices(ctx, fallStart, fallEnd)
		require.NoError(t, err)
		assert.Len(t, fallPrices, 25)

		// Verify named TOU periods cover all 24 hours across Rate III and Rate IV
		t.Run("SC 1 Rate III Named Period Coverage", func(t *testing.T) {
			require.NoError(t, u.ApplySettings(ctx, types.Settings{
				UtilityProvider: "coned",
				UtilityRate:     "coned_sc1_rate3",
			}))
			periods, err := u.GetPeriods(ctx)
			require.NoError(t, err)
			assert.True(t, namedPeriodsCoverDay(periods, time.Date(2026, time.July, 15, 0, 0, 0, 0, etLocation)))
			assert.True(t, namedPeriodsCoverDay(periods, time.Date(2026, time.September, 7, 0, 0, 0, 0, etLocation)))
			assert.True(t, namedPeriodsCoverDay(periods, time.Date(2027, time.January, 1, 0, 0, 0, 0, etLocation)))
			seen := make(map[string]bool)
			for _, p := range periods {
				seen[p.Name] = true
			}
			assert.True(t, seen["Off-Peak"])
			assert.True(t, seen["On-Peak"])
			assert.True(t, seen["Super-Peak"])
		})

		t.Run("SC 1 Rate IV Named Period Coverage", func(t *testing.T) {
			require.NoError(t, u.ApplySettings(ctx, types.Settings{
				UtilityProvider: "coned",
				UtilityRate:     "coned_sc1_rate4",
			}))
			periods, err := u.GetPeriods(ctx)
			require.NoError(t, err)
			assert.True(t, namedPeriodsCoverDay(periods, time.Date(2026, time.July, 15, 0, 0, 0, 0, etLocation)))
			assert.True(t, namedPeriodsCoverDay(periods, time.Date(2026, time.September, 7, 0, 0, 0, 0, etLocation)))
			assert.True(t, namedPeriodsCoverDay(periods, time.Date(2027, time.January, 1, 0, 0, 0, 0, etLocation)))
			seen := make(map[string]bool)
			for _, p := range periods {
				seen[p.Name] = true
			}
			assert.True(t, seen["Off-Peak"])
			assert.True(t, seen["On-Peak"])
		})

		// Unknown location error
		err = u.ApplySettings(ctx, types.Settings{
			UtilityProvider: "coned",
			UtilityRate:     "coned_sc1_rate1",
			UtilityRateOptions: types.UtilityRateOptions{
				Location: "long_island",
			},
		})
		assert.ErrorContains(t, err, "unknown Con Edison location")

		// Unknown plan error (including ignored legacy Rate II)
		_, err = conedPeriods("coned_sc1_rate2", types.UtilityRateOptions{}, []int{2026, 2027})
		assert.ErrorContains(t, err, "unknown Con Edison rate plan")
		_, err = conedPeriods("coned_sc2", types.UtilityRateOptions{}, []int{2026, 2027})
		assert.ErrorContains(t, err, "unknown Con Edison rate plan")
	})

	t.Run("December 2026 Supply and Rider Effective Date Transition", func(t *testing.T) {
		beforeDec1 := time.Date(2026, time.November, 30, 23, 0, 0, 0, etLocation)
		atDec1 := time.Date(2026, time.December, 1, 0, 0, 0, 0, etLocation)
		atJan1_2027 := time.Date(2027, time.January, 1, 0, 0, 0, 0, etLocation)
		nov30OnPeak := time.Date(2026, time.November, 30, 15, 0, 0, 0, etLocation)
		dec1OnPeak := time.Date(2026, time.December, 1, 15, 0, 0, 0, etLocation)

		nycRidersPreDec1Rates1And3 := 0.006451 + 0.024207  // $0.030658/kWh
		nycRidersDec2026Rates1And3 := 0.005722 + 0.021687  // $0.027409/kWh
		westRidersPreDec1Rates1And3 := 0.024918 + 0.024307 // $0.049225/kWh
		westRidersDec2026Rates1And3 := 0.024189 + 0.021787 // $0.045976/kWh
		nycRidersPreDec1Rate4 := 0.006451 + 0.01841        // $0.024861/kWh
		nycRidersDec2026Rate4 := 0.005722 + 0.015890       // $0.021612/kWh
		westRidersPreDec1Rate4 := 0.024918 + 0.01851       // $0.043428/kWh
		westRidersDec2026Rate4 := 0.024189 + 0.015990      // $0.040179/kWh

		t.Run("SC 1 Rate I", func(t *testing.T) {
			u := &genericTOU{}

			// NYC (Zone J)
			require.NoError(t, u.ApplySettings(ctx, types.Settings{
				UtilityProvider:    "coned",
				UtilityRate:        "coned_sc1_rate1",
				UtilityRateOptions: types.UtilityRateOptions{Location: "nyc"},
			}))
			pBefore, err := u.priceForTime(beforeDec1)
			require.NoError(t, err)
			assert.InDelta(t, 0.310204, pBefore.DollarsPerKWH, 1e-6)
			pAt, err := u.priceForTime(atDec1)
			require.NoError(t, err)
			assert.InDelta(t, 0.301752, pAt.DollarsPerKWH, 1e-6)
			p2027, err := u.priceForTime(atJan1_2027)
			require.NoError(t, err)
			assert.InDelta(t, 0.304382, p2027.DollarsPerKWH, 1e-6)

			// Westchester (Zone I)
			require.NoError(t, u.ApplySettings(ctx, types.Settings{
				UtilityProvider:    "coned",
				UtilityRate:        "coned_sc1_rate1",
				UtilityRateOptions: types.UtilityRateOptions{Location: "westchester"},
			}))
			pBefore, err = u.priceForTime(beforeDec1)
			require.NoError(t, err)
			assert.InDelta(t, 0.16402+0.094260+westRidersPreDec1Rates1And3, pBefore.DollarsPerKWH, 1e-6)
			pAt, err = u.priceForTime(atDec1)
			require.NoError(t, err)
			assert.InDelta(t, 0.16402+0.093017+westRidersDec2026Rates1And3, pAt.DollarsPerKWH, 1e-6)

			// Upper Westchester (Zone H)
			require.NoError(t, u.ApplySettings(ctx, types.Settings{
				UtilityProvider:    "coned",
				UtilityRate:        "coned_sc1_rate1",
				UtilityRateOptions: types.UtilityRateOptions{Location: "upper_westchester"},
			}))
			pBefore, err = u.priceForTime(beforeDec1)
			require.NoError(t, err)
			assert.InDelta(t, 0.16402+0.089572+westRidersPreDec1Rates1And3, pBefore.DollarsPerKWH, 1e-6)
			pAt, err = u.priceForTime(atDec1)
			require.NoError(t, err)
			assert.InDelta(t, 0.16402+0.089066+westRidersDec2026Rates1And3, pAt.DollarsPerKWH, 1e-6)
		})

		t.Run("SC 1 Rate III", func(t *testing.T) {
			u := &genericTOU{}

			// NYC (Zone J)
			require.NoError(t, u.ApplySettings(ctx, types.Settings{
				UtilityProvider:    "coned",
				UtilityRate:        "coned_sc1_rate3",
				UtilityRateOptions: types.UtilityRateOptions{Location: "nyc"},
			}))
			pBefore, err := u.priceForTime(beforeDec1)
			require.NoError(t, err)
			assert.Equal(t, "On-Peak", pBefore.PeriodName)
			assert.InDelta(t, 0.1711+0.074331+nycRidersPreDec1Rates1And3, pBefore.DollarsPerKWH, 1e-6)
			pAt, err := u.priceForTime(atDec1)
			require.NoError(t, err)
			assert.Equal(t, "Off-Peak", pAt.PeriodName)
			assert.InDelta(t, 0.0522+0.069350+nycRidersDec2026Rates1And3, pAt.DollarsPerKWH, 1e-6)
			pDec1On, err := u.priceForTime(dec1OnPeak)
			require.NoError(t, err)
			assert.Equal(t, "On-Peak", pDec1On.PeriodName)
			assert.InDelta(t, 0.1711+0.075269+nycRidersDec2026Rates1And3, pDec1On.DollarsPerKWH, 1e-6)

			periods, err := u.GetPeriods(ctx)
			require.NoError(t, err)
			assert.True(t, namedPeriodsCoverDay(periods, time.Date(2026, time.November, 30, 0, 0, 0, 0, etLocation)))
			assert.True(t, namedPeriodsCoverDay(periods, time.Date(2026, time.December, 1, 0, 0, 0, 0, etLocation)))

			// Westchester (Zone I)
			require.NoError(t, u.ApplySettings(ctx, types.Settings{
				UtilityProvider:    "coned",
				UtilityRate:        "coned_sc1_rate3",
				UtilityRateOptions: types.UtilityRateOptions{Location: "westchester"},
			}))
			pBefore, err = u.priceForTime(beforeDec1)
			require.NoError(t, err)
			assert.InDelta(t, 0.1711+0.077010+westRidersPreDec1Rates1And3, pBefore.DollarsPerKWH, 1e-6)
			pAt, err = u.priceForTime(atDec1)
			require.NoError(t, err)
			assert.InDelta(t, 0.0522+0.069626+westRidersDec2026Rates1And3, pAt.DollarsPerKWH, 1e-6)
			pDec1On, err = u.priceForTime(dec1OnPeak)
			require.NoError(t, err)
			assert.InDelta(t, 0.1711+0.077199+westRidersDec2026Rates1And3, pDec1On.DollarsPerKWH, 1e-6)

			// Upper Westchester (Zone H)
			require.NoError(t, u.ApplySettings(ctx, types.Settings{
				UtilityProvider:    "coned",
				UtilityRate:        "coned_sc1_rate3",
				UtilityRateOptions: types.UtilityRateOptions{Location: "upper_westchester"},
			}))
			pBefore, err = u.priceForTime(beforeDec1)
			require.NoError(t, err)
			assert.InDelta(t, 0.1711+0.072184+westRidersPreDec1Rates1And3, pBefore.DollarsPerKWH, 1e-6)
			pAt, err = u.priceForTime(atDec1)
			require.NoError(t, err)
			assert.InDelta(t, 0.0522+0.066499+westRidersDec2026Rates1And3, pAt.DollarsPerKWH, 1e-6)
			pDec1On, err = u.priceForTime(dec1OnPeak)
			require.NoError(t, err)
			assert.InDelta(t, 0.1711+0.073029+westRidersDec2026Rates1And3, pDec1On.DollarsPerKWH, 1e-6)
		})

		t.Run("SC 1 Rate IV", func(t *testing.T) {
			u := &genericTOU{}

			// NYC (Zone J)
			require.NoError(t, u.ApplySettings(ctx, types.Settings{
				UtilityProvider:    "coned",
				UtilityRate:        "coned_sc1_rate4",
				UtilityRateOptions: types.UtilityRateOptions{Location: "nyc"},
			}))
			pBefore, err := u.priceForTime(beforeDec1)
			require.NoError(t, err)
			assert.Equal(t, "Off-Peak", pBefore.PeriodName)
			assert.InDelta(t, 0.070885+nycRidersPreDec1Rate4, pBefore.DollarsPerKWH, 1e-6)
			pAt, err := u.priceForTime(atDec1)
			require.NoError(t, err)
			assert.Equal(t, "Off-Peak", pAt.PeriodName)
			assert.InDelta(t, 0.071445+nycRidersDec2026Rate4, pAt.DollarsPerKWH, 1e-6)
			pNov30On, err := u.priceForTime(nov30OnPeak)
			require.NoError(t, err)
			assert.Equal(t, "On-Peak", pNov30On.PeriodName)
			assert.InDelta(t, 0.273698, pNov30On.DollarsPerKWH, 1e-6)
			pDec1On, err := u.priceForTime(dec1OnPeak)
			require.NoError(t, err)
			assert.Equal(t, "On-Peak", pDec1On.PeriodName)
			assert.InDelta(t, 0.249012, pDec1On.DollarsPerKWH, 1e-6)

			periods, err := u.GetPeriods(ctx)
			require.NoError(t, err)
			assert.True(t, namedPeriodsCoverDay(periods, time.Date(2026, time.November, 30, 0, 0, 0, 0, etLocation)))
			assert.True(t, namedPeriodsCoverDay(periods, time.Date(2026, time.December, 1, 0, 0, 0, 0, etLocation)))

			// Westchester (Zone I)
			require.NoError(t, u.ApplySettings(ctx, types.Settings{
				UtilityProvider:    "coned",
				UtilityRate:        "coned_sc1_rate4",
				UtilityRateOptions: types.UtilityRateOptions{Location: "westchester"},
			}))
			pBefore, err = u.priceForTime(beforeDec1)
			require.NoError(t, err)
			assert.InDelta(t, 0.073053+westRidersPreDec1Rate4, pBefore.DollarsPerKWH, 1e-6)
			pAt, err = u.priceForTime(atDec1)
			require.NoError(t, err)
			assert.InDelta(t, 0.072635+westRidersDec2026Rate4, pAt.DollarsPerKWH, 1e-6)
			pNov30On, err = u.priceForTime(nov30OnPeak)
			require.NoError(t, err)
			assert.InDelta(t, 0.158744+westRidersPreDec1Rate4, pNov30On.DollarsPerKWH, 1e-6)
			pDec1On, err = u.priceForTime(dec1OnPeak)
			require.NoError(t, err)
			assert.InDelta(t, 0.155391+westRidersDec2026Rate4, pDec1On.DollarsPerKWH, 1e-6)

			// Upper Westchester (Zone H)
			require.NoError(t, u.ApplySettings(ctx, types.Settings{
				UtilityProvider:    "coned",
				UtilityRate:        "coned_sc1_rate4",
				UtilityRateOptions: types.UtilityRateOptions{Location: "upper_westchester"},
			}))
			pBefore, err = u.priceForTime(beforeDec1)
			require.NoError(t, err)
			assert.InDelta(t, 0.068644+westRidersPreDec1Rate4, pBefore.DollarsPerKWH, 1e-6)
			pAt, err = u.priceForTime(atDec1)
			require.NoError(t, err)
			assert.InDelta(t, 0.069081+westRidersDec2026Rate4, pAt.DollarsPerKWH, 1e-6)
			pNov30On, err = u.priceForTime(nov30OnPeak)
			require.NoError(t, err)
			assert.InDelta(t, 0.153678+westRidersPreDec1Rate4, pNov30On.DollarsPerKWH, 1e-6)
			pDec1On, err = u.priceForTime(dec1OnPeak)
			require.NoError(t, err)
			assert.InDelta(t, 0.150912+westRidersDec2026Rate4, pDec1On.DollarsPerKWH, 1e-6)
		})
	})

	t.Run("Mid-December 2026 and January 2027 Effective Date Transitions", func(t *testing.T) {
		beforeDec15 := time.Date(2026, time.December, 14, 23, 0, 0, 0, etLocation)
		atDec15 := time.Date(2026, time.December, 15, 0, 0, 0, 0, etLocation)
		dec15OnPeak := time.Date(2026, time.December, 15, 15, 0, 0, 0, etLocation)
		beforeJan1 := time.Date(2026, time.December, 31, 23, 0, 0, 0, etLocation)
		atJan1 := time.Date(2027, time.January, 1, 0, 0, 0, 0, etLocation)
		jan1OnPeak := time.Date(2027, time.January, 1, 15, 0, 0, 0, etLocation)
		jan4OnPeak := time.Date(2027, time.January, 4, 15, 0, 0, 0, etLocation)

		dec14Date := time.Date(2026, time.December, 14, 0, 0, 0, 0, etLocation)
		dec15Date := time.Date(2026, time.December, 15, 0, 0, 0, 0, etLocation)
		dec31Date := time.Date(2026, time.December, 31, 0, 0, 0, 0, etLocation)
		jan1Date := time.Date(2027, time.January, 1, 0, 0, 0, 0, etLocation)

		nycRidersDec1Rates1And3 := 0.005722 + 0.021687     // $0.027409/kWh
		nycRidersMidDecRates1And3 := -0.006009 + 0.020185  // $0.014176/kWh
		nycRidersJan2027Rates1And3 := -0.006009 + 0.020669 // $0.014660/kWh
		westRidersDec1Rates1And3 := 0.024189 + 0.021787    // $0.045976/kWh
		westRidersMidDecRates1And3 := 0.033676 + 0.020185  // $0.053861/kWh
		westRidersJan2027Rates1And3 := 0.033676 + 0.020669 // $0.054345/kWh
		nycRidersDec1Rate4 := 0.005722 + 0.015890          // $0.021612/kWh
		nycRidersMidDecRate4 := -0.006009 + 0.014388       // $0.008379/kWh
		nycRidersJan2027Rate4 := -0.006009 + 0.016869      // $0.010860/kWh
		westRidersDec1Rate4 := 0.024189 + 0.015990         // $0.040179/kWh
		westRidersMidDecRate4 := 0.033676 + 0.014388       // $0.048064/kWh
		westRidersJan2027Rate4 := 0.033676 + 0.016869      // $0.050545/kWh

		t.Run("SC 1 Rate I", func(t *testing.T) {
			u := &genericTOU{}

			// NYC (Zone J)
			require.NoError(t, u.ApplySettings(ctx, types.Settings{
				UtilityProvider:    "coned",
				UtilityRate:        "coned_sc1_rate1",
				UtilityRateOptions: types.UtilityRateOptions{Location: "nyc"},
			}))
			pBeforeDec15, err := u.priceForTime(beforeDec15)
			require.NoError(t, err)
			assert.InDelta(t, 0.16402+0.110323+nycRidersDec1Rates1And3, pBeforeDec15.DollarsPerKWH, 1e-6)
			pAtDec15, err := u.priceForTime(atDec15)
			require.NoError(t, err)
			assert.InDelta(t, 0.16402+0.117262+nycRidersMidDecRates1And3, pAtDec15.DollarsPerKWH, 1e-6)
			pBeforeJan1, err := u.priceForTime(beforeJan1)
			require.NoError(t, err)
			assert.InDelta(t, 0.16402+0.117262+nycRidersMidDecRates1And3, pBeforeJan1.DollarsPerKWH, 1e-6)
			pAtJan1, err := u.priceForTime(atJan1)
			require.NoError(t, err)
			assert.InDelta(t, 0.17246+0.117262+nycRidersJan2027Rates1And3, pAtJan1.DollarsPerKWH, 1e-6)

			// Westchester (Zone I)
			require.NoError(t, u.ApplySettings(ctx, types.Settings{
				UtilityProvider:    "coned",
				UtilityRate:        "coned_sc1_rate1",
				UtilityRateOptions: types.UtilityRateOptions{Location: "westchester"},
			}))
			pBeforeDec15, err = u.priceForTime(beforeDec15)
			require.NoError(t, err)
			assert.InDelta(t, 0.16402+0.093017+westRidersDec1Rates1And3, pBeforeDec15.DollarsPerKWH, 1e-6)
			pAtDec15, err = u.priceForTime(atDec15)
			require.NoError(t, err)
			assert.InDelta(t, 0.16402+0.098430+westRidersMidDecRates1And3, pAtDec15.DollarsPerKWH, 1e-6)
			pBeforeJan1, err = u.priceForTime(beforeJan1)
			require.NoError(t, err)
			assert.InDelta(t, 0.16402+0.098430+westRidersMidDecRates1And3, pBeforeJan1.DollarsPerKWH, 1e-6)
			pAtJan1, err = u.priceForTime(atJan1)
			require.NoError(t, err)
			assert.InDelta(t, 0.17246+0.098430+westRidersJan2027Rates1And3, pAtJan1.DollarsPerKWH, 1e-6)

			// Upper Westchester (Zone H)
			require.NoError(t, u.ApplySettings(ctx, types.Settings{
				UtilityProvider:    "coned",
				UtilityRate:        "coned_sc1_rate1",
				UtilityRateOptions: types.UtilityRateOptions{Location: "upper_westchester"},
			}))
			pBeforeDec15, err = u.priceForTime(beforeDec15)
			require.NoError(t, err)
			assert.InDelta(t, 0.16402+0.089066+westRidersDec1Rates1And3, pBeforeDec15.DollarsPerKWH, 1e-6)
			pAtDec15, err = u.priceForTime(atDec15)
			require.NoError(t, err)
			assert.InDelta(t, 0.16402+0.097833+westRidersMidDecRates1And3, pAtDec15.DollarsPerKWH, 1e-6)
			pBeforeJan1, err = u.priceForTime(beforeJan1)
			require.NoError(t, err)
			assert.InDelta(t, 0.16402+0.097833+westRidersMidDecRates1And3, pBeforeJan1.DollarsPerKWH, 1e-6)
			pAtJan1, err = u.priceForTime(atJan1)
			require.NoError(t, err)
			assert.InDelta(t, 0.17246+0.097833+westRidersJan2027Rates1And3, pAtJan1.DollarsPerKWH, 1e-6)
		})

		t.Run("SC 1 Rate III", func(t *testing.T) {
			u := &genericTOU{}

			// NYC (Zone J)
			require.NoError(t, u.ApplySettings(ctx, types.Settings{
				UtilityProvider:    "coned",
				UtilityRate:        "coned_sc1_rate3",
				UtilityRateOptions: types.UtilityRateOptions{Location: "nyc"},
			}))
			pBeforeDec15, err := u.priceForTime(beforeDec15)
			require.NoError(t, err)
			assert.Equal(t, "On-Peak", pBeforeDec15.PeriodName)
			assert.InDelta(t, 0.1711+0.075269+nycRidersDec1Rates1And3, pBeforeDec15.DollarsPerKWH, 1e-6)
			pAtDec15, err := u.priceForTime(atDec15)
			require.NoError(t, err)
			assert.Equal(t, "Off-Peak", pAtDec15.PeriodName)
			assert.InDelta(t, 0.0522+0.078410+nycRidersMidDecRates1And3, pAtDec15.DollarsPerKWH, 1e-6)
			pBeforeJan1, err := u.priceForTime(beforeJan1)
			require.NoError(t, err)
			assert.Equal(t, "On-Peak", pBeforeJan1.PeriodName)
			assert.InDelta(t, 0.1711+0.083888+nycRidersMidDecRates1And3, pBeforeJan1.DollarsPerKWH, 1e-6)
			pAtJan1, err := u.priceForTime(atJan1)
			require.NoError(t, err)
			assert.Equal(t, "Off-Peak", pAtJan1.PeriodName)
			assert.InDelta(t, 0.0550+0.078410+nycRidersJan2027Rates1And3, pAtJan1.DollarsPerKWH, 1e-6)
			pJan1On, err := u.priceForTime(jan1OnPeak)
			require.NoError(t, err)
			assert.Equal(t, "On-Peak", pJan1On.PeriodName)
			assert.InDelta(t, 0.1800+0.083888+nycRidersJan2027Rates1And3, pJan1On.DollarsPerKWH, 1e-6)

			periods, err := u.GetPeriods(ctx)
			require.NoError(t, err)
			assert.True(t, namedPeriodsCoverDay(periods, dec14Date))
			assert.True(t, namedPeriodsCoverDay(periods, dec15Date))
			assert.True(t, namedPeriodsCoverDay(periods, dec31Date))
			assert.True(t, namedPeriodsCoverDay(periods, jan1Date))

			// Westchester (Zone I)
			require.NoError(t, u.ApplySettings(ctx, types.Settings{
				UtilityProvider:    "coned",
				UtilityRate:        "coned_sc1_rate3",
				UtilityRateOptions: types.UtilityRateOptions{Location: "westchester"},
			}))
			pBeforeDec15, err = u.priceForTime(beforeDec15)
			require.NoError(t, err)
			assert.InDelta(t, 0.1711+0.077199+westRidersDec1Rates1And3, pBeforeDec15.DollarsPerKWH, 1e-6)
			pAtDec15, err = u.priceForTime(atDec15)
			require.NoError(t, err)
			assert.InDelta(t, 0.0522+0.076126+westRidersMidDecRates1And3, pAtDec15.DollarsPerKWH, 1e-6)
			pBeforeJan1, err = u.priceForTime(beforeJan1)
			require.NoError(t, err)
			assert.InDelta(t, 0.1711+0.082691+westRidersMidDecRates1And3, pBeforeJan1.DollarsPerKWH, 1e-6)
			pAtJan1, err = u.priceForTime(atJan1)
			require.NoError(t, err)
			assert.InDelta(t, 0.0550+0.076126+westRidersJan2027Rates1And3, pAtJan1.DollarsPerKWH, 1e-6)
			pJan1On, err = u.priceForTime(jan1OnPeak)
			require.NoError(t, err)
			assert.InDelta(t, 0.1800+0.082691+westRidersJan2027Rates1And3, pJan1On.DollarsPerKWH, 1e-6)

			// Upper Westchester (Zone H)
			require.NoError(t, u.ApplySettings(ctx, types.Settings{
				UtilityProvider:    "coned",
				UtilityRate:        "coned_sc1_rate3",
				UtilityRateOptions: types.UtilityRateOptions{Location: "upper_westchester"},
			}))
			pBeforeDec15, err = u.priceForTime(beforeDec15)
			require.NoError(t, err)
			assert.InDelta(t, 0.1711+0.073029+westRidersDec1Rates1And3, pBeforeDec15.DollarsPerKWH, 1e-6)
			pAtDec15, err = u.priceForTime(atDec15)
			require.NoError(t, err)
			assert.InDelta(t, 0.0522+0.076445+westRidersMidDecRates1And3, pAtDec15.DollarsPerKWH, 1e-6)
			pBeforeJan1, err = u.priceForTime(beforeJan1)
			require.NoError(t, err)
			assert.InDelta(t, 0.1711+0.081820+westRidersMidDecRates1And3, pBeforeJan1.DollarsPerKWH, 1e-6)
			pAtJan1, err = u.priceForTime(atJan1)
			require.NoError(t, err)
			assert.InDelta(t, 0.0550+0.076445+westRidersJan2027Rates1And3, pAtJan1.DollarsPerKWH, 1e-6)
			pJan1On, err = u.priceForTime(jan1OnPeak)
			require.NoError(t, err)
			assert.InDelta(t, 0.1800+0.081820+westRidersJan2027Rates1And3, pJan1On.DollarsPerKWH, 1e-6)
		})

		t.Run("SC 1 Rate IV", func(t *testing.T) {
			u := &genericTOU{}

			// NYC (Zone J)
			require.NoError(t, u.ApplySettings(ctx, types.Settings{
				UtilityProvider:    "coned",
				UtilityRate:        "coned_sc1_rate4",
				UtilityRateOptions: types.UtilityRateOptions{Location: "nyc"},
			}))
			pBeforeDec15, err := u.priceForTime(beforeDec15)
			require.NoError(t, err)
			assert.Equal(t, "Off-Peak", pBeforeDec15.PeriodName)
			assert.InDelta(t, 0.071445+nycRidersDec1Rate4, pBeforeDec15.DollarsPerKWH, 1e-6)
			pAtDec15, err := u.priceForTime(atDec15)
			require.NoError(t, err)
			assert.Equal(t, "Off-Peak", pAtDec15.PeriodName)
			assert.InDelta(t, 0.080299+nycRidersMidDecRate4, pAtDec15.DollarsPerKWH, 1e-6)
			pDec15On, err := u.priceForTime(dec15OnPeak)
			require.NoError(t, err)
			assert.Equal(t, "On-Peak", pDec15On.PeriodName)
			assert.InDelta(t, 0.231074+nycRidersMidDecRate4, pDec15On.DollarsPerKWH, 1e-6)
			pBeforeJan1, err := u.priceForTime(beforeJan1)
			require.NoError(t, err)
			assert.Equal(t, "Off-Peak", pBeforeJan1.PeriodName)
			assert.InDelta(t, 0.080299+nycRidersMidDecRate4, pBeforeJan1.DollarsPerKWH, 1e-6)
			pAtJan1, err := u.priceForTime(atJan1)
			require.NoError(t, err)
			assert.Equal(t, "Off-Peak", pAtJan1.PeriodName)
			assert.InDelta(t, 0.080299+nycRidersJan2027Rate4, pAtJan1.DollarsPerKWH, 1e-6)
			pJan4On, err := u.priceForTime(jan4OnPeak)
			require.NoError(t, err)
			assert.Equal(t, "On-Peak", pJan4On.PeriodName)
			assert.InDelta(t, 0.231074+nycRidersJan2027Rate4, pJan4On.DollarsPerKWH, 1e-6)

			periods, err := u.GetPeriods(ctx)
			require.NoError(t, err)
			assert.True(t, namedPeriodsCoverDay(periods, dec14Date))
			assert.True(t, namedPeriodsCoverDay(periods, dec15Date))
			assert.True(t, namedPeriodsCoverDay(periods, dec31Date))
			assert.True(t, namedPeriodsCoverDay(periods, jan1Date))

			// Westchester (Zone I)
			require.NoError(t, u.ApplySettings(ctx, types.Settings{
				UtilityProvider:    "coned",
				UtilityRate:        "coned_sc1_rate4",
				UtilityRateOptions: types.UtilityRateOptions{Location: "westchester"},
			}))
			pBeforeDec15, err = u.priceForTime(beforeDec15)
			require.NoError(t, err)
			assert.InDelta(t, 0.072635+westRidersDec1Rate4, pBeforeDec15.DollarsPerKWH, 1e-6)
			pAtDec15, err = u.priceForTime(atDec15)
			require.NoError(t, err)
			assert.InDelta(t, 0.078566+westRidersMidDecRate4, pAtDec15.DollarsPerKWH, 1e-6)
			pDec15On, err = u.priceForTime(dec15OnPeak)
			require.NoError(t, err)
			assert.InDelta(t, 0.159893+westRidersMidDecRate4, pDec15On.DollarsPerKWH, 1e-6)
			pBeforeJan1, err = u.priceForTime(beforeJan1)
			require.NoError(t, err)
			assert.InDelta(t, 0.078566+westRidersMidDecRate4, pBeforeJan1.DollarsPerKWH, 1e-6)
			pAtJan1, err = u.priceForTime(atJan1)
			require.NoError(t, err)
			assert.InDelta(t, 0.078566+westRidersJan2027Rate4, pAtJan1.DollarsPerKWH, 1e-6)
			pJan4On, err = u.priceForTime(jan4OnPeak)
			require.NoError(t, err)
			assert.InDelta(t, 0.159893+westRidersJan2027Rate4, pJan4On.DollarsPerKWH, 1e-6)

			// Upper Westchester (Zone H)
			require.NoError(t, u.ApplySettings(ctx, types.Settings{
				UtilityProvider:    "coned",
				UtilityRate:        "coned_sc1_rate4",
				UtilityRateOptions: types.UtilityRateOptions{Location: "upper_westchester"},
			}))
			pBeforeDec15, err = u.priceForTime(beforeDec15)
			require.NoError(t, err)
			assert.InDelta(t, 0.069081+westRidersDec1Rate4, pBeforeDec15.DollarsPerKWH, 1e-6)
			pAtDec15, err = u.priceForTime(atDec15)
			require.NoError(t, err)
			assert.InDelta(t, 0.078212+westRidersMidDecRate4, pAtDec15.DollarsPerKWH, 1e-6)
			pDec15On, err = u.priceForTime(dec15OnPeak)
			require.NoError(t, err)
			assert.InDelta(t, 0.158585+westRidersMidDecRate4, pDec15On.DollarsPerKWH, 1e-6)
			pBeforeJan1, err = u.priceForTime(beforeJan1)
			require.NoError(t, err)
			assert.InDelta(t, 0.078212+westRidersMidDecRate4, pBeforeJan1.DollarsPerKWH, 1e-6)
			pAtJan1, err = u.priceForTime(atJan1)
			require.NoError(t, err)
			assert.InDelta(t, 0.078212+westRidersJan2027Rate4, pAtJan1.DollarsPerKWH, 1e-6)
			pJan4On, err = u.priceForTime(jan4OnPeak)
			require.NoError(t, err)
			assert.InDelta(t, 0.158585+westRidersJan2027Rate4, pJan4On.DollarsPerKWH, 1e-6)
		})
	})
}
