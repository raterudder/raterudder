package utility

// Tariff Audit Metadata
// - Provider(s): agl (AGL)
// - Official Sources:
//   - https://cdr.energymadeeasy.gov.au/agl/cds-au/v1/energy/plans
//   - https://www.agl.com.au/residential/energy/compare-plans/night-saver-ev-plan
//   - https://www.agl.com.au/residential/energy/compare-plans/three-free-plan
//   - https://www.agl.com.au/residential/energy/compare-plans/battery-rewards-plan
//   - AER & VEC CDR Smart Saver Plans: AGL1055591MRE5@EME & AGL1067107MRE4@EME (Energex), AGL1055859MRE3@EME & AGL1189572MRE1@EME (Ausgrid), AGL1055847MRE3@EME & AGL1189587MRE1@EME (Endeavour), AGL1055854MRE3@EME & AGL1067229MRE2@EME (Essential), AGL1055674MRE3@EME & AGL1067281MRE2@EME (SAPN), AGD802629MR@VEC & AGD802393MR@VEC (CitiPower), AGD802636MR@VEC & AGD802396MR@VEC (United Energy), AGD802633MR@VEC & AGD802394MR@VEC (Powercor), AGD802638MR@VEC & AGD802395MR@VEC (Jemena), AGD802631MR@VEC & AGD802388MR@VEC (AusNet)
//   - AER & VEC CDR Three for Free Plans: AGL1175227MRE1@EME (Energex), AGL1175224MRE1@EME (Ausgrid), AGL1175225MRE1@EME (Endeavour), AGL1175226MRE1@EME (Essential), AGL1175228MRE1@EME (SAPN), AGD803530MR@VEC (CitiPower), AGD803534MR@VEC (United Energy), AGD803536MR@VEC (Powercor), AGD803532MR@VEC (Jemena), AGD803528MR@VEC (AusNet)
// - Effective Window: 2026-10-01 (NSW/VIC/SA) and 2026-11-10 (QLD) through until superseded (modeled across 2026-01-01 through 2027-12-31)
// - Revision Cadence: Annual (Jul 1 AER DMO / ESC VDO Market Offer Cycle) & Periodic Market Offer Updates
// - Next Audit Due: 2027-07-01 (Check FY2027-28 AER DMO / ESC VDO AGL market offer updates effective July 1, 2027)
// - Last Verified: 2026-12-01
// - Modeling Notes: All import rates are GST-inclusive AUD $/kWh (CDR ex-GST usage rates * 1.10); residential solar feed-in tariffs are GST-exempt AUD $/kWh; fixed daily supply charges ($/day) are excluded. Night Saver EV applies $0.0800/kWh (incl. GST) from 00:00-06:00 daily over the underlying Smart Saver Single Rate or Time-of-Use schedule with standard FiT. Battery Rewards applies Smart Saver usage rates with 17:00-21:00 evening peak FiT ($0.28 NSW, $0.27 QLD, $0.255 VIC, $0.26 SA) and standard off-peak FiT. Three for Free models the Tier 1 $0.00/kWh free window (first 24 kWh/day; 11:00-14:00 NSW/QLD/VIC, 12:00-15:00 SA) and $0.15/kWh 17:00-21:00 evening FiT ($0.00 other hours).

import (
	"fmt"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
)

const aglNightSaverEVOffPeakDollarsPerKWH = 0.0800

type aglSmartSaverConfig struct {
	Timezone                       *time.Location
	ImportSingleDollarsPerKWH      float64
	ImportPeakDollarsPerKWH        float64
	ImportLowSeasonPeakDollarsPerK float64 // Endeavour Apr-Oct peak rate
	ImportShoulderDollarsPerKWH    float64
	ImportOffPeakDollarsPerKWH     float64
	ExportFlatDollarsPerKWH        float64
	ExportBatteryPeakDollarsPerKWH float64 // Battery Rewards 17:00-21:00 FiT
}

