package agent_routing

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"time"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrPrerequisite = errors.New("routing.prerequisite_pending")

func condition(tx *gorm.DB, run Run, plan uuid.UUID, goals []goal, g goal) (bool, error) {
	for _, i := range g.DependsOn {
		if i < 0 || i >= len(goals) {
			return false, ErrDependency
		}
		task, err := findTask(tx, run, plan, goals[i], false)
		if err != nil {
			return false, err
		}
		if !terminal(task.Status) {
			return false, ErrPrerequisite
		}
		// An empty read is a complete answer, but supplies no object or
		// predicate on which a dependent action can safely operate.
		if task.Status != "completed" || task.ReasonCode == "routing."+EmptyResult {
			return false, nil
		}
		var receipt storedReceipt
		if json.Unmarshal(task.Receipt, &receipt) != nil {
			return false, ErrDependency
		}
		// 空列表与仅统计总数都没有可供下一步操作的对象。
		if page := receipt.Receipt.Products; page != nil && (page.Total == 0 || page.CountOnly) {
			return false, nil
		}
		if g.When != "" {
			if receipt.Receipt.Condition == nil {
				return false, ErrDependency
			}
			if *receipt.Receipt.Condition != (g.When == "if_true") {
				return false, nil
			}
		}
	}
	return true, nil
}

func (o *Router) liveGoal(ctx context.Context, db *gorm.DB, run Run, b *boundPackage, g goal) (Resource, error) {
	for _, def := range b.pkg.Definitions() {
		if def.ID == g.Decision.RouteID {
			primary, activation, err := o.liveRoute(ctx, db, run, b, def)
			if err == nil && activation == g.Activation {
				return primary, nil
			}
			break
		}
	}
	return Resource{}, ErrDenied
}

func (o *Router) check(ctx context.Context, db *gorm.DB, run Run, g goal) (Resource, error) {
	if !run.valid(ctx) || g.Decision.Outcome != "selected" || g.Decision.Target == nil || g.Decision.Policy == nil {
		return Resource{}, ErrDenied
	}
	bindings, _, err := o.registry.open(ctx, db, run.Scope, &g.Pin)
	if err != nil || len(bindings) != 1 || bindings[0].actor != run.Subject || !bindings[0].contains(g.Decision.RouteID) {
		return Resource{}, ErrDenied
	}
	b := bindings[0]
	primary, err := o.liveGoal(ctx, db, run, &b, g)
	if err != nil || primary.UUID == uuid.Nil {
		return Resource{}, ErrDenied
	}
	res, err := b.resource(*g.Decision.Target)
	if err != nil {
		return Resource{}, ErrDenied
	}
	if spu.IsTarget(res.Target.ID) && (res.Binding.Version != spu.Version || res.Target.ID != spu.Read) {
		_, pin, err := queryPolicy(res)
		if err != nil || pin != g.QueryPin || g.QueryComparison != "equal" || g.SkillPin != res.SkillPin {
			return Resource{}, ErrDenied
		}
	}
	// An upgrade may keep a pinned version alive. A stronger current policy
	// must still be satisfied. Never reinterpret an earlier approval.
	minimum, err := r.MergePolicies(*g.Decision.Policy, b.constraints.Minimum, g.Object.Minimum)
	if err != nil || minimum != *g.Decision.Policy {
		return Resource{}, ErrDenied
	}
	trusted := r.Goal{RouteID: g.Decision.RouteID, Action: g.Action, Minimum: minimum,
		TargetVersion: res.Binding.Version, Evidence: g.Evidence, Now: time.Now().UTC()}
	if g.Evidence != nil {
		if !primary.Binding.CanResolve || primary.Target.ID != g.Evidence.CapabilityID {
			return Resource{}, ErrDenied
		}
		trusted.Scope = r.EvidenceScope{TenantUUID: run.Tenant, InvocationUUID: g.Evidence.Scope.InvocationUUID,
			ObjectUUID: g.Object.ID, ObjectVersion: g.Object.Version}
	}
	raw, err := json.Marshal(g.Decision)
	if err != nil {
		return Resource{}, err
	}
	if _, err = b.snapshot.CheckDecision(raw, trusted); err != nil {
		return Resource{}, ErrDenied
	}
	return res, nil
}

