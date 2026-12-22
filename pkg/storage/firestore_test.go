package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/raterudder/raterudder/pkg/feats"
	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func ctxWithCapturedWarnLogger(buf *bytes.Buffer) context.Context {
	logger := slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	return log.With(context.Background(), logger)
}

func TestFirestoreProvider(t *testing.T) {
	// Check if emulator is running or configured
	// We assume it is running on localhost:8087 as per task
	t.Setenv("FIRESTORE_EMULATOR_HOST", "127.0.0.1:8087")

	// Use a test project ID
	projectID := "test-project-id"

	// Use a random database for isolation
	randDB := fmt.Sprintf("test-db-%d", time.Now().UnixNano())
	f := &FirestoreProvider{
		projectID: projectID,
		database:  randDB,
	}

	ctx := context.Background()
	require.NoError(t, f.Init(ctx))
	defer func() { _ = f.Close() }()
	require.NoError(t, f.Ping(ctx))

	t.Run("Validate", func(t *testing.T) {
		require.NoError(t, f.Validate())
	})

	t.Run("Settings", func(t *testing.T) {
		settings := types.Settings{
			DryRun:                              true,
			MinArbitrageDifferenceDollarsPerKWH: 1.2,
			MinBatterySOC:                       5.5,
		}
		// Pass version 1
		setUpdate1, err := f.SetSettings(ctx, "test-site", settings, 1, time.Time{})
		require.NoError(t, err)
		assert.False(t, setUpdate1.IsZero())

		gotSettings, version, updatedTime, err := f.GetSettings(ctx, "test-site")
		require.NoError(t, err)
		assert.Equal(t, 1, version)
		assert.False(t, updatedTime.IsZero())
		assert.Equal(t, settings.MinArbitrageDifferenceDollarsPerKWH, gotSettings.MinArbitrageDifferenceDollarsPerKWH)
		assert.Equal(t, settings.MinBatterySOC, gotSettings.MinBatterySOC)
		assert.Equal(t, settings.DryRun, gotSettings.DryRun)
	})

	t.Run("SettingsConflict", func(t *testing.T) {
		siteID := "conflict-site"
		settings := types.Settings{DryRun: true}
		initUpdate, err := f.SetSettings(ctx, siteID, settings, 1, time.Time{})
		require.NoError(t, err)
		assert.False(t, initUpdate.IsZero())

		gotSettings, version, updatedTime, err := f.GetSettings(ctx, siteID)
		require.NoError(t, err)

		// Successful update with matching updatedTime
		gotSettings.DryRun = false
		updatedTime2, err := f.SetSettings(ctx, siteID, gotSettings, version, updatedTime)
		require.NoError(t, err)
		assert.False(t, updatedTime2.IsZero())

		// Verify that the returned updatedTime2 matches doc.UpdateTime in Firestore exactly
		gotSettings2, _, docUpdateTime, err := f.GetSettings(ctx, siteID)
		require.NoError(t, err)
		assert.True(t, updatedTime2.Equal(docUpdateTime), "commitTime %v should equal doc.UpdateTime %v", updatedTime2, docUpdateTime)

		// And verify that using updatedTime2 in a subsequent write succeeds without conflict
		gotSettings2.DryRun = true
		updatedTime3, err := f.SetSettings(ctx, siteID, gotSettings2, version, updatedTime2)
		require.NoError(t, err)
		assert.False(t, updatedTime3.IsZero())

		// Conflicting update with stale updatedTime
		staleSettings := gotSettings
		staleSettings.DryRun = true
		_, err = f.SetSettings(ctx, siteID, staleSettings, version, updatedTime)
		assert.ErrorIs(t, err, ErrSettingsConflict)
	})

	t.Run("UpdateSettingsAtomicAndConcurrentWithNotifications", func(t *testing.T) {
		siteID := "atomic-rmw-site"

		// 1. UpdateSettings creates document when missing and sets top-level release and updateGroup fields
		created, ver, commitTime1, err := f.UpdateSettings(ctx, siteID, func(cur types.Settings, curVer int) (types.Settings, int, bool, error) {
			assert.Equal(t, 0, curVer)
			cur.Release = "production"
			cur.UpdateGroup = 4
			cur.ESS = "tesla"
			cur.MinBatterySOC = 15
			return cur, types.CurrentSettingsVersion, true, nil
		})
		require.NoError(t, err)
		assert.Equal(t, types.CurrentSettingsVersion, ver)
		assert.False(t, commitTime1.IsZero())
		assert.Equal(t, 15.0, created.MinBatterySOC)

		// Verify ListSitesSettings indexes top-level release and updateGroup written by UpdateSettings
		grouped, groupedVers, groupedTimes, err := f.ListSitesSettings(ctx, "production", []int{4})
		require.NoError(t, err)
		require.Contains(t, grouped, siteID)
		assert.Equal(t, types.CurrentSettingsVersion, groupedVers[siteID])
		assert.True(t, commitTime1.Equal(groupedTimes[siteID]))

		// 2. UpdateSettings with save=false is a no-op that preserves UpdateTime
		noopSettings, noopVer, noopTime, err := f.UpdateSettings(ctx, siteID, func(cur types.Settings, curVer int) (types.Settings, int, bool, error) {
			cur.MinBatterySOC = 99
			return cur, curVer, false, nil
		})
		require.NoError(t, err)
		assert.Equal(t, types.CurrentSettingsVersion, noopVer)
		assert.Equal(t, 15.0, noopSettings.MinBatterySOC)
		assert.True(t, commitTime1.Equal(noopTime))

		// 3. Concurrent UpdateSiteNotificationSettings and UpdateSettings persist every mutation without errors
		var logBuf bytes.Buffer
		errCtx := log.With(ctx, slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelError})))

		const numUsers = 5
		var wg sync.WaitGroup
		errCh := make(chan error, numUsers*2)

		for i := range numUsers {
			wg.Add(2)
			go func(idx int) {
				defer wg.Done()
				userID := fmt.Sprintf("member-%d@example.com", idx)
				errCh <- f.UpdateSiteNotificationSettings(errCtx, siteID, userID, types.UserNotificationSettings{
					MorningSummaryEnabled: true,
					MorningSummaryHour:    6 + (idx % 4),
					MorningSummaryFlavor:  "metrics_heavy",
				})
			}(i)
			go func(idx int) {
				defer wg.Done()
				_, _, _, uErr := f.UpdateSettings(errCtx, siteID, func(cur types.Settings, curVer int) (types.Settings, int, bool, error) {
					cur.ESSAuthStatus.ConsecutiveSetFailures++
					if idx == numUsers-1 {
						cur.EncryptedCredentials = []byte("rotated-tesla-cipher")
					}
					return cur, curVer, true, nil
				})
				errCh <- uErr
			}(i)
		}

		wg.Wait()
		close(errCh)
		for opErr := range errCh {
			require.NoError(t, opErr)
		}
		assert.Empty(t, logBuf.String(), "concurrent RMW updates must emit zero ERROR logs")

		finalSettings, finalVer, _, err := f.GetSettings(ctx, siteID)
		require.NoError(t, err)
		assert.Equal(t, types.CurrentSettingsVersion, finalVer)
		assert.Equal(t, numUsers, finalSettings.ESSAuthStatus.ConsecutiveSetFailures)
		assert.Equal(t, []byte("rotated-tesla-cipher"), finalSettings.EncryptedCredentials)
		require.Len(t, finalSettings.Notifications, numUsers)
		for i := range numUsers {
			userID := fmt.Sprintf("member-%d@example.com", i)
			assert.True(t, finalSettings.Notifications[userID].MorningSummaryEnabled)
			assert.Equal(t, 6+(i%4), finalSettings.Notifications[userID].MorningSummaryHour)
		}
	})

	t.Run("EmptySiteID", func(t *testing.T) {
		_, _, _, err := f.GetSettings(ctx, "")
		assert.ErrorContains(t, err, "siteID cannot be empty")
	})

	t.Run("Prices", func(t *testing.T) {
		now := time.Now().Truncate(time.Second).UTC() // Firestore timestamp precision (RFC3339 is seconds)
		p1 := types.Price{TSStart: now.Add(-1 * time.Hour), DollarsPerKWH: 0.10, Provider: "test"}
		p2 := types.Price{TSStart: now, DollarsPerKWH: 0.12, Provider: "test"}

		require.NoError(t, f.UpsertPrices(ctx, "test-site", []types.Price{p1}, 0))
		require.NoError(t, f.UpsertPrices(ctx, "test-site", []types.Price{p2}, 0))

		prices, err := f.GetPriceHistory(ctx, "test-site", now.Add(-2*time.Hour), now.Add(1*time.Minute))
		require.NoError(t, err)

		t.Run("UpsertMultipleBatches", func(t *testing.T) {

			var batchPrices []types.Price
			for i := 0; i < 5; i++ {
				batchPrices = append(batchPrices, types.Price{
					TSStart:       now.Add(time.Duration(i+1) * time.Hour),
					DollarsPerKWH: float64(i) * 0.1,
					Provider:      "batch-test",
				})
			}
			require.NoError(t, f.UpsertPrices(ctx, "test-site", batchPrices, 0))

			res, err := f.GetPriceHistory(ctx, "test-site", now.Add(1*time.Hour), now.Add(6*time.Hour))
			require.NoError(t, err)
			assert.Len(t, res, 5)
			for i := 0; i < 5; i++ {
				assert.Equal(t, float64(i)*0.1, res[i].DollarsPerKWH)
			}
		})

		// Note: We depend on emulator state. It might have data from previous runs if not cleared.
		// But we should find at least our 2 inserts.
		foundP1 := false
		foundP2 := false
		for _, p := range prices {
			if p.DollarsPerKWH == 0.10 && p.TSStart.Equal(p1.TSStart) {
				foundP1 = true
			}
			if p.DollarsPerKWH == 0.12 && p.TSStart.Equal(p2.TSStart) {
				foundP2 = true
			}
		}
		assert.True(t, foundP1, "did not find inserted p1")
		assert.True(t, foundP2, "did not find inserted p2")

		t.Run("UpsertOverwrite", func(t *testing.T) {
			p2Updated := types.Price{TSStart: p2.TSStart, DollarsPerKWH: 0.99, Provider: "test"}
			require.NoError(t, f.UpsertPrices(ctx, "test-site", []types.Price{p2Updated}, 0))

			pricesUpdated, err := f.GetPriceHistory(ctx, "test-site", now.Add(-2*time.Hour), now.Add(1*time.Minute))
			require.NoError(t, err)

			foundP2Updated := false
			for _, p := range pricesUpdated {
				if p.TSStart.Equal(p2.TSStart) {
					if p.DollarsPerKWH == 0.99 {
						foundP2Updated = true
					} else {
						assert.Fail(t, "expected updated price 0.99", "got %f", p.DollarsPerKWH)
					}
				}
			}
			assert.True(t, foundP2Updated, "did not find updated price p2")
		})

		t.Run("GetLatestPriceHistoryTime", func(t *testing.T) {
			// Insert a future price
			future := now.Add(24 * time.Hour)
			pFuture := types.Price{TSStart: future, DollarsPerKWH: 0.99, Provider: "test"}
			require.NoError(t, f.UpsertPrices(ctx, "test-site", []types.Price{pFuture}, 0))

			latestTime, version, err := f.GetLatestPriceHistoryTime(ctx, "test-site")
			require.NoError(t, err)
			assert.Equal(t, future, latestTime, "latest time should match the future timestamp we just inserted")
			assert.Equal(t, 0, version, "version should be 0 because we didn't set it explicitly on upsert in this test")
		})

		t.Run("CrossMonthRange", func(t *testing.T) {
			siteID := "cross-month-site"
			tMay := time.Date(2026, 5, 31, 23, 0, 0, 0, time.UTC)
			tJun := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
			tJul := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)

			pMay := types.Price{TSStart: tMay, DollarsPerKWH: 0.15, Provider: "test"}
			pJun := types.Price{TSStart: tJun, DollarsPerKWH: 0.25, Provider: "test"}
			pJul := types.Price{TSStart: tJul, DollarsPerKWH: 0.35, Provider: "test"}

			require.NoError(t, f.UpsertPrices(ctx, siteID, []types.Price{pMay, pJun, pJul}, 2))

			// Query range covering May and June, but stopping before July
			res, err := f.GetPriceHistory(ctx, siteID, tMay, tJun.Add(time.Hour))
			require.NoError(t, err)
			require.Len(t, res, 2)
			assert.Equal(t, tMay, res[0].TSStart)
			assert.Equal(t, 0.15, res[0].DollarsPerKWH)
			assert.Equal(t, tJun, res[1].TSStart)
			assert.Equal(t, 0.25, res[1].DollarsPerKWH)

			latestTime, ver, err := f.GetLatestPriceHistoryTime(ctx, siteID)
			require.NoError(t, err)
			assert.Equal(t, tJul, latestTime)
			assert.Equal(t, 2, ver)

			priceDoc, err := f.client.Collection("sites").Doc(siteID).Collection("monthly_prices").Doc("2026-06").Get(ctx)
			require.NoError(t, err)
			rawEarliest, err := priceDoc.DataAt("earliestDate")
			require.NoError(t, err)
			rawLatest, err := priceDoc.DataAt("latestDate")
			require.NoError(t, err)
			assert.Equal(t, tJun, rawEarliest.(time.Time).UTC())
			assert.Equal(t, tJun, rawLatest.(time.Time).UTC())
			_, err = priceDoc.DataAt("month")
			assert.Error(t, err)
		})
	})

	t.Run("Actions", func(t *testing.T) {
		now := time.Now().Truncate(time.Second).UTC()
		a1 := types.Action{
			Timestamp:    now,
			BatteryMode:  types.BatteryModeChargeAny,
			SolarMode:    types.SolarModeAny,
			Description:  "Charging test",
			CurrentPrice: &types.Price{DollarsPerKWH: 0.05, TSStart: now},
		}
		require.NoError(t, f.InsertAction(ctx, "test-site", a1))

		actions, err := f.GetActionHistory(ctx, "test-site", now.Add(-1*time.Minute), now.Add(1*time.Minute))
		require.NoError(t, err)

		foundA1 := false
		for _, a := range actions {
			if a.Description == "Charging test" && a.BatteryMode == types.BatteryModeChargeAny {
				foundA1 = true
			}
		}
		assert.True(t, foundA1, "did not find inserted action in history")

		t.Run("ActionRangeFiltering", func(t *testing.T) {
			a2 := types.Action{
				Timestamp:    now.Add(-2 * time.Hour),
				BatteryMode:  types.BatteryModeLoad,
				SolarMode:    types.SolarModeAny,
				Description:  "Old action outside range",
				CurrentPrice: &types.Price{DollarsPerKWH: 0.08, TSStart: now.Add(-2 * time.Hour)},
			}
			a3 := types.Action{
				Timestamp:    now.Add(10 * time.Second),
				BatteryMode:  types.BatteryModeChargeAny,
				SolarMode:    types.SolarModeAny,
				Description:  "Second action in range",
				CurrentPrice: &types.Price{DollarsPerKWH: 0.06, TSStart: now.Add(10 * time.Second)},
			}
			require.NoError(t, f.InsertAction(ctx, "test-site", a2))
			require.NoError(t, f.InsertAction(ctx, "test-site", a3))

			// Query should return a1 and a3, but not a2 (which is outside range)
			actionsFiltered, err := f.GetActionHistory(ctx, "test-site", now.Add(-1*time.Minute), now.Add(1*time.Minute))
			require.NoError(t, err)

			// Check that a2 (outside range) is not returned
			for _, a := range actionsFiltered {
				assert.NotEqual(t, "Old action outside range", a.Description, "action outside range should not be returned")
			}
			// Verify we found the actions we just inserted
			foundA1InFiltered := false
			foundA3InFiltered := false
			for _, a := range actionsFiltered {
				if a.Description == "Charging test" {
					foundA1InFiltered = true
				}
				if a.Description == "Second action in range" {
					foundA3InFiltered = true
				}
			}
			assert.True(t, foundA1InFiltered, "did not find a1 in filtered results")
			assert.True(t, foundA3InFiltered, "did not find a3 in filtered results")
		})

		t.Run("GetLatestAction", func(t *testing.T) {
			now := time.Now().Truncate(time.Second).UTC()
			a1 := types.Action{
				Timestamp:   now.Add(-1 * time.Hour),
				BatteryMode: types.BatteryModeChargeAny,
				Description: "Old action",
			}
			a2 := types.Action{
				Timestamp:   now,
				BatteryMode: types.BatteryModeLoad,
				Description: "New action",
			}
			require.NoError(t, f.InsertAction(ctx, "test-site-latest", a1))
			require.NoError(t, f.InsertAction(ctx, "test-site-latest", a2))

			latest, err := f.GetLatestAction(ctx, "test-site-latest")
			require.NoError(t, err)
			require.NotNil(t, latest)
			assert.Equal(t, "New action", latest.Description)

			// test empty
			empty, err := f.GetLatestAction(ctx, "test-site-empty")
			require.NoError(t, err)
			require.Nil(t, empty)
		})

		t.Run("ActionWithPlanStoredFormat", func(t *testing.T) {
			loc, err := time.LoadLocation("America/Chicago")
			require.NoError(t, err)
			now := time.Now().Truncate(time.Second).In(loc)
			act := types.Action{
				Timestamp:       now.UTC(),
				SystemTimestamp: now,
				BatteryMode:     types.BatteryModeLoad,
				SolarMode:       types.SolarModeAny,
				Reason:          types.ActionReasonArbitrageHoldExport,
				Description:     "Stored action with plan test",
				Plan: &types.Plan{
					TSCreated:          now.UTC(),
					HorizonHours:       24,
					TotalProjectedCost: 2.50,
					Periods: []types.PlanPeriod{
						{
							TSStart:       now,
							TSEnd:         now.Add(time.Hour),
							DurationHours: 1.0,
							ImportDollars: 0.20,
							ExportDollars: 0.05,
							BatteryMode:   types.BatteryModeLoad,
							SolarMode:     types.SolarModeAny,
							Reason:        types.ActionReasonArbitrageHoldExport,
							StartSOC:      80.0,
							EndSOC:        70.0,
							ReserveSOC:    20.0,
							LoadKWH:       1.2,
							SolarKWH:      0.5,
						},
					},
				},
			}
			require.NoError(t, f.InsertAction(ctx, "test-site-plan", act))

			// Verify GetLatestAction returns Action with compressed plan lazily loaded on demand
			latest, err := f.GetLatestAction(ctx, "test-site-plan")
			require.NoError(t, err)
			require.NotNil(t, latest)
			assert.Nil(t, latest.Plan)
			assert.True(t, latest.HasPlan())
			require.NoError(t, latest.LoadPlan())
			assert.Equal(t, act, *latest)

			// Verify direct Firestore document in daily_actions stores "planZstd" and "location" and NOT "plan", "periods", or "bucket"
			bucketID, _ := actionBucket(now.UTC())
			docRef := f.client.Collection("sites").Doc("test-site-plan").Collection("daily_actions").Doc(bucketID)
			snap, err := docRef.Get(ctx)
			require.NoError(t, err)
			rawEarliest, err := snap.DataAt("earliestDate")
			require.NoError(t, err)
			rawLatest, err := snap.DataAt("latestDate")
			require.NoError(t, err)
			assert.Equal(t, now.UTC(), rawEarliest.(time.Time).UTC())
			assert.Equal(t, now.UTC(), rawLatest.(time.Time).UTC())
			_, err = snap.DataAt("bucket")
			assert.Error(t, err)

			rawJSON, err := snap.DataAt("json")
			require.NoError(t, err)
			rawJSONStr, ok := rawJSON.(string)
			require.True(t, ok)
			assert.Contains(t, rawJSONStr, `"planZstd"`)
			assert.Contains(t, rawJSONStr, `"location":"America/Chicago"`)
			assert.NotContains(t, rawJSONStr, `"plan":`)
			assert.NotContains(t, rawJSONStr, `"periods":`)
			assert.NotContains(t, rawJSONStr, `"bucket":`)
		})

		t.Run("CrossBucketActionHistory", func(t *testing.T) {
			siteID := "test-site-cross-bucket-actions"
			loc, err := time.LoadLocation("America/Chicago")
			require.NoError(t, err)

			t1 := time.Date(2026, 10, 10, 10, 0, 0, 100, time.UTC)
			t2 := time.Date(2026, 10, 10, 22, 0, 0, 200, time.UTC)
			t3 := time.Date(2026, 10, 11, 8, 0, 0, 300, time.UTC)

			act1 := types.Action{
				Timestamp:       t1,
				SystemTimestamp: t1.In(loc),
				BatteryMode:     types.BatteryModeStandby,
				SolarMode:       types.SolarModeAny,
				Description:     "Morning bucket action",
			}
			act2 := types.Action{
				Timestamp:       t2,
				SystemTimestamp: t2.In(loc),
				BatteryMode:     types.BatteryModeLoad,
				SolarMode:       types.SolarModeAny,
				Description:     "Evening bucket action",
			}
			act3 := types.Action{
				Timestamp:       t3,
				SystemTimestamp: t3.In(loc),
				BatteryMode:     types.BatteryModeChargeAny,
				SolarMode:       types.SolarModeAny,
				Description:     "Next day bucket action",
			}

			require.NoError(t, f.InsertAction(ctx, siteID, act1))
			require.NoError(t, f.InsertAction(ctx, siteID, act2))
			require.NoError(t, f.InsertAction(ctx, siteID, act3))

			hist, err := f.GetActionHistory(ctx, siteID, t1.Add(-time.Minute), t3.Add(time.Minute))
			require.NoError(t, err)
			if assert.Len(t, hist, 3) {
				assert.Equal(t, "Morning bucket action", hist[0].Description)
				assert.Equal(t, "America/Chicago", hist[0].SystemTimestamp.Location().String())
				assert.Equal(t, "Evening bucket action", hist[1].Description)
				assert.Equal(t, "Next day bucket action", hist[2].Description)
			}

			latest, err := f.GetLatestAction(ctx, siteID)
			require.NoError(t, err)
			if assert.NotNil(t, latest) {
				assert.Equal(t, "Next day bucket action", latest.Description)
			}
		})

		t.Run("SubSecondActions", func(t *testing.T) {
			siteID := "test-site-subsecond-actions"
			tBase := time.Date(2026, 8, 15, 14, 20, 5, 0, time.UTC)
			tSub1 := tBase.Add(150 * time.Millisecond)
			tSub2 := tBase.Add(750 * time.Millisecond)

			act1 := types.Action{
				Timestamp:   tSub1,
				BatteryMode: types.BatteryModeChargeAny,
				SolarMode:   types.SolarModeAny,
				Description: "First sub-second action",
			}
			act2 := types.Action{
				Timestamp:   tSub2,
				BatteryMode: types.BatteryModeLoad,
				SolarMode:   types.SolarModeAny,
				Description: "Second sub-second action",
			}

			require.NoError(t, f.InsertAction(ctx, siteID, act1))
			require.NoError(t, f.InsertAction(ctx, siteID, act2))

			got, err := f.GetActionHistory(ctx, siteID, tBase, tBase.Add(time.Second))
			require.NoError(t, err)
			if assert.Len(t, got, 2) {
				assert.Equal(t, "First sub-second action", got[0].Description)
				assert.True(t, got[0].Timestamp.Equal(tSub1))
				assert.Equal(t, "Second sub-second action", got[1].Description)
				assert.True(t, got[1].Timestamp.Equal(tSub2))
			}

			latest, err := f.GetLatestAction(ctx, siteID)
			require.NoError(t, err)
			if assert.NotNil(t, latest) {
				assert.Equal(t, "Second sub-second action", latest.Description)
			}

			// Same exact nanosecond timestamp overwrites act1 without clobbering act2
			act1Updated := types.Action{
				Timestamp:   tSub1,
				BatteryMode: types.BatteryModeStandby,
				SolarMode:   types.SolarModeAny,
				Description: "First sub-second action updated",
			}
			require.NoError(t, f.InsertAction(ctx, siteID, act1Updated))

			gotAfterUpdate, err := f.GetActionHistory(ctx, siteID, tBase, tBase.Add(time.Second))
			require.NoError(t, err)
			if assert.Len(t, gotAfterUpdate, 2) {
				assert.Equal(t, "First sub-second action updated", gotAfterUpdate[0].Description)
				assert.Equal(t, types.BatteryModeStandby, gotAfterUpdate[0].BatteryMode)
				assert.Equal(t, "Second sub-second action", gotAfterUpdate[1].Description)
			}
		})
	})

	t.Run("EnergyHistory", func(t *testing.T) {
		now := time.Now().Truncate(24 * time.Hour).UTC() // Truncate to day since we now use DailyEnergyStats
		stats := types.DailyEnergyStats{
			TSDayStart: now,
			Hourly: []types.EnergyStats{
				{
					TSHourStart:       now.Add(10 * time.Hour),
					SolarKWH:          5.0,
					BatteryChargedKWH: 2.0,
				},
			},
		}
		require.NoError(t, f.UpsertEnergyHistories(ctx, "test-site", []types.DailyEnergyStats{stats}, types.CurrentEnergyStatsVersion))

		t.Run("UpsertMultipleDays", func(t *testing.T) {
			var batchStats []types.DailyEnergyStats
			for i := 1; i <= 5; i++ {
				day := now.Add(time.Duration(i*24) * time.Hour)
				batchStats = append(batchStats, types.DailyEnergyStats{
					TSDayStart: day,
					Hourly: []types.EnergyStats{
						{
							TSHourStart: day.Add(12 * time.Hour),
							SolarKWH:    float64(i) * 1.0,
						},
					},
				})
			}
			require.NoError(t, f.UpsertEnergyHistories(ctx, "test-site", batchStats, types.CurrentEnergyStatsVersion))

			res, err := f.GetEnergyHistory(ctx, "test-site", now.Add(24*time.Hour), now.Add(6*24*time.Hour))
			if assert.NoError(t, err) {
				assert.Len(t, res, 5)
				for i := 0; i < 5; i++ {
					assert.Equal(t, float64(i+1)*1.0, res[i].Hourly[0].SolarKWH)
				}
			}
		})

		t.Run("GetEnergyHistory", func(t *testing.T) {
			energyHistory, err := f.GetEnergyHistory(ctx, "test-site", now.Add(-1*time.Minute), now.Add(24*time.Hour))
			if assert.NoError(t, err) {
				foundS := false
				for _, s := range energyHistory {
					if len(s.Hourly) > 0 && s.Hourly[0].SolarKWH == 5.0 {
						foundS = true
					}
				}
				assert.True(t, foundS, "did not find inserted energy stats")
			}
		})

		t.Run("GetLatestEnergyHistoryTime", func(t *testing.T) {
			future := now.Add(10 * 24 * time.Hour)
			futureStats := types.DailyEnergyStats{
				TSDayStart: future,
				Hourly: []types.EnergyStats{
					{
						TSHourStart: future.Add(15 * time.Hour),
						SolarKWH:    1.0,
					},
				},
			}
			require.NoError(t, f.UpsertEnergyHistories(ctx, "test-site", []types.DailyEnergyStats{futureStats}, types.CurrentEnergyStatsVersion))

			latestTime, version, err := f.GetLatestEnergyHistoryTime(ctx, "test-site")
			if assert.NoError(t, err) {
				assert.Equal(t, future.Add(15*time.Hour), latestTime, "latest time should be the last recorded hour")
				assert.Equal(t, int(types.CurrentEnergyStatsVersion), version)
			}
		})

		t.Run("GetEnergyHistoryTimezoneShift", func(t *testing.T) {
			locChicago, err := time.LoadLocation("America/Chicago")
			require.NoError(t, err)
			locLA, err := time.LoadLocation("America/Los_Angeles")
			require.NoError(t, err)

			// Test case 1: Chicago timezone
			chicagoMidnight := time.Date(2024, 6, 22, 0, 0, 0, 0, locChicago)
			chicagoStartQuery := time.Date(2024, 6, 22, 16, 0, 0, 0, locChicago)

			statsChicago := types.DailyEnergyStats{
				TSDayStart: chicagoMidnight,
				Hourly: []types.EnergyStats{
					{
						TSHourStart: chicagoMidnight.Add(10 * time.Hour),
						SolarKWH:    10.0,
					},
				},
			}
			err = f.UpsertEnergyHistories(ctx, "test-site-chicago-eh-tz", []types.DailyEnergyStats{statsChicago}, types.CurrentEnergyStatsVersion)
			require.NoError(t, err)

			resChicago, err := f.GetEnergyHistory(ctx, "test-site-chicago-eh-tz", chicagoStartQuery, chicagoStartQuery.Add(24*time.Hour))
			require.NoError(t, err)
			assert.Len(t, resChicago, 1, "should retrieve energy history for Chicago when querying at 4pm")

			// Test case 2: Los Angeles timezone
			laMidnight := time.Date(2024, 6, 22, 0, 0, 0, 0, locLA)
			laStartQuery := time.Date(2024, 6, 22, 16, 0, 0, 0, locLA)

			statsLA := types.DailyEnergyStats{
				TSDayStart: laMidnight,
				Hourly: []types.EnergyStats{
					{
						TSHourStart: laMidnight.Add(10 * time.Hour),
						SolarKWH:    15.0,
					},
				},
			}
			err = f.UpsertEnergyHistories(ctx, "test-site-la-eh-tz", []types.DailyEnergyStats{statsLA}, types.CurrentEnergyStatsVersion)
			require.NoError(t, err)

			resLA, err := f.GetEnergyHistory(ctx, "test-site-la-eh-tz", laStartQuery, laStartQuery.Add(24*time.Hour))
			require.NoError(t, err)
			assert.Len(t, resLA, 1, "should retrieve energy history for LA when querying at 4pm")
		})

		t.Run("DSTFallBackContiguityAnd25HourLookback", func(t *testing.T) {
			locNY, err := time.LoadLocation("America/New_York")
			require.NoError(t, err)

			// 2026-11-01 is a 25-hour Fall-Back DST day in America/New_York (00:00 EDT to 00:00 EST next day).
			dstMidnight := time.Date(2026, 11, 1, 0, 0, 0, 0, locNY)
			var hourly []types.EnergyStats
			for h := 0; h < 25; h++ {
				// Simulate FranklinWH's 1-hour gap across the repeated 01:00 hour (h == 2, i.e., 01:00 EST skipped between 01:00 EDT and 02:00 EST)
				if h == 2 {
					continue
				}
				hourly = append(hourly, types.EnergyStats{
					TSHourStart: dstMidnight.Add(time.Duration(h) * time.Hour),
					HomeKWH:     1.0,
				})
			}
			require.Len(t, hourly, 24)

			statsDST := types.DailyEnergyStats{
				TSDayStart: dstMidnight,
				Hourly:     hourly,
			}
			err = f.UpsertEnergyHistories(ctx, "test-site-dst-eh", []types.DailyEnergyStats{statsDST}, types.CurrentEnergyStatsVersion)
			require.NoError(t, err)

			// Querying starting at 23:30 EST on 2026-11-01 is +24h30m after dstMidnight (00:00 EDT).
			// With -25h lookback, GetEnergyHistory must still find the 2026-11-01 document.
			lateStart := dstMidnight.Add(24*time.Hour + 30*time.Minute)
			resDST, err := f.GetEnergyHistory(ctx, "test-site-dst-eh", lateStart, lateStart.Add(time.Hour))
			require.NoError(t, err)
			if assert.Len(t, resDST, 1, "should retrieve 25-hour DST day document when querying at +24h30m") {
				assert.Len(t, resDST[0].Hourly, 24)
			}
		})
	})

	t.Run("Sites", func(t *testing.T) {
		t.Run("CreateSite", func(t *testing.T) {
			assert.ErrorContains(t, f.CreateSite(ctx, "", types.Site{}), "siteID cannot be empty")

			newSiteID := "create-site-conflict-test"
			initialSite := types.Site{
				ID:         newSiteID,
				InviteCode: "invite-initial",
				Permissions: []types.SitePermissions{
					{UserID: "creator@test.com"},
				},
			}
			require.NoError(t, f.CreateSite(ctx, newSiteID, initialSite))

			gotSite, err := f.GetSite(ctx, newSiteID)
			require.NoError(t, err)
			assert.Equal(t, "invite-initial", gotSite.InviteCode)
			if assert.Len(t, gotSite.Permissions, 1) {
				assert.Equal(t, "creator@test.com", gotSite.Permissions[0].UserID)
			}

			// Creating with an existing siteID must fail with AlreadyExists and preserve original data
			err = f.CreateSite(ctx, newSiteID, types.Site{
				ID:         newSiteID,
				InviteCode: "invite-overwrite",
			})
			require.Error(t, err)
			assert.Equal(t, codes.AlreadyExists, status.Code(errors.Unwrap(err)))

			gotAfterConflict, err := f.GetSite(ctx, newSiteID)
			require.NoError(t, err)
			assert.Equal(t, "invite-initial", gotAfterConflict.InviteCode)
		})

		// First, manually create a site via SetSettings so it exists
		site := types.Site{
			ID:         "test-site-crud",
			InviteCode: "invite123",
			Permissions: []types.SitePermissions{
				{UserID: "owner@test.com"},
			},
		}

		t.Run("UpdateSite", func(t *testing.T) {
			// UpdateSite uses MergeAll so it creates or updates
			require.NoError(t, f.UpdateSite(ctx, "test-site-crud", site))

			got, err := f.GetSite(ctx, "test-site-crud")
			require.NoError(t, err)
			assert.Equal(t, "invite123", got.InviteCode)
			assert.Len(t, got.Permissions, 1)
			assert.Equal(t, "owner@test.com", got.Permissions[0].UserID)
		})

		t.Run("UpdateSiteAddPermission", func(t *testing.T) {
			site.Permissions = append(site.Permissions, types.SitePermissions{UserID: "newuser@test.com"})
			require.NoError(t, f.UpdateSite(ctx, "test-site-crud", site))

			got, err := f.GetSite(ctx, "test-site-crud")
			require.NoError(t, err)
			assert.Len(t, got.Permissions, 2)
			assert.Equal(t, "newuser@test.com", got.Permissions[1].UserID)
		})

		t.Run("UpdateSiteRemovePermission", func(t *testing.T) {
			site.Permissions = []types.SitePermissions{{UserID: "owner@test.com"}}
			require.NoError(t, f.UpdateSite(ctx, "test-site-crud", site))

			got, err := f.GetSite(ctx, "test-site-crud")
			require.NoError(t, err)
			require.Len(t, got.Permissions, 1)
			assert.Equal(t, "owner@test.com", got.Permissions[0].UserID)
		})

		t.Run("AddSitePermission", func(t *testing.T) {
			require.Error(t, f.AddSitePermission(ctx, "", types.SitePermissions{UserID: "u@test.com"}))
			require.Error(t, f.AddSitePermission(ctx, "test-site-crud", types.SitePermissions{}))

			err := f.AddSitePermission(ctx, "nonexistent-site-perms", types.SitePermissions{UserID: "u@test.com"})
			require.ErrorIs(t, err, ErrSiteNotFound)
			_, getErr := f.GetSite(ctx, "nonexistent-site-perms")
			require.ErrorIs(t, getErr, ErrSiteNotFound)

			// Rotate InviteCode via UpdateSite before AddSitePermission to verify AddSitePermission preserves concurrent field updates
			site.InviteCode = "rotated-invite-456"
			require.NoError(t, f.UpdateSite(ctx, "test-site-crud", site))

			require.NoError(t, f.AddSitePermission(ctx, "test-site-crud", types.SitePermissions{UserID: "invited@test.com"}))
			// Adding an already-present user is an idempotent no-op
			require.NoError(t, f.AddSitePermission(ctx, "test-site-crud", types.SitePermissions{UserID: "invited@test.com"}))

			got, err := f.GetSite(ctx, "test-site-crud")
			require.NoError(t, err)
			assert.Equal(t, "rotated-invite-456", got.InviteCode)
			require.Len(t, got.Permissions, 2)
			assert.Equal(t, "owner@test.com", got.Permissions[0].UserID)
			assert.Equal(t, "invited@test.com", got.Permissions[1].UserID)
		})

		t.Run("AddSitePermissionConcurrent", func(t *testing.T) {
			concurrentSiteID := "test-site-concurrent-perms"
			initial := types.Site{
				ID:         concurrentSiteID,
				InviteCode: "invite-concurrent",
				Permissions: []types.SitePermissions{
					{UserID: "owner@test.com"},
				},
			}
			require.NoError(t, f.CreateSite(ctx, concurrentSiteID, initial))

			const joiners = 8
			var wg sync.WaitGroup
			errs := make([]error, joiners)
			for i := 0; i < joiners; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					errs[idx] = f.AddSitePermission(ctx, concurrentSiteID, types.SitePermissions{
						UserID: fmt.Sprintf("joiner-%d@test.com", idx),
					})
				}(i)
			}
			wg.Wait()

			for i, err := range errs {
				require.NoError(t, err, "joiner %d AddSitePermission failed", i)
			}

			got, err := f.GetSite(ctx, concurrentSiteID)
			require.NoError(t, err)
			assert.Equal(t, "invite-concurrent", got.InviteCode)
			if assert.Len(t, got.Permissions, 1+joiners) {
				gotUsers := make([]string, len(got.Permissions))
				for i, p := range got.Permissions {
					gotUsers[i] = p.UserID
				}
				assert.Contains(t, gotUsers, "owner@test.com")
				for i := 0; i < joiners; i++ {
					assert.Contains(t, gotUsers, fmt.Sprintf("joiner-%d@test.com", i))
				}
			}
		})

		t.Run("ListSites", func(t *testing.T) {
			// Create another site to ensure we have at least 2
			site2 := types.Site{ID: "site2"}
			require.NoError(t, f.UpdateSite(ctx, "site2", site2))

			sites, err := f.ListSites(ctx)
			require.NoError(t, err)

			// We expect at least test-site-crud and site2
			foundTestSite := false
			foundSite2 := false
			for _, s := range sites {
				if s.ID == "test-site-crud" {
					foundTestSite = true
				}
				if s.ID == "site2" {
					foundSite2 = true
				}
			}
			assert.True(t, foundTestSite, "ListSites did not return test-site-crud")
			assert.True(t, foundSite2, "ListSites did not return site2")
		})

		t.Run("ListSitesSettings", func(t *testing.T) {
			// Set settings with specific UpdateGroup and Release values
			set1 := types.Settings{UpdateGroup: 3, Release: "production"}
			set2 := types.Settings{UpdateGroup: 7, Release: "staging"}
			set3 := types.Settings{UpdateGroup: 0, Release: "production"}

			_, err := f.SetSettings(ctx, "site-group-3", set1, 1, time.Time{})
			require.NoError(t, err)
			_, err = f.SetSettings(ctx, "site-group-7", set2, 1, time.Time{})
			require.NoError(t, err)
			_, err = f.SetSettings(ctx, "site-group-0", set3, 1, time.Time{})
			require.NoError(t, err)

			// Query with empty release and nil updateGroup: should return all
			allSettings, allVersions, allTimes, err := f.ListSitesSettings(ctx, "", nil)
			require.NoError(t, err)
			assert.Contains(t, allSettings, "site-group-3")
			assert.Contains(t, allSettings, "site-group-7")
			assert.Contains(t, allSettings, "site-group-0")
			assert.False(t, allTimes["site-group-3"].IsZero())
			assert.Equal(t, 3, allSettings["site-group-3"].UpdateGroup)
			assert.Equal(t, 7, allSettings["site-group-7"].UpdateGroup)
			assert.Equal(t, 0, allSettings["site-group-0"].UpdateGroup)
			assert.Equal(t, 1, allVersions["site-group-3"])

			// Query with release "staging": should only return site-group-7
			stagingSettings, _, _, err := f.ListSitesSettings(ctx, "staging", nil)
			require.NoError(t, err)
			assert.NotContains(t, stagingSettings, "site-group-3")
			assert.Contains(t, stagingSettings, "site-group-7")
			assert.NotContains(t, stagingSettings, "site-group-0")

			// Query with release "production" and updateGroup [3, 4]: should only return site-group-3
			prodGroupSettings, _, _, err := f.ListSitesSettings(ctx, "production", []int{3, 4})
			require.NoError(t, err)
			assert.Contains(t, prodGroupSettings, "site-group-3")
			assert.NotContains(t, prodGroupSettings, "site-group-7")
			assert.NotContains(t, prodGroupSettings, "site-group-0")

			// Query with empty release and [3, 4] updateGroup: should error
			filteredSettings, filteredVersions, filteredTimes, err := f.ListSitesSettings(ctx, "", []int{3, 4})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "release cannot be empty")
			assert.Nil(t, filteredSettings)
			assert.Nil(t, filteredVersions)
			assert.Nil(t, filteredTimes)
		})

		t.Run("DeleteSite", func(t *testing.T) {
			siteID := "delete-site-test"
			site := types.Site{
				ID:         siteID,
				InviteCode: "invite-del",
			}
			require.NoError(t, f.UpdateSite(ctx, siteID, site))

			// Create some settings (subcollection config)
			_, err := f.SetSettings(ctx, siteID, types.Settings{UpdateGroup: 5}, 1, time.Time{})
			require.NoError(t, err)

			// Verify site exists
			gotSite, err := f.GetSite(ctx, siteID)
			require.NoError(t, err)
			assert.Equal(t, siteID, gotSite.ID)

			// Delete site
			require.NoError(t, f.DeleteSite(ctx, siteID))

			// Verify site document is deleted
			_, err = f.GetSite(ctx, siteID)
			assert.ErrorContains(t, err, "site not found")

			// Verify config/settings is deleted
			_, ver, _, err := f.GetSettings(ctx, siteID)
			require.NoError(t, err)
			assert.Equal(t, 0, ver)
		})
	})

	t.Run("ESSMockState", func(t *testing.T) {
		assert.ErrorContains(t, f.UpdateESSMockState(ctx, "", types.ESSMockState{}), "siteID cannot be empty")
		_, err := f.GetESSMockState(ctx, "")
		assert.ErrorContains(t, err, "siteID cannot be empty")

		missingState, err := f.GetESSMockState(ctx, "mock-ess-nonexistent")
		require.NoError(t, err)
		assert.Equal(t, types.ESSMockState{}, missingState)

		siteID := "mock-ess-site"
		ts := time.Date(2026, 8, 12, 14, 0, 0, 0, time.UTC)
		initialState := types.ESSMockState{
			Timestamp:   ts,
			BatterySOC:  67.5,
			BatteryMode: types.BatteryModeChargeAny,
			SolarMode:   types.SolarModeAny,
			ChargeToSOC: 90,
			MinimumSOC:  20,
			DailyHistory: map[string]types.EnergyStats{
				"2026-08-12": {
					TSHourStart: ts,
					SolarKWH:    4.5,
					HomeKWH:     1.2,
				},
			},
		}
		require.NoError(t, f.UpdateESSMockState(ctx, siteID, initialState))

		gotState, err := f.GetESSMockState(ctx, siteID)
		require.NoError(t, err)
		assert.Equal(t, initialState, gotState)

		updatedState := initialState
		updatedState.BatterySOC = 82.0
		updatedState.BatteryMode = types.BatteryModeLoad
		require.NoError(t, f.UpdateESSMockState(ctx, siteID, updatedState))

		gotUpdated, err := f.GetESSMockState(ctx, siteID)
		require.NoError(t, err)
		assert.Equal(t, 82.0, gotUpdated.BatterySOC)
		assert.Equal(t, types.BatteryModeLoad, gotUpdated.BatteryMode)
	})

	t.Run("Users", func(t *testing.T) {
		t.Run("CreateUser", func(t *testing.T) {
			user := types.User{
				ID:    "newuser@test.com",
				Email: "newuser@test.com",
				Sites: []types.UserSite{
					{
						ID: "site1",
					},
				},
			}
			require.NoError(t, f.CreateUser(ctx, user))

			got, err := f.GetUser(ctx, "newuser@test.com")
			require.NoError(t, err)
			assert.Equal(t, "newuser@test.com", got.ID)
			assert.Equal(t, "newuser@test.com", got.Email)
			assert.Equal(t, []types.UserSite{{ID: "site1"}}, got.Sites)
		})

		t.Run("CreateUserDuplicate", func(t *testing.T) {
			user := types.User{
				ID:    "newuser@test.com",
				Email: "newuser@test.com",
				Sites: []types.UserSite{
					{
						ID: "site1",
					},
				},
			}
			// Create uses Firestore's Create which should fail on duplicates
			err := f.CreateUser(ctx, user)
			assert.Error(t, err)
		})

		t.Run("UpdateUser", func(t *testing.T) {
			user := types.User{
				ID:    "newuser@test.com",
				Email: "newuser@test.com",
				Sites: []types.UserSite{
					{
						ID: "site1",
					},
					{
						ID: "site2",
					},
				},
			}
			require.NoError(t, f.UpdateUser(ctx, user))

			got, err := f.GetUser(ctx, "newuser@test.com")
			require.NoError(t, err)
			assert.Equal(t, []types.UserSite{{ID: "site1"}, {ID: "site2"}}, got.Sites)
		})

		t.Run("GetUserNotFound", func(t *testing.T) {
			_, err := f.GetUser(ctx, "nonexistent@test.com")
			assert.ErrorContains(t, err, "user not found")
		})

		t.Run("DeleteUser", func(t *testing.T) {
			userID := "delete-me@test.com"
			user := types.User{
				ID:    userID,
				Email: userID,
			}
			require.NoError(t, f.CreateUser(ctx, user))

			// Verify user exists
			_, err := f.GetUser(ctx, userID)
			require.NoError(t, err)

			// Delete user
			require.NoError(t, f.DeleteUser(ctx, userID))

			// Verify user no longer exists
			_, err = f.GetUser(ctx, userID)
			assert.ErrorContains(t, err, "user not found")
		})

		t.Run("ListUsers", func(t *testing.T) {
			users, err := f.ListUsers(ctx)
			require.NoError(t, err)

			// We should find the "newuser@test.com" we created earlier
			found := false
			for _, u := range users {
				if u.ID == "newuser@test.com" {
					found = true
					break
				}
			}
			assert.True(t, found, "ListUsers should return newuser@test.com")
		})
	})

	t.Run("AdminSettings", func(t *testing.T) {
		t.Run("GetAdminSettingsDefault", func(t *testing.T) {
			// Clean up settings if they exist to test default
			_, _ = f.client.Collection("admin").Doc("settings").Delete(ctx)

			settings, err := f.GetAdminSettings(ctx)
			require.NoError(t, err)
			assert.NotNil(t, settings.Aliases)
			assert.Empty(t, settings.Aliases)
		})

		t.Run("UpdateAndGetAdminSettings", func(t *testing.T) {
			settings := types.AdminSettings{
				Aliases: map[string]string{
					"site1": "alias1",
					"site2": "alias2",
				},
			}
			err := f.UpdateAdminSettings(ctx, settings)
			require.NoError(t, err)

			got, err := f.GetAdminSettings(ctx)
			require.NoError(t, err)
			assert.Equal(t, "alias1", got.Aliases["site1"])
			assert.Equal(t, "alias2", got.Aliases["site2"])
		})
	})

	t.Run("FeatureConfig", func(t *testing.T) {
		t.Run("EmptyReleaseError", func(t *testing.T) {
			_, _, err := f.GetFeatureConfig(ctx, "")
			assert.ErrorContains(t, err, "release cannot be empty")

			_, err = f.SetFeatureConfig(ctx, "", feats.Config{}, time.Time{})
			assert.ErrorContains(t, err, "release cannot be empty")
		})

		t.Run("GetFeatureConfigNotFound", func(t *testing.T) {
			_, _ = f.client.Collection("features").Doc("staging").Delete(ctx)

			cfg, updatedAt, err := f.GetFeatureConfig(ctx, "staging")
			require.NoError(t, err)
			assert.Empty(t, cfg.Features)
			assert.True(t, updatedAt.IsZero())
		})

		t.Run("SetAndGetFeatureConfig", func(t *testing.T) {
			want := feats.Config{
				Features: map[string][]feats.Criteria{
					"solarModelV2": {
						{
							SiteIDs:     []string{"site-1", "site-2"},
							SitePercent: 20,
							Value:       true,
						},
					},
				},
			}

			updatedAt1, err := f.SetFeatureConfig(ctx, "production", want, time.Time{})
			require.NoError(t, err)
			assert.False(t, updatedAt1.IsZero())

			got, gotUpdatedAt, err := f.GetFeatureConfig(ctx, "production")
			require.NoError(t, err)
			assert.Equal(t, want, got)
			assert.True(t, updatedAt1.Equal(gotUpdatedAt))

			// Successful update with matching updatedAt
			want2 := feats.Config{
				Features: map[string][]feats.Criteria{
					"solarModelV2": {
						{
							SitePercent: 50,
							Value:       true,
						},
					},
				},
			}
			updatedAt2, err := f.SetFeatureConfig(ctx, "production", want2, gotUpdatedAt)
			require.NoError(t, err)
			assert.False(t, updatedAt2.IsZero())

			got2, gotUpdatedAt2, err := f.GetFeatureConfig(ctx, "production")
			require.NoError(t, err)
			assert.Equal(t, want2, got2)
			assert.True(t, updatedAt2.Equal(gotUpdatedAt2))

			// Conflicting update with stale updatedAt1
			_, err = f.SetFeatureConfig(ctx, "production", want, updatedAt1)
			assert.ErrorIs(t, err, ErrFeatureConfigConflict)
		})
	})

	t.Run("Feedback", func(t *testing.T) {
		provider := f

		// Insert feedbacks
		fb1 := types.Feedback{
			ID:        "2023-10-27T10:00:00Z_site1",
			SiteID:    "site1",
			UserID:    "user1",
			Sentiment: "happy",
			Comment:   "Great job!",
			Timestamp: time.Date(2023, 10, 27, 10, 0, 0, 0, time.UTC),
		}
		fb2 := types.Feedback{
			ID:        "2023-10-27T11:00:00Z_site1",
			SiteID:    "site1",
			UserID:    "user2",
			Sentiment: "sad",
			Comment:   "Needs work.",
			Timestamp: time.Date(2023, 10, 27, 11, 0, 0, 0, time.UTC),
		}
		fb3 := types.Feedback{
			ID:        "2023-10-27T12:00:00Z_site1",
			SiteID:    "site1",
			UserID:    "user3",
			Sentiment: "neutral",
			Comment:   "It's okay.",
			Timestamp: time.Date(2023, 10, 27, 12, 0, 0, 0, time.UTC),
		}

		err := provider.InsertFeedback(ctx, fb1)
		require.NoError(t, err)
		err = provider.InsertFeedback(ctx, fb2)
		require.NoError(t, err)
		err = provider.InsertFeedback(ctx, fb3)
		require.NoError(t, err)

		// List feedback
		fbs, err := provider.ListFeedback(ctx, 2, "")
		require.NoError(t, err)
		require.Len(t, fbs, 2)
		assert.Equal(t, fb3.ID, fbs[0].ID) // Descending order
		assert.Equal(t, fb2.ID, fbs[1].ID)

		// List with pagination
		fbs2, err := provider.ListFeedback(ctx, 2, fb2.ID)
		require.NoError(t, err)
		require.Len(t, fbs2, 1)
		assert.Equal(t, fb1.ID, fbs2[0].ID)
	})

	t.Run("Weather", func(t *testing.T) {
		siteID := "test-site-weather"

		t.Run("Upsert and Get Single", func(t *testing.T) {
			start := time.Now().Truncate(24 * time.Hour).UTC()
			w := types.Weather{
				TSDayStart:   start,
				TimeLocation: "America/Los_Angeles",
				Latitude:     34.0,
				Longitude:    -118.0,
				ForecastHours: []types.HourlyWeather{
					{
						TSHourStart: start.Add(1 * time.Hour),
						GHI:         150.5,
					},
				},
			}

			err := f.UpsertWeather(ctx, siteID, []types.Weather{w}, types.CurrentWeatherVersion)
			require.NoError(t, err)

			results, err := f.GetWeather(ctx, siteID, start, start.Add(24*time.Hour))
			require.NoError(t, err)
			require.Len(t, results, 1)
			assert.Equal(t, w.Latitude, results[0].Latitude)
			assert.Equal(t, w.Longitude, results[0].Longitude)
			assert.Equal(t, w.TimeLocation, results[0].TimeLocation)
			assert.Len(t, results[0].ForecastHours, 1)
			assert.Equal(t, 150.5, results[0].ForecastHours[0].GHI)
		})

		t.Run("Upsert and Get Batch", func(t *testing.T) {
			var weathers []types.Weather
			// Ensure time is not nicely truncated to UTC day boundaries to test truncation bug
			timeLoc, err := time.LoadLocation("America/New_York")
			require.NoError(t, err)
			localStart := time.Date(2024, 1, 1, 0, 0, 0, 0, timeLoc)
			start := localStart.UTC() // This will be 2024-01-01T05:00:00Z
			end := localStart.Add(48 * time.Hour).Add(6 * time.Hour).UTC()

			// generate 3 days
			for i := 0; i < 3; i++ {
				day := start.Add(time.Duration(i*24) * time.Hour)
				weathers = append(weathers, types.Weather{
					TSDayStart:   day,
					TimeLocation: "America/New_York",
					Latitude:     34.0,
					Longitude:    -118.0,
					ForecastHours: []types.HourlyWeather{
						{
							TSHourStart: day.Add(12 * time.Hour),
							GHI:         800.0,
						},
					},
				})
			}

			err = f.UpsertWeather(ctx, siteID, weathers, types.CurrentWeatherVersion)
			require.NoError(t, err)

			// Get all 3 days
			results, err := f.GetWeather(ctx, siteID, start, end)
			require.NoError(t, err)
			require.Len(t, results, 3)

			// Get only middle day
			middleDay := start.Add(24 * time.Hour)
			resultsMid, err := f.GetWeather(ctx, siteID, middleDay, middleDay.Add(24*time.Hour))
			require.NoError(t, err)
			require.Len(t, resultsMid, 1)
			assert.True(t, resultsMid[0].TSDayStart.Equal(middleDay))
		})

		t.Run("Upsert Overwrite", func(t *testing.T) {
			start := time.Now().Truncate(24 * time.Hour).UTC().Add(100 * 24 * time.Hour)
			w1 := types.Weather{
				TSDayStart:   start,
				TimeLocation: "America/New_York",
				Latitude:     34.0,
				Longitude:    -118.0,
				ForecastHours: []types.HourlyWeather{
					{
						TSHourStart: start.Add(1 * time.Hour),
						GHI:         100.0,
					},
				},
			}

			err := f.UpsertWeather(ctx, siteID, []types.Weather{w1}, types.CurrentWeatherVersion)
			require.NoError(t, err)

			// Overwrite the same day
			w2 := types.Weather{
				TSDayStart:   start,
				TimeLocation: "America/New_York",
				Latitude:     35.0,
				Longitude:    -118.0,
				ForecastHours: []types.HourlyWeather{
					{
						TSHourStart: start.Add(1 * time.Hour),
						GHI:         200.0,
					},
				},
			}
			err = f.UpsertWeather(ctx, siteID, []types.Weather{w2}, types.CurrentWeatherVersion)
			require.NoError(t, err)

			results, err := f.GetWeather(ctx, siteID, start, start.Add(24*time.Hour))
			require.NoError(t, err)
			require.Len(t, results, 1)
			assert.Equal(t, 35.0, results[0].Latitude)
			assert.Equal(t, -118.0, results[0].Longitude)
			assert.Equal(t, 200.0, results[0].ForecastHours[0].GHI)
		})

		t.Run("Get Empty Range", func(t *testing.T) {
			start := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
			results, err := f.GetWeather(ctx, siteID, start, start.Add(24*time.Hour))
			require.NoError(t, err)
			assert.Len(t, results, 0)
		})

		t.Run("Timezone Comparisons", func(t *testing.T) {
			locEast, err := time.LoadLocation("America/New_York")
			require.NoError(t, err)
			locWest, err := time.LoadLocation("America/Los_Angeles")
			require.NoError(t, err)

			// Same actual time, different timezone representations
			tEast := time.Date(2024, 3, 5, 0, 0, 0, 0, locEast)
			tWest := time.Date(2024, 3, 4, 21, 0, 0, 0, locWest)

			// Ensure they are the same absolute time
			require.True(t, tEast.Equal(tWest))

			w := types.Weather{
				TSDayStart:   tWest, // Save with West Coast time
				TimeLocation: "America/Los_Angeles",
				Latitude:     37.0,
				Longitude:    -122.0,
			}
			err = f.UpsertWeather(ctx, siteID, []types.Weather{w}, types.CurrentWeatherVersion)
			require.NoError(t, err)

			// Query using East Coast time representation
			// We query for the exact same point in time up to 1 hour later
			results, err := f.GetWeather(ctx, siteID, tEast, tEast.Add(1*time.Hour))
			require.NoError(t, err)
			require.Len(t, results, 1, "should retrieve weather regardless of timezone representation")

			// Verify timestamp matches
			assert.True(t, results[0].TSDayStart.Equal(tEast))
		})

		t.Run("GetLatestWeatherTime", func(t *testing.T) {
			start := time.Now().Truncate(24 * time.Hour).UTC().Add(200 * 24 * time.Hour)
			updatedTime := time.Now().Truncate(time.Second).UTC()
			w := types.Weather{
				TSDayStart:   start,
				TimeLocation: "America/New_York",
				Latitude:     34.0,
				Longitude:    -118.0,
				TSUpdated:    updatedTime,
			}

			err := f.UpsertWeather(ctx, siteID, []types.Weather{w}, types.CurrentWeatherVersion)
			require.NoError(t, err)

			latestTime, lastUpdated, version, err := f.GetLatestWeatherTime(ctx, siteID)
			require.NoError(t, err)
			assert.Equal(t, start, latestTime)
			assert.Equal(t, updatedTime, lastUpdated.UTC())
			assert.Equal(t, int(types.CurrentWeatherVersion), version)
		})

		t.Run("GetLatestWeatherTime Fallback", func(t *testing.T) {
			fallbackSiteID := "test-site-weather-fallback"
			start := time.Now().Truncate(24 * time.Hour).UTC().Add(300 * 24 * time.Hour)
			updatedTime := time.Now().Truncate(time.Second).UTC()
			w := types.Weather{
				TSDayStart:   start,
				TimeLocation: "America/New_York",
				Latitude:     34.0,
				Longitude:    -118.0,
				TSUpdated:    updatedTime,
			}

			coll, err := f.getCollection(fallbackSiteID, "weather")
			require.NoError(t, err)

			jsonBytes, err := json.Marshal(w)
			require.NoError(t, err)

			docID := start.Format("2006-01-02")
			_, err = coll.Doc(docID).Set(ctx, map[string]any{
				"json":       string(jsonBytes),
				"tsDayStart": w.TSDayStart,
				"version":    types.CurrentWeatherVersion,
			})
			require.NoError(t, err)

			latestTime, lastUpdated, version, err := f.GetLatestWeatherTime(ctx, fallbackSiteID)
			require.NoError(t, err)
			assert.Equal(t, start, latestTime)
			assert.Equal(t, updatedTime, lastUpdated.UTC())
			assert.Equal(t, int(types.CurrentWeatherVersion), version)
		})

		t.Run("GetWeatherTimezoneShift", func(t *testing.T) {
			locChicago, err := time.LoadLocation("America/Chicago")
			require.NoError(t, err)
			locLA, err := time.LoadLocation("America/Los_Angeles")
			require.NoError(t, err)

			// Test case 1: Chicago timezone
			chicagoMidnight := time.Date(2024, 6, 22, 0, 0, 0, 0, locChicago)
			chicagoStartQuery := time.Date(2024, 6, 22, 16, 0, 0, 0, locChicago)

			wChicago := types.Weather{
				TSDayStart:   chicagoMidnight,
				TimeLocation: "America/Chicago",
				Latitude:     41.8781,
				Longitude:    -87.6298,
			}
			err = f.UpsertWeather(ctx, "test-site-chicago-tz", []types.Weather{wChicago}, types.CurrentWeatherVersion)
			require.NoError(t, err)

			resChicago, err := f.GetWeather(ctx, "test-site-chicago-tz", chicagoStartQuery, chicagoStartQuery.Add(24*time.Hour))
			require.NoError(t, err)
			assert.Len(t, resChicago, 1, "should retrieve weather for Chicago when querying at 4pm")

			// Test case 2: Los Angeles timezone
			laMidnight := time.Date(2024, 6, 22, 0, 0, 0, 0, locLA)
			laStartQuery := time.Date(2024, 6, 22, 16, 0, 0, 0, locLA)

			wLA := types.Weather{
				TSDayStart:   laMidnight,
				TimeLocation: "America/Los_Angeles",
				Latitude:     34.0522,
				Longitude:    -118.2437,
			}
			err = f.UpsertWeather(ctx, "test-site-la-tz", []types.Weather{wLA}, types.CurrentWeatherVersion)
			require.NoError(t, err)

			resLA, err := f.GetWeather(ctx, "test-site-la-tz", laStartQuery, laStartQuery.Add(24*time.Hour))
			require.NoError(t, err)
			assert.Len(t, resLA, 1, "should retrieve weather for LA when querying at 4pm")
		})

		t.Run("Upsert Multi-Day and GetLatestWeatherTime", func(t *testing.T) {
			multiSiteID := "test-site-weather-multiday"
			yesterday := time.Date(2026, 6, 4, 0, 0, 0, 0, time.UTC)
			today := yesterday.AddDate(0, 0, 1)
			tomorrow := yesterday.AddDate(0, 0, 2)
			preMidnight := time.Date(2026, 6, 4, 22, 5, 0, 0, time.UTC)
			postMidnight := time.Date(2026, 6, 5, 0, 10, 0, 0, time.UTC)

			require.NoError(t, f.UpsertWeather(ctx, multiSiteID, []types.Weather{
				{TSDayStart: yesterday, TimeLocation: "UTC", TSUpdated: preMidnight},
				{TSDayStart: today, TimeLocation: "UTC", TSUpdated: preMidnight},
			}, types.CurrentWeatherVersion))

			require.NoError(t, f.UpsertWeather(ctx, multiSiteID, []types.Weather{
				{TSDayStart: yesterday, TimeLocation: "UTC", TSUpdated: postMidnight},
				{TSDayStart: today, TimeLocation: "UTC", TSUpdated: postMidnight},
				{TSDayStart: tomorrow, TimeLocation: "UTC", TSUpdated: postMidnight},
			}, types.CurrentWeatherVersion))

			results, err := f.GetWeather(ctx, multiSiteID, yesterday, tomorrow.AddDate(0, 0, 1))
			require.NoError(t, err)
			if assert.Len(t, results, 3) {
				assert.Equal(t, postMidnight, results[0].TSUpdated.UTC())
				assert.Equal(t, postMidnight, results[1].TSUpdated.UTC())
				assert.Equal(t, postMidnight, results[2].TSUpdated.UTC())
			}

			latestDay, lastUpdated, ver, err := f.GetLatestWeatherTime(ctx, multiSiteID)
			require.NoError(t, err)
			assert.Equal(t, tomorrow, latestDay)
			assert.Equal(t, postMidnight, lastUpdated.UTC())
			assert.Equal(t, int(types.CurrentWeatherVersion), ver)
		})
	})

	t.Run("UtilityPrices", func(t *testing.T) {
		utilityID := "comed"
		now := time.Now().Truncate(time.Hour).UTC()
		p1 := types.PriceState{
			Price: types.Price{
				TSStart:       now,
				DollarsPerKWH: 0.10,
				Provider:      "comed_besh",
			},
			Confirmed: true,
			TSUpdated: now,
		}
		p2 := types.PriceState{
			Price: types.Price{
				TSStart:       now.Add(time.Hour),
				DollarsPerKWH: 0.12,
				Provider:      "comed_besh",
			},
			Confirmed: false,
			TSUpdated: now,
		}

		require.NoError(t, f.UpsertUtilityPrices(ctx, utilityID, []types.PriceState{p1, p2}, 0))

		// Get both
		prices, err := f.GetUtilityPrices(ctx, utilityID, now, now.Add(2*time.Hour))
		require.NoError(t, err)
		require.Len(t, prices, 2)
		assert.True(t, prices[0].Confirmed)
		assert.False(t, prices[1].Confirmed)
		assert.Equal(t, 0.10, prices[0].DollarsPerKWH)
		assert.Equal(t, 0.12, prices[1].DollarsPerKWH)
		assert.Equal(t, now, prices[0].TSUpdated)
		assert.Equal(t, now, prices[1].TSUpdated)

		// Get range
		pricesRange, err := f.GetUtilityPrices(ctx, utilityID, now, now.Add(time.Hour))
		require.NoError(t, err)
		require.Len(t, pricesRange, 1)
		assert.Equal(t, 0.10, pricesRange[0].DollarsPerKWH)

		t.Run("CrossMonthRange", func(t *testing.T) {
			uID := "cross-month-util"
			tAug := time.Date(2026, 8, 31, 23, 0, 0, 0, time.UTC)
			tSep := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)

			pAug := types.PriceState{
				Price:     types.Price{TSStart: tAug, DollarsPerKWH: 0.05, Provider: "util"},
				Confirmed: true,
			}
			pSep := types.PriceState{
				Price:     types.Price{TSStart: tSep, DollarsPerKWH: 0.08, Provider: "util"},
				Confirmed: false,
			}

			require.NoError(t, f.UpsertUtilityPrices(ctx, uID, []types.PriceState{pAug, pSep}, 0))

			res, err := f.GetUtilityPrices(ctx, uID, tAug, tSep.Add(time.Hour))
			require.NoError(t, err)
			require.Len(t, res, 2)
			assert.Equal(t, tAug, res[0].TSStart)
			assert.Equal(t, 0.05, res[0].DollarsPerKWH)
			assert.True(t, res[0].Confirmed)
			assert.Equal(t, tSep, res[1].TSStart)
			assert.Equal(t, 0.08, res[1].DollarsPerKWH)
			assert.False(t, res[1].Confirmed)
		})

		t.Run("MergeOverwrites", func(t *testing.T) {
			uID := "merge-util"
			tHour := time.Date(2026, 9, 15, 14, 0, 0, 0, time.UTC)

			pInitial := types.PriceState{
				Price:     types.Price{TSStart: tHour, DollarsPerKWH: 0.04, Provider: "util"},
				Confirmed: false,
			}
			require.NoError(t, f.UpsertUtilityPrices(ctx, uID, []types.PriceState{pInitial}, 0))

			// Update same hour with confirmed true and final price
			pFinal := types.PriceState{
				Price:     types.Price{TSStart: tHour, DollarsPerKWH: 0.045, Provider: "util"},
				Confirmed: true,
			}
			require.NoError(t, f.UpsertUtilityPrices(ctx, uID, []types.PriceState{pFinal}, 0))

			res, err := f.GetUtilityPrices(ctx, uID, tHour, tHour.Add(time.Hour))
			require.NoError(t, err)
			require.Len(t, res, 1)
			assert.Equal(t, 0.045, res[0].DollarsPerKWH)
			assert.True(t, res[0].Confirmed)
		})

		t.Run("MalformedJSONSkippedWithWarning", func(t *testing.T) {
			uID := "malformed-util"
			tValid := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
			require.NoError(t, f.UpsertUtilityPrices(ctx, uID, []types.PriceState{
				{
					Price:     types.Price{TSStart: tValid, DollarsPerKWH: 0.14, Provider: "util"},
					Confirmed: true,
				},
			}, 0))

			coll := f.client.Collection("utilities").Doc(uID).Collection("monthly_prices")
			_, err := coll.Doc("2026-06-missing").Set(ctx, map[string]any{"earliestDate": tValid.Add(time.Minute)})
			require.NoError(t, err)
			_, err = coll.Doc("2026-06-not-str").Set(ctx, map[string]any{"earliestDate": tValid.Add(2 * time.Minute), "json": 42})
			require.NoError(t, err)
			_, err = coll.Doc("2026-06-bad-json").Set(ctx, map[string]any{"earliestDate": tValid.Add(3 * time.Minute), "json": "{corrupt"})
			require.NoError(t, err)

			var logBuf bytes.Buffer
			warnCtx := ctxWithCapturedWarnLogger(&logBuf)

			res, err := f.GetUtilityPrices(warnCtx, uID, tValid, tValid.Add(time.Hour))
			require.NoError(t, err)
			if assert.Len(t, res, 1) {
				assert.Equal(t, 0.14, res[0].DollarsPerKWH)
			}

			logs := logBuf.String()
			assert.Contains(t, logs, "utility price doc missing json")
			assert.Contains(t, logs, "utility price doc json not string")
			assert.Contains(t, logs, "failed to unmarshal utility prices")
		})
	})

	t.Run("Interest", func(t *testing.T) {
		// 1. Empty results
		list, err := f.ListInterest(ctx, 10)
		require.NoError(t, err)
		assert.Empty(t, list)

		// 2. Insert multiple for sorting/pagination
		for i := 1; i <= 5; i++ {
			submission := types.InterestSubmission{
				Email:     fmt.Sprintf("user%d@example.com", i),
				Utility:   "other",
				Timestamp: time.Now().Add(time.Duration(i) * time.Hour).Truncate(time.Second).UTC(),
			}
			require.NoError(t, f.UpsertInterest(ctx, submission))
		}

		// 3. Sorting (newest first)
		list, err = f.ListInterest(ctx, 10)
		require.NoError(t, err)
		require.Len(t, list, 5)
		assert.Equal(t, "user5@example.com", list[0].Email)
		assert.Equal(t, "user1@example.com", list[4].Email)

		// 4. Pagination (limit)
		list, err = f.ListInterest(ctx, 2)
		require.NoError(t, err)
		assert.Len(t, list, 2)
		assert.Equal(t, "user5@example.com", list[0].Email)
		assert.Equal(t, "user4@example.com", list[1].Email)

		// 5. DeleteInterest
		t.Run("DeleteInterest", func(t *testing.T) {
			require.NoError(t, f.DeleteInterest(ctx, "user3@example.com"))

			all, err := f.ListInterest(ctx, 10)
			require.NoError(t, err)
			assert.Len(t, all, 4)
			for _, item := range all {
				assert.NotEqual(t, "user3@example.com", item.Email)
			}

			require.NoError(t, f.DeleteInterest(ctx, "nonexistent@example.com"))
		})
	})

	t.Run("HistorySummaries", func(t *testing.T) {
		siteID := "test-site-summaries"

		// 1. Check empty summaries
		start := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
		end := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
		res, err := f.GetHistorySummaries(ctx, siteID, start, end)
		require.NoError(t, err)
		assert.Empty(t, res)

		// 2. Perform UpdateHistorySummary to insert fresh data
		es1 := types.DailyEnergyStats{
			TSDayStart: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
			Hourly: []types.EnergyStats{
				{TSHourStart: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC), SolarKWH: 15.0},
			},
		}
		hs1 := types.HistorySummary{
			Energy: []types.DailyEnergyStats{es1},
		}

		updated, err := f.UpdateHistorySummary(ctx, siteID, "2026-06", hs1)
		require.NoError(t, err)
		if assert.Len(t, updated.Energy, 1) {
			if assert.Len(t, updated.Energy[0].Hourly, 1) {
				assert.Equal(t, 15.0, updated.Energy[0].Hourly[0].SolarKWH)
			}
		}

		// 3. Perform UpdateHistorySummary to merge/overwrite data
		es2 := types.DailyEnergyStats{
			TSDayStart: time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC),
			Hourly: []types.EnergyStats{
				{TSHourStart: time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC), SolarKWH: 25.0},
			},
		}
		hs2 := types.HistorySummary{
			Energy: []types.DailyEnergyStats{es2},
		}
		updated2, err := f.UpdateHistorySummary(ctx, siteID, "2026-06", hs2)
		require.NoError(t, err)
		if assert.Len(t, updated2.Energy, 2) {
			if assert.Len(t, updated2.Energy[0].Hourly, 1) {
				assert.Equal(t, 15.0, updated2.Energy[0].Hourly[0].SolarKWH)
			}
			if assert.Len(t, updated2.Energy[1].Hourly, 1) {
				assert.Equal(t, 25.0, updated2.Energy[1].Hourly[0].SolarKWH)
			}
		}

		// 4. Retrieve summaries and check overlapping months
		resSummaries, err := f.GetHistorySummaries(ctx, siteID, start, end)
		require.NoError(t, err)
		if assert.Len(t, resSummaries, 1) {
			assert.Len(t, resSummaries[0].Energy, 2)
		}

		// Verify that GetHistorySummaries does not truncate dates outside [start, end)
		// Querying [2026-06-02, 2026-06-03) still returns the full month including 2026-06-01
		subRangeStart := time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC)
		subRangeEnd := time.Date(2026, 6, 3, 0, 0, 0, 0, time.UTC)
		noTruncRes, err := f.GetHistorySummaries(ctx, siteID, subRangeStart, subRangeEnd)
		require.NoError(t, err)
		if assert.Len(t, noTruncRes, 1) {
			assert.Len(t, noTruncRes[0].Energy, 2)
		}

		// 5. Merge duplicate day (verify it overwrites rather than appends)
		es1Overwrite := types.DailyEnergyStats{
			TSDayStart: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
			Hourly: []types.EnergyStats{
				{TSHourStart: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC), SolarKWH: 99.0},
			},
		}
		hsOverwrite := types.HistorySummary{
			Energy: []types.DailyEnergyStats{es1Overwrite},
		}
		updated3, err := f.UpdateHistorySummary(ctx, siteID, "2026-06", hsOverwrite)
		require.NoError(t, err)
		if assert.Len(t, updated3.Energy, 2) { // 2026-06-01 (overwritten) and 2026-06-02 (kept)
			var found01 *types.DailyEnergyStats
			for i := range updated3.Energy {
				if updated3.Energy[i].TSDayStart.Format("2006-01-02") == "2026-06-01" {
					found01 = &updated3.Energy[i]
				}
			}
			if assert.NotNil(t, found01) && assert.Len(t, found01.Hourly, 1) {
				assert.Equal(t, 99.0, found01.Hourly[0].SolarKWH) // Verified overwrite
			}
		}

		// 6. Test weather data merging and chronological sorting
		w1 := types.Weather{
			TSDayStart: time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC),
			ForecastHours: []types.HourlyWeather{
				{TSHourStart: time.Date(2026, 6, 2, 10, 0, 0, 0, time.UTC), TemperatureC: 20.0},
			},
		}
		w2 := types.Weather{
			TSDayStart: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
			ForecastHours: []types.HourlyWeather{
				{TSHourStart: time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC), TemperatureC: 10.0},
			},
		}
		hsWeather := types.HistorySummary{
			Weather: []types.Weather{w1, w2}, // out of order input
		}
		updated4, err := f.UpdateHistorySummary(ctx, siteID, "2026-06", hsWeather)
		require.NoError(t, err)
		if assert.Len(t, updated4.Weather, 2) {
			assert.Equal(t, "2026-06-01", updated4.Weather[0].TSDayStart.Format("2006-01-02"))
			assert.Equal(t, "2026-06-02", updated4.Weather[1].TSDayStart.Format("2006-01-02"))
		}

		// 7. Insert and retrieve across multiple months
		esPrevMonth := types.DailyEnergyStats{
			TSDayStart: time.Date(2026, 5, 25, 0, 0, 0, 0, time.UTC),
			Hourly: []types.EnergyStats{
				{TSHourStart: time.Date(2026, 5, 25, 12, 0, 0, 0, time.UTC), SolarKWH: 5.0},
			},
		}
		hsPrev := types.HistorySummary{
			Energy: []types.DailyEnergyStats{esPrevMonth},
		}
		_, err = f.UpdateHistorySummary(ctx, siteID, "2026-05", hsPrev)
		require.NoError(t, err)

		multiRes, err := f.GetHistorySummaries(ctx, siteID, start, end)
		require.NoError(t, err)
		assert.Len(t, multiRes, 2) // both months returned

		// Query starting more than 23 hours into June excludes previous month (May)
		midMonthStart := time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC)
		juneOnlyRes, err := f.GetHistorySummaries(ctx, siteID, midMonthStart, end)
		require.NoError(t, err)
		assert.Len(t, juneOnlyRes, 1)

		// 8. Assert raw document properties (latestDate, earliestDate fields for querying)
		coll, err := f.getCollection(siteID, "history_summary")
		require.NoError(t, err)

		doc202606, err := coll.Doc("2026-06").Get(ctx)
		require.NoError(t, err)

		rawEarliest, err := doc202606.DataAt("earliestDate")
		require.NoError(t, err)
		rawLatest, err := doc202606.DataAt("latestDate")
		require.NoError(t, err)

		assert.Equal(t, time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), rawEarliest.(time.Time).UTC())
		assert.Equal(t, time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC), rawLatest.(time.Time).UTC())

		t.Run("UnionDateBoundsIncludeWeatherAndEnergy", func(t *testing.T) {
			weatherSiteID := "test-site-weather-union-bounds"
			wDay1 := time.Date(2026, 8, 3, 0, 0, 0, 0, time.UTC)
			wDay2 := time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC)

			weatherOnly := types.HistorySummary{
				Weather: []types.Weather{
					{
						TSDayStart: wDay2,
						ForecastHours: []types.HourlyWeather{
							{TSHourStart: wDay2.Add(12 * time.Hour), TemperatureC: 28.0},
						},
					},
					{
						TSDayStart: wDay1,
						ForecastHours: []types.HourlyWeather{
							{TSHourStart: wDay1.Add(12 * time.Hour), TemperatureC: 24.0},
						},
					},
				},
			}

			mergedWeatherOnly, err := f.UpdateHistorySummary(ctx, weatherSiteID, "2026-08", weatherOnly)
			require.NoError(t, err)
			assert.Empty(t, mergedWeatherOnly.Energy)
			assert.Len(t, mergedWeatherOnly.Weather, 2)

			wColl, err := f.getCollection(weatherSiteID, "history_summary")
			require.NoError(t, err)
			wDoc, err := wColl.Doc("2026-08").Get(ctx)
			require.NoError(t, err)

			// Weather-only summaries persist earliestDate and latestDate so GetHistorySummaries
			// returns them instead of re-triggering repeated monthly backfills.
			woEarliest, err := wDoc.DataAt("earliestDate")
			require.NoError(t, err)
			woLatest, err := wDoc.DataAt("latestDate")
			require.NoError(t, err)
			assert.Equal(t, wDay1, woEarliest.(time.Time).UTC())
			assert.Equal(t, wDay2, woLatest.(time.Time).UTC())

			gotWeatherOnly, err := f.GetHistorySummaries(
				ctx,
				weatherSiteID,
				time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
				time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
			)
			require.NoError(t, err)
			if assert.Len(t, gotWeatherOnly, 1) {
				assert.Empty(t, gotWeatherOnly[0].Energy)
				assert.Len(t, gotWeatherOnly[0].Weather, 2)
			}

			// Merge Energy (Aug 5 and Aug 12) alongside wider Weather (Aug 1 and Aug 20):
			// earliestDate and latestDate must reflect the union across Energy and Weather.
			wEarly := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
			eStart := time.Date(2026, 8, 5, 0, 0, 0, 0, time.UTC)
			eEnd := time.Date(2026, 8, 12, 0, 0, 0, 0, time.UTC)
			wLate := time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC)

			_, err = f.UpdateHistorySummary(ctx, weatherSiteID, "2026-08", types.HistorySummary{
				Energy: []types.DailyEnergyStats{
					{TSDayStart: eEnd},
					{TSDayStart: eStart},
				},
				Weather: []types.Weather{
					{TSDayStart: wEarly},
					{TSDayStart: wLate},
				},
			})
			require.NoError(t, err)

			wDocMixed, err := wColl.Doc("2026-08").Get(ctx)
			require.NoError(t, err)
			mixedEarliest, err := wDocMixed.DataAt("earliestDate")
			require.NoError(t, err)
			mixedLatest, err := wDocMixed.DataAt("latestDate")
			require.NoError(t, err)
			assert.Equal(t, wEarly, mixedEarliest.(time.Time).UTC())
			assert.Equal(t, wLate, mixedLatest.(time.Time).UTC())

			gotMixed, err := f.GetHistorySummaries(
				ctx,
				weatherSiteID,
				time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
				time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
			)
			require.NoError(t, err)
			if assert.Len(t, gotMixed, 1) {
				assert.Len(t, gotMixed[0].Energy, 2)
				assert.Len(t, gotMixed[0].Weather, 4)
			}
		})

		t.Run("PositiveOffsetTimezonesWithoutLoadingThirdMonth", func(t *testing.T) {
			londonLoc, err := time.LoadLocation("Europe/London")
			require.NoError(t, err)
			sydneyLoc, err := time.LoadLocation("Australia/Sydney")
			require.NoError(t, err)

			assertPositiveOffsetSummaries := func(t *testing.T, siteID string, loc *time.Location) {
				t.Helper()
				may31 := time.Date(2026, 5, 31, 0, 0, 0, 0, loc)
				jun01 := time.Date(2026, 6, 1, 0, 0, 0, 0, loc)
				jun15 := time.Date(2026, 6, 15, 0, 0, 0, 0, loc)
				jul01 := time.Date(2026, 7, 1, 0, 0, 0, 0, loc)
				jul05 := time.Date(2026, 7, 5, 0, 0, 0, 0, loc)

				_, err := f.UpdateHistorySummary(ctx, siteID, "2026-05", types.HistorySummary{
					Energy: []types.DailyEnergyStats{
						{TSDayStart: may31, TimeLocation: loc.String()},
					},
				})
				require.NoError(t, err)

				_, err = f.UpdateHistorySummary(ctx, siteID, "2026-06", types.HistorySummary{
					Energy: []types.DailyEnergyStats{
						{TSDayStart: jun01, TimeLocation: loc.String()},
						{TSDayStart: jun15, TimeLocation: loc.String()},
					},
				})
				require.NoError(t, err)

				_, err = f.UpdateHistorySummary(ctx, siteID, "2026-07", types.HistorySummary{
					Energy: []types.DailyEnergyStats{
						{TSDayStart: jul01, TimeLocation: loc.String()},
						{TSDayStart: jul05, TimeLocation: loc.String()},
					},
				})
				require.NoError(t, err)

				// Mid-June through July query (both localized and UTC) must include 2026-06 even though
				// jun01 in UTC falls on 2026-05-31 (23:00Z in London, 14:00Z in Sydney).
				resMidLocal, err := f.GetHistorySummaries(ctx, siteID, jun15, jul05.AddDate(0, 0, 1))
				require.NoError(t, err)
				if assert.Len(t, resMidLocal, 2) {
					assert.Equal(t, "2026-06-01", resMidLocal[0].Energy[0].TSDayStart.In(loc).Format("2006-01-02"))
					assert.Equal(t, "2026-07-01", resMidLocal[1].Energy[0].TSDayStart.In(loc).Format("2006-01-02"))
				}

				resMidUTC, err := f.GetHistorySummaries(ctx, siteID, jun15.UTC(), jul05.AddDate(0, 0, 1).UTC())
				require.NoError(t, err)
				assert.Len(t, resMidUTC, 2)

				// Query starting on local day 1 of June spanning into July must return only June and July
				// (2 months), without stepping back and loading May (a 3rd month).
				resDay1Local, err := f.GetHistorySummaries(ctx, siteID, jun01, jul05.AddDate(0, 0, 1))
				require.NoError(t, err)
				if assert.Len(t, resDay1Local, 2) {
					assert.Equal(t, "2026-06-01", resDay1Local[0].Energy[0].TSDayStart.In(loc).Format("2006-01-02"))
					assert.Equal(t, "2026-07-01", resDay1Local[1].Energy[0].TSDayStart.In(loc).Format("2006-01-02"))
				}
			}

			t.Run("EuropeLondonBST", func(t *testing.T) {
				assertPositiveOffsetSummaries(t, "test-site-london-summaries", londonLoc)
			})
			t.Run("AustraliaSydneyAEST", func(t *testing.T) {
				assertPositiveOffsetSummaries(t, "test-site-sydney-summaries", sydneyLoc)
			})
		})

		t.Run("UTCDay1QueryIncludesPriorMonthForNegativeOffsetSite", func(t *testing.T) {
			chicagoLoc, err := time.LoadLocation("America/Chicago")
			require.NoError(t, err)

			chicagoSiteID := "test-site-chicago-utc-day1"
			may01 := time.Date(2026, 5, 1, 0, 0, 0, 0, chicagoLoc)
			may31 := time.Date(2026, 5, 31, 0, 0, 0, 0, chicagoLoc)
			jun01 := time.Date(2026, 6, 1, 0, 0, 0, 0, chicagoLoc)

			_, err = f.UpdateHistorySummary(ctx, chicagoSiteID, "2026-05", types.HistorySummary{
				Energy: []types.DailyEnergyStats{
					{TSDayStart: may01, TimeLocation: chicagoLoc.String()},
					{TSDayStart: may31, TimeLocation: chicagoLoc.String()},
				},
			})
			require.NoError(t, err)

			_, err = f.UpdateHistorySummary(ctx, chicagoSiteID, "2026-06", types.HistorySummary{
				Energy: []types.DailyEnergyStats{
					{TSDayStart: jun01, TimeLocation: chicagoLoc.String()},
				},
			})
			require.NoError(t, err)

			// 2026-06-01T02:00:00Z is 2026-05-31 21:00 CDT in America/Chicago; within the first
			// 12 hours of a UTC month, GetHistorySummaries must step back to 2026-05 so May 31 CDT
			// is included alongside June 1 CDT.
			resUTCDay1, err := f.GetHistorySummaries(
				ctx,
				chicagoSiteID,
				time.Date(2026, 6, 1, 2, 0, 0, 0, time.UTC),
				time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC),
			)
			require.NoError(t, err)
			if assert.Len(t, resUTCDay1, 2) {
				assert.Equal(t, "2026-05-01", resUTCDay1[0].Energy[0].TSDayStart.In(chicagoLoc).Format("2006-01-02"))
				assert.Equal(t, "2026-05-31", resUTCDay1[0].Energy[1].TSDayStart.In(chicagoLoc).Format("2006-01-02"))
				assert.Equal(t, "2026-06-01", resUTCDay1[1].Energy[0].TSDayStart.In(chicagoLoc).Format("2006-01-02"))
			}
		})
	})

	t.Run("UserPushSubscriptions", func(t *testing.T) {
		siteID := "site-push-cleanup"
		require.NoError(t, f.CreateSite(ctx, siteID, types.Site{
			ID: siteID,
		}))
		_, err := f.SetSettings(ctx, siteID, types.Settings{
			Notifications: map[string]types.UserNotificationSettings{
				"push-user@test.com": {
					MorningSummaryEnabled: true,
					MorningSummaryHour:    7,
					MorningSummaryFlavor:  "metrics_heavy",
				},
			},
		}, 1, time.Time{})
		require.NoError(t, err)

		userID := "push-user@test.com"
		user := types.User{
			ID:    userID,
			Email: userID,
			Sites: []types.UserSite{{ID: siteID, Name: "My Site"}},
		}
		require.NoError(t, f.CreateUser(ctx, user))

		sub1 := types.PushSubscription{
			ID:        "sub-1",
			Endpoint:  "https://fcm.googleapis.com/fcm/send/sub-1",
			Keys:      types.PushSubscriptionKeys{P256DH: "key1", Auth: "auth1"},
			UserAgent: "Chrome Mac",
			TSCreated: time.Now().UTC(),
		}
		require.NoError(t, f.AddUserPushSubscription(ctx, userID, sub1))

		gotUser, err := f.GetUser(ctx, userID)
		require.NoError(t, err)
		if assert.Len(t, gotUser.Subscriptions, 1) {
			assert.Equal(t, "sub-1", gotUser.Subscriptions[0].ID)
			assert.Equal(t, "https://fcm.googleapis.com/fcm/send/sub-1", gotUser.Subscriptions[0].Endpoint)
		}

		// Add second subscription
		sub2 := types.PushSubscription{
			ID:        "sub-2",
			Endpoint:  "https://web.push.apple.com/sub-2",
			Keys:      types.PushSubscriptionKeys{P256DH: "key2", Auth: "auth2"},
			UserAgent: "Safari iOS",
			TSCreated: time.Now().UTC(),
		}
		require.NoError(t, f.AddUserPushSubscription(ctx, userID, sub2))

		gotUser, err = f.GetUser(ctx, userID)
		require.NoError(t, err)
		assert.Len(t, gotUser.Subscriptions, 2)

		// Remove first subscription - user still has sub2, so site notification settings remain
		require.NoError(t, f.RemoveUserPushSubscription(ctx, userID, sub1.Endpoint))
		gotUser, err = f.GetUser(ctx, userID)
		require.NoError(t, err)
		if assert.Len(t, gotUser.Subscriptions, 1) {
			assert.Equal(t, "sub-2", gotUser.Subscriptions[0].ID)
		}
		gotSettings, _, _, err := f.GetSettings(ctx, siteID)
		require.NoError(t, err)
		assert.Contains(t, gotSettings.Notifications, userID)

		// Remove last subscription - user has 0 subscriptions, but saved site notification settings MUST remain intact
		require.NoError(t, f.RemoveUserPushSubscription(ctx, userID, sub2.Endpoint))
		gotUser, err = f.GetUser(ctx, userID)
		require.NoError(t, err)
		assert.Len(t, gotUser.Subscriptions, 0)

		// Removing an already-removed endpoint when subscriptionIDs already matches is a Firestore no-op
		snapBeforeNoOp, err := f.client.Collection("users").Doc(userID).Get(ctx)
		require.NoError(t, err)
		require.NoError(t, f.RemoveUserPushSubscription(ctx, userID, sub2.Endpoint))
		snapAfterNoOp, err := f.client.Collection("users").Doc(userID).Get(ctx)
		require.NoError(t, err)
		assert.Equal(t, snapBeforeNoOp.UpdateTime, snapAfterNoOp.UpdateTime)

		gotSettings, _, _, err = f.GetSettings(ctx, siteID)
		require.NoError(t, err)
		assert.Contains(t, gotSettings.Notifications, userID)

		// Test ReplaceUserPushSubscription (renewal preserving AppType/UserAgent/TSCreated and revocation preserving site settings)
		origCreated := time.Date(2026, 9, 1, 12, 30, 0, 0, time.UTC)
		subWebAPK := sub1
		subWebAPK.AppType = types.PushSubscriptionAppTypeWebAPK
		subWebAPK.TSCreated = origCreated
		require.NoError(t, f.AddUserPushSubscription(ctx, userID, subWebAPK))

		// Re-subscribing same endpoint with empty AppType and zero TSCreated preserves existing AppType and TSCreated
		subWebAPKRefresh := sub1
		subWebAPKRefresh.AppType = ""
		subWebAPKRefresh.TSCreated = time.Time{}
		require.NoError(t, f.AddUserPushSubscription(ctx, userID, subWebAPKRefresh))
		gotUser, err = f.GetUser(ctx, userID)
		require.NoError(t, err)
		if assert.Len(t, gotUser.Subscriptions, 1) {
			assert.Equal(t, types.PushSubscriptionAppTypeWebAPK, gotUser.Subscriptions[0].AppType)
			assert.True(t, origCreated.Equal(gotUser.Subscriptions[0].TSCreated))
		}

		sub1Rotated := types.PushSubscription{
			ID:       "sub-1-rotated",
			Endpoint: "https://fcm.googleapis.com/fcm/send/sub-1-rotated",
			Keys:     types.PushSubscriptionKeys{P256DH: "key1-rot", Auth: "auth1-rot"},
			// AppType, UserAgent, and TSCreated omitted as during background Service Worker pushsubscriptionchange
		}

		// Wrong auth secret fails with ErrPushSubscriptionAuthMismatch
		err = f.ReplaceUserPushSubscription(ctx, sub1.Endpoint, "wrong-auth", &sub1Rotated)
		assert.ErrorIs(t, err, ErrPushSubscriptionAuthMismatch)

		// Unknown endpoint fails with ErrUserNotFound
		err = f.ReplaceUserPushSubscription(ctx, "https://fcm.googleapis.com/fcm/send/nonexistent-endpoint", "any-auth", &sub1Rotated)
		assert.ErrorIs(t, err, ErrUserNotFound)

		// Valid replacement succeeds and preserves AppType, UserAgent, and TSCreated when omitted by Service Worker
		require.NoError(t, f.ReplaceUserPushSubscription(ctx, sub1.Endpoint, sub1.Keys.Auth, &sub1Rotated))
		gotUser, err = f.GetUser(ctx, userID)
		require.NoError(t, err)
		if assert.Len(t, gotUser.Subscriptions, 1) {
			assert.Equal(t, "sub-1-rotated", gotUser.Subscriptions[0].ID)
			assert.Equal(t, "https://fcm.googleapis.com/fcm/send/sub-1-rotated", gotUser.Subscriptions[0].Endpoint)
			assert.Equal(t, types.PushSubscriptionAppTypeWebAPK, gotUser.Subscriptions[0].AppType)
			assert.Equal(t, sub1.UserAgent, gotUser.Subscriptions[0].UserAgent)
			assert.True(t, origCreated.Equal(gotUser.Subscriptions[0].TSCreated))
		}

		// Revocation with nil newSub removes subscription
		require.NoError(t, f.ReplaceUserPushSubscription(ctx, sub1Rotated.Endpoint, "auth1-rot", nil))
		gotUser, err = f.GetUser(ctx, userID)
		require.NoError(t, err)
		assert.Len(t, gotUser.Subscriptions, 0)

		t.Run("UpdateUserIndexesEndpointHashAndNilReplacePreservesSiteNotifications", func(t *testing.T) {
			require.NoError(t, f.UpdateSiteNotificationSettings(ctx, siteID, userID, types.UserNotificationSettings{
				MorningSummaryEnabled: true,
				MorningSummaryHour:    7,
				MorningSummaryFlavor:  "metrics_heavy",
			}))

			customSub1 := types.PushSubscription{
				ID:       "custom-sub-id-1",
				Endpoint: "https://fcm.googleapis.com/fcm/send/custom-endpoint-1",
				Keys:     types.PushSubscriptionKeys{P256DH: "p256-1", Auth: "auth-custom-1"},
			}
			customSub2 := types.PushSubscription{
				ID:       "custom-sub-id-2",
				Endpoint: "https://web.push.apple.com/custom-endpoint-2",
				Keys:     types.PushSubscriptionKeys{P256DH: "p256-2", Auth: "auth-custom-2"},
			}

			// UpdateUser must write both custom ID and sha256(Endpoint) into subscriptionIDs
			require.NoError(t, f.UpdateUser(ctx, types.User{
				ID:            userID,
				Email:         userID,
				Sites:         []types.UserSite{{ID: siteID, Name: "My Site"}},
				Subscriptions: []types.PushSubscription{customSub1, customSub2},
			}))

			userSnap, err := f.client.Collection("users").Doc(userID).Get(ctx)
			require.NoError(t, err)
			rawSubIDs, err := userSnap.DataAt("subscriptionIDs")
			require.NoError(t, err)
			h1 := sha256.Sum256([]byte(customSub1.Endpoint))
			h2 := sha256.Sum256([]byte(customSub2.Endpoint))
			assert.Contains(t, rawSubIDs, "custom-sub-id-1")
			assert.Contains(t, rawSubIDs, hex.EncodeToString(h1[:]))
			assert.Contains(t, rawSubIDs, "custom-sub-id-2")
			assert.Contains(t, rawSubIDs, hex.EncodeToString(h2[:]))

			// Revoking customSub1 via nil ReplaceUserPushSubscription finds the user via endpoint hash
			// and preserves site.Notifications
			require.NoError(t, f.ReplaceUserPushSubscription(ctx, customSub1.Endpoint, customSub1.Keys.Auth, nil))
			gotSettingsMid, _, _, err := f.GetSettings(ctx, siteID)
			require.NoError(t, err)
			assert.Contains(t, gotSettingsMid.Notifications, userID)

			// Revoking the final subscription via nil ReplaceUserPushSubscription ALSO preserves site.Notifications[userID]
			require.NoError(t, f.ReplaceUserPushSubscription(ctx, customSub2.Endpoint, customSub2.Keys.Auth, nil))
			gotUserAfter, err := f.GetUser(ctx, userID)
			require.NoError(t, err)
			assert.Empty(t, gotUserAfter.Subscriptions)

			gotSettingsAfter, _, _, err := f.GetSettings(ctx, siteID)
			require.NoError(t, err)
			assert.Contains(t, gotSettingsAfter.Notifications, userID)
		})

		t.Run("EnforcesMaxSubscriptionsAndAllowsResubscribeAtCap", func(t *testing.T) {
			capUserID := "push-cap-user@test.com"
			require.NoError(t, f.CreateUser(ctx, types.User{
				ID:    capUserID,
				Email: capUserID,
				Sites: []types.UserSite{{ID: siteID, Name: "My Site"}},
			}))

			for i := 0; i < MaxUserPushSubscriptions; i++ {
				ep := fmt.Sprintf("https://fcm.googleapis.com/fcm/send/cap-sub-%d", i)
				require.NoError(t, f.AddUserPushSubscription(ctx, capUserID, types.PushSubscription{
					Endpoint:  ep,
					Keys:      types.PushSubscriptionKeys{P256DH: fmt.Sprintf("fake-p256dh-%d", i), Auth: fmt.Sprintf("fake-auth-%d", i)},
					UserAgent: "Chrome Mac",
					TSCreated: time.Now().UTC(),
				}))
			}

			// New distinct endpoint past MaxUserPushSubscriptions must fail with ErrMaxPushSubscriptionsExceeded
			err := f.AddUserPushSubscription(ctx, capUserID, types.PushSubscription{
				Endpoint:  "https://fcm.googleapis.com/fcm/send/cap-sub-overflow",
				Keys:      types.PushSubscriptionKeys{P256DH: "fake-p256dh-over", Auth: "fake-auth-over"},
				UserAgent: "Chrome Mac",
				TSCreated: time.Now().UTC(),
			})
			assert.ErrorIs(t, err, ErrMaxPushSubscriptionsExceeded)

			// Re-subscribing an existing endpoint while at MaxUserPushSubscriptions must succeed in place
			existingEndpoint := "https://fcm.googleapis.com/fcm/send/cap-sub-0"
			require.NoError(t, f.AddUserPushSubscription(ctx, capUserID, types.PushSubscription{
				Endpoint:  existingEndpoint,
				Keys:      types.PushSubscriptionKeys{P256DH: "fake-p256dh-refreshed", Auth: "fake-auth-refreshed"},
				UserAgent: "Firefox Linux",
				TSCreated: time.Now().UTC(),
			}))

			gotCapUser, err := f.GetUser(ctx, capUserID)
			require.NoError(t, err)
			if assert.Len(t, gotCapUser.Subscriptions, MaxUserPushSubscriptions) {
				assert.Equal(t, existingEndpoint, gotCapUser.Subscriptions[0].Endpoint)
				assert.Equal(t, "fake-auth-refreshed", gotCapUser.Subscriptions[0].Keys.Auth)
				assert.Equal(t, "Firefox Linux", gotCapUser.Subscriptions[0].UserAgent)
			}
		})

		t.Run("ReplaceScansMultipleCandidateUsersSharingSubscriptionIDs", func(t *testing.T) {
			victimPrevEndpoint := "https://fcm.googleapis.com/fcm/send/victim-shared-sub"
			victimPrevAuth := "fake-victim-auth"
			victimHash := sha256.Sum256([]byte(victimPrevEndpoint))
			victimPrevID := hex.EncodeToString(victimHash[:])

			// Earlier user doc 1: legacy client-supplied ID matching victimPrevID on a different endpoint
			shadowUserID := "000-shadow-user@test.com"
			require.NoError(t, f.CreateUser(ctx, types.User{
				ID:    shadowUserID,
				Email: shadowUserID,
			}))
			require.NoError(t, f.UpdateUser(ctx, types.User{
				ID:    shadowUserID,
				Email: shadowUserID,
				Subscriptions: []types.PushSubscription{
					{
						ID:       victimPrevID,
						Endpoint: "https://fcm.googleapis.com/fcm/send/attacker-other-endpoint",
						Keys:     types.PushSubscriptionKeys{P256DH: "fake-shadow-p256dh", Auth: "fake-shadow-auth"},
					},
				},
			}))

			// Earlier user doc 2: stale auth on the same endpoint
			staleSharedUserID := "111-stale-shared@test.com"
			require.NoError(t, f.CreateUser(ctx, types.User{
				ID:    staleSharedUserID,
				Email: staleSharedUserID,
			}))
			require.NoError(t, f.AddUserPushSubscription(ctx, staleSharedUserID, types.PushSubscription{
				Endpoint: victimPrevEndpoint,
				Keys:     types.PushSubscriptionKeys{P256DH: "fake-stale-p256dh", Auth: "fake-stale-auth"},
			}))

			// Victim user doc (lexicographically after both earlier docs)
			victimUserID := "zzz-victim-user@test.com"
			require.NoError(t, f.CreateUser(ctx, types.User{
				ID:    victimUserID,
				Email: victimUserID,
				Sites: []types.UserSite{{ID: siteID, Name: "My Site"}},
			}))
			require.NoError(t, f.AddUserPushSubscription(ctx, victimUserID, types.PushSubscription{
				Endpoint: victimPrevEndpoint,
				Keys:     types.PushSubscriptionKeys{P256DH: "fake-victim-p256dh", Auth: victimPrevAuth},
			}))

			rotatedSub := types.PushSubscription{
				Endpoint: "https://fcm.googleapis.com/fcm/send/victim-rotated-sub",
				Keys:     types.PushSubscriptionKeys{P256DH: "fake-rot-p256dh", Auth: "fake-rot-auth"},
			}
			require.NoError(t, f.ReplaceUserPushSubscription(ctx, victimPrevEndpoint, victimPrevAuth, &rotatedSub))

			gotVictim, err := f.GetUser(ctx, victimUserID)
			require.NoError(t, err)
			if assert.Len(t, gotVictim.Subscriptions, 1) {
				assert.Equal(t, rotatedSub.Endpoint, gotVictim.Subscriptions[0].Endpoint)
				assert.Equal(t, "fake-rot-auth", gotVictim.Subscriptions[0].Keys.Auth)
			}

			gotShadow, err := f.GetUser(ctx, shadowUserID)
			require.NoError(t, err)
			if assert.Len(t, gotShadow.Subscriptions, 1) {
				assert.Equal(t, "https://fcm.googleapis.com/fcm/send/attacker-other-endpoint", gotShadow.Subscriptions[0].Endpoint)
			}

			gotStale, err := f.GetUser(ctx, staleSharedUserID)
			require.NoError(t, err)
			if assert.Len(t, gotStale.Subscriptions, 1) {
				assert.Equal(t, "fake-stale-auth", gotStale.Subscriptions[0].Keys.Auth)
			}

			// Shared browser profile: two accounts subscribed with the same endpoint + auth
			sharedBrowserEndpoint := "https://web.push.apple.com/shared-browser-profile"
			sharedBrowserAuth := "fake-shared-browser-auth"
			sharedUserA := "shared-profile-a@test.com"
			sharedUserB := "shared-profile-b@test.com"
			for _, uID := range []string{sharedUserA, sharedUserB} {
				require.NoError(t, f.CreateUser(ctx, types.User{
					ID:    uID,
					Email: uID,
					Sites: []types.UserSite{{ID: siteID, Name: "My Site"}},
				}))
				require.NoError(t, f.UpdateSiteNotificationSettings(ctx, siteID, uID, types.UserNotificationSettings{
					MorningSummaryEnabled: true,
					MorningSummaryHour:    7,
					MorningSummaryFlavor:  "home_planner",
				}))
				require.NoError(t, f.AddUserPushSubscription(ctx, uID, types.PushSubscription{
					Endpoint: sharedBrowserEndpoint,
					Keys:     types.PushSubscriptionKeys{P256DH: "fake-shared-p256dh", Auth: sharedBrowserAuth},
				}))
			}

			require.NoError(t, f.ReplaceUserPushSubscription(ctx, sharedBrowserEndpoint, sharedBrowserAuth, nil))
			for _, uID := range []string{sharedUserA, sharedUserB} {
				uAfter, getErr := f.GetUser(ctx, uID)
				require.NoError(t, getErr)
				assert.Empty(t, uAfter.Subscriptions)
			}
			gotSettingsShared, _, _, err := f.GetSettings(ctx, siteID)
			require.NoError(t, err)
			assert.Contains(t, gotSettingsShared.Notifications, sharedUserA)
			assert.Contains(t, gotSettingsShared.Notifications, sharedUserB)
		})
	})

	t.Run("UserApps", func(t *testing.T) {
		userID := "apps-user@test.com"
		now := time.Now().UTC().Truncate(time.Second)
		require.NoError(t, f.CreateUser(ctx, types.User{
			ID:    userID,
			Email: userID,
			Sites: []types.UserSite{{ID: "site-1", Name: "Site 1"}},
		}))

		pendingApp := types.UserApp{
			ID:               "app-oauth",
			Name:             "Claude",
			Type:             types.AppTypeOAuth,
			SiteID:           "site-1",
			TSCreated:        now,
			PendingCodeHash:  "valid-hash-123",
			PendingExpiresAt: now.Add(time.Minute),
			CodeChallenge:    "challenge-123",
			RedirectURI:      "https://claude.ai/api/mcp/auth_callback",
		}
		require.NoError(t, f.AddUserApp(ctx, userID, pendingApp))

		gotUser, err := f.GetUser(ctx, userID)
		require.NoError(t, err)
		if assert.Len(t, gotUser.Apps, 1) {
			assert.Equal(t, "app-oauth", gotUser.Apps[0].ID)
			assert.Equal(t, "valid-hash-123", gotUser.Apps[0].PendingCodeHash)
		}

		redeemedApp := types.UserApp{
			ID:        "app-oauth",
			Name:      "Claude",
			Type:      types.AppTypeOAuth,
			SiteID:    "site-1",
			TSCreated: now,
		}

		// Mismatched ExpectedPendingCodeHash returns ErrAppConflict
		wrongHash := "wrong-hash"
		err = f.ReplaceUserApp(ctx, userID, redeemedApp, ReplaceUserAppOptions{
			ExpectedPendingCodeHash: &wrongHash,
		})
		assert.ErrorIs(t, err, ErrAppConflict)

		// Expecting empty PendingCodeHash when app is still pending returns ErrAppConflict
		emptyHash := ""
		err = f.ReplaceUserApp(ctx, userID, redeemedApp, ReplaceUserAppOptions{
			ExpectedPendingCodeHash: &emptyHash,
		})
		assert.ErrorIs(t, err, ErrAppConflict)

		// Attempting to move app to a different siteID returns ErrAppConflict
		wrongSiteApp := redeemedApp
		wrongSiteApp.SiteID = "site-other"
		validHash := "valid-hash-123"
		err = f.ReplaceUserApp(ctx, userID, wrongSiteApp, ReplaceUserAppOptions{
			ExpectedPendingCodeHash: &validHash,
		})
		assert.ErrorIs(t, err, ErrAppConflict)

		// Matching ExpectedPendingCodeHash replaces the app
		require.NoError(t, f.ReplaceUserApp(ctx, userID, redeemedApp, ReplaceUserAppOptions{
			ExpectedPendingCodeHash: &validHash,
		}))

		gotUser, err = f.GetUser(ctx, userID)
		require.NoError(t, err)
		if assert.Len(t, gotUser.Apps, 1) {
			assert.Equal(t, "app-oauth", gotUser.Apps[0].ID)
			assert.Empty(t, gotUser.Apps[0].PendingCodeHash)
		}

		// Removing app with wrong siteID returns ErrAppNotFound
		err = f.RemoveUserApp(ctx, userID, "site-other", "app-oauth")
		assert.ErrorIs(t, err, ErrAppNotFound)

		// Removing app with matching siteID succeeds
		require.NoError(t, f.RemoveUserApp(ctx, userID, "site-1", "app-oauth"))
		gotUser, err = f.GetUser(ctx, userID)
		require.NoError(t, err)
		assert.Empty(t, gotUser.Apps)
	})

	t.Run("SiteNotificationSettings", func(t *testing.T) {
		siteID := "site-notif-test"
		site := types.Site{
			ID:         siteID,
			InviteCode: "invite-123",
		}
		require.NoError(t, f.CreateSite(ctx, siteID, site))
		_, err := f.SetSettings(ctx, siteID, types.Settings{}, 1, time.Time{})
		require.NoError(t, err)

		user1 := "user1@test.com"
		settings1 := types.UserNotificationSettings{
			MorningSummaryEnabled: true,
			MorningSummaryHour:    7,
			MorningSummaryFlavor:  "metrics_heavy",
		}
		require.NoError(t, f.UpdateSiteNotificationSettings(ctx, siteID, user1, settings1))

		gotSettings, _, _, err := f.GetSettings(ctx, siteID)
		require.NoError(t, err)
		if assert.NotNil(t, gotSettings.Notifications) {
			assert.Equal(t, settings1, gotSettings.Notifications[user1])
		}

		user2 := "user2@test.com"
		settings2 := types.UserNotificationSettings{
			MorningSummaryEnabled: true,
			MorningSummaryHour:    8,
			MorningSummaryFlavor:  "home_planner",
		}
		require.NoError(t, f.UpdateSiteNotificationSettings(ctx, siteID, user2, settings2))

		gotSettings, _, _, err = f.GetSettings(ctx, siteID)
		require.NoError(t, err)
		if assert.Len(t, gotSettings.Notifications, 2) {
			assert.Equal(t, settings1, gotSettings.Notifications[user1])
			assert.Equal(t, settings2, gotSettings.Notifications[user2])
		}

		// Update with empty struct deletes user1 from site notifications
		require.NoError(t, f.UpdateSiteNotificationSettings(ctx, siteID, user1, types.UserNotificationSettings{}))
		gotSettings, _, _, err = f.GetSettings(ctx, siteID)
		require.NoError(t, err)
		if assert.Len(t, gotSettings.Notifications, 1) {
			assert.NotContains(t, gotSettings.Notifications, user1)
			assert.Equal(t, settings2, gotSettings.Notifications[user2])
		}

		// Setting identical settings is a no-op that succeeds without error
		require.NoError(t, f.UpdateSiteNotificationSettings(ctx, siteID, user2, settings2))

		// Removing a user ID that was not present is a no-op that succeeds without error
		require.NoError(t, f.UpdateSiteNotificationSettings(ctx, siteID, "nonexistent@test.com", types.UserNotificationSettings{}))
		gotSettings, _, _, err = f.GetSettings(ctx, siteID)
		require.NoError(t, err)
		if assert.Len(t, gotSettings.Notifications, 1) {
			assert.Equal(t, settings2, gotSettings.Notifications[user2])
		}

		// Update user2 with empty struct deletes user2 and leaves Notifications nil/empty
		require.NoError(t, f.UpdateSiteNotificationSettings(ctx, siteID, user2, types.UserNotificationSettings{}))
		gotSettings, _, _, err = f.GetSettings(ctx, siteID)
		require.NoError(t, err)
		assert.Empty(t, gotSettings.Notifications)

		// Removing a user when Notifications is already empty is also a no-op
		require.NoError(t, f.UpdateSiteNotificationSettings(ctx, siteID, "nonexistent@test.com", types.UserNotificationSettings{}))

		t.Run("UnconfiguredSiteSettingsCreationAndEmptyCleanupNoOp", func(t *testing.T) {
			// Create an unconfigured site (sites/{id} exists, config/settings does not exist yet)
			unconfiguredSiteID := "site-unconfigured-notif"
			require.NoError(t, f.CreateSite(ctx, unconfiguredSiteID, types.Site{
				ID:          unconfiguredSiteID,
				Permissions: []types.SitePermissions{{UserID: user1}},
			}))

			// Deleting empty preferences on an unconfigured site succeeds as a no-op without creating config/settings
			require.NoError(t, f.UpdateSiteNotificationSettings(ctx, unconfiguredSiteID, user1, types.UserNotificationSettings{}))
			_, emptyVersion, emptyUpdatedAt, err := f.GetSettings(ctx, unconfiguredSiteID)
			require.NoError(t, err)
			assert.Equal(t, 0, emptyVersion)
			assert.True(t, emptyUpdatedAt.IsZero())

			// Subscription cleanup on a user who owns an unconfigured site logs zero WARN/ERROR entries
			cleanupUserID := "cleanup-unconfigured@test.com"
			require.NoError(t, f.CreateUser(ctx, types.User{
				ID:    cleanupUserID,
				Email: cleanupUserID,
				Sites: []types.UserSite{{ID: unconfiguredSiteID, Name: "New Home"}},
			}))
			cleanupSub := types.PushSubscription{
				ID:       "sub-unconfigured",
				Endpoint: "https://fcm.googleapis.com/fcm/send/sub-unconfigured",
				Keys:     types.PushSubscriptionKeys{P256DH: "fake-key", Auth: "fake-auth"},
			}
			require.NoError(t, f.AddUserPushSubscription(ctx, cleanupUserID, cleanupSub))

			var logBuf bytes.Buffer
			warnCtx := ctxWithCapturedWarnLogger(&logBuf)
			require.NoError(t, f.RemoveUserPushSubscription(warnCtx, cleanupUserID, cleanupSub.Endpoint))
			assert.Empty(t, logBuf.String(), "expected zero WARN/ERROR logs when cleaning up unconfigured site notifications")

			// Saving non-empty preferences when config/settings is absent writes version 0 settings for migration on fetch
			require.NoError(t, f.UpdateSiteNotificationSettings(ctx, unconfiguredSiteID, user1, settings1))
			lazySettings, lazyVersion, lazyUpdatedAt, err := f.GetSettings(ctx, unconfiguredSiteID)
			require.NoError(t, err)
			assert.Equal(t, 0, lazyVersion)
			assert.False(t, lazyUpdatedAt.IsZero())
			if assert.NotNil(t, lazySettings.Notifications) {
				assert.Equal(t, settings1, lazySettings.Notifications[user1])
			}
		})
	})

	t.Run("NotificationLogs", func(t *testing.T) {
		siteID := "site-notif-logs"
		now := time.Date(2026, 9, 4, 7, 15, 0, 0, time.UTC)
		log1 := types.NotificationLog{
			ID:         "log-1",
			TSCreated:  now,
			UserID:     "user1@test.com",
			Type:       "morning_summary",
			Flavor:     "metrics_heavy",
			Title:      "Morning Summary",
			Body:       "74% SOC",
			Success:    true,
			StatusCode: 201,
		}

		require.NoError(t, f.AppendNotificationLogs(ctx, siteID, nil))
		require.NoError(t, f.AppendNotificationLogs(ctx, siteID, []types.NotificationLog{log1}))

		logs, err := f.GetNotificationLogs(ctx, siteID, now.Add(-1*time.Hour), now.Add(1*time.Hour))
		require.NoError(t, err)
		if assert.Len(t, logs, 1) {
			assert.Equal(t, "log-1", logs[0].ID)
			assert.False(t, logs[0].Clicked)
		}

		// Click tracking: first click marks it clicked and sets TSClicked
		clickTime := now.Add(5 * time.Minute)
		require.NoError(t, f.RecordNotificationClick(ctx, siteID, "2026-09", "log-1", clickTime))

		logs, err = f.GetNotificationLogs(ctx, siteID, now.Add(-1*time.Hour), now.Add(1*time.Hour))
		require.NoError(t, err)
		if assert.Len(t, logs, 1) {
			assert.True(t, logs[0].Clicked)
			assert.Equal(t, clickTime, logs[0].TSClicked)
		}

		// Subsequent click when Clicked is already true is a no-op and preserves original TSClicked
		laterClickTime := now.Add(15 * time.Minute)
		require.NoError(t, f.RecordNotificationClick(ctx, siteID, "2026-09", "log-1", laterClickTime))

		logs, err = f.GetNotificationLogs(ctx, siteID, now.Add(-1*time.Hour), now.Add(1*time.Hour))
		require.NoError(t, err)
		if assert.Len(t, logs, 1) {
			assert.True(t, logs[0].Clicked)
			assert.Equal(t, clickTime, logs[0].TSClicked) // Unchanged
		}

		// Range query within same month but after latestDate returns empty slice
		futureDayLogs, err := f.GetNotificationLogs(ctx, siteID, now.AddDate(0, 0, 5), now.AddDate(0, 0, 6))
		require.NoError(t, err)
		assert.Empty(t, futureDayLogs)

		// Range query across months with no logs returns empty slice
		pastLogs, err := f.GetNotificationLogs(ctx, siteID, now.AddDate(-2, 0, 0), now.AddDate(-1, 0, 0))
		require.NoError(t, err)
		assert.Empty(t, pastLogs)

		// Range query with inverted start/end returns empty slice
		invertedLogs, err := f.GetNotificationLogs(ctx, siteID, now.Add(1*time.Hour), now.Add(-1*time.Hour))
		require.NoError(t, err)
		assert.Empty(t, invertedLogs)

		// Verify earliestDate and latestDate stored at document root
		coll, err := f.getCollection(siteID, "notification_logs")
		require.NoError(t, err)
		docSnap, err := coll.Doc("2026-09").Get(ctx)
		require.NoError(t, err)
		rawEarliest, err := docSnap.DataAt("earliestDate")
		require.NoError(t, err)
		rawLatest, err := docSnap.DataAt("latestDate")
		require.NoError(t, err)
		assert.Equal(t, now, rawEarliest.(time.Time).UTC())
		assert.Equal(t, now, rawLatest.(time.Time).UTC())

		// Verify non-UTC inputs are correctly converted to UTC, stored in UTC,
		// batch appending multiple logs writes both entries, and GetNotificationLogs truncates logs outside [start, end)
		cst := time.FixedZone("CDT", -5*3600)
		log2Time := time.Date(2026, 10, 15, 14, 0, 0, 0, cst) // 19:00 UTC
		log3Time := time.Date(2026, 10, 15, 16, 0, 0, 0, cst) // 21:00 UTC
		require.NoError(t, f.AppendNotificationLogs(ctx, siteID, []types.NotificationLog{
			{
				ID:        "log-2",
				TSCreated: log2Time,
				UserID:    "user2@test.com",
			},
			{
				ID:        "log-3",
				TSCreated: log3Time,
				UserID:    "user3@test.com",
			},
		}))

		// Query using non-UTC start and end times, verifying truncation of log-2
		queryStartCST := time.Date(2026, 10, 15, 15, 0, 0, 0, cst) // 20:00 UTC (after log2 at 19:00 UTC)
		queryEndCST := time.Date(2026, 10, 15, 18, 0, 0, 0, cst)   // 23:00 UTC (after log3 at 21:00 UTC)
		cstLogs, err := f.GetNotificationLogs(ctx, siteID, queryStartCST, queryEndCST)
		require.NoError(t, err)
		if assert.Len(t, cstLogs, 1) {
			assert.Equal(t, "log-3", cstLogs[0].ID)
		}

		// Verify that end boundary is exclusive [start, end)
		// A query ending exactly at log3Time must exclude log-3
		exclusiveLogs, err := f.GetNotificationLogs(ctx, siteID, queryStartCST, log3Time)
		require.NoError(t, err)
		assert.Empty(t, exclusiveLogs)

		// Verify that document root properties for 2026-10 were stored in UTC
		docSnap10, err := coll.Doc("2026-10").Get(ctx)
		require.NoError(t, err)
		rawEarliest10, err := docSnap10.DataAt("earliestDate")
		require.NoError(t, err)
		rawLatest10, err := docSnap10.DataAt("latestDate")
		require.NoError(t, err)
		assert.Equal(t, log2Time.UTC(), rawEarliest10.(time.Time).UTC())
		assert.Equal(t, log3Time.UTC(), rawLatest10.(time.Time).UTC())

		t.Run("MalformedJSONSkippedWithWarning", func(t *testing.T) {
			corruptSiteID := "site-notif-logs-corrupt"
			tLog := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
			require.NoError(t, f.AppendNotificationLogs(ctx, corruptSiteID, []types.NotificationLog{
				{
					ID:        "valid-log",
					TSCreated: tLog,
					UserID:    "user1@test.com",
				},
			}))

			corruptColl, err := f.getCollection(corruptSiteID, "notification_logs")
			require.NoError(t, err)
			_, err = corruptColl.Doc("2026-11-missing").Set(ctx, map[string]any{"earliestDate": tLog.Add(time.Minute)})
			require.NoError(t, err)
			_, err = corruptColl.Doc("2026-11-not-str").Set(ctx, map[string]any{"earliestDate": tLog.Add(2 * time.Minute), "json": 99})
			require.NoError(t, err)
			_, err = corruptColl.Doc("2026-11-bad-json").Set(ctx, map[string]any{"earliestDate": tLog.Add(3 * time.Minute), "json": "{corrupt"})
			require.NoError(t, err)

			var logBuf bytes.Buffer
			warnCtx := ctxWithCapturedWarnLogger(&logBuf)

			gotLogs, err := f.GetNotificationLogs(warnCtx, corruptSiteID, tLog.Add(-time.Hour), tLog.Add(time.Hour))
			require.NoError(t, err)
			if assert.Len(t, gotLogs, 1) {
				assert.Equal(t, "valid-log", gotLogs[0].ID)
			}

			logs := logBuf.String()
			assert.Contains(t, logs, "notification logs doc missing json")
			assert.Contains(t, logs, "notification logs doc json not string")
			assert.Contains(t, logs, "failed to unmarshal notification logs")
		})
	})

	t.Run("RevokeUserSession", func(t *testing.T) {
		ctx := context.Background()
		userID := "revoke_test_user"

		assert.ErrorContains(t, f.RevokeUserSession(ctx, "", types.RevokedSession{Nonce: "n1"}), "userID cannot be empty")
		assert.ErrorContains(t, f.RevokeUserSession(ctx, userID, types.RevokedSession{}), "revoked session nonce cannot be empty")
		assert.ErrorIs(t, f.RevokeUserSession(ctx, "nonexistent_user", types.RevokedSession{Nonce: "n1", TSExpires: time.Now().Add(time.Hour)}), ErrUserNotFound)

		now := time.Now().UTC().Truncate(time.Second)
		require.NoError(t, f.CreateUser(ctx, types.User{
			ID:            userID,
			Email:         "revoke@example.com",
			SessionSecret: "sec-1",
			RevokedSessions: []types.RevokedSession{
				{
					Nonce:     "expired-nonce",
					TSExpires: now.Add(-time.Hour),
				},
				{
					Nonce:     "active-nonce-1",
					TSExpires: now.Add(time.Hour),
				},
			},
		}))

		// Revoke a new session and verify expired-nonce is pruned
		require.NoError(t, f.RevokeUserSession(ctx, userID, types.RevokedSession{
			Nonce:     "active-nonce-2",
			TSExpires: now.Add(2 * time.Hour),
		}))

		u, err := f.GetUser(ctx, userID)
		require.NoError(t, err)
		if assert.Len(t, u.RevokedSessions, 2) {
			assert.Equal(t, "active-nonce-1", u.RevokedSessions[0].Nonce)
			assert.Equal(t, "active-nonce-2", u.RevokedSessions[1].Nonce)
		}

		// Deduplicate existing nonce
		require.NoError(t, f.RevokeUserSession(ctx, userID, types.RevokedSession{
			Nonce:     "active-nonce-1",
			TSExpires: now.Add(3 * time.Hour),
		}))
		u, err = f.GetUser(ctx, userID)
		require.NoError(t, err)
		if assert.Len(t, u.RevokedSessions, 2) {
			assert.Equal(t, "active-nonce-2", u.RevokedSessions[0].Nonce)
			assert.Equal(t, "active-nonce-1", u.RevokedSessions[1].Nonce)
			assert.Equal(t, now.Add(3*time.Hour), u.RevokedSessions[1].TSExpires)
		}

		// Cap at maxRevokedSessions (50)
		for i := 0; i < 55; i++ {
			require.NoError(t, f.RevokeUserSession(ctx, userID, types.RevokedSession{
				Nonce:     fmt.Sprintf("cap-nonce-%d", i),
				TSExpires: now.Add(time.Duration(10+i) * time.Hour),
			}))
		}
		u, err = f.GetUser(ctx, userID)
		require.NoError(t, err)
		if assert.Len(t, u.RevokedSessions, maxRevokedSessions) {
			assert.Equal(t, "cap-nonce-5", u.RevokedSessions[0].Nonce)
			assert.Equal(t, "cap-nonce-54", u.RevokedSessions[maxRevokedSessions-1].Nonce)
		}
	})
}

