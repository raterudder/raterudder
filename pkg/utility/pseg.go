package utility

// Tariff Audit Metadata
// - Provider(s): pseg (Public Service Electric and Gas (PSE&G))
// - Official Sources:
//   - https://nj.pseg.com/-/media/pseg/public-site/documents/current-electric-tariff/electric-tariff-17-cefev-iap-nits-usf-effective-20261001.ashx (Tariff for Electric Service B.P.U.N.J. No. 17 Electric effective October 1, 2026: Rate Schedules RS, RS-TOU 3P, RLM, Sheet 81 BGS Reconciliation Charge, Riders SBC/NGC/RGGI/ZEC/TAC/GPRC/CEF-EV/IAP/USF, 6.625% NJ SUT, and Section 15 Net Metering)
//   - https://www.nj.gov/bpu/pdf/energy/bgs/ER25040190-%202026%20BGS-%20Order%20on%20Results.pdf (NJ BPU Docket No. ER25040190 Order on 2026 BGS-RSCP Auction Results effective June 1, 2026)
//   - https://nj.myaccount.pseg.com/myservicepublic/time-of-use (PSE&G Residential Time-of-Use 3P rate windows and PJM holidays)
//   - https://nj.pseg.com/saveenergyandmoney/solarandrenewableenergy/netmetering (PSE&G Section 15 1:1 kWh Net Metering)
//   - https://nj.myaccount.pseg.com/myservicepublic/electricvehicles-residential-program (PSE&G Residential EV Program off-peak credit sunset)
// - Effective Window: 2026-01-01 through 2027-12-31 (Tariff No. 17 effective 2026-10-01 carried seasonally through 2027-12-31 until superseded)
// - Revision Cadence: Quarterly (Dec/Mar/Jun/Sep 1 Sheet 81 BGS Reconciliation Charge) & Semi-Annual/Annual (Jun 1 BGS-RSCP & Summer Season; Jul 15 Transmission; Oct 1 USF & Riders)
// - Next Audit Due: 2026-12-05 (Check December 1, 2026 Q1 Sheet 81 BGS Reconciliation Charge and B.P.U.N.J. No. 17 rider filings)
// - Last Verified: 2026-11-28
// - Modeling Notes: Models SUT-inclusive (6.625% New Jersey Sales and Use Tax) bundled volumetric charges across Rate Schedules RS (Tier 1 <= 600 kWh/month in Jun-Sep summer; flat Oct-May non-summer), RS-TOU 3P (etLocation, 00:00-06:00 Off-Peak daily, 16:00-21:00 Mon-Fri On-Peak excluding 6 PJM NERC holidays, Mid-Peak otherwise), and legacy RLM (fixed estLocation UTC-5, 07:00-21:00 EST / 08:00-22:00 EDT Mon-Fri On-Peak without holiday exclusions). Omits fixed monthly service charges, closed Rate Schedule RHS, sub-mill April 2026 SPRC adjustment, and the discontinued residential EV off-peak credit. Applies 1:1 full retail kWh net metering under Section 15.

import (
	"time"

	"github.com/raterudder/raterudder/pkg/types"
)

