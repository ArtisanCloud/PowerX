package ai

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	am "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	agent "github.com/ArtisanCloud/PowerX/internal/service/agent"
	"github.com/ArtisanCloud/PowerX/pkg/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

func TestOnlineTextGatewayReturnsExactKeysAndRejectsRetiredSelectors(t *testing.T) {
	for _, provider := range []string{"openai", "openai_compatible"} {
		t.Run(provider, func(t *testing.T) { checkOnlineGateway(t, provider) })
	}
}

func checkOnlineGateway(t *testing.T, provider string) {
	t.Helper()
	f := newMediaFixture(t)
	const id = "openai/gpt-4.1-mini"
	key := provider + "/" + id
	const otherID = "Vendor/Ab:C/Release"
	var list, calls atomic.Int32
	var retired atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer fixture", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/gateway/v1/models" {
			list.Add(1)
			if retired.Load() {
				fmt.Fprint(w, `{"data":[]}`)
				return
			}
			fmt.Fprint(w, `{"data":[{"id":"openai/gpt-4.1-mini"},{"id":"Vendor/Ab:C/Release","output_modalities":["text"]},{"id":"Vendor/ab:C/Release","output_modalities":["text"]},{"id":"video-only","output_modalities":["video"]},{"id":"gpt-image-2","output_modalities":["text"]},{"id":"unconfirmed"},{"id":"*"}]}`)
			return
		}
		calls.Add(1)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/gateway/v1/chat/completions", r.URL.Path)
		var body map[string]any
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&body)) {
			return
		}
		assert.Equal(t, id, body["model"])
		if body["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"stream\"}}]}\n\ndata: [DONE]\n\n")
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"reply"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(srv.Close)
	tenant := mediaTestTenant
	ai := f.s.ai
	require.NoError(t, ai.settings.SaveCredentialOnly(f.ctx, "dev", &tenant, &am.AIProviderCredential{
		Name: utils.Slug("dev-" + provider), Provider: provider, Data: datatypes.JSONMap{"base_url": srv.URL + "/gateway/v1", "api_key": "fixture"},
	}))
	require.NoError(t, ai.settings.UpsertTenantProviderHealth(f.ctx, tenant, "dev", "llm", provider, "healthy", ""))
	for _, model := range []string{id, "gpt-4.1-mini", "video-only"} {
		require.NoError(t, f.db.Create(&am.AIModelProfile{Env: "dev", TenantUUID: &tenant, Modality: "llm", Provider: provider, Model: model}).Error)
	}
	settings := invokeSettingsCatalog(t, f, MediaCatalogCapability, map[string]any{
		"operation": settingsModelsOperation, "modality": "llm", "provider": provider,
	})["result"].(SettingsModelCatalog)
	candidates := map[string]string{}
	for _, candidate := range settings.Items {
		candidates[candidate.Model] = candidate.ModelKey
	}
	require.Equal(t, key, candidates[id])
	require.NotContains(t, candidates, "gpt-4.1-mini")
	require.Contains(t, candidates, "unconfirmed", "the settings picker lists untyped online candidates")
	items, err := ai.ListLLMModels(f.ctx, "dev", tenant, provider)
	require.NoError(t, err)
	ids := []string{}
	for _, item := range items {
		ids = append(ids, item.Model)
		require.Equal(t, provider+"/"+item.Model, item.ModelKey)
		require.NotEmpty(t, item.Label)
		require.True(t, item.Configured)
		require.Equal(t, item.Model == id, item.ProfileConfigured)
	}
	require.ElementsMatch(t, []string{id, otherID, "Vendor/ab:C/Release", "gpt-image-2"}, ids)
	require.EqualValues(t, 1, list.Load())
	in := []ContentItem{{Type: "text", Content: "fixture"}}
	for _, suffix := range []string{"gpt-4.1-mini", "unconfirmed", "video-only", "*", "vendor/ab:c/release"} {
		invalid := provider + "/" + suffix
		_, err = ai.LLMInvoke(f.ctx, "dev", tenant, invalid, in, nil)
		require.Error(t, err, invalid)
	}
	require.Zero(t, calls.Load())
	reply, err := ai.LLMInvoke(f.ctx, "dev", tenant, key, in, nil)
	require.NoError(t, err)
	require.Equal(t, "reply", reply.Text)
	stream, err := ai.LLMStream(f.ctx, "dev", tenant, key, in, nil, func(string) {})
	require.NoError(t, err)
	require.Equal(t, "stream", stream)
	require.EqualValues(t, 2, calls.Load())
	require.EqualValues(t, 1, list.Load(), "no online request per invocation")
	retired.Store(true)
	_, err = ai.settings.SyncOnlineModels(f.ctx, tenant, agent.OnlineModelSyncRequest{Action: "refresh", Provider: provider, Env: "dev", Modality: "llm"})
	require.NoError(t, err)
	items, err = ai.ListLLMModels(f.ctx, "dev", tenant, provider)
	require.NoError(t, err)
	require.Empty(t, items, "an empty upstream list is authoritative")
	_, err = ai.LLMInvoke(f.ctx, "dev", tenant, key, in, nil)
	require.Error(t, err)
	_, err = ai.LLMStream(f.ctx, "dev", tenant, key, in, nil, func(string) {})
	require.Error(t, err)
	require.EqualValues(t, 2, calls.Load())
	profile, err := ai.settings.GetProfile(f.ctx, "dev", &tenant, "llm", provider, id)
	require.NoError(t, err)
	require.NotNil(t, profile, "retirement must not erase the configured profile")
}
