package sitedebug

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
)

// FormatBatteryMode returns a human-readable label for a types.BatteryMode.
func FormatBatteryMode(mode types.BatteryMode) string {
	switch mode {
	case types.BatteryModeNoChange:
		return "NoChange"
	case types.BatteryModeStandby:
		return "Standby"
	case types.BatteryModeChargeAny:
		return "ChargeAny"
	case types.BatteryModeLoad:
		return "Load"
	case types.BatteryModeExport:
		return "Export"
	default:
		return fmt.Sprintf("Mode(%d)", mode)
	}
}

// FormatSolarMode returns a human-readable label for a types.SolarMode.
func FormatSolarMode(mode types.SolarMode) string {
	switch mode {
	case types.SolarModeNoChange:
		return "NoChange"
	case types.SolarModeNoExport:
		return "NoExport"
	case types.SolarModeAny:
		return "Any"
	case types.SolarModeExport:
		return "Export"
	default:
		return fmt.Sprintf("Solar(%d)", mode)
	}
}

// FormatActionFlags returns a compact status badge string for an action.
// Markers: P=Paused, F=Fault, !=Failed, D=DryRun, V=VPPActive, H=Heating, C=Cold/UnderTemp.
func FormatActionFlags(a types.Action) string {
	var b strings.Builder
	if a.Paused {
		b.WriteByte('P')
	}
	if a.Fault {
		b.WriteByte('F')
	}
	if a.Failed {
		b.WriteByte('!')
	}
	if a.DryRun {
		b.WriteByte('D')
	}
	if a.SystemStatus.VPPActive || a.Reason == types.ActionReasonVPPActive {
		b.WriteByte('V')
	}
	if a.SystemStatus.BatteryHeating {
		b.WriteByte('H')
	}
	if a.SystemStatus.BatteryUnderTemp {
		b.WriteByte('C')
	}
	if b.Len() == 0 {
		return "-"
	}
	return b.String()
}

