package job

import (
	"database/sql"
	"testing"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
)

// INSTANT row versions are reported per InnoDB name; partitions and encoded characters must map back
// to the information_schema.TABLES name, or a table near the 64 limit would show as 0.
func TestInnoDBTableKey(t *testing.T) {
	cases := map[string]string{
		"app/t_order":                    "app.t_order",
		"app/T_Order":                    "app.t_order",
		"app/my@002dt":                   "app.my-t",
		"app/r_days#p#p202610":           "app.r_days",
		"app/r_days#P#p202610":           "app.r_days",
		"app/r_year#p#p2026#sp#p2026sp0": "app.r_year",
		"my@002ddb/t":                    "my-db.t",
	}
	for name, want := range cases {
		got, ok := innodbTableKey(name)
		if !ok || got != want {
			t.Fatalf("innodbTableKey(%q) = %q, %v; want %q", name, got, ok, want)
		}
	}
	if _, ok := innodbTableKey("innodb_system"); ok {
		t.Fatal("system tablespace name must be skipped")
	}
}

func TestPartitionKeyColumn(t *testing.T) {
	cases := map[string]string{
		"`id`":                  "id",
		"to_days(`created_at`)": "created_at",
		"unix_timestamp(`Ts`)":  "Ts",
		"`a`,`b`":               "",
		"(`id` div 1000)":       "",
	}
	for expression, want := range cases {
		if got := partitionKeyColumn(expression); got != want {
			t.Fatalf("partitionKeyColumn(%q) = %q, want %q", expression, got, want)
		}
	}
}

// Subpartition rows are already summed per partition by the query; this folds partitions into one
// snapshot per table and attaches the key column type the time/auto-increment checks depend on.
func TestBuildPartitionSnapshots(t *testing.T) {
	rows := []mysqlPartitionRow{
		{Database: "app", Table: "r_id", Partition: "p1", Ordinal: 1, Method: "RANGE", Expression: "`id`", Description: "1000", Rows: 2, AutoIncrement: sql.NullInt64{Int64: 3, Valid: true}},
		{Database: "app", Table: "r_id", Partition: "p2", Ordinal: 2, Method: "RANGE", Expression: "`id`", Description: "2000", AutoIncrement: sql.NullInt64{Int64: 3, Valid: true}},
		{Database: "app", Table: "r_year", Partition: "p2026", Ordinal: 1, Method: "RANGE", SubpartitionMethod: "HASH", Expression: "year(`d`)", Description: "2027"},
	}
	columns := map[string]mysqlColumnInfo{
		"app.r_id.id":  {DataType: "bigint", AutoIncrement: true},
		"app.r_year.d": {DataType: "date"},
	}
	items := buildPartitionSnapshots(rows, columns, &model.DBConnection{ID: 7, Name: "prod"}, time.Unix(0, 0), nil, nil)

	if len(items) != 2 {
		t.Fatalf("items = %d, want 2", len(items))
	}
	id := items[0]
	if id.TableName != "r_id" || id.PartitionCount != 2 || !id.KeyColumnAutoIncrement || id.AutoIncrementValue == nil || *id.AutoIncrementValue != 3 || id.Partitions[0].Rows != 2 {
		t.Fatalf("r_id snapshot = %+v", id)
	}
	year := items[1]
	if year.SubpartitionMethod == nil || *year.SubpartitionMethod != "HASH" || year.KeyColumnType == nil || *year.KeyColumnType != "date" || year.AutoIncrementValue != nil {
		t.Fatalf("r_year snapshot = %+v", year)
	}
}
