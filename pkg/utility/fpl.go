package utility

// Tariff Audit Metadata
// - Provider(s): fpl (Florida Power & Light (FPL))
// - Official Sources:
//   - https://www.fpl.com/rates.html (FPL Residential Electric Rates & Tariffs)
//   - https://www.fpl.com/rates/pdf/electric-tariff-section8.pdf (FPL Electric Tariff Section 8: Sheets 8.030, 8.031, 8.201, and 8.203 — 2026 RS-1 & RTR-1 baseline)
//   - https://www.floridapsc.com/pscfiles/library/filings/2026/04109-2026/04109-2026.pdf (Seventh Revised Sheet No. 8.030.7, DN 04109-2026, Docket 20240149-EI — September 2026 -$0.00797/kWh storm refund)
//   - https://www.fpl.com/content/dam/fplgp/us/en/rates/pdf/Jan-2027-residential.pdf (FPL Residential Rates and Clauses Approved January 2027, Form 26-4347)
//   - https://www.floridapsc.com/pscfiles/library/filings/2026/00561-2026/00561-2026.pdf (Final Order PSC-2026-0022-S-EI, Docket 20250011-EI — 2027 base rate settlement)
//   - https://www.floridapsc.com/pscfiles/library/filings/2026/06140-2026/06140-2026.pdf (Exhibit EJA-3, DN 06140-2026 — 2027 RS-1 & RTR-1 base energy charges)
//   - https://www.floridapsc.com/pscfiles/library/filings/2026/07101-2026/07101-2026.pdf (Final Order PSC-2026-0349-FOF-EI — 2027 SPPCRC $0.01088/kWh)
//   - https://www.floridapsc.com/pscfiles/library/filings/2026/07950-2026/07950-2026.pdf (Final Order PSC-2026-0407-FOF-EI — 2027 ECRC $0.00320/kWh)
//   - https://www.floridapsc.com/pscfiles/library/filings/2026/08045-2026/08045-2026.pdf (Final Order PSC-2026-0427-FOF-EG — 2027 ECCR $0.00130/kWh)
//   - https://www.floridapsc.com/pscfiles/library/filings/2026/08216-2026/08216-2026.pdf (Docket 20260001-EI Transcript Vol. 2, DN 08216-2026 — 2027 fuel, $0.00049/kWh capacity, & SoBRA steps)
//   - https://www.floridapsc.com/pscfiles/library/filings/2026/07630-2026/07630-2026.pdf (Exhibits EJA-8 through EJA-10, DN 07630-2026 — 2027 SoBRA Tranche A & Tranche B schedules)
//   - https://www.floridapsc.com/pscfiles/library/filings/2026/08139-2026/08139-2026.pdf (FPSC Vote Sheet Item 5, DN 08139-2026, Docket 20260159-EI — 2027 $0.00348/kWh interim storm surcharge)
// - Effective Window: 2026-01-01 through 2027-12-31 (2026 baseline w/ Sep 2026 storm refund; 2027 Jan, Feb-Jul SoBRA Tranche A, & Aug-Dec SoBRA Tranche B carried forward when year > 2027)
// - Revision Cadence: Annual (Jan 1 FPSC Fuel, Clause, & Base Step Reset) + Scheduled SoBRA Tranches & Periodic Storm Surcharges/Refunds
// - Next Audit Due: 2027-10-01 (Check 2028 FPSC fuel, capacity, ECCR, ECRC, SPPCRC, and storm clause dockets)
// - Last Verified: 2026-12-05
// - Modeling Notes: Assumes Tier 1 (<=1,000 kWh/month) residential volumetric energy charges on RS-1 and RTR-1; excludes fixed monthly customer charges and the de minimis flat Transition Rider Adjustment (-$0.00040/kWh FPL / +$0.00421/kWh legacy Gulf); 1:1 net metering credits.

import (
	"math"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
)

// roundFPLDollarsPerKWH rounds per-kWh tariff sums to 5 decimal places ($0.00001/kWh).
func roundFPLDollarsPerKWH(valDollarsPerKWH float64) float64 {
	return math.Round(valDollarsPerKWH*1e5) / 1e5
}

