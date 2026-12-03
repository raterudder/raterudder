package utility

// Tariff Audit Metadata
// - Provider(s): tesla_electric_tx (Tesla Electric (Texas)), green_mountain_tx (Green Mountain Energy (Texas)), direct_energy_tx (Direct Energy (Texas))
// - Official Sources:
//   - https://www.powertochoose.org & https://www.puc.texas.gov (PUCT ERCOT residential TDU delivery schedules effective 2026-09-01 through 2027-02-28)
//   - https://www.tnmp.com/sites/default/files/inline-images/TNMP%20Retail%20Tariff%20%2820261201%29.pdf (TNMP Retail Delivery Tariff Section 6.1.1.6.7 Rider IS under PUCT Docket No. 58964, +$0.01569/kWh in December 2026)
//   - https://digitalassets-energy.tesla.com/image/upload/v1791904170/programs/tesla_electric/texas/2026/10/Dynamic/TE_DYNAMIC_PLAN_CNP_OCT_2026.pdf (Tesla Electric Dynamic Plan EFLs dated 2026-10-13 across all five TDUs)
//   - https://digitalassets-energy.tesla.com/image/upload/v1791904193/programs/tesla_electric/texas/2026/10/Fixed/TE_FIXED_PLAN_OCT_2026_CNP.pdf (Tesla Electric Fixed Plan EFLs dated 2026-10-13 across all five TDUs)
//   - https://api.ercot.com/api/public-reports (ERCOT Public Reports API: RTM SPP NP6-905-CD & DAM SPP NP4-190-CD)
//   - https://signup.greenmountainenergy.com/files/0901751883cdd983.pdf (Green Mountain Pollution Free Nights 12 EFL)
//   - https://signup.greenmountainenergy.com/files/0901751883ce270b.pdf (Green Mountain Renewable Rewards Solar Credit 12 & Pollution Free e-Plus 12 EFLs)
//   - https://m-api.directenergy.com/de-mobile-oam-services/defl/D1F00205941289A.pdf (Direct Energy Twelve Hour Power 18 Auto Pay EFL)
//   - https://m-api.directenergy.com/de-mobile-oam-services/defl/D1F00201263077A.pdf (Direct Energy Live Brighter 12 Auto Pay & Direct Solar Unlimited 12 EFLs)
// - Effective Window: 2026-01-01 through 2028-12-31 ([]int{2026, 2027, 2028}; ERCOT TDU base delivery effective 2026-09-01 through 2027-02-28 carried forward; TNMP Rider IS effective 2026-12-01 through 2026-12-31; Tesla EFLs effective 2026-10-13; Green Mountain & Direct Energy EFLs effective 2026-11-13)
// - Revision Cadence: Semi-Annual (Mar 1 & Sep 1 ERCOT TDU Delivery) & Periodic Retail EFL / Real-Time ERCOT SPP Updates
// - Next Audit Due: 2027-03-01 (Check March 1, 2027 PUCT semi-annual TDU TCOS/DCRF/EECRF delivery filings and current retail EFLs)
// - Last Verified: 2026-11-28
// - Modeling Notes: Preserves pre-2026-10-13 Tesla and pre-2026-11-13 Green Mountain / Direct Energy historical 2026 retail schedules; leaves sub-1% TDU delivery rider deltas on CenterPoint, Oncor, AEP Central, and AEP North untouched per materiality threshold while modeling TNMP Rider IS (+$0.01569/kWh = $0.09340/kWh) on paid delivery hours during December 2026; excludes fixed monthly base/TDU customer charges; isolates ERCOT wholesale SPP to 90% export scaling on tesla_dynamic while keeping fixed TOU imports; sets explicit SeparateGenerationCredit across all plans (including $0.00/kWh on non-buyback plans).

import (
	"fmt"
	"strings"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
)

