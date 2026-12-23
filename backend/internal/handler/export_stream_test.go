package handler

import (
	"context"
	"errors"
	"reflect"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/model"
)

// An export of any size must not be held in memory: with a row sink the rows go to the sink one by one and
// the returned result carries none. The values are the ones a collected result would hold, so the file an
// export writes stays the same.
func TestQueryWithRowSinkHandsRowsOverInsteadOfCollectingThem(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	mock.ExpectExec("SET SESSION max_execution_time = 25000").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT 1").WillReturnRows(sqlmock.NewRows([]string{"x"}).AddRow(1))
	mock.ExpectQuery("SELECT id, name FROM t").
		WillReturnRows(sqlmock.NewRows([]string{"t.id", "name"}).AddRow(1, "a").AddRow(2, nil))

	var header []string
	var rows [][]any
	headerCalls := 0
	sink := &queryRowSink{
		Header: func(columns []string) error { headerCalls++; header = columns; return nil },
		Row:    func(values []any) error { rows = append(rows, values); return nil },
	}
	// Only the last statement's result is the export; the one before it must not reach the sink.
	result, err := executeSQLQuery(context.Background(), &model.DBConnection{DBType: "mysql"}, db,
		"SELECT 1; SELECT id, name FROM t", queryExecutionContext{}, defaultSQLEditorTimeoutSettings(), sqlQueryExecutionOptions{RowSink: sink})
	if err != nil {
		t.Fatalf("executeSQLQuery() error = %v", err)
	}
	if headerCalls != 1 || !reflect.DeepEqual(header, []string{"id", "name"}) {
		t.Fatalf("header calls = %d, header = %v", headerCalls, header)
	}
	if len(rows) != 2 || rows[1][1] != nil {
		t.Fatalf("rows = %v", rows)
	}
	if len(result.Rows) != 0 {
		t.Fatalf("result kept %d rows in memory", len(result.Rows))
	}
	if got := exportCSVRecord(rows[1]); !reflect.DeepEqual(got, []string{"2", ""}) {
		t.Fatalf("csv record = %v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// An empty result still produces a file with its header line.
func TestQueryWithRowSinkSendsTheHeaderForAnEmptyResult(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	mock.ExpectExec("SET SESSION max_execution_time = 25000").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT id FROM t").WillReturnRows(sqlmock.NewRows([]string{"id"}))

	headerCalls, rowCalls := 0, 0
	sink := &queryRowSink{Header: func([]string) error { headerCalls++; return nil }, Row: func([]any) error { rowCalls++; return nil }}
	if _, err := executeSQLQuery(context.Background(), &model.DBConnection{DBType: "mysql"}, db, "SELECT id FROM t",
		queryExecutionContext{}, defaultSQLEditorTimeoutSettings(), sqlQueryExecutionOptions{RowSink: sink}); err != nil {
		t.Fatalf("executeSQLQuery() error = %v", err)
	}
	if headerCalls != 1 || rowCalls != 0 {
		t.Fatalf("header calls = %d, row calls = %d", headerCalls, rowCalls)
	}
}

// When the download can no longer be written (the browser went away), reading from the database stops with
// that error instead of running the query to its end.
func TestQueryWithRowSinkStopsWhenTheSinkFails(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	mock.ExpectExec("SET SESSION max_execution_time = 25000").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT id FROM t").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1).AddRow(2).AddRow(3))

	gone := errors.New("client gone")
	rowCalls := 0
	sink := &queryRowSink{Header: func([]string) error { return nil }, Row: func([]any) error { rowCalls++; return gone }}
	_, err = executeSQLQuery(context.Background(), &model.DBConnection{DBType: "mysql"}, db, "SELECT id FROM t",
		queryExecutionContext{}, defaultSQLEditorTimeoutSettings(), sqlQueryExecutionOptions{RowSink: sink})
	if !errors.Is(err, gone) || rowCalls != 1 {
		t.Fatalf("err = %v, row calls = %d; want the sink error after one row", err, rowCalls)
	}
}

// Exports share the query pool with the SQL Editor and load the target database, so only a fixed number may
// run per connection; another connection is not affected, and a finished export frees its slot.
func TestExportSlotsLimitConcurrentExportsPerConnection(t *testing.T) {
	slots := newExportSlots(2)
	if !slots.acquire(1) || !slots.acquire(1) {
		t.Fatal("the first two exports on a connection must be allowed")
	}
	if slots.acquire(1) {
		t.Fatal("a third export on the same connection must be refused")
	}
	if !slots.acquire(2) {
		t.Fatal("another connection has its own limit")
	}
	slots.release(1)
	if !slots.acquire(1) {
		t.Fatal("a finished export must free its slot")
	}
	slots.release(1)
	slots.release(1)
	slots.release(2)
	if len(slots.active) != 0 {
		t.Fatalf("slots left behind: %v", slots.active)
	}
}
