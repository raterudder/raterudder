package server

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/NYTimes/gziphandler"
	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/levenlabs/go-lflag"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/raterudder/raterudder/pkg/common"
	"github.com/raterudder/raterudder/pkg/controller"
	"github.com/raterudder/raterudder/pkg/ess"
	"github.com/raterudder/raterudder/pkg/feats"
	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/storage"
	"github.com/raterudder/raterudder/pkg/types"
	"github.com/raterudder/raterudder/pkg/utility"
	"github.com/raterudder/raterudder/pkg/weather"
	"github.com/raterudder/raterudder/web"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/sync/singleflight"
	"golang.org/x/time/rate"
)

var serverTracer = otel.Tracer("github.com/raterudder/raterudder/pkg/server")

const (
	authTokenCookie           = "auth_token"
	sessionTokenCookie        = "session_token"
	SiteIDAll                 = "ALL"
	maxHTTPHeaderBytes        = 64 << 10
	maxMediaTypeSegmentLength = 127
)

var errInvalidMediaType = errors.New("invalid media type")

type contextKey string

const (
	siteIDContextKey             contextKey = "siteID"
	siteContextKey               contextKey = "site"
	allUserSitesContextKey       contextKey = "allUserSites"
	userContextKey               contextKey = "user"
	userToRegisterContextKey     contextKey = "userToRegister"
	updateSpecificAuthContextKey contextKey = "updateSpecificAuth"
	sessionDataContextKey        contextKey = "sessionData"
)

// tokenVerifier is a function that validates a Google or Apple ID Token.
type tokenVerifier func(ctx context.Context, rawIDToken string) (*oidc.IDToken, error)

// Server handles the HTTP API and control logic for the RateRudder system.
// It orchestrates interactions between the utility provider, ESS, and storage.
type Server struct {
	utilities  *utility.Map
	ess        *ess.Map
	storage    storage.Database
	controller *controller.Controller
	weather    weather.Service

	listenAddr      string
	boundAddrMu     sync.RWMutex
	boundListenAddr string
	devProxy        string
	httpServer      *http.Server

	updateSpecificEmail    string
	updateSpecificAudience string
	updateOIDCVerifier     tokenVerifier
	adminEmails            []string
	oidcAudiences          map[string]string
	oidcVerifiers          map[string]tokenVerifier
	newOIDCProvider        func(context.Context, string) (*oidc.Provider, error)
	onWarmOIDCDone         func()
	oidcMu                 sync.RWMutex
	oidcProviders          map[string]*oidc.Provider
	oidcProviderGroup      singleflight.Group
	bypassAuth             bool
	encryptionKey          string
	sessionEncryptionKey   string
	appsEncryptionKey      string
	sessionDuration        time.Duration
	release                string
	featuresEnvironment    string
	serverName             string
	webCacheDuration       time.Duration
	webImageCacheDuration  time.Duration
	showHidden             bool

	clientLimiters         sync.Map
	cimdCache              sync.Map
	cimdFetchGroup         singleflight.Group
	cimdHTTPClient         *http.Client
	pushHTTPClient         *http.Client
	generalRateLimit       rate.Limit
	generalBurst           int
	sensitiveRateLimit     rate.Limit
	sensitiveBurst         int
	browserReportRateLimit rate.Limit
	browserReportBurst     int
	nowFunc                func() time.Time

	vapidKey            *ecdsa.PrivateKey
	vapidPublicKey      string
	vapidSubject        string
	gridOutageDelay     time.Duration
	pushDispatchTimeout time.Duration
	settingsSyncTimeout time.Duration
	weatherRetryDelay   time.Duration
	setModesRetryDelay  time.Duration

	featsMu           sync.RWMutex
	featsFetchMu      sync.Mutex
	featsEvaluator    *feats.Evaluator
	featsUpdatedAt    time.Time
	featsFetchedAt    time.Time
	featsRetryBackoff time.Duration

	mcpServerOnce sync.Once
	mcpServer     *mcp.Server

	mcpHandlerOnce sync.Once
	mcpHandler     http.Handler

	mcpToolsMu       sync.Mutex
	mcpTools         []*mcp.Tool
	listMCPToolsFunc func(context.Context) ([]*mcp.Tool, error)
}

