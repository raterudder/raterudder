package storage

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"sync"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/levenlabs/go-lflag"
	"github.com/raterudder/raterudder/pkg/common"
	"github.com/raterudder/raterudder/pkg/feats"
	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/types"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/status"
)

var storageTracer = otel.Tracer("github.com/raterudder/raterudder/pkg/storage")

const (
	defaultFirestoreTimeout     = 15 * time.Second
	defaultActionHistoryTimeout = 30 * time.Second
	defaultAttemptTimeout       = 8 * time.Second
	defaultPingTimeout          = 5 * time.Second
	defaultGRPCPoolSize         = 2

	maxStreamConsecutiveFailures = 3
	maxStreamTotalAttempts       = 5
)

// withDefaultTimeout ensures the context has a deadline so Firestore's GAPIC client
// does not retry Unavailable errors indefinitely (especially on streaming RPCs like
// RunQuery and BatchGetDocuments that have no default client timeout) when Firestore
// or the local emulator is unreachable.
func withDefaultTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, defaultFirestoreTimeout)
}

func withActionHistoryTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, defaultActionHistoryTimeout)
}

// docIterator abstracts *firestore.DocumentIterator for unit testing.
type docIterator interface {
	Next() (*firestore.DocumentSnapshot, error)
	Stop()
}

type streamQueryOptions struct {
	// ResumeWithCursor resumes ordered range scans from the last processed document
	// using StartAfter(lastDoc). When false, retries restart from the beginning and
	// invoke Reset before each attempt.
	ResumeWithCursor bool
	// Reset clears caller accumulators before each attempt in clean-restart mode.
	Reset func()
}

// FirestoreProvider implements the Provider interface using Google Cloud Firestore.
// It persists settings, prices, and actions to Firestore collections.
type FirestoreProvider struct {
	client    *firestore.Client
	projectID string
	database  string

	// Optional testing seams; zero values use production defaults.
	queryDocumentsFn func(ctx context.Context, q firestore.Query, startAfter *firestore.DocumentSnapshot) docIterator
	attemptTimeout   time.Duration
	initialBackoff   time.Duration
}

// configuredFirestore sets up the Firestore provider.
// It registers flags for configuration.
func configuredFirestore() *FirestoreProvider {
	projectID := lflag.String("firestore-project-id", "", "Google Cloud Project ID for Firestore")
	database := lflag.String("firestore-database", "", "Google Cloud Firestore Database")
	emulator := lflag.String("firestore-emulator", "", "Use Firestore emulator")

	f := &FirestoreProvider{}

	lflag.Do(func() {
		f.projectID = *projectID
		f.database = *database

		// set this because that's how firestore client expects it
		if *emulator != "" {
			_ = os.Setenv("FIRESTORE_EMULATOR_HOST", *emulator)
		}
	})

	return f
}

// Validate checks if the provider is properly configured.
func (f *FirestoreProvider) Validate() error {
	// Project ID verification could be here, but we allow empty if inferred.
	return nil
}

// Init initializes the Firestore client.
// This must be called before using the provider methods.
func (f *FirestoreProvider) Init(ctx context.Context) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	projectID := f.projectID
	if projectID == "" {
		projectID = firestore.DetectProjectID
	}
	database := f.database
	if database == "" {
		database = firestore.DefaultDatabaseID
	}
	keepaliveParams := keepalive.ClientParameters{
		Time:    15 * time.Second,
		Timeout: 5 * time.Second,
	}
	client, err := firestore.NewClientWithDatabase(ctx, projectID, database,
		option.WithGRPCDialOption(grpc.WithKeepaliveParams(keepaliveParams)),
		option.WithGRPCConnectionPool(defaultGRPCPoolSize),
	)
	if err != nil {
		return fmt.Errorf("failed to create firestore client (project=%s, database=%s): %w", projectID, database, err)
	}
	f.client = client
	return nil
}

// FirestoreClient returns the underlying *firestore.Client.
func (f *FirestoreProvider) FirestoreClient() *firestore.Client {
	return f.client
}

// Ping checks if the Firestore client can connect to the database.
func (f *FirestoreProvider) Ping(ctx context.Context) error {
	if f.client == nil {
		return fmt.Errorf("firestore client not initialized")
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultPingTimeout)
		defer cancel()
	}
	// Use a simple operation to check connectivity
	_, err := f.client.Doc("health_check/non_existent").Get(ctx)
	if err != nil && status.Code(err) != codes.NotFound {
		return fmt.Errorf("failed to ping firestore: %w", err)
	}
	return nil
}

// Close closes the Firestore client connection.
func (f *FirestoreProvider) Close() error {
	if f.client != nil {
		return f.client.Close()
	}
	return nil
}

func (f *FirestoreProvider) getCollection(siteID, name string) (*firestore.CollectionRef, error) {
	if siteID == "" {
		return nil, fmt.Errorf("siteID cannot be empty")
	}
	return f.client.Collection("sites").Doc(siteID).Collection(name), nil
}

func isRetryableFirestoreErr(err error) bool {
	if err == nil {
		return false
	}
	c := status.Code(err)
	return c == codes.Unavailable || c == codes.ResourceExhausted
}

func isOptimisticRetryableErr(err error) bool {
	if err == nil {
		return false
	}
	if isRetryableFirestoreErr(err) {
		return true
	}
	c := status.Code(err)
	return c == codes.AlreadyExists || c == codes.FailedPrecondition || c == codes.Aborted
}

func isAttemptTimeout(parentCtx, attemptCtx context.Context, err error) bool {
	if err == nil || parentCtx.Err() != nil {
		return false
	}
	return attemptCtx.Err() == context.DeadlineExceeded ||
		errors.Is(err, context.DeadlineExceeded) ||
		status.Code(err) == codes.DeadlineExceeded
}

// getDocWithRetry retrieves a document snapshot from docRef, retrying on transient errors
// such as codes.Unavailable caused by idle TCP connection resets or per-attempt timeouts.
func (f *FirestoreProvider) getDocWithRetry(ctx context.Context, docRef *firestore.DocumentRef) (*firestore.DocumentSnapshot, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	const maxAttempts = 3
	backoff := 50 * time.Millisecond

	for attempt := 0; attempt < maxAttempts; attempt++ {
		attemptCtx, attemptCancel := context.WithTimeout(ctx, defaultAttemptTimeout)
		doc, err := docRef.Get(attemptCtx)
		attemptTimedOut := isAttemptTimeout(ctx, attemptCtx, err)
		attemptCancel()
		if err == nil {
			return doc, nil
		}
		if status.Code(err) == codes.NotFound {
			return nil, err
		}
		if (isRetryableFirestoreErr(err) || attemptTimedOut) && attempt < maxAttempts-1 {
			log.Ctx(ctx).WarnContext(ctx, "firestore read failed with retryable error, retrying",
				slog.String("path", docRef.Path),
				slog.Int("attempt", attempt+1),
				slog.Any("error", err),
			)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff):
				backoff *= 2
				continue
			}
		}
		return nil, err
	}
	return nil, fmt.Errorf("failed to get doc %s after retries", docRef.Path)
}

func (f *FirestoreProvider) streamAttemptTimeout() time.Duration {
	if f.attemptTimeout > 0 {
		return f.attemptTimeout
	}
	return defaultAttemptTimeout
}

func (f *FirestoreProvider) streamInitialBackoff() time.Duration {
	if f.initialBackoff > 0 {
		return f.initialBackoff
	}
	return 50 * time.Millisecond
}

// queryFirstDocWithRetry executes a Limit(1) Firestore query with per-attempt timeouts
// and bounded exponential-backoff retries on transient gRPC errors or attempt timeouts.
// Returns (nil, nil) when no document matches (iterator.Done).
func (f *FirestoreProvider) queryFirstDocWithRetry(
	ctx context.Context,
	op string,
	q firestore.Query,
) (*firestore.DocumentSnapshot, error) {
	const maxAttempts = 3
	backoff := f.streamInitialBackoff()
	retries := 0
	defer func() {
		if span := trace.SpanFromContext(ctx); span.IsRecording() {
			span.SetAttributes(attribute.Int("retryCount", retries))
		}
	}()

	for attempt := 0; attempt < maxAttempts; attempt++ {
		attemptCtx, attemptCancel := context.WithTimeout(ctx, f.streamAttemptTimeout())
		var iter docIterator
		if f.queryDocumentsFn != nil {
			iter = f.queryDocumentsFn(attemptCtx, q, nil)
		} else {
			iter = q.Documents(attemptCtx)
		}
		doc, iterErr := iter.Next()
		attemptTimedOut := isAttemptTimeout(ctx, attemptCtx, iterErr)
		iter.Stop()
		attemptCancel()

		if errors.Is(iterErr, iterator.Done) {
			return nil, nil
		}
		if iterErr == nil {
			return doc, nil
		}

		retryable := (isRetryableFirestoreErr(iterErr) || attemptTimedOut) && ctx.Err() == nil
		if retryable && attempt < maxAttempts-1 {
			log.Ctx(ctx).WarnContext(ctx, "firestore query failed with retryable error, retrying",
				slog.String("operation", op),
				slog.Int("attempt", attempt+1),
				slog.Any("error", iterErr),
			)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff):
				backoff *= 2
				retries++
				continue
			}
		}
		return nil, iterErr
	}

	return nil, fmt.Errorf("failed to execute %s after retries", op)
}

// queryDocsWithRetry executes a multi-document Firestore streaming query with per-attempt
// timeouts and bounded retries. In cursor-resumable mode (opts.ResumeWithCursor), retries
// resume from the last processed document with StartAfter(lastDoc). In clean-restart mode,
// opts.Reset is invoked before each attempt so caller accumulators avoid duplicate rows.
func (f *FirestoreProvider) queryDocsWithRetry(
	ctx context.Context,
	op string,
	q firestore.Query,
	opts streamQueryOptions,
	handleDoc func(doc *firestore.DocumentSnapshot) error,
) error {
	backoff := f.streamInitialBackoff()
	consecutiveFailures := 0
	retries := 0
	var lastDoc *firestore.DocumentSnapshot
	defer func() {
		if span := trace.SpanFromContext(ctx); span.IsRecording() {
			span.SetAttributes(attribute.Int("retryCount", retries))
		}
	}()

	for totalAttempt := 0; totalAttempt < maxStreamTotalAttempts; totalAttempt++ {
		if !opts.ResumeWithCursor && opts.Reset != nil {
			opts.Reset()
		}

		attemptCtx, attemptCancel := context.WithTimeout(ctx, f.streamAttemptTimeout())
		attemptQ := q
		var cursor *firestore.DocumentSnapshot
		if opts.ResumeWithCursor && lastDoc != nil {
			cursor = lastDoc
			attemptQ = attemptQ.StartAfter(lastDoc)
		}

		var iter docIterator
		if f.queryDocumentsFn != nil {
			iter = f.queryDocumentsFn(attemptCtx, attemptQ, cursor)
		} else {
			iter = attemptQ.Documents(attemptCtx)
		}

		progressed := false
		var iterErr error

		for {
			doc, err := iter.Next()
			if errors.Is(err, iterator.Done) {
				break
			}
			if err != nil {
				iterErr = err
				break
			}
			if err := handleDoc(doc); err != nil {
				iter.Stop()
				attemptCancel()
				return err
			}
			if opts.ResumeWithCursor {
				lastDoc = doc
			}
			progressed = true
		}

		attemptTimedOut := isAttemptTimeout(ctx, attemptCtx, iterErr)
		iter.Stop()
		attemptCancel()

		if iterErr == nil {
			return nil
		}

		if opts.ResumeWithCursor && progressed {
			consecutiveFailures = 0
		} else {
			consecutiveFailures++
		}

		retryable := (isRetryableFirestoreErr(iterErr) || attemptTimedOut) && ctx.Err() == nil
		if retryable && consecutiveFailures < maxStreamConsecutiveFailures && totalAttempt < maxStreamTotalAttempts-1 {
			logAttrs := []any{
				slog.String("operation", op),
				slog.Int("attempt", totalAttempt+1),
				slog.Bool("resumeWithCursor", opts.ResumeWithCursor),
				slog.Any("error", iterErr),
			}
			if opts.ResumeWithCursor && lastDoc != nil && lastDoc.Ref != nil {
				logAttrs = append(logAttrs, slog.String("lastDocID", lastDoc.Ref.ID))
			}
			log.Ctx(ctx).WarnContext(ctx, "firestore stream query failed with retryable error, retrying", logAttrs...)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(backoff):
				backoff *= 2
				retries++
				continue
			}
		}

		return iterErr
	}

	return fmt.Errorf("failed to execute %s after retries", op)
}

func mapToFirestoreUpdates(data map[string]any) []firestore.Update {
	updates := make([]firestore.Update, 0, len(data))
	for k, v := range data {
		updates = append(updates, firestore.Update{FieldPath: firestore.FieldPath{k}, Value: v})
	}
	return updates
}

// readModifyWriteDoc performs a stateless optimistic read-modify-write cycle on a single document
// using Create (when the document does not exist) or Update with LastUpdateTime precondition (when it
// exists). This avoids stateful BeginTransaction/Commit session tokens that can expire under CPU throttling.
// If mutate returns a nil map and nil error, no write is performed.
func (f *FirestoreProvider) readModifyWriteDoc(
	ctx context.Context,
	docRef *firestore.DocumentRef,
	mutate func(doc *firestore.DocumentSnapshot) (map[string]any, error),
) (*firestore.WriteResult, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	const maxAttempts = 15
	backoff := 50 * time.Millisecond
	const maxBackoff = 500 * time.Millisecond

	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		doc, err := f.getDocWithRetry(ctx, docRef)
		if err != nil {
			if status.Code(err) == codes.NotFound {
				doc = nil
			} else {
				return nil, err
			}
		}

		data, err := mutate(doc)
		if err != nil {
			return nil, err
		}
		if data == nil {
			return nil, nil
		}

		writeCtx, writeCancel := context.WithTimeout(ctx, defaultAttemptTimeout)
		var wr *firestore.WriteResult
		if doc == nil {
			wr, err = docRef.Create(writeCtx, data)
		} else {
			wr, err = docRef.Update(writeCtx, mapToFirestoreUpdates(data), firestore.LastUpdateTime(doc.UpdateTime))
		}
		writeTimedOut := isAttemptTimeout(ctx, writeCtx, err)
		writeCancel()
		if err == nil {
			return wr, nil
		}

		lastErr = err
		if (isOptimisticRetryableErr(err) || writeTimedOut) && attempt < maxAttempts-1 {
			log.Ctx(ctx).WarnContext(ctx, "firestore optimistic write conflict or transient error, retrying",
				slog.String("path", docRef.Path),
				slog.Int("attempt", attempt+1),
				slog.Any("error", err),
			)
			sleep := backoff/2 + rand.N(backoff) //nolint:gosec // non-cryptographic retry backoff jitter
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(sleep):
				backoff = min(backoff*2, maxBackoff)
				continue
			}
		}
		return nil, err
	}
	return nil, lastErr
}

// GetSettings retrieves the dynamic configuration from the "config/settings" document.
func (f *FirestoreProvider) GetSettings(ctx context.Context, siteID string) (types.Settings, int, time.Time, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	coll, err := f.getCollection(siteID, "config")
	if err != nil {
		return types.Settings{}, 0, time.Time{}, err
	}
	doc, err := f.getDocWithRetry(ctx, coll.Doc("settings"))
	if err != nil {
		if status.Code(err) == codes.NotFound {
			// Return default settings if not found
			return types.Settings{}, 0, time.Time{}, nil
		}
		return types.Settings{}, 0, time.Time{}, fmt.Errorf("failed to fetch settings doc: %w", err)
	}

	// Read version if available (default 0)
	var version int
	if v, err := doc.DataAt("version"); err == nil {
		if vInt, ok := v.(int64); ok {
			version = int(vInt)
		}
	}

	val, err := doc.DataAt("json")
	if err != nil {
		log.Ctx(ctx).WarnContext(ctx, "settings doc missing json", slog.String("siteID", siteID))
		return types.Settings{}, 0, time.Time{}, fmt.Errorf("settings document missing 'json' field: %w", err)
	}

	jsonStr, ok := val.(string)
	if !ok {
		log.Ctx(ctx).WarnContext(ctx, "settings doc json not string", slog.String("siteID", siteID))
		return types.Settings{}, 0, time.Time{}, fmt.Errorf("settings 'json' field is not a string")
	}

	var s types.Settings
	if err := json.Unmarshal([]byte(jsonStr), &s); err != nil {
		log.Ctx(ctx).WarnContext(ctx, "failed to unmarshal settings json", slog.String("siteID", siteID), slog.Any("err", err))
		return types.Settings{}, 0, time.Time{}, fmt.Errorf("failed to unmarshal settings json: %w", err)
	}
	return s, version, doc.UpdateTime, nil
}

