package bootstrap

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	agentsvc "github.com/ArtisanCloud/PowerX/internal/service/agent"
	authz "github.com/ArtisanCloud/PowerX/internal/service/agent_authz"
	adapter "github.com/ArtisanCloud/PowerX/internal/service/agent_routing/spustatus"
	iam "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/iam"
	baseline "github.com/ArtisanCloud/PowerX/pkg/corex/iam/authorizationbaseline"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestSPUDefaultsEnableOnceBeforeFirstTurn(t *testing.T) {
	id := uuid.New()
	var scope uuid.UUID
	var version string
	request := dualSPUResponse(t, id, func() (uuid.UUID, string, int) { return scope, version, 1 })
	db, ctx, run, router, runtime := statusFixture(t, tenantA, uuid.NewString(), "sha256:"+strings.Repeat("a", 64), request)
	upgradeSPU(t, db, runtime)
	// Match the production connection factory. Without this guard SQLite
	// silently accepts isolation modes that IAM rejects on every write.
	require.NoError(t, baseline.Install(db))
	require.True(t, baseline.Managed(db))
	svc, admin, p := runtime.admission, runtime.admin, runtime.principal
	admin = reqctx.WithClaims(admin, &reqctx.CoreXClaims{Scope: "access", UserID: 2, IsRoot: true, UserUUID: reqctx.GetUserUUID(admin),
		TenantUUID: p.Tenant.String(), MemberID: reqctx.GetMemberID(admin), MemberUUID: reqctx.GetMemberUUID(admin)})
	var agent agentmodel.Agent
	require.NoError(t, db.Where("uuid = ?", p.Agent).Take(&agent).Error)
	require.NoError(t, db.Model(&agent).Update("status", agentmodel.AgentStatusDisabled).Error)
	// Retain only the two grants from the original Skill bindings and no
	// member grants. Fixture changes are confined to this in-memory database.
	require.NoError(t, db.Unscoped().Where("agent_uuid = ? AND capability_id NOT IN ?", p.Agent, []string{spu.Read, spu.ListRead}).
		Delete(&agentmodel.AgentCapabilityGrant{}).Error)
	require.NoError(t, db.Unscoped().Where("agent_uuid = ?", p.Agent).Delete(&agentmodel.AgentAccessGrant{}).Error)
	var reader iam.Role
	require.NoError(t, db.Where("code = ?", "status_reader").Take(&reader).Error)
	require.NoError(t, db.Where("role_id = ?", reader.ID).Delete(&iam.RolePermission{}).Error)

	scope, version = approveList(t, p, []string{id.String()})
	handled, err := svc.EnableSPUDefaults(admin, p.Env, &agent, "")
	require.NoError(t, err)
	require.False(t, handled, "temporary grants must never install defaults")
	row := adapter.Preset{Principal: p, Reference: scope, RevisionNumber: 1, UserIDs: []uuid.UUID{id},
		Products: []adapter.ApprovedProduct{{ID: id, Code: "PX-DEMO-001"}}}
	write := func(q adapter.Preset) {
		t.Helper()
		data, err := json.Marshal(map[string]any{"schema": adapter.PresetSchema, "bindings": []adapter.Preset{q}})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(os.Getenv(adapter.ScopeFileEnv), data, 0600))
	}
	write(row)
	checkDB := func(status string, caps, access, roles, bindings, grants int64) {
		t.Helper()
		require.NoError(t, db.Where("uuid = ?", p.Agent).Take(&agent).Error)
		require.Equal(t, status, agent.Status)
		for table, n := range map[any]int64{&agentmodel.AgentCapabilityGrant{}: caps, &agentmodel.AgentAccessGrant{}: access,
			&iam.Role{}: roles, &iam.RoleBinding{}: bindings, &iam.RolePermission{}: grants} {
			var count int64
			require.NoError(t, db.Model(table).Count(&count).Error)
			require.Equal(t, n, count, "%T", table)
		}
	}
	enable := func(want error) {
		t.Helper()
		handled, err := svc.EnableSPUDefaults(admin, p.Env, &agent, "")
		require.True(t, handled)
		require.ErrorIs(t, err, want)
	}
	for _, other := range []struct {
		actor  bool
		caller string
	}{{false, ""}, {true, spu.Plugin}} {
		who := ctx
		if other.actor {
			who = admin
		}
		handled, err := svc.EnableSPUDefaults(who, p.Env, &agent, other.caller)
		require.True(t, handled)
		require.ErrorIs(t, err, ErrSPUDefaultsAdmin)
	}
	_, err = svc.EnableSPUDefaults(reqctx.WithIsRoot(ctx, true), p.Env, &agent, "")
	require.ErrorIs(t, err, ErrSPUDefaultsAdmin, "a root claim alone cannot provision")
	enable(errProductAccess)
	checkDB(agentmodel.AgentStatusDisabled, 2, 0, 1, 1, 0)

	product := iam.Permission{Source: "plugin:" + spu.Plugin, Module: "product", Resource: "spu", Action: "read",
		Status: iam.PermissionStatusActive, Effect: "allow"}
	require.NoError(t, db.Create(&product).Error)
	require.NoError(t, db.Create(&iam.RolePermission{RoleID: reader.ID, RoleUUID: reader.UUID,
		PermissionID: product.ID, PermissionUUID: product.PermissionUUID}).Error)
	expired := row
	expired.Installation = uuid.New()
	write(expired)
	enable(errDefaultsSetup)
	active, name := agentmodel.AgentStatusActive, "运营助手"
	patch := agentsvc.AgentPatch{Status: &active, Name: &name}
	before := agent.Name
	updated, err := svc.UpdateSPUAgent(admin, p.Env, &agent, patch)
	require.ErrorIs(t, err, errDefaultsSetup)
	require.Nil(t, updated)
	checkDB(agentmodel.AgentStatusDisabled, 2, 0, 1, 1, 1)
	require.Equal(t, before, agent.Name)
	write(row)
	require.NoError(t, db.Model(&agentmodel.AgentCapabilityGrant{}).Where("capability_id = ?", spu.Read).Update("status", "disabled").Error)
	enable(errDefaultsConflict)
	checkDB(agentmodel.AgentStatusDisabled, 2, 0, 1, 1, 1)
	require.NoError(t, db.Model(&agentmodel.AgentCapabilityGrant{}).Where("capability_id = ?", spu.Read).Update("status", "enabled").Error)
	updated, err = svc.UpdateSPUAgent(admin, p.Env, &agent, patch)
	require.NoError(t, err)
	require.NotNil(t, updated)
	require.Equal(t, name, updated.Name)
	checkDB(agentmodel.AgentStatusActive, 6, 1, 2, 2, 7)
	require.Equal(t, name, agent.Name)
	enable(nil)
	checkDB(agentmodel.AgentStatusActive, 6, 1, 2, 2, 7)
	require.Empty(t, runtime.calls)

	turn, plan, result := listTurn(t, ctx, router, run, runtime, "目前我们最新的有多少个商品，给我前十个就行", `{"limit":10}`)
	require.Equal(t, "routing.receipt_verified", result.Reason)
	require.NotNil(t, result.Products)
	require.EqualValues(t, 1, result.Products.Total)
	require.Equal(t, "PX-DEMO-001", result.Products.Items[0].Code)
	_, _, count := listTurn(t, ctx, router, run, runtime, "商品一共有多少件？", "{}")
	require.NotNil(t, count.Products)
	require.True(t, count.Products.CountOnly)
	queryStatus(t, ctx, router, run, runtime, "PX-DEMO-001", "草稿", true)
	checkDB(agentmodel.AgentStatusActive, 6, 1, 2, 2, 7)

	// A different role granting the same permission must not undo a
	// revocation from this preset. The other Skill can still be used.
	var listLink iam.RolePermission
	var listPermission iam.Permission
	require.NoError(t, db.Where("module = ? AND resource = ? AND action = ?", "commerce", "spu_list", "read").Take(&listPermission).Error)
	require.NoError(t, db.Where("permission_id = ? AND role_id <> ?", listPermission.ID, reader.ID).Take(&listLink).Error)
	require.NoError(t, db.Delete(&listLink).Error)
	alternative := iam.RolePermission{PermissionID: listPermission.ID, PermissionUUID: listPermission.PermissionUUID,
		RoleID: reader.ID, RoleUUID: reader.UUID}
	require.NoError(t, db.Create(&alternative).Error)
	_, err = router.Current(ctx, turn, plan)
	require.Error(t, err)
	enable(errDefaultsConflict)
	_, _, denied := listTurn(t, ctx, router, run, runtime, "商品一共有多少件？", "{}")
	require.Nil(t, denied.Products)
	require.Empty(t, runtime.calls)
	require.NoError(t, db.Delete(&alternative).Error)
	require.NoError(t, db.Create(&listLink).Error)
	// An old receipt is no longer valid if the source permission is narrowed.
	require.NoError(t, db.Model(&iam.RoleBinding{}).Where("role_id = ?", reader.ID).Update("data_scope", iam.ScopeSelf).Error)
	_, err = router.Current(ctx, turn, plan)
	require.Error(t, err)
	enable(errProductAccess)
	// The system Root grant is independent of the tenant's roles. Check the
	// live user, the exact plugin permission and the reviewed member role.
	system := iam.Role{Scope: "system", Code: "root", Name: "Root", Builtin: true}
	require.NoError(t, db.Create(&system).Error)
	require.NoError(t, db.Create(&iam.RolePermission{RoleID: system.ID, RoleUUID: system.UUID,
		PermissionID: product.ID, PermissionUUID: product.PermissionUUID}).Error)
	require.False(t, canReadProducts(db, p, 1))
	require.NoError(t, db.Model(&iam.User{}).Where("uuid = ?", p.User).UpdateColumn("is_root", true).Error)
	require.True(t, canReadProducts(db, p, 1))
	enable(nil)
	_, _, rootResult := listTurn(t, ctx, router, run, runtime, "商品一共有多少件？", "{}")
	require.NotNil(t, rootResult.Products)
	require.NoError(t, db.Where("role_id = ?", system.ID).Delete(&iam.RolePermission{}).Error)
	require.False(t, canReadProducts(db, p, 1))
	require.NoError(t, db.Unscoped().Delete(&system).Error)
	require.NoError(t, db.Model(&iam.User{}).Where("uuid = ?", p.User).UpdateColumn("is_root", false).Error)
	require.NoError(t, db.Model(&iam.RoleBinding{}).Where("role_id = ?", reader.ID).Update("data_scope", iam.ScopeTenant).Error)
	require.NoError(t, db.Model(&agentmodel.AgentAccessGrant{}).Where("agent_uuid = ?", p.Agent).Update("status", "disabled").Error)
	enable(errDefaultsConflict)
	require.NoError(t, db.Model(&agentmodel.AgentAccessGrant{}).Where("agent_uuid = ?", p.Agent).Update("status", "enabled").Error)
	require.NoError(t, db.Where("role_id <> ?", reader.ID).Delete(&iam.RoleBinding{}).Error)
	enable(errDefaultsConflict)
	checkDB(agentmodel.AgentStatusActive, 6, 1, 2, 1, 7)
}

