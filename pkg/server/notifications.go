package server

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/raterudder/raterudder/pkg/common"
	"github.com/raterudder/raterudder/pkg/controller"
	"github.com/raterudder/raterudder/pkg/ess"
	"github.com/raterudder/raterudder/pkg/feats"
	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/storage"
	"github.com/raterudder/raterudder/pkg/types"
	"golang.org/x/crypto/hkdf"
	"golang.org/x/sync/errgroup"
)

var ffNotifications = feats.Bool("notifications", false)

// Tunable notification thresholds for anomaly detection.
// These constants are grouped here for easy iteration and simulation against actual site history.
//
// NOTE: Keep notification help copy, summary previews, and any static frontend constants in
// web/src/components/NotificationModal.tsx synchronized whenever these thresholds or rules change.
const (
	// defaultSummaryFlavor is the default notification flavor for morning and evening summaries.
	defaultSummaryFlavor = "home_planner"

	// Default duration to wait before verifying a grid outage isn't a temporary blip.
	defaultGridOutageDelay = 5 * time.Minute

	// Maximum age of a quiet-period suppressed grid restoration event to still alert upon wakeup.
	maxDeferredGridRestoredAge = 1 * time.Hour

	// Deduplication window for VPP dispatches (allows separate morning/evening events).
	vppDispatchDeduplicationWindow = 5 * time.Hour

	// Minimum battery SOC increase (%) required to mention a projected peak in the morning summary.
	morningSummaryMinPeakDeltaSOC = 5.0

	// Multiplier for price surge to be considered a significant change (at least 20% higher than previous alert).
	priceSpikeSignificantMultiplier = 1.20

	// Escalated percentile tiers required for re-alerting within 1-6 hours on significant change.
	// Within 1 to 6 hours of a previous alert, a new alert is only sent if the price is at least 20%
	// higher than the previous alerted peak price AND meets these higher percentile thresholds.
	priceSpikeEscalatedPercentileLow    = 0.98 // Top 2% of all hours
	priceSpikeEscalatedPercentileMedium = 0.95 // Top 5% of all hours
	priceSpikeEscalatedPercentileHigh   = 0.95 // Top 5% of all hours

	// Minimum absolute price ($/kWh) before any price spike alert can trigger.
	// Prevents alerts during extremely cheap periods (e.g., prices jumping from 2¢ to 4¢/kWh).
	priceSpikeAbsoluteFloorDollarsPerKWH = 0.18

	// Minimum delta ($/kWh) that upcoming price must exceed the reference price to be considered a spike.
	// Low sensitivity alerts only on large surges ($0.10/kWh above reference);
	// Medium alerts on moderate surges ($0.05/kWh); High alerts on smaller surges ($0.03/kWh).
	priceSpikeMinDeltaLow    = 0.10
	priceSpikeMinDeltaMedium = 0.05
	priceSpikeMinDeltaHigh   = 0.03

	// Percentile of historical prices required to qualify as a price spike:
	// - High sensitivity: Top 10% (0.90) of all-hours AND time-of-day relative (+/- 1 hour buffer) with lower delta ($0.03/kWh).
	// - Medium sensitivity: Top 10% (0.90) of all-hours AND time-of-day relative (+/- 1 hour buffer) with moderate delta ($0.05/kWh).
	// - Low sensitivity: Top 5% (0.95) of all-hours AND time-of-day relative (+/- 1 hour buffer) with large delta ($0.10/kWh).
	priceSpikePercentileLow    = 0.95
	priceSpikePercentileMedium = 0.90
	priceSpikePercentileHigh   = 0.90

	// Maximum absolute all-in price ($/kWh) before any price dip alert can trigger.
	// Prevents alerts when rates drop from a high peak to a normal rate (e.g. $0.30 to $0.12/kWh).
	priceDipAbsoluteCeilingDollarsPerKWH = 0.04

	// When the all-in price is negative (< $0.00/kWh), we require only half the normal delta below reference
	// and relax the percentile threshold so negative pricing events trigger more readily.
	priceDipNegativeDeltaMultiplier = 0.50
	priceDipNegativePercentile      = 0.20 // Bottom 20% of all hours when all-in price is negative

	// Minimum price increase ($/kWh) to a positive rate within the next hour required to suppress a price dip alert.
	// If the next hour remains negative (e.g. -$0.05 to -$0.04) or increases by <= $0.011 (e.g. -$0.001 to $0.001),
	// the dip alert is still sent.
	priceDipMaxNextHourIncreaseDollarsPerKWH = 0.011

	// Minimum weather forecast solar (kW) required before solar underproduction is evaluated.
	solarUnderproductionMinForecastKW = 3.0

	// Minimum absolute deficit (kW) between forecast and actual generation to trigger alert.
	solarUnderproductionMinDeficitKW = 2.5

	// Ratio of actual generation to forecasted generation below which an alert is triggered.
	// Low sensitivity alerts only on severe shortfalls; high sensitivity alerts on moderate shortfalls.
	solarUnderproductionRatioLow    = 0.15 // 15% of forecast (severe underproduction / inverter offline)
	solarUnderproductionRatioMedium = 0.30 // 30% of forecast (moderate underproduction / partial string failure)
	solarUnderproductionRatioHigh   = 0.50 // 50% of forecast (noticeable underproduction / dirty panels)

	// Maximum cloud cover percentage above which underproduction alerts are suppressed (clouds explain deficit).
	solarUnderproductionMaxCloudCoverPercent = 60.0

	// highHomeLoadMinPriceDropDollarsPerKWH is the minimum price difference ($/kWh) required
	// to advise the user to wait for an upcoming cheaper rate. Smaller price drops (e.g. 1-4¢)
	// do not warrant behavioral changes or deferred appliance usage.
	highHomeLoadMinPriceDropDollarsPerKWH = 0.05

	// highHomeLoadSolarCoverageToleranceKW is the tolerance (in kW) above which solar is considered to cover home load.
	highHomeLoadSolarCoverageToleranceKW = 1.0

	// highHomeLoadPeakToAverageFactor scales the Time-of-Day baseline to account for peak-to-average appliance duty cycles.
	highHomeLoadPeakToAverageFactor = 1.30

	// highHomeLoadMinUsableBatteryKWH is the minimum usable energy above reserve required to alert before depletion.
	highHomeLoadMinUsableBatteryKWH = 1.5

	// highHomeLoadMaxChronicReserveRatio is the maximum ratio of hours at reserve around the time of day (+/- 1 hour)
	// over prior days above which at-reserve alerts are suppressed.
	highHomeLoadMaxChronicReserveRatio = 0.35

	// Minimum absolute load (kW) required before high home load alert can trigger for each sensitivity level.
	// Since HomeKW represents instantaneous power rather than hourly energy, these floors prevent routine single-appliance
	// cycling (like central AC units pulling 2.5-3.5 kW) from triggering alerts.
	//
	// Option A (Active): High = 3.5 kW, Medium = 4.5 kW, Low = 6.0 kW.
	//   - September simulation across 34 active sites showed a 17% reduction in fleet noise on Medium (4.1 alerts/mo avg)
	//     and 30% reduction on Low (2.5 alerts/mo avg), completely eliminating spurious AC alerts on sites like chemwiz78 and darryldaviddixon.
	//
	// Option B (Alternative for even quieter operation): High = 4.0 kW, Medium = 5.0 kW, Low = 7.0 kW.
	//   - Would require a dedicated heavy heating load (electric dryer, water heater, EV charger) to trigger Medium (3.9 alerts/mo avg),
	//     and reduced Low sensitivity alerts by 43% (2.0 alerts/mo avg).
	highHomeLoadMinAbsoluteKWLow    = 6.0
	highHomeLoadMinAbsoluteKWMedium = 4.5
	highHomeLoadMinAbsoluteKWHigh   = 3.5

	// Percentiles for Time-of-Day (TOD) window [H-1, H, H+1].
	highHomeLoadTODPercentileLow    = 0.95
	highHomeLoadTODPercentileMedium = 0.90
	highHomeLoadTODPercentileHigh   = 0.80

	// Cooldown window between high home load alerts.
	highHomeLoadCooldownWindow = 6 * time.Hour
)

// decodeBase64Key decodes a base64 string using base64.RawURLEncoding (RFC 7515 / RFC 8291).
func decodeBase64Key(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(strings.TrimSpace(s), "="))
}

// parseVAPIDPrivateKey parses a base64-encoded 32-byte ECDSA P-256 private key scalar.
func parseVAPIDPrivateKey(privateKeyStr string) (*ecdsa.PrivateKey, string, error) {
	privBytes, err := decodeBase64Key(privateKeyStr)
	if err != nil {
		return nil, "", fmt.Errorf("failed to decode private key base64: %w", err)
	}

	if len(privBytes) != 32 {
		return nil, "", fmt.Errorf("invalid private key length: expected 32 bytes, got %d", len(privBytes))
	}

	ecdhKey, err := ecdh.P256().NewPrivateKey(privBytes)
	if err != nil {
		return nil, "", fmt.Errorf("failed to parse private key scalar: %w", err)
	}

	pubBytes := ecdhKey.PublicKey().Bytes()
	publicKeyStr := base64.RawURLEncoding.EncodeToString(pubBytes)

	priv, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), privBytes)
	if err != nil {
		return nil, "", fmt.Errorf("failed to parse ecdsa private key: %w", err)
	}

	return priv, publicKeyStr, nil
}

// generateMorningSummary generates copy for the morning summary report based on selected flavor.
func generateMorningSummary(
	ctx context.Context,
	flavor string,
	currentStatus types.SystemStatus,
	todayForecastKWH float64,
	yesterdayActualKWH float64,
	peakSolarKWH float64,
	hitCapacityAt time.Time,
	projectedPeakSOC float64,
	timeLoc *time.Location,
) (string, string) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeLoc == nil {
		timeLoc = time.UTC
	}
	if projectedPeakSOC <= 0 {
		projectedPeakSOC = currentStatus.BatterySOC
	}

	currentEnergyKWH := currentStatus.BatterySOC * currentStatus.BatteryCapacityKWH / 100.0

	deltaPct := 0.0
	hasYesterday := yesterdayActualKWH > 0.5
	if hasYesterday {
		deltaPct = ((todayForecastKWH - yesterdayActualKWH) / yesterdayActualKWH) * 100.0
	}

	var relWording string
	if !hasYesterday {
		relWording = fmt.Sprintf("%.1f kWh expected", todayForecastKWH)
	} else if deltaPct >= 10.0 {
		relWording = fmt.Sprintf("+%.0f%% vs yesterday", deltaPct)
	} else if deltaPct <= -10.0 {
		relWording = fmt.Sprintf("%.0f%% vs yesterday", deltaPct)
	} else {
		relWording = "similar to yesterday"
	}

	hitCapacityStr := ""
	if !hitCapacityAt.IsZero() {
		hitCapacityStr = hitCapacityAt.In(timeLoc).Format("3:04 PM")
	}

	solarRatio := 0.0
	if peakSolarKWH > 0 {
		solarRatio = todayForecastKWH / peakSolarKWH
	} else if todayForecastKWH > 0 {
		solarRatio = 1.0
	}

	var title, body string
	switch flavor {
	case "home_planner":
		if solarRatio >= 0.80 {
			if hitCapacityStr != "" {
				title = "☀️ Great Solar Day Ahead"
			} else {
				title = "☀️ Clear Skies Ahead"
			}
		} else if solarRatio >= 0.45 {
			title = "⛅ Moderate Solar Outlook"
		} else {
			title = "☁️ Low Solar Outlook"
		}

		if hitCapacityStr != "" {
			body = fmt.Sprintf("Battery at %.0f%%. Full battery expected by %s.", currentStatus.BatterySOC, hitCapacityStr)
		} else if solarRatio >= 0.80 {
			if projectedPeakSOC >= currentStatus.BatterySOC+morningSummaryMinPeakDeltaSOC {
				body = fmt.Sprintf("Battery at %.0f%% (peaking ~%.0f%%). Strong solar today (%s) will help cover daytime home usage.", currentStatus.BatterySOC, projectedPeakSOC, relWording)
			} else {
				body = fmt.Sprintf("Battery at %.0f%%. Strong solar today (%s) will help cover daytime home usage.", currentStatus.BatterySOC, relWording)
			}
		} else if solarRatio >= 0.45 {
			if projectedPeakSOC >= currentStatus.BatterySOC+morningSummaryMinPeakDeltaSOC {
				body = fmt.Sprintf("Battery at %.0f%% (peaking ~%.0f%%). Moderate solar expected today (%s).", currentStatus.BatterySOC, projectedPeakSOC, relWording)
			} else {
				body = fmt.Sprintf("Battery at %.0f%%. Moderate solar expected today (%s); solar will help cover baseline load.", currentStatus.BatterySOC, relWording)
			}
		} else {
			body = fmt.Sprintf("Battery at %.0f%%. Solar will be limited today (%s). Consider avoiding heavy loads.", currentStatus.BatterySOC, relWording)
		}

	case "executive":
		title = fmt.Sprintf("☀️ %.1f kWh Solar Expected • 🔋 %.0f%% SOC", todayForecastKWH, currentStatus.BatterySOC)
		if hitCapacityStr != "" {
			if solarRatio >= 0.70 {
				body = fmt.Sprintf("Great solar today; battery will fully top off by %s.", hitCapacityStr)
			} else {
				body = fmt.Sprintf("Battery will reach full charge by %s (%s).", hitCapacityStr, relWording)
			}
		} else if projectedPeakSOC >= currentStatus.BatterySOC+morningSummaryMinPeakDeltaSOC {
			body = fmt.Sprintf("Solar expected: %.1f kWh (%s). Battery projected to reach ~%.0f%%.", todayForecastKWH, relWording, projectedPeakSOC)
		} else {
			body = fmt.Sprintf("Solar limited today (%s); battery will supply home without charging.", relWording)
		}

	case "pilot":
		title = "🤖 RateRudder: Morning Outlook"
		if hitCapacityStr != "" {
			body = fmt.Sprintf("Battery at %.0f%%. Forecast shows %.1f kWh solar refilling battery by %s. Optimizing daytime self-consumption.", currentStatus.BatterySOC, todayForecastKWH, hitCapacityStr)
		} else if projectedPeakSOC >= currentStatus.BatterySOC+morningSummaryMinPeakDeltaSOC {
			body = fmt.Sprintf("Battery at %.0f%% (peaking ~%.0f%%). Forecast shows %.1f kWh solar today. Optimizing self-consumption to defend peak hours.", currentStatus.BatterySOC, projectedPeakSOC, todayForecastKWH)
		} else {
			body = fmt.Sprintf("Battery at %.0f%%. Solar limited (%.1f kWh). Preserving battery reserve to defend peak pricing hours.", currentStatus.BatterySOC, todayForecastKWH)
		}

	case "metrics_heavy":
		fallthrough
	default:
		title = fmt.Sprintf("🔋 %.0f%% SOC (%.1f kWh) • ☀️ %.1f kWh Solar", currentStatus.BatterySOC, currentEnergyKWH, todayForecastKWH)
		if hitCapacityStr != "" {
			body = fmt.Sprintf("Forecast: %s. Full charge expected by %s.", relWording, hitCapacityStr)
		} else if projectedPeakSOC >= currentStatus.BatterySOC+morningSummaryMinPeakDeltaSOC {
			body = fmt.Sprintf("Forecast: %s. Battery projected to peak at ~%.0f%% today.", relWording, projectedPeakSOC)
		} else {
			body = fmt.Sprintf("Forecast: %s. Battery not projected to charge today (currently %.0f%%).", relWording, currentStatus.BatterySOC)
		}
	}

	log.Ctx(ctx).DebugContext(ctx, "generated morning summary",
		slog.String("flavor", flavor),
		slog.Float64("batterySOC", currentStatus.BatterySOC),
		slog.Float64("batteryCapacityKWH", currentStatus.BatteryCapacityKWH),
		slog.Float64("currentEnergyKWH", currentEnergyKWH),
		slog.Float64("todayForecastKWH", todayForecastKWH),
		slog.Float64("yesterdayActualKWH", yesterdayActualKWH),
		slog.Float64("peakSolarKWH", peakSolarKWH),
		slog.Float64("solarRatio", solarRatio),
		slog.Float64("deltaPct", deltaPct),
		slog.String("relWording", relWording),
		slog.String("hitCapacityAt", hitCapacityStr),
		slog.Float64("projectedPeakSOC", projectedPeakSOC),
		slog.String("title", title),
		slog.String("body", body),
	)

	return title, body
}

// generateEveningSummary generates copy for the evening summary report based on selected flavor.
func generateEveningSummary(
	ctx context.Context,
	flavor string,
	currentStatus types.SystemStatus,
	todayActualSolarKWH float64,
	todayHomeUsageKWH float64,
	todayGridExportKWH float64,
	todayGridImportKWH float64,
	minBatterySOC float64,
	hitDeficitAt time.Time,
	scheduledChargeAt time.Time,
	timeLoc *time.Location,
) (string, string) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeLoc == nil {
		timeLoc = time.UTC
	}
	currentEnergyKWH := currentStatus.BatterySOC * currentStatus.BatteryCapacityKWH / 100.0

	var deficitStr string
	if !hitDeficitAt.IsZero() {
		deficitStr = hitDeficitAt.In(timeLoc).Format("3:04 PM")
	}
	var chargeStr string
	if !scheduledChargeAt.IsZero() {
		chargeStr = scheduledChargeAt.In(timeLoc).Format("3:04 PM")
	}

	reserveThreshold := minBatterySOC
	if reserveThreshold <= 0 {
		reserveThreshold = 20.0
	}

	isLowReserve := currentStatus.BatterySOC <= reserveThreshold+2.0 ||
		(!hitDeficitAt.IsZero() && !currentStatus.Timestamp.IsZero() && hitDeficitAt.Before(currentStatus.Timestamp.In(timeLoc).Add(30*time.Minute)))

	var title, body string
	switch flavor {
	case "home_planner":
		title = "🌙 Evening Energy Wrap-up"
		if !scheduledChargeAt.IsZero() {
			body = fmt.Sprintf("Battery at %.0f%% (%.1f kWh). Scheduled to charge from the grid at ~%s.", currentStatus.BatterySOC, currentEnergyKWH, chargeStr)
		} else if isLowReserve {
			body = fmt.Sprintf("Battery at %.0f%% (%.1f kWh). Reserve is low; home will switch to grid power shortly.", currentStatus.BatterySOC, currentEnergyKWH)
		} else if hitDeficitAt.IsZero() {
			body = fmt.Sprintf("Battery at %.0f%% (%.1f kWh). Projected to power home through the night until tomorrow's solar.", currentStatus.BatterySOC, currentEnergyKWH)
		} else {
			body = fmt.Sprintf("Battery at %.0f%% (%.1f kWh). Projected to supply home until ~%s.", currentStatus.BatterySOC, currentEnergyKWH, deficitStr)
		}

	case "executive":
		title = fmt.Sprintf("🌙 %.1f kWh Solar Today • 🔋 %.0f%% SOC", todayActualSolarKWH, currentStatus.BatterySOC)
		if todayGridExportKWH >= 1.0 {
			body = fmt.Sprintf("Solar generated %.1f kWh today with %.1f kWh exported to the grid. Battery entering night at %.0f%%.", todayActualSolarKWH, todayGridExportKWH, currentStatus.BatterySOC)
		} else if todayHomeUsageKWH > 0 && todayActualSolarKWH >= todayHomeUsageKWH {
			body = fmt.Sprintf("Solar generated %.1f kWh today, fully covering home needs. Battery entering night at %.0f%%.", todayActualSolarKWH, currentStatus.BatterySOC)
		} else if todayHomeUsageKWH > 0 && todayActualSolarKWH > 0.5 {
			coveragePct := (todayActualSolarKWH / todayHomeUsageKWH) * 100.0
			body = fmt.Sprintf("Solar generated %.1f kWh today (covered %.0f%% of home use). Battery entering night at %.0f%%.", todayActualSolarKWH, coveragePct, currentStatus.BatterySOC)
		} else {
			body = fmt.Sprintf("Home used %.1f kWh today with minimal solar. Battery entering night at %.0f%%.", todayHomeUsageKWH, currentStatus.BatterySOC)
		}

	case "pilot":
		title = "🤖 RateRudder: Evening Wrap-up"
		if !scheduledChargeAt.IsZero() {
			body = fmt.Sprintf("Battery at %.0f%% (%.1f kWh). Scheduled to charge from the grid at ~%s.", currentStatus.BatterySOC, currentEnergyKWH, chargeStr)
		} else if isLowReserve {
			body = fmt.Sprintf("Battery at %.0f%% (%.1f kWh). Reserve is low; home will switch to grid power shortly.", currentStatus.BatterySOC, currentEnergyKWH)
		} else if hitDeficitAt.IsZero() {
			if todayActualSolarKWH >= 2.0 {
				body = fmt.Sprintf("Automated battery managed %.1f kWh solar today. Stored %.1f kWh projected to power home through sunrise.", todayActualSolarKWH, currentEnergyKWH)
			} else {
				body = fmt.Sprintf("Battery maintained %.1f kWh reserve on a low solar day. Stored energy projected to power home through sunrise.", currentEnergyKWH)
			}
		} else {
			if todayActualSolarKWH >= 2.0 {
				body = fmt.Sprintf("Automated battery managed %.1f kWh solar today. Stored %.1f kWh will supply home until ~%s.", todayActualSolarKWH, currentEnergyKWH, deficitStr)
			} else {
				body = fmt.Sprintf("Stored %.1f kWh will supply home until ~%s.", currentEnergyKWH, deficitStr)
			}
		}

	case "metrics_heavy":
		fallthrough
	default:
		title = fmt.Sprintf("🌙 %.1f kWh Solar • 🔋 %.0f%% SOC (%.1f kWh)", todayActualSolarKWH, currentStatus.BatterySOC, currentEnergyKWH)
		var flowStr string
		if todayGridExportKWH >= 1.0 {
			flowStr = fmt.Sprintf("Today: %.1f kWh solar, %.1f kWh home (%.1f kWh exported).", todayActualSolarKWH, todayHomeUsageKWH, todayGridExportKWH)
		} else if todayGridImportKWH >= 1.0 {
			flowStr = fmt.Sprintf("Today: %.1f kWh solar, %.1f kWh home (%.1f kWh imported).", todayActualSolarKWH, todayHomeUsageKWH, todayGridImportKWH)
		} else {
			flowStr = fmt.Sprintf("Today: %.1f kWh solar, %.1f kWh home.", todayActualSolarKWH, todayHomeUsageKWH)
		}

		if !scheduledChargeAt.IsZero() {
			body = fmt.Sprintf("%s Battery: %.1f kWh (scheduled to charge from grid at ~%s).", flowStr, currentEnergyKWH, chargeStr)
		} else if isLowReserve {
			body = fmt.Sprintf("%s Battery: %.1f kWh (reserve is low; home will switch to grid power shortly).", flowStr, currentEnergyKWH)
		} else if hitDeficitAt.IsZero() {
			body = fmt.Sprintf("%s Battery: %.1f kWh powers home through sunrise.", flowStr, currentEnergyKWH)
		} else {
			body = fmt.Sprintf("%s Battery: %.1f kWh powers home until ~%s.", flowStr, currentEnergyKWH, deficitStr)
		}
	}

	log.Ctx(ctx).DebugContext(ctx, "generated evening summary",
		slog.String("flavor", flavor),
		slog.Float64("batterySOC", currentStatus.BatterySOC),
		slog.Float64("batteryCapacityKWH", currentStatus.BatteryCapacityKWH),
		slog.Float64("currentEnergyKWH", currentEnergyKWH),
		slog.Float64("todayActualSolarKWH", todayActualSolarKWH),
		slog.Float64("todayHomeUsageKWH", todayHomeUsageKWH),
		slog.Float64("todayGridExportKWH", todayGridExportKWH),
		slog.Float64("todayGridImportKWH", todayGridImportKWH),
		slog.Float64("minBatterySOC", minBatterySOC),
		slog.Float64("reserveThreshold", reserveThreshold),
		slog.String("hitDeficitAt", deficitStr),
		slog.String("title", title),
		slog.String("body", body),
	)

	return title, body
}

