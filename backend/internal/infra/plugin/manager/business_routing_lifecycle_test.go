//go:build routing_acceptance && linux

package manager_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ArtisanCloud/PowerX/internal/infra/plugin/manager/supervisor"
	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	capservice "github.com/ArtisanCloud/PowerX/internal/service/capability_registry"
	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	capmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/agent"
	pm "github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

const routes = `{"api_version":"powerx.routing/v1","namespace":"com.example.craft","revision":1,
"categories":[{"id":"com.example.craft.track","name":"跟踪","extends":"fact_query"}],
"routes":[
  {"id":"com.example.craft.local","category":"com.example.craft.track","description":"查询本厂打样",
   "actions":["com.example.craft.show_local"],"examples":["本厂样品进度"],"target":{"type":"capability","id":"com.example.craft.sample.read"},
   "policy":{"effect":"read","risk":"low","confirmation":false,"approval":false}},
  {"id":"com.example.craft.external","category":"com.example.craft.track","description":"查询供应商打样",
   "actions":["com.example.craft.show_external"],"examples":["供应商样品进度"],"target":{"type":"capability","id":"com.example.supplier.sample.read"},
   "policy":{"effect":"read","risk":"low","confirmation":false,"approval":false}}
]}`

var limits = routing.Constraints{Minimum: r.Policy{Effect: "read", Risk: "low"}, AllowedRoutes: []string{craft + ".local", craft + ".external"}}

func TestBusinessRoutingPluginLifecycle(t *testing.T) {
	require.Equal(t, "1", os.Getenv("POWERX_ROUTING_ACCEPTANCE"), "explicit opt-in required for native plugin processes")
	c1, c2 := buildPackage(t, craft, v1), buildPackage(t, craft, v2)
	s1, s2 := buildPackage(t, supplier, v1), buildPackage(t, supplier, v2)
	f := newRoutingFixture(t)
	f.install(c1, "install")
	f.install(s1, "install")
	f.publishCapabilities(true)
	f.bind("initial")
	f.both("initial", "pending")
	f.rejectInvalidPackage(s2)
	f.tenantOnly()
	f.deniedInputs()
	f.cycle(supplier)
	f.cycle(craft)
	f.both("reenabled", "pending")
	f.replace("upgrade", c2, s2, "ready")
	f.replace("rollback", c1, s1, "pending")
	f.uninstall()
}

