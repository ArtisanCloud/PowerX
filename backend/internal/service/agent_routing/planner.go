package agent_routing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Plan struct {
	ID    uuid.UUID
	Goals []Step
}

type Step struct {
	ID        string
	Outcome   string
	DependsOn []int
	Kind      string
	Missing   []string
}

type resolvingKey struct{}

// Plan returns handled=false exclusively for a legacy, unbound agent with no
// explicit business action. A broken/disabled binding must never fall through.
func (o *Router) Plan(ctx context.Context, run Run, req Request, choose Selector) (*Plan, bool, error) {
	if ctx.Value(resolvingKey{}) != nil {
		return nil, true, ErrDenied
	}
	packages, handled, openErr := o.registry.open(ctx, o.registry.db, run.Scope, nil)
	if !handled && req.Action == nil {
		return nil, false, nil
	}
	if !run.valid(ctx) || (openErr != nil && !errors.Is(openErr, ErrDisabled)) {
		return nil, true, ErrDenied
	}
	ctx, cancel := context.WithDeadline(ctx, run.Deadline)
	defer cancel()
	hash, err := digest(req)
	if err != nil {
		return nil, true, ErrDenied
	}
	row := &m.RoutingPlan{TenantUUID: run.Tenant, Env: run.Env, RunUUID: run.ID, RevisionUUID: run.Revision,
		SnapshotUUID: run.Snapshot, Subject: run.Subject, AgentUUID: run.Agent, SessionUUID: run.Session,
		MessageUUID: run.Message, Deadline: run.Deadline.UTC(), RequestHash: hash, Status: "planning"}
	row.UUID = uuid.New()
	claimed := o.registry.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(row)
	if claimed.Error != nil {
		return nil, true, claimed.Error
	}
	if claimed.RowsAffected != 1 {
		existing, goals, err := loadPlan(o.registry.db.WithContext(ctx), run)
		if err != nil || existing.RequestHash != hash {
			return nil, true, ErrConflict
		}
		return describe(existing.UUID, goals), true, nil
	}
	goals := o.decide(ctx, run, req, choose, packages, row.ID)
	raw, err := json.Marshal(goals)
	if err != nil {
		return nil, true, ErrDependency
	}
	err = o.registry.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := saveTasks(tx, run, row, goals); err != nil {
			return err
		}
		result := planQuery(tx, run).Model(&m.RoutingPlan{}).Where("uuid = ? AND status = ?", row.UUID, "planning").
			Updates(map[string]any{"status": "ready", "goals": datatypes.JSON(raw)})
		if result.Error != nil || result.RowsAffected != 1 {
			return ErrConflict
		}
		return nil
	})
	if err != nil {
		return nil, true, err
	}
	return describe(row.UUID, goals), true, nil
}

func describe(id uuid.UUID, goals []goal) *Plan {
	p := &Plan{ID: id}
	for _, task := range goals {
		step := Step{ID: task.ID, Outcome: task.Decision.Outcome, DependsOn: task.DependsOn, Missing: task.Missing}
		if task.Decision.Target != nil {
			step.Kind = task.Decision.Target.Type
		}
		p.Goals = append(p.Goals, step)
	}
	return p
}

func planQuery(db *gorm.DB, run Run) *gorm.DB {
	return db.Where("tenant_uuid = ? AND env = ? AND run_uuid = ? AND revision_uuid = ?", run.Tenant, run.Env, run.ID, run.Revision).
		Where("agent_uuid = ? AND session_uuid = ? AND message_uuid = ? AND snapshot_uuid = ? AND subject = ?",
			run.Agent, run.Session, run.Message, run.Snapshot, run.Subject)
}

func loadPlan(db *gorm.DB, run Run) (*m.RoutingPlan, []goal, error) {
	var row m.RoutingPlan
	var goals []goal
	if err := planQuery(db, run).Where("status = ?", "ready").Take(&row).Error; err != nil ||
		json.Unmarshal(row.Goals, &goals) != nil || len(goals) == 0 {
		return nil, nil, ErrDenied
	}
	return &row, goals, nil
}

