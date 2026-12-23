package server

import (
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/types"
)

var automatedUserAgentTokens = []string{
	"headlesschrome",
	"headless",
	"phantomjs",
	"playwright",
	"puppeteer",
	"selenium",
	"webdriver",
	"cypress",
	"lighthouse",
	"pagespeed",
	"googlebot",
	"adsbot",
	"google-inspectiontool",
	"googleother",
	"mediapartners-google",
	"apis-google",
	"bingbot",
	"duckduckbot",
	"baiduspider",
	"yandexbot",
	"applebot",
	"semrushbot",
	"ahrefsbot",
	"mj12bot",
	"dotbot",
	"petalbot",
	"bytespider",
	"gptbot",
	"claudebot",
	"ccbot",
	"amazonbot",
	"facebookexternalhit",
	"twitterbot",
	"linkedinbot",
	"slackbot",
	"discordbot",
	"telegrambot",
	"crawler",
	"curl/",
	"wget/",
	"python-requests",
	"python-httpx",
	"go-http-client",
}

var browserExtensionSchemes = []string{
	"chrome-extension",
	"moz-extension",
	"safari-extension",
	"safari-web-extension",
	"ms-browser-extension",
	"opera-extension",
	"extension",
	"webkit-masked-url",
}

func normalizeReportHost(rawHost string) string {
	h := strings.TrimSpace(rawHost)
	if h == "" {
		return ""
	}
	if splitHost, _, err := net.SplitHostPort(h); err == nil {
		h = splitHost
	} else {
		h = strings.TrimPrefix(strings.TrimSuffix(h, "]"), "[")
	}
	return strings.ToLower(strings.TrimSuffix(h, "."))
}

func requestReportHost(r *http.Request) string {
	if h := normalizeReportHost(r.Host); h != "" {
		return h
	}
	if r.URL != nil {
		return normalizeReportHost(r.URL.Host)
	}
	return ""
}

