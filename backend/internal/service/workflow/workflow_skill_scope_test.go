package workflow

import (
	"context"
	"testing"

	model "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/workflow"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestW1IdentityAndStepScope(t *testing.T) {
	tenant, member, user, agent, rev := uuid.NewString(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	ctx := reqctx.WithTenantUUID(reqctx.WithEnv(context.Background(), "dev"), tenant)
	ctx = reqctx.WithUserUUID(reqctx.WithMemberUUID(ctx, member.String()), user.String())
	step := StepDefinition{ID: "read", NodeKind: "skill.invoke", Type: "system", Config: map[string]any{
		"agent_uuid": agent.String(), "skill_version": rev.String(), "skill_id": "fixture.read", "entrypoint": "runbook.default", "input_path": "$.in", "output_path": "$.out"}}
	steps := []StepDefinition{step}
	inst := &model.WorkflowInstance{TenantUUID: tenant}
	inst.UUID = uuid.New()
	require.NoError(t, bindSkillScope(context.Background(), inst, nil, nil))
	for _, bad := range []context.Context{context.Background(), reqctx.WithTenantUUID(ctx, uuid.NewString()), reqctx.WithSubject(ctx, "service_actor"), reqctx.WithMemberUUID(ctx, ""), reqctx.WithUserUUID(ctx, "")} {
		require.ErrorIs(t, bindSkillScope(bad, inst, steps, nil), errSkillIdentity)
	}
	inst.InitiatorUserUUID = uuid.New()
	require.ErrorIs(t, bindSkillScope(ctx, inst, steps, nil), errSkillIdentity)
	inst.InitiatorUserUUID = uuid.Nil
	inst.AgentUUID = uuid.New()
	require.ErrorIs(t, bindSkillScope(ctx, inst, steps, nil), errSkillIdentity)
	inst.AgentUUID = uuid.Nil
	require.NoError(t, bindSkillScope(ctx, inst, steps, map[string]any{"warehouse": 3}))
	require.Equal(t, map[string]any{}, PublicRuntimeContext(inst.RuntimeContext))
	exec := NodeExecutionContext{Instance: inst, TenantUUID: tenant, TraceID: inst.TraceID, Step: step, Payload: map[string]any{"agent_uuid": uuid.NewString(), "warehouse": 99}}
	scope, err := restoreSkillScope(exec)
	require.NoError(t, err)
	require.Equal(t, agent, scope.Agent)
	require.Equal(t, rev, scope.Revision)
	require.Equal(t, user, scope.User)
	require.Equal(t, member, scope.Member)
	require.Equal(t, "3", scope.Inputs.Values["warehouse"])
	exec.TenantUUID = uuid.NewString()
	_, err = restoreSkillScope(exec)
	require.ErrorIs(t, err, errSkillIdentity)
	exec.TenantUUID = tenant
	inst.RuntimeContext = []byte("{}")
	_, err = restoreSkillScope(exec)
	require.ErrorIs(t, err, errSkillIdentity)
	exec.Instance = nil
	_, err = NewSkillAdapter(&testSkillInvoker{}).Execute(ctx, exec)
	require.ErrorIs(t, err, errSkillIdentity)

	step.Config["version"] = uuid.NewString()
	require.ErrorContains(t, NewSkillAdapter(nil).Validate(step), "skill_revision_invalid")
	delete(step.Config, "version")
	step.Config["skill_version"] = "latest"
	require.ErrorContains(t, NewSkillAdapter(nil).Validate(step), "skill_revision_required")
	delete(step.Config, "skill_version")
	delete(step.Config, "agent_uuid")
	require.NoError(t, NewSkillAdapter(nil).Validate(step), "portable template")
	require.ErrorContains(t, bindSkillScope(ctx, inst, steps, nil), "skill_agent_required")
	step.Config["agent_uuid"] = agent.String()
	step.Config["skill_version"] = rev.String()
	step.DependsOn = []string{"read"}
	_, err = ValidateStepDefinitions([]StepDefinition{{ID: "start", NodeKind: "input.capture", Type: "system", NextStepIDs: []string{"read"}}, step, {ID: "end", NodeKind: "workflow.end", Type: "system", DependsOn: []string{"read"}}})
	require.ErrorIs(t, err, errCycleDetected)
}
