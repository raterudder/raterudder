package ess

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // MD5 is mandated by the FranklinWH API protocol
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/raterudder/raterudder/pkg/common"
	"github.com/raterudder/raterudder/pkg/feats"
	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/types"
	"golang.org/x/time/rate"
)

var ffFranklinBackupToCharge = feats.Bool("franklinBackupToCharge", false)

const franklinLoginPath = "hes-gateway/terminal/initialize/appUserOrInstallerLogin"

// Franklin implements the System interface for FranklinWH.
// It interacts with the FranklinWH API to monitor and control the energy storage system.
type Franklin struct {
	client               *http.Client
	baseURL              string
	username             string
	md5Password          string
	userType             string
	gatewayID            string
	tokenStr             string
	mu                   sync.Mutex
	settings             types.Settings
	deviceInfoCache      franklinDeviceInfoV2Result
	deviceInfoExpiry     time.Time
	powerCapConfigCache  []franklinPowerCapConfigResult
	powerCapConfigExpiry time.Time
	runtimeDataCache     franklinDeviceCompositeInfoResult
	runtimeDataExpiry    time.Time
	powerControlCache    franklinGetPowerControlSettingResult
	powerControlExpiry   time.Time
	backupChargeActive   bool

	// retry delays for getDeviceCompositeInfo valid: false failures
	retryDelay1 time.Duration
	retryDelay2 time.Duration

	// delay after saveTouDispatch before updating reserve SOC or switching modes
	touDispatchDelay time.Duration

	sleepFunc func(context.Context, time.Duration) error
}

type franklinWorkMode int

const (
	franklinWorkModeTimeOfUse           franklinWorkMode = 1 // Time-of-Use mode (TOU)
	franklinWorkModeSelfConsumption     franklinWorkMode = 2 // Self-Consumption mode
	franklinWorkModeEmergencyBackup     franklinWorkMode = 3 // Emergency Backup mode (reserve SOC locked to 100%)
	franklinWorkModeSmartEnergyDispatch franklinWorkMode = 7 // Smart Energy Dispatch mode (cloud AI-driven optimization)

	// Special runtime overlay mode IDs reported in RuntimeData.TOUID (JSON "mode"):
	franklinOverlayModeStormHedge franklinWorkMode = 6 // Storm Hedge active override (grid charge, 100% reserve SOC)
	franklinOverlayModeVPP        franklinWorkMode = 9 // Virtual Power Plant (VPP) demand response event active
)

func (m franklinWorkMode) String() string {
	switch m {
	case franklinWorkModeTimeOfUse:
		return "Time-of-Use"
	case franklinWorkModeSelfConsumption:
		return "Self-Consumption"
	case franklinWorkModeEmergencyBackup:
		return "Emergency Backup"
	case franklinWorkModeSmartEnergyDispatch:
		return "Smart Energy Dispatch"
	case franklinOverlayModeStormHedge:
		return "Storm Hedge"
	case franklinOverlayModeVPP:
		return "VPP"
	default:
		return fmt.Sprintf("WorkMode(%d)", int(m))
	}
}

type franklinMode struct {
	ID                int
	Name              string
	WorkMode          franklinWorkMode
	OldIndex          int
	ElectricityType   int
	ReserveSOC        float64
	CanEditReserveSOC bool
}

func newFranklin() *Franklin {
	return &Franklin{
		client:           common.HTTPClient(10 * time.Second),
		baseURL:          "https://energy.franklinwh.com",
		retryDelay1:      5 * time.Second,
		retryDelay2:      10 * time.Second,
		touDispatchDelay: 5 * time.Second,
	}
}

func franklinInfo() types.ESSProviderInfo {
	return types.ESSProviderInfo{
		ID:   "franklin",
		Name: "FranklinWH",
		Credentials: []types.ESSCredentialField{
			{
				Field:    "username",
				Name:     "Email",
				Type:     types.ESSCredentialFieldTypeString,
				Required: true,
			},
			{
				Field:    "password",
				Name:     "Password",
				Type:     types.ESSCredentialFieldTypePassword,
				Required: true,
			},
			{
				Field:       "gatewayID",
				Name:        "Gateway ID (Optional)",
				Type:        types.ESSCredentialFieldTypeString,
				Required:    false,
				Description: "If left empty, RateRudder will attempt to auto-discover the gateway ID.",
			},
		},
	}
}

func (f *Franklin) Name() string {
	return "franklin"
}

// ApplySettings applies the given settings to the Franklin struct.
func (f *Franklin) ApplySettings(ctx context.Context, settings types.Settings) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settings = settings
	if settings.DryRun {
		f.backupChargeActive = false
	}
	return nil
}

// Authenticate logs into franklin and fetches the default gateway if its not
// filled in. If a valid token is already stored in creds, it is restored to
// avoid an unnecessary login round-trip. A fresh login is only performed when
// the username/password has changed or no stored token is available. After a
// successful login the new token is written back into creds so the caller can
// persist it.
func (f *Franklin) Authenticate(ctx context.Context, creds types.Credentials) (types.Credentials, bool, error) {
	if creds.Franklin == nil || creds.Franklin.Username == "" || (creds.Franklin.Password == "" && creds.Franklin.MD5Password == "") { //nolint:staticcheck // backward compatibility with legacy MD5 credentials
		return creds, false, ErrCredentialsMissing
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	var changed bool
	var currentMD5 string
	if creds.Franklin.Password != "" {
		// MD5 is mandated by the FranklinWH API protocol for authentication.
		// It is not used for secure password storage in RateRudder.
		// codeql[go/insecure-hashing]
		// nolint:gosec
		hash := md5.Sum([]byte(creds.Franklin.Password))
		currentMD5 = hex.EncodeToString(hash[:])
		if creds.Franklin.MD5Password != "" { //nolint:staticcheck // backward compatibility with legacy MD5 credentials
			// Clear deprecated MD5Password if we are migrating to raw password
			creds.Franklin.MD5Password = "" //nolint:staticcheck // backward compatibility with legacy MD5 credentials
			changed = true
		}
	} else if creds.Franklin.MD5Password != "" { //nolint:staticcheck // backward compatibility with legacy MD5 credentials
		currentMD5 = creds.Franklin.MD5Password //nolint:staticcheck // backward compatibility with legacy MD5 credentials
	}

	// Determine if we need a fresh login. We need one when:
	// - There is no cached token in the supplied credentials (first time), OR
	// - The username/password in the incoming credentials differ from what we
	//   already have verified (detected by comparing against stored struct state
	//   only when we have previously authenticated with those credentials).
	needLogin := creds.Franklin.Token == ""
	if !needLogin && f.username != "" {
		// We've previously authenticated; check if credentials have changed.
		needLogin = f.username != creds.Franklin.Username || f.md5Password != currentMD5 || f.userType != creds.Franklin.UserType
	}

	loggedInFresh := false
	if needLogin {
		log.Ctx(ctx).DebugContext(ctx, "logging in to franklin")
		// Credentials changed or no cached token — must login fresh.
		token, resolvedUserType, err := f.login(ctx, creds.Franklin.Username, currentMD5, creds.Franklin.UserType)
		if err != nil {
			return creds, false, err
		}
		loggedInFresh = true
		f.username = creds.Franklin.Username
		f.md5Password = currentMD5
		f.userType = resolvedUserType
		f.tokenStr = token
		// Persist the new token so we can skip login next time.
		creds.Franklin.Token = token
		if creds.Franklin.UserType != resolvedUserType {
			creds.Franklin.UserType = resolvedUserType
		}

		// fill in the default gatewayID if it wasn't sent
		if creds.Franklin.GatewayID == "" {
			id, err := f.getDefaultGatewayID(ctx)
			if err != nil {
				return creds, false, err
			}
			log.Ctx(ctx).InfoContext(ctx, "automatically selected gateway", slog.String("gatewayID", id))
			creds.Franklin.GatewayID = id
		}
		changed = true
	} else {
		log.Ctx(ctx).DebugContext(ctx, "restored franklin credentials from cache")
		// Restore the token from credentials so we can skip login.
		f.username = creds.Franklin.Username
		f.md5Password = currentMD5
		f.userType = creds.Franklin.UserType
		f.tokenStr = creds.Franklin.Token
	}

	if creds.Franklin.GatewayID == "" {
		return creds, false, fmt.Errorf("missing gateway ID: %w", ErrCredentialsMissing)
	}

	if f.gatewayID != creds.Franklin.GatewayID {
		f.powerControlExpiry = time.Time{}
		f.backupChargeActive = false
	}
	f.gatewayID = creds.Franklin.GatewayID

	refreshExpiredToken := func(origErr error) error {
		log.Ctx(ctx).DebugContext(ctx, "franklin token expired", slog.Any("error", origErr))
		token, resolvedUserType, err := f.login(ctx, f.username, f.md5Password, f.userType)
		if err != nil {
			return err
		}
		f.tokenStr = token
		f.userType = resolvedUserType
		// Persist the new token so we can skip login next time.
		creds.Franklin.Token = token
		if creds.Franklin.UserType != resolvedUserType {
			creds.Franklin.UserType = resolvedUserType
		}
		changed = true
		loggedInFresh = true
		return nil
	}

	// Validate the credentials by fetching device info and composite runtime data.
	// This confirms the token, gateway ID, and status read permissions are working.
	// Both results are cached so the subsequent GetStatus call reuses them for free.
	if _, err := f.getDeviceInfoWithCache(ctx, true); err != nil {
		// check if we got an invalid token error and try to refresh the token
		if !loggedInFresh && isFranklinInvalidToken(err) {
			if loginErr := refreshExpiredToken(err); loginErr != nil {
				return creds, false, loginErr
			}
			_, err = f.getDeviceInfoWithCache(ctx, true)
		}
		if err != nil {
			log.Ctx(ctx).WarnContext(ctx, "franklin credential validation failed", slog.Any("error", err))
			return creds, false, fmt.Errorf("credential validation failed: %w", err)
		}
	}

	if _, err := f.getRuntimeDataWithCache(ctx, true); err != nil {
		if !loggedInFresh && isFranklinInvalidToken(err) {
			if loginErr := refreshExpiredToken(err); loginErr != nil {
				return creds, false, loginErr
			}
			_, err = f.getRuntimeDataWithCache(ctx, true)
		}
		if err != nil {
			log.Ctx(ctx).WarnContext(ctx, "franklin credential validation failed", slog.Any("error", err))
			return creds, false, fmt.Errorf("credential validation failed: %w", err)
		}
	}

	return creds, changed, nil
}

type loginResult struct {
	UserID  int    `json:"userId"`
	Token   string `json:"token"`
	Version string `json:"version"`
}

// FranklinAPIError represents an error returned by the FranklinWH API with a specific error code.
type FranklinAPIError struct {
	Code    int
	Message string
}

func (e *FranklinAPIError) Error() string {
	return fmt.Sprintf("franklin api error: %s", e.Message)
}

func isFranklinInvalidToken(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "invalid token")
}

func isFranklinAccountLockedMessage(msgLower string) bool {
	return strings.Contains(msgLower, "password is locked") ||
		strings.Contains(msgLower, "account is locked")
}

func (e *FranklinAPIError) Unwrap() []error {
	msgLower := strings.ToLower(e.Message)
	if strings.Contains(msgLower, "invalid token") {
		return []error{ErrUnauthorized}
	}
	if e.Code == 1001 || e.Code == http.StatusTooManyRequests || (e.Code >= 500 && e.Code < 600) {
		return nil
	}
	if isFranklinAccountLockedMessage(msgLower) {
		return []error{ErrAccountLocked, ErrUnauthorized}
	}
	if e.Code == http.StatusUnauthorized || e.Code == http.StatusForbidden ||
		strings.Contains(msgLower, "without permission") ||
		strings.Contains(msgLower, "incorrect password") ||
		strings.Contains(msgLower, "account or password error") {
		return []error{ErrUnauthorized}
	}
	return nil
}

func (f *Franklin) login(ctx context.Context, username, md5Password, userType string) (string, string, error) {
	if username == "" {
		return "", "", fmt.Errorf("missing username: %w", ErrCredentialsMissing)
	}
	if md5Password == "" {
		return "", "", fmt.Errorf("missing password: %w", ErrCredentialsMissing)
	}

	attemptLogin := func(ut string) (string, error) {
		data := url.Values{}
		data.Set("account", username)
		data.Set("password", md5Password)
		data.Set("type", "0")
		if ut != "" {
			data.Set("userType", ut)
		}

		req, err := f.newPostFormRequest(ctx, franklinLoginPath, data)
		if err != nil {
			return "", err
		}

		var res loginResult
		if err := f.doRequest(req, &res); err != nil {
			return "", err
		}
		return res.Token, nil
	}

	token, err := attemptLogin(userType)
	if err != nil {
		var apiErr *FranklinAPIError
		if userType == "" && errors.As(err, &apiErr) && apiErr.Code == 1001 {
			log.Ctx(ctx).InfoContext(ctx, "franklin multi-role account detected; retrying login as homeowner")
			fallbackToken, retryErr := attemptLogin("1")
			if retryErr == nil {
				log.Ctx(ctx).DebugContext(ctx, "franklin login success", slog.String("userType", "1"))
				return fallbackToken, "1", nil
			}
			err = retryErr
		}
		return "", "", fmt.Errorf("login failed: %w", err)
	}

	log.Ctx(ctx).DebugContext(ctx, "franklin login success", slog.String("userType", userType))
	return token, userType, nil
}

