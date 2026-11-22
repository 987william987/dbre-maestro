ALTER TABLE ticket_executions
    ADD COLUMN stats_warmup JSON NULL COMMENT 'ANALYZE TABLE warm-up before ADD/DROP COLUMN: total time and rounds per table; excluded from duration_ms' AFTER duration_ms;
