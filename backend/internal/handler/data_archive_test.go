package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
)

type fakeDataArchiveSettings struct {
	settings *model.PlatformSettings
	err      error
}

func (f fakeDataArchiveSettings) Get(context.Context) (*model.PlatformSettings, error) {
	return f.settings, f.err
}

// The archive page uses readiness to decide whether tasks may be created; it must
// reflect the feature flag and report a missing binary as unavailable.
func TestDataArchiveReadinessReflectsFlagAndTool(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		h := NewDataArchiveHandler(fakeDataArchiveSettings{settings: &model.PlatformSettings{DataArchiveEnabled: enabled}}, "")
		rec := httptest.NewRecorder()
		h.Readiness(rec, httptest.NewRequest(http.MethodGet, "/api/dba-tools/data-archive/readiness", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		var body struct {
			Enabled bool `json:"enabled"`
			Tool    struct {
				Available bool `json:"available"`
			} `json:"tool"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body.Enabled != enabled || body.Tool.Available {
			t.Fatalf("enabled=%v want %v, tool available=%v want false", body.Enabled, enabled, body.Tool.Available)
		}
	}
}

func TestDataArchiveReadinessSettingsError(t *testing.T) {
	h := NewDataArchiveHandler(fakeDataArchiveSettings{err: errors.New("db down")}, "")
	rec := httptest.NewRecorder()
	h.Readiness(rec, httptest.NewRequest(http.MethodGet, "/api/dba-tools/data-archive/readiness", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d", rec.Code)
	}
}
