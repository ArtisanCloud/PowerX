package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ArtisanCloud/PowerX/config"
	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	localdriver "github.com/ArtisanCloud/PowerX/internal/infra/media/driver/local"
	mediamgr "github.com/ArtisanCloud/PowerX/internal/infra/media/manager"
	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	agentsvc "github.com/ArtisanCloud/PowerX/internal/service/agent"
	authz "github.com/ArtisanCloud/PowerX/internal/service/agent_authz"
	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	adapter "github.com/ArtisanCloud/PowerX/internal/service/agent_routing/spustatus"
	catalog "github.com/ArtisanCloud/PowerX/internal/service/capability_registry"
	caprouter "github.com/ArtisanCloud/PowerX/internal/service/capability_registry/router"
	"github.com/ArtisanCloud/PowerX/internal/service/skills"
	model "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	capmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability"
	reg "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	iam "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/iam"
	install "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/plugin_install"
	settings "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/setting"
	skillmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/skills"
	tenants "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/tenant"
	skillrepo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/skills"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	statusRoot = "../../../service/agent_routing/spustatus/testdata/0.4.15"
	tenantA    = "00000000-0000-4000-8000-000000000001"
	tenantB    = "00000000-0000-4000-8000-000000000002"
)

// Replace only the external process boundary. The contract, Skill, IAM,
// registry, routing and signing services below use their real implementations.
type statusRuntime struct {
	plugin_mgr.Manager
	admin     context.Context
	admission StatusAdmission
	principal adapter.Principal
	plugin    plugin_mgr.Plugin
	image     string
	request   func(plugin_mgr.PinnedHTTPRequest) ([]byte, error)
	calls     []string
}

func (s *statusRuntime) Get(_ context.Context, id string) (plugin_mgr.Plugin, error) {
	if id != spu.Plugin {
		return plugin_mgr.Plugin{}, routing.ErrDenied
	}
	return s.plugin, nil
}

func (s *statusRuntime) PinHTTP(_ context.Context, id, version, hash string) (plugin_mgr.PinnedHTTPIdentity, error) {
	if id != s.plugin.ID || version != s.plugin.Version || hash != s.image || !s.plugin.Runtime.PinExecutable {
		return plugin_mgr.PinnedHTTPIdentity{}, routing.ErrDenied
	}
	return plugin_mgr.PinnedHTTPIdentity{PluginID: id, Version: version, Generation: s.plugin.ActivationID, ImplementationSHA256: hash}, nil
}

func (s *statusRuntime) InvokePinnedHTTP(ctx context.Context, proof plugin_mgr.PinnedHTTPIdentity, in plugin_mgr.PinnedHTTPRequest) ([]byte, error) {
	live, err := s.PinHTTP(ctx, proof.PluginID, proof.Version, proof.ImplementationSHA256)
	if err != nil || live != proof || in.Method != "POST" || !strings.HasPrefix(in.Headers["Authorization"], "Bearer ") {
		return nil, routing.ErrDenied
	}
	s.calls = append(s.calls, filepath.Base(in.Path))
	return s.request(in)
}

