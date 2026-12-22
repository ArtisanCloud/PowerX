package agent_authz

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	agentrepo "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/repository"
	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/evidence"
	skillmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/skills"
	skillrepo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/skills"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/utils"
	"github.com/google/uuid"
)

// PluginGrantImpact 只列出本次同步的授权及不再生效的旧自动授权和归属基线。
// 手工授权（包括显式禁用）由管理员维护，插件同步不得覆盖。
type PluginGrantImpact struct {
	Proposed  []agentmodel.AgentCapabilityGrant
	Withdrawn []AgentGrantView
}

func pluginOwner(agent *agentmodel.Agent) string {
	if agent == nil || agent.OwnerPluginID == nil {
		return ""
	}
	return strings.TrimSpace(*agent.OwnerPluginID)
}

// PluginGrantPreview 使用已落库的有效绑定。调用方不可用请求里的 skill_ids 代替。
// 只读预检也可用于升级前按租户列出受影响的 Agent。
func (s *Service) PluginGrantPreview(ctx context.Context, env, tenant string, id uuid.UUID) (PluginGrantImpact, error) {
	ag, err := s.agentByUUID(ctx, env, tenant, id)
	if err != nil {
		return PluginGrantImpact{}, err
	}
	desired, err := s.pluginSkillGrants(ctx, ag)
	if err != nil {
		return PluginGrantImpact{}, err
	}
	current, err := s.grants.ListByAgent(ctx, env, tenant, id)
	if err != nil {
		return PluginGrantImpact{}, err
	}
	catalog, err := s.ListGrantableCapabilities(ctx, tenant)
	if err != nil {
		return PluginGrantImpact{}, err
	}
	var impact PluginGrantImpact
	retained := make(map[string]bool)
	for _, row := range current {
		if row.Source == agentmodel.AgentCapabilityGrantSourceManual {
			retained[grantableKey(row.CapabilityUUID, row.PermissionCode)] = true
		}
	}
	for _, row := range desired {
		key := grantableKey(row.CapabilityUUID, row.PermissionCode)
		if !retained[key] {
			impact.Proposed = append(impact.Proposed, row)
			retained[key] = true
		}
	}
	var dropped []agentmodel.AgentCapabilityGrant
	for _, row := range current {
		key := grantableKey(row.CapabilityUUID, row.PermissionCode)
		if row.Source == agentmodel.AgentCapabilityGrantSourcePlugin && !retained[key] {
			dropped = append(dropped, row)
			retained[key] = true
		}
	}
	for _, c := range catalog {
		key := grantableKey(c.CapabilityUUID, c.PermissionCode)
		if !retained[key] && c.PluginID == pluginOwner(ag) && c.TenantEnabled && c.AgentUsable {
			dropped = append(dropped, agentmodel.AgentCapabilityGrant{
				AgentUUID: id, CapabilityUUID: c.CapabilityUUID, CapabilityID: c.CapabilityID, PluginID: c.PluginID,
				PermissionCode: c.PermissionCode, RiskLevel: c.RiskLevel, Source: "owner_baseline",
				Status: agentmodel.AgentCapabilityGrantStatusEnabled,
			})
		}
	}
	impact.Withdrawn = grantViews(dropped)
	return impact, nil
}

