CREATE TABLE IF NOT EXISTS data_archive_tasks (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    name VARCHAR(128) NOT NULL,
    mode VARCHAR(32) NOT NULL COMMENT 'purge|move_same_instance|move_cross_instance',
    source_connection_id BIGINT UNSIGNED NOT NULL,
    source_database VARCHAR(64) NOT NULL,
    source_table VARCHAR(64) NOT NULL,
    source_index VARCHAR(64) NULL,
    dest_connection_id BIGINT UNSIGNED NULL,
    dest_database VARCHAR(64) NULL,
    dest_table VARCHAR(64) NULL,
    dest_owner_key VARCHAR(255) NULL COMMENT '未刪除的 move 任務為 connection:db.table，刪除時清為 NULL',
    where_clause TEXT NOT NULL COMMENT 'AST 標準化後的條件',
    tool_options JSON NOT NULL COMMENT 'limit, sleep_coef|sleep, progress_every, run_time_minutes',
    schedule_type VARCHAR(16) NOT NULL COMMENT 'once|cron',
    cron_expression VARCHAR(64) NULL,
    timezone VARCHAR(64) NOT NULL DEFAULT 'UTC',
    is_active TINYINT(1) NOT NULL DEFAULT 1,
    next_run_at DATETIME(6) NULL,
    source_schema_sha256 CHAR(64) NOT NULL,
    dest_schema_sha256 CHAR(64) NULL,
    created_by BIGINT UNSIGNED NOT NULL,
    updated_by BIGINT UNSIGNED NOT NULL,
    version INT UNSIGNED NOT NULL DEFAULT 1,
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    deleted_at DATETIME(6) NULL,
    PRIMARY KEY (id),
    UNIQUE KEY uk_data_archive_tasks_dest_owner (dest_owner_key),
    KEY idx_data_archive_tasks_due (is_active, next_run_at),
    KEY idx_data_archive_tasks_source (source_connection_id, source_database, source_table),
    CONSTRAINT fk_data_archive_tasks_source FOREIGN KEY (source_connection_id) REFERENCES db_connections(id),
    CONSTRAINT fk_data_archive_tasks_dest FOREIGN KEY (dest_connection_id) REFERENCES db_connections(id),
    CONSTRAINT fk_data_archive_tasks_created_by FOREIGN KEY (created_by) REFERENCES users(id),
    CONSTRAINT fk_data_archive_tasks_updated_by FOREIGN KEY (updated_by) REFERENCES users(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS data_archive_runs (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    task_id BIGINT UNSIGNED NOT NULL,
    trigger_type VARCHAR(16) NOT NULL COMMENT 'manual|schedule',
    triggered_by BIGINT UNSIGNED NULL,
    status VARCHAR(32) NOT NULL COMMENT 'queued|running|stop_requested|succeeded|time_limit_reached|stopped|failed|interrupted|skipped',
    skip_reason VARCHAR(64) NULL,
    task_snapshot JSON NOT NULL COMMENT '執行當下的任務設定（不含密碼）',
    active_source_key VARCHAR(255) NULL COMMENT '非終態時為 connection:db.table，終態清為 NULL',
    source_instance_uuid CHAR(36) NULL,
    dest_instance_uuid CHAR(36) NULL,
    tool_version VARCHAR(64) NULL,
    rows_selected BIGINT UNSIGNED NULL,
    rows_inserted BIGINT UNSIGNED NULL,
    rows_deleted BIGINT UNSIGNED NULL,
    why_quit VARCHAR(255) NULL,
    exit_code INT NULL,
    forced_kill TINYINT(1) NOT NULL DEFAULT 0,
    error_code VARCHAR(64) NULL,
    error_message TEXT NULL,
    output_head MEDIUMTEXT NULL COMMENT '輸出前 64KB，已遮罩密碼',
    output_tail MEDIUMTEXT NULL COMMENT '輸出後 64KB，已遮罩密碼',
    stop_requested_by BIGINT UNSIGNED NULL,
    queued_at DATETIME(6) NOT NULL,
    started_at DATETIME(6) NULL,
    completed_at DATETIME(6) NULL,
    version INT UNSIGNED NOT NULL DEFAULT 1,
    PRIMARY KEY (id),
    UNIQUE KEY uk_data_archive_runs_active_source (active_source_key),
    KEY idx_data_archive_runs_task (task_id, queued_at),
    KEY idx_data_archive_runs_status (status, queued_at),
    CONSTRAINT fk_data_archive_runs_task FOREIGN KEY (task_id) REFERENCES data_archive_tasks(id),
    CONSTRAINT fk_data_archive_runs_triggered_by FOREIGN KEY (triggered_by) REFERENCES users(id),
    CONSTRAINT fk_data_archive_runs_stop_user FOREIGN KEY (stop_requested_by) REFERENCES users(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS data_archive_run_events (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    run_id BIGINT UNSIGNED NOT NULL,
    event_type VARCHAR(32) NOT NULL COMMENT 'progress|phase|stop',
    rows_processed BIGINT UNSIGNED NULL,
    message VARCHAR(512) NULL,
    created_at DATETIME(6) NOT NULL,
    PRIMARY KEY (id),
    KEY idx_data_archive_run_events_run (run_id, id),
    CONSTRAINT fk_data_archive_run_events_run FOREIGN KEY (run_id) REFERENCES data_archive_runs(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

INSERT IGNORE INTO permissions (permission_key, name, description, category)
VALUES
    ('data_archive.read', 'Read Data Archive', 'View data archive tasks, runs, and logs for scoped MySQL database connections.', 'data_archive'),
    ('data_archive.execute', 'Execute Data Archive', 'Create, change, run, and stop pt-archiver data archive tasks on scoped MySQL database connections.', 'data_archive');

INSERT IGNORE INTO auth_group_permissions (auth_group_id, permission_id)
SELECT ag.id, p.id
FROM auth_groups ag
INNER JOIN permissions p ON p.permission_key IN ('data_archive.read', 'data_archive.execute')
WHERE ag.group_key = 'dba';
