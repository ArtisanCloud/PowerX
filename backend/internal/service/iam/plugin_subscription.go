package iam

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	dbm "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/iam"
	iam "github.com/ArtisanCloud/PowerX/pkg/corex/iam"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/pluginpermission"
	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
)

// InitializePluginRoleGrants is called inside the first subscription transaction.
// Both the installed manifest and the active IAM entry must explicitly declare
// the role. Never infer a grant from a route, a service permission or a name.
func (s *RBACService) InitializePluginRoleGrants(ctx context.Context, tenantUUID string, plugin plugin_mgr.Plugin) error {
	pluginID := strings.TrimSpace(plugin.ID)
	declared := make(map[string]plugin_mgr.PermissionSpec)
	for _, spec := range plugin.Permissions {
		code := strings.TrimSpace(spec.PermissionCode)
		if code != "" && spec.DataScope == "tenant" && len(spec.DefaultRoleGrants) > 0 && spec.Type != "api" && spec.APIKey == nil && !spec.AllowAPIKey {
			declared[code] = spec
		}
	}
	if len(declared) == 0 || pluginID == "" || strings.TrimSpace(tenantUUID) == "" {
		return nil
	}

	var permissions []dbm.Permission
	db := s.db.WithContext(ctx)
	if err := db.Where("source = ? AND status = ? AND effect = ? AND allow_api_key = ?", "plugin:"+pluginID, dbm.PermissionStatusActive, "allow", false).
		Find(&permissions).Error; err != nil {
		return err
	}
	byRole := make(map[string][]uint64)
	for _, permission := range permissions {
		code := pluginpermission.EffectivePluginPermissionCode(permission)
		spec, ok := declared[code]
		if !ok {
			continue
		}
		var meta map[string]any
		if json.Unmarshal(permission.Meta, &meta) != nil || meta["plugin_id"] != pluginID || meta["permission"] != code {
			continue
		}
		item := pluginPermissionCatalogItemFromRow(permission, meta)
		if item.RegistrationStatus != "registered" || item.Type != spec.Type || item.DataScope != "tenant" {
			continue
		}
		for _, role := range item.DefaultRoleGrants {
			if slices.Contains(spec.DefaultRoleGrants, role) {
				byRole[role] = append(byRole[role], permission.ID)
			}
		}
	}
	if len(byRole) == 0 {
		return nil
	}
	var roles []dbm.Role
	builtins := []iam.RoleCode{iam.CodeRoleOwner, iam.CodeRoleAdmin, iam.CodeRoleUser, iam.CodeRoleReadonly, iam.CodeRoleVendor}
	if err := db.Where("tenant_uuid = ? AND scope = ? AND builtin = ? AND code IN ?", tenantUUID, iam.RoleScopeTenant, true, builtins).
		Find(&roles).Error; err != nil {
		return err
	}
	for _, role := range roles {
		if ids := byRole[string(role.Code)]; len(ids) > 0 {
			if err := s.rpr.GrantByIDsTx(db, role.ID, ids); err != nil {
				return err
			}
		}
	}
	return invalidateAgentEffectivePermissionsIAMCache(ctx, tenantUUID)
}
