package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	dbm "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/iam"
	dbsetting "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/setting"
	roleRepo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/iam"
	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestFirstSubscriptionAppliesOnlyMatchingRoleDeclarations(t *testing.T) {
	ctx := context.Background()
	db := newPluginDrainTestDB(t)
	require.NoError(t, db.AutoMigrate(&dbm.Permission{}, &dbm.Role{}, &dbm.RolePermission{}))
	tenant, other := uuid.NewString(), uuid.NewString()
	roles := roleRepo.NewRoleRepository(db)
	require.NoError(t, roles.EnsureDefaultRoles(ctx, tenant))
	require.NoError(t, roles.EnsureDefaultRoles(ctx, other))
	const pluginID = "com.artisan.cloud.base"
	p := plugin_mgr.Plugin{ID: pluginID, Version: "0.1.8"}
	add := func(resource, source, kind string, roles []string, key bool) uint64 {
		code := "template." + resource + ":read"
		meta, err := json.Marshal(map[string]any{
			"plugin_id": pluginID, "permission": code, "type": kind, "data_scope": "tenant", "risk_level": "low",
			"title_i18n": map[string]string{"en": "Read"}, "description_i18n": map[string]string{"en": "Read templates"},
			"default_role_grants": roles,
		})
		require.NoError(t, err)
		row := dbm.Permission{Source: source, Module: "template", Resource: resource, Action: "read", AllowAPIKey: key, Meta: meta}
		require.NoError(t, db.Create(&row).Error)
		p.Permissions = append(p.Permissions, plugin_mgr.PermissionSpec{
			PermissionCode: code, Type: kind, DataScope: "tenant", DefaultRoleGrants: []string{"role_owner", "role_admin"},
		})
		return row.ID
	}
	source := "plugin:" + pluginID
	permID := add("template", source, "action", []string{"role_owner", "role_user"}, false)
	add("other", "plugin:com.example.other", "action", []string{"role_owner"}, false)
	add("platform", "platform_capability", "action", []string{"role_owner"}, false)
	add("unlisted", source, "action", []string{"role_user"}, false)
	add("route", source, "api", []string{"role_owner"}, false)
	add("key", source, "action", []string{"role_owner"}, true)

	svc := NewTenantPluginInstanceService(db)
	blocked := errors.New("unpaid")
	svc.WithEntitlementCheck(func(context.Context, string, string) error { return blocked })
	_, _, _, err := svc.Enable(ctx, tenant, p, nil)
	require.ErrorIs(t, err, blocked)
	require.Empty(t, mustCountSubscriptionRows(t, svc, &dbm.RolePermission{}))
	require.Empty(t, mustCountSubscriptionRows(t, svc, &dbsetting.PluginInstanceConfig{}))

	svc.WithEntitlementCheck(nil)
	// Failure after credential creation rolls back the whole subscription.
	require.NoError(t, db.Exec("CREATE TRIGGER deny_subscription BEFORE INSERT ON iam_role_permission BEGIN SELECT RAISE(ABORT,'test rollback'); END").Error)
	_, _, _, err = svc.Enable(ctx, tenant, p, nil)
	require.ErrorContains(t, err, "test rollback")
	require.Empty(t, mustCountSubscriptionRows(t, svc, &dbsetting.PluginInstanceConfig{}))
	require.NoError(t, db.Exec("DROP TRIGGER deny_subscription").Error)

	_, _, secret, err := svc.Enable(ctx, tenant, p, nil)
	require.NoError(t, err)
	require.NotEmpty(t, secret)
	var owner dbm.Role
	require.NoError(t, db.Where("tenant_uuid=? AND code=?", tenant, "role_owner").First(&owner).Error)
	var grants []dbm.RolePermission
	require.NoError(t, db.Find(&grants).Error)
	require.Len(t, grants, 1)
	require.Equal(t, owner.ID, grants[0].RoleID)
	require.Equal(t, owner.UUID, grants[0].RoleUUID)
	require.Equal(t, permID, grants[0].PermissionID)
	require.NotEmpty(t, grants[0].PermissionUUID)
	require.NoError(t, db.Delete(&grants[0]).Error)
	_, err = svc.Disable(ctx, tenant, p.ID)
	require.NoError(t, err)
	p.Version = "0.1.9"
	_, _, secret, err = svc.Enable(ctx, tenant, p, nil)
	require.NoError(t, err)
	require.Empty(t, secret)
	require.Empty(t, mustCountSubscriptionRows(t, svc, &dbm.RolePermission{}))
}

func mustCountSubscriptionRows(t *testing.T, svc *TenantPluginInstanceService, model any) int64 {
	t.Helper()
	var count int64
	require.NoError(t, svc.requireRepo().DB().Model(model).Count(&count).Error)
	return count
}
