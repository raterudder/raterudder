package utility

import (
	"context"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPSEGLIUtility(t *testing.T) {
	t.Run("Rate 180 (Flat Residential)", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "psegli",
			UtilityRate:     "psegli_180",
		})
		require.NoError(t, err)

		periods, err := u.GetPeriods(context.Background())
		require.NoError(t, err)
		assert.Empty(t, periods)

		// August 2026: $0.1064 delivery + $0.116387 PSC + $0.006014 DER = $0.228801
		p, err := u.priceForTime(time.Date(2026, time.August, 15, 16, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.228801, p.DollarsPerKWH, 1e-6)
			assert.False(t, p.SeparateGenerationCredit)
			assert.False(t, p.SeparateBatteryGenerationCredit)
			assert.Zero(t, p.GridUseDollarsPerKWH)
		}

		// December 2026: $0.1064 delivery + $0.124814 PSC + $0.006014 DER = $0.237228
		p, err = u.priceForTime(time.Date(2026, time.December, 15, 16, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.237228, p.DollarsPerKWH, 1e-6)
			assert.False(t, p.SeparateGenerationCredit)
			assert.False(t, p.SeparateBatteryGenerationCredit)
			assert.Zero(t, p.GridUseDollarsPerKWH)
		}

		// 2027 adopted delivery ($0.1095) + carry-forward Statement 120-PSC ($0.124814) + Statement 12-DER ($0.006014) = $0.240328
		p, err = u.priceForTime(time.Date(2027, time.February, 9, 16, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.240328, p.DollarsPerKWH, 1e-6)
			assert.False(t, p.SeparateGenerationCredit)
			assert.False(t, p.SeparateBatteryGenerationCredit)
			assert.Zero(t, p.GridUseDollarsPerKWH)
		}

		// 2026-12-31 23:00 ET -> 2027-01-01 00:00 ET delivery rollover boundary
		p, err = u.priceForTime(time.Date(2026, time.December, 31, 23, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.237228, p.DollarsPerKWH, 1e-6)
		}
		p, err = u.priceForTime(time.Date(2027, time.January, 1, 0, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.240328, p.DollarsPerKWH, 1e-6)
		}
	})

	t.Run("Rate 580 (Flat Space Heating)", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "psegli",
			UtilityRate:     "psegli_580",
		})
		require.NoError(t, err)

		periods, err := u.GetPeriods(context.Background())
		require.NoError(t, err)
		assert.Empty(t, periods)

		// November 2026: $0.1064 delivery + $0.142906 PSC + $0.006014 DER = $0.255320
		p, err := u.priceForTime(time.Date(2026, time.November, 15, 10, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.255320, p.DollarsPerKWH, 1e-6)
			assert.False(t, p.SeparateGenerationCredit)
			assert.False(t, p.SeparateBatteryGenerationCredit)
			assert.Zero(t, p.GridUseDollarsPerKWH)
		}

		// December 2026: $0.1064 delivery + $0.124814 PSC + $0.006014 DER = $0.237228
		p, err = u.priceForTime(time.Date(2026, time.December, 15, 10, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.237228, p.DollarsPerKWH, 1e-6)
			assert.False(t, p.SeparateGenerationCredit)
			assert.False(t, p.SeparateBatteryGenerationCredit)
			assert.Zero(t, p.GridUseDollarsPerKWH)
		}

		// 2027 adopted delivery ($0.1095) + carry-forward Statement 120-PSC ($0.124814) + Statement 12-DER ($0.006014) = $0.240328
		p, err = u.priceForTime(time.Date(2027, time.July, 15, 16, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.240328, p.DollarsPerKWH, 1e-6)
			assert.False(t, p.SeparateGenerationCredit)
			assert.False(t, p.SeparateBatteryGenerationCredit)
			assert.Zero(t, p.GridUseDollarsPerKWH)
		}
	})

	t.Run("Rate 194 TOU Prices", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "psegli",
			UtilityRate:     "psegli_194",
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

		// Summer: Mon, Jun 15, 2026 (June base PSC $0.151767)
		summerMon := time.Date(2026, time.June, 15, 0, 0, 0, 0, etLocation)

		// Peak (3 PM - 7 PM weekdays): 4:00 PM -> $0.2217 + $0.296022 + $0.006014 = $0.523736
		p, err := u.priceForTime(summerMon.Add(16 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.523736, p.DollarsPerKWH, 1e-6)
			assert.False(t, p.SeparateGenerationCredit)
		}

		// Off-Peak: 10:00 AM -> $0.1093 + $0.125967 + $0.006014 = $0.241281
		p, err = u.priceForTime(summerMon.Add(10 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.241281, p.DollarsPerKWH, 1e-6)
		}

		// Winter: Tue, Jan 20, 2026 (January base PSC $0.129777)
		winterMon := time.Date(2026, time.January, 20, 0, 0, 0, 0, etLocation)

		// Peak (3 PM - 7 PM weekdays): 4:00 PM -> $0.1885 + $0.276944 + $0.006014 = $0.471458
		p, err = u.priceForTime(winterMon.Add(16 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.471458, p.DollarsPerKWH, 1e-6)
		}

		// Off-Peak: 10:00 AM -> $0.0929 + $0.107715 + $0.006014 = $0.206629
		p, err = u.priceForTime(winterMon.Add(10 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.206629, p.DollarsPerKWH, 1e-6)
		}

		// 2027 Summer: Tue, Jun 15, 2027 (carry-forward base PSC $0.124814)
		summerTue2027 := time.Date(2027, time.June, 15, 0, 0, 0, 0, etLocation)

		// Peak (3 PM - 7 PM weekdays): 4:00 PM -> $0.2282 + $0.243450 + $0.006014 = $0.477664
		p, err = u.priceForTime(summerTue2027.Add(16 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.477664, p.DollarsPerKWH, 1e-6)
		}

		// Off-Peak: 10:00 AM -> $0.1125 + $0.103596 + $0.006014 = $0.222110
		p, err = u.priceForTime(summerTue2027.Add(10 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.222110, p.DollarsPerKWH, 1e-6)
		}
	})

	t.Run("Rate 195 TOU Prices", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "psegli",
			UtilityRate:     "psegli_195",
		})
		require.NoError(t, err)

		// Summer: Mon, Jun 15, 2026 (June base PSC $0.151767)
		summerMon := time.Date(2026, time.June, 15, 0, 0, 0, 0, etLocation)

		// Super Off-Peak (10 PM - 6 AM daily): 12:00 AM -> $0.0452 + $0.091060 + $0.006014 = $0.142274
		p, err := u.priceForTime(summerMon)
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.142274, p.DollarsPerKWH, 1e-6)
		}

		// On-Peak (3 PM - 7 PM weekdays): 4:00 PM -> $0.2979 + $0.264363 + $0.006014 = $0.568277
		p, err = u.priceForTime(summerMon.Add(16 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.568277, p.DollarsPerKWH, 1e-6)
		}

		// Off-Peak (all other times): 10:00 AM -> $0.1388 + $0.151767 + $0.006014 = $0.296581
		p, err = u.priceForTime(summerMon.Add(10 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.296581, p.DollarsPerKWH, 1e-6)
		}

		// 2027 Summer: Tue, Jun 15, 2027 (carry-forward base PSC $0.124814)
		summerTue2027 := time.Date(2027, time.June, 15, 0, 0, 0, 0, etLocation)

		// Super Off-Peak (10 PM - 6 AM daily): 12:00 AM -> $0.0465 + $0.074888 + $0.006014 = $0.127402
		p, err = u.priceForTime(summerTue2027)
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.127402, p.DollarsPerKWH, 1e-6)
		}

		// On-Peak (3 PM - 7 PM weekdays): 4:00 PM -> $0.3066 + $0.217414 + $0.006014 = $0.530028
		p, err = u.priceForTime(summerTue2027.Add(16 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.530028, p.DollarsPerKWH, 1e-6)
		}

		// Off-Peak (all other times): 10:00 AM -> $0.1429 + $0.124814 + $0.006014 = $0.273728
		p, err = u.priceForTime(summerTue2027.Add(10 * time.Hour))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.273728, p.DollarsPerKWH, 1e-6)
		}
	})

	t.Run("Rate 190 (Short Peak)", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "psegli",
			UtilityRate:     "psegli_190",
		})
		require.NoError(t, err)

		// Summer Peak: Mon, Jun 15, 2026 at 5:00 PM (June base PSC $0.151767) -> $0.2697 + $0.316965 + $0.006014 = $0.592679
		p, err := u.priceForTime(time.Date(2026, time.June, 15, 17, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.592679, p.DollarsPerKWH, 1e-6)
		}

		// Shoulder Peak: Wed, Apr 15, 2026 at 5:00 PM (April base PSC $0.165927) -> $0.1698 + $0.346539 + $0.006014 = $0.522353
		p, err = u.priceForTime(time.Date(2026, time.April, 15, 17, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.522353, p.DollarsPerKWH, 1e-6)
		}

		// Winter Peak: Thu, Jan 15, 2026 at 5:00 PM (January base PSC $0.129777) -> $0.2222 + $0.271039 + $0.006014 = $0.499253
		p, err = u.priceForTime(time.Date(2026, time.January, 15, 17, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.499253, p.DollarsPerKWH, 1e-6)
		}

		// 2027 Summer Peak: Tue, Jun 15, 2027 at 5:00 PM -> $0.2776 + $0.260674 + $0.006014 = $0.544288
		p, err = u.priceForTime(time.Date(2027, time.June, 15, 17, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.544288, p.DollarsPerKWH, 1e-6)
		}

		// 2027 Shoulder Peak: Thu, Apr 15, 2027 at 5:00 PM -> $0.1748 + $0.260674 + $0.006014 = $0.441488
		p, err = u.priceForTime(time.Date(2027, time.April, 15, 17, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.441488, p.DollarsPerKWH, 1e-6)
		}

		// 2027 Off-Peak: Tue, Jun 15, 2027 at 10:00 AM -> $0.1191 + $0.124814 + $0.006014 = $0.249928
		p, err = u.priceForTime(time.Date(2027, time.June, 15, 10, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.249928, p.DollarsPerKWH, 1e-6)
		}

		// 2027 Super Off-Peak: Tue, Jun 15, 2027 at 12:00 AM -> $0.0714 + $0.074888 + $0.006014 = $0.152302
		p, err = u.priceForTime(time.Date(2027, time.June, 15, 0, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.152302, p.DollarsPerKWH, 1e-6)
		}
	})

	t.Run("Rate 193 (Overnight)", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "psegli",
			UtilityRate:     "psegli_193",
		})
		require.NoError(t, err)

		// Summer Night (12 AM, June base PSC $0.151767): $0.0694 + $0.091060 + $0.006014 = $0.166474
		p, err := u.priceForTime(time.Date(2026, time.June, 15, 0, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.166474, p.DollarsPerKWH, 1e-6)
		}

		// Summer Day (12 PM, June base PSC $0.151767): $0.1438 + $0.172134 + $0.006014 = $0.321948
		p, err = u.priceForTime(time.Date(2026, time.June, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.321948, p.DollarsPerKWH, 1e-6)
		}

		// Winter Day (12 PM, January base PSC $0.129777): $0.1173 + $0.147193 + $0.006014 = $0.270507
		p, err = u.priceForTime(time.Date(2026, time.January, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.270507, p.DollarsPerKWH, 1e-6)
		}

		// 2027 Summer Day (12 PM): $0.1480 + $0.141564 + $0.006014 = $0.295578
		p, err = u.priceForTime(time.Date(2027, time.June, 15, 12, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.295578, p.DollarsPerKWH, 1e-6)
		}

		// 2027 Summer Night (12 AM): $0.0714 + $0.074888 + $0.006014 = $0.152302
		p, err = u.priceForTime(time.Date(2027, time.June, 15, 0, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.152302, p.DollarsPerKWH, 1e-6)
		}
	})

	t.Run("Federal Holidays Exclusions", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "psegli",
			UtilityRate:     "psegli_194",
		})
		require.NoError(t, err)

		// Memorial Day (last Monday in May): Mon, May 25, 2026 at 4:00 PM (May base PSC $0.160182) -> Off-Peak $0.0929 + $0.132951 + $0.006014 = $0.231865
		p, err := u.priceForTime(time.Date(2026, time.May, 25, 16, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.231865, p.DollarsPerKWH, 1e-6)
		}

		// Christmas Day: Fri, Dec 25, 2026 at 4:00 PM (December base PSC $0.124814) -> Off-Peak $0.0929 + $0.103596 + $0.006014 = $0.202510
		p, err = u.priceForTime(time.Date(2026, time.December, 25, 16, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.202510, p.DollarsPerKWH, 1e-6)
		}
	})

	t.Run("2027 Schedule Continuity Across All Rates", func(t *testing.T) {
		// 2027 applies LIPA adopted 2027 delivery rates + Statement 120-PSC ($0.124814/kWh base) + Statement 12-DER ($0.006014/kWh)
		expectedWinterPeak2027 := map[string]float64{
			"psegli_180": 0.240328,
			"psegli_580": 0.240328,
			"psegli_190": 0.495388,
			"psegli_191": 0.417811,
			"psegli_192": 0.440943,
			"psegli_193": 0.268278,
			"psegli_194": 0.466367,
			"psegli_195": 0.502848,
		}
		// Tue, Feb 9, 2027 at 4:00 PM ET (in-peak for 190/191/192/194/195, daytime for 193, flat for 180/580)
		febTue2027 := time.Date(2027, time.February, 9, 16, 0, 0, 0, etLocation)
		for rateID, wantDollarsPerKWH := range expectedWinterPeak2027 {
			u := &genericTOU{}
			err := u.ApplySettings(context.Background(), types.Settings{
				UtilityProvider: "psegli",
				UtilityRate:     rateID,
			})
			require.NoError(t, err, "ApplySettings failed for %s", rateID)
			p, err := u.priceForTime(febTue2027)
			if assert.NoError(t, err, "priceForTime failed for %s", rateID) {
				assert.InDelta(t, wantDollarsPerKWH, p.DollarsPerKWH, 1e-6, "unexpected 2027 rate for %s", rateID)
				assert.False(t, p.SeparateGenerationCredit, "expected 1:1 net metering for %s", rateID)
				assert.Zero(t, p.GridUseDollarsPerKWH, "expected GridAdditional false for %s", rateID)
			}
		}

		// New Year's Day 2027 (Fri, Jan 1, 2027 at 4:00 PM ET) -> holiday Off-Peak ($0.205210) on Rate 194
		u := &genericTOU{}
		require.NoError(t, u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "psegli",
			UtilityRate:     "psegli_194",
		}))
		p, err := u.priceForTime(time.Date(2027, time.January, 1, 16, 0, 0, 0, etLocation))
		if assert.NoError(t, err) {
			assert.InDelta(t, 0.205210, p.DollarsPerKWH, 1e-6)
		}
	})
}
