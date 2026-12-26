package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	agentrepo "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/repository"
	agentauthz "github.com/ArtisanCloud/PowerX/internal/service/agent_authz"
	skillsvc "github.com/ArtisanCloud/PowerX/internal/service/skills"
	"github.com/ArtisanCloud/PowerX/pkg/cache"
	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/evidence"
	coremodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	evidencemodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	capmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability"
	registry "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	skillmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/skills"
	skillrepo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/skills"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

const grantPlugin = "com.example.craft"

type grantFixture struct {
	db             *gorm.DB
	svc            *AgentService
	auth           *agentauthz.Service
	ctx            context.Context
	tenant, actor  string
	reader, writer uuid.UUID
}

func grantDB(t *testing.T) grantFixture {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{DisableForeignKeyConstraintWhenMigrating: true})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	prev := coremodel.PowerXSchema
	coremodel.PowerXSchema = "main"
	t.Cleanup(func() { coremodel.PowerXSchema = prev })
	require.NoError(t, db.AutoMigrate(&agentmodel.AgentCapabilityGrant{}, &agentmodel.AgentSkillBinding{},
		&skillmodel.SkillDefinitionDraft{}, &skillmodel.SkillDefinitionRevision{}, &registry.CapabilityRecord{},
		&registry.CapabilityRegistration{}, &registry.AdapterEndpoint{}, &capmodel.CapabilityContract{},
		&capmodel.CapabilityIOSchema{}, &capmodel.CapabilityTransportProfile{}, &evidencemodel.EvidenceSnapshot{}))
	require.NoError(t, db.Exec(`CREATE TABLE agents (id INTEGER PRIMARY KEY, uuid TEXT, env TEXT, tenant_uuid TEXT,
		key TEXT, status TEXT, owner_plugin_id TEXT, owner_tenant_uuid TEXT, managed_by_plugin BOOLEAN, deleted_at DATETIME)`).Error)
	f := grantFixture{db: db, tenant: uuid.NewString(), actor: uuid.NewString(), reader: uuid.New(), writer: uuid.New()}
	f.ctx = reqctx.WithIsRoot(reqctx.WithUserUUID(reqctx.WithTenantUUID(context.Background(), f.tenant), f.actor), true)
	for i, id := range []uuid.UUID{f.reader, f.writer} {
		require.NoError(t, db.Exec("INSERT INTO agents VALUES (?,?,'dev',?,?,'active',?,?,true,NULL)",
			i+1, id, f.tenant, id.String(), grantPlugin, f.tenant).Error)
	}
	// 仅替换本机插件进程校验，目录、依赖、实际 Agent 授权和事务均走生产实现。
	f.svc = NewAgentService(db, skillsvc.NewDependencyService(skillsvc.DependencyServiceOptions{
		Executors:         map[string]bool{"capability": true},
		ResponseContracts: map[string]bool{evidence.ReportSchemaV5: true},
		PinnedTools: func(context.Context, skillsvc.DependencyCheckInput, evidence.ToolDependency, *skillrepo.ToolCapabilitySnapshot) error {
			return nil
		},
	}))
	f.auth = agentauthz.NewServiceWithCache(db, cache.NewMemoryCache())
	return f
}

