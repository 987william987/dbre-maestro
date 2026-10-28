package dataarchive

import (
	"crypto/rand"
	"encoding/base64"
	"sync"
	"time"
)

// PreviewTTL is how long a preview token can be used to create or change a task.
// The token is single-use and bound to the actor and the request fingerprint, so
// a longer lifetime only gives the user time to read the dry-run statements.
const PreviewTTL = 10 * time.Minute

const maxPreviewTokens = 1000

const (
	PreviewExpired  = "preview_expired"
	PreviewReplayed = "preview_replayed"
	PreviewMismatch = "preview_mismatch"
)

type previewEntry struct {
	actorID     uint64
	fingerprint string
	expiresAt   time.Time
	used        bool
}

// PreviewTokenStore issues and consumes one-time preview tokens in memory.
// Tokens do not survive a restart; the user simply previews again.
type PreviewTokenStore struct {
	mu      sync.Mutex
	entries map[string]previewEntry
	now     func() time.Time
}

func NewPreviewTokenStore() *PreviewTokenStore {
	return &PreviewTokenStore{entries: map[string]previewEntry{}, now: time.Now}
}

func (s *PreviewTokenStore) Issue(actorID uint64, fingerprint string) (string, time.Time, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	s.mu.Lock()
	defer s.mu.Unlock()
	expires := s.now().Add(PreviewTTL)
	s.prune()
	if len(s.entries) >= maxPreviewTokens {
		oldest := ""
		for key, entry := range s.entries {
			if oldest == "" || entry.expiresAt.Before(s.entries[oldest].expiresAt) {
				oldest = key
			}
		}
		delete(s.entries, oldest)
	}
	s.entries[token] = previewEntry{actorID: actorID, fingerprint: fingerprint, expiresAt: expires}
	return token, expires, nil
}

// Consume marks the token used before checking ownership and fingerprint, so a
// token presented with the wrong request cannot be retried with the right one.
func (s *PreviewTokenStore) Consume(token string, actorID uint64, fingerprint string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune()
	entry, ok := s.entries[token]
	if !ok {
		return &ValidationError{Code: PreviewExpired, Message: "preview token is missing or expired"}
	}
	if entry.used {
		return &ValidationError{Code: PreviewReplayed, Message: "preview token was already used"}
	}
	entry.used = true
	s.entries[token] = entry
	if entry.actorID != actorID {
		return &ValidationError{Code: PreviewReplayed, Message: "preview token belongs to another user"}
	}
	if entry.fingerprint != fingerprint {
		return &ValidationError{Code: PreviewMismatch, Message: "request or table schema changed since preview"}
	}
	return nil
}

func (s *PreviewTokenStore) prune() {
	now := s.now()
	for key, entry := range s.entries {
		if !now.Before(entry.expiresAt) {
			delete(s.entries, key)
		}
	}
}
