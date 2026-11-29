package utility

// Tariff Audit Metadata
// - Provider(s): pepco_dc (Pepco (DC))
// - Official Sources:
//   - Pepco District of Columbia Current Tariffs Portal: https://www.pepco.com/my-account/my-dashboard/rates-tariffs/district-of-columbia/current-tariffs
//   - Pepco Electricity--P.S.C. of D.C. No. 1 Tariff Book (effective October 1, 2026): https://www.pepco.com/cdn/assets/v3/assets/bltbb7c204688a1a6a8/blt1592c0ff5185f738/6ae4c0f1649b08a6166fb854/Pepco_DC_Current_Tariff_as_of_October_1_2026_v01.pdf?branch=prod_alias
//   - Pepco DC Applicable Surcharges (dated October 13, 2026): https://www.pepco.com/cdn/assets/v3/assets/bltbb7c204688a1a6a8/bltc885fc58885f93bd/6acfcdafb39d884ac14920cd/DC_Applicable_Surcharges_for_Web_10.13.2026_.pdf?branch=prod_alias
//   - DCPSC Electric Bill Calculator: https://dcpsc.org/Utility-Information/Electric/Electric-Bill-Calculator.aspx
//   - DCPSC Standard Offer Service (SOS) Rates & Deferral Notice: https://dcpsc.org/Utility-Information/Electric/Electricity-Standard-Offer-Service-(SOS)-Rates.aspx
//   - Formal Case No. 1017 Order No. 22869 SOS Compliance Filing (May 27, 2026, effective July 1, 2026): https://edocket.dcpsc.org/apis/api/Filing/download?attachId=243515&guidFileName=d0b8b55c-6de8-4346-a7f8-8bfcf7b1daef.pdf
//   - Formal Case No. 1017 Retail Transmission Compliance Filing (November 4, 2026, effective December 1, 2026): https://edocket.dcpsc.org/apis/api/Filing/download?attachId=252675&guidFileName=f8c4a1e8-14c0-48b7-8ad4-131274b258ea.pdf
// - Effective Window: 2025-01-01 through 2028-12-31 (2025 baseline preserved; 2026-01-01 to 2026-06-01 Winter SOS, 2026-06-01 to 2026-07-01 June SOS deferral, 2026-07-01 Order No. 22869 SOS, and 2026-12-01 Retail Transmission reduction carried through 2028-12-31 until superseded)
// - Revision Cadence: Semi-Annual / Periodic (Jun 1 DCPSC SOS reset, annual FC 1017 retail transmission updates, and periodic DCPSC surcharge/MYP adjustments)
// - Next Audit Due: 2027-02-01 (Check early-2027 DCPSC MYP distribution/surcharge filings and Summer 2027 SOS procurement order)
// - Last Verified: 2026-11-28
// - Modeling Notes: Models Schedule R and Schedule R-PIV Tier 1 volumetric distribution (<= 400 kWh/mo at $0.01982/kWh and -$0.00047/kWh Tier 1 EDIT credit), retail transmission in excess of 30 kWh ($0.01924/kWh through Nov 2026; $0.01837/kWh eff. Dec 1, 2026), residential SOS PCA ($0.00316/kWh), and uniform $0.0181612/kWh District surcharges across 2026-2028 (omitting a de minimis $0.00030/kWh Oct 1, 2026 step); preserves 2025 schedules unchanged; excludes fixed monthly customer charges; 1:1 monthly kWh net metering under Rider NEM.

import (
	"time"

	"github.com/raterudder/raterudder/pkg/types"
)

