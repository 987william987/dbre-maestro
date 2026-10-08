DROP TABLE IF EXISTS change_plan_review_snapshots;
ALTER TABLE change_plan_items DROP COLUMN review_snapshot_state;
