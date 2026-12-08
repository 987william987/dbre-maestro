package middleware

import (
	"encoding/json"
	"log/slog"
	"net/http"
)

// InteractiveSessionRequiredCode marks a request refused because it did not come from a signed-in session.
const InteractiveSessionRequiredCode = "interactive_session_required"

// RequireInteractiveSession refuses callers that authenticated with an identity-provider token instead of
// signing in to the platform (scripts and AI skills; they carry no session, so CtxSessionID is 0).
//
// It guards the actions that start running a ticket on a database. Those are meant to be decided by a
// person looking at the ticket page or the Lark card, where the pre-flight check (locks held on the table,
// long transactions) is shown and has to be acknowledged; a direct API call would skip all of that.
// Filing, reading, withdrawing and stopping tickets stay available to such callers.
func RequireInteractiveSession(action string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if SessionIDFromCtx(r.Context()) != 0 {
				next.ServeHTTP(w, r)
				return
			}
			slog.Info("non-interactive caller refused", "action", action, "user_id", UserIDFromCtx(r.Context()), "path", r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"code": InteractiveSessionRequiredCode,
				"error": "This action (" + action + ") cannot be called with an API token. Executing a ticket has to be done by a person: " +
					"open the ticket page, or use the Execute button on its Lark card, where the pre-flight check is shown. " +
					"With an API token you can still file, read, withdraw and stop tickets.",
			})
		})
	}
}