func isSameOriginReportURL(rawURL, reqHost string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(trimmed, "/") && !strings.HasPrefix(trimmed, "//") {
		u, err := url.Parse(trimmed)
		return err == nil && u.Scheme == "" && u.Host == ""
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "blob:") {
		trimmed = strings.TrimSpace(trimmed[len("blob:"):])
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	return reqHost != "" && normalizeReportHost(u.Host) == reqHost
}

func isAutomatedUserAgent(ua string) bool {
	lower := strings.ToLower(strings.TrimSpace(ua))
	if lower == "" {
		return false
	}
	for _, token := range automatedUserAgentTokens {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

func isBrowserExtensionValue(val string) bool {
	lower := strings.ToLower(strings.TrimSpace(val))
	if lower == "" {
		return false
	}
	for _, scheme := range browserExtensionSchemes {
		if lower == scheme || strings.HasPrefix(lower, scheme+":") {
			return true
		}
	}
	return false
}

func isThirdPartyMediaBlock(body CSPViolationReportBody, reqHost string) bool {
	directive := strings.ToLower(strings.TrimSpace(body.EffectiveDirective))
	if directive != "media-src" && !strings.HasPrefix(directive, "media-src ") {
		return false
	}
	blocked := strings.TrimSpace(body.BlockedURL)
	if blocked == "" {
		return false
	}
	lowerBlocked := strings.ToLower(blocked)
	switch lowerBlocked {
	case "self", "inline", "eval", "wasm-eval", "none", "data", "blob":
		return false
	}
	if strings.HasPrefix(lowerBlocked, "data:") {
		return false
	}
	return !isSameOriginReportURL(blocked, reqHost)
}

func shouldIgnoreCSPViolation(reportURL string, body CSPViolationReportBody, reqHost string) bool {
	if reportURL == "" && strings.TrimSpace(body.DocumentURL) == "" {
		return true
	}
	if body.DocumentURL != "" && !isSameOriginReportURL(body.DocumentURL, reqHost) {
		return true
	}
	if isBrowserExtensionValue(body.SourceFile) || isBrowserExtensionValue(body.BlockedURL) {
		return true
	}
	if isThirdPartyMediaBlock(body, reqHost) {
		return true
	}
	return false
}

type CSPViolationReportBody struct {
	BlockedURL         string `json:"blockedURL"`
	ColumnNumber       int    `json:"columnNumber"`
	Disposition        string `json:"disposition"`
	DocumentURL        string `json:"documentURL"`
	EffectiveDirective string `json:"effectiveDirective"`
	LineNumber         int    `json:"lineNumber"`
	OriginalPolicy     string `json:"originalPolicy"`
	Referrer           string `json:"referrer"`
	Sample             string `json:"sample"`
	SourceFile         string `json:"sourceFile"`
	StatusCode         int    `json:"statusCode"`
}

type InterventionReportBody struct {
	ID           string `json:"id"`
	Message      string `json:"message"`
	SourceFile   string `json:"sourceFile"`
	LineNumber   int    `json:"lineNumber"`
	ColumnNumber int    `json:"columnNumber"`
}

const (
	maxBrowserReportBodyBytes = 64 * 1024 // 64 KiB
	maxBrowserReportsPerReq   = 5

	maxReportFieldLen   = 512
	maxReportPolicyLen  = 1024
	maxReportMessageLen = 1024
	maxReportDataLen    = 1024
	maxReportStackLen   = 4096
)

var (
	chunkLoadNumberPattern       = regexp.MustCompile(`(?i)loading chunk [\w-]+ failed`)
	stackHTTPURLPattern          = regexp.MustCompile("(?i)https?://[^\\s)'\"`<>]+")
	stackLineColSuffix           = regexp.MustCompile(`(?::\d+){1,2}$`)
	browserReportCrossOriginProt = http.NewCrossOriginProtection()
)

func isW3CBrowserReportMediaType(contentType string) bool {
	if strings.TrimSpace(contentType) == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	return mediaType == "application/reports+json" || mediaType == "application/csp-report"
}

func parseBrowserReportMediaType(contentType string) (string, bool) {
	if strings.TrimSpace(contentType) == "" {
		return "", false
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return "", false
	}
	switch mediaType {
	case "application/json", "application/reports+json", "application/csp-report":
		return mediaType, true
	default:
		return "", false
	}
}

func jsonEscapedRuneLen(r rune) int {
	switch r {
	case '"', '\\', '\n', '\r', '\t':
		return 2
	case '<', '>', '&', '\u2028', '\u2029':
		return 6
	default:
		if r < 0x20 {
			return 6
		}
		if n := utf8.RuneLen(r); n > 0 {
			return n
		}
		return 3
	}
}

func truncateReportField(s string, maxBytes int) string {
	if maxBytes <= 0 || s == "" {
		return ""
	}
	var b strings.Builder
	initCap := len(s)
	if initCap > maxBytes {
		initCap = maxBytes
	}
	b.Grow(initCap)

	escapedLen := 0
	for _, r := range s {
		// Strip non-whitespace ASCII control characters so they cannot expand 6x (\u00xx) in JSON logs.
		if (r < 0x20 && r != '\t' && r != '\n' && r != '\r') || r == 0x7f {
			continue
		}
		runeEscapedLen := jsonEscapedRuneLen(r)
		if escapedLen+runeEscapedLen > maxBytes {
			break
		}
		b.WriteRune(r)
		escapedLen += runeEscapedLen
	}
	return b.String()
}

func serializeReportData(data map[string]any, maxBytes int) string {
	if len(data) == 0 {
		return ""
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return ""
	}
	return truncateReportField(string(encoded), maxBytes)
}

func isChunkLoadError(name, message string) bool {
	if strings.EqualFold(strings.TrimSpace(name), "ChunkLoadError") {
		return true
	}
	lowerMsg := strings.ToLower(strings.TrimSpace(message))
	if lowerMsg == "" {
		return false
	}
	return strings.Contains(lowerMsg, "failed to fetch dynamically imported module") ||
		strings.Contains(lowerMsg, "importing a module script failed") ||
		strings.Contains(lowerMsg, "error loading dynamically imported module") ||
		strings.Contains(lowerMsg, "unable to preload css") ||
		chunkLoadNumberPattern.MatchString(lowerMsg)
}

func isBenignNetworkOrAbortError(name, message string) bool {
	lowerName := strings.ToLower(strings.TrimSpace(name))
	lowerMsg := strings.ToLower(strings.TrimSpace(message))
	if lowerName == "aborterror" || lowerMsg == "aborterror" || strings.HasPrefix(lowerMsg, "aborterror:") {
		return true
	}
	if lowerName == "networkerror" {
		return true
	}
	normMsg := strings.TrimSpace(strings.TrimPrefix(lowerMsg, "typeerror:"))
	switch normMsg {
	case "failed to fetch",
		"load failed",
		"networkerror",
		"networkerror when attempting to fetch resource.",
		"networkerror when attempting to fetch resource",
		"network request failed":
		return true
	default:
		return false
	}
}

func hasBrowserExtensionInStack(stack string) bool {
	if strings.TrimSpace(stack) == "" {
		return false
	}
	lower := strings.ToLower(stack)
	for _, scheme := range browserExtensionSchemes {
		if strings.Contains(lower, scheme+"://") {
			return true
		}
	}
	return false
}

func isCrossOriginOnlyStack(stack, reqHost string) bool {
	if strings.TrimSpace(stack) == "" || reqHost == "" {
		return false
	}
	matches := stackHTTPURLPattern.FindAllString(stack, -1)
	if len(matches) == 0 {
		return false
	}
	sawHTTPURL := false
	for _, rawMatch := range matches {
		cleaned := strings.TrimRight(stackLineColSuffix.ReplaceAllString(rawMatch, ""), ".,;")
		u, err := url.Parse(cleaned)
		if err != nil {
			continue
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme != "http" && scheme != "https" {
			continue
		}
		sawHTTPURL = true
		if isSameOriginReportURL(cleaned, reqHost) {
			return false
		}
	}
	return sawHTTPURL
}

func shouldIgnoreClientError(name, message, stack, reqHost string) bool {
	msg := strings.TrimSpace(message)
	trimmedStack := strings.TrimSpace(stack)
	if msg == "" && trimmedStack == "" {
		return true
	}
	lowerMsg := strings.ToLower(msg)
	if lowerMsg == "script error." || lowerMsg == "script error" {
		return true
	}
	// Per the W3C ResizeObserver spec, browsers fire a benign window error event
	// (e.g. "ResizeObserver loop completed with undelivered notifications.") when
	// a ResizeObserver callback triggers another layout change within the same
	// animation frame; the browser simply defers it to the next frame. This is
	// common and harmless with responsive charts/popovers and browser extensions.
	if strings.HasPrefix(lowerMsg, "resizeobserver loop") {
		return true
	}
	if isChunkLoadError(name, msg) || isBenignNetworkOrAbortError(name, msg) {
		return true
	}
	if hasBrowserExtensionInStack(trimmedStack) || isCrossOriginOnlyStack(trimmedStack, reqHost) {
		return true
	}
	return false
}

func shouldIgnoreJSError(body JSErrorReportBody, reqHost string) bool {
	if shouldIgnoreClientError(body.Name, body.Message, body.Stack, reqHost) {
		return true
	}
	if isBrowserExtensionValue(body.Filename) {
		return true
	}
	if body.Filename != "" && !isSameOriginReportURL(body.Filename, reqHost) {
		return true
	}
	return false
}

func shouldIgnoreNotificationError(body NotificationErrorReportBody, reqHost string) bool {
	return shouldIgnoreClientError(body.Name, body.Message, body.Stack, reqHost)
}

func (s *Server) hasAuthenticatedSession(r *http.Request) bool {
	if user, ok := r.Context().Value(userContextKey).(types.User); ok && user.ID != "" {
		return true
	}
	if user, ok := r.Context().Value(userToRegisterContextKey).(types.User); ok && user.ID != "" {
		return true
	}
	return false
}

// NotificationErrorReportBody defines the body of a custom ("faked") browser report
// sent by the service worker when a push notification fails to display or parse.
// We use the "x-notification-error" type (with custom 'x-' prefix) to avoid collisions
// with any future native W3C Reporting API types, formatting it as a synthetic BrowserReport
// to reuse the unified /api/report/browser pipeline.
type NotificationErrorReportBody struct {
	Message string         `json:"message"`
	Name    string         `json:"name,omitempty"`
	Stack   string         `json:"stack,omitempty"`
	Phase   string         `json:"phase,omitempty"`
	Title   string         `json:"title,omitempty"`
	Tag     string         `json:"tag,omitempty"`
	Data    map[string]any `json:"data,omitempty"`
}

// JSErrorReportBody defines the body of a custom ("faked") browser report
// sent by the web app when an uncaught exception, unhandled promise rejection,
// or React error boundary failure occurs.
// We use the "x-js-error" type (with custom 'x-' prefix) to avoid collisions
// with any future native W3C Reporting API types.
type JSErrorReportBody struct {
	Message        string `json:"message"`
	Name           string `json:"name,omitempty"`
	Stack          string `json:"stack,omitempty"`
	Source         string `json:"source,omitempty"`
	Filename       string `json:"filename,omitempty"`
	LineNumber     int    `json:"lineNumber,omitempty"`
	ColumnNumber   int    `json:"columnNumber,omitempty"`
	ComponentStack string `json:"componentStack,omitempty"`
}

type BrowserReport struct {
	Age       int             `json:"age"`
	Body      json.RawMessage `json:"body"`
	Type      string          `json:"type"`
	URL       string          `json:"url"`
	UserAgent string          `json:"user_agent"`
}

func (s *Server) handleReportBrowser(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	mediaType, ok := parseBrowserReportMediaType(r.Header.Get("Content-Type"))
	if !ok {
		http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxBrowserReportBodyBytes)

	var reports []BrowserReport
	if err := json.NewDecoder(r.Body).Decode(&reports); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			log.Ctx(ctx).WarnContext(ctx, "browser report body too large", slog.Any("error", err))
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		log.Ctx(ctx).WarnContext(ctx, "failed to decode browser report body", slog.Any("error", err))
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}

	if isAutomatedUserAgent(r.UserAgent()) {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	// Prevent DoS by limiting the number of reports processed per request
	if len(reports) > maxBrowserReportsPerReq {
		log.Ctx(ctx).WarnContext(ctx, "too many browser reports in single request", slog.Int("count", len(reports)))
		reports = reports[:maxBrowserReportsPerReq]
	}

	reqHost := requestReportHost(r)
	allowSyntheticReports := mediaType == "application/json" && browserReportCrossOriginProt.Check(r) == nil
	isAuthenticated := s.hasAuthenticatedSession(r)
	logSynthetic := func(msg string, args ...any) {
		if isAuthenticated {
			log.Ctx(ctx).ErrorContext(ctx, msg, args...)
		} else {
			log.Ctx(ctx).WarnContext(ctx, msg, args...)
		}
	}

	for _, report := range reports {
		if isAutomatedUserAgent(report.UserAgent) || isBrowserExtensionValue(report.URL) {
			continue
		}
		if report.URL != "" && !isSameOriginReportURL(report.URL, reqHost) {
			continue
		}
		if report.Type != "csp-violation" && report.URL == "" {
			continue
		}

		reportType := truncateReportField(report.Type, maxReportFieldLen)
		reportURL := truncateReportField(report.URL, maxReportFieldLen)
		reportUA := truncateReportField(report.UserAgent, maxReportFieldLen)

		if report.Type == "csp-violation" {
			var body CSPViolationReportBody
			if err := json.Unmarshal(report.Body, &body); err != nil {
				log.Ctx(ctx).WarnContext(ctx, "failed to decode csp violation report body", slog.Any("error", err))
				continue
			}
			if shouldIgnoreCSPViolation(report.URL, body, reqHost) {
				continue
			}
			log.Ctx(ctx).WarnContext(ctx, "CSP Violation",
				slog.String("type", reportType),
				slog.String("url", reportURL),
				slog.String("user_agent", reportUA),
				slog.String("blockedURL", truncateReportField(body.BlockedURL, maxReportFieldLen)),
				slog.Int("columnNumber", body.ColumnNumber),
				slog.String("disposition", truncateReportField(body.Disposition, maxReportFieldLen)),
				slog.String("documentURL", truncateReportField(body.DocumentURL, maxReportFieldLen)),
				slog.String("effectiveDirective", truncateReportField(body.EffectiveDirective, maxReportFieldLen)),
				slog.Int("lineNumber", body.LineNumber),
				slog.String("originalPolicy", truncateReportField(body.OriginalPolicy, maxReportPolicyLen)),
				slog.String("referrer", truncateReportField(body.Referrer, maxReportFieldLen)),
				slog.String("sample", truncateReportField(body.Sample, maxReportFieldLen)),
				slog.String("sourceFile", truncateReportField(body.SourceFile, maxReportFieldLen)),
				slog.Int("statusCode", body.StatusCode),
			)
		} else if report.Type == "intervention" {
			var body InterventionReportBody
			if err := json.Unmarshal(report.Body, &body); err != nil {
				log.Ctx(ctx).WarnContext(ctx, "failed to decode intervention report body", slog.Any("error", err))
				continue
			}
			if isBrowserExtensionValue(body.SourceFile) {
				continue
			}
			log.Ctx(ctx).WarnContext(ctx, "Browser Intervention",
				slog.String("type", reportType),
				slog.String("url", reportURL),
				slog.String("user_agent", reportUA),
				slog.String("id", truncateReportField(body.ID, maxReportFieldLen)),
				slog.String("reportMessage", truncateReportField(body.Message, maxReportMessageLen)),
				slog.String("sourceFile", truncateReportField(body.SourceFile, maxReportFieldLen)),
				slog.Int("lineNumber", body.LineNumber),
				slog.Int("columnNumber", body.ColumnNumber),
			)
		} else if report.Type == "x-notification-error" {
			if !allowSyntheticReports {
				continue
			}
			// Synthetic report sent by the service worker to leverage the existing browser report ingestion pipeline
			var body NotificationErrorReportBody
			if err := json.Unmarshal(report.Body, &body); err != nil {
				log.Ctx(ctx).WarnContext(ctx, "failed to decode notification error report body", slog.Any("error", err))
				continue
			}
			if shouldIgnoreNotificationError(body, reqHost) {
				continue
			}
			logSynthetic("Service Worker Notification Error",
				slog.String("type", reportType),
				slog.String("url", reportURL),
				slog.String("user_agent", reportUA),
				slog.String("reportMessage", truncateReportField(body.Message, maxReportMessageLen)),
				slog.String("name", truncateReportField(body.Name, maxReportFieldLen)),
				slog.String("phase", truncateReportField(body.Phase, maxReportFieldLen)),
				slog.String("title", truncateReportField(body.Title, maxReportFieldLen)),
				slog.String("tag", truncateReportField(body.Tag, maxReportFieldLen)),
				slog.String("stack", truncateReportField(body.Stack, maxReportStackLen)),
				slog.String("reportData", serializeReportData(body.Data, maxReportDataLen)),
			)
		} else if report.Type == "x-js-error" {
			if !allowSyntheticReports {
				continue
			}
			// Synthetic report sent by the web app for uncaught exceptions, unhandled rejections, and React error boundaries
			var body JSErrorReportBody
			if err := json.Unmarshal(report.Body, &body); err != nil {
				log.Ctx(ctx).WarnContext(ctx, "failed to decode js error report body", slog.Any("error", err))
				continue
			}
			if shouldIgnoreJSError(body, reqHost) {
				continue
			}
			logSynthetic("Browser JavaScript Error",
				slog.String("type", reportType),
				slog.String("url", reportURL),
				slog.String("user_agent", reportUA),
				slog.String("source", truncateReportField(body.Source, maxReportFieldLen)),
				slog.String("name", truncateReportField(body.Name, maxReportFieldLen)),
				slog.String("reportMessage", truncateReportField(body.Message, maxReportMessageLen)),
				slog.String("filename", truncateReportField(body.Filename, maxReportFieldLen)),
				slog.Int("lineNumber", body.LineNumber),
				slog.Int("columnNumber", body.ColumnNumber),
				slog.String("stack", truncateReportField(body.Stack, maxReportStackLen)),
				slog.String("componentStack", truncateReportField(body.ComponentStack, maxReportStackLen)),
			)
		} else {
			log.Ctx(ctx).WarnContext(ctx, "unknown browser report type",
				slog.String("type", reportType),
				slog.String("url", reportURL),
				slog.String("user_agent", reportUA),
			)
		}
	}

	w.WriteHeader(http.StatusNoContent)
}
