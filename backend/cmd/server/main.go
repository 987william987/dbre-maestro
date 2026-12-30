package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/dbre-maestro/maestro/internal/binlogexport"
	"github.com/dbre-maestro/maestro/internal/config"
	"github.com/dbre-maestro/maestro/internal/dataarchive"
	"github.com/dbre-maestro/maestro/internal/db"
	"github.com/dbre-maestro/maestro/internal/handler"
	"github.com/dbre-maestro/maestro/internal/job"
	"github.com/dbre-maestro/maestro/internal/masking"
	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/netguard"
	"github.com/dbre-maestro/maestro/internal/notification"
	"github.com/dbre-maestro/maestro/internal/oidcbearer"
	"github.com/dbre-maestro/maestro/internal/onlineddl"
	"github.com/dbre-maestro/maestro/internal/pool"
	"github.com/dbre-maestro/maestro/internal/realtime"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/dbre-maestro/maestro/internal/secrets"
	"github.com/dbre-maestro/maestro/internal/sessionmanagement"
	"github.com/dbre-maestro/maestro/internal/tableschema"
	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/jmoiron/sqlx"
)

const (
	requestTimeout = 45 * time.Second
	writeTimeout   = 45 * time.Second
)

func timeoutExceptLongLivedPaths(timeout time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isLongRunningRequest(r) {
				clearRequestWriteDeadline(w, r.URL.Path)
				next.ServeHTTP(w, r)
				return
			}
			if r.URL.Path == "/api/events/stream" || isExportDownloadPath(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}
			chimw.Timeout(timeout)(next).ServeHTTP(w, r)
		})
	}
}

func isLongRunningRequest(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	return isQueryExecutionRequest(r.Method, r.URL.Path) || isTicketExecutionRequest(r.Method, r.URL.Path)
}

func clearRequestWriteDeadline(w http.ResponseWriter, path string) {
	if err := http.NewResponseController(w).SetWriteDeadline(time.Time{}); err != nil {
		slog.Warn("request write deadline clear failed", "path", path, "err", err)
	}
}

func isQueryExecutionRequest(method, path string) bool {
	if method != http.MethodPost {
		return false
	}
	switch path {
	case "/api/query", "/api/query/", "/api/query/admin/execute", "/api/query/admin/activate":
		return true
	default:
		return false
	}
}

func isTicketExecutionRequest(method, path string) bool {
	if method != http.MethodPost || !strings.HasPrefix(path, "/api/tickets/") || !strings.HasSuffix(path, "/execute") {
		return false
	}
	ticketRef := strings.TrimSuffix(strings.TrimPrefix(path, "/api/tickets/"), "/execute")
	if ticketRef != "" && !strings.Contains(ticketRef, "/") {
		return true
	}
	parts := strings.Split(strings.TrimPrefix(path, "/api/tickets/"), "/")
	return len(parts) == 4 && parts[0] != "" && parts[1] == "executions" && parts[2] != "" && parts[3] == "execute"
}

func isExportDownloadPath(path string) bool {
	return strings.HasPrefix(path, "/api/exports/download/") ||
		(strings.HasPrefix(path, "/api/exports/") && strings.HasSuffix(path, "/download"))
}

// statusClientClosedRequest is the conventional code for a request the client gave up on.
const statusClientClosedRequest = 499

// loggedRequestStatus is the status to record for a request. A browser that aborts its own request (a page
// that refreshes every second cancels the refresh still in flight, a poll stops when the user navigates
// away) cancels the request context; the handler's database call then fails and it answers 5xx to a client
// that is no longer there. Nobody saw that error and nothing is wrong with the server, so it is recorded as
// a closed request and does not count as a server failure.
func loggedRequestStatus(status int, requestErr error) int {
	if status >= 500 && errors.Is(requestErr, context.Canceled) {
		return statusClientClosedRequest
	}
	return status
}

func redactingRequestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := chimw.NewWrapResponseWriter(w, r.ProtoMajor)
		defer func() {
			duration := time.Since(start)
			status := ww.Status()
			if status == 0 {
				status = http.StatusOK
			}
			status = loggedRequestStatus(status, r.Context().Err())
			slog.Info("request complete",
				"method", r.Method,
				"path", redactedRequestURI(r),
				"status", status,
				"bytes", ww.BytesWritten(),
				"duration", duration,
				"duration_ms", duration.Milliseconds(),
				"remote_addr", r.RemoteAddr,
				"page_route", requestPageRoute(r),
				"page_view", requestPageView(r),
			)
		}()
		next.ServeHTTP(ww, r)
	})
}

func requestPageView(r *http.Request) string {
	if r == nil {
		return ""
	}
	value := strings.TrimSpace(r.Header.Get("X-Maestro-Page-View"))
	if value == "" || len(value) > 64 {
		return ""
	}
	for _, char := range value {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') && (char < '0' || char > '9') && char != '-' {
			return ""
		}
	}
	return value
}

func requestPageRoute(r *http.Request) string {
	if r == nil {
		return ""
	}
	value := strings.TrimSpace(r.Header.Get("X-Maestro-Page-Route"))
	if value == "" || len(value) > 256 || !strings.HasPrefix(value, "/") || strings.ContainsAny(value, "\r\n\x00") {
		return ""
	}
	return value
}

func redactedRequestURI(r *http.Request) string {
	if r == nil || r.URL == nil {
		return ""
	}
	if strings.HasPrefix(r.URL.Path, "/api/exports/download/") {
		if r.URL.RawQuery == "" {
			return "/api/exports/download/[redacted]"
		}
		return "/api/exports/download/[redacted]?" + r.URL.RawQuery
	}
	return r.URL.RequestURI()
}

func resetMFABreakGlass(ctx context.Context, users *repository.UserRepo, sessions *repository.SessionRepo, audit *repository.AuditRepo, username string) error {
	user, err := users.GetByUsername(ctx, username)
	if err != nil {
		return fmt.Errorf("load user: %w", err)
	}
	if user == nil {
		return fmt.Errorf("user %q not found", username)
	}
	if err := users.ResetMFA(ctx, user.ID); err != nil {
		return fmt.Errorf("reset mfa: %w", err)
	}
	if err := sessions.RevokeAllForUser(ctx, user.ID); err != nil {
		return fmt.Errorf("revoke sessions: %w", err)
	}
	if audit != nil {
		_ = audit.Log(ctx, repository.AuditEntry{
			ActorName:    "break_glass",
			ActionType:   "user_mfa_reset_break_glass",
			ResourceType: "user",
			ResourceID:   &user.ID,
			Details: map[string]any{
				"username": user.Username,
			},
		})
	}
	return nil
}

