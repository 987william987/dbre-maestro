-- 只還原 Change Plan 審查快照的舊值；ticket_review_results 的舊值無法區分來源，維持 pass / warn / error。
UPDATE change_plan_review_snapshots
SET review_status = CASE review_status WHEN 'pass' THEN 'passed' WHEN 'warn' THEN 'warning' ELSE review_status END
WHERE review_status IN ('pass', 'warn');
