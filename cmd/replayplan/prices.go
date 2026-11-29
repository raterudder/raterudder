package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/raterudder/raterudder/internal/sitedebug"
	"github.com/raterudder/raterudder/pkg/server"
	"github.com/raterudder/raterudder/pkg/types"
	"github.com/raterudder/raterudder/pkg/utility"
)

// isComEdRealTime reports whether settings use ComEd hourly real-time pricing
// (where PJM Day-Ahead estimates are stored in utility_prices.OrigEstDollarsPerKWH).
func isComEdRealTime(settings types.Settings) bool {
	provider := strings.ToLower(strings.TrimSpace(settings.UtilityProvider))
	rate := strings.ToLower(strings.TrimSpace(settings.UtilityRate))
	return provider == "comed" && rate != "comed_bes" && rate != "comed_best"
}

// isDynamicUtility reports whether a utility rate publishes dynamic/day-ahead prices
// on a daily schedule (so replayplan should respect each market's publication cutoff
// rather than leaking unpublished future days from GetConfirmedPrices).
func isDynamicUtility(settings types.Settings) bool {
	provider := strings.ToLower(strings.TrimSpace(settings.UtilityProvider))
	rate := strings.ToLower(strings.TrimSpace(settings.UtilityRate))
	switch provider {
	case "comed":
		return rate != "comed_bes" && rate != "comed_best"
	case "ameren":
		return strings.Contains(rate, "smart") || strings.Contains(rate, "psp")
	case "octopus":
		return strings.Contains(rate, "agile")
	case "ercot":
		return true
	default:
		return false
	}
}

// knownPriceCutoff returns the exclusive upper bound of future prices that were
// already published and known at pollTime for the given utility:
//   - ComEd hourly (PJM DA): published ~13:30 America/New_York -> end of today before 13:30 ET, end of tomorrow at/after 13:30 ET.
//   - Ameren PSP (MISO DA): published ~14:00 fixed EST (UTC-5) -> end of today before 14:00 EST, end of tomorrow at/after 14:00 EST.
//   - Octopus Agile: published ~16:00 Europe/London -> 23:00 UK today before 16:00 UK, 23:00 UK tomorrow at/after 16:00 UK.
//   - ERCOT DAM: published ~13:30 America/Chicago -> end of today before 13:30 CT, end of tomorrow at/after 13:30 CT.
//   - Static TOU utilities: full schedule known beyond tomorrowEnd.
func knownPriceCutoff(settings types.Settings, pollTime time.Time, loc *time.Location) time.Time {
	t := pollTime.In(loc)
	todayStart := sitedebug.TruncateDay(t)
	todayEnd := todayStart.AddDate(0, 0, 1)
	tomorrowEnd := todayStart.AddDate(0, 0, 2)

	provider := strings.ToLower(strings.TrimSpace(settings.UtilityProvider))
	rate := strings.ToLower(strings.TrimSpace(settings.UtilityRate))

	switch provider {
	case "comed":
		if rate != "comed_bes" && rate != "comed_best" {
			etLoc := types.LoadLocation("America/New_York")
			if etLoc == nil {
				etLoc = loc
			}
			tET := pollTime.In(etLoc)
			if tET.Hour() > 13 || (tET.Hour() == 13 && tET.Minute() >= 30) {
				return tomorrowEnd
			}
			return todayEnd
		}
	case "ameren":
		if strings.Contains(rate, "smart") || strings.Contains(rate, "psp") {
			// MISO operates in fixed EST (UTC-5) and publishes tomorrow's DA around 14:00 EST.
			estLoc := time.FixedZone("EST", -5*3600)
			tEST := pollTime.In(estLoc)
			if tEST.Hour() >= 14 {
				return tomorrowEnd
			}
			return todayEnd
		}
	case "octopus":
		if strings.Contains(rate, "agile") {
			lonLoc := types.LoadLocation("Europe/London")
			if lonLoc == nil {
				lonLoc = loc
			}
			tLon := pollTime.In(lonLoc)
			todayLon := sitedebug.TruncateDay(tLon)
			if tLon.Hour() >= 16 {
				tomorrowLon := todayLon.AddDate(0, 0, 1)
				return time.Date(tomorrowLon.Year(), tomorrowLon.Month(), tomorrowLon.Day(), 23, 0, 0, 0, lonLoc).In(loc)
			}
			return time.Date(todayLon.Year(), todayLon.Month(), todayLon.Day(), 23, 0, 0, 0, lonLoc).In(loc)
		}
	case "ercot":
		ctLoc := types.LoadLocation("America/Chicago")
		if ctLoc == nil {
			ctLoc = loc
		}
		tCT := pollTime.In(ctLoc)
		if tCT.Hour() > 13 || (tCT.Hour() == 13 && tCT.Minute() >= 30) {
			return tomorrowEnd
		}
		return todayEnd
	}

	return tomorrowEnd.Add(4 * time.Hour)
}

