package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/feats"
	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/storage"
	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
)

func setupTestLogger(ctx context.Context) (context.Context, *bytes.Buffer) {
	buf := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{
		Level: slog.LevelDebug,
	}))
	return log.With(ctx, logger), buf
}

func withTestAuthUser(ctx context.Context, userID string) context.Context {
	return context.WithValue(ctx, userContextKey, types.User{ID: userID})
}

func TestReportBrowser(t *testing.T) {
	t.Run("Handle CSP Violation", func(t *testing.T) {
		payload := "[{\"age\": 10, \"body\": {\"blockedURL\": \"https://example.com/blocked\", \"columnNumber\": 12, \"disposition\": \"enforce\", \"documentURL\": \"https://example.com/doc\", \"effectiveDirective\": \"script-src\", \"lineNumber\": 34, \"originalPolicy\": \"default-src 'self'\", \"referrer\": \"https://example.com/ref\", \"sample\": \"\", \"sourceFile\": \"https://example.com/source\", \"statusCode\": 200}, \"type\": \"csp-violation\", \"url\": \"https://example.com/doc\", \"user_agent\": \"Mozilla/5.0\"}]"

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/reports+json")
		ctx, buf := setupTestLogger(req.Context())
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
		logOutput := buf.String()
		assert.Contains(t, logOutput, `"level":"WARN"`)
		assert.NotContains(t, logOutput, `"level":"ERROR"`)
		assert.Contains(t, logOutput, "CSP Violation")
		assert.Contains(t, logOutput, "https://example.com/blocked")
		assert.Contains(t, logOutput, "script-src")
	})

	t.Run("Handle Intervention", func(t *testing.T) {
		payload := "[{\"age\": 10, \"body\": {\"id\": \"HeavyAdIntervention\", \"message\": \"Ad was heavy\", \"sourceFile\": \"https://example.com/ad.js\", \"lineNumber\": 10, \"columnNumber\": 5}, \"type\": \"intervention\", \"url\": \"https://example.com/doc\", \"user_agent\": \"Mozilla/5.0\"}]"

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/reports+json")
		ctx, buf := setupTestLogger(req.Context())
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
		logOutput := buf.String()
		assert.Contains(t, logOutput, `"level":"WARN"`)
		assert.NotContains(t, logOutput, `"level":"ERROR"`)
		assert.Contains(t, logOutput, "Browser Intervention")
		assert.Contains(t, logOutput, "HeavyAdIntervention")
		assert.Contains(t, logOutput, `"reportMessage":"Ad was heavy"`)
	})

	t.Run("Handle Notification Error", func(t *testing.T) {
		payload := "[{\"age\": 5, \"body\": {\"message\": \"Failed to load notification icon\", \"name\": \"TypeError\", \"phase\": \"primary_show_notification\", \"title\": \"RateRudder Alert\", \"tag\": \"price-spike\", \"stack\": \"TypeError: Failed to load icon...\", \"data\": {\"url\": \"/dashboard\"}}, \"type\": \"x-notification-error\", \"url\": \"https://example.com/sw.js\", \"user_agent\": \"Mozilla/5.0\"}]"

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/json")
		ctx, buf := setupTestLogger(withTestAuthUser(req.Context(), "user-1"))
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
		logOutput := buf.String()
		assert.Contains(t, logOutput, `"level":"ERROR"`)
		assert.Contains(t, logOutput, "Service Worker Notification Error")
		assert.Contains(t, logOutput, `"reportMessage":"Failed to load notification icon"`)
		assert.Contains(t, logOutput, "primary_show_notification")
		assert.Contains(t, logOutput, "RateRudder Alert")
		assert.Contains(t, logOutput, "price-spike")
		assert.Contains(t, logOutput, "TypeError")
		assert.Contains(t, logOutput, `"reportData":"{\"url\":\"/dashboard\"}"`)
	})

	t.Run("Handle Invalid Notification Error Body", func(t *testing.T) {
		payload := "[{\"age\": 5, \"body\": \"invalid body string\", \"type\": \"x-notification-error\", \"url\": \"https://example.com/sw.js\", \"user_agent\": \"Mozilla/5.0\"}]"

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/json")
		ctx, buf := setupTestLogger(req.Context())
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
		assert.Contains(t, buf.String(), "failed to decode notification error report body")
	})

	t.Run("Handle Invalid JSON", func(t *testing.T) {
		payload := "invalid json"

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/json")
		ctx, buf := setupTestLogger(req.Context())
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, buf.String(), "failed to decode browser report body")
	})

	t.Run("Handle Ignore Unknown Type", func(t *testing.T) {
		payload := "[{\"age\": 10, \"body\": {}, \"type\": \"unknown-report-type\", \"url\": \"https://example.com/doc\", \"user_agent\": \"Mozilla/5.0\"}]"

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/reports+json")
		ctx, buf := setupTestLogger(req.Context())
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
		assert.Contains(t, buf.String(), "unknown browser report type")
	})

	t.Run("Handle Invalid CSP Violation Body", func(t *testing.T) {
		payload := "[{\"age\": 10, \"body\": \"invalid csp body format\", \"type\": \"csp-violation\", \"url\": \"https://example.com/doc\", \"user_agent\": \"Mozilla/5.0\"}]"

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/reports+json")
		ctx, buf := setupTestLogger(req.Context())
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
		assert.Contains(t, buf.String(), "failed to decode csp violation report body")
	})

	t.Run("Handle Invalid Intervention Body", func(t *testing.T) {
		payload := "[{\"age\": 10, \"body\": \"invalid intervention body format\", \"type\": \"intervention\", \"url\": \"https://example.com/doc\", \"user_agent\": \"Mozilla/5.0\"}]"

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/reports+json")
		ctx, buf := setupTestLogger(req.Context())
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
		assert.Contains(t, buf.String(), "failed to decode intervention report body")
	})

	t.Run("Handle Multiple Reports", func(t *testing.T) {
		payload := "[{\"age\": 10, \"body\": {\"blockedURL\": \"https://example.com/blocked\", \"columnNumber\": 12, \"disposition\": \"enforce\", \"documentURL\": \"https://example.com/doc\", \"effectiveDirective\": \"script-src\", \"lineNumber\": 34, \"originalPolicy\": \"default-src 'self'\", \"referrer\": \"https://example.com/ref\", \"sample\": \"\", \"sourceFile\": \"https://example.com/source\", \"statusCode\": 200}, \"type\": \"csp-violation\", \"url\": \"https://example.com/doc\", \"user_agent\": \"Mozilla/5.0\"}, {\"age\": 10, \"body\": {\"id\": \"HeavyAdIntervention\", \"message\": \"Ad was heavy\", \"sourceFile\": \"https://example.com/ad.js\", \"lineNumber\": 10, \"columnNumber\": 5}, \"type\": \"intervention\", \"url\": \"https://example.com/doc\", \"user_agent\": \"Mozilla/5.0\"}]"

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/reports+json")
		ctx, buf := setupTestLogger(req.Context())
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)

		logOutput := buf.String()
		logLines := strings.Split(strings.TrimSpace(logOutput), "\n")
		// The logger adds an extra empty string from the last newline
		if len(logLines) > 0 && logLines[len(logLines)-1] == "" {
			logLines = logLines[:len(logLines)-1]
		}
		require.Len(t, logLines, 2, "Expected exactly two log entries")

		assert.Contains(t, logLines[0], "CSP Violation")
		assert.Contains(t, logLines[0], "https://example.com/blocked")

		assert.Contains(t, logLines[1], "Browser Intervention")
		assert.Contains(t, logLines[1], "HeavyAdIntervention")
	})

	t.Run("Handle Empty Report Array", func(t *testing.T) {
		payload := "[]"

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/json")
		ctx, buf := setupTestLogger(req.Context())
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)

		// Ensure nothing is logged when there are no reports
		assert.Empty(t, buf.String())
	})

	t.Run("Handle Mixed Batch (Valid, Invalid, Unknown)", func(t *testing.T) {
		// This payload contains an unknown type, an invalid formatted CSP report,
		// a valid intervention, and a valid CSP report. This asserts that the loop
		// doesn't return early on errors and processes the full batch.
		payload := `[
			{"age": 10, "body": {}, "type": "unknown-report-type", "url": "https://example.com/doc", "user_agent": "Mozilla/5.0"},
			{"age": 10, "body": "invalid csp body format", "type": "csp-violation", "url": "https://example.com/doc", "user_agent": "Mozilla/5.0"},
			{"age": 10, "body": {"id": "HeavyAdIntervention", "message": "Ad was heavy", "sourceFile": "https://example.com/ad.js", "lineNumber": 10, "columnNumber": 5}, "type": "intervention", "url": "https://example.com/doc", "user_agent": "Mozilla/5.0"},
			{"age": 10, "body": {"blockedURL": "https://example.com/blocked", "columnNumber": 12, "disposition": "enforce", "documentURL": "https://example.com/doc", "effectiveDirective": "script-src", "lineNumber": 34, "originalPolicy": "default-src 'self'", "referrer": "https://example.com/ref", "sample": "", "sourceFile": "https://example.com/source", "statusCode": 200}, "type": "csp-violation", "url": "https://example.com/doc", "user_agent": "Mozilla/5.0"}
		]`

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/reports+json")
		ctx, buf := setupTestLogger(req.Context())
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)

		logOutput := buf.String()
		logLines := strings.Split(strings.TrimSpace(logOutput), "\n")
		// The logger adds an extra empty string from the last newline
		if len(logLines) > 0 && logLines[len(logLines)-1] == "" {
			logLines = logLines[:len(logLines)-1]
		}
		require.Len(t, logLines, 4, "Expected exactly four log entries (1 unknown, 1 invalid csp, 1 valid intervention, 1 valid csp)")

		// Assertions verify the handler processed everything in order
		assert.Contains(t, logLines[0], "unknown browser report type")

		assert.Contains(t, logLines[1], "failed to decode csp violation report body")

		assert.Contains(t, logLines[2], "Browser Intervention")
		assert.Contains(t, logLines[2], "HeavyAdIntervention")

		assert.Contains(t, logLines[3], "CSP Violation")
		assert.Contains(t, logLines[3], "https://example.com/blocked")
	})

	t.Run("Handle Too Many Reports", func(t *testing.T) {
		// Generate an array of 15 reports
		var reports []map[string]any
		for i := 0; i < 15; i++ {
			reports = append(reports, map[string]any{
				"type": "unknown-report-type",
				"url":  "https://example.com/doc",
			})
		}
		payload, err := json.Marshal(reports)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBuffer(payload))
		req.Header.Set("Content-Type", "application/reports+json")
		ctx, buf := setupTestLogger(req.Context())
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)

		logOutput := buf.String()
		assert.Contains(t, logOutput, "too many browser reports in single request")

		logLines := strings.Split(strings.TrimSpace(logOutput), "\n")
		// The logger adds an extra empty string from the last newline
		if len(logLines) > 0 && logLines[len(logLines)-1] == "" {
			logLines = logLines[:len(logLines)-1]
		}
		// 1 log for the warning + 5 logs for the capped reports
		require.Len(t, logLines, 6)
	})

	t.Run("Handle Notification Error Relative URL And Host Port", func(t *testing.T) {
		payload := `[{"age": 0, "body": {"message": "Registration showNotification rejected", "name": "NotAllowedError", "phase": "fallback_show_notification"}, "type": "x-notification-error", "url": "/sw.js", "user_agent": "Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1"}]`

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Host = "raterudder.com:8443"
		ctx, buf := setupTestLogger(withTestAuthUser(req.Context(), "user-1"))
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
		logOutput := buf.String()
		assert.Contains(t, logOutput, `"level":"ERROR"`)
		assert.Contains(t, logOutput, "Service Worker Notification Error")
		assert.Contains(t, logOutput, "Registration showNotification rejected")
	})

	t.Run("Handle First-Party CSP Violation With Host Port", func(t *testing.T) {
		payload := `[{"age": 2, "body": {"blockedURL": "https://unapproved-cdn.example.org/app.js", "documentURL": "https://raterudder.com/dashboard", "effectiveDirective": "script-src", "sourceFile": "https://raterudder.com/assets/index.js", "statusCode": 200}, "type": "csp-violation", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"}]`

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/reports+json")
		req.Host = "raterudder.com:443"
		ctx, buf := setupTestLogger(req.Context())
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
		logOutput := buf.String()
		assert.Contains(t, logOutput, `"level":"WARN"`)
		assert.NotContains(t, logOutput, `"level":"ERROR"`)
		assert.Contains(t, logOutput, "CSP Violation")
		assert.Contains(t, logOutput, "https://unapproved-cdn.example.org/app.js")
	})

	t.Run("Ignore HeadlessChrome In Report UserAgent", func(t *testing.T) {
		payload := `[
			{"age": 1, "body": {"blockedURL": "https://raterudder.com/blocked", "documentURL": "https://raterudder.com/dashboard", "effectiveDirective": "connect-src"}, "type": "csp-violation", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/131.0.0.0 Safari/537.36"},
			{"age": 1, "body": {"id": "HeavyAdIntervention", "message": "Intervention"}, "type": "intervention", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0 HeadlessChrome/131.0.0.0"},
			{"age": 1, "body": {"message": "Notification failed"}, "type": "x-notification-error", "url": "/sw.js", "user_agent": "Mozilla/5.0 HeadlessChrome/131.0.0.0"}
		]`

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Host = "raterudder.com"
		ctx, buf := setupTestLogger(req.Context())
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
		assert.Empty(t, buf.String())
	})

	t.Run("Ignore Automated Request UserAgent Header", func(t *testing.T) {
		payload := `[{"age": 1, "body": {"blockedURL": "https://raterudder.com/blocked", "documentURL": "https://raterudder.com/dashboard", "effectiveDirective": "script-src"}, "type": "csp-violation", "url": "https://raterudder.com/dashboard", "user_agent": ""}]`

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/reports+json")
		req.Host = "raterudder.com"
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/131.0.0.0 Safari/537.36")
		ctx, buf := setupTestLogger(req.Context())
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
		assert.Empty(t, buf.String())
	})

	t.Run("Ignore Other Automated UserAgents", func(t *testing.T) {
		payload := `[
			{"age": 1, "body": {"blockedURL": "https://raterudder.com/blocked", "documentURL": "https://raterudder.com/", "effectiveDirective": "script-src"}, "type": "csp-violation", "url": "https://raterudder.com/", "user_agent": "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"},
			{"age": 1, "body": {"blockedURL": "https://raterudder.com/blocked", "documentURL": "https://raterudder.com/", "effectiveDirective": "script-src"}, "type": "csp-violation", "url": "https://raterudder.com/", "user_agent": "Mozilla/5.0 Playwright/1.48"}
		]`

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/reports+json")
		req.Host = "raterudder.com"
		ctx, buf := setupTestLogger(req.Context())
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
		assert.Empty(t, buf.String())
	})

	t.Run("Ignore Cross-Origin URLs And DocumentURLs", func(t *testing.T) {
		payload := `[
			{"age": 1, "body": {"blockedURL": "https://other.example.com/script.js", "documentURL": "https://other.example.com/page", "effectiveDirective": "script-src"}, "type": "csp-violation", "url": "https://other.example.com/page", "user_agent": "Mozilla/5.0"},
			{"age": 1, "body": {"blockedURL": "https://other.example.com/script.js", "documentURL": "https://translate.googleusercontent.com/translate_c", "effectiveDirective": "script-src"}, "type": "csp-violation", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"},
			{"age": 1, "body": {"blockedURL": "inline", "documentURL": "about:blank", "effectiveDirective": "script-src"}, "type": "csp-violation", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"},
			{"age": 1, "body": {"id": "Intervention", "message": "Cross-origin intervention"}, "type": "intervention", "url": "https://other.example.com/page", "user_agent": "Mozilla/5.0"},
			{"age": 1, "body": {"message": "Spoofed notification error"}, "type": "x-notification-error", "url": "https://other.example.com/sw.js", "user_agent": "Mozilla/5.0"}
		]`

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Host = "raterudder.com"
		ctx, buf := setupTestLogger(req.Context())
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
		assert.Empty(t, buf.String())
	})

	t.Run("Ignore Protocol-Relative URL", func(t *testing.T) {
		payload := `[{"age": 1, "body": {"message": "Protocol-relative URL"}, "type": "x-notification-error", "url": "//other.example.com/sw.js", "user_agent": "Mozilla/5.0"}]`

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Host = "raterudder.com"
		ctx, buf := setupTestLogger(req.Context())
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
		assert.Empty(t, buf.String())
	})

	t.Run("Ignore Browser Extension Sources And BlockedURLs", func(t *testing.T) {
		batch1 := `[
			{"age": 1, "body": {"blockedURL": "wasm-eval", "documentURL": "https://raterudder.com/dashboard", "effectiveDirective": "script-src", "sourceFile": "chrome-extension"}, "type": "csp-violation", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"},
			{"age": 1, "body": {"blockedURL": "inline", "documentURL": "https://raterudder.com/dashboard", "effectiveDirective": "style-src", "sourceFile": "chrome-extension"}, "type": "csp-violation", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"},
			{"age": 1, "body": {"blockedURL": "eval", "documentURL": "https://raterudder.com/dashboard", "effectiveDirective": "script-src", "sourceFile": "chrome-extension://nkbihfbeogaeaoehlefnkodbefgpgknn/inpage.js"}, "type": "csp-violation", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"},
			{"age": 1, "body": {"blockedURL": "chrome-extension", "documentURL": "https://raterudder.com/dashboard", "effectiveDirective": "script-src", "sourceFile": ""}, "type": "csp-violation", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"},
			{"age": 1, "body": {"blockedURL": "moz-extension://1234-5678/inject.js", "documentURL": "https://raterudder.com/dashboard", "effectiveDirective": "script-src", "sourceFile": ""}, "type": "csp-violation", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"}
		]`
		batch2 := `[
			{"age": 1, "body": {"blockedURL": "inline", "documentURL": "https://raterudder.com/dashboard", "effectiveDirective": "script-src", "sourceFile": "safari-web-extension://ABCD/content.js"}, "type": "csp-violation", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"},
			{"age": 1, "body": {"id": "ExtensionIntervention", "message": "Extension intervention", "sourceFile": "chrome-extension"}, "type": "intervention", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"}
		]`

		for _, payload := range []string{batch1, batch2} {
			req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
			req.Header.Set("Content-Type", "application/reports+json")
			req.Host = "raterudder.com"
			ctx, buf := setupTestLogger(req.Context())
			req = req.WithContext(ctx)
			w := httptest.NewRecorder()

			srv := &Server{}
			srv.handleReportBrowser(w, req)

			assert.Equal(t, http.StatusNoContent, w.Code)
			assert.Empty(t, buf.String())
		}
	})

	t.Run("Ignore Third-Party Media-Src Blocks But Log First-Party Media-Src", func(t *testing.T) {
		payload := `[
			{"age": 1, "body": {"blockedURL": "https://ssl.gstatic.com/dictionary/static/sounds/beep.mp3", "documentURL": "https://raterudder.com/dashboard", "effectiveDirective": "media-src", "sourceFile": ""}, "type": "csp-violation", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"},
			{"age": 1, "body": {"blockedURL": "https", "documentURL": "https://raterudder.com/dashboard", "effectiveDirective": "media-src", "sourceFile": ""}, "type": "csp-violation", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"},
			{"age": 1, "body": {"blockedURL": "https://raterudder.com/audio/alert.mp3", "documentURL": "https://raterudder.com/dashboard", "effectiveDirective": "media-src", "sourceFile": "https://raterudder.com/assets/index.js"}, "type": "csp-violation", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"}
		]`

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/reports+json")
		req.Host = "raterudder.com"
		ctx, buf := setupTestLogger(req.Context())
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
		logLines := strings.Split(strings.TrimSpace(buf.String()), "\n")
		if assert.Len(t, logLines, 1) {
			assert.Contains(t, logLines[0], `"level":"WARN"`)
			assert.Contains(t, logLines[0], "CSP Violation")
			assert.Contains(t, logLines[0], "https://raterudder.com/audio/alert.mp3")
		}
	})

	t.Run("Handle Edge Cases Blob Worker IPv6 Host And Empty URLs", func(t *testing.T) {
		batch1 := `[
			{"age": 1, "body": {"blockedURL": "", "documentURL": "", "effectiveDirective": "media-src"}, "type": "csp-violation", "url": "", "user_agent": "Mozilla/5.0"},
			{"age": 1, "body": {"message": "Empty URL notification"}, "type": "x-notification-error", "url": "", "user_agent": "Mozilla/5.0"},
			{"age": 1, "body": {"blockedURL": "https://evil.example.org/x.js", "documentURL": "http://[::1]:8080/dashboard", "effectiveDirective": "script-src"}, "type": "csp-violation", "url": "blob:http://[::1]:8080/worker-id", "user_agent": "Mozilla/5.0"},
			{"age": 1, "body": {"blockedURL": "data:audio/wav;base64,AAAA", "documentURL": "http://[::1]:8080/dashboard", "effectiveDirective": "media-src"}, "type": "csp-violation", "url": "", "user_agent": "Mozilla/5.0"},
			{"age": 1, "body": {"blockedURL": "blob", "documentURL": "http://[::1]:8080/dashboard", "effectiveDirective": "media-src"}, "type": "csp-violation", "url": "http://[::1]:8080/dashboard", "user_agent": "Mozilla/5.0"}
		]`
		batch2 := `[
			{"age": 1, "body": {"blockedURL": "", "documentURL": "http://[::1]:8080/dashboard", "effectiveDirective": "media-src"}, "type": "csp-violation", "url": "http://[::1]:8080/dashboard", "user_agent": "Mozilla/5.0"},
			{"age": 1, "body": {"blockedURL": "inline", "documentURL": "://bad-url", "effectiveDirective": "script-src"}, "type": "csp-violation", "url": "http://[::1]:8080/dashboard", "user_agent": "Mozilla/5.0"}
		]`

		var totalLines []string
		for _, payload := range []string{batch1, batch2} {
			req := httptest.NewRequest(http.MethodPost, "http://[::1]:8080/api/report/browser", bytes.NewBufferString(payload))
			req.Header.Set("Content-Type", "application/reports+json")
			req.Host = ""
			ctx, buf := setupTestLogger(req.Context())
			req = req.WithContext(ctx)
			w := httptest.NewRecorder()

			srv := &Server{}
			srv.handleReportBrowser(w, req)

			assert.Equal(t, http.StatusNoContent, w.Code)
			if trimmed := strings.TrimSpace(buf.String()); trimmed != "" {
				totalLines = append(totalLines, strings.Split(trimmed, "\n")...)
			}
		}
		require.Len(t, totalLines, 4)
		for _, line := range totalLines {
			assert.Contains(t, line, `"level":"WARN"`)
		}
	})

	t.Run("Handle JS Error", func(t *testing.T) {
		payload := `[{"age": 0, "body": {"message": "Cannot read properties of undefined (reading 'soc')", "name": "TypeError", "source": "react-error-boundary", "filename": "https://example.com/assets/Dashboard-abc123.js", "lineNumber": 42, "columnNumber": 17, "stack": "TypeError: Cannot read properties...\n    at Dashboard (https://example.com/assets/Dashboard-abc123.js:42:17)", "componentStack": "\n    at Dashboard\n    at App"}, "type": "x-js-error", "url": "https://example.com/dashboard", "user_agent": "Mozilla/5.0"}]`

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/json")
		ctx, buf := setupTestLogger(withTestAuthUser(req.Context(), "user-1"))
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
		logOutput := buf.String()
		assert.Contains(t, logOutput, `"level":"ERROR"`)
		assert.Contains(t, logOutput, "Browser JavaScript Error")
		assert.Contains(t, logOutput, `"type":"x-js-error"`)
		assert.Contains(t, logOutput, `"source":"react-error-boundary"`)
		assert.Contains(t, logOutput, `"name":"TypeError"`)
		assert.Contains(t, logOutput, `"reportMessage":"Cannot read properties of undefined (reading 'soc')"`)
		assert.Contains(t, logOutput, `"lineNumber":42`)
		assert.Contains(t, logOutput, `"columnNumber":17`)
		assert.Contains(t, logOutput, "at Dashboard")
	})

	t.Run("Handle Invalid JS Error Body", func(t *testing.T) {
		payload := `[{"age": 0, "body": "not an object", "type": "x-js-error", "url": "https://example.com/dashboard", "user_agent": "Mozilla/5.0"}]`

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/json")
		ctx, buf := setupTestLogger(req.Context())
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
		assert.Contains(t, buf.String(), "failed to decode js error report body")
	})

	t.Run("Ignore Noisy And External JS Errors", func(t *testing.T) {
		batches := []string{
			`[
				{"age": 0, "body": {"message": "", "stack": ""}, "type": "x-js-error", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"},
				{"age": 0, "body": {"message": "Script error.", "source": "onerror"}, "type": "x-js-error", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"},
				{"age": 0, "body": {"message": "ResizeObserver loop completed with undelivered notifications.", "source": "onerror"}, "type": "x-js-error", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"},
				{"age": 0, "body": {"message": "Extension error", "filename": "chrome-extension://abcdef/content.js", "source": "onerror"}, "type": "x-js-error", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"},
				{"age": 0, "body": {"message": "Third-party error", "filename": "https://cdn.other.example/widget.js", "source": "onerror"}, "type": "x-js-error", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"}
			]`,
			`[
				{"age": 0, "body": {"message": "Wallet error", "stack": "Error: Wallet error\n    at inpage (chrome-extension://nkbihfbeogaeaoehlefnkodbefgpgknn/inpage.js:1:234)", "source": "unhandledrejection"}, "type": "x-js-error", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"},
				{"age": 0, "body": {"message": "Cross-origin stack", "stack": "TypeError: boom\n    at init (https://cdn.other.example/widget.js:10:5)", "source": "unhandledrejection"}, "type": "x-js-error", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"},
				{"age": 0, "body": {"name": "AbortError", "message": "The user aborted a request.", "source": "unhandledrejection"}, "type": "x-js-error", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"},
				{"age": 0, "body": {"name": "TypeError", "message": "Failed to fetch", "source": "unhandledrejection"}, "type": "x-js-error", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"},
				{"age": 0, "body": {"name": "TypeError", "message": "Load failed", "source": "unhandledrejection"}, "type": "x-js-error", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"}
			]`,
			`[
				{"age": 0, "body": {"name": "TypeError", "message": "NetworkError when attempting to fetch resource.", "source": "unhandledrejection"}, "type": "x-js-error", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"},
				{"age": 0, "body": {"name": "TypeError", "message": "Failed to fetch dynamically imported module: https://raterudder.com/assets/Dashboard-old.js", "source": "unhandledrejection"}, "type": "x-js-error", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"},
				{"age": 0, "body": {"name": "ChunkLoadError", "message": "Loading chunk 42 failed", "source": "onerror"}, "type": "x-js-error", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"}
			]`,
		}

		for _, payload := range batches {
			req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
			req.Header.Set("Content-Type", "application/json")
			req.Host = "raterudder.com"
			ctx, buf := setupTestLogger(withTestAuthUser(req.Context(), "user-1"))
			req = req.WithContext(ctx)
			w := httptest.NewRecorder()

			srv := &Server{}
			srv.handleReportBrowser(w, req)

			assert.Equal(t, http.StatusNoContent, w.Code)
			assert.Empty(t, buf.String())
		}
	})

	t.Run("Ignore Noisy Notification Errors", func(t *testing.T) {
		payload := `[
			{"age": 0, "body": {"name": "AbortError", "message": "Registration showNotification rejected", "phase": "primary_show_notification"}, "type": "x-notification-error", "url": "/sw.js", "user_agent": "Mozilla/5.0"},
			{"age": 0, "body": {"name": "TypeError", "message": "Failed to fetch", "phase": "primary_show_notification"}, "type": "x-notification-error", "url": "/sw.js", "user_agent": "Mozilla/5.0"},
			{"age": 0, "body": {"name": "TypeError", "message": "Failed to fetch dynamically imported module: https://raterudder.com/assets/sw.js"}, "type": "x-notification-error", "url": "/sw.js", "user_agent": "Mozilla/5.0"},
			{"age": 0, "body": {"message": "Extension stack", "stack": "Error: ext\n    at fn (moz-extension://1234/bg.js:1:1)"}, "type": "x-notification-error", "url": "/sw.js", "user_agent": "Mozilla/5.0"},
			{"age": 0, "body": {"message": "Cross-origin stack", "stack": "Error: third party\n    at fn (https://cdn.other.example/sw.js:1:1)"}, "type": "x-notification-error", "url": "/sw.js", "user_agent": "Mozilla/5.0"}
		]`

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Host = "raterudder.com"
		ctx, buf := setupTestLogger(withTestAuthUser(req.Context(), "user-1"))
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
		assert.Empty(t, buf.String())
	})

	t.Run("Preserve API Core HTTP Errors Like Failed To Fetch Settings", func(t *testing.T) {
		payload := `[{"age": 0, "body": {"message": "Failed to fetch settings", "name": "Error", "source": "unhandledrejection", "stack": "Error: Failed to fetch settings\n    at fetchSettings (https://raterudder.com/assets/index.js:46:15)"}, "type": "x-js-error", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"}]`

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Host = "raterudder.com"
		ctx, buf := setupTestLogger(withTestAuthUser(req.Context(), "user-1"))
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
		assert.Contains(t, buf.String(), `"level":"ERROR"`)
		assert.Contains(t, buf.String(), `"reportMessage":"Failed to fetch settings"`)
	})

	t.Run("Truncate Oversized JS Error Fields And Bound Log Under 16KB", func(t *testing.T) {
		longField := strings.Repeat("f", maxReportFieldLen+500)
		longMsg := strings.Repeat("a", maxReportMessageLen+500)
		longStack := strings.Repeat("b", maxReportStackLen+1000)
		longComponentStack := strings.Repeat("c", maxReportStackLen+1000)
		reports := []map[string]any{
			{
				"age":        0,
				"type":       "x-js-error",
				"url":        "https://raterudder.com/dashboard?" + strings.Repeat("q", maxReportFieldLen+200),
				"user_agent": "Mozilla/5.0 " + longField,
				"body": map[string]any{
					"message":        longMsg,
					"name":           longField,
					"source":         longField,
					"filename":       "https://raterudder.com/" + longField,
					"stack":          longStack,
					"componentStack": longComponentStack,
				},
			},
		}
		payload, err := json.Marshal(reports)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBuffer(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Host = "raterudder.com"
		// Use a ReplaceAttr matching pkg/log to verify single top-level "message" key
		buf := &bytes.Buffer{}
		logger := slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{
			Level: slog.LevelDebug,
			ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
				if len(groups) == 0 && a.Key == slog.MessageKey {
					a.Key = "message"
				}
				return a
			},
		}))
		req = req.WithContext(log.With(withTestAuthUser(req.Context(), "user-1"), logger))
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
		rawLine := buf.String()
		assert.Less(t, len(rawLine), 16*1024, "structured log line must stay under 16 KB")
		assert.Equal(t, 1, strings.Count(rawLine, `"message":`), "must have exactly one top-level message key")

		var entry map[string]any
		require.NoError(t, json.Unmarshal(buf.Bytes(), &entry))
		assert.Equal(t, "Browser JavaScript Error", entry["message"])
		assert.Equal(t, maxReportMessageLen, len(entry["reportMessage"].(string)))
		assert.Equal(t, maxReportStackLen, len(entry["stack"].(string)))
		assert.Equal(t, maxReportStackLen, len(entry["componentStack"].(string)))
		assert.Equal(t, maxReportFieldLen, len(entry["url"].(string)))
		assert.Equal(t, maxReportFieldLen, len(entry["user_agent"].(string)))
	})

	t.Run("Truncate Oversized Notification Error Fields And ReportData Under 16KB", func(t *testing.T) {
		bigData := map[string]any{
			"url":   "/dashboard",
			"extra": strings.Repeat("x", maxReportDataLen+2000),
		}
		reports := []map[string]any{
			{
				"age":        0,
				"type":       "x-notification-error",
				"url":        "https://raterudder.com/sw.js",
				"user_agent": "Mozilla/5.0",
				"body": map[string]any{
					"message": strings.Repeat("m", maxReportMessageLen+500),
					"name":    "TypeError",
					"phase":   strings.Repeat("p", maxReportFieldLen+200),
					"title":   strings.Repeat("t", maxReportFieldLen+200),
					"tag":     strings.Repeat("g", maxReportFieldLen+200),
					"stack":   strings.Repeat("s", maxReportStackLen+1000),
					"data":    bigData,
				},
			},
		}
		payload, err := json.Marshal(reports)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBuffer(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Host = "raterudder.com"
		ctx, buf := setupTestLogger(withTestAuthUser(req.Context(), "user-1"))
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusNoContent, w.Code)
		assert.Less(t, buf.Len(), 16*1024, "notification error log line must stay under 16 KB")
		var entry map[string]any
		require.NoError(t, json.Unmarshal(buf.Bytes(), &entry))
		assert.Equal(t, maxReportMessageLen, len(entry["reportMessage"].(string)))
		assert.NotEmpty(t, entry["reportData"].(string))
		assert.LessOrEqual(t, len(entry["reportData"].(string)), maxReportDataLen)
		assert.Equal(t, maxReportStackLen, len(entry["stack"].(string)))
		assert.NotContains(t, entry, "data")
		assert.NotContains(t, entry, "message")
	})

	t.Run("Reject Body Larger Than 64 KiB", func(t *testing.T) {
		oversized := `[{"age": 0, "type": "x-js-error", "url": "https://raterudder.com/dashboard", "body": {"message": "` + strings.Repeat("a", maxBrowserReportBodyBytes+1024) + `"}}]`

		req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(oversized))
		req.Header.Set("Content-Type", "application/json")
		req.Host = "raterudder.com"
		ctx, buf := setupTestLogger(req.Context())
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()

		srv := &Server{}
		srv.handleReportBrowser(w, req)

		assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
		assert.NotContains(t, buf.String(), `"level":"ERROR"`)
	})

	t.Run("Return 415 For Unsupported Content-Type", func(t *testing.T) {
		payload := `[{"age": 0, "type": "csp-violation", "url": "https://raterudder.com/dashboard", "body": {"documentURL": "https://raterudder.com/dashboard", "effectiveDirective": "script-src"}}]`

		for _, ct := range []string{"", "text/plain", "application/x-www-form-urlencoded", "invalid/;;content-type"} {
			req := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
			if ct != "" {
				req.Header.Set("Content-Type", ct)
			}
			req.Host = "raterudder.com"
			ctx, buf := setupTestLogger(req.Context())
			req = req.WithContext(ctx)
			w := httptest.NewRecorder()

			srv := &Server{}
			srv.handleReportBrowser(w, req)

			assert.Equal(t, http.StatusUnsupportedMediaType, w.Code, "Content-Type=%q", ct)
			assert.Empty(t, buf.String())
		}
	})

	t.Run("Ignore Synthetic Reports On Cross-Site Or Reports+JSON Requests", func(t *testing.T) {
		payload := `[
			{"age": 0, "body": {"message": "Synthetic JS crash", "name": "TypeError", "source": "onerror"}, "type": "x-js-error", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"},
			{"age": 0, "body": {"message": "Synthetic SW crash", "name": "TypeError", "phase": "primary_show_notification"}, "type": "x-notification-error", "url": "/sw.js", "user_agent": "Mozilla/5.0"}
		]`

		// 1. application/reports+json must ignore synthetic reports
		reqReports := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		reqReports.Header.Set("Content-Type", "application/reports+json")
		reqReports.Host = "raterudder.com"
		ctx1, buf1 := setupTestLogger(withTestAuthUser(reqReports.Context(), "user-1"))
		reqReports = reqReports.WithContext(ctx1)
		w1 := httptest.NewRecorder()
		(&Server{}).handleReportBrowser(w1, reqReports)
		assert.Equal(t, http.StatusNoContent, w1.Code)
		assert.Empty(t, buf1.String())

		// 2. cross-site application/json must ignore synthetic reports
		reqCrossSite := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(payload))
		reqCrossSite.Header.Set("Content-Type", "application/json")
		reqCrossSite.Header.Set("Sec-Fetch-Site", "cross-site")
		reqCrossSite.Header.Set("Origin", "https://attacker.example")
		reqCrossSite.Host = "raterudder.com"
		ctx2, buf2 := setupTestLogger(withTestAuthUser(reqCrossSite.Context(), "user-1"))
		reqCrossSite = reqCrossSite.WithContext(ctx2)
		w2 := httptest.NewRecorder()
		(&Server{}).handleReportBrowser(w2, reqCrossSite)
		assert.Equal(t, http.StatusNoContent, w2.Code)
		assert.Empty(t, buf2.String())
	})

	t.Run("Session-Tiered Severity For Synthetic Reports Through AuthMiddleware", func(t *testing.T) {
		mockS := &mockStorage{}
		mockS.On("GetFeatureConfig", mock.Anything, mock.Anything).Return(feats.Config{}, time.Time{}, nil).Maybe()
		mockS.On("GetUser", mock.Anything, "user-1").Return(types.User{
			ID:            "user-1",
			Email:         "user1@example.com",
			SessionSecret: "mock-session-secret",
		}, nil).Once()
		mockS.On("GetUser", mock.Anything, "pending-user").Return(types.User{}, storage.ErrUserNotFound).Once()

		srv := &Server{
			storage:              mockS,
			bypassAuth:           false,
			sessionEncryptionKey: "mock-session-key-32-bytes-long!!",
			generalRateLimit:     rate.Every(time.Minute / 30),
			generalBurst:         30,
			sensitiveRateLimit:   rate.Every(time.Minute / 5),
			sensitiveBurst:       5,
		}
		handler := srv.setupHandler()

		payload := `[{"age": 0, "body": {"message": "Dashboard crash", "name": "TypeError", "source": "react-error-boundary"}, "type": "x-js-error", "url": "https://raterudder.com/dashboard", "user_agent": "Mozilla/5.0"}]`

		// 1. Unauthenticated caller -> WARN (zero ERROR logs)
		reqUnauth := httptest.NewRequest(http.MethodPost, "https://raterudder.com/api/report/browser", bytes.NewBufferString(payload))
		reqUnauth.Header.Set("Content-Type", "application/json")
		reqUnauth.Header.Set("Sec-Fetch-Site", "same-origin")
		reqUnauth.RemoteAddr = "198.51.100.10:12345"
		ctxUnauth, bufUnauth := setupTestLogger(reqUnauth.Context())
		reqUnauth = reqUnauth.WithContext(ctxUnauth)
		wUnauth := httptest.NewRecorder()
		handler.ServeHTTP(wUnauth, reqUnauth)
		assert.Equal(t, http.StatusNoContent, wUnauth.Code)
		assert.Contains(t, bufUnauth.String(), `"level":"WARN"`)
		assert.NotContains(t, bufUnauth.String(), `"level":"ERROR"`)
		assert.Contains(t, bufUnauth.String(), "Browser JavaScript Error")

		// 2. Authenticated existing user -> ERROR
		sessionToken, err := srv.createSessionToken("user-1", "user1@example.com", "mock-session-secret", time.Hour)
		require.NoError(t, err)
		reqAuth := httptest.NewRequest(http.MethodPost, "https://raterudder.com/api/report/browser", bytes.NewBufferString(payload))
		reqAuth.Header.Set("Content-Type", "application/json")
		reqAuth.Header.Set("Sec-Fetch-Site", "same-origin")
		reqAuth.RemoteAddr = "198.51.100.11:12345"
		reqAuth.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})
		ctxAuth, bufAuth := setupTestLogger(reqAuth.Context())
		reqAuth = reqAuth.WithContext(ctxAuth)
		wAuth := httptest.NewRecorder()
		handler.ServeHTTP(wAuth, reqAuth)
		assert.Equal(t, http.StatusNoContent, wAuth.Code)
		assert.Contains(t, bufAuth.String(), `"level":"ERROR"`)
		assert.Contains(t, bufAuth.String(), "Browser JavaScript Error")

		// 3. Authenticated pending-registration user (userToRegisterContextKey) -> ERROR
		pendingToken, err := srv.createSessionToken("pending-user", "pending@example.com", "mock-pending-secret", time.Hour)
		require.NoError(t, err)
		reqPending := httptest.NewRequest(http.MethodPost, "https://raterudder.com/api/report/browser", bytes.NewBufferString(payload))
		reqPending.Header.Set("Content-Type", "application/json")
		reqPending.Header.Set("Sec-Fetch-Site", "same-origin")
		reqPending.RemoteAddr = "198.51.100.12:12345"
		reqPending.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: pendingToken})
		ctxPending, bufPending := setupTestLogger(reqPending.Context())
		reqPending = reqPending.WithContext(ctxPending)
		wPending := httptest.NewRecorder()
		handler.ServeHTTP(wPending, reqPending)
		assert.Equal(t, http.StatusNoContent, wPending.Code)
		assert.Contains(t, bufPending.String(), `"level":"ERROR"`)
		assert.Contains(t, bufPending.String(), "Browser JavaScript Error")

		mockS.AssertExpectations(t)
	})

	t.Run("Bound Escaped And Control Character Log Entries Under 16KB Through AuthMiddleware", func(t *testing.T) {
		mockS := &mockStorage{}
		mockS.On("GetFeatureConfig", mock.Anything, mock.Anything).Return(feats.Config{}, time.Time{}, nil).Maybe()
		mockS.On("GetUser", mock.Anything, "user-1").Return(types.User{
			ID:            "user-1",
			Email:         "user1@example.com",
			SessionSecret: "mock-session-secret",
		}, nil).Times(2)

		srv := &Server{
			storage:                mockS,
			bypassAuth:             false,
			sessionEncryptionKey:   "mock-session-key-32-bytes-long!!",
			generalRateLimit:       rate.Every(time.Minute / 30),
			generalBurst:           30,
			sensitiveRateLimit:     rate.Every(time.Minute / 5),
			sensitiveBurst:         5,
			browserReportRateLimit: rate.Every(time.Minute / 5),
			browserReportBurst:     5,
		}
		handler := srv.setupHandler()
		sessionToken, err := srv.createSessionToken("user-1", "user1@example.com", "mock-session-secret", time.Hour)
		require.NoError(t, err)

		// Worst-case strings full of backslashes, quotes, newlines, and \x00-\x1f control characters,
		// sized so the request body fits under maxBrowserReportBodyBytes (64 KiB) while every field
		// exceeds its individual cap and would blow past 16 KB if truncated only by raw byte length.
		escapable := `\"` + "\n\r\t\x00\x01\x02\x07\x08\x0b\x0c\x1b\x1f<>&"
		worstField := strings.Repeat(escapable, 40)
		worstMsg := strings.Repeat(escapable, 70)
		worstStack := strings.Repeat(`\"`+"\n\x00\x1f", 900)

		jsPayload, err := json.Marshal([]map[string]any{
			{
				"age":        0,
				"type":       "x-js-error",
				"url":        "https://raterudder.com/dashboard?q=" + strings.Repeat("a", maxReportFieldLen+200),
				"user_agent": "Mozilla/5.0 " + worstField,
				"body": map[string]any{
					"message":        worstMsg,
					"name":           worstField,
					"source":         worstField,
					"filename":       "https://raterudder.com/assets/" + strings.Repeat("f", maxReportFieldLen+200),
					"stack":          worstStack,
					"componentStack": worstStack,
				},
			},
		})
		require.NoError(t, err)
		require.Less(t, len(jsPayload), maxBrowserReportBodyBytes)

		notifPayload, err := json.Marshal([]map[string]any{
			{
				"age":        0,
				"type":       "x-notification-error",
				"url":        "https://raterudder.com/sw.js",
				"user_agent": "Mozilla/5.0 " + worstField,
				"body": map[string]any{
					"message": worstMsg,
					"name":    worstField,
					"phase":   worstField,
					"title":   worstField,
					"tag":     worstField,
					"stack":   worstStack,
					"data": map[string]any{
						"blob": worstMsg,
					},
				},
			},
		})
		require.NoError(t, err)
		require.Less(t, len(notifPayload), maxBrowserReportBodyBytes)

		for _, tc := range []struct {
			name    string
			payload []byte
			wantMsg string
		}{
			{name: "x-js-error", payload: jsPayload, wantMsg: "Browser JavaScript Error"},
			{name: "x-notification-error", payload: notifPayload, wantMsg: "Service Worker Notification Error"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, "https://raterudder.com/api/report/browser", bytes.NewReader(tc.payload))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Sec-Fetch-Site", "same-origin")
				req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36")
				req.RemoteAddr = "198.51.100.80:12345"
				req.AddCookie(&http.Cookie{Name: sessionTokenCookie, Value: sessionToken})

				buf := &bytes.Buffer{}
				logger := slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{
					AddSource: true,
					Level:     slog.LevelDebug,
					ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
						if len(groups) > 0 {
							return a
						}
						switch a.Key {
						case slog.SourceKey:
							a.Key = "logging.googleapis.com/sourceLocation"
						case slog.MessageKey:
							a.Key = "message"
						}
						return a
					},
				}))
				req = req.WithContext(log.With(req.Context(), logger))
				w := httptest.NewRecorder()

				handler.ServeHTTP(w, req)
				assert.Equal(t, http.StatusNoContent, w.Code)

				rawLine := strings.TrimSpace(buf.String())
				require.NotEmpty(t, rawLine)
				assert.Less(t, len(rawLine), 16*1024, "encoded JSON log entry with auth/http/sourceLocation metadata must be strictly under 16 KB")
				assert.Equal(t, 1, strings.Count(rawLine, `"message":`), "must have exactly one top-level message key")

				var entry map[string]any
				require.NoError(t, json.Unmarshal([]byte(rawLine), &entry))
				assert.Equal(t, tc.wantMsg, entry["message"])
				assert.Contains(t, entry, "http")
				assert.Contains(t, entry, "auth")
				assert.Contains(t, entry, "logging.googleapis.com/sourceLocation")
				// Non-whitespace control characters must have been stripped.
				assert.NotContains(t, entry["reportMessage"].(string), "\x00")
				assert.NotContains(t, entry["stack"].(string), "\x1f")
			})
		}

		mockS.AssertExpectations(t)
	})

	t.Run("HasBrowserExtensionInStack Preserves Literal Extension Text And Drops Extension URLs", func(t *testing.T) {
		// Legitimate first-party error whose message/stack contains "extension:" must NOT be dropped.
		legitPayload := `[{"age": 0, "body": {"message": "Unsupported file extension: .csv", "name": "Error", "source": "onerror", "stack": "Error: Unsupported file extension: .csv\n    at parseUpload (https://raterudder.com/assets/index.js:42:10)"}, "type": "x-js-error", "url": "https://raterudder.com/settings", "user_agent": "Mozilla/5.0"}]`
		reqLegit := httptest.NewRequest(http.MethodPost, "/api/report/browser", bytes.NewBufferString(legitPayload))
		reqLegit.Header.Set("Content-Type", "application/json")
		reqLegit.Host = "raterudder.com"
		ctxLegit, bufLegit := setupTestLogger(withTestAuthUser(reqLegit.Context(), "user-1"))
		reqLegit = reqLegit.WithContext(ctxLegit)
		wLegit := httptest.NewRecorder()
		(&Server{}).handleReportBrowser(wLegit, reqLegit)
		assert.Equal(t, http.StatusNoContent, wLegit.Code)
		assert.Contains(t, bufLegit.String(), `"level":"ERROR"`)
		assert.Contains(t, bufLegit.String(), "Unsupported file extension: .csv")

		// Extension URLs with :// must still be dropped.
		extStacks := []string{
			"Error: boom\n    at fn (chrome-extension://abcdef/content.js:1:1)",
			"Error: boom\n    at fn (moz-extension://1234-5678/inject.js:1:1)",
			"Error: boom\n    at fn (safari-web-extension://ABCD/script.js:1:1)",
			"Error: boom\n    at fn (extension://some-id/app.js:1:1)",
			"Error: boom\n    at fn (webkit-masked-url://hidden/:1:1)",
		}
		for _, stack := range extStacks {
			assert.True(t, hasBrowserExtensionInStack(stack), "expected extension stack to be detected: %s", stack)
		}
		assert.False(t, hasBrowserExtensionInStack("Error: Unsupported file extension: .csv\n    at parseUpload (https://raterudder.com/assets/index.js:42:10)"))
	})
}