// Configured initializes the Server with dependencies.
// It uses lflag to register command-line flags for configuration.
func Configured(u *utility.Map, e *ess.Map, s storage.Database) *Server {
	srv := &Server{
		utilities:  u,
		ess:        e,
		storage:    s,
		controller: controller.NewController(),
		weather:    weather.Configured(),
		serverName: "raterudder",
	}
	revision := os.Getenv("K_REVISION")
	if revision != "" {
		srv.serverName = revision
	}

	// get the port from PORT when running in cloud run
	port := os.Getenv("PORT")
	if port == "" {
		// otherwise default to 8080
		port = "8080"
	}

	listenAddr := lflag.String("http-listen", ":"+port, "HTTP server listen address")
	devProxy := lflag.String("dev-proxy", "", "Address of the dev server (e.g. http://localhost:5173)")
	updateSpecificEmail := lflag.String("update-specific-email", "", "email to validate for /api/update and /api/updateSites")
	adminEmails := lflag.String("admin-emails", "", "comma-delimited list of email addresses allowed to update settings via IAP")
	oidcAudience := lflag.String("oidc-audience", "", "token to use for id tokens audience to validate")
	oidcAudiences := map[string]string{}
	lflag.JSON(&oidcAudiences, "oidc-audiences", oidcAudiences, "JSON map of provider (google/apple) to audience/client ID")
	updateSpecificAudience := lflag.String("update-specific-audience", "", "Google-specific legacy audience to validate for /api/update")
	showHidden := lflag.Bool("show-hidden", false, "Expose hidden providers in lists via the API")
	encryptionKey := lflag.RequiredString("credentials-encryption-key", "Key for encrypting credentials")
	sessionEncryptionKey := lflag.RequiredString("session-encryption-key", "Key for encrypting session cookies (32 bytes)")
	appsEncryptionKey := lflag.String("apps-encryption-key", "", "Key for encrypting connected app tokens and OAuth state (32 bytes)")
	sessionDuration := lflag.Duration("session-duration", 7*24*time.Hour, "Session lifetime duration (default 7 days)")
	release := lflag.String("release", "production", "Release environment (production or staging)")
	featuresEnvironment := lflag.String("features-environment", "", "Optional environment override for feature flags (defaults to release)")
	webCacheDuration := lflag.Duration("web-cache-duration", 0, "Duration to cache web files (e.g. 1h, 5m). 0 means no cache.")
	webImageCacheDuration := lflag.Duration("web-image-cache-duration", 0, "Duration to cache web image assets (e.g. 30d, 720h). 0 means no cache.")
	generalRateLimitPerMin := lflag.Int("general-rate-limit", 30, "General rate limit per minute per IP")
	sensitiveRateLimitPerMin := lflag.Int("sensitive-rate-limit", 5, "Sensitive rate limit per minute per IP")
	browserReportRateLimitPerMin := lflag.Int("browser-report-rate-limit", 5, "Browser report rate limit per minute per IP")
	vapidPrivateKey := lflag.String("vapid-private-key", "", "Base64 ECDSA P-256 private key for Web Push")
	vapidSubject := lflag.String("vapid-subject", "", "VAPID subject (mailto: or https://)")

	lflag.Do(func() {
		srv.listenAddr = *listenAddr
		srv.devProxy = *devProxy
		srv.updateSpecificEmail = *updateSpecificEmail
		if *vapidPrivateKey != "" {
			priv, pub, err := parseVAPIDPrivateKey(*vapidPrivateKey)
			if err != nil {
				log.Ctx(context.Background()).Error("failed to parse vapid-private-key", slog.Any("error", err))
				os.Exit(1)
			}
			srv.vapidKey = priv
			srv.vapidPublicKey = pub
			if *vapidSubject == "" {
				log.Ctx(context.Background()).Error("--vapid-subject is required when using --vapid-private-key")
				os.Exit(1)
			}
			srv.vapidSubject = *vapidSubject
		} else {
			log.Ctx(context.Background()).Info("notifications disabled: -vapid-private-key not configured")
		}
		if *adminEmails != "" {
			srv.adminEmails = strings.Split(*adminEmails, ",")
			for i, email := range srv.adminEmails {
				srv.adminEmails[i] = strings.TrimSpace(email)
			}
		}
		if err := srv.configureOIDC(context.Background(), oidcAudiences, *oidcAudience, *updateSpecificAudience, oidc.NewProvider); err != nil {
			os.Exit(1)
		}
		srv.showHidden = *showHidden
		srv.release = *release
		srv.featuresEnvironment = *featuresEnvironment
		srv.webCacheDuration = *webCacheDuration
		srv.webImageCacheDuration = *webImageCacheDuration

		if len(*encryptionKey) != 32 {
			log.Ctx(context.Background()).Error("credentials-encryption-key must be 32 characters")
			os.Exit(1)
		}
		srv.encryptionKey = *encryptionKey
		_ = os.Unsetenv("CREDENTIALS_ENCRYPTION_KEY")

		if len(*sessionEncryptionKey) != 32 {
			log.Ctx(context.Background()).Error("session-encryption-key must be 32 characters")
			os.Exit(1)
		}
		srv.sessionEncryptionKey = *sessionEncryptionKey
		_ = os.Unsetenv("SESSION_ENCRYPTION_KEY")
		srv.sessionDuration = *sessionDuration

		if *appsEncryptionKey != "" {
			if len(*appsEncryptionKey) != 32 {
				log.Ctx(context.Background()).Error("apps-encryption-key must be 32 characters")
				os.Exit(1)
			}
			srv.appsEncryptionKey = *appsEncryptionKey
			_ = os.Unsetenv("APPS_ENCRYPTION_KEY")
		} else {
			log.Ctx(context.Background()).Info("connected apps disabled: -apps-encryption-key not configured")
		}

		if srv.devProxy != "" && len(srv.oidcAudiences) == 0 && len(srv.adminEmails) == 0 {
			srv.bypassAuth = true
		}

		srv.generalRateLimit = rate.Every(time.Minute / time.Duration(*generalRateLimitPerMin))
		srv.generalBurst = *generalRateLimitPerMin
		srv.sensitiveRateLimit = rate.Every(time.Minute / time.Duration(*sensitiveRateLimitPerMin))
		srv.sensitiveBurst = *sensitiveRateLimitPerMin
		srv.browserReportRateLimit = rate.Every(time.Minute / time.Duration(*browserReportRateLimitPerMin))
		srv.browserReportBurst = *browserReportRateLimitPerMin
		srv.startCleanupStaleMapKeys()
	})

	return srv
}

