ALTER TABLE change_plan_items
  ADD COLUMN execution_precheck_status VARCHAR(16) NOT NULL DEFAULT 'not_required' AFTER review_snapshot_state,
  ADD COLUMN execution_prechecked_at DATETIME(6) NULL AFTER execution_precheck_status;

UPDATE change_plan_items i
SET i.execution_precheck_status = 'pending'
WHERE EXISTS (
  SELECT 1 FROM change_plan_review_snapshots s
  WHERE s.change_plan_item_id = i.id AND s.requires_execution_precheck = 1
);

CREATE INDEX idx_change_plan_items_precheck ON change_plan_items (execution_precheck_status, id);
