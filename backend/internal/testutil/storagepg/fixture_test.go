package storagepg

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStoragePostgresFixtureScope(t *testing.T) {
	const job = "/data/runtime/home-build-1000/job.this"
	const tmp, out = job + "/tmp", job + "/output"
	const host = tmp + "/powerx-pg.test"
	const legacy = "/tmp/powerx-control-owned-example"
	require.True(t, ownedSocket(legacy, tmp, out, 1000))
	require.True(t, ownedServer(legacy, legacy+"/postgres", ""))
	require.True(t, ownedSocket(host, tmp, out, 1000))
	require.True(t, ownedServer(host, host+"/data", ""))
	for _, h := range []string{
		"localhost", "127.0.0.1", "/var/run/postgresql", "/tmp/powerx-pg.test",
		legacy + "/../postgres", tmp + "/other", tmp + "/../tmp/powerx-pg.test",
		"/data/runtime/home-build-1000/job.other/tmp/powerx-pg.test",
	} {
		require.False(t, ownedSocket(h, tmp, out, 1000), h)
	}
	require.False(t, ownedSocket(host, tmp, out, 1001))
	require.False(t, ownedSocket(host, tmp, "", 1000))
	require.False(t, ownedSocket(host, tmp, job+"/other", 1000))
	require.False(t, ownedServer(host, host+"/data", "127.0.0.1"))
	require.False(t, ownedServer(host, "/var/lib/postgresql/data", ""))
	require.False(t, ownedServer(legacy, "/var/lib/postgresql/data", ""))
}