// aglSmartSaverConfigs stores GST-inclusive Smart Saver usage rates (shared by
// Night Saver EV and Battery Rewards) and export FiTs across all 10 NEM distributors.
var aglSmartSaverConfigs = map[string]aglSmartSaverConfig{
	"energex": {
		Timezone:                       bneLocation,
		ImportSingleDollarsPerKWH:      0.2657,
		ImportPeakDollarsPerKWH:        0.4539,
		ImportShoulderDollarsPerKWH:    0.2402,
		ImportOffPeakDollarsPerKWH:     0.0663,
		ExportFlatDollarsPerKWH:        0.0300,
		ExportBatteryPeakDollarsPerKWH: 0.2700,
	},
	"ausgrid": {
		Timezone:                       sydLocation,
		ImportSingleDollarsPerKWH:      0.2982,
		ImportPeakDollarsPerKWH:        0.5418,
		ImportOffPeakDollarsPerKWH:     0.2163,
		ExportFlatDollarsPerKWH:        0.0300,
		ExportBatteryPeakDollarsPerKWH: 0.2800,
	},
	"endeavour": {
		Timezone:                       sydLocation,
		ImportSingleDollarsPerKWH:      0.3035,
		ImportPeakDollarsPerKWH:        0.4191,
		ImportLowSeasonPeakDollarsPerK: 0.4242,
		ImportShoulderDollarsPerKWH:    0.1111,
		ImportOffPeakDollarsPerKWH:     0.3212,
		ExportFlatDollarsPerKWH:        0.0300,
		ExportBatteryPeakDollarsPerKWH: 0.2800,
	},
	"essential": {
		Timezone:                       sydLocation,
		ImportSingleDollarsPerKWH:      0.3290,
		ImportPeakDollarsPerKWH:        0.3959,
		ImportOffPeakDollarsPerKWH:     0.2269,
		ExportFlatDollarsPerKWH:        0.0300,
		ExportBatteryPeakDollarsPerKWH: 0.2800,
	},
	"citipower": {
		Timezone:                       melLocation,
		ImportSingleDollarsPerKWH:      0.2232,
		ImportPeakDollarsPerKWH:        0.3058,
		ImportOffPeakDollarsPerKWH:     0.1824,
		ExportFlatDollarsPerKWH:        0.0050,
		ExportBatteryPeakDollarsPerKWH: 0.2550,
	},
	"united_energy": {
		Timezone:                       melLocation,
		ImportSingleDollarsPerKWH:      0.2352,
		ImportPeakDollarsPerKWH:        0.3251,
		ImportOffPeakDollarsPerKWH:     0.1905,
		ExportFlatDollarsPerKWH:        0.0050,
		ExportBatteryPeakDollarsPerKWH: 0.2550,
	},
	"powercor": {
		Timezone:                       melLocation,
		ImportSingleDollarsPerKWH:      0.2427,
		ImportPeakDollarsPerKWH:        0.3397,
		ImportOffPeakDollarsPerKWH:     0.1946,
		ExportFlatDollarsPerKWH:        0.0050,
		ExportBatteryPeakDollarsPerKWH: 0.2550,
	},
	"jemena": {
		Timezone:                       melLocation,
		ImportSingleDollarsPerKWH:      0.2472,
		ImportPeakDollarsPerKWH:        0.3317,
		ImportOffPeakDollarsPerKWH:     0.2053,
		ExportFlatDollarsPerKWH:        0.0050,
		ExportBatteryPeakDollarsPerKWH: 0.2550,
	},
	"ausnet": {
		Timezone:                       melLocation,
		ImportSingleDollarsPerKWH:      0.2878,
		ImportPeakDollarsPerKWH:        0.4262,
		ImportOffPeakDollarsPerKWH:     0.2196,
		ExportFlatDollarsPerKWH:        0.0050,
		ExportBatteryPeakDollarsPerKWH: 0.2550,
	},
	"sapn": {
		Timezone:                       adlLocation,
		ImportSingleDollarsPerKWH:      0.3981,
		ImportPeakDollarsPerKWH:        0.5341,
		ImportShoulderDollarsPerKWH:    0.1618,
		ImportOffPeakDollarsPerKWH:     0.3092,
		ExportFlatDollarsPerKWH:        0.0100,
		ExportBatteryPeakDollarsPerKWH: 0.2600,
	},
}

type aglThreeForFreeConfig struct {
	Timezone                     *time.Location
	ImportPeakDollarsPerKWH      float64
	ImportOffPeakDollarsPerKWH   float64
	ImportShoulderDollarsPerKWH  float64
	ImportSolarSoakDollarsPerKWH float64
	ExportPeakDollarsPerKWH      float64
	ExportOffPeakDollarsPerKWH   float64
}