func (o *Router) recheckObject(ctx context.Context, run Run, g goal, res Resource) error {
	if g.Evidence != nil {
		if o.options.Resolver == nil {
			return ErrDenied
		}
		ref, err := uuid.Parse(g.Evidence.Result.EvidenceRef)
		if err != nil {
			return ErrDenied
		}
		bindings, _, err := o.registry.open(ctx, o.registry.db, run.Scope, &g.Pin)
		if err != nil || len(bindings) != 1 {
			return ErrDenied
		}
		resolver, err := bindings[0].resource(r.Target{Type: "capability", ID: g.Evidence.CapabilityID})
		if err != nil {
			return ErrDenied
		}
		proofCtx, cancel := context.WithTimeout(ctx, o.options.ResolverTimeout)
		defer cancel()
		ev, err := o.options.Resolver.Evidence(proofCtx, run, resolver, ref)
		if err != nil || proofCtx.Err() != nil || !g.Evidence.ExpiresAt.Equal(ev.ExpiresAt) || g.Evidence.Result != ev.Result ||
			g.Evidence.Scope != ev.Scope || ev.CapabilityID != g.Evidence.CapabilityID || ev.Version != g.Evidence.Version {
			return ErrDenied
		}
	}
	obj, err := o.inspect(ctx, run, res, g.Inputs)
	if err != nil || obj != g.Object {
		return errObject
	}
	return nil
}

