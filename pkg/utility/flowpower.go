package utility

// Tariff Audit Metadata
// - Provider(s): flowpower (Flow Power)
// - Official Sources:
//   - https://flowpower.com.au/residential/pricing/victorian-energy-fact-sheets/
//   - https://flowpower.com.au/residential/battery-happy-hour/
//   - https://flowpower.com.au/residential/flow-power-4free/
//   - Victorian Energy Fact Sheets Happy Hour Plus (eff. 2026-11-04, exp. 2027-07-31): FLO812004MR & FLO812014MR (AusNet), FLO812006MR & FLO812016MR (CitiPower), FLO812008MR & FLO812018MR (Jemena), FLO812010MR & FLO812023MR (Powercor), FLO812012MR & FLO812025MR (United Energy)
//   - Victorian Energy Fact Sheets 4Free (eff. 2026-10-01, exp. 2027-07-31): FLO803657MR & FLO803659MR (AusNet), FLO803771MR & FLO803773MR (CitiPower), FLO803775MR & FLO803777MR (Jemena), FLO803779MR & FLO803781MR (Powercor), FLO803783MR & FLO803785MR (United Energy)
//   - Victorian Energy Fact Sheets Flow Home (eff. 2026-10-01, exp. 2027-07-31): FLO803807MR & FLO803809MR (AusNet), FLO803811MR & FLO803813MR (CitiPower), FLO803815MR & FLO803817MR (Jemena), FLO803819MR & FLO803821MR (Powercor), FLO803823MR & FLO803825MR (United Energy)
// - Effective Window: 2026-10-01 (4Free & Flow Home) and 2026-11-04 (Happy Hour Plus) through 2027-07-31 (modeled 2026-01-01 through 2028-12-31 until superseded)
// - Revision Cadence: Annual (Jul 1 ESC VDO Market Offer Cycle) & Periodic Market Offer Updates
// - Next Audit Due: 2027-07-01 (Check FY2027-28 ESC VDO and Flow Power Victoria market offer updates expiring 2027-07-31)
// - Last Verified: 2026-12-29
// - Modeling Notes: All rates are GST-inclusive in AUD $/kWh for Victoria (Australia/Melbourne); daily fixed supply charges ($/day), $150 6-month Flow Home sign-up bill credit, controlled-load variants, and the monthly wholesale-weighted Price Efficiency Adjustment (PEA) are excluded. Both Single Rate and Time-of-Use (TOU) underlying Victorian network tariff base rates are selectable via rateClass (Flow Power TOU VEFS lists the same flat base usage rate across 3pm-9pm and 9pm-3pm before monthly PEA). Tier 1 assumptions apply where daily/hourly kWh caps cannot be tracked across independent UtilityFeesPeriod evaluations: Happy Hour Plus models Tier 1 17:30-21:30 export at $0.3500/kWh (first 15 kWh/day; $0.1000/kWh excess omitted) and $0.0000/kWh all other times; 4Free models Tier 1 11:00-15:00 free import at $0.0000/kWh (up to 8 kWh/hr, 32 kWh/day cap) and Tier 1 17:30-21:30 export at $0.1700/kWh (first 15 kWh/day; $0.0200/kWh excess omitted) and $0.0000/kWh all other times; Flow Home models flat $0.0200/kWh export.

import (
	"fmt"
	"strings"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
)

const (
	flowpowerHappyHourPlusExportPeakDollarsPerKWH = 0.3500
	flowpower4FreeExportPeakDollarsPerKWH         = 0.1700
	flowpowerExportOffPeakDollarsPerKWH           = 0.0000
	flowpowerHomeExportFlatDollarsPerKWH          = 0.0200
)

type flowpowerRateConfig struct {
	ImportSingleRateDollarsPerKWH float64
	ImportTOUDollarsPerKWH        float64
}

