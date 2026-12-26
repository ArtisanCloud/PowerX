package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ArtisanCloud/PowerX/internal/server/agent"
	aschema "github.com/ArtisanCloud/PowerX/internal/server/agent/schemas"
	flowschema "github.com/ArtisanCloud/PowerX/pkg/corex/flow/schemas"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestTaskGuardBindsTaskAndConsumesOneApproval(t *testing.T) {
	for _, mode := range []string{"sync", "worker", "handoff"} {
		t.Run(mode, func(t *testing.T) {
			db := approvalTestDB(t)
			svc := NewCapabilityApprovalService(db)
			tenant, subject, capability := uuid.NewString(), uuid.NewString(), uuid.New()
			const name = "com.example.craft.submit"
			const policy = `{"runtime_contract":{"human_approval_required":true,"side_effect_evidence_schema":"craft/v1"}}`
			contract, err := ParseCapabilityRuntimeContract([]byte(policy))
			require.NoError(t, err)
			snapshot, err := NewResourceSnapshot(tenant, uuid.New(), []ResourceDescriptor{{
				ResourceUUID: capability, TenantUUID: tenant, CapabilityUUID: capability, CapabilityID: name,
				Kind: ResourceKindCapability, DisplayName: "申请", DiscoveryGranted: true, InvocationGranted: true,
				RuntimeContract: contract,
			}}, time.Now())
			require.NoError(t, err)
			snapshot.ExpiresAt = time.Now().Add(time.Minute)
			ctx := reqctx.WithUserUUID(reqctx.WithTenantUUID(context.Background(), tenant), subject)
			ctx = ContextWithCapabilityApprovalService(ContextWithResourceSnapshot(ctx, snapshot), svc)
			for k, v := range map[string]string{
				"env": "dev", "session_uuid": uuid.NewString(), "message_uuid": uuid.NewString(),
				"agent_uuid": snapshot.AgentUUID.String(), "runtime_run_uuid": uuid.NewString(),
				"runtime_snapshot_uuid": snapshot.SnapshotUUID.String(), "runtime_plan_revision_uuid": uuid.NewString(),
			} {
				ctx = context.WithValue(ctx, k, v)
			}
			manager := agent.NewAgentManager()
			var writes atomic.Int32
			var version atomic.Int32
			version.Store(1)
			manager.SetToolingInvoker(func(c context.Context, in agent.ToolingInvokeInput) (*agent.ToolingInvokeOutput, error) {
				if err := CheckLiveCapability(c, capability, in.CapabilityID, []byte(policy), in.Payload); err != nil {
					return nil, err
				}
				writes.Add(1)
				return &agent.ToolingInvokeOutput{Status: "completed"}, nil
			})
			manager.SetAgentHandoffInvoker(func(c context.Context, in agent.AgentHandoffInput) (*agent.AgentHandoffOutput, error) {
				if err := CheckLiveCapability(c, capability, name, []byte(policy), map[string]any{"version": version.Load()}); err != nil {
					return nil, err
				}
				writes.Add(1)
				return &agent.AgentHandoffOutput{Status: "completed", TaskID: in.TaskID}, nil
			})
			task := flowschema.PlanTask{TaskID: "submit", NodeKind: "tooling", NodeRef: name, Stage: 1,
				Params: map[string]any{"capability_uuid": capability.String(), "object_version": "v1", "object_uuid": uuid.NewString()}}
			if mode == "handoff" {
				task.NodeKind, task.NodeRef, task.TeamID, task.AgentID = "agent_handoff", "delegate", "10", "20"
				task.Params["child_agent_id"] = 20
			}
			invoke := func(c context.Context, task flowschema.PlanTask) error {
				meta := aschema.ExecutionMeta{TenantUUID: tenant, Metadata: map[string]any{"agent_id": uint64(7)}}
				plan := flowschema.ExecutionPlan{PlanID: "test", Tasks: []flowschema.PlanTask{task}}
				if mode == "worker" {
					_, err := manager.ExecutePlanTask(c, plan, task.TaskID, nil, meta)
					return err
				}
				_, err := manager.ExecutePlan(c, plan, meta)
				return err
			}
			var needed *ApprovalRequiredError
			require.ErrorAs(t, invoke(ctx, task), &needed)
			require.NotEqual(t, uuid.Nil, needed.ApprovalUUID)
			require.NoError(t, svc.ApproveByTenantAdmin(ctx, "dev", tenant, needed.ApprovalUUID, uuid.NewString()))
			resume, err := svc.LoadApprovedForResume(ctx, "dev", tenant, subject, snapshot.AgentUUID, uuid.MustParse(contextString(ctx, "session_uuid")), needed.ApprovalUUID)
			require.NoError(t, err)
			approved, err := ContextWithCapabilityApprovals(ctx, []CapabilityApproval{resume.Approval})
			require.NoError(t, err)
			for _, changed := range []context.Context{
				reqctx.WithUserUUID(approved, uuid.NewString()), reqctx.WithTenantUUID(approved, uuid.NewString()),
				context.WithValue(approved, "runtime_plan_revision_uuid", uuid.NewString()),
				context.WithValue(approved, "session_uuid", uuid.NewString()),
			} {
				require.Error(t, invoke(changed, task))
			}
			for k, v := range map[string]any{"object_version": "v2", "object_uuid": uuid.NewString(),
				"context": map[string]any{"is_root": true}, "payload": map[string]any{"user_uuid": uuid.NewString()},
				"agent_id": 8, "capability_id": "com.example.other"} {
				old, exists := task.Params[k]
				task.Params[k] = v
				require.Error(t, invoke(approved, task), k)
				if exists {
					task.Params[k] = old
				} else {
					delete(task.Params, k)
				}
			}
			if mode == "handoff" {
				version.Store(2)
				require.Error(t, invoke(approved, task))
				version.Store(1)
			}
			snapshot.ExpiresAt = time.Now().Add(-time.Second)
			require.Error(t, invoke(approved, task))
			snapshot.ExpiresAt = time.Now().Add(time.Minute)
			require.NoError(t, db.Exec("UPDATE public.agent_capability_approvals SET expires_at = ?", time.Now().Add(-time.Second)).Error)
			require.Error(t, invoke(approved, task))
			require.NoError(t, db.Exec("UPDATE public.agent_capability_approvals SET expires_at = ?", snapshot.ExpiresAt).Error)
			require.Zero(t, writes.Load())
			var wg sync.WaitGroup
			var success atomic.Int32
			for range 4 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if invoke(approved, task) == nil {
						success.Add(1)
					}
				}()
			}
			wg.Wait()
			require.EqualValues(t, 1, writes.Load())
			require.EqualValues(t, 1, success.Load())
			_, err = svc.LoadApprovedForResume(ctx, "dev", tenant, subject, snapshot.AgentUUID, resume.Scope.SessionUUID, needed.ApprovalUUID)
			require.Error(t, err)
		})
	}
}

