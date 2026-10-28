DELETE agp FROM auth_group_permissions agp
INNER JOIN permissions p ON p.id = agp.permission_id
WHERE p.permission_key IN ('data_archive.read', 'data_archive.execute');

DELETE up FROM user_permissions up
INNER JOIN permissions p ON p.id = up.permission_id
WHERE p.permission_key IN ('data_archive.read', 'data_archive.execute');

DELETE FROM permissions
WHERE permission_key IN ('data_archive.read', 'data_archive.execute');

DELETE FROM platform_settings WHERE key_name = 'data_archive_enabled';

DROP TABLE IF EXISTS data_archive_run_events;
DROP TABLE IF EXISTS data_archive_runs;
DROP TABLE IF EXISTS data_archive_tasks;