// SetSettings saves the dynamic configuration to the "config/settings" document.
// It stores the settings as a JSON string for portability.
// If updatedTime is non-zero, it ensures doc.UpdateTime matches updatedTime before writing.
func (f *FirestoreProvider) SetSettings(ctx context.Context, siteID string, settings types.Settings, version int, updatedTime time.Time) (time.Time, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	jsonBytes, err := json.Marshal(settings)
	if err != nil {
		return time.Time{}, fmt.Errorf("failed to marshal settings: %w", err)
	}

	coll, err := f.getCollection(siteID, "config")
	if err != nil {
		return time.Time{}, err
	}

	docRef := coll.Doc("settings")
	data := map[string]any{
		"json":        string(jsonBytes),
		"version":     version,
		"updateGroup": settings.UpdateGroup,
		"release":     settings.Release,
	}

	if !updatedTime.IsZero() {
		wr, err := docRef.Update(ctx, mapToFirestoreUpdates(data), firestore.LastUpdateTime(updatedTime))
		if err != nil {
			c := status.Code(err)
			if c == codes.FailedPrecondition || c == codes.Aborted || c == codes.NotFound {
				return time.Time{}, fmt.Errorf("%w: expected %v: %w", ErrSettingsConflict, updatedTime, err)
			}
			return time.Time{}, fmt.Errorf("failed to update settings with precondition: %w", err)
		}
		return wr.UpdateTime, nil
	}

	wr, err := docRef.Set(ctx, data)
	if err != nil {
		return time.Time{}, fmt.Errorf("failed to save settings: %w", err)
	}
	return wr.UpdateTime, nil
}

// UpdateSettings atomically reads, mutates, and writes the "config/settings" document
// with optimistic concurrency retries via readModifyWriteDoc.
func (f *FirestoreProvider) UpdateSettings(ctx context.Context, siteID string, mutate SettingsMutator) (types.Settings, int, time.Time, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if mutate == nil {
		return types.Settings{}, 0, time.Time{}, errors.New("settings mutator cannot be nil")
	}

	coll, err := f.getCollection(siteID, "config")
	if err != nil {
		return types.Settings{}, 0, time.Time{}, err
	}
	docRef := coll.Doc("settings")

	var resultSettings types.Settings
	var resultVersion int
	var existingUpdateTime time.Time

	wr, err := f.readModifyWriteDoc(ctx, docRef, func(doc *firestore.DocumentSnapshot) (map[string]any, error) {
		var current types.Settings
		var currentVersion int
		existingUpdateTime = time.Time{}

		if doc != nil {
			existingUpdateTime = doc.UpdateTime
			if v, err := doc.DataAt("version"); err == nil {
				if vInt, ok := v.(int64); ok {
					currentVersion = int(vInt)
				}
			}

			val, err := doc.DataAt("json")
			if err != nil {
				log.Ctx(ctx).WarnContext(ctx, "settings doc missing json", slog.String("siteID", siteID))
				return nil, fmt.Errorf("settings document missing 'json' field: %w", err)
			}
			jsonStr, ok := val.(string)
			if !ok {
				log.Ctx(ctx).WarnContext(ctx, "settings doc json not string", slog.String("siteID", siteID))
				return nil, fmt.Errorf("settings 'json' field is not a string")
			}
			if err := json.Unmarshal([]byte(jsonStr), &current); err != nil {
				log.Ctx(ctx).WarnContext(ctx, "failed to unmarshal settings json", slog.String("siteID", siteID), slog.Any("err", err))
				return nil, fmt.Errorf("failed to unmarshal settings json: %w", err)
			}
		}

		updated, newVersion, save, err := mutate(current, currentVersion)
		if err != nil {
			return nil, err
		}
		if !save {
			resultSettings = current
			resultVersion = currentVersion
			return nil, nil
		}

		jsonBytes, err := json.Marshal(updated)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal settings: %w", err)
		}

		resultSettings = updated
		resultVersion = newVersion

		return map[string]any{
			"json":        string(jsonBytes),
			"version":     newVersion,
			"updateGroup": updated.UpdateGroup,
			"release":     updated.Release,
		}, nil
	})
	if err != nil {
		return types.Settings{}, 0, time.Time{}, err
	}
	if wr != nil {
		return resultSettings, resultVersion, wr.UpdateTime, nil
	}
	return resultSettings, resultVersion, existingUpdateTime, nil
}

func actionBucket(t time.Time) (string, time.Time) {
	u := t.UTC()
	hour := 0
	if u.Hour() >= 12 {
		hour = 12
	}
	bucketStart := time.Date(u.Year(), u.Month(), u.Day(), hour, 0, 0, 0, time.UTC)
	return fmt.Sprintf("%s-%02d", u.Format("2006-01-02"), hour), bucketStart
}

func (f *FirestoreProvider) upsertActions(ctx context.Context, siteID string, actions []types.Action, version int) error {
	ctx, span := storageTracer.Start(ctx, "firestore.upsertActions")
	var bucketCount, unmarshalBytes, marshalBytes int
	var unmarshalDuration, marshalDuration time.Duration
	defer func() {
		span.SetAttributes(
			attribute.Int("bucketCount", bucketCount),
			attribute.Int("actionCount", len(actions)),
			attribute.Int("unmarshalBytes", unmarshalBytes),
			attribute.Int64("unmarshalDurationMs", unmarshalDuration.Milliseconds()),
			attribute.Int("marshalBytes", marshalBytes),
			attribute.Int64("marshalDurationMs", marshalDuration.Milliseconds()),
		)
		span.End()
	}()

	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if siteID == "" {
		return fmt.Errorf("siteID cannot be empty")
	}
	if len(actions) == 0 {
		return nil
	}

	coll, err := f.getCollection(siteID, "daily_actions")
	if err != nil {
		return err
	}

	byBucket := make(map[string][]types.Action)
	bucketStarts := make(map[string]time.Time)
	for _, a := range actions {
		if a.Timestamp.IsZero() {
			return errors.New("action timestamp cannot be zero")
		}
		b, bStart := actionBucket(a.Timestamp)
		byBucket[b] = append(byBucket[b], a)
		bucketStarts[b] = bStart
	}

	buckets := make([]string, 0, len(byBucket))
	for b := range byBucket {
		buckets = append(buckets, b)
	}
	slices.Sort(buckets)
	bucketCount = len(buckets)

	for _, b := range buckets {
		incoming := byBucket[b]
		bucketStart := bucketStarts[b]
		docRef := coll.Doc(b)

		_, err := f.readModifyWriteDoc(ctx, docRef, func(doc *firestore.DocumentSnapshot) (map[string]any, error) {
			var existing types.SiteActionBucket
			if doc != nil {
				val, err := doc.DataAt("json")
				if err != nil {
					return nil, fmt.Errorf("site daily actions doc missing 'json' field: %w", err)
				}
				jsonStr, ok := val.(string)
				if !ok {
					return nil, fmt.Errorf("site daily actions doc 'json' field is not string")
				}
				unmarshalBytes += len(jsonStr)
				unmarshalStart := time.Now()
				if err := json.Unmarshal([]byte(jsonStr), &existing); err != nil {
					return nil, fmt.Errorf("failed to unmarshal site daily actions: %w", err)
				}
				unmarshalDuration += time.Since(unmarshalStart)
			}

			actionMap := make(map[int64]types.Action, len(existing.Actions)+len(incoming))
			for _, a := range existing.Actions {
				actionMap[a.Timestamp.UTC().UnixNano()] = a
			}
			for _, a := range incoming {
				actionMap[a.Timestamp.UTC().UnixNano()] = a.CompactForStorage(ctx)
			}

			merged := make([]types.Action, 0, len(actionMap))
			for _, a := range actionMap {
				merged = append(merged, a)
			}
			slices.SortFunc(merged, func(a, b types.Action) int {
				return a.Timestamp.Compare(b.Timestamp)
			})

			var earliestDate, latestDate time.Time
			if len(merged) > 0 {
				earliestDate = merged[0].Timestamp.UTC()
				latestDate = merged[len(merged)-1].Timestamp.UTC()
			}

			nowTime := time.Now().UTC()
			rollup := types.SiteActionBucket{
				TSBucketStart: bucketStart,
				Actions:       merged,
			}

			marshalStart := time.Now()
			jsonBytes, err := json.Marshal(rollup)
			marshalDuration += time.Since(marshalStart)
			if err != nil {
				return nil, fmt.Errorf("failed to marshal site daily actions: %w", err)
			}
			marshalBytes += len(jsonBytes)

			return map[string]any{
				"json":         string(jsonBytes),
				"earliestDate": earliestDate,
				"latestDate":   latestDate,
				"version":      version,
				"tsUpdated":    nowTime,
			}, nil
		})
		if err != nil {
			return fmt.Errorf("failed to upsert site daily actions for bucket %s: %w", b, err)
		}
	}

	return nil
}

// InsertAction adds or updates an action record in the "daily_actions" 12-hour rollup subcollection.
func (f *FirestoreProvider) InsertAction(ctx context.Context, siteID string, action types.Action) error {
	return f.upsertActions(ctx, siteID, []types.Action{action}, types.CurrentActionHistoryVersion)
}

// GetActionHistory retrieves action records within the specified time range from 12-hour rollup buckets.
func (f *FirestoreProvider) GetActionHistory(ctx context.Context, siteID string, start, end time.Time) ([]types.Action, error) {
	ctx, span := storageTracer.Start(ctx, "firestore.GetActionHistory")
	var docCount, jsonBytes int
	var unmarshalDuration time.Duration
	var actions []types.Action
	defer func() {
		span.SetAttributes(
			attribute.Int("docCount", docCount),
			attribute.Int("jsonBytes", jsonBytes),
			attribute.Int("actionCount", len(actions)),
			attribute.Int64("unmarshalDurationMs", unmarshalDuration.Milliseconds()),
		)
		span.End()
	}()

	ctx, cancel := withActionHistoryTimeout(ctx)
	defer cancel()

	if !start.Before(end) {
		return nil, nil
	}
	coll, err := f.getCollection(siteID, "daily_actions")
	if err != nil {
		return nil, err
	}

	_, queryStart := actionBucket(start)
	q := coll.
		Where("earliestDate", ">=", queryStart).
		Where("earliestDate", "<", end.UTC()).
		OrderBy("earliestDate", firestore.Asc)

	var docErr error
	err = f.queryDocsWithRetry(ctx, "GetActionHistory", q, streamQueryOptions{ResumeWithCursor: true}, func(doc *firestore.DocumentSnapshot) error {
		val, err := doc.DataAt("json")
		if err != nil {
			log.Ctx(ctx).WarnContext(ctx, "action doc missing json", slog.String("actionID", doc.Ref.ID), slog.String("siteID", siteID), slog.Any("err", err))
			docErr = fmt.Errorf("action document %s missing 'json' field: %w", doc.Ref.ID, err)
			return docErr
		}

		jsonStr, ok := val.(string)
		if !ok {
			log.Ctx(ctx).WarnContext(ctx, "action doc json not string", slog.String("actionID", doc.Ref.ID), slog.String("siteID", siteID))
			docErr = fmt.Errorf("action document %s 'json' field is not string", doc.Ref.ID)
			return docErr
		}

		docCount++
		jsonBytes += len(jsonStr)
		unmarshalStart := time.Now()
		var rollup types.SiteActionBucket
		if err := json.Unmarshal([]byte(jsonStr), &rollup); err != nil {
			log.Ctx(ctx).WarnContext(ctx, "failed to unmarshal action rollup", slog.String("actionID", doc.Ref.ID), slog.String("siteID", siteID), slog.Any("err", err))
			docErr = fmt.Errorf("failed to unmarshal action rollup (id=%s): %w", doc.Ref.ID, err)
			return docErr
		}
		for _, a := range rollup.Actions {
			if !a.Timestamp.Before(start) && a.Timestamp.Before(end) {
				a.ExpandFromStorage()
				actions = append(actions, a)
			}
		}
		unmarshalDuration += time.Since(unmarshalStart)
		return nil
	})
	if err != nil {
		if docErr != nil {
			return nil, docErr
		}
		return nil, fmt.Errorf("error iterating actions: %w", err)
	}

	return actions, nil
}

// GetLatestAction retrieves the most recent action record. Will return nil if no actions found.
func (f *FirestoreProvider) GetLatestAction(ctx context.Context, siteID string) (*types.Action, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	coll, err := f.getCollection(siteID, "daily_actions")
	if err != nil {
		return nil, err
	}

	q := coll.
		OrderBy("latestDate", firestore.Desc).
		Limit(1)
	doc, err := f.queryFirstDocWithRetry(ctx, "GetLatestAction", q)
	if err != nil {
		return nil, fmt.Errorf("error getting latest action: %w", err)
	}
	if doc == nil {
		return nil, nil // No actions found
	}

	val, err := doc.DataAt("json")
	if err != nil {
		return nil, fmt.Errorf("action doc %s missing 'json': %w", doc.Ref.ID, err)
	}

	jsonStr, ok := val.(string)
	if !ok {
		return nil, fmt.Errorf("action doc %s 'json' field is not string", doc.Ref.ID)
	}

	var rollup types.SiteActionBucket
	if err := json.Unmarshal([]byte(jsonStr), &rollup); err != nil {
		return nil, fmt.Errorf("failed to unmarshal action rollup: %w", err)
	}
	if len(rollup.Actions) == 0 {
		return nil, nil
	}

	a := rollup.Actions[len(rollup.Actions)-1]
	a.ExpandFromStorage()
	return &a, nil
}

