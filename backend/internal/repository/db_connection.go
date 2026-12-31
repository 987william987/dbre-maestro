package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/crypto"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/netguard"
	"github.com/dbre-maestro/maestro/internal/secrets"
	"github.com/dbre-maestro/maestro/internal/timeutil"
	"github.com/jmoiron/sqlx"
)

type DBConnectionRepo struct {
	db         *sqlx.DB
	encKey     []byte
	hostPolicy *netguard.Policy
	secrets    CredentialSecretSource
}

// CredentialSecretSource reads DB credentials kept in AWS Secrets Manager.
// Resolve may serve a short-lived cached value; Fetch always reads the secret.
type CredentialSecretSource interface {
	Resolve(ctx context.Context, ref string) (secrets.CredentialSecret, error)
	Fetch(ctx context.Context, ref string) (secrets.CredentialSecret, error)
}

// credentialSecretTimeout bounds one Secrets Manager read made while opening a connection.
const credentialSecretTimeout = 10 * time.Second

var errCredentialSecretsUnavailable = errors.New("AWS Secrets Manager credential source is not configured")

func NewDBConnectionRepo(db *sqlx.DB, encKey []byte, options ...DBConnectionRepoOption) *DBConnectionRepo {
	r := &DBConnectionRepo{db: db, encKey: encKey}
	for _, option := range options {
		option(r)
	}
	return r
}

type DBConnectionRepoOption func(*DBConnectionRepo)

func WithDBConnectionHostPolicy(policy *netguard.Policy) DBConnectionRepoOption {
	return func(r *DBConnectionRepo) {
		r.hostPolicy = policy
	}
}

// WithDBConnectionSecretSource lets credentials reference an AWS Secrets Manager secret instead of a stored password.
func WithDBConnectionSecretSource(source CredentialSecretSource) DBConnectionRepoOption {
	return func(r *DBConnectionRepo) {
		r.secrets = source
	}
}

// ReadCredentialSecret reads ref now, bypassing the cache, so callers can confirm the secret is usable before saving it.
func (r *DBConnectionRepo) ReadCredentialSecret(ctx context.Context, ref string) (secrets.CredentialSecret, error) {
	if r.secrets == nil {
		return secrets.CredentialSecret{}, errCredentialSecretsUnavailable
	}
	return r.secrets.Fetch(ctx, ref)
}

func (r *DBConnectionRepo) Create(ctx context.Context, c *model.DBConnection, plainPassword string, credentials []model.DBConnectionCredentialInput) (*model.DBConnection, error) {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin create db_connection tx: %w", err)
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()

	legacyEnc, err := crypto.Encrypt(r.encKey, []byte(plainPassword))
	if err != nil {
		return nil, fmt.Errorf("encrypt password: %w", err)
	}

	res, err := tx.ExecContext(ctx,
		`INSERT INTO db_connections
         (name, db_type, host, port, readonly_host, readonly_port, readwrite_host, readwrite_port, database_name, username, password_encrypted, encryption_key_version, ssl_mode, created_by, created_at, updated_at)
         VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?)`,
		c.Name, c.DBType, c.Host, c.Port, c.ReadonlyHost, c.ReadonlyPort, c.ReadwriteHost, c.ReadwritePort, c.DatabaseName,
		c.Username, legacyEnc, c.SSLMode, c.CreatedBy, timeutil.NowUTC(), timeutil.NowUTC(),
	)
	if err != nil {
		return nil, fmt.Errorf("create db_connection: %w", err)
	}
	id, _ := res.LastInsertId()

	if err := r.replaceCredentialsTx(ctx, tx, uint64(id), credentials); err != nil {
		return nil, err
	}
	if err := includeNewDBConnectionInScans(ctx, tx, uint64(id), c.DBType); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit create db_connection tx: %w", err)
	}
	tx = nil
	return r.GetByID(ctx, uint64(id))
}

