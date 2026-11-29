package main

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/raterudder/raterudder/pkg/types"
)

type settingOverrides struct {
	minSOC              string
	periodMinSOC        string
	exportMargin        string
	arbitrageDiff       string
	gridCharge          string
	gridExportBatteries string
	gridExportSolar     string
	optimizationProfile string
	evStandby           string
	manageTOU           string
	homeLoadStrategy    string
}

func (o settingOverrides) apply(settings *types.Settings) ([]string, error) {
	var applied []string

	if o.minSOC != "" {
		val, err := strconv.ParseFloat(o.minSOC, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid --min-soc value %q: %w", o.minSOC, err)
		}
		settings.MinBatterySOC = val
		applied = append(applied, fmt.Sprintf("MinBatterySOC=%.1f%%", val))
	}

	if o.periodMinSOC != "" {
		for _, pair := range strings.Split(o.periodMinSOC, ",") {
			pair = strings.TrimSpace(pair)
			if pair == "" {
				continue
			}
			kv := strings.SplitN(pair, "=", 2)
			if len(kv) != 2 {
				return nil, fmt.Errorf("invalid --period-min-soc entry %q (expected Name=SOC)", pair)
			}
			pName := strings.TrimSpace(kv[0])
			val, err := strconv.ParseFloat(strings.TrimSpace(kv[1]), 64)
			if err != nil {
				return nil, fmt.Errorf("invalid --period-min-soc entry %q: %w", pair, err)
			}
			matched := false
			for i := range settings.MinBatterySOCPeriods {
				if strings.EqualFold(settings.MinBatterySOCPeriods[i].UtilityPeriodName, pName) {
					settings.MinBatterySOCPeriods[i].MinBatterySOC = val
					matched = true
				}
			}
			if !matched {
				settings.MinBatterySOCPeriods = append(settings.MinBatterySOCPeriods, types.MinBatterySOCPeriod{
					UtilityPeriodName: pName,
					MinBatterySOC:     val,
				})
			}
			applied = append(applied, fmt.Sprintf("PeriodMinSOC[%s]=%.1f%%", pName, val))
		}
	}

	if o.exportMargin != "" {
		val, err := strconv.ParseFloat(o.exportMargin, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid --export-margin value %q: %w", o.exportMargin, err)
		}
		settings.MinBatteryExportDifferenceDollarsPerKWH = val
		applied = append(applied, fmt.Sprintf("ExportMargin=$%.4f", val))
	}

	if o.arbitrageDiff != "" {
		val, err := strconv.ParseFloat(o.arbitrageDiff, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid --arbitrage-diff value %q: %w", o.arbitrageDiff, err)
		}
		settings.MinArbitrageDifferenceDollarsPerKWH = val
		applied = append(applied, fmt.Sprintf("ArbitrageDiff=$%.4f", val))
	}

	if o.gridCharge != "" {
		b, err := strconv.ParseBool(o.gridCharge)
		if err != nil {
			return nil, fmt.Errorf("invalid --grid-charge value %q: %w", o.gridCharge, err)
		}
		settings.GridChargeBatteries = b
		applied = append(applied, fmt.Sprintf("GridChargeBatteries=%v", b))
	}

	if o.gridExportBatteries != "" {
		b, err := strconv.ParseBool(o.gridExportBatteries)
		if err != nil {
			return nil, fmt.Errorf("invalid --grid-export-batteries value %q: %w", o.gridExportBatteries, err)
		}
		settings.GridExportBatteries = b
		applied = append(applied, fmt.Sprintf("GridExportBatteries=%v", b))
	}

	if o.gridExportSolar != "" {
		b, err := strconv.ParseBool(o.gridExportSolar)
		if err != nil {
			return nil, fmt.Errorf("invalid --grid-export-solar value %q: %w", o.gridExportSolar, err)
		}
		settings.GridExportSolar = b
		applied = append(applied, fmt.Sprintf("GridExportSolar=%v", b))
	}

	if o.optimizationProfile != "" {
		profile := strings.ToLower(strings.TrimSpace(o.optimizationProfile))
		switch profile {
		case "conservative", "balanced", "aggressive":
			settings.OptimizationProfile = profile
			applied = append(applied, fmt.Sprintf("OptimizationProfile=%s", profile))
		default:
			return nil, fmt.Errorf("invalid --optimization-profile %q (expected conservative, balanced, or aggressive)", o.optimizationProfile)
		}
	}

	if o.evStandby != "" {
		b, err := strconv.ParseBool(o.evStandby)
		if err != nil {
			return nil, fmt.Errorf("invalid --ev-standby value %q: %w", o.evStandby, err)
		}
		settings.EVChargingStandby = b
		applied = append(applied, fmt.Sprintf("EVChargingStandby=%v", b))
	}

	if o.manageTOU != "" {
		b, err := strconv.ParseBool(o.manageTOU)
		if err != nil {
			return nil, fmt.Errorf("invalid --manage-tou value %q: %w", o.manageTOU, err)
		}
		settings.ManageTOUSchedules = b
		applied = append(applied, fmt.Sprintf("ManageTOUSchedules=%v", b))
	}

	if o.homeLoadStrategy != "" {
		strat := strings.ToLower(strings.TrimSpace(o.homeLoadStrategy))
		switch strat {
		case "default", "conservative":
			settings.HomeLoadPredictionStrategy = strat
			applied = append(applied, fmt.Sprintf("HomeLoadPredictionStrategy=%s", strat))
		default:
			return nil, fmt.Errorf("invalid --home-load-strategy %q (expected default or conservative)", o.homeLoadStrategy)
		}
	}

	return applied, nil
}