func (s *Server) configureOIDC(
	ctx context.Context,
	oidcAudiences map[string]string,
	oidcAudience string,
	updateSpecificAudience string,
	newProvider func(context.Context, string) (*oidc.Provider, error),
) error {
	if newProvider == nil {
		newProvider = oidc.NewProvider
	}

	if len(oidcAudiences) > 0 {
		for n := range oidcAudiences {
			if !isUserOIDCClient(n) {
				log.Ctx(ctx).Error("unsupported oidc audience client", slog.String("client", n))
				return fmt.Errorf("unsupported oidc audience client: %s", n)
			}
		}
	} else if oidcAudience != "" {
		oidcAudiences = map[string]string{
			"google": oidcAudience,
		}
	} else {
		oidcAudiences = nil
	}

	s.oidcMu.Lock()
	defer s.oidcMu.Unlock()

	s.newOIDCProvider = newProvider
	s.oidcAudiences = oidcAudiences
	s.updateSpecificAudience = updateSpecificAudience
	s.oidcProviders = nil
	s.oidcVerifiers = make(map[string]tokenVerifier)
	s.updateOIDCVerifier = nil
	return nil
}

func (s *Server) startCleanupStaleMapKeys() {
	go func() {
		for {
			time.Sleep(time.Minute)
			s.cleanupStaleMapKeys()
		}
	}()
}

func (s *Server) cleanupStaleMapKeys() {
	s.cleanupStaleLimiters()
	s.cleanupExpiredCIMDCache()
}