const (
	// TNMP Retail Delivery Tariff Section 6.1.1.6.7 Rider IS (PUCT Docket No. 58964)
	// adds $0.01569/kWh in December 2026 ($0.07771 + $0.01569 = $0.09340/kWh total).
	tnmpDec2026RiderISDollarsPerKWH = 0.01569

	// Pre-2026-10-13 Tesla Electric retail rates ($/kWh).
	teslaDynamicPreOct2026OnPeakDollarsPerKWH  = 0.1800
	teslaDynamicPreOct2026OffPeakDollarsPerKWH = 0.1200
	teslaFixedPreOct2026EnergyDollarsPerKWH    = 0.1150
	teslaFixedPreOct2026ExportDollarsPerKWH    = 0.0900

	// Verified 2026-10-13 Tesla Electric EFL rates ($/kWh across all five TDUs).
	teslaDynamicOct2026OnPeakDollarsPerKWH  = 0.1170
	teslaDynamicOct2026OffPeakDollarsPerKWH = 0.0830
	teslaDynamicPeakExportDollarsPerKWH     = 0.2500
	teslaDynamicOffPeakExportDollarsPerKWH  = 0.0800
	teslaDynamicExportPreMultiple           = 0.90

	teslaFixedOct2026WindHoursDollarsPerKWH = 0.0720
	teslaFixedOct2026StandardDollarsPerKWH  = 0.1230
	teslaFixedOct2026ExportDollarsPerKWH    = 0.0300

	// Pre-2026-11-13 Green Mountain & Direct Energy historical retail rates ($/kWh).
	greenMountainFreeNightsPreNov2026DayDollarsPerKWH = 0.2400
	greenMountainFixedPreNov2026EnergyDollarsPerKWH   = 0.1250
	greenMountainFixedPreNov2026ExportDollarsPerKWH   = 0.0300
	directEnergyTwelveHourPreNov2026DayDollarsPerKWH  = 0.2800
	directEnergyLiveBrighterPreNov2026DollarsPerKWH   = 0.1200
)

type texasTDUConfig struct {
	ID                    string
	Name                  string
	DeliveryDollarsPerKWH float64
	LoadZone              string
}

type texasImportExportRates struct {
	ImportDollarsPerKWH float64
	ExportDollarsPerKWH float64
}

// texasTDUs defines the PUCT-regulated volumetric delivery charges per kWh for the 5 ERCOT TDUs.
//
// Validity Period:
// These rates are effective as of September 1, 2026 and are valid through February 28, 2027
// (with TNMP Rider IS adding $0.01569/kWh during December 2026 per Section 6.1.1.6.7).
// In ERCOT, residential TDU delivery charges are regulated by the Public Utility Commission of Texas (PUCT)
// and typically update twice a year—taking effect on March 1 and September 1. When updating these values,
// check for new filings under the semi-annual TCOS/DCRF/EECRF adjustments.
//
// Where to find updated values:
//  1. Official PUCT Power to Choose portal: https://www.powertochoose.org
//     (View the Electricity Facts Label (EFL) of any current plan for the TDU territory; current delivery rates are itemized).
//  2. Public Utility Commission of Texas (PUCT): https://www.puc.texas.gov
//  3. Individual TDU Electric Tariff Books:
//     - CenterPoint Energy: https://www.centerpointenergy.com/en-us/Services/Pages/Tariffs-Electric.aspx
//     - Oncor Electric:      https://www.oncor.com/en-us/Pages/Tariffs.aspx
//     - AEP Texas:           https://www.aeptexas.com/company/about/rates/
//     - TNMP:                https://www.tnmp.com/customers/rates-and-tariffs
var texasTDUs = map[string]texasTDUConfig{
	"centerpoint": {
		ID:                    "centerpoint",
		Name:                  "CenterPoint Energy",
		DeliveryDollarsPerKWH: 0.06533,
		LoadZone:              "LZ_HOUSTON",
	},
	"oncor": {
		ID:                    "oncor",
		Name:                  "Oncor Electric Delivery",
		DeliveryDollarsPerKWH: 0.06867,
		LoadZone:              "LZ_NORTH",
	},
	"aep_central": {
		ID:                    "aep_central",
		Name:                  "AEP Texas Central",
		DeliveryDollarsPerKWH: 0.05690,
		LoadZone:              "LZ_SOUTH",
	},
	"aep_north": {
		ID:                    "aep_north",
		Name:                  "AEP Texas North",
		DeliveryDollarsPerKWH: 0.05575,
		LoadZone:              "LZ_WEST",
	},
	"tnmp": {
		ID:                    "tnmp",
		Name:                  "Texas-New Mexico Power (TNMP)",
		DeliveryDollarsPerKWH: 0.07771,
		LoadZone:              "LZ_NORTH",
	},
}

// Green Mountain Pollution Free Nights 12 daytime energy rates ($/kWh, 06:00-21:00) effective 2026-11-13.
var greenMountainFreeNightsDayDollarsPerKWH = map[string]float64{
	"centerpoint": 0.191388,
	"oncor":       0.198203,
	"aep_central": 0.195223,
	"aep_north":   0.202525,
	"tnmp":        0.201857,
}

// Green Mountain Renewable Rewards Solar Credit 12 rates ($/kWh) effective 2026-11-13.
var greenMountainRenewableRewardsRates = map[string]texasImportExportRates{
	"centerpoint": {ImportDollarsPerKWH: 0.1070, ExportDollarsPerKWH: 0.0570},
	"oncor":       {ImportDollarsPerKWH: 0.1130, ExportDollarsPerKWH: 0.0630},
	"aep_central": {ImportDollarsPerKWH: 0.1050, ExportDollarsPerKWH: 0.0550},
	"aep_north":   {ImportDollarsPerKWH: 0.1050, ExportDollarsPerKWH: 0.0550},
	"tnmp":        {ImportDollarsPerKWH: 0.1090, ExportDollarsPerKWH: 0.0590},
}