func (o *Router) decide(ctx context.Context, run Run, req Request, choose Selector, packages []boundPackage, planID uint64) []goal {
	only := func(outcome, reason string) []goal {
		return []goal{{ID: "goal_01", Decision: stop(outcome, reason)}}
	}
	if len(packages) == 0 {
		return only("blocked", "unavailable")
	}
	action := ""
	if req.Action != nil {
		action = req.Action.ID
		if action == "" {
			return only("blocked", "unknown_action")
		}
	}
	options, denied := o.candidates(ctx, run, packages, action)
	if len(options) == 0 {
		if denied || req.Action != nil {
			return only("blocked", "unavailable")
		}
		return only("no_match", "no_candidate")
	}
	proposals, err := o.continueRead(ctx, run, req, options, planID)
	continued := len(proposals) != 0
	if !continued && err == nil {
		proposals, err = o.proposals(ctx, req, options, choose)
	}
	if err != nil {
		return only("blocked", "invalid_selection")
	}
	if len(proposals) == 0 {
		for _, opt := range options {
			if opt.def.Target.ID == spu.ListRead && listUnsupported.MatchString(strings.ToLower(req.Text)) &&
				strings.Contains(req.Text, "商品") {
				return only("blocked", "spu_list_unsupported")
			}
		}
		return only("no_match", "no_candidate")
	}
	available := make(map[string]option, len(options))
	for _, opt := range options {
		available[opt.ID] = opt
	}
	counts := map[string]int{}
	for _, p := range proposals {
		if len(p.Routes) == 1 {
			counts[available[p.Routes[0]].group]++
		}
	}
	budget := o.options.MaxResolvers
	goals := make([]goal, len(proposals))
	for i, p := range proposals {
		g := &goals[i]
		g.ID, g.Action, g.When, g.DependsOn = fmt.Sprintf("goal_%02d", i+1), action, p.When, p.DependsOn
		known := true
		for _, id := range p.Routes {
			if _, ok := available[id]; !ok {
				known = false
			}
		}
		if !known {
			g.Decision = stop("blocked", "invalid_selection")
			continue
		}
		opt := available[p.Routes[0]]
		if len(p.Routes) > 1 || (opt.group != "" && counts[opt.group] > 1) {
			g.Decision = stop("clarify", "ambiguous")
			continue
		}
		g.Pin, g.Inputs, g.Activation = opt.binding.pin, p.Inputs, opt.activation
		text := req.Text
		if continued && opt.def.Target.ID == spu.Read {
			// Check the literal in the user's reply. The optional field prefix
			// belongs to the clarification grammar, not to the product code.
			text, _ = clarificationLiteral(strings.TrimSpace(text), "spu_code")
		}
		g.Decision = o.selectGoal(ctx, run, opt, g, &budget, text)
		if continued && g.Decision.Outcome == "selected" && !simpleRead(g.Decision.Policy) {
			g.Decision = stop("blocked", "policy_invalid")
		}
		if action == "" && len(goals) == 1 && g.Decision.Outcome == "clarify" && len(g.Missing) == 1 && resumableRead(opt) {
			g.ResumeRoute = opt.ID
		}
	}
	return goals
}

