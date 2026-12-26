package writer

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	logcfg "github.com/ArtisanCloud/PowerX/pkg/utils/logger/config"
)

// Reuse the same bounded, asynchronous HTTP delivery as Loki, with an
// independent queue, retry budget, shutdown and acknowledgement protocol.
func NewOTLPWriter(cfg logcfg.OTLPConfig) *HTTPWriter {
	endpoint := strings.TrimRight(cfg.Endpoint, "/")
	if !strings.HasSuffix(endpoint, "/v1/logs") {
		endpoint += "/v1/logs"
	}
	service := strings.TrimSpace(cfg.ServiceName)
	if service == "" {
		service = "powerx-backend"
	}
	settings := deliverySettings(nil)
	w := &HTTPWriter{url: endpoint, otlpService: service, client: &http.Client{Timeout: settings.requestTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, retryCount: 3}
	w.delivery = newLokiDelivery(w, settings)
	return w
}

func otlpPayload(service string, batch []lokiEntry) ([]byte, error) {
	records := make([]map[string]any, 0, len(batch))
	for _, entry := range batch {
		var fields struct {
			Level string `json:"level"`
		}
		_ = json.Unmarshal(entry.body, &fields)
		records = append(records, map[string]any{"timeUnixNano": entry.timestamp, "severityText": strings.ToUpper(fields.Level), "body": map[string]string{"stringValue": strings.TrimSpace(string(entry.body))}})
	}
	attr := map[string]any{"key": "service.name", "value": map[string]string{"stringValue": service}}
	group := map[string]any{"resource": map[string]any{"attributes": []any{attr}}, "scopeLogs": []any{map[string]any{"logRecords": records}}}
	return json.Marshal(map[string]any{"resourceLogs": []any{group}})
}

// Partial success is terminal: retrying the batch would duplicate accepted records.
func otlpAck(r io.Reader) error {
	var result struct {
		Partial *struct {
			Rejected json.Number `json:"rejectedLogRecords"`
		} `json:"partialSuccess"`
	}
	raw, err := io.ReadAll(io.LimitReader(r, 65537))
	if err != nil || len(raw) > 65536 || json.Unmarshal(raw, &result) != nil || strings.TrimSpace(string(raw)) == "null" {
		return errors.New("invalid_otlp_ack")
	}
	if result.Partial != nil && result.Partial.Rejected != "" && result.Partial.Rejected != "0" {
		return errors.New("otlp_partial_rejection")
	}
	return nil
}
