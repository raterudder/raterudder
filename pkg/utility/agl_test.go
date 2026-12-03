package utility

import (
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAGLPeriods(t *testing.T) {
	checkPrice := func(t *testing.T, u *genericTOU, ts time.Time, wantImport, wantExport float64) {
		t.Helper()
		p, err := u.priceForTime(ts)
		require.NoError(t, err)
		assert.InDelta(t, wantImport, p.DollarsPerKWH, 0.0001, "import at %s", ts)
		assert.InDelta(t, wantExport, p.GenerationCreditDollarsPerKWH, 0.0001, "export at %s", ts)
	}

	buildAGL := func(t *testing.T, rate, location string) *genericTOU {
		t.Helper()
		u := &genericTOU{}
		err := u.ApplySettings(t.Context(), types.Settings{
			UtilityProvider: "agl",
			UtilityRate:     rate,
			UtilityRateOptions: types.UtilityRateOptions{
				Location: location,
			},
		})
		require.NoError(t, err)
		return u
	}

	t.Run("Night Saver EV Single Rate Energex Default", func(t *testing.T) {
		u := buildAGL(t, "agl_night_saver_ev_single", "")
		// 00:00-06:00 EV Off-Peak = $0.0800, 06:00-24:00 General = $0.2657, FiT = $0.0300
		checkPrice(t, u, time.Date(2026, time.November, 25, 0, 0, 0, 0, bneLocation), 0.0800, 0.0300)
		checkPrice(t, u, time.Date(2026, time.November, 25, 5, 30, 0, 0, bneLocation), 0.0800, 0.0300)
		checkPrice(t, u, time.Date(2026, time.November, 25, 6, 0, 0, 0, bneLocation), 0.2657, 0.0300)
		checkPrice(t, u, time.Date(2026, time.November, 25, 18, 0, 0, 0, bneLocation), 0.2657, 0.0300)
		checkPrice(t, u, time.Date(2027, time.July, 15, 3, 0, 0, 0, bneLocation), 0.0800, 0.0300)
	})

	t.Run("Night Saver EV TOU Energex", func(t *testing.T) {
		u := buildAGL(t, "agl_night_saver_ev_tou", "energex")
		// 00:00-06:00 EV Off-Peak ($0.0800), 06:00-11:00 Shoulder ($0.2402),
		// 11:00-16:00 Off-Peak ($0.0663), 16:00-21:00 Peak ($0.4539), 21:00-24:00 Shoulder ($0.2402)
		checkPrice(t, u, time.Date(2026, time.November, 25, 2, 0, 0, 0, bneLocation), 0.0800, 0.0300)
		checkPrice(t, u, time.Date(2026, time.November, 25, 8, 0, 0, 0, bneLocation), 0.2402, 0.0300)
		checkPrice(t, u, time.Date(2026, time.November, 25, 13, 0, 0, 0, bneLocation), 0.0663, 0.0300)
		checkPrice(t, u, time.Date(2026, time.November, 25, 18, 0, 0, 0, bneLocation), 0.4539, 0.0300)
		checkPrice(t, u, time.Date(2026, time.November, 25, 22, 0, 0, 0, bneLocation), 0.2402, 0.0300)
	})

	t.Run("Night Saver EV TOU Ausgrid Seasonal Peak", func(t *testing.T) {
		u := buildAGL(t, "agl_night_saver_ev_tou", "ausgrid")
		// Summer peak season (Nov-Mar): 15:00-21:00 Peak ($0.5418), 00:00-06:00 EV ($0.0800), other Off-Peak ($0.2163)
		checkPrice(t, u, time.Date(2026, time.December, 10, 3, 0, 0, 0, sydLocation), 0.0800, 0.0300)
		checkPrice(t, u, time.Date(2026, time.December, 10, 12, 0, 0, 0, sydLocation), 0.2163, 0.0300)
		checkPrice(t, u, time.Date(2026, time.December, 10, 17, 0, 0, 0, sydLocation), 0.5418, 0.0300)
		// Winter peak season (Jun-Aug)
		checkPrice(t, u, time.Date(2026, time.July, 10, 18, 0, 0, 0, sydLocation), 0.5418, 0.0300)
		// Off-peak shoulder seasons (Apr-May, Sep-Oct): no 15:00-21:00 peak
		checkPrice(t, u, time.Date(2026, time.October, 15, 18, 0, 0, 0, sydLocation), 0.2163, 0.0300)
		checkPrice(t, u, time.Date(2026, time.October, 15, 4, 0, 0, 0, sydLocation), 0.0800, 0.0300)
	})

	t.Run("Night Saver EV TOU Endeavour Weekday Weekend And Season", func(t *testing.T) {
		u := buildAGL(t, "agl_night_saver_ev_tou", "endeavour")
		// High season (Nov-Mar) weekday: 2026-11-25 is Wednesday
		checkPrice(t, u, time.Date(2026, time.November, 25, 2, 0, 0, 0, sydLocation), 0.0800, 0.0300)
		checkPrice(t, u, time.Date(2026, time.November, 25, 11, 0, 0, 0, sydLocation), 0.1111, 0.0300)
		checkPrice(t, u, time.Date(2026, time.November, 25, 17, 0, 0, 0, sydLocation), 0.4191, 0.0300)
		// Weekend (2026-11-28 is Saturday): no 16:00-20:00 peak
		checkPrice(t, u, time.Date(2026, time.November, 28, 17, 0, 0, 0, sydLocation), 0.3212, 0.0300)
		// Low season (Apr-Oct) weekday: 2026-07-15 is Wednesday
		checkPrice(t, u, time.Date(2026, time.July, 15, 17, 0, 0, 0, sydLocation), 0.4242, 0.0300)
	})

	t.Run("Night Saver EV TOU Essential CitiPower SAPN", func(t *testing.T) {
		uEss := buildAGL(t, "agl_night_saver_ev_tou", "essential")
		// 2026-11-25 Wednesday: 00:00-06:00 EV ($0.0800), 07:00-10:00 & 15:00-22:00 Peak ($0.3959) daily, other Off-Peak ($0.2269)
		checkPrice(t, uEss, time.Date(2026, time.November, 25, 2, 0, 0, 0, sydLocation), 0.0800, 0.0300)
		checkPrice(t, uEss, time.Date(2026, time.November, 25, 6, 30, 0, 0, sydLocation), 0.2269, 0.0300)
		checkPrice(t, uEss, time.Date(2026, time.November, 25, 8, 0, 0, 0, sydLocation), 0.3959, 0.0300)
		checkPrice(t, uEss, time.Date(2026, time.November, 25, 12, 0, 0, 0, sydLocation), 0.2269, 0.0300)
		checkPrice(t, uEss, time.Date(2026, time.November, 25, 18, 0, 0, 0, sydLocation), 0.3959, 0.0300)
		checkPrice(t, uEss, time.Date(2026, time.November, 25, 23, 0, 0, 0, sydLocation), 0.2269, 0.0300)
		// Saturday 2026-11-28: Peak applies all days
		checkPrice(t, uEss, time.Date(2026, time.November, 28, 8, 0, 0, 0, sydLocation), 0.3959, 0.0300)
		checkPrice(t, uEss, time.Date(2026, time.November, 28, 18, 0, 0, 0, sydLocation), 0.3959, 0.0300)

		uCiti := buildAGL(t, "agl_night_saver_ev_tou", "citipower")
		checkPrice(t, uCiti, time.Date(2026, time.November, 25, 3, 0, 0, 0, melLocation), 0.0800, 0.0050)
		checkPrice(t, uCiti, time.Date(2026, time.November, 25, 12, 0, 0, 0, melLocation), 0.1824, 0.0050)
		checkPrice(t, uCiti, time.Date(2026, time.November, 25, 18, 0, 0, 0, melLocation), 0.3058, 0.0050)

		uSA := buildAGL(t, "agl_night_saver_ev_tou", "sapn")
		checkPrice(t, uSA, time.Date(2026, time.November, 25, 3, 0, 0, 0, adlLocation), 0.0800, 0.0100)
		checkPrice(t, uSA, time.Date(2026, time.November, 25, 8, 0, 0, 0, adlLocation), 0.5341, 0.0100)
		checkPrice(t, uSA, time.Date(2026, time.November, 25, 13, 0, 0, 0, adlLocation), 0.1618, 0.0100)
		checkPrice(t, uSA, time.Date(2026, time.November, 25, 20, 0, 0, 0, adlLocation), 0.5341, 0.0100)
	})

	t.Run("Three for Free Across Regions", func(t *testing.T) {
		uQld := buildAGL(t, "agl_three_for_free", "energex")
		checkPrice(t, uQld, time.Date(2026, time.November, 25, 12, 0, 0, 0, bneLocation), 0.0000, 0.0000)
		checkPrice(t, uQld, time.Date(2026, time.November, 25, 15, 0, 0, 0, bneLocation), 0.0810, 0.0000)
		checkPrice(t, uQld, time.Date(2026, time.November, 25, 16, 0, 0, 0, bneLocation), 0.4890, 0.0000)
		checkPrice(t, uQld, time.Date(2026, time.November, 25, 18, 0, 0, 0, bneLocation), 0.4890, 0.1500)
		checkPrice(t, uQld, time.Date(2026, time.November, 25, 22, 0, 0, 0, bneLocation), 0.2641, 0.0000)

		uSA := buildAGL(t, "agl_three_for_free", "sapn")
		// SA free window is 12:00-15:00
		checkPrice(t, uSA, time.Date(2026, time.November, 25, 11, 0, 0, 0, adlLocation), 0.1966, 0.0000)
		checkPrice(t, uSA, time.Date(2026, time.November, 25, 13, 0, 0, 0, adlLocation), 0.0000, 0.0000)
		checkPrice(t, uSA, time.Date(2026, time.November, 25, 15, 0, 0, 0, adlLocation), 0.1966, 0.0000)
		checkPrice(t, uSA, time.Date(2026, time.November, 25, 18, 0, 0, 0, adlLocation), 0.5884, 0.1500)
		checkPrice(t, uSA, time.Date(2026, time.November, 25, 3, 0, 0, 0, adlLocation), 0.3517, 0.0000)

		uVic := buildAGL(t, "agl_three_for_free", "ausnet")
		checkPrice(t, uVic, time.Date(2026, time.November, 25, 12, 0, 0, 0, melLocation), 0.0000, 0.0000)
		checkPrice(t, uVic, time.Date(2026, time.November, 25, 15, 0, 0, 0, melLocation), 0.1976, 0.0000)
		checkPrice(t, uVic, time.Date(2026, time.November, 25, 19, 0, 0, 0, melLocation), 0.4982, 0.1500)
		checkPrice(t, uVic, time.Date(2026, time.November, 25, 8, 0, 0, 0, melLocation), 0.2477, 0.0000)
	})

	t.Run("Battery Rewards Single And TOU", func(t *testing.T) {
		uSingle := buildAGL(t, "agl_battery_rewards_single", "energex")
		checkPrice(t, uSingle, time.Date(2026, time.November, 25, 12, 0, 0, 0, bneLocation), 0.2657, 0.0300)
		checkPrice(t, uSingle, time.Date(2026, time.November, 25, 18, 0, 0, 0, bneLocation), 0.2657, 0.2700)

		uTOU := buildAGL(t, "agl_battery_rewards_tou", "ausgrid")
		checkPrice(t, uTOU, time.Date(2026, time.December, 10, 3, 0, 0, 0, sydLocation), 0.2163, 0.0300)
		checkPrice(t, uTOU, time.Date(2026, time.December, 10, 16, 0, 0, 0, sydLocation), 0.5418, 0.0300)
		checkPrice(t, uTOU, time.Date(2026, time.December, 10, 18, 0, 0, 0, sydLocation), 0.5418, 0.2800)

		uVic := buildAGL(t, "agl_battery_rewards_single", "citipower")
		checkPrice(t, uVic, time.Date(2026, time.November, 25, 18, 0, 0, 0, melLocation), 0.2232, 0.2550)
		checkPrice(t, uVic, time.Date(2026, time.November, 25, 12, 0, 0, 0, melLocation), 0.2232, 0.0050)

		uSA := buildAGL(t, "agl_battery_rewards_tou", "sapn")
		checkPrice(t, uSA, time.Date(2026, time.November, 25, 3, 0, 0, 0, adlLocation), 0.3092, 0.0100)
		checkPrice(t, uSA, time.Date(2026, time.November, 25, 18, 0, 0, 0, adlLocation), 0.5341, 0.2600)

		uEss := buildAGL(t, "agl_battery_rewards_tou", "essential")
		checkPrice(t, uEss, time.Date(2026, time.November, 25, 2, 0, 0, 0, sydLocation), 0.2269, 0.0300)
		checkPrice(t, uEss, time.Date(2026, time.November, 25, 18, 0, 0, 0, sydLocation), 0.3959, 0.2800)
	})

	t.Run("Unsupported Plan Or Location Errors", func(t *testing.T) {
		_, err := aglPeriods("agl_unknown", types.UtilityRateOptions{Location: "energex"}, []int{2026})
		assert.ErrorContains(t, err, "unsupported plan")

		_, err = aglPeriods("agl_night_saver_ev_single", types.UtilityRateOptions{Location: "unknown_net"}, []int{2026})
		assert.ErrorContains(t, err, "unsupported location")
	})
}

func TestAGLUtilityInfo(t *testing.T) {
	info := aglUtilityInfo()
	assert.Equal(t, "agl", info.ID)
	assert.Equal(t, "AGL", info.Name)
	assert.False(t, info.Hidden)
	require.Len(t, info.Rates, 5)

	for _, r := range info.Rates {
		t.Run(r.ID, func(t *testing.T) {
			require.Len(t, r.Options, 1)
			assert.Equal(t, "location", r.Options[0].Field)
			assert.Equal(t, "energex", r.Options[0].Default)
			assert.Len(t, r.Options[0].Choices, 10)
			for _, c := range r.Options[0].Choices {
				fees, err := r.GetFees(types.UtilityRateOptions{Location: c.Value})
				require.NoError(t, err)
				assert.NotEmpty(t, fees)
			}
		})
	}
}
