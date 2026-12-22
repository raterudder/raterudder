package types

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/raterudder/raterudder/pkg/common"
	"github.com/raterudder/raterudder/pkg/log"
)

const (
	CurrentEnergyStatsVersion   = 3
	CurrentPriceHistoryVersion  = 2
	CurrentWeatherVersion       = 6 // Note: Version 5 was burned in staging/development and should not be reused
	CurrentActionHistoryVersion = 1

	SiteIDNone = "none"
)

// CurrentTermsDate is the effective UTC date of the latest Terms of Service and Privacy Policy update.
var CurrentTermsDate = time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)

var (
	planZstdEnc *zstd.Encoder
	planZstdDec *zstd.Decoder
)

func init() {
	var err error
	planZstdEnc, err = zstd.NewWriter(nil,
		zstd.WithEncoderLevel(zstd.SpeedFastest),
		zstd.WithEncoderConcurrency(1),
		zstd.WithLowerEncoderMem(true),
		zstd.WithWindowSize(64<<10),
	)
	if err != nil {
		panic(fmt.Errorf("failed to initialize zstd encoder: %w", err))
	}
	planZstdDec, err = zstd.NewReader(nil,
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderLowmem(true),
		zstd.WithDecoderMaxMemory(2<<20),
	)
	if err != nil {
		panic(fmt.Errorf("failed to initialize zstd decoder: %w", err))
	}
}

// Site represents a household or location that has a battery and solar panels.
type Site struct {
	ID          string            `json:"id"`
	InviteCode  string            `json:"inviteCode"`
	Permissions []SitePermissions `json:"permissions"`
}

// SitePermissions represents the permissions for a user on a site.
type SitePermissions struct {
	UserID string `json:"userID"`
}

// UserSite represents a site on a user
type UserSite struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// AppType represents the type of connected application on a user account.
type AppType int

const (
	AppTypeAPIKey AppType = 1
	AppTypeOAuth  AppType = 2
)

// UserApp represents a site-scoped API key or OAuth-connected application belonging to a user.
type UserApp struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Type         AppType   `json:"type"`
	SiteID       string    `json:"siteID"`
	ClientDomain string    `json:"clientDomain,omitempty"`
	TSCreated    time.Time `json:"tsCreated"`
	TokenHash    string    `json:"tokenHash,omitempty"`

	// Pending OAuth authorization code fields (cleared atomically upon token exchange).
	PendingCodeHash  string    `json:"pendingCodeHash,omitempty"`
	PendingExpiresAt time.Time `json:"pendingExpiresAt,omitempty,omitzero"`
	CodeChallenge    string    `json:"codeChallenge,omitempty"`
	RedirectURI      string    `json:"redirectURI,omitempty"`
}

// PublicUserApp represents the public-facing fields of a UserApp returned by the API.
type PublicUserApp struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Type         AppType   `json:"type"`
	SiteID       string    `json:"siteID"`
	ClientDomain string    `json:"clientDomain,omitempty"`
	TSCreated    time.Time `json:"tsCreated"`
}

// Public returns a PublicUserApp containing only the fields safe to expose to the frontend.
func (a UserApp) Public() PublicUserApp {
	return PublicUserApp{
		ID:           a.ID,
		Name:         a.Name,
		Type:         a.Type,
		SiteID:       a.SiteID,
		ClientDomain: a.ClientDomain,
		TSCreated:    a.TSCreated,
	}
}

// RevokedSession represents a logged-out session nonce that is blacklisted until its expiration.
type RevokedSession struct {
	Nonce     string    `json:"nonce"`
	TSExpires time.Time `json:"tsExpires"`
}

// User represents a user of the system.
type User struct {
	ID              string             `json:"id"`
	Email           string             `json:"email"`
	Sites           []UserSite         `json:"sites"`
	Admin           bool               `json:"-"`
	SessionSecret   string             `json:"sessionSecret,omitempty"`
	RevokedSessions []RevokedSession   `json:"revokedSessions,omitempty"`
	Subscriptions   []PushSubscription `json:"subscriptions,omitempty"`
	Apps            []UserApp          `json:"apps,omitempty"`
	TSTermsAccepted time.Time          `json:"tsTermsAccepted,omitempty,omitzero"`
}

// ActionReason represents the type of action taken by the system.
type ActionReason string