// flowpowerVICRates maps plan ID -> Victorian distributor -> GST-inclusive AUD $/kWh base rates
// from official Flow Power Victorian Energy Fact Sheets (exp. 2027-07-31).
var flowpowerVICRates = map[string]map[string]flowpowerRateConfig{
	"flowpower_happy_hour_plus": {
		"ausnet": { // FLO812004MR (Single), FLO812014MR (TOU)
			ImportSingleRateDollarsPerKWH: 0.4336,
			ImportTOUDollarsPerKWH:        0.3954,
		},
		"citipower": { // FLO812006MR (Single), FLO812016MR (TOU)
			ImportSingleRateDollarsPerKWH: 0.3619,
			ImportTOUDollarsPerKWH:        0.3487,
		},
		"jemena": { // FLO812008MR (Single), FLO812018MR (TOU)
			ImportSingleRateDollarsPerKWH: 0.3922,
			ImportTOUDollarsPerKWH:        0.3639,
		},
		"powercor": { // FLO812010MR (Single), FLO812023MR (TOU)
			ImportSingleRateDollarsPerKWH: 0.3958,
			ImportTOUDollarsPerKWH:        0.3779,
		},
		"united_energy": { // FLO812012MR (Single), FLO812025MR (TOU)
			ImportSingleRateDollarsPerKWH: 0.3804,
			ImportTOUDollarsPerKWH:        0.3649,
		},
	},
	"flowpower_4free": {
		"ausnet": { // FLO803657MR (Single), FLO803659MR (TOU)
			ImportSingleRateDollarsPerKWH: 0.4336,
			ImportTOUDollarsPerKWH:        0.3954,
		},
		"citipower": { // FLO803771MR (Single), FLO803773MR (TOU)
			ImportSingleRateDollarsPerKWH: 0.3619,
			ImportTOUDollarsPerKWH:        0.3487,
		},
		"jemena": { // FLO803775MR (Single), FLO803777MR (TOU)
			ImportSingleRateDollarsPerKWH: 0.3922,
			ImportTOUDollarsPerKWH:        0.3639,
		},
		"powercor": { // FLO803779MR (Single), FLO803781MR (TOU)
			ImportSingleRateDollarsPerKWH: 0.3958,
			ImportTOUDollarsPerKWH:        0.3779,
		},
		"united_energy": { // FLO803783MR (Single), FLO803785MR (TOU)
			ImportSingleRateDollarsPerKWH: 0.3804,
			ImportTOUDollarsPerKWH:        0.3649,
		},
	},
	"flowpower_home": {
		"ausnet": { // FLO803807MR (Single), FLO803809MR (TOU)
			ImportSingleRateDollarsPerKWH: 0.3355,
			ImportTOUDollarsPerKWH:        0.2974,
		},
		"citipower": { // FLO803811MR (Single), FLO803813MR (TOU)
			ImportSingleRateDollarsPerKWH: 0.2674,
			ImportTOUDollarsPerKWH:        0.2542,
		},
		"jemena": { // FLO803815MR (Single), FLO803817MR (TOU)
			ImportSingleRateDollarsPerKWH: 0.2959,
			ImportTOUDollarsPerKWH:        0.2675,
		},
		"powercor": { // FLO803819MR (Single), FLO803821MR (TOU)
			ImportSingleRateDollarsPerKWH: 0.2979,
			ImportTOUDollarsPerKWH:        0.2800,
		},
		"united_energy": { // FLO803823MR (Single), FLO803825MR (TOU)
			ImportSingleRateDollarsPerKWH: 0.2846,
			ImportTOUDollarsPerKWH:        0.2691,
		},
	},
}

func appendFlowPowerHappyHourExportPeriods(periods []types.UtilityFeesPeriod, start, end time.Time, peakExportDollarsPerKWH float64, planLabel string) []types.UtilityFeesPeriod {
	// Evening Happy Hour export window (5:30 PM to 9:30 PM local time, everyday; Tier 1 first 15 kWh/day)
	periods = append(periods, types.UtilityFeesPeriod{
		TimePeriod: types.TimePeriod{
			Start:       start,
			End:         end,
			LocationPtr: melLocation,
			Hours:       []types.UtilityHourPeriod{{HourStart: 17, MinuteStart: 30, HourEnd: 21, MinuteEnd: 30}},
		},
		DollarsPerKWH:            peakExportDollarsPerKWH,
		SeparateGenerationCredit: true,
		Description:              fmt.Sprintf("Flow Power %s Evening Export Window (5:30 PM - 9:30 PM)", planLabel),
	})

	// All other times export ($0.00/kWh)
	periods = append(periods, types.UtilityFeesPeriod{
		TimePeriod: types.TimePeriod{
			Start:       start,
			End:         end,
			LocationPtr: melLocation,
			Hours: []types.UtilityHourPeriod{
				{HourStart: 0, HourEnd: 17, MinuteEnd: 30},
				{HourStart: 21, MinuteStart: 30, HourEnd: 24},
			},
		},
		DollarsPerKWH:            flowpowerExportOffPeakDollarsPerKWH,
		SeparateGenerationCredit: true,
		Description:              fmt.Sprintf("Flow Power %s Off-Peak Export (All Other Times)", planLabel),
	})

	return periods
}