// UpsertEnergyHistories adds or updates multiple energy history records in the "energy_history" collection.
func (f *FirestoreProvider) UpsertEnergyHistories(ctx context.Context, siteID string, stats []types.DailyEnergyStats, version int) error {
	ctx, span := storageTracer.Start(ctx, "firestore.UpsertEnergyHistories")
	var marshalBytes int
	var marshalDuration time.Duration
	var usedBulkWriter bool
	defer func() {
		span.SetAttributes(
			attribute.Int("docCount", len(stats)),
			attribute.Int("marshalBytes", marshalBytes),
			attribute.Int64("marshalDurationMs", marshalDuration.Milliseconds()),
			attribute.Bool("usedBulkWriter", usedBulkWriter),
		)
		span.End()
	}()

	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if len(stats) == 0 {
		return nil
	}

	coll, err := f.getCollection(siteID, "energy_history")
	if err != nil {
		return err
	}

	for _, s := range stats {
		if s.TSDayStart.IsZero() {
			return fmt.Errorf("energy stats missing tsDayStart")
		}

		slices.SortFunc(s.Hourly, func(a, b types.EnergyStats) int {
			return a.TSHourStart.Compare(b.TSHourStart)
		})

		// Check for contiguous data and warn if not 'today'
		nowSite := time.Now().In(s.TSDayStart.Location())
		todayStart := time.Date(nowSite.Year(), nowSite.Month(), nowSite.Day(), 0, 0, 0, 0, nowSite.Location())
		if s.TSDayStart.Before(todayStart) {
			contiguous := true
			if len(s.Hourly) == 0 {
				contiguous = false
			} else {
				for i := 1; i < len(s.Hourly); i++ {
					prev := s.Hourly[i-1].TSHourStart
					curr := s.Hourly[i].TSHourStart
					if !curr.Equal(prev.Add(time.Hour)) {
						// Allow a 1-hour gap across a DST fall-back transition (where wall-clock-keyed
						// telemetry collapses the repeated hour into the standard-time offset).
						_, prevOffset := prev.Zone()
						_, currOffset := curr.Zone()
						if currOffset < prevOffset && curr.Equal(prev.Add(time.Hour+time.Duration(prevOffset-currOffset)*time.Second)) {
							continue
						}
						contiguous = false
						break
					}
				}
				// Also check if the day has roughly 24 hours of data.
				// A local day can have 23, 24, or 25 hours due to DST.
				// Just checking if we have at least 23 hours.
				if len(s.Hourly) < 23 {
					contiguous = false
				}
			}
			if !contiguous {
				log.Ctx(ctx).WarnContext(
					ctx,
					"non-contiguous energy data provided",
					slog.String("siteID", siteID),
					slog.Time("tsDayStart", s.TSDayStart),
					slog.Int("hours", len(s.Hourly)),
				)
			}
		}
	}

	// For a single item, use direct Set to avoid batch overhead
	if len(stats) == 1 {
		s := stats[0]
		s.TSDayStart = time.Date(s.TSDayStart.Year(), s.TSDayStart.Month(), s.TSDayStart.Day(), 0, 0, 0, 0, s.TSDayStart.Location())
		marshalStart := time.Now()
		jsonBytes, err := json.Marshal(s)
		marshalDuration += time.Since(marshalStart)
		if err != nil {
			return fmt.Errorf("failed to marshal energy stats: %w", err)
		}
		marshalBytes += len(jsonBytes)
		docID := s.TSDayStart.Format("2006-01-02")
		_, err = coll.Doc(docID).Set(ctx, map[string]any{
			"json":       string(jsonBytes),
			"tsDayStart": s.TSDayStart,
			"version":    version,
		})
		if err != nil {
			return fmt.Errorf("failed to upsert energy history: %w", err)
		}
		return nil
	}

	// For multiple items, use BulkWriter rather than RunTransaction. Pure-write
	// batches do not need a stateful transaction, and under Firestore write-rate
	// throttling (ResourceExhausted) the Go SDK's GAPIC layer retries Commit with
	// the now-invalidated transaction ID, turning transient throttling into a
	// non-retryable InvalidArgument ("transaction has expired") error. BulkWriter
	// uses stateless BatchWrite RPCs with built-in backoff and rate limiting.
	usedBulkWriter = true
	bw := f.client.BulkWriter(ctx)
	var endOnce sync.Once
	endBW := func() { endOnce.Do(func() { bw.End() }) }
	defer endBW()

	jobs := make([]*firestore.BulkWriterJob, 0, len(stats))

	for _, s := range stats {
		s.TSDayStart = time.Date(s.TSDayStart.Year(), s.TSDayStart.Month(), s.TSDayStart.Day(), 0, 0, 0, 0, s.TSDayStart.Location())

		marshalStart := time.Now()
		jsonBytes, err := json.Marshal(s)
		marshalDuration += time.Since(marshalStart)
		if err != nil {
			return fmt.Errorf("failed to marshal energy stats: %w", err)
		}
		marshalBytes += len(jsonBytes)

		docID := s.TSDayStart.Format("2006-01-02")
		ref := coll.Doc(docID)

		job, err := bw.Set(ref, map[string]any{
			"json":       string(jsonBytes),
			"tsDayStart": s.TSDayStart,
			"version":    version,
		})
		if err != nil {
			return fmt.Errorf("failed to enqueue energy history: %w", err)
		}
		jobs = append(jobs, job)
	}

	endBW()

	for _, job := range jobs {
		if _, err := job.Results(); err != nil {
			return fmt.Errorf("failed to upsert energy history: %w", err)
		}
	}

	return nil
}

// UpsertWeather adds or updates multiple weather records.
func (f *FirestoreProvider) UpsertWeather(ctx context.Context, siteID string, weather []types.Weather, version int) error {
	ctx, span := storageTracer.Start(ctx, "firestore.UpsertWeather")
	var marshalBytes int
	var marshalDuration time.Duration
	var usedBulkWriter bool
	defer func() {
		span.SetAttributes(
			attribute.Int("docCount", len(weather)),
			attribute.Int("marshalBytes", marshalBytes),
			attribute.Int64("marshalDurationMs", marshalDuration.Milliseconds()),
			attribute.Bool("usedBulkWriter", usedBulkWriter),
		)
		span.End()
	}()

	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if len(weather) == 0 {
		return nil
	}
	for _, w := range weather {
		if w.TSDayStart.IsZero() {
			return errors.New("weather tsDayStart cannot be zero")
		}
	}

	coll, err := f.getCollection(siteID, "weather")
	if err != nil {
		return err
	}

	if len(weather) == 1 {
		w := weather[0]
		marshalStart := time.Now()
		jsonBytes, err := json.Marshal(w)
		marshalDuration += time.Since(marshalStart)
		if err != nil {
			return fmt.Errorf("failed to marshal weather: %w", err)
		}
		marshalBytes += len(jsonBytes)
		docID := w.TSDayStart.Format("2006-01-02")
		_, err = coll.Doc(docID).Set(ctx, map[string]any{
			"json":       string(jsonBytes),
			"tsDayStart": w.TSDayStart,
			"tsUpdated":  w.TSUpdated,
			"version":    version,
		})
		if err != nil {
			return fmt.Errorf("failed to upsert weather: %w", err)
		}
		return nil
	}

	// For multiple items, use BulkWriter rather than RunTransaction. Pure-write
	// batches do not need a stateful transaction, and under Firestore write-rate
	// throttling (ResourceExhausted) the Go SDK's GAPIC layer retries Commit with
	// the now-invalidated transaction ID, turning transient throttling into a
	// non-retryable InvalidArgument ("transaction has expired") error. BulkWriter
	// uses stateless BatchWrite RPCs with built-in backoff and rate limiting.
	usedBulkWriter = true
	bw := f.client.BulkWriter(ctx)
	var endOnce sync.Once
	endBW := func() { endOnce.Do(func() { bw.End() }) }
	defer endBW()

	jobs := make([]*firestore.BulkWriterJob, 0, len(weather))

	for _, w := range weather {
		marshalStart := time.Now()
		jsonBytes, err := json.Marshal(w)
		marshalDuration += time.Since(marshalStart)
		if err != nil {
			return fmt.Errorf("failed to marshal weather: %w", err)
		}
		marshalBytes += len(jsonBytes)

		docID := w.TSDayStart.Format("2006-01-02")
		ref := coll.Doc(docID)
		job, err := bw.Set(ref, map[string]any{
			"json":       string(jsonBytes),
			"tsDayStart": w.TSDayStart,
			"tsUpdated":  w.TSUpdated,
			"version":    version,
		})
		if err != nil {
			return fmt.Errorf("failed to enqueue weather: %w", err)
		}
		jobs = append(jobs, job)
	}

	endBW()

	for _, job := range jobs {
		if _, err := job.Results(); err != nil {
			return fmt.Errorf("failed to upsert weather: %w", err)
		}
	}

	return nil
}

// GetWeather retrieves weather records within the specified time range.
func (f *FirestoreProvider) GetWeather(ctx context.Context, siteID string, start, end time.Time) ([]types.Weather, error) {
	ctx, span := storageTracer.Start(ctx, "firestore.GetWeather")
	var docCount, jsonBytes int
	var unmarshalDuration time.Duration
	var weather []types.Weather
	defer func() {
		span.SetAttributes(
			attribute.Int("docCount", docCount),
			attribute.Int("jsonBytes", jsonBytes),
			attribute.Int("resultCount", len(weather)),
			attribute.Int64("unmarshalDurationMs", unmarshalDuration.Milliseconds()),
		)
		span.End()
	}()

	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if !start.Before(end) {
		return nil, nil
	}

	coll, err := f.getCollection(siteID, "weather")
	if err != nil {
		return nil, err
	}
	// Subtract 25 hours from start to handle timezone shifts, late-in-day queries,
	// and 25-hour Fall-Back DST days. Stored daily records have tsDayStart representing
	// midnight in their respective timezones. A query start time later in the day (up to
	// 24h+ into a 25-hour DST day) could fall after the stored record's tsDayStart in UTC.
	queryStart := start.Add(-25 * time.Hour)
	q := coll.
		Where("tsDayStart", ">=", queryStart).
		Where("tsDayStart", "<", end).
		OrderBy("tsDayStart", firestore.Asc)

	err = f.queryDocsWithRetry(ctx, "GetWeather", q, streamQueryOptions{ResumeWithCursor: true}, func(doc *firestore.DocumentSnapshot) error {
		val, err := doc.DataAt("json")
		if err != nil {
			log.Ctx(ctx).WarnContext(ctx, "weather doc missing json", slog.String("docID", doc.Ref.ID), slog.String("siteID", siteID), slog.Any("err", err))
			return nil
		}

		jsonStr, ok := val.(string)
		if !ok {
			log.Ctx(ctx).WarnContext(ctx, "weather doc json not string", slog.String("docID", doc.Ref.ID), slog.String("siteID", siteID))
			return nil
		}

		docCount++
		jsonBytes += len(jsonStr)
		unmarshalStart := time.Now()
		var w types.Weather
		if err := json.Unmarshal([]byte(jsonStr), &w); err != nil {
			unmarshalDuration += time.Since(unmarshalStart)
			log.Ctx(ctx).WarnContext(ctx, "failed to unmarshal weather", slog.String("docID", doc.Ref.ID), slog.String("siteID", siteID), slog.Any("err", err))
			return nil
		}
		unmarshalDuration += time.Since(unmarshalStart)

		// JSON unmarshaling parses TSDayStart with a fixed numeric UTC offset rather than the IANA
		// timezone name, so AddDate(0, 0, 1) on a Fall-Back DST day would only advance 24h instead of 25h.
		// Re-attaching w.TimeLocation (and checking the last forecast hour) ensures dayEnd covers all 25 hours.
		dayStart := w.TSDayStart
		if loc := common.LoadLocationOr(w.TimeLocation, nil); loc != nil {
			dayStart = dayStart.In(loc)
		}
		dayEnd := dayStart.AddDate(0, 0, 1)
		if len(w.ForecastHours) > 0 {
			if lastEnd := w.ForecastHours[len(w.ForecastHours)-1].TSHourStart.Add(time.Hour); lastEnd.After(dayEnd) {
				dayEnd = lastEnd
			}
		}
		if !dayEnd.After(start) || !w.TSDayStart.Before(end) {
			return nil
		}

		weather = append(weather, w)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("error iterating weather: %w", err)
	}
	return weather, nil
}

// GetEnergyHistory retrieves energy history records within the specified time range.
func (f *FirestoreProvider) GetEnergyHistory(ctx context.Context, siteID string, start, end time.Time) ([]types.DailyEnergyStats, error) {
	ctx, span := storageTracer.Start(ctx, "firestore.GetEnergyHistory")
	var docCount, jsonBytes int
	var unmarshalDuration time.Duration
	var allStats []types.DailyEnergyStats
	defer func() {
		span.SetAttributes(
			attribute.Int("docCount", docCount),
			attribute.Int("jsonBytes", jsonBytes),
			attribute.Int("resultCount", len(allStats)),
			attribute.Int64("unmarshalDurationMs", unmarshalDuration.Milliseconds()),
		)
		span.End()
	}()

	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if !start.Before(end) {
		return nil, nil
	}

	coll, err := f.getCollection(siteID, "energy_history")
	if err != nil {
		return nil, err
	}

	// Subtract 25 hours from start to handle timezone shifts, late-in-day queries,
	// and 25-hour Fall-Back DST days. Stored daily records have tsDayStart representing
	// midnight in their respective timezones. A query start time later in the day (up to
	// 24h+ into a 25-hour DST day) could fall after the stored record's tsDayStart in UTC.
	queryStart := start.Add(-25 * time.Hour)
	q := coll.
		Where("tsDayStart", ">=", queryStart).
		Where("tsDayStart", "<", end).
		OrderBy("tsDayStart", firestore.Asc)

	var docErr error
	err = f.queryDocsWithRetry(ctx, "GetEnergyHistory", q, streamQueryOptions{ResumeWithCursor: true}, func(doc *firestore.DocumentSnapshot) error {
		val, err := doc.DataAt("json")
		if err != nil {
			log.Ctx(ctx).WarnContext(ctx, "energy stats doc missing json", slog.String("docID", doc.Ref.ID), slog.String("siteID", siteID), slog.Any("err", err))
			docErr = fmt.Errorf("energy stats doc %s missing 'json' field: %w", doc.Ref.ID, err)
			return docErr
		}

		jsonStr, ok := val.(string)
		if !ok {
			log.Ctx(ctx).WarnContext(ctx, "energy stats doc json not string", slog.String("docID", doc.Ref.ID), slog.String("siteID", siteID))
			docErr = fmt.Errorf("energy stats doc %s 'json' field is not string", doc.Ref.ID)
			return docErr
		}

		docCount++
		jsonBytes += len(jsonStr)
		unmarshalStart := time.Now()
		var s types.DailyEnergyStats
		if err := json.Unmarshal([]byte(jsonStr), &s); err != nil {
			unmarshalDuration += time.Since(unmarshalStart)
			log.Ctx(ctx).WarnContext(ctx, "failed to unmarshal daily energy stats", slog.String("docID", doc.Ref.ID), slog.String("siteID", siteID), slog.Any("err", err))
			docErr = fmt.Errorf("failed to unmarshal daily energy stats (id=%s): %w", doc.Ref.ID, err)
			return docErr
		}
		unmarshalDuration += time.Since(unmarshalStart)

		// JSON unmarshaling parses TSDayStart with a fixed numeric UTC offset rather than the IANA
		// timezone name, so AddDate(0, 0, 1) on a Fall-Back DST day would only advance 24h instead of 25h.
		// Re-attaching s.TimeLocation (and checking the last hourly entry) ensures dayEnd covers all 25 hours.
		dayStart := s.TSDayStart
		if loc := common.LoadLocationOr(s.TimeLocation, nil); loc != nil {
			dayStart = dayStart.In(loc)
		}
		dayEnd := dayStart.AddDate(0, 0, 1)
		if len(s.Hourly) > 0 {
			if lastEnd := s.Hourly[len(s.Hourly)-1].TSHourStart.Add(time.Hour); lastEnd.After(dayEnd) {
				dayEnd = lastEnd
			}
		}
		if !dayEnd.After(start) || !s.TSDayStart.Before(end) {
			return nil
		}

		allStats = append(allStats, s)
		return nil
	})
	if err != nil {
		if docErr != nil {
			return nil, docErr
		}
		return nil, fmt.Errorf("error iterating daily energy history: %w", err)
	}

	return allStats, nil
}

// GetLatestEnergyHistoryTime retrieves the timestamp of the last stored energy
// history record.
func (f *FirestoreProvider) GetLatestEnergyHistoryTime(ctx context.Context, siteID string) (time.Time, int, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	coll, err := f.getCollection(siteID, "energy_history")
	if err != nil {
		return time.Time{}, 0, err
	}
	q := coll.
		OrderBy("tsDayStart", firestore.Desc).
		Limit(1)
	doc, err := f.queryFirstDocWithRetry(ctx, "GetLatestEnergyHistoryTime", q)
	if err != nil {
		return time.Time{}, 0, fmt.Errorf("failed to get latest energy history doc: %w", err)
	}
	if doc == nil {
		return time.Time{}, 0, nil
	}

	// Read version if available (default 0)
	var version int
	if v, err := doc.DataAt("version"); err == nil {
		if vInt, ok := v.(int64); ok {
			version = int(vInt)
		}
	}

	// If this doc is daily, the latest actual recorded hour needs to be extracted from JSON
	val, err := doc.DataAt("json")
	if err == nil {
		if jsonStr, ok := val.(string); ok {
			var s types.DailyEnergyStats
			if err := json.Unmarshal([]byte(jsonStr), &s); err == nil {
				if len(s.Hourly) > 0 {
					latest := s.Hourly[0].TSHourStart
					for _, h := range s.Hourly {
						if h.TSHourStart.After(latest) {
							latest = h.TSHourStart
						}
					}
					return latest, version, nil
				}
				if !s.TSDayStart.IsZero() {
					if loc := common.LoadLocationOr(s.TimeLocation, nil); loc != nil {
						return s.TSDayStart.In(loc), version, nil
					}
					return s.TSDayStart, version, nil
				}
			}
		}
	}

	if tsVal, err := doc.DataAt("tsDayStart"); err == nil {
		if t, ok := tsVal.(time.Time); ok && !t.IsZero() {
			return t, version, nil
		}
	}

	ts, err := time.Parse("2006-01-02", doc.Ref.ID)
	if err != nil {
		return time.Time{}, 0, fmt.Errorf("invalid energy history doc id %s: %w", doc.Ref.ID, err)
	}

	return ts, version, nil
}

// GetSite retrieves a site from the "sites" collection.
func (f *FirestoreProvider) GetSite(ctx context.Context, siteID string) (types.Site, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if siteID == "" {
		return types.Site{}, errors.New("siteID cannot be empty")
	}
	doc, err := f.getDocWithRetry(ctx, f.client.Collection("sites").Doc(siteID))
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return types.Site{}, fmt.Errorf("%w: %s", ErrSiteNotFound, siteID)
		}
		return types.Site{}, fmt.Errorf("failed to get site %s: %w", siteID, err)
	}

	val, err := doc.DataAt("json")
	if err != nil {
		log.Ctx(ctx).WarnContext(ctx, "site doc missing json", slog.String("siteID", siteID), slog.Any("err", err))
		return types.Site{}, fmt.Errorf("site %s missing json: %w", siteID, err)
	}
	jsonStr, ok := val.(string)
	if !ok {
		log.Ctx(ctx).WarnContext(ctx, "site doc json not string", slog.String("siteID", siteID))
		return types.Site{}, fmt.Errorf("site %s json not string", siteID)
	}

	var site types.Site
	if err := json.Unmarshal([]byte(jsonStr), &site); err != nil {
		log.Ctx(ctx).WarnContext(ctx, "failed to unmarshal site", slog.String("siteID", siteID), slog.Any("err", err))
		return types.Site{}, fmt.Errorf("failed to unmarshal site %s: %w", siteID, err)
	}
	return site, nil
}

