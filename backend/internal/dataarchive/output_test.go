package dataarchive

import (
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
)

// Real pt-archiver 3.7.1 output from a --bulk-insert move (see the spec's D1 test).
const sampleRunOutput = `TIME                ELAPSED   COUNT
2026-10-20T15:03:01       0       0
2026-10-20T15:03:01       0    1000
2026-10-20T15:03:01       0    1001
Started at 2026-10-20T15:03:01, ended at 2026-10-20T15:03:01
Source: A=utf8mb4,D=src,F=/cnf/c.cnf,P=3306,h=ptarch-mysql,t=t
Dest:   A=utf8mb4,D=dst,F=/cnf/c.cnf,L=1,P=3306,h=ptarch-mysql,t=t
SELECT 1001
INSERT 1001
DELETE 1001
Action              Count       Time        Pct
bulk_inserting          3     0.0298      51.01
commit                  8     0.0091      15.63
Exiting because there are no more rows.
`

func TestParseRunOutput(t *testing.T) {
	stats := ParseStatistics(sampleRunOutput)
	if stats.Selected == nil || *stats.Selected != 1001 || *stats.Inserted != 1001 || *stats.Deleted != 1001 {
		t.Fatalf("stats=%+v", stats)
	}
	if why := ParseWhyQuit(sampleRunOutput); why != "Exiting because there are no more rows." {
		t.Fatalf("why=%q", why)
	}
	if rows, ok := ParseProgressLine("2026-10-20T15:03:01       0    1000"); !ok || rows != 1000 {
		t.Fatalf("progress rows=%d ok=%v", rows, ok)
	}
	for _, line := range []string{"TIME                ELAPSED   COUNT", "bulk_inserting          3     0.0298      51.01", "SELECT 1001"} {
		if _, ok := ParseProgressLine(line); ok {
			t.Fatalf("%q parsed as progress", line)
		}
	}
	// Purge runs have no INSERT counter.
	purge := ParseStatistics("SELECT 5\nINSERT 0\nDELETE 5\n")
	if *purge.Deleted != 5 || *purge.Inserted != 0 {
		t.Fatalf("purge stats=%+v", purge)
	}
}

// Every pt-archiver exit is exit code 0 except real errors; reporting
// "retries exceeded" or an unknown reason as success would hide a half-done
// archive behind a green status.
func TestClassifyExit(t *testing.T) {
	cases := []struct {
		exit    int
		whyQuit string
		status  string
		code    string
	}{
		{0, "Exiting because there are no more rows.", model.DataArchiveRunSucceeded, ""},
		{0, "Exiting because time exceeded.", model.DataArchiveRunTimeLimitReached, ""},
		{0, "Exiting because sentinel file /tmp/run/sentinel exists.", model.DataArchiveRunStopped, ""},
		{0, "Exiting because retries exceeded.", model.DataArchiveRunFailed, RunRetriesExceeded},
		{0, "", model.DataArchiveRunFailed, RunUnknownExitReason},
		{0, "Exiting because the moon is full.", model.DataArchiveRunFailed, RunUnknownExitReason},
		{255, "Exiting because there are no more rows.", model.DataArchiveRunFailed, RunToolExitNonzero},
	}
	for _, tc := range cases {
		if got := ClassifyExit(tc.exit, tc.whyQuit); got.Status != tc.status || got.ErrorCode != tc.code {
			t.Fatalf("ClassifyExit(%d, %q)=%+v, want %s %s", tc.exit, tc.whyQuit, got, tc.status, tc.code)
		}
	}
}
