package skills

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	agentrepo "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/repository"
	skillmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/skills"
	skillrepo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/skills"
	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/ArtisanCloud/PowerX/pkg/utils"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func (p *pluginToolRuntime) checkRouted(ctx context.Context, in DependencyCheckInput, tool ToolDependencyV2, snap *skillrepo.ToolCapabilitySnapshot) error {
	fail := func() error { return dependencyError(in, "skill.tool_protocol_unavailable", tool.DependencyKey, nil) }
	spec, known := spu.ForOperation(tool.ToolKey, tool.Binding.ProviderVersion)
	op, ok := spu.LookupAt(tool.ToolKey, tool.Binding.ProviderVersion)
	if !known || !ok || op.ID != spec.Read || snap == nil || !op.Matches(&snap.Record) || !op.Registered(snap.Registration, in.TenantUUID, time.Now()) ||
		!snap.Contract.ToolGrantRequired || snap.Contract.SecurityScope != op.Permission() || len(snap.Contract.IOSchemas) != 2 ||
		len(snap.Contract.TransportProfiles) != 1 || p == nil || p.plugins == nil {
		return fail()
	}
	profile := snap.Contract.TransportProfiles[0]
	if profile == nil || profile.Mode != "only" || profile.TimeoutMillis != 10000 || profile.Streaming ||
		!emptyOptions(profile.EndpointSelector) || !emptyOptions(profile.RetryPolicy) || !emptyOptions(profile.QoS) {
		return fail()
	}
	for _, schema := range snap.Contract.IOSchemas {
		if schema == nil || schema.Format != "json_schema" || !emptyOptions(schema.ValidationRules) {
			return fail()
		}
	}
	manager := p.plugins()
	runtime, ok := manager.(plugin_mgr.PinnedHTTPRuntime)
	if !ok {
		return fail()
	}
	plugin, err := manager.Get(ctx, spu.Plugin)
	if err != nil || plugin.ID != spu.Plugin || plugin.Version != spec.Version || plugin.State != plugin_mgr.StateEnabled ||
		plugin.Revision == "" || plugin.ActivationID == "" || !plugin.Runtime.PinExecutable ||
		plugin.Endpoints.HTTPBasePath != spu.HTTPBase || plugin.Paths.Root == "" {
		return fail()
	}
	if _, err := spu.VerifyPackage(plugin.Paths.Root, plugin.Version); err != nil {
		return fail()
	}
	if _, err := spec.ReviewedSkillFiles(plugin.Paths.Root); err != nil {
		return fail()
	}
	proof, err := runtime.PinHTTP(ctx, plugin.ID, plugin.Version, tool.Binding.ImplementationSHA256)
	if err != nil || proof.Generation == "" || proof.PluginID != plugin.ID || proof.Version != plugin.Version || proof.ImplementationSHA256 != tool.Binding.ImplementationSHA256 {
		return fail()
	}
	return nil
}

func emptyOptions(raw []byte) bool {
	var obj map[string]any
	return len(raw) == 0 || (json.Unmarshal(raw, &obj) == nil && len(obj) == 0)
}

// RoutedSkill is the identity included in the route snapshot. An updated
// revision or a replaced executable requires a fresh, reviewed publication.
type RoutedSkill struct {
	Registry, Revision       uuid.UUID
	Checksum, Implementation string
}

// CheckSPUStatusSkill reads both the plugin registry and the active tenant
// definition. Only the business router can consume this kind of dependency.
// It never launches a tool and never derives an auxiliary grant from read.
func CheckSPUStatusSkill(ctx context.Context, db *gorm.DB, ag *agentmodel.Agent) (RoutedSkill, error) {
	spec, _ := spu.ForSkill(spu.Skill, spu.Version)
	return CheckSPUSkill(ctx, db, ag, spec)
}

