package handler

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
)

// Three different things used to look the same to the user ("unavailable", or a raw dial error):
// the database is down (wait, or fix the instance), the platform's account is refused (a DBA must fix the
// connection settings), and everything else. The first two must be told apart, and neither is a 5xx.
func TestClassifyConnectFailure(t *testing.T) {
	dial := &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	for name, test := range map[string]struct {
		err  error
		want connectFailureKind
	}{
		"connection refused":          {fmt.Errorf("ping readonly schema connection: %w", dial), connectFailureUnreachable},
		"host name does not resolve":  {&net.DNSError{Err: "no such host", Name: "db.invalid", IsNotFound: true}, connectFailureUnreachable},
		"dial timed out":              {&net.OpError{Op: "dial", Net: "tcp", Err: context.DeadlineExceeded}, connectFailureUnreachable},
		"connection dropped":          {io.ErrUnexpectedEOF, connectFailureUnreachable},
		"driver bad connection":       {driver.ErrBadConn, connectFailureUnreachable},
		"mysql invalid connection":    {mysql.ErrInvalidConn, connectFailureUnreachable},
		"refused, as text only":       {errors.New("dial tcp 10.0.0.1:3306: connect: connection refused"), connectFailureUnreachable},
		"mysql wrong password":        {&mysql.MySQLError{Number: 1045, Message: "Access denied for user 'ro'@'10.0.0.9' (using password: YES)"}, connectFailureRejected},
		"mysql host not allowed":      {&mysql.MySQLError{Number: 1130, Message: "Host '10.0.0.9' is not allowed to connect to this MySQL server"}, connectFailureRejected},
		"mysql account locked":        {&mysql.MySQLError{Number: 3118, Message: "Access denied for user 'ro'@'%'. Account is locked."}, connectFailureRejected},
		"postgres wrong password":     {&pgconn.PgError{Code: "28P01", Message: `password authentication failed for user "ro"`}, connectFailureRejected},
		"postgres pg_hba":             {&pgconn.PgError{Code: "28000", Message: `no pg_hba.conf entry for host "10.0.0.9"`}, connectFailureRejected},
		"redis wrong password":        {errors.New("WRONGPASS invalid username-password pair or user is disabled."), connectFailureRejected},
		"tls certificate not trusted": {errors.New("dial tcp 10.0.0.1:3306: tls: failed to verify certificate: x509: certificate signed by unknown authority"), connectFailureRejected},
		"server without tls":          {errors.New("TLS requested but server does not support TLS"), connectFailureRejected},
		"the caller's own deadline":   {context.DeadlineExceeded, connectFailureNone},
		"the caller went away":        {context.Canceled, connectFailureNone},
		"a statement the db refused":  {&mysql.MySQLError{Number: 1064, Message: "You have an error in your SQL syntax"}, connectFailureNone},
		"a missing table":             {&pgconn.PgError{Code: "42P01", Message: `relation "t" does not exist`}, connectFailureNone},
		"something else":              {errors.New("unexpected MySQL binlog columns"), connectFailureNone},
	} {
		if got := classifyConnectFailure(test.err); got != test.want {
			t.Errorf("%s: got kind %d, want %d", name, got, test.want)
		}
	}
}

