-- The built-in reviewer groups could not open the tickets they review. data_owner only had tickets.review,
-- security only sql_editor.export_review / sql_editor.sensitive_review; the ticket pages and the ticket API
-- need tickets.read, so someone in only one of these groups was sent back to an empty login page.
-- Which tickets they see is still decided by ticket visibility (their own, and those waiting for them).
INSERT IGNORE INTO auth_group_permissions (auth_group_id, permission_id, created_at)
SELECT ag.id, p.id, UTC_TIMESTAMP(6)
FROM auth_groups ag
JOIN permissions p ON p.permission_key = 'tickets.read'
WHERE ag.group_key IN ('data_owner', 'security');
