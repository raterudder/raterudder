package utility

// Tariff Audit Metadata
// - Provider(s): idaho (Idaho Power)
// - Official Sources:
//   - https://www.idahopower.com/about-us/rates-and-regulatory/retail-tariffs-idaho/
//   - https://docs.idahopower.com/pdfs/aboutus/ratesregulatory/tariffs/156.pdf
//   - https://docs.idahopower.com/pdfs/aboutus/ratesregulatory/tariffs/schedule-5.pdf
//   - https://docs.idahopower.com/pdfs/aboutus/ratesregulatory/tariffs/313.pdf
//   - https://docs.idahopower.com/pdfs/aboutus/ratesregulatory/tariffs/204.pdf
//   - https://docs.idahopower.com/pdfs/aboutus/ratesregulatory/tariffs/48.pdf
//   - https://docs.idahopower.com/pdfs/aboutus/ratesregulatory/tariffs/198.pdf
//   - https://docs.idahopower.com/pdfs/AboutUs/RatesRegulatory/Filings/april152026application1.pdf
//   - https://puc.idaho.gov/case?util=1&closed=0
//   - I.P.U.C. No. 30, Tariff No. 101: Schedule 1 (4th Rev. Sheet No. 1-2), Schedule 5 (1st Rev. Sheet No. 5-1, 4th Rev. Sheet No. 5-2, Orig. Sheet No. 5-3), Schedule 6 (Orig. Sheet No. 6-8, 4th Rev. Sheet No. 6-9, per Order No. 36892), Schedule 55 (4th Rev. Sheet No. 55-3, per Order No. 37054 & Case No. IPC-E-26-10), Schedule 84, and Schedule 91 (Orig. Sheet No. 91-1, per Order No. 36067)
// - Effective Window: 2026-01-01 through until superseded (modeled through 2027-12-31; June 1, 2026 Schedule 55 PCA carried through 2027)
// - Revision Cadence: Semi-Annual / Annual (June 1 Schedule 55 PCA/FCA adjustments; January 1 general rate & Export Credit Rate updates)
// - Next Audit Due: 2027-01-05 (Check IPUC January 1, 2027 Schedules 1, 5, and 6 and Export Credit Rate sheets; next Schedule 55 PCA filing effective June 1, 2027)
// - Last Verified: 2026-11-30
// - Modeling Notes: Applies mandatory Schedule 91 Energy Efficiency Rider (2.35% multiplier on base charges) plus Schedule 55 Power Cost Adjustment (+$0.002191/kWh on Schedules 1 & 5 and +$0.002192/kWh on Schedule 6 in Jan-May 2026 per Case No. IPC-E-26-10; +$0.005392/kWh across Schedules 1, 5, & 6 from June 1, 2026 onward per Order No. 37054). Schedule 1 (`idaho_std`) models Tier 1 (First 800 kWh) base energy charges ($0.121195/kWh summer, $0.099332/kWh non-summer). Schedule 5 (`idaho_tod`) models optional Residential Time-of-Use rates for non-generating homes ($0.00/kWh export credit, `SeparateGenerationCredit: true`). Schedule 6 (`idaho_tou`) and `idaho_std` support On-Site Generation export credits ($0.156836/kWh summer on-peak Mon-Sat 3-11 PM excl. holidays, $0.033920/kWh summer off-peak, $0.029019/kWh non-summer) or legacy 1:1 net metering (`net`) via `netMeteringScheme`. Excludes $15.00/mo Service Charge, sub-mill de minimis riders (Schedules 54, 97, and 98), municipal franchise/county surcharges (Schedules 95/96), and long-closed Schedule 3.

import (
	"time"

	"github.com/raterudder/raterudder/pkg/types"
)