// pluginSkillGrants 仅从当前租户已发布 Revision 的固定依赖生成精确授权。
// 旧的全局 skills_capability_bindings 不含租户，不能直接用来授予权限。
func (s *Service) pluginSkillGrants(ctx context.Context, ag *agentmodel.Agent) ([]agentmodel.AgentCapabilityGrant, error) {
	if ag == nil || !ag.ManagedByPlugin || ag.TenantUUID == nil || ag.OwnerTenantUUID == nil ||
		*ag.TenantUUID == "" || *ag.OwnerTenantUUID != *ag.TenantUUID || pluginOwner(ag) == "" {
		return nil, ErrCapabilityNotGrantable
	}
	tenant := *ag.TenantUUID
	if subject := reqctx.GetTenantUUID(ctx); subject != "" && subject != tenant {
		return nil, ErrCapabilityNotGrantable
	}
	links, err := agentrepo.NewAgentSkillBindingRepository(s.db).ListByAgent(ctx, ag.Env, &tenant, ag.ID)
	if err != nil {
		return nil, err
	}
	defs := skillrepo.NewSkillDefinitionRepository(s.db)
	tools := skillrepo.NewToolCatalogRepository(s.db)
	seen := make(map[string]bool)
	var grants []agentmodel.AgentCapabilityGrant
	for _, link := range links {
		draft, err := defs.GetDraftBySkillID(ctx, tenant, link.SkillID)
		if err != nil {
			return nil, err
		}
		if draft.Status != skillmodel.SkillDefinitionDraftStatusPublished || draft.CurrentRevisionUUID == "" {
			return nil, ErrCapabilityNotGrantable
		}
		rev, err := defs.GetRevision(ctx, tenant, draft.CurrentRevisionUUID)
		if err != nil {
			return nil, err
		}
		if rev.DraftUUID != draft.UUID.String() || rev.Status != skillmodel.SkillDefinitionRevisionStatusPublished ||
			rev.PublishedArtifactURI == "" || rev.PublishedChecksum == "" {
			return nil, ErrCapabilityNotGrantable
		}
		var fields map[string]json.RawMessage
		if err := utils.DecodeStrictJSON(rev.DefinitionJSON, &fields); err != nil {
			return nil, ErrCapabilityNotGrantable
		}
		var executor struct {
			Type         string `json:"type"`
			CapabilityID string `json:"capability_id"`
		}
		if err := json.Unmarshal(fields["executor"], &executor); err != nil {
			return nil, ErrCapabilityNotGrantable
		}
		if executor.Type != "capability" {
			continue // 内置计算和纯提示词不需要插件授权。
		}
		var requirements evidence.ToolRequirements
		if err := utils.DecodeStrictJSON(fields["tool_dependencies"], &requirements); err != nil ||
			requirements.Schema != evidence.ToolRequirementsSchema || len(requirements.Tools) != 1 {
			return nil, ErrCapabilityNotGrantable
		}
		tool := requirements.Tools[0]
		if !evidence.ValidToolDependency(tool) || tool.Binding.Kind != "capability" || tool.ToolKey != executor.CapabilityID {
			return nil, ErrCapabilityNotGrantable
		}
		if _, reserved := spu.Lookup(tool.ToolKey); reserved {
			spec, known := spu.ForOperation(tool.ToolKey, tool.Binding.ProviderVersion)
			if _, err := spu.ParseDefinition(rev.DefinitionJSON); err != nil || !known || pluginOwner(ag) != spu.Plugin ||
				ag.Key != spu.AgentKey || link.SkillID != spec.Skill || rev.PublishedChecksum != spec.Checksum() {
				return nil, ErrCapabilityNotGrantable
			}
		}
		snap, err := tools.LoadToolCapability(ctx, tenant, tool.Binding.CapabilityUUID, tool.Binding.ContractUUID)
		if err != nil {
			return nil, err
		}
		rec, contract, reg := snap.Record, snap.Contract, snap.Registration
		if op, reserved := spu.LookupAt(tool.ToolKey, tool.Binding.ProviderVersion); reserved && !op.Matches(&rec) {
			return nil, ErrCapabilityNotGrantable
		}
		if rec.PluginID != pluginOwner(ag) {
			continue // 跨插件须由管理员显式授权。
		}
		now := time.Now()
		if rec.CapabilityID != tool.ToolKey || rec.PluginVersion != tool.Binding.ProviderVersion ||
			!slices.Contains([]string{"published", "active", "ready"}, rec.Status) || rec.PublishedAt == nil || rec.PublishedAt.After(now) ||
			!CapabilityAgentUsable(rec) || !slices.Contains(CapabilityPermissionCodes(rec), tool.Permission.Code) ||
			contract.ProviderID != rec.PluginID || contract.CapabilityKey != rec.CapabilityID || contract.Version != tool.Version ||
			contract.Status != 1 || contract.LifecycleState != "published" ||
			(contract.EffectiveAt != nil && contract.EffectiveAt.After(now)) || (contract.DeprecatedAt != nil && !contract.DeprecatedAt.After(now)) ||
			reg.ContractRef != tool.Version || !registrationEnabled(reg.Status) || reg.PublishedAt == nil || reg.PublishedAt.After(now) {
			return nil, ErrCapabilityNotGrantable
		}
		key := grantableKey(rec.UUID, tool.Permission.Code)
		if !seen[key] {
			seen[key] = true
			grants = append(grants, agentmodel.AgentCapabilityGrant{
				Env: ag.Env, TenantUUID: tenant, AgentUUID: ag.UUID, CapabilityUUID: rec.UUID, CapabilityID: rec.CapabilityID,
				PluginID: rec.PluginID, PermissionCode: tool.Permission.Code, RiskLevel: riskLevelFromRecord(rec),
				Status: agentmodel.AgentCapabilityGrantStatusEnabled, Source: agentmodel.AgentCapabilityGrantSourcePlugin,
			})
		}
	}
	return grants, nil
}

// validatedGrants 在迁移前也对旧的全插件授权取交集。任何漂移都不能恢复归属基线。
func (s *Service) validatedGrants(ctx context.Context, ag *agentmodel.Agent) ([]agentmodel.AgentCapabilityGrant, error) {
	if ag == nil || ag.TenantUUID == nil || (reqctx.GetTenantUUID(ctx) != "" && reqctx.GetTenantUUID(ctx) != *ag.TenantUUID) {
		return nil, ErrCapabilityNotGrantable
	}
	rows, err := s.grants.ListByAgent(ctx, ag.Env, *ag.TenantUUID, ag.UUID)
	if err != nil {
		return nil, err
	}
	var automatic map[string]agentmodel.AgentCapabilityGrant
	filtered := rows[:0]
	for _, row := range rows {
		switch row.Source {
		case agentmodel.AgentCapabilityGrantSourceManual:
			filtered = append(filtered, row)
		case agentmodel.AgentCapabilityGrantSourcePlugin:
			if !ag.ManagedByPlugin || pluginOwner(ag) == "" {
				continue
			}
			if automatic == nil {
				wanted, err := s.pluginSkillGrants(ctx, ag)
				if err != nil {
					return nil, fmt.Errorf("agent.plugin_grant_dependency: %w", err)
				}
				automatic = make(map[string]agentmodel.AgentCapabilityGrant, len(wanted))
				for _, g := range wanted {
					automatic[grantableKey(g.CapabilityUUID, g.PermissionCode)] = g
				}
			}
			want, ok := automatic[grantableKey(row.CapabilityUUID, row.PermissionCode)]
			if ok && want.PluginID == row.PluginID && want.CapabilityID == row.CapabilityID && want.PermissionCode == row.PermissionCode {
				filtered = append(filtered, row)
			}
		}
	}
	return filtered, nil
}

func registrationEnabled(status string) bool {
	return slices.Contains([]string{"active", "published", "ready", "enabled"}, status)
}
