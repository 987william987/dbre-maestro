package repository

import (
	"context"
	"regexp"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/secrets"
	"github.com/jmoiron/sqlx"
)

func TestDBConnectionRepoReplaceCredentialsKeepsPasswordOnlyOperationsCredential(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	repo := NewDBConnectionRepo(sqlx.NewDb(db, "sqlmock"), []byte("01234567890123456789012345678901"))

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT * FROM db_connection_credentials WHERE db_connection_id = ?`)).
		WithArgs(uint64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "db_connection_id", "credential_role", "username", "password_encrypted", "encryption_key_version", "created_at", "updated_at"}))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM db_connection_credentials WHERE db_connection_id = ?`)).
		WithArgs(uint64(7)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`INSERT INTO db_connection_credentials`).
		WithArgs(uint64(7), model.DBCredentialRoleOperations, "", sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	err = repo.ReplaceCredentials(context.Background(), 7, []model.DBConnectionCredentialInput{{
		CredentialRole: model.DBCredentialRoleOperations,
		Password:       "redis-secret",
	}})
	if err != nil {
		t.Fatalf("ReplaceCredentials() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestDBConnectionRepoDeleteCleansConfigurationReferences(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewDBConnectionRepo(sqlx.NewDb(db, "sqlmock"), []byte("01234567890123456789012345678901"))

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT value FROM platform_settings WHERE key_name = ?`)).
		WithArgs(settingDBMetadataObjectConnectionIDs).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`[1,10,11]`))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO platform_settings (key_name, value, created_at, updated_at) VALUES (?, ?, ?, ?)
		 ON DUPLICATE KEY UPDATE value = VALUES(value), updated_at = VALUES(updated_at)`)).
		WithArgs(settingDBMetadataObjectConnectionIDs, `[1,11]`, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	// The account scan list too: Settings refuses to save a list naming a deleted connection.
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT value FROM platform_settings WHERE key_name = ?`)).
		WithArgs(settingDBMetadataAccountConnectionIDs).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`[10,12]`))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO platform_settings (key_name, value, created_at, updated_at) VALUES (?, ?, ?, ?)
		 ON DUPLICATE KEY UPDATE value = VALUES(value), updated_at = VALUES(updated_at)`)).
		WithArgs(settingDBMetadataAccountConnectionIDs, `[12]`, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	for _, query := range []string{
		`DELETE FROM db_connection_credentials WHERE db_connection_id = ?`,
		`DELETE FROM user_db_connections WHERE db_connection_id = ?`,
		`DELETE FROM auth_group_db_connections WHERE db_connection_id = ?`,
		`DELETE FROM db_object_snapshots WHERE db_connection_id = ?`,
		`DELETE FROM ticket_execution_rollbacks WHERE source_connection_id = ?`,
		`DELETE FROM masking_whitelist WHERE db_connection_id = ?`,
		`DELETE FROM masking_rules WHERE db_connection_id = ?`,
		`DELETE FROM redis_sensitive_key_prefixes WHERE db_connection_id = ?`,
		`DELETE FROM query_access_rules WHERE connection_id = ?`,
		`DELETE FROM query_access_grants WHERE connection_id = ?`,
		`DELETE FROM scheduled_sql_report_runs WHERE report_id IN (SELECT id FROM scheduled_sql_reports WHERE db_connection_id = ?)`,
		`DELETE FROM scheduled_sql_reports WHERE db_connection_id = ?`,
	} {
		mock.ExpectExec(regexp.QuoteMeta(query)).
			WithArgs(uint64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
	}
	// A workflow rule written for this connection is deleted with it. It used to be kept with its connection
	// cleared, and a rule without a connection applies to every connection: deleting a test connection could
	// make its lenient rule (say, no approval and automatic execution) the rule for production tickets.
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM workflow_rules WHERE db_connection_id = ?`)).
		WithArgs(uint64(10)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE db_connections SET deleted_at = ?, deleted_by = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`)).
		WithArgs(sqlmock.AnyArg(), uint64(99), sqlmock.AnyArg(), uint64(10)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	if err := repo.Delete(context.Background(), 10, 99); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

type fakeCredentialSecretSource struct {
	secret secrets.CredentialSecret
	err    error
	refs   []string
}

func (f *fakeCredentialSecretSource) Resolve(_ context.Context, ref string) (secrets.CredentialSecret, error) {
	f.refs = append(f.refs, ref)
	return f.secret, f.err
}

func (f *fakeCredentialSecretSource) Fetch(ctx context.Context, ref string) (secrets.CredentialSecret, error) {
	return f.Resolve(ctx, ref)
}

func TestDBConnectionRepoReplaceCredentialsStoresSecretRefWithoutUsernameOrPassword(t *testing.T) {
	// 使用 secret 時資料庫裡不能留帳號或密碼：密碼每 7 天輪替，留下的值很快就會過期又外洩風險更高。
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	repo := NewDBConnectionRepo(sqlx.NewDb(db, "sqlmock"), []byte("01234567890123456789012345678901"))

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT * FROM db_connection_credentials WHERE db_connection_id = ?`)).
		WithArgs(uint64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "db_connection_id", "credential_role", "username", "password_encrypted", "encryption_key_version", "created_at", "updated_at"}))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM db_connection_credentials WHERE db_connection_id = ?`)).
		WithArgs(uint64(7)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`VALUES (?, ?, '', '', 1, ?, ?)`)).
		WithArgs(uint64(7), model.DBCredentialRoleReadonly, "example/db/readonly", sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	err = repo.ReplaceCredentials(context.Background(), 7, []model.DBConnectionCredentialInput{{
		CredentialRole: model.DBCredentialRoleReadonly,
		SecretRef:      "example/db/readonly",
	}})
	if err != nil {
		t.Fatalf("ReplaceCredentials() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestDBConnectionRepoResolveCredentialReadsUsernameAndPasswordFromSecret(t *testing.T) {
	// 所有取得連線帳密的路徑都經過 ResolveCredential；使用 secret 的角色必須拿 secret 裡的帳密與該角色的 endpoint。
	source := &fakeCredentialSecretSource{secret: secrets.CredentialSecret{Username: "db_migrator_prod", Password: "from-secret"}}
	repo := NewDBConnectionRepo(nil, []byte("01234567890123456789012345678901"), WithDBConnectionSecretSource(source))
	ref := "example/db/readwrite"
	conn := &model.DBConnection{
		ID: 3, Host: "ro.example", Port: 3306, ReadonlyHost: "ro.example", ReadonlyPort: 3306, ReadwriteHost: "rw.example", ReadwritePort: 3306,
		Credentials: []model.DBConnectionCredential{{CredentialRole: model.DBCredentialRoleReadwrite, SecretRef: &ref}},
	}

	resolved, password, err := repo.ResolveCredential(conn, model.DBCredentialRoleReadwrite)
	if err != nil {
		t.Fatalf("ResolveCredential() error = %v", err)
	}
	if resolved.Username != "db_migrator_prod" || password != "from-secret" || resolved.Host != "rw.example" {
		t.Fatalf("resolved = %s@%s password=%q", resolved.Username, resolved.Host, password)
	}
	if len(source.refs) != 1 || source.refs[0] != ref {
		t.Fatalf("secret refs read = %v", source.refs)
	}
}

func TestDBConnectionRepoResolveCredentialFailsWhenSecretSourceMissing(t *testing.T) {
	// 沒有設定 SM 來源時要明確失敗，不能退回空密碼連線。
	ref := "example/db/readonly"
	repo := NewDBConnectionRepo(nil, []byte("01234567890123456789012345678901"))
	conn := &model.DBConnection{ID: 3, Credentials: []model.DBConnectionCredential{{CredentialRole: model.DBCredentialRoleReadonly, SecretRef: &ref}}}
	if _, _, err := repo.ResolveCredential(conn, model.DBCredentialRoleReadonly); err == nil {
		t.Fatal("ResolveCredential() should fail without a secret source")
	}
}

// The scans only cover connections listed in Settings, so a new connection is added to both lists when it is
// created; otherwise it is never scanned until someone remembers to tick it.
func TestIncludeNewDBConnectionInScans(t *testing.T) {
	const selectSetting = "SELECT value FROM platform_settings WHERE key_name = ? FOR UPDATE"
	const upsertSetting = "INSERT INTO platform_settings (key_name, value, created_at, updated_at) VALUES (?, ?, ?, ?)"
	run := func(t *testing.T, dbType string, expect func(mock sqlmock.Sqlmock)) {
		t.Helper()
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatalf("sqlmock.New: %v", err)
		}
		defer db.Close()
		mock.ExpectBegin()
		expect(mock)
		tx, err := sqlx.NewDb(db, "sqlmock").Beginx()
		if err != nil {
			t.Fatalf("Beginx: %v", err)
		}
		if err := includeNewDBConnectionInScans(context.Background(), tx, 12, dbType); err != nil {
			t.Fatalf("includeNewDBConnectionInScans(%s) error = %v", dbType, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("%s: %v", dbType, err)
		}
	}

	t.Run("a MySQL connection joins both scans, after the ones already listed", func(t *testing.T) {
		run(t, "mysql", func(mock sqlmock.Sqlmock) {
			mock.ExpectQuery(regexp.QuoteMeta(selectSetting)).WithArgs(settingDBMetadataObjectConnectionIDs).
				WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`[1,10]`))
			mock.ExpectExec(regexp.QuoteMeta(upsertSetting)).
				WithArgs(settingDBMetadataObjectConnectionIDs, `[1,10,12]`, sqlmock.AnyArg(), sqlmock.AnyArg()).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery(regexp.QuoteMeta(selectSetting)).WithArgs(settingDBMetadataAccountConnectionIDs).
				WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`[]`))
			mock.ExpectExec(regexp.QuoteMeta(upsertSetting)).
				WithArgs(settingDBMetadataAccountConnectionIDs, `[12]`, sqlmock.AnyArg(), sqlmock.AnyArg()).
				WillReturnResult(sqlmock.NewResult(0, 1))
		})
	})

	t.Run("lists that were never saved are created", func(t *testing.T) {
		run(t, "postgres", func(mock sqlmock.Sqlmock) {
			for _, key := range []string{settingDBMetadataObjectConnectionIDs, settingDBMetadataAccountConnectionIDs} {
				mock.ExpectQuery(regexp.QuoteMeta(selectSetting)).WithArgs(key).WillReturnRows(sqlmock.NewRows([]string{"value"}))
				mock.ExpectExec(regexp.QuoteMeta(upsertSetting)).
					WithArgs(key, `[12]`, sqlmock.AnyArg(), sqlmock.AnyArg()).
					WillReturnResult(sqlmock.NewResult(0, 1))
			}
		})
	})

	// Neither scan reads Redis; listing it would only add a skipped connection to every run.
	t.Run("a Redis connection is not added", func(t *testing.T) {
		run(t, "redis", func(sqlmock.Sqlmock) {})
	})
}
