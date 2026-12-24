package repository

import (
	"errors"
	"strings"

	mysqlDriver "github.com/go-sql-driver/mysql"
)

// ErrAlreadyExists: the row being created or renamed collides with an existing one. Handlers answer 409 and
// say what collides; without it the collision looked like a server failure.
var ErrAlreadyExists = errors.New("already exists")

// IsDuplicate reports whether err is a collision with an existing row: ErrAlreadyExists from a repository's
// own check, or MySQL's duplicate-key error (1062) from a unique index.
func IsDuplicate(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrAlreadyExists) {
		return true
	}
	var mysqlErr *mysqlDriver.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == 1062
}

// DuplicateKeyName returns the unique index a MySQL duplicate-key error names (for example
// "uq_users_email"), or "" when err is not such an error.
func DuplicateKeyName(err error) string {
	var mysqlErr *mysqlDriver.MySQLError
	if !errors.As(err, &mysqlErr) || mysqlErr.Number != 1062 {
		return ""
	}
	// Duplicate entry 'x' for key 'users.uq_users_email'
	message := mysqlErr.Message
	start := strings.LastIndex(message, "for key '")
	if start < 0 {
		return ""
	}
	key := strings.TrimSuffix(message[start+len("for key '"):], "'")
	if dot := strings.LastIndex(key, "."); dot >= 0 {
		key = key[dot+1:]
	}
	return key
}
