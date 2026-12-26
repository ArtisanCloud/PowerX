package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/evidence"
	model "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/workflow"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
)

// SkillScope carries references only. Access decisions must be repeated by the
// worker. Never take identity, approvals or an agent ID from a step payload.
type SkillScope struct {
	Plan     *SkillPlanTask
	User     uuid.UUID
	Member   uuid.UUID
	Agent    uuid.UUID
	Revision uuid.UUID
	Instance uuid.UUID
	Step     string
	Env      string
	Inputs   *evidence.StructuredToolInput
}

// Scope returns the instance and published-node context reconstructed by the adapter.
func (r SkillInvokeRequest) Scope() SkillScope { return r.scope }

type skillContext struct {
	PlanSchema string                        `json:"skill_plan_schema,omitempty"`
	Env        string                        `json:"skill_env"`
	Member     uuid.UUID                     `json:"skill_member"`
	Inputs     *evidence.StructuredToolInput `json:"skill_inputs,omitempty"`
}

var errSkillIdentity = errors.New("workflow.skill_identity_invalid")

func skillTarget(step StepDefinition) (SkillScope, error) {
	agent, err := uuid.Parse(configString(step.Config, "agent_uuid"))
	if err != nil || agent == uuid.Nil {
		return SkillScope{}, errors.New("workflow.skill_agent_required")
	}
	version := configString(step.Config, "skill_version")
	if _, present := step.Config["skill_version"]; present && version == "" {
		return SkillScope{}, errors.New("workflow.skill_revision_invalid")
	}
	if fallback, ok := step.Config["version"]; ok {
		alias, ok := fallback.(string)
		if !ok || (version != "" && version != strings.TrimSpace(alias)) {
			return SkillScope{}, errors.New("workflow.skill_revision_invalid")
		}
		version = strings.TrimSpace(alias)
	}
	rev, err := uuid.Parse(version)
	if err != nil || rev == uuid.Nil {
		return SkillScope{}, errors.New("workflow.skill_revision_required")
	}
	return SkillScope{Agent: agent, Revision: rev, Step: step.ID}, nil
}

// bindSkillScope runs before instance creation, in the authenticated request.
// A worker may only restore the original structured inputs, never a step output.
func bindSkillScope(ctx context.Context, instance *model.WorkflowInstance, steps []StepDefinition, input map[string]any) error {
	var found bool
	for _, step := range steps {
		if normalizeNodeKind(step.NodeKind) != "skill.invoke" {
			continue
		}
		target, err := skillTarget(step)
		if err != nil {
			return err
		}
		if instance.AgentUUID != uuid.Nil && instance.AgentUUID != target.Agent {
			return errSkillIdentity
		}
		found = true
	}
	if !found {
		return nil
	}
	user, err := uuid.Parse(reqctx.GetUserUUID(ctx))
	if err != nil || user == uuid.Nil || (instance.InitiatorUserUUID != uuid.Nil && instance.InitiatorUserUUID != user) {
		return errSkillIdentity
	}
	member, err := uuid.Parse(reqctx.GetMemberUUID(ctx))
	if err != nil || member == uuid.Nil || reqctx.GetTenantUUID(ctx) != instance.TenantUUID || reqctx.GetEnv(ctx) == "" ||
		reqctx.GetSubject(ctx) == "service_actor" || reqctx.AuthenticatedAPIKeyHash(ctx) != "" {
		return errSkillIdentity
	}
	saved := skillContext{Env: reqctx.GetEnv(ctx), Member: member}
	// Non-numeric inputs can still be used by prompt Skills. They never become
	// trusted typed tool input.
	if structured, err := evidence.WithDirectToolInput(ctx, input); err == nil {
		saved.Inputs = evidence.StructuredToolInputDeclaration(structured)
	}
	for _, step := range steps {
		if step.plan != nil {
			saved.PlanSchema = SkillPlanSchema
			if saved.Inputs == nil {
				return errors.New("workflow.skill_plan_input_invalid")
			}
		}
	}
	raw, err := json.Marshal(saved)
	if err != nil {
		return err
	}
	instance.RuntimeContext = raw
	instance.InitiatorUserUUID = user
	instance.TraceID = reqctx.GetTraceID(ctx)
	if strings.TrimSpace(instance.TraceID) == "" {
		instance.TraceID = uuid.NewString()
	}
	return nil
}

func isPlanInstance(inst *model.WorkflowInstance) bool {
	var saved skillContext
	return json.Unmarshal(inst.RuntimeContext, &saved) == nil && saved.PlanSchema == SkillPlanSchema
}

func restoreSkillScope(exec NodeExecutionContext) (SkillScope, error) {
	instance := exec.Instance
	var saved skillContext
	if instance == nil || instance.UUID == uuid.Nil || instance.InitiatorUserUUID == uuid.Nil || instance.TenantUUID != exec.TenantUUID ||
		instance.TraceID == "" || instance.TraceID != exec.TraceID || exec.Step.ID == "" ||
		json.Unmarshal(instance.RuntimeContext, &saved) != nil || saved.Env == "" || saved.Member == uuid.Nil {
		return SkillScope{}, errSkillIdentity
	}
	scope, err := skillTarget(exec.Step)
	if err != nil {
		return SkillScope{}, err
	}
	if instance.AgentUUID != uuid.Nil && instance.AgentUUID != scope.Agent {
		return SkillScope{}, errSkillIdentity
	}
	scope.User, scope.Member, scope.Instance = instance.InitiatorUserUUID, saved.Member, instance.UUID
	scope.Env, scope.Inputs = saved.Env, saved.Inputs
	scope.Plan = exec.Step.plan
	if _, typed := exec.Step.Config["skill_plan"]; typed && scope.Plan == nil {
		return SkillScope{}, errPlan
	}
	return scope, nil
}
