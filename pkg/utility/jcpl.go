package utility

// Tariff Audit Metadata
// - Provider(s): jcpl (Jersey Central Power & Light (JCP&L))
// - Official Sources:
//   - https://www.firstenergycorp.com/customer_choice/new_jersey/new_jersey_tariffs.html (FirstEnergy New Jersey tariff portal)
//   - https://www.firstenergycorp.com/content/dam/customer/Customer%20Choice/Files/New%20Jersey/tariffs/BPU%2014%20Part%20III%20-%20%20Eff%2012-1-2026%201.pdf (NJ BPU Tariff No. 14 Part III effective December 1, 2026, 15th Rev. Sheet No. 42, Docket No. ER25040190: Service Classifications RS and RT, 6.625% NJ SUT-inclusive volumetric charges)
//   - https://www.firstenergycorp.com/content/dam/customer/Customer%20Choice/Files/New%20Jersey/tariffs/BPU-14-Part-I+II-Eff-6-1-2026.pdf (NJ BPU Tariff No. 14 Part I and Part II Section 12 effective June 1, 2026: 1:1 full retail net metering)
// - Effective Window: 2026-12-01 through 2027-12-31 (Tariff No. 14 Part III effective 2026-12-01 carried seasonally across 2026 and 2027 until superseded)
// - Revision Cadence: Quarterly (Mar/Jun/Sep/Dec 1 Sheet No. 42 BGS Reconciliation Charge true-ups) & Semi-Annual / Annual (Jun 1 BGS-RSCP & Summer Season; Oct 1 USF & Riders; periodic NJ BPU filings)
// - Next Audit Due: 2027-03-05 (Check March 1, 2027 quarterly Sheet No. 42 BGS Reconciliation Charge true-up and NJ BPU Tariff No. 14 Part III rider updates)
// - Last Verified: 2026-12-22
// - Modeling Notes: Models SUT-inclusive (6.625% New Jersey Sales and Use Tax) bundled volumetric charges for Service Classification RS (Tier 1 <= 600 kWh/month in Jun-Sep summer; flat Oct-May winter) and Time-of-Day Service Classification RT (fixed estLocation UTC-5, 08:00-20:00 EST / 09:00-21:00 EDT Mon-Fri On-Peak year-round without holiday exclusions, Off-Peak otherwise). Includes all residential volumetric riders (NGC, SBC, RRC, ENJ, LRAM, CRC, ZEC, and TEC surcharges); excludes fixed monthly customer charges. Applies 1:1 full retail kWh net metering under Part II Section 12 (GridAdditional: false).

import (
	"time"

	"github.com/raterudder/raterudder/pkg/types"
)

const (
	// SUT-inclusive (6.625% NJ Sales and Use Tax) bundled volumetric rates ($/kWh)
	// under NJ BPU Tariff No. 14 Part III (eff. December 1, 2026, 15th Rev. Sheet No. 42, Docket No. ER25040190):
	jcplRSSummerDollarsPerKWH        = 0.181016 // Jun-Sep Tier 1 (<= 600 kWh/mo)
	jcplRSWinterDollarsPerKWH        = 0.206265 // Oct-May
	jcplRTSummerOnPeakDollarsPerKWH  = 0.271134 // Jun-Sep Mon-Fri 08:00-20:00 EST
	jcplRTSummerOffPeakDollarsPerKWH = 0.153135 // Jun-Sep Off-Peak
	jcplRTWinterOnPeakDollarsPerKWH  = 0.251586 // Oct-May Mon-Fri 08:00-20:00 EST
	jcplRTWinterOffPeakDollarsPerKWH = 0.161205 // Oct-May Off-Peak
)

func buildJCPLBoundedPeriods(loc *time.Location, start, end time.Time, simplified []touSimplifiedPeriod) []types.UtilityFeesPeriod {
	periods := buildPeriods(loc, simplified)
	for i := range periods {
		periods[i].Start = start
		periods[i].End = end
	}
	return periods
}

type jcplRateWindow struct {
	start                  time.Time
	end                    time.Time
	summer                 bool
	rsDollarsPerKWH        float64
	rtOnPeakDollarsPerKWH  float64
	rtOffPeakDollarsPerKWH float64
}

