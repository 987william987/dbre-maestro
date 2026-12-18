package dataarchive

import (
	"context"
	"os"
	"path/filepath"
	"strings"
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

// The Data Archive page, the pre-run check and the runner all ask whether
// pt-archiver is usable. Inside the image that is fixed at build time, so
// asking must not start the tool.
func TestKnownReadinessReportsBundledVersionWithoutStartingTheTool(t *testing.T) {
	readiness := KnownReadiness(" 3.7.1 ")

	got := readiness(context.Background(), "/nonexistent/pt-archiver")
	if !got.Available || got.Version != "3.7.1" {
		t.Fatalf("readiness = %#v; a bundled version must be reported even though the path cannot run", got)
	}
	if unconfigured := readiness(context.Background(), " "); unconfigured.Available {
		t.Fatalf("an unconfigured tool must stay unavailable: %#v", unconfigured)
	}
}

// Outside the image the tool has to be asked, but only once per process.
func TestKnownReadinessProbesOnceOutsideTheImage(t *testing.T) {
	dir := t.TempDir()
	counter := filepath.Join(dir, "calls")
	tool := filepath.Join(dir, "pt-archiver")
	script := "#!/bin/sh\necho x >> " + counter + "\necho 'pt-archiver 3.7.1'\n"
	if err := os.WriteFile(tool, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake tool: %v", err)
	}
	readiness := KnownReadiness("")

	for i := 0; i < 3; i++ {
		if got := readiness(context.Background(), tool); !got.Available || got.Version != "3.7.1" {
			t.Fatalf("readiness = %#v", got)
		}
	}
	calls, err := os.ReadFile(counter)
	if err != nil {
		t.Fatalf("read call counter: %v", err)
	}
	if n := strings.Count(string(calls), "x"); n != 1 {
		t.Fatalf("tool was started %d times, want 1", n)
	}
}
