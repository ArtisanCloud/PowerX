package agent_routing

import (
	"context"
	"encoding/json"
	"time"

	q "github.com/ArtisanCloud/PowerX/pkg/corex/agent/requirements"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	"github.com/google/uuid"
)

// UsageLookup 只读查询已认证的求值记录，不接收原请求或预期摘要。
// 禁止直接解码插件原始响应、模型输出或操作入参作为证明。
type UsageLookup func(ctx context.Context, scope Scope, operation, receipt uuid.UUID) (*q.Proof, error)

func executionScope(run Run, rec *intakeRecord) q.ExecutionScope {
	return q.ExecutionScope{Tenant: run.Tenant, Agent: run.Agent, Env: run.Env, ActorHash: rec.ActorHash,
		Session: run.Session, Run: run.ID, PlanRevision: run.Revision, Snapshot: run.Snapshot,
		Task: rec.Task, Plan: rec.Plan, Revision: rec.Revision}
}

func attemptFor(rec *intakeRecord, task *m.RoutingTask, run Run, g goal, receipt Receipt) (q.Attempt, map[string]any) {
	// Only the retained projection is attestable. Count-only calls never expose
	// the original page or its digest through this path.
	output := map[string]any{"value": receipt.Value}
	if receipt.Condition != nil {
		output["condition"] = *receipt.Condition
	}
	if receipt.Products != nil {
		output["products"] = receipt.Products
	}
	method, _ := digest([]any{g.Pin, g.Activation, g.SkillPin, g.QueryPin, g.Decision.Target, g.CountOnly})
	inputHash, _ := digest(g.Inputs)
	outputHash, _ := digest(output)
	return q.Attempt{ExecutionScope: executionScope(run, rec), Step: g.ID, AttemptID: task.UUID,
		Operation: receipt.Operation, Receipt: receipt.Ref, Object: g.Object.ID, ObjectVersion: g.Object.Version,
		MethodHash: method, InputHash: inputHash, OutputHash: outputHash}, output
}

func (o *Router) checkUsage(ctx context.Context, goals []goal, task *m.RoutingTask, call Call, receipt Receipt) *q.CheckedStep {
	rec := goals[0].Intake
	if rec == nil || rec.Coverage == nil || task.ConsumedAt == nil || rec.Plan != task.PlanUUID ||
		rec.Coverage.Snapshot != call.Run.Snapshot || rec.ActorHash != actorHash(ctx, call.Run) {
		return nil
	}
	for i, g := range goals {
		if g.ID != call.Goal || i >= len(rec.Coverage.Steps) {
			continue
		}
		step := rec.Coverage.Steps[i]
		a, out := attemptFor(rec, task, call.Run, g, receipt)
		var proof *q.Proof
		if o.options.Usage != nil && ctx.Err() == nil {
			// Failure cannot turn a completed business operation into a retry.
			read, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			p, err := o.options.Usage(read, call.Run.Scope, receipt.Operation, receipt.Ref)
			if err == nil && read.Err() == nil {
				proof = p
			}
		}
		return q.CheckStep(step, a, g.Inputs, out, *task.ConsumedAt, time.Now().UTC(), proof)
	}
	return nil
}

// Verification is an internal diagnostic read, never a public projection.
// Recheck current access and bind persisted attestations to the original
// task and receipt. No evaluation lookup, compensation or new dispatch.
func (o *Router) Verification(ctx context.Context, run Run, plan uuid.UUID) (*q.VerificationReport, error) {
	_, goals, err := o.read(ctx, run, plan)
	if err != nil || len(goals) == 0 {
		return nil, ErrDenied
	}
	return o.verifyGoals(ctx, run, plan, goals)
}

func (o *Router) verifyGoals(ctx context.Context, run Run, plan uuid.UUID, goals []goal) (*q.VerificationReport, error) {
	rec := goals[0].Intake
	if rec == nil || rec.Coverage == nil || rec.Plan != plan || rec.ActorHash != actorHash(ctx, run) || len(rec.Coverage.Steps) != len(goals) {
		return nil, ErrDenied
	}
	db := o.registry.db.WithContext(ctx)
	var checks []*q.CheckedStep
	for i, g := range goals {
		t, err := findTask(db, run, plan, g, false)
		if err != nil || rec.Coverage.Steps[i].Node != g.ID {
			return nil, ErrDenied
		}
		if t.Status != "completed" {
			continue
		}
		if _, err := o.check(ctx, db, run, g); err != nil {
			return nil, ErrDenied
		}
		if _, err := o.replay(ctx, run, goals, project(t)); err != nil {
			return nil, ErrDenied
		}
		var row storedReceipt
		if json.Unmarshal(t.Receipt, &row) != nil || t.Operation == nil || *t.Operation != row.Receipt.Operation ||
			row.Receipt.Tenant != run.Tenant || row.Receipt.Object != g.Object.ID {
			return nil, ErrDenied
		}
		if row.Checked == nil {
			continue
		}
		expected, _ := attemptFor(rec, t, run, g, row.Receipt)
		if row.Checked.Attempt != expected || t.ConsumedAt == nil || row.Checked.CheckedAt.Before(*t.ConsumedAt) {
			return nil, ErrDenied
		}
		checks = append(checks, row.Checked)
	}
	return q.Summarize(rec.Intake, rec.Coverage, executionScope(run, rec), checks...)
}
