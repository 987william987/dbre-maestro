ALTER TABLE change_plan_stages DROP CHECK chk_change_plan_stages_status;
ALTER TABLE change_plans DROP CHECK chk_change_plans_status;

ALTER TABLE change_plans
    ADD CONSTRAINT chk_change_plans_status CHECK (status IN ('draft','active','blocked','cancelled','needs_admin_attention','failed','withdrawn','completed'));
ALTER TABLE change_plan_stages
    ADD CONSTRAINT chk_change_plan_stages_status CHECK (status IN ('waiting','active','blocked','cancelled','needs_admin_attention','failed','withdrawn','completed'));
