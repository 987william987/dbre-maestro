ALTER TABLE change_plan_review_snapshots
  DROP COLUMN source_start_line,
  DROP COLUMN source_statement_seq,
  DROP COLUMN source_block_position;