// Green Mountain Pollution Free e-Plus 12 energy rates ($/kWh, $0.00/kWh export).
var greenMountainEPlus12DollarsPerKWH = map[string]float64{
	"centerpoint": 0.087438,
	"oncor":       0.088796,
	"aep_central": 0.090981,
	"aep_north":   0.102128,
	"tnmp":        0.084009,
}

// Direct Energy Twelve Hour Power 18 Auto Pay daytime energy rates ($/kWh, 09:00-21:00) effective 2026-11-13.
var directEnergyTwelveHourDayDollarsPerKWH = map[string]float64{
	"centerpoint": 0.198346,
	"oncor":       0.224795,
	"aep_central": 0.218798,
	"aep_north":   0.238127,
	"tnmp":        0.232190,
}

// Direct Energy Live Brighter 12 Auto Pay energy rates ($/kWh, $0.00/kWh export) effective 2026-11-13.
var directEnergyLiveBrighterDollarsPerKWH = map[string]float64{
	"centerpoint": 0.079963,
	"oncor":       0.091321,
	"aep_central": 0.093506,
	"aep_north":   0.100653,
	"tnmp":        0.086534,
}

// Direct Energy Direct Solar Unlimited 12 rates ($/kWh; unavailable in TNMP territory).
var directEnergySolarUnlimited12Rates = map[string]texasImportExportRates{
	"centerpoint": {ImportDollarsPerKWH: 0.1090, ExportDollarsPerKWH: 0.0590},
	"oncor":       {ImportDollarsPerKWH: 0.1130, ExportDollarsPerKWH: 0.0630},
	"aep_central": {ImportDollarsPerKWH: 0.1040, ExportDollarsPerKWH: 0.0540},
	"aep_north":   {ImportDollarsPerKWH: 0.1040, ExportDollarsPerKWH: 0.0540},
}

func loadZoneForTDU(tdu string) (string, error) {
	if cfg, ok := texasTDUs[tdu]; ok {
		return cfg.LoadZone, nil
	}
	if tdu == "" {
		return "", fmt.Errorf("tdu location is required to determine ercot load zone")
	}
	return "", fmt.Errorf("unknown TDU delivery utility: %q", tdu)
}

func texasTDUOptions() []types.UtilityRateOption {
	return []types.UtilityRateOption{
		{
			Field:       "location",
			Name:        "TDU / Delivery Utility",
			Type:        types.UtilityOptionTypeSelect,
			Description: "Select your Transmission and Distribution Utility (wires company).",
			Choices: []types.UtilityOptionChoice{
				{Value: "centerpoint", Name: "CenterPoint Energy (Houston Area)"},
				{Value: "oncor", Name: "Oncor Electric Delivery (DFW & North/Central TX)"},
				{Value: "aep_central", Name: "AEP Texas Central (Corpus Christi / Valley)"},
				{Value: "aep_north", Name: "AEP Texas North (Abilene / West TX)"},
				{Value: "tnmp", Name: "Texas-New Mexico Power (TNMP)"},
			},
			Default: "centerpoint",
		},
	}
}

func texasSolarUnlimitedTDUOptions() []types.UtilityRateOption {
	return []types.UtilityRateOption{
		{
			Field:       "location",
			Name:        "TDU / Delivery Utility",
			Type:        types.UtilityOptionTypeSelect,
			Description: "Select your Transmission and Distribution Utility (Direct Solar Unlimited 12 is not offered in TNMP territory).",
			Choices: []types.UtilityOptionChoice{
				{Value: "centerpoint", Name: "CenterPoint Energy (Houston Area)"},
				{Value: "oncor", Name: "Oncor Electric Delivery (DFW & North/Central TX)"},
				{Value: "aep_central", Name: "AEP Texas Central (Corpus Christi / Valley)"},
				{Value: "aep_north", Name: "AEP Texas North (Abilene / West TX)"},
			},
			Default: "centerpoint",
		},
	}
}

func getTexasTDU(opts types.UtilityRateOptions) (texasTDUConfig, error) {
	loc := strings.ToLower(strings.TrimSpace(opts.Location))
	if loc == "" {
		loc = "centerpoint"
	}
	if tdu, ok := texasTDUs[loc]; ok {
		return tdu, nil
	}
	return texasTDUConfig{}, fmt.Errorf("unknown TDU delivery utility: %q", opts.Location)
}

