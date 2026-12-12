package ess

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/controller"
	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

//nolint:errcheck // mock HTTP test server responses
func TestFranklin(t *testing.T) {
	t.Run("GetStatus", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"token": "mock-tok"},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"totalCap": 30.0, "peHwVerList": []int{0, 20}},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": []map[string]any{
						{"id": 1, "modelName": "aPower X", "peHwVersion": 0, "ratedCap": 13600, "chargePower": 5000, "dischargePower": 5000, "derateFlag": 0},
						{"id": 2, "modelName": "aPower 2", "peHwVersion": 20, "ratedCap": 15000, "chargePower": 8000, "dischargePower": 10000, "derateFlag": 1},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"globalGridChargeMax": 15.0, "gridFeedMaxFlag": 2, "gridMaxFlag": 2},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 138224.0, "workMode": 2, "soc": 88.5}, // Matches current SOC -> Standby
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 138224.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				runtimeData := map[string]any{
					"soc":       88.5,
					"p_fhp":     1500.0,
					"mode":      138224.0, // Self consumption ID
					"timestamp": time.Now().Unix(),
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid":           true,
						"runtimeData":     runtimeData,
						"currentWorkMode": 2,
					},
				})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
			settings:    types.Settings{MinBatterySOC: 10},
		}

		status, err := f.GetStatus(context.Background())
		require.NoError(t, err, "GetStatus should succeed")

		assert.Equal(t, 88.5, status.BatterySOC, "BatterySOC should match")
		assert.Equal(t, 30.0, status.BatteryCapacityKWH, "BatteryCapacityKWH should match")
		assert.Equal(t, 13.0, status.MaxBatteryChargeKW, "MaxBatteryChargeKW should match 5kW + 8kW")
		assert.Equal(t, 15.0, status.MaxBatteryDischargeKW, "MaxBatteryDischargeKW should match 5kW + 10kW")
		assert.Equal(t, 15.0, status.MaxGridImportKW, "MaxGridImportKW should match globalGridChargeMax when gridMax unset")
		assert.Zero(t, status.MaxGridExportKW, "MaxGridExportKW should be 0 when unset")
		assert.True(t, status.ElevatedMinBatterySOC, "ElevatedMinBatterySOC should be true")
		assert.True(t, status.BatteryAboveMinSOC, "BatteryAboveMinSOC should be true")
		assert.False(t, status.ManagedTOUMode, "ManagedTOUMode should be false for self-consumption")
		assert.NotEmpty(t, status.TimeLocation, "TimeLocation should be populated")
	})

	t.Run("GetStatus GridPowerLimits", func(t *testing.T) {
		var powerControlResult map[string]any
		var powerControlCalls int
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"totalCap": 30.0, "peHwVerList": []int{20, 20}, "zoneInfo": "UTC"},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": []map[string]any{
						{"id": 2, "modelName": "aPower 2", "peHwVersion": 20, "ratedCap": 15000, "chargePower": 8000, "dischargePower": 10000, "derateFlag": 1},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				powerControlCalls++
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  powerControlResult,
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": []map[string]any{{"id": 1.0, "workMode": 2}}, "currendId": 1.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid":           true,
						"runtimeData":     map[string]any{"soc": 80.0, "timestamp": time.Now().Unix()},
						"currentWorkMode": 2,
					},
				})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		newClient := func() *Franklin {
			return &Franklin{
				client:    ts.Client(),
				baseURL:   ts.URL,
				gatewayID: "g",
			}
		}

		// 1. Capped grid export (11 kW) and grid import (30 kW) on a 2x aPower 2 (16 kW / 20 kW) system
		powerControlResult = map[string]any{
			"gridFeedMax":            11.0,
			"globalGridDischargeMax": 11.0,
			"gridFeedMaxFlag":        2,
			"gridMax":                30.0,
			"globalGridChargeMax":    30.0,
			"gridMaxFlag":            2,
			"peakDemandGridMax":      nil,
		}
		f := newClient()
		status, err := f.GetStatus(context.Background())
		require.NoError(t, err)
		assert.Equal(t, 16.0, status.MaxBatteryChargeKW)
		assert.Equal(t, 20.0, status.MaxBatteryDischargeKW)
		assert.Equal(t, 30.0, status.MaxGridImportKW)
		assert.Equal(t, 11.0, status.MaxGridExportKW)

		// Subsequent GridSettings call reuses the cached power control response
		callsBefore := powerControlCalls
		gs, err := f.GridSettings(context.Background())
		require.NoError(t, err)
		assert.True(t, gs.GridChargeBatteries)
		assert.True(t, gs.GridExportBatteries)
		assert.Equal(t, callsBefore, powerControlCalls)

		// 2. Uncapped (-1 sentinel) leaves grid limits at 0 (unlimited)
		powerControlResult = map[string]any{
			"gridFeedMax":            -1.0,
			"globalGridDischargeMax": -1.0,
			"gridFeedMaxFlag":        2,
			"gridMax":                -1.0,
			"globalGridChargeMax":    -1.0,
			"gridMaxFlag":            2,
		}
		f = newClient()
		status, err = f.GetStatus(context.Background())
		require.NoError(t, err)
		assert.Zero(t, status.MaxGridImportKW)
		assert.Zero(t, status.MaxGridExportKW)

		// 3. Tighter peakDemandGridMax overrides gridMax
		powerControlResult = map[string]any{
			"gridFeedMax":       -1.0,
			"gridMax":           30.0,
			"peakDemandGridMax": 12.5,
		}
		f = newClient()
		status, err = f.GetStatus(context.Background())
		require.NoError(t, err)
		assert.Equal(t, 12.5, status.MaxGridImportKW)
		assert.Zero(t, status.MaxGridExportKW)
	})

	t.Run("GetStatus ManagedTOUMode", func(t *testing.T) {
		t.Run("Direct Solar Export", func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
					json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
					json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"totalCap": 30.0, "peHwVerList": []int{0}}})
					return
				}
				if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
					json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": []map[string]any{}})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
					json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"globalGridChargeMax": 15.0}})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
					list := []map[string]any{
						{"id": 11111.0, "workMode": 1, "soc": 20.0, "name": "Direct Solar Export"}, // RateRudder provisioned TOU active
					}
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"list": list, "currendId": 11111.0},
					})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result": map[string]any{
							"valid":           true,
							"runtimeData":     map[string]any{"soc": 50.0, "timestamp": time.Now().Unix()},
							"currentWorkMode": 1,
						},
					})
					return
				}
				http.Error(w, "not found: "+r.URL.Path, 404)
			}))
			defer ts.Close()

			f := &Franklin{
				client:      ts.Client(),
				baseURL:     ts.URL,
				username:    "u",
				md5Password: "p",
				gatewayID:   "g",
				settings:    types.Settings{MinBatterySOC: 10},
			}

			status, err := f.GetStatus(context.Background())
			require.NoError(t, err, "GetStatus should succeed")
			assert.True(t, status.ManagedTOUMode, "ManagedTOUMode should be true when workMode is 1 and name is Direct Solar Export")
		})

		t.Run("Customer Utility Plan", func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
					json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
					json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"totalCap": 30.0, "peHwVerList": []int{0}}})
					return
				}
				if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
					json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": []map[string]any{}})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
					json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"globalGridChargeMax": 15.0}})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
					list := []map[string]any{
						{"id": 11111.0, "workMode": 1, "soc": 20.0, "name": "Time of Use"}, // Customer TOU active
					}
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"list": list, "currendId": 11111.0},
					})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result": map[string]any{
							"valid":           true,
							"runtimeData":     map[string]any{"soc": 50.0, "timestamp": time.Now().Unix()},
							"currentWorkMode": 1,
						},
					})
					return
				}
				http.Error(w, "not found: "+r.URL.Path, 404)
			}))
			defer ts.Close()

			f := &Franklin{
				client:      ts.Client(),
				baseURL:     ts.URL,
				username:    "u",
				md5Password: "p",
				gatewayID:   "g",
				settings:    types.Settings{MinBatterySOC: 10},
			}

			status, err := f.GetStatus(context.Background())
			require.NoError(t, err, "GetStatus should succeed")
			assert.False(t, status.ManagedTOUMode, "Customer utility TOU must not report ManagedTOUMode")
		})
	})

	t.Run("GetStatus Invalid", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"totalCap": 30.0}})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": []map[string]any{}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"list": []map[string]any{}}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": false,
					},
				})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:    ts.Client(),
			baseURL:   ts.URL,
			gatewayID: "g",
		}

		_, err := f.GetStatus(context.Background())
		require.Error(t, err)
		assert.ErrorContains(t, err, "getDeviceCompositeInfo returned invalid status")
	})

	t.Run("GetStatus Invalid Status Retry Success", func(t *testing.T) {
		var compositeAttempts int
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"totalCap": 30.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": []map[string]any{
						{"id": 1, "modelName": "aPower X", "peHwVersion": 0, "ratedCap": 13600, "chargePower": 5000, "dischargePower": 5000, "derateFlag": 0},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"list": []map[string]any{}}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				compositeAttempts++
				if compositeAttempts < 3 {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result": map[string]any{
							"valid": false,
						},
					})
				} else {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result": map[string]any{
							"valid": true,
							"runtimeData": map[string]any{
								"soc": 75.0,
							},
						},
					})
				}
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:    ts.Client(),
			baseURL:   ts.URL,
			gatewayID: "g",
		}

		status, err := f.GetStatus(context.Background())
		require.NoError(t, err)
		assert.Equal(t, 75.0, status.BatterySOC)
		assert.Equal(t, 3, compositeAttempts)
	})

	t.Run("GetStatus Stale Runtime Data Retry", func(t *testing.T) {
		var compositeAttempts int
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"totalCap": 30.0}})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": []map[string]any{}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"list": []map[string]any{}}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				compositeAttempts++
				if compositeAttempts == 1 {
					assert.Equal(t, "1", r.URL.Query().Get("refreshFlag"))
					// Stale data timestamp (6 minutes old)
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result": map[string]any{
							"valid": true,
							"runtimeData": map[string]any{
								"soc":       50.0,
								"timestamp": time.Now().Add(-6 * time.Minute).Unix(),
							},
						},
					})
				} else {
					assert.Equal(t, "0", r.URL.Query().Get("refreshFlag"))
					// Fresh data timestamp
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result": map[string]any{
							"valid": true,
							"runtimeData": map[string]any{
								"soc":       80.0,
								"timestamp": time.Now().Unix(),
							},
						},
					})
				}
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:    ts.Client(),
			baseURL:   ts.URL,
			gatewayID: "g",
		}

		status, err := f.GetStatus(context.Background())
		require.NoError(t, err)
		assert.Equal(t, 80.0, status.BatterySOC)
		assert.Equal(t, 2, compositeAttempts)
	})

	t.Run("GetStatus Retry On Rate Limit (429)", func(t *testing.T) {
		compositeAttempts := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"totalCap": 30.0}})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": []map[string]any{}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"list": []map[string]any{}}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				compositeAttempts++
				if compositeAttempts == 1 {
					assert.Equal(t, "1", r.URL.Query().Get("refreshFlag"))
					http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
					return
				}
				assert.Equal(t, "0", r.URL.Query().Get("refreshFlag"))
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": true,
						"runtimeData": map[string]any{
							"soc":       75.0,
							"timestamp": time.Now().Unix(),
						},
					},
				})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:    ts.Client(),
			baseURL:   ts.URL,
			gatewayID: "g",
		}

		status, err := f.GetStatus(context.Background())
		require.NoError(t, err)
		assert.Equal(t, 75.0, status.BatterySOC)
		assert.Equal(t, 2, compositeAttempts)
	})

	t.Run("GetStatus Retry Retains RefreshFlag 0 On Attempt 3", func(t *testing.T) {
		compositeAttempts := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"totalCap": 30.0}})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": []map[string]any{}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"list": []map[string]any{}}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				compositeAttempts++
				if compositeAttempts == 1 {
					assert.Equal(t, "1", r.URL.Query().Get("refreshFlag"))
					http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
					return
				}
				if compositeAttempts == 2 {
					assert.Equal(t, "0", r.URL.Query().Get("refreshFlag"))
					http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
					return
				}
				assert.Equal(t, "0", r.URL.Query().Get("refreshFlag"))
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": true,
						"runtimeData": map[string]any{
							"soc":       70.0,
							"timestamp": time.Now().Unix(),
						},
					},
				})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:    ts.Client(),
			baseURL:   ts.URL,
			gatewayID: "g",
		}

		status, err := f.GetStatus(context.Background())
		require.NoError(t, err)
		assert.Equal(t, 70.0, status.BatterySOC)
		assert.Equal(t, 3, compositeAttempts)
	})

	t.Run("GetStatus Grid Status", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"totalCap": 30.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  []map[string]any{},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": []map[string]any{}},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": true,
						"runtimeData": map[string]any{
							"offGirdFlag": 1,
						},
					},
				})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:    ts.Client(),
			baseURL:   ts.URL,
			gatewayID: "g",
		}

		status, err := f.GetStatus(context.Background())
		require.NoError(t, err)
		assert.True(t, status.GridUnavailable)
	})

	t.Run("GetStatus VPP Active", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"totalCap": 30.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  []map[string]any{},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": []map[string]any{}},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": true,
						"runtimeData": map[string]any{
							"soc":  75.0,
							"mode": 9,
						},
					},
				})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:    ts.Client(),
			baseURL:   ts.URL,
			gatewayID: "g",
		}

		status, err := f.GetStatus(context.Background())
		require.NoError(t, err)
		assert.True(t, status.VPPActive)
	})

	t.Run("GetStatus VPP Applicable and Future Event", func(t *testing.T) {
		var futureEventStart string
		var futureEventEnd string
		var latestEventStatus int
		var ehEventsResult []map[string]any

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"totalCap": 30.0, "timeZone": "UTC"},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  []map[string]any{},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"list": []map[string]any{},
						"vppSocVo": map[string]any{
							"vppSocDisplayFlag": true,
							"vppSoc":            20.0,
						},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": true,
						"runtimeData": map[string]any{
							"soc": 75.0,
						},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/queryProgramDetails" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"latestEventId":        "def9ae16-24d0-4333-9d5d-d6cf8452d64a",
						"latestEventStartTime": futureEventStart,
						"latestEventEndTime":   futureEventEnd,
						"programName":          "Eversource-ess",
						"vppSoc":               20.0,
						"latestEventStatus":    latestEventStatus,
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/queryEHEvents" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  ehEventsResult,
				})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:    ts.Client(),
			baseURL:   ts.URL,
			gatewayID: "g",
		}

		// 1. One future event in program details, matching one in queryEHEvents (status = 2, OptOut = false)
		futureEventStart = time.Now().UTC().Add(2 * time.Hour).Format("2006-01-02 15:04:05")
		futureEventEnd = time.Now().UTC().Add(4 * time.Hour).Format("2006-01-02 15:04:05")
		latestEventStatus = 2
		ehEventsResult = []map[string]any{
			{
				"eventId":     "def9ae16-24d0-4333-9d5d-d6cf8452d64a",
				"vppSoc":      15.0,
				"startTime":   futureEventStart,
				"endTime":     futureEventEnd,
				"eventStatus": 2,
			},
		}
		status, err := f.GetStatus(context.Background())
		require.NoError(t, err)
		if assert.Len(t, status.VPPEvents, 1) {
			assert.Equal(t, "Eversource-ess", status.VPPEvents[0].Description)
			assert.Equal(t, 15.0, status.VPPEvents[0].VPPSoc)
			assert.False(t, status.VPPEvents[0].OptOut)
		}

		// 2. Multiple upcoming events in queryEHEvents (deduplicated against program details and sorted by TSStart)
		futureEventStart = time.Now().UTC().Add(5 * time.Hour).Format("2006-01-02 15:04:05")
		futureEventEnd = time.Now().UTC().Add(7 * time.Hour).Format("2006-01-02 15:04:05")
		latestEventStatus = 2
		ehEventsResult = []map[string]any{
			{
				"eventId":     "id1",
				"vppSoc":      20.0,
				"startTime":   time.Now().UTC().Add(3 * time.Hour).Format("2006-01-02 15:04:05"),
				"endTime":     time.Now().UTC().Add(5 * time.Hour).Format("2006-01-02 15:04:05"),
				"eventStatus": 3, // OptOut = true
			},
			{
				"eventId":     "id2",
				"vppSoc":      25.0,
				"startTime":   time.Now().UTC().Add(1 * time.Hour).Format("2006-01-02 15:04:05"),
				"endTime":     time.Now().UTC().Add(3 * time.Hour).Format("2006-01-02 15:04:05"),
				"eventStatus": 2, // OptOut = false
			},
			{
				"eventId":     "def9ae16-24d0-4333-9d5d-d6cf8452d64a",
				"vppSoc":      30.0,
				"startTime":   futureEventStart,
				"endTime":     futureEventEnd,
				"eventStatus": 0, // OptOut = false
			},
		}
		status, err = f.GetStatus(context.Background())
		require.NoError(t, err)
		if assert.Len(t, status.VPPEvents, 3) {
			// Sorting order verification:
			// Event id2 (1 hour out) -> Event id1 (3 hours out) -> Event def9ae16 (5 hours out)
			assert.Equal(t, 25.0, status.VPPEvents[0].VPPSoc)
			assert.False(t, status.VPPEvents[0].OptOut)

			assert.Equal(t, 20.0, status.VPPEvents[1].VPPSoc)
			assert.True(t, status.VPPEvents[1].OptOut)

			assert.Equal(t, 30.0, status.VPPEvents[2].VPPSoc)
			assert.False(t, status.VPPEvents[2].OptOut)
		}

		// 3. Fallback to queryProgramDetails if queryEHEvents is empty
		futureEventStart = time.Now().UTC().Add(2 * time.Hour).Format("2006-01-02 15:04:05")
		futureEventEnd = time.Now().UTC().Add(4 * time.Hour).Format("2006-01-02 15:04:05")
		latestEventStatus = 4 // OptOut = true
		ehEventsResult = []map[string]any{}
		status, err = f.GetStatus(context.Background())
		require.NoError(t, err)
		if assert.Len(t, status.VPPEvents, 1) {
			assert.Equal(t, 20.0, status.VPPEvents[0].VPPSoc)
			assert.True(t, status.VPPEvents[0].OptOut)
		}

		// 4. Past latest event (no events returned even if queryEHEvents has future events)
		futureEventStart = time.Now().UTC().Add(-4 * time.Hour).Format("2006-01-02 15:04:05")
		futureEventEnd = time.Now().UTC().Add(-2 * time.Hour).Format("2006-01-02 15:04:05")
		latestEventStatus = 2
		ehEventsResult = []map[string]any{
			{
				"eventId":     "id1",
				"vppSoc":      20.0,
				"startTime":   time.Now().UTC().Add(3 * time.Hour).Format("2006-01-02 15:04:05"),
				"endTime":     time.Now().UTC().Add(5 * time.Hour).Format("2006-01-02 15:04:05"),
				"eventStatus": 2,
			},
		}
		status, err = f.GetStatus(context.Background())
		require.NoError(t, err)
		assert.Empty(t, status.VPPEvents)
	})

	t.Run("GetStatus Alarms", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"token": "mock-tok"},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"totalCap": 30.0, "timeZone": "UTC"},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": []map[string]any{
						{"id": 1, "modelName": "aPower X", "peHwVersion": 0, "ratedCap": 13600, "chargePower": 5000, "dischargePower": 5000, "derateFlag": 0},
						{"id": 2, "modelName": "aPower 2", "peHwVersion": 20, "ratedCap": 15000, "chargePower": 8000, "dischargePower": 10000, "derateFlag": 1},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 0, "gridFeedMaxFlag": 0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 1.0, "workMode": 1},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 1.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": true,
						"runtimeData": map[string]any{
							"soc": 50.0,
						},
						"currentAlarmVOList": []map[string]any{
							{
								"logName":          "Test Alarm",
								"alarmExplanation": "Test Description",
								"alarmCode":        "E123",
								"time":             "2023-10-27 12:00:00",
							},
						},
					},
				})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
			settings:    types.Settings{MinBatterySOC: 10},
		}

		status, err := f.GetStatus(context.Background())
		require.NoError(t, err, "GetStatus should succeed")
		require.Len(t, status.Alarms, 1, "should have 1 alarm")
		assert.Equal(t, "Test Alarm", status.Alarms[0].Name)
		assert.Equal(t, "Test Description", status.Alarms[0].Description)
		assert.Equal(t, "E123", status.Alarms[0].Code)

		expectedTime, _ := time.Parse(time.DateTime, "2023-10-27 12:00:00")
		assert.Equal(t, expectedTime.UTC(), status.Alarms[0].Timestamp.UTC())
	})

	t.Run("GetStatus Alarms Filtered", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"token": "mock-tok"},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"totalCap": 30.0, "timeZone": "UTC"},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": []map[string]any{
						{"id": 1, "modelName": "aPower X", "peHwVersion": 0, "ratedCap": 13600, "chargePower": 5000, "dischargePower": 5000, "derateFlag": 0},
						{"id": 2, "modelName": "aPower 2", "peHwVersion": 20, "ratedCap": 15000, "chargePower": 8000, "dischargePower": 10000, "derateFlag": 1},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 0, "gridFeedMaxFlag": 0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 1.0, "workMode": 1},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 1.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": true,
						"runtimeData": map[string]any{
							"soc": 50.0,
						},
						"currentAlarmVOList": []map[string]any{
							{
								"logName":          "SIM card not inserted",
								"alarmExplanation": "Ignore this",
								"alarmCode":        "E001",
								"time":             "2023-10-27 12:00:00",
							},
							{
								"logName":          "No PV Current Detected",
								"alarmExplanation": "Ignore this too",
								"alarmCode":        "1032",
								"time":             "2023-10-27 12:00:02",
							},
							{
								"logName":          "Minor Warning",
								"alarmExplanation": "Level 1 warning while not faulted",
								"alarmCode":        "W001",
								"level":            1,
								"time":             "2023-10-27 12:00:03",
							},
							{
								"logName":          "Real Alarm",
								"alarmExplanation": "Don't ignore this",
								"alarmCode":        "E002",
								"level":            2,
								"time":             "2023-10-27 12:00:01",
							},
						},
					},
				})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
			settings:    types.Settings{MinBatterySOC: 10},
		}

		status, err := f.GetStatus(context.Background())
		require.NoError(t, err, "GetStatus should succeed")
		if assert.Len(t, status.Alarms, 1, "should have only 1 alarm (SIM card, PV, and level 1 non-fault alarms should be ignored)") {
			assert.Equal(t, "Real Alarm", status.Alarms[0].Name)
		}
	})

	t.Run("GetStatus BMS Heating And Under Temperature Alarms", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"token": "mock-tok"},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"totalCap": 30.0, "timeZone": "UTC"},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": []map[string]any{
						{"id": 2, "modelName": "aPower 2", "peHwVersion": 20, "ratedCap": 15000, "chargePower": 8000, "dischargePower": 10000, "derateFlag": 1},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 0, "gridFeedMaxFlag": 0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 1.0, "workMode": 2},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 1.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid":        true,
						"deviceStatus": 1,
						"runtimeData": map[string]any{
							"soc":            79.684,
							"run_status":     1,
							"p_fhp":          -0.871,
							"fhpPower":       []float64{-0.435, -0.436},
							"bms_heat_state": []int{3, 3},
						},
						"currentAlarmVOList": []map[string]any{
							{
								"logName":          "NO.1 BMS Charge Under Temperature",
								"alarmExplanation": "Low ambient temperature",
								"alarmCode":        "610E",
								"commonAlarmCode":  "6#0E",
								"level":            1,
								"time":             "2023-10-27 04:00:00",
							},
							{
								"logName":          "NO.2 BMS Charge Under Temperature",
								"alarmExplanation": "Low ambient temperature",
								"alarmCode":        "620E",
								"commonAlarmCode":  "6#0E",
								"level":            1,
								"time":             "2023-10-27 04:30:00",
							},
						},
					},
				})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
			settings:    types.Settings{MinBatterySOC: 10},
		}

		status, err := f.GetStatus(context.Background())
		require.NoError(t, err, "GetStatus should succeed")
		assert.Empty(t, status.Alarms, "BMS Charge Under Temperature alarms should be ignored across multiple batteries")
		assert.False(t, status.BatteryChargingDisabled, "BatteryChargingDisabled should not be set for BMS Charge Under Temperature")
		assert.True(t, status.BatteryHeating, "BatteryHeating should be true when bms_heat_state has active entries")
	})

	t.Run("GetStatus Level 1 Alarm In Fault Status", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"token": "mock-tok"},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"totalCap": 30.0, "timeZone": "UTC"},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": []map[string]any{
						{"id": 2, "modelName": "aPower 2", "peHwVersion": 20, "ratedCap": 15000, "chargePower": 8000, "dischargePower": 10000, "derateFlag": 1},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 0, "gridFeedMaxFlag": 0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 1.0, "workMode": 1},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 1.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": true,
						"runtimeData": map[string]any{
							"soc":        50.0,
							"run_status": 3, // franklinRunStatusFault
						},
						"currentAlarmVOList": []map[string]any{
							{
								"logName":          "System Fault Alarm",
								"alarmExplanation": "System is in fault status",
								"alarmCode":        "F001",
								"level":            1,
								"time":             "2023-10-27 12:00:00",
							},
						},
					},
				})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
			settings:    types.Settings{MinBatterySOC: 10},
		}

		status, err := f.GetStatus(context.Background())
		require.NoError(t, err, "GetStatus should succeed")
		if assert.Len(t, status.Alarms, 1, "level 1 alarm should be included when run_status is fault") {
			assert.Equal(t, "System Fault Alarm", status.Alarms[0].Name)
		}
	})

	t.Run("SetModes", func(t *testing.T) {
		var callOrder []string
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"valid": true},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 11111.0, "workMode": 1}, // TOU
					{"id": 22222.0, "workMode": 2}, // Self-consumption
					{"id": 33333.0, "workMode": 3}, // Backup
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": []map[string]any{
						{"id": 1, "modelName": "aPower X", "peHwVersion": 0, "ratedCap": 13600, "chargePower": 5000, "dischargePower": 5000, "derateFlag": 0},
						{"id": 2, "modelName": "aPower 2", "peHwVersion": 20, "ratedCap": 15000, "chargePower": 8000, "dischargePower": 10000, "derateFlag": 1},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 1, "gridFeedMaxFlag": 3},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateSocV2" {
				callOrder = append(callOrder, "updateSocV2")
				require.NoError(t, r.ParseForm())
				assert.Equal(t, "2", r.Form.Get("workMode"), "workMode should be 2")
				assert.Equal(t, "20", r.Form.Get("soc"), "soc should be 20")
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": nil})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateTouModeV2" {
				callOrder = append(callOrder, "updateTouModeV2")
				require.NoError(t, r.ParseForm())
				// We expect SetModes(BatteryModeLoad) -> soc=MinBatterySOC (e.g. 20)
				// This test setup is specific to how SetModes is implemented
				// For Load/SelfConsumption, it sets mode 2 (self-consumption).
				assert.Equal(t, "2", r.Form.Get("workMode"), "workMode should be 2")
				assert.Equal(t, "22222", r.Form.Get("currendId"), "currendId should match")

				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{}})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		// Set settings so MinBatterySOC is set
		err := f.ApplySettings(context.Background(), types.Settings{MinBatterySOC: 20})
		require.NoError(t, err, "ApplySettings should succeed")

		changed, err := f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeAny, types.ModesOptions{})
		require.NoError(t, err, "SetModes should succeed")
		assert.True(t, changed)

		// Verify updateSocV2 was called before updateTouModeV2
		assert.Equal(t, []string{"updateSocV2", "updateTouModeV2"}, callOrder)
	})

	t.Run("SetModes Smart Dispatch Mode Transitions To Self-Consumption", func(t *testing.T) {
		var callOrder []string
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"valid": true, "currentWorkMode": 7},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 11111.0, "workMode": 1},
					{"id": 22222.0, "workMode": 2, "editSocFlag": true},
					{"id": 33333.0, "workMode": 3},
					{"id": 186440.0, "workMode": 7, "name": "Smart Energy Dispatch"},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 186440.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 1, "gridFeedMaxFlag": 3},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateSocV2" {
				callOrder = append(callOrder, "updateSocV2")
				require.NoError(t, r.ParseForm())
				assert.Equal(t, "2", r.Form.Get("workMode"))
				assert.Equal(t, "20", r.Form.Get("soc"))
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": nil})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateTouModeV2" {
				callOrder = append(callOrder, "updateTouModeV2")
				require.NoError(t, r.ParseForm())
				assert.Equal(t, "2", r.Form.Get("workMode"))
				assert.Equal(t, "22222", r.Form.Get("currendId"))
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{}})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}
		err := f.ApplySettings(context.Background(), types.Settings{MinBatterySOC: 20})
		require.NoError(t, err)

		changed, err := f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeAny, types.ModesOptions{})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, []string{"updateSocV2", "updateTouModeV2"}, callOrder)
	})

	t.Run("SetModes Charge Fallback Backup", func(t *testing.T) {
		var callOrder []string
		currentID := 20.0
		scReserveSOC := 20.0
		currentSOC := 30.0
		failModeUpdate := false

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"totalCap": 30.0, "zoneInfo": "UTC"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				workMode := 2
				if currentID == 30.0 {
					workMode = 3
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid":           true,
						"currentWorkMode": workMode,
						"runtimeData": map[string]any{
							"soc":       currentSOC,
							"mode":      currentID,
							"timestamp": time.Now().Unix(),
						},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 10.0, "workMode": 1},
					{"id": 20.0, "workMode": 2, "soc": scReserveSOC, "editSocFlag": true},
					{"id": 30.0, "workMode": 3, "soc": 100.0},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": currentID},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": []map[string]any{
						{"id": 1, "modelName": "aPower X", "peHwVersion": 0, "ratedCap": 13600, "chargePower": 5000, "dischargePower": 5000, "derateFlag": 0},
						{"id": 2, "modelName": "aPower 2", "peHwVersion": 20, "ratedCap": 15000, "chargePower": 8000, "dischargePower": 10000, "derateFlag": 1},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 1, "gridFeedMaxFlag": 3},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateSocV2" {
				callOrder = append(callOrder, "updateSocV2")
				require.NoError(t, r.ParseForm())
				assert.Equal(t, "2", r.Form.Get("workMode"), "updateSocV2 should target workMode 2")
				var parsed float64
				_, scanErr := fmt.Sscanf(r.Form.Get("soc"), "%f", &parsed)
				require.NoError(t, scanErr)
				scReserveSOC = parsed
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": nil})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateTouModeV2" {
				callOrder = append(callOrder, "updateTouModeV2:"+r.FormValue("workMode")+":"+r.FormValue("soc"))
				if failModeUpdate {
					w.WriteHeader(http.StatusInternalServerError)
					w.Write([]byte("gateway busy"))
					return
				}
				if r.FormValue("workMode") == "3" {
					currentID = 30.0
				} else if r.FormValue("workMode") == "2" {
					currentID = 20.0
				}
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{}})
				return
			}
			http.Error(w, "not found "+r.URL.Path, 404)
		}))
		defer ts.Close()

		var warnBuf bytes.Buffer
		warnLogger := slog.New(slog.NewJSONHandler(&warnBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
		baseWarnCtx := log.With(context.Background(), warnLogger)

		countWarnings := func(substr string) int {
			if strings.TrimSpace(warnBuf.String()) == "" {
				return 0
			}
			count := 0
			for _, line := range strings.Split(strings.TrimSpace(warnBuf.String()), "\n") {
				if strings.Contains(line, substr) {
					count++
				}
			}
			return count
		}

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		err := f.ApplySettings(context.Background(), types.Settings{GridChargeBatteries: true, MinBatterySOC: 20})
		require.NoError(t, err, "ApplySettings should succeed")

		// Default (franklinBackupToCharge=false): updates reserve SOC to 100 once and suppresses warnings on no-op polls
		changed, err := f.SetModes(baseWarnCtx, types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{})
		require.NoError(t, err, "SetModes should succeed")
		assert.True(t, changed)
		assert.Equal(t, []string{"updateSocV2"}, callOrder)
		assert.Equal(t, 100.0, scReserveSOC)
		assert.Equal(t, 1, countWarnings(`"grid charging is disabled in power control"`))

		callOrder = nil
		for poll := 0; poll < 3; poll++ {
			f.runtimeDataExpiry = time.Time{}
			changed, err = f.SetModes(baseWarnCtx, types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{})
			require.NoError(t, err)
			assert.False(t, changed, "steady-state Self-Consumption poll must be a no-op")
		}
		assert.Empty(t, callOrder)
		assert.Equal(t, 1, countWarnings(`"grid charging is disabled in power control"`), "no-op polls must not emit repeated power control warnings")

		// Changing ChargeToSOC triggers socChanged and emits one warning on the reserve transition
		f.runtimeDataExpiry = time.Time{}
		changed, err = f.SetModes(baseWarnCtx, types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{ChargeToSOC: 80})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, 80.0, scReserveSOC)
		assert.Equal(t, 2, countWarnings(`"grid charging is disabled in power control"`))

		// Multi-poll backup charging with franklinBackupToCharge=true and partial ChargeToSOC=65 across 12 polls:
		// Poll 1 enters Emergency Backup with 1 warning, Polls 2..5 charge without warnings or EmergencyMode,
		// Poll 6 exits Emergency Backup to Self-Consumption at 65% once currentSOC >= 65 without warnings,
		// and Polls 7..12 hold at 65% with zero warnings or mode updates.
		warnBuf.Reset()
		callOrder = nil
		scReserveSOC = 20.0
		currentID = 20.0
		ctx := ffFranklinBackupToCharge.With(baseWarnCtx, true)

		socs := []float64{20, 30, 42, 53, 61, 65, 65.4, 65.2, 65.0, 65.1, 65.0, 65.0}
		for i, soc := range socs {
			currentSOC = soc
			f.runtimeDataExpiry = time.Time{}

			status, statusErr := f.GetStatus(ctx)
			require.NoError(t, statusErr)
			assert.False(t, status.EmergencyMode, "poll %d: active backup charging or Self-Consumption must not report EmergencyMode", i+1)
			assert.False(t, status.GridChargingDisabled, "poll %d: GridChargingDisabled should remain false when franklinBackupToCharge can charge via backup mode", i+1)
			assert.False(t, status.BatteryChargingDisabled)

			f.runtimeDataExpiry = time.Time{}
			changed, err = f.SetModes(ctx, types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{ChargeToSOC: 65})
			require.NoError(t, err)

			switch i {
			case 0:
				assert.True(t, changed, "poll 1 should enter Emergency Backup")
				assert.Equal(t, 30.0, currentID)
				assert.True(t, f.backupChargeActive)
				assert.Equal(t, []string{"updateTouModeV2:3:20"}, callOrder)
			case 5:
				assert.True(t, changed, "poll 6 at SOC=65 should exit Emergency Backup to Self-Consumption at 65%")
				assert.Equal(t, 20.0, currentID)
				assert.Equal(t, 65.0, scReserveSOC)
				assert.False(t, f.backupChargeActive)
				assert.Equal(t, []string{"updateTouModeV2:3:20", "updateSocV2", "updateTouModeV2:2:65"}, callOrder)
			default:
				assert.False(t, changed, "poll %d should be a no-op", i+1)
			}
		}
		assert.Equal(t, 1, countWarnings("setting emergency backup mode to charge"), "12-poll backup charge cycle must emit only 1 warning on mode entry")
		assert.Equal(t, 0, countWarnings(`"msg":"grid charging is disabled in power control"`), "partial ChargeToSOC exit must not emit non-backup warning")

		t.Run("Retains BackupChargeActive On Mode Exit Failure And Clears On DryRun Or Gateway Change", func(t *testing.T) {
			currentSOC = 40.0
			currentID = 20.0
			scReserveSOC = 20.0
			callOrder = nil
			f.runtimeDataExpiry = time.Time{}

			// Enter backup charge
			changed, err := f.SetModes(ctx, types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{ChargeToSOC: 65})
			require.NoError(t, err)
			assert.True(t, changed)
			assert.True(t, f.backupChargeActive)

			// Fail postFranklinModeUpdate while exiting backup mode at SOC=66%
			currentSOC = 66.0
			failModeUpdate = true
			f.runtimeDataExpiry = time.Time{}
			_, err = f.SetModes(ctx, types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{ChargeToSOC: 65})
			require.Error(t, err)
			assert.True(t, f.backupChargeActive, "backupChargeActive must be retained when postFranklinModeUpdate fails while exiting")

			// Retry succeeds and clears backupChargeActive
			failModeUpdate = false
			f.runtimeDataExpiry = time.Time{}
			changed, err = f.SetModes(ctx, types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{ChargeToSOC: 65})
			require.NoError(t, err)
			assert.True(t, changed)
			assert.False(t, f.backupChargeActive)
			assert.Equal(t, 20.0, currentID)

			// Re-enter backup charge, then verify DryRun clears backupChargeActive
			currentSOC = 35.0
			f.runtimeDataExpiry = time.Time{}
			_, err = f.SetModes(ctx, types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{ChargeToSOC: 65})
			require.NoError(t, err)
			assert.True(t, f.backupChargeActive)

			require.NoError(t, f.ApplySettings(ctx, types.Settings{GridChargeBatteries: true, MinBatterySOC: 20, DryRun: true}))
			assert.False(t, f.backupChargeActive, "DryRun in ApplySettings must clear backupChargeActive")

			// DryRun SetModes must not set backupChargeActive
			currentID = 20.0
			f.runtimeDataExpiry = time.Time{}
			_, err = f.SetModes(ctx, types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{ChargeToSOC: 65})
			require.NoError(t, err)
			assert.False(t, f.backupChargeActive, "DryRun SetModes must not activate backupChargeActive")

			// Restore live settings, enter backup charge, then verify Authenticate gatewayID change clears backupChargeActive
			require.NoError(t, f.ApplySettings(ctx, types.Settings{GridChargeBatteries: true, MinBatterySOC: 20}))
			f.runtimeDataExpiry = time.Time{}
			_, err = f.SetModes(ctx, types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{ChargeToSOC: 65})
			require.NoError(t, err)
			assert.True(t, f.backupChargeActive)

			_, _, err = f.Authenticate(ctx, types.Credentials{
				Franklin: &types.FranklinCredentials{
					Username:  "u",
					Password:  "mock-pass",
					Token:     "mock-tok",
					GatewayID: "g-other",
				},
			})
			require.NoError(t, err)
			assert.False(t, f.backupChargeActive, "changing gatewayID during Authenticate must clear backupChargeActive")
		})
	})

	t.Run("SetModes Both Mode and PowerControl Updates", func(t *testing.T) {
		var callOrder []string
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"valid": true},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 20.0, "workMode": 2, "electricityType": 1, "editSocFlag": true},
					{"id": 30.0, "workMode": 3},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 20.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": []map[string]any{
						{"id": 1, "modelName": "aPower X", "peHwVersion": 0, "ratedCap": 13600, "chargePower": 5000, "dischargePower": 5000, "derateFlag": 0},
						{"id": 2, "modelName": "aPower 2", "peHwVersion": 20, "ratedCap": 15000, "chargePower": 8000, "dischargePower": 10000, "derateFlag": 1},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 2, "gridFeedMaxFlag": 3},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateSocV2" {
				callOrder = append(callOrder, "updateSocV2")
				require.NoError(t, r.ParseForm())
				assert.Equal(t, "100", r.Form.Get("soc"), "soc should be 100 for ChargeAny")
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": nil})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/setPowerControlV2" {
				callOrder = append(callOrder, "setPowerControlV2")
				var data map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&data))
				assert.EqualValues(t, 1, data["gridFeedMaxFlag"], "gridFeedMaxFlag should be 1 for SolarModeAny with GridExportSolar=true")
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{}})
				return
			}
			http.Error(w, "not found "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		err := f.ApplySettings(context.Background(), types.Settings{
			MinBatterySOC:   20,
			GridExportSolar: true,
		})
		require.NoError(t, err)

		changed, err := f.SetModes(context.Background(), types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{})
		require.NoError(t, err, "SetModes should succeed")
		assert.True(t, changed)

		require.Len(t, callOrder, 1, "updateSocV2 should be called")
		assert.Equal(t, "updateSocV2", callOrder[0])
	})

	t.Run("SetModes NoChange", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			http.Error(w, "should not be called: "+r.URL.Path+" "+r.Method, 500)
		}))
		defer ts.Close()
		f := &Franklin{
			client:    ts.Client(),
			baseURL:   ts.URL,
			tokenStr:  "valid-token",
			gatewayID: "anything",
		}
		changed, err := f.SetModes(context.Background(), types.BatteryModeNoChange, types.SolarModeNoChange, types.ModesOptions{})
		require.NoError(t, err, "SetModes should succeed (noop)")
		assert.False(t, changed)
	})

	t.Run("SetModes Partial NoChange", func(t *testing.T) {
		var callOrder []string
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"valid": true},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 20.0, "workMode": 2, "soc": 55.0},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 20.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": []map[string]any{
						{"id": 1, "modelName": "aPower X", "peHwVersion": 0, "ratedCap": 13600, "chargePower": 5000, "dischargePower": 5000, "derateFlag": 0},
						{"id": 2, "modelName": "aPower 2", "peHwVersion": 20, "ratedCap": 15000, "chargePower": 8000, "dischargePower": 10000, "derateFlag": 1},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 1, "gridFeedMaxFlag": 2},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/setPowerControlV2" {
				callOrder = append(callOrder, "setPowerControlV2")
				var data map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&data))
				// Should set gridFeedMaxFlag to 3 (no export) since SolarModeAny with GridExportSolar=false (default)
				assert.EqualValues(t, 3, data["gridFeedMaxFlag"], "gridFeedMaxFlag should be 3 for no export")
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{}})
				return
			}
			http.Error(w, "not found "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		changed, err := f.SetModes(context.Background(), types.BatteryModeNoChange, types.SolarModeAny, types.ModesOptions{})
		require.NoError(t, err, "SetModes should succeed")
		assert.False(t, changed)

		// Verify no calls were made (BatteryModeNoChange and power control updates disabled)
		require.Empty(t, callOrder, "no power control update calls should be made")
	})

	t.Run("SetModes UpdateSOC Only", func(t *testing.T) {
		var callOrder []string
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"valid": true},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 20.0, "workMode": 2, "electricityType": 1, "soc": 55.0, "editSocFlag": true},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 20.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": []map[string]any{
						{"id": 1, "modelName": "aPower X", "peHwVersion": 0, "ratedCap": 13600, "chargePower": 5000, "dischargePower": 5000, "derateFlag": 0},
						{"id": 2, "modelName": "aPower 2", "peHwVersion": 20, "ratedCap": 15000, "chargePower": 8000, "dischargePower": 10000, "derateFlag": 1},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 1, "gridFeedMaxFlag": 3},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateSocV2" {
				callOrder = append(callOrder, "updateSocV2")
				require.NoError(t, r.ParseForm())
				assert.Equal(t, "20", r.Form.Get("soc"), "soc should be updated to MinBatterySOC")
				assert.Equal(t, "2", r.Form.Get("workMode"))
				assert.Equal(t, "1", r.Form.Get("electricityType"))

				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": nil})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateTouModeV2" {
				t.Error("Should not call updateTouModeV2")
				return
			}
			http.Error(w, "not found "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		err := f.ApplySettings(context.Background(), types.Settings{MinBatterySOC: 20})
		require.NoError(t, err)

		changed, err := f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeNoChange, types.ModesOptions{})
		require.NoError(t, err, "SetModes should succeed")
		assert.True(t, changed)

		// Verify only updateSocV2 was called (not updateTouModeV2)
		require.Len(t, callOrder, 1, "only updateSocV2 should be called")
		assert.Equal(t, "updateSocV2", callOrder[0])
	})

	t.Run("SetModes Saved Successfully Warning", func(t *testing.T) {
		var callOrder []string
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"valid": true},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 20.0, "workMode": 2, "electricityType": 1, "soc": 55.0, "editSocFlag": true},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 20.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  []map[string]any{},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 1, "gridFeedMaxFlag": 3},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateSocV2" {
				callOrder = append(callOrder, "updateSocV2")
				json.NewEncoder(w).Encode(map[string]any{
					"code":    201,
					"success": false,
					"message": "Saved successfully. The data will be synchronized later",
				})
				return
			}
			http.Error(w, "not found "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		err := f.ApplySettings(context.Background(), types.Settings{MinBatterySOC: 20})
		require.NoError(t, err)

		changed, err := f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeNoChange, types.ModesOptions{})
		require.NoError(t, err, "SetModes should succeed despite the warning response")
		assert.True(t, changed)

		require.Len(t, callOrder, 1, "updateSocV2 should be called")
	})

	t.Run("SetModes Avoid Small SOC Update", func(t *testing.T) {
		var callOrder []string
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": true,
						"runtimeData": map[string]any{
							"soc": 55.9,
						},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 20.0, "workMode": 2, "electricityType": 1, "soc": 56.0, "editSocFlag": true},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 20.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": []map[string]any{
						{"id": 1, "modelName": "aPower X", "peHwVersion": 0, "ratedCap": 13600, "chargePower": 5000, "dischargePower": 5000, "derateFlag": 0},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 1, "gridFeedMaxFlag": 3},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/setPowerControlV2" {
				callOrder = append(callOrder, "setPowerControlV2")
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateSocV2" {
				t.Error("Should not call updateSocV2")
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateTouModeV2" {
				t.Error("Should not call updateTouModeV2")
				return
			}
			http.Error(w, "not found "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		err := f.ApplySettings(context.Background(), types.Settings{MinBatterySOC: 20})
		require.NoError(t, err)

		changed, err := f.SetModes(context.Background(), types.BatteryModeStandby, types.SolarModeNoChange, types.ModesOptions{})
		require.NoError(t, err, "SetModes should succeed")
		assert.False(t, changed)

		require.Empty(t, callOrder, "no updates should be called")
	})

	t.Run("SetModes Storm Hedge Grid Charge", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid":       true,
						"runtimeData": map[string]any{"mode": 6}, // Storm Hedge (TOUID == 6)
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 11.0, "workMode": 2, "electricityType": 1},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 11.0},
				})
				return
			}
			http.Error(w, "should not be called: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		err := f.ApplySettings(context.Background(), types.Settings{
			MinBatterySOC:       20,
			GridChargeBatteries: true,
		})
		require.NoError(t, err)

		changed, err := f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeNoChange, types.ModesOptions{})
		require.NoError(t, err)
		assert.False(t, changed)
	})

	t.Run("SetModes Backup Transition To SelfConsumption", func(t *testing.T) {
		var callOrder []string
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"valid": true},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 20.0, "workMode": 2, "electricityType": 1},
					{"id": 30.0, "workMode": 3, "electricityType": 1},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 30.0}, // currently in backup mode 3
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": []map[string]any{
						{"id": 1, "modelName": "aPower X", "peHwVersion": 0, "ratedCap": 13600, "chargePower": 5000, "dischargePower": 5000, "derateFlag": 0},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"gridFeedMax":     -1.0,
						"gridFeedMaxFlag": 3,
						"gridMax":         -1.0,
						"gridMaxFlag":     1,
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateSocV2" {
				callOrder = append(callOrder, "updateSocV2")
				require.NoError(t, r.ParseForm())
				assert.Equal(t, "2", r.Form.Get("workMode"), "should update soc for workMode 2 (self consumption)")
				assert.Equal(t, "20", r.Form.Get("soc"), "should set reserve soc to MinBatterySOC 20")
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateTouModeV2" {
				callOrder = append(callOrder, "updateTouModeV2")
				require.NoError(t, r.ParseForm())
				assert.Equal(t, "2", r.Form.Get("workMode"), "should transition workMode to 2 (self consumption)")
				assert.Equal(t, "20", r.Form.Get("soc"), "should set reserve soc to MinBatterySOC 20")
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
				return
			}
			http.Error(w, "not found "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		err := f.ApplySettings(context.Background(), types.Settings{
			MinBatterySOC:       20,
			GridChargeBatteries: false,
		})
		require.NoError(t, err)

		// Default (franklinBackupToCharge=false): backup mode is treated as emergency mode and skipped
		changed, err := f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeNoChange, types.ModesOptions{})
		require.NoError(t, err)
		assert.False(t, changed)
		assert.Empty(t, callOrder)

		// Manual Emergency Backup (no backupChargeActive and no ChargeAny lastAction) is preserved even when franklinBackupToCharge=true
		ctx := ffFranklinBackupToCharge.With(context.Background(), true)
		changed, err = f.SetModes(ctx, types.BatteryModeLoad, types.SolarModeNoChange, types.ModesOptions{})
		require.NoError(t, err)
		assert.False(t, changed, "manual Emergency Backup must not be overwritten by SetModes")
		assert.Empty(t, callOrder)

		// Faulted, failed, or dry-run ChargeAny lastAction must NOT hydrate backupChargeActive
		faultCtx := WithLastAction(ctx, &types.Action{BatteryMode: types.BatteryModeChargeAny, Fault: true})
		changed, err = f.SetModes(faultCtx, types.BatteryModeLoad, types.SolarModeNoChange, types.ModesOptions{})
		require.NoError(t, err)
		assert.False(t, changed)
		assert.Empty(t, callOrder)

		dryRunActCtx := WithLastAction(ctx, &types.Action{BatteryMode: types.BatteryModeChargeAny, DryRun: true})
		changed, err = f.SetModes(dryRunActCtx, types.BatteryModeLoad, types.SolarModeNoChange, types.ModesOptions{})
		require.NoError(t, err)
		assert.False(t, changed)
		assert.Empty(t, callOrder)

		// Cold-start hydration via WithLastAction with non-fault BatteryModeChargeAny while gridMaxFlag=1 transitions out of backup mode
		hydratedCtx := WithLastAction(ctx, &types.Action{BatteryMode: types.BatteryModeChargeAny, ChargeToSOC: 65})
		changed, err = f.SetModes(hydratedCtx, types.BatteryModeLoad, types.SolarModeNoChange, types.ModesOptions{})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, []string{"updateSocV2", "updateTouModeV2"}, callOrder)
		assert.False(t, f.backupChargeActive, "backupChargeActive should be cleared once transitioned to Self-Consumption")
	})

	t.Run("SetModes SolarExport State 1 Dispatch 1", func(t *testing.T) {
		var saveDispatchCalled bool
		var callOrder []string
		var savedPayload map[string]any
		now := time.Now()

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": true,
						"runtimeData": map[string]any{
							"soc":       70.0,
							"timestamp": now.Unix(),
						},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 11111.0, "workMode": 1, "soc": 50.0}, // TOU
					{"id": 22222.0, "workMode": 2, "soc": 20.0}, // Self-consumption
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 22222.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": []map[string]any{}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 2, "gridFeedMaxFlag": 1},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/saveTouDispatch" {
				saveDispatchCalled = true
				require.NoError(t, json.NewDecoder(r.Body).Decode(&savedPayload))
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateSocV2" {
				callOrder = append(callOrder, "updateSocV2")
				require.NoError(t, r.ParseForm())
				assert.Equal(t, "1", r.Form.Get("workMode"))
				assert.Equal(t, "20", r.Form.Get("soc"))
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateTouModeV2" {
				callOrder = append(callOrder, "updateTouModeV2")
				require.NoError(t, r.ParseForm())
				assert.Equal(t, "1", r.Form.Get("workMode"))
				assert.Equal(t, "11111", r.Form.Get("currendId"))
				assert.Equal(t, "20", r.Form.Get("soc"))
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		err := f.ApplySettings(context.Background(), types.Settings{
			ManageTOUSchedules: true,
			MinBatterySOC:      20,
		})
		require.NoError(t, err)

		sched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 14, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, ImportDollars: 0.15, ExportDollars: 0.08},
				{StartHour: 14, StartMinute: 0, EndHour: 18, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeExport, Peak: true, ImportDollars: 0.29982, ExportDollars: 0.25962},
				{StartHour: 18, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, ImportDollars: 0.15, ExportDollars: 0.08},
			},
		}
		changed, err := f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeExport, types.ModesOptions{
			Schedule: sched,
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.True(t, saveDispatchCalled, "saveTouDispatch should be called")
		assert.Equal(t, []string{"updateSocV2", "updateTouModeV2"}, callOrder)

		// Verify 24h schedule strategy structure and fallback
		strategyList, ok := savedPayload["strategyList"].([]any)
		require.True(t, ok)
		strategy := strategyList[0].(map[string]any)
		dayTypeList := strategy["dayTypeVoList"].([]any)
		dayType := dayTypeList[0].(map[string]any)

		assert.InDelta(t, 0.29982, dayType["eleticRatePeak"], 0.0001, "eleticRatePeak should match peak buy price")
		assert.InDelta(t, 0.25962, dayType["eleticSellPeak"], 0.0001, "eleticSellPeak should match peak export price")
		assert.InDelta(t, 0.15, dayType["eleticRateValley"], 0.0001, "eleticRateValley should match off-peak buy price")
		assert.InDelta(t, 0.08, dayType["eleticSellValley"], 0.0001, "eleticSellValley should match off-peak export price")

		detailVoList := dayType["detailVoList"].([]any)
		require.Len(t, detailVoList, 3)

		// Check windows
		for _, v := range detailVoList {
			w := v.(map[string]any)
			assert.Nil(t, w["buyRate"])
			assert.Nil(t, w["sellRate"])
			if w["startHourTime"] == "14:00" {
				assert.EqualValues(t, franklinDispatchAPowerToHome, w["dispatchId"], "active window should have dispatchId: 1")
				assert.Equal(t, "18:00", w["endHourTime"])
			} else {
				assert.EqualValues(t, franklinDispatchSelfConsumption, w["dispatchId"], "off-peak fallback window should have dispatchId: 6")
			}
		}
	})

	t.Run("SetModes SolarExport State 2 Dispatch 2", func(t *testing.T) {
		var saveDispatchCalled bool
		var callOrder []string
		var savedPayload map[string]any
		now := time.Now()

		currentTouID := 22222.0
		currentTouSOC := 20.0

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": true,
						"runtimeData": map[string]any{
							"soc":       65.4,
							"timestamp": now.Unix(),
						},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 11111.0, "workMode": 1, "soc": currentTouSOC}, // TOU
					{"id": 22222.0, "workMode": 2, "soc": 20.0},          // Self-consumption
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": currentTouID},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": []map[string]any{}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 2, "gridFeedMaxFlag": 1},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getTouDispatchDetail" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"template": map[string]any{
							"id": 1,
						},
						"strategyList": savedPayload["strategyList"],
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/saveTouDispatch" {
				saveDispatchCalled = true
				require.NoError(t, json.NewDecoder(r.Body).Decode(&savedPayload))
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateSocV2" {
				callOrder = append(callOrder, "updateSocV2")
				require.NoError(t, r.ParseForm())
				assert.Equal(t, "1", r.Form.Get("workMode"))
				assert.Equal(t, "65", r.Form.Get("soc"), "reserve SOC should be locked to floor of current SOC")
				currentTouSOC = 65.0
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateTouModeV2" {
				callOrder = append(callOrder, "updateTouModeV2")
				require.NoError(t, r.ParseForm())
				assert.Equal(t, "1", r.Form.Get("workMode"))
				assert.Equal(t, "11111", r.Form.Get("currendId"))
				assert.Equal(t, "65", r.Form.Get("soc"), "reserve SOC should be locked to floor of current SOC")
				currentTouID = 11111.0
				currentTouSOC = 65.0
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		err := f.ApplySettings(context.Background(), types.Settings{
			ManageTOUSchedules: true,
			MinBatterySOC:      20,
		})
		require.NoError(t, err)

		sched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 14, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				{StartHour: 14, StartMinute: 0, EndHour: 18, EndMinute: 0, BatteryMode: types.BatteryModeStandby, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 18, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
			},
		}
		changed, err := f.SetModes(context.Background(), types.BatteryModeStandby, types.SolarModeExport, types.ModesOptions{
			Schedule: sched,
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.True(t, saveDispatchCalled, "saveTouDispatch should be called")
		assert.Equal(t, []string{"updateSocV2", "updateTouModeV2"}, callOrder)

		// Verify active window has dispatchId: 2 (aPower on standby)
		strategyList, ok := savedPayload["strategyList"].([]any)
		require.True(t, ok)
		strategy := strategyList[0].(map[string]any)
		dayTypeList := strategy["dayTypeVoList"].([]any)
		dayType := dayTypeList[0].(map[string]any)
		detailVoList := dayType["detailVoList"].([]any)
		require.Len(t, detailVoList, 3)

		for _, v := range detailVoList {
			w := v.(map[string]any)
			if w["startHourTime"] == "14:00" {
				assert.EqualValues(t, franklinDispatchAPowerOnStandby, w["dispatchId"], "active window should have dispatchId: 2")
				assert.Equal(t, "18:00", w["endHourTime"])
			} else {
				assert.EqualValues(t, franklinDispatchSelfConsumption, w["dispatchId"], "off-peak fallback window should have dispatchId: 6")
			}
		}

		// Second call: already in TOU mode, schedule matches -> saveTouDispatch skipped
		saveDispatchCalled = false
		callOrder = nil
		changed2, err2 := f.SetModes(context.Background(), types.BatteryModeStandby, types.SolarModeExport, types.ModesOptions{
			Schedule: sched,
		})
		require.NoError(t, err2)
		assert.False(t, changed2)
		assert.False(t, saveDispatchCalled, "saveTouDispatch should be skipped when schedule already matches and already in TOU mode")
		assert.Empty(t, callOrder)
	})

	t.Run("SetModes Cross Midnight Dispatch", func(t *testing.T) {
		var saveDispatchCalled bool
		var savedPayload map[string]any
		loc := time.UTC
		fixedStart := time.Date(2026, 7, 15, 22, 0, 0, 0, loc)

		currentTouID := 22222.0
		currentTouSOC := 20.0

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": true,
						"runtimeData": map[string]any{
							"soc":       65.4,
							"timestamp": fixedStart.Unix(),
						},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 11111.0, "workMode": 1, "soc": currentTouSOC},
					{"id": 22222.0, "workMode": 2, "soc": 20.0},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": currentTouID},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": []map[string]any{}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 2, "gridFeedMaxFlag": 1},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getTouDispatchDetail" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"template": map[string]any{
							"id": 1,
						},
						"strategyList": savedPayload["strategyList"],
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/saveTouDispatch" {
				saveDispatchCalled = true
				require.NoError(t, json.NewDecoder(r.Body).Decode(&savedPayload))
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateSocV2" {
				currentTouSOC = 65.0
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateTouModeV2" {
				currentTouID = 11111.0
				currentTouSOC = 65.0
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
			runtimeDataCache: franklinDeviceCompositeInfoResult{
				Valid: true,
				RuntimeData: franklinRuntimeData{
					SOC:       65.4,
					Timestamp: fixedStart.Unix(),
				},
			},
			runtimeDataExpiry: time.Now().Add(1 * time.Hour),
		}

		err := f.ApplySettings(context.Background(), types.Settings{
			ManageTOUSchedules: true,
			MinBatterySOC:      20,
		})
		require.NoError(t, err)

		sched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 2, EndMinute: 0, BatteryMode: types.BatteryModeStandby, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 2, StartMinute: 0, EndHour: 22, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
				{StartHour: 22, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeStandby, SolarMode: types.SolarModeExport, Peak: true},
			},
		}

		changed, err := f.SetModes(context.Background(), types.BatteryModeStandby, types.SolarModeExport, types.ModesOptions{
			Schedule: sched,
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.True(t, saveDispatchCalled)

		// Verify 3 segments in savedPayload
		strategyList := savedPayload["strategyList"].([]any)
		strategy := strategyList[0].(map[string]any)
		dayTypeList := strategy["dayTypeVoList"].([]any)
		dayType := dayTypeList[0].(map[string]any)
		detailVoList := dayType["detailVoList"].([]any)
		require.Len(t, detailVoList, 3, "cross-midnight window should produce 3 segments")

		seg1 := detailVoList[0].(map[string]any)
		assert.Equal(t, "00:00", seg1["startHourTime"])
		assert.Equal(t, "02:00", seg1["endHourTime"])
		assert.EqualValues(t, 2, seg1["waveType"])
		assert.EqualValues(t, franklinDispatchAPowerOnStandby, seg1["dispatchId"])

		seg2 := detailVoList[1].(map[string]any)
		assert.Equal(t, "02:00", seg2["startHourTime"])
		assert.Equal(t, "22:00", seg2["endHourTime"])
		assert.EqualValues(t, 0, seg2["waveType"])
		assert.EqualValues(t, franklinDispatchSelfConsumption, seg2["dispatchId"])

		seg3 := detailVoList[2].(map[string]any)
		assert.Equal(t, "22:00", seg3["startHourTime"])
		assert.Equal(t, "24:00", seg3["endHourTime"])
		assert.EqualValues(t, 2, seg3["waveType"])
		assert.EqualValues(t, franklinDispatchAPowerOnStandby, seg3["dispatchId"])

		// Convert detailVoList into []franklinTOUStrategy for parseFranklinTOUSchedule testing
		var parsedStrategies []franklinTOUStrategy
		marshaled, err := json.Marshal(strategyList)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(marshaled, &parsedStrategies))

		existingSched := parseFranklinTOUSchedule(parsedStrategies)
		require.NotNil(t, existingSched)
		assert.False(t, existingSched.IsSignificantlyDifferent(sched, time.Time{}))

		// Different schedule (e.g. 03:00 instead of 02:00) should report significantly different
		diffSched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 3, EndMinute: 0, BatteryMode: types.BatteryModeStandby, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 3, StartMinute: 0, EndHour: 22, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
				{StartHour: 22, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeStandby, SolarMode: types.SolarModeExport, Peak: true},
			},
		}
		assert.True(t, existingSched.IsSignificantlyDifferent(diffSched, time.Time{}))

		// Calling SetModes again with matching schedule skips saveTouDispatch
		saveDispatchCalled = false
		changed2, err2 := f.SetModes(context.Background(), types.BatteryModeStandby, types.SolarModeExport, types.ModesOptions{
			Schedule: sched,
		})
		require.NoError(t, err2)
		assert.False(t, changed2)
		assert.False(t, saveDispatchCalled, "saveTouDispatch should be skipped when schedule matches across midnight")
	})

	t.Run("SetModes 4 Tier Dynamic TOU Schedule", func(t *testing.T) {
		var saveDispatchCalled bool
		var savedPayload map[string]any
		now := time.Now()

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": true,
						"runtimeData": map[string]any{
							"soc":       70.0,
							"timestamp": now.Unix(),
						},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 11111.0, "workMode": 1, "soc": 50.0},
					{"id": 22222.0, "workMode": 2, "soc": 20.0},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 22222.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": []map[string]any{}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 2, "gridFeedMaxFlag": 1},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/saveTouDispatch" {
				saveDispatchCalled = true
				require.NoError(t, json.NewDecoder(r.Body).Decode(&savedPayload))
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateSocV2" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateTouModeV2" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		err := f.ApplySettings(context.Background(), types.Settings{
			ManageTOUSchedules: true,
			MinBatterySOC:      20,
		})
		require.NoError(t, err)

		// 4-tier schedule:
		// - 00:00 - 06:00: Super Off-peak (0.03 buy, 0.01 sell)
		// - 06:00 - 14:00: Off-peak (0.12 buy, 0.06 sell)
		// - 14:00 - 18:00: Shoulder (0.22 buy, 0.14 sell)
		// - 18:00 - 21:00: On-peak (0.45 buy, 0.35 sell)
		// - 21:00 - 24:00: Off-peak (0.12 buy, 0.06 sell)
		sched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 6, EndMinute: 0, ImportDollars: 0.03, ExportDollars: 0.01},
				{StartHour: 6, StartMinute: 0, EndHour: 14, EndMinute: 0, ImportDollars: 0.12, ExportDollars: 0.06},
				{StartHour: 14, StartMinute: 0, EndHour: 18, EndMinute: 0, ImportDollars: 0.22, ExportDollars: 0.14},
				{StartHour: 18, StartMinute: 0, EndHour: 21, EndMinute: 0, Peak: true, ImportDollars: 0.45, ExportDollars: 0.35},
				{StartHour: 21, StartMinute: 0, EndHour: 24, EndMinute: 0, ImportDollars: 0.12, ExportDollars: 0.06},
			},
		}

		changed, err := f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeExport, types.ModesOptions{
			Schedule: sched,
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.True(t, saveDispatchCalled)

		strategyList := savedPayload["strategyList"].([]any)
		strategy := strategyList[0].(map[string]any)
		dayTypeList := strategy["dayTypeVoList"].([]any)
		dayType := dayTypeList[0].(map[string]any)

		// Verify all 4 tiers populated on dayType
		assert.InDelta(t, 0.03, dayType["eleticRateSuperOffPeak"], 0.0001)
		assert.InDelta(t, 0.01, dayType["eleticSellSuperOffPeak"], 0.0001)
		assert.InDelta(t, 0.12, dayType["eleticRateValley"], 0.0001)
		assert.InDelta(t, 0.06, dayType["eleticSellValley"], 0.0001)
		assert.InDelta(t, 0.22, dayType["eleticRateShoulder"], 0.0001)
		assert.InDelta(t, 0.14, dayType["eleticSellShoulder"], 0.0001)
		assert.InDelta(t, 0.45, dayType["eleticRatePeak"], 0.0001)
		assert.InDelta(t, 0.35, dayType["eleticSellPeak"], 0.0001)

		// Verify detailVoList waveTypes and friendly names
		detailVoList := dayType["detailVoList"].([]any)
		require.Len(t, detailVoList, 5)

		d0 := detailVoList[0].(map[string]any)
		assert.EqualValues(t, 4, d0["waveType"], "00:00-06:00 should be Super Off-peak (waveType: 4)")
		assert.Equal(t, "Super Off-peak", d0["name"])

		d1 := detailVoList[1].(map[string]any)
		assert.EqualValues(t, 0, d1["waveType"], "06:00-14:00 should be Off-peak (waveType: 0)")
		assert.Equal(t, "Off-peak", d1["name"])

		d2 := detailVoList[2].(map[string]any)
		assert.EqualValues(t, 1, d2["waveType"], "14:00-18:00 should be Shoulder (waveType: 1)")
		assert.Equal(t, "Shoulder", d2["name"])

		d3 := detailVoList[3].(map[string]any)
		assert.EqualValues(t, 2, d3["waveType"], "18:00-21:00 should be On-peak (waveType: 2)")
		assert.Equal(t, "On-peak", d3["name"])

		d4 := detailVoList[4].(map[string]any)
		assert.EqualValues(t, 0, d4["waveType"], "21:00-24:00 should be Off-peak (waveType: 0)")
		assert.Equal(t, "Off-peak", d4["name"])
	})

	t.Run("SetModes Respects Season and DayType When Matching TOU Schedule", func(t *testing.T) {
		loc, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)
		nowWednesday := time.Date(2026, 7, 15, 18, 30, 0, 0, loc)

		// 1. Direct unit tests for isFranklinScheduleMatch with multiple day types
		// Multi-dayType schedules do not match RateRudder's single standard schedule structure and return false (prompting overwrite)
		multiDayTypeStrategies := []franklinTOUStrategy{
			{
				SeasonName: "All Year",
				Month:      "1,2,3,4,5,6,7,8,9,10,11,12",
				DayTypeVoList: []franklinDayTypeVo{
					{
						DayName: "workDay",
						DayType: 1,
						DetailVoList: []franklinDetailVoItem{
							{
								StartHourTime: "00:00",
								EndHourTime:   "24:00",
								WaveType:      0,
								DispatchID:    int(franklinDispatchSelfConsumption),
							},
						},
					},
					{
						DayName: "weekend",
						DayType: 2,
						DetailVoList: []franklinDetailVoItem{
							{
								StartHourTime: "18:00",
								EndHourTime:   "20:00",
								WaveType:      2,
								DispatchID:    int(franklinDispatchAPowerToHome),
							},
						},
					},
				},
			},
		}

		// Wednesday (Weekday) target schedule: 18:00 to 20:00 export
		targetSched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 18, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				{StartHour: 18, StartMinute: 0, EndHour: 20, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 20, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
			},
		}

		// Multi-dayType schedule: parseFranklinTOUSchedule returns nil (prompting overwrite)
		assert.Nil(t, parseFranklinTOUSchedule(multiDayTypeStrategies),
			"should return nil when schedule has multiple day types")

		// 2. Direct unit tests for parseFranklinTOUSchedule with multiple seasons
		// Multi-season schedules do not match RateRudder's single standard schedule structure and return nil (prompting overwrite)
		multiSeasonStrategies := []franklinTOUStrategy{
			{
				SeasonName: "Winter",
				Month:      "1,2,3,10,11,12",
				DayTypeVoList: []franklinDayTypeVo{
					{
						DayName: "everyDay",
						DayType: 3,
						DetailVoList: []franklinDetailVoItem{
							{
								StartHourTime: "18:00",
								EndHourTime:   "20:00",
								WaveType:      2,
								DispatchID:    int(franklinDispatchAPowerToHome),
							},
						},
					},
				},
			},
			{
				SeasonName: "Summer",
				Month:      "4,5,6,7,8,9",
				DayTypeVoList: []franklinDayTypeVo{
					{
						DayName: "everyDay",
						DayType: 3,
						DetailVoList: []franklinDetailVoItem{
							{
								StartHourTime: "00:00",
								EndHourTime:   "24:00",
								WaveType:      0,
								DispatchID:    int(franklinDispatchSelfConsumption),
							},
						},
					},
				},
			},
		}

		assert.Nil(t, parseFranklinTOUSchedule(multiSeasonStrategies),
			"should return nil for multi-season schedule")

		// Standard RateRudder schedule (1 strategy "All Year", 1 dayType "everyDay")
		standardRateRudderStrategies := []franklinTOUStrategy{
			{
				SeasonName: "All Year",
				Month:      "1,2,3,4,5,6,7,8,9,10,11,12",
				DayTypeVoList: []franklinDayTypeVo{
					{
						DayName: "everyDay",
						DayType: 3,
						DetailVoList: []franklinDetailVoItem{
							{
								StartHourTime: "00:00",
								EndHourTime:   "18:00",
								WaveType:      0,
								DispatchID:    int(franklinDispatchSelfConsumption),
							},
							{
								StartHourTime: "18:00",
								EndHourTime:   "20:00",
								WaveType:      2,
								DispatchID:    int(franklinDispatchAPowerToHome),
							},
							{
								StartHourTime: "20:00",
								EndHourTime:   "24:00",
								WaveType:      0,
								DispatchID:    int(franklinDispatchSelfConsumption),
							},
						},
					},
				},
			},
		}

		parsedStd := parseFranklinTOUSchedule(standardRateRudderStrategies)
		require.NotNil(t, parsedStd)

		// Matches standard schedule
		assert.False(t, parsedStd.IsSignificantlyDifferent(targetSched, time.Time{}),
			"should match standard RateRudder schedule when target matches")

		// Does NOT match when dispatch differs
		diffDispatchSched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 18, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				{StartHour: 18, StartMinute: 0, EndHour: 20, EndMinute: 0, BatteryMode: types.BatteryModeExport, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 20, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
			},
		}
		assert.True(t, parsedStd.IsSignificantlyDifferent(diffDispatchSched, time.Time{}),
			"should not match when dispatch differs")

		// Does NOT match when end time differs
		diffTimeSched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 18, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				{StartHour: 18, StartMinute: 0, EndHour: 21, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 21, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
			},
		}
		assert.True(t, parsedStd.IsSignificantlyDifferent(diffTimeSched, time.Time{}),
			"should not match when target end differs")

		// Peak rate matching checks
		rateSched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 18, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				{StartHour: 18, StartMinute: 0, EndHour: 20, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeExport, Peak: true, ImportDollars: 0.29982, ExportDollars: 0.25962},
				{StartHour: 20, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
			},
		}

		// Existing schedule has 0 rates, so it should NOT match target rates
		assert.True(t, parsedStd.IsSignificantlyDifferent(rateSched, time.Time{}),
			"should not match when existing schedule has 0 rates and target has positive peak rate")

		// When rates match on the existing schedule
		strategiesWithRates := standardRateRudderStrategies
		strategiesWithRates[0].DayTypeVoList[0].EleticRatePeak = 0.29982
		strategiesWithRates[0].DayTypeVoList[0].EleticSellPeak = 0.25962
		parsedWithRates := parseFranklinTOUSchedule(strategiesWithRates)
		require.NotNil(t, parsedWithRates)
		assert.False(t, parsedWithRates.IsSignificantlyDifferent(rateSched, time.Time{}),
			"should match when rates also match")

		// If existing peak rate is different, it should NOT match
		strategiesWithRates[0].DayTypeVoList[0].EleticRatePeak = 0.15
		parsedDiffRates := parseFranklinTOUSchedule(strategiesWithRates)
		assert.True(t, parsedDiffRates.IsSignificantlyDifferent(rateSched, time.Time{}),
			"should not match when peak rate differs")

		// 3. SetModes integration test: gateway returns multiDayTypeStrategies
		// Today is Wednesday (Weekday), so SetModes MUST save new schedule because weekday does not have the dispatch
		var saveDispatchCalled bool

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/device/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"zoneInfo": "America/Chicago"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/device/getRuntimeDataV2" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"soc":        80.0,
						"timestamp":  nowWednesday.Unix(),
						"mode":       22222,
						"run_status": 0,
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": true,
						"runtimeData": map[string]any{
							"soc":       80.0,
							"timestamp": time.Now().Unix(),
						},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"currendId": 22222,
						"list": []map[string]any{
							{"id": 11111, "name": "Direct Solar Export", "soc": 20.0, "workMode": 1, "editSocFlag": true},
							{"id": 22222, "name": "Self-Consumption", "soc": 20.0, "workMode": 2, "editSocFlag": true},
						},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"gridMaxFlag": 2, "gridFeedMaxFlag": 2}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getTouDispatchDetail" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"template": map[string]any{
							"countryId":  2,
							"provinceId": 39,
						},
						"strategyList": multiDayTypeStrategies,
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/saveTouDispatch" {
				saveDispatchCalled = true
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"id": 22222}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateTouModeV2" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{}})
				return
			}
			http.Error(w, "not found "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		require.NoError(t, f.ApplySettings(context.Background(), types.Settings{
			ManageTOUSchedules: true,
			GridExportSolar:    true,
			MinBatterySOC:      20,
		}))

		changed, err := f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeExport, types.ModesOptions{
			Schedule: targetSched,
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.True(t, saveDispatchCalled, "saveTouDispatch MUST be called when today's day type differs, even if another day type has the dispatch")
	})

	t.Run("SetModes Manual Schedule Only Updated When Export Required", func(t *testing.T) {
		var saveDispatchCalled bool
		var updateTouModeCalled bool

		targetSched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 18, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				{StartHour: 18, StartMinute: 0, EndHour: 20, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 20, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
			},
		}

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": true,
						"runtimeData": map[string]any{
							"soc":       80.0,
							"timestamp": time.Now().Unix(),
							"mode":      138224, // Self-consumption
						},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 44279.0, "workMode": 1, "name": "Time of Use", "soc": 20.0, "editSocFlag": true},
					{"id": 138224.0, "workMode": 2, "name": "Self-Consumption", "soc": 20.0, "editSocFlag": true},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 138224.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": []map[string]any{}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 2, "gridFeedMaxFlag": 2},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getTouDispatchDetail" {
				// Gateway returns manual utility tariff (not RateRudder)
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"template": map[string]any{
							"countryId":          2,
							"provinceId":         39,
							"electricCompany":    "Pacific Gas & Electric",
							"eleCompanyFullName": "PG&E E-TOU-C",
							"tariffName":         "E-TOU-C",
						},
						"strategyList": []map[string]any{},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/saveTouDispatch" {
				saveDispatchCalled = true
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"id": 44279}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateTouModeV2" {
				updateTouModeCalled = true
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{}})
				return
			}
			http.Error(w, "not found "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		require.NoError(t, f.ApplySettings(context.Background(), types.Settings{
			ManageTOUSchedules: true,
			GridExportSolar:    true,
			MinBatterySOC:      20,
		}))

		// 1. When in BatteryModeLoad and SolarModeAny (no export required), manual schedule must NOT be updated
		changed, err := f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeAny, types.ModesOptions{
			Schedule: targetSched,
		})
		require.NoError(t, err)
		assert.False(t, changed)
		assert.False(t, saveDispatchCalled, "saveTouDispatch must NOT be called when export is not required and schedule is manual")
		assert.False(t, updateTouModeCalled)

		// 2. When in BatteryModeLoad and SolarModeExport (export required), schedule MUST be updated
		changed2, err2 := f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeExport, types.ModesOptions{
			Schedule: targetSched,
		})
		require.NoError(t, err2)
		assert.True(t, changed2)
		assert.True(t, saveDispatchCalled, "saveTouDispatch MUST be called when export is required")
		assert.True(t, updateTouModeCalled)
	})

	t.Run("SetModes BatteryExport Dispatch 7", func(t *testing.T) {
		var saveDispatchCalled bool
		var updateTouModeCalled bool
		var savedPayload map[string]any
		now := time.Now()

		currentTouID := 22222.0
		currentTouSOC := 20.0

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": true,
						"runtimeData": map[string]any{
							"soc":       75.0,
							"timestamp": now.Unix(),
						},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 11111, "workMode": 1, "name": "Dynamic TOU", "eleType": 1, "soc": currentTouSOC},
					{"id": 22222, "workMode": 2, "name": "Self Consumption", "eleType": 1, "soc": 20.0},
					{"id": 33333, "workMode": 3, "name": "Emergency Backup", "eleType": 1, "soc": 100.0},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": currentTouID},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": []map[string]any{}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 2, "gridFeedMaxFlag": 1},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/saveTouDispatch" {
				saveDispatchCalled = true
				require.NoError(t, json.NewDecoder(r.Body).Decode(&savedPayload))
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateTouModeV2" {
				updateTouModeCalled = true
				require.NoError(t, r.ParseForm())
				assert.Equal(t, "1", r.Form.Get("workMode"))
				assert.Equal(t, "11111", r.Form.Get("currendId"))
				assert.Equal(t, "20", r.Form.Get("soc"), "reserve SOC should be set to minSOC for battery export")
				currentTouID = 11111.0
				currentTouSOC = 20.0
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		err := f.ApplySettings(context.Background(), types.Settings{
			ManageTOUSchedules: true,
			MinBatterySOC:      20,
		})
		require.NoError(t, err)

		sched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 14, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				{StartHour: 14, StartMinute: 0, EndHour: 16, EndMinute: 0, BatteryMode: types.BatteryModeExport, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 16, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
			},
		}
		changed, err := f.SetModes(context.Background(), types.BatteryModeExport, types.SolarModeExport, types.ModesOptions{
			Schedule: sched,
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.True(t, saveDispatchCalled, "saveTouDispatch should be called")
		assert.True(t, updateTouModeCalled, "updateTouModeV2 should be called")

		// Verify active window has dispatchId: 7 (franklinDispatchAPowerToHomeAndGrid)
		strategyList, ok := savedPayload["strategyList"].([]any)
		require.True(t, ok)
		strategy := strategyList[0].(map[string]any)
		dayTypeList := strategy["dayTypeVoList"].([]any)
		dayType := dayTypeList[0].(map[string]any)
		detailVoList := dayType["detailVoList"].([]any)
		require.Len(t, detailVoList, 3)

		for _, v := range detailVoList {
			w := v.(map[string]any)
			if w["startHourTime"] == "14:00" {
				assert.EqualValues(t, franklinDispatchAPowerToHomeAndGrid, w["dispatchId"], "active window should have dispatchId: 7")
				assert.Equal(t, "16:00", w["endHourTime"])
			} else {
				assert.EqualValues(t, franklinDispatchSelfConsumption, w["dispatchId"], "off-peak fallback window should have dispatchId: 6")
			}
		}
	})

	t.Run("SetModes SolarExport Provisions Missing TOU Mode", func(t *testing.T) {
		var saveDispatchCalled bool
		var updateTouModeCalled bool
		var touListCalls int
		now := time.Now()

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": true,
						"runtimeData": map[string]any{
							"soc":       50.0,
							"timestamp": now.Unix(),
						},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				touListCalls++
				var list []map[string]any
				if touListCalls == 1 {
					// Initially, customer only has Self-Consumption (workMode: 2)
					list = []map[string]any{
						{"id": 22222.0, "workMode": 2, "soc": 20.0},
					}
				} else {
					// After saveTouDispatch, gateway provisions TOU (workMode: 1)
					list = []map[string]any{
						{"id": 33333.0, "workMode": 1, "soc": 20.0},
						{"id": 22222.0, "workMode": 2, "soc": 20.0},
					}
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 22222.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": []map[string]any{}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 2, "gridFeedMaxFlag": 1},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/saveTouDispatch" {
				saveDispatchCalled = true
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateTouModeV2" {
				updateTouModeCalled = true
				require.NoError(t, r.ParseForm())
				assert.Equal(t, "1", r.Form.Get("workMode"))
				assert.Equal(t, "33333", r.Form.Get("currendId"), "should switch to newly provisioned TOU template ID")
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		err := f.ApplySettings(context.Background(), types.Settings{
			ManageTOUSchedules: true,
			MinBatterySOC:      20,
		})
		require.NoError(t, err)

		sched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 14, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				{StartHour: 14, StartMinute: 0, EndHour: 18, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 18, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
			},
		}
		changed, err := f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeExport, types.ModesOptions{
			Schedule: sched,
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.True(t, saveDispatchCalled, "saveTouDispatch should provision schedule")
		assert.True(t, updateTouModeCalled, "updateTouModeV2 should activate provisioned TOU mode")
		assert.GreaterOrEqual(t, touListCalls, 2, "should re-fetch available modes after provisioning")
	})

	t.Run("SetModes SolarExport Fails When TOU Mode Unobtainable", func(t *testing.T) {
		now := time.Now()

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": true,
						"runtimeData": map[string]any{
							"soc":       50.0,
							"timestamp": now.Unix(),
						},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				// Gateway never reports workMode: 1
				list := []map[string]any{
					{"id": 22222.0, "workMode": 2, "soc": 20.0},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 22222.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": []map[string]any{}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 2, "gridFeedMaxFlag": 1},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/saveTouDispatch" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		err := f.ApplySettings(context.Background(), types.Settings{
			ManageTOUSchedules: true,
			MinBatterySOC:      20,
		})
		require.NoError(t, err)

		sched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 14, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				{StartHour: 14, StartMinute: 0, EndHour: 18, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 18, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
			},
		}
		changed, err := f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeExport, types.ModesOptions{
			Schedule: sched,
		})
		assert.False(t, changed)
		assert.ErrorContains(t, err, "franklin tou mode not available")
	})

	t.Run("GetEnergyHistory", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"token": "mock-tok"},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"zoneInfo": "America/Chicago",
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"valid": true},
				})
				return
			}
			if r.URL.Path == "/api-energy/power/getFhpPowerByDay" {
				dayTime := r.URL.Query().Get("dayTime")
				// We expect the day in America/Chicago.
				// Start is 2026-02-01 18:00 UTC -> 2026-02-01 12:00 CST.
				if dayTime == "2026-02-02" {
					// Extra day due to one-day-lookahead
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{},
					})
					return
				}
				assert.Equal(t, "2026-02-01", dayTime, "dayTime should match")

				// Return mock data with 4 timestamps including the 12:00:00 start-of-hour boundary:
				// 12:00:00 (start of hour boundary, SOC=60.0)
				// 12:00:00 -> 12:05:00 (5 min, SOC=50.0)
				// 12:05:00 -> 12:15:00 (10 min, SOC=40.0)
				// 12:15:00 -> 13:00:00 (45 min, SOC=50.0)
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"deviceTimeArray": []string{
							"2026-02-01 12:00:00",
							"2026-02-01 12:05:00",
							"2026-02-01 12:15:00",
							"2026-02-01 13:00:00",
						},
						// SocArray length must match
						"socArray": []float64{60.0, 50.0, 40.0, 50.0},
						// SolarToHome:
						// 12:05:00 (period 12:00 to 12:05): 12.0 kW * (5/60) h = 1.0 kWh
						// 12:15:00 (period 12:05 to 12:15): 0.0 kW * (10/60) h = 0.0 kWh
						// 13:00:00 (period 12:15 to 13:00): 0.0 kW * (45/60) h = 0.0 kWh
						// Total = 1.0
						"powerSolarHomeArray": []float64{0.0, 12.0, 0.0, 0.0},

						// BatteryToHome:
						// 12:05:00 (period 12:00 to 12:05): 24.0 kW * (5/60) h = 2.0 kWh
						// 12:15:00 (period 12:05 to 12:15): 18.0 kW * (10/60) h = 3.0 kWh
						// 13:00:00 (period 12:15 to 13:00): 0.0 kW * (45/60) h = 0.0 kWh
						// Total = 5.0
						"powerFhpHomeArray": []float64{0.0, 24.0, 18.0, 0.0},

						// Arrays must be same length (4)
						"powerSolarGirdArray": []float64{0.0, 0.0, 0.0, 0.0},
						"powerSolarFhpArray":  []float64{0.0, 0.0, 0.0, 0.0},
						"powerGirdFhpArray":   []float64{0.0, 0.0, 0.0, 0.0},
						"powerGirdHomeArray":  []float64{0.0, 0.0, 0.0, 0.0},
						"powerFhpGirdArray":   []float64{0.0, 0.0, 0.0, 0.0},
					},
				})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		// Requesting 12:00 to 13:00 in Chicago time
		// 12:00 CST is 18:00 UTC
		start, err := time.Parse(time.RFC3339, "2026-02-01T18:00:00Z")
		require.NoError(t, err)
		end, err := time.Parse(time.RFC3339, "2026-02-01T19:00:00Z")
		require.NoError(t, err)

		stats, err := f.GetEnergyHistory(context.Background(), start, end)
		require.NoError(t, err, "GetEnergyHistory should succeed")
		require.Len(t, stats, 1, "should have 1 stat for the hour")

		s := stats[0].Hourly[0]
		// HomeKWH = SolarToHome + GridToHome + BatToHome
		// SolarToHome = 1.0
		// BatToHome = 5.0
		// GridToHome = 0
		// Total Home = 6.0
		assert.InDelta(t, 6.0, s.HomeKWH, 0.01, "HomeKWH mismatch")

		assert.InDelta(t, 1.0, s.SolarKWH, 0.01, "SolarKWH mismatch")
		assert.InDelta(t, 5.0, s.BatteryUsedKWH, 0.01, "BatteryUsedKWH mismatch")
		assert.Equal(t, 40.0, s.MinBatterySOC, "MinBatterySOC mismatch")
		assert.Equal(t, 60.0, s.MaxBatterySOC, "MaxBatterySOC mismatch")
	})

	t.Run("Authenticate", func(t *testing.T) {
		t.Run("MD5HashRawPassword", func(t *testing.T) {
			randomStr := "temp-token-md5"
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
					assert.Empty(t, r.Header.Get("logintoken"))
					require.NoError(t, r.ParseForm())
					assert.Equal(t, "user@example.com", r.Form.Get("account"))

					// Should send the MD5 of "myrawpassword"
					assert.Equal(t, "270f69c4e37e60424744310f20018ff2", r.Form.Get("password"))

					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result": map[string]any{
							"token": randomStr,
						},
					})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getHomeGatewayList" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result": []map[string]any{
							{"id": "GW-123"},
						},
					})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"totalCap": 30.0},
					})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"valid": true, "runtimeData": map[string]any{"soc": 50.0, "mode": 1}},
					})
					return
				}
				http.Error(w, "not found: "+r.URL.Path, 404)
			}))
			defer ts.Close()

			f := &Franklin{
				client:  ts.Client(),
				baseURL: ts.URL,
			}

			creds := types.Credentials{
				Franklin: &types.FranklinCredentials{
					Username: "user@example.com",
					Password: "myrawpassword",
				},
			}

			newCreds, changed, err := f.Authenticate(context.Background(), creds)
			require.NoError(t, err)
			assert.True(t, changed)
			assert.Equal(t, randomStr, newCreds.Franklin.Token)
			assert.Equal(t, "myrawpassword", newCreds.Franklin.Password, "Raw password should not be cleared")
			assert.Empty(t, newCreds.Franklin.MD5Password, "MD5 hash should not be set") //nolint:staticcheck // verify legacy MD5Password compatibility
			assert.Equal(t, "270f69c4e37e60424744310f20018ff2", f.md5Password, "Internal MD5 hash state should be set")
		})

		t.Run("AutoFetchGatewayID", func(t *testing.T) {
			token := "temp-token-123"
			expectedGatewayID := "AUTO-GW-999"

			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
					require.NoError(t, r.ParseForm())
					assert.Equal(t, "user@example.com", r.Form.Get("account"))
					assert.Equal(t, "pass", r.Form.Get("password"))

					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result": map[string]any{
							"token": token,
						},
					})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getHomeGatewayList" {
					// Verify token is passed in header
					assert.Equal(t, token, r.Header.Get("logintoken"))

					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result": []map[string]any{
							{"id": expectedGatewayID},
						},
					})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"totalCap": 30.0},
					})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"valid": true, "runtimeData": map[string]any{"soc": 50.0, "mode": 1}},
					})
					return
				}
				http.Error(w, "not found: "+r.URL.Path, 404)
			}))
			defer ts.Close()

			f := &Franklin{
				client:  ts.Client(),
				baseURL: ts.URL,
			}

			creds := types.Credentials{
				Franklin: &types.FranklinCredentials{
					Username:    "user@example.com",
					MD5Password: "pass", //nolint:staticcheck // verify legacy MD5Password compatibility
					// Empty GatewayID
				},
			}

			newCreds, changed, err := f.Authenticate(context.Background(), creds)
			require.NoError(t, err)
			assert.True(t, changed)
			assert.Equal(t, expectedGatewayID, newCreds.Franklin.GatewayID)
		})

		t.Run("ExistingGatewayID", func(t *testing.T) {
			token := "temp-token-456"
			existingID := "EXISTING-GW"

			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result": map[string]any{
							"token": token,
						},
					})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"totalCap": 30.0},
					})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"valid": true, "runtimeData": map[string]any{"soc": 50.0, "mode": 1}},
					})
					return
				}
				http.Error(w, "not found: "+r.URL.Path, 404)
			}))
			defer ts.Close()

			f := &Franklin{
				client:  ts.Client(),
				baseURL: ts.URL,
			}

			creds := types.Credentials{
				Franklin: &types.FranklinCredentials{
					Username:    "user@example.com",
					MD5Password: "pass", //nolint:staticcheck // verify legacy MD5Password compatibility
					GatewayID:   existingID,
				},
			}

			newCreds, changed, err := f.Authenticate(context.Background(), creds)
			require.NoError(t, err)
			// changed=true because a fresh token was obtained (no stored token)
			assert.True(t, changed)
			assert.Equal(t, existingID, newCreds.Franklin.GatewayID)
			assert.Equal(t, token, newCreds.Franklin.Token, "token should be stored in credentials")
		})

		t.Run("TokenStoredInCredentials", func(t *testing.T) {
			var loginCalls int
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
					loginCalls++
					assert.Empty(t, r.Header.Get("logintoken"))
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"token": "mock-brand-new-token"},
					})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"totalCap": 30.0},
					})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"valid": true, "runtimeData": map[string]any{"soc": 50.0, "mode": 1}},
					})
					return
				}
				http.Error(w, "not found: "+r.URL.Path, 404)
			}))
			defer ts.Close()

			f := &Franklin{
				client:  ts.Client(),
				baseURL: ts.URL,
			}

			creds := types.Credentials{
				Franklin: &types.FranklinCredentials{
					Username:    "user@example.com",
					MD5Password: "pass", //nolint:staticcheck // verify legacy MD5Password compatibility
					GatewayID:   "gw1",
					// No Token — first call, must login
				},
			}

			newCreds, changed, err := f.Authenticate(context.Background(), creds)
			require.NoError(t, err)
			assert.True(t, changed, "changed should be true because a new token was obtained")
			assert.Equal(t, "mock-brand-new-token", newCreds.Franklin.Token, "token should be written back into credentials")
			assert.Equal(t, 1, loginCalls, "login should be called exactly once")
			assert.Equal(t, "mock-brand-new-token", f.tokenStr, "in-memory token should match")
		})

		t.Run("UsesStoredTokenSkipsLogin", func(t *testing.T) {
			var loginCalls int
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
					loginCalls++
					assert.Empty(t, r.Header.Get("logintoken"))
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"token": "mock-should-not-be-called"},
					})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"totalCap": 30.0},
					})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"valid": true, "runtimeData": map[string]any{"soc": 50.0, "mode": 1}},
					})
					return
				}
				http.Error(w, "not found: "+r.URL.Path, 404)
			}))
			defer ts.Close()

			f := &Franklin{
				client:  ts.Client(),
				baseURL: ts.URL,
			}

			creds := types.Credentials{
				Franklin: &types.FranklinCredentials{
					Username:    "user@example.com",
					MD5Password: "pass", //nolint:staticcheck // verify legacy MD5Password compatibility
					GatewayID:   "gw1",
					Token:       "stored-token-abc",
				},
			}

			newCreds, changed, err := f.Authenticate(context.Background(), creds)
			require.NoError(t, err)
			assert.False(t, changed, "changed should be false — nothing new to persist")
			assert.Equal(t, 0, loginCalls, "login should NOT be called when a stored token exists")
			assert.Equal(t, "stored-token-abc", f.tokenStr, "in-memory token should be restored from credentials")
			assert.Equal(t, "stored-token-abc", newCreds.Franklin.Token)
		})

		t.Run("StaleCredentialsForcesLogin", func(t *testing.T) {
			var loginCalls int
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
					loginCalls++
					assert.Empty(t, r.Header.Get("logintoken"))
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"token": "mock-new-token"},
					})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
					token := r.Header.Get("logintoken")
					if token == "expired-token" {
						json.NewEncoder(w).Encode(map[string]any{
							"code":    401,
							"success": false,
							"message": "invalid token!",
						})
						return
					}
					if token == "mock-new-token" {
						json.NewEncoder(w).Encode(map[string]any{
							"code":    200,
							"success": true,
							"result":  map[string]any{"totalCap": 30.0, "timeZone": "UTC"},
						})
						return
					}
					http.Error(w, "unexpected token: "+token, 400)
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
					assert.Equal(t, "mock-new-token", r.Header.Get("logintoken"))
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"valid": true, "runtimeData": map[string]any{"soc": 50.0, "mode": 1}},
					})
					return
				}
				http.Error(w, "not found: "+r.URL.Path, 404)
			}))
			defer ts.Close()

			f := &Franklin{
				client:  ts.Client(),
				baseURL: ts.URL,
			}

			creds := types.Credentials{
				Franklin: &types.FranklinCredentials{
					Username:    "user@example.com",
					MD5Password: "pass", //nolint:staticcheck // verify legacy MD5Password compatibility
					GatewayID:   "gw1",
					Token:       "expired-token",
				},
			}

			newCreds, changed, err := f.Authenticate(context.Background(), creds)
			require.NoError(t, err)
			assert.True(t, changed, "changed should be true because credentials changed and a new token was obtained")
			assert.Equal(t, 1, loginCalls, "login should be called when credentials have changed")
			assert.Equal(t, "mock-new-token", newCreds.Franklin.Token, "new token should be written back into credentials")
			assert.Equal(t, "mock-new-token", f.tokenStr)
		})

		t.Run("MultiRoleAccountFallbackToHomeowner", func(t *testing.T) {
			var loginCalls int
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
					loginCalls++
					require.NoError(t, r.ParseForm())
					if loginCalls == 1 {
						assert.Empty(t, r.Form.Get("userType"), "First attempt should not have userType")
						json.NewEncoder(w).Encode(map[string]any{
							"code":    1001,
							"success": false,
							"message": "请选择用户身份",
						})
						return
					}
					assert.Equal(t, "1", r.Form.Get("userType"), "Second attempt should specify homeowner role")
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result": map[string]any{
							"token": "mock-token-homeowner",
						},
					})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result": map[string]any{
							"status": 1,
						},
					})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"valid": true, "runtimeData": map[string]any{"soc": 50.0, "mode": 1}},
					})
					return
				}
				http.Error(w, "not found: "+r.URL.Path, 404)
			}))
			defer ts.Close()

			f := &Franklin{
				client:  ts.Client(),
				baseURL: ts.URL,
			}

			creds := types.Credentials{
				Franklin: &types.FranklinCredentials{
					Username:    "user@example.com",
					MD5Password: "pass", //nolint:staticcheck // verify legacy MD5Password compatibility
					GatewayID:   "gw1",
				},
			}

			newCreds, changed, err := f.Authenticate(context.Background(), creds)
			require.NoError(t, err)
			assert.True(t, changed)
			assert.Equal(t, 2, loginCalls, "Should retry login after code 1001")
			assert.Equal(t, "1", newCreds.Franklin.UserType, "UserType should be saved to credentials as homeowner")
			assert.Equal(t, "1", f.userType, "Internal userType state should be set")
			assert.Equal(t, "mock-token-homeowner", newCreds.Franklin.Token)
		})

		t.Run("ExistingUserTypeSkips1001", func(t *testing.T) {
			var loginCalls int
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
					loginCalls++
					require.NoError(t, r.ParseForm())
					assert.Equal(t, "1", r.Form.Get("userType"), "Should send userType directly on first attempt")
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result": map[string]any{
							"token": "mock-token-direct-homeowner",
						},
					})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result": map[string]any{
							"status": 1,
						},
					})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"valid": true, "runtimeData": map[string]any{"soc": 50.0, "mode": 1}},
					})
					return
				}
				http.Error(w, "not found: "+r.URL.Path, 404)
			}))
			defer ts.Close()

			f := &Franklin{
				client:  ts.Client(),
				baseURL: ts.URL,
			}

			creds := types.Credentials{
				Franklin: &types.FranklinCredentials{
					Username:    "user@example.com",
					MD5Password: "pass", //nolint:staticcheck // verify legacy MD5Password compatibility
					GatewayID:   "gw1",
					UserType:    "1",
				},
			}

			newCreds, changed, err := f.Authenticate(context.Background(), creds)
			require.NoError(t, err)
			assert.True(t, changed)
			assert.Equal(t, 1, loginCalls, "Should succeed on first attempt without retry")
			assert.Equal(t, "1", newCreds.Franklin.UserType)
			assert.Equal(t, "mock-token-direct-homeowner", newCreds.Franklin.Token)
		})

		t.Run("MultiRoleAccountFallbackFails", func(t *testing.T) {
			var loginCalls int
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
					loginCalls++
					require.NoError(t, r.ParseForm())
					if loginCalls == 1 {
						assert.Empty(t, r.Form.Get("userType"))
						json.NewEncoder(w).Encode(map[string]any{
							"code":    1001,
							"success": false,
							"message": "请选择用户身份",
						})
						return
					}
					assert.Equal(t, "1", r.Form.Get("userType"))
					json.NewEncoder(w).Encode(map[string]any{
						"code":    400,
						"success": false,
						"message": "Incorrect password",
					})
					return
				}
				http.Error(w, "not found: "+r.URL.Path, 404)
			}))
			defer ts.Close()

			f := &Franklin{
				client:  ts.Client(),
				baseURL: ts.URL,
			}

			creds := types.Credentials{
				Franklin: &types.FranklinCredentials{
					Username:    "user@example.com",
					MD5Password: "pass", //nolint:staticcheck // verify legacy MD5Password compatibility
					GatewayID:   "gw1",
				},
			}

			_, _, err := f.Authenticate(context.Background(), creds)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "Incorrect password")
			assert.Equal(t, 2, loginCalls)
		})
	})

	t.Run("Login Failure No Retry", func(t *testing.T) {
		var callCount int
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			callCount++
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    401,
					"success": false,
					"message": "Bad password",
				})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:  ts.Client(),
			baseURL: ts.URL,
		}

		// Use Authenticate which calls login -> doRequest
		creds := types.Credentials{
			Franklin: &types.FranklinCredentials{
				Username:    "user",
				MD5Password: "wrongpass", //nolint:staticcheck // verify legacy MD5Password compatibility
			},
		}

		_, _, err := f.Authenticate(context.Background(), creds)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Bad password")
		assert.Equal(t, 1, callCount)
	})

	t.Run("GetStatus StormHedge", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"token": "mock-tok"},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"totalCap": 30.0, "timeZone": "UTC"},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": []map[string]any{
						{"id": 1, "modelName": "aPower X", "peHwVersion": 0, "ratedCap": 13600, "chargePower": 5000, "dischargePower": 5000, "derateFlag": 0},
						{"id": 2, "modelName": "aPower 2", "peHwVersion": 20, "ratedCap": 15000, "chargePower": 8000, "dischargePower": 10000, "derateFlag": 1},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 0, "gridFeedMaxFlag": 0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 1.0, "workMode": 1},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 1.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": true,
						"runtimeData": map[string]any{
							"soc":  50.0,
							"mode": 6, // Storm Hedge
						},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/weather/getProgressingStormList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": []map[string]any{
						{
							"id":           61621,
							"onset":        "2026-02-18 10:00:00",
							"severity":     "Severe",
							"durationTime": 600, // This is expected to be mapped to DurationMins
						},
					},
				})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
			settings:    types.Settings{MinBatterySOC: 10},
		}

		status, err := f.GetStatus(context.Background())
		require.NoError(t, err, "GetStatus should succeed")
		assert.True(t, status.EmergencyMode, "should be in emergency mode")
		require.Len(t, status.Storms, 1, "should have 1 storm")
		assert.Equal(t, "Severe", status.Storms[0].Description)

		expectedStart, _ := time.Parse(time.DateTime, "2026-02-18 10:00:00")
		// The json above uses UTC for timeZone in getDeviceInfoV2, so we expect UTC.
		assert.Equal(t, expectedStart.UTC(), status.Storms[0].TSStart.UTC())

		// 600 minutes = 10 hours
		expectedEnd := expectedStart.Add(10 * time.Hour)
		assert.Equal(t, expectedEnd.UTC(), status.Storms[0].TSEnd.UTC())
	})

	t.Run("GetStatus Backup Mode EmergencyMode Flag", func(t *testing.T) {
		gridMaxFlag := 1
		currentID := 30.0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"totalCap": 30.0, "zoneInfo": "UTC"}})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": []map[string]any{}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"gridMaxFlag": gridMaxFlag, "gridFeedMaxFlag": 0}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 20.0, "workMode": 2, "name": "Self-Consumption", "soc": 20.0, "editSocFlag": true},
					{"id": 30.0, "workMode": 3, "name": "Emergency Backup"},
				}
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"list": list, "currendId": currentID}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				workMode := 3
				if currentID == 20.0 {
					workMode = 2
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid":           true,
						"currentWorkMode": workMode,
						"runtimeData": map[string]any{
							"soc":       30.0,
							"mode":      currentID,
							"timestamp": time.Now().Unix(),
						},
					},
				})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
			settings:    types.Settings{MinBatterySOC: 10},
		}

		// Default (franklinBackupToCharge=false): workMode 3 sets EmergencyMode=true and GridChargingDisabled=true (1h cache)
		beforeStatus := time.Now()
		status, err := f.GetStatus(context.Background())
		require.NoError(t, err)
		assert.True(t, status.EmergencyMode, "Emergency Backup mode should set EmergencyMode=true by default")
		assert.True(t, status.GridChargingDisabled, "gridMaxFlag=1 should set GridChargingDisabled=true when franklinBackupToCharge is disabled")
		assert.False(t, status.BatteryChargingDisabled, "BatteryChargingDisabled must remain false so solar charging continues")
		ttlRemaining := f.powerControlExpiry.Sub(beforeStatus)
		assert.Greater(t, ttlRemaining, 55*time.Minute, "powerControlCache TTL should be ~1 hour")
		assert.LessOrEqual(t, ttlRemaining, 65*time.Minute, "powerControlCache TTL must be 1 hour rather than 24 hours")

		// Manual Emergency Backup with franklinBackupToCharge=true still preserves EmergencyMode=true
		ctx := ffFranklinBackupToCharge.With(context.Background(), true)
		status, err = f.GetStatus(ctx)
		require.NoError(t, err)
		assert.True(t, status.EmergencyMode, "manual Emergency Backup must preserve EmergencyMode=true when backupChargeActive is false")
		assert.False(t, status.GridChargingDisabled)

		// Cold-start hydration via WithLastAction with non-fault BatteryModeChargeAny suppresses EmergencyMode while backup charging
		hydratedCtx := WithLastAction(ctx, &types.Action{BatteryMode: types.BatteryModeChargeAny})
		status, err = f.GetStatus(hydratedCtx)
		require.NoError(t, err)
		assert.False(t, status.EmergencyMode, "hydrated backup charging should set EmergencyMode=false")
		assert.True(t, f.backupChargeActive)

		// Leaving Emergency Backup clears backupChargeActive so a later manual Emergency Backup sets EmergencyMode=true again
		currentID = 20.0
		f.runtimeDataExpiry = time.Time{}
		status, err = f.GetStatus(ctx)
		require.NoError(t, err)
		assert.False(t, status.EmergencyMode)
		assert.False(t, f.backupChargeActive, "leaving Emergency Backup must clear backupChargeActive")

		currentID = 30.0
		f.runtimeDataExpiry = time.Time{}
		status, err = f.GetStatus(WithLastAction(ctx, &types.Action{BatteryMode: types.BatteryModeLoad}))
		require.NoError(t, err)
		assert.True(t, status.EmergencyMode, "subsequent manual Emergency Backup must report EmergencyMode=true")

		// GridMaxFlag=0 and GridMaxFlag=2 leave GridChargingDisabled=false, and GridMaxFlag=1 causes Controller.Plan to skip grid charging while keeping solar charging
		currentID = 20.0
		gridMaxFlag = 0
		f.powerControlExpiry = time.Time{}
		f.runtimeDataExpiry = time.Time{}
		statusZero, err := f.GetStatus(context.Background())
		require.NoError(t, err)
		assert.False(t, statusZero.GridChargingDisabled, "GridChargingDisabled must remain false when pc.GridMaxFlag is 0")

		gridMaxFlag = 2
		f.powerControlExpiry = time.Time{}
		f.runtimeDataExpiry = time.Time{}
		statusAllowed, err := f.GetStatus(context.Background())
		require.NoError(t, err)
		assert.False(t, statusAllowed.GridChargingDisabled, "GridChargingDisabled must remain false when pc.GridMaxFlag is 2")

		gridMaxFlag = 1
		f.powerControlExpiry = time.Time{}
		f.runtimeDataExpiry = time.Time{}
		statusBlocked, err := f.GetStatus(context.Background())
		require.NoError(t, err)
		assert.True(t, statusBlocked.GridChargingDisabled)
		assert.False(t, statusBlocked.BatteryChargingDisabled)

		now := time.Date(2026, 7, 20, 9, 0, 0, 0, time.UTC)
		statusBlocked.Timestamp = now
		statusBlocked.MaxBatteryChargeKW = 8.0
		statusBlocked.MaxBatteryDischargeKW = 10.0
		statusBlocked.HomeKW = 1.0
		currPrice := types.Price{TSStart: now, TSEnd: now.Add(time.Hour), DollarsPerKWH: 0.01}
		var futurePrices []types.Price
		for h := 0; h < 24; h++ {
			tsHour := now.Add(time.Duration(h) * time.Hour)
			rate := 0.08
			if h == 0 {
				rate = 0.01
			} else if h >= 8 && h <= 11 {
				rate = 0.45
			}
			futurePrices = append(futurePrices, types.Price{TSStart: tsHour, TSEnd: tsHour.Add(time.Hour), DollarsPerKWH: rate})
		}
		var hist []types.EnergyStats
		for d := 7; d >= 1; d-- {
			dayStart := now.Truncate(24*time.Hour).AddDate(0, 0, -d)
			for hr := 0; hr < 24; hr++ {
				solar := 0.0
				if hr >= 11 && hr <= 15 {
					solar = 5.0
				}
				hist = append(hist, types.EnergyStats{
					TSHourStart: dayStart.Add(time.Duration(hr) * time.Hour),
					HomeKWH:     1.0,
					SolarKWH:    solar,
				})
			}
		}
		planSettings := types.Settings{
			MinBatterySOC:                       20,
			GridChargeBatteries:                 true,
			MinArbitrageDifferenceDollarsPerKWH: 0.02,
		}
		ctrl := controller.NewController()
		dec, plan, err := ctrl.Plan(context.Background(), statusBlocked, currPrice, futurePrices, hist, nil, planSettings, nil)
		require.NoError(t, err)
		assert.NotEqual(t, types.BatteryModeChargeAny, dec.Action.BatteryMode, "Controller.Plan must skip blocked grid charging when status.GridChargingDisabled is true")
		var maxPlannedSOC float64
		for _, p := range plan.Periods {
			assert.NotEqual(t, types.BatteryModeChargeAny, p.BatteryMode, "no plan period should grid-charge when GridChargingDisabled is true")
			if p.EndSOC > maxPlannedSOC {
				maxPlannedSOC = p.EndSOC
			}
		}
		assert.Greater(t, maxPlannedSOC, statusBlocked.BatterySOC+10.0, "solar charging must remain active when GridChargingDisabled is true and BatteryChargingDisabled is false")
	})

	t.Run("SetModes Both Solar and Battery Export", func(t *testing.T) {
		var callOrder []string
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"valid": true}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 20, "workMode": 2, "electricityType": 1, "soc": 20.0, "editSocFlag": true},
				}
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"list": list, "currendId": 20}})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": []map[string]any{
						{"id": 1, "modelName": "aPower X", "peHwVersion": 0, "ratedCap": 13600, "chargePower": 5000, "dischargePower": 5000, "derateFlag": 0},
						{"id": 2, "modelName": "aPower 2", "peHwVersion": 20, "ratedCap": 15000, "chargePower": 8000, "dischargePower": 10000, "derateFlag": 1},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"gridMaxFlag": 1, "gridFeedMaxFlag": 3}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/setPowerControlV2" {
				callOrder = append(callOrder, "setPowerControlV2")
				var data map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&data))
				// Should set gridFeedMaxFlag to 2 (battery and solar export)
				assert.EqualValues(t, 2, data["gridFeedMaxFlag"], "gridFeedMaxFlag should be 2 for Both Export")
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{}})
				return
			}
			http.Error(w, "not found "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		// Set settings to enable grid export for solar AND batteries
		err := f.ApplySettings(context.Background(), types.Settings{
			GridExportSolar:     true,
			GridExportBatteries: true,
		})
		require.NoError(t, err)

		changed, err := f.SetModes(context.Background(), types.BatteryModeNoChange, types.SolarModeAny, types.ModesOptions{})
		require.NoError(t, err, "SetModes should succeed")
		assert.False(t, changed)

		// Verify no calls were made since power control updates are disabled
		require.Empty(t, callOrder)
	})

	t.Run("SetModes Charge with ChargeToSOC", func(t *testing.T) {
		var callOrder []string
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"valid": true},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 10.0, "workMode": 1},
					{"id": 20.0, "workMode": 2, "editSocFlag": true},
					{"id": 30.0, "workMode": 3},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": []map[string]any{
						{"id": 1, "modelName": "aPower X", "peHwVersion": 0, "ratedCap": 13600, "chargePower": 5000, "dischargePower": 5000, "derateFlag": 0},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 2, "gridFeedMaxFlag": 3},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateSocV2" {
				callOrder = append(callOrder, "updateSocV2")
				require.NoError(t, r.ParseForm())
				assert.Equal(t, "2", r.Form.Get("workMode"), "workMode should be 2")
				assert.Equal(t, "85", r.Form.Get("soc"), "soc should be 85")
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": nil})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateTouModeV2" {
				callOrder = append(callOrder, "updateTouModeV2")
				require.NoError(t, r.ParseForm())
				assert.Equal(t, "85", r.Form.Get("soc"), "soc should be 85")
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{}})
				return
			}
			http.Error(w, "not found "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		err := f.ApplySettings(context.Background(), types.Settings{
			GridChargeBatteries: true,
			GridExportSolar:     true,
		})
		require.NoError(t, err)

		changed, err := f.SetModes(context.Background(), types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{ChargeToSOC: 85})
		require.NoError(t, err)
		assert.True(t, changed)

		assert.Equal(t, []string{"updateSocV2", "updateTouModeV2"}, callOrder)
	})

	t.Run("SetModes TOU Transition To Self-Consumption Resets Stale Standby Reserve SOC Before Mode Switch", func(t *testing.T) {
		var callOrder []string
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid":           true,
						"currentWorkMode": 1,
						"runtimeData": map[string]any{
							"soc":       48.7,
							"mode":      117109.0,
							"timestamp": time.Now().Unix(),
						},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					// Currently active TOU mode has soc=5, while Self-Consumption still has soc=69 from earlier Standby
					{"id": 117109.0, "workMode": 1, "electricityType": 1, "soc": 5.0, "editSocFlag": true, "name": "RateRudder Dynamic Schedule"},
					{"id": 97621.0, "workMode": 2, "electricityType": 1, "soc": 69.0, "editSocFlag": true, "name": "Self-Consumption"},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 117109.0},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 2, "gridFeedMaxFlag": 2},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateSocV2" {
				callOrder = append(callOrder, "updateSocV2")
				require.NoError(t, r.ParseForm())
				assert.Equal(t, "2", r.Form.Get("workMode"), "should update reserve SOC for Self-Consumption (workMode 2)")
				assert.Equal(t, "1", r.Form.Get("electricityType"))
				assert.Equal(t, "5", r.Form.Get("soc"), "should reset Self-Consumption reserve SOC from 69 to 5")
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": nil})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateTouModeV2" {
				callOrder = append(callOrder, "updateTouModeV2")
				require.NoError(t, r.ParseForm())
				assert.Equal(t, "2", r.Form.Get("workMode"))
				assert.Equal(t, "97621", r.Form.Get("currendId"))
				assert.Equal(t, "5", r.Form.Get("soc"))
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{}})
				return
			}
			http.Error(w, "not found "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		err := f.ApplySettings(context.Background(), types.Settings{
			ManageTOUSchedules: true,
			MinBatterySOC:      5,
		})
		require.NoError(t, err)

		changed, err := f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeAny, types.ModesOptions{MinimumSOC: 5})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, []string{"updateSocV2", "updateTouModeV2"}, callOrder, "must call updateSocV2 before updateTouModeV2")
	})

	t.Run("SetModes Direct Solar Export Preserves Existing Country and Province", func(t *testing.T) {
		var detailCalled, saveCalled int
		var savedCountryID, savedProvinceID int
		var savedElectricCompany, savedEleCompanyFullName string

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				runtimeData := map[string]any{
					"soc":       75.0,
					"mode":      138224,
					"timestamp": time.Now().Unix(),
				}
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"valid": true, "runtimeData": runtimeData}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 44279, "workMode": 1, "name": "TOU Mode", "soc": 20.0, "editSocFlag": true},
					{"id": 138224, "workMode": 2, "name": "Self-Consumption", "soc": 20.0, "editSocFlag": true},
				}
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"list": list, "currendId": 138224}})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  []map[string]any{},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"gridMaxFlag": 2, "gridFeedMaxFlag": 2}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getTouDispatchDetail" {
				detailCalled++
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"template": map[string]any{
							"countryId":          2,
							"provinceId":         39,
							"electricCompany":    "PG&E",
							"eleCompanyFullName": "Pacific Gas and Electric",
						},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/saveTouDispatch" {
				saveCalled++
				var body map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				if tpl, ok := body["template"].(map[string]any); ok {
					savedCountryID = int(tpl["countryId"].(float64))
					savedProvinceID = int(tpl["provinceId"].(float64))
					savedElectricCompany = tpl["electricCompany"].(string)
					savedEleCompanyFullName = tpl["eleCompanyFullName"].(string)
				}
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"id": 44279}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateTouModeV2" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{}})
				return
			}
			http.Error(w, "not found "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		err := f.ApplySettings(context.Background(), types.Settings{
			ManageTOUSchedules: true,
			GridExportSolar:    true,
			MinBatterySOC:      20,
		})
		require.NoError(t, err)

		sched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 14, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				{StartHour: 14, StartMinute: 0, EndHour: 16, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 16, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
			},
		}
		changed, err := f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeExport, types.ModesOptions{
			Schedule: sched,
		})
		require.NoError(t, err)
		assert.True(t, changed)

		assert.Equal(t, 1, detailCalled, "getTouDispatchDetail should be called once")
		assert.Equal(t, 1, saveCalled, "saveTouDispatch should be called once")
		assert.Equal(t, 2, savedCountryID, "countryId should match existing gateway setting")
		assert.Equal(t, 39, savedProvinceID, "provinceId should match existing gateway setting (California)")
		assert.Equal(t, "RateRudder", savedElectricCompany, "electricCompany should always be overwritten with RateRudder")
		assert.Equal(t, "RateRudder Dynamic Schedule", savedEleCompanyFullName, "eleCompanyFullName should always be overwritten with RateRudder")

		// Subsequent call should fetch fresh template and not use cache
		sched2 := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 14, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				{StartHour: 14, StartMinute: 0, EndHour: 17, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 17, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
			},
		}
		_, err = f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeExport, types.ModesOptions{
			Schedule: sched2,
		})
		require.NoError(t, err)
		assert.Equal(t, 2, detailCalled, "getTouDispatchDetail should be called fresh each time")
	})

	t.Run("SetModes Direct Solar Export Fallback When Detail Fails", func(t *testing.T) {
		var savedCountryID, savedProvinceID int
		var savedElectricCompany, savedEleCompanyFullName string

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				runtimeData := map[string]any{
					"soc":       75.0,
					"mode":      138224,
					"timestamp": time.Now().Unix(),
				}
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"valid": true, "runtimeData": runtimeData}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 44279, "workMode": 1, "name": "TOU Mode", "soc": 20.0, "editSocFlag": true},
					{"id": 138224, "workMode": 2, "name": "Self-Consumption", "soc": 20.0, "editSocFlag": true},
				}
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"list": list, "currendId": 138224}})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  []map[string]any{},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"gridMaxFlag": 2, "gridFeedMaxFlag": 2}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getTouDispatchDetail" {
				http.Error(w, "server error", 500)
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/saveTouDispatch" {
				var body map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				if tpl, ok := body["template"].(map[string]any); ok {
					savedCountryID = int(tpl["countryId"].(float64))
					savedProvinceID = int(tpl["provinceId"].(float64))
					savedElectricCompany = tpl["electricCompany"].(string)
					savedEleCompanyFullName = tpl["eleCompanyFullName"].(string)
				}
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"id": 44279}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateTouModeV2" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{}})
				return
			}
			http.Error(w, "not found "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		err := f.ApplySettings(context.Background(), types.Settings{
			ManageTOUSchedules: true,
			GridExportSolar:    true,
			MinBatterySOC:      20,
		})
		require.NoError(t, err)

		sched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 14, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				{StartHour: 14, StartMinute: 0, EndHour: 16, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 16, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
			},
		}
		changed, err := f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeExport, types.ModesOptions{
			Schedule: sched,
		})
		require.NoError(t, err)
		assert.True(t, changed)

		assert.Equal(t, 2, savedCountryID, "should fallback to countryId 2 (US)")
		assert.Equal(t, 39, savedProvinceID, "should fallback to provinceId 39 (CA)")
		assert.Equal(t, "RateRudder", savedElectricCompany, "should fallback to electricCompany RateRudder")
		assert.Equal(t, "RateRudder Dynamic Schedule", savedEleCompanyFullName)
	})

	t.Run("SetModes Direct Solar Export Defaults When Country and Province Are Zero", func(t *testing.T) {
		var saveCalled int
		var savedCountryID, savedProvinceID int

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceCompositeInfo" {
				runtimeData := map[string]any{
					"soc":       75.0,
					"mode":      138224,
					"timestamp": time.Now().Unix(),
				}
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"valid": true, "runtimeData": runtimeData}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 44279, "workMode": 1, "name": "TOU Mode", "soc": 20.0, "editSocFlag": true},
					{"id": 138224, "workMode": 2, "name": "Self-Consumption", "soc": 20.0, "editSocFlag": true},
				}
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"list": list, "currendId": 138224}})
				return
			}
			if r.URL.Path == "/hes-gateway/common/getPowerCapConfigList" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  []map[string]any{},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"gridMaxFlag": 2, "gridFeedMaxFlag": 2}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/getTouDispatchDetail" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"template": map[string]any{
							"countryId":          0,
							"provinceId":         0,
							"electricCompany":    "Local Electric",
							"eleCompanyFullName": "Local Electric Utility",
						},
					},
				})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/saveTouDispatch" {
				saveCalled++
				var body map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				if tpl, ok := body["template"].(map[string]any); ok {
					savedCountryID = int(tpl["countryId"].(float64))
					savedProvinceID = int(tpl["provinceId"].(float64))
				}
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"id": 44279}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/tou/updateTouModeV2" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{}})
				return
			}
			http.Error(w, "not found "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}

		err := f.ApplySettings(context.Background(), types.Settings{
			ManageTOUSchedules: true,
			GridExportSolar:    true,
			MinBatterySOC:      20,
		})
		require.NoError(t, err)

		sched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 14, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				{StartHour: 14, StartMinute: 0, EndHour: 16, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 16, StartMinute: 0, EndHour: 24, EndMinute: 0, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
			},
		}
		changed, err := f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeExport, types.ModesOptions{
			Schedule: sched,
		})
		require.NoError(t, err)
		assert.True(t, changed)

		assert.Equal(t, 1, saveCalled, "saveTouDispatch should be called once")
		assert.Equal(t, 2, savedCountryID, "should default zero countryId to 2 (US)")
		assert.Equal(t, 39, savedProvinceID, "should default zero provinceId to 39 (CA)")
	})

	t.Run("GetEnergyHistory Deduplication and Next Day", func(t *testing.T) {
		dayCalls := map[string]int{}
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"zoneInfo": "UTC"}})
				return
			}
			if r.URL.Path == "/api-energy/power/getFhpPowerByDay" {
				dayTime := r.URL.Query().Get("dayTime")
				dayCalls[dayTime]++
				switch dayTime {
				case "2026-03-28":
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result": map[string]any{
							// Day 1 ends with 00:00:00
							"deviceTimeArray":     []string{"2026-03-28 23:55:00", "2026-03-29 00:00:00"},
							"socArray":            []float64{50.0, 50.0},
							"powerSolarHomeArray": []float64{120.0, 120.0}, // 120kW * 5min / 60min = 10kWh
							"powerFhpHomeArray":   []float64{0.0, 0.0},
							"powerSolarGirdArray": []float64{0.0, 0.0},
							"powerSolarFhpArray":  []float64{0.0, 0.0},
							"powerGirdFhpArray":   []float64{0.0, 0.0},
							"powerGirdHomeArray":  []float64{0.0, 0.0},
							"powerFhpGirdArray":   []float64{0.0, 0.0},
						},
					})
				case "2026-03-29":
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result": map[string]any{
							// Day 2 starts with 00:00:00 (duplicate) and continues
							"deviceTimeArray":     []string{"2026-03-29 00:00:00", "2026-03-29 00:05:00"},
							"socArray":            []float64{50.0, 50.0},
							"powerSolarHomeArray": []float64{120.0, 120.0},
							"powerFhpHomeArray":   []float64{0.0, 0.0},
							"powerSolarGirdArray": []float64{0.0, 0.0},
							"powerSolarFhpArray":  []float64{0.0, 0.0},
							"powerGirdFhpArray":   []float64{0.0, 0.0},
							"powerGirdHomeArray":  []float64{0.0, 0.0},
							"powerFhpGirdArray":   []float64{0.0, 0.0},
						},
					})
				case "2026-03-30":
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result": map[string]any{
							// Day 3 starts with 00:00:00 (duplicate) and continues
							"deviceTimeArray":     []string{"2026-03-30 00:00:00"},
							"socArray":            []float64{40.0},
							"powerSolarHomeArray": []float64{180.0},
							"powerFhpHomeArray":   []float64{0.0},
							"powerSolarGirdArray": []float64{0.0},
							"powerSolarFhpArray":  []float64{0.0},
							"powerGirdFhpArray":   []float64{0.0},
							"powerGirdHomeArray":  []float64{0.0},
							"powerFhpGirdArray":   []float64{0.0},
						},
					})
				default:
					t.Errorf("unexpected dayTime: %s", dayTime)
					http.Error(w, "unexpected dayTime", 400)
				}
				return
			}
			http.Error(w, "not found", 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			gatewayID:   "g",
			username:    "u",
			md5Password: "p",
		}

		// Requesting 23:00 on Day 1 to 01:00 on Day 2
		start, err := time.Parse(time.RFC3339, "2026-03-28T23:00:00Z")
		require.NoError(t, err)
		end, err := time.Parse(time.RFC3339, "2026-03-29T01:00:00Z")
		require.NoError(t, err)

		stats, err := f.GetEnergyHistory(context.Background(), start, end)
		require.NoError(t, err)

		// Check for duplicates
		seen := make(map[time.Time]int)
		for _, dayStats := range stats {
			for _, s := range dayStats.Hourly {
				seen[s.TSHourStart]++
			}
		}

		for ts, count := range seen {
			assert.Equal(t, 1, count, "Duplicate TSHourStart found: %v", ts)
		}

		// Collect flat list to verify
		var flatStats []types.EnergyStats
		for _, ds := range stats {
			assert.NotEmpty(t, ds.TimeLocation, "DailyEnergyStats TimeLocation should be populated")
			for _, h := range ds.Hourly {
				assert.NotEmpty(t, h.TimeLocation, "EnergyStats TimeLocation should be populated")
			}
			flatStats = append(flatStats, ds.Hourly...)
		}

		// Verify we have stats for 3 hours
		if !assert.Len(t, flatStats, 3, "Expected 3 hours (23:00, 00:00, and 23:00)") {
			for i, s := range flatStats {
				t.Logf("Stats[%d]: %v", i, s.TSHourStart)
			}
		}

		// Hour 23:00 should have only the 23:55-00:00 interval (10 kWh)
		// Plus whatever the default 5min interval for the 23:55 point gave (another 10 kWh?)
		// Actually, Day 1 first point is 23:55. It gets 5min default.
		// Day 1 second point is 00:00. It gets 5min (00:00 - 23:55).
		// Total for 23:00 bucket = 2 * 10 = 20 kWh.
		h23 := flatStats[0]
		expected23, err := time.Parse(time.RFC3339, "2026-03-28T23:00:00Z")
		require.NoError(t, err)
		assert.Equal(t, expected23.Unix(), h23.TSHourStart.Unix())
		assert.InDelta(t, 20.0, h23.SolarKWH, 0.01)

		// Hour 00:00 should have only the 00:00-00:05 interval (10 kWh)
		h00 := flatStats[1]
		expected00, err := time.Parse(time.RFC3339, "2026-03-29T00:00:00Z")
		require.NoError(t, err)
		assert.Equal(t, expected00.Unix(), h00.TSHourStart.Unix())
		assert.InDelta(t, 10.0, h00.SolarKWH, 0.01)

		// hour 23 should have the next day's 00:00 point
		h23 = flatStats[len(flatStats)-1]
		expected23, err = time.Parse(time.RFC3339, "2026-03-29T23:00:00Z")
		require.NoError(t, err)
		assert.Equal(t, expected23.Unix(), h23.TSHourStart.Unix())
		// ignore the value because the difference between the points is huge since
		// we have sparse data

		// Verify we fetched all days
		assert.Equal(t, 1, dayCalls["2026-03-28"])
		assert.Equal(t, 1, dayCalls["2026-03-29"])
		assert.Equal(t, 1, dayCalls["2026-03-30"])
	})

	t.Run("GetEnergyHistory Future Points", func(t *testing.T) {
		now := time.Now().UTC()
		pastTime := now.Add(-10 * time.Minute)
		futureTime := now.Add(10 * time.Minute)

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"zoneInfo": "UTC"}})
				return
			}
			if r.URL.Path == "/api-energy/power/getFhpPowerByDay" {
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"deviceTimeArray": []string{
							pastTime.Format("2006-01-02 15:04:05"),
							futureTime.Format("2006-01-02 15:04:05"),
						},
						"socArray":            []float64{50.0, 60.0},
						"powerSolarHomeArray": []float64{10.0, 20.0},
						"powerFhpHomeArray":   []float64{0.0, 0.0},
						"powerSolarGirdArray": []float64{0.0, 0.0},
						"powerSolarFhpArray":  []float64{0.0, 0.0},
						"powerGirdFhpArray":   []float64{0.0, 0.0},
						"powerGirdHomeArray":  []float64{0.0, 0.0},
						"powerFhpGirdArray":   []float64{0.0, 0.0},
					},
				})
				return
			}
			http.Error(w, "not found", 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			gatewayID:   "g",
			username:    "u",
			md5Password: "p",
		}

		start := now.Add(-24 * time.Hour)
		end := now.Add(24 * time.Hour)

		stats, err := f.GetEnergyHistory(context.Background(), start, end)
		require.NoError(t, err)

		// We expect only the past point to be present
		foundFuture := false
		foundPast := false
		for _, ds := range stats {
			for _, h := range ds.Hourly {
				// The hourly bucket for pastTime should exist.
				// pastTime is now - 10m. Hourly bucket is hour start.
				// We don't check the exact value here but rather that the future point didn't contribute.
				// Since we only have two points, let's look at the raw points in aggregatePointsIntoHours if we could.
				// But we can check if the SOC or Power values reflect the future point.
				if h.MaxBatterySOC == 60.0 {
					foundFuture = true
				}
				if h.MaxBatterySOC == 50.0 {
					foundPast = true
				}
			}
		}

		assert.True(t, foundPast, "should have found the past data point")
		assert.False(t, foundFuture, "should not have found the future data point")
	})

	t.Run("GetEnergyHistory DST Fall Back And Spring Forward", func(t *testing.T) {
		loc, err := time.LoadLocation("America/New_York")
		require.NoError(t, err)

		makeDayPayload := func(dayStr string) map[string]any {
			var times []string
			var socs []float64
			var gridHome []float64
			var zeros []float64
			for h := 0; h < 24; h++ {
				for m := 0; m < 60; m += 5 {
					times = append(times, fmt.Sprintf("%s %02d:%02d:00", dayStr, h, m))
					socs = append(socs, 50.0)
					gridHome = append(gridHome, 1.0)
					zeros = append(zeros, 0.0)
				}
			}
			return map[string]any{
				"code":    200,
				"success": true,
				"result": map[string]any{
					"deviceTimeArray":     times,
					"socArray":            socs,
					"powerSolarHomeArray": zeros,
					"powerFhpHomeArray":   zeros,
					"powerSolarGirdArray": zeros,
					"powerSolarFhpArray":  zeros,
					"powerGirdFhpArray":   zeros,
					"powerGirdHomeArray":  gridHome,
					"powerFhpGirdArray":   zeros,
				},
			}
		}

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/initialize/appUserOrInstallerLogin" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
				return
			}
			if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"zoneInfo": "America/New_York"}})
				return
			}
			if r.URL.Path == "/api-energy/power/getFhpPowerByDay" {
				dayTime := r.URL.Query().Get("dayTime")
				json.NewEncoder(w).Encode(makeDayPayload(dayTime))
				return
			}
			http.Error(w, "not found", 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			gatewayID:   "g",
			username:    "u",
			md5Password: "p",
		}

		// 1. Fall-Back DST day (2026-11-01 in America/New_York, 25 real hours, 24 wall-clock hours returned by FranklinWH)
		fallStart := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
		fallEnd := time.Date(2026, 11, 1, 23, 0, 0, 0, loc)
		fallStats, err := f.GetEnergyHistory(context.Background(), fallStart, fallEnd)
		require.NoError(t, err)
		if assert.GreaterOrEqual(t, len(fallStats), 1) {
			hourly := fallStats[0].Hourly
			// 24 wall-clock hours: 00:00 EDT, 01:00 EDT, followed by 02:00 EST..23:00 EST (with 1-hour gap across the repeated 1 AM hour)
			if assert.Len(t, hourly, 24) {
				assert.Equal(t, time.Date(2026, 11, 1, 0, 0, 0, 0, loc).Unix(), hourly[0].TSHourStart.Unix())
				assert.Equal(t, time.Hour, hourly[1].TSHourStart.Sub(hourly[0].TSHourStart))
				assert.Equal(t, 2*time.Hour, hourly[2].TSHourStart.Sub(hourly[1].TSHourStart), "expected 1-hour gap across DST fall-back transition between 01:00 EDT and 02:00 EST")
				for i, h := range hourly {
					assert.InDelta(t, 1.0, h.HomeKWH, 0.001, "fall-back hour index %d (%s) should have 1.0 kWh without 12x DST spike", i, h.TSHourStart.Format(time.RFC3339))
					assert.InDelta(t, 1.0, h.GridImportKWH, 0.001, "fall-back hour index %d (%s) should have 1.0 kWh grid import", i, h.TSHourStart.Format(time.RFC3339))
				}
			}
		}

		// 2. Spring-Forward DST day (2026-03-08 in America/New_York, 23 real hours; non-existent 02:00..02:55 wall-clock points skipped)
		springStart := time.Date(2026, 3, 8, 0, 0, 0, 0, loc)
		springEnd := time.Date(2026, 3, 8, 23, 0, 0, 0, loc)
		springStats, err := f.GetEnergyHistory(context.Background(), springStart, springEnd)
		require.NoError(t, err)
		if assert.GreaterOrEqual(t, len(springStats), 1) {
			hourly := springStats[0].Hourly
			if assert.Len(t, hourly, 23) {
				for i, h := range hourly {
					assert.NotEqual(t, 2, h.TSHourStart.In(loc).Hour(), "non-existent 02:00 hour should not exist on spring-forward day")
					assert.InDelta(t, 1.0, h.HomeKWH, 0.001, "spring-forward hour index %d (%s) should have 1.0 kWh without double-counting 01:00", i, h.TSHourStart.Format(time.RFC3339))
				}
			}
		}
	})

	t.Run("GetAvailableModes Current Tou ID Not Found", func(t *testing.T) {
		currendID := 9322.0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 83450.0, "workMode": 1, "soc": 15.0, "name": "TOU"},
					{"id": 55594.0, "workMode": 2, "soc": 10.0, "name": "Self-Consumption"},
					{"id": 100626.0, "workMode": 3, "soc": 100.0, "name": "Emergency Backup"},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": currendID},
				})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:    ts.Client(),
			baseURL:   ts.URL,
			gatewayID: "g",
		}

		t.Run("ResolvedFromRuntimeTOUID", func(t *testing.T) {
			currendID = 9323.0
			modes, err := f.getAvailableModes(context.Background(), franklinDeviceCompositeInfoResult{
				CurrentWorkMode: franklinWorkModeSelfConsumption,
				RuntimeData: franklinRuntimeData{
					TOUID: 55594,
				},
			})
			require.NoError(t, err)

			assert.Equal(t, 55594, modes.currentMode.ID)
			assert.Equal(t, franklinWorkModeSelfConsumption, modes.currentMode.WorkMode)
			assert.Equal(t, "Self-Consumption", modes.currentMode.Name)
		})

		t.Run("ResolvedFromCurrentWorkModeWhenOverlayActive", func(t *testing.T) {
			currendID = 9323.0
			modes, err := f.getAvailableModes(context.Background(), franklinDeviceCompositeInfoResult{
				CurrentWorkMode: franklinWorkModeSelfConsumption,
				RuntimeData: franklinRuntimeData{
					TOUID: franklinOverlayModeStormHedge,
				},
			})
			require.NoError(t, err)

			assert.Equal(t, 55594, modes.currentMode.ID)
			assert.Equal(t, franklinWorkModeSelfConsumption, modes.currentMode.WorkMode)
			assert.Equal(t, "Self-Consumption", modes.currentMode.Name)
		})

		t.Run("FallbackToFirstWhenRuntimeDataMissing", func(t *testing.T) {
			currendID = 9322.0
			modes, err := f.getAvailableModes(context.Background(), franklinDeviceCompositeInfoResult{})
			require.NoError(t, err)

			assert.Equal(t, 83450, modes.currentMode.ID)
			assert.Equal(t, franklinWorkModeTimeOfUse, modes.currentMode.WorkMode)
			assert.Equal(t, "TOU", modes.currentMode.Name)
		})
	})

	t.Run("GetAvailableModes Smart Energy Dispatch", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hes-gateway/terminal/tou/getGatewayTouListV2" {
				list := []map[string]any{
					{"id": 83450.0, "workMode": 1, "soc": 15.0, "name": "TOU", "oldIndex": 1},
					{"id": 55594.0, "workMode": 2, "soc": 10.0, "name": "Self-Consumption", "oldIndex": 0},
					{"id": 100626.0, "workMode": 3, "soc": 100.0, "name": "Emergency Backup", "oldIndex": 2},
					{"id": 186440.0, "workMode": 7, "soc": 20.0, "name": "Smart Energy Dispatch", "oldIndex": 3},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 186440.0},
				})
				return
			}
			http.Error(w, "not found: "+r.URL.Path, 404)
		}))
		defer ts.Close()

		f := &Franklin{
			client:    ts.Client(),
			baseURL:   ts.URL,
			gatewayID: "g",
		}

		modes, err := f.getAvailableModes(context.Background(), franklinDeviceCompositeInfoResult{})
		require.NoError(t, err)

		assert.Equal(t, 186440, modes.currentMode.ID)
		assert.Equal(t, franklinWorkModeSmartEnergyDispatch, modes.currentMode.WorkMode)
		assert.Equal(t, "Smart Energy Dispatch", modes.currentMode.Name)
		assert.Equal(t, "Smart Energy Dispatch", modes.smartEnergyDispatch.Name)
		assert.Equal(t, 186440, modes.smartEnergyDispatch.ID)
		assert.Equal(t, "Smart Energy Dispatch", franklinWorkModeSmartEnergyDispatch.String())
	})

	t.Run("GridSettings", func(t *testing.T) {
		t.Run("ChargeFromGridAndExportAll", func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"gridFeedMaxFlag": 2, "gridMaxFlag": 2},
					})
					return
				}
				http.Error(w, "not found: "+r.URL.Path, 404)
			}))
			defer ts.Close()

			f := &Franklin{
				client:    ts.Client(),
				baseURL:   ts.URL,
				gatewayID: "g",
			}

			gs, err := f.GridSettings(context.Background())
			require.NoError(t, err)
			assert.True(t, gs.GridChargeBatteries)
			assert.True(t, gs.GridExportSolar)
			assert.True(t, gs.GridExportBatteries)
		})

		t.Run("NoChargeFromGridAndSolarOnlyExport", func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"gridFeedMaxFlag": 1, "gridMaxFlag": 1},
					})
					return
				}
				http.Error(w, "not found: "+r.URL.Path, 404)
			}))
			defer ts.Close()

			f := &Franklin{
				client:    ts.Client(),
				baseURL:   ts.URL,
				gatewayID: "g",
			}

			gs, err := f.GridSettings(context.Background())
			require.NoError(t, err)
			assert.False(t, gs.GridChargeBatteries)
			assert.True(t, gs.GridExportSolar)
			assert.False(t, gs.GridExportBatteries)
		})

		t.Run("NoExport", func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/hes-gateway/terminal/tou/getPowerControlSetting" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"gridFeedMaxFlag": 3, "gridMaxFlag": 1},
					})
					return
				}
				http.Error(w, "not found: "+r.URL.Path, 404)
			}))
			defer ts.Close()

			f := &Franklin{
				client:    ts.Client(),
				baseURL:   ts.URL,
				gatewayID: "g",
			}

			gs, err := f.GridSettings(context.Background())
			require.NoError(t, err)
			assert.False(t, gs.GridChargeBatteries)
			assert.False(t, gs.GridExportSolar)
			assert.False(t, gs.GridExportBatteries)
		})
	})

	t.Run("SaveFranklinTOUSchedule", func(t *testing.T) {
		t.Run("Empty Schedule Error", func(t *testing.T) {
			f := &Franklin{}
			err := f.saveFranklinTOUSchedule(context.Background(), nil, franklinTOUTemplateResponse{})
			require.Error(t, err)
			assert.Equal(t, "empty schedule", err.Error())

			err2 := f.saveFranklinTOUSchedule(context.Background(), &types.TOUSchedule{}, franklinTOUTemplateResponse{})
			require.Error(t, err2)
			assert.Equal(t, "empty schedule", err2.Error())
		})

		t.Run("Accepts Provided Template", func(t *testing.T) {
			var saveDispatchPayload map[string]any
			var getDetailCalled bool

			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/hes-gateway/terminal/tou/getTouDispatchDetail" {
					getDetailCalled = true
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{}})
					return
				}
				if r.URL.Path == "/hes-gateway/terminal/tou/saveTouDispatch" {
					_ = json.NewDecoder(r.Body).Decode(&saveDispatchPayload)
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{}})
					return
				}
				http.Error(w, "not found: "+r.URL.Path, 404)
			}))
			defer ts.Close()

			f := &Franklin{
				client:    ts.Client(),
				baseURL:   ts.URL,
				gatewayID: "g123",
			}

			sched := &types.TOUSchedule{
				Periods: []types.TOUPeriod{
					{
						StartHour:     0,
						StartMinute:   0,
						EndHour:       14,
						EndMinute:     0,
						ImportDollars: 0.15,
						ExportDollars: 0.05,
						BatteryMode:   types.BatteryModeLoad,
						SolarMode:     types.SolarModeAny,
						Peak:          false,
					},
					{
						StartHour:     14,
						StartMinute:   0,
						EndHour:       20,
						EndMinute:     0,
						ImportDollars: 0.45,
						ExportDollars: 0.40,
						BatteryMode:   types.BatteryModeExport,
						SolarMode:     types.SolarModeExport,
						Peak:          true,
					},
					{
						StartHour:     20,
						StartMinute:   0,
						EndHour:       24,
						EndMinute:     0,
						ImportDollars: 0.15,
						ExportDollars: 0.05,
						BatteryMode:   types.BatteryModeLoad,
						SolarMode:     types.SolarModeAny,
						Peak:          false,
					},
				},
			}

			tplRes := franklinTOUTemplateResponse{
				Template: franklinTOUTemplate{
					CountryID:  5,
					ProvinceID: 42,
				},
			}

			err := f.saveFranklinTOUSchedule(context.Background(), sched, tplRes)
			require.NoError(t, err)
			assert.False(t, getDetailCalled, "getTouDispatchDetail should NOT be called when template is provided")
			require.NotNil(t, saveDispatchPayload)
			tplMap := saveDispatchPayload["template"].(map[string]any)
			assert.Equal(t, float64(5), tplMap["countryId"])
			assert.Equal(t, float64(42), tplMap["provinceId"])
		})

		t.Run("Default Location When Missing", func(t *testing.T) {
			var saveDispatchPayload map[string]any

			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/hes-gateway/terminal/tou/saveTouDispatch" {
					_ = json.NewDecoder(r.Body).Decode(&saveDispatchPayload)
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{}})
					return
				}
				http.Error(w, "not found: "+r.URL.Path, 404)
			}))
			defer ts.Close()

			f := &Franklin{
				client:    ts.Client(),
				baseURL:   ts.URL,
				gatewayID: "g123",
			}

			sched := &types.TOUSchedule{
				Periods: []types.TOUPeriod{
					{
						StartHour:     0,
						StartMinute:   0,
						EndHour:       24,
						EndMinute:     0,
						ImportDollars: 0.15,
						ExportDollars: 0.05,
						BatteryMode:   types.BatteryModeLoad,
						SolarMode:     types.SolarModeAny,
						Peak:          false,
					},
				},
			}

			err := f.saveFranklinTOUSchedule(context.Background(), sched, franklinTOUTemplateResponse{})
			require.NoError(t, err)
			require.NotNil(t, saveDispatchPayload)
			tplMap := saveDispatchPayload["template"].(map[string]any)
			// Defaults to US (2) and California (39) when missing from template
			assert.Equal(t, float64(2), tplMap["countryId"])
			assert.Equal(t, float64(39), tplMap["provinceId"])
		})
	})

	t.Run("SetModes Skips TOU Schedule Update When Changing SOC And Matches DayTypeVo Tier Rates", func(t *testing.T) {
		var saveDispatchCalls int
		var getDetailCalls int
		var updateSocCalls int
		var sleptDurations []time.Duration
		var seqMu sync.Mutex
		var callSequence []string
		recordCall := func(step string) {
			seqMu.Lock()
			callSequence = append(callSequence, step)
			seqMu.Unlock()
		}
		currentReserveSOC := 20.0

		sched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 5, EndMinute: 0, ImportDollars: 0.055, ExportDollars: 0.032, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				{StartHour: 5, StartMinute: 0, EndHour: 8, EndMinute: 0, ImportDollars: 0.068, ExportDollars: 0.045, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				{StartHour: 8, StartMinute: 0, EndHour: 18, EndMinute: 0, ImportDollars: 0.057, ExportDollars: 0.034, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				{StartHour: 18, StartMinute: 0, EndHour: 20, EndMinute: 0, ImportDollars: 0.105, ExportDollars: 0.082, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: true},
				{StartHour: 20, StartMinute: 0, EndHour: 22, EndMinute: 0, ImportDollars: 0.085, ExportDollars: 0.062, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				{StartHour: 22, StartMinute: 0, EndHour: 24, EndMinute: 0, ImportDollars: 0.063, ExportDollars: 0.040, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
			},
		}

		savedDayType := buildFranklinDayTypeVo(sched)

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/hes-gateway/terminal/initialize/appUserOrInstallerLogin":
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
			case "/hes-gateway/terminal/getDeviceCompositeInfo":
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": true,
						"runtimeData": map[string]any{
							"soc":       35.0,
							"timestamp": time.Now().Unix(),
							"mode":      22222,
						},
					},
				})
			case "/hes-gateway/terminal/tou/getGatewayTouListV2":
				list := []map[string]any{
					{"id": 11111, "workMode": 1, "name": "RateRudder Dynamic Schedule", "soc": 20.0, "editSocFlag": true},
					{"id": 22222, "workMode": 2, "name": "Self-Consumption", "soc": currentReserveSOC, "editSocFlag": true},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 22222},
				})
			case "/hes-gateway/terminal/tou/getPowerControlSetting":
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 2, "gridFeedMaxFlag": 2},
				})
			case "/hes-gateway/terminal/tou/getTouDispatchDetail":
				getDetailCalls++
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"template": map[string]any{
							"countryId":       2,
							"provinceId":      39,
							"electricCompany": "RateRudder",
							"tariffName":      "RateRudder Dynamic Schedule",
						},
						"strategyList": []franklinTOUStrategy{
							{
								SeasonName:    "All Year",
								Month:         "1,2,3,4,5,6,7,8,9,10,11,12",
								DayTypeVoList: []franklinDayTypeVo{savedDayType},
							},
						},
					},
				})
			case "/hes-gateway/terminal/tou/saveTouDispatch":
				saveDispatchCalls++
				recordCall("saveTouDispatch")
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
			case "/hes-gateway/terminal/tou/updateSocV2":
				updateSocCalls++
				recordCall("updateSocV2")
				require.NoError(t, r.ParseForm())
				if r.Form.Get("soc") == "100" {
					currentReserveSOC = 100.0
				} else if r.Form.Get("soc") == "20" {
					currentReserveSOC = 20.0
				}
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
			case "/hes-gateway/terminal/tou/updateTouModeV2":
				recordCall("updateTouModeV2")
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
			default:
				http.Error(w, "not found: "+r.URL.Path, 404)
			}
		}))
		defer ts.Close()

		f := &Franklin{
			client:           ts.Client(),
			baseURL:          ts.URL,
			username:         "u",
			md5Password:      "p",
			gatewayID:        "g",
			touDispatchDelay: 25 * time.Millisecond,
			sleepFunc: func(ctx context.Context, d time.Duration) error {
				sleptDurations = append(sleptDurations, d)
				recordCall("sleep")
				return nil
			},
		}
		require.NoError(t, f.ApplySettings(context.Background(), types.Settings{
			ManageTOUSchedules:  true,
			GridChargeBatteries: true,
			MinBatterySOC:       20,
		}))

		// 1. Start charging (BatteryModeChargeAny, reserve SOC 20 -> 100):
		// Must call updateSocV2 and skip getTouDispatchDetail / saveTouDispatch.
		changed, err := f.SetModes(context.Background(), types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{
			Schedule: sched,
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, 1, updateSocCalls)
		assert.Equal(t, 0, getDetailCalls, "should not fetch TOU template when updating reserve SOC for self-consumption charging")
		assert.Equal(t, 0, saveDispatchCalls, "should not save TOU dispatch when starting self-consumption charging")

		// 2. Continue charging (BatteryModeChargeAny, reserve SOC already 100) with matching schedule:
		// Checks TOU template, matches dayTypeVo tier rates, and skips saveTouDispatch.
		changed, err = f.SetModes(context.Background(), types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{
			Schedule: sched,
		})
		require.NoError(t, err)
		assert.False(t, changed)
		assert.Equal(t, 1, updateSocCalls)
		assert.Equal(t, 1, getDetailCalls, "should check TOU template in steady-state charging when SOC is not changing")
		assert.Equal(t, 0, saveDispatchCalls, "should skip saveTouDispatch when dayTypeVo tier rates match")

		// 3. Continue charging (BatteryModeChargeAny, reserve SOC already 100) when schedule changes:
		// Updates TOU schedule via saveTouDispatch since mode and SOC are not changing.
		updatedSched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 17, EndMinute: 0, ImportDollars: 0.055, ExportDollars: 0.032, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				{StartHour: 17, StartMinute: 0, EndHour: 21, EndMinute: 0, ImportDollars: 0.250, ExportDollars: 0.180, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 21, StartMinute: 0, EndHour: 24, EndMinute: 0, ImportDollars: 0.055, ExportDollars: 0.032, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
			},
		}
		changed, err = f.SetModes(context.Background(), types.BatteryModeChargeAny, types.SolarModeAny, types.ModesOptions{
			Schedule: updatedSched,
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, 1, updateSocCalls)
		assert.Equal(t, 2, getDetailCalls)
		assert.Equal(t, 1, saveDispatchCalls, "should update TOU dispatch during steady-state charging when schedule changes")
		savedDayType = buildFranklinDayTypeVo(updatedSched)

		// 4. Finish charging and return to Load (BatteryModeLoad, reserve SOC 100 -> 20):
		// Must call updateSocV2 to lower reserve SOC without calling saveTouDispatch in the same cycle.
		changed, err = f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeAny, types.ModesOptions{
			Schedule: updatedSched,
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, 2, updateSocCalls)
		assert.Equal(t, 2, getDetailCalls, "should not fetch TOU template when lowering reserve SOC after charging")
		assert.Equal(t, 1, saveDispatchCalls, "should not save TOU dispatch when lowering reserve SOC after charging")

		// 5. Transition to export (SolarModeExport) when schedule changes:
		// Saves new TOU schedule and waits touDispatchDelay before calling updateTouModeV2.
		assert.Empty(t, sleptDurations, "should not wait touDispatchDelay when mode/SOC did not follow saveTouDispatch")
		seqMu.Lock()
		callSequence = nil
		seqMu.Unlock()
		exportSched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 17, EndMinute: 0, ImportDollars: 0.055, ExportDollars: 0.032, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
				{StartHour: 17, StartMinute: 0, EndHour: 21, EndMinute: 0, ImportDollars: 0.250, ExportDollars: 0.180, BatteryMode: types.BatteryModeExport, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 21, StartMinute: 0, EndHour: 24, EndMinute: 0, ImportDollars: 0.055, ExportDollars: 0.032, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny},
			},
		}
		changed, err = f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeExport, types.ModesOptions{
			Schedule: exportSched,
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, 2, saveDispatchCalls)
		assert.Equal(t, []time.Duration{f.touDispatchDelay}, sleptDurations, "should wait touDispatchDelay after saving TOU schedule before switching mode")
		seqMu.Lock()
		gotSeq := append([]string(nil), callSequence...)
		seqMu.Unlock()
		assert.Equal(t, []string{"saveTouDispatch", "sleep", "updateTouModeV2"}, gotSeq, "should wait touDispatchDelay strictly between saveTouDispatch and updateTouModeV2")

		// Verify default sleep helper honors both timer completion and context cancellation.
		defaultFranklin := &Franklin{}
		require.NoError(t, defaultFranklin.sleep(context.Background(), time.Millisecond))
		cancelCtx, cancel := context.WithCancel(context.Background())
		cancel()
		assert.ErrorIs(t, defaultFranklin.sleep(cancelCtx, time.Second), context.Canceled)
	})

	t.Run("SetModes Stores Export Dispatches And Keeps NonExport On SelfConsumption", func(t *testing.T) {
		var saveDispatchCalls int
		var savedPayload map[string]any
		var currentStrategies []franklinTOUStrategy

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/hes-gateway/terminal/initialize/appUserOrInstallerLogin":
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"token": "mock-tok"}})
			case "/hes-gateway/terminal/getDeviceCompositeInfo":
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid": true,
						"runtimeData": map[string]any{
							"soc":       60.0,
							"timestamp": time.Now().Unix(),
							"mode":      11111,
						},
					},
				})
			case "/hes-gateway/terminal/tou/getGatewayTouListV2":
				list := []map[string]any{
					{"id": 11111, "workMode": 1, "name": "RateRudder Dynamic Schedule", "soc": 20.0, "editSocFlag": true},
					{"id": 22222, "workMode": 2, "name": "Self-Consumption", "soc": 20.0, "editSocFlag": true},
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": list, "currendId": 11111},
				})
			case "/hes-gateway/terminal/tou/getPowerControlSetting":
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"gridMaxFlag": 2, "gridFeedMaxFlag": 2},
				})
			case "/hes-gateway/terminal/tou/getTouDispatchDetail":
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"template": map[string]any{
							"countryId":       2,
							"provinceId":      39,
							"electricCompany": "RateRudder",
							"tariffName":      "RateRudder Dynamic Schedule",
						},
						"strategyList": currentStrategies,
					},
				})
			case "/hes-gateway/terminal/tou/saveTouDispatch":
				saveDispatchCalls++
				require.NoError(t, json.NewDecoder(r.Body).Decode(&savedPayload))
				rawStrategies, err := json.Marshal(savedPayload["strategyList"])
				require.NoError(t, err)
				require.NoError(t, json.Unmarshal(rawStrategies, &currentStrategies))
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
			case "/hes-gateway/terminal/tou/updateSocV2":
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
			case "/hes-gateway/terminal/tou/updateTouModeV2":
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true})
			default:
				http.Error(w, "not found: "+r.URL.Path, 404)
			}
		}))
		defer ts.Close()

		f := &Franklin{
			client:      ts.Client(),
			baseURL:     ts.URL,
			username:    "u",
			md5Password: "p",
			gatewayID:   "g",
		}
		require.NoError(t, f.ApplySettings(context.Background(), types.Settings{
			ManageTOUSchedules:  true,
			GridChargeBatteries: true,
			GridExportSolar:     true,
			GridExportBatteries: true,
			MinBatterySOC:       20,
		}))

		// Schedule containing non-export ChargeAny and Standby periods as well as
		// all three export variants for the rest of the day:
		// - 00:00-04:00: ChargeAny + SolarModeAny -> self-consumption dispatch (6)
		// - 04:00-12:00: Standby + SolarModeAny -> self-consumption dispatch (6)
		// - 12:00-15:00: Load + SolarModeExport -> aPower to home / solar export dispatch (1)
		// - 15:00-16:00: Standby + SolarModeExport -> aPower on standby dispatch (2)
		// - 16:00-19:00: Load + SolarModeAny -> self-consumption dispatch (6)
		// - 19:00-21:00: BatteryModeExport + SolarModeExport -> aPower to home & grid dispatch (7)
		// - 21:00-24:00: Load + SolarModeAny -> self-consumption dispatch (6)
		sched := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 4, EndMinute: 0, ImportDollars: 0.05, ExportDollars: 0.02, BatteryMode: types.BatteryModeChargeAny, SolarMode: types.SolarModeAny, Peak: false},
				{StartHour: 4, StartMinute: 0, EndHour: 12, EndMinute: 0, ImportDollars: 0.05, ExportDollars: 0.02, BatteryMode: types.BatteryModeStandby, SolarMode: types.SolarModeAny, Peak: false},
				{StartHour: 12, StartMinute: 0, EndHour: 15, EndMinute: 0, ImportDollars: 0.25, ExportDollars: 0.15, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 15, StartMinute: 0, EndHour: 16, EndMinute: 0, ImportDollars: 0.25, ExportDollars: 0.15, BatteryMode: types.BatteryModeStandby, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 16, StartMinute: 0, EndHour: 19, EndMinute: 0, ImportDollars: 0.05, ExportDollars: 0.02, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
				{StartHour: 19, StartMinute: 0, EndHour: 21, EndMinute: 0, ImportDollars: 0.35, ExportDollars: 0.25, BatteryMode: types.BatteryModeExport, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 21, StartMinute: 0, EndHour: 24, EndMinute: 0, ImportDollars: 0.05, ExportDollars: 0.02, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
			},
		}

		changed, err := f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeExport, types.ModesOptions{
			Schedule: sched,
		})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, 1, saveDispatchCalls)

		strategyList := savedPayload["strategyList"].([]any)
		dayType := strategyList[0].(map[string]any)["dayTypeVoList"].([]any)[0].(map[string]any)
		detailVoList := dayType["detailVoList"].([]any)
		if assert.Len(t, detailVoList, 6) {
			assert.Equal(t, "00:00", detailVoList[0].(map[string]any)["startHourTime"])
			assert.Equal(t, "12:00", detailVoList[0].(map[string]any)["endHourTime"])
			assert.EqualValues(t, franklinDispatchSelfConsumption, detailVoList[0].(map[string]any)["dispatchId"], "00:00-12:00 adjacent non-export ChargeAny and Standby with same waveType should merge on self-consumption dispatch (6)")
			assert.EqualValues(t, franklinDispatchAPowerToHome, detailVoList[1].(map[string]any)["dispatchId"], "12:00-15:00 SolarModeExport should use dispatch 1")
			assert.EqualValues(t, franklinDispatchAPowerOnStandby, detailVoList[2].(map[string]any)["dispatchId"], "15:00-16:00 Standby+SolarModeExport should use dispatch 2")
			assert.EqualValues(t, franklinDispatchSelfConsumption, detailVoList[3].(map[string]any)["dispatchId"], "16:00-19:00 non-export Load should use dispatch 6")
			assert.EqualValues(t, franklinDispatchAPowerToHomeAndGrid, detailVoList[4].(map[string]any)["dispatchId"], "19:00-21:00 future BatteryModeExport should use dispatch 7")
			assert.EqualValues(t, franklinDispatchSelfConsumption, detailVoList[5].(map[string]any)["dispatchId"], "21:00-24:00 non-export Load should use dispatch 6")
		}

		// Calling SetModes again during the peak period with the same schedule must match and skip saveTouDispatch
		changed, err = f.SetModes(context.Background(), types.BatteryModeLoad, types.SolarModeExport, types.ModesOptions{
			Schedule: sched,
		})
		require.NoError(t, err)
		assert.False(t, changed)
		assert.Equal(t, 1, saveDispatchCalls, "should not re-save TOU schedule when schedule already matches")

		// During the 12:00-15:00 export period (e.g. at 13:20) where the active period start
		// has advanced to 13:20 (because tomorrow 04:00-13:20 is non-export) and non-export
		// periods have sub-splits or different ComEd tier rates, isFranklinScheduleMatch
		// must treat the schedule as matching.
		schedAt1320 := &types.TOUSchedule{
			Periods: []types.TOUPeriod{
				{StartHour: 0, StartMinute: 0, EndHour: 4, EndMinute: 0, ImportDollars: 0.04, ExportDollars: 0.01, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
				{StartHour: 4, StartMinute: 0, EndHour: 8, EndMinute: 0, ImportDollars: 0.08, ExportDollars: 0.04, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
				{StartHour: 8, StartMinute: 0, EndHour: 13, EndMinute: 20, ImportDollars: 0.14, ExportDollars: 0.08, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
				{StartHour: 13, StartMinute: 20, EndHour: 15, EndMinute: 0, ImportDollars: 0.25, ExportDollars: 0.15, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 15, StartMinute: 0, EndHour: 16, EndMinute: 0, ImportDollars: 0.25, ExportDollars: 0.15, BatteryMode: types.BatteryModeStandby, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 16, StartMinute: 0, EndHour: 19, EndMinute: 0, ImportDollars: 0.09, ExportDollars: 0.05, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
				{StartHour: 19, StartMinute: 0, EndHour: 21, EndMinute: 0, ImportDollars: 0.35, ExportDollars: 0.25, BatteryMode: types.BatteryModeExport, SolarMode: types.SolarModeExport, Peak: true},
				{StartHour: 21, StartMinute: 0, EndHour: 24, EndMinute: 0, ImportDollars: 0.05, ExportDollars: 0.02, BatteryMode: types.BatteryModeLoad, SolarMode: types.SolarModeAny, Peak: false},
			},
		}
		assert.True(t, isFranklinScheduleMatch(currentStrategies, schedAt1320, time.Date(2026, 10, 16, 13, 20, 0, 0, time.UTC)))
	})

	t.Run("TTL Cache Wrappers Hit Expiry And Force Refresh", func(t *testing.T) {
		var runtimeHits, deviceHits, powerCapHits int
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/hes-gateway/terminal/getDeviceCompositeInfo":
				runtimeHits++
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid":       true,
						"runtimeData": map[string]any{"soc": float64(runtimeHits * 10), "timestamp": time.Now().Unix()},
					},
				})
			case "/hes-gateway/terminal/getDeviceInfoV2":
				deviceHits++
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"zoneInfo": "America/Chicago",
						"totalCap": float64(deviceHits) * 13.5,
					},
				})
			case "/hes-gateway/common/getPowerCapConfigList":
				powerCapHits++
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  []map[string]any{{"peHwVersion": powerCapHits, "ratedCap": 13500}},
				})
			default:
				http.Error(w, "not found", http.StatusNotFound)
			}
		}))
		defer ts.Close()

		f := &Franklin{
			client:    ts.Client(),
			baseURL:   ts.URL,
			tokenStr:  "tok",
			gatewayID: "gw-test",
		}
		ctx := context.Background()

		// 1. RuntimeData cache hit, force refresh, and expiry
		rd1, err := f.getRuntimeDataWithCache(ctx, false)
		require.NoError(t, err)
		assert.Equal(t, 10.0, rd1.RuntimeData.SOC)
		rd2, err := f.getRuntimeDataWithCache(ctx, false)
		require.NoError(t, err)
		assert.Equal(t, 10.0, rd2.RuntimeData.SOC)
		assert.Equal(t, 1, runtimeHits)
		rd3, err := f.getRuntimeDataWithCache(ctx, true)
		require.NoError(t, err)
		assert.Equal(t, 20.0, rd3.RuntimeData.SOC)
		assert.Equal(t, 2, runtimeHits)
		f.runtimeDataExpiry = time.Now().Add(-time.Second)
		rd4, err := f.getRuntimeDataWithCache(ctx, false)
		require.NoError(t, err)
		assert.Equal(t, 30.0, rd4.RuntimeData.SOC)
		assert.Equal(t, 3, runtimeHits)

		// 2. DeviceInfo cache hit, force refresh, and expiry
		di1, err := f.getDeviceInfoWithCache(ctx, false)
		require.NoError(t, err)
		assert.Equal(t, 13.5, di1.TotalBatteryCapacityKWH)
		di2, err := f.getDeviceInfoWithCache(ctx, false)
		require.NoError(t, err)
		assert.Equal(t, 13.5, di2.TotalBatteryCapacityKWH)
		assert.Equal(t, 1, deviceHits)
		di3, err := f.getDeviceInfoWithCache(ctx, true)
		require.NoError(t, err)
		assert.Equal(t, 27.0, di3.TotalBatteryCapacityKWH)
		assert.Equal(t, 2, deviceHits)

		// 3. PowerCapacityConfig 24h cache hit and expiry
		pc1, err := f.getPowerCapacityConfigWithCache(ctx)
		require.NoError(t, err)
		require.Len(t, pc1, 1)
		assert.Equal(t, 1, powerCapHits)
		_, err = f.getPowerCapacityConfigWithCache(ctx)
		require.NoError(t, err)
		assert.Equal(t, 1, powerCapHits)
		f.powerCapConfigExpiry = time.Now().Add(-time.Second)
		_, err = f.getPowerCapacityConfigWithCache(ctx)
		require.NoError(t, err)
		assert.Equal(t, 2, powerCapHits)
	})

	t.Run("Authenticate Caches Composite Info And Fails On Operation Without Permission", func(t *testing.T) {
		var compositeHits int
		var denyComposite bool
		var expireCompositeTokenOnce bool

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/hes-gateway/terminal/initialize/appUserOrInstallerLogin":
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"token": "mock-refreshed-tok"},
				})
			case "/hes-gateway/terminal/getDeviceInfoV2":
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"totalCap": 27.2, "zoneInfo": "UTC"},
				})
			case "/hes-gateway/terminal/getDeviceCompositeInfo":
				compositeHits++
				if expireCompositeTokenOnce && r.Header.Get("logintoken") == "stale-tok" {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    401,
						"success": false,
						"message": "invalid token!",
					})
					return
				}
				if denyComposite {
					json.NewEncoder(w).Encode(map[string]any{
						"code":    403,
						"success": false,
						"message": "Operation without permission",
					})
					return
				}
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result": map[string]any{
						"valid":       true,
						"runtimeData": map[string]any{"soc": 64.0, "mode": 2},
					},
				})
			case "/hes-gateway/common/getPowerCapConfigList":
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": []map[string]any{}})
			case "/hes-gateway/terminal/tou/getPowerControlSetting":
				json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"gridMaxFlag": 1, "gridFeedMaxFlag": 1}})
			case "/hes-gateway/terminal/tou/getGatewayTouListV2":
				json.NewEncoder(w).Encode(map[string]any{
					"code":    200,
					"success": true,
					"result":  map[string]any{"list": []map[string]any{{"id": 2, "workMode": 2}}, "currendId": 2},
				})
			default:
				http.Error(w, "not found: "+r.URL.Path, http.StatusNotFound)
			}
		}))
		defer ts.Close()

		var logBuf bytes.Buffer
		ctx := log.With(context.Background(), slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelError})))

		f := &Franklin{client: ts.Client(), baseURL: ts.URL}
		creds := types.Credentials{
			Franklin: &types.FranklinCredentials{
				Username:    "user@example.com",
				MD5Password: "passhash", //nolint:staticcheck // verify legacy MD5Password compatibility
				GatewayID:   "gw1",
				Token:       "valid-tok",
			},
		}

		// 1. Authenticate populates runtime composite cache so immediate GetStatus reuses it
		_, changed, err := f.Authenticate(ctx, creds)
		require.NoError(t, err)
		assert.False(t, changed)
		assert.Equal(t, 1, compositeHits)

		status, err := f.GetStatus(ctx)
		require.NoError(t, err)
		assert.Equal(t, 64.0, status.BatterySOC)
		assert.Equal(t, 1, compositeHits, "GetStatus should reuse cached composite runtime data from Authenticate")

		// 2. Operation without permission on getDeviceCompositeInfo (after refreshing expired token) fails Authenticate with ErrUnauthorized
		denyComposite = true
		expireCompositeTokenOnce = true
		creds.Franklin.Token = "stale-tok"
		f2 := &Franklin{client: ts.Client(), baseURL: ts.URL}
		_, _, err = f2.Authenticate(ctx, creds)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrUnauthorized)
		assert.NotErrorIs(t, err, ErrAccountLocked)
		assert.Empty(t, logBuf.String(), "permission rejection must not emit ERROR logs")
	})

	t.Run("Permanent Auth And Lockout Classification With Zero Error Logs", func(t *testing.T) {
		loginCode := 400
		loginMsg := "Incorrect password, you still have 1 chances to enter."
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/hes-gateway/terminal/initialize/appUserOrInstallerLogin":
				json.NewEncoder(w).Encode(map[string]any{
					"code":    loginCode,
					"success": false,
					"message": loginMsg,
				})
			case "/hes-gateway/terminal/tou/updateSocV2":
				json.NewEncoder(w).Encode(map[string]any{
					"code":    403,
					"success": false,
					"message": "Operation without permission",
				})
			default:
				http.Error(w, "not found", http.StatusNotFound)
			}
		}))
		defer ts.Close()

		var logBuf bytes.Buffer
		ctx := log.With(context.Background(), slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelError})))

		f := &Franklin{client: ts.Client(), baseURL: ts.URL, gatewayID: "gw1", tokenStr: "tok"}
		creds := types.Credentials{
			Franklin: &types.FranklinCredentials{
				Username:    "user@example.com",
				MD5Password: "badhash", //nolint:staticcheck // verify legacy MD5Password compatibility
				GatewayID:   "gw1",
			},
		}

		// 1. Wrong password ("Incorrect password, you still have 1 chances to enter.") wraps ErrUnauthorized (not ErrAccountLocked)
		_, _, err := f.Authenticate(ctx, creds)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrUnauthorized)
		assert.NotErrorIs(t, err, ErrAccountLocked)

		// 2. Account or password error (" Account or password error!") wraps ErrUnauthorized (not ErrAccountLocked)
		loginMsg = " Account or password error!"
		_, _, err = f.Authenticate(ctx, creds)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrUnauthorized)
		assert.NotErrorIs(t, err, ErrAccountLocked)

		// 3. Locked password wraps both ErrAccountLocked and ErrUnauthorized
		loginMsg = "The password is locked"
		_, _, err = f.Authenticate(ctx, creds)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrUnauthorized)
		assert.ErrorIs(t, err, ErrAccountLocked)

		// 4. JSON code 429 without "429" in message is detected as rate limit and does NOT wrap ErrUnauthorized
		loginCode = http.StatusTooManyRequests
		loginMsg = "Rate limit exceeded"
		_, _, err = f.Authenticate(ctx, creds)
		require.Error(t, err)
		assert.True(t, isFranklinRateLimit(err))
		assert.NotErrorIs(t, err, ErrUnauthorized)

		// 5. SetModes helper permission rejection wraps ErrUnauthorized with zero ERROR logs
		socErr := f.postFranklinSOCUpdate(ctx, franklinMode{WorkMode: franklinWorkModeSelfConsumption}, 20)
		require.Error(t, socErr)
		assert.ErrorIs(t, socErr, ErrUnauthorized)
		assert.Empty(t, logBuf.String(), "permanent credential, lockout, and permission errors must emit zero ERROR logs")
	})

	t.Run("GetEnergyHistory Filters EndDay And Emits Warn Logs", func(t *testing.T) {
		t.Run("Filters Out Lookahead Day Beyond EndDay While Preserving EndDay 2300 Bucket", func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/hes-gateway/terminal/getDeviceInfoV2":
					json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"zoneInfo": "UTC"}})
				case "/api-energy/power/getFhpPowerByDay":
					dayTime := r.URL.Query().Get("dayTime")
					dayParsed, err := time.Parse("2006-01-02", dayTime)
					require.NoError(t, err)
					nextDay := dayParsed.AddDate(0, 0, 1).Format("2006-01-02")
					// Return points across the entire day including 00:05 and next-day 00:00 boundary
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result": map[string]any{
							"deviceTimeArray":     []string{dayTime + " 00:00:00", dayTime + " 00:05:00", dayTime + " 23:55:00", nextDay + " 00:00:00"},
							"socArray":            []float64{50.0, 52.0, 60.0, 62.0},
							"powerSolarHomeArray": []float64{12.0, 12.0, 12.0, 12.0},
							"powerFhpHomeArray":   []float64{0.0, 0.0, 0.0, 0.0},
							"powerSolarGirdArray": []float64{0.0, 0.0, 0.0, 0.0},
							"powerSolarFhpArray":  []float64{0.0, 0.0, 0.0, 0.0},
							"powerGirdFhpArray":   []float64{0.0, 0.0, 0.0, 0.0},
							"powerGirdHomeArray":  []float64{0.0, 0.0, 0.0, 0.0},
							"powerFhpGirdArray":   []float64{0.0, 0.0, 0.0, 0.0},
						},
					})
				default:
					http.Error(w, "not found", http.StatusNotFound)
				}
			}))
			defer ts.Close()

			f := &Franklin{
				client:    ts.Client(),
				baseURL:   ts.URL,
				gatewayID: "gw-1",
				tokenStr:  "mock-valid-tok",
			}

			start := time.Date(2026, 7, 6, 0, 0, 0, 0, time.UTC)
			end := time.Date(2026, 7, 10, 23, 0, 0, 0, time.UTC)
			stats, err := f.GetEnergyHistory(context.Background(), start, end)
			require.NoError(t, err)

			if assert.Len(t, stats, 5, "lookahead day 2026-07-11 must not leak into 5-day window output") {
				assert.Equal(t, time.Date(2026, 7, 6, 0, 0, 0, 0, time.UTC), stats[0].TSDayStart)
				lastDay := stats[4]
				assert.Equal(t, time.Date(2026, 7, 10, 0, 0, 0, 0, time.UTC), lastDay.TSDayStart)
				if assert.NotEmpty(t, lastDay.Hourly) {
					lastHour := lastDay.Hourly[len(lastDay.Hourly)-1]
					assert.Equal(t, time.Date(2026, 7, 10, 23, 0, 0, 0, time.UTC), lastHour.TSHourStart)
					assert.Equal(t, 62.0, lastHour.MaxBatterySOC, "next-day 00:00:00 sample must still complete endDay 23:00 hour")
				}
			}
		})

		t.Run("Upstream HTTP 502 503 And JSON Decode Failures Emit Warn And Zero Error Logs", func(t *testing.T) {
			respStatus := http.StatusBadGateway
			respBody := "<html>502 Bad Gateway</html>"

			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/hes-gateway/terminal/getDeviceInfoV2" {
					json.NewEncoder(w).Encode(map[string]any{"code": 200, "success": true, "result": map[string]any{"zoneInfo": "UTC"}})
					return
				}
				w.WriteHeader(respStatus)
				w.Write([]byte(respBody))
			}))
			defer ts.Close()

			var logBuf bytes.Buffer
			warnCtx := log.With(context.Background(), slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))

			f := &Franklin{
				client:    ts.Client(),
				baseURL:   ts.URL,
				gatewayID: "gw-1",
				tokenStr:  "mock-valid-tok",
			}
			start := time.Date(2026, 7, 6, 0, 0, 0, 0, time.UTC)
			end := time.Date(2026, 7, 6, 23, 0, 0, 0, time.UTC)

			_, err := f.GetEnergyHistory(warnCtx, start, end)
			require.Error(t, err)

			respStatus = http.StatusServiceUnavailable
			respBody = `{"error":"service unavailable"}`
			_, err = f.GetEnergyHistory(warnCtx, start, end)
			require.Error(t, err)

			respStatus = http.StatusOK
			respBody = `{"code":200,"success":true,"result":{truncated`
			_, err = f.GetEnergyHistory(warnCtx, start, end)
			require.Error(t, err)

			respStatus = http.StatusOK
			respBody = `{"code":200,"success":true,"result":"not-an-object"}`
			_, err = f.GetEnergyHistory(warnCtx, start, end)
			require.Error(t, err)

			respStatus = http.StatusOK
			respBody = `{"code":500,"success":false}`
			_, err = f.GetEnergyHistory(warnCtx, start, end)
			require.Error(t, err)

			lines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
			require.NotEmpty(t, lines)
			for _, line := range lines {
				assert.Contains(t, line, `"level":"WARN"`)
				assert.NotContains(t, line, `"level":"ERROR"`)
			}
			assert.Contains(t, logBuf.String(), "failed to get energy points for day")
			assert.Contains(t, logBuf.String(), "failed to decode franklin response")
			assert.Contains(t, logBuf.String(), "failed to decode franklin result")
			assert.Contains(t, logBuf.String(), "franklin api unknown error")
		})
	})

	t.Run("HTTP Auth Status Invalid Token Sentinels And Provision Log Guard", func(t *testing.T) {
		t.Run("FranklinAPIError Invalid Token Wraps ErrUnauthorized Even With 500 Code", func(t *testing.T) {
			err500 := &FranklinAPIError{Code: 500, Message: "Invalid token"}
			assert.ErrorIs(t, err500, ErrUnauthorized)
			assert.NotErrorIs(t, err500, ErrAccountLocked)

			err401 := &FranklinAPIError{Code: 401, Message: "invalid token!"}
			assert.ErrorIs(t, err401, ErrUnauthorized)

			errGenuine500 := &FranklinAPIError{Code: 500, Message: "Internal server error"}
			assert.NotErrorIs(t, errGenuine500, ErrUnauthorized)
		})

		t.Run("doRequest Wraps HTTP 401 And 403 With ErrUnauthorized", func(t *testing.T) {
			respStatus := http.StatusUnauthorized
			respBody := ""
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(respStatus)
				if respBody != "" {
					w.Write([]byte(respBody))
				}
			}))
			defer ts.Close()

			f := &Franklin{client: ts.Client(), baseURL: ts.URL, gatewayID: "gw1", tokenStr: "mock-tok"}

			_, err := f.GetStatus(context.Background())
			require.ErrorIs(t, err, ErrUnauthorized)
			assert.ErrorContains(t, err, "unexpected franklin status code 401")

			respStatus = http.StatusForbidden
			respBody = "forbidden gateway"
			_, err = f.GetStatus(context.Background())
			require.ErrorIs(t, err, ErrUnauthorized)
			assert.ErrorContains(t, err, "unexpected franklin status code 403: forbidden gateway")

			respStatus = http.StatusBadGateway
			respBody = "upstream error"
			_, err = f.GetStatus(context.Background())
			require.Error(t, err)
			assert.NotErrorIs(t, err, ErrUnauthorized)
		})

		t.Run("Authenticate Refreshes First Invalid Token 500 And Wraps PostRetry Failure", func(t *testing.T) {
			var loginCalls int
			rejectNewToken := false
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/hes-gateway/terminal/initialize/appUserOrInstallerLogin":
					loginCalls++
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"token": "mock-refreshed-tok"},
					})
				case "/hes-gateway/terminal/getDeviceInfoV2":
					tok := r.Header.Get("logintoken")
					if tok == "mock-stale-tok" || (rejectNewToken && tok == "mock-refreshed-tok") {
						json.NewEncoder(w).Encode(map[string]any{
							"code":    500,
							"success": false,
							"message": "Invalid token",
						})
						return
					}
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result":  map[string]any{"totalCap": 27.2, "zoneInfo": "UTC"},
					})
				case "/hes-gateway/terminal/getDeviceCompositeInfo":
					json.NewEncoder(w).Encode(map[string]any{
						"code":    200,
						"success": true,
						"result": map[string]any{
							"valid":       true,
							"runtimeData": map[string]any{"soc": 55.0, "mode": 2},
						},
					})
				default:
					http.Error(w, "not found", http.StatusNotFound)
				}
			}))
			defer ts.Close()

			f := &Franklin{client: ts.Client(), baseURL: ts.URL}
			creds := types.Credentials{
				Franklin: &types.FranklinCredentials{
					Username:  "test@example.com",
					Password:  "mock-password",
					GatewayID: "gw1",
					Token:     "mock-stale-tok",
				},
			}

			// First-time code:500 "Invalid token" refreshes token once and succeeds
			updated, changed, err := f.Authenticate(context.Background(), creds)
			require.NoError(t, err)
			assert.True(t, changed)
			assert.Equal(t, 1, loginCalls)
			assert.Equal(t, "mock-refreshed-tok", updated.Franklin.Token)

			// Post-retry "Invalid token" fails with ErrUnauthorized
			rejectNewToken = true
			f2 := &Franklin{client: ts.Client(), baseURL: ts.URL}
			_, _, err = f2.Authenticate(context.Background(), creds)
			require.ErrorIs(t, err, ErrUnauthorized)
			assert.Equal(t, 2, loginCalls)
		})

		t.Run("ProvisionMissingTOUMode Suppresses Refetch Failure Log On Invalid Token And HTTP 401", func(t *testing.T) {
			refetchModeErr := "invalid_token"
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/hes-gateway/terminal/tou/getGatewayTouListV2":
					switch refetchModeErr {
					case "invalid_token":
						json.NewEncoder(w).Encode(map[string]any{
							"code":    500,
							"success": false,
							"message": "Invalid token",
						})
					case "http_401":
						w.WriteHeader(http.StatusUnauthorized)
					case "server_500":
						w.WriteHeader(http.StatusInternalServerError)
						w.Write([]byte("internal error"))
					}
				default:
					http.Error(w, "not found", http.StatusNotFound)
				}
			}))
			defer ts.Close()

			var logBuf bytes.Buffer
			warnCtx := log.With(context.Background(), slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))

			f := &Franklin{client: ts.Client(), baseURL: ts.URL, gatewayID: "gw1", tokenStr: "mock-tok"}
			var modes availableModes
			var plan franklinModePlan

			// 1. Mid-poll Invalid token (code 500) returns ErrUnauthorized and suppresses refetch failure log
			err := f.provisionMissingTOUMode(warnCtx, franklinDeviceCompositeInfoResult{}, &modes, &plan)
			require.ErrorIs(t, err, ErrUnauthorized)
			assert.NotContains(t, logBuf.String(), "failed to re-fetch available modes after saving tou dispatch")
			assert.NotContains(t, logBuf.String(), `"level":"ERROR"`)

			// 2. HTTP 401 returns ErrUnauthorized and suppresses refetch failure log
			logBuf.Reset()
			refetchModeErr = "http_401"
			err = f.provisionMissingTOUMode(warnCtx, franklinDeviceCompositeInfoResult{}, &modes, &plan)
			require.ErrorIs(t, err, ErrUnauthorized)
			assert.NotContains(t, logBuf.String(), "failed to re-fetch available modes after saving tou dispatch")
			assert.NotContains(t, logBuf.String(), `"level":"ERROR"`)

			// 3. Genuine 500 logs WARN refetch failure (and zero ERROR logs)
			logBuf.Reset()
			refetchModeErr = "server_500"
			err = f.provisionMissingTOUMode(warnCtx, franklinDeviceCompositeInfoResult{}, &modes, &plan)
			require.Error(t, err)
			assert.NotErrorIs(t, err, ErrUnauthorized)
			assert.Contains(t, logBuf.String(), "failed to re-fetch available modes after saving tou dispatch")
			assert.NotContains(t, logBuf.String(), `"level":"ERROR"`)
		})
	})
}
