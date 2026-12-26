package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	pluginmanager "github.com/ArtisanCloud/PowerX/internal/infra/plugin/manager"
	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	agentruntime "github.com/ArtisanCloud/PowerX/internal/server/agent/runtime"
	authz "github.com/ArtisanCloud/PowerX/internal/service/agent_authz"
	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	capservice "github.com/ArtisanCloud/PowerX/internal/service/capability_registry"
	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	capmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	plugininstall "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/plugin_install"
	settings "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/setting"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/agent"
	settingrepo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/setting"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/ArtisanCloud/PowerX/pkg/utils"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// The initial production adapter consumes explicitly published capabilities.
// Additional executor types require a trusted Directory mapping. An arbitrary
// logical key never becomes a URL, flow dispatch or free-form RPC request.
type routingDirectory struct {
	// 无进程的目录可显式提供版本。实际装配始终读取已登记的当前插件。
	version func(context.Context, string) (string, error)
}

func (d routingDirectory) active(ctx context.Context, tx *gorm.DB, scope routing.Scope, id string) (plugin_mgr.Plugin, error) {
	if d.version != nil {
		version, err := d.version(ctx, id)
		return plugin_mgr.Plugin{ID: id, Version: version}, err
	}
	manager := pluginmanager.CurrentPluginManager()
	if manager == nil {
		return plugin_mgr.Plugin{}, routing.ErrDependency
	}
	plugin, err := manager.Get(ctx, id)
	if err != nil || plugin.ID != id || plugin.State != plugin_mgr.StateEnabled ||
		plugin.Version == "" || plugin.Revision == "" || plugin.ActivationID == "" {
		return plugin_mgr.Plugin{}, routing.ErrDependency
	}
	// A healthy process can still be disabled for this tenant. Pin the tenant
	// binding as well, including a disable/re-enable between plan and dispatch.
	// A credential update invalidates pending work without reading its secret.
	var instance settings.PluginInstanceConfig
	if tx.WithContext(ctx).Select("id", "updated_at").
		Where("tenant_uuid = ? AND plugin_id = ? AND key = ? AND enabled = ? AND status = ?",
			scope.Tenant.String(), id, settingrepo.KeyClientCredentials, true, settings.PluginInstanceStatusEnabled).
		Take(&instance).Error != nil || instance.ID == 0 || instance.UpdatedAt.IsZero() {
		return plugin_mgr.Plugin{}, routing.ErrDependency
	}
	plugin.ActivationID = fmt.Sprintf("%s/%d/%d", plugin.ActivationID, instance.ID, instance.UpdatedAt.UnixNano())
	return plugin, nil
}

func (d routingDirectory) Authorize(ctx context.Context, tx *gorm.DB, scope routing.Scope, source routing.Source, op routing.Operation) (string, error) {
	owner, err := repo.NewServiceSessionRepository(tx).Agent(ctx, scope.Tenant, scope.Agent)
	if err != nil || owner.Env != scope.Env || owner.Status != agentmodel.AgentStatusActive {
		return "", routing.ErrDenied
	}
	principal, service := routing.Principal(ctx)
	if service {
		if op != routing.Use || owner.OwnerPluginID == nil || *owner.OwnerPluginID != principal.Plugin {
			return "", routing.ErrDenied
		}
	} else {
		allowed, err := authz.NewServiceWithCache(tx, nil).CheckAgentAccess(ctx, scope.Env, scope.Tenant.String(), scope.Agent)
		if err != nil || !allowed || (op != routing.Use && !reqctx.IsRoot(ctx)) {
			return "", routing.ErrDenied
		}
	}
	// Disable is also required after uninstall. The binding CAS below still
	// checks the original source identity before changing the pointer.
	if op != routing.Disable {
		switch source.Kind {
		case "plugin":
			current, err := d.active(ctx, tx, scope, source.Namespace)
			var installed plugininstall.Installation
			if err != nil || tx.WithContext(ctx).Select("uuid", "version", "installed_revision").
				Where("tenant_uuid = ? AND plugin_id = ? AND status = ?", scope.Tenant.String(), source.Namespace, "succeeded").
				Order("id DESC").Take(&installed).Error != nil || installed.UUID != source.ID || installed.Version != current.Version ||
				installed.InstalledRevision != current.Revision {
				return "", routing.ErrDenied
			}
		case "agent", "tenant":
			if source.Namespace != source.Kind+"."+source.ID.String() {
				return "", routing.ErrDenied
			}
		case "platform":
			if source.Namespace != "com.corex" || source.ID != uuid.NewSHA1(uuid.NameSpaceDNS, []byte("com.corex")) {
				return "", routing.ErrDenied
			}
		default:
			return "", routing.ErrDenied
		}
	}
	return routing.Subject(ctx), nil
}

