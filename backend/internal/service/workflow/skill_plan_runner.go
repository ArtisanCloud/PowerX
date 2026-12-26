package workflow

import (
	"context"
	"errors"
	"time"

	model "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/workflow"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/workflow"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
)

// Read every direct dependency. Inputs to the next Skill are resolved from
// the corresponding evidence snapshots, never from this display projection.
func (r *Runner) planDependencies(ctx context.Context, inst *model.WorkflowInstance, step StepDefinition) (map[string]any, bool, error) {
	records, err := r.steps.ListByInstance(ctx, inst.UUID)
	if err != nil {
		return nil, false, err
	}
	byID := make(map[string]model.WorkflowStepRecord, len(records))
	for _, record := range records {
		if record.StepID == step.ID {
			return nil, false, nil
		}
		byID[record.StepID] = record
	}
	deps := map[string]any{}
	for _, parent := range step.DependsOn {
		record, ok := byID[parent]
		if !ok || (record.State != "completed" && record.State != "skipped") {
			return nil, false, nil
		}
		if step.NodeKind == "workflow.end" {
			deps[parent] = map[string]any{"state": record.State, "output": jsonMap(record.PayloadOut)}
		}
	}
	return deps, true, nil
}

func (r *Runner) executePlanNode(ctx context.Context, record *model.WorkflowStepRecord, instance *model.WorkflowInstance, step StepDefinition) (NodeResult, error) {
	adapter, err := r.adapters.Adapter(step.NodeKind)
	if err != nil {
		return NodeResult{}, err
	}
	if err := adapter.Validate(step); err != nil {
		return NodeResult{}, err
	}
	payload := jsonMap(record.PayloadIn)
	if step.plan != nil {
		for _, id := range step.DependsOn {
			parent, err := r.steps.FindLatestByStep(ctx, instance.UUID, id)
			if err != nil {
				return NodeResult{}, err
			}
			if parent.State == "skipped" {
				return NodeResult{Skipped: true, Output: map[string]any{"reason": "dependency_skipped", "step": id}}, nil
			}
			if parent.State != "completed" {
				return NodeResult{}, errPlan
			}
		}
		payload = nil
	}
	if err := ctx.Err(); err != nil {
		return NodeResult{}, err
	}
	result, err := adapter.Execute(ctx, NodeExecutionContext{TenantUUID: instance.TenantUUID, Instance: instance, StepRecord: record, Step: step, TraceID: instance.TraceID, AgentUUID: instance.AgentUUID, Payload: payload})
	if err == nil && result.Status != NodeResultStatusSucceeded {
		return NodeResult{}, errPlan
	}
	return result, err
}

// Completion, fan-in and enqueue share the existing step records and one
// instance lock. The possibly slow, read-only call runs outside this lock.
func (r *Runner) runPlanStep(ctx context.Context, def *model.WorkflowDefinition, inst *model.WorkflowInstance, record *model.WorkflowStepRecord, v *ValidationResult, step StepDefinition) (string, error) {
	store, ok := r.steps.(*repo.StepRecordRepository)
	if !ok {
		return "failed", ErrWorkflowRunnerUnavailable
	}
	run := ctx
	if step.plan != nil {
		var cancel context.CancelFunc
		run, cancel = context.WithTimeout(ctx, step.plan.Timeout)
		defer cancel()
	}
	var result NodeResult
	var callErr error
	if def.Status != "published" || def.UUID != inst.DefinitionUUID || def.Version != inst.DefinitionVersion {
		callErr = errPlan
	} else {
		result, callErr = r.executePlanNode(run, record, inst, step)
	}
	if run.Err() != nil {
		callErr = run.Err()
	}

	// Caller cancellation must not prevent persisting the terminal outcome.
	commit, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	outcome := "completed"
	var instanceState string
	err := store.WithLockedInstance(commit, inst.TenantUUID, inst.UUID, func(current *model.WorkflowInstance, instances *repo.InstanceRepository, steps *repo.StepRecordRepository) error {
		live, err := steps.GetByID(commit, record.ID)
		if err != nil {
			return err
		}
		if live.State != "in_progress" || live.Attempt != record.Attempt || live.LeaseOwner != record.LeaseOwner {
			return ErrWorkflowStepStaleAttempt
		}
		tx := *r
		tx.steps, tx.instances, tx.publish = steps, instances, nil
		updates := map[string]any{"lease_owner": "", "lease_until": nil, "completed_at": r.now().UTC()}
		switch {
		case current.State == "canceled" || current.State == "suspended":
			outcome = "skipped"
			state := "canceled"
			if current.State == "suspended" {
				state, outcome = "queued", "waiting"
				updates["completed_at"] = nil
			}
			return steps.UpdateState(commit, live.ID, state, updates)
		case callErr != nil:
			outcome = "failed"
			code := "workflow.skill_plan_failed"
			if errors.Is(callErr, context.DeadlineExceeded) {
				code = "workflow.skill_plan_timeout"
			}
			if errors.Is(callErr, context.Canceled) {
				code = "workflow.skill_plan_canceled"
			}
			updates["error_code"], updates["error_message"], updates["failure_reason"] = code, code, code
		case result.Skipped:
			outcome = "skipped"
		}
		if outcome != "failed" {
			updates["payload_out"] = toJSONOrEmpty(result.Output)
		}
		if err := steps.UpdateState(commit, live.ID, outcome, updates); err != nil {
			return err
		}
		if outcome != "failed" {
			next, err := r.router.NextSteps(step, result.ToStepResult())
			if err != nil {
				return err
			}
			if err = tx.enqueueNextSteps(commit, current, v, next, nil); err != nil {
				return err
			}
		}
		records, err := steps.ListByInstance(commit, current.UUID)
		if err != nil {
			return err
		}
		state := map[string]any{"current_step_id": "", "last_error": ""}
		instanceState = "running"
		for _, row := range records {
			if row.State == "failed" {
				instanceState = "failed"
				state["current_step_id"], state["last_error"] = row.StepID, row.ErrorCode
				break
			}
			if row.NodeKind == "workflow.end" && row.State == "completed" {
				instanceState = "succeeded"
				state["output_context"] = row.PayloadOut
			}
		}
		if instanceState != "running" {
			state["completed_at"] = r.now().UTC()
		}
		return instances.UpdateState(commit, current.TenantUUID, current.UUID, instanceState, state)
	})
	if err != nil {
		return "failed", err
	}
	if instanceState != "" {
		r.publishRuntimeEvent(commit, inst.TenantUUID, inst.UUID, "workflow.step."+outcome, step.ID, map[string]any{"step_record_id": record.ID, "attempt": record.Attempt})
		r.publishRuntimeEvent(commit, inst.TenantUUID, inst.UUID, "workflow.instance."+instanceState, step.ID, nil)
	}
	return outcome, nil
}