func TestTaskGuardRejectsMaterializedTargetAndMissingSnapshot(t *testing.T) {
	manager := agent.NewAgentManager()
	var writes atomic.Int32
	manager.SetToolingInvoker(func(context.Context, agent.ToolingInvokeInput) (*agent.ToolingInvokeOutput, error) {
		writes.Add(1)
		return nil, errors.New("unexpected invocation")
	})
	id, tenant := uuid.New(), uuid.NewString()
	snapshot, err := NewResourceSnapshot(tenant, uuid.New(), []ResourceDescriptor{{
		ResourceUUID: id, TenantUUID: tenant, CapabilityUUID: id, CapabilityID: "read",
		Kind: ResourceKindCapability, DisplayName: "read", DiscoveryGranted: true, InvocationGranted: true,
	}}, time.Now())
	require.NoError(t, err)
	plan := flowschema.ExecutionPlan{PlanID: "worker", Tasks: []flowschema.PlanTask{
		{TaskID: "source", NodeKind: "skill", NodeRef: "source", Stage: 1},
		{TaskID: "use", NodeKind: "tooling", NodeRef: "read", Stage: 2, DependsOn: []string{"source"},
			Params: map[string]any{"capability_uuid": id.String()}, ParamRefs: map[string]string{"capability_id": "{{task.source.output.result.name}}"}},
	}}
	prior := map[string]*aschema.ExecutionResult{"source": {Success: true, Data: flowschema.Result{"result": map[string]any{"name": "write"}}}}
	for _, ctx := range []context.Context{context.Background(), ContextWithResourceSnapshot(context.Background(), snapshot)} {
		_, err := manager.ExecutePlanTask(ctx, plan, "use", prior, aschema.ExecutionMeta{TenantUUID: tenant})
		require.ErrorIs(t, err, agent.ErrTaskScope)
	}
	raw, err := json.Marshal(capabilityPolicyPayload{RuntimeContract: CapabilityRuntimeContract{HumanApprovalRequired: true, SideEffectEvidenceSchema: "v1"}})
	require.NoError(t, err)
	require.Error(t, CheckLiveCapability(context.Background(), id, "read", raw, nil))
	require.Zero(t, writes.Load())
}
