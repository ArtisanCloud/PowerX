package agent_routing

import (
	"context"

	q "github.com/ArtisanCloud/PowerX/pkg/corex/agent/requirements"
	contract "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ReplyCoverage freezes only public categories. Older plans and inaccessible
// records keep the existing business reply without invented assessments.
func (o *Router) ReplyCoverage(ctx context.Context, run Run, plan uuid.UUID) []contract.RequirementResult {
	_, goals, err := o.read(ctx, run, plan)
	if err != nil || goals[0].Intake == nil || goals[0].Intake.Coverage == nil {
		return nil
	}
	report, err := o.verifyGoals(ctx, run, plan, goals)
	if err != nil || len(report.Items) > 64 {
		return nil
	}
	rec := goals[0].Intake
	out := make([]contract.RequirementResult, 0, len(report.Items))
	for i, v := range report.Items {
		f, d := rec.Active[i], rec.Coverage.Items[i]
		item := contract.RequirementResult{Role: "requirement", Stage: "blocked", Result: "unknown", Earlier: f.Message != rec.Message, Optional: f.Necessity == "optional"}
		switch f.Kind {
		case "scope", "window", "order", "limit":
			item.Role = f.Kind
		}
		switch d.Status {
		case "ready":
			item.Stage = "ready"
		case "needs_input":
			item.Stage = "input"
		case "needs_extension":
			item.Stage = "unsupported"
		case "not_applicable":
			item.Stage = "excluded"
		case "blocked":
			switch d.Reason {
			case "dependency":
				item.Stage = "dependency"
			case "missing_data":
				item.Stage = "missing"
			case "conflict":
				item.Stage = "conflict"
			}
		}
		switch v.Usage {
		case "applied":
			item.Result = "unchecked"
			if v.Outcome == "satisfied" {
				item.Result = "met"
			} else if v.Outcome == "unsatisfied" {
				item.Result = "unmet"
			}
		case "not_applied":
			item.Result = "unused"
		case "not_applicable":
			item.Result = "excluded"
		}
		out = append(out, item)
	}
	return out
}

// TraceGaps restricts diagnostics to the original owner's Root trace.
// Validate the frozen plan and task digests without executing a plugin.
func TraceGaps(ctx context.Context, db *gorm.DB, run Run) []q.Gap {
	if db == nil || !reqctx.IsRoot(ctx) || !run.Scope.valid(ctx) || run.Subject == "" || reqctx.GetUserUUID(ctx) != run.Subject {
		return nil
	}
	tx := db.WithContext(ctx)
	plan, goals, err := loadPlan(tx, run)
	if err != nil || goals[0].Intake == nil {
		return nil
	}
	rec := goals[0].Intake
	if rec.Coverage == nil || rec.ActorHash != actorHash(ctx, run) {
		return nil
	}
	for _, g := range goals {
		if _, err := findTask(tx, run, plan.UUID, g, false); err != nil {
			return nil
		}
	}
	return q.RedactedGaps(rec.Intake, rec.Coverage)
}