func TestIsRetryableFirestoreErr(t *testing.T) {
	t.Run("Nil error", func(t *testing.T) {
		assert.False(t, isRetryableFirestoreErr(nil))
	})

	t.Run("Unavailable error", func(t *testing.T) {
		err := status.Error(codes.Unavailable, "error reading from server: connection reset by peer")
		assert.True(t, isRetryableFirestoreErr(err))
	})

	t.Run("Wrapped Unavailable error", func(t *testing.T) {
		err := fmt.Errorf("failed doc read: %w", status.Error(codes.Unavailable, "transport is closing"))
		assert.True(t, isRetryableFirestoreErr(err))
	})

	t.Run("ResourceExhausted error", func(t *testing.T) {
		err := status.Error(codes.ResourceExhausted, "quota exceeded")
		assert.True(t, isRetryableFirestoreErr(err))
	})

	t.Run("NotFound error", func(t *testing.T) {
		err := status.Error(codes.NotFound, "document not found")
		assert.False(t, isRetryableFirestoreErr(err))
	})

	t.Run("Generic error", func(t *testing.T) {
		assert.False(t, isRetryableFirestoreErr(errors.New("some regular error")))
	})

	t.Run("Optimistic Retryable Errors", func(t *testing.T) {
		assert.False(t, isOptimisticRetryableErr(nil))
		assert.True(t, isOptimisticRetryableErr(status.Error(codes.Unavailable, "unavailable")))
		assert.True(t, isOptimisticRetryableErr(status.Error(codes.ResourceExhausted, "quota")))
		assert.True(t, isOptimisticRetryableErr(status.Error(codes.FailedPrecondition, "lastUpdateTime mismatch")))
		assert.True(t, isOptimisticRetryableErr(status.Error(codes.Aborted, "concurrency conflict")))
		assert.True(t, isOptimisticRetryableErr(status.Error(codes.AlreadyExists, "doc already exists")))
		assert.False(t, isOptimisticRetryableErr(status.Error(codes.NotFound, "not found")))
		assert.False(t, isOptimisticRetryableErr(status.Error(codes.InvalidArgument, "bad arg")))
	})

	t.Run("MapToFirestoreUpdates", func(t *testing.T) {
		input := map[string]any{
			"version":    2,
			"json":       "{}",
			"latestDate": "2026-11-01",
		}
		updates := mapToFirestoreUpdates(input)
		got := make(map[string]any, len(updates))
		for _, u := range updates {
			if assert.Len(t, u.FieldPath, 1) {
				got[u.FieldPath[0]] = u.Value
			}
		}
		assert.Equal(t, input, got)
	})
}

