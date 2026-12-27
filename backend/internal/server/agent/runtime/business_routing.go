package runtime

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/ArtisanCloud/PowerX/internal/server/agent"
	aschema "github.com/ArtisanCloud/PowerX/internal/server/agent/schemas"
	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	sessions "github.com/ArtisanCloud/PowerX/internal/service/agent_session"
	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/evidence"
	flowschema "github.com/ArtisanCloud/PowerX/pkg/corex/flow/schemas"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"github.com/google/uuid"
)

const (
	routePlanPrefix = "routing_v1_"
	routeGoalRef    = "core.business.goal"
	routeStateRef   = "core.business.state"
	routeReplyRef   = "core.business.reply"
	routeReplyID    = "routing_reply"
)

type actionKey struct{}
type admissionKey struct{}

// ContextWithBusinessAction is for a registered Core button/command adapter.
// The open Session and generic Agent transports do not accept these fields.
func ContextWithBusinessAction(ctx context.Context, raw []byte) (context.Context, error) {
	a, err := routing.DecodeAction(raw)
	if err != nil {
		return nil, err
	}
	return context.WithValue(ctx, actionKey{}, a), nil
}

func withBusinessAdmission(ctx context.Context, run, agentID, session, message uuid.UUID, deadline time.Time) context.Context {
	return context.WithValue(ctx, admissionKey{}, routing.Run{Scope: routing.Scope{Agent: agentID}, ID: run,
		Session: session, Message: message, Snapshot: uuid.NewSHA1(run, []byte("service_admission/v1")), Deadline: deadline})
}

func businessRun(ctx context.Context) (routing.Run, bool) {
	run, admitted := ctx.Value(admissionKey{}).(routing.Run)
	if snapshot, ok := ResourceSnapshotFromContext(ctx); ok {
		if snapshot.TenantUUID != reqctx.GetTenantUUID(ctx) || admitted {
			return routing.Run{}, false
		}
		run.Agent, run.Snapshot = snapshot.AgentUUID, snapshot.SnapshotUUID
		run.ID, _ = uuid.Parse(contextString(ctx, "runtime_run_uuid"))
		run.Session, _ = uuid.Parse(contextString(ctx, "session_uuid"))
		run.Message, _ = uuid.Parse(contextString(ctx, "message_uuid"))
		run.Deadline = snapshot.ExpiresAt
		admitted = true
	}
	if !admitted {
		return routing.Run{}, false
	}
	run.Env = reqctx.GetEnv(ctx)
	run.Tenant, _ = uuid.Parse(reqctx.GetTenantUUID(ctx))
	run.Subject = routing.Subject(ctx)
	run.Revision = businessRevision(run.ID)
	return run, true
}

func businessRevision(id uuid.UUID) uuid.UUID {
	return uuid.NewSHA1(id, []byte("business_routing/v1/plan/1"))
}

type businessExecution struct {
	router *routing.Router
	run    routing.Run
	plan   *routing.Plan
	resume string
	cursor uint64
}

func (e *Engine) planBusiness(ctx context.Context, message, explicitFlow string) (*businessExecution, error) {
	router, selector := e.mgr.BusinessRouting()
	action, _ := ctx.Value(actionKey{}).(*routing.Action)
	run, ok := businessRun(ctx)
	if router == nil || !ok {
		if router != nil {
			if _, hasSnapshot := ResourceSnapshotFromContext(ctx); hasSnapshot {
				return nil, routing.ErrDenied
			}
			if agentID, err := uuid.Parse(contextString(ctx, "agent_uuid")); err == nil {
				tenant, _ := uuid.Parse(reqctx.GetTenantUUID(ctx))
				bound, err := router.Bound(ctx, routing.Scope{Agent: agentID, Tenant: tenant, Env: reqctx.GetEnv(ctx)})
				if bound || err != nil {
					return nil, routing.ErrDenied
				}
			}
		}
		if action != nil {
			return nil, routing.ErrDenied
		}
		return nil, nil
	}
	req := routing.Request{Text: message}
	if action != nil {
		req = routing.Request{Action: action}
	}
	if strings.TrimSpace(explicitFlow) != "" {
		// Explicit arbitrary flows may not bypass a binding. Preserve legacy
		// flow dispatch only if the agent has never enabled business routing.
		bound, err := router.Bound(ctx, run.Scope)
		if err != nil || bound || action != nil {
			return nil, routing.ErrDenied
		}
		return nil, nil
	}
	plan, handled, err := router.PlanSession(ctx, run, req, selector)
	if err != nil || !handled {
		return nil, err
	}
	return &businessExecution{router: router, run: run, plan: plan}, nil
}

