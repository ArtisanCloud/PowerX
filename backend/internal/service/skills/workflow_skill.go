package skills

import (
	"context"
	"errors"
	"os"
	"strings"

	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	agentauthz "github.com/ArtisanCloud/PowerX/internal/service/agent_authz"
	wf "github.com/ArtisanCloud/PowerX/internal/service/workflow"
	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/evidence"
	"github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/iam"
	"github.com/ArtisanCloud/PowerX/pkg/corex/env"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type workflowSkillInvoker struct {
	db          *gorm.DB
	invoke      *DefinitionInvokeService
	environment string
}

func NewWorkflowSkillInvoker(db *gorm.DB, runtime *DefinitionInvokeService) wf.SkillInvoker {
	return &workflowSkillInvoker{db: db, invoke: runtime, environment: env.Normalize(os.Getenv("POWERX_ENV"))}
}

// Keep the worker's deadline and cancellation, never its claims, service key,
// approval tokens or evidence ledger.
type workflowWorkerContext struct{ context.Context }

func (workflowWorkerContext) Value(any) any { return nil }

var errWorkflowDenied = errors.New("workflow.skill_access_denied")

func (i *workflowSkillInvoker) InvokeSkill(worker context.Context, req wf.SkillInvokeRequest) (wf.SkillInvokeResponse, error) {
	var empty wf.SkillInvokeResponse
	if i == nil || i.db == nil || i.invoke == nil {
		return empty, wf.ErrSkillInvokerUnavailable
	}
	if err := worker.Err(); err != nil {
		return empty, err
	}
	scope := req.Scope()
	if scope.Instance == uuid.Nil || scope.Env != i.environment || scope.User == uuid.Nil || scope.Member == uuid.Nil || scope.Agent == uuid.Nil || scope.Revision == uuid.Nil || req.TenantUUID == "" || req.TraceID == "" {
		return empty, errWorkflowDenied
	}
	ctx := reqctx.WithTraceID(workflowWorkerContext{worker}, req.TraceID)
	ctx = reqctx.WithTenantUUID(reqctx.WithEnv(ctx, scope.Env), req.TenantUUID)
	skillID := strings.ToLower(strings.TrimSpace(req.SkillID))
	db := i.db.WithContext(ctx)
	var member iam.Member
	var user iam.User
	var agent agentmodel.Agent
	var binding agentmodel.AgentSkillBinding
	if db.Select("id", "user_id").Where("tenant_uuid=? AND uuid=? AND user_uuid=? AND status=1", req.TenantUUID, scope.Member, scope.User.String()).Take(&member).Error != nil ||
		db.Select("id").Where("id=? AND uuid=? AND status=?", member.UserID, scope.User, iam.UserStatusActive).Take(&user).Error != nil ||
		db.Select("id").Where("env=? AND tenant_uuid=? AND uuid=? AND status=?", scope.Env, req.TenantUUID, scope.Agent, agentmodel.AgentStatusActive).Take(&agent).Error != nil ||
		db.Select("id").Where("env=? AND tenant_uuid=? AND agent_id=? AND skill_id=? AND enabled=?", scope.Env, req.TenantUUID, agent.ID, skillID, true).Take(&binding).Error != nil {
		return empty, errWorkflowDenied
	}
	ctx = reqctx.WithSubject(ctx, scope.Member.String())
	ctx = reqctx.WithMemberID(reqctx.WithMemberUUID(ctx, scope.Member.String()), member.ID)
	ctx = reqctx.WithUserID(reqctx.WithUserUUID(ctx, scope.User.String()), user.ID)
	allowed, err := agentauthz.NewServiceWithCache(i.db, nil).CheckAgentAccess(ctx, scope.Env, req.TenantUUID, scope.Agent)
	if err != nil || !allowed {
		return empty, errWorkflowDenied
	}
	if scope.Inputs != nil {
		ctx, err = evidence.WithStructuredToolInput(ctx, scope.Inputs)
		if err != nil {
			return empty, err
		}
	}
	runID := uuid.NewString()
	if scope.Plan != nil {
		runID = planRunPrefix(scope, scope.Step) + runID
	}
	ctx = evidence.WithInvocationScope(evidence.WithLedger(ctx), runID, scope.Step)
	entrypoint, _ := req.Config["entrypoint"].(string)
	if strings.TrimSpace(entrypoint) == "" {
		return empty, errors.New("workflow.skill_entrypoint_required")
	}
	request := InvokeRequest{
		TenantUUID: req.TenantUUID, SkillID: skillID, Version: scope.Revision.String(),
		Entrypoint: entrypoint, TraceID: req.TraceID, InvokePath: "workflow.skill.invoke",
	}
	invocation := map[string]any{"agent_id": agent.ID, "agent_uuid": scope.Agent.String(), "env": scope.Env}
	if scope.Plan != nil {
		return i.executePlanTask(ctx, scope, request, agent.ID, invocation)
	}
	result, err := i.invoke.Execute(ctx, request, req.Input, invocation)
	if err != nil {
		return empty, err
	}
	return wf.SkillInvokeResponse{Output: result.Result}, nil
}