type texasTimeWindow struct {
	start time.Time
	end   time.Time
	post  bool
}

func splitTexasWindowAtTransition(start, end, transition time.Time) []texasTimeWindow {
	if !end.After(transition) {
		return []texasTimeWindow{{start: start, end: end, post: false}}
	}
	if !start.Before(transition) {
		return []texasTimeWindow{{start: start, end: end, post: true}}
	}
	return []texasTimeWindow{
		{start: start, end: transition, post: false},
		{start: transition, end: end, post: true},
	}
}

func appendTexasTDUDeliveryPeriods(
	periods []types.UtilityFeesPeriod,
	tdu texasTDUConfig,
	yearStart, yearEnd time.Time,
	hours []types.UtilityHourPeriod,
	description string,
) []types.UtilityFeesPeriod {
	riderISStart := time.Date(2026, time.December, 1, 0, 0, 0, 0, ctLocation)
	riderISEnd := time.Date(2027, time.January, 1, 0, 0, 0, 0, ctLocation)

	if tdu.ID == "tnmp" && yearStart.Before(riderISEnd) && yearEnd.After(riderISStart) {
		if yearStart.Before(riderISStart) {
			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Start:       yearStart,
					End:         riderISStart,
					LocationPtr: ctLocation,
					Hours:       hours,
				},
				DollarsPerKWH:  tdu.DeliveryDollarsPerKWH,
				GridAdditional: true,
				Description:    description,
			})
		}
		isWindowStart := yearStart
		if riderISStart.After(isWindowStart) {
			isWindowStart = riderISStart
		}
		isWindowEnd := yearEnd
		if riderISEnd.Before(isWindowEnd) {
			isWindowEnd = riderISEnd
		}
		periods = append(periods, types.UtilityFeesPeriod{
			TimePeriod: types.TimePeriod{
				Start:       isWindowStart,
				End:         isWindowEnd,
				LocationPtr: ctLocation,
				Hours:       hours,
			},
			DollarsPerKWH:  tdu.DeliveryDollarsPerKWH + tnmpDec2026RiderISDollarsPerKWH,
			GridAdditional: true,
			Description:    fmt.Sprintf("%s (incl. Rider IS)", description),
		})
		if yearEnd.After(riderISEnd) {
			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Start:       riderISEnd,
					End:         yearEnd,
					LocationPtr: ctLocation,
					Hours:       hours,
				},
				DollarsPerKWH:  tdu.DeliveryDollarsPerKWH,
				GridAdditional: true,
				Description:    description,
			})
		}
		return periods
	}

	return append(periods, types.UtilityFeesPeriod{
		TimePeriod: types.TimePeriod{
			Start:       yearStart,
			End:         yearEnd,
			LocationPtr: ctLocation,
			Hours:       hours,
		},
		DollarsPerKWH:  tdu.DeliveryDollarsPerKWH,
		GridAdditional: true,
		Description:    description,
	})
}

