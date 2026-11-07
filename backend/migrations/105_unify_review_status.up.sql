-- 單條語句的審查結果統一使用一般工單的 pass / warn / error。
-- Change Plan 審查快照原本存 passed / warning；早期 Change Plan 子工單的審查結果曾直接存入 passed。
UPDATE change_plan_review_snapshots
SET review_status = CASE review_status WHEN 'passed' THEN 'pass' WHEN 'warning' THEN 'warn' ELSE review_status END
WHERE review_status IN ('passed', 'warning');

UPDATE ticket_review_results
SET status = CASE status WHEN 'passed' THEN 'pass' WHEN 'warning' THEN 'warn' WHEN 'failed' THEN 'error' ELSE status END
WHERE status IN ('passed', 'warning', 'failed');
