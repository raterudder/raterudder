package ess

import (
	"bytes"
	"context"
	"crypto"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/levenlabs/go-lflag"
	"github.com/raterudder/raterudder/pkg/common"
	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/types"
	"golang.org/x/time/rate"
)

// from: https://developer.tesla.com/docs/fleet-api/authentication/overview#scopes
const teslaScopes = "openid offline_access energy_cmds energy_device_data"

const (
	teslaExportRuleBatteryOk = "battery_ok"
	teslaExportRulePvOnly    = "pv_only"
	teslaExportRuleNever     = "never"

	// teslaMinRateSpreadDollars defines the minimum difference ($/kWh) between on-peak and off-peak buy rates
	// required to strongly incentivize Powerwall's Time-Based Control optimization to discharge or export.
	teslaMinRateSpreadDollars = 0.15
)

type baseTesla struct {
	clientID     string
	clientSecret string
	keyPEM       string
	pubPEM       string
	baseURLs     map[string]string
	tokenURL     string
	authURL      string
	client       *http.Client
}

func configuredBaseTesla() *baseTesla {
	teslaClientID := lflag.String("tesla-client-id", "", "Tesla Fleet API Client ID")
	teslaClientSecret := lflag.String("tesla-client-secret", "", "Tesla Fleet API Client Secret")
	teslaKeyPEM := lflag.String("tesla-key-pem", "", "Tesla private key in PEM format")
	teslaBaseURLs := map[string]string{
		// from: https://developer.tesla.com/docs/fleet-api/getting-started/regions-countries#base-urls-by-region
		"NA": "https://fleet-api.prd.na.vn.cloud.tesla.com",
		"EU": "https://fleet-api.prd.eu.vn.cloud.tesla.com",
	}
	lflag.JSON(&teslaBaseURLs, "tesla-base-urls", teslaBaseURLs, "JSON map of Region to Base URL for the Tesla API")

	b := baseTesla{ //nolint:gosec // public OAuth token endpoint URL, not a credential
		baseURLs: teslaBaseURLs,
		tokenURL: "https://fleet-auth.prd.vn.cloud.tesla.com/oauth2/v3/token",
		authURL:  "https://auth.tesla.com/oauth2/v3/authorize",
		client:   common.HTTPClient(10 * time.Second),
	}
	lflag.Do(func() {
		b.clientID = *teslaClientID
		b.clientSecret = *teslaClientSecret
		b.keyPEM = *teslaKeyPEM

		b.baseURLs = teslaBaseURLs

		if b.clientID != "" && b.clientSecret != "" {
			if b.keyPEM == "" {
				log.Ctx(context.Background()).Error("missing tesla-key-pem")
				os.Exit(1)
			}
			var err error
			b.pubPEM, err = publicKeyPEMFromPrivate(b.keyPEM)
			if err != nil {
				log.Ctx(context.Background()).Error("failed to parse tesla-key-pem", slog.Any("error", err))
				os.Exit(1)
			}
		}
	})
	return &b
}

func publicKeyPEMFromPrivate(pk string) (string, error) {
	block, _ := pem.Decode([]byte(pk))
	if block == nil {
		return "", errors.New("failed to find PEM-encoded block")
	}

	var s crypto.Signer
	switch block.Type {
	case "RSA PRIVATE KEY":
		var err error
		s, err = x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return "", fmt.Errorf("failed to parse rsa private key: %w", err)
		}
	case "EC PRIVATE KEY":
		var err error
		s, err = x509.ParseECPrivateKey(block.Bytes)
		if err != nil {
			return "", fmt.Errorf("failed to parse ec private key: %w", err)
		}
	case "PRIVATE KEY":
		anything, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return "", fmt.Errorf("failed to parse private key: %w", err)
		}
		s = anything.(crypto.Signer)
	default:
		return "", fmt.Errorf("unknown PEM header: %v", block.Type)
	}

	pubBytes, err := x509.MarshalPKIXPublicKey(s.Public())
	if err != nil {
		return "", fmt.Errorf("failed to marshal public key: %w", err)
	}
	pubPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "PUBLIC KEY",
		Bytes: pubBytes,
	})
	return string(pubPEM), nil
}

func (b *baseTesla) info(ctx context.Context) types.ESSProviderInfo {
	var baseOAuthURL string
	parsed, err := url.Parse(b.authURL)
	if err != nil {
		log.Ctx(ctx).Error("failed to parse tesla auth URL", slog.Any("error", err), slog.Any("url", b.authURL))
	} else {
		q := parsed.Query()
		q.Set("response_type", "code")
		q.Set("client_id", b.clientID)
		q.Set("scope", teslaScopes)
		q.Set("redirect_uri", b.redirectURI(ctx))
		q.Set("prompt_missing_scopes", "true")
		q.Set("require_requested_scopes", "true")
		parsed.RawQuery = q.Encode()
		baseOAuthURL = parsed.String()
	}

	return types.ESSProviderInfo{
		ID:   "tesla",
		Name: "Tesla",
		OAuthURLs: map[string]string{
			"default": baseOAuthURL,
		},
		Credentials: []types.ESSCredentialField{
			{
				Field:    "authCode",
				Name:     "Authorization Code",
				Type:     types.ESSCredentialFieldTypePassword,
				Required: true,
				Hidden:   true,
				OneTime:  true,
			},
			{
				Field:       "serialNumber",
				Name:        "Serial Number (Optional)",
				Type:        types.ESSCredentialFieldTypeString,
				Required:    false,
				Description: "If left empty, RateRudder will choose the first system available.",
			},
		},
	}
}

func (b *baseTesla) redirectURI(ctx context.Context) string {
	scheme := "https"
	host := common.CtxHost(ctx)
	if host == "localhost" || strings.HasPrefix(host, "localhost:") {
		scheme = "http"
	}
	u := url.URL{
		Scheme: scheme,
		Host:   host,
		Path:   "/callback/tesla",
	}
	return u.String()
}