const (
	// Schedule 91 Energy Efficiency Rider: 2.35% of monthly billed base charges on Schedules 1, 5, and 6.
	idahoSchedule91Multiplier = 1.0235

	// Schedule 55 Power Cost Adjustment (PCA) volumetric rates ($/kWh).
	// Jan-May 2026 per Case No. IPC-E-26-10; June 1, 2026 onward per IPUC Order No. 37054 (4th Rev. Sheet No. 55-3).
	idahoJanMay2026StdTODPCADollarsPerKWH = 0.002191
	idahoJanMay2026TOUPCADollarsPerKWH    = 0.002192
	idahoJun2026PCADollarsPerKWH          = 0.005392

	// Schedule 1 Residential Service Standard Plan Tier 1 (first 800 kWh) base energy charges ($/kWh).
	idahoStdSummerBaseDollarsPerKWH    = 0.121195
	idahoStdNonSummerBaseDollarsPerKWH = 0.099332

	// Schedules 5 & 6 Residential Time-of-Use base energy charges ($/kWh).
	idahoTOUSummerOnPeakBaseDollarsPerKWH     = 0.299185
	idahoTOUSummerMidPeakBaseDollarsPerKWH    = 0.149594
	idahoTOUSummerOffPeakBaseDollarsPerKWH    = 0.074797
	idahoTOUNonSummerOnPeakBaseDollarsPerKWH  = 0.138347
	idahoTOUNonSummerOffPeakBaseDollarsPerKWH = 0.092231

	// Schedule 6 On-Site Generation export credit rates ($/kWh).
	idahoOnSiteSummerOnPeakExportDollarsPerKWH  = 0.156836
	idahoOnSiteSummerOffPeakExportDollarsPerKWH = 0.033920
	idahoOnSiteNonSummerExportDollarsPerKWH     = 0.029019
)

// shiftIdahoSundayHoliday shifts a holiday to Monday if it falls on a Sunday.
func shiftIdahoSundayHoliday(t time.Time) time.Time {
	if t.Weekday() == time.Sunday {
		return t.AddDate(0, 0, 1)
	}
	return t
}

// getIdahoHolidays returns observed holidays for Idaho Power.
// If New Year's Day, Independence Day, or Christmas Day falls on a Sunday, the following Monday is observed.
func getIdahoHolidays(year int) []string {
	holidays := []time.Time{
		shiftIdahoSundayHoliday(newYearsDay(year)),
		memorialDay(year),
		shiftIdahoSundayHoliday(independenceDay(year)),
		laborDay(year),
		thanksgivingDay(year),
		shiftIdahoSundayHoliday(christmasDay(year)),
	}
	return formatHolidays(holidays, year)
}

