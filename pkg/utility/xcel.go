package utility

// Tariff Audit Metadata
// - Provider(s): xcel (Xcel Energy)
// - Official Sources:
//   - Rate Books Portal: https://www.xcelenergy.com/company/rates_and_regulations/rates/rate_books
//   - Fuel Cost Charges (ND/SD): https://www.xcelenergy.com/company/rates_and_regulations/rates/fuel_cost_charge
//   - TX (SPS): 2026 Secondary Fuel Cost Factors https://xcelnew.my.salesforce.com/sfc/p/1U0000011ttV/a/R300000IdXwE/.1W6sow_Mk0ZuGumdOqwoyxA6WgdzkPcur4oOO.O8pU; Sheet IV-69 Rev. 61 Fuel Cost Recovery Factor https://xcelnew.my.salesforce.com/sfc/p/1U0000011ttV/a/R300000X0qBk/drFfHREWUzzeZbfu4ZDH16ohltajKcuCG3ZWyXv1fNQ; Sheet IV-195 Rev. 15 EECRF https://xcelnew.my.salesforce.com/sfc/p/1U0000011ttV/a/R300000ITaH4/gbo33gIfz7N.2QfZmNOFjImEmujrs9N2hQS9EfSeDOU; Sheet IV-231 Rev. 3 DCRF https://xcelnew.my.salesforce.com/sfc/p/1U0000011ttV/a/8b000003BcVk/HZUvHpmAxv1or9dCBChoQZ6gxtib5S.o7dMHmOndiYM; Sheet IV-236 Original GCRR https://xcelnew.my.salesforce.com/sfc/p/1U0000011ttV/a/R300000SXhSh/ji4CGmU1J8ioZ6cjTxSJgVSV1nRqx3.qUHy1fdYpjtc; Sheet IV-234 Rev. 1 TCRF https://xcelnew.my.salesforce.com/sfc/p/1U0000011ttV/a/R300000TVtty/Fgh4DZtcgCwt_DWR1MqPmfc1ZxhqJOMHtmrPpIrDklY; PUCT Docket No. 59422 Original Sheet IV-239 TCRF Refund https://interchange.puc.texas.gov/Documents/59422_59_1701511.PDF
//   - CO (PSCo): Colo. PUC No. 8 Electric Schedule RE-TOU Sheets 33B-33C https://xcelnew.my.salesforce.com/sfc/p/1U0000011ttV/a/8b000002Y8xL/kYe61yf.9xyigvh2701Az49XLgU2izDS8ShGaCXiwsQ; Summary of Electric Rates (Schedules R, R-OO, RE-TOU) eff. 2026-07-01 https://xcelnew.my.salesforce.com/sfc/p/1U0000011ttV/a/R300000RlUER/5G4ru_.jqcaA1xENmOJaXHZ1xgEeRfm5coulNeJ2Wz4, eff. 2026-10-01 https://xcelnew.my.salesforce.com/sfc/p/1U0000011ttV/a/R300000X5c02/KPScvoWaY94FdMUkdkOQP5absPAn08ZRRTHeCCKlqPA, and eff. 2026-10-19 https://xcelnew.my.salesforce.com/sfc/p/1U0000011ttV/a/R300000YLSLv/pSAmvUy.Aj2efQEs2fh8MVzV4TzrQ6j1JkmLbs3w0js
//   - SD (NSP): SDPUC No. 2 Section 5 Sheets 5-1.1, 5-2, 5-64, 5-71 (TCR; 17th Rev. Sheet 5-71 eff. 2027-01-01, Docket EL26-025 https://puc.sd.gov/Dockets/Electric/2026/EL26-025.aspx & https://puc.sd.gov/commission/dockets/electric/2026/EL26-025/TariffPage122126.pdf), 5-73 (DSM; 14th Rev. Sheet 5-73 eff. 2027-01-01, Docket EL26-022 https://puc.sd.gov/Dockets/Electric/2026/EL26-022.aspx & https://puc.sd.gov/commission/dockets/electric/2026/EL26-022/AttachC4121426Clean.pdf), & 5-74 (Infrastructure Rider, Docket EL25-024; 2027 Docket EL26-030 https://puc.sd.gov/Dockets/Electric/2026/EL26-030.aspx pending for 2027-03-01) https://xcelnew.my.salesforce.com/sfc/p/1U0000011ttV/a/8b000002yLby/bvZvXKZo01_QDFUYHpzwG181OQuyK5oE3qLcA2xjUyQ
//   - MI (NSP-W): M.P.S.C. No. 2 Section D Sheets D-2.0 (PSCR), D-3.1 (EWR, Case U-22013), D-4.0 (MR-1), D-5.0 (MR-2), and D-52.3 (DG-1) https://xcelnew.my.salesforce.com/sfc/p/1U0000011ttV/a/8b000002gW33/I5GWTbv9zPNXnLlUjb3GEyNpAYUJ6j8oPCRQjf4EAfg; MPSC Case No. U-22084 2027 PSCR Plan https://mi-psc.my.site.com/s/case/500cs00001hotckAAA/in-the-matter-of-the-application-of-northern-states-power-company-a-wisconsin-corporation-and-wholly-owned-subsidiary-of-xcel-energy-inc-for-approval-to-implement-a-power-supply-cost-recovery-plan-for-the-twelve-months-ending-december-31-2027
//   - MN (NSP): MPUC No. 2 Section 5 6th Rev. Sheet 5-4.1 (Rate Codes A72 & A74) https://xcelnew.my.salesforce.com/sfc/p/1U0000011ttV/a/R3000009eD7q/dG8j89hN0JiO6SAKQKFHcNhiXf0Osoz7XMTYXy0qV2o; Sheets 5-91.1 (2026 & 2027 Monthly Fuel, 40th Rev. Sheet 5-91.1, Docket No. E002/AA-26-63), 5-92 (CIP), 5-94 (7.14% Interim Surcharge), & 5-118.1 (STUR) https://xcelnew.my.salesforce.com/sfc/p/1U0000011ttV/a/R3000009e89p/6CCLEW5S0IzVq.omDH.mYhUSD0E_R2DThBnsFiWShaY; Sheets 5-143 (RDF), 5-144 (TCR), & 5-146–5-147 (RES) https://xcelnew.my.salesforce.com/sfc/p/1U0000011ttV/a/R3000009e3DN/aTr4AtBhOStSP5symY_0MDt4hVbAzxoN3crNQ3NWMK0; Section 9 Sheets 9-2 (A50/A60), 9-3 (A51/A52/A57), & 9-4 (A53/A54/A58) https://xcelnew.my.salesforce.com/sfc/p/1U0000011ttV/a/R3000009e6zE/WgTa73fgm8j3hO9iNY0sPPBKh0hZNRq5cFu7RWrXSoM
//   - ND (NSP): NDPSC No. 2 Section 5 Sheets 5-2, 5th Rev. Sheet 5-76 (FCR), 5-86 (TCR), & 5-87 (RER) https://xcelnew.my.salesforce.com/sfc/p/1U0000011ttV/a/8b000002zMEp/6OSkctgmQy7WLZuJ._IuvzEmeneZwoG1YOfY7e9nGQc
//   - WI (NSP-W): PSCW Docket 4220-UR-127 Final Decision (PSC Ref 571113) 2027 step rates https://apps.psc.wi.gov/ERF/ERFview/viewdoc.aspx?docid=571113; Schedule Rg-2.1 Sheet E 12 peak options https://xcelnew.my.salesforce.com/sfc/p/1U0000011ttV/a/R300000I2qxr/6o9Ens_VpasJVJ.vJlHdEMOLFd6kRfOnSGoLwJbbB1Q; Schedules Pg-1 (Sheet E 55) & Pg-2B (Sheets E 56.6–56.61) https://xcelnew.my.salesforce.com/sfc/p/1U0000011ttV/a/8b000003BF6D/KWwCDj3uMqk2klcrd9kHb0WRgMm1s6O55xoIIp_FVPM
// - Effective Window: 2026-01-01 through 2027-12-31 (2026–2027 MN monthly fuel factors; monthly TX/ND/SD fuel factors carried forward until superseded; 2027 MI PSCR and WI step rates effective 2027-01-01)
// - Revision Cadence: Monthly (TX/MN/ND/SD Fuel & MI PSCR) & Quarterly/Periodic (CO ECA/GRSA-E, State Riders & Solar Export Credits)
// - Next Audit Due: 2027-01-05 (January 2027 ND/SD/TX Fuel Cost Charges, Q1 2027 CO/MN/ND/SD rider updates, and pending SD Docket EL26-030 Infrastructure Rider)
// - Last Verified: 2026-12-27
// - Modeling Notes: Preserves pre-effective 2026 tariff windows (including pre-2026-10-01 ND/SD periods) for historical price determinism; models Tier 1 (<1,000 kWh in SD) volumetric energy charges and excludes fixed monthly customer/meter fees and sub-mill 2027 TX EECRF delta; steps in MN riders (TCR/RDF 2026-04-01, RES 2.463% 2026-05-01 without compounding on 7.14% interim surcharge, STUR 2026-06-01, CIP 2026-08-01); credits Supply + PSCR under Michigan DG-1 (`mi_dg`), secondary loss-adjusted avoided energy + transmission credits under Wisconsin Schedule Pg-2B (`wi_pg2b`), and 1:1 retail net energy billing under MN Section 9 (`net` A53, `tou_net` A54/A58) and WI Schedule Pg-1 (`net`, `tou_net`).

import (
	"fmt"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
)

const (
	xcelMNInterimSurchargeMultiplier = 1.0714
	xcelMNRESRiderRate               = 0.02463
	xcelMNTCRRiderDollarsPerKWH      = 0.006415
	xcelMNRDFRiderDollarsPerKWH      = 0.001371
	xcelMNSTURRiderDollarsPerKWH     = 0.000410
	xcelMNCIPRiderDollarsPerKWH      = 0.001397
	xcelNDRidersDollarsPerKWH        = 0.004962  // $0.003913 TCR (Sheet 5-86) + $0.001049 RER (Sheet 5-87)
	xcelSDRidersDollarsPerKWH        = -0.005125 // $0.001067 TCR (Sheet 5-71) + $0.000427 DSM (Sheet 5-73) - $0.006619 Infrastructure (Sheet 5-74)
	xcelSD2027RidersDollarsPerKWH    = -0.004384 // $0.002065 TCR (17th Rev. Sheet 5-71, EL26-025) + $0.000170 DSM (14th Rev. Sheet 5-73, EL26-022) - $0.006619 Infrastructure (Sheet 5-74, EL26-030 pending)
)

// Xcel Energy Texas Net Billing and Secondary Fuel Cost Factors by year and month.
// Link to Texas rate books: https://www.xcelenergy.com/company/rates_and_regulations/rates/rate_books
var xcelTXNetBillingRates = map[int]map[time.Month]float64{
	2026: {
		time.January:   0.016221,
		time.February:  0.016221,
		time.March:     0.016221,
		time.April:     0.009824,
		time.May:       0.009824,
		time.June:      0.009824,
		time.July:      0.009824,
		time.August:    0.009824,
		time.September: 0.018083,
		time.October:   0.018083,
		time.November:  0.018083,
		time.December:  0.018083,
	},
}

// Xcel Energy Minnesota Residential Fuel Cost Factors ($/kWh) per MPUC No. 2 40th Rev. Sheet 5-91.1.
var xcelMNFuelDollarsPerKWH = map[int]map[time.Month]float64{
	2026: {
		time.January:   0.01568,
		time.February:  0.01575,
		time.March:     0.01681,
		time.April:     0.02499,
		time.May:       0.02695,
		time.June:      0.02973,
		time.July:      0.02927,
		time.August:    0.02780,
		time.September: 0.02448,
		time.October:   -0.00179,
		time.November:  0.01926,
		time.December:  0.02162,
	},
	2027: {
		time.January:   0.03002,
		time.February:  0.03094,
		time.March:     0.02903,
		time.April:     0.03070,
		time.May:       0.03222,
		time.June:      0.03102,
		time.July:      0.03157,
		time.August:    0.03099,
		time.September: 0.02852,
		time.October:   0.02788,
		time.November:  0.02737,
		time.December:  0.02897,
	},
}

// Xcel Energy North Dakota Residential Fuel Cost Charges ($/kWh) from October 2026 onward.
// Do not call lookupXcelMonthlyDollarsPerKWH before October 2026 because partial maps fall back to later months.
var xcelNDFuelDollarsPerKWH = map[int]map[time.Month]float64{
	2026: {
		time.October:  0.02341,
		time.November: 0.03332,
		time.December: 0.02092,
	},
}

// Xcel Energy South Dakota Residential Fuel Cost Charges ($/kWh) from October 2026 onward.
// Do not call lookupXcelMonthlyDollarsPerKWH before October 2026 because partial maps fall back to later months.
var xcelSDFuelDollarsPerKWH = map[int]map[time.Month]float64{
	2026: {
		time.October:  0.01449,
		time.November: 0.02026,
		time.December: 0.02220,
	},
}

func lookupXcelMonthlyDollarsPerKWH(table map[int]map[time.Month]float64, year int, m time.Month) float64 {
	if rates, ok := table[year]; ok && rates != nil {
		if dollarsPerKWH, ok := rates[m]; ok {
			return dollarsPerKWH
		}
		for prevMonth := m - 1; prevMonth >= time.January; prevMonth-- {
			if dollarsPerKWH, ok := rates[prevMonth]; ok {
				return dollarsPerKWH
			}
		}
	}

	// Find the largest defined year <= target year and carry its latest month forward.
	bestYear := 0
	for y := range table {
		if y <= year && y > bestYear {
			bestYear = y
		}
	}
	if bestYear > 0 {
		rates := table[bestYear]
		for prevMonth := time.December; prevMonth >= time.January; prevMonth-- {
			if dollarsPerKWH, ok := rates[prevMonth]; ok {
				return dollarsPerKWH
			}
		}
	}

	// Fallback if target year precedes all defined years.
	earliestYear := 0
	for y := range table {
		if earliestYear == 0 || y < earliestYear {
			earliestYear = y
		}
	}
	if rates := table[earliestYear]; rates != nil {
		if dollarsPerKWH, ok := rates[m]; ok {
			return dollarsPerKWH
		}
		for nextMonth := time.January; nextMonth <= time.December; nextMonth++ {
			if dollarsPerKWH, ok := rates[nextMonth]; ok {
				return dollarsPerKWH
			}
		}
	}
	return 0.0
}

