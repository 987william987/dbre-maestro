package repository

import (
	"context"
	"fmt"
	"sort"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/timeutil"
)

type UserListRelations struct {
	AuthGroups        map[uint64][]model.AuthGroup
	Permissions       map[uint64][]string
	DirectPermissions map[uint64][]string
	DBConnectionIDs   map[uint64][]uint64
}

type userStringRelationRow struct {
	UserID uint64 `db:"user_id"`
	Value  string `db:"value"`
}

type userUintRelationRow struct {
	UserID uint64 `db:"user_id"`
	Value  uint64 `db:"value"`
}

func (r *UserRepo) ListUserRelations(ctx context.Context) (*UserListRelations, error) {
	now := timeutil.NowUTC()
	result := &UserListRelations{
		AuthGroups: map[uint64][]model.AuthGroup{}, Permissions: map[uint64][]string{},
		DirectPermissions: map[uint64][]string{}, DBConnectionIDs: map[uint64][]uint64{},
	}

	var groups []userStringRelationRow
	if err := r.db.SelectContext(ctx, &groups, `
		SELECT DISTINCT user_id, group_key AS value FROM (
			SELECT uag.user_id, ag.group_key FROM user_auth_groups uag
			INNER JOIN auth_groups ag ON ag.id = uag.auth_group_id
			WHERE uag.expires_at IS NULL OR uag.expires_at > ?
			UNION
			SELECT agm.user_id, agm.auth_group AS group_key FROM auth_group_memberships agm
			WHERE agm.expires_at IS NULL OR agm.expires_at > ?
		) memberships ORDER BY user_id, value`, now, now); err != nil {
		return nil, fmt.Errorf("list user auth groups: %w", err)
	}
	for _, row := range groups {
		result.AuthGroups[row.UserID] = append(result.AuthGroups[row.UserID], model.AuthGroup(row.Value))
	}

	var directPermissions []userStringRelationRow
	if err := r.db.SelectContext(ctx, &directPermissions, `
		SELECT up.user_id, p.permission_key AS value FROM user_permissions up
		INNER JOIN permissions p ON p.id = up.permission_id
		ORDER BY up.user_id, p.permission_key`); err != nil {
		return nil, fmt.Errorf("list direct user permissions: %w", err)
	}
	for _, row := range directPermissions {
		result.DirectPermissions[row.UserID] = append(result.DirectPermissions[row.UserID], row.Value)
	}

	var permissions []userStringRelationRow
	if err := r.db.SelectContext(ctx, &permissions, `
		SELECT DISTINCT user_id, permission_key AS value FROM (
			SELECT up.user_id, p.permission_key FROM user_permissions up INNER JOIN permissions p ON p.id=up.permission_id
			UNION
			SELECT uag.user_id, p.permission_key FROM user_auth_groups uag
			INNER JOIN auth_group_permissions agp ON agp.auth_group_id=uag.auth_group_id
			INNER JOIN permissions p ON p.id=agp.permission_id
			WHERE uag.expires_at IS NULL OR uag.expires_at > ?
			UNION
			SELECT agm.user_id, p.permission_key FROM auth_group_memberships agm
			INNER JOIN auth_groups ag ON ag.group_key=agm.auth_group
			INNER JOIN auth_group_permissions agp ON agp.auth_group_id=ag.id
			INNER JOIN permissions p ON p.id=agp.permission_id
			WHERE agm.expires_at IS NULL OR agm.expires_at > ?
			UNION
			SELECT u.id, p.permission_key FROM users u CROSS JOIN permissions p WHERE u.is_protected=1
			UNION
			SELECT uag.user_id, p.permission_key FROM user_auth_groups uag
			INNER JOIN auth_groups ag ON ag.id=uag.auth_group_id AND ag.is_all_permissions=1
			CROSS JOIN permissions p WHERE uag.expires_at IS NULL OR uag.expires_at > ?
			UNION
			SELECT agm.user_id, p.permission_key FROM auth_group_memberships agm
			INNER JOIN auth_groups ag ON ag.group_key=agm.auth_group AND ag.is_all_permissions=1
			CROSS JOIN permissions p WHERE agm.expires_at IS NULL OR agm.expires_at > ?
		) effective_permissions ORDER BY user_id, value`, now, now, now, now); err != nil {
		return nil, fmt.Errorf("list effective user permissions: %w", err)
	}
	for _, row := range permissions {
		result.Permissions[row.UserID] = append(result.Permissions[row.UserID], row.Value)
	}

	var connections []userUintRelationRow
	if err := r.db.SelectContext(ctx, &connections, `
		SELECT DISTINCT user_id, db_connection_id AS value FROM (
			SELECT udc.user_id, udc.db_connection_id FROM user_db_connections udc
			INNER JOIN db_connections dc ON dc.id=udc.db_connection_id AND dc.deleted_at IS NULL
			UNION
			SELECT uag.user_id, agdc.db_connection_id FROM user_auth_groups uag
			INNER JOIN auth_group_db_connections agdc ON agdc.auth_group_id=uag.auth_group_id
			INNER JOIN db_connections dc ON dc.id=agdc.db_connection_id AND dc.deleted_at IS NULL
			WHERE uag.expires_at IS NULL OR uag.expires_at > ?
			UNION
			SELECT agm.user_id, agdc.db_connection_id FROM auth_group_memberships agm
			INNER JOIN auth_groups ag ON ag.group_key=agm.auth_group
			INNER JOIN auth_group_db_connections agdc ON agdc.auth_group_id=ag.id
			INNER JOIN db_connections dc ON dc.id=agdc.db_connection_id AND dc.deleted_at IS NULL
			WHERE agm.expires_at IS NULL OR agm.expires_at > ?
			UNION
			SELECT u.id, dc.id FROM users u CROSS JOIN db_connections dc WHERE u.is_protected=1 AND dc.deleted_at IS NULL
			UNION
			SELECT uag.user_id, dc.id FROM user_auth_groups uag
			INNER JOIN auth_groups ag ON ag.id=uag.auth_group_id AND ag.is_all_permissions=1
			CROSS JOIN db_connections dc WHERE dc.deleted_at IS NULL AND (uag.expires_at IS NULL OR uag.expires_at > ?)
			UNION
			SELECT agm.user_id, dc.id FROM auth_group_memberships agm
			INNER JOIN auth_groups ag ON ag.group_key=agm.auth_group AND ag.is_all_permissions=1
			CROSS JOIN db_connections dc WHERE dc.deleted_at IS NULL AND (agm.expires_at IS NULL OR agm.expires_at > ?)
		) effective_connections ORDER BY user_id, value`, now, now, now, now); err != nil {
		return nil, fmt.Errorf("list effective user db connections: %w", err)
	}
	for _, row := range connections {
		result.DBConnectionIDs[row.UserID] = append(result.DBConnectionIDs[row.UserID], row.Value)
	}
	for userID := range result.AuthGroups {
		sort.Slice(result.AuthGroups[userID], func(i, j int) bool { return result.AuthGroups[userID][i] < result.AuthGroups[userID][j] })
	}
	return result, nil
}