const (
	ActionReasonAlwaysChargeBelowThreshold  ActionReason = "alwaysChargeBelowThreshold"
	ActionReasonMissingBattery              ActionReason = "missingBattery"
	ActionReasonDeficitChargeNow            ActionReason = "deficitCharge"
	ActionReasonArbitrageChargeExport       ActionReason = "arbitrageChargeExport"
	ActionReasonDeficitSaveForPeak          ActionReason = "deficitSaveForPeak"
	ActionReasonDischargeAtPeak             ActionReason = "dischargeAtPeak"
	ActionReasonArbitrageHoldExport         ActionReason = "arbitrageHoldExport"
	ActionReasonSufficientBattery           ActionReason = "sufficientBattery"
	ActionReasonSufficientBatteryTillCharge ActionReason = "sufficientBatteryTillCharge"
	ActionReasonEmergencyMode               ActionReason = "emergencyMode"
	ActionReasonHasAlarms                   ActionReason = "hasAlarms"
	ActionReasonGridUnavailable             ActionReason = "gridUnavailable"
	ActionReasonWaitingToCharge             ActionReason = "waitingToCharge"
	ActionReasonPreventSolarCurtailment     ActionReason = "preventSolarCurtailment"
	ActionReasonHoldSimilarPrice            ActionReason = "holdSimilarPrice"
	ActionReasonBatteryAtReserve            ActionReason = "batteryAtReserve"
	ActionReasonVPPActive                   ActionReason = "vppActive"
	ActionReasonVPPPrep                     ActionReason = "vppPrep"
	ActionReasonEVChargingStandby           ActionReason = "evChargingStandby"
	ActionReasonDirectExport                ActionReason = "directExport"

	// Deprecated - we don't use these anymore but we don't delete them so we know they were used
	ActionReasonDischargeBeforeCapacityNow ActionReason = "dischargeBeforeCapacity"
	ActionReasonArbitrageHoldSave          ActionReason = "arbitrageHoldSave"
	ActionReasonArbitrageChargeSave        ActionReason = "arbitrageChargeSave"
	ActionReasonArbitrageChargeNow         ActionReason = "arbitrageCharge"
	ActionReasonArbitrageHold              ActionReason = "arbitrageHold"
	ActionReasonDeficitSave                ActionReason = "deficitSave"
)

// ModesOptions contains options for setting the operating modes.
type ModesOptions struct {
	ChargeToSOC int          `json:"chargeToSoc,omitempty"`
	MinimumSOC  int          `json:"minimumSoc,omitempty"`
	Schedule    *TOUSchedule `json:"schedule,omitempty"`
}

// Action represents a control decision made by the system.
type Action struct {
	Timestamp               time.Time        `json:"timestamp"`
	SystemTimestamp         time.Time        `json:"systemTimestamp,omitempty,omitzero"`
	Location                string           `json:"location,omitempty"`
	BatteryMode             BatteryMode      `json:"batteryMode"`
	SolarMode               SolarMode        `json:"solarMode"`
	ChargeToSOC             int              `json:"chargeToSoc,omitempty"`
	ReserveSOC              float64          `json:"reserveSOC,omitempty"`
	Reason                  ActionReason     `json:"reason"`
	Description             string           `json:"description"`
	CurrentPrice            *Price           `json:"currentPrice,omitempty"`
	FuturePrice             *Price           `json:"futurePrice,omitempty"`
	SystemStatus            SystemStatus     `json:"systemStatus"`
	HitDeficitAt            time.Time        `json:"deficitAt,omitempty,omitzero"`
	HitCapacityAt           time.Time        `json:"capacityAt,omitempty,omitzero"`
	StrategyBenefitDollars  float64          `json:"strategyBenefitDollars,omitempty"`
	DryRun                  bool             `json:"dryRun,omitempty"`
	Fault                   bool             `json:"fault,omitempty"`
	Failed                  bool             `json:"failed,omitempty"`
	Paused                  bool             `json:"paused,omitempty"`
	Error                   string           `json:"error,omitempty"`
	SimulationParams        SimulationParams `json:"simulationParams,omitempty"`
	Plan                    *Plan            `json:"plan,omitempty"`
	PlanZstd                []byte           `json:"planZstd,omitempty"`
	RecentHomeUsageKWH      float64          `json:"recentHomeUsageKWH,omitempty"`
	Q3HomeUsageKWH          float64          `json:"q3HomeUsageKWH,omitempty"`
	RecentHomeUsageAbnormal bool             `json:"recentHomeUsageAbnormal,omitempty"`

	// compressedPlan holds the zstd-compressed Plan JSON after ExpandFromStorage
	// so callers can lazily inflate Action.Plan via LoadPlan without leaking
	// storage-only fields into HTTP JSON responses.
	compressedPlan []byte
	planLocation   *time.Location

	// Deprecated: use HitDeficitAt
	HitBufferedDeficitAt time.Time `json:"hitBufferedDeficitAt,omitempty,omitzero"`
	// Deprecated: use HitDeficitAt
	HitThresholdDeficitAt time.Time `json:"hitThresholdDeficitAt,omitempty,omitzero"`
	// Deprecated: use BatteryMode
	TargetBatteryMode BatteryMode `json:"targetBatteryMode,omitempty"`
	// Deprecated: use SolarMode
	TargetSolarMode SolarMode `json:"targetSolarMode,omitempty"`
}

