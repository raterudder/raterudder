package utility

// Tariff Audit Metadata
// - Provider(s): sawnee (Sawnee EMC)
// - Official Sources:
//   - https://sawnee.coop/residential-rate-schedules
//   - https://file.sawnee.coop/web-docs/rates/Residential-Service-Rate-Schedule-H26.pdf (Schedule H-26, Residential Service, eff. 01/02/2026)
//   - https://file.sawnee.coop/web-docs/rates/Plug-In-Electric-Vehicle-Rate11.pdf (Schedule PEV-11, Plug-In Electric Vehicle, eff. 01/02/2026)
//   - https://file.sawnee.coop/web-docs/rates/Wholesale-Power-Cost-Adjustment-Schedule-R-2026.pdf (Schedule R, Wholesale Power Cost Adjustment, eff. 01/02/2026)
//   - https://file.sawnee.coop/web-docs/rates/Net-Metering-Rider-NEM-18.pdf (Schedule NEM-18, Net Metering Rider, eff. 05/01/2026)
//   - https://psc.ga.gov/utilities/electric/residential-rate-survey/ (Georgia PSC Residential Rate Survey: Winter +$0.0320/kWh & Summer +$0.03725/kWh Schedule R WPCA)
//   - https://psc.ga.gov/search/facts-document/?documentId=224962 & https://psc.ga.gov/search/facts-document/?documentId=229056 (Georgia PSC Docket No. 31536: Rider NEM-17 $0.0348/kWh through 2026-04-30 and October 2026 tariff book filings confirming Schedules H-26, TU-28, CPPR-14, PEV-11, Schedule R, and NEM-18)
// - Effective Window: 2026-01-01 through until superseded (modeled through 2027-12-31; Rider NEM-17 2026-01-01 through 2026-04-30, Rider NEM-18 eff. 2026-05-01)
// - Revision Cadence: Annual / Semi-Annual (January Cooperative Board schedule updates, May Rider NEM avoided-cost update, and Winter/Summer Schedule R WPCA survey checks)
// - Next Audit Due: 2027-01-10 (Check Sawnee EMC 2027 residential schedules H, TU, CPPR, PEV, Schedule R WPCA, and May 2027 Rider NEM update)
// - Last Verified: 2026-11-30
// - Modeling Notes: Base volumetric rates include mandatory Schedule R Wholesale Power Cost Adjustment (GridAdditional: false: +$0.0320/kWh Oct-Apr winter, +$0.03725/kWh May-Sep summer per Georgia PSC Residential Rate Survey); Schedule H-26 models Tier 1 (first 500 kWh, $0.0767/kWh base => $0.1087/kWh winter, $0.11395/kWh summer); Schedule TU-28 ($0.335/$0.0445/kWh base => $0.37225/$0.08175/kWh summer, $0.0765/kWh winter) and Schedule CPPR-14 ($0.286/$0.0425/kWh base => $0.32325/$0.07975/kWh summer, $0.0745/kWh winter) exclude July 4 from Jun-Aug weekday 14:00-20:00 On-Peak; Schedule PEV-11 ($0.280/$0.0445/kWh base => $0.3120/$0.0765/kWh winter, $0.31725/$0.08175/kWh summer) applies weekday On-Peak year-round without holiday exclusions for Level 2 (08:00-23:00, default) or Level 1 (08:00-20:00) chargers via rateClass; excludes fixed monthly customer charges ($28.85/mo H-26, $33.00/mo TU-28, $34.00/mo CPPR-14, $33.00/mo PEV-11) and dynamic CPPR critical peak events ($0.950/kWh); netMeteringScheme defaults to "instantaneous" for post-2024-01-01 solar ($0.0348/kWh in Jan-Apr 2026 under NEM-17, $0.0379/kWh eff. 2026-05-01 under NEM-18) and supports "net" for pre-2024-01-02 systems with 1:1 monthly retail (Base + WPCA) netting.

