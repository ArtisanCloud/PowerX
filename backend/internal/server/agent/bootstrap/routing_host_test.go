package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pluginmanager "github.com/ArtisanCloud/PowerX/internal/infra/plugin/manager"
	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	capservice "github.com/ArtisanCloud/PowerX/internal/service/capability_registry"
	caprouter "github.com/ArtisanCloud/PowerX/internal/service/capability_registry/router"
	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	coremodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	capmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	plugininstall "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/plugin_install"
	settings "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/setting"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// SQL-backed test capability. All binding lookup, grant checks, tenant
// registration, routing and invocation above this leaf use the real services.
type isolatedStatusReader struct {
	db    *gorm.DB
	reads int
}

func (reader *isolatedStatusReader) InvokeCoreCapability(ctx context.Context, call capservice.CoreCapabilityInvokeInput) (map[string]any, error) {
	if call.Endpoint != "core://fixture/sample-status" || call.Method != "INVOKE" || len(call.Query) != 0 || len(call.Payload) != 1 ||
		call.Body["contract_version"] != 1 || call.Body["resource_version"] != "1.0" || len(call.Body) != 4 {
		return nil, routing.ErrDenied
	}
	params, ok := call.Body["inputs"].(map[string]any)
	if !ok || len(params) != 1 {
		return nil, routing.ErrDenied
	}
	var state string
	err := reader.db.WithContext(ctx).Raw("SELECT state FROM samples WHERE tenant = ? AND actor = ? AND id = ?", call.TenantUUID, routing.Subject(ctx), params["sample"]).Row().Scan(&state)
	if err != nil {
		return nil, err
	}
	reader.reads++
	return map[string]any{"status": "completed", "tenant_uuid": call.TenantUUID, "operation_uuid": call.Body["operation_uuid"], "receipt_uuid": uuid.NewString(), "value": state}, nil
}

