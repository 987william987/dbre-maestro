package handler

import (
	"context"
	"net/http"

	"github.com/dbre-maestro/maestro/internal/dataarchive"
	"github.com/dbre-maestro/maestro/internal/model"
)

type dataArchiveSettingsReader interface {
	Get(context.Context) (*model.PlatformSettings, error)
}

// DataArchiveHandler serves /api/dba-tools/data-archive.
// See docs/specs/active/20261020-data-archive-spec.md.
type DataArchiveHandler struct {
	settings dataArchiveSettingsReader
	toolPath string
}

func NewDataArchiveHandler(settings dataArchiveSettingsReader, toolPath string) *DataArchiveHandler {
	return &DataArchiveHandler{settings: settings, toolPath: toolPath}
}

// GET /dba-tools/data-archive/readiness
func (h *DataArchiveHandler) Readiness(w http.ResponseWriter, r *http.Request) {
	settings, err := h.settings.Get(r.Context())
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load settings failed")
		return
	}
	jsonOK(w, map[string]any{
		"enabled": settings.DataArchiveEnabled,
		"tool":    dataarchive.ToolReadiness(r.Context(), h.toolPath),
	})
}
