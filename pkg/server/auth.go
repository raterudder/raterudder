package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/storage"
	"github.com/raterudder/raterudder/pkg/types"
)

type pathAttributes struct {
	allowNoLogin          bool
	ignoreUserNotFound    bool
	isUpdatePath          bool
	requireUpdateSpecific bool
	ignoreSiteID          bool
	optionalSiteID        bool
	allowAllSites         bool
	allowAppToken         bool
	requireAppToken       bool
	allowQueryToken       bool
}

var routeAuthAttributes = map[string]pathAttributes{
	"/api/auth/login":                   {allowNoLogin: true, ignoreUserNotFound: true, ignoreSiteID: true},
	"/api/auth/status":                  {allowNoLogin: true, ignoreUserNotFound: true, ignoreSiteID: true},
	"/api/auth/logout":                  {allowNoLogin: true, ignoreUserNotFound: true, ignoreSiteID: true},
	"/api/auth/acceptTerms":             {ignoreSiteID: true, optionalSiteID: true},
	"/api/report/browser":               {allowNoLogin: true, ignoreUserNotFound: true, ignoreSiteID: true},
	"/api/join":                         {ignoreUserNotFound: true, ignoreSiteID: true},
	"/api/update":                       {isUpdatePath: true},
	"/api/updateSites":                  {isUpdatePath: true, requireUpdateSpecific: true, ignoreSiteID: true},
	"/api/list/sites":                   {ignoreSiteID: true},
	"/api/feedback":                     {ignoreUserNotFound: true, optionalSiteID: true, allowAllSites: true},
	"/api/list/feedback":                {ignoreSiteID: true},
	"/api/list/interest":                {ignoreSiteID: true},
	"/api/tesla/register":               {ignoreSiteID: true},
	"/api/interest":                     {ignoreUserNotFound: true, ignoreSiteID: true},
	"/api/list/ess":                     {ignoreSiteID: true, ignoreUserNotFound: true},
	"/api/list/utilities":               {allowNoLogin: true, ignoreSiteID: true, ignoreUserNotFound: true},
	"/api/delete/user":                  {ignoreSiteID: true},
	"/api/list/userSites":               {ignoreSiteID: true},
	"/api/list/features":                {ignoreSiteID: true},
	"/api/features":                     {ignoreSiteID: true},
	"/api/notifications/vapidPublicKey": {allowNoLogin: true, ignoreUserNotFound: true, ignoreSiteID: true},
	"/api/notifications/subscriptions":  {ignoreSiteID: true},
	"/api/notifications/subscribe":      {ignoreSiteID: true},
	"/api/notifications/unsubscribe":    {ignoreSiteID: true},
	"/api/notifications/replace":        {allowNoLogin: true, ignoreSiteID: true},
	"/api/notifications/click":          {allowNoLogin: true, ignoreSiteID: true},
	"/api/history/savings":              {allowAllSites: true},
	"/api/history/actionsAndSavings":    {allowAllSites: true},
	"/api/oauth/client":                 {ignoreUserNotFound: true, ignoreSiteID: true},
	"/api/agent/summary":                {allowAppToken: true, allowQueryToken: true},
	"/mcp":                              {allowAppToken: true, requireAppToken: true, ignoreSiteID: true},
}

