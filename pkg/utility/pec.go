package utility

// Tariff Audit Metadata
// - Provider(s): pec (Pedernales Electric Cooperative (PEC))
// - Official Sources:
//   - https://mypec.com/wp-content/uploads/tariff/Tariff_and_Business_Rules.pdf
//   - https://mypec.com/residential-rates/
//   - https://mypec.com/residential-rates/time-of-use-rate/
//   - https://mypec.com/residential-rates/dg-interconnection-rates/
//   - https://mypec.com/residential-rates-rate-decrease-2027/
//   - PEC Tariff and Business Rules for Electric Service (eff. Oct 1, 2026), Sections 500.1.4, 500.1.7, 500.1.8.1, 500.1.12, 500.1.13, 500.2.1, 500.2.5, 500.2.7, 500.2.8; and 2027 Rate Decrease effective March 1, 2027
// - Effective Window: 2026-10-01 through 2027-02-28 (Oct 1, 2026 tariff, modeled from 2026-01-01) and 2027-03-01 through until superseded (modeled through 2028-12-31)
// - Revision Cadence: Semi-Annual (Jun 1 & Oct 1 TCOS Pass-Through Charge reviews) & Periodic Board Rate Adjustments (Mar 1, 2027 rate redesign)
// - Next Audit Due: 2027-06-01 (Check PEC June 1 TCOS Pass-Through Charge update and updated March 1, 2027 Tariff and Business Rules PDF)
// - Last Verified: 2026-12-29
// - Modeling Notes:
//   - Volumetric-only modeling; excludes fixed monthly Service Availability Charge ($32.50/mo), eBilling (-$1.00/mo), and eDraft (-$1.50/mo) credits, municipal franchise fees, and sales tax.
//   - Optional Renewable Energy Rider ($0.000430/kWh) is excluded as optional and immaterial (<0.5%, <$0.0025/kWh).
//   - All PEC TOU windows apply every day (no weekend or holiday exemptions) in America/Chicago (Central Time).
//   - Pre-March 1, 2027: Delivery ($0.022546/kWh) + TCOS ($0.020688/kWh) = $0.043234/kWh apply to Delivered Energy only (non-creditable). Interconnect TOU (Sec. 500.2.8) credits Received Energy at the matching TOU Base Power Credit; Interconnect Flat (Sec. 500.2.7) credits Received Energy at the Sustainable Power Credit ($0.071921/kWh).
//   - Effective March 1, 2027: Delivery Charge is renamed Distribution Charge ($0.015117/kWh for Residential DG / Interconnect, $0.023649/kWh for non-DG Residential); TCOS ($0.020688/kWh) carried forward until next scheduled review. PEC discontinues the Sustainable Power Credit and flat DG option, automatically moving all Residential DG members to the new March 1, 2027 TOU schedule for both Base Power Charge and Base Power Credit.
//   - Non-DG Residential schedules (pec_residential, pec_residential_tou) model $0.00/kWh export credit (SeparateGenerationCredit: true) because surplus energy credits require a DG Interconnection Agreement.

import (
	"time"

	"github.com/raterudder/raterudder/pkg/types"
)

const (
	// Common TCOS Pass-Through Charge (Section 500.1.8.1, eff. Oct 1, 2026)
	pecTCOSDollarsPerKWH = 0.020688

	// Pre-March 1, 2027 Residential Delivery & Base Power Charges (Tariff eff. Oct 1, 2026)
	pecPreMar2027DeliveryDollarsPerKWH                     = 0.022546
	pecPreMar2027NonCreditableDollarsPerKWH                = pecPreMar2027DeliveryDollarsPerKWH + pecTCOSDollarsPerKWH
	pecPreMar2027FlatBasePowerDollarsPerKWH                = 0.065900
	pecPreMar2027SustainablePowerCreditDollarsPerKWH       = 0.071921
	pecPreMar2027TOUOffPeakBasePowerDollarsPerKWH          = 0.043481
	pecPreMar2027TOUSummerMidPeakBasePowerDollarsPerKWH    = 0.093169
	pecPreMar2027TOUSummerPeakBasePowerDollarsPerKWH       = 0.161843
	pecPreMar2027TOUNonSummerMidPeakBasePowerDollarsPerKWH = 0.086442

	// Effective March 1, 2027 Residential Distribution & Base Power Charges
	pecMar2027ResDistributionDollarsPerKWH    = 0.023649
	pecMar2027ResNonCreditableDollarsPerKWH   = pecMar2027ResDistributionDollarsPerKWH + pecTCOSDollarsPerKWH
	pecMar2027DGDistributionDollarsPerKWH     = 0.015117
	pecMar2027DGNonCreditableDollarsPerKWH    = pecMar2027DGDistributionDollarsPerKWH + pecTCOSDollarsPerKWH
	pecMar2027FlatBasePowerDollarsPerKWH      = 0.057900
	pecMar2027TOUSummerOffPeakDollarsPerKWH   = 0.042888
	pecMar2027TOUSummerMidPeakDollarsPerKWH   = 0.075837
	pecMar2027TOUSummerPeakDollarsPerKWH      = 0.099774
	pecMar2027TOUShoulderOffPeakDollarsPerKWH = 0.029139
	pecMar2027TOUShoulderMidPeakDollarsPerKWH = 0.040533
	pecMar2027TOUShoulderPeakDollarsPerKWH    = 0.079678
	pecMar2027TOUWinterOffPeakDollarsPerKWH   = 0.031686
	pecMar2027TOUWinterMidPeakDollarsPerKWH   = 0.064441
	pecMar2027TOUWinterPeakDollarsPerKWH      = 0.089028
)

