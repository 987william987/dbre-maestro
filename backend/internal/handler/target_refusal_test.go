package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/dbre-maestro/maestro/internal/sessionmanagement"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
)

// A managed database that says "no such table" or "access denied" is answering the caller's request, not
// failing: these must not be reported as a gateway error, and the message must carry the database's reason.
func TestTargetRefusalNamesWhatTheDatabaseSaid(t *testing.T) {
	for name, test := range map[string]struct {
		err    error
		status int
		want   string
	}{
		"missing table":      {fmt.Errorf("show create: %w", &mysql.MySQLError{Number: 1146, Message: "Table 'app.gone' doesn't exist"}), http.StatusNotFound, "Table 'app.gone' doesn't exist"},
		"missing database":   {&mysql.MySQLError{Number: 1049, Message: "Unknown database 'gone'"}, http.StatusNotFound, "Unknown database 'gone'"},
		"no table privilege": {&mysql.MySQLError{Number: 1142, Message: "SELECT command denied to user 'ro'"}, http.StatusForbidden, "SELECT command denied"},
		"postgres privilege": {&pgconn.PgError{Code: "42501", Message: "permission denied for table t"}, http.StatusForbidden, "permission denied for table t"},
		"cancelled":          {context.Canceled, http.StatusRequestTimeout, "cancelled"},
	} {
		status, message, ok := targetRefusal(test.err)
		if !ok || status != test.status || !strings.Contains(message, test.want) {
			t.Errorf("%s: got ok=%v status=%d message=%q", name, ok, status, message)
		}
	}
	// A database that cannot be reached is not the caller's to fix; the caller keeps its own 5xx.
	if _, _, ok := targetRefusal(errors.New("dial tcp: connection refused")); ok {
		t.Error("an unreachable database was reported as a refusal")
	}
}

func TestStatementRefusalOnlyCoversInputTheCallerCanFix(t *testing.T) {
	if message, ok := statementRefusal(fmt.Errorf("count: %w", &mysql.MySQLError{Number: 1054, Message: "Unknown column 'nope' in 'where clause'"})); !ok || !strings.Contains(message, "Unknown column 'nope'") {
		t.Errorf("unknown column: ok=%v message=%q", ok, message)
	}
	// "Too many connections" is the server's state, not a mistake in the WHERE clause.
	if _, ok := statementRefusal(&mysql.MySQLError{Number: 1040, Message: "Too many connections"}); ok {
		t.Error("a server-state error was reported as a rejected statement")
	}
}

// Ending a session that has just ended on its own changed nothing and needs no retry (409); a session the
// operations account may not end needs a grant (403). Neither is a gateway failure.
func TestSessionSignalRefusal(t *testing.T) {
	for name, test := range map[string]struct {
		err    error
		status int
		ended  bool
	}{
		"mysql thread gone":      {&mysql.MySQLError{Number: 1094, Message: "Unknown thread id: 42"}, http.StatusConflict, true},
		"mysql not owner":        {&mysql.MySQLError{Number: 1095, Message: "You are not owner of thread 42"}, http.StatusForbidden, false},
		"postgres backend gone":  {sessionmanagement.ErrSignalRejected, http.StatusConflict, true},
		"postgres no permission": {&pgconn.PgError{Code: "42501", Message: "must be a member of the role whose process is being terminated"}, http.StatusForbidden, false},
	} {
		status, message, ended, ok := sessionSignalRefusal(test.err)
		if !ok || status != test.status || ended != test.ended || message == "" {
			t.Errorf("%s: got ok=%v status=%d ended=%v message=%q", name, ok, status, ended, message)
		}
	}
	if _, _, _, ok := sessionSignalRefusal(errors.New("invalid connection")); ok {
		t.Error("a broken connection was reported as a refusal")
	}
}

func TestBinlogRefusalExplainsDisabledBinlogAndMissingPrivilege(t *testing.T) {
	status, message, ok := binlogRefusal(&mysql.MySQLError{Number: 1381, Message: "You are not using binary logging"})
	if !ok || status != http.StatusUnprocessableEntity || !strings.Contains(message, "not enabled") {
		t.Errorf("binlog off: ok=%v status=%d message=%q", ok, status, message)
	}
	status, message, ok = binlogRefusal(&mysql.MySQLError{Number: 1227, Message: "Access denied; you need (at least one of) the SUPER, REPLICATION CLIENT privilege(s) for this operation"})
	if !ok || status != http.StatusForbidden || !strings.Contains(message, "REPLICATION CLIENT") {
		t.Errorf("no privilege: ok=%v status=%d message=%q", ok, status, message)
	}
}