const (
	// SUT-inclusive (6.625% NJ Sales and Use Tax) bundled volumetric rates ($/kWh)
	// under B.P.U.N.J. No. 17 Electric across 2026 and 2027 effective windows:

	// Jan 1, 2026 - Feb 28, 2026 (including -$0.005328/kWh Sheet 81 BGS reconciliation credit):
	psegRSJanFeb2026DollarsPerKWH             = 0.253216
	psegRSTOU3PJanFeb2026OnPeakDollarsPerKWH  = 0.379461
	psegRSTOU3PJanFeb2026MidPeakDollarsPerKWH = 0.259896
	psegRSTOU3PJanFeb2026OffPeakDollarsPerKWH = 0.099462
	psegRLMJanFeb2026OnPeakDollarsPerKWH      = 0.407671
	psegRLMJanFeb2026OffPeakDollarsPerKWH     = 0.116265

	// Mar 1, 2026 - May 31, 2026 ($0.00/kWh Sheet 81 BGS reconciliation):
	psegRSMarMay2026DollarsPerKWH             = 0.258544
	psegRSTOU3PMarMay2026OnPeakDollarsPerKWH  = 0.384789
	psegRSTOU3PMarMay2026MidPeakDollarsPerKWH = 0.265224
	psegRSTOU3PMarMay2026OffPeakDollarsPerKWH = 0.104790
	psegRLMMarMay2026OnPeakDollarsPerKWH      = 0.412999
	psegRLMMarMay2026OffPeakDollarsPerKWH     = 0.121593

	// Jun 1, 2026 - Jul 14, 2026 (NJ BPU Order ER25040190 2026 BGS-RSCP & Summer season):
	psegRSJunJul142026DollarsPerKWH             = 0.280858
	psegRSTOU3PJunJul142026OnPeakDollarsPerKWH  = 0.591895
	psegRSTOU3PJunJul142026MidPeakDollarsPerKWH = 0.260739
	psegRSTOU3PJunJul142026OffPeakDollarsPerKWH = 0.095615
	psegRLMJunJul142026OnPeakDollarsPerKWH      = 0.502249
	psegRLMJunJul142026OffPeakDollarsPerKWH     = 0.106948

	// Jul 15, 2026 - Sep 30, 2026 (transmission update):
	psegRSJul15Sep2026DollarsPerKWH             = 0.285647
	psegRSTOU3PJul15Sep2026OnPeakDollarsPerKWH  = 0.602850
	psegRSTOU3PJul15Sep2026MidPeakDollarsPerKWH = 0.266216
	psegRSTOU3PJul15Sep2026OffPeakDollarsPerKWH = 0.095615
	psegRLMJul15Sep2026OnPeakDollarsPerKWH      = 0.516343
	psegRLMJul15Sep2026OffPeakDollarsPerKWH     = 0.106948

	// Effective October 1, 2026 through 2027 (Tariff No. 17 Non-Summer Oct-May & Summer Jun-Sep):
	psegRSNonSummerOct2026DollarsPerKWH             = 0.253231
	psegRSSummer2027DollarsPerKWH                   = 0.286007
	psegRSTOU3PNonSummerOct2026OnPeakDollarsPerKWH  = 0.382736
	psegRSTOU3PNonSummerOct2026MidPeakDollarsPerKWH = 0.260048
	psegRSTOU3PNonSummerOct2026OffPeakDollarsPerKWH = 0.102011
	psegRSTOU3PSummer2027OnPeakDollarsPerKWH        = 0.603865
	psegRSTOU3PSummer2027MidPeakDollarsPerKWH       = 0.266204
	psegRSTOU3PSummer2027OffPeakDollarsPerKWH       = 0.095133
	psegRLMNonSummerOct2026OnPeakDollarsPerKWH      = 0.409477
	psegRLMNonSummerOct2026OffPeakDollarsPerKWH     = 0.117321
	psegRLMSummer2027OnPeakDollarsPerKWH            = 0.517145
	psegRLMSummer2027OffPeakDollarsPerKWH           = 0.106317
)

// shiftPSEGWeekendHoliday shifts Saturday holidays to Friday and Sunday holidays to Monday.
func shiftPSEGWeekendHoliday(t time.Time) time.Time {
	switch t.Weekday() {
	case time.Saturday:
		return t.AddDate(0, 0, -1)
	case time.Sunday:
		return t.AddDate(0, 0, 1)
	default:
		return t
	}
}

// getPSEGHolidays returns the 6 observed PJM NERC holidays for PSE&G RS-TOU 3P:
// New Year's Day, Memorial Day, Independence Day, Labor Day, Thanksgiving Day, and Christmas Day.
func getPSEGHolidays(year int) []string {
	holidays := []time.Time{
		shiftPSEGWeekendHoliday(newYearsDay(year)),
		memorialDay(year),
		shiftPSEGWeekendHoliday(independenceDay(year)),
		laborDay(year),
		thanksgivingDay(year),
		shiftPSEGWeekendHoliday(christmasDay(year)),
		shiftPSEGWeekendHoliday(newYearsDay(year + 1)),
	}
	return formatHolidays(holidays, year)
}

func buildPSEGBoundedPeriods(loc *time.Location, start, end time.Time, simplified []touSimplifiedPeriod) []types.UtilityFeesPeriod {
	periods := buildPeriods(loc, simplified)
	for i := range periods {
		periods[i].Start = start
		periods[i].End = end
	}
	return periods
}

type psegRateWindow struct {
	start                       time.Time
	end                         time.Time
	summer                      bool
	rsDollarsPerKWH             float64
	rsTOU3POnPeakDollarsPerKWH  float64
	rsTOU3PMidPeakDollarsPerKWH float64
	rsTOU3POffPeakDollarsPerKWH float64
	rlmOnPeakDollarsPerKWH      float64
	rlmOffPeakDollarsPerKWH     float64
}