var aglThreeForFreeConfigs = map[string]aglThreeForFreeConfig{
	"energex": {
		Timezone:                    bneLocation,
		ImportPeakDollarsPerKWH:     0.4890,
		ImportOffPeakDollarsPerKWH:  0.0810,
		ImportShoulderDollarsPerKWH: 0.2641,
		ExportPeakDollarsPerKWH:     0.1500,
		ExportOffPeakDollarsPerKWH:  0.0000,
	},
	"ausgrid": {
		Timezone:                   sydLocation,
		ImportPeakDollarsPerKWH:    0.6371,
		ImportOffPeakDollarsPerKWH: 0.2756,
		ExportPeakDollarsPerKWH:    0.1500,
		ExportOffPeakDollarsPerKWH: 0.0000,
	},
	"endeavour": {
		Timezone:                     sydLocation,
		ImportPeakDollarsPerKWH:      0.4874,
		ImportOffPeakDollarsPerKWH:   0.3752,
		ImportSolarSoakDollarsPerKWH: 0.1418,
		ExportPeakDollarsPerKWH:      0.1500,
		ExportOffPeakDollarsPerKWH:   0.0000,
	},
	"essential": {
		Timezone:                   sydLocation,
		ImportPeakDollarsPerKWH:    0.4556,
		ImportOffPeakDollarsPerKWH: 0.2759,
		ExportPeakDollarsPerKWH:    0.1500,
		ExportOffPeakDollarsPerKWH: 0.0000,
	},
	"citipower": {
		Timezone:                     melLocation,
		ImportPeakDollarsPerKWH:      0.4036,
		ImportOffPeakDollarsPerKWH:   0.2321,
		ImportSolarSoakDollarsPerKWH: 0.1863,
		ExportPeakDollarsPerKWH:      0.1500,
		ExportOffPeakDollarsPerKWH:   0.0000,
	},
	"united_energy": {
		Timezone:                     melLocation,
		ImportPeakDollarsPerKWH:      0.4245,
		ImportOffPeakDollarsPerKWH:   0.2427,
		ImportSolarSoakDollarsPerKWH: 0.1938,
		ExportPeakDollarsPerKWH:      0.1500,
		ExportOffPeakDollarsPerKWH:   0.0000,
	},
	"powercor": {
		Timezone:                     melLocation,
		ImportPeakDollarsPerKWH:      0.4380,
		ImportOffPeakDollarsPerKWH:   0.2462,
		ImportSolarSoakDollarsPerKWH: 0.1938,
		ExportPeakDollarsPerKWH:      0.1500,
		ExportOffPeakDollarsPerKWH:   0.0000,
	},
	"jemena": {
		Timezone:                     melLocation,
		ImportPeakDollarsPerKWH:      0.3974,
		ImportOffPeakDollarsPerKWH:   0.2394,
		ImportSolarSoakDollarsPerKWH: 0.1982,
		ExportPeakDollarsPerKWH:      0.1500,
		ExportOffPeakDollarsPerKWH:   0.0000,
	},
	"ausnet": {
		Timezone:                     melLocation,
		ImportPeakDollarsPerKWH:      0.4982,
		ImportOffPeakDollarsPerKWH:   0.2477,
		ImportSolarSoakDollarsPerKWH: 0.1976,
		ExportPeakDollarsPerKWH:      0.1500,
		ExportOffPeakDollarsPerKWH:   0.0000,
	},
	"sapn": {
		Timezone:                     adlLocation,
		ImportPeakDollarsPerKWH:      0.5884,
		ImportOffPeakDollarsPerKWH:   0.3517,
		ImportSolarSoakDollarsPerKWH: 0.1966,
		ExportPeakDollarsPerKWH:      0.1500,
		ExportOffPeakDollarsPerKWH:   0.0000,
	},
}

func aglFlatExportPeriods(tz *time.Location, exportDollarsPerKWH float64, years []int) []types.UtilityFeesPeriod {
	var periods []types.UtilityFeesPeriod
	for _, year := range years {
		start := time.Date(year, time.January, 1, 0, 0, 0, 0, tz)
		end := time.Date(year+1, time.January, 1, 0, 0, 0, 0, tz)
		periods = append(periods, types.UtilityFeesPeriod{
			TimePeriod: types.TimePeriod{
				Start:       start,
				End:         end,
				LocationPtr: tz,
			},
			DollarsPerKWH:            exportDollarsPerKWH,
			SeparateGenerationCredit: true,
			Description:              "AGL Solar Feed-in Tariff",
		})
	}
	return periods
}

func aglEveningPeakExportPeriods(tz *time.Location, peakExportDollarsPerKWH, offPeakExportDollarsPerKWH float64, years []int, planLabel string) []types.UtilityFeesPeriod {
	var periods []types.UtilityFeesPeriod
	for _, year := range years {
		start := time.Date(year, time.January, 1, 0, 0, 0, 0, tz)
		end := time.Date(year+1, time.January, 1, 0, 0, 0, 0, tz)
		periods = append(periods,
			types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Start:       start,
					End:         end,
					LocationPtr: tz,
					Hours:       []types.UtilityHourPeriod{{HourStart: 17, HourEnd: 21}},
				},
				DollarsPerKWH:            peakExportDollarsPerKWH,
				SeparateGenerationCredit: true,
				Description:              fmt.Sprintf("AGL %s Evening Peak Export (5-9 PM)", planLabel),
			},
			types.UtilityFeesPeriod{
				TimePeriod: types.TimePeriod{
					Start:       start,
					End:         end,
					LocationPtr: tz,
					Hours: []types.UtilityHourPeriod{
						{HourStart: 0, HourEnd: 17},
						{HourStart: 21, HourEnd: 24},
					},
				},
				DollarsPerKWH:            offPeakExportDollarsPerKWH,
				SeparateGenerationCredit: true,
				Description:              fmt.Sprintf("AGL %s Off-Peak Export", planLabel),
			},
		)
	}
	return periods
}