// Execute is the sole dispatch point for sync, Worker and continuation. The
// caller can supply only references into the original authorized plan.
func (o *Router) Execute(ctx context.Context, run Run, planID uuid.UUID, goalID string) (Projection, error) {
	if ctx.Value(resolvingKey{}) != nil {
		return Projection{}, ErrDenied
	}
	plan, goals, err := o.read(ctx, run, planID)
	if err != nil {
		return Projection{}, err
	}
	g, task, err := o.task(ctx, run, planID, goals, goalID)
	if err != nil || terminal(task.Status) || task.Status == "executing" || task.Status == "unknown" {
		if err != nil {
			return Projection{}, err
		}
		return o.replay(ctx, run, goals, project(task))
	}
	db := o.registry.db.WithContext(ctx)
	allowed, err := condition(db, run, planID, goals, g)
	if errors.Is(err, ErrPrerequisite) {
		if task.Status != "waiting" {
			if _, err := o.finishLocal(ctx, task, "waiting", "prerequisite_pending"); err != nil {
				return Projection{}, err
			}
		}
		return project(task), ErrPrerequisite
	}
	if err != nil {
		return Projection{}, err
	}
	if !allowed {
		return o.finishLocal(ctx, task, "skipped", "condition_false")
	}
	if !time.Now().Before(plan.Deadline) || !time.Now().Before(task.ExpiresAt) || !run.valid(ctx) {
		return o.finishLocal(ctx, task, "denied", "expired")
	}
	ctx, cancel := context.WithDeadline(ctx, task.ExpiresAt)
	defer cancel()
	res, err := o.check(ctx, db, run, g)
	if err != nil {
		return o.finishLocal(ctx, task, "denied", "revoked")
	}
	if err = o.recheckObject(ctx, run, g, res); err != nil {
		return o.finishLocal(ctx, task, "denied", "object_changed")
	}
	var dispatch bool
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		locked, err := findTask(tx, run, planID, g, true)
		if err != nil {
			return err
		}
		if locked.Version != task.Version {
			task = locked
			return nil
		}
		task = locked
		current, err := o.check(ctx, tx, run, g)
		if err != nil || !reflect.DeepEqual(current, res) {
			return transition(tx, task, "denied", "revoked")
		}
		if !time.Now().Before(task.ExpiresAt) || task.ConsumedAt != nil {
			return transition(tx, task, "denied", "expired")
		}
		// A service credential cannot represent a user decision or create
		// an approval record on behalf of an unverified user.
		if _, service := Principal(ctx); service && (g.Decision.Policy.Confirmation || g.Decision.Policy.Approval) {
			return transition(tx, task, "denied", "user_required")
		}
		if g.Decision.Policy.Confirmation && task.ConfirmedAt == nil {
			if task.Status == "awaiting_confirmation" {
				return nil
			}
			return transition(tx, task, "awaiting_confirmation", "confirmation_required")
		}
		if g.Decision.Policy.Approval {
			if o.options.Approvals == nil {
				return transition(tx, task, "denied", "approval_unavailable")
			}
			if task.ApprovalUUID == nil {
				proof, err := o.options.Approvals.Request(ctx, tx, run, res.UUID, task.Digest)
				if err != nil || proof == uuid.Nil {
					return transition(tx, task, "denied", "approval_unavailable")
				}
				task.ApprovalUUID = &proof
				return transition(tx, task, "awaiting_approval", "approval_required")
			}
			err := o.options.Approvals.Consume(ctx, tx, run, res.UUID, *task.ApprovalUUID, task.Digest)
			if errors.Is(err, ErrAwaitApproval) {
				return nil
			}
			if err != nil {
				return transition(tx, task, "denied", "approval_invalid")
			}
		}
		// Stable across retries and plan revisions. A second business goal
		// for the identical operation cannot replace a pending receipt.
		key, err := digest([]any{run.ID, run.Session, run.Agent, run.Subject, res.Target, g.Object.ID, g.Inputs})
		if err != nil {
			return err
		}
		op := &m.RoutingOperation{TenantUUID: run.Tenant, Env: run.Env, Key: key, TaskUUID: task.UUID, Status: "executing"}
		op.UUID = uuid.New()
		insert := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(op)
		if insert.Error != nil {
			return insert.Error
		}
		if insert.RowsAffected != 1 {
			return transition(tx, task, "skipped", "operation_exists")
		}
		now := time.Now().UTC()
		task.Operation, task.ConsumedAt = &op.UUID, &now
		dispatch = true
		return transition(tx, task, "executing", "invocation_started")
	})
	if err != nil {
		return Projection{}, err
	}
	if !dispatch {
		return o.replay(ctx, run, goals, project(task))
	}
	call := Call{Run: run, Goal: g.ID, Resource: res, Inputs: g.Inputs, Object: g.Object, Operation: *task.Operation, CountOnly: g.CountOnly}
	receipt, invokeErr := o.host.Invoke(ctx, call)
	return o.finish(ctx, goals, task, call, receipt, invokeErr)
}

func (o *Router) task(ctx context.Context, run Run, id uuid.UUID, goals []goal, goalID string) (goal, *m.RoutingTask, error) {
	for _, g := range goals {
		if g.ID == goalID {
			task, err := findTask(o.registry.db.WithContext(ctx), run, id, g, false)
			return g, task, err
		}
	}
	return goal{}, nil, ErrDenied
}

func (o *Router) finishLocal(ctx context.Context, task *m.RoutingTask, status, reason string) (Projection, error) {
	err := o.registry.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return transition(tx, task, status, reason)
	})
	if err != nil {
		return Projection{}, err
	}
	return project(task), nil
}

