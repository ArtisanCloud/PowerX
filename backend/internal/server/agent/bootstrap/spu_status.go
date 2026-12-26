package bootstrap

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ArtisanCloud/PowerX/config"
	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	agentrepo "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/repository"
	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	adapter "github.com/ArtisanCloud/PowerX/internal/service/agent_routing/spustatus"
	catalog "github.com/ArtisanCloud/PowerX/internal/service/capability_registry"
	"github.com/ArtisanCloud/PowerX/internal/service/skills"
	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	capmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	iam "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/iam"
	install "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/plugin_install"
	tenants "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/tenant"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/agent"
	iamrepo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/iam"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type statusDispatcher struct {
	db        *gorm.DB
	forwarder *adapter.Forwarder
}

func newStatusDispatcher(db *gorm.DB) *statusDispatcher {
	d := &statusDispatcher{db: db}
	if cfg := config.GlobalConfig; cfg != nil {
		d.forwarder = adapter.NewForwarder(cfg.Auth.Issuer, cfg.Auth.JWTSecret)
	}
	return d
}

// Only a tenant-bound, published V5 target can carry these three capabilities.
// Lock the registrations and the complete skill revision into the route,
// including the auxiliary capability that is not a standalone skill tool.
func (d routingDirectory) bindSPUSkill(ctx context.Context, tx *gorm.DB, scope routing.Scope, src routing.Source, res *routing.Resource) error {
	spec, ok := spu.ForOperation(res.Target.ID, res.Binding.Version)
	if _, service := routing.Principal(ctx); !ok || spec.Read != res.Target.ID || service || catalog.ServiceCredential(ctx) || reqctx.AuthenticatedAPIKeyHash(ctx) != "" ||
		src.Kind != "plugin" || src.Namespace != spu.Plugin || src.ID == uuid.Nil || res.Inspector.ID != spec.Inspect || res.Inspector.Version != spec.Version {
		return routing.ErrDenied
	}
	ag, err := repo.NewServiceSessionRepository(tx).Agent(ctx, scope.Tenant, scope.Agent)
	if err != nil || ag.Env != scope.Env {
		return routing.ErrDenied
	}
	skill, err := skills.CheckSPUSkill(ctx, tx, ag, spec)
	if err != nil {
		return routing.ErrDependency
	}
	prepare, meta, err := d.binding(ctx, tx, scope, src, spec.Prepare)
	if err != nil || meta.Role != "prepare" || prepare.Binding.Version != spec.Version || prepare.Installation != res.Installation || res.Inspector.Installation != res.Installation {
		return routing.ErrDependency
	}
	ref := resourceRef(prepare)
	ref.Installation = prepare.Installation
	res.Preparer = &ref
	res.Activation += "/prepare/" + prepare.Activation
	var versions []any
	for _, op := range spec.Operations() {
		var reg capmodel.CapabilityRegistration
		if tx.WithContext(ctx).Where("tenant_uuid = ? AND capability_id = ?", scope.Tenant.String(), op.ID).
			Order("version DESC").Preload("Adapters").First(&reg).Error != nil || !op.Registered(reg, scope.Tenant.String(), time.Now()) {
			return routing.ErrDependency
		}
		versions = append(versions, []any{reg.ID, reg.Version, reg.Adapters[0].ID, reg.Adapters[0].AdapterID})
	}
	raw, err := json.Marshal([]any{src, res.Installation, skill, res.Preparer, res.Inspector, resourceRef(*res), versions})
	if err != nil {
		return routing.ErrDependency
	}
	res.SkillPin = spu.Digest(raw)
	res.ImplementationSHA256 = skill.Implementation
	res.Preparer.SkillPin, res.Inspector.SkillPin = res.SkillPin, res.SkillPin
	return nil
}

func (d *statusDispatcher) invoke(ctx context.Context, call catalog.RoutingInvocation) (map[string]any, error) {
	if d == nil || d.forwarder == nil || len(call.Arguments.Inputs) != 1 {
		return nil, routing.ErrDenied
	}
	req, ok := spuRequest(call)
	if !ok {
		return nil, routing.ErrDenied
	}
	return d.forwarder.Invoke(ctx, req, d.recheck(call))
}

