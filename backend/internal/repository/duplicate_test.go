package repository

import (
	"errors"
	"fmt"
	"testing"

	mysqlDriver "github.com/go-sql-driver/mysql"
)

// A name that is already taken must reach the handler as a collision, whether a repository checked for it
// itself or the unique index refused the row, so the user is told which name to change instead of seeing a
// server error.
func TestIsDuplicateRecognisesBothKindsOfCollision(t *testing.T) {
	indexErr := fmt.Errorf("create db_connection: %w", &mysqlDriver.MySQLError{Number: 1062, Message: "Duplicate entry 'alice@example.com' for key 'users.uq_users_email'"})
	if !IsDuplicate(indexErr) || !IsDuplicate(fmt.Errorf("masking rule: %w", ErrAlreadyExists)) {
		t.Fatal("a duplicate-key error and ErrAlreadyExists must both count as a collision")
	}
	if IsDuplicate(nil) || IsDuplicate(errors.New("connection refused")) || IsDuplicate(&mysqlDriver.MySQLError{Number: 1205}) {
		t.Fatal("other errors must not count as a collision")
	}
	if got := DuplicateKeyName(indexErr); got != "uq_users_email" {
		t.Fatalf("DuplicateKeyName = %q, want uq_users_email", got)
	}
	if got := DuplicateKeyName(&mysqlDriver.MySQLError{Number: 1062, Message: "Duplicate entry 'a' for key 'uq_conn_name'"}); got != "uq_conn_name" {
		t.Fatalf("DuplicateKeyName without a table prefix = %q", got)
	}
	if got := DuplicateKeyName(errors.New("x")); got != "" {
		t.Fatalf("DuplicateKeyName of another error = %q", got)
	}
}