func (s *Server) setupHandler() http.Handler {
	apiMux := http.NewServeMux()
	apiMux.HandleFunc("POST /api/update", s.handleUpdate)
	apiMux.HandleFunc("POST /api/updateSites", s.handleUpdateSites)
	apiMux.HandleFunc("GET /api/history/prices", s.handleHistoryPrices)
	apiMux.HandleFunc("GET /api/history/energy", s.handleHistoryEnergy)
	apiMux.HandleFunc("GET /api/history/actions", s.handleHistoryActions)
	apiMux.HandleFunc("GET /api/history/savings", s.handleHistorySavings)
	apiMux.HandleFunc("GET /api/history/actionsAndSavings", s.handleHistoryActionsAndSavings)
	apiMux.HandleFunc("GET /api/settings", s.handleGetSettings)
	apiMux.HandleFunc("POST /api/settings", s.handleUpdateSettings)
	apiMux.HandleFunc("POST /api/delete/site", s.handleDeleteSite)
	apiMux.HandleFunc("POST /api/delete/user", s.handleDeleteUser)
	apiMux.HandleFunc("GET /api/auth/status", s.handleAuthStatus)
	apiMux.HandleFunc("POST /api/auth/login", s.handleLogin)
	apiMux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	apiMux.HandleFunc("POST /api/auth/acceptTerms", s.handleAcceptTerms)
	apiMux.HandleFunc("GET /api/forecast", s.handleForecast)
	apiMux.HandleFunc("POST /api/join", s.handleJoin)
	apiMux.HandleFunc("GET /api/list/utilities", s.handleListUtilities)
	apiMux.HandleFunc("GET /api/utility/periods", s.handleGetPeriods)
	apiMux.HandleFunc("GET /api/list/ess", s.handleListESS)
	apiMux.HandleFunc("POST /api/ess/stage", s.handleESSStage)
	apiMux.HandleFunc("GET /api/list/sites", s.handleListSites)
	apiMux.HandleFunc("POST /api/site/alias", s.handleSetSiteAlias)
	apiMux.HandleFunc("GET /api/list/userSites", s.handleListUserSites)
	apiMux.HandleFunc("GET /api/list/features", s.handleListFeatures)
	apiMux.HandleFunc("POST /api/features", s.handleUpdateFeatures)
	apiMux.HandleFunc("POST /api/feedback", s.handleSubmitFeedback)
	apiMux.HandleFunc("GET /api/list/feedback", s.handleListFeedback)
	apiMux.HandleFunc("POST /api/interest", s.handleSubmitInterest)
	apiMux.HandleFunc("GET /api/list/interest", s.handleListInterest)
	apiMux.HandleFunc("POST /api/report/browser", s.handleReportBrowser)
	apiMux.HandleFunc("GET /api/tesla/register", s.handleTeslaRegister)
	apiMux.HandleFunc("GET /api/notifications/vapidPublicKey", s.handleGetVAPIDPublicKey)
	apiMux.HandleFunc("GET /api/notifications/subscriptions", s.handleGetNotificationSubscriptions)
	apiMux.HandleFunc("POST /api/notifications/subscribe", s.handleSubscribe)
	apiMux.HandleFunc("POST /api/notifications/unsubscribe", s.handleUnsubscribe)
	apiMux.HandleFunc("POST /api/notifications/replace", s.handleReplaceSubscription)
	apiMux.HandleFunc("POST /api/settings/notifications", s.handleUpdateNotificationSettings)
	apiMux.HandleFunc("POST /api/notifications/click", s.handleNotificationClick)
	apiMux.HandleFunc("GET /api/apps", s.handleListApps)
	apiMux.HandleFunc("POST /api/apps/new", s.handleNewApp)
	apiMux.HandleFunc("POST /api/apps/revoke", s.handleRevokeApp)
	apiMux.HandleFunc("GET /api/oauth/client", s.handleOAuthClientInfo)
	apiMux.HandleFunc("POST /api/oauth/approve", s.handleOAuthApprove)
	apiMux.HandleFunc("GET /api/agent/summary", s.handleAgentSummary)

	mux := http.NewServeMux()
	// limit request body to 1MB to prevent DoS
	mux.Handle("/api/", otelhttp.NewHandler(
		s.traceResponseHeaderMiddleware(
			http.MaxBytesHandler(
				s.rateLimitMiddleware(
					common.CtxFromRequestMiddleware(
						s.crossOriginProtectionMiddleware(
							s.authMiddleware(apiMux),
						),
					),
				),
				1048576,
			),
		),
		"api",
		otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string {
			return r.Method + " " + r.URL.Path
		}),
	))
	mux.HandleFunc("GET /.well-known/appspecific/com.tesla.3p.public-key.pem", s.handleTeslaPublicKey)
	mux.Handle("/.well-known/oauth-authorization-server", s.rateLimitMiddleware(
		common.CtxFromRequestMiddleware(
			s.publicOAuthAndMCPCORSMiddleware("GET, OPTIONS", http.HandlerFunc(s.handleOAuthServerMetadata)),
		),
	))
	mux.Handle("/.well-known/oauth-protected-resource", s.rateLimitMiddleware(
		common.CtxFromRequestMiddleware(
			s.publicOAuthAndMCPCORSMiddleware("GET, OPTIONS", http.HandlerFunc(s.handleOAuthProtectedResource)),
		),
	))
	mux.Handle("/.well-known/oauth-protected-resource/mcp", s.rateLimitMiddleware(
		common.CtxFromRequestMiddleware(
			s.publicOAuthAndMCPCORSMiddleware("GET, OPTIONS", http.HandlerFunc(s.handleOAuthProtectedResource)),
		),
	))
	mux.Handle("/oauth/register", http.MaxBytesHandler(
		s.rateLimitMiddleware(
			common.CtxFromRequestMiddleware(
				s.publicOAuthAndMCPCORSMiddleware("POST, OPTIONS", http.HandlerFunc(s.handleOAuthRegister)),
			),
		),
		1048576,
	))
	mux.Handle("/oauth/token", http.MaxBytesHandler(
		s.rateLimitMiddleware(
			common.CtxFromRequestMiddleware(
				s.publicOAuthAndMCPCORSMiddleware("POST, OPTIONS", http.HandlerFunc(s.handleOAuthToken)),
			),
		),
		1048576,
	))
	mux.Handle("/mcp", http.MaxBytesHandler(
		s.rateLimitMiddleware(
			common.CtxFromRequestMiddleware(
				s.publicOAuthAndMCPCORSMiddleware("POST, OPTIONS", s.mcpRouteHandler()),
			),
		),
		1048576,
	))

	// serve the web frontend, either from the embedded filesystem or from the dev server
	if s.devProxy != "" {
		u, err := url.Parse(s.devProxy)
		if err != nil {
			panic(fmt.Errorf("invalid dev-proxy url (%s): %w", s.devProxy, err))
		}
		mux.Handle("/", httputil.NewSingleHostReverseProxy(u))
	} else {
		distFS, err := fs.Sub(web.DistFS, "dist")
		if err != nil {
			panic(fmt.Errorf("failed to get web dist fs: %w", err))
		}
		fileServer := http.FileServer(http.FS(distFS))
		mux.Handle("/", s.webHandler(distFS, fileServer))
	}
	mux.HandleFunc("/healthz", s.handleHealthz)
	return s.revisionMiddleware(gziphandler.GzipHandler(s.securityHeadersMiddleware(mux)))
}