func priceEnd(p types.Price) time.Time {
	if !p.TSEnd.IsZero() && p.TSEnd.After(p.TSStart) && p.TSEnd.Sub(p.TSStart) <= 24*time.Hour {
		return p.TSEnd
	}
	return p.TSStart.Add(time.Hour)
}

func normalizePriceLocation(p types.Price, loc *time.Location) types.Price {
	if loc == nil {
		return p
	}
	if !p.TSStart.IsZero() {
		p.TSStart = p.TSStart.In(loc)
	}
	if !p.TSEnd.IsZero() {
		p.TSEnd = p.TSEnd.In(loc)
	}
	return p
}

// buildPricesAt reconstructs currentPrice and futurePrices as of pollTime in loc,
// respecting each utility's day-ahead publication window, substituting original
// day-ahead estimates (dayAheadEstByUnix) when available for real-time utilities,
// and delegating missing-interval estimation to server.FillMissingFuturePrices.
func buildPricesAt(
	ctx context.Context,
	u utility.Utility,
	storedPrices []types.Price,
	dayAheadEstByUnix map[int64]float64,
	action types.Action,
	pollTime time.Time,
	loc *time.Location,
	settings types.Settings,
) (types.Price, []types.Price, error) {
	if loc == nil {
		loc = time.UTC
	}
	t := pollTime.In(loc)
	hourStart := sitedebug.TruncateLocalHour(t)
	todayStart := sitedebug.TruncateDay(t)
	tomorrowEnd := todayStart.AddDate(0, 0, 2)

	dynamic := isDynamicUtility(settings)
	confirmedCutoff := knownPriceCutoff(settings, t, loc)

	// Collect candidate prices from stored Firestore price history up to confirmedCutoff.
	var candidates []types.Price
	for _, raw := range storedPrices {
		p := normalizePriceLocation(raw, loc)
		pEnd := priceEnd(p)
		if pEnd.After(hourStart) && p.TSStart.Before(confirmedCutoff) {
			if p.TSStart.After(hourStart) && len(dayAheadEstByUnix) > 0 {
				if est, ok := dayAheadEstByUnix[p.TSStart.Unix()]; ok && est != 0 {
					p.DollarsPerKWH = est
				}
			}
			candidates = append(candidates, p)
		}
	}

	if u != nil && !dynamic {
		confirmed, err := u.GetConfirmedPrices(ctx, hourStart, tomorrowEnd.Add(2*time.Hour))
		if err == nil && len(confirmed) > 0 {
			for _, rawCP := range confirmed {
				cp := normalizePriceLocation(rawCP, loc)
				cpEnd := priceEnd(cp)
				covered := false
				for _, ex := range candidates {
					exEnd := priceEnd(ex)
					if ex.TSStart.Before(cpEnd) && exEnd.After(cp.TSStart) {
						covered = true
						break
					}
				}
				if !covered {
					candidates = append(candidates, cp)
				}
			}
		}
	}

	slices.SortStableFunc(candidates, func(a, b types.Price) int {
		if a.TSStart.Equal(b.TSStart) {
			return a.TSEnd.Compare(b.TSEnd)
		}
		return a.TSStart.Compare(b.TSStart)
	})

	// Determine currentPrice.
	var curPrice types.Price
	hasCur := false
	if action.CurrentPrice != nil {
		curPrice = normalizePriceLocation(*action.CurrentPrice, loc)
		hasCur = true
	} else {
		for _, p := range candidates {
			pEnd := priceEnd(p)
			if !p.TSStart.After(t) && pEnd.After(t) {
				curPrice = p
				hasCur = true
				break
			}
		}
		if !hasCur && len(candidates) > 0 {
			curPrice = candidates[0]
			hasCur = true
		}
	}
	if !hasCur {
		return types.Price{}, nil, fmt.Errorf("no current price found at %s", t.Format(time.RFC3339))
	}

	// Build known future prices at or after hourStart (excluding the exact current slot already represented by curPrice).
	curEnd := priceEnd(curPrice)
	var knownFuture []types.Price
	for _, p := range candidates {
		pEnd := priceEnd(p)
		if pEnd.After(t) && !p.TSStart.Before(hourStart) {
			if p.TSStart.Equal(curPrice.TSStart) && pEnd.Equal(curEnd) && !p.TSStart.After(t) {
				continue
			}
			knownFuture = append(knownFuture, p)
		}
	}

	// Use the backend's exact FillMissingFuturePrices implementation with a 168h lookback
	// over storedPrices (strictly up to pollTime t to avoid future leakage).
	futurePrices, err := server.FillMissingFuturePrices(ctx, t, knownFuture, func(histStart, histEnd time.Time) ([]types.Price, error) {
		var window []types.Price
		for _, raw := range storedPrices {
			p := normalizePriceLocation(raw, loc)
			if !p.TSStart.Before(histStart) && !p.TSStart.After(histEnd) {
				window = append(window, p)
			}
		}
		return window, nil
	})
	if err != nil {
		return curPrice, nil, err
	}

	return curPrice, futurePrices, nil
}
