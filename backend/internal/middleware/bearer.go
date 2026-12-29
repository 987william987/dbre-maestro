package middleware

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/oidcbearer"
	"github.com/dbre-maestro/maestro/internal/repository"
)

// BearerAuthenticator resolves a bearer token that is not a session access
// token (an OIDC token from the IdP) to a local user. nil disables that path.
type BearerAuthenticator interface {
	Authenticate(ctx context.Context, rawToken string) (*model.User, error)
}

// BearerAuthenticators tries each IdP in turn. Only a token of another issuer
// moves on to the next one; any other failure is final.
type BearerAuthenticators []BearerAuthenticator

func (list BearerAuthenticators) Authenticate(ctx context.Context, rawToken string) (*model.User, error) {
	for _, a := range list {
		user, err := a.Authenticate(ctx, rawToken)
		if !errors.Is(err, oidcbearer.ErrForeignIssuer) {
			return user, err
		}
	}
	return nil, oidcbearer.ErrForeignIssuer
}

// OIDCBearerAuth maps a verified IdP token to the user already bound to its
// subject by a browser SSO login. Find-only, by bound identity only: a token
// never creates or binds an account, and email is not consulted (the browser
// flow refuses to auto-bind protected users on email; this path has no
// interactive step to make such a match safe). MatchEmail is the exception for
// an IdP that has no bound subjects.
type OIDCBearerAuth struct {
	Verifier oidcbearer.Verifier
	Users    *repository.UserRepo
	Provider string // external_identity_source written by the SSO login
	// MatchEmail looks the user up by the token's email instead of the subject.
	// Set it only for an IdP whose emails are proven to belong to the person
	// signing in, as Cloudflare Access does with its emailed code.
	MatchEmail bool
	// RequiresMFA and TrustsMFA reproduce the browser SSO rule at request time:
	// a user under the MFA policy passes only while the IdP is trusted for MFA.
	RequiresMFA func(ctx context.Context, user *model.User) (bool, error)
	TrustsMFA   func(ctx context.Context) (bool, error)
}

// ErrBearerBackend marks a repository or Settings failure while resolving a
// valid token: the request is still refused, but the cause is operational.
var ErrBearerBackend = errors.New("oidc bearer: backend lookup failed")

var (
	errBearerNoUser    = errors.New("oidc bearer: no user bound to this subject")
	errBearerUnwired   = errors.New("oidc bearer: MFA policy callbacks not configured")
	errBearerProtected = errors.New("oidc bearer: protected users cannot use bearer tokens")
	errBearerMFA       = errors.New("oidc bearer: user requires MFA and the IdP is not trusted for it")
)

func (a OIDCBearerAuth) Authenticate(ctx context.Context, rawToken string) (*model.User, error) {
	if a.RequiresMFA == nil || a.TrustsMFA == nil {
		return nil, errBearerUnwired
	}
	identity, err := a.Verifier.Verify(ctx, rawToken)
	if err != nil {
		return nil, err
	}
	user, err := a.findUser(ctx, identity)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBearerBackend, err)
	}
	if user == nil {
		slog.Info("oidc bearer: valid token without a bound user", "email_domain", emailDomain(identity.Email))
		return nil, errBearerNoUser
	}
	if user.IsProtected {
		slog.Info("oidc bearer: protected user denied", "user_id", user.ID)
		return nil, errBearerProtected
	}
	required, err := a.RequiresMFA(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBearerBackend, err)
	}
	if required {
		trusted, err := a.TrustsMFA(ctx)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrBearerBackend, err)
		}
		if !trusted {
			slog.Info("oidc bearer: MFA-required user denied, IdP not trusted for MFA", "user_id", user.ID)
			return nil, errBearerMFA
		}
	}
	return user, nil
}

func (a OIDCBearerAuth) findUser(ctx context.Context, identity oidcbearer.Identity) (*model.User, error) {
	if !a.MatchEmail {
		return a.Users.GetByExternalIdentity(ctx, a.Provider, identity.Subject)
	}
	return a.Users.FindByExactEmail(ctx, identity.Email)
}

func emailDomain(email string) string {
	if i := strings.LastIndex(email, "@"); i >= 0 {
		return email[i+1:]
	}
	return ""
}