// FormatSettings writes a comprehensive, backend-accurate summary of site settings
// and evaluated feature flags to w.
func FormatSettings(
	w io.Writer,
	siteID string,
	res SiteSettingsResult,
	features map[string]bool,
	featureRelease string,
	loc *time.Location,
) {
	s := res.Settings
	if loc == nil {
		loc = time.UTC
	}

	updatedStr := "-"
	if !res.UpdatedAt.IsZero() {
		updatedStr = res.UpdatedAt.In(loc).Format("2006-01-02 15:04:05 MST")
	}

	versionStr := fmt.Sprintf("%d", res.OriginalVersion)
	if res.Migrated {
		versionStr = fmt.Sprintf("%d -> %d (migrated in-memory)", res.OriginalVersion, res.MigratedVersion)
	}

	_, _ = fmt.Fprintf(w, "=== SITE SETTINGS (%s) ===\n", siteID)
	_, _ = fmt.Fprintf(w, "Version:         %s (Last Updated: %s)\n", versionStr, updatedStr)
	_, _ = fmt.Fprintf(w, "Release:         %s | UpdateGroup: %d | Timezone: %s\n", s.Release, s.UpdateGroup, loc.String())
	_, _ = fmt.Fprintf(w, "Automation:      Paused=%v, DryRun=%v\n", s.Pause, s.DryRun)
	_, _ = fmt.Fprintf(w, "ESS Provider:    %s\n", s.ESS)
	if s.ESSAuthStatus.ConsecutiveFailures > 0 || s.ESSAuthStatus.ConsecutiveSetFailures > 0 || s.ESSAuthStatus.ConsecutiveUserFailures > 0 {
		lastAttempt := "-"
		if !s.ESSAuthStatus.LastAttempt.IsZero() {
			lastAttempt = s.ESSAuthStatus.LastAttempt.In(loc).Format("2006-01-02 15:04:05 MST")
		}
		_, _ = fmt.Fprintf(w, "ESS Auth Status: Failures=%d, SetFailures=%d, UserFailures=%d, LastAttempt=%s\n",
			s.ESSAuthStatus.ConsecutiveFailures,
			s.ESSAuthStatus.ConsecutiveSetFailures,
			s.ESSAuthStatus.ConsecutiveUserFailures,
			lastAttempt,
		)
	}

	_, _ = fmt.Fprintf(w, "Utility:         %s (Rate: %s)\n", s.UtilityProvider, s.UtilityRate)
	if opts := formatUtilityRateOptions(s.UtilityRateOptions); opts != "" {
		_, _ = fmt.Fprintf(w, "Utility Options: %s\n", opts)
	}
	if s.SolarNetMeteringCreditsValue != "" {
		_, _ = fmt.Fprintf(w, "NEM Credit Val:  %s\n", s.SolarNetMeteringCreditsValue)
	}
	if s.Location != nil {
		_, _ = fmt.Fprintf(w, "Location:        TZ=%s, Country=%s, Postal=%s, Lat=%.2f, Lon=%.2f\n",
			s.ESSTimeZone, s.Location.CountryCode, s.Location.PostalCode, s.Location.Latitude, s.Location.Longitude)
	} else if s.ESSTimeZone != "" {
		_, _ = fmt.Fprintf(w, "ESS TimeZone:    %s\n", s.ESSTimeZone)
	}

	_, _ = fmt.Fprintf(w, "Grid Settings:   Custom=%v, ChargeBatteries=%v, ExportBatteries=%v, ExportSolar=%v, ManageTOU=%v\n",
		s.CustomGridSettings, s.GridChargeBatteries, s.GridExportBatteries, s.GridExportSolar, s.ManageTOUSchedules)
	_, _ = fmt.Fprintf(w, "Min Battery SOC: %.1f%%\n", s.MinBatterySOC)
	if len(s.MinBatterySOCPeriods) > 0 {
		_, _ = fmt.Fprintf(w, "Min SOC Periods: %s\n", FormatMinBatterySOCPeriods(s.MinBatterySOCPeriods))
	}
	_, _ = fmt.Fprintf(w, "Thresholds:      MinArbitrageDiff=$%.4f/kWh, MinExportDiff=$%.4f/kWh\n",
		s.MinArbitrageDifferenceDollarsPerKWH, s.MinBatteryExportDifferenceDollarsPerKWH)
	_, _ = fmt.Fprintf(w, "EV Standby:      %v | Load Strategy: %s\n", s.EVChargingStandby, s.HomeLoadPredictionStrategy)

	profile := s.OptimizationProfile
	if profile == "" {
		profile = "balanced (default)"
	}
	opt := s.GetOptimizationParams()
	_, _ = fmt.Fprintf(w, "Optimization:    Profile=%s (Eff=%.0f%%, ReserveBuf=%.0f%%, SolarUncCushion=%.2fx, DegCharge=$%.3f, DegSolExp=$%.3f, DegBatExp=$%.3f)\n",
		profile,
		opt.RoundTripEfficiency*100,
		opt.ReserveBufferPercent,
		opt.SolarUncertaintyCushionFactor,
		opt.GridChargeDegradationDollarsPerKWH,
		opt.SolarExportDegradationDollarsPerKWH,
		opt.BatteryExportDegradationDollarsPerKWH,
	)
	_, _ = fmt.Fprintf(w, "Solar Tuning:    TrendRatioMax=%.2f, BellCurveMultiplier=%.2f\n",
		s.SolarTrendRatioMax, s.SolarBellCurveMultiplier)

	if len(features) > 0 {
		names := make([]string, 0, len(features))
		for k := range features {
			names = append(names, k)
		}
		slices.Sort(names)
		parts := make([]string, 0, len(names))
		for _, k := range names {
			parts = append(parts, fmt.Sprintf("%s=%v", k, features[k]))
		}
		_, _ = fmt.Fprintf(w, "Features (%s): %s\n", featureRelease, strings.Join(parts, ", "))
	}
}

func formatUtilityRateOptions(opts types.UtilityRateOptions) string {
	var parts []string
	if opts.RateClass != "" {
		parts = append(parts, fmt.Sprintf("RateClass=%s", opts.RateClass))
	}
	if opts.VariableDeliveryRate {
		parts = append(parts, "VariableDeliveryRate=true")
	}
	if opts.NetMeteringScheme != "" {
		parts = append(parts, fmt.Sprintf("NetMeteringScheme=%s", opts.NetMeteringScheme))
	}
	if opts.NetMeteringCredits {
		parts = append(parts, "NetMeteringCredits=true")
	}
	if opts.PeakPeriodOption != "" {
		parts = append(parts, fmt.Sprintf("PeakPeriodOption=%s", opts.PeakPeriodOption))
	}
	if opts.GenerationRate != "" {
		parts = append(parts, fmt.Sprintf("GenerationRate=%s", opts.GenerationRate))
	}
	if opts.Location != "" {
		parts = append(parts, fmt.Sprintf("Location=%s", opts.Location))
	}
	if opts.EVCredit {
		parts = append(parts, "EVCredit=true")
	}
	if opts.VPPProgram != "" {
		parts = append(parts, fmt.Sprintf("VPPProgram=%s", opts.VPPProgram))
	}
	if opts.ApplicationYear != "" {
		parts = append(parts, fmt.Sprintf("ApplicationYear=%s", opts.ApplicationYear))
	}
	return strings.Join(parts, ", ")
}

