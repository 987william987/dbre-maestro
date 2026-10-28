package dataarchive

import (
	"context"
	"strings"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
)

func archiveTable(db, table string, columns ...Column) *TableInfo {
	return &TableInfo{Database: db, Table: table, Columns: columns, PrimaryKey: []string{"id"}, HasUniqueKey: true}
}

var (
	idColumn     = Column{Name: "id", DataType: "bigint", ColumnType: "bigint unsigned"}
	statusColumn = Column{Name: "status", DataType: "tinyint", ColumnType: "tinyint"}
	noteColumn   = Column{Name: "note", DataType: "varchar", ColumnType: "varchar(64)", CharacterSet: "utf8mb4", Collation: "utf8mb4_0900_ai_ci"}
	mysql8       = ServerInfo{Version: "8.0.39", MajorAtLeast8: true, LocalInfile: true}
)

func TestCheckSource(t *testing.T) {
	noPK := archiveTable("app", "orders", idColumn)
	noPK.PrimaryKey = nil
	cases := []struct {
		name   string
		server ServerInfo
		source *TableInfo
		code   string
	}{
		{"ok", mysql8, archiveTable("app", "orders", idColumn), ""},
		// --no-safe-auto-increment is only safe where the counter is persisted.
		{"mysql 5.7", ServerInfo{Version: "5.7.44"}, archiveTable("app", "orders", idColumn), MySQLVersionUnsupported},
		{"missing", mysql8, nil, SourceNotFound},
		// pt-archiver ascends a key to page through rows; without a PK it cannot resume safely.
		{"no primary key", mysql8, noPK, SourceNoPrimaryKey},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if code := previewCode(CheckSource(tc.server, tc.source)); code != tc.code {
				t.Fatalf("code=%q, want %q", code, tc.code)
			}
		})
	}
}

// --bulk-insert loads rows with LOAD DATA LOCAL, which silently skips duplicate
// keys and turns conversion errors into warnings. Each rule below blocks a way
// that could drop or alter rows that pt-archiver then deletes from the source.
func TestCheckMoveDest(t *testing.T) {
	source := archiveTable("app", "orders", idColumn, statusColumn, noteColumn)
	base := func() MoveDestCheck {
		return MoveDestCheck{SameServer: true, Server: mysql8, Source: source, Dest: archiveTable("archive", "orders", idColumn, statusColumn, noteColumn), DestIsEmpty: true, RequireEmpty: true}
	}
	cases := []struct {
		name   string
		mutate func(*MoveDestCheck)
		code   string
	}{
		{"ok", func(*MoveDestCheck) {}, ""},
		{"rerun into own non-empty destination", func(c *MoveDestCheck) { c.DestIsEmpty, c.RequireEmpty = false, false }, ""},
		{"utf8mb4_bin text is allowed", func(c *MoveDestCheck) {
			col := Column{Name: "code", DataType: "varchar", ColumnType: "varchar(8)", CharacterSet: "utf8mb4", Collation: "utf8mb4_bin"}
			c.Source = archiveTable("app", "orders", idColumn, col)
			c.Dest = archiveTable("archive", "orders", idColumn, col)
		}, ""},
		{"binary source column", func(c *MoveDestCheck) {
			c.Source = archiveTable("app", "orders", idColumn, Column{Name: "payload", DataType: "varbinary", ColumnType: "varbinary(64)"})
		}, SourceBinaryColumn},
		{"blob source column", func(c *MoveDestCheck) {
			c.Source = archiveTable("app", "orders", idColumn, Column{Name: "payload", DataType: "blob", ColumnType: "blob"})
		}, SourceBinaryColumn},
		{"destination mysql 5.7", func(c *MoveDestCheck) { c.Server = ServerInfo{Version: "5.7.44", LocalInfile: true} }, MySQLVersionUnsupported},
		{"missing destination", func(c *MoveDestCheck) { c.Dest = nil }, DestNotFound},
		{"destination is source", func(c *MoveDestCheck) { c.Dest = archiveTable("APP", "Orders", idColumn, statusColumn, noteColumn) }, DestSameAsSource},
		{"same name on another server is fine", func(c *MoveDestCheck) {
			c.SameServer = false
			c.Dest = archiveTable("app", "orders", idColumn, statusColumn, noteColumn)
		}, ""},
		{"missing column", func(c *MoveDestCheck) { c.Dest = archiveTable("archive", "orders", idColumn, statusColumn) }, DestColumnMissing},
		{"narrower type", func(c *MoveDestCheck) {
			c.Dest = archiveTable("archive", "orders", idColumn, statusColumn, Column{Name: "note", DataType: "varchar", ColumnType: "varchar(32)", CharacterSet: "utf8mb4", Collation: "utf8mb4_0900_ai_ci"})
		}, DestColumnMismatch},
		{"different charset", func(c *MoveDestCheck) {
			c.Dest = archiveTable("archive", "orders", idColumn, statusColumn, Column{Name: "note", DataType: "varchar", ColumnType: "varchar(64)", CharacterSet: "utf8mb3", Collation: "utf8mb3_general_ci"})
		}, DestColumnMismatch},
		{"different collation", func(c *MoveDestCheck) {
			c.Dest = archiveTable("archive", "orders", idColumn, statusColumn, Column{Name: "note", DataType: "varchar", ColumnType: "varchar(64)", CharacterSet: "utf8mb4", Collation: "utf8mb4_bin"})
		}, DestColumnMismatch},
		{"no unique key", func(c *MoveDestCheck) { c.Dest.HasUniqueKey = false }, DestNoUniqueKey},
		{"local_infile off", func(c *MoveDestCheck) { c.Server.LocalInfile = false }, DestLocalInfileDisabled},
		{"non-empty destination on create", func(c *MoveDestCheck) { c.DestIsEmpty = false }, DestNotEmpty},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			check := base()
			tc.mutate(&check)
			if code := previewCode(CheckMoveDest(check)); code != tc.code {
				t.Fatalf("code=%q, want %q", code, tc.code)
			}
		})
	}
}

