package main

import (
	"context"
	"errors"
	"testing"

	"github.com/ArtisanCloud/PowerX/config"
	"github.com/ArtisanCloud/PowerX/internal/server/agent/persistence"
	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	"github.com/ArtisanCloud/PowerX/pkg/corex/db/database"
	coremodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestRoutingMigrationScopeGuards(t *testing.T) {
	other := routingMigrationOptions{approvals: -1}
	require.NoError(t, other.validate("migrate", ""))
	require.NoError(t, other.validate("migrate", "storage-governance"))
	require.Error(t, other.validate("seed", "storage-governance"))
	require.Error(t, other.validate("migrate", "unregistered"))
	require.Error(t, other.validate("migrate", agentRoutingScope))
	o := routingMigrationOptions{database: "fixture", schema: coremodel.PowerXSchema, approvals: 0, rollbackOnly: true}
	require.NoError(t, o.validate("migrate", agentRoutingScope))
	for _, command := range []string{"refresh", "seed", "status"} {
		require.Error(t, o.validate(command, agentRoutingScope))
	}
	require.Error(t, o.validate("migrate", ""))
	require.Error(t, o.validate("migrate", "storage-governance"))
	for _, change := range []func(*routingMigrationOptions){
		func(o *routingMigrationOptions) { o.schema = "wrong" },
		func(o *routingMigrationOptions) { o.database = "" },
		func(o *routingMigrationOptions) { o.approvals = -1 },
		func(o *routingMigrationOptions) { o.commit = true },
		func(o *routingMigrationOptions) { o.rollbackOnly = false },
	} {
		bad := o
		change(&bad)
		require.Error(t, bad.validate("migrate", agentRoutingScope))
	}
	for _, env := range []string{"", "staging", "prod"} {
		cfg := &config.Config{Deployment: config.DeploymentConfig{Env: env}}
		require.ErrorContains(t, runRoutingMigration(context.Background(), nil, cfg, o), "dev/test")
	}
	o.commit, o.rollbackOnly = true, false
	require.NoError(t, o.validate("migrate", agentRoutingScope))
	cfg := &config.Config{Deployment: config.DeploymentConfig{Env: "dev"}}
	require.ErrorContains(t, runRoutingMigration(context.Background(), nil, cfg, o), "PostgreSQL")
	require.Error(t, MigrateDatabaseScope(context.Background(), nil, cfg, agentRoutingScope))
}

func TestRoutingMigrationAddsOnlyScopedModelsAndPreservesApprovals(t *testing.T) {
	previous := coremodel.PowerXSchema
	coremodel.PowerXSchema = "main"
	t.Cleanup(func() { coremodel.PowerXSchema = previous })
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.ErrorIs(t, database.MigrateAgentRoutingTables(db), gorm.ErrInvalidTransaction)
	require.ErrorIs(t, persistence.MigrateRoutingApprovalFields(db), gorm.ErrInvalidTransaction)
	apply := func(tx *gorm.DB) error {
		if err := database.MigrateAgentRoutingTables(tx); err != nil {
			return err
		}
		return persistence.MigrateRoutingApprovalFields(tx)
	}
	require.Error(t, db.Transaction(apply))
	for _, m := range database.AgentRoutingModels() {
		require.False(t, db.Migrator().HasTable(m))
	}
	require.NoError(t, db.Exec("CREATE TABLE agent_capability_approvals(id INTEGER PRIMARY KEY, status TEXT, evidence_ref TEXT)").Error)
	require.NoError(t, db.Exec("INSERT INTO agent_capability_approvals VALUES (1,'approved','legacy')").Error)
	rollback := errors.New("rehearsal")
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, apply(tx))
		require.NoError(t, apply(tx))
		return rollback
	}), rollback)
	var n int64
	require.NoError(t, db.Raw("SELECT count(*) FROM pragma_table_info('agent_capability_approvals')").Scan(&n).Error)
	require.EqualValues(t, 3, n)
	for i := 0; i < 2; i++ {
		require.NoError(t, db.Transaction(apply))
		require.NoError(t, db.Raw("SELECT count(*) FROM pragma_table_info('agent_capability_approvals')").Scan(&n).Error)
		require.EqualValues(t, 6, n)
		require.NoError(t, db.Raw(`SELECT count(*) FROM agent_capability_approvals WHERE id=1
			AND status='approved' AND evidence_ref='legacy' AND task_digest='' AND expires_at IS NULL AND consumed_at IS NULL`).Scan(&n).Error)
		require.EqualValues(t, 1, n)
		for _, field := range []string{"ExpiresAt", "ConsumedAt"} {
			require.True(t, db.Migrator().HasIndex(&agentmodel.AgentCapabilityApproval{}, field))
		}
		require.Len(t, database.AgentRoutingModels(), 7)
		for _, m := range database.AgentRoutingModels() {
			require.True(t, db.Migrator().HasTable(m))
		}
		require.NoError(t, db.Raw("SELECT count(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'").Scan(&n).Error)
		require.EqualValues(t, 8, n)
	}
}
