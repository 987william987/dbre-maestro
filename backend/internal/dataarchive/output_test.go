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
		noRows  bool
		status  string
		code    string
	}{
		{0, "Exiting because there are no more rows.", false, model.DataArchiveRunSucceeded, ""},
		{0, "Exiting because time exceeded.", false, model.DataArchiveRunTimeLimitReached, ""},
		{0, "Exiting because sentinel file /tmp/run/sentinel exists.", false, model.DataArchiveRunStopped, ""},
		{0, "Exiting because retries exceeded.", false, model.DataArchiveRunFailed, RunRetriesExceeded},
		{0, "", false, model.DataArchiveRunFailed, RunUnknownExitReason},
		{0, "Exiting because the moon is full.", false, model.DataArchiveRunFailed, RunUnknownExitReason},
		{255, "Exiting because there are no more rows.", false, model.DataArchiveRunFailed, RunToolExitNonzero},
		// A scheduled task often finds nothing left to archive; that is a success.
		{0, "", true, model.DataArchiveRunSucceeded, ""},
		{255, "", true, model.DataArchiveRunFailed, RunToolExitNonzero},
	}
	for _, tc := range cases {
		if got := ClassifyExit(tc.exit, tc.whyQuit, tc.noRows); got.Status != tc.status || got.ErrorCode != tc.code {
			t.Fatalf("ClassifyExit(%d, %q, %v)=%+v, want %s %s", tc.exit, tc.whyQuit, tc.noRows, got, tc.status, tc.code)
		}
	}
}

// pt-archiver 3.7.1 returns early without --statistics or --why-quit when the
// first SELECT matches nothing. Only that exact output may count as "no rows";
// anything else (an error line, a non-zero count) must stay an unknown exit.
func TestIsNoRowsExit(t *testing.T) {
	realNoRows := "TIME                ELAPSED   COUNT\n2026-10-21T08:12:49       0       0\n"
	cases := []struct {
		name   string
		output string
		want   bool
	}{
		{"real empty first select", realNoRows, true},
		{"rows were archived", "TIME                ELAPSED   COUNT\n2026-10-21T08:12:49       0       0\n2026-10-21T08:12:50       1    5000\n", false},
		{"error after progress", realNoRows + "DBD::mysql::st execute failed: Lock wait timeout exceeded\n", false},
		{"header only", "TIME                ELAPSED   COUNT\n", false},
		{"no output", "", false},
	}
	for _, tc := range cases {
		if got := IsNoRowsExit(tc.output); got != tc.want {
			t.Fatalf("%s: IsNoRowsExit=%v, want %v", tc.name, got, tc.want)
		}
	}
}