func getXcelTXNetBillingRate(year int, m time.Month) float64 {
	return lookupXcelMonthlyDollarsPerKWH(xcelTXNetBillingRates, year, m)
}

func getXcelMNFuelDollarsPerKWH(year int, m time.Month) float64 {
	return lookupXcelMonthlyDollarsPerKWH(xcelMNFuelDollarsPerKWH, year, m)
}

func getXcelNDFuelDollarsPerKWH(year int, m time.Month) float64 {
	return lookupXcelMonthlyDollarsPerKWH(xcelNDFuelDollarsPerKWH, year, m)
}

func getXcelSDFuelDollarsPerKWH(year int, m time.Month) float64 {
	return lookupXcelMonthlyDollarsPerKWH(xcelSDFuelDollarsPerKWH, year, m)
}

func xcelMNTotalDollarsPerKWH(baseDollarsPerKWH, fuelDollarsPerKWH float64, year int, month time.Month) float64 {
	multiplier := xcelMNInterimSurchargeMultiplier
	var ridersDollarsPerKWH float64
	if year > 2026 || (year == 2026 && month >= time.April) {
		ridersDollarsPerKWH += xcelMNTCRRiderDollarsPerKWH + xcelMNRDFRiderDollarsPerKWH
	}
	if year > 2026 || (year == 2026 && month >= time.May) {
		// Per MPUC Sheets 5-94 and 5-146, RES (2.463%) and Interim Rate Surcharge (7.14%) both apply to base energy without compounding.
		multiplier += xcelMNRESRiderRate
	}
	if year > 2026 || (year == 2026 && month >= time.June) {
		ridersDollarsPerKWH += xcelMNSTURRiderDollarsPerKWH
	}
	if year > 2026 || (year == 2026 && month >= time.August) {
		ridersDollarsPerKWH += xcelMNCIPRiderDollarsPerKWH
	}
	return baseDollarsPerKWH*multiplier + fuelDollarsPerKWH + ridersDollarsPerKWH
}

func clipXcelPeriods(periods []types.UtilityFeesPeriod, windowStart, windowEnd time.Time) []types.UtilityFeesPeriod {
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

func defaultXcelNetMeteringScheme(plan, scheme string) string {
	if scheme != "" {
		return scheme
	}
	switch plan {
	case "xcel_mn_standard", "xcel_mn_standard_heating", "xcel_mn_tou", "xcel_mn_tou_heating":
		return "mn_occasional"
	case "xcel_mn_tou_3p", "xcel_mn_tou_3p_heating":
		return "mn_time_of_delivery"
	case "xcel_nd_standard", "xcel_nd_standard_heating", "xcel_nd_tou", "xcel_nd_tou_heating":
		return "nd_net_energy_billing"
	case "xcel_sd_standard", "xcel_sd_tou", "xcel_sd_tou_heating":
		return "sd_occasional"
	case "xcel_mi_standard", "xcel_mi_tou":
		return "mi_dg"
	case "xcel_wi_standard", "xcel_wi_tou":
		return "wi_pg2b"
	case "xcel_tx_standard", "xcel_tx_tou":
		return "tx_net_billing"
	default:
		return ""
	}
}

func shiftXcelWeekendHoliday(t time.Time) time.Time {
	switch t.Weekday() {
	case time.Saturday:
		return t.AddDate(0, 0, -1)
	case time.Sunday:
		return t.AddDate(0, 0, 1)
	default:
		return t
	}
}

// getXcelNSPHolidays returns Xcel's holiday calendar for Northern States Power (NSP)
func getXcelNSPHolidays(year int) []string {
	holidays := []time.Time{
		shiftXcelWeekendHoliday(newYearsDay(year)),
		goodFriday(year),
		memorialDay(year),
		shiftXcelWeekendHoliday(independenceDay(year)),
		laborDay(year),
		thanksgivingDay(year),
		shiftXcelWeekendHoliday(christmasDay(year)),
		shiftXcelWeekendHoliday(newYearsDay(year + 1)),
	}

	return formatHolidays(holidays, year)
}

func getXcelWIHolidays(year int) []string {
	thanksgiving := thanksgivingDay(year)

	holidays := []time.Time{
		shiftXcelWeekendHoliday(newYearsDay(year)),
		goodFriday(year),
		memorialDay(year),
		shiftXcelWeekendHoliday(independenceDay(year)),
		laborDay(year),
		thanksgiving,
		thanksgiving.AddDate(0, 0, 1),
		shiftXcelWeekendHoliday(christmasEve(year)),
		shiftXcelWeekendHoliday(christmasDay(year)),
		shiftXcelWeekendHoliday(newYearsEve(year)),
		shiftXcelWeekendHoliday(newYearsDay(year + 1)),
	}

	return formatHolidays(holidays, year)
}

func getXcelCOHolidays(year int) []string {
	holidays := []time.Time{
		shiftXcelWeekendHoliday(newYearsDay(year)),
		martinLutherKingDay(year),
		presidentsDay(year),
		memorialDay(year),
		shiftXcelWeekendHoliday(juneteenth(year)),
		shiftXcelWeekendHoliday(independenceDay(year)),
		laborDay(year),
		columbusDay(year),
		shiftXcelWeekendHoliday(veteransDay(year)),
		thanksgivingDay(year),
		shiftXcelWeekendHoliday(christmasDay(year)),
		shiftXcelWeekendHoliday(newYearsDay(year + 1)),
	}

	return formatHolidays(holidays, year)
}

func getXcelMIPeakHours(option string) types.UtilityHourPeriod {
	// Defaults to Option 1: 9 AM - 9 PM
	// Option 2 (8:30 AM – 8:30 PM) is rounded to 8 AM – 8 PM due to hourly simulation limits.
	// Option 4 (7:30 AM – 7:30 PM) is rounded to 7 AM – 7 PM.
	switch option {
	case "2": // Option 2 (8:30 AM - 8:30 PM) -> rounded to 8 AM - 8 PM
		return types.UtilityHourPeriod{HourStart: 8, HourEnd: 20}
	case "3": // Option 3 (8:00 AM - 8:00 PM) -> 8 AM - 8 PM
		return types.UtilityHourPeriod{HourStart: 8, HourEnd: 20}
	case "4": // Option 4 (7:30 AM - 7:30 PM) -> rounded to 7 AM - 7 PM
		return types.UtilityHourPeriod{HourStart: 7, HourEnd: 19}
	case "5": // Option 5 (7:00 AM - 7:00 PM) -> 7 AM - 7 PM
		return types.UtilityHourPeriod{HourStart: 7, HourEnd: 19}
	default: // Option 1: 9:00 AM - 9:00 PM
		return types.UtilityHourPeriod{HourStart: 9, HourEnd: 21}
	}
}

func getXcelWIPeakHours(option string) types.UtilityHourPeriod {
	// PSCW Vol. 7 Schedule Rg-2.1 Sheet E 12 optional 12-hour peak periods:
	switch option {
	case "2": // Option 2 (8:30 a.m. - 8:30 p.m.)
		return types.UtilityHourPeriod{HourStart: 8, MinuteStart: 30, HourEnd: 20, MinuteEnd: 30}
	case "3": // Option 3 (8:00 a.m. - 8:00 p.m.)
		return types.UtilityHourPeriod{HourStart: 8, HourEnd: 20}
	case "4": // Option 4 (7:30 a.m. - 7:30 p.m.)
		return types.UtilityHourPeriod{HourStart: 7, MinuteStart: 30, HourEnd: 19, MinuteEnd: 30}
	case "5": // Option 5 (7:00 a.m. - 7:00 p.m.)
		return types.UtilityHourPeriod{HourStart: 7, HourEnd: 19}
	default: // Option 1 (9:00 a.m. - 9:00 p.m.)
		return types.UtilityHourPeriod{HourStart: 9, HourEnd: 21}
	}
}

func buildXcelCOFlatPeriods(
	year int,
	summerDollarsPerKWH float64,
	winterDollarsPerKWH float64,
	summerDescription string,
	winterDescription string,
) []types.UtilityFeesPeriod {
	return buildPeriods(mtLocation, []touSimplifiedPeriod{
		{
			Year:               year,
			MonthStart:         time.June,
			MonthEnd:           time.September,
			OtherDollarsPerKWH: summerDollarsPerKWH,
			OtherDescription:   summerDescription,
		},
		{
			Year:               year,
			MonthStart:         time.October,
			MonthEnd:           time.May,
			OtherDollarsPerKWH: winterDollarsPerKWH,
			OtherDescription:   winterDescription,
		},
	})
}

func buildXcelMN3PExportPeriods(
	year int,
	nspHolidays []string,
	summerOnPeakDollarsPerKWH float64,
	summerMidPeakDollarsPerKWH float64,
	summerOffPeakDollarsPerKWH float64,
	winterOnPeakDollarsPerKWH float64,
	winterMidPeakDollarsPerKWH float64,
	winterOffPeakDollarsPerKWH float64,
	codeLabel string,
) []types.UtilityFeesPeriod {
	// MPUC No. 2 Sheet 9-1.1 Definition of Peak Periods - Time of Use Service:
	// Off-Peak: 00:00-06:00 daily; On-Peak: 18:00-21:00 Mon-Fri excl. NSP holidays; Mid-Peak: all other hours.
	return buildPeriods(ctLocation, []touSimplifiedPeriod{
		{
			Year:                         year,
			MonthStart:                   time.June,
			MonthEnd:                     time.September,
			SpecificDates:                nspHolidays,
			OnlySeparateGenerationCredit: true,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Hours:                         []types.UtilityHourPeriod{{HourStart: 0, HourEnd: 6}},
					GenerationCreditDollarsPerKWH: summerOffPeakDollarsPerKWH,
					Description:                   fmt.Sprintf("Minnesota %s Summer Export Credit (Holiday Off-Peak)", codeLabel),
				},
			},
			OtherGenerationCreditDollarsPerKWH: summerMidPeakDollarsPerKWH,
			OtherDescription:                   fmt.Sprintf("Minnesota %s Summer Export Credit (Holiday Mid-Peak)", codeLabel),
		},
		{
			Year:                         year,
			MonthStart:                   time.June,
			MonthEnd:                     time.September,
			SpecificDates:                nspHolidays,
			SpecificDatesNot:             true,
			OnlySeparateGenerationCredit: true,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Hours:                         []types.UtilityHourPeriod{{HourStart: 0, HourEnd: 6}},
					GenerationCreditDollarsPerKWH: summerOffPeakDollarsPerKWH,
					Description:                   fmt.Sprintf("Minnesota %s Summer Export Credit (Off-Peak)", codeLabel),
				},
				{
					Hours:                         []types.UtilityHourPeriod{{HourStart: 18, HourEnd: 21}},
					Weekday:                       true,
					GenerationCreditDollarsPerKWH: summerOnPeakDollarsPerKWH,
					Description:                   fmt.Sprintf("Minnesota %s Summer Export Credit (On-Peak)", codeLabel),
				},
			},
			OtherGenerationCreditDollarsPerKWH: summerMidPeakDollarsPerKWH,
			OtherDescription:                   fmt.Sprintf("Minnesota %s Summer Export Credit (Mid-Peak)", codeLabel),
		},
		{
			Year:                         year,
			MonthStart:                   time.October,
			MonthEnd:                     time.May,
			SpecificDates:                nspHolidays,
			OnlySeparateGenerationCredit: true,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Hours:                         []types.UtilityHourPeriod{{HourStart: 0, HourEnd: 6}},
					GenerationCreditDollarsPerKWH: winterOffPeakDollarsPerKWH,
					Description:                   fmt.Sprintf("Minnesota %s Winter Export Credit (Holiday Off-Peak)", codeLabel),
				},
			},
			OtherGenerationCreditDollarsPerKWH: winterMidPeakDollarsPerKWH,
			OtherDescription:                   fmt.Sprintf("Minnesota %s Winter Export Credit (Holiday Mid-Peak)", codeLabel),
		},
		{
			Year:                         year,
			MonthStart:                   time.October,
			MonthEnd:                     time.May,
			SpecificDates:                nspHolidays,
			SpecificDatesNot:             true,
			OnlySeparateGenerationCredit: true,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Hours:                         []types.UtilityHourPeriod{{HourStart: 0, HourEnd: 6}},
					GenerationCreditDollarsPerKWH: winterOffPeakDollarsPerKWH,
					Description:                   fmt.Sprintf("Minnesota %s Winter Export Credit (Off-Peak)", codeLabel),
				},
				{
					Hours:                         []types.UtilityHourPeriod{{HourStart: 18, HourEnd: 21}},
					Weekday:                       true,
					GenerationCreditDollarsPerKWH: winterOnPeakDollarsPerKWH,
					Description:                   fmt.Sprintf("Minnesota %s Winter Export Credit (On-Peak)", codeLabel),
				},
			},
			OtherGenerationCreditDollarsPerKWH: winterMidPeakDollarsPerKWH,
			OtherDescription:                   fmt.Sprintf("Minnesota %s Winter Export Credit (Mid-Peak)", codeLabel),
		},
	})
}

