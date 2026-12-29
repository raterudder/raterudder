package utility

// Tariff Audit Metadata
// - Provider(s): pacific_power (Pacific Power)
// - Official Sources:
//   - Oregon Price Summary: https://www.pacificpower.net/content/dam/pcorp/documents/en/pacificpower/rates-regulation/oregon/tariffs/Oregon_Price_Summary.pdf
//   - Washington Price Summary: https://www.pacificpower.net/content/dam/pcorp/documents/en/pacificpower/rates-regulation/washington/WA_Price_Summary.pdf
//   - California Schedule D (Residential Service): https://www.pacificpower.net/content/dam/pcorp/documents/en/pacificpower/rates-regulation/california/rates/D_Residential_Service.pdf
//   - California Schedule DT (Residential Service Optional Time-of-Use): https://www.pacificpower.net/content/dam/pcorp/documents/en/pacificpower/rates-regulation/california/rates/DT_Residential_Service_Optional_Time-of-Use.pdf
//   - California Schedule NB-136 (Net Billing Service): https://www.pacificpower.net/content/dam/pcorp/documents/en/pacificpower/rates-regulation/california/rates/NB-136_Net_Billing_Service.pdf
// - Effective Window: 2026-01-01 through 2027-12-31
// - Revision Cadence: Annual / Periodic (OR Jan 1 TAM/RAC/GRC; WA Jan 1 / Periodic PCAM/GRC; CA Jan 1 ECAC/GHG & Jan 12, 2027 S-98 sunset)
// - Next Audit Due: 2027-01-15 (Verify Jan 2027 OR/WA/CA tariff updates and confirm Jan 12, 2027 CA S-98 sunset)
// - Last Verified: 2026-12-07
// - Modeling Notes: Models Oregon Schedule 4 Tier 1 (<=2,000 kWh/mo) flat and Schedule 4 + Schedule 201 daily TOU with Schedule 135 1:1 net metering; Washington Schedule 16 flat and Schedule 19 daily TOU Pilot with Schedule 135 1:1 net metering; California Schedule D Baseline and Schedule DT daily TOU with the 2027-01-12 S-98 sunset step and Schedule NB-136 (`nb_136`, default) TOU export credits or legacy NEM-35 (`net`) 1:1 net metering. Excludes fixed monthly customer fees, closed Oregon Schedule 210, and riders below 1% or $0.0025/kWh.

import (
	"time"

	"github.com/raterudder/raterudder/pkg/types"
)

const (
	// Oregon volumetric rates ($/kWh).
	pacificPowerORSchedule4FlatDollarsPerKWH      = 0.14240
	pacificPowerORSchedule201PeakDollarsPerKWH    = 0.28724
	pacificPowerORSchedule201OffPeakDollarsPerKWH = 0.10393

	// Washington volumetric rates ($/kWh).
	pacificPowerWASchedule16FlatDollarsPerKWH    = 0.12114
	pacificPowerWASchedule19PeakDollarsPerKWH    = 0.15174
	pacificPowerWASchedule19OffPeakDollarsPerKWH = 0.09869

	// California volumetric rates ($/kWh) before and after the 2027-01-12 S-98 sunset.
	pacificPowerCAScheduleDPreSunsetDollarsPerKWH          = 0.20216
	pacificPowerCAScheduleDPostSunsetDollarsPerKWH         = 0.19192
	pacificPowerCAScheduleDTPreSunsetPeakDollarsPerKWH     = 0.27116
	pacificPowerCAScheduleDTPreSunsetOffPeakDollarsPerKWH  = 0.18469
	pacificPowerCAScheduleDTPostSunsetPeakDollarsPerKWH    = 0.26092
	pacificPowerCAScheduleDTPostSunsetOffPeakDollarsPerKWH = 0.17445

	// California Schedule NB-136 export credit rates ($/kWh).
	pacificPowerCANB136PeakExportDollarsPerKWH    = 0.09492
	pacificPowerCANB136OffPeakExportDollarsPerKWH = 0.07007
)