// idahoPeriods generates pricing periods for Idaho Power.
func idahoPeriods(plan string, opts types.UtilityRateOptions, years []int) []types.UtilityFeesPeriod {
	var periods []types.UtilityFeesPeriod

	for _, year := range years {
		holidays := getIdahoHolidays(year)

		janMayPCADollarsPerKWH := idahoJun2026PCADollarsPerKWH
		if year <= 2026 {
			if plan == "idaho_tou" {
				janMayPCADollarsPerKWH = idahoJanMay2026TOUPCADollarsPerKWH
			} else {
				janMayPCADollarsPerKWH = idahoJanMay2026StdTODPCADollarsPerKWH
			}
		}

		switch plan {
		case "idaho_std":
			// Schedule 1 (Standard Plan)
			// Base Summer (June 1 - September 30): $0.121195/kWh * 1.0235 + Schedule 55 PCA
			// Base Non-Summer (October 1 - May 31): $0.099332/kWh * 1.0235 + Schedule 55 PCA
			simplified := []touSimplifiedPeriod{
				{
					Year:               year,
					MonthStart:         time.January,
					MonthEnd:           time.May,
					OtherDollarsPerKWH: idahoStdNonSummerBaseDollarsPerKWH*idahoSchedule91Multiplier + janMayPCADollarsPerKWH,
					OtherDescription:   "Idaho Power Standard Plan Non-Summer Rate",
				},
				{
					Year:               year,
					MonthStart:         time.June,
					MonthEnd:           time.September,
					OtherDollarsPerKWH: idahoStdSummerBaseDollarsPerKWH*idahoSchedule91Multiplier + idahoJun2026PCADollarsPerKWH,
					OtherDescription:   "Idaho Power Standard Plan Summer Rate",
				},
				{
					Year:               year,
					MonthStart:         time.October,
					MonthEnd:           time.December,
					OtherDollarsPerKWH: idahoStdNonSummerBaseDollarsPerKWH*idahoSchedule91Multiplier + idahoJun2026PCADollarsPerKWH,
					OtherDescription:   "Idaho Power Standard Plan Non-Summer Rate",
				},
			}
			periods = append(periods, buildPeriods(mtLocation, simplified)...)

		case "idaho_tou", "idaho_tod":
			// Schedule 6 (On-Site Generation TOU) & Schedule 5 (Residential Time-of-Use Plan)
			// Base rates multiplied by 1.0235 (Schedule 91) plus Schedule 55 PCA:
			// Summer (June 1 - September 30):
			//   On-Peak: $0.299185/kWh base (Mon-Sat 7 PM - 11 PM, excl. holidays)
			//   Mid-Peak: $0.149594/kWh base (Mon-Sat 3 PM - 7 PM, excl. holidays)
			//   Off-Peak: $0.074797/kWh base (all other times)
			// Non-Summer (October 1 - May 31):
			//   On-Peak: $0.138347/kWh base (Mon-Sat 6 AM - 9 AM & 5 PM - 8 PM, excl. holidays)
			//   Off-Peak: $0.092231/kWh base (all other times)
			descPrefix := "Idaho Power TOU"
			if plan == "idaho_tod" {
				descPrefix = "Idaho Power Schedule 5"
			}

			summerOnPeakDollarsPerKWH := idahoTOUSummerOnPeakBaseDollarsPerKWH*idahoSchedule91Multiplier + idahoJun2026PCADollarsPerKWH
			summerMidPeakDollarsPerKWH := idahoTOUSummerMidPeakBaseDollarsPerKWH*idahoSchedule91Multiplier + idahoJun2026PCADollarsPerKWH
			summerOffPeakDollarsPerKWH := idahoTOUSummerOffPeakBaseDollarsPerKWH*idahoSchedule91Multiplier + idahoJun2026PCADollarsPerKWH

			janMayOnPeakDollarsPerKWH := idahoTOUNonSummerOnPeakBaseDollarsPerKWH*idahoSchedule91Multiplier + janMayPCADollarsPerKWH
			janMayOffPeakDollarsPerKWH := idahoTOUNonSummerOffPeakBaseDollarsPerKWH*idahoSchedule91Multiplier + janMayPCADollarsPerKWH

			octDecOnPeakDollarsPerKWH := idahoTOUNonSummerOnPeakBaseDollarsPerKWH*idahoSchedule91Multiplier + idahoJun2026PCADollarsPerKWH
			octDecOffPeakDollarsPerKWH := idahoTOUNonSummerOffPeakBaseDollarsPerKWH*idahoSchedule91Multiplier + idahoJun2026PCADollarsPerKWH

			summerHoliday := touSimplifiedPeriod{
				Year:               year,
				MonthStart:         time.June,
				MonthEnd:           time.September,
				SpecificDates:      holidays,
				OtherName:          "Off-Peak",
				OtherDollarsPerKWH: summerOffPeakDollarsPerKWH,
				OtherDescription:   descPrefix + " Summer Holiday Off-Peak",
			}
			summerRegular := touSimplifiedPeriod{
				Year:             year,
				MonthStart:       time.June,
				MonthEnd:         time.September,
				SpecificDates:    holidays,
				SpecificDatesNot: true,
				HoursAndDays: []touSimplifiedHoursAndDays{
					{
						Name:          "On-Peak",
						Hours:         []types.UtilityHourPeriod{{HourStart: 19, HourEnd: 23}},
						DaysOfTheWeek: []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday},
						DollarsPerKWH: summerOnPeakDollarsPerKWH,
						Description:   descPrefix + " Summer On-Peak",
					},
					{
						Name:          "Mid-Peak",
						Hours:         []types.UtilityHourPeriod{{HourStart: 15, HourEnd: 19}},
						DaysOfTheWeek: []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday},
						DollarsPerKWH: summerMidPeakDollarsPerKWH,
						Description:   descPrefix + " Summer Mid-Peak",
					},
				},
				OtherName:          "Off-Peak",
				OtherDollarsPerKWH: summerOffPeakDollarsPerKWH,
				OtherDescription:   descPrefix + " Summer Off-Peak",
			}

			winterHoliday1 := touSimplifiedPeriod{
				Year:               year,
				MonthStart:         time.January,
				MonthEnd:           time.May,
				SpecificDates:      holidays,
				OtherName:          "Off-Peak",
				OtherDollarsPerKWH: janMayOffPeakDollarsPerKWH,
				OtherDescription:   descPrefix + " Non-Summer Holiday Off-Peak",
			}
			winterRegular1 := touSimplifiedPeriod{
				Year:             year,
				MonthStart:       time.January,
				MonthEnd:         time.May,
				SpecificDates:    holidays,
				SpecificDatesNot: true,
				HoursAndDays: []touSimplifiedHoursAndDays{
					{
						Name: "On-Peak",
						Hours: []types.UtilityHourPeriod{
							{HourStart: 6, HourEnd: 9},
							{HourStart: 17, HourEnd: 20},
						},
						DaysOfTheWeek: []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday},
						DollarsPerKWH: janMayOnPeakDollarsPerKWH,
						Description:   descPrefix + " Non-Summer On-Peak",
					},
				},
				OtherName:          "Off-Peak",
				OtherDollarsPerKWH: janMayOffPeakDollarsPerKWH,
				OtherDescription:   descPrefix + " Non-Summer Off-Peak",
			}

			winterHoliday2 := touSimplifiedPeriod{
				Year:               year,
				MonthStart:         time.October,
				MonthEnd:           time.December,
				SpecificDates:      holidays,
				OtherName:          "Off-Peak",
				OtherDollarsPerKWH: octDecOffPeakDollarsPerKWH,
				OtherDescription:   descPrefix + " Non-Summer Holiday Off-Peak",
			}
			winterRegular2 := touSimplifiedPeriod{
				Year:             year,
				MonthStart:       time.October,
				MonthEnd:         time.December,
				SpecificDates:    holidays,
				SpecificDatesNot: true,
				HoursAndDays: []touSimplifiedHoursAndDays{
					{
						Name: "On-Peak",
						Hours: []types.UtilityHourPeriod{
							{HourStart: 6, HourEnd: 9},
							{HourStart: 17, HourEnd: 20},
						},
						DaysOfTheWeek: []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday},
						DollarsPerKWH: octDecOnPeakDollarsPerKWH,
						Description:   descPrefix + " Non-Summer On-Peak",
					},
				},
				OtherName:          "Off-Peak",
				OtherDollarsPerKWH: octDecOffPeakDollarsPerKWH,
				OtherDescription:   descPrefix + " Non-Summer Off-Peak",
			}

			periods = append(periods, buildPeriods(mtLocation, []touSimplifiedPeriod{
				summerHoliday,
				summerRegular,
				winterHoliday1,
				winterRegular1,
				winterHoliday2,
				winterRegular2,
			})...)
		}

		// Schedule 5 (idaho_tod) is for non-generating residential homes ($0.00/kWh export credit).
		if plan == "idaho_tod" {
			periods = append(periods, buildPeriods(mtLocation, []touSimplifiedPeriod{
				{
					Year:                               year,
					MonthStart:                         time.January,
					MonthEnd:                           time.December,
					OnlySeparateGenerationCredit:       true,
					OtherGenerationCreditDollarsPerKWH: 0,
					OtherDescription:                   "Idaho Power Schedule 5 No Export Credit",
				},
			})...)
			continue
		}

		// Export scheme: "on_site" (Residential Service On-Site Generation Net Billing)
		// "net" (Standard 1:1 Net Metering) is handled automatically at controller level without separate credit periods.
		scheme := opts.NetMeteringScheme
		if scheme == "" {
			scheme = "on_site"
		}

		if scheme == "on_site" {
			// Summer (June 1 - September 30):
			//   On-Peak: $0.156836/kWh (Mon-Sat 3 PM - 11 PM, excl. holidays)
			//   Off-Peak: $0.033920/kWh (all other times)
			summerExportHoliday := touSimplifiedPeriod{
				Year:                               year,
				MonthStart:                         time.June,
				MonthEnd:                           time.September,
				SpecificDates:                      holidays,
				OnlySeparateGenerationCredit:       true,
				OtherGenerationCreditDollarsPerKWH: idahoOnSiteSummerOffPeakExportDollarsPerKWH,
				OtherDescription:                   "Idaho Power Net Billing Summer Holiday Export Credit",
			}
			summerExportRegular := touSimplifiedPeriod{
				Year:                         year,
				MonthStart:                   time.June,
				MonthEnd:                     time.September,
				SpecificDates:                holidays,
				SpecificDatesNot:             true,
				OnlySeparateGenerationCredit: true,
				HoursAndDays: []touSimplifiedHoursAndDays{
					{
						Hours:                         []types.UtilityHourPeriod{{HourStart: 15, HourEnd: 23}},
						DaysOfTheWeek:                 []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday},
						GenerationCreditDollarsPerKWH: idahoOnSiteSummerOnPeakExportDollarsPerKWH,
						Description:                   "Idaho Power Net Billing Summer On-Peak Export Credit",
					},
				},
				OtherGenerationCreditDollarsPerKWH: idahoOnSiteSummerOffPeakExportDollarsPerKWH,
				OtherDescription:                   "Idaho Power Net Billing Summer Off-Peak Export Credit",
			}

			// Non-Summer (October 1 - May 31):
			//   Off-Peak: $0.029019/kWh (all hours)
			winterExport1 := touSimplifiedPeriod{
				Year:                               year,
				MonthStart:                         time.January,
				MonthEnd:                           time.May,
				OnlySeparateGenerationCredit:       true,
				OtherGenerationCreditDollarsPerKWH: idahoOnSiteNonSummerExportDollarsPerKWH,
				OtherDescription:                   "Idaho Power Net Billing Non-Summer Export Credit",
			}
			winterExport2 := touSimplifiedPeriod{
				Year:                               year,
				MonthStart:                         time.October,
				MonthEnd:                           time.December,
				OnlySeparateGenerationCredit:       true,
				OtherGenerationCreditDollarsPerKWH: idahoOnSiteNonSummerExportDollarsPerKWH,
				OtherDescription:                   "Idaho Power Net Billing Non-Summer Export Credit",
			}

			periods = append(periods, buildPeriods(mtLocation, []touSimplifiedPeriod{
				summerExportHoliday,
				summerExportRegular,
				winterExport1,
				winterExport2,
			})...)
		}
	}

	return periods
}