func (f *Franklin) newPostFormRequest(ctx context.Context, endpoint string, data url.Values) (*http.Request, error) {
	u, err := url.Parse(f.baseURL)
	if err != nil {
		return nil, err
	}
	u.Path, err = url.JoinPath(u.Path, endpoint)
	if err != nil {
		return nil, err
	}

	body := strings.NewReader(data.Encode())
	req, err := http.NewRequestWithContext(ctx, "POST", u.String(), body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return req, nil
}

func (f *Franklin) newGetRequest(ctx context.Context, endpoint string, params url.Values) (*http.Request, error) {
	u, err := url.Parse(f.baseURL)
	if err != nil {
		return nil, err
	}
	u.Path, err = url.JoinPath(u.Path, endpoint)
	if err != nil {
		return nil, err
	}

	u.RawQuery = params.Encode()
	return http.NewRequestWithContext(ctx, "GET", u.String(), nil)
}

func (f *Franklin) newPostQueryRequest(ctx context.Context, endpoint string, params url.Values) (*http.Request, error) {
	u, err := url.Parse(f.baseURL)
	if err != nil {
		return nil, err
	}
	u.Path, err = url.JoinPath(u.Path, endpoint)
	if err != nil {
		return nil, err
	}

	u.RawQuery = params.Encode()
	return http.NewRequestWithContext(ctx, "POST", u.String(), nil)
}

func (f *Franklin) newPostJSONRequest(ctx context.Context, endpoint string, data any) (*http.Request, error) {
	u, err := url.Parse(f.baseURL)
	if err != nil {
		return nil, err
	}
	u.Path, err = url.JoinPath(u.Path, endpoint)
	if err != nil {
		return nil, err
	}

	body, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

type franklinResponse struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Result  json.RawMessage `json:"result"`
	Success bool            `json:"success"`
}

func (f *Franklin) doRequest(req *http.Request, dest any) error {
	var isLogin bool
	if strings.HasSuffix(req.URL.Path, franklinLoginPath) {
		isLogin = true
	} else {
		req.Header.Set("logintoken", f.tokenStr)
	}

	// TODO: should we set softwareversion, optsystemversion, opttime, optdevicename, optsource, optdevice
	// we don't know what to set them as for now but at some point we should consider setting them
	// once we better understand how Franklin expects them
	req.Header.Set("lang", "EN_US")

	resp, err := f.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if resp.StatusCode != http.StatusOK {
		if len(body) > 256 {
			body = body[:256]
		}
		var statusErr error
		if len(body) == 0 {
			statusErr = fmt.Errorf("unexpected franklin status code %d", resp.StatusCode)
		} else {
			statusErr = fmt.Errorf("unexpected franklin status code %d: %s", resp.StatusCode, string(body))
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return fmt.Errorf("%w: %w", ErrUnauthorized, statusErr)
		}
		return statusErr
	}

	var fr franklinResponse
	if err := json.Unmarshal(body, &fr); err != nil {
		if len(body) > 256 {
			body = body[:256]
		}
		log.Ctx(req.Context()).WarnContext(req.Context(), "failed to decode franklin response", slog.Any("error", err), slog.String("body", string(body)))
		return fmt.Errorf("failed to decode franklin response: %w", err)
	}

	if !fr.Success && fr.Code != 200 {
		if dest == nil && strings.Contains(fr.Message, "Saved successfully") && strings.Contains(fr.Message, "synchronized later") {
			log.Ctx(req.Context()).WarnContext(req.Context(), "franklin api warning: Saved successfully. The data will be synchronized later", slog.String("url", req.URL.String()))
			return nil
		}
		if fr.Message == "" {
			if len(body) > 256 {
				body = body[:256]
			}
			log.Ctx(req.Context()).WarnContext(req.Context(), "franklin api unknown error", slog.String("body", string(body)))
			return fmt.Errorf("franklin unknown error")
		}
		return &FranklinAPIError{Code: fr.Code, Message: fr.Message}
	}

	// debug log the whole response which will aid in debugging but not if its a login response
	if !isLogin {
		log.Ctx(req.Context()).DebugContext(
			req.Context(),
			"franklin result",
			slog.String("url", req.URL.String()),
			slog.String("method", req.Method),
			slog.Any("response", fr.Result),
		)
	}

	if dest != nil {
		if err := json.Unmarshal(fr.Result, dest); err != nil {
			log.Ctx(req.Context()).WarnContext(req.Context(), "failed to decode franklin result", slog.Any("error", err))
			return fmt.Errorf("failed to decode franklin result: %w", err)
		}
	}
	return nil
}

func isFranklinRateLimit(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *FranklinAPIError
	if errors.As(err, &apiErr) && apiErr.Code == http.StatusTooManyRequests {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "429") || strings.Contains(msg, "too many requests")
}

func (f *Franklin) getRuntimeData(ctx context.Context) (franklinDeviceCompositeInfoResult, error) {
	var res franklinDeviceCompositeInfoResult
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		refreshFlag := "1"
		if attempt >= 2 {
			refreshFlag = "0"
		}

		params := url.Values{}
		params.Set("gatewayId", f.gatewayID)
		params.Set("refreshFlag", refreshFlag)

		req, err := f.newGetRequest(ctx, "hes-gateway/terminal/getDeviceCompositeInfo", params)
		if err != nil {
			return franklinDeviceCompositeInfoResult{}, err
		}

		res = franklinDeviceCompositeInfoResult{}
		lastErr = f.doRequest(req, &res)
		if lastErr != nil {
			if !isFranklinRateLimit(lastErr) || attempt == 3 {
				return franklinDeviceCompositeInfoResult{}, fmt.Errorf("getDeviceCompositeInfo failed: %w", lastErr)
			}
		}

		var dataTime time.Time
		var age time.Duration
		isStale := false

		// 0 seems to be returned if refreshFlag=0
		if lastErr == nil && res.Valid && res.RuntimeData.Timestamp > 0 {
			dataTime = time.Unix(res.RuntimeData.Timestamp, 0)
			age = time.Since(dataTime)
			if age > 5*time.Minute {
				isStale = true
				res.Valid = false
			}
		}

		if lastErr == nil && res.Valid {
			break
		}

		if attempt < 3 {
			delay := f.retryDelay1
			if attempt == 2 {
				delay = f.retryDelay2
			}
			if delay > 0 {
				delay = delay + rand.N(delay) //nolint:gosec // non-cryptographic retry jitter
			}
			attrs := []any{
				slog.Int("attempt", attempt),
				slog.String("refreshFlag", refreshFlag),
				slog.Duration("delay", delay),
			}
			if isStale {
				attrs = append(attrs,
					slog.Bool("stale", true),
					slog.Duration("age", age),
					slog.Time("timestamp", dataTime),
				)
			}
			if lastErr != nil {
				attrs = append(attrs, slog.Any("error", lastErr))
				log.Ctx(ctx).WarnContext(
					ctx,
					"getDeviceCompositeInfo rate limited, retrying with cached data",
					attrs...,
				)
			} else {
				log.Ctx(ctx).WarnContext(
					ctx,
					"getDeviceCompositeInfo returned invalid or stale status, retrying",
					attrs...,
				)
			}
			if err := f.sleep(ctx, delay); err != nil {
				return franklinDeviceCompositeInfoResult{}, err
			}
		}
	}

	if lastErr != nil {
		return franklinDeviceCompositeInfoResult{}, fmt.Errorf("getDeviceCompositeInfo failed: %w", lastErr)
	}

	if !res.Valid {
		return franklinDeviceCompositeInfoResult{}, fmt.Errorf("getDeviceCompositeInfo returned invalid status")
	}

	// solar inverters/combiners use power so it can be negative, just set it to 0
	// sometimes the PowerSolar field is stuck (particularly when report_type: 2),
	// we should decide if we want to rely on the solarPower field which is ~10x the p_sun field
	// but for now we're changing the refreshFlag to 1 and seeing if that helps
	if res.RuntimeData.PowerSolar < 0 {
		res.RuntimeData.PowerSolar = 0
	}

	log.Ctx(ctx).DebugContext(ctx, "franklin runtime data",
		slog.Float64("soc", res.RuntimeData.SOC),
		slog.Float64("solarKW", res.RuntimeData.PowerSolar),
		slog.Float64("gridKW", res.RuntimeData.PowerGrid),
		slog.Float64("loadKW", res.RuntimeData.PowerLoad),
		slog.Float64("batteryKW", res.RuntimeData.PowerBattery),
		slog.Any("bmsHeatState", res.RuntimeData.BMSHeatState),
		slog.Int("alarms", len(res.CurrentAlarmList)),
		slog.Int("mode", int(res.RuntimeData.TOUID)),
		slog.Int64("timestamp", res.RuntimeData.Timestamp),
	)

	return res, nil
}

func (f *Franklin) getRuntimeDataWithCache(ctx context.Context, refresh bool) (franklinDeviceCompositeInfoResult, error) {
	if !refresh && time.Now().Before(f.runtimeDataExpiry) {
		return f.runtimeDataCache, nil
	}
	rd, err := f.getRuntimeData(ctx)
	if err != nil {
		return franklinDeviceCompositeInfoResult{}, err
	}
	f.runtimeDataCache = rd
	// we are really only trying to keep this around for the update call which
	// calls SetMode and GetStatus
	f.runtimeDataExpiry = time.Now().Add(time.Minute)
	return rd, nil
}

func (f *Franklin) getDefaultGatewayID(ctx context.Context) (string, error) {
	req, err := f.newGetRequest(ctx, "hes-gateway/terminal/getHomeGatewayList", nil)
	if err != nil {
		return "", err
	}

	var list []franklinHomeGateway
	if err := f.doRequest(req, &list); err != nil {
		return "", err
	}

	if len(list) == 1 {
		return list[0].ID, nil
	}
	return "", fmt.Errorf("found %d gateways, expected 1", len(list))
}

func (f *Franklin) getDeviceInfo(ctx context.Context) (franklinDeviceInfoV2Result, error) {
	params := url.Values{}
	params.Set("gatewayId", f.gatewayID)
	params.Set("lang", "en_US")

	req, err := f.newGetRequest(ctx, "hes-gateway/terminal/getDeviceInfoV2", params)
	if err != nil {
		return franklinDeviceInfoV2Result{}, err
	}

	var res franklinDeviceInfoV2Result
	if err := f.doRequest(req, &res); err != nil {
		return franklinDeviceInfoV2Result{}, err
	}

	loc, err := common.LoadLocation(res.TimeZone)
	if err != nil {
		log.Ctx(ctx).WarnContext(ctx, "failed to load location, defaulting to UTC", slog.String("tz", res.TimeZone), slog.Any("error", err))
		loc = time.UTC
	}
	res.location = loc

	return res, nil
}

// getDeviceInfoWithCache returns cached device info if still fresh, otherwise
// fetches it from the API and updates the cache. Must be called with f.mu held.
func (f *Franklin) getDeviceInfoWithCache(ctx context.Context, refresh bool) (franklinDeviceInfoV2Result, error) {
	if !refresh && time.Now().Before(f.deviceInfoExpiry) {
		return f.deviceInfoCache, nil
	}
	di, err := f.getDeviceInfo(ctx)
	if err != nil {
		return franklinDeviceInfoV2Result{}, err
	}
	f.deviceInfoCache = di
	f.deviceInfoExpiry = time.Now().Add(time.Minute)
	return di, nil
}

func (f *Franklin) getPowerCapacityConfig(ctx context.Context) ([]franklinPowerCapConfigResult, error) {
	req, err := f.newGetRequest(ctx, "hes-gateway/common/getPowerCapConfigList", nil)
	if err != nil {
		return nil, err
	}

	var res []franklinPowerCapConfigResult
	if err := f.doRequest(req, &res); err != nil {
		return nil, err
	}

	return res, nil
}

func (f *Franklin) getPowerCapacityConfigWithCache(ctx context.Context) ([]franklinPowerCapConfigResult, error) {
	if time.Now().Before(f.powerCapConfigExpiry) {
		return f.powerCapConfigCache, nil
	}
	pc, err := f.getPowerCapacityConfig(ctx)
	if err != nil {
		return nil, err
	}
	f.powerCapConfigCache = pc
	f.powerCapConfigExpiry = time.Now().Add(24 * time.Hour)
	return pc, nil
}