func (f grantFixture) publish(t *testing.T, tenant, operation string) evidence.ToolDependency {
	t.Helper()
	now := time.Now().Add(-time.Minute)
	tool := evidence.ToolDependency{
		DependencyKey: "craft", ToolKey: grantPlugin + ".sample." + operation, Version: "1.0.0",
		InputSchema:  evidence.ToolSchemaRef{ID: "example.craft.input/v1", SHA256: "sha256:" + strings.Repeat("a", 64)},
		OutputSchema: evidence.ToolSchemaRef{ID: "example.craft.output/v1", SHA256: "sha256:" + strings.Repeat("b", 64)},
		Permission:   evidence.ToolPermission{Actor: "admin_user", Code: grantPlugin + ".sample:" + operation},
		Binding: evidence.ToolBinding{Kind: "capability", CapabilityUUID: uuid.NewString(), ContractUUID: uuid.NewString(),
			ProviderVersion: "1.0.0", Protocol: "http", ImplementationSHA256: "sha256:" + strings.Repeat("c", 64)},
	}
	annotations, err := json.Marshal(map[string]any{"permission_codes": []string{tool.Permission.Code, grantPlugin + ".sample:other"}, "risk_level": "low"})
	require.NoError(t, err)
	require.NoError(t, f.db.Create(&registry.CapabilityRecord{
		UUID: uuid.MustParse(tool.Binding.CapabilityUUID), CapabilityID: tool.ToolKey, PluginID: grantPlugin, PluginVersion: "1.0.0",
		Title: operation, Annotations: annotations, Status: "published", PublishedAt: &now,
		Protocols: datatypes.JSON(`[{"channel":"http","endpoint":"/craft","actor_context":"admin_user","auth_type":"jwt"}]`),
	}).Error)
	contract := capmodel.CapabilityContract{TenantUUID: tenant, CapabilityKey: tool.ToolKey, Version: tool.Version,
		ProviderID: grantPlugin, ContractUUID: uuid.MustParse(tool.Binding.ContractUUID), LifecycleState: "published", Status: 1}
	require.NoError(t, f.db.Create(&contract).Error)
	require.NoError(t, f.db.Create(&capmodel.CapabilityTransportProfile{TenantUUID: tenant, ContractID: contract.ID, CapabilityKey: tool.ToolKey, Transport: "http", Mode: "sync", TimeoutMillis: 1000, Status: 1}).Error)
	for direction, schema := range map[string]evidence.ToolSchemaRef{"input": tool.InputSchema, "output": tool.OutputSchema} {
		require.NoError(t, f.db.Create(&capmodel.CapabilityIOSchema{TenantUUID: tenant, ContractID: contract.ID, Direction: direction, Format: "json_schema", SchemaURI: schema.ID, SchemaHash: schema.SHA256, Status: 1}).Error)
	}
	reg := registry.CapabilityRegistration{TenantUUID: tenant, CapabilityID: tool.ToolKey, ContractRef: tool.Version, Status: "published", Version: 1, PublishedAt: &now, RoutingPolicyID: uuid.New()}
	require.NoError(t, f.db.Create(&reg).Error)
	require.NoError(t, f.db.Create(&registry.AdapterEndpoint{RegistrationID: reg.ID, TenantUUID: tenant, CapabilityID: tool.ToolKey, AdapterID: operation, TransportType: "http", IsActive: true, Weight: 1, TimeoutMS: 1000}).Error)
	definition, err := json.Marshal(map[string]any{
		"schema": skillsvc.SkillDefinitionSchemaV2,
		"executor": map[string]any{"type": "capability", "capability_id": tool.ToolKey,
			"output_mode": "response_envelope", "response_contract": evidence.ReportSchemaV5},
		"tool_dependencies": evidence.ToolRequirements{Schema: evidence.ToolRequirementsSchema, Tools: []evidence.ToolDependency{tool}},
	})
	require.NoError(t, err)
	d := skillmodel.SkillDefinitionDraft{TenantUUID: tenant, SkillID: operation, Status: "published", CurrentRevisionUUID: uuid.NewString()}
	d.UUID = uuid.New()
	require.NoError(t, f.db.Create(&d).Error)
	r := skillmodel.SkillDefinitionRevision{TenantUUID: tenant, DraftUUID: d.UUID.String(), RevisionNumber: 1, DefinitionJSON: definition, Status: "published", PublishedArtifactURI: "local://isolated/skill", PublishedChecksum: "sha256:fixture"}
	r.UUID = uuid.MustParse(d.CurrentRevisionUUID)
	require.NoError(t, f.db.Create(&r).Error)
	return tool
}

func (f grantFixture) sync(id uuid.UUID, keys ...string) error {
	return f.svc.ReplacePluginRegistryGrantsFromSkills(f.ctx, "dev", &f.tenant, id, grantPlugin, keys, f.actor)
}

func (f grantFixture) check(t *testing.T, id uuid.UUID, tool evidence.ToolDependency, allowed bool) {
	t.Helper()
	res, err := f.auth.AuthorizeCapability(f.ctx, agentauthz.AuthorizeInput{
		TenantUUID: f.tenant, Env: "dev", AgentUUID: id, IsRoot: true, UserUUID: f.actor,
		CapabilityID: tool.ToolKey, PermissionCode: tool.Permission.Code,
	})
	require.NoError(t, err)
	require.Equal(t, allowed, res.Allowed, res.DenyReason)
}

