package handler

import (
	"context"
	"errors"
	"net/http"

	"github.com/dbre-maestro/maestro/internal/model"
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
		logMetadataQueryError(operation, conn, database, schema, table, err)
		jsonErr(w, http.StatusInternalServerError, metadataTemporaryErrorMessage)
	}
}
