package middleware

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/dbre-maestro/maestro/internal/auth"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/oidcbearer"
	"github.com/dbre-maestro/maestro/internal/repository"
)

type contextKey string

const (
	CtxUserID      contextKey = "user_id"
	CtxUsername    contextKey = "username"
	CtxSessionID   contextKey = "session_id"
	CtxPermissions contextKey = "permissions"
	// ctxActiveUser is the user row RequireActiveUser read, so InjectPermissions does not read it again.
	ctxActiveUser contextKey = "active_user"
	// ctxAllPermissions is what InjectPermissions found out about the requesting user on the way to the
	// permission list.
	ctxAllPermissions contextKey = "all_permissions"
)

func RequireAuth(secret []byte, bearer BearerAuthenticator) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token := extractBearer(r)
			if token == "" || len(token) > oidcbearer.MaxTokenBytes {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}

			if claims, err := auth.ParseAccessToken(token, secret); err == nil {
				ctx := context.WithValue(r.Context(), CtxUserID, claims.UserID)
				ctx = context.WithValue(ctx, CtxUsername, claims.Username)
				ctx = context.WithValue(ctx, CtxSessionID, claims.SessionID)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			// Not a session token: an IdP-issued token, when that path is enabled.
			// No session row exists for it, so CtxSessionID stays 0.
			if bearer != nil {
				user, err := bearer.Authenticate(r.Context(), token)
				if err == nil && user != nil {
					ctx := context.WithValue(r.Context(), CtxUserID, user.ID)
					ctx = context.WithValue(ctx, CtxUsername, user.Username)
					ctx = context.WithValue(ctx, CtxSessionID, uint64(0))
					next.ServeHTTP(w, r.WithContext(ctx))
					return
				}
				switch {
				case err == nil, errors.Is(err, oidcbearer.ErrForeignIssuer):
					// expired session tokens land here too; nothing to log
				case errors.Is(err, oidcbearer.ErrDiscovery), errors.Is(err, ErrBearerBackend):
					slog.Warn("oidc bearer unavailable", "err", err)
				default:
					slog.Debug("oidc bearer token rejected", "err", err)
				}
			}
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
		})
	}
}

func RequireActiveUser(users *repository.UserRepo) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			userID := UserIDFromCtx(r.Context())
			if userID == 0 {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}

			user, err := users.GetByID(r.Context(), userID)
			if err != nil {
				http.Error(w, `{"error":"internal error"}`, http.StatusInternalServerError)
				return
			}
			if user == nil {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
			if !user.IsActive {
				http.Error(w, `{"error":"user is disabled"}`, http.StatusForbidden)
				return
			}

			// An agent account acts for other people, so it gets a short, explicit list of things it may do.
			// Everything else is refused here, on every authenticated route, including ones added later.
			ctx := context.WithValue(r.Context(), ctxActiveUser, user)
			if user.IsAgent() {
				if allowed, reason := AgentRouteAllowed(r.Method, r.URL.Path); !allowed {
					writeAgentRefusal(w, "agent_not_allowed", reason)
					return
				}
				// Who is it acting for? On the routes done in the asker's name, the rest of the request is
				// handled as the asker: their permissions are checked and what is created is theirs.
				call, err := ResolveAgentCall(r, users, user)
				if err != nil {
					http.Error(w, `{"error":"could not identify who the agent is acting for; try again shortly"}`, http.StatusInternalServerError)
					return
				}
				ctx = context.WithValue(ctx, ctxAgentCall, call)
				var reason string
				if ctx, reason = actAsRequester(ctx, call, r.URL.Path); reason != "" {
					writeAgentRefusal(w, "agent_requester_required", reason)
					return
				}
			}

			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func RequirePermission(permissionKeys ...string) func(http.Handler) http.Handler {
	allowed := make(map[string]bool, len(permissionKeys))
	for _, key := range permissionKeys {
		allowed[key] = true
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for _, key := range PermissionsFromCtx(r.Context()) {
				if allowed[key] {
					next.ServeHTTP(w, r)
					return
				}
			}
			http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
		})
	}
}

func UserIDFromCtx(ctx context.Context) uint64 {
	v, _ := ctx.Value(CtxUserID).(uint64)
	return v
}

func UsernameFromCtx(ctx context.Context) string {
	v, _ := ctx.Value(CtxUsername).(string)
	return v
}

func SessionIDFromCtx(ctx context.Context) uint64 {
	v, _ := ctx.Value(CtxSessionID).(uint64)
	return v
}

// ActiveUserFromCtx returns the account RequireActiveUser loaded for this request, or nil when the request
// did not pass through it.
func ActiveUserFromCtx(ctx context.Context) *model.User {
	user, _ := ctx.Value(ctxActiveUser).(*model.User)
	return user
}

// WithActiveUser returns a context that carries user the way RequireActiveUser does. For tests of handlers that
// read the account of the request.
func WithActiveUser(ctx context.Context, user *model.User) context.Context {
	return context.WithValue(ctx, ctxActiveUser, user)
}

type allPermissionsAnswer struct {
	userID uint64
	value  bool
}

// KnownHasAllPermissions reports whether the request middleware already determined that userID has all
// permissions. ok is false for any other user and for requests that did not pass InjectPermissions after
// RequireActiveUser; callers then ask the database. The answer was read while handling this request, so it
// is as fresh as a new read would be; checks that guard a change still read the database themselves.
func KnownHasAllPermissions(ctx context.Context, userID uint64) (value, ok bool) {
	answer, found := ctx.Value(ctxAllPermissions).(allPermissionsAnswer)
	if !found || userID == 0 || answer.userID != userID {
		return false, false
	}
	return answer.value, true
}

func PermissionsFromCtx(ctx context.Context) []string {
	v, _ := ctx.Value(CtxPermissions).([]string)
	return v
}

func HasPermission(ctx context.Context, permissionKeys ...string) bool {
	allowed := make(map[string]bool, len(permissionKeys))
	for _, key := range permissionKeys {
		allowed[key] = true
	}
	for _, key := range PermissionsFromCtx(ctx) {
		if allowed[key] {
			return true
		}
	}
	return false
}

func extractBearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if after, ok := strings.CutPrefix(h, "Bearer "); ok {
		return after
	}
	return ""
}