func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		ctx = log.With(ctx, log.Ctx(ctx).With(
			slog.Group(
				"http",
				slog.String("path", r.URL.Path),
				slog.String("method", r.Method),
				slog.String("remoteAddr", r.RemoteAddr),
				slog.String("userAgent", r.UserAgent()),
				slog.String("xff", r.Header.Get("X-Forwarded-For")),
			),
		))

		attrs := routeAuthAttributes[r.URL.Path]
		allowNoLogin := attrs.allowNoLogin
		ignoreUserNotFound := attrs.ignoreUserNotFound
		isUpdatePath := attrs.isUpdatePath
		requireUpdateSpecific := attrs.requireUpdateSpecific
		ignoreSiteID := attrs.ignoreSiteID
		optionalSiteID := attrs.optionalSiteID
		allowAllSites := attrs.allowAllSites
		allowAppToken := attrs.allowAppToken
		requireAppToken := attrs.requireAppToken
		allowQueryToken := attrs.allowQueryToken

		if requireAppToken && len(s.appsEncryptionKey) != 32 {
			writeJSONError(w, "apps not enabled", http.StatusNotImplemented)
			return
		}

		setWWWAuthenticate := func() {
			if allowAppToken && !allowQueryToken {
				w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource"`, requestBaseURL(r)))
			}
		}

		// Check if request carries a RateRudder app token (rr_...).
		// On /api/update and /api/updateSites (isUpdatePath), non-rr_ Authorization headers carry
		// Google OIDC JWTs from Cloud Scheduler and are handled by the update-specific auth block below.
		// On all other endpoints (or whenever the token starts with "Bearer rr_"), treat any
		// Authorization header as an app token attempt so malformed or non-rr_ Bearer tokens fail
		// immediately instead of silently falling back to session cookies.
		var rawAppToken string
		var hasAppTokenAttempt bool
		if authHeader := r.Header.Get("Authorization"); authHeader != "" {
			if strings.HasPrefix(authHeader, "Bearer "+appTokenPrefix) || !isUpdatePath {
				hasAppTokenAttempt = true
				rawAppToken = strings.TrimPrefix(authHeader, "Bearer ")
			}
		} else if allowQueryToken {
			q := r.URL.Query()
			if q.Has("token") {
				hasAppTokenAttempt = true
				rawAppToken = q.Get("token")
				// remove token so it doesn't end up in logs
				q.Del("token")
				r.URL.RawQuery = q.Encode()
			}
		}

		if hasAppTokenAttempt && !allowAppToken {
			log.Ctx(ctx).WarnContext(ctx, "app token not allowed on endpoint", slog.String("path", r.URL.Path))
			writeJSONError(w, "app token not allowed on this endpoint", http.StatusForbidden)
			return
		}

		// extract SiteID
		siteID := r.URL.Query().Get("siteID")
		if r.Method != http.MethodGet && !ignoreSiteID {
			// read body to find SiteID
			var bodyBytes []byte
			if r.Body != nil {
				var err error
				bodyBytes, err = io.ReadAll(r.Body)
				if err != nil {
					log.Ctx(ctx).ErrorContext(ctx, "failed to read request body", slog.Any("error", err))
					// since we failed to read, don't return JSON error
					http.Error(w, "invalid request", http.StatusBadRequest)
					return
				}
				// restore body for next handler
				r.Body = io.NopCloser(bytes.NewBuffer(bodyBytes))
			}

			// try to unmarshal just the SiteID
			if len(bodyBytes) > 0 {
				var justSiteID struct {
					SiteID string `json:"siteID"`
				}
				err := json.Unmarshal(bodyBytes, &justSiteID)
				if err != nil {
					log.Ctx(ctx).ErrorContext(ctx, "failed to unmarshal request body", slog.Any("error", err))
					// since we failed to read, don't return JSON error
					http.Error(w, "invalid request", http.StatusBadRequest)
					return
				}
				if siteID != "" && justSiteID.SiteID != "" && siteID != justSiteID.SiteID {
					log.Ctx(ctx).WarnContext(ctx, "conflicting siteID in query and body", slog.String("querySiteID", siteID), slog.String("bodySiteID", justSiteID.SiteID))
					writeJSONError(w, "siteID does not match", http.StatusBadRequest)
					return
				}
				if justSiteID.SiteID != "" {
					siteID = justSiteID.SiteID
				}
			}
		}

		var email string
		var userID string
		var activeSession *SessionData
		var activeAppToken *appTokenData
		var activeAppName string
		// user might be a mock/fake user if this is bypassAuth
		var user types.User
		var allUserSites []types.UserSite
		var authSuccess bool
		var authViaUpdateSpecific bool
		// handle authentication
		if s.bypassAuth {
			user = types.User{
				ID:    "fake",
				Sites: []types.UserSite{{ID: types.SiteIDNone}},
				Admin: true,
			}
			allUserSites = user.Sites
			authSuccess = true
			ctx = context.WithValue(ctx, userContextKey, user)
		} else {
			if requireAppToken && !hasAppTokenAttempt {
				log.Ctx(ctx).DebugContext(ctx, "missing app token on endpoint requiring app token", slog.String("path", r.URL.Path))
				setWWWAuthenticate()
				writeJSONError(w, "missing app token", http.StatusUnauthorized)
				return
			}

			// Check app token auth on allowed endpoints
			if hasAppTokenAttempt && allowAppToken {
				if len(s.appsEncryptionKey) != 32 {
					writeJSONError(w, "apps not enabled", http.StatusNotImplemented)
					return
				}
				appToken, err := s.verifyAppToken(rawAppToken)
				if err != nil {
					log.Ctx(ctx).WarnContext(ctx, "app token validation failed", slog.Any("error", err))
					setWWWAuthenticate()
					writeJSONError(w, "invalid app token", http.StatusUnauthorized)
					return
				}
				if siteID != "" && siteID != appToken.SiteID {
					log.Ctx(ctx).WarnContext(ctx, "siteID does not match app token", slog.String("siteID", siteID), slog.String("appSiteID", appToken.SiteID), slog.String("appID", appToken.AppID))
					writeJSONError(w, "siteID does not match app token", http.StatusBadRequest)
					return
				}
				userID = appToken.UserID
				siteID = appToken.SiteID
				activeAppToken = appToken
				authSuccess = true
			}

			// Check /api/update and /api/updateSites scheduler auth.
			// /api/updateSites always requires updateSpecificEmail; /api/update uses it when configured
			// (without falling back to cookies) and otherwise proceeds as a normal siteID cookie call.
			useUpdateSpecific := isUpdatePath && (requireUpdateSpecific || s.updateSpecificEmail != "")
			if !authSuccess && useUpdateSpecific {
				if s.updateSpecificEmail == "" {
					log.Ctx(ctx).WarnContext(ctx, "update endpoint called without update-specific email configured", slog.String("path", r.URL.Path))
					writeJSONError(w, "authentication required", http.StatusUnauthorized)
					return
				}
				authHeader := r.Header.Get("Authorization")
				if authHeader != "" {
					if !strings.HasPrefix(authHeader, "Bearer ") {
						log.Ctx(ctx).ErrorContext(ctx, "invalid auth header", slog.String("header", authHeader))
						writeJSONError(w, "invalid auth header", http.StatusBadRequest)
						return
					}
					token := strings.TrimPrefix(authHeader, "Bearer ")
					var emailRet, subjectRet string
					var err error
					updateVerifier, hasUpdateVerifier, verifierErr := s.getUpdateOIDCVerifier(ctx)
					if verifierErr != nil {
						err = verifierErr
					} else if hasUpdateVerifier {
						emailRet, subjectRet, _, err = verifyOIDCToken(ctx, "google_update_specific", updateVerifier, token)
					} else {
						emailRet, subjectRet, _, err = s.authenticateToken(ctx, token, "")
					}
					if err != nil {
						log.Ctx(ctx).WarnContext(ctx, "update token validation failed", slog.Any("error", err))
						writeJSONError(w, "invalid update token", http.StatusUnauthorized)
						return
					}

					emailHash := sha256.Sum256([]byte(emailRet))
					updateSpecificEmailHash := sha256.Sum256([]byte(s.updateSpecificEmail))
					emailMatch := subtle.ConstantTimeCompare(emailHash[:], updateSpecificEmailHash[:]) == 1
					if emailMatch && emailRet != "" {
						email = emailRet
						userID = subjectRet
						authSuccess = true
						authViaUpdateSpecific = true
					} else {
						log.Ctx(ctx).WarnContext(ctx, "update email mismatch", slog.String("got", emailRet), slog.String("want", s.updateSpecificEmail))
						writeJSONError(w, "unauthorized update specific email", http.StatusUnauthorized)
						return
					}
				}
				if !authViaUpdateSpecific {
					log.Ctx(ctx).WarnContext(ctx, "missing update-specific authentication", slog.String("path", r.URL.Path))
					writeJSONError(w, "update-specific authentication required", http.StatusUnauthorized)
					return
				}
			} else if !authSuccess && isUpdatePath && r.Header.Get("Authorization") != "" {
				log.Ctx(ctx).WarnContext(ctx, "authorization header not allowed without update-specific email", slog.String("path", r.URL.Path))
				writeJSONError(w, "update-specific authentication not configured", http.StatusUnauthorized)
				return
			}

			// normal user auth (cookie)
			// ignore login so that a login request can overwrite a broken cookie
			if !authSuccess && !useUpdateSpecific && r.URL.Path != "/api/auth/login" {
				// 1. Check sessionTokenCookie
				sessionCookie, err := r.Cookie(sessionTokenCookie)
				if err != nil && !errors.Is(err, http.ErrNoCookie) {
					log.Ctx(ctx).ErrorContext(ctx, "failed to get session cookie", slog.Any("error", err))
					writeJSONError(w, "missing auth cookie", http.StatusUnauthorized)
					return
				}
				if sessionCookie != nil && sessionCookie.Value != "" {
					sess, err := s.verifySessionToken(sessionCookie.Value)
					if err != nil {
						log.Ctx(ctx).WarnContext(ctx, "session token validation failed", slog.Any("error", err))
					} else {
						email = sess.Email
						userID = sess.UserID
						activeSession = sess
						authSuccess = true
					}
				}

				// 2. Fallback: Authenticate via legacy authTokenCookie
				if !authSuccess {
					authCookie, err := r.Cookie(authTokenCookie)
					if err != nil && !errors.Is(err, http.ErrNoCookie) {
						log.Ctx(ctx).ErrorContext(ctx, "failed to get auth cookie", slog.Any("error", err))
						writeJSONError(w, "missing auth cookie", http.StatusUnauthorized)
						return
					}
					if authCookie != nil && authCookie.Value != "" {
						emailRet, subjectRet, _, err := s.authenticateToken(ctx, authCookie.Value, "")
						if err == nil && !hasUserOIDCSubjectPrefix(subjectRet) {
							err = errors.New("unsupported oidc client for auth cookie")
						}
						if err != nil {
							log.Ctx(ctx).ErrorContext(ctx, "auth token validation failed", slog.Any("error", err))
							if !allowNoLogin {
								writeJSONError(w, "invalid auth token", http.StatusUnauthorized)
								return
							}
						} else {
							email = emailRet
							userID = subjectRet
							authSuccess = true
						}
					} else if !allowNoLogin {
						setWWWAuthenticate()
						writeJSONError(w, "missing auth cookie", http.StatusUnauthorized)
						return
					}
				}
			}

			if useUpdateSpecific {
				if !authViaUpdateSpecific {
					writeJSONError(w, "update-specific authentication required", http.StatusUnauthorized)
					return
				}
				// allowed to update
			} else if authSuccess {
				// fetch user
				var err error
				user, err = s.storage.GetUser(ctx, userID)
				if err != nil {
					if ignoreUserNotFound && errors.Is(err, storage.ErrUserNotFound) {
						log.Ctx(ctx).InfoContext(ctx, "user not found, will register on join", slog.String("userID", userID), slog.String("email", email))
						// just take the session secret off the existing session if they have one
						sessionSecret := ""
						if activeSession != nil {
							sessionSecret = activeSession.SessionSecret
						}
						// Put a stub user in context so the join handler can create it
						ctx = context.WithValue(ctx, userToRegisterContextKey, types.User{
							ID:            userID,
							Email:         email,
							SessionSecret: sessionSecret,
						})
					} else if errors.Is(err, storage.ErrUserNotFound) {
						log.Ctx(ctx).WarnContext(ctx, "user not found", slog.String("userID", userID), slog.String("email", email))
						if activeAppToken == nil {
							s.clearCookie(w)
						}
						setWWWAuthenticate()
						writeJSONError(w, "user lookup failed", http.StatusUnauthorized)
						return
					} else {
						log.Ctx(ctx).ErrorContext(ctx, "user lookup failed due to storage error", slog.String("userID", userID), slog.String("email", email), slog.Any("error", err))
						writeJSONError(w, "internal server error", http.StatusInternalServerError)
						return
					}
				} else {
					// If authenticated via session token, verify per-user SessionSecret and RevokedSessions
					if activeSession != nil {
						sessionRevoked := user.SessionSecret == "" || subtle.ConstantTimeCompare([]byte(activeSession.SessionSecret), []byte(user.SessionSecret)) != 1
						if !sessionRevoked && activeSession.nonce != "" {
							for _, revoked := range user.RevokedSessions {
								if subtle.ConstantTimeCompare([]byte(activeSession.nonce), []byte(revoked.Nonce)) == 1 {
									sessionRevoked = true
									break
								}
							}
						}
						if sessionRevoked {
							log.Ctx(ctx).WarnContext(ctx, "session secret mismatch or revoked", slog.String("userID", userID), slog.String("email", email))
							s.clearCookie(w)
							if !allowNoLogin {
								writeJSONError(w, "session invalid or revoked", http.StatusUnauthorized)
								return
							}
							user = types.User{}
							activeSession = nil
							userID = ""
							email = ""
							authSuccess = false
						}
					}

					// If authenticated via app token, verify app exists on user for this site, is not pending, and matches TokenHash
					if activeAppToken != nil {
						tokenHash := sha256Hex(activeAppToken.Secret)
						appValid := false
						for _, app := range user.Apps {
							if app.ID == activeAppToken.AppID && app.SiteID == activeAppToken.SiteID && app.PendingCodeHash == "" && app.TokenHash != "" &&
								subtle.ConstantTimeCompare([]byte(app.TokenHash), []byte(tokenHash)) == 1 {
								appValid = true
								activeAppName = app.Name
								break
							}
						}
						if !appValid {
							log.Ctx(ctx).WarnContext(ctx, "app token invalid or revoked", slog.String("userID", userID), slog.String("appID", activeAppToken.AppID))
							setWWWAuthenticate()
							writeJSONError(w, "app token invalid or revoked", http.StatusUnauthorized)
							return
						}
					}

					// fill in default siteID if the user only has 1 site
					if authSuccess && siteID == "" && len(user.Sites) == 1 && !optionalSiteID {
						siteID = user.Sites[0].ID
					}
				}

				if authSuccess {
					if siteID == SiteIDAll && !allowAllSites {
						log.Ctx(ctx).WarnContext(ctx, "all sites not supported", slog.String("siteID", siteID))
						writeJSONError(w, "all sites not supported", http.StatusForbidden)
						return
					}

					allUserSites = user.Sites
					isAdmin := s.isMultiSiteAdmin(user)
					if siteID != "" && siteID != SiteIDAll && !authViaUpdateSpecific {
						site, err := s.storage.GetSite(ctx, siteID)
						if err != nil {
							log.Ctx(ctx).WarnContext(ctx, "site lookup failed", slog.String("siteID", siteID), slog.Any("error", err))
							writeJSONError(w, "site access denied", http.StatusForbidden)
							return
						}

						permFound := false
						for _, p := range site.Permissions {
							if p.UserID == user.ID {
								permFound = true
								user.Admin = true
								break
							}
						}
						if !permFound && !isAdmin {
							log.Ctx(ctx).WarnContext(ctx, "user does not have permission for site", slog.String("userID", userID), slog.String("email", email), slog.String("site", siteID))
							writeJSONError(w, "site access denied", http.StatusForbidden)
							return
						}
						ctx = context.WithValue(ctx, siteContextKey, site)
					} else if siteID == SiteIDAll && !ignoreSiteID && !optionalSiteID && !authViaUpdateSpecific {
						if !isAdmin && len(user.Sites) > 0 {
							authorizedSites := make([]types.UserSite, 0, len(user.Sites))
							for _, us := range user.Sites {
								site, err := s.storage.GetSite(ctx, us.ID)
								if err != nil {
									if errors.Is(err, storage.ErrSiteNotFound) {
										log.Ctx(ctx).WarnContext(ctx, "site not found", slog.String("userID", userID), slog.String("siteID", us.ID), slog.Any("error", err))
										continue
									}
									log.Ctx(ctx).ErrorContext(ctx, "site lookup failed due to storage error", slog.String("userID", userID), slog.String("siteID", us.ID), slog.Any("error", err))
									writeJSONError(w, "internal server error", http.StatusInternalServerError)
									return
								}
								permFound := false
								for _, p := range site.Permissions {
									if p.UserID == user.ID {
										permFound = true
										break
									}
								}
								if !permFound {
									log.Ctx(ctx).WarnContext(ctx, "user does not have permission for site", slog.String("userID", userID), slog.String("email", email), slog.String("siteID", us.ID))
									continue
								}
								authorizedSites = append(authorizedSites, us)
							}
							if len(authorizedSites) == 0 {
								writeJSONError(w, "site access denied", http.StatusForbidden)
								return
							}
							allUserSites = authorizedSites
						}
					}
					ctx = context.WithValue(ctx, userContextKey, user)
				}
			} else if !allowNoLogin {
				log.Ctx(ctx).WarnContext(ctx, "unauthenticated request")
				s.clearCookie(w)
				writeJSONError(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}

		if siteID == "" && !ignoreSiteID && !optionalSiteID {
			log.Ctx(ctx).WarnContext(ctx, "siteID required", slog.String("userID", userID))
			writeJSONError(w, "siteID required", http.StatusBadRequest)
			return
		}

		var authAttrs []any
		if userID != "" {
			authAttrs = append(authAttrs, slog.String("authUserID", userID))
		}
		if siteID != "" {
			authAttrs = append(authAttrs, slog.String("authSiteID", siteID))
		}
		if activeAppToken != nil {
			authAttrs = append(authAttrs, slog.String("authAppID", activeAppToken.AppID))
			if activeAppName != "" {
				authAttrs = append(authAttrs, slog.String("authAppName", activeAppName))
			}
		}
		if len(authAttrs) > 0 {
			ctx = log.With(ctx, log.Ctx(ctx).With(slog.Group("auth", authAttrs...)))
		}

		if (authSuccess || authViaUpdateSpecific) && (!isUpdatePath || siteID != "") {
			ctx = s.initFeats(ctx, siteID)
		}

		ctx = context.WithValue(ctx, allUserSitesContextKey, allUserSites)
		ctx = context.WithValue(ctx, siteIDContextKey, siteID)
		ctx = context.WithValue(ctx, updateSpecificAuthContextKey, authViaUpdateSpecific)
		if activeSession != nil {
			ctx = context.WithValue(ctx, sessionDataContextKey, activeSession)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	contentType := r.Header.Get("Content-Type")
	if mediaType, _, err := mime.ParseMediaType(contentType); err != nil || mediaType != "application/json" {
		log.Ctx(r.Context()).ErrorContext(
			r.Context(),
			"login request without application/json Content-Type would be blocked",
			slog.String("contentType", contentType),
			slog.Any("error", err),
		)
	}

	// Parse Parse Form to get the token, expecting JSON body
	var req struct {
		Token  string `json:"token"`
		Client string `json:"client"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		// since we failed to read, don't return JSON error
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}

	if req.Client != "" && !isUserOIDCClient(req.Client) {
		log.Ctx(r.Context()).WarnContext(r.Context(), "unsupported login client", slog.String("client", req.Client))
		writeJSONError(w, "invalid id token", http.StatusUnauthorized)
		return
	}

	email, subject, _, err := s.authenticateToken(r.Context(), req.Token, req.Client)
	if err != nil {
		log.Ctx(r.Context()).WarnContext(r.Context(), "failed to validate id token", slog.Any("error", err))
		writeJSONError(w, "invalid id token", http.StatusUnauthorized)
		return
	}

	if email == "" {
		log.Ctx(r.Context()).WarnContext(r.Context(), "invalid email in id token")
		writeJSONError(w, "invalid oidc claims", http.StatusUnauthorized)
		return
	}

	log.Ctx(r.Context()).InfoContext(r.Context(), "login token validated successfully", slog.String("email", email), slog.String("subject", subject))

	// Determine or initialize SessionSecret
	var sessionSecret string
	if s.storage != nil {
		user, err := s.storage.GetUser(r.Context(), subject)
		if err == nil {
			if user.SessionSecret == "" {
				user.SessionSecret, err = generateSessionSecret()
				if err != nil {
					log.Ctx(r.Context()).ErrorContext(r.Context(), "failed to generate session secret", slog.Any("error", err))
					writeJSONError(w, "internal server error", http.StatusInternalServerError)
					return
				}
				if err := s.storage.UpdateUser(r.Context(), user); err != nil {
					log.Ctx(r.Context()).ErrorContext(r.Context(), "failed to update user session secret", slog.Any("error", err))
					writeJSONError(w, "internal server error", http.StatusInternalServerError)
					return
				}
			}
			sessionSecret = user.SessionSecret
		} else if errors.Is(err, storage.ErrUserNotFound) {
			sessionSecret, err = generateSessionSecret()
			if err != nil {
				log.Ctx(r.Context()).ErrorContext(r.Context(), "failed to generate session secret", slog.Any("error", err))
				writeJSONError(w, "internal server error", http.StatusInternalServerError)
				return
			}
		} else {
			log.Ctx(r.Context()).ErrorContext(r.Context(), "failed to lookup user during login", slog.Any("error", err))
			writeJSONError(w, "internal server error", http.StatusInternalServerError)
			return
		}
	} else {
		sessionSecret, err = generateSessionSecret()
		if err != nil {
			log.Ctx(r.Context()).ErrorContext(r.Context(), "failed to generate session secret", slog.Any("error", err))
			writeJSONError(w, "internal server error", http.StatusInternalServerError)
			return
		}
	}

	sessionDuration := s.sessionDuration
	if sessionDuration == 0 {
		sessionDuration = 7 * 24 * time.Hour
	}

	sessionToken, err := s.createSessionToken(subject, email, sessionSecret, sessionDuration)
	if err != nil {
		log.Ctx(r.Context()).ErrorContext(r.Context(), "failed to create session token", slog.Any("error", err))
		writeJSONError(w, "internal server error", http.StatusInternalServerError)
		return
	}

	// Set session_token cookie and clear legacy auth_token cookie
	s.setSessionCookie(w, sessionToken, s.now().Add(sessionDuration))
	http.SetCookie(w, &http.Cookie{
		Name:     authTokenCookie,
		Value:    "",
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		Secure:   true,
		Path:     "/",
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})

	w.WriteHeader(http.StatusOK)
}

func (s *Server) clearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionTokenCookie,
		Value:    "",
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		Secure:   true,
		Path:     "/",
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     authTokenCookie,
		Value:    "",
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		Secure:   true,
		Path:     "/",
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	var logoutReq struct {
		Endpoint string `json:"endpoint"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&logoutReq); err != nil && !errors.Is(err, io.EOF) {
			log.Ctx(r.Context()).DebugContext(r.Context(), "ignoring invalid logout request body", slog.Any("error", err))
		}
	}

	if logoutReq.Endpoint != "" && s.storage != nil {
		logoutUserID := s.getUser(r).ID
		if logoutUserID == "" {
			if sess, ok := r.Context().Value(sessionDataContextKey).(*SessionData); ok && sess != nil {
				logoutUserID = sess.UserID
			}
		}
		if logoutUserID != "" {
			if err := s.storage.RemoveUserPushSubscription(r.Context(), logoutUserID, logoutReq.Endpoint); err != nil && !errors.Is(err, storage.ErrUserNotFound) {
				log.Ctx(r.Context()).WarnContext(r.Context(), "failed to remove push subscription on logout", slog.String("userID", logoutUserID), slog.Any("error", err))
			}
		}
	}

	if sess, ok := r.Context().Value(sessionDataContextKey).(*SessionData); ok && sess != nil && sess.nonce != "" && sess.UserID != "" {
		// Note: we explicitly do not handle revoking sessions if a user logs out before
		// creating/joining a site (when they do not yet have a User record in storage).
		if !s.bypassAuth && s.storage != nil {
			err := s.storage.RevokeUserSession(r.Context(), sess.UserID, types.RevokedSession{
				Nonce:     sess.nonce,
				TSExpires: time.Unix(sess.ExpiresAt, 0).UTC(),
			})
			if err != nil && !errors.Is(err, storage.ErrUserNotFound) {
				log.Ctx(r.Context()).ErrorContext(r.Context(), "failed to revoke user session on logout", slog.String("userID", sess.UserID), slog.Any("error", err))
			}
		}
	}
	s.clearCookie(w)
	w.WriteHeader(http.StatusOK)
}

type authStatusResponse struct {
	LoggedIn      bool              `json:"loggedIn"`
	UserID        string            `json:"userID,omitempty"`
	Email         string            `json:"email"`
	AuthRequired  bool              `json:"authRequired"`
	ClientIDs     map[string]string `json:"clientIDs"`
	Sites         []types.UserSite  `json:"sites"`
	TermsAccepted bool              `json:"termsAccepted"`
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	var loggedIn bool
	var persistedUser bool
	user := s.getUser(r)
	if user.ID != "" {
		loggedIn = true
		persistedUser = true
	} else if userToRegister, ok := r.Context().Value(userToRegisterContextKey).(types.User); ok {
		user = userToRegister
		loggedIn = true
	}
	sites := s.getAllUserSites(r)

	termsAccepted := false
	if loggedIn {
		if s.bypassAuth || !persistedUser {
			termsAccepted = true
		} else {
			termsAccepted = !user.TSTermsAccepted.Before(types.CurrentTermsDate)
		}
	}

	// Check if session token should be refreshed (once a day if > 24h duration, or once an hour if <= 24h duration)
	if sess, ok := r.Context().Value(sessionDataContextKey).(*SessionData); ok && sess != nil {
		sessionDuration := s.sessionDuration
		if sessionDuration == 0 {
			sessionDuration = 7 * 24 * time.Hour
		}
		now := s.now().Unix()
		remaining := time.Duration(sess.ExpiresAt-now) * time.Second

		refreshInterval := 24 * time.Hour
		if sessionDuration <= 24*time.Hour {
			if sessionDuration <= 1*time.Hour {
				refreshInterval = sessionDuration / 2
			} else {
				refreshInterval = 1 * time.Hour
			}
		}
		refreshThreshold := sessionDuration - refreshInterval
		if remaining > 0 && remaining < refreshThreshold {
			newToken, err := s.createSessionToken(sess.UserID, sess.Email, sess.SessionSecret, sessionDuration)
			if err == nil {
				s.setSessionCookie(w, newToken, s.now().Add(sessionDuration))
			} else {
				log.Ctx(r.Context()).ErrorContext(r.Context(), "failed to refresh session token", slog.Any("error", err))
			}
		}
	}

	err := json.NewEncoder(w).Encode(authStatusResponse{
		LoggedIn:      loggedIn,
		UserID:        user.ID,
		Email:         user.Email,
		AuthRequired:  len(s.oidcAudiences) > 0,
		ClientIDs:     s.oidcAudiences,
		Sites:         sites,
		TermsAccepted: termsAccepted,
	})
	if err != nil {
		panic(http.ErrAbortHandler)
	}
}

func (s *Server) handleAcceptTerms(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := s.getUser(r)
	if user.ID == "" {
		writeJSONError(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	acceptedAt := s.now().UTC()
	if !s.bypassAuth && s.storage != nil && user.TSTermsAccepted.Before(types.CurrentTermsDate) {
		user.TSTermsAccepted = acceptedAt
		if err := s.storage.UpdateUser(ctx, user); err != nil {
			log.Ctx(ctx).ErrorContext(ctx, "failed to update user terms acceptance", slog.String("userID", user.ID), slog.Any("error", err))
			writeJSONError(w, "failed to accept terms", http.StatusInternalServerError)
			return
		}
		log.Ctx(ctx).InfoContext(ctx, "user accepted terms", slog.String("userID", user.ID), slog.Time("tsTermsAccepted", acceptedAt))
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(map[string]any{"status": "success"}); err != nil {
		panic(http.ErrAbortHandler)
	}
}

const oidcDiscoveryTimeout = 5 * time.Second

var userOIDCClients = []string{"google", "apple"}

func isUserOIDCClient(client string) bool {
	return client == "google" || client == "apple"
}

func oidcIssuerForClient(client string) (string, bool) {
	switch client {
	case "google":
		return "https://accounts.google.com", true
	case "apple":
		return "https://appleid.apple.com", true
	default:
		return "", false
	}
}

func hasUserOIDCSubjectPrefix(subject string) bool {
	return strings.HasPrefix(subject, "google:") || strings.HasPrefix(subject, "apple:")
}

func (s *Server) getOIDCProvider(ctx context.Context, issuer string) (*oidc.Provider, error) {
	s.oidcMu.RLock()
	if p, ok := s.oidcProviders[issuer]; ok && p != nil {
		s.oidcMu.RUnlock()
		return p, nil
	}
	newProvider := s.newOIDCProvider
	s.oidcMu.RUnlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if newProvider == nil {
		newProvider = oidc.NewProvider
	}

	ch := s.oidcProviderGroup.DoChan(issuer, func() (any, error) {
		s.oidcMu.RLock()
		if p, ok := s.oidcProviders[issuer]; ok && p != nil {
			s.oidcMu.RUnlock()
			return p, nil
		}
		s.oidcMu.RUnlock()

		initCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), oidcDiscoveryTimeout)
		defer cancel()

		provider, err := newProvider(initCtx, issuer)
		if err != nil {
			log.Ctx(ctx).ErrorContext(ctx, "failed to initialize OIDC provider", slog.String("issuer", issuer), slog.Any("error", err))
			return nil, err
		}

		s.oidcMu.Lock()
		if s.oidcProviders == nil {
			s.oidcProviders = make(map[string]*oidc.Provider)
		}
		s.oidcProviders[issuer] = provider
		s.oidcMu.Unlock()

		return provider, nil
	})

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Val.(*oidc.Provider), nil
	}
}

// warmOIDC performs a single best-effort warmup of all configured OIDC verifiers
// concurrently. Failures are logged and ignored so startup can continue and
// subsequent requests can lazily discover the provider on demand.
func (s *Server) warmOIDC(ctx context.Context) {
	if s.onWarmOIDCDone != nil {
		defer s.onWarmOIDCDone()
	}
	s.oidcMu.RLock()
	var clients []string
	for _, client := range userOIDCClients {
		if _, ok := s.oidcAudiences[client]; ok && s.oidcVerifiers[client] == nil {
			clients = append(clients, client)
		}
	}
	needUpdateVerifier := s.updateSpecificAudience != "" && s.updateOIDCVerifier == nil
	s.oidcMu.RUnlock()

	var wg sync.WaitGroup
	for _, client := range clients {
		wg.Add(1)
		go func(providerName string) {
			defer wg.Done()
			if _, _, err := s.getOIDCVerifier(ctx, providerName); err != nil {
				log.Ctx(ctx).ErrorContext(ctx, "failed to warm OIDC verifier", slog.String("provider", providerName), slog.Any("error", err))
			}
		}(client)
	}
	if needUpdateVerifier {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := s.getUpdateOIDCVerifier(ctx); err != nil {
				log.Ctx(ctx).ErrorContext(ctx, "failed to warm OIDC verifier", slog.String("provider", "google_update_specific"), slog.Any("error", err))
			}
		}()
	}
	wg.Wait()
}

