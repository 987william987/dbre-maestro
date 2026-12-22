package middleware

import (
	"context"
	"net/http"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
)

// InjectPermissions loads user's effective permissions from DB and puts them in context.
// Must run after RequireAuth.
func InjectPermissions(userRepo *repository.UserRepo) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			userID := UserIDFromCtx(r.Context())
			if userID == 0 {
				next.ServeHTTP(w, r)
				return
			}

			ctx := r.Context()
			var permissions []string
			var err error
			// RequireActiveUser runs first on every route and has just read this user's row; reuse it.
			// Without it (or for a different user) read everything as before.
			if user, _ := ctx.Value(ctxActiveUser).(*model.User); user != nil && user.ID == userID {
				var hasAll bool
				permissions, hasAll, err = userRepo.GetEffectivePermissionKeysForUser(ctx, user)
				if err == nil {
					ctx = context.WithValue(ctx, ctxAllPermissions, allPermissionsAnswer{userID: userID, value: hasAll})
				}
			} else {
				permissions, err = userRepo.GetEffectivePermissionKeys(ctx, userID)
			}
			if err != nil {
				http.Error(w, `{"error":"internal"}`, http.StatusInternalServerError)
				return
			}
			if permissions == nil {
				permissions = []string{}
			}

			ctx = context.WithValue(ctx, CtxPermissions, permissions)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