// SimulationParams holds calculated or calibrated solar parameters from
// the weather and history simulation run.
type SimulationParams struct {
	// ClippingCapKWH is the learned solar generation limit in kWh.
	ClippingCapKWH float64 `json:"clippingCapKWH"`
	// PanelAzimuth is the detected/calibrated best panel azimuth direction.
	PanelAzimuth float64 `json:"panelAzimuth"`
	// PanelTilt is the detected/calibrated best panel tilt angle.
	PanelTilt float64 `json:"panelTilt"`
	// AverageSolarEfficiency is the average efficiency calculated across all non-zero generation hours.
	AverageSolarEfficiency float64 `json:"averageSolarEfficiency"`
	// DetectedShift represents any detected structural load shift ("none", "down", "up").
	DetectedShift string `json:"detectedShift,omitempty"`
	// BatteryDischargeEfficiency is the per-site learned one-way discharge efficiency (omitted when using static baseline).
	BatteryDischargeEfficiency float64 `json:"batteryDischargeEfficiency,omitempty"`
	// BatteryChargeEfficiency is the per-site learned one-way charge efficiency (omitted when using static baseline).
	BatteryChargeEfficiency float64 `json:"batteryChargeEfficiency,omitempty"`
	// BatteryDischargeFixedKW is the per-site learned constant inverter/BMS overhead (kW) during active discharge.
	BatteryDischargeFixedKW float64 `json:"batteryDischargeFixedKW,omitempty"`
	// BatteryHeaterTriggerTempC is the per-site learned outdoor temperature threshold (°C) below which resistive battery heating activates.
	BatteryHeaterTriggerTempC float64 `json:"batteryHeaterTriggerTempC,omitempty"`
	// BatteryHeaterPowerKW is the per-site learned full-on resistive battery heater draw (kW).
	BatteryHeaterPowerKW float64 `json:"batteryHeaterPowerKW,omitempty"`
	// BatteryPreHeatStallHours is the per-site learned cold-start pre-heat stall duration (hours) before DC charge acceptance.
	BatteryPreHeatStallHours float64 `json:"batteryPreHeatStallHours,omitempty"`
	// BatteryChargeRateWarmKW is the per-site learned warm-weather (>=15°C) max charge rate (kW).
	BatteryChargeRateWarmKW float64 `json:"batteryChargeRateWarmKW,omitempty"`
	// BatteryChargeRateColdKW is the per-site learned cold-weather (0-5°C) max charge rate (kW).
	BatteryChargeRateColdKW float64 `json:"batteryChargeRateColdKW,omitempty"`
}

// EnergyStats represents aggregated energy statistics for an hourly period.
type EnergyStats struct {
	TSHourStart  time.Time `json:"tsHourStart"`
	TimeLocation string    `json:"timeLocation,omitempty"`

	// Battery Stats
	MinBatterySOC float64 `json:"minBatterySOC"`
	MaxBatterySOC float64 `json:"maxBatterySOC"`

	// Totals
	BatteryChargedKWH float64 `json:"batteryChargedKWH"`
	BatteryUsedKWH    float64 `json:"batteryUsedKWH"`
	SolarKWH          float64 `json:"solarKWH"`
	HomeKWH           float64 `json:"homeKWH"`
	GridExportKWH     float64 `json:"gridExportKWH"`
	GridImportKWH     float64 `json:"gridImportKWH"`
	VPPExportKWH      float64 `json:"vppExportKWH,omitempty"`

	// Source to destination
	BatteryToHomeKWH  float64 `json:"batteryToHomeKWH"`
	SolarToHomeKWH    float64 `json:"solarToHomeKWH"`
	SolarToBatteryKWH float64 `json:"solarToBatteryKWH"`
	SolarToGridKWH    float64 `json:"solarToGridKWH"`
	BatteryToGridKWH  float64 `json:"batteryToGridKWH"`

	// Miscellaneous
	Alarms               []SystemAlarm `json:"alarms,omitempty"`
	HadBatteryHeating    bool          `json:"hadBatteryHeating,omitempty"`
	HadBatteryUnderTemp  bool          `json:"hadBatteryUnderTemp,omitempty"`
	PreHeatStallMinutes  int           `json:"preHeatStallMinutes,omitempty"`
	HadVPPActive         bool          `json:"hadVppActive,omitempty"`
	HadGridUnavailable   bool          `json:"hadGridUnavailable,omitempty"`
	HadEmergencyMode     bool          `json:"hadEmergencyMode,omitempty"`
	HadSolarNoExport     bool          `json:"hadSolarNoExport,omitempty"`
	ObservedGridChargeKW float64       `json:"observedGridChargeKW,omitempty"`
}

// DailyEnergyStats represents aggregated energy statistics for a day.
type DailyEnergyStats struct {
	TSDayStart   time.Time     `json:"tsDayStart"`
	TimeLocation string        `json:"timeLocation,omitempty"`
	Hourly       []EnergyStats `json:"hourly"`
}

// SystemAlarm represents a single alarm condition.
type SystemAlarm struct {
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Timestamp   time.Time `json:"timestamp"`
	Code        string    `json:"code"`
}

// Storm represents a storm warning.
type Storm struct {
	Description string    `json:"description"`
	TSStart     time.Time `json:"tsStart"`
	TSEnd       time.Time `json:"tsEnd"`
}

// VPPEvent represents a virtual power plant event.
type VPPEvent struct {
	Description   string    `json:"description"`
	TSStart       time.Time `json:"tsStart"`
	TSEnd         time.Time `json:"tsEnd"`
	VPPSoc        float64   `json:"vppSoc"` // Minimum SOC floor the battery will drain down to during the event (can penetrate below user reserve)
	OptOut        bool      `json:"optOut"`
	Mandatory     bool      `json:"mandatory"`
	DollarsPerKWH float64   `json:"dollarsPerKWH,omitempty"`
}