func TestConnectFailureMessageNamesTheConnectionAndNextStepWithoutTheAddress(t *testing.T) {
	conn := &model.DBConnection{ID: 7, Name: "orders-prod", DBType: "mysql"}

	status, code, message, ok := connectFailure(conn, model.DBCredentialRoleReadonly, errors.New("dial tcp 10.20.30.40:3306: connect: connection refused"))
	if !ok || status != http.StatusFailedDependency || code != codeTargetUnreachable {
		t.Fatalf("unreachable: ok=%v status=%d code=%q", ok, status, code)
	}
	for _, want := range []string{`connection "orders-prod"`, "refused the connection", "try again shortly", "ask a DBA"} {
		if !strings.Contains(message, want) {
			t.Errorf("unreachable message lacks %q: %s", want, message)
		}
	}
	if strings.Contains(message, "10.20.30.40") || strings.Contains(message, "dial tcp") {
		t.Errorf("unreachable message leaks the dialled address: %s", message)
	}
	// 5xx would read as a platform fault, and 502/503/504 make the frontend say the service is down.
	if status >= 500 {
		t.Errorf("an unreachable target must not be a 5xx, got %d", status)
	}

	status, code, message, ok = connectFailure(conn, model.DBCredentialRoleRollback, fmt.Errorf("ping: %w", &mysql.MySQLError{Number: 1045, Message: "Access denied for user 'bl'@'10.0.0.9' (using password: YES)"}))
	if !ok || status != http.StatusUnprocessableEntity || code != codeTargetAccountRefused {
		t.Fatalf("rejected: ok=%v status=%d code=%q", ok, status, code)
	}
	for _, want := range []string{`connection "orders-prod"`, "binlog / rollback account", "Access denied for user 'bl'", "Database Connections page", "not recover by retrying"} {
		if !strings.Contains(message, want) {
			t.Errorf("rejected message lacks %q: %s", want, message)
		}
	}

	if _, _, _, ok := connectFailure(conn, "", &mysql.MySQLError{Number: 1146, Message: "Table 'a.b' doesn't exist"}); ok {
		t.Error("a missing table was reported as a connection failure")
	}
}

// The SQL editor used to answer "query failed: dial tcp …" with 422, as if the SQL were wrong.
func TestWriteQueryExecutionErrorSeparatesTheConnectionFromTheSQL(t *testing.T) {
	conn := &model.DBConnection{ID: 7, Name: "orders-prod"}
	for name, test := range map[string]struct {
		err    error
		status int
		code   string
	}{
		"database down":  {&net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}, http.StatusFailedDependency, codeTargetUnreachable},
		"wrong password": {&mysql.MySQLError{Number: 1045, Message: "Access denied"}, http.StatusUnprocessableEntity, codeTargetAccountRefused},
		"bad SQL":        {&mysql.MySQLError{Number: 1054, Message: "Unknown column 'x' in 'field list'"}, http.StatusUnprocessableEntity, ""},
	} {
		rec := httptest.NewRecorder()
		writeQueryExecutionError(rec, conn, model.DBCredentialRoleReadonly, test.err, "query", defaultQueryTimeout)
		var body map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != test.status || body["code"] != test.code {
			t.Errorf("%s: status=%d code=%q body=%s", name, rec.Code, body["code"], rec.Body.String())
		}
	}
}

// The stored test result is what a DBA reads to fix a connection: it must say which of the two it is.
func TestConnectionTestErrorSaysWhyItFailed(t *testing.T) {
	for name, test := range map[string]struct {
		err  error
		want string
	}{
		"down":           {errors.New("dial tcp 10.0.0.1:3306: connect: connection refused"), "cannot reach the database: it refused the connection"},
		"wrong password": {&mysql.MySQLError{Number: 1045, Message: "Access denied for user 'ro'@'10.0.0.9' (using password: YES)"}, "the database rejected this account: Access denied for user 'ro'"},
		"no answer":      {context.DeadlineExceeded, "did not answer in time"},
		"not configured": {errors.New("credential role rollback not configured for connection 3"), "credential is not configured"},
		"unknown":        {errors.New("boom"), "connection test failed"},
	} {
		got := sanitizeConnectionTestError(test.err)
		if !strings.Contains(got, test.want) || strings.Contains(got, "10.0.0.1") {
			t.Errorf("%s: got %q, want it to contain %q", name, got, test.want)
		}
	}
}

// Binlog export: a refused account is a connection problem, not a missing replication privilege.
func TestBinlogTargetErrorDoesNotBlameReplicationPrivilegesForAWrongPassword(t *testing.T) {
	rec := httptest.NewRecorder()
	writeBinlogTargetError(rec, &model.DBConnection{Name: "orders-prod"}, &mysql.MySQLError{Number: 1045, Message: "Access denied for user 'bl'@'10.0.0.9' (using password: YES)"}, "list MySQL binlogs failed")
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), codeTargetAccountRefused) || strings.Contains(rec.Body.String(), "REPLICATION") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	writeBinlogTargetError(rec, nil, errors.New("unexpected MySQL binlog columns"), "list MySQL binlogs failed")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("an unexplained failure should stay a server error, got %d", rec.Code)
	}
}
