package sqlreview

import (
	"errors"

	"github.com/dbre-maestro/maestro/internal/model"
)

// Issue is one rule finding; see model.ReviewIssue.
type Issue = model.ReviewIssue

func newIssue(code, text string, params map[string]any) Issue {
	return Issue{Code: code, Params: params, Text: text}
}

// issueError carries an Issue through the checks that report by returning an error.
type issueError struct{ issue Issue }

func (e *issueError) Error() string { return e.issue.Text }

func issueErr(code, text string, params map[string]any) error {
	return &issueError{issue: newIssue(code, text, params)}
}

// IssueFromError returns the issue an error carries, or an untranslated plain issue for other errors.
func IssueFromError(err error) Issue {
	var carried *issueError
	if errors.As(err, &carried) {
		return carried.issue
	}
	return Issue{Text: err.Error()}
}