// ListSites retrieves all sites from the "sites" collection.
func (f *FirestoreProvider) ListSites(ctx context.Context) ([]types.Site, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	var sites []types.Site
	err := f.queryDocsWithRetry(ctx, "ListSites", f.client.Collection("sites").Query, streamQueryOptions{
		Reset: func() { sites = nil },
	}, func(doc *firestore.DocumentSnapshot) error {
		val, err := doc.DataAt("json")
		if err != nil {
			log.Ctx(ctx).WarnContext(ctx, "site doc missing json", slog.String("siteID", doc.Ref.ID))
			// Skip malformed documents
			return nil
		}
		jsonStr, ok := val.(string)
		if !ok {
			log.Ctx(ctx).WarnContext(ctx, "site doc json not string", slog.String("siteID", doc.Ref.ID))
			return nil
		}

		var site types.Site
		if err := json.Unmarshal([]byte(jsonStr), &site); err != nil {
			log.Ctx(ctx).WarnContext(ctx, "failed to unmarshal site", slog.String("siteID", doc.Ref.ID), slog.Any("err", err))
			// Skip malformed JSON
			return nil
		}
		sites = append(sites, site)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("error iterating sites: %w", err)
	}
	return sites, nil
}

// ListSitesSettings retrieves settings for sites, optionally filtered by updateGroup
// and release. Release is required if updateGroup is provided.
func (f *FirestoreProvider) ListSitesSettings(ctx context.Context, release string, updateGroup []int) (map[string]types.Settings, map[string]int, map[string]time.Time, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	q := f.client.CollectionGroup("config").Query
	if release != "" {
		q = q.Where("release", "==", release)
	}
	if len(updateGroup) > 0 {
		if release == "" {
			return nil, nil, nil, errors.New("release cannot be empty when updateGroup is specified")
		}
		q = q.Where("updateGroup", "in", updateGroup)
	}
	settingsMap := make(map[string]types.Settings)
	versionsMap := make(map[string]int)
	updatedTimesMap := make(map[string]time.Time)

	err := f.queryDocsWithRetry(ctx, "ListSitesSettings", q, streamQueryOptions{
		Reset: func() {
			clear(settingsMap)
			clear(versionsMap)
			clear(updatedTimesMap)
		},
	}, func(doc *firestore.DocumentSnapshot) error {
		// Only look at the settings document
		if doc.Ref.ID != "settings" {
			return nil
		}

		parentSite := doc.Ref.Parent.Parent
		if parentSite == nil {
			log.Ctx(ctx).WarnContext(ctx, "settings doc missing parent site", slog.String("doc", doc.Ref.Path))
			return nil
		}
		if parentSite.Parent == nil || parentSite.Parent.ID != "sites" {
			log.Ctx(ctx).WarnContext(ctx, "settings doc missing parent sites collection", slog.String("doc", doc.Ref.Path))
			return nil
		}
		siteID := parentSite.ID
		if siteID == "" {
			log.Ctx(ctx).WarnContext(ctx, "settings doc missing parent site id", slog.String("doc", doc.Ref.Path))
			return nil
		}

		var version int
		if v, err := doc.DataAt("version"); err == nil {
			if vInt, ok := v.(int64); ok {
				version = int(vInt)
			}
		}

		val, err := doc.DataAt("json")
		if err != nil {
			log.Ctx(ctx).WarnContext(ctx, "settings doc missing json", slog.String("siteID", siteID))
			return nil
		}

		jsonStr, ok := val.(string)
		if !ok {
			log.Ctx(ctx).WarnContext(ctx, "settings doc json not string", slog.String("siteID", siteID))
			return nil
		}

		var s types.Settings
		if err := json.Unmarshal([]byte(jsonStr), &s); err != nil {
			log.Ctx(ctx).WarnContext(ctx, "failed to unmarshal settings json", slog.String("siteID", siteID), slog.Any("err", err))
			return nil
		}

		settingsMap[siteID] = s
		versionsMap[siteID] = version
		updatedTimesMap[siteID] = doc.UpdateTime
		return nil
	})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("error iterating config documents: %w", err)
	}

	return settingsMap, versionsMap, updatedTimesMap, nil
}

// GetUser retrieves a user from the "users" collection.
func (f *FirestoreProvider) GetUser(ctx context.Context, userID string) (types.User, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if userID == "" {
		return types.User{}, errors.New("userID cannot be empty")
	}
	doc, err := f.getDocWithRetry(ctx, f.client.Collection("users").Doc(userID))
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return types.User{}, fmt.Errorf("%w: %s", ErrUserNotFound, userID)
		}
		return types.User{}, fmt.Errorf("failed to get user %s: %w", userID, err)
	}

	val, err := doc.DataAt("json")
	if err != nil {
		log.Ctx(ctx).WarnContext(ctx, "user doc missing json", slog.String("userID", userID))
		return types.User{}, fmt.Errorf("user %s missing json: %w", userID, err)
	}
	jsonStr, ok := val.(string)
	if !ok {
		log.Ctx(ctx).WarnContext(ctx, "user doc json not string", slog.String("userID", userID))
		return types.User{}, fmt.Errorf("user %s json not string", userID)
	}

	var user types.User
	if err := json.Unmarshal([]byte(jsonStr), &user); err != nil {
		return types.User{}, fmt.Errorf("failed to unmarshal user %s: %w", userID, err)
	}
	return user, nil
}

// UpsertPrices adds or updates multiple price records in the "monthly_prices" sub-collection of the site.
// Prices are grouped by month (YYYY-MM) and merged into monthly documents.
func (f *FirestoreProvider) UpsertPrices(ctx context.Context, siteID string, prices []types.Price, version int) error {
	ctx, span := storageTracer.Start(ctx, "firestore.UpsertPrices")
	var monthCount, unmarshalBytes, marshalBytes int
	var unmarshalDuration, marshalDuration time.Duration
	defer func() {
		span.SetAttributes(
			attribute.Int("monthCount", monthCount),
			attribute.Int("priceCount", len(prices)),
			attribute.Int("unmarshalBytes", unmarshalBytes),
			attribute.Int64("unmarshalDurationMs", unmarshalDuration.Milliseconds()),
			attribute.Int("marshalBytes", marshalBytes),
			attribute.Int64("marshalDurationMs", marshalDuration.Milliseconds()),
		)
		span.End()
	}()

	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if siteID == "" {
		return fmt.Errorf("siteID cannot be empty")
	}
	if len(prices) == 0 {
		return nil
	}

	coll, err := f.getCollection(siteID, "monthly_prices")
	if err != nil {
		return err
	}

	// Group incoming prices by month (UTC)
	byMonth := make(map[string][]types.Price)
	for _, p := range prices {
		if p.TSStart.IsZero() {
			return errors.New("price tsStart cannot be zero")
		}
		m := p.TSStart.UTC().Format("2006-01")
		byMonth[m] = append(byMonth[m], p)
	}

	months := make([]string, 0, len(byMonth))
	for m := range byMonth {
		months = append(months, m)
	}
	slices.Sort(months)
	monthCount = len(months)

	for _, m := range months {
		incoming := byMonth[m]
		docRef := coll.Doc(m)

		_, err := f.readModifyWriteDoc(ctx, docRef, func(doc *firestore.DocumentSnapshot) (map[string]any, error) {
			var existing types.SiteMonthlyPrices
			if doc != nil {
				val, err := doc.DataAt("json")
				if err != nil {
					return nil, fmt.Errorf("site monthly prices doc missing 'json' field: %w", err)
				}
				jsonStr, ok := val.(string)
				if !ok {
					return nil, fmt.Errorf("site monthly prices doc 'json' field is not string")
				}
				unmarshalBytes += len(jsonStr)
				unmarshalStart := time.Now()
				if err := json.Unmarshal([]byte(jsonStr), &existing); err != nil {
					return nil, fmt.Errorf("failed to unmarshal site monthly prices: %w", err)
				}
				unmarshalDuration += time.Since(unmarshalStart)
			}

			priceMap := make(map[int64]types.Price, len(existing.Prices)+len(incoming))
			for _, p := range existing.Prices {
				priceMap[p.TSStart.UTC().UnixNano()] = p
			}
			for _, p := range incoming {
				priceMap[p.TSStart.UTC().UnixNano()] = p
			}

			merged := make([]types.Price, 0, len(priceMap))
			for _, p := range priceMap {
				merged = append(merged, p)
			}
			slices.SortFunc(merged, func(a, b types.Price) int {
				return a.TSStart.Compare(b.TSStart)
			})

			var earliestDate, latestDate time.Time
			if len(merged) > 0 {
				earliestDate = merged[0].TSStart.UTC()
				latestDate = merged[len(merged)-1].TSStart.UTC()
			}

			monthStart, err := time.Parse("2006-01", m)
			if err != nil {
				return nil, fmt.Errorf("failed to parse month %s: %w", m, err)
			}
			nowTime := time.Now().UTC()
			monthly := types.SiteMonthlyPrices{
				TSMonthStart: monthStart,
				Prices:       merged,
			}

			marshalStart := time.Now()
			jsonBytes, err := json.Marshal(monthly)
			marshalDuration += time.Since(marshalStart)
			if err != nil {
				return nil, fmt.Errorf("failed to marshal site monthly prices: %w", err)
			}
			marshalBytes += len(jsonBytes)

			return map[string]any{
				"json":         string(jsonBytes),
				"earliestDate": earliestDate,
				"latestDate":   latestDate,
				"version":      version,
				"tsUpdated":    nowTime,
			}, nil
		})
		if err != nil {
			return fmt.Errorf("failed to upsert site monthly prices for month %s: %w", m, err)
		}
	}

	return nil
}

// GetPriceHistory retrieves price records within the specified time range for a site from monthly buckets.
func (f *FirestoreProvider) GetPriceHistory(ctx context.Context, siteID string, start, end time.Time) ([]types.Price, error) {
	ctx, span := storageTracer.Start(ctx, "firestore.GetPriceHistory")
	var docCount, jsonBytes int
	var unmarshalDuration time.Duration
	var prices []types.Price
	defer func() {
		span.SetAttributes(
			attribute.Int("docCount", docCount),
			attribute.Int("jsonBytes", jsonBytes),
			attribute.Int("priceCount", len(prices)),
			attribute.Int64("unmarshalDurationMs", unmarshalDuration.Milliseconds()),
		)
		span.End()
	}()

	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if !start.Before(end) {
		return nil, nil
	}

	coll, err := f.getCollection(siteID, "monthly_prices")
	if err != nil {
		return nil, err
	}

	startUTC := start.UTC()
	endUTC := end.UTC()
	queryStart := time.Date(startUTC.Year(), startUTC.Month(), 1, 0, 0, 0, 0, time.UTC)

	q := coll.
		Where("earliestDate", ">=", queryStart).
		Where("earliestDate", "<", endUTC).
		OrderBy("earliestDate", firestore.Asc)

	var docErr error
	err = f.queryDocsWithRetry(ctx, "GetPriceHistory", q, streamQueryOptions{ResumeWithCursor: true}, func(doc *firestore.DocumentSnapshot) error {
		val, err := doc.DataAt("json")
		if err != nil {
			log.Ctx(ctx).WarnContext(ctx, "price doc missing json", slog.String("docID", doc.Ref.ID), slog.String("siteID", siteID), slog.Any("err", err))
			docErr = fmt.Errorf("price document %s missing 'json' field: %w", doc.Ref.ID, err)
			return docErr
		}

		jsonStr, ok := val.(string)
		if !ok {
			log.Ctx(ctx).WarnContext(ctx, "price doc json not string", slog.String("docID", doc.Ref.ID), slog.String("siteID", siteID))
			docErr = fmt.Errorf("price document %s 'json' field is not string", doc.Ref.ID)
			return docErr
		}

		docCount++
		jsonBytes += len(jsonStr)
		unmarshalStart := time.Now()
		var monthly types.SiteMonthlyPrices
		if err := json.Unmarshal([]byte(jsonStr), &monthly); err != nil {
			unmarshalDuration += time.Since(unmarshalStart)
			log.Ctx(ctx).WarnContext(ctx, "failed to unmarshal price", slog.String("docID", doc.Ref.ID), slog.String("siteID", siteID), slog.Any("err", err))
			docErr = fmt.Errorf("failed to unmarshal price (id=%s): %w", doc.Ref.ID, err)
			return docErr
		}
		unmarshalDuration += time.Since(unmarshalStart)

		for _, p := range monthly.Prices {
			if !p.TSStart.Before(start) && p.TSStart.Before(end) {
				prices = append(prices, p)
			}
		}
		return nil
	})
	if err != nil {
		if docErr != nil {
			return nil, docErr
		}
		return nil, fmt.Errorf("error iterating prices: %w", err)
	}
	return prices, nil
}

// GetLatestPriceHistoryTime retrieves the timestamp of the last stored price record for a site from monthly buckets.
func (f *FirestoreProvider) GetLatestPriceHistoryTime(ctx context.Context, siteID string) (time.Time, int, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	coll, err := f.getCollection(siteID, "monthly_prices")
	if err != nil {
		return time.Time{}, 0, err
	}

	q := coll.
		OrderBy("latestDate", firestore.Desc).
		Limit(1)
	doc, err := f.queryFirstDocWithRetry(ctx, "GetLatestPriceHistoryTime", q)
	if err != nil {
		return time.Time{}, 0, fmt.Errorf("failed to get latest price doc: %w", err)
	}
	if doc == nil {
		return time.Time{}, 0, nil
	}

	var latestDate time.Time
	if val, err := doc.DataAt("latestDate"); err == nil {
		if t, ok := val.(time.Time); ok {
			latestDate = t
		}
	}

	// Read version if available (default 0)
	var version int
	if v, err := doc.DataAt("version"); err == nil {
		if vInt, ok := v.(int64); ok {
			version = int(vInt)
		}
	}

	if latestDate.IsZero() {
		if val, err := doc.DataAt("json"); err == nil {
			if jsonStr, ok := val.(string); ok {
				var monthly types.SiteMonthlyPrices
				if err := json.Unmarshal([]byte(jsonStr), &monthly); err == nil && len(monthly.Prices) > 0 {
					latestDate = monthly.Prices[len(monthly.Prices)-1].TSStart
				}
			}
		}
	}

	return latestDate, version, nil
}

// GetLatestWeatherTime retrieves the timestamp of the last stored weather record for a site, along with its update time.
func (f *FirestoreProvider) GetLatestWeatherTime(ctx context.Context, siteID string) (time.Time, time.Time, int, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	coll, err := f.getCollection(siteID, "weather")
	if err != nil {
		return time.Time{}, time.Time{}, 0, err
	}

	q := coll.
		OrderBy("tsDayStart", firestore.Desc).
		Limit(1)
	doc, err := f.queryFirstDocWithRetry(ctx, "GetLatestWeatherTime", q)
	if err != nil {
		return time.Time{}, time.Time{}, 0, fmt.Errorf("failed to get latest weather doc: %w", err)
	}
	if doc == nil {
		return time.Time{}, time.Time{}, 0, nil
	}

	ts, err := time.Parse("2006-01-02", doc.Ref.ID)
	if err != nil {
		return time.Time{}, time.Time{}, 0, fmt.Errorf("invalid weather doc id %s: %w", doc.Ref.ID, err)
	}

	// Read version if available (default 0)
	var version int
	if v, err := doc.DataAt("version"); err == nil {
		if vInt, ok := v.(int64); ok {
			version = int(vInt)
		}
	}

	// Read tsUpdated if available
	var tsUpdated time.Time
	if tUp, err := doc.DataAt("tsUpdated"); err == nil {
		if tTime, ok := tUp.(time.Time); ok {
			tsUpdated = tTime
		}
	}

	if tsUpdated.IsZero() {
		// Fallback to reading it from JSON
		if val, err := doc.DataAt("json"); err == nil {
			if jsonStr, ok := val.(string); ok {
				var w types.Weather
				if err := json.Unmarshal([]byte(jsonStr), &w); err == nil {
					tsUpdated = w.TSUpdated
				}
			}
		}
	}

	return ts, tsUpdated, version, nil
}