func main() {
	migrateOnly := flag.Bool("migrate-only", false, "run migrations and exit")
	resetMFAUsername := flag.String("reset-mfa-username", "", "break-glass reset MFA for a username and exit")
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	cfg, err := config.Load()
	if err != nil {
		slog.Error("config error", "err", err)
		os.Exit(1)
	}
	if cfg.AWSSecretsManagerEnabled {
		slog.Info("aws secrets manager enabled", "secret_id", cfg.AWSSecretsManagerSecretID)
		if err := secrets.LoadApplicationSecretsFromAWS(context.Background(), cfg); err != nil {
			slog.Error("load aws secrets manager secret failed", "err", err)
			os.Exit(1)
		}
		slog.Info("aws secrets manager secret loaded", "secret_id", cfg.AWSSecretsManagerSecretID)
	}
	dbConnectionHostPolicy, err := netguard.NewPolicy(cfg.DBConnectionHostPolicy)
	if err != nil {
		slog.Error("config error", "err", err)
		os.Exit(1)
	}
	if dbConnectionHostPolicy.Enabled() {
		slog.Info("db connection host policy enabled", "enforcement", dbConnectionHostPolicy.Enforcement())
	}

	migrationsPath := filepath.Join("migrations")
	if _, err := os.Stat(migrationsPath); os.IsNotExist(err) {
		// When running from project root during development
		migrationsPath = filepath.Join("backend", "migrations")
	}

	if *migrateOnly || cfg.RunMigrationsOnStartup {
		slog.Info("running migrations")
		if err := db.RunMigrations(cfg.MigrationDSN, migrationsPath); err != nil {
			slog.Error("migration failed", "err", err)
			os.Exit(1)
		}
		slog.Info("migrations complete")
	} else {
		slog.Info("startup migrations disabled")
	}

	if *migrateOnly {
		return
	}

	metaDB, err := db.Open(cfg.DBDSN)
	if err != nil {
		slog.Error("db open failed", "err", err)
		os.Exit(1)
	}
	defer metaDB.Close()

	if err := db.Ping(metaDB); err != nil {
		slog.Error("db ping failed", "err", err)
		os.Exit(1)
	}

	pool.SetProfileConfigs(cfg.PoolProfiles)

	shadowValidationRawDB, err := pool.Open("mysql", cfg.DBDSN, pool.ProfileShadowMeta)
	if err != nil {
		slog.Error("shadow validation db open failed", "err", err)
		os.Exit(1)
	}
	defer shadowValidationRawDB.Close()
	shadowValidationDB := dbxFromStdlib(shadowValidationRawDB)

	ticketRepo := repository.NewTicketRepo(metaDB)
	ticketRollbackRepo := repository.NewTicketRollbackRepo(metaDB, cfg.EncryptionKey)
	binlogExportRepo := repository.NewMySQLBinlogExportRepo(metaDB, cfg.EncryptionKey)
	sessionLoopJobRepo := repository.NewSessionLoopJobRepo(metaDB, cfg.EncryptionKey)
	tableSchemaSyncRepo := repository.NewTableSchemaSyncRepo(metaDB)
	dataArchiveRepo := repository.NewDataArchiveRepo(metaDB)
	partitionPolicyRepo := repository.NewPartitionPolicyRepo(metaDB)
	auditRepo := repository.NewAuditRepo(metaDB)
	var slowQueryDB *sqlx.DB
	if cfg.SlowQueryDSN != "" {
		slowQueryDB, err = db.Open(cfg.SlowQueryDSN)
		if err != nil {
			slog.Error("slow query db open failed", "err", err)
			os.Exit(1)
		}
		slowQueryDB.SetMaxOpenConns(5)
		slowQueryDB.SetMaxIdleConns(2)
		defer slowQueryDB.Close()
		slog.Info("slow query governance enabled")
	}
	slowQueryRepo := repository.NewSlowQueryRepo(slowQueryDB)
	queryAccessRepo := repository.NewQueryAccessRepo(metaDB)
	recoveries, err := ticketRepo.RecoverExecutingTickets(context.Background())
	if err != nil {
		slog.Warn("crash recovery scan failed", "err", err)
	} else if len(recoveries) > 0 {
		slog.Warn("crash recovery: recovered executing tickets", "count", len(recoveries))
		for _, recovery := range recoveries {
			ticketID := recovery.TicketID
			slog.Warn("crash recovery: ticket execution state recovered",
				"ticket_id", ticketID,
				"status", recovery.Status,
				"reason", recovery.Reason,
				"failed_execution_ids", recovery.FailedExecutionIDs,
				"failed_executions", recovery.FailedExecutions,
			)
			if err := auditRepo.Log(context.Background(), repository.AuditEntry{
				ActorName:    "System",
				ActionType:   "ticket_execution_recovered",
				ResourceType: "ticket",
				ResourceID:   &ticketID,
				Details: map[string]any{
					"status":               string(recovery.Status),
					"reason":               recovery.Reason,
					"failed_execution_ids": recovery.FailedExecutionIDs,
					"failed_executions":    recovery.FailedExecutions,
				},
			}); err != nil {
				slog.Warn("crash recovery audit log failed", "ticket_id", ticketID, "err", err)
			}
		}
	}

	userRepo := repository.NewUserRepo(metaDB, cfg.EncryptionKey)
	sessionRepo := repository.NewSessionRepo(metaDB)
	larkLoginRepo := repository.NewLarkLoginRepo(metaDB)
	ssoLoginRepo := repository.NewSSOLoginRepo(metaDB)
	mfaChallengeRepo := repository.NewMFAChallengeRepo(metaDB)
	if strings.TrimSpace(*resetMFAUsername) != "" {
		if err := resetMFABreakGlass(context.Background(), userRepo, sessionRepo, auditRepo, strings.TrimSpace(*resetMFAUsername)); err != nil {
			slog.Error("break-glass mfa reset failed", "err", err)
			os.Exit(1)
		}
		slog.Info("break-glass mfa reset complete", "username", strings.TrimSpace(*resetMFAUsername))
		return
	}
	dbConnRepo := repository.NewDBConnectionRepo(metaDB, cfg.EncryptionKey,
		repository.WithDBConnectionHostPolicy(dbConnectionHostPolicy),
		// 連線憑證可指向 AWS Secrets Manager；填名稱時用 AWS_SM_REGION，未設定則用 SDK 預設 region。
		repository.WithDBConnectionSecretSource(secrets.NewCredentialSecretResolver(cfg.AWSSecretsManagerRegion)),
	)
	exportRepo := repository.NewExportRepo(metaDB)
	queryArtifactRepo := repository.NewQueryArtifactRepo(metaDB)
	notifRepo := repository.NewNotificationRepo(metaDB)
	whitelistRepo := repository.NewMaskingWhitelistRepo(metaDB)
	redisSensitivePrefixRepo := repository.NewRedisSensitiveKeyPrefixRepo(metaDB)
	authGroupRepo := repository.NewAuthGroupRepo(metaDB)
	settingsRepo := repository.NewSettingsRepo(metaDB, cfg.EncryptionKey)
	settingsRepo.SetEnvOverrides(cfg.SettingsEnvOverrides())
	if overridden := cfg.SettingsEnvOverrides().Keys(); len(overridden) > 0 {
		differ, err := settingsRepo.EnvOverrideDifferences(context.Background())
		if err != nil {
			slog.Warn("compare settings overridden by environment failed", "err", err)
		}
		// Environment variables win over the settings page field by field. A page value that differs is
		// ignored from now on; naming it here makes that visible.
		slog.Info("settings overridden by environment", "fields", overridden, "page_value_differs", differ)
	}
	dbMetadataRepo := repository.NewDBMetadataRepo(metaDB)
	scheduledReportRepo := repository.NewScheduledSQLReportRepo(metaDB)
	onlineDDLRepo := repository.NewOnlineDDLRepo(metaDB)
	changePlanRepo := repository.NewChangePlanRepo(metaDB)

	larkDispatcher := notification.NewDispatcher(settingsRepo, userRepo, cfg.LarkWebhookURL)
	if cfg.LarkWebhookURL != "" {
		slog.Info("lark webhook fallback enabled")
	}

	maskingRuleRepo := repository.NewMaskingRuleRepo(metaDB)
	sqlReviewRuleRepo := repository.NewSQLReviewRuleRepo(metaDB)
	eventBroker := realtime.NewBroker()

	maskingEngine, err := masking.NewEngine(cfg.EncryptionKey, masking.GlobalCache())
	if err != nil {
		slog.Error("masking engine init failed", "err", err)
		os.Exit(1)
	}

	healthH := handler.NewHealthHandler(metaDB)
	authH := handler.NewAuthHandler(userRepo, sessionRepo, auditRepo, cfg.JWTSecret, cfg.RefreshCookieSecure, cfg.MFAEnforcement, mfaChallengeRepo, larkLoginRepo, ssoLoginRepo, cfg.LarkOAuth, cfg.OIDCSSO, cfg.CloudflareSSO, settingsRepo, notifRepo, eventBroker, larkDispatcher)
	var bearerAuth middleware.BearerAuthenticators
	if cfg.OIDCBearer.Configured() {
		bearerAuth = append(bearerAuth, middleware.OIDCBearerAuth{
			Verifier:    oidcbearer.New(cfg.OIDCBearer.IssuerURL, cfg.OIDCBearer.Audiences),
			Users:       userRepo,
			Provider:    handler.OIDCProviderKey,
			RequiresMFA: authH.RequiresMFA,
			TrustsMFA:   authH.OIDCTrustsMFA,
		})
		slog.Info("oidc bearer auth enabled", "issuer", cfg.OIDCBearer.IssuerURL, "audiences", cfg.OIDCBearer.Audiences)
	}
	if cfg.CloudflareBearer.Configured() {
		bearerAuth = append(bearerAuth, middleware.OIDCBearerAuth{
			Verifier:    oidcbearer.New(cfg.CloudflareBearer.IssuerURL, cfg.CloudflareBearer.Audiences),
			Users:       userRepo,
			MatchEmail:  true,
			RequiresMFA: authH.RequiresMFA,
			TrustsMFA:   func(context.Context) (bool, error) { return false, nil },
		})
		slog.Info("cloudflare bearer auth enabled", "issuer", cfg.CloudflareBearer.IssuerURL, "audiences", cfg.CloudflareBearer.Audiences)
	}
	if cfg.CloudflareSSO.Enabled && !cfg.CloudflareSSO.Configured() {
		slog.Warn("cloudflare login is enabled but incomplete, so it stays off")
	}
	requireAuth := middleware.RequireAuth(cfg.JWTSecret, bearerAuth)

	frontendReloadH := handler.NewFrontendReloadHandler()
	slowQueryH := handler.NewSlowQueryHandler(slowQueryRepo, userRepo, auditRepo).WithExclusions(settingsRepo)
	slowQueryJobs := handler.NewSlowQueryJobs(slowQueryRepo, repository.NewSlowQueryJobRunRepo(metaDB), settingsRepo, auditRepo, larkDispatcher, cfg.AppBaseURL)
	ticketH := handler.NewTicketHandler(ticketRepo, queryAccessRepo, exportRepo, auditRepo, settingsRepo, dbConnRepo, userRepo, authGroupRepo, maskingRuleRepo, whitelistRepo, maskingEngine, sqlReviewRuleRepo, shadowValidationDB, larkDispatcher, notifRepo, eventBroker, cfg.AppBaseURL, handler.WithTicketHandlerAppEnv(cfg.AppEnv), handler.WithTicketHandlerDBMetadata(dbMetadataRepo), handler.WithTicketHandlerRollbacks(ticketRollbackRepo), handler.WithTicketHandlerShadowReadonlyPool(pool.ShadowValidationPools(), cfg.ShadowReadonlyPoolEnabled), handler.WithTicketHandlerSlowQuery(slowQueryH))
	changePlanH := handler.NewChangePlanHandler(changePlanRepo, userRepo, dbConnRepo, sqlReviewRuleRepo, auditRepo, ticketH, handler.WithChangePlanSettings(settingsRepo))
	changePlanCoordinator := handler.NewChangePlanCoordinator(changePlanRepo, ticketRepo, userRepo, ticketH, changePlanH, auditRepo)
	onlineDDLRunner := ticketH.ConfigureOnlineDDL(onlineDDLRepo, onlineddl.NewController())
	onlineDDLCtx, cancelOnlineDDL := context.WithCancel(context.Background())
	onlineDDLDone := make(chan struct{})
	if onlineDDLRunner != nil {
		go func() {
			defer close(onlineDDLDone)
			onlineDDLRunner.Start(onlineDDLCtx)
		}()
	} else {
		close(onlineDDLDone)
	}
	dbConnH := handler.NewDBConnectionHandler(dbConnRepo, userRepo, authGroupRepo, auditRepo, handler.WithDBConnectionHandlerHostPolicy(dbConnectionHostPolicy), handler.WithDBConnectionHandlerSettings(settingsRepo), handler.WithDBConnectionHandlerMetadata(dbMetadataRepo))
	exportH := handler.NewExportHandler(exportRepo, ticketRepo, dbConnRepo, userRepo, auditRepo, settingsRepo, queryAccessRepo, maskingRuleRepo, whitelistRepo, maskingEngine, notifRepo, eventBroker, larkDispatcher, cfg.AppBaseURL, cfg.JWTSecret)
	auditH := handler.NewAuditHandler(auditRepo, dbConnRepo)
	maskingRuleH := handler.NewMaskingRuleHandler(maskingRuleRepo, auditRepo, masking.GlobalCache())
	redisSensitivePrefixH := handler.NewRedisSensitiveKeyPrefixHandler(redisSensitivePrefixRepo, dbConnRepo, auditRepo)
	sqlReviewRuleH := handler.NewSQLReviewRuleHandler(sqlReviewRuleRepo, auditRepo)
	queryH := handler.NewQueryHandler(dbConnRepo, userRepo, maskingRuleRepo, auditRepo, queryArtifactRepo, ticketRepo, redisSensitivePrefixRepo, settingsRepo, queryAccessRepo, maskingEngine, whitelistRepo, notifRepo, eventBroker, larkDispatcher, cfg.AppBaseURL, cfg.JWTSecret)
	userH := handler.NewUserHandler(userRepo, authGroupRepo, sessionRepo, auditRepo, dbConnRepo)
	queryAccessAdminH := handler.NewQueryAccessAdminHandler(queryAccessRepo, userRepo, authGroupRepo, dbConnRepo, auditRepo)
	metadataH := handler.NewMetadataHandler(dbConnRepo, userRepo)
	authGroupH := handler.NewAuthGroupHandler(authGroupRepo, userRepo, auditRepo)
	notifH := handler.NewNotificationHandler(notifRepo, ticketRepo)
	eventStreamH := handler.NewEventStreamHandler(eventBroker)
	whitelistH := handler.NewMaskingWhitelistHandler(dbConnRepo, whitelistRepo, auditRepo)
	larkCardCallbackManager := handler.NewLarkCardCallbackManager(settingsRepo, ticketH)
	if err := larkCardCallbackManager.Reload(context.Background()); err != nil {
		slog.Warn("lark card callback manager startup reload failed", "err", err)
	}
	settingsH := handler.NewSettingsHandler(
		settingsRepo,
		userRepo,
		authGroupRepo,
		dbConnRepo,
		auditRepo,
		handler.WithSettingsHandlerAppEnv(cfg.AppEnv),
		handler.WithSettingsHandlerLarkCallbackReloader(larkCardCallbackManager),
		handler.WithSettingsHandlerOnlineDDLAdapters(handler.OnlineDDLToolAdapters()),
		handler.WithSettingsHandlerPTArchiverPath(dataarchive.BinaryPath),
		handler.WithSettingsHandlerBundledToolVersions(cfg.BundledGhostVersion, cfg.BundledPerconaToolkitVersion),
	)
	dataArchiveH := handler.NewDataArchiveHandler(settingsRepo, dbConnRepo, userRepo, dataArchiveRepo, auditRepo, eventBroker, dataarchive.BinaryPath)
	partitionPolicyH := handler.NewPartitionPolicyHandler(partitionPolicyRepo, dbConnRepo, userRepo, settingsRepo, auditRepo)
	// One shared answer for the page, the pre-run check and the runner.
	ptArchiverReadiness := dataarchive.KnownReadiness(cfg.BundledPerconaToolkitVersion)
	dataArchiveH.UseToolReadiness(ptArchiverReadiness)
	dbMetadataH := handler.NewDBMetadataHandler(dbMetadataRepo, dbConnRepo, settingsRepo)
	binlogExportH := handler.NewMySQLBinlogExportHandler(binlogExportRepo, dbConnRepo, userRepo, auditRepo, settingsRepo, eventBroker)
	sessionManagementService := sessionmanagement.NewService(sessionmanagement.NewAWSDiscoverer(), dbConnectionHostPolicy)
	sessionManagementH := handler.NewSessionManagementHandler(dbConnRepo, userRepo, settingsRepo, sessionManagementService, auditRepo, sessionLoopJobRepo)
	tableSchemaH := handler.NewTableSchemaHandler(dbConnRepo, userRepo, auditRepo, tableSchemaSyncRepo, eventBroker)
	scheduledReportH := handler.NewScheduledSQLReportHandler(scheduledReportRepo, dbConnRepo, userRepo, queryAccessRepo, maskingRuleRepo, whitelistRepo, ticketRepo, maskingEngine, auditRepo, larkDispatcher)
	inventoryJob := job.NewDBMetadataInventoryJob(settingsRepo, dbMetadataRepo, logger)
	objectJob := job.NewDBMetadataObjectJob(settingsRepo, dbConnRepo, dbMetadataRepo, logger)
	accountJob := job.NewDBMetadataAccountJob(settingsRepo, dbConnRepo, dbMetadataRepo, logger)
	binlogExportWorker := binlogexport.NewWorker(binlogExportRepo, dbConnRepo, settingsRepo, logger)
	binlogExportWorker.OnJobChanged(binlogExportH.NotifyJobChanged)
	sessionLoopWorker := sessionmanagement.NewLoopWorker(sessionLoopJobRepo, dbConnRepo, settingsRepo, sessionManagementService, auditRepo, logger)
	tableSchemaSyncWorker := tableschema.NewSyncWorker(tableSchemaSyncRepo, dbConnRepo, auditRepo, logger)
	tableSchemaSyncWorker.OnJobChanged(tableSchemaH.NotifySyncJobChanged)

	// Background scheduler: poll every 30s for due scheduled tickets
	go runScheduler(ticketRepo, dbConnRepo, ticketH)
	go runAuthCleanup(sessionRepo, larkLoginRepo, ssoLoginRepo, mfaChallengeRepo)
	go runScheduledSQLReportScheduler(scheduledReportH)
	go runSlowQueryJobScheduler(slowQueryJobs)
	go inventoryJob.Start(context.Background())
	go objectJob.Start(context.Background())
	go accountJob.Start(context.Background())
	go binlogExportWorker.Start(context.Background())
	go sessionLoopWorker.Start(context.Background())
	go tableSchemaSyncWorker.Start(context.Background())
	dataArchiveCtx, cancelDataArchive := context.WithCancel(context.Background())
	dataArchiveDone := make(chan struct{})
	dataArchiveRunner := dataarchive.NewRunner(dataArchiveRepo, dataarchive.BinaryPath, dbConnRepo.GetByID, dbConnRepo)
	dataArchiveRunner.UseToolReadiness(ptArchiverReadiness)
	dataArchiveRunner.OnRunChanged(dataArchiveH.NotifyRunChanged)
	go func() {
		defer close(dataArchiveDone)
		dataArchiveRunner.Start(dataArchiveCtx)
	}()
	go handler.RunDataArchiveScheduler(dataArchiveCtx, dataArchiveH)
	go changePlanCoordinator.Start(context.Background())
	go partitionPolicyH.Start(context.Background())

	r := chi.NewRouter()
	r.Use(middleware.SecurityHeaders(cfg.AppEnv == "production"))
	r.Use(chimw.RequestID)
	r.Use(chimw.RealIP)
	r.Use(redactingRequestLogger)
	r.Use(chimw.Recoverer)
	r.Use(timeoutExceptLongLivedPaths(requestTimeout))

	r.Route("/api", func(r chi.Router) {
		r.Get("/health", healthH.ServeHTTP)
		r.Post("/frontend/reload-events", frontendReloadH.ReportReload)

		r.Get("/setup/status", authH.SetupStatus)
		r.Post("/setup", authH.Setup)
		r.Post("/lark/cards/callback", ticketH.LarkCardCallback)
		r.With(
			requireAuth,
			middleware.RequireActiveUser(userRepo),
			middleware.InjectPermissions(userRepo),
		).Get("/dashboard", ticketH.Dashboard)
		r.Route("/auth", func(r chi.Router) {
			r.Post("/login", authH.Login)
			r.Get("/lark/login/start", authH.StartLarkLogin)
			r.Get("/lark/login/callback", authH.CompleteLarkLogin)
			r.Post("/lark/login/result/consume", authH.ConsumeLarkLoginResult)
			r.Get("/sso/providers", authH.ListSSOProviders)
			r.Get("/sso/start", authH.StartSSOLogin)
			r.Get("/sso/callback", authH.CompleteSSOLogin)
			r.Post("/sso/login/result/consume", authH.ConsumeSSOLoginResult)
			r.Post("/mfa/verify", authH.VerifyMFA)
			r.Post("/refresh", authH.Refresh)
			r.With(
				requireAuth,
				middleware.RequireActiveUser(userRepo),
				middleware.InjectPermissions(userRepo),
			).Get("/me", authH.Me)
			r.With(
				requireAuth,
				middleware.RequireActiveUser(userRepo),
			).Post("/logout", authH.Logout)
			r.With(
				requireAuth,
				middleware.RequireActiveUser(userRepo),
			).Get("/sessions", authH.ListSessions)
			r.With(
				requireAuth,
				middleware.RequireActiveUser(userRepo),
			).Delete("/sessions", authH.RevokeSessions)
			r.With(
				requireAuth,
				middleware.RequireActiveUser(userRepo),
			).Delete("/sessions/{id}", authH.RevokeSession)
		})

		r.Route("/account", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))
			r.Get("/access-scopes", ticketH.AccountAccessScopes)
		})

		// Agent accounts are kept out of the features that are not checked against the person who asked.
		noAgentExport := middleware.RejectAgentAccounts("Agent accounts cannot export data: an export hands over a whole result set and is not checked against the person who asked. The asker can request the export themselves in the SQL Editor.")
		noAgentAdminMode := middleware.RejectAgentAccounts("Agent accounts cannot use admin mode: it runs statements with the read-write account and is not checked against the person who asked. A DBA has to do this on the platform.")
		noAgentSensitiveAccess := middleware.RejectAgentAccounts("Agent accounts cannot request sensitive data access: only an asker's own approval lifts masking, and only in a private chat. The asker can request it themselves in the SQL Editor (Sensitive Access).")
		noAgentScheduledReports := middleware.RejectAgentAccounts("Agent accounts cannot create or change scheduled reports: a report keeps running and sending data with nobody asking. A person with the permission has to set it up on the platform.")

		r.Route("/exports", func(r chi.Router) {
			r.With(
				requireAuth,
				middleware.RequireActiveUser(userRepo),
				noAgentExport,
				middleware.InjectPermissions(userRepo),
				middleware.RequirePermission("sql_editor.export"),
			).Post("/", exportH.Create)
			r.With(
				requireAuth,
				middleware.RequireActiveUser(userRepo),
				noAgentExport,
				middleware.InjectPermissions(userRepo),
			).Get("/download/{token}", exportH.Download)
			r.With(
				requireAuth,
				middleware.RequireActiveUser(userRepo),
				noAgentExport,
				middleware.InjectPermissions(userRepo),
			).Get("/{id}/download", exportH.DownloadByID)
		})

		r.Route("/binlog-exports", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))
			r.With(middleware.RequirePermission("binlog_exports.read")).Get("/", binlogExportH.List)
			r.With(middleware.RequirePermission("binlog_exports.read")).Get("/connections", binlogExportH.Connections)
			r.With(middleware.RequirePermission("binlog_exports.read")).Get("/connections/{connectionID}/binlogs", binlogExportH.ListBinlogs)
			r.With(middleware.RequirePermission("binlog_exports.read")).Post("/connections/{connectionID}/binlogs/timestamps", binlogExportH.ProbeBinlogTimestamps)
			r.With(middleware.RequirePermission("binlog_exports.read")).Get("/connections/{connectionID}/databases", binlogExportH.ListDatabases)
			r.With(middleware.RequirePermission("binlog_exports.read")).Get("/connections/{connectionID}/tables", binlogExportH.ListTables)
			r.With(middleware.RequirePermission("binlog_exports.execute")).Post("/", binlogExportH.Create)
			r.With(middleware.RequirePermission("binlog_exports.read")).Get("/{id}", binlogExportH.Get)
			r.With(middleware.RequirePermission("binlog_exports.execute")).Post("/{id}/cancel", binlogExportH.Cancel)
			r.With(middleware.RequirePermission("binlog_exports.execute")).Post("/{id}/retry", binlogExportH.Retry)
			r.With(middleware.RequirePermission("binlog_exports.read")).Get("/{id}/artifacts/{kind}", binlogExportH.DownloadArtifact)
			r.With(middleware.RequirePermission("binlog_exports.read")).Get("/{id}/artifacts/{kind}/preview", binlogExportH.PreviewArtifact)
		})

		r.Route("/dba-tools/session-management", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))
			r.With(middleware.RequirePermission("db_sessions.read")).Get("/connections", sessionManagementH.Connections)
			r.With(middleware.RequirePermission("db_sessions.read")).Get("/aws/clusters", sessionManagementH.AWSClusters)
			r.With(middleware.RequirePermission("db_sessions.read")).Get("/aws/topology", sessionManagementH.AWSTopology)
			r.With(middleware.RequirePermission("db_sessions.read")).Post("/sessions", sessionManagementH.Sessions)
			r.With(middleware.RequirePermission("db_sessions.kill")).Post("/sessions/{id}/cancel", sessionManagementH.CancelSession)
			r.With(middleware.RequirePermission("db_sessions.kill")).Post("/sessions/{id}/terminate", sessionManagementH.TerminateSession)
			r.With(middleware.RequirePermission("db_sessions.kill")).Post("/prefix/preview", sessionManagementH.PreviewPrefix)
			r.With(middleware.RequirePermission("db_sessions.kill")).Post("/prefix/cancel", sessionManagementH.CancelPrefix)
			r.With(middleware.RequirePermission("db_sessions.read")).Get("/loop-jobs", sessionManagementH.ListLoopJobs)
			r.With(middleware.RequirePermission("db_sessions.loop_kill")).Post("/loop-jobs", sessionManagementH.CreateLoopJob)
			r.With(middleware.RequirePermission("db_sessions.loop_kill")).Post("/loop-jobs/{id}/stop", sessionManagementH.StopLoopJob)
		})

		r.Route("/dba-tools/table-schemas", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))
			r.With(middleware.RequirePermission("table_schemas.read")).Get("/connections", tableSchemaH.Connections)
			r.With(middleware.RequirePermission("table_schemas.read")).Get("/connections/{connectionID}/databases", tableSchemaH.Databases)
			r.With(middleware.RequirePermission("table_schemas.read")).Get("/connections/{connectionID}/tables", tableSchemaH.Tables)
			r.With(middleware.RequirePermission("table_schemas.read")).Post("/export/preview", tableSchemaH.ExportPreview)
			r.With(middleware.RequirePermission("table_schemas.read")).Post("/export", tableSchemaH.Export)
			r.With(middleware.RequirePermission("table_schemas.sync")).Post("/sync/preview", tableSchemaH.SyncPreview)
			r.With(middleware.RequirePermission("table_schemas.sync")).Post("/sync/jobs", tableSchemaH.CreateSyncJob)
			r.With(middleware.RequirePermission("table_schemas.read")).Get("/sync/jobs", tableSchemaH.ListSyncJobs)
			r.With(middleware.RequirePermission("table_schemas.read")).Get("/sync/jobs/{id}", tableSchemaH.GetSyncJob)
			r.With(middleware.RequirePermission("table_schemas.sync")).Post("/sync/jobs/{id}/cancel", tableSchemaH.CancelSyncJob)
			r.With(middleware.RequirePermission("table_schemas.sync")).Post("/sync/jobs/{id}/retry", tableSchemaH.RetrySyncJob)
		})

		r.Route("/dba-tools/partition-policies", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))
			r.With(middleware.RequirePermission("partition_policies.read")).Get("/", partitionPolicyH.List)
			r.With(middleware.RequirePermission("partition_policies.read")).Get("/{id}/runs", partitionPolicyH.Runs)
			r.With(middleware.RequirePermission("partition_policies.manage")).Post("/preview", partitionPolicyH.Preview)
			r.With(middleware.RequirePermission("partition_policies.manage")).Post("/", partitionPolicyH.Create)
			r.With(middleware.RequirePermission("partition_policies.manage")).Put("/{id}", partitionPolicyH.Update)
			r.With(middleware.RequirePermission("partition_policies.manage")).Delete("/{id}", partitionPolicyH.Delete)
			r.With(middleware.RequirePermission("partition_policies.manage")).Post("/{id}/run", partitionPolicyH.Run)
			r.With(middleware.RequirePermission("partition_policies.manage")).Post("/{id}/drop-expired", partitionPolicyH.DropExpired)
		})

		r.Route("/dba-tools/data-archive", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))
			r.With(middleware.RequirePermission("data_archive.read")).Get("/readiness", dataArchiveH.Readiness)
			r.With(middleware.RequirePermission("data_archive.read")).Get("/connections", dataArchiveH.Connections)
			r.With(middleware.RequirePermission("data_archive.read")).Get("/connections/{connectionID}/databases", dataArchiveH.Databases)
			r.With(middleware.RequirePermission("data_archive.read")).Get("/connections/{connectionID}/tables", dataArchiveH.Tables)
			r.With(middleware.RequirePermission("data_archive.read")).Get("/connections/{connectionID}/indexes", dataArchiveH.Indexes)
			r.With(middleware.RequirePermission("data_archive.execute")).Post("/preview", dataArchiveH.Preview)
			r.With(middleware.RequirePermission("data_archive.read")).Get("/tasks", dataArchiveH.ListTasks)
			r.With(middleware.RequirePermission("data_archive.execute")).Post("/tasks", dataArchiveH.CreateTask)
			r.With(middleware.RequirePermission("data_archive.read")).Get("/tasks/{id}", dataArchiveH.GetTask)
			r.With(middleware.RequirePermission("data_archive.execute")).Put("/tasks/{id}", dataArchiveH.UpdateTask)
			r.With(middleware.RequirePermission("data_archive.execute")).Post("/tasks/{id}/activate", dataArchiveH.SetTaskActive(true))
			r.With(middleware.RequirePermission("data_archive.execute")).Post("/tasks/{id}/deactivate", dataArchiveH.SetTaskActive(false))
			r.With(middleware.RequirePermission("data_archive.execute")).Delete("/tasks/{id}", dataArchiveH.DeleteTask)
			r.With(middleware.RequirePermission("data_archive.execute")).Post("/tasks/{id}/runs", dataArchiveH.StartRun)
			r.With(middleware.RequirePermission("data_archive.read")).Get("/runs/{id}", dataArchiveH.GetRun)
			r.With(middleware.RequirePermission("data_archive.read")).Get("/runs/{id}/events", dataArchiveH.ListRunEvents)
			r.With(middleware.RequirePermission("data_archive.execute")).Post("/runs/{id}/stop", dataArchiveH.StopRun)
		})

		r.Route("/dba-tools/slow-queries", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))
			r.With(middleware.RequirePermission("slow_query.read")).Get("/status", slowQueryH.Status)
			r.With(middleware.RequirePermission("slow_query.read")).Get("/summary", slowQueryH.Summary)
			r.With(middleware.RequirePermission("slow_query.read")).Get("/trend", slowQueryH.Trend)
			r.With(middleware.RequirePermission("slow_query.read")).Get("/daily-new", slowQueryH.DailyNew)
			r.With(middleware.RequirePermission("slow_query.read")).Get("/clusters", slowQueryH.Clusters)
			r.With(middleware.RequirePermission("slow_query.read")).Get("/patterns", slowQueryH.ListPatterns)
			r.With(middleware.RequirePermission("slow_query.read")).Get("/patterns/{hash}", slowQueryH.GetPattern)
			r.With(middleware.RequirePermission("slow_query.read")).Get("/patterns/{hash}/trend", slowQueryH.PatternTrend)
			r.With(middleware.RequirePermission("slow_query.write")).Patch("/patterns/{hash}", slowQueryH.UpdatePattern)
			r.With(middleware.RequirePermission("slow_query.read")).Get("/jobs/runs", slowQueryJobs.ListRuns)
			r.With(middleware.RequirePermission("slow_query.write")).Post("/jobs/rollup", slowQueryJobs.TriggerRollup)
			r.With(middleware.RequirePermission("slow_query.read")).Get("/jobs/digest/{kind}/preview", slowQueryJobs.PreviewDigest)
			r.With(middleware.RequirePermission("slow_query.write")).Post("/jobs/digest/{kind}/send", slowQueryJobs.SendDigest)
		})

		r.Route("/db-connections", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))

			r.With(requireDBConnectionsRead).Get("/", dbConnH.List)
			r.With(requireDBConnectionsRead).Get("/bindings", dbConnH.BindingsBatch)
			r.With(requireDBConnectionsRead).Get("/{id}/bindings", dbConnH.Bindings)
			r.With(requireDBConnectionsOverview).Get("/{id}/overview", dbConnH.Overview)
			r.With(requireDBConnectionsDatabases).Get("/{id}/databases", dbConnH.Databases)
			r.With(requireDBConnectionsAccounts).Get("/{id}/accounts", dbConnH.Accounts)
			r.With(requireDBConnectionsWrite).Post("/", dbConnH.Create)
			r.With(requireDBConnectionsWrite).Post("/credential-secrets/test", dbConnH.TestCredentialSecret)
			r.With(requireDBConnectionsWrite).Patch("/{id}", dbConnH.Patch)
			r.With(requireDBConnectionsWrite).Post("/{id}/test", dbConnH.Test)
			r.With(requireDBConnectionsWrite).Post("/{id}/test-rollback", dbConnH.TestRollbackCapability)
			r.With(requireDBConnectionsWrite).Delete("/{id}", dbConnH.Delete)
		})

		r.Route("/audit-logs", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))
			r.With(requireAuditLogsRead).Get("/", auditH.List)
			r.With(requireAuditLogsWrite).Get("/export", auditH.Export)
		})

		r.Route("/users", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))
			r.With(requireUsersRead).Get("/", userH.List)
			r.With(requireUsersRead).Get("/db-connections", userH.ListDBConnections)
			r.With(requireUsersRead).Get("/query-access-rules", queryAccessAdminH.List)
			r.With(requireUsersWrite).Post("/query-access-rules", queryAccessAdminH.Create)
			r.With(requireUsersWrite).Post("/query-access-rules/batch", queryAccessAdminH.CreateBatch)
			r.With(requireUsersWrite).Put("/query-access-rules/{id}", queryAccessAdminH.Update)
			r.With(requireUsersWrite).Post("/query-access-rules/{id}/revoke", queryAccessAdminH.Revoke)
			r.With(requireUsersWrite).Post("/", userH.Create)
			r.With(requireUsersRead).Get("/{id}", userH.Get)
			r.With(requireUsersRead).Get("/{id}/sessions", userH.ListSessions)
			r.With(requireUsersWrite).Delete("/{id}/sessions", userH.RevokeSessions)
			r.With(requireUsersWrite).Delete("/{id}/sessions/{sessionID}", userH.RevokeSession)
			r.With(requireUsersWrite).Post("/{id}/mfa/reset", userH.ResetMFA)
			r.With(requireUsersWrite).Patch("/{id}", userH.Patch)
			r.With(requireUsersWrite).Delete("/{id}", userH.Delete)
			r.With(requireUsersWrite).Post("/{id}/memberships", userH.AddMembership)
			r.With(requireUsersWrite).Delete("/{id}/memberships/{group}", userH.RemoveMembership)
			r.With(requireUsersWrite).Post("/{id}/permissions", userH.AddDirectPermission)
			r.With(requireUsersWrite).Delete("/{id}/permissions/{permissionKey}", userH.RemoveDirectPermission)
			r.With(requireUsersWrite).Post("/{id}/db-connections", userH.AddDirectDBConnection)
			r.With(requireUsersWrite).Delete("/{id}/db-connections/{connID}", userH.RemoveDirectDBConnection)
		})

		r.Route("/settings", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))
			r.With(requireSettingsRead).Get("/", settingsH.Get)
			r.With(requireSettingsRead).Get("/slow-query", slowQueryJobs.GetSettings)
			r.With(requireSettingsWrite).Put("/slow-query", slowQueryJobs.UpdateSettings)
			r.With(requireSettingsRead).Get("/db-connections", settingsH.ListDBConnections)
			r.With(requireSettingsRead).Get("/users", settingsH.ListUsers)
			r.With(requireSettingsRead).Get("/approval-resolution", settingsH.ApprovalResolution)
			r.With(requireSettingsRead).Get("/workflow-rules", settingsH.ListWorkflowRules)
			r.With(requireSettingsWrite).Put("/workflow-rules", settingsH.ReplaceWorkflowRules)
			r.With(requireSettingsRead).Post("/workflow-rules/preview", settingsH.PreviewWorkflowRule)
			r.With(requireSettingsRead).Post("/workflow-rules/effective-preview", settingsH.PreviewWorkflowRules)
			r.With(requireSettingsRead).Post("/workflow-rules/simulate", settingsH.SimulateWorkflowRule)
			r.With(requireSettingsWrite).Patch("/", settingsH.Patch)
		})

		r.Route("/db-metadata", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))
			r.With(requireDBMetadataRead).Get("/inventory", dbMetadataH.ListInventory)
			r.With(requireDBMetadataRead).Get("/objects", dbMetadataH.ListObjects)
			r.With(requireDBMetadataRead).Get("/partitions", dbMetadataH.ListPartitions)
		})

		r.Route("/auth-groups", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))
			r.With(requireUsersRead).Get("/", authGroupH.List)
			r.With(requireUsersWrite).Post("/", authGroupH.Create)
			r.With(requireUsersRead).Get("/{group}", authGroupH.Get)
			r.With(requireUsersWrite).Patch("/{group}", authGroupH.Patch)
			r.With(requireUsersWrite).Delete("/{group}", authGroupH.Delete)
			r.With(requireUsersWrite).Post("/{group}/permissions", authGroupH.AddPermission)
			r.With(requireUsersWrite).Delete("/{group}/permissions/{permissionKey}", authGroupH.RemovePermission)
			r.With(requireUsersWrite).Post("/{group}/db-connections", authGroupH.AddDBConnection)
			r.With(requireUsersWrite).Delete("/{group}/db-connections/{connID}", authGroupH.RemoveDBConnection)
		})

		r.Route("/masking-rules", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))
			r.With(requireMaskingRulesRead).Get("/redis-prefixes", redisSensitivePrefixH.List)
			r.With(requireMaskingRulesWrite).Post("/redis-prefixes", redisSensitivePrefixH.Create)
			r.With(requireMaskingRulesWrite).Patch("/redis-prefixes/{id}", redisSensitivePrefixH.Patch)
			r.With(requireMaskingRulesWrite).Delete("/redis-prefixes/{id}", redisSensitivePrefixH.Delete)
			r.With(requireMaskingRulesRead).Get("/", maskingRuleH.List)
			r.With(requireMaskingRulesWrite).Post("/", maskingRuleH.Create)
			r.With(requireMaskingRulesWrite).Patch("/{id}", maskingRuleH.Patch)
			r.With(requireMaskingRulesWrite).Delete("/{id}", maskingRuleH.Delete)
		})

		r.Route("/masking-whitelist", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))
			r.With(requireMaskingRulesRead).Get("/", whitelistH.List)
			r.With(requireMaskingRulesRead).Get("/connections", whitelistH.ListConnections)
			r.With(requireMaskingRulesRead).Get("/connections/{id}/metadata", whitelistH.ListMetadata)
			r.With(requireMaskingRulesRead).Get("/connections/{id}/metadata/{schema}/{table}/columns", whitelistH.ListColumns)
			r.With(requireMaskingRulesWrite).Post("/", whitelistH.Create)
			r.With(requireMaskingRulesWrite).Patch("/{id}", whitelistH.Patch)
			r.With(requireMaskingRulesWrite).Delete("/{id}", whitelistH.Delete)
		})

		r.Route("/sql-review-rules", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))
			r.With(requireSQLReviewRead).Get("/", sqlReviewRuleH.List)
			r.With(requireSQLReviewWrite).Patch("/{name}", sqlReviewRuleH.Patch)
		})

		r.Route("/query", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))
			r.With(requireSQLEditorQuery).Get("/connections", queryH.ListConnections)
			r.With(requireSQLEditorRead).Get("/constraints", queryH.Constraints)
			r.With(requireSQLEditorQuery).Post("/", queryH.Execute)
			r.With(requireSQLEditorQuery).Post("/cancel", queryH.Cancel)
			r.With(requireSQLEditorQuery).Get("/agent/access", queryH.AgentAccess)
			r.With(noAgentAdminMode, requireSQLEditorAdmin).Post("/admin/activate", queryH.ActivateAdminMode)
			r.With(noAgentAdminMode, requireSQLEditorAdmin).Post("/admin/execute", queryH.ExecuteAdmin)
			r.With(noAgentSensitiveAccess, requireSQLEditorSensitiveApply).Post("/sensitive-access", queryH.CreateSensitiveAccessTicket)
			r.With(requireSQLEditorQuery).Get("/history", queryH.ListHistory)
			r.With(requireSQLEditorQuery).Get("/saved-queries", queryH.ListSavedQueries)
			r.With(requireSQLEditorQuery).Post("/saved-queries", queryH.CreateSavedQuery)
			r.With(requireSQLEditorQuery).Delete("/saved-queries/{id}", queryH.DeleteSavedQuery)
		})

		r.Route("/scheduled-sql-reports", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))
			r.With(requireScheduledSQLReportsRead).Get("/", scheduledReportH.List)
			r.With(requireScheduledSQLReportsRead).Get("/connections", scheduledReportH.ListConnections)
			r.With(requireScheduledSQLReportsRead).Get("/recipients", scheduledReportH.ListRecipients)
			r.With(noAgentScheduledReports, requireScheduledSQLReportsWrite).Post("/", scheduledReportH.Create)
			r.With(requireScheduledSQLReportsRead).Get("/{id}", scheduledReportH.Get)
			r.With(noAgentScheduledReports, requireScheduledSQLReportsWrite).Patch("/{id}", scheduledReportH.Update)
			r.With(requireScheduledSQLReportsWrite).Delete("/{id}", scheduledReportH.Delete)
		})

		r.Route("/db-connections/{id}/metadata", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))
			r.With(requireSQLEditorQuery).Get("/", metadataH.Tables)
			r.With(requireSQLEditorQuery).Get("/search-index", metadataH.SearchIndex)
			r.With(requireSQLEditorQuery).Get("/{schema}/{table}/columns", metadataH.Columns)
			r.With(requireSQLEditorQuery).Get("/{schema}/{table}/definition", metadataH.Definition)
		})

		r.Route("/tickets", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))

			r.With(requireTicketsRead).Get("/", ticketH.List)
			r.With(requireTicketsRead).Get("/workflow-dashboard-summary", ticketH.WorkflowDashboardSummary)
			r.With(requireTicketsApply).Get("/connections", ticketH.ListConnections)
			r.With(requireTicketsApply).Get("/connections/{id}/databases", ticketH.ListDatabases)
			r.With(requireTicketsApply).Post("/review", ticketH.ReviewSQL)
			r.With(requireSettingsWrite).Post("/retry-workflow-resolution-batch", ticketH.RetryWorkflowResolutionBatch)
			r.With(requireTicketsApply).Post("/", ticketH.Create)

			r.Route("/{id}", func(r chi.Router) {
				r.With(requireTicketsRead).Get("/", ticketH.Get)
				r.With(requireTicketsRead).Get("/progress", ticketH.Progress)
				r.With(requireTicketsExecute).Post("/online-ddl/dry-run", ticketH.OnlineDDLDryRun)
				r.With(requireTicketsExecute).Get("/online-ddl/readiness", ticketH.OnlineDDLReadiness)
				r.With(requireTicketsRead).Get("/execution-plan", ticketH.GetExecutionPlan)
				r.With(requireTicketsExecute).Put("/execution-plan/items/{executionID}", ticketH.UpdateExecutionPlanItem)
				r.With(requireTicketsExecute).Post("/execution-plan/confirm", ticketH.ConfirmExecutionPlan)
				r.With(requireTicketsRead).Get("/executions/{executionID}/online-ddl", ticketH.GetOnlineDDL)
				r.With(requireTicketsExecute).Post("/executions/{executionID}/online-ddl/pause", ticketH.PauseOnlineDDL)
				// Resuming a paused tool or changing how it runs continues the change, so like Execute it needs a
				// person in a web session; pausing and cancelling stay open to API tokens (they stop the change).
				r.With(requireTicketsExecute, middleware.RequireInteractiveSession("resume online DDL")).Post("/executions/{executionID}/online-ddl/resume", ticketH.ResumeOnlineDDL)
				r.With(requireTicketsExecute).Post("/executions/{executionID}/online-ddl/cancel", ticketH.CancelOnlineDDL)
				r.With(requireTicketsExecute, middleware.RequireInteractiveSession("change online DDL parameters")).Patch("/executions/{executionID}/online-ddl/runtime-parameters", ticketH.TuneOnlineDDL)
				r.With(requireTicketWorkflowReview).Post("/approve", ticketH.Approve)
				r.With(requireTicketWorkflowReject).Post("/reject", ticketH.Reject)
				r.With(requireTicketsApply).Post("/withdraw", ticketH.Withdraw)
				r.With(requireSensitiveReview).Post("/revoke", ticketH.Revoke)
				r.With(requireTicketsExecute, middleware.RequireInteractiveSession("execute ticket")).Post("/execute", ticketH.Execute)
				r.With(requireTicketsExecute).Post("/stop", ticketH.Stop)
				r.With(requireTicketsExecute, middleware.RequireInteractiveSession("execute statement")).Post("/executions/{executionID}/execute", ticketH.ExecuteStatement)
				r.With(requireTicketsExecute).Post("/executions/{executionID}/stop", ticketH.StopStatement)
				r.With(requireTicketsExecute, middleware.RequireInteractiveSession("retry statement")).Post("/executions/{executionID}/retry-lock-wait", ticketH.RetryStatementLockWait)
				r.With(requireTicketsExecute, middleware.RequireInteractiveSession("retry statement")).Post("/executions/{executionID}/retry", ticketH.RetryStatement)
				r.With(requireTicketsExecute).Post("/ddl-precheck", ticketH.DDLPrecheck)
				r.With(requireTicketsExecute).Post("/ddl-stats-warmup", ticketH.DDLStatsWarmup)
				r.With(requireTicketsApply).Get("/rollbacks/preview", ticketH.PreviewRollbackTicket)
				r.With(requireTicketsApply).Post("/rollbacks/create-ticket", ticketH.CreateRollbackTicketFromSelection)
				r.With(requireTicketsApply).Post("/rollbacks/{rollbackID}/create-ticket", ticketH.CreateRollbackTicket)
				r.With(requireTicketsApply).Get("/rollbacks/{rollbackID}/sql", ticketH.RollbackSQL)
				r.With(requireSettingsWrite).Post("/retry-workflow-resolution", ticketH.RetryWorkflowResolution)
			})
		})

		r.Route("/change-plans", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))
			r.Use(requireTicketsApply)
			r.Get("/", changePlanH.List)
			r.Post("/preview", changePlanH.Preview)
			r.Post("/", changePlanH.Create)
			r.Get("/{id}", changePlanH.Get)
			r.Get("/{id}/continuation", changePlanH.Continuation)
			r.Patch("/{id}", changePlanH.Update)
			r.Post("/{id}/submit", changePlanH.Submit)
			r.Post("/{id}/withdraw", changePlanH.Withdraw)
			r.Post("/{id}/retry", changePlanH.Retry)
			r.Post("/{id}/cancel", changePlanH.Cancel)
		})

		r.Route("/notifications", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Use(middleware.InjectPermissions(userRepo))
			r.Get("/", notifH.List)
			r.Get("/summary", notifH.Summary)
			r.Post("/read-all", notifH.MarkAllRead)
			r.Post("/{id}/read", notifH.MarkRead)
		})

		r.Route("/events", func(r chi.Router) {
			r.Use(requireAuth)
			r.Use(middleware.RequireActiveUser(userRepo))
			r.Get("/stream", eventStreamH.Stream)
		})
	})
	registerStaticFiles(r, cfg.StaticDir)

	srv := &http.Server{
		Addr:         fmt.Sprintf(":%s", cfg.Port),
		Handler:      r,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: writeTimeout,
		IdleTimeout:  60 * time.Second,
	}

	go func() {
		slog.Info("server starting", "port", cfg.Port)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server error", "err", err)
			os.Exit(1)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGTERM, syscall.SIGINT)
	<-quit

	slog.Info("shutting down")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	shutdownErr := make(chan error, 1)
	go func() {
		shutdownErr <- srv.Shutdown(ctx)
	}()
	larkCardCallbackManager.Stop()
	cancelOnlineDDL()
	cancelDataArchive()
	ticketH.CancelActiveExecutionsForShutdown(ctx)
	select {
	case <-onlineDDLDone:
	case <-ctx.Done():
		slog.Warn("online ddl runner shutdown timed out")
	}
	select {
	case <-dataArchiveDone:
	case <-ctx.Done():
		slog.Warn("data archive runner shutdown timed out")
	}
	if err := <-shutdownErr; err != nil {
		slog.Warn("server shutdown failed", "err", err)
	}
}

