package handler

import (
	"fmt"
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

// Each change plan block targets one database: statements without a database name belong to it, and
// any DDL or DML that changes or reads a table in another database must be split into its own block.
func TestAnalyzeMySQLChangePlanReviewKeepsEachBlockInItsDatabase(t *testing.T) {
	const blocked, prospective, real = changePlanReviewBlocked, changePlanReviewProspective, changePlanReviewReal
	tests := []struct {
		name   string
		blocks [][2]string // {database, sql}
		want   []changePlanReviewMode
	}{
		// Single block.
		{name: "1 DDL without database", blocks: [][2]string{{"app", "ALTER TABLE users ADD COLUMN note INT; RENAME TABLE users TO users_bak"}}, want: []changePlanReviewMode{prospective, prospective}},
		{name: "1 DDL qualified with the block database", blocks: [][2]string{{"app", "ALTER TABLE app.users ADD COLUMN note INT"}}, want: []changePlanReviewMode{prospective}},
		{name: "2 DDL naming other databases", blocks: [][2]string{{"app", "ALTER TABLE other.users ADD COLUMN note INT; RENAME TABLE users TO other.users; DROP TABLE orders, other.orders"}}, want: []changePlanReviewMode{blocked, blocked, blocked}},
		{name: "3 DDL referencing other databases", blocks: [][2]string{{"app", "CREATE TABLE users_copy LIKE other.users; CREATE TABLE child (pid INT, FOREIGN KEY (pid) REFERENCES other.parent(id)); ALTER TABLE child ADD CONSTRAINT fk_p FOREIGN KEY (pid) REFERENCES other.parent(id); CREATE TABLE users_copy2 LIKE users"}}, want: []changePlanReviewMode{blocked, blocked, blocked, prospective}},
		{name: "4 DML without database", blocks: [][2]string{{"app", "UPDATE users SET active = 1; DELETE FROM orders WHERE id = 1"}}, want: []changePlanReviewMode{real, real}},
		{name: "5 DML naming other databases", blocks: [][2]string{{"app", "INSERT INTO other.users VALUES (1); DELETE FROM other.orders WHERE id = 1"}}, want: []changePlanReviewMode{blocked, blocked}},
		{name: "6 DML referencing other databases", blocks: [][2]string{{"app", "INSERT INTO users SELECT * FROM other.users; UPDATE users JOIN other.orders o ON o.uid = users.id SET users.active = 1"}}, want: []changePlanReviewMode{blocked, blocked}},
		{name: "7 DDL and DML mixed", blocks: [][2]string{{"app", "ALTER TABLE users ADD COLUMN note INT; UPDATE users SET note = 1; UPDATE orders SET id = id; ALTER TABLE other.orders ADD COLUMN x INT; INSERT INTO users SELECT * FROM other.users"}}, want: []changePlanReviewMode{prospective, prospective, real, blocked, blocked}},
		// Multiple blocks: the same rules hold per block, and one block's changes do not leak into another's database.
		{name: "multi 1 and 4 without database", blocks: [][2]string{{"app", "ALTER TABLE users ADD COLUMN note INT"}, {"other", "UPDATE users SET active = 1; ALTER TABLE users ADD COLUMN flag INT; UPDATE users SET flag = 1"}}, want: []changePlanReviewMode{prospective, real, prospective, prospective}},
		{name: "multi 2 and 3 DDL naming another block's database", blocks: [][2]string{{"app", "ALTER TABLE users ADD COLUMN note INT"}, {"other", "ALTER TABLE app.users ADD COLUMN flag INT; CREATE TABLE copy LIKE app.users"}}, want: []changePlanReviewMode{prospective, blocked, blocked}},
		{name: "multi 5 and 6 DML naming another block's database", blocks: [][2]string{{"app", "ALTER TABLE users ADD COLUMN note INT"}, {"other", "UPDATE app.users SET note = 1; INSERT INTO users SELECT * FROM app.users"}}, want: []changePlanReviewMode{prospective, blocked, blocked}},
		{name: "multi 7 mixed", blocks: [][2]string{{"app", "ALTER TABLE users ADD COLUMN note INT; UPDATE users SET note = 1"}, {"other", "UPDATE users SET active = 1; ALTER TABLE users DROP COLUMN active; ALTER TABLE app.users ADD COLUMN x INT"}}, want: []changePlanReviewMode{prospective, prospective, real, prospective, blocked}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			statements := make([]changePlanReviewStatement, 0)
			for _, block := range tt.blocks {
				statements = append(statements, mysqlChangePlanStatements(t, 7, block[0], block[1])...)
			}
			got, err := analyzeMySQLChangePlanReview(statements)
			if err != nil {
				t.Fatal(err)
			}
			modes := make([]changePlanReviewMode, 0, len(got))
			for index, plan := range got {
				modes = append(modes, plan.Mode)
				if plan.Mode == blocked && plan.ReasonCode != "cross_database_dependency_unsupported" {
					t.Errorf("statement %d reason = %q, want cross_database_dependency_unsupported", index+1, plan.ReasonCode)
				}
			}
			if fmt.Sprint(modes) != fmt.Sprint(tt.want) {
				t.Fatalf("modes = %v, want %v", modes, tt.want)
			}
		})
	}
}
