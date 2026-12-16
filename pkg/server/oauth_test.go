package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/storage"
	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type cimdRoundTripFunc func(*http.Request) (*http.Response, error)

func (f cimdRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func newMockCIMDHTTPClient(rt cimdRoundTripFunc) *http.Client {
	return &http.Client{
		Transport: rt,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return errors.New("redirects are not allowed for client metadata documents")
		},
	}
}

func TestHandleOAuthServerMetadata(t *testing.T) {
	now := time.Date(2026, 10, 19, 12, 0, 0, 0, time.UTC)

	t.Run("AppsNotEnabled", func(t *testing.T) {
		srv := newTestAppsServer(&mockStorage{}, now)
		srv.appsEncryptionKey = ""
		handler := srv.setupHandler()

		req := httptest.NewRequest(http.MethodGet, "/.well-known/oauth-authorization-server", nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		assert.Equal(t, http.StatusNotImplemented, w.Code)
	})

	t.Run("DynamicOriginWithForwardedProto", func(t *testing.T) {
		srv := newTestAppsServer(&mockStorage{}, now)
		handler := srv.setupHandler()

		req := httptest.NewRequest(http.MethodGet, "http://staging.raterudder.com/.well-known/oauth-authorization-server", nil)
		req.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)

		var meta map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&meta))
		assert.Equal(t, "https://staging.raterudder.com", meta["issuer"])
		assert.Equal(t, "https://staging.raterudder.com/oauth/authorize", meta["authorization_endpoint"])
		assert.Equal(t, "https://staging.raterudder.com/oauth/token", meta["token_endpoint"])
		assert.Equal(t, "https://staging.raterudder.com/oauth/register", meta["registration_endpoint"])
		assert.Equal(t, true, meta["client_id_metadata_document_supported"])
		assert.Equal(t, true, meta["authorization_response_iss_parameter_supported"])
	})

	t.Run("CORSAndMethodNotAllowed", func(t *testing.T) {
		srv := newTestAppsServer(&mockStorage{}, now)
		handler := srv.setupHandler()

		reqOpt := httptest.NewRequest(http.MethodOptions, "/.well-known/oauth-authorization-server", nil)
		reqOpt.Header.Set("Origin", "https://claude.ai")
		wOpt := httptest.NewRecorder()
		handler.ServeHTTP(wOpt, reqOpt)
		assert.Equal(t, http.StatusNoContent, wOpt.Code)
		assert.Equal(t, "https://claude.ai", wOpt.Header().Get("Access-Control-Allow-Origin"))
		assert.Equal(t, "GET, OPTIONS", wOpt.Header().Get("Access-Control-Allow-Methods"))

		reqPost := httptest.NewRequest(http.MethodPost, "/.well-known/oauth-authorization-server", nil)
		wPost := httptest.NewRecorder()
		handler.ServeHTTP(wPost, reqPost)
		assert.Equal(t, http.StatusMethodNotAllowed, wPost.Code)
		assert.Equal(t, "GET, OPTIONS", wPost.Header().Get("Allow"))
	})
}

func TestValidateCIMDClientID(t *testing.T) {
	t.Run("ValidHTTPSMetadataURL", func(t *testing.T) {
		u, err := validateCIMDClientID("https://claude.ai/oauth/client-metadata.json")
		require.NoError(t, err)
		assert.Equal(t, "claude.ai", u.Hostname())
		assert.Equal(t, "/oauth/client-metadata.json", u.Path)
	})

	t.Run("RejectsNonHTTPS", func(t *testing.T) {
		_, err := validateCIMDClientID("http://claude.ai/oauth/client-metadata.json")
		assert.ErrorContains(t, err, "https")
	})

	t.Run("RejectsRootOrEmptyPath", func(t *testing.T) {
		_, errNoPath := validateCIMDClientID("https://claude.ai")
		assert.ErrorContains(t, errNoPath, "non-root path")

		_, errRootPath := validateCIMDClientID("https://claude.ai/")
		assert.ErrorContains(t, errRootPath, "non-root path")
	})

	t.Run("RejectsDotPathSegments", func(t *testing.T) {
		_, errSingleDot := validateCIMDClientID("https://claude.ai/./client.json")
		assert.ErrorContains(t, errSingleDot, "dot path segments")

		_, errDoubleDot := validateCIMDClientID("https://claude.ai/oauth/../client.json")
		assert.ErrorContains(t, errDoubleDot, "dot path segments")

		_, errEncodedDot := validateCIMDClientID("https://claude.ai/oauth/%2e%2e/client.json")
		assert.ErrorContains(t, errEncodedDot, "dot path segments")
	})

	t.Run("RejectsFragmentAndUserinfo", func(t *testing.T) {
		_, errFrag := validateCIMDClientID("https://claude.ai/client.json#frag")
		assert.ErrorContains(t, errFrag, "fragment")

		_, errUser := validateCIMDClientID("https://user:pass@claude.ai/client.json")
		assert.ErrorContains(t, errUser, "userinfo")
	})

	t.Run("RejectsIPAndLocalhost", func(t *testing.T) {
		_, errIPv4 := validateCIMDClientID("https://127.0.0.1/client.json")
		assert.ErrorContains(t, errIPv4, "IP address")

		_, errMetadataIP := validateCIMDClientID("https://169.254.169.254/latest/meta-data")
		assert.ErrorContains(t, errMetadataIP, "IP address")

		_, errIPv6 := validateCIMDClientID("https://[::1]/client.json")
		assert.ErrorContains(t, errIPv6, "IP address")

		_, errLocalhost := validateCIMDClientID("https://localhost/client.json")
		assert.ErrorContains(t, errLocalhost, "public domain")

		_, errSubLocalhost := validateCIMDClientID("https://app.localhost/client.json")
		assert.ErrorContains(t, errSubLocalhost, "public domain")

		_, errSingleLabel := validateCIMDClientID("https://metadata/client.json")
		assert.ErrorContains(t, errSingleLabel, "public domain")
	})

	t.Run("RejectsExplicitPort", func(t *testing.T) {
		_, errPort := validateCIMDClientID("https://claude.ai:8443/client.json")
		assert.ErrorContains(t, errPort, "port")

		_, errDefaultPort := validateCIMDClientID("https://claude.ai:443/client.json")
		assert.ErrorContains(t, errDefaultPort, "port")

		_, errEmptyColon := validateCIMDClientID("https://claude.ai:/client.json")
		assert.ErrorContains(t, errEmptyColon, "port")
	})
}

func TestCleanupExpiredCIMDCache(t *testing.T) {
	t.Run("EvictsExpiredEntriesViaCleanupStaleMapKeys", func(t *testing.T) {
		now := time.Date(2026, 10, 19, 12, 0, 0, 0, time.UTC)
		s := &Server{
			nowFunc: func() time.Time { return now },
		}
		s.cimdCache.Store("https://expired.example.com/client.json", cimdCacheEntry{
			client:    resolvedOAuthClient{Name: "Expired", Verified: true},
			expiresAt: now.Add(-time.Second),
		})
		s.cimdCache.Store("https://fresh.example.com/client.json", cimdCacheEntry{
			client:    resolvedOAuthClient{Name: "Fresh", Verified: true},
			expiresAt: now.Add(time.Minute),
		})

		s.cleanupStaleMapKeys()

		_, expiredOK := s.cimdCache.Load("https://expired.example.com/client.json")
		assert.False(t, expiredOK)
		_, freshOK := s.cimdCache.Load("https://fresh.example.com/client.json")
		assert.True(t, freshOK)
	})
}