func (o *Router) finish(ctx context.Context, goals []goal, task *m.RoutingTask, call Call, receipt Receipt, invokeErr error) (Projection, error) {
	status, reason := "unknown", "reconciliation_required"
	display, ok := call.Resource.PublicValues[receipt.Value]
	// 只有确认是只读调用且调用失败时才可以建议稍后再查。
	if invokeErr != nil && call.Resource.Binding.Policy.Effect == "read" {
		for _, g := range goals {
			if g.ID == call.Goal && g.Decision.Policy != nil && g.Decision.Policy.Effect == "read" {
				reason = "read_unverified"
				break
			}
		}
	}
	if call.Resource.Target.ID == spu.ListRead {
		reason = "spu_list_unverified"
		limit, valid := spu.Limit(call.Inputs)
		page := receipt.Products
		if !ok || !valid || call.Resource.SkillPin == "" || receipt.Value != "spu_list" || page == nil || !page.Valid() ||
			page.CountOnly || receipt.Condition != nil || int64(len(page.Items)) != min(page.Total, int64(limit)) {
			ok = false
		} else if call.CountOnly {
			// Discard details before persisting the first receipt or event.
			receipt.Products = &r.Products{Total: page.Total, CountOnly: true, Items: []r.Product{}}
		}
	} else if receipt.Products != nil {
		ok = false
	}
	empty := receipt.Value == EmptyResult
	if empty && call.Resource.Binding.Policy.Effect != "read" {
		ok = false
	}
	if invokeErr == nil && receipt.Operation == call.Operation && receipt.Ref != uuid.Nil &&
		receipt.Tenant == call.Run.Tenant && receipt.Object == call.Object.ID && ok && display != "" {
		checked := o.checkUsage(ctx, goals, task, call, receipt)
		raw, err := json.Marshal(storedReceipt{Receipt: receipt, Public: display, Checked: checked})
		if err != nil {
			return Projection{}, err
		}
		task.Receipt = raw
		status, reason = "completed", "receipt_verified"
		if empty {
			reason = EmptyResult
		}
	}
	if status == "unknown" && task.Status == status {
		return project(task), nil
	}
	// Persist even after a lost client or a provider timeout.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := o.registry.db.WithContext(saveCtx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&m.RoutingOperation{}).
			Where("tenant_uuid = ? AND env = ? AND uuid = ? AND task_uuid = ? AND status = ?", task.TenantUUID, task.Env, call.Operation, task.UUID, task.Status).
			Updates(map[string]any{"status": status, "receipt": task.Receipt})
		if result.Error != nil || result.RowsAffected != 1 {
			return ErrConflict
		}
		return transition(tx, task, status, reason)
	})
	if err != nil {
		return Projection{}, err
	}
	return project(task), nil
}

// Reconcile queries the previous operation by its original opaque identifier.
// It cannot acquire an execution lease or submit the payload again.
func (o *Router) Reconcile(ctx context.Context, run Run, id uuid.UUID, goalID string) (Projection, error) {
	_, goals, err := o.read(ctx, run, id)
	if err != nil {
		return Projection{}, err
	}
	g, task, err := o.task(ctx, run, id, goals, goalID)
	if err != nil || task.Operation == nil {
		return Projection{}, ErrDenied
	}
	if task.Status == "completed" {
		return o.replay(ctx, run, goals, project(task))
	}
	if task.Status != "unknown" && task.Status != "executing" {
		return Projection{}, ErrDenied
	}
	// A receipt lookup is read-only. The original execution deadline, proof
	// and object version may have expired precisely because the write ran.
	// Authenticate the original owner and live pinned resource, never renew
	// execution rights or send the original inputs.
	if g.Decision.Target == nil || g.Decision.Outcome != "selected" {
		return Projection{}, ErrDenied
	}
	db := o.registry.db.WithContext(ctx)
	bindings, _, err := o.registry.open(ctx, db, run.Scope, &g.Pin)
	if err != nil || len(bindings) != 1 || bindings[0].actor != run.Subject || !bindings[0].contains(g.Decision.RouteID) {
		return Projection{}, ErrDenied
	}
	if _, err := o.liveGoal(ctx, db, run, &bindings[0], g); err != nil {
		return Projection{}, ErrDenied
	}
	res, err := bindings[0].resource(*g.Decision.Target)
	if err != nil {
		return Projection{}, ErrDenied
	}
	call := Call{Run: run, Goal: goalID, Resource: res, Object: g.Object, Operation: *task.Operation}
	receipt, err := o.host.Reconcile(ctx, call)
	return o.finish(ctx, goals, task, call, receipt, err)
}
