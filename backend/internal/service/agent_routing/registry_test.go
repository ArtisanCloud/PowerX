package agent_routing

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	coremodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type testDirectory struct {
	scope     Scope
	owners    map[string]Source
	resources map[r.Target]Resource
	denied    bool
}

func (d *testDirectory) Authorize(ctx context.Context, _ *gorm.DB, scope Scope, src Source, op Operation) (string, error) {
	if d.denied || d.owners[src.Namespace] != src || d.scope != scope || (op != Use && !reqctx.IsRoot(ctx)) {
		return "", ErrDenied
	}
	return reqctx.GetUserUUID(ctx), nil
}

func (d *testDirectory) Resolve(_ context.Context, _ *gorm.DB, scope Scope, _ Source, target r.Target, version string) (Resource, error) {
	item, ok := d.resources[target]
	if d.denied || !ok || scope != d.scope || (version != "" && version != item.Binding.Version) {
		return Resource{}, ErrDependency
	}
	return item, nil
}

func (d *testDirectory) register(ns string) (Source, r.Target) {
	src := Source{Kind: "plugin", Namespace: ns, ID: uuid.New()}
	target := r.Target{Type: "capability", ID: ns + ".status"}
	d.owners[ns] = src
	d.resources[target] = Resource{Target: target, UUID: uuid.New(), Binding: r.Binding{Version: "1.0", Policy: r.Policy{Effect: "read", Risk: "low"}},
		Fields: map[string]Field{"sample": {Type: "uuid", Required: true}}, RequiresObject: true}
	return src, target
}

func fixture(t *testing.T) (context.Context, *Registry, *testDirectory, Source, r.Target) {
	t.Helper()
	previous := coremodel.PowerXSchema
	coremodel.PowerXSchema = "main"
	t.Cleanup(func() { coremodel.PowerXSchema = previous })
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&m.RoutingRevision{}, &m.RoutingBinding{}, &m.RoutingOverride{},
		&m.RoutingPlan{}, &m.RoutingTask{}, &m.RoutingOperation{}, &m.RoutingEvent{}))
	d := &testDirectory{scope: Scope{Tenant: uuid.New(), Agent: uuid.New(), Env: "dev"},
		owners: map[string]Source{}, resources: map[r.Target]Resource{}}
	src, target := d.register("com.example.craft")
	registry, err := NewRegistry(db, d, nil)
	require.NoError(t, err)
	ctx := reqctx.WithIsRoot(reqctx.WithUserUUID(context.Background(), uuid.NewString()), true)
	ctx = reqctx.WithEnv(reqctx.WithTenantUUID(ctx, d.scope.Tenant.String()), d.scope.Env)
	return ctx, registry, d, src, target
}

func document(ns string, rev int) []byte {
	return []byte(fmt.Sprintf(`{"api_version":"powerx.routing/v1","namespace":%[1]q,"revision":%[2]d,
		"categories":[{"id":"%[1]s.tracking","name":"进度跟踪","extends":"fact_query"}],
		"routes":[{"id":"%[1]s.query","category":"%[1]s.tracking","description":"查询进度",
		"actions":["%[1]s.check"],"examples":["样品进度如何？"],
		"target":{"type":"capability","id":"%[1]s.status"},
		"policy":{"effect":"read","risk":"low","confirmation":false,"approval":false}}]}`, ns, rev))
}