// The scheduling artifact contains only opaque references and dependencies.
// Receiver-side checks never trust an inlined target, payload or permission.
func (b *businessExecution) schedule() *flowschema.ExecutionPlan {
	p := &flowschema.ExecutionPlan{PlanID: routePlanPrefix + b.plan.ID.String()}
	for _, step := range b.plan.Goals {
		task := flowschema.PlanTask{TaskID: step.ID, NodeKind: "tooling", NodeRef: routeGoalRef,
			ContextRefID: b.plan.ID.String(), Stage: 1, FailurePolicy: "fail-fast"}
		if step.Outcome != "selected" {
			task.NodeKind, task.NodeRef = "response", routeStateRef
		}
		for _, index := range step.DependsOn {
			if b.plan.Goals[index].Outcome == "selected" {
				task.DependsOn = append(task.DependsOn, b.plan.Goals[index].ID)
			}
		}
		p.Tasks = append(p.Tasks, task)
	}
	reply := flowschema.PlanTask{TaskID: routeReplyID, NodeKind: "response", NodeRef: routeReplyRef,
		ContextRefID: b.plan.ID.String(), Stage: 2, FailurePolicy: "fail-fast"}
	for _, task := range p.Tasks {
		reply.DependsOn = append(reply.DependsOn, task.TaskID)
	}
	p.Tasks = append(p.Tasks, reply)
	return p
}

func (b *businessExecution) updateState(ctx context.Context, p routing.Projection) error {
	if sessions.ExecutionMemoryFromContext(ctx) != nil {
		// Session memory has exactly one pending record per invocation.
		// Aggregate all goals once the reply barrier has been reached.
		return nil
	}
	status := dto.AgentTaskStatusCompleted
	var missing []string
	switch p.Status {
	case "clarify", "awaiting_confirmation", "awaiting_approval":
		status = dto.AgentTaskStatusAwaitingParams
		for _, step := range b.plan.Goals {
			if step.ID == p.Goal {
				missing = step.Missing
			}
		}
		if p.Status == "awaiting_confirmation" {
			missing = []string{"confirmation"}
		} else if p.Status == "awaiting_approval" {
			missing = []string{"approval_evidence"}
		}
	case "denied", "blocked", "unknown", "no_match":
		status = dto.AgentTaskStatusFailed
	case "executing", "ready", "waiting":
		return nil
	}
	task := map[string]any{"task_id": p.Goal, "node_kind": "skill", "node_ref": routeGoalRef, "skill_id": routeGoalRef,
		"state_key": b.plan.ID.String() + "." + p.Goal, "action": "routing", "run_id": b.run.ID.String(),
		"plan_id": b.plan.ID.String(), "missing_fields": missing, "result": map[string]any{"status": p.Status, "reason": p.Reason}}
	return persistRuntimeSkillState(ctx, task, status, nil)
}

