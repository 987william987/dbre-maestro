ALTER TABLE change_plans DROP FOREIGN KEY fk_change_plans_source;
ALTER TABLE change_plans DROP INDEX idx_change_plans_source;
ALTER TABLE change_plans DROP COLUMN source_change_plan_id;
