package dataarchive

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
)

// Preview shows the statements pt-archiver will run; the passwords must reach
// the tool only through 0600 defaults files that are removed afterwards.
func TestDryRunReturnsStatementsAndKeepsPasswordsOffArgv(t *testing.T) {
	record := filepath.Join(t.TempDir(), "record")
	tool := writeFakeTool(t, `
for arg in "$@"; do echo "$arg"; done > "$FAKE_RECORD"
for arg in "$@"; do case "$arg" in *F=*) f="${arg##*F=}"; f="${f%%,*}"; ls -l "$f" | cut -c1-10 >> "$FAKE_RECORD"; cat "$f" >> "$FAKE_RECORD";; esac; done
echo "SELECT /*!40001 SQL_NO_CACHE */ id FROM app.orders FORCE INDEX(PRIMARY) WHERE (status=5) ORDER BY id LIMIT 5000"
echo "SELECT /*!40001 SQL_NO_CACHE */ id FROM app.orders FORCE INDEX(PRIMARY) WHERE (status=5) AND ((id > ?)) ORDER BY id LIMIT 5000"
echo "DELETE FROM app.orders WHERE (((id = ?)))"`)
	t.Setenv("FAKE_RECORD", record)

	inv := Invocation{Mode: ModeMoveCrossInstance, Source: Endpoint{Host: "src.example", Port: 3306, Database: "app", Table: "orders"},
		Dest: &Endpoint{Host: "dst.example", Port: 3306, Database: "archive", Table: "orders"}, Where: "`status`=5"}
	statements, err := DryRun(context.Background(), tool, inv,
		Credential{Host: "src.example", Port: 3306, User: "rw", Password: "src-secret"},
		&Credential{Host: "dst.example", Port: 3306, User: "rw", Password: "dst-secret"})
	if err != nil {
		t.Fatal(err)
	}
	if len(statements) != 3 || !strings.HasPrefix(statements[0], "SELECT") || strings.Contains(statements[0], "?") {
		t.Fatalf("statements=%q", statements)
	}
	recorded, _ := os.ReadFile(record)
	text := string(recorded)
	argv := text[:strings.Index(text, "-rw")]
	if strings.Contains(argv, "secret") {
		t.Fatalf("password appeared in argv:\n%s", argv)
	}
	if !strings.Contains(argv, "--dry-run") || !strings.Contains(argv, "--bulk-insert") {
		t.Fatalf("argv missing dry-run or bulk-insert:\n%s", argv)
	}
	if strings.Count(text, "-rw-------") != 2 || !strings.Contains(text, `password="src-secret"`) || !strings.Contains(text, `password="dst-secret"`) {
		t.Fatalf("defaults files not 0600 or missing credentials:\n%s", text)
	}
	for _, path := range regexp.MustCompile(`F=([^,\n]+)`).FindAllStringSubmatch(argv, -1) {
		if _, err := os.Stat(path[1]); !os.IsNotExist(err) {
			t.Fatalf("defaults file %s was not removed", path[1])
		}
	}
}

func TestDryRunFailureIsRedacted(t *testing.T) {
	tool := writeFakeTool(t, `echo "DBI connect('h=src;mysql_read_default_file=x','rw',...) failed: Access denied, password src-secret" >&2; exit 1`)
	inv := Invocation{Mode: ModePurge, Source: Endpoint{Host: "src.example", Port: 3306, Database: "app", Table: "orders"}, Where: "`status`=5"}
	_, err := DryRun(context.Background(), tool, inv, Credential{Host: "src.example", Port: 3306, User: "rw", Password: "src-secret"}, nil)
	if previewCode(err) != DryRunFailed || strings.Contains(err.Error(), "src-secret") || !strings.Contains(err.Error(), "Access denied") {
		t.Fatalf("err=%v", err)
	}
}

func TestExplainSelectReadsPlan(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	columns := []string{"id", "select_type", "table", "partitions", "type", "possible_keys", "key", "key_len", "ref", "rows", "filtered", "Extra"}
	mock.ExpectQuery(regexp.QuoteMeta("EXPLAIN SELECT id FROM app.orders FORCE INDEX(`idx_created_time_account`) WHERE (status=5) ORDER BY id LIMIT 5000")).
		WillReturnRows(sqlmock.NewRows(columns).AddRow(1, "SIMPLE", "orders", nil, "range", "idx_created_time_account", "idx_created_time_account", "8", nil, "1250000", "10.00", "Using where"))
	got, err := ExplainSelect(context.Background(), db, "SELECT id FROM app.orders FORCE INDEX(`idx_created_time_account`) WHERE (status=5) ORDER BY id LIMIT 5000")
	if err != nil || got != (ExplainResult{Key: "idx_created_time_account", AccessType: "range", EstimatedRows: 1250000}) {
		t.Fatalf("got=%+v err=%v", got, err)
	}
	mock.ExpectQuery(regexp.QuoteMeta("EXPLAIN SELECT 1 FROM `app`.`orders` WHERE (`status`=5)")).
		WillReturnRows(sqlmock.NewRows(columns).AddRow(1, "SIMPLE", "orders", nil, "ALL", nil, nil, nil, nil, "9000000", "10.00", "Using where"))
	estimate, err := EstimateMatchingRows(context.Background(), db, "app", "orders", "`status`=5")
	if err != nil || estimate.AccessType != "ALL" || estimate.Key != "" || estimate.EstimatedRows != 9000000 {
		t.Fatalf("estimate=%+v err=%v", estimate, err)
	}
	// Only SELECTs from pt-archiver output are explained.
	if _, err := ExplainSelect(context.Background(), db, "DELETE FROM app.orders"); err == nil {
		t.Fatal("non-SELECT statement was explained")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