func (b *businessExecution) invoke(ctx context.Context, taskID string) (*aschema.ExecutionResult, error) {
	if taskID == routeReplyID {
		states, err := b.router.Current(ctx, b.run, b.plan.ID)
		if err != nil {
			return nil, err
		}
		if memory := sessions.ExecutionMemoryFromContext(ctx); memory != nil {
			var pending []map[string]any
			for _, p := range states {
				switch p.Status {
				case "clarify", "awaiting_confirmation", "awaiting_approval":
					for _, step := range b.plan.Goals {
						if step.ID == p.Goal {
							pending = append(pending, map[string]any{"goal": p.Goal, "status": p.Status, "missing_fields": step.Missing})
						}
					}
				}
			}
			if len(pending) != 0 {
				if err := memory.SetPending(map[string]any{"task_id": routeReplyID, "node_ref": routeStateRef, "status": dto.AgentTaskStatusAwaitingParams,
					"plan_id": b.plan.ID.String(), "run_id": b.run.ID.String(), "goals": pending}); err != nil {
					return nil, err
				}
			} else {
				memory.CompleteTask(routeReplyID)
			}
		}
		return businessReplyWithCoverage(ctx, b.run, states, b.router.ReplyCoverage(ctx, b.run, b.plan.ID))
	}
	var p routing.Projection
	var err error
	for _, step := range b.plan.Goals {
		if step.ID != taskID {
			continue
		}
		if step.Outcome == "selected" {
			p, err = b.router.ExecuteForReply(ctx, b.run, b.plan.ID, taskID)
		} else {
			var states []routing.Projection
			states, err = b.router.Current(ctx, b.run, b.plan.ID)
			for _, state := range states {
				if state.Goal == taskID {
					p = state
				}
			}
		}
		break
	}
	if err != nil && !errors.Is(err, routing.ErrPrerequisite) {
		return nil, err
	} else if p.Goal != taskID {
		return nil, routing.ErrDenied
	} else if err := b.updateState(ctx, p); err != nil {
		return nil, err
	}
	// The reply step rereads the authorized projection. Progress, traces
	// and intermediate task artifacts need no product data.
	p.Products = nil
	return &aschema.ExecutionResult{Success: true, StepID: taskID,
		Data: flowschema.Result{"routing": p}, Metadata: flowschema.Result{"task_id": taskID}}, nil
}

