package server

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/raterudder/raterudder/pkg/common"
	"github.com/raterudder/raterudder/pkg/controller"
	"github.com/raterudder/raterudder/pkg/feats"
	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/storage"
	"github.com/raterudder/raterudder/pkg/storage/storagemock"
	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/hkdf"
	"golang.org/x/time/rate"
)

func generateTestVAPIDKeys(t *testing.T) (string, string) {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)

	privB64 := base64.RawURLEncoding.EncodeToString(priv.Bytes())
	pubB64 := base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes())

	return privB64, pubB64
}

func generateTestPushSubscriptionKeys(t *testing.T) types.PushSubscriptionKeys {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)
	authBytes := make([]byte, 16)
	_, err = rand.Read(authBytes)
	require.NoError(t, err)
	return types.PushSubscriptionKeys{
		P256DH: base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()),
		Auth:   base64.RawURLEncoding.EncodeToString(authBytes),
	}
}

func captureDebugJSONLogs(ctx context.Context) (context.Context, *bytes.Buffer) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return log.With(ctx, logger), &buf
}

func TestParseVAPIDPrivateKey(t *testing.T) {
	t.Run("ValidKey", func(t *testing.T) {
		privB64, pubB64 := generateTestVAPIDKeys(t)
		priv, pub, err := parseVAPIDPrivateKey(privB64)
		require.NoError(t, err)
		assert.NotNil(t, priv)
		assert.Equal(t, pubB64, pub)
	})

	t.Run("InvalidBase64", func(t *testing.T) {
		_, _, err := parseVAPIDPrivateKey("not-valid-base64-!@#$")
		assert.Error(t, err)
	})

	t.Run("InvalidLength", func(t *testing.T) {
		shortKey := base64.RawURLEncoding.EncodeToString([]byte("too-short"))
		_, _, err := parseVAPIDPrivateKey(shortKey)
		assert.ErrorContains(t, err, "invalid private key length")
	})
}

func TestGenerateMorningSummary(t *testing.T) {
	loc, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)

	status := types.SystemStatus{
		BatterySOC:         74.0,
		BatteryCapacityKWH: 13.6,
		Timestamp:          time.Date(2026, 9, 4, 7, 0, 0, 0, loc),
	}

	hitCapacityAt := time.Date(2026, 9, 4, 13, 15, 0, 0, loc) // 1:15 PM
	peakSolarKWH := 40.0

	t.Run("MetricsHeavyWithCapacityETA", func(t *testing.T) {
		title, body := generateMorningSummary(t.Context(), "metrics_heavy", status, 38.4, 33.4, peakSolarKWH, hitCapacityAt, 100.0, loc)
		assert.Contains(t, title, "74% SOC")
		assert.Contains(t, title, "10.1 kWh")
		assert.Contains(t, title, "38.4 kWh Solar")
		assert.Contains(t, body, "+15% vs yesterday")
		assert.Contains(t, body, "Full charge expected by 1:15 PM")
	})

	t.Run("MetricsHeavyProjectedPeakHigher", func(t *testing.T) {
		title, body := generateMorningSummary(t.Context(), "metrics_heavy", status, 12.0, 30.0, peakSolarKWH, time.Time{}, 88.0, loc)
		assert.Contains(t, title, "74% SOC")
		assert.Contains(t, body, "-60% vs yesterday")
		assert.Contains(t, body, "Battery projected to peak at ~88% today.")
	})

	t.Run("MetricsHeavyProjectedPeakNotCharging", func(t *testing.T) {
		title, body := generateMorningSummary(t.Context(), "metrics_heavy", status, 12.0, 30.0, peakSolarKWH, time.Time{}, 74.0, loc)
		assert.Contains(t, title, "74% SOC")
		assert.Contains(t, body, "-60% vs yesterday")
		assert.Contains(t, body, "Battery not projected to charge today (currently 74%).")
	})

	t.Run("MetricsHeavyProjectedPeakMarginalNotCharging", func(t *testing.T) {
		// Battery is at 74%, projected peak is 76% (+2% < 5% min delta). Should be treated as not charging.
		title, body := generateMorningSummary(t.Context(), "metrics_heavy", status, 12.0, 30.0, peakSolarKWH, time.Time{}, 76.0, loc)
		assert.Contains(t, title, "74% SOC")
		assert.Contains(t, body, "Battery not projected to charge today (currently 74%).")
	})

	t.Run("HomePlannerGreatSolar", func(t *testing.T) {
		title, body := generateMorningSummary(t.Context(), "home_planner", status, 35.0, 30.0, peakSolarKWH, hitCapacityAt, 100.0, loc)
		assert.Equal(t, "☀️ Great Solar Day Ahead", title)
		assert.Contains(t, body, "Full battery expected by 1:15 PM")
	})

	t.Run("HomePlannerClearSkiesAhead", func(t *testing.T) {
		title, body := generateMorningSummary(t.Context(), "home_planner", status, 35.0, 30.0, peakSolarKWH, time.Time{}, 88.0, loc)
		assert.Equal(t, "☀️ Clear Skies Ahead", title)
		assert.Contains(t, body, "Strong solar today (+17% vs yesterday) will help cover daytime home usage.")
	})

	t.Run("HomePlannerModerateSolar", func(t *testing.T) {
		title, body := generateMorningSummary(t.Context(), "home_planner", status, 24.0, 30.0, peakSolarKWH, time.Time{}, 80.0, loc)
		assert.Equal(t, "⛅ Moderate Solar Outlook", title)
		assert.Contains(t, body, "Moderate solar expected today (-20% vs yesterday)")
	})

	t.Run("HomePlannerLowSolar", func(t *testing.T) {
		title, body := generateMorningSummary(t.Context(), "home_planner", status, 8.0, 30.0, peakSolarKWH, time.Time{}, 74.0, loc)
		assert.Equal(t, "☁️ Low Solar Outlook", title)
		assert.Contains(t, body, "Solar will be limited today (-73% vs yesterday). Consider avoiding heavy loads.")
	})

	t.Run("ExecutiveSummary", func(t *testing.T) {
		title, body := generateMorningSummary(t.Context(), "executive", status, 38.0, 38.0, peakSolarKWH, hitCapacityAt, 100.0, loc)
		assert.Equal(t, "☀️ 38.0 kWh Solar Expected • 🔋 74% SOC", title)
		assert.Contains(t, body, "Great solar today; battery will fully top off by 1:15 PM")
	})

	t.Run("AutonomousPilot", func(t *testing.T) {
		title, body := generateMorningSummary(t.Context(), "pilot", status, 38.0, 30.0, peakSolarKWH, hitCapacityAt, 100.0, loc)
		assert.Equal(t, "🤖 RateRudder: Morning Outlook", title)
		assert.Contains(t, body, "Forecast shows 38.0 kWh solar refilling battery by 1:15 PM")
		assert.Contains(t, body, "Optimizing daytime self-consumption")
	})
}

func TestGenerateEveningSummary(t *testing.T) {
	loc, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)

	status := types.SystemStatus{
		BatterySOC:         85.0,
		BatteryCapacityKWH: 13.6,
		Timestamp:          time.Date(2026, 9, 4, 20, 0, 0, 0, loc),
	}

	hitDeficitAt := time.Date(2026, 9, 5, 1, 15, 0, 0, loc) // 1:15 AM

	t.Run("HomePlannerNoDeficit", func(t *testing.T) {
		title, body := generateEveningSummary(t.Context(), "home_planner", status, 42.0, 18.0, 20.0, 0.0, 20.0, time.Time{}, time.Time{}, loc)
		assert.Equal(t, "🌙 Evening Energy Wrap-up", title)
		assert.Contains(t, body, "Projected to power home through the night until tomorrow's solar")
		assert.Contains(t, body, "85%")
	})

	t.Run("HomePlannerWithDeficitETA", func(t *testing.T) {
		title, body := generateEveningSummary(t.Context(), "home_planner", status, 42.0, 18.0, 20.0, 0.0, 20.0, hitDeficitAt, time.Time{}, loc)
		assert.Equal(t, "🌙 Evening Energy Wrap-up", title)
		assert.Contains(t, body, "Projected to supply home until ~1:15 AM.")
		assert.Contains(t, body, "85%")
	})

	t.Run("HomePlannerWithScheduledCharge", func(t *testing.T) {
		scheduledChargeAt := time.Date(2026, 9, 5, 2, 0, 0, 0, loc)
		title, body := generateEveningSummary(t.Context(), "home_planner", status, 42.0, 18.0, 20.0, 0.0, 20.0, time.Time{}, scheduledChargeAt, loc)
		assert.Equal(t, "🌙 Evening Energy Wrap-up", title)
		assert.Contains(t, body, "Scheduled to charge from the grid at ~2:00 AM.")
	})

	t.Run("HomePlannerLowReserve", func(t *testing.T) {
		lowStatus := status
		lowStatus.BatterySOC = 18.0
		title, body := generateEveningSummary(t.Context(), "home_planner", lowStatus, 12.0, 25.0, 0.0, 10.0, 20.0, hitDeficitAt, time.Time{}, loc)
		assert.Equal(t, "🌙 Evening Energy Wrap-up", title)
		assert.Contains(t, body, "Reserve is low; home will switch to grid power shortly")
		assert.Contains(t, body, "18%")
	})

	t.Run("ExecutiveSummaryWithExport", func(t *testing.T) {
		title, body := generateEveningSummary(t.Context(), "executive", status, 42.1, 18.0, 15.5, 0.0, 20.0, hitDeficitAt, time.Time{}, loc)
		assert.Equal(t, "🌙 42.1 kWh Solar Today • 🔋 85% SOC", title)
		assert.Contains(t, body, "15.5 kWh exported to the grid")
	})

	t.Run("ExecutiveSummarySmallExportOmitted", func(t *testing.T) {
		title, body := generateEveningSummary(t.Context(), "executive", status, 25.0, 20.0, 0.8, 0.0, 20.0, hitDeficitAt, time.Time{}, loc)
		assert.Equal(t, "🌙 25.0 kWh Solar Today • 🔋 85% SOC", title)
		assert.NotContains(t, body, "exported")
		assert.Contains(t, body, "fully covering home needs")
	})

	t.Run("ExecutiveSummaryFullyCovering", func(t *testing.T) {
		title, body := generateEveningSummary(t.Context(), "executive", status, 25.0, 20.0, 0.0, 0.0, 20.0, hitDeficitAt, time.Time{}, loc)
		assert.Equal(t, "🌙 25.0 kWh Solar Today • 🔋 85% SOC", title)
		assert.Contains(t, body, "fully covering home needs")
	})

	t.Run("ExecutiveSummaryPartiallyCovering", func(t *testing.T) {
		title, body := generateEveningSummary(t.Context(), "executive", status, 10.0, 20.0, 0.0, 10.0, 20.0, hitDeficitAt, time.Time{}, loc)
		assert.Equal(t, "🌙 10.0 kWh Solar Today • 🔋 85% SOC", title)
		assert.Contains(t, body, "covered 50% of home use")
	})

	t.Run("AutonomousPilotWithDeficit", func(t *testing.T) {
		title, body := generateEveningSummary(t.Context(), "pilot", status, 42.0, 18.0, 15.0, 0.0, 20.0, hitDeficitAt, time.Time{}, loc)
		assert.Equal(t, "🤖 RateRudder: Evening Wrap-up", title)
		assert.Contains(t, body, "will supply home until ~1:15 AM.")
	})

	t.Run("AutonomousPilotWithScheduledCharge", func(t *testing.T) {
		scheduledChargeAt := time.Date(2026, 9, 5, 2, 0, 0, 0, loc)
		title, body := generateEveningSummary(t.Context(), "pilot", status, 42.0, 18.0, 15.0, 0.0, 20.0, time.Time{}, scheduledChargeAt, loc)
		assert.Equal(t, "🤖 RateRudder: Evening Wrap-up", title)
		assert.Contains(t, body, "Scheduled to charge from the grid at ~2:00 AM.")
	})

	t.Run("AutonomousPilotNoDeficit", func(t *testing.T) {
		title, body := generateEveningSummary(t.Context(), "pilot", status, 42.0, 18.0, 15.0, 0.0, 20.0, time.Time{}, time.Time{}, loc)
		assert.Equal(t, "🤖 RateRudder: Evening Wrap-up", title)
		assert.Contains(t, body, "projected to power home through sunrise")
	})

	t.Run("MetricsHeavyWithDeficit", func(t *testing.T) {
		title, body := generateEveningSummary(t.Context(), "metrics_heavy", status, 42.0, 18.0, 15.0, 0.0, 20.0, hitDeficitAt, time.Time{}, loc)
		assert.Contains(t, title, "42.0 kWh Solar")
		assert.Contains(t, title, "85% SOC")
		assert.Contains(t, body, "42.0 kWh solar")
		assert.Contains(t, body, "18.0 kWh home")
		assert.Contains(t, body, "15.0 kWh exported")
		assert.Contains(t, body, "powers home until ~1:15 AM")
	})

	t.Run("MetricsHeavyWithScheduledCharge", func(t *testing.T) {
		scheduledChargeAt := time.Date(2026, 9, 5, 2, 0, 0, 0, loc)
		_, body := generateEveningSummary(t.Context(), "metrics_heavy", status, 42.0, 18.0, 15.0, 0.0, 20.0, time.Time{}, scheduledChargeAt, loc)
		assert.Contains(t, body, "scheduled to charge from grid at ~2:00 AM")
	})

	t.Run("MetricsHeavyNoDeficit", func(t *testing.T) {
		title, body := generateEveningSummary(t.Context(), "metrics_heavy", status, 42.0, 18.0, 0.0, 5.0, 20.0, time.Time{}, time.Time{}, loc)
		assert.Contains(t, title, "42.0 kWh Solar")
		assert.Contains(t, title, "85% SOC")
		assert.Contains(t, body, "5.0 kWh imported")
		assert.Contains(t, body, "powers home through sunrise")
	})

	t.Run("MetricsHeavySmallExportAndImportOmitted", func(t *testing.T) {
		_, body := generateEveningSummary(t.Context(), "metrics_heavy", status, 42.0, 18.0, 0.1, 0.9, 20.0, time.Time{}, time.Time{}, loc)
		assert.Contains(t, body, "Today: 42.0 kWh solar, 18.0 kWh home.")
		assert.NotContains(t, body, "exported")
		assert.NotContains(t, body, "imported")
	})

	t.Run("MetricsHeavyLowReserve", func(t *testing.T) {
		lowStatus := status
		lowStatus.BatterySOC = 12.0
		title, body := generateEveningSummary(t.Context(), "metrics_heavy", lowStatus, 47.0, 51.7, 7.1, 0.0, 25.0, time.Time{}, time.Time{}, loc)
		assert.Contains(t, title, "47.0 kWh Solar")
		assert.Contains(t, title, "12% SOC")
		assert.Contains(t, body, "reserve is low; home will switch to grid power shortly")
	})

	t.Run("PilotLowReserve", func(t *testing.T) {
		lowStatus := status
		lowStatus.BatterySOC = 12.0
		title, body := generateEveningSummary(t.Context(), "pilot", lowStatus, 47.0, 51.7, 7.1, 0.0, 25.0, time.Time{}, time.Time{}, loc)
		assert.Equal(t, "🤖 RateRudder: Evening Wrap-up", title)
		assert.Contains(t, body, "Reserve is low; home will switch to grid power shortly")
	})

	t.Run("HomePlannerLowReserveNoDeficit", func(t *testing.T) {
		lowStatus := status
		lowStatus.BatterySOC = 12.0
		title, body := generateEveningSummary(t.Context(), "home_planner", lowStatus, 47.0, 51.7, 7.1, 0.0, 25.0, time.Time{}, time.Time{}, loc)
		assert.Equal(t, "🌙 Evening Energy Wrap-up", title)
		assert.Contains(t, body, "Reserve is low; home will switch to grid power shortly")
	})
}

func TestEncryptWebPushPayload(t *testing.T) {
	t.Run("ValidEncryption", func(t *testing.T) {
		// Generate client keypair & auth
		clientPriv, err := ecdh.P256().GenerateKey(rand.Reader)
		require.NoError(t, err)
		clientPubB64 := base64.RawURLEncoding.EncodeToString(clientPriv.PublicKey().Bytes())

		authBytes := make([]byte, 16)
		_, err = rand.Read(authBytes)
		require.NoError(t, err)
		clientAuthB64 := base64.RawURLEncoding.EncodeToString(authBytes)

		plaintext := []byte(`{"title":"Test","body":"Hello World"}`)
		ciphertext, encoding, err := encryptWebPushPayload(plaintext, clientPubB64, clientAuthB64)
		require.NoError(t, err)
		assert.Equal(t, "aes128gcm", encoding)
		assert.NotEmpty(t, ciphertext)
		// RFC 8188 header length: 16 (salt) + 4 (rs) + 1 (idlen) + 65 (key) = 86 bytes minimum
		assert.Greater(t, len(ciphertext), 86)
	})

	t.Run("InvalidSubscriberKey", func(t *testing.T) {
		_, _, err := encryptWebPushPayload([]byte("test"), "invalid-key", "invalid-auth")
		assert.Error(t, err)
	})

	t.Run("RejectsNon16ByteAuthAndOffCurvePublicKey", func(t *testing.T) {
		validKeys := generateTestPushSubscriptionKeys(t)

		// 15-byte and 17-byte auth secrets must fail RFC 8291 Section 3.1 validation
		shortAuth := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x42}, 15))
		longAuth := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x42}, 17))
		_, _, errShort := encryptWebPushPayload([]byte("test"), validKeys.P256DH, shortAuth)
		assert.ErrorContains(t, errShort, "expected 16 bytes")
		_, _, errLong := encryptWebPushPayload([]byte("test"), validKeys.P256DH, longAuth)
		assert.ErrorContains(t, errLong, "expected 16 bytes")

		// 65-byte uncompressed header (0x04) with coordinates (1, 1) not on P-256 curve
		offCurve := make([]byte, 65)
		offCurve[0] = 0x04
		offCurve[32] = 0x01
		offCurve[64] = 0x01
		offCurveB64 := base64.RawURLEncoding.EncodeToString(offCurve)
		_, _, errOffCurve := encryptWebPushPayload([]byte("test"), offCurveB64, validKeys.Auth)
		assert.Error(t, errOffCurve)
	})
}

func TestWebPushTopic(t *testing.T) {
	t.Run("EmptyTag", func(t *testing.T) {
		assert.Equal(t, "", webPushTopic(""))
	})

	t.Run("ShortCompliantTag", func(t *testing.T) {
		tag := "raterudder-home"
		assert.Equal(t, "raterudder-home", webPushTopic(tag))
	})

	t.Run("SpecialCharactersStripped", func(t *testing.T) {
		tag := "raterudder@site#1!"
		assert.Equal(t, "rateruddersite1", webPushTopic(tag))
	})

	t.Run("LongTagHashedToAtMost32Chars", func(t *testing.T) {
		longTag := "raterudder-very-long-site-id-12345-price-spike-alert"
		topic := webPushTopic(longTag)
		assert.NotEmpty(t, topic)
		assert.LessOrEqual(t, len(topic), 32)
		// Deterministic
		assert.Equal(t, topic, webPushTopic(longTag))
		// Base64URL character compliance check
		for _, r := range topic {
			valid := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-'
			assert.True(t, valid, "Topic contains invalid character: %c", r)
		}
	})
}

const testPushBaseURL = "https://fcm.googleapis.com"

type pushRoundTripFunc func(*http.Request) (*http.Response, error)

func (f pushRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func newMockPushHTTPClient(rt pushRoundTripFunc) *http.Client {
	return &http.Client{
		Transport: rt,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return errors.New("redirects are not allowed")
		},
	}
}

func TestValidatePushSubscriptionEndpoint(t *testing.T) {
	t.Run("AllowsPublicHTTPSPushServices", func(t *testing.T) {
		uFCM, err := validatePushSubscriptionEndpoint("https://fcm.googleapis.com/fcm/send/eXampleToken123")
		require.NoError(t, err)
		assert.Equal(t, "fcm.googleapis.com", uFCM.Hostname())

		uFCM443, err := validatePushSubscriptionEndpoint("https://fcm.googleapis.com:443/fcm/send/eXampleToken123")
		require.NoError(t, err)
		assert.Equal(t, "443", uFCM443.Port())

		uMozilla, err := validatePushSubscriptionEndpoint("https://updates.push.services.mozilla.com/wpush/v2/gAAAAABk")
		require.NoError(t, err)
		assert.Equal(t, "updates.push.services.mozilla.com", uMozilla.Hostname())

		uApple, err := validatePushSubscriptionEndpoint("https://web.push.apple.com/QNl0exampleToken")
		require.NoError(t, err)
		assert.Equal(t, "web.push.apple.com", uApple.Hostname())

		uWNS, err := validatePushSubscriptionEndpoint("https://wns2-bn2p.notify.windows.com/w/?token=AwYAAAC8example%3d")
		require.NoError(t, err)
		assert.Equal(t, "wns2-bn2p.notify.windows.com", uWNS.Hostname())
	})

	t.Run("RejectsNonHTTPS", func(t *testing.T) {
		_, errEmpty := validatePushSubscriptionEndpoint("")
		assert.ErrorContains(t, errEmpty, "required")

		_, errHTTP := validatePushSubscriptionEndpoint("http://fcm.googleapis.com/fcm/send/abc")
		assert.ErrorContains(t, errHTTP, "https")

		_, errFTP := validatePushSubscriptionEndpoint("ftp://fcm.googleapis.com/fcm/send/abc")
		assert.ErrorContains(t, errFTP, "https")

		_, errSchemeRel := validatePushSubscriptionEndpoint("//fcm.googleapis.com/fcm/send/abc")
		assert.ErrorContains(t, errSchemeRel, "https")
	})

	t.Run("RejectsNonDefaultPort", func(t *testing.T) {
		_, errCustomPort := validatePushSubscriptionEndpoint("https://fcm.googleapis.com:8443/fcm/send/abc")
		assert.ErrorContains(t, errCustomPort, "port")

		_, errPort80 := validatePushSubscriptionEndpoint("https://fcm.googleapis.com:80/fcm/send/abc")
		assert.ErrorContains(t, errPort80, "port")

		_, errLeadingZero := validatePushSubscriptionEndpoint("https://fcm.googleapis.com:0443/fcm/send/abc")
		assert.ErrorContains(t, errLeadingZero, "port")

		_, errTrailingColon := validatePushSubscriptionEndpoint("https://fcm.googleapis.com:/fcm/send/abc")
		assert.ErrorContains(t, errTrailingColon, "port")
	})

	t.Run("RejectsRootOrEmptyPath", func(t *testing.T) {
		_, errNoPath := validatePushSubscriptionEndpoint("https://fcm.googleapis.com")
		assert.ErrorContains(t, errNoPath, "non-root path")

		_, errRootPath := validatePushSubscriptionEndpoint("https://fcm.googleapis.com/")
		assert.ErrorContains(t, errRootPath, "non-root path")
	})

	t.Run("RejectsDotPathSegmentsAndBackslashes", func(t *testing.T) {
		_, errSingleDot := validatePushSubscriptionEndpoint("https://fcm.googleapis.com/./send")
		assert.ErrorContains(t, errSingleDot, "dot path segments")

		_, errDoubleDot := validatePushSubscriptionEndpoint("https://fcm.googleapis.com/fcm/../send")
		assert.ErrorContains(t, errDoubleDot, "dot path segments")

		_, errEncodedDot := validatePushSubscriptionEndpoint("https://fcm.googleapis.com/fcm/%2e%2e/send")
		assert.ErrorContains(t, errEncodedDot, "dot path segments")

		_, errEncodedSlash := validatePushSubscriptionEndpoint("https://fcm.googleapis.com/fcm/%2f/send")
		assert.ErrorContains(t, errEncodedSlash, "dot path segments")

		_, errBackslash := validatePushSubscriptionEndpoint(`https://fcm.googleapis.com\evil.com/send`)
		assert.ErrorContains(t, errBackslash, "backslashes")
	})

	t.Run("RejectsUserinfoFragmentWhitespaceAndControlChars", func(t *testing.T) {
		_, errUser := validatePushSubscriptionEndpoint("https://user:pass@fcm.googleapis.com/fcm/send/abc")
		assert.ErrorContains(t, errUser, "userinfo")

		_, errFrag := validatePushSubscriptionEndpoint("https://fcm.googleapis.com/fcm/send/abc#frag")
		assert.ErrorContains(t, errFrag, "fragment")

		_, errSpace := validatePushSubscriptionEndpoint(" https://fcm.googleapis.com/fcm/send/abc")
		assert.ErrorContains(t, errSpace, "whitespace")

		_, errCtrl := validatePushSubscriptionEndpoint("https://fcm.googleapis.com/fcm/send/abc\n")
		assert.ErrorContains(t, errCtrl, "whitespace")

		_, errMidCtrl := validatePushSubscriptionEndpoint("https://fcm.googleapis.com/fcm/\x00send/abc")
		assert.ErrorContains(t, errMidCtrl, "control characters")
	})

	t.Run("RejectsIPLiteralsAndNonPublicDomains", func(t *testing.T) {
		_, errLoopback := validatePushSubscriptionEndpoint("https://127.0.0.1/push/1")
		assert.ErrorContains(t, errLoopback, "IP address")

		_, errPrivate := validatePushSubscriptionEndpoint("https://10.0.0.1/push/1")
		assert.ErrorContains(t, errPrivate, "IP address")

		_, errMetadataIP := validatePushSubscriptionEndpoint("https://169.254.169.254/latest/meta-data")
		assert.ErrorContains(t, errMetadataIP, "IP address")

		_, errIPv6 := validatePushSubscriptionEndpoint("https://[::1]/push/1")
		assert.ErrorContains(t, errIPv6, "IP address")

		_, errIPv6Zone := validatePushSubscriptionEndpoint("https://[fe80::1%25eth0]/push/1")
		assert.ErrorContains(t, errIPv6Zone, "IP address")

		_, errShortIPv4 := validatePushSubscriptionEndpoint("https://127.1/push/1")
		assert.ErrorContains(t, errShortIPv4, "IP address")

		_, errOctalIPv4 := validatePushSubscriptionEndpoint("https://0177.0.0.1/push/1")
		assert.ErrorContains(t, errOctalIPv4, "IP address")

		_, errLocalhost := validatePushSubscriptionEndpoint("https://localhost/push/1")
		assert.ErrorContains(t, errLocalhost, "public domain")

		_, errSubLocalhost := validatePushSubscriptionEndpoint("https://app.localhost/push/1")
		assert.ErrorContains(t, errSubLocalhost, "public domain")

		_, errTrailingDot := validatePushSubscriptionEndpoint("https://localhost./push/1")
		assert.ErrorContains(t, errTrailingDot, "valid host")

		_, errSingleLabel := validatePushSubscriptionEndpoint("https://metadata/computeMetadata/v1")
		assert.ErrorContains(t, errSingleLabel, "public domain")

		_, errInternal := validatePushSubscriptionEndpoint("https://metadata.google.internal/computeMetadata/v1")
		assert.ErrorContains(t, errInternal, "public domain")

		_, errMDNS := validatePushSubscriptionEndpoint("https://printer.local/push/1")
		assert.ErrorContains(t, errMDNS, "public domain")
	})

	t.Run("RejectsMalformedDNSHostnames", func(t *testing.T) {
		_, errUnderscore := validatePushSubscriptionEndpoint("https://bad_host.example.com/push/1")
		assert.ErrorContains(t, errUnderscore, "valid host")

		_, errLeadingHyphen := validatePushSubscriptionEndpoint("https://-bad.example.com/push/1")
		assert.ErrorContains(t, errLeadingHyphen, "valid host")

		_, errTrailingHyphen := validatePushSubscriptionEndpoint("https://bad-.example.com/push/1")
		assert.ErrorContains(t, errTrailingHyphen, "valid host")

		longLabel := strings.Repeat("a", 64)
		_, errLongLabel := validatePushSubscriptionEndpoint("https://" + longLabel + ".example.com/push/1")
		assert.ErrorContains(t, errLongLabel, "valid host")

		longHost := strings.Repeat("a.", 126) + "com" // 255 chars (> 253)
		_, errLongHost := validatePushSubscriptionEndpoint("https://" + longHost + "/push/1")
		assert.ErrorContains(t, errLongHost, "valid host")
	})
}

func TestSendWebPush(t *testing.T) {
	now := time.Date(2026, 9, 4, 7, 10, 0, 0, time.UTC)

	t.Run("ValidHTTPSAndDefaultPort443UsesCanonicalOriginAudience", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)
		user := createTestPushUser(t, "user1@test.com", "https://fcm.googleapis.com:443/fcm/send/sub-1")
		sub := user.Subscriptions[0]

		var capturedReq *http.Request
		srv.pushHTTPClient = newMockPushHTTPClient(func(r *http.Request) (*http.Response, error) {
			capturedReq = r
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       http.NoBody,
				Header:     make(http.Header),
				Request:    r,
			}, nil
		})

		code, err := srv.sendWebPush(context.Background(), sub, pushPayload{
			Title: "Hello",
			Body:  "World",
			Tag:   "raterudder-test",
		}, 300, "high")
		require.NoError(t, err)
		assert.Equal(t, http.StatusCreated, code)
		if assert.NotNil(t, capturedReq) {
			assert.Equal(t, "https://fcm.googleapis.com:443/fcm/send/sub-1", capturedReq.URL.String())
			assert.Equal(t, "aes128gcm", capturedReq.Header.Get("Content-Encoding"))
			assert.Equal(t, "300", capturedReq.Header.Get("TTL"))
			assert.Equal(t, "high", capturedReq.Header.Get("Urgency"))
			assert.Equal(t, "raterudder-test", capturedReq.Header.Get("Topic"))

			authHeader := capturedReq.Header.Get("Authorization")
			require.True(t, strings.HasPrefix(authHeader, "vapid t="))
			jwtPart := strings.Split(strings.TrimPrefix(authHeader, "vapid t="), ",")[0]
			segments := strings.Split(jwtPart, ".")
			if assert.Len(t, segments, 3) {
				claimsJSON, decErr := base64.RawURLEncoding.DecodeString(segments[1])
				require.NoError(t, decErr)
				var claims map[string]any
				require.NoError(t, json.Unmarshal(claimsJSON, &claims))
				assert.Equal(t, "https://fcm.googleapis.com", claims["aud"])
			}
		}
	})

	t.Run("RejectsStoredInvalidEndpointsBeforeDial", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)
		baseUser := createTestPushUser(t, "user1@test.com", "https://fcm.googleapis.com/fcm/send/sub-1")

		var roundTrips atomic.Int32
		srv.pushHTTPClient = newMockPushHTTPClient(func(r *http.Request) (*http.Response, error) {
			roundTrips.Add(1)
			return &http.Response{StatusCode: http.StatusCreated, Body: http.NoBody, Request: r}, nil
		})

		assertSendRejected := func(endpoint string) {
			t.Helper()
			sub := baseUser.Subscriptions[0]
			sub.Endpoint = endpoint
			code, err := srv.sendWebPush(context.Background(), sub, pushPayload{Title: "T", Body: "B"}, 60, "normal")
			assert.Equal(t, 0, code)
			assert.ErrorContains(t, err, "invalid push subscription endpoint")
		}

		assertSendRejected("http://fcm.googleapis.com/fcm/send/sub-1")
		assertSendRejected("http://127.0.0.1:8080/internal")
		assertSendRejected("https://127.0.0.1/push")
		assertSendRejected("https://10.128.0.5/push")
		assertSendRejected("https://169.254.169.254/latest/meta-data")
		assertSendRejected("https://[::1]/push")
		assertSendRejected("https://localhost/push")
		assertSendRejected("https://metadata.google.internal/computeMetadata/v1")
		assertSendRejected("https://fcm.googleapis.com:8443/push")
		assert.Equal(t, int32(0), roundTrips.Load())
	})

	t.Run("DefaultSSRFSafeClientBlocksLoopbackAndPrivateIPsAtDialTime", func(t *testing.T) {
		var canaryHits atomic.Int32
		internalLis, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		internalSrv := &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				canaryHits.Add(1)
				w.WriteHeader(http.StatusOK)
			}),
		}
		go func() { _ = internalSrv.Serve(internalLis) }()
		t.Cleanup(func() {
			_ = internalSrv.Close()
			_ = internalLis.Close()
		})

		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)
		srv.pushHTTPClient = nil // Verify getPushHTTPClient() defaults to common.SSRFSafeHTTPClient
		ssrfTransport := srv.getPushHTTPClient().Transport
		user := createTestPushUser(t, "user1@test.com", "https://fcm.googleapis.com/fcm/send/sub-1")
		sub := user.Subscriptions[0]

		// Simulate DNS resolving fcm.googleapis.com to loopback canary listener
		srv.pushHTTPClient = &http.Client{
			Transport: pushRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				cloned := r.Clone(r.Context())
				cloned.URL.Scheme = "http"
				cloned.URL.Host = internalLis.Addr().String()
				return ssrfTransport.RoundTrip(cloned)
			}),
			CheckRedirect: defaultPushHTTPClient.CheckRedirect,
		}
		_, errLoopback := srv.sendWebPush(context.Background(), sub, pushPayload{Title: "T", Body: "B"}, 60, "normal")
		assert.ErrorContains(t, errLoopback, "blocked IP address")
		assert.Equal(t, int32(0), canaryHits.Load())

		// Simulate DNS resolving fcm.googleapis.com to private RFC1918 VPC address
		srv.pushHTTPClient = &http.Client{
			Transport: pushRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				cloned := r.Clone(r.Context())
				cloned.URL.Host = "10.128.0.10:443"
				return ssrfTransport.RoundTrip(cloned)
			}),
			CheckRedirect: defaultPushHTTPClient.CheckRedirect,
		}
		_, errPrivate := srv.sendWebPush(context.Background(), sub, pushPayload{Title: "T", Body: "B"}, 60, "normal")
		assert.ErrorContains(t, errPrivate, "blocked IP address")
		assert.Equal(t, int32(0), canaryHits.Load())
	})

	t.Run("DefaultSSRFSafeClientBlocksRedirects", func(t *testing.T) {
		var canaryHits atomic.Int32
		internalLis, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		internalSrv := &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				canaryHits.Add(1)
				w.WriteHeader(http.StatusOK)
			}),
		}
		go func() { _ = internalSrv.Serve(internalLis) }()
		t.Cleanup(func() {
			_ = internalSrv.Close()
			_ = internalLis.Close()
		})

		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)
		srv.pushHTTPClient = nil
		baseClient := *srv.getPushHTTPClient()
		baseClient.Transport = pushRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			h := make(http.Header)
			h.Set("Location", fmt.Sprintf("http://%s/internal-admin/ssrf-canary", internalLis.Addr().String()))
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     h,
				Body:       http.NoBody,
				Request:    r,
			}, nil
		})
		srv.pushHTTPClient = &baseClient

		user := createTestPushUser(t, "user1@test.com", "https://fcm.googleapis.com/fcm/send/sub-1")
		_, errSend := srv.sendWebPush(context.Background(), user.Subscriptions[0], pushPayload{Title: "T", Body: "B"}, 60, "normal")
		assert.ErrorContains(t, errSend, "redirects are not allowed")
		assert.Equal(t, int32(0), canaryHits.Load())
	})

	t.Run("Non2xxReturnsStatusCodeAndError", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)
		user := createTestPushUser(t, "user1@test.com", "https://fcm.googleapis.com/fcm/send/sub-1")

		for _, statusCode := range []int{http.StatusNotFound, http.StatusGone, http.StatusTooManyRequests, http.StatusInternalServerError} {
			srv.pushHTTPClient = newMockPushHTTPClient(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: statusCode,
					Body:       http.NoBody,
					Header:     make(http.Header),
					Request:    r,
				}, nil
			})
			gotCode, errSend := srv.sendWebPush(context.Background(), user.Subscriptions[0], pushPayload{Title: "T", Body: "B"}, 60, "normal")
			assert.Equal(t, statusCode, gotCode)
			assert.ErrorContains(t, errSend, fmt.Sprintf("%d", statusCode))
		}
	})
}

func createTestEndpointsServer(t *testing.T, mockS *storagemock.MockDatabase) (*Server, http.Handler, string, string) {
	t.Helper()
	mockS.On("GetFeatureConfig", mock.Anything, "production").Return(feats.Config{}, time.Time{}, nil).Maybe()
	privB64, pubB64 := generateTestVAPIDKeys(t)
	privKey, pubKey, err := parseVAPIDPrivateKey(privB64)
	require.NoError(t, err)

	srv := &Server{
		storage:            mockS,
		vapidKey:           privKey,
		vapidPublicKey:     pubKey,
		vapidSubject:       "mailto:support@raterudder.com",
		bypassAuth:         true,
		generalRateLimit:   rate.Every(time.Minute / 30),
		generalBurst:       30,
		sensitiveRateLimit: rate.Every(time.Minute / 10),
		sensitiveBurst:     10,
		nowFunc: func() time.Time {
			return time.Date(2026, 9, 4, 7, 10, 0, 0, time.UTC)
		},
	}
	return srv, srv.setupHandler(), privB64, pubB64
}

func TestHandleGetVAPIDPublicKey(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, pubB64 := createTestEndpointsServer(t, mockS)

		req := httptest.NewRequest(http.MethodGet, "/api/notifications/vapidPublicKey", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "application/octet-stream", rec.Header().Get("Content-Type"))
		expectedBytes, err := decodeBase64Key(pubB64)
		require.NoError(t, err)
		assert.Equal(t, expectedBytes, rec.Body.Bytes())
		assert.Equal(t, 65, len(rec.Body.Bytes()))
	})

	t.Run("Disabled", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		mockS.On("GetFeatureConfig", mock.Anything, "production").Return(feats.Config{}, time.Time{}, nil).Maybe()
		disabledSrv := &Server{
			storage:            mockS,
			bypassAuth:         true,
			generalRateLimit:   rate.Every(time.Minute / 30),
			generalBurst:       30,
			sensitiveRateLimit: rate.Every(time.Minute / 10),
			sensitiveBurst:     10,
		}
		disabledHandler := disabledSrv.setupHandler()

		req := httptest.NewRequest(http.MethodGet, "/api/notifications/vapidPublicKey", nil)
		rec := httptest.NewRecorder()
		disabledHandler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	})
}

func TestHandleSubscribe(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)
		mockS.On("AddUserPushSubscription", mock.Anything, "fake", mock.Anything).Return(nil).Once()

		subReq := subscribeRequest{
			Subscription: types.PushSubscription{
				Endpoint:  "https://fcm.googleapis.com/fcm/send/test-sub-id",
				Keys:      generateTestPushSubscriptionKeys(t),
				UserAgent: "TestBrowser",
			},
			SendTest: false,
		}
		body, err := json.Marshal(subReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/subscribe", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
	})

	t.Run("Disabled", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		mockS.On("GetFeatureConfig", mock.Anything, "production").Return(feats.Config{}, time.Time{}, nil).Maybe()
		disabledSrv := &Server{
			storage:            mockS,
			bypassAuth:         true,
			generalRateLimit:   rate.Every(time.Minute / 30),
			generalBurst:       30,
			sensitiveRateLimit: rate.Every(time.Minute / 10),
			sensitiveBurst:     10,
		}
		disabledHandler := disabledSrv.setupHandler()

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/subscribe", bytes.NewReader([]byte("{}")))
		rec := httptest.NewRecorder()
		disabledHandler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	})

	t.Run("InvalidBody", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/subscribe", bytes.NewReader([]byte("invalid json")))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("MissingRequiredFields", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		subReq := subscribeRequest{
			Subscription: types.PushSubscription{
				Endpoint: "",
			},
		}
		body, err := json.Marshal(subReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/subscribe", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("StorageError", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		mockS.On("AddUserPushSubscription", mock.Anything, "fake", mock.Anything).Return(errors.New("db error")).Once()

		subReq := subscribeRequest{
			Subscription: types.PushSubscription{
				Endpoint:  "https://fcm.googleapis.com/fcm/send/test-sub-id",
				Keys:      generateTestPushSubscriptionKeys(t),
				UserAgent: "TestBrowser",
			},
		}
		body, err := json.Marshal(subReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/subscribe", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusInternalServerError, rec.Code)
	})

	t.Run("SendTestWithPublicHTTPSUsesPushClient", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv, handler, _, _ := createTestEndpointsServer(t, mockS)
		user := createTestPushUser(t, "fake", "https://fcm.googleapis.com/fcm/send/test-sub-id")

		var pushCalls atomic.Int32
		srv.pushHTTPClient = newMockPushHTTPClient(func(r *http.Request) (*http.Response, error) {
			pushCalls.Add(1)
			assert.Equal(t, "https://fcm.googleapis.com/fcm/send/test-sub-id", r.URL.String())
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       http.NoBody,
				Header:     make(http.Header),
				Request:    r,
			}, nil
		})
		mockS.On("AddUserPushSubscription", mock.Anything, "fake", mock.Anything).Return(nil).Once()

		subReq := subscribeRequest{
			Subscription: user.Subscriptions[0],
			SendTest:     true,
		}
		body, err := json.Marshal(subReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/subscribe", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, int32(1), pushCalls.Load())
		mockS.AssertExpectations(t)
	})

	t.Run("RejectsLoopbackSSRFCanaryWithSessionCookie", func(t *testing.T) {
		var canaryHits atomic.Int32
		internalLis, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		internalSrv := &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				canaryHits.Add(1)
				w.WriteHeader(http.StatusOK)
			}),
		}
		go func() { _ = internalSrv.Serve(internalLis) }()
		t.Cleanup(func() {
			_ = internalSrv.Close()
			_ = internalLis.Close()
		})

		mockS := &storagemock.MockDatabase{}
		mockS.On("GetFeatureConfig", mock.Anything, "production").Return(feats.Config{}, time.Time{}, nil).Maybe()
		mockS.On("GetUser", mock.Anything, "user-1").Return(types.User{
			ID:            "user-1",
			Email:         "user1@example.com",
			SessionSecret: "sec-1",
		}, nil)

		privB64, _ := generateTestVAPIDKeys(t)
		privKey, pubKey, err := parseVAPIDPrivateKey(privB64)
		require.NoError(t, err)

		now := time.Date(2026, 9, 4, 7, 10, 0, 0, time.UTC)
		srv := &Server{
			storage:              mockS,
			vapidKey:             privKey,
			vapidPublicKey:       pubKey,
			vapidSubject:         "mailto:support@raterudder.com",
			sessionEncryptionKey: "0123456789abcdef0123456789abcdef",
			generalRateLimit:     rate.Every(time.Minute / 30),
			generalBurst:         30,
			sensitiveRateLimit:   rate.Every(time.Minute / 10),
			sensitiveBurst:       10,
			nowFunc:              func() time.Time { return now },
		}
		handler := srv.setupHandler()

		sessionToken, err := srv.createSessionToken("user-1", "user1@example.com", "sec-1", time.Hour)
		require.NoError(t, err)

		subKey, err := ecdh.P256().GenerateKey(rand.Reader)
		require.NoError(t, err)
		subPubB64 := base64.RawURLEncoding.EncodeToString(subKey.PublicKey().Bytes())
		subAuthB64 := base64.RawURLEncoding.EncodeToString([]byte("1234567812345678"))

		canaryTarget := fmt.Sprintf("http://%s/internal-admin/ssrf-canary?probe=1", internalLis.Addr().String())
		subPayload := map[string]any{
			"subscription": map[string]any{
				"endpoint": canaryTarget,
				"keys":     map[string]string{"p256dh": subPubB64, "auth": subAuthB64},
			},
			"sendTest": true,
		}
		body, err := json.Marshal(subPayload)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/subscribe", bytes.NewReader(body))
		req.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Equal(t, int32(0), canaryHits.Load())
		mockS.AssertNotCalled(t, "AddUserPushSubscription", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("RejectsInvalidEndpoints", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		assertRejected := func(endpoint string) {
			t.Helper()
			subReq := subscribeRequest{
				Subscription: types.PushSubscription{
					Endpoint: endpoint,
					Keys:     types.PushSubscriptionKeys{P256DH: "test-p256dh", Auth: "test-auth"},
				},
				SendTest: true,
			}
			body, err := json.Marshal(subReq)
			require.NoError(t, err)

			req := httptest.NewRequest(http.MethodPost, "/api/notifications/subscribe", bytes.NewReader(body))
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			assert.Equal(t, http.StatusBadRequest, rec.Code)
		}

		assertRejected("http://fcm.googleapis.com/fcm/send/test-sub-id")
		assertRejected("https://127.0.0.1/push/1")
		assertRejected("https://10.0.0.1/push/1")
		assertRejected("https://169.254.169.254/latest/meta-data")
		assertRejected("https://[::1]/push/1")
		assertRejected("https://localhost/push/1")
		assertRejected("https://sub.localhost/push/1")
		assertRejected("https://metadata.google.internal/computeMetadata/v1")
		assertRejected("https://fcm.googleapis.com:8443/fcm/send/test-sub-id")
		assertRejected("https://fcm.googleapis.com/")
		assertRejected("https://user:pass@fcm.googleapis.com/fcm/send/test-sub-id")
		assertRejected("https://fcm.googleapis.com/fcm/send/test-sub-id#frag")
		mockS.AssertNotCalled(t, "AddUserPushSubscription", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("EmitsEventOnlyForNewDevice", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv, _, _, _ := createTestEndpointsServer(t, mockS)

		endpoint := "https://fcm.googleapis.com/fcm/send/device-1"
		subReq := subscribeRequest{
			Subscription: types.PushSubscription{
				Endpoint: endpoint,
				AppType:  types.PushSubscriptionAppTypeStandalone,
				Keys:     generateTestPushSubscriptionKeys(t),
			},
		}
		body, err := json.Marshal(subReq)
		require.NoError(t, err)

		mockS.On("AddUserPushSubscription", mock.Anything, "user1", mock.Anything).Return(nil).Twice()

		// 1. New device -> emits notification_device_subscribed
		ctx1, logBuf1 := captureJSONLogs(context.Background())
		ctx1 = context.WithValue(ctx1, userContextKey, types.User{ID: "user1"})
		req1 := httptest.NewRequest(http.MethodPost, "/api/notifications/subscribe", bytes.NewReader(body)).WithContext(ctx1)
		rec1 := httptest.NewRecorder()
		srv.handleSubscribe(rec1, req1)
		assert.Equal(t, http.StatusOK, rec1.Code)
		if entry, ok := findLoggedEvent(t, logBuf1.String(), eventNotificationDeviceSubscribed); assert.True(t, ok) {
			assert.Equal(t, "user1", entry["userID"])
			assert.Equal(t, types.PushSubscriptionAppTypeStandalone, entry["appType"])
		}

		// 2. Existing device re-subscribing -> does NOT emit notification_device_subscribed
		ctx2, logBuf2 := captureJSONLogs(context.Background())
		ctx2 = context.WithValue(ctx2, userContextKey, types.User{
			ID: "user1",
			Subscriptions: []types.PushSubscription{
				{Endpoint: endpoint},
			},
		})
		req2 := httptest.NewRequest(http.MethodPost, "/api/notifications/subscribe", bytes.NewReader(body)).WithContext(ctx2)
		rec2 := httptest.NewRecorder()
		srv.handleSubscribe(rec2, req2)
		assert.Equal(t, http.StatusOK, rec2.Code)
		_, found := findLoggedEvent(t, logBuf2.String(), eventNotificationDeviceSubscribed)
		assert.False(t, found, "re-subscribing an existing device should not emit notification_device_subscribed")

		mockS.AssertExpectations(t)
	})

	t.Run("OverwritesClientIDTruncatesUserAgentAndValidatesMetadata", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		victimEndpoint := "https://fcm.googleapis.com/fcm/send/victim-sub"
		victimHash := sha256.Sum256([]byte(victimEndpoint))
		victimPrevID := hex.EncodeToString(victimHash[:])

		attackerEndpoint := "https://fcm.googleapis.com/fcm/send/attacker-sub"
		attackerHash := sha256.Sum256([]byte(attackerEndpoint))
		expectedServerID := hex.EncodeToString(attackerHash[:])

		// 510 ASCII bytes + 3-byte '€' split across 512-byte boundary -> truncated cleanly to 510 valid UTF-8 bytes
		oversizedUA := strings.Repeat("a", 510) + "€" + strings.Repeat("b", 100)

		var storedSub types.PushSubscription
		mockS.On("AddUserPushSubscription", mock.Anything, "fake", mock.MatchedBy(func(sub types.PushSubscription) bool {
			storedSub = sub
			return true
		})).Return(nil).Once()

		validKeys := generateTestPushSubscriptionKeys(t)
		subReq := subscribeRequest{
			Subscription: types.PushSubscription{
				ID:        victimPrevID,
				Endpoint:  attackerEndpoint,
				Keys:      validKeys,
				UserAgent: oversizedUA,
				AppType:   types.PushSubscriptionAppTypeBrowser,
			},
		}
		body, err := json.Marshal(subReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/subscribe", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, expectedServerID, storedSub.ID)
		assert.NotEqual(t, victimPrevID, storedSub.ID)
		assert.LessOrEqual(t, len(storedSub.UserAgent), maxPushUserAgentBytes)
		assert.Equal(t, 510, len(storedSub.UserAgent))
		assert.True(t, utf8.ValidString(storedSub.UserAgent))

		assertInvalidMeta := func(sub types.PushSubscription) {
			t.Helper()
			raw, mErr := json.Marshal(subscribeRequest{Subscription: sub})
			require.NoError(t, mErr)
			badReq := httptest.NewRequest(http.MethodPost, "/api/notifications/subscribe", bytes.NewReader(raw))
			badRec := httptest.NewRecorder()
			handler.ServeHTTP(badRec, badReq)
			assert.Equal(t, http.StatusBadRequest, badRec.Code)
		}

		assertInvalidMeta(types.PushSubscription{
			Endpoint: attackerEndpoint,
			Keys:     validKeys,
			AppType:  "desktop-electron",
		})
		assertInvalidMeta(types.PushSubscription{
			Endpoint: attackerEndpoint,
			Keys:     types.PushSubscriptionKeys{P256DH: strings.Repeat("a", maxPushP256DHLength+1), Auth: validKeys.Auth},
		})
		assertInvalidMeta(types.PushSubscription{
			Endpoint: attackerEndpoint,
			Keys:     types.PushSubscriptionKeys{P256DH: "bad key with spaces!", Auth: validKeys.Auth},
		})
		assertInvalidMeta(types.PushSubscription{
			Endpoint: attackerEndpoint,
			Keys:     types.PushSubscriptionKeys{P256DH: validKeys.P256DH, Auth: strings.Repeat("a", maxPushAuthLength+1)},
		})
		assertInvalidMeta(types.PushSubscription{
			Endpoint: attackerEndpoint,
			Keys:     types.PushSubscriptionKeys{P256DH: validKeys.P256DH, Auth: "bad\nauth"},
		})

		mockS.AssertExpectations(t)
	})

	t.Run("EnforcesMaxUserPushSubscriptionsAndAllowsResubscribe", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		mockS.On("GetFeatureConfig", mock.Anything, "production").Return(feats.Config{}, time.Time{}, nil).Maybe()

		privB64, _ := generateTestVAPIDKeys(t)
		privKey, pubKey, err := parseVAPIDPrivateKey(privB64)
		require.NoError(t, err)

		now := time.Date(2026, 9, 4, 7, 10, 0, 0, time.UTC)
		srv := &Server{
			storage:              mockS,
			vapidKey:             privKey,
			vapidPublicKey:       pubKey,
			vapidSubject:         "mailto:support@raterudder.com",
			sessionEncryptionKey: "FAKE_SESSION_KEY_0123456789ABCDE",
			generalRateLimit:     rate.Every(time.Minute / 30),
			generalBurst:         30,
			sensitiveRateLimit:   rate.Every(time.Minute / 10),
			sensitiveBurst:       10,
			nowFunc:              func() time.Time { return now },
		}
		handler := srv.setupHandler()

		sessionToken, err := srv.createSessionToken("user-cap", "usercap@example.com", "fake-sec-cap", time.Hour)
		require.NoError(t, err)

		maxedSubs := make([]types.PushSubscription, storage.MaxUserPushSubscriptions)
		for i := range maxedSubs {
			ep := fmt.Sprintf("https://fcm.googleapis.com/fcm/send/existing-%d", i)
			h := sha256.Sum256([]byte(ep))
			maxedSubs[i] = types.PushSubscription{
				ID:       hex.EncodeToString(h[:]),
				Endpoint: ep,
				Keys:     types.PushSubscriptionKeys{P256DH: "fake-p256dh", Auth: "fake-auth"},
			}
		}

		mockS.On("GetUser", mock.Anything, "user-cap").Return(types.User{
			ID:            "user-cap",
			Email:         "usercap@example.com",
			SessionSecret: "fake-sec-cap",
			Subscriptions: maxedSubs,
		}, nil).Twice()

		// 1. Distinct endpoint past cap -> HTTP 400 without hitting AddUserPushSubscription
		newSubBody, err := json.Marshal(subscribeRequest{
			Subscription: types.PushSubscription{
				Endpoint: "https://fcm.googleapis.com/fcm/send/distinct-overflow",
				Keys:     generateTestPushSubscriptionKeys(t),
			},
		})
		require.NoError(t, err)
		reqOverflow := httptest.NewRequest(http.MethodPost, "/api/notifications/subscribe", bytes.NewReader(newSubBody))
		reqOverflow.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		recOverflow := httptest.NewRecorder()
		handler.ServeHTTP(recOverflow, reqOverflow)
		assert.Equal(t, http.StatusBadRequest, recOverflow.Code)
		assert.Contains(t, recOverflow.Body.String(), "maximum number of push subscriptions reached")

		// 2. Re-subscribing an existing endpoint at cap -> HTTP 200
		mockS.On("AddUserPushSubscription", mock.Anything, "user-cap", mock.MatchedBy(func(sub types.PushSubscription) bool {
			return sub.Endpoint == maxedSubs[0].Endpoint
		})).Return(nil).Once()

		resubBody, err := json.Marshal(subscribeRequest{
			Subscription: types.PushSubscription{
				Endpoint: maxedSubs[0].Endpoint,
				Keys:     generateTestPushSubscriptionKeys(t),
			},
		})
		require.NoError(t, err)
		reqResub := httptest.NewRequest(http.MethodPost, "/api/notifications/subscribe", bytes.NewReader(resubBody))
		reqResub.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		recResub := httptest.NewRecorder()
		handler.ServeHTTP(recResub, reqResub)
		assert.Equal(t, http.StatusOK, recResub.Code)

		// 3. Concurrent race returning storage.ErrMaxPushSubscriptionsExceeded -> HTTP 400
		mockS.On("GetUser", mock.Anything, "user-cap").Return(types.User{
			ID:            "user-cap",
			Email:         "usercap@example.com",
			SessionSecret: "fake-sec-cap",
			Subscriptions: maxedSubs[:storage.MaxUserPushSubscriptions-1],
		}, nil).Once()
		mockS.On("AddUserPushSubscription", mock.Anything, "user-cap", mock.Anything).Return(storage.ErrMaxPushSubscriptionsExceeded).Once()

		reqRace := httptest.NewRequest(http.MethodPost, "/api/notifications/subscribe", bytes.NewReader(newSubBody))
		reqRace.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		recRace := httptest.NewRecorder()
		handler.ServeHTTP(recRace, reqRace)
		assert.Equal(t, http.StatusBadRequest, recRace.Code)
		assert.Contains(t, recRace.Body.String(), "maximum number of push subscriptions reached")

		mockS.AssertExpectations(t)
	})

	t.Run("SeedsMissingMediumSensitivityDefaultsBeforeWelcomePushAndPreservesExisting", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		mockS.On("GetFeatureConfig", mock.Anything, "production").Return(feats.Config{}, time.Time{}, nil).Maybe()

		privB64, _ := generateTestVAPIDKeys(t)
		privKey, pubKey, err := parseVAPIDPrivateKey(privB64)
		require.NoError(t, err)

		now := time.Date(2026, 9, 4, 14, 10, 0, 0, time.UTC)
		srv := &Server{
			storage:              mockS,
			controller:           controller.NewController(),
			vapidKey:             privKey,
			vapidPublicKey:       pubKey,
			vapidSubject:         "mailto:support@raterudder.com",
			sessionEncryptionKey: "FAKE_SESSION_KEY_0123456789ABCDE",
			generalRateLimit:     rate.Every(time.Minute / 30),
			generalBurst:         30,
			sensitiveRateLimit:   rate.Every(time.Minute / 10),
			sensitiveBurst:       10,
			nowFunc:              func() time.Time { return now },
		}

		userID := "user-seed-1"
		sessionToken, err := srv.createSessionToken(userID, "seeduser@example.com", "MOCK_SEED_SECRET", time.Hour)
		require.NoError(t, err)

		clientPriv, err := ecdh.P256().GenerateKey(rand.Reader)
		require.NoError(t, err)
		clientPubB64 := base64.RawURLEncoding.EncodeToString(clientPriv.PublicKey().Bytes())
		clientAuthB64 := base64.RawURLEncoding.EncodeToString([]byte("1234567812345678"))
		endpoint := "https://fcm.googleapis.com/fcm/send/seed-device-1"

		customExisting := types.UserNotificationSettings{
			MorningSummaryEnabled: true,
			MorningSummaryHour:    6,
			MorningSummaryFlavor:  "executive",
			EveningSummaryHour:    21,
			EveningSummaryFlavor:  "pilot",
			AllAlertSensitivity:   "low",
			GridOutageAlert:       false,
			PriceSpikeAlert:       "low",
		}
		configuredStore := attachAtomicSettingsStore(mockS, "site-configured", types.Settings{
			Notifications: map[string]types.UserNotificationSettings{
				userID: customExisting,
			},
		}, types.CurrentSettingsVersion, now)
		unconfiguredStore := attachAtomicSettingsStore(mockS, "site-unconfigured", types.Settings{}, types.CurrentSettingsVersion, now)

		mockS.On("GetUser", mock.Anything, userID).Return(types.User{
			ID:            userID,
			Email:         "seeduser@example.com",
			SessionSecret: "MOCK_SEED_SECRET",
			Sites: []types.UserSite{
				{ID: "site-configured", Name: "Primary Home"},
				{ID: "site-unconfigured", Name: "Lake Cabin"},
				{ID: "site-unauthorized", Name: "Viewer Site"},
			},
		}, nil).Once()

		mockS.On("GetSite", mock.Anything, "site-configured").Return(types.Site{
			ID:          "site-configured",
			Permissions: []types.SitePermissions{{UserID: userID}},
		}, nil).Once()
		mockS.On("GetSite", mock.Anything, "site-unconfigured").Return(types.Site{
			ID:          "site-unconfigured",
			Permissions: []types.SitePermissions{{UserID: userID}},
		}, nil).Once()
		mockS.On("GetSite", mock.Anything, "site-unauthorized").Return(types.Site{
			ID:          "site-unauthorized",
			Permissions: []types.SitePermissions{{UserID: "other-owner"}},
		}, nil).Once()

		var storedSub types.PushSubscription
		mockS.On("AddUserPushSubscription", mock.Anything, userID, mock.MatchedBy(func(sub types.PushSubscription) bool {
			storedSub = sub
			return sub.Endpoint == endpoint
		})).Return(nil).Once()

		var seededBeforeWelcomePush bool
		var pushPayloads []pushPayload
		srv.pushHTTPClient = newMockPushHTTPClient(func(r *http.Request) (*http.Response, error) {
			snap, _, _, _ := unconfiguredStore.snapshot()
			if seeded, ok := snap.Notifications[userID]; ok && seeded.AllAlertSensitivity == "medium" {
				seededBeforeWelcomePush = true
			}
			rawBody, readErr := io.ReadAll(r.Body)
			require.NoError(t, readErr)
			decrypted := decryptTestWebPushPayload(t, rawBody, clientPriv, clientAuthB64)
			var p pushPayload
			require.NoError(t, json.Unmarshal(decrypted, &p))
			pushPayloads = append(pushPayloads, p)
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       http.NoBody,
				Header:     make(http.Header),
				Request:    r,
			}, nil
		})

		handler := srv.setupHandler()
		subBody, err := json.Marshal(subscribeRequest{
			Subscription: types.PushSubscription{
				Endpoint: endpoint,
				Keys:     types.PushSubscriptionKeys{P256DH: clientPubB64, Auth: clientAuthB64},
				AppType:  types.PushSubscriptionAppTypeStandalone,
			},
			SendTest: true,
		})
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/subscribe", bytes.NewReader(subBody))
		req.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		assert.True(t, seededBeforeWelcomePush, "missing site defaults must be seeded before welcome push is sent")
		mockS.AssertNotCalled(t, "UpdateSettings", mock.Anything, "site-unauthorized", mock.Anything)

		// Configured site kept its custom preferences untouched
		confSnap, _, _, _ := configuredStore.snapshot()
		assert.Equal(t, customExisting, confSnap.Notifications[userID])

		// Unconfigured site received Medium Sensitivity defaults
		unconfSnap, _, _, _ := unconfiguredStore.snapshot()
		expectedDefaults := defaultUserNotificationSettings()
		assert.Equal(t, expectedDefaults, unconfSnap.Notifications[userID])

		// Immediately running VPP dispatch notifications on site-unconfigured sends an alert without a second manual Save click
		subscribedUser := types.User{
			ID:    userID,
			Email: "seeduser@example.com",
			Sites: []types.UserSite{
				{ID: "site-configured", Name: "Primary Home"},
				{ID: "site-unconfigured", Name: "Lake Cabin"},
			},
			Subscriptions: []types.PushSubscription{storedSub},
		}
		mockS.On("GetNotificationLogs", mock.Anything, "site-unconfigured", mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, "site-unconfigured", mock.MatchedBy(func(logs []types.NotificationLog) bool {
			return len(logs) == 1 && logs[0].Type == types.NotificationTypeVPPDispatch
		})).Return(nil).Once()

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), "site-unconfigured", now)
		srv.handleVPPDispatchNotifications(
			context.Background(),
			"site-unconfigured",
			unconfSnap.Notifications,
			types.SystemStatus{
				Timestamp:          now,
				BatterySOC:         82,
				BatteryCapacityKWH: 13.5,
				BatteryKW:          4.8,
				VPPActive:          true,
			},
			types.UtilityVPPInfo{},
			now,
			getNotifState,
			mockUserGetter(subscribedUser),
		)

		require.Len(t, pushPayloads, 2)
		assert.Equal(t, "RateRudder Notifications Enabled", pushPayloads[0].Title)
		assert.Contains(t, pushPayloads[1].Title, "[Lake Cabin] ")
		assert.Equal(t, "/dashboard?siteID=site-unconfigured", pushPayloads[1].Data["url"])
		mockS.AssertExpectations(t)
	})

	t.Run("RejectsInvalidRFC8291KeysBeforePersistence", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		validKeys := generateTestPushSubscriptionKeys(t)
		offCurve := make([]byte, 65)
		offCurve[0] = 0x04
		offCurve[32] = 0x01
		offCurve[64] = 0x01
		compressed := make([]byte, 65)
		compressed[0] = 0x02

		invalidKeyCases := []types.PushSubscriptionKeys{
			{P256DH: base64.RawURLEncoding.EncodeToString([]byte("short-pub-key")), Auth: validKeys.Auth},
			{P256DH: base64.RawURLEncoding.EncodeToString(offCurve), Auth: validKeys.Auth},
			{P256DH: base64.RawURLEncoding.EncodeToString(compressed), Auth: validKeys.Auth},
			{P256DH: validKeys.P256DH, Auth: base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x01}, 15))},
			{P256DH: validKeys.P256DH, Auth: base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x01}, 17))},
		}

		for _, kc := range invalidKeyCases {
			body, err := json.Marshal(subscribeRequest{
				Subscription: types.PushSubscription{
					Endpoint: "https://fcm.googleapis.com/fcm/send/rfc8291-check",
					Keys:     kc,
				},
			})
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, "/api/notifications/subscribe", bytes.NewReader(body))
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			assert.Equal(t, http.StatusBadRequest, rec.Code)
		}

		mockS.AssertNotCalled(t, "AddUserPushSubscription", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("SendTestChecksStatusCodesAndPrunesDeadEndpoints", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv, _, _, _ := createTestEndpointsServer(t, mockS)
		user := createTestPushUser(t, "user-test-push", "https://fcm.googleapis.com/fcm/send/dead-test-sub")

		// 1. HTTP 410 on sendTest prunes dead subscription and logs at DEBUG without WARN or ERROR
		srv.pushHTTPClient = newMockPushHTTPClient(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusGone,
				Body:       http.NoBody,
				Header:     make(http.Header),
				Request:    r,
			}, nil
		})
		mockS.On("AddUserPushSubscription", mock.Anything, "user-test-push", mock.Anything).Return(nil).Twice()
		mockS.On("RemoveUserPushSubscription", mock.Anything, "user-test-push", user.Subscriptions[0].Endpoint).Return(nil).Once()

		subBody, err := json.Marshal(subscribeRequest{
			Subscription: user.Subscriptions[0],
			SendTest:     true,
		})
		require.NoError(t, err)

		ctx1, logBuf1 := captureDebugJSONLogs(context.Background())
		ctx1 = context.WithValue(ctx1, userContextKey, types.User{ID: "user-test-push"})
		req1 := httptest.NewRequest(http.MethodPost, "/api/notifications/subscribe", bytes.NewReader(subBody)).WithContext(ctx1)
		rec1 := httptest.NewRecorder()
		srv.handleSubscribe(rec1, req1)
		assert.Equal(t, http.StatusOK, rec1.Code)
		assert.Contains(t, logBuf1.String(), `"level":"DEBUG"`)
		assert.Contains(t, logBuf1.String(), "pruning dead push subscription")
		assert.NotContains(t, logBuf1.String(), `"level":"WARN"`)
		assert.NotContains(t, logBuf1.String(), `"level":"ERROR"`)
		assert.NotContains(t, logBuf1.String(), "sent test welcome push notification")

		// 2. HTTP 500 on sendTest logs WARN instead of falsely logging INFO success
		srv.pushHTTPClient = newMockPushHTTPClient(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusInternalServerError,
				Body:       http.NoBody,
				Header:     make(http.Header),
				Request:    r,
			}, nil
		})
		ctx2, logBuf2 := captureDebugJSONLogs(context.Background())
		ctx2 = context.WithValue(ctx2, userContextKey, types.User{ID: "user-test-push"})
		req2 := httptest.NewRequest(http.MethodPost, "/api/notifications/subscribe", bytes.NewReader(subBody)).WithContext(ctx2)
		rec2 := httptest.NewRecorder()
		srv.handleSubscribe(rec2, req2)
		assert.Equal(t, http.StatusOK, rec2.Code)
		assert.Contains(t, logBuf2.String(), `"level":"WARN"`)
		assert.Contains(t, logBuf2.String(), "failed to send test welcome push notification")
		assert.NotContains(t, logBuf2.String(), "sent test welcome push notification")

		mockS.AssertExpectations(t)
	})
}

func TestHandleUnsubscribe(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		mockS.On("RemoveUserPushSubscription", mock.Anything, "fake", "https://fcm.googleapis.com/fcm/send/test-sub-id").Return(nil).Once()

		unsubReq := unsubscribeRequest{
			Endpoint: "https://fcm.googleapis.com/fcm/send/test-sub-id",
		}
		body, err := json.Marshal(unsubReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/unsubscribe", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
	})

	t.Run("InvalidBody", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/unsubscribe", bytes.NewReader([]byte("not json")))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("MissingEndpoint", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		unsubReq := unsubscribeRequest{
			Endpoint: "",
		}
		body, err := json.Marshal(unsubReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/unsubscribe", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("StorageError", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		mockS.On("RemoveUserPushSubscription", mock.Anything, "fake", "https://fcm.googleapis.com/fcm/send/test-sub-id").Return(errors.New("db error")).Once()

		unsubReq := unsubscribeRequest{
			Endpoint: "https://fcm.googleapis.com/fcm/send/test-sub-id",
		}
		body, err := json.Marshal(unsubReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/unsubscribe", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusInternalServerError, rec.Code)
	})
}

func TestHandleReplaceSubscription(t *testing.T) {
	t.Run("ReplacementSuccess", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		prevEndpoint := "https://updates.push.services.mozilla.com/wpush/v2/old-endpoint"
		prevAuth := "test-prev-auth"
		newKeys := generateTestPushSubscriptionKeys(t)

		mockS.On("ReplaceUserPushSubscription", mock.Anything, prevEndpoint, prevAuth, mock.MatchedBy(func(sub *types.PushSubscription) bool {
			return sub != nil && sub.Endpoint == "https://updates.push.services.mozilla.com/wpush/v2/new-endpoint" && sub.Keys.Auth == newKeys.Auth
		})).Return(nil).Once()

		reqBody := replaceSubscriptionRequest{
			PrevEndpoint: prevEndpoint,
			PrevAuth:     prevAuth,
			Subscription: &types.PushSubscription{
				Endpoint:  "https://updates.push.services.mozilla.com/wpush/v2/new-endpoint",
				Keys:      newKeys,
				UserAgent: "TestBrowser",
			},
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/replace", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		var resp map[string]bool
		require.NoError(t, json.NewDecoder(rec.Body).Decode(&resp))
		assert.True(t, resp["replaced"])
	})

	t.Run("RevocationSuccess", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		prevEndpoint := "https://updates.push.services.mozilla.com/wpush/v2/old-endpoint"
		prevAuth := "test-prev-auth"

		mockS.On("ReplaceUserPushSubscription", mock.Anything, prevEndpoint, prevAuth, (*types.PushSubscription)(nil)).Return(nil).Once()

		reqBody := replaceSubscriptionRequest{
			PrevEndpoint: prevEndpoint,
			PrevAuth:     prevAuth,
			Subscription: nil,
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/replace", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		var resp map[string]bool
		require.NoError(t, json.NewDecoder(rec.Body).Decode(&resp))
		assert.False(t, resp["replaced"])
	})

	t.Run("NotificationsDisabled", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		mockS.On("GetFeatureConfig", mock.Anything, "production").Return(feats.Config{}, time.Time{}, nil).Maybe()
		disabledSrv := &Server{
			storage:            mockS,
			bypassAuth:         true,
			generalRateLimit:   rate.Every(time.Minute / 30),
			generalBurst:       30,
			sensitiveRateLimit: rate.Every(time.Minute / 10),
			sensitiveBurst:     10,
		}
		disabledHandler := disabledSrv.setupHandler()

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/replace", bytes.NewReader([]byte("{}")))
		rec := httptest.NewRecorder()
		disabledHandler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	})

	t.Run("InvalidBody", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/replace", bytes.NewReader([]byte("not-json")))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("MissingRequiredFields", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		reqBody := replaceSubscriptionRequest{
			PrevEndpoint: "",
			PrevAuth:     "",
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/replace", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("MissingKeysOnReplacement", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		reqBody := replaceSubscriptionRequest{
			PrevEndpoint: "https://updates.push.services.mozilla.com/wpush/v2/old-endpoint",
			PrevAuth:     "test-prev-auth",
			Subscription: &types.PushSubscription{
				Endpoint: "https://updates.push.services.mozilla.com/wpush/v2/new-endpoint",
				// Keys missing
			},
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/replace", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("StorageForbidden", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv, _, _, _ := createTestEndpointsServer(t, mockS)

		prevEndpoint := "https://updates.push.services.mozilla.com/wpush/v2/old-endpoint"
		prevAuth := "invalid-auth"

		mockS.On("ReplaceUserPushSubscription", mock.Anything, prevEndpoint, prevAuth, (*types.PushSubscription)(nil)).Return(storage.ErrPushSubscriptionAuthMismatch).Once()

		reqBody := replaceSubscriptionRequest{
			PrevEndpoint: prevEndpoint,
			PrevAuth:     prevAuth,
			Subscription: nil,
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		ctx, logBuf := captureDebugJSONLogs(context.Background())
		req := httptest.NewRequest(http.MethodPost, "/api/notifications/replace", bytes.NewReader(body)).WithContext(ctx)
		rec := httptest.NewRecorder()
		srv.handleReplaceSubscription(rec, req)

		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.Contains(t, logBuf.String(), `"level":"WARN"`)
		assert.NotContains(t, logBuf.String(), `"level":"ERROR"`)
		mockS.AssertExpectations(t)
	})

	t.Run("StorageNotFoundAndInternalError", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv, _, _, _ := createTestEndpointsServer(t, mockS)

		prevEndpoint := "https://updates.push.services.mozilla.com/wpush/v2/missing-endpoint"
		prevAuth := "fake-prev-auth"

		mockS.On("ReplaceUserPushSubscription", mock.Anything, prevEndpoint, prevAuth, (*types.PushSubscription)(nil)).Return(fmt.Errorf("%w: subscription missing", storage.ErrUserNotFound)).Once()

		body, err := json.Marshal(replaceSubscriptionRequest{
			PrevEndpoint: prevEndpoint,
			PrevAuth:     prevAuth,
			Subscription: nil,
		})
		require.NoError(t, err)

		ctx404, logBuf404 := captureDebugJSONLogs(context.Background())
		req404 := httptest.NewRequest(http.MethodPost, "/api/notifications/replace", bytes.NewReader(body)).WithContext(ctx404)
		rec404 := httptest.NewRecorder()
		srv.handleReplaceSubscription(rec404, req404)

		assert.Equal(t, http.StatusNotFound, rec404.Code)
		assert.Contains(t, logBuf404.String(), `"level":"DEBUG"`)
		assert.NotContains(t, logBuf404.String(), `"level":"WARN"`)
		assert.NotContains(t, logBuf404.String(), `"level":"ERROR"`)

		mockS.On("ReplaceUserPushSubscription", mock.Anything, prevEndpoint, prevAuth, (*types.PushSubscription)(nil)).Return(errors.New("firestore unavailable")).Once()

		ctx500, logBuf500 := captureDebugJSONLogs(context.Background())
		req500 := httptest.NewRequest(http.MethodPost, "/api/notifications/replace", bytes.NewReader(body)).WithContext(ctx500)
		rec500 := httptest.NewRecorder()
		srv.handleReplaceSubscription(rec500, req500)

		assert.Equal(t, http.StatusInternalServerError, rec500.Code)
		assert.Contains(t, logBuf500.String(), `"level":"ERROR"`)
		mockS.AssertExpectations(t)
	})

	t.Run("RejectsInvalidReplacementEndpoints", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		assertReplaceRejected := func(newEndpoint string) {
			t.Helper()
			reqBody := replaceSubscriptionRequest{
				PrevEndpoint: "https://updates.push.services.mozilla.com/wpush/v2/old-endpoint",
				PrevAuth:     "test-prev-auth",
				Subscription: &types.PushSubscription{
					Endpoint: newEndpoint,
					Keys: types.PushSubscriptionKeys{
						P256DH: "test-new-p256dh",
						Auth:   "test-new-auth",
					},
				},
			}
			body, err := json.Marshal(reqBody)
			require.NoError(t, err)

			req := httptest.NewRequest(http.MethodPost, "/api/notifications/replace", bytes.NewReader(body))
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			assert.Equal(t, http.StatusBadRequest, rec.Code)
		}

		assertReplaceRejected("http://updates.push.services.mozilla.com/wpush/v2/new-endpoint")
		assertReplaceRejected("https://127.0.0.1/wpush/v2/new-endpoint")
		assertReplaceRejected("https://192.168.1.10/wpush/v2/new-endpoint")
		assertReplaceRejected("https://169.254.169.254/latest/meta-data")
		assertReplaceRejected("https://[::1]/wpush/v2/new-endpoint")
		assertReplaceRejected("https://localhost/wpush/v2/new-endpoint")
		assertReplaceRejected("https://sub.localhost/wpush/v2/new-endpoint")
		assertReplaceRejected("https://metadata.google.internal/computeMetadata/v1")
		assertReplaceRejected("https://updates.push.services.mozilla.com:8443/wpush/v2/new-endpoint")
		assertReplaceRejected("https://updates.push.services.mozilla.com/")
		assertReplaceRejected("https://user@updates.push.services.mozilla.com/wpush/v2/new-endpoint")
		assertReplaceRejected("https://updates.push.services.mozilla.com/wpush/v2/new-endpoint#frag")
		mockS.AssertNotCalled(t, "ReplaceUserPushSubscription", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("AllowsRevocationOfLegacyInvalidPrevEndpoint", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		prevEndpoint := "http://127.0.0.1:8080/legacy-push"
		prevAuth := "test-prev-auth"
		mockS.On("ReplaceUserPushSubscription", mock.Anything, prevEndpoint, prevAuth, (*types.PushSubscription)(nil)).Return(nil).Once()

		reqBody := replaceSubscriptionRequest{
			PrevEndpoint: prevEndpoint,
			PrevAuth:     prevAuth,
			Subscription: nil,
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/replace", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		mockS.AssertExpectations(t)
	})

	t.Run("OverwritesClientIDTruncatesUserAgentAndValidatesMetadata", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		prevEndpoint := "https://updates.push.services.mozilla.com/wpush/v2/old-endpoint"
		prevAuth := "fake-prev-auth"
		newEndpoint := "https://updates.push.services.mozilla.com/wpush/v2/new-endpoint"
		newHash := sha256.Sum256([]byte(newEndpoint))
		expectedNewID := hex.EncodeToString(newHash[:])

		var captured *types.PushSubscription
		mockS.On("ReplaceUserPushSubscription", mock.Anything, prevEndpoint, prevAuth, mock.MatchedBy(func(sub *types.PushSubscription) bool {
			captured = sub
			return sub != nil
		})).Return(nil).Once()

		validKeys := generateTestPushSubscriptionKeys(t)
		reqBody := replaceSubscriptionRequest{
			PrevEndpoint: prevEndpoint,
			PrevAuth:     prevAuth,
			Subscription: &types.PushSubscription{
				ID:        "client-supplied-shadow-id",
				Endpoint:  newEndpoint,
				Keys:      validKeys,
				UserAgent: strings.Repeat("u", 700),
				AppType:   types.PushSubscriptionAppTypeWebAPK,
			},
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/replace", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		if assert.NotNil(t, captured) {
			assert.Equal(t, expectedNewID, captured.ID)
			assert.Len(t, captured.UserAgent, maxPushUserAgentBytes)
			assert.Equal(t, types.PushSubscriptionAppTypeWebAPK, captured.AppType)
		}

		assertReplaceBadMeta := func(sub *types.PushSubscription) {
			t.Helper()
			raw, mErr := json.Marshal(replaceSubscriptionRequest{
				PrevEndpoint: prevEndpoint,
				PrevAuth:     prevAuth,
				Subscription: sub,
			})
			require.NoError(t, mErr)
			badReq := httptest.NewRequest(http.MethodPost, "/api/notifications/replace", bytes.NewReader(raw))
			badRec := httptest.NewRecorder()
			handler.ServeHTTP(badRec, badReq)
			assert.Equal(t, http.StatusBadRequest, badRec.Code)
		}

		assertReplaceBadMeta(&types.PushSubscription{
			Endpoint: newEndpoint,
			Keys:     validKeys,
			AppType:  "invalid-container",
		})
		assertReplaceBadMeta(&types.PushSubscription{
			Endpoint: newEndpoint,
			Keys:     types.PushSubscriptionKeys{P256DH: strings.Repeat("p", maxPushP256DHLength+1), Auth: validKeys.Auth},
		})
		assertReplaceBadMeta(&types.PushSubscription{
			Endpoint: newEndpoint,
			Keys:     types.PushSubscriptionKeys{P256DH: validKeys.P256DH, Auth: "invalid auth!"},
		})
		offCurve := make([]byte, 65)
		offCurve[0] = 0x04
		offCurve[32] = 0x01
		offCurve[64] = 0x01
		assertReplaceBadMeta(&types.PushSubscription{
			Endpoint: newEndpoint,
			Keys:     types.PushSubscriptionKeys{P256DH: base64.RawURLEncoding.EncodeToString(offCurve), Auth: validKeys.Auth},
		})
		assertReplaceBadMeta(&types.PushSubscription{
			Endpoint: newEndpoint,
			Keys:     types.PushSubscriptionKeys{P256DH: validKeys.P256DH, Auth: base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x07}, 15))},
		})

		mockS.AssertExpectations(t)
	})

	t.Run("ShadowedSubscriptionIDsReturnsHTTP200", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		victimPrevEndpoint := "https://fcm.googleapis.com/fcm/send/victim-prev"
		victimPrevAuth := "fake-victim-prev-auth"
		victimHash := sha256.Sum256([]byte(victimPrevEndpoint))
		victimPrevID := hex.EncodeToString(victimHash[:])

		attackerEndpoint := "https://fcm.googleapis.com/fcm/send/attacker-ep"
		attackerHash := sha256.Sum256([]byte(attackerEndpoint))
		expectedAttackerID := hex.EncodeToString(attackerHash[:])

		// 1. Attacker attempts to poison subscriptionIDs by passing victimPrevID as client "id"
		mockS.On("AddUserPushSubscription", mock.Anything, "fake", mock.MatchedBy(func(sub types.PushSubscription) bool {
			return sub.ID == expectedAttackerID && sub.ID != victimPrevID
		})).Return(nil).Once()

		subBody, err := json.Marshal(subscribeRequest{
			Subscription: types.PushSubscription{
				ID:       victimPrevID,
				Endpoint: attackerEndpoint,
				Keys:     generateTestPushSubscriptionKeys(t),
			},
		})
		require.NoError(t, err)
		subReq := httptest.NewRequest(http.MethodPost, "/api/notifications/subscribe", bytes.NewReader(subBody))
		subRec := httptest.NewRecorder()
		handler.ServeHTTP(subRec, subReq)
		require.Equal(t, http.StatusOK, subRec.Code)

		// 2. Victim rotates subscription via POST /api/notifications/replace -> HTTP 200 (not 403)
		rotatedEndpoint := "https://fcm.googleapis.com/fcm/send/victim-rotated"
		rotatedHash := sha256.Sum256([]byte(rotatedEndpoint))
		expectedRotatedID := hex.EncodeToString(rotatedHash[:])

		mockS.On("ReplaceUserPushSubscription", mock.Anything, victimPrevEndpoint, victimPrevAuth, mock.MatchedBy(func(sub *types.PushSubscription) bool {
			return sub != nil && sub.Endpoint == rotatedEndpoint && sub.ID == expectedRotatedID
		})).Return(nil).Once()

		repBody, err := json.Marshal(replaceSubscriptionRequest{
			PrevEndpoint: victimPrevEndpoint,
			PrevAuth:     victimPrevAuth,
			Subscription: &types.PushSubscription{
				ID:       "ignored-client-id",
				Endpoint: rotatedEndpoint,
				Keys:     generateTestPushSubscriptionKeys(t),
			},
		})
		require.NoError(t, err)
		repReq := httptest.NewRequest(http.MethodPost, "/api/notifications/replace", bytes.NewReader(repBody))
		repRec := httptest.NewRecorder()
		handler.ServeHTTP(repRec, repReq)
		assert.Equal(t, http.StatusOK, repRec.Code)

		mockS.AssertExpectations(t)
	})
}

func TestHandleUpdateNotificationSettings(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		siteID := "site-123"
		mockS.On("UpdateSiteNotificationSettings", mock.Anything, siteID, "fake", mock.Anything).Return(nil).Once()

		updateReq := updateNotificationSettingsRequest{
			SiteID: siteID,
			Settings: types.UserNotificationSettings{
				MorningSummaryEnabled: true,
				MorningSummaryHour:    8,
				MorningSummaryFlavor:  "home_planner",
			},
		}
		body, err := json.Marshal(updateReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/settings/notifications", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
	})

	t.Run("InvalidBody", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		req := httptest.NewRequest(http.MethodPost, "/api/settings/notifications", bytes.NewReader([]byte("bad json")))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("MissingSiteID", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		updateReq := updateNotificationSettingsRequest{
			SiteID: "",
			Settings: types.UserNotificationSettings{
				MorningSummaryEnabled: true,
				MorningSummaryHour:    8,
				MorningSummaryFlavor:  "home_planner",
			},
		}
		body, err := json.Marshal(updateReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/settings/notifications", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("InvalidMorningHour", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		siteID := "site-123"
		updateReq := updateNotificationSettingsRequest{
			SiteID: siteID,
			Settings: types.UserNotificationSettings{
				MorningSummaryEnabled: true,
				MorningSummaryHour:    25, // Invalid hour
				MorningSummaryFlavor:  "home_planner",
			},
		}
		body, err := json.Marshal(updateReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/settings/notifications", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("MissingMorningFlavorWhenEnabled", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		siteID := "site-123"
		updateReq := updateNotificationSettingsRequest{
			SiteID: siteID,
			Settings: types.UserNotificationSettings{
				MorningSummaryEnabled: true,
				MorningSummaryHour:    8,
				MorningSummaryFlavor:  "", // Missing flavor
			},
		}
		body, err := json.Marshal(updateReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/settings/notifications", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("InvalidEveningHour", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		siteID := "site-123"
		updateReq := updateNotificationSettingsRequest{
			SiteID: siteID,
			Settings: types.UserNotificationSettings{
				MorningSummaryEnabled: true,
				MorningSummaryHour:    8,
				MorningSummaryFlavor:  "home_planner",
				EveningSummaryEnabled: true,
				EveningSummaryHour:    24, // Invalid evening hour
				EveningSummaryFlavor:  "home_planner",
			},
		}
		body, err := json.Marshal(updateReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/settings/notifications", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("MissingEveningFlavorWhenEnabled", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		siteID := "site-123"
		updateReq := updateNotificationSettingsRequest{
			SiteID: siteID,
			Settings: types.UserNotificationSettings{
				MorningSummaryEnabled: true,
				MorningSummaryHour:    8,
				MorningSummaryFlavor:  "home_planner",
				EveningSummaryEnabled: true,
				EveningSummaryHour:    20,
				EveningSummaryFlavor:  "", // Missing evening flavor when enabled
			},
		}
		body, err := json.Marshal(updateReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/settings/notifications", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("DisabledWithEmptyFlavors", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		siteID := "site-123"
		mockS.On("UpdateSiteNotificationSettings", mock.Anything, siteID, "fake", mock.MatchedBy(func(s types.UserNotificationSettings) bool {
			return s.MorningSummaryFlavor == defaultSummaryFlavor && s.EveningSummaryFlavor == defaultSummaryFlavor
		})).Return(nil).Once()

		updateReq := updateNotificationSettingsRequest{
			SiteID: siteID,
			Settings: types.UserNotificationSettings{
				MorningSummaryEnabled: false,
				MorningSummaryHour:    0,
				MorningSummaryFlavor:  "",
				EveningSummaryEnabled: false,
				EveningSummaryHour:    0,
				EveningSummaryFlavor:  "",
			},
		}
		body, err := json.Marshal(updateReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/settings/notifications", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
	})

	t.Run("InvalidPriceSpikeSensitivity", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		siteID := "site-123"
		updateReq := updateNotificationSettingsRequest{
			SiteID: siteID,
			Settings: types.UserNotificationSettings{
				MorningSummaryEnabled: true,
				MorningSummaryHour:    8,
				MorningSummaryFlavor:  "home_planner",
				PriceSpikeAlert:       "ultra_extreme", // Invalid sensitivity
			},
		}
		body, err := json.Marshal(updateReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/settings/notifications", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("InvalidSolarSensitivity", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		siteID := "site-123"
		updateReq := updateNotificationSettingsRequest{
			SiteID: siteID,
			Settings: types.UserNotificationSettings{
				MorningSummaryEnabled:     true,
				MorningSummaryHour:        8,
				MorningSummaryFlavor:      "home_planner",
				SolarUnderproductionAlert: "invalid_level", // Invalid sensitivity
			},
		}
		body, err := json.Marshal(updateReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/settings/notifications", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("WithAllAnomalyAlerts", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		siteID := "site-123"
		mockS.On("UpdateSiteNotificationSettings", mock.Anything, siteID, "fake", mock.Anything).Return(nil).Once()

		updateReq := updateNotificationSettingsRequest{
			SiteID: siteID,
			Settings: types.UserNotificationSettings{
				MorningSummaryEnabled:     true,
				MorningSummaryHour:        7,
				MorningSummaryFlavor:      "executive",
				EveningSummaryEnabled:     true,
				EveningSummaryHour:        20,
				EveningSummaryFlavor:      "pilot",
				GridOutageAlert:           true,
				PriceSpikeAlert:           "high",
				SolarUnderproductionAlert: "low",
				VPPDispatchAlert:          true,
			},
		}
		body, err := json.Marshal(updateReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/settings/notifications", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
	})

	t.Run("NormalizesDisabledPerAlertSensitivity", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		siteID := "site-123"
		var saved types.UserNotificationSettings
		mockS.On("UpdateSiteNotificationSettings", mock.Anything, siteID, "fake", mock.AnythingOfType("types.UserNotificationSettings")).
			Run(func(args mock.Arguments) {
				saved = args.Get(3).(types.UserNotificationSettings)
			}).
			Return(nil).Once()

		updateReq := updateNotificationSettingsRequest{
			SiteID: siteID,
			Settings: types.UserNotificationSettings{
				AllAlertSensitivity:       "",
				PriceSpikeAlert:           "disabled",
				SolarUnderproductionAlert: "disabled",
				HighHomeLoadAlert:         "disabled",
			},
		}
		body, err := json.Marshal(updateReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/settings/notifications", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "", saved.PriceSpikeAlert)
		assert.Equal(t, "", saved.SolarUnderproductionAlert)
		assert.Equal(t, "", saved.HighHomeLoadAlert)
		mockS.AssertExpectations(t)
	})

	t.Run("StorageError", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		siteID := "site-123"
		mockS.On("UpdateSiteNotificationSettings", mock.Anything, siteID, "fake", mock.Anything).Return(errors.New("db error")).Once()

		updateReq := updateNotificationSettingsRequest{
			SiteID: siteID,
			Settings: types.UserNotificationSettings{
				MorningSummaryEnabled: true,
				MorningSummaryHour:    8,
				MorningSummaryFlavor:  "home_planner",
			},
		}
		body, err := json.Marshal(updateReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/settings/notifications", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusInternalServerError, rec.Code)
	})

	t.Run("SiteNotFoundReturns404WithoutErrorLog", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv, _, _, _ := createTestEndpointsServer(t, mockS)

		siteID := "fake-missing-site-123"
		mockS.On("UpdateSiteNotificationSettings", mock.Anything, siteID, "user-1", mock.Anything).Return(fmt.Errorf("%w: %s", storage.ErrSiteNotFound, siteID)).Once()

		updateReq := updateNotificationSettingsRequest{
			SiteID: siteID,
			Settings: types.UserNotificationSettings{
				MorningSummaryEnabled: true,
				MorningSummaryHour:    8,
				MorningSummaryFlavor:  "home_planner",
			},
		}
		body, err := json.Marshal(updateReq)
		require.NoError(t, err)

		ctx, logBuf := captureDebugJSONLogs(context.Background())
		ctx = context.WithValue(ctx, userContextKey, types.User{ID: "user-1"})
		ctx = context.WithValue(ctx, siteIDContextKey, siteID)
		req := httptest.NewRequest(http.MethodPost, "/api/settings/notifications", bytes.NewReader(body)).WithContext(ctx)
		rec := httptest.NewRecorder()
		srv.handleUpdateNotificationSettings(rec, req)

		assert.Equal(t, http.StatusNotFound, rec.Code)
		assert.Contains(t, logBuf.String(), `"siteID":"fake-missing-site-123"`)
		assert.NotContains(t, logBuf.String(), `"level":"ERROR"`)
		mockS.AssertExpectations(t)
	})

	t.Run("ValidQuietPeriods", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		siteID := "site-123"
		mockS.On("UpdateSiteNotificationSettings", mock.Anything, siteID, "fake", mock.MatchedBy(func(s types.UserNotificationSettings) bool {
			return len(s.QuietPeriods) == 1 && s.QuietPeriods[0].Hours[0].HourStart == 22 && s.QuietPeriods[0].Hours[0].HourEnd == 7
		})).Return(nil).Once()

		updateReq := updateNotificationSettingsRequest{
			SiteID: siteID,
			Settings: types.UserNotificationSettings{
				QuietPeriods: []types.TimePeriod{
					{
						Hours: []types.UtilityHourPeriod{{HourStart: 22, HourEnd: 7}},
					},
				},
			},
		}
		body, err := json.Marshal(updateReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/settings/notifications", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		mockS.AssertExpectations(t)
	})

	t.Run("InvalidQuietPeriodsEqualHours", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		siteID := "site-123"
		updateReq := updateNotificationSettingsRequest{
			SiteID: siteID,
			Settings: types.UserNotificationSettings{
				QuietPeriods: []types.TimePeriod{
					{
						Hours: []types.UtilityHourPeriod{{HourStart: 8, HourEnd: 8}},
					},
				},
			},
		}
		body, err := json.Marshal(updateReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/settings/notifications", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "quiet period start and end hours must be between 0 and 23, and start cannot equal end")
	})

	t.Run("InvalidQuietPeriodsOutOfRangeHours", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		siteID := "site-123"
		updateReq := updateNotificationSettingsRequest{
			SiteID: siteID,
			Settings: types.UserNotificationSettings{
				QuietPeriods: []types.TimePeriod{
					{
						Hours: []types.UtilityHourPeriod{{HourStart: 25, HourEnd: 7}},
					},
				},
			},
		}
		body, err := json.Marshal(updateReq)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/settings/notifications", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "quiet period start and end hours must be between 0 and 23, and start cannot equal end")
	})

	t.Run("RejectsMultiSiteAdminWithoutDirectSitePermission", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv, _, _, _ := createTestEndpointsServer(t, mockS)
		srv.bypassAuth = false
		srv.sessionEncryptionKey = "fedcba9876543210fedcba9876543210"
		srv.adminEmails = []string{"admin@example.com"}
		handler := srv.setupHandler()

		adminSessionToken, err := srv.createSessionToken("admin-user", "admin@example.com", "MOCK_ADMIN_SECRET", time.Hour)
		require.NoError(t, err)

		mockS.On("GetUser", mock.Anything, "admin-user").Return(types.User{
			ID:            "admin-user",
			Email:         "admin@example.com",
			SessionSecret: "MOCK_ADMIN_SECRET",
			Sites:         []types.UserSite{{ID: "fake-admin-site", Name: "Admin Site"}},
		}, nil).Once()
		mockS.On("GetSite", mock.Anything, "fake-victim-site").Return(types.Site{
			ID:          "fake-victim-site",
			Permissions: []types.SitePermissions{{UserID: "victim-user"}},
		}, nil).Once()

		notifBody := []byte(`{"siteID":"fake-victim-site","settings":{"gridOutageAlert":true,"morningSummaryEnabled":true,"morningSummaryHour":8,"morningSummaryFlavor":"home_planner"}}`)
		req := httptest.NewRequest(http.MethodPost, "/api/settings/notifications", bytes.NewReader(notifBody))
		req.AddCookie(&http.Cookie{Name: "session_token", Value: adminSessionToken})
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.Contains(t, rec.Body.String(), "site access denied")
		mockS.AssertNotCalled(t, "UpdateSiteNotificationSettings", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("AllowsMultiSiteAdminWithDirectSitePermission", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv, _, _, _ := createTestEndpointsServer(t, mockS)
		srv.bypassAuth = false
		srv.sessionEncryptionKey = "fedcba9876543210fedcba9876543210"
		srv.adminEmails = []string{"admin@example.com"}
		handler := srv.setupHandler()

		adminSessionToken, err := srv.createSessionToken("admin-user", "admin@example.com", "MOCK_ADMIN_SECRET", time.Hour)
		require.NoError(t, err)

		mockS.On("GetUser", mock.Anything, "admin-user").Return(types.User{
			ID:            "admin-user",
			Email:         "admin@example.com",
			SessionSecret: "MOCK_ADMIN_SECRET",
			Sites:         []types.UserSite{{ID: "fake-admin-site", Name: "Admin Site"}},
		}, nil).Once()
		mockS.On("GetSite", mock.Anything, "fake-admin-site").Return(types.Site{
			ID:          "fake-admin-site",
			Permissions: []types.SitePermissions{{UserID: "admin-user"}},
		}, nil).Once()
		mockS.On("UpdateSiteNotificationSettings", mock.Anything, "fake-admin-site", "admin-user", mock.Anything).Return(nil).Once()

		notifBody := []byte(`{"siteID":"fake-admin-site","settings":{"gridOutageAlert":true,"morningSummaryEnabled":true,"morningSummaryHour":8,"morningSummaryFlavor":"home_planner"}}`)
		req := httptest.NewRequest(http.MethodPost, "/api/settings/notifications", bytes.NewReader(notifBody))
		req.AddCookie(&http.Cookie{Name: "session_token", Value: adminSessionToken})
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		mockS.AssertExpectations(t)
	})

	t.Run("MissingSiteIDBeforeDirectSitePermission", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv, _, _, _ := createTestEndpointsServer(t, mockS)
		srv.bypassAuth = false
		srv.sessionEncryptionKey = "fedcba9876543210fedcba9876543210"
		srv.adminEmails = []string{"admin@example.com"}
		handler := srv.setupHandler()

		adminSessionToken, err := srv.createSessionToken("admin-user", "admin@example.com", "MOCK_ADMIN_SECRET", time.Hour)
		require.NoError(t, err)

		mockS.On("GetUser", mock.Anything, "admin-user").Return(types.User{
			ID:            "admin-user",
			Email:         "admin@example.com",
			SessionSecret: "MOCK_ADMIN_SECRET",
			Sites: []types.UserSite{
				{ID: "admin-site-1", Name: "Admin Site 1"},
				{ID: "admin-site-2", Name: "Admin Site 2"},
			},
		}, nil).Once()

		notifBody := []byte(`{"siteID":"","settings":{"morningSummaryEnabled":true,"morningSummaryHour":8,"morningSummaryFlavor":"home_planner"}}`)
		req := httptest.NewRequest(http.MethodPost, "/api/settings/notifications", bytes.NewReader(notifBody))
		req.AddCookie(&http.Cookie{Name: "session_token", Value: adminSessionToken})
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
		mockS.AssertExpectations(t)

		// Also verify direct handler check order when siteID in context is empty
		reqDirect := httptest.NewRequest(http.MethodPost, "/api/settings/notifications", bytes.NewReader(notifBody))
		ctx := context.WithValue(reqDirect.Context(), userContextKey, types.User{ID: "admin-user"})
		ctx = context.WithValue(ctx, siteIDContextKey, "")
		recDirect := httptest.NewRecorder()
		srv.handleUpdateNotificationSettings(recDirect, reqDirect.WithContext(ctx))
		assert.Equal(t, http.StatusBadRequest, recDirect.Code)
		assert.Contains(t, recDirect.Body.String(), "siteID is required")
	})
}

func TestHandleGetNotificationSubscriptions(t *testing.T) {
	t.Run("SuccessWithSubscriptions", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv, _, _, _ := createTestEndpointsServer(t, mockS)
		privB64, _ := generateTestVAPIDKeys(t)
		privKey, pubKey, err := parseVAPIDPrivateKey(privB64)
		require.NoError(t, err)
		srv.vapidKey = privKey
		srv.vapidPublicKey = pubKey

		req := httptest.NewRequest(http.MethodGet, "/api/notifications/subscriptions", nil)
		ctx := context.WithValue(req.Context(), userContextKey, types.User{
			ID: "user-123",
			Subscriptions: []types.PushSubscription{
				{ID: "sub-1", Endpoint: "https://example.com/sub-1"},
			},
		})
		req = req.WithContext(ctx)
		rec := httptest.NewRecorder()
		srv.handleGetNotificationSubscriptions(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		var resp notificationSubscriptionsResponse
		require.NoError(t, json.NewDecoder(rec.Body).Decode(&resp))
		assert.True(t, resp.NotificationsEnabled)
		if assert.Len(t, resp.Subscriptions, 1) {
			assert.Equal(t, "sub-1", resp.Subscriptions[0].ID)
		}
	})

	t.Run("Unauthorized", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv, _, _, _ := createTestEndpointsServer(t, mockS)

		req := httptest.NewRequest(http.MethodGet, "/api/notifications/subscriptions", nil)
		ctx := context.WithValue(req.Context(), userContextKey, types.User{})
		req = req.WithContext(ctx)
		rec := httptest.NewRecorder()
		srv.handleGetNotificationSubscriptions(rec, req)

		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	})
}

func TestHandleNotificationClick(t *testing.T) {
	t.Run("StructuredID", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		siteID := "site-123"
		month := "2026-09"
		id := "2026-09_site-123_a1b2c3d4e5f67890"
		mockS.On("RecordNotificationClick", mock.Anything, siteID, month, id, mock.Anything).Return(nil).Once()

		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/notifications/click?id=%s", id), nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		var resp map[string]bool
		require.NoError(t, json.NewDecoder(rec.Body).Decode(&resp))
		assert.True(t, resp["recorded"])
	})

	t.Run("SiteWithUnderscores", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		siteID := "my_home_site_01"
		month := "2026-09"
		id := "2026-09_my_home_site_01_a1b2c3d4e5f67890"
		mockS.On("RecordNotificationClick", mock.Anything, siteID, month, id, mock.Anything).Return(nil).Once()

		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/notifications/click?id=%s", id), nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		var resp map[string]bool
		require.NoError(t, json.NewDecoder(rec.Body).Decode(&resp))
		assert.True(t, resp["recorded"])
	})

	t.Run("InvalidID", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/click?id=short_id", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("MissingParams", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		_, handler, _, _ := createTestEndpointsServer(t, mockS)

		req := httptest.NewRequest(http.MethodPost, "/api/notifications/click", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})
}

func TestDispatchPushToUser(t *testing.T) {
	t.Run("BoundedConcurrencyAndPerUserDeadline", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		now := time.Date(2026, 9, 4, 7, 5, 0, 0, time.UTC)
		srv := createTestNotificationServer(t, mockS, now)
		srv.pushDispatchTimeout = 150 * time.Millisecond

		clientPriv, err := ecdh.P256().GenerateKey(rand.Reader)
		require.NoError(t, err)
		clientPubB64 := base64.RawURLEncoding.EncodeToString(clientPriv.PublicKey().Bytes())
		clientAuthB64 := base64.RawURLEncoding.EncodeToString([]byte("1234567812345678"))

		const subCount = 12
		subs := make([]types.PushSubscription, subCount)
		for i := range subs {
			ep := fmt.Sprintf("https://fcm.googleapis.com/fcm/send/slow-sub-%d", i)
			h := sha256.Sum256([]byte(ep))
			subs[i] = types.PushSubscription{
				ID:       hex.EncodeToString(h[:]),
				Endpoint: ep,
				Keys:     types.PushSubscriptionKeys{P256DH: clientPubB64, Auth: clientAuthB64},
			}
		}

		user := types.User{
			ID:            "user-slow",
			Email:         "userslow@example.com",
			Subscriptions: subs,
		}

		var inFlight atomic.Int32
		var maxInFlight atomic.Int32
		var started atomic.Int32

		srv.pushHTTPClient = newMockPushHTTPClient(func(r *http.Request) (*http.Response, error) {
			cur := inFlight.Add(1)
			defer inFlight.Add(-1)
			started.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}

			select {
			case <-time.After(5 * time.Second):
				return &http.Response{
					StatusCode: http.StatusCreated,
					Body:       http.NoBody,
					Header:     make(http.Header),
					Request:    r,
				}, nil
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		})

		startWall := time.Now()
		srv.dispatchPushToUser(
			context.Background(),
			"site-slow",
			"user-slow",
			types.NotificationTypeMorningSummary,
			"home_planner",
			"Morning Summary",
			"Body",
			"/forecast",
			map[string]string{"currentSOC": "80.0"},
			mockUserGetter(user),
		)
		elapsed := time.Since(startWall)

		assert.Less(t, elapsed, time.Second, "per-user push dispatch must respect pushDispatchTimeout instead of stalling sequentially")
		assert.LessOrEqual(t, maxInFlight.Load(), int32(maxConcurrentUserPushes))
		assert.GreaterOrEqual(t, maxInFlight.Load(), int32(2))
		assert.Equal(t, int32(maxConcurrentUserPushes), started.Load())
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("BatchesSuccessfulSubscriptionLogsAtEnd", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		now := time.Date(2026, 9, 4, 7, 5, 0, 0, time.UTC)
		srv := createTestNotificationServer(t, mockS, now)

		clientPriv, err := ecdh.P256().GenerateKey(rand.Reader)
		require.NoError(t, err)
		clientPubB64 := base64.RawURLEncoding.EncodeToString(clientPriv.PublicKey().Bytes())
		clientAuthB64 := base64.RawURLEncoding.EncodeToString([]byte("1234567812345678"))

		endpoints := []string{
			"https://fcm.googleapis.com/fcm/send/sub-ok-0",
			"https://fcm.googleapis.com/fcm/send/sub-gone-1",
			"https://fcm.googleapis.com/fcm/send/sub-err-2",
			"https://fcm.googleapis.com/fcm/send/sub-ok-3",
		}
		subs := make([]types.PushSubscription, len(endpoints))
		for i, ep := range endpoints {
			h := sha256.Sum256([]byte(ep))
			subs[i] = types.PushSubscription{
				ID:       hex.EncodeToString(h[:]),
				Endpoint: ep,
				Keys:     types.PushSubscriptionKeys{P256DH: clientPubB64, Auth: clientAuthB64},
			}
		}

		user := types.User{
			ID:            "user-multi",
			Email:         "usermulti@example.com",
			Subscriptions: subs,
		}

		var completedPushes atomic.Int32
		srv.pushHTTPClient = newMockPushHTTPClient(func(r *http.Request) (*http.Response, error) {
			defer completedPushes.Add(1)
			status := http.StatusCreated
			switch r.URL.String() {
			case endpoints[1]:
				status = http.StatusGone
			case endpoints[2]:
				status = http.StatusInternalServerError
			case endpoints[3]:
				status = http.StatusOK
			}
			return &http.Response{
				StatusCode: status,
				Body:       http.NoBody,
				Header:     make(http.Header),
				Request:    r,
			}, nil
		})

		mockS.On("RemoveUserPushSubscription", mock.Anything, "user-multi", endpoints[1]).Return(nil).Once()

		expectedID0 := generateNotificationLogID("site-multi", "user-multi", types.NotificationTypeMorningSummary, endpoints[0], now)
		expectedID3 := generateNotificationLogID("site-multi", "user-multi", types.NotificationTypeMorningSummary, endpoints[3], now)
		var capturedLogs []types.NotificationLog
		var pushesDoneAtAppend int32
		mockS.On("AppendNotificationLogs", mock.Anything, "site-multi", mock.MatchedBy(func(logs []types.NotificationLog) bool {
			pushesDoneAtAppend = completedPushes.Load()
			capturedLogs = append([]types.NotificationLog(nil), logs...)
			return len(logs) == 2
		})).Return(nil).Once()

		srv.dispatchPushToUser(
			context.Background(),
			"site-multi",
			"user-multi",
			types.NotificationTypeMorningSummary,
			"home_planner",
			"Morning Summary",
			"Body",
			"/forecast",
			map[string]string{"currentSOC": "80.0"},
			mockUserGetter(user),
		)

		mockS.AssertExpectations(t)
		assert.Equal(t, int32(len(endpoints)), pushesDoneAtAppend, "AppendNotificationLogs must be called after all subscription pushes finish")
		if assert.Len(t, capturedLogs, 2) {
			assert.Equal(t, expectedID0, capturedLogs[0].ID)
			assert.True(t, capturedLogs[0].Success)
			assert.Equal(t, http.StatusCreated, capturedLogs[0].StatusCode)

			assert.Equal(t, expectedID3, capturedLogs[1].ID)
			assert.True(t, capturedLogs[1].Success)
			assert.Equal(t, http.StatusOK, capturedLogs[1].StatusCode)
		}
	})

	t.Run("MultiSiteTitlePrefixingSiteIDURLAndConciseSingleSiteTitles", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		now := time.Date(2026, 9, 4, 7, 5, 0, 0, time.UTC)
		srv := createTestNotificationServer(t, mockS, now)

		clientPriv, err := ecdh.P256().GenerateKey(rand.Reader)
		require.NoError(t, err)
		clientPubB64 := base64.RawURLEncoding.EncodeToString(clientPriv.PublicKey().Bytes())
		clientAuthB64 := base64.RawURLEncoding.EncodeToString([]byte("1234567812345678"))

		endpoint := "https://fcm.googleapis.com/fcm/send/sub-route-test"
		sub := types.PushSubscription{
			ID:       "sub-route-test",
			Endpoint: endpoint,
			AppType:  types.PushSubscriptionAppTypeWebAPK,
			Keys:     types.PushSubscriptionKeys{P256DH: clientPubB64, Auth: clientAuthB64},
		}

		var delivered []pushPayload
		srv.pushHTTPClient = newMockPushHTTPClient(func(r *http.Request) (*http.Response, error) {
			raw, readErr := io.ReadAll(r.Body)
			require.NoError(t, readErr)
			decrypted := decryptTestWebPushPayload(t, raw, clientPriv, clientAuthB64)
			var p pushPayload
			require.NoError(t, json.Unmarshal(decrypted, &p))
			delivered = append(delivered, p)
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       http.NoBody,
				Header:     make(http.Header),
				Request:    r,
			}, nil
		})

		mockS.On("AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything).Return(nil).Times(3)

		// 1. Multi-site user gets "[Tahoe Cabin] " prefix and ?siteID= URL on /dashboard and /forecast
		multiSiteUser := types.User{
			ID:    "user-multisite",
			Email: "multi@example.com",
			Sites: []types.UserSite{
				{ID: "site-main", Name: "Main Home"},
				{ID: "site-cabin", Name: "Tahoe Cabin"},
			},
			Subscriptions: []types.PushSubscription{sub},
		}
		srv.dispatchPushToUser(
			context.Background(),
			"site-cabin",
			"user-multisite",
			types.NotificationTypeGridOutage,
			"",
			"⚠️ Grid Outage Detected",
			"Grid power is unavailable.",
			"/dashboard",
			nil,
			mockUserGetter(multiSiteUser),
		)
		srv.dispatchPushToUser(
			context.Background(),
			"site-cabin",
			"user-multisite",
			types.NotificationTypePriceSpike,
			"medium",
			"🚨 Price Spike",
			"Rates spiked.",
			"/forecast",
			nil,
			mockUserGetter(multiSiteUser),
		)

		// 2. Single-site user keeps concise title without redundant "[Main Home]" prefix
		singleSiteUser := types.User{
			ID:    "user-singlesite",
			Email: "single@example.com",
			Sites: []types.UserSite{
				{ID: "site-main", Name: "Main Home"},
			},
			Subscriptions: []types.PushSubscription{sub},
		}
		srv.dispatchPushToUser(
			context.Background(),
			"site-main",
			"user-singlesite",
			types.NotificationTypeGridOutage,
			"",
			"⚠️ Grid Outage Detected",
			"Grid power is unavailable.",
			"/dashboard",
			nil,
			mockUserGetter(singleSiteUser),
		)

		require.Len(t, delivered, 3)
		assert.Equal(t, "[Tahoe Cabin] ⚠️ Grid Outage Detected", delivered[0].Title)
		assert.Equal(t, "/dashboard?siteID=site-cabin", delivered[0].Data["url"])
		assert.Equal(t, "/transparent_192.png", delivered[0].Icon)

		assert.Equal(t, "[Tahoe Cabin] 🚨 Price Spike", delivered[1].Title)
		assert.Equal(t, "/forecast?siteID=site-cabin", delivered[1].Data["url"])

		assert.Equal(t, "⚠️ Grid Outage Detected", delivered[2].Title)
		assert.Equal(t, "/dashboard?siteID=site-main", delivered[2].Data["url"])

		assert.Equal(t, "⚠️ Grid Outage Detected", formatSitePushTitle("⚠️ Grid Outage Detected", SiteIDAll, multiSiteUser.Sites))
		assert.Equal(t, "⚠️ Grid Outage Detected", formatSitePushTitle("⚠️ Grid Outage Detected", types.SiteIDNone, multiSiteUser.Sites))
		mockS.AssertExpectations(t)
	})

	t.Run("DeadEndpoints404And410PruneAtDebugWithoutWarnAndAdvanceLastLog", func(t *testing.T) {
		for _, deadStatus := range []int{http.StatusNotFound, http.StatusGone} {
			t.Run(fmt.Sprintf("HTTP_%d", deadStatus), func(t *testing.T) {
				mockS := &storagemock.MockDatabase{}
				now := time.Date(2026, 9, 4, 8, 0, 0, 0, time.UTC)
				srv := createTestNotificationServer(t, mockS, now)

				deadEndpoint := fmt.Sprintf("https://fcm.googleapis.com/fcm/send/dead-%d", deadStatus)
				user := createTestPushUser(t, "user-dead", deadEndpoint)

				srv.pushHTTPClient = newMockPushHTTPClient(func(r *http.Request) (*http.Response, error) {
					return &http.Response{
						StatusCode: deadStatus,
						Body:       http.NoBody,
						Header:     make(http.Header),
						Request:    r,
					}, nil
				})

				mockS.On("RemoveUserPushSubscription", mock.Anything, "user-dead", deadEndpoint).Return(nil).Once()

				var persistedLogs []types.NotificationLog
				mockS.On("AppendNotificationLogs", mock.Anything, "site-dead", mock.MatchedBy(func(logs []types.NotificationLog) bool {
					persistedLogs = append([]types.NotificationLog(nil), logs...)
					return len(logs) == 1
				})).Return(nil).Once()

				ctx, logBuf := captureDebugJSONLogs(context.Background())
				srv.dispatchPushToUser(
					ctx,
					"site-dead",
					"user-dead",
					types.NotificationTypeGridRestored,
					"",
					"Grid Restored",
					"Back online",
					"/dashboard",
					map[string]string{"currentSOC": "75.0"},
					mockUserGetter(user),
				)

				mockS.AssertExpectations(t)
				assert.Contains(t, logBuf.String(), `"level":"DEBUG"`)
				assert.Contains(t, logBuf.String(), "pruning dead push subscription")
				assert.NotContains(t, logBuf.String(), `"level":"WARN"`)
				assert.NotContains(t, logBuf.String(), `"level":"ERROR"`)

				require.Len(t, persistedLogs, 1)
				assert.False(t, persistedLogs[0].Success)
				assert.Equal(t, deadStatus, persistedLogs[0].StatusCode)

				// Verify the persisted 404/410 log advances lastLog past an earlier outage log
				state := &siteRecentNotifications{
					logs: []types.NotificationLog{
						{
							ID:        "prior-outage",
							TSCreated: now.Add(-15 * time.Minute),
							UserID:    "user-dead",
							Type:      types.NotificationTypeGridOutage,
							Success:   true,
						},
						persistedLogs[0],
					},
				}
				latest, ok := state.lastLog("user-dead", false, types.NotificationTypeGridOutage, types.NotificationTypeGridRestored)
				require.True(t, ok)
				assert.Equal(t, types.NotificationTypeGridRestored, latest.Type)
				assert.Equal(t, deadStatus, latest.StatusCode)
			})
		}
	})

	t.Run("DetachedPersistenceSurvivesExpiredCallerContext", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		now := time.Date(2026, 9, 4, 8, 10, 0, 0, time.UTC)
		srv := createTestNotificationServer(t, mockS, now)

		epOK := "https://fcm.googleapis.com/fcm/send/fast-ok"
		epGone := "https://fcm.googleapis.com/fcm/send/fast-gone"
		keys := generateTestPushSubscriptionKeys(t)
		user := types.User{
			ID: "user-detached",
			Subscriptions: []types.PushSubscription{
				{ID: "sub-ok", Endpoint: epOK, Keys: keys},
				{ID: "sub-gone", Endpoint: epGone, Keys: keys},
			},
		}

		siteCtx, cancelSite := context.WithCancel(context.Background())
		var pushesCompleted atomic.Int32
		srv.pushHTTPClient = newMockPushHTTPClient(func(r *http.Request) (*http.Response, error) {
			status := http.StatusCreated
			if r.URL.String() == epGone {
				status = http.StatusGone
			}
			if pushesCompleted.Add(1) == 2 {
				// Expire parent siteCtx right as the HTTP pushes complete, before persistence!
				cancelSite()
			}
			return &http.Response{
				StatusCode: status,
				Body:       http.NoBody,
				Header:     make(http.Header),
				Request:    r,
			}, nil
		})

		mockS.On("RemoveUserPushSubscription", mock.MatchedBy(func(c context.Context) bool {
			dl, hasDL := c.Deadline()
			return c.Err() == nil && hasDL && time.Until(dl) > 5*time.Second
		}), "user-detached", epGone).Return(nil).Once()

		mockS.On("AppendNotificationLogs", mock.MatchedBy(func(c context.Context) bool {
			dl, hasDL := c.Deadline()
			return c.Err() == nil && hasDL && time.Until(dl) > 5*time.Second
		}), "site-detached", mock.MatchedBy(func(logs []types.NotificationLog) bool {
			return len(logs) == 1 && logs[0].Success
		})).Return(nil).Once()

		srv.dispatchPushToUser(
			siteCtx,
			"site-detached",
			"user-detached",
			types.NotificationTypeVPPDispatch,
			"",
			"VPP Active",
			"Battery discharging",
			"/dashboard",
			nil,
			mockUserGetter(user),
		)

		// Also verify logMutedNotification detaches from already-canceled siteCtx
		mockS.On("AppendNotificationLogs", mock.MatchedBy(func(c context.Context) bool {
			dl, hasDL := c.Deadline()
			return c.Err() == nil && hasDL && time.Until(dl) > 5*time.Second
		}), "site-detached", mock.MatchedBy(func(logs []types.NotificationLog) bool {
			return len(logs) == 1 && logs[0].Muted
		})).Return(nil).Once()

		srv.logMutedNotification(siteCtx, "site-detached", "user-detached", types.NotificationTypeVPPDispatch, "", "Muted VPP", "Body", nil)

		mockS.AssertExpectations(t)
	})

	t.Run("MixedPruned410AndTransient500SkipsLogAppendSoLiveSubRetries", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		now := time.Date(2026, 9, 4, 8, 20, 0, 0, time.UTC)
		srv := createTestNotificationServer(t, mockS, now)

		epGone := "https://fcm.googleapis.com/fcm/send/mock-mixed-gone"
		ep500 := "https://fcm.googleapis.com/fcm/send/mock-mixed-500"
		keys := generateTestPushSubscriptionKeys(t)
		user := types.User{
			ID: "mock-user-mixed-500",
			Subscriptions: []types.PushSubscription{
				{ID: "mock-sub-gone", Endpoint: epGone, Keys: keys},
				{ID: "mock-sub-500", Endpoint: ep500, Keys: keys},
			},
		}

		srv.pushHTTPClient = newMockPushHTTPClient(func(r *http.Request) (*http.Response, error) {
			status := http.StatusInternalServerError
			if r.URL.String() == epGone {
				status = http.StatusGone
			}
			return &http.Response{
				StatusCode: status,
				Body:       http.NoBody,
				Header:     make(http.Header),
				Request:    r,
			}, nil
		})

		mockS.On("RemoveUserPushSubscription", mock.Anything, "mock-user-mixed-500", epGone).Return(nil).Once()

		ctx, logBuf := captureDebugJSONLogs(context.Background())
		srv.dispatchPushToUser(
			ctx,
			"mock-site-mixed-500",
			"mock-user-mixed-500",
			types.NotificationTypeGridRestored,
			"",
			"Grid Restored",
			"Back online",
			"/dashboard",
			map[string]string{"currentSOC": "75.0"},
			mockUserGetter(user),
		)

		mockS.AssertExpectations(t)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)

		logsOut := logBuf.String()
		assert.Contains(t, logsOut, `"level":"DEBUG"`)
		assert.Contains(t, logsOut, "pruning dead push subscription")
		assert.Contains(t, logsOut, `"level":"WARN"`)
		assert.Contains(t, logsOut, "failed to send push notification")
		assert.Contains(t, logsOut, `"siteID":"mock-site-mixed-500"`)
		assert.NotContains(t, logsOut, `"level":"ERROR"`)

		state := &siteRecentNotifications{
			logs: []types.NotificationLog{
				{
					ID:        "prior-outage",
					TSCreated: now.Add(-15 * time.Minute),
					UserID:    "mock-user-mixed-500",
					Type:      types.NotificationTypeGridOutage,
					Success:   true,
				},
			},
		}
		latest, ok := state.lastLog("mock-user-mixed-500", false, types.NotificationTypeGridOutage, types.NotificationTypeGridRestored)
		if assert.True(t, ok) {
			assert.Equal(t, types.NotificationTypeGridOutage, latest.Type)
		}
	})

	t.Run("MixedPruned410AndContextTimeoutSkipsLogAppendSoLiveSubRetries", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		now := time.Date(2026, 9, 4, 8, 25, 0, 0, time.UTC)
		srv := createTestNotificationServer(t, mockS, now)
		srv.pushDispatchTimeout = 80 * time.Millisecond

		epGone := "https://fcm.googleapis.com/fcm/send/mock-timeout-gone"
		epSlow := "https://fcm.googleapis.com/fcm/send/mock-timeout-slow"
		keys := generateTestPushSubscriptionKeys(t)
		user := types.User{
			ID: "mock-user-mixed-timeout",
			Subscriptions: []types.PushSubscription{
				{ID: "mock-sub-gone", Endpoint: epGone, Keys: keys},
				{ID: "mock-sub-slow", Endpoint: epSlow, Keys: keys},
			},
		}

		srv.pushHTTPClient = newMockPushHTTPClient(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() == epGone {
				return &http.Response{
					StatusCode: http.StatusGone,
					Body:       http.NoBody,
					Header:     make(http.Header),
					Request:    r,
				}, nil
			}
			<-r.Context().Done()
			return nil, r.Context().Err()
		})

		mockS.On("RemoveUserPushSubscription", mock.Anything, "mock-user-mixed-timeout", epGone).Return(nil).Once()

		ctx, logBuf := captureDebugJSONLogs(context.Background())
		srv.dispatchPushToUser(
			ctx,
			"mock-site-mixed-timeout",
			"mock-user-mixed-timeout",
			types.NotificationTypeGridRestored,
			"",
			"Grid Restored",
			"Back online",
			"/dashboard",
			map[string]string{"currentSOC": "75.0"},
			mockUserGetter(user),
		)

		mockS.AssertExpectations(t)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)

		logsOut := logBuf.String()
		assert.Contains(t, logsOut, `"level":"DEBUG"`)
		assert.Contains(t, logsOut, "pruning dead push subscription")
		assert.Contains(t, logsOut, `"level":"WARN"`)
		assert.Contains(t, logsOut, "failed to send push notification")
		assert.Contains(t, logsOut, `"siteID":"mock-site-mixed-timeout"`)
		assert.NotContains(t, logsOut, `"level":"ERROR"`)

		state := &siteRecentNotifications{
			logs: []types.NotificationLog{
				{
					ID:        "prior-outage",
					TSCreated: now.Add(-15 * time.Minute),
					UserID:    "mock-user-mixed-timeout",
					Type:      types.NotificationTypeGridOutage,
					Success:   true,
				},
			},
		}
		latest, ok := state.lastLog("mock-user-mixed-timeout", false, types.NotificationTypeGridOutage, types.NotificationTypeGridRestored)
		if assert.True(t, ok) {
			assert.Equal(t, types.NotificationTypeGridOutage, latest.Type)
		}
	})

	t.Run("MultiDeviceAllDead404And410PrunesBothAndAdvancesLastLog", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		now := time.Date(2026, 9, 4, 8, 30, 0, 0, time.UTC)
		srv := createTestNotificationServer(t, mockS, now)

		ep404 := "https://fcm.googleapis.com/fcm/send/mock-all-dead-404"
		ep410 := "https://fcm.googleapis.com/fcm/send/mock-all-dead-410"
		keys := generateTestPushSubscriptionKeys(t)
		user := types.User{
			ID: "mock-user-all-dead",
			Subscriptions: []types.PushSubscription{
				{ID: "mock-sub-404", Endpoint: ep404, Keys: keys},
				{ID: "mock-sub-410", Endpoint: ep410, Keys: keys},
			},
		}

		srv.pushHTTPClient = newMockPushHTTPClient(func(r *http.Request) (*http.Response, error) {
			status := http.StatusGone
			if r.URL.String() == ep404 {
				status = http.StatusNotFound
			}
			return &http.Response{
				StatusCode: status,
				Body:       http.NoBody,
				Header:     make(http.Header),
				Request:    r,
			}, nil
		})

		mockS.On("RemoveUserPushSubscription", mock.Anything, "mock-user-all-dead", ep404).Return(nil).Once()
		mockS.On("RemoveUserPushSubscription", mock.Anything, "mock-user-all-dead", ep410).Return(nil).Once()

		var persistedLogs []types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, "mock-site-all-dead", mock.MatchedBy(func(logs []types.NotificationLog) bool {
			persistedLogs = append([]types.NotificationLog(nil), logs...)
			return len(logs) == 1
		})).Return(nil).Once()

		ctx, logBuf := captureDebugJSONLogs(context.Background())
		srv.dispatchPushToUser(
			ctx,
			"mock-site-all-dead",
			"mock-user-all-dead",
			types.NotificationTypeGridRestored,
			"",
			"Grid Restored",
			"Back online",
			"/dashboard",
			map[string]string{"currentSOC": "75.0"},
			mockUserGetter(user),
		)

		mockS.AssertExpectations(t)
		logsOut := logBuf.String()
		assert.Contains(t, logsOut, `"level":"DEBUG"`)
		assert.Contains(t, logsOut, "pruning dead push subscription")
		assert.NotContains(t, logsOut, `"level":"WARN"`)
		assert.NotContains(t, logsOut, `"level":"ERROR"`)

		if assert.Len(t, persistedLogs, 1) {
			assert.False(t, persistedLogs[0].Success)
			assert.Equal(t, http.StatusNotFound, persistedLogs[0].StatusCode)

			state := &siteRecentNotifications{
				logs: []types.NotificationLog{
					{
						ID:        "prior-outage",
						TSCreated: now.Add(-15 * time.Minute),
						UserID:    "mock-user-all-dead",
						Type:      types.NotificationTypeGridOutage,
						Success:   true,
					},
					persistedLogs[0],
				},
			}
			latest, ok := state.lastLog("mock-user-all-dead", false, types.NotificationTypeGridOutage, types.NotificationTypeGridRestored)
			if assert.True(t, ok) {
				assert.Equal(t, types.NotificationTypeGridRestored, latest.Type)
				assert.Equal(t, http.StatusNotFound, latest.StatusCode)
			}
		}
	})

	t.Run("GetUserErrorLogsSiteID", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		now := time.Date(2026, 9, 4, 8, 35, 0, 0, time.UTC)
		srv := createTestNotificationServer(t, mockS, now)

		ctx, logBuf := captureDebugJSONLogs(context.Background())
		srv.dispatchPushToUser(
			ctx,
			"mock-site-user-err",
			"mock-missing-user",
			types.NotificationTypeGridOutage,
			"",
			"Grid Outage",
			"Grid down",
			"/dashboard",
			nil,
			mockUserGetter(),
		)

		logsOut := logBuf.String()
		assert.Contains(t, logsOut, `"level":"ERROR"`)
		assert.Contains(t, logsOut, "failed to get user for push notification")
		assert.Contains(t, logsOut, `"siteID":"mock-site-user-err"`)
	})
}

func decryptTestWebPushPayload(t *testing.T, body []byte, clientPriv *ecdh.PrivateKey, clientAuthB64 string) []byte {
	t.Helper()
	require.Greater(t, len(body), 86)
	salt := body[:16]
	idLen := int(body[20])
	require.Equal(t, 65, idLen)
	serverPubBytes := body[21 : 21+idLen]
	ciphertext := body[21+idLen:]

	serverPub, err := ecdh.P256().NewPublicKey(serverPubBytes)
	require.NoError(t, err)
	sharedSecret, err := clientPriv.ECDH(serverPub)
	require.NoError(t, err)
	authBytes, err := decodeBase64Key(clientAuthB64)
	require.NoError(t, err)

	prkHKDF := hkdf.Extract(sha256.New, sharedSecret, authBytes)
	var keyInfo bytes.Buffer
	keyInfo.WriteString("WebPush: info\x00")
	keyInfo.Write(clientPriv.PublicKey().Bytes())
	keyInfo.Write(serverPubBytes)
	ikmReader := hkdf.Expand(sha256.New, prkHKDF, keyInfo.Bytes())
	ikm := make([]byte, 32)
	_, err = io.ReadFull(ikmReader, ikm)
	require.NoError(t, err)

	prk := hkdf.Extract(sha256.New, ikm, salt)
	cekReader := hkdf.Expand(sha256.New, prk, []byte("Content-Encoding: aes128gcm\x00"))
	cek := make([]byte, 16)
	_, err = io.ReadFull(cekReader, cek)
	require.NoError(t, err)

	nonceReader := hkdf.Expand(sha256.New, prk, []byte("Content-Encoding: nonce\x00"))
	nonce := make([]byte, 12)
	_, err = io.ReadFull(nonceReader, nonce)
	require.NoError(t, err)

	block, err := aes.NewCipher(cek)
	require.NoError(t, err)
	gcm, err := cipher.NewGCM(block)
	require.NoError(t, err)

	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	require.NoError(t, err)
	require.NotEmpty(t, plaintext)
	require.Equal(t, byte(0x02), plaintext[len(plaintext)-1])
	return plaintext[:len(plaintext)-1]
}

func createTestPushUser(t *testing.T, userID, endpoint string) types.User {
	t.Helper()
	clientPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)
	clientPubB64 := base64.RawURLEncoding.EncodeToString(clientPriv.PublicKey().Bytes())
	clientAuthB64 := base64.RawURLEncoding.EncodeToString([]byte("1234567812345678"))

	return types.User{
		ID:    userID,
		Email: userID,
		Subscriptions: []types.PushSubscription{
			{
				ID:       "sub-" + userID,
				Endpoint: endpoint,
				Keys:     types.PushSubscriptionKeys{P256DH: clientPubB64, Auth: clientAuthB64},
			},
		},
	}
}

func createTestNotificationServer(t *testing.T, mockS *storagemock.MockDatabase, nowTime time.Time) *Server {
	t.Helper()
	privB64, _ := generateTestVAPIDKeys(t)
	privKey, pubKey, err := parseVAPIDPrivateKey(privB64)
	require.NoError(t, err)

	return &Server{
		storage:         mockS,
		controller:      controller.NewController(),
		vapidKey:        privKey,
		vapidPublicKey:  pubKey,
		vapidSubject:    "mailto:support@raterudder.com",
		gridOutageDelay: 10 * time.Millisecond,
		pushHTTPClient: newMockPushHTTPClient(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       http.NoBody,
				Header:     make(http.Header),
				Request:    r,
			}, nil
		}),
		nowFunc: func() time.Time {
			return nowTime
		},
	}
}

type mockUserStore struct {
	users map[string]types.User
	mu    sync.Mutex
	calls map[string]int
}

func newMockUserStore(users ...types.User) *mockUserStore {
	m := &mockUserStore{
		users: make(map[string]types.User),
		calls: make(map[string]int),
	}
	for _, u := range users {
		m.users[u.ID] = u
	}
	return m
}

func (m *mockUserStore) fetcher() userFetcher {
	return func(ctx context.Context, userID string) (types.User, error) {
		m.mu.Lock()
		m.calls[userID]++
		m.mu.Unlock()
		if u, ok := m.users[userID]; ok {
			return u, nil
		}
		return types.User{}, fmt.Errorf("user not found: %s", userID)
	}
}

func (m *mockUserStore) callCount(userID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls[userID]
}

func (m *mockUserStore) totalCalls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	total := 0
	for _, c := range m.calls {
		total += c
	}
	return total
}

func mockUserGetter(users ...types.User) userFetcher {
	return newMockUserStore(users...).fetcher()
}

func TestHandleMorningSummaryNotifications(t *testing.T) {
	loc, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)

	siteID := "test-site-notif"
	nowMorning := time.Date(2026, 9, 4, 7, 10, 0, 0, loc)

	statusMorning := types.SystemStatus{
		Timestamp:          nowMorning,
		BatterySOC:         75.0,
		BatteryCapacityKWH: 13.6,
		GridUnavailable:    false,
		SolarKW:            1.2,
		HomeKW:             1.0,
	}

	settings := types.Settings{
		SolarBellCurveMultiplier: 1.0,
	}

	mockEnergyHistory := []types.DailyEnergyStats{
		{
			TSDayStart: nowMorning.AddDate(0, 0, -3),
			Hourly: []types.EnergyStats{
				{TSHourStart: nowMorning.AddDate(0, 0, -3), SolarKWH: 25.0},
			},
		},
		{
			TSDayStart: nowMorning.AddDate(0, 0, -2),
			Hourly: []types.EnergyStats{
				{TSHourStart: nowMorning.AddDate(0, 0, -2), SolarKWH: 28.0},
			},
		},
		{
			TSDayStart: nowMorning.AddDate(0, 0, -1),
			Hourly: []types.EnergyStats{
				{TSHourStart: nowMorning.AddDate(0, 0, -1), SolarKWH: 24.0},
			},
		},
	}

	notifData := &dataForNotifications{
		status:        statusMorning,
		settings:      settings,
		energyHistory: mockEnergyHistory,
	}

	t.Run("DispatchWhenHourMatchesAndNotSentToday", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				MorningSummaryEnabled: true,
				MorningSummaryHour:    7,
				MorningSummaryFlavor:  "metrics_heavy",
			},
		}
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeMorningSummary && l.Flavor == "metrics_heavy"
		})).Return(nil).Once()

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handleMorningSummaryNotifications(context.Background(), siteID, notifications, notifData, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
	})

	t.Run("MetricsHeavyProjectedPeakDispatched", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				MorningSummaryEnabled: true,
				MorningSummaryHour:    7,
				MorningSummaryFlavor:  "metrics_heavy",
			},
		}

		peakStatus := statusMorning
		peakStatus.BatterySOC = 47.0

		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:  nowMorning,
					TSEnd:    nowMorning.Add(time.Hour),
					SolarKWH: 20.0,
					EndSOC:   75.0,
				},
			},
		}

		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeMorningSummary &&
				l.Flavor == "metrics_heavy" &&
				strings.Contains(l.Body, "Battery projected to peak at ~75% today.")
		})).Return(nil).Once()

		data := &dataForNotifications{
			status:        peakStatus,
			settings:      settings,
			energyHistory: mockEnergyHistory,
			plan:          mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handleMorningSummaryNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
	})

	t.Run("MetricsHeavyProjectedNotChargingDispatched", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				MorningSummaryEnabled: true,
				MorningSummaryHour:    7,
				MorningSummaryFlavor:  "metrics_heavy",
			},
		}

		decliningStatus := statusMorning
		decliningStatus.BatterySOC = 47.0

		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:  nowMorning,
					TSEnd:    nowMorning.Add(time.Hour),
					SolarKWH: 5.0,
					StartSOC: 47.0,
					EndSOC:   30.0,
				},
			},
		}

		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeMorningSummary &&
				l.Flavor == "metrics_heavy" &&
				strings.Contains(l.Body, "Battery not projected to charge today (currently 47%).")
		})).Return(nil).Once()

		data := &dataForNotifications{
			status:        decliningStatus,
			settings:      settings,
			energyHistory: mockEnergyHistory,
			plan:          mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handleMorningSummaryNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
	})

	t.Run("CapacityHitDetectionFromHitCapacityAt", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				MorningSummaryEnabled: true,
				MorningSummaryHour:    7,
				MorningSummaryFlavor:  "metrics_heavy",
			},
		}

		hitTime := time.Date(2026, 9, 4, 13, 30, 0, 0, loc)
		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:  nowMorning,
					TSEnd:    hitTime,
					SolarKWH: 25.0,
					EndSOC:   100.0,
				},
			},
		}

		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeMorningSummary &&
				l.Flavor == "metrics_heavy" &&
				strings.Contains(l.Body, "Full charge expected by 1:30 PM")
		})).Return(nil).Once()

		data := &dataForNotifications{
			status:        statusMorning,
			settings:      settings,
			energyHistory: mockEnergyHistory,
			plan:          mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handleMorningSummaryNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
	})

	t.Run("SkipWhenLessThan3DaysHistory", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				MorningSummaryEnabled: true,
				MorningSummaryHour:    7,
				MorningSummaryFlavor:  "metrics_heavy",
			},
		}

		shortHistory := []types.DailyEnergyStats{
			{
				TSDayStart: nowMorning.AddDate(0, 0, -2),
				Hourly: []types.EnergyStats{
					{TSHourStart: nowMorning.AddDate(0, 0, -2), SolarKWH: 20.0},
				},
			},
			{
				TSDayStart: nowMorning.AddDate(0, 0, -1),
				Hourly: []types.EnergyStats{
					{TSHourStart: nowMorning.AddDate(0, 0, -1), SolarKWH: 22.0},
				},
			},
		}

		shortData := &dataForNotifications{
			status:        statusMorning,
			settings:      settings,
			energyHistory: shortHistory,
		}

		userStore := newMockUserStore()
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handleMorningSummaryNotifications(context.Background(), siteID, notifications, shortData, nowMorning, getNotifState, userStore.fetcher())
		mockS.AssertNotCalled(t, "GetNotificationLogs", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		assert.Equal(t, 0, userStore.totalCalls())
		mockS.AssertExpectations(t)
	})

	t.Run("SkipWhenAlreadySentToday", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				MorningSummaryEnabled: true,
				MorningSummaryHour:    7,
				MorningSummaryFlavor:  "metrics_heavy",
			},
		}
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "log-1",
				TSCreated: nowMorning.Add(-2 * time.Hour).UTC(),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypeMorningSummary,
				Flavor:    "metrics_heavy",
				Success:   true,
			},
		}, nil).Once()

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handleMorningSummaryNotifications(context.Background(), siteID, notifications, notifData, nowMorning, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("SkipWhenDifferentHour", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				MorningSummaryEnabled: true,
				MorningSummaryHour:    8, // configured for 8 AM, current is 7 AM
				MorningSummaryFlavor:  "metrics_heavy",
			},
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handleMorningSummaryNotifications(context.Background(), siteID, notifications, notifData, nowMorning, getNotifState, nil)
		mockS.AssertNotCalled(t, "GetNotificationLogs", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})
}

func TestHandleEveningSummaryNotifications(t *testing.T) {
	loc, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)

	siteID := "test-site-notif"
	nowEvening := time.Date(2026, 9, 4, 20, 15, 0, 0, loc)

	statusEvening := types.SystemStatus{
		Timestamp:          nowEvening,
		BatterySOC:         82.0,
		BatteryCapacityKWH: 13.6,
		GridUnavailable:    false,
		SolarKW:            0.0,
		HomeKW:             1.5,
	}

	settings := types.Settings{}

	notifData := &dataForNotifications{
		status:   statusEvening,
		settings: settings,
	}

	t.Run("DispatchWhenHourMatchesAndNotSentToday", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowEvening)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				EveningSummaryEnabled: true,
				EveningSummaryHour:    20,
				EveningSummaryFlavor:  "executive",
			},
		}
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeEveningSummary && l.Flavor == "executive"
		})).Return(nil).Once()

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowEvening)
		srv.handleEveningSummaryNotifications(context.Background(), siteID, notifications, notifData, nowEvening, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
	})

	t.Run("HomePlannerUsesPlanDeficitETA", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowEvening)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				EveningSummaryEnabled: true,
				EveningSummaryHour:    20,
				EveningSummaryFlavor:  "home_planner",
			},
		}
		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:    nowEvening,
					TSEnd:      nowEvening.Add(5 * time.Hour), // 1:00 AM
					EndSOC:     15.0,                          // reaches below reserve (20%)
					ReserveSOC: 20.0,
				},
			},
		}

		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeEveningSummary &&
				l.Flavor == "home_planner" &&
				strings.Contains(l.Body, "Projected to supply home until ~1:15 AM.")
		})).Return(nil).Once()

		plannerData := &dataForNotifications{
			status:   statusEvening,
			settings: settings,
			plan:     mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowEvening)
		srv.handleEveningSummaryNotifications(context.Background(), siteID, notifications, plannerData, nowEvening, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
	})

	t.Run("SkipWhenAlreadySentToday", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowEvening)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				EveningSummaryEnabled: true,
				EveningSummaryHour:    20,
				EveningSummaryFlavor:  "executive",
			},
		}
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "log-2",
				TSCreated: nowEvening.Add(-1 * time.Hour).UTC(),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypeEveningSummary,
				Flavor:    "executive",
				Success:   true,
			},
		}, nil).Once()

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowEvening)
		srv.handleEveningSummaryNotifications(context.Background(), siteID, notifications, notifData, nowEvening, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("SkipWhenDifferentHour", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowEvening)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				EveningSummaryEnabled: true,
				EveningSummaryHour:    21, // configured for 9 PM, current is 8 PM
				EveningSummaryFlavor:  "executive",
			},
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowEvening)
		srv.handleEveningSummaryNotifications(context.Background(), siteID, notifications, notifData, nowEvening, getNotifState, nil)
		mockS.AssertNotCalled(t, "GetNotificationLogs", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("ImmediateDeficitAtReserve", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowEvening)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				EveningSummaryEnabled: true,
				EveningSummaryHour:    20,
				EveningSummaryFlavor:  "metrics_heavy",
			},
		}

		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:  nowEvening,
					TSEnd:    nowEvening.Add(time.Hour),
					StartSOC: 12.0,
					EndSOC:   12.0,
				},
			},
		}

		lowStatus := statusEvening
		lowStatus.BatterySOC = 12.0
		lowStatus.BatteryCapacityKWH = 15.0

		// Settings with a scheduled 25% minimum SOC period covering the evening
		scheduledSettings := types.Settings{
			MinBatterySOC: 5.0, // base setting is 5%
			MinBatterySOCPeriods: []types.MinBatterySOCPeriod{
				{
					TimePeriod: types.TimePeriod{
						Hours: []types.UtilityHourPeriod{{HourStart: 19, HourEnd: 23}},
					},
					MinBatterySOC: 25.0,
				},
			},
		}

		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeEveningSummary &&
				l.Flavor == "metrics_heavy" &&
				strings.Contains(l.Body, "reserve is low; home will switch to grid power shortly") &&
				!strings.Contains(l.Body, "powers home through sunrise")
		})).Return(nil).Once()

		data := &dataForNotifications{
			status:   lowStatus,
			settings: scheduledSettings,
			plan:     mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowEvening)
		srv.handleEveningSummaryNotifications(context.Background(), siteID, notifications, data, nowEvening, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
	})
}

func TestHandleGridOutageNotifications(t *testing.T) {
	loc, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)

	siteID := "test-site-notif"
	nowMorning := time.Date(2026, 9, 4, 7, 10, 0, 0, loc)

	statusOutage := types.SystemStatus{
		Timestamp:          nowMorning,
		BatterySOC:         65.0,
		BatteryCapacityKWH: 13.6,
		GridUnavailable:    true,
		HomeKW:             1.5,
	}

	t.Run("VerifiedAfterDelay", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		srv.gridOutageDelay = 10 * time.Millisecond
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				GridOutageAlert: true,
			},
		}
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeGridOutage
		})).Return(nil).Once()

		mockEss := &mockESS{}
		mockEss.On("GetStatus", mock.Anything).Return(types.SystemStatus{
			GridUnavailable:    true,
			BatterySOC:         65.0,
			BatteryCapacityKWH: 13.6,
			HomeKW:             1.5,
		}, nil)

		var wg sync.WaitGroup
		ctxWithWg := common.CtxWithWaitGroup(context.Background(), &wg)
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handleGridOutageNotifications(ctxWithWg, siteID, notifications, statusOutage, mockEss, nowMorning, getNotifState, mockUserGetter(user))
		wg.Wait()

		mockS.AssertExpectations(t)
	})

	t.Run("SuppressedForTemporaryBlip", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		srv.gridOutageDelay = 10 * time.Millisecond
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				GridOutageAlert: true,
			},
		}
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		// ESS shows grid came back online before delay expired
		mockEss := &mockESS{}
		mockEss.On("GetStatus", mock.Anything).Return(types.SystemStatus{
			GridUnavailable: false,
			BatterySOC:      65.0,
		}, nil)

		var wg sync.WaitGroup
		ctxWithWg := common.CtxWithWaitGroup(context.Background(), &wg)
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handleGridOutageNotifications(ctxWithWg, siteID, notifications, statusOutage, mockEss, nowMorning, getNotifState, mockUserGetter(user))
		wg.Wait()

		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("SuppressedWhenAlreadyAlerted", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				GridOutageAlert: true,
			},
		}
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "log-outage-1",
				TSCreated: nowMorning.Add(-10 * time.Minute).UTC(),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypeGridOutage,
				Success:   true,
				Muted:     false,
			},
		}, nil).Once()

		mockEss := &mockESS{}
		mockEss.On("GetStatus", mock.Anything).Return(types.SystemStatus{
			GridUnavailable: true,
		}, nil)

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handleGridOutageNotifications(context.Background(), siteID, notifications, statusOutage, mockEss, nowMorning, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("RestoredNotification", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		statusRestored := statusOutage
		statusRestored.GridUnavailable = false

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				GridOutageAlert: true,
			},
		}
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "log-outage",
				TSCreated: nowMorning.Add(-20 * time.Minute).UTC(),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypeGridOutage,
				Success:   true,
			},
		}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeGridRestored && !l.Muted
		})).Return(nil).Once()

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handleGridOutageNotifications(context.Background(), siteID, notifications, statusRestored, nil, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
	})

	t.Run("RestoredSuppressedWhenNoPriorOutage", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)

		statusRestored := statusOutage
		statusRestored.GridUnavailable = false

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				GridOutageAlert: true,
			},
		}
		// No prior outage log
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handleGridOutageNotifications(context.Background(), siteID, notifications, statusRestored, nil, nowMorning, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("OutageMutedDuringQuietPeriod", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		nowQuiet := time.Date(2026, 9, 4, 2, 0, 0, 0, loc)
		srv := createTestNotificationServer(t, mockS, nowQuiet)
		srv.gridOutageDelay = 10 * time.Millisecond

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				GridOutageAlert: true,
				QuietPeriods: []types.TimePeriod{
					{
						Hours: []types.UtilityHourPeriod{{HourStart: 22, HourEnd: 7}},
					},
				},
			},
		}

		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeGridOutage && l.Muted && !l.Success
		})).Return(nil).Once()

		mockEss := &mockESS{}
		mockEss.On("GetStatus", mock.Anything).Return(types.SystemStatus{
			GridUnavailable:    true,
			BatterySOC:         50.0,
			BatteryCapacityKWH: 13.6,
			HomeKW:             1.0,
		}, nil)

		userStore := newMockUserStore()
		var wg sync.WaitGroup
		ctxWithWg := common.CtxWithWaitGroup(context.Background(), &wg)
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowQuiet)
		srv.handleGridOutageNotifications(ctxWithWg, siteID, notifications, statusOutage, mockEss, nowQuiet, getNotifState, userStore.fetcher())
		wg.Wait()

		assert.Equal(t, 0, userStore.totalCalls())
		mockS.AssertExpectations(t)
	})

	t.Run("OutageAlertSentUponWakeup", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		nowWakeup := time.Date(2026, 9, 4, 7, 5, 0, 0, loc)
		srv := createTestNotificationServer(t, mockS, nowWakeup)
		srv.gridOutageDelay = 10 * time.Millisecond
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				GridOutageAlert: true,
				QuietPeriods: []types.TimePeriod{
					{
						Hours: []types.UtilityHourPeriod{{HourStart: 22, HourEnd: 7}},
					},
				},
			},
		}

		// Prior log was outage but muted
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "log-outage-1",
				TSCreated: nowWakeup.Add(-2 * time.Hour).UTC(),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypeGridOutage,
				Success:   false,
				Muted:     true,
			},
		}, nil).Once()
		// Now outside quiet period -> should dispatch delivered push!
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeGridOutage && !l.Muted && l.Success
		})).Return(nil).Once()

		mockEss := &mockESS{}
		mockEss.On("GetStatus", mock.Anything).Return(types.SystemStatus{
			GridUnavailable:    true,
			BatterySOC:         45.0,
			BatteryCapacityKWH: 13.6,
			HomeKW:             1.5,
		}, nil)

		var wg sync.WaitGroup
		ctxWithWg := common.CtxWithWaitGroup(context.Background(), &wg)
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowWakeup)
		srv.handleGridOutageNotifications(ctxWithWg, siteID, notifications, statusOutage, mockEss, nowWakeup, getNotifState, mockUserGetter(user))
		wg.Wait()

		mockS.AssertExpectations(t)
	})

	t.Run("RestoredMutedDuringQuietPeriod", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		nowQuiet := time.Date(2026, 9, 4, 3, 0, 0, 0, loc)
		srv := createTestNotificationServer(t, mockS, nowQuiet)

		statusRestored := statusOutage
		statusRestored.GridUnavailable = false

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				GridOutageAlert: true,
				QuietPeriods: []types.TimePeriod{
					{
						Hours: []types.UtilityHourPeriod{{HourStart: 22, HourEnd: 7}},
					},
				},
			},
		}
		// Prior log was outage
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "log-outage-2",
				TSCreated: nowQuiet.Add(-1 * time.Hour).UTC(),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypeGridOutage,
				Success:   false,
				Muted:     true,
			},
		}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeGridRestored && l.Muted && !l.Success
		})).Return(nil).Once()

		userStore := newMockUserStore()
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowQuiet)
		srv.handleGridOutageNotifications(context.Background(), siteID, notifications, statusRestored, nil, nowQuiet, getNotifState, userStore.fetcher())
		assert.Equal(t, 0, userStore.totalCalls())
		mockS.AssertExpectations(t)
	})

	t.Run("RestoredDeferredAlertSentUponWakeupWhenRecent", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		nowWakeup := time.Date(2026, 9, 4, 7, 5, 0, 0, loc)
		srv := createTestNotificationServer(t, mockS, nowWakeup)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		statusRestored := statusOutage
		statusRestored.GridUnavailable = false

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				GridOutageAlert: true,
				QuietPeriods: []types.TimePeriod{
					{
						Hours: []types.UtilityHourPeriod{{HourStart: 22, HourEnd: 7}},
					},
				},
			},
		}
		// Restored 20 minutes ago (within 1 hour)
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "log-muted-restored",
				TSCreated: nowWakeup.Add(-20 * time.Minute).UTC(),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypeGridRestored,
				Success:   false,
				Muted:     true,
			},
		}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeGridRestored && !l.Muted && l.Success
		})).Return(nil).Once()

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowWakeup)
		srv.handleGridOutageNotifications(context.Background(), siteID, notifications, statusRestored, nil, nowWakeup, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
	})

	t.Run("RestoredDeferredAlertStaleSuppressed", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		nowWakeup := time.Date(2026, 9, 4, 7, 5, 0, 0, loc)
		srv := createTestNotificationServer(t, mockS, nowWakeup)

		statusRestored := statusOutage
		statusRestored.GridUnavailable = false

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				GridOutageAlert: true,
				QuietPeriods: []types.TimePeriod{
					{
						Hours: []types.UtilityHourPeriod{{HourStart: 22, HourEnd: 7}},
					},
				},
			},
		}
		// Restored 3 hours ago (> 1 hour)
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "log-muted-restored",
				TSCreated: nowWakeup.Add(-3 * time.Hour).UTC(),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypeGridRestored,
				Success:   false,
				Muted:     true,
			},
		}, nil).Once()

		userStore := newMockUserStore()
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowWakeup)
		srv.handleGridOutageNotifications(context.Background(), siteID, notifications, statusRestored, nil, nowWakeup, getNotifState, userStore.fetcher())
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		assert.Equal(t, 0, userStore.totalCalls())
		mockS.AssertExpectations(t)
	})

	t.Run("SurvivesChildSiteContextCancel", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		srv.gridOutageDelay = 25 * time.Millisecond
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				GridOutageAlert: true,
			},
		}
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			return len(logs) == 1 && logs[0].Type == types.NotificationTypeGridOutage && logs[0].Success
		})).Return(nil).Once()

		mockEss := &mockESS{}
		mockEss.On("GetStatus", mock.MatchedBy(func(c context.Context) bool {
			return c.Err() == nil
		})).Return(types.SystemStatus{
			GridUnavailable:    true,
			BatterySOC:         65.0,
			BatteryCapacityKWH: 13.6,
			HomeKW:             1.5,
		}, nil).Once()

		var wg sync.WaitGroup
		parentCtx := common.CtxWithWaitGroup(context.Background(), &wg)
		siteCtx, cancelSite := context.WithTimeout(parentCtx, time.Second)

		getNotifState := srv.newSiteRecentNotificationsFetcher(siteCtx, siteID, nowMorning)
		srv.handleGridOutageNotifications(siteCtx, siteID, notifications, statusOutage, mockEss, nowMorning, getNotifState, mockUserGetter(user))
		cancelSite()

		wg.Wait()
		mockEss.AssertExpectations(t)
		mockS.AssertExpectations(t)
	})

	t.Run("AbortsPromptlyOnParentContextCancel", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		srv.gridOutageDelay = 5 * time.Second
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				GridOutageAlert: true,
			},
		}
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		mockEss := &mockESS{}

		outerCtx, cancelOuter := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		parentCtx := common.CtxWithWaitGroup(outerCtx, &wg)
		siteCtx, cancelSite := context.WithTimeout(parentCtx, time.Second)

		getNotifState := srv.newSiteRecentNotificationsFetcher(siteCtx, siteID, nowMorning)
		srv.handleGridOutageNotifications(siteCtx, siteID, notifications, statusOutage, mockEss, nowMorning, getNotifState, mockUserGetter(user))
		cancelSite()

		start := time.Now()
		cancelOuter()
		wg.Wait()

		assert.Less(t, time.Since(start), 500*time.Millisecond)
		mockEss.AssertNotCalled(t, "GetStatus", mock.Anything)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})
}

func TestHandlePriceSpikeNotifications(t *testing.T) {
	loc, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)

	siteID := "test-site-notif"
	nowMorning := time.Date(2026, 9, 4, 7, 10, 0, 0, loc)

	t.Run("Dispatched", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: nowMorning.AddDate(0, 0, -1), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			{TSStart: nowMorning.AddDate(0, 0, -2), DollarsPerKWH: 0.12, GridUseDollarsPerKWH: 0.05},
			{TSStart: nowMorning.AddDate(0, 0, -3), DollarsPerKWH: 0.11, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypePriceSpike && l.Flavor == "medium"
		})).Return(nil).Once()

		futurePrices := []types.Price{
			{
				TSStart:              nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.50, // Surge to $0.55/kWh
				GridUseDollarsPerKWH: 0.05,
			},
		}

		data := &dataForNotifications{
			currentPrice: types.Price{DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			futurePrices: futurePrices,
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
	})

	t.Run("SuppressedForNormalTOUMonday", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		// Routine peak price at 8 AM was always $0.35/kWh over past 5 days
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: nowMorning.Add(1*time.Hour).AddDate(0, 0, -1), DollarsPerKWH: 0.30, GridUseDollarsPerKWH: 0.05},
			{TSStart: nowMorning.Add(1*time.Hour).AddDate(0, 0, -2), DollarsPerKWH: 0.30, GridUseDollarsPerKWH: 0.05},
			{TSStart: nowMorning.Add(1*time.Hour).AddDate(0, 0, -3), DollarsPerKWH: 0.30, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()

		futurePrices := []types.Price{
			{
				TSStart:              nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.31, // $0.36 vs typical $0.35 -> difference only $0.01 < $0.15 minDelta
				GridUseDollarsPerKWH: 0.05,
			},
		}

		data := &dataForNotifications{
			currentPrice: types.Price{DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			futurePrices: futurePrices,
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("SensitivityTiers", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		userHigh := createTestPushUser(t, "user-high@test.com", testPushBaseURL+"/push/user-high")

		notifications := map[string]types.UserNotificationSettings{
			"user-low@test.com": {
				PriceSpikeAlert: "low",
			},
			"user-high@test.com": {
				PriceSpikeAlert: "high",
			},
		}
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: nowMorning.Add(1*time.Hour).AddDate(0, 0, -1), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			{TSStart: nowMorning.Add(1*time.Hour).AddDate(0, 0, -2), DollarsPerKWH: 0.12, GridUseDollarsPerKWH: 0.05},
			{TSStart: nowMorning.Add(1*time.Hour).AddDate(0, 0, -3), DollarsPerKWH: 0.11, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypePriceSpike && l.UserID == "user-high@test.com" && l.Flavor == "high"
		})).Return(nil).Once()

		futurePrices := []types.Price{
			{
				TSStart:              nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.17, // Total $0.22/kWh. Delta = $0.22 - $0.17 = $0.05 (>= high's $0.03, but < low's $0.10)
				GridUseDollarsPerKWH: 0.05,
			},
		}

		data := &dataForNotifications{
			currentPrice: types.Price{DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			futurePrices: futurePrices,
		}
		userStore := newMockUserStore(userHigh)
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, userStore.fetcher())
		assert.Equal(t, 0, userStore.callCount("user-low@test.com"))
		assert.Equal(t, 1, userStore.callCount("user-high@test.com"))
		mockS.AssertExpectations(t)
	})

	t.Run("SuppressedBelowAbsoluteFloor", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "high",
			},
		}

		// Rate increased from $0.05 to $0.17. Even though delta is big, $0.17 < $0.18 absolute floor.
		futurePrices := []types.Price{
			{
				TSStart:              nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.12,
				GridUseDollarsPerKWH: 0.05,
			},
		}

		data := &dataForNotifications{
			currentPrice: types.Price{DollarsPerKWH: 0.01, GridUseDollarsPerKWH: 0.04},
			futurePrices: futurePrices,
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, nil)
		mockS.AssertNotCalled(t, "GetPriceHistory", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("Deduplication18Hours", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: nowMorning.AddDate(0, 0, -1), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		// Sent price spike alert 4 hours ago (well within 18h window)
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "log-spike",
				TSCreated: nowMorning.Add(-4 * time.Hour).UTC(),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypePriceSpike,
				Success:   true,
			},
		}, nil).Once()

		futurePrices := []types.Price{
			{
				TSStart:              nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.60,
				GridUseDollarsPerKWH: 0.05,
			},
		}

		data := &dataForNotifications{
			currentPrice: types.Price{DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			futurePrices: futurePrices,
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("AllowedAfter18Hours", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: nowMorning.AddDate(0, 0, -1), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		// Sent price spike alert 20 hours ago (> 18h window)
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "log-spike",
				TSCreated: nowMorning.Add(-20 * time.Hour).UTC(),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypePriceSpike,
				Success:   true,
			},
		}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypePriceSpike
		})).Return(nil).Once()

		futurePrices := []types.Price{
			{
				TSStart:              nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.60,
				GridUseDollarsPerKWH: 0.05,
			},
		}

		data := &dataForNotifications{
			currentPrice: types.Price{DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			futurePrices: futurePrices,
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
	})

	t.Run("SolarCoversHomeDuringSpike", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: nowMorning.AddDate(0, 0, -1), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypePriceSpike {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		futurePrices := []types.Price{
			{
				TSStart:              nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.60,
				GridUseDollarsPerKWH: 0.05,
			},
		}

		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:       nowMorning.Add(1 * time.Hour),
					TSEnd:         nowMorning.Add(2 * time.Hour),
					SolarKWH:      5.0,
					LoadKWH:       2.0,
					GridImportKWH: 0.0,
				},
			},
		}

		data := &dataForNotifications{
			currentPrice: types.Price{DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			futurePrices: futurePrices,
			status: types.SystemStatus{
				BatteryCapacityKWH: 13.6,
				BatterySOC:         80.0,
			},
			plan: mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
		if assert.NotEmpty(t, recordedLog.Body) {
			assert.Contains(t, recordedLog.Body, "Solar is projected to cover your home usage during the spike.")
		}
	})

	t.Run("SolarUnder05KWHFallsBackToBattery", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: nowMorning.AddDate(0, 0, -1), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypePriceSpike {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		futurePrices := []types.Price{
			{
				TSStart:              nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.60,
				GridUseDollarsPerKWH: 0.05,
			},
		}

		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:       nowMorning.Add(1 * time.Hour),
					TSEnd:         nowMorning.Add(2 * time.Hour),
					SolarKWH:      0.3, // < 0.5 kWh threshold, so hasSolar should be false
					LoadKWH:       0.3,
					GridImportKWH: 0.0,
					EndSOC:        75.0,
				},
			},
		}

		data := &dataForNotifications{
			currentPrice: types.Price{DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			futurePrices: futurePrices,
			status: types.SystemStatus{
				BatteryCapacityKWH: 13.6,
				BatterySOC:         80.0,
			},
			plan: mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
		if assert.NotEmpty(t, recordedLog.Body) {
			assert.NotContains(t, recordedLog.Body, "Solar is projected to cover your home")
			assert.Contains(t, recordedLog.Body, "Battery is at 80% and projected to power your home")
		}
	})

	t.Run("NetLoadOver01KWHFallsBackToBattery", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: nowMorning.AddDate(0, 0, -1), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypePriceSpike {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		futurePrices := []types.Price{
			{
				TSStart:              nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.60,
				GridUseDollarsPerKWH: 0.05,
			},
		}

		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:       nowMorning.Add(1 * time.Hour),
					TSEnd:         nowMorning.Add(2 * time.Hour),
					SolarKWH:      2.0, // >= 0.5 kWh
					LoadKWH:       2.15,
					GridImportKWH: 0.15, // > 0.05 kWh threshold, so solar does not cover all load
					EndSOC:        75.0,
				},
			},
		}

		data := &dataForNotifications{
			currentPrice: types.Price{DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			futurePrices: futurePrices,
			status: types.SystemStatus{
				BatteryCapacityKWH: 13.6,
				BatterySOC:         80.0,
			},
			plan: mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
		if assert.NotEmpty(t, recordedLog.Body) {
			assert.NotContains(t, recordedLog.Body, "Solar is projected to cover your home")
			assert.Contains(t, recordedLog.Body, "Battery is at 80% and projected to power your home")
		}
	})

	t.Run("NetLoadUnder01KWHWithMeaningfulSolarCoversHome", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: nowMorning.AddDate(0, 0, -1), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypePriceSpike {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		futurePrices := []types.Price{
			{
				TSStart:              nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.60,
				GridUseDollarsPerKWH: 0.05,
			},
		}

		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:       nowMorning.Add(1 * time.Hour),
					TSEnd:         nowMorning.Add(2 * time.Hour),
					SolarKWH:      0.8,  // >= 0.5 kWh
					LoadKWH:       0.88, // load
					GridImportKWH: 0.0,  // <= 0.05 kWh tolerance
				},
			},
		}

		data := &dataForNotifications{
			currentPrice: types.Price{DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			futurePrices: futurePrices,
			status: types.SystemStatus{
				BatteryCapacityKWH: 13.6,
				BatterySOC:         80.0,
			},
			plan: mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
		if assert.NotEmpty(t, recordedLog.Body) {
			assert.Contains(t, recordedLog.Body, "Solar is projected to cover your home usage during the spike.")
		}
	})

	t.Run("BatteryPowersThroughSpike", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: nowMorning.AddDate(0, 0, -1), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypePriceSpike {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		futurePrices := []types.Price{
			{
				TSStart:              nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.60,
				GridUseDollarsPerKWH: 0.05,
			},
		}

		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:  nowMorning.Add(1 * time.Hour),
					TSEnd:    nowMorning.Add(2 * time.Hour),
					SolarKWH: 0.0,
					LoadKWH:  2.0,
					EndSOC:   70.0,
				},
			},
		}

		data := &dataForNotifications{
			currentPrice: types.Price{DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			futurePrices: futurePrices,
			status: types.SystemStatus{
				BatteryCapacityKWH: 13.6,
				BatterySOC:         85.0,
			},
			settings: types.Settings{
				MinBatterySOC: 20.0,
			},
			plan: mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
		if assert.NotEmpty(t, recordedLog.Body) {
			assert.Contains(t, recordedLog.Body, "Battery is at 85% and projected to power your home through the spike.")
		}
	})

	t.Run("BatteryReachesReserveDuringSpike", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: nowMorning.AddDate(0, 0, -1), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypePriceSpike {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		spikeStart := nowMorning.Add(1 * time.Hour)
		futurePrices := []types.Price{
			{
				TSStart:              spikeStart,
				DollarsPerKWH:        0.60,
				GridUseDollarsPerKWH: 0.05,
			},
		}

		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:    spikeStart,
					TSEnd:      spikeStart.Add(35 * time.Minute),
					SolarKWH:   0.0,
					LoadKWH:    3.0,
					EndSOC:     18.0,
					ReserveSOC: 20.0,
				},
			},
		}

		data := &dataForNotifications{
			currentPrice: types.Price{DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			futurePrices: futurePrices,
			status: types.SystemStatus{
				BatteryCapacityKWH: 13.6,
				BatterySOC:         35.0,
			},
			settings: types.Settings{
				MinBatterySOC: 20.0,
			},
			plan: mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
		if assert.NotEmpty(t, recordedLog.Body) {
			assert.Contains(t, recordedLog.Body, "Battery is at 35% and will supply home until ~")
		}
	})

	t.Run("ThirtyMinuteSimulationSlotsCaptured", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: nowMorning.AddDate(0, 0, -1), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypePriceSpike {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		spikeStart := nowMorning.Add(1 * time.Hour) // 7:00 AM
		futurePrices := []types.Price{
			{
				TSStart:              spikeStart,
				TSEnd:                spikeStart.Add(1 * time.Hour), // 8:00 AM
				DollarsPerKWH:        0.60,
				GridUseDollarsPerKWH: 0.05,
			},
		}

		// Two 30-minute plan periods spanning 7:00 AM - 7:30 AM and 7:30 AM - 8:00 AM
		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:       spikeStart,
					TSEnd:         spikeStart.Add(30 * time.Minute),
					DurationHours: 0.5,
					SolarKWH:      0.0,
					LoadKWH:       1.5,
					EndSOC:        30.0,
				},
				{
					TSStart:       spikeStart.Add(30 * time.Minute),
					TSEnd:         spikeStart.Add(60 * time.Minute),
					DurationHours: 0.5,
					SolarKWH:      0.0,
					LoadKWH:       1.5,
					EndSOC:        18.0, // reaches reserve during second slot
					ReserveSOC:    20.0,
				},
			},
		}

		data := &dataForNotifications{
			currentPrice: types.Price{DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			futurePrices: futurePrices,
			status: types.SystemStatus{
				BatteryCapacityKWH: 13.6,
				BatterySOC:         40.0,
			},
			settings: types.Settings{
				MinBatterySOC: 20.0,
			},
			plan: mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
		if assert.NotEmpty(t, recordedLog.Body) {
			assert.Contains(t, recordedLog.Body, "Battery is at 40% and will supply home until ~")
		}
	})

	t.Run("BatteryAlreadyAtReserve", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: nowMorning.AddDate(0, 0, -1), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypePriceSpike {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		futurePrices := []types.Price{
			{
				TSStart:              nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.60,
				GridUseDollarsPerKWH: 0.05,
			},
		}

		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:    nowMorning.Add(1 * time.Hour),
					TSEnd:      nowMorning.Add(2 * time.Hour),
					EndSOC:     20.0,
					ReserveSOC: 20.0,
				},
			},
		}

		data := &dataForNotifications{
			currentPrice: types.Price{DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			futurePrices: futurePrices,
			status: types.SystemStatus{
				BatteryCapacityKWH: 13.6,
				BatterySOC:         20.0,
			},
			settings: types.Settings{
				MinBatterySOC: 20.0,
			},
			plan: mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
		if assert.NotEmpty(t, recordedLog.Body) {
			assert.Contains(t, recordedLog.Body, "Battery is currently at 20% reserve; your home will draw from the grid during the spike.")
		}
	})

	t.Run("RealTimeCurrentPriceSpikeWithBatteryOutcome", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: nowMorning.AddDate(0, 0, -1), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			{TSStart: nowMorning.AddDate(0, 0, -2), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			{TSStart: nowMorning.AddDate(0, 0, -3), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypePriceSpike {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		// Real-time current price is spiking right now ($0.35/kWh)
		currentPrice := types.Price{
			TSStart:              nowMorning,
			TSEnd:                nowMorning.Add(1 * time.Hour),
			DollarsPerKWH:        0.30,
			GridUseDollarsPerKWH: 0.05,
		}

		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart: nowMorning,
					TSEnd:   nowMorning.Add(1 * time.Hour),
					EndSOC:  70.0,
				},
			},
		}

		data := &dataForNotifications{
			currentPrice: currentPrice,
			futurePrices: []types.Price{},
			status: types.SystemStatus{
				BatteryCapacityKWH: 13.6,
				BatterySOC:         85.0,
			},
			settings: types.Settings{
				MinBatterySOC: 20.0,
			},
			plan: mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
		if assert.NotEmpty(t, recordedLog.Body) {
			assert.Equal(t, "🚨 Price Spike: $0.35/kWh", recordedLog.Title)
			assert.Contains(t, recordedLog.Body, "Price is $0.35/kWh until 8:10 AM.")
			assert.Contains(t, recordedLog.Body, "Battery is at 85% and projected to power your home through the spike.")
			if assert.NotNil(t, recordedLog.Metadata) {
				assert.Equal(t, "0.3500", recordedLog.Metadata["price"])
				assert.Equal(t, "0.3500", recordedLog.Metadata["peakPrice"])
				assert.Equal(t, "85.0", recordedLog.Metadata["currentSOC"])
			}
		}
	})

	t.Run("ForecastHigherPeakAndDuration", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: nowMorning.AddDate(0, 0, -1), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypePriceSpike {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		currentPrice := types.Price{
			TSStart:              nowMorning,
			TSEnd:                nowMorning.Add(1 * time.Hour),
			DollarsPerKWH:        0.25,
			GridUseDollarsPerKWH: 0.05,
		}
		futurePrices := []types.Price{
			{
				TSStart:              nowMorning.Add(1 * time.Hour),
				TSEnd:                nowMorning.Add(2 * time.Hour),
				DollarsPerKWH:        0.45,
				GridUseDollarsPerKWH: 0.05,
			},
		}

		data := &dataForNotifications{
			currentPrice: currentPrice,
			futurePrices: futurePrices,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
		if assert.NotEmpty(t, recordedLog.Body) {
			assert.Equal(t, "🚨 Price Spike: $0.30/kWh (peaking at $0.50 at 8:10 AM)", recordedLog.Title)
			assert.Contains(t, recordedLog.Body, "Price is $0.30/kWh now and expected to rise to $0.50/kWh at 8:10 AM (lasting until 9:10 AM).")
			if assert.NotNil(t, recordedLog.Metadata) {
				assert.Equal(t, "0.3000", recordedLog.Metadata["price"])
				assert.Equal(t, "0.5000", recordedLog.Metadata["peakPrice"])
			}
		}
	})

	t.Run("SuppressedWithin1Hour", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: nowMorning.AddDate(0, 0, -1), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		// Sent 30 minutes ago (< 1 hour)
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "log-spike-recent",
				TSCreated: nowMorning.Add(-30 * time.Minute).UTC(),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypePriceSpike,
				Title:     "🚨 Price Spike: $0.30/kWh",
				Success:   true,
				Metadata: map[string]string{
					"price": "0.3000",
				},
			},
		}, nil).Once()

		data := &dataForNotifications{
			currentPrice: types.Price{
				TSStart:              nowMorning,
				TSEnd:                nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.30,
				GridUseDollarsPerKWH: 0.05,
			},
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("ReAlertBetween1And6HoursOnSignificantChange", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		// Baseline historical prices: 19 at $0.15, 1 at $0.30 (95th percentile is $0.30)
		var hist []types.Price
		for i := 1; i <= 19; i++ {
			hist = append(hist, types.Price{
				TSStart:              nowMorning.AddDate(0, 0, -i),
				DollarsPerKWH:        0.10,
				GridUseDollarsPerKWH: 0.05,
			})
		}
		hist = append(hist, types.Price{
			TSStart:              nowMorning.AddDate(0, 0, -20),
			DollarsPerKWH:        0.25,
			GridUseDollarsPerKWH: 0.05,
		})
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return(hist, nil).Once()
		// Previous alert was sent 2 hours ago for $0.30/kWh
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "log-spike-2h",
				TSCreated: nowMorning.Add(-2 * time.Hour).UTC(),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypePriceSpike,
				Title:     "🚨 Price Spike: $0.30/kWh",
				Success:   true,
				Metadata: map[string]string{
					"price": "0.3000",
				},
			},
		}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypePriceSpike
		})).Return(nil).Once()

		// New price is $0.45/kWh (>= $0.30 * 1.20 = $0.36, and >= 95th percentile ($0.30))
		data := &dataForNotifications{
			currentPrice: types.Price{
				TSStart:              nowMorning,
				TSEnd:                nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.40,
				GridUseDollarsPerKWH: 0.05,
			},
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
	})

	t.Run("SuppressedBetween1And6HoursIfNotSignificant", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: nowMorning.AddDate(0, 0, -1), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		// Previous alert was sent 2 hours ago for $0.30/kWh
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "log-spike-2h",
				TSCreated: nowMorning.Add(-2 * time.Hour).UTC(),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypePriceSpike,
				Title:     "🚨 Price Spike: $0.30/kWh",
				Success:   true,
				Metadata: map[string]string{
					"price": "0.3000",
				},
			},
		}, nil).Once()

		// New price is $0.32/kWh (< $0.30 * 1.20 = $0.36)
		data := &dataForNotifications{
			currentPrice: types.Price{
				TSStart:              nowMorning,
				TSEnd:                nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.27,
				GridUseDollarsPerKWH: 0.05,
			},
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("SuppressedBetween1And6HoursIfPreviouslyWarned", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: nowMorning.AddDate(0, 0, -1), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		// Previous alert already warned of peaking at $0.45/kWh
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "log-spike-2h",
				TSCreated: nowMorning.Add(-2 * time.Hour).UTC(),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypePriceSpike,
				Title:     "🚨 Price Spike: $0.25/kWh (peaking at $0.45 at 7:10 AM)",
				Success:   true,
				Metadata: map[string]string{
					"price":     "0.2500",
					"peakPrice": "0.4500",
				},
			},
		}, nil).Once()

		// Price is now $0.45/kWh (not >= $0.45 * 1.20 = $0.54)
		data := &dataForNotifications{
			currentPrice: types.Price{
				TSStart:              nowMorning,
				TSEnd:                nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.40,
				GridUseDollarsPerKWH: 0.05,
			},
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("ReAlertAfter6HoursIfPriceDroppedBelow", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		// Historical prices include an hour where price dropped back to $0.15 between alerts
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: nowMorning.AddDate(0, 0, -1), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			{TSStart: nowMorning.Add(-4 * time.Hour), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		// Previous alert was sent 8 hours ago
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "log-spike-8h",
				TSCreated: nowMorning.Add(-8 * time.Hour).UTC(),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypePriceSpike,
				Title:     "🚨 Price Spike: $0.35/kWh",
				Success:   true,
				Metadata: map[string]string{
					"price": "0.3500",
				},
			},
		}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypePriceSpike
		})).Return(nil).Once()

		// New spike of $0.35/kWh after price had dropped below
		data := &dataForNotifications{
			currentPrice: types.Price{
				TSStart:              nowMorning,
				TSEnd:                nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.30,
				GridUseDollarsPerKWH: 0.05,
			},
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
	})

	t.Run("SuppressedAfter6HoursIfPriceRemainedElevated", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		// Historical prices: baseline from previous days ($0.15), and all hours between -8h and now stayed elevated at $0.35/kWh
		var hist []types.Price
		for i := 1; i <= 10; i++ {
			hist = append(hist, types.Price{TSStart: nowMorning.AddDate(0, 0, -i), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05})
		}
		for h := 1; h < 8; h++ {
			hist = append(hist, types.Price{
				TSStart:              nowMorning.Add(-time.Duration(h) * time.Hour),
				DollarsPerKWH:        0.30,
				GridUseDollarsPerKWH: 0.05,
			})
		}
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return(hist, nil).Once()
		// Previous alert was sent 8 hours ago for $0.35/kWh
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "log-spike-8h",
				TSCreated: nowMorning.Add(-8 * time.Hour).UTC(),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypePriceSpike,
				Title:     "🚨 Price Spike: $0.35/kWh",
				Success:   true,
				Metadata: map[string]string{
					"price": "0.3500",
				},
			},
		}, nil).Once()

		// Price is still $0.35/kWh (not a >= 20% surge, and never dropped below)
		data := &dataForNotifications{
			currentPrice: types.Price{
				TSStart:              nowMorning,
				TSEnd:                nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.30,
				GridUseDollarsPerKWH: 0.05,
			},
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("HighSensitivitySuppressesIfNormalForTimeOfDay", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "high",
			},
		}

		// 90 hours at $0.15, 10 hours at $0.30 (including same hour on previous days)
		var hist []types.Price
		for i := 1; i <= 90; i++ {
			hist = append(hist, types.Price{
				TSStart:              nowMorning.Add(-time.Duration(i*2) * time.Hour),
				DollarsPerKWH:        0.10,
				GridUseDollarsPerKWH: 0.05,
			})
		}
		for i := 1; i <= 10; i++ {
			hist = append(hist, types.Price{
				TSStart:              nowMorning.AddDate(0, 0, -i),
				DollarsPerKWH:        0.25,
				GridUseDollarsPerKWH: 0.05,
			})
		}

		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return(hist, nil).Once()

		// $0.30 is in top 10% overall, but matches time-of-day baseline ($0.30), so High sensitivity suppresses it
		data := &dataForNotifications{
			currentPrice: types.Price{
				TSStart:              nowMorning,
				TSEnd:                nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.25,
				GridUseDollarsPerKWH: 0.05,
			},
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("HighSensitivityAlertsIfAboveTimeOfDay", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "high",
			},
		}

		// Baseline is $0.30 for this hour
		var hist []types.Price
		for i := 1; i <= 90; i++ {
			hist = append(hist, types.Price{
				TSStart:              nowMorning.Add(-time.Duration(i*2) * time.Hour),
				DollarsPerKWH:        0.10,
				GridUseDollarsPerKWH: 0.05,
			})
		}
		for i := 1; i <= 10; i++ {
			hist = append(hist, types.Price{
				TSStart:              nowMorning.AddDate(0, 0, -i),
				DollarsPerKWH:        0.25,
				GridUseDollarsPerKWH: 0.05,
			})
		}

		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return(hist, nil).Once()
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypePriceSpike && l.Flavor == "high"
		})).Return(nil).Once()

		// $0.34 is $0.04 above time-of-day baseline ($0.30), exceeding High sensitivity's $0.03 delta
		data := &dataForNotifications{
			currentPrice: types.Price{
				TSStart:              nowMorning,
				TSEnd:                nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.29,
				GridUseDollarsPerKWH: 0.05,
			},
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
	})

	t.Run("MediumSensitivitySuppressesIfNormalForTimeOfDay", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}

		// Same history where this time of day is consistently $0.30
		var hist []types.Price
		for i := 1; i <= 90; i++ {
			hist = append(hist, types.Price{
				TSStart:              nowMorning.Add(-time.Duration(i*2) * time.Hour),
				DollarsPerKWH:        0.10,
				GridUseDollarsPerKWH: 0.05,
			})
		}
		for i := 1; i <= 10; i++ {
			hist = append(hist, types.Price{
				TSStart:              nowMorning.AddDate(0, 0, -i),
				DollarsPerKWH:        0.25,
				GridUseDollarsPerKWH: 0.05,
			})
		}

		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return(hist, nil).Once()

		// $0.30 is in top 10% overall, but matches time-of-day baseline ($0.30), so Medium sensitivity suppresses it
		data := &dataForNotifications{
			currentPrice: types.Price{
				TSStart:              nowMorning,
				TSEnd:                nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.25,
				GridUseDollarsPerKWH: 0.05,
			},
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("MediumSensitivityAlertsIfAboveTimeOfDay", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}

		// History where this time of day is $0.20 ($0.15 + $0.05)
		var hist []types.Price
		for i := 1; i <= 20; i++ {
			hist = append(hist, types.Price{
				TSStart:              nowMorning.AddDate(0, 0, -i),
				DollarsPerKWH:        0.15,
				GridUseDollarsPerKWH: 0.05,
			})
		}

		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return(hist, nil).Once()
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypePriceSpike
		})).Return(nil).Once()

		// $0.35 surges significantly above time-of-day baseline ($0.20) by >= $0.05
		data := &dataForNotifications{
			currentPrice: types.Price{
				TSStart:              nowMorning,
				TSEnd:                nowMorning.Add(1 * time.Hour),
				DollarsPerKWH:        0.30,
				GridUseDollarsPerKWH: 0.05,
			},
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
	})

	t.Run("PriceSpikeMutedDuringQuietPeriod", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		nowQuiet := time.Date(2026, 9, 4, 1, 0, 0, 0, loc)
		srv := createTestNotificationServer(t, mockS, nowQuiet)
		userStore := newMockUserStore()

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
				QuietPeriods: []types.TimePeriod{
					{
						Hours: []types.UtilityHourPeriod{{HourStart: 22, HourEnd: 7}},
					},
				},
			},
		}

		data := &dataForNotifications{
			currentPrice: types.Price{
				TSStart:              nowQuiet,
				TSEnd:                nowQuiet.Add(1 * time.Hour),
				DollarsPerKWH:        0.40,
				GridUseDollarsPerKWH: 0.05,
			},
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowQuiet)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowQuiet, getNotifState, userStore.fetcher())
		mockS.AssertNotCalled(t, "GetPriceHistory", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertNotCalled(t, "GetNotificationLogs", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		assert.Equal(t, 0, userStore.totalCalls())
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("PriceSpikeAlertSentUponWakeup", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		nowWakeup := time.Date(2026, 9, 4, 7, 5, 0, 0, loc)
		srv := createTestNotificationServer(t, mockS, nowWakeup)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
				QuietPeriods: []types.TimePeriod{
					{
						Hours: []types.UtilityHourPeriod{{HourStart: 22, HourEnd: 7}},
					},
				},
			},
		}

		var hist []types.Price
		for i := 1; i <= 20; i++ {
			hist = append(hist, types.Price{
				TSStart:              nowWakeup.AddDate(0, 0, -i),
				DollarsPerKWH:        0.10,
				GridUseDollarsPerKWH: 0.05,
			})
		}

		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return(hist, nil).Once()
		// No delivered alert during quiet period
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		// Wakeup outside quiet period -> dispatches delivered alert!
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypePriceSpike && !l.Muted && l.Success
		})).Return(nil).Once()

		data := &dataForNotifications{
			currentPrice: types.Price{
				TSStart:              nowWakeup,
				TSEnd:                nowWakeup.Add(1 * time.Hour),
				DollarsPerKWH:        0.45,
				GridUseDollarsPerKWH: 0.05,
			},
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowWakeup)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowWakeup, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
	})

	t.Run("PriceDip_PositiveLowPriceDispatchedWithGridChargeGuidance", func(t *testing.T) {
		nowOvernight := time.Date(2026, 9, 4, 1, 10, 0, 0, loc)
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowOvernight)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		dipHour := nowOvernight.Add(50 * time.Minute) // 2:00 AM
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: dipHour.AddDate(0, 0, -1), DollarsPerKWH: 0.02, GridUseDollarsPerKWH: 0.05}, // $0.07/kWh
			{TSStart: dipHour.AddDate(0, 0, -2), DollarsPerKWH: 0.02, GridUseDollarsPerKWH: 0.05}, // $0.07/kWh
			{TSStart: dipHour.AddDate(0, 0, -3), DollarsPerKWH: 0.03, GridUseDollarsPerKWH: 0.05}, // $0.08/kWh
		}, nil).Once()
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var capturedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypePriceDip {
				capturedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		data := &dataForNotifications{
			currentPrice: types.Price{TSStart: nowOvernight.Truncate(time.Hour), DollarsPerKWH: 0.02, GridUseDollarsPerKWH: 0.05},
			futurePrices: []types.Price{
				{
					TSStart:              dipHour,
					TSEnd:                dipHour.Add(2 * time.Hour),
					DollarsPerKWH:        -0.04, // All-in $0.01/kWh (6¢ drop below $0.07 baseline)
					GridUseDollarsPerKWH: 0.05,
				},
			},
			plan: &types.Plan{
				Periods: []types.PlanPeriod{
					{
						TSStart:       dipHour,
						TSEnd:         dipHour.Add(time.Hour),
						BatteryMode:   types.BatteryModeChargeAny,
						GridImportKWH: 5.0,
					},
				},
			},
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowOvernight)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowOvernight, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
		assert.Equal(t, "🟢 Low Price Dip Ahead: $0.01/kWh at 2:00 AM", capturedLog.Title)
		assert.Contains(t, capturedLog.Body, "RateRudder is also charging your battery from the grid")
	})

	t.Run("PriceDip_GridChargeGuidanceSuppressedWhenHighHomeLoadOrNearlyFullSOC", func(t *testing.T) {
		nowOvernight := time.Date(2026, 9, 4, 1, 10, 0, 0, loc)
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowOvernight)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		dipHour := nowOvernight.Add(50 * time.Minute)
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: dipHour.AddDate(0, 0, -1), DollarsPerKWH: 0.02, GridUseDollarsPerKWH: 0.05},
			{TSStart: dipHour.AddDate(0, 0, -2), DollarsPerKWH: 0.02, GridUseDollarsPerKWH: 0.05},
			{TSStart: dipHour.AddDate(0, 0, -3), DollarsPerKWH: 0.03, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var capturedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypePriceDip {
				capturedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		// Period 1: GridImportKWH (5.0) is entirely consumed by LoadKWH (5.0), so 0 kWh charges battery.
		// Period 2: StartSOC is 96% -> 98% on a 13.6 kWh battery (0.27 kWh gain, stopping in a few minutes).
		data := &dataForNotifications{
			currentPrice: types.Price{TSStart: nowOvernight.Truncate(time.Hour), DollarsPerKWH: 0.02, GridUseDollarsPerKWH: 0.05},
			futurePrices: []types.Price{
				{
					TSStart:              dipHour,
					TSEnd:                dipHour.Add(2 * time.Hour),
					DollarsPerKWH:        -0.04,
					GridUseDollarsPerKWH: 0.05,
				},
			},
			status: types.SystemStatus{
				BatterySOC:         80.0,
				BatteryCapacityKWH: 13.6,
			},
			plan: &types.Plan{
				Periods: []types.PlanPeriod{
					{
						TSStart:       dipHour,
						TSEnd:         dipHour.Add(time.Hour),
						BatteryMode:   types.BatteryModeChargeAny,
						LoadKWH:       5.0,
						GridImportKWH: 5.0,
						StartSOC:      80.0,
						EndSOC:        80.0,
					},
					{
						TSStart:       dipHour.Add(time.Hour),
						TSEnd:         dipHour.Add(2 * time.Hour),
						BatteryMode:   types.BatteryModeChargeAny,
						LoadKWH:       0.5,
						GridImportKWH: 1.5,
						StartSOC:      96.0,
						EndSOC:        98.0,
					},
				},
			},
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowOvernight)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowOvernight, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
		assert.NotContains(t, capturedLog.Body, "RateRudder is also charging your battery from the grid")
		assert.Contains(t, capturedLog.Body, "Great time to charge your EV or run heavy appliances while electricity rates are unusually low.")
	})

	t.Run("PriceDip_NegativePriceAlertsWithRelaxedDelta", func(t *testing.T) {
		nowOvernight := time.Date(2026, 9, 4, 1, 10, 0, 0, loc)
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowOvernight)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium", // Medium normally requires $0.05 delta, but only $0.025 when negative
			},
		}
		dipHour := nowOvernight.Add(50 * time.Minute) // 2:00 AM
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: dipHour.AddDate(0, 0, -1), DollarsPerKWH: -0.03, GridUseDollarsPerKWH: 0.05}, // $0.02/kWh
			{TSStart: dipHour.AddDate(0, 0, -2), DollarsPerKWH: -0.03, GridUseDollarsPerKWH: 0.05}, // $0.02/kWh
			{TSStart: dipHour.AddDate(0, 0, -3), DollarsPerKWH: -0.02, GridUseDollarsPerKWH: 0.05}, // $0.03/kWh
		}, nil).Once()
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var capturedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypePriceDip {
				capturedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		data := &dataForNotifications{
			currentPrice: types.Price{TSStart: nowOvernight.Truncate(time.Hour), DollarsPerKWH: 0.00, GridUseDollarsPerKWH: 0.05},
			futurePrices: []types.Price{
				{
					TSStart:              dipHour,
					TSEnd:                dipHour.Add(time.Hour),
					DollarsPerKWH:        -0.06, // All-in -$0.01/kWh (3¢ drop below $0.02 baseline; passes relaxed 2.5¢ negative delta)
					GridUseDollarsPerKWH: 0.05,
				},
			},
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowOvernight)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowOvernight, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
		assert.Equal(t, "🟢 Negative Price Ahead: -$0.01/kWh at 2:00 AM", capturedLog.Title)
		assert.Contains(t, capturedLog.Body, "Great time to charge your EV or run heavy appliances while electricity rates are negative.")
	})

	t.Run("PriceDip_SuppressedWhenNegativeMultipleDaysInARow", func(t *testing.T) {
		nowOvernight := time.Date(2026, 9, 4, 1, 10, 0, 0, loc)
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowOvernight)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "high",
			},
		}
		dipHour := nowOvernight.Add(50 * time.Minute) // 2:00 AM
		// Yesterday at 2:00 AM was already -$0.02/kWh all-in, while days -2 and -3 were $0.06/kWh
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: dipHour.AddDate(0, 0, -1), DollarsPerKWH: -0.07, GridUseDollarsPerKWH: 0.05}, // -$0.02/kWh yesterday
			{TSStart: dipHour.AddDate(0, 0, -2), DollarsPerKWH: 0.01, GridUseDollarsPerKWH: 0.05},  // $0.06/kWh
			{TSStart: dipHour.AddDate(0, 0, -3), DollarsPerKWH: 0.01, GridUseDollarsPerKWH: 0.05},  // $0.06/kWh
		}, nil).Once()

		data := &dataForNotifications{
			currentPrice: types.Price{TSStart: nowOvernight.Truncate(time.Hour), DollarsPerKWH: 0.01, GridUseDollarsPerKWH: 0.05},
			futurePrices: []types.Price{
				{
					TSStart:              dipHour,
					TSEnd:                dipHour.Add(time.Hour),
					DollarsPerKWH:        -0.07, // Same -$0.02/kWh as yesterday
					GridUseDollarsPerKWH: 0.05,
				},
			},
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowOvernight)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowOvernight, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("PriceDip_SameDaySecondNegativeWindowAlertsAfterRecovery", func(t *testing.T) {
		nowAfternoon := time.Date(2026, 9, 4, 13, 10, 0, 0, loc) // 1:10 PM
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowAfternoon)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		dipHour := nowAfternoon.Add(50 * time.Minute) // 2:00 PM
		// Earlier today at 8:00 AM prices recovered to $0.08/kWh; past days at 2:00 PM were $0.10/kWh
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: time.Date(2026, 9, 4, 8, 0, 0, 0, loc), DollarsPerKWH: 0.03, GridUseDollarsPerKWH: 0.05},
			{TSStart: dipHour.AddDate(0, 0, -1), DollarsPerKWH: 0.05, GridUseDollarsPerKWH: 0.05},
			{TSStart: dipHour.AddDate(0, 0, -2), DollarsPerKWH: 0.05, GridUseDollarsPerKWH: 0.05},
			{TSStart: dipHour.AddDate(0, 0, -3), DollarsPerKWH: 0.05, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		// Previous dip alert was 11 hours ago (at 2:10 AM) for -$0.01/kWh
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "prev-dip",
				TSCreated: nowAfternoon.Add(-11 * time.Hour),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypePriceDip,
				Success:   true,
				Metadata:  map[string]string{"price": "-0.0100", "minPrice": "-0.0100"},
			},
		}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypePriceDip
		})).Return(nil).Once()

		data := &dataForNotifications{
			currentPrice: types.Price{TSStart: nowAfternoon.Truncate(time.Hour), DollarsPerKWH: 0.03, GridUseDollarsPerKWH: 0.05},
			futurePrices: []types.Price{
				{
					TSStart:              dipHour,
					TSEnd:                dipHour.Add(time.Hour),
					DollarsPerKWH:        -0.06, // -$0.01/kWh all-in at 2:00 PM
					GridUseDollarsPerKWH: 0.05,
				},
			},
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowAfternoon)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowAfternoon, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
	})

	t.Run("PriceDip_SuppressedWhenFuturePriceHigherWithinHour", func(t *testing.T) {
		nowEarlyMorning := time.Date(2026, 9, 4, 6, 7, 0, 0, loc)
		curHourStart := nowEarlyMorning.Truncate(time.Hour) // 6:00 AM
		nextHourStart := curHourStart.Add(time.Hour)        // 7:00 AM (53 minutes away)

		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowEarlyMorning)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "high",
			},
		}
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: curHourStart.AddDate(0, 0, -1), DollarsPerKWH: 0.01, GridUseDollarsPerKWH: 0.044},
			{TSStart: curHourStart.AddDate(0, 0, -2), DollarsPerKWH: 0.01, GridUseDollarsPerKWH: 0.044},
			{TSStart: curHourStart.AddDate(0, 0, -3), DollarsPerKWH: 0.01, GridUseDollarsPerKWH: 0.044},
		}, nil).Once()

		// Current hour (6:00-7:00 AM) has a brief real-time dip to $0.013/kWh,
		// but the 7:00-8:00 AM future price (within an hour) is $0.083/kWh.
		data := &dataForNotifications{
			currentPrice: types.Price{
				TSStart:              curHourStart,
				TSEnd:                nextHourStart,
				DollarsPerKWH:        -0.031,
				GridUseDollarsPerKWH: 0.044,
			},
			futurePrices: []types.Price{
				{
					TSStart:              curHourStart,
					TSEnd:                nextHourStart,
					DollarsPerKWH:        -0.031,
					GridUseDollarsPerKWH: 0.044,
				},
				{
					TSStart:              nextHourStart,
					TSEnd:                nextHourStart.Add(time.Hour),
					DollarsPerKWH:        0.039,
					GridUseDollarsPerKWH: 0.044,
				},
			},
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowEarlyMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowEarlyMorning, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("PriceDip_AlertsWhenNextHourStillNegative", func(t *testing.T) {
		nowEarlyMorning := time.Date(2026, 9, 4, 6, 7, 0, 0, loc)
		curHourStart := nowEarlyMorning.Truncate(time.Hour) // 6:00 AM
		nextHourStart := curHourStart.Add(time.Hour)        // 7:00 AM

		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowEarlyMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		// 6:00 AM baseline is $0.05, 7:00 AM baseline is -$0.03 (so -$0.04 at 7:00 AM does not meet 2.5¢ negative delta on its own)
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: curHourStart.Add(-time.Hour).AddDate(0, 0, -1), DollarsPerKWH: 0.01, GridUseDollarsPerKWH: 0.04},
			{TSStart: curHourStart.Add(-time.Hour).AddDate(0, 0, -2), DollarsPerKWH: 0.01, GridUseDollarsPerKWH: 0.04},
			{TSStart: curHourStart.Add(-time.Hour).AddDate(0, 0, -3), DollarsPerKWH: 0.01, GridUseDollarsPerKWH: 0.04},
			{TSStart: nextHourStart.Add(time.Hour).AddDate(0, 0, -1), DollarsPerKWH: -0.07, GridUseDollarsPerKWH: 0.04},
			{TSStart: nextHourStart.Add(time.Hour).AddDate(0, 0, -2), DollarsPerKWH: -0.07, GridUseDollarsPerKWH: 0.04},
			{TSStart: nextHourStart.Add(time.Hour).AddDate(0, 0, -3), DollarsPerKWH: -0.07, GridUseDollarsPerKWH: 0.04},
		}, nil).Once()
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypePriceDip
		})).Return(nil).Once()

		// Current hour is -$0.05/kWh and next hour is -$0.04/kWh (still negative, so it should still alert)
		data := &dataForNotifications{
			currentPrice: types.Price{
				TSStart:              curHourStart,
				TSEnd:                nextHourStart,
				DollarsPerKWH:        -0.09,
				GridUseDollarsPerKWH: 0.04,
			},
			futurePrices: []types.Price{
				{
					TSStart:              nextHourStart,
					TSEnd:                nextHourStart.Add(time.Hour),
					DollarsPerKWH:        -0.08,
					GridUseDollarsPerKWH: 0.04,
				},
			},
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowEarlyMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowEarlyMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
	})

	t.Run("PriceDip_AlertsWhenNegativeToSmallPositiveWithinThreshold", func(t *testing.T) {
		nowEarlyMorning := time.Date(2026, 9, 4, 6, 7, 0, 0, loc)
		curHourStart := nowEarlyMorning.Truncate(time.Hour) // 6:00 AM
		nextHourStart := curHourStart.Add(time.Hour)        // 7:00 AM

		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowEarlyMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "high",
			},
		}
		// 6:00 AM baseline is $0.05, 7:00 AM baseline is $0.02 (so $0.001 at 7:00 AM does not meet 3¢ positive delta)
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: curHourStart.Add(-time.Hour).AddDate(0, 0, -1), DollarsPerKWH: 0.01, GridUseDollarsPerKWH: 0.04},
			{TSStart: curHourStart.Add(-time.Hour).AddDate(0, 0, -2), DollarsPerKWH: 0.01, GridUseDollarsPerKWH: 0.04},
			{TSStart: curHourStart.Add(-time.Hour).AddDate(0, 0, -3), DollarsPerKWH: 0.01, GridUseDollarsPerKWH: 0.04},
			{TSStart: nextHourStart.Add(time.Hour).AddDate(0, 0, -1), DollarsPerKWH: -0.02, GridUseDollarsPerKWH: 0.04},
			{TSStart: nextHourStart.Add(time.Hour).AddDate(0, 0, -2), DollarsPerKWH: -0.02, GridUseDollarsPerKWH: 0.04},
			{TSStart: nextHourStart.Add(time.Hour).AddDate(0, 0, -3), DollarsPerKWH: -0.02, GridUseDollarsPerKWH: 0.04},
		}, nil).Once()
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypePriceDip
		})).Return(nil).Once()

		// Current hour is -$0.001/kWh and next hour is $0.001/kWh (difference is $0.002 <= $0.011, so it should still alert)
		data := &dataForNotifications{
			currentPrice: types.Price{
				TSStart:              curHourStart,
				TSEnd:                nextHourStart,
				DollarsPerKWH:        -0.041,
				GridUseDollarsPerKWH: 0.04,
			},
			futurePrices: []types.Price{
				{
					TSStart:              nextHourStart,
					TSEnd:                nextHourStart.Add(time.Hour),
					DollarsPerKWH:        -0.039,
					GridUseDollarsPerKWH: 0.04,
				},
			},
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowEarlyMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowEarlyMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
	})

	t.Run("PriceDip_SuppressedWhenNegativeToPositiveAboveThreshold", func(t *testing.T) {
		nowEarlyMorning := time.Date(2026, 9, 4, 6, 7, 0, 0, loc)
		curHourStart := nowEarlyMorning.Truncate(time.Hour) // 6:00 AM
		nextHourStart := curHourStart.Add(time.Hour)        // 7:00 AM

		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowEarlyMorning)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "high",
			},
		}
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: curHourStart.AddDate(0, 0, -1), DollarsPerKWH: 0.01, GridUseDollarsPerKWH: 0.04},
			{TSStart: curHourStart.AddDate(0, 0, -2), DollarsPerKWH: 0.01, GridUseDollarsPerKWH: 0.04},
			{TSStart: curHourStart.AddDate(0, 0, -3), DollarsPerKWH: 0.01, GridUseDollarsPerKWH: 0.04},
		}, nil).Once()

		// Current hour is -$0.005/kWh and next hour is $0.025/kWh (positive and difference is $0.030 > $0.011, so suppress)
		data := &dataForNotifications{
			currentPrice: types.Price{
				TSStart:              curHourStart,
				TSEnd:                nextHourStart,
				DollarsPerKWH:        -0.045,
				GridUseDollarsPerKWH: 0.04,
			},
			futurePrices: []types.Price{
				{
					TSStart:              nextHourStart,
					TSEnd:                nextHourStart.Add(time.Hour),
					DollarsPerKWH:        -0.015,
					GridUseDollarsPerKWH: 0.04,
				},
			},
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowEarlyMorning)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowEarlyMorning, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("SuppressedForWeekdayTOULastPeakHourAfterWeekend", func(t *testing.T) {
		eastLoc, err := time.LoadLocation("America/New_York")
		require.NoError(t, err)

		// Tuesday 2026-11-17 at 7:03 PM EST (the final hour of 12 PM - 8 PM weekday On-Peak)
		nowTueEvening := time.Date(2026, 11, 17, 19, 3, 0, 0, eastLoc)
		curHourStart := time.Date(2026, 11, 17, 19, 0, 0, 0, eastLoc)
		nextHourStart := curHourStart.Add(time.Hour) // 8:00 PM Off-Peak

		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowTueEvening)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}

		// Build 8 days of TOU history:
		// Weekdays 12:00-20:00 = $0.30/kWh, other hours & all weekend (Sat/Sun) = $0.21/kWh.
		todayStart := time.Date(2026, 11, 17, 0, 0, 0, 0, eastLoc)
		var allStoredPrices []types.Price
		for d := 8; d >= 0; d-- {
			dayStart := todayStart.AddDate(0, 0, -d)
			isWeekend := dayStart.Weekday() == time.Saturday || dayStart.Weekday() == time.Sunday
			for hr := 0; hr < 24; hr++ {
				st := dayStart.Add(time.Duration(hr) * time.Hour)
				rate := 0.20754
				if !isWeekend && hr >= 12 && hr < 20 {
					rate = 0.29982
				}
				allStoredPrices = append(allStoredPrices, types.Price{
					Provider:      "tou",
					TSStart:       st,
					TSEnd:         st.Add(time.Hour),
					DollarsPerKWH: rate,
				})
			}
		}

		expectedStartHist := todayStart.AddDate(0, 0, -7).UTC()
		expectedEndHist := nowTueEvening.UTC()

		var filteredPrices []types.Price
		for _, p := range allStoredPrices {
			if !p.TSStart.Before(expectedStartHist) && p.TSStart.Before(expectedEndHist) {
				filteredPrices = append(filteredPrices, p)
			}
		}
		mockS.On("GetPriceHistory", mock.Anything, siteID, expectedStartHist, expectedEndHist).Return(filteredPrices, nil).Once()

		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:    nowTueEvening,
				TimeLocation: "America/New_York",
				BatterySOC:   35.0,
			},
			currentPrice: types.Price{
				Provider:      "tou",
				TSStart:       curHourStart,
				TSEnd:         nextHourStart,
				DollarsPerKWH: 0.29982,
			},
			futurePrices: []types.Price{
				{
					Provider:      "tou",
					TSStart:       nextHourStart,
					TSEnd:         nextHourStart.Add(time.Hour),
					DollarsPerKWH: 0.20754,
				},
			},
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowTueEvening)
		srv.handlePriceSpikeNotifications(context.Background(), siteID, notifications, data, nowTueEvening, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("CurrentSpikeResolvesUtilityPeriodNameReserveSOC", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		curHourStart := nowMorning.Truncate(time.Hour)
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: curHourStart.AddDate(0, 0, -1), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			{TSStart: curHourStart.AddDate(0, 0, -2), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			{TSStart: curHourStart.AddDate(0, 0, -3), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypePriceSpike {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		currentPrice := types.Price{
			Provider:             "tou",
			PeriodName:           "Peak",
			TSStart:              curHourStart,
			TSEnd:                curHourStart.Add(time.Hour),
			DollarsPerKWH:        0.55,
			GridUseDollarsPerKWH: 0.05,
		}

		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart: curHourStart,
					TSEnd:   curHourStart.Add(time.Hour),
					EndSOC:  45.0,
				},
			},
		}

		data := &dataForNotifications{
			currentPrice: currentPrice,
			status: types.SystemStatus{
				BatteryCapacityKWH: 13.6,
				BatterySOC:         45.0,
			},
			settings: types.Settings{
				MinBatterySOC: 20.0,
				MinBatterySOCPeriods: []types.MinBatterySOCPeriod{
					{UtilityPeriodName: "Off-Peak", MinBatterySOC: 20.0},
					{UtilityPeriodName: "Peak", MinBatterySOC: 50.0},
				},
			},
			plan: mockPlan,
		}

		var errLogBuf bytes.Buffer
		ctx := log.With(context.Background(), slog.New(slog.NewJSONHandler(&errLogBuf, &slog.HandlerOptions{
			Level: slog.LevelError,
		})))

		getNotifState := srv.newSiteRecentNotificationsFetcher(ctx, siteID, nowMorning)
		srv.handlePriceSpikeNotifications(ctx, siteID, notifications, data, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
		assert.Empty(t, errLogBuf.String())
		if assert.NotEmpty(t, recordedLog.Body) {
			assert.Contains(t, recordedLog.Body, "Battery is currently at 45% reserve; your home will draw from the grid during the spike.")
		}
	})

	t.Run("FutureSpikeResolvesUtilityPeriodNameReserveSOC", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				PriceSpikeAlert: "medium",
			},
		}
		curHourStart := nowMorning.Truncate(time.Hour)
		spikeStart := curHourStart.Add(time.Hour) // 8:00 AM
		mockS.On("GetPriceHistory", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.Price{
			{TSStart: spikeStart.AddDate(0, 0, -1), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			{TSStart: spikeStart.AddDate(0, 0, -2), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
			{TSStart: spikeStart.AddDate(0, 0, -3), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05},
		}, nil).Once()
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypePriceSpike {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		futurePrices := []types.Price{
			{
				Provider:             "tou",
				PeriodName:           "Peak",
				TSStart:              spikeStart,
				TSEnd:                spikeStart.Add(2 * time.Hour),
				DollarsPerKWH:        0.60,
				GridUseDollarsPerKWH: 0.05,
			},
		}

		// PlanPeriod.ReserveSOC is unset (0), so priceSpikeGuidance relies on reserveSOC from GetMinBatterySOC.
		// EndSOC reaches the matched "Peak" reserve (35%), whereas default MinBatterySOC is 15%.
		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:  spikeStart,
					TSEnd:    spikeStart.Add(time.Hour), // 9:00 AM
					SolarKWH: 0.0,
					LoadKWH:  2.5,
					EndSOC:   35.0,
				},
				{
					TSStart:  spikeStart.Add(time.Hour),
					TSEnd:    spikeStart.Add(2 * time.Hour),
					SolarKWH: 0.0,
					LoadKWH:  2.5,
					EndSOC:   35.0,
				},
			},
		}

		data := &dataForNotifications{
			currentPrice: types.Price{
				Provider:             "tou",
				PeriodName:           "Off-Peak",
				TSStart:              curHourStart,
				TSEnd:                spikeStart,
				DollarsPerKWH:        0.10,
				GridUseDollarsPerKWH: 0.05,
			},
			futurePrices: futurePrices,
			status: types.SystemStatus{
				BatteryCapacityKWH: 13.6,
				BatterySOC:         55.0,
			},
			settings: types.Settings{
				MinBatterySOC: 15.0,
				MinBatterySOCPeriods: []types.MinBatterySOCPeriod{
					{UtilityPeriodName: "Off-Peak", MinBatterySOC: 15.0},
					{UtilityPeriodName: "Peak", MinBatterySOC: 35.0},
				},
			},
			plan: mockPlan,
		}

		var errLogBuf bytes.Buffer
		ctx := log.With(context.Background(), slog.New(slog.NewJSONHandler(&errLogBuf, &slog.HandlerOptions{
			Level: slog.LevelError,
		})))

		getNotifState := srv.newSiteRecentNotificationsFetcher(ctx, siteID, nowMorning)
		srv.handlePriceSpikeNotifications(ctx, siteID, notifications, data, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
		assert.Empty(t, errLogBuf.String())
		if assert.NotEmpty(t, recordedLog.Body) {
			assert.Contains(t, recordedLog.Body, "Battery is at 55% and will supply home until ~9:00 AM.")
		}
	})
}

func TestHandleSolarUnderproductionNotifications(t *testing.T) {
	loc, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)

	siteID := "test-site-notif"
	nowMorning := time.Date(2026, 9, 4, 7, 10, 0, 0, loc)
	nowMidday := time.Date(2026, 9, 4, 12, 10, 0, 0, loc)

	statusMid := types.SystemStatus{
		Timestamp:          nowMidday,
		BatterySOC:         75.0,
		BatteryCapacityKWH: 13.6,
		GridUnavailable:    false,
		SolarKW:            1.0,
		HomeKW:             1.0,
	}

	settings := types.Settings{
		SolarBellCurveMultiplier: 1.0,
	}

	t.Run("SignificantDrop", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMidday)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				SolarUnderproductionAlert: "medium",
			},
		}
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeSolarUnderproduction && l.Flavor == "medium"
		})).Return(nil).Once()

		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:       nowMidday.Truncate(time.Hour),
					TSEnd:         nowMidday.Truncate(time.Hour).Add(time.Hour),
					DurationHours: 1.0,
					SolarKWH:      4.5,
				},
			},
		}
		data := &dataForNotifications{
			status:   statusMid,
			settings: settings,
			plan:     mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMidday)
		srv.handleSolarUnderproductionNotifications(context.Background(), siteID, notifications, data, nowMidday, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
	})

	t.Run("SuppressedDawnDusk", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning) // 7:10 AM (< 11 AM)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				SolarUnderproductionAlert: "medium",
			},
		}

		statusMorning := statusMid
		statusMorning.Timestamp = nowMorning
		data := &dataForNotifications{
			status:   statusMorning,
			settings: settings,
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handleSolarUnderproductionNotifications(context.Background(), siteID, notifications, data, nowMorning, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("SuppressedLowForecast", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMidday)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				SolarUnderproductionAlert: "medium",
			},
		}

		// Forecast only 1.5 kW (< 2.0 kW min forecast)
		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:       nowMidday.Truncate(time.Hour),
					TSEnd:         nowMidday.Truncate(time.Hour).Add(time.Hour),
					DurationHours: 1.0,
					SolarKWH:      1.5,
				},
			},
		}
		data := &dataForNotifications{
			status:   statusMid,
			settings: settings,
			plan:     mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMidday)
		srv.handleSolarUnderproductionNotifications(context.Background(), siteID, notifications, data, nowMidday, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("SuppressedStormAlarms", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMidday)

		statusStorm := statusMid
		statusStorm.Storms = []types.Storm{{Description: "Severe Thunderstorm"}}

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				SolarUnderproductionAlert: "medium",
			},
		}
		data := &dataForNotifications{
			status:   statusStorm,
			settings: settings,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMidday)
		srv.handleSolarUnderproductionNotifications(context.Background(), siteID, notifications, data, nowMidday, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("SuppressedActiveAlarms", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMidday)

		statusAlarm := statusMid
		statusAlarm.Alarms = []types.SystemAlarm{{Code: "501", Description: "Grid sync lost"}}

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				SolarUnderproductionAlert: "medium",
			},
		}
		data := &dataForNotifications{
			status:   statusAlarm,
			settings: settings,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMidday)
		srv.handleSolarUnderproductionNotifications(context.Background(), siteID, notifications, data, nowMidday, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("SuppressedMinorVariance", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMidday)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				SolarUnderproductionAlert: "medium",
			},
		}

		// Forecast 4.0 kW, actual 3.5 kW (87.5% - well above 30% medium threshold)
		statusNormal := statusMid
		statusNormal.SolarKW = 3.5
		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:       nowMidday.Truncate(time.Hour),
					TSEnd:         nowMidday.Truncate(time.Hour).Add(time.Hour),
					DurationHours: 1.0,
					SolarKWH:      4.0,
				},
			},
		}
		data := &dataForNotifications{
			status:   statusNormal,
			settings: settings,
			plan:     mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMidday)
		srv.handleSolarUnderproductionNotifications(context.Background(), siteID, notifications, data, nowMidday, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("DailyDeduplication", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMidday)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				SolarUnderproductionAlert: "medium",
			},
		}
		// Already sent earlier today
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "log-solar",
				TSCreated: time.Date(2026, 9, 4, 11, 0, 0, 0, loc).UTC(),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypeSolarUnderproduction,
				Success:   true,
			},
		}, nil).Once()

		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:       nowMidday.Truncate(time.Hour),
					TSEnd:         nowMidday.Truncate(time.Hour).Add(time.Hour),
					DurationHours: 1.0,
					SolarKWH:      4.0,
				},
			},
		}
		data := &dataForNotifications{
			status:   statusMid,
			settings: settings,
			plan:     mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMidday)
		srv.handleSolarUnderproductionNotifications(context.Background(), siteID, notifications, data, nowMidday, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("SensitivityLevels", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMidday)
		userHigh := createTestPushUser(t, "user-high@test.com", testPushBaseURL+"/push/user-high")
		userStore := newMockUserStore(userHigh)

		statusSensitivity := statusMid
		// Forecast 6.0 kW, actual 2.5 kW. Deficit = 3.5 kW >= 2.5 kW.
		// "low" ratio is 0.15: 2.5 is NOT < 0.9 kW -> suppressed for low.
		// "high" ratio is 0.50: 2.5 < 3.0 kW -> triggers for high!
		statusSensitivity.SolarKW = 2.5

		notifications := map[string]types.UserNotificationSettings{
			"user-high@test.com": {
				SolarUnderproductionAlert: "high",
			},
			"user-low@test.com": {
				SolarUnderproductionAlert: "low",
			},
		}
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeSolarUnderproduction && l.UserID == "user-high@test.com" && l.Flavor == "high"
		})).Return(nil).Once()

		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:       nowMidday.Truncate(time.Hour),
					TSEnd:         nowMidday.Truncate(time.Hour).Add(time.Hour),
					DurationHours: 1.0,
					SolarKWH:      6.0,
				},
			},
		}
		data := &dataForNotifications{
			status:   statusSensitivity,
			settings: settings,
			plan:     mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMidday)
		srv.handleSolarUnderproductionNotifications(context.Background(), siteID, notifications, data, nowMidday, getNotifState, userStore.fetcher())
		assert.Equal(t, 1, userStore.callCount("user-high@test.com"))
		assert.Equal(t, 0, userStore.callCount("user-low@test.com"))
		mockS.AssertExpectations(t)

		// Severe shortfall: Forecast 6.0 kW, actual 0.5 kW (< 15% = 0.9 kW) -> triggers for low as well!
		mockS2 := &storagemock.MockDatabase{}
		srv2 := createTestNotificationServer(t, mockS2, nowMidday)
		userLow := createTestPushUser(t, "user-low@test.com", testPushBaseURL+"/push/user-low")
		userStore2 := newMockUserStore(userLow)
		statusSevere := statusMid
		statusSevere.SolarKW = 0.5
		notificationsLowOnly := map[string]types.UserNotificationSettings{
			"user-low@test.com": {
				SolarUnderproductionAlert: "low",
			},
		}
		mockS2.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS2.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeSolarUnderproduction && l.UserID == "user-low@test.com" && l.Flavor == "low"
		})).Return(nil).Once()
		dataSevere := &dataForNotifications{
			status:   statusSevere,
			settings: settings,
			plan:     mockPlan,
		}
		getNotifState2 := srv2.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMidday)
		srv2.handleSolarUnderproductionNotifications(context.Background(), siteID, notificationsLowOnly, dataSevere, nowMidday, getNotifState2, userStore2.fetcher())
		assert.Equal(t, 1, userStore2.callCount("user-low@test.com"))
		mockS2.AssertExpectations(t)
	})

	t.Run("SuppressedOvercastWeather", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMidday)

		statusOvercast := statusMid
		statusOvercast.SolarKW = 0.5

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				SolarUnderproductionAlert: "medium",
			},
		}

		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:       nowMidday.Truncate(time.Hour),
					TSEnd:         nowMidday.Truncate(time.Hour).Add(time.Hour),
					DurationHours: 1.0,
					SolarKWH:      4.0,
				},
			},
		}
		weatherHistory := []types.Weather{
			{
				TSDayStart: nowMidday.Truncate(24 * time.Hour),
				ForecastHours: []types.HourlyWeather{
					{
						TSHourStart:       nowMidday.Truncate(time.Hour),
						CloudCoverPercent: 85.0, // >= 60.0% overcast threshold
					},
				},
			},
		}
		data := &dataForNotifications{
			status:         statusOvercast,
			settings:       settings,
			weatherHistory: weatherHistory,
			plan:           mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMidday)
		srv.handleSolarUnderproductionNotifications(context.Background(), siteID, notifications, data, nowMidday, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("MutedDuringQuietPeriod", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMidday)
		userStore := newMockUserStore()

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				SolarUnderproductionAlert: "medium",
				QuietPeriods: []types.TimePeriod{
					{
						Hours: []types.UtilityHourPeriod{{HourStart: 11, HourEnd: 15}},
					},
				},
			},
		}
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeSolarUnderproduction && l.Muted && !l.Success
		})).Return(nil).Once()

		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:       nowMidday.Truncate(time.Hour),
					TSEnd:         nowMidday.Truncate(time.Hour).Add(time.Hour),
					DurationHours: 1.0,
					SolarKWH:      4.5,
				},
			},
		}
		data := &dataForNotifications{
			status:   statusMid,
			settings: settings,
			plan:     mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMidday)
		srv.handleSolarUnderproductionNotifications(context.Background(), siteID, notifications, data, nowMidday, getNotifState, userStore.fetcher())
		assert.Equal(t, 0, userStore.totalCalls())
		mockS.AssertExpectations(t)
	})

	t.Run("WakeupAfterQuietPeriod", func(t *testing.T) {
		nowWakeup := time.Date(2026, 9, 4, 14, 10, 0, 0, loc) // quiet period 11-14 has ended
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowWakeup)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")
		userStore := newMockUserStore(user)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				SolarUnderproductionAlert: "medium",
				QuietPeriods: []types.TimePeriod{
					{
						Hours: []types.UtilityHourPeriod{{HourStart: 11, HourEnd: 14}},
					},
				},
			},
		}
		// Earlier muted log during quiet period must NOT block wakeup alert
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "log-solar-muted",
				TSCreated: time.Date(2026, 9, 4, 12, 30, 0, 0, loc).UTC(),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypeSolarUnderproduction,
				Success:   false,
				Muted:     true,
			},
		}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeSolarUnderproduction && l.Success && !l.Muted && l.UserID == "user1@test.com"
		})).Return(nil).Once()

		statusWakeup := statusMid
		statusWakeup.Timestamp = nowWakeup
		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:       nowWakeup.Truncate(time.Hour),
					TSEnd:         nowWakeup.Truncate(time.Hour).Add(time.Hour),
					DurationHours: 1.0,
					SolarKWH:      4.5,
				},
			},
		}
		data := &dataForNotifications{
			status:   statusWakeup,
			settings: settings,
			plan:     mockPlan,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowWakeup)
		srv.handleSolarUnderproductionNotifications(context.Background(), siteID, notifications, data, nowWakeup, getNotifState, userStore.fetcher())
		assert.Equal(t, 1, userStore.callCount("user1@test.com"))
		mockS.AssertExpectations(t)
	})
}

func TestHandleVPPDispatchNotifications(t *testing.T) {
	loc, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)

	siteID := "test-site-notif"
	nowMorning := time.Date(2026, 9, 4, 7, 10, 0, 0, loc)

	statusVPP := types.SystemStatus{
		Timestamp:          nowMorning,
		BatterySOC:         75.0,
		BatteryCapacityKWH: 13.6,
		GridUnavailable:    false,
		SolarKW:            1.2,
		HomeKW:             1.0,
		VPPActive:          true,
	}

	t.Run("UnplannedVPPDispatch", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				VPPDispatchAlert: true,
			},
		}
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeVPPDispatch
		})).Return(nil).Once()

		vppInfo := types.UtilityVPPInfo{}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handleVPPDispatchNotifications(context.Background(), siteID, notifications, statusVPP, vppInfo, nowMorning, getNotifState, mockUserGetter(user))
		mockS.AssertExpectations(t)
	})

	t.Run("ScheduledVPPDispatchSuppressed", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				VPPDispatchAlert: true,
			},
		}

		// Scheduled mandatory window covers nowMorning
		vppInfo := types.UtilityVPPInfo{
			Mandatory: []types.UtilityVPPPeriod{
				{
					TimePeriod: types.TimePeriod{
						Start: nowMorning.Add(-15 * time.Minute),
						End:   nowMorning.Add(45 * time.Minute),
					},
				},
			},
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handleVPPDispatchNotifications(context.Background(), siteID, notifications, statusVPP, vppInfo, nowMorning, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("ScheduledVPPEventsSuppressed", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)

		statusScheduled := statusVPP
		statusScheduled.VPPEvents = []types.VPPEvent{
			{
				Description: "California DSGS",
				TSStart:     nowMorning.Add(-30 * time.Minute),
				TSEnd:       nowMorning.Add(90 * time.Minute),
			},
		}

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				VPPDispatchAlert: true,
			},
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handleVPPDispatchNotifications(context.Background(), siteID, notifications, statusScheduled, types.UtilityVPPInfo{}, nowMorning, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("VPPDispatchDeduplication5Hours", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				VPPDispatchAlert: true,
			},
		}
		// Sent 2 hours ago
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "log-vpp",
				TSCreated: nowMorning.Add(-2 * time.Hour).UTC(),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypeVPPDispatch,
				Success:   true,
			},
		}, nil).Once()

		vppInfo := types.UtilityVPPInfo{}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowMorning)
		srv.handleVPPDispatchNotifications(context.Background(), siteID, notifications, statusVPP, vppInfo, nowMorning, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("MutedDuringQuietPeriod", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		nowQuiet := time.Date(2026, 9, 4, 2, 0, 0, 0, loc)
		srv := createTestNotificationServer(t, mockS, nowQuiet)
		userStore := newMockUserStore()

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				VPPDispatchAlert: true,
				QuietPeriods: []types.TimePeriod{
					{
						Hours: []types.UtilityHourPeriod{{HourStart: 22, HourEnd: 7}},
					},
				},
			},
		}
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeVPPDispatch && l.Muted && !l.Success
		})).Return(nil).Once()

		vppInfo := types.UtilityVPPInfo{}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowQuiet)
		srv.handleVPPDispatchNotifications(context.Background(), siteID, notifications, statusVPP, vppInfo, nowQuiet, getNotifState, userStore.fetcher())
		assert.Equal(t, 0, userStore.totalCalls())
		mockS.AssertExpectations(t)
	})

	t.Run("WakeupAfterQuietPeriod", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		nowWakeup := time.Date(2026, 9, 4, 7, 10, 0, 0, loc) // quiet period 22-7 has ended
		srv := createTestNotificationServer(t, mockS, nowWakeup)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")
		userStore := newMockUserStore(user)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				VPPDispatchAlert: true,
				QuietPeriods: []types.TimePeriod{
					{
						Hours: []types.UtilityHourPeriod{{HourStart: 22, HourEnd: 7}},
					},
				},
			},
		}
		// Earlier muted log within deduplication window must NOT block wakeup alert
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "log-vpp-muted",
				TSCreated: nowWakeup.Add(-1 * time.Hour).UTC(),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypeVPPDispatch,
				Success:   false,
				Muted:     true,
			},
		}, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeVPPDispatch && l.Success && !l.Muted && l.UserID == "user1@test.com"
		})).Return(nil).Once()

		vppInfo := types.UtilityVPPInfo{}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowWakeup)
		srv.handleVPPDispatchNotifications(context.Background(), siteID, notifications, statusVPP, vppInfo, nowWakeup, getNotifState, userStore.fetcher())
		assert.Equal(t, 1, userStore.callCount("user1@test.com"))
		mockS.AssertExpectations(t)
	})
}

func TestHandleNotifications(t *testing.T) {
	loc, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)

	siteID := "test-site-notif"
	nowMorning := time.Date(2026, 9, 4, 7, 10, 0, 0, loc)

	statusMorning := types.SystemStatus{
		Timestamp:          nowMorning,
		BatterySOC:         75.0,
		BatteryCapacityKWH: 13.6,
		GridUnavailable:    false,
		SolarKW:            1.2,
		HomeKW:             1.0,
	}

	settings := types.Settings{
		SolarBellCurveMultiplier: 1.0,
	}

	mockEnergyHistory := []types.DailyEnergyStats{
		{
			TSDayStart: nowMorning.AddDate(0, 0, -3),
			Hourly: []types.EnergyStats{
				{TSHourStart: nowMorning.AddDate(0, 0, -3), SolarKWH: 25.0},
			},
		},
		{
			TSDayStart: nowMorning.AddDate(0, 0, -2),
			Hourly: []types.EnergyStats{
				{TSHourStart: nowMorning.AddDate(0, 0, -2), SolarKWH: 28.0},
			},
		},
		{
			TSDayStart: nowMorning.AddDate(0, 0, -1),
			Hourly: []types.EnergyStats{
				{TSHourStart: nowMorning.AddDate(0, 0, -1), SolarKWH: 24.0},
			},
		},
	}

	ctx := ffNotifications.With(context.Background(), true)

	t.Run("DispatchesDueNotifications", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				MorningSummaryEnabled: true,
				MorningSummaryHour:    7,
				MorningSummaryFlavor:  "metrics_heavy",
			},
		}
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()
		mockS.On("GetUser", mock.Anything, "user1@test.com").Return(user, nil).Once()
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			return l.Type == types.NotificationTypeMorningSummary && l.Flavor == "metrics_heavy"
		})).Return(nil).Once()

		notifSettings := settings
		notifSettings.Notifications = notifications
		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:  nowMorning,
					TSEnd:    nowMorning.Add(time.Hour),
					SolarKWH: 20.0,
					EndSOC:   75.0,
				},
			},
		}
		data := &dataForNotifications{
			settings:      notifSettings,
			status:        statusMorning,
			energyHistory: mockEnergyHistory,
			plan:          mockPlan,
		}
		srv.handleNotifications(ctx, siteID, data)
		mockS.AssertExpectations(t)
	})

	t.Run("FeatureFlagDisabledSuppressesNotifications", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)

		notifSettings := settings
		notifSettings.Notifications = map[string]types.UserNotificationSettings{
			"user1@test.com": {
				MorningSummaryEnabled: true,
				MorningSummaryHour:    7,
				MorningSummaryFlavor:  "metrics_heavy",
			},
		}
		mockPlan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:  nowMorning,
					TSEnd:    nowMorning.Add(time.Hour),
					SolarKWH: 20.0,
					EndSOC:   75.0,
				},
			},
		}
		data := &dataForNotifications{
			settings:      notifSettings,
			status:        statusMorning,
			energyHistory: mockEnergyHistory,
			plan:          mockPlan,
		}
		srv.handleNotifications(context.Background(), siteID, data)
		mockS.AssertNotCalled(t, "GetNotificationLogs", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("MissingPlanSuppressesForecastNotifications", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)

		notifSettings := settings
		notifSettings.Notifications = map[string]types.UserNotificationSettings{
			"user1@test.com": {
				MorningSummaryEnabled: true,
				MorningSummaryHour:    7,
				MorningSummaryFlavor:  "metrics_heavy",
			},
		}
		data := &dataForNotifications{
			settings:      notifSettings,
			status:        statusMorning,
			energyHistory: mockEnergyHistory,
			plan:          nil,
		}
		srv.handleNotifications(ctx, siteID, data)
		mockS.AssertNotCalled(t, "GetNotificationLogs", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("MissingPlanStillDeliversVPPAndOutageAlertsWithZeroErrors", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifSettings := settings
		notifSettings.Notifications = map[string]types.UserNotificationSettings{
			"user1@test.com": {
				MorningSummaryEnabled: true,
				MorningSummaryHour:    7,
				MorningSummaryFlavor:  "metrics_heavy",
				GridOutageAlert:       true,
				VPPDispatchAlert:      true,
			},
		}

		// Prior outage log -> grid is now online while VPPActive holds and plan is nil!
		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{
			{
				ID:        "prior-outage-vpp",
				TSCreated: nowMorning.Add(-15 * time.Minute).UTC(),
				UserID:    "user1@test.com",
				Type:      types.NotificationTypeGridOutage,
				Success:   true,
			},
		}, nil).Once()
		mockS.On("GetUser", mock.Anything, "user1@test.com").Return(user, nil).Once()

		var mu sync.Mutex
		var appended []types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			return len(logs) == 1
		})).Run(func(args mock.Arguments) {
			logs := args.Get(2).([]types.NotificationLog)
			mu.Lock()
			appended = append(appended, logs...)
			mu.Unlock()
		}).Return(nil).Twice()

		vppStatus := statusMorning
		vppStatus.VPPActive = true
		vppStatus.GridUnavailable = false
		vppStatus.BatteryKW = 5.0

		logCtx, logBuf := captureDebugJSONLogs(ctx)
		data := &dataForNotifications{
			settings:      notifSettings,
			status:        vppStatus,
			energyHistory: mockEnergyHistory,
			plan:          nil,
		}
		srv.handleNotifications(logCtx, siteID, data)

		mockS.AssertExpectations(t)
		assert.NotContains(t, logBuf.String(), `"level":"ERROR"`)
		require.Len(t, appended, 2)
		assert.NotEqual(t, appended[0].ID, appended[1].ID, "concurrent GridRestored and VPPDispatch alerts must have distinct log IDs")
		gotTypes := []string{appended[0].Type, appended[1].Type}
		assert.Contains(t, gotTypes, types.NotificationTypeGridRestored)
		assert.Contains(t, gotTypes, types.NotificationTypeVPPDispatch)
	})

	t.Run("NotificationsDisabled", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		disabledSrv := &Server{
			storage: mockS,
			nowFunc: func() time.Time { return nowMorning },
		}

		data := &dataForNotifications{
			settings: settings,
			status:   statusMorning,
		}
		disabledSrv.handleNotifications(ctx, siteID, data)
		mockS.AssertNotCalled(t, "GetSite", mock.Anything, mock.Anything)
	})

	t.Run("NoSiteNotifications", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)

		data := &dataForNotifications{
			settings: settings,
			status:   statusMorning,
		}
		srv.handleNotifications(ctx, siteID, data)
		mockS.AssertNotCalled(t, "GetNotificationLogs", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("LazyNotificationLookupZeroReadsWhenNoConditions", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)

		notifSettings := settings
		notifSettings.Notifications = map[string]types.UserNotificationSettings{
			"user1@test.com": {
				MorningSummaryEnabled:     false,
				EveningSummaryEnabled:     false,
				GridOutageAlert:           false,
				PriceSpikeAlert:           "",
				SolarUnderproductionAlert: "",
				VPPDispatchAlert:          false,
			},
		}

		data := &dataForNotifications{
			settings: notifSettings,
			status:   statusMorning,
		}
		srv.handleNotifications(ctx, siteID, data)
		mockS.AssertNotCalled(t, "GetNotificationLogs", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("CachedUserFetcherPreventsDuplicateDBQueries", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowMorning)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		mockS.On("GetUser", mock.Anything, "user1@test.com").Return(user, nil).Once()

		fetcher := srv.newCachedUserFetcher()

		var wg sync.WaitGroup
		for i := 0; i < 5; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				u, err := fetcher(context.Background(), "user1@test.com")
				assert.NoError(t, err)
				assert.Equal(t, "user1@test.com", u.Email)
			}()
		}
		wg.Wait()

		mockS.AssertExpectations(t)
	})

	t.Run("RecommendedAlertModeResolution", func(t *testing.T) {
		// When AllAlertSensitivity is specified (e.g. "high"), all alerts are enabled at that sensitivity
		recHigh := types.UserNotificationSettings{
			AllAlertSensitivity: "high",
		}
		assert.True(t, recHigh.RealTimeAlertEnabled(false))
		assert.Equal(t, "high", recHigh.RealTimeAlertSensitivity(""))
		assert.Equal(t, "high", recHigh.RealTimeAlertSensitivity("low"))

		// When AllAlertSensitivity is "medium" (recommended default)
		recMed := types.UserNotificationSettings{
			AllAlertSensitivity: "medium",
		}
		assert.True(t, recMed.RealTimeAlertEnabled(false))
		assert.Equal(t, "medium", recMed.RealTimeAlertSensitivity(""))
		assert.Equal(t, "medium", recMed.RealTimeAlertSensitivity("low"))

		// When AllAlertSensitivity is "disabled" (all real-time alerts explicitly muted)
		recDisabled := types.UserNotificationSettings{
			AllAlertSensitivity: "disabled",
			GridOutageAlert:     true,
			PriceSpikeAlert:     "high",
		}
		assert.False(t, recDisabled.RealTimeAlertEnabled(true))
		assert.Equal(t, "", recDisabled.RealTimeAlertSensitivity("high"))
		assert.Equal(t, "", recDisabled.RealTimeAlertSensitivity(""))

		// When AllAlertSensitivity is empty (custom / individual settings)
		customCfg := types.UserNotificationSettings{
			AllAlertSensitivity:       "",
			GridOutageAlert:           true,
			VPPDispatchAlert:          false,
			PriceSpikeAlert:           "high",
			SolarUnderproductionAlert: "low",
			HighHomeLoadAlert:         "",
		}
		assert.True(t, customCfg.RealTimeAlertEnabled(customCfg.GridOutageAlert))
		assert.False(t, customCfg.RealTimeAlertEnabled(customCfg.VPPDispatchAlert))
		assert.Equal(t, "high", customCfg.RealTimeAlertSensitivity(customCfg.PriceSpikeAlert))
		assert.Equal(t, "low", customCfg.RealTimeAlertSensitivity(customCfg.SolarUnderproductionAlert))
		assert.Equal(t, "", customCfg.RealTimeAlertSensitivity(customCfg.HighHomeLoadAlert))

		// When legacy config has no AllAlertSensitivity set
		legacyCfg := types.UserNotificationSettings{
			GridOutageAlert:           false,
			PriceSpikeAlert:           "medium",
			SolarUnderproductionAlert: "",
		}
		assert.False(t, legacyCfg.RealTimeAlertEnabled(legacyCfg.GridOutageAlert))
		assert.Equal(t, "medium", legacyCfg.RealTimeAlertSensitivity(legacyCfg.PriceSpikeAlert))
		assert.Equal(t, "", legacyCfg.RealTimeAlertSensitivity(legacyCfg.SolarUnderproductionAlert))
	})
}

func TestNotificationIDHelpers(t *testing.T) {
	t.Run("GenerateAndParseWithUnderscoresInSiteID", func(t *testing.T) {
		siteID := "my_home_site_01"
		userID := "user@example.com"
		endpoint := "https://fcm.googleapis.com/fcm/send/abc123"
		ts := time.Date(2026, 9, 6, 21, 0, 0, 0, time.UTC)

		id := generateNotificationLogID(siteID, userID, types.NotificationTypeMorningSummary, endpoint, ts)
		assert.True(t, strings.HasPrefix(id, "2026-09_my_home_site_01_"))

		month, parsedSiteID, hash, err := parseNotificationLogID(id)
		require.NoError(t, err)
		assert.Equal(t, "2026-09", month)
		assert.Equal(t, siteID, parsedSiteID)
		assert.NotEmpty(t, hash)

		otherID := generateNotificationLogID(siteID, userID, types.NotificationTypeVPPDispatch, endpoint, ts)
		assert.NotEqual(t, id, otherID, "different notification types at the same timestamp must produce distinct IDs")
	})

	t.Run("GenerateAndParseWithHyphensInSiteID", func(t *testing.T) {
		siteID := "test-site-123"
		userID := "user@example.com"
		endpoint := "https://fcm.googleapis.com/fcm/send/abc123"
		ts := time.Date(2026, 12, 31, 23, 59, 0, 0, time.UTC)

		id := generateNotificationLogID(siteID, userID, types.NotificationTypeEveningSummary, endpoint, ts)
		assert.True(t, strings.HasPrefix(id, "2026-12_test-site-123_"))

		month, parsedSiteID, hash, err := parseNotificationLogID(id)
		require.NoError(t, err)
		assert.Equal(t, "2026-12", month)
		assert.Equal(t, siteID, parsedSiteID)
		assert.NotEmpty(t, hash)
	})

	t.Run("ParseInvalidID_TooShort", func(t *testing.T) {
		_, _, _, err := parseNotificationLogID("short_id")
		assert.ErrorContains(t, err, "invalid notification ID structure")
	})

	t.Run("ParseInvalidID_WrongDelimiter", func(t *testing.T) {
		_, _, _, err := parseNotificationLogID("2026-09-site-1234567890abcdef")
		assert.ErrorContains(t, err, "invalid notification ID structure")
	})

	t.Run("ParseInvalidID_MissingSiteID", func(t *testing.T) {
		_, _, _, err := parseNotificationLogID("2026-09__1234567890abcdef12")
		assert.ErrorContains(t, err, "missing siteID or hash")
	})
}

func TestNotificationPlanHelper(t *testing.T) {
	loc, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)
	now := time.Date(2026, 9, 4, 12, 0, 0, 0, loc)

	t.Run("TodaySolarForecastKWH", func(t *testing.T) {
		todayStart := time.Date(2026, 9, 4, 0, 0, 0, 0, loc)
		todayEnd := todayStart.AddDate(0, 0, 1)

		t.Run("FiltersPeriodsStrictlyWithinToday", func(t *testing.T) {
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{TSStart: todayStart.Add(-1 * time.Hour), TSEnd: todayStart, SolarKWH: 1.0}, // yesterday
					{TSStart: todayStart, TSEnd: todayStart.Add(time.Hour), SolarKWH: 0.5},      // at boundary
					{TSStart: todayStart.Add(8 * time.Hour), TSEnd: todayStart.Add(9 * time.Hour), SolarKWH: 2.5},
					{TSStart: todayStart.Add(12 * time.Hour), TSEnd: todayStart.Add(13 * time.Hour), SolarKWH: 5.0},
					{TSStart: todayEnd, TSEnd: todayEnd.Add(time.Hour), SolarKWH: 1.2},                    // at end boundary
					{TSStart: todayEnd.Add(time.Hour), TSEnd: todayEnd.Add(2 * time.Hour), SolarKWH: 3.0}, // tomorrow
				},
			}
			helper := newNotificationPlanHelper(plan)
			assert.InDelta(t, 8.0, helper.todaySolarForecastKWH(todayStart, todayEnd), 1e-4)
		})

		t.Run("NilOrEmptyPlanReturnsZero", func(t *testing.T) {
			assert.Equal(t, 0.0, newNotificationPlanHelper(nil).todaySolarForecastKWH(todayStart, todayEnd))
			assert.Equal(t, 0.0, newNotificationPlanHelper(&types.Plan{}).todaySolarForecastKWH(todayStart, todayEnd))
		})
	})

	t.Run("TodayPeakSOC", func(t *testing.T) {
		todayStart := time.Date(2026, 9, 4, 0, 0, 0, 0, loc)
		todayEnd := todayStart.AddDate(0, 0, 1)

		t.Run("ReturnsMaxOfStartOrEndSOC", func(t *testing.T) {
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{TSStart: todayStart.Add(8 * time.Hour), TSEnd: todayStart.Add(9 * time.Hour), StartSOC: 50.0, EndSOC: 65.0},
					{TSStart: todayStart.Add(12 * time.Hour), TSEnd: todayStart.Add(13 * time.Hour), StartSOC: 88.0, EndSOC: 72.0}, // StartSOC higher
				},
			}
			helper := newNotificationPlanHelper(plan)
			assert.Equal(t, 88.0, helper.todayPeakSOC(todayStart, todayEnd, 45.0))
		})

		t.Run("ExcludesPeriodsFromOtherDays", func(t *testing.T) {
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{TSStart: todayStart.Add(-2 * time.Hour), TSEnd: todayStart.Add(-1 * time.Hour), EndSOC: 99.0},
					{TSStart: todayStart.Add(10 * time.Hour), TSEnd: todayStart.Add(11 * time.Hour), EndSOC: 68.0},
					{TSStart: todayEnd.Add(2 * time.Hour), TSEnd: todayEnd.Add(3 * time.Hour), EndSOC: 100.0},
				},
			}
			helper := newNotificationPlanHelper(plan)
			assert.Equal(t, 68.0, helper.todayPeakSOC(todayStart, todayEnd, 45.0))
		})

		t.Run("LowerThanCurrentSOCDefaultsToCurrent", func(t *testing.T) {
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{TSStart: todayStart.Add(10 * time.Hour), TSEnd: todayStart.Add(11 * time.Hour), EndSOC: 55.0},
				},
			}
			helper := newNotificationPlanHelper(plan)
			assert.Equal(t, 75.0, helper.todayPeakSOC(todayStart, todayEnd, 75.0))
		})

		t.Run("NilOrEmptyPlanReturnsCurrentSOC", func(t *testing.T) {
			assert.Equal(t, 62.0, newNotificationPlanHelper(nil).todayPeakSOC(todayStart, todayEnd, 62.0))
			assert.Equal(t, 62.0, newNotificationPlanHelper(&types.Plan{}).todayPeakSOC(todayStart, todayEnd, 62.0))
		})
	})

	t.Run("BatteryCapacityETA", func(t *testing.T) {
		todayEnd := time.Date(2026, 9, 4, 23, 59, 59, 0, loc)
		etaTime := now.Add(2 * time.Hour)

		t.Run("ReachesExact99PercentReturnsETA", func(t *testing.T) {
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{TSStart: now, TSEnd: now.Add(time.Hour), EndSOC: 85.0},
					{TSStart: now.Add(time.Hour), TSEnd: etaTime, EndSOC: 99.0}, // exactly 99%
				},
			}
			helper := newNotificationPlanHelper(plan)
			eta, ok := helper.batteryCapacityETA(now, todayEnd)
			assert.True(t, ok)
			assert.Equal(t, etaTime, eta)
		})

		t.Run("PastPeriodsHittingFullChargeSkipped", func(t *testing.T) {
			futureETA := now.Add(3 * time.Hour)
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{TSStart: now.Add(-2 * time.Hour), TSEnd: now.Add(-1 * time.Hour), EndSOC: 100.0}, // past
					{TSStart: now, TSEnd: now.Add(time.Hour), EndSOC: 75.0},
					{TSStart: now.Add(time.Hour), TSEnd: futureETA, EndSOC: 100.0},
				},
			}
			helper := newNotificationPlanHelper(plan)
			eta, ok := helper.batteryCapacityETA(now, todayEnd)
			assert.True(t, ok)
			assert.Equal(t, futureETA, eta)
		})

		t.Run("Under99PercentReturnsFalse", func(t *testing.T) {
			lowPlan := &types.Plan{
				Periods: []types.PlanPeriod{
					{TSStart: now, TSEnd: now.Add(time.Hour), EndSOC: 98.9},
				},
			}
			_, ok := newNotificationPlanHelper(lowPlan).batteryCapacityETA(now, todayEnd)
			assert.False(t, ok)
		})

		t.Run("PeriodsStartingAfterTodayEndSkipped", func(t *testing.T) {
			tomorrowPlan := &types.Plan{
				Periods: []types.PlanPeriod{
					{TSStart: todayEnd.Add(time.Hour), TSEnd: todayEnd.Add(2 * time.Hour), EndSOC: 100.0},
				},
			}
			_, ok := newNotificationPlanHelper(tomorrowPlan).batteryCapacityETA(now, todayEnd)
			assert.False(t, ok)
		})

		t.Run("NilOrEmptyPlanReturnsFalse", func(t *testing.T) {
			_, ok := newNotificationPlanHelper(nil).batteryCapacityETA(now, todayEnd)
			assert.False(t, ok)
			_, ok = newNotificationPlanHelper(&types.Plan{}).batteryCapacityETA(now, todayEnd)
			assert.False(t, ok)
		})
	})

	t.Run("OvernightPlanOutcome", func(t *testing.T) {
		evening := time.Date(2026, 9, 4, 20, 0, 0, 0, loc)

		t.Run("BatteryAlreadyAtOrBelowReserve", func(t *testing.T) {
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{TSStart: evening, TSEnd: evening.Add(time.Hour), EndSOC: 15.0},
				},
			}
			helper := newNotificationPlanHelper(plan)
			outcome := helper.overnightPlanOutcome(context.Background(), evening, loc, 15.0, 20.0)
			assert.Equal(t, evening, outcome.reachesReserveAt)
			assert.False(t, outcome.lastsUntilSunrise)
		})

		t.Run("ScheduledChargeOvernight", func(t *testing.T) {
			chargeTime := evening.Add(4 * time.Hour)
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{TSStart: evening, TSEnd: evening.Add(time.Hour), BatteryMode: types.BatteryModeStandby},
					{TSStart: chargeTime, TSEnd: chargeTime.Add(time.Hour), BatteryMode: types.BatteryModeChargeAny},
				},
			}
			helper := newNotificationPlanHelper(plan)
			outcome := helper.overnightPlanOutcome(context.Background(), evening, loc, 50.0, 20.0)
			assert.Equal(t, chargeTime, outcome.scheduledChargeAt)
		})

		t.Run("ReachesReserveBeforeSunrise", func(t *testing.T) {
			reserveTime := evening.Add(5 * time.Hour)
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{TSStart: evening, TSEnd: reserveTime, EndSOC: 20.0, ReserveSOC: 20.0},
				},
			}
			helper := newNotificationPlanHelper(plan)
			outcome := helper.overnightPlanOutcome(context.Background(), evening, loc, 50.0, 20.0)
			assert.Equal(t, reserveTime, outcome.reachesReserveAt)
			assert.False(t, outcome.lastsUntilSunrise)
		})

		t.Run("PerPeriodReserveOverride", func(t *testing.T) {
			periodEnd := evening.Add(3 * time.Hour)
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{TSStart: evening, TSEnd: periodEnd, EndSOC: 25.0, ReserveSOC: 30.0}, // reaches period-specific reserve (30%)
				},
			}
			helper := newNotificationPlanHelper(plan)
			outcome := helper.overnightPlanOutcome(context.Background(), evening, loc, 50.0, 20.0)
			assert.Equal(t, periodEnd, outcome.reachesReserveAt)
			assert.False(t, outcome.lastsUntilSunrise)
		})

		t.Run("LastsUntilSunriseWithTomorrowSolar", func(t *testing.T) {
			tomorrowSunrise := time.Date(2026, 9, 5, 6, 30, 0, 0, loc)
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{TSStart: evening, TSEnd: evening.Add(4 * time.Hour), EndSOC: 65.0, ReserveSOC: 20.0, BatteryMode: types.BatteryModeStandby},
					{TSStart: evening.Add(4 * time.Hour), TSEnd: tomorrowSunrise, EndSOC: 45.0, ReserveSOC: 20.0, BatteryMode: types.BatteryModeStandby},
					{TSStart: tomorrowSunrise, TSEnd: tomorrowSunrise.Add(time.Hour), SolarKWH: 0.8, EndSOC: 50.0}, // tomorrow solar start
				},
			}
			helper := newNotificationPlanHelper(plan)
			outcome := helper.overnightPlanOutcome(context.Background(), evening, loc, 70.0, 20.0)
			assert.True(t, outcome.lastsUntilSunrise)
			assert.True(t, outcome.allStandby)
			assert.True(t, outcome.reachesReserveAt.IsZero())
		})

		t.Run("LastsUntilSunriseFallbackCutoffWhenNoTomorrowSolar", func(t *testing.T) {
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{TSStart: evening, TSEnd: evening.Add(8 * time.Hour), EndSOC: 50.0, ReserveSOC: 20.0, BatteryMode: types.BatteryModeStandby},
				},
			}
			helper := newNotificationPlanHelper(plan)
			outcome := helper.overnightPlanOutcome(context.Background(), evening, loc, 60.0, 20.0)
			assert.True(t, outcome.lastsUntilSunrise)
			assert.True(t, outcome.reachesReserveAt.IsZero())
		})

		t.Run("AllStandbyFalseWhenSelfConsuming", func(t *testing.T) {
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{TSStart: evening, TSEnd: evening.Add(4 * time.Hour), EndSOC: 60.0, BatteryMode: types.BatteryModeStandby},
					{TSStart: evening.Add(4 * time.Hour), TSEnd: evening.Add(8 * time.Hour), EndSOC: 45.0, BatteryMode: types.BatteryModeLoad},
				},
			}
			helper := newNotificationPlanHelper(plan)
			outcome := helper.overnightPlanOutcome(context.Background(), evening, loc, 75.0, 20.0)
			assert.True(t, outcome.lastsUntilSunrise)
			assert.False(t, outcome.allStandby)
		})

		t.Run("NoOvernightPeriods", func(t *testing.T) {
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{TSStart: evening.Add(-5 * time.Hour), TSEnd: evening.Add(-4 * time.Hour), EndSOC: 40.0},
				},
			}
			helper := newNotificationPlanHelper(plan)
			outcome := helper.overnightPlanOutcome(context.Background(), evening, loc, 60.0, 20.0)
			assert.False(t, outcome.lastsUntilSunrise)
			assert.True(t, outcome.reachesReserveAt.IsZero())
			assert.True(t, outcome.scheduledChargeAt.IsZero())
		})

		t.Run("NilOrEmptyPlanReturnsEmptyOutcome", func(t *testing.T) {
			nilOutcome := newNotificationPlanHelper(nil).overnightPlanOutcome(context.Background(), evening, loc, 60.0, 20.0)
			assert.False(t, nilOutcome.lastsUntilSunrise)
			emptyOutcome := newNotificationPlanHelper(&types.Plan{}).overnightPlanOutcome(context.Background(), evening, loc, 60.0, 20.0)
			assert.False(t, emptyOutcome.lastsUntilSunrise)
		})
	})

	t.Run("CurrentSolarForecastKW", func(t *testing.T) {
		plan := &types.Plan{
			Periods: []types.PlanPeriod{
				{
					TSStart:       now,
					TSEnd:         now.Add(time.Hour),
					DurationHours: 1.0,
					SolarKWH:      4.2,
				},
				{
					TSStart:       now.Add(time.Hour),
					TSEnd:         now.Add(90 * time.Minute),
					DurationHours: 0.5,
					SolarKWH:      2.5, // 2.5 kWh over 30 mins = 5.0 kW
				},
				{
					TSStart:       now.Add(90 * time.Minute),
					TSEnd:         now.Add(150 * time.Minute),
					DurationHours: 0.0, // fallback to SolarKWH
					SolarKWH:      3.5,
				},
			},
		}
		helper := newNotificationPlanHelper(plan)

		t.Run("MatchesIntervalMidpoint", func(t *testing.T) {
			kw, ok := helper.currentSolarForecastKW(now.Add(15 * time.Minute))
			assert.True(t, ok)
			assert.InDelta(t, 4.2, kw, 1e-4)
		})

		t.Run("MatchesIntervalStartBoundary", func(t *testing.T) {
			kw, ok := helper.currentSolarForecastKW(now)
			assert.True(t, ok)
			assert.InDelta(t, 4.2, kw, 1e-4)
		})

		t.Run("ExcludesIntervalEndBoundary", func(t *testing.T) {
			// At exactly now.Add(time.Hour), should match the second period (not first)
			kw, ok := helper.currentSolarForecastKW(now.Add(time.Hour))
			assert.True(t, ok)
			assert.InDelta(t, 5.0, kw, 1e-4)
		})

		t.Run("ScalesFractionalDurationHours", func(t *testing.T) {
			kw, ok := helper.currentSolarForecastKW(now.Add(75 * time.Minute))
			assert.True(t, ok)
			assert.InDelta(t, 5.0, kw, 1e-4)
		})

		t.Run("ZeroDurationHoursFallback", func(t *testing.T) {
			kw, ok := helper.currentSolarForecastKW(now.Add(100 * time.Minute))
			assert.True(t, ok)
			assert.InDelta(t, 3.5, kw, 1e-4)
		})

		t.Run("OutsidePlanReturnsFalse", func(t *testing.T) {
			_, ok := helper.currentSolarForecastKW(now.Add(4 * time.Hour))
			assert.False(t, ok)
		})

		t.Run("NilOrEmptyPlanReturnsFalse", func(t *testing.T) {
			_, ok := newNotificationPlanHelper(nil).currentSolarForecastKW(now)
			assert.False(t, ok)
			_, ok = newNotificationPlanHelper(&types.Plan{}).currentSolarForecastKW(now)
			assert.False(t, ok)
		})
	})

	t.Run("PriceSpikeGuidance", func(t *testing.T) {
		spikeStart := now.Add(time.Hour)
		spikeEnd := spikeStart.Add(2 * time.Hour)

		t.Run("SolarCoversAllLoad", func(t *testing.T) {
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{
						TSStart:       spikeStart,
						TSEnd:         spikeEnd,
						SolarKWH:      4.0,
						LoadKWH:       2.5,
						GridImportKWH: 0.0,
					},
				},
			}
			helper := newNotificationPlanHelper(plan)
			outcome := helper.priceSpikeGuidance(context.Background(), spikeStart, spikeEnd, 80.0, 20.0)
			assert.True(t, outcome.solarCovers)
			assert.False(t, outcome.isExporting)
		})

		t.Run("SolarDeficitWithGridImportFailsCoverage", func(t *testing.T) {
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{
						TSStart:       spikeStart,
						TSEnd:         spikeEnd,
						SolarKWH:      2.0,
						LoadKWH:       3.0,
						GridImportKWH: 0.25, // > 0.05
						EndSOC:        70.0,
					},
				},
			}
			helper := newNotificationPlanHelper(plan)
			outcome := helper.priceSpikeGuidance(context.Background(), spikeStart, spikeEnd, 80.0, 20.0)
			assert.False(t, outcome.solarCovers)
			assert.True(t, outcome.lastsEntireSpike) // falls back to battery endurance
		})

		t.Run("SolarBelowMinimumThresholdFailsCoverage", func(t *testing.T) {
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{
						TSStart:       spikeStart,
						TSEnd:         spikeEnd,
						SolarKWH:      0.3, // < 0.5 kWh threshold
						LoadKWH:       0.2,
						GridImportKWH: 0.0,
						EndSOC:        75.0,
					},
				},
			}
			helper := newNotificationPlanHelper(plan)
			outcome := helper.priceSpikeGuidance(context.Background(), spikeStart, spikeEnd, 80.0, 20.0)
			assert.False(t, outcome.solarCovers)
			assert.True(t, outcome.lastsEntireSpike)
		})

		t.Run("ExportArbitragePriority", func(t *testing.T) {
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{
						TSStart:     spikeStart,
						TSEnd:       spikeEnd,
						BatteryMode: types.BatteryModeExport,
					},
				},
			}
			helper := newNotificationPlanHelper(plan)
			outcome := helper.priceSpikeGuidance(context.Background(), spikeStart, spikeEnd, 80.0, 20.0)
			assert.True(t, outcome.isExporting)
			assert.False(t, outcome.solarCovers)
		})

		t.Run("ReachesReserveInSecondPeriodOfSpike", func(t *testing.T) {
			midSpike := spikeStart.Add(time.Hour)
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{
						TSStart:    spikeStart,
						TSEnd:      midSpike,
						EndSOC:     30.0,
						ReserveSOC: 20.0,
					},
					{
						TSStart:    midSpike,
						TSEnd:      spikeEnd,
						EndSOC:     18.0, // reaches reserve during 2nd period
						ReserveSOC: 20.0,
					},
				},
			}
			helper := newNotificationPlanHelper(plan)
			outcome := helper.priceSpikeGuidance(context.Background(), spikeStart, spikeEnd, 45.0, 20.0)
			assert.Equal(t, spikeEnd, outcome.reachesReserveAt)
			assert.False(t, outcome.lastsEntireSpike)
		})

		t.Run("PerPeriodReserveOverride", func(t *testing.T) {
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{
						TSStart:    spikeStart,
						TSEnd:      spikeEnd,
						EndSOC:     25.0,
						ReserveSOC: 30.0, // overrides default 20%
					},
				},
			}
			helper := newNotificationPlanHelper(plan)
			outcome := helper.priceSpikeGuidance(context.Background(), spikeStart, spikeEnd, 45.0, 20.0)
			assert.Equal(t, spikeEnd, outcome.reachesReserveAt)
			assert.False(t, outcome.lastsEntireSpike)
		})

		t.Run("LastsEntireSpike", func(t *testing.T) {
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{
						TSStart:    spikeStart,
						TSEnd:      spikeEnd,
						EndSOC:     60.0,
						ReserveSOC: 20.0,
					},
				},
			}
			helper := newNotificationPlanHelper(plan)
			outcome := helper.priceSpikeGuidance(context.Background(), spikeStart, spikeEnd, 80.0, 20.0)
			assert.True(t, outcome.lastsEntireSpike)
			assert.True(t, outcome.reachesReserveAt.IsZero())
		})

		t.Run("NoSpikePeriods", func(t *testing.T) {
			plan := &types.Plan{
				Periods: []types.PlanPeriod{
					{TSStart: spikeStart.Add(-5 * time.Hour), TSEnd: spikeStart.Add(-4 * time.Hour)},
				},
			}
			helper := newNotificationPlanHelper(plan)
			outcome := helper.priceSpikeGuidance(context.Background(), spikeStart, spikeEnd, 80.0, 20.0)
			assert.False(t, outcome.solarCovers)
			assert.False(t, outcome.isExporting)
			assert.False(t, outcome.lastsEntireSpike)
			assert.True(t, outcome.reachesReserveAt.IsZero())
		})

		t.Run("NilOrEmptyPlanReturnsEmptyOutcome", func(t *testing.T) {
			nilOutcome := newNotificationPlanHelper(nil).priceSpikeGuidance(context.Background(), spikeStart, spikeEnd, 80.0, 20.0)
			assert.False(t, nilOutcome.lastsEntireSpike)
			emptyOutcome := newNotificationPlanHelper(&types.Plan{}).priceSpikeGuidance(context.Background(), spikeStart, spikeEnd, 80.0, 20.0)
			assert.False(t, emptyOutcome.lastsEntireSpike)
		})
	})
}

func TestNotificationTag(t *testing.T) {
	siteID := "site123"

	t.Run("MorningSummary", func(t *testing.T) {
		tag := notificationTag(types.NotificationTypeMorningSummary, siteID)
		assert.Equal(t, "raterudder-site123", tag)
	})

	t.Run("EveningSummary", func(t *testing.T) {
		tag := notificationTag(types.NotificationTypeEveningSummary, siteID)
		assert.Equal(t, "raterudder-site123", tag)
	})

	t.Run("GridOutage", func(t *testing.T) {
		tag := notificationTag(types.NotificationTypeGridOutage, siteID)
		assert.Equal(t, "raterudder-site123", tag)
	})

	t.Run("GridRestored", func(t *testing.T) {
		tag := notificationTag(types.NotificationTypeGridRestored, siteID)
		assert.Equal(t, "raterudder-site123", tag)
	})

	t.Run("SolarUnderproduction", func(t *testing.T) {
		tag := notificationTag(types.NotificationTypeSolarUnderproduction, siteID)
		assert.Equal(t, "raterudder-site123", tag)
	})

	t.Run("PriceSpike", func(t *testing.T) {
		tag := notificationTag(types.NotificationTypePriceSpike, siteID)
		assert.Equal(t, "raterudder-site123-price-spike", tag)
	})

	t.Run("VPPDispatch", func(t *testing.T) {
		tag := notificationTag(types.NotificationTypeVPPDispatch, siteID)
		assert.Equal(t, "raterudder-site123-vpp", tag)
	})

	t.Run("DefaultFallback", func(t *testing.T) {
		tag := notificationTag("unknown_type", siteID)
		assert.Equal(t, "raterudder-site123", tag)
	})
}

func TestPushPayloadIcon(t *testing.T) {
	t.Run("WebAPKAppType", func(t *testing.T) {
		sub := types.PushSubscription{
			AppType:   types.PushSubscriptionAppTypeWebAPK,
			UserAgent: "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36",
		}
		icon := pushPayloadIcon(sub)
		assert.Equal(t, "/transparent_192.png", icon)
	})

	t.Run("BrowserTab", func(t *testing.T) {
		sub := types.PushSubscription{
			AppType:   types.PushSubscriptionAppTypeBrowser,
			UserAgent: "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36",
		}
		icon := pushPayloadIcon(sub)
		assert.Equal(t, "/logo_192.png", icon)
	})

	t.Run("EmptySubscription", func(t *testing.T) {
		icon := pushPayloadIcon(types.PushSubscription{})
		assert.Equal(t, "/logo_192.png", icon)
	})
}

func TestExtractHighestAlertedPrice(t *testing.T) {
	t.Run("ReadsPeakPriceFromMetadata", func(t *testing.T) {
		log := &types.NotificationLog{
			Title: "Alert",
			Body:  "Something happened",
			Metadata: map[string]string{
				"price":     "0.3000",
				"peakPrice": "0.5500",
			},
		}
		val, ok := extractAlertedExtremePrice(log, false)
		assert.True(t, ok)
		assert.Equal(t, 0.55, val)
	})

	t.Run("ReadsPriceIfNoPeakPrice", func(t *testing.T) {
		log := &types.NotificationLog{
			Metadata: map[string]string{
				"price": "0.4200",
			},
		}
		val, ok := extractAlertedExtremePrice(log, false)
		assert.True(t, ok)
		assert.Equal(t, 0.42, val)
	})

	t.Run("EmptyMetadataReturnsZero", func(t *testing.T) {
		log := &types.NotificationLog{
			Title: "🚨 Price Spike: $0.35/kWh (peaking at $0.60 at 8:00 AM)",
			Body:  "Price is $0.35/kWh now",
		}
		val, ok := extractAlertedExtremePrice(log, false)
		assert.False(t, ok)
		assert.Equal(t, 0.0, val)
	})

	t.Run("NilLogReturnsZero", func(t *testing.T) {
		val, ok := extractAlertedExtremePrice(nil, false)
		assert.False(t, ok)
		assert.Equal(t, 0.0, val)
	})
}

func TestComputeTimeOfDayRefPrice(t *testing.T) {
	loc, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)

	targetTime := time.Date(2026, 9, 10, 19, 0, 0, 0, loc) // 7:00 PM

	t.Run("MatchesTargetHourAndBuffer", func(t *testing.T) {
		yesterday := targetTime.AddDate(0, 0, -1)
		hist := []types.Price{
			{TSStart: time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 18, 0, 0, 0, loc), DollarsPerKWH: 0.15, GridUseDollarsPerKWH: 0.05}, // 6 PM: $0.20
			{TSStart: time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 19, 0, 0, 0, loc), DollarsPerKWH: 0.17, GridUseDollarsPerKWH: 0.05}, // 7 PM: $0.22
			{TSStart: time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 20, 0, 0, 0, loc), DollarsPerKWH: 0.19, GridUseDollarsPerKWH: 0.05}, // 8 PM: $0.24
			{TSStart: time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 12, 0, 0, 0, loc), DollarsPerKWH: 0.50, GridUseDollarsPerKWH: 0.05}, // 12 PM: ignored
		}
		// Yesterday's peak in the 3-hour window [6 PM, 7 PM, 8 PM] is $0.24
		ref := computeTimeOfDayWindowRefPrice(hist, targetTime, loc, 0.10, false)
		assert.InDelta(t, 0.24, ref, 0.001)
	})

	t.Run("AdjacentShoulderHoursDoNotDilutePeak", func(t *testing.T) {
		yesterday := targetTime.AddDate(0, 0, -1)
		twoDaysAgo := targetTime.AddDate(0, 0, -2)
		threeDaysAgo := targetTime.AddDate(0, 0, -3)
		hist := []types.Price{
			// Yesterday: 6 PM shoulder ($0.12), 7 PM peak ($0.22), 8 PM shoulder ($0.13)
			{TSStart: time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 18, 0, 0, 0, loc), DollarsPerKWH: 0.07, GridUseDollarsPerKWH: 0.05},
			{TSStart: time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 19, 0, 0, 0, loc), DollarsPerKWH: 0.17, GridUseDollarsPerKWH: 0.05},
			{TSStart: time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 20, 0, 0, 0, loc), DollarsPerKWH: 0.08, GridUseDollarsPerKWH: 0.05},
			// Two days ago: 6 PM shoulder ($0.12), 7 PM peak ($0.22), 8 PM shoulder ($0.13)
			{TSStart: time.Date(twoDaysAgo.Year(), twoDaysAgo.Month(), twoDaysAgo.Day(), 18, 0, 0, 0, loc), DollarsPerKWH: 0.07, GridUseDollarsPerKWH: 0.05},
			{TSStart: time.Date(twoDaysAgo.Year(), twoDaysAgo.Month(), twoDaysAgo.Day(), 19, 0, 0, 0, loc), DollarsPerKWH: 0.17, GridUseDollarsPerKWH: 0.05},
			{TSStart: time.Date(twoDaysAgo.Year(), twoDaysAgo.Month(), twoDaysAgo.Day(), 20, 0, 0, 0, loc), DollarsPerKWH: 0.08, GridUseDollarsPerKWH: 0.05},
			// Three days ago: 6 PM shoulder ($0.12), 7 PM peak ($0.22), 8 PM shoulder ($0.13)
			{TSStart: time.Date(threeDaysAgo.Year(), threeDaysAgo.Month(), threeDaysAgo.Day(), 18, 0, 0, 0, loc), DollarsPerKWH: 0.07, GridUseDollarsPerKWH: 0.05},
			{TSStart: time.Date(threeDaysAgo.Year(), threeDaysAgo.Month(), threeDaysAgo.Day(), 19, 0, 0, 0, loc), DollarsPerKWH: 0.17, GridUseDollarsPerKWH: 0.05},
			{TSStart: time.Date(threeDaysAgo.Year(), threeDaysAgo.Month(), threeDaysAgo.Day(), 20, 0, 0, 0, loc), DollarsPerKWH: 0.08, GridUseDollarsPerKWH: 0.05},
		}
		// Each day's peak in the [6 PM, 7 PM, 8 PM] window is $0.22. Median of daily peaks is $0.22.
		// (Without daily window peak logic, the six $0.12-$0.13 shoulder hours would have dragged the median down to $0.13).
		ref := computeTimeOfDayWindowRefPrice(hist, targetTime, loc, 0.10, false)
		assert.InDelta(t, 0.22, ref, 0.001)
	})

	t.Run("WrapsAroundMidnight", func(t *testing.T) {
		midnightTarget := time.Date(2026, 9, 10, 0, 15, 0, 0, loc) // 12:15 AM (hour 0)
		yesterday := midnightTarget.AddDate(0, 0, -1)
		hist := []types.Price{
			{TSStart: time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 23, 0, 0, 0, loc), DollarsPerKWH: 0.10, GridUseDollarsPerKWH: 0.05}, // 11 PM: $0.15
			{TSStart: time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 0, 0, 0, 0, loc), DollarsPerKWH: 0.12, GridUseDollarsPerKWH: 0.05},  // 12 AM: $0.17
			{TSStart: time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 1, 0, 0, 0, loc), DollarsPerKWH: 0.14, GridUseDollarsPerKWH: 0.05},  // 1 AM: $0.19
			{TSStart: time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 5, 0, 0, 0, loc), DollarsPerKWH: 0.50, GridUseDollarsPerKWH: 0.05},  // 5 AM: ignored
		}
		// Yesterday's peak in the midnight window [11 PM, 12 AM, 1 AM] is $0.19
		ref := computeTimeOfDayWindowRefPrice(hist, midnightTarget, loc, 0.10, false)
		assert.InDelta(t, 0.19, ref, 0.001)
	})

	t.Run("ExcludesSameDayPrices", func(t *testing.T) {
		hist := []types.Price{
			{TSStart: time.Date(targetTime.Year(), targetTime.Month(), targetTime.Day(), 19, 0, 0, 0, loc), DollarsPerKWH: 0.40, GridUseDollarsPerKWH: 0.05},
		}
		ref := computeTimeOfDayWindowRefPrice(hist, targetTime, loc, 0.15, false)
		assert.Equal(t, 0.15, ref)
	})

	t.Run("OutliersDoNotPoisonMedian", func(t *testing.T) {
		yesterday := targetTime.AddDate(0, 0, -1)
		twoDaysAgo := targetTime.AddDate(0, 0, -2)
		threeDaysAgo := targetTime.AddDate(0, 0, -3)
		hist := []types.Price{
			{TSStart: time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 19, 0, 0, 0, loc), DollarsPerKWH: 0.15, GridUseDollarsPerKWH: 0.05},          // $0.20
			{TSStart: time.Date(twoDaysAgo.Year(), twoDaysAgo.Month(), twoDaysAgo.Day(), 19, 0, 0, 0, loc), DollarsPerKWH: 0.16, GridUseDollarsPerKWH: 0.05},       // $0.21
			{TSStart: time.Date(threeDaysAgo.Year(), threeDaysAgo.Month(), threeDaysAgo.Day(), 19, 0, 0, 0, loc), DollarsPerKWH: 0.75, GridUseDollarsPerKWH: 0.05}, // $0.80 spike
		}
		ref := computeTimeOfDayWindowRefPrice(hist, targetTime, loc, 0.10, false)
		assert.InDelta(t, 0.21, ref, 0.001)
	})

	t.Run("EmptyHistoryFallsBackToFallback", func(t *testing.T) {
		ref := computeTimeOfDayWindowRefPrice(nil, targetTime, loc, 0.14, false)
		assert.Equal(t, 0.14, ref)
	})

	t.Run("LowRefPrice_AdjacentShouldersDoNotInflateTrough", func(t *testing.T) {
		overnightTarget := time.Date(2026, 9, 10, 2, 0, 0, 0, loc) // 2:00 AM
		yesterday := overnightTarget.AddDate(0, 0, -1)
		twoDaysAgo := overnightTarget.AddDate(0, 0, -2)
		threeDaysAgo := overnightTarget.AddDate(0, 0, -3)
		hist := []types.Price{
			// Yesterday: 1 AM ($0.10), 2 AM trough ($0.05), 3 AM ($0.09)
			{TSStart: time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 1, 0, 0, 0, loc), DollarsPerKWH: 0.05, GridUseDollarsPerKWH: 0.05},
			{TSStart: time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 2, 0, 0, 0, loc), DollarsPerKWH: 0.00, GridUseDollarsPerKWH: 0.05},
			{TSStart: time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 3, 0, 0, 0, loc), DollarsPerKWH: 0.04, GridUseDollarsPerKWH: 0.05},
			// Two days ago: 1 AM ($0.10), 2 AM trough ($0.05), 3 AM ($0.09)
			{TSStart: time.Date(twoDaysAgo.Year(), twoDaysAgo.Month(), twoDaysAgo.Day(), 1, 0, 0, 0, loc), DollarsPerKWH: 0.05, GridUseDollarsPerKWH: 0.05},
			{TSStart: time.Date(twoDaysAgo.Year(), twoDaysAgo.Month(), twoDaysAgo.Day(), 2, 0, 0, 0, loc), DollarsPerKWH: 0.00, GridUseDollarsPerKWH: 0.05},
			{TSStart: time.Date(twoDaysAgo.Year(), twoDaysAgo.Month(), twoDaysAgo.Day(), 3, 0, 0, 0, loc), DollarsPerKWH: 0.04, GridUseDollarsPerKWH: 0.05},
			// Three days ago: 1 AM ($0.10), 2 AM trough ($0.05), 3 AM ($0.09)
			{TSStart: time.Date(threeDaysAgo.Year(), threeDaysAgo.Month(), threeDaysAgo.Day(), 1, 0, 0, 0, loc), DollarsPerKWH: 0.05, GridUseDollarsPerKWH: 0.05},
			{TSStart: time.Date(threeDaysAgo.Year(), threeDaysAgo.Month(), threeDaysAgo.Day(), 2, 0, 0, 0, loc), DollarsPerKWH: 0.00, GridUseDollarsPerKWH: 0.05},
			{TSStart: time.Date(threeDaysAgo.Year(), threeDaysAgo.Month(), threeDaysAgo.Day(), 3, 0, 0, 0, loc), DollarsPerKWH: 0.04, GridUseDollarsPerKWH: 0.05},
		}
		ref := computeTimeOfDayWindowRefPrice(hist, overnightTarget, loc, 0.08, true)
		assert.InDelta(t, 0.05, ref, 0.001)
	})

	t.Run("LowRefPrice_YesterdayNegativePreventsConsecutiveDayAlert", func(t *testing.T) {
		overnightTarget := time.Date(2026, 9, 10, 2, 0, 0, 0, loc) // 2:00 AM
		yesterday := overnightTarget.AddDate(0, 0, -1)
		twoDaysAgo := overnightTarget.AddDate(0, 0, -2)
		threeDaysAgo := overnightTarget.AddDate(0, 0, -3)
		hist := []types.Price{
			// Yesterday dipped to -$0.02/kWh all-in, while earlier days were $0.06/kWh
			{TSStart: time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 2, 0, 0, 0, loc), DollarsPerKWH: -0.07, GridUseDollarsPerKWH: 0.05},
			{TSStart: time.Date(twoDaysAgo.Year(), twoDaysAgo.Month(), twoDaysAgo.Day(), 2, 0, 0, 0, loc), DollarsPerKWH: 0.01, GridUseDollarsPerKWH: 0.05},
			{TSStart: time.Date(threeDaysAgo.Year(), threeDaysAgo.Month(), threeDaysAgo.Day(), 2, 0, 0, 0, loc), DollarsPerKWH: 0.01, GridUseDollarsPerKWH: 0.05},
		}
		// Because yesterday was already -$0.02/kWh, low ref price uses -$0.02/kWh so today at -$0.02/kWh won't re-alert
		ref := computeTimeOfDayWindowRefPrice(hist, overnightTarget, loc, 0.08, true)
		assert.InDelta(t, -0.02, ref, 0.001)
	})
}

func TestSiteRecentNotifications(t *testing.T) {
	now := time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC)
	user1 := "user1@example.com"
	user2 := "user2@example.com"

	logs := []types.NotificationLog{
		{
			ID:        "log-delivered",
			TSCreated: now.Add(-2 * time.Hour),
			UserID:    user1,
			Type:      types.NotificationTypePriceSpike,
			Success:   true,
			Muted:     false,
		},
		{
			ID:        "log-muted",
			TSCreated: now.Add(-1 * time.Hour),
			UserID:    user1,
			Type:      types.NotificationTypePriceSpike,
			Success:   false,
			Muted:     true,
		},
		{
			ID:        "log-failed",
			TSCreated: now.Add(-30 * time.Minute),
			UserID:    user1,
			Type:      types.NotificationTypePriceSpike,
			Success:   false,
			Muted:     false,
			Error:     "failed to send push",
		},
		{
			ID:        "log-stale-suppressed",
			TSCreated: now.Add(-15 * time.Minute),
			UserID:    user1,
			Type:      types.NotificationTypeGridRestored,
			Success:   false,
			Muted:     false,
			Error:     "",
		},
	}

	state := &siteRecentNotifications{logs: logs}

	t.Run("HasSentToday", func(t *testing.T) {
		dateStr := now.Format("2006-01-02")
		// user1 PriceSpike has delivered and muted logs today
		assert.True(t, state.hasSentToday(user1, types.NotificationTypePriceSpike, dateStr, time.UTC, true))
		assert.True(t, state.hasSentToday(user1, types.NotificationTypePriceSpike, dateStr, time.UTC, false))
		// user2 has no logs
		assert.False(t, state.hasSentToday(user2, types.NotificationTypePriceSpike, dateStr, time.UTC, true))
		// different date
		assert.False(t, state.hasSentToday(user1, types.NotificationTypePriceSpike, "2026-09-03", time.UTC, true))

		// Muted-only log is ignored when onlyDelivered is true, matched when onlyDelivered is false
		mutedOnlyState := &siteRecentNotifications{
			logs: []types.NotificationLog{
				{
					ID:        "log-solar-muted",
					TSCreated: now.Add(-1 * time.Hour),
					UserID:    user1,
					Type:      types.NotificationTypeSolarUnderproduction,
					Success:   false,
					Muted:     true,
				},
			},
		}
		assert.False(t, mutedOnlyState.hasSentToday(user1, types.NotificationTypeSolarUnderproduction, dateStr, time.UTC, true))
		assert.True(t, mutedOnlyState.hasSentToday(user1, types.NotificationTypeSolarUnderproduction, dateStr, time.UTC, false))
	})

	t.Run("HasSentWithin", func(t *testing.T) {
		// within 90 minutes -> log-muted (-1h) is within window, log-delivered (-2h) is outside
		assert.False(t, state.hasSentWithin(user1, types.NotificationTypePriceSpike, 90*time.Minute, now, true))
		assert.True(t, state.hasSentWithin(user1, types.NotificationTypePriceSpike, 90*time.Minute, now, false))
		// within 3 hours -> log-delivered (-2h) is within window
		assert.True(t, state.hasSentWithin(user1, types.NotificationTypePriceSpike, 3*time.Hour, now, true))
		// failed attempt (-30m) does not count as sent
		// within 45 minutes -> only log-failed is within window, should return false
		assert.False(t, state.hasSentWithin(user1, types.NotificationTypePriceSpike, 45*time.Minute, now, false))
	})

	t.Run("LastLogOnlyDelivered", func(t *testing.T) {
		// onlyDelivered: true should find log-delivered (-2h), ignoring muted (-1h) and failed (-30m)
		log, found := state.lastLog(user1, true, types.NotificationTypePriceSpike)
		assert.True(t, found)
		assert.Equal(t, "log-delivered", log.ID)
		assert.True(t, log.Success)
		assert.False(t, log.Muted)
	})

	t.Run("LastLogIncludingMuted", func(t *testing.T) {
		// onlyDelivered: false should find log-muted (-1h), ignoring failed with error (-30m)
		log, found := state.lastLog(user1, false, types.NotificationTypePriceSpike)
		assert.True(t, found)
		assert.Equal(t, "log-muted", log.ID)
		assert.False(t, log.Success)
		assert.True(t, log.Muted)
	})

	t.Run("LastLogAuditSuppressed", func(t *testing.T) {
		// internal audit suppression log (Success: false, Muted: false, Error: "") is found when onlyDelivered is false
		log, found := state.lastLog(user1, false, types.NotificationTypeGridRestored)
		assert.True(t, found)
		assert.Equal(t, "log-stale-suppressed", log.ID)
		assert.False(t, log.Success)
		assert.False(t, log.Muted)

		// but ignored when onlyDelivered is true
		_, foundDelivered := state.lastLog(user1, true, types.NotificationTypeGridRestored)
		assert.False(t, foundDelivered)
	})

	t.Run("LastLogAdvancesOnPruned404And410Endpoints", func(t *testing.T) {
		prunedState := &siteRecentNotifications{
			logs: []types.NotificationLog{
				{
					ID:        "outage-1",
					TSCreated: now.Add(-30 * time.Minute),
					UserID:    user1,
					Type:      types.NotificationTypeGridOutage,
					Success:   true,
				},
				{
					ID:         "restored-410",
					TSCreated:  now.Add(-10 * time.Minute),
					UserID:     user1,
					Type:       types.NotificationTypeGridRestored,
					Success:    false,
					StatusCode: http.StatusGone,
					Error:      "unexpected push status code: 410",
				},
				{
					ID:         "outage-500",
					TSCreated:  now.Add(-5 * time.Minute),
					UserID:     user1,
					Type:       types.NotificationTypeGridOutage,
					Success:    false,
					StatusCode: http.StatusInternalServerError,
					Error:      "unexpected push status code: 500",
				},
			},
		}

		// onlyDelivered=false advances to restored-410 while ignoring transient outage-500
		got, found := prunedState.lastLog(user1, false, types.NotificationTypeGridOutage, types.NotificationTypeGridRestored)
		require.True(t, found)
		assert.Equal(t, "restored-410", got.ID)

		// onlyDelivered=true ignores both 410 and 500, returning only actually delivered outage-1
		gotDelivered, foundDelivered := prunedState.lastLog(user1, true, types.NotificationTypeGridOutage, types.NotificationTypeGridRestored)
		require.True(t, foundDelivered)
		assert.Equal(t, "outage-1", gotDelivered.ID)
	})
}

func TestFormatHomeLoadPriceGuidance(t *testing.T) {
	loc, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)

	now := time.Date(2026, 9, 19, 14, 0, 0, 0, loc) // 2:00 PM

	t.Run("PeakAndDrop", func(t *testing.T) {
		current := types.Price{
			TSStart:       now,
			DollarsPerKWH: 0.38,
		}
		future := []types.Price{
			{TSStart: now.Add(1 * time.Hour), DollarsPerKWH: 0.38},
			{TSStart: time.Date(2026, 9, 19, 20, 0, 0, 0, loc), DollarsPerKWH: 0.12}, // 8 PM drop
		}
		guidance := formatHomeLoadPriceGuidance(current, future, loc)
		assert.Equal(t, "Rates are currently at today's peak ($0.38/kWh). Consider waiting until 8 PM when rates drop to $0.12/kWh.", guidance)
	})

	t.Run("PeakOnly", func(t *testing.T) {
		current := types.Price{
			TSStart:       now,
			DollarsPerKWH: 0.38,
		}
		future := []types.Price{
			{TSStart: now.Add(1 * time.Hour), DollarsPerKWH: 0.38},
			{TSStart: now.Add(2 * time.Hour), DollarsPerKWH: 0.35}, // 3¢ drop < 5¢
			{TSStart: now.Add(5 * time.Hour), DollarsPerKWH: 0.34}, // 4¢ drop < 5¢
			// 10 hours later (beyond 8h drop window): price drops by >= 0.05, establishing max - min >= 0.05
			{TSStart: now.Add(10 * time.Hour), DollarsPerKWH: 0.33},
		}
		guidance := formatHomeLoadPriceGuidance(current, future, loc)
		assert.Equal(t, "Rates are currently at today's peak ($0.38/kWh).", guidance)
	})

	t.Run("DropOnly", func(t *testing.T) {
		current := types.Price{
			TSStart:       now,
			DollarsPerKWH: 0.25,
		}
		future := []types.Price{
			{TSStart: now.Add(1 * time.Hour), DollarsPerKWH: 0.38},                   // higher peak later
			{TSStart: time.Date(2026, 9, 19, 20, 0, 0, 0, loc), DollarsPerKWH: 0.12}, // drop
		}
		guidance := formatHomeLoadPriceGuidance(current, future, loc)
		assert.Equal(t, "Consider waiting until 8 PM when rates drop to $0.12/kWh.", guidance)
	})

	t.Run("CheapestRate", func(t *testing.T) {
		current := types.Price{
			TSStart:       now,
			DollarsPerKWH: 0.10,
		}
		future := []types.Price{
			{TSStart: now.Add(1 * time.Hour), DollarsPerKWH: 0.35},
		}
		guidance := formatHomeLoadPriceGuidance(current, future, loc)
		assert.Empty(t, guidance)
	})

	t.Run("SmallDropIgnored", func(t *testing.T) {
		current := types.Price{
			TSStart:       now,
			DollarsPerKWH: 0.22,
		}
		future := []types.Price{
			{TSStart: now.Add(1 * time.Hour), DollarsPerKWH: 0.19}, // 3¢ drop < 5¢
		}
		guidance := formatHomeLoadPriceGuidance(current, future, loc)
		assert.Empty(t, guidance)
	})

	t.Run("NonZeroMinuteFormatting", func(t *testing.T) {
		current := types.Price{
			TSStart:       now,
			DollarsPerKWH: 0.30,
		}
		future := []types.Price{
			{TSStart: time.Date(2026, 9, 19, 20, 30, 0, 0, loc), DollarsPerKWH: 0.12}, // 8:30 PM drop
		}
		guidance := formatHomeLoadPriceGuidance(current, future, loc)
		assert.Contains(t, guidance, "Consider waiting until 8:30 PM when rates drop to $0.12/kWh.")
	})

	t.Run("isCheapestRateOfDay", func(t *testing.T) {
		current := types.Price{
			TSStart:       now,
			DollarsPerKWH: 0.10,
		}
		future := []types.Price{
			{TSStart: now.Add(1 * time.Hour), DollarsPerKWH: 0.35},
		}
		isCheapest, minPrice, maxPrice := isCheapestRateOfDay(current, future, loc)
		assert.True(t, isCheapest)
		assert.InDelta(t, 0.10, minPrice, 1e-4)
		assert.InDelta(t, 0.35, maxPrice, 1e-4)

		// Flat rate (spread < $0.02)
		flatFuture := []types.Price{
			{TSStart: now.Add(1 * time.Hour), DollarsPerKWH: 0.11},
		}
		isCheapestFlat, minPriceFlat, maxPriceFlat := isCheapestRateOfDay(current, flatFuture, loc)
		assert.False(t, isCheapestFlat)
		assert.InDelta(t, 0.10, minPriceFlat, 1e-4)
		assert.InDelta(t, 0.11, maxPriceFlat, 1e-4)
	})
}

func TestHandleHighHomeLoadNotifications(t *testing.T) {
	loc, err := time.LoadLocation("America/Chicago")
	require.NoError(t, err)

	siteID := "test-site-high-load"
	now := time.Date(2026, 9, 19, 7, 49, 0, 0, loc)

	// 5 days of baseline: morning (6-8 AM) is low (0.5 kW), evening (5-7 PM) has routine dinner cooking (5.5 kW)
	var baseHistory []types.DailyEnergyStats
	for d := 5; d >= 1; d-- {
		dayDate := now.AddDate(0, 0, -d)
		dayStart := time.Date(dayDate.Year(), dayDate.Month(), dayDate.Day(), 0, 0, 0, 0, loc)
		var hourly []types.EnergyStats
		for h := 0; h < 24; h++ {
			hTime := dayStart.Add(time.Duration(h) * time.Hour)
			load := 0.5
			if h >= 17 && h <= 19 {
				load = 5.5
			}
			hourly = append(hourly, types.EnergyStats{
				TSHourStart:   hTime,
				HomeKWH:       load,
				MaxBatterySOC: 80.0,
				MinBatterySOC: 70.0,
			})
		}
		baseHistory = append(baseHistory, types.DailyEnergyStats{
			TSDayStart: dayStart,
			Hourly:     hourly,
		})
	}

	t.Run("RoutineEveningCookingIgnored", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		nowEvening := time.Date(2026, 9, 19, 18, 0, 0, 0, loc)
		srv := createTestNotificationServer(t, mockS, nowEvening)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "medium",
			},
		}

		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          nowEvening,
				HomeKW:             5.5,
				BatterySOC:         50.0,
				BatteryKW:          5.0,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC: 20.0,
			},
			energyHistory: baseHistory,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowEvening)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, nowEvening, getNotifState, nil)
		mockS.AssertExpectations(t)
	})

	t.Run("AbnormalMorningSurgeAlertsWillRunOut", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "low",
			},
		}

		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypeHighHomeLoad {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		// 39% SOC, 20% reserve -> 19% usable * 13.6 kWh = 2.584 kWh.
		// BatteryKW = 10.0 -> hoursRemaining = 0.2584 hr = ~16 min.
		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          now,
				HomeKW:             6.2,
				BatterySOC:         39.0,
				BatteryKW:          10.0,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC: 20.0,
			},
			energyHistory: baseHistory,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, now)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, now, getNotifState, mockUserGetter(user))

		mockS.AssertExpectations(t)
		assert.Equal(t, "⚠️ High Home Load Detected", recordedLog.Title)
		assert.Contains(t, recordedLog.Body, "Large unusual home load detected (6.2 kW). Battery will run out in ~16 min (SOC 39%). Grid will be used.")
		assert.Equal(t, "6.20", recordedLog.Metadata["homeKW"])
		assert.Equal(t, "39.0", recordedLog.Metadata["batterySOC"])
		assert.Equal(t, "16", recordedLog.Metadata["minutesRemaining"])
	})

	t.Run("AtReserveAlertsHasRunOutWithoutDynamicKW", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "medium",
			},
		}

		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypeHighHomeLoad {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          now,
				HomeKW:             6.2,
				BatterySOC:         24.9,
				BatteryKW:          0.0,
				GridKW:             5.66,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC: 25.0,
			},
			energyHistory: baseHistory,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, now)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, now, getNotifState, mockUserGetter(user))

		mockS.AssertExpectations(t)
		assert.Equal(t, "⚠️ High Home Load Detected", recordedLog.Title)
		assert.Equal(t, "Large unusual home load detected (6.2 kW) and battery is at reserve (25% SOC). Grid will be used.", recordedLog.Body)
		assert.NotContains(t, recordedLog.Body, "5.66")
		assert.NotContains(t, recordedLog.Body, "5.7 kW")
		assert.Equal(t, "5.66", recordedLog.Metadata["gridKW"])
	})

	t.Run("PriceGuidance_PeakWithUpcomingDrop", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		nowAfternoon := time.Date(2026, 9, 19, 14, 0, 0, 0, loc) // 2:00 PM -> 8 PM is 6 hours away
		srv := createTestNotificationServer(t, mockS, nowAfternoon)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "medium",
			},
		}

		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypeHighHomeLoad {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          nowAfternoon,
				HomeKW:             6.2,
				BatterySOC:         24.9,
				BatteryKW:          0.0,
				GridKW:             5.66,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC: 25.0,
			},
			energyHistory: baseHistory,
			currentPrice: types.Price{
				TSStart:       nowAfternoon,
				DollarsPerKWH: 0.38,
			},
			futurePrices: []types.Price{
				{TSStart: nowAfternoon.Add(1 * time.Hour), DollarsPerKWH: 0.38},
				{TSStart: time.Date(2026, 9, 19, 20, 0, 0, 0, loc), DollarsPerKWH: 0.12},
			},
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowAfternoon)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, nowAfternoon, getNotifState, mockUserGetter(user))

		mockS.AssertExpectations(t)
		assert.Contains(t, recordedLog.Body, "Rates are currently at today's peak ($0.38/kWh). Consider waiting until 8 PM when rates drop to $0.12/kWh.")
	})

	t.Run("PriceGuidance_CheapestRateOmitsPrice", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "high",
			},
		}

		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypeHighHomeLoad {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          now,
				HomeKW:             6.2,
				BatterySOC:         24.9,
				BatteryKW:          0.0,
				GridKW:             5.66,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC: 25.0,
			},
			energyHistory: baseHistory,
			currentPrice: types.Price{
				TSStart:       now,
				DollarsPerKWH: 0.10,
			},
			futurePrices: []types.Price{
				{TSStart: now.Add(1 * time.Hour), DollarsPerKWH: 0.35},
			},
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, now)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, now, getNotifState, mockUserGetter(user))

		mockS.AssertExpectations(t)
		assert.NotContains(t, recordedLog.Body, "Rates are currently")
		assert.NotContains(t, recordedLog.Body, "Consider waiting")
		assert.NotContains(t, recordedLog.Body, "$0.10")
	})

	t.Run("PriceGuidance_DropLessThanFiveCentsIgnored", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "medium",
			},
		}

		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypeHighHomeLoad {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          now,
				HomeKW:             6.2,
				BatterySOC:         24.9,
				BatteryKW:          0.0,
				GridKW:             5.66,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC: 25.0,
			},
			energyHistory: baseHistory,
			currentPrice: types.Price{
				TSStart:       now,
				DollarsPerKWH: 0.22,
			},
			futurePrices: []types.Price{
				{TSStart: now.Add(1 * time.Hour), DollarsPerKWH: 0.19}, // 3¢ drop < 5¢
			},
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, now)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, now, getNotifState, mockUserGetter(user))

		mockS.AssertExpectations(t)
		assert.NotContains(t, recordedLog.Body, "Consider waiting")
	})

	t.Run("SolarCoverageSuppressed", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "medium",
			},
		}

		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          now,
				HomeKW:             6.2,
				SolarKW:            5.4, // covers load within 1.0 kW tolerance (6.2 - 5.4 = 0.8 <= 1.0)
				BatterySOC:         39.0,
				BatteryKW:          10.0,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC: 20.0,
			},
			energyHistory: baseHistory,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, now)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, now, getNotifState, nil)
		mockS.AssertExpectations(t)
	})

	t.Run("QuietPeriodSuppressed", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "medium",
				QuietPeriods: []types.TimePeriod{
					{
						Hours: []types.UtilityHourPeriod{
							{HourStart: 7, HourEnd: 9}, // 7:49 AM falls within quiet period
						},
					},
				},
			},
		}

		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypeHighHomeLoad && l.Muted {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          now,
				HomeKW:             6.2,
				BatterySOC:         24.9,
				BatteryKW:          0.0,
				GridKW:             5.66,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC: 25.0,
			},
			energyHistory: baseHistory,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, now)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, now, getNotifState, nil)

		mockS.AssertExpectations(t)
		assert.True(t, recordedLog.Muted)
		assert.Equal(t, "⚠️ High Home Load Detected", recordedLog.Title)
	})

	t.Run("CooldownEnforced", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "medium",
			},
		}

		// Existing log delivered 1 hour ago
		existingLog := types.NotificationLog{
			ID:        "prev-log-id",
			TSCreated: now.Add(-1 * time.Hour),
			UserID:    "user1@test.com",
			Type:      types.NotificationTypeHighHomeLoad,
			Success:   true,
			Muted:     false,
		}

		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{existingLog}, nil).Once()

		// Scenario A: Still "will_run_out" -> suppressed by cooldown
		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          now,
				HomeKW:             6.2,
				BatterySOC:         39.0,
				BatteryKW:          10.0,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC: 20.0,
			},
			energyHistory: baseHistory,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, now)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, now, getNotifState, nil)
		mockS.AssertExpectations(t)

		// Scenario B: State transitioned to "at_reserve" -> escalation bypass removed, strictly suppressed by cooldown!
		mockS2 := &storagemock.MockDatabase{}
		srv2 := createTestNotificationServer(t, mockS2, now)

		mockS2.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{existingLog}, nil).Once()

		dataAtReserve := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          now,
				HomeKW:             6.2,
				BatterySOC:         24.9,
				BatteryKW:          0.0,
				GridKW:             5.66,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC: 25.0,
			},
			energyHistory: baseHistory,
		}

		getNotifState2 := srv2.newSiteRecentNotificationsFetcher(context.Background(), siteID, now)
		srv2.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, dataAtReserve, now, getNotifState2, nil)

		mockS2.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS2.AssertExpectations(t)

		// Scenario C: Already sent alert 7 hours ago (> 6h cooldown) -> notification allowed!
		mockS3 := &storagemock.MockDatabase{}
		srv3 := createTestNotificationServer(t, mockS3, now)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")
		oldLog := existingLog
		oldLog.TSCreated = now.Add(-7 * time.Hour)
		mockS3.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{oldLog}, nil).Once()

		var recordedLog types.NotificationLog
		mockS3.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypeHighHomeLoad {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		getNotifState3 := srv3.newSiteRecentNotificationsFetcher(context.Background(), siteID, now)
		srv3.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, dataAtReserve, now, getNotifState3, mockUserGetter(user))

		mockS3.AssertExpectations(t)
		assert.Contains(t, recordedLog.Body, "and battery is at reserve (25% SOC). Grid will be used.")
	})

	t.Run("CheapestRateOfDay_SuppressedForLowAndMedium", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "medium",
			},
			"user2@test.com": {
				HighHomeLoadAlert: "low",
			},
		}

		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          now,
				HomeKW:             6.2,
				BatterySOC:         24.9,
				BatteryKW:          0.0,
				GridKW:             5.66,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC: 25.0,
			},
			energyHistory: baseHistory,
			currentPrice: types.Price{
				TSStart:       now,
				DollarsPerKWH: 0.10, // Cheapest rate of the day ($0.10 vs future $0.35)
			},
			futurePrices: []types.Price{
				{TSStart: now.Add(1 * time.Hour), DollarsPerKWH: 0.35},
			},
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, now)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, now, getNotifState, nil)

		// Neither GetUser nor AppendNotificationLogs should be called because low and medium sensitivity
		// are suppressed during the day's cheapest rate period.
		mockS.AssertExpectations(t)
	})

	t.Run("EVChargingStandby_NighttimeEVChargingSuppressed", func(t *testing.T) {
		nowNight := time.Date(2026, 9, 19, 23, 15, 0, 0, loc) // 11:15 PM (within 20:00-06:59 nighttime window)
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowNight)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "high",
			},
		}

		// HomeKW = 9.6 kW (Level 2 EV charger) above 0.5 kW baseline (+9.1 kW step >= 3.5 kW)
		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          nowNight,
				HomeKW:             9.6,
				BatterySOC:         39.0,
				BatteryKW:          9.6,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC:     20.0,
				EVChargingStandby: true,
			},
			energyHistory: baseHistory,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowNight)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, nowNight, getNotifState, nil)

		// Suppressed because EVChargingStandby is enabled during nighttime hours and active EV charging is detected
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("EVChargingStandby_NighttimeNonEVHighLoadNotSuppressed", func(t *testing.T) {
		nowNight := time.Date(2026, 9, 19, 22, 15, 0, 0, loc) // 10:15 PM (within 20:00-06:59 nighttime window)
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowNight)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "medium",
			},
		}

		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypeHighHomeLoad {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		// HomeKW = 4.6 kW (dryer + oven/heater, above 4.5 kW medium threshold, but below 4.8 kW EVMinThresholdKW)
		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          nowNight,
				HomeKW:             4.6,
				BatterySOC:         35.0,
				BatteryKW:          4.6,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC:     20.0,
				EVChargingStandby: true,
			},
			energyHistory: baseHistory,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowNight)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, nowNight, getNotifState, mockUserGetter(user))

		// Not suppressed: EVChargingStandby does not blanket-ignore non-EV nighttime high loads
		mockS.AssertExpectations(t)
		assert.Contains(t, recordedLog.Body, "Large unusual home load detected (4.6 kW)")
	})

	t.Run("EVChargingStandby_FastChargerSiteDoesNotSuppressMidTierApplianceLoad", func(t *testing.T) {
		nowNight := time.Date(2026, 9, 19, 22, 15, 0, 0, loc) // 10:15 PM (within 20:00-06:59 nighttime window)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		// Build 5-day history (120 hours >= 72) with two nights of 11.4 kWh charging at 01:00-02:00,
		// raising adaptive EV thresholds to 6.8 / 5.4 kW, plus an in-progress 22:00 bucket.
		fastChargerHistory := make([]types.DailyEnergyStats, len(baseHistory))
		for i, day := range baseHistory {
			copiedHourly := make([]types.EnergyStats, len(day.Hourly))
			copy(copiedHourly, day.Hourly)
			if i == 1 || i == 3 {
				copiedHourly[1].HomeKWH = 11.4
				copiedHourly[2].HomeKWH = 11.4
			}
			fastChargerHistory[i] = types.DailyEnergyStats{
				TSDayStart: day.TSDayStart,
				Hourly:     copiedHourly,
			}
		}
		dayStart := time.Date(2026, 9, 19, 0, 0, 0, 0, loc)
		var todayHourly []types.EnergyStats
		for h := 0; h <= 21; h++ {
			load := 0.5
			if h >= 18 && h <= 21 {
				load = 8.0
			}
			todayHourly = append(todayHourly, types.EnergyStats{
				TSHourStart:   dayStart.Add(time.Duration(h) * time.Hour),
				HomeKWH:       load,
				MaxBatterySOC: 80.0,
				MinBatterySOC: 70.0,
			})
		}
		todayHourly = append(todayHourly, types.EnergyStats{
			TSHourStart:   dayStart.Add(22 * time.Hour), // In-progress current hour bucket
			HomeKWH:       4.9,
			MaxBatterySOC: 80.0,
			MinBatterySOC: 70.0,
		})
		fastChargerHistory = append(fastChargerHistory, types.DailyEnergyStats{
			TSDayStart: dayStart,
			Hourly:     todayHourly,
		})

		t.Run("ApplianceSpikeBelow68KWNotSuppressed", func(t *testing.T) {
			mockS := &storagemock.MockDatabase{}
			srv := createTestNotificationServer(t, mockS, nowNight)
			notifications := map[string]types.UserNotificationSettings{
				"user1@test.com": {
					HighHomeLoadAlert: "medium",
				},
			}
			mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

			var recordedLog types.NotificationLog
			mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
				if len(logs) != 1 {
					return false
				}
				l := logs[0]
				if l.Type == types.NotificationTypeHighHomeLoad {
					recordedLog = l
					return true
				}
				return false
			})).Return(nil).Once()

			data := &dataForNotifications{
				status: types.SystemStatus{
					Timestamp:          nowNight,
					HomeKW:             5.6, // Above 4.5 kW medium threshold, below 6.8 kW adaptive EV threshold
					BatterySOC:         35.0,
					BatteryKW:          5.6,
					BatteryCapacityKWH: 13.6,
				},
				settings: types.Settings{
					MinBatterySOC:     20.0,
					EVChargingStandby: true,
				},
				energyHistory: fastChargerHistory,
			}

			getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowNight)
			srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, nowNight, getNotifState, mockUserGetter(user))
			mockS.AssertExpectations(t)
			assert.Contains(t, recordedLog.Body, "Large unusual home load detected (5.6 kW)")
		})

		t.Run("ActualEVChargeWithPartialCurrentHourStillSuppressed", func(t *testing.T) {
			mockS := &storagemock.MockDatabase{}
			srv := createTestNotificationServer(t, mockS, nowNight)
			notifications := map[string]types.UserNotificationSettings{
				"user1@test.com": {
					HighHomeLoadAlert: "high",
				},
			}
			data := &dataForNotifications{
				status: types.SystemStatus{
					Timestamp:          nowNight,
					HomeKW:             9.6, // Fast EV charge (>= 6.8 kW, +9.1 kW step >= 5.4 kW once 22:00 partial bucket excluded)
					BatterySOC:         39.0,
					BatteryKW:          9.6,
					BatteryCapacityKWH: 13.6,
				},
				settings: types.Settings{
					MinBatterySOC:     20.0,
					EVChargingStandby: true,
				},
				energyHistory: fastChargerHistory,
			}

			getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowNight)
			srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, nowNight, getNotifState, nil)
			mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
			mockS.AssertExpectations(t)
		})

		t.Run("EveryNightEVChargingWithStandbyStillAdaptsThreshold", func(t *testing.T) {
			// When a 48A charger charges all 7/7 nights at 01:00-02:00 with EVChargingStandby=true,
			// notifications still adapt to 6.8/5.4 kW via DetectEVCharging so 5.6 kW alerts.
			everyNightHistory := make([]types.DailyEnergyStats, len(baseHistory))
			for i, day := range baseHistory {
				copiedHourly := make([]types.EnergyStats, len(day.Hourly))
				copy(copiedHourly, day.Hourly)
				copiedHourly[1].HomeKWH = 11.4
				copiedHourly[2].HomeKWH = 11.4
				everyNightHistory[i] = types.DailyEnergyStats{
					TSDayStart: day.TSDayStart,
					Hourly:     copiedHourly,
				}
			}

			mockS := &storagemock.MockDatabase{}
			srv := createTestNotificationServer(t, mockS, nowNight)
			notifications := map[string]types.UserNotificationSettings{
				"user1@test.com": {
					HighHomeLoadAlert: "medium",
				},
			}
			mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

			var recordedLog types.NotificationLog
			mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
				if len(logs) != 1 {
					return false
				}
				l := logs[0]
				if l.Type == types.NotificationTypeHighHomeLoad {
					recordedLog = l
					return true
				}
				return false
			})).Return(nil).Once()

			data := &dataForNotifications{
				status: types.SystemStatus{
					Timestamp:          nowNight,
					HomeKW:             5.6,
					BatterySOC:         35.0,
					BatteryKW:          5.6,
					BatteryCapacityKWH: 13.6,
				},
				settings: types.Settings{
					MinBatterySOC:     20.0,
					EVChargingStandby: true,
				},
				energyHistory: everyNightHistory,
			}

			getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowNight)
			srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, nowNight, getNotifState, mockUserGetter(user))
			mockS.AssertExpectations(t)
			assert.Contains(t, recordedLog.Body, "Large unusual home load detected (5.6 kW)")
		})
	})

	t.Run("EVChargingStandby_PrefersLiveESSTimeLocationOverSavedSettingsESSTimeZone", func(t *testing.T) {
		// Live ESS status reports America/Chicago (22:15 CDT, within 20:00-06:59 nighttime window),
		// while saved settings.ESSTimeZone has Pacific/Honolulu (17:15 HST, daytime).
		// Must trust live status.TimeLocation over stale saved settings.ESSTimeZone.
		nowNight := time.Date(2026, 9, 19, 22, 15, 0, 0, loc) // 22:15 CDT = 17:15 HST
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowNight)
		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "high",
			},
		}
		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          nowNight,
				TimeLocation:       loc.String(),
				HomeKW:             9.6,
				BatterySOC:         39.0,
				BatteryKW:          9.6,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC:     20.0,
				EVChargingStandby: true,
				ESSTimeZone:       "Pacific/Honolulu",
			},
			energyHistory: baseHistory,
		}
		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowNight)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, nowNight, getNotifState, nil)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("EVChargingStandby_DaytimeHighLoadNotSuppressed", func(t *testing.T) {
		nowDaytime := time.Date(2026, 9, 19, 14, 15, 0, 0, loc) // 2:15 PM (outside 20:00-06:59 nighttime window)
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, nowDaytime)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "medium",
			},
		}

		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypeHighHomeLoad {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          nowDaytime,
				HomeKW:             8.5,
				BatterySOC:         39.0,
				BatteryKW:          8.5,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC:     20.0,
				EVChargingStandby: true,
			},
			energyHistory: baseHistory,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowDaytime)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, nowDaytime, getNotifState, mockUserGetter(user))

		// Not suppressed during daytime when battery is draining
		mockS.AssertExpectations(t)
		assert.Contains(t, recordedLog.Body, "Large unusual home load detected (8.5 kW)")
	})

	t.Run("IntermittentHistoricalEVSpikesIgnoredInTODBaseline", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "medium",
			},
		}

		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypeHighHomeLoad {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		// Build 5 days of history where 2 of the 5 days had 9.6 kW EV charging across hours 6, 7, 8.
		// Without filtering EV spikes in calculateTODHomeLoadBaseline, the 90th percentile of todLoads
		// would be 9.6 kW (pTOD = 12.48 kW), masking a 5.5 kW unusual household load on non-EV days.
		var evHistory []types.DailyEnergyStats
		for d := 5; d >= 1; d-- {
			dayDate := now.AddDate(0, 0, -d)
			dayStart := time.Date(dayDate.Year(), dayDate.Month(), dayDate.Day(), 0, 0, 0, 0, loc)
			var hourly []types.EnergyStats
			for h := 0; h < 24; h++ {
				hTime := dayStart.Add(time.Duration(h) * time.Hour)
				load := 0.5
				if (d == 2 || d == 4) && h >= 6 && h <= 8 {
					load = 9.6
				}
				hourly = append(hourly, types.EnergyStats{
					TSHourStart:   hTime,
					HomeKWH:       load,
					MaxBatterySOC: 80.0,
					MinBatterySOC: 60.0,
				})
			}
			evHistory = append(evHistory, types.DailyEnergyStats{
				TSDayStart: dayStart,
				Hourly:     hourly,
			})
		}

		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          now,
				HomeKW:             5.5,
				BatterySOC:         39.0,
				BatteryKW:          5.5,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC: 20.0,
			},
			energyHistory: evHistory,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, now)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, now, getNotifState, mockUserGetter(user))

		mockS.AssertExpectations(t)
		assert.Contains(t, recordedLog.Body, "Large unusual home load detected (5.5 kW)")
	})

	t.Run("DayOne_NoPriorDaysIgnored", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "high",
			},
		}

		// Only today's hours in history, no prior days
		todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
		dayOneHistory := []types.DailyEnergyStats{
			{
				TSDayStart: todayStart,
				Hourly: []types.EnergyStats{
					{TSHourStart: todayStart.Add(6 * time.Hour), HomeKWH: 1.0},
					{TSHourStart: todayStart.Add(7 * time.Hour), HomeKWH: 1.0},
				},
			},
		}

		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          now,
				HomeKW:             6.2,
				BatterySOC:         39.0,
				BatteryKW:          10.0,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC: 20.0,
			},
			energyHistory: dayOneHistory,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, now)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, now, getNotifState, nil)

		// Suppressed because day 1 has no prior days to establish reliable baselines
		mockS.AssertExpectations(t)
	})

	t.Run("AtReserve_SkipsSustainedCheck", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "medium",
			},
		}

		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypeHighHomeLoad {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		// Prior hour in baseHistory at 6 AM was only 0.5 kW (not sustained), but battery is at reserve with GridKW >= 1.0 (1.2 kW)
		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          now,
				HomeKW:             6.2,
				BatterySOC:         25.0, // Exactly at reserve
				BatteryKW:          0.0,
				GridKW:             1.2, // Modest grid draw >= 1.0 kW
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC: 25.0,
			},
			energyHistory: baseHistory,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, now)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, now, getNotifState, mockUserGetter(user))

		mockS.AssertExpectations(t)
		assert.Contains(t, recordedLog.Body, "and battery is at reserve (25% SOC). Grid will be used.")
	})

	t.Run("WillRunOut_SuppressedWhenMoreThanOneHourRemaining", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "medium",
			},
		}

		// Battery has usable energy and discharge rate results in > 1 hour remaining (1.7 hrs)
		// usableKWH = (45 - 20) * 13.6 / 100 = 3.4 kWh. BatteryKW = 2.0 kW -> hoursRemaining = 3.4 / 2.0 = 1.7 hrs
		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          now,
				HomeKW:             6.2,
				BatterySOC:         45.0,
				BatteryKW:          2.0,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC: 20.0,
			},
			energyHistory: baseHistory,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, now)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, now, getNotifState, nil)

		// Suppressed because hours remaining (1.7h) > 1.0 hour limit
		mockS.AssertExpectations(t)
	})

	// Create 5 days of history where battery was chronically at reserve (20% SOC)
	var chronicHistory []types.DailyEnergyStats
	for d := 5; d >= 1; d-- {
		dayDate := now.AddDate(0, 0, -d)
		dayStart := time.Date(dayDate.Year(), dayDate.Month(), dayDate.Day(), 0, 0, 0, 0, loc)
		var hourly []types.EnergyStats
		for h := 0; h < 24; h++ {
			hTime := dayStart.Add(time.Duration(h) * time.Hour)
			hourly = append(hourly, types.EnergyStats{
				TSHourStart:   hTime,
				HomeKWH:       0.5,
				MaxBatterySOC: 20.0,
				MinBatterySOC: 20.0,
			})
		}
		chronicHistory = append(chronicHistory, types.DailyEnergyStats{
			TSDayStart: dayStart,
			Hourly:     hourly,
		})
	}

	t.Run("ChronicReserve_SuppressedForAtReserve", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "medium",
			},
		}

		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          now,
				HomeKW:             6.2,
				BatterySOC:         20.0, // At reserve
				BatteryKW:          0.0,
				GridKW:             5.0,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC: 20.0,
			},
			energyHistory: chronicHistory,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, now)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, now, getNotifState, nil)

		// Suppressed because site is chronically at reserve (reserve ratio 1.0 >= 0.35)
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("ChronicReserve_SuppressedForWillRunOut", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "medium",
			},
		}

		// Battery is above reserve (39% SOC, 20% reserve -> usable 2.58 kWh >= 1.5 kWh floor)
		// Discharging at 10 kW -> will run out in ~15 min.
		// BUT the site is chronically at reserve (20% SOC) around this time of day across prior days.
		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          now,
				HomeKW:             6.2,
				BatterySOC:         39.0,
				BatteryKW:          10.0,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC: 20.0,
			},
			energyHistory: chronicHistory,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, now)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, now, getNotifState, nil)

		// Suppressed because site is chronically at reserve around this time of day even though will_run_out is true
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("ConservativeProfile_IncludesReserveBuffer", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "medium",
			},
		}

		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypeHighHomeLoad {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		// Base MinBatterySOC is 20%. OptimizationProfile is "conservative" -> adds 10% buffer -> effective reserve is 30%.
		// Battery is at 30% SOC with GridKW = 5.0 (at effective reserve).
		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          now,
				HomeKW:             6.2,
				BatterySOC:         30.0, // At effective reserve (20% + 10% buffer)
				BatteryKW:          0.0,
				GridKW:             5.0,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC:       20.0,
				OptimizationProfile: "conservative",
			},
			energyHistory: baseHistory,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, now)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, now, getNotifState, mockUserGetter(user))

		mockS.AssertExpectations(t)
		assert.Contains(t, recordedLog.Body, "and battery is at reserve (30% SOC). Grid will be used.")
	})

	t.Run("UsableFloor_SuppressedWhenLessThan1Point5KWH", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "medium",
			},
		}

		// Battery is above reserve (25.5% vs 20% reserve -> usable = 5.5% * 13.6 = 0.748 kWh < 1.5 kWh floor)
		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          now,
				HomeKW:             6.2,
				BatterySOC:         25.5,
				BatteryKW:          5.0,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC: 20.0,
			},
			energyHistory: baseHistory,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, now)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, now, getNotifState, nil)

		// Suppressed because usable energy (0.748 kWh) < 1.5 kWh floor
		mockS.AssertNotCalled(t, "AppendNotificationLogs", mock.Anything, mock.Anything, mock.Anything)
		mockS.AssertExpectations(t)
	})

	t.Run("VariableReserveSchedule_DynamicReserveRatio", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		srv := createTestNotificationServer(t, mockS, now)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "medium",
			},
		}

		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypeHighHomeLoad {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		// 5 days of history:
		// Overnight (hours 0-6): battery was at 50% SOC (at night reserve of 50%)
		// Daytime (hours 6-24): battery was at 30% SOC (above day reserve of 20%)
		var variableHistory []types.DailyEnergyStats
		for d := 5; d >= 1; d-- {
			dayDate := now.AddDate(0, 0, -d)
			dayStart := time.Date(dayDate.Year(), dayDate.Month(), dayDate.Day(), 0, 0, 0, 0, loc)
			var hourly []types.EnergyStats
			for h := 0; h < 24; h++ {
				hTime := dayStart.Add(time.Duration(h) * time.Hour)
				soc := 30.0
				if h < 6 {
					soc = 50.0
				}
				hourly = append(hourly, types.EnergyStats{
					TSHourStart:   hTime,
					HomeKWH:       0.5,
					MaxBatterySOC: soc,
					MinBatterySOC: soc,
				})
			}
			variableHistory = append(variableHistory, types.DailyEnergyStats{
				TSDayStart: dayStart,
				Hourly:     hourly,
			})
		}

		// Current time is 7:49 AM (daytime, reserve is 20%).
		// Battery is at 20% SOC with GridKW = 5.0 (at reserve).
		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          now,
				HomeKW:             6.2,
				BatterySOC:         20.0, // At day reserve (20%)
				BatteryKW:          0.0,
				GridKW:             5.0,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC: 20.0,
				MinBatterySOCPeriods: []types.MinBatterySOCPeriod{
					{
						TimePeriod:    types.TimePeriod{Hours: []types.UtilityHourPeriod{{HourStart: 0, HourEnd: 6}}},
						MinBatterySOC: 50.0,
					},
					{
						TimePeriod:    types.TimePeriod{Hours: []types.UtilityHourPeriod{{HourStart: 6, HourEnd: 24}}},
						MinBatterySOC: 20.0,
					},
				},
			},
			energyHistory: variableHistory,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, now)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, now, getNotifState, mockUserGetter(user))

		// Chronic reserve ratio is 6/24 = 25% < 35%, so alert should be sent (not suppressed)
		mockS.AssertExpectations(t)
		assert.Contains(t, recordedLog.Body, "and battery is at reserve (20% SOC). Grid will be used.")
	})

	t.Run("VariableReserveSchedule_WillRunOutUpcomingReserveJump", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		nowAfternoon := time.Date(2026, 9, 19, 15, 50, 0, 0, loc) // 3:50 PM
		srv := createTestNotificationServer(t, mockS, nowAfternoon)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "medium",
			},
		}

		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Once()

		var recordedLog types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			if len(logs) != 1 {
				return false
			}
			l := logs[0]
			if l.Type == types.NotificationTypeHighHomeLoad {
				recordedLog = l
				return true
			}
			return false
		})).Return(nil).Once()

		// Reserve schedule: 0-16 is 20%, 16-24 is 50%.
		// At 3:50 PM, battery is at 35% SOC (well above current 20% reserve).
		// Discharging at 6.0 kW with capacity 13.6 kWh.
		// In 10 minutes (at 4:00 PM), reserve jumps to 50%.
		// At 4:00 PM, battery SOC drops from 35% by (6kW * 10/60h / 13.6kWh * 100) = 7.35% -> ~27.65% SOC.
		// Since 27.65% <= 50%, battery hits reserve at minute 10!
		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          nowAfternoon,
				HomeKW:             6.2,
				BatterySOC:         35.0,
				BatteryKW:          6.0,
				BatteryCapacityKWH: 13.6,
			},
			settings: types.Settings{
				MinBatterySOC: 20.0,
				MinBatterySOCPeriods: []types.MinBatterySOCPeriod{
					{
						TimePeriod:    types.TimePeriod{Hours: []types.UtilityHourPeriod{{HourStart: 0, HourEnd: 16}}},
						MinBatterySOC: 20.0,
					},
					{
						TimePeriod:    types.TimePeriod{Hours: []types.UtilityHourPeriod{{HourStart: 16, HourEnd: 24}}},
						MinBatterySOC: 50.0,
					},
				},
			},
			energyHistory: baseHistory,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(context.Background(), siteID, nowAfternoon)
		srv.handleHighHomeLoadNotifications(context.Background(), siteID, notifications, data, nowAfternoon, getNotifState, mockUserGetter(user))

		mockS.AssertExpectations(t)
		assert.Contains(t, recordedLog.Body, "Battery will run out in ~10 min (SOC 35%). Grid will be used.")
		assert.Equal(t, "10", recordedLog.Metadata["minutesRemaining"])
	})

	t.Run("RateBasedReserve_Spanning30MinAndMultiHourIntervals_MatchesViaContains", func(t *testing.T) {
		mockS := &storagemock.MockDatabase{}
		// 15:20 local time: currentPrice is 15:00-15:30 (Shoulder, $0.20, 20% reserve),
		// next futurePrice is a multi-hour spanning :30 interval 15:30-17:30 (Peak, $0.40, 50% reserve),
		// followed by an Off-Peak interval 23:00-24:00 ($0.08) so currentPrice is not the cheapest rate of the day.
		// At 15:30 (minute 10), battery is still in hour 15; using fp.Contains(tSim) matches the :30 boundary cleanly.
		nowSpan := time.Date(2026, 9, 19, 15, 20, 0, 0, loc)
		srv := createTestNotificationServer(t, mockS, nowSpan)
		user := createTestPushUser(t, "user1@test.com", testPushBaseURL+"/push/user1")

		notifications := map[string]types.UserNotificationSettings{
			"user1@test.com": {
				HighHomeLoadAlert: "medium",
			},
		}

		mockS.On("GetNotificationLogs", mock.Anything, siteID, mock.Anything, mock.Anything).Return([]types.NotificationLog{}, nil).Twice()

		var recordedLogs []types.NotificationLog
		mockS.On("AppendNotificationLogs", mock.Anything, siteID, mock.MatchedBy(func(logs []types.NotificationLog) bool {
			return len(logs) == 1 && logs[0].Type == types.NotificationTypeHighHomeLoad
		})).Run(func(args mock.Arguments) {
			recordedLogs = append(recordedLogs, args.Get(2).([]types.NotificationLog)...)
		}).Return(nil).Twice()

		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelError}))
		testCtx := log.With(context.Background(), logger)

		data := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          nowSpan,
				HomeKW:             6.2,
				BatterySOC:         35.0,
				BatteryKW:          6.0,
				BatteryCapacityKWH: 13.6,
			},
			currentPrice: types.Price{
				TSStart:       time.Date(2026, 9, 19, 15, 0, 0, 0, loc),
				TSEnd:         time.Date(2026, 9, 19, 15, 30, 0, 0, loc),
				DollarsPerKWH: 0.20,
				PeriodName:    "Shoulder",
			},
			futurePrices: []types.Price{
				{
					TSStart:       time.Date(2026, 9, 19, 15, 30, 0, 0, loc),
					TSEnd:         time.Date(2026, 9, 19, 17, 30, 0, 0, loc),
					DollarsPerKWH: 0.40,
					PeriodName:    "Peak",
				},
				{
					TSStart:       time.Date(2026, 9, 19, 23, 0, 0, 0, loc),
					TSEnd:         time.Date(2026, 9, 20, 0, 0, 0, 0, loc),
					DollarsPerKWH: 0.08,
					PeriodName:    "Off-Peak",
				},
			},
			settings: types.Settings{
				MinBatterySOC: 20.0,
				MinBatterySOCPeriods: []types.MinBatterySOCPeriod{
					{UtilityPeriodName: "Off-Peak", MinBatterySOC: 20.0},
					{UtilityPeriodName: "Shoulder", MinBatterySOC: 20.0},
					{UtilityPeriodName: "Peak", MinBatterySOC: 50.0},
				},
			},
			energyHistory: baseHistory,
		}

		getNotifState := srv.newSiteRecentNotificationsFetcher(testCtx, siteID, nowSpan)
		srv.handleHighHomeLoadNotifications(testCtx, siteID, notifications, data, nowSpan, getNotifState, mockUserGetter(user))

		// Second scenario: now is 15:50 inside multi-hour spanning :30 currentPrice (15:30-17:30, Peak, 50% reserve).
		// Battery starts at 62% SOC discharging at 6.0 kW; it crosses 16:00 (still inside 15:30-17:30) and hits 50% at ~17 min.
		// Previously fpLocal.Hour() == tSim.Hour() failed at 16:00 and fell back to 20% MinBatterySOC with ERROR logs.
		nowMultiHour := time.Date(2026, 9, 19, 15, 50, 0, 0, loc)
		srv2 := createTestNotificationServer(t, mockS, nowMultiHour)
		data2 := &dataForNotifications{
			status: types.SystemStatus{
				Timestamp:          nowMultiHour,
				HomeKW:             6.2,
				BatterySOC:         62.0,
				BatteryKW:          6.0,
				BatteryCapacityKWH: 13.6,
			},
			currentPrice: types.Price{
				TSStart:       time.Date(2026, 9, 19, 15, 30, 0, 0, loc),
				TSEnd:         time.Date(2026, 9, 19, 17, 30, 0, 0, loc),
				DollarsPerKWH: 0.40,
				PeriodName:    "Peak",
			},
			futurePrices: []types.Price{
				{
					TSStart:       time.Date(2026, 9, 19, 17, 30, 0, 0, loc),
					TSEnd:         time.Date(2026, 9, 19, 23, 0, 0, 0, loc),
					DollarsPerKWH: 0.20,
					PeriodName:    "Shoulder",
				},
				{
					TSStart:       time.Date(2026, 9, 19, 23, 0, 0, 0, loc),
					TSEnd:         time.Date(2026, 9, 20, 0, 0, 0, 0, loc),
					DollarsPerKWH: 0.08,
					PeriodName:    "Off-Peak",
				},
			},
			settings:      data.settings,
			energyHistory: baseHistory,
		}
		getNotifState2 := srv2.newSiteRecentNotificationsFetcher(testCtx, siteID, nowMultiHour)
		srv2.handleHighHomeLoadNotifications(testCtx, siteID, notifications, data2, nowMultiHour, getNotifState2, mockUserGetter(user))

		mockS.AssertExpectations(t)
		assert.Empty(t, logBuf.String(), "should not log any errors when matching spanning :30 / multi-hour price intervals")
		if assert.Len(t, recordedLogs, 2) {
			assert.Contains(t, recordedLogs[0].Body, "Battery will run out in ~10 min (SOC 35%). Grid will be used.")
			assert.Equal(t, "10", recordedLogs[0].Metadata["minutesRemaining"])
			assert.Contains(t, recordedLogs[1].Body, "Battery will run out in ~17 min (SOC 62%). Grid will be used.")
			assert.Equal(t, "17", recordedLogs[1].Metadata["minutesRemaining"])
		}
	})

	t.Run("calculateTODReserveRatio", func(t *testing.T) {
		t.Run("InsufficientData", func(t *testing.T) {
			ratio, ok := calculateTODReserveRatio(nil, now, loc, 20.0)
			assert.False(t, ok)
			assert.Equal(t, 0.0, ratio)
		})

		t.Run("WindowFilteringAndRatio", func(t *testing.T) {
			// Construct 3 days of history
			// At targetHour (7), window is hours 6, 7, 8.
			// Day 1: hours 6, 7, 8 have SOC 20 (reserve). Other hours (e.g. 12) have SOC 80.
			// Day 2: hours 6, 7 have SOC 20 (reserve), hour 8 has SOC 60 (above reserve).
			// Day 3: hours 6, 7, 8 have SOC 60 (above reserve).
			// Total window samples: 3 * 3 = 9 hours.
			// Reserve hours: Day 1 (3) + Day 2 (2) + Day 3 (0) = 5 hours.
			// Expected ratio: 5 / 9 = ~0.555
			var testHistory []types.DailyEnergyStats
			for d := 3; d >= 1; d-- {
				dayDate := now.AddDate(0, 0, -d)
				dayStart := time.Date(dayDate.Year(), dayDate.Month(), dayDate.Day(), 0, 0, 0, 0, loc)
				var hourly []types.EnergyStats
				for h := 0; h < 24; h++ {
					hTime := dayStart.Add(time.Duration(h) * time.Hour)
					soc := 60.0
					if d == 3 && (h >= 6 && h <= 8) {
						soc = 20.0
					} else if d == 2 && (h == 6 || h == 7) {
						soc = 20.0
					}
					hourly = append(hourly, types.EnergyStats{
						TSHourStart:   hTime,
						MaxBatterySOC: soc,
						MinBatterySOC: soc,
					})
				}
				testHistory = append(testHistory, types.DailyEnergyStats{
					TSDayStart: dayStart,
					Hourly:     hourly,
				})
			}

			ratio, ok := calculateTODReserveRatio(testHistory, now, loc, 20.0)
			require.True(t, ok)
			assert.InDelta(t, 5.0/9.0, ratio, 1e-4)
		})
	})
}