func statusDB(t *testing.T) *gorm.DB {
	t.Helper()
	before := model.PowerXSchema
	model.PowerXSchema = "main"
	t.Cleanup(func() { model.PowerXSchema = before })
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true, Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	require.NoError(t, db.AutoMigrate(
		&agentmodel.AgentRunSnapshot{}, &agentmodel.AgentAccessGrant{}, &agentmodel.AgentCapabilityGrant{}, &agentmodel.AgentSkillBinding{},
		&skillmodel.SkillRegistryRecord{}, &skillmodel.SkillCapabilityBinding{}, &skillmodel.SkillPackageSource{},
		&skillmodel.SkillDefinitionDraft{}, &skillmodel.SkillDefinitionRevision{},
		&capmodel.CapabilityContract{}, &capmodel.CapabilityIOSchema{}, &capmodel.CapabilityTransportProfile{},
		&capmodel.CapabilityErrorTaxonomy{}, &capmodel.CapabilityContractErrorTaxonomy{},
		&reg.CapabilityRecord{}, &reg.CapabilityRegistration{}, &reg.AdapterEndpoint{}, &reg.RoutingPolicy{},
		&reg.FallbackPlan{}, &reg.WorkflowTemplateRef{}, &reg.CapabilitySyncJob{},
		&iam.Permission{}, &iam.Role{}, &iam.RolePermission{}, &iam.RoleBinding{}, &iam.MemberAssignment{},
		&install.Installation{}, &settings.PluginInstanceConfig{},
		&m.RoutingRevision{}, &m.RoutingBinding{}, &m.RoutingOverride{}, &m.RoutingPlan{}, &m.RoutingTask{}, &m.RoutingOperation{}, &m.RoutingEvent{}))
	// The two production models have PostgreSQL-specific jsonb defaults.
	require.NoError(t, db.Exec(`CREATE TABLE agents (id INTEGER PRIMARY KEY, uuid TEXT UNIQUE, env TEXT, tenant_uuid TEXT, key TEXT,
		name TEXT, description TEXT, type_id TEXT, scene TEXT, prompt_seed TEXT, persona TEXT, source TEXT, owner_plugin_id TEXT,
		owner_tenant_uuid TEXT, managed_by_plugin BOOLEAN, scope TEXT, visibility TEXT, status TEXT, default_persona_id INTEGER,
		blueprint_refs TEXT DEFAULT '[]', intent_cards_ref TEXT DEFAULT '[]', tool_allowlist TEXT DEFAULT '[]', session_singleton BOOLEAN,
		default_ttl_days INTEGER, default_max_kb INTEGER, default_max_tokens INTEGER, kb_strategy TEXT, meta TEXT DEFAULT '{}',
		created_at DATETIME, updated_at DATETIME, deleted_at DATETIME, UNIQUE(env,tenant_uuid,key))`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE agent_settings (id INTEGER PRIMARY KEY, env TEXT, tenant_uuid TEXT, agent_id INTEGER,
		provider TEXT, model TEXT, params TEXT, override_flags TEXT, quota_policy TEXT, health_status TEXT, health_info TEXT,
		created_at DATETIME, updated_at DATETIME, deleted_at DATETIME, UNIQUE(env,tenant_uuid,agent_id))`).Error)
	for _, name := range []string{(&iam.Member{}).TableName(), (&iam.User{}).TableName(), (&tenants.Tenant{}).TableName()} {
		require.NoError(t, db.Exec("CREATE TABLE "+name+` (id INTEGER PRIMARY KEY, uuid TEXT, tenant_uuid TEXT,
			user_id INTEGER, user_uuid TEXT, status INTEGER, is_root BOOLEAN, deleted_at DATETIME)`).Error)
	}
	return db
}

func statusAsset(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(statusRoot, name))
	require.NoError(t, err)
	return data
}

func syncStatusSkill(t *testing.T, ctx context.Context, db *gorm.DB) {
	t.Helper()
	spec, _ := spu.ForSkill(spu.Skill, spu.Version)
	syncSPUSkill(t, ctx, db, spec, statusRoot)
}

func syncSPUSkill(t *testing.T, ctx context.Context, db *gorm.DB, spec spu.Profile, dir string) {
	t.Helper()
	member := reqctx.GetMemberUUID(ctx)
	data, err := os.ReadFile(filepath.Join(dir, spec.SyncPath()))
	require.NoError(t, err)
	var manifest map[string]any
	require.NoError(t, json.Unmarshal(data, &manifest))
	for _, name := range []string{"response_guidance", "action_optional_args", "slot_mapping", "pending_task_policy", "state_contract", "result_presentation", "output_schema", "prompt_spec"} {
		manifest[name] = map[string]any{}
	}
	manifest["plugin_skill_id"], manifest["source"], manifest["sync_source"] = "", "plugin", "plugin_registry"
	manifest["action_capabilities"] = map[string]string{"lookup": spec.Read}
	raw, err := json.Marshal(manifest)
	require.NoError(t, err)
	require.Equal(t, spec.RegistryChecksum, "sha256:"+spu.Digest(raw))
	importer := skills.NewImportService(skillrepo.NewSkillRegistryRepository(db), nil).
		WithCapabilityBindingRepository(skillrepo.NewSkillCapabilityBindingRepository(db))
	_, err = importer.ImportPluginPublished(ctx, skills.ImportRequest{SkillID: spec.Skill, Version: spec.Version,
		Source: "plugin", BundleURI: "plugin-registry://" + spu.Plugin + "/" + spec.Skill + "/" + spec.Version, Checksum: "sha256:" + spu.Digest(raw),
		Manifest: raw, ImportType: skills.ImportTypeUpload, Operator: member}, "plugin registry sync")
	require.NoError(t, err)
}

func bindStatusSkill(t *testing.T, ctx context.Context, db *gorm.DB, p adapter.Principal) {
	t.Helper()
	tenant := p.Tenant.String()
	ag := agentsvc.NewAgentService(db, skills.NewRuntimeDependencyService(db))
	var draft struct {
		Env         string   `json:"env"`
		Key         string   `json:"key"`
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Status      string   `json:"status"`
		Owner       string   `json:"ownerPluginId"`
		Managed     bool     `json:"managedByPlugin"`
		Skills      []string `json:"skillIds"`
	}
	require.NoError(t, json.Unmarshal(statusAsset(t, spu.SkillPath+"locales/zh-CN/agent-draft.json"), &draft))
	require.Equal(t, p.Env, draft.Env)
	require.Equal(t, spu.AgentKey, draft.Key)
	require.Equal(t, "PowerXECommerce", draft.Name)
	require.Equal(t, "draft", draft.Status)
	require.Equal(t, spu.Plugin, draft.Owner)
	require.True(t, draft.Managed)
	require.Equal(t, []string{spu.Skill}, draft.Skills)
	row := &agentmodel.Agent{Key: draft.Key, Name: draft.Name, Description: draft.Description, Status: draft.Status,
		Source: "plugin:" + draft.Owner, ManagedByPlugin: draft.Managed, OwnerPluginID: &draft.Owner, OwnerTenantUUID: &tenant}
	row.UUID = p.Agent
	created, err := ag.Create(ctx, draft.Env, &tenant, row)
	require.NoError(t, err)
	require.Equal(t, p.Agent, created.UUID)
	var settings agentmodel.AgentSetting
	require.NoError(t, db.Where("agent_id = ? AND tenant_uuid = ?", created.ID, tenant).Take(&settings).Error)
	require.NoError(t, ag.ReplacePluginRegistryGrantsFromSkills(ctx, draft.Env, &tenant, created.UUID, draft.Owner, draft.Skills, reqctx.GetUserUUID(ctx)))
	var grants []agentmodel.AgentCapabilityGrant
	require.NoError(t, db.Find(&grants).Error)
	require.Len(t, grants, 1)
	require.Equal(t, spu.Read, grants[0].CapabilityID)
}

// Grant fixture access separately to the member and the agent. In particular,
// binding the Skill must not synthesize inspection or preparation grants.
func grantStatusFixture(t *testing.T, ctx context.Context, db *gorm.DB, p adapter.Principal) {
	t.Helper()
	tenant := p.Tenant.String()
	svc := authz.NewServiceWithCache(db, nil)
	access, err := svc.PatchAgentAccessGrants(ctx, p.Env, tenant, p.Agent, reqctx.GetUserUUID(ctx), []authz.AgentAccessGrantInput{
		{SubjectType: "member", SubjectUUID: p.Member.String(), Enabled: true},
	})
	require.NoError(t, err)
	require.Len(t, access, 1)
	var changes []authz.AgentGrantInput
	role := iam.Role{TenantUUID: tenant, Code: "status_reader", Name: "读者", Scope: "tenant"}
	role.UUID = uuid.New()
	require.NoError(t, db.Create(&role).Error)
	require.NoError(t, db.Create(&iam.RoleBinding{TenantUUID: tenant, RoleID: role.ID, RoleUUID: role.UUID.String(),
		SubjectType: iam.SubMember, SubjectID: 1, SubjectUUID: p.Member.String()}).Error)
	for _, op := range spu.Operations() {
		var permission iam.Permission
		module, resource, action := op.IAM()
		require.NoError(t, db.Where("module = ? AND resource = ? AND action = ?", module, resource, action).Take(&permission).Error)
		require.NoError(t, db.Create(&iam.RolePermission{
			RoleID: role.ID, PermissionID: permission.ID, RoleUUID: role.UUID, PermissionUUID: permission.PermissionUUID,
		}).Error)
		if op.ID != spu.Read {
			var row reg.CapabilityRecord
			require.NoError(t, db.Where("capability_id = ?", op.ID).Take(&row).Error)
			changes = append(changes, authz.AgentGrantInput{CapabilityUUID: row.UUID, PermissionCode: op.Permission(), Enabled: true})
		}
	}
	grants, err := svc.PatchAgentGrants(ctx, p.Env, tenant, p.Agent, reqctx.GetUserUUID(ctx), changes)
	require.NoError(t, err)
	require.Len(t, grants, 3)
	for _, g := range grants {
		op, ok := spu.Lookup(g.CapabilityID)
		require.True(t, ok)
		require.Equal(t, op.Permission(), g.PermissionCode)
		module, resource, action, valid := authz.ParsePermissionCodeForPlugin(g.PermissionCode, g.PluginID)
		require.True(t, valid)
		require.Equal(t, op.LocalPermission, module+"."+resource+":"+action)
	}
}

func installSPUPermissions(t *testing.T, db *gorm.DB, ops [3]spu.Operation) {
	t.Helper()
	for _, op := range ops {
		module, resource, action := op.IAM()
		meta, err := json.Marshal(map[string]any{
			"type": "api", "permission": op.LocalPermission, "independent": true, "plugin_id": spu.Plugin,
			"protocol_bindings": []any{map[string]string{"channel": "rest", "method": "POST", "path": op.Path(), "actor_context": "service_actor", "resource_scope": "tenant"}},
		})
		require.NoError(t, err)
		require.NoError(t, db.Create(&iam.Permission{PermissionUUID: uuid.New(), Module: module, Resource: resource, Action: action,
			Source: "plugin:" + spu.Plugin, Effect: "allow", Meta: meta, Status: iam.PermissionStatusActive}).Error)
	}
}

func statusFixture(t *testing.T, tenant, key, image string, request func(plugin_mgr.PinnedHTTPRequest) ([]byte, error)) (*gorm.DB, context.Context, routing.Run, *routing.Router, *statusRuntime) {
	t.Helper()
	db := statusDB(t)
	p := adapter.Principal{Tenant: uuid.MustParse(tenant), Env: "dev", Installation: uuid.New(), Revision: uuid.NewString(), Implementation: image,
		Agent: uuid.MustParse("00000000-0000-4000-8000-000000000401"), User: uuid.MustParse("00000000-0000-4000-8000-000000000301"), Member: uuid.New()}
	ctx := reqctx.WithUserUUID(reqctx.WithEnv(reqctx.WithTenantUUID(context.Background(), tenant), p.Env), p.User.String())
	ctx = reqctx.WithMemberUUID(reqctx.WithMemberID(ctx, 1), p.Member.String())
	root, managerMember := uuid.NewString(), uuid.NewString()
	admin := reqctx.WithIsRoot(reqctx.WithUserUUID(reqctx.WithMemberID(reqctx.WithMemberUUID(ctx, managerMember), 2), root), true)
	run := routing.Run{Scope: routing.Scope{Tenant: p.Tenant, Agent: p.Agent, Env: p.Env}, Subject: p.User.String(), Revision: uuid.New(),
		ID: uuid.New(), Snapshot: uuid.New(), Session: uuid.New(), Message: uuid.New(), Deadline: time.Now().Add(time.Minute)}
	for name, id := range map[string]uuid.UUID{(&iam.Member{}).TableName(): p.Member, (&iam.User{}).TableName(): p.User, (&tenants.Tenant{}).TableName(): p.Tenant} {
		require.NoError(t, db.Exec("INSERT INTO "+name+" VALUES (1,?,?,1,?,1,false,NULL)", id, p.Tenant, p.User).Error)
	}
	for name, id := range map[string]string{(&iam.Member{}).TableName(): managerMember, (&iam.User{}).TableName(): root} {
		require.NoError(t, db.Exec("INSERT INTO "+name+" VALUES (2,?,?,2,?,1,true,NULL)", id, p.Tenant, root).Error)
	}
	installed := install.Installation{TenantUUID: tenant, ActorID: 1, ActorUUID: run.Subject, PluginID: spu.Plugin, Version: spu.Version,
		Status: "succeeded", RequestID: uuid.NewString(), PrivateRequest: []byte("{}"), InstalledRevision: p.Revision}
	installed.UUID = p.Installation
	require.NoError(t, db.Create(&installed).Error)
	require.NoError(t, db.Create(&settings.PluginInstanceConfig{TenantUUID: tenant, PluginID: spu.Plugin, Key: "auth.credentials", Enabled: true}).Error)
	runtime := &statusRuntime{image: image, request: request, plugin: plugin_mgr.Plugin{ID: spu.Plugin, Version: spu.Version,
		State: plugin_mgr.StateEnabled, ActivationID: uuid.NewString(), Revision: p.Revision}}
	runtime.plugin.Paths.Root = statusRoot
	runtime.plugin.Endpoints.HTTPBasePath = spu.HTTPBase
	runtime.plugin.Runtime.PinExecutable = true
	previous, cfg := plugin_mgr.CurrentPluginManager(), config.GlobalConfig
	plugin_mgr.ResetGlobalForTest(runtime)
	config.GlobalConfig = &config.Config{}
	config.GlobalConfig.Auth.Issuer, config.GlobalConfig.Auth.JWTSecret = "test-configuration", key
	t.Cleanup(func() {
		config.GlobalConfig = cfg
		plugin_mgr.ResetGlobalForTest(previous)
	})
	// Installation owns the permission declarations. Admission must leave
	// their identifiers, metadata and the tenant's role grants untouched.
	installSPUPermissions(t, db, spu.Operations())
	syncStatusSkill(t, admin, db)
	var entries []any
	for _, code := range []string{"PX-DEMO-001", "PX-DEMO-0010"} {
		entries = append(entries, struct {
			adapter.Principal
			Reference uuid.UUID `json:"approval_uuid"`
			Code      string    `json:"spu_code"`
			Expires   time.Time `json:"expires_at"`
		}{p, uuid.New(), code, time.Now().UTC().Add(time.Hour)})
	}
	raw, err := json.Marshal(map[string]any{"schema": "powerx.ecommerce.spu-status-grants/v1", "approvals": entries})
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "approved.json")
	require.NoError(t, os.WriteFile(path, raw, 0600))
	t.Setenv(adapter.ScopeFileEnv, path)
	service := catalog.NewInvocationService(catalog.InvocationServiceOptions{Catalog: catalog.NewRegistryService(catalog.RegistryServiceOptions{DB: db}),
		Router: caprouter.NewService(caprouter.ServiceOptions{DB: db}), CoreInvoker: catalog.NewCoreCapabilityMux()})
	registry, router, err := NewBusinessRouting(db, service)
	require.NoError(t, err)
	local, err := localdriver.New(localdriver.Options{Name: "local", BasePath: t.TempDir()})
	require.NoError(t, err)
	manager := mediamgr.New("local")
	manager.RegisterDriver(local)
	admission := StatusAdmission{DB: db, Registry: registry, Media: manager}
	review, err := admission.Preview(admin, image)
	require.NoError(t, err)
	require.Equal(t, "capabilities", review.Stage)
	require.Empty(t, review.Capabilities)
	require.Len(t, review.Permissions, 3)
	installChange := StatusChange{Stage: review.Stage, Review: review.Review, Implementation: image}
	_, err = admission.Apply(ctx, installChange)
	require.ErrorIs(t, err, routing.ErrDenied)
	checkRegistration := func(want int64) {
		t.Helper()
		for _, row := range []any{&reg.CapabilityRecord{}, &reg.CapabilityRegistration{}, &reg.AdapterEndpoint{}, &reg.CapabilitySyncJob{}} {
			var count int64
			require.NoError(t, db.Model(row).Count(&count).Error)
			require.Equal(t, want, count)
		}
		var count int64
		require.NoError(t, db.Model(&iam.RolePermission{}).Count(&count).Error)
		require.Zero(t, count)
		require.NoError(t, db.Model(&iam.Permission{}).Count(&count).Error)
		require.EqualValues(t, 3, count)
	}
	checkRegistration(0)
	require.NoError(t, db.Exec("CREATE TEMP TRIGGER fail_test_catalog BEFORE INSERT ON "+(reg.CapabilityRecord{}).TableName()+
		" WHEN NEW.capability_id = '"+spu.Read+"' BEGIN SELECT RAISE(ABORT,'synthetic capability failure'); END").Error)
	_, err = admission.Apply(admin, installChange)
	require.ErrorContains(t, err, "synthetic capability failure")
	require.NoError(t, db.Exec("DROP TRIGGER fail_test_catalog").Error)
	checkRegistration(0)
	review, err = admission.Apply(admin, installChange)
	require.NoError(t, err)
	checkRegistration(3)
	_, err = admission.Apply(admin, installChange)
	require.ErrorIs(t, err, routing.ErrConflict)
	require.Equal(t, "definition", review.Stage)
	require.Len(t, review.Capabilities, 3)
	require.NoError(t, db.Model(&reg.CapabilityRegistration{}).Where("capability_id = ?", spu.Inspect).Update("status", "disabled").Error)
	_, err = admission.Preview(admin, image)
	require.ErrorIs(t, err, routing.ErrConflict)
	require.NoError(t, db.Model(&reg.CapabilityRegistration{}).Where("capability_id = ?", spu.Inspect).Update("status", "published").Error)
	noAdmission := func() {
		t.Helper()
		for _, row := range []any{&capmodel.CapabilityContract{}, &skillmodel.SkillDefinitionDraft{}, &skillmodel.SkillPackageSource{},
			&skillmodel.SkillDefinitionRevision{}, &agentmodel.AgentCapabilityGrant{}, &m.RoutingRevision{}} {
			var count int64
			require.NoError(t, db.Model(row).Count(&count).Error)
			require.Zero(t, count)
		}
	}
	noAdmission()
	change := StatusChange{Stage: review.Stage, Review: review.Review, Implementation: image}
	_, err = admission.Apply(ctx, change)
	require.ErrorIs(t, err, routing.ErrDenied)
	_, err = admission.Apply(reqctx.WithIsRoot(ctx, true), change)
	require.ErrorIs(t, err, routing.ErrDenied, "the caller cannot forge a root flag")
	runtime.plugin.Runtime.PinExecutable = false
	_, err = admission.Preview(admin, image)
	require.ErrorIs(t, err, routing.ErrDependency)
	runtime.plugin.Runtime.PinExecutable = true
	activation := runtime.plugin.ActivationID
	runtime.plugin.ActivationID = uuid.NewString()
	_, err = admission.Apply(admin, change)
	require.ErrorIs(t, err, routing.ErrConflict)
	runtime.plugin.ActivationID = activation
	// Inject a failure after contract publication but before recording the Skill.
	require.NoError(t, db.Exec("CREATE TEMP TRIGGER fail_test_skill BEFORE INSERT ON "+(skillmodel.SkillDefinitionDraft{}).TableName()+
		" BEGIN SELECT RAISE(ABORT,'synthetic draft failure'); END").Error)
	_, err = admission.Apply(admin, change)
	require.ErrorContains(t, err, "synthetic draft failure")
	require.NoError(t, db.Exec("DROP TRIGGER fail_test_skill").Error)
	noAdmission()
	review, err = admission.Apply(admin, change)
	require.NoError(t, err)
	require.Equal(t, "agent_binding", review.Stage)
	require.NotEmpty(t, review.Definition)
	_, err = admission.Apply(admin, change)
	require.ErrorIs(t, err, routing.ErrConflict)
	bindStatusSkill(t, admin, db, p)
	grantStatusFixture(t, admin, db, p)
	review, err = admission.Preview(admin, image)
	require.NoError(t, err)
	require.Equal(t, "agent_binding", review.Stage)
	require.Equal(t, p.Agent.String(), review.Agent)
	agents := agentsvc.NewAgentService(db, skills.NewRuntimeDependencyService(db))
	record, err := agents.GetByUUID(admin, p.Env, &tenant, p.Agent)
	require.NoError(t, err)
	require.Equal(t, "draft", record.Status)
	require.NoError(t, agents.SetStatus(admin, p.Env, &tenant, record.ID, agentmodel.AgentStatusActive))
	var count int64
	require.NoError(t, db.Model(&agentmodel.Agent{}).Where("tenant_uuid = ? AND key = ?", tenant, spu.AgentKey).Count(&count).Error)
	require.EqualValues(t, 1, count)
	review, err = admission.Preview(admin, image)
	require.NoError(t, err)
	require.Equal(t, "routing", review.Stage)
	require.Equal(t, p.Agent.String(), review.Agent)
	require.Zero(t, review.Generation)
	change = StatusChange{Stage: review.Stage, Review: review.Review, Implementation: image}
	active, err := admission.Apply(admin, change)
	require.NoError(t, err)
	require.Equal(t, "active", active.Stage)
	require.EqualValues(t, 1, active.Generation)
	require.NotEmpty(t, active.RouteRevision)
	require.Equal(t, review.RouteDigest, active.RouteDigest)
	_, err = admission.Apply(admin, change)
	require.ErrorIs(t, err, routing.ErrConflict)
	runtime.admin, runtime.admission, runtime.principal = admin, admission, p
	return db, ctx, run, router, runtime
}

func queryStatus(t *testing.T, ctx context.Context, router *routing.Router, run routing.Run, runtime *statusRuntime, code, want string, text bool) (uuid.UUID, string) {
	t.Helper()
	choose := func(_ context.Context, _ string, candidates []routing.Candidate) ([]byte, error) {
		var ids []string
		for _, c := range candidates {
			ids = append(ids, c.ID)
		}
		if runtime.plugin.Version == spu.ListVersion {
			require.ElementsMatch(t, []string{spu.Route, spu.ListRoute}, ids)
		} else {
			require.Equal(t, []string{spu.Route}, ids)
		}
		return []byte(fmt.Sprintf(`{"goals":[{"routes":[%q],"inputs":{"spu_code":%q}}]}`, spu.Route, code)), nil
	}
	req := routing.Request{Action: &routing.Action{ID: spu.Action, Inputs: map[string]any{"spu_code": code}}}
	if text {
		req = routing.Request{Text: "请查一下 SPU 编码 " + code + " 当前是什么状态"}
	}
	runtime.calls = nil
	plan, handled, err := router.Plan(ctx, run, req, choose)
	require.NoError(t, err)
	require.True(t, handled)
	require.Len(t, plan.Goals, 1)
	goal := plan.Goals[0]
	require.Equal(t, "selected", goal.Outcome, "%v %v", goal, runtime.calls)
	for range 2 {
		projection, err := router.Execute(ctx, run, plan.ID, goal.ID)
		require.NoError(t, err)
		require.Equal(t, want, projection.Value, "%s %v", projection.Reason, runtime.calls)
	}
	current, err := router.Current(ctx, run, plan.ID)
	require.NoError(t, err)
	require.Len(t, current, 1)
	require.Equal(t, want, current[0].Value)
	history, err := router.History(ctx, run, plan.ID, 0)
	require.NoError(t, err)
	require.NotEmpty(t, history)
	require.Equal(t, want, history[len(history)-1].Projection.Value)
	require.Equal(t, []string{"prepare", "inspect", "prepare", "inspect", "read"}, runtime.calls)
	return plan.ID, goal.ID
}

func TestSPUStatusTenantSkillAndRevocation(t *testing.T) {
	object := uuid.New()
	request := func(in plugin_mgr.PinnedHTTPRequest) ([]byte, error) {
		var body map[string]any
		require.NoError(t, json.Unmarshal(in.Body, &body))
		switch filepath.Base(in.Path) {
		case "prepare":
			return json.Marshal(map[string]any{"ready_to_execute": true, "capability_request": map[string]any{"capability_id": spu.Read, "payload": body}})
		case "inspect":
			return json.Marshal(map[string]any{"tenant_uuid": tenantA, "object_uuid": object, "object_version": strings.Repeat("1", 64), "allowed": true,
				"minimum": map[string]any{"effect": "read", "risk": "low", "approval": false, "confirmation": false}})
		case "read":
			return json.Marshal(map[string]any{"tenant_uuid": tenantA, "object_uuid": object, "operation_uuid": body["operation_uuid"],
				"receipt_uuid": uuid.New(), "status": "completed", "value": "draft"})
		default:
			return nil, routing.ErrDenied
		}
	}
	db, ctx, run, router, runtime := statusFixture(t, tenantA, uuid.NewString(), "sha256:"+strings.Repeat("a", 64), request)
	for _, message := range []string{"请查一下商品处于什么状态", "请查 PX-DEMO-0010 的状态", "请查 X-PX-DEMO-001 的状态"} {
		attempt := run
		attempt.ID, attempt.Revision, attempt.Message = uuid.New(), uuid.New(), uuid.New()
		choose := func(_ context.Context, _ string, _ []routing.Candidate) ([]byte, error) {
			return []byte(fmt.Sprintf(`{"goals":[{"routes":[%q],"inputs":{"spu_code":"PX-DEMO-001"}}]}`, spu.Route)), nil
		}
		plan, handled, err := router.Plan(ctx, attempt, routing.Request{Text: message}, choose)
		require.NoError(t, err)
		require.True(t, handled)
		require.Len(t, plan.Goals, 1)
		require.Equal(t, "clarify", plan.Goals[0].Outcome)
		require.Equal(t, []string{"spu_code"}, plan.Goals[0].Missing)
		state, err := router.Current(ctx, attempt, plan.ID)
		require.NoError(t, err)
		require.Len(t, state, 1)
		require.Equal(t, "routing.spu_code_required", state[0].Reason)
		require.Empty(t, runtime.calls)
	}
	// A bare code on the next turn fills only the pending read. It cannot
	// reuse a guessed code, the old object or a cached authorization.
	continued := run
	continued.ID, continued.Revision, continued.Message, continued.Snapshot = uuid.New(), uuid.New(), uuid.New(), uuid.New()
	runtime.request = func(in plugin_mgr.PinnedHTTPRequest) ([]byte, error) {
		if filepath.Base(in.Path) == "prepare" {
			require.Contains(t, string(in.Body), `"PX-DEMO-0010"`)
		}
		return request(in)
	}
	answer, handled, err := router.Plan(ctx, continued, routing.Request{Text: "PX-DEMO-0010"}, nil)
	require.NoError(t, err)
	require.True(t, handled)
	require.Equal(t, "selected", answer.Goals[0].Outcome)
	for range 2 {
		result, err := router.Execute(ctx, continued, answer.ID, answer.Goals[0].ID)
		require.NoError(t, err)
		require.Equal(t, "草稿", result.Value)
	}
	require.Equal(t, []string{"prepare", "inspect", "prepare", "inspect", "read"}, runtime.calls)
	runtime.request = request
	runtime.calls = nil
	// Losing just the inspector after planning must prevent the target read.
	attempt := run
	attempt.ID, attempt.Message, attempt.Revision = uuid.New(), uuid.New(), uuid.New()
	approved, handled, err := router.Plan(ctx, attempt, routing.Request{Action: &routing.Action{ID: spu.Action,
		Inputs: map[string]any{"spu_code": "PX-DEMO-001"}}}, nil)
	require.NoError(t, err)
	require.True(t, handled)
	require.Equal(t, "selected", approved.Goals[0].Outcome)
	require.Equal(t, []string{"prepare", "inspect"}, runtime.calls)
	inspector := db.Model(&agentmodel.AgentCapabilityGrant{}).Where("capability_id = ?", spu.Inspect)
	require.NoError(t, inspector.Update("status", "disabled").Error)
	after, err := router.Execute(ctx, attempt, approved.ID, approved.Goals[0].ID)
	require.NoError(t, err)
	require.Equal(t, "denied", after.Status)
	require.Equal(t, "routing.revoked", after.Reason)
	require.Empty(t, after.Value)
	require.Equal(t, []string{"prepare", "inspect"}, runtime.calls)
	require.NoError(t, inspector.Update("status", "enabled").Error)
	statusDialogue(t, db, ctx, run, router, runtime, "PX-DEMO-001", "草稿", true)
	statusDialogue(t, db, ctx, run, router, runtime, "PX-DEMO-001", "草稿", false)
	plan, goal := queryStatus(t, ctx, router, run, runtime, "PX-DEMO-001", "草稿", true)
	runtime.calls = nil
	block := func() {
		t.Helper()
		_, err := router.Current(ctx, run, plan)
		require.Error(t, err)
		_, err = router.History(ctx, run, plan, 0)
		require.Error(t, err)
		out, err := router.Execute(ctx, run, plan, goal)
		require.Empty(t, out.Value)
		require.Error(t, err)
		require.Empty(t, runtime.calls)
	}
	runtime.plugin.Runtime.PinExecutable = false
	block()
	runtime.plugin.Runtime.PinExecutable = true
	require.NoError(t, db.Model(&agentmodel.AgentCapabilityGrant{}).Where("capability_id = ?", spu.Inspect).Update("status", "disabled").Error)
	block()
	require.NoError(t, db.Model(&agentmodel.AgentCapabilityGrant{}).Where("capability_id = ?", spu.Inspect).Update("status", "enabled").Error)
	binding := db.Model(&iam.RoleBinding{}).Where("subject_id = ?", 1)
	require.NoError(t, binding.Update("end_at", time.Now().Add(-time.Minute).UnixMilli()).Error)
	block()
	require.NoError(t, binding.Update("end_at", nil).Error)
	permission := db.Model(&iam.Permission{}).Where("module = ? AND resource = ?", "commerce", "spu_status")
	require.NoError(t, permission.Update("source", "plugin:com.example.other").Error)
	block()
	require.NoError(t, permission.Update("source", "plugin:"+spu.Plugin).Error)
	require.NoError(t, permission.Update("allow_api_key", true).Error)
	block()
	require.NoError(t, permission.Update("allow_api_key", false).Error)
	_, err = router.Current(ctx, run, plan)
	require.NoError(t, err)
	require.NoError(t, os.Remove(os.Getenv(adapter.ScopeFileEnv)))
	block()
}