func spuRequest(call catalog.RoutingInvocation) (adapter.Request, bool) {
	spec, ok := spu.ForOperation(call.CapabilityID, call.Version)
	if !ok || len(call.Arguments.Inputs) != 1 {
		return adapter.Request{}, false
	}
	req := adapter.Request{ID: call.CapabilityID, Version: call.Version, Tenant: call.Tenant, Agent: call.Agent,
		Operation: call.Operation, Object: call.Arguments.Object, ObjectVersion: call.Arguments.ObjectVersion}
	if spec.Read == spu.ListRead {
		req.Limit, ok = spu.Limit(call.Arguments.Inputs)
	} else {
		req.Code, ok = call.Arguments.Inputs["spu_code"].(string)
	}
	return req, ok
}

// 身份只取自宿主认证上下文。复核真实成员、用户、租户和管理员状态，拒绝支持会话。
func statusMember(ctx context.Context, db *gorm.DB, admin bool) (iam.Member, error) {
	var member iam.Member
	var user iam.User
	var tenant tenants.Tenant
	id, err := uuid.Parse(reqctx.GetTenantUUID(ctx))
	_, service := routing.Principal(ctx)
	if err != nil || id == uuid.Nil || id.String() != reqctx.GetTenantUUID(ctx) || reqctx.GetEnv(ctx) == "" ||
		service || catalog.ServiceCredential(ctx) || reqctx.AuthenticatedAPIKeyHash(ctx) != "" ||
		reqctx.GetSubject(ctx) == "service_actor" || reqctx.GetSupportSessionID(ctx) != 0 ||
		reqctx.GetMemberID(ctx) == 0 || ctx.Err() != nil || db == nil || (admin && !reqctx.IsRoot(ctx)) {
		return member, routing.ErrDenied
	}
	db = db.WithContext(ctx)
	if db.Select("uuid", "user_id", "user_uuid").Where("tenant_uuid = ? AND id = ? AND uuid = ? AND user_uuid = ? AND status = ?",
		id.String(), reqctx.GetMemberID(ctx), reqctx.GetMemberUUID(ctx), reqctx.GetUserUUID(ctx), 1).Take(&member).Error != nil ||
		db.Select("uuid", "is_root").Where("uuid = ? AND id = ? AND status = ?", reqctx.GetUserUUID(ctx), member.UserID, iam.UserStatusActive).Take(&user).Error != nil ||
		db.Select("uuid").Where("uuid = ? AND status = ?", id, tenants.TenantStatusActive).Take(&tenant).Error != nil ||
		member.UUID == uuid.Nil || user.UUID == uuid.Nil || user.UUID.String() != reqctx.GetUserUUID(ctx) ||
		member.UUID.String() != reqctx.GetMemberUUID(ctx) || (admin && !user.IsRoot) {
		return iam.Member{}, routing.ErrDenied
	}
	return member, nil
}

// 数字 ID 的常规鉴权之外，按当前角色有效期、UUID、插件归属及 allow 再核对三项权限。
func liveStatusPermissions(ctx context.Context, db *gorm.DB, scope routing.Scope, member string, spec spu.Profile) []uuid.UUID {
	tenant, id := scope.Tenant.String(), reqctx.GetMemberID(ctx)
	roles, err := iamrepo.NewPluginIdentityRepository(db).RoleUUIDs(ctx, tenant, member, id, time.Now())
	if err != nil {
		return nil
	}
	ok, err := agentrepo.NewAgentAccessGrantRepository(db).HasEnabledForSubjects(ctx, scope.Env, tenant, scope.Agent, map[string][]string{
		agentmodel.AgentAccessGrantSubjectMember: {member}, agentmodel.AgentAccessGrantSubjectRole: roles,
	})
	if err != nil || !ok {
		return nil
	}
	var verified []uuid.UUID
	permissions := iamrepo.NewPermissionRepository(db)
	for _, op := range spec.Operations() {
		permission, err := catalog.SPUPermission(ctx, db, op)
		if err != nil {
			return nil
		}
		module, resource, action := op.IAM()
		allowed, err := permissions.MemberHasLivePermissionFromSources(ctx, tenant, member, id, module, resource, action, []string{"plugin:" + spu.Plugin})
		if err != nil || !allowed {
			return nil
		}
		verified = append(verified, permission)
	}
	return verified
}