func (o *Router) selectGoal(ctx context.Context, run Run, opt option, g *goal, budget *int, text string) r.Decision {
	if opt.def.Target.ID == spu.ListRead {
		if reason := listInputs(g, text); reason != "" {
			return stop("blocked", reason)
		}
	}
	if opt.def.Target.ID == spu.Read {
		code, provided := g.Inputs["spu_code"]
		input, ok := code.(string)
		if !provided || (ok && (!spu.ValidCode(input) || (g.Action == "" && !spu.Mentioned(text, input)))) {
			g.Inputs = map[string]any{}
			g.Missing = []string{"spu_code"}
			return stop("clarify", "spu_code_required")
		}
	}
	missing, err := validateInputs(opt.Fields, g.Inputs)
	if err != nil {
		return stop("blocked", "invalid_input")
	}
	if len(missing) != 0 {
		g.Missing = missing
		return stop("clarify", "missing_input")
	}
	if !o.refresh(ctx, run, &opt) {
		return stop("blocked", "revoked")
	}
	var result *r.ResolverResult
	choice := ""
	if opt.def.ResolverID != "" {
		if *budget <= 0 {
			return stop("blocked", "resolver_budget")
		}
		*budget = *budget - 1
		reference, err := opt.binding.resource(r.Target{Type: "capability", ID: opt.def.ResolverID})
		if err != nil || !reference.Binding.CanResolve || reference.Binding.Policy.Effect != "read" {
			return stop("blocked", "resolver_denied")
		}
		object, err := o.inspect(ctx, run, reference, g.Inputs)
		if err != nil || object.Minimum.Confirmation || object.Minimum.Approval || (object.Minimum.Effect != "none" && object.Minimum.Effect != "read") {
			return stop("blocked", "object_denied")
		}
		if !o.refresh(ctx, run, &opt) {
			return stop("blocked", "revoked")
		}
		evidence, err := o.resolve(ctx, &opt, Call{Run: run, Goal: g.ID, Resource: reference, Object: object, Inputs: g.Inputs, Operation: uuid.New()})
		if errors.Is(err, context.DeadlineExceeded) {
			return stop("blocked", "resolver_timeout")
		}
		if err != nil {
			return stop("blocked", "resolver_invalid")
		}
		if !o.refresh(ctx, run, &opt) {
			return stop("blocked", "revoked")
		}
		g.Evidence, result, choice = evidence, &evidence.Result, evidence.Result.Choice
	}
	res, err := opt.target(choice)
	if err != nil {
		return stop("blocked", "unknown_choice")
	}
	missing, err = validateInputs(res.Fields, g.Inputs)
	if err != nil {
		return stop("blocked", "invalid_input")
	}
	if len(missing) > 0 {
		g.Missing = missing
		return stop("clarify", "missing_input")
	}
	if spu.IsTarget(res.Target.ID) && opt.def.Target.ID != res.Target.ID {
		return stop("blocked", "invalid_selection")
	}
	g.SkillPin = res.SkillPin
	g.Object, err = o.inspect(ctx, run, res, g.Inputs)
	if err != nil {
		if res.Target.ID == spu.ListRead {
			return stop("blocked", "spu_list_unavailable")
		}
		return stop("blocked", "object_denied")
	}
	minimum, err := r.MergePolicies(opt.binding.constraints.Minimum, g.Object.Minimum)
	if err != nil {
		return stop("blocked", "policy_invalid")
	}
	trusted := r.Goal{RouteID: opt.ID, Action: g.Action, TargetVersion: res.Binding.Version, Minimum: minimum,
		Evidence: g.Evidence, Now: time.Now().UTC()}
	if g.Evidence != nil {
		trusted.Scope = r.EvidenceScope{TenantUUID: run.Tenant, InvocationUUID: g.Evidence.Scope.InvocationUUID,
			ObjectUUID: g.Object.ID, ObjectVersion: g.Object.Version}
	}
	decision, err := opt.binding.snapshot.Select(trusted, result)
	if err != nil {
		return stop("blocked", "decision_invalid")
	}
	return *decision
}

func (o *Router) resolve(ctx context.Context, opt *option, call Call) (*r.Evidence, error) {
	ctx, cancel := context.WithTimeout(context.WithValue(ctx, resolvingKey{}, true), o.options.ResolverTimeout)
	defer cancel()
	raw, err := o.options.Resolver.Read(ctx, call)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	answer, err := r.DecodeResolverResult(raw)
	if err != nil {
		return nil, ErrDependency
	}
	ref, err := uuid.Parse(answer.EvidenceRef)
	if err != nil || ref == uuid.Nil {
		return nil, ErrDependency
	}
	if !o.refresh(ctx, call.Run, opt) {
		return nil, ErrDenied
	}
	ev, err := o.options.Resolver.Evidence(ctx, call.Run, call.Resource, ref)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || ev.Scope.TenantUUID != call.Run.Tenant || ev.Scope.InvocationUUID != call.Operation ||
		ev.Scope.ObjectUUID != call.Object.ID || ev.Scope.ObjectVersion != call.Object.Version ||
		ev.CapabilityID != call.Resource.Target.ID || ev.Version != call.Resource.Binding.Version ||
		!reflect.DeepEqual(ev.Result, answer) || !time.Now().Before(ev.ExpiresAt) {
		return nil, ErrDependency
	}
	return &ev, nil
}

// Load restores only the public scheduling shape, never input or authority.
func (o *Router) Load(ctx context.Context, run Run, id uuid.UUID) (*Plan, error) {
	_, goals, err := o.read(ctx, run, id)
	if err != nil {
		return nil, err
	}
	return describe(id, goals), nil
}

// ForApproval binds the existing admin resume API to one pending goal.
func (o *Router) ForApproval(ctx context.Context, run Run, approval uuid.UUID) (*Plan, string, error) {
	if !run.valid(ctx) || approval == uuid.Nil {
		return nil, "", ErrDenied
	}
	row, goals, err := loadPlan(o.registry.db.WithContext(ctx), run)
	if err != nil {
		return nil, "", err
	}
	for _, g := range goals {
		task, err := findTask(o.registry.db.WithContext(ctx), run, row.UUID, g, false)
		if err != nil {
			return nil, "", err
		}
		if task.Status == "awaiting_approval" && task.ApprovalUUID != nil && *task.ApprovalUUID == approval &&
			task.ConsumedAt == nil && time.Now().Before(task.ExpiresAt) {
			return describe(row.UUID, goals), g.ID, nil
		}
	}
	return nil, "", ErrDenied
}
