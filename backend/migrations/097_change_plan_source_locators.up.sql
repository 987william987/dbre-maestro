ALTER TABLE change_plan_review_snapshots
  ADD COLUMN source_block_position INT UNSIGNED NULL AFTER statement_seq,
  ADD COLUMN source_statement_seq INT NULL AFTER source_block_position,
  ADD COLUMN source_start_line INT NULL AFTER source_statement_seq;
