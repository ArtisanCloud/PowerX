//go:build routing_acceptance && linux

package manager

import (
	"context"
	"testing"

	"github.com/ArtisanCloud/PowerX/internal/infra/plugin/manager/router"
	"github.com/ArtisanCloud/PowerX/internal/infra/plugin/manager/supervisor"
	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Use the normal installer, registry, HTTP mounts and supervisor. Database
// provisioning stays disabled, the two native fixtures own in-memory SQLite.
func NewRoutingAcceptanceManager(t *testing.T, credentials PluginRuntimeCredentialProvider, count TenantPluginInstanceChecker, revoke PostUninstallHook) plugin_mgr.Manager {
	t.Helper()
	base, _ := newCredentialInstallManager(t)
	opts := base.opts
	opts.CoreConfig.Server.Port = 8077
	opts.RuntimeCredential, opts.TenantInstanceCount, opts.PostUninstall = credentials, count, revoke
	opts.Supervisor = supervisor.New()
	opts.HTTP = router.NewDynamicRouter("/_p", gin.New())
	mgr := New(opts).(*managerImpl)
	mgr.databaseSectionBuilder = testDatabaseSection
	previous := CurrentPluginManager()
	ResetGlobalForTest(mgr)
	t.Cleanup(func() {
		ResetGlobalForTest(previous)
		require.NoError(t, mgr.Shutdown(context.Background()))
	})
	return mgr
}

func ExtractRoutingAcceptancePackage(t *testing.T, path string) string {
	t.Helper()
	dest := t.TempDir()
	require.NoError(t, extractRemotePackage(path, dest))
	return dest
}

func VerifyRoutingPackage(path, digest string) error {
	return verifySHA256(path, digest)
}
