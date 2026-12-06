package utility

// Tariff Audit Metadata
// - Provider(s): pse (Puget Sound Energy)
// - Official Sources:
//   - https://www.pse.com/en/pages/rates/schedule-summaries
//   - https://www.pse.com/-/media/Project/PSE/Portal/Rate-documents/summ_elec_prices_2026_10_01.pdf
//   - https://www.pse.com/-/media/Project/PSE/Portal/Rate-documents/summ_elec_prices_2026_05_01.pdf
//   - https://www.pse.com/-/media/Project/PSE/Portal/Rate-documents/Summary/summ_elec_prices_2026_02_01.pdf?rev=785c6d9efec247d5b41cfa9a7d1e29b2&sc_lang=en
//   - https://www.pse.com/-/media/Project/PSE/Portal/Rate-documents/Summary/summ_elec_prices_2026_01_29.pdf
//   - https://www.pse.com/-/media/Project/PSE/Portal/Rate-documents/Summary/summ_elec_prices_2026_01_01.pdf
//   - https://www.pse.com/-/media/Project/PSE/Portal/Rate-documents/Electric/elec_sch_007.pdf
//   - https://www.pse.com/-/media/Project/PSE/Portal/Rate-documents/Electric/elec_sch_307.pdf
//   - https://www.pse.com/-/media/Project/PSE/Portal/Rate-documents/Electric/elec_sch_327.pdf
//   - https://www.pse.com/-/media/Project/PSE/Portal/Rate-documents/Electric/elec_sch_150.pdf
//   - https://www.pse.com/en/green-options/Renewable-Energy-Programs/Net-Metering
//   - WA UTC WN U-60, Electric Tariff G: Schedule 7 (39th Rev. Sheet No. 7, Original Sheet No. 7.1 & 7th Rev. Sheet No. 7-A), Schedule 150 (9th Rev. Sheet No. 150), Schedule 307 (3rd Rev. Sheet No. 307-A), Schedule 327 (3rd Rev. Sheet No. 327-A)
// - Effective Window: 2026-01-01 through 2027-12-31 (2026-10-01 summary rates carried through 2027-12-31 until superseded)
// - Revision Cadence: Semi-Annual / Annual (General rate case MYRP step Jan 29; rider adjustments typically Feb 1, May 1, and Oct 1)
// - Next Audit Due: 2027-01-29 (Check WA UTC WN U-60 multi-year rate plan January 2027 step and rider summaries for Schedules 7, 307, and 327)
// - Last Verified: 2026-11-30
// - Modeling Notes: Models Total Per kWh across 2026 Summary of Electric Prices windows ([2026-01-01, 2026-01-29), [2026-01-29, 2026-02-01), +$0.043506/kWh in [2026-02-01, 2026-05-01), +$0.045867/kWh in [2026-05-01, 2026-10-01), and +$0.047521/kWh from 2026-10-01 through 2027-12-31) on Tier 1 (First 600 kWh) Schedule 7 ($0.141598/kWh base eff. Jan 29, 2026) and Schedules 307 & 327 (Mon-Fri On-Peak excl. observed legal holidays); omits de minimis +$0.001113/kWh Schedule 141WFP delta on 2026-03-21 (<1% and <$0.0025/kWh) and fixed Basic Charges ($7.49/mo); Schedule 7 uses 1:1 net metering under Schedule 150, whereas Schedules 307 and 327 are ineligible for Schedule 150 net metering ($0.00/kWh export credit).

import (
	"math"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
)

// TODO: Support Schedule 317 when peak time events can be programmatically determined.

const (
	// WA UTC WN U-60 base Energy Charges effective January 29, 2026 (MYRP Year 2 step).
	pseSchedule7Tier1BaseDollarsPerKWH = 0.141598

	pseSchedule307WinterPeakBaseDollarsPerKWH = 0.532445
	pseSchedule307SummerPeakBaseDollarsPerKWH = 0.335186
	pseSchedule307OffPeakBaseDollarsPerKWH    = 0.108197

	pseSchedule327WinterPeakBaseDollarsPerKWH    = 0.503575
	pseSchedule327WinterOffPeakBaseDollarsPerKWH = 0.127088
	pseSchedule327SummerPeakBaseDollarsPerKWH    = 0.271839
	pseSchedule327SummerOffPeakBaseDollarsPerKWH = 0.122055
	pseSchedule327SuperOffPeakBaseDollarsPerKWH  = 0.075542

	// Combined mandatory supplemental riders per PSE Summary of Electric Prices.
	pseJan292026TOURidersDollarsPerKWH = 0.045922
	pseFeb2026RidersDollarsPerKWH      = 0.043506
	pseMay2026RidersDollarsPerKWH      = 0.045867
	pseOct2026RidersDollarsPerKWH      = 0.047521
)

