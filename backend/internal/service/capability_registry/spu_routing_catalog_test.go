package capability_registry

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	models "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	iammodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/iam"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/capability_registry"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

const statusAssets = "../agent_routing/spustatus/testdata/0.4.15"

func TestSPUStatusCatalogMaterializesOnlyReviewedOperations(t *testing.T) {
	ctx := context.Background()
	tenant := uuid.NewString()
	db := newMemoryDB(t)
	worker := NewSyncWorker(SyncWorkerConfig{DB: db, TenantUUID: tenant})
	var expected struct {
		Entries []struct {
			ID        string          `json:"capability_id"`
			Protocols json.RawMessage `json:"protocols"`
			Policy    json.RawMessage `json:"policy"`
			Path      string          `json:"plugin_post"`
		} `json:"expected_bindings"`
	}
	raw, err := os.ReadFile(filepath.Join(statusAssets, "docs/contracts/spu-status/bindings.expected.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &expected))
	require.Len(t, expected.Entries, 2)
	for _, entry := range expected.Entries {
		op, ok := spu.Lookup(entry.ID)
		require.True(t, ok)
		require.True(t, spu.Match(entry.Protocols, []models.ProtocolBinding{op.Protocol()}))
		require.True(t, spu.Match(entry.Policy, op.Policy()))
		require.Equal(t, spu.HTTPBase+op.Path(), entry.Path)
	}
	require.NoError(t, worker.ProcessArtifact(ctx, statusAssets))
	records := repo.NewCapabilityRecordRepository(db, nil)
	for _, op := range spu.Operations() {
		rec, err := records.GetByCapabilityID(ctx, op.ID)
		require.NoError(t, err)
		require.True(t, op.Matches(rec), op.ID)
		_, err = RoutingBindingDigest(rec)
		require.NoError(t, err)
		var reg models.CapabilityRegistration
		require.NoError(t, db.Where("capability_id = ? AND tenant_uuid = ?", op.ID, tenant).Preload("Adapters").Take(&reg).Error)
		require.True(t, op.Registered(reg, tenant, time.Now()), op.ID)
		var permission iammodel.Permission
		module, resource, action := op.IAM()
		require.NoError(t, db.Where("module = ? AND resource = ? AND action = ?", module, resource, action).Take(&permission).Error)
		require.False(t, permission.AllowAPIKey)
		require.Equal(t, "plugin:"+spu.Plugin, permission.Source)
	}
	var count int64
	require.NoError(t, db.Model(&iammodel.Permission{}).Where("source = ?", "plugin:"+spu.Plugin).Count(&count).Error)
	require.EqualValues(t, 3, count)
	require.NoError(t, db.Model(&iammodel.RolePermission{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestSPUStatusCatalogFailsBeforePartialPublication(t *testing.T) {
	op, _ := spu.Lookup(spu.Read)
	for name, path := range map[string]string{"descriptor": op.Descriptor(), "input": op.Schema("input"), "output": op.Schema("output")} {
		t.Run(name, func(t *testing.T) {
			db := newMemoryDB(t)
			dir := t.TempDir()
			require.NoError(t, os.CopyFS(dir, os.DirFS(statusAssets)))
			require.NoError(t, os.WriteFile(filepath.Join(dir, path), []byte("{}"), 0600))
			worker := NewSyncWorker(SyncWorkerConfig{DB: db, TenantUUID: uuid.NewString()})
			require.Error(t, worker.ProcessArtifact(context.Background(), dir))
			var count int64
			require.NoError(t, db.Model(&models.CapabilityRecord{}).Count(&count).Error)
			require.Zero(t, count)
		})
	}
	manifest, err := loadManifest(statusAssets)
	require.NoError(t, err)
	for _, mutate := range []func(*capabilityCatalog){
		func(c *capabilityCatalog) { c.Capabilities = c.Capabilities[:1] },
		func(c *capabilityCatalog) { c.Capabilities = append(c.Capabilities, c.Capabilities[0]) },
		func(c *capabilityCatalog) { c.Plugin.ID = "com.example.other" },
		func(c *capabilityCatalog) { c.Plugin.Version = "0.4.14" },
		func(c *capabilityCatalog) { c.Capabilities[0].Protocols[0].Endpoint = "https://example.invalid" },
		func(c *capabilityCatalog) { c.Capabilities[0].Protocols[0].ActorContext = "admin_user" },
		func(c *capabilityCatalog) {
			c.Capabilities[1].Protocols = append(c.Capabilities[1].Protocols, op.Protocol())
		},
	} {
		catalog, err := loadCatalog(statusAssets, manifest)
		require.NoError(t, err)
		catalog.Plugin = pluginMetadata{ID: spu.Plugin, Version: spu.Version}
		mutate(catalog)
		require.Error(t, prepareRoutingCatalog(statusAssets, manifest, catalog.Plugin, catalog.Capabilities))
	}
}

func TestSPUStatusCatalogRejectsUnsafeLegacyBaseBeforePublishing(t *testing.T) {
	manifest, err := loadManifest(statusAssets)
	require.NoError(t, err)
	const base = "${POWERX_PLUGIN_HTTP_BASE:-/api/v1}"
	for _, path := range []string{"//other", "/../item", "/a/./b", "/item?x=1", "/item#x", "/item%2Fx", "/$path", "/a\\b"} {
		catalog, err := loadCatalog(statusAssets, manifest)
		require.NoError(t, err)
		other := catalogCapability{ID: spu.Plugin + ".example", Protocols: []models.ProtocolBinding{
			{Channel: "rest", Method: "GET", Endpoint: base + path},
		}}
		require.ErrorIs(t, prepareRoutingCatalog(statusAssets, manifest, pluginMetadata{ID: spu.Plugin, Version: spu.Version},
			append(catalog.Capabilities, other)), spu.ErrUnavailable, path)
	}
}
