package handler

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/sqlparse"
)

func cacheStatements(sql ...string) []sqlparse.ParsedStatement {
	statements := make([]sqlparse.ParsedStatement, 0, len(sql))
	for i, text := range sql {
		statements = append(statements, sqlparse.ParsedStatement{Seq: i + 1, RawSQL: text})
	}
	return statements
}

// Submitting right after a review must reuse the result, but only when nothing it depends on changed. A
// stale result stored with the ticket would describe SQL, rules or a table that no longer exist.
func TestDDLShadowReviewCacheKeyCoversEverythingTheResultDependsOn(t *testing.T) {
	rules := reviewRuleConfig{enabled: map[string]bool{"ddl_table_rebuild": true}, severity: map[string]string{"ddl_table_rebuild": "warning"}, threshold: map[string]int64{"ddl_table_rebuild": 5_000_000}}
	statements := cacheStatements("ALTER TABLE t ADD COLUMN c INT")
	tables := "t\t2026-12-09 00:59:06\n"
	rows, size, versions := int64(1000), int64(4096), 3
	meta := map[int][]reviewTableMetadata{1: {{databaseName: "shop", tableName: "t", rowCount: &rows, dataSizeBytes: &size, instantRowVersions: &versions}}}
	base := ddlShadowReviewCacheKey(12, "shop", statements, meta, rules, tables)

	if again := ddlShadowReviewCacheKey(12, "shop", cacheStatements("ALTER TABLE t ADD COLUMN c INT"), meta, rules, tables); again != base {
		t.Fatal("the same review must produce the same key")
	}
	stricter := reviewRuleConfig{enabled: rules.enabled, severity: map[string]string{"ddl_table_rebuild": "error"}, threshold: rules.threshold}
	lower := reviewRuleConfig{enabled: rules.enabled, severity: rules.severity, threshold: map[string]int64{"ddl_table_rebuild": 100}}
	disabled := reviewRuleConfig{enabled: map[string]bool{"ddl_table_rebuild": false}, severity: rules.severity, threshold: rules.threshold}
	changed := map[string]string{
		"another connection":     ddlShadowReviewCacheKey(13, "shop", statements, meta, rules, tables),
		"another database":       ddlShadowReviewCacheKey(12, "shop2", statements, meta, rules, tables),
		"edited SQL":             ddlShadowReviewCacheKey(12, "shop", cacheStatements("ALTER TABLE t ADD COLUMN c BIGINT"), meta, rules, tables),
		"an added statement":     ddlShadowReviewCacheKey(12, "shop", cacheStatements("ALTER TABLE t ADD COLUMN c INT", "ALTER TABLE t ADD INDEX i (c)"), meta, rules, tables),
		"rule severity changed":  ddlShadowReviewCacheKey(12, "shop", statements, meta, stricter, tables),
		"rule threshold changed": ddlShadowReviewCacheKey(12, "shop", statements, meta, lower, tables),
		"rule disabled":          ddlShadowReviewCacheKey(12, "shop", statements, meta, disabled, tables),
		// The statistics shown with the review come from the metadata snapshot; a review made before the
		// snapshot existed, or before it was refreshed, must not hide the newer numbers.
		"no metadata snapshot yet": ddlShadowReviewCacheKey(12, "shop", statements, map[int][]reviewTableMetadata{1: {{databaseName: "shop", tableName: "t"}}}, rules, tables),
		"row count refreshed": func() string {
			more := int64(9_000_000)
			return ddlShadowReviewCacheKey(12, "shop", statements, map[int][]reviewTableMetadata{1: {{databaseName: "shop", tableName: "t", rowCount: &more, dataSizeBytes: &size, instantRowVersions: &versions}}}, rules, tables)
		}(),
		"table altered since review": ddlShadowReviewCacheKey(12, "shop", statements, meta, rules, "t\t2026-12-09 01:34:23\n"),
		"table created since review": ddlShadowReviewCacheKey(12, "shop", statements, meta, rules, tables+"u\t2026-12-09 01:00:00\n"),
	}
	for what, key := range changed {
		if key == base {
			t.Errorf("%s must not reuse the earlier review", what)
		}
	}
}