func (f *routingFixture) bind(phase string) {
	t, scope := f.t, f.run.Scope
	t.Helper()
	next := routing.Source{Kind: "plugin", Namespace: craft, ID: uuid.MustParse(f.running[craft].revision)}
	var err error
	if f.src.ID == uuid.Nil {
		_, err = f.registry.Publish(f.caller, scope, next, 0, []byte(routes))
		require.ErrorIs(t, err, routing.ErrDenied)
		other := scope
		other.Agent = f.otherAgent
		_, err = f.registry.Publish(f.admin, other, next, 0, []byte(routes))
		require.ErrorIs(t, err, routing.ErrDependency)
		f.binding, err = f.registry.Publish(f.admin, scope, next, 0, []byte(routes))
		require.NoError(t, err)
		require.NoError(t, f.registry.SetOverride(f.admin, scope, next, 0, limits))
	} else {
		off, err := f.registry.Disable(f.admin, scope, f.src, f.binding.Generation)
		require.NoError(t, err)
		require.True(t, off.Disabled)
		_, err = f.registry.Publish(f.admin, scope, next, off.Generation, []byte(routes))
		require.ErrorIs(t, err, routing.ErrDenied)
		_, err = f.registry.RebindPluginInstallation(f.caller, scope, f.src, next, off.Generation, []byte(routes))
		require.ErrorIs(t, err, routing.ErrDenied)
		f.binding, err = f.registry.RebindPluginInstallation(f.admin, scope, f.src, next, off.Generation, []byte(routes))
		require.NoError(t, err)
		require.Equal(t, off.Generation+1, f.binding.Generation)
	}
	f.src = next
	require.False(t, f.binding.Disabled)
	store := repo.NewRoutingRepository(f.admin, f.db, scope.Tenant, scope.Env)
	override, err := store.Override(craft, false)
	require.NoError(t, err)
	require.EqualValues(t, 1, override.Generation)
	var got routing.Constraints
	require.NoError(t, json.Unmarshal(override.Constraints, &got))
	require.Equal(t, limits, got)
	current, err := store.Binding(scope.Agent, false)
	require.NoError(t, err)
	require.Equal(t, f.binding.Generation, current.Generation)
	owner, err := repo.NewServiceSessionRepository(f.db).Agent(f.admin, scope.Tenant, scope.Agent)
	require.NoError(t, err)
	require.NotNil(t, owner.OwnerPluginID)
	require.Equal(t, craft, *owner.OwnerPluginID)
	require.True(t, owner.ManagedByPlugin)
	var grants []agentmodel.AgentCapabilityGrant
	require.NoError(t, f.db.Where("tenant_uuid = ? AND agent_uuid = ? AND status = ?", scope.Tenant.String(), scope.Agent, "enabled").Order("capability_id").Find(&grants).Error)
	require.Len(t, grants, len(sampleCalls))
	ids := make([]uuid.UUID, len(grants))
	for i, g := range grants {
		require.Equal(t, sampleCalls[i].id(), g.CapabilityID)
		require.Equal(t, sampleCalls[i].permission(), g.PermissionCode)
		require.Equal(t, sampleCalls[i].owner, g.PluginID)
		ids[i] = g.UUID
	}
	if f.grantIDs == nil {
		f.grantIDs, f.overrideID = ids, override.UUID
	}
	require.Equal(t, f.grantIDs, ids)
	require.Equal(t, f.overrideID, override.UUID)
	access, err := capservice.NewGrantStatusService(f.db).CurrentAccess(f.caller)
	require.NoError(t, err)
	require.Len(t, access.Granted, len(sampleCalls))
	for _, c := range sampleCalls {
		require.NoError(t, access.Require(c.id()))
	}
	evidence(t, "binding", map[string]any{"phase": phase, "source": next.ID, "agent": scope.Agent, "revision": f.binding.Revision,
		"generation": f.binding.Generation, "digest": f.binding.Digest, "override": override.UUID, "override_generation": override.Generation,
		"routes": got.AllowedRoutes, "grants": ids, "sts": access.Granted})
}

type query struct {
	run     routing.Run
	plan    *routing.Plan
	request routing.Request
	owner   string
}

func (f *routingFixture) plan(owner, sample string, agent uuid.UUID, text bool) query {
	t := f.t
	t.Helper()
	run := f.run
	run.ID, run.Message, run.Agent = uuid.New(), uuid.New(), agent
	key, question := "local", "本厂样品进度"
	if owner == supplier {
		key, question = "external", "供应商样品进度"
	}
	var request routing.Request
	var choose routing.Selector
	if text {
		// Fixed selection isolates the model from the process/authorization test.
		request.Text = question + " " + sample
		choose = func(_ context.Context, input string, candidates []routing.Candidate) ([]byte, error) {
			require.Equal(t, request.Text, input)
			for _, c := range candidates {
				if c.ID == craft+"."+key {
					return []byte(fmt.Sprintf(`{"goals":[{"routes":[%q],"inputs":{"sample":%q}}]}`, c.ID, sample)), nil
				}
			}
			return nil, routing.ErrDenied
		}
	} else {
		action, err := routing.DecodeAction([]byte(fmt.Sprintf(`{"action":"com.example.craft.show_%s","inputs":{"sample":%q}}`, key, sample)))
		require.NoError(t, err)
		request.Action = action
	}
	plan, handled, err := f.router.Plan(f.caller, run, request, choose)
	require.NoError(t, err)
	require.True(t, handled)
	require.Len(t, plan.Goals, 1)
	return query{run: run, plan: plan, request: request, owner: owner}
}

func (f *routingFixture) execute(q query) routing.Projection {
	f.t.Helper()
	result, err := f.router.Execute(f.caller, q.run, q.plan.ID, q.plan.Goals[0].ID)
	require.NoError(f.t, err)
	return result
}

type pluginReceipt struct {
	Plugin, Version, Installation, Value string
	Run, Operation, Receipt              uuid.UUID
	Writes                               *int64
}

func (f *routingFixture) ledger() []pluginReceipt {
	t := f.t
	t.Helper()
	var entries []pluginReceipt
	for _, id := range []string{craft, supplier} {
		file, err := os.Open(filepath.Join(f.dir, id+".jsonl"))
		require.NoError(t, err)
		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			var entry pluginReceipt
			require.NoError(t, json.Unmarshal(scanner.Bytes(), &entry))
			require.Equal(t, id, entry.Plugin)
			require.NotNil(t, entry.Writes)
			require.Zero(t, *entry.Writes)
			entries = append(entries, entry)
		}
		require.NoError(t, scanner.Err())
		require.NoError(t, file.Close())
	}
	return entries
}