func (b *baseTesla) doTokenRequest(ctx context.Context, baseURL string, data url.Values) (teslaTokenResponse, error) {
	// always set client_id and audience
	data.Set("client_id", b.clientID)
	data.Set("audience", baseURL)

	switch data.Get("grant_type") {
	case "client_credentials", "authorization_code":
		data.Set("client_secret", b.clientSecret)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", b.tokenURL, strings.NewReader(data.Encode()))
	if err != nil {
		return teslaTokenResponse{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	var res teslaTokenResponse
	if err := b.doRequest(req, &res); err != nil {
		return teslaTokenResponse{}, err
	}
	if res.AccessToken == "" {
		return teslaTokenResponse{}, fmt.Errorf("missing access token in token response: %s", data.Get("grant_type"))
	}
	return res, nil
}

func (b *baseTesla) newGETRequest(ctx context.Context, method, path, token, baseURL string) (*http.Request, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, err
	}
	u.Path, err = url.JoinPath(u.Path, path)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	return req, nil
}

func (b *baseTesla) newPOSTRequest(ctx context.Context, method, path, token, baseURL string, payload any) (*http.Request, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, err
	}
	u.Path, err = url.JoinPath(u.Path, path)
	if err != nil {
		return nil, err
	}

	var reader io.Reader
	if payload != nil {
		pb, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(pb)
	}

	req, err := http.NewRequestWithContext(ctx, method, u.String(), reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if reader != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	return req, nil
}

// errTeslaEmptyResponse is returned when a Tesla GET endpoint returns an empty,
// empty-string, or null "response" field (e.g. {"response":""}).
var errTeslaEmptyResponse = errors.New("tesla API returned empty response")

// errTeslaInvalidLiveStatus is returned when Tesla's live_status endpoint returns
// physically impossible telemetry (such as 0% SOC while actively discharging).
var errTeslaInvalidLiveStatus = errors.New("tesla API returned invalid live status")

// teslaZeroSOCDischargeThresholdW is the discharge power (W) above which a 0% SOC
// reading from Tesla's live_status endpoint is treated as a telemetry glitch.
const teslaZeroSOCDischargeThresholdW = 100.0

// teslaMaxValidSOCPct allows minor floating-point overshoot above 100% while
// rejecting clearly corrupt percentage_charged telemetry (e.g., 150 or 255).
const teslaMaxValidSOCPct = 100.5

func isInvalidTeslaLiveStatus(ls teslaLiveStatusResponse) bool {
	return math.IsNaN(ls.PercentageCharged) || math.IsInf(ls.PercentageCharged, 0) ||
		ls.PercentageCharged < 0 || ls.PercentageCharged > teslaMaxValidSOCPct ||
		(ls.PercentageCharged == 0 && ls.BatteryPowerW > teslaZeroSOCDischargeThresholdW)
}

// teslaHTTPError wraps an error from the Tesla API with its HTTP status code.
type teslaHTTPError struct {
	StatusCode int
	Wrapped    error
}

func (e *teslaHTTPError) Error() string {
	return e.Wrapped.Error()
}

func (e *teslaHTTPError) Unwrap() error {
	return e.Wrapped
}

func (b *baseTesla) doRequest(req *http.Request, dest any) error {
	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if resp.StatusCode != http.StatusOK {
		var retErr error
		if len(body) == 0 {
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				retErr = fmt.Errorf("%w: unexpected tesla response status %d", ErrUnauthorized, resp.StatusCode)
			} else {
				retErr = fmt.Errorf("unexpected tesla response status %d", resp.StatusCode)
			}
		} else {
			var errBody teslaErrorResponse
			if err := json.Unmarshal(body, &errBody); err == nil && (errBody.Error != "" || errBody.ErrorDescription != "") {
				errStr := errBody.ErrorDescription
				if errStr == "" {
					errStr = errBody.Error
				}
				originalErr := fmt.Errorf("unexpected tesla response status %d: %s", resp.StatusCode, errStr)
				errStrLower := strings.ToLower(errStr)
				if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden ||
					strings.EqualFold(errBody.Error, "invalid_grant") || strings.EqualFold(errBody.Error, "login_required") ||
					strings.Contains(errStrLower, "unauthorized") || strings.Contains(errStrLower, "missing scopes") || strings.Contains(errStrLower, "invalid_token") {
					retErr = fmt.Errorf("%w: %w", ErrUnauthorized, originalErr)
				} else {
					retErr = originalErr
				}
			} else {
				if len(body) > 256 {
					body = body[:256]
				}
				originalErr := fmt.Errorf("unexpected tesla response status %d: %s", resp.StatusCode, string(body))
				if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
					retErr = fmt.Errorf("%w: %w", ErrUnauthorized, originalErr)
				} else {
					retErr = originalErr
				}
			}
		}
		return &teslaHTTPError{
			StatusCode: resp.StatusCode,
			Wrapped:    retErr,
		}
	}

	var logResponse any
	var envelope struct {
		Response json.RawMessage `json:"response"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil && len(envelope.Response) > 0 {
		var responseMap map[string]any
		if err := json.Unmarshal(envelope.Response, &responseMap); err == nil {
			for _, k := range []string{"tariff_content", "tariff_content_v2"} {
				if v, ok := responseMap[k]; ok {
					b, err := json.Marshal(v)
					if err == nil && len(b) > 4096 {
						responseMap[k] = string(b[:4096]) + fmt.Sprintf("... [truncated %d bytes]", len(b)-4096)
					}
				}
			}
			logResponse = responseMap
		} else {
			var respAny any
			if err := json.Unmarshal(envelope.Response, &respAny); err == nil {
				logResponse = respAny
			} else {
				logResponse = string(envelope.Response)
			}
		}
	} else {
		var bodyAny any
		if err := json.Unmarshal(body, &bodyAny); err == nil {
			logResponse = bodyAny
		} else {
			logResponse = string(body)
		}
	}

	if !strings.Contains(req.URL.Path, "/oauth") && !strings.Contains(req.URL.Path, "token") {
		log.Ctx(req.Context()).DebugContext(req.Context(),
			"tesla result",
			slog.String("url", req.URL.String()),
			slog.String("method", req.Method),
			slog.Any("response", logResponse),
		)
	}

	if dest != nil {
		if err := json.Unmarshal(body, dest); err != nil {
			if len(body) > 256 {
				body = body[:256]
			}
			log.Ctx(req.Context()).WarnContext(req.Context(), "failed to decode tesla response", slog.Any("error", err), slog.String("body", string(body)))
			return fmt.Errorf("failed to decode tesla response: %w", err)
		}
	}
	return nil
}

func (b *baseTesla) enabled() bool {
	return b.clientID != "" && b.clientSecret != ""
}

func (b *baseTesla) getRegionBaseURLFromCode(code string) (string, string, error) {
	// the code starts with the region
	for region, baseURL := range b.baseURLs {
		if strings.HasPrefix(code, region) {
			return region, baseURL, nil
		}
	}
	// don't print out the whole code, the first 8 characters are usually enough
	if len(code) > 8 {
		code = code[:8]
	}
	return "", "", fmt.Errorf("unknown region for code %s", code)
}

func (b *baseTesla) getBaseURL(region string) (string, error) {
	if baseURL := b.baseURLs[region]; baseURL != "" {
		return baseURL, nil
	}
	return "", fmt.Errorf("unknown region %s", region)
}

const maxRedeemedTeslaRefreshTokens = 16

// Tesla implements the System interface for Tesla Fleet API.
type Tesla struct {
	base                  *baseTesla
	settings              types.Settings
	mu                    sync.Mutex
	token                 string
	cachedRefreshToken    string
	cachedExpiry          time.Time
	cachedRegion          string
	redeemedRefreshTokens []string
	baseURL               string
	energySiteID          int64
	siteInfoCache         teslaSiteInfoResponse
	siteInfoExpiry        time.Time
	liveStatusCache       teslaLiveStatusResponse
	liveStatusExpiry      time.Time

	// retry delays for live_status 424 failures
	retryDelay1 time.Duration
	retryDelay2 time.Duration
	verifyDelay time.Duration

	nowFunc func() time.Time
}

func newTesla(b *baseTesla) *Tesla {
	return &Tesla{
		base:        b,
		retryDelay1: 3 * time.Second,
		retryDelay2: 5 * time.Second,
		verifyDelay: 2 * time.Minute,
	}
}

func (b *Tesla) now(siteInfo teslaSiteInfoResponse) time.Time {
	now := time.Now()
	if b.nowFunc != nil {
		now = b.nowFunc()
	}
	if siteInfo.InstallationTimeZone != "" {
		if loc, err := common.LoadLocation(siteInfo.InstallationTimeZone); err == nil {
			return now.In(loc)
		}
	}
	return now
}

func (b *Tesla) Name() string {
	return "tesla"
}

// ApplySettings applies the given settings.
func (b *Tesla) ApplySettings(ctx context.Context, settings types.Settings) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.settings = settings
	return nil
}

type teslaTokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
}

func (b *Tesla) currentTime() time.Time {
	if b.nowFunc != nil {
		return b.nowFunc()
	}
	return time.Now()
}

func (b *Tesla) applyRedeemedRefreshToken(creds *types.TeslaCredentials) bool {
	if creds.RefreshToken == "" || b.token == "" {
		return false
	}
	if b.cachedRegion != "" && creds.Region != "" && b.cachedRegion != creds.Region {
		return false
	}
	if !slices.Contains(b.redeemedRefreshTokens, creds.RefreshToken) {
		return false
	}
	changed := creds.AccessToken != b.token ||
		creds.RefreshToken != b.cachedRefreshToken ||
		!creds.Expiry.Equal(b.cachedExpiry)
	creds.AccessToken = b.token
	creds.RefreshToken = b.cachedRefreshToken
	creds.Expiry = b.cachedExpiry
	return changed
}

func (b *Tesla) cacheRedeemedRefresh(prevRefreshToken string, creds *types.TeslaCredentials) {
	b.token = creds.AccessToken
	if prevRefreshToken == "" || (b.cachedRefreshToken != "" && prevRefreshToken != b.cachedRefreshToken) {
		b.redeemedRefreshTokens = nil
	}
	b.cachedRefreshToken = creds.RefreshToken
	b.cachedExpiry = creds.Expiry
	b.cachedRegion = creds.Region
	if prevRefreshToken != "" && !slices.Contains(b.redeemedRefreshTokens, prevRefreshToken) {
		if len(b.redeemedRefreshTokens) >= maxRedeemedTeslaRefreshTokens {
			b.redeemedRefreshTokens = b.redeemedRefreshTokens[1:]
		}
		b.redeemedRefreshTokens = append(b.redeemedRefreshTokens, prevRefreshToken)
	}
}

// Authenticate validates the credentials and performs OAuth exchange or token refresh.
func (b *Tesla) Authenticate(ctx context.Context, creds types.Credentials) (types.Credentials, bool, error) {
	if creds.Tesla == nil || (creds.Tesla.AuthCode == "" && creds.Tesla.AccessToken == "") {
		return creds, false, ErrCredentialsMissing
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	teslaCreds := *creds.Tesla
	creds.Tesla = &teslaCreds
	changed := false
	refreshed := false

	// If we have an AuthCode, we need to exchange it for a token
	if creds.Tesla.AuthCode != "" {
		// determine base URL so we can set the region
		region, baseURL, err := b.base.getRegionBaseURLFromCode(creds.Tesla.AuthCode)
		if err != nil {
			log.Ctx(ctx).WarnContext(ctx, "failed to determine region from auth code", slog.Any("error", err))
			return creds, false, fmt.Errorf("%w: failed to determine region from auth code", ErrUnauthorized)
		}
		log.Ctx(ctx).InfoContext(ctx, "submitting auth code to tesla to get access token", slog.String("region", region))
		res, err := b.exchangeCodeForToken(ctx, baseURL, creds.Tesla.AuthCode)
		if err != nil {
			log.Ctx(ctx).WarnContext(ctx, "failed to exchange auth code", slog.Any("error", err))
			return creds, false, fmt.Errorf("failed to exchange auth code: %w", err)
		}
		creds.Tesla.AccessToken = res.AccessToken
		creds.Tesla.RefreshToken = res.RefreshToken
		creds.Tesla.Expiry = b.currentTime().Add(time.Duration(res.ExpiresIn) * time.Second)
		creds.Tesla.AuthCode = "" // clear it so we don't try again
		creds.Tesla.Region = region
		b.baseURL = baseURL
		b.token = res.AccessToken
		b.redeemedRefreshTokens = nil
		b.cachedRefreshToken = res.RefreshToken
		b.cachedExpiry = creds.Tesla.Expiry
		b.cachedRegion = region
		b.siteInfoExpiry = time.Time{}
		b.liveStatusExpiry = time.Time{}
		changed = true
		refreshed = true
	} else {
		baseURL, err := b.base.getBaseURL(creds.Tesla.Region)
		if err != nil {
			return creds, false, fmt.Errorf("failed to get base URL: %w", err)
		}
		b.baseURL = baseURL

		if b.applyRedeemedRefreshToken(creds.Tesla) {
			log.Ctx(ctx).DebugContext(ctx, "reusing cached rotated tesla credentials for already-redeemed refresh token")
			changed = true
		}

		// If token is expired or about to expire, refresh it
		if creds.Tesla.RefreshToken != "" && b.currentTime().Add(15*time.Minute).After(creds.Tesla.Expiry) {
			// the refresh token can only be used once so we need to ensure we return it
			// and it gets updated along with the new one and the updated token
			// we can't do ensureLogin like we do in franklin because we might use the
			// refresh token and not be able to ensure it gets stored in the database
			log.Ctx(ctx).DebugContext(ctx, "refreshing tesla access token", slog.Time("expiry", creds.Tesla.Expiry))
			prevRefreshToken := creds.Tesla.RefreshToken
			res, err := b.refreshToken(ctx, baseURL, prevRefreshToken)
			if err != nil {
				return creds, changed, fmt.Errorf("failed to refresh token: %w", err)
			}
			creds.Tesla.AccessToken = res.AccessToken
			if res.RefreshToken != "" {
				creds.Tesla.RefreshToken = res.RefreshToken
			}
			creds.Tesla.Expiry = b.currentTime().Add(time.Duration(res.ExpiresIn) * time.Second)
			b.cacheRedeemedRefresh(prevRefreshToken, creds.Tesla)
			changed = true
			refreshed = true
		} else {
			// use the existing token
			b.token = creds.Tesla.AccessToken
			if creds.Tesla.RefreshToken == "" || creds.Tesla.RefreshToken != b.cachedRefreshToken {
				b.redeemedRefreshTokens = nil
			}
			b.cachedRefreshToken = creds.Tesla.RefreshToken
			b.cachedExpiry = creds.Tesla.Expiry
			b.cachedRegion = creds.Tesla.Region
		}
	}

	validateSiteAccess := func() error {
		// Fill in the default energy site ID if it wasn't set yet (including retries
		// after a single-use auth code was exchanged during an upstream outage).
		if creds.Tesla.EnergySiteID == 0 {
			id, err := b.getDefaultSiteID(ctx, creds.Tesla.SerialNumber)
			if err != nil {
				return fmt.Errorf("failed to get default site id: %w", err)
			}
			log.Ctx(ctx).InfoContext(ctx, "automatically selected site", slog.Int64("energySiteID", id), slog.String("serialNumber", creds.Tesla.SerialNumber))
			creds.Tesla.EnergySiteID = id
			changed = true
		}

		b.energySiteID = creds.Tesla.EnergySiteID

		// Verify token works by fetching site info and live status
		if _, err := b.getSiteInfoWithCache(ctx, true); err != nil {
			return fmt.Errorf("credential validation failed: %w", err)
		}

		if _, err := b.getLiveStatusWithCache(ctx, true, false); err != nil {
			if errors.Is(err, errTeslaInvalidLiveStatus) {
				// HTTP 200 JSON from live_status already proves token and scope validity;
				// do not fail auth (which would trigger ESS auth backoff or block settings saves)
				// and do not spend retry delays here since GetStatus will retry if needed.
				log.Ctx(ctx).WarnContext(ctx, "tesla live_status returned invalid telemetry during credential validation, continuing", slog.Any("error", err))
				return nil
			}
			return fmt.Errorf("credential validation failed: %w", err)
		}
		return nil
	}

	err := validateSiteAccess()
	if err != nil {
		var httpErr *teslaHTTPError
		if !refreshed && creds.Tesla.RefreshToken != "" && errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusUnauthorized {
			log.Ctx(ctx).DebugContext(ctx, "tesla access token unauthorized, refreshing token")
			prevRefreshToken := creds.Tesla.RefreshToken
			res, refreshErr := b.refreshToken(ctx, b.baseURL, prevRefreshToken)
			if refreshErr != nil {
				return creds, changed, fmt.Errorf("failed to refresh token: %w", refreshErr)
			}
			creds.Tesla.AccessToken = res.AccessToken
			if res.RefreshToken != "" {
				creds.Tesla.RefreshToken = res.RefreshToken
			}
			creds.Tesla.Expiry = b.currentTime().Add(time.Duration(res.ExpiresIn) * time.Second)
			b.cacheRedeemedRefresh(prevRefreshToken, creds.Tesla)
			changed = true
			err = validateSiteAccess()
		}
		if err != nil {
			if strings.HasPrefix(err.Error(), "credential validation failed:") {
				log.Ctx(ctx).WarnContext(ctx, "tesla credential validation failed", slog.Any("error", err))
			}
			return creds, changed, err
		}
	}

	return creds, changed, nil
}

func (b *Tesla) exchangeCodeForToken(ctx context.Context, baseURL, code string) (teslaTokenResponse, error) {
	data := url.Values{}
	data.Set("grant_type", "authorization_code")
	data.Set("code", code)
	data.Set("redirect_uri", b.base.redirectURI(ctx))
	return b.base.doTokenRequest(ctx, baseURL, data)
}

func (b *Tesla) refreshToken(ctx context.Context, baseURL, refreshToken string) (teslaTokenResponse, error) {
	data := url.Values{}
	data.Set("grant_type", "refresh_token")
	data.Set("refresh_token", refreshToken)
	return b.base.doTokenRequest(ctx, baseURL, data)
}

func (b *Tesla) getCalendarHistory(ctx context.Context, kind string, start, end time.Time, loc *time.Location, tz string, dest any) error {
	path := fmt.Sprintf("api/1/energy_sites/%d/calendar_history", b.energySiteID)
	params := url.Values{}
	params.Set("kind", kind)
	params.Set("period", "day")
	params.Set("time_zone", tz)
	params.Set("start_date", start.In(loc).Format(time.RFC3339))
	params.Set("end_date", end.In(loc).Format(time.RFC3339))
	return b.doGETRequest(ctx, path, params, dest)
}

func (b *Tesla) doGETRequest(ctx context.Context, path string, params url.Values, dest any) error {
	req, err := b.base.newGETRequest(ctx, "GET", path, b.token, b.baseURL)
	if err != nil {
		return err
	}
	if len(params) > 0 {
		q := req.URL.Query()
		for k, vs := range params {
			for _, v := range vs {
				q.Add(k, v)
			}
		}
		req.URL.RawQuery = q.Encode()
	}

	var raw json.RawMessage
	if err := b.base.doRequest(req, &raw); err != nil {
		return err
	}

	var response struct {
		Response json.RawMessage `json:"response"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		body := raw
		if len(body) > 256 {
			body = body[:256]
		}
		log.Ctx(ctx).WarnContext(ctx, "failed to decode tesla envelope", slog.Any("error", err), slog.String("body", string(body)))
		return fmt.Errorf("failed to decode tesla envelope: %w", err)
	}

	if dest != nil {
		trimmed := bytes.TrimSpace(response.Response)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte(`""`)) || bytes.Equal(trimmed, []byte("null")) {
			return errTeslaEmptyResponse
		}
		if err := json.Unmarshal(response.Response, dest); err != nil {
			// Log up to 512 characters of the raw envelope to help debug why the API
			// returned an unexpected shape instead of the expected struct/slice.
			body := raw
			if len(body) > 512 {
				body = body[:512]
			}
			log.Ctx(ctx).WarnContext(ctx, "failed to decode tesla response", slog.Any("error", err), slog.String("body", string(body)))
			return fmt.Errorf("failed to decode tesla response: %w", err)
		}
	}
	return nil
}

