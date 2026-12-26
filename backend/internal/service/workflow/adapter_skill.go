package workflow

import (
	"context"
	"errors"
)

var ErrSkillInvokerUnavailable = errors.New("workflow.skill_invoker_unavailable")

type SkillInvokeRequest struct {
	scope      SkillScope
	TenantUUID string
	SkillID    string
	NodeRef    string
	AgentUUID  string
	TraceID    string
	Config     map[string]any
	Input      map[string]any
}

type SkillInvokeResponse struct {
	Skipped bool
	Output  map[string]any
}

type SkillInvoker interface {
	InvokeSkill(ctx context.Context, req SkillInvokeRequest) (SkillInvokeResponse, error)
}

type SkillAdapter struct {
	invoker SkillInvoker
}

func NewSkillAdapter(invoker SkillInvoker) *SkillAdapter {
	return &SkillAdapter{invoker: invoker}
}

func (a *SkillAdapter) Spec() NodeAdapterSpec {
	return NodeAdapterSpec{
		NodeKind:     "skill.invoke",
		DisplayName:  "workflow.node.skill.invoke",
		Category:     "skill",
		InputSchema:  requiredObjectSchema("skill_id", "skill_version", "agent_uuid", "entrypoint", "input_path", "output_path"),
		OutputSchema: objectSchema(),
	}
}

func (a *SkillAdapter) Validate(step StepDefinition) error {
	if err := requireConfigString(step, "skill_id"); err != nil {
		return err
	}
	if err := requireConfigString(step, "entrypoint"); err != nil {
		return err
	}
	if err := requireConfigString(step, "input_path"); err != nil {
		return err
	}
	if err := requireConfigString(step, "output_path"); err != nil {
		return err
	}
	// Built-in packs are portable templates. They may omit the tenant pair
	// together. PublishDefinition and StartInstance always require both.
	if step.Config["agent_uuid"] == nil && step.Config["skill_version"] == nil && step.Config["version"] == nil {
		return nil
	}
	_, err := skillTarget(step)
	return err
}

func (a *SkillAdapter) Execute(ctx context.Context, exec NodeExecutionContext) (NodeResult, error) {
	if a == nil || a.invoker == nil {
		return NodeResult{Status: NodeResultStatusFailed, ErrorCode: ErrSkillInvokerUnavailable.Error()}, ErrSkillInvokerUnavailable
	}
	scope, err := restoreSkillScope(exec)
	if err != nil {
		return NodeResult{Status: NodeResultStatusFailed, ErrorCode: err.Error()}, err
	}
	resp, err := a.invoker.InvokeSkill(ctx, SkillInvokeRequest{
		scope:      scope,
		TenantUUID: exec.TenantUUID,
		SkillID:    configString(exec.Step.Config, "skill_id"),
		NodeRef:    exec.Step.NodeRef,
		AgentUUID:  scope.Agent.String(),
		TraceID:    exec.TraceID,
		Config:     cloneMap(exec.Step.Config),
		Input:      cloneMap(exec.Payload),
	})
	if err != nil {
		return NodeResult{Status: NodeResultStatusFailed, ErrorCode: "workflow.skill_invoke_failed", ErrorMessage: err.Error()}, err
	}
	return NodeResult{Status: NodeResultStatusSucceeded, Output: cloneMap(resp.Output), Skipped: resp.Skipped}, nil
}
