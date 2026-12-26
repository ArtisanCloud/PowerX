package skills

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	agent "github.com/ArtisanCloud/PowerX/internal/server/agent/schemas"
	archive "github.com/ArtisanCloud/PowerX/internal/service/agent_evidence"
	wf "github.com/ArtisanCloud/PowerX/internal/service/workflow"
	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/evidence"
	workflowrepo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/workflow"
	"github.com/ArtisanCloud/PowerX/pkg/corex/flow/schemas"
	"github.com/ArtisanCloud/PowerX/pkg/utils"
)

var errPlanContract = errors.New("workflow.skill_plan_contract_mismatch")
var errPlanSource = errors.New("workflow.skill_plan_source_unavailable")

// Only executePlanTask can supply verified cross-step values. Never promote
// planner output into the authenticated user's original input declaration.
type planKey struct{}
type plannedInputs struct {
	task   *wf.SkillPlanTask
	values map[string]any
}

func capabilityInputs(ctx context.Context, d evidence.ToolDescription) (map[string]any, error) {
	p, ok := ctx.Value(planKey{}).(*plannedInputs)
	if !ok {
		return evidence.TrustedToolInputValues(ctx)
	}
	if d.AgentUUID != p.task.AgentID || len(p.task.Inputs) != len(d.InputFields) {
		return nil, errPlanContract
	}
	matches := func(fields map[string]evidence.SourceField, expected map[string]wf.Quantity) bool {
		for key, q := range expected {
			field, ok := fields["/"+key]
			if !ok || field.DatumKind != "quantity" || field.Unit != q.Unit || field.Scope != q.Scope {
				return false
			}
		}
		return true
	}
	if !matches(d.InputFields, p.task.Inputs) || !matches(d.ResultFields, p.task.Outputs) {
		return nil, errPlanContract
	}
	return p.values, nil
}

func planRunPrefix(scope wf.SkillScope, step string) string {
	return scope.Instance.String() + "." + step + "."
}

// Re-open the original archive under the current principal. A step's public
// value, a copied request payload or a reference in configuration is not proof.
func (i *workflowSkillInvoker) planSource(ctx context.Context, scope wf.SkillScope, req InvokeRequest, agentID uint64, id string, source wf.PlanSource) (schemas.Result, evidence.EvidenceReference, error) {
	var out struct {
		Ref evidence.EvidenceReference `json:"response_evidence"`
	}
	record, err := workflowrepo.NewStepRecordRepository(i.db).FindLatestByStep(ctx, scope.Instance, id)
	if err != nil || record.State != "completed" || record.NodeKind != "skill.invoke" || json.Unmarshal(record.PayloadOut, &out) != nil {
		return nil, out.Ref, errPlanSource
	}
	var binding agentmodel.AgentSkillBinding
	if i.db.WithContext(ctx).Select("id").Where("env=? AND tenant_uuid=? AND agent_id=? AND skill_id=? AND enabled=?", scope.Env, req.TenantUUID, agentID, source.Skill, true).Take(&binding).Error != nil {
		return nil, out.Ref, errWorkflowDenied
	}
	draft, err := i.invoke.repo.GetDraftBySkillID(ctx, req.TenantUUID, source.Skill)
	if err != nil || draft.Status != "published" {
		return nil, out.Ref, errPlanSource
	}
	revision, err := i.invoke.repo.GetCurrentRevision(ctx, req.TenantUUID, draft.UUID.String())
	if err != nil || revision.UUID != source.Revision || revision.Status != "published" || revision.PublishedArtifactURI == "" || revision.PublishedChecksum == "" {
		return nil, out.Ref, errPlanSource
	}
	var manifest map[string]any
	executor, ok := i.invoke.executor.(*ManifestExecutor)
	if !ok || utils.DecodeStrictJSON(revision.DefinitionJSON, &manifest) != nil || validatePowerXDefinition(manifest) != nil {
		return nil, out.Ref, errPlanContract
	}
	if err := executor.dependencies.Check(ctx, DependencyCheckInput{TenantUUID: req.TenantUUID, Stage: DependencyExecute, Env: scope.Env, AgentID: agentID, Definition: manifest}); err != nil {
		return nil, out.Ref, err
	}
	a, err := archive.NewService(i.db).Read(ctx, out.Ref)
	if err != nil || !strings.HasPrefix(a.RunID, planRunPrefix(scope, id)) || a.TraceID != req.TraceID || a.AgentUUID != scope.Agent.String() || a.RevisionUUID != source.Revision.String() || a.Report == nil || a.Report.Outcome != "completed" || len(a.Receipts) != 1 || a.Receipts[0].Status != "succeeded" {
		return nil, out.Ref, errPlanSource
	}
	values := schemas.Result{}
	for alias, key := range source.Outputs {
		for _, datum := range a.Report.Presentation.Computed {
			if datum.OutputPointer != "/"+key {
				continue
			}
			if _, duplicate := values[alias]; duplicate || datum.ReceiptUUID != a.Receipts[0].ExecutionUUID {
				return nil, out.Ref, errPlanSource
			}
			values[alias] = datum
		}
	}
	return values, out.Ref, nil
}