// idahoUtilityInfo returns metadata for Idaho Power.
func idahoUtilityInfo() types.UtilityProviderInfo {
	idahoOptions := []types.UtilityRateOption{
		{
			Field:       "netMeteringScheme",
			Name:        "Net Metering / Export Scheme",
			Type:        types.UtilityOptionTypeSelect,
			Description: "Select your net metering or solar billing plan program.",
			Choices: []types.UtilityOptionChoice{
				{Value: "on_site", Name: "Residential Service On-Site Generation"},
				{Value: "net", Name: "Standard Net Metering (1:1)"},
			},
			Default: "on_site",
		},
	}

	return types.UtilityProviderInfo{
		ID:   "idaho",
		Name: "Idaho Power",
		Rates: []types.UtilityRateInfo{
			{
				ID:      "idaho_std",
				Name:    "Residential Service Standard Plan (Schedule 1)",
				Options: idahoOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return idahoPeriods("idaho_std", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "idaho_tou",
				Name:    "Residential Service On-Site Generation (Schedule 6 Time-of-Use)",
				Options: idahoOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return idahoPeriods("idaho_tou", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "idaho_tod",
				Name:    "Residential Service Time-of-Day (Schedule 5)",
				Options: nil,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return idahoPeriods("idaho_tod", opts, []int{2026, 2027}), nil
				},
			},
		},
	}
}
