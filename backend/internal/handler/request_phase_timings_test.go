package handler

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestRequestPhaseTimingsLogsNamedPhasesAndTotal(t *testing.T) {
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	timings := newRequestPhaseTimings()
	timings.mark("query")
	timings.log("timing test", "success", "result_count", 2)

	logged := output.String()
	for _, expected := range []string{`"msg":"timing test"`, `"query_ms":`, `"outcome":"success"`, `"total_duration_ms":`, `"result_count":2`} {
		if !strings.Contains(logged, expected) {
			t.Fatalf("timing log missing %s: %s", expected, logged)
		}
	}
}
