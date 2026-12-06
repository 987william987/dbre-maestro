package model

import (
	"encoding/json"
	"testing"
)

// Most plan items have no parameters or dry-run result, so those columns are NULL; failing to read a NULL
// would make the whole plan unreadable.
func TestNullableJSONScanAcceptsNullAndBytes(t *testing.T) {
	var value NullableJSON
	if err := value.Scan(nil); err != nil || value != nil {
		t.Fatalf("scan NULL: value=%q err=%v", value, err)
	}
	if out, err := json.Marshal(struct {
		Parameters NullableJSON `json:"parameters,omitempty"`
	}{value}); err != nil || string(out) != "{}" {
		t.Fatalf("NULL must be omitted from the response, got %s err=%v", out, err)
	}
	if err := value.Scan([]byte(`{"a":1}`)); err != nil || string(value) != `{"a":1}` {
		t.Fatalf("scan bytes: value=%q err=%v", value, err)
	}
	if out, err := json.Marshal(struct {
		Reasons NullableJSON `json:"reasons,omitempty"`
	}{value}); err != nil || string(out) != `{"reasons":{"a":1}}` {
		t.Fatalf("stored JSON must be embedded as JSON, got %s err=%v", out, err)
	}
}