// No actor claims come from the model or the plugin. Even a Root performing
// an actual query needs a live tenant membership, access and user permissions.
func (d *statusDispatcher) recheck(call catalog.RoutingInvocation) adapter.Recheck {
	return func(ctx context.Context) (adapter.Access, error) {
		fail := func() (adapter.Access, error) { return adapter.Access{}, routing.ErrDenied }
		if d == nil || d.db == nil || reqctx.GetTenantUUID(ctx) != call.Tenant.String() {
			return fail()
		}
		ctx = reqctx.WithIsRoot(ctx, false)
		db := d.db.WithContext(ctx)
		scope := routing.Scope{Tenant: call.Tenant, Agent: call.Agent, Env: reqctx.GetEnv(ctx)}
		spec, known := spu.ForOperation(call.CapabilityID, call.Version)
		member, err := statusMember(ctx, db, false)
		if !known || err != nil {
			return fail()
		}
		verified := liveStatusPermissions(ctx, db, scope, member.UUID.String(), spec)
		if len(verified) == 0 {
			return fail()
		}
		var installed install.Installation
		if db.Select("uuid", "version", "installed_revision").Where("tenant_uuid = ? AND plugin_id = ? AND status = ?",
			scope.Tenant.String(), spu.Plugin, "succeeded").Order("id DESC").Take(&installed).Error != nil || installed.Version != spec.Version {
			return fail()
		}
		src := routing.Source{Kind: "plugin", Namespace: spu.Plugin, ID: installed.UUID}
		dir := routingDirectory{}
		if _, err := dir.Authorize(ctx, db, scope, src, routing.Use); err != nil {
			return fail()
		}
		res, err := dir.Resolve(ctx, db, scope, src, r.Target{Type: "capability", ID: spec.Read}, spec.Version)
		if err != nil || res.SkillPin == "" || call.SkillPin != res.SkillPin || res.Installation != installed.InstalledRevision || res.Preparer == nil {
			return fail()
		}
		ref := resourceRef(res)
		switch call.CapabilityID {
		case spec.Prepare:
			ref = *res.Preparer
		case spec.Inspect:
			ref = res.Inspector
		}
		if ref.ID != call.CapabilityID || ref.UUID != call.Capability || ref.PermissionCode != call.Permission || ref.BindingDigest != call.BindingDigest {
			return fail()
		}
		runtime, ok := plugin_mgr.CurrentPluginManager().(plugin_mgr.PinnedHTTPRuntime)
		if !ok {
			return fail()
		}
		proof, err := runtime.PinHTTP(ctx, spu.Plugin, spec.Version, res.ImplementationSHA256)
		if err != nil {
			return fail()
		}
		p := adapter.Principal{
			Tenant: scope.Tenant, Agent: scope.Agent, Env: scope.Env, User: uuid.MustParse(member.UserUUID), Member: member.UUID,
			Installation: installed.UUID, Revision: installed.InstalledRevision, Implementation: res.ImplementationSHA256,
		}
		return adapter.Access{Principal: p, Proof: proof, Runtime: runtime, PresetReady: func(ref uuid.UUID) bool {
			return presetReady(db, p, reqctx.GetMemberID(ctx), ref, verified)
		}}, nil
	}
}

// CheckDisclosure only consults current authorization and installation data.
func (h routingHost) CheckDisclosure(ctx context.Context, c routing.Call) error {
	ref := resourceRef(c.Resource)
	if h.status == nil || !spu.IsTarget(ref.ID) || ref.SkillPin == "" || len(c.Inputs) != 1 {
		return routing.ErrDenied
	}
	call := catalog.RoutingInvocation{
		Tenant: c.Run.Tenant, Agent: c.Run.Agent, Run: c.Run.ID, Capability: ref.UUID, CapabilityID: ref.ID,
		Permission: ref.PermissionCode, BindingDigest: ref.BindingDigest, SkillPin: ref.SkillPin, Version: ref.Version,
		Arguments: catalog.RoutingArguments{Inputs: c.Inputs, Object: c.Object.ID, ObjectVersion: c.Object.Version},
	}
	req, ok := spuRequest(call)
	if !ok {
		return routing.ErrDenied
	}
	return req.CheckDisclosure(ctx, h.status.recheck(call))
}
