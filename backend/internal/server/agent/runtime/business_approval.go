package runtime

import (
	"context"

	dbmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// BusinessApprovals uses the same admin decision store. It participates in
// the transaction that claims the corresponding business operation.
type BusinessApprovals struct{}

func businessApprovalScope(run routing.Run) CapabilityApprovalScope {
	return CapabilityApprovalScope{Env: run.Env, TenantUUID: run.Tenant.String(), RunUUID: run.ID,
		SnapshotUUID: run.Snapshot, PlanRevisionUUID: run.Revision, AgentUUID: run.Agent, SessionUUID: run.Session,
		MessageUUID: run.Message, SubjectUUID: run.Subject}
}

func (BusinessApprovals) Request(ctx context.Context, tx *gorm.DB, run routing.Run, capability uuid.UUID, digest string) (uuid.UUID, error) {
	proof, err := NewCapabilityApprovalService(tx).ensureTaskPending(ctx, businessApprovalScope(run), capability, digest, run.Deadline)
	return proof.ApprovalUUID, err
}

func (BusinessApprovals) Consume(ctx context.Context, tx *gorm.DB, run routing.Run, capability, approval uuid.UUID, digest string) error {
	service := NewCapabilityApprovalService(tx)
	scope := businessApprovalScope(run)
	row, err := service.repo.FindScoped(ctx, run.Env, run.Tenant.String(), run.Subject, run.Agent, run.Session, approval)
	if err != nil || !approvalMatches(row, scope) || row.CapabilityUUID != capability || row.TaskDigest != digest {
		return routing.ErrDenied
	}
	if row.Status == dbmodel.AgentCapabilityApprovalPending {
		return routing.ErrAwaitApproval
	}
	return service.consume(ctx, scope, capabilityApprovalFromModel(row), digest, tx)
}