// CreateSite creates a new site document in the "sites" collection.
// It fails atomically if a document with the same siteID already exists,
// preventing race conditions.
func (f *FirestoreProvider) CreateSite(ctx context.Context, siteID string, site types.Site) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if siteID == "" {
		return errors.New("siteID cannot be empty")
	}
	siteJSON, err := json.Marshal(site)
	if err != nil {
		return fmt.Errorf("failed to marshal site %s: %w", siteID, err)
	}
	_, err = f.client.Collection("sites").Doc(siteID).Create(ctx, map[string]any{
		"json": string(siteJSON),
	})
	if err != nil {
		return fmt.Errorf("failed to create site %s: %w", siteID, err)
	}
	return nil
}

// UpdateSite updates a site document in the "sites" collection.
func (f *FirestoreProvider) UpdateSite(ctx context.Context, siteID string, site types.Site) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if siteID == "" {
		return errors.New("siteID cannot be empty")
	}
	siteJSON, err := json.Marshal(site)
	if err != nil {
		return fmt.Errorf("failed to marshal site %s: %w", siteID, err)
	}
	_, err = f.client.Collection("sites").Doc(siteID).Set(ctx, map[string]any{
		"json": string(siteJSON),
	}, firestore.MergeAll)
	if err != nil {
		return fmt.Errorf("failed to update site %s: %w", siteID, err)
	}
	return nil
}

// AddSitePermission atomically adds a permission entry to an existing site with optimistic concurrency.
// It returns ErrSiteNotFound if the site document does not exist, and is a no-op if perm.UserID is already present.
func (f *FirestoreProvider) AddSitePermission(ctx context.Context, siteID string, perm types.SitePermissions) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if siteID == "" {
		return errors.New("siteID cannot be empty")
	}
	if perm.UserID == "" {
		return errors.New("permission userID cannot be empty")
	}

	docRef := f.client.Collection("sites").Doc(siteID)
	_, err := f.readModifyWriteDoc(ctx, docRef, func(doc *firestore.DocumentSnapshot) (map[string]any, error) {
		if doc == nil {
			return nil, fmt.Errorf("%w: %s", ErrSiteNotFound, siteID)
		}

		val, err := doc.DataAt("json")
		if err != nil {
			return nil, fmt.Errorf("site %s missing json: %w", siteID, err)
		}
		jsonStr, ok := val.(string)
		if !ok {
			return nil, fmt.Errorf("site %s json not string", siteID)
		}
		var existing types.Site
		if err := json.Unmarshal([]byte(jsonStr), &existing); err != nil {
			return nil, fmt.Errorf("failed to unmarshal site %s: %w", siteID, err)
		}

		for _, p := range existing.Permissions {
			if p.UserID == perm.UserID {
				return nil, nil
			}
		}
		existing.Permissions = append(existing.Permissions, perm)

		siteJSON, err := json.Marshal(existing)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal site %s: %w", siteID, err)
		}
		return map[string]any{
			"json": string(siteJSON),
		}, nil
	})
	if err != nil {
		return fmt.Errorf("failed to add permission to site %s: %w", siteID, err)
	}
	return nil
}

// CreateUser creates a new user document in the "users" collection.
func (f *FirestoreProvider) CreateUser(ctx context.Context, user types.User) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if user.ID == "" {
		return errors.New("userID cannot be empty")
	}
	userJSON, err := json.Marshal(user) //nolint:gosec // persisting user record in Firestore
	if err != nil {
		return fmt.Errorf("failed to marshal user %s: %w", user.ID, err)
	}
	_, err = f.client.Collection("users").Doc(user.ID).Create(ctx, map[string]any{
		"json": string(userJSON),
	})
	if err != nil {
		return fmt.Errorf("failed to create user %s: %w", user.ID, err)
	}
	return nil
}

// UpdateUser updates an existing user document in the "users" collection.
func (f *FirestoreProvider) UpdateUser(ctx context.Context, user types.User) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if user.ID == "" {
		return errors.New("userID cannot be empty")
	}

	for i := range user.Subscriptions {
		if user.Subscriptions[i].ID == "" {
			h := sha256.Sum256([]byte(user.Subscriptions[i].Endpoint))
			user.Subscriptions[i].ID = hex.EncodeToString(h[:])
		}
	}
	subIDs := buildSubscriptionIDs(user.Subscriptions)

	userJSON, err := json.Marshal(user) //nolint:gosec // persisting user record in Firestore
	if err != nil {
		return fmt.Errorf("failed to marshal user %s: %w", user.ID, err)
	}
	_, err = f.client.Collection("users").Doc(user.ID).Set(ctx, map[string]any{
		"json":            string(userJSON),
		"subscriptionIDs": subIDs,
	}, firestore.MergeAll)
	if err != nil {
		return fmt.Errorf("failed to update user %s: %w", user.ID, err)
	}
	return nil
}

// ListUsers retrieves all users from the "users" collection.
func (f *FirestoreProvider) ListUsers(ctx context.Context) ([]types.User, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	var users []types.User
	err := f.queryDocsWithRetry(ctx, "ListUsers", f.client.Collection("users").Query, streamQueryOptions{
		Reset: func() { users = nil },
	}, func(doc *firestore.DocumentSnapshot) error {
		val, err := doc.DataAt("json")
		if err != nil {
			log.Ctx(ctx).WarnContext(ctx, "user doc missing json", slog.String("userID", doc.Ref.ID))
			return nil
		}
		jsonStr, ok := val.(string)
		if !ok {
			log.Ctx(ctx).WarnContext(ctx, "user doc json not string", slog.String("userID", doc.Ref.ID))
			return nil
		}

		var user types.User
		if err := json.Unmarshal([]byte(jsonStr), &user); err != nil {
			log.Ctx(ctx).WarnContext(ctx, "failed to unmarshal user", slog.String("userID", doc.Ref.ID), slog.Any("err", err))
			return nil
		}
		users = append(users, user)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("error iterating users: %w", err)
	}
	return users, nil
}

// GetAdminSettings retrieves global system configuration for admin functions.
func (f *FirestoreProvider) GetAdminSettings(ctx context.Context) (types.AdminSettings, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	doc, err := f.getDocWithRetry(ctx, f.client.Collection("admin").Doc("settings"))
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return types.AdminSettings{Aliases: make(map[string]string)}, nil
		}
		return types.AdminSettings{}, fmt.Errorf("failed to fetch admin settings: %w", err)
	}

	val, err := doc.DataAt("json")
	if err != nil {
		return types.AdminSettings{Aliases: make(map[string]string)}, nil
	}

	jsonStr, ok := val.(string)
	if !ok {
		return types.AdminSettings{}, fmt.Errorf("admin settings JSON is not a string")
	}

	var settings types.AdminSettings
	if err := json.Unmarshal([]byte(jsonStr), &settings); err != nil {
		return types.AdminSettings{}, fmt.Errorf("failed to unmarshal admin settings JSON: %w", err)
	}
	return settings, nil
}

// UpdateAdminSettings saves global system configuration for admin functions.
func (f *FirestoreProvider) UpdateAdminSettings(ctx context.Context, settings types.AdminSettings) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if settings.Aliases == nil {
		settings.Aliases = make(map[string]string)
	}

	jsonBytes, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("failed to marshal admin settings: %w", err)
	}

	_, err = f.client.Collection("admin").Doc("settings").Set(ctx, map[string]any{
		"json": string(jsonBytes),
	})
	if err != nil {
		return fmt.Errorf("failed to save admin settings: %w", err)
	}
	return nil
}

// GetFeatureConfig retrieves the per-environment feature flag configuration from the "features/{release}" document.
func (f *FirestoreProvider) GetFeatureConfig(ctx context.Context, release string) (feats.Config, time.Time, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if release == "" {
		return feats.Config{}, time.Time{}, errors.New("release cannot be empty")
	}

	doc, err := f.getDocWithRetry(ctx, f.client.Collection("features").Doc(release))
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return feats.Config{}, time.Time{}, nil
		}
		return feats.Config{}, time.Time{}, fmt.Errorf("failed to fetch feature config for %s: %w", release, err)
	}

	val, err := doc.DataAt("json")
	if err != nil {
		return feats.Config{}, time.Time{}, fmt.Errorf("feature config doc %s missing 'json' field: %w", release, err)
	}

	jsonStr, ok := val.(string)
	if !ok {
		return feats.Config{}, time.Time{}, fmt.Errorf("feature config doc %s 'json' field is not a string", release)
	}

	var cfg feats.Config
	if err := json.Unmarshal([]byte(jsonStr), &cfg); err != nil {
		return feats.Config{}, time.Time{}, fmt.Errorf("failed to unmarshal feature config for %s: %w", release, err)
	}
	return cfg, doc.UpdateTime, nil
}

// SetFeatureConfig saves the per-environment feature flag configuration to the "features/{release}" document.
// If updatedTime is non-zero, it ensures doc.UpdateTime matches updatedTime before writing.
func (f *FirestoreProvider) SetFeatureConfig(ctx context.Context, release string, config feats.Config, updatedTime time.Time) (time.Time, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if release == "" {
		return time.Time{}, errors.New("release cannot be empty")
	}

	jsonBytes, err := json.Marshal(config)
	if err != nil {
		return time.Time{}, fmt.Errorf("failed to marshal feature config: %w", err)
	}

	docRef := f.client.Collection("features").Doc(release)
	data := map[string]any{
		"json": string(jsonBytes),
	}

	if !updatedTime.IsZero() {
		wr, err := docRef.Update(ctx, mapToFirestoreUpdates(data), firestore.LastUpdateTime(updatedTime))
		if err != nil {
			c := status.Code(err)
			if c == codes.FailedPrecondition || c == codes.Aborted || c == codes.NotFound {
				return time.Time{}, fmt.Errorf("%w: expected %v: %w", ErrFeatureConfigConflict, updatedTime, err)
			}
			return time.Time{}, fmt.Errorf("failed to update feature config with precondition: %w", err)
		}
		return wr.UpdateTime, nil
	}

	wr, err := docRef.Set(ctx, data)
	if err != nil {
		return time.Time{}, fmt.Errorf("failed to save feature config for %s: %w", release, err)
	}
	return wr.UpdateTime, nil
}

// UpdateESSMockState saves the internal state of a mock ESS provider.

func (f *FirestoreProvider) UpdateESSMockState(ctx context.Context, siteID string, state types.ESSMockState) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	stateJSON, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("failed to marshal mock state %s: %w", siteID, err)
	}

	coll, err := f.getCollection(siteID, "mocks")
	if err != nil {
		return err
	}
	_, err = coll.Doc("mock_ess").Set(ctx, map[string]any{
		"json": string(stateJSON),
	}, firestore.MergeAll)
	if err != nil {
		return fmt.Errorf("failed to save mock state: %w", err)
	}
	return nil
}

// GetESSMockState retrieves the internal state of a mock ESS provider.
func (f *FirestoreProvider) GetESSMockState(ctx context.Context, siteID string) (types.ESSMockState, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	coll, err := f.getCollection(siteID, "mocks")
	if err != nil {
		return types.ESSMockState{}, err
	}
	doc, err := f.getDocWithRetry(ctx, coll.Doc("mock_ess"))
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return types.ESSMockState{}, nil
		}
		return types.ESSMockState{}, fmt.Errorf("failed to fetch mock state: %w", err)
	}
	val, err := doc.DataAt("json")
	if err != nil {
		log.Ctx(ctx).WarnContext(ctx, "mock state doc missing json", slog.String("siteID", siteID))
		return types.ESSMockState{}, fmt.Errorf("mock state %s missing json: %w", siteID, err)
	}
	jsonStr, ok := val.(string)
	if !ok {
		log.Ctx(ctx).WarnContext(ctx, "mock state doc json not string", slog.String("siteID", siteID))
		return types.ESSMockState{}, fmt.Errorf("mock state %s json not string", siteID)
	}

	var state types.ESSMockState
	if err := json.Unmarshal([]byte(jsonStr), &state); err != nil {
		return types.ESSMockState{}, fmt.Errorf("failed to unmarshal mock state %s: %w", siteID, err)
	}
	return state, nil
}

// InsertFeedback adds a new feedback record to the "feedback" collection.
func (f *FirestoreProvider) InsertFeedback(ctx context.Context, feedback types.Feedback) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if feedback.ID == "" {
		return errors.New("feedback ID cannot be empty")
	}
	jsonBytes, err := json.Marshal(feedback)
	if err != nil {
		return fmt.Errorf("failed to marshal feedback: %w", err)
	}

	coll := f.client.Collection("feedback")
	_, err = coll.Doc(feedback.ID).Set(ctx, map[string]any{
		"json": string(jsonBytes),
		"id":   feedback.ID,
	})
	if err != nil {
		return fmt.Errorf("failed to insert feedback: %w", err)
	}
	return nil
}

