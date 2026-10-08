ALTER TABLE tickets DROP FOREIGN KEY fk_tickets_source_change_plan_item;
ALTER TABLE tickets DROP INDEX uk_tickets_source_change_plan_item;
ALTER TABLE tickets DROP COLUMN source_change_plan_item_id;
DROP TABLE IF EXISTS change_plan_items;
DROP TABLE IF EXISTS change_plan_stages;
DROP TABLE IF EXISTS change_plans;
