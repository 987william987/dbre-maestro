package handler

import (
	"context"
	"errors"
	"net/http"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/sessionmanagement"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
)

// targetErrorKind says what a managed database told us when it refused a request, so the answer can name
// the real problem instead of a server error the caller would keep retrying.
type targetErrorKind int

const (
	// targetErrorOther: anything else, including a database that cannot be reached.
	targetErrorOther targetErrorKind = iota
	// targetErrorNotFound: the database, schema or table does not exist there.
	targetErrorNotFound
	// targetErrorPermission: the platform's account is not allowed to read it.
	targetErrorPermission
	// targetErrorCanceled: the request ended before the database answered (browser gone or deadline).
	targetErrorCanceled
)

func classifyTargetError(err error) targetErrorKind {
	if err == nil {
		return targetErrorOther
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return targetErrorCanceled
	}
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		case 1049, 1051, 1146: // unknown database, unknown table (DROP), table doesn't exist
			return targetErrorNotFound
		case 1044, 1142, 1143: // access denied to database, table, column
			return targetErrorPermission
		}
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "3D000", "3F000", "42P01": // invalid catalog (database), invalid schema, undefined table
			return targetErrorNotFound
		case "42501": // insufficient privilege
			return targetErrorPermission
		}
	}
	return targetErrorOther
}

// errMetadataNotSupported: the connection type has no such metadata (a Redis connection has no table DDL).
var errMetadataNotSupported = errors.New("metadata not supported for this connection type")

// writeMetadataQueryError answers a failed metadata read. A missing database or table is the caller's to fix
// (a stale link, a dropped table), so it is 404 with what to do; a server error would say "try again".
func writeMetadataQueryError(w http.ResponseWriter, operation string, conn *model.DBConnection, database, schema, table string, err error) {
	if errors.Is(err, errMetadataNotSupported) {
		jsonErr(w, http.StatusUnprocessableEntity, "This connection type has no table definitions.")
		return
	}
	switch classifyTargetError(err) {
	case targetErrorNotFound:
		jsonErr(w, http.StatusNotFound, "The database, schema or table does not exist on this connection (it may have been dropped or renamed). Reload the object list and pick it again.")
	case targetErrorPermission:
		jsonErr(w, http.StatusForbidden, "The platform's read-only account for this connection has no access to this database or table. Ask a DBA to grant it, or pick another object.")
	case targetErrorCanceled:
		jsonErr(w, http.StatusRequestTimeout, "The database did not answer in time or the request was cancelled. Try again.")
	default:
		if writeConnectFailure(w, conn, model.DBCredentialRoleReadonly, err) {
			return
		}
		logMetadataQueryError(operation, conn, database, schema, table, err)
		jsonErr(w, http.StatusInternalServerError, metadataTemporaryErrorMessage)
	}
}

// targetRefusal answers an error a managed database returned with a status and a message that name the
// cause, for the callers that otherwise report "bad gateway". ok is false for anything that is not the
// caller's to fix (unreachable database, unknown failure): those keep their own answer.
func targetRefusal(err error) (status int, message string, ok bool) {
	switch classifyTargetError(err) {
	case targetErrorNotFound:
		return http.StatusNotFound, "The database or table does not exist on this connection (it may have been dropped or renamed): " + targetErrorText(err) + ". Pick an existing one and try again.", true
	case targetErrorPermission:
		return http.StatusForbidden, "The platform's account for this connection is not allowed to do this: " + targetErrorText(err) + ". Ask a DBA to grant the privilege, or pick another object.", true
	case targetErrorCanceled:
		return http.StatusRequestTimeout, "The database did not answer in time or the request was cancelled. Try again.", true
	}
	return 0, "", false
}

// targetErrorText is the database's own message without the driver's wrapping.
func targetErrorText(err error) string {
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		return mysqlErr.Message
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Message
	}
	return err.Error()
}

// statementRefusal reports a statement the database could not accept as written (unknown column, syntax,
// wrong value): the caller fixes the input, so the database's message is the answer.
func statementRefusal(err error) (message string, ok bool) {
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		case 1052, 1054, 1064, 1241, 1242, 1267, 1292, 1305, 1525, 1582, 1583, 1584, 3995:
			return mysqlErr.Message, true
		}
	}
	return "", false
}

// sessionSignalRefusal explains a KILL / pg_terminate_backend the database refused: the session is already
// gone (nothing left to do), or the operations account may not end another account's session.
func sessionSignalRefusal(err error) (status int, message string, ended bool, ok bool) {
	const noPrivilege = "The operations account for this connection is not allowed to end this session; it belongs to another account. Ask a DBA to grant CONNECTION_ADMIN (MySQL) or pg_signal_backend (PostgreSQL)."
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		case 1094: // unknown thread id
			return http.StatusConflict, "The session has already ended; nothing was changed. Refresh the list.", true, true
		case 1095, 1227: // not owner of thread, access denied
			return http.StatusForbidden, noPrivilege, false, true
		}
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "42501" {
		return http.StatusForbidden, noPrivilege, false, true
	}
	if errors.Is(err, sessionmanagement.ErrSignalRejected) {
		return http.StatusConflict, "PostgreSQL did not signal the session: it has already ended. Refresh the list.", true, true
	}
	if status, message, ok := targetRefusal(err); ok {
		return status, message, false, true
	}
	return 0, "", false, false
}

// binlogRefusal explains why MySQL would not list or read its binary logs.
func binlogRefusal(err error) (status int, message string, ok bool) {
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		case 1381: // you are not using binary logging
			return http.StatusUnprocessableEntity, "Binary logging is not enabled on this MySQL, so there is nothing to export. Enable log_bin (Aurora: binlog_format in the cluster parameter group) and retry.", true
		case 1227: // access denied; you need the REPLICATION CLIENT privilege
			return http.StatusForbidden, "The binlog / rollback account for this connection cannot read binary logs: " + mysqlErr.Message + ". Ask a DBA to grant REPLICATION CLIENT and REPLICATION SLAVE.", true
		}
	}
	return targetRefusal(err)
}
