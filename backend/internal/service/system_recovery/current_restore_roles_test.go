package system_recovery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// Use a non-existent database name and an unconditional stop before any DDL.
// The target catalog lookup runs against the disposable cluster.
func TestCurrentRoleCheckBeforeDrop(t *testing.T) {
	dsn := os.Getenv("POWERX_STORAGE_CONTROL_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable powerx-home pg-test instance")
	}
	cfg, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	require.Equal(t, "storage_control_test", cfg.User)
	require.Equal(t, "postgres", cfg.Database)
	require.True(t, filepath.IsAbs(cfg.Host) && strings.HasPrefix(filepath.Base(cfg.Host), "powerx-pg."))
	dsn += " dbname=never_replace_role_test"
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	tool := filepath.Join(dir, "pg_restore")
	stopped := errors.New("test gate before DDL")
	called := false
	gate := func() error { called = true; return stopped }
	ctx := context.Background()
	require.NoError(t, os.WriteFile(tool, []byte("#!/bin/sh\necho 'ALTER TABLE x OWNER TO missing_plugin;'\n"), 0700))
	require.ErrorContains(t, replaceCurrentDatabase(ctx, dsn, "fixture.dump", gate), "missing_plugin")
	require.False(t, called)
	require.NoError(t, os.WriteFile(tool, []byte("#!/bin/sh\necho 'ALTER TABLE x OWNER TO storage_control_test;'\n"), 0700))
	require.ErrorIs(t, replaceCurrentDatabase(ctx, dsn, "fixture.dump", gate), stopped)
	require.True(t, called)
}