func TestHandleOAuthProtectedResource(t *testing.T) {
	now := time.Date(2026, 10, 19, 12, 0, 0, 0, time.UTC)

	t.Run("AppsNotEnabled", func(t *testing.T) {
		srv := newTestAppsServer(&mockStorage{}, now)
		srv.appsEncryptionKey = ""
		handler := srv.setupHandler()

		req := httptest.NewRequest(http.MethodGet, "/.well-known/oauth-protected-resource", nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		assert.Equal(t, http.StatusNotImplemented, w.Code)
	})

	t.Run("DynamicResourceMetadata", func(t *testing.T) {
		srv := newTestAppsServer(&mockStorage{}, now)
		handler := srv.setupHandler()

		for _, p := range []string{
			"/.well-known/oauth-protected-resource",
			"/.well-known/oauth-protected-resource/mcp",
		} {
			reqRes := httptest.NewRequest(http.MethodGet, "https://energy.example.org"+p, nil)
			wRes := httptest.NewRecorder()
			handler.ServeHTTP(wRes, reqRes)
			require.Equal(t, http.StatusOK, wRes.Code)

			var resMeta struct {
				Resource             string   `json:"resource"`
				AuthorizationServers []string `json:"authorization_servers"`
			}
			require.NoError(t, json.NewDecoder(wRes.Body).Decode(&resMeta))
			assert.Equal(t, "https://energy.example.org/mcp", resMeta.Resource)
			assert.Equal(t, []string{"https://energy.example.org"}, resMeta.AuthorizationServers)
		}
	})

	t.Run("CORSAndMethodNotAllowed", func(t *testing.T) {
		srv := newTestAppsServer(&mockStorage{}, now)
		handler := srv.setupHandler()

		reqOpt := httptest.NewRequest(http.MethodOptions, "/.well-known/oauth-protected-resource", nil)
		reqOpt.Header.Set("Origin", "https://claude.ai")
		wOpt := httptest.NewRecorder()
		handler.ServeHTTP(wOpt, reqOpt)
		assert.Equal(t, http.StatusNoContent, wOpt.Code)
		assert.Equal(t, "https://claude.ai", wOpt.Header().Get("Access-Control-Allow-Origin"))

		reqPost := httptest.NewRequest(http.MethodPost, "/.well-known/oauth-protected-resource/mcp", nil)
		wPost := httptest.NewRecorder()
		handler.ServeHTTP(wPost, reqPost)
		assert.Equal(t, http.StatusMethodNotAllowed, wPost.Code)
		assert.Equal(t, "GET, OPTIONS", wPost.Header().Get("Allow"))
	})
}

func TestHandleOAuthRegister(t *testing.T) {
	now := time.Date(2026, 10, 19, 12, 0, 0, 0, time.UTC)
	srv := newTestAppsServer(&mockStorage{}, now)
	handler := srv.setupHandler()

	t.Run("RejectsNonLocalhostHTTP", func(t *testing.T) {
		reqHTTP := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(`{
			"client_name": "Evil Client",
			"redirect_uris": ["http://evil.example.com/callback"]
		}`))
		wHTTP := httptest.NewRecorder()
		handler.ServeHTTP(wHTTP, reqHTTP)
		assert.Equal(t, http.StatusBadRequest, wHTTP.Code)
	})

	t.Run("RejectsFragmentAndWildcard", func(t *testing.T) {
		reqFrag := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(`{
			"client_name": "Fragment Client",
			"redirect_uris": ["https://claude.ai/api/mcp/auth_callback#frag"]
		}`))
		wFrag := httptest.NewRecorder()
		handler.ServeHTTP(wFrag, reqFrag)
		assert.Equal(t, http.StatusBadRequest, wFrag.Code)

		reqWild := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(`{
			"client_name": "Wildcard Client",
			"redirect_uris": ["https://*.example.com/callback"]
		}`))
		wWild := httptest.NewRecorder()
		handler.ServeHTTP(wWild, reqWild)
		assert.Equal(t, http.StatusBadRequest, wWild.Code)
	})

	t.Run("RegistersValidClient", func(t *testing.T) {
		reqValid := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(`{
			"client_name": "Claude",
			"redirect_uris": ["https://claude.ai/api/mcp/auth_callback", "http://127.0.0.1:4567/callback"]
		}`))
		wValid := httptest.NewRecorder()
		handler.ServeHTTP(wValid, reqValid)
		require.Equal(t, http.StatusCreated, wValid.Code)

		var regRes struct {
			ClientID     string   `json:"client_id"`
			ClientName   string   `json:"client_name"`
			RedirectURIs []string `json:"redirect_uris"`
		}
		require.NoError(t, json.NewDecoder(wValid.Body).Decode(&regRes))
		assert.True(t, strings.HasPrefix(regRes.ClientID, oauthClientIDPrefix))
		assert.Equal(t, "Claude", regRes.ClientName)
		assert.Len(t, regRes.RedirectURIs, 2)
	})

	t.Run("RegistersMultipleRedirectURIs", func(t *testing.T) {
		uris := make([]string, 0, maxOAuthRedirectURIs)
		for i := range maxOAuthRedirectURIs {
			uris = append(uris, fmt.Sprintf("https://oauth-redirect.googleusercontent.com/r/client-%d", i))
		}
		bodyBytes, err := json.Marshal(map[string]any{
			"client_name":   "Google",
			"redirect_uris": uris,
		})
		require.NoError(t, err)

		reqMany := httptest.NewRequest(http.MethodPost, "/oauth/register", bytes.NewReader(bodyBytes))
		wMany := httptest.NewRecorder()
		handler.ServeHTTP(wMany, reqMany)
		require.Equal(t, http.StatusCreated, wMany.Code)

		var regRes struct {
			ClientID     string   `json:"client_id"`
			ClientName   string   `json:"client_name"`
			RedirectURIs []string `json:"redirect_uris"`
		}
		require.NoError(t, json.NewDecoder(wMany.Body).Decode(&regRes))
		assert.True(t, strings.HasPrefix(regRes.ClientID, oauthClientIDPrefix))
		assert.Equal(t, "Google", regRes.ClientName)
		assert.Equal(t, uris, regRes.RedirectURIs)
	})

	t.Run("RejectsEmptyOrTooManyRedirectURIs", func(t *testing.T) {
		reqEmpty := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(`{
			"client_name": "Empty Client",
			"redirect_uris": []
		}`))
		wEmpty := httptest.NewRecorder()
		handler.ServeHTTP(wEmpty, reqEmpty)
		assert.Equal(t, http.StatusBadRequest, wEmpty.Code)

		tooMany := make([]string, 0, maxOAuthRedirectURIs+1)
		for i := range maxOAuthRedirectURIs + 1 {
			tooMany = append(tooMany, fmt.Sprintf("https://example.com/callback/%d", i))
		}
		bodyBytes, err := json.Marshal(map[string]any{
			"client_name":   "Too Many Client",
			"redirect_uris": tooMany,
		})
		require.NoError(t, err)

		reqTooMany := httptest.NewRequest(http.MethodPost, "/oauth/register", bytes.NewReader(bodyBytes))
		wTooMany := httptest.NewRecorder()
		handler.ServeHTTP(wTooMany, reqTooMany)
		assert.Equal(t, http.StatusBadRequest, wTooMany.Code)
	})

	t.Run("CORSAndMethodNotAllowed", func(t *testing.T) {
		reqOpt := httptest.NewRequest(http.MethodOptions, "/oauth/register", nil)
		reqOpt.Header.Set("Origin", "https://claude.ai")
		wOpt := httptest.NewRecorder()
		handler.ServeHTTP(wOpt, reqOpt)
		assert.Equal(t, http.StatusNoContent, wOpt.Code)
		assert.Equal(t, "https://claude.ai", wOpt.Header().Get("Access-Control-Allow-Origin"))

		reqGet := httptest.NewRequest(http.MethodGet, "/oauth/register", nil)
		wGet := httptest.NewRecorder()
		handler.ServeHTTP(wGet, reqGet)
		assert.Equal(t, http.StatusMethodNotAllowed, wGet.Code)
		assert.Equal(t, "POST, OPTIONS", wGet.Header().Get("Allow"))
	})
}

