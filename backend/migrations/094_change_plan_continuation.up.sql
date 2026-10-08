ALTER TABLE change_plans
    ADD COLUMN source_change_plan_id BIGINT UNSIGNED NULL AFTER submitter_id,
    ADD KEY idx_change_plans_source (source_change_plan_id),
    ADD CONSTRAINT fk_change_plans_source FOREIGN KEY (source_change_plan_id) REFERENCES change_plans(id);