func clipPacificPowerPeriods(periods []types.UtilityFeesPeriod, windowStart, windowEnd time.Time) []types.UtilityFeesPeriod {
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

func pacificPowerORFlatPeriods(year int) []types.UtilityFeesPeriod {
	// Oregon Schedule 4 Tier 1 (<=2,000 kWh/mo) flat residential service with Schedule 135 1:1 net metering.
	return buildPeriods(ptLocation, []touSimplifiedPeriod{
		{
			Year:       year,
			MonthStart: time.January,
			MonthEnd:   time.December,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					DollarsPerKWH: pacificPowerORSchedule4FlatDollarsPerKWH,
					Description:   "Oregon Residential Service (Schedule 4)",
				},
			},
		},
	})
}

func pacificPowerORTOUPeriods(year int) []types.UtilityFeesPeriod {
	// Oregon Schedule 4 + Schedule 201 TOU: On-Peak 17:00-21:00 PT daily (all days, incl. weekends & holidays).
	return buildPeriods(ptLocation, []touSimplifiedPeriod{
		{
			Year:       year,
			MonthStart: time.January,
			MonthEnd:   time.December,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Name:          "On-Peak",
					Hours:         []types.UtilityHourPeriod{{HourStart: 17, HourEnd: 21}},
					DollarsPerKWH: pacificPowerORSchedule201PeakDollarsPerKWH,
					Description:   "Oregon Schedule 201 TOU On-Peak",
				},
			},
			OtherName:          "Off-Peak",
			OtherDollarsPerKWH: pacificPowerORSchedule201OffPeakDollarsPerKWH,
			OtherDescription:   "Oregon Schedule 201 TOU Off-Peak",
		},
	})
}

func pacificPowerWAFlatPeriods(year int) []types.UtilityFeesPeriod {
	// Washington Schedule 16 flat residential service with Schedule 135 1:1 net metering.
	return buildPeriods(ptLocation, []touSimplifiedPeriod{
		{
			Year:       year,
			MonthStart: time.January,
			MonthEnd:   time.December,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					DollarsPerKWH: pacificPowerWASchedule16FlatDollarsPerKWH,
					Description:   "Washington Residential Service (Schedule 16)",
				},
			},
		},
	})
}

func pacificPowerWATOUPeriods(year int) []types.UtilityFeesPeriod {
	// Washington Schedule 19 TOU Pilot (all days, incl. weekends & holidays):
	// - Summer (Jun-Sep): On-Peak 14:00-22:00 PT
	// - Winter (Oct-May): On-Peak 06:00-08:00 & 16:00-22:00 PT
	winterPeakHours := []types.UtilityHourPeriod{
		{HourStart: 6, HourEnd: 8},
		{HourStart: 16, HourEnd: 22},
	}

	return buildPeriods(ptLocation, []touSimplifiedPeriod{
		{
			Year:       year,
			MonthStart: time.June,
			MonthEnd:   time.September,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Name:          "On-Peak",
					Hours:         []types.UtilityHourPeriod{{HourStart: 14, HourEnd: 22}},
					DollarsPerKWH: pacificPowerWASchedule19PeakDollarsPerKWH,
					Description:   "Washington Summer Schedule 19 TOU On-Peak",
				},
			},
			OtherName:          "Off-Peak",
			OtherDollarsPerKWH: pacificPowerWASchedule19OffPeakDollarsPerKWH,
			OtherDescription:   "Washington Summer Schedule 19 TOU Off-Peak",
		},
		{
			Year:       year,
			MonthStart: time.October,
			MonthEnd:   time.May,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Name:          "On-Peak",
					Hours:         winterPeakHours,
					DollarsPerKWH: pacificPowerWASchedule19PeakDollarsPerKWH,
					Description:   "Washington Winter Schedule 19 TOU On-Peak",
				},
			},
			OtherName:          "Off-Peak",
			OtherDollarsPerKWH: pacificPowerWASchedule19OffPeakDollarsPerKWH,
			OtherDescription:   "Washington Winter Schedule 19 TOU Off-Peak",
		},
	})
}

type pacificPowerCAWindow struct {
	start                   time.Time
	end                     time.Time
	flatDollarsPerKWH       float64
	touPeakDollarsPerKWH    float64
	touOffPeakDollarsPerKWH float64
}

