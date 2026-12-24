package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
)

// Production answered 500 "metadata is temporarily unavailable" twelve times in three days for a table
// definition in a database that no longer existed. A 500 tells the user to retry and tells monitoring the
// platform is failing; neither is true. What the database said decides the answer.
func TestMetadataQueryErrorAnswersWithWhatTheDatabaseSaid(t *testing.T) {
	conn := &model.DBConnection{ID: 24, Name: "mainapp", DBType: "mysql"}
	for _, tc := range []struct {
		name   string
		err    error
		status int
		want   string
	}{
		{"mysql unknown database", fmt.Errorf("show create table: %w", &mysql.MySQLError{Number: 1049, Message: "Unknown database 'gone'"}), http.StatusNotFound, "does not exist"},
		{"mysql table doesn't exist", &mysql.MySQLError{Number: 1146, Message: "Table 'a.b' doesn't exist"}, http.StatusNotFound, "does not exist"},
		{"postgres unknown database", &pgconn.PgError{Code: "3D000"}, http.StatusNotFound, "does not exist"},
		{"postgres undefined table", &pgconn.PgError{Code: "42P01"}, http.StatusNotFound, "does not exist"},
		{"mysql no access to table", &mysql.MySQLError{Number: 1142, Message: "SELECT command denied"}, http.StatusForbidden, "no access"},
		{"postgres insufficient privilege", &pgconn.PgError{Code: "42501"}, http.StatusForbidden, "no access"},
		{"deadline", context.DeadlineExceeded, http.StatusRequestTimeout, "Try again"},
		{"redis has no table definition", errMetadataNotSupported, http.StatusUnprocessableEntity, "no table definitions"},
		// A database that cannot be reached is not a platform fault: its own status, naming the connection.
		{"connection refused", errors.New("dial tcp 10.0.0.1:3306: connect: connection refused"), statusTargetUnreachable, "Cannot reach the database of connection"},
		{"wrong password", &mysql.MySQLError{Number: 1045, Message: "Access denied for user 'ro'@'10.0.0.9' (using password: YES)"}, http.StatusUnprocessableEntity, "rejected the platform's read-only account"},
		// Anything the platform cannot explain is still a server error.
		{"mysql server gone", &mysql.MySQLError{Number: 2006, Message: "server has gone away"}, http.StatusInternalServerError, metadataTemporaryErrorMessage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeMetadataQueryError(rec, "definition", conn, "gone", "", "t_user", tc.err)
			if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatalf("status = %d body = %s, want %d containing %q", rec.Code, rec.Body.String(), tc.status, tc.want)
			}
		})
	}
}

// An approved export whose table or column changed afterwards used to answer 500 "query failed". The
// requester needs the database's reason and the next step; only an unexplained failure stays a 500.
func TestExportQueryErrorTellsTheRequesterWhatHappened(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
		want   string
	}{
		{"column dropped since approval", &mysql.MySQLError{Number: 1054, Message: "Unknown column 'phone' in 'field list'"}, http.StatusUnprocessableEntity, "Unknown column 'phone'"},
		{"postgres permission revoked", &pgconn.PgError{Code: "42501", Message: "permission denied for table t"}, http.StatusUnprocessableEntity, "submit a new export"},
		{"export time limit", context.DeadlineExceeded, http.StatusRequestTimeout, "5m0s"},
		{"unexplained", errors.New("invalid connection"), http.StatusInternalServerError, "query failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeExportQueryError(rec, tc.err, 5*time.Minute)
			if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatalf("status = %d body = %q, want %d containing %q", rec.Code, rec.Body.String(), tc.status, tc.want)
			}
		})
	}
}