func (s *Server) getOIDCVerifier(ctx context.Context, providerName string) (tokenVerifier, bool, error) {
	s.oidcMu.RLock()
	if verifier, ok := s.oidcVerifiers[providerName]; ok && verifier != nil {
		s.oidcMu.RUnlock()
		return verifier, true, nil
	}
	aud, hasAud := s.oidcAudiences[providerName]
	s.oidcMu.RUnlock()

	if !hasAud {
		return nil, false, nil
	}

	issuer, ok := oidcIssuerForClient(providerName)
	if !ok {
		return nil, false, fmt.Errorf("unsupported oidc client: %s", providerName)
	}

	provider, err := s.getOIDCProvider(ctx, issuer)
	if err != nil {
		return nil, true, err
	}

	s.oidcMu.Lock()
	defer s.oidcMu.Unlock()
	if verifier, ok := s.oidcVerifiers[providerName]; ok && verifier != nil {
		return verifier, true, nil
	}
	if s.oidcVerifiers == nil {
		s.oidcVerifiers = make(map[string]tokenVerifier, len(s.oidcAudiences))
	}
	verifier := provider.Verifier(&oidc.Config{ClientID: aud}).Verify
	s.oidcVerifiers[providerName] = verifier
	return verifier, true, nil
}

func (s *Server) getUpdateOIDCVerifier(ctx context.Context) (tokenVerifier, bool, error) {
	s.oidcMu.RLock()
	if s.updateOIDCVerifier != nil {
		verifier := s.updateOIDCVerifier
		s.oidcMu.RUnlock()
		return verifier, true, nil
	}
	aud := s.updateSpecificAudience
	s.oidcMu.RUnlock()

	if aud == "" {
		return nil, false, nil
	}

	provider, err := s.getOIDCProvider(ctx, "https://accounts.google.com")
	if err != nil {
		return nil, true, err
	}

	s.oidcMu.Lock()
	defer s.oidcMu.Unlock()
	if s.updateOIDCVerifier == nil {
		s.updateOIDCVerifier = provider.Verifier(&oidc.Config{ClientID: aud}).Verify
	}
	return s.updateOIDCVerifier, true, nil
}