// Serialize plan controls with worker completions. A stale resume cannot
// reopen a canceled instance, and a failed read needs an explicit retry.
func (s *Service) controlState(ctx context.Context, inst *model.WorkflowInstance, state, reason string) error {
	updates := map[string]any{"last_error": reason}
	if !isPlanInstance(inst) {
		return s.instances.UpdateState(ctx, inst.TenantUUID, inst.UUID, state, updates)
	}
	store, ok := s.steps.(*repo.StepRecordRepository)
	if !ok {
		return ErrWorkflowRunnerUnavailable
	}
	return store.WithLockedInstance(ctx, inst.TenantUUID, inst.UUID, func(current *model.WorkflowInstance, instances *repo.InstanceRepository, _ *repo.StepRecordRepository) error {
		if current.State != inst.State || current.State == "succeeded" ||
			(state == "running" && current.State != "suspended") ||
			(state == "suspended" && current.State != "running") {
			return errPlan
		}
		if state == "canceled" {
			updates["completed_at"] = s.now().UTC()
		}
		return instances.UpdateState(ctx, current.TenantUUID, current.UUID, state, updates)
	})
}

// A retry may only requeue the original failed read. Side effects are owned
// by the business router and must be reconciled against the original operation.
func (s *Service) retryPlanStep(ctx context.Context, inst *model.WorkflowInstance, step StepDefinition, payload map[string]any) error {
	store, ok := s.steps.(*repo.StepRecordRepository)
	if !ok || len(payload) > 0 || step.plan == nil {
		return errPlan
	}
	err := store.WithLockedInstance(ctx, inst.TenantUUID, inst.UUID, func(current *model.WorkflowInstance, instances *repo.InstanceRepository, steps *repo.StepRecordRepository) error {
		scope, err := restoreSkillScope(NodeExecutionContext{Instance: current, Step: step, TraceID: current.TraceID, TenantUUID: current.TenantUUID})
		if err != nil || reqctx.GetUserUUID(ctx) != scope.User.String() || reqctx.GetMemberUUID(ctx) != scope.Member.String() ||
			reqctx.GetTenantUUID(ctx) != current.TenantUUID || reqctx.GetEnv(ctx) != scope.Env ||
			reqctx.GetSubject(ctx) == "service_actor" || reqctx.AuthenticatedAPIKeyHash(ctx) != "" {
			return errSkillIdentity
		}
		if current.State != "failed" {
			return errPlan
		}
		record, err := steps.FindLatestByStep(ctx, inst.UUID, step.ID)
		if err != nil || record.State != "failed" {
			return errPlan
		}
		if err = steps.UpdateState(ctx, record.ID, "queued", map[string]any{"attempt": record.Attempt + 1, "scheduled_at": s.now().UTC(), "completed_at": nil, "started_at": nil, "error_code": "", "error_message": "", "failure_reason": ""}); err != nil {
			return err
		}
		return instances.UpdateState(ctx, current.TenantUUID, current.UUID, "running", map[string]any{"current_step_id": step.ID, "completed_at": nil, "last_error": ""})
	})
	if err == nil {
		s.publishRuntimeEvent(ctx, inst.TenantUUID, inst.UUID, "workflow.step.retry_requested", step.ID, nil)
	}
	return err
}