func dbxFromStdlib(raw *sql.DB) *sqlx.DB {
	return sqlx.NewDb(raw, "mysql")
}

func registerStaticFiles(r chi.Router, staticDir string) {
	staticDir = strings.TrimSpace(staticDir)
	if staticDir == "" {
		return
	}

	fileServer := http.FileServer(http.Dir(staticDir))
	indexPath := filepath.Join(staticDir, "index.html")
	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasPrefix(req.URL.Path, "/api/") {
			http.NotFound(w, req)
			return
		}

		requested := filepath.Clean(strings.TrimPrefix(req.URL.Path, "/"))
		isAssetRequest := strings.HasPrefix(req.URL.Path, "/assets/")
		if requested != "." && !strings.HasPrefix(requested, "..") {
			fullPath := filepath.Join(staticDir, requested)
			if info, err := os.Stat(fullPath); err == nil && !info.IsDir() {
				setStaticCacheHeaders(w, req.URL.Path)
				if requested == "index.html" {
					http.ServeFile(w, req, indexPath)
					return
				}
				fileServer.ServeHTTP(w, req)
				return
			}
		}

		if isAssetRequest {
			http.NotFound(w, req)
			return
		}

		setStaticCacheHeaders(w, "index.html")
		http.ServeFile(w, req, indexPath)
	})
}