// SystemStatus represents the current system status.
type SystemStatus struct {
	Timestamp               time.Time     `json:"timestamp"`
	TimeLocation            string        `json:"timeLocation,omitempty"`
	BatterySOC              float64       `json:"batterySOC"`                // 0-100
	BatteryKW               float64       `json:"batteryKW"`                 // Positive for discharge, negative for charge
	BatteryCapacityKWH      float64       `json:"batteryCapacityKWH"`        // Total capacity of the battery (kWh)
	MaxBatteryChargeKW      float64       `json:"maxBatteryChargeKW"`        // Maximum charge rate of the battery (kW)
	MaxBatteryDischargeKW   float64       `json:"maxBatteryDischargeKW"`     // Maximum discharge rate of the battery (kW)
	MaxGridImportKW         float64       `json:"maxGridImportKW,omitempty"` // Maximum power that can be imported from the grid (kW, 0 = unlimited)
	MaxGridExportKW         float64       `json:"maxGridExportKW,omitempty"` // Maximum power that can be exported to the grid (kW, 0 = unlimited)
	SolarKW                 float64       `json:"solarKW"`                   // Solar generation (kW)
	GridKW                  float64       `json:"gridKW"`                    // Grid import/export (kW, + import, - export)
	HomeKW                  float64       `json:"homeKW"`                    // Home consumption (kW)
	ElevatedMinBatterySOC   bool          `json:"elevatedMinBatterySOC"`     // True if the minimum SOC is elevated to force standby
	BatteryAboveMinSOC      bool          `json:"batteryAboveMinSOC"`        // True if the battery SOC is above the minimum SOC
	EmergencyMode           bool          `json:"emergencyMode,omitempty"`
	GridUnavailable         bool          `json:"gridUnavailable,omitempty"`         // True if the grid is unavailable
	BatteryChargingDisabled bool          `json:"batteryChargingDisabled,omitempty"` // True if battery charging is disabled due to alarms
	Alarms                  []SystemAlarm `json:"alarms,omitempty"`
	Storms                  []Storm       `json:"storms,omitempty"`
	VPPActive               bool          `json:"vppActive,omitempty"` // True if VPP is currently controlling
	VPPKW                   float64       `json:"vppKW,omitempty"`     // Power going to/from the VPP
	VPPSOC                  float64       `json:"vppSOC,omitempty"`    // Active VPP minimum discharge floor SOC
	VPPEvents               []VPPEvent    `json:"vppEvents,omitempty"`
	ManagedTOUMode          bool          `json:"managedTouMode,omitempty"`   // True if battery is operating in RateRudder-managed Time-of-Use mode
	BatteryHeating          bool          `json:"batteryHeating,omitempty"`   // True if battery heating blankets are active
	BatteryUnderTemp        bool          `json:"batteryUnderTemp,omitempty"` // True if BMS reports under-temperature condition (charge or discharge)
	DCCoupled               bool          `json:"dcCoupled,omitempty"`        // True if solar is DC-coupled directly to the battery inverter (e.g., Powerwall 3)
}

// BatteryMode represents the mode of the battery.
type BatteryMode int

const (
	BatteryModeNoChange  BatteryMode = 0
	BatteryModeStandby   BatteryMode = 1
	BatteryModeChargeAny BatteryMode = 2
	BatteryModeLoad      BatteryMode = -1
	BatteryModeExport    BatteryMode = -2
)

// SolarMode represents the mode of the solar panels.
type SolarMode int

const (
	SolarModeNoChange SolarMode = 0
	SolarModeNoExport SolarMode = 1
	SolarModeAny      SolarMode = 2
	SolarModeExport   SolarMode = 3
)

// Feedback represents feedback submitted by a user.
type Feedback struct {
	ID        string            `json:"id"`
	Sentiment string            `json:"sentiment"`
	Comment   string            `json:"comment"`
	SiteID    string            `json:"siteID"`
	UserID    string            `json:"userID"`
	Extra     map[string]string `json:"extra"`
	Timestamp time.Time         `json:"timestamp"`
}

// SiteLocation represents the geographical location of a site.
type SiteLocation struct {
	PostalCode  string  `json:"postalCode"`
	Latitude    float64 `json:"latitude"`
	Longitude   float64 `json:"longitude"`
	City        string  `json:"city"`
	CountryCode string  `json:"countryCode"`
	Elevation   float64 `json:"elevation"`
}

// HourlyWeather represents the solar forecast data for a specific hour.
type HourlyWeather struct {
	TSHourStart time.Time `json:"tsHourStart"`
	HourlyWeatherMetrics
}

// HourlyWeatherMetrics holds the weather forecast metrics for a single model at a specific hour.
type HourlyWeatherMetrics struct {
	GHI                   float64 `json:"ghi,omitempty"`                   // Shortwave radiation in W/m²
	GTI                   float64 `json:"gti,omitempty"`                   // Global tilted irradiance in W/m²
	DHI                   float64 `json:"dhi,omitempty"`                   // Diffuse radiation in W/m²
	DNI                   float64 `json:"dni,omitempty"`                   // Direct normal irradiance in W/m²
	TemperatureC          float64 `json:"temperatureC,omitempty"`          // Temperature in °C
	SnowfallCM            float64 `json:"snowfallCM,omitempty"`            // Snowfall in cm
	SnowDepthCM           float64 `json:"snowDepthCM,omitempty"`           // Snow depth in cm
	CloudCoverPercent     float64 `json:"cloudCoverPercent,omitempty"`     // Total cloud cover (%)
	CloudCoverLowPercent  float64 `json:"cloudCoverLowPercent,omitempty"`  // Low-level cloud cover <3 km (%, stratus/fog)
	CloudCoverMidPercent  float64 `json:"cloudCoverMidPercent,omitempty"`  // Mid-level cloud cover 3-8 km (%)
	CloudCoverHighPercent float64 `json:"cloudCoverHighPercent,omitempty"` // High-level cloud cover >8 km (%, cirrus)
}

