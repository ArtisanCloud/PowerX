package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/ArtisanCloud/PowerX/internal/server/ai/drivers/config"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/drivers/core"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/protocol"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
)

// buildTemplateRequest never merges arbitrary runtime fields, headers or URL overrides.
func buildTemplateRequest(ctx context.Context, mc *config.ModelConfig, operation string, payload any) (*http.Request, error) {
	invalid := dto.NewErrorWithCode(409, "AI_MODEL_CONFIGURATION_INVALID", "AI_MODEL_CONFIGURATION_INVALID", nil)
	if mc == nil || mc.Execution == nil || mc.Execution.Model != mc.Model || mc.Execution.Provider != mc.Provider || mc.Model == "" || mc.Endpoint == "" || mc.AzureDeployment != "" {
		return nil, invalid
	}
	tpl, ok := protocol.Lookup(mc.Execution.Policy.Protocol)
	if !ok || tpl.Operation != operation || mc.Execution.MaxRequestBytes <= 0 || mc.Execution.MaxRequestBytes > protocol.MaxRequestBytes {
		return nil, invalid
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, invalid
	}
	if int64(len(raw)) > mc.Execution.MaxRequestBytes {
		return nil, imageInputError("AI_INPUT_LIMIT_EXCEEDED", "request_bytes")
	}
	req, err := http.NewRequestWithContext(ctx, tpl.Method, joinEndpoint(mc.Endpoint, "/v1"+tpl.Path), bytes.NewReader(raw))
	if err != nil {
		return nil, invalid
	}
	req.Header.Set("Content-Type", tpl.ContentType)
	if key := strings.TrimSpace(mc.APIKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	} else if mc.Provider != "openai_compatible" {
		return nil, invalid
	}
	if mc.Organization != "" {
		req.Header.Set("OpenAI-Organization", mc.Organization)
	}
	return req, nil
}
func sendTemplateRequest(req *http.Request, mc *config.ModelConfig) (*http.Response, error) {
	res, err := templateHTTPClient(mc).Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		defer res.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		return nil, core.MediaHTTPError(res.StatusCode, res.Header, raw)
	}
	return res, nil
}
func readTemplateResponse(res *http.Response, maxBytes int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if err != nil {
		return nil, templateResponseError("AI_PROVIDER_RESPONSE_INVALID", res, "read_failed")
	}
	if int64(len(raw)) > maxBytes {
		return nil, templateResponseError("AI_OUTPUT_LIMIT_EXCEEDED", res, "response_too_large")
	}
	return raw, nil
}
