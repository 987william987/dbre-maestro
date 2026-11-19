package handler

import (
	"errors"
	"strings"
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/queryaccess"
)

// A template placeholder left in the SQL used to come back as "Query access is temporarily unavailable",
// which reads like an outage; the user must see the syntax error and where it is.
func TestQuerySyntaxErrorMessageReportsWhereTheSQLIsWrong(t *testing.T) {
	sqlText := "SELECT COUNT(*) AS n\nFROM t_order AS o\nWHERE o.contract_id = <BTC_CONTRACT_ID>\n  AND o.type = 2"
	_, err := queryaccess.ExtractObjectRefs(&model.DBConnection{DBType: "mysql"}, sqlText, queryaccess.CheckContext{DatabaseName: "app"})
	if err == nil {
		t.Fatal("expected a parse error for the placeholder")
	}
	message, ok := querySyntaxErrorMessage(err)
	if !ok || !strings.Contains(message, "at line 3, column ") {
		t.Fatalf("message = %q ok=%v, want the editor line of the placeholder", message, ok)
	}
	if strings.Contains(message, "BTC_CONTRACT_ID") || strings.Contains(message, "temporarily unavailable") {
		t.Fatalf("message must not echo the SQL or claim an outage: %q", message)
	}
}

func TestQuerySyntaxErrorMessageLeavesOtherErrorsAlone(t *testing.T) {
	if _, ok := querySyntaxErrorMessage(errors.New("list active rules: connection refused")); ok {
		t.Fatal("a backend failure must keep the generic unavailable message")
	}
}
