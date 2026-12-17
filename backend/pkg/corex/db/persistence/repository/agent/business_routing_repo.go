package agent

import (
	"context"
	"errors"

	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrRoutingConflict = errors.New("routing.generation_conflict")

// RoutingRepository cannot query unscoped history. Callers supply the same
// transaction for dependency checks and the final compare-and-set.
type RoutingRepository struct {
	db     *gorm.DB
	tenant uuid.UUID
	env    string
}

func NewRoutingRepository(ctx context.Context, db *gorm.DB, tenant uuid.UUID, env string) *RoutingRepository {
	return &RoutingRepository{db: db.WithContext(ctx), tenant: tenant, env: env}
}

func (r *RoutingRepository) scoped() *gorm.DB {
	return r.db.Where("tenant_uuid = ? AND env = ?", r.tenant, r.env)
}

func (r *RoutingRepository) Revision(id uuid.UUID) (*m.RoutingRevision, error) {
	var row m.RoutingRevision
	err := r.scoped().Where("uuid = ?", id).Take(&row).Error
	return &row, err
}

func (r *RoutingRepository) FindRevision(kind string, source uuid.UUID, namespace string, revision int64) (*m.RoutingRevision, error) {
	var row m.RoutingRevision
	err := r.scoped().Where("source_kind = ? AND source_uuid = ? AND namespace = ? AND revision = ?", kind, source, namespace, revision).Take(&row).Error
	return &row, err
}

func (r *RoutingRepository) InsertRevision(row *m.RoutingRevision) error {
	row.TenantUUID, row.Env, row.UUID = r.tenant, r.env, uuid.New()
	return r.db.Clauses(clause.OnConflict{DoNothing: true}).Create(row).Error
}

func (r *RoutingRepository) Binding(agent uuid.UUID, lock bool) (*m.RoutingBinding, error) {
	var row m.RoutingBinding
	q := r.scoped().Where("agent_uuid = ?", agent)
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	err := q.Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &m.RoutingBinding{TenantUUID: r.tenant, Env: r.env, AgentUUID: agent, Active: datatypes.JSON("{}")}, nil
	}
	return &row, err
}

func (r *RoutingRepository) StoreBinding(row *m.RoutingBinding, actor string, active []byte) error {
	if row.ID == 0 {
		row.UUID, row.Active, row.ChangedBy, row.Generation = uuid.New(), active, actor, 1
		row.TenantUUID, row.Env = r.tenant, r.env
		return routingCAS(r.db.Clauses(clause.OnConflict{DoNothing: true}).Create(row))
	}
	return routingCAS(r.scoped().Model(&m.RoutingBinding{}).
		Where("agent_uuid = ? AND uuid = ? AND generation = ?", row.AgentUUID, row.UUID, row.Generation).
		Updates(map[string]any{"generation": row.Generation + 1, "active": datatypes.JSON(active), "changed_by": actor}))
}

func (r *RoutingRepository) Override(namespace string, lock bool) (*m.RoutingOverride, error) {
	var row m.RoutingOverride
	q := r.scoped().Where("namespace = ?", namespace)
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	err := q.Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &m.RoutingOverride{TenantUUID: r.tenant, Env: r.env, Namespace: namespace}, nil
	}
	return &row, err
}

func (r *RoutingRepository) StoreOverride(row *m.RoutingOverride) error {
	if row.ID == 0 {
		row.TenantUUID, row.Env, row.UUID, row.Generation = r.tenant, r.env, uuid.New(), 1
		return routingCAS(r.db.Clauses(clause.OnConflict{DoNothing: true}).Create(row))
	}
	return routingCAS(r.scoped().Model(&m.RoutingOverride{}).
		Where("namespace = ? AND uuid = ? AND generation = ?", row.Namespace, row.UUID, row.Generation).
		Updates(map[string]any{"generation": row.Generation + 1, "epoch": row.Epoch, "constraints": row.Constraints, "changed_by": row.ChangedBy}))
}

func routingCAS(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrRoutingConflict
	}
	return nil
}