func jcplWindowsForYear(year int, loc *time.Location) []jcplRateWindow {
	jan1 := time.Date(year, time.January, 1, 0, 0, 0, 0, loc)
	jun1 := time.Date(year, time.June, 1, 0, 0, 0, 0, loc)
	oct1 := time.Date(year, time.October, 1, 0, 0, 0, 0, loc)
	nextJan1 := time.Date(year+1, time.January, 1, 0, 0, 0, 0, loc)

	return []jcplRateWindow{
		{
			start:                  jan1,
			end:                    jun1,
			summer:                 false,
			rsDollarsPerKWH:        jcplRSWinterDollarsPerKWH,
			rtOnPeakDollarsPerKWH:  jcplRTWinterOnPeakDollarsPerKWH,
			rtOffPeakDollarsPerKWH: jcplRTWinterOffPeakDollarsPerKWH,
		},
		{
			start:                  jun1,
			end:                    oct1,
			summer:                 true,
			rsDollarsPerKWH:        jcplRSSummerDollarsPerKWH,
			rtOnPeakDollarsPerKWH:  jcplRTSummerOnPeakDollarsPerKWH,
			rtOffPeakDollarsPerKWH: jcplRTSummerOffPeakDollarsPerKWH,
		},
		{
			start:                  oct1,
			end:                    nextJan1,
			summer:                 false,
			rsDollarsPerKWH:        jcplRSWinterDollarsPerKWH,
			rtOnPeakDollarsPerKWH:  jcplRTWinterOnPeakDollarsPerKWH,
			rtOffPeakDollarsPerKWH: jcplRTWinterOffPeakDollarsPerKWH,
		},
	}
}

// jcplPeriods generates SUT-inclusive volumetric pricing periods for JCP&L New Jersey.
func jcplPeriods(plan string, years []int) []types.UtilityFeesPeriod {
	var periods []types.UtilityFeesPeriod

	for _, year := range years {
		switch plan {
		case "jcpl_rs":
			for _, w := range jcplWindowsForYear(year, etLocation) {
				desc := "JCP&L Service Classification RS Winter"
				if w.summer {
					desc = "JCP&L Service Classification RS Summer (Tier 1)"
				}
				periods = append(periods, buildJCPLBoundedPeriods(etLocation, w.start, w.end, []touSimplifiedPeriod{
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

		case "jcpl_rt":
			// Service Classification RT defines On-Peak in fixed Eastern Standard Time (EST, UTC-5):
			// 8:00 AM - 8:00 PM EST (9:00 AM - 9:00 PM EDT) Monday-Friday year-round, with no holiday exclusions.
			rtOnPeakHours := []types.UtilityHourPeriod{{HourStart: 8, HourEnd: 20}}
			for _, w := range jcplWindowsForYear(year, estLocation) {
				season := "Winter"
				if w.summer {
					season = "Summer"
				}
				periods = append(periods, buildJCPLBoundedPeriods(estLocation, w.start, w.end, []touSimplifiedPeriod{
					{
						HoursAndDays: []touSimplifiedHoursAndDays{
							{
								Name:          "On-Peak",
								Hours:         rtOnPeakHours,
								Weekday:       true,
								DollarsPerKWH: w.rtOnPeakDollarsPerKWH,
								Description:   "JCP&L Service Classification RT " + season + " Weekday On-Peak",
							},
						},
						OtherName:          "Off-Peak",
						OtherDollarsPerKWH: w.rtOffPeakDollarsPerKWH,
						OtherDescription:   "JCP&L Service Classification RT " + season + " Off-Peak",
					},
				})...)
			}

		default:
			panic("unknown jcpl plan: " + plan)
		}
	}

	return periods
}

// jcplUtilityInfo returns the metadata and residential rate schedules for Jersey Central Power & Light (JCP&L).
func jcplUtilityInfo() types.UtilityProviderInfo {
	jcplOptions := []types.UtilityRateOption{
		{
			Field:       "netMeteringCredits",
			Name:        "Net Metering",
			Type:        types.UtilityOptionTypeSwitch,
			Description: "JCP&L net metering tracks energy exports as kWh 1:1 credits.",
			Default:     true,
			Hidden:      true,
		},
	}

	return types.UtilityProviderInfo{
		ID:   "jcpl",
		Name: "Jersey Central Power & Light (JCP&L)",
		Rates: []types.UtilityRateInfo{
			{
				ID:      "jcpl_rs",
				Name:    "Residential Service (RS)",
				Options: jcplOptions,
				GetFees: func(types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return jcplPeriods("jcpl_rs", []int{2026, 2027}), nil
				},
			},
			{
				ID:      "jcpl_rt",
				Name:    "Residential Time-of-Day (RT)",
				Options: jcplOptions,
				GetFees: func(types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return jcplPeriods("jcpl_rt", []int{2026, 2027}), nil
				},
			},
		},
	}
}