func TestPluginAgentGrantIsolation(t *testing.T) {
	f := grantDB(t)
	read := f.publish(t, f.tenant, "read")
	write := f.publish(t, f.tenant, "write")
	foreign := f.publish(t, uuid.NewString(), "foreign")
	require.NoError(t, f.sync(f.reader, "read", "read"))
	require.NoError(t, f.sync(f.writer, "write"))
	require.NoError(t, f.sync(f.reader, "read"))
	f.check(t, f.reader, read, true)
	f.check(t, f.reader, write, false)
	f.check(t, f.writer, write, true)
	f.check(t, f.writer, read, false)
	extra := read
	extra.Permission.Code = grantPlugin + ".sample:other"
	f.check(t, f.reader, extra, false)
	grants, err := f.auth.ListAgentGrants(f.ctx, "dev", f.tenant, f.reader)
	require.NoError(t, err)
	require.Len(t, grants, 1)
	require.Equal(t, read.Permission.Code, grants[0].PermissionCode)
	require.Equal(t, "plugin_registry", grants[0].Source)
	require.Error(t, f.sync(f.reader, "foreign"))
	require.ErrorIs(t, f.svc.ReplacePluginRegistryGrantsFromSkills(f.ctx, "dev", &f.tenant, f.reader, "com.other", nil, f.actor), ErrAgentOwnerForbidden)
	f.check(t, f.reader, read, true)
	f.check(t, f.reader, foreign, false)
	effective, err := f.auth.ResolveEffectivePermissions(f.ctx, "dev", f.tenant, f.actor, "", 0, true, f.reader)
	require.NoError(t, err)
	var candidates []string
	for _, item := range effective.Items {
		require.NotEqual(t, foreign.ToolKey, item.CapabilityID)
		if item.EffectiveAllowed {
			candidates = append(candidates, item.PermissionCode)
		}
	}
	require.Equal(t, []string{read.Permission.Code}, candidates)
	_, err = f.auth.ResolveEffectivePermissions(reqctx.WithTenantUUID(f.ctx, uuid.NewString()), "dev", f.tenant, f.actor, "", 0, true, f.reader)
	require.Error(t, err)
	require.NoError(t, f.sync(f.reader))
	f.check(t, f.reader, read, false)
	f.check(t, f.writer, write, true)
}

func TestPluginAgentExistingGrantImpact(t *testing.T) {
	f := grantDB(t)
	read := f.publish(t, f.tenant, "read")
	write := f.publish(t, f.tenant, "write")
	require.NoError(t, f.sync(f.reader, "read"))
	legacy := agentmodel.AgentCapabilityGrant{
		Env: "dev", TenantUUID: f.tenant, AgentUUID: f.reader, CapabilityUUID: uuid.MustParse(write.Binding.CapabilityUUID),
		CapabilityID: write.ToolKey, PluginID: grantPlugin, PermissionCode: write.Permission.Code,
		Status: "enabled", Source: "plugin_registry",
	}
	require.NoError(t, f.db.Create(&legacy).Error)
	impact, err := f.auth.PluginGrantPreview(f.ctx, "dev", f.tenant, f.reader)
	require.NoError(t, err)
	require.Len(t, impact.Proposed, 1)
	require.Equal(t, read.Permission.Code, impact.Proposed[0].PermissionCode)
	require.Len(t, impact.Withdrawn, 3)
	require.Equal(t, write.ToolKey, impact.Withdrawn[0].CapabilityID)
	require.Equal(t, "plugin_registry", impact.Withdrawn[0].Source)
	require.Equal(t, "owner_baseline", impact.Withdrawn[1].Source)
	f.check(t, f.reader, write, false)
	rows, err := agentrepo.NewAgentCapabilityGrantRepository(f.db).ListByAgent(f.ctx, "dev", f.tenant, f.reader)
	require.NoError(t, err)
	require.Len(t, rows, 2, "预检不更改旧绑定")
	require.NoError(t, f.sync(f.reader, "read"))
	rows, err = agentrepo.NewAgentCapabilityGrantRepository(f.db).ListByAgent(f.ctx, "dev", f.tenant, f.reader)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, read.ToolKey, rows[0].CapabilityID)
	require.NoError(t, f.db.Model(&agentmodel.AgentSkillBinding{}).Where("agent_id = ?", 1).Update("enabled", false).Error)
	f.check(t, f.reader, read, false)
}

func TestPluginAgentManualDenyAndRevocation(t *testing.T) {
	f := grantDB(t)
	read := f.publish(t, f.tenant, "read")
	write := f.publish(t, f.tenant, "write")
	require.NoError(t, f.sync(f.reader, "read"))
	_, err := f.auth.PatchAgentGrants(f.ctx, "dev", f.tenant, f.reader, f.actor, []agentauthz.AgentGrantInput{{
		CapabilityUUID: uuid.MustParse(write.Binding.CapabilityUUID), PermissionCode: write.Permission.Code, Enabled: false,
	}})
	require.NoError(t, err)
	require.ErrorContains(t, f.sync(f.reader, "write"), "skill.tool_dependency_denied")
	f.check(t, f.reader, read, true)
	f.check(t, f.reader, write, false)
	require.NoError(t, f.sync(f.reader, "read"))
	rows, err := f.auth.ListAgentGrants(f.ctx, "dev", f.tenant, f.reader)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, "manual", rows[1].Source)
	require.Equal(t, "disabled", rows[1].Status)
	require.NoError(t, f.db.Create(&registry.CapabilityRegistration{
		TenantUUID: f.tenant, CapabilityID: read.ToolKey, ContractRef: read.Version, Version: 2, Status: "disabled", RoutingPolicyID: uuid.New(),
	}).Error)
	f.check(t, f.reader, read, false)
	require.Error(t, f.sync(f.reader, "read"))
}

