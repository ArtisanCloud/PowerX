package bootstrap

import (
	"context"
	"database/sql"
	"errors"
	"reflect"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	agentsvc "github.com/ArtisanCloud/PowerX/internal/service/agent"
	authz "github.com/ArtisanCloud/PowerX/internal/service/agent_authz"
	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	adapter "github.com/ArtisanCloud/PowerX/internal/service/agent_routing/spustatus"
	catalog "github.com/ArtisanCloud/PowerX/internal/service/capability_registry"
	"github.com/ArtisanCloud/PowerX/pkg/auth"
	reg "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	iam "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/iam"
	baseline "github.com/ArtisanCloud/PowerX/pkg/corex/iam/authorizationbaseline"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrSPUDefaultsAdmin = errors.New("请由当前租户的 Root 管理员启用商品查询。")
	errDefaultsSetup    = errors.New("商品查询尚未启用。请核对当前安装、两项查询技能和已批准的商品范围。")
	errProductAccess    = errors.New("预设成员无法查看商品。请先核对成员状态和原有商品查看权限。")
	errDefaultsConflict = errors.New("商品查询授权已撤回或发生变化。请先核对成员和智能体的授权，原设置已保留。")
)

// UpdateSPUAgent applies the same checks when the management page saves
// other changes together with the switch from disabled to active.
func (s StatusAdmission) UpdateSPUAgent(ctx context.Context, env string, ag *agentmodel.Agent, patch agentsvc.AgentPatch) (*agentmodel.Agent, error) {
	if ag == nil || ag.Status == agentmodel.AgentStatusActive || patch.Status == nil || *patch.Status != agentmodel.AgentStatusActive {
		return nil, nil
	}
	var updated *agentmodel.Agent
	_, err := s.enableSPUDefaults(ctx, env, ag, patch.CallerPluginID, func(tx *gorm.DB) error {
		var err error
		updated, err = agentsvc.NewAgentService(tx).Update(ctx, env, ag.TenantUUID, ag.ID, patch)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// EnableSPUDefaults is only called by the administrative enable action. The
// caller handles ordinary agents and legacy policies when handled is false.
// Never provision from plugin sync, startup, chat or a capability invocation.
func (s StatusAdmission) EnableSPUDefaults(ctx context.Context, env string, ag *agentmodel.Agent, callerPlugin string) (handled bool, err error) {
	return s.enableSPUDefaults(ctx, env, ag, callerPlugin, nil)
}

func (s StatusAdmission) enableSPUDefaults(ctx context.Context, env string, ag *agentmodel.Agent, callerPlugin string, update func(*gorm.DB) error) (bool, error) {
	if ag == nil || ag.Key != spu.AgentKey || !ag.ManagedByPlugin || ag.OwnerPluginID == nil || *ag.OwnerPluginID != spu.Plugin || ag.TenantUUID == nil {
		return false, nil
	}
	tenant, err := uuid.Parse(*ag.TenantUUID)
	if err != nil || tenant == uuid.Nil || ag.UUID == uuid.Nil {
		return true, errDefaultsSetup
	}
	rows, err := adapter.InstallationPresets(ag.Env, tenant, ag.UUID)
	if err != nil {
		return true, errDefaultsSetup
	}
	if len(rows) == 0 {
		return false, nil
	}
	if callerPlugin != "" || s.DB == nil || env != ag.Env || reqctx.GetEnv(ctx) != env || reqctx.GetTenantUUID(ctx) != tenant.String() || !auth.IsPlatformRootSession(ctx) {
		return true, ErrSPUDefaultsAdmin
	}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// IAM synchronizes role changes at commit under its source lock.
		// Acquire it before checking the operator, member and permissions.
		if baseline.Managed(tx) {
			if err := baseline.Lock(tx); err != nil {
				return err
			}
		}
		admin, err := statusMember(ctx, tx, true)
		if err != nil || reqctx.GetClaims(ctx).UserID != admin.UserID {
			return ErrSPUDefaultsAdmin
		}
		var current agentmodel.Agent
		if tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("tenant_uuid = ? AND env = ? AND id = ? AND uuid = ? AND key = ?", tenant.String(), env, ag.ID, ag.UUID, spu.AgentKey).
			Where("managed_by_plugin = ? AND owner_plugin_id = ? AND owner_tenant_uuid = ?", true, spu.Plugin, tenant.String()).
			Take(&current).Error != nil || current.Status != ag.Status ||
			(current.Status != agentmodel.AgentStatusDisabled && current.Status != agentmodel.AgentStatusDraft && current.Status != agentmodel.AgentStatusActive) {
			return errDefaultsConflict
		}
		if update != nil {
			if err := update(tx); err != nil {
				return err
			}
			current.Status = agentmodel.AgentStatusActive
		}
		s.DB = tx
		registry, err := routing.NewRegistry(tx, routingDirectory{}, nil)
		if err != nil {
			return errDefaultsSetup
		}
		s.Registry = registry
		if err := s.enableReaders(ctx, &current, rows); err != nil {
			return err
		}
		latest, err := adapter.InstallationPresets(env, tenant, ag.UUID)
		if err != nil || !reflect.DeepEqual(rows, latest) {
			return errDefaultsConflict
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if errors.Is(err, agentsvc.ErrAgentOwnerForbidden) {
		return true, ErrSPUDefaultsAdmin
	}
	if err != nil && !errors.Is(err, ErrSPUDefaultsAdmin) && !errors.Is(err, errProductAccess) && !errors.Is(err, errDefaultsConflict) {
		return true, errDefaultsSetup
	}
	return true, err
}

func (s StatusAdmission) enableReaders(ctx context.Context, ag *agentmodel.Agent, rows []adapter.Preset) error {
	tx, tenant := s.DB, *ag.TenantUUID
	access := authz.NewService(tx)
	permissions, err := ensureReadCapabilities(ctx, tx, access, rows[0].Principal)
	if err != nil {
		return err
	}
	for _, row := range rows {
		id, err := defaultMember(tx, row)
		if err != nil {
			return err
		}
		if err := ensureReaderRole(ctx, tx, row, id, permissions); err != nil {
			return err
		}
		var grant agentmodel.AgentAccessGrant
		err = tx.Unscoped().Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("env = ? AND tenant_uuid = ? AND agent_uuid = ? AND subject_type = ? AND subject_uuid = ?",
				ag.Env, tenant, ag.UUID, agentmodel.AgentAccessGrantSubjectMember, row.Member.String()).Take(&grant).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			err = access.CreateAgentAccessGrants(ctx, ag.Env, tenant, ag.UUID, reqctx.GetUserUUID(ctx), []authz.AgentAccessGrantInput{{
				SubjectType: agentmodel.AgentAccessGrantSubjectMember, SubjectUUID: row.Member.String(), Enabled: true,
			}})
		}
		if err != nil || !presetReady(tx, row.Principal, id, row.Reference, nil) {
			return errDefaultsConflict
		}
	}
	if ag.Status != agentmodel.AgentStatusActive {
		if err := agentsvc.NewAgentService(tx).SetStatus(ctx, ag.Env, ag.TenantUUID, ag.ID, agentmodel.AgentStatusActive); err != nil {
			return errDefaultsSetup
		}
	}
	// Reuse the admission review on the same transaction. Both definitions,
	// merged routes, registrations and the running executable must still match.
	s.SkillID = spu.ListSkill
	plan, err := s.plan(ctx, spu.ListImage)
	if err != nil || plan.Stage != "active" || plan.Agent != ag.UUID.String() || plan.Version != spu.ListVersion {
		return errDefaultsSetup
	}
	for _, p := range rows {
		if p.Installation != plan.Installation || p.Revision != plan.Revision || p.Implementation != plan.Implementation {
			return errDefaultsSetup
		}
	}
	return nil
}

func ensureReadCapabilities(ctx context.Context, tx *gorm.DB, access *authz.Service, p adapter.Principal) ([]uint64, error) {
	var permissions []uint64
	var missing []authz.AgentGrantInput
	for _, skill := range []string{spu.Skill, spu.ListSkill} {
		spec, ok := spu.ForSkill(skill, spu.ListVersion)
		if !ok {
			return nil, errDefaultsSetup
		}
		for _, op := range spec.Operations() {
			var perm iam.Permission
			var record reg.CapabilityRecord
			id, err := catalog.SPUPermission(ctx, tx, op)
			if err != nil || tx.Select("id").Where("permission_uuid = ?", id).Take(&perm).Error != nil ||
				tx.Where("capability_id = ? AND status = ?", op.ID, "published").Take(&record).Error != nil || !op.Matches(&record) {
				return nil, errDefaultsSetup
			}
			permissions = append(permissions, perm.ID)
			var grant agentmodel.AgentCapabilityGrant
			err = tx.Unscoped().Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("env = ? AND tenant_uuid = ? AND agent_uuid = ? AND capability_uuid = ? AND permission_code = ?",
					p.Env, p.Tenant.String(), p.Agent, record.UUID, op.Permission()).Take(&grant).Error
			switch {
			case errors.Is(err, gorm.ErrRecordNotFound):
				missing = append(missing, authz.AgentGrantInput{CapabilityUUID: record.UUID, PermissionCode: op.Permission(), Enabled: true})
			case err != nil || grant.DeletedAt.Valid || grant.Status != agentmodel.AgentCapabilityGrantStatusEnabled ||
				grant.PluginID != spu.Plugin || grant.CapabilityID != op.ID:
				return nil, errDefaultsConflict
			}
		}
	}
	if len(missing) != 0 {
		if err := access.CreateAgentGrants(ctx, p.Env, p.Tenant.String(), p.Agent, reqctx.GetUserUUID(ctx), missing); err != nil {
			return nil, errDefaultsConflict
		}
	}
	return permissions, nil
}
