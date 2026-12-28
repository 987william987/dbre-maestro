-- Partition maintenance policies: for one partitioned table, how far ahead new partitions are created and
-- how many at a time. The platform checks each policy once a day and runs the ALTER itself.
CREATE TABLE IF NOT EXISTS partition_policies (
    id               BIGINT UNSIGNED  NOT NULL AUTO_INCREMENT,
    db_connection_id BIGINT UNSIGNED  NOT NULL,
    database_name    VARCHAR(255)     NOT NULL,
    table_name       VARCHAR(255)     NOT NULL,
    enabled          TINYINT(1)       NOT NULL DEFAULT 1,
    -- 'time' or 'auto_increment': what the table's partition key is, as seen when the policy was saved.
    key_kind         VARCHAR(16)      NOT NULL,
    -- Time-based tables: act when the last bound is fewer than this many days away.
    -- AUTO_INCREMENT tables: act when fewer than this many partitions' worth of ids remain.
    lead_value       INT UNSIGNED     NOT NULL,
    create_count     INT UNSIGNED     NOT NULL,
    -- Hour of the day (Asia/Taipei) from which the daily check may run.
    run_hour         TINYINT UNSIGNED NOT NULL DEFAULT 3,
    last_checked_on  DATE             NULL,
    created_by       BIGINT UNSIGNED  NOT NULL,
    updated_by       BIGINT UNSIGNED  NOT NULL,
    created_at       DATETIME(6)      NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    updated_at       DATETIME(6)      NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
    PRIMARY KEY (id),
    UNIQUE KEY uk_partition_policies_table (db_connection_id, database_name, table_name),
    KEY idx_partition_policies_due (enabled, last_checked_on),
    CONSTRAINT fk_partition_policies_connection FOREIGN KEY (db_connection_id) REFERENCES db_connections(id),
    CONSTRAINT fk_partition_policies_created_by FOREIGN KEY (created_by) REFERENCES users(id),
    CONSTRAINT fk_partition_policies_updated_by FOREIGN KEY (updated_by) REFERENCES users(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS partition_policy_runs (
    id           BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    policy_id    BIGINT UNSIGNED NOT NULL,
    trigger_kind VARCHAR(16)     NOT NULL,
    actor_id     BIGINT UNSIGNED NULL,
    outcome      VARCHAR(16)     NOT NULL,
    reason_code  VARCHAR(64)     NULL,
    message      TEXT            NULL,
    sql_text     TEXT            NULL,
    started_at   DATETIME(6)     NOT NULL,
    finished_at  DATETIME(6)     NOT NULL,
    PRIMARY KEY (id),
    KEY idx_partition_policy_runs_policy (policy_id, id),
    CONSTRAINT fk_partition_policy_runs_policy FOREIGN KEY (policy_id) REFERENCES partition_policies(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

INSERT IGNORE INTO permissions (permission_key, name, description, category)
VALUES
    ('partition_policies.read', 'Read Partition Policies', 'View partition maintenance policies and their run history.', 'partition_policies'),
    ('partition_policies.manage', 'Manage Partition Policies', 'Create, change, run and delete partition maintenance policies. The platform runs the resulting ALTER TABLE itself.', 'partition_policies');

INSERT IGNORE INTO auth_group_permissions (auth_group_id, permission_id)
SELECT ag.id, p.id
FROM auth_groups ag
INNER JOIN permissions p ON p.permission_key IN ('partition_policies.read', 'partition_policies.manage')
WHERE ag.group_key = 'dba';