func (f *routingFixture) verifyReceipt(q query, value string) (pluginReceipt, uuid.UUID) {
	t := f.t
	t.Helper()
	var matches []pluginReceipt
	for _, entry := range f.ledger() {
		if entry.Run == q.run.ID {
			matches = append(matches, entry)
		}
	}
	require.Len(t, matches, 1)
	got := matches[0]
	require.Equal(t, q.owner, got.Plugin)
	require.Equal(t, value, got.Value)
	require.Equal(t, f.running[q.owner].revision, got.Installation)
	require.Equal(t, f.running[q.owner].pkg.version, got.Version)
	var operation m.RoutingOperation
	require.NoError(t, f.db.Where("uuid = ? AND tenant_uuid = ? AND env = ? AND status = ?", got.Operation, q.run.Tenant, q.run.Env, "completed").Take(&operation).Error)
	var task m.RoutingTask
	require.NoError(t, f.db.Where("uuid = ? AND plan_uuid = ? AND goal_id = ?", operation.TaskUUID, q.plan.ID, q.plan.Goals[0].ID).Take(&task).Error)
	require.Equal(t, operation.Receipt, task.Receipt)
	var stored struct{ Receipt routing.Receipt }
	require.NoError(t, json.Unmarshal(operation.Receipt, &stored))
	require.Equal(t, routing.Receipt{Operation: got.Operation, Ref: got.Receipt, Tenant: q.run.Tenant, Object: uuid.MustParse(f.sample), Value: value}, stored.Receipt)
	var trace capmodel.InvocationTrace
	require.NoError(t, f.db.Where("trace_id = ? AND tenant_uuid = ? AND plugin_id = ?", got.Operation.String(), q.run.Tenant.String(), q.owner).Take(&trace).Error)
	access, err := capservice.NewGrantStatusService(f.db).CurrentAccess(f.caller)
	require.NoError(t, err)
	require.NotEmpty(t, access.Subject)
	require.Equal(t, access.Subject, trace.CallerSubject)
	require.Equal(t, "completed", trace.Status)
	require.Equal(t, q.owner+".sample.read", trace.CapabilityID)
	require.Equal(t, "core_internal", trace.ProtocolUsed)
	require.False(t, trace.FallbackUsed)
	require.Equal(t, got.Operation.String(), trace.IdempotencyKey)
	require.NotEqual(t, uuid.Nil, trace.UUID)
	return got, trace.UUID
}

func (f *routingFixture) both(phase, value string) {
	t := f.t
	t.Helper()
	for _, owner := range []string{craft, supplier} {
		start := f.reads
		for _, mode := range []string{"text", "action"} {
			q := f.plan(owner, f.sample, f.run.Agent, mode == "text")
			result := f.execute(q)
			require.Equal(t, "routing.receipt_verified", result.Reason, "%s %s %s", phase, owner, mode)
			require.Equal(t, "sample."+value, result.Value)
			before, inspected := f.reads, f.inspections
			replayed, handled, err := f.router.Plan(f.caller, q.run, q.request, nil)
			require.NoError(t, err)
			require.True(t, handled)
			require.Equal(t, q.plan, replayed)
			require.Equal(t, result, f.execute(q))
			require.Equal(t, before, f.reads)
			require.Equal(t, inspected, f.inspections)
			entry, trace := f.verifyReceipt(q, value)
			evidence(t, "read", map[string]any{"phase": phase, "mode": mode, "plugin": owner, "installation": entry.Installation,
				"request": q.run.Message, "run": q.run.ID, "plan": q.plan.ID, "operation": entry.Operation, "trace_id": entry.Operation,
				"trace_uuid": trace, "receipt": entry.Receipt, "value": value, "replay_reads": 0})
		}
		require.Equal(t, start+2, f.reads)
		require.Len(t, f.ledger(), f.reads)
	}
}

func (f *routingFixture) queued(owner string) query {
	f.t.Helper()
	q := f.plan(owner, f.sample, f.run.Agent, false)
	require.Equal(f.t, "selected", q.plan.Goals[0].Outcome)
	return q
}