func (b *Tesla) getDefaultSiteID(ctx context.Context, serialNumber string) (int64, error) {
	var res teslaProductsResponse
	if err := b.doGETRequest(ctx, "api/1/products", nil, &res); err != nil {
		return 0, err
	}
	for _, p := range res {
		if p.DeviceType == "energy" && p.ResourceType == "battery" && p.EnergySiteID != 0 {
			if serialNumber != "" && p.GatewayID != "" {
				gwLower := strings.ToLower(p.GatewayID)
				snLower := strings.ToLower(serialNumber)
				if strings.EqualFold(p.GatewayID, serialNumber) || strings.Contains(gwLower, snLower) {
					return p.EnergySiteID, nil
				}
			} else {
				return p.EnergySiteID, nil
			}
		}
	}
	if serialNumber != "" {
		return 0, fmt.Errorf("no energy site found matching serial number: %s", serialNumber)
	}
	return 0, fmt.Errorf("no energy site found")
}
func (b *Tesla) getSiteInfo(ctx context.Context) (teslaSiteInfoResponse, error) {
	siteInfoPath := fmt.Sprintf("api/1/energy_sites/%d/site_info", b.energySiteID)
	var siteInfo teslaSiteInfoResponse
	for attempt := 1; attempt <= 3; attempt++ {
		err := b.doGETRequest(ctx, siteInfoPath, nil, &siteInfo)
		if err == nil {
			break
		}

		var httpErr *teslaHTTPError
		if (errors.As(err, &httpErr) && httpErr.StatusCode == 500) || errors.Is(err, errTeslaEmptyResponse) {
			delay := b.retryDelay1
			if attempt == 2 {
				delay = b.retryDelay2
			}
			if attempt < 3 {
				log.Ctx(ctx).WarnContext(ctx, "tesla site_info failed, retrying", slog.Any("error", err), slog.Duration("delay", delay))
				select {
				case <-time.After(delay):
				case <-ctx.Done():
					return teslaSiteInfoResponse{}, ctx.Err()
				}
				continue
			}
		}
		return teslaSiteInfoResponse{}, err
	}
	return siteInfo, nil
}

func (b *Tesla) getSiteInfoWithCache(ctx context.Context, refresh bool) (teslaSiteInfoResponse, error) {
	if !refresh && time.Now().Before(b.siteInfoExpiry) {
		return b.siteInfoCache, nil
	}
	si, err := b.getSiteInfo(ctx)
	if err != nil {
		return teslaSiteInfoResponse{}, err
	}
	b.siteInfoCache = si
	b.siteInfoExpiry = time.Now().Add(time.Minute)
	return si, nil
}

func (b *Tesla) getLiveStatus(ctx context.Context, retryInvalid bool) (teslaLiveStatusResponse, error) {
	liveStatusPath := fmt.Sprintf("api/1/energy_sites/%d/live_status", b.energySiteID)
	var liveStatus teslaLiveStatusResponse
	for attempt := 1; attempt <= 3; attempt++ {
		liveStatus = teslaLiveStatusResponse{}
		err := b.doGETRequest(ctx, liveStatusPath, nil, &liveStatus)
		if err == nil && isInvalidTeslaLiveStatus(liveStatus) {
			err = fmt.Errorf("%w: percentage_charged=%.2f, battery_power=%.0fW", errTeslaInvalidLiveStatus, liveStatus.PercentageCharged, liveStatus.BatteryPowerW)
		}
		if err == nil {
			break
		}

		var httpErr *teslaHTTPError
		shouldRetry := (errors.As(err, &httpErr) && httpErr.StatusCode == 424) ||
			errors.Is(err, errTeslaEmptyResponse) ||
			(retryInvalid && errors.Is(err, errTeslaInvalidLiveStatus))
		if shouldRetry {
			delay := b.retryDelay1
			if attempt == 2 {
				delay = b.retryDelay2
			}
			if attempt < 3 {
				log.Ctx(ctx).WarnContext(ctx, "tesla live_status failed, retrying", slog.Any("error", err), slog.Duration("delay", delay))
				select {
				case <-time.After(delay):
				case <-ctx.Done():
					return teslaLiveStatusResponse{}, ctx.Err()
				}
				continue
			}
		}
		return teslaLiveStatusResponse{}, err
	}
	return liveStatus, nil
}

func (b *Tesla) getLiveStatusWithCache(ctx context.Context, refresh, retryInvalid bool) (teslaLiveStatusResponse, error) {
	if !refresh && time.Now().Before(b.liveStatusExpiry) {
		return b.liveStatusCache, nil
	}
	if refresh {
		b.liveStatusExpiry = time.Time{}
	}
	ls, err := b.getLiveStatus(ctx, retryInvalid)
	if err != nil {
		return teslaLiveStatusResponse{}, err
	}
	b.liveStatusCache = ls
	b.liveStatusExpiry = time.Now().Add(time.Minute)
	return ls, nil
}

// GetStatus returns the current status of the system.
func (b *Tesla) GetStatus(ctx context.Context) (types.SystemStatus, error) {
	log.Ctx(ctx).DebugContext(ctx, "getting tesla system status")
	b.mu.Lock()
	defer b.mu.Unlock()

	siteInfo, err := b.getSiteInfoWithCache(ctx, false)
	if err != nil {
		return types.SystemStatus{}, err
	}

	liveStatus, err := b.getLiveStatusWithCache(ctx, false, true)
	if err != nil {
		return types.SystemStatus{}, err
	}

	var validBatteries []teslaSiteComponentsBattery
	for _, b := range siteInfo.Components.Batteries {
		if strings.ToLower(b.PartName) == "unknown" || b.NameplateEnergyWH == 0 || b.NameplateMaxChargePowerW == 0 || b.NameplateMaxDischargePowerW == 0 {
			continue
		}
		validBatteries = append(validBatteries, b)
	}

	capacityKWH := siteInfo.NameplateEnergyWH / 1000.0
	var totalChargeKW float64
	var totalDischargeKW float64
	if len(validBatteries) > 0 {
		var totalBatteryEnergyWH float64
		for _, b := range validBatteries {
			totalChargeKW += 3.3
			totalDischargeKW += b.NameplateMaxDischargePowerW / 1000.0
			totalBatteryEnergyWH += b.NameplateEnergyWH
		}
		if capacityKWH == 0 {
			capacityKWH = totalBatteryEnergyWH / 1000.0
		}
	} else if len(siteInfo.Components.Gateways) > 0 {
		var totalGatewayEnergyWH float64
		for _, gw := range siteInfo.Components.Gateways {
			totalChargeKW += 3.3
			// sometimes a gateway has the total nameplate for the whole system
			totalDischargeKW += gw.NameplatePowerWatts / 1000.0
			totalGatewayEnergyWH += gw.NameplateEnergyWatts
		}
		if capacityKWH == 0 {
			capacityKWH = totalGatewayEnergyWH / 1000.0
		}
	} else {
		totalChargeKW = 3.3
	}

	tz := siteInfo.InstallationTimeZone
	if tz == "" {
		tz = "UTC"
	}
	loc, err := common.LoadLocation(tz)
	if err != nil {
		log.Ctx(ctx).WarnContext(ctx, "failed to load installation time zone", slog.String("tz", tz), slog.Any("error", err))
		loc = time.UTC
	}

	batteryCount := getBatteryCount(siteInfo)
	isMaxBackup := isMaxBackupCharging(siteInfo, liveStatus, batteryCount)

	hasPW3 := false
	for _, gw := range siteInfo.Components.Gateways {
		if strings.Contains(strings.ToLower(gw.PartName), "powerwall 3") {
			hasPW3 = true
			break
		}
	}
	dcCoupled := hasPW3 && siteInfo.Components.BatteryType == "solar_powerwall"

	var maxGridImportKW, maxGridExportKW float64
	if siteInfo.MaxSiteMeterPowerAC > 0 && siteInfo.MaxSiteMeterPowerAC < 1e6 {
		maxGridImportKW = siteInfo.MaxSiteMeterPowerAC
	}
	if siteInfo.MinSiteMeterPowerAC < 0 && siteInfo.MinSiteMeterPowerAC > -1e6 {
		maxGridExportKW = -siteInfo.MinSiteMeterPowerAC
	}

	status := types.SystemStatus{
		Timestamp:             time.Now().In(loc),
		TimeLocation:          loc.String(),
		BatterySOC:            liveStatus.PercentageCharged,
		BatteryKW:             liveStatus.BatteryPowerW / 1000.0,
		BatteryCapacityKWH:    capacityKWH,
		MaxBatteryDischargeKW: totalDischargeKW,
		MaxBatteryChargeKW:    totalChargeKW,
		MaxGridImportKW:       maxGridImportKW,
		MaxGridExportKW:       maxGridExportKW,
		SolarKW:               liveStatus.SolarPowerW / 1000.0,
		GridKW:                liveStatus.GridPowerW / 1000.0,
		HomeKW:                liveStatus.LoadPowerW / 1000.0,
		ElevatedMinBatterySOC: siteInfo.BackupReservePercent > 0 && siteInfo.BackupReservePercent > b.settings.MinBatterySOC,
		BatteryAboveMinSOC:    liveStatus.PercentageCharged >= siteInfo.BackupReservePercent,
		EmergencyMode:         liveStatus.StormModeActive || isMaxBackup,
		GridUnavailable:       liveStatus.GridStatus != "Active",
		VPPActive:             liveStatus.GridServicesActive,
		VPPKW:                 liveStatus.GridServicesPowerW / 1000.0,
		ManagedTOUMode:        siteInfo.DefaultRealMode == "autonomous" && isTeslaRateRudderTariff(siteInfo.TariffContentV2),
		DCCoupled:             dcCoupled,
		// TODO: how do we know when battery charging is disabled
		// TODO: what about alarms?
	}
	log.Ctx(ctx).DebugContext(ctx, "tesla system status", slog.Any("status", status))

	return status, nil
}

// GridSettings returns the grid-related capabilities reported by Tesla.
func (b *Tesla) GridSettings(ctx context.Context) (types.GridSettings, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	siteInfo, err := b.getSiteInfoWithCache(ctx, false)
	if err != nil {
		return types.GridSettings{}, err
	}

	canCharge := siteInfo.Components.EditSettingGridCharging || !siteInfo.Components.DisallowChargeFromGridWithSolarInstalled
	canExportSolar := siteInfo.Components.EditSettingPermissionToExport || siteInfo.Components.Solar
	// this can be changed so it might not represent the actual permissions
	canExportBatteries := siteInfo.Components.EditSettingEnergyExports || siteInfo.Components.CustomerPreferredExportRule == teslaExportRuleBatteryOk

	return types.GridSettings{
		GridChargeBatteries: canCharge,
		GridExportSolar:     canExportSolar,
		GridExportBatteries: canExportBatteries,
	}, nil
}

func getBatteryCount(siteInfo teslaSiteInfoResponse) float64 {
	if siteInfo.BatteryCount > 0 {
		return float64(siteInfo.BatteryCount)
	}
	validBatteries := 0
	for _, bat := range siteInfo.Components.Batteries {
		if strings.ToLower(bat.PartName) == "unknown" || bat.NameplateEnergyWH == 0 || bat.NameplateMaxChargePowerW == 0 || bat.NameplateMaxDischargePowerW == 0 {
			continue
		}
		validBatteries++
	}
	if validBatteries > 0 {
		return float64(validBatteries)
	}
	count := float64(len(siteInfo.Components.Gateways))
	energyWH := siteInfo.NameplateEnergyWH
	if energyWH <= 0 {
		for _, gw := range siteInfo.Components.Gateways {
			energyWH += gw.NameplateEnergyWatts
		}
	}
	if energyWH > 0 {
		if energyCount := math.Round(energyWH / 13500.0); energyCount > count {
			count = energyCount
		}
	}
	if count >= 1.0 {
		return count
	}
	return 1.0
}

