package utility

// Tariff Audit Metadata
// - Provider(s): tep (Tucson Electric Power (TEP))
// - Official Sources:
//   - https://www.tep.com/rates/ (TEP Residential Pricing Plans Portal: Schedules TRRES, TRREST, TRRESD, TRRESDT, and TRDSOTE)
//   - https://docs.tep.com/wp-content/uploads/TEP-Statement-of-Charges.pdf (Live TEP Statement of Charges eff. 2026-12-01: PPFAC -$0.007150/kWh, DSMS +$0.001539/kWh, LFCR +2.6336%, TCA +$0.002319/kWh, ARAM $0.00)
//   - https://docs.tep.com/wp-content/uploads/101-TRRES.pdf (Schedule 101-TRRES eff. 2026-12-01: $0.103070/kWh Tier 1 delivery and flat $0.038767/kWh year-round base power supply)
//   - https://docs.tep.com/wp-content/uploads/102-TRREST.pdf (Schedule 102-TRREST eff. 2026-12-01: $0.111194/kWh Tier 1 delivery and $0.035457/kWh Winter On-Peak base supply)
//   - https://docs.tep.com/wp-content/uploads/111-TRDSOTE.pdf (Schedule 111-TRDSOTE eff. 2026-12-01: $0.052956/kWh flat demand delivery and $0.039694/kWh Winter On-Peak base supply)
//   - https://docket.images.azcc.gov/0000217772.pdf (ACC Decision No. 82251 in Docket E-01933A-25-0103 approving Dec 1, 2026 TEP base schedules, -$0.001350/kWh DSMS credit, end of Riders R-9 ECA and R-17 TEAM, and $0.00 Rider R-22 ARAM)
//   - https://docket.images.azcc.gov/E000056619.pdf (TEP Docket E-01933A-25-0103 Statement of Charges compliance filing eff. 2026-12-01 with +$0.001539/kWh DSMS)
//   - https://docket.images.azcc.gov/E000056104.pdf (TEP 2027 Rider R-16 TCA filing in Docket E-01933A-22-0107 raising residential TCA to +$0.006022/kWh eff. 2027-01-01)
//   - https://docket.images.azcc.gov/0000216438.pdf (ACC Decision No. 81710: Rider R-1 PPFAC -$0.007150/kWh credit)
//   - https://docket.images.azcc.gov/E000051507.pdf (TEP Tariff Sheet 801-1: Rider R-1 PPFAC -$0.007150/kWh and historical pre-Dec 2026 Rider R-2 DSMS +$0.002889/kWh)
//   - https://docket.images.azcc.gov/E000047822.pdf (TEP 2026 Rider R-16 TCA Filing: residential Transmission Cost Adjustor +$0.002319/kWh eff. 2026-01-01)
//   - https://docket.images.azcc.gov/0000217571.pdf (ACC Decision No. 82206: Rider R-8 LFCR raised from +1.8886% to +2.6336% [2.1707% EE + 0.4629% DG])
//   - https://docket.images.azcc.gov/E000055365.pdf (TEP Tariff Sheet 801-2: Rider R-8 LFCR effective 2026-10-15, Rider R-6 REST-TS1 caps/DG flat fee, and Rider R-14 RCP tranches)
//   - https://docket.images.azcc.gov/E000055374.pdf (TEP Conforming Schedules H-3 & H-4 in Docket E-01933A-25-0103: residential LFCR billing base (Delivery + BaseSupply + PPFAC + TCA) and cancelled schedules TRRESDTX and TRSOTE)
//   - https://docket.images.azcc.gov/0000217433.pdf (ACC Decision No. 82172: Rider R-14 RCP export credit $0.0462/kWh eff. 2026-10-01, replacing $0.0513/kWh)
// - Effective Window: 2026-01-01 through 2027-12-31 (ACC Decision No. 79065 base schedules through 2026-11-30 with Rider R-8 LFCR +2.6336% eff. 2026-10-15; ACC Decision No. 82251 base schedules and +$0.001539/kWh DSMS eff. 2026-12-01; Rider R-16 TCA +$0.006022/kWh eff. 2027-01-01; Rider R-14 RCP $0.0462/kWh eff. 2026-10-01 carried through 2027-12-31)
// - Revision Cadence: Annual / Periodic (Jan 1 Rider R-16 TCA, Apr 1 Rider R-1 PPFAC, Oct 1 Rider R-14 RCP, Oct 15 Rider R-8 LFCR, plus general rate case orders)
// - Next Audit Due: 2027-04-01 (Check annual Rider R-1 PPFAC reset and any Rider R-2 DSMS or Rider R-8 LFCR compliance filings)
// - Last Verified: 2026-12-23
// - Modeling Notes: Assumes Tier 1 monthly consumption (0-500 kWh) on tiered delivery schedules TRRES and TRREST (delivery is flat across all kWh on three-part TRRESD, TRRESDT, and TRDSOTE). Applies mandatory ACC volumetric adjustors as (Delivery + BaseSupply + PPFAC + TCA) * (1 + LFCR) + DSMS per Schedule H-4, with Rider R-1 PPFAC (-$0.007150/kWh), Rider R-16 TCA (+$0.002319/kWh in 2026, +$0.006022/kWh eff. 2027-01-01 per Doc E000056104), Rider R-2 DSMS (+$0.002889/kWh before 2026-12-01, +$0.001539/kWh eff. 2026-12-01 per Decision No. 82251 / Doc E000056619), and Rider R-8 LFCR (+1.8886% before 2026-10-15, +2.6336% from 2026-10-15). Under Decision No. 82251 eff. 2026-12-01, TRRES and TRRESD use flat year-round $0.038767/kWh base power supply, TRREST and TRRESDT use $0.035457/kWh Winter On-Peak base supply per Schedule 102-TRREST, and TRDSOTE retains $0.039694/kWh Winter On-Peak base supply per Schedule 111-TRDSOTE. Riders R-9 ECA and R-17 TEAM ended under Decision No. 82251, while Rider R-22 ARAM is $0.00. Excludes fixed monthly basic service charges, per-kW demand charges on TRRESD/TRRESDT/TRDSOTE, Rider R-6 REST-TS1 (Sheet 706, $10.37/mo residential cap and $8.44/mo solar-flat DG charge), and cancelled schedules TRRESDTX and TRSOTE per Schedule H-3. Default "rcp_2026" locks $0.0462/kWh under Rider R-14 (with locked cohorts "rcp_2025" through "rcp_2018" and grandfathered 1:1 retail net metering "net" under Rider R-4), while legacy "rcp" and empty netMeteringScheme step down from $0.0513/kWh to $0.0462/kWh on 2026-10-01.