func TestSPUDefaultsTrackedActivation(t *testing.T) {
	// A managed database maintains the system Root catalog on commit.
	// The tenant member still needs a separate six-permission reader role.
	id, scope := uuid.New(), uuid.New()
	req := dualSPUResponse(t, id, func() (uuid.UUID, string, int) { return scope, "", 1 })
	db, _, _, _, runtime := statusFixture(t, tenantA, uuid.NewString(), "sha256:"+strings.Repeat("a", 64), req)
	upgradeSPU(t, db, runtime)
	ag, p, admin := agentmodel.Agent{}, runtime.principal, runtime.admin
	admin = reqctx.WithClaims(admin, &reqctx.CoreXClaims{Scope: "access", UserID: 2, IsRoot: true, UserUUID: reqctx.GetUserUUID(admin),
		TenantUUID: p.Tenant.String(), MemberID: reqctx.GetMemberID(admin), MemberUUID: reqctx.GetMemberUUID(admin)})
	require.NoError(t, db.Model(&ag).Where("uuid = ?", p.Agent).Update("status", agentmodel.AgentStatusDisabled).Error)
	require.NoError(t, db.Where("uuid = ?", p.Agent).Take(&ag).Error)
	require.NoError(t, db.Where("role_id > 0").Delete(&iam.RolePermission{}).Error)
	require.NoError(t, db.Model(&iam.User{}).Where("uuid = ?", p.User).UpdateColumn("is_root", true).Error)
	require.NoError(t, db.AutoMigrate(&iam.AuthorizationTracking{}, &iam.AuthorizationStream{}, &iam.AuthorizationSegment{}))
	require.NoError(t, baseline.Install(db))
	product := iam.Permission{Source: "plugin:" + spu.Plugin, Module: "product", Resource: "spu", Action: "read",
		Status: iam.PermissionStatusActive, Effect: "allow"}
	require.NoError(t, db.Create(&product).Error)
	require.True(t, canReadProducts(db, p, 1))
	row := adapter.Preset{Principal: p, Reference: scope, RevisionNumber: 1, UserIDs: []uuid.UUID{id},
		Products: []adapter.ApprovedProduct{{ID: id, Code: "PX-DEMO-001"}}}
	raw, err := json.Marshal(map[string]any{"schema": adapter.PresetSchema, "bindings": []adapter.Preset{row}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(os.Getenv(adapter.ScopeFileEnv), raw, 0600))
	var before, after int64
	require.NoError(t, db.Model(&iam.RolePermission{}).Count(&before).Error)
	for range 2 {
		handled, err := runtime.admission.EnableSPUDefaults(admin, p.Env, &ag, "")
		require.True(t, handled)
		require.NoError(t, err)
		require.NoError(t, db.Where("uuid = ?", p.Agent).Take(&ag).Error)
		require.Equal(t, agentmodel.AgentStatusActive, ag.Status)
		require.NoError(t, db.Model(&iam.RolePermission{}).Count(&after).Error)
		require.Equal(t, before+6, after)
		require.True(t, presetReady(db, p, 1, scope, nil))
	}
	require.Empty(t, runtime.calls)

	// Simulate a revocation that committed after a reader saw no row.
	// A default can never overwrite either kind of explicit decision.
	access := authz.NewService(db)
	var cap agentmodel.AgentCapabilityGrant
	require.NoError(t, db.Where("agent_uuid = ? AND capability_id = ?", p.Agent, spu.ListInspect).Take(&cap).Error)
	require.NoError(t, db.Model(&cap).Update("status", "disabled").Error)
	err = access.CreateAgentGrants(admin, p.Env, p.Tenant.String(), p.Agent, reqctx.GetUserUUID(admin), []authz.AgentGrantInput{{
		CapabilityUUID: cap.CapabilityUUID, PermissionCode: cap.PermissionCode, Enabled: true,
	}})
	require.ErrorContains(t, err, "UNIQUE constraint")
	require.NoError(t, db.First(&cap, cap.ID).Error)
	require.Equal(t, "disabled", cap.Status)
	var grant agentmodel.AgentAccessGrant
	require.NoError(t, db.Where("agent_uuid = ? AND subject_uuid = ?", p.Agent, p.Member.String()).Take(&grant).Error)
	require.NoError(t, db.Model(&grant).Update("status", "disabled").Error)
	err = access.CreateAgentAccessGrants(admin, p.Env, p.Tenant.String(), p.Agent, reqctx.GetUserUUID(admin), []authz.AgentAccessGrantInput{{
		SubjectType: grant.SubjectType, SubjectUUID: grant.SubjectUUID, Enabled: true,
	}})
	require.ErrorContains(t, err, "UNIQUE constraint")
	require.NoError(t, db.First(&grant, grant.ID).Error)
	require.Equal(t, "disabled", grant.Status)
}