import (
	"fmt"
	"strings"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
)

const (
	// Schedule R Wholesale Power Cost Adjustment (WPCA), GridAdditional: false
	sawneeWinterWPCADollarsPerKWH = 0.0320  // October - April (+$0.0320/kWh)
	sawneeSummerWPCADollarsPerKWH = 0.03725 // May - September (+$0.03725/kWh)

	// Schedule H-26 (Residential Service, Tier 1 <= 500 kWh)
	sawneeHBaseDollarsPerKWH = 0.0767

	// Schedule TU-28 (Time of Use - Residential)
	sawneeTUOnPeakBaseDollarsPerKWH  = 0.335
	sawneeTUOffPeakBaseDollarsPerKWH = 0.0445

	// Schedule CPPR-14 (Critical Peak Pricing - Residential)
	sawneeCPPOnPeakBaseDollarsPerKWH  = 0.286
	sawneeCPPOffPeakBaseDollarsPerKWH = 0.0425

	// Schedule PEV-11 (Plug-In Electric Vehicle)
	sawneePEVOnPeakBaseDollarsPerKWH  = 0.280
	sawneePEVOffPeakBaseDollarsPerKWH = 0.0445

	// Net Metering Riders NEM-17 (through 2026-04-30) and NEM-18 (eff. 2026-05-01)
	sawneeNEM17ExportDollarsPerKWH = 0.0348
	sawneeNEM18ExportDollarsPerKWH = 0.0379
)

// getSawneeHolidays returns observed holidays for Sawnee.
// Schedule TU/CPPR excludes July 4th from On-Peak.
func getSawneeHolidays(year int) []string {
	return []string{fmt.Sprintf("%d-07-04", year)}
}

func sawneeSeasonalTOUPeriods(
	year int,
	scheduleLabel string,
	onPeakBaseDollarsPerKWH float64,
	offPeakBaseDollarsPerKWH float64,
	holidays []string,
) []touSimplifiedPeriod {
	peakHours := []types.UtilityHourPeriod{{HourStart: 14, HourEnd: 20}}
	winterOffPeakDollarsPerKWH := offPeakBaseDollarsPerKWH + sawneeWinterWPCADollarsPerKWH
	summerOffPeakDollarsPerKWH := offPeakBaseDollarsPerKWH + sawneeSummerWPCADollarsPerKWH
	summerOnPeakDollarsPerKWH := onPeakBaseDollarsPerKWH + sawneeSummerWPCADollarsPerKWH

	return []touSimplifiedPeriod{
		// Winter (January 1 - April 30) - Off-Peak all day with Winter WPCA
		{
			Year:               year,
			MonthStart:         time.January,
			MonthEnd:           time.April,
			OtherName:          "Off-Peak",
			OtherDollarsPerKWH: winterOffPeakDollarsPerKWH,
			OtherDescription:   "Sawnee Schedule " + scheduleLabel + " Winter Off-Peak",
		},
		// Summer Shoulder (May & September) - Off-Peak all day with Summer WPCA
		{
			Year:               year,
			Months:             []time.Month{time.May, time.September},
			OtherName:          "Off-Peak",
			OtherDollarsPerKWH: summerOffPeakDollarsPerKWH,
			OtherDescription:   "Sawnee Schedule " + scheduleLabel + " Summer Off-Peak",
		},
		// Summer Peak Months (June 1 - August 31) - Holiday (July 4th) Off-Peak all day
		{
			Year:               year,
			MonthStart:         time.June,
			MonthEnd:           time.August,
			SpecificDates:      holidays,
			OtherName:          "Off-Peak",
			OtherDollarsPerKWH: summerOffPeakDollarsPerKWH,
			OtherDescription:   "Sawnee Schedule " + scheduleLabel + " Summer Holiday Off-Peak",
		},
		// Summer Peak Months (June 1 - August 31) - Regular days
		{
			Year:             year,
			MonthStart:       time.June,
			MonthEnd:         time.August,
			SpecificDates:    holidays,
			SpecificDatesNot: true,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Name:          "On-Peak",
					Hours:         peakHours,
					Weekday:       true,
					DollarsPerKWH: summerOnPeakDollarsPerKWH,
					Description:   "Sawnee Schedule " + scheduleLabel + " Summer On-Peak",
				},
			},
			OtherName:          "Off-Peak",
			OtherDollarsPerKWH: summerOffPeakDollarsPerKWH,
			OtherDescription:   "Sawnee Schedule " + scheduleLabel + " Summer Off-Peak",
		},
		// Winter (October 1 - December 31) - Off-Peak all day with Winter WPCA
		{
			Year:               year,
			MonthStart:         time.October,
			MonthEnd:           time.December,
			OtherName:          "Off-Peak",
			OtherDollarsPerKWH: winterOffPeakDollarsPerKWH,
			OtherDescription:   "Sawnee Schedule " + scheduleLabel + " Winter Off-Peak",
		},
	}
}

