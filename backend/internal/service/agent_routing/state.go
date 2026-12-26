package agent_routing

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	q "github.com/ArtisanCloud/PowerX/pkg/corex/agent/requirements"
	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Projection is the complete public allowlist. In particular, an approval,
// provider text, task parameters, object UUIDs and private evidence stay out.
type Projection struct {
	Products *r.Products `json:"products,omitempty"`
	Goal     string      `json:"goal"`
	Status   string      `json:"status"`
	Reason   string      `json:"reason"`
	Value    string      `json:"value,omitempty"`
	Version  uint64      `json:"version"`
}

type Event struct {
	Cursor uint64 `json:"cursor"`
	Projection
}

type storedReceipt struct {
	Checked *q.CheckedStep `json:",omitempty"`
	Receipt Receipt
	Public  string
}

func project(task *m.RoutingTask) Projection {
	p := Projection{Goal: task.GoalID, Status: task.Status, Reason: task.ReasonCode, Version: task.Version}
	if task.Status == "completed" {
		var result storedReceipt
		if json.Unmarshal(task.Receipt, &result) == nil {
			p.Value, p.Products = result.Public, result.Receipt.Products
		}
	}
	return p
}

func goalDigest(run Run, id uuid.UUID, g goal) (string, error) {
	return digest([]any{"routing.approval/v1", run.Scope, run.Subject, run.Session, run.Message, run.ID, run.Revision, run.Snapshot, id, g})
}

func saveTasks(tx *gorm.DB, run Run, plan *m.RoutingPlan, goals []goal) error {
	for _, g := range goals {
		expires := plan.Deadline
		if limit := time.Now().UTC().Add(15 * time.Minute); limit.Before(expires) {
			expires = limit
		}
		row := &m.RoutingTask{TenantUUID: run.Tenant, Env: run.Env, PlanUUID: plan.UUID, GoalID: g.ID,
			Version: 1, Status: g.Decision.Outcome, ReasonCode: g.Decision.ReasonCode, ExpiresAt: expires}
		row.UUID = uuid.New()
		hash, err := goalDigest(run, row.UUID, g)
		if err != nil {
			return err
		}
		row.Digest = hash
		if g.Decision.Outcome == "selected" {
			row.Status, row.ReasonCode = "ready", "routing.selected"
		}
		if err := tx.Create(row).Error; err != nil {
			return err
		}
		if err := appendEvent(tx, row); err != nil {
			return err
		}
	}
	return nil
}

func appendEvent(tx *gorm.DB, row *m.RoutingTask) error {
	// PostgreSQL sequences allocate IDs before commit. Serialize appends for
	// a single plan so a later cursor cannot hide an earlier, uncommitted event.
	var plan m.RoutingPlan
	if err := tx.Select("id").Where("tenant_uuid = ? AND env = ? AND uuid = ?", row.TenantUUID, row.Env, row.PlanUUID).
		Clauses(clause.Locking{Strength: "UPDATE"}).Take(&plan).Error; err != nil {
		return err
	}
	raw, err := json.Marshal(project(row))
	if err != nil {
		return err
	}
	return tx.Create(&m.RoutingEvent{TenantUUID: row.TenantUUID, Env: row.Env, PlanUUID: row.PlanUUID,
		TaskUUID: row.UUID, Version: row.Version, Projection: raw}).Error
}

func taskQuery(tx *gorm.DB, run Run, plan uuid.UUID) *gorm.DB {
	return tx.Where("tenant_uuid = ? AND env = ? AND plan_uuid = ?", run.Tenant, run.Env, plan)
}

func findTask(tx *gorm.DB, run Run, plan uuid.UUID, g goal, lock bool) (*m.RoutingTask, error) {
	var task m.RoutingTask
	q := taskQuery(tx, run, plan).Where("goal_id = ?", g.ID)
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := q.Take(&task).Error; err != nil {
		return nil, err
	}
	d, err := goalDigest(run, task.UUID, g)
	if err != nil || d != task.Digest {
		return nil, ErrDenied
	}
	return &task, nil
}

func transition(tx *gorm.DB, task *m.RoutingTask, status, reason string) error {
	task.Status, task.ReasonCode = status, "routing."+reason
	result := tx.Model(&m.RoutingTask{}).Where("uuid = ? AND tenant_uuid = ? AND env = ? AND version = ?",
		task.UUID, task.TenantUUID, task.Env, task.Version).Updates(map[string]any{
		"version": task.Version + 1, "status": status, "reason_code": task.ReasonCode, "confirmed_at": task.ConfirmedAt,
		"consumed_at": task.ConsumedAt, "approval_uuid": task.ApprovalUUID, "operation": task.Operation,
		"receipt": datatypes.JSON(task.Receipt),
	})
	if result.Error != nil || result.RowsAffected != 1 {
		return ErrConflict
	}
	task.Version++
	return appendEvent(tx, task)
}

func terminal(status string) bool {
	return slices.Contains([]string{"completed", "skipped", "blocked", "no_match", "clarify", "denied"}, status)
}

func (o *Router) read(ctx context.Context, run Run, id uuid.UUID) (*m.RoutingPlan, []goal, error) {
	if !run.Scope.valid(ctx) || run.Subject == "" || Subject(ctx) != run.Subject {
		return nil, nil, ErrDenied
	}
	row, goals, err := loadPlan(o.registry.db.WithContext(ctx), run)
	if err != nil || row.UUID != id {
		return nil, nil, ErrDenied
	}
	return row, goals, nil
}

