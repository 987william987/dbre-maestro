package dataarchive

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func writeFakeTool(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pt-archiver")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// Settings and the archive page show whether tasks can run at all; a missing or
// broken binary must read as unavailable instead of failing later at run time.
func TestToolReadiness(t *testing.T) {
	cases := []struct {
		name string
		path string
		want Readiness
	}{
		{name: "pinned version", path: writeFakeTool(t, `echo "pt-archiver 3.7.1"`), want: Readiness{Available: true, Version: "3.7.1"}},
		{name: "missing binary", path: filepath.Join(t.TempDir(), "missing"), want: Readiness{}},
		{name: "empty path", path: "", want: Readiness{}},
		{name: "non-zero exit", path: writeFakeTool(t, `echo "pt-archiver 3.7.1"; exit 1`), want: Readiness{}},
		// Unrecognised output must not be echoed back as a version string.
		{name: "unexpected output", path: writeFakeTool(t, `echo "DBI connect failed: password=hunter2"`), want: Readiness{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ToolReadiness(context.Background(), tc.path); got != tc.want {
				t.Fatalf("ToolReadiness()=%+v, want %+v", got, tc.want)
			}
		})
	}
}
