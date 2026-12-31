package utility

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNationalGridMA(t *testing.T) {
	u := &genericTOU{}

	t.Run("MECO Rate R-1 Fixed Standard Net Metering", func(t *testing.T) {
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "national_grid_ma",
			UtilityRate:     "national_grid_ma_r1",
			UtilityRateOptions: types.UtilityRateOptions{
				Location:          "mass_electric",
				GenerationRate:    "fixed",
				NetMeteringScheme: "standard",
			},
		})
		require.NoError(t, err)

		// Jan 2026: $0.24405 delivery + $0.15484 supply = $0.39889 import; $0.33419 creditable base
		pJan2026, err := u.priceForTime(time.Date(2026, time.January, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.33419, pJan2026.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06470, pJan2026.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0, pJan2026.GenerationAdjustmentDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.39889, pJan2026.DollarsPerKWH+pJan2026.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.33419, pJan2026.DollarsPerKWH+pJan2026.GenerationAdjustmentDollarsPerKWH, 1e-6)
		}

		// Feb-Jul 2026: $0.24405 + $0.15372 = $0.39777 import; $0.33307 creditable base
		pMay2026, err := u.priceForTime(time.Date(2026, time.May, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.33307, pMay2026.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06470, pMay2026.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.39777, pMay2026.DollarsPerKWH+pMay2026.GridUseDollarsPerKWH, 1e-6)
		}

		// Aug 2026-Jan 2027: $0.24405 + $0.17185 = $0.41590 import; $0.35120 creditable base
		pDec2026, err := u.priceForTime(time.Date(2026, time.December, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.35120, pDec2026.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06470, pDec2026.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0, pDec2026.GenerationAdjustmentDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.41590, pDec2026.DollarsPerKWH+pDec2026.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.35120, pDec2026.DollarsPerKWH+pDec2026.GenerationAdjustmentDollarsPerKWH, 1e-6)
		}

		pJan2027, err := u.priceForTime(time.Date(2027, time.January, 31, 23, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.35120, pJan2027.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06470, pJan2027.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.41590, pJan2027.DollarsPerKWH+pJan2027.GridUseDollarsPerKWH, 1e-6)
		}

		// Feb-Dec 2027 (incl. Aug-Dec carry-forward): $0.24405 + $0.16077 = $0.40482 import; $0.34012 creditable base
		pFeb2027, err := u.priceForTime(time.Date(2027, time.February, 1, 0, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.34012, pFeb2027.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06470, pFeb2027.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.40482, pFeb2027.DollarsPerKWH+pFeb2027.GridUseDollarsPerKWH, 1e-6)
		}

		pOct2027, err := u.priceForTime(time.Date(2027, time.October, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.34012, pOct2027.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06470, pOct2027.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.40482, pOct2027.DollarsPerKWH+pOct2027.GridUseDollarsPerKWH, 1e-6)
		}
	})

	t.Run("Nantucket Rate R-1 Adds Cable Facilities Surcharge", func(t *testing.T) {
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "national_grid_ma",
			UtilityRate:     "national_grid_ma_r1",
			UtilityRateOptions: types.UtilityRateOptions{
				Location:          "nantucket",
				GenerationRate:    "fixed",
				NetMeteringScheme: "standard",
			},
		})
		require.NoError(t, err)

		// Aug 2026-Jan 2027: $0.24754 delivery + $0.17185 supply = $0.41939 import; $0.35469 creditable base
		pDec2026, err := u.priceForTime(time.Date(2026, time.December, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.35469, pDec2026.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06470, pDec2026.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.41939, pDec2026.DollarsPerKWH+pDec2026.GridUseDollarsPerKWH, 1e-6)
		}

		// Feb-Dec 2027: $0.24754 + $0.16077 = $0.40831 import; $0.34361 creditable base
		pMar2027, err := u.priceForTime(time.Date(2027, time.March, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.34361, pMar2027.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06470, pMar2027.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.40831, pMar2027.DollarsPerKWH+pMar2027.GridUseDollarsPerKWH, 1e-6)
		}
	})

	t.Run("Rate R-1 Heat Pump Seasonal Transitions MECO and Nantucket", func(t *testing.T) {
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "national_grid_ma",
			UtilityRate:     "national_grid_ma_r1_heat_pump",
			UtilityRateOptions: types.UtilityRateOptions{
				Location:          "mass_electric",
				GenerationRate:    "fixed",
				NetMeteringScheme: "standard",
			},
		})
		require.NoError(t, err)

		// Apr 30, 2027 (last hour of winter): $0.15117 + $0.16077 = $0.31194 import; $0.24724 creditable base
		pApr30, err := u.priceForTime(time.Date(2027, time.April, 30, 23, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.24724, pApr30.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06470, pApr30.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.31194, pApr30.DollarsPerKWH+pApr30.GridUseDollarsPerKWH, 1e-6)
		}

		// May 1, 2027 (first hour of summer): standard R-1 delivery $0.24405 + $0.16077 = $0.40482 import
		pMay1, err := u.priceForTime(time.Date(2027, time.May, 1, 0, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.34012, pMay1.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06470, pMay1.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.40482, pMay1.DollarsPerKWH+pMay1.GridUseDollarsPerKWH, 1e-6)
		}

		// Oct 31, 2026 (last hour of summer): $0.24405 + $0.17185 = $0.41590 import
		pOct31, err := u.priceForTime(time.Date(2026, time.October, 31, 23, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.35120, pOct31.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.41590, pOct31.DollarsPerKWH+pOct31.GridUseDollarsPerKWH, 1e-6)
		}

		// Nov 1, 2026 (first hour of winter): $0.15117 + $0.17185 = $0.32302 import; $0.25832 creditable base
		pNov1, err := u.priceForTime(time.Date(2026, time.November, 1, 0, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.25832, pNov1.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06470, pNov1.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.32302, pNov1.DollarsPerKWH+pNov1.GridUseDollarsPerKWH, 1e-6)
		}

		// Nantucket Heat Pump winter: $0.15466 + $0.17185 = $0.32651 import; $0.26181 creditable base
		err = u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "national_grid_ma",
			UtilityRate:     "national_grid_ma_r1_heat_pump",
			UtilityRateOptions: types.UtilityRateOptions{
				Location:          "nantucket",
				GenerationRate:    "fixed",
				NetMeteringScheme: "standard",
			},
		})
		require.NoError(t, err)

		pNantucketNov, err := u.priceForTime(time.Date(2026, time.November, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.26181, pNantucketNov.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06470, pNantucketNov.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.32651, pNantucketNov.DollarsPerKWH+pNantucketNov.GridUseDollarsPerKWH, 1e-6)
		}

		// Nantucket Heat Pump summer: $0.24754 + $0.16077 = $0.40831 import
		pNantucketJul, err := u.priceForTime(time.Date(2027, time.July, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.34361, pNantucketJul.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.40831, pNantucketJul.DollarsPerKWH+pNantucketJul.GridUseDollarsPerKWH, 1e-6)
		}
	})

	t.Run("Monthly Variable Supply 2026 and 2027 with Aug 2027 Carry-Forward", func(t *testing.T) {
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "national_grid_ma",
			UtilityRate:     "national_grid_ma_r1",
			UtilityRateOptions: types.UtilityRateOptions{
				Location:          "mass_electric",
				GenerationRate:    "monthly",
				NetMeteringScheme: "standard",
			},
		})
		require.NoError(t, err)

		// 2026 monthly supply samples
		// Jan 2026: $0.24405 + $0.18496 = $0.42901
		pJan2026, err := u.priceForTime(time.Date(2026, time.January, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.42901, pJan2026.DollarsPerKWH+pJan2026.GridUseDollarsPerKWH, 1e-6)
		}
		// May 2026: $0.24405 + $0.14246 = $0.38651
		pMay2026, err := u.priceForTime(time.Date(2026, time.May, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.38651, pMay2026.DollarsPerKWH+pMay2026.GridUseDollarsPerKWH, 1e-6)
		}
		// Dec 2026: $0.24405 + $0.18477 = $0.42882
		pDec2026, err := u.priceForTime(time.Date(2026, time.December, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.42882, pDec2026.DollarsPerKWH+pDec2026.GridUseDollarsPerKWH, 1e-6)
		}

		// 2027 monthly supply samples
		// Jan 2027: $0.24405 + $0.20086 = $0.44491
		pJan2027, err := u.priceForTime(time.Date(2027, time.January, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.44491, pJan2027.DollarsPerKWH+pJan2027.GridUseDollarsPerKWH, 1e-6)
		}
		// Feb 2027: $0.24405 + $0.21535 = $0.45940
		pFeb2027, err := u.priceForTime(time.Date(2027, time.February, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.45940, pFeb2027.DollarsPerKWH+pFeb2027.GridUseDollarsPerKWH, 1e-6)
		}
		// May 2027: $0.24405 + $0.13249 = $0.37654
		pMay2027, err := u.priceForTime(time.Date(2027, time.May, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.37654, pMay2027.DollarsPerKWH+pMay2027.GridUseDollarsPerKWH, 1e-6)
		}
		// Jul 2027: $0.24405 + $0.16312 = $0.40717
		pJul2027, err := u.priceForTime(time.Date(2027, time.July, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.40717, pJul2027.DollarsPerKWH+pJul2027.GridUseDollarsPerKWH, 1e-6)
		}
		// Aug 2027 carry-forward ($0.16077): $0.24405 + $0.16077 = $0.40482
		pAug2027, err := u.priceForTime(time.Date(2027, time.August, 1, 0, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.34012, pAug2027.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06470, pAug2027.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.40482, pAug2027.DollarsPerKWH+pAug2027.GridUseDollarsPerKWH, 1e-6)
		}
		// Dec 2027 carry-forward ($0.16077): $0.24405 + $0.16077 = $0.40482
		pDec2027, err := u.priceForTime(time.Date(2027, time.December, 31, 23, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.40482, pDec2027.DollarsPerKWH+pDec2027.GridUseDollarsPerKWH, 1e-6)
		}
	})

	t.Run("Market Net Metering 60 Percent Credit", func(t *testing.T) {
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "national_grid_ma",
			UtilityRate:     "national_grid_ma_r1",
			UtilityRateOptions: types.UtilityRateOptions{
				Location:          "mass_electric",
				GenerationRate:    "fixed",
				NetMeteringScheme: "market_60",
			},
		})
		require.NoError(t, err)

		// Aug 2026-Jan 2027: import $0.41590, creditable base $0.35120, 60% export credit $0.21072 (adj -$0.14048)
		pDec2026, err := u.priceForTime(time.Date(2026, time.December, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.35120, pDec2026.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06470, pDec2026.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, -0.14048, pDec2026.GenerationAdjustmentDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.41590, pDec2026.DollarsPerKWH+pDec2026.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.21072, pDec2026.DollarsPerKWH+pDec2026.GenerationAdjustmentDollarsPerKWH, 1e-6)
		}

		// Feb 2027: import $0.40482, creditable base $0.34012, 60% export credit $0.20407 (adj -$0.13605)
		pFeb2027, err := u.priceForTime(time.Date(2027, time.February, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.34012, pFeb2027.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06470, pFeb2027.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, -0.13605, pFeb2027.GenerationAdjustmentDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.40482, pFeb2027.DollarsPerKWH+pFeb2027.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.20407, pFeb2027.DollarsPerKWH+pFeb2027.GenerationAdjustmentDollarsPerKWH, 1e-6)
		}
	})

	t.Run("Option Normalization Defaults Safely", func(t *testing.T) {
		// Unknown / empty options default to mass_electric, fixed, standard
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "national_grid_ma",
			UtilityRate:     "national_grid_ma_r1",
			UtilityRateOptions: types.UtilityRateOptions{
				Location:          "  UNKNOWN  ",
				GenerationRate:    "",
				NetMeteringScheme: "invalid",
			},
		})
		require.NoError(t, err)

		pDefault, err := u.priceForTime(time.Date(2026, time.December, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.35120, pDefault.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06470, pDefault.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.0, pDefault.GenerationAdjustmentDollarsPerKWH, 1e-6)
		}

		// Mixed-case with whitespace normalizes to nantucket, monthly, market_60
		err = u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "national_grid_ma",
			UtilityRate:     "national_grid_ma_r1",
			UtilityRateOptions: types.UtilityRateOptions{
				Location:          " NaNtUcKeT ",
				GenerationRate:    " MONTHLY ",
				NetMeteringScheme: " MARKET_60 ",
			},
		})
		require.NoError(t, err)

		// Dec 2026 Nantucket Monthly: $0.24754 + $0.18477 = $0.43231 import; $0.36761 creditable base; 60% = $0.22057 (adj -$0.14704)
		pNorm, err := u.priceForTime(time.Date(2026, time.December, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.36761, pNorm.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.06470, pNorm.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, -0.14704, pNorm.GenerationAdjustmentDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.43231, pNorm.DollarsPerKWH+pNorm.GridUseDollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.22057, pNorm.DollarsPerKWH+pNorm.GenerationAdjustmentDollarsPerKWH, 1e-6)
		}
	})
}
