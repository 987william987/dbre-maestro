package dataarchive

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/dbre-maestro/maestro/internal/tableschema"
)

// Stable error codes for source / destination checks.
const (
	SourceNotFound          = "source_not_found"
	SourceNoPrimaryKey      = "source_no_primary_key"
	SourceBinaryColumn      = "source_binary_column"
	MySQLVersionUnsupported = "mysql_version_unsupported"
	DestNotFound            = "dest_not_found"
	DestSameAsSource        = "dest_same_as_source"
	DestColumnMissing       = "dest_column_missing"
	DestColumnMismatch      = "dest_column_mismatch"
	DestNoUniqueKey         = "dest_no_unique_key"
	DestLocalInfileDisabled = "dest_local_infile_disabled"
	DestNotEmpty            = "dest_not_empty"
)

type Queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type Column struct {
	Name         string `json:"name"`
	DataType     string `json:"data_type"`
	ColumnType   string `json:"column_type"`
	CharacterSet string `json:"character_set,omitempty"`
	Collation    string `json:"collation,omitempty"`
}

type TableInfo struct {
	Database          string   `json:"database"`
	Table             string   `json:"table"`
	Columns           []Column `json:"columns"`
	PrimaryKey        []string `json:"primary_key"`
	HasUniqueKey      bool     `json:"has_unique_key"`
	CreateTableSHA256 string   `json:"create_table_sha256"`
}

func (t *TableInfo) ColumnNames() []string {
	names := make([]string, 0, len(t.Columns))
	for _, column := range t.Columns {
		names = append(names, column.Name)
	}
	return names
}

type ServerInfo struct {
	Version       string
	MajorAtLeast8 bool
	LocalInfile   bool
	ServerUUID    string
}

// InspectServer reads what preview needs to know about a MySQL server.
func InspectServer(ctx context.Context, q Queryer) (ServerInfo, error) {
	var info ServerInfo
	var localInfile int
	if err := q.QueryRowContext(ctx, "SELECT VERSION(), @@local_infile, @@server_uuid").Scan(&info.Version, &localInfile, &info.ServerUUID); err != nil {
		return ServerInfo{}, fmt.Errorf("inspect mysql server: %w", err)
	}
	info.LocalInfile = localInfile == 1
	major, _, _ := strings.Cut(info.Version, ".")
	n, err := strconv.Atoi(major)
	info.MajorAtLeast8 = err == nil && n >= 8
	return info, nil
}

// InspectTable returns nil, nil when the table does not exist.
func InspectTable(ctx context.Context, q Queryer, database, table string) (*TableInfo, error) {
	rows, err := q.QueryContext(ctx, `SELECT COLUMN_NAME, DATA_TYPE, COLUMN_TYPE, COALESCE(CHARACTER_SET_NAME, ''), COALESCE(COLLATION_NAME, '')
FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? ORDER BY ORDINAL_POSITION`, database, table)
	if err != nil {
		return nil, fmt.Errorf("inspect columns: %w", err)
	}
	info := &TableInfo{Database: database, Table: table}
	for rows.Next() {
		var column Column
		if err := rows.Scan(&column.Name, &column.DataType, &column.ColumnType, &column.CharacterSet, &column.Collation); err != nil {
			rows.Close()
			return nil, fmt.Errorf("inspect columns: %w", err)
		}
		info.Columns = append(info.Columns, column)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, fmt.Errorf("inspect columns: %w", err)
	}
	if len(info.Columns) == 0 {
		return nil, nil
	}
	keyRows, err := q.QueryContext(ctx, `SELECT s.INDEX_NAME, s.COLUMN_NAME FROM information_schema.STATISTICS s
WHERE s.TABLE_SCHEMA = ? AND s.TABLE_NAME = ? AND s.NON_UNIQUE = 0 ORDER BY s.INDEX_NAME, s.SEQ_IN_INDEX`, database, table)
	if err != nil {
		return nil, fmt.Errorf("inspect keys: %w", err)
	}
	for keyRows.Next() {
		var index, column string
		if err := keyRows.Scan(&index, &column); err != nil {
			keyRows.Close()
			return nil, fmt.Errorf("inspect keys: %w", err)
		}
		info.HasUniqueKey = true
		if index == "PRIMARY" {
			info.PrimaryKey = append(info.PrimaryKey, column)
		}
	}
	err = keyRows.Err()
	keyRows.Close()
	if err != nil {
		return nil, fmt.Errorf("inspect keys: %w", err)
	}
	var name, ddl string
	query := fmt.Sprintf("SHOW CREATE TABLE %s.%s", tableschema.QuoteIdentifier(database), tableschema.QuoteIdentifier(table))
	if err := q.QueryRowContext(ctx, query).Scan(&name, &ddl); err != nil {
		return nil, fmt.Errorf("inspect create table: %w", err)
	}
	sum := sha256.Sum256([]byte(stripAutoIncrement(ddl)))
	info.CreateTableSHA256 = hex.EncodeToString(sum[:])
	return info, nil
}

