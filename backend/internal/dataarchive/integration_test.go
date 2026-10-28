//go:build integration

package dataarchive

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

// Run through `make test-data-archive-integration`: real pt-archiver 3.7.1 in
// the runtime image against two isolated MySQL 8.0 servers.

type itServer struct {
	host string
	db   *sql.DB
	cred Credential
}

func itConnect(t *testing.T, hostEnv string) itServer {
	t.Helper()
	if os.Getenv("DATA_ARCHIVE_INTEGRATION") != "1" {
		t.Skip("run through make test-data-archive-integration")
	}
	host, password := os.Getenv(hostEnv), os.Getenv("DATA_ARCHIVE_IT_PASSWORD")
	db, err := sql.Open("mysql", fmt.Sprintf("root:%s@tcp(%s:3306)/?charset=utf8mb4&parseTime=true&multiStatements=true", password, host))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Ping(); err != nil {
		t.Fatal(err)
	}
	return itServer{host: host, db: db, cred: Credential{Host: host, Port: 3306, User: "root", Password: password}}
}

func itExec(t *testing.T, db *sql.DB, statements ...string) {
	t.Helper()
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

// seed creates <database>.orders with rows 1..n. status = id % 5, and note
// carries multi-byte text so charset handling is exercised end to end.
func seed(t *testing.T, s itServer, database string, n int) {
	t.Helper()
	itExec(t, s.db,
		"DROP DATABASE IF EXISTS "+database, "CREATE DATABASE "+database,
		"CREATE TABLE "+database+".orders (id BIGINT PRIMARY KEY, status INT NOT NULL, created_time BIGINT NOT NULL, note VARCHAR(64) CHARACTER SET utf8mb4 NOT NULL, KEY idx_ct (created_time, status)) ENGINE=InnoDB",
		fmt.Sprintf("SET SESSION cte_max_recursion_depth = %d", n+10),
		fmt.Sprintf("INSERT INTO %s.orders WITH RECURSIVE s(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM s WHERE n<%d) SELECT n, n %% 5, %d - n, CONCAT('訂單🙂', n) FROM s", database, n, n),
	)
	t.Cleanup(func() { _, _ = s.db.Exec("DROP DATABASE IF EXISTS " + database) })
}

type rowsDigest struct {
	count int64
	crc   int64
}

func digest(t *testing.T, db *sql.DB, table, where string) rowsDigest {
	t.Helper()
	var d rowsDigest
	query := fmt.Sprintf("SELECT COUNT(*), COALESCE(SUM(CRC32(CONCAT_WS('|', id, status, created_time, HEX(note)))), 0) FROM %s WHERE %s", table, where)
	if err := db.QueryRow(query).Scan(&d.count, &d.crc); err != nil {
		t.Fatal(err)
	}
	return d
}

type runCapture struct {
	mu       sync.Mutex
	progress int
}

func (c *runCapture) onLine(line string) {
	if _, ok := ParseProgressLine(line); ok {
		c.mu.Lock()
		c.progress++
		c.mu.Unlock()
	}
}

func (c *runCapture) progressCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.progress
}

