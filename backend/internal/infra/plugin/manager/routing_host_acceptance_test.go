//go:build routing_acceptance && linux

package manager_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"

	stsv1 "github.com/ArtisanCloud/PowerX/api/grpc/gen/go/powerx/auth/sts/v1"
	"github.com/ArtisanCloud/PowerX/internal/app/shared"
	"github.com/ArtisanCloud/PowerX/internal/infra/plugin/manager"
	"github.com/ArtisanCloud/PowerX/internal/server/agent/bootstrap"
	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	capservice "github.com/ArtisanCloud/PowerX/internal/service/capability_registry"
	caprouter "github.com/ArtisanCloud/PowerX/internal/service/capability_registry/router"
	pluginservice "github.com/ArtisanCloud/PowerX/internal/service/plugin"
	"github.com/ArtisanCloud/PowerX/internal/service/setting"
	authgrpc "github.com/ArtisanCloud/PowerX/internal/transport/grpc/auth"
	"github.com/ArtisanCloud/PowerX/pkg/auth"
	coremodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	capmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	plugininstall "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/plugin_install"
	sm "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/setting"
	tm "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/tenant"
	caprepo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/capability_registry"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	pm "github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type routingFixture struct {
	t               *testing.T
	db              *gorm.DB
	admin, caller   context.Context
	run             routing.Run
	registry        *routing.Registry
	router          *routing.Router
	mgr             pm.Manager
	instances       *pluginservice.TenantPluginInstanceService
	http            pm.PinnedHTTPRuntime
	running         map[string]runningPlugin
	processes       []runningPlugin
	dir             string
	otherAgent      uuid.UUID
	sample, foreign string
	binding         routing.Activation
	src             routing.Source
	grantIDs        []uuid.UUID
	overrideID      uuid.UUID
	reads           int
	inspections     int
}

type sampleCall struct {
	owner, name, path string
}

var sampleCalls = []sampleCall{
	{craft, "inspect", "/inspect"}, {craft, "read", "/status"},
	{supplier, "inspect", "/inspect"}, {supplier, "read", "/status"},
}

func (c sampleCall) id() string         { return c.owner + ".sample." + c.name }
func (c sampleCall) permission() string { return c.owner + ".sample:" + c.name }
func (c sampleCall) endpoint() string   { return "core://acceptance/" + c.owner + "/" + c.name }

