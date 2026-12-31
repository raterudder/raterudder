package utility

// Tariff Audit Metadata
// - Provider(s): ppl (PPL Electric Utilities)
// - Official Sources:
//   - https://www.pplelectric.com/site/-/media/PPLElectric/At-Your-Service/Docs/Current-Electric-Tariff/2026/October/RS-10-1-26.pdf (Tariff Electric Pa. P.U.C. No. 202, Supplement No. 3, Rate Schedule RS effective October 1, 2026)
//   - https://www.pplelectric.com/site/-/media/PPLElectric/At-Your-Service/Docs/Current-Electric-Tariff/2026/November/Tariff-202-Supplement-No-5--GSC101.pdf (Tariff Electric Pa. P.U.C. No. 202, Supplement No. 5, Generation Supply Charge-1 (GSC-1) effective December 1, 2026)
//   - https://www.pplelectric.com/site/-/media/PPLElectric/At-Your-Service/Docs/Current-Electric-Tariff/2026/November/Tariff-202-Supplement-No-6--TSC-v3.pdf (Tariff Electric Pa. P.U.C. No. 202, Supplement No. 6, Transmission Service Charge (TSC) effective December 1, 2026)
//   - https://www.puc.pa.gov/pcdocs/1961871.pdf (Tariff Electric Pa. P.U.C. No. 202, Supplement No. 7, Docket M-2026-3066847, Storm Damage Expense Rider (SDER) effective January 1, 2027)
//   - https://www.puc.pa.gov/pcdocs/1965456.pdf (Tariff Electric Pa. P.U.C. No. 202, Supplement No. 8, Docket M-2026-3067243, Universal Service Rider (USR) effective January 1, 2027 through April 30, 2027; tri-annual USR cadence Jan 1 / May 1 / Sep 1)
//   - https://www.puc.pa.gov/pcdocs/1965581.pdf (Tariff Electric Pa. P.U.C. No. 202, Supplement No. 9, Docket M-2026-3067356, Q1 2027 DSIC 0.00% effective January 1, 2027 through March 31, 2027)
//   - https://www.puc.pa.gov/pcdocs/1965449.pdf (Tariff Electric Pa. P.U.C. No. 202, Supplement No. 10, Docket R-2026-3067316, 2027 STAS +0.071% Part 1 / +0.002% Part 2 effective January 1, 2027)
//   - https://www.pplelectric.com/site/-/media/PPLElectric/At-Your-Service/Docs/Current-Electric-Tariff/2026/August/Net-Metering-for-Renewable-Customer-Generators.pdf (Tariff Electric Pa. P.U.C. No. 202, Net Metering for Renewable Customer-Generators Rider)
//   - https://www.pplelectric.com/site/Ways-to-Save/Rates-and-Shopping/Time-of-Use-Plan (PPL Electric Utilities Time-of-Use Plan seasonal peak hours, TOU PTC rates, and 10 excluded holidays)
//   - https://www.papowerswitch.com/umbraco/api/shopapi/ZipSearch?serviceType=residential&zipcode=18101 (PA PUC PAPowerSwitch Residential Price to Compare for PPL ZIP 18101)
// - Effective Window: 2026-01-01 through 2027-12-31 (Supplement No. 7 SDER and Supplement No. 8 USR Rate RS distribution effective 2027-01-01 [USR through 2027-04-30] plus Supplement No. 5 GSC-1 and Supplement No. 6 TSC effective 2026-12-01 through 2027-05-31 carried seasonally through 2027-12-31 until superseded)
// - Revision Cadence: Quarterly (Jan 1, Apr 1, Jul 1, Oct 1 Distribution / DSIC / ACR 5), Tri-Annual (Jan 1, May 1, Sep 1 USR), Semi-Annual (Jun 1 & Dec 1 GSC-1 & TSC), & Annual (Jan 1 SDER & STAS)
// - Next Audit Due: 2027-04-25 (Check May 1, 2027 tri-annual USR filing and Q2 2027 DSIC supplement)
// - Last Verified: 2026-12-25
// - Modeling Notes: Models Tariff Electric Pa. P.U.C. No. 202 Rate Schedule RS volumetric distribution ($0.06157/kWh Supp. No. 2 pre-Oct 2026 fallback; $0.06175/kWh Supp. No. 3 eff. 2026-10-01; $0.06953/kWh Supp. No. 7 SDER $0.00216/kWh [+$0.00026/kWh] + Supp. No. 8 USR $0.01776/kWh [+$0.00752/kWh] eff. 2027-01-01) plus Default Service Price to Compare / GSC-1 + TSC ($0.12953/kWh Jan-May 2026, $0.13147/kWh Jun 2026, $0.13079/kWh Jul-Nov 2026, and Dec 1, 2026+ $0.04295/kWh Supp. No. 6 TSC + Supp. No. 5 GSC-1 [$0.10133/kWh fixed RS = $0.14428/kWh PTC through 2027-05-31; $0.11533/$0.09141/kWh Dec-May TOU; $0.14216/$0.08814/kWh Jun-Nov TOU]). Tariffed distribution, GSC-1, and TSC already embed ACR 5, USR, SDER, 1.80% MFC, and 5.9% PA GRT; Q1 2027 DSIC remains 0.00% per Supp. No. 9; omits fixed $15.00/mo Customer Charge, 0.00% DSIC, de minimis Supp. No. 10 STAS (+0.071% Part 1 / +0.002% Part 2, +$0.000052/kWh bundled, below 1% materiality threshold), long-closed legacy Rate RTS (R), and $10.00/mo EV bill rebates; 1:1 full retail kWh net metering under Net Metering for Renewable Customer-Generators Rider.

