package utility

// Tariff Audit Metadata
// - Provider(s): tep (Tucson Electric Power (TEP))
// - Official Sources:
//   - https://www.tep.com/rates/ (TEP Residential Pricing Plans Portal: Schedules TRRES, TRREST, TRRESD, TRRESDT, and TRDSOTE under ACC Decision No. 79065)
//   - https://docs.tep.com/wp-content/uploads/TEP-Statement-of-Charges.pdf (TEP Statement of Charges: active residential rates for Riders R-1, R-2, R-6, R-8, R-9, R-14, R-16, and R-17)
//   - https://docket.images.azcc.gov/0000216438.pdf (ACC Decision No. 81710: Rider R-1 PPFAC -$0.007150/kWh credit)
//   - https://docket.images.azcc.gov/E000051507.pdf (TEP Tariff Sheet 801-1: Rider R-1 PPFAC -$0.007150/kWh and Rider R-2 DSMS +$0.002889/kWh)
//   - https://docket.images.azcc.gov/E000047822.pdf (TEP Rider R-16 TCA Filing: residential Transmission Cost Adjustor +$0.002319/kWh eff. 2026-01-01)
//   - https://docket.images.azcc.gov/0000217571.pdf (ACC Decision No. 82206: Rider R-8 LFCR raised from +1.8886% to +2.6336% [2.1707% EE + 0.4629% DG])
//   - https://docket.images.azcc.gov/E000055365.pdf (TEP Tariff Sheet 801-2: Rider R-8 LFCR effective 2026-10-15, Rider R-6 REST-TS1 caps/DG flat fee, and Rider R-14 RCP tranches)
//   - https://docket.images.azcc.gov/E000055374.pdf (TEP Conforming Schedules H-3 & H-4 in Docket E-01933A-25-0103: residential LFCR billing base (Delivery + BaseSupply + PPFAC + TCA) and cancelled schedules TRRESDTX and TRSOTE)
//   - https://docket.images.azcc.gov/0000217433.pdf (ACC Decision No. 82172: Rider R-14 RCP export credit $0.0462/kWh eff. 2026-10-01, replacing $0.0513/kWh)
//   - https://www.azcc.gov/news/home/2026/11/18/acc-votes-on-tep-rate-case (ACC November 17, 2026 vote in Docket E-01933A-25-0103 for rates taking effect 2026-12-01)
// - Effective Window: 2026-01-01 through 2027-12-31 (ACC Decision No. 79065 base schedules until superseded by signed Docket E-01933A-25-0103 compliance sheets; Rider R-8 LFCR +2.6336% eff. 2026-10-15 and Rider R-14 RCP $0.0462/kWh eff. 2026-10-01 carried through 2027-12-31)
// - Revision Cadence: Annual / Periodic (Jan 1 Rider R-16 TCA, Oct 1 Rider R-14 RCP & Rider R-1 PPFAC, Oct 15 Rider R-8 LFCR, plus general rate case orders)
// - Next Audit Due: 2026-12-05 (Check docketed compliance sheets in ACC Docket E-01933A-25-0103 following the December 1, 2026 effective date)
// - Last Verified: 2026-11-28
// - Modeling Notes: Assumes Tier 1 monthly consumption (0-500 kWh) on tiered delivery schedules TRRES and TRREST (delivery is flat across all kWh on three-part TRRESD, TRRESDT, and TRDSOTE). Applies mandatory ACC volumetric adjustors as (Delivery + BaseSupply + PPFAC + TCA) * (1 + LFCR) + DSMS per Schedule H-4, with Rider R-1 PPFAC (-$0.007150/kWh), Rider R-16 TCA (+$0.002319/kWh), Rider R-2 DSMS (+$0.002889/kWh), and Rider R-8 LFCR (+1.8886% before 2026-10-15, +2.6336% from 2026-10-15). Excludes fixed monthly basic service charges, per-kW demand charges on TRRESD/TRRESDT/TRDSOTE, Rider R-6 REST-TS1 (Sheet 706, $10.37/mo residential cap and $8.44/mo solar-flat DG charge), and sub-mill Riders R-9 ECA and R-17 TEAM; cancelled schedules TRRESDTX and TRSOTE per Schedule H-3 are omitted. Default "rcp_2026" locks $0.0462/kWh under Rider R-14 (with locked cohorts "rcp_2025" through "rcp_2018" and grandfathered 1:1 retail net metering "net" under Rider R-4), while legacy "rcp" and empty netMeteringScheme step down from $0.0513/kWh to $0.0462/kWh on 2026-10-01.