func (r *DBConnectionRepo) GetByID(ctx context.Context, id uint64) (*model.DBConnection, error) {
	return r.getByID(ctx, id, false)
}

func (r *DBConnectionRepo) GetAnyByID(ctx context.Context, id uint64) (*model.DBConnection, error) {
	return r.getByID(ctx, id, true)
}

func (r *DBConnectionRepo) getByID(ctx context.Context, id uint64, includeDeleted bool) (*model.DBConnection, error) {
	var c model.DBConnection
	query := `SELECT * FROM db_connections WHERE id = ?`
	if !includeDeleted {
		query += ` AND deleted_at IS NULL`
	}
	err := r.db.GetContext(ctx, &c, query, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := r.loadCredentials(ctx, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

// DBConnectionLabel is the part of a connection that lists need to label a row.
type DBConnectionLabel struct {
	ID     uint64 `db:"id"`
	Name   string `db:"name"`
	DBType string `db:"db_type"`
	// DeletedAt is set for a deleted connection. A deleted connection's name can be in use again, so
	// wherever its name is shown the deletion date goes with it.
	DeletedAt *time.Time `db:"deleted_at"`
}

// ListLabelsByIDs returns name and type for the given connections in one
// query. Deleted connections are included, because old tickets still point at
// them; credentials are not loaded.
func (r *DBConnectionRepo) ListLabelsByIDs(ctx context.Context, ids []uint64) ([]DBConnectionLabel, error) {
	if len(ids) == 0 {
		return []DBConnectionLabel{}, nil
	}
	query, args, err := sqlx.In(`SELECT id, name, db_type, deleted_at FROM db_connections WHERE id IN (?)`, ids)
	if err != nil {
		return nil, err
	}
	var labels []DBConnectionLabel
	if err := r.db.SelectContext(ctx, &labels, r.db.Rebind(query), args...); err != nil {
		return nil, err
	}
	return labels, nil
}

func (r *DBConnectionRepo) List(ctx context.Context) ([]model.DBConnection, error) {
	var conns []model.DBConnection
	err := r.db.SelectContext(ctx, &conns, `SELECT * FROM db_connections WHERE deleted_at IS NULL ORDER BY name`)
	if err != nil {
		return nil, err
	}
	if err := r.loadCredentialsForMany(ctx, conns); err != nil {
		return nil, err
	}
	return conns, nil
}

func (r *DBConnectionRepo) Delete(ctx context.Context, id uint64, deletedBy uint64) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delete db_connection tx: %w", err)
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()

	if err := cleanupDBConnectionReferences(ctx, tx, id); err != nil {
		return err
	}
	now := timeutil.NowUTC()
	res, err := tx.ExecContext(ctx, `UPDATE db_connections SET deleted_at = ?, deleted_by = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`, now, deletedBy, now, id)
	if err != nil {
		return fmt.Errorf("soft delete db_connection: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("check soft delete db_connection result: %w", err)
	}
	if affected == 0 {
		return sql.ErrNoRows
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit delete db_connection tx: %w", err)
	}
	tx = nil
	return nil
}

func cleanupDBConnectionReferences(ctx context.Context, tx *sqlx.Tx, connectionID uint64) error {
	if err := removeDBConnectionFromScanSettings(ctx, tx, connectionID); err != nil {
		return err
	}

	statements := []struct {
		query string
		args  []any
		label string
	}{
		{query: `DELETE FROM db_connection_credentials WHERE db_connection_id = ?`, args: []any{connectionID}, label: "db connection credentials"},
		{query: `DELETE FROM user_db_connections WHERE db_connection_id = ?`, args: []any{connectionID}, label: "user db connection grants"},
		{query: `DELETE FROM auth_group_db_connections WHERE db_connection_id = ?`, args: []any{connectionID}, label: "auth group db connection grants"},
		{query: `DELETE FROM db_object_snapshots WHERE db_connection_id = ?`, args: []any{connectionID}, label: "db object snapshots"},
		{query: `DELETE FROM ticket_execution_rollbacks WHERE source_connection_id = ?`, args: []any{connectionID}, label: "ticket execution rollbacks"},
		{query: `DELETE FROM masking_whitelist WHERE db_connection_id = ?`, args: []any{connectionID}, label: "masking whitelist"},
		{query: `DELETE FROM masking_rules WHERE db_connection_id = ?`, args: []any{connectionID}, label: "masking rules"},
		{query: `DELETE FROM redis_sensitive_key_prefixes WHERE db_connection_id = ?`, args: []any{connectionID}, label: "redis sensitive key prefixes"},
		{query: `DELETE FROM query_access_rules WHERE connection_id = ?`, args: []any{connectionID}, label: "query access rules"},
		{query: `DELETE FROM query_access_grants WHERE connection_id = ?`, args: []any{connectionID}, label: "legacy query access grants"},
		{query: `DELETE FROM scheduled_sql_report_runs WHERE report_id IN (SELECT id FROM scheduled_sql_reports WHERE db_connection_id = ?)`, args: []any{connectionID}, label: "scheduled sql report runs"},
		{query: `DELETE FROM scheduled_sql_reports WHERE db_connection_id = ?`, args: []any{connectionID}, label: "scheduled sql reports"},
		// A rule written for this connection goes with it. Clearing its connection instead would turn it into
		// a rule for every connection (a rule without a connection matches all of them), and with a higher
		// priority than the global rule it would silently take over approval and execution everywhere.
		{query: `DELETE FROM workflow_rules WHERE db_connection_id = ?`, args: []any{connectionID}, label: "workflow rules"},
	}
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement.query, statement.args...); err != nil {
			return fmt.Errorf("cleanup %s for db_connection %d: %w", statement.label, connectionID, err)
		}
	}
	return nil
}

// includeNewDBConnectionInScans adds a new connection to the object and account scans. The scans only cover
// the connections listed in Settings, so a connection nobody remembered to tick there was never scanned.
// It can still be unticked afterwards: only creation adds it. Both scans read MySQL and PostgreSQL only.
func includeNewDBConnectionInScans(ctx context.Context, tx *sqlx.Tx, connectionID uint64, dbType string) error {
	switch strings.ToLower(strings.TrimSpace(dbType)) {
	case "mysql", "postgres", "postgresql":
	default:
		return nil
	}
	for _, key := range []string{settingDBMetadataObjectConnectionIDs, settingDBMetadataAccountConnectionIDs} {
		var raw string
		// Locked, so two connections created at the same time do not each write a list without the other.
		err := tx.GetContext(ctx, &raw, `SELECT value FROM platform_settings WHERE key_name = ? FOR UPDATE`, key)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("load scan connection setting %s: %w", key, err)
		}
		items := []uint64{}
		if strings.TrimSpace(raw) != "" {
			if err := json.Unmarshal([]byte(raw), &items); err != nil {
				return fmt.Errorf("decode scan connection setting %s: %w", key, err)
			}
		}
		if slices.Contains(items, connectionID) {
			continue
		}
		if err := upsertUint64List(ctx, tx, key, append(items, connectionID)); err != nil {
			return fmt.Errorf("update scan connection setting %s: %w", key, err)
		}
	}
	return nil
}

