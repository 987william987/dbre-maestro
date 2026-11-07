DELETE FROM sql_review_rules WHERE rule_name IN (
  'prohibit_ddl_algorithm_lock', 'ddl_table_rebuild', 'alter_add_not_null_without_default', 'require_standard_columns',
  'require_bigint_unsigned_primary_key', 'require_column_comment', 'require_column_not_null', 'prohibit_blob_type',
  'prohibit_float_double_type', 'prohibit_enum_type', 'prohibit_timestamp_type', 'prohibit_utf8mb3',
  'require_table_collation', 'prohibit_column_charset', 'naming_lowercase_snake_case', 'naming_index_prefix',
  'prohibit_reserved_table_name', 'max_index_count', 'max_composite_index_columns', 'prohibit_redundant_index',
  'max_text_index_prefix_length'
);