// notificationsEnabled returns true if VAPID keys are properly configured.
func (s *Server) notificationsEnabled() bool {
	return s.vapidKey != nil && s.vapidPublicKey != ""
}

// pushPayload defines the JSON payload structure sent inside the Web Push body.
type pushPayload struct {
	Title string         `json:"title"`
	Body  string         `json:"body"`
	Tag   string         `json:"tag,omitempty"`
	Icon  string         `json:"icon"`
	Badge string         `json:"badge,omitempty"`
	Data  map[string]any `json:"data,omitempty"`
}

// pushPayloadIcon returns the icon URL for the push notification.
// For installed app / WebAPK subscriptions, Android already displays the app launcher icon on the left;
// returning a transparent icon avoids displaying a redundant duplicate icon on the right
// while preventing Chrome on Android from falling back to generating a letter monogram avatar ("R").
func pushPayloadIcon(sub types.PushSubscription) string {
	if sub.AppType == types.PushSubscriptionAppTypeWebAPK {
		// TODO: remove this after https://issues.chromium.org/issues/568852330
		return "/transparent_192.png"
	}
	return "/logo_192.png"
}

// parseWebPushKeys decodes and validates a subscriber's P-256 public key and authentication secret
// per RFC 8291 Section 3.1 (65-byte uncompressed EC point on P-256 and 16-octet auth secret).
func parseWebPushKeys(peerPublicKeyBase64, peerAuthBase64 string) (*ecdh.PublicKey, []byte, error) {
	peerPubBytes, err := decodeBase64Key(peerPublicKeyBase64)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to decode subscriber public key: %w", err)
	}
	// SEC 1 uncompressed point format: 1 byte header (0x04) + 32 bytes X + 32 bytes Y = 65 bytes
	if len(peerPubBytes) != 65 || peerPubBytes[0] != 0x04 {
		return nil, nil, errors.New("invalid subscriber public key: expected 65-byte uncompressed point")
	}
	peerPub, err := ecdh.P256().NewPublicKey(peerPubBytes)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to parse subscriber public key: %w", err)
	}

	peerAuthBytes, err := decodeBase64Key(peerAuthBase64)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to decode subscriber auth secret: %w", err)
	}
	if len(peerAuthBytes) != 16 {
		return nil, nil, errors.New("invalid subscriber auth secret: expected 16 bytes")
	}

	return peerPub, peerAuthBytes, nil
}

// encryptWebPushPayload encrypts a plaintext message for a subscriber using RFC 8291 (aes128gcm).
// Peer public keys must be 65 bytes in uncompressed EC point format (ANSI X9.62 / SEC 1: 0x04 prefix byte followed by 32 bytes X and 32 bytes Y coordinate).
func encryptWebPushPayload(plaintext []byte, peerPublicKeyBase64, peerAuthBase64 string) ([]byte, string, error) {
	peerPub, peerAuthBytes, err := parseWebPushKeys(peerPublicKeyBase64, peerAuthBase64)
	if err != nil {
		return nil, "", err
	}

	// 1. Generate local ephemeral ECDH keypair
	localPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", fmt.Errorf("failed to generate ephemeral keypair: %w", err)
	}
	localPubBytes := localPriv.PublicKey().Bytes()

	// 2. Compute shared secret
	sharedSecret, err := localPriv.ECDH(peerPub)
	if err != nil {
		return nil, "", fmt.Errorf("failed to compute shared ECDH secret: %w", err)
	}

	// 3. Generate 16-byte random salt
	salt := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, "", fmt.Errorf("failed to generate random salt: %w", err)
	}

	// 4. Derive PRK using peerAuthBytes as salt and sharedSecret as IKM
	prkHKDF := hkdf.Extract(sha256.New, sharedSecret, peerAuthBytes)

	// Derive IKM
	var keyInfo bytes.Buffer
	keyInfo.WriteString("WebPush: info\x00")
	keyInfo.Write(peerPub.Bytes())
	keyInfo.Write(localPubBytes)

	ikmReader := hkdf.Expand(sha256.New, prkHKDF, keyInfo.Bytes())
	ikm := make([]byte, 32)
	if _, err := io.ReadFull(ikmReader, ikm); err != nil {
		return nil, "", fmt.Errorf("failed to derive IKM: %w", err)
	}

	// 5. Derive Content Encryption Key (CEK) and Nonce
	prk := hkdf.Extract(sha256.New, ikm, salt)
	encoding := "aes128gcm"

	cekInfo := []byte("Content-Encoding: " + encoding + "\x00")
	cekReader := hkdf.Expand(sha256.New, prk, cekInfo)
	cek := make([]byte, 16)
	if _, err := io.ReadFull(cekReader, cek); err != nil {
		return nil, "", fmt.Errorf("failed to derive CEK: %w", err)
	}

	nonceInfo := []byte("Content-Encoding: nonce\x00")
	nonceReader := hkdf.Expand(sha256.New, prk, nonceInfo)
	nonce := make([]byte, 12)
	if _, err := io.ReadFull(nonceReader, nonce); err != nil {
		return nil, "", fmt.Errorf("failed to derive nonce: %w", err)
	}

	// 6. Encrypt with AES-GCM-128
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, "", fmt.Errorf("failed to create AES cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, "", fmt.Errorf("failed to create GCM: %w", err)
	}

	// Payload plaintext padding: append delimiter byte 0x02
	paddedPlaintext := append(plaintext, 0x02)
	ciphertext := gcm.Seal(nil, nonce, paddedPlaintext, nil)

	// 7. Construct RFC 8188 header
	// Header format:
	// salt (16 bytes) || rs (4 bytes) || idlen (1 byte) || keyid (65 bytes) || ciphertext
	const recordSize uint32 = 4096
	var buf bytes.Buffer
	buf.Write(salt)
	if len(localPubBytes) > math.MaxUint8 {
		return nil, "", fmt.Errorf("invalid local public key length: %d", len(localPubBytes))
	}
	// binary.Write to an in-memory bytes.Buffer never returns an error, so ignoring error is safe.
	_ = binary.Write(&buf, binary.BigEndian, recordSize)
	buf.WriteByte(byte(len(localPubBytes))) //nolint:gosec // length bounds checked above against math.MaxUint8
	buf.Write(localPubBytes)
	buf.Write(ciphertext)

	return buf.Bytes(), "aes128gcm", nil
}

// createVAPIDToken generates a signed JWT token for VAPID authorization (RFC 8292).
// audience specifies the push service origin URI (e.g. "https://fcm.googleapis.com").
// subject specifies the contact URI (mailto: or https:) for the application server admin.
func createVAPIDToken(privKey *ecdsa.PrivateKey, audience string, subject string, expiration time.Time) (string, error) {
	header := map[string]string{
		"typ": "JWT",
		"alg": "ES256",
	}
	headerJSON, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	headerB64 := base64.RawURLEncoding.EncodeToString(headerJSON)

	claims := map[string]any{
		"aud": audience,
		"exp": expiration.Unix(),
		"sub": subject,
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	claimsB64 := base64.RawURLEncoding.EncodeToString(claimsJSON)

	signingInput := headerB64 + "." + claimsB64
	hash := sha256.Sum256([]byte(signingInput))

	r, s, err := ecdsa.Sign(rand.Reader, privKey, hash[:])
	if err != nil {
		return "", fmt.Errorf("failed to sign VAPID token: %w", err)
	}

	// Format signature as IEEE P1363 (32 bytes R || 32 bytes S)
	rBytes := r.Bytes()
	sBytes := s.Bytes()
	sigBytes := make([]byte, 64)
	copy(sigBytes[32-len(rBytes):32], rBytes)
	copy(sigBytes[64-len(sBytes):64], sBytes)

	sigB64 := base64.RawURLEncoding.EncodeToString(sigBytes)
	return signingInput + "." + sigB64, nil
}

// webPushTopic converts a notification tag into a compliant RFC 8030 Topic header value.
// RFC 8030 Section 5.4 restricts Topic to at most 32 characters using the base64url alphabet ([A-Za-z0-9_-]).
func webPushTopic(tag string) string {
	if tag == "" {
		return ""
	}
	var clean strings.Builder
	for _, r := range tag {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			clean.WriteRune(r)
		}
	}
	s := clean.String()
	if len(s) == 0 {
		return ""
	}
	if len(s) <= 32 {
		return s
	}
	// If longer than 32 characters, derive a deterministic 22-character base64url string.
	h := sha256.Sum256([]byte(s))
	return base64.RawURLEncoding.EncodeToString(h[:16])
}

const (
	webPushTimeout                 = 10 * time.Second
	defaultUserPushDispatchTimeout = 15 * time.Second
	notificationPersistenceTimeout = 15 * time.Second
	maxConcurrentUserPushes        = 5
	maxPushEndpointLength          = 2048
	maxPushUserAgentBytes          = 512
	maxPushP256DHLength            = 128
	maxPushAuthLength              = 64
	maxDNSNameLength               = 253
)

var (
	defaultPushHTTPClient = common.SSRFSafeHTTPClient(webPushTimeout)

	// pushEndpointURLPattern enforces RFC 8030 HTTPS Web Push endpoint structure with an
	// RFC 1123 multi-label public DNS hostname, optional default HTTPS port (:443), and a
	// non-root path containing only printable ASCII URL characters (excluding '#' and '\').
	pushEndpointURLPattern = regexp.MustCompile(
		`^https://([a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)+[a-zA-Z]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(:443)?/[\x21-\x22\x24-\x5b\x5d-\x7e]+$`,
	)
)

func (s *Server) getPushHTTPClient() *http.Client {
	if s.pushHTTPClient != nil {
		return s.pushHTTPClient
	}
	return defaultPushHTTPClient
}