// Weather represents the daily weather forecast data.
type Weather struct {
	TSDayStart     time.Time                         `json:"tsDayStart"`
	TimeLocation   string                            `json:"timeLocation"`
	Latitude       float64                           `json:"latitude"`
	Longitude      float64                           `json:"longitude"`
	TSSunrise      time.Time                         `json:"tsSunrise"`
	TSSunset       time.Time                         `json:"tsSunset"`
	TSUpdated      time.Time                         `json:"tsUpdated"`
	Models         []string                          `json:"models,omitempty"`
	ForecastHours  []HourlyWeather                   `json:"forecastHours"`
	ModelForecasts map[string][]HourlyWeatherMetrics `json:"modelForecasts,omitempty"`
}

// HistorySummary represents the monthly history data stored in the history_summary Firestore collection.
// DailyActionSummary holds compact per-day action metadata derived from daily_actions
// so multi-week savings calculations can read historical reserve SOC, battery capacity,
// and shadow-ignored fractions from monthly history_summary docs instead of scanning
// weeks of 12-hour daily_actions rollups.
type DailyActionSummary struct {
	TSDayStart            time.Time            `json:"tsDayStart"`
	TimeLocation          string               `json:"timeLocation,omitempty"`
	BaselineReserveSOC    float64              `json:"baselineReserveSOC,omitempty"`
	BatteryCapacityKWH    float64              `json:"batteryCapacityKWH,omitempty"`
	HourlyIgnoredFraction map[int64]float64    `json:"hourlyIgnoredFraction,omitempty"`
	BatteryModeCounts     map[BatteryMode]int  `json:"batteryModeCounts,omitempty"`
	SolarModeCounts       map[SolarMode]int    `json:"solarModeCounts,omitempty"`
	ReasonCounts          map[ActionReason]int `json:"reasonCounts,omitempty"`
	FailedCount           int                  `json:"failedCount,omitempty"`
	PausedCount           int                  `json:"pausedCount,omitempty"`
}

// HistorySummary aggregates a calendar month of completed daily energy, weather, and action summaries.
type HistorySummary struct {
	TSMonthStart time.Time            `json:"tsMonthStart"`
	Energy       []DailyEnergyStats   `json:"energy"`
	Weather      []Weather            `json:"weather"`
	Actions      []DailyActionSummary `json:"actions,omitempty"`
}

// PushSubscriptionKeys holds the client P256DH and Auth secrets from PushSubscription.toJSON().
type PushSubscriptionKeys struct {
	P256DH string `json:"p256dh"`
	Auth   string `json:"auth"`
}

// PushSubscription represents a single subscribed browser/device target.
type PushSubscription struct {
	ID        string               `json:"id"`
	Endpoint  string               `json:"endpoint"`
	Keys      PushSubscriptionKeys `json:"keys"`
	UserAgent string               `json:"userAgent,omitempty"`
	AppType   string               `json:"appType,omitempty"`
	TSCreated time.Time            `json:"tsCreated"`
}

// AppType values for PushSubscription indicating application container type.
const (
	PushSubscriptionAppTypeWebAPK     = "webapk"
	PushSubscriptionAppTypeStandalone = "standalone"
	PushSubscriptionAppTypeBrowser    = "browser"
)

// Notification types sent by the push notification system.
const (
	NotificationTypeMorningSummary       = "morning_summary"
	NotificationTypeEveningSummary       = "evening_summary"
	NotificationTypeGridOutage           = "grid_outage"
	NotificationTypeGridRestored         = "grid_restored"
	NotificationTypePriceSpike           = "price_spike"
	NotificationTypePriceDip             = "price_dip"
	NotificationTypeSolarUnderproduction = "solar_underproduction"
	NotificationTypeVPPDispatch          = "vpp_dispatch"
	NotificationTypeHighHomeLoad         = "high_home_load"
)

// UserNotificationSettings holds notification preferences for a specific user on a specific site.
type UserNotificationSettings struct {
	AllAlertSensitivity string `json:"allAlertSensitivity,omitempty"` // "low", "medium", "high", "disabled", or "" for custom/individual alert settings

	MorningSummaryEnabled bool   `json:"morningSummaryEnabled"`
	MorningSummaryHour    int    `json:"morningSummaryHour"`
	MorningSummaryFlavor  string `json:"morningSummaryFlavor"`

	EveningSummaryEnabled bool   `json:"eveningSummaryEnabled"`
	EveningSummaryHour    int    `json:"eveningSummaryHour"`
	EveningSummaryFlavor  string `json:"eveningSummaryFlavor"`

	GridOutageAlert           bool         `json:"gridOutageAlert"`
	PriceSpikeAlert           string       `json:"priceSpikeAlert,omitempty"`           // "", "low", "medium", "high"
	SolarUnderproductionAlert string       `json:"solarUnderproductionAlert,omitempty"` // "", "low", "medium", "high"
	HighHomeLoadAlert         string       `json:"highHomeLoadAlert,omitempty"`         // "", "low", "medium", "high"
	VPPDispatchAlert          bool         `json:"vppDispatchAlert"`
	QuietPeriods              []TimePeriod `json:"quietPeriods,omitempty"`
}

// RealTimeAlertSensitivity returns the effective sensitivity ("low", "medium", "high", or "" if disabled)
// for a sensitivity-based alert type. When AllAlertSensitivity is set, it overrides customVal.
func (s UserNotificationSettings) RealTimeAlertSensitivity(customVal string) string {
	if s.AllAlertSensitivity == "disabled" {
		return ""
	}
	if s.AllAlertSensitivity != "" {
		return s.AllAlertSensitivity
	}
	if customVal == "disabled" {
		return ""
	}
	return customVal
}

