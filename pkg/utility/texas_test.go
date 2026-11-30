package utility

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/storage/storagemock"
	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTexasUtility(t *testing.T) {
	t.Run("Tesla Electric Dynamic - CenterPoint", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "tesla_electric_tx",
			UtilityRate:     "tesla_dynamic",
			UtilityRateOptions: types.UtilityRateOptions{
				Location: "centerpoint",
			},
		})
		require.NoError(t, err)

		// On-Peak (6:00 PM - 9:00 PM): 7:00 PM
		pPeak, err := u.priceForTime(time.Date(2026, time.July, 15, 19, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.1800, pPeak.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.06533, pPeak.GridUseDollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.24533, pPeak.ImportRateDollars(), 1e-6)
		assert.True(t, pPeak.SeparateGenerationCredit)
		assert.InDelta(t, 0.2500, pPeak.GenerationCreditDollarsPerKWH, 1e-6)

		// Off-Peak (other hours): 2:00 PM
		pOffPeak, err := u.priceForTime(time.Date(2026, time.July, 15, 14, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.1200, pOffPeak.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.06533, pOffPeak.GridUseDollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.18533, pOffPeak.ImportRateDollars(), 1e-6)
		assert.True(t, pOffPeak.SeparateGenerationCredit)
		assert.InDelta(t, 0.0800, pOffPeak.GenerationCreditDollarsPerKWH, 1e-6)
	})

	t.Run("Tesla Electric Fixed - Oncor", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "tesla_electric_tx",
			UtilityRate:     "tesla_fixed",
			UtilityRateOptions: types.UtilityRateOptions{
				Location: "oncor",
			},
		})
		require.NoError(t, err)

		p, err := u.priceForTime(time.Date(2026, time.March, 10, 12, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.1150, p.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.06867, p.GridUseDollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.18367, p.ImportRateDollars(), 1e-6)
		assert.True(t, p.SeparateGenerationCredit)
		assert.InDelta(t, 0.0900, p.GenerationCreditDollarsPerKWH, 1e-6)
	})

	t.Run("Green Mountain Free Nights - CenterPoint", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "green_mountain_tx",
			UtilityRate:     "green_mountain_free_nights",
			UtilityRateOptions: types.UtilityRateOptions{
				Location: "centerpoint",
			},
		})
		require.NoError(t, err)

		// Free Night window (9:00 PM - 6:00 AM): 11:00 PM
		pNight, err := u.priceForTime(time.Date(2026, time.June, 20, 23, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.0000, pNight.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.0000, pNight.GridUseDollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.0000, pNight.ImportRateDollars(), 1e-6)
		assert.True(t, pNight.SeparateGenerationCredit)
		assert.InDelta(t, 0.0000, pNight.GenerationCreditDollarsPerKWH, 1e-6)

		// Free Night early morning: 3:00 AM
		pMorning, err := u.priceForTime(time.Date(2026, time.June, 21, 3, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.0000, pMorning.ImportRateDollars(), 1e-6)

		// 8:00 PM is still in paid Daytime window (6:00 AM - 9:00 PM)
		pEvening, err := u.priceForTime(time.Date(2026, time.June, 20, 20, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.2400, pEvening.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.06533, pEvening.GridUseDollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.30533, pEvening.ImportRateDollars(), 1e-6)

		// Daytime (6:00 AM - 9:00 PM): 1:00 PM
		pDay, err := u.priceForTime(time.Date(2026, time.June, 20, 13, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.2400, pDay.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.06533, pDay.GridUseDollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.30533, pDay.ImportRateDollars(), 1e-6)
		assert.True(t, pDay.SeparateGenerationCredit)
		assert.InDelta(t, 0.0000, pDay.GenerationCreditDollarsPerKWH, 1e-6)
	})

	t.Run("Direct Energy Twelve Hour Power - Oncor", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "direct_energy_tx",
			UtilityRate:     "direct_energy_twelve_hour",
			UtilityRateOptions: types.UtilityRateOptions{
				Location: "oncor",
			},
		})
		require.NoError(t, err)

		// Free Window (9:00 PM - 9:00 AM): 10:00 PM
		pNight, err := u.priceForTime(time.Date(2026, time.September, 10, 22, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.0000, pNight.ImportRateDollars(), 1e-6)
		assert.True(t, pNight.SeparateGenerationCredit)
		assert.InDelta(t, 0.0000, pNight.GenerationCreditDollarsPerKWH, 1e-6)

		// Free Window morning: 7:00 AM
		pMorning, err := u.priceForTime(time.Date(2026, time.September, 11, 7, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.0000, pMorning.ImportRateDollars(), 1e-6)

		// Daytime (9:00 AM - 9:00 PM): 2:00 PM
		pDay, err := u.priceForTime(time.Date(2026, time.September, 10, 14, 0, 0, 0, ctLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.2800, pDay.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.06867, pDay.GridUseDollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.34867, pDay.ImportRateDollars(), 1e-6)
		assert.True(t, pDay.SeparateGenerationCredit)
		assert.InDelta(t, 0.0000, pDay.GenerationCreditDollarsPerKWH, 1e-6)
	})

	t.Run("Map Site Integration for Tesla Dynamic", func(t *testing.T) {
		mockDB := &storagemock.MockDatabase{}
		m := Configured(mockDB)

		// Query site with Tesla Electric Dynamic on CenterPoint
		provider, err := m.Site(context.Background(), "test-site-tx", types.Settings{
			UtilityProvider: "tesla_electric_tx",
			UtilityRate:     "tesla_dynamic",
			UtilityRateOptions: types.UtilityRateOptions{
				Location: "centerpoint",
			},
		})
		require.NoError(t, err)
		require.NotNil(t, provider)

		// Verified that it returned a SiteFees wrapper
		siteFees, ok := provider.(*SiteFees)
		require.True(t, ok, "tesla_dynamic should be wrapped in SiteFees")
		assert.Equal(t, "tesla_dynamic", siteFees.Name())

		// Verify that SiteFees applies GenerationCreditDollarsPerKWHPreMultiple (0.90) to wholesale price
		rawWholesalePrice := types.Price{
			TSStart:                       time.Date(2026, time.July, 15, 17, 0, 0, 0, ctLocation),
			TSEnd:                         time.Date(2026, time.July, 15, 18, 0, 0, 0, ctLocation),
			DollarsPerKWH:                 2.50,
			SeparateGenerationCredit:      true,
			GenerationCreditDollarsPerKWH: 2.50,
		}
		finalPrice, err := siteFees.applyFees(rawWholesalePrice)
		require.NoError(t, err)
		assert.InDelta(t, 2.25, finalPrice.GenerationCreditDollarsPerKWH, 1e-6) // 90% of $2.50
		assert.InDelta(t, 0.06533, finalPrice.GridUseDollarsPerKWH, 1e-6)       // CenterPoint delivery

		// Verify $0.00/MWh wholesale intervals multiply to $0.00/kWh during both Peak and Off-Peak
		zeroPeakWholesale := types.Price{
			Provider:                      "ercot",
			TSStart:                       time.Date(2026, time.July, 15, 19, 0, 0, 0, ctLocation),
			TSEnd:                         time.Date(2026, time.July, 15, 20, 0, 0, 0, ctLocation),
			DollarsPerKWH:                 0.0,
			SeparateGenerationCredit:      true,
			GenerationCreditDollarsPerKWH: 0.0,
		}
		zeroPeakFinal, err := siteFees.applyFees(zeroPeakWholesale)
		require.NoError(t, err)
		assert.Equal(t, 0.0, zeroPeakFinal.GenerationCreditDollarsPerKWH)
		assert.Equal(t, 0.0, zeroPeakFinal.ExportRateDollars(types.Settings{}, nil))

		zeroOffPeakWholesale := types.Price{
			Provider:                      "ercot",
			TSStart:                       time.Date(2026, time.July, 15, 14, 0, 0, 0, ctLocation),
			TSEnd:                         time.Date(2026, time.July, 15, 15, 0, 0, 0, ctLocation),
			DollarsPerKWH:                 0.0,
			SeparateGenerationCredit:      true,
			GenerationCreditDollarsPerKWH: 0.0,
		}
		zeroOffPeakFinal, err := siteFees.applyFees(zeroOffPeakWholesale)
		require.NoError(t, err)
		assert.Equal(t, 0.0, zeroOffPeakFinal.GenerationCreditDollarsPerKWH)
		assert.Equal(t, 0.0, zeroOffPeakFinal.ExportRateDollars(types.Settings{}, nil))
	})

	t.Run("Tesla Electric Dynamic - Missing or Invalid TDU", func(t *testing.T) {
		mockDB := &storagemock.MockDatabase{}
		m := Configured(mockDB)

		// Missing location
		_, err := m.Site(context.Background(), "test-site-empty", types.Settings{
			UtilityProvider: "tesla_electric_tx",
			UtilityRate:     "tesla_dynamic",
			UtilityRateOptions: types.UtilityRateOptions{
				Location: "",
			},
		})
		require.Error(t, err)
		assert.ErrorContains(t, err, "tdu location is required to determine ercot load zone")

		// Invalid location
		_, err = m.Site(context.Background(), "test-site-invalid", types.Settings{
			UtilityProvider: "tesla_electric_tx",
			UtilityRate:     "tesla_dynamic",
			UtilityRateOptions: types.UtilityRateOptions{
				Location: "nonexistent_tdu",
			},
		})
		require.Error(t, err)
		assert.ErrorContains(t, err, "unknown TDU delivery utility")
	})

	t.Run("Tesla Electric Dynamic - Oct 2026 EFL Across All Five TDUs", func(t *testing.T) {
		assertDynamicTDU := func(t *testing.T, location string, expectedDeliveryDollarsPerKWH float64) {
			t.Helper()
			u := &genericTOU{}
			require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
				UtilityProvider: "tesla_electric_tx",
				UtilityRate:     "tesla_dynamic",
				UtilityRateOptions: types.UtilityRateOptions{
					Location: location,
				},
			}))

			// On-Peak (18:00-21:00) on 2026-10-13
			pPeak, err := u.priceForTime(time.Date(2026, time.October, 13, 19, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.Equal(t, "On-Peak", pPeak.PeriodName)
			assert.InDelta(t, 0.1170, pPeak.DollarsPerKWH, 1e-6)
			assert.InDelta(t, expectedDeliveryDollarsPerKWH, pPeak.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.1170+expectedDeliveryDollarsPerKWH, pPeak.ImportRateDollars(), 1e-6)
			assert.True(t, pPeak.SeparateGenerationCredit)
			assert.InDelta(t, 0.2500, pPeak.GenerationCreditDollarsPerKWH, 1e-6)

			// Off-Peak (21:00-18:00) on 2026-10-13 and 2028 horizon
			pOffPeak, err := u.priceForTime(time.Date(2026, time.October, 13, 22, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.Equal(t, "Off-Peak", pOffPeak.PeriodName)
			assert.InDelta(t, 0.0830, pOffPeak.DollarsPerKWH, 1e-6)
			assert.InDelta(t, expectedDeliveryDollarsPerKWH, pOffPeak.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0830+expectedDeliveryDollarsPerKWH, pOffPeak.ImportRateDollars(), 1e-6)
			assert.True(t, pOffPeak.SeparateGenerationCredit)
			assert.InDelta(t, 0.0800, pOffPeak.GenerationCreditDollarsPerKWH, 1e-6)

			p2028, err := u.priceForTime(time.Date(2028, time.June, 15, 19, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.1170, p2028.DollarsPerKWH, 1e-6)
			assert.InDelta(t, expectedDeliveryDollarsPerKWH, p2028.GridUseDollarsPerKWH, 1e-6)
		}

		t.Run("centerpoint", func(t *testing.T) { assertDynamicTDU(t, "centerpoint", 0.06533) })
		t.Run("oncor", func(t *testing.T) { assertDynamicTDU(t, "oncor", 0.06867) })
		t.Run("aep_central", func(t *testing.T) { assertDynamicTDU(t, "aep_central", 0.05690) })
		t.Run("aep_north", func(t *testing.T) { assertDynamicTDU(t, "aep_north", 0.05575) })
		t.Run("tnmp", func(t *testing.T) { assertDynamicTDU(t, "tnmp", 0.07771) })
	})

	t.Run("Tesla Electric Dynamic - Wholesale Isolation Across Positive Zero and Negative Prices", func(t *testing.T) {
		ctx := context.Background()
		dayStart := time.Date(2026, time.November, 15, 0, 0, 0, 0, ctLocation)
		dayEnd := dayStart.AddDate(0, 0, 1)
		nowCT := dayStart.Add(19 * time.Hour) // 19:00 CT On-Peak
		dateKey := "LZ_HOUSTON_" + dayStart.Format("20060102")

		rawDayPrices := make([]types.Price, 24)
		for h := 0; h < 24; h++ {
			ts := dayStart.Add(time.Duration(h) * time.Hour)
			wholesale := 0.040
			switch h {
			case 14:
				wholesale = 0.0 // Zero wholesale price ($0.00/kWh)
			case 15:
				wholesale = -0.050 // Negative wholesale price (-$0.05/kWh)
			case 19:
				wholesale = 2.50 // Positive wholesale spike (+$2.50/kWh)
			}
			rawDayPrices[h] = types.Price{
				Provider:                      "ercot",
				TSStart:                       ts,
				TSEnd:                         ts.Add(time.Hour),
				DollarsPerKWH:                 wholesale,
				SeparateGenerationCredit:      true,
				GenerationCreditDollarsPerKWH: wholesale,
			}
		}

		m := Configured(nil)
		m.baseERCOT = &baseERCOT{
			nowFunc: func() time.Time { return nowCT },
			cachedPrices: map[string][]types.Price{
				dateKey: rawDayPrices,
			},
			cachedPricesTime: map[string]time.Time{
				dateKey: nowCT,
			},
			cachedConfirmedEnd: map[string]time.Time{
				dateKey: dayEnd,
			},
			cachedDAMPrices: map[string][]types.Price{
				dateKey: rawDayPrices,
			},
		}

		settings := types.Settings{
			UtilityProvider: "tesla_electric_tx",
			UtilityRate:     "tesla_dynamic",
			UtilityRateOptions: types.UtilityRateOptions{
				Location: "centerpoint",
			},
		}
		u, err := m.Site(ctx, "site-tx-isolation", settings)
		require.NoError(t, err)

		// 1. Positive wholesale spike at 19:00 CT On-Peak via GetCurrentPrice:
		// fixed TOU import stays $0.1170 + $0.06533 = $0.18233/kWh while export scales to $2.25/kWh.
		curPrice, err := u.GetCurrentPrice(ctx)
		require.NoError(t, err)
		assert.Equal(t, "On-Peak", curPrice.PeriodName)
		assert.InDelta(t, 0.1170, curPrice.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.06533, curPrice.GridUseDollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.18233, curPrice.ImportRateDollars(), 1e-6)
		assert.True(t, curPrice.SeparateGenerationCredit)
		assert.InDelta(t, 2.25, curPrice.GenerationCreditDollarsPerKWH, 1e-6)
		assert.InDelta(t, 2.25, curPrice.ExportRateDollars(settings, nil), 1e-6)

		// Raw baseERCOT cache and baseERCOTZone must remain untouched ($2.50/kWh DollarsPerKWH).
		rawCur, err := m.baseERCOT.GetCurrentPrice(ctx, "LZ_HOUSTON")
		require.NoError(t, err)
		assert.InDelta(t, 2.50, rawCur.DollarsPerKWH, 1e-6)

		houstonZone, err := m.baseERCOT.Zone("LZ_HOUSTON")
		require.NoError(t, err)
		zoneCur, err := houstonZone.GetCurrentPrice(ctx)
		require.NoError(t, err)
		assert.InDelta(t, 2.50, zoneCur.DollarsPerKWH, 1e-6)

		// 2. Confirmed prices for 14:00 CT ($0.00/kWh) and 15:00 CT (-$0.05/kWh) Off-Peak:
		confirmed, err := u.GetConfirmedPrices(ctx, dayStart.Add(14*time.Hour), dayStart.Add(16*time.Hour))
		require.NoError(t, err)
		if assert.Len(t, confirmed, 2) {
			// 14:00 CT: $0.00/kWh live wholesale keeps $0.00/kWh export (does not fall back to $0.0800 static)
			assert.Equal(t, "Off-Peak", confirmed[0].PeriodName)
			assert.InDelta(t, 0.0830, confirmed[0].DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06533, confirmed[0].GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.14833, confirmed[0].ImportRateDollars(), 1e-6)
			assert.True(t, confirmed[0].SeparateGenerationCredit)
			assert.InDelta(t, 0.0, confirmed[0].GenerationCreditDollarsPerKWH, 1e-6)

			// 15:00 CT: -$0.05/kWh live wholesale keeps fixed $0.0830/kWh import and scales export to -$0.045/kWh
			assert.Equal(t, "Off-Peak", confirmed[1].PeriodName)
			assert.InDelta(t, 0.0830, confirmed[1].DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06533, confirmed[1].GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.14833, confirmed[1].ImportRateDollars(), 1e-6)
			assert.True(t, confirmed[1].SeparateGenerationCredit)
			assert.InDelta(t, -0.045, confirmed[1].GenerationCreditDollarsPerKWH, 1e-6)
		}

		// 3. Future prices after 19:00 CT keep fixed $0.0830/kWh Off-Peak imports and 90% DAM exports.
		m.baseERCOT.nowFunc = func() time.Time { return dayStart.Add(10 * time.Hour) }
		future, err := u.GetFuturePrices(ctx)
		require.NoError(t, err)
		require.NotEmpty(t, future)
		for _, fp := range future {
			if fp.TSStart.Hour() >= 18 && fp.TSStart.Hour() < 21 {
				assert.InDelta(t, 0.1170, fp.DollarsPerKWH, 1e-6)
			} else {
				assert.InDelta(t, 0.0830, fp.DollarsPerKWH, 1e-6)
			}
		}
	})

	t.Run("Tesla Electric Fixed - Oct 2026 Wind Hours and Standard Across All Five TDUs", func(t *testing.T) {
		assertFixedTDU := func(t *testing.T, location string, expectedDeliveryDollarsPerKWH float64) {
			t.Helper()
			u := &genericTOU{}
			require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
				UtilityProvider: "tesla_electric_tx",
				UtilityRate:     "tesla_fixed",
				UtilityRateOptions: types.UtilityRateOptions{
					Location: location,
				},
			}))

			// Pre-2026-10-13 boundary: Oct 12 23:00 CT
			pPre, err := u.priceForTime(time.Date(2026, time.October, 12, 23, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.Equal(t, "Standard", pPre.PeriodName)
			assert.InDelta(t, 0.1150, pPre.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0900, pPre.GenerationCreditDollarsPerKWH, 1e-6)

			// Wind Hours (00:00-04:00): Oct 13 02:00 CT
			pWind, err := u.priceForTime(time.Date(2026, time.October, 13, 2, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.Equal(t, "Wind Hours", pWind.PeriodName)
			assert.InDelta(t, 0.0720, pWind.DollarsPerKWH, 1e-6)
			assert.InDelta(t, expectedDeliveryDollarsPerKWH, pWind.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0720+expectedDeliveryDollarsPerKWH, pWind.ImportRateDollars(), 1e-6)
			assert.True(t, pWind.SeparateGenerationCredit)
			assert.InDelta(t, 0.0300, pWind.GenerationCreditDollarsPerKWH, 1e-6)

			// Standard (04:00-24:00): Oct 13 04:00 CT
			pStd, err := u.priceForTime(time.Date(2026, time.October, 13, 4, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.Equal(t, "Standard", pStd.PeriodName)
			assert.InDelta(t, 0.1230, pStd.DollarsPerKWH, 1e-6)
			assert.InDelta(t, expectedDeliveryDollarsPerKWH, pStd.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.1230+expectedDeliveryDollarsPerKWH, pStd.ImportRateDollars(), 1e-6)
			assert.True(t, pStd.SeparateGenerationCredit)
			assert.InDelta(t, 0.0300, pStd.GenerationCreditDollarsPerKWH, 1e-6)
		}

		t.Run("centerpoint", func(t *testing.T) { assertFixedTDU(t, "centerpoint", 0.06533) })
		t.Run("oncor", func(t *testing.T) { assertFixedTDU(t, "oncor", 0.06867) })
		t.Run("aep_central", func(t *testing.T) { assertFixedTDU(t, "aep_central", 0.05690) })
		t.Run("aep_north", func(t *testing.T) { assertFixedTDU(t, "aep_north", 0.05575) })
		t.Run("tnmp", func(t *testing.T) { assertFixedTDU(t, "tnmp", 0.07771) })
	})

	t.Run("TNMP December 2026 Rider IS and Free Nights Overnight Waiver", func(t *testing.T) {
		t.Run("24h delivery plan splits Dec 2026 and reverts Jan 2027", func(t *testing.T) {
			u := &genericTOU{}
			require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
				UtilityProvider: "tesla_electric_tx",
				UtilityRate:     "tesla_fixed",
				UtilityRateOptions: types.UtilityRateOptions{
					Location: "tnmp",
				},
			}))

			pNov, err := u.priceForTime(time.Date(2026, time.November, 30, 23, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.07771, pNov.GridUseDollarsPerKWH, 1e-6)

			pDecStart, err := u.priceForTime(time.Date(2026, time.December, 1, 0, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.09340, pDecStart.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0720+0.09340, pDecStart.ImportRateDollars(), 1e-6)

			pDecEnd, err := u.priceForTime(time.Date(2026, time.December, 31, 23, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.09340, pDecEnd.GridUseDollarsPerKWH, 1e-6)

			pJan2027, err := u.priceForTime(time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.07771, pJan2027.GridUseDollarsPerKWH, 1e-6)

			pDec2027, err := u.priceForTime(time.Date(2027, time.December, 15, 12, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.07771, pDec2027.GridUseDollarsPerKWH, 1e-6)
		})

		t.Run("Green Mountain Free Nights keeps overnight delivery waived in Dec 2026", func(t *testing.T) {
			u := &genericTOU{}
			require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
				UtilityProvider: "green_mountain_tx",
				UtilityRate:     "green_mountain_free_nights",
				UtilityRateOptions: types.UtilityRateOptions{
					Location: "tnmp",
				},
			}))

			pDayDec, err := u.priceForTime(time.Date(2026, time.December, 15, 12, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.201857, pDayDec.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.09340, pDayDec.GridUseDollarsPerKWH, 1e-6)

			pNightDec, err := u.priceForTime(time.Date(2026, time.December, 15, 23, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.0000, pNightDec.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0000, pNightDec.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0000, pNightDec.ImportRateDollars(), 1e-6)
		})

		t.Run("Direct Energy Twelve Hour Power keeps overnight delivery waived in Dec 2026", func(t *testing.T) {
			u := &genericTOU{}
			require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
				UtilityProvider: "direct_energy_tx",
				UtilityRate:     "direct_energy_twelve_hour",
				UtilityRateOptions: types.UtilityRateOptions{
					Location: "tnmp",
				},
			}))

			pDayDec, err := u.priceForTime(time.Date(2026, time.December, 15, 12, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.232190, pDayDec.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.09340, pDayDec.GridUseDollarsPerKWH, 1e-6)

			pMorningDec, err := u.priceForTime(time.Date(2026, time.December, 15, 7, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.0000, pMorningDec.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0000, pMorningDec.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0000, pMorningDec.ImportRateDollars(), 1e-6)
		})
	})

	t.Run("Green Mountain Free Nights - Nov 2026 EFL Across All Five TDUs", func(t *testing.T) {
		assertGMFreeNights := func(t *testing.T, location string, expectedDayDollarsPerKWH, expectedDeliveryDollarsPerKWH float64) {
			t.Helper()
			u := &genericTOU{}
			require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
				UtilityProvider: "green_mountain_tx",
				UtilityRate:     "green_mountain_free_nights",
				UtilityRateOptions: types.UtilityRateOptions{
					Location: location,
				},
			}))

			pPre, err := u.priceForTime(time.Date(2026, time.November, 12, 12, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.2400, pPre.DollarsPerKWH, 1e-6)

			pPost, err := u.priceForTime(time.Date(2026, time.November, 13, 12, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, expectedDayDollarsPerKWH, pPost.DollarsPerKWH, 1e-6)
			assert.InDelta(t, expectedDeliveryDollarsPerKWH, pPost.GridUseDollarsPerKWH, 1e-6)
			assert.True(t, pPost.SeparateGenerationCredit)
			assert.InDelta(t, 0.0000, pPost.GenerationCreditDollarsPerKWH, 1e-6)

			pNight, err := u.priceForTime(time.Date(2026, time.November, 13, 22, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.0000, pNight.ImportRateDollars(), 1e-6)
		}

		t.Run("centerpoint", func(t *testing.T) { assertGMFreeNights(t, "centerpoint", 0.191388, 0.06533) })
		t.Run("oncor", func(t *testing.T) { assertGMFreeNights(t, "oncor", 0.198203, 0.06867) })
		t.Run("aep_central", func(t *testing.T) { assertGMFreeNights(t, "aep_central", 0.195223, 0.05690) })
		t.Run("aep_north", func(t *testing.T) { assertGMFreeNights(t, "aep_north", 0.202525, 0.05575) })
		t.Run("tnmp", func(t *testing.T) { assertGMFreeNights(t, "tnmp", 0.201857, 0.07771) })
	})

	t.Run("Green Mountain Fixed and Pollution Free e-Plus 12 Top-Level Plans", func(t *testing.T) {
		gmInfo := greenMountainUtilityInfo()
		if assert.Len(t, gmInfo.Rates, 3) {
			for _, r := range gmInfo.Rates {
				for _, opt := range r.Options {
					assert.NotEqual(t, "rateClass", opt.Field, "rate %s should not expose rateClass option", r.ID)
				}
			}
		}

		assertGMPlan := func(t *testing.T, rateID, location string, expectedImportDollarsPerKWH, expectedExportDollarsPerKWH, expectedDeliveryDollarsPerKWH float64) {
			t.Helper()
			settings := types.Settings{
				UtilityProvider: "green_mountain_tx",
				UtilityRate:     rateID,
				UtilityRateOptions: types.UtilityRateOptions{
					Location: location,
				},
			}
			u := &genericTOU{}
			require.NoError(t, u.ApplySettings(context.Background(), settings))

			p, err := u.priceForTime(time.Date(2026, time.November, 20, 12, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.Equal(t, "Standard", p.PeriodName)
			assert.InDelta(t, expectedImportDollarsPerKWH, p.DollarsPerKWH, 1e-6)
			assert.InDelta(t, expectedDeliveryDollarsPerKWH, p.GridUseDollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, expectedExportDollarsPerKWH, p.GenerationCreditDollarsPerKWH, 1e-6)
			assert.InDelta(t, expectedExportDollarsPerKWH, p.ExportRateDollars(settings, nil), 1e-6)
		}

		t.Run("green_mountain_fixed pre-Nov 13 history preserved", func(t *testing.T) {
			u := &genericTOU{}
			require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
				UtilityProvider: "green_mountain_tx",
				UtilityRate:     "green_mountain_fixed",
				UtilityRateOptions: types.UtilityRateOptions{
					Location: "centerpoint",
				},
			}))
			pPre, err := u.priceForTime(time.Date(2026, time.November, 12, 12, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.1250, pPre.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0300, pPre.GenerationCreditDollarsPerKWH, 1e-6)
		})

		t.Run("green_mountain_fixed centerpoint", func(t *testing.T) { assertGMPlan(t, "green_mountain_fixed", "centerpoint", 0.1070, 0.0570, 0.06533) })
		t.Run("green_mountain_fixed oncor", func(t *testing.T) { assertGMPlan(t, "green_mountain_fixed", "oncor", 0.1130, 0.0630, 0.06867) })
		t.Run("green_mountain_fixed aep_central", func(t *testing.T) { assertGMPlan(t, "green_mountain_fixed", "aep_central", 0.1050, 0.0550, 0.05690) })
		t.Run("green_mountain_fixed aep_north", func(t *testing.T) { assertGMPlan(t, "green_mountain_fixed", "aep_north", 0.1050, 0.0550, 0.05575) })
		t.Run("green_mountain_fixed tnmp", func(t *testing.T) { assertGMPlan(t, "green_mountain_fixed", "tnmp", 0.1090, 0.0590, 0.07771) })

		t.Run("green_mountain_eplus_12 centerpoint", func(t *testing.T) {
			assertGMPlan(t, "green_mountain_eplus_12", "centerpoint", 0.087438, 0.0000, 0.06533)
		})
		t.Run("green_mountain_eplus_12 oncor", func(t *testing.T) { assertGMPlan(t, "green_mountain_eplus_12", "oncor", 0.088796, 0.0000, 0.06867) })
		t.Run("green_mountain_eplus_12 aep_central", func(t *testing.T) {
			assertGMPlan(t, "green_mountain_eplus_12", "aep_central", 0.090981, 0.0000, 0.05690)
		})
		t.Run("green_mountain_eplus_12 aep_north", func(t *testing.T) { assertGMPlan(t, "green_mountain_eplus_12", "aep_north", 0.102128, 0.0000, 0.05575) })
		t.Run("green_mountain_eplus_12 tnmp", func(t *testing.T) { assertGMPlan(t, "green_mountain_eplus_12", "tnmp", 0.084009, 0.0000, 0.07771) })
	})

	t.Run("Direct Energy Twelve Hour Power - Nov 2026 EFL Across All Five TDUs", func(t *testing.T) {
		assertDETwelveHour := func(t *testing.T, location string, expectedDayDollarsPerKWH, expectedDeliveryDollarsPerKWH float64) {
			t.Helper()
			u := &genericTOU{}
			require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
				UtilityProvider: "direct_energy_tx",
				UtilityRate:     "direct_energy_twelve_hour",
				UtilityRateOptions: types.UtilityRateOptions{
					Location: location,
				},
			}))

			pPre, err := u.priceForTime(time.Date(2026, time.November, 12, 14, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.2800, pPre.DollarsPerKWH, 1e-6)

			pPost, err := u.priceForTime(time.Date(2026, time.November, 13, 14, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, expectedDayDollarsPerKWH, pPost.DollarsPerKWH, 1e-6)
			assert.InDelta(t, expectedDeliveryDollarsPerKWH, pPost.GridUseDollarsPerKWH, 1e-6)
			assert.True(t, pPost.SeparateGenerationCredit)
			assert.InDelta(t, 0.0000, pPost.GenerationCreditDollarsPerKWH, 1e-6)

			pFree, err := u.priceForTime(time.Date(2026, time.November, 13, 8, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.0000, pFree.ImportRateDollars(), 1e-6)
		}

		t.Run("centerpoint", func(t *testing.T) { assertDETwelveHour(t, "centerpoint", 0.198346, 0.06533) })
		t.Run("oncor", func(t *testing.T) { assertDETwelveHour(t, "oncor", 0.224795, 0.06867) })
		t.Run("aep_central", func(t *testing.T) { assertDETwelveHour(t, "aep_central", 0.218798, 0.05690) })
		t.Run("aep_north", func(t *testing.T) { assertDETwelveHour(t, "aep_north", 0.238127, 0.05575) })
		t.Run("tnmp", func(t *testing.T) { assertDETwelveHour(t, "tnmp", 0.232190, 0.07771) })
	})

	t.Run("Direct Energy Live Brighter and Solar Unlimited 12 Top-Level Plans", func(t *testing.T) {
		deInfo := directEnergyUtilityInfo()
		if assert.Len(t, deInfo.Rates, 3) {
			for _, r := range deInfo.Rates {
				for _, opt := range r.Options {
					assert.NotEqual(t, "rateClass", opt.Field, "rate %s should not expose rateClass option", r.ID)
					if r.ID == "direct_energy_solar_unlimited_12" && opt.Field == "location" {
						for _, c := range opt.Choices {
							assert.NotEqual(t, "tnmp", c.Value, "direct_energy_solar_unlimited_12 should omit tnmp from TDU choices")
						}
					}
				}
			}
		}

		assertDEPlan := func(t *testing.T, rateID, location string, expectedImportDollarsPerKWH, expectedExportDollarsPerKWH, expectedDeliveryDollarsPerKWH float64) {
			t.Helper()
			settings := types.Settings{
				UtilityProvider: "direct_energy_tx",
				UtilityRate:     rateID,
				UtilityRateOptions: types.UtilityRateOptions{
					Location: location,
				},
			}
			u := &genericTOU{}
			require.NoError(t, u.ApplySettings(context.Background(), settings))

			p, err := u.priceForTime(time.Date(2026, time.November, 20, 12, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.Equal(t, "Standard", p.PeriodName)
			assert.InDelta(t, expectedImportDollarsPerKWH, p.DollarsPerKWH, 1e-6)
			assert.InDelta(t, expectedDeliveryDollarsPerKWH, p.GridUseDollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, expectedExportDollarsPerKWH, p.GenerationCreditDollarsPerKWH, 1e-6)
			assert.InDelta(t, expectedExportDollarsPerKWH, p.ExportRateDollars(settings, nil), 1e-6)
		}

		t.Run("pre-Nov 13 Live Brighter sets SeparateGenerationCredit to $0.00/kWh", func(t *testing.T) {
			settings := types.Settings{
				UtilityProvider: "direct_energy_tx",
				UtilityRate:     "direct_energy_live_brighter",
				UtilityRateOptions: types.UtilityRateOptions{
					Location: "centerpoint",
				},
			}
			u := &genericTOU{}
			require.NoError(t, u.ApplySettings(context.Background(), settings))

			pPre, err := u.priceForTime(time.Date(2026, time.June, 15, 12, 0, 0, 0, ctLocation))
			require.NoError(t, err)
			assert.InDelta(t, 0.1200, pPre.DollarsPerKWH, 1e-6)
			assert.True(t, pPre.SeparateGenerationCredit)
			assert.InDelta(t, 0.0000, pPre.GenerationCreditDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0000, pPre.ExportRateDollars(settings, nil), 1e-6)
		})

		t.Run("direct_energy_live_brighter centerpoint", func(t *testing.T) {
			assertDEPlan(t, "direct_energy_live_brighter", "centerpoint", 0.079963, 0.0000, 0.06533)
		})
		t.Run("direct_energy_live_brighter oncor", func(t *testing.T) {
			assertDEPlan(t, "direct_energy_live_brighter", "oncor", 0.091321, 0.0000, 0.06867)
		})
		t.Run("direct_energy_live_brighter aep_central", func(t *testing.T) {
			assertDEPlan(t, "direct_energy_live_brighter", "aep_central", 0.093506, 0.0000, 0.05690)
		})
		t.Run("direct_energy_live_brighter aep_north", func(t *testing.T) {
			assertDEPlan(t, "direct_energy_live_brighter", "aep_north", 0.100653, 0.0000, 0.05575)
		})
		t.Run("direct_energy_live_brighter tnmp", func(t *testing.T) {
			assertDEPlan(t, "direct_energy_live_brighter", "tnmp", 0.086534, 0.0000, 0.07771)
		})

		t.Run("direct_energy_solar_unlimited_12 centerpoint", func(t *testing.T) {
			assertDEPlan(t, "direct_energy_solar_unlimited_12", "centerpoint", 0.1090, 0.0590, 0.06533)
		})
		t.Run("direct_energy_solar_unlimited_12 oncor", func(t *testing.T) {
			assertDEPlan(t, "direct_energy_solar_unlimited_12", "oncor", 0.1130, 0.0630, 0.06867)
		})
		t.Run("direct_energy_solar_unlimited_12 aep_central", func(t *testing.T) {
			assertDEPlan(t, "direct_energy_solar_unlimited_12", "aep_central", 0.1040, 0.0540, 0.05690)
		})
		t.Run("direct_energy_solar_unlimited_12 aep_north", func(t *testing.T) {
			assertDEPlan(t, "direct_energy_solar_unlimited_12", "aep_north", 0.1040, 0.0540, 0.05575)
		})

		t.Run("direct_energy_solar_unlimited_12 rejects tnmp", func(t *testing.T) {
			u := &genericTOU{}
			err := u.ApplySettings(context.Background(), types.Settings{
				UtilityProvider: "direct_energy_tx",
				UtilityRate:     "direct_energy_solar_unlimited_12",
				UtilityRateOptions: types.UtilityRateOptions{
					Location: "tnmp",
				},
			})
			require.Error(t, err)
			assert.ErrorContains(t, err, "Direct Solar Unlimited 12 is not available")
		})
	})
}