func isMaxBackupCharging(siteInfo teslaSiteInfoResponse, liveStatus teslaLiveStatusResponse, batteryCount float64) bool {
	if batteryCount <= 0 {
		batteryCount = 1.0
	}
	// In self_consumption mode, normal grid charge rate is capped at ~1.67 kW (1670 W) per battery.
	// If the grid-specific charge rate per battery exceeds 2.0 kW (2000 W), this indicates Max Backup,
	// Powerwall battery calibration, or another hardware-managed high-rate grid charge mode.
	// Bound by positive GridPowerW so unmetered/third-party solar charging (with GridPowerW <= 0)
	// cannot falsely trigger Max Backup detection.
	solarExcessW := math.Max(0, liveStatus.SolarPowerW-liveStatus.LoadPowerW)
	totalChargePowerW := math.Max(0, -liveStatus.BatteryPowerW)
	gridChargePowerW := math.Min(math.Max(0, totalChargePowerW-solarExcessW), math.Max(0, liveStatus.GridPowerW))
	gridChargeRatePerBatteryW := gridChargePowerW / batteryCount

	return siteInfo.DefaultRealMode == "self_consumption" &&
		liveStatus.BatteryPowerW < -100 &&
		gridChargeRatePerBatteryW > 2000
}

func buildTeslaTOUTariffPayload(sched *types.TOUSchedule) map[string]any {
	if sched == nil || len(sched.Periods) == 0 {
		return nil
	}

	_, tierPeriods := classifyTOUScheduleTiers(sched.Periods)

	tierBuyRates := make(map[string]float64)
	tierSellRates := make(map[string]float64)

	for tier, periods := range tierPeriods {
		if len(periods) == 0 {
			continue
		}
		bRate, sRate := calculateDurationWeightedRates(periods)
		tierBuyRates[string(tier)] = bRate
		tierSellRates[string(tier)] = sRate
	}

	// Ensure monotonic buy rate ordering for non-peak tiers:
	// SUPER_OFF_PEAK < OFF_PEAK < PARTIAL_PEAK
	if _, hasSuper := tierBuyRates["SUPER_OFF_PEAK"]; hasSuper {
		if offBuy, hasOff := tierBuyRates["OFF_PEAK"]; hasOff {
			if offBuy <= tierBuyRates["SUPER_OFF_PEAK"] {
				tierBuyRates["OFF_PEAK"] = tierBuyRates["SUPER_OFF_PEAK"] + 0.01
			}
			if tierSellRates["OFF_PEAK"] > tierBuyRates["OFF_PEAK"] {
				tierBuyRates["OFF_PEAK"] = tierSellRates["OFF_PEAK"]
			}
		}
	}
	if _, hasOff := tierBuyRates["OFF_PEAK"]; hasOff {
		if partBuy, hasPart := tierBuyRates["PARTIAL_PEAK"]; hasPart {
			if partBuy <= tierBuyRates["OFF_PEAK"] {
				tierBuyRates["PARTIAL_PEAK"] = tierBuyRates["OFF_PEAK"] + 0.01
			}
			if tierSellRates["PARTIAL_PEAK"] > tierBuyRates["PARTIAL_PEAK"] {
				tierBuyRates["PARTIAL_PEAK"] = tierSellRates["PARTIAL_PEAK"]
			}
		}
	}

	// For ON_PEAK: ensure peakRate >= highestNonPeakBuy + minRateSpread
	if _, hasPeak := tierBuyRates["ON_PEAK"]; hasPeak {
		var highestNonPeakBuy float64
		for _, t := range []string{"PARTIAL_PEAK", "OFF_PEAK", "SUPER_OFF_PEAK"} {
			if r, ok := tierBuyRates[t]; ok {
				highestNonPeakBuy = r
				break
			}
		}
		// The Tesla Fleet API requires that buy_rate >= sell_rate at any given time;
		// if sell_rate > buy_rate, Tesla snaps buy_rate equal to sell_rate.
		// To ensure the onboard optimizer sees maximum financial incentive to export solar immediately,
		// we set onPeakBuy and onPeakSell equal to the peak rate (with at least minRateSpread above the highest non-peak rate).
		peakRate := max(tierBuyRates["ON_PEAK"], tierSellRates["ON_PEAK"], highestNonPeakBuy+teslaMinRateSpreadDollars, teslaMinRateSpreadDollars)
		tierBuyRates["ON_PEAK"] = peakRate
		tierSellRates["ON_PEAK"] = peakRate
	}

	touPeriods := map[string]any{}
	buyRates := map[string]float64{}
	sellRates := map[string]float64{}

	for _, tier := range []touTier{touTierOnPeak, touTierPartialPeak, touTierOffPeak, touTierSuperOffPeak} {
		periods, ok := tierPeriods[tier]
		if !ok || len(periods) == 0 {
			continue
		}
		var mergedPeriods []types.TOUPeriod
		for _, p := range periods {
			if len(mergedPeriods) > 0 {
				prev := &mergedPeriods[len(mergedPeriods)-1]
				if prev.EndHour == p.StartHour && prev.EndMinute == p.StartMinute {
					prev.EndHour = p.EndHour
					prev.EndMinute = p.EndMinute
					continue
				}
			}
			mergedPeriods = append(mergedPeriods, p)
		}
		tierName := string(tier)
		var pList []map[string]any
		for _, p := range mergedPeriods {
			toH := p.EndHour % 24
			toM := p.EndMinute
			pList = append(pList, map[string]any{
				"fromDayOfWeek": 0,
				"toDayOfWeek":   6,
				"fromHour":      p.StartHour,
				"fromMinute":    p.StartMinute,
				"toHour":        toH,
				"toMinute":      toM,
			})
		}
		touPeriods[tierName] = map[string]any{"periods": pList}
		buyRates[tierName] = tierBuyRates[tierName]
		sellRates[tierName] = tierSellRates[tierName]
	}

	if len(touPeriods) == 0 {
		touPeriods["OFF_PEAK"] = map[string]any{
			"periods": []map[string]any{
				{
					"fromDayOfWeek": 0,
					"toDayOfWeek":   6,
					"fromHour":      0,
					"fromMinute":    0,
					"toHour":        0,
					"toMinute":      0,
				},
			},
		}
		buyRates["OFF_PEAK"] = 0.0
		sellRates["OFF_PEAK"] = 0.0
	}

	seasonMap := map[string]any{
		"fromMonth":   1,
		"fromDay":     1,
		"toMonth":     12,
		"toDay":       31,
		"tou_periods": touPeriods,
	}
	seasons := map[string]any{
		"ALL_YEAR": seasonMap,
	}
	energyCharges := map[string]any{
		"ALL_YEAR": map[string]any{
			"rates": buyRates,
		},
	}
	sellSeasons := map[string]any{
		"ALL_YEAR": seasonMap,
	}
	sellEnergyCharges := map[string]any{
		"ALL_YEAR": map[string]any{
			"rates": sellRates,
		},
	}

	tariffContent := map[string]any{
		"name":           "RateRudder Dynamic Schedule",
		"currency":       "USD",
		"utility":        "RateRudder",
		"daily_charges":  []map[string]any{{"name": "Charge", "amount": 0}},
		"energy_charges": energyCharges,
		"sell_tariff": map[string]any{
			"name":           "RateRudder Dynamic Schedule",
			"currency":       "USD",
			"utility":        "RateRudder",
			"energy_charges": sellEnergyCharges,
			"seasons":        sellSeasons,
		},
		"seasons": seasons,
	}

	return map[string]any{
		"tou_settings": map[string]any{
			"tariff_content_v2":     tariffContent,
			"optimization_strategy": "economics",
		},
	}
}

func (b *Tesla) updateTOUSettings(ctx context.Context, sched *types.TOUSchedule) error {
	payload := buildTeslaTOUTariffPayload(sched)
	if b.settings.DryRun {
		log.Ctx(ctx).InfoContext(ctx, "dry run: would've updated tesla time_of_use_settings",
			slog.Any("schedule", sched),
		)
		return nil
	}
	log.Ctx(ctx).DebugContext(ctx, "updating tesla time_of_use_settings",
		slog.Any("schedule", sched),
		slog.Any("payload", payload),
	)
	path := fmt.Sprintf("api/1/energy_sites/%d/time_of_use_settings", b.energySiteID)
	req, err := b.base.newPOSTRequest(ctx, "POST", path, b.token, b.baseURL, payload)
	if err != nil {
		return err
	}
	if err := b.base.doRequest(req, nil); err != nil {
		if !errors.Is(err, ErrUnauthorized) {
			log.Ctx(ctx).WarnContext(ctx, "failed to update tesla time_of_use_settings", slog.Any("error", err))
		}
		return err
	}
	if touSettings, ok := payload["tou_settings"].(map[string]any); ok {
		if tc, ok := touSettings["tariff_content_v2"].(map[string]any); ok {
			b.siteInfoCache.TariffContentV2 = tc
		}
	}
	return nil
}

func getTeslaTariffInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	}
	return 0, false
}

type teslaTOUPeriod struct {
	fromDayOfWeek int
	toDayOfWeek   int
	fromHour      int
	fromMinute    int
	toHour        int
	toMinute      int
}

func getTeslaPeriodsByType(seasonMap map[string]any, periodType string) []teslaTOUPeriod {
	touPeriods, ok := seasonMap["tou_periods"].(map[string]any)
	if !ok {
		return nil
	}
	pTypeMap, ok := touPeriods[periodType].(map[string]any)
	if !ok {
		return nil
	}
	periodsRaw, ok := pTypeMap["periods"]
	if !ok {
		return nil
	}

	var periodList []map[string]any
	switch pl := periodsRaw.(type) {
	case []any:
		for _, p := range pl {
			if pm, ok := p.(map[string]any); ok {
				periodList = append(periodList, pm)
			}
		}
	case []map[string]any:
		periodList = pl
	}

	var res []teslaTOUPeriod
	for _, p := range periodList {
		fromDayOfWeek, ok1 := getTeslaTariffInt(p["fromDayOfWeek"])
		toDayOfWeek, ok2 := getTeslaTariffInt(p["toDayOfWeek"])
		fromHour, ok3 := getTeslaTariffInt(p["fromHour"])
		fromMinute, ok4 := getTeslaTariffInt(p["fromMinute"])
		toHour, ok5 := getTeslaTariffInt(p["toHour"])
		toMinute, ok6 := getTeslaTariffInt(p["toMinute"])
		if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 {
			continue
		}
		res = append(res, teslaTOUPeriod{
			fromDayOfWeek: fromDayOfWeek,
			toDayOfWeek:   toDayOfWeek,
			fromHour:      fromHour,
			fromMinute:    fromMinute,
			toHour:        toHour,
			toMinute:      toMinute,
		})
	}
	return res
}

func isTeslaRateRudderTariff(currentTariff map[string]any) bool {
	if len(currentTariff) == 0 {
		return false
	}
	if utility, ok := currentTariff["utility"].(string); ok && strings.EqualFold(utility, "RateRudder") {
		return true
	}
	if name, ok := currentTariff["name"].(string); ok && strings.HasPrefix(name, "RateRudder") {
		return true
	}
	return false
}

func getTeslaRate(chargesMap map[string]any, seasonKey, periodType string) float64 {
	if chargesMap == nil {
		return 0
	}
	season, ok := chargesMap[seasonKey].(map[string]any)
	if !ok {
		return 0
	}
	ratesRaw := season["rates"]
	switch rates := ratesRaw.(type) {
	case map[string]float64:
		return rates[periodType]
	case map[string]any:
		if v, ok := rates[periodType]; ok {
			switch num := v.(type) {
			case float64:
				return num
			case float32:
				return float64(num)
			case int64:
				return float64(num)
			case int:
				return float64(num)
			}
		}
	}
	return 0
}

func parseTeslaTOUSchedule(currentTariff map[string]any) *types.TOUSchedule {
	if !isTeslaRateRudderTariff(currentTariff) {
		return nil
	}
	seasons, ok := currentTariff["seasons"].(map[string]any)
	if !ok || len(seasons) == 0 {
		if sellTariff, ok := currentTariff["sell_tariff"].(map[string]any); ok {
			seasons, _ = sellTariff["seasons"].(map[string]any)
		}
	}
	if len(seasons) == 0 {
		return nil
	}

	seasonKey := "ALL_YEAR"
	activeSeason, ok := seasons[seasonKey].(map[string]any)
	if !ok {
		if len(seasons) == 1 {
			for k, v := range seasons {
				if s, ok := v.(map[string]any); ok {
					seasonKey = k
					activeSeason = s
					break
				}
			}
		}
	}
	if activeSeason == nil {
		return nil
	}

	energyCharges, _ := currentTariff["energy_charges"].(map[string]any)
	var sellEnergyCharges map[string]any
	if sellTariff, ok := currentTariff["sell_tariff"].(map[string]any); ok {
		sellEnergyCharges, _ = sellTariff["energy_charges"].(map[string]any)
	}

	tierConfigs := []struct {
		name        string
		batteryMode types.BatteryMode
		solarMode   types.SolarMode
		peak        bool
	}{
		{"ON_PEAK", types.BatteryModeExport, types.SolarModeExport, true},
		{"PARTIAL_PEAK", types.BatteryModeLoad, types.SolarModeAny, false},
		{"OFF_PEAK", types.BatteryModeLoad, types.SolarModeAny, false},
		{"SUPER_OFF_PEAK", types.BatteryModeLoad, types.SolarModeAny, false},
	}

	var periods []types.TOUPeriod
	for _, tc := range tierConfigs {
		buyRate := getTeslaRate(energyCharges, seasonKey, tc.name)
		sellRate := getTeslaRate(sellEnergyCharges, seasonKey, tc.name)
		pList := getTeslaPeriodsByType(activeSeason, tc.name)
		for _, p := range pList {
			toH := p.toHour
			if toH == 0 && p.toMinute == 0 {
				toH = 24
			}
			periods = append(periods, types.TOUPeriod{
				StartHour:     p.fromHour,
				StartMinute:   p.fromMinute,
				EndHour:       toH,
				EndMinute:     p.toMinute,
				ImportDollars: buyRate,
				ExportDollars: sellRate,
				BatteryMode:   tc.batteryMode,
				SolarMode:     tc.solarMode,
				Peak:          tc.peak,
			})
		}
	}

	if len(periods) == 0 {
		return nil
	}

	sort.Slice(periods, func(i, j int) bool {
		return (periods[i].StartHour*60 + periods[i].StartMinute) < (periods[j].StartHour*60 + periods[j].StartMinute)
	})

	return &types.TOUSchedule{Periods: periods}
}

