package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"github.com/ArtisanCloud/PowerX/internal/server/agent"
	aschema "github.com/ArtisanCloud/PowerX/internal/server/agent/schemas"
	flowschema "github.com/ArtisanCloud/PowerX/pkg/corex/flow/schemas"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
)

func guardSnapshotTask(ctx context.Context, task flowschema.PlanTask, meta aschema.ExecutionMeta) error {
	snapshot, ok := ResourceSnapshotFromContext(ctx)
	if !ok || (!snapshot.ExpiresAt.IsZero() && !time.Now().Before(snapshot.ExpiresAt)) ||
		(meta.TenantUUID != "" && snapshot.TenantUUID != meta.TenantUUID) ||
		(reqctx.GetTenantUUID(ctx) != "" && snapshot.TenantUUID != reqctx.GetTenantUUID(ctx)) ||
		(contextString(ctx, "agent_uuid") != "" && contextString(ctx, "agent_uuid") != snapshot.AgentUUID.String()) ||
		(contextString(ctx, "runtime_snapshot_uuid") != "" && contextString(ctx, "runtime_snapshot_uuid") != snapshot.SnapshotUUID.String()) {
		return agent.ErrTaskScope
	}
	if task.NodeKind != "tooling" {
		return nil // Nested capabilities are checked at their actual call site.
	}
	id, err := taskCapabilityUUID(task)
	if err != nil {
		return err
	}
	descriptor, err := snapshot.RequireInvocable(id)
	if err != nil {
		return err
	}
	if descriptor.Kind != ResourceKindCapability || descriptor.CapabilityUUID != id || descriptor.CapabilityID == "" ||
		descriptor.CapabilityID != task.NodeRef || (task.Params["capability_id"] != nil && task.Params["capability_id"] != task.NodeRef) {
		return agent.ErrTaskScope
	}
	return authorizeEffect(ctx, snapshot, descriptor, task, nil)
}

func authorizeEffect(ctx context.Context, snapshot *ResourceSnapshot, resource ResourceDescriptor, task flowschema.PlanTask, payload map[string]any) error {
	if !resource.RuntimeContract.HumanApprovalRequired {
		return nil
	}
	id := resource.CapabilityUUID
	service, ok := CapabilityApprovalServiceFromContext(ctx)
	if !ok {
		return &ApprovalRequiredError{CapabilityUUID: id}
	}
	scope, err := approvalScopeFromRuntime(ctx, snapshot)
	if err != nil || scope.validate() != nil || task.TaskID == "" || scope.SnapshotUUID != snapshot.SnapshotUUID {
		return agent.ErrTaskScope
	}
	data, err := json.Marshal([]any{"agent.approval/v1", task.TaskID, task.NodeKind, task.NodeRef, task.AgentID, task.TeamID, task.ContextRefID, task.Params, payload})
	if err != nil {
		return agent.ErrTaskScope
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	proofs, _ := ctx.Value(capabilityApprovalContextKey{}).(map[uuid.UUID]CapabilityApproval)
	if proof, approved := proofs[id]; approved {
		return service.consume(ctx, scope, proof, digest, nil)
	}
	pending, err := service.ensureTaskPending(ctx, scope, id, digest, snapshot.ExpiresAt)
	if err != nil {
		return fmt.Errorf("create task approval: %w", err)
	}
	return &ApprovalRequiredError{CapabilityUUID: id, ApprovalUUID: pending.ApprovalUUID}
}

// CheckLiveCapability compares the authorized registry row with the pinned
// contract. A delegated skill cannot borrow an approval for its parent task.
func CheckLiveCapability(ctx context.Context, id uuid.UUID, name string, policy []byte, payload map[string]any) error {
	contract, err := ParseCapabilityRuntimeContract(policy)
	if err != nil {
		return err
	}
	snapshot, ok := ResourceSnapshotFromContext(ctx)
	if !ok {
		if contract.HumanApprovalRequired {
			return &ApprovalRequiredError{CapabilityUUID: id}
		}
		return nil
	}
	task, running := agent.ExecutingTask(ctx)
	if !running || (!snapshot.ExpiresAt.IsZero() && !time.Now().Before(snapshot.ExpiresAt)) {
		return agent.ErrTaskScope
	}
	resource, err := snapshot.RequireInvocable(id)
	for _, alternate := range contract.AlternativeCapabilityIDs {
		found := false
		for _, candidate := range snapshot.Resources {
			if candidate.CapabilityID == alternate && candidate.InvocationGranted {
				contract.AlternativeCapabilityUUIDs = append(contract.AlternativeCapabilityUUIDs, candidate.CapabilityUUID)
				found = true
				break
			}
		}
		if !found {
			return ErrResourceInvocationDenied
		}
	}
	if err != nil || resource.CapabilityUUID != id || resource.CapabilityID != name ||
		!reflect.DeepEqual(contract, resource.RuntimeContract) {
		return ErrResourceInvocationDenied
	}
	if task.NodeKind == "tooling" {
		// authorizePlanTask has already consumed the exact tooling proof.
		planned, err := taskCapabilityUUID(task)
		if err != nil || planned != id || task.NodeRef != name {
			return agent.ErrTaskScope
		}
		return nil
	}
	if err := authorizeEffect(ctx, snapshot, resource, task, payload); err != nil {
		return agent.DenyTask(err)
	}
	return nil
}