// Pepco DC Distribution, Transmission, PCA, and Surcharge Components ($/kWh)
const (
	// Distribution Volumetric Charge (Schedule R & R-PIV Tier 1 - first 400 kWh)
	pepcoDCDistributionFirst400DollarsPerKWH = 0.01982
	// Retail Transmission Service Charges (volumetric in excess of 30 kWh)
	pepcoDCTransmissionPreDec2026DollarsPerKWH = 0.01924
	pepcoDCTransmissionDec2026DollarsPerKWH    = 0.01837
	// Procurement Cost Adjustment (SOS residential)
	pepcoDCPCADollarsPerKWH = 0.00316

	// Mandatory District Surcharges (October 2026 Applicable Surcharges & DCPSC Calculator)
	pepcoDCDTDollarsPerKWH   = 0.00700   // Delivery Tax
	pepcoDCMESFDollarsPerKWH = 0.005544  // Master / Mayor's Energy / Municipal Surcharge (MESF)
	pepcoDCPSOSDollarsPerKWH = 0.00235   // Public Space Occupancy Surcharge
	pepcoDCSETFDollarsPerKWH = 0.001666  // Sustainable Energy Trust Fund
	pepcoDCRADSDollarsPerKWH = 0.001155  // Residential Aid Discount Surcharge
	pepcoDCUPCDollarsPerKWH  = 0.00055   // Underground Project Charge
	pepcoDCEATFDollarsPerKWH = 0.0002322 // Energy Assistance Trust Fund
	pepcoDCBSADollarsPerKWH  = 0.000134  // Bill Stabilization Adjustment
	pepcoDCEDITDollarsPerKWH = -0.00047  // Excess Deferred Income Tax Credit (Tier 1 <= 400 kWh)

	pepcoDCSurchargesDollarsPerKWH = pepcoDCDTDollarsPerKWH +
		pepcoDCMESFDollarsPerKWH +
		pepcoDCPSOSDollarsPerKWH +
		pepcoDCSETFDollarsPerKWH +
		pepcoDCRADSDollarsPerKWH +
		pepcoDCUPCDollarsPerKWH +
		pepcoDCEATFDollarsPerKWH +
		pepcoDCBSADollarsPerKWH +
		pepcoDCEDITDollarsPerKWH // = 0.0181612
)

// Combined non-generation and surcharge rates ($/kWh)
const (
	// Preserved 2025 baseline non-generation rate (omitting District surcharges)
	pepcoDC2025NonGenDollarsPerKWH = pepcoDCDistributionFirst400DollarsPerKWH +
		pepcoDCTransmissionPreDec2026DollarsPerKWH +
		pepcoDCPCADollarsPerKWH // = 0.04222

	// Jan 1, 2026 - Nov 30, 2026 non-generation + District surcharges ($0.01924/kWh transmission)
	pepcoDCPreDec2026NonGenDollarsPerKWH = pepcoDCDistributionFirst400DollarsPerKWH +
		pepcoDCTransmissionPreDec2026DollarsPerKWH +
		pepcoDCPCADollarsPerKWH +
		pepcoDCSurchargesDollarsPerKWH // = 0.0603812

	// Effective Dec 1, 2026 through 2028 non-generation + District surcharges ($0.01837/kWh transmission)
	pepcoDCDec2026NonGenDollarsPerKWH = pepcoDCDistributionFirst400DollarsPerKWH +
		pepcoDCTransmissionDec2026DollarsPerKWH +
		pepcoDCPCADollarsPerKWH +
		pepcoDCSurchargesDollarsPerKWH // = 0.0595112
)

// SOS Generation & Administrative Charges ($/kWh)
const (
	// SOS Administrative Charges
	pepcoDC2025GenAdminDollarsPerKWH       = 0.00470 // Preserved 2025 baseline Admin
	pepcoDCGenAdminPreJul2026DollarsPerKWH = 0.00320 // Jan 1, 2026 - Jun 30, 2026 Admin
	pepcoDCGenAdminDollarsPerKWH           = 0.00440 // Effective Jul 1, 2026 (Order No. 22869) Admin

	// Pre-July 2026 SOS Generation: January - May 2026 (Winter 2025-2026 SOS)
	pepcoDCRGenJanMay2026DollarsPerKWH           = 0.13597
	pepcoDCRPIVGenJanMay2026OnPeakDollarsPerKWH  = 0.28781
	pepcoDCRPIVGenJanMay2026OffPeakDollarsPerKWH = 0.09354

	// Pre-July 2026 SOS Generation: June 2026 (One-month SOS deferral to July 1, 2026)
	pepcoDCRGenJun2026DollarsPerKWH           = 0.12800
	pepcoDCRPIVGenJun2026OnPeakDollarsPerKWH  = 0.22136
	pepcoDCRPIVGenJun2026OffPeakDollarsPerKWH = 0.09004

	// Order No. 22869 SOS Generation (effective July 1, 2026, and preserved 2025 baseline SOS)
	// Schedule R (Residential Flat)
	pepcoDCRGenSummerDollarsPerKWH = 0.14238
	pepcoDCRGenWinterDollarsPerKWH = 0.14795

	// Schedule R-PIV (Plug-In Vehicle TOU)
	pepcoDCRPIVGenSummerOnPeakDollarsPerKWH  = 0.24622
	pepcoDCRPIVGenSummerOffPeakDollarsPerKWH = 0.10015
	pepcoDCRPIVGenWinterOnPeakDollarsPerKWH  = 0.31318
	pepcoDCRPIVGenWinterOffPeakDollarsPerKWH = 0.10178
)