// RealTimeAlertEnabled returns whether a boolean alert type is enabled. When AllAlertSensitivity is set,
// all real-time alerts are enabled (or disabled if AllAlertSensitivity == "disabled").
func (s UserNotificationSettings) RealTimeAlertEnabled(customVal bool) bool {
	if s.AllAlertSensitivity == "disabled" {
		return false
	}
	if s.AllAlertSensitivity != "" {
		return true
	}
	return customVal
}

// IsInQuietPeriod returns true if any period in QuietPeriods contains the given time t.
func (s UserNotificationSettings) IsInQuietPeriod(t time.Time) bool {
	for i := range s.QuietPeriods {
		if contains, _, _ := s.QuietPeriods[i].Contains(t); contains {
			return true
		}
	}
	return false
}

// NotificationLog records a sent push notification for debugging and click analysis.
type NotificationLog struct {
	ID         string            `json:"id"`
	TSCreated  time.Time         `json:"tsCreated"`
	UserID     string            `json:"userID"`
	Type       string            `json:"type"`
	Flavor     string            `json:"flavor"`
	Title      string            `json:"title"`
	Body       string            `json:"body"`
	Success    bool              `json:"success"`
	Muted      bool              `json:"muted,omitempty"`
	StatusCode int               `json:"statusCode"`
	Error      string            `json:"error,omitempty"`
	Clicked    bool              `json:"clicked,omitempty"`
	TSClicked  time.Time         `json:"tsClicked,omitempty"`
	Metadata   map[string]string `json:"metadata,omitempty"`
}

// MonthlyNotificationLogs groups notifications by month in UTC.
type MonthlyNotificationLogs struct {
	TSMonthStart time.Time         `json:"tsMonthStart"`
	Logs         []NotificationLog `json:"logs"`
}

// PlanNoteKind identifies a high-level strategic explanation attached to a Plan.
type PlanNoteKind string

const (
	PlanNoteSkippedPeakCharge    PlanNoteKind = "skippedPeakCharge"
	PlanNoteSolarExpectedForPeak PlanNoteKind = "solarExpectedForPeak"
	PlanNoteSkippedBatteryExport PlanNoteKind = "skippedBatteryExport"
	PlanNotePartialPeakCharge    PlanNoteKind = "partialPeakCharge"
	PlanNoteSkippedSolarExport   PlanNoteKind = "skippedSolarExport"
)

// PlanNoteCause identifies the underlying reason for a PlanNote.
type PlanNoteCause string

const (
	PlanNoteCauseEfficiency     PlanNoteCause = "efficiency"
	PlanNoteCauseWear           PlanNoteCause = "wear"
	PlanNoteCauseMargin         PlanNoteCause = "margin"
	PlanNoteCauseNeededForLoad  PlanNoteCause = "neededForLoad"
	PlanNoteCauseLowSolar       PlanNoteCause = "lowSolar"
	PlanNoteCauseDeferredExport PlanNoteCause = "deferredExport"
)

// PlanNote captures a single prioritized, structured plan-level explanation.
// Summary and Description are left empty at write time so json omitempty omits
// them from Firestore; they are populated on read by the server formatter.
type PlanNote struct {
	Kind        PlanNoteKind  `json:"kind"`
	Cause       PlanNoteCause `json:"cause,omitempty"`
	WindowStart time.Time     `json:"windowStart,omitempty,omitzero"`
	WindowEnd   time.Time     `json:"windowEnd,omitempty,omitzero"`
	TargetSOC   int           `json:"targetSoc,omitempty"`
	Summary     string        `json:"summary,omitempty"`
	Description string        `json:"description,omitempty"`
}

// Plan represents a forward-looking optimal schedule over the planning horizon.
type Plan struct {
	TSCreated          time.Time         `json:"tsCreated"`
	HorizonHours       int               `json:"horizonHours"`
	TotalProjectedCost float64           `json:"totalProjectedCost,omitempty"`
	TotalExportCredits float64           `json:"totalExportCredits,omitempty"`
	NetEconomicBenefit float64           `json:"netEconomicBenefit,omitempty"`
	Periods            []PlanPeriod      `json:"periods,omitempty"`
	ShortPeriods       []ShortPlanPeriod `json:"shortPeriods,omitempty"`
	Note               *PlanNote         `json:"note,omitempty"`
}

// PlanPeriod represents a single discrete scheduling period in a Plan.
type PlanPeriod struct {
	TSStart       time.Time    `json:"tsStart"`
	TSEnd         time.Time    `json:"tsEnd"`
	DurationHours float64      `json:"durationHours"`
	ImportDollars float64      `json:"importDollars"`
	ExportDollars float64      `json:"exportDollars,omitempty"`
	BatteryMode   BatteryMode  `json:"batteryMode"`
	SolarMode     SolarMode    `json:"solarMode"`
	Reason        ActionReason `json:"reason"`
	StartSOC      float64      `json:"startSoc"`
	EndSOC        float64      `json:"endSoc"`
	ReserveSOC    float64      `json:"reserveSOC,omitempty"`
	LoadKWH       float64      `json:"loadKWH,omitempty"`
	// SolarKWH is the unbiased expected rooftop solar generation for this period (kWh).
	// Simulated SOC and grid flows may reflect conservative planner-only cushioning derived from SolarUncertaintyKWH.
	SolarKWH            float64 `json:"solarKWH,omitempty"`
	SolarUncertaintyKWH float64 `json:"solarUncertaintyKWH,omitempty"`
	GridImportKWH       float64 `json:"gridImportKWH,omitempty"`
	GridExportKWH       float64 `json:"gridExportKWH,omitempty"`
	CostDollars         float64 `json:"costDollars,omitempty"`
}