func newRoutingFixture(t *testing.T) *routingFixture {
	t.Helper()
	ctx := t.Context()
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
		&capmodel.AdapterEndpoint{}, &capmodel.RoutingPolicy{}, &capmodel.FallbackPlan{}, &plugininstall.Installation{},
		&m.RoutingRevision{}, &m.RoutingBinding{}, &m.RoutingOverride{}, &m.RoutingPlan{}, &m.RoutingTask{}, &m.RoutingOperation{}, &m.RoutingEvent{}, &tm.Tenant{}, &sm.PluginInstanceConfig{}, &sm.PluginDrainJob{}, &sm.PluginCapabilityApproval{}, &capmodel.InvocationTrace{}))
	require.NoError(t, db.Exec(`CREATE TABLE agents (id INTEGER PRIMARY KEY, uuid TEXT, env TEXT, tenant_uuid TEXT, key TEXT, status TEXT, owner_plugin_id TEXT, owner_tenant_uuid TEXT, managed_by_plugin BOOLEAN, deleted_at DATETIME)`).Error)
	tenantRow := tm.Tenant{Key: uuid.NewString(), Name: "fixture", Status: tm.TenantStatusActive}
	require.NoError(t, db.Create(&tenantRow).Error)
	run := routing.Run{Scope: routing.Scope{Tenant: tenantRow.UUID, Agent: uuid.New(), Env: "dev"}, ID: uuid.New(), Subject: uuid.NewString(), Revision: uuid.New(),
		Snapshot: uuid.New(), Session: uuid.New(), Message: uuid.New(), Deadline: time.Now().Add(2 * time.Minute)}
	tenant := run.Tenant.String()
	admin := reqctx.WithIsRoot(reqctx.WithUserUUID(reqctx.WithEnv(reqctx.WithTenantUUID(ctx, tenant), run.Env), run.Subject), true)
	other := uuid.New()
	for _, id := range []uuid.UUID{run.Agent, other} {
		require.NoError(t, db.Exec("INSERT INTO agents (uuid,env,tenant_uuid,key,status,owner_plugin_id,owner_tenant_uuid,managed_by_plugin) VALUES (?,'dev',?,?,'active',?,?,true)", id, tenant, id.String(), craft, tenant).Error)
	}
	deps := &shared.Deps{DB: db}
	creds := make(map[string]*manager.PluginRuntimeCredential)
	for _, owner := range []string{craft, supplier} {
		var allowed []string
		for _, call := range sampleCalls {
			if owner == craft || owner == call.owner {
				allowed = append(allowed, call.id())
				approval := sm.PluginCapabilityApproval{TenantUUID: tenant, PluginID: owner, CapabilityID: call.id(),
					ApprovedByUserUUID: uuid.MustParse(run.Subject), Status: "active"}
				require.NoError(t, db.Create(&approval).Error)
				evidence(t, "service_grant", map[string]any{"caller": owner, "capability": call.id(), "approval": approval.UUID})
			}
		}
		clientID, secret, err := setting.NewPluginInstanceConfigService(deps).EnsureCredentials(ctx, tenant, owner, &setting.ClientCredential{
			AllowedAudiences: []string{"powerx:api"}, AllowedScopes: []string{"access"}, AllowedCapabilities: allowed})
		require.NoError(t, err)
		creds[owner] = &manager.PluginRuntimeCredential{TenantUUID: tenant, ClientID: clientID, ClientSecret: secret,
			GRPCAddress: "127.0.0.1:9010", STSAudience: "powerx:api", STSScope: "access"}
	}
	caller := creds[craft]
	key := make([]byte, 32)
	_, err = rand.Read(key)
	require.NoError(t, err)
	ring := authgrpc.NewKeyRing()
	ring.AddHS("default", key)
	issuer := authgrpc.NewSTSServiceServerWithRing(deps, ring)
	issued, err := issuer.Exchange(ctx, &stsv1.ExchangeRequest{ClientId: caller.ClientID, ClientSecret: caller.ClientSecret, Audience: "powerx:api", Scope: "access", TtlSeconds: 300})
	require.NoError(t, err)
	require.EqualValues(t, 200, issued.GetMeta().GetCode())
	token := issued.GetData().GetAccessToken()
	claims, err := auth.ParseAndValidate(token, key, "powerx-sts", "powerx:api")
	require.NoError(t, err)
	require.Equal(t, run.Tenant.String(), claims.TenantUUID)
	require.Equal(t, craft, claims.PluginID)
	require.Equal(t, "client:"+caller.ClientID, claims.Subject)
	authenticated := reqctx.WithClaims(reqctx.WithEnv(reqctx.WithTenantUUID(ctx, run.Tenant.String()), run.Env), claims)
	asPlugin := routing.WithServicePrincipal(authenticated, routing.ServicePrincipal{Plugin: claims.PluginID, Actor: claims.Subject})
	run.Subject = routing.Subject(asPlugin)
	f := &routingFixture{t: t, db: db, admin: admin, caller: asPlugin, run: run, dir: t.TempDir(), running: make(map[string]runningPlugin),
		otherAgent: other, sample: uuid.NewString(), foreign: uuid.NewString()}
	t.Setenv("POWERX_HTTP_ADDR", "")
	t.Setenv("POWERX_INTERNAL_TOKEN", "")
	t.Setenv("PX_ROUTING_TEST_ROOT", f.dir)
	t.Setenv("PX_ROUTING_TEST_PARENT", strconv.Itoa(os.Getpid()))
	t.Setenv("PX_ROUTING_TEST_ACTOR", run.Subject)
	t.Setenv("PX_ROUTING_TEST_SAMPLE", f.sample)
	t.Setenv("PX_ROUTING_TEST_FOREIGN", f.foreign)
	t.Setenv("PX_ROUTING_TEST_OTHER_TENANT", uuid.NewString())
	t.Cleanup(func() {
		for _, p := range f.processes {
			require.ErrorIs(t, syscall.Kill(p.pid, 0), syscall.ESRCH)
			require.True(t, released(p.port))
		}
		evidence(t, "cleanup", map[string]any{"stopped": len(f.processes), "ports_released": true})
	})
	provide := func(_ context.Context, id string) (*manager.PluginRuntimeCredential, error) {
		if creds[id] == nil {
			return nil, routing.ErrDenied
		}
		c := *creds[id]
		return &c, nil
	}
	f.instances = pluginservice.NewTenantPluginInstanceService(db)
	f.mgr = manager.NewRoutingAcceptanceManager(t, provide, f.instances.CountActiveByPlugin, f.revoke)
	f.http = f.mgr.(pm.PinnedHTTPRuntime)
	dispatch := capservice.NewInvocationService(capservice.InvocationServiceOptions{
		Catalog:     capservice.NewRegistryService(capservice.RegistryServiceOptions{DB: db}),
		Router:      caprouter.NewService(caprouter.ServiceOptions{DB: db}),
		Audit:       capservice.NewAuditService(capservice.AuditServiceOptions{TraceRepo: caprepo.NewInvocationTraceRepository(db)}),
		CoreInvoker: capservice.NewCoreCapabilityMux(f),
	})
	f.registry, f.router, err = bootstrap.NewBusinessRouting(db, dispatch)
	require.NoError(t, err)
	evidence(t, "tenant", map[string]any{"env": run.Env, "tenant": tenant, "admin": reqctx.GetUserUUID(admin), "agent": run.Agent,
		"unauthorized_agent": other, "agent_revision": run.Revision, "snapshot": run.Snapshot, "owner": craft, "sample": f.sample})
	return f
}

