DELETE FROM sql_review_rules WHERE engine = 'postgresql' AND rule_name <> 'pg_blocking_ddl';

ALTER TABLE sql_review_rules
    DROP INDEX uq_engine_rule_name,
    ADD UNIQUE KEY uq_rule_name (rule_name),
    DROP COLUMN engine;
