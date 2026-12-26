package bootstrap

import (
	"context"
	"os"
	"testing"
	"time"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	syncsvc "github.com/ArtisanCloud/PowerX/internal/service/capability_registry"
	coremodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	reg "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	iam "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/iam"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/capability_registry"
	coreiam "github.com/ArtisanCloud/PowerX/pkg/corex/iam"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"path/filepath"
)

func TestSPUStatusFullCandidateCatalog(t *testing.T) {
	root := os.Getenv("POWERX_TEST_CATALOG")
	require.NotEmpty(t, root)
	ctx := context.Background()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{DisableForeignKeyConstraintWhenMigrating: true, Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(1)
	prevSchema := coremodel.PowerXSchema
	coremodel.PowerXSchema = "main"
	defer func() { coremodel.PowerXSchema = prevSchema }()
	require.NoError(t, db.AutoMigrate(
		&reg.CapabilityRecord{}, &reg.CapabilityRegistration{}, &reg.AdapterEndpoint{}, &reg.RoutingPolicy{}, &reg.FallbackPlan{},
		&reg.WorkflowTemplateRef{}, &reg.CapabilitySyncJob{}, &iam.Permission{}, &iam.Role{}, &iam.RolePermission{}))
	tenant := uuid.NewString()
	for _, code := range []coreiam.RoleCode{coreiam.CodeRoleOwner, coreiam.CodeRoleAdmin, coreiam.CodeRoleUser, coreiam.CodeRoleReadonly, coreiam.CodeRoleVendor} {
		role := iam.Role{TenantUUID: tenant, Code: code, Name: string(code), Scope: "tenant"}
		role.UUID = uuid.New()
		require.NoError(t, db.Create(&role).Error)
	}
	var manifest plugin_mgr.Manifest
	rbac, err := os.ReadFile(filepath.Join(root, "plugin.d/rbac.yaml"))
	require.NoError(t, err)
	require.NoError(t, yaml.Unmarshal(rbac, &manifest))
	manifest.ID = spu.Plugin
	manifest.Version = os.Getenv("POWERX_FIXTURE_VERSION")
	if manifest.Version == "" {
		manifest.Version = spu.Version
	}
	skills := []string{spu.Skill}
	expectedIAM, expectedCapabilities := 239, 241
	if manifest.Version == spu.ListVersion {
		skills = append(skills, spu.ListSkill)
		expectedIAM, expectedCapabilities = 242, 244
	}
	ops := spu.PackageOperations(manifest.Version)
	require.Len(t, ops, 3*len(skills))
	require.Len(t, manifest.Permissions, expectedIAM)
	require.Len(t, buildPluginPermissionRows(manifest), expectedIAM)
	require.NoError(t, syncPluginManifestPermissions(ctx, db, manifest))
	count := func(row any, where string, params ...any) int64 {
		var n int64
		require.NoError(t, db.Model(row).Where(where, params...).Count(&n).Error)
		return n
	}
	assertIAM := func() {
		t.Helper()
		require.EqualValues(t, expectedIAM, count(&iam.Permission{}, "source=?", "plugin:"+spu.Plugin))
		require.EqualValues(t, 11, count(&iam.Permission{}, "source=? AND allow_api_key=?", "plugin:"+spu.Plugin, true))
		require.Zero(t, count(&iam.RolePermission{}, "role_id IN (?)", db.Model(&iam.Role{}).Select("id").Where("tenant_uuid=?", tenant)))
		for _, op := range ops {
			_, err := syncsvc.SPUPermission(ctx, db, op)
			require.NoError(t, err, op.ID)
		}
	}
	assertIAM()
	other := uuid.NewString()
	for index, id := range skills {
		set, err := syncsvc.ReviewSPUSkill(root, id, manifest.Version)
		require.NoError(t, err)
		register := func(tenant string) error {
			authorized := reqctx.WithIsRoot(reqctx.WithTenantUUID(ctx, tenant), true)
			return db.Transaction(func(tx *gorm.DB) error { return set.RegisterInitial(authorized, tx, tenant) })
		}
		require.Error(t, set.RegisterInitial(ctx, db, tenant))
		require.Error(t, db.Transaction(func(tx *gorm.DB) error { return set.RegisterInitial(ctx, tx, tenant) }))
		require.NoError(t, register(tenant))
		require.Error(t, register(tenant))
		n := 3 * (index + 1)
		require.EqualValues(t, n, count(&reg.CapabilityRecord{}, "plugin_id=?", spu.Plugin))
		require.EqualValues(t, n, count(&reg.CapabilityRegistration{}, "tenant_uuid=?", tenant))
		require.EqualValues(t, n, count(&reg.CapabilitySyncJob{}, "plugin_id=?", spu.Plugin))
		assertIAM()
		require.NoError(t, register(other))
		require.EqualValues(t, n, count(&reg.CapabilityRecord{}, "plugin_id=?", spu.Plugin))
		require.EqualValues(t, n, count(&reg.CapabilityRegistration{}, "tenant_uuid=?", other))
		assertIAM()
	}
	t.Logf("admission scoped to %d operations in 2 tenants, %d IAM permissions and 11 API keys", len(ops), expectedIAM)
	w := syncsvc.NewSyncWorker(syncsvc.SyncWorkerConfig{DB: db, TenantUUID: tenant})
	require.NoError(t, w.ProcessArtifact(ctx, root))
	assertIAM()
	total := count(&reg.CapabilityRecord{}, "plugin_id=?", spu.Plugin)
	permissions := count(&iam.Permission{}, "source=?", "plugin:"+spu.Plugin)
	keys := count(&iam.Permission{}, "source=? AND allow_api_key=?", "plugin:"+spu.Plugin, true)
	t.Logf("actual published %d IAM %d keys %d", total, permissions, keys)
	require.EqualValues(t, expectedIAM, permissions)
	require.EqualValues(t, expectedCapabilities, total)
	check := func() {
		t.Helper()
		require.EqualValues(t, expectedIAM, count(&iam.Permission{}, "source=? AND status=?", "plugin:"+spu.Plugin, iam.PermissionStatusActive))
		require.EqualValues(t, 11, count(&iam.Permission{}, "source=? AND allow_api_key=?", "plugin:"+spu.Plugin, true))
		require.Zero(t, count(&iam.RolePermission{}, "role_id IN (?)", db.Model(&iam.Role{}).Select("id").Where("tenant_uuid=?", tenant)))
		for _, op := range ops {
			module, res, action := op.IAM()
			require.EqualValues(t, 1, count(&iam.Permission{}, "module=? AND resource=? AND action=? AND source=? AND status=? AND allow_api_key=?", module, res, action, "plugin:"+spu.Plugin, iam.PermissionStatusActive, false))
		}
	}
	check()
	require.NoError(t, syncPluginManifestPermissions(ctx, db, manifest))
	check()
	assertIAM()
	t.Logf("re-sync kept %d active permissions, 11 explicit API keys, no new tenant role grants", expectedIAM)
	require.EqualValues(t, 11, keys)
	records := repo.NewCapabilityRecordRepository(db, nil)
	for _, op := range ops {
		r, err := records.GetByCapabilityID(ctx, op.ID)
		require.NoError(t, err)
		require.True(t, op.Matches(r))
		var regn reg.CapabilityRegistration
		require.NoError(t, db.Where("capability_id=? AND tenant_uuid=?", op.ID, tenant).Order("version DESC").Preload("Adapters").Take(&regn).Error)
		require.True(t, op.Registered(regn, tenant, time.Now()))
	}
}