// Admission is explicit. A new binary never creates an Agent grant. This
// fixture models a trusted publication and the tenant's exact read grants.
func (f *routingFixture) publishCapabilities(first bool) {
	t, db, tenant := f.t, f.db, f.run.Tenant.String()
	t.Helper()
	for _, c := range sampleCalls {
		pkg := f.running[c.owner].pkg
		if !first {
			record := db.Model(&capmodel.CapabilityRecord{}).Where("capability_id = ? AND plugin_id = ?", c.id(), c.owner).
				Updates(map[string]any{"plugin_version": pkg.version, "capabilities_hash": pkg.archive})
			require.NoError(t, record.Error)
			require.EqualValues(t, 1, record.RowsAffected)
			reg := db.Model(&capmodel.CapabilityRegistration{}).Where("capability_id = ? AND tenant_uuid = ?", c.id(), tenant).Update("contract_ref", pkg.version)
			require.NoError(t, reg.Error)
			require.EqualValues(t, 1, reg.RowsAffected)
			continue
		}
		role, extra := "inspect", ""
		if c.name == "read" {
			role = "target"
			extra = fmt.Sprintf(`,"inspect_capability_id":"%s.sample.inspect","fields":{"sample":{"type":"uuid","required":true}},"public_values":{"pending":"sample.pending","ready":"sample.ready"}`, c.owner)
		}
		record := capmodel.CapabilityRecord{UUID: uuid.New(), CapabilityID: c.id(), PluginID: c.owner, PluginVersion: pkg.version,
			CapabilitiesHash: pkg.archive, Title: c.name, Status: "published",
			Annotations: []byte(fmt.Sprintf(`{"permission_codes":[%q],"agent_usable":true,"risk_level":"low"}`, c.permission())),
			Protocols:   []byte(fmt.Sprintf(`[{"channel":"core_internal","endpoint":%q,"method":"INVOKE","actor_context":"service_actor","resource_scope":"tenant"}]`, c.endpoint())),
			Policy:      []byte(fmt.Sprintf(`{"business_routing":{"version":1,"role":%q,"minimum":{"effect":"read","risk":"low","approval":false,"confirmation":false},"permission_code":%q%s}}`, role, c.permission(), extra))}
		require.NoError(t, db.Create(&record).Error)
		policy := capmodel.RoutingPolicy{Strategy: "weighted"}
		policy.UUID = uuid.New()
		require.NoError(t, db.Create(&policy).Error)
		reg := capmodel.CapabilityRegistration{TenantUUID: tenant, CapabilityID: c.id(), Status: "published", Version: 1, ContractRef: pkg.version, RoutingPolicyID: policy.UUID}
		require.NoError(t, db.Create(&reg).Error)
		adapter := capmodel.AdapterEndpoint{RegistrationID: reg.ID, TenantUUID: tenant, CapabilityID: c.id(), AdapterID: c.id(),
			TransportType: "core_internal", Endpoint: c.endpoint(), IsActive: true, Weight: 1, TimeoutMS: 1000}
		require.NoError(t, db.Create(&adapter).Error)
		grant := agentmodel.AgentCapabilityGrant{Env: f.run.Env, TenantUUID: tenant, AgentUUID: f.run.Agent, CapabilityUUID: record.UUID,
			CapabilityID: c.id(), PluginID: c.owner, PermissionCode: c.permission(), Status: "enabled", Source: "manual"}
		grant.UUID = uuid.New()
		require.NoError(t, db.Create(&grant).Error)
		evidence(t, "grant", map[string]any{"agent": f.run.Agent, "plugin": grant.PluginID, "grant": grant.UUID, "capability": grant.CapabilityID,
			"capability_uuid": record.UUID, "permission": grant.PermissionCode, "status": grant.Status, "registration": reg.ID})
	}
}