func aglSmartSaverTOUPeriods(loc string, cfg aglSmartSaverConfig, years []int, evNightRate bool) []types.UtilityFeesPeriod {
	var periods []types.UtilityFeesPeriod
	evHour := types.UtilityHourPeriod{HourStart: 0, HourEnd: 6}

	for _, year := range years {
		switch loc {
		case "energex":
			hours := []touSimplifiedHoursAndDays{
				{
					Name:          "On-Peak",
					Hours:         []types.UtilityHourPeriod{{HourStart: 16, HourEnd: 21}},
					DollarsPerKWH: cfg.ImportPeakDollarsPerKWH,
					Description:   "AGL Energex Peak (4-9 PM)",
				},
				{
					Name:          "Off-Peak",
					Hours:         []types.UtilityHourPeriod{{HourStart: 11, HourEnd: 16}},
					DollarsPerKWH: cfg.ImportOffPeakDollarsPerKWH,
					Description:   "AGL Energex Off-Peak (11 AM-4 PM)",
				},
			}
			if evNightRate {
				hours = append(hours, touSimplifiedHoursAndDays{
					Name:          "EV Off-Peak",
					Hours:         []types.UtilityHourPeriod{evHour},
					DollarsPerKWH: aglNightSaverEVOffPeakDollarsPerKWH,
					Description:   "AGL Night Saver EV (12-6 AM)",
				})
			}
			periods = append(periods, buildPeriods(cfg.Timezone, []touSimplifiedPeriod{
				{
					Year:               year,
					MonthStart:         time.January,
					MonthEnd:           time.December,
					HoursAndDays:       hours,
					OtherName:          "Shoulder",
					OtherDollarsPerKWH: cfg.ImportShoulderDollarsPerKWH,
					OtherDescription:   "AGL Energex Shoulder",
				},
			})...)

		case "ausgrid":
			peakSeasonHours := []touSimplifiedHoursAndDays{
				{
					Name:          "On-Peak",
					Hours:         []types.UtilityHourPeriod{{HourStart: 15, HourEnd: 21}},
					DollarsPerKWH: cfg.ImportPeakDollarsPerKWH,
					Description:   "AGL Ausgrid Peak (3-9 PM)",
				},
			}
			var offSeasonHours []touSimplifiedHoursAndDays
			if evNightRate {
				evEntry := touSimplifiedHoursAndDays{
					Name:          "EV Off-Peak",
					Hours:         []types.UtilityHourPeriod{evHour},
					DollarsPerKWH: aglNightSaverEVOffPeakDollarsPerKWH,
					Description:   "AGL Night Saver EV (12-6 AM)",
				}
				peakSeasonHours = append(peakSeasonHours, evEntry)
				offSeasonHours = append(offSeasonHours, evEntry)
			}
			periods = append(periods, buildPeriods(cfg.Timezone, []touSimplifiedPeriod{
				{
					Year:               year,
					MonthStart:         time.November,
					MonthEnd:           time.March,
					HoursAndDays:       peakSeasonHours,
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: cfg.ImportOffPeakDollarsPerKWH,
					OtherDescription:   "AGL Ausgrid Off-Peak",
				},
				{
					Year:               year,
					MonthStart:         time.June,
					MonthEnd:           time.August,
					HoursAndDays:       peakSeasonHours,
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: cfg.ImportOffPeakDollarsPerKWH,
					OtherDescription:   "AGL Ausgrid Off-Peak",
				},
				{
					Year:               year,
					MonthStart:         time.April,
					MonthEnd:           time.May,
					HoursAndDays:       offSeasonHours,
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: cfg.ImportOffPeakDollarsPerKWH,
					OtherDescription:   "AGL Ausgrid Off-Peak",
				},
				{
					Year:               year,
					MonthStart:         time.September,
					MonthEnd:           time.October,
					HoursAndDays:       offSeasonHours,
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: cfg.ImportOffPeakDollarsPerKWH,
					OtherDescription:   "AGL Ausgrid Off-Peak",
				},
			})...)

		case "endeavour":
			weekdays := []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday}
			makeSeasonHours := func(peakDollars float64, seasonName string) []touSimplifiedHoursAndDays {
				hours := []touSimplifiedHoursAndDays{
					{
						Name:          "On-Peak",
						DaysOfTheWeek: weekdays,
						Hours:         []types.UtilityHourPeriod{{HourStart: 16, HourEnd: 20}},
						DollarsPerKWH: peakDollars,
						Description:   fmt.Sprintf("AGL Endeavour %s Peak (4-8 PM Weekdays)", seasonName),
					},
					{
						Name:          "Solar Soak",
						Hours:         []types.UtilityHourPeriod{{HourStart: 10, HourEnd: 14}},
						DollarsPerKWH: cfg.ImportShoulderDollarsPerKWH,
						Description:   "AGL Endeavour Solar Soak (10 AM-2 PM)",
					},
				}
				if evNightRate {
					hours = append(hours, touSimplifiedHoursAndDays{
						Name:          "EV Off-Peak",
						Hours:         []types.UtilityHourPeriod{evHour},
						DollarsPerKWH: aglNightSaverEVOffPeakDollarsPerKWH,
						Description:   "AGL Night Saver EV (12-6 AM)",
					})
				}
				return hours
			}
			periods = append(periods, buildPeriods(cfg.Timezone, []touSimplifiedPeriod{
				{
					Year:               year,
					MonthStart:         time.November,
					MonthEnd:           time.March,
					HoursAndDays:       makeSeasonHours(cfg.ImportPeakDollarsPerKWH, "High Season"),
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: cfg.ImportOffPeakDollarsPerKWH,
					OtherDescription:   "AGL Endeavour Off-Peak",
				},
				{
					Year:               year,
					MonthStart:         time.April,
					MonthEnd:           time.October,
					HoursAndDays:       makeSeasonHours(cfg.ImportLowSeasonPeakDollarsPerK, "Low Season"),
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: cfg.ImportOffPeakDollarsPerKWH,
					OtherDescription:   "AGL Endeavour Off-Peak",
				},
			})...)

		case "essential":
			hours := []touSimplifiedHoursAndDays{
				{
					Name:          "On-Peak",
					Hours:         []types.UtilityHourPeriod{{HourStart: 7, HourEnd: 10}, {HourStart: 15, HourEnd: 22}},
					DollarsPerKWH: cfg.ImportPeakDollarsPerKWH,
					Description:   "AGL Essential Peak (7-10 AM, 3-10 PM)",
				},
			}
			if evNightRate {
				hours = append(hours, touSimplifiedHoursAndDays{
					Name:          "EV Off-Peak",
					Hours:         []types.UtilityHourPeriod{evHour},
					DollarsPerKWH: aglNightSaverEVOffPeakDollarsPerKWH,
					Description:   "AGL Night Saver EV (12-6 AM)",
				})
			}
			periods = append(periods, buildPeriods(cfg.Timezone, []touSimplifiedPeriod{
				{
					Year:               year,
					MonthStart:         time.January,
					MonthEnd:           time.December,
					HoursAndDays:       hours,
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: cfg.ImportOffPeakDollarsPerKWH,
					OtherDescription:   "AGL Essential Off-Peak",
				},
			})...)

		case "citipower", "united_energy", "powercor", "jemena", "ausnet":
			hours := []touSimplifiedHoursAndDays{
				{
					Name:          "On-Peak",
					Hours:         []types.UtilityHourPeriod{{HourStart: 15, HourEnd: 21}},
					DollarsPerKWH: cfg.ImportPeakDollarsPerKWH,
					Description:   "AGL VIC Peak (3-9 PM)",
				},
			}
			if evNightRate {
				hours = append(hours, touSimplifiedHoursAndDays{
					Name:          "EV Off-Peak",
					Hours:         []types.UtilityHourPeriod{evHour},
					DollarsPerKWH: aglNightSaverEVOffPeakDollarsPerKWH,
					Description:   "AGL Night Saver EV (12-6 AM)",
				})
			}
			periods = append(periods, buildPeriods(cfg.Timezone, []touSimplifiedPeriod{
				{
					Year:               year,
					MonthStart:         time.January,
					MonthEnd:           time.December,
					HoursAndDays:       hours,
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: cfg.ImportOffPeakDollarsPerKWH,
					OtherDescription:   "AGL VIC Off-Peak",
				},
			})...)

		case "sapn":
			hours := []touSimplifiedHoursAndDays{
				{
					Name:          "On-Peak",
					Hours:         []types.UtilityHourPeriod{{HourStart: 6, HourEnd: 10}, {HourStart: 16, HourEnd: 24}},
					DollarsPerKWH: cfg.ImportPeakDollarsPerKWH,
					Description:   "AGL SA Peak (6-10 AM, 4 PM-12 AM)",
				},
				{
					Name:          "Shoulder",
					Hours:         []types.UtilityHourPeriod{{HourStart: 10, HourEnd: 16}},
					DollarsPerKWH: cfg.ImportShoulderDollarsPerKWH,
					Description:   "AGL SA Solar Sponge (10 AM-4 PM)",
				},
			}
			otherName := "Off-Peak"
			otherDollars := cfg.ImportOffPeakDollarsPerKWH
			otherDesc := "AGL SA Off-Peak (12-6 AM)"
			if evNightRate {
				otherName = "EV Off-Peak"
				otherDollars = aglNightSaverEVOffPeakDollarsPerKWH
				otherDesc = "AGL Night Saver EV (12-6 AM)"
			}
			periods = append(periods, buildPeriods(cfg.Timezone, []touSimplifiedPeriod{
				{
					Year:               year,
					MonthStart:         time.January,
					MonthEnd:           time.December,
					HoursAndDays:       hours,
					OtherName:          otherName,
					OtherDollarsPerKWH: otherDollars,
					OtherDescription:   otherDesc,
				},
			})...)
		}
	}

	return periods
}

