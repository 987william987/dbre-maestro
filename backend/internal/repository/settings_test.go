package repository

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
)

// Get read every setting with its own query (~70 round trips); on a remote meta DB that made pages such as
// ticket detail slow. It must load all settings in one query and still decode each value and default.
func TestSettingsGetLoadsAllSettingsInOneQuery(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery("SELECT key_name, value FROM platform_settings").WillReturnRows(sqlmock.NewRows([]string{"key_name", "value"}).
		AddRow(settingDDLGhostEnabled, "true").
		AddRow(settingSQLEditorAppTimeoutSeconds, "45").
		AddRow(settingLarkAppID, `"cli_app"`).
		AddRow(settingLarkAppSecret, "ciphertext").
		AddRow(settingSensitiveExportReviewers, "[3,5]"))
	// Workflow rules live in their own table and are read with one query.
	mock.ExpectQuery("FROM workflow_rules").WillReturnRows(sqlmock.NewRows([]string{"id"}))

	settings, err := NewSettingsRepo(sqlx.NewDb(db, "mysql"), nil).Get(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !settings.DDLGhostEnabled || settings.SQLEditorAppTimeoutSeconds != 45 || settings.LarkAppID != "cli_app" || !settings.LarkAppSecretConfigured {
		t.Fatalf("settings = %+v", settings)
	}
	if len(settings.SensitiveExportReviewerUserIDs) != 2 || settings.SensitiveExportReviewerUserIDs[1] != 5 {
		t.Fatalf("reviewers = %v", settings.SensitiveExportReviewerUserIDs)
	}
	if settings.SQLEditorAdminAppTimeoutSeconds != 300 || settings.DBMetadataCronTimezone != "Asia/Taipei" {
		t.Fatalf("missing keys must keep defaults: %+v", settings)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