// GetStatus returns the status of the franklin system
func (f *Franklin) GetStatus(ctx context.Context) (types.SystemStatus, error) {
	log.Ctx(ctx).DebugContext(ctx, "getting franklin system status")
	f.mu.Lock()
	defer f.mu.Unlock()

	rd, err := f.getRuntimeDataWithCache(ctx, false)
	if err != nil {
		return types.SystemStatus{}, err
	}

	di, err := f.getDeviceInfoWithCache(ctx, false)
	if err != nil {
		return types.SystemStatus{}, err
	}

	modes, err := f.getAvailableModes(ctx, rd)
	if err != nil {
		return types.SystemStatus{}, err
	}

	pcaps, err := f.getPowerCapacityConfigWithCache(ctx)
	if err != nil {
		return types.SystemStatus{}, err
	}

	var alarms []types.SystemAlarm
	for _, alarm := range rd.CurrentAlarmList {
		t, err := time.ParseInLocation("2006-01-02 15:04:05", alarm.Time, di.location)
		if err != nil {
			log.Ctx(ctx).WarnContext(ctx, "failed to parse alarmtime", slog.String("time", alarm.Time), slog.Any("error", err))
		}
		log.Ctx(ctx).DebugContext(
			ctx,
			"franklin alarm in status",
			slog.String("name", alarm.Name),
			slog.String("description", alarm.Explanation),
			slog.Time("time", t),
			slog.String("code", alarm.AlarmCode),
			slog.String("commonCode", alarm.CommonAlarmCode),
			slog.Int("level", alarm.Level),
		)
		if alarm.Name == "SIM card not inserted" || alarm.Name == "4G module not connected" {
			continue
		}
		if alarm.Name == "No PV Current Detected" {
			log.Ctx(ctx).InfoContext(ctx, "ignoring alarm: No PV Current Detected", slog.String("alarmName", alarm.Name), slog.String("alarmCode", alarm.AlarmCode))
			continue
		}
		if strings.Contains(alarm.Name, "BMS Charge Under Temperature") || strings.Contains(alarm.Name, "BMS Discharge Under Temperature") {
			log.Ctx(ctx).InfoContext(ctx, "ignoring bms under temperature alarm", slog.String("alarmName", alarm.Name), slog.String("alarmCode", alarm.AlarmCode), slog.Int("level", alarm.Level))
			continue
		}
		if alarm.Level == 1 && rd.RuntimeData.RunStatus != franklinRunStatusFault {
			log.Ctx(ctx).InfoContext(ctx, "ignoring level 1 alarm while system is not in fault status", slog.String("alarmName", alarm.Name), slog.String("alarmCode", alarm.AlarmCode), slog.Int("runStatus", int(rd.RuntimeData.RunStatus)))
			continue
		}

		alarms = append(alarms, types.SystemAlarm{
			Name:        alarm.Name,
			Description: alarm.Explanation,
			Timestamp:   t,
			Code:        alarm.AlarmCode,
		})
	}

	stormHedge := rd.RuntimeData.TOUID == franklinOverlayModeStormHedge
	vppActive := rd.RuntimeData.TOUID == franklinOverlayModeVPP

	var storms []types.Storm
	if stormHedge {
		sres, err := f.getStormList(ctx)
		if err != nil {
			return types.SystemStatus{}, err
		}
		for _, storm := range sres {
			t, err := time.ParseInLocation("2006-01-02 15:04:05", storm.Onset, di.location)
			if err != nil {
				log.Ctx(ctx).WarnContext(ctx, "failed to parse storm onset time", slog.String("time", storm.Onset), slog.Any("error", err))
			}
			log.Ctx(ctx).DebugContext(
				ctx,
				"franklin reporting storm",
				slog.String("severity", storm.Severity),
				slog.Time("onset", t),
				slog.Int("durationMins", storm.DurationMins),
			)
			storms = append(storms, types.Storm{
				Description: storm.Severity,
				TSStart:     t,
				TSEnd:       t.Add(time.Duration(storm.DurationMins) * time.Minute),
			})
		}
		log.Ctx(ctx).DebugContext(
			ctx,
			"franklin in storm hedge mode",
			slog.Int("count", len(storms)),
		)
	}

	maxBatteryChargeKW := 0.0
	maxBatteryDischargeKW := 0.0

	if len(di.BatteryPEHWVersions) > 0 {
		for _, hwVer := range di.BatteryPEHWVersions {
			found := false
			for _, pc := range pcaps {
				if pc.PEHWVersion == hwVer {
					maxBatteryChargeKW += float64(pc.ChargePower) / 1000.0
					maxBatteryDischargeKW += float64(pc.DischargePower) / 1000.0
					found = true
					break
				}
			}
			if !found {
				log.Ctx(ctx).WarnContext(ctx, "could not find power capacity config for battery hardware version", slog.Int("hwVer", hwVer))
				// assume aPower 2 for each battery
				maxBatteryChargeKW += 8.0
				maxBatteryDischargeKW += 10.0
			}
		}
	} else if len(rd.RuntimeData.EachSOC) > 0 {
		// assume aPower 2 for each battery
		log.Ctx(ctx).WarnContext(ctx, "no battery hardware versions reported, assuming aPower 2 for each battery", slog.Int("count", len(rd.RuntimeData.EachSOC)))
		maxBatteryChargeKW = 8.0 * float64(len(rd.RuntimeData.EachSOC))
		maxBatteryDischargeKW = 10.0 * float64(len(rd.RuntimeData.EachSOC))
	}

	var vppEvents []types.VPPEvent
	if modes.VPPApplicable {
		// TODO: instead could we look at todayVppVo? but we don't know what the
		// structure is in the wild so we'll have to just use queryProgramDetails for now
		pd, err := f.queryProgramDetails(ctx)
		if err != nil {
			log.Ctx(ctx).WarnContext(ctx, "failed to query program details", slog.Any("error", err))
		} else if pd.LatestEventStartTime != "" && pd.LatestEventEndTime != "" {
			// check to see if the latest event is in the future and if it is then
			// we need to know about it for forecasting
			startTime, err1 := time.ParseInLocation("2006-01-02 15:04:05", pd.LatestEventStartTime, di.location)
			endTime, err2 := time.ParseInLocation("2006-01-02 15:04:05", pd.LatestEventEndTime, di.location)
			if err1 != nil || err2 != nil {
				log.Ctx(ctx).WarnContext(ctx, "failed to parse VPP event times",
					slog.String("startTime", pd.LatestEventStartTime),
					slog.String("endTime", pd.LatestEventEndTime),
					slog.Any("err1", err1),
					slog.Any("err2", err2),
				)
			} else if endTime.After(time.Now()) {
				ehEvents, ehErr := f.queryEHEvents(ctx)
				if ehErr != nil {
					log.Ctx(ctx).WarnContext(ctx, "failed to query EH events", slog.Any("error", ehErr))
				}

				seenEvents := map[string]bool{}
				// 1. Process all upcoming and ongoing events from queryEHEvents
				for _, ev := range ehEvents {
					if ev.EventID == "" {
						continue
					}
					st, err1 := time.ParseInLocation("2006-01-02 15:04:05", ev.StartTime, di.location)
					et, err2 := time.ParseInLocation("2006-01-02 15:04:05", ev.EndTime, di.location)
					if err1 != nil || err2 != nil {
						log.Ctx(ctx).WarnContext(ctx, "failed to parse VPP event times from EH events",
							slog.String("startTime", ev.StartTime),
							slog.String("endTime", ev.EndTime),
							slog.Any("err1", err1),
							slog.Any("err2", err2),
						)
						continue
					}
					// Keep future and ongoing events
					if et.After(time.Now()) {
						vppEvents = append(vppEvents, types.VPPEvent{
							Description: pd.ProgramName,
							TSStart:     st,
							TSEnd:       et,
							VPPSoc:      ev.VPPSoc,
							OptOut:      ev.EventStatus == 3 || ev.EventStatus == 4,
						})
						seenEvents[ev.EventID] = true
					}
				}

				// 2. Process pd.LatestEvent if not already added
				if pd.LatestEventID != "" && !seenEvents[pd.LatestEventID] {
					optOut := pd.LatestEventStatus == 3 || pd.LatestEventStatus == 4
					vppEvents = append(vppEvents, types.VPPEvent{
						Description: pd.ProgramName,
						TSStart:     startTime,
						TSEnd:       endTime,
						VPPSoc:      pd.VPPSoc,
						OptOut:      optOut,
					})
				}

				// 3. Sort the events by TSStart
				sort.Slice(vppEvents, func(i, j int) bool {
					return vppEvents[i].TSStart.Before(vppEvents[j].TSStart)
				})
			}
		}
	}

	var batteryHeating bool
	for _, heatState := range rd.RuntimeData.BMSHeatState {
		if heatState > 0 {
			batteryHeating = true
			break
		}
	}

	var maxGridImportKW, maxGridExportKW float64
	var pc franklinGetPowerControlSettingResult
	if pcRes, err := f.getPowerControlWithCache(ctx, false); err != nil {
		log.Ctx(ctx).WarnContext(ctx, "failed to get franklin power control", slog.Any("error", err))
	} else {
		pc = pcRes
		if pc.GridFeedMax > 0 {
			maxGridExportKW = pc.GridFeedMax
		} else if pc.GlobalGridDischargeMax > 0 {
			maxGridExportKW = pc.GlobalGridDischargeMax
		}
		if pc.GridMax > 0 {
			maxGridImportKW = pc.GridMax
		} else if pc.GlobalGridChargeMax > 0 {
			maxGridImportKW = pc.GlobalGridChargeMax
		}
		if pc.PeakDemandGridMax != nil && *pc.PeakDemandGridMax > 0 {
			if maxGridImportKW == 0 || *pc.PeakDemandGridMax < maxGridImportKW {
				maxGridImportKW = *pc.PeakDemandGridMax
			}
		}
	}

	isBackup := f.resolveFranklinIsBackup(ctx, modes, pc, true)
	gridChargingDisabled := isFranklinGridChargingBlocked(pc) && (!ffFranklinBackupToCharge.Enabled(ctx) || modes.backup == (franklinMode{}))

	status := types.SystemStatus{
		Timestamp:             time.Now().In(di.location),
		TimeLocation:          di.location.String(),
		BatterySOC:            rd.RuntimeData.SOC,
		BatteryKW:             rd.RuntimeData.PowerBattery,
		BatteryHeating:        batteryHeating,
		SolarKW:               rd.RuntimeData.PowerSolar,
		GridKW:                rd.RuntimeData.PowerGrid,
		HomeKW:                rd.RuntimeData.PowerLoad,
		BatteryCapacityKWH:    di.TotalBatteryCapacityKWH,
		EmergencyMode:         stormHedge || isBackup,
		GridUnavailable:       rd.RuntimeData.OffGridFlag != franklinOffGridFlagOnGrid,
		GridChargingDisabled:  gridChargingDisabled,
		ElevatedMinBatterySOC: modes.currentMode.ReserveSOC > 0 && modes.currentMode.ReserveSOC > f.settings.MinBatterySOC,
		BatteryAboveMinSOC:    rd.RuntimeData.SOC >= modes.currentMode.ReserveSOC,
		MaxBatteryChargeKW:    maxBatteryChargeKW,
		MaxBatteryDischargeKW: maxBatteryDischargeKW,
		MaxGridImportKW:       maxGridImportKW,
		MaxGridExportKW:       maxGridExportKW,
		Alarms:                alarms,
		Storms:                storms,
		VPPActive:             vppActive,
		VPPSOC:                modes.VPPSOC,
		VPPEvents:             vppEvents,
		ManagedTOUMode:        (modes.currentMode.WorkMode == franklinWorkModeTimeOfUse || rd.CurrentWorkMode == franklinWorkModeTimeOfUse) && (modes.currentMode.Name == "Direct Solar Export" || strings.Contains(modes.currentMode.Name, "RateRudder")),
	}

	log.Ctx(ctx).DebugContext(ctx, "franklin system status", slog.Any("status", status))
	return status, nil
}

func (f *Franklin) queryProgramDetails(ctx context.Context) (franklinProgramDetailsResult, error) {
	params := url.Values{}
	params.Set("gatewayId", f.gatewayID)

	req, err := f.newGetRequest(ctx, "hes-gateway/terminal/queryProgramDetails", params)
	if err != nil {
		return franklinProgramDetailsResult{}, err
	}

	var res franklinProgramDetailsResult
	if err := f.doRequest(req, &res); err != nil {
		return franklinProgramDetailsResult{}, err
	}

	return res, nil
}

func (f *Franklin) queryEHEvents(ctx context.Context) ([]franklinEHEvent, error) {
	params := url.Values{}
	params.Set("gatewayId", f.gatewayID)
	params.Set("pageNum", "1")
	params.Set("pageSize", "10")

	req, err := f.newGetRequest(ctx, "hes-gateway/terminal/queryEHEvents", params)
	if err != nil {
		return nil, err
	}

	var res []franklinEHEvent
	if err := f.doRequest(req, &res); err != nil {
		return nil, err
	}

	return res, nil
}

func (f *Franklin) getPowerControl(ctx context.Context) (franklinGetPowerControlSettingResult, error) {
	params := url.Values{}
	params.Set("gatewayId", f.gatewayID)

	req, err := f.newGetRequest(ctx, "hes-gateway/terminal/tou/getPowerControlSetting", params)
	if err != nil {
		return franklinGetPowerControlSettingResult{}, err
	}

	var res franklinGetPowerControlSettingResult
	if err := f.doRequest(req, &res); err != nil {
		return franklinGetPowerControlSettingResult{}, err
	}

	log.Ctx(ctx).DebugContext(
		ctx,
		"franklin power control",
		slog.Int("gridMaxFlag", int(res.GridMaxFlag)),
		slog.Int("gridFeedMaxFlag", int(res.GridFeedMaxFlag)),
		slog.Float64("gridMax", res.GridMax),
		slog.Float64("gridFeedMax", res.GridFeedMax),
	)

	return res, nil
}