import (
	"time"

	"github.com/raterudder/raterudder/pkg/types"
)

const (
	// Rate Schedule RS volumetric distribution charges (Electric Pa. P.U.C. No. 202),
	// inclusive of ACR 5, USR, SDER, and PA GRT with 0.00% DSIC (excluding fixed $15.00/mo Customer Charge):
	// Pre-Oct 2026 fallback / Supplement No. 2 (eff. Jul 1, 2026 - Sep 30, 2026): $0.06157/kWh.
	// Supplement No. 3 (eff. Oct 1, 2026 - Dec 31, 2026): $0.06175/kWh.
	// Supplement No. 7 (SDER +$0.00026/kWh to $0.00216/kWh) + Supplement No. 8 (USR +$0.00752/kWh from $0.01024 to $0.01776/kWh, eff. Jan 1 - Apr 30, 2027, carried forward until superseded): $0.06953/kWh.
	pplRSDistPreOct2026DollarsPerKWH = 0.06157
	pplRSDistOct2026DollarsPerKWH    = 0.06175
	pplRSDistJan2027DollarsPerKWH    = 0.06953

	// Default Service Price to Compare (PTC = GSC-1 + TSC) prior to December 1, 2026:
	// Jan 1, 2026 - May 31, 2026:
	pplPTCJanMay2026RSDollarsPerKWH         = 0.12953
	pplPTCJanMay2026TOUPeakDollarsPerKWH    = 0.13986
	pplPTCJanMay2026TOUOffPeakDollarsPerKWH = 0.11987

	// Jun 1, 2026 - Jun 30, 2026:
	pplPTCJun2026RSDollarsPerKWH         = 0.13147
	pplPTCJun2026TOUPeakDollarsPerKWH    = 0.17633
	pplPTCJun2026TOUOffPeakDollarsPerKWH = 0.12204

	// Jul 1, 2026 - Nov 30, 2026:
	pplPTCJulNov2026RSDollarsPerKWH         = 0.13079
	pplPTCJulNov2026TOUPeakDollarsPerKWH    = 0.17542
	pplPTCJulNov2026TOUOffPeakDollarsPerKWH = 0.12140

	// Effective December 1, 2026 (carried seasonally through 2027-12-31 until superseded):
	// Supplement No. 6 Residential Transmission Service Charge (TSC): $0.04295/kWh.
	// Supplement No. 5 Generation Supply Charge-1 (GSC-1):
	//   Fixed Residential: $0.10133/kWh ($0.14428/kWh total PTC with TSC).
	//   Winter TOU (Dec-May): $0.11533/kWh On-Peak, $0.09141/kWh Off-Peak.
	//   Summer TOU (Jun-Nov): $0.14216/kWh On-Peak, $0.08814/kWh Off-Peak.
	pplTSCDec2026DollarsPerKWH                  = 0.04295
	pplGSC1Dec2026RSDollarsPerKWH               = 0.10133
	pplGSC1Dec2026WinterTOUPeakDollarsPerKWH    = 0.11533
	pplGSC1Dec2026WinterTOUOffPeakDollarsPerKWH = 0.09141
	pplGSC1Dec2026SummerTOUPeakDollarsPerKWH    = 0.14216
	pplGSC1Dec2026SummerTOUOffPeakDollarsPerKWH = 0.08814

	// Bundled volumetric rates ($/kWh) for each 2026 and 2027 tariff window:
	pplRSJanMay2026DollarsPerKWH         = pplRSDistPreOct2026DollarsPerKWH + pplPTCJanMay2026RSDollarsPerKWH         // $0.19110/kWh
	pplTOUPeakJanMay2026DollarsPerKWH    = pplRSDistPreOct2026DollarsPerKWH + pplPTCJanMay2026TOUPeakDollarsPerKWH    // $0.20143/kWh
	pplTOUOffPeakJanMay2026DollarsPerKWH = pplRSDistPreOct2026DollarsPerKWH + pplPTCJanMay2026TOUOffPeakDollarsPerKWH // $0.18144/kWh

	pplRSJun2026DollarsPerKWH         = pplRSDistPreOct2026DollarsPerKWH + pplPTCJun2026RSDollarsPerKWH         // $0.19304/kWh
	pplTOUPeakJun2026DollarsPerKWH    = pplRSDistPreOct2026DollarsPerKWH + pplPTCJun2026TOUPeakDollarsPerKWH    // $0.23790/kWh
	pplTOUOffPeakJun2026DollarsPerKWH = pplRSDistPreOct2026DollarsPerKWH + pplPTCJun2026TOUOffPeakDollarsPerKWH // $0.18361/kWh

	pplRSJulSep2026DollarsPerKWH         = pplRSDistPreOct2026DollarsPerKWH + pplPTCJulNov2026RSDollarsPerKWH         // $0.19236/kWh
	pplTOUPeakJulSep2026DollarsPerKWH    = pplRSDistPreOct2026DollarsPerKWH + pplPTCJulNov2026TOUPeakDollarsPerKWH    // $0.23699/kWh
	pplTOUOffPeakJulSep2026DollarsPerKWH = pplRSDistPreOct2026DollarsPerKWH + pplPTCJulNov2026TOUOffPeakDollarsPerKWH // $0.18297/kWh

	pplRSOctNov2026DollarsPerKWH         = pplRSDistOct2026DollarsPerKWH + pplPTCJulNov2026RSDollarsPerKWH         // $0.19254/kWh
	pplTOUPeakOctNov2026DollarsPerKWH    = pplRSDistOct2026DollarsPerKWH + pplPTCJulNov2026TOUPeakDollarsPerKWH    // $0.23717/kWh
	pplTOUOffPeakOctNov2026DollarsPerKWH = pplRSDistOct2026DollarsPerKWH + pplPTCJulNov2026TOUOffPeakDollarsPerKWH // $0.18315/kWh

	pplRSDec2026DollarsPerKWH               = pplRSDistOct2026DollarsPerKWH + pplTSCDec2026DollarsPerKWH + pplGSC1Dec2026RSDollarsPerKWH               // $0.20603/kWh
	pplTOUPeakWinterDec2026DollarsPerKWH    = pplRSDistOct2026DollarsPerKWH + pplTSCDec2026DollarsPerKWH + pplGSC1Dec2026WinterTOUPeakDollarsPerKWH    // $0.22003/kWh
	pplTOUOffPeakWinterDec2026DollarsPerKWH = pplRSDistOct2026DollarsPerKWH + pplTSCDec2026DollarsPerKWH + pplGSC1Dec2026WinterTOUOffPeakDollarsPerKWH // $0.19611/kWh

	pplRS2027DollarsPerKWH               = pplRSDistJan2027DollarsPerKWH + pplTSCDec2026DollarsPerKWH + pplGSC1Dec2026RSDollarsPerKWH               // $0.21381/kWh
	pplTOUPeakWinter2027DollarsPerKWH    = pplRSDistJan2027DollarsPerKWH + pplTSCDec2026DollarsPerKWH + pplGSC1Dec2026WinterTOUPeakDollarsPerKWH    // $0.22781/kWh
	pplTOUOffPeakWinter2027DollarsPerKWH = pplRSDistJan2027DollarsPerKWH + pplTSCDec2026DollarsPerKWH + pplGSC1Dec2026WinterTOUOffPeakDollarsPerKWH // $0.20389/kWh
	pplTOUPeakSummer2027DollarsPerKWH    = pplRSDistJan2027DollarsPerKWH + pplTSCDec2026DollarsPerKWH + pplGSC1Dec2026SummerTOUPeakDollarsPerKWH    // $0.25464/kWh
	pplTOUOffPeakSummer2027DollarsPerKWH = pplRSDistJan2027DollarsPerKWH + pplTSCDec2026DollarsPerKWH + pplGSC1Dec2026SummerTOUOffPeakDollarsPerKWH // $0.20062/kWh
)

