ALTER TABLE change_plan_items
  DROP INDEX idx_change_plan_items_precheck,
  DROP COLUMN execution_prechecked_at,
  DROP COLUMN execution_precheck_status;
