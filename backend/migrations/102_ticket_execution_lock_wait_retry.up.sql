ALTER TABLE ticket_executions
    ADD COLUMN lock_wait_retry_count INT UNSIGNED NOT NULL DEFAULT 0 AFTER outcome_confidence;