func buildXcelCOTOUPeriods(
	year int,
	coHolidays []string,
	summerOnPeakDollarsPerKWH float64,
	summerOffPeakDollarsPerKWH float64,
	winterOnPeakDollarsPerKWH float64,
	winterOffPeakDollarsPerKWH float64,
) []types.UtilityFeesPeriod {
	// Schedule RE-TOU Sheet 33C: On-Peak is 17:00-21:00 MT weekdays (excluding CO holidays) year-round.
	return buildPeriods(mtLocation, []touSimplifiedPeriod{
		{
			Year:               year,
			MonthStart:         time.June,
			MonthEnd:           time.September,
			SpecificDates:      coHolidays,
			OtherName:          "Off-Peak",
			OtherDollarsPerKWH: summerOffPeakDollarsPerKWH,
			OtherDescription:   "Summer Holiday Off-Peak",
		},
		{
			Year:             year,
			MonthStart:       time.June,
			MonthEnd:         time.September,
			SpecificDates:    coHolidays,
			SpecificDatesNot: true,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Name:          "On-Peak",
					Hours:         []types.UtilityHourPeriod{{HourStart: 17, HourEnd: 21}},
					Weekday:       true,
					DollarsPerKWH: summerOnPeakDollarsPerKWH,
					Description:   "Summer On-Peak",
				},
			},
			OtherName:          "Off-Peak",
			OtherDollarsPerKWH: summerOffPeakDollarsPerKWH,
			OtherDescription:   "Summer Off-Peak",
		},
		{
			Year:               year,
			MonthStart:         time.October,
			MonthEnd:           time.May,
			SpecificDates:      coHolidays,
			OtherName:          "Off-Peak",
			OtherDollarsPerKWH: winterOffPeakDollarsPerKWH,
			OtherDescription:   "Winter Holiday Off-Peak",
		},
		{
			Year:             year,
			MonthStart:       time.October,
			MonthEnd:         time.May,
			SpecificDates:    coHolidays,
			SpecificDatesNot: true,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Name:          "On-Peak",
					Hours:         []types.UtilityHourPeriod{{HourStart: 17, HourEnd: 21}},
					Weekday:       true,
					DollarsPerKWH: winterOnPeakDollarsPerKWH,
					Description:   "Winter On-Peak",
				},
			},
			OtherName:          "Off-Peak",
			OtherDollarsPerKWH: winterOffPeakDollarsPerKWH,
			OtherDescription:   "Winter Off-Peak",
		},
	})
}

func buildXcelSDTOUPeriods(
	year int,
	nspHolidays []string,
	summerOnPeakDollarsPerKWH float64,
	winterOnPeakDollarsPerKWH float64,
	offPeakDollarsPerKWH float64,
	winterOnPeakDescription string,
) []types.UtilityFeesPeriod {
	return buildPeriods(ctLocation, []touSimplifiedPeriod{
		{
			Year:               year,
			MonthStart:         time.June,
			MonthEnd:           time.September,
			SpecificDates:      nspHolidays,
			OtherName:          "Off-Peak",
			OtherDollarsPerKWH: offPeakDollarsPerKWH,
			OtherDescription:   "Summer Holiday Off-Peak",
		},
		{
			Year:             year,
			MonthStart:       time.June,
			MonthEnd:         time.September,
			SpecificDates:    nspHolidays,
			SpecificDatesNot: true,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Name:          "On-Peak",
					Hours:         []types.UtilityHourPeriod{{HourStart: 9, HourEnd: 21}},
					Weekday:       true,
					DollarsPerKWH: summerOnPeakDollarsPerKWH,
					Description:   "Summer On-Peak",
				},
			},
			OtherName:          "Off-Peak",
			OtherDollarsPerKWH: offPeakDollarsPerKWH,
			OtherDescription:   "Summer Off-Peak",
		},
		{
			Year:               year,
			MonthStart:         time.October,
			MonthEnd:           time.May,
			SpecificDates:      nspHolidays,
			OtherName:          "Off-Peak",
			OtherDollarsPerKWH: offPeakDollarsPerKWH,
			OtherDescription:   "Winter Holiday Off-Peak",
		},
		{
			Year:             year,
			MonthStart:       time.October,
			MonthEnd:         time.May,
			SpecificDates:    nspHolidays,
			SpecificDatesNot: true,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Name:          "On-Peak",
					Hours:         []types.UtilityHourPeriod{{HourStart: 9, HourEnd: 21}},
					Weekday:       true,
					DollarsPerKWH: winterOnPeakDollarsPerKWH,
					Description:   winterOnPeakDescription,
				},
			},
			OtherName:          "Off-Peak",
			OtherDollarsPerKWH: offPeakDollarsPerKWH,
			OtherDescription:   "Winter Off-Peak",
		},
	})
}