func isTeslaScheduleMatch(currentTariff map[string]any, sched *types.TOUSchedule, now time.Time) bool {
	if sched == nil {
		return false
	}
	existingSched := parseTeslaTOUSchedule(currentTariff)
	if existingSched == nil {
		return false
	}
	targetPayload := buildTeslaTOUTariffPayload(sched)
	if targetPayload == nil {
		return false
	}
	touSettings, ok := targetPayload["tou_settings"].(map[string]any)
	if !ok {
		return false
	}
	targetContent, ok := touSettings["tariff_content_v2"].(map[string]any)
	if !ok {
		return false
	}
	targetSched := parseTeslaTOUSchedule(targetContent)
	if targetSched == nil {
		return false
	}
	return !existingSched.IsSignificantlyDifferent(targetSched, now)
}

// hasUpcomingSolarOnlyExportWithinHour reports whether the next scheduled export
// period in sched starts in less than 1 hour (< 60 minutes) from now and is a
// solar-only export (SolarModeExport without BatteryModeExport).
func hasUpcomingSolarOnlyExportWithinHour(sched *types.TOUSchedule, now time.Time) bool {
	if sched == nil || now.IsZero() {
		return false
	}
	nowMin := now.Hour()*60 + now.Minute()
	bestDiff := 60
	var found bool
	var isSolarOnly bool
	for _, p := range sched.Periods {
		if p.BatteryMode != types.BatteryModeExport && p.SolarMode != types.SolarModeExport {
			continue
		}
		startMin := p.StartHour*60 + p.StartMinute
		// sched.Periods is built from the rolling 24-hour window [now, now + 24h), so
		// any minute-of-day in [0, 1440) maps to its single upcoming occurrence within
		// the next 24 hours. Adding 1440 (24 hours) and taking modulo 1440 handles
		// wrapping across midnight (e.g. now is 23:30 and the export period starts at
		// 00:10 -> diff is 40 minutes), while periods earlier in the clock day that
		// belong to tomorrow (startMin < nowMin) wrap to > 60 minutes away.
		diff := (startMin - nowMin + 1440) % 1440
		if diff > 0 && diff < bestDiff {
			bestDiff = diff
			found = true
			isSolarOnly = p.SolarMode == types.SolarModeExport && p.BatteryMode != types.BatteryModeExport
		}
	}
	return found && isSolarOnly
}

// hasUpcomingBatteryExportWithinHour reports whether the next scheduled export
// period in sched starts in less than 1 hour (< 60 minutes) from now and includes
// battery export (BatteryModeExport).
func hasUpcomingBatteryExportWithinHour(sched *types.TOUSchedule, now time.Time) bool {
	if sched == nil || now.IsZero() {
		return false
	}
	nowMin := now.Hour()*60 + now.Minute()
	bestDiff := 60
	var found bool
	var isBatteryExport bool
	for _, p := range sched.Periods {
		if p.BatteryMode != types.BatteryModeExport && p.SolarMode != types.SolarModeExport {
			continue
		}
		startMin := p.StartHour*60 + p.StartMinute
		diff := (startMin - nowMin + 1440) % 1440
		if diff > 0 && diff < bestDiff {
			bestDiff = diff
			found = true
			isBatteryExport = p.BatteryMode == types.BatteryModeExport
		}
	}
	return found && isBatteryExport
}

type teslaModePlan struct {
	targetMode      string
	reserveSOC      float64
	newReserveSOC   float64
	allowGridCharge bool
	exportRule      string
	updatedGrid     bool
	updatedMode     bool
	updatedSOC      bool
	updatedTOU      bool
}

// SetModes sets the operating modes of the system.
func (b *Tesla) SetModes(ctx context.Context, bat types.BatteryMode, sol types.SolarMode, opts types.ModesOptions) (bool, error) {
	log.Ctx(ctx).DebugContext(ctx, "SetModes called", slog.Any("batteryMode", bat), slog.Any("solarMode", sol), slog.Any("opts", opts))
	b.mu.Lock()
	defer b.mu.Unlock()

	if bat == types.BatteryModeNoChange && sol == types.SolarModeNoChange {
		return false, nil
	}

	siteInfo, err := b.getSiteInfoWithCache(ctx, false)
	if err != nil {
		return false, err
	}

	liveStatus, err := b.getLiveStatusWithCache(ctx, false, true)
	if err != nil {
		return false, err
	}

	if liveStatus.StormModeActive {
		return b.handleStormMode(ctx, bat, siteInfo)
	}

	batteryCount := getBatteryCount(siteInfo)
	if isMaxBackupCharging(siteInfo, liveStatus, batteryCount) {
		// Leave default_real_mode and backup_reserve_percent untouched during Max Backup or
		// hardware calibration so we don't fight the Powerwall or break isMaxBackupCharging
		// detection on the next poll (which relies on default_real_mode == "self_consumption").
		log.Ctx(ctx).DebugContext(ctx, "tesla max backup or high-rate grid charging active, skipping mode updates",
			slog.Any("batteryMode", bat),
			slog.Any("solarMode", sol),
			slog.Float64("batteryPowerW", liveStatus.BatteryPowerW),
			slog.Float64("solarPowerW", liveStatus.SolarPowerW),
			slog.Float64("loadPowerW", liveStatus.LoadPowerW),
			slog.Float64("gridPowerW", liveStatus.GridPowerW),
			slog.Float64("batteryCount", batteryCount),
			slog.Float64("batterySOC", liveStatus.PercentageCharged),
			slog.Float64("configuredReserve", siteInfo.BackupReservePercent),
		)
		return false, nil
	}

	plan, err := b.computeTeslaModeTargets(ctx, bat, sol, opts, siteInfo, liveStatus)
	if err != nil {
		return false, err
	}

	b.applyTeslaAnomalyOverrides(ctx, bat, siteInfo, liveStatus, &plan)

	if err := b.computeTeslaExportRule(bat, sol, opts, siteInfo, &plan); err != nil {
		return false, err
	}

	if bat != types.BatteryModeNoChange && plan.targetMode != "" && siteInfo.DefaultRealMode != plan.targetMode {
		plan.updatedMode = true
	}

	b.checkTeslaTOUSchedule(ctx, bat, sol, opts, siteInfo, &plan)

	if b.settings.DryRun {
		b.logTeslaDryRun(ctx, opts, plan)
		return false, nil
	}

	return b.applyTeslaModeUpdates(ctx, bat, opts, liveStatus, plan)
}

func (b *Tesla) handleStormMode(ctx context.Context, bat types.BatteryMode, siteInfo teslaSiteInfoResponse) (bool, error) {
	if bat == types.BatteryModeNoChange {
		return false, nil
	}
	var targetAllowGridCharge bool
	switch bat {
	case types.BatteryModeChargeAny, types.BatteryModeLoad, types.BatteryModeStandby, types.BatteryModeExport:
		targetAllowGridCharge = b.settings.GridChargeBatteries
	default:
		return false, fmt.Errorf("unknown battery mode: %v", bat)
	}

	allowGridCharge := !siteInfo.Components.DisallowChargeFromGridWithSolarInstalled
	if allowGridCharge == targetAllowGridCharge {
		log.Ctx(ctx).DebugContext(ctx, "grid charge mode already set correctly in storm mode", slog.Bool("allowGridCharge", allowGridCharge))
		return false, nil
	}

	log.Ctx(ctx).InfoContext(ctx, "fixing grid charge mode in storm mode",
		slog.Bool("oldAllowGridCharge", allowGridCharge),
		slog.Bool("newAllowGridCharge", targetAllowGridCharge),
	)
	if b.settings.DryRun {
		log.Ctx(ctx).InfoContext(ctx, "dry run: would've updated grid import export in storm mode", slog.Bool("allowGridCharge", targetAllowGridCharge))
		return false, nil
	}

	if err := b.postGridImportExport(ctx, targetAllowGridCharge, siteInfo.Components.CustomerPreferredExportRule); err != nil {
		if !errors.Is(err, ErrUnauthorized) {
			log.Ctx(ctx).WarnContext(ctx, "failed to update tesla grid import export in storm mode", slog.Any("error", err))
		}
		return false, err
	}
	return true, nil
}

func (b *Tesla) computeTeslaModeTargets(
	ctx context.Context,
	bat types.BatteryMode,
	sol types.SolarMode,
	opts types.ModesOptions,
	siteInfo teslaSiteInfoResponse,
	liveStatus teslaLiveStatusResponse,
) (teslaModePlan, error) {
	allowGridCharge := !siteInfo.Components.DisallowChargeFromGridWithSolarInstalled
	targetAllowGridCharge := allowGridCharge || b.settings.GridChargeBatteries

	minSOC := b.settings.MinBatterySOC
	if opts.MinimumSOC != 0 {
		minSOC = float64(opts.MinimumSOC)
	}

	plan := teslaModePlan{
		targetMode:      siteInfo.DefaultRealMode,
		reserveSOC:      siteInfo.BackupReservePercent,
		newReserveSOC:   siteInfo.BackupReservePercent,
		allowGridCharge: allowGridCharge,
		exportRule:      siteInfo.Components.CustomerPreferredExportRule,
	}

	switch bat {
	case types.BatteryModeChargeAny:
		plan.targetMode, plan.newReserveSOC = computeTeslaChargeTarget(ctx, opts, liveStatus.PercentageCharged)
	case types.BatteryModeExport:
		plan.newReserveSOC = minSOC
		if b.settings.ManageTOUSchedules {
			plan.targetMode = "autonomous"
		} else {
			plan.targetMode = "self_consumption"
		}
	case types.BatteryModeLoad:
		plan.newReserveSOC = minSOC
		if b.settings.ManageTOUSchedules && sol == types.SolarModeExport {
			plan.targetMode = "autonomous"
		} else {
			// we set the SOC to the minimum battery SOC to ensure we start discharging
			// if we're somehow less than this soc, we'll charge from the solar, unless
			// solar is unavailable then it'll charge from the grid
			// it seems like this accepts an int value
			plan.targetMode = "self_consumption"
		}
	case types.BatteryModeStandby:
		plan.targetMode, plan.newReserveSOC, targetAllowGridCharge = b.computeTeslaStandbyTarget(ctx, sol, minSOC, liveStatus.PercentageCharged, targetAllowGridCharge)
	case types.BatteryModeNoChange:
		targetAllowGridCharge = allowGridCharge
	default:
		return teslaModePlan{}, fmt.Errorf("unknown battery mode: %v", bat)
	}

	if bat != types.BatteryModeNoChange && allowGridCharge != targetAllowGridCharge {
		log.Ctx(ctx).DebugContext(ctx, "updating tesla grid charge mode",
			slog.Bool("oldAllowGridCharge", allowGridCharge),
			slog.Bool("newAllowGridCharge", targetAllowGridCharge),
		)
		plan.allowGridCharge = targetAllowGridCharge
		plan.updatedGrid = true
	}

	if plan.newReserveSOC < 5 {
		plan.newReserveSOC = 5
	}
	// if tesla overshot our reserve SOC by less than 1 percent, ignore it
	if math.Abs(plan.newReserveSOC-plan.reserveSOC) <= 1.0 {
		plan.newReserveSOC = plan.reserveSOC
	}
	plan.updatedSOC = math.Round(plan.newReserveSOC) != math.Round(plan.reserveSOC)
	return plan, nil
}

