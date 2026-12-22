package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	adapter "github.com/ArtisanCloud/PowerX/internal/service/agent_routing/spustatus"
	iamsvc "github.com/ArtisanCloud/PowerX/internal/service/iam"
	iam "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/iam"
	identity "github.com/ArtisanCloud/PowerX/pkg/corex/iam"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// A separate role records the approved installation and member. It never
// supplies the underlying product permission and is not shared with a team.
func defaultRoleCode(p adapter.Principal, ref uuid.UUID) identity.RoleCode {
	raw, _ := json.Marshal([]any{p, ref})
	return identity.RoleCode("px_spu_" + spu.Digest(raw)[:40])
}

func directProductRoles(db *gorm.DB, p adapter.Principal, id uint64) *gorm.DB {
	now := time.Now().UnixMilli()
	roles := (&iam.Role{}).TableName()
	bindings := (&iam.RoleBinding{}).TableName()
	// Only direct, unconditional grants whose data scope Core understands.
	// A constrained or indirect binding must not become a tenant grant.
	return db.Table(roles+" AS r").
		Joins("JOIN "+bindings+" AS b ON b.role_id = r.id AND b.role_uuid = CAST(r.uuid AS TEXT) AND b.tenant_uuid = r.tenant_uuid").
		Where("r.deleted_at IS NULL AND r.scope = ? AND r.tenant_uuid = ?", "tenant", p.Tenant.String()).
		Where("b.subject_type = ? AND b.subject_id = ? AND b.subject_uuid = ?", iam.SubMember, id, p.Member.String()).
		Where("b.data_scope = ? AND b.scope_dim IS NULL AND b.scope_id IS NULL AND b.condition IS NULL", iam.ScopeTenant).
		Where("(b.start_at IS NULL OR b.start_at <= ?) AND (b.end_at IS NULL OR b.end_at > ?)", now, now)
}

func productPermission(roles *gorm.DB) (bool, error) {
	var count int64
	err := roles.
		Joins("JOIN "+(&iam.RolePermission{}).TableName()+" AS rp ON rp.role_id = r.id AND rp.role_uuid = r.uuid").
		Joins("JOIN "+(&iam.Permission{}).TableName()+" AS perm ON perm.id = rp.permission_id AND perm.permission_uuid = rp.permission_uuid").
		Where("perm.module = ? AND perm.resource = ? AND perm.action = ?", "product", "spu", "read").
		Where("perm.deleted_at IS NULL AND perm.source = ? AND perm.status = ? AND perm.effect = ?", "plugin:"+spu.Plugin, iam.PermissionStatusActive, "allow").
		Count(&count).Error
	return count > 0, err
}

func canReadProducts(db *gorm.DB, p adapter.Principal, id uint64) bool {
	if id == 0 {
		return false
	}
	allowed, err := productPermission(directProductRoles(db, p, id))
	if err != nil || allowed {
		return err == nil && allowed
	}

	// The plugin identity service also recognizes a live platform Root.
	// Require its actual product grant. This does not satisfy any Skill,
	// Agent or scope check, and a tenant admin or stale JWT cannot qualify.
	roles := db.Table((&iam.Role{}).TableName()+" AS r").
		Where("r.deleted_at IS NULL AND r.scope = ? AND r.tenant_uuid = ? AND r.code = ? AND r.builtin = ?",
			identity.RoleScopeSystem, "", identity.CodeSystemRoot, true).
		Where("EXISTS (?)", db.Model(&iam.Member{}).Select("1").
			Where("id = ? AND uuid = ? AND user_uuid = ? AND tenant_uuid = ? AND status = ?", id, p.Member, p.User.String(), p.Tenant.String(), 1).
			Where("user_id IN (?)", db.Model(&iam.User{}).Select("id").Where("uuid = ? AND is_root = ? AND status = ?", p.User, true, iam.UserStatusActive)))
	allowed, err = productPermission(roles)
	return err == nil && allowed
}

