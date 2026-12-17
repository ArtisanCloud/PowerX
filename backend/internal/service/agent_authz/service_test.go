package agent_authz

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	"github.com/ArtisanCloud/PowerX/pkg/cache"
	capmodels "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

func TestParsePermissionCode(t *testing.T) {
	module, resource, action, ok := ParsePermissionCode("base.templates:create")
	require.True(t, ok)
	require.Equal(t, "base", module)
	require.Equal(t, "templates", resource)
	require.Equal(t, "create", action)

	_, _, _, ok = ParsePermissionCode("base.templates")
	require.False(t, ok)
}

func TestParsePermissionCodeForPluginUsesPluginIDBoundary(t *testing.T) {
	module, resource, action, ok := ParsePermissionCodeForPlugin("com.powerx.plugins.base.template:create", "com.powerx.plugins.base")
	require.True(t, ok)
	require.Equal(t, "com.powerx.plugins.base", module)
	require.Equal(t, "template", resource)
	require.Equal(t, "create", action)

	module, resource, action, ok = ParsePermissionCodeForPlugin("com.powerx.plugins.ecommerce.product.category:read", "com.powerx.plugins.ecommerce")
	require.True(t, ok)
	require.Equal(t, "com.powerx.plugins.ecommerce", module)
	require.Equal(t, "product.category", resource)
	require.Equal(t, "read", action)
}

func TestPermissionCodesFromRecordRequiresStructuredCodes(t *testing.T) {
	record := capmodels.CapabilityRecord{
		PluginID:  "base",
		ToolScope: datatypes.JSON([]byte(`["base.templates:read","freeform-scope"]`)),
	}
	require.Equal(t, []string{"base.templates:read"}, permissionCodesFromRecord(record))
}

func TestPermissionCodesFromRecordDerivesCoreScope(t *testing.T) {
	record := capmodels.CapabilityRecord{
		PluginID:  "corex.platform",
		ToolScope: datatypes.JSON([]byte(`["agent.session"]`)),
	}
	require.Equal(t, []string{"corex.agent.session:use"}, permissionCodesFromRecord(record))
}

func TestPermissionCodesFromRecordReadsExplicitAnnotation(t *testing.T) {
	record := capmodels.CapabilityRecord{
		PluginID:    "base",
		ToolScope:   datatypes.JSON([]byte(`["freeform-scope"]`)),
		Annotations: datatypes.JSON([]byte(`{"permission_code":"base.templates:create"}`)),
	}
	require.Equal(t, []string{"base.templates:create"}, permissionCodesFromRecord(record))
}

func TestPermissionCodesFromRecordReadsDottedPluginAnnotation(t *testing.T) {
	record := capmodels.CapabilityRecord{
		PluginID:    "com.powerx.plugins.base",
		Annotations: datatypes.JSON([]byte(`{"permission_codes":["com.powerx.plugins.base.template:create"]}`)),
	}
	require.Equal(t, []string{"com.powerx.plugins.base.template:create"}, permissionCodesFromRecord(record))
}

func TestAnnotationLocaleTextMap(t *testing.T) {
	record := capmodels.CapabilityRecord{
		Annotations: datatypes.JSON([]byte(`{
			"title_i18n": {
				"zh-CN": "创建模板",
				"en": "Create template",
				"empty": ""
			}
		}`)),
	}

	require.Equal(t, map[string]string{
		"zh-CN": "创建模板",
		"en":    "Create template",
	}, annotationLocaleTextMap(record, "title_i18n"))
}

func TestBaselineGrantAllowed(t *testing.T) {
	ownerPluginID := "com.powerx.plugins.base.local"
	agent := &agentmodel.Agent{OwnerPluginID: &ownerPluginID}

	require.True(t, baselineGrantAllowed(agent, "corex.platform"))
	require.True(t, baselineGrantAllowed(agent, "corex.iam"))
	require.False(t, baselineGrantAllowed(agent, "com.powerx.plugins.base.local"))
	require.False(t, baselineGrantAllowed(agent, "com.powerx.coreevil"))
	require.False(t, baselineGrantAllowed(agent, "com.powerx.plugins.ecommerce"))
	require.False(t, baselineGrantAllowed(&agentmodel.Agent{}, "com.powerx.plugins.base.local"))
}

func TestModuleFromRecordReadsAnnotation(t *testing.T) {
	record := capmodels.CapabilityRecord{
		PluginID:    "corex.platform",
		Annotations: datatypes.JSON([]byte(`{"module":"iam","permission_code":"corex.iam.member:read"}`)),
	}

	require.Equal(t, "iam", moduleFromRecord(record))
}

func TestIAMRequirementsForCoreRESTCapabilityUsesRESTBinding(t *testing.T) {
	capability := GrantableCapability{
		PluginID:       "corex.platform",
		Module:         "admin",
		PermissionCode: "corex.rest:get_api_v1_admin_agents",
		Protocols: datatypes.JSON([]byte(`[
			{"channel":"rest","method":"GET","endpoint":"/api/v1/admin/agents"}
		]`)),
	}

	require.Equal(t, []iamRequirement{{
		Module:   "admin",
		Resource: "admin_agents",
		Action:   "list",
	}}, iamRequirementsForGrantableCapability(capability))
}

