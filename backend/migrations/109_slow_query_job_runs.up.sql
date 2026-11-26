-- Slow query governance jobs moved from the aurora_monitor Lambda into maestro
-- (docs/specs/active/20261126-slow-query-governance-migration-spec.md).
-- (job, period_key) is unique so a scheduled run happens at most once per period
-- even if maestro restarts; manual runs use a distinct "manual:" period key.
CREATE TABLE IF NOT EXISTS slow_query_job_runs (
    id            BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    job           VARCHAR(32)     NOT NULL COMMENT 'rollup / daily_digest / weekly_digest',
    period_key    VARCHAR(64)     NOT NULL COMMENT 'scheduled: the period it covers (e.g. hour 2026-11-26T09); manual: manual:<id>',
    status        VARCHAR(16)     NOT NULL COMMENT 'running / success / failed',
    triggered_by  VARCHAR(64)     NOT NULL COMMENT 'scheduler or the username of a manual run',
    started_at    DATETIME(3)     NOT NULL,
    finished_at   DATETIME(3)     NULL,
    result_json   JSON            NULL COMMENT 'rows affected, window, regressed pattern hashes',
    error_message TEXT            NULL,
    PRIMARY KEY (id),
    UNIQUE KEY uk_slow_query_job_runs_job_period (job, period_key),
    KEY idx_slow_query_job_runs_started_at (started_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