func verifyOIDCToken(ctx context.Context, providerName string, verifier tokenVerifier, token string) (string, string, time.Time, error) {
	idToken, err := verifier(ctx, token)
	if err != nil {
		return "", "", time.Time{}, err
	}
	var claims struct {
		Email string `json:"email"`
		// Apple documentation states email_verified can be either a boolean or a string:
		// https://developer.apple.com/documentation/signinwithapplejs/authorizationi/id_token
		EmailVerified any `json:"email_verified"`
	}
	if err := idToken.Claims(&claims); err != nil {
		return "", "", time.Time{}, err
	}
	verified := false
	if claims.EmailVerified != nil {
		switch v := claims.EmailVerified.(type) {
		case bool:
			verified = v
		case string:
			verified = v == "true"
		}
	} else {
		log.Ctx(ctx).ErrorContext(ctx, "email_verified claim missing from id token", slog.String("email", claims.Email), slog.String("provider", providerName))
	}
	if !verified {
		return "", "", time.Time{}, errors.New("email not verified")
	}
	return claims.Email, providerName + ":" + idToken.Subject, idToken.Expiry, nil
}

func (s *Server) authenticateToken(ctx context.Context, token string, specificClient string) (string, string, time.Time, error) {
	if specificClient != "" && !isUserOIDCClient(specificClient) {
		return "", "", time.Time{}, fmt.Errorf("unsupported oidc client: %s", specificClient)
	}

	var errs []error

	for _, providerName := range userOIDCClients {
		if specificClient != "" && providerName != specificClient {
			continue
		}
		verifier, ok, err := s.getOIDCVerifier(ctx, providerName)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s verifier failed: %w", providerName, err))
			continue
		}
		if !ok || verifier == nil {
			continue
		}
		email, subject, expiry, err := verifyOIDCToken(ctx, providerName, verifier, token)
		if err == nil {
			return email, subject, expiry, nil
		}
		errs = append(errs, fmt.Errorf("%s verifier failed: %v", providerName, err))
	}

	if len(errs) > 1 {
		return "", "", time.Time{}, errors.Join(errs...)
	}
	if len(errs) == 1 {
		return "", "", time.Time{}, errs[0]
	}
	return "", "", time.Time{}, errors.New("no valid audiences configured or token invalid")
}