func TestEffectivePermissionsCacheInvalidatesByAgentVersion(t *testing.T) {
	ctx := context.Background()
	svc := &Service{cache: cache.NewMemoryCache(), cacheTTL: time.Minute}
	agentUUID := uuid.New()
	result := EffectivePermissionsResult{
		TenantUUID:         "tenant-a",
		UserUUID:           uuid.NewString(),
		MemberUUID:         uuid.NewString(),
		AgentUUID:          agentUUID,
		AgentAccessAllowed: true,
		Items: []EffectivePermissionItem{{
			CapabilityID:     "capability.one",
			PermissionCode:   "corex.agent:read",
			Policy:           datatypes.JSON(`{"runtime_contract":{"verification_required":true,"side_effect_evidence_schema":"agent.invocation/v1"}}`),
			EffectiveAllowed: true,
		}},
	}

	require.NoError(t, svc.setCachedEffectivePermissions(ctx, "dev", result.TenantUUID, result.UserUUID, result.MemberUUID, 100, false, agentUUID, result))
	cached, ok, err := svc.getCachedEffectivePermissions(ctx, "dev", result.TenantUUID, result.UserUUID, result.MemberUUID, 100, false, agentUUID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, result.Items[0].CapabilityID, cached.Items[0].CapabilityID)
	require.JSONEq(t, string(result.Items[0].Policy), string(cached.Items[0].Policy))
	publicJSON, err := json.Marshal(cached)
	require.NoError(t, err)
	require.NotContains(t, string(publicJSON), "runtime_contract")
	require.NotContains(t, string(publicJSON), "agent.invocation/v1")
	key, err := svc.effectivePermissionsCacheKey(ctx, "dev", result.TenantUUID, result.UserUUID, result.MemberUUID, 100, false, agentUUID)
	require.NoError(t, err)
	oldKey := strings.Replace(key, ":v4:", ":v3:", 1)
	require.NoError(t, svc.cache.Delete(ctx, key))
	require.NoError(t, svc.cache.Set(ctx, oldKey, publicJSON, time.Minute))
	_, ok, err = svc.getCachedEffectivePermissions(ctx, "dev", result.TenantUUID, result.UserUUID, result.MemberUUID, 100, false, agentUUID)
	require.NoError(t, err)
	require.False(t, ok, "旧版本缓存不能继续丢失执行契约")
	require.NoError(t, svc.setCachedEffectivePermissions(ctx, "dev", result.TenantUUID, result.UserUUID, result.MemberUUID, 100, false, agentUUID, result))

	require.NoError(t, svc.invalidateAgentEffectivePermissionsCache(ctx, "dev", result.TenantUUID, agentUUID))
	_, ok, err = svc.getCachedEffectivePermissions(ctx, "dev", result.TenantUUID, result.UserUUID, result.MemberUUID, 100, false, agentUUID)
	require.NoError(t, err)
	require.False(t, ok)
}

func TestEffectivePermissionsCacheRejectsIncompletePolicies(t *testing.T) {
	ctx := context.Background()
	svc := &Service{cache: cache.NewMemoryCache(), cacheTTL: time.Minute}
	agentID := uuid.New()
	key, err := svc.effectivePermissionsCacheKey(ctx, "dev", "tenant", "user", "", 0, true, agentID)
	require.NoError(t, err)
	for _, raw := range []string{
		`{"result":{"items":[{"capability_id":"cap.one"}]}}`,
		`{"result":{"items":[{"capability_id":"cap.one"}]},"policies":[]}`,
	} {
		require.NoError(t, svc.cache.Set(ctx, key, []byte(raw), time.Minute))
		_, hit, err := svc.getCachedEffectivePermissions(ctx, "dev", "tenant", "user", "", 0, true, agentID)
		require.ErrorContains(t, err, "policies incomplete")
		require.False(t, hit)
	}
	result := EffectivePermissionsResult{Items: []EffectivePermissionItem{
		{CapabilityID: "cap.empty"},
		{CapabilityID: "cap.review", Policy: datatypes.JSON(`{"runtime_contract":{"human_approval_required":true,"verification_required":true,"side_effect_evidence_schema":"scheduler.job/v1"}}`)},
	}}
	require.NoError(t, svc.setCachedEffectivePermissions(ctx, "dev", "tenant", "user", "", 0, true, agentID, result))
	cached, hit, err := svc.getCachedEffectivePermissions(ctx, "dev", "tenant", "user", "", 0, true, agentID)
	require.NoError(t, err)
	require.True(t, hit)
	require.Len(t, cached.Items, 2)
	require.JSONEq(t, string(result.Items[1].Policy), string(cached.Items[1].Policy))
}
