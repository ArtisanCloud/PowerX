package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLogDriverSelectionAfterEnvironment(t *testing.T) {
	t.Setenv("POWERX_AUTH_JWT_SECRET", randomTestJWTSecret(t))
	t.Setenv("CORE_X_LOG_FILE_ENABLE", "true")
	path := filepath.Join(t.TempDir(), "drivers.yaml")
	require.NoError(t, os.WriteFile(path, []byte("deployment: {env: test}\nlog:\n  drivers: [journald, loki]\n  loki:\n    endpoint: http://127.0.0.1:3100\n  invocation_audit: full\n"), 0600))
	cfg, err := Load(path)
	require.NoError(t, err)
	require.False(t, cfg.LogConfig.File.Enable)
	require.True(t, cfg.LogConfig.Console)
	require.True(t, cfg.LogConfig.Loki.Enable)
	require.Equal(t, "full", cfg.LogConfig.InvocationAudit)
	require.NoError(t, os.WriteFile(path, []byte("deployment: {env: test}\nlog:\n  drivers: [journald, stdout]\n"), 0600))
	_, err = Load(path)
	require.ErrorContains(t, err, "journald")
}