func aglThreeForFreePeriods(loc string, cfg aglThreeForFreeConfig, years []int) []types.UtilityFeesPeriod {
	var periods []types.UtilityFeesPeriod
	for _, year := range years {
		switch loc {
		case "energex":
			periods = append(periods, buildPeriods(cfg.Timezone, []touSimplifiedPeriod{
				{
					Year:       year,
					MonthStart: time.January,
					MonthEnd:   time.December,
					HoursAndDays: []touSimplifiedHoursAndDays{
						{
							Name:          "Free",
							Hours:         []types.UtilityHourPeriod{{HourStart: 11, HourEnd: 14}},
							DollarsPerKWH: 0.0000,
							Description:   "AGL Three for Free Window (11 AM-2 PM)",
						},
						{
							Name:          "Off-Peak",
							Hours:         []types.UtilityHourPeriod{{HourStart: 14, HourEnd: 16}},
							DollarsPerKWH: cfg.ImportOffPeakDollarsPerKWH,
							Description:   "AGL Three for Free Solar Soak (2-4 PM)",
						},
						{
							Name:          "On-Peak",
							Hours:         []types.UtilityHourPeriod{{HourStart: 16, HourEnd: 21}},
							DollarsPerKWH: cfg.ImportPeakDollarsPerKWH,
							Description:   "AGL Three for Free Peak (4-9 PM)",
						},
					},
					OtherName:          "Shoulder",
					OtherDollarsPerKWH: cfg.ImportShoulderDollarsPerKWH,
					OtherDescription:   "AGL Three for Free Shoulder",
				},
			})...)

		case "ausgrid":
			peakSeason := []touSimplifiedHoursAndDays{
				{
					Name:          "Free",
					Hours:         []types.UtilityHourPeriod{{HourStart: 11, HourEnd: 14}},
					DollarsPerKWH: 0.0000,
					Description:   "AGL Three for Free Window (11 AM-2 PM)",
				},
				{
					Name:          "On-Peak",
					Hours:         []types.UtilityHourPeriod{{HourStart: 15, HourEnd: 21}},
					DollarsPerKWH: cfg.ImportPeakDollarsPerKWH,
					Description:   "AGL Three for Free Peak (3-9 PM)",
				},
			}
			offSeason := []touSimplifiedHoursAndDays{
				{
					Name:          "Free",
					Hours:         []types.UtilityHourPeriod{{HourStart: 11, HourEnd: 14}},
					DollarsPerKWH: 0.0000,
					Description:   "AGL Three for Free Window (11 AM-2 PM)",
				},
			}
			periods = append(periods, buildPeriods(cfg.Timezone, []touSimplifiedPeriod{
				{
					Year:               year,
					MonthStart:         time.November,
					MonthEnd:           time.March,
					HoursAndDays:       peakSeason,
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: cfg.ImportOffPeakDollarsPerKWH,
					OtherDescription:   "AGL Three for Free Off-Peak",
				},
				{
					Year:               year,
					MonthStart:         time.June,
					MonthEnd:           time.August,
					HoursAndDays:       peakSeason,
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: cfg.ImportOffPeakDollarsPerKWH,
					OtherDescription:   "AGL Three for Free Off-Peak",
				},
				{
					Year:               year,
					MonthStart:         time.April,
					MonthEnd:           time.May,
					HoursAndDays:       offSeason,
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: cfg.ImportOffPeakDollarsPerKWH,
					OtherDescription:   "AGL Three for Free Off-Peak",
				},
				{
					Year:               year,
					MonthStart:         time.September,
					MonthEnd:           time.October,
					HoursAndDays:       offSeason,
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: cfg.ImportOffPeakDollarsPerKWH,
					OtherDescription:   "AGL Three for Free Off-Peak",
				},
			})...)

		case "endeavour":
			weekdays := []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday}
			periods = append(periods, buildPeriods(cfg.Timezone, []touSimplifiedPeriod{
				{
					Year:       year,
					MonthStart: time.January,
					MonthEnd:   time.December,
					HoursAndDays: []touSimplifiedHoursAndDays{
						{
							Name:          "Solar Soak",
							Hours:         []types.UtilityHourPeriod{{HourStart: 10, HourEnd: 11}},
							DollarsPerKWH: cfg.ImportSolarSoakDollarsPerKWH,
							Description:   "AGL Three for Free Solar Soak (10-11 AM)",
						},
						{
							Name:          "Free",
							Hours:         []types.UtilityHourPeriod{{HourStart: 11, HourEnd: 14}},
							DollarsPerKWH: 0.0000,
							Description:   "AGL Three for Free Window (11 AM-2 PM)",
						},
						{
							Name:          "On-Peak",
							DaysOfTheWeek: weekdays,
							Hours:         []types.UtilityHourPeriod{{HourStart: 16, HourEnd: 20}},
							DollarsPerKWH: cfg.ImportPeakDollarsPerKWH,
							Description:   "AGL Three for Free Peak (4-8 PM Weekdays)",
						},
					},
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: cfg.ImportOffPeakDollarsPerKWH,
					OtherDescription:   "AGL Three for Free Off-Peak",
				},
			})...)

		case "essential":
			periods = append(periods, buildPeriods(cfg.Timezone, []touSimplifiedPeriod{
				{
					Year:       year,
					MonthStart: time.January,
					MonthEnd:   time.December,
					HoursAndDays: []touSimplifiedHoursAndDays{
						{
							Name:          "Free",
							Hours:         []types.UtilityHourPeriod{{HourStart: 11, HourEnd: 14}},
							DollarsPerKWH: 0.0000,
							Description:   "AGL Three for Free Window (11 AM-2 PM)",
						},
						{
							Name:          "On-Peak",
							Hours:         []types.UtilityHourPeriod{{HourStart: 7, HourEnd: 10}, {HourStart: 15, HourEnd: 22}},
							DollarsPerKWH: cfg.ImportPeakDollarsPerKWH,
							Description:   "AGL Three for Free Peak (7-10 AM, 3-10 PM)",
						},
					},
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: cfg.ImportOffPeakDollarsPerKWH,
					OtherDescription:   "AGL Three for Free Off-Peak",
				},
			})...)

		case "citipower", "united_energy", "powercor", "jemena", "ausnet":
			periods = append(periods, buildPeriods(cfg.Timezone, []touSimplifiedPeriod{
				{
					Year:       year,
					MonthStart: time.January,
					MonthEnd:   time.December,
					HoursAndDays: []touSimplifiedHoursAndDays{
						{
							Name:          "Free",
							Hours:         []types.UtilityHourPeriod{{HourStart: 11, HourEnd: 14}},
							DollarsPerKWH: 0.0000,
							Description:   "AGL Three for Free Window (11 AM-2 PM)",
						},
						{
							Name:          "Solar Soak",
							Hours:         []types.UtilityHourPeriod{{HourStart: 14, HourEnd: 16}},
							DollarsPerKWH: cfg.ImportSolarSoakDollarsPerKWH,
							Description:   "AGL Three for Free Solar Soak (2-4 PM)",
						},
						{
							Name:          "On-Peak",
							Hours:         []types.UtilityHourPeriod{{HourStart: 16, HourEnd: 21}},
							DollarsPerKWH: cfg.ImportPeakDollarsPerKWH,
							Description:   "AGL Three for Free Peak (4-9 PM)",
						},
					},
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: cfg.ImportOffPeakDollarsPerKWH,
					OtherDescription:   "AGL Three for Free Off-Peak",
				},
			})...)

		case "sapn":
			periods = append(periods, buildPeriods(cfg.Timezone, []touSimplifiedPeriod{
				{
					Year:       year,
					MonthStart: time.January,
					MonthEnd:   time.December,
					HoursAndDays: []touSimplifiedHoursAndDays{
						{
							Name:          "Solar Soak",
							Hours:         []types.UtilityHourPeriod{{HourStart: 10, HourEnd: 12}, {HourStart: 15, HourEnd: 16}},
							DollarsPerKWH: cfg.ImportSolarSoakDollarsPerKWH,
							Description:   "AGL Three for Free Solar Soak (10 AM-12 PM, 3-4 PM)",
						},
						{
							Name:          "Free",
							Hours:         []types.UtilityHourPeriod{{HourStart: 12, HourEnd: 15}},
							DollarsPerKWH: 0.0000,
							Description:   "AGL Three for Free Window (12-3 PM)",
						},
						{
							Name:          "On-Peak",
							Hours:         []types.UtilityHourPeriod{{HourStart: 6, HourEnd: 10}, {HourStart: 16, HourEnd: 24}},
							DollarsPerKWH: cfg.ImportPeakDollarsPerKWH,
							Description:   "AGL Three for Free Peak (6-10 AM, 4 PM-12 AM)",
						},
					},
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: cfg.ImportOffPeakDollarsPerKWH,
					OtherDescription:   "AGL Three for Free Off-Peak (12-6 AM)",
				},
			})...)
		}
	}

	periods = append(periods, aglEveningPeakExportPeriods(
		cfg.Timezone,
		cfg.ExportPeakDollarsPerKWH,
		cfg.ExportOffPeakDollarsPerKWH,
		years,
		"Three for Free",
	)...)
	return periods
}