func shiftPepcoWeekendHoliday(t time.Time) time.Time {
	if t.Weekday() == time.Saturday {
		return t.AddDate(0, 0, -1)
	}
	if t.Weekday() == time.Sunday {
		return t.AddDate(0, 0, 1)
	}
	return t
}

func getPepcoDCHolidays(year int) []string {
	holidays := []time.Time{
		shiftPepcoWeekendHoliday(newYearsDay(year)),
		martinLutherKingDay(year),
		presidentsDay(year),
		memorialDay(year),
		shiftPepcoWeekendHoliday(juneteenth(year)),
		shiftPepcoWeekendHoliday(independenceDay(year)),
		laborDay(year),
		columbusDay(year),
		shiftPepcoWeekendHoliday(veteransDay(year)),
		thanksgivingDay(year),
		shiftPepcoWeekendHoliday(christmasDay(year)),
		shiftPepcoWeekendHoliday(newYearsDay(year + 1)),
	}
	return formatHolidays(holidays, year)
}

func buildPepcoDCRPIVPeriods(
	year int,
	startMonth, endMonth time.Month,
	holidays []string,
	onPeakDollarsPerKWH, offPeakDollarsPerKWH float64,
	descOn, descOff string,
) []touSimplifiedPeriod {
	return []touSimplifiedPeriod{
		// 1. Weekdays (except holidays)
		{
			Year:             year,
			MonthStart:       startMonth,
			MonthEnd:         endMonth,
			SpecificDates:    holidays,
			SpecificDatesNot: true,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Name:          "On-Peak",
					Hours:         []types.UtilityHourPeriod{{HourStart: 12, HourEnd: 20}},
					Weekday:       true,
					DollarsPerKWH: onPeakDollarsPerKWH,
					Description:   descOn,
				},
				{
					Name:          "Off-Peak",
					Hours:         []types.UtilityHourPeriod{{HourStart: 0, HourEnd: 12}, {HourStart: 20, HourEnd: 24}},
					Weekday:       true,
					DollarsPerKWH: offPeakDollarsPerKWH,
					Description:   descOff,
				},
			},
		},
		// 2. Weekends (Saturdays/Sundays)
		{
			Year:       year,
			MonthStart: startMonth,
			MonthEnd:   endMonth,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Name:          "Off-Peak",
					Hours:         []types.UtilityHourPeriod{{HourStart: 0, HourEnd: 24}},
					Weekend:       true,
					DollarsPerKWH: offPeakDollarsPerKWH,
					Description:   descOff,
				},
			},
		},
		// 3. Holidays
		{
			Year:             year,
			MonthStart:       startMonth,
			MonthEnd:         endMonth,
			SpecificDates:    holidays,
			SpecificDatesNot: false,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Name:          "Off-Peak",
					Hours:         []types.UtilityHourPeriod{{HourStart: 0, HourEnd: 24}},
					DollarsPerKWH: offPeakDollarsPerKWH,
					Description:   descOff,
				},
			},
		},
	}
}