// The schema hash detects DDL between preview and later runs; AUTO_INCREMENT
// moves on every insert and must not count as a schema change.
func TestStripAutoIncrement(t *testing.T) {
	a := "CREATE TABLE `t` (\n  `id` int NOT NULL,\n  PRIMARY KEY (`id`)\n) ENGINE=InnoDB AUTO_INCREMENT=10 DEFAULT CHARSET=utf8mb4"
	b := "CREATE TABLE `t` (\n  `id` int NOT NULL,\n  PRIMARY KEY (`id`)\n) ENGINE=InnoDB AUTO_INCREMENT=999 DEFAULT CHARSET=utf8mb4"
	if stripAutoIncrement(a) != stripAutoIncrement(b) {
		t.Fatalf("AUTO_INCREMENT still affects hash input: %q vs %q", stripAutoIncrement(a), stripAutoIncrement(b))
	}
	changed := "CREATE TABLE `t` (\n  `id` bigint NOT NULL,\n  PRIMARY KEY (`id`)\n) ENGINE=InnoDB AUTO_INCREMENT=10 DEFAULT CHARSET=utf8mb4"
	if stripAutoIncrement(a) == stripAutoIncrement(changed) {
		t.Fatal("a real column change was hidden")
	}
}

func TestInspectServerAndTable(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()

	mock.ExpectQuery(`SELECT VERSION\(\), @@local_infile, @@server_uuid`).
		WillReturnRows(sqlmock.NewRows([]string{"v", "li", "uuid"}).AddRow("8.0.mysql_aurora.3.05.2", 0, "uuid-1"))
	server, err := InspectServer(ctx, db)
	if err != nil || !server.MajorAtLeast8 || server.LocalInfile || server.ServerUUID != "uuid-1" {
		t.Fatalf("server=%+v err=%v", server, err)
	}

	mock.ExpectQuery(`FROM information_schema.COLUMNS`).WithArgs("app", "orders").
		WillReturnRows(sqlmock.NewRows([]string{"n", "dt", "ct", "cs", "co"}).
			AddRow("id", "bigint", "bigint unsigned", "", "").
			AddRow("note", "varchar", "varchar(64)", "utf8mb4", "utf8mb4_0900_ai_ci"))
	mock.ExpectQuery(`FROM information_schema.STATISTICS`).WithArgs("app", "orders").
		WillReturnRows(sqlmock.NewRows([]string{"i", "c", "nu"}).AddRow("PRIMARY", "id", 0).AddRow("idx_ct", "created_time", 1).AddRow("idx_ct", "status", 1))
	mock.ExpectQuery("SHOW CREATE TABLE `app`.`orders`").
		WillReturnRows(sqlmock.NewRows([]string{"t", "ddl"}).AddRow("orders", "CREATE TABLE `orders` (`id` bigint) ENGINE=InnoDB AUTO_INCREMENT=5"))
	table, err := InspectTable(ctx, db, "app", "orders")
	if err != nil || table == nil || len(table.Columns) != 2 || len(table.PrimaryKey) != 1 || !table.HasUniqueKey || len(table.CreateTableSHA256) != 64 {
		t.Fatalf("table=%+v err=%v", table, err)
	}
	if len(table.Indexes) != 2 || table.Indexes[1].Name != "idx_ct" || table.Indexes[1].Unique || len(table.Indexes[1].Columns) != 2 {
		t.Fatalf("indexes=%+v", table.Indexes)
	}

	mock.ExpectQuery(`FROM information_schema.COLUMNS`).WithArgs("app", "missing").
		WillReturnRows(sqlmock.NewRows([]string{"n", "dt", "ct", "cs", "co"}))
	if missing, err := InspectTable(ctx, db, "app", "missing"); missing != nil || err != nil {
		t.Fatalf("missing table=%+v err=%v", missing, err)
	}

	mock.ExpectQuery("SELECT 1 FROM `archive`.`orders` LIMIT 1").WillReturnRows(sqlmock.NewRows([]string{"1"}))
	if empty, err := TableIsEmpty(ctx, db, "archive", "orders"); !empty || err != nil {
		t.Fatalf("empty=%v err=%v", empty, err)
	}
	mock.ExpectQuery("SELECT 1 FROM `archive`.`orders` LIMIT 1").WillReturnRows(sqlmock.NewRows([]string{"1"}).AddRow(1))
	if empty, err := TableIsEmpty(ctx, db, "archive", "orders"); empty || err != nil {
		t.Fatalf("empty=%v err=%v", empty, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// Move modes delete each chunk by key range; on a non-unique index a range can
// cover rows the chunk never fetched or inserted, so only unique indexes are
// allowed there. Purge deletes matching rows either way.
func TestCheckSourceIndex(t *testing.T) {
	table := &TableInfo{PrimaryKey: []string{"id"}, Indexes: []Index{
		{Name: "PRIMARY", Unique: true, Columns: []string{"id"}},
		{Name: "idx_ct", Columns: []string{"created_time", "status"}},
		{Name: "uk_order_no", Unique: true, Columns: []string{"order_no"}},
	}}
	cases := []struct {
		mode  Mode
		index string
		code  string
	}{
		{ModePurge, "", ""},
		{ModePurge, "idx_ct", ""},
		{ModePurge, "IDX_CT", ""},
		{ModeMoveSameInstance, "uk_order_no", ""},
		{ModeMoveCrossInstance, "PRIMARY", ""},
		{ModeMoveSameInstance, "idx_ct", SourceIndexNotUnique},
		{ModeMoveCrossInstance, "idx_ct", SourceIndexNotUnique},
		{ModePurge, "idx_missing", SourceIndexNotFound},
	}
	for _, tc := range cases {
		if code := previewCode(CheckSourceIndex(tc.mode, table, tc.index)); code != tc.code {
			t.Fatalf("CheckSourceIndex(%s, %q)=%q, want %q", tc.mode, tc.index, code, tc.code)
		}
	}
	columns, err := PurgeColumns(table, "idx_ct")
	if err != nil || strings.Join(columns, ",") != "id,created_time,status" {
		t.Fatalf("columns=%v err=%v", columns, err)
	}
}