// sawneePeriods generates pricing periods for Sawnee EMC.
func sawneePeriods(plan string, opts types.UtilityRateOptions, years []int) []types.UtilityFeesPeriod {
	var periods []types.UtilityFeesPeriod

	pevPeakEndHour := 23
	if strings.EqualFold(strings.TrimSpace(opts.RateClass), "level_1") {
		pevPeakEndHour = 20
	}

	for _, year := range years {
		holidays := getSawneeHolidays(year)

		switch plan {
		case "sawnee_h":
			// Schedule H-26 (Residential Service) Tier 1 + Schedule R WPCA
			// Leave OtherName empty so GetPeriods returns empty on flat-rate sawnee_h.
			winterDollarsPerKWH := sawneeHBaseDollarsPerKWH + sawneeWinterWPCADollarsPerKWH
			summerDollarsPerKWH := sawneeHBaseDollarsPerKWH + sawneeSummerWPCADollarsPerKWH
			simplified := []touSimplifiedPeriod{
				{
					Year:               year,
					MonthStart:         time.January,
					MonthEnd:           time.April,
					OtherDollarsPerKWH: winterDollarsPerKWH,
					OtherDescription:   "Sawnee Schedule H Winter Rate",
				},
				{
					Year:               year,
					MonthStart:         time.May,
					MonthEnd:           time.September,
					OtherDollarsPerKWH: summerDollarsPerKWH,
					OtherDescription:   "Sawnee Schedule H Summer Rate",
				},
				{
					Year:               year,
					MonthStart:         time.October,
					MonthEnd:           time.December,
					OtherDollarsPerKWH: winterDollarsPerKWH,
					OtherDescription:   "Sawnee Schedule H Winter Rate",
				},
			}
			periods = append(periods, buildPeriods(etLocation, simplified)...)

		case "sawnee_tu":
			// Schedule TU-28 (Time of Use - Residential) + Schedule R WPCA
			periods = append(periods, buildPeriods(etLocation, sawneeSeasonalTOUPeriods(
				year,
				"TU",
				sawneeTUOnPeakBaseDollarsPerKWH,
				sawneeTUOffPeakBaseDollarsPerKWH,
				holidays,
			))...)

		case "sawnee_cpp":
			// Schedule CPPR-14 (Critical Peak Pricing - Residential) + Schedule R WPCA
			periods = append(periods, buildPeriods(etLocation, sawneeSeasonalTOUPeriods(
				year,
				"CPPR",
				sawneeCPPOnPeakBaseDollarsPerKWH,
				sawneeCPPOffPeakBaseDollarsPerKWH,
				holidays,
			))...)

		case "sawnee_pev":
			// Schedule PEV-11 (Plug-In Electric Vehicle) + Schedule R WPCA
			// Weekday On-Peak applies year-round without holiday exclusions:
			// Level 2 charger (default): 8:00 AM - 11:00 PM; Level 1 charger: 8:00 AM - 8:00 PM.
			pevPeakHours := []types.UtilityHourPeriod{{HourStart: 8, HourEnd: pevPeakEndHour}}
			winterOnPeakDollarsPerKWH := sawneePEVOnPeakBaseDollarsPerKWH + sawneeWinterWPCADollarsPerKWH
			winterOffPeakDollarsPerKWH := sawneePEVOffPeakBaseDollarsPerKWH + sawneeWinterWPCADollarsPerKWH
			summerOnPeakDollarsPerKWH := sawneePEVOnPeakBaseDollarsPerKWH + sawneeSummerWPCADollarsPerKWH
			summerOffPeakDollarsPerKWH := sawneePEVOffPeakBaseDollarsPerKWH + sawneeSummerWPCADollarsPerKWH

			simplified := []touSimplifiedPeriod{
				{
					Year:       year,
					MonthStart: time.January,
					MonthEnd:   time.April,
					HoursAndDays: []touSimplifiedHoursAndDays{
						{
							Name:          "On-Peak",
							Hours:         pevPeakHours,
							Weekday:       true,
							DollarsPerKWH: winterOnPeakDollarsPerKWH,
							Description:   "Sawnee Schedule PEV Winter On-Peak",
						},
					},
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: winterOffPeakDollarsPerKWH,
					OtherDescription:   "Sawnee Schedule PEV Winter Off-Peak",
				},
				{
					Year:       year,
					MonthStart: time.May,
					MonthEnd:   time.September,
					HoursAndDays: []touSimplifiedHoursAndDays{
						{
							Name:          "On-Peak",
							Hours:         pevPeakHours,
							Weekday:       true,
							DollarsPerKWH: summerOnPeakDollarsPerKWH,
							Description:   "Sawnee Schedule PEV Summer On-Peak",
						},
					},
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: summerOffPeakDollarsPerKWH,
					OtherDescription:   "Sawnee Schedule PEV Summer Off-Peak",
				},
				{
					Year:       year,
					MonthStart: time.October,
					MonthEnd:   time.December,
					HoursAndDays: []touSimplifiedHoursAndDays{
						{
							Name:          "On-Peak",
							Hours:         pevPeakHours,
							Weekday:       true,
							DollarsPerKWH: winterOnPeakDollarsPerKWH,
							Description:   "Sawnee Schedule PEV Winter On-Peak",
						},
					},
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: winterOffPeakDollarsPerKWH,
					OtherDescription:   "Sawnee Schedule PEV Winter Off-Peak",
				},
			}
			periods = append(periods, buildPeriods(etLocation, simplified)...)
		}

		// Export Credits under Net Metering Riders NEM-17 and NEM-18.
		// Pre-2024-01-02 legacy monthly netting ("net") omits SeparateGenerationCredit
		// so surplus generation credits retail Base + WPCA 1:1.
		if !opts.IsFlatNetMetering() {
			switch {
			case year < 2026:
				periods = append(periods, types.UtilityFeesPeriod{
					TimePeriod: types.TimePeriod{
						Start:       time.Date(year, time.January, 1, 0, 0, 0, 0, etLocation),
						End:         time.Date(year+1, time.January, 1, 0, 0, 0, 0, etLocation),
						LocationPtr: etLocation,
					},
					DollarsPerKWH:            sawneeNEM17ExportDollarsPerKWH,
					SeparateGenerationCredit: true,
					Description:              "Sawnee NEM-17 Solar Export Credit",
				})
			case year == 2026:
				periods = append(periods,
					types.UtilityFeesPeriod{
						TimePeriod: types.TimePeriod{
							Start:       time.Date(2026, time.January, 1, 0, 0, 0, 0, etLocation),
							End:         time.Date(2026, time.May, 1, 0, 0, 0, 0, etLocation),
							LocationPtr: etLocation,
						},
						DollarsPerKWH:            sawneeNEM17ExportDollarsPerKWH,
						SeparateGenerationCredit: true,
						Description:              "Sawnee NEM-17 Solar Export Credit",
					},
					types.UtilityFeesPeriod{
						TimePeriod: types.TimePeriod{
							Start:       time.Date(2026, time.May, 1, 0, 0, 0, 0, etLocation),
							End:         time.Date(2027, time.January, 1, 0, 0, 0, 0, etLocation),
							LocationPtr: etLocation,
						},
						DollarsPerKWH:            sawneeNEM18ExportDollarsPerKWH,
						SeparateGenerationCredit: true,
						Description:              "Sawnee NEM-18 Solar Export Credit",
					},
				)
			default:
				periods = append(periods, types.UtilityFeesPeriod{
					TimePeriod: types.TimePeriod{
						Start:       time.Date(year, time.January, 1, 0, 0, 0, 0, etLocation),
						End:         time.Date(year+1, time.January, 1, 0, 0, 0, 0, etLocation),
						LocationPtr: etLocation,
					},
					DollarsPerKWH:            sawneeNEM18ExportDollarsPerKWH,
					SeparateGenerationCredit: true,
					Description:              "Sawnee NEM-18 Solar Export Credit",
				})
			}
		}
	}

	return periods
}