func flowpowerPeriods(plan string, opts types.UtilityRateOptions, years []int) ([]types.UtilityFeesPeriod, error) {
	loc := strings.ToLower(strings.TrimSpace(opts.Location))
	if loc == "" {
		loc = "citipower"
	}

	rateClass := strings.ToLower(strings.TrimSpace(opts.RateClass))
	if rateClass == "" {
		rateClass = "single_rate"
	}

	distMap, ok := flowpowerVICRates[plan]
	if !ok {
		return nil, fmt.Errorf("unsupported Flow Power plan: %s", plan)
	}

	cfg, ok := distMap[loc]
	if !ok {
		return nil, fmt.Errorf("location %s is not supported for Flow Power plan %s", loc, plan)
	}

	var importDollarsPerKWH float64
	switch rateClass {
	case "single_rate":
		importDollarsPerKWH = cfg.ImportSingleRateDollarsPerKWH
	case "tou":
		importDollarsPerKWH = cfg.ImportTOUDollarsPerKWH
	default:
		return nil, fmt.Errorf("unsupported Flow Power rate class: %s", rateClass)
	}

	var periods []types.UtilityFeesPeriod
	for _, year := range years {
		yearStart := time.Date(year, time.January, 1, 0, 0, 0, 0, melLocation)
		yearEnd := time.Date(year+1, time.January, 1, 0, 0, 0, 0, melLocation)

		switch plan {
		case "flowpower_happy_hour_plus":
			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Name:        "Standard",
					Start:       yearStart,
					End:         yearEnd,
					LocationPtr: melLocation,
				},
				DollarsPerKWH: importDollarsPerKWH,
				Description:   "Flow Power Happy Hour Plus Base Usage Rate",
			})
			periods = appendFlowPowerHappyHourExportPeriods(
				periods,
				yearStart,
				yearEnd,
				flowpowerHappyHourPlusExportPeakDollarsPerKWH,
				"Happy Hour Plus",
			)

		case "flowpower_4free":
			// 4Free window (11:00 AM - 3:00 PM everyday, Tier 1 up to 8 kWh/hr, 32 kWh/day)
			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Name:        "Super Off-Peak",
					Start:       yearStart,
					End:         yearEnd,
					LocationPtr: melLocation,
					Hours:       []types.UtilityHourPeriod{{HourStart: 11, HourEnd: 15}},
				},
				DollarsPerKWH: 0.0000,
				Description:   "Flow Power 4Free Everyday Free Window (11:00 AM - 3:00 PM)",
			})

			// All other times (3:00 PM - 11:00 AM everyday)
			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Name:        "Standard",
					Start:       yearStart,
					End:         yearEnd,
					LocationPtr: melLocation,
					Hours:       []types.UtilityHourPeriod{{HourStart: 0, HourEnd: 11}, {HourStart: 15, HourEnd: 24}},
				},
				DollarsPerKWH: importDollarsPerKWH,
				Description:   "Flow Power 4Free Standard Usage Rate",
			})

			periods = appendFlowPowerHappyHourExportPeriods(
				periods,
				yearStart,
				yearEnd,
				flowpower4FreeExportPeakDollarsPerKWH,
				"4Free",
			)

		case "flowpower_home":
			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Name:        "Standard",
					Start:       yearStart,
					End:         yearEnd,
					LocationPtr: melLocation,
				},
				DollarsPerKWH: importDollarsPerKWH,
				Description:   "Flow Power Flow Home Base Usage Rate",
			})

			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Start:       yearStart,
					End:         yearEnd,
					LocationPtr: melLocation,
				},
				DollarsPerKWH:            flowpowerHomeExportFlatDollarsPerKWH,
				SeparateGenerationCredit: true,
				Description:              "Flow Power Flow Home Flat Solar Export Tariff",
			})
		}
	}

	return periods, nil
}

// flowpowerUtilityInfo returns metadata for Flow Power (Victoria).
func flowpowerUtilityInfo() types.UtilityProviderInfo {
	vicOptions := []types.UtilityRateOption{
		{
			Field:       "location",
			Name:        "Location",
			Type:        types.UtilityOptionTypeSelect,
			Description: "Select your Victorian distribution network.",
			Choices: []types.UtilityOptionChoice{
				{Value: "citipower", Name: "Melbourne CBD & Inner Suburbs (CitiPower)"},
				{Value: "united_energy", Name: "Melbourne Southern Suburbs & Mornington (United Energy)"},
				{Value: "powercor", Name: "Melbourne West, Geelong & Western VIC (Powercor)"},
				{Value: "ausnet", Name: "Victoria East & North (AusNet)"},
				{Value: "jemena", Name: "Melbourne Northern & Western Suburbs (Jemena)"},
			},
			Default: "citipower",
		},
		{
			Field:       "rateClass",
			Name:        "Network Tariff Type",
			Type:        types.UtilityOptionTypeSelect,
			Description: "Select your underlying Victorian network tariff structure (Single Rate or Time of Use).",
			Choices: []types.UtilityOptionChoice{
				{Value: "single_rate", Name: "Single Rate"},
				{Value: "tou", Name: "Time of Use (TOU)"},
			},
			Default: "single_rate",
		},
	}

	years := []int{2026, 2027, 2028}

	return types.UtilityProviderInfo{
		ID:   "flowpower",
		Name: "Flow Power",
		Rates: []types.UtilityRateInfo{
			{
				ID:      "flowpower_happy_hour_plus",
				Name:    "Happy Hour Plus (VIC)",
				Options: vicOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return flowpowerPeriods("flowpower_happy_hour_plus", opts, years)
				},
			},
			{
				ID:      "flowpower_4free",
				Name:    "4Free (VIC)",
				Options: vicOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return flowpowerPeriods("flowpower_4free", opts, years)
				},
			},
			{
				ID:      "flowpower_home",
				Name:    "Flow Home (VIC)",
				Options: vicOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return flowpowerPeriods("flowpower_home", opts, years)
				},
			},
		},
	}
}
