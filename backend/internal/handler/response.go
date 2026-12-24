package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/dbre-maestro/maestro/internal/sqlparse"
)

func jsonOK(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func jsonCreated(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(v)
}

func jsonErr(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// jsonErrCode is jsonErr with a stable code the caller can branch on.
func jsonErrCode(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"code": code, "error": msg})
}

func readOnlySQLErrorMessage(err error) string {
	var syntaxErr *sqlparse.SyntaxError
	if errors.As(err, &syntaxErr) {
		return sqlParseErrorMessage(syntaxErr)
	}
	return "only read-only SQL is allowed: " + err.Error()
}

// sqlParseErrorMessage says where the SQL failed to parse (line and column in the editor) without echoing
// the SQL text. The parser may also reject valid SQL it does not support, so that possibility is kept.
func sqlParseErrorMessage(syntaxErr *sqlparse.SyntaxError) string {
	message := "SQL could not be parsed"
	if syntaxErr.StatementSeq > 0 {
		message = fmt.Sprintf("SQL statement %d could not be parsed", syntaxErr.StatementSeq)
	}
	if syntaxErr.Line > 0 {
		message += fmt.Sprintf(" at line %d, column %d", syntaxErr.Line, syntaxErr.Column)
	}
	message += ". Check the SQL there; if it is valid, the platform parser may not support this syntax."
	if syntaxErr.Hint != "" {
		message += " " + syntaxErr.Hint + "."
	}
	return message
}

func bindJSON(r *http.Request, v any) error {
	return json.NewDecoder(r.Body).Decode(v)
}