func (f *routingFixture) denied(q query, reason, cause string) {
	t := f.t
	t.Helper()
	before, inspections := f.reads, f.inspections
	got := f.execute(q)
	require.Equal(t, "routing."+reason, got.Reason, cause)
	require.Empty(t, got.Value)
	require.Equal(t, before, f.reads)
	require.Equal(t, inspections, f.inspections)
	require.Len(t, f.ledger(), before)
	var task m.RoutingTask
	require.NoError(t, f.db.Where("plan_uuid = ? AND goal_id = ?", q.plan.ID, q.plan.Goals[0].ID).Take(&task).Error)
	require.Nil(t, task.Operation)
	evidence(t, "denied", map[string]any{"case": cause, "plugin": q.owner, "request": q.run.Message, "agent": q.run.Agent,
		"run": q.run.ID, "plan": q.plan.ID, "reason": got.Reason, "reads": f.reads - before})
}

func (f *routingFixture) disableTenant(id string) {
	t := f.t
	t.Helper()
	_, err := f.instances.Disable(f.admin, f.run.Tenant.String(), id)
	require.NoError(t, err)
	count, err := f.instances.CountActiveByPlugin(f.admin, id)
	require.NoError(t, err)
	require.Zero(t, count)
}

func (f *routingFixture) enableTenant(id string) {
	t := f.t
	t.Helper()
	p, err := f.mgr.Get(f.admin, id)
	require.NoError(t, err)
	_, _, _, err = f.instances.Enable(f.admin, f.run.Tenant.String(), p, nil)
	require.NoError(t, err)
	count, err := f.instances.CountActiveByPlugin(f.admin, id)
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
}

func (f *routingFixture) tenantOnly() {
	disabled := f.queued(supplier)
	reenabled := f.queued(supplier)
	f.disableTenant(supplier)
	f.denied(disabled, "revoked", "target_tenant_disabled")
	f.enableTenant(supplier)
	f.denied(reenabled, "revoked", "target_tenant_reenabled")
}

func (f *routingFixture) deniedInputs() {
	t := f.t
	t.Helper()
	before, inspected := f.reads, f.inspections
	f.denied(f.plan(supplier, f.sample, f.otherAgent, false), "unavailable", "other_agent")
	require.Equal(t, inspected, f.inspections)
	f.denied(f.plan(supplier, f.foreign, f.run.Agent, false), "object_denied", "other_tenant_sample")
	require.Equal(t, inspected+1, f.inspections)
	// Each case removes exactly one fact after planning, with the same STS token.
	for _, test := range []struct {
		cause, id, column, value, restore string
	}{
		{"wrong_publisher", "read", "plugin_id", craft, supplier},
		{"empty_publisher", "read", "plugin_id", "", supplier},
		{"revoked_read", "read", "status", "disabled", "enabled"},
		{"revoked_inspector", "inspect", "status", "disabled", "enabled"},
		{"tenant_unregistered", "read", "status", "disabled", "published"},
	} {
		q := f.queued(supplier)
		change := func(value string) {
			row := f.db.Model(&agentmodel.AgentCapabilityGrant{}).Where("agent_uuid = ?", f.run.Agent)
			if test.cause == "tenant_unregistered" {
				row = f.db.Model(&capmodel.CapabilityRegistration{})
			}
			res := row.Where("tenant_uuid = ? AND capability_id = ?", f.run.Tenant.String(), supplier+".sample."+test.id).Update(test.column, value)
			require.NoError(t, res.Error)
			require.EqualValues(t, 1, res.RowsAffected)
		}
		change(test.value)
		f.denied(q, "revoked", test.cause)
		change(test.restore)
	}
	require.Equal(t, before, f.reads)
}

func (f *routingFixture) cycle(id string) {
	t := f.t
	t.Helper()
	old := f.running[id]
	off, on := f.queued(supplier), f.queued(supplier)
	f.disableTenant(id)
	require.NoError(t, f.mgr.Disable(f.admin, id))
	f.assertStopped(old)
	p, err := f.mgr.Get(f.admin, id)
	require.NoError(t, err)
	require.Equal(t, pm.StateDisabled, p.State)
	require.Empty(t, p.ActivationID)
	evidence(t, "disable", map[string]any{"plugin": id, "installation": old.revision, "state": p.State, "pid_exited": old.pid})
	f.denied(off, "revoked", "disabled_"+id)
	require.NoError(t, f.mgr.Enable(f.admin, id))
	f.capture(old.pkg, old.revision, "reenable")
	f.enableTenant(id)
	next := f.running[id]
	require.NotEqual(t, old.active, next.active)
	require.NotEqual(t, old.pin, next.pin)
	_, err = f.http.InvokePinnedHTTP(f.admin, old.pin, pm.PinnedHTTPRequest{Method: "POST", Path: "/status"})
	require.ErrorIs(t, err, supervisor.ErrUnpinnedProcess)
	f.denied(on, "revoked", "reenabled_"+id)
}