// ShortPlanPeriod represents a single discrete scheduling period in a Plan,
// stored with compact 1-2 character JSON tags and Unix timestamps in Firestore to reduce storage footprint.
type ShortPlanPeriod struct {
	UnixStart           int64        `json:"us"`
	UnixEnd             int64        `json:"ue"`
	ImportDollars       float64      `json:"i"`
	ExportDollars       float64      `json:"e,omitempty"`
	BatteryMode         BatteryMode  `json:"bm"`
	SolarMode           SolarMode    `json:"sm"`
	Reason              ActionReason `json:"r"`
	StartSOC            float64      `json:"ss"`
	EndSOC              float64      `json:"es"`
	ReserveSOC          float64      `json:"rs,omitempty"`
	LoadKWH             float64      `json:"l,omitempty"`
	SolarKWH            float64      `json:"s,omitempty"`
	SolarUncertaintyKWH float64      `json:"su,omitempty"`
	GridImportKWH       float64      `json:"gi,omitempty"`
	GridExportKWH       float64      `json:"ge,omitempty"`
	CostDollars         float64      `json:"c,omitempty"`
}

// SiteActionBucket represents a 12-hour bucket of actions stored in the daily_actions collection.
type SiteActionBucket struct {
	TSBucketStart time.Time `json:"tsBucketStart"`
	Actions       []Action  `json:"actions"`
}

func roundFloat(val float64, decimals int) float64 {
	pow := math.Pow(10, float64(decimals))
	return math.Round(val*pow) / pow
}

func (p PlanPeriod) toShort() ShortPlanPeriod {
	return ShortPlanPeriod{
		UnixStart:           p.TSStart.Unix(),
		UnixEnd:             p.TSEnd.Unix(),
		ImportDollars:       roundFloat(p.ImportDollars, 4),
		ExportDollars:       roundFloat(p.ExportDollars, 4),
		BatteryMode:         p.BatteryMode,
		SolarMode:           p.SolarMode,
		Reason:              p.Reason,
		StartSOC:            roundFloat(p.StartSOC, 1),
		EndSOC:              roundFloat(p.EndSOC, 1),
		ReserveSOC:          roundFloat(p.ReserveSOC, 1),
		LoadKWH:             roundFloat(p.LoadKWH, 3),
		SolarKWH:            roundFloat(p.SolarKWH, 3),
		SolarUncertaintyKWH: roundFloat(p.SolarUncertaintyKWH, 3),
		GridImportKWH:       roundFloat(p.GridImportKWH, 3),
		GridExportKWH:       roundFloat(p.GridExportKWH, 3),
		CostDollars:         roundFloat(p.CostDollars, 4),
	}
}

func (sp ShortPlanPeriod) toPlanPeriod(loc *time.Location) PlanPeriod {
	if loc == nil {
		loc = time.UTC
	}
	tsStart := time.Unix(sp.UnixStart, 0).In(loc)
	tsEnd := time.Unix(sp.UnixEnd, 0).In(loc)
	return PlanPeriod{
		TSStart:             tsStart,
		TSEnd:               tsEnd,
		DurationHours:       tsEnd.Sub(tsStart).Hours(),
		ImportDollars:       sp.ImportDollars,
		ExportDollars:       sp.ExportDollars,
		BatteryMode:         sp.BatteryMode,
		SolarMode:           sp.SolarMode,
		Reason:              sp.Reason,
		StartSOC:            sp.StartSOC,
		EndSOC:              sp.EndSOC,
		ReserveSOC:          sp.ReserveSOC,
		LoadKWH:             sp.LoadKWH,
		SolarKWH:            sp.SolarKWH,
		SolarUncertaintyKWH: sp.SolarUncertaintyKWH,
		GridImportKWH:       sp.GridImportKWH,
		GridExportKWH:       sp.GridExportKWH,
		CostDollars:         sp.CostDollars,
	}
}

// CompactForStorage returns a copy of the Action optimized for Firestore storage,
// setting Location from SystemTimestamp, converting Plan.Periods into Plan.ShortPeriods,
// and zstd-compressing the Plan JSON into PlanZstd.
func (a Action) CompactForStorage(ctx context.Context) Action {
	if !a.SystemTimestamp.IsZero() {
		a.Location = a.SystemTimestamp.Location().String()
	}
	if a.Plan != nil {
		planCopy := *a.Plan
		if len(planCopy.Periods) > 0 {
			planCopy.ShortPeriods = make([]ShortPlanPeriod, len(planCopy.Periods))
			for i, p := range planCopy.Periods {
				planCopy.ShortPeriods[i] = p.toShort()
			}
		}
		planCopy.Periods = nil
		if raw, err := json.Marshal(planCopy); err == nil {
			a.PlanZstd = planZstdEnc.EncodeAll(raw, make([]byte, 0, len(raw)/4))
			a.Plan = nil
			a.compressedPlan = nil
			a.planLocation = nil
		} else {
			log.Ctx(ctx).ErrorContext(ctx, "failed to marshal action plan for storage compression",
				slog.Time("timestamp", a.Timestamp),
				slog.Any("error", err),
			)
			a.PlanZstd = nil
			a.Plan = &planCopy
		}
	} else if len(a.compressedPlan) > 0 && len(a.PlanZstd) == 0 {
		a.PlanZstd = a.compressedPlan
		a.compressedPlan = nil
		a.planLocation = nil
	}
	return a
}

