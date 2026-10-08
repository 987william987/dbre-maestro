package handler

import (
	"testing"

	"github.com/dbre-maestro/maestro/internal/sqlparse"
)

func mysqlChangePlanStatements(t *testing.T, connectionID uint64, database, sql string) []changePlanReviewStatement {
	t.Helper()
	parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, sql)
	if err != nil {
		t.Fatalf("ParseSQL() error = %v", err)
	}
	result := make([]changePlanReviewStatement, 0, len(parsed.Statements))
	for _, statement := range parsed.Statements {
		result = append(result, changePlanReviewStatement{ConnectionID: connectionID, DatabaseName: database, Statement: statement})
	}
	return result
}

func TestAnalyzeMySQLChangePlanReviewDoesNotClaimUnreliableRowsAreTrusted(t *testing.T) {
	tests := []struct {
		name      string
		sql       string
		wantModes []changePlanReviewMode
		wantScans []changePlanScanRowsConfidence
	}{
		{"existing unaffected table", "UPDATE users SET active=1 WHERE id=1", []changePlanReviewMode{changePlanReviewReal}, []changePlanScanRowsConfidence{changePlanScanRowsTrusted}},
		{"create then dml", "CREATE TABLE orders(id BIGINT); INSERT INTO orders VALUES(1)", []changePlanReviewMode{changePlanReviewProspective, changePlanReviewProspective}, []changePlanScanRowsConfidence{changePlanScanRowsNA, changePlanScanRowsUntrusted}},
		{"alter then dml", "ALTER TABLE users ADD INDEX idx_active(active); UPDATE users SET active=1", []changePlanReviewMode{changePlanReviewProspective, changePlanReviewProspective}, []changePlanScanRowsConfidence{changePlanScanRowsNA, changePlanScanRowsUntrusted}},
		{"drop blocks later reference", "DROP TABLE users; DELETE FROM users WHERE id=1", []changePlanReviewMode{changePlanReviewProspective, changePlanReviewBlocked}, []changePlanScanRowsConfidence{changePlanScanRowsNA, changePlanScanRowsNA}},
		{"rename distinguishes old and new names", "RENAME TABLE users TO app_users; UPDATE users SET active=1; UPDATE app_users SET active=1", []changePlanReviewMode{changePlanReviewProspective, changePlanReviewBlocked, changePlanReviewProspective}, []changePlanScanRowsConfidence{changePlanScanRowsNA, changePlanScanRowsNA, changePlanScanRowsUntrusted}},
		{"insert into existing table does not change schema", "INSERT INTO users VALUES(1); UPDATE users SET active=1 WHERE id=1", []changePlanReviewMode{changePlanReviewReal, changePlanReviewReal}, []changePlanScanRowsConfidence{changePlanScanRowsTrusted, changePlanScanRowsTrusted}},
		{"update existing table does not change schema", "UPDATE users SET active=1 WHERE id=1; DELETE FROM users WHERE inactive=1", []changePlanReviewMode{changePlanReviewReal, changePlanReviewReal}, []changePlanScanRowsConfidence{changePlanScanRowsTrusted, changePlanScanRowsTrusted}},
		{"delete from existing table does not change schema", "DELETE FROM users WHERE inactive=1; UPDATE users SET active=1", []changePlanReviewMode{changePlanReviewReal, changePlanReviewReal}, []changePlanScanRowsConfidence{changePlanScanRowsTrusted, changePlanScanRowsTrusted}},
		{"insert select includes source", "ALTER TABLE source ADD COLUMN marker INT; INSERT INTO target SELECT * FROM source", []changePlanReviewMode{changePlanReviewProspective, changePlanReviewProspective}, []changePlanScanRowsConfidence{changePlanScanRowsNA, changePlanScanRowsUntrusted}},
		{"update join includes joined table", "ALTER TABLE profiles ADD INDEX idx_user(user_id); UPDATE users JOIN profiles ON profiles.user_id=users.id SET users.active=1", []changePlanReviewMode{changePlanReviewProspective, changePlanReviewProspective}, []changePlanScanRowsConfidence{changePlanScanRowsNA, changePlanScanRowsUntrusted}},
		{"delete join includes joined table", "ALTER TABLE sessions ADD INDEX idx_user(user_id); DELETE users FROM users JOIN sessions ON sessions.user_id=users.id", []changePlanReviewMode{changePlanReviewProspective, changePlanReviewProspective}, []changePlanScanRowsConfidence{changePlanScanRowsNA, changePlanScanRowsUntrusted}},
		{"subquery includes read source", "ALTER TABLE permissions ADD INDEX idx_user(user_id); DELETE FROM users WHERE id IN (SELECT user_id FROM permissions)", []changePlanReviewMode{changePlanReviewProspective, changePlanReviewProspective}, []changePlanScanRowsConfidence{changePlanScanRowsNA, changePlanScanRowsUntrusted}},
		{"cross database dependency fails closed", "INSERT INTO archive.events SELECT * FROM app.events", []changePlanReviewMode{changePlanReviewBlocked}, []changePlanScanRowsConfidence{changePlanScanRowsNA}},
		{"cte alias is not a physical table", "ALTER TABLE users ADD COLUMN active INT; WITH selected AS (SELECT id FROM users) UPDATE accounts JOIN selected ON selected.id=accounts.id SET accounts.active=1", []changePlanReviewMode{changePlanReviewProspective, changePlanReviewProspective}, []changePlanScanRowsConfidence{changePlanScanRowsNA, changePlanScanRowsUntrusted}},
		{"interleaved ddl only affects following statements", "ALTER TABLE users ADD COLUMN marker INT; UPDATE users SET marker=1; ALTER TABLE accounts ADD COLUMN marker INT; UPDATE accounts SET marker=1", []changePlanReviewMode{changePlanReviewProspective, changePlanReviewProspective, changePlanReviewProspective, changePlanReviewProspective}, []changePlanScanRowsConfidence{changePlanScanRowsNA, changePlanScanRowsUntrusted, changePlanScanRowsNA, changePlanScanRowsUntrusted}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := analyzeMySQLChangePlanReview(mysqlChangePlanStatements(t, 7, "app", tt.sql))
			if err != nil {
				t.Fatalf("analyzeMySQLChangePlanReview() error = %v", err)
			}
			if len(got) != len(tt.wantModes) {
				t.Fatalf("got %d results, want %d", len(got), len(tt.wantModes))
			}
			for i := range got {
				if got[i].Mode != tt.wantModes[i] || got[i].ScanRowsConfidence != tt.wantScans[i] {
					t.Errorf("result[%d] = (%s, %s), want (%s, %s)", i, got[i].Mode, got[i].ScanRowsConfidence, tt.wantModes[i], tt.wantScans[i])
				}
			}
		})
	}
}