func psegWindowsForYear(year int, loc *time.Location) []psegRateWindow {
	jan1 := time.Date(year, time.January, 1, 0, 0, 0, 0, loc)
	jun1 := time.Date(year, time.June, 1, 0, 0, 0, 0, loc)
	oct1 := time.Date(year, time.October, 1, 0, 0, 0, 0, loc)
	nextJan1 := time.Date(year+1, time.January, 1, 0, 0, 0, 0, loc)

	if year <= 2026 {
		mar1 := time.Date(year, time.March, 1, 0, 0, 0, 0, loc)
		jul15 := time.Date(year, time.July, 15, 0, 0, 0, 0, loc)
		return []psegRateWindow{
			{
				start:                       jan1,
				end:                         mar1,
				summer:                      false,
				rsDollarsPerKWH:             psegRSJanFeb2026DollarsPerKWH,
				rsTOU3POnPeakDollarsPerKWH:  psegRSTOU3PJanFeb2026OnPeakDollarsPerKWH,
				rsTOU3PMidPeakDollarsPerKWH: psegRSTOU3PJanFeb2026MidPeakDollarsPerKWH,
				rsTOU3POffPeakDollarsPerKWH: psegRSTOU3PJanFeb2026OffPeakDollarsPerKWH,
				rlmOnPeakDollarsPerKWH:      psegRLMJanFeb2026OnPeakDollarsPerKWH,
				rlmOffPeakDollarsPerKWH:     psegRLMJanFeb2026OffPeakDollarsPerKWH,
			},
			{
				start:                       mar1,
				end:                         jun1,
				summer:                      false,
				rsDollarsPerKWH:             psegRSMarMay2026DollarsPerKWH,
				rsTOU3POnPeakDollarsPerKWH:  psegRSTOU3PMarMay2026OnPeakDollarsPerKWH,
				rsTOU3PMidPeakDollarsPerKWH: psegRSTOU3PMarMay2026MidPeakDollarsPerKWH,
				rsTOU3POffPeakDollarsPerKWH: psegRSTOU3PMarMay2026OffPeakDollarsPerKWH,
				rlmOnPeakDollarsPerKWH:      psegRLMMarMay2026OnPeakDollarsPerKWH,
				rlmOffPeakDollarsPerKWH:     psegRLMMarMay2026OffPeakDollarsPerKWH,
			},
			{
				start:                       jun1,
				end:                         jul15,
				summer:                      true,
				rsDollarsPerKWH:             psegRSJunJul142026DollarsPerKWH,
				rsTOU3POnPeakDollarsPerKWH:  psegRSTOU3PJunJul142026OnPeakDollarsPerKWH,
				rsTOU3PMidPeakDollarsPerKWH: psegRSTOU3PJunJul142026MidPeakDollarsPerKWH,
				rsTOU3POffPeakDollarsPerKWH: psegRSTOU3PJunJul142026OffPeakDollarsPerKWH,
				rlmOnPeakDollarsPerKWH:      psegRLMJunJul142026OnPeakDollarsPerKWH,
				rlmOffPeakDollarsPerKWH:     psegRLMJunJul142026OffPeakDollarsPerKWH,
			},
			{
				start:                       jul15,
				end:                         oct1,
				summer:                      true,
				rsDollarsPerKWH:             psegRSJul15Sep2026DollarsPerKWH,
				rsTOU3POnPeakDollarsPerKWH:  psegRSTOU3PJul15Sep2026OnPeakDollarsPerKWH,
				rsTOU3PMidPeakDollarsPerKWH: psegRSTOU3PJul15Sep2026MidPeakDollarsPerKWH,
				rsTOU3POffPeakDollarsPerKWH: psegRSTOU3PJul15Sep2026OffPeakDollarsPerKWH,
				rlmOnPeakDollarsPerKWH:      psegRLMJul15Sep2026OnPeakDollarsPerKWH,
				rlmOffPeakDollarsPerKWH:     psegRLMJul15Sep2026OffPeakDollarsPerKWH,
			},
			{
				start:                       oct1,
				end:                         nextJan1,
				summer:                      false,
				rsDollarsPerKWH:             psegRSNonSummerOct2026DollarsPerKWH,
				rsTOU3POnPeakDollarsPerKWH:  psegRSTOU3PNonSummerOct2026OnPeakDollarsPerKWH,
				rsTOU3PMidPeakDollarsPerKWH: psegRSTOU3PNonSummerOct2026MidPeakDollarsPerKWH,
				rsTOU3POffPeakDollarsPerKWH: psegRSTOU3PNonSummerOct2026OffPeakDollarsPerKWH,
				rlmOnPeakDollarsPerKWH:      psegRLMNonSummerOct2026OnPeakDollarsPerKWH,
				rlmOffPeakDollarsPerKWH:     psegRLMNonSummerOct2026OffPeakDollarsPerKWH,
			},
		}
	}

	return []psegRateWindow{
		{
			start:                       jan1,
			end:                         jun1,
			summer:                      false,
			rsDollarsPerKWH:             psegRSNonSummerOct2026DollarsPerKWH,
			rsTOU3POnPeakDollarsPerKWH:  psegRSTOU3PNonSummerOct2026OnPeakDollarsPerKWH,
			rsTOU3PMidPeakDollarsPerKWH: psegRSTOU3PNonSummerOct2026MidPeakDollarsPerKWH,
			rsTOU3POffPeakDollarsPerKWH: psegRSTOU3PNonSummerOct2026OffPeakDollarsPerKWH,
			rlmOnPeakDollarsPerKWH:      psegRLMNonSummerOct2026OnPeakDollarsPerKWH,
			rlmOffPeakDollarsPerKWH:     psegRLMNonSummerOct2026OffPeakDollarsPerKWH,
		},
		{
			start:                       jun1,
			end:                         oct1,
			summer:                      true,
			rsDollarsPerKWH:             psegRSSummer2027DollarsPerKWH,
			rsTOU3POnPeakDollarsPerKWH:  psegRSTOU3PSummer2027OnPeakDollarsPerKWH,
			rsTOU3PMidPeakDollarsPerKWH: psegRSTOU3PSummer2027MidPeakDollarsPerKWH,
			rsTOU3POffPeakDollarsPerKWH: psegRSTOU3PSummer2027OffPeakDollarsPerKWH,
			rlmOnPeakDollarsPerKWH:      psegRLMSummer2027OnPeakDollarsPerKWH,
			rlmOffPeakDollarsPerKWH:     psegRLMSummer2027OffPeakDollarsPerKWH,
		},
		{
			start:                       oct1,
			end:                         nextJan1,
			summer:                      false,
			rsDollarsPerKWH:             psegRSNonSummerOct2026DollarsPerKWH,
			rsTOU3POnPeakDollarsPerKWH:  psegRSTOU3PNonSummerOct2026OnPeakDollarsPerKWH,
			rsTOU3PMidPeakDollarsPerKWH: psegRSTOU3PNonSummerOct2026MidPeakDollarsPerKWH,
			rsTOU3POffPeakDollarsPerKWH: psegRSTOU3PNonSummerOct2026OffPeakDollarsPerKWH,
			rlmOnPeakDollarsPerKWH:      psegRLMNonSummerOct2026OnPeakDollarsPerKWH,
			rlmOffPeakDollarsPerKWH:     psegRLMNonSummerOct2026OffPeakDollarsPerKWH,
		},
	}
}