func setStaticCacheHeaders(w http.ResponseWriter, urlPath string) {
	if strings.HasPrefix(urlPath, "/assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
}

const (
	// How long a revoked or expired session row is kept. Refresh tokens live 7
	// days, so after this a replayed token is long expired anyway.
	sessionRetention = 30 * 24 * time.Hour
	// Lark/SSO login attempts and MFA challenges are only useful for the
	// minutes a sign-in takes.
	loginStateRetention   = 24 * time.Hour
	authCleanupInterval   = 24 * time.Hour
	authCleanupBatchSize  = 1000
	authCleanupBatchPause = 200 * time.Millisecond
)

// runAuthCleanup removes auth rows nothing else deletes: sessions that stopped
// being usable more than sessionRetention ago, and Lark/SSO login attempts and
// MFA challenges that expired more than loginStateRetention ago. It runs shortly after start
// and then once a day.
func runAuthCleanup(sessions *repository.SessionRepo, larkLogins *repository.LarkLoginRepo, ssoLogins *repository.SSOLoginRepo, mfaChallenges *repository.MFAChallengeRepo) {
	time.Sleep(time.Minute)
	for {
		now := time.Now()
		for _, target := range []struct {
			name   string
			purge  func(context.Context, time.Time, int) (int64, error)
			cutoff time.Time
		}{
			{"sessions", sessions.PurgeStale, now.Add(-sessionRetention)},
			{"lark_login_states", larkLogins.PurgeExpired, now.Add(-loginStateRetention)},
			{"sso_login_states", ssoLogins.PurgeExpired, now.Add(-loginStateRetention)},
			{"mfa_challenges", mfaChallenges.PurgeExpired, now.Add(-loginStateRetention)},
		} {
			deleted, err := purgeInBatches(context.Background(), target.purge, target.cutoff, authCleanupBatchSize, authCleanupBatchPause)
			if err != nil {
				slog.Error("auth cleanup failed", "table", target.name, "deleted", deleted, "error", err)
			} else if deleted > 0 {
				slog.Info("auth cleanup complete", "table", target.name, "deleted", deleted)
			}
		}
		time.Sleep(authCleanupInterval)
	}
}

// purgeInBatches deletes in batches, pausing between them, so a large backlog
// (the first run after this ships) never holds one long lock.
func purgeInBatches(ctx context.Context, purge func(context.Context, time.Time, int) (int64, error), cutoff time.Time, batchSize int, pause time.Duration) (int64, error) {
	var total int64
	for {
		deleted, err := purge(ctx, cutoff, batchSize)
		total += deleted
		if err != nil {
			return total, err
		}
		if deleted < int64(batchSize) {
			return total, nil
		}
		time.Sleep(pause)
	}
}

// runScheduler polls every 30 seconds for scheduled tickets whose scheduled_at has passed,
// then triggers immediate execution for each.
func runScheduler(tickets *repository.TicketRepo, dbConns *repository.DBConnectionRepo, ticketH *handler.TicketHandler) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		due, err := tickets.GetDueScheduled(context.Background())
		if err != nil {
			slog.Warn("scheduler: GetDueScheduled failed", "err", err)
			continue
		}
		for i := range due {
			t := due[i]
			// Use executor_id stored in the ticket; fall back to 0 (system)
			executorID := uint64(0)
			if t.ExecutorID != nil {
				executorID = *t.ExecutorID
			}
			if !ticketH.StartScheduledTicket(context.Background(), &t, executorID) {
				continue // already taken or error
			}
			slog.Info("scheduler: starting execution", "ticket_id", t.ID, "ticket_no", t.TicketNo)
		}
	}
}