func computeTeslaChargeTarget(ctx context.Context, opts types.ModesOptions, liveSOC float64) (string, float64) {
	// if they want to charge the battery then set the SOC to 100 to force it to
	// charge if its not charging already
	targetSOC := 100
	if opts.ChargeToSOC != 0 {
		targetSOC = opts.ChargeToSOC
	}
	socDelta := float64(targetSOC) - liveSOC
	if socDelta > 5.0 {
		log.Ctx(ctx).DebugContext(ctx, "using backup mode to reach target SOC",
			slog.Int("targetSOC", targetSOC),
			slog.Float64("liveSOC", liveSOC),
			slog.Float64("socDelta", socDelta),
		)
		return "backup", 100.0
	}

	newReserveSOC := float64(targetSOC)
	// handle Tesla limitation around 81-99 reserve
	if newReserveSOC >= 85.0 && newReserveSOC < 100.0 {
		newReserveSOC = 100.0
	} else if newReserveSOC > 80.0 && newReserveSOC < 85.0 {
		newReserveSOC = 80.0
	}
	return "self_consumption", newReserveSOC
}

func (b *Tesla) computeTeslaStandbyTarget(
	ctx context.Context,
	sol types.SolarMode,
	minSOC float64,
	liveSOC float64,
	targetAllowGridCharge bool,
) (string, float64, bool) {
	// we floor the SOC to ensure we don't set it to a value that would cause the
	// battery to charge
	// make sure we don't set it to less than the minimum battery SOC
	newReserveSOC := max(math.Floor(liveSOC), minSOC)
	if b.settings.ManageTOUSchedules && sol == types.SolarModeExport {
		return "autonomous", newReserveSOC, targetAllowGridCharge
	}
	if newReserveSOC >= 99 {
		return "self_consumption", 100.0, targetAllowGridCharge
	}
	if newReserveSOC > 80 {
		log.Ctx(ctx).DebugContext(ctx, "using backup mode with grid charging disabled for standby between 81% and 98% SOC",
			slog.Float64("soc", newReserveSOC),
			slog.Float64("liveSOC", liveSOC),
		)
		return "backup", 100.0, false
	}
	return "self_consumption", newReserveSOC, targetAllowGridCharge
}

func (b *Tesla) applyTeslaAnomalyOverrides(
	ctx context.Context,
	bat types.BatteryMode,
	siteInfo teslaSiteInfoResponse,
	liveStatus teslaLiveStatusResponse,
	plan *teslaModePlan,
) {
	if siteInfo.DefaultRealMode != "self_consumption" || liveStatus.PercentageCharged <= plan.reserveSOC+1.0 {
		return
	}

	// Detect unexpected grid charging when in load or standby mode.
	// If the hardware was already configured in self_consumption, SOC is above the configured reserve,
	// and the battery is unexpectedly charging from the grid, log a warning and force re-posting reserve/mode settings.
	// High-rate Max Backup / calibration charging is already short-circuited in SetModes before reaching here.
	unexpectedGridCharge := (bat == types.BatteryModeLoad || bat == types.BatteryModeStandby) &&
		liveStatus.BatteryPowerW < -100 &&
		(-liveStatus.BatteryPowerW)-liveStatus.SolarPowerW > 100
	if unexpectedGridCharge {
		log.Ctx(ctx).WarnContext(ctx, "unexpected battery grid charging detected, force updating backup reserve setting",
			slog.Float64("batteryPowerW", liveStatus.BatteryPowerW),
			slog.Float64("solarPowerW", liveStatus.SolarPowerW),
			slog.Float64("gridPowerW", liveStatus.GridPowerW),
			slog.Float64("batterySOC", liveStatus.PercentageCharged),
			slog.Float64("configuredReserve", plan.reserveSOC),
			slog.Float64("targetReserve", plan.newReserveSOC),
			slog.Any("batteryMode", bat),
			slog.String("defaultRealMode", siteInfo.DefaultRealMode),
		)
		plan.updatedSOC = true
		if plan.targetMode != "" {
			plan.updatedMode = true
		}
	}

	// Detect unexpected non-discharging when in load mode.
	// If in BatteryModeLoad, hardware is configured in self_consumption, SOC is above configured reserve (+1%),
	// home load is pulling from grid, but the battery is not discharging (> 100W),
	// log a warning and force re-posting reserve/mode settings.
	netUnservedLoadW := liveStatus.LoadPowerW - liveStatus.SolarPowerW
	unexpectedNonDischarge := bat == types.BatteryModeLoad &&
		liveStatus.BatteryPowerW <= 100 &&
		liveStatus.GridPowerW > 200 &&
		netUnservedLoadW > 200
	if unexpectedNonDischarge {
		log.Ctx(ctx).WarnContext(ctx, "unexpected battery non-discharge detected when battery should be powering load",
			slog.Float64("batteryPowerW", liveStatus.BatteryPowerW),
			slog.Float64("solarPowerW", liveStatus.SolarPowerW),
			slog.Float64("gridPowerW", liveStatus.GridPowerW),
			slog.Float64("loadPowerW", liveStatus.LoadPowerW),
			slog.Float64("batterySOC", liveStatus.PercentageCharged),
			slog.Float64("configuredReserve", plan.reserveSOC),
			slog.Float64("targetReserve", plan.newReserveSOC),
			slog.Any("batteryMode", bat),
			slog.String("defaultRealMode", siteInfo.DefaultRealMode),
		)
		plan.updatedSOC = true
		if plan.targetMode != "" {
			plan.updatedMode = true
		}
	}
}

func (b *Tesla) computeTeslaExportRule(
	bat types.BatteryMode,
	sol types.SolarMode,
	opts types.ModesOptions,
	siteInfo teslaSiteInfoResponse,
	plan *teslaModePlan,
) error {
	if bat == types.BatteryModeExport {
		if plan.exportRule != teslaExportRuleBatteryOk {
			plan.exportRule = teslaExportRuleBatteryOk
			plan.updatedGrid = true
		}
		return nil
	}

	switch sol {
	case types.SolarModeExport:
		if plan.exportRule != teslaExportRulePvOnly {
			plan.exportRule = teslaExportRulePvOnly
			plan.updatedGrid = true
		}
	case types.SolarModeAny:
		isAutonomous := plan.targetMode == "autonomous" || (plan.targetMode == "" && siteInfo.DefaultRealMode == "autonomous")
		targetRule := b.selectTeslaSolarAnyExportRule(opts.Schedule, siteInfo, isAutonomous)
		if plan.exportRule != "" && plan.exportRule != targetRule {
			plan.exportRule = targetRule
			plan.updatedGrid = true
		}
	case types.SolarModeNoExport:
		if plan.exportRule != "" && plan.exportRule != teslaExportRuleNever {
			plan.exportRule = teslaExportRuleNever
			plan.updatedGrid = true
		}
	case types.SolarModeNoChange:
		// Do nothing
	default:
		return fmt.Errorf("unknown solar mode: %v", sol)
	}
	return nil
}

func (b *Tesla) selectTeslaSolarAnyExportRule(schedule *types.TOUSchedule, siteInfo teslaSiteInfoResponse, isAutonomous bool) string {
	if !b.settings.GridExportBatteries {
		if b.settings.GridExportSolar {
			return teslaExportRulePvOnly
		}
		return teslaExportRuleNever
	}

	now := b.now(siteInfo)
	if isAutonomous {
		// When in autonomous (TOU) mode, Powerwall firmware controls peak exports on its own,
		// so do not set battery_ok unless a planned BatteryModeExport window starts within 1 hour.
		if hasUpcomingBatteryExportWithinHour(schedule, now) {
			return teslaExportRuleBatteryOk
		}
		if b.settings.GridExportSolar {
			return teslaExportRulePvOnly
		}
		return teslaExportRuleNever
	}

	// Since all planned export windows are included as ON_PEAK in the TOU schedule
	// and we do not control the exact moment the Powerwall starts an ON_PEAK period
	// (or our control loop may run slightly late), switch to pv_only less than an hour
	// ahead of an upcoming solar-only export period so the battery does not export
	// when that ON_PEAK window begins. There is no need to switch earlier than 1 hour ahead.
	if hasUpcomingSolarOnlyExportWithinHour(schedule, now) {
		return teslaExportRulePvOnly
	}
	return teslaExportRuleBatteryOk
}

func (b *Tesla) checkTeslaTOUSchedule(
	ctx context.Context,
	bat types.BatteryMode,
	sol types.SolarMode,
	opts types.ModesOptions,
	siteInfo teslaSiteInfoResponse,
	plan *teslaModePlan,
) {
	if !b.settings.ManageTOUSchedules || opts.Schedule == nil {
		return
	}

	isRateRudder := isTeslaRateRudderTariff(siteInfo.TariffContentV2)
	needsExport := bat == types.BatteryModeExport || sol == types.SolarModeExport
	if !isRateRudder && !needsExport {
		log.Ctx(ctx).DebugContext(ctx, "tesla schedule is manually configured and export is not required, skipping schedule update")
		return
	}

	shouldUpdate := !isTeslaScheduleMatch(siteInfo.TariffContentV2, opts.Schedule, b.now(siteInfo))
	if plan.updatedMode && plan.targetMode == "autonomous" {
		shouldUpdate = true
	}
	if !shouldUpdate {
		log.Ctx(ctx).DebugContext(ctx, "tesla tou schedule already matches, skipping updateTOUSettings")
		return
	}

	plan.updatedTOU = true
	log.Ctx(ctx).DebugContext(ctx, "saving tesla tou schedule",
		slog.Any("schedule", opts.Schedule),
		slog.Bool("updatedMode", plan.updatedMode),
	)
}

func (b *Tesla) logTeslaDryRun(ctx context.Context, opts types.ModesOptions, plan teslaModePlan) {
	if plan.updatedMode {
		log.Ctx(ctx).InfoContext(ctx, "dry run: would've updated operation mode", slog.String("mode", plan.targetMode))
	}
	if plan.updatedSOC {
		log.Ctx(ctx).InfoContext(ctx, "dry run: would've updated backup reserve", slog.Float64("soc", plan.newReserveSOC))
	}
	if plan.updatedGrid {
		log.Ctx(ctx).InfoContext(ctx, "dry run: would've updated grid import export", slog.Bool("allowGridCharge", plan.allowGridCharge), slog.String("exportRule", plan.exportRule))
	}
	if plan.updatedTOU {
		log.Ctx(ctx).InfoContext(ctx, "dry run: would've updated tesla time_of_use_settings", slog.Any("schedule", opts.Schedule))
	}
}

func (b *Tesla) postGridImportExport(ctx context.Context, allowGridCharge bool, exportRule string) error {
	path := fmt.Sprintf("api/1/energy_sites/%d/grid_import_export", b.energySiteID)
	payload := map[string]any{
		"disallow_charge_from_grid_with_solar_installed": !allowGridCharge,
		"customer_preferred_export_rule":                 exportRule,
	}
	req, err := b.base.newPOSTRequest(ctx, "POST", path, b.token, b.baseURL, payload)
	if err != nil {
		return err
	}
	return b.base.doRequest(req, nil)
}

func (b *Tesla) applyTeslaModeUpdates(
	ctx context.Context,
	bat types.BatteryMode,
	opts types.ModesOptions,
	liveStatus teslaLiveStatusResponse,
	plan teslaModePlan,
) (bool, error) {
	if plan.updatedGrid {
		log.Ctx(ctx).InfoContext(ctx, "updating tesla grid import export", slog.Bool("allowGridCharge", plan.allowGridCharge), slog.String("exportRule", plan.exportRule))
		if err := b.postGridImportExport(ctx, plan.allowGridCharge, plan.exportRule); err != nil {
			if !errors.Is(err, ErrUnauthorized) {
				log.Ctx(ctx).WarnContext(ctx, "failed to update tesla grid import export", slog.Any("error", err))
			}
			return false, err
		}
		b.siteInfoCache.Components.CustomerPreferredExportRule = plan.exportRule
		b.siteInfoCache.Components.DisallowChargeFromGridWithSolarInstalled = !plan.allowGridCharge
		b.siteInfoExpiry = time.Time{}
	}

	if plan.updatedTOU {
		if err := b.updateTOUSettings(ctx, opts.Schedule); err != nil {
			return false, err
		}
	}

	if plan.updatedMode {
		log.Ctx(ctx).InfoContext(ctx, "updating tesla operation mode", slog.String("mode", plan.targetMode))
		path := fmt.Sprintf("api/1/energy_sites/%d/operation", b.energySiteID)
		payload := map[string]string{"default_real_mode": plan.targetMode}
		req, err := b.base.newPOSTRequest(ctx, "POST", path, b.token, b.baseURL, payload)
		if err != nil {
			return false, err
		}
		if err := b.base.doRequest(req, nil); err != nil {
			if !errors.Is(err, ErrUnauthorized) {
				log.Ctx(ctx).WarnContext(ctx, "failed to update tesla operation mode", slog.Any("error", err))
			}
			return false, err
		}
		b.siteInfoCache.DefaultRealMode = plan.targetMode
		b.siteInfoExpiry = time.Time{}
	}

	if plan.updatedSOC {
		log.Ctx(ctx).InfoContext(ctx,
			"updating tesla backup reserve",
			slog.Float64("soc", plan.newReserveSOC),
			slog.Float64("previous", plan.reserveSOC),
		)
		path := fmt.Sprintf("api/1/energy_sites/%d/backup", b.energySiteID)
		payload := map[string]float64{"backup_reserve_percent": plan.newReserveSOC}
		req, err := b.base.newPOSTRequest(ctx, "POST", path, b.token, b.baseURL, payload)
		if err != nil {
			return false, err
		}
		if err := b.base.doRequest(req, nil); err != nil {
			if !errors.Is(err, ErrUnauthorized) {
				log.Ctx(ctx).WarnContext(ctx, "failed to update tesla backup reserve", slog.Any("error", err))
			}
			return false, err
		}
		b.siteInfoCache.BackupReservePercent = plan.newReserveSOC
		b.siteInfoExpiry = time.Time{}
	}

	changed := plan.updatedMode || plan.updatedSOC || plan.updatedGrid || plan.updatedTOU

	if plan.updatedSOC {
		if wg := common.CtxWaitGroup(ctx); wg != nil {
			parentCtx := common.CtxWaitGroupParent(ctx)
			wg.Add(1)
			go func(ctx context.Context) {
				defer wg.Done()
				asyncCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
				defer cancel()
				if parentCtx != nil {
					stop := context.AfterFunc(parentCtx, cancel)
					defer stop()
					if parentCtx.Err() != nil {
						cancel()
					}
				}
				b.verifyBackupReserve(asyncCtx, bat, plan.newReserveSOC, liveStatus)
			}(ctx)
		}
	}

	return changed, nil
}

