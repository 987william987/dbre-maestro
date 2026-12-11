-- One row per DDL statement of a ticket: the way the platform suggests running it (native / gh-ost /
-- pt-osc), whether it still needs a person, and the dry-run that backs an external tool choice.
-- Whole-ticket execution follows these rows instead of running every statement natively.
CREATE TABLE IF NOT EXISTS ticket_execution_plans (
    id             BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    ticket_id      BIGINT UNSIGNED NOT NULL,
    execution_id   BIGINT UNSIGNED NOT NULL COMMENT 'ticket_executions.id',
    sql_sha256     CHAR(64)        NOT NULL COMMENT 'hash of the approved statement; the plan is void when it no longer matches',
    mode           VARCHAR(16)     NOT NULL DEFAULT '' COMMENT 'native / gh-ost / pt-osc; empty while needs_manual has no choice yet',
    parameters     JSON            NULL COMMENT 'typed onlineddl.Parameters for external tools',
    preset         VARCHAR(16)     NOT NULL DEFAULT '' COMMENT 'conservative / standard / aggressive / custom',
    category       TINYINT UNSIGNED NOT NULL COMMENT 'suggestion category 1-9',
    reasons        JSON            NULL COMMENT 'reason code, detail, rows, threshold, fallback tools',
    status         VARCHAR(16)     NOT NULL COMMENT 'needs_manual / needs_confirm / confirming / confirmed',
    source         VARCHAR(16)     NOT NULL DEFAULT 'suggested' COMMENT 'suggested / manual (changed by an executor)',
    dry_run_at     DATETIME(3)     NULL,
    dry_run_result JSON            NULL COMMENT 'tool, success, output summary',
    confirmed_by   BIGINT UNSIGNED NULL COMMENT 'NULL when confirmed by the platform',
    confirmed_at   DATETIME(3)     NULL,
    version        INT UNSIGNED    NOT NULL DEFAULT 1 COMMENT 'optimistic lock',
    created_at     DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at     DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_ticket_execution_plans_execution (execution_id),
    KEY idx_ticket_execution_plans_ticket (ticket_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