func TestWithDefaultTimeout(t *testing.T) {
	t.Run("AppliesDefaultWhenNoDeadline", func(t *testing.T) {
		before := time.Now()
		ctx, cancel := withDefaultTimeout(context.Background())
		defer cancel()

		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		remaining := deadline.Sub(before)
		assert.GreaterOrEqual(t, remaining, defaultFirestoreTimeout)
		assert.Less(t, remaining, defaultFirestoreTimeout+5*time.Second)
	})

	t.Run("PreservesExistingShorterDeadline", func(t *testing.T) {
		expected := time.Now().Add(2 * time.Second)
		parentCtx, parentCancel := context.WithDeadline(context.Background(), expected)
		defer parentCancel()

		ctx, cancel := withDefaultTimeout(parentCtx)
		defer cancel()

		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		assert.True(t, deadline.Equal(expected))
	})

	t.Run("PreservesExistingLongerDeadline", func(t *testing.T) {
		expected := time.Now().Add(60 * time.Second)
		parentCtx, parentCancel := context.WithDeadline(context.Background(), expected)
		defer parentCancel()

		ctx, cancel := withDefaultTimeout(parentCtx)
		defer cancel()

		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		assert.True(t, deadline.Equal(expected))
	})
}

func TestIsAttemptTimeout(t *testing.T) {
	t.Run("NilError", func(t *testing.T) {
		parentCtx := context.Background()
		attemptCtx, cancel := context.WithTimeout(parentCtx, time.Second)
		defer cancel()

		assert.False(t, isAttemptTimeout(parentCtx, attemptCtx, nil))
	})

	t.Run("AttemptContextTimedOut", func(t *testing.T) {
		parentCtx := context.Background()
		attemptCtx, cancel := context.WithDeadline(parentCtx, time.Now().Add(-time.Second))
		defer cancel()

		assert.True(t, isAttemptTimeout(parentCtx, attemptCtx, context.DeadlineExceeded))
	})

	t.Run("ServerDeadlineExceededRPC", func(t *testing.T) {
		parentCtx := context.Background()
		attemptCtx, cancel := context.WithTimeout(parentCtx, time.Second)
		defer cancel()

		err := status.Error(codes.DeadlineExceeded, "context deadline exceeded")
		assert.True(t, isAttemptTimeout(parentCtx, attemptCtx, err))
	})

	t.Run("ParentContextExpired", func(t *testing.T) {
		parentCtx, parentCancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer parentCancel()
		attemptCtx, attemptCancel := context.WithTimeout(parentCtx, time.Second)
		defer attemptCancel()

		assert.False(t, isAttemptTimeout(parentCtx, attemptCtx, context.DeadlineExceeded))
	})

	t.Run("ParentContextCanceled", func(t *testing.T) {
		parentCtx, parentCancel := context.WithCancel(context.Background())
		parentCancel()
		attemptCtx, attemptCancel := context.WithTimeout(parentCtx, time.Second)
		defer attemptCancel()

		assert.False(t, isAttemptTimeout(parentCtx, attemptCtx, context.DeadlineExceeded))
	})

	t.Run("NonDeadlineError", func(t *testing.T) {
		parentCtx := context.Background()
		attemptCtx, cancel := context.WithTimeout(parentCtx, time.Second)
		defer cancel()

		assert.False(t, isAttemptTimeout(parentCtx, attemptCtx, status.Error(codes.NotFound, "not found")))
	})
}