// validatePushSubscriptionEndpoint validates a Web Push subscription endpoint URL (RFC 8030).
// It requires an https URL on the default port ("" or "443") with a public domain host,
// a non-root path without dot segments, and no userinfo, fragments, or IP literals.
func validatePushSubscriptionEndpoint(rawEndpoint string) (*url.URL, error) {
	if rawEndpoint == "" {
		return nil, errors.New("push subscription endpoint is required")
	}
	if len(rawEndpoint) > maxPushEndpointLength {
		return nil, fmt.Errorf("push subscription endpoint must be %d characters or fewer", maxPushEndpointLength)
	}
	if strings.TrimSpace(rawEndpoint) != rawEndpoint {
		return nil, errors.New("push subscription endpoint cannot contain leading or trailing whitespace")
	}
	if strings.Contains(rawEndpoint, `\`) {
		return nil, errors.New("push subscription endpoint cannot contain backslashes")
	}
	for _, r := range rawEndpoint {
		if unicode.IsControl(r) {
			return nil, errors.New("push subscription endpoint cannot contain control characters")
		}
	}
	if !strings.HasPrefix(rawEndpoint, "https://") {
		return nil, errors.New("push subscription endpoint must use https scheme")
	}

	u, err := url.Parse(rawEndpoint)
	if err != nil {
		return nil, fmt.Errorf("invalid push subscription endpoint URL: %w", err)
	}
	if u.Scheme != "https" {
		return nil, errors.New("push subscription endpoint must use https scheme")
	}
	if u.User != nil {
		return nil, errors.New("push subscription endpoint must not contain userinfo")
	}
	port := u.Port()
	if (port != "" && port != "443") || strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("push subscription endpoint must use default https port")
	}
	if u.Fragment != "" || strings.Contains(rawEndpoint, "#") {
		return nil, errors.New("push subscription endpoint must not contain a fragment")
	}

	hostname := strings.ToLower(u.Hostname())
	if hostname == "" || strings.HasPrefix(hostname, ".") || strings.HasSuffix(hostname, ".") || strings.Contains(hostname, "..") {
		return nil, errors.New("push subscription endpoint must include a valid host")
	}
	if _, err := netip.ParseAddr(hostname); err == nil {
		return nil, errors.New("push subscription endpoint host must not be an IP address")
	}
	if hostname == "localhost" ||
		strings.HasSuffix(hostname, ".localhost") ||
		hostname == "localhost.localdomain" ||
		strings.HasSuffix(hostname, ".localdomain") ||
		strings.HasSuffix(hostname, ".local") ||
		strings.HasSuffix(hostname, ".internal") ||
		!strings.Contains(hostname, ".") {
		return nil, errors.New("push subscription endpoint host must be a public domain")
	}
	tld := hostname[strings.LastIndexByte(hostname, '.')+1:]
	allDigits := len(tld) > 0
	for i := 0; i < len(tld); i++ {
		if tld[i] < '0' || tld[i] > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		return nil, errors.New("push subscription endpoint host must not be an IP address")
	}

	if u.Path == "" || u.Path == "/" {
		return nil, errors.New("push subscription endpoint must include a non-root path")
	}
	for _, seg := range strings.Split(u.EscapedPath(), "/") {
		if seg == "." || seg == ".." {
			return nil, errors.New("push subscription endpoint must not contain dot path segments")
		}
		unescaped, err := url.PathUnescape(seg)
		if err != nil || unescaped == "." || unescaped == ".." || strings.Contains(unescaped, "/") || strings.Contains(unescaped, `\`) {
			return nil, errors.New("push subscription endpoint must not contain dot path segments")
		}
	}
	if len(hostname) > maxDNSNameLength || !pushEndpointURLPattern.MatchString(rawEndpoint) {
		return nil, errors.New("push subscription endpoint must include a valid host")
	}
	return url.Parse(rawEndpoint)
}

// sendWebPush sends an encrypted Web Push notification using RFC 8291 and RFC 8292.
func (s *Server) sendWebPush(
	ctx context.Context,
	sub types.PushSubscription,
	payload pushPayload,
	ttlSeconds int,
	urgency string,
) (int, error) {
	if !s.notificationsEnabled() {
		return 0, errors.New("notifications are not enabled on server")
	}

	parsedEndpoint, err := validatePushSubscriptionEndpoint(sub.Endpoint)
	if err != nil {
		return 0, fmt.Errorf("invalid push subscription endpoint: %w", err)
	}

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return 0, fmt.Errorf("failed to marshal push payload: %w", err)
	}

	encryptedBody, encoding, err := encryptWebPushPayload(payloadBytes, sub.Keys.P256DH, sub.Keys.Auth)
	if err != nil {
		return 0, fmt.Errorf("failed to encrypt push payload: %w", err)
	}

	audience := fmt.Sprintf("%s://%s", parsedEndpoint.Scheme, strings.ToLower(parsedEndpoint.Hostname()))

	// RFC 8292 Section 2 mandates that VAPID expiration must not be more than 24 hours in the future.
	// 12 hours provides sufficient leeway for network retries while complying with RFC requirements.
	vapidToken, err := createVAPIDToken(s.vapidKey, audience, s.vapidSubject, s.now().Add(12*time.Hour))
	if err != nil {
		return 0, fmt.Errorf("failed to generate VAPID token: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, parsedEndpoint.String(), bytes.NewReader(encryptedBody))
	if err != nil {
		return 0, fmt.Errorf("failed to create push request: %w", err)
	}

	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Encoding", encoding)
	req.Header.Set("TTL", fmt.Sprintf("%d", ttlSeconds))
	if urgency != "" {
		req.Header.Set("Urgency", urgency)
	}
	if topic := webPushTopic(payload.Tag); topic != "" {
		req.Header.Set("Topic", topic)
	}

	// Support both RFC 8292 'vapid' and modern 'WebPush' schemes
	req.Header.Set("Authorization", fmt.Sprintf("vapid t=%s, k=%s", vapidToken, s.vapidPublicKey))
	req.Header.Set("Crypto-Key", fmt.Sprintf("p256ecdsa=%s", s.vapidPublicKey))

	res, err := s.getPushHTTPClient().Do(req)
	if err != nil {
		return 0, err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		_ = res.Body.Close()
	}()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return res.StatusCode, fmt.Errorf("unexpected push status code: %d", res.StatusCode)
	}
	return res.StatusCode, nil
}

// generateNotificationLogID generates a unique ID for a notification dispatch encoding month and siteID.
// Format: <month>_<siteID>_<hash> (e.g., 2026-09_mysite_a1b2c3d4e5f67890).
func generateNotificationLogID(siteID, userID, notifType, endpoint string, ts time.Time) string {
	month := ts.UTC().Format("2006-01")
	h := sha256.Sum256(fmt.Appendf(nil, "%s:%s:%s:%s:%d", siteID, userID, notifType, endpoint, ts.UnixNano()))
	return fmt.Sprintf("%s_%s_%s", month, siteID, hex.EncodeToString(h[:8]))
}

// parseNotificationLogID extracts month, siteID, and hash from a structured notification ID (<month>_<siteID>_<hash>).
func parseNotificationLogID(id string) (month, siteID, hash string, err error) {
	// Minimum length: 7 (YYYY-MM) + 1 (_) + 1 (siteID) + 1 (_) + 16 (hash) = 26
	if len(id) < 26 || id[7] != '_' {
		return "", "", "", fmt.Errorf("invalid notification ID structure: %s", id)
	}
	month = id[:7]
	if month[4] != '-' {
		return "", "", "", fmt.Errorf("invalid month in notification ID: %s", id)
	}
	lastUnderscore := strings.LastIndex(id, "_")
	if lastUnderscore <= 7 {
		return "", "", "", fmt.Errorf("invalid notification ID delimiters: %s", id)
	}
	siteID = id[8:lastUnderscore]
	hash = id[lastUnderscore+1:]
	if siteID == "" || hash == "" {
		return "", "", "", fmt.Errorf("missing siteID or hash in notification ID: %s", id)
	}
	return month, siteID, hash, nil
}

type siteRecentNotifications struct {
	logs []types.NotificationLog
}

func (n *siteRecentNotifications) hasSentToday(userID, notifType, dateStr string, loc *time.Location, onlyDelivered bool) bool {
	if loc == nil {
		loc = time.UTC
	}
	for _, l := range n.logs {
		if l.UserID != userID || l.Type != notifType {
			continue
		}
		if onlyDelivered {
			if !l.Success || l.Muted {
				continue
			}
		} else if !l.Success && !l.Muted {
			continue
		}
		if l.TSCreated.In(loc).Format("2006-01-02") == dateStr {
			return true
		}
	}
	return false
}

func (n *siteRecentNotifications) hasSentWithin(userID, notifType string, d time.Duration, now time.Time, onlyDelivered bool) bool {
	cutoff := now.Add(-d)
	for _, l := range n.logs {
		if l.UserID != userID || l.Type != notifType {
			continue
		}
		if onlyDelivered {
			if !l.Success || l.Muted {
				continue
			}
		} else if !l.Success && !l.Muted {
			continue
		}
		if l.TSCreated.After(cutoff) {
			return true
		}
	}
	return false
}

// lastLog returns the most recent notification log matching the given criteria.
// If userID is non-empty, only logs for that user are returned.
// If onlyDelivered is true, non-delivered logs (!l.Success || l.Muted) are ignored.
// If onlyDelivered is false, valid event logs (delivered, muted, pruned dead endpoints on 404/410,
// or internal audit suppression) are returned, while transient failed delivery attempts
// (!l.Success && !l.Muted && l.Error != "" && status != 404/410) are ignored.
// If notifTypes is provided, the log's type must match one of the specified types.
func (n *siteRecentNotifications) lastLog(userID string, onlyDelivered bool, notifTypes ...string) (types.NotificationLog, bool) {
	var latest time.Time
	var latestLog types.NotificationLog
	var found bool
	for _, l := range n.logs {
		if onlyDelivered {
			if !l.Success || l.Muted {
				continue
			}
		} else {
			isPrunedEndpoint := l.StatusCode == http.StatusNotFound || l.StatusCode == http.StatusGone
			if !l.Success && !l.Muted && l.Error != "" && !isPrunedEndpoint {
				continue
			}
		}
		if userID != "" && l.UserID != userID {
			continue
		}
		if len(notifTypes) > 0 && !slices.Contains(notifTypes, l.Type) {
			continue
		}
		if !found || l.TSCreated.After(latest) {
			latest = l.TSCreated
			latestLog = l
			found = true
		}
	}
	return latestLog, found
}

func extractAlertedExtremePrice(l *types.NotificationLog, isDip bool) (float64, bool) {
	if l == nil || len(l.Metadata) == 0 {
		return 0, false
	}
	var extreme float64
	var found bool
	for _, key := range []string{"minPrice", "peakPrice", "price"} {
		if str, ok := l.Metadata[key]; ok && str != "" {
			if p, err := strconv.ParseFloat(str, 64); err == nil {
				if !isDip && p <= 0 {
					continue
				}
				if !found || (isDip && p < extreme) || (!isDip && p > extreme) {
					extreme = p
					found = true
				}
			}
		}
	}
	return extreme, found
}

func qualifiesAsPriceAnomaly(
	costDollarsPerKWH, refDollarsPerKWH float64,
	rawCostsDollarsPerKWH []float64,
	reqPercentile, minDeltaDollarsPerKWH float64,
	isDip bool,
) bool {
	if !isDip {
		pctVal := computePricePercentile(rawCostsDollarsPerKWH, reqPercentile)
		return costDollarsPerKWH >= priceSpikeAbsoluteFloorDollarsPerKWH &&
			costDollarsPerKWH >= pctVal &&
			(costDollarsPerKWH-refDollarsPerKWH) >= minDeltaDollarsPerKWH
	}
	if costDollarsPerKWH > priceDipAbsoluteCeilingDollarsPerKWH {
		return false
	}
	dipDelta := minDeltaDollarsPerKWH
	dipPct := 1.0 - reqPercentile
	if costDollarsPerKWH < 0 {
		dipDelta *= priceDipNegativeDeltaMultiplier
		if dipPct < priceDipNegativePercentile {
			dipPct = priceDipNegativePercentile
		}
	}
	pctVal := computePricePercentile(rawCostsDollarsPerKWH, dipPct)
	return costDollarsPerKWH <= pctVal && (refDollarsPerKWH-costDollarsPerKWH) >= dipDelta
}

// priceRecoveredBetween checks if electricity prices returned to normal (dropped below spike thresholds
// or rose above dip thresholds) at any point between the previous alert (start) and the candidate event (end).
func priceRecoveredBetween(
	histPrices []types.Price,
	start, end time.Time,
	rawCostsDollarsPerKWH []float64,
	reqPercentile, minDeltaDollarsPerKWH float64,
	isDip bool,
	loc *time.Location,
) bool {
	if loc == nil {
		loc = time.UTC
	}
	medianCost := computePricePercentile(rawCostsDollarsPerKWH, 0.50)
	foundAny := false
	for _, p := range histPrices {
		if p.TSStart.After(start) && p.TSStart.Before(end) {
			foundAny = true
			cost := p.DollarsPerKWH + p.GridUseDollarsPerKWH
			ref := computeTimeOfDayWindowRefPrice(histPrices, p.TSStart, loc, medianCost, isDip)
			if !qualifiesAsPriceAnomaly(cost, ref, rawCostsDollarsPerKWH, reqPercentile, minDeltaDollarsPerKWH, isDip) {
				return true
			}
		}
	}
	return !foundAny
}

// computePercentile returns the p-th percentile value (e.g. p=0.90 for 90th percentile)
// from a slice of values using nearest-rank selection over a sorted copy.
func computePercentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := make([]float64, len(values))
	copy(sorted, values)
	sort.Float64s(sorted)
	idx := int(float64(len(sorted)-1) * p)
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

// computePricePercentile returns the p-th percentile value from a slice of prices.
func computePricePercentile(prices []float64, p float64) float64 {
	return computePercentile(prices, p)
}

// computeTimeOfDayWindowRefPrice calculates the typical baseline price for a target time of day
// using historical prices from previous days within a +/- 1 hour window.
// For spikes (isDip=false), it takes the median of each day's 3-hour window maximum so adjacent lower
// shoulder hours do not dilute the peak baseline.
// For dips (isDip=true), it takes the median of each day's 3-hour window minimum (and caps at yesterday's
// minimum so consecutive days of low/negative prices do not re-alert at the same level).
func computeTimeOfDayWindowRefPrice(histPrices []types.Price, targetTime time.Time, loc *time.Location, fallback float64, isDip bool) float64 {
	if loc == nil {
		loc = time.UTC
	}
	targetLocal := targetTime.In(loc)
	targetHour := targetLocal.Hour()
	targetY, targetM, targetD := targetLocal.Date()

	prevHour := (targetHour + 23) % 24
	nextHour := (targetHour + 1) % 24

	yesterdayLocal := targetLocal.AddDate(0, 0, -1)
	yY, yM, yD := yesterdayLocal.Date()
	yesterdayDateKey := fmt.Sprintf("%04d-%02d-%02d", yY, yM, yD)

	dailyWindowCosts := make(map[string][]float64)
	for _, p := range histPrices {
		pLocal := p.TSStart.In(loc)
		pY, pM, pD := pLocal.Date()
		if pY == targetY && pM == targetM && pD == targetD {
			continue
		}
		h := pLocal.Hour()
		if h == prevHour || h == targetHour || h == nextHour {
			cost := p.DollarsPerKWH + p.GridUseDollarsPerKWH
			dateKey := fmt.Sprintf("%04d-%02d-%02d", pY, pM, pD)
			dailyWindowCosts[dateKey] = append(dailyWindowCosts[dateKey], cost)
		}
	}

	if len(dailyWindowCosts) == 0 {
		return fallback
	}

	var dailyExtremes []float64
	var yesterdayExtreme float64
	var hasYesterday bool
	for dateKey, costs := range dailyWindowCosts {
		ext := costs[0]
		for _, c := range costs[1:] {
			if (isDip && c < ext) || (!isDip && c > ext) {
				ext = c
			}
		}
		dailyExtremes = append(dailyExtremes, ext)
		if dateKey == yesterdayDateKey {
			yesterdayExtreme = ext
			hasYesterday = true
		}
	}

	medianExtreme := computePricePercentile(dailyExtremes, 0.50)
	// Only cap at yesterday's extreme for dips: if prices are negative/low for multiple days in a row,
	// we don't want to nag on Day 2 before the 7-day median catches up. For spikes, we intentionally use
	// the 7-day median so a single spike yesterday (e.g. Day 1 of a heatwave) doesn't mask a real spike today.
	if isDip && hasYesterday && yesterdayExtreme < medianExtreme {
		return yesterdayExtreme
	}
	return medianExtreme
}

// notificationTag returns the push notification tag for a given notification type and site.
// Solar underproduction, grid outages, grid restored, and daily summaries share the primary
// tag ("raterudder-" + siteID) so that alerts overwrite summaries on the user's device when
// conditions change. Price spike, price dip, VPP dispatch, and high home load alerts use distinct tags so
// they do not overwrite summaries or each other.
func notificationTag(notifType string, siteID string) string {
	switch notifType {
	case types.NotificationTypePriceSpike:
		return "raterudder-" + siteID + "-price-spike"
	case types.NotificationTypePriceDip:
		return "raterudder-" + siteID + "-price-dip"
	case types.NotificationTypeVPPDispatch:
		return "raterudder-" + siteID + "-vpp"
	case types.NotificationTypeHighHomeLoad:
		return "raterudder-" + siteID + "-high-home-load"
	default:
		return "raterudder-" + siteID
	}
}

func formatSitePushTitle(title string, siteID string, userSites []types.UserSite) string {
	if len(userSites) <= 1 || siteID == "" || siteID == types.SiteIDNone || siteID == SiteIDAll {
		return title
	}
	siteLabel := siteID
	for _, us := range userSites {
		if us.ID == siteID {
			if trimmed := strings.TrimSpace(us.Name); trimmed != "" {
				siteLabel = trimmed
			}
			break
		}
	}
	prefix := "[" + siteLabel + "] "
	if strings.HasPrefix(title, prefix) {
		return title
	}
	return prefix + title
}

func formatSitePushURL(urlPath string, siteID string) string {
	if urlPath == "" {
		urlPath = "/dashboard"
	}
	if siteID == "" || siteID == types.SiteIDNone || siteID == SiteIDAll {
		return urlPath
	}
	parsed, err := url.Parse(urlPath)
	if err != nil {
		return urlPath
	}
	q := parsed.Query()
	if !q.Has("siteID") {
		q.Set("siteID", siteID)
		parsed.RawQuery = q.Encode()
	}
	return parsed.String()
}

// dispatchPushToUser sends a push notification to all subscriptions of a user, handles dead subscription pruning, and logs.
func (s *Server) dispatchPushToUser(
	ctx context.Context,
	siteID string,
	userID string,
	notifType string,
	flavor string,
	title string,
	body string,
	urlPath string,
	metadata map[string]string,
	getUser userFetcher,
) {
	user, err := getUser(ctx, userID)
	if err != nil {
		log.Ctx(ctx).ErrorContext(ctx, "failed to get user for push notification",
			slog.String("siteID", siteID),
			slog.String("userID", userID),
			slog.String("type", notifType),
			slog.Any("error", err),
		)
		return
	}
	if len(user.Subscriptions) == 0 {
		return
	}

	subs := user.Subscriptions
	if len(subs) > storage.MaxUserPushSubscriptions {
		subs = subs[:storage.MaxUserPushSubscriptions]
	}

	pushTitle := formatSitePushTitle(title, siteID, user.Sites)
	targetURL := formatSitePushURL(urlPath, siteID)

	dispatchTimeout := s.pushDispatchTimeout
	if dispatchTimeout <= 0 {
		dispatchTimeout = defaultUserPushDispatchTimeout
	}
	dispatchCtx, cancel := context.WithTimeout(ctx, dispatchTimeout)
	defer cancel()

	nowUTC := s.now().UTC()
	results := make([]*types.NotificationLog, len(subs))
	prunedResults := make([]*types.NotificationLog, len(subs))
	g, gCtx := errgroup.WithContext(dispatchCtx)
	g.SetLimit(maxConcurrentUserPushes)

	for i, sub := range subs {
		if gCtx.Err() != nil {
			break
		}
		g.Go(func() error {
			if gCtx.Err() != nil {
				return nil
			}

			logID := generateNotificationLogID(siteID, user.ID, notifType, sub.Endpoint, nowUTC)
			payload := pushPayload{
				Title: pushTitle,
				Body:  body,
				Tag:   notificationTag(notifType, siteID),
				Icon:  pushPayloadIcon(sub),
				Badge: "/badge_96.png",
				Data: map[string]any{
					"url":      targetURL,
					"id":       logID,
					"logID":    logID,
					"metadata": metadata,
				},
			}

			statusCode, err := s.sendWebPush(gCtx, sub, payload, 14400, "normal")
			success := err == nil && (statusCode >= 200 && statusCode < 300)

			// Prune dead subscriptions on 404 or 410
			if statusCode == http.StatusNotFound || statusCode == http.StatusGone {
				log.Ctx(ctx).DebugContext(ctx, "pruning dead push subscription",
					slog.String("siteID", siteID),
					slog.String("userID", user.ID),
					slog.String("endpoint", sub.Endpoint),
					slog.Int("statusCode", statusCode),
				)
				rmCtx, rmCancel := context.WithTimeout(context.WithoutCancel(ctx), notificationPersistenceTimeout)
				rmErr := s.storage.RemoveUserPushSubscription(rmCtx, user.ID, sub.Endpoint)
				rmCancel()
				if rmErr != nil {
					log.Ctx(ctx).WarnContext(ctx, "failed to remove dead push subscription",
						slog.String("siteID", siteID),
						slog.String("userID", user.ID),
						slog.Any("error", rmErr),
					)
				}
				var errStr string
				if err != nil {
					errStr = err.Error()
				}
				prunedResults[i] = &types.NotificationLog{
					ID:         logID,
					TSCreated:  nowUTC,
					UserID:     user.ID,
					Type:       notifType,
					Flavor:     flavor,
					Title:      pushTitle,
					Body:       body,
					Success:    false,
					StatusCode: statusCode,
					Error:      errStr,
					Metadata:   metadata,
				}
				return nil
			}

			if !success {
				log.Ctx(ctx).WarnContext(ctx, "failed to send push notification",
					slog.String("siteID", siteID),
					slog.String("userID", user.ID),
					slog.String("logID", logID),
					slog.String("type", notifType),
					slog.String("flavor", flavor),
					slog.String("title", pushTitle),
					slog.Int("statusCode", statusCode),
					slog.Any("error", err),
				)
				return nil
			}

			log.Ctx(ctx).InfoContext(ctx, "sent push notification",
				slog.String("siteID", siteID),
				slog.String("userID", user.ID),
				slog.String("logID", logID),
				slog.String("type", notifType),
				slog.String("flavor", flavor),
				slog.String("title", pushTitle),
				slog.Int("statusCode", statusCode),
			)

			results[i] = &types.NotificationLog{
				ID:         logID,
				TSCreated:  nowUTC,
				UserID:     user.ID,
				Type:       notifType,
				Flavor:     flavor,
				Title:      pushTitle,
				Body:       body,
				Success:    true,
				StatusCode: statusCode,
				Metadata:   metadata,
			}
			return nil
		})
	}
	_ = g.Wait()

	var logEntries []types.NotificationLog
	for _, entry := range results {
		if entry != nil {
			logEntries = append(logEntries, *entry)
		}
	}
	if len(logEntries) == 0 {
		var prunedCount int
		var firstPruned *types.NotificationLog
		for _, pruned := range prunedResults {
			if pruned != nil {
				prunedCount++
				if firstPruned == nil {
					firstPruned = pruned
				}
			}
		}
		if prunedCount == len(subs) && firstPruned != nil {
			logEntries = append(logEntries, *firstPruned)
		}
	}
	if len(logEntries) > 0 {
		persistCtx, persistCancel := context.WithTimeout(context.WithoutCancel(ctx), notificationPersistenceTimeout)
		defer persistCancel()
		if appendErr := s.storage.AppendNotificationLogs(persistCtx, siteID, logEntries); appendErr != nil {
			log.Ctx(ctx).ErrorContext(ctx, "failed to append notification logs",
				slog.String("siteID", siteID),
				slog.String("userID", user.ID),
				slog.String("type", notifType),
				slog.Any("error", appendErr),
			)
		}
	}
}

// logMutedNotification records an audit log entry with Muted: true when an alert condition
// is triggered during a user's quiet period, without dispatching a WebPush notification.
func (s *Server) logMutedNotification(
	ctx context.Context,
	siteID string,
	userID string,
	notifType string,
	flavor string,
	title string,
	body string,
	metadata map[string]string,
) {
	nowUTC := s.now().UTC()
	logID := generateNotificationLogID(siteID, userID, notifType, "muted", nowUTC)
	logEntry := types.NotificationLog{
		ID:        logID,
		TSCreated: nowUTC,
		UserID:    userID,
		Type:      notifType,
		Flavor:    flavor,
		Title:     title,
		Body:      body,
		Success:   false,
		Muted:     true,
		Metadata:  metadata,
	}

	log.Ctx(ctx).InfoContext(ctx, "muted push notification due to quiet period",
		slog.String("siteID", siteID),
		slog.String("userID", userID),
		slog.String("logID", logID),
		slog.String("type", notifType),
		slog.String("flavor", flavor),
		slog.String("title", title),
	)

	persistCtx, persistCancel := context.WithTimeout(context.WithoutCancel(ctx), notificationPersistenceTimeout)
	defer persistCancel()
	if appendErr := s.storage.AppendNotificationLogs(persistCtx, siteID, []types.NotificationLog{logEntry}); appendErr != nil {
		log.Ctx(ctx).ErrorContext(ctx, "failed to append muted notification log",
			slog.String("siteID", siteID),
			slog.String("userID", userID),
			slog.String("type", notifType),
			slog.Any("error", appendErr),
		)
	}
}

// getSiteRecentNotifications returns recent notification logs for the past 3 days wrapped in siteRecentNotifications.
func (s *Server) getSiteRecentNotifications(ctx context.Context, siteID string, nowLocal time.Time) *siteRecentNotifications {
	logs, err := s.storage.GetNotificationLogs(ctx, siteID, nowLocal.AddDate(0, 0, -3), nowLocal.Add(1*time.Hour))
	if err != nil {
		log.Ctx(ctx).WarnContext(ctx, "failed to get recent notification logs", slog.String("siteID", siteID), slog.Any("error", err))
	}
	return &siteRecentNotifications{logs: logs}
}

// newSiteRecentNotificationsFetcher returns a lazy fetcher that retrieves and caches recent notification logs on first call.
func (s *Server) newSiteRecentNotificationsFetcher(ctx context.Context, siteID string, nowLocal time.Time) func() *siteRecentNotifications {
	var (
		mu      sync.Mutex
		fetched bool
		state   *siteRecentNotifications
	)
	return func() *siteRecentNotifications {
		mu.Lock()
		defer mu.Unlock()
		if !fetched {
			state = s.getSiteRecentNotifications(ctx, siteID, nowLocal)
			fetched = true
		}
		return state
	}
}

// userFetcher retrieves a user by ID with thread-safe caching.
type userFetcher func(ctx context.Context, userID string) (types.User, error)

// newCachedUserFetcher returns a thread-safe helper that fetches and caches users by ID for the duration of a notification cycle.
func (s *Server) newCachedUserFetcher() userFetcher {
	var mu sync.RWMutex
	cache := make(map[string]types.User)
	return func(ctx context.Context, userID string) (types.User, error) {
		mu.RLock()
		u, found := cache[userID]
		mu.RUnlock()
		if found {
			return u, nil
		}

		mu.Lock()
		defer mu.Unlock()
		if u, found := cache[userID]; found {
			return u, nil
		}
		user, err := s.storage.GetUser(ctx, userID)
		if err != nil {
			return types.User{}, err
		}
		cache[userID] = user
		return user, nil
	}
}

type notificationPlanHelper struct {
	plan *types.Plan
}

func newNotificationPlanHelper(plan *types.Plan) notificationPlanHelper {
	return notificationPlanHelper{plan: plan}
}

// todaySolarForecastKWH sums forecasted solar generation for periods starting within [todayStart, todayEnd).
func (h notificationPlanHelper) todaySolarForecastKWH(todayStart, todayEnd time.Time) float64 {
	if h.plan == nil {
		return 0
	}
	var total float64
	for _, p := range h.plan.Periods {
		if !p.TSStart.Before(todayStart) && p.TSStart.Before(todayEnd) {
			total += p.SolarKWH
		}
	}
	return total
}

// todayPeakSOC returns the maximum projected battery SOC during today's periods.
func (h notificationPlanHelper) todayPeakSOC(todayStart, todayEnd time.Time, currentSOC float64) float64 {
	peak := currentSOC
	if h.plan == nil {
		return peak
	}
	for _, p := range h.plan.Periods {
		if !p.TSStart.Before(todayStart) && p.TSStart.Before(todayEnd) {
			if p.StartSOC > peak {
				peak = p.StartSOC
			}
			if p.EndSOC > peak {
				peak = p.EndSOC
			}
		}
	}
	return peak
}

// batteryCapacityETA finds the discrete end time of the first period reaching full capacity (>= 99%) after nowLocal.
func (h notificationPlanHelper) batteryCapacityETA(nowLocal, todayEnd time.Time) (time.Time, bool) {
	if h.plan == nil {
		return time.Time{}, false
	}
	for _, p := range h.plan.Periods {
		if p.TSEnd.After(nowLocal) && p.TSStart.Before(todayEnd) {
			if p.EndSOC >= 99.0 {
				return p.TSEnd, true
			}
		}
	}
	return time.Time{}, false
}

type overnightPlanOutcome struct {
	scheduledChargeAt time.Time
	reachesReserveAt  time.Time
	lastsUntilSunrise bool
	allStandby        bool
}

func (h notificationPlanHelper) overnightPlanOutcome(
	ctx context.Context,
	nowLocal time.Time,
	siteLoc *time.Location,
	currentSOC, minSOC float64,
) overnightPlanOutcome {
	var outcome overnightPlanOutcome
	if h.plan == nil || len(h.plan.Periods) == 0 {
		return outcome
	}

	if ctx == nil {
		ctx = context.Background()
	}
	if siteLoc == nil {
		siteLoc = time.UTC
	}

	if currentSOC <= minSOC {
		outcome.reachesReserveAt = nowLocal
		log.Ctx(ctx).DebugContext(ctx, "battery already at or below reserve for overnight plan",
			slog.Time("nowLocal", nowLocal),
			slog.Float64("currentSOC", currentSOC),
			slog.Float64("minSOC", minSOC),
		)
		return outcome
	}

	tomorrowDay := nowLocal.AddDate(0, 0, 1).Day()
	var tomorrowSolarStart time.Time
	for _, p := range h.plan.Periods {
		if p.TSStart.In(siteLoc).Day() == tomorrowDay && p.SolarKWH > 0.2 {
			tomorrowSolarStart = p.TSStart
			break
		}
	}

	cutoff := tomorrowSolarStart
	if cutoff.IsZero() {
		cutoff = time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 12, 0, 0, 0, siteLoc).AddDate(0, 0, 1)
	}

	var overnightPeriods []types.PlanPeriod
	for _, p := range h.plan.Periods {
		if p.TSEnd.After(nowLocal) && p.TSStart.Before(cutoff) {
			overnightPeriods = append(overnightPeriods, p)
		}
	}

	if len(overnightPeriods) == 0 {
		log.Ctx(ctx).DebugContext(ctx, "no overnight plan periods found",
			slog.Time("nowLocal", nowLocal),
			slog.Time("cutoff", cutoff),
			slog.Time("tomorrowSolarStart", tomorrowSolarStart),
			slog.Int("totalPlanPeriods", len(h.plan.Periods)),
		)
		return outcome
	}

	// 1. Check for scheduled grid charging overnight
	for _, p := range overnightPeriods {
		if p.BatteryMode == types.BatteryModeChargeAny {
			outcome.scheduledChargeAt = p.TSStart
			log.Ctx(ctx).DebugContext(ctx, "scheduled overnight grid charge detected in plan",
				slog.Time("scheduledChargeAt", p.TSStart),
				slog.Float64("currentSOC", currentSOC),
				slog.Float64("minSOC", minSOC),
			)
			return outcome
		}
	}

	// 2. Check if all periods are Standby
	allStandby := true
	for _, p := range overnightPeriods {
		if p.BatteryMode != types.BatteryModeStandby {
			allStandby = false
			break
		}
	}
	outcome.allStandby = allStandby

	// 3. Check if battery reaches reserve before sunrise
	for _, p := range overnightPeriods {
		resSOC := p.ReserveSOC
		if resSOC <= 0 {
			resSOC = minSOC
		}
		if p.EndSOC <= resSOC {
			outcome.reachesReserveAt = p.TSEnd
			log.Ctx(ctx).DebugContext(ctx, "battery reaches reserve overnight",
				slog.Time("reachesReserveAt", p.TSEnd),
				slog.Float64("endSOC", p.EndSOC),
				slog.Float64("reserveSOC", resSOC),
				slog.Float64("currentSOC", currentSOC),
			)
			return outcome
		}
	}

	// 4. Lasts through sunrise
	outcome.lastsUntilSunrise = true
	minOvernightSOC := currentSOC
	sunriseSOC := currentSOC
	if len(overnightPeriods) > 0 {
		sunriseSOC = overnightPeriods[len(overnightPeriods)-1].EndSOC
		for _, p := range overnightPeriods {
			if p.EndSOC < minOvernightSOC {
				minOvernightSOC = p.EndSOC
			}
		}
	}
	log.Ctx(ctx).DebugContext(ctx, "battery projected to last through sunrise",
		slog.Time("nowLocal", nowLocal),
		slog.Time("cutoff", cutoff),
		slog.Time("tomorrowSolarStart", tomorrowSolarStart),
		slog.Float64("currentSOC", currentSOC),
		slog.Float64("minSOC", minSOC),
		slog.Float64("minOvernightSOC", minOvernightSOC),
		slog.Float64("sunriseSOC", sunriseSOC),
		slog.Bool("allStandby", allStandby),
		slog.Int("overnightPeriodsCount", len(overnightPeriods)),
	)
	return outcome
}

// currentSolarForecastKW returns the forecasted solar generation rate in kW for the interval covering nowLocal.
func (h notificationPlanHelper) currentSolarForecastKW(nowLocal time.Time) (float64, bool) {
	if h.plan == nil {
		return 0, false
	}
	for _, p := range h.plan.Periods {
		if !nowLocal.Before(p.TSStart) && nowLocal.Before(p.TSEnd) {
			if p.DurationHours > 0 {
				return p.SolarKWH / p.DurationHours, true
			}
			return p.SolarKWH, true
		}
	}
	return 0, false
}

type priceSpikePlanOutcome struct {
	solarCovers      bool
	isExporting      bool
	reachesReserveAt time.Time
	lastsEntireSpike bool
}

func (h notificationPlanHelper) priceSpikeGuidance(
	ctx context.Context,
	spikeStart, spikeEnd time.Time,
	currentSOC, reserveSOC float64,
) priceSpikePlanOutcome {
	var outcome priceSpikePlanOutcome
	if h.plan == nil || len(h.plan.Periods) == 0 {
		return outcome
	}

	if ctx == nil {
		ctx = context.Background()
	}

	var spikePeriods []types.PlanPeriod
	for _, p := range h.plan.Periods {
		if p.TSEnd.After(spikeStart) && p.TSStart.Before(spikeEnd) {
			spikePeriods = append(spikePeriods, p)
		}
	}
	if len(spikePeriods) == 0 {
		log.Ctx(ctx).DebugContext(ctx, "no plan periods found overlapping price spike",
			slog.Time("spikeStart", spikeStart),
			slog.Time("spikeEnd", spikeEnd),
			slog.Int("totalPlanPeriods", len(h.plan.Periods)),
		)
		return outcome
	}

	// 1. Solar coverage check
	// Check p.GridImportKWH > 0.05 directly because PlanPeriod.SolarKWH reports unbiased expected
	// solar while GridImportKWH reflects planner-cushioned SOC simulation; any grid import during
	// the spike means the plan does not expect solar + battery to cover the spike cleanly.
	var totalSolar float64
	solarCoversAll := true
	for _, p := range spikePeriods {
		totalSolar += p.SolarKWH
		if p.GridImportKWH > 0.05 {
			solarCoversAll = false
		}
	}
	if totalSolar >= 0.5 && solarCoversAll {
		outcome.solarCovers = true
		log.Ctx(ctx).DebugContext(ctx, "solar covers home load during price spike",
			slog.Time("spikeStart", spikeStart),
			slog.Time("spikeEnd", spikeEnd),
			slog.Float64("totalSolarKWH", totalSolar),
			slog.Int("spikePeriodsCount", len(spikePeriods)),
		)
		return outcome
	}

	// 2. Export arbitrage check
	for _, p := range spikePeriods {
		if p.BatteryMode == types.BatteryModeExport {
			outcome.isExporting = true
			log.Ctx(ctx).DebugContext(ctx, "battery export arbitrage scheduled during price spike",
				slog.Time("spikeStart", spikeStart),
				slog.Time("spikeEnd", spikeEnd),
				slog.Float64("currentSOC", currentSOC),
			)
			return outcome
		}
	}

	// 3. Battery endurance
	for _, p := range spikePeriods {
		res := p.ReserveSOC
		if res <= 0 {
			res = reserveSOC
		}
		if p.EndSOC <= res {
			outcome.reachesReserveAt = p.TSEnd
			log.Ctx(ctx).DebugContext(ctx, "battery reaches reserve during price spike",
				slog.Time("spikeStart", spikeStart),
				slog.Time("spikeEnd", spikeEnd),
				slog.Time("reachesReserveAt", p.TSEnd),
				slog.Float64("endSOC", p.EndSOC),
				slog.Float64("reserveSOC", res),
				slog.Float64("currentSOC", currentSOC),
			)
			return outcome
		}
	}

	outcome.lastsEntireSpike = true
	minSpikeSOC := currentSOC
	finalSOC := currentSOC
	if len(spikePeriods) > 0 {
		finalSOC = spikePeriods[len(spikePeriods)-1].EndSOC
		for _, p := range spikePeriods {
			if p.EndSOC < minSpikeSOC {
				minSpikeSOC = p.EndSOC
			}
		}
	}
	log.Ctx(ctx).DebugContext(ctx, "battery projected to last through price spike",
		slog.Time("spikeStart", spikeStart),
		slog.Time("spikeEnd", spikeEnd),
		slog.Float64("currentSOC", currentSOC),
		slog.Float64("reserveSOC", reserveSOC),
		slog.Float64("minSpikeSOC", minSpikeSOC),
		slog.Float64("finalSOC", finalSOC),
		slog.Int("spikePeriodsCount", len(spikePeriods)),
	)
	return outcome
}

func (h notificationPlanHelper) isGridChargingDuringDip(dipStart, dipEnd time.Time, currentSOC, batteryCapacityKWH float64) bool {
	if h.plan == nil || len(h.plan.Periods) == 0 || currentSOC >= 95.0 {
		return false
	}
	for _, p := range h.plan.Periods {
		if p.TSEnd.After(dipStart) && p.TSStart.Before(dipEnd) && p.BatteryMode == types.BatteryModeChargeAny {
			// if the battery is almost full then ignore
			if p.StartSOC >= 95.0 {
				continue
			}
			// ensure the battery is actually charging
			gridToBatteryKWH := p.GridImportKWH - math.Max(0, p.LoadKWH-p.SolarKWH)
			if gridToBatteryKWH < 0.5 {
				continue
			}
			// make sure the charging is significant
			if p.EndSOC > 0 || p.StartSOC > 0 {
				socGain := p.EndSOC - p.StartSOC
				if batteryCapacityKWH > 0 {
					if (socGain/100.0)*batteryCapacityKWH < 0.5 {
						continue
					}
				} else if socGain < 5.0 {
					continue
				}
			}
			return true
		}
	}
	return false
}

type dataForNotifications struct {
	settings       types.Settings
	essSystem      ess.System
	currentPrice   types.Price
	status         types.SystemStatus
	vppInfo        types.UtilityVPPInfo
	energyHistory  []types.DailyEnergyStats
	weatherHistory []types.Weather
	futurePrices   []types.Price
	plan           *types.Plan
}

// handleNotifications evaluates and dispatches any due notifications during the site update cycle.
func (s *Server) handleNotifications(
	ctx context.Context,
	siteID string,
	data *dataForNotifications,
) {
	if !ffNotifications.Enabled(ctx) || !s.notificationsEnabled() {
		return
	}

	if data == nil || len(data.settings.Notifications) == 0 {
		return
	}
	notifications := data.settings.Notifications

	siteLoc := resolveNotificationLocation(data, data.status.Timestamp)
	nowLocal := s.now().In(siteLoc)

	wg := new(sync.WaitGroup)

	getNotifState := s.newSiteRecentNotificationsFetcher(ctx, siteID, nowLocal)
	getUser := s.newCachedUserFetcher()

	// If a severe grid event or emergency occurs, the inverter is in off-grid backup
	// and forward optimization planning is skipped. Still evaluate hardware outage alerts.
	if data.status.GridUnavailable || data.status.EmergencyMode {
		s.handleGridOutageNotifications(ctx, siteID, notifications, data.status, data.essSystem, nowLocal, getNotifState, getUser)
		return
	}

	// Forecast-based notifications require a valid generated Plan, while grid restoration,
	// VPP dispatch, and high home load evaluations operate directly on live telemetry.
	hasPlan := data.plan != nil && len(data.plan.Periods) > 0
	if !hasPlan {
		log.Ctx(ctx).DebugContext(ctx, "skipping forecast notifications: missing plan",
			slog.String("siteID", siteID),
		)
	}

	if hasPlan {
		// 1. Morning Summary
		wg.Go(func() {
			s.handleMorningSummaryNotifications(ctx, siteID, notifications, data, nowLocal, getNotifState, getUser)
		})

		// 2. Evening Summary
		wg.Go(func() {
			s.handleEveningSummaryNotifications(ctx, siteID, notifications, data, nowLocal, getNotifState, getUser)
		})

		// 4. Real-Time Price Spike
		wg.Go(func() {
			s.handlePriceSpikeNotifications(ctx, siteID, notifications, data, nowLocal, getNotifState, getUser)
		})

		// 5. Unexpected Solar Underproduction
		wg.Go(func() {
			s.handleSolarUnderproductionNotifications(ctx, siteID, notifications, data, nowLocal, getNotifState, getUser)
		})
	}

	// 3. Grid Restoration & Outage
	wg.Go(func() {
		s.handleGridOutageNotifications(ctx, siteID, notifications, data.status, data.essSystem, nowLocal, getNotifState, getUser)
	})

	// 6. Unplanned VPP Dispatch
	wg.Go(func() {
		s.handleVPPDispatchNotifications(ctx, siteID, notifications, data.status, data.vppInfo, nowLocal, getNotifState, getUser)
	})

	// 7. Large Unusual Home Load
	wg.Go(func() {
		s.handleHighHomeLoadNotifications(ctx, siteID, notifications, data, nowLocal, getNotifState, getUser)
	})

	wg.Wait()
}

// handleMorningSummaryNotifications evaluates and sends morning summary push notifications.
// It summarizes the day's solar production outlook, projected battery charging milestones (e.g.
// full battery ETA), and provides tailored advice based on the user's chosen flavor.
func (s *Server) handleMorningSummaryNotifications(
	ctx context.Context,
	siteID string,
	notifications map[string]types.UserNotificationSettings,
	data *dataForNotifications,
	nowLocal time.Time,
	getNotifState func() *siteRecentNotifications,
	getUser userFetcher,
) {
	siteLoc := data.status.Timestamp.Location()
	if siteLoc == nil {
		siteLoc = time.UTC
	}
	if nowLocal.IsZero() {
		nowLocal = s.now().In(siteLoc)
	}

	todayDateStr := nowLocal.Format("2006-01-02")
	todayStart := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, siteLoc)
	todayEnd := todayStart.AddDate(0, 0, 1)

	// Calculate historical daily solar totals for days strictly before today.
	// Used to determine the historical peak solar generation day and yesterday's actual solar generation.
	dailySolarMap := make(map[string]float64)
	for _, day := range data.energyHistory {
		if !day.TSDayStart.IsZero() {
			dayStartLocal := day.TSDayStart.In(siteLoc)
			if dayStartLocal.Before(todayStart) {
				dayKey := dayStartLocal.Format("2006-01-02")
				if _, ok := dailySolarMap[dayKey]; !ok {
					dailySolarMap[dayKey] = 0
				}
			}
		}
		for _, h := range day.Hourly {
			tHour := h.TSHourStart.In(siteLoc)
			if tHour.Before(todayStart) {
				dayKey := tHour.Format("2006-01-02")
				dailySolarMap[dayKey] += h.SolarKWH
			}
		}
	}

	// Cold-start rule: if fewer than 3 days of historical data exist, do not generate morning summaries
	// because baseline solar ratios and yesterday comparisons cannot be reliably computed.
	if len(dailySolarMap) < 3 {
		return
	}

	var peakSolarKWH float64
	for _, kwh := range dailySolarMap {
		if kwh > peakSolarKWH {
			peakSolarKWH = kwh
		}
	}

	// Iterate through all users configured for this site and dispatch their morning summary
	for userID, notifConfig := range notifications {
		if !notifConfig.MorningSummaryEnabled || nowLocal.Hour() != notifConfig.MorningSummaryHour {
			continue
		}
		// Ensure only one morning summary is delivered per user per calendar day
		if getNotifState().hasSentToday(userID, types.NotificationTypeMorningSummary, todayDateStr, siteLoc, true) {
			continue
		}

		// Retrieve plan projection data for today
		planHelper := newNotificationPlanHelper(data.plan)
		todayForecastKWH := planHelper.todaySolarForecastKWH(todayStart, todayEnd)
		maxSimSOC := planHelper.todayPeakSOC(todayStart, todayEnd, data.status.BatterySOC)
		hitCapacityAt, hasHitCapacityAt := planHelper.batteryCapacityETA(nowLocal, todayEnd)

		yesterdayStart := todayStart.AddDate(0, 0, -1)
		yesterdayActualKWH := dailySolarMap[yesterdayStart.Format("2006-01-02")]

		solarRatio := 0.0
		if peakSolarKWH > 0 {
			solarRatio = todayForecastKWH / peakSolarKWH
		}

		// Populate structured metadata for client-side rendering and logging analysis
		metadata := map[string]string{
			"currentSOC":        fmt.Sprintf("%.1f", data.status.BatterySOC),
			"peakSOC":           fmt.Sprintf("%.1f", maxSimSOC),
			"solarRatio":        fmt.Sprintf("%.2f", solarRatio),
			"forecastSolarKWH":  fmt.Sprintf("%.2f", todayForecastKWH),
			"yesterdaySolarKWH": fmt.Sprintf("%.2f", yesterdayActualKWH),
		}
		if hasHitCapacityAt {
			metadata["hitCapacityAt"] = hitCapacityAt.In(siteLoc).Format(time.RFC3339)
		}

		title, body := generateMorningSummary(ctx, notifConfig.MorningSummaryFlavor, data.status, todayForecastKWH, yesterdayActualKWH, peakSolarKWH, hitCapacityAt, maxSimSOC, siteLoc)
		s.dispatchPushToUser(
			ctx,
			siteID,
			userID,
			types.NotificationTypeMorningSummary,
			notifConfig.MorningSummaryFlavor,
			title,
			body,
			"/forecast",
			metadata,
			getUser,
		)
	}
}

// handleEveningSummaryNotifications evaluates and sends evening summary push notifications.
// It summarizes today's actual performance (solar generation, home usage, grid import/export)
// and projects whether the battery will supply the home through the night or hit reserve.
func (s *Server) handleEveningSummaryNotifications(
	ctx context.Context,
	siteID string,
	notifications map[string]types.UserNotificationSettings,
	data *dataForNotifications,
	nowLocal time.Time,
	getNotifState func() *siteRecentNotifications,
	getUser userFetcher,
) {
	siteLoc := data.status.Timestamp.Location()
	if siteLoc == nil {
		siteLoc = time.UTC
	}
	if nowLocal.IsZero() {
		nowLocal = s.now().In(siteLoc)
	}

	todayDateStr := nowLocal.Format("2006-01-02")

	for userID, notifConfig := range notifications {
		if !notifConfig.EveningSummaryEnabled || nowLocal.Hour() != notifConfig.EveningSummaryHour {
			continue
		}
		// Ensure only one evening summary is delivered per user per calendar day
		if getNotifState().hasSentToday(userID, types.NotificationTypeEveningSummary, todayDateStr, siteLoc, true) {
			continue
		}

		minSOC := data.settings.GetMinBatterySOC(ctx, nowLocal, siteLoc, data.currentPrice)

		planHelper := newNotificationPlanHelper(data.plan)
		outcome := planHelper.overnightPlanOutcome(ctx, nowLocal, siteLoc, data.status.BatterySOC, minSOC)
		hitDeficitAt := outcome.reachesReserveAt
		scheduledChargeAt := outcome.scheduledChargeAt

		// Aggregate today's energy metrics from midnight up to the current hour
		todayStart := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, siteLoc)
		todayEnd := todayStart.AddDate(0, 0, 1)
		var todayActualSolarKWH, todayHomeUsageKWH, todayGridImportKWH, todayGridExportKWH float64
		for _, day := range data.energyHistory {
			for _, h := range day.Hourly {
				tHour := h.TSHourStart.In(siteLoc)
				if !tHour.Before(todayStart) && tHour.Before(todayEnd) {
					todayActualSolarKWH += h.SolarKWH
					todayHomeUsageKWH += h.HomeKWH
					todayGridImportKWH += h.GridImportKWH
					todayGridExportKWH += h.GridExportKWH
				}
			}
		}

		// Populate structured metadata for evening summary
		metadata := map[string]string{
			"currentSOC":         fmt.Sprintf("%.1f", data.status.BatterySOC),
			"todaySolarKWH":      fmt.Sprintf("%.2f", todayActualSolarKWH),
			"todayHomeUsageKWH":  fmt.Sprintf("%.2f", todayHomeUsageKWH),
			"todayGridImportKWH": fmt.Sprintf("%.2f", todayGridImportKWH),
			"todayGridExportKWH": fmt.Sprintf("%.2f", todayGridExportKWH),
		}
		if !hitDeficitAt.IsZero() {
			metadata["hitDeficitAt"] = hitDeficitAt.In(siteLoc).Format(time.RFC3339)
		}
		if !scheduledChargeAt.IsZero() {
			metadata["scheduledChargeAt"] = scheduledChargeAt.In(siteLoc).Format(time.RFC3339)
		}

		title, body := generateEveningSummary(ctx, notifConfig.EveningSummaryFlavor, data.status, todayActualSolarKWH, todayHomeUsageKWH, todayGridExportKWH, todayGridImportKWH, minSOC, hitDeficitAt, scheduledChargeAt, siteLoc)
		s.dispatchPushToUser(
			ctx,
			siteID,
			userID,
			types.NotificationTypeEveningSummary,
			notifConfig.EveningSummaryFlavor,
			title,
			body,
			"/dashboard",
			metadata,
			getUser,
		)
	}
}

// handleGridOutageNotifications evaluates and sends grid outage and restoration notifications.
func (s *Server) handleGridOutageNotifications(
	ctx context.Context,
	siteID string,
	notifications map[string]types.UserNotificationSettings,
	status types.SystemStatus,
	essSystem ess.System,
	nowLocal time.Time,
	getNotifState func() *siteRecentNotifications,
	getUser userFetcher,
) {
	hasAnyGridOutageUser := false
	for _, notifConfig := range notifications {
		if notifConfig.RealTimeAlertEnabled(notifConfig.GridOutageAlert) {
			hasAnyGridOutageUser = true
			break
		}
	}
	if !hasAnyGridOutageUser {
		return
	}
	if nowLocal.IsZero() {
		nowLocal = s.now()
	}

	// TODO: When the grid is connected and operating normally, this evaluation queries recent notification
	// logs on every routine cycle to detect transitions from an active outage to power restoration.
	// Energy history (hourly import/export totals) cannot reliably indicate whether the grid was down,
	// because homes with solar and storage frequently operate at zero import and zero export while grid-tied.
	// To avoid querying notification logs on every normal-grid cycle, consider tracking recent grid state
	// transitions in-memory on the server or persisting a lightweight grid status / transition timestamp
	// on the site record, so getNotifState() is only called when an actual transition from unavailable
	// to available has occurred.
	if !status.GridUnavailable {
		for userID, notifConfig := range notifications {
			if !notifConfig.RealTimeAlertEnabled(notifConfig.GridOutageAlert) {
				continue
			}
			lastLog, ok := getNotifState().lastLog(userID, false, types.NotificationTypeGridOutage, types.NotificationTypeGridRestored)
			if !ok {
				continue
			}

			title := "✅ Grid Power Restored"
			body := "The electric grid is back online. Your system has safely resumed normal grid-tied operation."
			metadata := map[string]string{
				"currentSOC": fmt.Sprintf("%.1f", status.BatterySOC),
			}

			// Case 1: Grid just transitioned from an active outage to restored.
			if lastLog.Type == types.NotificationTypeGridOutage {
				if notifConfig.IsInQuietPeriod(nowLocal) {
					// Power returned during quiet hours; mute the alert and record an audit log.
					s.logMutedNotification(ctx, siteID, userID, types.NotificationTypeGridRestored, "", title, body, metadata)
					continue
				}

				log.Ctx(ctx).DebugContext(ctx, "sending grid restored notification",
					slog.String("userID", userID),
					slog.Float64("batterySOC", status.BatterySOC),
					slog.String("title", title),
					slog.String("body", body),
				)
				s.dispatchPushToUser(
					ctx,
					siteID,
					userID,
					types.NotificationTypeGridRestored,
					"",
					title,
					body,
					"/dashboard",
					metadata,
					getUser,
				)
				continue
			}

			// Case 2: Grid was restored during quiet hours while the user slept.
			// The immediate notification was muted, leaving a log entry with Type == GridRestored and Muted == true.
			// We check if it was muted last time because now that quiet hours have ended (or upon wakeup evaluation),
			// we need to know if there is an unacknowledged overnight power restoration to inform the user about.
			// If power returned recently (<= 1 hour ago), we deliver a deferred notification upon wakeup.
			// If power returned several hours ago (> 1 hour ago), the event is stale—the user already woke up
			// seeing lights and appliances on—so we suppress it without sending a push notification or cluttering
			// storage with fake unsuccessful logs.
			if lastLog.Type == types.NotificationTypeGridRestored && lastLog.Muted {
				if notifConfig.IsInQuietPeriod(nowLocal) {
					continue
				}
				restoredAge := nowLocal.Sub(lastLog.TSCreated)
				if restoredAge <= maxDeferredGridRestoredAge {
					log.Ctx(ctx).InfoContext(ctx, "sending deferred grid restored notification after quiet period",
						slog.String("userID", userID),
						slog.Duration("restoredAge", restoredAge),
					)
					s.dispatchPushToUser(
						ctx,
						siteID,
						userID,
						types.NotificationTypeGridRestored,
						"",
						title,
						body,
						"/dashboard",
						metadata,
						getUser,
					)
				} else {
					log.Ctx(ctx).InfoContext(ctx, "suppressing stale deferred grid restored notification (> 1h)",
						slog.String("userID", userID),
						slog.Duration("restoredAge", restoredAge),
					)
				}
			}
		}
		return
	}

	if status.GridUnavailable && essSystem != nil {
		var outageUserIDs []string
		var mutedOutageUserIDs []string
		for userID, notifConfig := range notifications {
			if !notifConfig.RealTimeAlertEnabled(notifConfig.GridOutageAlert) {
				continue
			}

			lastLog, ok := getNotifState().lastLog(userID, false, types.NotificationTypeGridOutage, types.NotificationTypeGridRestored)
			if ok && lastLog.Type == types.NotificationTypeGridOutage {
				if !lastLog.Muted {
					log.Ctx(ctx).DebugContext(ctx, "skipping grid outage check: already alerted for outage", slog.String("userID", userID))
					continue
				}
				if notifConfig.IsInQuietPeriod(nowLocal) {
					continue
				}
			}

			if notifConfig.IsInQuietPeriod(nowLocal) {
				mutedOutageUserIDs = append(mutedOutageUserIDs, userID)
				continue
			}

			user, err := getUser(ctx, userID)
			if err != nil {
				log.Ctx(ctx).ErrorContext(ctx, "failed to get user for grid outage notification",
					slog.String("siteID", siteID),
					slog.String("userID", userID),
					slog.Any("error", err),
				)
				continue
			}

			if len(user.Subscriptions) > 0 {
				outageUserIDs = append(outageUserIDs, userID)
			}
		}

		if len(outageUserIDs) == 0 && len(mutedOutageUserIDs) == 0 {
			return
		}

		if wg := common.CtxWaitGroup(ctx); wg != nil {
			parentCtx := common.CtxWaitGroupParent(ctx)
			wg.Add(1)
			delay := s.gridOutageDelay
			if delay == 0 {
				delay = defaultGridOutageDelay
			}
			log.Ctx(ctx).DebugContext(ctx, "grid unavailable detected, launching outage verification",
				slog.Duration("delay", delay),
			)
			go func(ctx context.Context) {
				defer wg.Done()
				asyncCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), delay+30*time.Second)
				defer cancel()
				if parentCtx != nil {
					stop := context.AfterFunc(parentCtx, cancel)
					defer stop()
					if parentCtx.Err() != nil {
						cancel()
					}
				}

				select {
				case <-time.After(delay):
				case <-asyncCtx.Done():
					return
				}

				currStatus, err := essSystem.GetStatus(asyncCtx)
				if err != nil {
					log.Ctx(asyncCtx).WarnContext(asyncCtx, "failed to re-check grid status after outage delay",
						slog.String("siteID", siteID),
						slog.Any("error", err),
					)
					return
				}

				log.Ctx(asyncCtx).DebugContext(asyncCtx, "grid outage verification result",
					slog.Bool("stillDown", currStatus.GridUnavailable),
					slog.Float64("batterySOC", currStatus.BatterySOC),
				)

				if currStatus.GridUnavailable {
					hrsRemainingStr := ""
					if currStatus.HomeKW > 0.1 && currStatus.BatteryCapacityKWH > 0 {
						availKWH := currStatus.BatteryCapacityKWH * (currStatus.BatterySOC / 100.0)
						hrs := availKWH / currStatus.HomeKW
						hrsRemainingStr = fmt.Sprintf(" (~%.1f hours remaining)", hrs)
					}
					title := "⚠️ Grid Outage Detected"
					body := fmt.Sprintf("Utility grid power is currently down. Battery reserve is at %.0f%%%s.", currStatus.BatterySOC, hrsRemainingStr)
					metadata := map[string]string{
						"currentSOC": fmt.Sprintf("%.1f", currStatus.BatterySOC),
						"homeKW":     fmt.Sprintf("%.2f", currStatus.HomeKW),
					}
					for _, uID := range outageUserIDs {
						log.Ctx(asyncCtx).DebugContext(asyncCtx, "sending grid outage notification",
							slog.String("userID", uID),
							slog.Float64("batterySOC", currStatus.BatterySOC),
							slog.Float64("batteryCapacityKWH", currStatus.BatteryCapacityKWH),
							slog.Float64("homeKW", currStatus.HomeKW),
							slog.String("title", title),
							slog.String("body", body),
						)
						s.dispatchPushToUser(
							asyncCtx,
							siteID,
							uID,
							types.NotificationTypeGridOutage,
							"",
							title,
							body,
							"/dashboard",
							metadata,
							getUser,
						)
					}
					for _, uID := range mutedOutageUserIDs {
						s.logMutedNotification(asyncCtx, siteID, uID, types.NotificationTypeGridOutage, "", title, body, metadata)
					}
				} else {
					log.Ctx(asyncCtx).InfoContext(asyncCtx, "grid outage was a temporary blip (<5m), suppressed notification")
				}
			}(ctx)
		}
	}
}

func resolveNotificationLocation(data *dataForNotifications, nowLocal time.Time) *time.Location {
	if data.status.TimeLocation != "" && data.status.TimeLocation != "UTC" {
		if loc, err := common.LoadLocation(data.status.TimeLocation); err == nil {
			return loc
		}
	}
	if data.settings.ESSTimeZone != "" {
		if loc, err := common.LoadLocation(data.settings.ESSTimeZone); err == nil {
			return loc
		}
	}
	if data.status.TimeLocation == "UTC" {
		return time.UTC
	}
	if !nowLocal.IsZero() && nowLocal.Location() != nil {
		return nowLocal.Location()
	}
	return time.UTC
}

// handlePriceSpikeNotifications evaluates incoming current and forecasted electricity prices against
// historical baselines to send price spike push notifications to subscribed users.
//
// Key features:
// - Evaluates both active real-time prices and upcoming horizon forecasts.
// - Supports High, Medium, and Low sensitivity tiers:
//   - High: Triggers on top 10% of all hours without time-of-day restriction.
//   - Medium: Triggers on top 10% of all hours AND requires price to exceed the +/- 1h time-of-day baseline.
//   - Low: Triggers on top 5% of all hours AND requires price to exceed the +/- 1h time-of-day baseline.
//
// - Scans forward to detect contiguous duration and projected peak time/price.
// - Formats battery simulation outcome (solar coverage, battery capacity survival, reserve deficit ETA).
// - Enforces a tiered anti-flapping cooldown: 1-hour lockout, 1-6h surge threshold, and 6-24h drop-below check.
func (s *Server) handlePriceSpikeNotifications(
	ctx context.Context,
	siteID string,
	notifications map[string]types.UserNotificationSettings,
	data *dataForNotifications,
	nowLocal time.Time,
	getNotifState func() *siteRecentNotifications,
	getUser userFetcher,
) {
	if data == nil || (len(data.futurePrices) == 0 && data.currentPrice.TSStart.IsZero()) {
		return
	}

	// Calculate total unit electricity cost ($/kWh) including energy supply and grid delivery fees
	currentCost := data.currentPrice.DollarsPerKWH + data.currentPrice.GridUseDollarsPerKWH
	nextFutureIdx := -1
	for i, fp := range data.futurePrices {
		if data.currentPrice.TSStart.IsZero() || fp.TSStart.After(data.currentPrice.TSStart) {
			nextFutureIdx = i
			break
		}
	}
	var nextPriceCost float64
	var hasFuturePrice bool
	if nextFutureIdx >= 0 {
		hasFuturePrice = true
		nextPriceCost = data.futurePrices[nextFutureIdx].DollarsPerKWH + data.futurePrices[nextFutureIdx].GridUseDollarsPerKWH
	}

	// Fast rejection: If neither the current price nor the next future price meets the absolute spike floor
	// or absolute dip ceiling, skip history fetching and heavy evaluations entirely.
	currentCouldSpike := !data.currentPrice.TSStart.IsZero() && currentCost >= priceSpikeAbsoluteFloorDollarsPerKWH
	futureCouldSpike := hasFuturePrice && nextPriceCost >= priceSpikeAbsoluteFloorDollarsPerKWH
	currentCouldDip := !data.currentPrice.TSStart.IsZero() && currentCost <= priceDipAbsoluteCeilingDollarsPerKWH
	futureCouldDip := hasFuturePrice && nextPriceCost <= priceDipAbsoluteCeilingDollarsPerKWH
	if !currentCouldSpike && !futureCouldSpike && !currentCouldDip && !futureCouldDip {
		return
	}

	// Determine site location / timezone for day-of-week and hour-of-day evaluations
	siteLoc := resolveNotificationLocation(data, nowLocal)
	if nowLocal.IsZero() {
		nowLocal = s.now().In(siteLoc)
	} else {
		nowLocal = nowLocal.In(siteLoc)
	}

	// Filter users configured to receive price spike alerts for this site who are not in a quiet period.
	// Users in their quiet period are skipped early to avoid unnecessary history fetches, simulations,
	// user lookups, or writing useless muted logs to storage.
	var spikeUsers []struct {
		userID      string
		sensitivity string
	}
	for userID, notifConfig := range notifications {
		sensitivity := notifConfig.RealTimeAlertSensitivity(notifConfig.PriceSpikeAlert)
		if sensitivity == "" {
			continue
		}
		if notifConfig.IsInQuietPeriod(nowLocal) {
			continue
		}
		spikeUsers = append(spikeUsers, struct {
			userID      string
			sensitivity string
		}{userID: userID, sensitivity: sensitivity})
	}
	if len(spikeUsers) == 0 {
		return
	}

	// Fetch 7 full prior local days (starting at local midnight) plus today's elapsed hours
	// so the baseline always spans a complete week (5 weekdays + 2 weekend days) without slicing
	// the oldest day mid-window.
	startHist := truncateDay(nowLocal).AddDate(0, 0, -7).UTC()
	endHist := nowLocal.UTC()
	histPrices, err := s.storage.GetPriceHistory(ctx, siteID, startHist, endHist)
	if err != nil {
		log.Ctx(ctx).ErrorContext(ctx, "failed to get price history for price spike notification",
			slog.String("siteID", siteID),
			slog.Any("error", err),
		)
		return
	}
	if len(histPrices) == 0 {
		return
	}

	// Compute raw total unit costs and overall median across all historical hours
	var rawCosts []float64
	for _, p := range histPrices {
		rawCosts = append(rawCosts, p.DollarsPerKWH+p.GridUseDollarsPerKWH)
	}
	medianCost := computePricePercentile(rawCosts, 0.50)

	for _, su := range spikeUsers {
		var minDelta, reqPercentile, escalatedPercentile float64
		switch su.sensitivity {
		case "low":
			minDelta = priceSpikeMinDeltaLow
			reqPercentile = priceSpikePercentileLow
			escalatedPercentile = priceSpikeEscalatedPercentileLow
		case "high":
			minDelta = priceSpikeMinDeltaHigh
			reqPercentile = priceSpikePercentileHigh
			escalatedPercentile = priceSpikeEscalatedPercentileHigh
		case "medium":
			fallthrough
		default:
			minDelta = priceSpikeMinDeltaMedium
			reqPercentile = priceSpikePercentileMedium
			escalatedPercentile = priceSpikeEscalatedPercentileMedium
		}

		for _, isDip := range []bool{false, true} {
			if (!isDip && !currentCouldSpike && !futureCouldSpike) || (isDip && !currentCouldDip && !futureCouldDip) {
				continue
			}

			notifType := types.NotificationTypePriceSpike
			if isDip {
				notifType = types.NotificationTypePriceDip
			}

			var eventStart, eventEnd, extremeTime time.Time
			var activePrice types.Price
			var activeCost, extremeCost, refPrice float64
			var isCurrent, isFuture bool
			var refPriceCurrent, refPriceNext float64
			scanStartIdx := 0

			if !data.currentPrice.TSStart.IsZero() {
				refPriceCurrent = computeTimeOfDayWindowRefPrice(histPrices, data.currentPrice.TSStart, siteLoc, medianCost, isDip)
				isCurrent = qualifiesAsPriceAnomaly(currentCost, refPriceCurrent, rawCosts, reqPercentile, minDelta, isDip)
			}
			if isCurrent {
				activePrice = data.currentPrice
				eventStart = data.currentPrice.TSStart
				eventEnd = data.currentPrice.TSEnd
				activeCost = currentCost
				refPrice = refPriceCurrent
				if nextFutureIdx > 0 {
					scanStartIdx = nextFutureIdx
				}
			} else if hasFuturePrice {
				nextPrice := data.futurePrices[nextFutureIdx]
				refPriceNext = computeTimeOfDayWindowRefPrice(histPrices, nextPrice.TSStart, siteLoc, medianCost, isDip)
				isFuture = qualifiesAsPriceAnomaly(nextPriceCost, refPriceNext, rawCosts, reqPercentile, minDelta, isDip)
				if isFuture {
					activePrice = nextPrice
					eventStart = nextPrice.TSStart
					eventEnd = nextPrice.TSEnd
					activeCost = nextPriceCost
					refPrice = refPriceNext
					scanStartIdx = nextFutureIdx + 1
				}
			}

			if !isCurrent && !isFuture {
				log.Ctx(ctx).DebugContext(ctx, "skipping price notification: price does not qualify",
					slog.String("userID", su.userID),
					slog.String("type", notifType),
					slog.String("sensitivity", su.sensitivity),
					slog.Float64("currentCost", currentCost),
					slog.Float64("nextPriceCost", nextPriceCost),
					slog.Float64("refPriceCurrent", refPriceCurrent),
					slog.Float64("refPriceNext", refPriceNext),
					slog.Float64("minDelta", minDelta),
				)
				continue
			}

			if eventEnd.IsZero() {
				eventEnd = eventStart.Add(time.Hour)
			}
			extremeCost = activeCost
			extremeTime = eventStart

			var higherWithinHour bool
			var higherPriceCost float64
			var higherPriceStart time.Time

			// Scan forward only across contiguous qualifying slots of this same event
			// (breaking as soon as a slot is non-contiguous or returns to normal).
			for _, fp := range data.futurePrices[scanStartIdx:] {
				if fp.TSStart.Before(eventEnd) {
					continue
				}
				if fp.TSStart.Sub(eventEnd) > 15*time.Minute {
					break
				}
				fpCost := fp.DollarsPerKWH + fp.GridUseDollarsPerKWH
				fpRef := computeTimeOfDayWindowRefPrice(histPrices, fp.TSStart, siteLoc, medianCost, isDip)
				if !qualifiesAsPriceAnomaly(fpCost, fpRef, rawCosts, reqPercentile, minDelta, isDip) {
					if isDip && !fp.TSStart.After(nowLocal.Add(time.Hour)) && fpCost > 0 && fpCost-activeCost > priceDipMaxNextHourIncreaseDollarsPerKWH {
						higherWithinHour = true
						higherPriceCost = fpCost
						higherPriceStart = fp.TSStart
					}
					break
				}
				if !fp.TSEnd.IsZero() {
					eventEnd = fp.TSEnd
				} else {
					eventEnd = fp.TSStart.Add(time.Hour)
				}
				if (!isDip && fpCost > extremeCost+0.005) || (isDip && fpCost < extremeCost-0.005) {
					extremeCost = fpCost
					extremeTime = fp.TSStart
				}
			}

			if higherWithinHour {
				log.Ctx(ctx).DebugContext(ctx, "skipping price dip notification: future price is higher within an hour",
					slog.String("userID", su.userID),
					slog.Float64("activeCost", activeCost),
					slog.Float64("higherPriceCost", higherPriceCost),
					slog.Time("higherPriceStart", higherPriceStart),
					slog.Time("eventEnd", eventEnd),
				)
				continue
			}

			// Cooldown and Anti-Flapping Logic:
			// 1. Hard 1-hour lockout.
			// 2. 1h to 6h window: Only re-alert on a significant escalation.
			// 3. 6h+ window:
			//    - Spikes (6-24h): Re-alert if prices recovered in between, or if significantly higher.
			//    - Dips (6-18h): Re-alert for negative dips if prices recovered in between, or if significantly lower.
			//    - Dips (18-36h): Suppress consecutive-day re-alerts at the same level unless significantly lower.
			lastDeliveredLog, hasDelivered := getNotifState().lastLog(su.userID, true, notifType)
			if hasDelivered {
				timeSince := s.now().Sub(lastDeliveredLog.TSCreated)
				if timeSince < 1*time.Hour {
					log.Ctx(ctx).DebugContext(ctx, "skipping price notification: within 1-hour lockout cooldown",
						slog.String("userID", su.userID),
						slog.String("type", notifType),
						slog.Duration("timeSinceLastAlert", timeSince),
						slog.Time("lastAlertTime", lastDeliveredLog.TSCreated),
						slog.Float64("activeCost", activeCost),
						slog.Float64("extremeCost", extremeCost),
					)
					continue
				}

				prevExtreme, hasPrev := extractAlertedExtremePrice(&lastDeliveredLog, isDip)
				var isSignificantEscalation bool
				if !isDip {
					escalatedPctVal := computePricePercentile(rawCosts, escalatedPercentile)
					isSignificantEscalation = hasPrev && prevExtreme > 0 &&
						(extremeCost >= prevExtreme*priceSpikeSignificantMultiplier) && (extremeCost >= escalatedPctVal)
				} else {
					escalatedPctVal := computePricePercentile(rawCosts, 1.0-escalatedPercentile)
					reqDrop := minDelta
					if extremeCost < 0 {
						reqDrop *= priceDipNegativeDeltaMultiplier
					}
					isSignificantEscalation = hasPrev &&
						(prevExtreme-extremeCost) >= reqDrop &&
						(extremeCost <= escalatedPctVal || (extremeCost < 0 && prevExtreme >= 0))
				}

				if timeSince < 6*time.Hour {
					if !isSignificantEscalation {
						log.Ctx(ctx).DebugContext(ctx, "skipping price notification: escalation not significant in 1-6h window",
							slog.String("userID", su.userID),
							slog.String("type", notifType),
							slog.Duration("timeSinceLastAlert", timeSince),
							slog.Float64("prevExtreme", prevExtreme),
							slog.Float64("extremeCost", extremeCost),
						)
						continue
					}
				} else if !isDip && timeSince < 24*time.Hour {
					recovered := priceRecoveredBetween(histPrices, lastDeliveredLog.TSCreated, eventStart, rawCosts, reqPercentile, minDelta, false, siteLoc)
					if !recovered && !isSignificantEscalation {
						log.Ctx(ctx).DebugContext(ctx, "skipping price spike notification: price did not recover in 6-24h window",
							slog.String("userID", su.userID),
							slog.Duration("timeSinceLastAlert", timeSince),
							slog.Float64("prevExtreme", prevExtreme),
							slog.Float64("extremeCost", extremeCost),
						)
						continue
					}
				} else if isDip && timeSince < 18*time.Hour {
					if extremeCost < 0 {
						recovered := priceRecoveredBetween(histPrices, lastDeliveredLog.TSCreated, eventStart, rawCosts, reqPercentile, minDelta, true, siteLoc)
						if !recovered && !isSignificantEscalation {
							log.Ctx(ctx).DebugContext(ctx, "skipping price dip notification: price did not recover in 6-18h window",
								slog.String("userID", su.userID),
								slog.Duration("timeSinceLastAlert", timeSince),
								slog.Float64("prevExtreme", prevExtreme),
								slog.Float64("extremeCost", extremeCost),
							)
							continue
						}
					} else if !isSignificantEscalation {
						log.Ctx(ctx).DebugContext(ctx, "skipping price dip notification: non-negative dip within cooldown",
							slog.String("userID", su.userID),
							slog.Duration("timeSinceLastAlert", timeSince),
							slog.Float64("prevExtreme", prevExtreme),
							slog.Float64("extremeCost", extremeCost),
						)
						continue
					}
				} else if isDip && timeSince < 36*time.Hour {
					if !isSignificantEscalation {
						log.Ctx(ctx).DebugContext(ctx, "skipping price dip notification: consecutive-day dip not significantly lower",
							slog.String("userID", su.userID),
							slog.Duration("timeSinceLastAlert", timeSince),
							slog.Float64("prevExtreme", prevExtreme),
							slog.Float64("extremeCost", extremeCost),
						)
						continue
					}
				}
			}

			currentSOC := data.status.BatterySOC
			planHelper := newNotificationPlanHelper(data.plan)
			var title, firstSentence, secondSentence string
			var metadata map[string]string

			if !isDip {
				if isCurrent {
					if extremeCost >= activeCost+0.02 {
						title = fmt.Sprintf("🚨 Price Spike: $%.2f/kWh (peaking at $%.2f at %s)", activeCost, extremeCost, extremeTime.In(siteLoc).Format("3:04 PM"))
						firstSentence = fmt.Sprintf("Price is $%.2f/kWh now and expected to rise to $%.2f/kWh at %s (lasting until %s).", activeCost, extremeCost, extremeTime.In(siteLoc).Format("3:04 PM"), eventEnd.In(siteLoc).Format("3:04 PM"))
					} else {
						title = fmt.Sprintf("🚨 Price Spike: $%.2f/kWh", activeCost)
						firstSentence = fmt.Sprintf("Price is $%.2f/kWh until %s.", activeCost, eventEnd.In(siteLoc).Format("3:04 PM"))
					}
				} else {
					if extremeCost >= activeCost+0.02 {
						title = fmt.Sprintf("🚨 Price Spike Ahead: $%.2f/kWh at %s (peaking at $%.2f at %s)", activeCost, eventStart.In(siteLoc).Format("3:04 PM"), extremeCost, extremeTime.In(siteLoc).Format("3:04 PM"))
						firstSentence = fmt.Sprintf("Price is projected to reach $%.2f/kWh at %s and peak at $%.2f/kWh at %s (lasting until %s).", activeCost, eventStart.In(siteLoc).Format("3:04 PM"), extremeCost, extremeTime.In(siteLoc).Format("3:04 PM"), eventEnd.In(siteLoc).Format("3:04 PM"))
					} else {
						title = fmt.Sprintf("🚨 Price Spike Ahead: $%.2f/kWh at %s", activeCost, eventStart.In(siteLoc).Format("3:04 PM"))
						firstSentence = fmt.Sprintf("Price is projected to reach $%.2f/kWh at %s (lasting until %s).", activeCost, eventStart.In(siteLoc).Format("3:04 PM"), eventEnd.In(siteLoc).Format("3:04 PM"))
					}
				}

				secondSentence = fmt.Sprintf("Electricity rates are surging significantly above recent prices ($%.2f/kWh). RateRudder will prioritize battery power to protect your home.", refPrice)
				reserveSOC := data.settings.GetMinBatterySOC(ctx, eventStart, siteLoc, activePrice)
				if reserveSOC <= 0 {
					reserveSOC = data.settings.MinBatterySOC
				}
				spikeOutcome := planHelper.priceSpikeGuidance(ctx, eventStart, eventEnd, currentSOC, reserveSOC)
				if spikeOutcome.solarCovers {
					secondSentence = "Solar is projected to cover your home usage during the spike."
				} else if spikeOutcome.isExporting {
					secondSentence = "RateRudder is discharging battery to export power during the surge."
				} else if currentSOC <= reserveSOC {
					secondSentence = fmt.Sprintf("Battery is currently at %.0f%% reserve; your home will draw from the grid during the spike.", currentSOC)
				} else if !spikeOutcome.reachesReserveAt.IsZero() {
					secondSentence = fmt.Sprintf("Battery is at %.0f%% and will supply home until ~%s.", currentSOC, spikeOutcome.reachesReserveAt.In(siteLoc).Format("3:04 PM"))
				} else if spikeOutcome.lastsEntireSpike {
					secondSentence = fmt.Sprintf("Battery is at %.0f%% and projected to power your home through the spike.", currentSOC)
				}

				metadata = map[string]string{
					"price":      fmt.Sprintf("%.4f", activeCost),
					"peakPrice":  fmt.Sprintf("%.4f", extremeCost),
					"refPrice":   fmt.Sprintf("%.4f", refPrice),
					"currentSOC": fmt.Sprintf("%.1f", currentSOC),
					"spikeStart": eventStart.In(siteLoc).Format(time.RFC3339),
					"spikeEnd":   eventEnd.In(siteLoc).Format(time.RFC3339),
				}
			} else {
				isNegative := extremeCost < 0 || activeCost < 0
				label := "Low Price Dip"
				if isNegative {
					label = "Negative Electricity Price"
					if !isCurrent {
						label = "Negative Price"
					}
				}
				if isCurrent {
					if extremeCost <= activeCost-0.02 {
						title = fmt.Sprintf("🟢 %s: %s (dropping to %s at %s)", label, formatPriceDollarsPerKWH(activeCost), formatPriceShortDollars(extremeCost), extremeTime.In(siteLoc).Format("3:04 PM"))
						firstSentence = fmt.Sprintf("Price is %s now and expected to drop to %s at %s (lasting until %s).", formatPriceDollarsPerKWH(activeCost), formatPriceDollarsPerKWH(extremeCost), extremeTime.In(siteLoc).Format("3:04 PM"), eventEnd.In(siteLoc).Format("3:04 PM"))
					} else {
						title = fmt.Sprintf("🟢 %s: %s", label, formatPriceDollarsPerKWH(activeCost))
						firstSentence = fmt.Sprintf("Price is %s until %s.", formatPriceDollarsPerKWH(activeCost), eventEnd.In(siteLoc).Format("3:04 PM"))
					}
				} else {
					if extremeCost <= activeCost-0.02 {
						title = fmt.Sprintf("🟢 %s Ahead: %s at %s (dropping to %s at %s)", label, formatPriceDollarsPerKWH(activeCost), eventStart.In(siteLoc).Format("3:04 PM"), formatPriceShortDollars(extremeCost), extremeTime.In(siteLoc).Format("3:04 PM"))
						firstSentence = fmt.Sprintf("Price is projected to drop to %s at %s and reach %s at %s (lasting until %s).", formatPriceDollarsPerKWH(activeCost), eventStart.In(siteLoc).Format("3:04 PM"), formatPriceDollarsPerKWH(extremeCost), extremeTime.In(siteLoc).Format("3:04 PM"), eventEnd.In(siteLoc).Format("3:04 PM"))
					} else {
						title = fmt.Sprintf("🟢 %s Ahead: %s at %s", label, formatPriceDollarsPerKWH(activeCost), eventStart.In(siteLoc).Format("3:04 PM"))
						firstSentence = fmt.Sprintf("Price is projected to drop to %s at %s (lasting until %s).", formatPriceDollarsPerKWH(activeCost), eventStart.In(siteLoc).Format("3:04 PM"), eventEnd.In(siteLoc).Format("3:04 PM"))
					}
				}

				secondSentence = "Great time to charge your EV or run heavy appliances while electricity rates are unusually low."
				if isNegative {
					secondSentence = "Great time to charge your EV or run heavy appliances while electricity rates are negative."
				}
				if planHelper.isGridChargingDuringDip(eventStart, eventEnd, currentSOC, data.status.BatteryCapacityKWH) {
					secondSentence = "Great time to charge your EV or run heavy appliances; RateRudder is also charging your battery from the grid."
				}

				metadata = map[string]string{
					"price":      fmt.Sprintf("%.4f", activeCost),
					"minPrice":   fmt.Sprintf("%.4f", extremeCost),
					"refPrice":   fmt.Sprintf("%.4f", refPrice),
					"currentSOC": fmt.Sprintf("%.1f", currentSOC),
					"dipStart":   eventStart.In(siteLoc).Format(time.RFC3339),
					"dipEnd":     eventEnd.In(siteLoc).Format(time.RFC3339),
				}
			}

			body := fmt.Sprintf("%s %s", firstSentence, secondSentence)
			log.Ctx(ctx).DebugContext(ctx, "sending price notification",
				slog.String("userID", su.userID),
				slog.String("type", notifType),
				slog.String("sensitivity", su.sensitivity),
				slog.Float64("activeCost", activeCost),
				slog.Float64("extremeCost", extremeCost),
				slog.Float64("refPrice", refPrice),
				slog.Time("eventStart", eventStart),
				slog.Time("eventEnd", eventEnd),
				slog.Float64("currentSOC", currentSOC),
				slog.String("title", title),
				slog.String("body", body),
			)
			s.dispatchPushToUser(
				ctx,
				siteID,
				su.userID,
				notifType,
				su.sensitivity,
				title,
				body,
				"/forecast",
				metadata,
				getUser,
			)
		}
	}
}

func formatPriceDollarsPerKWH(dollarsPerKWH float64) string {
	if dollarsPerKWH < -0.0005 {
		return fmt.Sprintf("-$%.2f/kWh", math.Abs(dollarsPerKWH))
	}
	return fmt.Sprintf("$%.2f/kWh", math.Abs(dollarsPerKWH))
}

func formatPriceShortDollars(dollarsPerKWH float64) string {
	if dollarsPerKWH < -0.0005 {
		return fmt.Sprintf("-$%.2f", math.Abs(dollarsPerKWH))
	}
	return fmt.Sprintf("$%.2f", math.Abs(dollarsPerKWH))
}

// handleSolarUnderproductionNotifications evaluates and sends alerts when actual solar production
// drops significantly below weather-forecasted generation during peak production hours.
//
// Key safeguards:
// 1. Time window: Only evaluated during peak midday hours (11:00 AM - 3:00 PM local time).
// 2. Weather overcast suppression: If cloud cover exceeds 60%, cloud cover explains the deficit, so no alert is sent.
// 3. Active alarms/storms: Suppressed during severe weather or ESS hardware alarms.
// 4. Sensitivity tiers:
//   - Low: Triggers if actual < 50% of forecast (noticeable underproduction / dirty panels).
//   - Medium: Triggers if actual < 30% of forecast (moderate underproduction / partial string failure).
//   - High: Triggers if actual < 15% of forecast (severe underproduction / inverter tripped).
//
// 5. Absolute deficit requirement: Requires at least 2.5 kW generation shortfall to prevent micro-alerts.
func (s *Server) handleSolarUnderproductionNotifications(
	ctx context.Context,
	siteID string,
	notifications map[string]types.UserNotificationSettings,
	data *dataForNotifications,
	nowLocal time.Time,
	getNotifState func() *siteRecentNotifications,
	getUser userFetcher,
) {
	hasAnySolarUser := false
	for _, notifConfig := range notifications {
		if s := notifConfig.RealTimeAlertSensitivity(notifConfig.SolarUnderproductionAlert); s != "" {
			hasAnySolarUser = true
			break
		}
	}
	// Restrict evaluation to peak solar hours (11 AM to 3 PM) and suppress during active storms or alarms
	if !hasAnySolarUser {
		return
	}
	if nowLocal.Hour() < 11 || nowLocal.Hour() > 15 {
		log.Ctx(ctx).DebugContext(ctx, "skipping solar underproduction check: outside peak solar hours (11am-3pm)",
			slog.Int("hour", nowLocal.Hour()),
		)
		return
	}
	if len(data.status.Storms) > 0 || len(data.status.Alarms) > 0 {
		log.Ctx(ctx).DebugContext(ctx, "skipping solar underproduction check: active storms or alarms present",
			slog.Int("storms", len(data.status.Storms)),
			slog.Int("alarms", len(data.status.Alarms)),
		)
		return
	}

	// Check whether recent weather forecasts indicate heavy cloud cover for this hour
	isOvercast := false
	var overcastCloudCover float64
	var forecastHourStart time.Time
	for _, w := range data.weatherHistory {
		for _, hw := range w.ForecastHours {
			hwLocal := hw.TSHourStart.In(nowLocal.Location())
			if hwLocal.Year() == nowLocal.Year() && hwLocal.Month() == nowLocal.Month() && hwLocal.Day() == nowLocal.Day() && hwLocal.Hour() == nowLocal.Hour() {
				if hw.CloudCoverPercent >= solarUnderproductionMaxCloudCoverPercent {
					isOvercast = true
					overcastCloudCover = hw.CloudCoverPercent
					forecastHourStart = hw.TSHourStart
				}
				break
			}
		}
		if isOvercast {
			break
		}
	}
	if isOvercast {
		log.Ctx(ctx).DebugContext(ctx, "skipping solar underproduction check: overcast weather forecast",
			slog.Float64("cloudCoverPercent", overcastCloudCover),
			slog.Float64("maxCloudCoverPercent", solarUnderproductionMaxCloudCoverPercent),
			slog.Time("forecastHour", forecastHourStart),
		)
		return
	}

	// Locate the forecasted solar generation for the current hour from plan data
	planHelper := newNotificationPlanHelper(data.plan)
	forecastKW, hasForecast := planHelper.currentSolarForecastKW(nowLocal)
	if !hasForecast || forecastKW < solarUnderproductionMinForecastKW {
		log.Ctx(ctx).DebugContext(ctx, "skipping solar underproduction check: forecasted solar too low or missing",
			slog.Float64("forecastKW", forecastKW),
			slog.Float64("minForecastKW", solarUnderproductionMinForecastKW),
		)
		return
	}

	todayDateStr := nowLocal.Format("2006-01-02")
	actualKW := data.status.SolarKW
	for userID, notifConfig := range notifications {
		sensitivity := notifConfig.RealTimeAlertSensitivity(notifConfig.SolarUnderproductionAlert)
		if sensitivity == "" {
			continue
		}
		var ratio float64
		switch sensitivity {
		case "low":
			ratio = solarUnderproductionRatioLow
		case "high":
			ratio = solarUnderproductionRatioHigh
		case "medium":
			fallthrough
		default:
			ratio = solarUnderproductionRatioMedium
		}

		// Check if actual generation is below the sensitivity ratio AND meets the minimum kW deficit
		if actualKW >= ratio*forecastKW || (forecastKW-actualKW) < solarUnderproductionMinDeficitKW {
			log.Ctx(ctx).DebugContext(ctx, "skipping solar underproduction notification: actual generation within tolerance",
				slog.String("userID", userID),
				slog.String("sensitivity", sensitivity),
				slog.Float64("actualKW", actualKW),
				slog.Float64("forecastKW", forecastKW),
				slog.Float64("ratioThreshold", ratio),
				slog.Float64("minDeficitKW", solarUnderproductionMinDeficitKW),
			)
			continue
		}

		if getNotifState().hasSentToday(userID, types.NotificationTypeSolarUnderproduction, todayDateStr, nowLocal.Location(), true) {
			log.Ctx(ctx).DebugContext(ctx, "skipping solar underproduction notification: already sent today",
				slog.String("userID", userID),
				slog.String("date", todayDateStr),
			)
			continue
		}
		title := "⚠️ Solar Underproduction Alert"
		body := fmt.Sprintf("Solar panels are generating %.1f kW, significantly below the %.1f kW forecast for this hour. Check your solar inverter or breakers.", actualKW, forecastKW)
		metadata := map[string]string{
			"currentSolarKW":  fmt.Sprintf("%.2f", actualKW),
			"forecastSolarKW": fmt.Sprintf("%.2f", forecastKW),
			"deficitKW":       fmt.Sprintf("%.2f", forecastKW-actualKW),
		}
		if notifConfig.IsInQuietPeriod(nowLocal) {
			if !getNotifState().hasSentToday(userID, types.NotificationTypeSolarUnderproduction, todayDateStr, nowLocal.Location(), false) {
				s.logMutedNotification(ctx, siteID, userID, types.NotificationTypeSolarUnderproduction, sensitivity, title, body, metadata)
			}
			continue
		}

		log.Ctx(ctx).DebugContext(ctx, "sending solar underproduction notification",
			slog.String("userID", userID),
			slog.String("sensitivity", sensitivity),
			slog.Float64("actualKW", actualKW),
			slog.Float64("forecastKW", forecastKW),
			slog.Float64("deficitKW", forecastKW-actualKW),
			slog.String("title", title),
			slog.String("body", body),
		)
		s.dispatchPushToUser(
			ctx,
			siteID,
			userID,
			types.NotificationTypeSolarUnderproduction,
			sensitivity,
			title,
			body,
			"/dashboard",
			metadata,
			getUser,
		)
	}
}

// handleVPPDispatchNotifications evaluates and sends alerts when an unexpected or unplanned Virtual Power Plant
// (VPP) grid support event is triggered on the user's battery system.
func (s *Server) handleVPPDispatchNotifications(
	ctx context.Context,
	siteID string,
	notifications map[string]types.UserNotificationSettings,
	status types.SystemStatus,
	vppInfo types.UtilityVPPInfo,
	nowLocal time.Time,
	getNotifState func() *siteRecentNotifications,
	getUser userFetcher,
) {
	if !status.VPPActive {
		return
	}

	hasAnyVPPUser := false
	for _, notifConfig := range notifications {
		if notifConfig.RealTimeAlertEnabled(notifConfig.VPPDispatchAlert) {
			hasAnyVPPUser = true
			break
		}
	}
	if !hasAnyVPPUser {
		return
	}

	siteLoc := status.Timestamp.Location()
	if siteLoc == nil {
		siteLoc = time.UTC
	}
	if nowLocal.IsZero() {
		nowLocal = s.now().In(siteLoc)
	}

	// Check if this VPP dispatch was scheduled or known in advance.
	// We only send alerts for unscheduled / unplanned VPP dispatches so users aren't spammed during normal scheduled programs.
	isPlanned := false
	for _, p := range vppInfo.Mandatory {
		if contains, _, _ := p.Contains(nowLocal); contains {
			isPlanned = true
			break
		}
	}
	if !isPlanned {
		for _, ev := range status.VPPEvents {
			if (nowLocal.Equal(ev.TSStart) || nowLocal.After(ev.TSStart)) && nowLocal.Before(ev.TSEnd) {
				isPlanned = true
				break
			}
		}
	}
	if isPlanned {
		log.Ctx(ctx).DebugContext(ctx, "skipping vpp dispatch notification: event was scheduled",
			slog.Time("nowLocal", nowLocal),
		)
		return
	}

	for userID, notifConfig := range notifications {
		if !notifConfig.RealTimeAlertEnabled(notifConfig.VPPDispatchAlert) {
			continue
		}
		if getNotifState().hasSentWithin(userID, types.NotificationTypeVPPDispatch, vppDispatchDeduplicationWindow, s.now(), true) {
			log.Ctx(ctx).DebugContext(ctx, "skipping vpp dispatch notification: within deduplication window",
				slog.String("userID", userID),
				slog.Duration("window", vppDispatchDeduplicationWindow),
			)
			continue
		}
		title := "⚡ Virtual Power Plant Active"
		body := "RateRudder detected an active VPP grid support event on your system."
		if status.BatteryKW > 0.1 {
			body = "Your battery is discharging to support the electric grid during an unscheduled VPP event."
		}
		metadata := map[string]string{
			"currentSOC": fmt.Sprintf("%.1f", status.BatterySOC),
			"batteryKW":  fmt.Sprintf("%.2f", status.BatteryKW),
		}
		if notifConfig.IsInQuietPeriod(nowLocal) {
			if !getNotifState().hasSentWithin(userID, types.NotificationTypeVPPDispatch, vppDispatchDeduplicationWindow, s.now(), false) {
				s.logMutedNotification(ctx, siteID, userID, types.NotificationTypeVPPDispatch, "", title, body, metadata)
			}
			continue
		}

		log.Ctx(ctx).DebugContext(ctx, "sending vpp dispatch notification",
			slog.String("userID", userID),
			slog.Float64("batterySOC", status.BatterySOC),
			slog.Float64("batteryKW", status.BatteryKW),
			slog.String("title", title),
			slog.String("body", body),
		)
		s.dispatchPushToUser(
			ctx,
			siteID,
			userID,
			types.NotificationTypeVPPDispatch,
			"",
			title,
			body,
			"/dashboard",
			metadata,
			getUser,
		)
	}
}

// calculateTODHomeLoadBaseline extracts historical load readings for the Time-of-Day (TOD)
// window [H-1, H, H+1] across past days.
// Returns false if there is insufficient historical data (< 3 readings) to reliably establish a baseline.
func calculateTODHomeLoadBaseline(history []types.DailyEnergyStats, targetLocal time.Time, loc *time.Location) ([]float64, bool) {
	if loc == nil {
		loc = time.UTC
	}
	targetLocal = targetLocal.In(loc)
	todayStart := time.Date(targetLocal.Year(), targetLocal.Month(), targetLocal.Day(), 0, 0, 0, 0, loc)
	targetHour := targetLocal.Hour()
	prevHour := (targetHour + 23) % 24
	nextHour := (targetHour + 1) % 24

	hasPriorDays := false
	for _, day := range history {
		for _, h := range day.Hourly {
			if h.TSHourStart.In(loc).Before(todayStart) {
				hasPriorDays = true
				break
			}
		}
		if hasPriorDays {
			break
		}
	}
	if !hasPriorDays {
		return nil, false
	}

	var todLoads []float64
	for _, day := range history {
		for _, h := range day.Hourly {
			tHour := h.TSHourStart.In(loc)
			if !tHour.Before(todayStart) {
				continue
			}
			if h.HomeKWH <= 0 {
				continue
			}
			hr := tHour.Hour()
			if hr == prevHour || hr == targetHour || hr == nextHour {
				todLoads = append(todLoads, h.HomeKWH)
			}
		}
	}

	if len(todLoads) < 3 {
		return nil, false
	}
	return controller.FilterTODHomeLoadEVSpikes(todLoads, targetHour), true
}

// calculateTODReserveRatio computes the fraction of historical hours over the past 7 days
// around the same time of day (+/- 1 hour) where the battery was at or near the current reserve SOC level.
// It excludes the current day (today). Returns (ratio, true) if sufficient historical data exists (>= 3 samples),
// or (0, false) if there is insufficient historical data.
func calculateTODReserveRatio(history []types.DailyEnergyStats, targetLocal time.Time, loc *time.Location, currentSOC float64) (float64, bool) {
	if loc == nil {
		loc = time.UTC
	}
	targetLocal = targetLocal.In(loc)
	targetHour := targetLocal.Hour()
	prevHour := (targetHour + 23) % 24
	nextHour := (targetHour + 1) % 24

	todayStart := time.Date(targetLocal.Year(), targetLocal.Month(), targetLocal.Day(), 0, 0, 0, 0, loc)
	startWindow := todayStart.AddDate(0, 0, -7)

	totalHours := 0
	reserveHours := 0
	for _, day := range history {
		for _, h := range day.Hourly {
			tHour := h.TSHourStart.In(loc)
			if tHour.Before(startWindow) || !tHour.Before(todayStart) {
				continue
			}
			hr := tHour.Hour()
			if hr != prevHour && hr != targetHour && hr != nextHour {
				continue
			}
			if h.MaxBatterySOC <= 0 {
				continue
			}
			totalHours++
			if h.MaxBatterySOC <= currentSOC+2.0 || h.MinBatterySOC <= currentSOC+0.5 {
				reserveHours++
			}
		}
	}
	if totalHours < 3 {
		return 0, false
	}
	return float64(reserveHours) / float64(totalHours), true
}

// isCheapestRateOfDay checks if the current electricity cost is within $0.01/kWh
// of the minimum rate across the upcoming 24 hours, provided there is a meaningful price spread (>= $0.02/kWh)
// indicating distinct peak and off-peak periods. It also returns the minimum and maximum price across the 24-hour window.
func isCheapestRateOfDay(current types.Price, future []types.Price, loc *time.Location) (isCheapest bool, minPrice, maxPrice float64) {
	if current.TSStart.IsZero() {
		return false, 0, 0
	}
	if loc == nil {
		loc = time.UTC
	}
	currLocal := current.TSStart.In(loc)
	currentCost := current.DollarsPerKWH + current.GridUseDollarsPerKWH

	minPrice = currentCost
	maxPrice = currentCost
	for _, fp := range future {
		fpLocal := fp.TSStart.In(loc)
		if fpLocal.Before(currLocal) || fpLocal.After(currLocal.Add(24*time.Hour)) {
			continue
		}
		cost := fp.DollarsPerKWH + fp.GridUseDollarsPerKWH
		if cost < minPrice {
			minPrice = cost
		}
		if cost > maxPrice {
			maxPrice = cost
		}
	}

	if len(future) == 0 || maxPrice-minPrice < 0.02 {
		return false, minPrice, maxPrice
	}
	return currentCost <= minPrice+0.01, minPrice, maxPrice
}

// formatHomeLoadPriceGuidance formats actionable electricity price guidance for high home load notifications.
// It checks whether current prices are at the day's peak, if rates will drop by >= $0.05/kWh in upcoming hours,
// or omits price entirely if current rates are already the day's cheapest.
func formatHomeLoadPriceGuidance(current types.Price, future []types.Price, loc *time.Location) string {
	if current.TSStart.IsZero() {
		return ""
	}
	if loc == nil {
		loc = time.UTC
	}
	currLocal := current.TSStart.In(loc)
	currentCost := current.DollarsPerKWH + current.GridUseDollarsPerKWH

	isCheapest, minPrice, maxPrice := isCheapestRateOfDay(current, future, loc)
	// 1. Already at Cheapest Rate:
	// If C_curr <= min(C_day) + 0.01: Do not mention price at all.
	if isCheapest || currentCost <= minPrice+0.01 {
		return ""
	}

	// 2. Peak Rates for the Day:
	// If C_curr >= max(C_day) - 0.01 and max(C_day) - min(C_day) >= 0.05:
	isPeak := currentCost >= maxPrice-0.01 && (maxPrice-minPrice) >= (highHomeLoadMinPriceDropDollarsPerKWH-1e-3)

	// 3. Significant Upcoming Price Drop (>= $0.05/kWh):
	// Find the earliest upcoming interval within the next 8 hours where C_drop <= C_curr - 0.05
	var hasDrop bool
	var dropTime time.Time
	var dropCost float64
	for _, fp := range future {
		fpLocal := fp.TSStart.In(loc)
		if fpLocal.Before(currLocal) {
			continue
		}
		if fpLocal.After(currLocal.Add(8 * time.Hour)) {
			break
		}
		cost := fp.DollarsPerKWH + fp.GridUseDollarsPerKWH
		if currentCost-cost >= (highHomeLoadMinPriceDropDollarsPerKWH - 1e-3) {
			hasDrop = true
			dropTime = fpLocal
			dropCost = cost
			break
		}
	}

	var peakStr, dropStr string
	if isPeak {
		peakStr = fmt.Sprintf("Rates are currently at today's peak ($%.2f/kWh).", currentCost)
	}
	if hasDrop {
		timeStr := dropTime.Format("3 PM")
		if dropTime.Minute() != 0 {
			timeStr = dropTime.Format("3:04 PM")
		}
		dropStr = fmt.Sprintf("Consider waiting until %s when rates drop to $%.2f/kWh.", timeStr, dropCost)
	}

	if peakStr != "" && dropStr != "" {
		return peakStr + " " + dropStr
	} else if peakStr != "" {
		return peakStr
	} else if dropStr != "" {
		return dropStr
	}
	return ""
}

// handleHighHomeLoadNotifications evaluates and sends alerts when home electricity consumption surges abnormally.
// It warns whether the battery will run out (with estimated minutes until reserve) or has already run out
// (battery is at reserve and grid power is in use), with actionable electricity price guidance.
func (s *Server) handleHighHomeLoadNotifications(
	ctx context.Context,
	siteID string,
	notifications map[string]types.UserNotificationSettings,
	data *dataForNotifications,
	nowLocal time.Time,
	getNotifState func() *siteRecentNotifications,
	getUser userFetcher,
) {
	hasAnyUser := false
	for _, notifConfig := range notifications {
		if s := notifConfig.RealTimeAlertSensitivity(notifConfig.HighHomeLoadAlert); s != "" {
			hasAnyUser = true
			break
		}
	}
	if !hasAnyUser {
		return
	}

	siteLoc := resolveNotificationLocation(data, nowLocal)
	if nowLocal.IsZero() {
		nowLocal = s.now().In(siteLoc)
	} else {
		nowLocal = nowLocal.In(siteLoc)
	}

	// EV charging suppression: when EV standby is eligible (EVChargingStandby is enabled during
	// nighttime hours 20:00-06:59) and active EV charging is detected,
	// suppress the alert rather than blanket-ignoring all nighttime loads.
	if controller.IsEVStandbyEligible(data.settings, nowLocal) {
		completedHistory := controller.FilterCompletedHourlyStats(flattenDailyEnergyStats(data.energyHistory), nowLocal)
		if isEV, stepKW := controller.DetectEVCharging(ctx, data.status.HomeKW, completedHistory, data.settings); isEV {
			log.Ctx(ctx).DebugContext(ctx, "skipping high home load check: EV charging detected during eligible EV standby window",
				slog.Float64("homeKW", data.status.HomeKW),
				slog.Float64("stepKW", stepKW),
				slog.Time("nowLocal", nowLocal),
			)
			return
		}
	}

	// Solar coverage suppression: if solar covers home load (within tolerance), suppress alert
	if data.status.SolarKW >= data.status.HomeKW-highHomeLoadSolarCoverageToleranceKW {
		log.Ctx(ctx).DebugContext(ctx, "skipping high home load check: solar covers load",
			slog.Float64("solarKW", data.status.SolarKW),
			slog.Float64("homeKW", data.status.HomeKW),
			slog.Float64("toleranceKW", highHomeLoadSolarCoverageToleranceKW),
		)
		return
	}

	// Floor check: home load must be at least the high sensitivity absolute minimum
	if data.status.HomeKW < highHomeLoadMinAbsoluteKWHigh {
		log.Ctx(ctx).DebugContext(ctx, "skipping high home load check: load below minimum threshold",
			slog.Float64("homeKW", data.status.HomeKW),
			slog.Float64("minLoad", highHomeLoadMinAbsoluteKWHigh),
		)
		return
	}

	todLoads, ok := calculateTODHomeLoadBaseline(data.energyHistory, nowLocal, siteLoc)
	if !ok {
		log.Ctx(ctx).DebugContext(ctx, "skipping high home load check: insufficient historical load data",
			slog.Int("todLoadsCount", len(todLoads)),
		)
		return
	}

	reserveSOC := data.settings.GetMinBatterySOC(ctx, nowLocal, siteLoc, data.currentPrice)
	if reserveSOC <= 0 {
		reserveSOC = 20.0
	}
	reserveBufferPct := data.settings.GetOptimizationParams().ReserveBufferPercent
	effectiveReserveSOC := reserveSOC + reserveBufferPct
	if effectiveReserveSOC > 100.0 {
		effectiveReserveSOC = 100.0
	}

	capKWH := data.status.BatteryCapacityKWH
	if capKWH <= 0 {
		log.Ctx(ctx).DebugContext(ctx, "skipping high home load check: missing battery capacity",
			slog.Any("status", data.status),
		)
		return
	}

	// Battery state determination
	isAtReserve := data.status.BatterySOC <= effectiveReserveSOC+1.0 && data.status.GridKW >= 1.0
	usableKWH := (data.status.BatterySOC - effectiveReserveSOC) * (capKWH / 100.0)
	var hoursRemaining float64
	var isWillRunOut bool
	if !isAtReserve && data.status.BatteryKW >= 0.5 && usableKWH >= highHomeLoadMinUsableBatteryKWH {
		simEnergy := data.status.BatterySOC * (capKWH / 100.0)
		for m := 1; m <= 60; m++ {
			tSim := nowLocal.Add(time.Duration(m) * time.Minute)
			simEnergy -= data.status.BatteryKW * (1.0 / 60.0)
			targetReserveSOC := effectiveReserveSOC

			var simPrice types.Price
			foundPrice := false
			if !data.currentPrice.TSStart.IsZero() && !data.currentPrice.TSEnd.IsZero() && data.currentPrice.Contains(tSim) {
				simPrice = data.currentPrice
				foundPrice = true
			} else {
				for _, fp := range data.futurePrices {
					if !fp.TSStart.IsZero() && fp.Contains(tSim) {
						simPrice = fp
						foundPrice = true
						break
					}
				}
				if !foundPrice && !data.currentPrice.TSStart.IsZero() && data.currentPrice.Contains(tSim) {
					simPrice = data.currentPrice
					foundPrice = true
				}
			}

			if foundPrice || tSim.Hour() != nowLocal.Hour() {
				if nextSOC := data.settings.GetMinBatterySOC(ctx, tSim, siteLoc, simPrice); nextSOC > 0 {
					targetReserveSOC = nextSOC + reserveBufferPct
					if targetReserveSOC > 100.0 {
						targetReserveSOC = 100.0
					}
				}
			}
			targetReserveKWH := targetReserveSOC * (capKWH / 100.0)
			if simEnergy <= targetReserveKWH {
				hoursRemaining = float64(m) / 60.0
				isWillRunOut = true
				break
			}
		}
	}

	if !isAtReserve && !isWillRunOut {
		log.Ctx(ctx).DebugContext(ctx, "skipping high home load check: battery not running out and not at reserve",
			slog.Float64("batterySOC", data.status.BatterySOC),
			slog.Float64("reserveSOC", effectiveReserveSOC),
			slog.Float64("usableKWH", usableKWH),
			slog.Float64("batteryKW", data.status.BatteryKW),
			slog.Float64("gridKW", data.status.GridKW),
			slog.Float64("hoursRemaining", hoursRemaining),
		)
		return
	}

	// Chronic reserve filter: suppress alerts if the site is chronically at or near reserve around this time of day.
	// Applies both when already at reserve, and when projected to run out to reserve.
	if reserveRatio, ok := calculateTODReserveRatio(data.energyHistory, nowLocal, siteLoc, effectiveReserveSOC); ok && reserveRatio >= highHomeLoadMaxChronicReserveRatio {
		log.Ctx(ctx).DebugContext(ctx, "skipping high home load check: site chronically at reserve around this time of day",
			slog.Float64("reserveRatio", reserveRatio),
			slog.Float64("maxChronicReserveRatio", highHomeLoadMaxChronicReserveRatio),
			slog.Float64("currentSOC", data.status.BatterySOC),
			slog.Float64("reserveSOC", effectiveReserveSOC),
			slog.Bool("isAtReserve", isAtReserve),
			slog.Bool("isWillRunOut", isWillRunOut),
		)
		return
	}

	isCheapestRate, _, _ := isCheapestRateOfDay(data.currentPrice, data.futurePrices, siteLoc)
	priceGuidance := formatHomeLoadPriceGuidance(data.currentPrice, data.futurePrices, siteLoc)
	currentLoad := data.status.HomeKW

	for userID, notifConfig := range notifications {
		sensitivity := notifConfig.RealTimeAlertSensitivity(notifConfig.HighHomeLoadAlert)
		if sensitivity == "" {
			continue
		}

		// Cheapest rate suppression: users on low or medium sensitivity are not warned during
		// the day's cheapest rate period, as large loads are likely intentionally scheduled.
		// High sensitivity users continue to be notified.
		if isCheapestRate && sensitivity != "high" {
			log.Ctx(ctx).DebugContext(ctx, "skipping high home load notification: cheapest rate of the day on low/medium sensitivity",
				slog.String("userID", userID),
				slog.String("sensitivity", sensitivity),
			)
			continue
		}

		var minLoad, reqTODPercentile float64
		switch sensitivity {
		case "low":
			minLoad = highHomeLoadMinAbsoluteKWLow
			reqTODPercentile = highHomeLoadTODPercentileLow
		case "high":
			minLoad = highHomeLoadMinAbsoluteKWHigh
			reqTODPercentile = highHomeLoadTODPercentileHigh
		case "medium":
			fallthrough
		default:
			minLoad = highHomeLoadMinAbsoluteKWMedium
			reqTODPercentile = highHomeLoadTODPercentileMedium
		}

		if currentLoad < minLoad {
			log.Ctx(ctx).DebugContext(ctx, "skipping high home load notification: load below sensitivity minimum threshold",
				slog.String("userID", userID),
				slog.Float64("homeKW", currentLoad),
				slog.Float64("minLoad", minLoad),
			)
			continue
		}

		pTOD := computePercentile(todLoads, reqTODPercentile) * highHomeLoadPeakToAverageFactor
		if currentLoad < pTOD {
			log.Ctx(ctx).DebugContext(ctx, "skipping high home load notification: load below TOD baseline threshold",
				slog.String("userID", userID),
				slog.Float64("homeKW", currentLoad),
				slog.Float64("pTOD", pTOD),
				slog.Float64("percentile", reqTODPercentile),
				slog.Float64("factor", highHomeLoadPeakToAverageFactor),
			)
			continue
		}

		// Cooldown check: strict cooldown window (no escalation bypass, no state tracking)
		lastDeliveredLog, hasDelivered := getNotifState().lastLog(userID, true, types.NotificationTypeHighHomeLoad)
		if hasDelivered {
			timeSince := s.now().Sub(lastDeliveredLog.TSCreated)
			if timeSince < highHomeLoadCooldownWindow {
				log.Ctx(ctx).DebugContext(ctx, "skipping high home load notification: within cooldown window",
					slog.String("userID", userID),
					slog.Duration("timeSinceLastAlert", timeSince),
					slog.Duration("cooldownWindow", highHomeLoadCooldownWindow),
				)
				continue
			}
		}

		title := "⚠️ High Home Load Detected"
		var baseBody string
		metadata := map[string]string{
			"homeKW":     fmt.Sprintf("%.2f", currentLoad),
			"batterySOC": fmt.Sprintf("%.1f", data.status.BatterySOC),
		}

		if isAtReserve {
			baseBody = fmt.Sprintf("Large unusual home load detected (%.1f kW) and battery is at reserve (%.0f%% SOC). Grid will be used.", currentLoad, data.status.BatterySOC)
			metadata["gridKW"] = fmt.Sprintf("%.2f", data.status.GridKW)
		} else {
			minutes := math.Round(hoursRemaining * 60.0)
			if minutes < 1 {
				minutes = 1
			}
			baseBody = fmt.Sprintf("Large unusual home load detected (%.1f kW). Battery will run out in ~%.0f min (SOC %.0f%%). Grid will be used.", currentLoad, minutes, data.status.BatterySOC)
			metadata["minutesRemaining"] = fmt.Sprintf("%.0f", minutes)
		}

		body := baseBody
		if priceGuidance != "" {
			body = baseBody + " " + priceGuidance
		}

		if notifConfig.IsInQuietPeriod(nowLocal) {
			s.logMutedNotification(ctx, siteID, userID, types.NotificationTypeHighHomeLoad, sensitivity, title, body, metadata)
			continue
		}

		log.Ctx(ctx).DebugContext(ctx, "sending high home load notification",
			slog.String("userID", userID),
			slog.String("sensitivity", sensitivity),
			slog.Float64("homeKW", currentLoad),
			slog.Float64("batterySOC", data.status.BatterySOC),
			slog.String("title", title),
			slog.String("body", body),
		)
		s.dispatchPushToUser(
			ctx,
			siteID,
			userID,
			types.NotificationTypeHighHomeLoad,
			sensitivity,
			title,
			body,
			"/dashboard",
			metadata,
			getUser,
		)
	}
}

// handleGetVAPIDPublicKey returns the server's derived VAPID public key as an application/octet-stream binary.
func (s *Server) handleGetVAPIDPublicKey(w http.ResponseWriter, r *http.Request) {
	if !s.notificationsEnabled() {
		writeJSONError(w, "notifications not configured on server", http.StatusServiceUnavailable)
		return
	}

	pubBytes, err := decodeBase64Key(s.vapidPublicKey)
	if err != nil {
		writeJSONError(w, "failed to decode public key", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(pubBytes); err != nil {
		panic(http.ErrAbortHandler)
	}
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && cut > maxBytes-utf8.UTFMax && !utf8.RuneStart(s[cut]) {
		cut--
	}
	if cut > 0 && !utf8.ValidString(s[cut:maxBytes]) {
		if r, _ := utf8.DecodeRuneInString(s[cut:]); r != utf8.RuneError {
			return s[:cut]
		}
	}
	return s[:maxBytes]
}

func validatePushSubscriptionKey(val string, maxLen int, name string) error {
	if val == "" {
		return fmt.Errorf("subscription %s key is required", name)
	}
	if len(val) > maxLen {
		return fmt.Errorf("subscription %s key must be %d characters or fewer", name, maxLen)
	}
	trimmed := strings.TrimRight(val, "=")
	if trimmed == "" || len(val)-len(trimmed) > 2 {
		return fmt.Errorf("invalid subscription %s key", name)
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		isBase64URL := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if !isBase64URL {
			return fmt.Errorf("invalid subscription %s key", name)
		}
	}
	return nil
}

func normalizeAndValidatePushSubscription(sub *types.PushSubscription, nowUTC time.Time) error {
	if sub.Endpoint == "" || sub.Keys.P256DH == "" || sub.Keys.Auth == "" {
		return errors.New("subscription endpoint and keys are required")
	}
	if _, err := validatePushSubscriptionEndpoint(sub.Endpoint); err != nil {
		return fmt.Errorf("invalid subscription endpoint: %w", err)
	}
	if err := validatePushSubscriptionKey(sub.Keys.P256DH, maxPushP256DHLength, "p256dh"); err != nil {
		return err
	}
	if err := validatePushSubscriptionKey(sub.Keys.Auth, maxPushAuthLength, "auth"); err != nil {
		return err
	}
	if _, _, err := parseWebPushKeys(sub.Keys.P256DH, sub.Keys.Auth); err != nil {
		return err
	}
	switch sub.AppType {
	case "", types.PushSubscriptionAppTypeBrowser, types.PushSubscriptionAppTypeStandalone, types.PushSubscriptionAppTypeWebAPK:
	default:
		return errors.New("invalid subscription appType")
	}

	sub.UserAgent = truncateUTF8Bytes(sub.UserAgent, maxPushUserAgentBytes)
	h := sha256.Sum256([]byte(sub.Endpoint))
	sub.ID = hex.EncodeToString(h[:])
	sub.TSCreated = nowUTC
	return nil
}

// subscribeRequest payload for registering a push subscription.
type subscribeRequest struct {
	Subscription types.PushSubscription `json:"subscription"`
	SendTest     bool                   `json:"sendTest,omitempty"`
}

func defaultUserNotificationSettings() types.UserNotificationSettings {
	return types.UserNotificationSettings{
		MorningSummaryEnabled:     false,
		MorningSummaryHour:        7,
		MorningSummaryFlavor:      defaultSummaryFlavor,
		EveningSummaryEnabled:     false,
		EveningSummaryHour:        20,
		EveningSummaryFlavor:      defaultSummaryFlavor,
		AllAlertSensitivity:       "medium",
		GridOutageAlert:           true,
		PriceSpikeAlert:           "medium",
		SolarUnderproductionAlert: "medium",
		HighHomeLoadAlert:         "medium",
		VPPDispatchAlert:          true,
	}
}

func (s *Server) seedMissingSiteNotificationDefaults(ctx context.Context, user types.User) {
	if user.ID == "" || s.storage == nil {
		return
	}
	defaults := defaultUserNotificationSettings()
	for _, us := range user.Sites {
		if us.ID == "" || us.ID == types.SiteIDNone || us.ID == SiteIDAll {
			continue
		}
		if !s.bypassAuth {
			site, err := s.storage.GetSite(ctx, us.ID)
			if err != nil {
				log.Ctx(ctx).WarnContext(ctx, "skipping default notification seeding: failed to lookup site",
					slog.String("userID", user.ID),
					slog.String("siteID", us.ID),
					slog.Any("error", err),
				)
				continue
			}
			hasDirectPerm := false
			for _, p := range site.Permissions {
				if p.UserID == user.ID {
					hasDirectPerm = true
					break
				}
			}
			if !hasDirectPerm {
				log.Ctx(ctx).WarnContext(ctx, "skipping default notification seeding: user lacks direct site permission",
					slog.String("userID", user.ID),
					slog.String("siteID", us.ID),
				)
				continue
			}
		}

		_, _, _, err := s.storage.UpdateSettings(ctx, us.ID, func(cur types.Settings, curVer int) (types.Settings, int, bool, error) {
			if cur.Notifications != nil {
				if _, exists := cur.Notifications[user.ID]; exists {
					return cur, curVer, false, nil
				}
			} else {
				cur.Notifications = make(map[string]types.UserNotificationSettings)
			}
			cur.Notifications[user.ID] = defaults
			return cur, curVer, true, nil
		})
		if err != nil {
			log.Ctx(ctx).ErrorContext(ctx, "failed to seed default notification settings on subscribe",
				slog.String("userID", user.ID),
				slog.String("siteID", us.ID),
				slog.Any("error", err),
			)
		}
	}
}

// handleSubscribe registers a new push subscription for the authenticated user.
func (s *Server) handleSubscribe(w http.ResponseWriter, r *http.Request) {
	if !s.notificationsEnabled() {
		writeJSONError(w, "notifications not configured on server", http.StatusServiceUnavailable)
		return
	}

	user := s.getUser(r)
	if user.ID == "" {
		writeJSONError(w, "authentication required", http.StatusUnauthorized)
		return
	}
	userID := user.ID

	var req subscribeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, "invalid request body", http.StatusBadRequest)
		return
	}

	if err := normalizeAndValidatePushSubscription(&req.Subscription, s.now().UTC()); err != nil {
		writeJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}

	isNewDevice := true
	for _, existing := range user.Subscriptions {
		if existing.ID == req.Subscription.ID || existing.Endpoint == req.Subscription.Endpoint {
			isNewDevice = false
			break
		}
	}

	ctx := r.Context()
	if isNewDevice && len(user.Subscriptions) >= storage.MaxUserPushSubscriptions {
		log.Ctx(ctx).WarnContext(ctx, "push subscription rejected: maximum number of subscriptions reached", slog.String("userID", userID))
		writeJSONError(w, "maximum number of push subscriptions reached", http.StatusBadRequest)
		return
	}

	if err := s.storage.AddUserPushSubscription(ctx, userID, req.Subscription); err != nil {
		if errors.Is(err, storage.ErrMaxPushSubscriptionsExceeded) {
			log.Ctx(ctx).WarnContext(ctx, "push subscription rejected: maximum number of subscriptions reached", slog.String("userID", userID))
			writeJSONError(w, "maximum number of push subscriptions reached", http.StatusBadRequest)
			return
		}
		log.Ctx(ctx).ErrorContext(ctx, "failed to save push subscription", slog.Any("error", err))
		writeJSONError(w, "failed to save subscription", http.StatusInternalServerError)
		return
	}

	if isNewDevice {
		log.Ctx(ctx).InfoContext(ctx, "notification device subscribed",
			slog.String("event", eventNotificationDeviceSubscribed),
			slog.String("userID", userID),
			slog.String("appType", req.Subscription.AppType),
		)
	}

	// Seed missing per-site Medium Sensitivity notification defaults before sending the welcome push
	// so newly subscribed devices immediately receive real-time alerts without a second Save click.
	s.seedMissingSiteNotificationDefaults(ctx, user)

	// If sendTest is requested, dispatch an immediate test notification
	if req.SendTest {
		payload := pushPayload{
			Title: "RateRudder Notifications Enabled",
			Body:  "You will now receive energy updates and alerts for your system.",
			Tag:   "raterudder-test",
			Icon:  pushPayloadIcon(req.Subscription),
			Badge: "/badge_96.png",
			Data: map[string]any{
				"url": "/dashboard",
			},
		}
		code, err := s.sendWebPush(ctx, req.Subscription, payload, 300, "high")
		if code == http.StatusNotFound || code == http.StatusGone {
			log.Ctx(ctx).DebugContext(ctx, "pruning dead push subscription",
				slog.String("userID", userID),
				slog.String("endpoint", req.Subscription.Endpoint),
				slog.Int("statusCode", code),
			)
			rmCtx, rmCancel := context.WithTimeout(context.WithoutCancel(ctx), notificationPersistenceTimeout)
			rmErr := s.storage.RemoveUserPushSubscription(rmCtx, userID, req.Subscription.Endpoint)
			rmCancel()
			if rmErr != nil {
				log.Ctx(ctx).WarnContext(ctx, "failed to remove dead push subscription",
					slog.String("userID", userID),
					slog.Any("error", rmErr),
				)
			}
		} else if err != nil || code < 200 || code >= 300 {
			log.Ctx(ctx).WarnContext(ctx, "failed to send test welcome push notification",
				slog.String("userID", userID),
				slog.Int("statusCode", code),
				slog.Any("error", err),
			)
		} else {
			log.Ctx(ctx).InfoContext(ctx, "sent test welcome push notification",
				slog.String("userID", userID),
				slog.Int("statusCode", code),
			)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(map[string]bool{"success": true}); err != nil {
		panic(http.ErrAbortHandler)
	}
}

// unsubscribeRequest payload for removing a push subscription.
type unsubscribeRequest struct {
	Endpoint string `json:"endpoint"`
}

// handleUnsubscribe removes a push subscription for the authenticated user.
func (s *Server) handleUnsubscribe(w http.ResponseWriter, r *http.Request) {
	user := s.getUser(r)
	if user.ID == "" {
		writeJSONError(w, "authentication required", http.StatusUnauthorized)
		return
	}
	userID := user.ID

	var req unsubscribeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, "invalid request body", http.StatusBadRequest)
		return
	}

	if req.Endpoint == "" {
		writeJSONError(w, "endpoint is required", http.StatusBadRequest)
		return
	}

	ctx := r.Context()
	if err := s.storage.RemoveUserPushSubscription(ctx, userID, req.Endpoint); err != nil {
		log.Ctx(ctx).ErrorContext(ctx, "failed to remove push subscription", slog.Any("error", err))
		writeJSONError(w, "failed to remove subscription", http.StatusInternalServerError)
		return
	}

	log.Ctx(ctx).InfoContext(ctx, "notification device unsubscribed",
		slog.String("event", eventNotificationDeviceUnsubscribed),
		slog.String("userID", userID),
	)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(map[string]bool{"success": true}); err != nil {
		panic(http.ErrAbortHandler)
	}
}

// replaceSubscriptionRequest payload for rotating or revoking a push subscription without user authentication.
type replaceSubscriptionRequest struct {
	PrevEndpoint string                  `json:"prevEndpoint"`
	PrevAuth     string                  `json:"prevAuth"`
	Subscription *types.PushSubscription `json:"subscription"`
}

// handleReplaceSubscription handles unauthenticated push subscription replacement or revocation.
func (s *Server) handleReplaceSubscription(w http.ResponseWriter, r *http.Request) {
	if !s.notificationsEnabled() {
		writeJSONError(w, "notifications not configured on server", http.StatusServiceUnavailable)
		return
	}

	var req replaceSubscriptionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, "invalid request body", http.StatusBadRequest)
		return
	}

	if req.PrevEndpoint == "" || req.PrevAuth == "" {
		writeJSONError(w, "prevEndpoint and prevAuth are required", http.StatusBadRequest)
		return
	}

	if req.Subscription != nil && req.Subscription.Endpoint == "" {
		req.Subscription = nil
	}
	if req.Subscription != nil {
		if err := normalizeAndValidatePushSubscription(req.Subscription, s.now().UTC()); err != nil {
			writeJSONError(w, err.Error(), http.StatusBadRequest)
			return
		}
	}

	ctx := r.Context()
	if err := s.storage.ReplaceUserPushSubscription(ctx, req.PrevEndpoint, req.PrevAuth, req.Subscription); err != nil {
		if errors.Is(err, storage.ErrPushSubscriptionAuthMismatch) {
			log.Ctx(ctx).WarnContext(ctx, "push subscription replacement rejected: auth mismatch", slog.Any("error", err), slog.String("prevEndpoint", req.PrevEndpoint))
			writeJSONError(w, "invalid subscription authentication secret", http.StatusForbidden)
			return
		}
		if errors.Is(err, storage.ErrUserNotFound) {
			log.Ctx(ctx).DebugContext(ctx, "push subscription not found during replacement", slog.Any("error", err), slog.String("prevEndpoint", req.PrevEndpoint))
			writeJSONError(w, "subscription not found", http.StatusNotFound)
			return
		}
		log.Ctx(ctx).ErrorContext(ctx, "failed to replace push subscription", slog.Any("error", err), slog.String("prevEndpoint", req.PrevEndpoint))
		writeJSONError(w, "failed to replace subscription", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	resp := map[string]bool{"replaced": req.Subscription != nil && req.Subscription.Endpoint != ""}
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		panic(http.ErrAbortHandler)
	}
}

// updateNotificationSettingsRequest payload for updating user notification preferences on a site.
type updateNotificationSettingsRequest struct {
	SiteID   string                         `json:"siteID"`
	Settings types.UserNotificationSettings `json:"settings"`
}

// handleUpdateNotificationSettings updates user notification preferences on a site.
func (s *Server) handleUpdateNotificationSettings(w http.ResponseWriter, r *http.Request) {
	user := s.getUser(r)
	if user.ID == "" {
		writeJSONError(w, "authentication required", http.StatusUnauthorized)
		return
	}
	userID := user.ID

	var req updateNotificationSettingsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, "invalid request body", http.StatusBadRequest)
		return
	}

	ctx := r.Context()
	siteID := s.getSiteID(r)
	if siteID == "" {
		writeJSONError(w, "siteID is required", http.StatusBadRequest)
		return
	}
	if !s.hasDirectSitePermission(r) {
		log.Ctx(ctx).WarnContext(ctx, "update notification settings rejected: user lacks direct site permission", slog.String("userID", userID), slog.String("siteID", siteID))
		writeJSONError(w, "site access denied", http.StatusForbidden)
		return
	}

	if req.Settings.MorningSummaryHour < 0 || req.Settings.MorningSummaryHour > 23 {
		writeJSONError(w, "morning summary hour must be between 0 and 23", http.StatusBadRequest)
		return
	}
	if req.Settings.MorningSummaryEnabled && req.Settings.MorningSummaryFlavor == "" {
		writeJSONError(w, "morning summary flavor is required", http.StatusBadRequest)
		return
	}
	if req.Settings.MorningSummaryFlavor == "" {
		req.Settings.MorningSummaryFlavor = defaultSummaryFlavor
	}
	if req.Settings.EveningSummaryHour < 0 || req.Settings.EveningSummaryHour > 23 {
		writeJSONError(w, "evening summary hour must be between 0 and 23", http.StatusBadRequest)
		return
	}
	if req.Settings.EveningSummaryEnabled && req.Settings.EveningSummaryFlavor == "" {
		writeJSONError(w, "evening summary flavor is required", http.StatusBadRequest)
		return
	}
	if req.Settings.EveningSummaryFlavor == "" {
		req.Settings.EveningSummaryFlavor = defaultSummaryFlavor
	}
	switch req.Settings.PriceSpikeAlert {
	case "", "low", "medium", "high":
	case "disabled":
		req.Settings.PriceSpikeAlert = ""
	default:
		writeJSONError(w, "invalid price spike alert sensitivity", http.StatusBadRequest)
		return
	}
	switch req.Settings.SolarUnderproductionAlert {
	case "", "low", "medium", "high":
	case "disabled":
		req.Settings.SolarUnderproductionAlert = ""
	default:
		writeJSONError(w, "invalid solar underproduction alert sensitivity", http.StatusBadRequest)
		return
	}
	switch req.Settings.HighHomeLoadAlert {
	case "", "low", "medium", "high":
	case "disabled":
		req.Settings.HighHomeLoadAlert = ""
	default:
		writeJSONError(w, "invalid high home load alert sensitivity", http.StatusBadRequest)
		return
	}
	for _, period := range req.Settings.QuietPeriods {
		for _, hp := range period.Hours {
			if hp.HourStart < 0 || hp.HourStart > 23 || hp.HourEnd < 0 || hp.HourEnd > 23 || hp.HourStart == hp.HourEnd {
				writeJSONError(w, "quiet period start and end hours must be between 0 and 23, and start cannot equal end", http.StatusBadRequest)
				return
			}
			if hp.MinuteStart < 0 || hp.MinuteStart > 59 || hp.MinuteEnd < 0 || hp.MinuteEnd > 59 {
				writeJSONError(w, "quiet period start and end minutes must be between 0 and 59", http.StatusBadRequest)
				return
			}
		}
	}

	if err := s.storage.UpdateSiteNotificationSettings(ctx, siteID, userID, req.Settings); err != nil {
		if errors.Is(err, storage.ErrSiteNotFound) {
			log.Ctx(ctx).WarnContext(ctx, "notification settings update rejected: site not found", slog.String("siteID", siteID), slog.String("userID", userID), slog.Any("error", err))
			writeJSONError(w, "site not found", http.StatusNotFound)
			return
		}
		log.Ctx(ctx).ErrorContext(ctx, "failed to update notification settings", slog.String("siteID", siteID), slog.Any("error", err))
		writeJSONError(w, "failed to update notification settings", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(map[string]bool{"success": true}); err != nil {
		panic(http.ErrAbortHandler)
	}
}

// handleNotificationClick records click telemetry from the Service Worker.
func (s *Server) handleNotificationClick(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	var siteID, month, logID string

	if id == "" {
		writeJSONError(w, "missing notification id", http.StatusBadRequest)
		return
	}
	m, sID, _, err := parseNotificationLogID(id)
	if err != nil {
		writeJSONError(w, "invalid notification id", http.StatusBadRequest)
		return
	}
	month = m
	siteID = sID
	logID = id

	ctx := r.Context()
	if err := s.storage.RecordNotificationClick(ctx, siteID, month, logID, s.now().UTC()); err != nil {
		log.Ctx(ctx).WarnContext(ctx, "failed to record notification click", slog.String("siteID", siteID), slog.Any("error", err), slog.String("id", logID))
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(map[string]bool{"recorded": true}); err != nil {
		panic(http.ErrAbortHandler)
	}
}

type notificationSubscriptionsResponse struct {
	Subscriptions        []types.PushSubscription `json:"subscriptions"`
	NotificationsEnabled bool                     `json:"notificationsEnabled"`
}

func (s *Server) handleGetNotificationSubscriptions(w http.ResponseWriter, r *http.Request) {
	user := s.getUser(r)
	if user.ID == "" {
		writeJSONError(w, "missing authentication", http.StatusUnauthorized)
		return
	}

	subs := user.Subscriptions
	if subs == nil {
		subs = []types.PushSubscription{}
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(notificationSubscriptionsResponse{
		Subscriptions:        subs,
		NotificationsEnabled: s.notificationsEnabled(),
	}); err != nil {
		panic(http.ErrAbortHandler)
	}
}