// shiftFPLWeekendHoliday shifts a holiday to Friday if it falls on a Saturday,
// or to Monday if it falls on a Sunday.
func shiftFPLWeekendHoliday(t time.Time) time.Time {
	switch t.Weekday() {
	case time.Saturday:
		return t.AddDate(0, 0, -1)
	case time.Sunday:
		return t.AddDate(0, 0, 1)
	default:
		return t
	}
}

// getFPLHolidays returns FPL's holiday calendar.
// The holidays are: New Year's Day, Memorial Day, Independence Day, Labor Day, Thanksgiving Day, Christmas Day.
func getFPLHolidays(year int) []string {
	holidays := []time.Time{
		shiftFPLWeekendHoliday(newYearsDay(year)),
		memorialDay(year),
		shiftFPLWeekendHoliday(independenceDay(year)),
		laborDay(year),
		thanksgivingDay(year),
		shiftFPLWeekendHoliday(christmasDay(year)),
		shiftFPLWeekendHoliday(newYearsDay(year + 1)),
	}

	return formatHolidays(holidays, year)
}

// fplRTR1SpanPeriods builds contiguous non-wrapping (monthStart <= monthEnd)
// holiday and regular TOU periods for a single FPL RTR-1 season span.
func fplRTR1SpanPeriods(
	year int,
	monthStart, monthEnd time.Month,
	isSummer bool,
	holidays []string,
	onPeakDollarsPerKWH, offPeakDollarsPerKWH float64,
	label string,
) []touSimplifiedPeriod {
	var onPeakHours []types.UtilityHourPeriod
	if isSummer {
		// Summer Rating Periods (April 1 through October 31):
		//   On-Peak: Weekdays 12 noon - 9 p.m. ET, excluding major holidays.
		onPeakHours = []types.UtilityHourPeriod{{HourStart: 12, HourEnd: 21}}
	} else {
		// Winter Rating Periods (November 1 through March 31):
		//   On-Peak: Weekdays 6 a.m. - 10 a.m. ET AND 6 p.m. - 10 p.m. ET, excluding major holidays.
		onPeakHours = []types.UtilityHourPeriod{
			{HourStart: 6, HourEnd: 10},
			{HourStart: 18, HourEnd: 22},
		}
	}

	holidayPeriod := touSimplifiedPeriod{
		Year:               year,
		MonthStart:         monthStart,
		MonthEnd:           monthEnd,
		SpecificDates:      holidays,
		OtherName:          "Off-Peak",
		OtherDollarsPerKWH: offPeakDollarsPerKWH,
		OtherDescription:   "FPL RTR-1 " + label + " Holiday Off-Peak",
	}
	regularPeriod := touSimplifiedPeriod{
		Year:             year,
		MonthStart:       monthStart,
		MonthEnd:         monthEnd,
		SpecificDates:    holidays,
		SpecificDatesNot: true,
		HoursAndDays: []touSimplifiedHoursAndDays{
			{
				Name:          "On-Peak",
				Hours:         onPeakHours,
				Weekday:       true,
				DollarsPerKWH: onPeakDollarsPerKWH,
				Description:   "FPL RTR-1 " + label + " Weekday On-Peak",
			},
		},
		OtherName:          "Off-Peak",
		OtherDollarsPerKWH: offPeakDollarsPerKWH,
		OtherDescription:   "FPL RTR-1 " + label + " Off-Peak",
	}

	return []touSimplifiedPeriod{holidayPeriod, regularPeriod}
}