func aglPeriods(plan string, options types.UtilityRateOptions, years []int) ([]types.UtilityFeesPeriod, error) {
	loc := options.Location
	if loc == "" {
		loc = "energex"
	}

	switch plan {
	case "agl_night_saver_ev_single":
		cfg, ok := aglSmartSaverConfigs[loc]
		if !ok {
			return nil, fmt.Errorf("unsupported location %q for plan %s", loc, plan)
		}
		var periods []types.UtilityFeesPeriod
		for _, year := range years {
			periods = append(periods, buildPeriods(cfg.Timezone, []touSimplifiedPeriod{
				{
					Year:       year,
					MonthStart: time.January,
					MonthEnd:   time.December,
					HoursAndDays: []touSimplifiedHoursAndDays{
						{
							Name:          "EV Off-Peak",
							Hours:         []types.UtilityHourPeriod{{HourStart: 0, HourEnd: 6}},
							DollarsPerKWH: aglNightSaverEVOffPeakDollarsPerKWH,
							Description:   "AGL Night Saver EV (12-6 AM)",
						},
					},
					OtherName:          "General Usage",
					OtherDollarsPerKWH: cfg.ImportSingleDollarsPerKWH,
					OtherDescription:   "AGL Night Saver EV General Usage",
				},
			})...)
		}
		periods = append(periods, aglFlatExportPeriods(cfg.Timezone, cfg.ExportFlatDollarsPerKWH, years)...)
		return periods, nil

	case "agl_night_saver_ev_tou":
		cfg, ok := aglSmartSaverConfigs[loc]
		if !ok {
			return nil, fmt.Errorf("unsupported location %q for plan %s", loc, plan)
		}
		periods := aglSmartSaverTOUPeriods(loc, cfg, years, true)
		periods = append(periods, aglFlatExportPeriods(cfg.Timezone, cfg.ExportFlatDollarsPerKWH, years)...)
		return periods, nil

	case "agl_three_for_free":
		cfg, ok := aglThreeForFreeConfigs[loc]
		if !ok {
			return nil, fmt.Errorf("unsupported location %q for plan %s", loc, plan)
		}
		return aglThreeForFreePeriods(loc, cfg, years), nil

	case "agl_battery_rewards_single":
		cfg, ok := aglSmartSaverConfigs[loc]
		if !ok {
			return nil, fmt.Errorf("unsupported location %q for plan %s", loc, plan)
		}
		var periods []types.UtilityFeesPeriod
		for _, year := range years {
			periods = append(periods, buildPeriods(cfg.Timezone, []touSimplifiedPeriod{
				{
					Year:               year,
					MonthStart:         time.January,
					MonthEnd:           time.December,
					OtherName:          "General Usage",
					OtherDollarsPerKWH: cfg.ImportSingleDollarsPerKWH,
					OtherDescription:   "AGL Battery Rewards General Usage",
				},
			})...)
		}
		periods = append(periods, aglEveningPeakExportPeriods(
			cfg.Timezone,
			cfg.ExportBatteryPeakDollarsPerKWH,
			cfg.ExportFlatDollarsPerKWH,
			years,
			"Battery Rewards",
		)...)
		return periods, nil

	case "agl_battery_rewards_tou":
		cfg, ok := aglSmartSaverConfigs[loc]
		if !ok {
			return nil, fmt.Errorf("unsupported location %q for plan %s", loc, plan)
		}
		periods := aglSmartSaverTOUPeriods(loc, cfg, years, false)
		periods = append(periods, aglEveningPeakExportPeriods(
			cfg.Timezone,
			cfg.ExportBatteryPeakDollarsPerKWH,
			cfg.ExportFlatDollarsPerKWH,
			years,
			"Battery Rewards",
		)...)
		return periods, nil

	default:
		return nil, fmt.Errorf("unsupported plan: %s", plan)
	}
}

