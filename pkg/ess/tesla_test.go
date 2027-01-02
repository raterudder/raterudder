package ess

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/common"
	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func generateTestECDSAKeyPEM(t *testing.T) string {
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	derBytes, err := x509.MarshalECPrivateKey(privateKey)
	require.NoError(t, err)

	pemBlock := &pem.Block{
		Type:  "EC PRIVATE KEY",
		Bytes: derBytes,
	}

	return string(pem.EncodeToMemory(pemBlock))
}

//nolint:errcheck // mock HTTP test server responses
func TestTesla(t *testing.T) {
	keyPEM := generateTestECDSAKeyPEM(t)
	pubPEM, err := publicKeyPEMFromPrivate(keyPEM)
	require.NoError(t, err)

	teslaMap := func(ts *httptest.Server) *Map {
		m := NewMap()
		m.baseTesla = &baseTesla{
			clientID:     "test-client",
			clientSecret: "test-secret",
			keyPEM:       keyPEM,
			pubPEM:       pubPEM,
			baseURLs:     map[string]string{"NA": ts.URL + "/"},
			tokenURL:     ts.URL + "/oauth2/v3/token",
			authURL:      ts.URL + "/oauth2/v3/authorize",
			client:       http.DefaultClient,
		}
		return m
	}

	req := httptest.NewRequest("GET", "http://test.com", nil)
	ctx := common.CtxFromRequest(req)

	t.Run("RegisterTesla", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/oauth2/v3/token":
				err := r.ParseForm()
				require.NoError(t, err)
				assert.Equal(t, "client_credentials", r.FormValue("grant_type"))
				assert.Equal(t, "test-secret", r.FormValue("client_secret"))
				json.NewEncoder(w).Encode(map[string]any{
					"access_token": "partner-mock-access",
					"expires_in":   3600,
				})
			case "/api/1/partner_accounts":
				assert.Equal(t, "Bearer partner-mock-access", r.Header.Get("Authorization"))
				w.WriteHeader(http.StatusOK)
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{"registered": true},
				})
			default:
				t.Logf("Unexpected request: %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		err := teslaMap(ts).RegisterTesla(ctx, "test.com")
		require.NoError(t, err)
	})

	t.Run("Authenticate", func(t *testing.T) {
		t.Run("Default fallback when no serial number provided", func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/oauth2/v3/token":
					err := r.ParseForm()
					require.NoError(t, err)
					if assert.Equal(t, "NA_test-code", r.FormValue("code")) {
						json.NewEncoder(w).Encode(map[string]any{
							"access_token":  "mock-access",
							"refresh_token": "mock-refresh",
							"expires_in":    3600,
						})
					}
				case "/api/1/products":
					json.NewEncoder(w).Encode(map[string]any{
						"response": []map[string]any{
							{"energy_site_id": 5678, "device_type": "energy", "resource_type": "wall_connector", "id": "wall-connector-5678"},
							{"energy_site_id": 1234, "device_type": "energy", "resource_type": "battery", "id": "battery-1234"},
						},
					})
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"backup_reserve_percent": 20.0,
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"percentage_charged": 55.4,
						},
					})
				default:
					t.Logf("Unexpected request: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)

			creds := types.Credentials{
				Tesla: &types.TeslaCredentials{AuthCode: "NA_test-code"},
			}
			updatedCreds, changed, err := sys.Authenticate(ctx, creds)
			require.NoError(t, err)
			if assert.True(t, changed) {
				assert.Equal(t, "mock-access", updatedCreds.Tesla.AccessToken)
				assert.NotEmpty(t, updatedCreds.Tesla.Expiry)
				assert.Empty(t, updatedCreds.Tesla.AuthCode)
				assert.EqualValues(t, 1234, updatedCreds.Tesla.EnergySiteID)
			}
		})

		t.Run("Match site via serial number", func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/oauth2/v3/token":
					json.NewEncoder(w).Encode(map[string]any{
						"access_token":  "mock-access",
						"refresh_token": "mock-refresh",
						"expires_in":    3600,
					})
				case "/api/1/products":
					json.NewEncoder(w).Encode(map[string]any{
						"response": []map[string]any{
							{"energy_site_id": 1234, "device_type": "energy", "resource_type": "battery", "gateway_id": "Part123_SerialXYZ"},
							{"energy_site_id": 5678, "device_type": "energy", "resource_type": "battery", "gateway_id": "Part456_SerialABC"},
						},
					})
				case "/api/1/energy_sites/5678/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"backup_reserve_percent": 20.0,
							"components": map[string]any{
								"gateways": []map[string]any{
									{"serial_number": "SerialABC"},
								},
							},
						},
					})
				case "/api/1/energy_sites/5678/live_status":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"percentage_charged": 55.4,
						},
					})
				default:
					t.Logf("Unexpected request: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)

			creds := types.Credentials{
				Tesla: &types.TeslaCredentials{
					AuthCode:     "NA_test-code",
					SerialNumber: "serialabc", // test case-insensitive match
				},
			}
			updatedCreds, changed, err := sys.Authenticate(ctx, creds)
			require.NoError(t, err)
			if assert.True(t, changed) {
				assert.EqualValues(t, 5678, updatedCreds.Tesla.EnergySiteID)
			}
		})

		t.Run("Fail when serial number doesn't match", func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/oauth2/v3/token":
					json.NewEncoder(w).Encode(map[string]any{
						"access_token":  "mock-access",
						"refresh_token": "mock-refresh",
						"expires_in":    3600,
					})
				case "/api/1/products":
					json.NewEncoder(w).Encode(map[string]any{
						"response": []map[string]any{
							{"energy_site_id": 1234, "device_type": "energy", "resource_type": "battery", "gateway_id": "Part123_SerialXYZ"},
						},
					})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)

			creds := types.Credentials{
				Tesla: &types.TeslaCredentials{
					AuthCode:     "NA_test-code",
					SerialNumber: "non-existent-serial",
				},
			}
			_, _, err = sys.Authenticate(ctx, creds)
			assert.Error(t, err)
			assert.ErrorContains(t, err, "no energy site found matching serial number")
		})

		t.Run("Fail when live_status returns empty string response", func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"backup_reserve_percent": 20.0,
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					// Tesla returning empty string for response field
					w.Header().Set("Content-Type", "application/json")
					w.Write([]byte(`{"response":""}`))
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)
			teslaSys := sys.(*Tesla)
			teslaSys.retryDelay1 = time.Millisecond
			teslaSys.retryDelay2 = time.Millisecond

			creds := types.Credentials{
				Tesla: &types.TeslaCredentials{
					AccessToken:  "mock-token",
					EnergySiteID: 1234,
					Region:       "NA",
					Expiry:       time.Now().Add(time.Hour),
				},
			}
			_, _, err = sys.Authenticate(ctx, creds)
			assert.Error(t, err)
			assert.ErrorContains(t, err, "credential validation failed")
			assert.ErrorIs(t, err, errTeslaEmptyResponse)
		})

		t.Run("Fail when live_status fails with server error", func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"backup_reserve_percent": 20.0,
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					w.WriteHeader(http.StatusInternalServerError)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)

			creds := types.Credentials{
				Tesla: &types.TeslaCredentials{
					AccessToken:  "mock-token",
					EnergySiteID: 1234,
					Region:       "NA",
					Expiry:       time.Now().Add(time.Hour),
				},
			}
			_, _, err = sys.Authenticate(ctx, creds)
			assert.Error(t, err)
			assert.ErrorContains(t, err, "credential validation failed")
		})

		t.Run("Concurrent callers with single-use expired refresh token refresh once and share rotated credentials", func(t *testing.T) {
			var refreshCalls atomic.Int32
			var tokenMu sync.Mutex
			redeemed := make(map[string]bool)

			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/oauth2/v3/token":
					require.NoError(t, r.ParseForm())
					assert.Equal(t, "refresh_token", r.FormValue("grant_type"))
					rt := r.FormValue("refresh_token")

					tokenMu.Lock()
					alreadyUsed := redeemed[rt]
					if !alreadyUsed {
						redeemed[rt] = true
					}
					tokenMu.Unlock()

					refreshCalls.Add(1)
					if alreadyUsed || rt != "single-use-refresh-1" {
						w.WriteHeader(http.StatusUnauthorized)
						_ = json.NewEncoder(w).Encode(map[string]any{
							"error":             "login_required",
							"error_description": "The refresh_token is invalid",
						})
						return
					}

					time.Sleep(25 * time.Millisecond)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"access_token":  "rotated-access-2",
						"refresh_token": "single-use-refresh-2",
						"expires_in":    28800,
					})
				case "/api/1/energy_sites/1234/site_info":
					if r.Header.Get("Authorization") != "Bearer rotated-access-2" {
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{"backup_reserve_percent": 20.0},
					})
				case "/api/1/energy_sites/1234/live_status":
					if r.Header.Get("Authorization") != "Bearer rotated-access-2" {
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{"percentage_charged": 62.5},
					})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "concurrent-refresh-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)
			fixedNow := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
			sys.(*Tesla).nowFunc = func() time.Time { return fixedNow }

			const callers = 5
			start := make(chan struct{})
			type authRes struct {
				creds   types.Credentials
				changed bool
				err     error
			}
			results := make([]authRes, callers)
			var wg sync.WaitGroup
			for i := range callers {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					<-start
					stale := types.Credentials{
						Tesla: &types.TeslaCredentials{
							Region:       "NA",
							AccessToken:  "expired-access-1",
							RefreshToken: "single-use-refresh-1",
							Expiry:       fixedNow.Add(-time.Minute),
							EnergySiteID: 1234,
						},
					}
					c, ch, aErr := sys.Authenticate(ctx, stale)
					results[idx] = authRes{creds: c, changed: ch, err: aErr}
				}(i)
			}
			close(start)
			wg.Wait()

			assert.Equal(t, int32(1), refreshCalls.Load(), "single-use refresh token must only be redeemed once")
			expectedExpiry := fixedNow.Add(28800 * time.Second)
			for i, res := range results {
				require.NoError(t, res.err, "caller %d failed", i)
				assert.True(t, res.changed, "caller %d should report changed credentials", i)
				require.NotNil(t, res.creds.Tesla)
				assert.Equal(t, "rotated-access-2", res.creds.Tesla.AccessToken)
				assert.Equal(t, "single-use-refresh-2", res.creds.Tesla.RefreshToken)
				assert.True(t, expectedExpiry.Equal(res.creds.Tesla.Expiry))
			}

			// A late caller still presenting the already-redeemed refresh token also reuses the rotated credentials without hitting /token
			lateCreds, lateChanged, err := sys.Authenticate(ctx, types.Credentials{
				Tesla: &types.TeslaCredentials{
					Region:       "NA",
					AccessToken:  "expired-access-1",
					RefreshToken: "single-use-refresh-1",
					Expiry:       fixedNow.Add(-time.Minute),
					EnergySiteID: 1234,
				},
			})
			require.NoError(t, err)
			assert.True(t, lateChanged)
			assert.Equal(t, int32(1), refreshCalls.Load())
			assert.Equal(t, "rotated-access-2", lateCreds.Tesla.AccessToken)
			assert.Equal(t, "single-use-refresh-2", lateCreds.Tesla.RefreshToken)
		})

		t.Run("Concurrent callers with revoked non-expired access token refresh once on 401 and reuse rotated token", func(t *testing.T) {
			var refreshCalls atomic.Int32
			var tokenMu sync.Mutex
			redeemed := make(map[string]bool)

			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/oauth2/v3/token":
					require.NoError(t, r.ParseForm())
					rt := r.FormValue("refresh_token")

					tokenMu.Lock()
					alreadyUsed := redeemed[rt]
					if !alreadyUsed {
						redeemed[rt] = true
					}
					tokenMu.Unlock()

					refreshCalls.Add(1)
					if alreadyUsed || rt != "revoked-flow-refresh-1" {
						w.WriteHeader(http.StatusUnauthorized)
						_ = json.NewEncoder(w).Encode(map[string]any{
							"error": "The refresh_token is invalid",
						})
						return
					}

					time.Sleep(20 * time.Millisecond)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"access_token":  "revoked-flow-access-2",
						"refresh_token": "revoked-flow-refresh-2",
						"expires_in":    28800,
					})
				case "/api/1/energy_sites/1234/site_info":
					if r.Header.Get("Authorization") != "Bearer revoked-flow-access-2" {
						w.WriteHeader(http.StatusUnauthorized)
						_ = json.NewEncoder(w).Encode(map[string]any{"error": "token expired (401)"})
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{"backup_reserve_percent": 20.0},
					})
				case "/api/1/energy_sites/1234/live_status":
					if r.Header.Get("Authorization") != "Bearer revoked-flow-access-2" {
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{"percentage_charged": 80.0},
					})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "concurrent-401-refresh-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)
			fixedNow := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
			sys.(*Tesla).nowFunc = func() time.Time { return fixedNow }

			const callers = 4
			start := make(chan struct{})
			var wg sync.WaitGroup
			errs := make([]error, callers)
			rotatedOut := make([]types.Credentials, callers)
			changedOut := make([]bool, callers)

			for i := range callers {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					<-start
					c, ch, aErr := sys.Authenticate(ctx, types.Credentials{
						Tesla: &types.TeslaCredentials{
							Region:       "NA",
							AccessToken:  "revoked-access-1",
							RefreshToken: "revoked-flow-refresh-1",
							Expiry:       fixedNow.Add(2 * time.Hour),
							EnergySiteID: 1234,
						},
					})
					rotatedOut[idx] = c
					changedOut[idx] = ch
					errs[idx] = aErr
				}(i)
			}
			close(start)
			wg.Wait()

			assert.Equal(t, int32(1), refreshCalls.Load())
			for i := range callers {
				require.NoError(t, errs[i])
				assert.True(t, changedOut[i])
				assert.Equal(t, "revoked-flow-access-2", rotatedOut[i].Tesla.AccessToken)
				assert.Equal(t, "revoked-flow-refresh-2", rotatedOut[i].Tesla.RefreshToken)
			}

			status, err := sys.GetStatus(ctx)
			require.NoError(t, err)
			assert.Equal(t, 80.0, status.BatterySOC)
		})

		t.Run("Switching to an unrelated refresh token clears redeemedRefreshTokens lineage", func(t *testing.T) {
			var refreshCalls atomic.Int32
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/oauth2/v3/token":
					require.NoError(t, r.ParseForm())
					rt := r.FormValue("refresh_token")
					refreshCalls.Add(1)
					switch rt {
					case "mock-lineage1-r1":
						_ = json.NewEncoder(w).Encode(map[string]any{
							"access_token":  "mock-lineage1-a2",
							"refresh_token": "mock-lineage1-r2",
							"expires_in":    28800,
						})
					default:
						w.WriteHeader(http.StatusUnauthorized)
						_ = json.NewEncoder(w).Encode(map[string]any{
							"error": "The refresh_token is invalid",
						})
					}
				case "/api/1/energy_sites/1234/site_info":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{"backup_reserve_percent": 20.0},
					})
				case "/api/1/energy_sites/1234/live_status":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{"percentage_charged": 70.0},
					})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "lineage-reset-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)
			fixedNow := time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
			sys.(*Tesla).nowFunc = func() time.Time { return fixedNow }

			// 1. Redeem mock-lineage1-r1 -> mock-lineage1-r2
			rotated1, changed1, err := sys.Authenticate(ctx, types.Credentials{
				Tesla: &types.TeslaCredentials{
					Region:       "NA",
					AccessToken:  "mock-lineage1-a1",
					RefreshToken: "mock-lineage1-r1",
					Expiry:       fixedNow.Add(-time.Minute),
					EnergySiteID: 1234,
				},
			})
			require.NoError(t, err)
			assert.True(t, changed1)
			assert.Equal(t, "mock-lineage1-r2", rotated1.Tesla.RefreshToken)
			assert.Equal(t, int32(1), refreshCalls.Load())

			// 2. Load a valid, non-expired token from an unrelated lineage (via the else branch)
			otherValid, changedOther, err := sys.Authenticate(ctx, types.Credentials{
				Tesla: &types.TeslaCredentials{
					Region:       "NA",
					AccessToken:  "mock-other-access",
					RefreshToken: "mock-other-refresh",
					Expiry:       fixedNow.Add(4 * time.Hour),
					EnergySiteID: 1234,
				},
			})
			require.NoError(t, err)
			assert.False(t, changedOther)
			assert.Equal(t, "mock-other-refresh", otherValid.Tesla.RefreshToken)

			// 3. A stale caller presenting mock-lineage1-r1 must NOT silently map across lineages to mock-other-refresh
			staleOut, staleChanged, err := sys.Authenticate(ctx, types.Credentials{
				Tesla: &types.TeslaCredentials{
					Region:       "NA",
					AccessToken:  "mock-lineage1-a1",
					RefreshToken: "mock-lineage1-r1",
					Expiry:       fixedNow.Add(2 * time.Hour),
					EnergySiteID: 1234,
				},
			})
			require.NoError(t, err)
			assert.False(t, staleChanged, "stale token from prior lineage must not be mapped to unrelated cached refresh token")
			assert.Equal(t, "mock-lineage1-r1", staleOut.Tesla.RefreshToken)
		})
	})

	t.Run("GetStatus Basic", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 20.0,
						"nameplate_energy":       27000.0,
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"solar_power":          1200.0,
						"battery_power":        -500.0,
						"grid_power":           700.0,
						"load_power":           1400.0,
						"percentage_charged":   55.4,
						"grid_status":          "Active",
						"island_status":        "on_grid",
						"storm_mode_active":    true,
						"grid_services_active": true,
						"grid_services_power":  5200.0,
					},
				})
			default:
				t.Logf("Unexpected request: %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL

		status, err := sys.GetStatus(ctx)
		require.NoError(t, err)
		assert.Equal(t, 1.2, status.SolarKW)
		assert.Equal(t, -0.5, status.BatteryKW)
		assert.Equal(t, 0.7, status.GridKW)
		assert.Equal(t, 1.4, status.HomeKW)
		assert.Equal(t, 55.4, status.BatterySOC)
		assert.Equal(t, 27.0, status.BatteryCapacityKWH)
		assert.False(t, status.ElevatedMinBatterySOC)
		assert.True(t, status.BatteryAboveMinSOC)
		assert.True(t, status.EmergencyMode)
		assert.True(t, status.VPPActive)
		assert.Equal(t, 5.2, status.VPPKW)
		assert.False(t, status.ManagedTOUMode)
		assert.NotEmpty(t, status.TimeLocation, "TimeLocation should be populated")
	})

	t.Run("GetStatus ManagedTOUMode Autonomous", func(t *testing.T) {
		t.Run("RateRudder Tariff", func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"backup_reserve_percent": 20.0,
							"default_real_mode":      "autonomous",
							"nameplate_energy":       13500.0,
							"tariff_content_v2": map[string]any{
								"name":    "RateRudder Dynamic Solar Export TOU",
								"utility": "RateRudder",
							},
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"percentage_charged": 80.0,
							"grid_status":        "Active",
						},
					})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{
				ESS:           "tesla",
				MinBatterySOC: 20.0,
			})
			require.NoError(t, err)

			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL

			status, err := sys.GetStatus(ctx)
			require.NoError(t, err)
			assert.True(t, status.ManagedTOUMode)
		})

		t.Run("Customer Utility Tariff", func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"backup_reserve_percent": 20.0,
							"default_real_mode":      "autonomous",
							"nameplate_energy":       13500.0,
							"tariff_content_v2": map[string]any{
								"name":    "PG&E EV2-A",
								"utility": "Pacific Gas & Electric",
							},
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"percentage_charged": 80.0,
							"grid_status":        "Active",
						},
					})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{
				ESS:           "tesla",
				MinBatterySOC: 20.0,
			})
			require.NoError(t, err)

			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL

			status, err := sys.GetStatus(ctx)
			require.NoError(t, err)
			assert.False(t, status.ManagedTOUMode, "Customer utility TOU must not report ManagedTOUMode")
		})
	})

	t.Run("GetStatus Max Backup EmergencyMode", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 20.0,
						"default_real_mode":      "self_consumption",
						"battery_count":          1,
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				// Battery grid charging at 3.05 kW (> 2.0 kW per battery)
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"solar_power":        2230.0,
						"battery_power":      -3050.0,
						"grid_power":         4744.0,
						"load_power":         3924.0,
						"percentage_charged": 88.5,
						"grid_status":        "Active",
						"island_status":      "on_grid",
						"storm_mode_active":  false,
					},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL

		status, err := sys.GetStatus(ctx)
		require.NoError(t, err)
		assert.True(t, status.EmergencyMode, "EmergencyMode should be true when Max Backup grid charging is active")
	})

	t.Run("GetStatus Max Backup Ignores Unmetered Solar Charging Without Grid Import", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 20.0,
						"default_real_mode":      "self_consumption",
						"battery_count":          1,
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				// Unmetered/third-party solar: solar_power reports 0 while battery charges at 3.5 kW
				// and the site is exporting 500 W to the grid (grid_power < 0).
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"solar_power":        0.0,
						"battery_power":      -3500.0,
						"grid_power":         -500.0,
						"load_power":         1000.0,
						"percentage_charged": 60.0,
						"grid_status":        "Active",
						"island_status":      "on_grid",
						"storm_mode_active":  false,
					},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL

		status, err := sys.GetStatus(ctx)
		require.NoError(t, err)
		assert.False(t, status.EmergencyMode, "unmetered solar charging with grid_power <= 0 must not trigger Max Backup EmergencyMode")
	})

	t.Run("GetStatus Max Backup BatteryCount Fallback When Omitted", func(t *testing.T) {
		var mu sync.Mutex
		batteryPowerW := -3340.0
		gridPowerW := 3840.0

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			bp := batteryPowerW
			gp := gridPowerW
			mu.Unlock()
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				// 2x Powerwall system (27 kWh nameplate) where battery_count is omitted (0).
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 20.0,
						"default_real_mode":      "self_consumption",
						"nameplate_energy":       27000.0,
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"solar_power":        0.0,
						"battery_power":      bp,
						"grid_power":         gp,
						"load_power":         500.0,
						"percentage_charged": 19.5,
						"grid_status":        "Active",
						"island_status":      "on_grid",
						"storm_mode_active":  false,
					},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL

		// 3.34 kW / 2 batteries = 1.67 kW/battery (<= 2.0 kW): normal self_consumption top-up, not Max Backup
		status1, err := sys.GetStatus(ctx)
		require.NoError(t, err)
		assert.False(t, status1.EmergencyMode, "normal 1.67 kW/battery charging across 2 batteries must not trigger Max Backup when battery_count is omitted")

		// 5.20 kW / 2 batteries = 2.60 kW/battery (> 2.0 kW): Max Backup / calibration
		mu.Lock()
		batteryPowerW = -5200.0
		gridPowerW = 5700.0
		mu.Unlock()
		teslaSys.siteInfoExpiry = time.Time{}
		teslaSys.liveStatusExpiry = time.Time{}

		status2, err := sys.GetStatus(ctx)
		require.NoError(t, err)
		assert.True(t, status2.EmergencyMode, "2.60 kW/battery charging across 2 batteries should trigger Max Backup even when battery_count is omitted")
	})

	t.Run("GetStatus Gateways Fallback", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 20.0,
						"nameplate_energy":       0.0, // Trigger gateway fallback
						"components": map[string]any{
							"gateways": []map[string]any{
								{
									"device_id":              "9626696f-3ba0-46b1-bb9c-22f3d2082017",
									"din":                    "1707000-11-J--TG124059002L4J",
									"serial_number":          "TG124059002L4J",
									"part_number":            "1707000-11-J",
									"part_type":              4,
									"part_name":              "Powerwall 3",
									"is_active":              true,
									"site_id":                "887f6ddd-6085-4203-bad0-e54d4fd325f2",
									"firmware_version":       "26.10.3-1-p acae60d8",
									"updated_datetime":       "2026-05-05T05:51:52.152Z",
									"nameplate_power_watts":  11520.0,
									"nameplate_energy_watts": 13500.0,
								},
							},
						},
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"solar_power":        1200.0,
						"battery_power":      -500.0,
						"grid_power":         700.0,
						"load_power":         1400.0,
						"percentage_charged": 55.4,
						"grid_status":        "Active",
						"island_status":      "on_grid",
						"storm_mode_active":  true,
					},
				})
			default:
				t.Logf("Unexpected request: %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL

		status, err := sys.GetStatus(ctx)
		require.NoError(t, err)
		assert.Equal(t, 1.2, status.SolarKW)
		assert.Equal(t, -0.5, status.BatteryKW)
		assert.Equal(t, 0.7, status.GridKW)
		assert.Equal(t, 1.4, status.HomeKW)
		assert.Equal(t, 55.4, status.BatterySOC)
		assert.Equal(t, 13.5, status.BatteryCapacityKWH)
		assert.Equal(t, 3.3, status.MaxBatteryChargeKW)
		assert.Equal(t, 11.52, status.MaxBatteryDischargeKW)
		assert.False(t, status.DCCoupled)
	})

	t.Run("GetStatus GridPowerLimits", func(t *testing.T) {
		var siteInfoResp map[string]any
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": siteInfoResp,
				})
			case "/api/1/energy_sites/1234/live_status":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"percentage_charged": 75.0,
						"grid_status":        "Active",
					},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		newTeslaSys := func() System {
			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)
			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL
			return sys
		}

		// 1. Uncapped sentinel values (+/- 1e9) leave limits as 0 (unlimited)
		siteInfoResp = map[string]any{
			"backup_reserve_percent":  20.0,
			"nameplate_energy":        13500.0,
			"max_site_meter_power_ac": 1000000000.0,
			"min_site_meter_power_ac": -1000000000.0,
		}
		status, err := newTeslaSys().GetStatus(ctx)
		require.NoError(t, err)
		assert.Zero(t, status.MaxGridImportKW)
		assert.Zero(t, status.MaxGridExportKW)

		// 2. Capped import and export limits (in kW)
		siteInfoResp = map[string]any{
			"backup_reserve_percent":  20.0,
			"nameplate_energy":        27000.0,
			"max_site_meter_power_ac": 14.4,
			"min_site_meter_power_ac": -6.632,
		}
		status, err = newTeslaSys().GetStatus(ctx)
		require.NoError(t, err)
		assert.Equal(t, 14.4, status.MaxGridImportKW)
		assert.Equal(t, 6.632, status.MaxGridExportKW)
	})

	t.Run("GetStatus Ignore Unknown Batteries Fallback", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 20.0,
						"nameplate_energy":       0.0,
						"components": map[string]any{
							"batteries": []map[string]any{
								{
									"is_active":                     true,
									"device_id":                     "36ff8a16-3735-4244-be90-197a3d4ea3c3",
									"serial_number":                 "TG1242490038TF",
									"part_name":                     "Unknown",
									"din":                           "1807000-20-B--TG1242490038TF",
									"nameplate_energy":              0.0,
									"part_number":                   "1807000-20-B",
									"nameplate_max_discharge_power": 0.0,
									"nameplate_max_charge_power":    0.0,
								},
							},
							"gateways": []map[string]any{
								{
									"device_id":              "9626696f-3ba0-46b1-bb9c-22f3d2082017",
									"din":                    "1707000-11-J--TG124059002L4J",
									"serial_number":          "TG124059002L4J",
									"part_number":            "1707000-11-J",
									"nameplate_power_watts":  11520.0,
									"nameplate_energy_watts": 13500.0,
								},
							},
						},
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"percentage_charged": 55.4,
						"solar_power":        1200.0,
						"battery_power":      -500.0,
						"grid_power":         700.0,
						"load_power":         1400.0,
					},
				})
			default:
				t.Logf("Unexpected request: %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL

		status, err := sys.GetStatus(ctx)
		require.NoError(t, err)
		assert.Equal(t, 1.2, status.SolarKW)
		assert.Equal(t, -0.5, status.BatteryKW)
		assert.Equal(t, 0.7, status.GridKW)
		assert.Equal(t, 1.4, status.HomeKW)
		assert.Equal(t, 55.4, status.BatterySOC)
		assert.Equal(t, 13.5, status.BatteryCapacityKWH)
		assert.Equal(t, 3.3, status.MaxBatteryChargeKW)
		assert.Equal(t, 11.52, status.MaxBatteryDischargeKW)
		assert.False(t, status.DCCoupled)
	})

	t.Run("GetStatus DCCoupled Detection", func(t *testing.T) {
		newTeslaSite := func(t *testing.T, batteryType string, gatewayPartName string) (System, func()) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"backup_reserve_percent": 20.0,
							"nameplate_energy":       13500.0,
							"components": map[string]any{
								"battery_type": batteryType,
								"gateways": []map[string]any{
									{
										"part_name": gatewayPartName,
										"is_active": true,
									},
								},
							},
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"percentage_charged": 50.0,
							"grid_status":        "Active",
						},
					})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)

			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL

			return sys, ts.Close
		}

		t.Run("Powerwall 3 with solar_powerwall is DC coupled", func(t *testing.T) {
			sys, cleanup := newTeslaSite(t, "solar_powerwall", "Powerwall 3")
			defer cleanup()

			status, err := sys.GetStatus(ctx)
			require.NoError(t, err)
			assert.True(t, status.DCCoupled)
		})

		t.Run("Powerwall 3 with ac_powerwall is not DC coupled", func(t *testing.T) {
			sys, cleanup := newTeslaSite(t, "ac_powerwall", "Powerwall 3")
			defer cleanup()

			status, err := sys.GetStatus(ctx)
			require.NoError(t, err)
			assert.False(t, status.DCCoupled)
		})

		t.Run("Powerwall+ with solar_powerwall and Gateway 2 is not DC coupled", func(t *testing.T) {
			sys, cleanup := newTeslaSite(t, "solar_powerwall", "Tesla Backup Gateway 2")
			defer cleanup()

			status, err := sys.GetStatus(ctx)
			require.NoError(t, err)
			assert.False(t, status.DCCoupled)
		})

		t.Run("Powerwall 2 with ac_powerwall is not DC coupled", func(t *testing.T) {
			sys, cleanup := newTeslaSite(t, "ac_powerwall", "Tesla Backup Gateway 2")
			defer cleanup()

			status, err := sys.GetStatus(ctx)
			require.NoError(t, err)
			assert.False(t, status.DCCoupled)
		})
	})

	t.Run("GetStatus Grid Status", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 20.0,
						"nameplate_energy":       27000.0,
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"grid_status": "Unavailable",
					},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL

		status, err := sys.GetStatus(ctx)
		require.NoError(t, err)
		assert.True(t, status.GridUnavailable)
	})

	t.Run("GetStatus Elevated SOC", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 25.0,
						"nameplate_energy":       27000.0,
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"solar_power":        1200.0,
						"battery_power":      -500.0,
						"grid_power":         700.0,
						"load_power":         1400.0,
						"percentage_charged": 55.4,
						"grid_status":        "Active",
						"island_status":      "on_grid",
						"storm_mode_active":  false,
					},
				})
			default:
				t.Logf("Unexpected request: %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL

		status, err := sys.GetStatus(ctx)
		require.NoError(t, err)
		assert.Equal(t, 1.2, status.SolarKW)
		assert.Equal(t, -0.5, status.BatteryKW)
		assert.Equal(t, 0.7, status.GridKW)
		assert.Equal(t, 1.4, status.HomeKW)
		assert.Equal(t, 55.4, status.BatterySOC)
		assert.Equal(t, 27.0, status.BatteryCapacityKWH)
		assert.True(t, status.ElevatedMinBatterySOC)
		assert.True(t, status.BatteryAboveMinSOC)
		assert.False(t, status.EmergencyMode)
	})

	t.Run("GetStatus Below SOC", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 25.0,
						"nameplate_energy":       27000.0,
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"solar_power":        1200.0,
						"battery_power":      -500.0,
						"grid_power":         700.0,
						"load_power":         1400.0,
						"percentage_charged": 21.0,
						"grid_status":        "Active",
						"island_status":      "on_grid",
						"storm_mode_active":  false,
					},
				})
			default:
				t.Logf("Unexpected request: %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL

		status, err := sys.GetStatus(ctx)
		require.NoError(t, err)
		assert.Equal(t, 1.2, status.SolarKW)
		assert.Equal(t, -0.5, status.BatteryKW)
		assert.Equal(t, 0.7, status.GridKW)
		assert.Equal(t, 1.4, status.HomeKW)
		assert.Equal(t, 21.0, status.BatterySOC)
		assert.Equal(t, 27.0, status.BatteryCapacityKWH)
		assert.True(t, status.ElevatedMinBatterySOC)
		assert.False(t, status.BatteryAboveMinSOC)
		assert.False(t, status.EmergencyMode)
	})

	t.Run("GetStatus TimeZone", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"installation_time_zone": "America/New_York",
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL

		status, err := sys.GetStatus(ctx)
		require.NoError(t, err)

		loc, err := time.LoadLocation("America/New_York")
		require.NoError(t, err)
		assert.Equal(t, loc.String(), status.Timestamp.Location().String())
	})

	t.Run("TeslaPublicKeyPEM_Valid", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer ts.Close()

		m := teslaMap(ts)
		pubPEM := m.TeslaPublicKeyPEM()
		assert.Contains(t, pubPEM, "BEGIN PUBLIC KEY")
		assert.Contains(t, pubPEM, "END PUBLIC KEY")
	})

	t.Run("TeslaPublicKeyPEM_Empty", func(t *testing.T) {
		mEmpty := NewMap()
		pubPEM := mEmpty.TeslaPublicKeyPEM()
		assert.Empty(t, pubPEM)
	})

	t.Run("PublicKeyPEMFromPrivate", func(t *testing.T) {
		// Valid ECDSA key
		pubPEM, err := publicKeyPEMFromPrivate(keyPEM)
		require.NoError(t, err)
		assert.Contains(t, pubPEM, "BEGIN PUBLIC KEY")
		assert.Contains(t, pubPEM, "END PUBLIC KEY")

		// Invalid key string
		_, err = publicKeyPEMFromPrivate("invalid-key")
		assert.ErrorContains(t, err, "failed to find PEM-encoded block")
	})

	t.Run("Info", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer ts.Close()

		m := teslaMap(ts)
		info := m.baseTesla.info(ctx)
		assert.Equal(t, "tesla", info.ID)
		if assert.Len(t, info.OAuthURLs, 1) {
			defaultURL := info.OAuthURLs["default"]
			parsed, err := url.Parse(defaultURL)
			require.NoError(t, err)
			assert.Equal(t, "true", parsed.Query().Get("require_requested_scopes"))
		}
		require.Nil(t, info.OAuthKey)
	})

	t.Run("GetEnergyHistory", func(t *testing.T) {
		loc, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)

		dateEnergyCalls := make(map[string]int)
		dateSOECalls := make(map[string]int)
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"installation_time_zone": "America/Chicago",
					},
				})
			case "/api/1/energy_sites/1234/calendar_history":
				kind := r.URL.Query().Get("kind")
				assert.Equal(t, "day", r.URL.Query().Get("period"))
				assert.Equal(t, "America/Chicago", r.URL.Query().Get("time_zone"))
				startDate := r.URL.Query().Get("start_date")
				switch kind {
				case "energy":
					dateEnergyCalls[startDate]++
					switch startDate {
					case "2026-03-12T00:00:00-05:00":
						// Return sub-hourly entries (two per hour) to test aggregation
						json.NewEncoder(w).Encode(map[string]any{
							"response": map[string]any{
								"serial_number": "abc123",
								"period":        "day",
								"time_series": []map[string]any{
									{
										"timestamp":                             "2026-03-12T10:15:00-05:00",
										"solar_energy_exported":                 2000.0,
										"battery_energy_exported":               500.0,
										"battery_energy_imported_from_grid":     250.0,
										"battery_energy_imported_from_solar":    500.0,
										"grid_energy_imported":                  1500.0,
										"grid_energy_exported_from_solar":       200.0,
										"grid_energy_exported_from_battery":     50.0,
										"consumer_energy_imported_from_grid":    1250.0,
										"consumer_energy_imported_from_solar":   1300.0,
										"consumer_energy_imported_from_battery": 450.0,
										"total_home_usage":                      3000.0,
										"total_solar_generation":                2000.0,
										"total_battery_charge":                  500.0,
										"total_grid_energy_exported":            250.0,
										"grid_services_energy_exported":         500.0,
									},
									{
										"timestamp":                             "2026-03-12T11:00:00-05:00",
										"solar_energy_exported":                 3000.0,
										"battery_energy_exported":               1500.0,
										"battery_energy_imported_from_grid":     0.0,
										"battery_energy_imported_from_solar":    250.0,
										"grid_energy_imported":                  1500.0,
										"grid_energy_exported_from_solar":       200.0,
										"grid_energy_exported_from_battery":     50.0,
										"consumer_energy_imported_from_grid":    1500.0,
										"consumer_energy_imported_from_solar":   1400.0,
										"consumer_energy_imported_from_battery": 1350.0,
										"total_home_usage":                      4250.0,
										"total_solar_generation":                3000.0,
										"total_battery_charge":                  1500.0,
										"total_grid_energy_exported":            250.0,
										"grid_services_energy_exported":         1000.0,
									},
									{
										"timestamp":                             "2026-03-12T12:00:00-05:00",
										"solar_energy_exported":                 6000.0,
										"battery_energy_exported":               1000.0,
										"battery_energy_imported_from_grid":     0.0,
										"battery_energy_imported_from_solar":    2000.0,
										"grid_energy_imported":                  1000.0,
										"grid_energy_exported_from_solar":       1200.0,
										"grid_energy_exported_from_battery":     0.0,
										"consumer_energy_imported_from_grid":    1000.0,
										"consumer_energy_imported_from_solar":   2800.0,
										"consumer_energy_imported_from_battery": 1000.0,
										"total_home_usage":                      4800.0,
										"total_solar_generation":                6000.0,
										"total_battery_charge":                  2000.0,
										"total_grid_energy_exported":            1200.0,
									},
									// bad data
									{
										"timestamp":                             "2026-03-13T12:00:00-05:00",
										"solar_energy_exported":                 9999.0,
										"battery_energy_exported":               9999.0,
										"battery_energy_imported_from_grid":     0.0,
										"battery_energy_imported_from_solar":    9999.0,
										"grid_energy_imported":                  9999.0,
										"grid_energy_exported_from_solar":       9999.0,
										"grid_energy_exported_from_battery":     0.0,
										"consumer_energy_imported_from_grid":    9999.0,
										"consumer_energy_imported_from_solar":   9999.0,
										"consumer_energy_imported_from_battery": 9999.0,
										"total_home_usage":                      9999.0,
										"total_solar_generation":                9999.0,
										"total_battery_charge":                  9999.0,
										"total_grid_energy_exported":            9999.0,
									},
								},
							},
						})
					case "2026-03-13T00:00:00-05:00":
						json.NewEncoder(w).Encode(map[string]any{
							"response": map[string]any{
								"serial_number": "abc123",
								"period":        "day",
								"time_series": []map[string]any{
									{
										"timestamp":                             "2026-03-13T00:00:00-05:00",
										"solar_energy_exported":                 4000.0,
										"battery_energy_exported":               3000.0,
										"battery_energy_imported_from_grid":     500.0,
										"battery_energy_imported_from_solar":    500.0,
										"grid_energy_imported":                  1000.0,
										"grid_energy_exported_from_solar":       400.0,
										"grid_energy_exported_from_battery":     100.0,
										"consumer_energy_imported_from_grid":    1050.0,
										"consumer_energy_imported_from_solar":   600.0,
										"consumer_energy_imported_from_battery": 400.0,
										"total_home_usage":                      5000.0,
										"total_solar_generation":                6000.0,
										"total_battery_charge":                  9000.0,
										"total_grid_energy_exported":            8000.0,
									},
								},
							},
						})
					default:
						t.Logf("Unexpected date: %s", startDate)
						w.WriteHeader(http.StatusBadRequest)
					}
				case "soe":
					dateSOECalls[startDate]++
					switch startDate {
					case "2026-03-12T00:00:00-05:00":
						// SOE at 15 min intervals: 10:15=80, 10:30=75, 10:45=70, 11:00=68 (boundary for both Hour 10 and Hour 11), 11:15=65
						json.NewEncoder(w).Encode(map[string]any{
							"response": map[string]any{
								"serial_number": "abc123",
								"period":        "day",
								"time_series": []map[string]any{
									{"timestamp": "2026-03-12T10:15:00-05:00", "soe": 80.0},
									{"timestamp": "2026-03-12T10:30:00-05:00", "soe": 75.0},
									{"timestamp": "2026-03-12T10:45:00-05:00", "soe": 70.0},
									{"timestamp": "2026-03-12T11:00:00-05:00", "soe": 68.0},
									{"timestamp": "2026-03-12T11:15:00-05:00", "soe": 65.0},
									{"timestamp": "2026-03-12T23:15:00-05:00", "soe": 68.0},
									// bad data
									{"timestamp": "2026-03-13T12:15:00-05:00", "soe": 20.0},
								},
							},
						})
					default:
						t.Logf("Unexpected date: %s", startDate)
						w.WriteHeader(http.StatusBadRequest)
					}
				default:
					t.Logf("Unexpected kind: %s", kind)
					w.WriteHeader(http.StatusBadRequest)
				}
			default:
				t.Logf("Unexpected request: %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL

		start := time.Date(2026, 3, 12, 10, 0, 0, 0, loc)
		end := time.Date(2026, 3, 12, 12, 0, 0, 0, loc)

		stats, err := sys.GetEnergyHistory(ctx, start, end)
		require.NoError(t, err)
		if assert.Len(t, stats, 1) { // 1 day
			assert.Equal(t, "America/Chicago", stats[0].TimeLocation)
			hourly := stats[0].Hourly
			sort.Slice(hourly, func(i, j int) bool {
				return hourly[i].TSHourStart.Before(hourly[j].TSHourStart)
			})
			// Hour 10: aggregated from two entries (2000+3000=5000 Wh solar, etc)
			s := hourly[0]
			assert.Equal(t, "America/Chicago", s.TimeLocation)
			assert.Equal(t, time.Date(2026, 3, 12, 10, 0, 0, 0, loc), s.TSHourStart)
			assert.Equal(t, 5.0, s.SolarKWH)
			assert.Equal(t, 1.0, s.BatteryChargedKWH)
			assert.Equal(t, 2.0, s.BatteryUsedKWH)
			assert.Equal(t, 3.0, s.GridImportKWH)
			assert.Equal(t, 0.5, s.GridExportKWH)
			assert.Equal(t, 1.5, s.VPPExportKWH)
			assert.Equal(t, 7.25, s.HomeKWH)
			assert.Equal(t, 2.7, s.SolarToHomeKWH)
			assert.Equal(t, 0.75, s.SolarToBatteryKWH)
			assert.Equal(t, 0.4, s.SolarToGridKWH)
			assert.Equal(t, 1.8, s.BatteryToHomeKWH)
			assert.Equal(t, 0.1, s.BatteryToGridKWH)
			// SOC: min=68 (11:00 end-of-hour boundary), max=80 (10:15)
			assert.Equal(t, 68.0, s.MinBatterySOC)
			assert.Equal(t, 80.0, s.MaxBatterySOC)

			// Hour 11: single entry (from 12:00:00 timestamp)
			s2 := hourly[1]
			assert.Equal(t, time.Date(2026, 3, 12, 11, 0, 0, 0, loc), s2.TSHourStart)
			assert.Equal(t, 6.0, s2.SolarKWH)
			assert.Equal(t, 2.0, s2.BatteryChargedKWH)
			assert.Equal(t, 1.0, s2.BatteryUsedKWH)
			assert.Equal(t, 1.0, s2.GridImportKWH)
			assert.Equal(t, 1.2, s2.GridExportKWH)
			assert.Equal(t, 4.8, s2.HomeKWH)
			// SOC: min=65 (11:15), max=68 (11:00 start-of-hour boundary)
			assert.Equal(t, 65.0, s2.MinBatterySOC)
			assert.Equal(t, 68.0, s2.MaxBatterySOC)

			// Hour 23
			s3 := hourly[2]
			assert.Equal(t, time.Date(2026, 3, 12, 23, 0, 0, 0, loc), s3.TSHourStart)
			assert.Equal(t, 4.0, s3.SolarKWH)
			assert.Equal(t, 1.0, s3.BatteryChargedKWH)
			assert.Equal(t, 3.0, s3.BatteryUsedKWH)
			assert.Equal(t, 1.0, s3.GridImportKWH)
			assert.Equal(t, 0.5, s3.GridExportKWH)
			assert.Equal(t, 2.05, s3.HomeKWH)
			assert.Equal(t, 68.0, s3.MinBatterySOC)
			assert.Equal(t, 68.0, s3.MaxBatterySOC)
		}
		assert.Equal(t, 1, dateEnergyCalls["2026-03-12T00:00:00-05:00"])
		assert.Equal(t, 1, dateEnergyCalls["2026-03-13T00:00:00-05:00"])
		assert.Equal(t, 1, dateSOECalls["2026-03-12T00:00:00-05:00"])
	})

	t.Run("GetEnergyHistory Empty", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"installation_time_zone": "America/Chicago",
					},
				})
			case "/api/1/energy_sites/1234/calendar_history":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"serial_number": "abc123",
						"period":        "day",
						"time_series":   []map[string]any{},
					},
				})
			default:
				t.Logf("Unexpected request: %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL

		loc, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)
		start := time.Date(2026, 3, 12, 0, 0, 0, 0, loc)
		end := time.Date(2026, 3, 13, 0, 0, 0, 0, loc)

		stats, err := sys.GetEnergyHistory(ctx, start, end)
		require.NoError(t, err)
		assert.Empty(t, stats)
	})

	t.Run("SetModes", func(t *testing.T) {
		setupTesla := func(t *testing.T, initialMode string, initialSOC float64, initialGrid bool, initialExport string, liveSOC float64, stormMode bool, settings types.Settings) (*Tesla, *httptest.Server, *bool, *bool, *bool, *map[string]any) {
			modeCalled := false
			backupCalled := false
			gridCalled := false
			lastReq := make(map[string]any)

			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"backup_reserve_percent": initialSOC,
							"default_real_mode":      initialMode,
							"components": map[string]any{
								"customer_preferred_export_rule":                 initialExport,
								"disallow_charge_from_grid_with_solar_installed": initialGrid,
							},
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"percentage_charged": liveSOC,
							"storm_mode_active":  stormMode,
						},
					})
				case "/api/1/energy_sites/1234/operation":
					modeCalled = true
					_ = json.NewDecoder(r.Body).Decode(&lastReq)
					_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				case "/api/1/energy_sites/1234/backup":
					backupCalled = true
					_ = json.NewDecoder(r.Body).Decode(&lastReq)
					_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				case "/api/1/energy_sites/1234/grid_import_export":
					gridCalled = true
					_ = json.NewDecoder(r.Body).Decode(&lastReq)
					_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				case "/api/1/energy_sites/1234/time_of_use_settings":
					_ = json.NewDecoder(r.Body).Decode(&lastReq)
					_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", settings)
			require.NoError(t, err)
			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL

			return teslaSys, ts, &modeCalled, &backupCalled, &gridCalled, &lastReq
		}

		t.Run("No changes needed", func(t *testing.T) {
			sys, ts, mode, backup, grid, _ := setupTesla(t, "self_consumption", 20.0, false, "battery_ok", 50.0, false, types.Settings{
				ESS:                 "tesla",
				MinBatterySOC:       20.0,
				GridChargeBatteries: true,
				GridExportSolar:     true,
				GridExportBatteries: true,
			})
			defer ts.Close()

			_, err := sys.SetModes(ctx, types.BatteryModeLoad, types.SolarModeAny, types.ModesOptions{})
			require.NoError(t, err)
			assert.False(t, *mode)
			assert.False(t, *backup)
			assert.False(t, *grid)
		})

		t.Run("No change requested", func(t *testing.T) {
			sys, ts, mode, backup, grid, _ := setupTesla(t, "autonomous", 20.0, true, "pv_only", 50.0, false, types.Settings{ESS: "tesla"})
			defer ts.Close()

			_, err := sys.SetModes(ctx, types.BatteryModeNoChange, types.SolarModeNoChange, types.ModesOptions{})
			require.NoError(t, err)
			assert.False(t, *mode)
			assert.False(t, *backup)
			assert.False(t, *grid)
		})

		t.Run("ChargeAny", func(t *testing.T) {
			sys, ts, mode, backup, grid, lastReq := setupTesla(t, "autonomous", 20.0, true, "pv_only", 50.0, false, types.Settings{
				ESS:                 "tesla",
				GridChargeBatteries: true,
				GridExportSolar:     true,
				GridExportBatteries: true,
			})
			defer ts.Close()

			_, err := sys.SetModes(ctx, types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{})
			require.NoError(t, err)
			assert.True(t, *mode)
			assert.True(t, *backup)
			assert.True(t, *grid)

			// Check one of the payloads to ensure correctness
			assert.False(t, (*lastReq)["disallow_charge_from_grid_with_solar_installed"].(bool))
			assert.Equal(t, "battery_ok", (*lastReq)["customer_preferred_export_rule"])
		})

		t.Run("SolarModeAny with GridExportSolar=true and initial never export sets pv_only", func(t *testing.T) {
			sys, ts, mode, backup, grid, lastReq := setupTesla(t, "self_consumption", 20.0, false, "never", 50.0, false, types.Settings{
				ESS:             "tesla",
				MinBatterySOC:   20.0,
				GridExportSolar: true,
			})
			defer ts.Close()

			_, err := sys.SetModes(ctx, types.BatteryModeLoad, types.SolarModeAny, types.ModesOptions{})
			require.NoError(t, err)
			assert.False(t, *mode)
			assert.False(t, *backup)
			assert.True(t, *grid)
			assert.Equal(t, "pv_only", (*lastReq)["customer_preferred_export_rule"])
		})

		t.Run("SolarModeAny with GridExportSolar=false and initial never export stays never", func(t *testing.T) {
			sys, ts, mode, backup, grid, _ := setupTesla(t, "self_consumption", 20.0, false, "never", 50.0, false, types.Settings{
				ESS:             "tesla",
				MinBatterySOC:   20.0,
				GridExportSolar: false,
			})
			defer ts.Close()

			_, err := sys.SetModes(ctx, types.BatteryModeLoad, types.SolarModeAny, types.ModesOptions{})
			require.NoError(t, err)
			assert.False(t, *mode)
			assert.False(t, *backup)
			assert.False(t, *grid, "Grid export rule should NOT be changed when GridExportSolar is false")
		})

		t.Run("SolarModeAny with GridExportBatteries sets battery_ok", func(t *testing.T) {
			sys, ts, mode, backup, grid, lastReq := setupTesla(t, "self_consumption", 20.0, false, "never", 50.0, false, types.Settings{
				ESS:                 "tesla",
				MinBatterySOC:       20.0,
				GridExportBatteries: true,
			})
			defer ts.Close()

			_, err := sys.SetModes(ctx, types.BatteryModeLoad, types.SolarModeAny, types.ModesOptions{})
			require.NoError(t, err)
			assert.False(t, *mode)
			assert.False(t, *backup)
			assert.True(t, *grid)
			assert.Equal(t, "battery_ok", (*lastReq)["customer_preferred_export_rule"])
		})

		t.Run("SolarModeNoExport with initial pv_only sets never", func(t *testing.T) {
			sys, ts, mode, backup, grid, lastReq := setupTesla(t, "self_consumption", 20.0, false, "pv_only", 50.0, false, types.Settings{
				ESS:           "tesla",
				MinBatterySOC: 20.0,
			})
			defer ts.Close()

			_, err := sys.SetModes(ctx, types.BatteryModeLoad, types.SolarModeNoExport, types.ModesOptions{})
			require.NoError(t, err)
			assert.False(t, *mode)
			assert.False(t, *backup)
			assert.True(t, *grid)
			assert.Equal(t, "never", (*lastReq)["customer_preferred_export_rule"])
		})

		t.Run("Standby below min SOC", func(t *testing.T) {
			sys, ts, _, backup, grid, _ := setupTesla(t, "self_consumption", 20.0, false, "pv_only", 15.0, false, types.Settings{
				ESS:           "tesla",
				MinBatterySOC: 20.0,
			})
			defer ts.Close()

			_, err := sys.SetModes(ctx, types.BatteryModeStandby, types.SolarModeNoChange, types.ModesOptions{})
			require.NoError(t, err)
			// Target is floor(15) = 15, which is < 20, so target should be 20.
			// Since initial SOC is already 20, backup update should NOT be called.
			assert.False(t, *backup)
			assert.False(t, *grid)
		})

		t.Run("Standby avoids small SOC updates", func(t *testing.T) {
			sys, ts, _, backup, grid, _ := setupTesla(t, "self_consumption", 55.0, false, "pv_only", 55.6, false, types.Settings{
				ESS:           "tesla",
				MinBatterySOC: 20.0,
			})
			defer ts.Close()

			_, err := sys.SetModes(ctx, types.BatteryModeStandby, types.SolarModeNoChange, types.ModesOptions{})
			require.NoError(t, err)
			// Target is math.Floor(55.6) = 55.0. Since old SOC is 55.0, the diff is <= 1.0.
			// We avoid updating backup reserve percent, and grid import export is not updated.
			assert.False(t, *backup)
			assert.False(t, *grid)
		})

		t.Run("Standby above min SOC", func(t *testing.T) {
			sys, ts, _, backup, _, lastReq := setupTesla(t, "self_consumption", 20.0, false, "pv_only", 55.6, false, types.Settings{
				ESS:           "tesla",
				MinBatterySOC: 20.0,
			})
			defer ts.Close()

			_, err := sys.SetModes(ctx, types.BatteryModeStandby, types.SolarModeNoChange, types.ModesOptions{})
			require.NoError(t, err)
			assert.True(t, *backup)
			assert.Equal(t, 55.0, (*lastReq)["backup_reserve_percent"])
		})

		t.Run("Storm mode active grid charge change", func(t *testing.T) {
			sys, ts, mode, backup, grid, lastReq := setupTesla(t, "self_consumption", 20.0, true, "pv_only", 55.0, true, types.Settings{
				ESS:                 "tesla",
				GridChargeBatteries: true,
			})
			defer ts.Close()

			_, err := sys.SetModes(ctx, types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{})
			require.NoError(t, err)
			assert.False(t, *mode)
			assert.False(t, *backup)
			assert.True(t, *grid)
			assert.False(t, (*lastReq)["disallow_charge_from_grid_with_solar_installed"].(bool))
		})

		t.Run("Storm mode active no change needed", func(t *testing.T) {
			sys, ts, mode, backup, grid, _ := setupTesla(t, "self_consumption", 20.0, false, "pv_only", 55.0, true, types.Settings{
				ESS:                 "tesla",
				GridChargeBatteries: true,
			})
			defer ts.Close()

			_, err := sys.SetModes(ctx, types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{})
			require.NoError(t, err)
			assert.False(t, *mode)
			assert.False(t, *backup)
			assert.False(t, *grid)
		})

		t.Run("Standby fallback to backup mode when SOC between 81 and 99", func(t *testing.T) {
			sys, ts, mode, backup, grid, lastReq := setupTesla(t, "self_consumption", 20.0, false, "pv_only", 85.6, false, types.Settings{
				ESS:           "tesla",
				MinBatterySOC: 20.0,
			})
			defer ts.Close()

			_, err := sys.SetModes(ctx, types.BatteryModeStandby, types.SolarModeNoChange, types.ModesOptions{})
			require.NoError(t, err)
			assert.True(t, *mode)
			assert.True(t, *backup)
			assert.True(t, *grid)
			assert.Equal(t, 100.0, (*lastReq)["backup_reserve_percent"])
		})

		t.Run("ChargeToSOC bulk backup mode when delta > 5", func(t *testing.T) {
			sys, ts, mode, backup, _, lastReq := setupTesla(t, "self_consumption", 20.0, true, "pv_only", 14.5, false, types.Settings{
				ESS:                 "tesla",
				GridChargeBatteries: true,
				GridExportSolar:     true,
				GridExportBatteries: true,
			})
			defer ts.Close()

			_, err := sys.SetModes(ctx, types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{ChargeToSOC: 20})
			require.NoError(t, err)
			assert.True(t, *mode)
			assert.True(t, *backup)
			assert.Equal(t, 100.0, (*lastReq)["backup_reserve_percent"])
		})

		t.Run("ChargeToSOC tail self_consumption mode when delta <= 5", func(t *testing.T) {
			sys, ts, _, backup, _, lastReq := setupTesla(t, "self_consumption", 20.0, true, "pv_only", 80.0, false, types.Settings{
				ESS:                 "tesla",
				GridChargeBatteries: true,
				GridExportSolar:     true,
				GridExportBatteries: true,
			})
			defer ts.Close()

			_, err := sys.SetModes(ctx, types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{ChargeToSOC: 85})
			require.NoError(t, err)
			assert.True(t, *backup)
			assert.Equal(t, 100.0, (*lastReq)["backup_reserve_percent"])
		})

		t.Run("Unexpected grid charging forces reserve update in BatteryModeLoad", func(t *testing.T) {
			backupCalled := false
			lastReq := make(map[string]any)

			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"backup_reserve_percent": 20.0,
							"default_real_mode":      "self_consumption",
							"components": map[string]any{
								"customer_preferred_export_rule":                 "pv_only",
								"disallow_charge_from_grid_with_solar_installed": true,
							},
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"percentage_charged": 50.0,
							"battery_power":      -1670.0,
							"solar_power":        170.0,
							"grid_power":         6000.0,
						},
					})
				case "/api/1/energy_sites/1234/operation":
					json.NewDecoder(r.Body).Decode(&lastReq)
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				case "/api/1/energy_sites/1234/backup":
					backupCalled = true
					json.NewDecoder(r.Body).Decode(&lastReq)
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{
				ESS:           "tesla",
				MinBatterySOC: 20.0,
			})
			require.NoError(t, err)

			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL

			_, err = teslaSys.SetModes(ctx, types.BatteryModeLoad, types.SolarModeNoChange, types.ModesOptions{})
			require.NoError(t, err)
			assert.True(t, backupCalled)
			assert.Equal(t, 20.0, lastReq["backup_reserve_percent"])
		})

		t.Run("Unexpected non-discharging forces reserve update in BatteryModeLoad", func(t *testing.T) {
			backupCalled := false
			lastReq := make(map[string]any)

			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"backup_reserve_percent": 20.0,
							"default_real_mode":      "self_consumption",
							"components": map[string]any{
								"customer_preferred_export_rule":                 "pv_only",
								"disallow_charge_from_grid_with_solar_installed": true,
							},
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					// Battery is idle (0W), load is 3000W from grid, SOC is 50% (> 20% reserve)
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"percentage_charged": 50.0,
							"battery_power":      0.0,
							"solar_power":        0.0,
							"grid_power":         3000.0,
							"load_power":         3000.0,
						},
					})
				case "/api/1/energy_sites/1234/operation":
					json.NewDecoder(r.Body).Decode(&lastReq)
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				case "/api/1/energy_sites/1234/backup":
					backupCalled = true
					json.NewDecoder(r.Body).Decode(&lastReq)
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{
				ESS:           "tesla",
				MinBatterySOC: 20.0,
			})
			require.NoError(t, err)

			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL

			_, err = teslaSys.SetModes(ctx, types.BatteryModeLoad, types.SolarModeNoChange, types.ModesOptions{})
			require.NoError(t, err)
			assert.True(t, backupCalled)
			assert.Equal(t, 20.0, lastReq["backup_reserve_percent"])
		})

		t.Run("SolarExport State 1 Autonomous", func(t *testing.T) {
			touCalled := false
			modePayload := make(map[string]any)
			backupPayload := make(map[string]any)
			gridPayload := make(map[string]any)
			touPayload := make(map[string]any)

			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"backup_reserve_percent": 50.0,
							"default_real_mode":      "self_consumption",
							"components": map[string]any{
								"customer_preferred_export_rule":                 "battery_ok",
								"disallow_charge_from_grid_with_solar_installed": false,
							},
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"percentage_charged": 70.0,
						},
					})
				case "/api/1/energy_sites/1234/operation":
					json.NewDecoder(r.Body).Decode(&modePayload)
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				case "/api/1/energy_sites/1234/backup":
					json.NewDecoder(r.Body).Decode(&backupPayload)
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				case "/api/1/energy_sites/1234/grid_import_export":
					json.NewDecoder(r.Body).Decode(&gridPayload)
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				case "/api/1/energy_sites/1234/time_of_use_settings":
					touCalled = true
					json.NewDecoder(r.Body).Decode(&touPayload)
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{
				ESS:                 "tesla",
				ManageTOUSchedules:  true,
				MinBatterySOC:       20.0,
				GridChargeBatteries: true,
			})
			require.NoError(t, err)

			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL

			price := types.Price{
				DollarsPerKWH:                 0.45,
				GridUseDollarsPerKWH:          0.05,
				GenerationCreditDollarsPerKWH: 1.15,
				SeparateGenerationCredit:      true,
			}
			sched := &types.TOUSchedule{
				Periods: []types.TOUPeriod{
					{StartHour: 0, StartMinute: 0, EndHour: 14, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
					{StartHour: 14, StartMinute: 0, EndHour: 18, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeExport, Peak: true, ImportDollars: price.ImportRateDollars(), ExportDollars: price.ExportRateDollars(types.Settings{}, nil)},
					{StartHour: 18, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				},
			}
			changed, err := teslaSys.SetModes(ctx, types.BatteryModeLoad, types.SolarModeExport, types.ModesOptions{
				Schedule: sched,
			})
			require.NoError(t, err)
			assert.True(t, changed)
			assert.Equal(t, "autonomous", modePayload["default_real_mode"])
			assert.Equal(t, 20.0, backupPayload["backup_reserve_percent"])
			assert.Equal(t, "pv_only", gridPayload["customer_preferred_export_rule"])
			assert.True(t, touCalled)

			tariffContent := touPayload["tou_settings"].(map[string]any)["tariff_content_v2"].(map[string]any)
			energyCharges := tariffContent["energy_charges"].(map[string]any)["ALL_YEAR"].(map[string]any)["rates"].(map[string]any)
			sellRates := tariffContent["sell_tariff"].(map[string]any)["energy_charges"].(map[string]any)["ALL_YEAR"].(map[string]any)["rates"].(map[string]any)
			assert.Equal(t, 1.15, energyCharges["ON_PEAK"])
			assert.Equal(t, 0.0, energyCharges["OFF_PEAK"])
			assert.Equal(t, 1.15, sellRates["ON_PEAK"])
			assert.Equal(t, 0.0, sellRates["OFF_PEAK"])
		})

		t.Run("SolarExport State 2 Standby", func(t *testing.T) {
			touCalled := false
			modePayload := make(map[string]any)
			backupPayload := make(map[string]any)
			gridPayload := make(map[string]any)
			var currentTariffContent map[string]any
			currentMode := "self_consumption"
			currentReserve := 20.0
			currentExportRule := "battery_ok"

			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					resp := map[string]any{
						"backup_reserve_percent": currentReserve,
						"default_real_mode":      currentMode,
						"components": map[string]any{
							"customer_preferred_export_rule":                 currentExportRule,
							"disallow_charge_from_grid_with_solar_installed": false,
						},
					}
					if currentTariffContent != nil {
						resp["tariff_content_v2"] = currentTariffContent
					}
					json.NewEncoder(w).Encode(map[string]any{
						"response": resp,
					})
				case "/api/1/energy_sites/1234/live_status":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"percentage_charged": 65.4,
						},
					})
				case "/api/1/energy_sites/1234/operation":
					json.NewDecoder(r.Body).Decode(&modePayload)
					if m, ok := modePayload["default_real_mode"].(string); ok {
						currentMode = m
					}
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				case "/api/1/energy_sites/1234/backup":
					json.NewDecoder(r.Body).Decode(&backupPayload)
					if b, ok := backupPayload["backup_reserve_percent"].(float64); ok {
						currentReserve = b
					}
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				case "/api/1/energy_sites/1234/grid_import_export":
					json.NewDecoder(r.Body).Decode(&gridPayload)
					if g, ok := gridPayload["customer_preferred_export_rule"].(string); ok {
						currentExportRule = g
					}
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				case "/api/1/energy_sites/1234/time_of_use_settings":
					touCalled = true
					var payload map[string]any
					if err := json.NewDecoder(r.Body).Decode(&payload); err == nil {
						if tsMap, ok := payload["tou_settings"].(map[string]any); ok {
							if tc, ok := tsMap["tariff_content_v2"].(map[string]any); ok {
								currentTariffContent = tc
							}
						}
					}
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{
				ESS:                 "tesla",
				ManageTOUSchedules:  true,
				MinBatterySOC:       20.0,
				GridChargeBatteries: true,
			})
			require.NoError(t, err)

			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL

			sched := &types.TOUSchedule{
				Periods: []types.TOUPeriod{
					{StartHour: 0, StartMinute: 0, EndHour: 14, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
					{StartHour: 14, StartMinute: 0, EndHour: 18, EndMinute: 0, BatteryMode: types.BatteryModeStandby, SolarMode: types.SolarModeExport, Peak: true},
					{StartHour: 18, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				},
			}
			changed, err := teslaSys.SetModes(ctx, types.BatteryModeStandby, types.SolarModeExport, types.ModesOptions{
				Schedule: sched,
			})
			require.NoError(t, err)
			assert.True(t, changed)
			assert.Equal(t, "autonomous", modePayload["default_real_mode"], "mode should be updated to autonomous")
			assert.Equal(t, 65.0, backupPayload["backup_reserve_percent"], "reserve should lock to floor of current SOC")
			assert.Equal(t, "pv_only", gridPayload["customer_preferred_export_rule"])
			assert.True(t, touCalled)

			// Second call: already in autonomous mode, schedule matches -> TOU upload skipped
			touCalled = false
			changed2, err2 := teslaSys.SetModes(ctx, types.BatteryModeStandby, types.SolarModeExport, types.ModesOptions{
				Schedule: sched,
			})
			require.NoError(t, err2)
			assert.False(t, changed2)
			assert.False(t, touCalled, "TOU settings should not be re-uploaded when schedule is unchanged and already in autonomous mode")
		})

		t.Run("BatteryExport Autonomous Mode and BatteryOk", func(t *testing.T) {
			touCalled := false
			modePayload := make(map[string]any)
			backupPayload := make(map[string]any)
			gridPayload := make(map[string]any)
			currentMode := "self_consumption"
			currentReserve := 50.0
			currentExportRule := "pv_only"

			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"backup_reserve_percent": currentReserve,
							"default_real_mode":      currentMode,
							"components": map[string]any{
								"customer_preferred_export_rule":                 currentExportRule,
								"disallow_charge_from_grid_with_solar_installed": false,
							},
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"percentage_charged": 85.0,
						},
					})
				case "/api/1/energy_sites/1234/operation":
					json.NewDecoder(r.Body).Decode(&modePayload)
					if m, ok := modePayload["default_real_mode"].(string); ok {
						currentMode = m
					}
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				case "/api/1/energy_sites/1234/backup":
					json.NewDecoder(r.Body).Decode(&backupPayload)
					if b, ok := backupPayload["backup_reserve_percent"].(float64); ok {
						currentReserve = b
					}
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				case "/api/1/energy_sites/1234/grid_import_export":
					json.NewDecoder(r.Body).Decode(&gridPayload)
					if g, ok := gridPayload["customer_preferred_export_rule"].(string); ok {
						currentExportRule = g
					}
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				case "/api/1/energy_sites/1234/time_of_use_settings":
					touCalled = true
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{
				ESS:                 "tesla",
				ManageTOUSchedules:  true,
				MinBatterySOC:       20.0,
				GridChargeBatteries: true,
			})
			require.NoError(t, err)

			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL

			sched := &types.TOUSchedule{
				Periods: []types.TOUPeriod{
					{StartHour: 0, StartMinute: 0, EndHour: 14, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
					{StartHour: 14, StartMinute: 0, EndHour: 16, EndMinute: 0, BatteryMode: types.BatteryModeExport, SolarMode: types.SolarModeExport, Peak: true},
					{StartHour: 16, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				},
			}
			changed, err := teslaSys.SetModes(ctx, types.BatteryModeExport, types.SolarModeExport, types.ModesOptions{
				Schedule: sched,
			})
			require.NoError(t, err)
			assert.True(t, changed)
			assert.Equal(t, "autonomous", modePayload["default_real_mode"], "mode should be updated to autonomous")
			assert.Equal(t, 20.0, backupPayload["backup_reserve_percent"], "reserve should be set to minSOC")
			assert.Equal(t, "battery_ok", gridPayload["customer_preferred_export_rule"], "export rule should be battery_ok")
			assert.True(t, touCalled)
		})

		t.Run("BatteryExport Grid Rule Failure Aborts Without Entering Autonomous Mode", func(t *testing.T) {
			touCalled := false
			modeCalled := false
			backupCalled := false
			gridCalled := false
			currentMode := "self_consumption"
			currentReserve := 50.0
			currentExportRule := "pv_only"

			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"backup_reserve_percent": currentReserve,
							"default_real_mode":      currentMode,
							"components": map[string]any{
								"customer_preferred_export_rule":                 currentExportRule,
								"disallow_charge_from_grid_with_solar_installed": false,
							},
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"percentage_charged": 85.0,
						},
					})
				case "/api/1/energy_sites/1234/operation":
					modeCalled = true
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				case "/api/1/energy_sites/1234/backup":
					backupCalled = true
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				case "/api/1/energy_sites/1234/grid_import_export":
					gridCalled = true
					w.WriteHeader(http.StatusForbidden)
					json.NewEncoder(w).Encode(map[string]any{
						"error":             "permission_denied",
						"error_description": "battery export not allowed by utility",
					})
				case "/api/1/energy_sites/1234/time_of_use_settings":
					touCalled = true
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{
				ESS:                 "tesla",
				ManageTOUSchedules:  true,
				MinBatterySOC:       20.0,
				GridChargeBatteries: true,
			})
			require.NoError(t, err)

			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL

			sched := &types.TOUSchedule{
				Periods: []types.TOUPeriod{
					{StartHour: 0, StartMinute: 0, EndHour: 14, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
					{StartHour: 14, StartMinute: 0, EndHour: 16, EndMinute: 0, BatteryMode: types.BatteryModeExport, SolarMode: types.SolarModeExport, Peak: true},
					{StartHour: 16, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				},
			}
			changed, err := teslaSys.SetModes(ctx, types.BatteryModeExport, types.SolarModeExport, types.ModesOptions{
				Schedule: sched,
			})
			require.Error(t, err, "SetModes should return error when grid_import_export fails")
			assert.False(t, changed)
			assert.True(t, gridCalled, "grid_import_export should have been attempted")
			assert.False(t, modeCalled, "operation mode should NOT be updated to autonomous if grid rule fails")
			assert.False(t, touCalled, "TOU settings should NOT be uploaded if grid rule fails")
			assert.False(t, backupCalled, "backup reserve should NOT be updated if grid rule fails")
			assert.Equal(t, "pv_only", teslaSys.siteInfoCache.Components.CustomerPreferredExportRule, "cache should retain original export rule on failure")
		})

		t.Run("SetModes Manual Schedule Only Updated When Export Required", func(t *testing.T) {
			touCalled := false
			modeCalled := false

			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"backup_reserve_percent": 20.0,
							"default_real_mode":      "self_consumption",
							"components": map[string]any{
								"customer_preferred_export_rule":                 "pv_only",
								"disallow_charge_from_grid_with_solar_installed": false,
							},
							"tariff_content_v2": map[string]any{
								"utility": "PG&E",
								"name":    "E-TOU-C",
							},
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"percentage_charged": 85.0,
						},
					})
				case "/api/1/energy_sites/1234/operation":
					modeCalled = true
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				case "/api/1/energy_sites/1234/time_of_use_settings":
					touCalled = true
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{
				ESS:                 "tesla",
				ManageTOUSchedules:  true,
				MinBatterySOC:       20.0,
				GridChargeBatteries: true,
				GridExportSolar:     true,
			})
			require.NoError(t, err)

			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL

			sched := &types.TOUSchedule{
				Periods: []types.TOUPeriod{
					{StartHour: 0, StartMinute: 0, EndHour: 14, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
					{StartHour: 14, StartMinute: 0, EndHour: 16, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeExport, Peak: true},
					{StartHour: 16, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				},
			}

			// 1. When in BatteryModeLoad and SolarModeAny (no export required), manual schedule must NOT be updated
			changed, err := teslaSys.SetModes(ctx, types.BatteryModeLoad, types.SolarModeAny, types.ModesOptions{
				Schedule: sched,
			})
			require.NoError(t, err)
			assert.False(t, changed)
			assert.False(t, touCalled, "time_of_use_settings must NOT be called when export is not required and schedule is manual")
			assert.False(t, modeCalled)

			// 2. When in BatteryModeLoad and SolarModeExport (export required), schedule MUST be updated
			changed2, err2 := teslaSys.SetModes(ctx, types.BatteryModeLoad, types.SolarModeExport, types.ModesOptions{
				Schedule: sched,
			})
			require.NoError(t, err2)
			assert.True(t, changed2)
			assert.True(t, touCalled, "time_of_use_settings MUST be called when export is required")
			assert.True(t, modeCalled)
		})

		t.Run("SolarExport Schedule Tariff Payload Verification", func(t *testing.T) {
			sched := &types.TOUSchedule{
				Periods: []types.TOUPeriod{
					{
						StartHour:     0,
						StartMinute:   0,
						EndHour:       14,
						EndMinute:     0,
						ImportDollars: 0.0,
						ExportDollars: 0.0,
						BatteryMode:   types.BatteryModeLoad,
						SolarMode:     types.SolarModeAny,
						Peak:          false,
					},
					{
						StartHour:     14,
						StartMinute:   0,
						EndHour:       18,
						EndMinute:     0,
						ImportDollars: 0.0,
						ExportDollars: 0.0,
						BatteryMode:   types.BatteryModeExport,
						SolarMode:     types.SolarModeExport,
						Peak:          true,
					},
					{
						StartHour:     18,
						StartMinute:   0,
						EndHour:       24,
						EndMinute:     0,
						ImportDollars: 0.0,
						ExportDollars: 0.0,
						BatteryMode:   types.BatteryModeLoad,
						SolarMode:     types.SolarModeAny,
						Peak:          false,
					},
				},
			}

			t.Run("Periods and Default Rates", func(t *testing.T) {
				payload := buildTeslaTOUTariffPayload(sched)
				require.NotNil(t, payload)

				touSettings, ok := payload["tou_settings"].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, "economics", touSettings["optimization_strategy"])
				tariffContent, ok := touSettings["tariff_content_v2"].(map[string]any)
				require.True(t, ok)

				energyCharges, ok := tariffContent["energy_charges"].(map[string]any)
				require.True(t, ok)
				allYearCharges, ok := energyCharges["ALL_YEAR"].(map[string]any)
				require.True(t, ok)
				buyRates, ok := allYearCharges["rates"].(map[string]float64)
				require.True(t, ok)
				assert.Equal(t, 0.15, buyRates["ON_PEAK"])
				assert.Equal(t, 0.0, buyRates["OFF_PEAK"])

				sellTariff, ok := tariffContent["sell_tariff"].(map[string]any)
				require.True(t, ok)
				sellEnergyCharges, ok := sellTariff["energy_charges"].(map[string]any)
				require.True(t, ok)
				sellAllYearCharges, ok := sellEnergyCharges["ALL_YEAR"].(map[string]any)
				require.True(t, ok)
				sellRates, ok := sellAllYearCharges["rates"].(map[string]float64)
				require.True(t, ok)
				assert.Equal(t, 0.15, sellRates["ON_PEAK"])
				assert.Equal(t, 0.0, sellRates["OFF_PEAK"])

				seasons, ok := sellTariff["seasons"].(map[string]any)
				require.True(t, ok)
				allYearSeason, ok := seasons["ALL_YEAR"].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, 1, allYearSeason["fromMonth"])
				assert.Equal(t, 1, allYearSeason["fromDay"])
				assert.Equal(t, 12, allYearSeason["toMonth"])
				assert.Equal(t, 31, allYearSeason["toDay"])

				touPeriods, ok := allYearSeason["tou_periods"].(map[string]any)
				require.True(t, ok)

				onPeak, ok := touPeriods["ON_PEAK"].(map[string]any)
				require.True(t, ok)
				onPeakPeriods, ok := onPeak["periods"].([]map[string]any)
				require.True(t, ok)
				if assert.Len(t, onPeakPeriods, 1) {
					assert.Equal(t, 14, onPeakPeriods[0]["fromHour"])
					assert.Equal(t, 0, onPeakPeriods[0]["fromMinute"])
					assert.Equal(t, 18, onPeakPeriods[0]["toHour"])
					assert.Equal(t, 0, onPeakPeriods[0]["toMinute"])
				}

				offPeak, ok := touPeriods["OFF_PEAK"].(map[string]any)
				require.True(t, ok)
				offPeakPeriods, ok := offPeak["periods"].([]map[string]any)
				require.True(t, ok)
				if assert.Len(t, offPeakPeriods, 2) {
					// Period 1: 0 to 14
					assert.Equal(t, 0, offPeakPeriods[0]["fromHour"])
					assert.Equal(t, 14, offPeakPeriods[0]["toHour"])
					// Period 2: 18 to 0 (midnight)
					assert.Equal(t, 18, offPeakPeriods[1]["fromHour"])
					assert.Equal(t, 0, offPeakPeriods[1]["toHour"])
				}
			})

			t.Run("Actual Rates Above Minimum Spread", func(t *testing.T) {
				price := types.Price{
					DollarsPerKWH:        0.40,
					GridUseDollarsPerKWH: 0.05,
				}
				customSched := &types.TOUSchedule{
					Periods: []types.TOUPeriod{
						{
							StartHour:     0,
							StartMinute:   0,
							EndHour:       14,
							EndMinute:     0,
							ImportDollars: 0.10,
							ExportDollars: 0.05,
							Peak:          false,
						},
						{
							StartHour:     14,
							StartMinute:   0,
							EndHour:       18,
							EndMinute:     0,
							ImportDollars: price.ImportRateDollars(),
							ExportDollars: price.ExportRateDollars(types.Settings{}, nil),
							Peak:          true,
						},
						{
							StartHour:     18,
							StartMinute:   0,
							EndHour:       24,
							EndMinute:     0,
							ImportDollars: 0.10,
							ExportDollars: 0.05,
							Peak:          false,
						},
					},
				}
				payload := buildTeslaTOUTariffPayload(customSched)
				require.NotNil(t, payload)

				touSettings := payload["tou_settings"].(map[string]any)
				assert.Equal(t, "economics", touSettings["optimization_strategy"])
				tariffContent := touSettings["tariff_content_v2"].(map[string]any)
				buyRates := tariffContent["energy_charges"].(map[string]any)["ALL_YEAR"].(map[string]any)["rates"].(map[string]float64)
				sellRates := tariffContent["sell_tariff"].(map[string]any)["energy_charges"].(map[string]any)["ALL_YEAR"].(map[string]any)["rates"].(map[string]float64)

				// Buy rate: 0.40 + 0.05 = 0.45; Sell rate: 0.40; peakRate = max(0.45, 0.40, 0.10+0.15, 0.15) = 0.45
				assert.Equal(t, 0.45, buyRates["ON_PEAK"])
				assert.Equal(t, 0.10, buyRates["OFF_PEAK"])
				assert.Equal(t, 0.45, sellRates["ON_PEAK"])
				assert.Equal(t, 0.05, sellRates["OFF_PEAK"])
			})

			t.Run("Artificially Raised Rates When Below Minimum Spread", func(t *testing.T) {
				price := types.Price{
					DollarsPerKWH:        0.04,
					GridUseDollarsPerKWH: 0.02,
				}
				customSched := &types.TOUSchedule{
					Periods: []types.TOUPeriod{
						{
							StartHour:     0,
							StartMinute:   0,
							EndHour:       14,
							EndMinute:     0,
							ImportDollars: 0.0,
							ExportDollars: 0.0,
							Peak:          false,
						},
						{
							StartHour:     14,
							StartMinute:   0,
							EndHour:       18,
							EndMinute:     0,
							ImportDollars: price.ImportRateDollars(),
							ExportDollars: price.ExportRateDollars(types.Settings{}, nil),
							Peak:          true,
						},
						{
							StartHour:     18,
							StartMinute:   0,
							EndHour:       24,
							EndMinute:     0,
							ImportDollars: 0.0,
							ExportDollars: 0.0,
							Peak:          false,
						},
					},
				}
				payload := buildTeslaTOUTariffPayload(customSched)
				require.NotNil(t, payload)

				touSettings := payload["tou_settings"].(map[string]any)
				tariffContent := touSettings["tariff_content_v2"].(map[string]any)
				buyRates := tariffContent["energy_charges"].(map[string]any)["ALL_YEAR"].(map[string]any)["rates"].(map[string]float64)
				sellRates := tariffContent["sell_tariff"].(map[string]any)["energy_charges"].(map[string]any)["ALL_YEAR"].(map[string]any)["rates"].(map[string]float64)

				// Buy rate 0.06 < 0.15, should be raised to 0.15
				assert.Equal(t, 0.15, buyRates["ON_PEAK"])
				assert.Equal(t, 0.0, buyRates["OFF_PEAK"])
				// Sell rate 0.04 < 0.15, should be raised to 0.15
				assert.Equal(t, 0.15, sellRates["ON_PEAK"])
				assert.Equal(t, 0.0, sellRates["OFF_PEAK"])
			})

			t.Run("Negative Rates Artificially Raised", func(t *testing.T) {
				price := types.Price{
					DollarsPerKWH:        -0.05,
					GridUseDollarsPerKWH: 0.02,
				}
				customSched := &types.TOUSchedule{
					Periods: []types.TOUPeriod{
						{
							StartHour:     0,
							StartMinute:   0,
							EndHour:       14,
							EndMinute:     0,
							ImportDollars: 0.0,
							ExportDollars: 0.0,
							Peak:          false,
						},
						{
							StartHour:     14,
							StartMinute:   0,
							EndHour:       18,
							EndMinute:     0,
							ImportDollars: price.ImportRateDollars(),
							ExportDollars: price.ExportRateDollars(types.Settings{}, nil),
							Peak:          true,
						},
						{
							StartHour:     18,
							StartMinute:   0,
							EndHour:       24,
							EndMinute:     0,
							ImportDollars: 0.0,
							ExportDollars: 0.0,
							Peak:          false,
						},
					},
				}
				payload := buildTeslaTOUTariffPayload(customSched)
				require.NotNil(t, payload)

				touSettings := payload["tou_settings"].(map[string]any)
				tariffContent := touSettings["tariff_content_v2"].(map[string]any)
				buyRates := tariffContent["energy_charges"].(map[string]any)["ALL_YEAR"].(map[string]any)["rates"].(map[string]float64)
				sellRates := tariffContent["sell_tariff"].(map[string]any)["energy_charges"].(map[string]any)["ALL_YEAR"].(map[string]any)["rates"].(map[string]float64)

				assert.Equal(t, 0.15, buyRates["ON_PEAK"])
				assert.Equal(t, 0.0, buyRates["OFF_PEAK"])
				assert.Equal(t, 0.15, sellRates["ON_PEAK"])
				assert.Equal(t, 0.0, sellRates["OFF_PEAK"])
			})

			t.Run("Cross Midnight Tariff and Schedule Matching", func(t *testing.T) {
				cmSched := &types.TOUSchedule{
					Periods: []types.TOUPeriod{
						{
							StartHour:     0,
							StartMinute:   0,
							EndHour:       2,
							EndMinute:     0,
							ImportDollars: 0.0,
							ExportDollars: 0.0,
							BatteryMode:   types.BatteryModeExport,
							SolarMode:     types.SolarModeExport,
							Peak:          true,
						},
						{
							StartHour:     2,
							StartMinute:   0,
							EndHour:       22,
							EndMinute:     0,
							ImportDollars: 0.0,
							ExportDollars: 0.0,
							BatteryMode:   types.BatteryModeLoad,
							SolarMode:     types.SolarModeAny,
							Peak:          false,
						},
						{
							StartHour:     22,
							StartMinute:   0,
							EndHour:       24,
							EndMinute:     0,
							ImportDollars: 0.0,
							ExportDollars: 0.0,
							BatteryMode:   types.BatteryModeExport,
							SolarMode:     types.SolarModeExport,
							Peak:          true,
						},
					},
				}

				payload := buildTeslaTOUTariffPayload(cmSched)
				require.NotNil(t, payload)

				touSettings := payload["tou_settings"].(map[string]any)
				tariffContent := touSettings["tariff_content_v2"].(map[string]any)
				seasons := tariffContent["seasons"].(map[string]any)
				energyCharges := tariffContent["energy_charges"].(map[string]any)

				// Single ALL_YEAR season
				allYearSeason, ok := seasons["ALL_YEAR"].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, 1, allYearSeason["fromMonth"])
				assert.Equal(t, 1, allYearSeason["fromDay"])
				assert.Equal(t, 12, allYearSeason["toMonth"])
				assert.Equal(t, 31, allYearSeason["toDay"])

				allYearTou := allYearSeason["tou_periods"].(map[string]any)
				onPeak := allYearTou["ON_PEAK"].(map[string]any)["periods"].([]map[string]any)
				if assert.Len(t, onPeak, 2) {
					// Window 1: 00:00 to 02:00
					assert.Equal(t, 0, onPeak[0]["fromHour"])
					assert.Equal(t, 0, onPeak[0]["fromMinute"])
					assert.Equal(t, 2, onPeak[0]["toHour"])
					assert.Equal(t, 0, onPeak[0]["toMinute"])
					// Window 2: 22:00 to 00:00 (midnight)
					assert.Equal(t, 22, onPeak[1]["fromHour"])
					assert.Equal(t, 0, onPeak[1]["fromMinute"])
					assert.Equal(t, 0, onPeak[1]["toHour"])
					assert.Equal(t, 0, onPeak[1]["toMinute"])
				}

				offPeak := allYearTou["OFF_PEAK"].(map[string]any)["periods"].([]map[string]any)
				if assert.Len(t, offPeak, 1) {
					// Window: 02:00 to 22:00
					assert.Equal(t, 2, offPeak[0]["fromHour"])
					assert.Equal(t, 0, offPeak[0]["fromMinute"])
					assert.Equal(t, 22, offPeak[0]["toHour"])
					assert.Equal(t, 0, offPeak[0]["toMinute"])
				}

				allYearRates := energyCharges["ALL_YEAR"].(map[string]any)["rates"].(map[string]float64)
				assert.Equal(t, 0.15, allYearRates["ON_PEAK"])
				assert.Equal(t, 0.0, allYearRates["OFF_PEAK"])

				// Verify isTeslaScheduleMatch:
				// A. Exact schedule matches
				assert.True(t, isTeslaScheduleMatch(tariffContent, cmSched, time.Time{}),
					"should match identical schedule")

				// B. Modified period time (e.g. 03:00 instead of 02:00) -> no match
				diffTimeSched := &types.TOUSchedule{
					Periods: []types.TOUPeriod{
						{StartHour: 0, StartMinute: 0, EndHour: 3, EndMinute: 0, BatteryMode: types.BatteryModeExport, SolarMode: types.SolarModeExport, Peak: true},
						{StartHour: 3, StartMinute: 0, EndHour: 22, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
						{StartHour: 22, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeExport, SolarMode: types.SolarModeExport, Peak: true},
					},
				}
				assert.False(t, isTeslaScheduleMatch(tariffContent, diffTimeSched, time.Time{}),
					"should not match different period times")

				// C. Different rate (> $0.01) -> no match
				diffRateSched := &types.TOUSchedule{
					Periods: []types.TOUPeriod{
						{StartHour: 0, StartMinute: 0, EndHour: 2, EndMinute: 0, ImportDollars: 0.30, ExportDollars: 0.30, BatteryMode: types.BatteryModeExport, SolarMode: types.SolarModeExport, Peak: true},
						{StartHour: 2, StartMinute: 0, EndHour: 22, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
						{StartHour: 22, StartMinute: 0, EndHour: 24, EndMinute: 0, ImportDollars: 0.30, ExportDollars: 0.30, BatteryMode: types.BatteryModeExport, SolarMode: types.SolarModeExport, Peak: true},
					},
				}
				assert.False(t, isTeslaScheduleMatch(tariffContent, diffRateSched, time.Time{}),
					"should not match different rates")

				// D. Customer utility tariff (non-RateRudder) -> no match
				customerTariff := map[string]any{
					"name":    "E-TOU-C",
					"utility": "PG&E",
					"seasons": seasons,
				}
				assert.False(t, isTeslaScheduleMatch(customerTariff, cmSched, time.Time{}),
					"customer utility tariff must not match RateRudder schedule")

				// E. Nil schedule or nil tariff -> no match
				assert.False(t, isTeslaScheduleMatch(nil, cmSched, time.Time{}))
				assert.False(t, isTeslaScheduleMatch(tariffContent, nil, time.Time{}))
			})

			t.Run("3-Tier Tariff Payload and Matching", func(t *testing.T) {
				threeTierSched := &types.TOUSchedule{
					Periods: []types.TOUPeriod{
						{
							StartHour:     0,
							StartMinute:   0,
							EndHour:       6,
							EndMinute:     0,
							ImportDollars: 0.08,
							ExportDollars: 0.04,
							BatteryMode:   types.BatteryModeLoad,
							SolarMode:     types.SolarModeAny,
							Peak:          false,
						},
						{
							StartHour:     6,
							StartMinute:   0,
							EndHour:       16,
							EndMinute:     0,
							ImportDollars: 0.18,
							ExportDollars: 0.08,
							BatteryMode:   types.BatteryModeLoad,
							SolarMode:     types.SolarModeAny,
							Peak:          false,
						},
						{
							StartHour:     16,
							StartMinute:   0,
							EndHour:       21,
							EndMinute:     0,
							ImportDollars: 0.45,
							ExportDollars: 0.40,
							BatteryMode:   types.BatteryModeExport,
							SolarMode:     types.SolarModeExport,
							Peak:          true,
						},
						{
							StartHour:     21,
							StartMinute:   0,
							EndHour:       24,
							EndMinute:     0,
							ImportDollars: 0.18,
							ExportDollars: 0.08,
							BatteryMode:   types.BatteryModeLoad,
							SolarMode:     types.SolarModeAny,
							Peak:          false,
						},
					},
				}

				payload := buildTeslaTOUTariffPayload(threeTierSched)
				require.NotNil(t, payload)

				touSettings := payload["tou_settings"].(map[string]any)
				tariffContent := touSettings["tariff_content_v2"].(map[string]any)
				seasons := tariffContent["seasons"].(map[string]any)
				energyCharges := tariffContent["energy_charges"].(map[string]any)
				sellEnergyCharges := tariffContent["sell_tariff"].(map[string]any)["energy_charges"].(map[string]any)

				allYearTou := seasons["ALL_YEAR"].(map[string]any)["tou_periods"].(map[string]any)
				require.Contains(t, allYearTou, "SUPER_OFF_PEAK")
				require.Contains(t, allYearTou, "OFF_PEAK")
				require.Contains(t, allYearTou, "ON_PEAK")
				require.NotContains(t, allYearTou, "PARTIAL_PEAK")

				buyRates := energyCharges["ALL_YEAR"].(map[string]any)["rates"].(map[string]float64)
				sellRates := sellEnergyCharges["ALL_YEAR"].(map[string]any)["rates"].(map[string]float64)

				assert.Equal(t, 0.08, buyRates["SUPER_OFF_PEAK"])
				assert.Equal(t, 0.04, sellRates["SUPER_OFF_PEAK"])
				assert.Equal(t, 0.18, buyRates["OFF_PEAK"])
				assert.Equal(t, 0.08, sellRates["OFF_PEAK"])
				assert.Equal(t, 0.45, buyRates["ON_PEAK"])
				assert.Equal(t, 0.45, sellRates["ON_PEAK"])

				// Verify monotonicity: SUPER_OFF_PEAK < OFF_PEAK < ON_PEAK
				assert.Less(t, buyRates["SUPER_OFF_PEAK"], buyRates["OFF_PEAK"])
				assert.Less(t, buyRates["OFF_PEAK"], buyRates["ON_PEAK"])

				// Round-trip matching
				assert.True(t, isTeslaScheduleMatch(tariffContent, threeTierSched, time.Time{}),
					"3-tier schedule should round-trip match via isTeslaScheduleMatch")
			})

			t.Run("4-Tier Tariff Payload and Matching", func(t *testing.T) {
				fourTierSched := &types.TOUSchedule{
					Periods: []types.TOUPeriod{
						{
							StartHour:     0,
							StartMinute:   0,
							EndHour:       6,
							EndMinute:     0,
							ImportDollars: 0.05,
							ExportDollars: 0.02,
							BatteryMode:   types.BatteryModeLoad,
							SolarMode:     types.SolarModeAny,
							Peak:          false,
						},
						{
							StartHour:     6,
							StartMinute:   0,
							EndHour:       14,
							EndMinute:     0,
							ImportDollars: 0.12,
							ExportDollars: 0.05,
							BatteryMode:   types.BatteryModeLoad,
							SolarMode:     types.SolarModeAny,
							Peak:          false,
						},
						{
							StartHour:     14,
							StartMinute:   0,
							EndHour:       18,
							EndMinute:     0,
							ImportDollars: 0.22,
							ExportDollars: 0.10,
							BatteryMode:   types.BatteryModeLoad,
							SolarMode:     types.SolarModeAny,
							Peak:          false,
						},
						{
							StartHour:     18,
							StartMinute:   0,
							EndHour:       22,
							EndMinute:     0,
							ImportDollars: 0.45,
							ExportDollars: 0.45,
							BatteryMode:   types.BatteryModeExport,
							SolarMode:     types.SolarModeExport,
							Peak:          true,
						},
						{
							StartHour:     22,
							StartMinute:   0,
							EndHour:       24,
							EndMinute:     0,
							ImportDollars: 0.12,
							ExportDollars: 0.05,
							BatteryMode:   types.BatteryModeLoad,
							SolarMode:     types.SolarModeAny,
							Peak:          false,
						},
					},
				}

				payload := buildTeslaTOUTariffPayload(fourTierSched)
				require.NotNil(t, payload)

				touSettings := payload["tou_settings"].(map[string]any)
				tariffContent := touSettings["tariff_content_v2"].(map[string]any)
				seasons := tariffContent["seasons"].(map[string]any)
				energyCharges := tariffContent["energy_charges"].(map[string]any)
				sellEnergyCharges := tariffContent["sell_tariff"].(map[string]any)["energy_charges"].(map[string]any)

				allYearTou := seasons["ALL_YEAR"].(map[string]any)["tou_periods"].(map[string]any)
				require.Contains(t, allYearTou, "SUPER_OFF_PEAK")
				require.Contains(t, allYearTou, "OFF_PEAK")
				require.Contains(t, allYearTou, "PARTIAL_PEAK")
				require.Contains(t, allYearTou, "ON_PEAK")

				buyRates := energyCharges["ALL_YEAR"].(map[string]any)["rates"].(map[string]float64)
				sellRates := sellEnergyCharges["ALL_YEAR"].(map[string]any)["rates"].(map[string]float64)

				assert.Equal(t, 0.05, buyRates["SUPER_OFF_PEAK"])
				assert.Equal(t, 0.02, sellRates["SUPER_OFF_PEAK"])
				assert.Equal(t, 0.12, buyRates["OFF_PEAK"])
				assert.Equal(t, 0.05, sellRates["OFF_PEAK"])
				assert.Equal(t, 0.22, buyRates["PARTIAL_PEAK"])
				assert.Equal(t, 0.10, sellRates["PARTIAL_PEAK"])
				assert.Equal(t, 0.45, buyRates["ON_PEAK"])
				assert.Equal(t, 0.45, sellRates["ON_PEAK"])

				// Verify 4-tier monotonic order: SUPER_OFF_PEAK < OFF_PEAK < PARTIAL_PEAK < ON_PEAK
				assert.Less(t, buyRates["SUPER_OFF_PEAK"], buyRates["OFF_PEAK"])
				assert.Less(t, buyRates["OFF_PEAK"], buyRates["PARTIAL_PEAK"])
				assert.Less(t, buyRates["PARTIAL_PEAK"], buyRates["ON_PEAK"])

				// Round-trip matching
				assert.True(t, isTeslaScheduleMatch(tariffContent, fourTierSched, time.Time{}),
					"4-tier schedule should round-trip match via isTeslaScheduleMatch")
			})

			t.Run("ComEd Dynamic Hourly Schedule 4-Tier Mapping and Matching", func(t *testing.T) {
				// Simulating ComEd coalesced 5-block schedule from 24 hourly prices
				comedSched := &types.TOUSchedule{
					Periods: []types.TOUPeriod{
						{
							StartHour:     0,
							StartMinute:   0,
							EndHour:       6,
							EndMinute:     0,
							ImportDollars: 0.0245,
							ExportDollars: 0.0196,
							BatteryMode:   types.BatteryModeLoad,
							SolarMode:     types.SolarModeAny,
							Peak:          false,
						},
						{
							StartHour:     6,
							StartMinute:   0,
							EndHour:       14,
							EndMinute:     0,
							ImportDollars: 0.0664,
							ExportDollars: 0.0531,
							BatteryMode:   types.BatteryModeLoad,
							SolarMode:     types.SolarModeAny,
							Peak:          false,
						},
						{
							StartHour:     14,
							StartMinute:   0,
							EndHour:       17,
							EndMinute:     0,
							ImportDollars: 0.1177,
							ExportDollars: 0.0942,
							BatteryMode:   types.BatteryModeLoad,
							SolarMode:     types.SolarModeAny,
							Peak:          false,
						},
						{
							StartHour:     17,
							StartMinute:   0,
							EndHour:       21,
							EndMinute:     0,
							ImportDollars: 0.3785,
							ExportDollars: 0.3028,
							BatteryMode:   types.BatteryModeLoad,
							SolarMode:     types.SolarModeAny,
							Peak:          true,
						},
						{
							StartHour:     21,
							StartMinute:   0,
							EndHour:       24,
							EndMinute:     0,
							ImportDollars: 0.0617,
							ExportDollars: 0.0494,
							BatteryMode:   types.BatteryModeLoad,
							SolarMode:     types.SolarModeAny,
							Peak:          false,
						},
					},
				}

				payload := buildTeslaTOUTariffPayload(comedSched)
				require.NotNil(t, payload)

				touSettings := payload["tou_settings"].(map[string]any)
				tariffContent := touSettings["tariff_content_v2"].(map[string]any)
				seasons := tariffContent["seasons"].(map[string]any)
				energyCharges := tariffContent["energy_charges"].(map[string]any)

				allYearTou := seasons["ALL_YEAR"].(map[string]any)["tou_periods"].(map[string]any)
				require.Contains(t, allYearTou, "SUPER_OFF_PEAK")
				require.Contains(t, allYearTou, "OFF_PEAK")
				require.Contains(t, allYearTou, "PARTIAL_PEAK")
				require.Contains(t, allYearTou, "ON_PEAK")

				buyRates := energyCharges["ALL_YEAR"].(map[string]any)["rates"].(map[string]float64)

				// Overnight dip goes to SUPER_OFF_PEAK
				assert.InDelta(t, 0.0245, buyRates["SUPER_OFF_PEAK"], 0.0001)

				// Daytime and night baseline (0.0664 and 0.0617) clustered into OFF_PEAK
				assert.InDelta(t, (0.0664*8.0+0.0617*3.0)/11.0, buyRates["OFF_PEAK"], 0.0001)

				// Afternoon shoulder (0.1177) goes to PARTIAL_PEAK
				assert.InDelta(t, 0.1177, buyRates["PARTIAL_PEAK"], 0.0001)

				// Peak window (0.3785) goes to ON_PEAK
				assert.InDelta(t, 0.3785, buyRates["ON_PEAK"], 0.0001)

				// Verify monotonicity
				assert.Less(t, buyRates["SUPER_OFF_PEAK"], buyRates["OFF_PEAK"])
				assert.Less(t, buyRates["OFF_PEAK"], buyRates["PARTIAL_PEAK"])
				assert.Less(t, buyRates["PARTIAL_PEAK"], buyRates["ON_PEAK"])

				// Round-trip matching
				assert.True(t, isTeslaScheduleMatch(tariffContent, comedSched, time.Time{}),
					"ComEd dynamic schedule should round-trip match via isTeslaScheduleMatch")
			})
		})
	})

	t.Run("doGETRequest Decode Failures", func(t *testing.T) {
		t.Run("Envelope unmarshal failure", func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write([]byte(`"envelope-error"`))
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)

			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL

			var res teslaSiteInfoResponse
			err = teslaSys.doGETRequest(ctx, "api/1/energy_sites/1234/site_info", nil, &res)
			require.Error(t, err)
			assert.ErrorContains(t, err, "failed to decode tesla envelope")
		})

		t.Run("Empty string response returns errTeslaEmptyResponse", func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write([]byte(`{"response": ""}`))
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)

			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL

			var res teslaSiteInfoResponse
			err = teslaSys.doGETRequest(ctx, "api/1/energy_sites/1234/site_info", nil, &res)
			require.Error(t, err)
			assert.ErrorIs(t, err, errTeslaEmptyResponse)
		})

		t.Run("Null response returns errTeslaEmptyResponse", func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write([]byte(`{"response": null}`))
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)

			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL

			var res teslaSiteInfoResponse
			err = teslaSys.doGETRequest(ctx, "api/1/energy_sites/1234/site_info", nil, &res)
			require.Error(t, err)
			assert.ErrorIs(t, err, errTeslaEmptyResponse)
		})

		t.Run("Target unmarshal failure (unexpected non-empty string)", func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write([]byte(`{"response": "unexpected"}`))
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)

			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL

			var res teslaSiteInfoResponse
			err = teslaSys.doGETRequest(ctx, "api/1/energy_sites/1234/site_info", nil, &res)
			require.Error(t, err)
			assert.ErrorContains(t, err, "failed to decode tesla response")
		})
	})

	t.Run("GetStatus 424 Retry Success", func(t *testing.T) {
		calls := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				w.WriteHeader(http.StatusOK)
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 20.0,
						"nameplate_energy":       27000.0,
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				calls++
				if calls < 3 {
					w.WriteHeader(424)
					w.Write([]byte(`{"error": "failed_dependency", "error_description": "device offline"}`))
					return
				}
				w.WriteHeader(http.StatusOK)
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"solar_power":        1200.0,
						"battery_power":      -500.0,
						"grid_power":         700.0,
						"load_power":         1400.0,
						"percentage_charged": 55.4,
						"grid_status":        "Active",
						"island_status":      "on_grid",
						"storm_mode_active":  true,
					},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		if assert.NoError(t, err) {
			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL
			teslaSys.retryDelay1 = 1 * time.Millisecond
			teslaSys.retryDelay2 = 1 * time.Millisecond

			status, err := sys.GetStatus(ctx)
			if assert.NoError(t, err) {
				assert.Equal(t, 55.4, status.BatterySOC)
				assert.Equal(t, 3, calls)
			}
		}
	})

	t.Run("GetStatus 424 Retry Failure", func(t *testing.T) {
		calls := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				w.WriteHeader(http.StatusOK)
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 20.0,
						"nameplate_energy":       27000.0,
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				calls++
				w.WriteHeader(424)
				w.Write([]byte(`{"error": "failed_dependency", "error_description": "device offline"}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		if assert.NoError(t, err) {
			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL
			teslaSys.retryDelay1 = 1 * time.Millisecond
			teslaSys.retryDelay2 = 1 * time.Millisecond

			_, err := sys.GetStatus(ctx)
			assert.Error(t, err)
			assert.Equal(t, 3, calls)
		}
	})

	t.Run("getSiteInfo 500 Retry Success", func(t *testing.T) {
		calls := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/1/energy_sites/1234/site_info" {
				calls++
				if calls < 3 {
					w.WriteHeader(http.StatusInternalServerError)
					w.Write([]byte(`{"error": "internal_error", "error_description": "server error"}`))
					return
				}
				w.WriteHeader(http.StatusOK)
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 20.0,
						"nameplate_energy":       27000.0,
					},
				})
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL
		teslaSys.retryDelay1 = 1 * time.Millisecond
		teslaSys.retryDelay2 = 1 * time.Millisecond

		res, err := teslaSys.getSiteInfo(ctx)
		require.NoError(t, err)
		assert.Equal(t, 20.0, res.BackupReservePercent)
		assert.Equal(t, 3, calls)
	})

	t.Run("getSiteInfo 500 Retry Failure", func(t *testing.T) {
		calls := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/1/energy_sites/1234/site_info" {
				calls++
				w.WriteHeader(http.StatusInternalServerError)
				w.Write([]byte(`{"error": "internal_error", "error_description": "server error"}`))
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL
		teslaSys.retryDelay1 = 1 * time.Millisecond
		teslaSys.retryDelay2 = 1 * time.Millisecond

		_, err = teslaSys.getSiteInfo(ctx)
		require.Error(t, err)
		assert.Equal(t, 3, calls)
	})

	t.Run("GetStatus Empty Response Retry Success", func(t *testing.T) {
		calls := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				w.WriteHeader(http.StatusOK)
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 20.0,
						"nameplate_energy":       27000.0,
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				calls++
				if calls < 3 {
					w.WriteHeader(http.StatusOK)
					w.Write([]byte(`{"response":""}`))
					return
				}
				w.WriteHeader(http.StatusOK)
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"solar_power":        1200.0,
						"battery_power":      -500.0,
						"grid_power":         700.0,
						"load_power":         1400.0,
						"percentage_charged": 55.4,
						"grid_status":        "Active",
						"island_status":      "on_grid",
					},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL
		teslaSys.retryDelay1 = 1 * time.Millisecond
		teslaSys.retryDelay2 = 1 * time.Millisecond

		status, err := sys.GetStatus(ctx)
		require.NoError(t, err)
		assert.Equal(t, 55.4, status.BatterySOC)
		assert.Equal(t, 3, calls)
	})

	t.Run("GetStatus Empty Response Retry Failure", func(t *testing.T) {
		calls := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				w.WriteHeader(http.StatusOK)
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 20.0,
						"nameplate_energy":       27000.0,
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				calls++
				w.WriteHeader(http.StatusOK)
				w.Write([]byte(`{"response":""}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL
		teslaSys.retryDelay1 = 1 * time.Millisecond
		teslaSys.retryDelay2 = 1 * time.Millisecond

		_, err = sys.GetStatus(ctx)
		require.Error(t, err)
		assert.ErrorIs(t, err, errTeslaEmptyResponse)
		assert.Equal(t, 3, calls)
	})

	t.Run("getSiteInfo Empty Response Retry Success", func(t *testing.T) {
		calls := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/1/energy_sites/1234/site_info" {
				calls++
				if calls < 3 {
					w.WriteHeader(http.StatusOK)
					w.Write([]byte(`{"response":""}`))
					return
				}
				w.WriteHeader(http.StatusOK)
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 20.0,
						"nameplate_energy":       27000.0,
					},
				})
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL
		teslaSys.retryDelay1 = 1 * time.Millisecond
		teslaSys.retryDelay2 = 1 * time.Millisecond

		res, err := teslaSys.getSiteInfo(ctx)
		require.NoError(t, err)
		assert.Equal(t, 20.0, res.BackupReservePercent)
		assert.Equal(t, 3, calls)
	})

	t.Run("getSiteInfo Empty Response Retry Failure", func(t *testing.T) {
		calls := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/1/energy_sites/1234/site_info" {
				calls++
				w.WriteHeader(http.StatusOK)
				w.Write([]byte(`{"response":""}`))
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL
		teslaSys.retryDelay1 = 1 * time.Millisecond
		teslaSys.retryDelay2 = 1 * time.Millisecond

		_, err = teslaSys.getSiteInfo(ctx)
		require.Error(t, err)
		assert.ErrorIs(t, err, errTeslaEmptyResponse)
		assert.Equal(t, 3, calls)
	})

	t.Run("SetModes Delayed Verification Success", func(t *testing.T) {
		backupPosts := 0
		reservePercent := 20.0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": reservePercent,
						"default_real_mode":      "self_consumption",
						"nameplate_energy":       13500.0,
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"percentage_charged": 50.0,
						"solar_power":        0.0,
						"battery_power":      0.0,
						"grid_power":         0.0,
						"load_power":         0.0,
					},
				})
			case "/api/1/energy_sites/1234/backup":
				backupPosts++
				var payload map[string]float64
				if json.NewDecoder(r.Body).Decode(&payload) == nil {
					if val, ok := payload["backup_reserve_percent"]; ok {
						reservePercent = val
					}
				}
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"code": 200,
					},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL
		teslaSys.verifyDelay = 1 * time.Millisecond

		var wg sync.WaitGroup
		testCtx := common.CtxWithWaitGroup(ctx, &wg)

		changed, err := teslaSys.SetModes(testCtx, types.BatteryModeLoad, types.SolarModeAny, types.ModesOptions{MinimumSOC: 10})
		require.NoError(t, err)
		assert.True(t, changed)

		wg.Wait()
		assert.Equal(t, 1, backupPosts)
	})

	t.Run("SetModes Delayed Verification Retry", func(t *testing.T) {
		backupPosts := 0
		siteInfoCalls := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				siteInfoCalls++
				reserve := 20.0
				// On verification call (call #2), return mismatched reserve to force retry
				if siteInfoCalls > 1 {
					reserve = 50.0
				}
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": reserve,
						"default_real_mode":      "self_consumption",
						"nameplate_energy":       13500.0,
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				liveCalls := siteInfoCalls
				soc := 50.0
				if liveCalls > 1 {
					soc = 50.1
				}
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"percentage_charged": soc,
						"solar_power":        0.0,
						"battery_power":      0.0,
						"grid_power":         0.0,
						"load_power":         0.0,
					},
				})
			case "/api/1/energy_sites/1234/backup":
				backupPosts++
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"code": 200,
					},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL
		teslaSys.verifyDelay = 1 * time.Millisecond

		var wg sync.WaitGroup
		testCtx := common.CtxWithWaitGroup(ctx, &wg)

		changed, err := teslaSys.SetModes(testCtx, types.BatteryModeLoad, types.SolarModeAny, types.ModesOptions{MinimumSOC: 10})
		require.NoError(t, err)
		assert.True(t, changed)

		wg.Wait()
		assert.Equal(t, 2, backupPosts, "expected initial backup post plus retry backup post")
	})

	t.Run("SetModes Delayed Verification Fully Charged Battery", func(t *testing.T) {
		backupPosts := 0
		reservePercent := 50.0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": reservePercent,
						"default_real_mode":      "self_consumption",
						"nameplate_energy":       13500.0,
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"percentage_charged": 100.0,
						"solar_power":        0.0,
						"battery_power":      0.0,
						"grid_power":         0.0,
						"load_power":         0.0,
					},
				})
			case "/api/1/energy_sites/1234/backup":
				backupPosts++
				var payload map[string]float64
				if json.NewDecoder(r.Body).Decode(&payload) == nil {
					if val, ok := payload["backup_reserve_percent"]; ok {
						reservePercent = val
					}
				}
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{"code": 200},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:                 "tesla",
			MinBatterySOC:       20.0,
			GridChargeBatteries: true,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL
		teslaSys.verifyDelay = 1 * time.Millisecond

		var wg sync.WaitGroup
		testCtx := common.CtxWithWaitGroup(ctx, &wg)

		changed, err := teslaSys.SetModes(testCtx, types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{ChargeToSOC: 100})
		require.NoError(t, err)
		assert.True(t, changed)

		wg.Wait()
		assert.Equal(t, 1, backupPosts, "expected only 1 backup post since battery is 100% full")
	})

	t.Run("SetModes Delayed Verification Standby Discharging Below Reserve Retries", func(t *testing.T) {
		backupPosts := 0
		liveStatusCalls := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 20.0,
						"default_real_mode":      "self_consumption",
						"nameplate_energy":       13500.0,
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				liveStatusCalls++
				soc := 55.4
				if liveStatusCalls > 1 {
					soc = 54.0
				}
				// SOC is 54.0% (<= expectedReserve 55.0%), but battery is still discharging at 500W
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"percentage_charged": soc,
						"solar_power":        0.0,
						"battery_power":      500.0,
						"grid_power":         1000.0,
						"load_power":         1500.0,
					},
				})
			case "/api/1/energy_sites/1234/backup":
				backupPosts++
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{"code": 200},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL
		teslaSys.verifyDelay = 1 * time.Millisecond

		var wg sync.WaitGroup
		testCtx := common.CtxWithWaitGroup(ctx, &wg)

		// SetModes standby at live SOC 55.4% sets expectedReserve to 55.0%
		changed, err := teslaSys.SetModes(testCtx, types.BatteryModeStandby, types.SolarModeNoChange, types.ModesOptions{})
		require.NoError(t, err)
		assert.True(t, changed)

		wg.Wait()
		assert.Equal(t, 2, backupPosts, "expected initial backup post plus retry backup post when battery continues discharging at/below reserve in standby")
	})

	t.Run("getLiveStatusWithCache Caching", func(t *testing.T) {
		liveStatusCalls := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/1/energy_sites/1234/live_status" {
				liveStatusCalls++
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"percentage_charged": 75.0,
					},
				})
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-token"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL
		teslaSys.retryDelay1 = 1 * time.Millisecond
		teslaSys.retryDelay2 = 1 * time.Millisecond

		// 1. Initial fetch
		ls1, err := teslaSys.getLiveStatusWithCache(ctx, false, true)
		require.NoError(t, err)
		assert.Equal(t, 75.0, ls1.PercentageCharged)
		assert.Equal(t, 1, liveStatusCalls)

		// 2. Cached fetch (refresh = false)
		ls2, err := teslaSys.getLiveStatusWithCache(ctx, false, true)
		require.NoError(t, err)
		assert.Equal(t, 75.0, ls2.PercentageCharged)
		assert.Equal(t, 1, liveStatusCalls, "should use cached liveStatus without HTTP request")

		// 3. Forced refresh (refresh = true)
		ls3, err := teslaSys.getLiveStatusWithCache(ctx, true, true)
		require.NoError(t, err)
		assert.Equal(t, 75.0, ls3.PercentageCharged)
		assert.Equal(t, 2, liveStatusCalls, "should force HTTP fetch when refresh is true")
	})

	t.Run("SetModes Delayed Verification ChargeAny Under 80% Retries", func(t *testing.T) {
		backupPosts := 0
		liveStatusCalls := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 20.0,
						"default_real_mode":      "self_consumption",
						"nameplate_energy":       13500.0,
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				liveStatusCalls++
				soc := 50.0
				if liveStatusCalls > 1 {
					soc = 50.1
				}
				// SOC is 50.1% (<80%), but battery_power is 0.0 (>= -1000.0, i.e. not charging > 1kW)
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"percentage_charged": soc,
						"solar_power":        0.0,
						"battery_power":      0.0,
						"grid_power":         0.0,
						"load_power":         0.0,
					},
				})
			case "/api/1/energy_sites/1234/backup":
				backupPosts++
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{"code": 200},
				})
			case "/api/1/energy_sites/1234/operation":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{"code": 200},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:                 "tesla",
			MinBatterySOC:       20.0,
			GridChargeBatteries: true,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL
		teslaSys.verifyDelay = 1 * time.Millisecond

		var wg sync.WaitGroup
		testCtx := common.CtxWithWaitGroup(ctx, &wg)

		changed, err := teslaSys.SetModes(testCtx, types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{ChargeToSOC: 100})
		require.NoError(t, err)
		assert.True(t, changed)

		wg.Wait()
		assert.Equal(t, 2, backupPosts, "expected initial backup post plus retry backup post when battery is <80% and not charging at >1kW")
	})

	t.Run("SetModes Delayed Verification Live Status Unchanged Bails Out", func(t *testing.T) {
		backupPosts := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 20.0,
						"default_real_mode":      "self_consumption",
						"nameplate_energy":       13500.0,
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				// Return identical static live status numbers every time
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"percentage_charged": 50.0,
						"solar_power":        0.0,
						"battery_power":      0.0,
						"grid_power":         0.0,
						"load_power":         0.0,
					},
				})
			case "/api/1/energy_sites/1234/backup":
				backupPosts++
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{"code": 200},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL
		teslaSys.verifyDelay = 1 * time.Millisecond

		var wg sync.WaitGroup
		testCtx := common.CtxWithWaitGroup(ctx, &wg)

		// Expected reserve will be set to 50.0%, but actual site_info will stay at 20.0%
		changed, err := teslaSys.SetModes(testCtx, types.BatteryModeLoad, types.SolarModeAny, types.ModesOptions{MinimumSOC: 10})
		require.NoError(t, err)
		assert.True(t, changed)

		wg.Wait()
		assert.Equal(t, 1, backupPosts, "expected initial backup post only; should bail out after live_status fails to update after 2 attempts")
	})

	t.Run("SetModes Suppresses Reserve Override When Max Backup Active (>2kW per battery)", func(t *testing.T) {
		backupPosts := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 20.0,
						"default_real_mode":      "self_consumption",
						"nameplate_energy":       13500.0,
						"battery_count":          1,
						"components": map[string]any{
							"customer_preferred_export_rule": "never",
						},
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				// Battery is grid charging at 3.05 kW (-3050 W > 2.0 kW/battery threshold)
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"percentage_charged": 88.5,
						"battery_power":      -3050.0,
						"solar_power":        2230.0,
						"grid_power":         4744.0,
						"load_power":         3924.0,
					},
				})
			case "/api/1/energy_sites/1234/backup":
				backupPosts++
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{"code": 200},
				})
			case "/api/1/energy_sites/1234/operation", "/api/1/energy_sites/1234/grid_import_export":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{"code": 200},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL

		changed, err := teslaSys.SetModes(ctx, types.BatteryModeLoad, types.SolarModeNoChange, types.ModesOptions{MinimumSOC: 20})
		require.NoError(t, err)
		assert.False(t, changed, "should return false and suppress backup POST when Max Backup (>2kW/battery) is active")
		assert.Equal(t, 0, backupPosts, "should not send POST /backup when Max Backup is active")
	})

	t.Run("SetModes ChargeAny Skips Mode And Reserve Updates When Max Backup Active", func(t *testing.T) {
		var mu sync.Mutex
		currentMode := "self_consumption"
		currentReserve := 20.0
		operationPosts := 0
		backupPosts := 0
		gridPosts := 0

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": currentReserve,
						"default_real_mode":      currentMode,
						"nameplate_energy":       27000.0,
						"battery_count":          2,
						"components": map[string]any{
							"customer_preferred_export_rule":                 "battery_ok",
							"disallow_charge_from_grid_with_solar_installed": false,
						},
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				// 2 batteries charging from grid at 5.73 kW (2.865 kW/battery > 2.0 kW/battery threshold)
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"percentage_charged": 19.6,
						"battery_power":      -5730.0,
						"solar_power":        0.0,
						"grid_power":         9410.0,
						"load_power":         3680.0,
						"grid_status":        "Active",
						"island_status":      "on_grid",
						"storm_mode_active":  false,
					},
				})
			case "/api/1/energy_sites/1234/operation":
				operationPosts++
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if mode, ok := body["default_real_mode"].(string); ok {
					currentMode = mode
				}
				json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
			case "/api/1/energy_sites/1234/backup":
				backupPosts++
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if res, ok := body["backup_reserve_percent"].(float64); ok {
					currentReserve = res
				}
				json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
			case "/api/1/energy_sites/1234/grid_import_export":
				gridPosts++
				json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:                 "tesla",
			MinBatterySOC:       20.0,
			GridChargeBatteries: true,
			GridExportBatteries: true,
			GridExportSolar:     true,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL

		// First poll: GetStatus detects EmergencyMode, then update.go calls SetModes(BatteryModeChargeAny)
		status1, err := teslaSys.GetStatus(ctx)
		require.NoError(t, err)
		assert.True(t, status1.EmergencyMode, "first poll should detect EmergencyMode during high-rate grid charge")

		changed, err := teslaSys.SetModes(ctx, types.BatteryModeChargeAny, types.SolarModeNoChange, types.ModesOptions{MinimumSOC: 20})
		require.NoError(t, err)
		assert.False(t, changed, "SetModes(BatteryModeChargeAny) must not mutate mode/reserve when Max Backup/calibration is active")
		mu.Lock()
		gotOpPosts := operationPosts
		gotBackupPosts := backupPosts
		gotGridPosts := gridPosts
		mu.Unlock()
		assert.Equal(t, 0, gotOpPosts, "should not switch operation mode to backup")
		assert.Equal(t, 0, gotBackupPosts, "should not overwrite backup_reserve_percent to 100")
		assert.Equal(t, 0, gotGridPosts, "should not update grid_import_export")

		// Next poll (bypassing cache): GetStatus must still see self_consumption and EmergencyMode=true (no oscillation)
		teslaSys.siteInfoExpiry = time.Time{}
		teslaSys.liveStatusExpiry = time.Time{}
		status2, err := teslaSys.GetStatus(ctx)
		require.NoError(t, err)
		assert.True(t, status2.EmergencyMode, "subsequent poll must remain in EmergencyMode without oscillating back to Load")
	})

	t.Run("SetModes Standby And Export Skip All Updates When Max Backup Active", func(t *testing.T) {
		operationPosts := 0
		backupPosts := 0
		gridPosts := 0
		tariffPosts := 0

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 20.0,
						"default_real_mode":      "self_consumption",
						"nameplate_energy":       27000.0,
						"battery_count":          2,
						"components": map[string]any{
							"customer_preferred_export_rule":                 "pv_only",
							"disallow_charge_from_grid_with_solar_installed": false,
						},
						"tariff_content_v2": map[string]any{
							"utility": "Utility",
							"name":    "TOU",
						},
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				// 2 batteries charging from grid at 5.2 kW (2.6 kW/battery > 2.0 kW/battery threshold)
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"percentage_charged": 85.0,
						"battery_power":      -5200.0,
						"solar_power":        0.0,
						"grid_power":         6000.0,
						"load_power":         800.0,
						"grid_status":        "Active",
						"island_status":      "on_grid",
						"storm_mode_active":  false,
					},
				})
			case "/api/1/energy_sites/1234/operation":
				operationPosts++
				json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
			case "/api/1/energy_sites/1234/backup":
				backupPosts++
				json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
			case "/api/1/energy_sites/1234/grid_import_export":
				gridPosts++
				json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
			case "/api/1/energy_sites/1234/time_of_use_settings":
				tariffPosts++
				json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:                 "tesla",
			MinBatterySOC:       20.0,
			GridChargeBatteries: false,
			GridExportBatteries: true,
			GridExportSolar:     true,
			ManageTOUSchedules:  true,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL

		sched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 14, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				{StartHour: 14, StartMinute: 0, EndHour: 16, EndMinute: 0, BatteryMode: types.BatteryModeExport, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 16, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
			},
		}

		changedStandby, err := teslaSys.SetModes(ctx, types.BatteryModeStandby, types.SolarModeAny, types.ModesOptions{MinimumSOC: 20, Schedule: sched})
		require.NoError(t, err)
		assert.False(t, changedStandby)

		changedExport, err := teslaSys.SetModes(ctx, types.BatteryModeExport, types.SolarModeExport, types.ModesOptions{MinimumSOC: 20, Schedule: sched})
		require.NoError(t, err)
		assert.False(t, changedExport)

		assert.Equal(t, 0, operationPosts)
		assert.Equal(t, 0, backupPosts)
		assert.Equal(t, 0, gridPosts)
		assert.Equal(t, 0, tariffPosts)
	})

	t.Run("SetModes Delayed Verification Skips Retry When Max Backup Or Storm Mode Activates", func(t *testing.T) {
		t.Run("Max Backup activates during delay", func(t *testing.T) {
			var mu sync.Mutex
			backupPosts := 0
			liveStatusCalls := 0
			currentReserve := 50.0
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"backup_reserve_percent": currentReserve,
							"default_real_mode":      "self_consumption",
							"nameplate_energy":       27000.0,
							"battery_count":          2,
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					liveStatusCalls++
					if liveStatusCalls == 1 {
						// Initial poll: at 50% reserve (idle)
						json.NewEncoder(w).Encode(map[string]any{
							"response": map[string]any{
								"percentage_charged": 50.0,
								"solar_power":        0.0,
								"battery_power":      0.0,
								"grid_power":         1500.0,
								"load_power":         1500.0,
								"storm_mode_active":  false,
							},
						})
					} else {
						// Verification poll: high-rate grid charging (calibration / Max Backup) started
						json.NewEncoder(w).Encode(map[string]any{
							"response": map[string]any{
								"percentage_charged": 51.0,
								"solar_power":        0.0,
								"battery_power":      -5200.0,
								"grid_power":         6700.0,
								"load_power":         1500.0,
								"storm_mode_active":  false,
							},
						})
					}
				case "/api/1/energy_sites/1234/backup":
					backupPosts++
					currentReserve = 20.0
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{
				ESS:           "tesla",
				MinBatterySOC: 20.0,
			})
			require.NoError(t, err)

			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL
			teslaSys.verifyDelay = 1 * time.Millisecond

			var wg sync.WaitGroup
			testCtx := common.CtxWithWaitGroup(ctx, &wg)

			changed, err := teslaSys.SetModes(testCtx, types.BatteryModeLoad, types.SolarModeNoChange, types.ModesOptions{MinimumSOC: 20})
			require.NoError(t, err)
			assert.True(t, changed)

			wg.Wait()
			mu.Lock()
			gotBackupPosts := backupPosts
			gotLiveStatusCalls := liveStatusCalls
			mu.Unlock()
			assert.Equal(t, 2, gotLiveStatusCalls, "verification goroutine should have polled live_status")
			assert.Equal(t, 1, gotBackupPosts, "verification should skip retry when Max Backup/calibration activates during delay")
		})

		t.Run("Storm Mode activates during delay", func(t *testing.T) {
			var mu sync.Mutex
			backupPosts := 0
			liveStatusCalls := 0
			currentReserve := 50.0
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"backup_reserve_percent": currentReserve,
							"default_real_mode":      "self_consumption",
							"nameplate_energy":       13500.0,
							"battery_count":          1,
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					liveStatusCalls++
					if liveStatusCalls == 1 {
						json.NewEncoder(w).Encode(map[string]any{
							"response": map[string]any{
								"percentage_charged": 50.0,
								"solar_power":        0.0,
								"battery_power":      0.0,
								"grid_power":         1500.0,
								"load_power":         1500.0,
								"storm_mode_active":  false,
							},
						})
					} else {
						// Use low-rate grid charging (1.5 kW <= 2.0 kW/battery) so isMaxBackupCharging is false
						// while isTeslaReserveBehaviorValid(BatteryModeLoad, 20.0, liveStatus) is still false,
						// ensuring this subtest specifically verifies the liveStatus.StormModeActive guard.
						json.NewEncoder(w).Encode(map[string]any{
							"response": map[string]any{
								"percentage_charged": 51.0,
								"solar_power":        0.0,
								"battery_power":      -1500.0,
								"grid_power":         3000.0,
								"load_power":         1500.0,
								"storm_mode_active":  true,
							},
						})
					}
				case "/api/1/energy_sites/1234/backup":
					backupPosts++
					currentReserve = 20.0
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 200}})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{
				ESS:           "tesla",
				MinBatterySOC: 20.0,
			})
			require.NoError(t, err)

			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL
			teslaSys.verifyDelay = 1 * time.Millisecond

			var wg sync.WaitGroup
			testCtx := common.CtxWithWaitGroup(ctx, &wg)

			changed, err := teslaSys.SetModes(testCtx, types.BatteryModeLoad, types.SolarModeNoChange, types.ModesOptions{MinimumSOC: 20})
			require.NoError(t, err)
			assert.True(t, changed)

			wg.Wait()
			mu.Lock()
			gotBackupPosts := backupPosts
			gotLiveStatusCalls := liveStatusCalls
			mu.Unlock()
			assert.Equal(t, 2, gotLiveStatusCalls, "verification goroutine should have polled live_status")
			assert.Equal(t, 1, gotBackupPosts, "verification should skip retry when Storm Mode activates during delay")
		})
	})

	t.Run("SetModes Triggers Reserve Override For Unexpected Low-Rate Grid Charging (<=2kW per battery)", func(t *testing.T) {
		backupPosts := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 20.0,
						"default_real_mode":      "self_consumption",
						"nameplate_energy":       13500.0,
						"battery_count":          1,
						"components": map[string]any{
							"customer_preferred_export_rule": "never",
						},
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				// Battery is grid charging at 1.67 kW (-1670 W <= 2.0 kW/battery threshold)
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"percentage_charged": 88.5,
						"battery_power":      -1670.0,
						"solar_power":        0.0,
						"grid_power":         2000.0,
						"load_power":         330.0,
					},
				})
			case "/api/1/energy_sites/1234/backup":
				backupPosts++
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{"code": 200},
				})
			case "/api/1/energy_sites/1234/operation", "/api/1/energy_sites/1234/grid_import_export":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{"code": 200},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL

		changed, err := teslaSys.SetModes(ctx, types.BatteryModeLoad, types.SolarModeNoChange, types.ModesOptions{MinimumSOC: 20})
		require.NoError(t, err)
		assert.True(t, changed, "should return true and trigger backup POST for low-rate unexpected grid charging (<=2kW/battery)")
		assert.Equal(t, 1, backupPosts, "should send POST /backup for low-rate unexpected grid charging")
	})

	t.Run("SetModes ChargeAny Rounds Reserve 85+ Up To 100 In Self Consumption", func(t *testing.T) {
		postedReserve := 0.0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 20.0,
						"default_real_mode":      "self_consumption",
						"nameplate_energy":       13500.0,
						"battery_count":          1,
						"components": map[string]any{
							"customer_preferred_export_rule": "never",
						},
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"percentage_charged": 84.0,
						"battery_power":      0.0,
						"solar_power":        0.0,
						"grid_power":         0.0,
						"load_power":         0.0,
					},
				})
			case "/api/1/energy_sites/1234/backup":
				var req map[string]float64
				json.NewDecoder(r.Body).Decode(&req)
				postedReserve = req["backup_reserve_percent"]
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{"code": 200},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL

		changed, err := teslaSys.SetModes(ctx, types.BatteryModeChargeAny, types.SolarModeNoChange, types.ModesOptions{ChargeToSOC: 88})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, 100.0, postedReserve, "reserve 88% in self_consumption for ChargeAny should round up to 100%")
	})

	t.Run("SetModes ChargeAny Rounds Reserve 81-84 Down To 80 In Self Consumption", func(t *testing.T) {
		postedReserve := 0.0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": 20.0,
						"default_real_mode":      "self_consumption",
						"nameplate_energy":       13500.0,
						"battery_count":          1,
						"components": map[string]any{
							"customer_preferred_export_rule": "never",
						},
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"percentage_charged": 84.0,
						"battery_power":      0.0,
						"solar_power":        0.0,
						"grid_power":         0.0,
						"load_power":         0.0,
					},
				})
			case "/api/1/energy_sites/1234/backup":
				var req map[string]float64
				json.NewDecoder(r.Body).Decode(&req)
				postedReserve = req["backup_reserve_percent"]
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{"code": 200},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		sys, err := m.Site(ctx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL

		changed, err := teslaSys.SetModes(ctx, types.BatteryModeChargeAny, types.SolarModeNoChange, types.ModesOptions{ChargeToSOC: 83})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, 80.0, postedReserve, "reserve 83% in self_consumption for ChargeAny should round down to 80%")
	})

	t.Run("GridSettings", func(t *testing.T) {
		t.Run("EditSettingFlagsEnabled", func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/1/energy_sites/1234/site_info" {
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"components": map[string]any{
								"edit_setting_grid_charging":        true,
								"edit_setting_permission_to_export": true,
								"edit_setting_energy_exports":       true,
							},
						},
					})
					return
				}
				w.WriteHeader(http.StatusNotFound)
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)

			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL

			gs, err := teslaSys.GridSettings(ctx)
			require.NoError(t, err)
			assert.True(t, gs.GridChargeBatteries)
			assert.True(t, gs.GridExportSolar)
			assert.True(t, gs.GridExportBatteries)
		})

		t.Run("EditSettingFlagsSolarOnly", func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/1/energy_sites/1234/site_info" {
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"components": map[string]any{
								"edit_setting_grid_charging":                     false,
								"edit_setting_permission_to_export":              true,
								"edit_setting_energy_exports":                    false,
								"disallow_charge_from_grid_with_solar_installed": true,
							},
						},
					})
					return
				}
				w.WriteHeader(http.StatusNotFound)
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)

			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL

			gs, err := teslaSys.GridSettings(ctx)
			require.NoError(t, err)
			assert.False(t, gs.GridChargeBatteries)
			assert.True(t, gs.GridExportSolar)
			assert.False(t, gs.GridExportBatteries)
		})

		t.Run("FallbackWhenEditSettingFlagsAbsent", func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/1/energy_sites/1234/site_info" {
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"components": map[string]any{
								"solar":                          true,
								"customer_preferred_export_rule": "battery_ok",
								"disallow_charge_from_grid_with_solar_installed": false,
							},
						},
					})
					return
				}
				w.WriteHeader(http.StatusNotFound)
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)

			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL

			gs, err := teslaSys.GridSettings(ctx)
			require.NoError(t, err)
			assert.True(t, gs.GridChargeBatteries)
			assert.True(t, gs.GridExportSolar)
			assert.True(t, gs.GridExportBatteries)
		})
	})

	t.Run("DoRequest Tariff Truncation", func(t *testing.T) {
		largeTariff := make(map[string]any)
		for i := range 150 {
			largeTariff[fmt.Sprintf("season_%d", i)] = "some large string content taking up plenty of bytes"
		}
		smallTariff := map[string]any{
			"name": "Small Tariff",
		}

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(map[string]any{
				"response": map[string]any{
					"tariff_content":    largeTariff,
					"tariff_content_v2": smallTariff,
				},
			})
		}))
		defer ts.Close()

		base := &baseTesla{client: ts.Client()}
		req, err := http.NewRequestWithContext(context.Background(), "GET", ts.URL, nil)
		require.NoError(t, err)

		var dest struct {
			Response struct {
				TariffContent   map[string]any `json:"tariff_content"`
				TariffContentV2 map[string]any `json:"tariff_content_v2"`
			} `json:"response"`
		}
		err = base.doRequest(req, &dest)
		require.NoError(t, err)
		assert.Equal(t, "Small Tariff", dest.Response.TariffContentV2["name"])
		assert.Len(t, dest.Response.TariffContent, 150)
	})

	t.Run("SetModes Lookahead Disables Battery Export Only Within One Hour Of SolarOnly Export", func(t *testing.T) {
		loc, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)
		currentTime := time.Date(2026, 7, 15, 10, 30, 0, 0, loc) // 10:30 AM (1.5 hours before 12:00 PM solar export)

		currentExportRule := teslaExportRuleBatteryOk
		var gridImportExportCalls int
		var touCalls int
		var currentTariff map[string]any

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"default_real_mode":      "self_consumption",
						"backup_reserve_percent": 20.0,
						"installation_time_zone": "America/Chicago",
						"tariff_content_v2":      currentTariff,
						"components": map[string]any{
							"solar":                          true,
							"battery":                        true,
							"customer_preferred_export_rule": currentExportRule,
							"disallow_charge_from_grid_with_solar_installed": false,
						},
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"percentage_charged": 75.0,
						"storm_mode_active":  false,
					},
				})
			case "/api/1/energy_sites/1234/grid_import_export":
				gridImportExportCalls++
				var body map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				if rule, ok := body["customer_preferred_export_rule"].(string); ok {
					currentExportRule = rule
				}
				json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 201}})
			case "/api/1/energy_sites/1234/time_of_use_settings":
				touCalls++
				var body map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				if touSettings, ok := body["tou_settings"].(map[string]any); ok {
					currentTariff, _ = touSettings["tariff_content_v2"].(map[string]any)
				}
				json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 201}})
			case "/api/1/energy_sites/1234/operation":
				json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 201}})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		m := teslaMap(ts)
		settings := types.Settings{
			ESS:                 "tesla",
			ManageTOUSchedules:  true,
			GridChargeBatteries: true,
			GridExportSolar:     true,
			GridExportBatteries: true,
			MinBatterySOC:       20,
		}
		sys, err := m.Site(ctx, "test-site-lookahead", settings)
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL
		teslaSys.nowFunc = func() time.Time { return currentTime }

		// Schedule has a solar-only export window 12:00-16:00 and a battery export window 18:00-20:00
		sched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 12, EndMinute: 0, ImportDollars: 0.05, ExportDollars: 0.03, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
				{StartHour: 12, StartMinute: 0, EndHour: 16, EndMinute: 0, ImportDollars: 0.25, ExportDollars: 0.15, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 16, StartMinute: 0, EndHour: 18, EndMinute: 0, ImportDollars: 0.05, ExportDollars: 0.03, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
				{StartHour: 18, StartMinute: 0, EndHour: 20, EndMinute: 0, ImportDollars: 0.35, ExportDollars: 0.25, BatteryMode: types.BatteryModeExport, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 20, StartMinute: 0, EndHour: 24, EndMinute: 0, ImportDollars: 0.05, ExportDollars: 0.03, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
			},
		}

		// Seed initial RateRudder tariff on the Powerwall so ManageTOUSchedules recognizes it
		initialPayload := buildTeslaTOUTariffPayload(sched)
		currentTariff = initialPayload["tou_settings"].(map[string]any)["tariff_content_v2"].(map[string]any)

		// 1. At 10:30 AM (90 minutes before 12:00 PM solar export):
		// Should NOT switch export rule to pv_only because we are >= 1 hour ahead of time.
		changed, err := teslaSys.SetModes(ctx, types.BatteryModeLoad, types.SolarModeAny, types.ModesOptions{
			MinimumSOC: 20,
			Schedule:   sched,
		})
		require.NoError(t, err)
		assert.False(t, changed)
		assert.Equal(t, 0, gridImportExportCalls, "should not change export rule when >= 1 hour before solar export")
		assert.Equal(t, teslaExportRuleBatteryOk, currentExportRule)

		// 2. At 11:20 AM (40 minutes before 12:00 PM solar-only export):
		// Less than 1 hour ahead of a non-battery export window -> MUST switch export rule to pv_only.
		currentTime = time.Date(2026, 7, 15, 11, 20, 0, 0, loc)
		teslaSys.siteInfoExpiry = time.Time{}
		changed, err = teslaSys.SetModes(ctx, types.BatteryModeLoad, types.SolarModeAny, types.ModesOptions{
			MinimumSOC: 20,
			Schedule:   sched,
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, 1, gridImportExportCalls, "should switch export rule to pv_only when < 1 hour before solar-only export")
		assert.Equal(t, teslaExportRulePvOnly, currentExportRule)
		assert.Equal(t, 0, touCalls, "TOU schedule already matches and should not be re-uploaded")

		// 3. At 5:20 PM / 17:20 (40 minutes before 18:00 battery export):
		// Upcoming export is BatteryModeExport -> MUST switch export rule back to battery_ok.
		currentTime = time.Date(2026, 7, 15, 17, 20, 0, 0, loc)
		teslaSys.siteInfoExpiry = time.Time{}
		changed, err = teslaSys.SetModes(ctx, types.BatteryModeLoad, types.SolarModeAny, types.ModesOptions{
			MinimumSOC: 20,
			Schedule:   sched,
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, 2, gridImportExportCalls, "should switch export rule back to battery_ok before battery export")
		assert.Equal(t, teslaExportRuleBatteryOk, currentExportRule)

		// 4. At 1:20 PM / 13:20 during active solar export (when active period start in schedule
		// has advanced from 12:00 to 13:20 because tomorrow 00:00-13:20 is off-peak, even with
		// ComEd-style non-export sub-splits across SUPER_OFF_PEAK, OFF_PEAK, and PARTIAL_PEAK):
		// Must treat schedule as matching and skip re-uploading time_of_use_settings.
		currentTime = time.Date(2026, 7, 15, 13, 20, 0, 0, loc)
		schedAt1320 := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 4, EndMinute: 0, ImportDollars: 0.04, ExportDollars: 0.02, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
				{StartHour: 4, StartMinute: 0, EndHour: 8, EndMinute: 0, ImportDollars: 0.05, ExportDollars: 0.03, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
				{StartHour: 8, StartMinute: 0, EndHour: 11, EndMinute: 0, ImportDollars: 0.08, ExportDollars: 0.05, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
				{StartHour: 11, StartMinute: 0, EndHour: 13, EndMinute: 20, ImportDollars: 0.12, ExportDollars: 0.08, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
				{StartHour: 13, StartMinute: 20, EndHour: 16, EndMinute: 0, ImportDollars: 0.25, ExportDollars: 0.15, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 16, StartMinute: 0, EndHour: 18, EndMinute: 0, ImportDollars: 0.05, ExportDollars: 0.03, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
				{StartHour: 18, StartMinute: 0, EndHour: 20, EndMinute: 0, ImportDollars: 0.35, ExportDollars: 0.25, BatteryMode: types.BatteryModeExport, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 20, StartMinute: 0, EndHour: 24, EndMinute: 0, ImportDollars: 0.05, ExportDollars: 0.03, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
			},
		}
		assert.True(t, isTeslaScheduleMatch(currentTariff, schedAt1320, currentTime), "advancing active period start and non-export ComEd sub-splits should match existing Tesla tariff")

		// Also verify buildTeslaTOUTariffPayload merges adjacent periods within the same tier
		// (00:00-04:00 at $0.04 and 04:00-08:00 at $0.05 both land in SUPER_OFF_PEAK and merge into 00:00-08:00).
		payload1320 := buildTeslaTOUTariffPayload(schedAt1320)
		tc1320 := payload1320["tou_settings"].(map[string]any)["tariff_content_v2"].(map[string]any)
		allYear1320 := tc1320["seasons"].(map[string]any)["ALL_YEAR"].(map[string]any)
		superOffPeriods := getTeslaPeriodsByType(allYear1320, "SUPER_OFF_PEAK")
		if assert.Len(t, superOffPeriods, 3, "adjacent SUPER_OFF_PEAK periods 00:00-04:00 and 04:00-08:00 should merge into a single 00:00-08:00 entry") {
			assert.Equal(t, 0, superOffPeriods[0].fromHour)
			assert.Equal(t, 8, superOffPeriods[0].toHour)
		}
	})

	t.Run("SetModes Autonomous TOU Mode Uses PvOnly Unless BatteryExport Upcoming", func(t *testing.T) {
		loc, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)
		currentTime := time.Date(2026, 7, 15, 10, 30, 0, 0, loc)
		currentExportRule := teslaExportRuleBatteryOk
		var gridImportExportCalls int

		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"default_real_mode":      "autonomous",
						"backup_reserve_percent": 20.0,
						"installation_time_zone": "America/Chicago",
						"components": map[string]any{
							"solar":                          true,
							"battery":                        true,
							"customer_preferred_export_rule": currentExportRule,
							"disallow_charge_from_grid_with_solar_installed": false,
						},
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"percentage_charged": 75.0,
					},
				})
			case "/api/1/energy_sites/1234/grid_import_export":
				gridImportExportCalls++
				var body map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				if rule, ok := body["customer_preferred_export_rule"].(string); ok {
					currentExportRule = rule
				}
				json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 201}})
			default:
				json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 201}})
			}
		})

		m := NewMap()
		m.baseTesla = &baseTesla{
			clientID:     "test-client",
			clientSecret: "test-secret",
			keyPEM:       keyPEM,
			pubPEM:       pubPEM,
			baseURLs:     map[string]string{"NA": "http://tesla.mock/"},
			tokenURL:     "http://tesla.mock/oauth2/v3/token",
			authURL:      "http://tesla.mock/oauth2/v3/authorize",
			client: &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					rec := httptest.NewRecorder()
					handler.ServeHTTP(rec, r)
					return rec.Result(), nil
				}),
			},
		}

		sys, err := m.Site(ctx, "test-site-autonomous-tou", types.Settings{
			ESS:                 "tesla",
			ManageTOUSchedules:  true,
			GridChargeBatteries: true,
			GridExportSolar:     true,
			GridExportBatteries: true,
			MinBatterySOC:       20,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = "http://tesla.mock"
		teslaSys.nowFunc = func() time.Time { return currentTime }

		sched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 18, EndMinute: 0, ImportDollars: 0.12, ExportDollars: 0.12, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
				{StartHour: 18, StartMinute: 0, EndHour: 20, EndMinute: 0, ImportDollars: 0.35, ExportDollars: 0.25, BatteryMode: types.BatteryModeExport, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 20, StartMinute: 0, EndHour: 24, EndMinute: 0, ImportDollars: 0.12, ExportDollars: 0.12, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
			},
		}

		// 1. In autonomous (TOU) mode at 10:30 AM (7.5 hours before battery export): must switch battery_ok -> pv_only.
		changed, err := teslaSys.SetModes(ctx, types.BatteryModeNoChange, types.SolarModeAny, types.ModesOptions{
			MinimumSOC: 20,
			Schedule:   sched,
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, 1, gridImportExportCalls)
		assert.Equal(t, teslaExportRulePvOnly, currentExportRule, "Autonomous TOU mode must not leave battery_ok enabled when no battery export is within 1 hour")

		// 2. In autonomous (TOU) mode at 5:20 PM (40 minutes before 6:00 PM BatteryModeExport): must switch pv_only -> battery_ok.
		currentTime = time.Date(2026, 7, 15, 17, 20, 0, 0, loc)
		teslaSys.siteInfoExpiry = time.Time{}
		changed, err = teslaSys.SetModes(ctx, types.BatteryModeNoChange, types.SolarModeAny, types.ModesOptions{
			MinimumSOC: 20,
			Schedule:   sched,
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, 2, gridImportExportCalls)
		assert.Equal(t, teslaExportRuleBatteryOk, currentExportRule, "Autonomous TOU mode should enable battery_ok when a BatteryModeExport period starts within 1 hour")
	})

	t.Run("Authenticate Refresh Forwards Regional Fleet API Audience And Saves Rotated Tokens On Error", func(t *testing.T) {
		var observedAudience string
		failSiteInfo := true

		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/oauth2/v3/token":
				require.NoError(t, r.ParseForm())
				assert.Equal(t, "refresh_token", r.Form.Get("grant_type"))
				observedAudience = r.Form.Get("audience")
				json.NewEncoder(w).Encode(map[string]any{
					"access_token":  "rotated-access-token",
					"refresh_token": "rotated-refresh-token",
					"expires_in":    3600,
				})
			case "/api/1/energy_sites/5555/site_info":
				if failSiteInfo {
					w.WriteHeader(http.StatusServiceUnavailable)
					json.NewEncoder(w).Encode(map[string]any{"error": "upstream unavailable"})
					return
				}
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"default_real_mode":      "self_consumption",
						"backup_reserve_percent": 20.0,
						"installation_time_zone": "UTC",
					},
				})
			case "/api/1/energy_sites/5555/live_status":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{"percentage_charged": 65.0},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})

		expectedBaseURL := "https://fleet-api.prd.na.vn.cloud.tesla.com"
		m := NewMap()
		m.baseTesla = &baseTesla{
			clientID:     "test-client",
			clientSecret: "test-secret",
			keyPEM:       keyPEM,
			pubPEM:       pubPEM,
			baseURLs:     map[string]string{"NA": expectedBaseURL},
			tokenURL:     "http://tesla.mock/oauth2/v3/token",
			authURL:      "http://tesla.mock/oauth2/v3/authorize",
			client: &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					rec := httptest.NewRecorder()
					handler.ServeHTTP(rec, r)
					return rec.Result(), nil
				}),
			},
		}

		sys, err := m.Site(ctx, "site-refresh-audience", types.Settings{ESS: "tesla"})
		require.NoError(t, err)
		teslaSys := sys.(*Tesla)
		teslaSys.retryDelay1 = time.Millisecond
		teslaSys.retryDelay2 = time.Millisecond

		origCreds := types.Credentials{
			Tesla: &types.TeslaCredentials{
				Region:       "NA",
				AccessToken:  "expired-access",
				RefreshToken: "single-use-refresh",
				Expiry:       time.Now().Add(-10 * time.Minute),
				EnergySiteID: 5555,
			},
		}

		updatedCreds, changed, err := teslaSys.Authenticate(ctx, origCreds)
		require.ErrorContains(t, err, "credential validation failed")
		assert.Equal(t, expectedBaseURL, observedAudience, "refreshToken must send regional Fleet API baseURL as audience")
		assert.True(t, changed, "rotated OAuth tokens must report changed=true even when site_info fails")
		assert.Equal(t, "rotated-access-token", updatedCreds.Tesla.AccessToken)
		assert.Equal(t, "rotated-refresh-token", updatedCreds.Tesla.RefreshToken)
		assert.Equal(t, "expired-access", origCreds.Tesla.AccessToken, "caller input struct must not be mutated in place")

		// Retry after upstream recovers succeeds with the saved rotated tokens without refreshing again
		failSiteInfo = false
		observedAudience = ""
		finalCreds, changed2, err := teslaSys.Authenticate(ctx, updatedCreds)
		require.NoError(t, err)
		assert.False(t, changed2)
		assert.Empty(t, observedAudience)
		assert.Equal(t, "rotated-access-token", finalCreds.Tesla.AccessToken)
	})

	t.Run("Authenticate Single Use AuthCode Exchange Persists On Site Discovery Failure And Retries Cleanly", func(t *testing.T) {
		failProducts := true
		var exchangeCalls int

		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/oauth2/v3/token":
				exchangeCalls++
				json.NewEncoder(w).Encode(map[string]any{
					"access_token":  "exchanged-access",
					"refresh_token": "exchanged-refresh",
					"expires_in":    3600,
				})
			case "/api/1/products":
				if failProducts {
					w.WriteHeader(http.StatusBadGateway)
					return
				}
				json.NewEncoder(w).Encode(map[string]any{
					"response": []map[string]any{
						{
							"energy_site_id": 7777,
							"device_type":    "energy",
							"resource_type":  "battery",
							"components":     map[string]any{"battery": true},
						},
					},
				})
			case "/api/1/energy_sites/7777/site_info":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"default_real_mode":      "self_consumption",
						"backup_reserve_percent": 20.0,
						"installation_time_zone": "UTC",
					},
				})
			case "/api/1/energy_sites/7777/live_status":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{"percentage_charged": 50.0},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})

		m := NewMap()
		m.baseTesla = &baseTesla{
			clientID:     "test-client",
			clientSecret: "test-secret",
			keyPEM:       keyPEM,
			pubPEM:       pubPEM,
			baseURLs:     map[string]string{"NA": "https://fleet-api.prd.na.vn.cloud.tesla.com"},
			tokenURL:     "http://tesla.mock/oauth2/v3/token",
			authURL:      "http://tesla.mock/oauth2/v3/authorize",
			client: &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					rec := httptest.NewRecorder()
					handler.ServeHTTP(rec, r)
					return rec.Result(), nil
				}),
			},
		}

		sys, err := m.Site(ctx, "site-code-exchange", types.Settings{ESS: "tesla"})
		require.NoError(t, err)

		creds := types.Credentials{
			Tesla: &types.TeslaCredentials{
				AuthCode: "NA_single_use_code",
			},
		}

		savedCreds, changed, err := sys.Authenticate(ctx, creds)
		require.ErrorContains(t, err, "failed to get default site id")
		assert.True(t, changed)
		assert.Empty(t, savedCreds.Tesla.AuthCode)
		assert.Equal(t, "exchanged-access", savedCreds.Tesla.AccessToken)
		assert.Equal(t, "exchanged-refresh", savedCreds.Tesla.RefreshToken)
		assert.Equal(t, int64(0), savedCreds.Tesla.EnergySiteID)

		// Retry with saved credentials resolves EnergySiteID without exchanging another auth code
		failProducts = false
		finalCreds, changed2, err := sys.Authenticate(ctx, savedCreds)
		require.NoError(t, err)
		assert.True(t, changed2)
		assert.Equal(t, 1, exchangeCalls)
		assert.Equal(t, int64(7777), finalCreds.Tesla.EnergySiteID)
	})

	t.Run("Concurrent Authenticate And VerifyBackupReserve Retry Is Race Safe", func(t *testing.T) {
		var retryCalls atomic.Int32

		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case strings.HasSuffix(r.URL.Path, "/site_info"):
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"default_real_mode":      "self_consumption",
						"backup_reserve_percent": 50.0, // mismatches expected 20.0 -> forces retry POST
						"installation_time_zone": "UTC",
					},
				})
			case strings.HasSuffix(r.URL.Path, "/live_status"):
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"percentage_charged": 75.0,
						"battery_power":      500.0,
					},
				})
			case strings.HasSuffix(r.URL.Path, "/backup"):
				retryCalls.Add(1)
				json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"code": 201}})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})

		m := NewMap()
		m.baseTesla = &baseTesla{
			clientID:     "test-client",
			clientSecret: "test-secret",
			keyPEM:       keyPEM,
			pubPEM:       pubPEM,
			baseURLs:     map[string]string{"NA": "http://tesla.mock"},
			tokenURL:     "http://tesla.mock/oauth2/v3/token",
			authURL:      "http://tesla.mock/oauth2/v3/authorize",
			client: &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					rec := httptest.NewRecorder()
					handler.ServeHTTP(rec, r)
					return rec.Result(), nil
				}),
			},
		}

		sys, err := m.Site(ctx, "site-race-verify", types.Settings{ESS: "tesla"})
		require.NoError(t, err)
		teslaSys := sys.(*Tesla)
		teslaSys.verifyDelay = 2 * time.Millisecond
		teslaSys.energySiteID = 1234
		teslaSys.token = "initial-token"
		teslaSys.baseURL = "http://tesla.mock"

		var wg sync.WaitGroup
		for i := range 6 {
			wg.Add(2)
			go func() {
				defer wg.Done()
				teslaSys.verifyBackupReserve(ctx, types.BatteryModeLoad, 20.0, teslaLiveStatusResponse{PercentageCharged: 70.0})
			}()
			go func(iter int) {
				defer wg.Done()
				_, _, authErr := teslaSys.Authenticate(ctx, types.Credentials{
					Tesla: &types.TeslaCredentials{
						Region:       "NA",
						AccessToken:  fmt.Sprintf("tok-%d", iter),
						Expiry:       time.Now().Add(time.Hour),
						EnergySiteID: 1234,
					},
				})
				assert.NoError(t, authErr)
			}(i)
		}
		wg.Wait()
		assert.GreaterOrEqual(t, retryCalls.Load(), int32(6))
	})

	t.Run("getSiteInfoWithCache And GetEnergyHistory Hour Boundary SOE", func(t *testing.T) {
		var siteInfoCalls int
		loc := time.UTC
		yesterday := time.Now().In(loc).AddDate(0, 0, -1).Truncate(24 * time.Hour)
		dayStr := yesterday.Format("2006-01-02")

		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				siteInfoCalls++
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"default_real_mode":      "self_consumption",
						"backup_reserve_percent": 20.0,
						"installation_time_zone": "UTC",
					},
				})
			case "/api/1/energy_sites/1234/calendar_history":
				kind := r.URL.Query().Get("kind")
				startParam := r.URL.Query().Get("start_date")
				if !strings.HasPrefix(startParam, dayStr) {
					json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"time_series": []any{}}})
					return
				}
				if kind == "energy" {
					// 10:00:00 covers preceding period 09:00-10:00; future timestamp skipped
					futureTS := time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339)
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"time_series": []map[string]any{
								{
									"timestamp":                           yesterday.Add(10 * time.Hour).Format(time.RFC3339),
									"solar_energy_exported":               2000.0,
									"consumer_energy_imported_from_solar": 2000.0,
								},
								{
									"timestamp":             futureTS,
									"solar_energy_exported": 9000.0,
								},
							},
						},
					})
					return
				}
				if kind == "soe" {
					// 09:15 -> 40%, 10:00 exact boundary -> 65% (updates both 09:00 and 10:00 buckets!), 11:30 -> 80% (SOE-only bucket)
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"time_series": []map[string]any{
								{"timestamp": yesterday.Add(9*time.Hour + 15*time.Minute).Format(time.RFC3339), "soe": 40.0},
								{"timestamp": yesterday.Add(10 * time.Hour).Format(time.RFC3339), "soe": 65.0},
								{"timestamp": yesterday.Add(11*time.Hour + 30*time.Minute).Format(time.RFC3339), "soe": 80.0},
							},
						},
					})
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
		})

		m := NewMap()
		m.baseTesla = &baseTesla{
			clientID: "test-client",
			baseURLs: map[string]string{"NA": "http://tesla.mock"},
			client: &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					rec := httptest.NewRecorder()
					handler.ServeHTTP(rec, r)
					return rec.Result(), nil
				}),
			},
		}

		sys, err := m.Site(ctx, "site-cache-history", types.Settings{ESS: "tesla"})
		require.NoError(t, err)
		teslaSys := sys.(*Tesla)
		teslaSys.energySiteID = 1234
		teslaSys.token = "tok"
		teslaSys.baseURL = "http://tesla.mock"

		// Cache miss -> hit -> force refresh
		_, err = teslaSys.getSiteInfoWithCache(ctx, false)
		require.NoError(t, err)
		_, err = teslaSys.getSiteInfoWithCache(ctx, false)
		require.NoError(t, err)
		assert.Equal(t, 1, siteInfoCalls)
		_, err = teslaSys.getSiteInfoWithCache(ctx, true)
		require.NoError(t, err)
		assert.Equal(t, 2, siteInfoCalls)

		daily, err := teslaSys.GetEnergyHistory(ctx, yesterday, yesterday.Add(23*time.Hour))
		require.NoError(t, err)
		require.Len(t, daily, 1)
		require.Len(t, daily[0].Hourly, 3)
		// 09:00 bucket has 40% at 09:15 and 65% at exact 10:00 boundary
		assert.Equal(t, yesterday.Add(9*time.Hour), daily[0].Hourly[0].TSHourStart)
		assert.Equal(t, 2.0, daily[0].Hourly[0].SolarKWH)
		assert.Equal(t, 40.0, daily[0].Hourly[0].MinBatterySOC)
		assert.Equal(t, 65.0, daily[0].Hourly[0].MaxBatterySOC)
		// 10:00 bucket created from exact 10:00 boundary SOE
		assert.Equal(t, yesterday.Add(10*time.Hour), daily[0].Hourly[1].TSHourStart)
		assert.Equal(t, 65.0, daily[0].Hourly[1].MinBatterySOC)
		assert.Equal(t, 65.0, daily[0].Hourly[1].MaxBatterySOC)
		// 11:00 SOE-only bucket
		assert.Equal(t, yesterday.Add(11*time.Hour), daily[0].Hourly[2].TSHourStart)
		assert.Equal(t, 80.0, daily[0].Hourly[2].MinBatterySOC)
	})

	t.Run("Permanent OAuth And SetModes Missing Scopes Classification And 401 Refresh", func(t *testing.T) {
		var refreshCalls int
		tokenStatus := http.StatusOK
		var tokenErrBody map[string]any

		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/oauth2/v3/token":
				refreshCalls++
				if tokenStatus != http.StatusOK {
					w.WriteHeader(tokenStatus)
					json.NewEncoder(w).Encode(tokenErrBody)
					return
				}
				json.NewEncoder(w).Encode(map[string]any{
					"access_token":  "refreshed-access",
					"refresh_token": "refreshed-refresh",
					"expires_in":    3600,
				})
			case "/api/1/energy_sites/1234/site_info":
				if r.Header.Get("Authorization") != "Bearer refreshed-access" {
					w.WriteHeader(http.StatusUnauthorized)
					json.NewEncoder(w).Encode(map[string]any{
						"error": "invalid_token",
					})
					return
				}
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"default_real_mode":      "self_consumption",
						"backup_reserve_percent": 20.0,
						"installation_time_zone": "UTC",
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{"percentage_charged": 75.0},
				})
			case "/api/1/energy_sites/1234/backup":
				w.WriteHeader(http.StatusForbidden)
				json.NewEncoder(w).Encode(map[string]any{
					"error":             "unauthorized",
					"error_description": "Unauthorized missing scopes",
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})

		m := NewMap()
		m.baseTesla = &baseTesla{
			clientID:     "test-client",
			clientSecret: "test-secret",
			baseURLs:     map[string]string{"NA": "http://tesla.mock"},
			tokenURL:     "http://tesla.mock/oauth2/v3/token",
			client: &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					rec := httptest.NewRecorder()
					handler.ServeHTTP(rec, r)
					return rec.Result(), nil
				}),
			},
		}

		var logBuf bytes.Buffer
		errCtx := log.With(ctx, slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelError})))

		sys, err := m.Site(errCtx, "site-perm-auth", types.Settings{ESS: "tesla", MinBatterySOC: 20})
		require.NoError(t, err)

		// 1. Revoked/early-expired 401 access token refreshes via RefreshToken before succeeding
		updatedCreds, changed, err := sys.Authenticate(errCtx, types.Credentials{
			Tesla: &types.TeslaCredentials{
				Region:       "NA",
				AccessToken:  "revoked-access",
				RefreshToken: "valid-refresh",
				Expiry:       time.Now().Add(time.Hour),
				EnergySiteID: 1234,
			},
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, 1, refreshCalls)
		assert.Equal(t, "refreshed-access", updatedCreds.Tesla.AccessToken)

		// 2. SetModes 403 "Unauthorized missing scopes" wraps ErrUnauthorized and emits zero ERROR logs
		_, err = sys.SetModes(errCtx, types.BatteryModeStandby, types.SolarModeAny, types.ModesOptions{MinimumSOC: 75})
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrUnauthorized)

		// 3. 401 "User consent revoked." (error: "login_required") on refresh wraps ErrUnauthorized
		tokenStatus = http.StatusUnauthorized
		tokenErrBody = map[string]any{
			"error":             "login_required",
			"error_description": "User consent revoked.",
		}
		_, _, err = sys.Authenticate(errCtx, types.Credentials{
			Tesla: &types.TeslaCredentials{
				Region:       "NA",
				AccessToken:  "revoked-access",
				RefreshToken: "revoked-refresh",
				Expiry:       time.Now().Add(-time.Minute),
				EnergySiteID: 1234,
			},
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrUnauthorized)

		// 4. 401 "The refresh_token is invalid" on refresh wraps ErrUnauthorized
		tokenStatus = http.StatusUnauthorized
		tokenErrBody = map[string]any{
			"error": "The refresh_token is invalid",
		}
		_, _, err = sys.Authenticate(errCtx, types.Credentials{
			Tesla: &types.TeslaCredentials{
				Region:       "NA",
				AccessToken:  "revoked-access",
				RefreshToken: "invalid-refresh",
				Expiry:       time.Now().Add(-time.Minute),
				EnergySiteID: 1234,
			},
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrUnauthorized)

		// 5. 400 "The authorization code is invalid..." (error: "invalid_grant") on auth-code exchange wraps ErrUnauthorized
		tokenStatus = http.StatusBadRequest
		tokenErrBody = map[string]any{
			"error":             "invalid_grant",
			"error_description": "The authorization code is invalid. It may have already been used or expired. Request a new sign in session to generate a new code.",
		}
		_, _, err = sys.Authenticate(errCtx, types.Credentials{
			Tesla: &types.TeslaCredentials{
				AuthCode: "NA_used_auth_code",
			},
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrUnauthorized)
		assert.Empty(t, logBuf.String(), "Tesla auth/scope rejections must emit zero ERROR logs")
	})

	t.Run("GetEnergyHistory Aborts On Context Cancel During SOE And Emits Warn Logs On Decode Errors", func(t *testing.T) {
		yesterday := time.Now().UTC().AddDate(0, 0, -1).Truncate(24 * time.Hour)

		t.Run("Aborts Immediately When Context Canceled During SOE Fetch", func(t *testing.T) {
			reqCtx, cancel := context.WithCancel(ctx)
			defer cancel()

			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"installation_time_zone": "UTC",
						},
					})
				case "/api/1/energy_sites/1234/calendar_history":
					if r.URL.Query().Get("kind") == "soe" {
						cancel()
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"time_series": []map[string]any{
								{
									"timestamp":                           yesterday.Add(10 * time.Hour).Format(time.RFC3339),
									"solar_energy_exported":               1500.0,
									"consumer_energy_imported_from_solar": 1500.0,
								},
							},
						},
					})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			teslaSys := &Tesla{
				base: &baseTesla{
					client: ts.Client(),
				},
				token:        "mock-access",
				energySiteID: 1234,
				baseURL:      ts.URL,
			}

			_, err := teslaSys.GetEnergyHistory(reqCtx, yesterday, yesterday.Add(23*time.Hour))
			require.Error(t, err)
			assert.ErrorIs(t, err, context.Canceled)
		})

		t.Run("Envelope And Response JSON Decode Failures Emit Warn And Zero Error Logs", func(t *testing.T) {
			respBody := `{"response":{truncated`
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/api/1/energy_sites/1234/site_info" {
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"installation_time_zone": "UTC",
						},
					})
					return
				}
				w.WriteHeader(http.StatusOK)
				w.Write([]byte(respBody))
			}))
			defer ts.Close()

			var logBuf bytes.Buffer
			warnCtx := log.With(ctx, slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))

			teslaSys := &Tesla{
				base: &baseTesla{
					client: ts.Client(),
				},
				token:        "mock-access",
				energySiteID: 1234,
				baseURL:      ts.URL,
			}

			_, err := teslaSys.GetEnergyHistory(warnCtx, yesterday, yesterday.Add(23*time.Hour))
			require.Error(t, err)

			respBody = `"not-an-envelope"`
			_, err = teslaSys.GetEnergyHistory(warnCtx, yesterday, yesterday.Add(23*time.Hour))
			require.Error(t, err)

			respBody = `{"response":"not-an-object"}`
			_, err = teslaSys.GetEnergyHistory(warnCtx, yesterday, yesterday.Add(23*time.Hour))
			require.Error(t, err)

			lines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
			require.NotEmpty(t, lines)
			for _, line := range lines {
				assert.Contains(t, line, `"level":"WARN"`)
				assert.NotContains(t, line, `"level":"ERROR"`)
				assert.Contains(t, line, `"body":`)
			}
			assert.Contains(t, logBuf.String(), "failed to decode tesla envelope")
			assert.Contains(t, logBuf.String(), "failed to decode tesla response")
		})
	})

	t.Run("verifyBackupReserve Retry Suppresses Error Log On Unauthorized", func(t *testing.T) {
		backupCalls := 0
		siteInfoCalls := 0
		retryStatus := http.StatusUnauthorized
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1/energy_sites/1234/site_info":
				siteInfoCalls++
				reserve := 20.0
				if siteInfoCalls > 1 {
					reserve = 50.0
				}
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"backup_reserve_percent": reserve,
						"default_real_mode":      "self_consumption",
						"nameplate_energy":       13500.0,
					},
				})
			case "/api/1/energy_sites/1234/live_status":
				soc := 50.0
				if siteInfoCalls > 1 {
					soc = 50.2
				}
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{
						"percentage_charged": soc,
					},
				})
			case "/api/1/energy_sites/1234/backup":
				backupCalls++
				if backupCalls >= 2 {
					w.WriteHeader(retryStatus)
					return
				}
				json.NewEncoder(w).Encode(map[string]any{
					"response": map[string]any{"code": 200},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer ts.Close()

		var logBuf bytes.Buffer
		errCtx := log.With(ctx, slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelError})))

		m := teslaMap(ts)
		sys, err := m.Site(errCtx, "test-site", types.Settings{
			ESS:           "tesla",
			MinBatterySOC: 20.0,
		})
		require.NoError(t, err)

		teslaSys := sys.(*Tesla)
		teslaSys.token = "mock-access"
		teslaSys.energySiteID = 1234
		teslaSys.baseURL = ts.URL
		teslaSys.verifyDelay = 1 * time.Millisecond

		var wg sync.WaitGroup
		testCtx := common.CtxWithWaitGroup(errCtx, &wg)

		changed, err := teslaSys.SetModes(testCtx, types.BatteryModeLoad, types.SolarModeAny, types.ModesOptions{MinimumSOC: 10})
		require.NoError(t, err)
		assert.True(t, changed)
		wg.Wait()

		assert.Equal(t, 2, backupCalls)
		assert.Empty(t, logBuf.String(), "401 on verifyBackupReserve retry must not emit ERROR logs")

		// Verify non-auth 500 error on retry still emits ERROR log
		backupCalls = 0
		siteInfoCalls = 0
		retryStatus = http.StatusInternalServerError
		_, err = teslaSys.SetModes(testCtx, types.BatteryModeLoad, types.SolarModeAny, types.ModesOptions{MinimumSOC: 10})
		require.NoError(t, err)
		wg.Wait()

		assert.Equal(t, 2, backupCalls)
		assert.Contains(t, logBuf.String(), "tesla backup reserve verification retry: failed to update tesla backup reserve")
	})

	t.Run("SetModes Delayed Verification Survives Child Context Cancel And Respects Parent Cancel", func(t *testing.T) {
		t.Run("SurvivesChildContextCancel", func(t *testing.T) {
			var backupPosts atomic.Int32
			var siteInfoCalls atomic.Int32
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					calls := siteInfoCalls.Add(1)
					reserve := 20.0
					if calls > 1 {
						reserve = 50.0
					}
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"backup_reserve_percent": reserve,
							"default_real_mode":      "self_consumption",
							"nameplate_energy":       13500.0,
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					soc := 50.0
					if siteInfoCalls.Load() > 1 {
						soc = 50.2
					}
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"percentage_charged": soc,
						},
					})
				case "/api/1/energy_sites/1234/backup":
					backupPosts.Add(1)
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{"code": 200},
					})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{
				ESS:           "tesla",
				MinBatterySOC: 20.0,
			})
			require.NoError(t, err)

			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL
			teslaSys.verifyDelay = 25 * time.Millisecond

			var wg sync.WaitGroup
			parentCtx := common.CtxWithWaitGroup(ctx, &wg)
			siteCtx, cancelSite := context.WithTimeout(parentCtx, time.Second)

			changed, err := teslaSys.SetModes(siteCtx, types.BatteryModeLoad, types.SolarModeAny, types.ModesOptions{MinimumSOC: 10})
			require.NoError(t, err)
			assert.True(t, changed)

			// Cancel child siteCtx immediately as performSiteUpdate's defer cancel() does.
			cancelSite()

			wg.Wait()
			assert.Equal(t, int32(2), backupPosts.Load(), "expected verification retry post even after child siteCtx was canceled")
		})

		t.Run("AbortsPromptlyOnParentContextCancel", func(t *testing.T) {
			var backupPosts atomic.Int32
			var siteInfoCalls atomic.Int32
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					siteInfoCalls.Add(1)
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"backup_reserve_percent": 20.0,
							"default_real_mode":      "self_consumption",
							"nameplate_energy":       13500.0,
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"percentage_charged": 50.0,
						},
					})
				case "/api/1/energy_sites/1234/backup":
					backupPosts.Add(1)
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{"code": 200},
					})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{
				ESS:           "tesla",
				MinBatterySOC: 20.0,
			})
			require.NoError(t, err)

			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-access"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL
			teslaSys.verifyDelay = 5 * time.Second

			outerCtx, cancelOuter := context.WithCancel(ctx)
			var wg sync.WaitGroup
			parentCtx := common.CtxWithWaitGroup(outerCtx, &wg)
			siteCtx, cancelSite := context.WithTimeout(parentCtx, time.Second)

			changed, err := teslaSys.SetModes(siteCtx, types.BatteryModeLoad, types.SolarModeAny, types.ModesOptions{MinimumSOC: 10})
			require.NoError(t, err)
			assert.True(t, changed)
			cancelSite()

			start := time.Now()
			cancelOuter()
			wg.Wait()

			assert.Less(t, time.Since(start), 500*time.Millisecond)
			assert.Equal(t, int32(1), siteInfoCalls.Load(), "verification fetch should not run after outer context is canceled")
			assert.Equal(t, int32(1), backupPosts.Load())
		})
	})

	t.Run("GetStatus Invalid Zero SOC While Discharging", func(t *testing.T) {
		t.Run("Retries And Succeeds When Telemetry Recovers Without Stale Field Leak", func(t *testing.T) {
			var liveStatusCalls atomic.Int32
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"default_real_mode":      "self_consumption",
							"backup_reserve_percent": 10.0,
							"installation_time_zone": "America/New_York",
							"nameplate_energy":       27000.0,
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					call := liveStatusCalls.Add(1)
					if call == 1 {
						json.NewEncoder(w).Encode(map[string]any{
							"response": map[string]any{
								"percentage_charged": 0.0,
								"battery_power":      660.0,
								"load_power":         660.0,
								"grid_power":         0.0,
								"storm_mode_active":  true,
								"grid_status":        "Active",
								"island_status":      "on_grid",
							},
						})
						return
					}
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"percentage_charged": 28.5,
							"battery_power":      650.0,
							"load_power":         650.0,
							"grid_power":         0.0,
							"grid_status":        "Active",
							"island_status":      "on_grid",
						},
					})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)
			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-token"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL
			teslaSys.retryDelay1 = time.Millisecond
			teslaSys.retryDelay2 = time.Millisecond

			status, err := teslaSys.GetStatus(ctx)
			require.NoError(t, err)
			assert.Equal(t, 28.5, status.BatterySOC)
			assert.False(t, status.EmergencyMode, "storm_mode_active from invalid attempt 1 must not leak into attempt 2")
			assert.Equal(t, int32(2), liveStatusCalls.Load())
		})

		t.Run("Fails After Retries On Persistent Zero SOC Discharge", func(t *testing.T) {
			var liveStatusCalls atomic.Int32
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"default_real_mode":      "self_consumption",
							"backup_reserve_percent": 10.0,
							"installation_time_zone": "America/New_York",
							"nameplate_energy":       27000.0,
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					liveStatusCalls.Add(1)
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"percentage_charged": 0.0,
							"battery_power":      660.0,
							"load_power":         660.0,
							"grid_power":         0.0,
							"grid_status":        "Active",
							"island_status":      "on_grid",
						},
					})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)
			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-token"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL
			teslaSys.retryDelay1 = time.Millisecond
			teslaSys.retryDelay2 = time.Millisecond

			_, err = teslaSys.GetStatus(ctx)
			require.Error(t, err)
			assert.ErrorIs(t, err, errTeslaInvalidLiveStatus)
			assert.Equal(t, int32(3), liveStatusCalls.Load())
		})

		t.Run("Allows Legitimate Zero SOC When Idle Charging Or At Threshold", func(t *testing.T) {
			var batteryPowerW atomic.Int64
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"default_real_mode":      "self_consumption",
							"backup_reserve_percent": 0.0,
							"installation_time_zone": "America/Los_Angeles",
							"nameplate_energy":       13500.0,
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"percentage_charged": 0.0,
							"battery_power":      float64(batteryPowerW.Load()),
							"load_power":         1000.0,
							"grid_power":         1000.0,
							"grid_status":        "Active",
							"island_status":      "on_grid",
						},
					})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)
			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-token"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL
			teslaSys.retryDelay1 = time.Millisecond
			teslaSys.retryDelay2 = time.Millisecond

			// Idle at 0% SOC
			status, err := teslaSys.GetStatus(ctx)
			require.NoError(t, err)
			assert.Equal(t, 0.0, status.BatterySOC)

			// Charging from solar at 0% SOC
			batteryPowerW.Store(-500)
			teslaSys.liveStatusExpiry = time.Time{}
			status, err = teslaSys.GetStatus(ctx)
			require.NoError(t, err)
			assert.Equal(t, 0.0, status.BatterySOC)
			assert.Equal(t, -0.5, status.BatteryKW)

			// At exact 100W threshold (allowed)
			batteryPowerW.Store(100)
			teslaSys.liveStatusExpiry = time.Time{}
			status, err = teslaSys.GetStatus(ctx)
			require.NoError(t, err)
			assert.Equal(t, 0.0, status.BatterySOC)

			// Above 100W threshold (rejected)
			batteryPowerW.Store(101)
			teslaSys.liveStatusExpiry = time.Time{}
			_, err = teslaSys.GetStatus(ctx)
			require.Error(t, err)
			assert.ErrorIs(t, err, errTeslaInvalidLiveStatus)
		})

		t.Run("Rejects Negative And OutOfRange SOC", func(t *testing.T) {
			var payloadMu sync.Mutex
			livePayload := `{"response":{"percentage_charged":-1.0,"battery_power":0,"grid_status":"Active"}}`
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"default_real_mode":      "self_consumption",
							"backup_reserve_percent": 10.0,
							"installation_time_zone": "America/New_York",
							"nameplate_energy":       27000.0,
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					payloadMu.Lock()
					p := livePayload
					payloadMu.Unlock()
					w.Write([]byte(p))
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)
			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-token"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL
			teslaSys.retryDelay1 = time.Millisecond
			teslaSys.retryDelay2 = time.Millisecond

			// Negative percentage_charged
			_, err = teslaSys.GetStatus(ctx)
			require.Error(t, err)
			assert.ErrorIs(t, err, errTeslaInvalidLiveStatus)

			// Out-of-range > 100.5%
			payloadMu.Lock()
			livePayload = `{"response":{"percentage_charged":150.0,"battery_power":0,"grid_status":"Active"}}`
			payloadMu.Unlock()
			_, err = teslaSys.GetStatus(ctx)
			require.Error(t, err)
			assert.ErrorIs(t, err, errTeslaInvalidLiveStatus)

			// Direct NaN/Inf checks
			assert.True(t, isInvalidTeslaLiveStatus(teslaLiveStatusResponse{PercentageCharged: math.NaN()}))
			assert.True(t, isInvalidTeslaLiveStatus(teslaLiveStatusResponse{PercentageCharged: math.Inf(1)}))
			assert.True(t, isInvalidTeslaLiveStatus(teslaLiveStatusResponse{PercentageCharged: math.Inf(-1)}))
			assert.False(t, isInvalidTeslaLiveStatus(teslaLiveStatusResponse{PercentageCharged: 100.0}))
		})

		t.Run("Authenticate Succeeds Without Retrying And Clears Cache On Invalid Live Status", func(t *testing.T) {
			var liveStatusCalls atomic.Int32
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"default_real_mode":      "self_consumption",
							"backup_reserve_percent": 10.0,
							"installation_time_zone": "America/New_York",
							"nameplate_energy":       27000.0,
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					liveStatusCalls.Add(1)
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"percentage_charged": 0.0,
							"battery_power":      660.0,
							"load_power":         660.0,
							"grid_power":         0.0,
							"grid_status":        "Active",
							"island_status":      "on_grid",
						},
					})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)
			teslaSys := sys.(*Tesla)
			teslaSys.retryDelay1 = time.Millisecond
			teslaSys.retryDelay2 = time.Millisecond
			// Pre-populate a warm cache to verify refresh invalidates it even on error.
			teslaSys.liveStatusCache = teslaLiveStatusResponse{PercentageCharged: 50.0}
			teslaSys.liveStatusExpiry = time.Now().Add(time.Minute)

			creds := types.Credentials{
				Tesla: &types.TeslaCredentials{
					AccessToken:  "mock-token",
					EnergySiteID: 1234,
					Region:       "NA",
					Expiry:       time.Now().Add(time.Hour),
				},
			}
			_, _, err = teslaSys.Authenticate(ctx, creds)
			require.NoError(t, err)
			assert.True(t, teslaSys.liveStatusExpiry.IsZero(), "failed refresh must clear cached live_status")
			assert.Equal(t, int32(1), liveStatusCalls.Load(), "Authenticate must not spend retry delays on invalid live_status")

			// Subsequent GetStatus must not serve stale 50% cache and must retry 3x before failing.
			_, err = teslaSys.GetStatus(ctx)
			require.Error(t, err)
			assert.ErrorIs(t, err, errTeslaInvalidLiveStatus)
			assert.Equal(t, int32(4), liveStatusCalls.Load())
		})

		t.Run("SetModes Fails Cleanly Without Issuing Posts On Invalid Live Status", func(t *testing.T) {
			var postCalls atomic.Int32
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Method == http.MethodPost {
					postCalls.Add(1)
				}
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"default_real_mode":      "self_consumption",
							"backup_reserve_percent": 10.0,
							"battery_count":          2,
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"percentage_charged": 0.0,
							"battery_power":      660.0,
							"grid_status":        "Active",
						},
					})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)
			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-token"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL
			teslaSys.retryDelay1 = time.Millisecond
			teslaSys.retryDelay2 = time.Millisecond

			changed, err := teslaSys.SetModes(ctx, types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{MinimumSOC: 10, ChargeToSOC: 10})
			require.Error(t, err)
			assert.ErrorIs(t, err, errTeslaInvalidLiveStatus)
			assert.False(t, changed)
			assert.Equal(t, int32(0), postCalls.Load())
		})

		t.Run("VerifyBackupReserve Bails Out Without Retrying Backup On Invalid Live Status", func(t *testing.T) {
			var siteInfoCalls atomic.Int32
			var liveStatusCalls atomic.Int32
			var backupPosts atomic.Int32
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/1/energy_sites/1234/site_info":
					siteInfoCalls.Add(1)
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"default_real_mode":      "backup",
							"backup_reserve_percent": 100.0,
							"battery_count":          2,
						},
					})
				case "/api/1/energy_sites/1234/live_status":
					liveStatusCalls.Add(1)
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{
							"percentage_charged": 0.0,
							"battery_power":      660.0,
							"load_power":         660.0,
							"grid_power":         0.0,
							"grid_status":        "Active",
							"island_status":      "on_grid",
						},
					})
				case "/api/1/energy_sites/1234/backup":
					backupPosts.Add(1)
					json.NewEncoder(w).Encode(map[string]any{
						"response": map[string]any{"code": 200},
					})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()

			m := teslaMap(ts)
			sys, err := m.Site(ctx, "test-site", types.Settings{ESS: "tesla"})
			require.NoError(t, err)
			teslaSys := sys.(*Tesla)
			teslaSys.token = "mock-token"
			teslaSys.energySiteID = 1234
			teslaSys.baseURL = ts.URL
			teslaSys.retryDelay1 = time.Millisecond
			teslaSys.retryDelay2 = time.Millisecond
			teslaSys.verifyDelay = time.Millisecond

			teslaSys.verifyBackupReserve(ctx, types.BatteryModeChargeAny, 100.0, teslaLiveStatusResponse{
				PercentageCharged: 28.0,
				BatteryPowerW:     660.0,
			})
			assert.Equal(t, int32(1), siteInfoCalls.Load())
			assert.Equal(t, int32(3), liveStatusCalls.Load())
			assert.Equal(t, int32(0), backupPosts.Load())
		})
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}