func roundPSEDollarsPerKWH(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}

func clipPSEPeriods(periods []types.UtilityFeesPeriod, windowStart, windowEnd time.Time) []types.UtilityFeesPeriod {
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

type pseRateWindow struct {
	start                          time.Time
	end                            time.Time
	s7Tier1DollarsPerKWH           float64
	s307WinterPeakDollarsPerKWH    float64
	s307SummerPeakDollarsPerKWH    float64
	s307OffPeakDollarsPerKWH       float64
	s327WinterPeakDollarsPerKWH    float64
	s327WinterOffPeakDollarsPerKWH float64
	s327SummerPeakDollarsPerKWH    float64
	s327SummerOffPeakDollarsPerKWH float64
	s327SuperOffPeakDollarsPerKWH  float64
}

func pseWindowWithRiders(start, end time.Time, ridersDollarsPerKWH float64) pseRateWindow {
	return pseRateWindow{
		start:                          start,
		end:                            end,
		s7Tier1DollarsPerKWH:           roundPSEDollarsPerKWH(pseSchedule7Tier1BaseDollarsPerKWH + ridersDollarsPerKWH),
		s307WinterPeakDollarsPerKWH:    roundPSEDollarsPerKWH(pseSchedule307WinterPeakBaseDollarsPerKWH + ridersDollarsPerKWH),
		s307SummerPeakDollarsPerKWH:    roundPSEDollarsPerKWH(pseSchedule307SummerPeakBaseDollarsPerKWH + ridersDollarsPerKWH),
		s307OffPeakDollarsPerKWH:       roundPSEDollarsPerKWH(pseSchedule307OffPeakBaseDollarsPerKWH + ridersDollarsPerKWH),
		s327WinterPeakDollarsPerKWH:    roundPSEDollarsPerKWH(pseSchedule327WinterPeakBaseDollarsPerKWH + ridersDollarsPerKWH),
		s327WinterOffPeakDollarsPerKWH: roundPSEDollarsPerKWH(pseSchedule327WinterOffPeakBaseDollarsPerKWH + ridersDollarsPerKWH),
		s327SummerPeakDollarsPerKWH:    roundPSEDollarsPerKWH(pseSchedule327SummerPeakBaseDollarsPerKWH + ridersDollarsPerKWH),
		s327SummerOffPeakDollarsPerKWH: roundPSEDollarsPerKWH(pseSchedule327SummerOffPeakBaseDollarsPerKWH + ridersDollarsPerKWH),
		s327SuperOffPeakDollarsPerKWH:  roundPSEDollarsPerKWH(pseSchedule327SuperOffPeakBaseDollarsPerKWH + ridersDollarsPerKWH),
	}
}

func pseWindowsForYear(year int) []pseRateWindow {
	jan1PreMYRP := pseRateWindow{
		s7Tier1DollarsPerKWH:           0.176523,
		s307WinterPeakDollarsPerKWH:    0.548575,
		s307SummerPeakDollarsPerKWH:    0.362354,
		s307OffPeakDollarsPerKWH:       0.148065,
		s327WinterPeakDollarsPerKWH:    0.521191,
		s327WinterOffPeakDollarsPerKWH: 0.165866,
		s327SummerPeakDollarsPerKWH:    0.302481,
		s327SummerOffPeakDollarsPerKWH: 0.161116,
		s327SuperOffPeakDollarsPerKWH:  0.117218,
	}

	if year < 2026 {
		return []pseRateWindow{jan1PreMYRP}
	}

	if year == 2026 {
		jan1 := time.Date(2026, time.January, 1, 0, 0, 0, 0, ptLocation)
		jan29 := time.Date(2026, time.January, 29, 0, 0, 0, 0, ptLocation)
		feb1 := time.Date(2026, time.February, 1, 0, 0, 0, 0, ptLocation)
		may1 := time.Date(2026, time.May, 1, 0, 0, 0, 0, ptLocation)
		oct1 := time.Date(2026, time.October, 1, 0, 0, 0, 0, ptLocation)
		nextJan1 := time.Date(2027, time.January, 1, 0, 0, 0, 0, ptLocation)

		wJan1 := jan1PreMYRP
		wJan1.start = jan1
		wJan1.end = jan29

		wJan29 := pseWindowWithRiders(jan29, feb1, pseJan292026TOURidersDollarsPerKWH)
		wJan29.s7Tier1DollarsPerKWH = 0.185104

		return []pseRateWindow{
			wJan1,
			wJan29,
			pseWindowWithRiders(feb1, may1, pseFeb2026RidersDollarsPerKWH),
			pseWindowWithRiders(may1, oct1, pseMay2026RidersDollarsPerKWH),
			pseWindowWithRiders(oct1, nextJan1, pseOct2026RidersDollarsPerKWH),
		}
	}

	return []pseRateWindow{
		pseWindowWithRiders(time.Time{}, time.Time{}, pseOct2026RidersDollarsPerKWH),
	}
}

// shiftPSEWeekendHoliday shifts a holiday to Friday if it falls on a Saturday,
// or to Monday if it falls on a Sunday.
func shiftPSEWeekendHoliday(t time.Time) time.Time {
	switch t.Weekday() {
	case time.Saturday:
		return t.AddDate(0, 0, -1)
	case time.Sunday:
		return t.AddDate(0, 0, 1)
	default:
		return t
	}
}

// getPSEHolidays returns observed legal holidays for Puget Sound Energy (PSE).
func getPSEHolidays(year int) []string {
	holidays := []time.Time{
		shiftPSEWeekendHoliday(newYearsDay(year)),
		martinLutherKingDay(year),
		presidentsDay(year),
		memorialDay(year),
		shiftPSEWeekendHoliday(juneteenth(year)),
		shiftPSEWeekendHoliday(independenceDay(year)),
		laborDay(year),
		shiftPSEWeekendHoliday(veteransDay(year)),
		thanksgivingDay(year),
		thanksgivingDay(year).AddDate(0, 0, 1), // Native American Heritage Day (day after Thanksgiving)
		shiftPSEWeekendHoliday(christmasDay(year)),
		shiftPSEWeekendHoliday(newYearsDay(year + 1)),
	}
	return formatHolidays(holidays, year)
}

// psePeriods generates pricing periods for Puget Sound Energy (PSE).
func psePeriods(plan string, _ types.UtilityRateOptions, years []int) []types.UtilityFeesPeriod {
	var periods []types.UtilityFeesPeriod

	for _, year := range years {
		holidays := getPSEHolidays(year)

		for _, w := range pseWindowsForYear(year) {
			var raw []types.UtilityFeesPeriod

			switch plan {
			case "pse_7":
				// Schedule 7: Residential Service (Tier 1 First 600 kWh Total Per kWh)
				raw = buildPeriods(ptLocation, []touSimplifiedPeriod{
					{
						Year:               year,
						MonthStart:         time.January,
						MonthEnd:           time.December,
						OtherDollarsPerKWH: w.s7Tier1DollarsPerKWH,
						OtherDescription:   "PSE Schedule 7 Residential Service",
					},
				})

			case "pse_307":
				// Schedule 307: Residential Service Time-of-Use (3rd Rev. Sheet No. 307-A)
				// Excluded from Schedule 150 net metering ($0.00/kWh export credit).
				// Winter (October 1 - March 31):
				//   On-Peak: Mon-Fri 7 AM - 10 AM & 5 PM - 8 PM, excl. observed legal holidays
				//   Off-Peak: all other hours, weekends, and holidays
				// Summer (April 1 - September 30):
				//   On-Peak: Mon-Fri 5 PM - 8 PM, excl. observed legal holidays
				//   Off-Peak: all other hours, weekends, and holidays
				peakHoursWinter := []types.UtilityHourPeriod{{HourStart: 7, HourEnd: 10}, {HourStart: 17, HourEnd: 20}}
				peakHoursSummer := []types.UtilityHourPeriod{{HourStart: 17, HourEnd: 20}}

				// Winter (Jan-Mar)
				winterHols1 := touSimplifiedPeriod{
					Year:                               year,
					MonthStart:                         time.January,
					MonthEnd:                           time.March,
					SpecificDates:                      holidays,
					SeparateGenerationCredit:           true,
					OtherName:                          "Off-Peak",
					OtherDollarsPerKWH:                 w.s307OffPeakDollarsPerKWH,
					OtherGenerationCreditDollarsPerKWH: 0,
					OtherDescription:                   "PSE Schedule 307 Winter Holiday Off-Peak",
				}
				winterReg1 := touSimplifiedPeriod{
					Year:                     year,
					MonthStart:               time.January,
					MonthEnd:                 time.March,
					SpecificDates:            holidays,
					SpecificDatesNot:         true,
					SeparateGenerationCredit: true,
					HoursAndDays: []touSimplifiedHoursAndDays{
						{
							Name:                          "On-Peak",
							Hours:                         peakHoursWinter,
							Weekday:                       true,
							DollarsPerKWH:                 w.s307WinterPeakDollarsPerKWH,
							GenerationCreditDollarsPerKWH: 0,
							Description:                   "PSE Schedule 307 Winter Peak",
						},
					},
					OtherName:                          "Off-Peak",
					OtherDollarsPerKWH:                 w.s307OffPeakDollarsPerKWH,
					OtherGenerationCreditDollarsPerKWH: 0,
					OtherDescription:                   "PSE Schedule 307 Winter Off-Peak",
				}

				// Winter (Oct-Dec)
				winterHols2 := touSimplifiedPeriod{
					Year:                               year,
					MonthStart:                         time.October,
					MonthEnd:                           time.December,
					SpecificDates:                      holidays,
					SeparateGenerationCredit:           true,
					OtherName:                          "Off-Peak",
					OtherDollarsPerKWH:                 w.s307OffPeakDollarsPerKWH,
					OtherGenerationCreditDollarsPerKWH: 0,
					OtherDescription:                   "PSE Schedule 307 Winter Holiday Off-Peak",
				}
				winterReg2 := touSimplifiedPeriod{
					Year:                     year,
					MonthStart:               time.October,
					MonthEnd:                 time.December,
					SpecificDates:            holidays,
					SpecificDatesNot:         true,
					SeparateGenerationCredit: true,
					HoursAndDays: []touSimplifiedHoursAndDays{
						{
							Name:                          "On-Peak",
							Hours:                         peakHoursWinter,
							Weekday:                       true,
							DollarsPerKWH:                 w.s307WinterPeakDollarsPerKWH,
							GenerationCreditDollarsPerKWH: 0,
							Description:                   "PSE Schedule 307 Winter Peak",
						},
					},
					OtherName:                          "Off-Peak",
					OtherDollarsPerKWH:                 w.s307OffPeakDollarsPerKWH,
					OtherGenerationCreditDollarsPerKWH: 0,
					OtherDescription:                   "PSE Schedule 307 Winter Off-Peak",
				}

				// Summer (Apr-Sep)
				summerHols := touSimplifiedPeriod{
					Year:                               year,
					MonthStart:                         time.April,
					MonthEnd:                           time.September,
					SpecificDates:                      holidays,
					SeparateGenerationCredit:           true,
					OtherName:                          "Off-Peak",
					OtherDollarsPerKWH:                 w.s307OffPeakDollarsPerKWH,
					OtherGenerationCreditDollarsPerKWH: 0,
					OtherDescription:                   "PSE Schedule 307 Summer Holiday Off-Peak",
				}
				summerReg := touSimplifiedPeriod{
					Year:                     year,
					MonthStart:               time.April,
					MonthEnd:                 time.September,
					SpecificDates:            holidays,
					SpecificDatesNot:         true,
					SeparateGenerationCredit: true,
					HoursAndDays: []touSimplifiedHoursAndDays{
						{
							Name:                          "On-Peak",
							Hours:                         peakHoursSummer,
							Weekday:                       true,
							DollarsPerKWH:                 w.s307SummerPeakDollarsPerKWH,
							GenerationCreditDollarsPerKWH: 0,
							Description:                   "PSE Schedule 307 Summer Peak",
						},
					},
					OtherName:                          "Off-Peak",
					OtherDollarsPerKWH:                 w.s307OffPeakDollarsPerKWH,
					OtherGenerationCreditDollarsPerKWH: 0,
					OtherDescription:                   "PSE Schedule 307 Summer Off-Peak",
				}

				raw = buildPeriods(ptLocation, []touSimplifiedPeriod{
					winterHols1, winterReg1,
					winterHols2, winterReg2,
					summerHols, summerReg,
				})

			case "pse_327":
				// Schedule 327: Residential Service Time-of-Use with Super Off-Peak (3rd Rev. Sheet No. 327-A)
				// Excluded from Schedule 150 net metering ($0.00/kWh export credit).
				// Super Off-Peak: Daily 11 PM - 7 AM
				// Winter (October 1 - March 31):
				//   On-Peak: Mon-Fri 7 AM - 10 AM & 5 PM - 8 PM, excl. observed legal holidays
				//   Off-Peak: other hours (incl. Saturdays/Sundays/holidays 7 AM - 11 PM)
				// Summer (April 1 - September 30):
				//   On-Peak: Mon-Fri 7 AM - 10 AM & 5 PM - 8 PM, excl. observed legal holidays
				//   Off-Peak: other hours (incl. Saturdays/Sundays/holidays 7 AM - 11 PM)
				peakHours := []types.UtilityHourPeriod{{HourStart: 7, HourEnd: 10}, {HourStart: 17, HourEnd: 20}}
				superOffPeakHours := []types.UtilityHourPeriod{{HourStart: 23, HourEnd: 24}, {HourStart: 0, HourEnd: 7}}

				// Winter (Jan-Mar)
				winterHols1 := touSimplifiedPeriod{
					Year:                     year,
					MonthStart:               time.January,
					MonthEnd:                 time.March,
					SpecificDates:            holidays,
					SeparateGenerationCredit: true,
					HoursAndDays: []touSimplifiedHoursAndDays{
						{
							Name:                          "Super Off-Peak",
							Hours:                         superOffPeakHours,
							DollarsPerKWH:                 w.s327SuperOffPeakDollarsPerKWH,
							GenerationCreditDollarsPerKWH: 0,
							Description:                   "PSE Schedule 327 Winter Holiday Super Off-Peak",
						},
					},
					OtherName:                          "Off-Peak",
					OtherDollarsPerKWH:                 w.s327WinterOffPeakDollarsPerKWH,
					OtherGenerationCreditDollarsPerKWH: 0,
					OtherDescription:                   "PSE Schedule 327 Winter Holiday Off-Peak",
				}
				winterReg1 := touSimplifiedPeriod{
					Year:                     year,
					MonthStart:               time.January,
					MonthEnd:                 time.March,
					SpecificDates:            holidays,
					SpecificDatesNot:         true,
					SeparateGenerationCredit: true,
					HoursAndDays: []touSimplifiedHoursAndDays{
						{
							Name:                          "Super Off-Peak",
							Hours:                         superOffPeakHours,
							DollarsPerKWH:                 w.s327SuperOffPeakDollarsPerKWH,
							GenerationCreditDollarsPerKWH: 0,
							Description:                   "PSE Schedule 327 Winter Super Off-Peak",
						},
						{
							Name:                          "On-Peak",
							Hours:                         peakHours,
							Weekday:                       true,
							DollarsPerKWH:                 w.s327WinterPeakDollarsPerKWH,
							GenerationCreditDollarsPerKWH: 0,
							Description:                   "PSE Schedule 327 Winter Peak",
						},
					},
					OtherName:                          "Off-Peak",
					OtherDollarsPerKWH:                 w.s327WinterOffPeakDollarsPerKWH,
					OtherGenerationCreditDollarsPerKWH: 0,
					OtherDescription:                   "PSE Schedule 327 Winter Off-Peak",
				}

				// Winter (Oct-Dec)
				winterHols2 := touSimplifiedPeriod{
					Year:                     year,
					MonthStart:               time.October,
					MonthEnd:                 time.December,
					SpecificDates:            holidays,
					SeparateGenerationCredit: true,
					HoursAndDays: []touSimplifiedHoursAndDays{
						{
							Name:                          "Super Off-Peak",
							Hours:                         superOffPeakHours,
							DollarsPerKWH:                 w.s327SuperOffPeakDollarsPerKWH,
							GenerationCreditDollarsPerKWH: 0,
							Description:                   "PSE Schedule 327 Winter Holiday Super Off-Peak",
						},
					},
					OtherName:                          "Off-Peak",
					OtherDollarsPerKWH:                 w.s327WinterOffPeakDollarsPerKWH,
					OtherGenerationCreditDollarsPerKWH: 0,
					OtherDescription:                   "PSE Schedule 327 Winter Holiday Off-Peak",
				}
				winterReg2 := touSimplifiedPeriod{
					Year:                     year,
					MonthStart:               time.October,
					MonthEnd:                 time.December,
					SpecificDates:            holidays,
					SpecificDatesNot:         true,
					SeparateGenerationCredit: true,
					HoursAndDays: []touSimplifiedHoursAndDays{
						{
							Name:                          "Super Off-Peak",
							Hours:                         superOffPeakHours,
							DollarsPerKWH:                 w.s327SuperOffPeakDollarsPerKWH,
							GenerationCreditDollarsPerKWH: 0,
							Description:                   "PSE Schedule 327 Winter Super Off-Peak",
						},
						{
							Name:                          "On-Peak",
							Hours:                         peakHours,
							Weekday:                       true,
							DollarsPerKWH:                 w.s327WinterPeakDollarsPerKWH,
							GenerationCreditDollarsPerKWH: 0,
							Description:                   "PSE Schedule 327 Winter Peak",
						},
					},
					OtherName:                          "Off-Peak",
					OtherDollarsPerKWH:                 w.s327WinterOffPeakDollarsPerKWH,
					OtherGenerationCreditDollarsPerKWH: 0,
					OtherDescription:                   "PSE Schedule 327 Winter Off-Peak",
				}

				// Summer (Apr-Sep)
				summerHols := touSimplifiedPeriod{
					Year:                     year,
					MonthStart:               time.April,
					MonthEnd:                 time.September,
					SpecificDates:            holidays,
					SeparateGenerationCredit: true,
					HoursAndDays: []touSimplifiedHoursAndDays{
						{
							Name:                          "Super Off-Peak",
							Hours:                         superOffPeakHours,
							DollarsPerKWH:                 w.s327SuperOffPeakDollarsPerKWH,
							GenerationCreditDollarsPerKWH: 0,
							Description:                   "PSE Schedule 327 Summer Holiday Super Off-Peak",
						},
					},
					OtherName:                          "Off-Peak",
					OtherDollarsPerKWH:                 w.s327SummerOffPeakDollarsPerKWH,
					OtherGenerationCreditDollarsPerKWH: 0,
					OtherDescription:                   "PSE Schedule 327 Summer Holiday Off-Peak",
				}
				summerReg := touSimplifiedPeriod{
					Year:                     year,
					MonthStart:               time.April,
					MonthEnd:                 time.September,
					SpecificDates:            holidays,
					SpecificDatesNot:         true,
					SeparateGenerationCredit: true,
					HoursAndDays: []touSimplifiedHoursAndDays{
						{
							Name:                          "Super Off-Peak",
							Hours:                         superOffPeakHours,
							DollarsPerKWH:                 w.s327SuperOffPeakDollarsPerKWH,
							GenerationCreditDollarsPerKWH: 0,
							Description:                   "PSE Schedule 327 Summer Super Off-Peak",
						},
						{
							Name:                          "On-Peak",
							Hours:                         peakHours,
							Weekday:                       true,
							DollarsPerKWH:                 w.s327SummerPeakDollarsPerKWH,
							GenerationCreditDollarsPerKWH: 0,
							Description:                   "PSE Schedule 327 Summer Peak",
						},
					},
					OtherName:                          "Off-Peak",
					OtherDollarsPerKWH:                 w.s327SummerOffPeakDollarsPerKWH,
					OtherGenerationCreditDollarsPerKWH: 0,
					OtherDescription:                   "PSE Schedule 327 Summer Off-Peak",
				}

				raw = buildPeriods(ptLocation, []touSimplifiedPeriod{
					winterHols1, winterReg1,
					winterHols2, winterReg2,
					summerHols, summerReg,
				})
			}

			periods = append(periods, clipPSEPeriods(raw, w.start, w.end)...)
		}
	}

	return periods
}

// pseUtilityInfo returns metadata for Puget Sound Energy (PSE).
func pseUtilityInfo() types.UtilityProviderInfo {
	pseOptions := []types.UtilityRateOption{
		{
			Field:       "netMeteringCredits",
			Name:        "Net Metering",
			Type:        types.UtilityOptionTypeSwitch,
			Description: "Puget Sound Energy net metering tracks energy exports as kWh 1:1 credits.",
			Default:     true,
			Hidden:      true,
		},
	}

	return types.UtilityProviderInfo{
		ID:   "pse",
		Name: "Puget Sound Energy",
		Rates: []types.UtilityRateInfo{
			{
				ID:      "pse_7",
				Name:    "Residential Service (Schedule 7)",
				Options: pseOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return psePeriods("pse_7", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "pse_307",
				Name:    "Residential Service Time-of-Use (Schedule 307)",
				Options: nil,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return psePeriods("pse_307", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "pse_327",
				Name:    "Residential Service Time-of-Use with Super Off-Peak (Schedule 327)",
				Options: nil,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return psePeriods("pse_327", opts, []int{2026, 2027}), nil
				},
			},
		},
	}
}
