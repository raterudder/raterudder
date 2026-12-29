package utility

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFlowPowerUtility(t *testing.T) {
	t.Run("Happy Hour Plus - CitiPower Single Rate and Half-Hour Boundaries", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "flowpower",
			UtilityRate:     "flowpower_happy_hour_plus",
			UtilityRateOptions: types.UtilityRateOptions{
				Location:  "citipower",
				RateClass: "single_rate",
			},
		})
		require.NoError(t, err)

		// 17:00 - 17:30: outside Happy Hour export window -> $0.3619 import, $0.0000 export
		p, err := u.priceForTime(time.Date(2026, time.December, 15, 17, 0, 0, 0, melLocation))
		if assert.NoError(t, err) {
			assert.Equal(t, time.Date(2026, time.December, 15, 17, 0, 0, 0, melLocation), p.TSStart)
			assert.Equal(t, time.Date(2026, time.December, 15, 17, 30, 0, 0, melLocation), p.TSEnd)
			assert.InDelta(t, 0.3619, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0000, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// 17:30 - 18:00: inside Happy Hour export window -> $0.3619 import, $0.3500 export
		p, err = u.priceForTime(time.Date(2026, time.December, 15, 17, 30, 0, 0, melLocation))
		if assert.NoError(t, err) {
			assert.Equal(t, time.Date(2026, time.December, 15, 17, 30, 0, 0, melLocation), p.TSStart)
			assert.Equal(t, time.Date(2026, time.December, 15, 18, 0, 0, 0, melLocation), p.TSEnd)
			assert.InDelta(t, 0.3619, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.3500, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// 19:00 - 20:00: mid Happy Hour -> $0.3619 import, $0.3500 export
		p, err = u.priceForTime(time.Date(2026, time.December, 15, 19, 0, 0, 0, melLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.3619, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.3500, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// 21:00 - 21:30: final half-hour of Happy Hour -> $0.3619 import, $0.3500 export
		p, err = u.priceForTime(time.Date(2026, time.December, 15, 21, 15, 0, 0, melLocation))
		if assert.NoError(t, err) {
			assert.Equal(t, time.Date(2026, time.December, 15, 21, 0, 0, 0, melLocation), p.TSStart)
			assert.Equal(t, time.Date(2026, time.December, 15, 21, 30, 0, 0, melLocation), p.TSEnd)
			assert.InDelta(t, 0.3619, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.3500, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// 21:30 - 22:00: after Happy Hour -> $0.3619 import, $0.0000 export
		p, err = u.priceForTime(time.Date(2026, time.December, 15, 21, 30, 0, 0, melLocation))
		if assert.NoError(t, err) {
			assert.Equal(t, time.Date(2026, time.December, 15, 21, 30, 0, 0, melLocation), p.TSStart)
			assert.Equal(t, time.Date(2026, time.December, 15, 22, 0, 0, 0, melLocation), p.TSEnd)
			assert.InDelta(t, 0.3619, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0000, p.GenerationCreditDollarsPerKWH, 1e-6)
		}
	})

	t.Run("Happy Hour Plus - All VIC Distributors Single Rate and TOU", func(t *testing.T) {
		peakTS := time.Date(2027, time.March, 10, 18, 0, 0, 0, melLocation)
		offPeakTS := time.Date(2027, time.March, 10, 12, 0, 0, 0, melLocation)

		checkDistributor := func(t *testing.T, loc, rateClass string, wantImportDollarsPerKWH float64) {
			t.Helper()
			u := &genericTOU{}
			err := u.ApplySettings(context.Background(), types.Settings{
				UtilityProvider: "flowpower",
				UtilityRate:     "flowpower_happy_hour_plus",
				UtilityRateOptions: types.UtilityRateOptions{
					Location:  loc,
					RateClass: rateClass,
				},
			})
			require.NoError(t, err)

			p, err := u.priceForTime(peakTS)
			if assert.NoError(t, err) {
				assert.InDelta(t, wantImportDollarsPerKWH, p.DollarsPerKWH, 1e-6)
				assert.True(t, p.SeparateGenerationCredit)
				assert.InDelta(t, 0.3500, p.GenerationCreditDollarsPerKWH, 1e-6)
			}

			p, err = u.priceForTime(offPeakTS)
			if assert.NoError(t, err) {
				assert.InDelta(t, wantImportDollarsPerKWH, p.DollarsPerKWH, 1e-6)
				assert.True(t, p.SeparateGenerationCredit)
				assert.InDelta(t, 0.0000, p.GenerationCreditDollarsPerKWH, 1e-6)
			}
		}

		checkDistributor(t, "ausnet", "single_rate", 0.4336)
		checkDistributor(t, "ausnet", "tou", 0.3954)
		checkDistributor(t, "citipower", "single_rate", 0.3619)
		checkDistributor(t, "citipower", "tou", 0.3487)
		checkDistributor(t, "jemena", "single_rate", 0.3922)
		checkDistributor(t, "jemena", "tou", 0.3639)
		checkDistributor(t, "powercor", "single_rate", 0.3958)
		checkDistributor(t, "powercor", "tou", 0.3779)
		checkDistributor(t, "united_energy", "single_rate", 0.3804)
		checkDistributor(t, "united_energy", "tou", 0.3649)
	})

	t.Run("4Free - Free Import Window and Happy Hour Export", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "flowpower",
			UtilityRate:     "flowpower_4free",
			UtilityRateOptions: types.UtilityRateOptions{
				Location:  "powercor",
				RateClass: "tou",
			},
		})
		require.NoError(t, err)

		// 10:00 AM: before 4Free window -> $0.3779 import, $0.0000 export
		p, err := u.priceForTime(time.Date(2027, time.January, 15, 10, 0, 0, 0, melLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.3779, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0000, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// 11:00 AM - 3:00 PM: 4Free window -> $0.0000 import, $0.0000 export
		p, err = u.priceForTime(time.Date(2027, time.January, 15, 11, 0, 0, 0, melLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.0000, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0000, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// 3:00 PM: after 4Free window -> $0.3779 import, $0.0000 export
		p, err = u.priceForTime(time.Date(2027, time.January, 15, 15, 0, 0, 0, melLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.3779, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0000, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// 6:00 PM: inside Happy Hour export window -> $0.3779 import, $0.1700 export
		p, err = u.priceForTime(time.Date(2027, time.January, 15, 18, 0, 0, 0, melLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.3779, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.1700, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// 9:30 PM: after Happy Hour export window -> $0.3779 import, $0.0000 export
		p, err = u.priceForTime(time.Date(2027, time.January, 15, 21, 30, 0, 0, melLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.3779, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0000, p.GenerationCreditDollarsPerKWH, 1e-6)
		}
	})

	t.Run("Flow Home - All VIC Distributors Single Rate and TOU", func(t *testing.T) {
		ts := time.Date(2027, time.May, 20, 18, 0, 0, 0, melLocation)

		checkHome := func(t *testing.T, loc, rateClass string, wantImportDollarsPerKWH float64) {
			t.Helper()
			u := &genericTOU{}
			err := u.ApplySettings(context.Background(), types.Settings{
				UtilityProvider: "flowpower",
				UtilityRate:     "flowpower_home",
				UtilityRateOptions: types.UtilityRateOptions{
					Location:  loc,
					RateClass: rateClass,
				},
			})
			require.NoError(t, err)

			p, err := u.priceForTime(ts)
			if assert.NoError(t, err) {
				assert.InDelta(t, wantImportDollarsPerKWH, p.DollarsPerKWH, 1e-6)
				assert.True(t, p.SeparateGenerationCredit)
				assert.InDelta(t, 0.0200, p.GenerationCreditDollarsPerKWH, 1e-6)
			}
		}

		checkHome(t, "ausnet", "single_rate", 0.3355)
		checkHome(t, "ausnet", "tou", 0.2974)
		checkHome(t, "citipower", "single_rate", 0.2674)
		checkHome(t, "citipower", "tou", 0.2542)
		checkHome(t, "jemena", "single_rate", 0.2959)
		checkHome(t, "jemena", "tou", 0.2675)
		checkHome(t, "powercor", "single_rate", 0.2979)
		checkHome(t, "powercor", "tou", 0.2800)
		checkHome(t, "united_energy", "single_rate", 0.2846)
		checkHome(t, "united_energy", "tou", 0.2691)
	})

	t.Run("Defaults and Invalid Options", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "flowpower",
			UtilityRate:     "flowpower_happy_hour_plus",
		})
		require.NoError(t, err)

		// Default location is citipower and default rateClass is single_rate ($0.3619/kWh)
		p, err := u.priceForTime(time.Date(2028, time.June, 15, 18, 0, 0, 0, melLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.3619, p.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.3500, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		err = u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "flowpower",
			UtilityRate:     "flowpower_happy_hour_plus",
			UtilityRateOptions: types.UtilityRateOptions{
				Location: "ausgrid",
			},
		})
		assert.ErrorContains(t, err, "not supported")

		err = u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "flowpower",
			UtilityRate:     "flowpower_happy_hour_plus",
			UtilityRateOptions: types.UtilityRateOptions{
				Location:  "citipower",
				RateClass: "invalid",
			},
		})
		assert.ErrorContains(t, err, "unsupported Flow Power rate class")
	})
}