// Replaying a private skill result requires a fresh disclosure check, not
// a new execution or a fresh model decision. Public legacy receipts retain
// their original behavior. A failed check never returns the stored value.
func (o *Router) replay(ctx context.Context, run Run, goals []goal, p Projection) (Projection, error) {
	if p.Value == "" && p.Products == nil {
		return p, nil
	}
	i := slices.IndexFunc(goals, func(g goal) bool { return g.ID == p.Goal })
	if i < 0 {
		return Projection{}, ErrDenied
	}
	g := goals[i]
	if p.Products != nil {
		if g.SkillPin == "" || g.Decision.Target == nil || g.Decision.Target.ID != spu.ListRead ||
			g.CountOnly != p.Products.CountOnly || !p.Products.Valid() || p.Status != "completed" {
			return Projection{}, ErrDenied
		}
	}
	if g.SkillPin == "" {
		return p, nil
	}
	guard, ok := o.host.(interface {
		CheckDisclosure(context.Context, Call) error
	})
	if !ok || g.Decision.Target == nil {
		return Projection{}, ErrDenied
	}
	db := o.registry.db.WithContext(ctx)
	live, _, err := o.registry.open(ctx, db, run.Scope, &g.Pin)
	if err != nil || len(live) != 1 || live[0].actor != run.Subject || !live[0].contains(g.Decision.RouteID) {
		return Projection{}, ErrDenied
	}
	if _, err := o.liveGoal(ctx, db, run, &live[0], g); err != nil {
		return Projection{}, ErrDenied
	}
	res, err := live[0].resource(*g.Decision.Target)
	if err != nil || res.SkillPin != g.SkillPin || guard.CheckDisclosure(ctx, Call{Run: run, Goal: g.ID, Resource: res, Object: g.Object, Inputs: g.Inputs}) != nil {
		return Projection{}, ErrDenied
	}
	return p, nil
}

// History is also the catch-up path for reconnects. It cannot call a tool.
func (o *Router) History(ctx context.Context, run Run, id uuid.UUID, after uint64) ([]Event, error) {
	_, goals, err := o.read(ctx, run, id)
	if err != nil {
		return nil, err
	}
	var rows []m.RoutingEvent
	if err := taskQuery(o.registry.db.WithContext(ctx), run, id).Where("id > ?", after).Order("id ASC").Limit(256).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]Event, 0, len(rows))
	for _, row := range rows {
		var evt Event
		if json.Unmarshal(row.Projection, &evt.Projection) != nil {
			return nil, ErrDependency
		}
		evt.Projection, err = o.replay(ctx, run, goals, evt.Projection)
		if err != nil {
			return nil, err
		}
		evt.Cursor = row.ID
		out = append(out, evt)
	}
	return out, nil
}

func (o *Router) Current(ctx context.Context, run Run, id uuid.UUID) ([]Projection, error) {
	_, goals, err := o.read(ctx, run, id)
	if err != nil {
		return nil, err
	}
	var tasks []m.RoutingTask
	if err := taskQuery(o.registry.db.WithContext(ctx), run, id).Order("goal_id ASC").Find(&tasks).Error; err != nil || len(tasks) != len(goals) {
		return nil, ErrDependency
	}
	out := make([]Projection, 0, len(tasks))
	for _, task := range tasks {
		p, err := o.replay(ctx, run, goals, project(&task))
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// Confirmation is a user decision bound to an exact server-side prompt.
// Callers never supply a new object, parameters, policy or actor on resume.
type Confirmation struct {
	Task    uuid.UUID
	Version uint64
}

func (o *Router) Pending(ctx context.Context, run Run, planID uuid.UUID, goalID string) (Confirmation, error) {
	_, goals, err := o.read(ctx, run, planID)
	if err != nil {
		return Confirmation{}, err
	}
	for _, g := range goals {
		if g.ID == goalID {
			task, err := findTask(o.registry.db.WithContext(ctx), run, planID, g, false)
			if err != nil || task.Status != "awaiting_confirmation" || !time.Now().Before(task.ExpiresAt) {
				return Confirmation{}, ErrDenied
			}
			return Confirmation{Task: task.UUID, Version: task.Version}, nil
		}
	}
	return Confirmation{}, ErrDenied
}

func (o *Router) Confirm(ctx context.Context, run Run, id uuid.UUID, prompt Confirmation, accept bool) error {
	_, goals, err := o.read(ctx, run, id)
	if _, service := Principal(ctx); err != nil || service || !run.valid(ctx) || prompt.Task == uuid.Nil {
		return ErrDenied
	}
	return o.registry.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row m.RoutingTask
		if err := taskQuery(tx, run, id).Where("uuid = ?", prompt.Task).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&row).Error; err != nil {
			return ErrDenied
		}
		if row.Version != prompt.Version || row.Status != "awaiting_confirmation" || row.ConfirmedAt != nil || row.ConsumedAt != nil {
			return ErrConflict
		}
		now := time.Now().UTC()
		if !now.Before(row.ExpiresAt) {
			return ErrDenied
		}
		for _, g := range goals {
			if g.ID == row.GoalID {
				d, err := goalDigest(run, row.UUID, g)
				if err != nil || d != row.Digest || g.Decision.Policy == nil || !g.Decision.Policy.Confirmation {
					return ErrDenied
				}
				if !accept {
					return transition(tx, &row, "denied", "confirmation_rejected")
				}
				row.ConfirmedAt = &now
				return transition(tx, &row, "ready", "confirmed")
			}
		}
		return ErrDenied
	})
}

var ErrAwaitApproval = errors.New("routing.awaiting_approval")
