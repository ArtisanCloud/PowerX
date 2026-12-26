package ai

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/catalog"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/protocol"
	"github.com/ArtisanCloud/PowerX/internal/service/agent"
	cap "github.com/ArtisanCloud/PowerX/internal/service/capability_registry"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/stretchr/testify/require"
)

// Exercises both typed catalog calls for a provider without static image models.
// The optional export is consumed by scripts/qa/ai-media/check.py in a temporary directory.
func TestMediaBindingCatalogContract(t *testing.T) {
	f := newMediaFixture(t)
	ctx, gateway, _ := referenceServiceKey(t, f)
	const provider = "openai_compatible"
	invoke := func(providers bool) map[string]any {
		body := map[string]any{"operation": "list_models", "provider": provider, "capability": catalog.ImageGeneration}
		id := MediaCatalogCapability
		if providers {
			id = "com.corex.ai.catalog.providers.read"
			delete(body, "provider")
			body["operation"] = "list_providers"
		}
		result, err := gateway.Invoke(ctx, cap.InvocationInput{CapabilityID: id, TenantUUID: mediaTestTenant, PreferredProtocol: "core_internal", Payload: map[string]any{"body": body}})
		require.NoError(t, err)
		require.False(t, result.FallbackUsed)
		return result.Result["result"].(map[string]any)
	}
	bindings := map[string]int{}
	for i, edit := range []string{protocol.EditJSON, protocol.EditMultipart} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.URL.Path != "/v1/models" {
				t.Errorf("unexpected upstream request %s %s", r.Method, r.URL)
				w.WriteHeader(400)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"id": protocolTestModel}}})
		}))
		t.Cleanup(srv.Close)
		d := agent.ConnectionDraft{Provider: provider, BaseURL: srv.URL, Primary: i == 0, Policy: protocol.DefaultConnection(edit)}
		d.Policy.MaxImages = 2 + i
		_, in := fixtureConnection(t, f, d, "image")
		in.Policy = fixturePolicy(edit)
		in.Defaults = map[string]any{"quality": "high", "format": "png"}
		b, err := f.s.ai.settings.SaveBinding(f.ctx, mediaTestTenant, "dev", in)
		require.NoError(t, err)
		bindings[b.ModelKey] = 2 + i
	}
	providers, models := invoke(true), invoke(false)
	require.Contains(t, providers["providers"], map[string]any{"provider": provider, "label": "OpenAI Compatible"})
	items := models["items"].([]MediaModelItem)
	require.Len(t, items, 2)
	for _, item := range items {
		require.Contains(t, bindings, item.ModelKey)
		require.True(t, item.Discovered && item.Available && item.Configured, item.ReasonCode)
		op := item.Operations[catalog.ImageGeneration]
		require.Equal(t, bindings[item.ModelKey], op.MaxImages)
		require.Equal(t, "high", op.Defaults["quality"])
		delete(bindings, item.ModelKey)
	}
	require.Empty(t, bindings)
	doc, err := openapi3.NewLoader().LoadFromFile("../../../../docs/contracts/ai-media-v2.openapi.yaml")
	require.NoError(t, err)
	raw, err := json.Marshal(models)
	require.NoError(t, err)
	var response map[string]any
	require.NoError(t, json.Unmarshal(raw, &response))
	schema := doc.Components.Schemas["MediaCatalog"].Value
	require.NoError(t, schema.VisitJSON(response))
	item := response["items"].([]any)[0].(map[string]any)
	op := item["operations"].(map[string]any)[catalog.ImageGeneration].(map[string]any)
	require.Equal(t, false, op["requires_image"])
	require.Equal(t, map[string]any{}, op["verified"])
	require.NotEmpty(t, op["input_formats"])
	require.NotContains(t, op, "edit_protocol")
	require.NotContains(t, item, "connection_uuid")
	op["requires_image"] = true
	op["verified"] = map[string]any{"multi_reference": true, "image_edit": false}
	require.NoError(t, schema.VisitJSON(response))
	op["verified"] = map[string]any{"image_edit": "yes"}
	require.Error(t, schema.VisitJSON(response))
	delete(op, "verified")
	op["input_formats"] = []any{"svg"}
	require.Error(t, schema.VisitJSON(response))
	if dir := os.Getenv("POWERX_TEST_MEDIA_CATALOG_DIR"); dir != "" {
		for name, value := range map[string]any{"providers.json": providers, "models.json": models} {
			raw, err := json.Marshal(value)
			require.NoError(t, err)
			file, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			require.NoError(t, err)
			_, err = file.Write(raw)
			require.NoError(t, file.Close())
			require.NoError(t, err)
		}
	}
}