func (f *routingFixture) replace(phase string, source, target nativePackage, want string) {
	t := f.t
	t.Helper()
	local, cross := f.queued(craft), f.queued(supplier)
	carry := f.queued(supplier)
	for _, next := range []nativePackage{target, source} {
		old := f.running[next.id]
		f.install(next, phase)
		require.NotEqual(t, old.revision, f.running[next.id].revision)
		f.enableTenant(next.id)
		if next.id == supplier {
			// Source and its binding have not changed. Target replacement
			// alone must prevent dispatch of the queued cross-plugin read.
			f.denied(cross, "revoked", phase+"_target")
		}
	}
	f.denied(local, "revoked", phase+"_source")
	f.publishCapabilities(false)
	f.bind(phase)
	f.denied(carry, "revoked", phase+"_after_rebind")
	f.both(phase, want)
}

func (f *routingFixture) uninstall() {
	t := f.t
	t.Helper()
	local, cross := f.queued(craft), f.queued(supplier)
	for _, id := range []string{supplier, craft} {
		p := f.running[id]
		err := f.mgr.Uninstall(f.admin, id, p.pkg.version)
		require.True(t, pm.IsCode(err, pm.CodeConflict), "active tenant must block uninstall: %v", err)
		proof, err := f.http.PinHTTP(f.admin, id, p.pkg.version, p.pkg.implementation)
		require.NoError(t, err)
		require.Equal(t, p.pin, proof)
		f.disableTenant(id)
		require.NoError(t, f.mgr.Uninstall(f.admin, id, p.pkg.version))
		f.assertStopped(p)
		_, err = f.mgr.Get(f.admin, id)
		require.True(t, pm.IsCode(err, pm.CodeNotFound))
		var grants, registrations int64
		require.NoError(t, f.db.Model(&agentmodel.AgentCapabilityGrant{}).Where("plugin_id = ? AND status = ?", id, "disabled").Count(&grants).Error)
		require.NoError(t, f.db.Model(&capmodel.CapabilityRegistration{}).Where("capability_id IN ? AND status = ?",
			[]string{id + ".sample.read", id + ".sample.inspect"}, "disabled").Count(&registrations).Error)
		require.EqualValues(t, 2, grants)
		require.EqualValues(t, 2, registrations)
		evidence(t, "uninstall", map[string]any{"plugin": id, "installation": p.revision, "pid_exited": p.pid,
			"disabled_registrations": registrations, "disabled_grants": grants, "active_tenant_rejected": true})
		if id == supplier {
			f.denied(cross, "revoked", "uninstalled_target")
		} else {
			f.denied(local, "revoked", "uninstalled_source")
		}
	}
	plugins, err := f.mgr.List(f.admin)
	require.NoError(t, err)
	require.Empty(t, plugins)
	require.Empty(t, f.running)
	off, err := f.registry.Disable(f.admin, f.run.Scope, f.src, f.binding.Generation)
	require.NoError(t, err)
	require.True(t, off.Disabled)
	require.Equal(t, 16, f.reads)
	entries := f.ledger()
	require.Len(t, entries, f.reads)
	var writes int64
	for _, entry := range entries {
		writes += *entry.Writes
	}
	var operations, traces int64
	require.NoError(t, f.db.Model(&m.RoutingOperation{}).Count(&operations).Error)
	require.EqualValues(t, f.reads, operations)
	require.NoError(t, f.db.Model(&capmodel.InvocationTrace{}).Where("status = ?", "completed").Count(&traces).Error)
	require.EqualValues(t, f.inspections+f.reads, traces)
	evidence(t, "totals", map[string]any{"reads": f.reads, "inspections": f.inspections, "verified_operations": operations,
		"completed_traces": traces, "business_writes": writes, "remaining_plugins": len(plugins), "binding_disabled": off.Disabled})
}
