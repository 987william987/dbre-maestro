ALTER TABLE change_plan_stages DROP CHECK chk_change_plan_stages_status;
ALTER TABLE change_plans DROP CHECK chk_change_plans_status;

ALTER TABLE change_plans MODIFY COLUMN status VARCHAR(32) NOT NULL DEFAULT 'draft';
ALTER TABLE change_plan_stages MODIFY COLUMN status VARCHAR(32) NOT NULL DEFAULT 'waiting';

UPDATE change_plans
SET status = CASE
    WHEN status = 'cancelled' THEN 'withdrawn'
    WHEN status = 'blocked' AND stable_error_code IN ('execution_precheck_failed', 'upstream_ticket_blocked', 'sql_review_failed') THEN 'failed'
    WHEN status = 'blocked' THEN 'needs_admin_attention'
    ELSE status
END
WHERE status IN ('blocked', 'cancelled');

UPDATE change_plan_stages s
JOIN change_plans p ON p.id = s.change_plan_id
SET s.status = CASE
    WHEN s.status = 'cancelled' THEN 'withdrawn'
    WHEN s.status = 'blocked' AND p.status = 'failed' THEN 'failed'
    WHEN s.status = 'blocked' THEN 'needs_admin_attention'
    ELSE s.status
END
WHERE s.status IN ('blocked', 'cancelled');

ALTER TABLE change_plans
    ADD CONSTRAINT chk_change_plans_status CHECK (status IN ('draft','active','blocked','cancelled','needs_admin_attention','failed','withdrawn','completed'));
ALTER TABLE change_plan_stages
    ADD CONSTRAINT chk_change_plan_stages_status CHECK (status IN ('waiting','active','blocked','cancelled','needs_admin_attention','failed','withdrawn','completed'));
