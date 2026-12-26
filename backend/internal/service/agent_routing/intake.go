package agent_routing

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	q "github.com/ArtisanCloud/PowerX/pkg/corex/agent/requirements"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/agent"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Session admissions have a stable message ID, including across a reconnect.
// Other callers can deliberately run separate plans over the same source.
func (o *Router) PlanSession(ctx context.Context, run Run, req Request, choose Selector) (*Plan, bool, error) {
	return o.plan(ctx, run, req, choose, true)
}

type intakeRecord struct {
	q.Intake
	ActorHash string
	Coverage  *q.BoundCoverage `json:",omitempty"`
	// Authenticated immediately preceding proposal. Never persist a chain of plans.
	priorRank *goal
}

func actorHash(ctx context.Context, run Run) string {
	hash, _ := digest([]any{run.Scope, run.Session, run.Subject, reqctx.GetMemberUUID(ctx), reqctx.GetMemberID(ctx)})
	return hash
}

func sessionPlans(tx *gorm.DB, run Run) *gorm.DB {
	return tx.Where("tenant_uuid = ? AND env = ? AND session_uuid = ? AND subject = ?", run.Tenant, run.Env, run.Session, run.Subject)
}

// The existing plan claim owns the intake throughout its lifetime. During
// planning there are no executable goals. Once ready, the record is stored
// once, with its digest bound to every task, including approvals.
func claimIntake(ctx context.Context, tx *gorm.DB, run Run, req Request, row *m.RoutingPlan, session bool) (*intakeRecord, error) {
	// Serialize previous-turn selection and insertion only. No external work
	// or model calls under the binding lock.
	if _, err := repo.NewRoutingRepository(ctx, tx, run.Tenant, run.Env).Binding(run.Agent, true); err != nil {
		return nil, err
	}
	var claimedID m.RoutingPlan
	existing := tx.Select("id").Where("tenant_uuid=? AND env=? AND run_uuid=? AND revision_uuid=?", run.Tenant, run.Env, run.ID, run.Revision).Limit(1).Find(&claimedID)
	if existing.Error != nil {
		return nil, existing.Error
	}
	if existing.RowsAffected > 0 {
		return nil, ErrConflict
	}
	if session {
		var duplicate m.RoutingPlan
		result := sessionPlans(tx, run).Select("id").Where("agent_uuid = ? AND message_uuid = ? AND run_uuid <> ?", run.Agent, run.Message, run.ID).Limit(1).Find(&duplicate)
		if result.Error != nil {
			return nil, result.Error
		}
		if result.RowsAffected != 0 {
			return nil, ErrConflict
		}
	}
	rec := &intakeRecord{Intake: *q.NewIntake(row.UUID, run.Message, row.RequestHash), ActorHash: actorHash(ctx, run)}
	if req.Action != nil {
		if req.Text != "" {
			return nil, ErrDenied
		}
		if err := rec.CaptureForm(slices.Collect(maps.Keys(req.Action.Inputs))); err != nil {
			return nil, err
		}
	} else {
		var prev m.RoutingPlan
		if err := sessionPlans(tx, run).Order("id DESC").Limit(1).Find(&prev).Error; err != nil {
			return nil, err
		}
		prior, goals, previous, err := previousIntake(tx, run, prev, rec.ActorHash)
		if err != nil {
			return nil, err
		}
		answer := false
		if prior != nil && len(goals) == 1 && goals[0].ResumeRoute != "" && len(goals[0].Missing) == 1 && goals[0].Decision.Outcome == "clarify" {
			text := strings.TrimSpace(req.Text)
			answer = shortIdentifier.MatchString(text) || strings.HasPrefix(text, goals[0].Missing[0]+"=")
		}
		if strings.TrimSpace(req.Text) == "撤回上一条" && prior != nil && prior.Previous != nil {
			var ancestor m.RoutingPlan
			if err := sessionPlans(tx, run).Where("agent_uuid=? AND uuid=? AND id < ?", run.Agent, *prior.Previous, prev.ID).Take(&ancestor).Error; err != nil {
				return nil, ErrDenied
			}
			before, _, _, err := previousIntake(tx, run, ancestor, rec.ActorHash)
			if err != nil || before == nil {
				return nil, ErrDenied
			}
			if err := rec.UndoLast(req.Text, prior, before); err != nil {
				return nil, err
			}
		} else if err := rec.CaptureText(req.Text, prior, answer); err != nil {
			return nil, err
		}
		// Do not detach an amendment from an earlier turn that is
		// still inside the selector. The same admission can retry later.
		if prev.Status == "planning" && prev.AgentUUID == run.Agent && time.Now().Before(prev.Deadline) && rec.Kind == "unresolved" {
			return nil, ErrConflict
		}
		if prior != nil && len(goals) == 1 && goals[0].Intake.Coverage != nil && goals[0].Pin.Revision != uuid.Nil &&
			goals[0].Decision.ReasonCode == "routing.spu_list_unsupported" {
			rec.priorRank = &goals[0]
		}
		if rec.Kind == "edit" {
			for _, g := range goals {
				task, err := findTask(tx, previous, prev.UUID, g, true)
				if err != nil {
					return nil, err
				}
				switch task.Status {
				case "ready", "waiting", "awaiting_confirmation", "awaiting_approval":
					if err := transition(tx, task, "skipped", "requirement_revised"); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return nil, err
	}
	row.Goals = raw
	claimed := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(row)
	if claimed.Error != nil {
		return nil, claimed.Error
	}
	if claimed.RowsAffected != 1 {
		return nil, ErrConflict
	}
	return rec, nil
}

func previousIntake(tx *gorm.DB, run Run, row m.RoutingPlan, actor string) (*q.Intake, []goal, Run, error) {
	var previous Run
	if row.ID == 0 || row.AgentUUID != run.Agent || row.Status != "ready" || row.MessageUUID == run.Message || row.RunUUID == run.ID || !time.Now().Before(row.Deadline) {
		return nil, nil, previous, nil
	}
	previous = Run{Scope: run.Scope, ID: row.RunUUID, Revision: row.RevisionUUID, Session: row.SessionUUID, Message: row.MessageUUID, Subject: row.Subject, Snapshot: row.SnapshotUUID, Deadline: row.Deadline}
	var goals []goal
	if json.Unmarshal(row.Goals, &goals) != nil || len(goals) == 0 {
		return nil, nil, previous, ErrDenied
	}
	rec := goals[0].Intake
	if rec == nil || rec.ActorHash != actor || rec.Kind == "form" {
		return nil, nil, previous, nil
	}
	if !validIntake(&row, goals) {
		return nil, nil, previous, ErrDenied
	}
	task, err := findTask(tx, previous, row.UUID, goals[0], false)
	if err != nil {
		if err == ErrDenied {
			return nil, nil, previous, nil
		}
		return nil, nil, previous, err
	}
	if !time.Now().Before(task.ExpiresAt) {
		return nil, nil, previous, nil
	}
	return &rec.Intake, goals, previous, nil
}

func validIntake(row *m.RoutingPlan, goals []goal) bool {
	rec := goals[0].Intake
	var hash string
	if rec != nil {
		if rec.Schema != q.IntakeSchema || rec.Plan != row.UUID || rec.Message != row.MessageUUID || rec.SourceHash != row.RequestHash || rec.Revision < 1 || rec.Task == uuid.Nil {
			return false
		}
		if c := rec.Coverage; c != nil {
			if c.Snapshot != row.SnapshotUUID || len(c.Steps) != len(goals) {
				return false
			}
			for i, g := range goals {
				if c.Steps[i].Node != g.ID || (!c.Steps[i].Allowed && g.Decision.Outcome == "selected") {
					return false
				}
			}
		}
		var err error
		hash, err = digest(rec)
		if err != nil {
			return false
		}
	}
	for i, g := range goals {
		if g.IntakeHash != hash || (i > 0 && g.Intake != nil) {
			return false
		}
	}
	return true
}

// Requirements is internal. It does not project source references to history
// or accept a task identifier as proof of session ownership.
func (o *Router) Requirements(ctx context.Context, run Run, id uuid.UUID) (*q.Intake, error) {
	_, goals, err := o.read(ctx, run, id)
	if err != nil || goals[0].Intake == nil || goals[0].Intake.ActorHash != actorHash(ctx, run) {
		return nil, ErrDenied
	}
	if _, err := findTask(o.registry.db.WithContext(ctx), run, id, goals[0], false); err != nil {
		return nil, ErrDenied
	}
	return &goals[0].Intake.Intake, nil
}
