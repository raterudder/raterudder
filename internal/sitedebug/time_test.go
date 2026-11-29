package sitedebug

import (
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveLocation(t *testing.T) {
	chi, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)
	la, err := time.LoadLocation("America/Los_Angeles")
	require.NoError(t, err)

	settingsLA := types.Settings{
		Location: &types.SiteLocation{TimeZone: "America/Los_Angeles"},
	}

	t.Run("PrefersStatusTimeLocation", func(t *testing.T) {
		got := ResolveLocation("America/Chicago", time.Now().UTC(), settingsLA)
		assert.Equal(t, "America/Chicago", got.String())
	})

	t.Run("FallsBackToNonUTCStatusTimestamp", func(t *testing.T) {
		ts := time.Date(2026, 6, 15, 12, 0, 0, 0, chi)
		got := ResolveLocation("", ts, settingsLA)
		assert.Equal(t, "America/Chicago", got.String())
	})

	t.Run("FallsBackToSettingsLocationWhenStatusUTC", func(t *testing.T) {
		ts := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		got := ResolveLocation("", ts, settingsLA)
		assert.Equal(t, la.String(), got.String())
	})

	t.Run("FallsBackToUTCWhenNothingConfigured", func(t *testing.T) {
		got := ResolveLocation("", time.Time{}, types.Settings{})
		assert.Equal(t, time.UTC, got)
	})
}

func TestTruncateDay(t *testing.T) {
	t.Run("NegativeOffsetTimezone", func(t *testing.T) {
		chi, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)
		ts := time.Date(2026, 7, 15, 22, 30, 0, 0, chi)
		got := TruncateDay(ts)
		assert.Equal(t, time.Date(2026, 7, 15, 0, 0, 0, 0, chi), got)
	})

	t.Run("PositiveOffsetTimezone", func(t *testing.T) {
		syd, err := time.LoadLocation("Australia/Sydney")
		require.NoError(t, err)
		ts := time.Date(2026, 7, 15, 1, 15, 0, 0, syd)
		got := TruncateDay(ts)
		assert.Equal(t, time.Date(2026, 7, 15, 0, 0, 0, 0, syd), got)
	})
}

func TestTruncateLocalHour(t *testing.T) {
	t.Run("HalfHourOffsetTimezone", func(t *testing.T) {
		adl, err := time.LoadLocation("Australia/Adelaide")
		require.NoError(t, err)
		ts := time.Date(2026, 7, 15, 14, 42, 15, 0, adl)
		got := TruncateLocalHour(ts)
		assert.Equal(t, time.Date(2026, 7, 15, 14, 0, 0, 0, adl), got)
	})
}

func TestResolveDateWindow(t *testing.T) {
	chi, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)
	now := time.Date(2026, 7, 15, 15, 20, 0, 0, chi)

	t.Run("SingleDate", func(t *testing.T) {
		start, end, err := ResolveDateWindow(now, "2026-07-10", "", "", 1, true)
		require.NoError(t, err)
		assert.Equal(t, time.Date(2026, 7, 10, 0, 0, 0, 0, chi), start)
		assert.Equal(t, time.Date(2026, 7, 11, 0, 0, 0, 0, chi), end)
	})

	t.Run("DaysIncludeToday", func(t *testing.T) {
		start, end, err := ResolveDateWindow(now, "", "", "", 1, true)
		require.NoError(t, err)
		assert.Equal(t, time.Date(2026, 7, 15, 0, 0, 0, 0, chi), start)
		assert.Equal(t, now.Add(time.Hour), end)
	})

	t.Run("DaysExcludeToday", func(t *testing.T) {
		start, end, err := ResolveDateWindow(now, "", "", "", 3, false)
		require.NoError(t, err)
		assert.Equal(t, time.Date(2026, 7, 12, 0, 0, 0, 0, chi), start)
		assert.Equal(t, now.Add(time.Hour), end)
	})

	t.Run("StartAndEndInclusive", func(t *testing.T) {
		start, end, err := ResolveDateWindow(now, "", "2026-07-01", "2026-07-03", 1, false)
		require.NoError(t, err)
		assert.Equal(t, time.Date(2026, 7, 1, 0, 0, 0, 0, chi), start)
		assert.Equal(t, time.Date(2026, 7, 4, 0, 0, 0, 0, chi), end)
	})
}

func TestNormalizeActionLocation(t *testing.T) {
	t.Run("ConvertsUTCTimestampsToSiteLocation", func(t *testing.T) {
		utcTS := time.Date(2026, 7, 15, 19, 0, 0, 0, time.UTC)
		action := types.Action{
			Timestamp: utcTS,
			SystemStatus: types.SystemStatus{
				Timestamp: utcTS,
			},
			CurrentPrice: &types.Price{
				TSStart: utcTS,
				TSEnd:   utcTS.Add(time.Hour),
			},
			Plan: &types.Plan{
				Periods: []types.PlanPeriod{
					{TSStart: utcTS, TSEnd: utcTS.Add(20 * time.Minute)},
				},
			},
		}
		settings := types.Settings{
			Location: &types.SiteLocation{TimeZone: "America/Chicago"},
		}

		norm, loc := NormalizeActionLocation(action, settings)
		assert.Equal(t, "America/Chicago", loc.String())
		assert.Equal(t, "America/Chicago", norm.Timestamp.Location().String())
		assert.Equal(t, "America/Chicago", norm.SystemStatus.Timestamp.Location().String())
		assert.Equal(t, "America/Chicago", norm.SystemStatus.TimeLocation)
		assert.Equal(t, 14, norm.Timestamp.Hour())
		if assert.NotNil(t, norm.CurrentPrice) {
			assert.Equal(t, "America/Chicago", norm.CurrentPrice.TSStart.Location().String())
		}
		if assert.NotNil(t, norm.Plan) && assert.Len(t, norm.Plan.Periods, 1) {
			assert.Equal(t, "America/Chicago", norm.Plan.Periods[0].TSStart.Location().String())
		}
	})
}
