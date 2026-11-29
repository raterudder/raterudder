package common

import (
	"errors"
	"sync"
	"time"
)

var locationCache sync.Map // map[string]*time.Location

// ErrEmptyTimezone is returned by LoadLocation when given an empty timezone string.
var ErrEmptyTimezone = errors.New("empty timezone")

// ErrLocalTimezone is returned by LoadLocation when given the host-dependent "Local" sentinel.
var ErrLocalTimezone = errors.New("local timezone not allowed")

// LoadLocation resolves an IANA timezone name to a *time.Location, caching valid
// locations process-wide so repeated calls do not re-parse tzdata.
func LoadLocation(tz string) (*time.Location, error) {
	if tz == "" {
		return nil, ErrEmptyTimezone
	}
	if tz == "Local" {
		return nil, ErrLocalTimezone
	}
	if tz == "UTC" {
		return time.UTC, nil
	}
	if cached, ok := locationCache.Load(tz); ok {
		return cached.(*time.Location), nil
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, err
	}
	actual, _ := locationCache.LoadOrStore(tz, loc)
	return actual.(*time.Location), nil
}

// LoadLocationOr resolves tz to a cached *time.Location, returning fallback if tz
// is empty or invalid.
func LoadLocationOr(tz string, fallback *time.Location) *time.Location {
	if loc, err := LoadLocation(tz); err == nil {
		return loc
	}
	return fallback
}
