package iam

import (
	"context"
	"errors"
	"strings"

	"github.com/ArtisanCloud/PowerX/domain/model"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam"
	baseline "github.com/ArtisanCloud/PowerX/pkg/corex/iam/authorizationbaseline"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/rootrole"

	"gorm.io/gorm"

	dbm "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/iam"
	iamrepo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/iam"
)

type RoleService struct {
	db   *gorm.DB
	repo *iamrepo.RoleRepository
}

type RoleContext struct {
	IsRoot     bool
	TenantUUID string
}

// RoleView 仅用于管理接口。租户角色返回直接分配人数，系统角色返回 null。
type RoleView struct {
	dbm.Role
	MemberCount *int64 `json:"member_count"`
}

func roleView(role dbm.Role, count int64) RoleView {
	view := RoleView{Role: role}
	if role.Scope == string(iam.RoleScopeTenant) && role.TenantUUID != "" {
		view.MemberCount = &count
	}
	return view
}

func roleContextToActor(scope RoleContext) ActorContext {
	return ActorContext{
		IsRoot:     scope.IsRoot,
		TenantUUID: scope.TenantUUID,
	}
}

func NewRoleService(db *gorm.DB) *RoleService {
	return &RoleService{db: db, repo: iamrepo.NewRoleRepository(db)}
}

type ListOpt struct {
	TenantUUID *string
	Scope      string
	Keyword    string
	Builtin    *bool
	Page       int
	Size       int
	Sort       string
}

// Create 直接用 GORM 实体；对必要字段做最小校验与修整
// Create：root 可创建 system/tenant；非 root 仅能在自己租户创建 tenant
func (s *RoleService) Create(ctx context.Context, scope RoleContext, in *dbm.Role) (*dbm.Role, error) {
	if err := authorizeRoleManagement(ctx, s.db, roleContextToActor(scope), "write"); err != nil {
		return nil, err
	}
	if strings.EqualFold(strings.TrimSpace(string(in.Code)), string(iam.CodeSystemRoot)) {
		return nil, rootrole.ErrManaged
	}
	in.Name = strings.TrimSpace(in.Name)
	in.Scope = strings.ToLower(strings.TrimSpace(in.Scope))

	ctxTenant := strings.TrimSpace(scope.TenantUUID) // 非 root 时用于约束

	switch iam.RoleScope(in.Scope) {
	case iam.RoleScopeTenant:
		// 非 root：只能在自己的租户创建；tenant_uuid 为空则用上下文补齐
		if !scope.IsRoot {
			if ctxTenant == "" {
				return nil, errors.New("tenant context required")
			}
			tenantUUID := strings.TrimSpace(in.TenantUUID)
			if tenantUUID == "" {
				tenantUUID = ctxTenant
			}
			if tenantUUID == "" || tenantUUID != ctxTenant {
				return nil, errors.New("forbidden: can only create roles in your tenant")
			}
			in.TenantUUID = tenantUUID
		} else {
			// root：要求 tenant_uuid 非空
			tenantUUID := strings.TrimSpace(in.TenantUUID)
			if tenantUUID == "" {
				return nil, errors.New("tenant role requires tenant_uuid")
			}
			in.TenantUUID = tenantUUID
		}
	case iam.RoleScopeSystem:
		// 非 root 禁止创建 system；root 强制 tenant_uuid 为空
		if !scope.IsRoot {
			return nil, errors.New("forbidden: creating system-scope roles requires root")
		}
		in.TenantUUID = ""
	default:
		return nil, errors.New("invalid scope (system|tenant)")
	}

	if _, err := s.repo.Create(ctx, in); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil, errors.New("role code already exists in scope")
		}
		return nil, err
	}
	return in, nil
}

func (s *RoleService) CreateWithPerms(
	ctx context.Context,
	scope RoleContext,
	in *dbm.Role,
	permIDs []uint64,
) (*RoleView, *SetIDsResult, error) {
	if err := authorizeRoleManagement(ctx, s.db, roleContextToActor(scope), "write"); err != nil {
		return nil, nil, err
	}
	// A rejected initial permission set must not leave a partially created role.
	if len(permIDs) > 0 {
		var out *dbm.Role
		var result *SetIDsResult
		err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if baseline.Managed(tx) {
				if err := baseline.Lock(tx); err != nil {
					return err
				}
			}
			var err error
			out, err = NewRoleService(tx).Create(ctx, scope, in)
			if err != nil {
				return err
			}
			res, err := NewRBACService(tx).SetPermissionIDs(ctx, roleContextToActor(scope), out.ID, permIDs)
			result = &res
			return err
		})
		if err != nil {
			return nil, nil, err
		}
		view := roleView(*out, 0)
		return &view, result, nil
	}
	// No initial permission set.
	out, err := s.Create(ctx, scope, in)
	if err != nil {
		return nil, nil, err
	}

	view := roleView(*out, 0)
	return &view, nil, nil
}