// ListFeedback retrieves feedback records, sorted by ID descending.
func (f *FirestoreProvider) ListFeedback(ctx context.Context, limit int, lastFeedbackID string) ([]types.Feedback, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if limit <= 0 {
		return nil, errors.New("limit must be greater than 0")
	}
	coll := f.client.Collection("feedback")

	q := coll.OrderBy("id", firestore.Desc).Limit(limit)
	if lastFeedbackID != "" {
		q = q.StartAfter(lastFeedbackID)
	}

	var feedbacks []types.Feedback
	err := f.queryDocsWithRetry(ctx, "ListFeedback", q, streamQueryOptions{
		Reset: func() { feedbacks = nil },
	}, func(doc *firestore.DocumentSnapshot) error {
		val, err := doc.DataAt("json")
		if err != nil {
			log.Ctx(ctx).WarnContext(ctx, "feedback doc missing json", slog.String("docID", doc.Ref.ID), slog.Any("err", err))
			return nil
		}

		jsonStr, ok := val.(string)
		if !ok {
			log.Ctx(ctx).WarnContext(ctx, "feedback doc json not string", slog.String("docID", doc.Ref.ID))
			return nil
		}

		var fb types.Feedback
		if err := json.Unmarshal([]byte(jsonStr), &fb); err != nil {
			log.Ctx(ctx).WarnContext(ctx, "failed to unmarshal feedback", slog.String("docID", doc.Ref.ID), slog.Any("err", err))
			return nil
		}
		feedbacks = append(feedbacks, fb)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("error iterating feedback: %w", err)
	}

	return feedbacks, nil
}

// UpsertUtilityPrices adds or updates multiple price records for a utility in the "monthly_prices" sub-collection.
// Prices are grouped by month (YYYY-MM) and merged into monthly documents.
func (f *FirestoreProvider) UpsertUtilityPrices(ctx context.Context, utilityID string, prices []types.PriceState, version int) error {
	ctx, span := storageTracer.Start(ctx, "firestore.UpsertUtilityPrices")
	var monthCount, unmarshalBytes, marshalBytes int
	var unmarshalDuration, marshalDuration time.Duration
	defer func() {
		span.SetAttributes(
			attribute.Int("monthCount", monthCount),
			attribute.Int("priceCount", len(prices)),
			attribute.Int("unmarshalBytes", unmarshalBytes),
			attribute.Int64("unmarshalDurationMs", unmarshalDuration.Milliseconds()),
			attribute.Int("marshalBytes", marshalBytes),
			attribute.Int64("marshalDurationMs", marshalDuration.Milliseconds()),
		)
		span.End()
	}()

	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if utilityID == "" {
		return errors.New("utilityID cannot be empty")
	}
	if len(prices) == 0 {
		return nil
	}

	coll := f.client.Collection("utilities").Doc(utilityID).Collection("monthly_prices")

	// Group incoming prices by month (UTC)
	byMonth := make(map[string][]types.PriceState)
	for _, p := range prices {
		if p.TSStart.IsZero() {
			return errors.New("price tsStart cannot be zero")
		}
		m := p.TSStart.UTC().Format("2006-01")
		byMonth[m] = append(byMonth[m], p)
	}

	months := make([]string, 0, len(byMonth))
	for m := range byMonth {
		months = append(months, m)
	}
	slices.Sort(months)
	monthCount = len(months)

	for _, m := range months {
		incoming := byMonth[m]
		docRef := coll.Doc(m)

		_, err := f.readModifyWriteDoc(ctx, docRef, func(doc *firestore.DocumentSnapshot) (map[string]any, error) {
			var existing types.UtilityMonthlyPrices
			if doc != nil {
				val, err := doc.DataAt("json")
				if err != nil {
					return nil, fmt.Errorf("utility monthly prices doc missing 'json' field: %w", err)
				}
				jsonStr, ok := val.(string)
				if !ok {
					return nil, fmt.Errorf("utility monthly prices doc 'json' field is not string")
				}
				unmarshalBytes += len(jsonStr)
				unmarshalStart := time.Now()
				if err := json.Unmarshal([]byte(jsonStr), &existing); err != nil {
					return nil, fmt.Errorf("failed to unmarshal utility monthly prices: %w", err)
				}
				unmarshalDuration += time.Since(unmarshalStart)
			}

			priceMap := make(map[int64]types.PriceState, len(existing.Prices)+len(incoming))
			for _, p := range existing.Prices {
				priceMap[p.TSStart.UTC().UnixNano()] = p
			}
			for _, p := range incoming {
				priceMap[p.TSStart.UTC().UnixNano()] = p
			}

			merged := make([]types.PriceState, 0, len(priceMap))
			for _, p := range priceMap {
				merged = append(merged, p)
			}
			slices.SortFunc(merged, func(a, b types.PriceState) int {
				return a.TSStart.Compare(b.TSStart)
			})

			var earliestDate, latestDate time.Time
			if len(merged) > 0 {
				earliestDate = merged[0].TSStart.UTC()
				latestDate = merged[len(merged)-1].TSStart.UTC()
			}

			monthStart, err := time.Parse("2006-01", m)
			if err != nil {
				return nil, fmt.Errorf("failed to parse month %s: %w", m, err)
			}
			nowTime := time.Now().UTC()
			monthly := types.UtilityMonthlyPrices{
				TSMonthStart: monthStart,
				Prices:       merged,
			}

			marshalStart := time.Now()
			jsonBytes, err := json.Marshal(monthly)
			marshalDuration += time.Since(marshalStart)
			if err != nil {
				return nil, fmt.Errorf("failed to marshal utility monthly prices: %w", err)
			}
			marshalBytes += len(jsonBytes)

			return map[string]any{
				"json":         string(jsonBytes),
				"earliestDate": earliestDate,
				"latestDate":   latestDate,
				"version":      version,
				"tsUpdated":    nowTime,
			}, nil
		})
		if err != nil {
			return fmt.Errorf("failed to upsert utility monthly prices for month %s: %w", m, err)
		}
	}

	return nil
}

// GetUtilityPrices retrieves price records within the specified time range for a utility from monthly buckets.
func (f *FirestoreProvider) GetUtilityPrices(ctx context.Context, utilityID string, start, end time.Time) ([]types.PriceState, error) {
	ctx, span := storageTracer.Start(ctx, "firestore.GetUtilityPrices")
	var docCount, jsonBytes int
	var unmarshalDuration time.Duration
	var prices []types.PriceState
	defer func() {
		span.SetAttributes(
			attribute.Int("docCount", docCount),
			attribute.Int("jsonBytes", jsonBytes),
			attribute.Int("priceCount", len(prices)),
			attribute.Int64("unmarshalDurationMs", unmarshalDuration.Milliseconds()),
		)
		span.End()
	}()

	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if utilityID == "" {
		return nil, errors.New("utilityID cannot be empty")
	}
	if !start.Before(end) {
		return nil, nil
	}

	coll := f.client.Collection("utilities").Doc(utilityID).Collection("monthly_prices")

	startUTC := start.UTC()
	endUTC := end.UTC()
	queryStart := time.Date(startUTC.Year(), startUTC.Month(), 1, 0, 0, 0, 0, time.UTC)

	q := coll.
		Where("earliestDate", ">=", queryStart).
		Where("earliestDate", "<", endUTC).
		OrderBy("earliestDate", firestore.Asc)

	err := f.queryDocsWithRetry(ctx, "GetUtilityPrices", q, streamQueryOptions{ResumeWithCursor: true}, func(doc *firestore.DocumentSnapshot) error {
		val, err := doc.DataAt("json")
		if err != nil {
			log.Ctx(ctx).WarnContext(ctx, "utility price doc missing json", slog.String("docID", doc.Ref.ID), slog.String("utilityID", utilityID), slog.Any("err", err))
			return nil
		}

		jsonStr, ok := val.(string)
		if !ok {
			log.Ctx(ctx).WarnContext(ctx, "utility price doc json not string", slog.String("docID", doc.Ref.ID), slog.String("utilityID", utilityID))
			return nil
		}

		docCount++
		jsonBytes += len(jsonStr)
		unmarshalStart := time.Now()
		var monthly types.UtilityMonthlyPrices
		if err := json.Unmarshal([]byte(jsonStr), &monthly); err != nil {
			unmarshalDuration += time.Since(unmarshalStart)
			log.Ctx(ctx).WarnContext(ctx, "failed to unmarshal utility prices", slog.String("docID", doc.Ref.ID), slog.String("utilityID", utilityID), slog.Any("err", err))
			return nil
		}
		unmarshalDuration += time.Since(unmarshalStart)

		for _, p := range monthly.Prices {
			if !p.TSStart.Before(start) && p.TSStart.Before(end) {
				prices = append(prices, p)
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("error iterating utility prices: %w", err)
	}
	return prices, nil
}

// UpsertInterest adds or updates an interest submission record in the "interest" collection.
// It uses the email as the document ID to ensure one record per email.
func (f *FirestoreProvider) UpsertInterest(ctx context.Context, submission types.InterestSubmission) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if submission.Email == "" {
		return fmt.Errorf("email cannot be empty for interest submission")
	}

	jsonBytes, err := json.Marshal(submission)
	if err != nil {
		return fmt.Errorf("failed to marshal interest submission: %w", err)
	}

	coll := f.client.Collection("interest")
	_, err = coll.Doc(submission.Email).Set(ctx, map[string]any{
		"json":      string(jsonBytes),
		"timestamp": submission.Timestamp,
	})
	if err != nil {
		return fmt.Errorf("failed to upsert interest submission: %w", err)
	}
	return nil
}

// ListInterest retrieves interest submissions, sorted by timestamp descending.
func (f *FirestoreProvider) ListInterest(ctx context.Context, limit int) ([]types.InterestSubmission, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if limit <= 0 {
		return nil, errors.New("limit must be greater than 0")
	}
	coll := f.client.Collection("interest")

	q := coll.OrderBy("timestamp", firestore.Desc).Limit(limit)

	var submissions []types.InterestSubmission
	err := f.queryDocsWithRetry(ctx, "ListInterest", q, streamQueryOptions{
		Reset: func() { submissions = nil },
	}, func(doc *firestore.DocumentSnapshot) error {
		val, err := doc.DataAt("json")
		if err != nil {
			log.Ctx(ctx).WarnContext(ctx, "interest doc missing json", slog.String("docID", doc.Ref.ID), slog.Any("err", err))
			return nil
		}

		jsonStr, ok := val.(string)
		if !ok {
			log.Ctx(ctx).WarnContext(ctx, "interest doc json not string", slog.String("docID", doc.Ref.ID))
			return nil
		}

		var sub types.InterestSubmission
		if err := json.Unmarshal([]byte(jsonStr), &sub); err != nil {
			log.Ctx(ctx).WarnContext(ctx, "failed to unmarshal interest submission", slog.String("docID", doc.Ref.ID), slog.Any("err", err))
			return nil
		}
		submissions = append(submissions, sub)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("error iterating interest submissions: %w", err)
	}

	return submissions, nil
}

// DeleteInterest removes an interest submission record from the "interest" collection.
func (f *FirestoreProvider) DeleteInterest(ctx context.Context, email string) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if email == "" {
		return fmt.Errorf("email cannot be empty for interest deletion")
	}

	coll := f.client.Collection("interest")
	_, err := coll.Doc(email).Delete(ctx)
	if err != nil {
		return fmt.Errorf("failed to delete interest submission: %w", err)
	}
	return nil
}

// GetHistorySummaries retrieves the monthly summaries that overlap with a range of dates.
// We do not discard any dates from the history summaries, even if they fall outside
// of [start, end)
func (f *FirestoreProvider) GetHistorySummaries(ctx context.Context, siteID string, start, end time.Time) ([]types.HistorySummary, error) {
	ctx, span := storageTracer.Start(ctx, "firestore.GetHistorySummaries")
	var docCount, jsonBytes int
	var unmarshalDuration time.Duration
	defer func() {
		span.SetAttributes(
			attribute.Int("docCount", docCount),
			attribute.Int("jsonBytes", jsonBytes),
			attribute.Int64("unmarshalDurationMs", unmarshalDuration.Milliseconds()),
		)
		span.End()
	}()

	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if !start.Before(end) {
		return nil, nil
	}

	coll, err := f.getCollection(siteID, "history_summary")
	if err != nil {
		return nil, err
	}

	// Each summary document covers at most one calendar month. Any summary with data overlapping
	// [start, end) must have earliestDate < end. To avoid scanning all prior history, we bound the
	// lower end to the 1st of start's month minus 14 hours (the maximum positive UTC offset,
	// covering Australia/Sydney +10/+11, Europe/London +1, and DST shifts) without stepping back
	// into the previous calendar month on localized day-1 queries. When a caller passes a UTC start
	// within the first 12 hours of the month (the maximum negative UTC offset, e.g. 2026-06-01T02:00:00Z
	// which is 2026-05-31 21:00 CDT in America/Chicago), we step back to the previous calendar month
	// so negative-UTC-offset sites still match the prior month's summary.
	// The alternative is calculating all of the months and then using GetAll but we would pay for
	// a lookup for each month even if the site has no data. By doing a query that can return nothing
	// we save Firestore reads.
	const (
		maxPositiveUTCOffset = 14 * time.Hour
		maxNegativeUTCOffset = 12 * time.Hour
	)
	loc := start.Location()
	if loc == nil {
		loc = time.UTC
	}
	monthStart := time.Date(start.Year(), start.Month(), 1, 0, 0, 0, 0, loc)
	queryStart := monthStart.Add(-maxPositiveUTCOffset)
	if loc == time.UTC && start.Sub(monthStart) < maxNegativeUTCOffset {
		queryStart = monthStart.AddDate(0, -1, 0)
	}

	q := coll.
		Where("earliestDate", ">=", queryStart).
		Where("earliestDate", "<", end).
		OrderBy("earliestDate", firestore.Asc)

	var summaries []types.HistorySummary
	var docErr error
	err = f.queryDocsWithRetry(ctx, "GetHistorySummaries", q, streamQueryOptions{ResumeWithCursor: true}, func(doc *firestore.DocumentSnapshot) error {
		val, err := doc.DataAt("json")
		if err != nil {
			docErr = fmt.Errorf("history summary doc %s missing 'json' field: %w", doc.Ref.ID, err)
			return docErr
		}

		jsonStr, ok := val.(string)
		if !ok {
			docErr = fmt.Errorf("history summary doc %s 'json' field is not a string", doc.Ref.ID)
			return docErr
		}

		docCount++
		jsonBytes += len(jsonStr)
		unmarshalStart := time.Now()
		var summary types.HistorySummary
		if err := json.Unmarshal([]byte(jsonStr), &summary); err != nil {
			unmarshalDuration += time.Since(unmarshalStart)
			docErr = fmt.Errorf("failed to unmarshal history summary for month %s: %w", doc.Ref.ID, err)
			return docErr
		}
		unmarshalDuration += time.Since(unmarshalStart)
		summaries = append(summaries, summary)
		return nil
	})
	if err != nil {
		if docErr != nil {
			return nil, docErr
		}
		return nil, fmt.Errorf("error iterating history summaries: %w", err)
	}

	slices.SortFunc(summaries, func(a, b types.HistorySummary) int {
		return a.TSMonthStart.Compare(b.TSMonthStart)
	})

	return summaries, nil
}

// UpdateHistorySummary reads the existing summary, merges it with newSummary (overwriting matching days), and saves it.
func (f *FirestoreProvider) UpdateHistorySummary(ctx context.Context, siteID string, month string, newSummary types.HistorySummary) (types.HistorySummary, error) {
	ctx, span := storageTracer.Start(ctx, "firestore.UpdateHistorySummary")
	var unmarshalBytes, marshalBytes int
	var unmarshalDuration, marshalDuration time.Duration
	defer func() {
		span.SetAttributes(
			attribute.Int("unmarshalBytes", unmarshalBytes),
			attribute.Int64("unmarshalDurationMs", unmarshalDuration.Milliseconds()),
			attribute.Int("marshalBytes", marshalBytes),
			attribute.Int64("marshalDurationMs", marshalDuration.Milliseconds()),
		)
		span.End()
	}()

	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	coll, err := f.getCollection(siteID, "history_summary")
	if err != nil {
		return types.HistorySummary{}, err
	}
	docRef := coll.Doc(month)

	var mergedSummary types.HistorySummary
	_, err = f.readModifyWriteDoc(ctx, docRef, func(doc *firestore.DocumentSnapshot) (map[string]any, error) {
		var existing types.HistorySummary
		if doc != nil {
			val, err := doc.DataAt("json")
			if err != nil {
				return nil, fmt.Errorf("history summary doc missing 'json' field: %w", err)
			}
			jsonStr, ok := val.(string)
			if !ok {
				return nil, fmt.Errorf("history summary doc 'json' field is not string")
			}
			unmarshalBytes += len(jsonStr)
			unmarshalStart := time.Now()
			if err := json.Unmarshal([]byte(jsonStr), &existing); err != nil {
				return nil, fmt.Errorf("failed to unmarshal history summary: %w", err)
			}
			unmarshalDuration += time.Since(unmarshalStart)
		}

		formatDayKey := func(ts time.Time, tz string) string {
			if l, err := common.LoadLocation(tz); err == nil {
				return ts.In(l).Format("2006-01-02")
			}
			return ts.Format("2006-01-02")
		}

		// Merge Energy data, favoring the newSummary's days.
		energyMap := make(map[string]types.DailyEnergyStats)
		for _, e := range existing.Energy {
			energyMap[formatDayKey(e.TSDayStart, e.TimeLocation)] = e
		}
		for _, e := range newSummary.Energy {
			energyMap[formatDayKey(e.TSDayStart, e.TimeLocation)] = e
		}
		var mergedEnergy []types.DailyEnergyStats
		for _, e := range energyMap {
			mergedEnergy = append(mergedEnergy, e)
		}
		slices.SortFunc(mergedEnergy, func(a, b types.DailyEnergyStats) int {
			return a.TSDayStart.Compare(b.TSDayStart)
		})

		// Merge Weather data, favoring the newSummary's days.
		weatherMap := make(map[string]types.Weather)
		for _, w := range existing.Weather {
			weatherMap[formatDayKey(w.TSDayStart, w.TimeLocation)] = w
		}
		for _, w := range newSummary.Weather {
			weatherMap[formatDayKey(w.TSDayStart, w.TimeLocation)] = w
		}
		var mergedWeather []types.Weather
		for _, w := range weatherMap {
			mergedWeather = append(mergedWeather, w)
		}
		slices.SortFunc(mergedWeather, func(a, b types.Weather) int {
			return a.TSDayStart.Compare(b.TSDayStart)
		})

		// Merge Actions summary data, favoring the newSummary's days.
		actionSummaryMap := make(map[string]types.DailyActionSummary)
		for _, a := range existing.Actions {
			aLoc := common.LoadLocationOr(a.TimeLocation, a.TSDayStart.Location())
			actionSummaryMap[a.TSDayStart.In(aLoc).Format("2006-01-02")] = a
		}
		for _, a := range newSummary.Actions {
			aLoc := common.LoadLocationOr(a.TimeLocation, a.TSDayStart.Location())
			actionSummaryMap[a.TSDayStart.In(aLoc).Format("2006-01-02")] = a
		}
		var mergedActions []types.DailyActionSummary
		for _, a := range actionSummaryMap {
			mergedActions = append(mergedActions, a)
		}
		slices.SortFunc(mergedActions, func(a, b types.DailyActionSummary) int {
			return a.TSDayStart.Compare(b.TSDayStart)
		})

		var monthStart time.Time
		if monthTime, err := time.Parse("2006-01", month); err == nil {
			monthStart = monthTime
		}

		mergedSummary = types.HistorySummary{
			TSMonthStart: monthStart,
			Energy:       mergedEnergy,
			Weather:      mergedWeather,
			Actions:      mergedActions,
		}

		// Compute earliestDate and latestDate across both Energy and Weather so weather-only
		// monthly summaries remain queryable via GetHistorySummaries while the server tracks
		// archived energy and weather dates separately for late ESS energy backfill.
		var latestDate, earliestDate time.Time
		updateBounds := func(ts time.Time) {
			if ts.IsZero() {
				return
			}
			if earliestDate.IsZero() || ts.Before(earliestDate) {
				earliestDate = ts
			}
			if latestDate.IsZero() || ts.After(latestDate) {
				latestDate = ts
			}
		}
		for _, day := range mergedSummary.Energy {
			updateBounds(day.TSDayStart)
		}
		for _, w := range mergedSummary.Weather {
			updateBounds(w.TSDayStart)
		}

		marshalStart := time.Now()
		jsonBytes, err := json.Marshal(mergedSummary)
		marshalDuration += time.Since(marshalStart)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal history summary: %w", err)
		}
		marshalBytes += len(jsonBytes)

		data := map[string]any{
			"json": string(jsonBytes),
		}
		if !latestDate.IsZero() {
			data["latestDate"] = latestDate
		}
		if !earliestDate.IsZero() {
			data["earliestDate"] = earliestDate
		}

		return data, nil
	})
	if err != nil {
		return types.HistorySummary{}, err
	}

	return mergedSummary, nil
}

// DeleteSite deletes a site document and recursively deletes all its associated subcollections using BulkWriter, with config deleted last.
func (f *FirestoreProvider) DeleteSite(ctx context.Context, siteID string) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if siteID == "" {
		return fmt.Errorf("siteID cannot be empty for site deletion")
	}

	// 1. Delete updateGroup field from config/settings so we don't accidentally run update anymore.
	configColl, err := f.getCollection(siteID, "config")
	if err != nil {
		return err
	}
	_, err = configColl.Doc("settings").Update(ctx, []firestore.Update{
		{Path: "updateGroup", Value: firestore.Delete},
	})
	if err != nil && status.Code(err) != codes.NotFound {
		log.Ctx(ctx).WarnContext(ctx, "failed to delete updateGroup field, proceeding with site deletion", slog.String("siteID", siteID), slog.Any("error", err))
	}

	// 2. Cleanup all of the collections, with config coming last
	subcollsIter := f.client.Collection("sites").Doc(siteID).Collections(ctx)
	var configCollRef *firestore.CollectionRef
	for {
		collRef, err := subcollsIter.Next()
		if errors.Is(err, iterator.Done) {
			break
		}
		if err != nil {
			return fmt.Errorf("failed to list subcollections: %w", err)
		}
		if collRef.ID == "config" {
			configCollRef = collRef
			continue
		}
		if err := f.deleteCollection(ctx, collRef); err != nil {
			return fmt.Errorf("failed to delete subcollection %s of site %s: %w", collRef.ID, siteID, err)
		}
	}
	if configCollRef != nil {
		if err := f.deleteCollection(ctx, configCollRef); err != nil {
			return fmt.Errorf("failed to delete config subcollection of site %s: %w", siteID, err)
		}
	}

	// 3. Delete the site document itself
	_, err = f.client.Collection("sites").Doc(siteID).Delete(ctx)
	if err != nil {
		return fmt.Errorf("failed to delete site document %s: %w", siteID, err)
	}

	return nil
}

// DeleteUser deletes the user document.
func (f *FirestoreProvider) DeleteUser(ctx context.Context, userID string) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if userID == "" {
		return fmt.Errorf("userID cannot be empty for user deletion")
	}
	_, err := f.client.Collection("users").Doc(userID).Delete(ctx)
	if err != nil {
		return fmt.Errorf("failed to delete user %s: %w", userID, err)
	}
	return nil
}