func (s *Server) traceResponseHeaderMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if sc := trace.SpanContextFromContext(r.Context()); sc.HasTraceID() && sc.IsSampled() {
			w.Header().Set("X-Trace-Id", sc.TraceID().String())
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) getSiteID(r *http.Request) string {
	if siteID, ok := r.Context().Value(siteIDContextKey).(string); ok {
		return siteID
	}
	// we want to have a stack trace when this happens
	panic("no siteID in context")
}

func (s *Server) getSiteFromContext(r *http.Request) (types.Site, bool) {
	if site, ok := r.Context().Value(siteContextKey).(types.Site); ok {
		return site, true
	}
	return types.Site{}, false
}

func (s *Server) getAllUserSites(r *http.Request) []types.UserSite {
	if sites, ok := r.Context().Value(allUserSitesContextKey).([]types.UserSite); ok {
		return sites
	}
	return nil
}

func (s *Server) getUser(r *http.Request) types.User {
	if user, ok := r.Context().Value(userContextKey).(types.User); ok {
		return user
	}
	return types.User{}
}

func (s *Server) getUpdateSpecificAuth(r *http.Request) bool {
	if auth, ok := r.Context().Value(updateSpecificAuthContextKey).(bool); ok {
		return auth
	}
	return false
}

func (s *Server) boundAddr() string {
	s.boundAddrMu.RLock()
	defer s.boundAddrMu.RUnlock()
	return s.boundListenAddr
}