import (
	"strings"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
)

const (
	// Delivery Energy Charges ($/kWh) - ACC Decision No. 79065 (through 2026-11-30).
	// NOTE: TRRES and TRREST delivery charges are tiered by monthly consumption
	// (<= 500, 501-1,000, > 1,000 kWh); we assume Tier 1 usage.
	tepBasicDeliveryDollarsPerKWH  = 0.086720 // Tier 1 (0 - 500 kWh)
	tepTOUDeliveryDollarsPerKWH    = 0.093556 // Tier 1 (0 - 500 kWh)
	tepDemandDeliveryDollarsPerKWH = 0.044556 // Flat across all kWh for TRRESD, TRRESDT, and TRDSOTE

	// Base Power Supply Charges ($/kWh) - Non-TOU (TRRES and TRRESD, through 2026-11-30)
	tepSummerBaseSupplyDollarsPerKWH = 0.043711 // May - September
	tepWinterBaseSupplyDollarsPerKWH = 0.039632 // October - April

	// Base Power Supply Charges ($/kWh) - TOU (TRREST, TRRESDT, and TRDSOTE, through 2026-11-30)
	tepSummerOnPeakSupplyDollarsPerKWH  = 0.099166 // May - September On-Peak
	tepSummerOffPeakSupplyDollarsPerKWH = 0.028296 // May - September Off-Peak
	tepWinterOnPeakSupplyDollarsPerKWH  = 0.039694 // October - April On-Peak (also retained by TRDSOTE eff. 2026-12-01 per Schedule 111-TRDSOTE)
	tepWinterOffPeakSupplyDollarsPerKWH = 0.031266 // October - April Off-Peak

	// Base Power Supply Charges ($/kWh) - Super Off-Peak EV (TRDSOTE, through 2026-11-30)
	tepSummerSuperOffPeakSupplyDollarsPerKWH = 0.019908 // May - September Super Off-Peak (10 PM - 5 AM daily)
	tepWinterSuperOffPeakSupplyDollarsPerKWH = 0.019076 // October - April Super Off-Peak (10 PM - 5 AM daily)

	// Delivery Energy Charges ($/kWh) - ACC Decision No. 82251 (eff. 2026-12-01).
	tepDec2026BasicDeliveryDollarsPerKWH  = 0.103070 // Schedule 101-TRRES Tier 1 (0 - 500 kWh)
	tepDec2026TOUDeliveryDollarsPerKWH    = 0.111194 // Schedule 102-TRREST Tier 1 (0 - 500 kWh)
	tepDec2026DemandDeliveryDollarsPerKWH = 0.052956 // Schedule 111-TRDSOTE / TRRESD / TRRESDT flat demand delivery

	// Base Power Supply Charges ($/kWh) - ACC Decision No. 82251 (eff. 2026-12-01).
	tepDec2026BaseSupplyDollarsPerKWH               = 0.038767 // Flat year-round for TRRES and TRRESD
	tepDec2026SummerOnPeakSupplyDollarsPerKWH       = 0.088580 // May - September On-Peak
	tepDec2026SummerOffPeakSupplyDollarsPerKWH      = 0.025275 // May - September Off-Peak
	tepDec2026WinterOnPeakSupplyDollarsPerKWH       = 0.035457 // October - April On-Peak for TRREST and TRRESDT (Schedule 102-TRREST)
	tepDec2026WinterOffPeakSupplyDollarsPerKWH      = 0.027928 // October - April Off-Peak
	tepDec2026SummerSuperOffPeakSupplyDollarsPerKWH = 0.017783 // May - September Super Off-Peak (10 PM - 5 AM daily)
	tepDec2026WinterSuperOffPeakSupplyDollarsPerKWH = 0.017040 // October - April Super Off-Peak (10 PM - 5 AM daily)

	// Mandatory ACC Volumetric Bill Adjustors:
	// - Rider R-1 Purchased Power and Fuel Adjustment Clause (PPFAC, Decision 81710 / Sheet 801-1): -$0.007150/kWh
	// - Rider R-2 Demand Side Management Surcharge (DSMS): +$0.002889/kWh through 2026-11-30 (Sheet 801-1); +$0.001539/kWh eff. 2026-12-01 (Decision 82251 / Doc E000056619)
	// - Rider R-16 Transmission Cost Adjustor (TCA): +$0.002319/kWh in 2026 (Doc E000047822); +$0.006022/kWh eff. 2027-01-01 (Doc E000056104)
	// - Rider R-8 Lost Fixed Cost Recovery (LFCR, Decision 82206 / Sheet 801-2): +1.8886% before 2026-10-15, +2.6336% eff. 2026-10-15
	tepPPFACDollarsPerKWH       = -0.007150
	tepDSMSDollarsPerKWH        = 0.002889
	tepDec2026DSMSDollarsPerKWH = 0.001539
	tepTCADollarsPerKWH         = 0.002319
	tep2027TCADollarsPerKWH     = 0.006022
	tepLFCRPreOct152026Factor   = 0.018886
	tepLFCROct152026Factor      = 0.026336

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

func tepImportDollarsPerKWH(deliveryDollarsPerKWH, baseSupplyDollarsPerKWH float64, w tepRateWindow) float64 {
	return (deliveryDollarsPerKWH+baseSupplyDollarsPerKWH+tepPPFACDollarsPerKWH+w.tcaDollarsPerKWH)*(1+w.lfcrFactor) + w.dsmsDollarsPerKWH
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

type tepRateWindow struct {
	start                                  time.Time
	end                                    time.Time
	basicDeliveryDollarsPerKWH             float64
	touDeliveryDollarsPerKWH               float64
	demandDeliveryDollarsPerKWH            float64
	summerBaseSupplyDollarsPerKWH          float64
	winterBaseSupplyDollarsPerKWH          float64
	summerOnPeakSupplyDollarsPerKWH        float64
	summerOffPeakSupplyDollarsPerKWH       float64
	winterOnPeakSupplyDollarsPerKWH        float64
	trdsoteWinterOnPeakSupplyDollarsPerKWH float64
	winterOffPeakSupplyDollarsPerKWH       float64
	summerSuperOffPeakSupplyDollarsPerKWH  float64
	winterSuperOffPeakSupplyDollarsPerKWH  float64
	tcaDollarsPerKWH                       float64
	dsmsDollarsPerKWH                      float64
	lfcrFactor                             float64
}

func tep2023BaseRateWindow(start, end time.Time, lfcrFactor float64) tepRateWindow {
	return tepRateWindow{
		start:                                  start,
		end:                                    end,
		basicDeliveryDollarsPerKWH:             tepBasicDeliveryDollarsPerKWH,
		touDeliveryDollarsPerKWH:               tepTOUDeliveryDollarsPerKWH,
		demandDeliveryDollarsPerKWH:            tepDemandDeliveryDollarsPerKWH,
		summerBaseSupplyDollarsPerKWH:          tepSummerBaseSupplyDollarsPerKWH,
		winterBaseSupplyDollarsPerKWH:          tepWinterBaseSupplyDollarsPerKWH,
		summerOnPeakSupplyDollarsPerKWH:        tepSummerOnPeakSupplyDollarsPerKWH,
		summerOffPeakSupplyDollarsPerKWH:       tepSummerOffPeakSupplyDollarsPerKWH,
		winterOnPeakSupplyDollarsPerKWH:        tepWinterOnPeakSupplyDollarsPerKWH,
		trdsoteWinterOnPeakSupplyDollarsPerKWH: tepWinterOnPeakSupplyDollarsPerKWH,
		winterOffPeakSupplyDollarsPerKWH:       tepWinterOffPeakSupplyDollarsPerKWH,
		summerSuperOffPeakSupplyDollarsPerKWH:  tepSummerSuperOffPeakSupplyDollarsPerKWH,
		winterSuperOffPeakSupplyDollarsPerKWH:  tepWinterSuperOffPeakSupplyDollarsPerKWH,
		tcaDollarsPerKWH:                       tepTCADollarsPerKWH,
		dsmsDollarsPerKWH:                      tepDSMSDollarsPerKWH,
		lfcrFactor:                             lfcrFactor,
	}
}

func tepDec2026BaseRateWindow(start, end time.Time, tcaDollarsPerKWH float64) tepRateWindow {
	return tepRateWindow{
		start:                                  start,
		end:                                    end,
		basicDeliveryDollarsPerKWH:             tepDec2026BasicDeliveryDollarsPerKWH,
		touDeliveryDollarsPerKWH:               tepDec2026TOUDeliveryDollarsPerKWH,
		demandDeliveryDollarsPerKWH:            tepDec2026DemandDeliveryDollarsPerKWH,
		summerBaseSupplyDollarsPerKWH:          tepDec2026BaseSupplyDollarsPerKWH,
		winterBaseSupplyDollarsPerKWH:          tepDec2026BaseSupplyDollarsPerKWH,
		summerOnPeakSupplyDollarsPerKWH:        tepDec2026SummerOnPeakSupplyDollarsPerKWH,
		summerOffPeakSupplyDollarsPerKWH:       tepDec2026SummerOffPeakSupplyDollarsPerKWH,
		winterOnPeakSupplyDollarsPerKWH:        tepDec2026WinterOnPeakSupplyDollarsPerKWH,
		trdsoteWinterOnPeakSupplyDollarsPerKWH: tepWinterOnPeakSupplyDollarsPerKWH,
		winterOffPeakSupplyDollarsPerKWH:       tepDec2026WinterOffPeakSupplyDollarsPerKWH,
		summerSuperOffPeakSupplyDollarsPerKWH:  tepDec2026SummerSuperOffPeakSupplyDollarsPerKWH,
		winterSuperOffPeakSupplyDollarsPerKWH:  tepDec2026WinterSuperOffPeakSupplyDollarsPerKWH,
		tcaDollarsPerKWH:                       tcaDollarsPerKWH,
		dsmsDollarsPerKWH:                      tepDec2026DSMSDollarsPerKWH,
		lfcrFactor:                             tepLFCROct152026Factor,
	}
}

func tepRateWindowsForYear(year int) []tepRateWindow {
	if year == 2026 {
		jan1 := time.Date(2026, time.January, 1, 0, 0, 0, 0, mstLocation)
		oct15 := time.Date(2026, time.October, 15, 0, 0, 0, 0, mstLocation)
		dec1 := time.Date(2026, time.December, 1, 0, 0, 0, 0, mstLocation)
		nextJan1 := time.Date(2027, time.January, 1, 0, 0, 0, 0, mstLocation)
		return []tepRateWindow{
			tep2023BaseRateWindow(jan1, oct15, tepLFCRPreOct152026Factor),
			tep2023BaseRateWindow(oct15, dec1, tepLFCROct152026Factor),
			tepDec2026BaseRateWindow(dec1, nextJan1, tepTCADollarsPerKWH),
		}
	}
	if year < 2026 {
		return []tepRateWindow{
			tep2023BaseRateWindow(time.Time{}, time.Time{}, tepLFCRPreOct152026Factor),
		}
	}
	return []tepRateWindow{
		tepDec2026BaseRateWindow(time.Time{}, time.Time{}, tep2027TCADollarsPerKWH),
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

		for _, w := range tepRateWindowsForYear(year) {
			var raw []types.UtilityFeesPeriod

			switch plan {
			case "tep_trres":
				// Basic Residential Service (Rate TRRES)
				raw = buildPeriods(mstLocation, []touSimplifiedPeriod{
					{
						Year:               year,
						MonthStart:         time.May,
						MonthEnd:           time.September,
						OtherDollarsPerKWH: tepImportDollarsPerKWH(w.basicDeliveryDollarsPerKWH, w.summerBaseSupplyDollarsPerKWH, w),
						OtherDescription:   "TEP Basic (TRRES) Summer Energy Charge",
					},
					{
						Year:               year,
						MonthStart:         time.October,
						MonthEnd:           time.April,
						OtherDollarsPerKWH: tepImportDollarsPerKWH(w.basicDeliveryDollarsPerKWH, w.winterBaseSupplyDollarsPerKWH, w),
						OtherDescription:   "TEP Basic (TRRES) Winter Energy Charge",
					},
				})

			case "tep_trrest":
				// Residential Time-of-Use (Rate TRREST)
				raw = buildPeriods(mstLocation, buildTEPTOUPeriods(
					year,
					holidays,
					tepTOUPeriodRates{
						summerOnPeakDollarsPerKWH:  tepImportDollarsPerKWH(w.touDeliveryDollarsPerKWH, w.summerOnPeakSupplyDollarsPerKWH, w),
						summerOffPeakDollarsPerKWH: tepImportDollarsPerKWH(w.touDeliveryDollarsPerKWH, w.summerOffPeakSupplyDollarsPerKWH, w),
						winterOnPeakDollarsPerKWH:  tepImportDollarsPerKWH(w.touDeliveryDollarsPerKWH, w.winterOnPeakSupplyDollarsPerKWH, w),
						winterOffPeakDollarsPerKWH: tepImportDollarsPerKWH(w.touDeliveryDollarsPerKWH, w.winterOffPeakSupplyDollarsPerKWH, w),
					},
					"TEP TOU (TRREST)",
				))

			case "tep_trresd":
				// Residential Peak Demand (Rate TRRESD)
				// Energy charge is uniform within each season, while On-Peak windows define when monthly kW demand is measured.
				summerDollarsPerKWH := tepImportDollarsPerKWH(w.demandDeliveryDollarsPerKWH, w.summerBaseSupplyDollarsPerKWH, w)
				winterDollarsPerKWH := tepImportDollarsPerKWH(w.demandDeliveryDollarsPerKWH, w.winterBaseSupplyDollarsPerKWH, w)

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
						summerOnPeakDollarsPerKWH:  tepImportDollarsPerKWH(w.demandDeliveryDollarsPerKWH, w.summerOnPeakSupplyDollarsPerKWH, w),
						summerOffPeakDollarsPerKWH: tepImportDollarsPerKWH(w.demandDeliveryDollarsPerKWH, w.summerOffPeakSupplyDollarsPerKWH, w),
						winterOnPeakDollarsPerKWH:  tepImportDollarsPerKWH(w.demandDeliveryDollarsPerKWH, w.winterOnPeakSupplyDollarsPerKWH, w),
						winterOffPeakDollarsPerKWH: tepImportDollarsPerKWH(w.demandDeliveryDollarsPerKWH, w.winterOffPeakSupplyDollarsPerKWH, w),
					},
					"TEP Demand TOU (TRRESDT)",
				))

			case "tep_trdsote":
				// Residential Demand Super Off-Peak Time-of-Use Electric Vehicle (Rate TRDSOTE)
				raw = buildPeriods(mstLocation, buildTEPTOUPeriods(
					year,
					holidays,
					tepTOUPeriodRates{
						summerOnPeakDollarsPerKWH:       tepImportDollarsPerKWH(w.demandDeliveryDollarsPerKWH, w.summerOnPeakSupplyDollarsPerKWH, w),
						summerOffPeakDollarsPerKWH:      tepImportDollarsPerKWH(w.demandDeliveryDollarsPerKWH, w.summerOffPeakSupplyDollarsPerKWH, w),
						summerSuperOffPeakDollarsPerKWH: tepImportDollarsPerKWH(w.demandDeliveryDollarsPerKWH, w.summerSuperOffPeakSupplyDollarsPerKWH, w),
						winterOnPeakDollarsPerKWH:       tepImportDollarsPerKWH(w.demandDeliveryDollarsPerKWH, w.trdsoteWinterOnPeakSupplyDollarsPerKWH, w),
						winterOffPeakDollarsPerKWH:      tepImportDollarsPerKWH(w.demandDeliveryDollarsPerKWH, w.winterOffPeakSupplyDollarsPerKWH, w),
						winterSuperOffPeakDollarsPerKWH: tepImportDollarsPerKWH(w.demandDeliveryDollarsPerKWH, w.winterSuperOffPeakSupplyDollarsPerKWH, w),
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
