package utility

// Tariff Audit Metadata
// - Provider(s): national_grid_ma (National Grid (Massachusetts))
// - Official Sources:
//   - https://www.nationalgrid.com/us/ma/electric/home/billing-payments/bills-meters-and-rates/service-rates (National Grid MA Residential Service Rates Hub)
//   - https://www.nationalgrid.com/document/601636/download (M.D.P.U. No. 1641 MECO Residential Regular R-1 and Heat Pump tariff, eff. 2026-11-01)
//   - https://www.nationalgrid.com/document/601626/download (M.D.P.U. No. 709 Nantucket Electric Residential Regular R-1 and Heat Pump tariff, eff. 2026-11-01)
//   - https://www.nationalgrid.com/document/601611/download (M.D.P.U. No. 1-26-J MECO Summary of Electric Delivery Service Rates, eff. 2026-11-01)
//   - https://www.nationalgrid.com/document/601621/download (M.D.P.U. No. 1-26-K Nantucket Summary of Electric Delivery Service Rates, eff. 2026-11-01)
//   - https://www.nationalgrid.com/document/601706/download (Residential Basic Service Fixed and Monthly Variable Supply Rates through 2027-07-31)
//   - https://www.nationalgrid.com/document/601606/download (M.D.P.U. No. 1-26-J Sheet 5 Summary of Basic Service Rates, eff. 2026-11-01)
//   - https://www.nationalgrid.com/document/591381/download (M.D.P.U. No. 1625 Net Metering Provision, eff. 2026-03-01)
// - Effective Window: 2026-01-01 through 2027-12-31
// - Revision Cadence: Semi-Annual (Feb 1 & Aug 1 Basic Service, Mar 1 & Nov 1 Delivery) & Monthly (Variable Supply)
// - Next Audit Due: 2027-03-01 (Check Mar 1, 2027 delivery filings and Aug 1, 2027 Basic Service solicitation)
// - Last Verified: 2026-12-09
// - Modeling Notes: Models volumetric delivery rates eff. Nov 1, 2026 for Massachusetts Electric Company (mass_electric) and Nantucket Electric Company (nantucket, +$0.00349/kWh Cable Facilities Surcharge), excluding the fixed $10.00/month customer charge. Rate R-1 Heat Pump applies the discounted winter delivery rate Nov 1-Apr 30 and standard R-1 delivery May 1-Oct 31. Basic Service Fixed and Monthly Variable supply rates are modeled through Jul 31, 2027 with the $0.16077/kWh Fixed rate carried forward Aug-Dec 2027. M.D.P.U. No. 1625 net metering emits $0.06470/kWh non-creditable delivery charges (Net Energy Efficiency $0.02713 + Renewables $0.00050 + NMRS $0.02451 + SMART $0.00935 + EV Program $0.00315 + ESMP $0.00006) via GridAdditional and credits 100% (standard, <=25 kW AC) or 60% (market_60, >25 kW AC) of the remaining creditable base.

import (
	"math"
	"strings"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
)

const (
	// Volumetric delivery charges effective November 1, 2026 (excluding $10.00/month customer charge).
	nationalGridMAMECOStandardDeliveryDollarsPerKWH       = 0.24405
	nationalGridMAMECOHeatPumpWinterDeliveryDollarsPerKWH = 0.15117
	nationalGridMANantucketCableSurchargeDollarsPerKWH    = 0.00349

	// M.D.P.U. No. 1625 non-creditable delivery charges ($0.06470/kWh total):
	// Net Energy Efficiency ($0.02713) + Renewables ($0.00050) + NMRS ($0.02451) +
	// SMART ($0.00935) + EV Program ($0.00315) + ESMP ($0.00006).
	nationalGridMANonCreditableDeliveryDollarsPerKWH = 0.06470

	// Basic Service Fixed supply rates ($/kWh) for both MECO and Nantucket territories.
	nationalGridMAFixedSupplyJan2026DollarsPerKWH        = 0.15484
	nationalGridMAFixedSupplyFebJul2026DollarsPerKWH     = 0.15372
	nationalGridMAFixedSupplyAug2026Jan2027DollarsPerKWH = 0.17185
	nationalGridMAFixedSupplyFeb2027PlusDollarsPerKWH    = 0.16077

	// Market Net Metering credit multiplier (>25 kW AC systems under M.D.P.U. No. 1625).
	nationalGridMAMarketNetMeteringCreditFraction = 0.60
)

