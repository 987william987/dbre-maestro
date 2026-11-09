package sqlparse

import (
	"errors"
	"strings"
	"testing"
)

// A generic "invalid statement" left users guessing; the error must point at the editor line and column,
// count the statement up to the error (not every semicolon), and explain the common NOW () mistake.
func TestMySQLSyntaxErrorPointsAtEditorPosition(t *testing.T) {
	sql := "-- seed\nCREATE TABLE t (id INT);\n\nINSERT INTO t VALUES\n  ('初始化', NOW ());\nSELECT 1;"
	_, err := ParseSQL(DialectMySQL, sql)
	var syntaxErr *SyntaxError
	if !errors.As(err, &syntaxErr) {
		t.Fatalf("err = %v, want SyntaxError", err)
	}
	// Line 5 is "  ('初始化', NOW ());": "(" after NOW is character 15 even though Chinese takes 3 bytes each.
	if syntaxErr.Line != 5 || syntaxErr.Column != 15 || syntaxErr.StatementSeq != 2 {
		t.Fatalf("position = line %d column %d statement %d, want line 5 column 15 statement 2", syntaxErr.Line, syntaxErr.Column, syntaxErr.StatementSeq)
	}
	message := err.Error()
	for _, want := range []string{"Line 5, column 15 (statement 2)", `near "());"`, `Remove the space between NOW and "("`} {
		if !strings.Contains(message, want) {
			t.Fatalf("message %q does not contain %q", message, want)
		}
	}
}

func TestMySQLSyntaxErrorWithoutFunctionSpaceHasNoHint(t *testing.T) {
	_, err := ParseSQL(DialectMySQL, "SELECT * FORM users WHERE id = 1 AND name = 'a very long value that keeps going'")
	var syntaxErr *SyntaxError
	if !errors.As(err, &syntaxErr) || syntaxErr.Line != 1 || syntaxErr.Hint != "" {
		t.Fatalf("err = %#v", err)
	}
	if !strings.HasSuffix(syntaxErr.Near, "…") {
		t.Fatalf("near = %q, want truncated", syntaxErr.Near)
	}
}

// TiDB counts the preceding newline in columns after the first line only; the first line must not shift.
func TestMySQLSyntaxErrorColumnOnFirstLine(t *testing.T) {
	_, err := ParseSQL(DialectMySQL, "SELECT NOW ()")
	var syntaxErr *SyntaxError
	if !errors.As(err, &syntaxErr) || syntaxErr.Line != 1 || syntaxErr.Column != 12 || syntaxErr.Near != "()" {
		t.Fatalf("err = %#v, want line 1 column 12 near ()", err)
	}
}