// getPowerControlWithCache returns cached power control settings if still fresh,
// otherwise fetches them from the API and updates the cache. Must be called with f.mu held.
func (f *Franklin) getPowerControlWithCache(ctx context.Context, refresh bool) (franklinGetPowerControlSettingResult, error) {
	if !refresh && time.Now().Before(f.powerControlExpiry) {
		return f.powerControlCache, nil
	}
	pc, err := f.getPowerControl(ctx)
	if err != nil {
		return franklinGetPowerControlSettingResult{}, err
	}
	f.powerControlCache = pc
	f.powerControlExpiry = time.Now().Add(time.Hour)
	return pc, nil
}

// GridSettings returns the grid-related capabilities and restrictions configured for the FranklinWH gateway.
func (f *Franklin) GridSettings(ctx context.Context) (types.GridSettings, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	pc, err := f.getPowerControlWithCache(ctx, false)
	if err != nil {
		return types.GridSettings{}, err
	}

	return types.GridSettings{
		GridChargeBatteries: pc.GridMaxFlag == franklinGridMaxFlagChargeFromGrid,
		GridExportSolar:     pc.GridFeedMaxFlag == franklinGridFeedMaxFlagSolarOnly || pc.GridFeedMaxFlag == franklinGridFeedMaxFlagBatteryAndSolar,
		GridExportBatteries: pc.GridFeedMaxFlag == franklinGridFeedMaxFlagBatteryAndSolar,
	}, nil
}

type availableModes struct {
	list                []franklinMode
	touMode             franklinMode
	selfConsumption     franklinMode
	backup              franklinMode
	smartEnergyDispatch franklinMode
	currentMode         franklinMode
	stormHedgeEnabled   int
	VPPSOC              float64
	VPPApplicable       bool
}

func (f *Franklin) getAvailableModes(ctx context.Context, rd franklinDeviceCompositeInfoResult) (availableModes, error) {
	params := url.Values{}
	params.Set("showType", "1")
	params.Set("gatewayId", f.gatewayID)

	req, err := f.newPostQueryRequest(ctx, "hes-gateway/terminal/tou/getGatewayTouListV2", params)
	if err != nil {
		return availableModes{}, err
	}

	var res franklinGatewayTouListV2Result
	if err := f.doRequest(req, &res); err != nil {
		return availableModes{}, err
	}

	var tou franklinMode
	var sc franklinMode
	var backup franklinMode
	var smartDispatch franklinMode
	var current franklinMode
	var first franklinMode
	foundIDs := make([]string, len(res.List))
	modes := make([]franklinMode, len(res.List))
	for i, item := range res.List {
		m := franklinMode{
			ID:                item.ID,
			Name:              item.Name,
			WorkMode:          item.WorkMode,
			OldIndex:          item.OldIndex,
			ElectricityType:   item.ElectricityType,
			ReserveSOC:        item.ReserveSOC,
			CanEditReserveSOC: item.CanEditReserveSOC,
		}
		switch item.WorkMode {
		case franklinWorkModeTimeOfUse:
			modes[i] = m
			tou = modes[i]
		case franklinWorkModeSelfConsumption:
			modes[i] = m
			sc = modes[i]
		case franklinWorkModeEmergencyBackup:
			modes[i] = m
			backup = modes[i]
		case franklinWorkModeSmartEnergyDispatch:
			modes[i] = m
			smartDispatch = modes[i]
		default:
			log.Ctx(ctx).WarnContext(
				ctx,
				"unknown work mode",
				slog.Int("id", item.ID),
				slog.String("name", item.Name),
				slog.Int("workMode", int(item.WorkMode)),
				slog.Int("oldIndex", item.OldIndex),
			)
		}
		if item.ID == res.CurrentID {
			current = m
		}
		if i == 0 {
			first = m
		}
		foundIDs[i] = fmt.Sprintf("%d", item.ID)
	}

	if current.ID == 0 && rd.RuntimeData.TOUID != 0 {
		for _, m := range modes {
			if m.ID == int(rd.RuntimeData.TOUID) {
				current = m
				break
			}
		}
	}
	if current.ID == 0 && rd.CurrentWorkMode != 0 {
		for _, m := range modes {
			if m.WorkMode == rd.CurrentWorkMode {
				current = m
				break
			}
		}
	}
	if current.ID != 0 && current.ID != res.CurrentID {
		log.Ctx(ctx).DebugContext(
			ctx,
			"franklin current tou id resolved from runtime data",
			slog.Int("currentTouID", res.CurrentID),
			slog.Int("runtimeTouID", int(rd.RuntimeData.TOUID)),
			slog.Int("currentWorkMode", int(rd.CurrentWorkMode)),
			slog.Int("resolvedTouID", current.ID),
		)
	}

	if current.ID == 0 {
		current = first
		log.Ctx(ctx).WarnContext(
			ctx,
			"franklin current tou id not found",
			slog.Int("currentTouID", res.CurrentID),
			slog.Int("runtimeTouID", int(rd.RuntimeData.TOUID)),
			slog.Int("currentWorkMode", int(rd.CurrentWorkMode)),
			slog.String("foundIDs", strings.Join(foundIDs, ",")),
		)
	}

	return availableModes{
		list:                modes,
		touMode:             tou,
		selfConsumption:     sc,
		backup:              backup,
		smartEnergyDispatch: smartDispatch,
		stormHedgeEnabled:   res.StormHedgeEnabled,
		currentMode:         current,
		VPPSOC:              res.VPPSOC.VPPSoc,
		VPPApplicable:       res.VPPSOC.VPPApplicable,
	}, nil
}

func (f *Franklin) getTOUTemplate(ctx context.Context) (franklinTOUTemplateResponse, error) {
	params := url.Values{}
	params.Set("gatewayId", f.gatewayID)

	req, err := f.newGetRequest(ctx, "hes-gateway/terminal/tou/getTouDispatchDetail", params)
	if err != nil {
		return franklinTOUTemplateResponse{}, err
	}

	var res franklinTOUTemplateResponse
	if err := f.doRequest(req, &res); err != nil {
		return franklinTOUTemplateResponse{}, err
	}

	return res, nil
}

func (f *Franklin) saveFranklinTOUSchedule(ctx context.Context, sched *types.TOUSchedule, tplRes franklinTOUTemplateResponse) error {
	if sched == nil || len(sched.Periods) == 0 {
		return errors.New("empty schedule")
	}

	countryID := tplRes.Template.CountryID
	if countryID == 0 {
		countryID = 2 // default to United States
	}
	provinceID := tplRes.Template.ProvinceID
	if provinceID == 0 {
		provinceID = 39 // default to California
	}

	dayTypeVo := buildFranklinDayTypeVo(sched)

	payload := map[string]any{
		"template": map[string]any{
			"gatewayId":          f.gatewayID,
			"electricCompany":    "RateRudder",
			"eletricCompanyId":   -1,
			"name":               "RateRudder Dynamic Schedule",
			"electricityType":    1,
			"workMode":           int(franklinWorkModeTimeOfUse),
			"countryId":          countryID,
			"provinceId":         provinceID,
			"eleCompanyFullName": "RateRudder Dynamic Schedule",
			"tariffName":         "RateRudder Dynamic Schedule",
		},
		"strategyList": []map[string]any{
			{
				"seasonName": "All Year",
				"month":      "1,2,3,4,5,6,7,8,9,10,11,12",
				"dayTypeVoList": []franklinDayTypeVo{
					dayTypeVo,
				},
			},
		},
		"coverContentFlag": false,
	}

	if f.settings.DryRun {
		log.Ctx(ctx).InfoContext(ctx, "dry run: would've updated franklin saveTouDispatch",
			slog.Int("countryID", countryID),
			slog.Int("provinceID", provinceID),
			slog.Any("schedule", sched),
		)
		return nil
	}

	log.Ctx(ctx).DebugContext(ctx, "saving franklin tou dispatch",
		slog.Int("countryID", countryID),
		slog.Int("provinceID", provinceID),
		slog.Any("schedule", dayTypeVo.DetailVoList),
	)

	req, err := f.newPostJSONRequest(ctx, "hes-gateway/terminal/tou/saveTouDispatch", payload)
	if err != nil {
		return err
	}
	if err := f.doRequest(req, nil); err != nil {
		if !errors.Is(err, ErrUnauthorized) {
			log.Ctx(ctx).WarnContext(ctx, "failed to save tou dispatch", slog.Any("error", err))
		}
		return err
	}
	return nil
}

func buildFranklinDayTypeVo(sched *types.TOUSchedule) franklinDayTypeVo {
	tiers, tierPeriods := classifyTOUScheduleTiers(sched.Periods)
	details := buildFranklinTouDetailsFromSchedule(sched, tiers)

	dt := franklinDayTypeVo{
		DayName:      "everyDay",
		DayType:      3,
		DetailVoList: details,
	}

	for tier, periods := range tierPeriods {
		if len(periods) == 0 {
			continue
		}
		bRate, sRate := calculateDurationWeightedRates(periods)
		switch tier {
		case touTierOnPeak:
			if bRate > 0 {
				dt.EleticRatePeak = bRate
			}
			if sRate > 0 {
				dt.EleticSellPeak = sRate
			}
		case touTierPartialPeak:
			if bRate > 0 {
				dt.EleticRateShoulder = bRate
			}
			if sRate > 0 {
				dt.EleticSellShoulder = sRate
			}
		case touTierOffPeak:
			if bRate > 0 {
				dt.EleticRateValley = bRate
			}
			if sRate > 0 {
				dt.EleticSellValley = sRate
			}
		case touTierSuperOffPeak:
			if bRate > 0 {
				dt.EleticRateSuperOffPeak = bRate
			}
			if sRate > 0 {
				dt.EleticSellSuperOffPeak = sRate
			}
		}
	}

	// Fallback: If only peak or only off-peak was present, ensure at least Peak and Valley are populated
	// so the Franklin app does not treat the tariff structure as incomplete.
	if dt.EleticRateValley == 0 && dt.EleticRatePeak > 0 {
		dt.EleticRateValley = dt.EleticRatePeak
		if dt.EleticSellPeak > 0 {
			dt.EleticSellValley = dt.EleticSellPeak
		}
	}
	if dt.EleticRatePeak == 0 && dt.EleticRateValley > 0 {
		dt.EleticRatePeak = dt.EleticRateValley
		if dt.EleticSellValley > 0 {
			dt.EleticSellPeak = dt.EleticSellValley
		}
	}

	return dt
}

func buildFranklinTouDetailsFromSchedule(sched *types.TOUSchedule, tiers []touTier) []franklinDetailVoItem {
	var details []franklinDetailVoItem
	for i, p := range sched.Periods {
		var dispatchID franklinDispatchID
		waveType := 0
		name := "Off-peak"

		var tier touTier
		if i < len(tiers) {
			tier = tiers[i]
		} else if p.Peak {
			tier = touTierOnPeak
		} else {
			tier = touTierOffPeak
		}

		switch tier {
		case touTierOnPeak:
			waveType = 2
			name = "On-peak"
		case touTierPartialPeak:
			waveType = 1
			name = "Shoulder"
		case touTierOffPeak:
			waveType = 0
			name = "Off-peak"
		case touTierSuperOffPeak:
			waveType = 4
			name = "Super Off-peak"
		}

		switch {
		case p.BatteryMode == types.BatteryModeExport:
			dispatchID = franklinDispatchAPowerToHomeAndGrid
		case p.SolarMode == types.SolarModeExport && p.BatteryMode == types.BatteryModeStandby:
			dispatchID = franklinDispatchAPowerOnStandby
		case p.SolarMode == types.SolarModeExport:
			dispatchID = franklinDispatchAPowerToHome
		default:
			dispatchID = franklinDispatchSelfConsumption
		}

		startStr := p.StartTimeStr()
		endStr := p.EndTimeStr()
		if len(details) > 0 {
			prev := &details[len(details)-1]
			if prev.WaveType == waveType && prev.DispatchID == int(dispatchID) && prev.EndHourTime == startStr {
				prev.EndHourTime = endStr
				continue
			}
		}

		details = append(details, franklinDetailVoItem{
			StartHourTime: startStr,
			EndHourTime:   endStr,
			WaveType:      waveType,
			Name:          name,
			DispatchID:    int(dispatchID),
		})
	}
	return details
}

func franklinWaveTypeRates(dt franklinDayTypeVo, waveType int) (float64, float64) {
	switch waveType {
	case 0:
		return dt.EleticRateValley, dt.EleticSellValley
	case 1:
		return dt.EleticRateShoulder, dt.EleticSellShoulder
	case 2:
		return dt.EleticRatePeak, dt.EleticSellPeak
	case 3:
		return dt.EleticRateSharp, dt.EleticSellSharp
	case 4:
		return dt.EleticRateSuperOffPeak, dt.EleticSellSuperOffPeak
	default:
		return 0, 0
	}
}

