package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// 离线合同向量。用真实审批检查和重新读取的授权快照驱动计数器，
// 不向 Runtime 注册路由，也不调用业务插件。
func TestBusinessRoutingApprovalAndRevocation(t *testing.T) {
	policy, err := routing.DecodePolicy([]byte(`{"effect":"write","risk":"high","confirmation":true,"approval":true}`))
	require.NoError(t, err)
	tenant, agent, capability := uuid.NewString(), uuid.New(), uuid.New()
	snapshot := func(granted bool) *ResourceSnapshot {
		s, err := NewResourceSnapshot(tenant, agent, []ResourceDescriptor{{
			ResourceUUID: capability, Kind: ResourceKindCapability, TenantUUID: tenant,
			CapabilityUUID: capability, CapabilityID: "com.example.craft.request", DisplayName: "打样申请",
			DiscoveryGranted: true, InvocationGranted: granted, RiskLevel: policy.Risk,
			RuntimeContract: CapabilityRuntimeContract{
				HumanApprovalRequired: policy.Approval, SideEffectEvidenceSchema: "request/v1",
			},
		}}, time.Now())
		require.NoError(t, err)
		return s
	}
	admitted := snapshot(true)
	_, err = admitted.RequireInvocable(capability)
	require.NoError(t, err)
	// 现有补参机制可以识别用户确认，但这条消息不包含管理员签发的批准。
	ctx := context.WithValue(context.Background(), "agent_pending_task", map[string]any{
		"node_ref": "com.example.craft.request", "status": "awaiting_params", "missing_fields": []any{"confirmation"},
	})
	pendingTask, ok := pendingDetectedTaskFromContext(ctx, "确认")
	require.True(t, ok)
	require.Equal(t, true, pendingTask.Params["confirmed"])
	approval := CapabilityApproval{ApprovalUUID: uuid.New(), CapabilityUUID: capability, EvidenceRef: uuid.NewString()}
	approved, err := ContextWithCapabilityApprovals(ctx, []CapabilityApproval{approval})
	require.NoError(t, err)
	// 即便此前获准入队，也要对照当前快照。
	writes := 0
	invoke := func(ctx context.Context, current *ResourceSnapshot) error {
		if err := requireTaskApproval(ctx, current, capability); err != nil {
			return err
		}
		writes++
		return nil
	}
	var pending *ApprovalRequiredError
	require.ErrorAs(t, invoke(ctx, admitted), &pending)
	require.ErrorIs(t, invoke(approved, snapshot(false)), ErrResourceInvocationDenied)
	require.Zero(t, writes)
	require.NoError(t, invoke(approved, snapshot(true)))
	require.Equal(t, 1, writes)
}
