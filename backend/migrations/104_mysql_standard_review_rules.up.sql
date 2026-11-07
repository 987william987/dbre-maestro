-- Acme database development standard: every "禁止" is "prohibited in principle", so rules default to
-- warning (submittable with a justified exception); DBAs can raise any rule to error on the rule page.
INSERT INTO sql_review_rules (rule_name, category, severity, enabled, threshold, description) VALUES
('prohibit_ddl_algorithm_lock', 'statement', 'error', 1, NULL, 'DDL must not specify ALGORITHM or LOCK; DBAs choose how to execute'),
('ddl_table_rebuild', 'statement', 'warning', 1, 5000000, 'Report non-INSTANT DDL (INPLACE/COPY); suggest gh-ost / pt-osc for COPY and for INPLACE on tables above N rows'),
('alter_add_not_null_without_default', 'column', 'warning', 1, NULL, 'Columns added to existing tables must not be NOT NULL without a DEFAULT'),
('require_standard_columns', 'table', 'warning', 1, NULL, 'CREATE TABLE must include id, db_created_at, db_updated_at and is_deleted'),
('require_bigint_unsigned_primary_key', 'table', 'warning', 1, NULL, 'The primary key must be BIGINT UNSIGNED AUTO_INCREMENT'),
('require_column_comment', 'column', 'warning', 1, NULL, 'Every column must have a COMMENT'),
('require_column_not_null', 'column', 'warning', 1, NULL, 'Columns should be NOT NULL with a sensible default'),
('prohibit_blob_type', 'column', 'warning', 1, NULL, 'BLOB columns are prohibited'),
('prohibit_float_double_type', 'column', 'warning', 1, NULL, 'FLOAT/DOUBLE columns are prohibited; use DECIMAL'),
('prohibit_enum_type', 'column', 'warning', 1, NULL, 'ENUM columns are prohibited; use TINYINT'),
('prohibit_timestamp_type', 'column', 'warning', 1, NULL, 'TIMESTAMP columns are prohibited; use DATETIME(3)'),
('prohibit_utf8mb3', 'system', 'error', 1, NULL, 'utf8 (utf8mb3) is prohibited; use utf8mb4'),
('require_table_collation', 'system', 'warning', 1, NULL, 'CREATE TABLE must declare COLLATE utf8mb4_0900_ai_ci'),
('prohibit_column_charset', 'column', 'warning', 1, NULL, 'Columns should inherit the table charset/collation'),
('naming_lowercase_snake_case', 'naming', 'warning', 1, NULL, 'Table and column names must be lowercase snake_case'),
('naming_index_prefix', 'naming', 'warning', 1, NULL, 'Index names must start with idx_ (unique: uk_)'),
('prohibit_reserved_table_name', 'naming', 'warning', 1, NULL, 'Table names must not use MySQL reserved words'),
('max_index_count', 'index', 'warning', 1, 6, 'A table should have at most N secondary indexes'),
('max_composite_index_columns', 'index', 'warning', 1, 5, 'A composite index should have at most N columns'),
('prohibit_redundant_index', 'index', 'warning', 1, NULL, 'Duplicate or redundant indexes are prohibited'),
('max_text_index_prefix_length', 'index', 'warning', 1, 20, 'Indexes on TEXT/BLOB columns must use a prefix of at most N characters');
