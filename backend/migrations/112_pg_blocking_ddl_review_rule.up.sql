-- PostgreSQL DDL that holds a strong table lock for its whole run (CREATE INDEX without CONCURRENTLY, a
-- constraint added without NOT VALID, ALTER COLUMN TYPE, SET NOT NULL, REINDEX / REFRESH MATERIALIZED VIEW
-- without CONCURRENTLY). A warning by default: the statement can still be submitted with a justification.
INSERT INTO sql_review_rules (rule_name, category, severity, enabled, threshold, description) VALUES
('pg_blocking_ddl', 'statement', 'warning', 1, NULL, 'PostgreSQL: report DDL that blocks writes or reads on an existing table for its whole run, and suggest the non-blocking form');
