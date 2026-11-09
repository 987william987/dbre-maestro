package sqlparse

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// SyntaxError reports where SQL failed to parse. Line and Column are 1-based positions in the submitted
// text (Column counts characters, so they match what the editor shows); zero when the parser gave none.
type SyntaxError struct {
	StatementSeq int
	Message      string
	Line         int
	Column       int
	Near         string
	Hint         string
}

func (e *SyntaxError) Error() string {
	if e == nil {
		return ""
	}
	if e.Line > 0 {
		message := fmt.Sprintf("Line %d, column %d (statement %d): syntax error near %q", e.Line, e.Column, e.StatementSeq, e.Near)
		if e.Hint != "" {
			message += ". " + e.Hint
		}
		return message
	}
	if e.StatementSeq > 0 {
		return fmt.Sprintf("statement %d: %s", e.StatementSeq, e.Message)
	}
	return e.Message
}

var tidbErrorPosition = regexp.MustCompile(`line (\d+) column (\d+) near`)

// MySQL reads these built-ins as calls to stored functions when a space separates the name from "(".
// https://dev.mysql.com/doc/refman/8.0/en/function-resolution.html
var mysqlSpaceSensitiveFunction = regexp.MustCompile(`(?i)\b(ADDDATE|BIT_AND|BIT_OR|BIT_XOR|CAST|COUNT|CURDATE|CURTIME|DATE_ADD|DATE_SUB|EXTRACT|GROUP_CONCAT|MAX|MID|MIN|NOW|POSITION|SESSION_USER|STD|STDDEV|STDDEV_POP|STDDEV_SAMP|SUBDATE|SUBSTR|SUBSTRING|SUM|SYSDATE|SYSTEM_USER|TRIM|VARIANCE|VAR_POP|VAR_SAMP)\s+$`)

const syntaxErrorNearLimit = 30

// newMySQLSyntaxError locates a TiDB parser error in sql. TiDB reports the line and a 1-based byte column;
// the column is converted to characters and the statement number is counted up to the error position.
func newMySQLSyntaxError(sql string, err error) *SyntaxError {
	syntaxErr := &SyntaxError{StatementSeq: estimateStatementSeq(sql), Message: err.Error()}
	match := tidbErrorPosition.FindStringSubmatch(err.Error())
	if match == nil {
		return syntaxErr
	}
	line, _ := strconv.Atoi(match[1])
	byteColumn, _ := strconv.Atoi(match[2])
	lines := strings.Split(sql, "\n")
	if line < 1 || line > len(lines) || byteColumn < 1 {
		return syntaxErr
	}
	text := lines[line-1]
	// After the first line TiDB's column also counts the preceding newline.
	if line > 1 {
		byteColumn--
	}
	offset := min(max(byteColumn-1, 0), len(text))
	before, after := text[:offset], text[offset:]
	near := strings.TrimRight(after, "\r")
	if utf8.RuneCountInString(near) > syntaxErrorNearLimit {
		near = string([]rune(near)[:syntaxErrorNearLimit]) + "…"
	}
	lineStart := 0
	for _, previous := range lines[:line-1] {
		lineStart += len(previous) + 1
	}
	syntaxErr.Line = line
	syntaxErr.Column = utf8.RuneCountInString(before) + 1
	syntaxErr.Near = near
	syntaxErr.StatementSeq = estimateStatementSeq(sql[:lineStart+offset])
	if name := mysqlSpaceSensitiveFunction.FindStringSubmatch(before); name != nil && strings.HasPrefix(after, "(") {
		function := strings.ToUpper(name[1])
		syntaxErr.Hint = fmt.Sprintf("Remove the space between %s and \"(\": MySQL reads \"%s (\" as a call to a stored function named %s", function, function, function)
	}
	return syntaxErr
}
