package config

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestResolveDrivers(t *testing.T) {
	legacy := LogConfig{Console: true, File: FileConfig{Enable: true}}
	require.NoError(t, legacy.ResolveDrivers())
	require.True(t, legacy.File.Enable)
	legacy.Drivers = []string{"journald", "loki", "otlp"}
	legacy.OTLP.Endpoint = "http://localhost:4318"
	legacy.Loki.Endpoint = "http://localhost:3100"
	require.NoError(t, legacy.ResolveDrivers())
	require.True(t, legacy.Console)
	require.True(t, legacy.Loki.Enable)
	require.False(t, legacy.File.Enable)
	legacy.Drivers = []string{"file"}
	require.NoError(t, legacy.ResolveDrivers())
	require.True(t, legacy.File.Enable)
	require.False(t, legacy.Console)
	require.False(t, legacy.Loki.Enable)
	for _, names := range [][]string{{}, {"stdout", "journald"}, {"file", "file"}, {"unknown"}, {"otlp"}, {"loki"}} {
		c := LogConfig{Drivers: names}
		require.Error(t, c.ResolveDrivers())
	}
}
