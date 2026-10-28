package dataarchive

import (
	"errors"
	"testing"
	"time"
)

func previewCode(err error) string {
	var vErr *ValidationError
	if errors.As(err, &vErr) {
		return vErr.Code
	}
	return ""
}

// A token proves the user saw this exact preview (condition, targets, schema);
// it must only work once, for that user, for that request, within its lifetime.
func TestPreviewTokenStore(t *testing.T) {
	now := time.Date(2026, 10, 21, 8, 0, 0, 0, time.UTC)
	store := NewPreviewTokenStore()
	store.now = func() time.Time { return now }

	token, expires, err := store.Issue(7, "fp-a")
	if err != nil || !expires.Equal(now.Add(10*time.Minute)) {
		t.Fatalf("issue: expires=%v err=%v", expires, err)
	}
	if err := store.Consume(token, 7, "fp-a"); err != nil {
		t.Fatalf("first consume: %v", err)
	}
	if code := previewCode(store.Consume(token, 7, "fp-a")); code != PreviewReplayed {
		t.Fatalf("second consume code=%q, want replayed", code)
	}

	other, _, _ := store.Issue(7, "fp-a")
	if code := previewCode(store.Consume(other, 8, "fp-a")); code != PreviewReplayed {
		t.Fatalf("other actor code=%q, want replayed", code)
	}
	// A failed attempt still burns the token.
	if code := previewCode(store.Consume(other, 7, "fp-a")); code != PreviewReplayed {
		t.Fatalf("retry after wrong actor code=%q, want replayed", code)
	}

	changed, _, _ := store.Issue(7, "fp-a")
	if code := previewCode(store.Consume(changed, 7, "fp-b")); code != PreviewMismatch {
		t.Fatalf("changed request code=%q, want mismatch", code)
	}

	late, _, _ := store.Issue(7, "fp-a")
	now = now.Add(10 * time.Minute)
	if code := previewCode(store.Consume(late, 7, "fp-a")); code != PreviewExpired {
		t.Fatalf("expired code=%q, want expired", code)
	}
	if code := previewCode(store.Consume("forged", 7, "fp-a")); code != PreviewExpired {
		t.Fatalf("unknown token code=%q, want expired", code)
	}
}