// aglUtilityInfo returns metadata for AGL Australia.
func aglUtilityInfo() types.UtilityProviderInfo {
	aglOptions := []types.UtilityRateOption{
		{
			Field:       "location",
			Name:        "Location",
			Type:        types.UtilityOptionTypeSelect,
			Description: "Select your distribution network / location.",
			Choices: []types.UtilityOptionChoice{
				{Value: "energex", Name: "Brisbane, Gold Coast & Sunshine Coast"},
				{Value: "citipower", Name: "Melbourne CBD & Inner Suburbs"},
				{Value: "united_energy", Name: "Melbourne Southern Suburbs & Mornington"},
				{Value: "powercor", Name: "Melbourne West, Geelong & Western VIC"},
				{Value: "ausgrid", Name: "Sydney Metro & Central Coast"},
				{Value: "endeavour", Name: "Western Sydney & South Coast"},
				{Value: "essential", Name: "Regional NSW (Essential Energy)"},
				{Value: "ausnet", Name: "Victoria East & North (AusNet)"},
				{Value: "jemena", Name: "Melbourne Northern & Western Suburbs"},
				{Value: "sapn", Name: "Adelaide & South Australia (SA Power Networks)"},
			},
			Default: "energex",
		},
	}

	return types.UtilityProviderInfo{
		ID:   "agl",
		Name: "AGL",
		Rates: []types.UtilityRateInfo{
			{
				ID:      "agl_night_saver_ev_single",
				Name:    "Night Saver EV (Single Rate)",
				Options: aglOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return aglPeriods("agl_night_saver_ev_single", opts, []int{2026, 2027})
				},
			},
			{
				ID:      "agl_night_saver_ev_tou",
				Name:    "Night Saver EV (Time of Use)",
				Options: aglOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return aglPeriods("agl_night_saver_ev_tou", opts, []int{2026, 2027})
				},
			},
			{
				ID:      "agl_three_for_free",
				Name:    "Three for Free",
				Options: aglOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return aglPeriods("agl_three_for_free", opts, []int{2026, 2027})
				},
			},
			{
				ID:      "agl_battery_rewards_single",
				Name:    "Battery Rewards (Single Rate)",
				Options: aglOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return aglPeriods("agl_battery_rewards_single", opts, []int{2026, 2027})
				},
			},
			{
				ID:      "agl_battery_rewards_tou",
				Name:    "Battery Rewards (Time of Use)",
				Options: aglOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return aglPeriods("agl_battery_rewards_tou", opts, []int{2026, 2027})
				},
			},
		},
	}
}
