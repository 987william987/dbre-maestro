package secrets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/aws/smithy-go"
)

// DefaultCredentialSecretTTL bounds how long a DB credential read from AWS Secrets Manager is reused.
// Secrets rotate on a schedule; a short cache keeps request latency low while making a rotated
// password take effect within this window without restarting the service.
const DefaultCredentialSecretTTL = time.Minute

var (
	ErrCredentialSecretNotFound     = errors.New("secret not found")
	ErrCredentialSecretAccessDenied = errors.New("access denied to secret; check the service's IAM permissions")
	ErrCredentialSecretInvalid      = errors.New(`secret must be JSON with non-empty "username" and "password"`)
)

// CredentialSecret is the username/password pair stored in a DB credential secret.
type CredentialSecret struct {
	Username string
	Password string
}

type credentialSecretEntry struct {
	secret    CredentialSecret
	expiresAt time.Time
}

// CredentialSecretResolver reads DB credentials from AWS Secrets Manager.
// A reference is a secret name or a full ARN; an ARN is read in its own region, a name in the default region.
type CredentialSecretResolver struct {
	defaultRegion string
	ttl           time.Duration
	newGetter     func(ctx context.Context, region string) (SecretGetter, error)
	now           func() time.Time

	mu      sync.Mutex
	getters map[string]SecretGetter
	cache   map[string]credentialSecretEntry
}

func NewCredentialSecretResolver(defaultRegion string) *CredentialSecretResolver {
	return newCredentialSecretResolver(defaultRegion, DefaultCredentialSecretTTL, func(ctx context.Context, region string) (SecretGetter, error) {
		return NewAWSSecretsManagerGetter(ctx, region)
	})
}

func newCredentialSecretResolver(defaultRegion string, ttl time.Duration, newGetter func(context.Context, string) (SecretGetter, error)) *CredentialSecretResolver {
	return &CredentialSecretResolver{
		defaultRegion: strings.TrimSpace(defaultRegion),
		ttl:           ttl,
		newGetter:     newGetter,
		now:           time.Now,
		getters:       make(map[string]SecretGetter),
		cache:         make(map[string]credentialSecretEntry),
	}
}

// Resolve returns the credential for ref, reusing a cached value until it expires.
func (r *CredentialSecretResolver) Resolve(ctx context.Context, ref string) (CredentialSecret, error) {
	ref = strings.TrimSpace(ref)
	r.mu.Lock()
	entry, ok := r.cache[ref]
	r.mu.Unlock()
	if ok && r.now().Before(entry.expiresAt) {
		return entry.secret, nil
	}
	return r.Fetch(ctx, ref)
}

// Fetch always reads ref from AWS Secrets Manager and refreshes the cache.
func (r *CredentialSecretResolver) Fetch(ctx context.Context, ref string) (CredentialSecret, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return CredentialSecret{}, errors.New("secret name or ARN is required")
	}
	getter, err := r.getter(ctx, regionForSecretRef(ref, r.defaultRegion))
	if err != nil {
		return CredentialSecret{}, err
	}
	value, err := getter.GetSecretValue(ctx, ref)
	if err != nil {
		return CredentialSecret{}, classifySecretError(ref, err)
	}
	secret, err := parseCredentialSecret(value)
	if err != nil {
		return CredentialSecret{}, fmt.Errorf("%s: %w", ref, err)
	}
	r.mu.Lock()
	r.cache[ref] = credentialSecretEntry{secret: secret, expiresAt: r.now().Add(r.ttl)}
	r.mu.Unlock()
	return secret, nil
}

func (r *CredentialSecretResolver) getter(ctx context.Context, region string) (SecretGetter, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if getter, ok := r.getters[region]; ok {
		return getter, nil
	}
	getter, err := r.newGetter(ctx, region)
	if err != nil {
		return nil, fmt.Errorf("create aws secrets manager client: %w", err)
	}
	r.getters[region] = getter
	return getter, nil
}

// regionForSecretRef returns the region in an ARN (arn:<partition>:secretsmanager:<region>:...),
// or defaultRegion for a plain secret name.
func regionForSecretRef(ref, defaultRegion string) string {
	parts := strings.SplitN(ref, ":", 5)
	if len(parts) == 5 && parts[0] == "arn" && parts[2] == "secretsmanager" && parts[3] != "" {
		return parts[3]
	}
	return defaultRegion
}

func parseCredentialSecret(value string) (CredentialSecret, error) {
	var payload struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.Unmarshal([]byte(value), &payload); err != nil {
		return CredentialSecret{}, ErrCredentialSecretInvalid
	}
	if strings.TrimSpace(payload.Username) == "" || payload.Password == "" {
		return CredentialSecret{}, ErrCredentialSecretInvalid
	}
	return CredentialSecret{Username: strings.TrimSpace(payload.Username), Password: payload.Password}, nil
}

func classifySecretError(ref string, err error) error {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.ErrorCode() {
		case "ResourceNotFoundException":
			return fmt.Errorf("%s: %w", ref, ErrCredentialSecretNotFound)
		case "AccessDeniedException":
			return fmt.Errorf("%s: %w", ref, ErrCredentialSecretAccessDenied)
		}
	}
	return fmt.Errorf("read secret %s: %w", ref, err)
}
