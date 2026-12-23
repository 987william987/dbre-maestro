package repository

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
)

// Every token refresh adds a session row and nothing removed them, so the
// users list slowed down as the table grew. The purge must only take rows that
// were revoked or expired before the cutoff, and must leave each user's newest
// row so "last login" survives for people who have not signed in for a while.
func TestSessionRepoPurgeStaleKeepsRecentRowsAndEachUsersNewest(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	repo := NewSessionRepo(sqlx.NewDb(db, "sqlmock"))
	cutoff := time.Date(2026, 11, 17, 8, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))

	mock.ExpectExec(`DELETE FROM sessions\s+WHERE \(\(revoked_at IS NOT NULL AND revoked_at < \?\) OR expires_at < \?\)\s+AND id NOT IN \(SELECT id FROM \(SELECT MAX\(id\) AS id FROM sessions GROUP BY user_id\) newest\)\s+ORDER BY id\s+LIMIT \?`).
		WithArgs(cutoff.UTC(), cutoff.UTC(), 1000).
		WillReturnResult(sqlmock.NewResult(0, 742))

	deleted, err := repo.PurgeStale(context.Background(), cutoff, 1000)
	if err != nil {
		t.Fatalf("PurgeStale: %v", err)
	}
	if deleted != 742 {
		t.Fatalf("deleted = %d, want 742", deleted)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

// Each Lark or SSO sign-in leaves a login-state row, and each MFA prompt a
// challenge row, that is useless minutes later and was never removed.
func TestLoginStateReposPurgeOnlyRowsExpiredBeforeCutoff(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	sqlxDB := sqlx.NewDb(db, "sqlmock")
	cutoff := time.Date(2026, 12, 16, 8, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))

	mock.ExpectExec(`DELETE FROM lark_login_states WHERE expires_at < \? ORDER BY id LIMIT \?`).
		WithArgs(cutoff.UTC(), 1000).WillReturnResult(sqlmock.NewResult(0, 12))
	mock.ExpectExec(`DELETE FROM sso_login_states WHERE expires_at < \? ORDER BY id LIMIT \?`).
		WithArgs(cutoff.UTC(), 1000).WillReturnResult(sqlmock.NewResult(0, 7))
	mock.ExpectExec(`DELETE FROM mfa_challenges WHERE expires_at < \? ORDER BY id LIMIT \?`).
		WithArgs(cutoff.UTC(), 1000).WillReturnResult(sqlmock.NewResult(0, 3))

	if deleted, err := NewLarkLoginRepo(sqlxDB).PurgeExpired(context.Background(), cutoff, 1000); err != nil || deleted != 12 {
		t.Fatalf("lark purge = %d, %v", deleted, err)
	}
	if deleted, err := NewSSOLoginRepo(sqlxDB).PurgeExpired(context.Background(), cutoff, 1000); err != nil || deleted != 7 {
		t.Fatalf("sso purge = %d, %v", deleted, err)
	}
	if deleted, err := NewMFAChallengeRepo(sqlxDB).PurgeExpired(context.Background(), cutoff, 1000); err != nil || deleted != 3 {
		t.Fatalf("mfa purge = %d, %v", deleted, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}
