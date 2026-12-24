package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/go-chi/chi/v5"
)

func TestRequireTicketsWorkspaceReadAllowsTicketsRead(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tickets", nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.CtxPermissions, []string{"tickets.read"}))

	called := false
	handler := requireTicketsWorkspaceRead(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))
	handler.ServeHTTP(rec, req)

	if !called {
		t.Fatal("handler should be called for tickets.read")
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
}

func TestRequireTicketsWorkspaceReadRejectsTicketsApply(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tickets", nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.CtxPermissions, []string{"tickets.apply"}))

	handler := requireTicketsWorkspaceRead(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusForbidden)
	}
}

func TestRequireTicketsWorkspaceReadRejectsUnrelatedPermission(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tickets", nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.CtxPermissions, []string{"masking_rules.read"}))

	handler := requireTicketsWorkspaceRead(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusForbidden)
	}
}

func TestRedactedRequestURIRedactsExportDownloadToken(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/exports/download/0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef?foo=bar", nil)

	got := redactedRequestURI(req)
	if got != "/api/exports/download/[redacted]?foo=bar" {
		t.Fatalf("redactedRequestURI() = %q", got)
	}
	if strings.Contains(got, "0123456789abcdef") {
		t.Fatalf("redacted URI leaked token: %q", got)
	}
}

func TestRequestPageRouteAcceptsBoundedPathOnly(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/tickets", nil)
	req.Header.Set("X-Maestro-Page-Route", "/tickets/TK-20261012-ABCDEF")
	if got := requestPageRoute(req); got != "/tickets/TK-20261012-ABCDEF" {
		t.Fatalf("requestPageRoute() = %q", got)
	}
	for _, invalid := range []string{"tickets", "/tickets\nforged", "/" + strings.Repeat("a", 256)} {
		req.Header.Set("X-Maestro-Page-Route", invalid)
		if got := requestPageRoute(req); got != "" {
			t.Fatalf("requestPageRoute(%q) = %q, want empty", invalid, got)
		}
	}
}

func TestRequestPageViewAcceptsOpaqueBoundedIDOnly(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/tickets", nil)
	req.Header.Set("X-Maestro-Page-View", "550e8400-e29b-41d4-a716-446655440000")
	if got := requestPageView(req); got != "550e8400-e29b-41d4-a716-446655440000" {
		t.Fatalf("requestPageView() = %q", got)
	}
	req.Header.Set("X-Maestro-Page-View", "bad/value")
	if got := requestPageView(req); got != "" {
		t.Fatalf("requestPageView() = %q, want empty", got)
	}
}

func TestIsLongRunningRequestMatchesExecutionRoutes(t *testing.T) {
	for _, req := range []*http.Request{
		httptest.NewRequest(http.MethodPost, "/api/query", nil),
		httptest.NewRequest(http.MethodPost, "/api/query/", nil),
		httptest.NewRequest(http.MethodPost, "/api/query/admin/execute", nil),
		httptest.NewRequest(http.MethodPost, "/api/query/admin/activate", nil),
		httptest.NewRequest(http.MethodPost, "/api/tickets/42/execute", nil),
		httptest.NewRequest(http.MethodPost, "/api/tickets/TK-20260729-123456000-ABCDEF/execute", nil),
		httptest.NewRequest(http.MethodPost, "/api/tickets/42/executions/7/execute", nil),
		httptest.NewRequest(http.MethodPost, "/api/tickets/TK-20260729-123456000-ABCDEF/executions/7/execute", nil),
	} {
		if !isLongRunningRequest(req) {
			t.Fatalf("isLongRunningRequest(%s %s) = false, want true", req.Method, req.URL.Path)
		}
	}

	for _, req := range []*http.Request{
		httptest.NewRequest(http.MethodGet, "/api/query", nil),
		httptest.NewRequest(http.MethodPost, "/api/query/saved-queries", nil),
		httptest.NewRequest(http.MethodGet, "/api/query/admin/execute", nil),
		httptest.NewRequest(http.MethodPost, "/api/query-access", nil),
		httptest.NewRequest(http.MethodPost, "/api/tickets/42/stop", nil),
		httptest.NewRequest(http.MethodGet, "/api/tickets/42/execute", nil),
		httptest.NewRequest(http.MethodPost, "/api/tickets/42/executions/execute", nil),
	} {
		if isLongRunningRequest(req) {
			t.Fatalf("isLongRunningRequest(%s %s) = true, want false", req.Method, req.URL.Path)
		}
	}
}

func TestRegisterStaticFilesServesAsset(t *testing.T) {
	staticDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(staticDir, "assets"), 0o755); err != nil {
		t.Fatalf("mkdir assets: %v", err)
	}
	if err := os.WriteFile(filepath.Join(staticDir, "index.html"), []byte("index"), 0o644); err != nil {
		t.Fatalf("write index: %v", err)
	}
	if err := os.WriteFile(filepath.Join(staticDir, "assets", "app.js"), []byte("console.log('ok')"), 0o644); err != nil {
		t.Fatalf("write asset: %v", err)
	}

	r := chi.NewRouter()
	registerStaticFiles(r, staticDir)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/assets/app.js", nil)
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Body.String(); got != "console.log('ok')" {
		t.Fatalf("body = %q, want asset body", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("Cache-Control = %q, want immutable asset cache", got)
	}
}