func texasPeriods(rep, plan string, opts types.UtilityRateOptions, years []int) ([]types.UtilityFeesPeriod, error) {
	tdu, err := getTexasTDU(opts)
	if err != nil {
		return nil, err
	}
	if plan == "direct_energy_solar_unlimited_12" && tdu.ID == "tnmp" {
		return nil, fmt.Errorf("plan Direct Solar Unlimited 12 is not available in %s (%s) territory", tdu.Name, tdu.ID)
	}

	teslaOct2026Eff := time.Date(2026, time.October, 13, 0, 0, 0, 0, ctLocation)
	retailNov2026Eff := time.Date(2026, time.November, 13, 0, 0, 0, 0, ctLocation)

	var periods []types.UtilityFeesPeriod

	for _, year := range years {
		yearStart := time.Date(year, time.January, 1, 0, 0, 0, 0, ctLocation)
		yearEnd := time.Date(year+1, time.January, 1, 0, 0, 0, 0, ctLocation)

		switch plan {
		case "tesla_dynamic":
			for _, w := range splitTexasWindowAtTransition(yearStart, yearEnd, teslaOct2026Eff) {
				onPeakDollarsPerKWH := teslaDynamicPreOct2026OnPeakDollarsPerKWH
				offPeakDollarsPerKWH := teslaDynamicPreOct2026OffPeakDollarsPerKWH
				if w.post {
					onPeakDollarsPerKWH = teslaDynamicOct2026OnPeakDollarsPerKWH
					offPeakDollarsPerKWH = teslaDynamicOct2026OffPeakDollarsPerKWH
				}
				// On-Peak (6:00 PM - 9:00 PM)
				periods = append(periods, types.UtilityFeesPeriod{
					TimePeriod: types.TimePeriod{
						Name:        "On-Peak",
						Start:       w.start,
						End:         w.end,
						LocationPtr: ctLocation,
						Hours:       []types.UtilityHourPeriod{{HourStart: 18, HourEnd: 21}},
					},
					DollarsPerKWH: onPeakDollarsPerKWH,
					Description:   "Tesla Dynamic On-Peak Energy Rate",
				})
				// Off-Peak (other hours)
				periods = append(periods, types.UtilityFeesPeriod{
					TimePeriod: types.TimePeriod{
						Name:        "Off-Peak",
						Start:       w.start,
						End:         w.end,
						LocationPtr: ctLocation,
						Hours:       []types.UtilityHourPeriod{{HourStart: 0, HourEnd: 18}, {HourStart: 21, HourEnd: 24}},
					},
					DollarsPerKWH: offPeakDollarsPerKWH,
					Description:   "Tesla Dynamic Off-Peak Energy Rate",
				})
			}
			// Regulated TDU Delivery Charge applies to all imports
			periods = appendTexasTDUDeliveryPeriods(
				periods,
				tdu,
				yearStart,
				yearEnd,
				nil,
				fmt.Sprintf("%s TDU Delivery Charge", tdu.Name),
			)
			// Export credit: when live wholesale ERCOT feed is active, scales wholesale SPP by 0.90 (Tesla Dynamic 90% sellback).
			// When live feed is not active, falls back to static DollarsPerKWH values.
			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Start:       yearStart,
					End:         yearEnd,
					LocationPtr: ctLocation,
					Hours:       []types.UtilityHourPeriod{{HourStart: 18, HourEnd: 21}},
				},
				DollarsPerKWH:                            teslaDynamicPeakExportDollarsPerKWH,
				SeparateGenerationCredit:                 true,
				GenerationCreditDollarsPerKWHPreMultiple: teslaDynamicExportPreMultiple,
				Description:                              "Tesla Dynamic Peak Export Credit",
			})
			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Start:       yearStart,
					End:         yearEnd,
					LocationPtr: ctLocation,
					Hours:       []types.UtilityHourPeriod{{HourStart: 0, HourEnd: 18}, {HourStart: 21, HourEnd: 24}},
				},
				DollarsPerKWH:                            teslaDynamicOffPeakExportDollarsPerKWH,
				SeparateGenerationCredit:                 true,
				GenerationCreditDollarsPerKWHPreMultiple: teslaDynamicExportPreMultiple,
				Description:                              "Tesla Dynamic Off-Peak Export Credit",
			})

		case "tesla_fixed":
			for _, w := range splitTexasWindowAtTransition(yearStart, yearEnd, teslaOct2026Eff) {
				if !w.post {
					periods = append(periods, types.UtilityFeesPeriod{
						TimePeriod: types.TimePeriod{
							Name:        "Standard",
							Start:       w.start,
							End:         w.end,
							LocationPtr: ctLocation,
						},
						DollarsPerKWH: teslaFixedPreOct2026EnergyDollarsPerKWH,
						Description:   "Tesla Fixed Energy Rate",
					})
					periods = append(periods, types.UtilityFeesPeriod{
						TimePeriod: types.TimePeriod{
							Start:       w.start,
							End:         w.end,
							LocationPtr: ctLocation,
						},
						DollarsPerKWH:            teslaFixedPreOct2026ExportDollarsPerKWH,
						SeparateGenerationCredit: true,
						Description:              "Tesla Fixed Solar Buyback Credit",
					})
				} else {
					periods = append(periods, types.UtilityFeesPeriod{
						TimePeriod: types.TimePeriod{
							Name:        "Wind Hours",
							Start:       w.start,
							End:         w.end,
							LocationPtr: ctLocation,
							Hours:       []types.UtilityHourPeriod{{HourStart: 0, HourEnd: 4}},
						},
						DollarsPerKWH: teslaFixedOct2026WindHoursDollarsPerKWH,
						Description:   "Tesla Fixed Wind Hours Energy Rate",
					})
					periods = append(periods, types.UtilityFeesPeriod{
						TimePeriod: types.TimePeriod{
							Name:        "Standard",
							Start:       w.start,
							End:         w.end,
							LocationPtr: ctLocation,
							Hours:       []types.UtilityHourPeriod{{HourStart: 4, HourEnd: 24}},
						},
						DollarsPerKWH: teslaFixedOct2026StandardDollarsPerKWH,
						Description:   "Tesla Fixed Standard Energy Rate",
					})
					periods = append(periods, types.UtilityFeesPeriod{
						TimePeriod: types.TimePeriod{
							Start:       w.start,
							End:         w.end,
							LocationPtr: ctLocation,
						},
						DollarsPerKWH:            teslaFixedOct2026ExportDollarsPerKWH,
						SeparateGenerationCredit: true,
						Description:              "Tesla Fixed Solar Buyback Credit",
					})
				}
			}
			// TDU Delivery
			periods = appendTexasTDUDeliveryPeriods(
				periods,
				tdu,
				yearStart,
				yearEnd,
				nil,
				fmt.Sprintf("%s TDU Delivery Charge", tdu.Name),
			)

		case "green_mountain_free_nights":
			// Free Nights (9:00 PM - 6:00 AM): $0.0000 import rate
			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Name:        "Free Night",
					Start:       yearStart,
					End:         yearEnd,
					LocationPtr: ctLocation,
					Hours:       []types.UtilityHourPeriod{{HourStart: 21, HourEnd: 24}, {HourStart: 0, HourEnd: 6}},
				},
				DollarsPerKWH: 0.0000,
				Description:   "Green Mountain Free Night Energy Rate",
			})
			// Daytime (6:00 AM - 9:00 PM)
			for _, w := range splitTexasWindowAtTransition(yearStart, yearEnd, retailNov2026Eff) {
				dayDollarsPerKWH := greenMountainFreeNightsPreNov2026DayDollarsPerKWH
				if w.post {
					dayDollarsPerKWH = greenMountainFreeNightsDayDollarsPerKWH[tdu.ID]
				}
				periods = append(periods, types.UtilityFeesPeriod{
					TimePeriod: types.TimePeriod{
						Name:        "Day",
						Start:       w.start,
						End:         w.end,
						LocationPtr: ctLocation,
						Hours:       []types.UtilityHourPeriod{{HourStart: 6, HourEnd: 21}},
					},
					DollarsPerKWH: dayDollarsPerKWH,
					Description:   "Green Mountain Daytime Energy Rate",
				})
			}
			// On Green Mountain Free Nights, TDU delivery is credited 100% during free hours,
			// so TDU delivery only applies during paid daytime hours (6:00 AM - 9:00 PM).
			periods = appendTexasTDUDeliveryPeriods(
				periods,
				tdu,
				yearStart,
				yearEnd,
				[]types.UtilityHourPeriod{{HourStart: 6, HourEnd: 21}},
				fmt.Sprintf("%s TDU Delivery Charge (Daytime)", tdu.Name),
			)
			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Start:       yearStart,
					End:         yearEnd,
					LocationPtr: ctLocation,
					Hours:       []types.UtilityHourPeriod{{HourStart: 21, HourEnd: 24}, {HourStart: 0, HourEnd: 6}},
				},
				DollarsPerKWH:  0.0000,
				GridAdditional: true,
				Description:    fmt.Sprintf("%s TDU Delivery Charge (Free Night Waived)", tdu.Name),
			})
			// Free Nights plans do not provide solar buyback/export credits.
			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Start:       yearStart,
					End:         yearEnd,
					LocationPtr: ctLocation,
				},
				DollarsPerKWH:            0.0000,
				SeparateGenerationCredit: true,
				Description:              "Green Mountain Solar Export Credit (No Buyback on Free Nights)",
			})

		case "green_mountain_fixed":
			rr := greenMountainRenewableRewardsRates[tdu.ID]
			for _, w := range splitTexasWindowAtTransition(yearStart, yearEnd, retailNov2026Eff) {
				importDollarsPerKWH := greenMountainFixedPreNov2026EnergyDollarsPerKWH
				exportDollarsPerKWH := greenMountainFixedPreNov2026ExportDollarsPerKWH
				if w.post {
					importDollarsPerKWH = rr.ImportDollarsPerKWH
					exportDollarsPerKWH = rr.ExportDollarsPerKWH
				}
				periods = append(periods, types.UtilityFeesPeriod{
					TimePeriod: types.TimePeriod{
						Name:        "Standard",
						Start:       w.start,
						End:         w.end,
						LocationPtr: ctLocation,
					},
					DollarsPerKWH: importDollarsPerKWH,
					Description:   "Green Mountain Renewable Rewards Energy Rate",
				})
				periods = append(periods, types.UtilityFeesPeriod{
					TimePeriod: types.TimePeriod{
						Start:       w.start,
						End:         w.end,
						LocationPtr: ctLocation,
					},
					DollarsPerKWH:            exportDollarsPerKWH,
					SeparateGenerationCredit: true,
					Description:              "Green Mountain Renewable Rewards Solar Export Credit",
				})
			}
			periods = appendTexasTDUDeliveryPeriods(
				periods,
				tdu,
				yearStart,
				yearEnd,
				nil,
				fmt.Sprintf("%s TDU Delivery Charge", tdu.Name),
			)

		case "green_mountain_eplus_12":
			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Name:        "Standard",
					Start:       yearStart,
					End:         yearEnd,
					LocationPtr: ctLocation,
				},
				DollarsPerKWH: greenMountainEPlus12DollarsPerKWH[tdu.ID],
				Description:   "Green Mountain Pollution Free e-Plus 12 Energy Rate",
			})
			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Start:       yearStart,
					End:         yearEnd,
					LocationPtr: ctLocation,
				},
				DollarsPerKWH:            0.0000,
				SeparateGenerationCredit: true,
				Description:              "Green Mountain Pollution Free e-Plus 12 Export Credit (No Buyback)",
			})
			periods = appendTexasTDUDeliveryPeriods(
				periods,
				tdu,
				yearStart,
				yearEnd,
				nil,
				fmt.Sprintf("%s TDU Delivery Charge", tdu.Name),
			)

		case "direct_energy_twelve_hour":
			// Free 12-Hour Window (9:00 PM - 9:00 AM): $0.0000 import rate
			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Name:        "Free Window",
					Start:       yearStart,
					End:         yearEnd,
					LocationPtr: ctLocation,
					Hours:       []types.UtilityHourPeriod{{HourStart: 21, HourEnd: 24}, {HourStart: 0, HourEnd: 9}},
				},
				DollarsPerKWH: 0.0000,
				Description:   "Direct Energy Twelve Hour Free Power",
			})
			// Daytime (9:00 AM - 9:00 PM)
			for _, w := range splitTexasWindowAtTransition(yearStart, yearEnd, retailNov2026Eff) {
				dayDollarsPerKWH := directEnergyTwelveHourPreNov2026DayDollarsPerKWH
				if w.post {
					dayDollarsPerKWH = directEnergyTwelveHourDayDollarsPerKWH[tdu.ID]
				}
				periods = append(periods, types.UtilityFeesPeriod{
					TimePeriod: types.TimePeriod{
						Name:        "Day",
						Start:       w.start,
						End:         w.end,
						LocationPtr: ctLocation,
						Hours:       []types.UtilityHourPeriod{{HourStart: 9, HourEnd: 21}},
					},
					DollarsPerKWH: dayDollarsPerKWH,
					Description:   "Direct Energy Daytime Energy Rate",
				})
			}
			// TDU delivery is credited during free window, applies during daytime
			periods = appendTexasTDUDeliveryPeriods(
				periods,
				tdu,
				yearStart,
				yearEnd,
				[]types.UtilityHourPeriod{{HourStart: 9, HourEnd: 21}},
				fmt.Sprintf("%s TDU Delivery Charge (Daytime)", tdu.Name),
			)
			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Start:       yearStart,
					End:         yearEnd,
					LocationPtr: ctLocation,
					Hours:       []types.UtilityHourPeriod{{HourStart: 21, HourEnd: 24}, {HourStart: 0, HourEnd: 9}},
				},
				DollarsPerKWH:  0.0000,
				GridAdditional: true,
				Description:    fmt.Sprintf("%s TDU Delivery Charge (Free Hours Waived)", tdu.Name),
			})
			// Free Nights plans do not provide solar buyback/export credits.
			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Start:       yearStart,
					End:         yearEnd,
					LocationPtr: ctLocation,
				},
				DollarsPerKWH:            0.0000,
				SeparateGenerationCredit: true,
				Description:              "Direct Energy Solar Export Credit (No Buyback on Twelve Hour Power)",
			})

		case "direct_energy_live_brighter":
			for _, w := range splitTexasWindowAtTransition(yearStart, yearEnd, retailNov2026Eff) {
				importDollarsPerKWH := directEnergyLiveBrighterPreNov2026DollarsPerKWH
				if w.post {
					importDollarsPerKWH = directEnergyLiveBrighterDollarsPerKWH[tdu.ID]
				}
				periods = append(periods, types.UtilityFeesPeriod{
					TimePeriod: types.TimePeriod{
						Name:        "Standard",
						Start:       w.start,
						End:         w.end,
						LocationPtr: ctLocation,
					},
					DollarsPerKWH: importDollarsPerKWH,
					Description:   "Direct Energy Live Brighter Energy Rate",
				})
			}
			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Start:       yearStart,
					End:         yearEnd,
					LocationPtr: ctLocation,
				},
				DollarsPerKWH:            0.0000,
				SeparateGenerationCredit: true,
				Description:              "Direct Energy Live Brighter Solar Export Credit (No Buyback)",
			})
			periods = appendTexasTDUDeliveryPeriods(
				periods,
				tdu,
				yearStart,
				yearEnd,
				nil,
				fmt.Sprintf("%s TDU Delivery Charge", tdu.Name),
			)

		case "direct_energy_solar_unlimited_12":
			su := directEnergySolarUnlimited12Rates[tdu.ID]
			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Name:        "Standard",
					Start:       yearStart,
					End:         yearEnd,
					LocationPtr: ctLocation,
				},
				DollarsPerKWH: su.ImportDollarsPerKWH,
				Description:   "Direct Energy Direct Solar Unlimited 12 Energy Rate",
			})
			periods = append(periods, types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Start:       yearStart,
					End:         yearEnd,
					LocationPtr: ctLocation,
				},
				DollarsPerKWH:            su.ExportDollarsPerKWH,
				SeparateGenerationCredit: true,
				Description:              "Direct Energy Direct Solar Unlimited 12 Export Credit",
			})
			periods = appendTexasTDUDeliveryPeriods(
				periods,
				tdu,
				yearStart,
				yearEnd,
				nil,
				fmt.Sprintf("%s TDU Delivery Charge", tdu.Name),
			)

		default:
			return nil, fmt.Errorf("unknown Texas plan %s for provider %s", plan, rep)
		}
	}

	return periods, nil
}