// psegPeriods generates SUT-inclusive volumetric pricing periods for PSE&G New Jersey.
func psegPeriods(plan string, years []int) []types.UtilityFeesPeriod {
	var periods []types.UtilityFeesPeriod

	for _, year := range years {
		switch plan {
		case "pseg_rs":
			for _, w := range psegWindowsForYear(year, etLocation) {
				desc := "PSE&G Rate Schedule RS Non-Summer"
				if w.summer {
					desc = "PSE&G Rate Schedule RS Summer (Tier 1)"
				}
				periods = append(periods, buildPSEGBoundedPeriods(etLocation, w.start, w.end, []touSimplifiedPeriod{
					{
						HoursAndDays: []touSimplifiedHoursAndDays{
							{
								DollarsPerKWH: w.rsDollarsPerKWH,
								Description:   desc,
							},
						},
					},
				})...)
			}

		case "pseg_rs_tou_3p":
			holidays := getPSEGHolidays(year)
			offPeakHours := []types.UtilityHourPeriod{{HourStart: 0, HourEnd: 6}}
			onPeakHours := []types.UtilityHourPeriod{{HourStart: 16, HourEnd: 21}}

			for _, w := range psegWindowsForYear(year, etLocation) {
				season := "Non-Summer"
				if w.summer {
					season = "Summer"
				}
				periods = append(periods, buildPSEGBoundedPeriods(etLocation, w.start, w.end, []touSimplifiedPeriod{
					{
						SpecificDates: holidays,
						HoursAndDays: []touSimplifiedHoursAndDays{
							{
								Name:          "Off-Peak",
								Hours:         offPeakHours,
								DollarsPerKWH: w.rsTOU3POffPeakDollarsPerKWH,
								Description:   "PSE&G RS-TOU 3P " + season + " Holiday Off-Peak",
							},
						},
						OtherName:          "Mid-Peak",
						OtherDollarsPerKWH: w.rsTOU3PMidPeakDollarsPerKWH,
						OtherDescription:   "PSE&G RS-TOU 3P " + season + " Holiday Mid-Peak",
					},
					{
						SpecificDates:    holidays,
						SpecificDatesNot: true,
						HoursAndDays: []touSimplifiedHoursAndDays{
							{
								Name:          "Off-Peak",
								Hours:         offPeakHours,
								DollarsPerKWH: w.rsTOU3POffPeakDollarsPerKWH,
								Description:   "PSE&G RS-TOU 3P " + season + " Off-Peak",
							},
							{
								Name:          "On-Peak",
								Hours:         onPeakHours,
								Weekday:       true,
								DollarsPerKWH: w.rsTOU3POnPeakDollarsPerKWH,
								Description:   "PSE&G RS-TOU 3P " + season + " Weekday On-Peak",
							},
						},
						OtherName:          "Mid-Peak",
						OtherDollarsPerKWH: w.rsTOU3PMidPeakDollarsPerKWH,
						OtherDescription:   "PSE&G RS-TOU 3P " + season + " Mid-Peak",
					},
				})...)
			}

		case "pseg_rlm":
			// Rate Schedule RLM defines On-Peak in fixed Eastern Standard Time (EST, UTC-5):
			// 7:00 AM - 9:00 PM EST (8:00 AM - 10:00 PM EDT) Monday-Friday, with no holiday exclusions.
			rlmOnPeakHours := []types.UtilityHourPeriod{{HourStart: 7, HourEnd: 21}}
			for _, w := range psegWindowsForYear(year, estLocation) {
				season := "Non-Summer"
				if w.summer {
					season = "Summer"
				}
				periods = append(periods, buildPSEGBoundedPeriods(estLocation, w.start, w.end, []touSimplifiedPeriod{
					{
						HoursAndDays: []touSimplifiedHoursAndDays{
							{
								Name:          "On-Peak",
								Hours:         rlmOnPeakHours,
								Weekday:       true,
								DollarsPerKWH: w.rlmOnPeakDollarsPerKWH,
								Description:   "PSE&G Rate Schedule RLM " + season + " Weekday On-Peak",
							},
						},
						OtherName:          "Off-Peak",
						OtherDollarsPerKWH: w.rlmOffPeakDollarsPerKWH,
						OtherDescription:   "PSE&G Rate Schedule RLM " + season + " Off-Peak",
					},
				})...)
			}

		default:
			panic("unknown pseg plan: " + plan)
		}
	}

	return periods
}