func TestHandleOAuthClientInfo(t *testing.T) {
	now := time.Date(2026, 10, 19, 12, 0, 0, 0, time.UTC)
	mockS := &mockStorage{}
	srv := newTestAppsServer(mockS, now)
	handler := srv.setupHandler()

	clientID, err := srv.encryptAppPayload(oauthClientIDPrefix, oauthClientData{
		Name:         "Claude",
		RedirectURIs: []string{"https://claude.ai/api/mcp/auth_callback"},
		CreatedAt:    now.Unix(),
	})
	require.NoError(t, err)

	sessionToken, err := srv.createSessionToken("user-1", "user1@example.com", "sec-1", time.Hour)
	require.NoError(t, err)

	mockS.On("GetUser", mock.Anything, "user-1").Return(types.User{
		ID:            "user-1",
		Email:         "user1@example.com",
		SessionSecret: "sec-1",
		Sites:         []types.UserSite{{ID: "site1", Name: "Home"}},
	}, nil)
	mockS.On("GetSite", mock.Anything, "site1").Return(types.Site{
		ID:          "site1",
		Permissions: []types.SitePermissions{{UserID: "user-1"}},
	}, nil)

	codeVerifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-valid-pkce-verifier"
	codeChallenge := computePKCES256Challenge(codeVerifier)

	t.Run("RejectsMismatchedRedirectURI", func(t *testing.T) {
		qMismatch := url.Values{
			"client_id":             {clientID},
			"redirect_uri":          {"https://other.example.com/callback"},
			"response_type":         {"code"},
			"code_challenge":        {codeChallenge},
			"code_challenge_method": {"S256"},
		}
		req := httptest.NewRequest(http.MethodGet, "/api/oauth/client?"+qMismatch.Encode(), nil)
		req.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("ReturnsClientInfo", func(t *testing.T) {
		qValid := url.Values{
			"client_id":             {clientID},
			"redirect_uri":          {"https://claude.ai/api/mcp/auth_callback"},
			"response_type":         {"code"},
			"code_challenge":        {codeChallenge},
			"code_challenge_method": {"S256"},
		}
		req := httptest.NewRequest(http.MethodGet, "/api/oauth/client?"+qValid.Encode(), nil)
		req.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)

		var info struct {
			ClientName   string `json:"clientName"`
			RedirectURI  string `json:"redirectURI"`
			ClientDomain string `json:"clientDomain"`
			Verified     bool   `json:"verified"`
		}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&info))
		assert.Equal(t, "Claude", info.ClientName)
		assert.Equal(t, "https://claude.ai/api/mcp/auth_callback", info.RedirectURI)
		assert.False(t, info.Verified)
		assert.Empty(t, info.ClientDomain)
	})

	t.Run("CIMDReturnsVerifiedDomainAndCaches", func(t *testing.T) {
		currentTime := now
		srv.nowFunc = func() time.Time { return currentTime }
		defer func() { srv.nowFunc = func() time.Time { return now } }()

		cimdURL := "https://claude.ai/oauth/client-metadata.json"
		fetchCount := 0
		srv.cimdHTTPClient = newMockCIMDHTTPClient(func(r *http.Request) (*http.Response, error) {
			fetchCount++
			assert.Equal(t, cimdURL, r.URL.String())
			body := `{
				"client_id": "https://claude.ai/oauth/client-metadata.json",
				"client_name": "Claude",
				"redirect_uris": ["https://claude.ai/api/mcp/auth_callback", "claude://oauth/callback"],
				"token_endpoint_auth_method": "none"
			}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json; charset=utf-8"}},
			}, nil
		})

		qCIMD := url.Values{
			"client_id":             {cimdURL},
			"redirect_uri":          {"https://claude.ai/api/mcp/auth_callback"},
			"response_type":         {"code"},
			"code_challenge":        {codeChallenge},
			"code_challenge_method": {"S256"},
		}
		req1 := httptest.NewRequest(http.MethodGet, "/api/oauth/client?"+qCIMD.Encode(), nil)
		req1.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		w1 := httptest.NewRecorder()
		handler.ServeHTTP(w1, req1)
		require.Equal(t, http.StatusOK, w1.Code)
		assert.Equal(t, 1, fetchCount)

		var info struct {
			ClientName   string `json:"clientName"`
			RedirectURI  string `json:"redirectURI"`
			ClientDomain string `json:"clientDomain"`
			Verified     bool   `json:"verified"`
		}
		require.NoError(t, json.NewDecoder(w1.Body).Decode(&info))
		assert.Equal(t, "Claude", info.ClientName)
		assert.Equal(t, "https://claude.ai/api/mcp/auth_callback", info.RedirectURI)
		assert.True(t, info.Verified)
		assert.Equal(t, "claude.ai", info.ClientDomain)

		// Second call within TTL uses cache without making another HTTP fetch
		req2 := httptest.NewRequest(http.MethodGet, "/api/oauth/client?"+qCIMD.Encode(), nil)
		req2.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		w2 := httptest.NewRecorder()
		handler.ServeHTTP(w2, req2)
		require.Equal(t, http.StatusOK, w2.Code)
		assert.Equal(t, 1, fetchCount)

		// Advancing past cimdCacheTTL triggers a fresh fetch
		currentTime = now.Add(cimdCacheTTL + time.Second)
		req3 := httptest.NewRequest(http.MethodGet, "/api/oauth/client?"+qCIMD.Encode(), nil)
		req3.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		w3 := httptest.NewRecorder()
		handler.ServeHTTP(w3, req3)
		require.Equal(t, http.StatusOK, w3.Code)
		assert.Equal(t, 2, fetchCount)
	})

	t.Run("CIMDAllowsEphemeralLoopbackPort", func(t *testing.T) {
		cimdURL := "https://claude.ai/oauth/claude-code-client-metadata"
		srv.cimdHTTPClient = newMockCIMDHTTPClient(func(r *http.Request) (*http.Response, error) {
			assert.Equal(t, cimdURL, r.URL.String())
			body := `{
				"client_id": "https://claude.ai/oauth/claude-code-client-metadata",
				"client_name": "Claude Code",
				"redirect_uris": ["http://localhost/callback", "http://127.0.0.1/callback"],
				"grant_types": ["authorization_code", "refresh_token"],
				"response_types": ["code"],
				"token_endpoint_auth_method": "none"
			}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		})

		doClientReq := func(redirect string) *httptest.ResponseRecorder {
			q := url.Values{
				"client_id":             {cimdURL},
				"redirect_uri":          {redirect},
				"response_type":         {"code"},
				"code_challenge":        {codeChallenge},
				"code_challenge_method": {"S256"},
			}
			req := httptest.NewRequest(http.MethodGet, "/api/oauth/client?"+q.Encode(), nil)
			req.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			return w
		}

		wLocalhost := doClientReq("http://localhost:56498/callback")
		require.Equal(t, http.StatusOK, wLocalhost.Code)
		var info struct {
			ClientName   string `json:"clientName"`
			RedirectURI  string `json:"redirectURI"`
			ClientDomain string `json:"clientDomain"`
			Verified     bool   `json:"verified"`
		}
		require.NoError(t, json.NewDecoder(wLocalhost.Body).Decode(&info))
		assert.Equal(t, "Claude Code", info.ClientName)
		assert.Equal(t, "http://localhost:56498/callback", info.RedirectURI)
		assert.Equal(t, "claude.ai", info.ClientDomain)
		assert.True(t, info.Verified)

		wIPv4 := doClientReq("http://127.0.0.1:49152/callback")
		assert.Equal(t, http.StatusOK, wIPv4.Code)

		wIPv6 := doClientReq("http://[::1]:56498/callback")
		assert.Equal(t, http.StatusBadRequest, wIPv6.Code)

		wBadPath := doClientReq("http://localhost:56498/other")
		assert.Equal(t, http.StatusBadRequest, wBadPath.Code)

		wBadQuery := doClientReq("http://localhost:56498/callback?extra=1")
		assert.Equal(t, http.StatusBadRequest, wBadQuery.Code)

		wBadPort := doClientReq("http://localhost:0/callback")
		assert.Equal(t, http.StatusBadRequest, wBadPort.Code)
	})

	t.Run("CIMDLoopbackPortRulesRespectIPv6AndHTTPS", func(t *testing.T) {
		cimdURL := "https://loopback-test.example.com/oauth/client.json"
		srv.cimdHTTPClient = newMockCIMDHTTPClient(func(r *http.Request) (*http.Response, error) {
			body := `{
				"client_id": "https://loopback-test.example.com/oauth/client.json",
				"client_name": "Loopback Test",
				"redirect_uris": ["http://[::1]/callback", "https://localhost/callback"]
			}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		})

		doClientReq := func(redirect string) *httptest.ResponseRecorder {
			q := url.Values{
				"client_id":             {cimdURL},
				"redirect_uri":          {redirect},
				"response_type":         {"code"},
				"code_challenge":        {codeChallenge},
				"code_challenge_method": {"S256"},
			}
			req := httptest.NewRequest(http.MethodGet, "/api/oauth/client?"+q.Encode(), nil)
			req.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			return w
		}

		wIPv6 := doClientReq("http://[::1]:54321/callback")
		assert.Equal(t, http.StatusOK, wIPv6.Code)

		wHTTPSPort := doClientReq("https://localhost:8443/callback")
		assert.Equal(t, http.StatusBadRequest, wHTTPSPort.Code)
	})

	t.Run("CIMDVerifiedCrossOriginAndLoopbackSuppressWarnings", func(t *testing.T) {
		cimdURL := "https://auth.vendor.example.com/oauth/client.json"
		srv.cimdHTTPClient = newMockCIMDHTTPClient(func(r *http.Request) (*http.Response, error) {
			body := `{
				"client_id": "https://auth.vendor.example.com/oauth/client.json",
				"client_name": "Vendor MCP",
				"redirect_uris": [
					"https://app.vendor.example.com/oauth/callback",
					"https://localhost:8443/callback",
					"https://127.0.0.1:8443/callback",
					"https://[::1]:8443/callback",
					"http://localhost/callback"
				]
			}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		})

		doLoggedClientReq := func(redirect string) (*httptest.ResponseRecorder, string) {
			var logBuf bytes.Buffer
			bufLogger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			q := url.Values{
				"client_id":             {cimdURL},
				"redirect_uri":          {redirect},
				"response_type":         {"code"},
				"code_challenge":        {codeChallenge},
				"code_challenge_method": {"S256"},
			}
			req := httptest.NewRequest(http.MethodGet, "/api/oauth/client?"+q.Encode(), nil)
			req = req.WithContext(log.With(req.Context(), bufLogger))
			req.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			return w, logBuf.String()
		}

		// Verified cross-origin HTTPS redirect_uri succeeds with DEBUG log and zero WARN logs
		wCross, logsCross := doLoggedClientReq("https://app.vendor.example.com/oauth/callback")
		require.Equal(t, http.StatusOK, wCross.Code)
		assert.NotContains(t, logsCross, `"level":"WARN"`)
		assert.Contains(t, logsCross, `"level":"DEBUG"`)
		assert.Contains(t, logsCross, "oauth cimd redirect_uri origin differs from client domain")

		// HTTPS and HTTP loopback redirect_uris are exempt from origin-mismatch logs altogether
		for _, loopbackURI := range []string{
			"https://localhost:8443/callback",
			"https://127.0.0.1:8443/callback",
			"https://[::1]:8443/callback",
			"http://localhost:51234/callback",
		} {
			wLoopback, logsLoopback := doLoggedClientReq(loopbackURI)
			require.Equal(t, http.StatusOK, wLoopback.Code, "loopback %s", loopbackURI)
			assert.NotContains(t, logsLoopback, `"level":"WARN"`, "loopback %s", loopbackURI)
			assert.NotContains(t, logsLoopback, "oauth cimd redirect_uri origin differs from client domain", "loopback %s", loopbackURI)
		}

		// Unauthorized redirect_uri still returns 400 and logs WARN
		wUnauth, logsUnauth := doLoggedClientReq("https://evil.example.com/callback")
		assert.Equal(t, http.StatusBadRequest, wUnauth.Code)
		assert.Contains(t, logsUnauth, `"level":"WARN"`)
		assert.Contains(t, logsUnauth, "oauth client info rejected")
	})

	t.Run("CIMDRejectsInvalidMetadata", func(t *testing.T) {
		makeQuery := func(cid string) string {
			return url.Values{
				"client_id":             {cid},
				"redirect_uri":          {"https://app.example.com/callback"},
				"response_type":         {"code"},
				"code_challenge":        {codeChallenge},
				"code_challenge_method": {"S256"},
			}.Encode()
		}

		// Mismatched client_id inside JSON document
		srv.cimdHTTPClient = newMockCIMDHTTPClient(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body: io.NopCloser(strings.NewReader(`{
					"client_id": "https://other.example.com/client.json",
					"redirect_uris": ["https://app.example.com/callback"]
				}`)),
				Header: http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		})
		reqMismatch := httptest.NewRequest(http.MethodGet, "/api/oauth/client?"+makeQuery("https://app.example.com/mismatch.json"), nil)
		reqMismatch.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		wMismatch := httptest.NewRecorder()
		handler.ServeHTTP(wMismatch, reqMismatch)
		assert.Equal(t, http.StatusBadRequest, wMismatch.Code)

		// Non-"none" token_endpoint_auth_method
		srv.cimdHTTPClient = newMockCIMDHTTPClient(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body: io.NopCloser(strings.NewReader(`{
					"client_id": "https://app.example.com/secret.json",
					"redirect_uris": ["https://app.example.com/callback"],
					"token_endpoint_auth_method": "client_secret_post"
				}`)),
				Header: http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		})
		reqSecret := httptest.NewRequest(http.MethodGet, "/api/oauth/client?"+makeQuery("https://app.example.com/secret.json"), nil)
		reqSecret.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		wSecret := httptest.NewRecorder()
		handler.ServeHTTP(wSecret, reqSecret)
		assert.Equal(t, http.StatusBadRequest, wSecret.Code)

		// Non-JSON Content-Type rejected
		srv.cimdHTTPClient = newMockCIMDHTTPClient(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body: io.NopCloser(strings.NewReader(`{
					"client_id": "https://app.example.com/plain.json",
					"redirect_uris": ["https://app.example.com/callback"]
				}`)),
				Header: http.Header{"Content-Type": []string{"text/plain; charset=utf-8"}},
			}, nil
		})
		reqPlain := httptest.NewRequest(http.MethodGet, "/api/oauth/client?"+makeQuery("https://app.example.com/plain.json"), nil)
		reqPlain.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		wPlain := httptest.NewRecorder()
		handler.ServeHTTP(wPlain, reqPlain)
		assert.Equal(t, http.StatusBadRequest, wPlain.Code)
		assert.Contains(t, wPlain.Body.String(), "application/json")

		// Redirect response (302) rejected without leaking status code
		srv.cimdHTTPClient = newMockCIMDHTTPClient(func(r *http.Request) (*http.Response, error) {
			h := make(http.Header)
			h.Set("Location", "http://169.254.169.254/latest/meta-data")
			return &http.Response{
				StatusCode: http.StatusFound,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     h,
				Request:    r,
			}, nil
		})
		reqRedirect := httptest.NewRequest(http.MethodGet, "/api/oauth/client?"+makeQuery("https://app.example.com/redirect.json"), nil)
		reqRedirect.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		wRedirect := httptest.NewRecorder()
		handler.ServeHTTP(wRedirect, reqRedirect)
		assert.Equal(t, http.StatusBadRequest, wRedirect.Code)
		assert.NotContains(t, wRedirect.Body.String(), "302")

		// Oversized (>16 KB) metadata document rejected
		srv.cimdHTTPClient = newMockCIMDHTTPClient(func(r *http.Request) (*http.Response, error) {
			huge := `{"client_id":"https://app.example.com/huge.json","redirect_uris":["https://app.example.com/callback"],"pad":"` + strings.Repeat("a", maxCIMDResponseBytes) + `"}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(huge)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		})
		reqHuge := httptest.NewRequest(http.MethodGet, "/api/oauth/client?"+makeQuery("https://app.example.com/huge.json"), nil)
		reqHuge.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		wHuge := httptest.NewRecorder()
		handler.ServeHTTP(wHuge, reqHuge)
		assert.Equal(t, http.StatusBadRequest, wHuge.Code)
	})

	t.Run("RejectsUnregisteredUserBeforeFetchingCIMD", func(t *testing.T) {
		unregToken, err := srv.createSessionToken("unreg-user", "unreg@example.com", "sec-u", time.Hour)
		require.NoError(t, err)
		mockS.On("GetUser", mock.Anything, "unreg-user").Return(types.User{}, storage.ErrUserNotFound).Once()

		srv.cimdHTTPClient = newMockCIMDHTTPClient(func(r *http.Request) (*http.Response, error) {
			t.Fatalf("unregistered user should not trigger outbound CIMD fetch: %s", r.URL.String())
			return nil, errors.New("unexpected fetch")
		})

		q := url.Values{
			"client_id":             {"https://claude.ai/oauth/unreg-check.json"},
			"redirect_uri":          {"https://claude.ai/api/mcp/auth_callback"},
			"response_type":         {"code"},
			"code_challenge":        {codeChallenge},
			"code_challenge_method": {"S256"},
		}
		req := httptest.NewRequest(http.MethodGet, "/api/oauth/client?"+q.Encode(), nil)
		req.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: unregToken})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		assert.Equal(t, http.StatusForbidden, w.Code)
	})

	t.Run("ValidatesOptionalResourceParameter", func(t *testing.T) {
		// Matching baseURL or baseURL+"/mcp" succeeds (httptest default host is example.com -> https://example.com)
		for _, validRes := range []string{"https://example.com", "https://example.com/mcp", "https://example.com/mcp/"} {
			qOK := url.Values{
				"client_id":             {clientID},
				"redirect_uri":          {"https://claude.ai/api/mcp/auth_callback"},
				"response_type":         {"code"},
				"code_challenge":        {codeChallenge},
				"code_challenge_method": {"S256"},
				"resource":              {validRes},
			}
			reqOK := httptest.NewRequest(http.MethodGet, "/api/oauth/client?"+qOK.Encode(), nil)
			reqOK.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
			wOK := httptest.NewRecorder()
			handler.ServeHTTP(wOK, reqOK)
			assert.Equal(t, http.StatusOK, wOK.Code, "resource %q should be accepted", validRes)
		}

		// Foreign resource rejected with 400
		qBad := url.Values{
			"client_id":             {clientID},
			"redirect_uri":          {"https://claude.ai/api/mcp/auth_callback"},
			"response_type":         {"code"},
			"code_challenge":        {codeChallenge},
			"code_challenge_method": {"S256"},
			"resource":              {"https://other.example.org/mcp"},
		}
		reqBad := httptest.NewRequest(http.MethodGet, "/api/oauth/client?"+qBad.Encode(), nil)
		reqBad.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		wBad := httptest.NewRecorder()
		handler.ServeHTTP(wBad, reqBad)
		assert.Equal(t, http.StatusBadRequest, wBad.Code)
		assert.Contains(t, wBad.Body.String(), "resource does not match")
	})

	t.Run("CIMDContentTypeCaseInsensitiveAndBoundedAllocations", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("Application/JSON")
		for i := 0; b.Len() < 512*1024; i++ {
			b.WriteString(";k" + strconv.Itoa(i) + "*=1")
		}
		largeCT := b.String()

		cimdURL := "https://app.example.com/large-ct-client.json"
		srv.cimdHTTPClient = newMockCIMDHTTPClient(func(r *http.Request) (*http.Response, error) {
			doc := `{"client_id":"` + cimdURL + `","client_name":"LargeCTApp","redirect_uris":["https://app.example.com/callback"]}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(doc)),
				Header:     http.Header{"Content-Type": []string{largeCT}},
			}, nil
		})

		q := url.Values{
			"client_id":             {cimdURL},
			"redirect_uri":          {"https://app.example.com/callback"},
			"response_type":         {"code"},
			"code_challenge":        {codeChallenge},
			"code_challenge_method": {"S256"},
		}
		req := httptest.NewRequest(http.MethodGet, "/api/oauth/client?"+q.Encode(), nil)
		req.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		w := httptest.NewRecorder()

		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		handler.ServeHTTP(w, req)
		runtime.ReadMemStats(&after)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(1024*1024))
	})
}