func xcelPeriods(plan string, options types.UtilityRateOptions, years []int) []types.UtilityFeesPeriod {
	var periods []types.UtilityFeesPeriod

	for _, year := range years {
		nspHolidays := getXcelNSPHolidays(year)
		coHolidays := getXcelCOHolidays(year)

		switch plan {
		// --- COLORADO (America/Denver) ---
		case "xcel_co_r", "xcel_co_r_oo":
			yearStart := time.Date(year, time.January, 1, 0, 0, 0, 0, mtLocation)
			yearEnd := time.Date(year+1, time.January, 1, 0, 0, 0, 0, mtLocation)
			jul1 := time.Date(2026, time.July, 1, 0, 0, 0, 0, mtLocation)
			oct1 := time.Date(2026, time.October, 1, 0, 0, 0, 0, mtLocation)
			oct19 := time.Date(2026, time.October, 19, 0, 0, 0, 0, mtLocation)

			julSummer, julWinter := 0.17253, 0.15371
			oct1Summer, oct1Winter := 0.17577, 0.15695
			oct19Summer, oct19Winter := 0.17705, 0.15823
			summerDesc := "Colorado Schedule R Summer Energy"
			winterDesc := "Colorado Schedule R Winter Energy"
			if plan == "xcel_co_r_oo" {
				julSummer, julWinter = 0.17666, 0.14575
				oct1Summer, oct1Winter = 0.18462, 0.15493
				oct19Summer, oct19Winter = 0.18590, 0.15621
				summerDesc = "Colorado Schedule R-OO Summer Energy"
				winterDesc = "Colorado Schedule R-OO Winter Energy"
			}

			if year < 2026 {
				periods = append(periods, buildXcelCOFlatPeriods(year, julSummer, julWinter, summerDesc, winterDesc)...)
			} else if year == 2026 {
				periods = append(periods, clipXcelPeriods(
					buildXcelCOFlatPeriods(year, julSummer, julWinter, summerDesc, winterDesc),
					yearStart, jul1,
				)...)
				periods = append(periods, clipXcelPeriods(
					buildXcelCOFlatPeriods(year, julSummer, julWinter, summerDesc, winterDesc),
					jul1, oct1,
				)...)
				periods = append(periods, clipXcelPeriods(
					buildXcelCOFlatPeriods(year, oct1Summer, oct1Winter, summerDesc, winterDesc),
					oct1, oct19,
				)...)
				periods = append(periods, clipXcelPeriods(
					buildXcelCOFlatPeriods(year, oct19Summer, oct19Winter, summerDesc, winterDesc),
					oct19, yearEnd,
				)...)
			} else {
				periods = append(periods, buildXcelCOFlatPeriods(year, oct19Summer, oct19Winter, summerDesc, winterDesc)...)
			}

		case "xcel_co_tou":
			yearStart := time.Date(year, time.January, 1, 0, 0, 0, 0, mtLocation)
			yearEnd := time.Date(year+1, time.January, 1, 0, 0, 0, 0, mtLocation)
			jul1 := time.Date(2026, time.July, 1, 0, 0, 0, 0, mtLocation)
			oct1 := time.Date(2026, time.October, 1, 0, 0, 0, 0, mtLocation)
			oct19 := time.Date(2026, time.October, 19, 0, 0, 0, 0, mtLocation)

			if year < 2026 {
				periods = append(periods, buildXcelCOTOUPeriods(year, coHolidays, 0.16430, 0.08218, 0.10481, 0.08218)...)
			} else if year == 2026 {
				// Pre-July 2026 baseline
				periods = append(periods, clipXcelPeriods(
					buildXcelCOTOUPeriods(year, coHolidays, 0.16430, 0.08218, 0.10481, 0.08218),
					yearStart, jul1,
				)...)
				// Effective 2026-07-01 Summary of Electric Rates
				periods = append(periods, clipXcelPeriods(
					buildXcelCOTOUPeriods(year, coHolidays, 0.36254, 0.13408, 0.31174, 0.11551),
					jul1, oct1,
				)...)
				// Effective 2026-10-01 Summary of Electric Rates
				periods = append(periods, clipXcelPeriods(
					buildXcelCOTOUPeriods(year, coHolidays, 0.36313, 0.14373, 0.31431, 0.12590),
					oct1, oct19,
				)...)
				// Effective 2026-10-19 Summary of Electric Rates (29.42% ECA + $0.01576/kWh GRSA-E)
				periods = append(periods, clipXcelPeriods(
					buildXcelCOTOUPeriods(year, coHolidays, 0.36441, 0.14501, 0.31559, 0.12718),
					oct19, yearEnd,
				)...)
			} else {
				periods = append(periods, buildXcelCOTOUPeriods(year, coHolidays, 0.36441, 0.14501, 0.31559, 0.12718)...)
			}

		// --- MINNESOTA (America/Chicago) ---
		// MPUC No. 2 Sheet 5-94 applies a 7.14% Interim Rate Surcharge to base energy, plus Sheet 5-91.1 monthly Fuel Cost Factors
		// and mandatory volumetric riders stepped in on their 2026 effective dates (TCR/RDF Apr 1, RES May 1, STUR Jun 1, CIP Aug 1).
		case "xcel_mn_standard", "xcel_mn_standard_heating":
			winterBaseDollarsPerKWH := 0.11364
			winterDescription := "Winter Standard Rate"
			if plan == "xcel_mn_standard_heating" {
				winterBaseDollarsPerKWH = 0.06537
				winterDescription = "Winter Heating Standard Rate"
			}
			for month := time.January; month <= time.December; month++ {
				fuelDollarsPerKWH := getXcelMNFuelDollarsPerKWH(year, month)
				baseDollarsPerKWH := winterBaseDollarsPerKWH
				desc := winterDescription
				if month >= time.June && month <= time.September {
					baseDollarsPerKWH = 0.13069
					desc = "Summer Standard Rate"
				}
				periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{
					{
						Year:               year,
						Months:             []time.Month{month},
						OtherDollarsPerKWH: xcelMNTotalDollarsPerKWH(baseDollarsPerKWH, fuelDollarsPerKWH, year, month),
						OtherDescription:   desc,
					},
				})...)
			}

		case "xcel_mn_tou", "xcel_mn_tou_heating":
			winterOnPeakBaseDollarsPerKWH := 0.21408
			winterOnPeakDescription := "Winter On-Peak"
			if plan == "xcel_mn_tou_heating" {
				winterOnPeakBaseDollarsPerKWH = 0.13577
				winterOnPeakDescription = "Winter Heating On-Peak"
			}
			for month := time.January; month <= time.December; month++ {
				fuelDollarsPerKWH := getXcelMNFuelDollarsPerKWH(year, month)
				offPeakTotalDollarsPerKWH := xcelMNTotalDollarsPerKWH(0.05171, fuelDollarsPerKWH, year, month)
				onPeakBaseDollarsPerKWH := winterOnPeakBaseDollarsPerKWH
				onPeakDesc := winterOnPeakDescription
				offPeakDesc := "Winter Off-Peak"
				holidayOffPeakDesc := "Winter Holiday Off-Peak"
				if month >= time.June && month <= time.September {
					onPeakBaseDollarsPerKWH = 0.25879
					onPeakDesc = "Summer On-Peak"
					offPeakDesc = "Summer Off-Peak"
					holidayOffPeakDesc = "Summer Holiday Off-Peak"
				}
				onPeakTotalDollarsPerKWH := xcelMNTotalDollarsPerKWH(onPeakBaseDollarsPerKWH, fuelDollarsPerKWH, year, month)

				periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{
					{
						Year:               year,
						Months:             []time.Month{month},
						SpecificDates:      nspHolidays,
						OtherName:          "Off-Peak",
						OtherDollarsPerKWH: offPeakTotalDollarsPerKWH,
						OtherDescription:   holidayOffPeakDesc,
					},
					{
						Year:             year,
						Months:           []time.Month{month},
						SpecificDates:    nspHolidays,
						SpecificDatesNot: true,
						HoursAndDays: []touSimplifiedHoursAndDays{
							{
								Name:          "On-Peak",
								Hours:         []types.UtilityHourPeriod{{HourStart: 9, HourEnd: 21}},
								Weekday:       true,
								DollarsPerKWH: onPeakTotalDollarsPerKWH,
								Description:   onPeakDesc,
							},
						},
						OtherName:          "Off-Peak",
						OtherDollarsPerKWH: offPeakTotalDollarsPerKWH,
						OtherDescription:   offPeakDesc,
					},
				})...)
			}

		case "xcel_mn_tou_3p", "xcel_mn_tou_3p_heating":
			// MPUC No. 2 6th Rev. Sheet 5-4.1 (Rate Codes A72 & A74):
			// Off-Peak: 00:00-06:00 daily; On-Peak: 18:00-21:00 Mon-Fri excl. NSP holidays; Mid-Peak: all other hours.
			winterOnPeakBaseDollarsPerKWH := 0.17314
			winterMidPeakBaseDollarsPerKWH := 0.11485
			winterOffPeakBaseDollarsPerKWH := 0.07479
			winterPrefix := "Winter"
			if plan == "xcel_mn_tou_3p_heating" {
				winterOnPeakBaseDollarsPerKWH = 0.06537
				winterMidPeakBaseDollarsPerKWH = 0.06537
				winterOffPeakBaseDollarsPerKWH = 0.06537
				winterPrefix = "Winter Heating"
			}
			for month := time.January; month <= time.December; month++ {
				fuelDollarsPerKWH := getXcelMNFuelDollarsPerKWH(year, month)
				onPeakBase := winterOnPeakBaseDollarsPerKWH
				midPeakBase := winterMidPeakBaseDollarsPerKWH
				offPeakBase := winterOffPeakBaseDollarsPerKWH
				seasonPrefix := winterPrefix
				if month >= time.June && month <= time.September {
					onPeakBase = 0.21329
					midPeakBase = 0.13468
					offPeakBase = 0.07479
					seasonPrefix = "Summer"
				}
				onPeakTotal := xcelMNTotalDollarsPerKWH(onPeakBase, fuelDollarsPerKWH, year, month)
				midPeakTotal := xcelMNTotalDollarsPerKWH(midPeakBase, fuelDollarsPerKWH, year, month)
				offPeakTotal := xcelMNTotalDollarsPerKWH(offPeakBase, fuelDollarsPerKWH, year, month)

				periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{
					{
						Year:          year,
						Months:        []time.Month{month},
						SpecificDates: nspHolidays,
						HoursAndDays: []touSimplifiedHoursAndDays{
							{
								Name:          "Off-Peak",
								Hours:         []types.UtilityHourPeriod{{HourStart: 0, HourEnd: 6}},
								DollarsPerKWH: offPeakTotal,
								Description:   seasonPrefix + " Holiday Off-Peak",
							},
						},
						OtherName:          "Mid-Peak",
						OtherDollarsPerKWH: midPeakTotal,
						OtherDescription:   seasonPrefix + " Holiday Mid-Peak",
					},
					{
						Year:             year,
						Months:           []time.Month{month},
						SpecificDates:    nspHolidays,
						SpecificDatesNot: true,
						HoursAndDays: []touSimplifiedHoursAndDays{
							{
								Name:          "Off-Peak",
								Hours:         []types.UtilityHourPeriod{{HourStart: 0, HourEnd: 6}},
								DollarsPerKWH: offPeakTotal,
								Description:   seasonPrefix + " Off-Peak",
							},
							{
								Name:          "On-Peak",
								Hours:         []types.UtilityHourPeriod{{HourStart: 18, HourEnd: 21}},
								Weekday:       true,
								DollarsPerKWH: onPeakTotal,
								Description:   seasonPrefix + " On-Peak",
							},
						},
						OtherName:          "Mid-Peak",
						OtherDollarsPerKWH: midPeakTotal,
						OtherDescription:   seasonPrefix + " Mid-Peak",
					},
				})...)
			}

		// --- NORTH DAKOTA (America/Chicago) ---
		// Pre-2026-10-01 periods are preserved; from 2026-10-01 onward, monthly Fuel Cost Charges plus
		// $0.004962/kWh mandatory riders ($0.003913 TCR Sheet 5-86 + $0.001049 RER Sheet 5-87) apply.
		case "xcel_nd_standard", "xcel_nd_standard_heating":
			yearStart := time.Date(year, time.January, 1, 0, 0, 0, 0, ctLocation)
			ndOct1 := time.Date(2026, time.October, 1, 0, 0, 0, 0, ctLocation)
			winterBase := 0.07937
			winterDesc := "Winter Standard Rate"
			if plan == "xcel_nd_standard_heating" {
				winterBase = 0.07236
				winterDesc = "Winter Heating Standard Rate"
			}
			preOctPeriods := buildPeriods(ctLocation, []touSimplifiedPeriod{
				{
					Year:               year,
					MonthStart:         time.June,
					MonthEnd:           time.September,
					OtherDollarsPerKWH: 0.09536,
					OtherDescription:   "Summer Standard Rate",
				},
				{
					Year:               year,
					MonthStart:         time.October,
					MonthEnd:           time.May,
					OtherDollarsPerKWH: winterBase,
					OtherDescription:   winterDesc,
				},
			})

			if year < 2026 {
				periods = append(periods, preOctPeriods...)
			} else if year == 2026 {
				periods = append(periods, clipXcelPeriods(preOctPeriods, yearStart, ndOct1)...)
				for month := time.October; month <= time.December; month++ {
					adder := getXcelNDFuelDollarsPerKWH(year, month) + xcelNDRidersDollarsPerKWH
					periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{
						{
							Year:               year,
							Months:             []time.Month{month},
							OtherDollarsPerKWH: winterBase + adder,
							OtherDescription:   winterDesc,
						},
					})...)
				}
			} else {
				for month := time.January; month <= time.December; month++ {
					adder := getXcelNDFuelDollarsPerKWH(year, month) + xcelNDRidersDollarsPerKWH
					base := winterBase
					desc := winterDesc
					if month >= time.June && month <= time.September {
						base = 0.09536
						desc = "Summer Standard Rate"
					}
					periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{
						{
							Year:               year,
							Months:             []time.Month{month},
							OtherDollarsPerKWH: base + adder,
							OtherDescription:   desc,
						},
					})...)
				}
			}

		case "xcel_nd_tou", "xcel_nd_tou_heating":
			yearStart := time.Date(year, time.January, 1, 0, 0, 0, 0, ctLocation)
			ndOct1 := time.Date(2026, time.October, 1, 0, 0, 0, 0, ctLocation)
			winterOnPeakBase := 0.13908
			winterOnPeakDesc := "Winter On-Peak"
			if plan == "xcel_nd_tou_heating" {
				winterOnPeakBase = 0.12418
				winterOnPeakDesc = "Winter Heating On-Peak"
			}
			preOctPeriods := buildXcelSDTOUPeriods(year, nspHolidays, 0.18180, winterOnPeakBase, 0.04365, winterOnPeakDesc)

			if year < 2026 {
				periods = append(periods, preOctPeriods...)
			} else if year == 2026 {
				periods = append(periods, clipXcelPeriods(preOctPeriods, yearStart, ndOct1)...)
				for month := time.October; month <= time.December; month++ {
					adder := getXcelNDFuelDollarsPerKWH(year, month) + xcelNDRidersDollarsPerKWH
					periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{
						{
							Year:               year,
							Months:             []time.Month{month},
							SpecificDates:      nspHolidays,
							OtherName:          "Off-Peak",
							OtherDollarsPerKWH: 0.04365 + adder,
							OtherDescription:   "Winter Holiday Off-Peak",
						},
						{
							Year:             year,
							Months:           []time.Month{month},
							SpecificDates:    nspHolidays,
							SpecificDatesNot: true,
							HoursAndDays: []touSimplifiedHoursAndDays{
								{
									Name:          "On-Peak",
									Hours:         []types.UtilityHourPeriod{{HourStart: 9, HourEnd: 21}},
									Weekday:       true,
									DollarsPerKWH: winterOnPeakBase + adder,
									Description:   winterOnPeakDesc,
								},
							},
							OtherName:          "Off-Peak",
							OtherDollarsPerKWH: 0.04365 + adder,
							OtherDescription:   "Winter Off-Peak",
						},
					})...)
				}
			} else {
				for month := time.January; month <= time.December; month++ {
					adder := getXcelNDFuelDollarsPerKWH(year, month) + xcelNDRidersDollarsPerKWH
					onPeakBase := winterOnPeakBase
					onPeakDesc := winterOnPeakDesc
					offPeakDesc := "Winter Off-Peak"
					holidayOffPeakDesc := "Winter Holiday Off-Peak"
					if month >= time.June && month <= time.September {
						onPeakBase = 0.18180
						onPeakDesc = "Summer On-Peak"
						offPeakDesc = "Summer Off-Peak"
						holidayOffPeakDesc = "Summer Holiday Off-Peak"
					}
					periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{
						{
							Year:               year,
							Months:             []time.Month{month},
							SpecificDates:      nspHolidays,
							OtherName:          "Off-Peak",
							OtherDollarsPerKWH: 0.04365 + adder,
							OtherDescription:   holidayOffPeakDesc,
						},
						{
							Year:             year,
							Months:           []time.Month{month},
							SpecificDates:    nspHolidays,
							SpecificDatesNot: true,
							HoursAndDays: []touSimplifiedHoursAndDays{
								{
									Name:          "On-Peak",
									Hours:         []types.UtilityHourPeriod{{HourStart: 9, HourEnd: 21}},
									Weekday:       true,
									DollarsPerKWH: onPeakBase + adder,
									Description:   onPeakDesc,
								},
							},
							OtherName:          "Off-Peak",
							OtherDollarsPerKWH: 0.04365 + adder,
							OtherDescription:   offPeakDesc,
						},
					})...)
				}
			}

		// --- SOUTH DAKOTA (America/Chicago) ---
		// SDPUC No. 2 Docket EL25-024 updates residential Standard and TOD schedules effective 2026-07-01.
		// Pre-2026-10-01 periods are preserved; from 2026-10-01 through 2026-12-31, monthly Fuel Cost Charges
		// (Oct $0.01449, Nov $0.02026, Dec $0.02220/kWh) plus -$0.005125/kWh net riders ($0.001067 TCR +
		// $0.000427 DSM - $0.006619 Infrastructure Rider) apply. Effective 2027-01-01, Dec 2026 fuel ($0.02220/kWh)
		// carries forward until superseded and net riders update to -$0.004384/kWh ($0.002065 TCR per EL26-025 +
		// $0.000170 DSM per EL26-022 - $0.006619 Infrastructure Rider with EL26-030 pending for 2027-03-01).
		case "xcel_sd_standard":
			yearStart := time.Date(year, time.January, 1, 0, 0, 0, 0, ctLocation)
			sdJul1 := time.Date(2026, time.July, 1, 0, 0, 0, 0, ctLocation)
			sdOct1 := time.Date(2026, time.October, 1, 0, 0, 0, 0, ctLocation)

			preJulPeriods := buildPeriods(ctLocation, []touSimplifiedPeriod{
				{
					Year:               year,
					MonthStart:         time.June,
					MonthEnd:           time.September,
					OtherDollarsPerKWH: 0.11153,
					OtherDescription:   "Summer Standard Rate",
				},
				{
					Year:               year,
					MonthStart:         time.October,
					MonthEnd:           time.May,
					OtherDollarsPerKWH: 0.09585,
					OtherDescription:   "Winter Standard Rate (<1000 kWh)",
				},
			})
			postJulPeriods := buildPeriods(ctLocation, []touSimplifiedPeriod{
				{
					Year:               year,
					MonthStart:         time.June,
					MonthEnd:           time.September,
					OtherDollarsPerKWH: 0.13655,
					OtherDescription:   "Summer Standard Rate",
				},
				{
					Year:               year,
					MonthStart:         time.October,
					MonthEnd:           time.May,
					OtherDollarsPerKWH: 0.12096,
					OtherDescription:   "Winter Standard Rate (<1000 kWh)",
				},
			})

			if year < 2026 {
				periods = append(periods, preJulPeriods...)
			} else if year == 2026 {
				periods = append(periods, clipXcelPeriods(preJulPeriods, yearStart, sdJul1)...)
				periods = append(periods, clipXcelPeriods(postJulPeriods, sdJul1, sdOct1)...)
				for month := time.October; month <= time.December; month++ {
					adder := getXcelSDFuelDollarsPerKWH(year, month) + xcelSDRidersDollarsPerKWH
					periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{
						{
							Year:               year,
							Months:             []time.Month{month},
							OtherDollarsPerKWH: 0.12096 + adder,
							OtherDescription:   "Winter Standard Rate (<1000 kWh)",
						},
					})...)
				}
			} else {
				for month := time.January; month <= time.December; month++ {
					adder := getXcelSDFuelDollarsPerKWH(year, month) + xcelSD2027RidersDollarsPerKWH
					base := 0.12096
					desc := "Winter Standard Rate (<1000 kWh)"
					if month >= time.June && month <= time.September {
						base = 0.13655
						desc = "Summer Standard Rate"
					}
					periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{
						{
							Year:               year,
							Months:             []time.Month{month},
							OtherDollarsPerKWH: base + adder,
							OtherDescription:   desc,
						},
					})...)
				}
			}

		case "xcel_sd_tou", "xcel_sd_tou_heating":
			yearStart := time.Date(year, time.January, 1, 0, 0, 0, 0, ctLocation)
			sdJul1 := time.Date(2026, time.July, 1, 0, 0, 0, 0, ctLocation)
			sdOct1 := time.Date(2026, time.October, 1, 0, 0, 0, 0, ctLocation)

			preJulWinterOnPeak := 0.17590
			postJulWinterOnPeak := 0.20738
			winterOnPeakDesc := "Winter On-Peak"
			if plan == "xcel_sd_tou_heating" {
				preJulWinterOnPeak = 0.15839
				postJulWinterOnPeak = 0.19427
				winterOnPeakDesc = "Winter Heating On-Peak"
			}

			preJulPeriods := buildXcelSDTOUPeriods(year, nspHolidays, 0.21806, preJulWinterOnPeak, 0.04610, winterOnPeakDesc)
			postJulPeriods := buildXcelSDTOUPeriods(year, nspHolidays, 0.24724, postJulWinterOnPeak, 0.06210, winterOnPeakDesc)

			if year < 2026 {
				periods = append(periods, preJulPeriods...)
			} else if year == 2026 {
				periods = append(periods, clipXcelPeriods(preJulPeriods, yearStart, sdJul1)...)
				periods = append(periods, clipXcelPeriods(postJulPeriods, sdJul1, sdOct1)...)
				for month := time.October; month <= time.December; month++ {
					adder := getXcelSDFuelDollarsPerKWH(year, month) + xcelSDRidersDollarsPerKWH
					periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{
						{
							Year:               year,
							Months:             []time.Month{month},
							SpecificDates:      nspHolidays,
							OtherName:          "Off-Peak",
							OtherDollarsPerKWH: 0.06210 + adder,
							OtherDescription:   "Winter Holiday Off-Peak",
						},
						{
							Year:             year,
							Months:           []time.Month{month},
							SpecificDates:    nspHolidays,
							SpecificDatesNot: true,
							HoursAndDays: []touSimplifiedHoursAndDays{
								{
									Name:          "On-Peak",
									Hours:         []types.UtilityHourPeriod{{HourStart: 9, HourEnd: 21}},
									Weekday:       true,
									DollarsPerKWH: postJulWinterOnPeak + adder,
									Description:   winterOnPeakDesc,
								},
							},
							OtherName:          "Off-Peak",
							OtherDollarsPerKWH: 0.06210 + adder,
							OtherDescription:   "Winter Off-Peak",
						},
					})...)
				}
			} else {
				for month := time.January; month <= time.December; month++ {
					adder := getXcelSDFuelDollarsPerKWH(year, month) + xcelSD2027RidersDollarsPerKWH
					onPeakBase := postJulWinterOnPeak
					onPeakDesc := winterOnPeakDesc
					offPeakDesc := "Winter Off-Peak"
					holidayOffPeakDesc := "Winter Holiday Off-Peak"
					if month >= time.June && month <= time.September {
						onPeakBase = 0.24724
						onPeakDesc = "Summer On-Peak"
						offPeakDesc = "Summer Off-Peak"
						holidayOffPeakDesc = "Summer Holiday Off-Peak"
					}
					periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{
						{
							Year:               year,
							Months:             []time.Month{month},
							SpecificDates:      nspHolidays,
							OtherName:          "Off-Peak",
							OtherDollarsPerKWH: 0.06210 + adder,
							OtherDescription:   holidayOffPeakDesc,
						},
						{
							Year:             year,
							Months:           []time.Month{month},
							SpecificDates:    nspHolidays,
							SpecificDatesNot: true,
							HoursAndDays: []touSimplifiedHoursAndDays{
								{
									Name:          "On-Peak",
									Hours:         []types.UtilityHourPeriod{{HourStart: 9, HourEnd: 21}},
									Weekday:       true,
									DollarsPerKWH: onPeakBase + adder,
									Description:   onPeakDesc,
								},
							},
							OtherName:          "Off-Peak",
							OtherDollarsPerKWH: 0.06210 + adder,
							OtherDescription:   offPeakDesc,
						},
					})...)
				}
			}

		// --- MICHIGAN (America/Chicago) ---
		// M.P.S.C. No. 2 Section D:
		// Delivery = $0.0581/kWh; EWR = $0.0000/kWh before 2026-10-01 and $0.0080/kWh from 2026-10-01 (Sheet D-3.1);
		// PSCR = -$0.01009/kWh before 2026-11-01, -$0.02500/kWh in Nov–Dec 2026 (Sheet D-2.0), and -$0.00740/kWh from 2027-01-01 (Case U-22084).
		case "xcel_mi_standard":
			miLocPtr := ctLocation
			yearStart := time.Date(year, time.January, 1, 0, 0, 0, 0, miLocPtr)
			yearEnd := time.Date(year+1, time.January, 1, 0, 0, 0, 0, miLocPtr)
			miOct1 := time.Date(2026, time.October, 1, 0, 0, 0, 0, miLocPtr)
			miNov1 := time.Date(2026, time.November, 1, 0, 0, 0, 0, miLocPtr)

			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Start:       yearStart,
					End:         yearEnd,
					LocationPtr: miLocPtr,
				},
				DollarsPerKWH: 0.09425,
				Description:   "Michigan Standard Supply Rate",
			})

			const miDeliveryDollarsPerKWH = 0.0581
			if year < 2026 {
				periods = append(periods, types.UtilityFeesPeriod{
					TimePeriod:     types.TimePeriod{Start: yearStart, End: yearEnd, LocationPtr: miLocPtr},
					DollarsPerKWH:  miDeliveryDollarsPerKWH - 0.01009,
					GridAdditional: true,
					Description:    "Michigan Standard Delivery & PSCR Charge",
				})
			} else if year == 2026 {
				periods = append(periods,
					types.UtilityFeesPeriod{
						TimePeriod:     types.TimePeriod{Start: yearStart, End: miOct1, LocationPtr: miLocPtr},
						DollarsPerKWH:  miDeliveryDollarsPerKWH - 0.01009,
						GridAdditional: true,
						Description:    "Michigan Standard Delivery & PSCR Charge",
					},
					types.UtilityFeesPeriod{
						TimePeriod:     types.TimePeriod{Start: miOct1, End: miNov1, LocationPtr: miLocPtr},
						DollarsPerKWH:  miDeliveryDollarsPerKWH + 0.008 - 0.01009,
						GridAdditional: true,
						Description:    "Michigan Standard Delivery, EWR & PSCR Charge",
					},
					types.UtilityFeesPeriod{
						TimePeriod:     types.TimePeriod{Start: miNov1, End: yearEnd, LocationPtr: miLocPtr},
						DollarsPerKWH:  miDeliveryDollarsPerKWH + 0.008 - 0.02500,
						GridAdditional: true,
						Description:    "Michigan Standard Delivery, EWR & PSCR Charge",
					},
				)
			} else {
				periods = append(periods, types.UtilityFeesPeriod{
					TimePeriod:     types.TimePeriod{Start: yearStart, End: yearEnd, LocationPtr: miLocPtr},
					DollarsPerKWH:  miDeliveryDollarsPerKWH + 0.008 - 0.00740,
					GridAdditional: true,
					Description:    "Michigan Standard Delivery, EWR & PSCR Charge",
				})
			}

		case "xcel_mi_tou":
			miLocPtr := ctLocation
			yearStart := time.Date(year, time.January, 1, 0, 0, 0, 0, miLocPtr)
			yearEnd := time.Date(year+1, time.January, 1, 0, 0, 0, 0, miLocPtr)
			miOct1 := time.Date(2026, time.October, 1, 0, 0, 0, 0, miLocPtr)
			miNov1 := time.Date(2026, time.November, 1, 0, 0, 0, 0, miLocPtr)

			const miDeliveryDollarsPerKWH = 0.0581
			if year < 2026 {
				periods = append(periods, types.UtilityFeesPeriod{
					TimePeriod:     types.TimePeriod{Start: yearStart, End: yearEnd, LocationPtr: miLocPtr},
					DollarsPerKWH:  miDeliveryDollarsPerKWH - 0.01009,
					GridAdditional: true,
					Description:    "Michigan TOU Delivery & PSCR Charge",
				})
			} else if year == 2026 {
				periods = append(periods,
					types.UtilityFeesPeriod{
						TimePeriod:     types.TimePeriod{Start: yearStart, End: miOct1, LocationPtr: miLocPtr},
						DollarsPerKWH:  miDeliveryDollarsPerKWH - 0.01009,
						GridAdditional: true,
						Description:    "Michigan TOU Delivery & PSCR Charge",
					},
					types.UtilityFeesPeriod{
						TimePeriod:     types.TimePeriod{Start: miOct1, End: miNov1, LocationPtr: miLocPtr},
						DollarsPerKWH:  miDeliveryDollarsPerKWH + 0.008 - 0.01009,
						GridAdditional: true,
						Description:    "Michigan TOU Delivery, EWR & PSCR Charge",
					},
					types.UtilityFeesPeriod{
						TimePeriod:     types.TimePeriod{Start: miNov1, End: yearEnd, LocationPtr: miLocPtr},
						DollarsPerKWH:  miDeliveryDollarsPerKWH + 0.008 - 0.02500,
						GridAdditional: true,
						Description:    "Michigan TOU Delivery, EWR & PSCR Charge",
					},
				)
			} else {
				periods = append(periods, types.UtilityFeesPeriod{
					TimePeriod:     types.TimePeriod{Start: yearStart, End: yearEnd, LocationPtr: miLocPtr},
					DollarsPerKWH:  miDeliveryDollarsPerKWH + 0.008 - 0.00740,
					GridAdditional: true,
					Description:    "Michigan TOU Delivery, EWR & PSCR Charge",
				})
			}

			// Generate on-peak and off-peak supply periods based on option
			peakHours := getXcelMIPeakHours(options.PeakPeriodOption)

			// Weekday Non-Holiday On-Peak
			periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{{
				Year:             year,
				MonthStart:       time.January,
				MonthEnd:         time.December,
				SpecificDates:    nspHolidays,
				SpecificDatesNot: true,
				HoursAndDays: []touSimplifiedHoursAndDays{{
					Name:          "On-Peak",
					Hours:         []types.UtilityHourPeriod{peakHours},
					Weekday:       true,
					DollarsPerKWH: 0.1607,
					Description:   "Michigan Supply On-Peak",
				}},
				OtherName:          "Off-Peak",
				OtherDollarsPerKWH: 0.0402,
				OtherDescription:   "Michigan Supply Off-Peak",
			}})...)

			// Holidays and Weekends Off-Peak
			periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{{
				Year:               year,
				MonthStart:         time.January,
				MonthEnd:           time.December,
				SpecificDates:      nspHolidays,
				OtherName:          "Off-Peak",
				OtherDollarsPerKWH: 0.0402,
				OtherDescription:   "Michigan Supply Holiday Off-Peak",
			}})...)

		// --- WISCONSIN (America/Chicago) ---
		// PSCW Docket 4220-UR-127 sets 2027 step rates effective 2027-01-01 ($0.077400 delivery,
		// $0.101300/$0.088500 Rg-1 supply, and $0.190900/$0.163100/$0.037700 Rg-2 supply).
		case "xcel_wi_standard":
			wiDeliveryDollarsPerKWH := 0.065500
			wiSummerSupplyDollarsPerKWH := 0.097900
			wiWinterSupplyDollarsPerKWH := 0.085400
			if year >= 2027 {
				wiDeliveryDollarsPerKWH = 0.077400
				wiSummerSupplyDollarsPerKWH = 0.101300
				wiWinterSupplyDollarsPerKWH = 0.088500
			}

			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Start:       time.Date(year, time.January, 1, 0, 0, 0, 0, ctLocation),
					End:         time.Date(year+1, time.January, 1, 0, 0, 0, 0, ctLocation),
					LocationPtr: ctLocation,
				},
				DollarsPerKWH:  wiDeliveryDollarsPerKWH,
				GridAdditional: true,
				Description:    "Wisconsin Delivery Charge",
			})

			periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{
				{
					Year:               year,
					MonthStart:         time.June,
					MonthEnd:           time.September,
					OtherDollarsPerKWH: wiSummerSupplyDollarsPerKWH,
					OtherDescription:   "Wisconsin Supply Summer Rate",
				},
				{
					Year:               year,
					MonthStart:         time.October,
					MonthEnd:           time.May,
					OtherDollarsPerKWH: wiWinterSupplyDollarsPerKWH,
					OtherDescription:   "Wisconsin Supply Winter Rate",
				},
			})...)

		case "xcel_wi_tou":
			wiDeliveryDollarsPerKWH := 0.065500
			wiSummerOnPeakDollarsPerKWH := 0.185500
			wiWinterOnPeakDollarsPerKWH := 0.158300
			wiOffPeakDollarsPerKWH := 0.037500
			if year >= 2027 {
				wiDeliveryDollarsPerKWH = 0.077400
				wiSummerOnPeakDollarsPerKWH = 0.190900
				wiWinterOnPeakDollarsPerKWH = 0.163100
				wiOffPeakDollarsPerKWH = 0.037700
			}

			// Under Schedule Pg-1 TOU net energy billing (tou_net), fold delivery into the single base period
			// so ExportRateDollars credits full retail (supply + delivery) within each TOU bucket while keeping 1 base period.
			wiScheme := defaultXcelNetMeteringScheme(plan, options.NetMeteringScheme)
			baseDeliveryAdder := 0.0
			if wiScheme == "tou_net" {
				baseDeliveryAdder = wiDeliveryDollarsPerKWH
			} else {
				periods = append(periods, types.UtilityFeesPeriod{
					TimePeriod: types.TimePeriod{
						Start:       time.Date(year, time.January, 1, 0, 0, 0, 0, ctLocation),
						End:         time.Date(year+1, time.January, 1, 0, 0, 0, 0, ctLocation),
						LocationPtr: ctLocation,
					},
					DollarsPerKWH:  wiDeliveryDollarsPerKWH,
					GridAdditional: true,
					Description:    "Wisconsin Delivery Charge",
				})
			}

			wiPeakHours := getXcelWIPeakHours(options.PeakPeriodOption)
			periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{
				{
					Year:               year,
					MonthStart:         time.June,
					MonthEnd:           time.September,
					SpecificDates:      nspHolidays,
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: wiOffPeakDollarsPerKWH + baseDeliveryAdder,
					OtherDescription:   "Wisconsin Supply Holiday Off-Peak",
				},
				{
					Year:             year,
					MonthStart:       time.June,
					MonthEnd:         time.September,
					SpecificDates:    nspHolidays,
					SpecificDatesNot: true,
					HoursAndDays: []touSimplifiedHoursAndDays{
						{
							Name:          "On-Peak",
							Hours:         []types.UtilityHourPeriod{wiPeakHours},
							Weekday:       true,
							DollarsPerKWH: wiSummerOnPeakDollarsPerKWH + baseDeliveryAdder,
							Description:   "Wisconsin Supply Summer On-Peak",
						},
					},
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: wiOffPeakDollarsPerKWH + baseDeliveryAdder,
					OtherDescription:   "Wisconsin Supply Summer Off-Peak",
				},
				{
					Year:               year,
					MonthStart:         time.October,
					MonthEnd:           time.May,
					SpecificDates:      nspHolidays,
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: wiOffPeakDollarsPerKWH + baseDeliveryAdder,
					OtherDescription:   "Wisconsin Supply Holiday Off-Peak",
				},
				{
					Year:             year,
					MonthStart:       time.October,
					MonthEnd:         time.May,
					SpecificDates:    nspHolidays,
					SpecificDatesNot: true,
					HoursAndDays: []touSimplifiedHoursAndDays{
						{
							Name:          "On-Peak",
							Hours:         []types.UtilityHourPeriod{wiPeakHours},
							Weekday:       true,
							DollarsPerKWH: wiWinterOnPeakDollarsPerKWH + baseDeliveryAdder,
							Description:   "Wisconsin Supply Winter On-Peak",
						},
					},
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: wiOffPeakDollarsPerKWH + baseDeliveryAdder,
					OtherDescription:   "Wisconsin Supply Winter Off-Peak",
				},
			})...)

		// --- TEXAS (America/Chicago) ---
		case "xcel_tx_standard":
			periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{
				{
					Year:               year,
					MonthStart:         time.June,
					MonthEnd:           time.September,
					OtherDollarsPerKWH: 0.114967,
					OtherDescription:   "Texas Supply Summer Rate",
				},
				{
					Year:               year,
					MonthStart:         time.October,
					MonthEnd:           time.May,
					OtherDollarsPerKWH: 0.098842,
					OtherDescription:   "Texas Supply Winter Rate",
				},
			})...)

		case "xcel_tx_tou":
			// Summer (June 1 - Sept 30)
			summerHolidayPeriod := touSimplifiedPeriod{
				Year:               year,
				MonthStart:         time.June,
				MonthEnd:           time.September,
				SpecificDates:      nspHolidays,
				OtherName:          "Off-Peak",
				OtherDollarsPerKWH: 0.082251,
				OtherDescription:   "Texas Supply Summer Holiday Off-Peak",
			}
			summerRegularPeriod := touSimplifiedPeriod{
				Year:             year,
				MonthStart:       time.June,
				MonthEnd:         time.September,
				SpecificDates:    nspHolidays,
				SpecificDatesNot: true,
				HoursAndDays: []touSimplifiedHoursAndDays{
					{
						Name: "On-Peak",
						// On-Peak: 1 PM - 7 PM weekdays
						Hours:         []types.UtilityHourPeriod{{HourStart: 13, HourEnd: 19}},
						Weekday:       true,
						DollarsPerKWH: 0.25826,
						Description:   "Texas Supply Summer On-Peak",
					},
				},
				OtherName:          "Off-Peak",
				OtherDollarsPerKWH: 0.082251,
				OtherDescription:   "Texas Supply Summer Off-Peak",
			}
			// Winter (Oct 1 - May 31)
			winterPeriod := touSimplifiedPeriod{
				Year:               year,
				MonthStart:         time.October,
				MonthEnd:           time.May,
				OtherName:          "Off-Peak",
				OtherDollarsPerKWH: 0.082251,
				OtherDescription:   "Texas Supply Winter Off-Peak",
			}
			periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{summerHolidayPeriod, summerRegularPeriod, winterPeriod})...)
		}

		if plan == "xcel_tx_standard" || plan == "xcel_tx_tou" {
			yearStart := time.Date(year, time.January, 1, 0, 0, 0, 0, ctLocation)
			yearEnd := time.Date(year+1, time.January, 1, 0, 0, 0, 0, ctLocation)

			// Monthly Secondary Fuel Cost Recovery Factor per SPS Sheet IV-69 Rev. 61 & 2026 Fuel Factors table.
			for month := time.January; month <= time.December; month++ {
				fuelDollarsPerKWH := getXcelTXNetBillingRate(year, month)
				startMonth := time.Date(year, month, 1, 0, 0, 0, 0, ctLocation)
				endMonth := time.Date(year, month+1, 1, 0, 0, 0, 0, ctLocation)
				periods = append(periods, types.UtilityFeesPeriod{
					TimePeriod: types.TimePeriod{
						Start:       startMonth,
						End:         endMonth,
						LocationPtr: ctLocation,
					},
					DollarsPerKWH:  fuelDollarsPerKWH,
					GridAdditional: true,
					Description:    fmt.Sprintf("Texas Fuel Cost Recovery Factor (%s)", month.String()[:3]),
				})
			}

			// PUCT Volumetric Riders:
			// EECRF: $0.001382/kWh (Sheet IV-195 Rev. 15, eff. 2026-01-01)
			// DCRF:  $0.005740/kWh (Sheet IV-231 Rev. 3, eff. 2025-12-12)
			// GCRR:  $0.003117/kWh (Sheet IV-236 Original, eff. 2026-04-01)
			// TCRF:  $0.004428/kWh (Sheet IV-234 Rev. 1, eff. 2026-07-10)
			txJan1 := time.Date(2026, time.January, 1, 0, 0, 0, 0, ctLocation)
			txApr1 := time.Date(2026, time.April, 1, 0, 0, 0, 0, ctLocation)
			txJul10 := time.Date(2026, time.July, 10, 0, 0, 0, 0, ctLocation)

			periods = append(periods, clipXcelPeriods([]types.UtilityFeesPeriod{
				{
					TimePeriod:     types.TimePeriod{Start: yearStart, End: yearEnd, LocationPtr: ctLocation},
					DollarsPerKWH:  0.001382,
					GridAdditional: true,
					Description:    "Texas EECRF Rider",
				},
			}, txJan1, time.Time{})...)

			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod:     types.TimePeriod{Start: yearStart, End: yearEnd, LocationPtr: ctLocation},
				DollarsPerKWH:  0.005740,
				GridAdditional: true,
				Description:    "Texas DCRF Rider",
			})

			periods = append(periods, clipXcelPeriods([]types.UtilityFeesPeriod{
				{
					TimePeriod:     types.TimePeriod{Start: yearStart, End: yearEnd, LocationPtr: ctLocation},
					DollarsPerKWH:  0.003117,
					GridAdditional: true,
					Description:    "Texas GCRR Rider",
				},
			}, txApr1, time.Time{})...)

			periods = append(periods, clipXcelPeriods([]types.UtilityFeesPeriod{
				{
					TimePeriod:     types.TimePeriod{Start: yearStart, End: yearEnd, LocationPtr: ctLocation},
					DollarsPerKWH:  0.004428,
					GridAdditional: true,
					Description:    "Texas TCRF Rider",
				},
			}, txJul10, time.Time{})...)

			// PUCT Docket No. 59422 Original Sheet IV-239: -$0.005140/kWh TCRF Refund across December 1–31, 2026.
			if year == 2026 {
				periods = append(periods, types.UtilityFeesPeriod{
					TimePeriod: types.TimePeriod{
						Start:       time.Date(2026, time.December, 1, 0, 0, 0, 0, ctLocation),
						End:         time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation),
						LocationPtr: ctLocation,
					},
					DollarsPerKWH:  -0.005140,
					GridAdditional: true,
					Description:    "Texas TCRF Refund Rider (Docket 59422)",
				})
			}
		}
	}

	// --- SOLAR EXPORT PLANS (Separate Generation Credits) ---
	scheme := defaultXcelNetMeteringScheme(plan, options.NetMeteringScheme)

	switch scheme {
	case "mn_occasional":
		// Pre-2026-04-01: flat $0.0360/kWh.
		// Effective 2026-04-01 (MPUC No. 2 33rd Rev. Sheet 9-3 Rate Code A51):
		// Summer (Jun-Sep) $0.03794/kWh, Winter (Oct-May) $0.03572/kWh.
		mnApr1 := time.Date(2026, time.April, 1, 0, 0, 0, 0, ctLocation)
		for _, year := range years {
			yearStart := time.Date(year, time.January, 1, 0, 0, 0, 0, ctLocation)
			yearEnd := time.Date(year+1, time.January, 1, 0, 0, 0, 0, ctLocation)

			preAprPeriods := []types.UtilityFeesPeriod{{
				TimePeriod: types.TimePeriod{
					Start:       yearStart,
					End:         yearEnd,
					LocationPtr: ctLocation,
				},
				DollarsPerKWH:            0.0360,
				SeparateGenerationCredit: true,
				Description:              "Minnesota Occasional Delivery Solar Export Credit",
			}}
			postAprPeriods := buildPeriods(ctLocation, []touSimplifiedPeriod{
				{
					Year:                               year,
					MonthStart:                         time.June,
					MonthEnd:                           time.September,
					OnlySeparateGenerationCredit:       true,
					OtherGenerationCreditDollarsPerKWH: 0.03794,
					OtherDescription:                   "Minnesota Occasional Delivery Summer Solar Export Credit (A51)",
				},
				{
					Year:                               year,
					MonthStart:                         time.October,
					MonthEnd:                           time.May,
					OnlySeparateGenerationCredit:       true,
					OtherGenerationCreditDollarsPerKWH: 0.03572,
					OtherDescription:                   "Minnesota Occasional Delivery Winter Solar Export Credit (A51)",
				},
			})

			if year < 2026 {
				periods = append(periods, preAprPeriods...)
			} else if year == 2026 {
				periods = append(periods, clipXcelPeriods(preAprPeriods, yearStart, mnApr1)...)
				periods = append(periods, clipXcelPeriods(postAprPeriods, mnApr1, yearEnd)...)
			} else {
				periods = append(periods, postAprPeriods...)
			}
		}

	case "mn_time_of_delivery":
		if plan == "xcel_mn_tou_3p" || plan == "xcel_mn_tou_3p_heating" {
			// MPUC No. 2 33rd Rev. Sheet 9-3 Rate Code A57 (Sale to Company After Customer Self-Use for 3-Period TOU):
			// Summer (Jun-Sep): On-Peak $0.05262, Mid-Peak $0.04171, Off-Peak $0.02330/kWh.
			// Winter (Oct-May): On-Peak $0.04354, Mid-Peak $0.03840, Off-Peak $0.02629/kWh.
			for _, year := range years {
				holidays := getXcelNSPHolidays(year)
				periods = append(periods, buildXcelMN3PExportPeriods(
					year, holidays,
					0.05262, 0.04171, 0.02330,
					0.04354, 0.03840, 0.02629,
					"TOU Delivery (A57)",
				)...)
			}
		} else {
			// Pre-2026-04-01: On-Peak $0.0527/kWh, Off-Peak $0.0302/kWh.
			// Effective 2026-04-01 (MPUC No. 2 33rd Rev. Sheet 9-3 Rate Code A52, 09:00-21:00 weekdays excl. NSP holidays):
			// Summer (Jun-Sep): On-Peak $0.05143/kWh, Off-Peak $0.03065/kWh.
			// Winter (Oct-May): On-Peak $0.04307/kWh, Off-Peak $0.03186/kWh.
			mnApr1 := time.Date(2026, time.April, 1, 0, 0, 0, 0, ctLocation)
			for _, year := range years {
				holidays := getXcelNSPHolidays(year)
				yearStart := time.Date(year, time.January, 1, 0, 0, 0, 0, ctLocation)
				yearEnd := time.Date(year+1, time.January, 1, 0, 0, 0, 0, ctLocation)

				preAprPeriods := buildPeriods(ctLocation, []touSimplifiedPeriod{
					{
						Year:                               year,
						MonthStart:                         time.January,
						MonthEnd:                           time.December,
						SpecificDates:                      holidays,
						OtherGenerationCreditDollarsPerKWH: 0.0302,
						OnlySeparateGenerationCredit:       true,
						OtherDescription:                   "Minnesota TOD Export Credit (Holiday Off-Peak)",
					},
					{
						Year:                         year,
						MonthStart:                   time.January,
						MonthEnd:                     time.December,
						SpecificDates:                holidays,
						SpecificDatesNot:             true,
						OnlySeparateGenerationCredit: true,
						HoursAndDays: []touSimplifiedHoursAndDays{{
							Hours:                         []types.UtilityHourPeriod{{HourStart: 9, HourEnd: 21}},
							Weekday:                       true,
							GenerationCreditDollarsPerKWH: 0.0527,
							Description:                   "Minnesota TOD Export Credit (On-Peak)",
						}},
						OtherGenerationCreditDollarsPerKWH: 0.0302,
						OtherDescription:                   "Minnesota TOD Export Credit (Off-Peak)",
					},
				})

				postAprPeriods := buildPeriods(ctLocation, []touSimplifiedPeriod{
					{
						Year:                               year,
						MonthStart:                         time.June,
						MonthEnd:                           time.September,
						SpecificDates:                      holidays,
						OtherGenerationCreditDollarsPerKWH: 0.03065,
						OnlySeparateGenerationCredit:       true,
						OtherDescription:                   "Minnesota TOD Summer Export Credit (Holiday Off-Peak)",
					},
					{
						Year:                         year,
						MonthStart:                   time.June,
						MonthEnd:                     time.September,
						SpecificDates:                holidays,
						SpecificDatesNot:             true,
						OnlySeparateGenerationCredit: true,
						HoursAndDays: []touSimplifiedHoursAndDays{{
							Hours:                         []types.UtilityHourPeriod{{HourStart: 9, HourEnd: 21}},
							Weekday:                       true,
							GenerationCreditDollarsPerKWH: 0.05143,
							Description:                   "Minnesota TOD Summer Export Credit (On-Peak)",
						}},
						OtherGenerationCreditDollarsPerKWH: 0.03065,
						OtherDescription:                   "Minnesota TOD Summer Export Credit (Off-Peak)",
					},
					{
						Year:                               year,
						MonthStart:                         time.October,
						MonthEnd:                           time.May,
						SpecificDates:                      holidays,
						OtherGenerationCreditDollarsPerKWH: 0.03186,
						OnlySeparateGenerationCredit:       true,
						OtherDescription:                   "Minnesota TOD Winter Export Credit (Holiday Off-Peak)",
					},
					{
						Year:                         year,
						MonthStart:                   time.October,
						MonthEnd:                     time.May,
						SpecificDates:                holidays,
						SpecificDatesNot:             true,
						OnlySeparateGenerationCredit: true,
						HoursAndDays: []touSimplifiedHoursAndDays{{
							Hours:                         []types.UtilityHourPeriod{{HourStart: 9, HourEnd: 21}},
							Weekday:                       true,
							GenerationCreditDollarsPerKWH: 0.04307,
							Description:                   "Minnesota TOD Winter Export Credit (On-Peak)",
						}},
						OtherGenerationCreditDollarsPerKWH: 0.03186,
						OtherDescription:                   "Minnesota TOD Winter Export Credit (Off-Peak)",
					},
				})

				if year < 2026 {
					periods = append(periods, preAprPeriods...)
				} else if year == 2026 {
					periods = append(periods, clipXcelPeriods(preAprPeriods, yearStart, mnApr1)...)
					periods = append(periods, clipXcelPeriods(postAprPeriods, mnApr1, yearEnd)...)
				} else {
					periods = append(periods, postAprPeriods...)
				}
			}
		}

	case "mn_average_retail":
		// MPUC No. 2 35th Rev. Sheet 9-2 Excess Generation - Average Retail Utility Energy Service (<40 kW QF):
		// A50 (non-TOU residential): Summer $0.17656/kWh, Winter $0.14998/kWh.
		// A60 (3-period TOU residential): Summer $0.31910/$0.15634/$0.08231/kWh, Winter $0.28919/$0.13770/$0.07568/kWh.
		for _, year := range years {
			if plan == "xcel_mn_tou_3p" || plan == "xcel_mn_tou_3p_heating" {
				holidays := getXcelNSPHolidays(year)
				periods = append(periods, buildXcelMN3PExportPeriods(
					year, holidays,
					0.31910, 0.15634, 0.08231,
					0.28919, 0.13770, 0.07568,
					"Average Retail (A60)",
				)...)
			} else {
				periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{
					{
						Year:                               year,
						MonthStart:                         time.June,
						MonthEnd:                           time.September,
						OnlySeparateGenerationCredit:       true,
						OtherGenerationCreditDollarsPerKWH: 0.17656,
						OtherDescription:                   "Minnesota Average Retail Summer Export Credit (A50)",
					},
					{
						Year:                               year,
						MonthStart:                         time.October,
						MonthEnd:                           time.May,
						OnlySeparateGenerationCredit:       true,
						OtherGenerationCreditDollarsPerKWH: 0.14998,
						OtherDescription:                   "Minnesota Average Retail Winter Export Credit (A50)",
					},
				})...)
			}
		}

	case "mi_dg":
		// M.P.S.C. No. 2 Sheet D-52.3 Distributed Generation Program (DG-1):
		// Outflow is credited at Supply Energy Charge + PSCR factor (-$0.01009/kWh before 2026-11-01; -$0.02500/kWh Nov–Dec 2026; -$0.00740/kWh from 2027-01-01).
		miNov1 := time.Date(2026, time.November, 1, 0, 0, 0, 0, ctLocation)
		peakHours := getXcelMIPeakHours(options.PeakPeriodOption)

		buildMIDGPeriods := func(year int, pscrDollarsPerKWH float64) []types.UtilityFeesPeriod {
			yearStart := time.Date(year, time.January, 1, 0, 0, 0, 0, ctLocation)
			yearEnd := time.Date(year+1, time.January, 1, 0, 0, 0, 0, ctLocation)
			if plan == "xcel_mi_tou" {
				holidays := getXcelNSPHolidays(year)
				return buildPeriods(ctLocation, []touSimplifiedPeriod{
					{
						Year:                               year,
						MonthStart:                         time.January,
						MonthEnd:                           time.December,
						SpecificDates:                      holidays,
						OnlySeparateGenerationCredit:       true,
						OtherGenerationCreditDollarsPerKWH: 0.0402 + pscrDollarsPerKWH,
						OtherDescription:                   "Michigan DG-1 TOU Export Credit (Holiday Off-Peak)",
					},
					{
						Year:                         year,
						MonthStart:                   time.January,
						MonthEnd:                     time.December,
						SpecificDates:                holidays,
						SpecificDatesNot:             true,
						OnlySeparateGenerationCredit: true,
						HoursAndDays: []touSimplifiedHoursAndDays{{
							Hours:                         []types.UtilityHourPeriod{peakHours},
							Weekday:                       true,
							GenerationCreditDollarsPerKWH: 0.1607 + pscrDollarsPerKWH,
							Description:                   "Michigan DG-1 TOU Export Credit (On-Peak)",
						}},
						OtherGenerationCreditDollarsPerKWH: 0.0402 + pscrDollarsPerKWH,
						OtherDescription:                   "Michigan DG-1 TOU Export Credit (Off-Peak)",
					},
				})
			}
			return []types.UtilityFeesPeriod{{
				TimePeriod: types.TimePeriod{
					Start:       yearStart,
					End:         yearEnd,
					LocationPtr: ctLocation,
				},
				DollarsPerKWH:            0.09425 + pscrDollarsPerKWH,
				SeparateGenerationCredit: true,
				Description:              "Michigan DG-1 Standard Export Credit",
			}}
		}

		for _, year := range years {
			yearStart := time.Date(year, time.January, 1, 0, 0, 0, 0, ctLocation)
			yearEnd := time.Date(year+1, time.January, 1, 0, 0, 0, 0, ctLocation)
			if year < 2026 {
				periods = append(periods, buildMIDGPeriods(year, -0.01009)...)
			} else if year == 2026 {
				periods = append(periods, clipXcelPeriods(buildMIDGPeriods(year, -0.01009), yearStart, miNov1)...)
				periods = append(periods, clipXcelPeriods(buildMIDGPeriods(year, -0.02500), miNov1, yearEnd)...)
			} else {
				periods = append(periods, buildMIDGPeriods(year, -0.00740)...)
			}
		}

	case "wi_pg2b":
		// Wisconsin Schedule Pg-2B (Sheets E 56.6-E 56.61, eff. 2026-01-01):
		// Peak hours: 09:00-21:00 weekdays excluding NSP holidays.
		// Secondary voltage loss-adjusted (1.07911) Energy + $0.00705 Transmission credits:
		// Summer (Jun-Sep) On-Peak: ($0.05297 + $0.00705) * 1.07911 = $0.064768/kWh
		// Winter (Oct-May) On-Peak: ($0.04106 + $0.00705) * 1.07911 = $0.051916/kWh
		// Off-Peak (all months):    ($0.03153 + $0.00705) * 1.07911 = $0.041632/kWh
		for _, year := range years {
			holidays := getXcelNSPHolidays(year)

			periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{
				{
					Year:                               year,
					MonthStart:                         time.June,
					MonthEnd:                           time.September,
					SpecificDates:                      holidays,
					OtherGenerationCreditDollarsPerKWH: 0.041632,
					OnlySeparateGenerationCredit:       true,
					OtherDescription:                   "Wisconsin PG-2B Summer Export Credit (Holiday Off-Peak)",
				},
				{
					Year:                         year,
					MonthStart:                   time.June,
					MonthEnd:                     time.September,
					SpecificDates:                holidays,
					SpecificDatesNot:             true,
					OnlySeparateGenerationCredit: true,
					HoursAndDays: []touSimplifiedHoursAndDays{{
						Hours:                         []types.UtilityHourPeriod{{HourStart: 9, HourEnd: 21}},
						Weekday:                       true,
						GenerationCreditDollarsPerKWH: 0.064768,
						Description:                   "Wisconsin PG-2B Summer Export Credit (On-Peak)",
					}},
					OtherGenerationCreditDollarsPerKWH: 0.041632,
					OtherDescription:                   "Wisconsin PG-2B Summer Export Credit (Off-Peak)",
				},
				{
					Year:                               year,
					MonthStart:                         time.October,
					MonthEnd:                           time.May,
					SpecificDates:                      holidays,
					OtherGenerationCreditDollarsPerKWH: 0.041632,
					OnlySeparateGenerationCredit:       true,
					OtherDescription:                   "Wisconsin PG-2B Winter Export Credit (Holiday Off-Peak)",
				},
				{
					Year:                         year,
					MonthStart:                   time.October,
					MonthEnd:                     time.May,
					SpecificDates:                holidays,
					SpecificDatesNot:             true,
					OnlySeparateGenerationCredit: true,
					HoursAndDays: []touSimplifiedHoursAndDays{{
						Hours:                         []types.UtilityHourPeriod{{HourStart: 9, HourEnd: 21}},
						Weekday:                       true,
						GenerationCreditDollarsPerKWH: 0.051916,
						Description:                   "Wisconsin PG-2B Winter Export Credit (On-Peak)",
					}},
					OtherGenerationCreditDollarsPerKWH: 0.041632,
					OtherDescription:                   "Wisconsin PG-2B Winter Export Credit (Off-Peak)",
				},
			})...)
		}

	case "sd_occasional":
		// flat credit of $0.0316/kWh for all hours
		for _, year := range years {
			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Start:       time.Date(year, time.January, 1, 0, 0, 0, 0, ctLocation),
					End:         time.Date(year+1, time.January, 1, 0, 0, 0, 0, ctLocation),
					LocationPtr: ctLocation,
				},
				DollarsPerKWH:            0.0316,
				SeparateGenerationCredit: true,
				Description:              "South Dakota Occasional Solar Export Credit",
			})
		}

	case "sd_time_of_delivery":
		// On-peak: $0.0397/kWh, Off-peak: $0.0272/kWh. Peak: weekdays 9 AM - 9 PM, excluding NSP holidays.
		for _, year := range years {
			holidays := getXcelNSPHolidays(year)

			// Holidays and Weekends Off-Peak
			periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{{
				Year:                               year,
				MonthStart:                         time.January,
				MonthEnd:                           time.December,
				SpecificDates:                      holidays,
				OtherGenerationCreditDollarsPerKWH: 0.0272,
				OnlySeparateGenerationCredit:       true,
				OtherDescription:                   "South Dakota TOD Export Credit (Holiday Off-Peak)",
			}})...)

			// Regular Days On-Peak and Off-Peak
			periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{{
				Year:                         year,
				MonthStart:                   time.January,
				MonthEnd:                     time.December,
				SpecificDates:                holidays,
				SpecificDatesNot:             true,
				OnlySeparateGenerationCredit: true,
				HoursAndDays: []touSimplifiedHoursAndDays{{
					Hours:                         []types.UtilityHourPeriod{{HourStart: 9, HourEnd: 21}},
					Weekday:                       true,
					GenerationCreditDollarsPerKWH: 0.0397,
					Description:                   "South Dakota TOD Export Credit (On-Peak)",
				}},
				OtherGenerationCreditDollarsPerKWH: 0.0272,
				OtherDescription:                   "South Dakota TOD Export Credit (Off-Peak)",
			}})...)
		}

	case "nd_net_energy_billing":
		// flat credit of $0.03646/kWh for all hours
		for _, year := range years {
			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Start:       time.Date(year, time.January, 1, 0, 0, 0, 0, ctLocation),
					End:         time.Date(year+1, time.January, 1, 0, 0, 0, 0, ctLocation),
					LocationPtr: ctLocation,
				},
				DollarsPerKWH:            0.03646,
				SeparateGenerationCredit: true,
				Description:              "North Dakota Net Energy Billing Solar Export Credit",
			})
		}

	case "nd_time_of_day_purchase":
		// Seasonal TOD Purchase rates:
		// Summer (Jun-Sep): On-Peak $0.05143, Off-Peak $0.03065
		// Winter (Oct-May): On-Peak $0.04307, Off-Peak $0.03186
		for _, year := range years {
			holidays := getXcelNSPHolidays(year)

			// --- Summer (June 1 - Sept 30) ---
			// Summer Holidays and Weekends Off-Peak
			periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{{
				Year:                               year,
				MonthStart:                         time.June,
				MonthEnd:                           time.September,
				SpecificDates:                      holidays,
				OtherGenerationCreditDollarsPerKWH: 0.03065,
				OnlySeparateGenerationCredit:       true,
				OtherDescription:                   "North Dakota TOD Summer Export Credit (Holiday Off-Peak)",
			}})...)

			// Summer Regular Days
			periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{{
				Year:                         year,
				MonthStart:                   time.June,
				MonthEnd:                     time.September,
				SpecificDates:                holidays,
				SpecificDatesNot:             true,
				OnlySeparateGenerationCredit: true,
				HoursAndDays: []touSimplifiedHoursAndDays{{
					Hours:                         []types.UtilityHourPeriod{{HourStart: 9, HourEnd: 21}},
					Weekday:                       true,
					GenerationCreditDollarsPerKWH: 0.05143,
					Description:                   "North Dakota TOD Summer Export Credit (On-Peak)",
				}},
				OtherGenerationCreditDollarsPerKWH: 0.03065,
				OtherDescription:                   "North Dakota TOD Summer Export Credit (Off-Peak)",
			}})...)

			// --- Winter (Oct 1 - May 31) ---
			// Winter Holidays and Weekends Off-Peak
			periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{{
				Year:                               year,
				MonthStart:                         time.October,
				MonthEnd:                           time.May,
				SpecificDates:                      holidays,
				OtherGenerationCreditDollarsPerKWH: 0.03186,
				OnlySeparateGenerationCredit:       true,
				OtherDescription:                   "North Dakota TOD Winter Export Credit (Holiday Off-Peak)",
			}})...)

			// Winter Regular Days
			periods = append(periods, buildPeriods(ctLocation, []touSimplifiedPeriod{{
				Year:                         year,
				MonthStart:                   time.October,
				MonthEnd:                     time.May,
				SpecificDates:                holidays,
				SpecificDatesNot:             true,
				OnlySeparateGenerationCredit: true,
				HoursAndDays: []touSimplifiedHoursAndDays{{
					Hours:                         []types.UtilityHourPeriod{{HourStart: 9, HourEnd: 21}},
					Weekday:                       true,
					GenerationCreditDollarsPerKWH: 0.04307,
					Description:                   "North Dakota TOD Winter Export Credit (On-Peak)",
				}},
				OtherGenerationCreditDollarsPerKWH: 0.03186,
				OtherDescription:                   "North Dakota TOD Winter Export Credit (Off-Peak)",
			}})...)
		}

	case "tx_net_billing":
		// Texas Net Billing credits follow monthly SPS Secondary Fuel Cost Factors (carried forward until superseded).
		for _, year := range years {
			for month := time.January; month <= time.December; month++ {
				exportDollarsPerKWH := getXcelTXNetBillingRate(year, month)
				startMonth := time.Date(year, month, 1, 0, 0, 0, 0, ctLocation)
				endMonth := time.Date(year, month+1, 1, 0, 0, 0, 0, ctLocation)

				periods = append(periods, types.UtilityFeesPeriod{
					TimePeriod: types.TimePeriod{
						Start:       startMonth,
						End:         endMonth,
						LocationPtr: ctLocation,
					},
					DollarsPerKWH:            exportDollarsPerKWH,
					SeparateGenerationCredit: true,
					Description:              fmt.Sprintf("Texas Net Billing Export Credit (%s)", month.String()[:3]),
				})
			}
		}
	}

	return periods
}