// sawneeUtilityInfo returns metadata and options for Sawnee EMC.
func sawneeUtilityInfo() types.UtilityProviderInfo {
	netMeteringOption := types.UtilityRateOption{
		Field:       "netMeteringScheme",
		Name:        "Net Metering / Export Scheme",
		Type:        types.UtilityOptionTypeSelect,
		Description: "Select Instantaneous Netting (Rider NEM-17/NEM-18 for solar interconnected after Jan 1, 2024) or legacy 1:1 Monthly Netting (systems interconnected on or before Jan 1, 2024).",
		Choices: []types.UtilityOptionChoice{
			{Value: "instantaneous", Name: "Instantaneous Netting (Post-Jan 1, 2024 - Rider NEM)"},
			{Value: "net", Name: "Monthly Netting 1:1 (On or Before Jan 1, 2024 - Legacy NEM)"},
		},
		Default: "instantaneous",
	}

	pevRateClassOption := types.UtilityRateOption{
		Field:       "rateClass",
		Name:        "EV Charger Level",
		Type:        types.UtilityOptionTypeSelect,
		Description: "Select your EV charger level under Schedule PEV-11 to set weekday On-Peak hours.",
		Choices: []types.UtilityOptionChoice{
			{Value: "level_2", Name: "Level 2 Charger (8:00 AM - 11:00 PM Weekday On-Peak)"},
			{Value: "level_1", Name: "Level 1 Charger (8:00 AM - 8:00 PM Weekday On-Peak)"},
		},
		Default: "level_2",
	}

	standardOptions := []types.UtilityRateOption{netMeteringOption}
	pevOptions := []types.UtilityRateOption{pevRateClassOption, netMeteringOption}
	years := []int{2026, 2027}

	return types.UtilityProviderInfo{
		ID:   "sawnee",
		Name: "Sawnee EMC",
		Rates: []types.UtilityRateInfo{
			{
				ID:      "sawnee_h",
				Name:    "Residential Service (Schedule H)",
				Options: standardOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return sawneePeriods("sawnee_h", opts, years), nil
				},
			},
			{
				ID:      "sawnee_tu",
				Name:    "Residential Time-of-Use (Schedule TU)",
				Options: standardOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return sawneePeriods("sawnee_tu", opts, years), nil
				},
			},
			{
				ID:      "sawnee_cpp",
				Name:    "Critical Peak Pricing (Schedule CPPR)",
				Options: standardOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return sawneePeriods("sawnee_cpp", opts, years), nil
				},
			},
			{
				ID:      "sawnee_pev",
				Name:    "Plug-In Electric Vehicle (Schedule PEV-11)",
				Options: pevOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return sawneePeriods("sawnee_pev", opts, years), nil
				},
			},
		},
	}
}
