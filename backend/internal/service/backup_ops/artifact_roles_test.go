package backup_ops

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	modelops "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/ops"
	"github.com/stretchr/testify/require"
)

func TestBackupRoleManifest(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	path := filepath.Join(dir, "job.dump")
	require.NoError(t, os.WriteFile(path, []byte("archive"), 0600))
	tool := filepath.Join(dir, "pg_restore")
	require.NoError(t, os.WriteFile(tool, []byte(`#!/bin/sh
case "$*" in
  *--schema-only*--create*) echo 'GRANT CONNECT ON DATABASE p TO old_role; ALTER TABLE x OWNER TO plugin_role;' ;;
  *) exit 1 ;;
esac
`), 0700))
	job := &modelops.BackupJob{}
	job.ID = 42
	row := &modelops.BackupArtifact{JobID: job.ID, Checksum: "abc"}
	dsn := "postgres://test:omit_me@localhost/p"
	require.NoError(t, writeArtifactSidecars(context.Background(), path, dsn, job, row))
	raw, err := os.ReadFile(path + ".json")
	require.NoError(t, err)
	require.NotContains(t, string(raw), "omit_me")
	var manifest artifactManifest
	require.NoError(t, json.Unmarshal(raw, &manifest))
	require.Equal(t, []string{"old_role", "plugin_role"}, manifest.Roles)
	require.NoError(t, removeArtifactFiles(path, row))
	require.NoFileExists(t, path+".json")
	require.NoFileExists(t, path+".sha256")
	require.NoError(t, os.Remove(tool))
	require.NoError(t, os.WriteFile(path, []byte("archive"), 0600))
	require.ErrorIs(t, writeArtifactSidecars(context.Background(), path, dsn, job, row), errRoleInventoryIncomplete)
	raw, err = os.ReadFile(path + ".json")
	require.NoError(t, err)
	require.Contains(t, string(raw), `"role_inventory_incomplete": true`)
	require.NotContains(t, string(raw), "required_roles")
	require.NoError(t, removeArtifactFiles(path, row))
}