type fakeDocIterator struct {
	nextFn  func() (*firestore.DocumentSnapshot, error)
	stopped int
}

func (it *fakeDocIterator) Next() (*firestore.DocumentSnapshot, error) {
	return it.nextFn()
}

func (it *fakeDocIterator) Stop() {
	it.stopped++
}

type recordingTestSpan struct {
	noop.Span
	mu    sync.Mutex
	attrs map[attribute.Key]attribute.Value
}

func newRecordingTestSpan() *recordingTestSpan {
	return &recordingTestSpan{
		attrs: make(map[attribute.Key]attribute.Value),
	}
}

func (s *recordingTestSpan) IsRecording() bool { return true }

func (s *recordingTestSpan) SetAttributes(kv ...attribute.KeyValue) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, attr := range kv {
		s.attrs[attr.Key] = attr.Value
	}
}

func (s *recordingTestSpan) intAttr(key string) (int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.attrs[attribute.Key(key)]
	if !ok {
		return 0, false
	}
	return v.AsInt64(), true
}

func fakeDocSnapshot(id string) *firestore.DocumentSnapshot {
	return &firestore.DocumentSnapshot{
		Ref: &firestore.DocumentRef{ID: id},
	}
}

func parseWarnLogEntries(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var entries []map[string]any
	for _, line := range bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var entry map[string]any
		require.NoError(t, json.Unmarshal(line, &entry))
		entries = append(entries, entry)
	}
	return entries
}

