package handler

import (
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// A JSON object used to reach the SQL Editor and the export file as "map[k:1]", an array as "[1 2 3]" and a
// range as "{1 10 i e true}": the Go value pgx decoded, printed. None of it can be read back as data. These
// types are requested as text and shown exactly as PostgreSQL wrote them.
func TestPostgresCellsKeepTheServerTextForJSONArraysAndRanges(t *testing.T) {
	rows := &fakePGXRows{
		fields: []pgconn.FieldDescription{
			{Name: "doc", DataTypeOID: pgtype.JSONBOID, Format: pgx.TextFormatCode},
			{Name: "tags", DataTypeOID: pgtype.TextArrayOID, Format: pgx.TextFormatCode},
			{Name: "span", DataTypeOID: pgtype.Int4rangeOID, Format: pgx.TextFormatCode},
			{Name: "missing", DataTypeOID: pgtype.JSONBOID, Format: pgx.TextFormatCode},
			{Name: "id", DataTypeOID: pgtype.Int4OID, Format: pgx.BinaryFormatCode},
		},
		values: [][]any{{map[string]any{"k": float64(1)}, []any{"a", "b c"}, "decoded range", nil, int32(7)}},
		raw:    [][][]byte{{[]byte(`{"k": 1}`), []byte(`{a,"b c"}`), []byte(`[1,10)`), nil, {0, 0, 0, 7}}},
	}
	rows.Next()
	got, err := postgresRowCells(rows, rows.fields)
	if err != nil {
		t.Fatalf("postgresRowCells() error = %v", err)
	}
	want := []any{`{"k": 1}`, `{a,"b c"}`, `[1,10)`, nil, "7"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("cells = %#v, want %#v", got, want)
	}
}

// Asking for some types as text must not change how the others arrive: pgx requests text for every type a
// by-OID list leaves out, and a timestamp decoded from text carries a different time zone than before.
func TestPostgresResultFormatsOnlyChangeTheListedTypes(t *testing.T) {
	for _, oid := range []uint32{pgtype.JSONOID, pgtype.JSONBOID, pgtype.UUIDOID, pgtype.Int4ArrayOID, pgtype.TextArrayOID, pgtype.TstzrangeOID} {
		if postgresResultFormats[oid] != pgx.TextFormatCode {
			t.Errorf("OID %d is not requested as text", oid)
		}
	}
	defaults := pgtype.NewMap()
	for _, oid := range []uint32{pgtype.TimestamptzOID, pgtype.TimestampOID, pgtype.DateOID, pgtype.Int8OID, pgtype.NumericOID, pgtype.ByteaOID, pgtype.BoolOID, pgtype.TextOID, pgtype.Float8OID} {
		if postgresResultFormats[oid] != defaults.FormatCodeForOID(oid) {
			t.Errorf("OID %d format changed from the pgx default", oid)
		}
	}
}

// A uuid that still arrives in binary (16 bytes) is written the usual way, not as a list of numbers.
func TestQueryResultCellValueFormatsABinaryUUID(t *testing.T) {
	value := [16]byte{0xa1, 0xb2, 0xc3, 0xd4, 0xe5, 0xf6, 0x47, 0x89, 0x8a, 0xbc, 0xde, 0xf0, 0x12, 0x34, 0x56, 0x78}
	if got := queryResultCellValue(value); got != "a1b2c3d4-e5f6-4789-8abc-def012345678" {
		t.Fatalf("uuid = %v", got)
	}
}