// removeDBConnectionFromScanSettings takes a deleted connection out of both scan lists. Settings refuses to
// save a list that names a connection which no longer exists, so one left behind would block every later save.
func removeDBConnectionFromScanSettings(ctx context.Context, tx *sqlx.Tx, connectionID uint64) error {
	for _, key := range []string{settingDBMetadataObjectConnectionIDs, settingDBMetadataAccountConnectionIDs} {
		var raw string
		err := tx.GetContext(ctx, &raw, `SELECT value FROM platform_settings WHERE key_name = ?`, key)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("load scan connection setting %s: %w", key, err)
		}
		if strings.TrimSpace(raw) == "" {
			continue
		}

		var items []uint64
		if err := json.Unmarshal([]byte(raw), &items); err != nil {
			return fmt.Errorf("decode scan connection setting %s: %w", key, err)
		}
		if !slices.Contains(items, connectionID) {
			continue
		}
		next := slices.DeleteFunc(items, func(item uint64) bool { return item == connectionID })
		if err := upsertUint64List(ctx, tx, key, next); err != nil {
			return fmt.Errorf("update scan connection setting %s: %w", key, err)
		}
	}
	return nil
}

// DecryptPassword decrypts the stored password for use when opening a connection pool.
func (r *DBConnectionRepo) DecryptPassword(c *model.DBConnection) (string, error) {
	plain, err := crypto.Decrypt(r.encKey, c.PasswordEncrypted)
	if err != nil {
		return "", fmt.Errorf("decrypt password for connection %d: %w", c.ID, err)
	}
	return string(plain), nil
}

