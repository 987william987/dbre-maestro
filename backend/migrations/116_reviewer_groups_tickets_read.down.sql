DELETE agp FROM auth_group_permissions agp
JOIN auth_groups ag ON ag.id = agp.auth_group_id
JOIN permissions p ON p.id = agp.permission_id
WHERE ag.group_key IN ('data_owner', 'security') AND p.permission_key = 'tickets.read';