// deleteCollection deletes all documents in a collection using BulkWriter.
func (f *FirestoreProvider) deleteCollection(ctx context.Context, coll *firestore.CollectionRef) error {
	ctx, span := storageTracer.Start(ctx, "firestore.deleteCollection")
	var jobs []*firestore.BulkWriterJob
	defer func() {
		span.SetAttributes(
			attribute.String("collection", coll.ID),
			attribute.Int("docCount", len(jobs)),
			attribute.Bool("usedBulkWriter", true),
		)
		span.End()
	}()

	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	iter := coll.DocumentRefs(ctx)
	bw := f.client.BulkWriter(ctx)
	var endOnce sync.Once
	endBW := func() { endOnce.Do(func() { bw.End() }) }
	defer endBW()

	for {
		docRef, err := iter.Next()
		if errors.Is(err, iterator.Done) {
			break
		}
		if err != nil {
			return err
		}
		job, err := bw.Delete(docRef)
		if err != nil {
			return err
		}
		jobs = append(jobs, job)
	}
	endBW()
	for _, job := range jobs {
		if _, err := job.Results(); err != nil {
			return err
		}
	}
	return nil
}

func buildSubscriptionIDs(subs []types.PushSubscription) []string {
	subIDs := make([]string, 0, len(subs)*2)
	for _, s := range subs {
		if s.ID != "" {
			subIDs = append(subIDs, s.ID)
		}
		if s.Endpoint != "" {
			h := sha256.Sum256([]byte(s.Endpoint))
			hHex := hex.EncodeToString(h[:])
			if hHex != s.ID {
				subIDs = append(subIDs, hHex)
			}
		}
	}
	return subIDs
}

func docSubscriptionIDsMatch(doc *firestore.DocumentSnapshot, expected []string) bool {
	if doc == nil {
		return false
	}
	raw, err := doc.DataAt("subscriptionIDs")
	if err != nil || raw == nil {
		return len(expected) == 0
	}
	switch v := raw.(type) {
	case []string:
		return slices.Equal(v, expected)
	case []any:
		if len(v) != len(expected) {
			return false
		}
		for i, item := range v {
			s, ok := item.(string)
			if !ok || s != expected[i] {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// AddUserPushSubscription adds or updates a push subscription on a user with optimistic concurrency.
func (f *FirestoreProvider) AddUserPushSubscription(ctx context.Context, userID string, sub types.PushSubscription) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if userID == "" {
		return fmt.Errorf("userID cannot be empty")
	}
	docRef := f.client.Collection("users").Doc(userID)

	_, err := f.readModifyWriteDoc(ctx, docRef, func(doc *firestore.DocumentSnapshot) (map[string]any, error) {
		if doc == nil {
			return nil, fmt.Errorf("%w: %s", ErrUserNotFound, userID)
		}

		val, err := doc.DataAt("json")
		if err != nil {
			return nil, fmt.Errorf("user %s missing json: %w", userID, err)
		}
		jsonStr, ok := val.(string)
		if !ok {
			return nil, fmt.Errorf("user %s json is not a string", userID)
		}

		var user types.User
		if err := json.Unmarshal([]byte(jsonStr), &user); err != nil {
			return nil, fmt.Errorf("failed to unmarshal user %s: %w", userID, err)
		}

		subCopy := sub
		if subCopy.ID == "" {
			h := sha256.Sum256([]byte(subCopy.Endpoint))
			subCopy.ID = hex.EncodeToString(h[:])
		}

		// Update existing subscription or append
		found := false
		for i, existing := range user.Subscriptions {
			if existing.Endpoint == subCopy.Endpoint || (existing.ID != "" && existing.ID == subCopy.ID) {
				if subCopy.AppType == "" {
					subCopy.AppType = existing.AppType
				}
				if subCopy.UserAgent == "" {
					subCopy.UserAgent = existing.UserAgent
				}
				if subCopy.TSCreated.IsZero() {
					subCopy.TSCreated = existing.TSCreated
				}
				user.Subscriptions[i] = subCopy
				found = true
				break
			}
		}
		if !found {
			if len(user.Subscriptions) >= MaxUserPushSubscriptions {
				return nil, ErrMaxPushSubscriptionsExceeded
			}
			user.Subscriptions = append(user.Subscriptions, subCopy)
		}

		subIDs := buildSubscriptionIDs(user.Subscriptions)

		userJSON, err := json.Marshal(user) //nolint:gosec // persisting user record in Firestore
		if err != nil {
			return nil, fmt.Errorf("failed to marshal user %s: %w", userID, err)
		}

		return map[string]any{
			"json":            string(userJSON),
			"subscriptionIDs": subIDs,
		}, nil
	})
	return err
}

// RemoveUserPushSubscription removes a push subscription by endpoint from a user with optimistic concurrency.
// Saved per-site notification preferences in site.Notifications are preserved even when zero subscriptions remain.
func (f *FirestoreProvider) RemoveUserPushSubscription(ctx context.Context, userID string, endpoint string) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if userID == "" {
		return fmt.Errorf("userID cannot be empty")
	}
	docRef := f.client.Collection("users").Doc(userID)

	_, err := f.readModifyWriteDoc(ctx, docRef, func(doc *firestore.DocumentSnapshot) (map[string]any, error) {
		if doc == nil {
			return nil, fmt.Errorf("%w: %s", ErrUserNotFound, userID)
		}

		val, err := doc.DataAt("json")
		if err != nil {
			return nil, fmt.Errorf("user %s missing json: %w", userID, err)
		}
		jsonStr, ok := val.(string)
		if !ok {
			return nil, fmt.Errorf("user %s json is not a string", userID)
		}

		var user types.User
		if err := json.Unmarshal([]byte(jsonStr), &user); err != nil {
			return nil, fmt.Errorf("failed to unmarshal user %s: %w", userID, err)
		}

		origLen := len(user.Subscriptions)
		filtered := slices.DeleteFunc(user.Subscriptions, func(sub types.PushSubscription) bool {
			return sub.Endpoint == endpoint || sub.ID == endpoint
		})
		user.Subscriptions = filtered

		subIDs := buildSubscriptionIDs(user.Subscriptions)
		if len(filtered) == origLen && docSubscriptionIDsMatch(doc, subIDs) {
			return nil, nil
		}

		userJSON, err := json.Marshal(user) //nolint:gosec // persisting user record in Firestore
		if err != nil {
			return nil, fmt.Errorf("failed to marshal user %s: %w", userID, err)
		}

		return map[string]any{
			"json":            string(userJSON),
			"subscriptionIDs": subIDs,
		}, nil
	})
	return err
}

// ReplaceUserPushSubscription replaces a push subscription or removes it (if newSub is nil or has empty endpoint)
// by finding the user matching prevEndpoint (or its sha256 ID) and verifying prevAuth in constant time.
func (f *FirestoreProvider) ReplaceUserPushSubscription(
	ctx context.Context,
	prevEndpoint string,
	prevAuth string,
	newSub *types.PushSubscription,
) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if prevEndpoint == "" || prevAuth == "" {
		return fmt.Errorf("prevEndpoint and prevAuth are required")
	}

	prevHash := sha256.Sum256([]byte(prevEndpoint))
	prevID := hex.EncodeToString(prevHash[:])

	// Do not use Limit(1): multiple user documents can share a subscriptionIDs entry,
	// for example when two accounts subscribe from the same browser profile or from
	// legacy client-supplied subscription IDs.
	q := f.client.Collection("users").
		Where("subscriptionIDs", "array-contains", prevID)

	var candidateRefs []*firestore.DocumentRef
	sawAuthMismatch := false

	err := f.queryDocsWithRetry(ctx, "ReplaceUserPushSubscription", q, streamQueryOptions{
		Reset: func() {
			candidateRefs = nil
			sawAuthMismatch = false
		},
	}, func(doc *firestore.DocumentSnapshot) error {
		val, err := doc.DataAt("json")
		if err != nil {
			return nil
		}
		jsonStr, ok := val.(string)
		if !ok {
			return nil
		}
		var user types.User
		if err := json.Unmarshal([]byte(jsonStr), &user); err != nil {
			return nil
		}

		matchedDoc := false
		for _, existing := range user.Subscriptions {
			if existing.Endpoint == prevEndpoint {
				if subtle.ConstantTimeCompare([]byte(existing.Keys.Auth), []byte(prevAuth)) == 1 {
					matchedDoc = true
					break
				}
				sawAuthMismatch = true
			}
		}
		if matchedDoc {
			candidateRefs = append(candidateRefs, doc.Ref)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to query subscription by ID: %w", err)
	}

	updatedCount := 0

	for _, docRef := range candidateRefs {
		docUpdated := false

		_, err := f.readModifyWriteDoc(ctx, docRef, func(docSnap *firestore.DocumentSnapshot) (map[string]any, error) {
			docUpdated = false

			if docSnap == nil {
				return nil, nil
			}

			val, err := docSnap.DataAt("json")
			if err != nil {
				return nil, fmt.Errorf("missing user json: %w", err)
			}
			jsonStr, ok := val.(string)
			if !ok {
				return nil, fmt.Errorf("user json is not a string")
			}

			var user types.User
			if err := json.Unmarshal([]byte(jsonStr), &user); err != nil {
				return nil, fmt.Errorf("failed to unmarshal user: %w", err)
			}

			targetIndex := -1
			for i, existing := range user.Subscriptions {
				if existing.Endpoint == prevEndpoint {
					if subtle.ConstantTimeCompare([]byte(existing.Keys.Auth), []byte(prevAuth)) == 1 {
						targetIndex = i
						break
					}
					sawAuthMismatch = true
				}
			}
			if targetIndex == -1 {
				return nil, nil
			}

			if newSub != nil && newSub.Endpoint != "" {
				existing := user.Subscriptions[targetIndex]
				subCopy := *newSub
				if subCopy.ID == "" {
					h := sha256.Sum256([]byte(subCopy.Endpoint))
					subCopy.ID = hex.EncodeToString(h[:])
				}
				if subCopy.AppType == "" {
					subCopy.AppType = existing.AppType
				}
				if subCopy.UserAgent == "" {
					subCopy.UserAgent = existing.UserAgent
				}
				if subCopy.TSCreated.IsZero() {
					subCopy.TSCreated = existing.TSCreated
				}
				user.Subscriptions[targetIndex] = subCopy
				deduped := make([]types.PushSubscription, 0, len(user.Subscriptions))
				for i, s := range user.Subscriptions {
					if i != targetIndex && s.Endpoint == subCopy.Endpoint {
						continue
					}
					deduped = append(deduped, s)
				}
				user.Subscriptions = deduped
			} else {
				user.Subscriptions = append(user.Subscriptions[:targetIndex], user.Subscriptions[targetIndex+1:]...)
			}

			docUpdated = true

			subIDs := buildSubscriptionIDs(user.Subscriptions)

			userJSON, err := json.Marshal(user) //nolint:gosec // persisting user record in Firestore
			if err != nil {
				return nil, fmt.Errorf("failed to marshal user: %w", err)
			}

			return map[string]any{
				"json":            string(userJSON),
				"subscriptionIDs": subIDs,
			}, nil
		})
		if err != nil {
			return err
		}
		if docUpdated {
			updatedCount++
		}
	}

	if updatedCount == 0 {
		if sawAuthMismatch {
			return ErrPushSubscriptionAuthMismatch
		}
		return fmt.Errorf("%w: subscription %s", ErrUserNotFound, prevID)
	}

	return nil
}

// AddUserApp adds or updates a UserApp on a user with optimistic concurrency.
func (f *FirestoreProvider) AddUserApp(ctx context.Context, userID string, app types.UserApp) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if userID == "" {
		return errors.New("userID cannot be empty")
	}
	if app.ID == "" {
		return errors.New("app ID cannot be empty")
	}
	if app.SiteID == "" {
		return errors.New("app siteID cannot be empty")
	}
	docRef := f.client.Collection("users").Doc(userID)

	_, err := f.readModifyWriteDoc(ctx, docRef, func(doc *firestore.DocumentSnapshot) (map[string]any, error) {
		if doc == nil {
			return nil, fmt.Errorf("%w: %s", ErrUserNotFound, userID)
		}

		val, err := doc.DataAt("json")
		if err != nil {
			return nil, fmt.Errorf("user %s missing json: %w", userID, err)
		}
		jsonStr, ok := val.(string)
		if !ok {
			return nil, fmt.Errorf("user %s json is not a string", userID)
		}

		var user types.User
		if err := json.Unmarshal([]byte(jsonStr), &user); err != nil {
			return nil, fmt.Errorf("failed to unmarshal user %s: %w", userID, err)
		}

		found := false
		for i, existing := range user.Apps {
			if existing.ID == app.ID {
				user.Apps[i] = app
				found = true
				break
			}
		}
		if !found {
			user.Apps = append(user.Apps, app)
		}

		userJSON, err := json.Marshal(user) //nolint:gosec // persisting user record in Firestore
		if err != nil {
			return nil, fmt.Errorf("failed to marshal user %s: %w", userID, err)
		}

		return map[string]any{
			"json": string(userJSON),
		}, nil
	})
	return err
}

// RemoveUserApp removes a UserApp by ID and siteID from a user with optimistic concurrency.
func (f *FirestoreProvider) RemoveUserApp(ctx context.Context, userID string, siteID string, appID string) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if userID == "" {
		return errors.New("userID cannot be empty")
	}
	if siteID == "" {
		return errors.New("siteID cannot be empty")
	}
	if appID == "" {
		return errors.New("appID cannot be empty")
	}
	docRef := f.client.Collection("users").Doc(userID)

	_, err := f.readModifyWriteDoc(ctx, docRef, func(doc *firestore.DocumentSnapshot) (map[string]any, error) {
		if doc == nil {
			return nil, fmt.Errorf("%w: %s", ErrUserNotFound, userID)
		}

		val, err := doc.DataAt("json")
		if err != nil {
			return nil, fmt.Errorf("user %s missing json: %w", userID, err)
		}
		jsonStr, ok := val.(string)
		if !ok {
			return nil, fmt.Errorf("user %s json is not a string", userID)
		}

		var user types.User
		if err := json.Unmarshal([]byte(jsonStr), &user); err != nil {
			return nil, fmt.Errorf("failed to unmarshal user %s: %w", userID, err)
		}

		origLen := len(user.Apps)
		user.Apps = slices.DeleteFunc(user.Apps, func(existing types.UserApp) bool {
			return existing.ID == appID && existing.SiteID == siteID
		})
		if len(user.Apps) == origLen {
			return nil, fmt.Errorf("%w: %s", ErrAppNotFound, appID)
		}

		userJSON, err := json.Marshal(user) //nolint:gosec // persisting user record in Firestore
		if err != nil {
			return nil, fmt.Errorf("failed to marshal user %s: %w", userID, err)
		}

		return map[string]any{
			"json": string(userJSON),
		}, nil
	})
	return err
}

// ReplaceUserApp replaces an existing UserApp on a user with optimistic concurrency after verifying
// any preconditions configured in opts.
func (f *FirestoreProvider) ReplaceUserApp(ctx context.Context, userID string, newApp types.UserApp, opts ReplaceUserAppOptions) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if userID == "" {
		return errors.New("userID cannot be empty")
	}
	if newApp.ID == "" {
		return errors.New("app ID cannot be empty")
	}
	if newApp.SiteID == "" {
		return errors.New("app siteID cannot be empty")
	}
	docRef := f.client.Collection("users").Doc(userID)

	_, err := f.readModifyWriteDoc(ctx, docRef, func(doc *firestore.DocumentSnapshot) (map[string]any, error) {
		if doc == nil {
			return nil, fmt.Errorf("%w: %s", ErrUserNotFound, userID)
		}

		val, err := doc.DataAt("json")
		if err != nil {
			return nil, fmt.Errorf("user %s missing json: %w", userID, err)
		}
		jsonStr, ok := val.(string)
		if !ok {
			return nil, fmt.Errorf("user %s json is not a string", userID)
		}

		var user types.User
		if err := json.Unmarshal([]byte(jsonStr), &user); err != nil {
			return nil, fmt.Errorf("failed to unmarshal user %s: %w", userID, err)
		}

		targetIdx := -1
		for i, existing := range user.Apps {
			if existing.ID == newApp.ID {
				targetIdx = i
				break
			}
		}
		if targetIdx == -1 {
			return nil, fmt.Errorf("%w: %s", ErrAppNotFound, newApp.ID)
		}

		existing := user.Apps[targetIdx]
		if existing.SiteID != newApp.SiteID {
			return nil, fmt.Errorf("%w: %s", ErrAppConflict, newApp.ID)
		}
		if opts.ExpectedPendingCodeHash != nil && subtle.ConstantTimeCompare([]byte(existing.PendingCodeHash), []byte(*opts.ExpectedPendingCodeHash)) != 1 {
			return nil, fmt.Errorf("%w: %s", ErrAppConflict, newApp.ID)
		}

		user.Apps[targetIdx] = newApp

		userJSON, err := json.Marshal(user) //nolint:gosec // persisting user record in Firestore
		if err != nil {
			return nil, fmt.Errorf("failed to marshal user %s: %w", userID, err)
		}

		return map[string]any{
			"json": string(userJSON),
		}, nil
	})
	return err
}

