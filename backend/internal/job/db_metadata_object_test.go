package job

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
)

func TestNormalizeObjectConnectionIDs(t *testing.T) {
	got := normalizeObjectConnectionIDs([]uint64{0, 18, 12, 18, 12, 7})
	want := []uint64{18, 12, 7}

	if len(got) != len(want) {
		t.Fatalf("len(normalizeObjectConnectionIDs) = %d, want %d; got=%v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("normalizeObjectConnectionIDs[%d] = %d, want %d; got=%v", i, got[i], want[i], got)
		}
	}
}

func TestFilterObjectConnections(t *testing.T) {
	connections := []model.DBConnection{
		{ID: 7, Name: "mysql-a"},
		{ID: 12, Name: "pg-a"},
		{ID: 18, Name: "mysql-b"},
	}

	got := filterObjectConnections(connections, []uint64{18, 7})
	if len(got) != 2 {
		t.Fatalf("len(filterObjectConnections) = %d, want 2; got=%v", len(got), got)
	}
	if got[0].ID != 7 || got[1].ID != 18 {
		t.Fatalf("filterObjectConnections order/content mismatch; got IDs=%v", []uint64{got[0].ID, got[1].ID})
	}
}

func TestObjectRunOnceSkipsWhenScopeIsEmpty(t *testing.T) {
	job := NewDBMetadataObjectJob(nil, nil, nil, nil)

	err := job.RunOnce(context.Background(), &model.PlatformSettings{
		DBMetadataObjectEnabled:              true,
		DBMetadataObjectEnabledConnectionIDs: []uint64{},
		DBMetadataObjectSyncIntervalMins:     5,
	})
	if err != nil {
		t.Fatalf("RunOnce with empty connection ids returned error: %v", err)
	}
}

func TestIsObjectMetadataSupported(t *testing.T) {
	if !isObjectMetadataSupported("mysql") {
		t.Fatal("mysql should be supported")
	}
	if !isObjectMetadataSupported("postgresql") {
		t.Fatal("postgresql should be supported")
	}
	if isObjectMetadataSupported("redis") {
		t.Fatal("redis should not be supported")
	}
}

func TestShouldSkipPostgresMetadataDatabase(t *testing.T) {
	for _, name := range []string{"rdsadmin", "RDSADMIN", " rdsadmin "} {
		if !shouldSkipPostgresMetadataDatabase(name) {
			t.Fatalf("shouldSkipPostgresMetadataDatabase(%q) = false, want true", name)
		}
	}
	if shouldSkipPostgresMetadataDatabase("postgres") {
		t.Fatal(`shouldSkipPostgresMetadataDatabase("postgres") = true, want false`)
	}
}

func TestPostgresObjectSnapshotQueryUsesPgClassAndPartitionTree(t *testing.T) {
	query := postgresObjectSnapshotQuery()
	for _, expected := range []string{
		"pg_class",
		"pg_inherits",
		"reltuples",
		"relkind = 'p'",
		"partition_members",
		"pg_relation_size",
		"pg_indexes_size",
	} {
		if !strings.Contains(query, expected) {
			t.Fatalf("postgresObjectSnapshotQuery() missing %q", expected)
		}
	}
	if strings.Contains(query, "pg_stat_user_tables") {
		t.Fatal("postgresObjectSnapshotQuery() still uses pg_stat_user_tables")
	}
}

// The PostgreSQL estimate is matched to the snapshot rows of its own database, capped at the real sizes,
// and a table without statistics stays unmeasured instead of showing 0%.
func TestApplyPostgresBloat(t *testing.T) {
	items := []model.DBObjectSnapshot{
		{Engine: "postgres", DatabaseName: "app", SchemaName: "public", TableName: "orders", DataSizeBytes: 1000, IndexSizeBytes: 400},
		{Engine: "postgres", DatabaseName: "app", SchemaName: "public", TableName: "never_analyzed", DataSizeBytes: 500},
		{Engine: "postgres", DatabaseName: "app", SchemaName: "public", TableName: "capped", DataSizeBytes: 100, IndexSizeBytes: 10},
		{Engine: "postgres", DatabaseName: "other", SchemaName: "public", TableName: "orders", DataSizeBytes: 1000},
	}
	applyPostgresBloat(items, "app", map[string]postgresBloat{
		"public.orders": {tableBytes: sql.NullInt64{Int64: 600, Valid: true}, indexBytes: sql.NullInt64{Int64: 100, Valid: true}},
		"public.capped": {tableBytes: sql.NullInt64{Int64: 900, Valid: true}, indexBytes: sql.NullInt64{Int64: 50, Valid: true}},
	})
	if items[0].FragmentationBytes == nil || *items[0].FragmentationBytes != 700 || *items[0].IndexFragmentationBytes != 100 {
		t.Errorf("orders: %v / %v, want 700 / 100", items[0].FragmentationBytes, items[0].IndexFragmentationBytes)
	}
	if items[1].FragmentationBytes != nil {
		t.Errorf("a table without statistics must stay unmeasured, got %d", *items[1].FragmentationBytes)
	}
	if *items[2].FragmentationBytes != 110 || *items[2].IndexFragmentationBytes != 10 {
		t.Errorf("capped: %d / %d, want 110 / 10 (never above the real sizes)", *items[2].FragmentationBytes, *items[2].IndexFragmentationBytes)
	}
	if items[3].FragmentationBytes != nil {
		t.Errorf("the same table name in another database must not be touched")
	}
}