func (r *DBConnectionRepo) ResolveCredential(conn *model.DBConnection, role string) (*model.DBConnection, string, error) {
	targetRole := strings.TrimSpace(role)
	if targetRole == "" {
		targetRole = model.DBCredentialRoleReadonly
	}

	for _, credential := range conn.Credentials {
		if credential.CredentialRole != targetRole {
			continue
		}
		username, plain, err := r.credentialSecret(credential, conn.ID)
		if err != nil {
			return nil, "", err
		}
		cloned := *conn
		cloned.Username = username
		applyConnectionEndpoint(&cloned, targetRole)
		if err := r.checkResolvedEndpoint(context.Background(), &cloned, targetRole); err != nil {
			return nil, "", err
		}
		return &cloned, string(plain), nil
	}

	if len(conn.PasswordEncrypted) == 0 {
		return nil, "", fmt.Errorf("credential role %s not configured for connection %d", targetRole, conn.ID)
	}

	plain, err := crypto.Decrypt(r.encKey, conn.PasswordEncrypted)
	if err != nil {
		return nil, "", fmt.Errorf("decrypt legacy credential for connection %d: %w", conn.ID, err)
	}
	cloned := *conn
	applyConnectionEndpoint(&cloned, targetRole)
	if err := r.checkResolvedEndpoint(context.Background(), &cloned, targetRole); err != nil {
		return nil, "", err
	}
	return &cloned, string(plain), nil
}

// credentialSecret returns the username and password for one stored credential: read from
// AWS Secrets Manager when it references a secret, otherwise decrypted from the stored password.
func (r *DBConnectionRepo) credentialSecret(credential model.DBConnectionCredential, connectionID uint64) (string, []byte, error) {
	if !credential.UsesSecret() {
		plain, err := crypto.Decrypt(r.encKey, credential.PasswordEncrypted)
		if err != nil {
			return "", nil, fmt.Errorf("decrypt %s credential for connection %d: %w", credential.CredentialRole, connectionID, err)
		}
		return credential.Username, plain, nil
	}
	if r.secrets == nil {
		return "", nil, fmt.Errorf("%s credential for connection %d: %w", credential.CredentialRole, connectionID, errCredentialSecretsUnavailable)
	}
	ctx, cancel := context.WithTimeout(context.Background(), credentialSecretTimeout)
	defer cancel()
	secret, err := r.secrets.Resolve(ctx, *credential.SecretRef)
	if err != nil {
		return "", nil, fmt.Errorf("%s credential for connection %d: %w", credential.CredentialRole, connectionID, err)
	}
	return secret.Username, []byte(secret.Password), nil
}