const maxRevokedSessions = 50

// RevokeUserSession adds a revoked session nonce to a user's record and prunes expired entries.
func (f *FirestoreProvider) RevokeUserSession(ctx context.Context, userID string, revoked types.RevokedSession) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if userID == "" {
		return errors.New("userID cannot be empty")
	}
	if revoked.Nonce == "" {
		return errors.New("revoked session nonce cannot be empty")
	}
	docRef := f.client.Collection("users").Doc(userID)

	_, err := f.readModifyWriteDoc(ctx, docRef, func(doc *firestore.DocumentSnapshot) (map[string]any, error) {
		if doc == nil {
			return nil, fmt.Errorf("%w: %s", ErrUserNotFound, userID)
		}

		val, err := doc.DataAt("json")
		if err != nil {
			return nil, fmt.Errorf("user %s missing json: %w", userID, err)
		}
		jsonStr, ok := val.(string)
		if !ok {
			return nil, fmt.Errorf("user %s json is not a string", userID)
		}

		var user types.User
		if err := json.Unmarshal([]byte(jsonStr), &user); err != nil {
			return nil, fmt.Errorf("failed to unmarshal user %s: %w", userID, err)
		}

		now := time.Now().UTC()
		filtered := make([]types.RevokedSession, 0, len(user.RevokedSessions)+1)
		for _, existing := range user.RevokedSessions {
			if !existing.TSExpires.After(now) {
				continue
			}
			if existing.Nonce == revoked.Nonce {
				continue
			}
			filtered = append(filtered, existing)
		}
		if revoked.TSExpires.After(now) {
			filtered = append(filtered, revoked)
		}

		if len(filtered) > maxRevokedSessions {
			slices.SortFunc(filtered, func(a, b types.RevokedSession) int {
				return a.TSExpires.Compare(b.TSExpires)
			})
			filtered = filtered[len(filtered)-maxRevokedSessions:]
		}
		user.RevokedSessions = filtered

		userJSON, err := json.Marshal(user) //nolint:gosec // persisting user record in Firestore
		if err != nil {
			return nil, fmt.Errorf("failed to marshal user %s: %w", userID, err)
		}

		return map[string]any{
			"json": string(userJSON),
		}, nil
	})
	return err
}

// UpdateSiteNotificationSettings updates notification preferences for a specific user on a site's settings with optimistic concurrency.
// If settings is an empty struct (types.UserNotificationSettings{}), the user's notification entry is deleted.
func (f *FirestoreProvider) UpdateSiteNotificationSettings(ctx context.Context, siteID string, userID string, settings types.UserNotificationSettings) error {
	if siteID == "" {
		return fmt.Errorf("siteID cannot be empty")
	}
	if userID == "" {
		return fmt.Errorf("userID cannot be empty")
	}

	_, _, _, err := f.UpdateSettings(ctx, siteID, func(s types.Settings, ver int) (types.Settings, int, bool, error) {
		if reflect.DeepEqual(settings, types.UserNotificationSettings{}) {
			if len(s.Notifications) == 0 {
				return s, ver, false, nil
			}
			if _, exists := s.Notifications[userID]; !exists {
				return s, ver, false, nil
			}
			delete(s.Notifications, userID)
			if len(s.Notifications) == 0 {
				s.Notifications = nil
			}
		} else {
			if s.Notifications != nil {
				if existing, exists := s.Notifications[userID]; exists && reflect.DeepEqual(existing, settings) {
					return s, ver, false, nil
				}
			} else {
				s.Notifications = make(map[string]types.UserNotificationSettings)
			}
			s.Notifications[userID] = settings
		}

		return s, ver, true, nil
	})
	return err
}

// GetNotificationLogs retrieves notification logs for a site within the [start, end) time range.
func (f *FirestoreProvider) GetNotificationLogs(ctx context.Context, siteID string, start, end time.Time) ([]types.NotificationLog, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if siteID == "" {
		return nil, fmt.Errorf("siteID cannot be empty")
	}
	coll, err := f.getCollection(siteID, "notification_logs")
	if err != nil {
		return nil, err
	}

	startUTC := start.UTC()
	endUTC := end.UTC()
	if !startUTC.Before(endUTC) {
		return nil, nil
	}

	// Notification log documents cover a calendar month and are partitioned strictly in UTC
	// (document IDs are 'YYYY-MM' in UTC, with earliestDate and latestDate stored in UTC).
	// Because everything is in UTC, there are no site timezone differences that could cause a log
	// with TSCreated >= startUTC to reside in a preceding month. Thus, queryStart is simply the 1st
	// of startUTC's month at 00:00:00 UTC without ever needing to look back to the previous month.
	queryStart := time.Date(startUTC.Year(), startUTC.Month(), 1, 0, 0, 0, 0, time.UTC)

	q := coll.
		Where("earliestDate", ">=", queryStart).
		Where("earliestDate", "<", endUTC).
		OrderBy("earliestDate", firestore.Asc)

	var allLogs []types.NotificationLog
	err = f.queryDocsWithRetry(ctx, "GetNotificationLogs", q, streamQueryOptions{ResumeWithCursor: true}, func(doc *firestore.DocumentSnapshot) error {
		val, err := doc.DataAt("json")
		if err != nil {
			log.Ctx(ctx).WarnContext(ctx, "notification logs doc missing json", slog.String("docID", doc.Ref.ID), slog.String("siteID", siteID), slog.Any("err", err))
			return nil
		}
		jsonStr, ok := val.(string)
		if !ok {
			log.Ctx(ctx).WarnContext(ctx, "notification logs doc json not string", slog.String("docID", doc.Ref.ID), slog.String("siteID", siteID))
			return nil
		}
		var monthlyLogs types.MonthlyNotificationLogs
		if err := json.Unmarshal([]byte(jsonStr), &monthlyLogs); err != nil {
			log.Ctx(ctx).WarnContext(ctx, "failed to unmarshal notification logs", slog.String("docID", doc.Ref.ID), slog.String("siteID", siteID), slog.Any("err", err))
			return nil
		}
		for _, l := range monthlyLogs.Logs {
			if !l.TSCreated.Before(startUTC) && l.TSCreated.Before(endUTC) {
				allLogs = append(allLogs, l)
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("error iterating notification logs: %w", err)
	}

	slices.SortFunc(allLogs, func(a, b types.NotificationLog) int {
		return a.TSCreated.Compare(b.TSCreated)
	})

	return allLogs, nil
}

// AppendNotificationLogs appends notification log entries to the monthly log documents with optimistic concurrency.
func (f *FirestoreProvider) AppendNotificationLogs(ctx context.Context, siteID string, logEntries []types.NotificationLog) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if siteID == "" {
		return fmt.Errorf("siteID cannot be empty")
	}
	if len(logEntries) == 0 {
		return nil
	}
	coll, err := f.getCollection(siteID, "notification_logs")
	if err != nil {
		return err
	}

	nowUTC := time.Now().UTC()
	byMonth := make(map[string][]types.NotificationLog)
	monthStarts := make(map[string]time.Time)
	for _, logEntry := range logEntries {
		ts := logEntry.TSCreated.UTC()
		if ts.IsZero() {
			ts = nowUTC
			logEntry.TSCreated = ts
		}
		month := ts.Format("2006-01")
		byMonth[month] = append(byMonth[month], logEntry)
		if _, ok := monthStarts[month]; !ok {
			monthStarts[month] = time.Date(ts.Year(), ts.Month(), 1, 0, 0, 0, 0, time.UTC)
		}
	}

	months := make([]string, 0, len(byMonth))
	for month := range byMonth {
		months = append(months, month)
	}
	slices.Sort(months)

	for _, month := range months {
		incoming := byMonth[month]
		monthStart := monthStarts[month]
		docRef := coll.Doc(month)

		_, err = f.readModifyWriteDoc(ctx, docRef, func(doc *firestore.DocumentSnapshot) (map[string]any, error) {
			var monthlyLogs types.MonthlyNotificationLogs
			if doc == nil {
				monthlyLogs = types.MonthlyNotificationLogs{
					TSMonthStart: monthStart,
					Logs:         []types.NotificationLog{},
				}
			} else {
				val, err := doc.DataAt("json")
				if err != nil {
					return nil, fmt.Errorf("notification logs doc missing json: %w", err)
				}
				jsonStr, ok := val.(string)
				if !ok {
					return nil, fmt.Errorf("notification logs doc json not string")
				}
				if err := json.Unmarshal([]byte(jsonStr), &monthlyLogs); err != nil {
					return nil, fmt.Errorf("failed to unmarshal monthly notification logs: %w", err)
				}
			}

			for _, logEntry := range incoming {
				found := false
				if logEntry.ID != "" {
					for i, existing := range monthlyLogs.Logs {
						if existing.ID == logEntry.ID {
							monthlyLogs.Logs[i] = logEntry
							found = true
							break
						}
					}
				}
				if !found {
					monthlyLogs.Logs = append(monthlyLogs.Logs, logEntry)
				}
			}

			var earliestDate, latestDate time.Time
			if len(monthlyLogs.Logs) > 0 {
				earliestDate = monthlyLogs.Logs[0].TSCreated.UTC()
				latestDate = monthlyLogs.Logs[0].TSCreated.UTC()
				for _, l := range monthlyLogs.Logs {
					if l.TSCreated.Before(earliestDate) {
						earliestDate = l.TSCreated.UTC()
					}
					if l.TSCreated.After(latestDate) {
						latestDate = l.TSCreated.UTC()
					}
				}
			}

			jsonBytes, err := json.Marshal(monthlyLogs)
			if err != nil {
				return nil, fmt.Errorf("failed to marshal monthly notification logs: %w", err)
			}

			data := map[string]any{
				"json": string(jsonBytes),
			}
			if !earliestDate.IsZero() {
				data["earliestDate"] = earliestDate
			}
			if !latestDate.IsZero() {
				data["latestDate"] = latestDate
			}

			return data, nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// RecordNotificationClick marks a notification log entry as clicked with optimistic concurrency.
func (f *FirestoreProvider) RecordNotificationClick(
	ctx context.Context,
	siteID string,
	month string,
	logID string,
	clickedAt time.Time,
) error {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()

	if siteID == "" {
		return fmt.Errorf("siteID cannot be empty")
	}
	coll, err := f.getCollection(siteID, "notification_logs")
	if err != nil {
		return err
	}

	ts := clickedAt.UTC()
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	if month == "" {
		return fmt.Errorf("month cannot be empty")
	}
	docRef := coll.Doc(month)

	_, err = f.readModifyWriteDoc(ctx, docRef, func(doc *firestore.DocumentSnapshot) (map[string]any, error) {
		if doc == nil {
			return nil, nil
		}

		val, err := doc.DataAt("json")
		if err != nil {
			return nil, fmt.Errorf("notification logs doc missing json: %w", err)
		}
		jsonStr, ok := val.(string)
		if !ok {
			return nil, fmt.Errorf("notification logs doc json not string")
		}

		var monthlyLogs types.MonthlyNotificationLogs
		if err := json.Unmarshal([]byte(jsonStr), &monthlyLogs); err != nil {
			return nil, fmt.Errorf("failed to unmarshal monthly notification logs: %w", err)
		}

		found := false
		for i, entry := range monthlyLogs.Logs {
			if entry.ID == logID {
				if entry.Clicked {
					return nil, nil
				}
				monthlyLogs.Logs[i].Clicked = true
				monthlyLogs.Logs[i].TSClicked = ts
				found = true
				break
			}
		}
		if !found {
			return nil, nil
		}

		jsonBytes, err := json.Marshal(monthlyLogs)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal monthly notification logs: %w", err)
		}

		return map[string]any{
			"json": string(jsonBytes),
		}, nil
	})
	return err
}