func TestBusinessRoutingPublishedCapabilityRead(t *testing.T) {
	prev := coremodel.PowerXSchema
	coremodel.PowerXSchema = "main"
	t.Cleanup(func() { coremodel.PowerXSchema = prev })
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent), DisableForeignKeyConstraintWhenMigrating: true})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&agentmodel.AgentCapabilityGrant{}, &capmodel.CapabilityRecord{}, &capmodel.CapabilityRegistration{},
		&capmodel.AdapterEndpoint{}, &capmodel.RoutingPolicy{}, &capmodel.FallbackPlan{}, &plugininstall.Installation{}, &settings.PluginInstanceConfig{},
		&m.RoutingRevision{}, &m.RoutingBinding{}, &m.RoutingOverride{}, &m.RoutingPlan{}, &m.RoutingTask{}, &m.RoutingOperation{}, &m.RoutingEvent{}))
	require.NoError(t, db.Exec(`CREATE TABLE agents (id INTEGER PRIMARY KEY, uuid TEXT, env TEXT, tenant_uuid TEXT, key TEXT, status TEXT, owner_plugin_id TEXT, owner_tenant_uuid TEXT, managed_by_plugin BOOLEAN, deleted_at DATETIME)`).Error)
	run := routing.Run{Scope: routing.Scope{Tenant: uuid.New(), Agent: uuid.New(), Env: "dev"}, ID: uuid.New(), Subject: uuid.NewString(), Revision: uuid.New(),
		Snapshot: uuid.New(), Session: uuid.New(), Message: uuid.New(), Deadline: time.Now().Add(time.Minute)}
	tenant := run.Tenant.String()
	ctx := reqctx.WithIsRoot(reqctx.WithUserUUID(reqctx.WithEnv(reqctx.WithTenantUUID(context.Background(), tenant), run.Env), run.Subject), true)
	const ns = "com.example.craft"
	const permission = ns + ".sample:read"
	otherAgent := uuid.New()
	for _, id := range []uuid.UUID{run.Agent, otherAgent} {
		require.NoError(t, db.Exec("INSERT INTO agents (uuid,env,tenant_uuid,key,status,owner_plugin_id,owner_tenant_uuid,managed_by_plugin) VALUES (?,'dev',?,?,'active',?,?,true)", id, tenant, id.String(), ns, tenant).Error)
	}
	installed := plugininstall.Installation{TenantUUID: tenant, ActorID: 1, ActorUUID: run.Subject, PluginID: ns, Version: "1.0", Status: "succeeded", RequestID: uuid.NewString(), PrivateRequest: []byte("{}")}
	installed.UUID = uuid.New()
	installed.InstalledRevision = installed.UUID.String()
	require.NoError(t, db.Create(&installed).Error)
	instance := settings.PluginInstanceConfig{TenantUUID: tenant, PluginID: ns, Key: "auth.credentials", Enabled: true}
	require.NoError(t, db.Create(&instance).Error)
	src := routing.Source{Kind: "plugin", Namespace: ns, ID: installed.UUID}
	record := capmodel.CapabilityRecord{UUID: uuid.New(), CapabilityID: ns + ".sample.read", PluginID: ns, PluginVersion: "1.0", Title: "查询", Status: "published",
		Annotations: []byte(`{"permission_codes":["com.example.craft.sample:read"],"agent_usable":true,"risk_level":"low"}`),
		Protocols:   []byte(`[{"channel":"core_internal","endpoint":"core://fixture/sample-status","method":"INVOKE","actor_context":"service_actor","resource_scope":"tenant"}]`),
		Policy:      []byte(`{"business_routing":{"version":1,"role":"target","minimum":{"effect":"read","risk":"low","approval":false,"confirmation":false},"permission_code":"com.example.craft.sample:read","fields":{"sample":{"type":"uuid","required":true}},"public_values":{"ready":"样品就绪","pending":"制作中"}}}`)}
	require.NoError(t, db.Create(&record).Error)
	policy := capmodel.RoutingPolicy{Strategy: "weighted"}
	policy.UUID = uuid.New()
	require.NoError(t, db.Create(&policy).Error)
	reg := capmodel.CapabilityRegistration{TenantUUID: tenant, CapabilityID: record.CapabilityID, Status: "published", Version: 1, ContractRef: "1.0", RoutingPolicyID: policy.UUID}
	require.NoError(t, db.Create(&reg).Error)
	adapter := capmodel.AdapterEndpoint{RegistrationID: reg.ID, TenantUUID: tenant, CapabilityID: record.CapabilityID, AdapterID: "fixed-read",
		TransportType: "core_internal", Endpoint: "core://fixture/sample-status", IsActive: true, Weight: 1, TimeoutMS: 1000}
	require.NoError(t, db.Create(&adapter).Error)
	grant := agentmodel.AgentCapabilityGrant{Env: "dev", TenantUUID: tenant, AgentUUID: run.Agent, CapabilityUUID: record.UUID, CapabilityID: record.CapabilityID, PluginID: ns, PermissionCode: permission, Status: "enabled", Source: "manual"}
	grant.UUID = uuid.New()
	require.NoError(t, db.Create(&grant).Error)
	require.NoError(t, db.Exec("CREATE TABLE samples (tenant TEXT, actor TEXT, id TEXT PRIMARY KEY, state TEXT)").Error)
	object := uuid.NewString()
	require.NoError(t, db.Exec("INSERT INTO samples VALUES (?,?,?,'ready')", tenant, run.Subject, object).Error)

	plugins := pluginmanager.NewJSONRegistry(filepath.Join(t.TempDir(), "plugins.json"))
	desc := pluginmanager.Descriptor{Revision: installed.InstalledRevision, Manifest: plugin_mgr.Manifest{ID: ns, Version: installed.Version}}
	require.NoError(t, plugins.Put(ctx, desc, plugin_mgr.StateInstalled))
	require.NoError(t, plugins.UpdateState(ctx, ns, installed.Version, plugin_mgr.StateEnabled))
	previous := pluginmanager.CurrentPluginManager()
	pluginmanager.ResetGlobalForTest(pluginmanager.New(pluginmanager.Options{Registry: plugins}))
	t.Cleanup(func() { pluginmanager.ResetGlobalForTest(previous) })
	dir := routingDirectory{}
	reader := &isolatedStatusReader{db: db}
	dispatch := capservice.NewInvocationService(capservice.InvocationServiceOptions{Catalog: capservice.NewRegistryService(capservice.RegistryServiceOptions{DB: db}),
		Router: caprouter.NewService(caprouter.ServiceOptions{DB: db}), CoreInvoker: reader})
	host := routingHost{invoker: dispatch}
	registry, err := routing.NewRegistry(db, dir, nil)
	require.NoError(t, err)
	router, err := routing.NewRouter(registry, host, routing.Options{MaxGoals: 8})
	require.NoError(t, err)
	target := r.Target{Type: "capability", ID: record.CapabilityID}
	bound, err := dir.Resolve(ctx, db, run.Scope, src, target, "1.0")
	require.NoError(t, err)
	require.NotEmpty(t, bound.BindingDigest)
	for _, risk := range []string{"critical", "unknown"} {
		annotations := strings.Replace(string(record.Annotations), "low", risk, 1)
		require.NoError(t, db.Model(&capmodel.CapabilityRecord{}).Where("uuid = ?", record.UUID).Update("annotations", annotations).Error)
		updated, err := dir.Resolve(ctx, db, run.Scope, src, target, "1.0")
		if risk == "critical" {
			require.NoError(t, err)
			require.Equal(t, "critical", updated.Binding.Policy.Risk)
			require.NotEqual(t, bound.BindingDigest, updated.BindingDigest)
		} else {
			require.Error(t, err)
		}
	}
	require.NoError(t, db.Model(&capmodel.CapabilityRecord{}).Where("uuid = ?", record.UUID).Update("annotations", record.Annotations).Error)
	_, err = dir.Resolve(ctx, db, routing.Scope{Tenant: run.Tenant, Agent: otherAgent, Env: "dev"}, src, target, "1.0")
	require.Error(t, err, "same plugin, different agent")
	_, err = dir.Authorize(ctx, db, run.Scope, routing.Source{Kind: "plugin", Namespace: ns, ID: uuid.New()}, routing.Use)
	require.Error(t, err)
	_, err = dir.Authorize(reqctx.WithIsRoot(ctx, false), db, run.Scope, src, routing.Publish)
	require.Error(t, err)
	_, err = registry.Publish(ctx, run.Scope, src, 0, []byte(`{"api_version":"powerx.routing/v1","namespace":"com.example.craft","revision":1,
	"categories":[{"id":"com.example.craft.track","name":"跟踪","extends":"fact_query"}],
	"routes":[{"id":"com.example.craft.query","category":"com.example.craft.track","description":"查询打样",
	"actions":["com.example.craft.show"],"examples":["样品进度"],"target":{"type":"capability","id":"com.example.craft.sample.read"},
	"policy":{"effect":"read","risk":"low","confirmation":false,"approval":false}}]}`))
	require.NoError(t, err)
	choose := func(_ context.Context, _ string, candidates []routing.Candidate) ([]byte, error) {
		require.Len(t, candidates, 1)
		return []byte(fmt.Sprintf(`{"goals":[{"routes":[%q],"inputs":{"sample":%q}}]}`, candidates[0].ID, object)), nil
	}
	action := routing.Request{Action: &routing.Action{ID: ns + ".show", Inputs: map[string]any{"sample": object}}}
	for _, request := range []routing.Request{action, {Text: "查这条记录"}} {
		run.ID = uuid.New()
		plan, handled, err := router.Plan(ctx, run, request, choose)
		require.NoError(t, err)
		require.True(t, handled)
		require.Equal(t, "selected", plan.Goals[0].Outcome)
		p, err := router.Execute(ctx, run, plan.ID, plan.Goals[0].ID)
		require.NoError(t, err)
		require.Equal(t, "样品就绪", p.Value, p.Reason)
	}
	require.Equal(t, 2, reader.reads)
	t.Run("disabled and re-enabled while queued", func(t *testing.T) {
		run.ID = uuid.New()
		queued, _, err := router.Plan(ctx, run, action, nil)
		require.NoError(t, err)
		require.Equal(t, "selected", queued.Goals[0].Outcome)
		require.NoError(t, plugins.UpdateState(ctx, ns, installed.Version, plugin_mgr.StateDisabled))
		require.NoError(t, plugins.UpdateState(ctx, ns, installed.Version, plugin_mgr.StateEnabled))
		got, err := router.Execute(ctx, run, queued.ID, queued.Goals[0].ID)
		require.NoError(t, err)
		require.Equal(t, "routing.revoked", got.Reason)
		require.Equal(t, 2, reader.reads)
	})
	t.Run("same version replaced under a different installation", func(t *testing.T) {
		defer func() { require.NoError(t, db.Model(&installed).Update("installed_revision", desc.Revision).Error) }()
		require.NoError(t, db.Model(&installed).Update("installed_revision", uuid.NewString()).Error)
		_, err := dir.Authorize(ctx, db, run.Scope, src, routing.Use)
		require.ErrorIs(t, err, routing.ErrDenied)
	})
	t.Run("tenant instance must be enabled", func(t *testing.T) {
		defer func() { require.NoError(t, db.Model(&instance).Update("enabled", true).Error) }()
		require.NoError(t, db.Model(&instance).Update("enabled", false).Error)
		_, err := dir.Authorize(ctx, db, run.Scope, src, routing.Use)
		require.ErrorIs(t, err, routing.ErrDenied)
		_, err = dir.Resolve(ctx, db, run.Scope, src, target, "1.0")
		require.ErrorIs(t, err, routing.ErrDependency)
	})
	// Switching the physical adapter after planning cannot turn a read into
	// another operation or cause generic fallback execution.
	require.NoError(t, db.Model(&adapter).Update("endpoint", "core://fixture/private").Error)
	_, err = host.Invoke(ctx, routing.Call{Run: run, Resource: bound, Inputs: action.Action.Inputs, Operation: uuid.New()})
	require.Error(t, err)
	require.Equal(t, 2, reader.reads)
	require.NoError(t, db.Model(&record).Update("plugin_version", "2.0").Error)
	_, err = dir.Resolve(ctx, db, run.Scope, src, target, "1.0")
	require.Error(t, err)
	require.NoError(t, db.Model(&record).Update("plugin_version", "1.0").Error)
	run.ID = uuid.New()
	plan, _, err := router.Plan(ctx, run, action, nil)
	require.NoError(t, err)
	require.NoError(t, db.Model(&grant).Update("status", "disabled").Error)
	state, err := router.Execute(ctx, run, plan.ID, plan.Goals[0].ID)
	require.NoError(t, err)
	require.Equal(t, "routing.revoked", state.Reason)
	require.Equal(t, 2, reader.reads)
}

