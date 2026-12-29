package utility

// Tariff Audit Metadata
// - Provider(s): teco (Tampa Electric (TECO))
// - Official Sources:
//   - https://www.tampaelectric.com/rates/ (Tampa Electric Residential Rates & FPSC Clause Summaries)
//   - https://www.tampaelectric.com/4a264f/siteassets/files/tariff/tariffsection6.pdf (Tariff Section 6, Sheets 6.020-6.031 Schedule RS and Sheets 6.560-6.570 Schedule RSVP-1)
//   - https://www.tampaelectric.com/4a1fd6/siteassets/files/tariff/tariffsection3.pdf (Tariff Section 3, Sheets 3.255-3.265 Schedule NM-1 Net Metering)
//   - https://www.floridapsc.com/pscfiles/library/Orders/2026/08010-2026.pdf (FPSC Order PSC-2026-0416-FOF-EI — 2027 fuel & capacity factors)
//   - https://www.floridapsc.com/pscfiles/library/Orders/2026/08045-2026.pdf (FPSC Order PSC-2026-0427-FOF-EG — 2027 ECCR conservation factor; alongside Docket 20260139-EI, Order PSC-2026-0407-FOF-EI ECRC, and Order PSC-2026-0349-FOF-EI SPPCRC)
// - Effective Window: 2026-01-01 through 2027-12-31 (Jan-Jul 2026 storm surcharge window, Aug-Dec 2026 post-storm window, and Jan 1, 2027 FPSC orders carried forward when year > 2027)
// - Revision Cadence: Annual (Jan 1 FPSC Fuel, Capacity, Conservation, Environmental, & Storm Protection Clause Reset) + Periodic Storm Surcharges
// - Next Audit Due: 2027-11-01 (Check 2028 FPSC fuel, capacity, ECCR, ECRC, SPPCRC, and storm clause dockets)
// - Last Verified: 2026-11-30
// - Modeling Notes: Assumes Tier 1 (<=1,000 kWh/month) residential volumetric rates on Schedule RS (`teco_rs`) and volumetric P1/P2/P3 tiers on Schedule RSVP-1 (`teco_rsvp1`); enables 1:1 kWh net metering under Schedule NM-1 via hidden `netMeteringCredits: true`; omits discretionary RSVP-1 P4 critical peak events (<=134 hours/year), $0.45/day basic service charge, and taxes.

import (
	"time"

	"github.com/raterudder/raterudder/pkg/types"
)

// clipTECOPeriods clips a slice of UtilityFeesPeriod to [windowStart, windowEnd).
func clipTECOPeriods(periods []types.UtilityFeesPeriod, windowStart, windowEnd time.Time) []types.UtilityFeesPeriod {
	var clipped []types.UtilityFeesPeriod
	for _, p := range periods {
		if !windowStart.IsZero() && (p.Start.IsZero() || p.Start.Before(windowStart)) {
			p.Start = windowStart
		}
		if !windowEnd.IsZero() && (p.End.IsZero() || p.End.After(windowEnd)) {
			p.End = windowEnd
		}
		if p.End.After(p.Start) {
			clipped = append(clipped, p)
		}
	}
	return clipped
}

// shiftTECOWekendHoliday shifts a holiday to Friday if it falls on a Saturday,
// or to Monday if it falls on a Sunday.
func shiftTECOWekendHoliday(t time.Time) time.Time {
	switch t.Weekday() {
	case time.Saturday:
		return t.AddDate(0, 0, -1)
	case time.Sunday:
		return t.AddDate(0, 0, 1)
	default:
		return t
	}
}