import (
	"strings"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
)

const (
	// Delivery Energy Charges ($/kWh).
	// NOTE: TRRES and TRREST delivery charges are tiered by monthly consumption
	// (<= 500, 501-1,000, > 1,000 kWh); we assume Tier 1 usage.
	tepBasicDeliveryDollarsPerKWH  = 0.086720 // Tier 1 (0 - 500 kWh)
	tepTOUDeliveryDollarsPerKWH    = 0.093556 // Tier 1 (0 - 500 kWh)
	tepDemandDeliveryDollarsPerKWH = 0.044556 // Flat across all kWh for TRRESD, TRRESDT, and TRDSOTE

	// Base Power Supply Charges ($/kWh) - Non-TOU (TRRES and TRRESD)
	tepSummerBaseSupplyDollarsPerKWH = 0.043711 // May - September
	tepWinterBaseSupplyDollarsPerKWH = 0.039632 // October - April

	// Base Power Supply Charges ($/kWh) - TOU (TRREST, TRRESDT, and TRDSOTE)
	tepSummerOnPeakSupplyDollarsPerKWH  = 0.099166 // May - September On-Peak
	tepSummerOffPeakSupplyDollarsPerKWH = 0.028296 // May - September Off-Peak
	tepWinterOnPeakSupplyDollarsPerKWH  = 0.039694 // October - April On-Peak
	tepWinterOffPeakSupplyDollarsPerKWH = 0.031266 // October - April Off-Peak

	// Base Power Supply Charges ($/kWh) - Super Off-Peak EV (TRDSOTE)
	tepSummerSuperOffPeakSupplyDollarsPerKWH = 0.019908 // May - September Super Off-Peak (10 PM - 5 AM daily)
	tepWinterSuperOffPeakSupplyDollarsPerKWH = 0.019076 // October - April Super Off-Peak (10 PM - 5 AM daily)

	// Mandatory ACC Volumetric Bill Adjustors:
	// - Rider R-1 Purchased Power and Fuel Adjustment Clause (PPFAC, Decision 81710 / Sheet 801-1): -$0.007150/kWh
	// - Rider R-2 Demand Side Management Surcharge (DSMS, Sheet 801-1): +$0.002889/kWh
	// - Rider R-16 Transmission Cost Adjustor (TCA, Filing E000047822, eff. 2026-01-01): +$0.002319/kWh
	// - Rider R-8 Lost Fixed Cost Recovery (LFCR, Decision 82206 / Sheet 801-2): +1.8886% before 2026-10-15, +2.6336% eff. 2026-10-15
	tepPPFACDollarsPerKWH     = -0.007150
	tepDSMSDollarsPerKWH      = 0.002889
	tepTCADollarsPerKWH       = 0.002319
	tepLFCRPreOct152026Factor = 0.018886
	tepLFCROct152026Factor    = 0.026336

	// Rider R-14 Resource Comparison Proxy (RCP) 10-year locked export credit cohorts ($/kWh)
	tepRCP2026DollarsPerKWH = 0.0462 // Oct 1, 2026 - Sep 30, 2027 (Decision No. 82172 / Sheet 801-2)
	tepRCP2025DollarsPerKWH = 0.0513 // Oct 1, 2025 - Sep 30, 2026
	tepRCP2024DollarsPerKWH = 0.0570 // Oct 1, 2024 - Sep 30, 2025
	tepRCP2023DollarsPerKWH = 0.0633 // Oct 1, 2023 - Sep 30, 2024
	tepRCP2022DollarsPerKWH = 0.0703 // Oct 1, 2022 - Sep 30, 2023
	tepRCP2021DollarsPerKWH = 0.0781 // Oct 1, 2021 - Sep 30, 2022
	tepRCP2019DollarsPerKWH = 0.0868 // Oct 1, 2019 - Sep 30, 2021 (also covers rcp_2020)
	tepRCP2018DollarsPerKWH = 0.0964 // Sep 2018 - Sep 30, 2019
)