func CheckSPUSkill(ctx context.Context, db *gorm.DB, ag *agentmodel.Agent, spec spu.Profile) (RoutedSkill, error) {
	fail := func() (RoutedSkill, error) { return RoutedSkill{}, spu.ErrUnavailable }
	if db == nil || ag == nil || ag.ID == 0 || ag.UUID == uuid.Nil || ag.Key != spu.AgentKey || ag.Status != agentmodel.AgentStatusActive ||
		!ag.ManagedByPlugin || ag.OwnerPluginID == nil || *ag.OwnerPluginID != spu.Plugin || ag.TenantUUID == nil ||
		ag.OwnerTenantUUID == nil || *ag.TenantUUID != *ag.OwnerTenantUUID || *ag.TenantUUID == "" {
		return fail()
	}
	tenant := *ag.TenantUUID
	links, err := agentrepo.NewAgentSkillBindingRepository(db).ListByAgent(ctx, ag.Env, &tenant, ag.ID)
	if err != nil || !slices.ContainsFunc(links, func(link agentmodel.AgentSkillBinding) bool {
		return link.SkillID == spec.Skill && link.Enabled
	}) {
		return fail()
	}
	record, err := skillrepo.NewSkillRegistryRepository(db).GetLatestPublished(ctx, spec.Skill)
	if err != nil || record.UUID == uuid.Nil || record.Version != spec.Version || record.Source != skillmodel.SkillSourcePlugin ||
		record.PublishedAt == nil || record.PublishedAt.After(time.Now()) || !record.IsLatestPublished ||
		!spec.RegistryManifest(record.Version, record.BundleURI, record.Checksum, record.ManifestJSON) {
		return fail()
	}
	var manifest struct {
		PluginSkillManifest
		Capability string `json:"capability"`
	}
	if json.Unmarshal(record.ManifestJSON, &manifest) != nil || ValidatePluginSkillManifest(manifest.PluginSkillManifest) != nil ||
		manifest.SkillID != spec.Skill || manifest.Provider != spu.Plugin || manifest.Version != spec.Version || manifest.Capability != spec.Read ||
		manifest.Executor.Type != "capability" || manifest.Executor.Capability != spec.Read || manifest.Executor.PrepareCapability != spec.Prepare ||
		(len(manifest.ActionCapabilities) != 0 && (len(manifest.ActionCapabilities) != 1 || manifest.ActionCapabilities["lookup"] != spec.Read)) ||
		manifest.Executor.Method != "" || manifest.Executor.Path != "" || len(manifest.Executor.ActionMap) != 1 || manifest.Executor.ActionMap["lookup"] != spec.Read {
		return fail()
	}
	repo := skillrepo.NewSkillDefinitionRepository(db)
	draft, err := repo.GetDraftBySkillID(ctx, tenant, spec.Skill)
	if err != nil || draft.Status != skillmodel.SkillDefinitionDraftStatusPublished || draft.CurrentRevisionUUID == "" {
		return fail()
	}
	rev, err := repo.GetCurrentRevision(ctx, tenant, draft.UUID.String())
	if err != nil || rev.DraftUUID != draft.UUID.String() || rev.UUID.String() != draft.CurrentRevisionUUID ||
		rev.Status != skillmodel.SkillDefinitionRevisionStatusPublished || rev.PublishedChecksum != spec.Checksum() || requireObjectURI(rev.PublishedArtifactURI) != nil {
		return fail()
	}
	source, err := repo.GetPackageSource(ctx, tenant, draft.PackageSourceUUID)
	if err != nil || source.SourceKind != skillmodel.SkillPackageSourceExternalImport || source.Checksum != spec.Checksum() ||
		source.ArtifactURI != rev.PublishedArtifactURI {
		return fail()
	}
	tool, err := spu.ParseDefinition(rev.DefinitionJSON)
	if err != nil || tool.ToolKey != spec.Read || tool.Binding.ProviderVersion != spec.Version {
		return fail()
	}
	var definition map[string]any
	if utils.DecodeStrictJSON(rev.DefinitionJSON, &definition) != nil {
		return fail()
	}
	in := DependencyCheckInput{TenantUUID: tenant, Stage: DependencyExecute, Env: ag.Env, AgentID: ag.ID,
		Definition: definition, skillID: draft.SkillID, checksum: rev.PublishedChecksum, routed: true}
	if NewRuntimeDependencyService(db).ForAgentBinding(db).Check(ctx, in) != nil {
		return fail()
	}
	return RoutedSkill{Registry: record.UUID, Revision: rev.UUID, Checksum: record.Checksum, Implementation: tool.Binding.ImplementationSHA256}, nil
}
