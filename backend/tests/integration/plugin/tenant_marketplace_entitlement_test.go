package pluginintegration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/ArtisanCloud/PowerX/internal/app/shared"
	"github.com/ArtisanCloud/PowerX/internal/infra/plugin/manager"
	"github.com/ArtisanCloud/PowerX/internal/infra/plugin/manager/router"
	market "github.com/ArtisanCloud/PowerX/internal/infra/plugin/marketplace"
	pluginservice "github.com/ArtisanCloud/PowerX/internal/service/plugin"
	marketsvc "github.com/ArtisanCloud/PowerX/internal/service/plugin_marketplace"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestPaidPluginAccessRevocationIsTenantScoped(t *testing.T) {
	ctx := context.Background()
	db := setupTenantPluginRuntimeDB(t)
	tenantA, tenantB := uuid.NewString(), uuid.NewString()
	const paidID = "com.test.paid"
	const freeID = "com.artisan.cloud.base"
	var revoked, marketOffline atomic.Bool
	var checked, proxied atomic.Int32
	marketplace := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checked.Add(1)
		assertion := r.URL.Path == "/api/v1/host/commerce/entitlements/"+paidID &&
			r.Header.Get("Authorization") == "Bearer registered-host" && r.Header.Get("X-PowerX-Fingerprint") == "host-fingerprint"
		if !assertion {
			t.Error("entitlement request missed the registered installation or plugin")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if marketOffline.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		status := "pending_payment"
		if r.URL.Query().Get("tenant_id") == tenantA {
			status = "entitled"
			if revoked.Load() {
				status = "inactive"
			}
		}
		_ = json.NewEncoder(w).Encode(gin.H{"code": 0, "data": market.Entitlement{Status: status}})
	}))
	defer marketplace.Close()
	client := market.NewClient(marketplace.URL+"/api/v1", "", marketplace.Client())
	client.SetInstance("registered-host", "host-fingerprint")
	commerce := marketsvc.NewService(client, "1.0.0", nil)
	paidOrigin := commerce.Origin()
	paidOrigin.PurchaseRequired = true
	packages := map[string]plugin_mgr.Plugin{
		paidID: {ID: paidID, Version: "1.0.0", InstallOrigin: paidOrigin},
		freeID: {ID: freeID, Version: "0.1.8", InstallOrigin: commerce.Origin()},
	}
	registry := manager.NewJSONRegistry(filepath.Join(t.TempDir(), "registry.json"))
	for _, p := range packages {
		require.NoError(t, registry.Put(ctx, manager.Descriptor{Manifest: plugin_mgr.Manifest{ID: p.ID, Version: p.Version}, InstallOrigin: p.InstallOrigin}, plugin_mgr.StateEnabled))
		require.NoError(t, registry.SetCurrent(ctx, p.ID, p.Version))
	}
	require.NoError(t, registry.Save(ctx))
	require.NoError(t, registry.Load(ctx))
	previousManager := plugin_mgr.CurrentPluginManager()
	plugin_mgr.ResetGlobalForTest(manager.New(manager.Options{Registry: registry}))
	t.Cleanup(func() { plugin_mgr.ResetGlobalForTest(previousManager) })
	deps := &shared.Deps{DB: db, PluginMarketplace: commerce}
	svc := deps.TenantPluginService()

	p := packages[paidID]
	_, _, _, err := svc.Enable(ctx, tenantB, p, nil)
	require.Equal(t, "plugin_purchase_required", dto.CodeOf(err))
	b, err := svc.Get(ctx, tenantB, paidID, p)
	require.NoError(t, err)
	require.Nil(t, b, "denied enrollment must not create credentials")
	_, _, _, err = svc.Enable(ctx, tenantA, p, map[string]any{"saved": "existing configuration"})
	require.NoError(t, err)
	require.NoError(t, db.Exec("CREATE TABLE fixture_plugin_orders (tenant_uuid text, reference text)").Error)
	require.NoError(t, db.Exec("INSERT INTO fixture_plugin_orders (tenant_uuid, reference) VALUES (?, ?)", tenantA, "order-A-001").Error)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied.Add(1)
		if r.URL.Path == "/api/v1/admin/orders/current" {
			var reference string
			if err := db.Raw("SELECT reference FROM fixture_plugin_orders WHERE tenant_uuid = ?", tenantA).Scan(&reference).Error; err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(reference))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer upstream.Close()
	target, err := url.Parse(upstream.URL)
	require.NoError(t, err)
	engine := gin.New()
	gateway := router.NewDynamicRouter("/_p", engine)
	gateway.BindTenantPluginGuard(svc.RequireEnabled)
	gateway.BindPluginUsageGuard(svc.EnsurePluginAcceptsNewUsage)
	gateway.BindPluginPurchasePolicy(deps.PluginPurchaseRequired)
	for _, id := range []string{paidID, freeID} {
		gateway.MountAdminProxy(id, target)
		gateway.MountAPIProxy(id, target, "/api/v1", "/healthz")
	}
	request := func(tenant, id, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/_p/"+id+path, nil)
		req.Header.Set("Accept", "text/html")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(closeNotifyRecorder{rec}, req.WithContext(reqctx.WithTenantUUID(req.Context(), tenant)))
		return rec
	}
	paths := []string{"/admin/dashboard", "/admin/index.html", "/admin/report.json", "/api/v1/admin/ping"}
	for _, path := range paths {
		require.Equal(t, http.StatusNoContent, request(tenantA, paidID, path).Code)
		require.Equal(t, http.StatusForbidden, request(tenantB, paidID, path).Code)
	}
	_, err = gateway.ResolvePluginServiceTarget(ctx, tenantA, paidID, "1.0.0", "/api/v1/admin/ping")
	require.NoError(t, err)
	_, err = gateway.ResolvePluginServiceTarget(ctx, tenantB, paidID, "1.0.0", "/api/v1/admin/ping")
	require.Equal(t, pluginservice.ErrCodeTenantPluginDisabled, dto.CodeOf(err))
	const ordersPath = "/api/v1/admin/orders/current"
	require.Equal(t, "order-A-001", request(tenantA, paidID, ordersPath).Body.String())

	revoked.Store(true)
	for _, path := range paths {
		rec := request(tenantA, paidID, path)
		require.Equal(t, http.StatusForbidden, rec.Code)
		require.Contains(t, rec.Body.String(), "plugin_entitlement_inactive")
	}
	_, err = gateway.ResolvePluginServiceTarget(ctx, tenantA, paidID, "1.0.0", "/api/v1/admin/ping")
	require.Equal(t, "plugin_entitlement_inactive", dto.CodeOf(err))
	require.Equal(t, http.StatusForbidden, request(tenantA, paidID, ordersPath).Code)
	require.EqualValues(t, len(paths)+1, proxied.Load())
	instance, err := svc.Get(ctx, tenantA, paidID, p)
	require.NoError(t, err)
	require.True(t, instance.Enabled)
	require.Equal(t, "existing configuration", instance.Config["saved"])

	revoked.Store(false)
	require.Equal(t, "order-A-001", request(tenantA, paidID, ordersPath).Body.String())
	marketOffline.Store(true)
	require.Equal(t, http.StatusServiceUnavailable, request(tenantA, paidID, paths[len(paths)-1]).Code)
	priorChecks := checked.Load()
	_, _, _, err = svc.Enable(ctx, tenantB, packages[freeID], nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusNoContent, request(tenantB, freeID, paths[0]).Code)
	require.Equal(t, priorChecks, checked.Load(), "free plugins do not depend on Marketplace at runtime")
}