type pplRateWindow struct {
	monthStart              time.Month
	monthEnd                time.Month
	peakHourStart           int
	peakHourEnd             int
	rsDollarsPerKWH         float64
	touPeakDollarsPerKWH    float64
	touOffPeakDollarsPerKWH float64
}

func pplWindowsForYear(year int) []pplRateWindow {
	if year < 2026 {
		return []pplRateWindow{
			{
				monthStart:              time.January,
				monthEnd:                time.May,
				peakHourStart:           16,
				peakHourEnd:             20,
				rsDollarsPerKWH:         pplRSJanMay2026DollarsPerKWH,
				touPeakDollarsPerKWH:    pplTOUPeakJanMay2026DollarsPerKWH,
				touOffPeakDollarsPerKWH: pplTOUOffPeakJanMay2026DollarsPerKWH,
			},
			{
				monthStart:              time.June,
				monthEnd:                time.November,
				peakHourStart:           14,
				peakHourEnd:             18,
				rsDollarsPerKWH:         pplRSJanMay2026DollarsPerKWH,
				touPeakDollarsPerKWH:    pplTOUPeakJanMay2026DollarsPerKWH,
				touOffPeakDollarsPerKWH: pplTOUOffPeakJanMay2026DollarsPerKWH,
			},
			{
				monthStart:              time.December,
				monthEnd:                time.December,
				peakHourStart:           16,
				peakHourEnd:             20,
				rsDollarsPerKWH:         pplRSJanMay2026DollarsPerKWH,
				touPeakDollarsPerKWH:    pplTOUPeakJanMay2026DollarsPerKWH,
				touOffPeakDollarsPerKWH: pplTOUOffPeakJanMay2026DollarsPerKWH,
			},
		}
	}

	if year == 2026 {
		return []pplRateWindow{
			{
				monthStart:              time.January,
				monthEnd:                time.May,
				peakHourStart:           16,
				peakHourEnd:             20,
				rsDollarsPerKWH:         pplRSJanMay2026DollarsPerKWH,
				touPeakDollarsPerKWH:    pplTOUPeakJanMay2026DollarsPerKWH,
				touOffPeakDollarsPerKWH: pplTOUOffPeakJanMay2026DollarsPerKWH,
			},
			{
				monthStart:              time.June,
				monthEnd:                time.June,
				peakHourStart:           14,
				peakHourEnd:             18,
				rsDollarsPerKWH:         pplRSJun2026DollarsPerKWH,
				touPeakDollarsPerKWH:    pplTOUPeakJun2026DollarsPerKWH,
				touOffPeakDollarsPerKWH: pplTOUOffPeakJun2026DollarsPerKWH,
			},
			{
				monthStart:              time.July,
				monthEnd:                time.September,
				peakHourStart:           14,
				peakHourEnd:             18,
				rsDollarsPerKWH:         pplRSJulSep2026DollarsPerKWH,
				touPeakDollarsPerKWH:    pplTOUPeakJulSep2026DollarsPerKWH,
				touOffPeakDollarsPerKWH: pplTOUOffPeakJulSep2026DollarsPerKWH,
			},
			{
				monthStart:              time.October,
				monthEnd:                time.November,
				peakHourStart:           14,
				peakHourEnd:             18,
				rsDollarsPerKWH:         pplRSOctNov2026DollarsPerKWH,
				touPeakDollarsPerKWH:    pplTOUPeakOctNov2026DollarsPerKWH,
				touOffPeakDollarsPerKWH: pplTOUOffPeakOctNov2026DollarsPerKWH,
			},
			{
				monthStart:              time.December,
				monthEnd:                time.December,
				peakHourStart:           16,
				peakHourEnd:             20,
				rsDollarsPerKWH:         pplRSDec2026DollarsPerKWH,
				touPeakDollarsPerKWH:    pplTOUPeakWinterDec2026DollarsPerKWH,
				touOffPeakDollarsPerKWH: pplTOUOffPeakWinterDec2026DollarsPerKWH,
			},
		}
	}

	// 2027+: Carry Supplement No. 7 + No. 8 distribution ($0.06953/kWh), Supplement No. 6 TSC ($0.04295/kWh),
	// and seasonal Supplement No. 5 GSC-1 supply forward until superseded.
	return []pplRateWindow{
		{
			monthStart:              time.January,
			monthEnd:                time.May,
			peakHourStart:           16,
			peakHourEnd:             20,
			rsDollarsPerKWH:         pplRS2027DollarsPerKWH,
			touPeakDollarsPerKWH:    pplTOUPeakWinter2027DollarsPerKWH,
			touOffPeakDollarsPerKWH: pplTOUOffPeakWinter2027DollarsPerKWH,
		},
		{
			monthStart:              time.June,
			monthEnd:                time.November,
			peakHourStart:           14,
			peakHourEnd:             18,
			rsDollarsPerKWH:         pplRS2027DollarsPerKWH,
			touPeakDollarsPerKWH:    pplTOUPeakSummer2027DollarsPerKWH,
			touOffPeakDollarsPerKWH: pplTOUOffPeakSummer2027DollarsPerKWH,
		},
		{
			monthStart:              time.December,
			monthEnd:                time.December,
			peakHourStart:           16,
			peakHourEnd:             20,
			rsDollarsPerKWH:         pplRS2027DollarsPerKWH,
			touPeakDollarsPerKWH:    pplTOUPeakWinter2027DollarsPerKWH,
			touOffPeakDollarsPerKWH: pplTOUOffPeakWinter2027DollarsPerKWH,
		},
	}
}