// stripAutoIncrement removes the AUTO_INCREMENT=N table option, which changes
// on every insert and would otherwise make the schema hash useless.
func stripAutoIncrement(ddl string) string {
	idx := strings.LastIndex(ddl, ") ENGINE=")
	if idx < 0 {
		return ddl
	}
	head, options := ddl[:idx], ddl[idx:]
	fields := strings.Fields(options)
	kept := fields[:0]
	for _, field := range fields {
		if strings.HasPrefix(strings.ToUpper(field), "AUTO_INCREMENT=") {
			continue
		}
		kept = append(kept, field)
	}
	return head + strings.Join(kept, " ")
}

// TableIsEmpty reports whether the table has no rows, without scanning it.
func TableIsEmpty(ctx context.Context, q Queryer, database, table string) (bool, error) {
	var one int
	query := fmt.Sprintf("SELECT 1 FROM %s.%s LIMIT 1", tableschema.QuoteIdentifier(database), tableschema.QuoteIdentifier(table))
	err := q.QueryRowContext(ctx, query).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("check table empty: %w", err)
	}
	return false, nil
}

var binaryDataTypes = map[string]struct{}{
	"binary": {}, "varbinary": {}, "bit": {},
	"tinyblob": {}, "blob": {}, "mediumblob": {}, "longblob": {},
}

func isBinaryColumn(column Column) bool {
	if _, ok := binaryDataTypes[strings.ToLower(column.DataType)]; ok {
		return true
	}
	// utf8mb4_bin is text with binary comparison and survives --bulk-insert;
	// only the binary character set holds raw bytes.
	return strings.EqualFold(column.CharacterSet, "binary") || strings.EqualFold(column.Collation, "binary")
}

// CheckSource validates the table pt-archiver reads from and deletes in.
func CheckSource(server ServerInfo, source *TableInfo) error {
	if !server.MajorAtLeast8 {
		return &ValidationError{Code: MySQLVersionUnsupported, Message: "source MySQL must be 8.0 or later"}
	}
	if source == nil {
		return &ValidationError{Code: SourceNotFound, Message: "source table does not exist"}
	}
	if len(source.PrimaryKey) == 0 {
		return &ValidationError{Code: SourceNoPrimaryKey, Message: "source table must have a PRIMARY KEY"}
	}
	return nil
}

// MoveDestCheck is the input to CheckMoveDest.
type MoveDestCheck struct {
	SameServer  bool
	Server      ServerInfo
	Source      *TableInfo
	Dest        *TableInfo
	DestIsEmpty bool
	// RequireEmpty is true when the task is created or its destination changes;
	// later runs of the same task archive into the rows it already wrote.
	RequireEmpty bool
}

// CheckMoveDest validates a move destination for pt-archiver --bulk-insert.
// LOAD DATA LOCAL treats duplicate keys like IGNORE and downgrades conversion
// errors to warnings, so the destination must match column-for-column and be
// empty when the task takes it over; see the spec's design decisions.
func CheckMoveDest(c MoveDestCheck) error {
	for _, column := range c.Source.Columns {
		if isBinaryColumn(column) {
			return &ValidationError{Code: SourceBinaryColumn, Message: fmt.Sprintf("column %s is binary; pt-archiver --bulk-insert corrupts binary data", column.Name)}
		}
	}
	if !c.Server.MajorAtLeast8 {
		return &ValidationError{Code: MySQLVersionUnsupported, Message: "destination MySQL must be 8.0 or later"}
	}
	if c.Dest == nil {
		return &ValidationError{Code: DestNotFound, Message: "destination table does not exist"}
	}
	if c.SameServer && strings.EqualFold(c.Dest.Database, c.Source.Database) && strings.EqualFold(c.Dest.Table, c.Source.Table) {
		return &ValidationError{Code: DestSameAsSource, Message: "destination must differ from the source table"}
	}
	destColumns := make(map[string]Column, len(c.Dest.Columns))
	for _, column := range c.Dest.Columns {
		destColumns[strings.ToLower(column.Name)] = column
	}
	for _, column := range c.Source.Columns {
		dest, ok := destColumns[strings.ToLower(column.Name)]
		if !ok {
			return &ValidationError{Code: DestColumnMissing, Message: fmt.Sprintf("destination has no column %s", column.Name)}
		}
		if !strings.EqualFold(dest.ColumnType, column.ColumnType) || !strings.EqualFold(dest.CharacterSet, column.CharacterSet) || !strings.EqualFold(dest.Collation, column.Collation) {
			return &ValidationError{Code: DestColumnMismatch, Message: fmt.Sprintf("column %s differs: source %s %s %s, destination %s %s %s",
				column.Name, column.ColumnType, column.CharacterSet, column.Collation, dest.ColumnType, dest.CharacterSet, dest.Collation)}
		}
	}
	if !c.Dest.HasUniqueKey {
		return &ValidationError{Code: DestNoUniqueKey, Message: "destination must have a PRIMARY KEY or UNIQUE KEY"}
	}
	if !c.Server.LocalInfile {
		return &ValidationError{Code: DestLocalInfileDisabled, Message: "destination server must enable local_infile for --bulk-insert"}
	}
	if c.RequireEmpty && !c.DestIsEmpty {
		return &ValidationError{Code: DestNotEmpty, Message: "destination table must be empty when a task takes it over"}
	}
	return nil
}