// getTECOHolidays returns Tampa Electric's 6 observed holidays for Schedule RSVP-1:
// New Year's Day, Memorial Day, Independence Day, Labor Day, Thanksgiving Day, and Christmas Day.
// Evaluates both newYearsDay(year) and newYearsDay(year+1) so a Saturday Jan 1 (e.g. 2028-01-01)
// is observed on Friday Dec 31 of the preceding year (2027-12-31).
func getTECOHolidays(year int) []string {
	holidays := []time.Time{
		shiftTECOWekendHoliday(newYearsDay(year)),
		memorialDay(year),
		shiftTECOWekendHoliday(independenceDay(year)),
		laborDay(year),
		thanksgivingDay(year),
		shiftTECOWekendHoliday(christmasDay(year)),
		shiftTECOWekendHoliday(newYearsDay(year + 1)),
	}

	return formatHolidays(holidays, year)
}

// tecoRSVP1SpanPeriods builds contiguous non-wrapping (monthStart <= monthEnd)
// holiday and regular periods for a single TECO Schedule RSVP-1 season span.
// All 24 hours are covered with named periods P1, P2, and P3.
func tecoRSVP1SpanPeriods(
	year int,
	monthStart, monthEnd time.Month,
	isSummer bool,
	holidays []string,
	p1DollarsPerKWH, p2DollarsPerKWH, p3DollarsPerKWH float64,
	label string,
) []touSimplifiedPeriod {
	weekendP1Hours := []types.UtilityHourPeriod{
		{HourStart: 0, HourEnd: 6},
		{HourStart: 23, HourEnd: 24},
	}

	// Observed holidays all year: P1 (23:00-06:00) and P2 (06:00-23:00).
	holidayPeriod := touSimplifiedPeriod{
		Year:          year,
		MonthStart:    monthStart,
		MonthEnd:      monthEnd,
		SpecificDates: holidays,
		HoursAndDays: []touSimplifiedHoursAndDays{
			{
				Name:          "P1",
				Hours:         weekendP1Hours,
				DollarsPerKWH: p1DollarsPerKWH,
				Description:   "TECO RSVP-1 " + label + " Holiday P1 (Low)",
			},
		},
		OtherName:          "P2",
		OtherDollarsPerKWH: p2DollarsPerKWH,
		OtherDescription:   "TECO RSVP-1 " + label + " Holiday P2 (Medium)",
	}

	var regularHours []touSimplifiedHoursAndDays
	if isSummer {
		// May through October:
		//   Weekdays: P1 (23:00-06:00), P2 (06:00-13:00, 18:00-23:00), P3 (13:00-18:00).
		//   Weekends: P1 (23:00-06:00), P2 (06:00-23:00).
		regularHours = []touSimplifiedHoursAndDays{
			{
				Name:          "P1",
				Hours:         weekendP1Hours,
				DollarsPerKWH: p1DollarsPerKWH,
				Description:   "TECO RSVP-1 " + label + " P1 (Low)",
			},
			{
				Name:          "P3",
				Hours:         []types.UtilityHourPeriod{{HourStart: 13, HourEnd: 18}},
				Weekday:       true,
				DollarsPerKWH: p3DollarsPerKWH,
				Description:   "TECO RSVP-1 " + label + " Weekday P3 (High)",
			},
		}
	} else {
		// November through April:
		//   Weekdays: P1 (23:00-05:00), P2 (05:00-06:00, 10:00-23:00), P3 (06:00-10:00).
		//   Weekends: P1 (23:00-06:00), P2 (06:00-23:00).
		regularHours = []touSimplifiedHoursAndDays{
			{
				Name: "P1",
				Hours: []types.UtilityHourPeriod{
					{HourStart: 0, HourEnd: 5},
					{HourStart: 23, HourEnd: 24},
				},
				Weekday:       true,
				DollarsPerKWH: p1DollarsPerKWH,
				Description:   "TECO RSVP-1 " + label + " Weekday P1 (Low)",
			},
			{
				Name:          "P1",
				Hours:         weekendP1Hours,
				Weekend:       true,
				DollarsPerKWH: p1DollarsPerKWH,
				Description:   "TECO RSVP-1 " + label + " Weekend P1 (Low)",
			},
			{
				Name:          "P3",
				Hours:         []types.UtilityHourPeriod{{HourStart: 6, HourEnd: 10}},
				Weekday:       true,
				DollarsPerKWH: p3DollarsPerKWH,
				Description:   "TECO RSVP-1 " + label + " Weekday P3 (High)",
			},
		}
	}

	regularPeriod := touSimplifiedPeriod{
		Year:               year,
		MonthStart:         monthStart,
		MonthEnd:           monthEnd,
		SpecificDates:      holidays,
		SpecificDatesNot:   true,
		HoursAndDays:       regularHours,
		OtherName:          "P2",
		OtherDollarsPerKWH: p2DollarsPerKWH,
		OtherDescription:   "TECO RSVP-1 " + label + " P2 (Medium)",
	}

	return []touSimplifiedPeriod{holidayPeriod, regularPeriod}
}