func runScheduledSQLReportScheduler(reportH *handler.ScheduledSQLReportHandler) {
	ticker := time.NewTicker(scheduledSQLReportSchedulerPollInterval)
	defer ticker.Stop()
	for range ticker.C {
		reportH.RunDueReports(context.Background())
	}
}

const scheduledSQLReportSchedulerPollInterval = time.Minute

// runSlowQueryJobScheduler drives the slow query governance jobs; RunDue decides
// what is due from the settings and slow_query_job_runs. maestro runs a single
// replica, so there is no leader election
// (docs/specs/active/20261126-slow-query-governance-migration-spec.md).
func runSlowQueryJobScheduler(jobs *handler.SlowQueryJobs) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for range ticker.C {
		jobs.RunDue(context.Background())
	}
}

func requireUsersRead(next http.Handler) http.Handler {
	return middleware.RequirePermission("users.read", "users.write")(next)
}
func requireUsersWrite(next http.Handler) http.Handler {
	return middleware.RequirePermission("users.write")(next)
}
func requireAuditLogsRead(next http.Handler) http.Handler {
	return middleware.RequirePermission("audit_logs.read", "audit_logs.write")(next)
}
func requireAuditLogsWrite(next http.Handler) http.Handler {
	return middleware.RequirePermission("audit_logs.write")(next)
}
func requireDBConnectionsRead(next http.Handler) http.Handler {
	return middleware.RequirePermission("db_connections.read", "db_connections.write", "db_connections.overview", "db_connections.databases", "db_connections.accounts")(next)
}
func requireDBConnectionsWrite(next http.Handler) http.Handler {
	return middleware.RequirePermission("db_connections.write")(next)
}
func requireMaskingRulesRead(next http.Handler) http.Handler {
	return middleware.RequirePermission("masking_rules.read", "masking_rules.write")(next)
}
func requireMaskingRulesWrite(next http.Handler) http.Handler {
	return middleware.RequirePermission("masking_rules.write")(next)
}
func requireSQLReviewRead(next http.Handler) http.Handler {
	return middleware.RequirePermission("sql_review.read", "sql_review.write")(next)
}
func requireSQLReviewWrite(next http.Handler) http.Handler {
	return middleware.RequirePermission("sql_review.write")(next)
}
func requireSQLEditorQuery(next http.Handler) http.Handler {
	return middleware.RequirePermission("sql_editor.query")(next)
}
func requireSQLEditorAdmin(next http.Handler) http.Handler {
	return middleware.RequirePermission("sql_editor.admin")(next)
}
func requireSQLEditorRead(next http.Handler) http.Handler {
	return middleware.RequirePermission("sql_editor.read")(next)
}
func requireScheduledSQLReportsRead(next http.Handler) http.Handler {
	return middleware.RequirePermission("scheduled_sql_reports.read", "scheduled_sql_reports.write")(next)
}
func requireScheduledSQLReportsWrite(next http.Handler) http.Handler {
	return middleware.RequirePermission("scheduled_sql_reports.write")(next)
}
func requireSQLEditorSensitiveApply(next http.Handler) http.Handler {
	return middleware.RequirePermission("sql_editor.sensitive_apply")(next)
}
func requireSensitiveReview(next http.Handler) http.Handler {
	return middleware.RequirePermission("sql_editor.sensitive_review")(next)
}
func requireTicketsApply(next http.Handler) http.Handler {
	return middleware.RequirePermission("tickets.apply")(next)
}
func requireTicketsRead(next http.Handler) http.Handler {
	return middleware.RequirePermission("tickets.read")(next)
}
func requireTicketsExecute(next http.Handler) http.Handler {
	return middleware.RequirePermission("tickets.execute")(next)
}
func requireTicketsWorkspaceRead(next http.Handler) http.Handler {
	return middleware.RequirePermission("tickets.read")(next)
}
func requireTicketWorkflowReview(next http.Handler) http.Handler {
	return middleware.RequirePermission("tickets.review", "sql_editor.export_review", "sql_editor.sensitive_review")(next)
}
func requireTicketWorkflowReject(next http.Handler) http.Handler {
	return middleware.RequirePermission("tickets.review", "tickets.execute", "sql_editor.export_review", "sql_editor.sensitive_review")(next)
}
func requireSettingsRead(next http.Handler) http.Handler {
	return middleware.RequirePermission("settings.read", "settings.write")(next)
}
func requireSettingsWrite(next http.Handler) http.Handler {
	return middleware.RequirePermission("settings.write")(next)
}
func requireDBMetadataRead(next http.Handler) http.Handler {
	return middleware.RequirePermission("db_metadata.read")(next)
}
func requireDBConnectionsOverview(next http.Handler) http.Handler {
	return middleware.RequirePermission("db_connections.overview")(next)
}
func requireDBConnectionsDatabases(next http.Handler) http.Handler {
	return middleware.RequirePermission("db_connections.databases")(next)
}
func requireDBConnectionsAccounts(next http.Handler) http.Handler {
	return middleware.RequirePermission("db_connections.accounts")(next)
}
