package sitedebug

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/raterudder/raterudder/pkg/feats"
	"github.com/raterudder/raterudder/pkg/storage"
	"github.com/raterudder/raterudder/pkg/types"
)

// EnsureDefaultDBEnv sets default Firestore environment variables when unset so
// local debugging binaries connect to the raterudder Firestore project by default.
func EnsureDefaultDBEnv() {
	if os.Getenv("FIRESTORE_PROJECT_ID") == "" {
		_ = os.Setenv("FIRESTORE_PROJECT_ID", "raterudder")
	}
	if os.Getenv("STORAGE_PROVIDER") == "" {
		_ = os.Setenv("STORAGE_PROVIDER", "firestore")
	}
}

// SiteSettingsResult holds a site's settings along with migration metadata.
type SiteSettingsResult struct {
	Settings        types.Settings
	OriginalVersion int
	MigratedVersion int
	Migrated        bool
	UpdatedAt       time.Time
}

// LoadSiteSettings fetches site settings from storage and applies in-memory
// types.MigrateSettings (matching Server.migrateAndDecryptSettings) without
// mutating Firestore.
func LoadSiteSettings(ctx context.Context, db storage.Database, siteID string) (SiteSettingsResult, error) {
	settings, version, updatedAt, err := db.GetSettings(ctx, siteID)
	if err != nil {
		return SiteSettingsResult{}, err
	}

	res := SiteSettingsResult{
		Settings:        settings,
		OriginalVersion: version,
		MigratedVersion: version,
		UpdatedAt:       updatedAt,
	}

	if version < types.CurrentSettingsVersion {
		release := settings.Release
		if release == "" {
			release = "production"
		}
		migratedSettings, changed, migErr := types.MigrateSettings(settings, version, release)
		if migErr != nil {
			return res, fmt.Errorf("settings loaded (v%d) but in-memory migration failed: %w", version, migErr)
		}
		if changed {
			res.Settings = migratedSettings
			res.MigratedVersion = types.CurrentSettingsVersion
			res.Migrated = true
		}
	}

	return res, nil
}

// ParseFeatureOverrides parses a comma-separated list of flag=bool overrides
// (e.g. "solarModelV2=true,notifications=false").
func ParseFeatureOverrides(spec string) (map[string]bool, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, nil
	}
	out := make(map[string]bool)
	for _, entry := range strings.Split(spec, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		kv := strings.SplitN(entry, "=", 2)
		if len(kv) != 2 {
			return nil, fmt.Errorf("invalid feature override %q (expected name=true|false)", entry)
		}
		name := strings.TrimSpace(kv[0])
		val, err := strconv.ParseBool(strings.TrimSpace(kv[1]))
		if err != nil {
			return nil, fmt.Errorf("invalid boolean value for feature %q: %w", name, err)
		}
		out[name] = val
	}
	return out, nil
}

// LoadSiteFeatures loads feature flag rules for release (defaulting to
// settingsRelease or "production") from Firestore, attaches evaluated flags for
// siteID to ctx, and applies any explicit CLI overrides.
func LoadSiteFeatures(
	ctx context.Context,
	db storage.Database,
	siteID string,
	featuresEnv string,
	settingsRelease string,
	overrides map[string]bool,
) (context.Context, map[string]bool, string, error) {
	release := strings.TrimSpace(featuresEnv)
	if release == "" {
		release = strings.TrimSpace(settingsRelease)
	}
	if release == "" {
		release = "production"
	}

	var loadErr error
	var eval *feats.Evaluator
	if db != nil {
		cfg, _, err := db.GetFeatureConfig(ctx, release)
		if err != nil {
			loadErr = fmt.Errorf("failed to load feature config for release %q: %w", release, err)
		} else {
			eval = feats.NewEvaluator(cfg)
		}
	}

	ctx = eval.WithSite(ctx, siteID)

	if len(overrides) > 0 {
		defined := feats.Defined()
		for name, val := range overrides {
			flag, ok := defined[name]
			if !ok {
				return ctx, feats.All(ctx), release, fmt.Errorf("unknown feature flag %q", name)
			}
			ctx = flag.With(ctx, val)
		}
	}

	return ctx, feats.All(ctx), release, loadErr
}