type testRoutingInvoker func(context.Context, capservice.RoutingInvocation) (map[string]any, error)

func (fn testRoutingInvoker) InvokeRoutingCapability(ctx context.Context, in capservice.RoutingInvocation) (map[string]any, error) {
	return fn(ctx, in)
}

func TestBusinessRoutingHostTypedHelpers(t *testing.T) {
	run := routing.Run{Scope: routing.Scope{Tenant: uuid.New(), Agent: uuid.New(), Env: "dev"}, ID: uuid.New(), Subject: uuid.NewString()}
	ctx := reqctx.WithUserUUID(reqctx.WithTenantUUID(reqctx.WithEnv(context.Background(), run.Env), run.Tenant.String()), run.Subject)
	binding := func(id string) routing.ReadBinding {
		return routing.ReadBinding{UUID: uuid.New(), ID: id, Version: "1.0", PermissionCode: "lab:read", BindingDigest: "fixed"}
	}
	resource := routing.Resource{Target: r.Target{Type: "capability", ID: "lab.judge"}, UUID: uuid.New(), PermissionCode: "lab:read", BindingDigest: "fixed",
		Binding: r.Binding{Version: "1.0", CanResolve: true, Policy: r.Policy{Effect: "read", Risk: "low"}}, RequiresObject: true, Inspector: binding("lab.inspect"), EvidenceReader: binding("lab.verify"), ReceiptReader: binding("lab.receipt")}
	object, op, proof := uuid.New(), uuid.New(), uuid.New()
	calls := 0
	host := routingHost{invoker: testRoutingInvoker(func(_ context.Context, in capservice.RoutingInvocation) (map[string]any, error) {
		calls++
		require.Equal(t, run.Tenant, in.Tenant)
		require.Equal(t, run.Agent, in.Agent)
		require.NotEqual(t, uuid.Nil, in.Operation)
		switch in.CapabilityID {
		case "lab.inspect":
			return map[string]any{"tenant_uuid": in.Tenant, "object_uuid": object, "object_version": "r1", "allowed": true, "minimum": json.RawMessage(`{"effect":"read","risk":"low","approval":false,"confirmation":false}`)}, nil
		case "lab.judge":
			require.Equal(t, op, in.Operation)
			return map[string]any{"choice": "query", "evidence_ref": proof, "reason_code": "ok"}, nil
		case "lab.verify":
			require.Equal(t, proof, in.Arguments.Evidence)
			return map[string]any{"tenant_uuid": in.Tenant, "object_uuid": object, "object_version": "r1", "invocation_uuid": op, "capability_id": "lab.judge", "capability_version": "1.0", "expires_at": time.Now().Add(time.Minute),
				"resolver_result": map[string]any{"choice": "query", "evidence_ref": proof, "reason_code": "ok"}}, nil
		case "lab.receipt":
			require.Nil(t, in.Arguments.Inputs)
			require.Equal(t, op, in.Arguments.Original)
			return map[string]any{"tenant_uuid": in.Tenant, "operation_uuid": op, "object_uuid": object, "receipt_uuid": uuid.New(), "status": "completed", "value": "ok"}, nil
		}
		return nil, routing.ErrDenied
	})}
	obj, err := host.Inspect(ctx, run, resource, map[string]any{"sample": object})
	require.NoError(t, err)
	require.Equal(t, object, obj.ID)
	call := routing.Call{Run: run, Resource: resource, Inputs: map[string]any{"sample": object}, Object: obj, Operation: op}
	_, err = host.Invoke(ctx, call)
	require.Error(t, err)
	_, err = host.Read(reqctx.WithTenantUUID(ctx, uuid.NewString()), call)
	require.Error(t, err)
	raw, err := host.Read(ctx, call)
	require.NoError(t, err)
	choice, err := r.DecodeResolverResult(raw)
	require.NoError(t, err)
	ev, err := host.Evidence(ctx, run, resource, proof)
	require.NoError(t, err)
	require.Equal(t, choice, ev.Result)
	result, err := host.Reconcile(ctx, call)
	require.NoError(t, err)
	require.Equal(t, op, result.Operation)
	require.Equal(t, 4, calls)
}
