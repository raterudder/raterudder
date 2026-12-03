package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/levenlabs/go-lflag"
	"github.com/raterudder/raterudder/pkg/feats"
	"github.com/raterudder/raterudder/pkg/types"
)

const (
	MaxUserPushSubscriptions = 10
)

var (
	ErrUserNotFound                 = errors.New("user not found")
	ErrSiteNotFound                 = errors.New("site not found")
	ErrAppNotFound                  = errors.New("app not found")
	ErrAppConflict                  = errors.New("app conflict: cannot overwrite")
	ErrSettingsConflict             = errors.New("settings conflict: cannot overwrite")
	ErrFeatureConfigConflict        = errors.New("feature config conflict: cannot overwrite")
	ErrMaxPushSubscriptionsExceeded = errors.New("maximum number of push subscriptions exceeded")
	ErrPushSubscriptionAuthMismatch = errors.New("invalid subscription authentication secret")
)

// SettingsMutator mutates the current settings and version during an atomic read-modify-write.
// Return save=false (with err=nil) to leave stored settings unchanged without writing.
type SettingsMutator func(current types.Settings, version int) (updated types.Settings, newVersion int, save bool, err error)

// Database defines the interface for persisting data and retrieving settings.
type Database interface {
	// Settings
	GetSettings(ctx context.Context, siteID string) (types.Settings, int, time.Time, error)
	SetSettings(ctx context.Context, siteID string, settings types.Settings, version int, updatedTime time.Time) (time.Time, error)
	UpdateSettings(ctx context.Context, siteID string, mutate SettingsMutator) (types.Settings, int, time.Time, error)
	ListSitesSettings(ctx context.Context, release string, updateGroup []int) (map[string]types.Settings, map[string]int, map[string]time.Time, error)

	// Data Persistence
	// UpsertPrices adds or updates multiple price records.
	UpsertPrices(ctx context.Context, siteID string, prices []types.Price, version int) error
	// UpsertUtilityPrices adds or updates multiple price records for a utility.
	UpsertUtilityPrices(ctx context.Context, utilityID string, prices []types.PriceState, version int) error
	InsertAction(ctx context.Context, siteID string, action types.Action) error
	// UpsertEnergyHistories adds or updates multiple energy history records.
	UpsertEnergyHistories(ctx context.Context, siteID string, stats []types.DailyEnergyStats, version int) error
	UpsertWeather(ctx context.Context, siteID string, weather []types.Weather, version int) error
	UpdateESSMockState(ctx context.Context, siteID string, state types.ESSMockState) error
	GetESSMockState(ctx context.Context, siteID string) (types.ESSMockState, error)

	// History
	GetPriceHistory(ctx context.Context, siteID string, start, end time.Time) ([]types.Price, error)
	// GetUtilityPrices retrieves price records within the specified time range for a utility.
	GetUtilityPrices(ctx context.Context, utilityID string, start, end time.Time) ([]types.PriceState, error)
	GetActionHistory(ctx context.Context, siteID string, start, end time.Time) ([]types.Action, error)
	GetLatestAction(ctx context.Context, siteID string) (*types.Action, error)
	GetEnergyHistory(ctx context.Context, siteID string, start, end time.Time) ([]types.DailyEnergyStats, error)
	GetWeather(ctx context.Context, siteID string, start, end time.Time) ([]types.Weather, error)
	GetLatestEnergyHistoryTime(ctx context.Context, siteID string) (time.Time, int, error)
	GetLatestPriceHistoryTime(ctx context.Context, siteID string) (time.Time, int, error)
	GetLatestWeatherTime(ctx context.Context, siteID string) (time.Time, time.Time, int, error)

	// History summaries
	GetHistorySummaries(ctx context.Context, siteID string, start, end time.Time) ([]types.HistorySummary, error)
	UpdateHistorySummary(ctx context.Context, siteID string, month string, newSummary types.HistorySummary) (types.HistorySummary, error)

	// Sites & Users
	GetSite(ctx context.Context, siteID string) (types.Site, error)
	ListSites(ctx context.Context) ([]types.Site, error)
	CreateSite(ctx context.Context, siteID string, site types.Site) error
	UpdateSite(ctx context.Context, siteID string, site types.Site) error
	AddSitePermission(ctx context.Context, siteID string, perm types.SitePermissions) error
	DeleteSite(ctx context.Context, siteID string) error
	GetUser(ctx context.Context, userID string) (types.User, error)
	CreateUser(ctx context.Context, user types.User) error
	UpdateUser(ctx context.Context, user types.User) error
	RevokeUserSession(ctx context.Context, userID string, revoked types.RevokedSession) error
	DeleteUser(ctx context.Context, userID string) error
	ListUsers(ctx context.Context) ([]types.User, error)
	GetAdminSettings(ctx context.Context) (types.AdminSettings, error)
	UpdateAdminSettings(ctx context.Context, settings types.AdminSettings) error

	// Feature Flags
	GetFeatureConfig(ctx context.Context, release string) (feats.Config, time.Time, error)
	SetFeatureConfig(ctx context.Context, release string, config feats.Config, updatedTime time.Time) (time.Time, error)

	// Feedback
	InsertFeedback(ctx context.Context, feedback types.Feedback) error
	ListFeedback(ctx context.Context, limit int, lastFeedbackID string) ([]types.Feedback, error)

	// Interest
	UpsertInterest(ctx context.Context, submission types.InterestSubmission) error
	ListInterest(ctx context.Context, limit int) ([]types.InterestSubmission, error)
	DeleteInterest(ctx context.Context, email string) error

	// Notifications
	AddUserPushSubscription(ctx context.Context, userID string, sub types.PushSubscription) error
	RemoveUserPushSubscription(ctx context.Context, userID string, endpoint string) error
	ReplaceUserPushSubscription(ctx context.Context, prevEndpoint, prevAuth string, newSub *types.PushSubscription) error
	UpdateSiteNotificationSettings(ctx context.Context, siteID string, userID string, settings types.UserNotificationSettings) error
	GetNotificationLogs(ctx context.Context, siteID string, start, end time.Time) ([]types.NotificationLog, error)
	AppendNotificationLogs(ctx context.Context, siteID string, logs []types.NotificationLog) error
	RecordNotificationClick(ctx context.Context, siteID string, month string, logID string, clickedAt time.Time) error

	// Apps
	AddUserApp(ctx context.Context, userID string, app types.UserApp) error
	RemoveUserApp(ctx context.Context, userID string, siteID string, appID string) error
	ReplaceUserApp(ctx context.Context, userID string, newApp types.UserApp, opts ReplaceUserAppOptions) error

	// Lifecycle
	Ping(ctx context.Context) error
	Close() error
}

