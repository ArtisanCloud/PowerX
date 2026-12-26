package writer

import (
	"encoding/json"
	logcfg "github.com/ArtisanCloud/PowerX/pkg/utils/logger/config"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOTLPDelivery(t *testing.T) {
	received := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/logs" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("incorrect request")
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		received <- body
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	}))
	defer server.Close()
	writer := NewOTLPWriter(logcfg.OTLPConfig{Endpoint: server.URL, ServiceName: "fixture"})
	_, err := writer.Write([]byte(`{"msg":"test","level":"info"}`))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	require.EqualValues(t, 1, writer.Stats().Delivered)
	b, _ := json.Marshal(<-received)
	for _, part := range []string{"resourceLogs", "logRecords", "fixture", "INFO", "timeUnixNano"} {
		require.Contains(t, string(b), part)
	}
	require.Error(t, otlpAck(strings.NewReader(`{"partialSuccess":{"rejectedLogRecords":"1"}}`)))
	require.NoError(t, otlpAck(strings.NewReader(`{"partialSuccess":{"rejectedLogRecords":"0"}}`)))
}