func pacificPowerCAWindowsForYear(year int) []pacificPowerCAWindow {
	if year == 2027 {
		jan1 := time.Date(2027, time.January, 1, 0, 0, 0, 0, ptLocation)
		jan12 := time.Date(2027, time.January, 12, 0, 0, 0, 0, ptLocation)
		nextJan1 := time.Date(2028, time.January, 1, 0, 0, 0, 0, ptLocation)

		return []pacificPowerCAWindow{
			{
				start:                   jan1,
				end:                     jan12,
				flatDollarsPerKWH:       pacificPowerCAScheduleDPreSunsetDollarsPerKWH,
				touPeakDollarsPerKWH:    pacificPowerCAScheduleDTPreSunsetPeakDollarsPerKWH,
				touOffPeakDollarsPerKWH: pacificPowerCAScheduleDTPreSunsetOffPeakDollarsPerKWH,
			},
			{
				start:                   jan12,
				end:                     nextJan1,
				flatDollarsPerKWH:       pacificPowerCAScheduleDPostSunsetDollarsPerKWH,
				touPeakDollarsPerKWH:    pacificPowerCAScheduleDTPostSunsetPeakDollarsPerKWH,
				touOffPeakDollarsPerKWH: pacificPowerCAScheduleDTPostSunsetOffPeakDollarsPerKWH,
			},
		}
	}

	if year < 2027 {
		return []pacificPowerCAWindow{
			{
				flatDollarsPerKWH:       pacificPowerCAScheduleDPreSunsetDollarsPerKWH,
				touPeakDollarsPerKWH:    pacificPowerCAScheduleDTPreSunsetPeakDollarsPerKWH,
				touOffPeakDollarsPerKWH: pacificPowerCAScheduleDTPreSunsetOffPeakDollarsPerKWH,
			},
		}
	}

	return []pacificPowerCAWindow{
		{
			flatDollarsPerKWH:       pacificPowerCAScheduleDPostSunsetDollarsPerKWH,
			touPeakDollarsPerKWH:    pacificPowerCAScheduleDTPostSunsetPeakDollarsPerKWH,
			touOffPeakDollarsPerKWH: pacificPowerCAScheduleDTPostSunsetOffPeakDollarsPerKWH,
		},
	}
}

func pacificPowerCANB136ExportPeriods(year int) []types.UtilityFeesPeriod {
	// California Schedule NB-136 Net Billing Service export credits (daily):
	// On-Peak (17:00-21:00 PT) $0.09492/kWh, Off-Peak $0.07007/kWh.
	return buildPeriods(ptLocation, []touSimplifiedPeriod{
		{
			Year:                         year,
			MonthStart:                   time.January,
			MonthEnd:                     time.December,
			OnlySeparateGenerationCredit: true,
			HoursAndDays: []touSimplifiedHoursAndDays{
				{
					Hours:                         []types.UtilityHourPeriod{{HourStart: 17, HourEnd: 21}},
					GenerationCreditDollarsPerKWH: pacificPowerCANB136PeakExportDollarsPerKWH,
					Description:                   "California NB-136 On-Peak Export Credit",
				},
			},
			OtherGenerationCreditDollarsPerKWH: pacificPowerCANB136OffPeakExportDollarsPerKWH,
			OtherDescription:                   "California NB-136 Off-Peak Export Credit",
		},
	})
}

func pacificPowerCAFlatPeriods(year int, isNB136 bool) []types.UtilityFeesPeriod {
	var periods []types.UtilityFeesPeriod
	for _, w := range pacificPowerCAWindowsForYear(year) {
		raw := buildPeriods(ptLocation, []touSimplifiedPeriod{
			{
				Year:       year,
				MonthStart: time.January,
				MonthEnd:   time.December,
				HoursAndDays: []touSimplifiedHoursAndDays{
					{
						DollarsPerKWH: w.flatDollarsPerKWH,
						Description:   "California Residential Service (Schedule D)",
					},
				},
			},
		})
		periods = append(periods, clipPacificPowerPeriods(raw, w.start, w.end)...)
	}

	if isNB136 {
		periods = append(periods, pacificPowerCANB136ExportPeriods(year)...)
	}
	return periods
}