// Routing metadata is read from the published capability, never from a route.
// Every auxiliary read must have a separately authorized, pinned binding.
type resourceMetadata struct {
	Version        int                      `json:"version"`
	Permission     string                   `json:"permission_code"`
	Minimum        json.RawMessage          `json:"minimum"`
	Fields         map[string]routing.Field `json:"fields"`
	Public         map[string]string        `json:"public_values"`
	ExclusiveGroup string                   `json:"exclusive_group"`
	Inspector      string                   `json:"inspect_capability_id"`
	ReceiptReader  string                   `json:"receipt_capability_id"`
	EvidenceReader string                   `json:"evidence_capability_id"`
	Role           string                   `json:"role"`
}

func (d routingDirectory) binding(ctx context.Context, tx *gorm.DB, scope routing.Scope, source routing.Source, id string) (routing.Resource, resourceMetadata, error) {
	var rec capmodel.CapabilityRecord
	var policy struct {
		Routing json.RawMessage `json:"business_routing"`
	}
	var meta resourceMetadata
	fail := func() (routing.Resource, resourceMetadata, error) {
		return routing.Resource{}, resourceMetadata{}, routing.ErrDenied
	}
	if id == "" || tx.WithContext(ctx).Where("capability_id = ? AND status = ?", id, "published").Take(&rec).Error != nil ||
		rec.UUID == uuid.Nil || rec.PluginVersion == "" || rec.PluginID == "" ||
		json.Unmarshal(rec.Policy, &policy) != nil || utils.DecodeStrictJSON(policy.Routing, &meta) != nil ||
		meta.Version != 1 || meta.Permission == "" || !slices.Contains([]string{"target", "resolver", "inspect", "evidence", "receipt", "prepare"}, meta.Role) {
		return fail()
	}
	if _, reserved := spu.Lookup(id); reserved {
		op, known := spu.LookupAt(id, rec.PluginVersion)
		if !known || source.Kind != "plugin" || source.Namespace != spu.Plugin || !op.Matches(&rec) || meta.Role != op.Role {
			return fail()
		}
	} else if meta.Role == "prepare" {
		return fail()
	}
	var annotations struct {
		Risk string `json:"risk_level"`
	}
	if json.Unmarshal(rec.Annotations, &annotations) != nil {
		return fail()
	}
	minimum, err := r.DecodePolicy(meta.Minimum)
	if err != nil {
		return fail()
	}
	minimum, err = r.MergePolicies(minimum, r.Policy{Effect: "none", Risk: annotations.Risk})
	if err != nil {
		return fail()
	}
	hash, err := capservice.RoutingBindingDigest(&rec)
	if err != nil {
		return fail()
	}
	if source.Kind == "plugin" && source.Namespace != rec.PluginID {
		// Cross-source references must be explicitly granted on the Agent,
		// including for targets that might otherwise use a Core baseline.
		if !routingGrant(ctx, tx, scope, rec, meta.Permission) {
			return fail()
		}
	}
	var publisher plugin_mgr.Plugin
	if rec.PluginID != "com.powerx.core" && rec.PluginID != "com.corex" {
		publisher, err = d.active(ctx, tx, scope, rec.PluginID)
		if err != nil || publisher.Version != rec.PluginVersion {
			return fail()
		}
	}
	if principal, service := routing.Principal(ctx); service {
		published, raw, err := repo.NewServiceSessionRepository(tx).GrantFacts(ctx, scope.Tenant, principal.Plugin, rec.CapabilityID)
		var cred struct {
			ClientID string   `json:"client_id"`
			Allowed  []string `json:"allowed_capabilities"`
		}
		if err != nil || !published || json.Unmarshal(raw, &cred) != nil || cred.ClientID == "" || principal.Actor != "client:"+cred.ClientID ||
			!slices.Contains(cred.Allowed, id) || !routingGrant(ctx, tx, scope, rec, meta.Permission) {
			return fail()
		}
	} else {
		result, err := authz.NewServiceWithCache(tx, nil).AuthorizeCapability(ctx, authz.AuthorizeInput{
			Env: scope.Env, TenantUUID: scope.Tenant.String(), UserUUID: reqctx.GetUserUUID(ctx),
			MemberID: reqctx.GetMemberID(ctx), IsRoot: reqctx.IsRoot(ctx), AgentUUID: scope.Agent, CapabilityID: id, PermissionCode: meta.Permission,
		})
		if err != nil || !result.Allowed || result.CapabilityUUID != rec.UUID {
			return fail()
		}
		if snap, ok := agentruntime.ResourceSnapshotFromContext(ctx); ok {
			item, err := snap.RequireInvocable(rec.UUID)
			if err != nil || snap.AgentUUID != scope.Agent || snap.TenantUUID != scope.Tenant.String() || item.CapabilityID != id {
				return fail()
			}
			minimum, err = r.MergePolicies(minimum, r.Policy{Effect: "none", Risk: item.RiskLevel, Approval: item.RuntimeContract.HumanApprovalRequired})
			if err != nil {
				return fail()
			}
		}
	}
	contract, err := agentruntime.ParseCapabilityRuntimeContract(rec.Policy)
	if err != nil {
		return fail()
	}
	minimum.Approval = minimum.Approval || contract.HumanApprovalRequired
	if meta.Role != "target" && (minimum.Effect != "read" || minimum.Approval || minimum.Confirmation) {
		return fail()
	}
	if (minimum.Effect == "write" || minimum.Effect == "external") && (meta.Inspector == "" || meta.ReceiptReader == "") {
		return fail()
	}
	if (meta.Role == "target" || meta.Role == "resolver") && meta.Fields == nil {
		return fail()
	}
	if meta.Role == "target" && (len(meta.Public) == 0 || meta.EvidenceReader != "") ||
		meta.Role == "resolver" && (meta.EvidenceReader == "" || meta.ReceiptReader != "") ||
		(meta.Role != "target" && meta.Role != "resolver") && (meta.Inspector != "" || meta.ReceiptReader != "" || meta.EvidenceReader != "") {
		return fail()
	}
	return routing.Resource{Target: r.Target{Type: "capability", ID: id}, UUID: rec.UUID,
		Installation: publisher.Revision, Activation: publisher.ActivationID,
		Binding:       r.Binding{Version: rec.PluginVersion, Policy: minimum, CanResolve: meta.Role == "resolver"},
		BindingDigest: hash, PermissionCode: meta.Permission, Fields: meta.Fields, PublicValues: meta.Public,
		RequiresObject: meta.Inspector != "", ExclusiveGroup: meta.ExclusiveGroup}, meta, nil
}