// ReplaceUserAppOptions configures optional precondition checks when replacing an existing UserApp.
type ReplaceUserAppOptions struct {
	ExpectedPendingCodeHash *string
}

// databaseWrapper wraps the underlying Database implementation deferred until flags are configured.
type databaseWrapper struct {
	Database
}

// Unwrap returns the underlying concrete Database implementation.
func (w *databaseWrapper) Unwrap() Database {
	return w.Database
}

// Unwrap returns the underlying concrete Database implementation if db is wrapped.
func Unwrap(db Database) Database {
	if u, ok := db.(interface{ Unwrap() Database }); ok {
		return u.Unwrap()
	}
	return db
}

// Configured sets up the Storage provider based on flags.
func Configured() Database {
	provider := lflag.String("storage-provider", "firestore", "Storage provider to use (available: firestore)")

	var p databaseWrapper

	fs := configuredFirestore()

	lflag.Do(func() {
		switch *provider {
		case "firestore":
			if err := fs.Validate(); err != nil {
				panic(fmt.Sprintf("firestore validation failed: %v", err))
			}
			p.Database = fs
			if err := fs.Init(context.Background()); err != nil {
				panic(fmt.Sprintf("firestore init failed: %v", err))
			}
		default:
			panic(fmt.Sprintf("unknown storage provider: %s", *provider))
		}
	})

	return &p
}