func TestHandleOAuthApprove(t *testing.T) {
	now := time.Date(2026, 10, 19, 12, 0, 0, 0, time.UTC)

	t.Run("CreatesPendingAppAndReturnsRedirectURL", func(t *testing.T) {
		mockS := &mockStorage{}
		srv := newTestAppsServer(mockS, now)
		handler := srv.setupHandler()

		clientID, err := srv.encryptAppPayload(oauthClientIDPrefix, oauthClientData{
			Name:         "Claude",
			RedirectURIs: []string{"https://claude.ai/api/mcp/auth_callback"},
			CreatedAt:    now.Unix(),
		})
		require.NoError(t, err)

		sessionToken, err := srv.createSessionToken("user-1", "user1@example.com", "sec-1", time.Hour)
		require.NoError(t, err)

		mockS.On("GetUser", mock.Anything, "user-1").Return(types.User{
			ID:            "user-1",
			Email:         "user1@example.com",
			SessionSecret: "sec-1",
			Sites:         []types.UserSite{{ID: "site1", Name: "Home"}},
		}, nil).Once()
		mockS.On("GetSite", mock.Anything, "site1").Return(types.Site{
			ID:          "site1",
			Permissions: []types.SitePermissions{{UserID: "user-1"}},
		}, nil).Once()

		codeVerifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-valid-pkce-verifier"
		codeChallenge := computePKCES256Challenge(codeVerifier)

		mockS.On("AddUserApp", mock.Anything, "user-1", mock.MatchedBy(func(app types.UserApp) bool {
			return app.Name == "Claude" &&
				app.Type == types.AppTypeOAuth &&
				app.SiteID == "site1" &&
				app.PendingCodeHash != "" &&
				app.CodeChallenge == codeChallenge &&
				app.RedirectURI == "https://claude.ai/api/mcp/auth_callback"
		})).Return(nil).Once()

		approvePayload, err := json.Marshal(map[string]string{
			"siteID":              "site1",
			"clientID":            clientID,
			"redirectURI":         "https://claude.ai/api/mcp/auth_callback",
			"responseType":        "code",
			"codeChallenge":       codeChallenge,
			"codeChallengeMethod": "S256",
			"state":               "xyz-state",
		})
		require.NoError(t, err)

		reqApprove := httptest.NewRequest(http.MethodPost, "/api/oauth/approve", bytes.NewReader(approvePayload))
		reqApprove.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		wApprove := httptest.NewRecorder()
		handler.ServeHTTP(wApprove, reqApprove)
		require.Equal(t, http.StatusOK, wApprove.Code)

		var approveRes struct {
			RedirectURL string `json:"redirectURL"`
		}
		require.NoError(t, json.NewDecoder(wApprove.Body).Decode(&approveRes))
		parsedRedirect, err := url.Parse(approveRes.RedirectURL)
		require.NoError(t, err)
		assert.Equal(t, "xyz-state", parsedRedirect.Query().Get("state"))
		assert.Equal(t, "https://example.com", parsedRedirect.Query().Get("iss"))
		assert.True(t, strings.HasPrefix(parsedRedirect.Query().Get("code"), oauthCodePrefix))
		mockS.AssertExpectations(t)
	})

	t.Run("ApprovesCIMDClientUsingCachedMetadata", func(t *testing.T) {
		mockS := &mockStorage{}
		srv := newTestAppsServer(mockS, now)
		handler := srv.setupHandler()

		cimdURL := "https://claude.ai/oauth/client-metadata.json"
		fetchCount := 0
		srv.cimdHTTPClient = newMockCIMDHTTPClient(func(r *http.Request) (*http.Response, error) {
			fetchCount++
			return &http.Response{
				StatusCode: http.StatusOK,
				Body: io.NopCloser(strings.NewReader(`{
					"client_id": "https://claude.ai/oauth/client-metadata.json",
					"redirect_uris": ["https://claude.ai/api/mcp/auth_callback"]
				}`)),
				Header: http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		})

		sessionToken, err := srv.createSessionToken("user-1", "user1@example.com", "sec-1", time.Hour)
		require.NoError(t, err)

		mockS.On("GetUser", mock.Anything, "user-1").Return(types.User{
			ID:            "user-1",
			Email:         "user1@example.com",
			SessionSecret: "sec-1",
			Sites:         []types.UserSite{{ID: "site1", Name: "Home"}},
		}, nil).Twice()
		mockS.On("GetSite", mock.Anything, "site1").Return(types.Site{
			ID:          "site1",
			Permissions: []types.SitePermissions{{UserID: "user-1"}},
		}, nil).Twice()

		codeVerifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-valid-pkce-verifier"
		codeChallenge := computePKCES256Challenge(codeVerifier)

		// 1. Fetch client info (populates cimdCache; defaults client_name to domain when omitted)
		qClient := url.Values{
			"client_id":             {cimdURL},
			"redirect_uri":          {"https://claude.ai/api/mcp/auth_callback"},
			"response_type":         {"code"},
			"code_challenge":        {codeChallenge},
			"code_challenge_method": {"S256"},
		}
		reqInfo := httptest.NewRequest(http.MethodGet, "/api/oauth/client?"+qClient.Encode(), nil)
		reqInfo.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		wInfo := httptest.NewRecorder()
		handler.ServeHTTP(wInfo, reqInfo)
		require.Equal(t, http.StatusOK, wInfo.Code)
		assert.Equal(t, 1, fetchCount)

		// 2. Approve uses cached metadata without fetching again
		mockS.On("AddUserApp", mock.Anything, "user-1", mock.MatchedBy(func(app types.UserApp) bool {
			return app.Name == "claude.ai" &&
				app.ClientDomain == "claude.ai" &&
				app.Type == types.AppTypeOAuth &&
				app.SiteID == "site1" &&
				app.PendingCodeHash != "" &&
				app.CodeChallenge == codeChallenge &&
				app.RedirectURI == "https://claude.ai/api/mcp/auth_callback"
		})).Return(nil).Once()

		approvePayload, err := json.Marshal(map[string]string{
			"siteID":              "site1",
			"clientID":            cimdURL,
			"redirectURI":         "https://claude.ai/api/mcp/auth_callback",
			"responseType":        "code",
			"codeChallenge":       codeChallenge,
			"codeChallengeMethod": "S256",
			"state":               "cimd-state",
		})
		require.NoError(t, err)

		reqApprove := httptest.NewRequest(http.MethodPost, "/api/oauth/approve", bytes.NewReader(approvePayload))
		reqApprove.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		wApprove := httptest.NewRecorder()
		handler.ServeHTTP(wApprove, reqApprove)
		require.Equal(t, http.StatusOK, wApprove.Code)
		assert.Equal(t, 1, fetchCount)
		mockS.AssertExpectations(t)
	})

	t.Run("ApprovesCIMDClientWithEphemeralLoopbackPort", func(t *testing.T) {
		mockS := &mockStorage{}
		srv := newTestAppsServer(mockS, now)
		handler := srv.setupHandler()

		cimdURL := "https://claude.ai/oauth/claude-code-approve-test"
		srv.cimdHTTPClient = newMockCIMDHTTPClient(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body: io.NopCloser(strings.NewReader(`{
					"client_id": "https://claude.ai/oauth/claude-code-approve-test",
					"client_name": "Claude Code",
					"redirect_uris": ["http://localhost/callback", "http://127.0.0.1/callback"]
				}`)),
				Header: http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		})

		sessionToken, err := srv.createSessionToken("user-1", "user1@example.com", "sec-1", time.Hour)
		require.NoError(t, err)

		mockS.On("GetUser", mock.Anything, "user-1").Return(types.User{
			ID:            "user-1",
			Email:         "user1@example.com",
			SessionSecret: "sec-1",
			Sites:         []types.UserSite{{ID: "site1", Name: "Home"}},
		}, nil).Once()
		mockS.On("GetSite", mock.Anything, "site1").Return(types.Site{
			ID:          "site1",
			Permissions: []types.SitePermissions{{UserID: "user-1"}},
		}, nil).Once()

		codeChallenge := computePKCES256Challenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-valid-pkce-verifier")
		mockS.On("AddUserApp", mock.Anything, "user-1", mock.MatchedBy(func(app types.UserApp) bool {
			return app.Name == "Claude Code" &&
				app.ClientDomain == "claude.ai" &&
				app.Type == types.AppTypeOAuth &&
				app.SiteID == "site1" &&
				app.PendingCodeHash != "" &&
				app.CodeChallenge == codeChallenge &&
				app.RedirectURI == "http://localhost:56498/callback"
		})).Return(nil).Once()

		approvePayload, err := json.Marshal(map[string]string{
			"siteID":              "site1",
			"clientID":            cimdURL,
			"redirectURI":         "http://localhost:56498/callback",
			"responseType":        "code",
			"codeChallenge":       codeChallenge,
			"codeChallengeMethod": "S256",
			"state":               "loopback-state",
		})
		require.NoError(t, err)

		reqApprove := httptest.NewRequest(http.MethodPost, "/api/oauth/approve", bytes.NewReader(approvePayload))
		reqApprove.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		wApprove := httptest.NewRecorder()
		handler.ServeHTTP(wApprove, reqApprove)
		require.Equal(t, http.StatusOK, wApprove.Code)

		var approveRes struct {
			RedirectURL string `json:"redirectURL"`
		}
		require.NoError(t, json.NewDecoder(wApprove.Body).Decode(&approveRes))
		parsedRedirect, err := url.Parse(approveRes.RedirectURL)
		require.NoError(t, err)
		assert.Equal(t, "http", parsedRedirect.Scheme)
		assert.Equal(t, "localhost:56498", parsedRedirect.Host)
		assert.Equal(t, "/callback", parsedRedirect.Path)
		assert.Equal(t, "loopback-state", parsedRedirect.Query().Get("state"))
		mockS.AssertExpectations(t)
	})

	t.Run("RejectsMultiSiteAdminWithoutDirectSitePermission", func(t *testing.T) {
		mockS := &mockStorage{}
		srv := newTestAppsServer(mockS, now)
		srv.adminEmails = []string{"admin@example.com"}
		handler := srv.setupHandler()

		clientID, err := srv.encryptAppPayload(oauthClientIDPrefix, oauthClientData{
			Name:         "Claude",
			RedirectURIs: []string{"https://claude.ai/api/mcp/auth_callback"},
			CreatedAt:    now.Unix(),
		})
		require.NoError(t, err)

		sessionToken, err := srv.createSessionToken("admin-1", "admin@example.com", "sec-admin", time.Hour)
		require.NoError(t, err)

		mockS.On("GetUser", mock.Anything, "admin-1").Return(types.User{
			ID:            "admin-1",
			Email:         "admin@example.com",
			SessionSecret: "sec-admin",
			Sites:         []types.UserSite{{ID: "fake-admin-site", Name: "Admin Home"}},
		}, nil).Once()
		mockS.On("GetSite", mock.Anything, "fake-customer-site").Return(types.Site{
			ID:          "fake-customer-site",
			Permissions: []types.SitePermissions{{UserID: "customer-1"}},
		}, nil).Once()

		codeChallenge := computePKCES256Challenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-valid-pkce-verifier")
		approvePayload, err := json.Marshal(map[string]string{
			"siteID":              "fake-customer-site",
			"clientID":            clientID,
			"redirectURI":         "https://claude.ai/api/mcp/auth_callback",
			"responseType":        "code",
			"codeChallenge":       codeChallenge,
			"codeChallengeMethod": "S256",
		})
		require.NoError(t, err)

		reqApprove := httptest.NewRequest(http.MethodPost, "/api/oauth/approve", bytes.NewReader(approvePayload))
		reqApprove.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		wApprove := httptest.NewRecorder()
		handler.ServeHTTP(wApprove, reqApprove)
		assert.Equal(t, http.StatusForbidden, wApprove.Code)
		mockS.AssertExpectations(t)
	})

	t.Run("RejectsForeignResourceParameter", func(t *testing.T) {
		mockS := &mockStorage{}
		srv := newTestAppsServer(mockS, now)
		handler := srv.setupHandler()

		clientID, err := srv.encryptAppPayload(oauthClientIDPrefix, oauthClientData{
			Name:         "Claude",
			RedirectURIs: []string{"https://claude.ai/api/mcp/auth_callback"},
			CreatedAt:    now.Unix(),
		})
		require.NoError(t, err)

		sessionToken, err := srv.createSessionToken("user-1", "user1@example.com", "sec-1", time.Hour)
		require.NoError(t, err)

		mockS.On("GetUser", mock.Anything, "user-1").Return(types.User{
			ID:            "user-1",
			Email:         "user1@example.com",
			SessionSecret: "sec-1",
			Sites:         []types.UserSite{{ID: "site1", Name: "Home"}},
		}, nil).Once()
		mockS.On("GetSite", mock.Anything, "site1").Return(types.Site{
			ID:          "site1",
			Permissions: []types.SitePermissions{{UserID: "user-1"}},
		}, nil).Once()

		codeChallenge := computePKCES256Challenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-valid-pkce-verifier")
		approvePayload, err := json.Marshal(map[string]string{
			"siteID":              "site1",
			"clientID":            clientID,
			"redirectURI":         "https://claude.ai/api/mcp/auth_callback",
			"responseType":        "code",
			"codeChallenge":       codeChallenge,
			"codeChallengeMethod": "S256",
			"resource":            "https://foreign.example.net/mcp",
		})
		require.NoError(t, err)

		reqApprove := httptest.NewRequest(http.MethodPost, "/api/oauth/approve", bytes.NewReader(approvePayload))
		reqApprove.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		wApprove := httptest.NewRecorder()
		handler.ServeHTTP(wApprove, reqApprove)
		assert.Equal(t, http.StatusBadRequest, wApprove.Code)
		assert.Contains(t, wApprove.Body.String(), "resource does not match")
	})

	t.Run("CIMDConsentFlowSuppressesWarningsAndWarnsOnUnauthorizedRedirect", func(t *testing.T) {
		mockS := &mockStorage{}
		srv := newTestAppsServer(mockS, now)
		handler := srv.setupHandler()

		cimdURL := "https://auth.vendor.example.com/oauth/approve-client.json"
		srv.cimdHTTPClient = newMockCIMDHTTPClient(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body: io.NopCloser(strings.NewReader(`{
					"client_id": "https://auth.vendor.example.com/oauth/approve-client.json",
					"client_name": "Vendor MCP",
					"redirect_uris": [
						"https://app.vendor.example.com/oauth/callback",
						"https://localhost:8443/callback"
					]
				}`)),
				Header: http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		})

		sessionToken, err := srv.createSessionToken("user-1", "user1@example.com", "sec-1", time.Hour)
		require.NoError(t, err)

		mockS.On("GetUser", mock.Anything, "user-1").Return(types.User{
			ID:            "user-1",
			Email:         "user1@example.com",
			SessionSecret: "sec-1",
			Sites:         []types.UserSite{{ID: "site1", Name: "Home"}},
		}, nil).Times(4)
		mockS.On("GetSite", mock.Anything, "site1").Return(types.Site{
			ID:          "site1",
			Permissions: []types.SitePermissions{{UserID: "user-1"}},
		}, nil).Times(4)

		codeChallenge := computePKCES256Challenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-valid-pkce-verifier")
		mockS.On("AddUserApp", mock.Anything, "user-1", mock.Anything).Return(nil).Twice()

		// 1. Consent flow for verified cross-origin HTTPS redirect_uri emits zero WARN logs across client + approve
		var crossLogBuf bytes.Buffer
		crossLogger := slog.New(slog.NewJSONHandler(&crossLogBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

		qClient := url.Values{
			"client_id":             {cimdURL},
			"redirect_uri":          {"https://app.vendor.example.com/oauth/callback"},
			"response_type":         {"code"},
			"code_challenge":        {codeChallenge},
			"code_challenge_method": {"S256"},
		}
		reqInfo := httptest.NewRequest(http.MethodGet, "/api/oauth/client?"+qClient.Encode(), nil)
		reqInfo = reqInfo.WithContext(log.With(reqInfo.Context(), crossLogger))
		reqInfo.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		wInfo := httptest.NewRecorder()
		handler.ServeHTTP(wInfo, reqInfo)
		require.Equal(t, http.StatusOK, wInfo.Code)

		approveCrossPayload, err := json.Marshal(map[string]string{
			"siteID":              "site1",
			"clientID":            cimdURL,
			"redirectURI":         "https://app.vendor.example.com/oauth/callback",
			"responseType":        "code",
			"codeChallenge":       codeChallenge,
			"codeChallengeMethod": "S256",
			"state":               "cross-state",
		})
		require.NoError(t, err)
		reqApproveCross := httptest.NewRequest(http.MethodPost, "/api/oauth/approve", bytes.NewReader(approveCrossPayload))
		reqApproveCross = reqApproveCross.WithContext(log.With(reqApproveCross.Context(), crossLogger))
		reqApproveCross.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		wApproveCross := httptest.NewRecorder()
		handler.ServeHTTP(wApproveCross, reqApproveCross)
		require.Equal(t, http.StatusOK, wApproveCross.Code)
		assert.NotContains(t, crossLogBuf.String(), `"level":"WARN"`)

		// 2. Approve with HTTPS loopback redirect_uri emits zero WARN logs and no origin-mismatch debug log
		var loopbackLogBuf bytes.Buffer
		loopbackLogger := slog.New(slog.NewJSONHandler(&loopbackLogBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		approveLoopbackPayload, err := json.Marshal(map[string]string{
			"siteID":              "site1",
			"clientID":            cimdURL,
			"redirectURI":         "https://localhost:8443/callback",
			"responseType":        "code",
			"codeChallenge":       codeChallenge,
			"codeChallengeMethod": "S256",
			"state":               "https-loopback-state",
		})
		require.NoError(t, err)
		reqApproveLoopback := httptest.NewRequest(http.MethodPost, "/api/oauth/approve", bytes.NewReader(approveLoopbackPayload))
		reqApproveLoopback = reqApproveLoopback.WithContext(log.With(reqApproveLoopback.Context(), loopbackLogger))
		reqApproveLoopback.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		wApproveLoopback := httptest.NewRecorder()
		handler.ServeHTTP(wApproveLoopback, reqApproveLoopback)
		require.Equal(t, http.StatusOK, wApproveLoopback.Code)
		assert.NotContains(t, loopbackLogBuf.String(), `"level":"WARN"`)
		assert.NotContains(t, loopbackLogBuf.String(), "oauth cimd redirect_uri origin differs from client domain")

		// 3. Approve with unauthorized redirect_uri returns 400 and logs WARN
		var unauthLogBuf bytes.Buffer
		unauthLogger := slog.New(slog.NewJSONHandler(&unauthLogBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		approveUnauthPayload, err := json.Marshal(map[string]string{
			"siteID":              "site1",
			"clientID":            cimdURL,
			"redirectURI":         "https://evil.example.com/callback",
			"responseType":        "code",
			"codeChallenge":       codeChallenge,
			"codeChallengeMethod": "S256",
		})
		require.NoError(t, err)
		reqApproveUnauth := httptest.NewRequest(http.MethodPost, "/api/oauth/approve", bytes.NewReader(approveUnauthPayload))
		reqApproveUnauth = reqApproveUnauth.WithContext(log.With(reqApproveUnauth.Context(), unauthLogger))
		reqApproveUnauth.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		wApproveUnauth := httptest.NewRecorder()
		handler.ServeHTTP(wApproveUnauth, reqApproveUnauth)
		assert.Equal(t, http.StatusBadRequest, wApproveUnauth.Code)
		assert.Contains(t, unauthLogBuf.String(), `"level":"WARN"`)
		assert.Contains(t, unauthLogBuf.String(), "oauth approve rejected")

		mockS.AssertExpectations(t)
	})
}

func TestHandleOAuthToken(t *testing.T) {
	now := time.Date(2026, 10, 19, 12, 0, 0, 0, time.UTC)
	codeVerifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-valid-pkce-verifier"
	codeChallenge := computePKCES256Challenge(codeVerifier)

	t.Run("ExchangesCodeAndRevokesOnReplay", func(t *testing.T) {
		mockS := &mockStorage{}
		srv := newTestAppsServer(mockS, now)
		handler := srv.setupHandler()

		clientID, err := srv.encryptAppPayload(oauthClientIDPrefix, oauthClientData{
			Name:         "Claude",
			RedirectURIs: []string{"https://claude.ai/api/mcp/auth_callback"},
			CreatedAt:    now.Unix(),
		})
		require.NoError(t, err)

		rawSecret := "secret-12345"
		authCode, err := srv.encryptAppPayload(oauthCodePrefix, oauthCodeData{
			UserID:    "user-1",
			SiteID:    "site1",
			AppID:     "app-oauth-1",
			Secret:    rawSecret,
			ExpiresAt: now.Add(oauthCodeDuration).Unix(),
		})
		require.NoError(t, err)

		pendingApp := types.UserApp{
			ID:               "app-oauth-1",
			Name:             "Claude",
			Type:             types.AppTypeOAuth,
			SiteID:           "site1",
			TSCreated:        now,
			PendingCodeHash:  computePendingCodeHash(rawSecret, clientID),
			PendingExpiresAt: now.Add(oauthCodeDuration),
			CodeChallenge:    codeChallenge,
			RedirectURI:      "https://claude.ai/api/mcp/auth_callback",
		}

		storedUser := types.User{
			ID:    "user-1",
			Email: "user1@example.com",
			Sites: []types.UserSite{{ID: "site1", Name: "Home"}},
			Apps:  []types.UserApp{pendingApp},
		}

		expectedHash := pendingApp.PendingCodeHash
		mockS.On("GetUser", mock.Anything, "user-1").Return(storedUser, nil).Once()
		mockS.On("ReplaceUserApp", mock.Anything, "user-1", mock.MatchedBy(func(app types.UserApp) bool {
			return app.ID == "app-oauth-1" &&
				app.Name == "Claude" &&
				app.Type == types.AppTypeOAuth &&
				app.SiteID == "site1" &&
				app.TokenHash != "" &&
				app.PendingCodeHash == "" &&
				app.PendingExpiresAt.IsZero() &&
				app.CodeChallenge == "" &&
				app.RedirectURI == ""
		}), storage.ReplaceUserAppOptions{
			ExpectedPendingCodeHash: &expectedHash,
		}).Run(func(args mock.Arguments) {
			storedUser.Apps[0] = args.Get(2).(types.UserApp)
		}).Return(nil).Once()

		tokenForm := url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {authCode},
			"code_verifier": {codeVerifier},
			"redirect_uri":  {"https://claude.ai/api/mcp/auth_callback"},
			"client_id":     {clientID},
		}
		reqToken := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokenForm.Encode()))
		reqToken.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		wToken := httptest.NewRecorder()
		handler.ServeHTTP(wToken, reqToken)
		require.Equal(t, http.StatusOK, wToken.Code)

		var tokenRes struct {
			AccessToken string `json:"access_token"`
			TokenType   string `json:"token_type"`
		}
		require.NoError(t, json.NewDecoder(wToken.Body).Decode(&tokenRes))
		assert.Equal(t, "Bearer", tokenRes.TokenType)
		assert.True(t, strings.HasPrefix(tokenRes.AccessToken, appTokenPrefix))

		tokenData, err := srv.verifyAppToken(tokenRes.AccessToken)
		require.NoError(t, err)
		assert.Equal(t, storedUser.Apps[0].TokenHash, sha256Hex(tokenData.Secret))

		// Replaying the same authorization code within its validity window fails and revokes the app via RemoveUserApp
		mockS.On("GetUser", mock.Anything, "user-1").Return(storedUser, nil).Once()
		mockS.On("RemoveUserApp", mock.Anything, "user-1", "site1", "app-oauth-1").Return(nil).Once()

		reqReplay := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokenForm.Encode()))
		reqReplay.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		wReplay := httptest.NewRecorder()
		handler.ServeHTTP(wReplay, reqReplay)
		assert.Equal(t, http.StatusBadRequest, wReplay.Code)
		mockS.AssertExpectations(t)
	})

	t.Run("CleansUpAppOnValidationFailure", func(t *testing.T) {
		mockS := &mockStorage{}
		srv := newTestAppsServer(mockS, now)
		handler := srv.setupHandler()

		authCode, err := srv.encryptAppPayload(oauthCodePrefix, oauthCodeData{
			UserID:    "user-1",
			SiteID:    "site1",
			AppID:     "app-broken-1",
			Secret:    "secret-abc",
			ExpiresAt: now.Add(oauthCodeDuration).Unix(),
		})
		require.NoError(t, err)

		// Missing client_id triggers early validation failure and removes the unexpired pending app
		mockS.On("GetUser", mock.Anything, "user-1").Return(types.User{
			ID: "user-1",
			Apps: []types.UserApp{
				{
					ID:               "app-broken-1",
					Name:             "Claude",
					Type:             types.AppTypeOAuth,
					SiteID:           "site1",
					PendingCodeHash:  "pending-hash",
					PendingExpiresAt: now.Add(oauthCodeDuration),
				},
			},
		}, nil).Once()
		mockS.On("RemoveUserApp", mock.Anything, "user-1", "site1", "app-broken-1").Return(nil).Once()

		tokenForm := url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {authCode},
			"code_verifier": {codeVerifier},
			"redirect_uri":  {"https://claude.ai/api/mcp/auth_callback"},
		}
		reqToken := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokenForm.Encode()))
		reqToken.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		wToken := httptest.NewRecorder()
		handler.ServeHTTP(wToken, reqToken)
		assert.Equal(t, http.StatusBadRequest, wToken.Code)
		mockS.AssertExpectations(t)
	})

	t.Run("ExpiredHistoricalCodeDoesNotRevokeActiveApp", func(t *testing.T) {
		mockS := &mockStorage{}
		srv := newTestAppsServer(mockS, now)
		handler := srv.setupHandler()

		clientID, err := srv.encryptAppPayload(oauthClientIDPrefix, oauthClientData{
			Name:         "Claude",
			RedirectURIs: []string{"https://claude.ai/api/mcp/auth_callback"},
			CreatedAt:    now.Add(-24 * time.Hour).Unix(),
		})
		require.NoError(t, err)

		expiredCode, err := srv.encryptAppPayload(oauthCodePrefix, oauthCodeData{
			UserID:    "user-1",
			SiteID:    "site1",
			AppID:     "app-active-1",
			Secret:    "old-secret",
			ExpiresAt: now.Add(-time.Hour).Unix(),
		})
		require.NoError(t, err)

		// Early validation failure with an expired code must NOT call RemoveUserApp
		badForm := url.Values{
			"grant_type": {"invalid"},
			"code":       {expiredCode},
		}
		reqBad := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(badForm.Encode()))
		reqBad.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		wBad := httptest.NewRecorder()
		handler.ServeHTTP(wBad, reqBad)
		assert.Equal(t, http.StatusBadRequest, wBad.Code)

		// Replay of an expired historical code against an already-redeemed app must NOT call RemoveUserApp
		mockS.On("GetUser", mock.Anything, "user-1").Return(types.User{
			ID: "user-1",
			Apps: []types.UserApp{
				{
					ID:        "app-active-1",
					Name:      "Claude",
					Type:      types.AppTypeOAuth,
					SiteID:    "site1",
					TSCreated: now.Add(-time.Hour),
				},
			},
		}, nil).Once()

		validForm := url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {expiredCode},
			"code_verifier": {codeVerifier},
			"redirect_uri":  {"https://claude.ai/api/mcp/auth_callback"},
			"client_id":     {clientID},
		}
		reqReplay := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(validForm.Encode()))
		reqReplay.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		wReplay := httptest.NewRecorder()
		handler.ServeHTTP(wReplay, reqReplay)
		assert.Equal(t, http.StatusBadRequest, wReplay.Code)
		mockS.AssertExpectations(t)
	})

	t.Run("RejectsDifferentClientIDWithSameName", func(t *testing.T) {
		mockS := &mockStorage{}
		srv := newTestAppsServer(mockS, now)
		handler := srv.setupHandler()

		clientID1, err := srv.encryptAppPayload(oauthClientIDPrefix, oauthClientData{
			Name:         "Claude",
			RedirectURIs: []string{"https://claude.ai/api/mcp/auth_callback"},
			CreatedAt:    now.Unix(),
		})
		require.NoError(t, err)
		clientID2, err := srv.encryptAppPayload(oauthClientIDPrefix, oauthClientData{
			Name:         "Claude",
			RedirectURIs: []string{"https://claude.ai/api/mcp/auth_callback"},
			CreatedAt:    now.Unix() + 1,
		})
		require.NoError(t, err)

		rawSecret := "secret-12345"
		authCode, err := srv.encryptAppPayload(oauthCodePrefix, oauthCodeData{
			UserID:    "user-1",
			SiteID:    "site1",
			AppID:     "app-oauth-1",
			Secret:    rawSecret,
			ExpiresAt: now.Add(oauthCodeDuration).Unix(),
		})
		require.NoError(t, err)

		mockS.On("GetUser", mock.Anything, "user-1").Return(types.User{
			ID: "user-1",
			Apps: []types.UserApp{
				{
					ID:               "app-oauth-1",
					Name:             "Claude",
					Type:             types.AppTypeOAuth,
					SiteID:           "site1",
					TSCreated:        now,
					PendingCodeHash:  computePendingCodeHash(rawSecret, clientID1),
					PendingExpiresAt: now.Add(oauthCodeDuration),
					CodeChallenge:    codeChallenge,
					RedirectURI:      "https://claude.ai/api/mcp/auth_callback",
				},
			},
		}, nil).Once()
		mockS.On("RemoveUserApp", mock.Anything, "user-1", "site1", "app-oauth-1").Return(nil).Once()

		tokenForm := url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {authCode},
			"code_verifier": {codeVerifier},
			"redirect_uri":  {"https://claude.ai/api/mcp/auth_callback"},
			"client_id":     {clientID2},
		}
		reqToken := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokenForm.Encode()))
		reqToken.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		wToken := httptest.NewRecorder()
		handler.ServeHTTP(wToken, reqToken)
		assert.Equal(t, http.StatusBadRequest, wToken.Code)
		mockS.AssertExpectations(t)
	})

	t.Run("ExchangesCIMDCodeWithoutOutboundFetchAndRevokesOnReplay", func(t *testing.T) {
		mockS := &mockStorage{}
		srv := newTestAppsServer(mockS, now)
		// Ensure /oauth/token never triggers an outbound HTTP request even for CIMD client_id URLs
		srv.cimdHTTPClient = newMockCIMDHTTPClient(func(r *http.Request) (*http.Response, error) {
			t.Fatalf("unexpected outbound HTTP request on /oauth/token: %s", r.URL.String())
			return nil, errors.New("unexpected request")
		})
		handler := srv.setupHandler()

		cimdURL := "https://claude.ai/oauth/client-metadata.json"
		rawSecret := "secret-cimd-123"
		authCode, err := srv.encryptAppPayload(oauthCodePrefix, oauthCodeData{
			UserID:    "user-1",
			SiteID:    "site1",
			AppID:     "app-cimd-1",
			Secret:    rawSecret,
			ExpiresAt: now.Add(oauthCodeDuration).Unix(),
		})
		require.NoError(t, err)

		pendingApp := types.UserApp{
			ID:               "app-cimd-1",
			Name:             "Claude",
			Type:             types.AppTypeOAuth,
			SiteID:           "site1",
			TSCreated:        now,
			PendingCodeHash:  computePendingCodeHash(rawSecret, cimdURL),
			PendingExpiresAt: now.Add(oauthCodeDuration),
			CodeChallenge:    codeChallenge,
			RedirectURI:      "https://claude.ai/api/mcp/auth_callback",
		}

		storedUser := types.User{
			ID:    "user-1",
			Email: "user1@example.com",
			Sites: []types.UserSite{{ID: "site1", Name: "Home"}},
			Apps:  []types.UserApp{pendingApp},
		}

		expectedHash := pendingApp.PendingCodeHash
		mockS.On("GetUser", mock.Anything, "user-1").Return(storedUser, nil).Once()
		mockS.On("ReplaceUserApp", mock.Anything, "user-1", mock.MatchedBy(func(app types.UserApp) bool {
			return app.ID == "app-cimd-1" &&
				app.Name == "Claude" &&
				app.TokenHash != "" &&
				app.PendingCodeHash == ""
		}), storage.ReplaceUserAppOptions{
			ExpectedPendingCodeHash: &expectedHash,
		}).Run(func(args mock.Arguments) {
			storedUser.Apps[0] = args.Get(2).(types.UserApp)
		}).Return(nil).Once()

		tokenForm := url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {authCode},
			"code_verifier": {codeVerifier},
			"redirect_uri":  {"https://claude.ai/api/mcp/auth_callback"},
			"client_id":     {cimdURL},
		}
		reqToken := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokenForm.Encode()))
		reqToken.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		wToken := httptest.NewRecorder()
		handler.ServeHTTP(wToken, reqToken)
		require.Equal(t, http.StatusOK, wToken.Code)

		var tokenRes struct {
			AccessToken string `json:"access_token"`
			TokenType   string `json:"token_type"`
		}
		require.NoError(t, json.NewDecoder(wToken.Body).Decode(&tokenRes))
		assert.Equal(t, "Bearer", tokenRes.TokenType)
		assert.True(t, strings.HasPrefix(tokenRes.AccessToken, appTokenPrefix))

		// Replay within validity window revokes the redeemed app without making an outbound fetch
		mockS.On("GetUser", mock.Anything, "user-1").Return(storedUser, nil).Once()
		mockS.On("RemoveUserApp", mock.Anything, "user-1", "site1", "app-cimd-1").Return(nil).Once()

		reqReplay := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokenForm.Encode()))
		reqReplay.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		wReplay := httptest.NewRecorder()
		handler.ServeHTTP(wReplay, reqReplay)
		assert.Equal(t, http.StatusBadRequest, wReplay.Code)
		mockS.AssertExpectations(t)
	})

	t.Run("ExchangesDCRCodeWithEphemeralLoopbackPortAndRejectsPortMismatch", func(t *testing.T) {
		mockS := &mockStorage{}
		srv := newTestAppsServer(mockS, now)
		handler := srv.setupHandler()

		clientID, err := srv.encryptAppPayload(oauthClientIDPrefix, oauthClientData{
			Name:         "CLI App",
			RedirectURIs: []string{"http://localhost/callback"},
			CreatedAt:    now.Unix(),
		})
		require.NoError(t, err)

		rawSecret := "secret-loopback-1"
		authCode, err := srv.encryptAppPayload(oauthCodePrefix, oauthCodeData{
			UserID:    "user-1",
			SiteID:    "site1",
			AppID:     "app-loopback-1",
			Secret:    rawSecret,
			ExpiresAt: now.Add(oauthCodeDuration).Unix(),
		})
		require.NoError(t, err)

		pendingApp := types.UserApp{
			ID:               "app-loopback-1",
			Name:             "CLI App",
			Type:             types.AppTypeOAuth,
			SiteID:           "site1",
			TSCreated:        now,
			PendingCodeHash:  computePendingCodeHash(rawSecret, clientID),
			PendingExpiresAt: now.Add(oauthCodeDuration),
			CodeChallenge:    codeChallenge,
			RedirectURI:      "http://localhost:56498/callback",
		}
		storedUser := types.User{
			ID:    "user-1",
			Email: "user1@example.com",
			Sites: []types.UserSite{{ID: "site1", Name: "Home"}},
			Apps:  []types.UserApp{pendingApp},
		}

		// Token request with wrong loopback port must fail even though DCR allows any loopback port
		mockS.On("GetUser", mock.Anything, "user-1").Return(storedUser, nil).Once()
		mockS.On("RemoveUserApp", mock.Anything, "user-1", "site1", "app-loopback-1").Return(nil).Once()

		mismatchForm := url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {authCode},
			"code_verifier": {codeVerifier},
			"redirect_uri":  {"http://localhost:12345/callback"},
			"client_id":     {clientID},
		}
		reqMismatch := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(mismatchForm.Encode()))
		reqMismatch.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		wMismatch := httptest.NewRecorder()
		handler.ServeHTTP(wMismatch, reqMismatch)
		assert.Equal(t, http.StatusBadRequest, wMismatch.Code)
		mockS.AssertExpectations(t)

		// Token request with the exact authorized loopback port succeeds
		expectedHash := pendingApp.PendingCodeHash
		mockS.On("GetUser", mock.Anything, "user-1").Return(storedUser, nil).Once()
		mockS.On("ReplaceUserApp", mock.Anything, "user-1", mock.MatchedBy(func(app types.UserApp) bool {
			return app.ID == "app-loopback-1" && app.TokenHash != "" && app.PendingCodeHash == ""
		}), storage.ReplaceUserAppOptions{
			ExpectedPendingCodeHash: &expectedHash,
		}).Return(nil).Once()

		validForm := url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {authCode},
			"code_verifier": {codeVerifier},
			"redirect_uri":  {"http://localhost:56498/callback"},
			"client_id":     {clientID},
		}
		reqValid := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(validForm.Encode()))
		reqValid.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		wValid := httptest.NewRecorder()
		handler.ServeHTTP(wValid, reqValid)
		require.Equal(t, http.StatusOK, wValid.Code)
		mockS.AssertExpectations(t)
	})

	t.Run("EarlyValidationFailureDoesNotDeleteRedeemedApp", func(t *testing.T) {
		mockS := &mockStorage{}
		srv := newTestAppsServer(mockS, now)
		handler := srv.setupHandler()

		authCode, err := srv.encryptAppPayload(oauthCodePrefix, oauthCodeData{
			UserID:    "user-1",
			SiteID:    "site1",
			AppID:     "app-active-1",
			Secret:    "secret-redeemed",
			ExpiresAt: now.Add(oauthCodeDuration).Unix(),
		})
		require.NoError(t, err)

		// App is already redeemed (PendingCodeHash == ""), so malformed grant_type must NOT delete it
		mockS.On("GetUser", mock.Anything, "user-1").Return(types.User{
			ID: "user-1",
			Apps: []types.UserApp{
				{
					ID:        "app-active-1",
					Name:      "Claude",
					Type:      types.AppTypeOAuth,
					SiteID:    "site1",
					TokenHash: "active-token-hash",
				},
			},
		}, nil).Once()

		badForm := url.Values{
			"grant_type": {"invalid"},
			"code":       {authCode},
		}
		reqBad := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(badForm.Encode()))
		reqBad.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		wBad := httptest.NewRecorder()
		handler.ServeHTTP(wBad, reqBad)
		assert.Equal(t, http.StatusBadRequest, wBad.Code)
		mockS.AssertExpectations(t)
	})

	t.Run("RevokesRedeemedAppOnReplayWithDifferentDCRClientID", func(t *testing.T) {
		mockS := &mockStorage{}
		srv := newTestAppsServer(mockS, now)
		handler := srv.setupHandler()

		attackerClientID, err := srv.encryptAppPayload(oauthClientIDPrefix, oauthClientData{
			Name:         "Attacker",
			RedirectURIs: []string{"https://attacker.example.com/cb"},
			CreatedAt:    now.Unix(),
		})
		require.NoError(t, err)

		stolenCode, err := srv.encryptAppPayload(oauthCodePrefix, oauthCodeData{
			UserID:    "user-1",
			SiteID:    "site1",
			AppID:     "app-redeemed-1",
			Secret:    "secret-stolen",
			ExpiresAt: now.Add(oauthCodeDuration).Unix(),
		})
		require.NoError(t, err)

		mockS.On("GetUser", mock.Anything, "user-1").Return(types.User{
			ID: "user-1",
			Apps: []types.UserApp{
				{
					ID:        "app-redeemed-1",
					Name:      "Claude",
					Type:      types.AppTypeOAuth,
					SiteID:    "site1",
					TokenHash: "active-token-hash",
				},
			},
		}, nil).Once()
		mockS.On("RemoveUserApp", mock.Anything, "user-1", "site1", "app-redeemed-1").Return(nil).Once()

		replayForm := url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {stolenCode},
			"code_verifier": {codeVerifier},
			"redirect_uri":  {"https://attacker.example.com/cb"},
			"client_id":     {attackerClientID},
		}
		reqReplay := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(replayForm.Encode()))
		reqReplay.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		wReplay := httptest.NewRecorder()
		handler.ServeHTTP(wReplay, reqReplay)
		assert.Equal(t, http.StatusBadRequest, wReplay.Code)
		mockS.AssertExpectations(t)
	})

	t.Run("RejectsDuplicateAndQueryFormParams", func(t *testing.T) {
		mockS := &mockStorage{}
		srv := newTestAppsServer(mockS, now)
		handler := srv.setupHandler()

		// Duplicate parameter in body rejected
		dupBody := "grant_type=authorization_code&client_id=https://a.example.com/c.json&client_id=https://b.example.com/c.json&code=abc&code_verifier=" + codeVerifier + "&redirect_uri=https://a.example.com/cb"
		reqDup := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(dupBody))
		reqDup.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		wDup := httptest.NewRecorder()
		handler.ServeHTTP(wDup, reqDup)
		assert.Equal(t, http.StatusBadRequest, wDup.Code)
		assert.Contains(t, wDup.Body.String(), "duplicate")

		// Query string parameters ignored when body omits grant_type
		reqQuery := httptest.NewRequest(http.MethodPost, "/oauth/token?grant_type=authorization_code", strings.NewReader("code=abc"))
		reqQuery.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		wQuery := httptest.NewRecorder()
		handler.ServeHTTP(wQuery, reqQuery)
		assert.Equal(t, http.StatusBadRequest, wQuery.Code)
		assert.Contains(t, wQuery.Body.String(), "unsupported_grant_type")

		// Foreign RFC 8707 resource returns 400 invalid_target
		foreignResForm := url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {"abc"},
			"code_verifier": {codeVerifier},
			"redirect_uri":  {"https://claude.ai/api/mcp/auth_callback"},
			"client_id":     {"https://claude.ai/oauth/client-metadata.json"},
			"resource":      {"https://foreign.example.net/mcp"},
		}
		reqForeignRes := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(foreignResForm.Encode()))
		reqForeignRes.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		wForeignRes := httptest.NewRecorder()
		handler.ServeHTTP(wForeignRes, reqForeignRes)
		assert.Equal(t, http.StatusBadRequest, wForeignRes.Code)
		assert.Contains(t, wForeignRes.Body.String(), "invalid_target")

		// Method not allowed on GET /oauth/token
		reqGet := httptest.NewRequest(http.MethodGet, "/oauth/token", nil)
		wGet := httptest.NewRecorder()
		handler.ServeHTTP(wGet, reqGet)
		assert.Equal(t, http.StatusMethodNotAllowed, wGet.Code)
		assert.Equal(t, "POST, OPTIONS", wGet.Header().Get("Allow"))
	})

	t.Run("ContentTypeParsingAndBoundedAllocations", func(t *testing.T) {
		mockS := &mockStorage{}
		srv := newTestAppsServer(mockS, now)
		handler := srv.setupHandler()

		t.Run("AcceptsJSONWithCharset", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(`{"grant_type":"invalid"}`))
			req.Header.Set("Content-Type", "application/json; charset=utf-8")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "unsupported_grant_type")
		})

		t.Run("AcceptsCaseInsensitiveJSON", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(`{"grant_type":"invalid"}`))
			req.Header.Set("Content-Type", "Application/JSON")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "unsupported_grant_type")
		})

		t.Run("AcceptsFormEncodedWithCharset", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader("grant_type=invalid"))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "unsupported_grant_type")
		})

		t.Run("EmptyContentTypeFallsThroughToFormParsing", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader("grant_type=invalid"))
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "unsupported_grant_type")
		})

		t.Run("RejectsMalformedAndUnsupportedContentType", func(t *testing.T) {
			reqMalformed := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader("grant_type=invalid"))
			reqMalformed.Header.Set("Content-Type", "not-a-media-type")
			wMalformed := httptest.NewRecorder()
			handler.ServeHTTP(wMalformed, reqMalformed)
			assert.Equal(t, http.StatusBadRequest, wMalformed.Code)
			assert.Contains(t, wMalformed.Body.String(), "unsupported Content-Type")

			reqPlain := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader("grant_type=invalid"))
			reqPlain.Header.Set("Content-Type", "text/plain; charset=utf-8")
			wPlain := httptest.NewRecorder()
			handler.ServeHTTP(wPlain, reqPlain)
			assert.Equal(t, http.StatusBadRequest, wPlain.Code)
			assert.Contains(t, wPlain.Body.String(), "unsupported Content-Type")
		})

		t.Run("BoundedAllocationsOn512KiBContinuationParams", func(t *testing.T) {
			var b strings.Builder
			b.WriteString("application/json")
			for i := 0; b.Len() < 512*1024; i++ {
				b.WriteString(";k" + strconv.Itoa(i) + "*=1")
			}

			req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader("{"))
			req.Header.Set("Content-Type", b.String())
			w := httptest.NewRecorder()

			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			handler.ServeHTTP(w, req)
			runtime.ReadMemStats(&after)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "invalid JSON body")
			assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(1024*1024))
		})
	})
}
