package handler

import (
	"context"
	"errors"
	"strings"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"

	"github.com/dbre-maestro/maestro/internal/sqlparse"
	tidbast "github.com/pingcap/tidb/pkg/parser/ast"
)

func rebuildRules() reviewRuleConfig {
	return reviewRuleConfig{
		enabled:   map[string]bool{"ddl_table_rebuild": true},
		severity:  map[string]string{"ddl_table_rebuild": "warning"},
		threshold: map[string]int64{"ddl_table_rebuild": 5_000_000},
	}
}

func parseAlter(t *testing.T, sql string) *tidbast.AlterTableStmt {
	t.Helper()
	parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, sql)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.Statements[0].AST.(*tidbast.AlterTableStmt)
}

// DBAs must see every non-INSTANT execution; gh-ost / pt-osc is suggested for COPY (blocks writes) and for
// INPLACE only above the row threshold, so small-table INPLACE changes do not push needless tool runs.
func TestEvaluateTableRebuildReportsNonInstantAndRecommendsToolsByThreshold(t *testing.T) {
	alter := parseAlter(t, "ALTER TABLE t MODIFY name VARCHAR(50) NOT NULL")
	same := &shadowTableState{tableIDs: []int64{1}}
	rebuilt := &shadowTableState{tableIDs: []int64{2}}
	cases := []struct {
		name          string
		probe         ddlAlgorithmProbe
		after         *shadowTableState
		rows          int64
		wantWarn      bool
		wantRecommend bool
		wantText      string
	}{
		{"instant", ddlAlgorithmProbe{algorithm: "INSTANT"}, same, 100_000_000, false, false, "INSTANT"},
		{"inplace small no rebuild", ddlAlgorithmProbe{algorithm: "INPLACE", lock: "NONE"}, same, 100, true, false, "不重建表"},
		{"inplace small rebuild", ddlAlgorithmProbe{algorithm: "INPLACE", lock: "NONE"}, rebuilt, 100, true, false, "重建整張表"},
		{"inplace large", ddlAlgorithmProbe{algorithm: "INPLACE", lock: "NONE"}, same, 6_000_000, true, true, "超過 5000000 列門檻"},
		{"copy small", ddlAlgorithmProbe{algorithm: "COPY"}, rebuilt, 100, true, true, "擋住寫入"},
		{"inplace rebuild unknown", ddlAlgorithmProbe{algorithm: "INPLACE", lock: "NONE"}, &shadowTableState{idErr: errors.New("denied")}, 100, true, false, "無法判斷是否重建表"},
	}
	for _, tc := range cases {
		rows := tc.rows
		var findings ddlStandardFindings
		(&TicketHandler{}).evaluateTableRebuild(context.Background(), nil, nil, alter, &tc.probe, same, tc.after, reviewTableTarget{}, &reviewTableMetadata{rowCount: &rows}, rebuildRules(), &findings)
		text := *findings.issues.Message()
		if (findings.status == "warn") != tc.wantWarn {
			t.Fatalf("%s: status = %q, want warn=%v (%s)", tc.name, findings.status, tc.wantWarn, text)
		}
		if strings.Contains(text, "gh-ost") != tc.wantRecommend {
			t.Fatalf("%s: recommendation = %v, want %v (%s)", tc.name, strings.Contains(text, "gh-ost"), tc.wantRecommend, text)
		}
		if !strings.Contains(text, tc.wantText) {
			t.Fatalf("%s: %q missing %q", tc.name, text, tc.wantText)
		}
		// Kept short: the rows column already shows the row count, and the grant hint is for DBAs, not authors.
		if strings.Contains(text, "約") || strings.Contains(text, "PROCESS") {
			t.Fatalf("%s: message repeats row count or grant hint: %q", tc.name, text)
		}
	}
}

// The empty shadow clone always allows INSTANT; a real table at 64 INSTANT versions rebuilds instead.
func TestEvaluateTableRebuildTreatsInstantLimitAsRebuild(t *testing.T) {
	alter := parseAlter(t, "ALTER TABLE t ADD COLUMN c INT NOT NULL DEFAULT 0")
	rows, versions := int64(100), 64
	var findings ddlStandardFindings
	(&TicketHandler{}).evaluateTableRebuild(context.Background(), nil, nil, alter, &ddlAlgorithmProbe{algorithm: "INSTANT"}, &shadowTableState{tableIDs: []int64{1}}, &shadowTableState{tableIDs: []int64{1}}, reviewTableTarget{}, &reviewTableMetadata{rowCount: &rows, instantRowVersions: &versions}, rebuildRules(), &findings)
	if issue := findings.issues[0]; issue.Code != "ddl_table_rebuild.inplace" || issue.Params["detail"] != "instant_limit" || issue.Params["versions"] != 64 {
		t.Fatalf("issue = %#v, want coded instant_limit rebuild for translation", issue)
	}
	if findings.status != "warn" || !strings.Contains(*findings.issues.Message(), "INSTANT 次數已達 64/64") {
		t.Fatalf("findings = %+v, want instant-limit rebuild warning", findings)
	}
}

// A table created by an earlier Change Plan statement does not exist in the target yet; it is empty, so an
// INPLACE change on it must not be reported as "row count unknown".
func TestTableRowCountTreatsNotYetCreatedTableAsEmpty(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery("SELECT TABLE_ROWS").WithArgs("app", "fresh_items").WillReturnRows(sqlmock.NewRows([]string{"TABLE_ROWS", "size"}))
	mock.ExpectQuery("SELECT TABLE_ROWS").WithArgs("app", "orders").WillReturnRows(sqlmock.NewRows([]string{"TABLE_ROWS", "size"}).AddRow(int64(42), int64(16384)))

	if rows := tableRowCount(context.Background(), db, reviewTableTarget{database: "app", table: "fresh_items"}, nil); rows == nil || *rows != 0 {
		t.Fatalf("new table rows = %v, want 0", rows)
	}
	if rows := tableRowCount(context.Background(), db, reviewTableTarget{database: "app", table: "orders"}, nil); rows == nil || *rows != 42 {
		t.Fatalf("existing table rows = %v, want 42", rows)
	}
}

// Without a metadata snapshot the review table used to show blanks while the rule message quoted the
// row estimate it had just read; the same query must also fill the table's rows and size.
func TestTableRowCountFillsMetadataWithoutSnapshot(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery("SELECT TABLE_ROWS, DATA_LENGTH \\+ INDEX_LENGTH").WithArgs("e2e_app", "t_order").WillReturnRows(sqlmock.NewRows([]string{"TABLE_ROWS", "size"}).AddRow(int64(20086), int64(2637824)))

	metadata := &reviewTableMetadata{databaseName: "e2e_app", tableName: "t_order"}
	rows := tableRowCount(context.Background(), db, reviewTableTarget{database: "e2e_app", table: "t_order"}, metadata)
	if rows == nil || *rows != 20086 {
		t.Fatalf("rows = %v, want 20086", rows)
	}
	if metadata.rowCount == nil || *metadata.rowCount != 20086 || metadata.dataSizeBytes == nil || *metadata.dataSizeBytes != 2637824 {
		t.Fatalf("metadata = %+v, want rows 20086 and size 2637824", metadata)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
