package handler

import (
	"context"
	"database/sql/driver"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"syscall"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
)

// statusTargetUnreachable answers a request that failed only because the managed database could not be
// reached. It is not a 5xx: the platform is healthy, and 502/503/504 are what the ingress returns when the
// platform itself is down (the frontend shows "service temporarily unavailable" for those, and 5xx alerts
// mean a platform fault). 424 keeps "the target database is down" countable on its own.
const statusTargetUnreachable = http.StatusFailedDependency

const (
	codeTargetUnreachable    = "target_unreachable"
	codeTargetAccountRefused = "target_account_rejected"
)

type connectFailureKind int

const (
	// connectFailureNone: not a connection problem (or one the caller already answers: cancelled, timed out).
	connectFailureNone connectFailureKind = iota
	// connectFailureUnreachable: nothing answered — refused, dropped, no route, host name not resolved.
	// Waiting or fixing the instance / network helps; editing the request does not.
	connectFailureUnreachable
	// connectFailureRejected: the database answered and turned the platform's account or TLS settings away.
	// It stays broken until a DBA fixes the connection settings.
	connectFailureRejected
)

func classifyConnectFailure(err error) connectFailureKind {
	if err == nil || errors.Is(err, context.Canceled) {
		return connectFailureNone
	}
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		// access denied, host not allowed, host blocked, auth plugin denied, account locked, password expired
		case 1045, 1130, 1129, 1698, 3118, 1820, 1862:
			return connectFailureRejected
		}
		return connectFailureNone
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		if strings.HasPrefix(pgErr.Code, "28") { // invalid authorization specification, invalid password
			return connectFailureRejected
		}
		return connectFailureNone
	}
	text := strings.ToLower(err.Error())
	for _, marker := range []string{"wrongpass", "noauth", "invalid username-password", "x509:", "tls:", "does not support tls", "ssl is not enabled", "does not support ssl"} {
		if strings.Contains(text, marker) {
			return connectFailureRejected
		}
	}
	var dnsErr *net.DNSError
	var opErr *net.OpError
	if errors.As(err, &dnsErr) || errors.As(err, &opErr) {
		return connectFailureUnreachable
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return connectFailureNone
	}
	for _, target := range []error{syscall.ECONNREFUSED, syscall.ECONNRESET, syscall.EPIPE, syscall.EHOSTUNREACH, syscall.ENETUNREACH, io.EOF, io.ErrUnexpectedEOF, driver.ErrBadConn, mysql.ErrInvalidConn} {
		if errors.Is(err, target) {
			return connectFailureUnreachable
		}
	}
	for _, marker := range []string{"connection refused", "no such host", "i/o timeout", "connection reset", "broken pipe", "unexpected eof", "invalid connection", "bad connection", "network is unreachable", "no route to host"} {
		if strings.Contains(text, marker) {
			return connectFailureUnreachable
		}
	}
	return connectFailureNone
}

// connectFailure answers an error from opening or using a managed database connection when the cause is the
// connection itself. The message names the connection and what to do; the raw error (addresses included)
// goes to the log only. ok is false for every other error.
func connectFailure(conn *model.DBConnection, role string, err error) (status int, code, message string, ok bool) {
	kind := classifyConnectFailure(err)
	if kind == connectFailureNone {
		return 0, "", "", false
	}
	name, id := "this connection", uint64(0)
	if conn != nil {
		name, id = `connection "`+conn.Name+`"`, conn.ID
	}
	slog.Warn("target database connection failed", "connection_id", id, "role", role, "rejected", kind == connectFailureRejected, "err", err)
	if kind == connectFailureRejected {
		return http.StatusUnprocessableEntity, codeTargetAccountRefused,
			"The database of " + name + " rejected the platform's " + credentialRoleLabel(role) + " account: " + connectRefusalText(err) +
				". This will not recover by retrying; ask a DBA to update the account or TLS settings on the Database Connections page.", true
	}
	return statusTargetUnreachable, codeTargetUnreachable,
		"Cannot reach the database of " + name + ": " + unreachableCause(err) +
			". The database or the network may be down; try again shortly. If it keeps failing, ask a DBA to check the instance and the host and port in the connection settings.", true
}

// connectFailureText is connectFailure for callers that report the problem as text in a larger result
// (a review item, a connection test) rather than as the HTTP answer.
func connectFailureText(conn *model.DBConnection, role string, err error) (string, bool) {
	_, _, message, ok := connectFailure(conn, role, err)
	return message, ok
}

func credentialRoleLabel(role string) string {
	switch role {
	case model.DBCredentialRoleReadwrite:
		return "read-write"
	case model.DBCredentialRoleOperations:
		return "operations"
	case model.DBCredentialRoleRollback:
		return "binlog / rollback"
	case model.DBCredentialRoleReadonly, "":
		return "read-only"
	}
	return role
}

func unreachableCause(err error) string {
	text := strings.ToLower(err.Error())
	var dnsErr *net.DNSError
	switch {
	case errors.As(err, &dnsErr) || strings.Contains(text, "no such host"):
		return "the host name did not resolve (check the host in the connection settings)"
	case errors.Is(err, syscall.ECONNREFUSED) || strings.Contains(text, "connection refused"):
		return "it refused the connection"
	case strings.Contains(text, "i/o timeout") || strings.Contains(text, "deadline exceeded"):
		return "it did not answer in time"
	case strings.Contains(text, "no route to host") || strings.Contains(text, "network is unreachable"):
		return "there is no network route to it"
	}
	return "the connection was dropped"
}

// connectRefusalText is what the database said, without the driver's wrapping or the dialled address.
func connectRefusalText(err error) string {
	var mysqlErr *mysql.MySQLError
	var pgErr *pgconn.PgError
	if errors.As(err, &mysqlErr) || errors.As(err, &pgErr) {
		return targetErrorText(err)
	}
	text := err.Error()
	for _, marker := range []string{"x509:", "tls:", "WRONGPASS", "NOAUTH"} {
		if index := strings.Index(text, marker); index >= 0 {
			return strings.TrimSpace(text[index:])
		}
	}
	if index := strings.LastIndex(text, ": "); index >= 0 {
		return strings.TrimSpace(text[index+2:])
	}
	return text
}

// connectFailureBrief is the short form for results that list one line per account (the connection test).
func connectFailureBrief(err error) (string, bool) {
	switch classifyConnectFailure(err) {
	case connectFailureRejected:
		return "the database rejected this account: " + connectRefusalText(err), true
	case connectFailureUnreachable:
		return "cannot reach the database: " + unreachableCause(err), true
	}
	return "", false
}

// writeConnectFailure answers with connectFailure when it applies; the caller falls back otherwise.
func writeConnectFailure(w http.ResponseWriter, conn *model.DBConnection, role string, err error) bool {
	status, code, message, ok := connectFailure(conn, role, err)
	if ok {
		jsonErrCode(w, status, code, message)
	}
	return ok
}
