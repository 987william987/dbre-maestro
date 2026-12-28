package handler

import (
	"testing"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
)

// One rule per subject, scope and table: that product is what the 200-rule limit counts, so it has to be
// exactly what gets created.
func TestExpandQueryAccessBatchMakesOneRulePerSubjectScopeAndTable(t *testing.T) {
	expires := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	rules := expandQueryAccessBatch(queryAccessBatchRequest{
		SubjectType: model.QueryAccessSubjectTypeUser, SubjectIDs: []uint64{7, 8}, Effect: model.QueryAccessEffectAllow,
		Scopes: []queryAccessBatchScope{
			{ConnectionID: 3, DatabasePattern: "app", TablePatterns: []string{"orders", "users"}},
			{ConnectionID: 4, DatabasePattern: "*"}, // no tables named: all tables
		},
	}, expires)
	if len(rules) != 6 {
		t.Fatalf("2 subjects x (2 tables + all tables) = 6 rules, got %d", len(rules))
	}
	last := rules[5]
	if last.SubjectID != 8 || last.ConnectionID != 4 || last.TablePattern != "*" || last.ExpiresAt == nil || !last.ExpiresAt.Equal(expires) {
		t.Fatalf("last rule = %+v", last)
	}
	// Each rule gets its own copy of the expiry, so changing one does not change the others.
	*rules[0].ExpiresAt = expires.Add(time.Hour)
	if !rules[1].ExpiresAt.Equal(expires) {
		t.Fatal("rules share one expiry value")
	}
}