func TestRegisterStaticFilesFallsBackToIndexForSPARoutes(t *testing.T) {
	staticDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(staticDir, "index.html"), []byte("index"), 0o644); err != nil {
		t.Fatalf("write index: %v", err)
	}

	r := chi.NewRouter()
	registerStaticFiles(r, staticDir)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tickets/TK-20260622-ABC123", nil)
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Body.String(); got != "index" {
		t.Fatalf("body = %q, want index fallback", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control = %q, want no-cache for SPA fallback", got)
	}
}

func TestRegisterStaticFilesServesRootIndexWithNoCache(t *testing.T) {
	staticDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(staticDir, "index.html"), []byte("index"), 0o644); err != nil {
		t.Fatalf("write index: %v", err)
	}

	r := chi.NewRouter()
	registerStaticFiles(r, staticDir)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control = %q, want no-cache for index", got)
	}
}

func TestRegisterStaticFilesDoesNotFallbackForMissingAssets(t *testing.T) {
	staticDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(staticDir, "assets"), 0o755); err != nil {
		t.Fatalf("mkdir assets: %v", err)
	}
	if err := os.WriteFile(filepath.Join(staticDir, "index.html"), []byte("index"), 0o644); err != nil {
		t.Fatalf("write index: %v", err)
	}

	r := chi.NewRouter()
	registerStaticFiles(r, staticDir)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/assets/missing.js", nil)
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
	if got := rec.Body.String(); got == "index" {
		t.Fatal("missing asset should not receive SPA fallback")
	}
}

func TestRegisterStaticFilesDoesNotFallbackForAPIRoutes(t *testing.T) {
	staticDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(staticDir, "index.html"), []byte("index"), 0o644); err != nil {
		t.Fatalf("write index: %v", err)
	}

	r := chi.NewRouter()
	registerStaticFiles(r, staticDir)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/not-exist", nil)
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
	if got := rec.Body.String(); got == "index" {
		t.Fatal("api route should not receive SPA fallback")
	}
}

// The routes that start running a ticket on a database must refuse API-token callers (scripts, AI skills):
// executing is a person's decision made on the ticket page or the Lark card, where the pre-flight check is
// shown. The router is assembled inside main(), so this reads the source: a route that loses the guard, or
// a new execution route added without it, fails here.
func TestExecutionRoutesRequireAnInteractiveSession(t *testing.T) {
	source, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	guarded := 0
	for _, line := range strings.Split(string(source), "\n") {
		startsExecution := strings.Contains(line, "ticketH.Execute)") || strings.Contains(line, "ticketH.ExecuteStatement)") ||
			strings.Contains(line, "ticketH.RetryStatementLockWait)") || strings.Contains(line, "ticketH.RetryStatement)") ||
			// Resuming a paused gh-ost / pt-osc continues copying and cuts over; tuning changes how it runs.
			strings.Contains(line, "ticketH.ResumeOnlineDDL)") || strings.Contains(line, "ticketH.TuneOnlineDDL)")
		if !startsExecution {
			continue
		}
		if !strings.Contains(line, "middleware.RequireInteractiveSession(") {
			t.Errorf("route starts ticket execution without RequireInteractiveSession: %s", strings.TrimSpace(line))
		}
		guarded++
	}
	if guarded != 6 {
		t.Fatalf("found %d execution routes, want 6 (execute, statement execute, lock-wait retry, dry-run retry, tool resume, tool tuning); update this test when adding one", guarded)
	}
}

// A page that refreshes every second cancels the refresh still in flight; the handler's database call fails
// with "operation was canceled" and it answers 502 to a browser that has stopped listening. Production
// logged one of those as a server failure. Only a 5xx on a request the client itself cancelled is rewritten.
func TestLoggedRequestStatusDoesNotCountClientCancelsAsServerErrors(t *testing.T) {
	for _, tc := range []struct {
		status int
		err    error
		want   int
	}{
		{http.StatusBadGateway, context.Canceled, statusClientClosedRequest},
		{http.StatusInternalServerError, context.Canceled, statusClientClosedRequest},
		{http.StatusInternalServerError, nil, http.StatusInternalServerError},
		{http.StatusBadGateway, context.DeadlineExceeded, http.StatusBadGateway},
		{http.StatusOK, context.Canceled, http.StatusOK},
		{http.StatusNotFound, context.Canceled, http.StatusNotFound},
	} {
		if got := loggedRequestStatus(tc.status, tc.err); got != tc.want {
			t.Errorf("loggedRequestStatus(%d, %v) = %d, want %d", tc.status, tc.err, got, tc.want)
		}
	}
}
