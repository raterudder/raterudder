package utility

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPECPeriods(t *testing.T) {
	ctx := context.Background()

	t.Run("Interconnect TOU Pre-Mar 2027 Seasons", func(t *testing.T) {
		u := &genericTOU{}
		require.NoError(t, u.ApplySettings(ctx, types.Settings{
			UtilityProvider: "pec",
			UtilityRate:     "pec_interconnect_tou",
		}))
		assert.Equal(t, "pec_interconnect_tou", u.Name())

		// Summer Peak (Jun-Sep, 4:00 PM - 8:00 PM, every day incl. Saturday)
		// Delivery $0.022546 + TCOS $0.020688 + Base $0.161843 = $0.205077; Export = $0.161843
		p, err := u.priceForTime(time.Date(2026, time.July, 18, 17, 0, 0, 0, ctLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.205077, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.161843, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Summer Mid-Peak (2:00 PM - 4:00 PM & 8:00 PM - 9:00 PM)
		// $0.043234 + $0.093169 = $0.136403; Export = $0.093169
		p, err = u.priceForTime(time.Date(2026, time.July, 18, 20, 0, 0, 0, ctLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.136403, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Mid-Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.093169, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Summer Off-Peak (12:00 AM - 2:00 PM & 9:00 PM - 12:00 AM)
		// $0.043234 + $0.043481 = $0.086715; Export = $0.043481
		p, err = u.priceForTime(time.Date(2026, time.July, 18, 10, 0, 0, 0, ctLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.086715, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.043481, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Shoulder Mid-Peak (Mar-May, Oct-Nov, 5:00 PM - 9:00 PM)
		// $0.043234 + $0.086442 = $0.129676; Export = $0.086442
		p, err = u.priceForTime(time.Date(2026, time.October, 15, 18, 0, 0, 0, ctLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.129676, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Mid-Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.086442, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Shoulder Morning is Off-Peak (no morning mid-peak in shoulder)
		p, err = u.priceForTime(time.Date(2026, time.October, 15, 7, 0, 0, 0, ctLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.086715, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.043481, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Winter Morning Mid-Peak (Dec-Feb, 5:00 AM - 9:00 AM; also holds in Feb 2027)
		p, err = u.priceForTime(time.Date(2027, time.February, 28, 7, 0, 0, 0, ctLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.129676, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Mid-Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.086442, p.GenerationCreditDollarsPerKWH, 1e-6)
		}
	})

	t.Run("Interconnect TOU Effective Mar 1 2027 Seasons", func(t *testing.T) {
		u := &genericTOU{}
		require.NoError(t, u.ApplySettings(ctx, types.Settings{
			UtilityProvider: "pec",
			UtilityRate:     "pec_interconnect_tou",
		}))

		// March 1, 2027 Shoulder transition:
		// DG Distribution $0.015117 + TCOS $0.020688 = $0.035805
		// Shoulder Off-Peak (8:00 AM - 3:00 PM): $0.035805 + $0.029139 = $0.064944; Export = $0.029139
		p, err := u.priceForTime(time.Date(2027, time.March, 1, 10, 0, 0, 0, ctLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.064944, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.029139, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Shoulder Mid-Peak (12:00 AM - 8:00 AM, 3:00 PM - 5:00 PM, 10:00 PM - 12:00 AM)
		// $0.035805 + $0.040533 = $0.076338; Export = $0.040533
		p, err = u.priceForTime(time.Date(2027, time.March, 1, 3, 0, 0, 0, ctLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.076338, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Mid-Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.040533, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Shoulder Peak (5:00 PM - 10:00 PM)
		// $0.035805 + $0.079678 = $0.115483; Export = $0.079678
		p, err = u.priceForTime(time.Date(2027, time.March, 1, 19, 0, 0, 0, ctLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.115483, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.079678, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Summer Peak (Jun-Sep, 6:00 PM - 10:00 PM)
		// $0.035805 + $0.099774 = $0.135579; Export = $0.099774
		p, err = u.priceForTime(time.Date(2027, time.July, 15, 19, 0, 0, 0, ctLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.135579, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.099774, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Summer Mid-Peak (2:00 PM - 6:00 PM & 10:00 PM - 11:00 PM)
		// $0.035805 + $0.075837 = $0.111642; Export = $0.075837
		p, err = u.priceForTime(time.Date(2027, time.July, 15, 16, 0, 0, 0, ctLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.111642, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Mid-Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.075837, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Summer Off-Peak (12:00 AM - 2:00 PM & 11:00 PM - 12:00 AM)
		// $0.035805 + $0.042888 = $0.078693; Export = $0.042888
		p, err = u.priceForTime(time.Date(2027, time.July, 15, 23, 0, 0, 0, ctLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.078693, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.042888, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Winter Peak (Dec 2027 & Jan 2028, 5:00 AM - 8:00 AM & 5:00 PM - 9:00 PM)
		// $0.035805 + $0.089028 = $0.124833; Export = $0.089028
		p, err = u.priceForTime(time.Date(2027, time.December, 15, 6, 0, 0, 0, ctLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.124833, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.089028, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Winter Off-Peak (10:00 AM - 5:00 PM) in 2028
		// $0.035805 + $0.031686 = $0.067491; Export = $0.031686
		p, err = u.priceForTime(time.Date(2028, time.January, 15, 13, 0, 0, 0, ctLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.067491, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.031686, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Winter Mid-Peak (12:00 AM - 5:00 AM, 8:00 AM - 10:00 AM, 9:00 PM - 12:00 AM) in 2028
		// $0.035805 + $0.064441 = $0.100246; Export = $0.064441
		p, err = u.priceForTime(time.Date(2028, time.January, 15, 9, 0, 0, 0, ctLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.100246, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Mid-Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.064441, p.GenerationCreditDollarsPerKWH, 1e-6)
		}
	})

	t.Run("Interconnect Flat Transitions to TOU Mar 1 2027", func(t *testing.T) {
		u := &genericTOU{}
		require.NoError(t, u.ApplySettings(ctx, types.Settings{
			UtilityProvider: "pec",
			UtilityRate:     "pec_interconnect",
		}))

		// Pre-Mar 2027: Flat $0.043234 + $0.065900 = $0.109134; Sustainable Power Credit = $0.071921
		p, err := u.priceForTime(time.Date(2027, time.February, 28, 18, 0, 0, 0, ctLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.109134, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Flat", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.071921, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Eff. Mar 1, 2027: Automatic transition to Interconnect TOU
		p, err = u.priceForTime(time.Date(2027, time.March, 1, 18, 0, 0, 0, ctLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.115483, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.079678, p.GenerationCreditDollarsPerKWH, 1e-6)
		}
	})

	t.Run("Residential Non-DG TOU and Flat Rates", func(t *testing.T) {
		uTOU := &genericTOU{}
		require.NoError(t, uTOU.ApplySettings(ctx, types.Settings{
			UtilityProvider: "pec",
			UtilityRate:     "pec_residential_tou",
		}))

		// Non-DG TOU Summer Peak eff. Mar 1, 2027:
		// Non-DG Distribution $0.023649 + TCOS $0.020688 + Base $0.099774 = $0.144111; Export = $0.00
		p, err := uTOU.priceForTime(time.Date(2027, time.July, 15, 19, 0, 0, 0, ctLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.144111, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		uFlat := &genericTOU{}
		require.NoError(t, uFlat.ApplySettings(ctx, types.Settings{
			UtilityProvider: "pec",
			UtilityRate:     "pec_residential",
		}))

		// Pre-Mar 2027 Flat: $0.043234 + $0.065900 = $0.109134; Export = $0.00
		p, err = uFlat.priceForTime(time.Date(2027, time.February, 28, 12, 0, 0, 0, ctLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.109134, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Flat", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Eff. Mar 1, 2027 Flat: $0.023649 + $0.020688 + $0.057900 = $0.102237; Export = $0.00
		p, err = uFlat.priceForTime(time.Date(2027, time.March, 1, 12, 0, 0, 0, ctLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.102237, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Flat", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.0, p.GenerationCreditDollarsPerKWH, 1e-6)
		}
	})
}