// Run starts the HTTP server and blocks until the context is canceled or an error occurs.
// It also handles graceful shutdown when the context is done.
func (s *Server) Run(ctx context.Context) error {
	bgCtx, cancelBg := context.WithCancel(ctx)
	defer cancelBg()

	// Warm OIDC providers once in parallel with initial feature flag loading so neither blocks the other.
	go s.warmOIDC(bgCtx)
	// Load feature flags (blocking up to featsFetchTimeout) and keep retrying in the background if it fails.
	s.retryFeatsUntilLoaded(bgCtx)
	if ctx.Err() != nil {
		return nil
	}

	s.httpServer = &http.Server{
		Addr:              s.listenAddr,
		Handler:           s.setupHandler(),
		ReadTimeout:       15 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,   // Prevent slowloris attacks
		WriteTimeout:      600 * time.Second, // Some requests like handleSitesUpdate take a while
		IdleTimeout:       15 * time.Second,
		MaxHeaderBytes:    maxHTTPHeaderBytes,
	}

	ln, err := net.Listen("tcp", s.listenAddr)
	if err != nil {
		return fmt.Errorf("server error: %w", err)
	}
	addr := ln.Addr().String()
	s.boundAddrMu.Lock()
	s.boundListenAddr = addr
	s.boundAddrMu.Unlock()

	// use a channel to capture server errors
	errChan := make(chan error, 1)
	go func() {
		defer close(errChan)
		log.Ctx(ctx).InfoContext(ctx, "starting server", slog.String("addr", addr))
		if err := s.httpServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errChan <- err
		}
	}()

	select {
	case <-ctx.Done():
		// Context canceled, shut down gracefully
		log.Ctx(ctx).InfoContext(ctx, "shutting down server")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.httpServer.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("server shutdown failed: %w", err)
		}
		return nil
	case err := <-errChan:
		return fmt.Errorf("server error: %w", err)
	}
}