// xcelUtilityInfo returns the UtilityProviderInfo for Xcel Energy
func xcelUtilityInfo() types.UtilityProviderInfo {
	coNetMeteringOption := types.UtilityRateOption{
		Field:       "netMeteringCredits",
		Name:        "Net Metering",
		Type:        types.UtilityOptionTypeSwitch,
		Description: "Enable if you are enrolled in net metering.",
		Default:     true,
		Hidden:      true,
	}

	mnStandardNetMeteringChoices := []types.UtilityOptionChoice{
		{Value: "mn_occasional", Name: "Minnesota Occasional Delivery (A51)"},
		{Value: "mn_time_of_delivery", Name: "Minnesota Time of Delivery (A52)"},
		{Value: "mn_average_retail", Name: "Average Retail Utility Energy Rate (A50)"},
		{Value: "net", Name: "Monthly Net Metering (1:1, A53)"},
	}

	mnTODNetMeteringChoices := []types.UtilityOptionChoice{
		{Value: "mn_occasional", Name: "Minnesota Occasional Delivery (A51)"},
		{Value: "mn_time_of_delivery", Name: "Minnesota Time of Delivery (A52)"},
		{Value: "mn_average_retail", Name: "Average Retail Utility Energy Rate (A50)"},
		{Value: "tou_net", Name: "Monthly Net Metering (1:1 TOU, A54)"},
	}

	mn3PTOUNetMeteringChoices := []types.UtilityOptionChoice{
		{Value: "mn_time_of_delivery", Name: "Minnesota Time of Use Delivery (A57)"},
		{Value: "mn_average_retail", Name: "Average Retail Utility Energy Rate (A60)"},
		{Value: "tou_net", Name: "Monthly Net Metering (1:1 TOU, A58)"},
		{Value: "mn_occasional", Name: "Minnesota Occasional Delivery (A51)"},
	}

	nspPeakPeriodOption := types.UtilityRateOption{
		Field:       "peakPeriodOption",
		Name:        "On-Peak Period Option",
		Type:        types.UtilityOptionTypeSelect,
		Description: "Select your chosen 12-hour peak period option.",
		Choices: []types.UtilityOptionChoice{
			{Value: "1", Name: "Option 1 (9:00 a.m. - 9:00 p.m.)"},
			{Value: "2", Name: "Option 2 (8:30 a.m. - 8:30 p.m.)"},
			{Value: "3", Name: "Option 3 (8:00 a.m. - 8:00 p.m.)"},
			{Value: "4", Name: "Option 4 (7:30 a.m. - 7:30 p.m.)"},
			{Value: "5", Name: "Option 5 (7:00 a.m. - 7:00 p.m.)"},
		},
		Default: "1",
	}

	return types.UtilityProviderInfo{
		ID:   "xcel",
		Name: "Xcel Energy",
		Rates: []types.UtilityRateInfo{
			{
				ID:      "xcel_co_r",
				Name:    "Colorado Residential Service (Schedule R)",
				Options: []types.UtilityRateOption{coNetMeteringOption},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_co_r", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "xcel_co_r_oo",
				Name:    "Colorado Residential General Opt-Out (Schedule R-OO)",
				Options: []types.UtilityRateOption{coNetMeteringOption},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_co_r_oo", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "xcel_co_tou",
				Name:    "Colorado Residential Time-of-Use",
				Options: []types.UtilityRateOption{coNetMeteringOption},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_co_tou", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "xcel_mn_standard",
				Name: "Minnesota Residential Standard Service",
				Options: []types.UtilityRateOption{
					{
						Field:       "netMeteringScheme",
						Name:        "Net Metering / Export Scheme",
						Type:        types.UtilityOptionTypeSelect,
						Description: "Select your solar billing plan or export credit program.",
						Choices:     mnStandardNetMeteringChoices,
						Default:     "mn_occasional",
					},
				},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_mn_standard", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "xcel_mn_standard_heating",
				Name: "Minnesota Residential Standard Space Heating Service",
				Options: []types.UtilityRateOption{
					{
						Field:       "netMeteringScheme",
						Name:        "Net Metering / Export Scheme",
						Type:        types.UtilityOptionTypeSelect,
						Description: "Select your solar billing plan or export credit program.",
						Choices:     mnStandardNetMeteringChoices,
						Default:     "mn_occasional",
					},
				},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_mn_standard_heating", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "xcel_mn_tou",
				Name: "Minnesota Residential Time-of-Use",
				Options: []types.UtilityRateOption{
					{
						Field:       "netMeteringScheme",
						Name:        "Net Metering / Export Scheme",
						Type:        types.UtilityOptionTypeSelect,
						Description: "Select your solar billing plan or export credit program.",
						Choices:     mnTODNetMeteringChoices,
						Default:     "mn_occasional",
					},
				},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_mn_tou", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "xcel_mn_tou_heating",
				Name: "Minnesota Residential Time-of-Use Space Heating",
				Options: []types.UtilityRateOption{
					{
						Field:       "netMeteringScheme",
						Name:        "Net Metering / Export Scheme",
						Type:        types.UtilityOptionTypeSelect,
						Description: "Select your solar billing plan or export credit program.",
						Choices:     mnTODNetMeteringChoices,
						Default:     "mn_occasional",
					},
				},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_mn_tou_heating", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "xcel_mn_tou_3p",
				Name: "Minnesota Residential 3-Period Time-of-Use",
				Options: []types.UtilityRateOption{
					{
						Field:       "netMeteringScheme",
						Name:        "Net Metering / Export Scheme",
						Type:        types.UtilityOptionTypeSelect,
						Description: "Select your solar billing plan or export credit program.",
						Choices:     mn3PTOUNetMeteringChoices,
						Default:     "mn_time_of_delivery",
					},
				},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_mn_tou_3p", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "xcel_mn_tou_3p_heating",
				Name: "Minnesota Residential 3-Period Time-of-Use Space Heating",
				Options: []types.UtilityRateOption{
					{
						Field:       "netMeteringScheme",
						Name:        "Net Metering / Export Scheme",
						Type:        types.UtilityOptionTypeSelect,
						Description: "Select your solar billing plan or export credit program.",
						Choices:     mn3PTOUNetMeteringChoices,
						Default:     "mn_time_of_delivery",
					},
				},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_mn_tou_3p_heating", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "xcel_nd_standard",
				Name: "North Dakota Residential Standard Service",
				Options: []types.UtilityRateOption{
					{
						Field:       "netMeteringScheme",
						Name:        "Net Metering / Export Scheme",
						Type:        types.UtilityOptionTypeSelect,
						Description: "Select your solar billing plan or export credit program.",
						Choices: []types.UtilityOptionChoice{
							{Value: "nd_net_energy_billing", Name: "North Dakota Net Energy Billing"},
							{Value: "nd_time_of_day_purchase", Name: "North Dakota Time of Day Purchase"},
						},
						Default: "nd_net_energy_billing",
					},
				},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_nd_standard", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "xcel_nd_standard_heating",
				Name: "North Dakota Residential Standard Space Heating Service",
				Options: []types.UtilityRateOption{
					{
						Field:       "netMeteringScheme",
						Name:        "Net Metering / Export Scheme",
						Type:        types.UtilityOptionTypeSelect,
						Description: "Select your solar billing plan or export credit program.",
						Choices: []types.UtilityOptionChoice{
							{Value: "nd_net_energy_billing", Name: "North Dakota Net Energy Billing"},
							{Value: "nd_time_of_day_purchase", Name: "North Dakota Time of Day Purchase"},
						},
						Default: "nd_net_energy_billing",
					},
				},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_nd_standard_heating", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "xcel_nd_tou",
				Name: "North Dakota Residential Time-of-Use",
				Options: []types.UtilityRateOption{
					{
						Field:       "netMeteringScheme",
						Name:        "Net Metering / Export Scheme",
						Type:        types.UtilityOptionTypeSelect,
						Description: "Select your solar billing plan or export credit program.",
						Choices: []types.UtilityOptionChoice{
							{Value: "nd_net_energy_billing", Name: "North Dakota Net Energy Billing"},
							{Value: "nd_time_of_day_purchase", Name: "North Dakota Time of Day Purchase"},
						},
						Default: "nd_net_energy_billing",
					},
				},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_nd_tou", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "xcel_nd_tou_heating",
				Name: "North Dakota Residential Time-of-Use Space Heating",
				Options: []types.UtilityRateOption{
					{
						Field:       "netMeteringScheme",
						Name:        "Net Metering / Export Scheme",
						Type:        types.UtilityOptionTypeSelect,
						Description: "Select your solar billing plan or export credit program.",
						Choices: []types.UtilityOptionChoice{
							{Value: "nd_net_energy_billing", Name: "North Dakota Net Energy Billing"},
							{Value: "nd_time_of_day_purchase", Name: "North Dakota Time of Day Purchase"},
						},
						Default: "nd_net_energy_billing",
					},
				},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_nd_tou_heating", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "xcel_sd_standard",
				Name: "South Dakota Residential Standard Service",
				Options: []types.UtilityRateOption{
					{
						Field:       "netMeteringScheme",
						Name:        "Net Metering / Export Scheme",
						Type:        types.UtilityOptionTypeSelect,
						Description: "Select your solar billing plan or export credit program.",
						Choices: []types.UtilityOptionChoice{
							{Value: "sd_occasional", Name: "South Dakota Occasional"},
							{Value: "sd_time_of_delivery", Name: "South Dakota Time of Delivery"},
						},
						Default: "sd_occasional",
					},
				},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_sd_standard", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "xcel_sd_tou",
				Name: "South Dakota Residential Time-of-Use",
				Options: []types.UtilityRateOption{
					{
						Field:       "netMeteringScheme",
						Name:        "Net Metering / Export Scheme",
						Type:        types.UtilityOptionTypeSelect,
						Description: "Select your solar billing plan or export credit program.",
						Choices: []types.UtilityOptionChoice{
							{Value: "sd_occasional", Name: "South Dakota Occasional"},
							{Value: "sd_time_of_delivery", Name: "South Dakota Time of Delivery"},
						},
						Default: "sd_occasional",
					},
				},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_sd_tou", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "xcel_sd_tou_heating",
				Name: "South Dakota Residential Time-of-Use Space Heating",
				Options: []types.UtilityRateOption{
					{
						Field:       "netMeteringScheme",
						Name:        "Net Metering / Export Scheme",
						Type:        types.UtilityOptionTypeSelect,
						Description: "Select your solar billing plan or export credit program.",
						Choices: []types.UtilityOptionChoice{
							{Value: "sd_occasional", Name: "South Dakota Occasional"},
							{Value: "sd_time_of_delivery", Name: "South Dakota Time of Delivery"},
						},
						Default: "sd_occasional",
					},
				},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_sd_tou_heating", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "xcel_mi_standard",
				Name: "Michigan Residential Standard Service",
				Options: []types.UtilityRateOption{
					{
						Field:       "netMeteringScheme",
						Name:        "Net Metering / Export Scheme",
						Type:        types.UtilityOptionTypeSelect,
						Description: "Select your solar billing plan or net metering program.",
						Choices: []types.UtilityOptionChoice{
							{Value: "mi_dg", Name: "Distributed Generation Program"},
							{Value: "net", Name: "Net Metering (1:1) (before Jan 1, 2023)"},
						},
						Default: "mi_dg",
					},
				},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_mi_standard", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "xcel_mi_tou",
				Name: "Michigan Residential Time-of-Use",
				Options: []types.UtilityRateOption{
					{
						Field:       "netMeteringScheme",
						Name:        "Net Metering / Export Scheme",
						Type:        types.UtilityOptionTypeSelect,
						Description: "Select your solar billing plan or net metering program.",
						Choices: []types.UtilityOptionChoice{
							{Value: "mi_dg", Name: "Distributed Generation Program"},
							{Value: "net", Name: "Net Metering (1:1) (before Jan 1, 2023)"},
						},
						Default: "mi_dg",
					},
					nspPeakPeriodOption,
				},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_mi_tou", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "xcel_wi_standard",
				Name: "Wisconsin Residential Standard Service",
				Options: []types.UtilityRateOption{
					{
						Field:       "netMeteringScheme",
						Name:        "Net Metering / Export Scheme",
						Type:        types.UtilityOptionTypeSelect,
						Description: "Select your solar billing plan or export credit program.",
						Choices: []types.UtilityOptionChoice{
							{Value: "wi_pg2b", Name: "Parallel Generation (PG-2B)"},
							{Value: "net", Name: "Net Energy Billing (1:1, PG-1)"},
						},
						Default: "wi_pg2b",
					},
				},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_wi_standard", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "xcel_wi_tou",
				Name: "Wisconsin Residential Time-of-Use",
				Options: []types.UtilityRateOption{
					{
						Field:       "netMeteringScheme",
						Name:        "Net Metering / Export Scheme",
						Type:        types.UtilityOptionTypeSelect,
						Description: "Select your solar billing plan or export credit program.",
						Choices: []types.UtilityOptionChoice{
							{Value: "wi_pg2b", Name: "Parallel Generation (PG-2B)"},
							{Value: "tou_net", Name: "Net Energy Billing (1:1 TOU, PG-1)"},
						},
						Default: "wi_pg2b",
					},
					nspPeakPeriodOption,
				},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_wi_tou", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "xcel_tx_standard",
				Name: "Texas Residential Standard Service",
				Options: []types.UtilityRateOption{
					{
						Field:       "netMeteringScheme",
						Name:        "Net Metering / Export Scheme",
						Type:        types.UtilityOptionTypeSelect,
						Description: "Select your solar billing plan or export credit program.",
						Choices: []types.UtilityOptionChoice{
							{Value: "tx_net_billing", Name: "Texas Net Billing"},
						},
						Default: "tx_net_billing",
					},
				},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_tx_standard", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "xcel_tx_tou",
				Name: "Texas Residential Time-of-Use",
				Options: []types.UtilityRateOption{
					{
						Field:       "netMeteringScheme",
						Name:        "Net Metering / Export Scheme",
						Type:        types.UtilityOptionTypeSelect,
						Description: "Select your solar billing plan or export credit program.",
						Choices: []types.UtilityOptionChoice{
							{Value: "tx_net_billing", Name: "Texas Net Billing"},
						},
						Default: "tx_net_billing",
					},
				},
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return xcelPeriods("xcel_tx_tou", opts, []int{2026, 2027}), nil
				},
			},
		},
	}
}
