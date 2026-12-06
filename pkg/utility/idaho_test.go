package utility

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIdahoUtility(t *testing.T) {
	t.Run("Schedule 1 Standard Plan Rates", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "idaho",
			UtilityRate:     "idaho_std",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "on_site",
			},
		})
		require.NoError(t, err)

		// Summer: Mon, Jun 15, 2026 -> $0.121195 * 1.0235 + $0.005392 = $0.129435
		p, err := u.priceForTime(time.Date(2026, time.June, 15, 12, 0, 0, 0, mtLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.129435, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			// Summer off-peak export credit: $0.033920
			assert.InDelta(t, 0.033920, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Non-Summer (Jan-May 2026 PCA +$0.002191): Thu, Jan 15, 2026 -> $0.099332 * 1.0235 + $0.002191 = $0.103857
		p, err = u.priceForTime(time.Date(2026, time.January, 15, 12, 0, 0, 0, mtLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.103857, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			// Non-summer export credit: $0.029019
			assert.InDelta(t, 0.029019, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Non-Summer (Oct-Dec 2026 PCA +$0.005392): Thu, Oct 15, 2026 -> $0.099332 * 1.0235 + $0.005392 = $0.107058
		p, err = u.priceForTime(time.Date(2026, time.October, 15, 12, 0, 0, 0, mtLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.107058, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.029019, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		periods, err := u.GetPeriods(context.Background())
		require.NoError(t, err)
		assert.Empty(t, periods)
	})

	t.Run("Schedule 6 TOU Rates", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "idaho",
			UtilityRate:     "idaho_tou",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "on_site",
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
		assert.True(t, names["Mid-Peak"])
		assert.True(t, names["Off-Peak"])

		// --- SUMMER PERIODS (June 1 - Sept 30) ---
		summerMon := time.Date(2026, time.June, 15, 0, 0, 0, 0, mtLocation)

		// On-Peak (Mon-Sat 7 PM - 11 PM): 8:00 PM -> $0.299185 * 1.0235 + $0.005392 = $0.311608
		p, err := u.priceForTime(summerMon.Add(20 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.311608, p.DollarsPerKWH, 1e-6)
			// Export credit at 8 PM is On-Peak (3 PM - 11 PM): $0.156836
			assert.InDelta(t, 0.156836, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Mid-Peak (Mon-Sat 3 PM - 7 PM): 4:00 PM -> $0.149594 * 1.0235 + $0.005392 = $0.158501 (> $0.156836 export credit)
		p, err = u.priceForTime(summerMon.Add(16 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.158501, p.DollarsPerKWH, 1e-6)
			// Export credit at 4 PM is On-Peak (3 PM - 11 PM): $0.156836
			assert.InDelta(t, 0.156836, p.GenerationCreditDollarsPerKWH, 1e-6)
			assert.Greater(t, p.DollarsPerKWH, p.GenerationCreditDollarsPerKWH)
		}

		// Off-Peak (Mon-Sat 11 PM - 3 PM): 10:00 AM -> $0.074797 * 1.0235 + $0.005392 = $0.081947
		p, err = u.priceForTime(summerMon.Add(10 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.081947, p.DollarsPerKWH, 1e-6)
			// Export credit at 10 AM is Off-Peak: $0.033920
			assert.InDelta(t, 0.033920, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Sunday: Sun, Jun 14, 2026 at 8:00 PM -> $0.081947 (off-peak)
		p, err = u.priceForTime(time.Date(2026, time.June, 14, 20, 0, 0, 0, mtLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.081947, p.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.033920, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Holiday (July 4th): Sat, Jul 4, 2026 at 8:00 PM -> $0.081947 (off-peak)
		p, err = u.priceForTime(time.Date(2026, time.July, 4, 20, 0, 0, 0, mtLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.081947, p.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.033920, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// --- NON-SUMMER PERIODS (Jan - May 2026 PCA +$0.002192) ---
		winterMon := time.Date(2026, time.January, 19, 0, 0, 0, 0, mtLocation)

		// On-Peak (Mon-Sat 6 AM - 9 AM & 5 PM - 8 PM): 7:00 AM -> $0.138347 * 1.0235 + $0.002192 = $0.143790
		p, err = u.priceForTime(winterMon.Add(7 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.143790, p.DollarsPerKWH, 1e-6)
			// Winter export credit is flat: $0.029019
			assert.InDelta(t, 0.029019, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Off-Peak (other times): 12:00 PM -> $0.092231 * 1.0235 + $0.002192 = $0.096590
		p, err = u.priceForTime(winterMon.Add(12 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.096590, p.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.029019, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// --- NON-SUMMER PERIODS (Oct - Dec 2026 PCA +$0.005392) ---
		octMon := time.Date(2026, time.October, 19, 0, 0, 0, 0, mtLocation)

		// On-Peak: 6:00 PM -> $0.138347 * 1.0235 + $0.005392 = $0.146990
		p, err = u.priceForTime(octMon.Add(18 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.146990, p.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.029019, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		// Off-Peak: 12:00 PM -> $0.092231 * 1.0235 + $0.005392 = $0.099790
		p, err = u.priceForTime(octMon.Add(12 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.099790, p.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.029019, p.GenerationCreditDollarsPerKWH, 1e-6)
		}
	})

	t.Run("Schedule 5 Time-of-Day Plan Rates", func(t *testing.T) {
		info := idahoUtilityInfo()
		var todInfo *types.UtilityRateInfo
		for i := range info.Rates {
			if info.Rates[i].ID == "idaho_tod" {
				todInfo = &info.Rates[i]
				break
			}
		}
		if assert.NotNil(t, todInfo) {
			assert.Equal(t, "Residential Service Time-of-Day (Schedule 5)", todInfo.Name)
			assert.Nil(t, todInfo.Options)
		}

		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "idaho",
			UtilityRate:     "idaho_tod",
		})
		require.NoError(t, err)

		periods, err := u.GetPeriods(context.Background())
		require.NoError(t, err)
		names := make(map[string]bool)
		for _, p := range periods {
			names[p.Name] = true
		}
		assert.True(t, names["On-Peak"])
		assert.True(t, names["Mid-Peak"])
		assert.True(t, names["Off-Peak"])

		// Jan-May 2026 Non-Summer PCA (+$0.002191/kWh): Mon, May 18, 2026
		mayMon := time.Date(2026, time.May, 18, 0, 0, 0, 0, mtLocation)
		// On-Peak (6 AM - 9 AM): 7:00 AM -> $0.138347 * 1.0235 + $0.002191 = $0.143789
		p, err := u.priceForTime(mayMon.Add(7 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.143789, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "On-Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.Zero(t, p.GenerationCreditDollarsPerKWH)
		}
		// Off-Peak: 12:00 PM -> $0.092231 * 1.0235 + $0.002191 = $0.096589
		p, err = u.priceForTime(mayMon.Add(12 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.096589, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.Zero(t, p.GenerationCreditDollarsPerKWH)
		}
		// Memorial Day Holiday (Mon, May 25, 2026 at 7:00 AM) -> Off-Peak $0.096589
		p, err = u.priceForTime(time.Date(2026, time.May, 25, 7, 0, 0, 0, mtLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.096589, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.Zero(t, p.GenerationCreditDollarsPerKWH)
		}

		// June 1, 2026 PCA transition (+$0.005392/kWh): Mon, Jun 15, 2026
		summerMon := time.Date(2026, time.June, 15, 0, 0, 0, 0, mtLocation)
		// Summer On-Peak (7 PM - 11 PM): 8:00 PM -> $0.311608
		p, err = u.priceForTime(summerMon.Add(20 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.311608, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "On-Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.Zero(t, p.GenerationCreditDollarsPerKWH)
		}
		// Summer Mid-Peak (3 PM - 7 PM): 4:00 PM -> $0.158501
		p, err = u.priceForTime(summerMon.Add(16 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.158501, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Mid-Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.Zero(t, p.GenerationCreditDollarsPerKWH)
		}
		// Summer Off-Peak: 10:00 AM -> $0.081947
		p, err = u.priceForTime(summerMon.Add(10 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.081947, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.Zero(t, p.GenerationCreditDollarsPerKWH)
		}

		// Oct-Dec 2026 Non-Summer PCA (+$0.005392/kWh): Mon, Oct 19, 2026
		octMon := time.Date(2026, time.October, 19, 0, 0, 0, 0, mtLocation)
		p, err = u.priceForTime(octMon.Add(18 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.146990, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "On-Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.Zero(t, p.GenerationCreditDollarsPerKWH)
		}
		// Thanksgiving Holiday (Thu, Nov 26, 2026 at 6:00 PM) -> Off-Peak $0.099790
		p, err = u.priceForTime(time.Date(2026, time.November, 26, 18, 0, 0, 0, mtLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.099790, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.Zero(t, p.GenerationCreditDollarsPerKWH)
		}

		// Passing stale NetMeteringScheme option still skips Schedule 6 on_site credits on idaho_tod
		require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "idaho",
			UtilityRate:     "idaho_tod",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "on_site",
			},
		}))
		p, err = u.priceForTime(summerMon.Add(20 * time.Hour))
		if assert.NoError(t, err) {
			assert.True(t, p.SeparateGenerationCredit)
			assert.Zero(t, p.GenerationCreditDollarsPerKWH)
		}
	})

	t.Run("Standard 1:1 Net Metering", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "idaho",
			UtilityRate:     "idaho_std",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "net",
			},
		})
		require.NoError(t, err)

		p, err := u.priceForTime(time.Date(2026, time.June, 15, 12, 0, 0, 0, mtLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.129435, p.DollarsPerKWH, 1e-6)
			// 1:1 net metering should not append separate credits to genericTOU
			assert.False(t, p.SeparateGenerationCredit)
		}
	})

	t.Run("2027 Forward Continuity", func(t *testing.T) {
		u := &genericTOU{}
		require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "idaho",
			UtilityRate:     "idaho_std",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "on_site",
			},
		}))

		// Feb 2027 carries +$0.005392/kWh PCA: $0.099332 * 1.0235 + $0.005392 = $0.107058
		p, err := u.priceForTime(time.Date(2027, time.February, 10, 12, 0, 0, 0, mtLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.107058, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.029019, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "idaho",
			UtilityRate:     "idaho_tou",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "on_site",
			},
		}))
		// Summer 2027 On-Peak: Mon, Jun 14, 2027 at 8:00 PM MT -> $0.311608 import / $0.156836 export
		p, err = u.priceForTime(time.Date(2027, time.June, 14, 20, 0, 0, 0, mtLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.311608, p.DollarsPerKWH, 1e-6)
			assert.True(t, p.SeparateGenerationCredit)
			assert.InDelta(t, 0.156836, p.GenerationCreditDollarsPerKWH, 1e-6)
		}
		// Sunday July 4, 2027 shifts to Monday July 5, 2027 -> Off-Peak ($0.081947 import / $0.033920 export)
		p, err = u.priceForTime(time.Date(2027, time.July, 5, 20, 0, 0, 0, mtLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.081947, p.DollarsPerKWH, 1e-6)
			assert.InDelta(t, 0.033920, p.GenerationCreditDollarsPerKWH, 1e-6)
		}

		require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "idaho",
			UtilityRate:     "idaho_tod",
		}))
		// Feb 2027 On-Peak (Mon, Feb 15, 2027 at 7:00 AM MT) carries +$0.005392/kWh PCA -> $0.146990 import / $0.00 export
		p, err = u.priceForTime(time.Date(2027, time.February, 15, 7, 0, 0, 0, mtLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.146990, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "On-Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.Zero(t, p.GenerationCreditDollarsPerKWH)
		}
		// Sunday July 4, 2027 shifts to Monday July 5, 2027 -> Off-Peak ($0.081947 import / $0.00 export)
		p, err = u.priceForTime(time.Date(2027, time.July, 5, 20, 0, 0, 0, mtLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.081947, p.DollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", p.PeriodName)
			assert.True(t, p.SeparateGenerationCredit)
			assert.Zero(t, p.GenerationCreditDollarsPerKWH)
		}
	})
}