// FormatMinBatterySOCPeriods renders configured variable minimum SOC periods concisely.
func FormatMinBatterySOCPeriods(periods []types.MinBatterySOCPeriod) string {
	if len(periods) == 0 {
		return "none"
	}
	parts := make([]string, 0, len(periods))
	for _, p := range periods {
		if p.UtilityPeriodName != "" {
			parts = append(parts, fmt.Sprintf("%s=%.1f%%", p.UtilityPeriodName, p.MinBatterySOC))
			continue
		}
		var hours []string
		for _, h := range p.Hours {
			hours = append(hours, fmt.Sprintf("%02d:%02d-%02d:%02d", h.HourStart, h.MinuteStart, h.HourEnd, h.MinuteEnd))
		}
		label := p.Name
		if len(hours) > 0 {
			hStr := strings.Join(hours, "+")
			if label != "" {
				label = fmt.Sprintf("%s(%s)", label, hStr)
			} else {
				label = hStr
			}
		}
		if label == "" {
			label = "all-hours"
		}
		parts = append(parts, fmt.Sprintf("%s=%.1f%%", label, p.MinBatterySOC))
	}
	return strings.Join(parts, ", ")
}

// FormatSimulationParams renders learned solar, battery, and heater model parameters.
func FormatSimulationParams(p types.SimulationParams) string {
	var parts []string
	if p.AverageSolarEfficiency > 0 || p.ClippingCapKWH > 0 {
		parts = append(parts, fmt.Sprintf("Solar(Eff=%.3f, Az=%.0f, Tilt=%.0f, Clip=%.2fkWh)",
			p.AverageSolarEfficiency, p.PanelAzimuth, p.PanelTilt, p.ClippingCapKWH))
	}
	if p.DetectedShift != "" && p.DetectedShift != "none" {
		parts = append(parts, fmt.Sprintf("LoadShift=%s", p.DetectedShift))
	}
	if p.BatteryDischargeEfficiency > 0 || p.BatteryChargeEfficiency > 0 {
		parts = append(parts, fmt.Sprintf("Battery(ChgEff=%.1f%%, DisEff=%.1f%%, Fixed=%.2fkW)",
			p.BatteryChargeEfficiency*100, p.BatteryDischargeEfficiency*100, p.BatteryDischargeFixedKW))
	}
	if p.BatteryHeaterPowerKW > 0 {
		if p.BatteryPreHeatStallHours > 0 {
			parts = append(parts, fmt.Sprintf("Heater(Trigger=%.1fC, Peak=%.2fkW, PreHeat=%.0fm)",
				p.BatteryHeaterTriggerTempC, p.BatteryHeaterPowerKW, p.BatteryPreHeatStallHours*60))
		} else {
			parts = append(parts, fmt.Sprintf("Heater(Trigger=%.1fC, Peak=%.2fkW)",
				p.BatteryHeaterTriggerTempC, p.BatteryHeaterPowerKW))
		}
	}
	if p.BatteryChargeRateWarmKW > 0 {
		parts = append(parts, fmt.Sprintf("ChargeRate(Cold0to5=%.2fkW, Warm=%.2fkW)",
			p.BatteryChargeRateColdKW, p.BatteryChargeRateWarmKW))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, " | ")
}

// FormatPlan writes a plan summary header and period schedule table to w in loc.
func FormatPlan(w io.Writer, plan *types.Plan, loc *time.Location, maxPeriods int) {
	if plan == nil || len(plan.Periods) == 0 {
		_, _ = fmt.Fprintln(w, "    (no plan periods)")
		return
	}
	if loc == nil {
		loc = time.UTC
	}
	_, _ = fmt.Fprintf(w, "    Summary: Horizon=%dh | Cost=$%.4f | ExportCredits=$%.4f | NetBenefit=$%.4f\n",
		plan.HorizonHours, plan.TotalProjectedCost, plan.TotalExportCredits, plan.NetEconomicBenefit)

	limit := len(plan.Periods)
	if maxPeriods > 0 && limit > maxPeriods {
		limit = maxPeriods
	}
	for i := 0; i < limit; i++ {
		p := plan.Periods[i]
		_, _ = fmt.Fprintf(w, "    [%02d] %s-%s | %-9s %-8s | SOC %5.1f%%->%5.1f%% (min %2.0f%%) | Sol:%5.2f Load:%5.2f Imp:%5.2f Exp:%5.2f | Imp:$%.4f Exp:$%.4f | %s\n",
			i,
			p.TSStart.In(loc).Format("15:04"),
			p.TSEnd.In(loc).Format("15:04"),
			FormatBatteryMode(p.BatteryMode),
			FormatSolarMode(p.SolarMode),
			p.StartSOC,
			p.EndSOC,
			p.ReserveSOC,
			p.SolarKWH,
			p.LoadKWH,
			p.GridImportKWH,
			p.GridExportKWH,
			p.ImportDollars,
			p.ExportDollars,
			p.Reason,
		)
	}
	if limit < len(plan.Periods) {
		_, _ = fmt.Fprintf(w, "    ... (%d more periods omitted; increase --max-periods to view all)\n", len(plan.Periods)-limit)
	}
}