func tecoRSVP1YearPeriods(
	year int,
	holidays []string,
	p1DollarsPerKWH, p2DollarsPerKWH, p3DollarsPerKWH float64,
	windowLabel string,
) []types.UtilityFeesPeriod {
	winterLabel := "Winter"
	summerLabel := "Summer"
	if windowLabel != "" {
		winterLabel += " (" + windowLabel + ")"
		summerLabel += " (" + windowLabel + ")"
	}

	var simplified []touSimplifiedPeriod
	simplified = append(simplified, tecoRSVP1SpanPeriods(year, time.January, time.April, false, holidays, p1DollarsPerKWH, p2DollarsPerKWH, p3DollarsPerKWH, winterLabel)...)
	simplified = append(simplified, tecoRSVP1SpanPeriods(year, time.May, time.October, true, holidays, p1DollarsPerKWH, p2DollarsPerKWH, p3DollarsPerKWH, summerLabel)...)
	simplified = append(simplified, tecoRSVP1SpanPeriods(year, time.November, time.December, false, holidays, p1DollarsPerKWH, p2DollarsPerKWH, p3DollarsPerKWH, winterLabel)...)
	return buildPeriods(etLocation, simplified)
}

// tecoPeriods generates the pricing periods for Tampa Electric (TECO).
func tecoPeriods(plan string, years []int) []types.UtilityFeesPeriod {
	// Schedule RS (Tier 1 <= 1,000 kWh/month) and Schedule RSVP-1 (P1/P2/P3) bundled volumetric rates.
	// Omits discretionary RSVP-1 P4 events (<= 134 hours/year), $0.45/day basic service charge, and taxes.
	const (
		// 2026-01-01..2026-07-31 (Tariff Section 6, includes 2026 storm surcharge):
		rsJanJul2026DollarsPerKWH      = 0.15897
		rsvp1P1JanJul2026DollarsPerKWH = 0.13039
		rsvp1P2JanJul2026DollarsPerKWH = 0.15096
		rsvp1P3JanJul2026DollarsPerKWH = 0.23855

		// 2026-08-01..2026-12-31 (Tariff Section 6, after storm surcharge expiration):
		rsAugDec2026DollarsPerKWH      = 0.13902
		rsvp1P1AugDec2026DollarsPerKWH = 0.11044
		rsvp1P2AugDec2026DollarsPerKWH = 0.13101
		rsvp1P3AugDec2026DollarsPerKWH = 0.21860

		// 2027-01-01..2027-12-31 (TECO Rates, Docket 20260139-EI, FPSC Orders
		// PSC-2026-0416-FOF-EI, PSC-2026-0427-FOF-EG, PSC-2026-0407-FOF-EI, PSC-2026-0349-FOF-EI):
		rs2027DollarsPerKWH      = 0.13683
		rsvp1P12027DollarsPerKWH = 0.11584
		rsvp1P22027DollarsPerKWH = 0.12959
		rsvp1P32027DollarsPerKWH = 0.20217
	)

	var periods []types.UtilityFeesPeriod

	for _, year := range years {
		yearStart := time.Date(year, time.January, 1, 0, 0, 0, 0, etLocation)
		yearEnd := time.Date(year+1, time.January, 1, 0, 0, 0, 0, etLocation)

		switch plan {
		case "teco_rs":
			// RS: Flat residential Tier 1 rate (OtherName intentionally empty so GetPeriods returns empty).
			if year <= 2026 {
				stormEnd := time.Date(year, time.August, 1, 0, 0, 0, 0, etLocation)
				janJul := buildPeriods(etLocation, []touSimplifiedPeriod{
					{
						Year:               year,
						MonthStart:         time.January,
						MonthEnd:           time.December,
						OtherDollarsPerKWH: rsJanJul2026DollarsPerKWH,
						OtherDescription:   "TECO RS Tier 1 Base Rate (Storm Surcharge)",
					},
				})
				augDec := buildPeriods(etLocation, []touSimplifiedPeriod{
					{
						Year:               year,
						MonthStart:         time.January,
						MonthEnd:           time.December,
						OtherDollarsPerKWH: rsAugDec2026DollarsPerKWH,
						OtherDescription:   "TECO RS Tier 1 Base Rate",
					},
				})
				periods = append(periods, clipTECOPeriods(janJul, yearStart, stormEnd)...)
				periods = append(periods, clipTECOPeriods(augDec, stormEnd, yearEnd)...)
			} else {
				fullYear := buildPeriods(etLocation, []touSimplifiedPeriod{
					{
						Year:               year,
						MonthStart:         time.January,
						MonthEnd:           time.December,
						OtherDollarsPerKWH: rs2027DollarsPerKWH,
						OtherDescription:   "TECO RS Tier 1 Base Rate",
					},
				})
				periods = append(periods, clipTECOPeriods(fullYear, yearStart, yearEnd)...)
			}

		case "teco_rsvp1":
			holidays := getTECOHolidays(year)
			if year <= 2026 {
				stormEnd := time.Date(year, time.August, 1, 0, 0, 0, 0, etLocation)
				janJul := tecoRSVP1YearPeriods(
					year,
					holidays,
					rsvp1P1JanJul2026DollarsPerKWH,
					rsvp1P2JanJul2026DollarsPerKWH,
					rsvp1P3JanJul2026DollarsPerKWH,
					"Storm Surcharge",
				)
				augDec := tecoRSVP1YearPeriods(
					year,
					holidays,
					rsvp1P1AugDec2026DollarsPerKWH,
					rsvp1P2AugDec2026DollarsPerKWH,
					rsvp1P3AugDec2026DollarsPerKWH,
					"",
				)
				periods = append(periods, clipTECOPeriods(janJul, yearStart, stormEnd)...)
				periods = append(periods, clipTECOPeriods(augDec, stormEnd, yearEnd)...)
			} else {
				fullYear := tecoRSVP1YearPeriods(
					year,
					holidays,
					rsvp1P12027DollarsPerKWH,
					rsvp1P22027DollarsPerKWH,
					rsvp1P32027DollarsPerKWH,
					"",
				)
				periods = append(periods, clipTECOPeriods(fullYear, yearStart, yearEnd)...)
			}
		}
	}

	return periods
}

// tecoUtilityInfo returns the metadata and residential rate plans for Tampa Electric (TECO).
func tecoUtilityInfo() types.UtilityProviderInfo {
	tecoOptions := []types.UtilityRateOption{
		{
			Field:       "netMeteringCredits",
			Name:        "Net Metering",
			Type:        types.UtilityOptionTypeSwitch,
			Description: "Tampa Electric Schedule NM-1 net metering tracks energy exports as kWh 1:1 credits.",
			Default:     true,
			Hidden:      true,
		},
	}

	return types.UtilityProviderInfo{
		ID:   "teco",
		Name: "Tampa Electric (TECO)",
		Rates: []types.UtilityRateInfo{
			{
				ID:      "teco_rs",
				Name:    "Residential Service (RS)",
				Options: tecoOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return tecoPeriods("teco_rs", []int{2026, 2027}), nil
				},
			},
			{
				ID:      "teco_rsvp1",
				Name:    "Residential Variable Pricing (RSVP-1 / Energy Planner)",
				Options: tecoOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return tecoPeriods("teco_rsvp1", []int{2026, 2027}), nil
				},
			},
		},
	}
}