func TestPluginAgentMultipleSkillsAndIndependentGrants(t *testing.T) {
	f := grantDB(t)
	status := f.publish(t, f.tenant, "status")
	stock := f.publish(t, f.tenant, "stock")
	write := f.publish(t, f.tenant, "write")

	// 同一个托管 Agent 的 PATCH 使用完整列表。失败时保留之前的绑定和授权。
	const agentID = 1
	update := func(keys ...string) error {
		ag, err := f.svc.Update(f.ctx, "dev", &f.tenant, agentID, AgentPatch{CallerPluginID: grantPlugin, SkillIDs: &keys})
		if err == nil {
			require.Equal(t, f.reader, ag.UUID)
		}
		return err
	}
	assertBindings := func(keys ...string) {
		t.Helper()
		rows, err := agentrepo.NewAgentSkillBindingRepository(f.db).ListByAgent(f.ctx, "dev", &f.tenant, agentID)
		require.NoError(t, err)
		var got []string
		for _, row := range rows {
			got = append(got, row.SkillID)
		}
		require.Equal(t, keys, got)
	}

	require.NoError(t, update("status"))
	f.check(t, f.reader, stock, false)
	require.NoError(t, update("status", "stock", "status"))
	assertBindings("status", "stock")
	f.check(t, f.reader, status, true)
	f.check(t, f.reader, stock, true)
	f.check(t, f.reader, write, false)
	grants, err := f.auth.ListAgentGrants(f.ctx, "dev", f.tenant, f.reader)
	require.NoError(t, err)
	require.Len(t, grants, 2)

	require.Error(t, update("stock", "missing"))
	assertBindings("status", "stock")
	f.check(t, f.reader, status, true)
	f.check(t, f.reader, stock, true)

	require.NoError(t, update("status"))
	assertBindings("status")
	f.check(t, f.reader, status, true)
	f.check(t, f.reader, stock, false)
	_, err = f.auth.PatchAgentGrants(f.ctx, "dev", f.tenant, f.reader, f.actor, []agentauthz.AgentGrantInput{{
		CapabilityUUID: uuid.MustParse(stock.Binding.CapabilityUUID), PermissionCode: stock.Permission.Code, Enabled: false,
	}})
	require.NoError(t, err)
	require.ErrorContains(t, update("status", "stock"), "skill.tool_dependency_denied")
	assertBindings("status")
	f.check(t, f.reader, status, true)
	f.check(t, f.reader, stock, false)
	f.check(t, f.reader, write, false)
}

func TestPluginAgentSkillDependencyLimits(t *testing.T) {
	f := grantDB(t)
	status := f.publish(t, f.tenant, "status")
	stock := f.publish(t, f.tenant, "stock")
	stock.DependencyKey = "stock"
	require.NoError(t, f.sync(f.reader, "status", "stock"))
	checker := f.svc.skillDependencies.ForAgentBinding(f.db)
	check := func(tools ...evidence.ToolDependency) error {
		return checker.Check(f.ctx, skillsvc.DependencyCheckInput{
			TenantUUID: f.tenant, Stage: skillsvc.DependencyBind, Env: "dev", AgentID: 1,
			Definition: map[string]any{
				"schema": skillsvc.SkillDefinitionSchemaV2,
				"executor": map[string]any{"type": "capability", "capability_id": tools[0].ToolKey,
					"output_mode": "response_envelope", "response_contract": evidence.ReportSchemaV5},
				"tool_dependencies": evidence.ToolRequirements{Schema: evidence.ToolRequirementsSchema, Tools: tools},
			},
		})
	}
	require.NoError(t, check(status))
	require.NoError(t, check(stock))
	require.ErrorContains(t, check(status, stock), "skill.tool_dependency_invalid")

	// 业务路由的服务身份不能直接当作已发布 Skill 的用户授权。
	status.Permission.Actor = "service_actor"
	protocols := datatypes.JSON(`[{"channel":"http","endpoint":"/craft","actor_context":"service_actor","resource_scope":"tenant"}]`)
	require.NoError(t, f.db.Model(&registry.CapabilityRecord{}).
		Where("uuid = ?", status.Binding.CapabilityUUID).Update("protocols", protocols).Error)
	require.ErrorContains(t, check(status), "skill.tool_dependency_denied")
}
