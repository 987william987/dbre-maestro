ALTER TABLE change_plan_stages DROP CHECK chk_change_plan_stages_status;
ALTER TABLE change_plans DROP CHECK chk_change_plans_status;

UPDATE change_plan_stages
SET status = CASE
    WHEN status = 'withdrawn' THEN 'cancelled'
    WHEN status IN ('needs_admin_attention', 'failed') THEN 'blocked'
    ELSE status
END
WHERE status IN ('withdrawn', 'needs_admin_attention', 'failed');

UPDATE change_plans
SET status = CASE
    WHEN status = 'withdrawn' THEN 'cancelled'
    WHEN status IN ('needs_admin_attention', 'failed') THEN 'blocked'
    ELSE status
END
WHERE status IN ('withdrawn', 'needs_admin_attention', 'failed');

ALTER TABLE change_plans MODIFY COLUMN status VARCHAR(16) NOT NULL DEFAULT 'draft';
ALTER TABLE change_plan_stages MODIFY COLUMN status VARCHAR(16) NOT NULL DEFAULT 'waiting';

ALTER TABLE change_plans
    ADD CONSTRAINT chk_change_plans_status CHECK (status IN ('draft','active','blocked','completed','cancelled'));
ALTER TABLE change_plan_stages
    ADD CONSTRAINT chk_change_plan_stages_status CHECK (status IN ('waiting','active','blocked','completed','cancelled'));
