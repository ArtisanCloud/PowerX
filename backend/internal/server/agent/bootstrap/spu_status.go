package bootstrap

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ArtisanCloud/PowerX/config"
	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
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
func (d routingDirectory) bindSPUStatus(ctx context.Context, tx *gorm.DB, scope routing.Scope, src routing.Source, res *routing.Resource) error {
	if _, service := routing.Principal(ctx); service || catalog.ServiceCredential(ctx) || reqctx.AuthenticatedAPIKeyHash(ctx) != "" ||
		src.Kind != "plugin" || src.Namespace != spu.Plugin || src.ID == uuid.Nil || res.Inspector.ID != spu.Inspect {
		return routing.ErrDenied
	}
	ag, err := repo.NewServiceSessionRepository(tx).Agent(ctx, scope.Tenant, scope.Agent)
	if err != nil || ag.Env != scope.Env {
		return routing.ErrDenied
	}
	skill, err := skills.CheckSPUStatusSkill(ctx, tx, ag)
	if err != nil {
		return routing.ErrDependency
	}
	prepare, meta, err := d.binding(ctx, tx, scope, src, spu.Prepare)
	if err != nil || meta.Role != "prepare" || prepare.Installation != res.Installation || res.Inspector.Installation != res.Installation {
		return routing.ErrDependency
	}
	ref := resourceRef(prepare)
	ref.Installation = prepare.Installation
	res.Preparer = &ref
	res.Activation += "/prepare/" + prepare.Activation
	var versions []any
	for _, op := range spu.Operations() {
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
	code, _ := call.Arguments.Inputs["spu_code"].(string)
	req := adapter.Request{ID: call.CapabilityID, Tenant: call.Tenant, Agent: call.Agent, Code: code,
		Operation: call.Operation, Object: call.Arguments.Object, ObjectVersion: call.Arguments.ObjectVersion}
	return d.forwarder.Invoke(ctx, req, d.recheck(call))
}

// No actor claims come from the model or the plugin. Even a Root performing
// an actual query needs a live tenant membership, access and user permissions.
func (d *statusDispatcher) recheck(call catalog.RoutingInvocation) adapter.Recheck {
	return func(ctx context.Context) (adapter.Access, error) {
		fail := func() (adapter.Access, error) { return adapter.Access{}, routing.ErrDenied }
		if d == nil || d.db == nil || reqctx.GetTenantUUID(ctx) != call.Tenant.String() || reqctx.GetMemberID(ctx) == 0 ||
			reqctx.GetSubject(ctx) == "service_actor" || reqctx.GetSupportSessionID(ctx) != 0 || ctx.Err() != nil {
			return fail()
		}
		ctx = reqctx.WithIsRoot(ctx, false)
		db := d.db.WithContext(ctx)
		scope := routing.Scope{Tenant: call.Tenant, Agent: call.Agent, Env: reqctx.GetEnv(ctx)}
		var member iam.Member
		var user iam.User
		var tenant tenants.Tenant
		if db.Select("uuid", "user_id").Where("tenant_uuid = ? AND id = ? AND uuid = ? AND user_uuid = ? AND status = ?",
			scope.Tenant.String(), reqctx.GetMemberID(ctx), reqctx.GetMemberUUID(ctx), reqctx.GetUserUUID(ctx), 1).Take(&member).Error != nil ||
			db.Select("uuid").Where("uuid = ? AND id = ? AND status = ?", reqctx.GetUserUUID(ctx), member.UserID, iam.UserStatusActive).Take(&user).Error != nil ||
			db.Select("uuid").Where("uuid = ? AND status = ?", scope.Tenant, tenants.TenantStatusActive).Take(&tenant).Error != nil {
			return fail()
		}
		var installed install.Installation
		if db.Select("uuid", "version", "installed_revision").Where("tenant_uuid = ? AND plugin_id = ? AND status = ?",
			scope.Tenant.String(), spu.Plugin, "succeeded").Order("id DESC").Take(&installed).Error != nil || installed.Version != spu.Version {
			return fail()
		}
		src := routing.Source{Kind: "plugin", Namespace: spu.Plugin, ID: installed.UUID}
		dir := routingDirectory{}
		if _, err := dir.Authorize(ctx, db, scope, src, routing.Use); err != nil {
			return fail()
		}
		res, err := dir.Resolve(ctx, db, scope, src, r.Target{Type: "capability", ID: spu.Read}, spu.Version)
		if err != nil || res.SkillPin == "" || call.SkillPin != res.SkillPin || res.Installation != installed.InstalledRevision || res.Preparer == nil {
			return fail()
		}
		ref := resourceRef(res)
		switch call.CapabilityID {
		case spu.Prepare:
			ref = *res.Preparer
		case spu.Inspect:
			ref = res.Inspector
		}
		if ref.ID != call.CapabilityID || ref.UUID != call.Capability || ref.PermissionCode != call.Permission || ref.BindingDigest != call.BindingDigest {
			return fail()
		}
		runtime, ok := plugin_mgr.CurrentPluginManager().(plugin_mgr.PinnedHTTPRuntime)
		if !ok {
			return fail()
		}
		proof, err := runtime.PinHTTP(ctx, spu.Plugin, spu.Version, res.ImplementationSHA256)
		if err != nil {
			return fail()
		}
		return adapter.Access{Principal: adapter.Principal{
			Tenant: scope.Tenant, Agent: scope.Agent, Env: scope.Env, User: user.UUID, Member: member.UUID,
			Installation: installed.UUID, Revision: installed.InstalledRevision, Implementation: res.ImplementationSHA256,
		}, Proof: proof, Runtime: runtime}, nil
	}
}

// CheckDisclosure only consults current authorization and installation data.
func (h routingHost) CheckDisclosure(ctx context.Context, c routing.Call) error {
	ref := resourceRef(c.Resource)
	if h.status == nil || ref.ID != spu.Read || ref.SkillPin == "" || len(c.Inputs) != 1 {
		return routing.ErrDenied
	}
	code, _ := c.Inputs["spu_code"].(string)
	req := adapter.Request{ID: ref.ID, Tenant: c.Run.Tenant, Agent: c.Run.Agent, Code: code}
	return req.CheckDisclosure(ctx, h.status.recheck(catalog.RoutingInvocation{
		Tenant: c.Run.Tenant, Agent: c.Run.Agent, Run: c.Run.ID, Capability: ref.UUID, CapabilityID: ref.ID,
		Permission: ref.PermissionCode, BindingDigest: ref.BindingDigest, SkillPin: ref.SkillPin,
	}))
}