func pecPreMar2027TOUPeriods(year int, months []time.Month, season string, isInterconnect bool) touSimplifiedPeriod {
	credit := func(basePower float64) float64 {
		if !isInterconnect {
			return 0
		}
		return basePower
	}

	switch season {
	case "summer":
		return touSimplifiedPeriod{
			Year:   year,
			Months: months,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Name: "Peak",
					Hours: []types.UtilityHourPeriod{
						{HourStart: 16, HourEnd: 20},
					},
					DollarsPerKWH:                 pecPreMar2027NonCreditableDollarsPerKWH + pecPreMar2027TOUSummerPeakBasePowerDollarsPerKWH,
					GenerationCreditDollarsPerKWH: credit(pecPreMar2027TOUSummerPeakBasePowerDollarsPerKWH),
					Description:                   "PEC Summer Peak (Pre-Mar 2027)",
				},
				{
					Name: "Mid-Peak",
					Hours: []types.UtilityHourPeriod{
						{HourStart: 14, HourEnd: 16},
						{HourStart: 20, HourEnd: 21},
					},
					DollarsPerKWH:                 pecPreMar2027NonCreditableDollarsPerKWH + pecPreMar2027TOUSummerMidPeakBasePowerDollarsPerKWH,
					GenerationCreditDollarsPerKWH: credit(pecPreMar2027TOUSummerMidPeakBasePowerDollarsPerKWH),
					Description:                   "PEC Summer Mid-Peak (Pre-Mar 2027)",
				},
			},
			OtherName:                          "Off-Peak",
			OtherDollarsPerKWH:                 pecPreMar2027NonCreditableDollarsPerKWH + pecPreMar2027TOUOffPeakBasePowerDollarsPerKWH,
			OtherGenerationCreditDollarsPerKWH: credit(pecPreMar2027TOUOffPeakBasePowerDollarsPerKWH),
			OtherDescription:                   "PEC Summer Off-Peak (Pre-Mar 2027)",
			SeparateGenerationCredit:           true,
		}
	case "shoulder":
		return touSimplifiedPeriod{
			Year:   year,
			Months: months,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Name: "Mid-Peak",
					Hours: []types.UtilityHourPeriod{
						{HourStart: 17, HourEnd: 21},
					},
					DollarsPerKWH:                 pecPreMar2027NonCreditableDollarsPerKWH + pecPreMar2027TOUNonSummerMidPeakBasePowerDollarsPerKWH,
					GenerationCreditDollarsPerKWH: credit(pecPreMar2027TOUNonSummerMidPeakBasePowerDollarsPerKWH),
					Description:                   "PEC Shoulder Mid-Peak (Pre-Mar 2027)",
				},
			},
			OtherName:                          "Off-Peak",
			OtherDollarsPerKWH:                 pecPreMar2027NonCreditableDollarsPerKWH + pecPreMar2027TOUOffPeakBasePowerDollarsPerKWH,
			OtherGenerationCreditDollarsPerKWH: credit(pecPreMar2027TOUOffPeakBasePowerDollarsPerKWH),
			OtherDescription:                   "PEC Shoulder Off-Peak (Pre-Mar 2027)",
			SeparateGenerationCredit:           true,
		}
	default: // winter
		return touSimplifiedPeriod{
			Year:   year,
			Months: months,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Name: "Mid-Peak",
					Hours: []types.UtilityHourPeriod{
						{HourStart: 5, HourEnd: 9},
						{HourStart: 17, HourEnd: 21},
					},
					DollarsPerKWH:                 pecPreMar2027NonCreditableDollarsPerKWH + pecPreMar2027TOUNonSummerMidPeakBasePowerDollarsPerKWH,
					GenerationCreditDollarsPerKWH: credit(pecPreMar2027TOUNonSummerMidPeakBasePowerDollarsPerKWH),
					Description:                   "PEC Winter Mid-Peak (Pre-Mar 2027)",
				},
			},
			OtherName:                          "Off-Peak",
			OtherDollarsPerKWH:                 pecPreMar2027NonCreditableDollarsPerKWH + pecPreMar2027TOUOffPeakBasePowerDollarsPerKWH,
			OtherGenerationCreditDollarsPerKWH: credit(pecPreMar2027TOUOffPeakBasePowerDollarsPerKWH),
			OtherDescription:                   "PEC Winter Off-Peak (Pre-Mar 2027)",
			SeparateGenerationCredit:           true,
		}
	}
}

