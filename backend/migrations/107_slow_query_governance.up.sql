INSERT IGNORE INTO permissions (permission_key, name, description, category)
VALUES
    ('slow_query.read', 'Read Slow Query Governance', 'View slow query patterns, trends, and governance status collected by aurora_monitor.', 'slow_query'),
    ('slow_query.write', 'Manage Slow Query Governance', 'Change slow query pattern governance status, owner, ticket link, note, and mute window.', 'slow_query');

INSERT IGNORE INTO auth_group_permissions (auth_group_id, permission_id)
SELECT ag.id, p.id
FROM auth_groups ag
INNER JOIN permissions p ON p.permission_key IN ('slow_query.read', 'slow_query.write')
WHERE ag.group_key = 'dba';
