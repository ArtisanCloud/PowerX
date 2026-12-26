package agent_routing

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	q "github.com/ArtisanCloud/PowerX/pkg/corex/agent/requirements"
)

// A missing or hidden candidate cannot justify a diagnosis of L5. Keep all
// source items even if no executable node survived selection.
func unmatchedCoverage(run Run, rec *intakeRecord, outcome string) *q.BoundCoverage {
	if len(rec.Active) == 0 {
		return nil
	}
	status, reason := "blocked", "unavailable"
	if outcome == "clarify" {
		status, reason = "needs_input", "ambiguous"
	}
	report := &q.BoundCoverage{Snapshot: run.Snapshot, Counts: map[string]int{status: len(rec.Active)}, Steps: []q.BoundStep{{Node: "goal_01"}}}
	for _, f := range rec.Active {
		report.Items = append(report.Items, q.Decision{ID: f.ID.String(), StartByte: f.Start, EndByte: f.End, Status: status, Reason: reason})
	}
	return report
}

// CoverageProvider runs inside Core, after candidate authorization and before
// inspectors or resolvers. It may only narrow an existing proposal. A provider
// must cover the whole plan or fail closed. It receives no invocation handles.
type CoverageProvider func(context.Context, Run, q.Intake, string, []CoverageTarget) (q.BindingPlan, error)

type CoverageTarget struct {
	Goal, Route, Target, Version, SkillPin string
	Inputs                                 json.RawMessage
}

func (o *Router) bindCoverage(ctx context.Context, run Run, req Request, rec *intakeRecord, ps []proposal, opts map[string]option, ranking bool) (*q.BoundCoverage, error) {
	if !ranking && o.options.Coverage == nil {
		return nil, nil
	} // legacy contracts
	nodes := make([]q.Node, len(ps))
	targets := make([]CoverageTarget, len(ps))
	for i, p := range ps {
		if len(p.Routes) != 1 {
			return nil, ErrDenied
		}
		opt, ok := opts[p.Routes[0]]
		if !ok || !o.refresh(ctx, run, &opt) {
			return nil, ErrDenied
		}
		goalID := fmt.Sprintf("goal_%02d", i+1)
		nodes[i] = q.Node{ID: goalID, DependsOn: p.DependsOn, ReadOnly: resumableRead(opt)}
		raw, err := json.Marshal(p.Inputs)
		if err != nil {
			return nil, err
		}
		target := CoverageTarget{Goal: goalID, Route: opt.ID, Inputs: raw}
		if res, err := opt.target(""); err == nil {
			target.Target, target.Version, target.SkillPin = res.Target.ID, res.Binding.Version, res.SkillPin
		}
		targets[i] = target
	}
	var plan q.BindingPlan
	if ranking && o.options.Coverage == nil {
		plan = productCoverage(run, rec, targets[0], ps[0].Inputs)
	} else {
		in := rec.Intake
		if in.Target != nil {
			target := *in.Target
			in.Target = &target
		}
		if in.Previous != nil {
			previous := *in.Previous
			in.Previous = &previous
		}
		in.Active = slices.Clone(in.Active)
		in.Changes = slices.Clone(in.Changes)
		var err error
		plan, err = o.options.Coverage(ctx, run, in, req.Text, slices.Clone(targets))
		if err != nil {
			return nil, err
		}
	}
	if ctx.Err() != nil || len(plan.Steps) != len(targets) {
		return nil, ErrDenied
	}
	for i, step := range plan.Steps {
		for _, use := range step.Uses {
			// Resolver alternatives cannot claim an executable reader before
			// resolution. Only a direct pinned target can consume a capability input.
			if use.Kind == "capability" && (targets[i].Target == "" || targets[i].Target != use.Ref || targets[i].Version != use.Version) {
				return nil, ErrDenied
			}
		}
	}
	return q.Bind(rec.Intake, run.Snapshot, nodes, plan)
}