func writeJSONError(w http.ResponseWriter, msg string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(struct {
		Error string `json:"error"`
	}{Error: msg}); err != nil {
		slog.Warn("failed to write error response", slog.Any("error", err))
		panic(http.ErrAbortHandler)
	}
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if s.storage == nil {
		log.Ctx(r.Context()).ErrorContext(r.Context(), "health check failed: storage not configured")
		writeJSONError(w, "database health check failed", http.StatusServiceUnavailable)
		return
	}
	if err := s.storage.Ping(r.Context()); err != nil {
		log.Ctx(r.Context()).ErrorContext(r.Context(), "health check failed: database ping failed", slog.Any("error", err))
		writeJSONError(w, "database health check failed", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write([]byte("ok")); err != nil {
		panic(http.ErrAbortHandler)
	}
}

func isImageFile(p string) bool {
	ext := strings.ToLower(path.Ext(p))
	switch ext {
	case ".png", ".svg", ".webp", ".ico", ".jpg", ".jpeg":
		return true
	default:
		return false
	}
}

func (s *Server) webHandler(dir fs.FS, h http.Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hasTrailingSlash := strings.HasSuffix(r.URL.Path, "/")
		rooted := path.Clean("/" + r.URL.Path)
		cleanedPath := path.Clean(strings.TrimPrefix(rooted, "/"))
		if !fs.ValidPath(cleanedPath) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if rooted != "/" && hasTrailingSlash {
			r.URL.Path = rooted + "/"
		} else {
			r.URL.Path = rooted
		}

		isWellKnownPath := cleanedPath == ".well-known" || strings.HasPrefix(cleanedPath, ".well-known/")
		isAssetsPath := cleanedPath == "assets" || strings.HasPrefix(cleanedPath, "assets/")
		// Default to serving index.html for unknown paths (SPA)
		if rooted != "/" {
			// Check if the file exists in the filesystem
			f, err := dir.Open(cleanedPath)
			if err == nil {
				stat, statErr := f.Stat()
				_ = f.Close()
				if statErr == nil && stat.IsDir() && (isWellKnownPath || isAssetsPath) {
					http.Error(w, "not found", http.StatusNotFound)
					return
				}
			} else if errors.Is(err, fs.ErrInvalid) {
				http.Error(w, "not found", http.StatusNotFound)
				return
			} else if errors.Is(err, fs.ErrNotExist) {
				// Don't fallback to index.html for .well-known or /assets/
				if isWellKnownPath || isAssetsPath {
					// we don't write JSON here because we don't know what file type is expected
					http.Error(w, "not found", http.StatusNotFound)
					return
				}
				// Try serving a matching .html file for top-level public pages (e.g. /how-it-works -> /how-it-works.html)
				if htmlFile, htmlErr := dir.Open(cleanedPath + ".html"); htmlErr == nil {
					_ = htmlFile.Close()
					r.URL.Path = "/" + cleanedPath + ".html"
				} else {
					// If file doesn't exist, serve index.html
					r.URL.Path = "/"
				}
			} else {
				log.Ctx(r.Context()).ErrorContext(r.Context(), "failed to open file", slog.Any("error", err), slog.String("path", r.URL.Path))
				// we don't write JSON here because we don't know what file type is expected
				http.Error(w, "internal server error", http.StatusInternalServerError)
				return
			}
		}
		// cache SPA files or image files if duration is set
		if isImageFile(cleanedPath) && s.webImageCacheDuration > 0 {
			w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%d, stale-while-revalidate, stale-if-error", int(s.webImageCacheDuration.Seconds())))
		} else if s.webCacheDuration > 0 {
			w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%d", int(s.webCacheDuration.Seconds())))
		}

		h.ServeHTTP(w, r)
	}
}

func (s *Server) crossOriginProtectionMiddleware(next http.Handler) http.Handler {
	cop := http.NewCrossOriginProtection()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/report/browser" && isW3CBrowserReportMediaType(r.Header.Get("Content-Type")) {
			next.ServeHTTP(w, r)
			return
		}
		if err := cop.Check(r); err != nil {
			ctx := r.Context()
			log.Ctx(ctx).ErrorContext(
				ctx,
				"cross-origin request would be blocked",
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.String("secFetchSite", r.Header.Get("Sec-Fetch-Site")),
				slog.String("origin", r.Header.Get("Origin")),
				slog.String("host", r.Host),
				slog.String("contentType", r.Header.Get("Content-Type")),
				slog.Any("error", err),
			)
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) revisionMiddleware(next http.Handler) http.Handler {
	if s.serverName == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", s.serverName)
		next.ServeHTTP(w, r)
	})
}

func truncateDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// isMultiSiteAdmin returns true if the user's email is in the adminEmails list.
func (s *Server) isMultiSiteAdmin(user types.User) bool {
	for _, adminEmail := range s.adminEmails {
		if user.Email == adminEmail {
			return true
		}
	}
	return false
}

func (s *Server) now() time.Time {
	if s.nowFunc != nil {
		return s.nowFunc()
	}
	return time.Now()
}

// parseBareMediaType extracts and validates the bare type/subtype portion of a
// Content-Type header before the first ';', without parsing MIME parameters.
func parseBareMediaType(raw string) (string, error) {
	base, _, _ := strings.Cut(raw, ";")
	base = strings.Trim(base, " \t")
	typ, subtype, ok := strings.Cut(base, "/")
	if !ok || !isMediaTypeToken(typ) || !isMediaTypeToken(subtype) {
		return "", errInvalidMediaType
	}
	return strings.ToLower(base), nil
}

func isMediaTypeToken(s string) bool {
	if len(s) == 0 || len(s) > maxMediaTypeSegmentLength {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isTokenChar(s[i]) {
			return false
		}
	}
	return true
}

// isTokenChar reports whether b is an RFC 9110 HTTP token character (tchar).
func isTokenChar(b byte) bool {
	if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') {
		return true
	}
	switch b {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	default:
		return false
	}
}
