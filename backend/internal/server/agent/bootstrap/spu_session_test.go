package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	"github.com/ArtisanCloud/PowerX/internal/server/agent"
	engine "github.com/ArtisanCloud/PowerX/internal/server/agent/runtime"
	authz "github.com/ArtisanCloud/PowerX/internal/service/agent_authz"
	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/evidence"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type statusSink struct{}

func (statusSink) Emit(string, any) error { return nil }

// Exercise the actual session engine and evidence compiler. The selector
// substitutes for the external model, and is never used for a trusted action.
func statusDialogue(t *testing.T, db *gorm.DB, ctx context.Context, run routing.Run, router *routing.Router, runtime *statusRuntime, code, want string, text bool) {
	t.Helper()
	run.ID, run.Message = uuid.New(), uuid.New()
	svc := authz.NewServiceWithCache(db, nil)
	perms, err := svc.ResolveEffectivePermissions(ctx, run.Env, run.Tenant.String(), reqctx.GetUserUUID(ctx), reqctx.GetMemberUUID(ctx), reqctx.GetMemberID(ctx), false, run.Agent)
	require.NoError(t, err)
	var resources []engine.ResourceDescriptor
	for _, item := range perms.Items {
		require.True(t, item.EffectiveAllowed, "%s %s", item.CapabilityID, item.DenyReason)
		contract, err := engine.ParseCapabilityRuntimeContract(item.Policy)
		require.NoError(t, err)
		resources = append(resources, engine.ResourceDescriptor{ResourceUUID: item.CapabilityUUID, Kind: engine.ResourceKindCapability,
			DisplayName: item.DisplayName, TenantUUID: run.Tenant.String(), Source: item.PluginID, Classification: "capability_metadata",
			CapabilityUUID: item.CapabilityUUID, CapabilityID: item.CapabilityID, DiscoveryGranted: true, ReadGranted: true,
			InvocationGranted: true, RiskLevel: item.RiskLevel, RuntimeContract: contract, FreshnessObservedAt: time.Now().UTC()})
	}
	require.Len(t, resources, 3)
	for i := range resources {
		incomplete := append([]engine.ResourceDescriptor{}, resources[:i]...)
		incomplete = append(incomplete, resources[i+1:]...)
		partial, err := engine.NewResourceSnapshot(run.Tenant.String(), run.Agent, incomplete, time.Now())
		require.NoError(t, err)
		partial.ExpiresAt = run.Deadline
		limited := engine.ContextWithResourceSnapshot(ctx, partial)
		attempt := run
		attempt.ID, attempt.Revision, attempt.Message, attempt.Snapshot = uuid.New(), uuid.New(), uuid.New(), partial.SnapshotUUID
		runtime.calls = nil
		denied, handled, err := router.Plan(limited, attempt, routing.Request{Action: &routing.Action{ID: spu.Action, Inputs: map[string]any{"spu_code": code}}}, nil)
		require.NoError(t, err)
		require.True(t, handled)
		require.Len(t, denied.Goals, 1)
		require.Equal(t, "blocked", denied.Goals[0].Outcome)
		require.Empty(t, runtime.calls)
	}
	service := engine.NewRuntimeSnapshotService(db)
	snapshot, err := service.Freeze(ctx, engine.FreezeRuntimeSnapshotInput{Env: run.Env, TenantUUID: run.Tenant.String(), SubjectUUID: run.Subject,
		PolicyVersion: "agent_effective_permissions/v1", RunUUID: run.ID, AgentUUID: run.Agent, Resources: resources, ExpiresAt: run.Deadline})
	require.NoError(t, err)
	snapshot, err = service.Restore(ctx, run.Env, run.Tenant.String(), run.ID, snapshot.SnapshotUUID)
	require.NoError(t, err)
	for k, v := range map[string]string{"env": run.Env, "tenant_uuid": run.Tenant.String(), "runtime_run_uuid": run.ID.String(),
		"runtime_snapshot_uuid": snapshot.SnapshotUUID.String(), "session_uuid": run.Session.String(), "message_uuid": run.Message.String(),
		"agent_uuid": run.Agent.String(), "agent_id": "1", "session_id": "17", "message_id": "23"} {
		ctx = context.WithValue(ctx, k, v)
	}
	ctx = engine.ContextWithResourceSnapshot(ctx, snapshot)
	ctx = evidence.WithLedger(ctx)
	mgr := agent.GetAgentManager()
	previous, oldSelector := mgr.BusinessRouting()
	defer mgr.SetBusinessRouting(previous, oldSelector)
	selected := 0
	mgr.SetBusinessRouting(router, func(_ context.Context, input string, candidates []routing.Candidate) ([]byte, error) {
		require.True(t, text)
		require.Len(t, candidates, 1)
		require.Equal(t, spu.Route, candidates[0].ID)
		require.Contains(t, input, code)
		selected++
		return []byte(fmt.Sprintf(`{"goals":[{"routes":[%q],"inputs":{"spu_code":%q}}]}`, spu.Route, code)), nil
	})
	message := "商品" + code + "的状态是什么？"
	if !text {
		raw, err := json.Marshal(routing.Action{ID: spu.Action, Inputs: map[string]any{"spu_code": code}})
		require.NoError(t, err)
		ctx, err = engine.ContextWithBusinessAction(ctx, raw)
		require.NoError(t, err)
		message = ""
	}
	runtime.calls = nil
	var planID string
	for range 2 {
		result, plan, err := engine.NewEngine().RunPlanInvoke(ctx, message, nil, "", statusSink{})
		require.NoError(t, err)
		require.NotNil(t, result)
		require.NotNil(t, plan)
		require.Equal(t, "completed", result.Metadata["outcome"], "state=%v calls=%v selected=%d", result.Data["routing"], runtime.calls, selected)
		require.Contains(t, result.Data["content"], want)
		require.NoError(t, evidence.Verify(ctx, result.Data["response_envelope"]))
		require.NotContains(t, result.Data["content"], run.Tenant.String())
		if planID != "" {
			require.Equal(t, planID, plan.PlanID)
		}
		planID = plan.PlanID
	}
	if text {
		require.Equal(t, 1, selected)
	} else {
		require.Zero(t, selected)
	}
	require.Equal(t, []string{"prepare", "inspect", "prepare", "inspect", "read"}, runtime.calls)
	id, err := uuid.Parse(strings.TrimPrefix(planID, "routing_v1_"))
	require.NoError(t, err)
	var task m.RoutingTask
	require.NoError(t, db.Where("plan_uuid = ?", id).Take(&task).Error)
	require.NotNil(t, task.Operation)
	var data struct{ Receipt routing.Receipt }
	require.NoError(t, json.Unmarshal(task.Receipt, &data))
	require.NotEqual(t, uuid.Nil, data.Receipt.Ref)
	require.Equal(t, run.Tenant, data.Receipt.Tenant)
	require.Equal(t, *task.Operation, data.Receipt.Operation)
	t.Logf("synthetic session run=%s operation=%s receipt=%s result=%s replay=0", run.ID, data.Receipt.Operation, data.Receipt.Ref, want)
}
