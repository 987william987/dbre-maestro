package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Starting a ticket on a database is a person's decision, made where the pre-flight check is shown. A script
// or AI skill authenticates with an identity-provider token and has no session; it must be refused with the
// reason and what it can do instead, while a signed-in session goes through.
func TestRequireInteractiveSession(t *testing.T) {
	reached := false
	handler := RequireInteractiveSession("execute ticket")(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	}))
	call := func(sessionID uint64) *httptest.ResponseRecorder {
		reached = false
		ctx := context.WithValue(context.Background(), CtxUserID, uint64(7))
		ctx = context.WithValue(ctx, CtxSessionID, sessionID)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/tickets/1/execute", nil).WithContext(ctx))
		return rec
	}

	if rec := call(42); rec.Code != http.StatusOK || !reached {
		t.Fatalf("a signed-in session must go through: status=%d reached=%v", rec.Code, reached)
	}

	rec := call(0)
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body = %s", rec.Body.String())
	}
	if rec.Code != http.StatusForbidden || reached || body["code"] != InteractiveSessionRequiredCode {
		t.Fatalf("an API token must be refused before the handler: status=%d reached=%v body=%v", rec.Code, reached, body)
	}
	for _, want := range []string{"execute ticket", "open the ticket page", "Lark card", "file, read, withdraw and stop"} {
		if !strings.Contains(body["error"], want) {
			t.Errorf("message %q does not contain %q", body["error"], want)
		}
	}
}