var (
	// National Grid MA 2026 Monthly Variable Basic Service supply rates ($/kWh).
	nationalGridMA2026MonthlySupplyDollarsPerKWH = [13]float64{
		time.January:   0.18496,
		time.February:  0.17391,
		time.March:     0.15113,
		time.April:     0.14499,
		time.May:       0.14246,
		time.June:      0.14597,
		time.July:      0.15546,
		time.August:    0.16074,
		time.September: 0.15616,
		time.October:   0.15615,
		time.November:  0.16204,
		time.December:  0.18477,
	}

	// National Grid MA 2027 Monthly Variable Basic Service supply rates ($/kWh).
	// Published monthly rates end Jul 31, 2027; Aug-Dec 2027 carry forward the $0.16077/kWh Fixed rate.
	nationalGridMA2027MonthlySupplyDollarsPerKWH = [13]float64{
		time.January:   0.20086,
		time.February:  0.21535,
		time.March:     0.15210,
		time.April:     0.13548,
		time.May:       0.13249,
		time.June:      0.14556,
		time.July:      0.16312,
		time.August:    nationalGridMAFixedSupplyFeb2027PlusDollarsPerKWH,
		time.September: nationalGridMAFixedSupplyFeb2027PlusDollarsPerKWH,
		time.October:   nationalGridMAFixedSupplyFeb2027PlusDollarsPerKWH,
		time.November:  nationalGridMAFixedSupplyFeb2027PlusDollarsPerKWH,
		time.December:  nationalGridMAFixedSupplyFeb2027PlusDollarsPerKWH,
	}
)

// roundNationalGridMADollarsPerKWH rounds per-kWh tariff values to 5 decimal places ($0.00001/kWh).
func roundNationalGridMADollarsPerKWH(valDollarsPerKWH float64) float64 {
	return math.Round(valDollarsPerKWH*1e5) / 1e5
}

func nationalGridMADeliveryDollarsPerKWH(plan string, location string, month time.Month) float64 {
	deliveryDollarsPerKWH := nationalGridMAMECOStandardDeliveryDollarsPerKWH
	if plan == "national_grid_ma_r1_heat_pump" && (month >= time.November || month <= time.April) {
		deliveryDollarsPerKWH = nationalGridMAMECOHeatPumpWinterDeliveryDollarsPerKWH
	}
	if location == "nantucket" {
		deliveryDollarsPerKWH += nationalGridMANantucketCableSurchargeDollarsPerKWH
	}
	return roundNationalGridMADollarsPerKWH(deliveryDollarsPerKWH)
}

func nationalGridMASupplyDollarsPerKWH(generationRate string, year int, month time.Month) float64 {
	if generationRate == "monthly" {
		switch year {
		case 2026:
			return nationalGridMA2026MonthlySupplyDollarsPerKWH[month]
		case 2027:
			return nationalGridMA2027MonthlySupplyDollarsPerKWH[month]
		default:
			return nationalGridMAFixedSupplyFeb2027PlusDollarsPerKWH
		}
	}

	switch year {
	case 2026:
		switch {
		case month == time.January:
			return nationalGridMAFixedSupplyJan2026DollarsPerKWH
		case month <= time.July:
			return nationalGridMAFixedSupplyFebJul2026DollarsPerKWH
		default:
			return nationalGridMAFixedSupplyAug2026Jan2027DollarsPerKWH
		}
	case 2027:
		if month == time.January {
			return nationalGridMAFixedSupplyAug2026Jan2027DollarsPerKWH
		}
		return nationalGridMAFixedSupplyFeb2027PlusDollarsPerKWH
	default:
		return nationalGridMAFixedSupplyFeb2027PlusDollarsPerKWH
	}
}