// Update：root 直接放行；非 root 必须匹配本租户（仅改 name/description）
func (s *RoleService) Update(ctx context.Context, scope RoleContext, id uint64, patch *dbm.Role) error {
	if err := authorizeRoleManagement(ctx, s.db, roleContextToActor(scope), "write"); err != nil {
		return err
	}
	cur, err := s.repo.GetFirst(ctx, map[string]any{"id": id})
	if err != nil {
		return err
	}
	if cur == nil {
		return gorm.ErrRecordNotFound
	}
	if rootrole.IsManaged(*cur) {
		return rootrole.ErrManaged
	}
	if err := requireRoleTenant(roleContextToActor(scope), cur); err != nil {
		return err
	}

	ctxTenant := strings.TrimSpace(scope.TenantUUID)

	if !scope.IsRoot {
		if ctxTenant == "" {
			return errors.New("tenant context required")
		}
		switch strings.ToLower(cur.Scope) {
		case "tenant":
			if strings.TrimSpace(cur.TenantUUID) == "" || strings.TrimSpace(cur.TenantUUID) != ctxTenant {
				return errors.New("tenant scope mismatch")
			}
		case "system":
			// 非 root 不允许改 system
			return errors.New("forbidden: updating system-scope roles requires root")
		default:
			return errors.New("invalid scope")
		}
	}
	updates := map[string]any{
		"name":        strings.TrimSpace(patch.Name),
		"description": strings.TrimSpace(patch.Description),
	}
	_, err = s.repo.UpdateByID(ctx, id, updates, nil)
	return err
}

// Delete：root 放行（仍禁止删除 builtin）；非 root 仅能删本租户 tenant 角色
func (s *RoleService) Delete(ctx context.Context, scope RoleContext, id uint64) error {
	if err := authorizeRoleManagement(ctx, s.db, roleContextToActor(scope), "delete"); err != nil {
		return err
	}
	cur, err := s.repo.GetFirst(ctx, map[string]any{"id": id})
	if err != nil {
		return err
	}
	if cur == nil {
		return gorm.ErrRecordNotFound
	}
	if rootrole.IsManaged(*cur) {
		return rootrole.ErrManaged
	}
	if err := requireRoleTenant(roleContextToActor(scope), cur); err != nil {
		return err
	}
	if cur.Builtin {
		return errors.New("builtin role cannot be deleted")
	}

	ctxTenant := strings.TrimSpace(scope.TenantUUID)

	if !scope.IsRoot {
		if ctxTenant == "" {
			return errors.New("tenant context required")
		}
		if strings.ToLower(cur.Scope) == "system" {
			return errors.New("forbidden: deleting system-scope roles requires root")
		}
		if strings.TrimSpace(cur.TenantUUID) == "" || strings.TrimSpace(cur.TenantUUID) != ctxTenant {
			return errors.New("tenant scope mismatch")
		}
	}

	if strings.TrimSpace(cur.TenantUUID) == "" {
		return s.repo.SafeDelete(ctx, nil, id)
	}
	return s.repo.SafeDelete(ctx, &cur.TenantUUID, id)
}

// Get：root 可看任意；非 root 只能看自己租户（system 不可见）
func (s *RoleService) Get(ctx context.Context, scope RoleContext, id uint64) (*RoleView, error) {
	if err := authorizeRoleManagement(ctx, s.db, roleContextToActor(scope), "read"); err != nil {
		return nil, err
	}
	m, err := s.repo.GetFirst(ctx, map[string]any{"id": id})
	if err != nil || m == nil {
		return nil, err
	}

	if !scope.IsRoot {
		ctxTenant := strings.TrimSpace(scope.TenantUUID)
		if !strings.EqualFold(m.Scope, "tenant") || ctxTenant == "" || strings.TrimSpace(m.TenantUUID) != ctxTenant {
			return nil, gorm.ErrRecordNotFound
		}
	}
	counts, err := s.repo.DirectMemberCounts(ctx, []dbm.Role{*m})
	if err != nil {
		return nil, err
	}
	view := roleView(*m, counts[m.UUID.String()])
	return &view, nil
}

// List：root 可全局筛选；非 root 强制 scope=tenant 且 tenant_uuid=ctxTenant
func (s *RoleService) List(ctx context.Context, scope RoleContext, opt ListOpt) (model.Page[RoleView], error) {
	if err := authorizeRoleManagement(ctx, s.db, roleContextToActor(scope), "read"); err != nil {
		return model.Page[RoleView]{}, err
	}
	ctxTenant := strings.TrimSpace(scope.TenantUUID)

	if !scope.IsRoot {
		if ctxTenant == "" {
			return model.Page[RoleView]{}, errors.New("tenant context required")
		}
		// 非 root：强制限定到当前租户 + tenant 作用域
		opt.Scope = "tenant"
		opt.TenantUUID = &ctxTenant
	}

	items, total, err := s.repo.FindPage(ctx, iamrepo.ListRoleOption{
		TenantUUID: opt.TenantUUID,
		Scope:      opt.Scope,
		Keyword:    opt.Keyword,
		Builtin:    opt.Builtin,
		Page:       opt.Page,
		PageSize:   opt.Size,
		Sort:       opt.Sort,
	})
	if err != nil {
		return model.Page[RoleView]{}, err
	}
	counts, err := s.repo.DirectMemberCounts(ctx, items)
	if err != nil {
		return model.Page[RoleView]{}, err
	}
	views := make([]RoleView, 0, len(items))
	for _, item := range items {
		views = append(views, roleView(item, counts[item.UUID.String()]))
	}
	return model.Page[RoleView]{List: views, Total: total, PageIndex: opt.Page, PageSize: opt.Size}, nil
}
