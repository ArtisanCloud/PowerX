package logger

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	logcfg "github.com/ArtisanCloud/PowerX/pkg/utils/logger/config"
	"github.com/stretchr/testify/require"
)

func TestCombinedDriversIsolateOutputs(t *testing.T) {
	var loki, otlp atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/logs":
			otlp.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{}"))
		case "/loki/api/v1/push":
			loki.Add(1)
			w.WriteHeader(204)
		default:
			t.Error("unexpected request")
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	info := filepath.Join(t.TempDir(), "info.log")
	cfg := logcfg.LogConfig{Level: "info", Drivers: []string{"loki", "otlp"}, File: logcfg.FileConfig{Enable: true, InfoFilePath: info}, Loki: logcfg.LokiConfig{Endpoint: server.URL}, OTLP: logcfg.OTLPConfig{Endpoint: server.URL}}
	require.NoError(t, cfg.ResolveDrivers())
	log := NewLogger(&cfg)
	log.Info(context.Background(), "fixture")
	require.NoError(t, log.Close())
	require.NoFileExists(t, info)
	require.EqualValues(t, 1, loki.Load())
	require.EqualValues(t, 1, otlp.Load())
}
