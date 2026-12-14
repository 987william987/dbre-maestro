-- Review rules belong to one database type: the rules page lists MySQL and PostgreSQL rules on their own tabs,
-- and a PostgreSQL ticket reads only the PostgreSQL rules, so turning a MySQL rule off no longer changes the
-- PostgreSQL review. PostgreSQL gets its own copy of dml_no_where (same settings as MySQL today) and takes
-- pg_blocking_ddl. ddl_no_comment and require_utf8mb4 have no PostgreSQL check, so they stay MySQL only.
ALTER TABLE sql_review_rules
    ADD COLUMN engine VARCHAR(16) NOT NULL DEFAULT 'mysql' COMMENT 'mysql|postgresql: the database type the rule applies to' AFTER rule_name,
    DROP INDEX uq_rule_name,
    ADD UNIQUE KEY uq_engine_rule_name (engine, rule_name);

UPDATE sql_review_rules SET engine = 'postgresql' WHERE rule_name = 'pg_blocking_ddl';

INSERT INTO sql_review_rules (rule_name, engine, category, severity, enabled, threshold, description)
SELECT rule_name, 'postgresql', category, severity, enabled, threshold, description
FROM (SELECT * FROM sql_review_rules WHERE engine = 'mysql' AND rule_name = 'dml_no_where') AS mysql_rule;