func TestPublicationPreservesPreviousBindingAndPins(t *testing.T) {
	ctx, registry, d, src, target := fixture(t)
	g := d.scope
	_, enabled, err := registry.open(ctx, registry.db, g, nil)
	require.NoError(t, err)
	require.False(t, enabled)
	publish := func(expected uint64, doc []byte) (Activation, error) {
		return registry.Publish(ctx, g, src, expected, doc)
	}
	first, err := publish(0, document(src.Namespace, 1))
	require.NoError(t, err)
	same, err := publish(0, append(document(src.Namespace, 1), ' '))
	require.NoError(t, err)
	require.Equal(t, first, same)
	modified := func(rev int, old, replacement string) []byte {
		return []byte(strings.ReplaceAll(string(document(src.Namespace, rev)), old, replacement))
	}
	_, err = publish(1, modified(1, "查询进度", "改名"))
	require.ErrorIs(t, err, ErrRevision)
	for _, invalid := range [][]byte{
		modified(2, "fact_query", "unregistered"),
		modified(2, "craft.status", "missing"),
		modified(2, "craft.check", "other.check"),
		modified(2, `"effect":"read"`, `"effect":"write"`),
		document("other", 2),
	} {
		_, err = publish(1, invalid)
		require.Error(t, err)
	}
	var count int64
	require.NoError(t, registry.db.Model(&m.RoutingRevision{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	views, _, err := registry.open(ctx, registry.db, g, nil)
	require.NoError(t, err)
	require.Len(t, views, 1)
	old := views[0].pin
	require.Equal(t, first.Revision, old.Revision)
	limits := Constraints{Minimum: r.Policy{Risk: "high", Effect: "none", Approval: true}, AllowedRoutes: []string{src.Namespace + ".query"}}
	require.NoError(t, registry.SetOverride(ctx, g, src, 0, limits))
	require.ErrorIs(t, registry.SetOverride(ctx, g, src, 0, limits), ErrConflict)
	next, err := publish(1, document(src.Namespace, 2))
	require.NoError(t, err)
	_, err = publish(2, document(src.Namespace, 1))
	require.ErrorIs(t, err, ErrConflict)
	views, _, err = registry.open(ctx, registry.db, g, nil)
	require.NoError(t, err)
	require.Equal(t, next.Revision, views[0].pin.Revision)
	require.Equal(t, limits, views[0].constraints)
	historical, _, err := registry.open(ctx, registry.db, g, &old)
	require.NoError(t, err)
	require.Equal(t, first.Revision, historical[0].pin.Revision)
	keep := d.resources[target]
	delete(d.resources, target)
	_, err = registry.Activate(ctx, g, src, next.Generation, 1)
	require.ErrorIs(t, err, ErrDependency)
	d.resources[target] = keep
	rolled, err := registry.Activate(ctx, g, src, next.Generation, 1)
	require.NoError(t, err)
	require.Equal(t, first.Revision, rolled.Revision)
	disabled, err := registry.Disable(ctx, g, src, rolled.Generation)
	require.NoError(t, err)
	_, enabled, err = registry.open(ctx, registry.db, g, &old)
	require.True(t, enabled)
	require.ErrorIs(t, err, ErrDisabled)
	replay, err := publish(0, document(src.Namespace, 1))
	require.NoError(t, err)
	require.True(t, replay.Disabled)
	_, err = registry.Activate(ctx, g, src, disabled.Generation, 1)
	require.NoError(t, err)
	_, _, err = registry.open(ctx, registry.db, g, &old)
	require.ErrorIs(t, err, ErrDisabled)
}

func TestConcurrentPublicationCASAndOwnership(t *testing.T) {
	ctx, registry, d, src, _ := fixture(t)
	g := d.scope
	_, err := registry.Publish(ctx, g, src, 0, document(src.Namespace, 1))
	require.NoError(t, err)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := registry.Publish(ctx, g, src, 1, document(src.Namespace, i+2))
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	var success, conflicts int
	for err := range results {
		if err == nil {
			success++
		} else {
			require.ErrorIs(t, err, ErrConflict)
			conflicts++
		}
	}
	require.Equal(t, 1, success)
	require.Equal(t, 1, conflicts)
	for _, c := range []context.Context{reqctx.WithTenantUUID(ctx, uuid.NewString()), reqctx.WithEnv(ctx, "prod"), reqctx.WithIsRoot(ctx, false)} {
		_, err := registry.Publish(c, g, src, 2, document(src.Namespace, 4))
		require.ErrorIs(t, err, ErrDenied)
	}
	forged := src
	forged.ID = uuid.New()
	_, err = registry.Publish(ctx, g, forged, 2, document(src.Namespace, 4))
	require.ErrorIs(t, err, ErrDenied)
	// A parent namespace may not steal an existing nested action.
	other, _ := d.register("com.example")
	bad := strings.ReplaceAll(string(document(other.Namespace, 1)), "com.example.check", src.Namespace+".check")
	_, err = registry.Publish(ctx, g, other, 2, []byte(bad))
	require.ErrorContains(t, err, "action_conflict")
	_, err = registry.Publish(ctx, g, other, 2, document(other.Namespace, 1))
	require.NoError(t, err)
	views, _, err := registry.open(ctx, registry.db, g, nil)
	require.NoError(t, err)
	require.Len(t, views, 2)
	var count int64
	require.NoError(t, registry.db.Model(&m.RoutingRevision{}).Count(&count).Error)
	require.EqualValues(t, 3, count)
}

func TestRebindPluginInstallationRequiresExplicitDisabledSource(t *testing.T) {
	ctx, registry, d, original, target := fixture(t)
	scope := d.scope
	documentV1 := document(original.Namespace, 1)
	before, err := registry.Publish(ctx, scope, original, 0, documentV1)
	require.NoError(t, err)
	views, _, err := registry.open(ctx, registry.db, scope, nil)
	require.NoError(t, err)
	pinned := views[0].pin
	limits := Constraints{Minimum: r.Policy{Effect: "none", Risk: "high", Approval: true}}
	require.NoError(t, registry.SetOverride(ctx, scope, original, 0, limits))

	next := original
	next.ID = uuid.New()
	d.owners[next.Namespace] = next
	_, err = registry.RebindPluginInstallation(ctx, scope, original, next, before.Generation, documentV1)
	require.ErrorIs(t, err, ErrDenied)
	d.owners[next.Namespace] = original
	off, err := registry.Disable(ctx, scope, original, before.Generation)
	require.NoError(t, err)
	d.owners[next.Namespace] = next
	_, err = registry.Publish(ctx, scope, next, off.Generation, documentV1)
	require.ErrorIs(t, err, ErrDenied)
	for _, actor := range []context.Context{reqctx.WithIsRoot(ctx, false), WithServicePrincipal(ctx, ServicePrincipal{Plugin: next.Namespace, Actor: "client:test"})} {
		_, err = registry.RebindPluginInstallation(actor, scope, original, next, off.Generation, documentV1)
		require.ErrorIs(t, err, ErrDenied)
	}
	for _, bad := range []Source{next, {Kind: "plugin", Namespace: next.Namespace, ID: uuid.New()},
		{Kind: "tenant", Namespace: next.Namespace, ID: original.ID}, {Kind: "plugin", Namespace: "org.other", ID: original.ID}} {
		_, err = registry.RebindPluginInstallation(ctx, scope, bad, next, off.Generation, documentV1)
		require.ErrorIs(t, err, ErrDenied)
	}
	_, err = registry.RebindPluginInstallation(ctx, scope, original, next, before.Generation, documentV1)
	require.ErrorIs(t, err, ErrConflict)
	resource := d.resources[target]
	delete(d.resources, target)
	_, err = registry.RebindPluginInstallation(ctx, scope, original, next, off.Generation, documentV1)
	require.ErrorIs(t, err, ErrDependency)
	var count int64
	require.NoError(t, registry.db.Model(&m.RoutingRevision{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	d.resources[target] = resource
	after, err := registry.RebindPluginInstallation(ctx, scope, original, next, off.Generation, documentV1)
	require.NoError(t, err)
	require.False(t, after.Disabled)
	require.NotEqual(t, before.Revision, after.Revision)
	require.Equal(t, before.Digest, after.Digest)
	require.Equal(t, off.Generation+1, after.Generation)
	_, err = registry.RebindPluginInstallation(ctx, scope, original, next, after.Generation, documentV1)
	require.ErrorIs(t, err, ErrDenied)
	views, _, err = registry.open(ctx, registry.db, scope, nil)
	require.NoError(t, err)
	require.Equal(t, next, views[0].pin.Source)
	require.Equal(t, limits, views[0].constraints)
	require.Greater(t, views[0].pin.Epoch, pinned.Epoch)
	_, _, err = registry.open(ctx, registry.db, scope, &pinned)
	require.ErrorIs(t, err, ErrDisabled)
}