func TestDDLShadowReviewCache(t *testing.T) {
	now := time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)
	cache := newDDLShadowReviewCache()
	cache.now = func() time.Time { return now }
	warn := []ticketReviewItem{{Seq: 1, SQLStmt: "ALTER TABLE t ADD INDEX i (c)", Status: "warn",
		Issues: model.ReviewIssues{{Code: "ddl_table_rebuild.inplace", Params: map[string]any{"rows": 42}}}}}

	// The validation fills in the live row count and size the snapshot lacked; the caller builds the review
	// rows from that, so a reused result must give the same numbers back in the caller's own slices.
	rows, size := int64(17793146), int64(13207024435)
	filled := map[int][]reviewTableMetadata{1: {{databaseName: "shop", tableName: "t", rowCount: &rows, dataSizeBytes: &size}}}
	cache.put("k", warn, filled)
	rows = 1 // the cache keeps its own copy
	callerTables := []reviewTableMetadata{{databaseName: "shop", tableName: "t"}}
	callerMetadata := map[int][]reviewTableMetadata{1: callerTables}
	got, hit := cache.get("k", callerMetadata)
	if !hit || callerTables[0].rowCount == nil || *callerTables[0].rowCount != 17793146 || callerTables[0].dataSizeBytes == nil || *callerTables[0].dataSizeBytes != 13207024435 {
		t.Fatalf("a reused review must restore the table statistics in place: hit=%v tables=%+v", hit, callerTables)
	}
	if !hit || len(got) != 1 || got[0].Status != "warn" || len(got[0].Issues) != 1 || got[0].Issues[0].Code != "ddl_table_rebuild.inplace" {
		t.Fatalf("hit=%v got=%+v", hit, got)
	}
	// A caller that changes what it got must not change what the next caller gets.
	got[0].Status = "pass"
	got[0].Issues[0].Params["rows"] = 0
	if again, _ := cache.get("k", nil); again[0].Status != "warn" || again[0].Issues[0].Params["rows"] == 0 {
		t.Fatalf("the cached result was modified through a returned copy: %+v", again)
	}

	// A review with an error is never kept: it may be a passing problem and it cannot be submitted anyway.
	cache.put("failed", []ticketReviewItem{{Seq: 1, Status: "error"}}, nil)
	if _, hit := cache.get("failed", nil); hit {
		t.Fatal("a review with an error must not be reused")
	}

	now = now.Add(ddlShadowReviewCacheTTL + time.Second)
	if _, hit := cache.get("k", nil); hit {
		t.Fatal("a result older than the TTL must not be reused")
	}
}

func TestDDLShadowReviewCacheable(t *testing.T) {
	same := map[int][]reviewTableMetadata{1: {{databaseName: "shop", tableName: "t"}}, 2: {{tableName: "u"}}}
	other := map[int][]reviewTableMetadata{1: {{databaseName: "shop", tableName: "t"}}, 2: {{databaseName: "billing", tableName: "u"}}}
	if !ddlShadowReviewCacheable("shop", same) {
		t.Error("statements on the selected database can reuse a review")
	}
	if ddlShadowReviewCacheable("shop", other) {
		t.Error("a statement naming another database depends on tables the fingerprint does not cover")
	}
	if ddlShadowReviewCacheable("", same) {
		t.Error("without a selected database there is nothing to fingerprint")
	}
}

// The fingerprint must change when a table is altered or created, and an unreadable target disables reuse.
func TestTargetTableFingerprint(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	query := "SELECT TABLE_NAME, COALESCE\\(CREATE_TIME, ''\\) FROM information_schema.TABLES WHERE TABLE_SCHEMA = \\?"
	mock.ExpectQuery(query).WithArgs("shop").WillReturnRows(sqlmock.NewRows([]string{"n", "c"}).AddRow("t", "2026-12-09 00:59:06").AddRow("u", "2026-12-01 10:00:00"))
	first, ok := targetTableFingerprint(context.Background(), db, "shop")
	mock.ExpectQuery(query).WithArgs("shop").WillReturnRows(sqlmock.NewRows([]string{"n", "c"}).AddRow("t", "2026-12-09 01:34:23").AddRow("u", "2026-12-01 10:00:00"))
	second, ok2 := targetTableFingerprint(context.Background(), db, "shop")
	if !ok || !ok2 || first == second {
		t.Fatalf("altering a table must change the fingerprint: %q vs %q", first, second)
	}
	mock.ExpectQuery(query).WithArgs("shop").WillReturnError(context.DeadlineExceeded)
	if _, ok := targetTableFingerprint(context.Background(), db, "shop"); ok {
		t.Fatal("an unreadable target must disable reuse")
	}
}
