package dataarchive

import (
	"strings"
	"testing"
)

func purgeInvocation() Invocation {
	return Invocation{
		Mode:   ModePurge,
		Source: Endpoint{Host: "writer.example", Port: 3306, Database: "app", Table: "orders", DefaultsFile: "/w/source.cnf"},
		Where:  "`status`=5",
	}
}

// The argv is the contract with pt-archiver; these flags carry the decisions
// recorded in the spec (no safe-auto-increment, utf8mb4, why-quit for terminal
// status, bulk delete for purge, bulk insert for move).
func TestBuildArgsPurgeDefaults(t *testing.T) {
	args, err := BuildArgs(purgeInvocation())
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(args, " ")
	want := "--source h=writer.example,P=3306,D=app,t=orders,F=/w/source.cnf --where `status`=5 --limit 5000 --commit-each --charset utf8mb4 --statistics --why-quit --progress 10000 --no-version-check --no-safe-auto-increment --no-buffer-stdout --sleep-coef 0.1 --purge --primary-key-only --bulk-delete"
	if got != want {
		t.Fatalf("args=\n%s\nwant\n%s", got, want)
	}
}

func TestBuildArgsMoveAndControls(t *testing.T) {
	inv := purgeInvocation()
	inv.Mode = ModeMoveCrossInstance
	inv.Source.Index = "idx_created_time_account"
	inv.Dest = &Endpoint{Host: "archive.example", Port: 3307, Database: "archive", Table: "orders", DefaultsFile: "/w/dest.cnf"}
	sleep := 2
	inv.Options = Options{Limit: 1000, SleepSeconds: &sleep, RunTimeMinutes: 60}
	inv.SentinelPath, inv.PIDPath, inv.DryRun = "/w/sentinel", "/w/pid", true
	args, err := BuildArgs(inv)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(args, " ")
	for _, want := range []string{
		"--source h=writer.example,P=3306,D=app,t=orders,F=/w/source.cnf,i=idx_created_time_account ",
		"--dest h=archive.example,P=3307,D=archive,t=orders,F=/w/dest.cnf,L=1 --bulk-insert",
		"--limit 1000 ", "--sleep 2 ", "--run-time 60m ", "--sentinel /w/sentinel ", "--pid /w/pid ", "--dry-run",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("args missing %q:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"--purge", "--ignore", "--sleep-coef", "--safe-auto-increment "} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("args must not contain %q:\n%s", unwanted, got)
		}
	}
}

// A database or table name containing "," or "=" could inject DSN parts such
// as a different host or defaults file into pt-archiver's connection string.
func TestBuildArgsRejectsUnsafeInput(t *testing.T) {
	coef, sleep := 0.5, 1
	cases := []struct {
		name   string
		mutate func(*Invocation)
		code   string
	}{
		{"table with comma", func(i *Invocation) { i.Source.Table = "orders,h=evil" }, InvalidIdentifier},
		{"database with equals", func(i *Invocation) { i.Source.Database = "app=x" }, InvalidIdentifier},
		{"index with comma", func(i *Invocation) { i.Source.Index = "a,F=/etc/x" }, InvalidIdentifier},
		{"dest table with space", func(i *Invocation) {
			i.Mode = ModeMoveSameInstance
			i.Dest = &Endpoint{Host: "w", Port: 1, Database: "a", Table: "b c", DefaultsFile: "/f"}
		}, InvalidIdentifier},
		{"unknown mode", func(i *Invocation) { i.Mode = "export_s3" }, InvalidMode},
		{"purge with dest", func(i *Invocation) {
			i.Dest = &Endpoint{Host: "w", Port: 1, Database: "a", Table: "b", DefaultsFile: "/f"}
		}, InvalidMode},
		{"move without dest", func(i *Invocation) { i.Mode = ModeMoveSameInstance }, InvalidMode},
		{"limit too large", func(i *Invocation) { i.Options.Limit = 20001 }, InvalidOption},
		{"both sleeps", func(i *Invocation) { i.Options.SleepCoef, i.Options.SleepSeconds = &coef, &sleep }, InvalidOption},
		{"run time too long", func(i *Invocation) { i.Options.RunTimeMinutes = 1441 }, InvalidOption},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inv := purgeInvocation()
			tc.mutate(&inv)
			if _, err := BuildArgs(inv); previewCode(err) != tc.code {
				t.Fatalf("err=%v, want code %s", err, tc.code)
			}
		})
	}
}

// With a chosen index, purge must select the key and index columns instead of
// --primary-key-only, or pt-archiver silently ascends PRIMARY.
func TestBuildArgsPurgeWithIndex(t *testing.T) {
	inv := purgeInvocation()
	inv.Source.Index = "idx_ct"
	inv.Columns = []string{"id", "created_time", "status"}
	args, err := BuildArgs(inv)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(args, " ")
	if !strings.Contains(got, "--purge --columns id,created_time,status --bulk-delete") || strings.Contains(got, "--primary-key-only") || !strings.Contains(got, ",i=idx_ct") {
		t.Fatalf("args=%s", got)
	}
	inv.Columns = []string{"id", "a,b"}
	if _, err := BuildArgs(inv); previewCode(err) != InvalidIdentifier {
		t.Fatalf("column with comma err=%v", err)
	}
}