// shiftPPLWeekendHoliday shifts a single-day holiday to Friday if it falls on a Saturday,
// or to Monday if it falls on a Sunday.
func shiftPPLWeekendHoliday(t time.Time) time.Time {
	switch t.Weekday() {
	case time.Saturday:
		return t.AddDate(0, 0, -1)
	case time.Sunday:
		return t.AddDate(0, 0, 1)
	default:
		return t
	}
}

// pplChristmasHolidays returns PPL's observed Christmas Eve and Christmas Day dates,
// keeping both holidays distinct when December 24 or December 25 falls on a weekend.
func pplChristmasHolidays(year int) (time.Time, time.Time) {
	eve := christmasEve(year)
	day := christmasDay(year)
	switch day.Weekday() {
	case time.Saturday:
		// Dec 24 is Friday (observed as Christmas Eve), so Saturday Dec 25 shifts to Monday Dec 27 (e.g. 2027).
		return eve, day.AddDate(0, 0, 2)
	case time.Sunday:
		// Dec 24 is Saturday -> Friday Dec 23; Dec 25 is Sunday -> Monday Dec 26 (e.g. 2033).
		return eve.AddDate(0, 0, -1), day.AddDate(0, 0, 1)
	case time.Monday:
		// Dec 24 is Sunday -> Friday Dec 22 so Monday Dec 25 stays distinct (e.g. 2028).
		return eve.AddDate(0, 0, -2), day
	default:
		return eve, day
	}
}