func liveStatusChanged(prev, current teslaLiveStatusResponse) bool {
	if math.Abs(current.PercentageCharged-prev.PercentageCharged) >= 0.01 {
		return true
	}
	if math.Abs(current.BatteryPowerW-prev.BatteryPowerW) >= 1.0 {
		return true
	}
	if math.Abs(current.SolarPowerW-prev.SolarPowerW) >= 1.0 {
		return true
	}
	if math.Abs(current.GridPowerW-prev.GridPowerW) >= 1.0 {
		return true
	}
	if math.Abs(current.LoadPowerW-prev.LoadPowerW) >= 1.0 {
		return true
	}
	if current.GridStatus != prev.GridStatus || current.IslandStatus != prev.IslandStatus {
		return true
	}
	return false
}

func isTeslaReserveBehaviorValid(targetBat types.BatteryMode, expectedReserve float64, liveStatus teslaLiveStatusResponse) bool {
	switch targetBat {
	case types.BatteryModeLoad:
		// In Load mode: if battery SOC is above expected reserve and home has net unserved load (>200W),
		// but battery is unexpectedly not discharging (<=100W) and grid is importing (>200W),
		// the battery is failing to power the load.
		netUnservedLoadW := liveStatus.LoadPowerW - liveStatus.SolarPowerW
		return !(liveStatus.PercentageCharged > expectedReserve+1.0 && netUnservedLoadW > 200 && liveStatus.BatteryPowerW <= 100 && liveStatus.GridPowerW > 200)
	case types.BatteryModeChargeAny:
		// In ChargeAny mode: if the battery is fully charged (>=99%), no further charging power flow is expected.
		// If battery is under 80%, it should be actively charging at more than 1 kW (BatteryPowerW < -1000).
		// Otherwise (80% to 99%), behavior is valid if battery is actively charging (<-100W).
		if liveStatus.PercentageCharged >= 99.0 {
			return true
		}
		if liveStatus.PercentageCharged < 80.0 {
			return liveStatus.BatteryPowerW < -1000
		}
		return liveStatus.BatteryPowerW < -100
	case types.BatteryModeStandby:
		// In Standby mode:
		// 1. If SOC is above reserve, battery should not be unexpectedly charging from grid (<-100W).
		// 2. If SOC is at or below expected reserve (-1%), battery should not still be discharging (>100W).
		if liveStatus.PercentageCharged > expectedReserve+1.0 && liveStatus.BatteryPowerW < -100 && (-liveStatus.BatteryPowerW)-liveStatus.SolarPowerW > 100 {
			return false
		}
		if liveStatus.PercentageCharged <= expectedReserve-1.0 && liveStatus.BatteryPowerW > 100 {
			return false
		}
		return true
	default:
		return true
	}
}

func (b *Tesla) verifyBackupReserve(
	ctx context.Context,
	targetBat types.BatteryMode,
	expectedReserve float64,
	prevLiveStatus teslaLiveStatusResponse,
) {
	stepDelay := 1 * time.Minute
	b.mu.Lock()
	if b.verifyDelay > 0 {
		stepDelay = b.verifyDelay
	}
	b.mu.Unlock()

	for attempt := 1; attempt <= 2; attempt++ {
		select {
		case <-time.After(stepDelay):
		case <-ctx.Done():
			return
		}

		b.mu.Lock()
		siteInfo, err := b.getSiteInfoWithCache(ctx, true)
		if err != nil {
			b.mu.Unlock()
			log.Ctx(ctx).WarnContext(ctx, "tesla backup reserve verification: failed to fetch site_info", slog.Any("error", err))
			return
		}

		liveStatus, err := b.getLiveStatusWithCache(ctx, true, true)
		b.mu.Unlock()
		if err != nil {
			log.Ctx(ctx).WarnContext(ctx, "tesla backup reserve verification: failed to fetch live_status", slog.Any("error", err))
			return
		}

		if liveStatus.StormModeActive || isMaxBackupCharging(siteInfo, liveStatus, getBatteryCount(siteInfo)) {
			log.Ctx(ctx).DebugContext(ctx, "tesla backup reserve verification: storm mode or max backup active, skipping retry",
				slog.Bool("stormModeActive", liveStatus.StormModeActive),
				slog.Float64("batteryPowerW", liveStatus.BatteryPowerW),
				slog.Float64("batterySOC", liveStatus.PercentageCharged),
				slog.Float64("expectedReserve", expectedReserve),
				slog.Float64("actualReserve", siteInfo.BackupReservePercent),
			)
			return
		}

		currentReserve := siteInfo.BackupReservePercent
		reserveMatches := math.Abs(currentReserve-expectedReserve) <= 1.0
		refreshed := liveStatusChanged(prevLiveStatus, liveStatus) || reserveMatches

		if !refreshed {
			if attempt == 1 {
				log.Ctx(ctx).DebugContext(ctx, "tesla backup reserve verification: live_status unchanged after 1 minute, waiting another minute")
				continue
			}
			log.Ctx(ctx).WarnContext(ctx, "tesla backup reserve verification: live_status did not update after 2 minutes, bailing out",
				slog.Float64("expectedReserve", expectedReserve),
				slog.Float64("actualReserve", currentReserve),
				slog.Any("prevLiveStatus", prevLiveStatus),
				slog.Any("liveStatus", liveStatus),
			)
			return
		}

		if reserveMatches && isTeslaReserveBehaviorValid(targetBat, expectedReserve, liveStatus) {
			log.Ctx(ctx).InfoContext(
				ctx,
				"tesla backup reserve verification succeeded",
				slog.Float64("expectedReserve", expectedReserve),
				slog.Float64("actualReserve", currentReserve),
				slog.Any("prevLiveStatus", prevLiveStatus),
				slog.Any("liveStatus", liveStatus),
			)
			return
		}

		log.Ctx(ctx).WarnContext(
			ctx,
			"tesla backup reserve not applied, retrying backup reserve setting",
			slog.Float64("expectedReserve", expectedReserve),
			slog.Float64("actualReserve", currentReserve),
			slog.Any("prevLiveStatus", prevLiveStatus),
			slog.Any("liveStatus", liveStatus),
		)

		b.mu.Lock()
		energySiteID := b.energySiteID
		token := b.token
		baseURL := b.baseURL
		b.mu.Unlock()

		path := fmt.Sprintf("api/1/energy_sites/%d/backup", energySiteID)
		payload := map[string]float64{"backup_reserve_percent": expectedReserve}
		req, err := b.base.newPOSTRequest(ctx, "POST", path, token, baseURL, payload)
		if err != nil {
			log.Ctx(ctx).ErrorContext(ctx, "tesla backup reserve verification retry: failed to create request", slog.Any("error", err))
			return
		}
		if err := b.base.doRequest(req, nil); err != nil {
			if errors.Is(err, ErrUnauthorized) {
				log.Ctx(ctx).WarnContext(ctx, "tesla backup reserve verification retry: failed to update tesla backup reserve", slog.Any("error", err))
			} else {
				log.Ctx(ctx).ErrorContext(ctx, "tesla backup reserve verification retry: failed to update tesla backup reserve", slog.Any("error", err))
			}
		} else {
			log.Ctx(ctx).DebugContext(ctx, "tesla backup reserve verification set reserve again", slog.Float64("soc", expectedReserve))
		}
		return
	}
}

