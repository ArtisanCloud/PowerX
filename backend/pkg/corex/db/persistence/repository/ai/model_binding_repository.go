package ai

import (
	"context"
	"errors"

	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/ai"
	base "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrBindingConflict = errors.New("ai.binding.version_conflict")

type ModelBindingRepository interface {
	List(ctx context.Context, tenant, env, provider, connection, modality string) ([]m.ModelBinding, error)
	BySelector(ctx context.Context, tenant, env, provider, connection, app, modality, model string) ([]m.ModelBinding, error)
	Save(ctx context.Context, row *m.ModelBinding) error
}

type modelBindingRepoImpl struct {
	*base.BaseRepository[m.ModelBinding]
}

func NewModelBindingRepository(db *gorm.DB) ModelBindingRepository {
	return &modelBindingRepoImpl{base.NewBaseRepository[m.ModelBinding](db)}
}

func (r *modelBindingRepoImpl) scoped(ctx context.Context, tenant, env string) *gorm.DB {
	return r.DB.WithContext(ctx).Model(&m.ModelBinding{}).
		Select("uuid", "provider", "connection_uuid", "app", "modality", "model", "version", "enabled", "defaults", "policy").
		Where("tenant_uuid = ? AND env = ?", tenant, env)
}

// BySelector 只取同一用途下的精确 ID。没有连接限定符时两条记录已足以证明歧义。
func (r *modelBindingRepoImpl) BySelector(ctx context.Context, tenant, env, provider, connection, app, modality, model string) ([]m.ModelBinding, error) {
	q := r.scoped(ctx, tenant, env).Where("provider = ? AND app = ? AND modality = ? AND model = ?", provider, app, modality, model)
	if connection != "" {
		q = q.Where("connection_uuid = ?", connection)
	}
	var rows []m.ModelBinding
	err := q.Limit(2).Find(&rows).Error
	return rows, err
}

// List 必须指定租户和规范环境。可选条件只用于缩小范围。
func (r *modelBindingRepoImpl) List(ctx context.Context, tenant, env, provider, connection, modality string) ([]m.ModelBinding, error) {
	q := r.scoped(ctx, tenant, env)
	if provider != "" {
		q = q.Where("provider = ?", provider)
	}
	if connection != "" {
		q = q.Where("connection_uuid = ?", connection)
	}
	if modality != "" {
		q = q.Where("modality = ?", modality)
	}
	rows := []m.ModelBinding{}
	err := q.Order("provider, connection_uuid, app, modality, model").Find(&rows).Error
	return rows, err
}

// Save 使用完整作用域与客户端读取的版本做比较更新，禁止跨连接覆盖。
func (r *modelBindingRepoImpl) Save(ctx context.Context, row *m.ModelBinding) error {
	db := r.DB.WithContext(ctx)
	if row.Version == 0 {
		row.UUID = uuid.New()
		row.Version = 1
		result := db.Clauses(clause.OnConflict{DoNothing: true}).Create(row)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrBindingConflict
		}
		return nil
	}
	q := db.Model(&m.ModelBinding{}).Where("tenant_uuid = ? AND env = ? AND provider = ? AND connection_uuid = ? AND app = ? AND modality = ? AND model = ? AND version = ?", row.TenantUUID, row.Env, row.Provider, row.ConnectionUUID, row.App, row.Modality, row.Model, row.Version)
	result := q.Updates(map[string]any{"enabled": row.Enabled, "version": row.Version + 1, "policy": row.Policy, "defaults": row.Defaults})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrBindingConflict
	}
	row.Version++
	return nil
}
