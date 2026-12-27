package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	agentsvc "github.com/ArtisanCloud/PowerX/internal/service/agent"
	authz "github.com/ArtisanCloud/PowerX/internal/service/agent_authz"
	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	adapter "github.com/ArtisanCloud/PowerX/internal/service/agent_routing/spustatus"
	"github.com/ArtisanCloud/PowerX/internal/service/skills"
	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	capmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability"
	reg "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	iam "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/iam"
	install "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/plugin_install"
	skillmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/skills"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const listRoot = "../../../service/agent_routing/spustatus/testdata/0.4.16"

func approveList(t *testing.T, p adapter.Principal, ids []string) (uuid.UUID, string) {
	t.Helper()
	scope := uuid.New()
	approval := func() map[string]any {
		raw, err := json.Marshal(p)
		require.NoError(t, err)
		var a map[string]any
		require.NoError(t, json.Unmarshal(raw, &a))
		a["expires_at"] = time.Now().UTC().Add(time.Hour)
		return a
	}
	status, letters, explicit, list := approval(), approval(), approval(), approval()
	status["approval_uuid"], status["spu_code"] = uuid.New(), "PX-DEMO-001"
	letters["approval_uuid"], letters["spu_code"] = uuid.New(), "PX-BAG-NAVY"
	explicit["approval_uuid"], explicit["spu_code"] = uuid.New(), "CANVAS"
	list["scope_uuid"], list["scope_revision"] = scope, 1
	list["user_all"], list["agent_all"] = false, false
	list["user_spu_uuids"], list["agent_spu_uuids"] = ids, ids
	raw, err := json.Marshal(map[string]any{"schema": "powerx.ecommerce.spu-grants/v2",
		"approvals": []any{status, letters, explicit}, "list_approvals": []any{list}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(os.Getenv(adapter.ScopeFileEnv), raw, 0600))
	raw, err = json.Marshal([]any{spu.ListVersion, p.Tenant, "powerx:business-routing", p.User, p.Agent, scope, 1, "explicit", ids})
	require.NoError(t, err)
	return scope, spu.Digest(raw)
}

// Exercise the same tenant, existing draft, original managed agent and
// permission identities across a completed plugin installation.
func upgradeSPU(t *testing.T, db *gorm.DB, runtime *statusRuntime) {
	t.Helper()
	admin, admission, p := runtime.admin, runtime.admission, runtime.principal
	tenant, owner := p.Tenant.String(), spu.Plugin
	agents := agentsvc.NewAgentService(db, skills.NewRuntimeDependencyService(db))
	ag, err := agents.GetByUUID(admin, p.Env, &tenant, p.Agent)
	require.NoError(t, err)
	require.NoError(t, agents.SetStatus(admin, p.Env, &tenant, ag.ID, agentmodel.AgentStatusDisabled))
	var before skillmodel.SkillDefinitionDraft
	require.NoError(t, db.Where("skill_id = ?", spu.Skill).Take(&before).Error)
	var original reg.CapabilityRecord
	require.NoError(t, db.Where("capability_id = ?", spu.Read).Take(&original).Error)
	var old m.RoutingBinding
	require.NoError(t, db.Where("agent_uuid = ?", ag.UUID).Take(&old).Error)
	p.Installation, p.Revision, p.Implementation = uuid.New(), uuid.NewString(), spu.ListImage
	instance := install.Installation{TenantUUID: tenant, ActorID: 2, ActorUUID: reqctx.GetUserUUID(admin), PluginID: owner,
		Version: spu.ListVersion, Status: "succeeded", RequestID: uuid.NewString(), PrivateRequest: []byte("{}"), InstalledRevision: p.Revision}
	instance.UUID = p.Installation
	require.NoError(t, db.Create(&instance).Error)
	runtime.principal, runtime.image = p, p.Implementation
	runtime.plugin.Version, runtime.plugin.ActivationID, runtime.plugin.Revision = spu.ListVersion, uuid.NewString(), p.Revision
	runtime.plugin.Paths.Root = listRoot
	status, _ := spu.ForSkill(spu.Skill, spu.ListVersion)
	list, _ := spu.ForSkill(spu.ListSkill, spu.ListVersion)
	installSPUPermissions(t, db, list.Operations())
	_, err = admission.Preview(admin, spu.ListImage)
	require.ErrorIs(t, err, routing.ErrDependency, "old sync cannot register a new installation")
	advance := func(review StatusReview) StatusReview {
		t.Helper()
		out, err := admission.Apply(admin, StatusChange{Stage: review.Stage, Review: review.Review, Implementation: p.Implementation})
		require.NoError(t, err, "%s %s", review.Skill, review.Stage)
		return out
	}
	for _, spec := range []spu.Profile{status, list} {
		admission.SkillID = spec.Skill
		syncSPUSkill(t, admin, db, spec, listRoot)
		review, err := admission.Preview(admin, p.Implementation)
		require.NoError(t, err, spec.Skill)
		require.Equal(t, "capabilities", review.Stage)
		require.Equal(t, spec.Skill, review.Skill)
		require.Len(t, review.Permissions, 3)
		next := advance(review)
		require.Equal(t, "definition", next.Stage)
		require.Len(t, next.Capabilities, 3)
		if spec.Skill == spu.Skill {
			require.Equal(t, original.UUID, next.Capabilities[spu.Read])
			require.Equal(t, before.CurrentRevisionUUID, next.Definition)
		}
		updated := advance(next)
		require.Equal(t, "agent_binding", updated.Stage)
		require.Equal(t, ag.UUID.String(), updated.Agent)
		_, err = admission.Apply(admin, StatusChange{Stage: next.Stage, Review: next.Review, Implementation: p.Implementation})
		require.ErrorIs(t, err, routing.ErrConflict)
	}
	var after skillmodel.SkillDefinitionDraft
	require.NoError(t, db.Where("skill_id = ?", spu.Skill).Take(&after).Error)
	require.Equal(t, before.UUID, after.UUID)
	require.NotEqual(t, before.CurrentRevisionUUID, after.CurrentRevisionUUID)
	var oldRevision skillmodel.SkillDefinitionRevision
	require.NoError(t, db.Where("uuid = ?", before.CurrentRevisionUUID).Take(&oldRevision).Error)
	require.Equal(t, spu.SkillChecksum, oldRevision.PublishedChecksum)
	var count int64
	require.NoError(t, db.Model(&capmodel.CapabilityContract{}).Count(&count).Error)
	require.EqualValues(t, 3, count)
	require.NoError(t, db.Model(&iam.RolePermission{}).Count(&count).Error)
	require.EqualValues(t, 3, count, "admission cannot grant member permissions")
	keys := []string{spu.Skill, spu.ListSkill}
	require.NoError(t, agents.SetStatus(admin, p.Env, &tenant, ag.ID, agentmodel.AgentStatusActive))
	saved, err := agents.Update(admin, p.Env, &tenant, ag.ID, agentsvc.AgentPatch{SkillIDs: &keys, ExpectedOwnerPluginID: &owner})
	require.NoError(t, err)
	require.Equal(t, ag.UUID, saved.UUID)
	require.NoError(t, db.Model(&agentmodel.Agent{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, db.Model(&agentmodel.AgentSkillBinding{}).Count(&count).Error)
	require.EqualValues(t, 2, count)
	var role iam.Role
	require.NoError(t, db.Where("code = ?", "status_reader").Take(&role).Error)
	var changes []authz.AgentGrantInput
	for _, op := range list.Operations() {
		module, resource, action := op.IAM()
		var perm iam.Permission
		require.NoError(t, db.Where("module = ? AND resource = ? AND action = ?", module, resource, action).Take(&perm).Error)
		require.NoError(t, db.Create(&iam.RolePermission{RoleID: role.ID, PermissionID: perm.ID,
			RoleUUID: role.UUID, PermissionUUID: perm.PermissionUUID}).Error)
		if op.ID != spu.ListRead {
			var rec reg.CapabilityRecord
			require.NoError(t, db.Where("capability_id = ?", op.ID).Take(&rec).Error)
			changes = append(changes, authz.AgentGrantInput{CapabilityUUID: rec.UUID, PermissionCode: op.Permission(), Enabled: true})
		}
	}
	grants, err := authz.NewServiceWithCache(db, nil).PatchAgentGrants(admin, p.Env, tenant, p.Agent, reqctx.GetUserUUID(admin), changes)
	require.NoError(t, err)
	require.Len(t, grants, 6)
	preview, err := admission.Preview(admin, p.Implementation)
	require.NoError(t, err)
	require.Equal(t, "routing", preview.Stage)
	require.Equal(t, old.Generation, preview.Generation)
	require.NoError(t, db.Exec("CREATE TEMP TRIGGER deny_merge BEFORE INSERT ON "+(&m.RoutingRevision{}).TableName()+
		" BEGIN SELECT RAISE(ABORT,'injected publication failure'); END").Error)
	_, err = admission.Apply(admin, StatusChange{Stage: preview.Stage, Review: preview.Review, Implementation: p.Implementation})
	require.ErrorContains(t, err, "injected publication failure")
	require.NoError(t, db.Exec("DROP TRIGGER deny_merge").Error)
	var still m.RoutingBinding
	require.NoError(t, db.Where("agent_uuid = ?", p.Agent).Take(&still).Error)
	require.JSONEq(t, string(old.Active), string(still.Active))
	require.Equal(t, old.Generation, still.Generation)
	active := advance(preview)
	require.Equal(t, "active", active.Stage)
	require.Equal(t, preview.RouteDigest, active.RouteDigest)
	require.Equal(t, old.Generation+2, active.Generation)
	var row m.RoutingRevision
	require.NoError(t, db.Where("uuid = ?", active.RouteRevision).Take(&row).Error)
	require.EqualValues(t, 2, row.Revision)
	require.Equal(t, p.Installation, row.SourceUUID)
	pkg, err := r.DecodePackageJSON(row.Definition)
	require.NoError(t, err)
	require.Len(t, pkg.Definitions(), 2)
	require.Equal(t, spu.Route, pkg.Definitions()[0].ID)
	require.Equal(t, spu.ListRoute, pkg.Definitions()[1].ID)
	admission.SkillID = spu.Skill
	recheck, err := admission.Preview(admin, p.Implementation)
	require.NoError(t, err)
	require.Equal(t, active.RouteRevision, recheck.RouteRevision)
}

func listTurn(t *testing.T, ctx context.Context, router *routing.Router, run routing.Run, runtime *statusRuntime, question, inputs string) (routing.Run, uuid.UUID, routing.Projection) {
	t.Helper()
	run.ID, run.Message, run.Revision = uuid.New(), uuid.New(), uuid.New()
	runtime.calls = nil
	choose := func(_ context.Context, _ string, options []routing.Candidate) ([]byte, error) {
		require.Len(t, options, 2)
		return []byte(fmt.Sprintf(`{"goals":[{"routes":[%q],"inputs":%s}]}`, spu.ListRoute, inputs)), nil
	}
	plan, handled, err := router.Plan(ctx, run, routing.Request{Text: question}, choose)
	require.NoError(t, err)
	require.True(t, handled)
	require.Len(t, plan.Goals, 1)
	result, err := router.Execute(ctx, run, plan.ID, plan.Goals[0].ID)
	require.NoError(t, err)
	return run, plan.ID, result
}

func dualSPUResponse(t *testing.T, id uuid.UUID, list func() (uuid.UUID, string, int)) func(plugin_mgr.PinnedHTTPRequest) ([]byte, error) {
	t.Helper()
	return func(in plugin_mgr.PinnedHTTPRequest) ([]byte, error) {
		scope, version, total := list()
		var body map[string]any
		require.NoError(t, json.Unmarshal(in.Body, &body))
		target, object, stamp := spu.ListRead, scope, version
		if strings.Contains(in.Path, "spu-status") {
			target, object, stamp = spu.Read, id, strings.Repeat("b", 64)
		}
		switch filepath.Base(in.Path) {
		case "prepare":
			return json.Marshal(map[string]any{"ready_to_execute": true, "capability_request": map[string]any{"capability_id": target, "payload": body}})
		case "inspect":
			require.Equal(t, spu.ListVersion, body["resource_version"])
			inspection := map[string]any{"tenant_uuid": tenantA, "allowed": true,
				"minimum": map[string]any{"effect": "read", "risk": "low", "approval": false, "confirmation": false}}
			if target == spu.Read {
				inspection["object_uuid"], inspection["object_version"] = object, stamp
			} else {
				inspection["scope_uuid"], inspection["scope_version"] = object, stamp
			}
			return json.Marshal(inspection)
		case "read":
			require.Equal(t, spu.ListVersion, body["resource_version"])
			receipt := map[string]any{"tenant_uuid": tenantA, "operation_uuid": body["operation_uuid"], "receipt_uuid": uuid.New(), "status": "completed"}
			if target == spu.Read {
				receipt["object_uuid"], receipt["value"] = object, "draft"
			} else {
				require.Equal(t, object.String(), body["scope_uuid"])
				require.Equal(t, stamp, body["scope_version"])
				items := []r.Product{}
				if total > 0 {
					items = append(items, r.Product{Code: "PX-DEMO-001", Name: "帆布包", Status: "draft", Updated: "2026-12-21T02:00:00Z"})
				}
				receipt["scope_uuid"], receipt["scope_version"], receipt["total"], receipt["items"] = object, stamp, total, items
			}
			return json.Marshal(receipt)
		}
		return nil, routing.ErrDependency
	}
}

func TestT009CompareBeforeSingleDispatch(t *testing.T) {
	var scope uuid.UUID
	var version string
	id := uuid.New()
	request := dualSPUResponse(t, id, func() (uuid.UUID, string, int) { return scope, version, 1 })
	db, ctx, run, router, runtime := statusFixture(t, tenantA, uuid.NewString(), "sha256:"+strings.Repeat("a", 64), request)
	original := run.Agent
	upgradeSPU(t, db, runtime)
	require.Equal(t, original, runtime.principal.Agent)
	scope, version = approveList(t, runtime.principal, []string{id.String()})
	assertComparison := func(plan uuid.UUID, expected string) {
		var row m.RoutingPlan
		require.NoError(t, db.Where("uuid=?", plan).Take(&row).Error)
		var saved []struct{ QueryPin, QueryComparison string }
		require.NoError(t, json.Unmarshal(row.Goals, &saved))
		require.Len(t, saved, 1)
		require.Len(t, saved[0].QueryPin, 64)
		require.Equal(t, expected, saved[0].QueryComparison)
	}
	status, _ := queryStatus(t, ctx, router, run, runtime, "PX-DEMO-001", "草稿", true)
	assertComparison(status, "equal")
	for question, mode := range map[string]string{"按评分排序的商品": "narrowed", "列出最近 30 天更新的商品": "different_rejection"} {
		_, plan, result := listTurn(t, ctx, router, run, runtime, question, "{}")
		require.Equal(t, "routing.spu_list_unsupported", result.Reason)
		require.Empty(t, runtime.calls)
		assertComparison(plan, mode)
	}
	// A follow-up must not silently discard the previous unsupported filter.
	const countRequest = "只要总数，不用列出前十件商品"
	_, _, follow := listTurn(t, ctx, router, run, runtime, countRequest, "{}")
	require.Equal(t, "clarify", follow.Status)
	require.Empty(t, runtime.calls)
	run.Session = uuid.New()
	next, plan, result := listTurn(t, ctx, router, run, runtime, countRequest, "{}")
	assertComparison(plan, "equal")
	require.NotNil(t, result.Products)
	require.True(t, result.Products.CountOnly)
	require.Empty(t, result.Products.Items)
	_, err := router.Execute(ctx, next, plan, result.Goal)
	require.NoError(t, err)
	require.Equal(t, []string{"prepare", "inspect", "prepare", "inspect", "read"}, runtime.calls)
	public, err := json.Marshal(result)
	require.NoError(t, err)
	require.NotContains(t, string(public), "QueryPin")
	require.NotContains(t, string(public), "PX-DEMO-001")
}

func TestT008RankingRebind(t *testing.T) {
	var scope uuid.UUID
	var version string
	id := uuid.New()
	request := dualSPUResponse(t, id, func() (uuid.UUID, string, int) { return scope, version, 1 })
	checked := func(in plugin_mgr.PinnedHTTPRequest) ([]byte, error) {
		if filepath.Base(in.Path) == "read" {
			var body struct{ Inputs map[string]int }
			require.NoError(t, json.Unmarshal(in.Body, &body))
			require.Equal(t, map[string]int{"limit": 1}, body.Inputs)
		}
		return request(in)
	}
	db, ctx, run, router, runtime := statusFixture(t, tenantA, uuid.NewString(), "sha256:"+strings.Repeat("a", 64), checked)
	upgradeSPU(t, db, runtime)
	scope, version = approveList(t, runtime.principal, []string{id.String()})
	const sales = "按近 30 天销量列出我能查看的前 10 件商品"
	const edit = "可以，改按最近更新时间，先给我看一件"
	for _, answer := range []string{"可以", "改按最近更新时间", "改按最近更新时间，先给我看一件，包含全店", edit} {
		run.Session = uuid.New()
		first, plan, blocked := listTurn(t, ctx, router, run, runtime, sales, "{}")
		require.Equal(t, "routing.spu_list_unsupported", blocked.Reason)
		view := router.ReplyCoverage(ctx, first, plan)
		require.Len(t, view, 4)
		stages := map[string]string{}
		for _, item := range view {
			stages[item.Role] = item.Stage
			require.Equal(t, "unused", item.Result)
		}
		require.Equal(t, map[string]string{"scope": "ready", "order": "unsupported", "window": "unsupported", "limit": "dependency"}, stages)
		require.Empty(t, runtime.calls)
		var row m.RoutingPlan
		require.NoError(t, db.Where("uuid=?", plan).Take(&row).Error)
		var saved []struct {
			Intake struct {
				Coverage struct{ Counts map[string]int }
			}
		}
		require.NoError(t, json.Unmarshal(row.Goals, &saved))
		require.Equal(t, map[string]int{"ready": 1, "needs_extension": 2, "blocked": 1}, saved[0].Intake.Coverage.Counts)
		old, err := router.Requirements(ctx, first, plan)
		require.NoError(t, err)
		next, p, result := listTurn(t, ctx, router, run, runtime, answer, `{"limit":10}`)
		if answer != edit {
			require.Empty(t, runtime.calls)
			require.Nil(t, result.Products)
			require.Equal(t, "clarify", result.Status)
			continue
		}
		require.NotNil(t, result.Products, "%+v", result)
		require.Equal(t, []string{"prepare", "inspect", "prepare", "inspect", "read"}, runtime.calls)
		var updated m.RoutingPlan
		require.NoError(t, db.Where("uuid=?", p).Take(&updated).Error)
		saved = nil
		require.NoError(t, json.Unmarshal(updated.Goals, &saved))
		require.Equal(t, map[string]int{"ready": 3}, saved[0].Intake.Coverage.Counts)
		current, err := router.Requirements(ctx, next, p)
		require.NoError(t, err)
		require.Equal(t, old.Task, current.Task)
		require.Equal(t, plan, *current.Previous)
		require.Len(t, current.Active, 3)
		revised := router.ReplyCoverage(ctx, next, p)
		require.Len(t, revised, 3)
		for _, item := range revised {
			require.Equal(t, "ready", item.Stage)
			require.Equal(t, "unknown", item.Result)
			require.Equal(t, item.Role == "scope", item.Earlier)
		}
		again, err := router.Execute(ctx, next, p, result.Goal)
		require.NoError(t, err)
		require.Equal(t, result, again)
		require.Len(t, runtime.calls, 5)
		original, err := router.Requirements(ctx, first, plan)
		require.NoError(t, err)
		require.Equal(t, old, original)
	}
}

func TestSPUListUpgradeKeepsStatusAndBindsScope(t *testing.T) {
	var scope uuid.UUID
	var version string
	id := uuid.New()
	total := 1
	request := dualSPUResponse(t, id, func() (uuid.UUID, string, int) { return scope, version, total })
	db, ctx, run, router, runtime := statusFixture(t, tenantA, uuid.NewString(), "sha256:"+strings.Repeat("a", 64), request)
	upgradeSPU(t, db, runtime)
	_, _, denied := listTurn(t, ctx, router, run, runtime, "商品总数", "{}")
	require.Empty(t, runtime.calls, "a status approval cannot authorize a list")
	require.Nil(t, denied.Products)
	scope, version = approveList(t, runtime.principal, []string{id.String()})
	queryStatus(t, ctx, router, run, runtime, "PX-DEMO-001", "草稿", true)
	for _, reply := range []string{"PX-BAG-NAVY", "spu_code=CANVAS"} {
		t.Run("clarification/"+reply, func(t *testing.T) {
			runtime.calls = nil
			prompt := run
			prompt.ID, prompt.Message, prompt.Revision, prompt.Session = uuid.New(), uuid.New(), uuid.New(), uuid.New()
			choose := func(_ context.Context, _ string, options []routing.Candidate) ([]byte, error) {
				require.Len(t, options, 2)
				return []byte(fmt.Sprintf(`{"goals":[{"routes":[%q],"inputs":{}}]}`, spu.Route)), nil
			}
			first, _, err := router.Plan(ctx, prompt, routing.Request{Text: "请查询商品状态"}, choose)
			require.NoError(t, err)
			require.Equal(t, "clarify", first.Goals[0].Outcome)
			require.Empty(t, runtime.calls)
			next := prompt
			next.ID, next.Message, next.Revision, next.Snapshot = uuid.New(), uuid.New(), uuid.New(), uuid.New()
			answer, _, err := router.Plan(ctx, next, routing.Request{Text: reply}, nil)
			require.NoError(t, err)
			require.Equal(t, "selected", answer.Goals[0].Outcome)
			for range 2 {
				result, err := router.Execute(ctx, next, answer.ID, answer.Goals[0].ID)
				require.NoError(t, err)
				require.Equal(t, "草稿", result.Value)
			}
			require.Equal(t, []string{"prepare", "inspect", "prepare", "inspect", "read"}, runtime.calls)
		})
	}
	turn, plan, result := listTurn(t, ctx, router, run, runtime, "目前我们最新的有多少个商品，给我前十个就行", `{"limit":10}`)
	require.Equal(t, "routing.receipt_verified", result.Reason, "%v", runtime.calls)
	require.NotNil(t, result.Products)
	require.EqualValues(t, 1, result.Products.Total)
	require.Equal(t, "帆布包", result.Products.Items[0].Name)
	again, err := router.Execute(ctx, turn, plan, result.Goal)
	require.NoError(t, err)
	require.Equal(t, result, again)
	require.Equal(t, []string{"prepare", "inspect", "prepare", "inspect", "read"}, runtime.calls)
	_, _, count := listTurn(t, ctx, router, run, runtime, "商品一共有多少件？", "{}")
	require.NotNil(t, count.Products)
	require.True(t, count.Products.CountOnly)
	require.Empty(t, count.Products.Items)
	for _, q := range []string{"按销量排序前十个商品", "最新创建的商品", "最近上架的商品", "前11件商品"} {
		_, _, unsupported := listTurn(t, ctx, router, run, runtime, q, "{}")
		require.Nil(t, unsupported.Products)
		require.Empty(t, runtime.calls)
	}
	scope, version = approveList(t, runtime.principal, []string{})
	total = 0
	_, _, empty := listTurn(t, ctx, router, run, runtime, "最近更新的3个商品", "{}")
	require.NotNil(t, empty.Products)
	require.Zero(t, empty.Products.Total)
	require.Empty(t, empty.Products.Items)
	_, err = router.Current(ctx, turn, plan)
	require.Error(t, err)
	_, err = router.History(ctx, turn, plan, 0)
	require.Error(t, err)
}