func TestAnalyzeMySQLChangePlanReviewIsolatesConnectionAndDatabaseState(t *testing.T) {
	first := mysqlChangePlanStatements(t, 7, "app", "ALTER TABLE users ADD COLUMN marker INT")
	otherDatabase := mysqlChangePlanStatements(t, 7, "other", "UPDATE users SET marker=1")
	otherConnection := mysqlChangePlanStatements(t, 8, "app", "UPDATE users SET marker=1")
	got, err := analyzeMySQLChangePlanReview(append(append(first, otherDatabase...), otherConnection...))
	if err != nil {
		t.Fatal(err)
	}
	if got[1].Mode != changePlanReviewReal || got[2].Mode != changePlanReviewReal {
		t.Fatalf("state leaked across target: modes = %v, %v", got[1].Mode, got[2].Mode)
	}
}

func TestAnalyzeMySQLChangePlanReviewFailsClosedWhenDependenciesCannotBeRead(t *testing.T) {
	_, err := analyzeMySQLChangePlanReview([]changePlanReviewStatement{{ConnectionID: 7, DatabaseName: "app", Statement: sqlparse.ParsedStatement{Seq: 1, Kind: sqlparse.StatementKindUpdate}}})
	if err == nil {
		t.Fatal("expected missing AST dependency analysis to fail closed")
	}
}