func routingGrant(ctx context.Context, tx *gorm.DB, scope routing.Scope, rec capmodel.CapabilityRecord, permission string) bool {
	grants, err := authz.NewServiceWithCache(tx, nil).ListAgentGrants(ctx, scope.Env, scope.Tenant.String(), scope.Agent)
	return err == nil && slices.ContainsFunc(grants, func(g authz.AgentGrantView) bool {
		return g.CapabilityUUID == rec.UUID && g.CapabilityID == rec.CapabilityID && g.PluginID == rec.PluginID &&
			g.PermissionCode == permission && g.Status == agentmodel.AgentCapabilityGrantStatusEnabled
	})
}

func (d routingDirectory) Resolve(ctx context.Context, tx *gorm.DB, scope routing.Scope, source routing.Source, target r.Target, version string) (routing.Resource, error) {
	if target.Type != "capability" || strings.TrimSpace(target.ID) != target.ID {
		return routing.Resource{}, routing.ErrDependency
	}
	resource, info, err := d.binding(ctx, tx, scope, source, target.ID)
	if err != nil || (info.Role != "target" && info.Role != "resolver") || (version != "" && resource.Binding.Version != version) {
		return routing.Resource{}, routing.ErrDependency
	}
	// 启用身份仅固定在一次运行中。重新启用允许新计划，不能恢复旧计划。
	if source.Kind == "plugin" {
		current, err := d.active(ctx, tx, scope, source.Namespace)
		if err != nil {
			return routing.Resource{}, routing.ErrDependency
		}
		if current.ActivationID != "" {
			resource.Activation = current.ActivationID + "/" + resource.Activation
		}
	}
	for _, aux := range []struct {
		id, role string
		binding  *routing.ReadBinding
	}{
		{info.Inspector, "inspect", &resource.Inspector},
		{info.ReceiptReader, "receipt", &resource.ReceiptReader},
		{info.EvidenceReader, "evidence", &resource.EvidenceReader},
	} {
		if aux.id == "" {
			continue
		}
		bound, meta, err := d.binding(ctx, tx, scope, source, aux.id)
		if err != nil || meta.Role != aux.role {
			return routing.Resource{}, routing.ErrDependency
		}
		*aux.binding = routing.ReadBinding{ID: aux.id, UUID: bound.UUID, Version: bound.Binding.Version, PermissionCode: bound.PermissionCode,
			BindingDigest: bound.BindingDigest, Installation: bound.Installation}
		if bound.Activation != "" {
			resource.Activation += "/" + aux.role + "/" + bound.Activation
		}
	}
	if spu.IsTarget(target.ID) {
		if err := d.bindSPUSkill(ctx, tx, scope, source, &resource); err != nil {
			return routing.Resource{}, routing.ErrDependency
		}
	}
	return resource, nil
}
