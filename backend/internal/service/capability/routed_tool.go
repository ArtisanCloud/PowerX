package capability

import (
	"context"
	"database/sql"
	"errors"
	"time"

	contract "github.com/ArtisanCloud/PowerX/internal/contract/capability"
	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	model "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"gorm.io/gorm"
)

// PublishInitialSPUStatus 首次接入时将固定工具合同与租户定义放在同一事务。
// 不更新已有合同。回调失败时不发送发布事件，保留管理员原有的草稿及绑定。
func (s *ContractService) PublishInitialSPUStatus(ctx context.Context, bind func(*gorm.DB, *Contract) error) error {
	return s.PublishSPU(ctx, spu.Skill, spu.Version, bind)
}

func (s *ContractService) PublishSPU(ctx context.Context, skill, version string, bind func(*gorm.DB, *Contract) error) error {
	spec, ok := spu.ForSkill(skill, version)
	if !ok {
		return ErrValidation
	}
	tenant := reqctx.GetTenantUUID(ctx)
	if s == nil || s.db == nil || s.validator == nil || !reqctx.IsRoot(ctx) || tenant == "" || bind == nil {
		return ErrValidation
	}
	var afterCommit func() error
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		service := NewContractService(tx, s.validator, s.audit)
		c := contract.SPUDraft(tenant, spec)
		if _, err := service.contractRepo.FindByKeyVersion(ctx, tenant, spec.Read, c.Version, false); !errors.Is(err, gorm.ErrRecordNotFound) {
			if err == nil {
				return gorm.ErrDuplicatedKey
			}
			return err
		}
		if _, _, err := service.UpsertDraft(ctx, &ContractUpsertInput{
			TenantUUID: tenant, CapabilityKey: c.CapabilityKey, Version: c.Version, ProviderID: c.ProviderID,
			DisplayName: c.DisplayName, SecurityScope: c.SecurityScope, ToolGrantRequired: c.ToolGrantRequired,
			TransportProfiles: c.TransportProfiles, TransportPreferences: c.TransportPreferences, IOSchemas: c.IOSchemas, ErrorTaxonomy: c.ErrorTaxonomy,
		}); err != nil {
			return err
		}
		published, _, err := service.publishContract(ctx, &PublishInput{TenantUUID: tenant, CapabilityKey: c.CapabilityKey,
			Version: c.Version, EffectiveAt: time.Now().UTC()}, func(ctx context.Context, _ *gorm.DB, entity *model.CapabilityContract, event string, payload map[string]any) error {
			afterCommit = func() error { return s.emitAuditAndEvent(ctx, s.db, entity, event, payload) }
			return nil
		})
		if err != nil {
			return err
		}
		return bind(tx, published)
	}, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return err
	}
	return afterCommit()
}