// fplPeriods generates the pricing periods for FPL Florida Power & Light.
func fplPeriods(plan string, options types.UtilityRateOptions, years []int) []types.UtilityFeesPeriod {
	var periods []types.UtilityFeesPeriod

	// --- 2026 Tariff Constants (Section 8 Sheets 8.030, 8.031, 8.201, 8.203) ---
	// Tier 1 (<= 1,000 kWh/month):
	//   Base Energy Charge: 7.865 ¢/kWh = $0.07865/kWh
	//   Base Levelized Fuel Charge: 2.893 ¢/kWh = $0.02893/kWh
	//   Flat Clauses: ECCR ($0.00148) + Capacity ($0.00052) + ECRC ($0.00345) + SPPCRC ($0.00995) = $0.01540/kWh
	//   RTR-1 Base Energy Adjustment: On-Peak +$0.14410/kWh, Off-Peak -$0.06157/kWh
	//   RTR-1 Fuel Adjustment: On-Peak +$0.00226/kWh, Off-Peak -$0.00098/kWh
	//   Transition Rider Adjustment ignored (flat de minimis credit/charge).
	const (
		baseEnergy2026DollarsPerKWH      = 0.07865
		baseFuel2026DollarsPerKWH        = 0.02893
		flatAdjustments2026DollarsPerKWH = 0.00148 + 0.00052 + 0.00345 + 0.00995
		transitionDollarsPerKWH          = 0.0

		rtr1OnPeakBaseAdj2026DollarsPerKWH  = 0.14410
		rtr1OffPeakBaseAdj2026DollarsPerKWH = -0.06157
		rtr1OnPeakFuelAdj2026DollarsPerKWH  = 0.00226
		rtr1OffPeakFuelAdj2026DollarsPerKWH = -0.00098

		// Seventh Revised Sheet No. 8.030.7 (DN 04109-2026, Docket 20240149-EI):
		// September 2026 Storm Restoration Recovery Refund (-0.797 ¢/kWh = -$0.00797/kWh).
		stormRefundSep2026DollarsPerKWH = -0.00797
	)

	rs12026DollarsPerKWH := roundFPLDollarsPerKWH(baseEnergy2026DollarsPerKWH + baseFuel2026DollarsPerKWH + flatAdjustments2026DollarsPerKWH + transitionDollarsPerKWH)
	rs1Sep2026DollarsPerKWH := roundFPLDollarsPerKWH(rs12026DollarsPerKWH + stormRefundSep2026DollarsPerKWH)

	rtr1OnPeak2026DollarsPerKWH := roundFPLDollarsPerKWH(
		baseEnergy2026DollarsPerKWH + rtr1OnPeakBaseAdj2026DollarsPerKWH +
			baseFuel2026DollarsPerKWH + rtr1OnPeakFuelAdj2026DollarsPerKWH +
			flatAdjustments2026DollarsPerKWH + transitionDollarsPerKWH,
	)
	rtr1OffPeak2026DollarsPerKWH := roundFPLDollarsPerKWH(
		baseEnergy2026DollarsPerKWH + rtr1OffPeakBaseAdj2026DollarsPerKWH +
			baseFuel2026DollarsPerKWH + rtr1OffPeakFuelAdj2026DollarsPerKWH +
			flatAdjustments2026DollarsPerKWH + transitionDollarsPerKWH,
	)
	rtr1OnPeakSep2026DollarsPerKWH := roundFPLDollarsPerKWH(rtr1OnPeak2026DollarsPerKWH + stormRefundSep2026DollarsPerKWH)
	rtr1OffPeakSep2026DollarsPerKWH := roundFPLDollarsPerKWH(rtr1OffPeak2026DollarsPerKWH + stormRefundSep2026DollarsPerKWH)

	// --- 2027 Finalized FPSC Tariff Constants ---
	// Base Energy (Order PSC-2026-0022-S-EI / DN 06140-2026):
	//   RS-1 Base Energy (Tier 1 <= 1,000 kWh): $0.08391/kWh
	//   RTR-1 Base Energy Adjustment: On-Peak +$0.15339/kWh, Off-Peak -$0.06554/kWh
	// 2027 Clauses ($0.01587/kWh):
	//   SPPCRC (PSC-2026-0349-FOF-EI): $0.01088/kWh
	//   ECRC (PSC-2026-0407-FOF-EI): $0.00320/kWh
	//   ECCR (PSC-2026-0427-FOF-EG): $0.00130/kWh
	//   Capacity (Docket 20260001-EI, DN 08216-2026): $0.00049/kWh
	// 2027 Interim Storm Surcharge (Docket 20260159-EI, DN 08139-2026): $0.00348/kWh
	// Total 2027 Flat Adjustments: $0.01587 + $0.00348 = $0.01935/kWh
	const (
		baseEnergy2027DollarsPerKWH         = 0.08391
		rtr1OnPeakBaseAdj2027DollarsPerKWH  = 0.15339
		rtr1OffPeakBaseAdj2027DollarsPerKWH = -0.06554

		sppCrc2027DollarsPerKWH          = 0.01088
		ecrc2027DollarsPerKWH            = 0.00320
		eccr2027DollarsPerKWH            = 0.00130
		capacity2027DollarsPerKWH        = 0.00049
		clauses2027DollarsPerKWH         = sppCrc2027DollarsPerKWH + ecrc2027DollarsPerKWH + eccr2027DollarsPerKWH + capacity2027DollarsPerKWH
		stormSurcharge2027DollarsPerKWH  = 0.00348
		flatAdjustments2027DollarsPerKWH = clauses2027DollarsPerKWH + stormSurcharge2027DollarsPerKWH

		// January 2027 fuel charges (FPL Jan 2027 Schedule Form 26-4347 & DN 08216-2026):
		//   RS-1 Fuel: $0.02375/kWh -> RS-1 total $0.12701/kWh
		//   RTR-1 Fuel Adj: On-Peak +$0.00155/kWh ($0.28195/kWh), Off-Peak -$0.00067/kWh ($0.06080/kWh)
		rs1FuelJan2027DollarsPerKWH            = 0.02375
		rtr1OnPeakFuelAdjJan2027DollarsPerKWH  = 0.00155
		rtr1OffPeakFuelAdjJan2027DollarsPerKWH = -0.00067

		// Net 2027 SoBRA base + fuel step deltas vs. January 2027 (DN 08216-2026 & Exhibits EJA-8..EJA-10 DN 07630-2026):
		//   Tranche A (Feb 1 - Jul 31, 2027): RS-1 $0.12739/kWh, RTR-1 $0.28345/$0.06071/kWh
		//   Tranche B (Aug 1 - Dec 31, 2027): RS-1 $0.12778/kWh, RTR-1 $0.28491/$0.06063/kWh
		rs1SobraTrancheADeltaDollarsPerKWH         = 0.00038
		rtr1OnPeakSobraTrancheADeltaDollarsPerKWH  = 0.00150
		rtr1OffPeakSobraTrancheADeltaDollarsPerKWH = -0.00009

		rs1SobraTrancheBDeltaDollarsPerKWH         = 0.00077
		rtr1OnPeakSobraTrancheBDeltaDollarsPerKWH  = 0.00296
		rtr1OffPeakSobraTrancheBDeltaDollarsPerKWH = -0.00017
	)

	rs1Jan2027DollarsPerKWH := roundFPLDollarsPerKWH(baseEnergy2027DollarsPerKWH + rs1FuelJan2027DollarsPerKWH + flatAdjustments2027DollarsPerKWH)
	rs1TrancheA2027DollarsPerKWH := roundFPLDollarsPerKWH(rs1Jan2027DollarsPerKWH + rs1SobraTrancheADeltaDollarsPerKWH)
	rs1TrancheB2027DollarsPerKWH := roundFPLDollarsPerKWH(rs1Jan2027DollarsPerKWH + rs1SobraTrancheBDeltaDollarsPerKWH)

	rtr1OnPeakJan2027DollarsPerKWH := roundFPLDollarsPerKWH(
		baseEnergy2027DollarsPerKWH + rtr1OnPeakBaseAdj2027DollarsPerKWH +
			rs1FuelJan2027DollarsPerKWH + rtr1OnPeakFuelAdjJan2027DollarsPerKWH +
			flatAdjustments2027DollarsPerKWH,
	)
	rtr1OffPeakJan2027DollarsPerKWH := roundFPLDollarsPerKWH(
		baseEnergy2027DollarsPerKWH + rtr1OffPeakBaseAdj2027DollarsPerKWH +
			rs1FuelJan2027DollarsPerKWH + rtr1OffPeakFuelAdjJan2027DollarsPerKWH +
			flatAdjustments2027DollarsPerKWH,
	)
	rtr1OnPeakTrancheA2027DollarsPerKWH := roundFPLDollarsPerKWH(rtr1OnPeakJan2027DollarsPerKWH + rtr1OnPeakSobraTrancheADeltaDollarsPerKWH)
	rtr1OffPeakTrancheA2027DollarsPerKWH := roundFPLDollarsPerKWH(rtr1OffPeakJan2027DollarsPerKWH + rtr1OffPeakSobraTrancheADeltaDollarsPerKWH)
	rtr1OnPeakTrancheB2027DollarsPerKWH := roundFPLDollarsPerKWH(rtr1OnPeakJan2027DollarsPerKWH + rtr1OnPeakSobraTrancheBDeltaDollarsPerKWH)
	rtr1OffPeakTrancheB2027DollarsPerKWH := roundFPLDollarsPerKWH(rtr1OffPeakJan2027DollarsPerKWH + rtr1OffPeakSobraTrancheBDeltaDollarsPerKWH)

	for _, year := range years {
		holidays := getFPLHolidays(year)

		switch plan {
		case "fpl_rs1":
			// RS-1: Flat residential rate (OtherName intentionally empty so GetPeriods returns empty).
			switch {
			case year <= 2026:
				periods = append(periods, buildPeriods(etLocation, []touSimplifiedPeriod{
					{
						Year:               year,
						MonthStart:         time.January,
						MonthEnd:           time.August,
						OtherDollarsPerKWH: rs12026DollarsPerKWH,
						OtherDescription:   "FPL RS-1 Base Rate",
					},
					{
						Year:               year,
						MonthStart:         time.September,
						MonthEnd:           time.September,
						OtherDollarsPerKWH: rs1Sep2026DollarsPerKWH,
						OtherDescription:   "FPL RS-1 Base Rate (Storm Refund)",
					},
					{
						Year:               year,
						MonthStart:         time.October,
						MonthEnd:           time.December,
						OtherDollarsPerKWH: rs12026DollarsPerKWH,
						OtherDescription:   "FPL RS-1 Base Rate",
					},
				})...)
			case year == 2027:
				periods = append(periods, buildPeriods(etLocation, []touSimplifiedPeriod{
					{
						Year:               year,
						MonthStart:         time.January,
						MonthEnd:           time.January,
						OtherDollarsPerKWH: rs1Jan2027DollarsPerKWH,
						OtherDescription:   "FPL RS-1 Base Rate (Jan 2027)",
					},
					{
						Year:               year,
						MonthStart:         time.February,
						MonthEnd:           time.July,
						OtherDollarsPerKWH: rs1TrancheA2027DollarsPerKWH,
						OtherDescription:   "FPL RS-1 Base Rate (2027 SoBRA Tranche A)",
					},
					{
						Year:               year,
						MonthStart:         time.August,
						MonthEnd:           time.December,
						OtherDollarsPerKWH: rs1TrancheB2027DollarsPerKWH,
						OtherDescription:   "FPL RS-1 Base Rate (2027 SoBRA Tranche B)",
					},
				})...)
			default:
				// Carry 2027 SoBRA Tranche B rates forward when year > 2027.
				periods = append(periods, buildPeriods(etLocation, []touSimplifiedPeriod{
					{
						Year:               year,
						MonthStart:         time.January,
						MonthEnd:           time.December,
						OtherDollarsPerKWH: rs1TrancheB2027DollarsPerKWH,
						OtherDescription:   "FPL RS-1 Base Rate (SoBRA Tranche B Carry-Forward)",
					},
				})...)
			}

		case "fpl_rtr1":
			// RTR-1: Residential Time of Use Rider partitioned into contiguous
			// non-wrapping month spans (MonthStart <= MonthEnd) per rate window and season.
			var simplified []touSimplifiedPeriod
			switch {
			case year <= 2026:
				simplified = append(simplified, fplRTR1SpanPeriods(year, time.January, time.March, false, holidays, rtr1OnPeak2026DollarsPerKWH, rtr1OffPeak2026DollarsPerKWH, "Winter")...)
				simplified = append(simplified, fplRTR1SpanPeriods(year, time.April, time.August, true, holidays, rtr1OnPeak2026DollarsPerKWH, rtr1OffPeak2026DollarsPerKWH, "Summer")...)
				simplified = append(simplified, fplRTR1SpanPeriods(year, time.September, time.September, true, holidays, rtr1OnPeakSep2026DollarsPerKWH, rtr1OffPeakSep2026DollarsPerKWH, "Summer (Storm Refund)")...)
				simplified = append(simplified, fplRTR1SpanPeriods(year, time.October, time.October, true, holidays, rtr1OnPeak2026DollarsPerKWH, rtr1OffPeak2026DollarsPerKWH, "Summer")...)
				simplified = append(simplified, fplRTR1SpanPeriods(year, time.November, time.December, false, holidays, rtr1OnPeak2026DollarsPerKWH, rtr1OffPeak2026DollarsPerKWH, "Winter")...)
			case year == 2027:
				simplified = append(simplified, fplRTR1SpanPeriods(year, time.January, time.January, false, holidays, rtr1OnPeakJan2027DollarsPerKWH, rtr1OffPeakJan2027DollarsPerKWH, "Winter (Jan 2027)")...)
				simplified = append(simplified, fplRTR1SpanPeriods(year, time.February, time.March, false, holidays, rtr1OnPeakTrancheA2027DollarsPerKWH, rtr1OffPeakTrancheA2027DollarsPerKWH, "Winter (SoBRA Tranche A)")...)
				simplified = append(simplified, fplRTR1SpanPeriods(year, time.April, time.July, true, holidays, rtr1OnPeakTrancheA2027DollarsPerKWH, rtr1OffPeakTrancheA2027DollarsPerKWH, "Summer (SoBRA Tranche A)")...)
				simplified = append(simplified, fplRTR1SpanPeriods(year, time.August, time.October, true, holidays, rtr1OnPeakTrancheB2027DollarsPerKWH, rtr1OffPeakTrancheB2027DollarsPerKWH, "Summer (SoBRA Tranche B)")...)
				simplified = append(simplified, fplRTR1SpanPeriods(year, time.November, time.December, false, holidays, rtr1OnPeakTrancheB2027DollarsPerKWH, rtr1OffPeakTrancheB2027DollarsPerKWH, "Winter (SoBRA Tranche B)")...)
			default:
				// Carry 2027 SoBRA Tranche B rates forward when year > 2027.
				simplified = append(simplified, fplRTR1SpanPeriods(year, time.January, time.March, false, holidays, rtr1OnPeakTrancheB2027DollarsPerKWH, rtr1OffPeakTrancheB2027DollarsPerKWH, "Winter (SoBRA Tranche B Carry-Forward)")...)
				simplified = append(simplified, fplRTR1SpanPeriods(year, time.April, time.October, true, holidays, rtr1OnPeakTrancheB2027DollarsPerKWH, rtr1OffPeakTrancheB2027DollarsPerKWH, "Summer (SoBRA Tranche B Carry-Forward)")...)
				simplified = append(simplified, fplRTR1SpanPeriods(year, time.November, time.December, false, holidays, rtr1OnPeakTrancheB2027DollarsPerKWH, rtr1OffPeakTrancheB2027DollarsPerKWH, "Winter (SoBRA Tranche B Carry-Forward)")...)
			}
			periods = append(periods, buildPeriods(etLocation, simplified)...)
		}
	}

	return periods
}

// fplUtilityInfo returns the metadata and rates for Florida Power & Light.
func fplUtilityInfo() types.UtilityProviderInfo {
	fplOptions := []types.UtilityRateOption{
		{
			Field:       "netMeteringCredits",
			Name:        "Net Metering",
			Type:        types.UtilityOptionTypeSwitch,
			Description: "FPL net metering tracks energy exports as kWh 1:1 credits.",
			Default:     true,
			Hidden:      true,
		},
	}

	return types.UtilityProviderInfo{
		ID:   "fpl",
		Name: "Florida Power & Light (FPL)",
		Rates: []types.UtilityRateInfo{
			{
				ID:      "fpl_rs1",
				Name:    "Residential Service (RS-1)",
				Options: fplOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return fplPeriods("fpl_rs1", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "fpl_rtr1",
				Name:    "Residential Time of Use Rider (RTR-1)",
				Options: fplOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return fplPeriods("fpl_rtr1", opts, []int{2026, 2027}), nil
				},
			},
		},
	}
}