func nationalGridMAPeriods(plan string, opts types.UtilityRateOptions, years []int) []types.UtilityFeesPeriod {
	location := strings.ToLower(strings.TrimSpace(opts.Location))
	if location != "nantucket" {
		location = "mass_electric"
	}
	generationRate := strings.ToLower(strings.TrimSpace(opts.GenerationRate))
	if generationRate != "monthly" {
		generationRate = "fixed"
	}
	netMeteringScheme := strings.ToLower(strings.TrimSpace(opts.NetMeteringScheme))
	isMarket60 := netMeteringScheme == "market_60"

	baseDesc := "National Grid MA Rate R-1"
	gridAdditionalDesc := "National Grid MA Rate R-1 Non-Creditable Delivery Charges"
	if plan == "national_grid_ma_r1_heat_pump" {
		baseDesc = "National Grid MA Rate R-1 Heat Pump"
		gridAdditionalDesc = "National Grid MA Rate R-1 Heat Pump Non-Creditable Delivery Charges"
	}

	var periods []types.UtilityFeesPeriod
	for _, year := range years {
		var simplified []touSimplifiedPeriod
		for m := time.January; m <= time.December; m++ {
			deliveryDollarsPerKWH := nationalGridMADeliveryDollarsPerKWH(plan, location, m)
			supplyDollarsPerKWH := nationalGridMASupplyDollarsPerKWH(generationRate, year, m)
			creditableBaseDollarsPerKWH := roundNationalGridMADollarsPerKWH(
				deliveryDollarsPerKWH + supplyDollarsPerKWH - nationalGridMANonCreditableDeliveryDollarsPerKWH,
			)
			genAdjDollarsPerKWH := 0.0
			if isMarket60 {
				genAdjDollarsPerKWH = roundNationalGridMADollarsPerKWH(
					nationalGridMAMarketNetMeteringCreditFraction*creditableBaseDollarsPerKWH - creditableBaseDollarsPerKWH,
				)
			}

			if n := len(simplified); n > 0 &&
				simplified[n-1].OtherDollarsPerKWH == creditableBaseDollarsPerKWH &&
				simplified[n-1].OtherGenerationAdjustmentDollarsPerKWH == genAdjDollarsPerKWH {
				simplified[n-1].MonthEnd = m
				continue
			}

			simplified = append(simplified, touSimplifiedPeriod{
				Year:                                   year,
				MonthStart:                             m,
				MonthEnd:                               m,
				OtherDollarsPerKWH:                     creditableBaseDollarsPerKWH,
				OtherDescription:                       baseDesc,
				OtherGenerationAdjustmentDollarsPerKWH: genAdjDollarsPerKWH,
			})
		}

		periods = append(periods, buildPeriods(etLocation, simplified)...)

		yearStart := time.Date(year, time.January, 1, 0, 0, 0, 0, etLocation)
		yearEnd := time.Date(year+1, time.January, 1, 0, 0, 0, 0, etLocation)
		periods = append(periods, types.UtilityFeesPeriod{
			TimePeriod:     types.TimePeriod{Start: yearStart, End: yearEnd, LocationPtr: etLocation},
			DollarsPerKWH:  nationalGridMANonCreditableDeliveryDollarsPerKWH,
			GridAdditional: true,
			Description:    gridAdditionalDesc,
		})
	}
	return periods
}

// nationalGridMAUtilityInfo returns the metadata and rate options for National Grid (Massachusetts).
func nationalGridMAUtilityInfo() types.UtilityProviderInfo {
	nationalGridMAOptions := []types.UtilityRateOption{
		{
			Field:       "location",
			Name:        "Service Area",
			Type:        types.UtilityOptionTypeSelect,
			Description: "Select your National Grid Massachusetts operating company.",
			Choices: []types.UtilityOptionChoice{
				{Value: "mass_electric", Name: "Massachusetts Electric Company (Mainland)"},
				{Value: "nantucket", Name: "Nantucket Electric Company"},
			},
			Default: "mass_electric",
		},
		{
			Field:       "generationRate",
			Name:        "Supply Rate Option",
			Type:        types.UtilityOptionTypeSelect,
			Description: "Select your National Grid Basic Service supply rate type.",
			Choices: []types.UtilityOptionChoice{
				{Value: "fixed", Name: "Basic Service Fixed Rate"},
				{Value: "monthly", Name: "Basic Service Monthly Variable Rate"},
			},
			Default: "fixed",
		},
		{
			Field:       "netMeteringScheme",
			Name:        "Net Metering Scheme",
			Type:        types.UtilityOptionTypeSelect,
			Description: "Select your M.D.P.U. No. 1625 net metering credit tier based on AC system size.",
			Choices: []types.UtilityOptionChoice{
				{Value: "standard", Name: "Standard Net Metering (<=25 kW AC, 100% Credit)"},
				{Value: "market_60", Name: "Market Net Metering (>25 kW AC, 60% Credit)"},
			},
			Default: "standard",
		},
	}

	return types.UtilityProviderInfo{
		ID:   "national_grid_ma",
		Name: "National Grid (Massachusetts)",
		Rates: []types.UtilityRateInfo{
			{
				ID:      "national_grid_ma_r1",
				Name:    "Residential Regular (Rate R-1)",
				Options: nationalGridMAOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return nationalGridMAPeriods("national_grid_ma_r1", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "national_grid_ma_r1_heat_pump",
				Name:    "Residential Regular Heat Pump (Rate R-1 Heat Pump)",
				Options: nationalGridMAOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return nationalGridMAPeriods("national_grid_ma_r1_heat_pump", opts, []int{2026, 2027}), nil
				},
			},
		},
	}
}
