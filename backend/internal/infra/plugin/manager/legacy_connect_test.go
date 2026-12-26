package manager

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestLegacyConnectRejectsUnverifiedBinding(t *testing.T) {
	require.Error(t, revokeLegacyConnect(nil, nil, false))
	for _, mutate := range []func(*databaseSection){
		func(s *databaseSection) { s.Managed = false },
		func(s *databaseSection) { s.Driver = "mysql" },
		func(s *databaseSection) { s.Schema = "public" },
		func(s *databaseSection) { s.User = makeLegacyPluginRoleName(s.PluginKey) },
		func(s *databaseSection) { s.DeploymentEnv = "prod" },
		func(s *databaseSection) { s.PluginUUID = "" },
		func(s *databaseSection) { s.BindingUUID = "other" },
	} {
		s, err := testDatabaseSection("com.powerx.plugins.example")
		require.NoError(t, err)
		mutate(s)
		require.Error(t, revokeLegacyConnect(nil, s, false))
	}
	long, err := testDatabaseSection(strings.Repeat("example", 10))
	require.NoError(t, err)
	require.NoError(t, revokeLegacyConnect(nil, long, false))
}

// Only the Unix socket owned by powerx-home pg-test, never an application DSN.
// All role, grant and schema changes roll back together.
func TestLegacyConnectPostgres(t *testing.T) {
	dsn := os.Getenv("POWERX_STORAGE_CONTROL_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable powerx-home pg-test instance")
	}
	cfg, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	require.Equal(t, "storage_control_test", cfg.User)
	require.Equal(t, "postgres", cfg.Database)
	require.True(t, filepath.IsAbs(cfg.Host) && strings.HasPrefix(filepath.Base(cfg.Host), "powerx-pg."))
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	s, err := testDatabaseSection("org.powerx.grant.fixture")
	require.NoError(t, err)
	legacy := makeLegacyPluginRoleName(s.PluginKey)
	exec := func(stmt string) {
		t.Helper()
		require.NoError(t, tx.Exec(stmt).Error)
	}
	has := func(role string) bool {
		t.Helper()
		var explicit bool
		require.NoError(t, tx.Raw(`SELECT EXISTS(
			SELECT FROM pg_database d, aclexplode(d.datacl) a
			WHERE d.datname=current_database() AND a.grantee=?::text::regrole
			AND a.privilege_type='CONNECT')`, role).Row().Scan(&explicit))
		return explicit
	}
	exec("CREATE ROLE " + legacy)
	exec("CREATE ROLE " + s.User)
	exec("CREATE SCHEMA " + s.Schema + " AUTHORIZATION " + s.User)
	exec("GRANT CONNECT ON DATABASE postgres TO " + legacy + ", " + s.User)
	require.NoError(t, revokeLegacyConnect(tx, s, false))
	require.True(t, has(legacy), "name alone does not establish the binding")
	exec("ALTER ROLE " + legacy + " SET search_path = " + quoteIdentifier("postgres", s.Schema))
	exec("GRANT CREATE ON DATABASE postgres TO " + legacy)
	require.NoError(t, revokeLegacyConnect(tx, s, false))
	require.True(t, has(legacy), "additional privileges need manual review")
	exec("REVOKE CREATE ON DATABASE postgres FROM " + legacy)
	exec("GRANT USAGE ON SCHEMA " + s.Schema + " TO " + legacy)
	require.NoError(t, revokeLegacyConnect(tx, s, false))
	require.True(t, has(legacy), "in-use object must protect the old grant")
	exec("REVOKE USAGE ON SCHEMA " + s.Schema + " FROM " + legacy)
	require.NoError(t, revokeLegacyConnect(tx, s, false))
	require.False(t, has(legacy))
	require.True(t, has(s.User))
	require.NoError(t, revokeLegacyConnect(tx, s, false))
	exec("ALTER ROLE " + legacy + " RESET search_path")
	exec("GRANT CONNECT ON DATABASE postgres TO " + legacy)
	require.NoError(t, revokeLegacyConnect(tx, s, true))
	require.False(t, has(legacy))
	require.True(t, has(s.User))
}