func presetReady(db *gorm.DB, p adapter.Principal, id uint64, ref uuid.UUID, permissions []uuid.UUID) bool {
	var count int64
	roles := directProductRoles(db, p, id).Where("r.code = ?", defaultRoleCode(p, ref))
	if len(permissions) > 0 {
		// Do not let another role mask a revoked permission in this preset.
		roles = roles.Joins("JOIN "+(&iam.RolePermission{}).TableName()+" AS rp ON rp.role_id = r.id AND rp.role_uuid = r.uuid").
			Where("rp.permission_uuid IN ?", permissions)
	}
	if roles.Count(&count).Error != nil || int(count) != max(1, len(permissions)) {
		return false
	}
	return canReadProducts(db, p, id) &&
		db.Model(&agentmodel.AgentAccessGrant{}).Where("env = ? AND tenant_uuid = ? AND agent_uuid = ?", p.Env, p.Tenant.String(), p.Agent).
			Where("subject_type = ? AND subject_uuid = ? AND status = ?", agentmodel.AgentAccessGrantSubjectMember,
				p.Member.String(), agentmodel.AgentAccessGrantStatusEnabled).Count(&count).Error == nil && count == 1
}

func defaultMember(db *gorm.DB, p adapter.Preset) (uint64, error) {
	var member iam.Member
	var user iam.User
	if db.Select("id", "user_id").Where("tenant_uuid = ? AND uuid = ? AND user_uuid = ? AND status = ?",
		p.Tenant.String(), p.Member, p.User.String(), 1).Take(&member).Error != nil ||
		db.Select("id").Where("id = ? AND uuid = ? AND status = ?", member.UserID, p.User, iam.UserStatusActive).Take(&user).Error != nil ||
		!canReadProducts(db, p.Principal, member.ID) {
		return 0, errProductAccess
	}
	return member.ID, nil
}

func ensureReaderRole(ctx context.Context, tx *gorm.DB, p adapter.Preset, memberID uint64, permissions []uint64) error {
	tenant, code := p.Tenant.String(), defaultRoleCode(p.Principal, p.Reference)
	var role iam.Role
	err := tx.Unscoped().Where("scope = ? AND tenant_uuid = ? AND code = ?", "tenant", tenant, code).Take(&role).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		scope := iamsvc.RoleContext{IsRoot: reqctx.IsRoot(ctx), TenantUUID: tenant}
		view, _, err := iamsvc.NewRoleService(tx).CreateWithPerms(ctx, scope, &iam.Role{
			Scope: "tenant", TenantUUID: tenant, Code: code, Name: "PowerXECommerce 商品只读查询",
			Description: "查询商品列表、数量和状态。商品范围遵循本次安装的授权。",
		}, permissions)
		if err != nil {
			return errDefaultsConflict
		}
		role.ID, role.UUID = view.ID, view.UUID
		actor := iamsvc.ActorContext{IsRoot: scope.IsRoot, TenantUUID: tenant}
		if err := iamsvc.NewRBACService(tx).BindRoleToMember(ctx, actor, tenant, role.ID, memberID); err != nil {
			return errDefaultsConflict
		}
	case err != nil || role.DeletedAt.Valid || role.Builtin:
		return errDefaultsConflict
	}
	// Existing assignments are immutable here. Missing links and permissions
	// are revocations, not an invitation to repair them on re-enable.
	var bindings []iam.RoleBinding
	var grants []iam.RolePermission
	if tx.Where("role_id = ? OR role_uuid = ?", role.ID, role.UUID.String()).Find(&bindings).Error != nil || len(bindings) != 1 ||
		bindings[0].SubjectUUID != p.Member.String() || bindings[0].SubjectID != memberID ||
		tx.Where("role_id = ? OR role_uuid = ?", role.ID, role.UUID).Find(&grants).Error != nil || len(grants) != len(permissions) {
		return errDefaultsConflict
	}
	var exact int64
	if tx.Table((&iam.RolePermission{}).TableName()+" AS rp").
		Joins("JOIN "+(&iam.Permission{}).TableName()+" AS perm ON rp.permission_id = perm.id AND rp.permission_uuid = perm.permission_uuid").
		Where("rp.role_id = ? AND rp.role_uuid = ? AND perm.id IN ? AND perm.deleted_at IS NULL", role.ID, role.UUID, permissions).
		Count(&exact).Error != nil || int(exact) != len(permissions) {
		return errDefaultsConflict
	}
	return nil
}