func TestQueryFirstDocWithRetry(t *testing.T) {
	t.Run("RecoversFromUnavailableAndLogsWarn", func(t *testing.T) {
		var logBuf bytes.Buffer
		ctx := ctxWithCapturedWarnLogger(&logBuf)
		span := newRecordingTestSpan()
		ctx = trace.ContextWithSpan(ctx, span)

		wantDoc := fakeDocSnapshot("latest-1")
		attempts := 0
		var iters []*fakeDocIterator

		f := &FirestoreProvider{
			initialBackoff: time.Millisecond,
			queryDocumentsFn: func(attemptCtx context.Context, _ firestore.Query, _ *firestore.DocumentSnapshot) docIterator {
				attempts++
				cur := attempts
				it := &fakeDocIterator{
					nextFn: func() (*firestore.DocumentSnapshot, error) {
						if cur == 1 {
							return nil, status.Error(codes.Unavailable, "connection reset by peer")
						}
						return wantDoc, nil
					},
				}
				iters = append(iters, it)
				return it
			},
		}

		got, err := f.queryFirstDocWithRetry(ctx, "GetLatestPriceHistoryTime", firestore.Query{})
		require.NoError(t, err)
		assert.Same(t, wantDoc, got)
		assert.Equal(t, 2, attempts)
		for _, it := range iters {
			assert.Equal(t, 1, it.stopped)
		}

		entries := parseWarnLogEntries(t, &logBuf)
		if assert.Len(t, entries, 1) {
			assert.Equal(t, "WARN", entries[0]["level"])
			assert.Equal(t, "GetLatestPriceHistoryTime", entries[0]["operation"])
			assert.Equal(t, float64(1), entries[0]["attempt"])
			assert.Contains(t, fmt.Sprint(entries[0]["error"]), "connection reset by peer")
		}

		retryCount, ok := span.intAttr("retryCount")
		require.True(t, ok)
		assert.Equal(t, int64(1), retryCount)
	})

	t.Run("RecoversFromResourceExhausted", func(t *testing.T) {
		var logBuf bytes.Buffer
		ctx := ctxWithCapturedWarnLogger(&logBuf)
		span := newRecordingTestSpan()
		ctx = trace.ContextWithSpan(ctx, span)

		wantDoc := fakeDocSnapshot("latest-2")
		attempts := 0

		f := &FirestoreProvider{
			initialBackoff: time.Millisecond,
			queryDocumentsFn: func(_ context.Context, _ firestore.Query, _ *firestore.DocumentSnapshot) docIterator {
				attempts++
				cur := attempts
				return &fakeDocIterator{
					nextFn: func() (*firestore.DocumentSnapshot, error) {
						if cur < 3 {
							return nil, status.Error(codes.ResourceExhausted, "quota exceeded")
						}
						return wantDoc, nil
					},
				}
			},
		}

		got, err := f.queryFirstDocWithRetry(ctx, "GetLatestWeatherTime", firestore.Query{})
		require.NoError(t, err)
		assert.Same(t, wantDoc, got)
		assert.Equal(t, 3, attempts)

		entries := parseWarnLogEntries(t, &logBuf)
		assert.Len(t, entries, 2)

		retryCount, ok := span.intAttr("retryCount")
		require.True(t, ok)
		assert.Equal(t, int64(2), retryCount)
	})

	t.Run("IteratorDoneReturnsNilWithoutRetry", func(t *testing.T) {
		var logBuf bytes.Buffer
		ctx := ctxWithCapturedWarnLogger(&logBuf)
		attempts := 0

		f := &FirestoreProvider{
			initialBackoff: time.Millisecond,
			queryDocumentsFn: func(_ context.Context, _ firestore.Query, _ *firestore.DocumentSnapshot) docIterator {
				attempts++
				return &fakeDocIterator{
					nextFn: func() (*firestore.DocumentSnapshot, error) {
						return nil, iterator.Done
					},
				}
			},
		}

		got, err := f.queryFirstDocWithRetry(ctx, "GetLatestAction", firestore.Query{})
		require.NoError(t, err)
		assert.Nil(t, got)
		assert.Equal(t, 1, attempts)
		assert.Empty(t, logBuf.String())
	})

	t.Run("NonRetryableInvalidArgumentFailsImmediately", func(t *testing.T) {
		var logBuf bytes.Buffer
		ctx := ctxWithCapturedWarnLogger(&logBuf)
		attempts := 0

		f := &FirestoreProvider{
			initialBackoff: time.Millisecond,
			queryDocumentsFn: func(_ context.Context, _ firestore.Query, _ *firestore.DocumentSnapshot) docIterator {
				attempts++
				return &fakeDocIterator{
					nextFn: func() (*firestore.DocumentSnapshot, error) {
						return nil, status.Error(codes.InvalidArgument, "bad query")
					},
				}
			},
		}

		got, err := f.queryFirstDocWithRetry(ctx, "GetLatestEnergyHistoryTime", firestore.Query{})
		require.Error(t, err)
		assert.Nil(t, got)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
		assert.Equal(t, 1, attempts)
		assert.Empty(t, logBuf.String())
	})

	t.Run("NonRetryablePermissionDeniedFailsImmediately", func(t *testing.T) {
		attempts := 0
		f := &FirestoreProvider{
			initialBackoff: time.Millisecond,
			queryDocumentsFn: func(_ context.Context, _ firestore.Query, _ *firestore.DocumentSnapshot) docIterator {
				attempts++
				return &fakeDocIterator{
					nextFn: func() (*firestore.DocumentSnapshot, error) {
						return nil, status.Error(codes.PermissionDenied, "denied")
					},
				}
			},
		}

		got, err := f.queryFirstDocWithRetry(context.Background(), "GetLatestAction", firestore.Query{})
		require.Error(t, err)
		assert.Nil(t, got)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.Equal(t, 1, attempts)
	})

	t.Run("AttemptTimeoutCaps60sAnd90sParentDeadlines", func(t *testing.T) {
		checkCap := func(t *testing.T, parentTimeout time.Duration) {
			t.Helper()
			parentCtx, cancel := context.WithTimeout(context.Background(), parentTimeout)
			defer cancel()

			before := time.Now()
			var gotDeadline time.Time
			var hasDeadline bool

			f := &FirestoreProvider{
				queryDocumentsFn: func(attemptCtx context.Context, _ firestore.Query, _ *firestore.DocumentSnapshot) docIterator {
					gotDeadline, hasDeadline = attemptCtx.Deadline()
					return &fakeDocIterator{
						nextFn: func() (*firestore.DocumentSnapshot, error) {
							return fakeDocSnapshot("doc-1"), nil
						},
					}
				},
			}

			got, err := f.queryFirstDocWithRetry(parentCtx, "GetLatestAction", firestore.Query{})
			require.NoError(t, err)
			require.NotNil(t, got)
			require.True(t, hasDeadline)
			remaining := gotDeadline.Sub(before)
			assert.GreaterOrEqual(t, remaining, defaultAttemptTimeout-time.Second)
			assert.LessOrEqual(t, remaining, defaultAttemptTimeout+time.Second)
		}

		checkCap(t, 60*time.Second)
		checkCap(t, 90*time.Second)
	})

	t.Run("StalledAttemptTimesOutAndRetriesUnder90sDeadline", func(t *testing.T) {
		var logBuf bytes.Buffer
		parentCtx, cancel := context.WithTimeout(ctxWithCapturedWarnLogger(&logBuf), 90*time.Second)
		defer cancel()

		wantDoc := fakeDocSnapshot("recovered-doc")
		attempts := 0
		f := &FirestoreProvider{
			attemptTimeout: 20 * time.Millisecond,
			initialBackoff: time.Millisecond,
			queryDocumentsFn: func(attemptCtx context.Context, _ firestore.Query, _ *firestore.DocumentSnapshot) docIterator {
				attempts++
				cur := attempts
				return &fakeDocIterator{
					nextFn: func() (*firestore.DocumentSnapshot, error) {
						if cur == 1 {
							<-attemptCtx.Done()
							return nil, attemptCtx.Err()
						}
						return wantDoc, nil
					},
				}
			},
		}

		got, err := f.queryFirstDocWithRetry(parentCtx, "GetLatestEnergyHistoryTime", firestore.Query{})
		require.NoError(t, err)
		assert.Same(t, wantDoc, got)
		assert.Equal(t, 2, attempts)
		assert.Len(t, parseWarnLogEntries(t, &logBuf), 1)
	})

	t.Run("ParentContextCanceledDoesNotRetry", func(t *testing.T) {
		var logBuf bytes.Buffer
		parentCtx, cancel := context.WithCancel(ctxWithCapturedWarnLogger(&logBuf))
		cancel()

		attempts := 0
		f := &FirestoreProvider{
			initialBackoff: time.Millisecond,
			queryDocumentsFn: func(_ context.Context, _ firestore.Query, _ *firestore.DocumentSnapshot) docIterator {
				attempts++
				return &fakeDocIterator{
					nextFn: func() (*firestore.DocumentSnapshot, error) {
						return nil, status.Error(codes.Unavailable, "unavailable after cancel")
					},
				}
			},
		}

		got, err := f.queryFirstDocWithRetry(parentCtx, "GetLatestAction", firestore.Query{})
		require.Error(t, err)
		assert.Nil(t, got)
		assert.Equal(t, 1, attempts)
		assert.Empty(t, logBuf.String())
	})
}

