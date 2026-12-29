package storagepg

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStoragePostgresFixtureScope(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0700))
	uid := os.Getuid()
	job := root + "/job.this"
	cwd := job + "/src/backend/internal/service/storage_governance"
	tmp, out := job+"/tmp", job+"/output"
	host := tmp + "/powerx-pg.test"
	const legacy = "/tmp/powerx-control-owned-example"
	require.True(t, ownedSocket(legacy, tmp, out, cwd, uid))
	require.True(t, ownedServer(legacy, legacy+"/postgres", ""))
	require.True(t, ownedSocket(host, tmp, out, cwd, uid))
	require.True(t, ownedServer(host, host+"/data", ""))
	for _, h := range []string{
		"localhost", "127.0.0.1", "/var/run/postgresql", "/tmp/powerx-pg.test",
		legacy + "/../postgres", tmp + "/other", tmp + "/../tmp/powerx-pg.test",
		root + "/job.other/tmp/powerx-pg.test", tmp + "/powerx-pg.",
	} {
		require.False(t, ownedSocket(h, tmp, out, cwd, uid), h)
	}
	require.False(t, ownedSocket(host, tmp, out, cwd, uid+1))
	require.False(t, ownedSocket(host, tmp, "", cwd, uid))
	require.False(t, ownedSocket(host, tmp, job+"/other", cwd, uid))
	require.False(t, ownedSocket(host, tmp, out, job+"/src/backend-other", uid))
	require.False(t, ownedSocket(host, tmp, out, root+"/job.other/src/backend", uid))
	require.False(t, ownedSocket(host, tmp, out, cwd+"/../other", uid))
	require.NoError(t, os.Chmod(root, 0755))
	require.False(t, ownedSocket(host, tmp, out, cwd, uid))
	require.False(t, ownedServer(host, host+"/data", "127.0.0.1"))
	require.False(t, ownedServer(host, "/var/lib/postgresql/data", ""))
	require.False(t, ownedServer(legacy, "/var/lib/postgresql/data", ""))
}