func pepcoDCPeriods(plan string, opts types.UtilityRateOptions, years []int) []types.UtilityFeesPeriod {
	var periods []types.UtilityFeesPeriod

	for _, year := range years {
		holidays := getPepcoDCHolidays(year)

		switch plan {
		case "pepco_dc_r":
			switch {
			case year <= 2025:
				// Preserved 2025 historical schedules (OtherName kept empty on non-TOU pepco_dc_r)
				periods = append(periods, buildPeriods(etLocation, []touSimplifiedPeriod{
					{
						Year:               year,
						MonthStart:         time.June,
						MonthEnd:           time.October,
						OtherDollarsPerKWH: pepcoDC2025NonGenDollarsPerKWH + pepcoDCRGenSummerDollarsPerKWH + pepcoDC2025GenAdminDollarsPerKWH, // = 0.18930
						OtherDescription:   "DC Rate R Summer (June-Oct)",
					},
					{
						Year:               year,
						MonthStart:         time.November,
						MonthEnd:           time.May,
						OtherDollarsPerKWH: pepcoDC2025NonGenDollarsPerKWH + pepcoDCRGenWinterDollarsPerKWH + pepcoDC2025GenAdminDollarsPerKWH, // = 0.19487
						OtherDescription:   "DC Rate R Winter (Nov-May)",
					},
				})...)

			case year == 2026:
				// Explicit non-wrapping 2026 month ranges so buildPeriods never wraps Nov/Dec into Jan
				periods = append(periods, buildPeriods(etLocation, []touSimplifiedPeriod{
					{
						Year:               year,
						MonthStart:         time.January,
						MonthEnd:           time.May,
						OtherDollarsPerKWH: pepcoDCPreDec2026NonGenDollarsPerKWH + pepcoDCRGenJanMay2026DollarsPerKWH + pepcoDCGenAdminPreJul2026DollarsPerKWH, // = 0.1995512
						OtherDescription:   "DC Rate R Winter (Jan-May 2026)",
					},
					{
						Year:               year,
						MonthStart:         time.June,
						MonthEnd:           time.June,
						OtherDollarsPerKWH: pepcoDCPreDec2026NonGenDollarsPerKWH + pepcoDCRGenJun2026DollarsPerKWH + pepcoDCGenAdminPreJul2026DollarsPerKWH, // = 0.1915812
						OtherDescription:   "DC Rate R Summer Deferral (June 2026)",
					},
					{
						Year:               year,
						MonthStart:         time.July,
						MonthEnd:           time.October,
						OtherDollarsPerKWH: pepcoDCPreDec2026NonGenDollarsPerKWH + pepcoDCRGenSummerDollarsPerKWH + pepcoDCGenAdminDollarsPerKWH, // = 0.2071612
						OtherDescription:   "DC Rate R Summer (July-Oct 2026)",
					},
					{
						Year:               year,
						MonthStart:         time.November,
						MonthEnd:           time.November,
						OtherDollarsPerKWH: pepcoDCPreDec2026NonGenDollarsPerKWH + pepcoDCRGenWinterDollarsPerKWH + pepcoDCGenAdminDollarsPerKWH, // = 0.2127312
						OtherDescription:   "DC Rate R Winter (Nov 2026)",
					},
					{
						Year:               year,
						MonthStart:         time.December,
						MonthEnd:           time.December,
						OtherDollarsPerKWH: pepcoDCDec2026NonGenDollarsPerKWH + pepcoDCRGenWinterDollarsPerKWH + pepcoDCGenAdminDollarsPerKWH, // = 0.2118612
						OtherDescription:   "DC Rate R Winter (Dec 2026)",
					},
				})...)

			default:
				// 2027-2028 schedules carrying Dec 1, 2026 transmission ($0.01837/kWh) and Order No. 22869 SOS
				periods = append(periods, buildPeriods(etLocation, []touSimplifiedPeriod{
					{
						Year:               year,
						MonthStart:         time.January,
						MonthEnd:           time.May,
						OtherDollarsPerKWH: pepcoDCDec2026NonGenDollarsPerKWH + pepcoDCRGenWinterDollarsPerKWH + pepcoDCGenAdminDollarsPerKWH, // = 0.2118612
						OtherDescription:   "DC Rate R Winter (Jan-May)",
					},
					{
						Year:               year,
						MonthStart:         time.June,
						MonthEnd:           time.October,
						OtherDollarsPerKWH: pepcoDCDec2026NonGenDollarsPerKWH + pepcoDCRGenSummerDollarsPerKWH + pepcoDCGenAdminDollarsPerKWH, // = 0.2062912
						OtherDescription:   "DC Rate R Summer (June-Oct)",
					},
					{
						Year:               year,
						MonthStart:         time.November,
						MonthEnd:           time.December,
						OtherDollarsPerKWH: pepcoDCDec2026NonGenDollarsPerKWH + pepcoDCRGenWinterDollarsPerKWH + pepcoDCGenAdminDollarsPerKWH, // = 0.2118612
						OtherDescription:   "DC Rate R Winter (Nov-Dec)",
					},
				})...)
			}

		case "pepco_dc_r_piv":
			switch {
			case year <= 2025:
				// Preserved 2025 historical schedules
				periods = append(periods, buildPeriods(etLocation, buildPepcoDCRPIVPeriods(
					year,
					time.June, time.October,
					holidays,
					pepcoDC2025NonGenDollarsPerKWH+pepcoDCRPIVGenSummerOnPeakDollarsPerKWH+pepcoDC2025GenAdminDollarsPerKWH,  // = 0.29314
					pepcoDC2025NonGenDollarsPerKWH+pepcoDCRPIVGenSummerOffPeakDollarsPerKWH+pepcoDC2025GenAdminDollarsPerKWH, // = 0.14707
					"DC Rate R-PIV Summer On-Peak",
					"DC Rate R-PIV Summer Off-Peak",
				))...)
				periods = append(periods, buildPeriods(etLocation, buildPepcoDCRPIVPeriods(
					year,
					time.November, time.May,
					holidays,
					pepcoDC2025NonGenDollarsPerKWH+pepcoDCRPIVGenWinterOnPeakDollarsPerKWH+pepcoDC2025GenAdminDollarsPerKWH,  // = 0.36010
					pepcoDC2025NonGenDollarsPerKWH+pepcoDCRPIVGenWinterOffPeakDollarsPerKWH+pepcoDC2025GenAdminDollarsPerKWH, // = 0.14870
					"DC Rate R-PIV Winter On-Peak",
					"DC Rate R-PIV Winter Off-Peak",
				))...)

			case year == 2026:
				// Explicit non-wrapping 2026 month ranges
				periods = append(periods, buildPeriods(etLocation, buildPepcoDCRPIVPeriods(
					year,
					time.January, time.May,
					holidays,
					pepcoDCPreDec2026NonGenDollarsPerKWH+pepcoDCRPIVGenJanMay2026OnPeakDollarsPerKWH+pepcoDCGenAdminPreJul2026DollarsPerKWH,  // = 0.3513912
					pepcoDCPreDec2026NonGenDollarsPerKWH+pepcoDCRPIVGenJanMay2026OffPeakDollarsPerKWH+pepcoDCGenAdminPreJul2026DollarsPerKWH, // = 0.1571212
					"DC Rate R-PIV Winter On-Peak (Jan-May 2026)",
					"DC Rate R-PIV Winter Off-Peak (Jan-May 2026)",
				))...)
				periods = append(periods, buildPeriods(etLocation, buildPepcoDCRPIVPeriods(
					year,
					time.June, time.June,
					holidays,
					pepcoDCPreDec2026NonGenDollarsPerKWH+pepcoDCRPIVGenJun2026OnPeakDollarsPerKWH+pepcoDCGenAdminPreJul2026DollarsPerKWH,  // = 0.2849412
					pepcoDCPreDec2026NonGenDollarsPerKWH+pepcoDCRPIVGenJun2026OffPeakDollarsPerKWH+pepcoDCGenAdminPreJul2026DollarsPerKWH, // = 0.1536212
					"DC Rate R-PIV Summer Deferral On-Peak (June 2026)",
					"DC Rate R-PIV Summer Deferral Off-Peak (June 2026)",
				))...)
				periods = append(periods, buildPeriods(etLocation, buildPepcoDCRPIVPeriods(
					year,
					time.July, time.October,
					holidays,
					pepcoDCPreDec2026NonGenDollarsPerKWH+pepcoDCRPIVGenSummerOnPeakDollarsPerKWH+pepcoDCGenAdminDollarsPerKWH,  // = 0.3110012
					pepcoDCPreDec2026NonGenDollarsPerKWH+pepcoDCRPIVGenSummerOffPeakDollarsPerKWH+pepcoDCGenAdminDollarsPerKWH, // = 0.1649312
					"DC Rate R-PIV Summer On-Peak (July-Oct 2026)",
					"DC Rate R-PIV Summer Off-Peak (July-Oct 2026)",
				))...)
				periods = append(periods, buildPeriods(etLocation, buildPepcoDCRPIVPeriods(
					year,
					time.November, time.November,
					holidays,
					pepcoDCPreDec2026NonGenDollarsPerKWH+pepcoDCRPIVGenWinterOnPeakDollarsPerKWH+pepcoDCGenAdminDollarsPerKWH,  // = 0.3779612
					pepcoDCPreDec2026NonGenDollarsPerKWH+pepcoDCRPIVGenWinterOffPeakDollarsPerKWH+pepcoDCGenAdminDollarsPerKWH, // = 0.1665612
					"DC Rate R-PIV Winter On-Peak (Nov 2026)",
					"DC Rate R-PIV Winter Off-Peak (Nov 2026)",
				))...)
				periods = append(periods, buildPeriods(etLocation, buildPepcoDCRPIVPeriods(
					year,
					time.December, time.December,
					holidays,
					pepcoDCDec2026NonGenDollarsPerKWH+pepcoDCRPIVGenWinterOnPeakDollarsPerKWH+pepcoDCGenAdminDollarsPerKWH,  // = 0.3770912
					pepcoDCDec2026NonGenDollarsPerKWH+pepcoDCRPIVGenWinterOffPeakDollarsPerKWH+pepcoDCGenAdminDollarsPerKWH, // = 0.1656912
					"DC Rate R-PIV Winter On-Peak (Dec 2026)",
					"DC Rate R-PIV Winter Off-Peak (Dec 2026)",
				))...)

			default:
				// 2027-2028 schedules carrying Dec 1, 2026 transmission ($0.01837/kWh) and Order No. 22869 SOS
				periods = append(periods, buildPeriods(etLocation, buildPepcoDCRPIVPeriods(
					year,
					time.January, time.May,
					holidays,
					pepcoDCDec2026NonGenDollarsPerKWH+pepcoDCRPIVGenWinterOnPeakDollarsPerKWH+pepcoDCGenAdminDollarsPerKWH,  // = 0.3770912
					pepcoDCDec2026NonGenDollarsPerKWH+pepcoDCRPIVGenWinterOffPeakDollarsPerKWH+pepcoDCGenAdminDollarsPerKWH, // = 0.1656912
					"DC Rate R-PIV Winter On-Peak",
					"DC Rate R-PIV Winter Off-Peak",
				))...)
				periods = append(periods, buildPeriods(etLocation, buildPepcoDCRPIVPeriods(
					year,
					time.June, time.October,
					holidays,
					pepcoDCDec2026NonGenDollarsPerKWH+pepcoDCRPIVGenSummerOnPeakDollarsPerKWH+pepcoDCGenAdminDollarsPerKWH,  // = 0.3101312
					pepcoDCDec2026NonGenDollarsPerKWH+pepcoDCRPIVGenSummerOffPeakDollarsPerKWH+pepcoDCGenAdminDollarsPerKWH, // = 0.1640612
					"DC Rate R-PIV Summer On-Peak",
					"DC Rate R-PIV Summer Off-Peak",
				))...)
				periods = append(periods, buildPeriods(etLocation, buildPepcoDCRPIVPeriods(
					year,
					time.November, time.December,
					holidays,
					pepcoDCDec2026NonGenDollarsPerKWH+pepcoDCRPIVGenWinterOnPeakDollarsPerKWH+pepcoDCGenAdminDollarsPerKWH,  // = 0.3770912
					pepcoDCDec2026NonGenDollarsPerKWH+pepcoDCRPIVGenWinterOffPeakDollarsPerKWH+pepcoDCGenAdminDollarsPerKWH, // = 0.1656912
					"DC Rate R-PIV Winter On-Peak",
					"DC Rate R-PIV Winter Off-Peak",
				))...)
			}
		}
	}

	return periods
}

func pepcoDCUtilityInfo() types.UtilityProviderInfo {
	pepcoOptions := []types.UtilityRateOption{
		{
			Field:       "netMeteringCredits",
			Name:        "Net Metering",
			Type:        types.UtilityOptionTypeSwitch,
			Description: "District of Columbia Net Metering tracks energy exports as kWh 1:1 credits.",
			Default:     true,
			Hidden:      true,
		},
	}

	return types.UtilityProviderInfo{
		ID:   "pepco_dc",
		Name: "Pepco (DC)",
		Rates: []types.UtilityRateInfo{
			{
				ID:      "pepco_dc_r",
				Name:    "DC Rate R - Residential",
				Options: pepcoOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return pepcoDCPeriods("pepco_dc_r", opts, []int{2025, 2026, 2027, 2028}), nil
				},
			},
			{
				ID:      "pepco_dc_r_piv",
				Name:    "DC Rate R-PIV - Plug-In Vehicle Charging",
				Options: pepcoOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return pepcoDCPeriods("pepco_dc_r_piv", opts, []int{2025, 2026, 2027, 2028}), nil
				},
			},
		},
	}
}
