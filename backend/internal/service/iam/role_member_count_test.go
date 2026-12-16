package iam

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	core "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/iam"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestRoleMemberCounts(t *testing.T) {
	db := setupRBACServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&m.Member{}, &m.RoleBinding{}))
	checkRoleMemberCounts(t, db)
}

func TestRoleMemberCountsPostgres(t *testing.T) {
	dsn := os.Getenv("POWERX_STORAGE_CONTROL_TEST_DSN")
	if !strings.HasPrefix(dsn, "host=/tmp/powerx-control-owned-home.") {
		t.Skip("requires powerx-home pg-test isolated socket")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	prev := core.PowerXSchema
	defer func() { core.PowerXSchema = prev }()
	core.PowerXSchema = "role_counts_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	require.NoError(t, tx.Exec("CREATE SCHEMA "+core.PowerXSchema).Error)
	require.NoError(t, tx.AutoMigrate(&m.Role{}, &m.Member{}, &m.RoleBinding{}))
	checkRoleMemberCounts(t, tx)
}

func checkRoleMemberCounts(t *testing.T, db *gorm.DB) {
	t.Helper()
	tenant, other := uuid.NewString(), uuid.NewString()
	ctx := reqctx.WithClaims(context.Background(), &reqctx.CoreXClaims{Scope: "access", UserID: 1, IsRoot: true, TenantUUID: tenant})
	scope := RoleContext{IsRoot: true, TenantUUID: tenant}
	roles := NewRoleService(db)
	a, _, err := roles.CreateWithPerms(ctx, scope, &m.Role{TenantUUID: tenant, Scope: "tenant", Code: "reviewer", Name: "审核员"}, nil)
	require.NoError(t, err)
	require.EqualValues(t, 0, *a.MemberCount)
	b := m.Role{TenantUUID: tenant, Scope: "tenant", Code: "editor", Name: "编辑", Builtin: true}
	sameCode := m.Role{TenantUUID: other, Scope: "tenant", Code: a.Code, Name: a.Name}
	system := m.Role{Scope: "system", Code: "support", Name: "Support"}
	for _, role := range []*m.Role{&b, &sameCode, &system} {
		require.NoError(t, db.Create(role).Error)
	}
	first := m.Member{TenantUUID: tenant, Username: "first", UserID: 2}
	second := m.Member{TenantUUID: tenant, Username: "second", UserID: 3}
	foreign := m.Member{TenantUUID: other, Username: "first", UserID: 2}
	for _, member := range []*m.Member{&first, &second, &foreign} {
		require.NoError(t, db.Create(member).Error)
	}
	assign := func(member m.Member, ids ...string) {
		t.Helper()
		require.NoError(t, NewMemberService(db).replaceMemberRolesTx(ctx, db, member.TenantUUID, member.ID, ids, false))
	}
	queries := 0
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:member_counts", func(*gorm.DB) { queries++ }))
	check := func(wantA, wantB int64) {
		t.Helper()
		queries = 0
		page, err := roles.List(ctx, scope, ListOpt{TenantUUID: &tenant, Page: 1, Size: 20})
		require.NoError(t, err)
		require.Equal(t, 1, queries, "one aggregate for both roles")
		got := map[uint64]int64{}
		for _, role := range page.List {
			got[role.ID] = *role.MemberCount
		}
		require.Equal(t, map[uint64]int64{a.ID: wantA, b.ID: wantB}, got)
		detail, err := roles.Get(ctx, scope, a.ID)
		require.NoError(t, err)
		require.Equal(t, wantA, *detail.MemberCount)
	}
	check(0, 0)
	assign(first, a.UUID.String())
	check(1, 0)
	assign(second, a.UUID.String())
	check(2, 0)
	assign(first, b.UUID.String())
	check(1, 1)
	assign(second, a.UUID.String(), b.UUID.String())
	check(1, 2)
	assign(foreign, sameCode.UUID.String())
	require.NoError(t, db.Model(&second).Update("status", 0).Error)
	bind := func(tenantID string, member m.Member, subject m.SubjectType) {
		t.Helper()
		require.NoError(t, db.Create(&m.RoleBinding{RoleUUID: a.UUID.String(), RoleID: a.ID, TenantUUID: tenantID,
			SubjectType: subject, SubjectID: member.ID, SubjectUUID: member.UUID.String(), DataScope: m.ScopeSelf}).Error)
	}
	bind(tenant, second, m.SubMember)
	bind(tenant, foreign, m.SubMember)
	bind(other, foreign, m.SubMember)
	for _, subject := range []m.SubjectType{m.SubTeam, m.SubOrg, m.SubPosition, m.SubGroup, m.SubService} {
		bind(tenant, first, subject)
	}
	check(1, 2)
	require.NoError(t, db.Delete(&second).Error)
	check(0, 1)
	page, err := roles.List(ctx, scope, ListOpt{})
	require.NoError(t, err)
	require.Len(t, page.List, 4)
	for _, role := range page.List {
		switch role.ID {
		case sameCode.ID:
			require.EqualValues(t, 1, *role.MemberCount)
		case system.ID:
			raw, err := json.Marshal(role)
			require.NoError(t, err)
			require.Contains(t, string(raw), `"member_count":null`)
		case a.ID:
			require.Zero(t, *role.MemberCount)
		}
	}
}

func TestRoleMemberCountsTenantScope(t *testing.T) {
	f := newRoleManagementFixture(t)
	f.grant(t, "read")
	s := NewRoleService(f.db)
	actor := RoleContext{TenantUUID: f.actor.TenantUUID}
	other := m.Role{Scope: "tenant", TenantUUID: uuid.NewString(), Code: f.role.Code, Name: "Other"}
	require.NoError(t, f.db.Create(&other).Error)
	page, err := s.List(f.ctx, actor, ListOpt{TenantUUID: &other.TenantUUID})
	require.NoError(t, err)
	require.Len(t, page.List, 1)
	require.Equal(t, f.role.ID, page.List[0].ID)
	require.EqualValues(t, 1, *page.List[0].MemberCount)
	_, err = s.Get(f.ctx, actor, other.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

// 使用 AI Craft 企划审核权限回归 Core 授权与人数，未安装插件也可独立运行。
func TestRoleMemberCountsCraftPlanner(t *testing.T) {
	f := newRoleManagementFixture(t)
	tenant := f.actor.TenantUUID
	root := reqctx.WithClaims(context.Background(), &reqctx.CoreXClaims{Scope: "access", UserID: 2, IsRoot: true})
	role := m.Role{TenantUUID: tenant, Scope: "tenant", Code: "planner", Name: "企划"}
	require.NoError(t, f.db.Create(&role).Error)
	p := m.Permission{Module: "production", Resource: "sample_track", Action: "planner_review",
		Source: "plugin:com.powerx.plugins.ai-craft", Status: "active", Effect: "allow"}
	require.NoError(t, f.db.Create(&p).Error)
	require.NoError(t, f.db.Create(&m.RolePermission{RoleID: role.ID, RoleUUID: role.UUID, PermissionID: p.ID, PermissionUUID: p.PermissionUUID}).Error)
	check := func(want int64) {
		t.Helper()
		view, err := NewRoleService(f.db).Get(root, RoleContext{IsRoot: true}, role.ID)
		require.NoError(t, err)
		require.Equal(t, want, *view.MemberCount)
		allowed, err := NewRBACService(f.db).EnforceWithSource(f.ctx, f.actor, tenant, f.member.ID, p.Module, p.Resource, p.Action, p.Source)
		require.NoError(t, err)
		require.Equal(t, want == 1, allowed)
	}
	check(0)
	members := NewMemberService(f.db)
	require.NoError(t, members.replaceMemberRolesTx(root, f.db, tenant, f.member.ID, []string{role.UUID.String()}, false))
	check(1)
	require.NoError(t, members.replaceMemberRolesTx(root, f.db, tenant, f.member.ID, []string{f.role.UUID.String()}, false))
	check(0)
}
