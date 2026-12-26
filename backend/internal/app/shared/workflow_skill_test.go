package shared

import (
	"context"
	"testing"

	skills "github.com/ArtisanCloud/PowerX/internal/service/skills"
	model "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	sm "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/skills"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/skills"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func workflowSkillDB(t *testing.T) *gorm.DB {
	t.Helper()
	before := model.PowerXSchema
	model.PowerXSchema = "main"
	t.Cleanup(func() { model.PowerXSchema = before })
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{DisableForeignKeyConstraintWhenMigrating: true})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	return db
}

func TestW1LegacyWorkflow(t *testing.T) {
	db := workflowSkillDB(t)
	require.NoError(t, db.AutoMigrate(&sm.SkillRegistryRecord{}, &sm.SkillExecutionTrace{}))
	ctx := context.Background()
	const key = "fixture.stock"
	_, err := repo.NewSkillRegistryRepository(db).UpsertPublished(ctx, &sm.SkillRegistryRecord{SkillID: key, Version: "1.0.0", Source: "plugin", BundleURI: "plugin://fixture", Checksum: "sha256:fixture", ManifestJSON: []byte(`{"name":"stock","description":"read"}`)}, "test", "test")
	require.NoError(t, err)
	// Retain the original constructor as a regression control only.
	legacy := skills.NewInvokeService(repo.NewSkillRegistryRepository(db), skills.NewAuditTraceService(repo.NewSkillExecutionTraceRepository(db), repo.NewSkillLifecycleAuditRepository(db)))
	_, err = legacy.Execute(ctx, skills.InvokeRequest{TenantUUID: uuid.NewString(), SkillID: key, TraceID: uuid.NewString(), Entrypoint: "runbook.default", Version: "1.0.0"}, nil, nil)
	require.ErrorIs(t, err, skills.ErrDefinitionContractUpgradeRequired)
	t.Log(err)
}