func tepImportDollarsPerKWH(deliveryDollarsPerKWH, baseSupplyDollarsPerKWH, lfcrFactor float64) float64 {
	return (deliveryDollarsPerKWH+baseSupplyDollarsPerKWH+tepPPFACDollarsPerKWH+tepTCADollarsPerKWH)*(1+lfcrFactor) + tepDSMSDollarsPerKWH
}

func clipTEPPeriods(periods []types.UtilityFeesPeriod, windowStart, windowEnd time.Time) []types.UtilityFeesPeriod {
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

type tepLFCRWindow struct {
	start      time.Time
	end        time.Time
	lfcrFactor float64
}

func tepLFCRWindowsForYear(year int) []tepLFCRWindow {
	if year == 2026 {
		jan1 := time.Date(2026, time.January, 1, 0, 0, 0, 0, mstLocation)
		oct15 := time.Date(2026, time.October, 15, 0, 0, 0, 0, mstLocation)
		nextJan1 := time.Date(2027, time.January, 1, 0, 0, 0, 0, mstLocation)
		return []tepLFCRWindow{
			{
				start:      jan1,
				end:        oct15,
				lfcrFactor: tepLFCRPreOct152026Factor,
			},
			{
				start:      oct15,
				end:        nextJan1,
				lfcrFactor: tepLFCROct152026Factor,
			},
		}
	}
	if year < 2026 {
		return []tepLFCRWindow{
			{lfcrFactor: tepLFCRPreOct152026Factor},
		}
	}
	return []tepLFCRWindow{
		{lfcrFactor: tepLFCROct152026Factor},
	}
}

func shiftTEPWeekendHoliday(t time.Time) time.Time {
	switch t.Weekday() {
	case time.Saturday:
		return t.AddDate(0, 0, -1)
	case time.Sunday:
		return t.AddDate(0, 0, 1)
	default:
		return t
	}
}

// getTEPHolidays returns Tucson Electric Power's observed off-peak holidays.
// Per TEP tariffs (TRREST, TRRESD, TRRESDT), recognized holidays are Memorial Day,
// Independence Day, and Labor Day in summer, and Thanksgiving Day, Christmas Day,
// and New Year's Day in winter. If a holiday falls on Saturday, the preceding Friday
// is designated Off-Peak; if a holiday falls on Sunday, the following Monday is Off-Peak.
func getTEPHolidays(year int) []string {
	holidays := []time.Time{
		shiftTEPWeekendHoliday(newYearsDay(year)),
		memorialDay(year),
		shiftTEPWeekendHoliday(independenceDay(year)),
		laborDay(year),
		thanksgivingDay(year),
		shiftTEPWeekendHoliday(christmasDay(year)),
		shiftTEPWeekendHoliday(newYearsDay(year + 1)),
	}

	return formatHolidays(holidays, year)
}

func tepLockedRCPExportDollarsPerKWH(scheme string) (float64, bool) {
	switch scheme {
	case "rcp_2026":
		return tepRCP2026DollarsPerKWH, true
	case "rcp_2025":
		return tepRCP2025DollarsPerKWH, true
	case "rcp_2024":
		return tepRCP2024DollarsPerKWH, true
	case "rcp_2023":
		return tepRCP2023DollarsPerKWH, true
	case "rcp_2022":
		return tepRCP2022DollarsPerKWH, true
	case "rcp_2021":
		return tepRCP2021DollarsPerKWH, true
	case "rcp_2019", "rcp_2020":
		return tepRCP2019DollarsPerKWH, true
	case "rcp_2018":
		return tepRCP2018DollarsPerKWH, true
	default:
		return 0, false
	}
}

func tepExportSimplifiedPeriods(year int, options types.UtilityRateOptions) []touSimplifiedPeriod {
	scheme := strings.ToLower(strings.TrimSpace(options.NetMeteringScheme))
	switch scheme {
	case "net", "nem", "nem1":
		return nil
	}

	if lockedDollarsPerKWH, ok := tepLockedRCPExportDollarsPerKWH(scheme); ok {
		return []touSimplifiedPeriod{
			{
				Year:                               year,
				MonthStart:                         time.January,
				MonthEnd:                           time.December,
				OnlySeparateGenerationCredit:       true,
				OtherGenerationCreditDollarsPerKWH: lockedDollarsPerKWH,
				OtherDescription:                   "TEP Rider-14 RCP Net Billing Export Credit",
			},
		}
	}

	// Legacy "rcp" (or empty): $0.0513/kWh through September 30, 2026, stepping down
	// to $0.0462/kWh effective October 1, 2026 per ACC Decision No. 82172.
	if year < 2026 {
		return []touSimplifiedPeriod{
			{
				Year:                               year,
				MonthStart:                         time.January,
				MonthEnd:                           time.December,
				OnlySeparateGenerationCredit:       true,
				OtherGenerationCreditDollarsPerKWH: tepRCP2025DollarsPerKWH,
				OtherDescription:                   "TEP Rider-14 RCP Net Billing Export Credit",
			},
		}
	}
	if year == 2026 {
		return []touSimplifiedPeriod{
			{
				Year:                               year,
				MonthStart:                         time.January,
				MonthEnd:                           time.September,
				OnlySeparateGenerationCredit:       true,
				OtherGenerationCreditDollarsPerKWH: tepRCP2025DollarsPerKWH,
				OtherDescription:                   "TEP Rider-14 RCP Net Billing Export Credit",
			},
			{
				Year:                               year,
				MonthStart:                         time.October,
				MonthEnd:                           time.December,
				OnlySeparateGenerationCredit:       true,
				OtherGenerationCreditDollarsPerKWH: tepRCP2026DollarsPerKWH,
				OtherDescription:                   "TEP Rider-14 RCP Net Billing Export Credit",
			},
		}
	}
	return []touSimplifiedPeriod{
		{
			Year:                               year,
			MonthStart:                         time.January,
			MonthEnd:                           time.December,
			OnlySeparateGenerationCredit:       true,
			OtherGenerationCreditDollarsPerKWH: tepRCP2026DollarsPerKWH,
			OtherDescription:                   "TEP Rider-14 RCP Net Billing Export Credit",
		},
	}
}

type tepTOUPeriodRates struct {
	summerOnPeakDollarsPerKWH       float64
	summerOffPeakDollarsPerKWH      float64
	summerSuperOffPeakDollarsPerKWH float64
	winterOnPeakDollarsPerKWH       float64
	winterOffPeakDollarsPerKWH      float64
	winterSuperOffPeakDollarsPerKWH float64
}

func buildTEPTOUPeriods(
	year int,
	holidays []string,
	rates tepTOUPeriodRates,
	planLabel string,
) []touSimplifiedPeriod {
	superOffPeakHours := []types.UtilityHourPeriod{
		{HourStart: 22, HourEnd: 24},
		{HourStart: 0, HourEnd: 5},
	}

	var summerHolidayHoursAndDays []touSimplifiedHoursAndDays
	summerRegularHoursAndDays := []touSimplifiedHoursAndDays{
		{
			Name:          "On-Peak",
			Hours:         []types.UtilityHourPeriod{{HourStart: 15, HourEnd: 19}},
			Weekday:       true,
			DollarsPerKWH: rates.summerOnPeakDollarsPerKWH,
			Description:   planLabel + " Summer On-Peak",
		},
	}
	if rates.summerSuperOffPeakDollarsPerKWH > 0 {
		summerSuperOffPeak := touSimplifiedHoursAndDays{
			Name:          "Super Off-Peak",
			Hours:         superOffPeakHours,
			DollarsPerKWH: rates.summerSuperOffPeakDollarsPerKWH,
			Description:   planLabel + " Summer Super Off-Peak",
		}
		summerHolidayHoursAndDays = append(summerHolidayHoursAndDays, summerSuperOffPeak)
		summerRegularHoursAndDays = append(summerRegularHoursAndDays, summerSuperOffPeak)
	}

	var winterHolidayHoursAndDays []touSimplifiedHoursAndDays
	winterRegularHoursAndDays := []touSimplifiedHoursAndDays{
		{
			Name: "On-Peak",
			Hours: []types.UtilityHourPeriod{
				{HourStart: 6, HourEnd: 9},
				{HourStart: 18, HourEnd: 21},
			},
			Weekday:       true,
			DollarsPerKWH: rates.winterOnPeakDollarsPerKWH,
			Description:   planLabel + " Winter On-Peak",
		},
	}
	if rates.winterSuperOffPeakDollarsPerKWH > 0 {
		winterSuperOffPeak := touSimplifiedHoursAndDays{
			Name:          "Super Off-Peak",
			Hours:         superOffPeakHours,
			DollarsPerKWH: rates.winterSuperOffPeakDollarsPerKWH,
			Description:   planLabel + " Winter Super Off-Peak",
		}
		winterHolidayHoursAndDays = append(winterHolidayHoursAndDays, winterSuperOffPeak)
		winterRegularHoursAndDays = append(winterRegularHoursAndDays, winterSuperOffPeak)
	}

	return []touSimplifiedPeriod{
		// Summer Holidays (May - September): Off-Peak (and Super Off-Peak if applicable)
		{
			Year:               year,
			MonthStart:         time.May,
			MonthEnd:           time.September,
			SpecificDates:      holidays,
			HoursAndDays:       summerHolidayHoursAndDays,
			OtherName:          "Off-Peak",
			OtherDollarsPerKWH: rates.summerOffPeakDollarsPerKWH,
			OtherDescription:   planLabel + " Summer Holiday Off-Peak",
		},
		// Summer Regular (May - September): On-Peak 3:00 PM - 7:00 PM Mon-Fri
		{
			Year:               year,
			MonthStart:         time.May,
			MonthEnd:           time.September,
			SpecificDates:      holidays,
			SpecificDatesNot:   true,
			HoursAndDays:       summerRegularHoursAndDays,
			OtherName:          "Off-Peak",
			OtherDollarsPerKWH: rates.summerOffPeakDollarsPerKWH,
			OtherDescription:   planLabel + " Summer Off-Peak",
		},
		// Winter Holidays (October - April): Off-Peak (and Super Off-Peak if applicable)
		{
			Year:               year,
			MonthStart:         time.October,
			MonthEnd:           time.April,
			SpecificDates:      holidays,
			HoursAndDays:       winterHolidayHoursAndDays,
			OtherName:          "Off-Peak",
			OtherDollarsPerKWH: rates.winterOffPeakDollarsPerKWH,
			OtherDescription:   planLabel + " Winter Holiday Off-Peak",
		},
		// Winter Regular (October - April): On-Peak 6:00 AM - 9:00 AM and 6:00 PM - 9:00 PM Mon-Fri
		{
			Year:               year,
			MonthStart:         time.October,
			MonthEnd:           time.April,
			SpecificDates:      holidays,
			SpecificDatesNot:   true,
			HoursAndDays:       winterRegularHoursAndDays,
			OtherName:          "Off-Peak",
			OtherDollarsPerKWH: rates.winterOffPeakDollarsPerKWH,
			OtherDescription:   planLabel + " Winter Off-Peak",
		},
	}
}

func tepPeriods(plan string, options types.UtilityRateOptions, years []int) []types.UtilityFeesPeriod {
	var periods []types.UtilityFeesPeriod

	for _, year := range years {
		holidays := getTEPHolidays(year)

		for _, w := range tepLFCRWindowsForYear(year) {
			var raw []types.UtilityFeesPeriod

			switch plan {
			case "tep_trres":
				// Basic Residential Service (Rate TRRES)
				raw = buildPeriods(mstLocation, []touSimplifiedPeriod{
					{
						Year:               year,
						MonthStart:         time.May,
						MonthEnd:           time.September,
						OtherDollarsPerKWH: tepImportDollarsPerKWH(tepBasicDeliveryDollarsPerKWH, tepSummerBaseSupplyDollarsPerKWH, w.lfcrFactor),
						OtherDescription:   "TEP Basic (TRRES) Summer Energy Charge",
					},
					{
						Year:               year,
						MonthStart:         time.October,
						MonthEnd:           time.April,
						OtherDollarsPerKWH: tepImportDollarsPerKWH(tepBasicDeliveryDollarsPerKWH, tepWinterBaseSupplyDollarsPerKWH, w.lfcrFactor),
						OtherDescription:   "TEP Basic (TRRES) Winter Energy Charge",
					},
				})

			case "tep_trrest":
				// Residential Time-of-Use (Rate TRREST)
				raw = buildPeriods(mstLocation, buildTEPTOUPeriods(
					year,
					holidays,
					tepTOUPeriodRates{
						summerOnPeakDollarsPerKWH:  tepImportDollarsPerKWH(tepTOUDeliveryDollarsPerKWH, tepSummerOnPeakSupplyDollarsPerKWH, w.lfcrFactor),
						summerOffPeakDollarsPerKWH: tepImportDollarsPerKWH(tepTOUDeliveryDollarsPerKWH, tepSummerOffPeakSupplyDollarsPerKWH, w.lfcrFactor),
						winterOnPeakDollarsPerKWH:  tepImportDollarsPerKWH(tepTOUDeliveryDollarsPerKWH, tepWinterOnPeakSupplyDollarsPerKWH, w.lfcrFactor),
						winterOffPeakDollarsPerKWH: tepImportDollarsPerKWH(tepTOUDeliveryDollarsPerKWH, tepWinterOffPeakSupplyDollarsPerKWH, w.lfcrFactor),
					},
					"TEP TOU (TRREST)",
				))

			case "tep_trresd":
				// Residential Peak Demand (Rate TRRESD)
				// Energy charge is uniform within each season, while On-Peak windows define when monthly kW demand is measured.
				summerDollarsPerKWH := tepImportDollarsPerKWH(tepDemandDeliveryDollarsPerKWH, tepSummerBaseSupplyDollarsPerKWH, w.lfcrFactor)
				winterDollarsPerKWH := tepImportDollarsPerKWH(tepDemandDeliveryDollarsPerKWH, tepWinterBaseSupplyDollarsPerKWH, w.lfcrFactor)

				raw = buildPeriods(mstLocation, buildTEPTOUPeriods(
					year,
					holidays,
					tepTOUPeriodRates{
						summerOnPeakDollarsPerKWH:  summerDollarsPerKWH,
						summerOffPeakDollarsPerKWH: summerDollarsPerKWH,
						winterOnPeakDollarsPerKWH:  winterDollarsPerKWH,
						winterOffPeakDollarsPerKWH: winterDollarsPerKWH,
					},
					"TEP Peak Demand (TRRESD)",
				))

			case "tep_trresdt":
				// Residential Demand Time-of-Use (Rate TRRESDT)
				raw = buildPeriods(mstLocation, buildTEPTOUPeriods(
					year,
					holidays,
					tepTOUPeriodRates{
						summerOnPeakDollarsPerKWH:  tepImportDollarsPerKWH(tepDemandDeliveryDollarsPerKWH, tepSummerOnPeakSupplyDollarsPerKWH, w.lfcrFactor),
						summerOffPeakDollarsPerKWH: tepImportDollarsPerKWH(tepDemandDeliveryDollarsPerKWH, tepSummerOffPeakSupplyDollarsPerKWH, w.lfcrFactor),
						winterOnPeakDollarsPerKWH:  tepImportDollarsPerKWH(tepDemandDeliveryDollarsPerKWH, tepWinterOnPeakSupplyDollarsPerKWH, w.lfcrFactor),
						winterOffPeakDollarsPerKWH: tepImportDollarsPerKWH(tepDemandDeliveryDollarsPerKWH, tepWinterOffPeakSupplyDollarsPerKWH, w.lfcrFactor),
					},
					"TEP Demand TOU (TRRESDT)",
				))

			case "tep_trdsote":
				// Residential Demand Super Off-Peak Time-of-Use Electric Vehicle (Rate TRDSOTE)
				raw = buildPeriods(mstLocation, buildTEPTOUPeriods(
					year,
					holidays,
					tepTOUPeriodRates{
						summerOnPeakDollarsPerKWH:       tepImportDollarsPerKWH(tepDemandDeliveryDollarsPerKWH, tepSummerOnPeakSupplyDollarsPerKWH, w.lfcrFactor),
						summerOffPeakDollarsPerKWH:      tepImportDollarsPerKWH(tepDemandDeliveryDollarsPerKWH, tepSummerOffPeakSupplyDollarsPerKWH, w.lfcrFactor),
						summerSuperOffPeakDollarsPerKWH: tepImportDollarsPerKWH(tepDemandDeliveryDollarsPerKWH, tepSummerSuperOffPeakSupplyDollarsPerKWH, w.lfcrFactor),
						winterOnPeakDollarsPerKWH:       tepImportDollarsPerKWH(tepDemandDeliveryDollarsPerKWH, tepWinterOnPeakSupplyDollarsPerKWH, w.lfcrFactor),
						winterOffPeakDollarsPerKWH:      tepImportDollarsPerKWH(tepDemandDeliveryDollarsPerKWH, tepWinterOffPeakSupplyDollarsPerKWH, w.lfcrFactor),
						winterSuperOffPeakDollarsPerKWH: tepImportDollarsPerKWH(tepDemandDeliveryDollarsPerKWH, tepWinterSuperOffPeakSupplyDollarsPerKWH, w.lfcrFactor),
					},
					"TEP Demand Super Off-Peak EV (TRDSOTE)",
				))
			}

			periods = append(periods, clipTEPPeriods(raw, w.start, w.end)...)
		}

		if exportSimplified := tepExportSimplifiedPeriods(year, options); len(exportSimplified) > 0 {
			periods = append(periods, buildPeriods(mstLocation, exportSimplified)...)
		}
	}

	return periods
}

func tepUtilityInfo() types.UtilityProviderInfo {
	exportOption := types.UtilityRateOption{
		Field:       "netMeteringScheme",
		Name:        "Net Metering / Export Scheme",
		Type:        types.UtilityOptionTypeSelect,
		Description: "Select your Rider-14 Resource Comparison Proxy (RCP) 10-year locked export cohort or grandfathered Rider-4 Net Metering.",
		Choices: []types.UtilityOptionChoice{
			{Value: "rcp_2026", Name: "Rider-14 RCP Oct 2026 - Sep 2027 ($0.0462/kWh)"},
			{Value: "rcp_2025", Name: "Rider-14 RCP Oct 2025 - Sep 2026 ($0.0513/kWh)"},
			{Value: "rcp_2024", Name: "Rider-14 RCP Oct 2024 - Sep 2025 ($0.0570/kWh)"},
			{Value: "rcp_2023", Name: "Rider-14 RCP Oct 2023 - Sep 2024 ($0.0633/kWh)"},
			{Value: "rcp_2022", Name: "Rider-14 RCP Oct 2022 - Sep 2023 ($0.0703/kWh)"},
			{Value: "rcp_2021", Name: "Rider-14 RCP Oct 2021 - Sep 2022 ($0.0781/kWh)"},
			{Value: "rcp_2019", Name: "Rider-14 RCP Oct 2019 - Sep 2021 ($0.0868/kWh)"},
			{Value: "rcp_2018", Name: "Rider-14 RCP Sep 2018 - Sep 2019 ($0.0964/kWh)"},
			{Value: "net", Name: "Rider-4 Net Metering (Grandfathered 1:1 Retail Credits)"},
		},
		Default: "rcp_2026",
	}

	return types.UtilityProviderInfo{
		ID:   "tep",
		Name: "Tucson Electric Power (TEP)",
		GetSettingsWarning: func(settings types.Settings) (types.UtilitySettingsWarning, bool) {
			scheme := settings.UtilityRateOptions.NetMeteringScheme
			if scheme == "rcp" || (scheme == "" && settings.UtilityRate != "") {
				return types.UtilitySettingsWarning{
					Message: "TEP Rider-14 RCP export credits vary significantly by interconnection year (e.g., 2018-2026 tranches). Please select your RCP cohort for accurate export pricing.",
				}, true
			}
			return types.UtilitySettingsWarning{}, false
		},
		Rates: []types.UtilityRateInfo{
			{
				ID:      "tep_trresdt",
				Name:    "Demand Time-of-Use (TRRESDT)",
				Options: []types.UtilityRateOption{exportOption},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return tepPeriods("tep_trresdt", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "tep_trdsote",
				Name:    "Demand Super Off-Peak EV (TRDSOTE)",
				Options: []types.UtilityRateOption{exportOption},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return tepPeriods("tep_trdsote", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "tep_trrest",
				Name:    "Time-of-Use (TRREST)",
				Options: []types.UtilityRateOption{exportOption},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return tepPeriods("tep_trrest", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "tep_trresd",
				Name:    "Peak Demand (TRRESD)",
				Options: []types.UtilityRateOption{exportOption},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return tepPeriods("tep_trresd", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "tep_trres",
				Name:    "Basic (TRRES)",
				Options: []types.UtilityRateOption{exportOption},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return tepPeriods("tep_trres", opts, []int{2026, 2027}), nil
				},
			},
		},
	}
}