func inLoc(t time.Time, loc *time.Location) time.Time {
	if t.IsZero() || loc == nil {
		return t
	}
	return t.In(loc)
}

func expandPlan(plan *Plan, loc *time.Location) {
	if plan == nil {
		return
	}
	if plan.Note != nil {
		plan.Note.WindowStart = inLoc(plan.Note.WindowStart, loc)
		plan.Note.WindowEnd = inLoc(plan.Note.WindowEnd, loc)
	}
	if len(plan.ShortPeriods) > 0 {
		plan.Periods = make([]PlanPeriod, len(plan.ShortPeriods))
		for i, sp := range plan.ShortPeriods {
			plan.Periods[i] = sp.toPlanPeriod(loc)
		}
		plan.ShortPeriods = nil
	}
}

// HasPlan reports whether this Action has either an already-loaded Plan
// or a compressed Plan waiting to be lazily loaded via LoadPlan.
func (a Action) HasPlan() bool {
	return a.Plan != nil || len(a.compressedPlan) > 0 || len(a.PlanZstd) > 0
}

// LoadPlan lazily decompresses and unmarshals the stored zstd-compressed Plan
// into Action.Plan if it has not already been loaded. It is safe to call
// repeatedly and is a no-op when no compressed plan is present.
func (a *Action) LoadPlan() error {
	if a == nil || a.Plan != nil {
		return nil
	}
	raw := a.compressedPlan
	if len(raw) == 0 {
		raw = a.PlanZstd
	}
	if len(raw) == 0 {
		return nil
	}
	decompressed, err := planZstdDec.DecodeAll(raw, nil)
	if err != nil {
		return fmt.Errorf("failed to decompress action plan: %w", err)
	}
	var plan Plan
	if err := json.Unmarshal(decompressed, &plan); err != nil {
		return fmt.Errorf("failed to unmarshal action plan: %w", err)
	}
	loc := a.planLocation
	if loc == nil && a.Location != "" {
		loc = common.LoadLocationOr(a.Location, nil)
	}
	expandPlan(&plan, loc)
	a.Plan = &plan
	a.compressedPlan = nil
	a.PlanZstd = nil
	a.planLocation = nil
	return nil
}

// ExpandFromStorage restores the Action's time.Location on all local timestamps.
// For legacy uncompressed actions with Plan populated, it expands Plan.ShortPeriods
// into Plan.Periods in place. For compressed actions with PlanZstd populated, it
// moves PlanZstd into an unexported field so callers can lazily inflate Plan via
// LoadPlan without decompressing every historical action on read.
func (a *Action) ExpandFromStorage() {
	var loc *time.Location
	if a.Location != "" {
		loc = common.LoadLocationOr(a.Location, nil)
		a.Location = ""
	}
	a.SystemTimestamp = inLoc(a.SystemTimestamp, loc)
	a.SystemStatus.Timestamp = inLoc(a.SystemStatus.Timestamp, loc)
	a.HitDeficitAt = inLoc(a.HitDeficitAt, loc)
	a.HitCapacityAt = inLoc(a.HitCapacityAt, loc)
	a.HitBufferedDeficitAt = inLoc(a.HitBufferedDeficitAt, loc)
	a.HitThresholdDeficitAt = inLoc(a.HitThresholdDeficitAt, loc)
	if a.CurrentPrice != nil {
		a.CurrentPrice.TSStart = inLoc(a.CurrentPrice.TSStart, loc)
		a.CurrentPrice.TSEnd = inLoc(a.CurrentPrice.TSEnd, loc)
	}
	if a.FuturePrice != nil {
		a.FuturePrice.TSStart = inLoc(a.FuturePrice.TSStart, loc)
		a.FuturePrice.TSEnd = inLoc(a.FuturePrice.TSEnd, loc)
	}
	for i := range a.SystemStatus.Alarms {
		a.SystemStatus.Alarms[i].Timestamp = inLoc(a.SystemStatus.Alarms[i].Timestamp, loc)
	}
	for i := range a.SystemStatus.Storms {
		a.SystemStatus.Storms[i].TSStart = inLoc(a.SystemStatus.Storms[i].TSStart, loc)
		a.SystemStatus.Storms[i].TSEnd = inLoc(a.SystemStatus.Storms[i].TSEnd, loc)
	}
	for i := range a.SystemStatus.VPPEvents {
		a.SystemStatus.VPPEvents[i].TSStart = inLoc(a.SystemStatus.VPPEvents[i].TSStart, loc)
		a.SystemStatus.VPPEvents[i].TSEnd = inLoc(a.SystemStatus.VPPEvents[i].TSEnd, loc)
	}
	if len(a.PlanZstd) > 0 {
		a.compressedPlan = a.PlanZstd
		a.PlanZstd = nil
		a.planLocation = loc
	} else if a.Plan != nil {
		expandPlan(a.Plan, loc)
	}
}