// teslaElectricUtilityInfo returns metadata for Tesla Electric (Texas).
func teslaElectricUtilityInfo() types.UtilityProviderInfo {
	opts := texasTDUOptions()
	years := []int{2026, 2027, 2028}

	return types.UtilityProviderInfo{
		ID:   "tesla_electric_tx",
		Name: "Tesla Electric (Texas)",
		Rates: []types.UtilityRateInfo{
			{
				ID:      "tesla_dynamic",
				Name:    "Tesla Electric Dynamic Plan",
				Options: opts,
				GetFees: func(options types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return texasPeriods("tesla_electric_tx", "tesla_dynamic", options, years)
				},
			},
			{
				ID:      "tesla_fixed",
				Name:    "Tesla Electric Fixed Plan",
				Options: opts,
				GetFees: func(options types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return texasPeriods("tesla_electric_tx", "tesla_fixed", options, years)
				},
			},
		},
	}
}

// greenMountainUtilityInfo returns metadata for Green Mountain Energy (Texas).
func greenMountainUtilityInfo() types.UtilityProviderInfo {
	opts := texasTDUOptions()
	years := []int{2026, 2027, 2028}

	return types.UtilityProviderInfo{
		ID:   "green_mountain_tx",
		Name: "Green Mountain Energy (Texas)",
		Rates: []types.UtilityRateInfo{
			{
				ID:      "green_mountain_free_nights",
				Name:    "Pollution Free All Nighter (9 PM - 6 AM Free)",
				Options: opts,
				GetFees: func(options types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return texasPeriods("green_mountain_tx", "green_mountain_free_nights", options, years)
				},
			},
			{
				ID:      "green_mountain_fixed",
				Name:    "Pollution Free Reliable Fixed",
				Options: opts,
				GetFees: func(options types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return texasPeriods("green_mountain_tx", "green_mountain_fixed", options, years)
				},
			},
			{
				ID:      "green_mountain_eplus_12",
				Name:    "Pollution Free e-Plus 12",
				Options: opts,
				GetFees: func(options types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return texasPeriods("green_mountain_tx", "green_mountain_eplus_12", options, years)
				},
			},
		},
	}
}