func (f *routingFixture) revoke(ctx context.Context, plugin string) error {
	return f.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, c := range sampleCalls {
			if c.owner != plugin {
				continue
			}
			if err := tx.Model(&capmodel.CapabilityRegistration{}).Where("tenant_uuid = ? AND capability_id = ?", f.run.Tenant.String(), c.id()).Update("status", "disabled").Error; err != nil {
				return err
			}
		}
		return tx.Model(&agentmodel.AgentCapabilityGrant{}).Where("tenant_uuid = ? AND plugin_id = ?", f.run.Tenant.String(), plugin).Update("status", "disabled").Error
	})
}

// Only these four operations bridge the Core mux and a pinned local process.
// No request can provide a path, method, token, publisher or installation.
func (f *routingFixture) InvokeCoreCapability(ctx context.Context, in capservice.CoreCapabilityInvokeInput) (map[string]any, error) {
	run, err := uuid.Parse(fmt.Sprint(in.Context["run_id"]))
	if err != nil || run == uuid.Nil || in.TenantUUID != f.run.Tenant.String() || in.Env != f.run.Env ||
		in.Context["agent_uuid"] != f.run.Agent.String() || routing.Subject(ctx) != f.run.Subject ||
		in.Method != "INVOKE" || len(in.Query) != 0 || len(in.Payload) != 1 {
		return nil, routing.ErrDenied
	}
	for _, c := range sampleCalls {
		live, ok := f.running[c.owner]
		if !ok || in.CapabilityID != c.id() || in.Endpoint != c.endpoint() || in.Context["permission_code"] != c.permission() ||
			in.Body["resource_version"] != live.pkg.version {
			continue
		}
		body, err := json.Marshal(in.Body)
		if err != nil {
			return nil, err
		}
		if c.name == "read" {
			f.reads++
		} else {
			f.inspections++
		}
		out, err := f.http.InvokePinnedHTTP(ctx, live.pin, pm.PinnedHTTPRequest{Method: http.MethodPost, Path: c.path, Body: body,
			Headers: map[string]string{"X-Test-Tenant": in.TenantUUID, "X-Test-Actor": routing.Subject(ctx),
				"X-Test-Run": run.String(), "X-Test-Installation": live.revision}})
		if err != nil {
			return nil, err
		}
		var result map[string]any
		err = json.Unmarshal(out, &result)
		return result, err
	}
	return nil, routing.ErrDenied
}