func parseFranklinTOUSchedule(strategies []franklinTOUStrategy) *types.TOUSchedule {
	if len(strategies) != 1 || len(strategies[0].DayTypeVoList) != 1 {
		return nil
	}
	dt := strategies[0].DayTypeVoList[0]
	if len(dt.DetailVoList) == 0 {
		return nil
	}

	periods := make([]types.TOUPeriod, len(dt.DetailVoList))
	for i, d := range dt.DetailVoList {
		startH, startM, ok1 := parseFranklinHourMinute(d.StartHourTime)
		endH, endM, ok2 := parseFranklinHourMinute(d.EndHourTime)
		if !ok1 || !ok2 {
			return nil
		}

		var bMode types.BatteryMode
		sMode := types.SolarModeAny
		switch franklinDispatchID(d.DispatchID) {
		case franklinDispatchAPowerToHomeAndGrid:
			bMode = types.BatteryModeExport
			sMode = types.SolarModeExport
		case franklinDispatchAPowerToHome:
			sMode = types.SolarModeExport
			bMode = types.BatteryModeLoad
		case franklinDispatchAPowerOnStandby:
			bMode = types.BatteryModeStandby
			sMode = types.SolarModeExport
		case franklinDispatchAPowerChargesFromGrid:
			bMode = types.BatteryModeChargeAny
		default:
			bMode = types.BatteryModeLoad
			sMode = types.SolarModeAny
		}

		imp, exp := franklinWaveTypeRates(dt, d.WaveType)

		periods[i] = types.TOUPeriod{
			StartHour:     startH,
			StartMinute:   startM,
			EndHour:       endH,
			EndMinute:     endM,
			ImportDollars: imp,
			ExportDollars: exp,
			BatteryMode:   bMode,
			SolarMode:     sMode,
			Peak:          d.WaveType == 2,
		}
	}
	return &types.TOUSchedule{Periods: periods}
}

func (f *Franklin) now() time.Time {
	now := time.Now()
	if f.deviceInfoCache.location != nil {
		return now.In(f.deviceInfoCache.location)
	}
	return now
}

