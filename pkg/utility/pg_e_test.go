package utility

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPacificGasAndElectric(t *testing.T) {
	t.Run("E-1 flat rate calculation", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pg_e",
			UtilityRate:     "pg_e_e1",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "net",
			},
		})
		require.NoError(t, err)

		targetTime := time.Date(2026, time.July, 15, 12, 0, 0, 0, ptLocation)
		p, err := u.priceForTime(targetTime)
		require.NoError(t, err)

		// Retail rate = $0.32561.
		// NBC = $0.01230.
		// DollarsPerKWH = $0.32561 - $0.01230 = $0.31331.
		// GridUseDollarsPerKWH = $0.01230.
		assert.InDelta(t, 0.31331, p.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.01230, p.GridUseDollarsPerKWH, 1e-6)
		assert.False(t, p.SeparateGenerationCredit)

		periods, err := u.GetPeriods(context.Background())
		require.NoError(t, err)
		assert.Empty(t, periods)
	})

	t.Run("E-TOU-C summer peak with baseline credit", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pg_e",
			UtilityRate:     "pg_e_e_tou_c",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "sbp",
			},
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

		// Summer On-Peak: July 15, 2026, 5:00 PM (17:00).
		// Peak = $0.52240. Baseline credit = $0.08140. NBC = $0.01230.
		// DollarsPerKWH = 0.52240 - 0.08140 - 0.01230 = 0.42870.
		targetTime := time.Date(2026, time.July, 15, 17, 0, 0, 0, ptLocation)
		p, err := u.priceForTime(targetTime)
		require.NoError(t, err)

		assert.InDelta(t, 0.42870, p.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.01230, p.GridUseDollarsPerKWH, 1e-6)
		assert.True(t, p.SeparateGenerationCredit)

		// Default cohort ("2026") July Weekday Hour 17 base EEC (0.32547) + ACC Plus (0.00880) = 0.33427
		assert.InDelta(t, 0.32547+0.00880, p.GenerationCreditDollarsPerKWH, 1e-6)
	})

	t.Run("E-TOU-D winter holiday weekday", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pg_e",
			UtilityRate:     "pg_e_e_tou_d",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "nem2",
			},
		})
		require.NoError(t, err)

		// New Year's Day 2026 (Jan 1) is a Thursday.
		// Winter Off-Peak: $0.34886. NBC = $0.01230.
		// DollarsPerKWH = 0.34886 - 0.01230 = 0.33656.
		targetTime := time.Date(2026, time.January, 1, 17, 0, 0, 0, ptLocation) // 5 PM on holiday
		p, err := u.priceForTime(targetTime)
		require.NoError(t, err)

		assert.InDelta(t, 0.33656, p.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.01230, p.GridUseDollarsPerKWH, 1e-6)
		assert.False(t, p.SeparateGenerationCredit)
	})

	t.Run("E-ELEC winter part-peak", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pg_e",
			UtilityRate:     "pg_e_e_elec",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "nem2",
			},
		})
		require.NoError(t, err)

		periods, err := u.GetPeriods(context.Background())
		require.NoError(t, err)
		names := make(map[string]bool)
		for _, p := range periods {
			names[p.Name] = true
		}
		assert.True(t, names["On-Peak"])
		assert.True(t, names["Partial Peak"])
		assert.True(t, names["Off-Peak"])

		// Winter Part-Peak: Dec 15, 2026, 3:00 PM (15:00).
		// Part-Peak = $0.29854. NBC = $0.01230.
		// DollarsPerKWH = 0.29854 - 0.01230 = 0.28624.
		targetTime := time.Date(2026, time.December, 15, 15, 0, 0, 0, ptLocation)
		p, err := u.priceForTime(targetTime)
		require.NoError(t, err)

		assert.InDelta(t, 0.28624, p.DollarsPerKWH, 1e-6)
		assert.InDelta(t, 0.01230, p.GridUseDollarsPerKWH, 1e-6)
	})

	t.Run("EV2 summer peak vs off-peak", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pg_e",
			UtilityRate:     "pg_e_ev2",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "net",
			},
		})
		require.NoError(t, err)

		// Summer On-Peak: July 15, 2026, 6:00 PM (18:00).
		// Peak = $0.53809. NBC = $0.01230.
		// DollarsPerKWH = 0.53809 - 0.01230 = 0.52579.
		tPeak := time.Date(2026, time.July, 15, 18, 0, 0, 0, ptLocation)
		pPeak, err := u.priceForTime(tPeak)
		require.NoError(t, err)
		assert.InDelta(t, 0.52579, pPeak.DollarsPerKWH, 1e-6)

		// Summer Off-Peak: July 15, 2026, 8:00 AM (08:00).
		// Off-Peak = $0.22558. NBC = $0.01230.
		// DollarsPerKWH = 0.22558 - 0.01230 = 0.21328.
		tOff := time.Date(2026, time.July, 15, 8, 0, 0, 0, ptLocation)
		pOff, err := u.priceForTime(tOff)
		require.NoError(t, err)
		assert.InDelta(t, 0.21328, pOff.DollarsPerKWH, 1e-6)
	})

	t.Run("pgEUtilityInfo exposes 2023-2027 and non_locked applicationYear options and GetSettingsWarning", func(t *testing.T) {
		info := pgEUtilityInfo()
		assert.Equal(t, "pg_e", info.ID)
		assert.NotNil(t, info.GetSettingsWarning)
		require.Len(t, info.Rates, 5)

		for _, rate := range info.Rates {
			if assert.Len(t, rate.Options, 2, "rate %s should have netMeteringScheme and applicationYear options", rate.ID) {
				assert.Equal(t, "netMeteringScheme", rate.Options[0].Field)
				assert.Equal(t, "sbp", rate.Options[0].Default)

				appYearOpt := rate.Options[1]
				assert.Equal(t, "applicationYear", appYearOpt.Field)
				assert.Equal(t, types.UtilityOptionTypeSelect, appYearOpt.Type)
				assert.Equal(t, "2026", appYearOpt.Default)
				assert.Equal(t, map[string][]any{"netMeteringScheme": {"sbp"}}, appYearOpt.DependsOn)
				if assert.Len(t, appYearOpt.Choices, 6) {
					assert.Equal(t, "2023", appYearOpt.Choices[0].Value)
					assert.Equal(t, "2024", appYearOpt.Choices[1].Value)
					assert.Equal(t, "2025", appYearOpt.Choices[2].Value)
					assert.Equal(t, "2026", appYearOpt.Choices[3].Value)
					assert.Equal(t, "2027", appYearOpt.Choices[4].Value)
					assert.Equal(t, "non_locked", appYearOpt.Choices[5].Value)
				}
			}
		}
	})

	t.Run("2023, 2024, and 2025 SBP cohorts across 2026 and 2027 with ACC Plus adders", func(t *testing.T) {
		s2023 := types.Settings{
			UtilityProvider: "pg_e",
			UtilityRate:     "pg_e_e_elec",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "sbp",
				ApplicationYear:   "2023",
			},
		}
		u2023 := &genericTOU{}
		require.NoError(t, u2023.ApplySettings(context.Background(), s2023))

		s2024 := types.Settings{
			UtilityProvider: "pg_e",
			UtilityRate:     "pg_e_e_elec",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "sbp",
				ApplicationYear:   "2024",
			},
		}
		u2024 := &genericTOU{}
		require.NoError(t, u2024.ApplySettings(context.Background(), s2024))

		s2025 := types.Settings{
			UtilityProvider: "pg_e",
			UtilityRate:     "pg_e_e_elec",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "sbp",
				ApplicationYear:   "2025",
			},
		}
		u2025 := &genericTOU{}
		require.NoError(t, u2025.ApplySettings(context.Background(), s2025))

		// 2026 Sep_Weekday_19 (Tuesday Sep 15, 2026 at 19:00): NBT23/NBT24 base = $2.52139/kWh
		sep2026Weekday19 := time.Date(2026, time.September, 15, 19, 0, 0, 0, ptLocation)
		p2023Sep26, err := u2023.priceForTime(sep2026Weekday19)
		require.NoError(t, err)
		p2024Sep26, err := u2024.priceForTime(sep2026Weekday19)
		require.NoError(t, err)
		assert.InDelta(t, 2.52139+0.02200, p2023Sep26.ExportRateDollars(s2023, nil), 1e-6)
		assert.InDelta(t, 2.52139+0.01760, p2024Sep26.ExportRateDollars(s2024, nil), 1e-6)

		// 2027 Aug_Weekend_19 (Saturday Aug 14, 2027 at 19:00): NBT23/NBT24 base = $1.96658/kWh
		aug2027Weekend19 := time.Date(2027, time.August, 14, 19, 0, 0, 0, ptLocation)
		p2023Aug27, err := u2023.priceForTime(aug2027Weekend19)
		require.NoError(t, err)
		p2024Aug27, err := u2024.priceForTime(aug2027Weekend19)
		require.NoError(t, err)
		assert.InDelta(t, 1.96658+0.02200, p2023Aug27.ExportRateDollars(s2023, nil), 1e-6)
		assert.InDelta(t, 1.96658+0.01760, p2024Aug27.ExportRateDollars(s2024, nil), 1e-6)

		// Observed 2027 Independence Day (Monday July 5, 2027 at 17:00) -> NBT23 Jul_Weekend_17 = $0.22141 + $0.02200
		p2023Jul5, err := u2023.priceForTime(time.Date(2027, time.July, 5, 17, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.22141+0.02200, p2023Jul5.ExportRateDollars(s2023, nil), 1e-6)

		// 2025 cohort uses NBT25/NBT26 base EEC + $0.01320/kWh ACC Plus
		p2025Jul26, err := u2025.priceForTime(time.Date(2026, time.July, 15, 17, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.32547+0.01320, p2025Jul26.ExportRateDollars(s2025, nil), 1e-6)

		p2025Aug27, err := u2025.priceForTime(time.Date(2027, time.August, 15, 22, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 1.12089+0.01320, p2025Aug27.ExportRateDollars(s2025, nil), 1e-6)
	})

	t.Run("2027 SBP NBT26 default and explicit cohort export credits and holiday shifts", func(t *testing.T) {
		defaultSettings := types.Settings{
			UtilityProvider: "pg_e",
			UtilityRate:     "pg_e_e_elec",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "sbp",
			},
		}
		uDefault := &genericTOU{}
		require.NoError(t, uDefault.ApplySettings(context.Background(), defaultSettings))

		explicit2026Settings := types.Settings{
			UtilityProvider: "pg_e",
			UtilityRate:     "pg_e_e_elec",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "sbp",
				ApplicationYear:   "2026",
			},
		}
		uExplicit := &genericTOU{}
		require.NoError(t, uExplicit.ApplySettings(context.Background(), explicit2026Settings))

		// 2026 Aug_Weekend_22 base $0.94703 + $0.00880 ACC Plus = $0.95583/kWh (Sunday Aug 16, 2026 at 22:00)
		aug2026Weekend22 := time.Date(2026, time.August, 16, 22, 0, 0, 0, ptLocation)
		p2026, err := uDefault.priceForTime(aug2026Weekend22)
		require.NoError(t, err)
		if assert.True(t, p2026.SeparateGenerationCredit) {
			assert.InDelta(t, 0.94703+0.00880, p2026.ExportRateDollars(defaultSettings, nil), 1e-6)
		}

		// 2027 NBT26 Aug_Weekend_22 = $1.12089 + $0.00880 = $1.12969/kWh (Sunday Aug 15, 2027 at 22:00)
		aug2027Weekend22 := time.Date(2027, time.August, 15, 22, 0, 0, 0, ptLocation)
		pDefault, err := uDefault.priceForTime(aug2027Weekend22)
		require.NoError(t, err)
		pExplicit, err := uExplicit.priceForTime(aug2027Weekend22)
		require.NoError(t, err)
		if assert.True(t, pDefault.SeparateGenerationCredit) {
			assert.InDelta(t, 1.12089+0.00880, pDefault.ExportRateDollars(defaultSettings, nil), 1e-6)
			assert.InDelta(t, 1.12089+0.00880, pExplicit.ExportRateDollars(explicit2026Settings, nil), 1e-6)
		}

		// Regular July 2027 weekday (Wednesday July 14, 2027 at 17:00) -> Jul_Weekday_17 = $0.32787 + $0.00880
		jul2027Weekday17, err := uExplicit.priceForTime(time.Date(2027, time.July, 14, 17, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.32787+0.00880, jul2027Weekday17.ExportRateDollars(explicit2026Settings, nil), 1e-6)

		// Observed Independence Day (Monday July 5, 2027 at 17:00) -> Jul_Weekend_17 = $0.04588 + $0.00880
		jul5Holiday17, err := uExplicit.priceForTime(time.Date(2027, time.July, 5, 17, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.04588+0.00880, jul5Holiday17.ExportRateDollars(explicit2026Settings, nil), 1e-6)

		// Observed Christmas Day (Friday Dec 24, 2027 at 17:00) -> Dec_Weekend_17 = $0.09573 + $0.00880
		dec24Holiday17, err := uExplicit.priceForTime(time.Date(2027, time.December, 24, 17, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.09573+0.00880, dec24Holiday17.ExportRateDollars(explicit2026Settings, nil), 1e-6)
	})

	t.Run("2027 SBP NBT27 and non_locked cohorts, zero-valued slots, and 2026 preservation", func(t *testing.T) {
		s2027 := types.Settings{
			UtilityProvider: "pg_e",
			UtilityRate:     "pg_e_e_elec",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "sbp",
				ApplicationYear:   "2027",
			},
		}
		u2027 := &genericTOU{}
		require.NoError(t, u2027.ApplySettings(context.Background(), s2027))

		sNonLocked := types.Settings{
			UtilityProvider: "pg_e",
			UtilityRate:     "pg_e_e_elec",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "sbp",
				ApplicationYear:   "non_locked",
			},
		}
		uNonLocked := &genericTOU{}
		require.NoError(t, uNonLocked.ApplySettings(context.Background(), sNonLocked))

		// 2026 dates under ApplicationYear "2027" and "non_locked" use 2026 NBT26 base credits + cohort ACC Plus
		p2026Weekday, err := u2027.priceForTime(time.Date(2026, time.July, 15, 17, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.32547+0.00440, p2026Weekday.ExportRateDollars(s2027, nil), 1e-6)

		p2026Weekend, err := u2027.priceForTime(time.Date(2026, time.August, 16, 22, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.94703+0.00440, p2026Weekend.ExportRateDollars(s2027, nil), 1e-6)

		p2026NonLocked, err := uNonLocked.priceForTime(time.Date(2026, time.July, 15, 17, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.32547, p2026NonLocked.ExportRateDollars(sNonLocked, nil), 1e-6)

		// 2027 NBT27/NBT00 Aug_Weekend_19 base = $0.26775/kWh (Saturday Aug 14, 2027 at 19:00)
		pAugWeekend19, err := u2027.priceForTime(time.Date(2027, time.August, 14, 19, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		if assert.True(t, pAugWeekend19.SeparateGenerationCredit) {
			assert.InDelta(t, 0.26775+0.00440, pAugWeekend19.ExportRateDollars(s2027, nil), 1e-6)
		}
		pNonLockedAug19, err := uNonLocked.priceForTime(time.Date(2027, time.August, 14, 19, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.26775, pNonLockedAug19.ExportRateDollars(sNonLocked, nil), 1e-6)

		// Observed 2027 weekday holidays use 2027 NBT27 weekend credits + cohort ACC Plus
		pJul5Holiday17, err := u2027.priceForTime(time.Date(2027, time.July, 5, 17, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.14093+0.00440, pJul5Holiday17.ExportRateDollars(s2027, nil), 1e-6)

		pDec24Holiday17, err := u2027.priceForTime(time.Date(2027, time.December, 24, 17, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.InDelta(t, 0.24203+0.00440, pDec24Holiday17.ExportRateDollars(s2027, nil), 1e-6)

		// Eight $0.00000/kWh base weekend slots in March (13..15) and April (13..17) stay $0.00440 ("2027") and $0.00000 ("non_locked") instead of falling back to 2026
		for _, hour := range []int{13, 14, 15} {
			tMar := time.Date(2027, time.March, 13, hour, 0, 0, 0, ptLocation)
			pMar2027, err := u2027.priceForTime(tMar)
			require.NoError(t, err)
			if assert.True(t, pMar2027.SeparateGenerationCredit, "Mar_Weekend_%d should keep SeparateGenerationCredit", hour) {
				assert.InDelta(t, 0.00440, pMar2027.ExportRateDollars(s2027, nil), 1e-9, "Mar_Weekend_%d 2027 cohort should equal ACC Plus only", hour)
			}

			pMarNonLocked, err := uNonLocked.priceForTime(tMar)
			require.NoError(t, err)
			if assert.True(t, pMarNonLocked.SeparateGenerationCredit, "Mar_Weekend_%d non_locked should keep SeparateGenerationCredit", hour) {
				assert.InDelta(t, 0.0, pMarNonLocked.GenerationCreditDollarsPerKWH, 1e-9, "Mar_Weekend_%d non_locked should stay $0.00000/kWh", hour)
				assert.InDelta(t, 0.0, pMarNonLocked.ExportRateDollars(sNonLocked, nil), 1e-9)
			}
		}
		for _, hour := range []int{13, 14, 15, 16, 17} {
			tApr := time.Date(2027, time.April, 10, hour, 0, 0, 0, ptLocation)
			pApr2027, err := u2027.priceForTime(tApr)
			require.NoError(t, err)
			if assert.True(t, pApr2027.SeparateGenerationCredit, "Apr_Weekend_%d should keep SeparateGenerationCredit", hour) {
				assert.InDelta(t, 0.00440, pApr2027.ExportRateDollars(s2027, nil), 1e-9, "Apr_Weekend_%d 2027 cohort should equal ACC Plus only", hour)
			}

			pAprNonLocked, err := uNonLocked.priceForTime(tApr)
			require.NoError(t, err)
			if assert.True(t, pAprNonLocked.SeparateGenerationCredit, "Apr_Weekend_%d non_locked should keep SeparateGenerationCredit", hour) {
				assert.InDelta(t, 0.0, pAprNonLocked.GenerationCreditDollarsPerKWH, 1e-9, "Apr_Weekend_%d non_locked should stay $0.00000/kWh", hour)
				assert.InDelta(t, 0.0, pAprNonLocked.ExportRateDollars(sNonLocked, nil), 1e-9)
			}
		}

		// NEM 1.0 and NEM 2.0 remain unaffected when ApplicationYear is set
		uNEM2 := &genericTOU{}
		require.NoError(t, uNEM2.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "pg_e",
			UtilityRate:     "pg_e_e_elec",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "nem2",
				ApplicationYear:   "2023",
			},
		}))
		pNEM2, err := uNEM2.priceForTime(time.Date(2027, time.August, 14, 19, 0, 0, 0, ptLocation))
		require.NoError(t, err)
		assert.False(t, pNEM2.SeparateGenerationCredit)
	})
}

func TestPGEHolidays(t *testing.T) {
	t.Run("designated holidays for 2026", func(t *testing.T) {
		holidays := getPGEHolidays(2026)
		assert.Contains(t, holidays, "2026-01-01") // New Year's Day
		assert.Contains(t, holidays, "2026-02-16") // Presidents' Day
		assert.Contains(t, holidays, "2026-05-25") // Memorial Day
		assert.Contains(t, holidays, "2026-07-03") // July 4 (Saturday) shifted to Friday July 3
		assert.Contains(t, holidays, "2026-09-07") // Labor Day
		assert.Contains(t, holidays, "2026-11-11") // Veterans Day
		assert.Contains(t, holidays, "2026-11-26") // Thanksgiving Day
		assert.Contains(t, holidays, "2026-12-25") // Christmas Day
	})

	t.Run("holiday weekend shifts", func(t *testing.T) {
		// In 2027, July 4 is a Sunday. It should shift to Monday, July 5.
		h2027 := getPGEHolidays(2027)
		assert.Contains(t, h2027, "2027-07-05")
		assert.NotContains(t, h2027, "2027-07-04")

		// In 2027, Dec 25 is a Saturday. It should shift to Friday, Dec 24.
		assert.Contains(t, h2027, "2027-12-24")
		assert.NotContains(t, h2027, "2027-12-25")
	})
}

func TestGetPGENBTExportRate(t *testing.T) {
	t.Run("Get rate for regular weekday", func(t *testing.T) {
		target := time.Date(2026, time.July, 15, 17, 0, 0, 0, ptLocation)
		rate := getPGENBTExportRate(target)
		assert.InDelta(t, 0.32547+0.00880, rate, 1e-6)
	})

	t.Run("Get rate for weekend", func(t *testing.T) {
		target := time.Date(2026, time.July, 18, 17, 0, 0, 0, ptLocation)
		rate := getPGENBTExportRate(target)
		assert.InDelta(t, 0.05085+0.00880, rate, 1e-6)
	})

	t.Run("Get rate for holiday on weekday", func(t *testing.T) {
		target := time.Date(2026, time.January, 1, 17, 0, 0, 0, ptLocation)
		rate := getPGENBTExportRate(target)
		assert.InDelta(t, 0.10588+0.00880, rate, 1e-6)
	})

	t.Run("Get rate across 2023-2027 and non_locked cohorts, zero slots, and later-year clamping", func(t *testing.T) {
		aug2027Weekend22 := time.Date(2027, time.August, 15, 22, 0, 0, 0, ptLocation)
		assert.InDelta(t, 0.72502+0.02200, getPGENBTExportRate(aug2027Weekend22, "2023"), 1e-6)
		assert.InDelta(t, 0.72502+0.01760, getPGENBTExportRate(aug2027Weekend22, "2024"), 1e-6)
		assert.InDelta(t, 1.12089+0.01320, getPGENBTExportRate(aug2027Weekend22, "2025"), 1e-6)
		assert.InDelta(t, 1.12089+0.00880, getPGENBTExportRate(aug2027Weekend22), 1e-6)
		assert.InDelta(t, 1.12089+0.00880, getPGENBTExportRate(aug2027Weekend22, "2026"), 1e-6)
		assert.InDelta(t, 0.26412+0.00440, getPGENBTExportRate(aug2027Weekend22, "2027"), 1e-6)
		assert.InDelta(t, 0.26412, getPGENBTExportRate(aug2027Weekend22, "non_locked"), 1e-6)

		aug2027Weekend19 := time.Date(2027, time.August, 14, 19, 0, 0, 0, ptLocation)
		assert.InDelta(t, 1.96658+0.02200, getPGENBTExportRate(aug2027Weekend19, "2023"), 1e-6)
		assert.InDelta(t, 1.35463+0.00880, getPGENBTExportRate(aug2027Weekend19, "2026"), 1e-6)
		assert.InDelta(t, 0.26775+0.00440, getPGENBTExportRate(aug2027Weekend19, "2027"), 1e-6)
		assert.InDelta(t, 0.26775, getPGENBTExportRate(aug2027Weekend19, "non_locked"), 1e-6)

		// Zero-valued NBT27/NBT00 base slots in March and April do not fall back to 2026
		assert.InDelta(t, 0.00440, getPGENBTExportRate(time.Date(2027, time.March, 13, 14, 0, 0, 0, ptLocation), "2027"), 1e-9)
		assert.InDelta(t, 0.0, getPGENBTExportRate(time.Date(2027, time.March, 13, 14, 0, 0, 0, ptLocation), "non_locked"), 1e-9)
		assert.InDelta(t, 0.00440, getPGENBTExportRate(time.Date(2027, time.April, 10, 17, 0, 0, 0, ptLocation), "2027"), 1e-9)
		assert.InDelta(t, 0.0, getPGENBTExportRate(time.Date(2027, time.April, 10, 17, 0, 0, 0, ptLocation), "non_locked"), 1e-9)

		// 2026 dates with applicationYear "2027" and "non_locked" use 2026 NBT26 base table + cohort ACC Plus
		assert.InDelta(t, 0.32547+0.00440, getPGENBTExportRate(time.Date(2026, time.July, 15, 17, 0, 0, 0, ptLocation), "2027"), 1e-6)
		assert.InDelta(t, 0.32547, getPGENBTExportRate(time.Date(2026, time.July, 15, 17, 0, 0, 0, ptLocation), "non_locked"), 1e-6)

		// Later years clamp to 2027 tables while honoring observed holidays in that calendar year
		aug2028Weekend22 := time.Date(2028, time.August, 13, 22, 0, 0, 0, ptLocation)
		assert.InDelta(t, 0.72502+0.02200, getPGENBTExportRate(aug2028Weekend22, "2023"), 1e-6)
		assert.InDelta(t, 1.12089+0.00880, getPGENBTExportRate(aug2028Weekend22, "2026"), 1e-6)
		assert.InDelta(t, 0.26775+0.00440, getPGENBTExportRate(time.Date(2028, time.August, 12, 19, 0, 0, 0, ptLocation), "2027"), 1e-6)
		assert.InDelta(t, 0.24203+0.00440, getPGENBTExportRate(time.Date(2028, time.December, 25, 17, 0, 0, 0, ptLocation), "2027"), 1e-6)
	})
}