// GetEnergyHistory returns the energy history for the specified period.
func (b *Tesla) GetEnergyHistory(ctx context.Context, start, end time.Time) ([]types.DailyEnergyStats, error) {
	log.Ctx(ctx).DebugContext(ctx, "getting tesla energy history", slog.Time("start", start), slog.Time("end", end))
	b.mu.Lock()
	defer b.mu.Unlock()

	siteInfo, err := b.getSiteInfoWithCache(ctx, false)
	if err != nil {
		return nil, err
	}

	tz := siteInfo.InstallationTimeZone
	if tz == "" {
		tz = "UTC"
	}
	loc, err := common.LoadLocation(tz)
	if err != nil {
		log.Ctx(ctx).WarnContext(ctx, "failed to load timezone, defaulting to UTC", slog.String("tz", tz), slog.Any("error", err))
		loc = time.UTC
	}

	hourlyStats := make(map[string]*types.EnergyStats)

	startInLoc := start.In(loc)
	endInLoc := end.In(loc)
	startDay := time.Date(startInLoc.Year(), startInLoc.Month(), startInLoc.Day(), 0, 0, 0, 0, loc)
	endDay := time.Date(endInLoc.Year(), endInLoc.Month(), endInLoc.Day(), 0, 0, 0, 0, loc)
	lastDayToFetch := endDay
	// since the points look backward, we need to include the next day to get the
	// last period of the last day but if its in the future there's no point
	// in fetching it
	if nextDay := lastDayToFetch.AddDate(0, 0, 1); !nextDay.After(time.Now()) {
		lastDayToFetch = nextDay
	}
	current := startDay

	limiter := rate.NewLimiter(rate.Limit(4), 4)
	for !current.After(lastDayToFetch) {
		if current.After(time.Now()) {
			break
		}

		if err := limiter.Wait(ctx); err != nil {
			return nil, err
		}

		dayEnd := current.AddDate(0, 0, 1).Add(-time.Second)

		// Fetch energy history for this day
		var energyRes teslaCalendarHistoryResponse
		if err := b.getCalendarHistory(ctx, "energy", current, dayEnd, loc, tz, &energyRes); err != nil {
			return nil, err
		}

		now := time.Now().In(loc)
		// Aggregate energy data into hourly buckets
		for _, ts := range energyRes.TimeSeries {
			t, err := time.Parse(time.RFC3339, ts.Timestamp)
			if err != nil {
				log.Ctx(ctx).WarnContext(ctx, "failed to parse timestamp", slog.String("timestamp", ts.Timestamp), slog.Any("error", err))
				continue
			}
			tInLoc := t.In(loc)
			if tInLoc.After(now) {
				continue
			}
			// The data is for the preceding period, so we subtract 1 minute to shift the
			// "end of hour" timestamp (e.g. 10:00:00) into the correct bucket (09:00:00).
			bucketT := tInLoc.Add(-time.Minute)
			hourKey := bucketT.Truncate(time.Hour).Format(time.RFC3339)
			if _, exists := hourlyStats[hourKey]; !exists {
				hourlyStats[hourKey] = &types.EnergyStats{
					TSHourStart:  bucketT.Truncate(time.Hour),
					TimeLocation: loc.String(),
				}
			}
			s := hourlyStats[hourKey]

			s.SolarKWH += ts.SolarEnergyExportedWH / 1000.0
			s.BatteryChargedKWH += (ts.BatteryEnergyImportedFromGridWH + ts.BatteryEnergyImportedFromSolarWH) / 1000.0
			s.BatteryUsedKWH += ts.BatteryEnergyExportedWH / 1000.0
			s.GridImportKWH += ts.GridEnergyImportedWH / 1000.0
			s.GridExportKWH += (ts.GridEnergyExportedFromSolarWH + ts.GridEnergyExportedFromBatteryWH) / 1000.0
			s.VPPExportKWH += ts.GridServicesEnergyExportedWH / 1000.0
			s.HomeKWH += (ts.ConsumerEnergyImportedFromGridWH + ts.ConsumerEnergyImportedFromSolarWH + ts.ConsumerEnergyImportedFromBatteryWH) / 1000.0
			s.SolarToHomeKWH += ts.ConsumerEnergyImportedFromSolarWH / 1000.0
			s.SolarToBatteryKWH += ts.BatteryEnergyImportedFromSolarWH / 1000.0
			s.SolarToGridKWH += ts.GridEnergyExportedFromSolarWH / 1000.0
			s.BatteryToHomeKWH += ts.ConsumerEnergyImportedFromBatteryWH / 1000.0
			s.BatteryToGridKWH += ts.GridEnergyExportedFromBatteryWH / 1000.0
		}

		// Fetch SOE history for this day but SOE is believed to be exact SOE values
		// for the timestamp so we don't need to fetch ahead
		if !current.After(endDay) {
			var soeRes teslaSOEResponse
			if err := b.getCalendarHistory(ctx, "soe", current, dayEnd, loc, tz, &soeRes); err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				log.Ctx(ctx).WarnContext(ctx, "failed to get SOE history, continuing without SOC data", slog.Any("error", err))
			} else {
				// Merge SOE data into hourly buckets
				for _, soeEntry := range soeRes.TimeSeries {
					t, err := time.Parse(time.RFC3339, soeEntry.Timestamp)
					if err != nil {
						continue
					}
					tInLoc := t.In(loc)
					if tInLoc.After(now) {
						continue
					}
					hourStart := tInLoc.Truncate(time.Hour)
					// An exact hour-boundary reading (e.g. 11:00:00) marks both the start of the
					// new hour and the end of the previous hour. Include it in the previous hour's
					// bucket as well so MinBatterySOC/MaxBatterySOC cover the full hour.
					if tInLoc.Equal(hourStart) {
						prevKey := hourStart.Add(-time.Hour).Format(time.RFC3339)
						if prevS, prevExists := hourlyStats[prevKey]; prevExists {
							if prevS.MinBatterySOC == 0 && prevS.MaxBatterySOC == 0 {
								prevS.MinBatterySOC = soeEntry.SOE
								prevS.MaxBatterySOC = soeEntry.SOE
							} else {
								if soeEntry.SOE < prevS.MinBatterySOC {
									prevS.MinBatterySOC = soeEntry.SOE
								}
								if soeEntry.SOE > prevS.MaxBatterySOC {
									prevS.MaxBatterySOC = soeEntry.SOE
								}
							}
						}
					}
					hourKey := hourStart.Format(time.RFC3339)

					s, exists := hourlyStats[hourKey]
					if !exists {
						// SOE entry for hour without energy data; create a bucket
						s = &types.EnergyStats{
							TSHourStart:   hourStart,
							TimeLocation:  loc.String(),
							MinBatterySOC: soeEntry.SOE,
							MaxBatterySOC: soeEntry.SOE,
						}
						hourlyStats[hourKey] = s
						continue
					}

					if s.MinBatterySOC == 0 && s.MaxBatterySOC == 0 {
						// First SOE for this bucket
						s.MinBatterySOC = soeEntry.SOE
						s.MaxBatterySOC = soeEntry.SOE
					} else {
						if soeEntry.SOE < s.MinBatterySOC {
							s.MinBatterySOC = soeEntry.SOE
						}
						if soeEntry.SOE > s.MaxBatterySOC {
							s.MaxBatterySOC = soeEntry.SOE
						}
					}
				}
			}
		}

		current = current.AddDate(0, 0, 1)
	}

	dailyMap := make(map[string][]types.EnergyStats)
	var sortedDayKeys []string

	for _, s := range hourlyStats {
		dayStart := time.Date(s.TSHourStart.Year(), s.TSHourStart.Month(), s.TSHourStart.Day(), 0, 0, 0, 0, loc)
		dayKey := dayStart.Format("2006-01-02")
		if _, exists := dailyMap[dayKey]; !exists {
			sortedDayKeys = append(sortedDayKeys, dayKey)
		}
		dailyMap[dayKey] = append(dailyMap[dayKey], *s)
	}

	for _, list := range dailyMap {
		sort.Slice(list, func(i, j int) bool {
			return list[i].TSHourStart.Before(list[j].TSHourStart)
		})
	}

	sort.Strings(sortedDayKeys)

	var result []types.DailyEnergyStats
	for _, key := range sortedDayKeys {
		dayStart, err := time.ParseInLocation("2006-01-02", key, loc)
		if err != nil {
			return nil, fmt.Errorf("failed to parse day key %s: %w", key, err)
		}

		// Filter based on the requested start and end bounds per the overall intent,
		// but since we keep whole days, we just check if the day intersects the requested range reasonably
		// actually, let's just return the full days that we fetched!
		if dayStart.After(endDay) || dayStart.Before(startDay) {
			continue
		}

		result = append(result, types.DailyEnergyStats{
			TSDayStart:   dayStart,
			TimeLocation: loc.String(),
			Hourly:       dailyMap[key],
		})
	}

	return result, nil
}

func (b *baseTesla) RegisterTesla(ctx context.Context, domain string) error {
	log.Ctx(ctx).InfoContext(ctx, "registering tesla partner")
	for region, baseURL := range b.baseURLs {
		// 1. Get Partner Token
		// see https://developer.tesla.com/docs/fleet-api/authentication/partner-tokens
		data := url.Values{}
		data.Set("grant_type", "client_credentials")
		data.Set("scope", teslaScopes)
		res, err := b.doTokenRequest(ctx, baseURL, data)
		if err != nil {
			return fmt.Errorf("partner token request failed for region %s: %w", region, err)
		}

		// 2. Call Register Endpoint
		req, err := b.newPOSTRequest(ctx, "POST", "api/1/partner_accounts", res.AccessToken, baseURL, teslaRegisterRequest{
			Domain: domain,
		})
		if err != nil {
			return fmt.Errorf("partner register request failed for region %s: %w", region, err)
		}
		if err := b.doRequest(req, nil); err != nil {
			return fmt.Errorf("partner register request failed for region %s: %w", region, err)
		}
	}

	log.Ctx(ctx).InfoContext(ctx, "tesla partner register success")
	return nil
}

// TeslaPublicKeyPEM returns the public key PEM for the configured private key.
func (m *Map) TeslaPublicKeyPEM() string {
	if m.baseTesla == nil {
		return ""
	}
	return m.baseTesla.pubPEM
}

type teslaProduct struct {
	EnergySiteID int64  `json:"energy_site_id"`
	DeviceType   string `json:"device_type"`
	ResourceType string `json:"resource_type"`
	GatewayID    string `json:"gateway_id"`
	// this is sometimes a string and sometimes a number
	ID any `json:"id"`
}

type teslaProductsResponse []teslaProduct

type teslaSiteInfoResponse struct {
	BackupReservePercent float64 `json:"backup_reserve_percent"`
	// DefaultRealMode can be autonomous or self_consumption
	DefaultRealMode      string              `json:"default_real_mode"`
	NameplateEnergyWH    float64             `json:"nameplate_energy"`
	NameplatePowerW      float64             `json:"nameplate_power"`
	BatteryCount         int                 `json:"battery_count"`
	InstallationTimeZone string              `json:"installation_time_zone"`
	Components           teslaSiteComponents `json:"components"`
	Version              string              `json:"version"`
	UserSettings         struct {
		StormModeEnabled bool `json:"storm_mode_enabled"`
	} `json:"user_settings"`
	TariffContentV2     map[string]any `json:"tariff_content_v2"`
	MaxSiteMeterPowerAC float64        `json:"max_site_meter_power_ac"`
	MinSiteMeterPowerAC float64        `json:"min_site_meter_power_ac"`
}

type teslaSiteComponents struct {
	Solar bool `json:"solar"`

	Battery     bool                         `json:"battery"`
	Batteries   []teslaSiteComponentsBattery `json:"batteries"`
	Gateways    []teslaSiteComponentsGateway `json:"gateways"`
	BatteryType string                       `json:"battery_type"`

	Grid             bool `json:"grid"`
	Backup           bool `json:"backup"`
	LoadMeter        bool `json:"load_meter"`
	StormModeCapable bool `json:"storm_mode_capable"`
	Configurable     bool `json:"configurable"`
	// can be pv_only or battery_ok
	CustomerPreferredExportRule              string `json:"customer_preferred_export_rule"`
	DisallowChargeFromGridWithSolarInstalled bool   `json:"disallow_charge_from_grid_with_solar_installed"`
	// can be pv_only or battery_ok
	NetMeterMode                  string `json:"net_meter_mode"`
	EditSettingEnergyExports      bool   `json:"edit_setting_energy_exports"`
	EditSettingGridCharging       bool   `json:"edit_setting_grid_charging"`
	EditSettingPermissionToExport bool   `json:"edit_setting_permission_to_export"`
}

type teslaSiteComponentsGateway struct {
	DeviceID             string  `json:"device_id"`
	SerialNumber         string  `json:"serial_number"`
	PartNumber           string  `json:"part_number"`
	PartName             string  `json:"part_name"`
	IsActive             bool    `json:"is_active"`
	SiteID               string  `json:"site_id"`
	FirmwareVersion      string  `json:"firmware_version"`
	UpdatedDatetime      string  `json:"updated_datetime"`
	NameplatePowerWatts  float64 `json:"nameplate_power_watts"`
	NameplateEnergyWatts float64 `json:"nameplate_energy_watts"`
}

type teslaSiteComponentsBattery struct {
	DeviceID                    string  `json:"device_id"`
	Active                      bool    `json:"is_active"`
	NameplateEnergyWH           float64 `json:"nameplate_energy"`
	NameplateMaxChargePowerW    float64 `json:"nameplate_max_charge_power"`
	NameplateMaxDischargePowerW float64 `json:"nameplate_max_discharge_power"`
	PartName                    string  `json:"part_name"`
	PartNumber                  string  `json:"part_number"`
	SerialNumber                string  `json:"serial_number"`
}

type teslaLiveStatusResponse struct {
	SolarPowerW        float64 `json:"solar_power"`
	BatteryPowerW      float64 `json:"battery_power"`
	GridPowerW         float64 `json:"grid_power"`
	LoadPowerW         float64 `json:"load_power"`
	PercentageCharged  float64 `json:"percentage_charged"`
	StormModeActive    bool    `json:"storm_mode_active"`
	GridServicesActive bool    `json:"grid_services_active"`
	GridServicesPowerW float64 `json:"grid_services_power"`
	// GridStatus can be "Active", not sure what else
	GridStatus string `json:"grid_status"`
	// IslandStatus can be "on_grid", not sure what else
	IslandStatus string `json:"island_status"`
}

type teslaRegisterRequest struct {
	Domain string `json:"domain"`
}

type teslaErrorResponse struct {
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

type teslaCalendarHistoryTimeSeries struct {
	Timestamp                           string  `json:"timestamp"`
	SolarEnergyExportedWH               float64 `json:"solar_energy_exported"`
	BatteryEnergyExportedWH             float64 `json:"battery_energy_exported"`
	BatteryEnergyImportedFromGridWH     float64 `json:"battery_energy_imported_from_grid"`
	BatteryEnergyImportedFromSolarWH    float64 `json:"battery_energy_imported_from_solar"`
	GridEnergyImportedWH                float64 `json:"grid_energy_imported"`
	GridEnergyExportedFromSolarWH       float64 `json:"grid_energy_exported_from_solar"`
	GridEnergyExportedFromBatteryWH     float64 `json:"grid_energy_exported_from_battery"`
	ConsumerEnergyImportedFromGridWH    float64 `json:"consumer_energy_imported_from_grid"`
	ConsumerEnergyImportedFromSolarWH   float64 `json:"consumer_energy_imported_from_solar"`
	ConsumerEnergyImportedFromBatteryWH float64 `json:"consumer_energy_imported_from_battery"`
	TotalHomeUsageWH                    float64 `json:"total_home_usage"`
	TotalSolarGenerationWH              float64 `json:"total_solar_generation"`
	TotalBatteryChargeWH                float64 `json:"total_battery_charge"`
	TotalGridEnergyExportedWH           float64 `json:"total_grid_energy_exported"`
	GridServicesEnergyExportedWH        float64 `json:"grid_services_energy_exported"`
}

type teslaCalendarHistoryResponse struct {
	SerialNumber string                           `json:"serial_number"`
	Period       string                           `json:"period"`
	TimeSeries   []teslaCalendarHistoryTimeSeries `json:"time_series"`
}

type teslaSOETimeSeries struct {
	Timestamp string  `json:"timestamp"`
	SOE       float64 `json:"soe"`
}

type teslaSOEResponse struct {
	SerialNumber string               `json:"serial_number"`
	Period       string               `json:"period"`
	TimeSeries   []teslaSOETimeSeries `json:"time_series"`
}
