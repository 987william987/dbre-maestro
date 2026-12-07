-- A gh-ost / pt-osc run started by automatic execution has no human executor. Like tickets.executor_id,
-- executor_id = 0 now means "started by the platform", so it can no longer reference users.
ALTER TABLE ticket_online_ddl_runs
    DROP FOREIGN KEY fk_online_ddl_executor,
    MODIFY COLUMN executor_id BIGINT UNSIGNED NOT NULL COMMENT 'user who started the run; 0 when the platform started it (automatic execution)';