func (b *businessExecution) sync(ctx context.Context, sink EventSink, tr *traceRuntime) (*aschema.ExecutionResult, error) {
	ctx = evidence.EnsureLedger(ctx)
	tr.withPlan(routePlanPrefix + b.plan.ID.String())
	tr.withRuntimeRevision(b.run.Revision)
	var out *aschema.ExecutionResult
	cursor := b.cursor
	resume := map[string]bool{b.resume: true, routeReplyID: true}
	if b.resume != "" {
		if cursor == 0 {
			history, err := b.router.History(ctx, b.run, b.plan.ID, 0)
			if err != nil {
				return nil, err
			}
			if len(history) > 0 {
				cursor = history[len(history)-1].Cursor
			}
		}
		// Only wake previously blocked descendants of the approved goal.
		// Independent approvals and unrelated operations remain untouched.
		for _, step := range b.plan.Goals {
			for _, dep := range step.DependsOn {
				if resume[b.plan.Goals[dep].ID] {
					resume[step.ID] = true
				}
			}
		}
	}
	for _, task := range b.schedule().Tasks {
		if b.resume != "" && !resume[task.TaskID] {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var err error
		out, err = b.invoke(ctx, task.TaskID)
		if err != nil {
			return nil, err
		}
		events, err := b.router.History(ctx, b.run, b.plan.ID, cursor)
		if err != nil {
			return nil, err
		}
		for _, event := range events {
			cursor = event.Cursor
			event.Products = nil
			attrs := map[string]any{"task_id": event.Goal, "status": event.Status, "reason_code": event.Reason, "result": event, "node_kind": "business_routing", "node_ref": event.Goal}
			switch event.Status {
			case "denied", "blocked":
				attrs["status"] = dto.AgentTaskStatusFailed
			case "awaiting_confirmation":
				attrs["missing_fields"] = []string{"confirmation"}
			case "awaiting_approval":
				attrs["missing_fields"] = []string{"approval_evidence"}
			case "clarify":
				for _, step := range b.plan.Goals {
					if step.ID == event.Goal {
						attrs["missing_fields"] = step.Missing
					}
				}
			}
			node := tr.startNode(ctx, "business_routing", event.Goal, attrs)
			tr.endNode(ctx, node, "business_routing", event.Goal, attrs)
			if err := sink.Emit(dto.EventNodeEnd, attrs); err != nil {
				return nil, err
			}
		}
	}
	if tr != nil {
		tr.meta.Attributes["outcome"] = out.Metadata["outcome"]
	}
	if err := sink.Emit("response_plan", out.Metadata["response_plan"]); err != nil {
		return nil, err
	}
	success := out.Metadata["outcome"] == "completed"
	if err := sink.Emit(dto.EventFinal, map[string]any{"success": success, "data": out.Data, "metadata": out.Metadata}); err != nil {
		return nil, err
	}
	return out, sink.Emit(dto.EventEnd, map[string]any{"success": success, "outcome": out.Metadata["outcome"]})
}

// ResumeBusinessConfirmation is only for a trusted user action after the
// original admission has been restored. It does not parse conversational
// text, generate approvals, or authorize an unrelated part of the plan.
func (e *Engine) ResumeBusinessConfirmation(ctx context.Context, planID uuid.UUID, goalID string, prompt routing.Confirmation, accept bool, sink EventSink) error {
	run, ok := businessRun(ctx)
	router, _ := e.mgr.BusinessRouting()
	if !ok || router == nil || sink == nil {
		return routing.ErrDenied
	}
	plan, err := router.Load(ctx, run, planID)
	if err != nil {
		return err
	}
	expected, err := router.Pending(ctx, run, planID, goalID)
	if err != nil || expected != prompt {
		return routing.ErrDenied
	}
	history, err := router.History(ctx, run, planID, 0)
	if err != nil || len(history) == 0 {
		return routing.ErrDenied
	}
	tr, err := e.newTraceRuntime(ctx, "", nil, "", "engine.business_confirmation")
	if err != nil {
		return err
	}
	if err = router.Confirm(ctx, run, planID, prompt, accept); err != nil {
		tr.complete(ctx, "failed", "", err)
		return err
	}
	b := &businessExecution{router: router, run: run, plan: plan, resume: goalID, cursor: history[len(history)-1].Cursor}
	result, err := b.sync(ctx, sink, tr)
	if err != nil {
		tr.complete(ctx, "failed", "", err)
		return err
	}
	tr.complete(ctx, "completed", finalTraceContent(result), nil)
	return nil
}

// BusinessApprovalPlan is called only after the existing admin endpoint has
// restored the original actor, message and resource snapshot.
func (e *Engine) BusinessApprovalPlan(ctx context.Context, resume *ApprovedCapabilityResume) (flowschema.ExecutionPlan, bool, error) {
	run, ok := businessRun(ctx)
	if !ok || resume == nil || run.Revision != resume.Scope.PlanRevisionUUID {
		return flowschema.ExecutionPlan{}, false, nil
	}
	router, _ := e.mgr.BusinessRouting()
	if router == nil || businessApprovalScope(run) != resume.Scope {
		return flowschema.ExecutionPlan{}, true, routing.ErrDenied
	}
	plan, _, err := router.ForApproval(ctx, run, resume.Approval.ApprovalUUID)
	if err != nil {
		return flowschema.ExecutionPlan{}, true, err
	}
	b := businessExecution{router: router, run: run, plan: plan}
	return *b.schedule(), true, nil
}

func (e *Engine) resumeBusiness(ctx context.Context, schedule flowschema.ExecutionPlan, tr *traceRuntime, sink EventSink) (*aschema.ExecutionResult, error) {
	proofs, _ := ctx.Value(capabilityApprovalContextKey{}).(map[uuid.UUID]CapabilityApproval)
	router, _ := e.mgr.BusinessRouting()
	run, ok := businessRun(ctx)
	if !ok || router == nil || len(proofs) != 1 {
		return nil, routing.ErrDenied
	}
	for _, proof := range proofs {
		plan, goal, err := router.ForApproval(ctx, run, proof.ApprovalUUID)
		if err != nil {
			return nil, err
		}
		b := businessExecution{router: router, run: run, plan: plan, resume: goal}
		if !reflect.DeepEqual(*b.schedule(), schedule) {
			return nil, routing.ErrDenied
		}
		return b.sync(ctx, sink, tr)
	}
	return nil, routing.ErrDenied
}

func invokeBusinessTask(ctx context.Context, mgr *agent.Manager, plan flowschema.ExecutionPlan, runID, taskID string) (*aschema.ExecutionResult, error) {
	router, _ := mgr.BusinessRouting()
	run, ok := businessRun(ctx)
	id, err := uuid.Parse(strings.TrimPrefix(plan.PlanID, routePlanPrefix))
	if !ok || router == nil || err != nil || run.ID.String() != runID {
		return nil, routing.ErrDenied
	}
	stored, err := router.Load(ctx, run, id)
	if err != nil {
		return nil, err
	}
	b := businessExecution{router: router, run: run, plan: stored}
	if !reflect.DeepEqual(*b.schedule(), plan) {
		return nil, routing.ErrDenied
	}
	for _, task := range plan.Tasks {
		if task.TaskID == taskID {
			return b.invoke(evidence.EnsureLedger(ctx), taskID)
		}
	}
	return nil, routing.ErrDenied
}