// psegUtilityInfo returns the metadata and residential rate schedules for PSE&G New Jersey.
func psegUtilityInfo() types.UtilityProviderInfo {
	psegOptions := []types.UtilityRateOption{
		{
			Field:       "netMeteringCredits",
			Name:        "Net Metering",
			Type:        types.UtilityOptionTypeSwitch,
			Description: "PSE&G net metering tracks energy exports as kWh 1:1 credits.",
			Default:     true,
			Hidden:      true,
		},
	}

	return types.UtilityProviderInfo{
		ID:   "pseg",
		Name: "Public Service Electric and Gas (PSE&G)",
		Rates: []types.UtilityRateInfo{
			{
				ID:      "pseg_rs",
				Name:    "Residential Service (RS)",
				Options: psegOptions,
				GetFees: func(types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return psegPeriods("pseg_rs", []int{2026, 2027}), nil
				},
			},
			{
				ID:      "pseg_rs_tou_3p",
				Name:    "Residential Time-of-Use 3-Period (RS-TOU 3P)",
				Options: psegOptions,
				GetFees: func(types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return psegPeriods("pseg_rs_tou_3p", []int{2026, 2027}), nil
				},
			},
			{
				ID:      "pseg_rlm",
				Name:    "Residential Load Management (RLM - Legacy)",
				Options: psegOptions,
				GetFees: func(types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return psegPeriods("pseg_rlm", []int{2026, 2027}), nil
				},
			},
		},
	}
}