func (r *DBConnectionRepo) checkResolvedEndpoint(ctx context.Context, conn *model.DBConnection, role string) error {
	if r == nil || r.hostPolicy == nil || !r.hostPolicy.Enabled() || conn == nil {
		return nil
	}
	report, err := r.hostPolicy.Check(ctx, role, conn.Host, conn.Port)
	if len(report.Violations) > 0 {
		slog.Warn("db connection host policy violation",
			"connection_id", conn.ID,
			"connection_name", conn.Name,
			"role", role,
			"host", report.Host,
			"port", report.Port,
			"ips", report.IPs,
			"violations", report.Violations,
			"enforcement", report.Enforcement,
		)
	}
	return err
}

func (r *DBConnectionRepo) UpdatePassword(ctx context.Context, id uint64, plainPassword string) error {
	enc, err := crypto.Encrypt(r.encKey, []byte(plainPassword))
	if err != nil {
		return fmt.Errorf("encrypt password: %w", err)
	}
	_, err = r.db.ExecContext(ctx,
		`UPDATE db_connections SET password_encrypted = ?, encryption_key_version = 1, updated_at = ? WHERE id = ?`,
		enc, timeutil.NowUTC(), id,
	)
	return err
}

// Update patches non-sensitive fields. Call UpdatePassword separately if password changed.
func (r *DBConnectionRepo) Update(ctx context.Context, id uint64, name, dbType, host string, port uint16, readonlyHost string, readonlyPort uint16, readwriteHost string, readwritePort uint16, databaseName *string, username, sslMode string) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE db_connections
         SET name=?, db_type=?, host=?, port=?, readonly_host=?, readonly_port=?, readwrite_host=?, readwrite_port=?, database_name=?, username=?, ssl_mode=?, updated_at=?
         WHERE id=?`,
		name, dbType, host, port, readonlyHost, readonlyPort, readwriteHost, readwritePort, databaseName, username, sslMode, timeutil.NowUTC(), id,
	)
	return err
}

func (r *DBConnectionRepo) ReplaceCredentials(ctx context.Context, id uint64, credentials []model.DBConnectionCredentialInput) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin replace credentials tx: %w", err)
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()

	if err := r.replaceCredentialsTx(ctx, tx, id, credentials); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit replace credentials tx: %w", err)
	}
	tx = nil
	return nil
}

func (r *DBConnectionRepo) RecordTestResult(ctx context.Context, id uint64, ok bool, message string) (time.Time, error) {
	status := "passed"
	var errMsg any
	if !ok {
		status = "failed"
		errMsg = strings.TrimSpace(message)
	}
	testedAt := timeutil.NowUTC()
	_, err := r.db.ExecContext(ctx,
		`UPDATE db_connections
		 SET last_test_status = ?, last_test_error = ?, last_tested_at = ?, updated_at = ?
		 WHERE id = ?`,
		status, errMsg, testedAt, testedAt, id,
	)
	if err != nil {
		return time.Time{}, fmt.Errorf("record db_connection test result: %w", err)
	}
	return testedAt, nil
}

func (r *DBConnectionRepo) replaceCredentialsTx(ctx context.Context, tx *sqlx.Tx, dbConnectionID uint64, credentials []model.DBConnectionCredentialInput) error {
	var existing []model.DBConnectionCredential
	if err := tx.SelectContext(ctx, &existing,
		`SELECT * FROM db_connection_credentials WHERE db_connection_id = ?`, dbConnectionID); err != nil {
		return fmt.Errorf("load existing db_connection_credentials: %w", err)
	}
	byRole := make(map[string]model.DBConnectionCredential, len(existing))
	for _, item := range existing {
		byRole[item.CredentialRole] = item
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM db_connection_credentials WHERE db_connection_id = ?`, dbConnectionID); err != nil {
		return fmt.Errorf("clear db_connection_credentials: %w", err)
	}

	for _, credential := range credentials {
		if strings.TrimSpace(credential.CredentialRole) == "" {
			continue
		}
		if ref := strings.TrimSpace(credential.SecretRef); ref != "" {
			// 帳密都在 secret 裡：不存帳號與密碼，連線時才讀。
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO db_connection_credentials
				 (db_connection_id, credential_role, username, password_encrypted, encryption_key_version, secret_ref, created_at)
				 VALUES (?, ?, '', '', 1, ?, ?)`,
				dbConnectionID, credential.CredentialRole, ref, timeutil.NowUTC(),
			); err != nil {
				return fmt.Errorf("insert %s credential: %w", credential.CredentialRole, err)
			}
			continue
		}
		enc := []byte(nil)
		if credential.Password == "" {
			if current, ok := byRole[credential.CredentialRole]; ok && current.Username == credential.Username {
				enc = current.PasswordEncrypted
			}
		} else {
			var err error
			enc, err = crypto.Encrypt(r.encKey, []byte(credential.Password))
			if err != nil {
				return fmt.Errorf("encrypt %s credential: %w", credential.CredentialRole, err)
			}
		}
		if len(enc) == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO db_connection_credentials
			 (db_connection_id, credential_role, username, password_encrypted, encryption_key_version, created_at)
			 VALUES (?, ?, ?, ?, 1, ?)`,
			dbConnectionID, credential.CredentialRole, credential.Username, enc, timeutil.NowUTC(),
		); err != nil {
			return fmt.Errorf("insert %s credential: %w", credential.CredentialRole, err)
		}
	}
	return nil
}