// directEnergyUtilityInfo returns metadata for Direct Energy (Texas).
func directEnergyUtilityInfo() types.UtilityProviderInfo {
	opts := texasTDUOptions()
	solarUnlimitedOpts := texasSolarUnlimitedTDUOptions()
	years := []int{2026, 2027, 2028}

	return types.UtilityProviderInfo{
		ID:   "direct_energy_tx",
		Name: "Direct Energy (Texas)",
		Rates: []types.UtilityRateInfo{
			{
				ID:      "direct_energy_twelve_hour",
				Name:    "Twelve Hour Power (9 PM - 9 AM Free)",
				Options: opts,
				GetFees: func(options types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return texasPeriods("direct_energy_tx", "direct_energy_twelve_hour", options, years)
				},
			},
			{
				ID:      "direct_energy_live_brighter",
				Name:    "Live Brighter Fixed",
				Options: opts,
				GetFees: func(options types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return texasPeriods("direct_energy_tx", "direct_energy_live_brighter", options, years)
				},
			},
			{
				ID:      "direct_energy_solar_unlimited_12",
				Name:    "Direct Solar Unlimited 12",
				Options: solarUnlimitedOpts,
				GetFees: func(options types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return texasPeriods("direct_energy_tx", "direct_energy_solar_unlimited_12", options, years)
				},
			},
		},
	}
}