func TestQueryDocsWithRetry(t *testing.T) {
	t.Run("CursorResumeRecoversMidStreamUnavailable", func(t *testing.T) {
		var logBuf bytes.Buffer
		ctx := ctxWithCapturedWarnLogger(&logBuf)
		span := newRecordingTestSpan()
		ctx = trace.ContextWithSpan(ctx, span)

		doc1 := fakeDocSnapshot("2026-01")
		doc2 := fakeDocSnapshot("2026-02")
		doc3 := fakeDocSnapshot("2026-03")

		attempts := 0
		var seenCursors []*firestore.DocumentSnapshot
		var iters []*fakeDocIterator

		f := &FirestoreProvider{
			initialBackoff: time.Millisecond,
			queryDocumentsFn: func(_ context.Context, _ firestore.Query, startAfter *firestore.DocumentSnapshot) docIterator {
				attempts++
				cur := attempts
				seenCursors = append(seenCursors, startAfter)
				step := 0
				it := &fakeDocIterator{
					nextFn: func() (*firestore.DocumentSnapshot, error) {
						step++
						if cur == 1 {
							if step == 1 {
								return doc1, nil
							}
							return nil, status.Error(codes.Unavailable, "mid-stream reset")
						}
						switch step {
						case 1:
							return doc2, nil
						case 2:
							return doc3, nil
						default:
							return nil, iterator.Done
						}
					},
				}
				iters = append(iters, it)
				return it
			},
		}

		var gotIDs []string
		err := f.queryDocsWithRetry(ctx, "GetPriceHistory", firestore.Query{}, streamQueryOptions{
			ResumeWithCursor: true,
		}, func(doc *firestore.DocumentSnapshot) error {
			gotIDs = append(gotIDs, doc.Ref.ID)
			return nil
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"2026-01", "2026-02", "2026-03"}, gotIDs)
		assert.Equal(t, 2, attempts)
		if assert.Len(t, seenCursors, 2) {
			assert.Nil(t, seenCursors[0])
			assert.Same(t, doc1, seenCursors[1])
		}
		for _, it := range iters {
			assert.Equal(t, 1, it.stopped)
		}

		entries := parseWarnLogEntries(t, &logBuf)
		if assert.Len(t, entries, 1) {
			assert.Equal(t, "WARN", entries[0]["level"])
			assert.Equal(t, "GetPriceHistory", entries[0]["operation"])
			assert.Equal(t, float64(1), entries[0]["attempt"])
			assert.Equal(t, "2026-01", entries[0]["lastDocID"])
			assert.Contains(t, fmt.Sprint(entries[0]["error"]), "mid-stream reset")
		}

		retryCount, ok := span.intAttr("retryCount")
		require.True(t, ok)
		assert.Equal(t, int64(1), retryCount)
	})

	t.Run("CursorResumeProgressAllowsUpToMaxTotalAttempts", func(t *testing.T) {
		docs := []*firestore.DocumentSnapshot{
			fakeDocSnapshot("d1"),
			fakeDocSnapshot("d2"),
			fakeDocSnapshot("d3"),
			fakeDocSnapshot("d4"),
			fakeDocSnapshot("d5"),
		}

		attempts := 0
		var seenCursors []*firestore.DocumentSnapshot
		f := &FirestoreProvider{
			initialBackoff: time.Millisecond,
			queryDocumentsFn: func(_ context.Context, _ firestore.Query, startAfter *firestore.DocumentSnapshot) docIterator {
				cur := attempts
				attempts++
				seenCursors = append(seenCursors, startAfter)
				emitted := false
				return &fakeDocIterator{
					nextFn: func() (*firestore.DocumentSnapshot, error) {
						if !emitted {
							emitted = true
							return docs[cur], nil
						}
						if cur < maxStreamTotalAttempts-1 {
							if cur%2 == 0 {
								return nil, status.Error(codes.ResourceExhausted, "quota")
							}
							return nil, status.Error(codes.Unavailable, "unavailable")
						}
						return nil, iterator.Done
					},
				}
			},
		}

		var gotIDs []string
		err := f.queryDocsWithRetry(context.Background(), "GetActionHistory", firestore.Query{}, streamQueryOptions{
			ResumeWithCursor: true,
		}, func(doc *firestore.DocumentSnapshot) error {
			gotIDs = append(gotIDs, doc.Ref.ID)
			return nil
		})
		require.NoError(t, err)
		assert.Equal(t, maxStreamTotalAttempts, attempts)
		assert.Equal(t, []string{"d1", "d2", "d3", "d4", "d5"}, gotIDs)
		if assert.Len(t, seenCursors, maxStreamTotalAttempts) {
			assert.Nil(t, seenCursors[0])
			assert.Same(t, docs[0], seenCursors[1])
			assert.Same(t, docs[1], seenCursors[2])
			assert.Same(t, docs[2], seenCursors[3])
			assert.Same(t, docs[3], seenCursors[4])
		}
	})

	t.Run("CursorResumeStopsAtMaxConsecutiveFailures", func(t *testing.T) {
		attempts := 0
		f := &FirestoreProvider{
			initialBackoff: time.Millisecond,
			queryDocumentsFn: func(_ context.Context, _ firestore.Query, _ *firestore.DocumentSnapshot) docIterator {
				attempts++
				return &fakeDocIterator{
					nextFn: func() (*firestore.DocumentSnapshot, error) {
						return nil, status.Error(codes.Unavailable, "persistent outage")
					},
				}
			},
		}

		err := f.queryDocsWithRetry(context.Background(), "GetWeather", firestore.Query{}, streamQueryOptions{
			ResumeWithCursor: true,
		}, func(_ *firestore.DocumentSnapshot) error {
			return nil
		})
		require.Error(t, err)
		assert.Equal(t, codes.Unavailable, status.Code(err))
		assert.Equal(t, maxStreamConsecutiveFailures, attempts)
	})

	t.Run("CleanRestartResetsAccumulatorWithoutDuplicates", func(t *testing.T) {
		var logBuf bytes.Buffer
		ctx := ctxWithCapturedWarnLogger(&logBuf)

		doc1 := fakeDocSnapshot("site-1")
		doc2 := fakeDocSnapshot("site-2")
		doc3 := fakeDocSnapshot("site-3")

		attempts := 0
		resets := 0
		var seenCursors []*firestore.DocumentSnapshot

		f := &FirestoreProvider{
			initialBackoff: time.Millisecond,
			queryDocumentsFn: func(_ context.Context, _ firestore.Query, startAfter *firestore.DocumentSnapshot) docIterator {
				attempts++
				cur := attempts
				seenCursors = append(seenCursors, startAfter)
				step := 0
				return &fakeDocIterator{
					nextFn: func() (*firestore.DocumentSnapshot, error) {
						step++
						if cur == 1 {
							switch step {
							case 1:
								return doc1, nil
							case 2:
								return doc2, nil
							default:
								return nil, status.Error(codes.ResourceExhausted, "throttled")
							}
						}
						switch step {
						case 1:
							return doc1, nil
						case 2:
							return doc2, nil
						case 3:
							return doc3, nil
						default:
							return nil, iterator.Done
						}
					},
				}
			},
		}

		var gotIDs []string
		err := f.queryDocsWithRetry(ctx, "ListSitesSettings", firestore.Query{}, streamQueryOptions{
			ResumeWithCursor: false,
			Reset: func() {
				resets++
				gotIDs = nil
			},
		}, func(doc *firestore.DocumentSnapshot) error {
			gotIDs = append(gotIDs, doc.Ref.ID)
			return nil
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"site-1", "site-2", "site-3"}, gotIDs)
		assert.Equal(t, 2, attempts)
		assert.Equal(t, 2, resets)
		if assert.Len(t, seenCursors, 2) {
			assert.Nil(t, seenCursors[0])
			assert.Nil(t, seenCursors[1])
		}
		assert.Len(t, parseWarnLogEntries(t, &logBuf), 1)
	})

	t.Run("CleanRestartCapsAtMaxConsecutiveFailures", func(t *testing.T) {
		attempts := 0
		f := &FirestoreProvider{
			initialBackoff: time.Millisecond,
			queryDocumentsFn: func(_ context.Context, _ firestore.Query, _ *firestore.DocumentSnapshot) docIterator {
				attempts++
				step := 0
				return &fakeDocIterator{
					nextFn: func() (*firestore.DocumentSnapshot, error) {
						step++
						if step == 1 {
							return fakeDocSnapshot("site-1"), nil
						}
						return nil, status.Error(codes.Unavailable, "stream broken")
					},
				}
			},
		}

		var gotIDs []string
		err := f.queryDocsWithRetry(context.Background(), "ListSites", firestore.Query{}, streamQueryOptions{
			Reset: func() { gotIDs = nil },
		}, func(doc *firestore.DocumentSnapshot) error {
			gotIDs = append(gotIDs, doc.Ref.ID)
			return nil
		})
		require.Error(t, err)
		assert.Equal(t, codes.Unavailable, status.Code(err))
		assert.Equal(t, maxStreamConsecutiveFailures, attempts)
	})

	t.Run("AttemptTimeoutCaps60sAnd90sDeadlinesAndRetriesStall", func(t *testing.T) {
		checkCap := func(t *testing.T, parentTimeout time.Duration) {
			t.Helper()
			parentCtx, cancel := context.WithTimeout(context.Background(), parentTimeout)
			defer cancel()

			before := time.Now()
			var gotDeadline time.Time
			var hasDeadline bool

			f := &FirestoreProvider{
				queryDocumentsFn: func(attemptCtx context.Context, _ firestore.Query, _ *firestore.DocumentSnapshot) docIterator {
					gotDeadline, hasDeadline = attemptCtx.Deadline()
					return &fakeDocIterator{
						nextFn: func() (*firestore.DocumentSnapshot, error) {
							return nil, iterator.Done
						},
					}
				},
			}

			err := f.queryDocsWithRetry(parentCtx, "GetHistorySummaries", firestore.Query{}, streamQueryOptions{
				ResumeWithCursor: true,
			}, func(_ *firestore.DocumentSnapshot) error {
				return nil
			})
			require.NoError(t, err)
			require.True(t, hasDeadline)
			remaining := gotDeadline.Sub(before)
			assert.GreaterOrEqual(t, remaining, defaultAttemptTimeout-time.Second)
			assert.LessOrEqual(t, remaining, defaultAttemptTimeout+time.Second)
		}

		checkCap(t, 60*time.Second)
		checkCap(t, 90*time.Second)

		// Verify a stalled stream under a 90-second parent deadline fails fast at attemptTimeout and resumes.
		parentCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()

		doc1 := fakeDocSnapshot("m1")
		doc2 := fakeDocSnapshot("m2")
		attempts := 0
		f := &FirestoreProvider{
			attemptTimeout: 20 * time.Millisecond,
			initialBackoff: time.Millisecond,
			queryDocumentsFn: func(attemptCtx context.Context, _ firestore.Query, _ *firestore.DocumentSnapshot) docIterator {
				attempts++
				cur := attempts
				step := 0
				return &fakeDocIterator{
					nextFn: func() (*firestore.DocumentSnapshot, error) {
						step++
						if cur == 1 {
							if step == 1 {
								return doc1, nil
							}
							<-attemptCtx.Done()
							return nil, attemptCtx.Err()
						}
						if step == 1 {
							return doc2, nil
						}
						return nil, iterator.Done
					},
				}
			},
		}

		var gotIDs []string
		err := f.queryDocsWithRetry(parentCtx, "GetHistorySummaries", firestore.Query{}, streamQueryOptions{
			ResumeWithCursor: true,
		}, func(doc *firestore.DocumentSnapshot) error {
			gotIDs = append(gotIDs, doc.Ref.ID)
			return nil
		})
		require.NoError(t, err)
		assert.Equal(t, 2, attempts)
		assert.Equal(t, []string{"m1", "m2"}, gotIDs)
	})

	t.Run("NonRetryableAndUnmarshalErrorsFailImmediately", func(t *testing.T) {
		// Non-retryable gRPC error (InvalidArgument).
		attempts := 0
		f := &FirestoreProvider{
			initialBackoff: time.Millisecond,
			queryDocumentsFn: func(_ context.Context, _ firestore.Query, _ *firestore.DocumentSnapshot) docIterator {
				attempts++
				return &fakeDocIterator{
					nextFn: func() (*firestore.DocumentSnapshot, error) {
						return nil, status.Error(codes.InvalidArgument, "missing index")
					},
				}
			},
		}
		err := f.queryDocsWithRetry(context.Background(), "ListFeedback", firestore.Query{}, streamQueryOptions{}, func(_ *firestore.DocumentSnapshot) error {
			return nil
		})
		require.Error(t, err)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
		assert.Equal(t, 1, attempts)

		// Non-retryable gRPC error (PermissionDenied).
		attempts = 0
		f.queryDocumentsFn = func(_ context.Context, _ firestore.Query, _ *firestore.DocumentSnapshot) docIterator {
			attempts++
			return &fakeDocIterator{
				nextFn: func() (*firestore.DocumentSnapshot, error) {
					return nil, status.Error(codes.PermissionDenied, "permission denied")
				},
			}
		}
		err = f.queryDocsWithRetry(context.Background(), "ListUsers", firestore.Query{}, streamQueryOptions{}, func(_ *firestore.DocumentSnapshot) error {
			return nil
		})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.Equal(t, 1, attempts)

		// Document unmarshal error from handleDoc stops immediately and calls iter.Stop().
		attempts = 0
		var it *fakeDocIterator
		f.queryDocumentsFn = func(_ context.Context, _ firestore.Query, _ *firestore.DocumentSnapshot) docIterator {
			attempts++
			it = &fakeDocIterator{
				nextFn: func() (*firestore.DocumentSnapshot, error) {
					return fakeDocSnapshot("bad-doc"), nil
				},
			}
			return it
		}
		unmarshalErr := errors.New("invalid json payload")
		err = f.queryDocsWithRetry(context.Background(), "GetEnergyHistory", firestore.Query{}, streamQueryOptions{
			ResumeWithCursor: true,
		}, func(_ *firestore.DocumentSnapshot) error {
			return unmarshalErr
		})
		require.ErrorIs(t, err, unmarshalErr)
		assert.Equal(t, 1, attempts)
		require.NotNil(t, it)
		assert.Equal(t, 1, it.stopped)
	})

	t.Run("ParentContextExpiredDoesNotRetry", func(t *testing.T) {
		var logBuf bytes.Buffer
		parentCtx, cancel := context.WithDeadline(ctxWithCapturedWarnLogger(&logBuf), time.Now().Add(-time.Second))
		defer cancel()

		attempts := 0
		f := &FirestoreProvider{
			initialBackoff: time.Millisecond,
			queryDocumentsFn: func(_ context.Context, _ firestore.Query, _ *firestore.DocumentSnapshot) docIterator {
				attempts++
				return &fakeDocIterator{
					nextFn: func() (*firestore.DocumentSnapshot, error) {
						return nil, context.DeadlineExceeded
					},
				}
			},
		}

		err := f.queryDocsWithRetry(parentCtx, "GetNotificationLogs", firestore.Query{}, streamQueryOptions{
			ResumeWithCursor: true,
		}, func(_ *firestore.DocumentSnapshot) error {
			return nil
		})
		require.Error(t, err)
		assert.Equal(t, 1, attempts)
		assert.Empty(t, logBuf.String())
	})
}