func pacificPowerCATOUPeriods(year int, isNB136 bool) []types.UtilityFeesPeriod {
	var periods []types.UtilityFeesPeriod
	for _, w := range pacificPowerCAWindowsForYear(year) {
		raw := buildPeriods(ptLocation, []touSimplifiedPeriod{
			{
				Year:       year,
				MonthStart: time.January,
				MonthEnd:   time.December,
				HoursAndDays: []touSimplifiedHoursAndDays{
					{
						Name:          "On-Peak",
						Hours:         []types.UtilityHourPeriod{{HourStart: 17, HourEnd: 21}},
						DollarsPerKWH: w.touPeakDollarsPerKWH,
						Description:   "California Schedule DT TOU On-Peak",
					},
				},
				OtherName:          "Off-Peak",
				OtherDollarsPerKWH: w.touOffPeakDollarsPerKWH,
				OtherDescription:   "California Schedule DT TOU Off-Peak",
			},
		})
		periods = append(periods, clipPacificPowerPeriods(raw, w.start, w.end)...)
	}

	if isNB136 {
		periods = append(periods, pacificPowerCANB136ExportPeriods(year)...)
	}
	return periods
}

func pacificPowerPeriods(plan string, options types.UtilityRateOptions, years []int) []types.UtilityFeesPeriod {
	var periods []types.UtilityFeesPeriod
	isCANB136 := options.NetMeteringScheme == "" || options.NetMeteringScheme == "nb_136"

	for _, year := range years {
		switch plan {
		case "pacific_power_or_4":
			periods = append(periods, pacificPowerORFlatPeriods(year)...)
		case "pacific_power_or_4_tou":
			periods = append(periods, pacificPowerORTOUPeriods(year)...)
		case "pacific_power_wa_16":
			periods = append(periods, pacificPowerWAFlatPeriods(year)...)
		case "pacific_power_wa_19_tou":
			periods = append(periods, pacificPowerWATOUPeriods(year)...)
		case "pacific_power_ca_d":
			periods = append(periods, pacificPowerCAFlatPeriods(year, isCANB136)...)
		case "pacific_power_ca_dt":
			periods = append(periods, pacificPowerCATOUPeriods(year, isCANB136)...)
		}
	}
	return periods
}

func pacificPowerUtilityInfo() types.UtilityProviderInfo {
	caExportOptions := []types.UtilityRateOption{
		{
			Field:       "netMeteringScheme",
			Name:        "Net Metering / Export Scheme",
			Type:        types.UtilityOptionTypeSelect,
			Description: "Select your net metering or net billing program.",
			Choices: []types.UtilityOptionChoice{
				{Value: "nb_136", Name: "Net Billing (Schedule NB-136)"},
				{Value: "net", Name: "Net Metering (Legacy NEM-35)"},
			},
			Default: "nb_136",
		},
	}

	return types.UtilityProviderInfo{
		ID:   "pacific_power",
		Name: "Pacific Power",
		Rates: []types.UtilityRateInfo{
			{
				ID:   "pacific_power_or_4",
				Name: "Oregon Residential Service (Schedule 4)",
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return pacificPowerPeriods("pacific_power_or_4", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "pacific_power_or_4_tou",
				Name: "Oregon Residential Service Time-of-Use (Schedule 4 + Schedule 201)",
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return pacificPowerPeriods("pacific_power_or_4_tou", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "pacific_power_wa_16",
				Name: "Washington Residential Service (Schedule 16)",
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return pacificPowerPeriods("pacific_power_wa_16", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:   "pacific_power_wa_19_tou",
				Name: "Washington Residential Service Time-of-Use Pilot (Schedule 19)",
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return pacificPowerPeriods("pacific_power_wa_19_tou", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "pacific_power_ca_d",
				Name:    "California Residential Service (Schedule D)",
				Options: caExportOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return pacificPowerPeriods("pacific_power_ca_d", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "pacific_power_ca_dt",
				Name:    "California Optional Time-of-Use Residential Service (Schedule DT)",
				Options: caExportOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return pacificPowerPeriods("pacific_power_ca_dt", opts, []int{2026, 2027}), nil
				},
			},
		},
	}
}
