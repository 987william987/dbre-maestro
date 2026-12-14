package sqlpolicy

import (
	"fmt"
	"strings"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/sqlparse"
)

type ErrTicketStatementKind struct {
	StatementSeq int
	Kind         sqlparse.StatementKind
	TicketType   model.TicketType
	// Statement names the statement in the message, e.g. "DROP DATABASE".
	Statement string
	// Hint says what the statement is and what to do instead; a refusal must not leave the submitter guessing.
	Hint string
}

func (e *ErrTicketStatementKind) Error() string {
	var message string
	if e.Statement == "" {
		// A DML ticket made only of SET statements: nothing in it changes data.
		message = fmt.Sprintf("A %s ticket needs at least one INSERT, UPDATE, DELETE or MERGE statement; SET statements alone change nothing.", ticketTypeLabel(e.TicketType))
	} else {
		message = fmt.Sprintf("Statement %d (%s) cannot be submitted in a %s ticket.", e.StatementSeq, e.Statement, ticketTypeLabel(e.TicketType))
	}
	if e.Hint != "" {
		message += " " + e.Hint
	}
	return message
}

// ErrTicketStatementKinds lists every refused statement, so the review marks each one instead of only the
// first and showing the rest as passed.
type ErrTicketStatementKinds struct {
	Refusals []*ErrTicketStatementKind
}

func (e *ErrTicketStatementKinds) Error() string {
	messages := make([]string, 0, len(e.Refusals))
	for _, refusal := range e.Refusals {
		messages = append(messages, refusal.Error())
	}
	return strings.Join(messages, "\n")
}

// BySeq returns the refusal of each statement number.
func (e *ErrTicketStatementKinds) BySeq() map[int]*ErrTicketStatementKind {
	bySeq := make(map[int]*ErrTicketStatementKind, len(e.Refusals))
	for _, refusal := range e.Refusals {
		bySeq[refusal.StatementSeq] = refusal
	}
	return bySeq
}

func ticketTypeLabel(ticketType model.TicketType) string {
	return strings.ToUpper(string(ticketType))
}

// statementLabel names a statement by its leading keywords ("DROP DATABASE", "GRANT SELECT"), skipping comments.
func statementLabel(raw string) string {
	text := strings.TrimSpace(raw)
	for {
		switch {
		case strings.HasPrefix(text, "--"):
			if end := strings.IndexByte(text, '\n'); end >= 0 {
				text = strings.TrimSpace(text[end+1:])
				continue
			}
			return ""
		case strings.HasPrefix(text, "/*"):
			if end := strings.Index(text, "*/"); end >= 0 {
				text = strings.TrimSpace(text[end+2:])
				continue
			}
			return ""
		}
		break
	}
	words := strings.Fields(text)
	if len(words) == 0 {
		return ""
	}
	// The first word, plus the object keyword that follows it; names and values are left out.
	label := strings.ToUpper(strings.TrimRight(words[0], ";"))
	if len(words) > 1 {
		if second := strings.ToUpper(strings.TrimRight(words[1], ";")); statementObjectKeywords[second] {
			label += " " + second
		}
	}
	return label
}

var statementObjectKeywords = map[string]bool{
	"DATABASE": true, "TABLE": true, "INDEX": true, "UNIQUE": true, "VIEW": true, "MATERIALIZED": true, "SEQUENCE": true,
	"SCHEMA": true, "ROLE": true, "USER": true, "GROUP": true, "TABLESPACE": true, "SYSTEM": true, "FUNCTION": true,
	"PROCEDURE": true, "TRIGGER": true, "TYPE": true, "EXTENSION": true, "POLICY": true, "PUBLICATION": true,
	"SUBSCRIPTION": true, "SERVER": true, "DEFAULT": true, "INTO": true, "FROM": true, "EVENT": true,
}

// statementKindHint explains a refused statement and the way forward.
func statementKindHint(ticketType model.TicketType, stmt sqlparse.ParsedStatement) string {
	switch {
	case ticketType == model.TicketTypeDML && isDDLKind(stmt.Kind):
		return "This statement changes the schema: submit it in a DDL ticket."
	case ticketType == model.TicketTypeDDL && isDMLMutationKind(stmt.Kind):
		return "This statement changes data: submit it in a DML ticket."
	case stmt.Kind == sqlparse.StatementKindSelect:
		return "A SELECT does not change anything, so a ticket has nothing to run. To set a sequence, use ALTER SEQUENCE ... RESTART WITH n in a DDL ticket; to read data, use the SQL Editor."
	}
	if hint := sqlparse.PostgresUnsupportedStatementHint(stmt.AST); hint != "" {
		return hint
	}
	if stmt.Kind == sqlparse.StatementKindUnknown {
		return "Tickets do not support this kind of statement. If it is a schema or data change you need, ask a DBA."
	}
	return ""
}

// CheckTicketStatementKinds returns *ErrTicketStatementKinds naming every statement the ticket type refuses.
func CheckTicketStatementKinds(ticketType model.TicketType, statements []sqlparse.ParsedStatement) error {
	var refusals []*ErrTicketStatementKind
	refuse := func(stmt sqlparse.ParsedStatement) {
		label := statementLabel(stmt.RawSQL)
		if label == "" {
			label = strings.ToUpper(string(stmt.Kind))
		}
		refusals = append(refusals, &ErrTicketStatementKind{StatementSeq: stmt.Seq, Kind: stmt.Kind, TicketType: ticketType, Statement: label, Hint: statementKindHint(ticketType, stmt)})
	}
	hasDMLMutation := false
	for _, stmt := range statements {
		switch ticketType {
		case model.TicketTypeDDL:
			if !isDDLKind(stmt.Kind) {
				refuse(stmt)
			}
		case model.TicketTypeDML:
			if !isDMLKind(stmt.Kind) {
				refuse(stmt)
			}
			if isDMLMutationKind(stmt.Kind) {
				hasDMLMutation = true
			}
		}
	}
	if len(refusals) == 0 && ticketType == model.TicketTypeDML && !hasDMLMutation {
		refusals = append(refusals, &ErrTicketStatementKind{StatementSeq: 1, Kind: sqlparse.StatementKindSet, TicketType: ticketType})
	}
	if len(refusals) == 0 {
		return nil
	}
	return &ErrTicketStatementKinds{Refusals: refusals}
}

func isDDLKind(kind sqlparse.StatementKind) bool {
	switch kind {
	case sqlparse.StatementKindCreate, sqlparse.StatementKindAlter, sqlparse.StatementKindDrop, sqlparse.StatementKindTruncate:
		return true
	default:
		return false
	}
}

func isDMLKind(kind sqlparse.StatementKind) bool {
	switch kind {
	case sqlparse.StatementKindInsert, sqlparse.StatementKindUpdate, sqlparse.StatementKindDelete, sqlparse.StatementKindMerge, sqlparse.StatementKindSet:
		return true
	default:
		return false
	}
}

func isDMLMutationKind(kind sqlparse.StatementKind) bool {
	switch kind {
	case sqlparse.StatementKindInsert, sqlparse.StatementKindUpdate, sqlparse.StatementKindDelete, sqlparse.StatementKindMerge:
		return true
	default:
		return false
	}
}