func pecMar2027TOUPeriods(year int, months []time.Month, season string, isInterconnect bool) touSimplifiedPeriod {
	nonCreditable := pecMar2027ResNonCreditableDollarsPerKWH
	if isInterconnect {
		nonCreditable = pecMar2027DGNonCreditableDollarsPerKWH
	}
	credit := func(basePower float64) float64 {
		if !isInterconnect {
			return 0
		}
		return basePower
	}

	switch season {
	case "summer":
		return touSimplifiedPeriod{
			Year:   year,
			Months: months,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Name: "Peak",
					Hours: []types.UtilityHourPeriod{
						{HourStart: 18, HourEnd: 22},
					},
					DollarsPerKWH:                 nonCreditable + pecMar2027TOUSummerPeakDollarsPerKWH,
					GenerationCreditDollarsPerKWH: credit(pecMar2027TOUSummerPeakDollarsPerKWH),
					Description:                   "PEC Summer Peak (Eff. Mar 2027)",
				},
				{
					Name: "Mid-Peak",
					Hours: []types.UtilityHourPeriod{
						{HourStart: 14, HourEnd: 18},
						{HourStart: 22, HourEnd: 23},
					},
					DollarsPerKWH:                 nonCreditable + pecMar2027TOUSummerMidPeakDollarsPerKWH,
					GenerationCreditDollarsPerKWH: credit(pecMar2027TOUSummerMidPeakDollarsPerKWH),
					Description:                   "PEC Summer Mid-Peak (Eff. Mar 2027)",
				},
			},
			OtherName:                          "Off-Peak",
			OtherDollarsPerKWH:                 nonCreditable + pecMar2027TOUSummerOffPeakDollarsPerKWH,
			OtherGenerationCreditDollarsPerKWH: credit(pecMar2027TOUSummerOffPeakDollarsPerKWH),
			OtherDescription:                   "PEC Summer Off-Peak (Eff. Mar 2027)",
			SeparateGenerationCredit:           true,
		}
	case "shoulder":
		return touSimplifiedPeriod{
			Year:   year,
			Months: months,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Name: "Peak",
					Hours: []types.UtilityHourPeriod{
						{HourStart: 17, HourEnd: 22},
					},
					DollarsPerKWH:                 nonCreditable + pecMar2027TOUShoulderPeakDollarsPerKWH,
					GenerationCreditDollarsPerKWH: credit(pecMar2027TOUShoulderPeakDollarsPerKWH),
					Description:                   "PEC Shoulder Peak (Eff. Mar 2027)",
				},
				{
					Name: "Off-Peak",
					Hours: []types.UtilityHourPeriod{
						{HourStart: 8, HourEnd: 15},
					},
					DollarsPerKWH:                 nonCreditable + pecMar2027TOUShoulderOffPeakDollarsPerKWH,
					GenerationCreditDollarsPerKWH: credit(pecMar2027TOUShoulderOffPeakDollarsPerKWH),
					Description:                   "PEC Shoulder Off-Peak (Eff. Mar 2027)",
				},
			},
			OtherName:                          "Mid-Peak",
			OtherDollarsPerKWH:                 nonCreditable + pecMar2027TOUShoulderMidPeakDollarsPerKWH,
			OtherGenerationCreditDollarsPerKWH: credit(pecMar2027TOUShoulderMidPeakDollarsPerKWH),
			OtherDescription:                   "PEC Shoulder Mid-Peak (Eff. Mar 2027)",
			SeparateGenerationCredit:           true,
		}
	default: // winter
		return touSimplifiedPeriod{
			Year:   year,
			Months: months,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Name: "Peak",
					Hours: []types.UtilityHourPeriod{
						{HourStart: 5, HourEnd: 8},
						{HourStart: 17, HourEnd: 21},
					},
					DollarsPerKWH:                 nonCreditable + pecMar2027TOUWinterPeakDollarsPerKWH,
					GenerationCreditDollarsPerKWH: credit(pecMar2027TOUWinterPeakDollarsPerKWH),
					Description:                   "PEC Winter Peak (Eff. Mar 2027)",
				},
				{
					Name: "Off-Peak",
					Hours: []types.UtilityHourPeriod{
						{HourStart: 10, HourEnd: 17},
					},
					DollarsPerKWH:                 nonCreditable + pecMar2027TOUWinterOffPeakDollarsPerKWH,
					GenerationCreditDollarsPerKWH: credit(pecMar2027TOUWinterOffPeakDollarsPerKWH),
					Description:                   "PEC Winter Off-Peak (Eff. Mar 2027)",
				},
			},
			OtherName:                          "Mid-Peak",
			OtherDollarsPerKWH:                 nonCreditable + pecMar2027TOUWinterMidPeakDollarsPerKWH,
			OtherGenerationCreditDollarsPerKWH: credit(pecMar2027TOUWinterMidPeakDollarsPerKWH),
			OtherDescription:                   "PEC Winter Mid-Peak (Eff. Mar 2027)",
			SeparateGenerationCredit:           true,
		}
	}
}