// getPPLHolidays returns PPL Electric Utilities' 10 observed Time-of-Use Plan holidays
// (excluding Martin Luther King Jr. Day): New Year's Day, Presidents' Day, Good Friday,
// Memorial Day, Independence Day, Labor Day, Thanksgiving Day, Day after Thanksgiving,
// Christmas Eve, and Christmas Day.
func getPPLHolidays(year int) []string {
	thanksgiving := thanksgivingDay(year)
	xmasEve, xmasDay := pplChristmasHolidays(year)

	holidays := []time.Time{
		shiftPPLWeekendHoliday(newYearsDay(year)),
		presidentsDay(year),
		goodFriday(year),
		memorialDay(year),
		shiftPPLWeekendHoliday(independenceDay(year)),
		laborDay(year),
		thanksgiving,
		thanksgiving.AddDate(0, 0, 1),
		xmasEve,
		xmasDay,
		shiftPPLWeekendHoliday(newYearsDay(year + 1)),
	}

	return formatHolidays(holidays, year)
}

// pplPeriods generates the pricing periods for PPL Electric Utilities.
func pplPeriods(plan string, _ types.UtilityRateOptions, years []int) []types.UtilityFeesPeriod {
	var simplified []touSimplifiedPeriod

	for _, year := range years {
		holidays := getPPLHolidays(year)

		for _, w := range pplWindowsForYear(year) {
			switch plan {
			case "ppl_rs":
				simplified = append(simplified, touSimplifiedPeriod{
					Year:               year,
					MonthStart:         w.monthStart,
					MonthEnd:           w.monthEnd,
					OtherDollarsPerKWH: w.rsDollarsPerKWH,
					OtherDescription:   "PPL Rate RS Base Rate",
				})

			case "ppl_tou":
				// On-Peak Period:
				//   June - November: 2:00 p.m. to 6:00 p.m. (14:00 to 18:00) weekdays, excluding PPL holidays.
				//   December - May:  4:00 p.m. to 8:00 p.m. (16:00 to 20:00) weekdays, excluding PPL holidays.
				// Off-Peak Period:
				//   All other weekday hours, weekends, and PPL holidays.
				simplified = append(simplified,
					touSimplifiedPeriod{
						Year:               year,
						MonthStart:         w.monthStart,
						MonthEnd:           w.monthEnd,
						SpecificDates:      holidays,
						OtherName:          "Off-Peak",
						OtherDollarsPerKWH: w.touOffPeakDollarsPerKWH,
						OtherDescription:   "PPL TOU Holiday Off-Peak",
					},
					touSimplifiedPeriod{
						Year:             year,
						MonthStart:       w.monthStart,
						MonthEnd:         w.monthEnd,
						SpecificDates:    holidays,
						SpecificDatesNot: true,
						HoursAndDays: []touSimplifiedHoursAndDays{
							{
								Name: "On-Peak",
								Hours: []types.UtilityHourPeriod{
									{HourStart: w.peakHourStart, HourEnd: w.peakHourEnd},
								},
								Weekday:       true,
								DollarsPerKWH: w.touPeakDollarsPerKWH,
								Description:   "PPL TOU Weekday On-Peak",
							},
						},
						OtherName:          "Off-Peak",
						OtherDollarsPerKWH: w.touOffPeakDollarsPerKWH,
						OtherDescription:   "PPL TOU Off-Peak",
					},
				)

			default:
				panic("unknown ppl plan: " + plan)
			}
		}
	}

	return buildPeriods(etLocation, simplified)
}

// pplUtilityInfo returns the metadata and rates for PPL Electric Utilities.
func pplUtilityInfo() types.UtilityProviderInfo {
	pplOptions := []types.UtilityRateOption{
		{
			Field:       "netMeteringCredits",
			Name:        "Net Metering",
			Type:        types.UtilityOptionTypeSwitch,
			Description: "PPL Electric Utilities net metering tracks energy exports as kWh 1:1 full retail credits.",
			Default:     true,
			Hidden:      true,
		},
	}

	return types.UtilityProviderInfo{
		ID:   "ppl",
		Name: "PPL Electric Utilities",
		Rates: []types.UtilityRateInfo{
			{
				ID:      "ppl_rs",
				Name:    "Residential Service (Rate RS)",
				Options: pplOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return pplPeriods("ppl_rs", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "ppl_tou",
				Name:    "Time-of-Use Default Service (Rate RS TOU)",
				Options: pplOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return pplPeriods("ppl_tou", opts, []int{2026, 2027}), nil
				},
			},
		},
	}
}
