package sqlpolicy

import (
	"fmt"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/sqlparse"
)

type ErrTicketStatementKind struct {
	StatementSeq int
	Kind         sqlparse.StatementKind
	TicketType   model.TicketType
	// Hint says what the statement is and what to do instead; a refusal must not leave the submitter guessing.
	Hint string
}

func (e *ErrTicketStatementKind) Error() string {
	message := fmt.Sprintf("statement %d is %s, but ticket_type=%s only allows %s statements", e.StatementSeq, e.Kind, e.TicketType, expectedTicketKind(e.TicketType))
	if e.Hint != "" {
		message += ". " + e.Hint
	}
	return message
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

func CheckTicketStatementKinds(ticketType model.TicketType, statements []sqlparse.ParsedStatement) error {
	hasDMLMutation := false
	for _, stmt := range statements {
		switch ticketType {
		case model.TicketTypeDDL:
			if !isDDLKind(stmt.Kind) {
				return &ErrTicketStatementKind{StatementSeq: stmt.Seq, Kind: stmt.Kind, TicketType: ticketType, Hint: statementKindHint(ticketType, stmt)}
			}
		case model.TicketTypeDML:
			if !isDMLKind(stmt.Kind) {
				return &ErrTicketStatementKind{StatementSeq: stmt.Seq, Kind: stmt.Kind, TicketType: ticketType, Hint: statementKindHint(ticketType, stmt)}
			}
			if isDMLMutationKind(stmt.Kind) {
				hasDMLMutation = true
			}
		}
	}
	if ticketType == model.TicketTypeDML && !hasDMLMutation {
		return &ErrTicketStatementKind{StatementSeq: 1, Kind: sqlparse.StatementKindSet, TicketType: ticketType}
	}
	return nil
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

func expectedTicketKind(ticketType model.TicketType) string {
	switch ticketType {
	case model.TicketTypeDDL:
		return "DDL"
	case model.TicketTypeDML:
		return "DML"
	default:
		return "matching"
	}
}
