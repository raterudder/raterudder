package sitedebug

import (
	"fmt"
	"strings"
	"time"

	"github.com/raterudder/raterudder/pkg/common"
	"github.com/raterudder/raterudder/pkg/types"
)

// ResolveLocation determines the site's *time.Location using the same priority
// order as pkg/controller/plan.go and pkg/server/update.go:
//  1. statusTimeLoc (SystemStatus.TimeLocation)
//  2. statusTS.Location() if non-nil and non-UTC-like
//  3. settings.ESSTimeZone
//  4. time.UTC
func ResolveLocation(statusTimeLoc string, statusTS time.Time, settings types.Settings) *time.Location {
	if statusTimeLoc != "" {
		if loc, err := common.LoadLocation(statusTimeLoc); err == nil {
			return loc
		}
	}
	if !statusTS.IsZero() && statusTS.Location() != nil && !isUTCLike(statusTS.Location()) {
		return statusTS.Location()
	}
	if settings.ESSTimeZone != "" {
		if loc, err := common.LoadLocation(settings.ESSTimeZone); err == nil {
			return loc
		}
	}
	return time.UTC
}

func isUTCLike(loc *time.Location) bool {
	if loc == nil {
		return true
	}
	name := loc.String()
	return name == "" || name == "UTC" || name == "Etc/UTC" || name == "GMT"
}

// TruncateDay returns local midnight (00:00:00) for t in t.Location().
// Unlike time.Time.Truncate(24*time.Hour), this respects non-UTC timezones and DST.
func TruncateDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// TruncateLocalHour truncates t to the start of its local wall-clock hour,
// preserving half-hour and 45-minute offset timezones (e.g. Australia/Adelaide)
// where time.Time.Truncate(time.Hour) would truncate in UTC.
func TruncateLocalHour(t time.Time) time.Time {
	return t.Add(-time.Duration(t.Minute())*time.Minute - time.Duration(t.Second())*time.Second - time.Duration(t.Nanosecond()))
}

// ResolveDateWindow computes a [start, end) query window in now.Location().
//   - If dateStr is non-empty, returns [date 00:00, date+1d 00:00).
//   - Otherwise, startStr/endStr parse YYYY-MM-DD in now.Location() (endStr is inclusive).
//   - When startStr is empty, days controls the lookback: if includeTodayInDays is true,
//     days=1 starts at today's local midnight; if false, days=3 starts 3 days before today's local midnight.
func ResolveDateWindow(now time.Time, dateStr, startStr, endStr string, days int, includeTodayInDays bool) (time.Time, time.Time, error) {
	loc := now.Location()
	if loc == nil {
		loc = time.UTC
		now = now.In(loc)
	}

	dateStr = strings.TrimSpace(dateStr)
	startStr = strings.TrimSpace(startStr)
	endStr = strings.TrimSpace(endStr)

	if dateStr != "" {
		parsed, err := time.ParseInLocation("2006-01-02", dateStr, loc)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid --date %q (expected YYYY-MM-DD): %w", dateStr, err)
		}
		return parsed, parsed.AddDate(0, 0, 1), nil
	}

	var start, end time.Time
	if startStr != "" {
		parsedStart, err := time.ParseInLocation("2006-01-02", startStr, loc)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid --start %q (expected YYYY-MM-DD): %w", startStr, err)
		}
		start = parsedStart
	} else {
		if days < 1 {
			days = 1
		}
		offset := days
		if includeTodayInDays {
			offset = days - 1
		}
		start = TruncateDay(now).AddDate(0, 0, -offset)
	}

	if endStr != "" {
		parsedEnd, err := time.ParseInLocation("2006-01-02", endStr, loc)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid --end %q (expected YYYY-MM-DD): %w", endStr, err)
		}
		end = parsedEnd.AddDate(0, 0, 1)
	} else {
		end = now.Add(time.Hour)
	}

	if !start.Before(end) {
		return time.Time{}, time.Time{}, fmt.Errorf("start time (%s) must be before end time (%s)", start.Format(time.RFC3339), end.Format(time.RFC3339))
	}

	return start, end, nil
}

// NormalizeActionLocation converts all timestamps on a copy of a into the site's
// resolved *time.Location and returns the normalized action and location.
func NormalizeActionLocation(a types.Action, settings types.Settings) (types.Action, *time.Location) {
	loc := ResolveLocation(a.SystemStatus.TimeLocation, a.SystemStatus.Timestamp, settings)
	if !a.SystemTimestamp.IsZero() && isUTCLike(loc) && !isUTCLike(a.SystemTimestamp.Location()) {
		loc = a.SystemTimestamp.Location()
	}

	a.Timestamp = inLoc(a.Timestamp, loc)
	a.SystemTimestamp = inLoc(a.SystemTimestamp, loc)
	a.SystemStatus.Timestamp = inLoc(a.SystemStatus.Timestamp, loc)
	if a.SystemStatus.TimeLocation == "" && !isUTCLike(loc) {
		a.SystemStatus.TimeLocation = loc.String()
	}
	a.HitDeficitAt = inLoc(a.HitDeficitAt, loc)
	a.HitCapacityAt = inLoc(a.HitCapacityAt, loc)

	if a.CurrentPrice != nil {
		cp := *a.CurrentPrice
		cp.TSStart = inLoc(cp.TSStart, loc)
		cp.TSEnd = inLoc(cp.TSEnd, loc)
		a.CurrentPrice = &cp
	}
	if a.FuturePrice != nil {
		fp := *a.FuturePrice
		fp.TSStart = inLoc(fp.TSStart, loc)
		fp.TSEnd = inLoc(fp.TSEnd, loc)
		a.FuturePrice = &fp
	}

	if len(a.SystemStatus.Alarms) > 0 {
		alarms := make([]types.SystemAlarm, len(a.SystemStatus.Alarms))
		copy(alarms, a.SystemStatus.Alarms)
		for i := range alarms {
			alarms[i].Timestamp = inLoc(alarms[i].Timestamp, loc)
		}
		a.SystemStatus.Alarms = alarms
	}
	if len(a.SystemStatus.Storms) > 0 {
		storms := make([]types.Storm, len(a.SystemStatus.Storms))
		copy(storms, a.SystemStatus.Storms)
		for i := range storms {
			storms[i].TSStart = inLoc(storms[i].TSStart, loc)
			storms[i].TSEnd = inLoc(storms[i].TSEnd, loc)
		}
		a.SystemStatus.Storms = storms
	}
	if len(a.SystemStatus.VPPEvents) > 0 {
		vpps := make([]types.VPPEvent, len(a.SystemStatus.VPPEvents))
		copy(vpps, a.SystemStatus.VPPEvents)
		for i := range vpps {
			vpps[i].TSStart = inLoc(vpps[i].TSStart, loc)
			vpps[i].TSEnd = inLoc(vpps[i].TSEnd, loc)
		}
		a.SystemStatus.VPPEvents = vpps
	}

	if a.Plan != nil {
		planCopy := *a.Plan
		if len(planCopy.Periods) > 0 {
			periods := make([]types.PlanPeriod, len(planCopy.Periods))
			copy(periods, planCopy.Periods)
			for i := range periods {
				periods[i].TSStart = inLoc(periods[i].TSStart, loc)
				periods[i].TSEnd = inLoc(periods[i].TSEnd, loc)
			}
			planCopy.Periods = periods
		}
		a.Plan = &planCopy
	}

	return a, loc
}

func inLoc(t time.Time, loc *time.Location) time.Time {
	if t.IsZero() || loc == nil {
		return t
	}
	return t.In(loc)
}