func pecPeriods(plan string, years []int) []types.UtilityFeesPeriod {
	summerMonths := []time.Month{time.June, time.July, time.August, time.September}
	shoulderMonths := []time.Month{time.March, time.April, time.May, time.October, time.November}
	winterMonths := []time.Month{time.January, time.February, time.December}
	janFebMonths := []time.Month{time.January, time.February}
	decMonth := []time.Month{time.December}

	var simplified []touSimplifiedPeriod

	switch plan {
	case "pec_interconnect_tou", "pec_residential_tou":
		isInterconnect := plan == "pec_interconnect_tou"
		for _, year := range years {
			switch {
			case year < 2027:
				simplified = append(simplified,
					pecPreMar2027TOUPeriods(year, summerMonths, "summer", isInterconnect),
					pecPreMar2027TOUPeriods(year, shoulderMonths, "shoulder", isInterconnect),
					pecPreMar2027TOUPeriods(year, winterMonths, "winter", isInterconnect),
				)
			case year == 2027:
				// Jan-Feb 2027 remain on the pre-March 1, 2027 schedule;
				// Mar-Dec 2027 transition to the March 1, 2027 schedule.
				simplified = append(simplified,
					pecPreMar2027TOUPeriods(year, janFebMonths, "winter", isInterconnect),
					pecMar2027TOUPeriods(year, shoulderMonths, "shoulder", isInterconnect),
					pecMar2027TOUPeriods(year, summerMonths, "summer", isInterconnect),
					pecMar2027TOUPeriods(year, decMonth, "winter", isInterconnect),
				)
			default:
				simplified = append(simplified,
					pecMar2027TOUPeriods(year, summerMonths, "summer", isInterconnect),
					pecMar2027TOUPeriods(year, shoulderMonths, "shoulder", isInterconnect),
					pecMar2027TOUPeriods(year, winterMonths, "winter", isInterconnect),
				)
			}
		}

	case "pec_interconnect":
		// Pre-March 1, 2027: Flat Base Power Charge + Sustainable Power Credit.
		// Effective March 1, 2027: PEC discontinues Sustainable Power Credit and
		// automatically moves all Residential DG members to Interconnect TOU.
		for _, year := range years {
			switch {
			case year < 2027:
				simplified = append(simplified, touSimplifiedPeriod{
					Year:                               year,
					MonthStart:                         time.January,
					MonthEnd:                           time.December,
					OtherName:                          "Flat",
					OtherDollarsPerKWH:                 pecPreMar2027NonCreditableDollarsPerKWH + pecPreMar2027FlatBasePowerDollarsPerKWH,
					OtherGenerationCreditDollarsPerKWH: pecPreMar2027SustainablePowerCreditDollarsPerKWH,
					OtherDescription:                   "PEC Residential Interconnect Flat Rate (Pre-Mar 2027)",
					SeparateGenerationCredit:           true,
				})
			case year == 2027:
				simplified = append(simplified,
					touSimplifiedPeriod{
						Year:                               year,
						Months:                             janFebMonths,
						OtherName:                          "Flat",
						OtherDollarsPerKWH:                 pecPreMar2027NonCreditableDollarsPerKWH + pecPreMar2027FlatBasePowerDollarsPerKWH,
						OtherGenerationCreditDollarsPerKWH: pecPreMar2027SustainablePowerCreditDollarsPerKWH,
						OtherDescription:                   "PEC Residential Interconnect Flat Rate (Pre-Mar 2027)",
						SeparateGenerationCredit:           true,
					},
					pecMar2027TOUPeriods(year, shoulderMonths, "shoulder", true),
					pecMar2027TOUPeriods(year, summerMonths, "summer", true),
					pecMar2027TOUPeriods(year, decMonth, "winter", true),
				)
			default:
				simplified = append(simplified,
					pecMar2027TOUPeriods(year, summerMonths, "summer", true),
					pecMar2027TOUPeriods(year, shoulderMonths, "shoulder", true),
					pecMar2027TOUPeriods(year, winterMonths, "winter", true),
				)
			}
		}

	default: // pec_residential
		for _, year := range years {
			switch {
			case year < 2027:
				simplified = append(simplified, touSimplifiedPeriod{
					Year:                     year,
					MonthStart:               time.January,
					MonthEnd:                 time.December,
					OtherName:                "Flat",
					OtherDollarsPerKWH:       pecPreMar2027NonCreditableDollarsPerKWH + pecPreMar2027FlatBasePowerDollarsPerKWH,
					OtherDescription:         "PEC Residential Flat Rate (Pre-Mar 2027)",
					SeparateGenerationCredit: true,
				})
			case year == 2027:
				simplified = append(simplified,
					touSimplifiedPeriod{
						Year:                     year,
						Months:                   janFebMonths,
						OtherName:                "Flat",
						OtherDollarsPerKWH:       pecPreMar2027NonCreditableDollarsPerKWH + pecPreMar2027FlatBasePowerDollarsPerKWH,
						OtherDescription:         "PEC Residential Flat Rate (Pre-Mar 2027)",
						SeparateGenerationCredit: true,
					},
					touSimplifiedPeriod{
						Year:                     year,
						MonthStart:               time.March,
						MonthEnd:                 time.December,
						OtherName:                "Flat",
						OtherDollarsPerKWH:       pecMar2027ResNonCreditableDollarsPerKWH + pecMar2027FlatBasePowerDollarsPerKWH,
						OtherDescription:         "PEC Residential Flat Rate (Eff. Mar 2027)",
						SeparateGenerationCredit: true,
					},
				)
			default:
				simplified = append(simplified, touSimplifiedPeriod{
					Year:                     year,
					MonthStart:               time.January,
					MonthEnd:                 time.December,
					OtherName:                "Flat",
					OtherDollarsPerKWH:       pecMar2027ResNonCreditableDollarsPerKWH + pecMar2027FlatBasePowerDollarsPerKWH,
					OtherDescription:         "PEC Residential Flat Rate (Eff. Mar 2027)",
					SeparateGenerationCredit: true,
				})
			}
		}
	}

	return buildPeriods(ctLocation, simplified)
}

func pecUtilityInfo() types.UtilityProviderInfo {
	years := []int{2026, 2027, 2028}
	return types.UtilityProviderInfo{
		ID:   "pec",
		Name: "Pedernales Electric Cooperative (PEC)",
		Rates: []types.UtilityRateInfo{
			{
				ID:   "pec_interconnect_tou",
				Name: "Interconnect Time-of-Use (DG)",
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return pecPeriods("pec_interconnect_tou", years), nil
				},
			},
			{
				ID:   "pec_interconnect",
				Name: "Interconnect Rate (DG)",
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return pecPeriods("pec_interconnect", years), nil
				},
			},
			{
				ID:   "pec_residential_tou",
				Name: "Residential Time-of-Use",
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return pecPeriods("pec_residential_tou", years), nil
				},
			},
			{
				ID:   "pec_residential",
				Name: "Residential Flat Rate",
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return pecPeriods("pec_residential", years), nil
				},
			},
		},
	}
}
