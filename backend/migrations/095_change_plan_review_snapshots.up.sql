ALTER TABLE change_plan_items
  ADD COLUMN review_snapshot_state VARCHAR(32) NOT NULL DEFAULT 'legacy_deferred' AFTER sql_sha256;

CREATE TABLE change_plan_review_snapshots (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  change_plan_item_id BIGINT UNSIGNED NOT NULL,
  statement_seq INT NOT NULL,
  reviewed_sql_sha256 CHAR(64) NOT NULL,
  review_mode VARCHAR(32) NOT NULL,
  review_status VARCHAR(32) NOT NULL,
  scan_rows_confidence VARCHAR(32) NOT NULL,
  scan_rows BIGINT NULL,
  reason_code VARCHAR(128) NULL,
  result_message TEXT NULL,
  requires_execution_precheck TINYINT(1) NOT NULL DEFAULT 0,
  reviewed_at DATETIME(6) NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uq_change_plan_review_statement (change_plan_item_id, statement_seq),
  KEY idx_change_plan_review_precheck (requires_execution_precheck, change_plan_item_id),
  CONSTRAINT fk_change_plan_review_item FOREIGN KEY (change_plan_item_id) REFERENCES change_plan_items(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