func (i *workflowSkillInvoker) executePlanTask(ctx context.Context, scope wf.SkillScope, req InvokeRequest, agentID uint64, invocation map[string]any) (wf.SkillInvokeResponse, error) {
	var empty wf.SkillInvokeResponse
	task := scope.Plan
	results := agent.NewResultStore()
	refs := map[string]evidence.EvidenceReference{}
	for _, id := range task.DependsOn {
		source := task.Sources[id]
		var data schemas.Result
		if source.Skill == "" {
			raw, err := evidence.TrustedToolInputValues(ctx)
			if err != nil {
				return empty, err
			}
			data = raw
		} else {
			values, ref, err := i.planSource(ctx, scope, req, agentID, id, source)
			if err != nil {
				return empty, err
			}
			data, refs[id] = values, ref
		}
		results.Put(id, id, 0, &agent.ExecutionResult{Success: true, Data: data})
	}
	values := map[string]any{}
	for key, ref := range task.ParamRefs {
		value, ok, err := agent.ResolveParamRef(ref, results, task.PlanTask)
		if err != nil || !ok {
			return empty, errPlanSource
		}
		switch v := value.(type) {
		case evidence.ComputedDatum:
			quantity := task.Inputs[key]
			if v.Scope != quantity.Scope || v.Unit != quantity.Unit {
				return empty, errPlanContract
			}
			values[key] = json.Number(v.Value)
		case json.Number:
			values[key] = v
		default:
			return empty, errPlanSource
		}
	}
	applies, err := task.Applies(values)
	if err != nil {
		return empty, err
	}
	if !applies {
		return wf.SkillInvokeResponse{Skipped: true, Output: map[string]any{"reason": "condition_false", "sources": refs}}, nil
	}
	ctx = context.WithValue(ctx, planKey{}, &plannedInputs{task: task, values: values})
	result, err := i.invoke.Execute(ctx, req, values, invocation)
	if err != nil {
		return empty, err
	}
	ref, ok := result.Result["response_evidence"].(evidence.EvidenceReference)
	if !ok {
		return empty, errPlanSource
	}
	a, err := archive.NewService(i.db).Read(ctx, ref)
	runID, _ := evidence.InvocationScope(ctx)
	if err != nil || a.RunID != runID || a.Report == nil || a.Report.Outcome != "completed" || a.AgentUUID != task.AgentID || a.RevisionUUID != req.Version || a.TraceID != req.TraceID {
		return empty, errPlanSource
	}
	projected := map[string]string{}
	for alias, key := range task.Aliases {
		for _, datum := range a.Report.Presentation.Computed {
			if datum.OutputPointer == "/"+key {
				projected[alias] = datum.Value
			}
		}
	}
	if len(projected) != len(task.Outputs) {
		return empty, errPlanSource
	}
	return wf.SkillInvokeResponse{Output: map[string]any{"response_evidence": ref, "sources": refs, "values": projected}}, nil
}