func startRun(t *testing.T, inv Invocation, source Credential, dest *Credential, capture *runCapture) *Process {
	t.Helper()
	p, err := StartProcess(ProcessRequest{ToolPath: BinaryPath, Invocation: inv, Source: source, Dest: dest, OnLine: capture.onLine})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func waitResult(t *testing.T, p *Process, timeout time.Duration) ProcessResult {
	t.Helper()
	select {
	case <-p.Done():
	case <-time.After(timeout):
		_ = p.Kill()
		t.Fatal("pt-archiver did not finish in time")
	}
	return p.Result()
}

func waitProgress(t *testing.T, capture *runCapture, atLeast int) {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for capture.progressCount() < atLeast && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if capture.progressCount() < atLeast {
		t.Fatalf("saw %d progress lines, want %d", capture.progressCount(), atLeast)
	}
}

const archiveCondition = "`status`=0 AND `created_time`<=10000"

// A purge on a chosen non-unique index must ascend that index (via --columns)
// and delete exactly the matching rows.
func TestDataArchiveIntegrationPurgeWithIndex(t *testing.T) {
	src := itConnect(t, "DATA_ARCHIVE_IT_SOURCE_HOST")
	seed(t, src, "da_purge", 20000)
	before := digest(t, src.db, "da_purge.orders", "NOT ("+archiveCondition+")")
	matching := digest(t, src.db, "da_purge.orders", archiveCondition)

	table, err := InspectTable(context.Background(), src.db, "da_purge", "orders")
	if err != nil {
		t.Fatal(err)
	}
	columns, err := PurgeColumns(table, "idx_ct")
	if err != nil {
		t.Fatal(err)
	}
	inv := Invocation{Mode: ModePurge, Source: Endpoint{Host: src.host, Port: 3306, Database: "da_purge", Table: "orders", Index: "idx_ct"},
		Where: archiveCondition, Columns: columns, Options: Options{Limit: 500, ProgressEvery: 500}}
	statements, err := DryRun(context.Background(), BinaryPath, inv, src.cred, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(statements[0], "FORCE INDEX(`idx_ct`)") {
		t.Fatalf("purge does not ascend idx_ct: %s", statements[0])
	}

	capture := &runCapture{}
	result := waitResult(t, startRun(t, inv, src.cred, nil, capture), 3*time.Minute)
	if outcome := ClassifyExit(result.ExitCode, result.WhyQuit, result.NoRows); outcome.Status != "succeeded" {
		t.Fatalf("outcome=%+v why=%q tail=%s", outcome, result.WhyQuit, result.Tail)
	}
	if result.Statistics.Deleted == nil || int64(*result.Statistics.Deleted) != matching.count || capture.progressCount() < 2 {
		t.Fatalf("deleted=%v want %d progress=%d", result.Statistics.Deleted, matching.count, capture.progressCount())
	}
	if remaining := digest(t, src.db, "da_purge.orders", archiveCondition); remaining.count != 0 {
		t.Fatalf("remaining matching rows=%d", remaining.count)
	}
	if after := digest(t, src.db, "da_purge.orders", "NOT ("+archiveCondition+")"); after != before {
		t.Fatalf("non-matching rows changed: before=%+v after=%+v", before, after)
	}

	// A scheduled rerun with nothing left must succeed with zero rows: pt-archiver
	// then prints neither --statistics nor --why-quit.
	again := waitResult(t, startRun(t, inv, src.cred, nil, &runCapture{}), time.Minute)
	if outcome := ClassifyExit(again.ExitCode, again.WhyQuit, again.NoRows); outcome.Status != "succeeded" || again.Statistics.Deleted == nil || *again.Statistics.Deleted != 0 {
		t.Fatalf("empty rerun outcome=%+v deleted=%v head=%s", outcome, again.Statistics.Deleted, again.Head)
	}
}

// Stop ends the run through the sentinel after the current batch; running the
// task again finishes the job without touching other rows.
func TestDataArchiveIntegrationPurgeStopAndResume(t *testing.T) {
	src := itConnect(t, "DATA_ARCHIVE_IT_SOURCE_HOST")
	seed(t, src, "da_stop", 20000)
	matching := digest(t, src.db, "da_stop.orders", archiveCondition)
	sleep := 1
	inv := Invocation{Mode: ModePurge, Source: Endpoint{Host: src.host, Port: 3306, Database: "da_stop", Table: "orders"},
		Where: archiveCondition, Options: Options{Limit: 100, ProgressEvery: 100, SleepSeconds: &sleep}}
	capture := &runCapture{}
	p := startRun(t, inv, src.cred, nil, capture)
	waitProgress(t, capture, 2)
	if err := p.RequestStop(); err != nil {
		t.Fatal(err)
	}
	result := waitResult(t, p, time.Minute)
	if outcome := ClassifyExit(result.ExitCode, result.WhyQuit, result.NoRows); outcome.Status != "stopped" {
		t.Fatalf("outcome=%+v why=%q", outcome, result.WhyQuit)
	}
	stoppedAt := digest(t, src.db, "da_stop.orders", archiveCondition)
	if stoppedAt.count == 0 || stoppedAt.count == matching.count {
		t.Fatalf("stop did not happen mid-run: remaining=%d of %d", stoppedAt.count, matching.count)
	}

	inv.Options = Options{Limit: 1000, ProgressEvery: 1000}
	result = waitResult(t, startRun(t, inv, src.cred, nil, &runCapture{}), 3*time.Minute)
	if outcome := ClassifyExit(result.ExitCode, result.WhyQuit, result.NoRows); outcome.Status != "succeeded" {
		t.Fatalf("resume outcome=%+v", outcome)
	}
	if remaining := digest(t, src.db, "da_stop.orders", archiveCondition); remaining.count != 0 {
		t.Fatalf("remaining after resume=%d", remaining.count)
	}
	if total := digest(t, src.db, "da_stop.orders", "1=1"); total.count != 20000-matching.count {
		t.Fatalf("total=%d, want %d", total.count, 20000-matching.count)
	}
}

// Moved rows arrive byte-for-byte (including multi-byte text) and leave the source.
func TestDataArchiveIntegrationMoveSameInstance(t *testing.T) {
	src := itConnect(t, "DATA_ARCHIVE_IT_SOURCE_HOST")
	seed(t, src, "da_move", 20000)
	itExec(t, src.db, "DROP DATABASE IF EXISTS da_move_archive", "CREATE DATABASE da_move_archive", "CREATE TABLE da_move_archive.orders LIKE da_move.orders")
	t.Cleanup(func() { _, _ = src.db.Exec("DROP DATABASE IF EXISTS da_move_archive") })
	matching := digest(t, src.db, "da_move.orders", archiveCondition)
	inv := Invocation{Mode: ModeMoveSameInstance, Source: Endpoint{Host: src.host, Port: 3306, Database: "da_move", Table: "orders"},
		Dest: &Endpoint{Host: src.host, Port: 3306, Database: "da_move_archive", Table: "orders"}, Where: archiveCondition, Options: Options{Limit: 1000, ProgressEvery: 1000}}
	result := waitResult(t, startRun(t, inv, src.cred, &src.cred, &runCapture{}), 3*time.Minute)
	if outcome := ClassifyExit(result.ExitCode, result.WhyQuit, result.NoRows); outcome.Status != "succeeded" {
		t.Fatalf("outcome=%+v why=%q tail=%s", outcome, result.WhyQuit, result.Tail)
	}
	if moved := digest(t, src.db, "da_move_archive.orders", "1=1"); moved != matching {
		t.Fatalf("moved=%+v, want %+v", moved, matching)
	}
	if remaining := digest(t, src.db, "da_move.orders", archiveCondition); remaining.count != 0 {
		t.Fatalf("remaining=%d", remaining.count)
	}
}

// A run killed mid-way (crash, forced stop, restart) and run again ends with
// every matching row in the destination exactly once and none in the source:
// LOAD DATA LOCAL skips rows a killed batch already committed to the destination.
func TestDataArchiveIntegrationMoveCrossInstanceKillAndResume(t *testing.T) {
	src := itConnect(t, "DATA_ARCHIVE_IT_SOURCE_HOST")
	dst := itConnect(t, "DATA_ARCHIVE_IT_DEST_HOST")
	seed(t, src, "da_cross", 20000)
	itExec(t, dst.db, "DROP DATABASE IF EXISTS da_cross_archive", "CREATE DATABASE da_cross_archive",
		"CREATE TABLE da_cross_archive.orders (id BIGINT PRIMARY KEY, status INT NOT NULL, created_time BIGINT NOT NULL, note VARCHAR(64) CHARACTER SET utf8mb4 NOT NULL, KEY idx_ct (created_time, status)) ENGINE=InnoDB")
	t.Cleanup(func() { _, _ = dst.db.Exec("DROP DATABASE IF EXISTS da_cross_archive") })
	matching := digest(t, src.db, "da_cross.orders", archiveCondition)
	sleep := 1
	inv := Invocation{Mode: ModeMoveCrossInstance, Source: Endpoint{Host: src.host, Port: 3306, Database: "da_cross", Table: "orders"},
		Dest: &Endpoint{Host: dst.host, Port: 3306, Database: "da_cross_archive", Table: "orders"}, Where: archiveCondition,
		Options: Options{Limit: 100, ProgressEvery: 100, SleepSeconds: &sleep}}
	capture := &runCapture{}
	p := startRun(t, inv, src.cred, &dst.cred, capture)
	waitProgress(t, capture, 3)
	if err := p.Kill(); err != nil {
		t.Fatal(err)
	}
	if outcome := ClassifyExit(waitResult(t, p, time.Minute).ExitCode, "", false); outcome.Status != "failed" {
		t.Fatalf("killed outcome=%+v", outcome)
	}
	partial := digest(t, dst.db, "da_cross_archive.orders", "1=1")
	if partial.count == 0 || partial.count == matching.count {
		t.Fatalf("kill did not happen mid-run: moved=%d of %d", partial.count, matching.count)
	}

	inv.Options = Options{Limit: 1000, ProgressEvery: 1000}
	result := waitResult(t, startRun(t, inv, src.cred, &dst.cred, &runCapture{}), 3*time.Minute)
	if outcome := ClassifyExit(result.ExitCode, result.WhyQuit, result.NoRows); outcome.Status != "succeeded" {
		t.Fatalf("resume outcome=%+v why=%q tail=%s", outcome, result.WhyQuit, result.Tail)
	}
	if moved := digest(t, dst.db, "da_cross_archive.orders", "1=1"); moved != matching {
		t.Fatalf("moved=%+v, want %+v", moved, matching)
	}
	if remaining := digest(t, src.db, "da_cross.orders", archiveCondition); remaining.count != 0 {
		t.Fatalf("remaining=%d", remaining.count)
	}
}