func (f *Franklin) sleep(ctx context.Context, d time.Duration) error {
	if f.sleepFunc != nil {
		return f.sleepFunc(ctx, d)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func isFranklinScheduleMatch(strategies []franklinTOUStrategy, sched *types.TOUSchedule, now time.Time) bool {
	if sched == nil || len(sched.Periods) == 0 {
		return false
	}
	existingSched := parseFranklinTOUSchedule(strategies)
	if existingSched == nil {
		return false
	}
	if !existingSched.IsSignificantlyDifferent(sched, now) {
		return true
	}
	targetDayType := buildFranklinDayTypeVo(sched)
	targetSched := parseFranklinTOUSchedule([]franklinTOUStrategy{
		{
			SeasonName:    "All Year",
			Month:         "1,2,3,4,5,6,7,8,9,10,11,12",
			DayTypeVoList: []franklinDayTypeVo{targetDayType},
		},
	})
	if targetSched == nil {
		return false
	}
	return !existingSched.IsSignificantlyDifferent(targetSched, now)
}

func parseFranklinHourMinute(s string) (int, int, bool) {
	if s == "24:00" {
		return 24, 0, true
	}
	parts := strings.Split(s, ":")
	if len(parts) != 2 {
		return 0, 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return h, m, true
}

type franklinModePlan struct {
	targetMode    franklinMode
	newReserveSOC float64
	needsExport   bool
	modeChanged   bool
	socChanged    bool
}

// SetModes sets the operating modes of the system.
func (f *Franklin) SetModes(ctx context.Context, bat types.BatteryMode, sol types.SolarMode, opts types.ModesOptions) (bool, error) {
	log.Ctx(ctx).DebugContext(ctx, "SetModes called", slog.Any("batteryMode", bat), slog.Any("solarMode", sol), slog.Any("opts", opts))
	f.mu.Lock()
	defer f.mu.Unlock()

	if bat == types.BatteryModeNoChange && sol == types.SolarModeNoChange {
		return false, nil
	}

	rd, err := f.getRuntimeDataWithCache(ctx, false)
	if err != nil {
		return false, err
	}

	modes, err := f.getAvailableModes(ctx, rd)
	if err != nil {
		return false, err
	}

	if handled := f.checkFranklinStormOrBackup(ctx, bat, rd, modes); handled {
		return false, nil
	}

	if modes.selfConsumption == (franklinMode{}) {
		log.Ctx(ctx).ErrorContext(ctx, "self consumption mode not available", slog.Any("modes", modes))
		return false, errors.New("self consumption mode not available")
	}

	pc, err := f.getPowerControlWithCache(ctx, false)
	if err != nil {
		return false, err
	}

	plan, err := f.computeFranklinModePlan(ctx, bat, sol, opts, rd, modes, pc)
	if err != nil {
		return false, err
	}

	scheduleChanged, err := f.syncFranklinTOUIfNeeded(ctx, opts, rd, &modes, &plan)
	if err != nil {
		return false, err
	}

	return f.applyFranklinModeUpdates(ctx, modes, plan, scheduleChanged)
}

type franklinPowerControlWarn int

const (
	franklinPowerControlWarnNone franklinPowerControlWarn = iota
	franklinPowerControlWarnBackupFallback
	franklinPowerControlWarnGridDisabled
)

func isFranklinGridChargingBlocked(pc franklinGetPowerControlSettingResult) bool {
	return pc.GridMaxFlag != 0 && pc.GridMaxFlag != franklinGridMaxFlagChargeFromGrid
}

func isFranklinBackupChargeAction(action *types.Action) bool {
	return action != nil &&
		!action.Fault &&
		!action.Failed &&
		!action.Paused &&
		!action.DryRun &&
		action.BatteryMode == types.BatteryModeChargeAny
}

func (f *Franklin) resolveFranklinIsBackup(
	ctx context.Context,
	modes availableModes,
	pc franklinGetPowerControlSettingResult,
	pcFetched bool,
) bool {
	if f.settings.DryRun {
		f.backupChargeActive = false
	}
	if modes.currentMode.WorkMode != franklinWorkModeEmergencyBackup {
		f.backupChargeActive = false
		return false
	}
	if !ffFranklinBackupToCharge.Enabled(ctx) || f.settings.DryRun {
		return true
	}
	if !f.backupChargeActive && isFranklinBackupChargeAction(lastActionFromContext(ctx)) {
		if !pcFetched {
			if fetchedPC, err := f.getPowerControlWithCache(ctx, false); err != nil {
				log.Ctx(ctx).WarnContext(ctx, "failed to get franklin power control", slog.Any("error", err))
			} else {
				pc = fetchedPC
			}
		}
		if isFranklinGridChargingBlocked(pc) {
			f.backupChargeActive = true
		}
	}
	return !f.backupChargeActive
}

func (f *Franklin) checkFranklinStormOrBackup(
	ctx context.Context,
	bat types.BatteryMode,
	rd franklinDeviceCompositeInfoResult,
	modes availableModes,
) bool {
	isStormHedge := rd.RuntimeData.TOUID == franklinOverlayModeStormHedge
	isBackup := f.resolveFranklinIsBackup(ctx, modes, franklinGetPowerControlSettingResult{}, false)
	if !isStormHedge && !isBackup {
		return false
	}
	if bat != types.BatteryModeNoChange {
		log.Ctx(ctx).DebugContext(ctx, "storm hedge or backup active, skipping mode change",
			slog.Any("batteryMode", bat),
			slog.Bool("isStormHedge", isStormHedge),
			slog.Bool("isBackup", isBackup),
		)
	}
	return true
}

func (f *Franklin) computeFranklinModePlan(
	ctx context.Context,
	bat types.BatteryMode,
	sol types.SolarMode,
	opts types.ModesOptions,
	rd franklinDeviceCompositeInfoResult,
	modes availableModes,
	pc franklinGetPowerControlSettingResult,
) (franklinModePlan, error) {
	needsExport := f.settings.ManageTOUSchedules && (sol == types.SolarModeExport || bat == types.BatteryModeExport)
	if needsExport && opts.Schedule == nil {
		log.Ctx(ctx).ErrorContext(ctx, "no schedule provided for tou export", slog.String("gatewayID", f.gatewayID))
		return franklinModePlan{}, errors.New("missing schedule to provision tou mode")
	}

	minSOC := f.settings.MinBatterySOC
	if opts.MinimumSOC != 0 {
		minSOC = float64(opts.MinimumSOC)
	}

	var targetMode franklinMode
	var newReserveSOC float64
	var pcWarn franklinPowerControlWarn

	if needsExport {
		targetMode = modes.touMode
		if bat == types.BatteryModeStandby {
			newReserveSOC = max(math.Floor(rd.RuntimeData.SOC), minSOC)
		} else {
			newReserveSOC = minSOC
		}
	} else {
		var err error
		targetMode, newReserveSOC, pcWarn, err = f.computeFranklinNonExportTarget(ctx, bat, opts, minSOC, rd.RuntimeData.SOC, modes, pc)
		if err != nil {
			return franklinModePlan{}, err
		}
	}

	if newReserveSOC < 5 {
		newReserveSOC = 5
	}
	if math.Abs(newReserveSOC-targetMode.ReserveSOC) <= 1.0 {
		newReserveSOC = targetMode.ReserveSOC
	}

	modeChanged := modes.currentMode.WorkMode != targetMode.WorkMode
	socChanged := (targetMode.WorkMode == franklinWorkModeSelfConsumption || targetMode.WorkMode == franklinWorkModeTimeOfUse) &&
		math.Round(newReserveSOC) != math.Round(targetMode.ReserveSOC)

	switch pcWarn {
	case franklinPowerControlWarnBackupFallback:
		if modeChanged {
			log.Ctx(ctx).WarnContext(ctx, "grid charging is disabled in power control, setting emergency backup mode to charge", slog.Any("opts", opts))
		}
	case franklinPowerControlWarnGridDisabled:
		if modeChanged || socChanged {
			log.Ctx(ctx).WarnContext(ctx, "grid charging is disabled in power control", slog.Any("opts", opts))
		}
	}

	return franklinModePlan{
		targetMode:    targetMode,
		newReserveSOC: newReserveSOC,
		needsExport:   needsExport,
		modeChanged:   modeChanged,
		socChanged:    socChanged,
	}, nil
}

func (f *Franklin) computeFranklinNonExportTarget(
	ctx context.Context,
	bat types.BatteryMode,
	opts types.ModesOptions,
	minSOC float64,
	currentSOC float64,
	modes availableModes,
	pc franklinGetPowerControlSettingResult,
) (franklinMode, float64, franklinPowerControlWarn, error) {
	sc := modes.selfConsumption
	switch bat {
	case types.BatteryModeChargeAny:
		gridChargeDisabled := f.settings.GridChargeBatteries && pc.GridMaxFlag != franklinGridMaxFlagChargeFromGrid
		var pcWarn franklinPowerControlWarn
		if gridChargeDisabled && ffFranklinBackupToCharge.Enabled(ctx) {
			if opts.ChargeToSOC <= 0 || currentSOC < float64(opts.ChargeToSOC) {
				if modes.backup == (franklinMode{}) {
					log.Ctx(ctx).ErrorContext(ctx, "backup mode not available", slog.Any("modes", modes))
					return franklinMode{}, 0, franklinPowerControlWarnNone, errors.New("backup mode not available")
				}
				return modes.backup, sc.ReserveSOC, franklinPowerControlWarnBackupFallback, nil
			}
		} else if gridChargeDisabled {
			pcWarn = franklinPowerControlWarnGridDisabled
		}
		// note: since we're not setting emergency backup mode solar will still be
		// used to power the home first then spill over into the battery
		if !sc.CanEditReserveSOC {
			log.Ctx(ctx).WarnContext(ctx, "cannot edit reserve SOC")
			return franklinMode{}, 0, franklinPowerControlWarnNone, errors.New("cannot edit reserve SOC")
		}
		targetSOC := 100
		if opts.ChargeToSOC != 0 {
			targetSOC = opts.ChargeToSOC
		}
		return sc, float64(targetSOC), pcWarn, nil
	case types.BatteryModeLoad, types.BatteryModeExport:
		// we set the SOC to the minimum battery SOC to ensure we start discharging
		// if we're somehow less than this soc, we'll charge from the solar, unless
		// solar is unavailable then it'll charge from the grid
		// it seems like this accepts an int value
		return sc, minSOC, franklinPowerControlWarnNone, nil
	case types.BatteryModeStandby:
		// we floor the SOC to ensure we don't set it to a value that would cause the
		// battery to charge
		if !sc.CanEditReserveSOC {
			log.Ctx(ctx).WarnContext(ctx, "cannot edit reserve SOC")
			return franklinMode{}, 0, franklinPowerControlWarnNone, errors.New("cannot edit reserve SOC")
		}
		// make sure we don't set it to less than the minimum battery SOC
		return sc, max(math.Floor(currentSOC), minSOC), franklinPowerControlWarnNone, nil
	case types.BatteryModeNoChange:
		return modes.currentMode, sc.ReserveSOC, franklinPowerControlWarnNone, nil
	default:
		return franklinMode{}, 0, franklinPowerControlWarnNone, fmt.Errorf("unknown battery mode: %v", bat)
	}
}

func (f *Franklin) syncFranklinTOUIfNeeded(
	ctx context.Context,
	opts types.ModesOptions,
	rd franklinDeviceCompositeInfoResult,
	modes *availableModes,
	plan *franklinModePlan,
) (bool, error) {
	// When not exporting, skip TOU schedule updates if we are actively changing the
	// operating mode or reserve SOC (e.g. starting/stopping a charge or entering standby)
	// so saveTouDispatch never reloads the gateway's dispatch package in the same cycle
	// as an active mode or reserve SOC update.
	shouldCheck := f.settings.ManageTOUSchedules && opts.Schedule != nil && (plan.needsExport || (!plan.modeChanged && !plan.socChanged))
	if !shouldCheck {
		return false, nil
	}

	scheduleChanged, err := f.syncFranklinScheduleTemplate(ctx, opts.Schedule, modes.touMode, plan.needsExport)
	if err != nil {
		return false, err
	}

	if plan.needsExport && modes.touMode == (franklinMode{}) {
		if err := f.provisionMissingTOUMode(ctx, rd, modes, plan); err != nil {
			return false, err
		}
	}
	return scheduleChanged, nil
}

func (f *Franklin) syncFranklinScheduleTemplate(
	ctx context.Context,
	schedule *types.TOUSchedule,
	touMode franklinMode,
	needsExport bool,
) (bool, error) {
	tplRes, err := f.getTOUTemplate(ctx)
	if err != nil {
		log.Ctx(ctx).WarnContext(ctx, "failed to get franklin tou template", slog.Any("error", err))
	}
	isRateRudder := err == nil && isFranklinRateRudderSchedule(tplRes, touMode)
	if !isRateRudder && !needsExport {
		log.Ctx(ctx).DebugContext(ctx, "franklin schedule is manually configured and export is not required, skipping schedule update")
		return false, nil
	}
	if err == nil && isFranklinScheduleMatch(tplRes.StrategyList, schedule, f.now()) {
		log.Ctx(ctx).DebugContext(ctx, "franklin tou schedule already matches, skipping saveTouDispatch")
		return false, nil
	}

	log.Ctx(ctx).DebugContext(ctx, "saving franklin tou schedule", slog.Any("schedule", schedule))
	if err := f.saveFranklinTOUSchedule(ctx, schedule, tplRes); err != nil {
		return false, err
	}
	return true, nil
}

func (f *Franklin) provisionMissingTOUMode(
	ctx context.Context,
	rd franklinDeviceCompositeInfoResult,
	modes *availableModes,
	plan *franklinModePlan,
) error {
	if f.settings.DryRun {
		log.Ctx(ctx).InfoContext(ctx, "dry run: franklin tou mode not configured on gateway, would've provisioned via saveTouDispatch",
			slog.String("gatewayID", f.gatewayID),
		)
		modes.touMode = franklinMode{
			WorkMode: franklinWorkModeTimeOfUse,
			Name:     "RateRudder Dynamic Schedule",
		}
	} else {
		log.Ctx(ctx).WarnContext(ctx, "franklin tou mode not configured on gateway, re-fetching modes after saving dispatch",
			slog.String("gatewayID", f.gatewayID),
		)
		refreshedModes, err := f.getAvailableModes(ctx, rd)
		if err != nil {
			if !errors.Is(err, ErrUnauthorized) {
				log.Ctx(ctx).WarnContext(ctx, "failed to re-fetch available modes after saving tou dispatch", slog.Any("error", err))
			}
			return err
		}
		*modes = refreshedModes
	}

	if modes.touMode == (franklinMode{}) {
		log.Ctx(ctx).ErrorContext(ctx, "franklin tou mode not available on gateway even after saving tou dispatch",
			slog.String("gatewayID", f.gatewayID),
			slog.Any("modes", modes.list),
		)
		return errors.New("franklin tou mode not available")
	}

	plan.targetMode = modes.touMode
	if math.Abs(plan.newReserveSOC-plan.targetMode.ReserveSOC) <= 1.0 {
		plan.newReserveSOC = plan.targetMode.ReserveSOC
	}
	// we know it changed because we just created tou mode
	plan.modeChanged = true
	plan.socChanged = math.Round(plan.newReserveSOC) != math.Round(plan.targetMode.ReserveSOC)
	return nil
}

func (f *Franklin) applyFranklinModeUpdates(
	ctx context.Context,
	modes availableModes,
	plan franklinModePlan,
	scheduleChanged bool,
) (bool, error) {
	if f.settings.DryRun {
		f.backupChargeActive = false
		if plan.modeChanged || plan.socChanged {
			f.logFranklinDryRun(ctx, plan)
		}
		return scheduleChanged, nil
	}

	if !plan.modeChanged && !plan.socChanged {
		return scheduleChanged, nil
	}

	if scheduleChanged && f.touDispatchDelay > 0 {
		// Calling saveTouDispatch causes the FranklinWH gateway to reload its TOU dispatch
		// package ("Package settings are taking effect, please check later"). Sending
		// updateSocV2 or updateTouModeV2 immediately after saveTouDispatch can cause the
		// gateway to delay or ignore the reserve SOC / operating mode change.
		log.Ctx(ctx).DebugContext(
			ctx,
			"waiting after saving franklin tou schedule before updating mode/soc",
			slog.Duration("delay", f.touDispatchDelay),
		)
		if err := f.sleep(ctx, f.touDispatchDelay); err != nil {
			return false, err
		}
	}

	// Explicitly call updateSocV2 before changing modes because updateTouModeV2
	// does not reliably change the reserve SOC on the gateway hardware.
	if plan.socChanged {
		if err := f.postFranklinSOCUpdate(ctx, plan.targetMode, int(math.Round(plan.newReserveSOC))); err != nil {
			return false, err
		}
	}
	if plan.modeChanged {
		if err := f.postFranklinModeUpdate(ctx, plan.targetMode, plan.newReserveSOC, modes.stormHedgeEnabled); err != nil {
			return false, err
		}
		f.backupChargeActive = plan.targetMode.WorkMode == franklinWorkModeEmergencyBackup
	}
	return true, nil
}

func (f *Franklin) logFranklinDryRun(ctx context.Context, plan franklinModePlan) {
	if plan.socChanged {
		log.Ctx(ctx).DebugContext(
			ctx,
			"dry run: would've updated soc",
			slog.Int("soc", int(math.Round(plan.newReserveSOC))),
			slog.Int("workMode", int(plan.targetMode.WorkMode)),
		)
	}
	if plan.modeChanged {
		log.Ctx(ctx).DebugContext(
			ctx,
			"dry run: would've updated tou mode",
			slog.Int("soc", int(math.Round(plan.newReserveSOC))),
			slog.Int("workMode", int(plan.targetMode.WorkMode)),
		)
	}
}

func (f *Franklin) postFranklinSOCUpdate(ctx context.Context, targetMode franklinMode, roundedSOC int) error {
	log.Ctx(ctx).InfoContext(
		ctx,
		"updating franklin soc",
		slog.Int("soc", roundedSOC),
		slog.Int("workMode", int(targetMode.WorkMode)),
	)
	params := url.Values{}
	params.Set("gatewayId", f.gatewayID)
	params.Set("workMode", strconv.Itoa(int(targetMode.WorkMode)))
	params.Set("electricityType", strconv.Itoa(targetMode.ElectricityType))
	params.Set("soc", strconv.Itoa(roundedSOC))

	req, err := f.newPostQueryRequest(ctx, "hes-gateway/terminal/tou/updateSocV2", params)
	if err != nil {
		return err
	}
	if err := f.doRequest(req, nil); err != nil {
		if !errors.Is(err, ErrUnauthorized) {
			log.Ctx(ctx).WarnContext(ctx, "failed to update soc", slog.Any("error", err))
		}
		return err
	}
	return nil
}

func (f *Franklin) postFranklinModeUpdate(ctx context.Context, targetMode franklinMode, newReserveSOC float64, stormHedgeEnabled int) error {
	log.Ctx(ctx).InfoContext(
		ctx,
		"updating franklin tou mode",
		slog.Float64("soc", newReserveSOC),
		slog.Int("workMode", int(targetMode.WorkMode)),
	)
	params := url.Values{}
	params.Set("gatewayId", f.gatewayID)
	params.Set("currendId", fmt.Sprint(targetMode.ID))
	params.Set("workMode", strconv.Itoa(int(targetMode.WorkMode)))
	params.Set("electricityType", fmt.Sprint(targetMode.ElectricityType))
	params.Set("oldIndex", fmt.Sprint(targetMode.OldIndex))
	params.Set("stromEn", fmt.Sprint(stormHedgeEnabled))
	// round to the nearest integer to minimize the chance of the battery charging
	// or discharging when we don't want it to
	params.Set("soc", strconv.Itoa(int(math.Round(newReserveSOC))))

	req, err := f.newPostQueryRequest(ctx, "hes-gateway/terminal/tou/updateTouModeV2", params)
	if err != nil {
		return err
	}
	if err := f.doRequest(req, nil); err != nil {
		if !errors.Is(err, ErrUnauthorized) {
			log.Ctx(ctx).WarnContext(ctx, "failed to update tou mode", slog.Any("error", err))
		}
		return err
	}
	return nil
}

// GetEnergyHistory retrieves energy history for the specified period.
// It aggregates 5-minute intervals into hourly EnergyStats.
func (f *Franklin) GetEnergyHistory(ctx context.Context, start, end time.Time) ([]types.DailyEnergyStats, error) {
	log.Ctx(ctx).DebugContext(ctx, "getting franklin energy history", slog.String("start", start.String()), slog.String("end", end.String()))
	f.mu.Lock()
	defer f.mu.Unlock()

	var di franklinDeviceInfoV2Result
	if time.Now().Before(f.deviceInfoExpiry) {
		di = f.deviceInfoCache
	} else {
		var err error
		di, err = f.getDeviceInfo(ctx)
		if err != nil {
			return nil, err
		}
		f.deviceInfoCache = di
		f.deviceInfoExpiry = time.Now().Add(time.Minute)
	}

	startInLoc := start.In(di.location)
	endInLoc := end.In(di.location)

	// Fetch full days based on start and end
	startDay := time.Date(startInLoc.Year(), startInLoc.Month(), startInLoc.Day(), 0, 0, 0, 0, di.location)
	endDay := time.Date(endInLoc.Year(), endInLoc.Month(), endInLoc.Day(), 0, 0, 0, 0, di.location)
	lastDayToFetch := endDay
	// since the points look backward, we need to include the next day to get the
	// last 5 minutes of the last day but if its in the future there's no point
	// in fetching it
	if nextDay := lastDayToFetch.AddDate(0, 0, 1); !nextDay.After(time.Now()) {
		lastDayToFetch = nextDay
	}

	var allPoints []franklinEnergyPoint

	// Iterate through days
	current := startDay
	limiter := rate.NewLimiter(rate.Limit(4), 4)
	for !current.After(lastDayToFetch) {
		if current.After(time.Now()) {
			break
		}

		if err := limiter.Wait(ctx); err != nil {
			return nil, err
		}

		points, err := f.getEnergyPointsForDay(ctx, current, di.location)
		if err != nil {
			log.Ctx(ctx).WarnContext(ctx, "failed to get energy points for day", slog.String("day", current.Format("2006-01-02")), slog.Any("error", err))
			return nil, fmt.Errorf("failed to get energy points for day %s: %w", current.Format("2006-01-02"), err)
		}
		allPoints = append(allPoints, points...)
		current = current.AddDate(0, 0, 1)
	}

	// Aggregate all points into hourly buckets
	allStats := f.aggregatePointsIntoHours(allPoints, di.location)

	// Group into daily buckets
	dailyMap := make(map[string][]types.EnergyStats)
	var sortedDayKeys []string

	for _, s := range allStats {
		dayStart := time.Date(s.TSHourStart.Year(), s.TSHourStart.Month(), s.TSHourStart.Day(), 0, 0, 0, 0, di.location)
		dayKey := dayStart.Format("2006-01-02")
		if _, exists := dailyMap[dayKey]; !exists {
			sortedDayKeys = append(sortedDayKeys, dayKey)
		}
		dailyMap[dayKey] = append(dailyMap[dayKey], s)
	}

	sort.Strings(sortedDayKeys)

	var result []types.DailyEnergyStats
	for _, key := range sortedDayKeys {
		dayStart, err := time.ParseInLocation("2006-01-02", key, di.location)
		if err != nil {
			return nil, fmt.Errorf("failed to parse day key %s: %w", key, err)
		}

		if dayStart.After(endDay) || dayStart.Before(startDay) {
			continue
		}

		result = append(result, types.DailyEnergyStats{
			TSDayStart:   dayStart,
			TimeLocation: di.location.String(),
			Hourly:       dailyMap[key],
		})
	}

	return result, nil
}

func (f *Franklin) getStormList(ctx context.Context) ([]franklinStormListResult, error) {
	params := url.Values{}
	params.Set("equipNo", f.gatewayID)

	req, err := f.newGetRequest(ctx, "hes-gateway/terminal/weather/getProgressingStormList", params)
	if err != nil {
		return nil, err
	}

	var res []franklinStormListResult
	if err := f.doRequest(req, &res); err != nil {
		return nil, err
	}

	return res, nil
}

func (f *Franklin) getEnergyPointsForDay(ctx context.Context, day time.Time, loc *time.Location) ([]franklinEnergyPoint, error) {
	day = day.In(loc)
	params := url.Values{}
	params.Set("gatewayId", f.gatewayID)
	params.Set("dayTime", day.Format("2006-01-02"))

	req, err := f.newGetRequest(ctx, "api-energy/power/getFhpPowerByDay", params)
	if err != nil {
		return nil, err
	}

	var res franklinFHPPowerByDayResult
	if err := f.doRequest(req, &res); err != nil {
		return nil, err
	}

	// no energy data for this day
	if len(res.SolarToHomeKWHRates) == 0 &&
		len(res.SolarToGridKWHRates) == 0 &&
		len(res.SolarToBatteryKWHRates) == 0 &&
		len(res.GridToBatteryKWHRates) == 0 &&
		len(res.GridToHomeKWHRates) == 0 &&
		len(res.BatteryToGridKWHRates) == 0 &&
		len(res.BatteryToHomeKWHRates) == 0 &&
		len(res.SOCArray) == 0 {
		return nil, nil
	}

	expLen := len(res.DeviceTimeArray)
	if len(res.SolarToHomeKWHRates) != expLen {
		log.Ctx(ctx).WarnContext(ctx, "powerSolarHomeArray length unexpected", slog.Int("expected", expLen), slog.Int("length", len(res.SolarToHomeKWHRates)))
		return nil, errors.New("unexpected array length in response")
	}
	if len(res.SolarToGridKWHRates) != expLen {
		log.Ctx(ctx).WarnContext(ctx, "powerSolarGirdArray length unexpected", slog.Int("expected", expLen), slog.Int("length", len(res.SolarToGridKWHRates)))
		return nil, errors.New("unexpected array length in response")
	}
	if len(res.SolarToBatteryKWHRates) != expLen {
		log.Ctx(ctx).WarnContext(ctx, "powerSolarFhpArray length unexpected", slog.Int("expected", expLen), slog.Int("length", len(res.SolarToBatteryKWHRates)))
		return nil, errors.New("unexpected array length in response")
	}
	if len(res.GridToBatteryKWHRates) != expLen {
		log.Ctx(ctx).WarnContext(ctx, "powerGirdFhpArray length unexpected", slog.Int("expected", expLen), slog.Int("length", len(res.GridToBatteryKWHRates)))
		return nil, errors.New("unexpected array length in response")
	}
	if len(res.GridToHomeKWHRates) != expLen {
		log.Ctx(ctx).WarnContext(ctx, "powerGirdHomeArray length unexpected", slog.Int("expected", expLen), slog.Int("length", len(res.GridToHomeKWHRates)))
		return nil, errors.New("unexpected array length in response")
	}
	if len(res.BatteryToGridKWHRates) != expLen {
		log.Ctx(ctx).WarnContext(ctx, "powerFhpGirdArray length unexpected", slog.Int("expected", expLen), slog.Int("length", len(res.BatteryToGridKWHRates)))
		return nil, errors.New("unexpected array length in response")
	}
	if len(res.BatteryToHomeKWHRates) != expLen {
		log.Ctx(ctx).WarnContext(ctx, "powerFhpHomeArray length unexpected", slog.Int("expected", expLen), slog.Int("length", len(res.BatteryToHomeKWHRates)))
		return nil, errors.New("unexpected array length in response")
	}
	if len(res.SOCArray) != expLen {
		log.Ctx(ctx).WarnContext(ctx, "socArray length unexpected", slog.Int("expected", expLen), slog.Int("length", len(res.SOCArray)))
		return nil, errors.New("unexpected array length in response")
	}

	now := time.Now().In(loc)
	points := make([]franklinEnergyPoint, 0, len(res.DeviceTimeArray))
	for i, timeStr := range res.DeviceTimeArray {
		t, err := time.ParseInLocation("2006-01-02 15:04:05", timeStr, loc)
		if err != nil {
			log.Ctx(ctx).WarnContext(ctx, "failed to parse time", slog.String("time", timeStr), slog.Any("error", err))
			return nil, err
		}
		// Skip non-existent wall-clock timestamps during spring-forward DST transitions
		// (e.g., "02:00:00".."02:55:00"), which time.ParseInLocation maps backward by 1 hour.
		if t.Format("2006-01-02 15:04:05") != timeStr {
			continue
		}
		if t.After(now) {
			continue
		}
		points = append(points, franklinEnergyPoint{
			Timestamp:             t,
			SolarToHomeKWHRate:    res.SolarToHomeKWHRates[i],
			SolarToGridKWHRate:    res.SolarToGridKWHRates[i],
			SolarToBatteryKWHRate: res.SolarToBatteryKWHRates[i],
			GridToBatteryKWHRate:  res.GridToBatteryKWHRates[i],
			GridToHomeKWHRate:     res.GridToHomeKWHRates[i],
			BatteryToGridKWHRate:  res.BatteryToGridKWHRates[i],
			BatteryToHomeKWHRate:  res.BatteryToHomeKWHRates[i],
			BatterySOC:            res.SOCArray[i],
		})
	}

	return points, nil
}

func (f *Franklin) aggregatePointsIntoHours(points []franklinEnergyPoint, loc *time.Location) []types.EnergyStats {
	if len(points) == 0 {
		return nil
	}

	// make sure the points are sorted by timestamp
	sort.Slice(points, func(i, j int) bool {
		return points[i].Timestamp.Before(points[j].Timestamp)
	})

	// Aggregate points into hourly buckets
	hourlyStats := make(map[string]*types.EnergyStats)
	var sortedKeys []string

	for i, p := range points {
		t := p.Timestamp

		// if its the first point and its for a previous hour (minute 0), skip it
		if i == 0 && t.Minute() == 0 {
			continue
		}

		// The data is for the preceding period, so we look backwards.
		var duration time.Duration
		if i > 0 {
			diff := t.Sub(points[i-1].Timestamp)
			// FranklinWH returns 24 wall-clock hours without timezone offsets and does not
			// repeat the 01:00 hour on fall-back DST days, so "01:55:00" (DST) to "02:00:00" (standard)
			// has a 1h05m elapsed difference for a 5-minute wall-clock interval.
			_, prevOffset := points[i-1].Timestamp.Zone()
			_, currOffset := t.Zone()
			if currOffset < prevOffset {
				if wallDiff := diff - time.Duration(prevOffset-currOffset)*time.Second; wallDiff > 0 {
					diff = wallDiff
				}
			}
			// Cap duration to 1 hour to avoid massive errors during data gaps
			duration = min(diff, time.Hour)
		} else {
			// for the first point, we assume it's a 5 minute interval leading up to t.
			duration = 5 * time.Minute
		}

		// The data is for the preceding period, so the bucket should be based on
		// the start of that period.
		// We'll subtract 1 minute to shift the "end of hour" timestamp (e.g. 12:00:00)
		// into the correct bucket (11:00:00).
		bucketT := t.Add(-time.Minute).In(loc)

		// Determine hour bucket
		hourKey := bucketT.Format("2006-01-02 15:00:00")
		if _, exists := hourlyStats[hourKey]; !exists {
			hourlyStats[hourKey] = &types.EnergyStats{
				TSHourStart:   time.Date(bucketT.Year(), bucketT.Month(), bucketT.Day(), bucketT.Hour(), 0, 0, 0, loc),
				TimeLocation:  loc.String(),
				MinBatterySOC: p.BatterySOC,
				MaxBatterySOC: p.BatterySOC,
			}
			sortedKeys = append(sortedKeys, hourKey)
		}
		s := hourlyStats[hourKey]

		// collect all relevant stats for the time
		// and convert them all to KWH from the rate of kwh in that duration
		hours := duration.Hours()
		solarToHome := max(0, p.SolarToHomeKWHRate) * hours
		solarToGrid := max(0, p.SolarToGridKWHRate) * hours
		solarToBat := max(0, p.SolarToBatteryKWHRate) * hours
		gridToBat := p.GridToBatteryKWHRate * hours
		gridToHome := p.GridToHomeKWHRate * hours
		batToGrid := p.BatteryToGridKWHRate * hours
		batToHome := p.BatteryToHomeKWHRate * hours

		s.SolarKWH += (solarToHome + solarToGrid + solarToBat)
		s.BatteryChargedKWH += (solarToBat + gridToBat)
		s.BatteryUsedKWH += (batToHome + batToGrid)
		s.GridExportKWH += (solarToGrid + batToGrid)
		s.GridImportKWH += (gridToHome + gridToBat)
		s.HomeKWH += (solarToHome + gridToHome + batToHome)
		s.BatteryToHomeKWH += batToHome
		s.BatteryToGridKWH += batToGrid
		s.SolarToHomeKWH += solarToHome
		s.SolarToBatteryKWH += solarToBat
		s.SolarToGridKWH += solarToGrid

		// Because each point is shifted back by 1 minute into its preceding interval's
		// hour bucket, an exact hour-boundary point (e.g. 11:00:00) is assigned to the
		// previous hour (10:00:00). Include the previous point's SOC when it falls at
		// the start of this hour so MinBatterySOC/MaxBatterySOC span the full hour.
		if i > 0 && !points[i-1].Timestamp.In(loc).Before(s.TSHourStart) {
			prevSOC := points[i-1].BatterySOC
			if prevSOC < s.MinBatterySOC {
				s.MinBatterySOC = prevSOC
			}
			if prevSOC > s.MaxBatterySOC {
				s.MaxBatterySOC = prevSOC
			}
		}

		if p.BatterySOC < s.MinBatterySOC {
			s.MinBatterySOC = p.BatterySOC
		}
		if p.BatterySOC > s.MaxBatterySOC {
			s.MaxBatterySOC = p.BatterySOC
		}
	}

	// Sort the keys in chronological order
	sort.Strings(sortedKeys)

	result := make([]types.EnergyStats, 0, len(sortedKeys))
	for _, key := range sortedKeys {
		result = append(result, *hourlyStats[key])
	}

	return result
}

// Internal Structs

type franklinCurrentAlarmVO struct {
	ID                   int    `json:"id"`
	GatewayID            string `json:"gatewayId"`
	AlarmForSerialNumber string `json:"alarmEqSn"`
	AlarmCode            string `json:"alarmCode"`
	CommonAlarmCode      string `json:"commonAlarmCode"`
	Time                 string `json:"time"`
	Name                 string `json:"logName"`
	Explanation          string `json:"alarmExplanation"`
	Plan                 string `json:"plan"`
	Level                int    `json:"level"`
}

type franklinDeviceCompositeInfoResult struct {
	CurrentWorkMode  franklinWorkMode         `json:"currentWorkMode"`
	DeviceStatus     int                      `json:"deviceStatus"`
	RuntimeData      franklinRuntimeData      `json:"runtimeData"`
	Valid            bool                     `json:"valid"`
	CurrentAlarmList []franklinCurrentAlarmVO `json:"currentAlarmVOList"`

	// there's also "solarHaveVo": {...}
}

type franklinRuntimeData struct {
	// Mode ID matching the active entry in getGatewayTouListV2 (e.g. 2236 for TOU, 2774 for Self-Consumption, 2775 for Backup).
	// When special system overlay states are active, the gateway reports:
	// franklinOverlayModeStormHedge (6) = Storm Hedge active (forces 100% reserve SOC and grid charge)
	// franklinOverlayModeVPP (9) = VPP active (utility demand response event actively dispatching battery)
	TOUID    franklinWorkMode `json:"mode"`
	ModeName string           `json:"name"`

	RunStatus   franklinRunStatus   `json:"run_status"`
	OffGridFlag franklinOffGridFlag `json:"offGirdFlag"` // misspelled in API

	SOC          float64   `json:"soc"`
	Timestamp    int64     `json:"timestamp"`
	EachSOC      []float64 `json:"fhpSoc"`
	BMSHeatState []int     `json:"bms_heat_state"`

	PowerBattery     float64   `json:"p_fhp"`
	PowerSolar       float64   `json:"p_sun"`
	PowerGrid        float64   `json:"p_uti"`
	PowerLoad        float64   `json:"p_load"`
	PowerGenerator   float64   `json:"p_gen"`
	PowerEachBattery []float64 `json:"fhpPower"`

	TotalBatteryCharge    float64 `json:"kwh_fhp_chg"`
	TotalBatteryDischarge float64 `json:"kwh_fhp_di"`
	TotalGridImport       float64 `json:"kwh_uti_in"`
	TotalGridExport       float64 `json:"kwh_uti_out"`
	TotalSolar            float64 `json:"kwh_sun"`
	TotalGenerator        float64 `json:"kwh_gen"`
	TotalLoad             float64 `json:"kwh_load"`

	GridChargedBattery  float64 `json:"gridChBat"`
	BatteryOutGrid      float64 `json:"batOutGrid"`
	SolarOutGrid        float64 `json:"soOutGrid"`
	SolarChargedBattery float64 `json:"soChBat"`

	// TODO: does t_amb mean the ambient temperature of the outside or the batteries?
	// TODO: what do kwhSolarLoad, kwhGridLoad, kwhFhpLoad, kwhGenLoad mean?
	// TODO: what does solarPower (seems to be 10x p_sun?) mean?
}

type franklinPowerCapConfigResult struct {
	ID             int    `json:"id"`
	ModelName      string `json:"modelName"`
	PEHWVersion    int    `json:"peHwVersion"`
	RatedCap       int    `json:"ratedCap"`
	ChargePower    int    `json:"chargePower"`
	DischargePower int    `json:"dischargePower"`
	DerateFlag     int    `json:"derateFlag"`
}

type franklinDeviceInfoV2Result struct {
	GatewayID               string                `json:"gatewayId"`
	DeviceTime              string                `json:"deviceTime"`
	TimeZone                string                `json:"zoneInfo"`
	SystemHardwareVersion   int                   `json:"sysHdVersionInt"`
	TotalBatteryCapacityKWH float64               `json:"totalCap"`
	TotalBatteryPowerKW     float64               `json:"fixedPowerTotal"`
	Batteries               []franklinBatteryInfo `json:"apowerList"`
	BatteryPEHWVersions     []int                 `json:"peHwVerList"`
	ProtocolVersion         string                `json:"protocolVer"`

	location *time.Location

	// TODO: what do solarFlag, solarTipMsg mean?
	// TODO: what does activeStatus mean?
	// TODO: what do sleepStatus, blackSleepFlag mean?
}

type franklinBatteryInfo struct {
	Serial     string `json:"id"`
	CapacityWH int    `json:"rateBatCap"`
	PowerW     int    `json:"ratedPwr"`
}

type franklinOffGridFlag int

const (
	franklinOffGridFlagOnGrid  franklinOffGridFlag = 0
	franklinOffGridFlagOffGrid franklinOffGridFlag = 1
)

type franklinRunStatus int

const (
	franklinRunStatusStandby            franklinRunStatus = 0
	franklinRunStatusCharging           franklinRunStatus = 1
	franklinRunStatusDischarging        franklinRunStatus = 2
	franklinRunStatusFault              franklinRunStatus = 3
	franklinRunStatusOffGridStandby     franklinRunStatus = 5
	franklinRunStatusOffGridCharging    franklinRunStatus = 6
	franklinRunStatusOffGridDischarging franklinRunStatus = 7
	franklinRunStatusDebug              franklinRunStatus = 8
)

type franklinGridMaxFlag int

const (
	franklinGridMaxFlagNoChargeFromGrid franklinGridMaxFlag = 1
	franklinGridMaxFlagChargeFromGrid   franklinGridMaxFlag = 2
)

type franklinGridFeedMaxFlag int

const (
	franklinGridFeedMaxFlagNoExport        franklinGridFeedMaxFlag = 3
	franklinGridFeedMaxFlagSolarOnly       franklinGridFeedMaxFlag = 1
	franklinGridFeedMaxFlagBatteryAndSolar franklinGridFeedMaxFlag = 2
)

type franklinDispatchID int

const (
	franklinDispatchAPowerToHome           franklinDispatchID = 1 // aPower supplies home, solar exported to grid (code F)
	franklinDispatchAPowerOnStandby        franklinDispatchID = 2 // aPower on standby, excess solar exported to grid (code B)
	franklinDispatchAPowerChargesFromSolar franklinDispatchID = 3 // Solar charges aPower, grid supplies home (code E)
	franklinDispatchSelfConsumption        franklinDispatchID = 6 // Home load priority: solar, aPower, grid (code D)
	franklinDispatchAPowerToHomeAndGrid    franklinDispatchID = 7 // aPower supplies home & battery exports to grid, solar exported to grid (code H)
	franklinDispatchAPowerChargesFromGrid  franklinDispatchID = 8 // Solar and grid charge aPower, grid supplies home (code G)
	franklinDispatchZeroImport             franklinDispatchID = 9 // Zero import: home runs on battery (code I)
)

type franklinGetPowerControlSettingResult struct {
	GridFeedMax            float64                 `json:"gridFeedMax"`
	GridFeedMaxFlag        franklinGridFeedMaxFlag `json:"gridFeedMaxFlag"`
	GridMax                float64                 `json:"gridMax"`
	GridMaxFlag            franklinGridMaxFlag     `json:"gridMaxFlag"`
	GlobalGridDischargeMax float64                 `json:"globalGridDischargeMax"`
	GlobalGridChargeMax    float64                 `json:"globalGridChargeMax"`
	PeakDemandGridMax      *float64                `json:"peakDemandGridMax"`

	// Global limits (globalGridDischargeMax, globalGridChargeMax, globalSettingStatus)
	// represent aggregate power caps across all installed aPower units combined.
	// PeakDemandGridMax is the grid import power ceiling for peak demand management tariffs.
	// IsNem3 / IsCalifornia flags indicate California Net Billing Tariff (NEM 3.0) recommendation profiles.
}

type franklinGatewayTouListV2Result struct {
	CurrentID   int               `json:"currendId"` // yes, it's misspelled in the Franklin API
	List        []franklinTouItem `json:"list"`
	VPPSOC      franklinVPPSOC    `json:"vppSocVo"`
	TodayVPPSOC franklinTodayVPP  `json:"todayVppVo"`

	// StormHedgeEnabled is 1 when Storm Hedge is active, 0 otherwise (misspelled in API).
	StormHedgeEnabled int `json:"stromEn"`

	// StopMode is 0 for normal operation, 1 when emergency stop mode is active ("Disconnect the FranklinWH System").
	StopMode int `json:"stopMode"`

	// GridChargeEnabled is 1 when grid charging is enabled in TOU settings, 0 otherwise.
	GridChargeEnabled *int `json:"gridChargeEn"`
}

type franklinTOUTemplateResponse struct {
	Template     franklinTOUTemplate   `json:"template"`
	StrategyList []franklinTOUStrategy `json:"strategyList"`
}

type franklinTOUStrategy struct {
	ID            int                 `json:"id,omitempty"`
	SeasonName    string              `json:"seasonName"`
	Month         string              `json:"month"`
	TemplateID    int                 `json:"templateId,omitempty"`
	DayTypeVoList []franklinDayTypeVo `json:"dayTypeVoList"`
}

type franklinDayTypeVo struct {
	ID                     int                    `json:"id,omitempty"`
	DayName                string                 `json:"dayName"`
	DayType                int                    `json:"dayType"`
	DetailVoList           []franklinDetailVoItem `json:"detailVoList"`
	EleticRatePeak         float64                `json:"eleticRatePeak,omitempty"`
	EleticSellPeak         float64                `json:"eleticSellPeak,omitempty"`
	EleticRateValley       float64                `json:"eleticRateValley,omitempty"`
	EleticSellValley       float64                `json:"eleticSellValley,omitempty"`
	EleticRateShoulder     float64                `json:"eleticRateShoulder,omitempty"`
	EleticSellShoulder     float64                `json:"eleticSellShoulder,omitempty"`
	EleticRateSharp        float64                `json:"eleticRateSharp,omitempty"`
	EleticSellSharp        float64                `json:"eleticSellSharp,omitempty"`
	EleticRateSuperOffPeak float64                `json:"eleticRateSuperOffPeak,omitempty"`
	EleticSellSuperOffPeak float64                `json:"eleticSellSuperOffPeak,omitempty"`
}

type franklinDetailVoItem struct {
	ID            int    `json:"id,omitempty"`
	Name          string `json:"name"`
	StartHourTime string `json:"startHourTime"`
	EndHourTime   string `json:"endHourTime"`
	WaveType      int    `json:"waveType"`
	DispatchID    int    `json:"dispatchId"`
}

type franklinTOUTemplate struct {
	ID                 int    `json:"id"`
	GatewayID          string `json:"gatewayId"`
	CountryID          int    `json:"countryId"`
	ProvinceID         int    `json:"provinceId"`
	CountryEn          string `json:"countryEn"`
	ProvinceEn         string `json:"provinceEn"`
	ElectricCompany    string `json:"electricCompany"`
	EleCompanyFullName string `json:"eleCompanyFullName"`
	TariffName         string `json:"tariffName"`
	ElectricityType    int    `json:"electricityType"`
	Name               string `json:"name,omitempty"`
}

func isFranklinRateRudderSchedule(tplRes franklinTOUTemplateResponse, touMode franklinMode) bool {
	if strings.EqualFold(tplRes.Template.ElectricCompany, "RateRudder") {
		return true
	}
	if strings.Contains(tplRes.Template.TariffName, "RateRudder") ||
		strings.Contains(tplRes.Template.EleCompanyFullName, "RateRudder") ||
		strings.Contains(tplRes.Template.Name, "RateRudder") {
		return true
	}
	if strings.Contains(touMode.Name, "RateRudder") || touMode.Name == "Direct Solar Export" {
		return true
	}
	return false
}

type franklinVPPSOC struct {
	VPPMaxSoc float64 `json:"vppMaxSoc"`
	VPPMinSoc float64 `json:"vppMinSoc"`
	VPPSoc    float64 `json:"vppSoc"`
	// it's not clear if this means they're actively enrolled or just that VPP
	// is available
	VPPApplicable bool `json:"vppSocDisplayFlag"`
}

type franklinTodayVPP struct {
	StartTime  *string `json:"startTime"`
	EndTime    *string `json:"endTime"`
	ShowVPPTip bool    `json:"showVppTipFlag"`

	// TODO: what about vppStatus, vppId, vppFlag, programFlag
}

type franklinTouItem struct {
	ID                 int              `json:"id"`
	OldIndex           int              `json:"oldIndex"`
	Name               string           `json:"name"`
	ReserveSOC         float64          `json:"soc"`
	MinSOC             float64          `json:"minSoc"`
	MaxSOC             float64          `json:"maxSoc"`
	CanEditReserveSOC  bool             `json:"editSocFlag"`
	WorkMode           franklinWorkMode `json:"workMode"`
	ElectricityType    int              `json:"electricityType"`
	BackupForeverFlag  int              `json:"backupForeverFlag"`
	TimerStartTimeUnix string           `json:"timerStartTimeZero"`

	// MultiSOCFlag indicates whether per-unit or tiered SOC limits are configured across multiple aPower units.
	MultiSOCFlag bool `json:"multiSOCFlag"`
}

type franklinFHPPowerByDayResult struct {
	SOCArray        []float64 `json:"socArray"`
	KwhTotalArray   []float64 `json:"kwhTotalArray"` // Unused for now
	RunStatusArray  []int     `json:"runStatusArray"`
	DeviceTimeArray []string  `json:"deviceTimeArray"`

	SolarToHomeKWHRates    []float64 `json:"powerSolarHomeArray"`
	SolarToGridKWHRates    []float64 `json:"powerSolarGirdArray"` // misspelled
	SolarToBatteryKWHRates []float64 `json:"powerSolarFhpArray"`

	GridToBatteryKWHRates []float64 `json:"powerGirdFhpArray"` // misspelled
	GridToHomeKWHRates    []float64 `json:"powerGirdHomeArray"`

	BatteryToGridKWHRates []float64 `json:"powerFhpGirdArray"` // misspelled
	BatteryToHomeKWHRates []float64 `json:"powerFhpHomeArray"`

	// Generators and V2L ignored for now
}

type franklinHomeGateway struct {
	ID       string `json:"id"`
	Status   int    `json:"status"`
	Name     string `json:"name"`
	Version  string `json:"version"`
	ZoneInfo string `json:"zoneInfo"`
}

type franklinStormListResult struct {
	ID           int    `json:"id"`
	Onset        string `json:"onset"`
	Severity     string `json:"severity"`
	DurationMins int    `json:"durationTime"`
}

type franklinEnergyPoint struct {
	Timestamp             time.Time
	SolarToHomeKWHRate    float64
	SolarToGridKWHRate    float64
	SolarToBatteryKWHRate float64
	GridToBatteryKWHRate  float64
	GridToHomeKWHRate     float64
	BatteryToGridKWHRate  float64
	BatteryToHomeKWHRate  float64
	BatterySOC            float64
}

type franklinProgramDetailsResult struct {
	ProgramAttendingStatus int    `json:"programAttendingStatus"`
	UpdateTime             string `json:"updateTime"`
	LatestEventID          string `json:"latestEventId"`
	// 2 means completed
	LatestEventStatus    int     `json:"latestEventStatus"`
	LatestEventStartTime string  `json:"latestEventStartTime"`
	LatestEventEndTime   string  `json:"latestEventEndTime"`
	ProgramID            int     `json:"programId"`
	ProgramName          string  `json:"programName"`
	PartnerID            int     `json:"partnerId"`
	PartnerName          string  `json:"partnerName"`
	VPPSoc               float64 `json:"vppSoc"`
	VPPMinSoc            float64 `json:"vppMinSoc"`
	VPPMaxSoc            float64 `json:"vppMaxSoc"`
}

type franklinEHEvent struct {
	ID        int     `json:"id"`
	EventID   string  `json:"eventId"`
	VPPSoc    float64 `json:"vppSoc"`
	StartTime string  `json:"startTime"`
	EndTime   string  `json:"endTime"`
	// EventStatus 0 means pending, 2 means completed, 3 means cancelled, 4 means opt-out
	// TODO: determine the rest of the statuses
	EventStatus int `json:"eventStatus"`
}