func (r *DBConnectionRepo) loadCredentials(ctx context.Context, conn *model.DBConnection) error {
	var credentials []model.DBConnectionCredential
	if err := r.db.SelectContext(ctx, &credentials,
		`SELECT * FROM db_connection_credentials WHERE db_connection_id = ? ORDER BY credential_role`, conn.ID); err != nil {
		return fmt.Errorf("load db_connection_credentials for %d: %w", conn.ID, err)
	}
	for i := range credentials {
		credentials[i].HasPassword = len(credentials[i].PasswordEncrypted) > 0
	}
	conn.Credentials = credentials
	return nil
}

func (r *DBConnectionRepo) loadCredentialsForMany(ctx context.Context, conns []model.DBConnection) error {
	if len(conns) == 0 {
		return nil
	}

	query, args, err := sqlx.In(`SELECT * FROM db_connection_credentials WHERE db_connection_id IN (?) ORDER BY db_connection_id, credential_role`, collectConnectionIDs(conns))
	if err != nil {
		return fmt.Errorf("build db_connection_credentials query: %w", err)
	}
	query = r.db.Rebind(query)

	var credentials []model.DBConnectionCredential
	if err := r.db.SelectContext(ctx, &credentials, query, args...); err != nil {
		return fmt.Errorf("load db_connection_credentials: %w", err)
	}

	byConnectionID := make(map[uint64][]model.DBConnectionCredential, len(conns))
	for _, credential := range credentials {
		credential.HasPassword = len(credential.PasswordEncrypted) > 0
		byConnectionID[credential.DBConnectionID] = append(byConnectionID[credential.DBConnectionID], credential)
	}
	for i := range conns {
		conns[i].Credentials = byConnectionID[conns[i].ID]
	}
	return nil
}

func collectConnectionIDs(conns []model.DBConnection) []uint64 {
	ids := make([]uint64, 0, len(conns))
	for _, conn := range conns {
		ids = append(ids, conn.ID)
	}
	return ids
}

func applyConnectionEndpoint(conn *model.DBConnection, role string) {
	switch strings.TrimSpace(role) {
	case model.DBCredentialRoleReadwrite, model.DBCredentialRoleRollback, model.DBCredentialRoleOperations:
		conn.Host = conn.EffectiveReadwriteHost()
		conn.Port = conn.EffectiveReadwritePort()
	default:
		conn.Host = conn.EffectiveReadonlyHost()
		conn.Port = conn.EffectiveReadonlyPort()
	}
}
