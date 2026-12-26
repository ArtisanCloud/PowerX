package ai

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/catalog"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/protocol"
	"github.com/ArtisanCloud/PowerX/internal/service/agent"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProtocolBoundChatAndResponses(t *testing.T) {
	f := newMediaFixture(t)
	var counts [2]atomic.Int64
	var keys []string
	for i, template := range []string{protocol.Chat, protocol.Responses} {
		key := fmt.Sprintf("fixture-%d", i)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "Bearer "+key, r.Header.Get("Authorization"))
			if r.Method == "GET" && r.URL.Path == "/gateway/v1/models" {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"id": protocolTestModel}}})
				return
			}
			counts[i].Add(1)
			assert.Equal(t, []string{"/gateway/v1/chat/completions", "/gateway/v1/responses"}[i], r.URL.Path)
			var wire map[string]any
			if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&wire)) {
				w.WriteHeader(400)
				return
			}
			assert.Equal(t, protocolTestModel, wire["model"])
			assert.EqualValues(t, 0, wire["temperature"])
			assert.EqualValues(t, 128, wire[[]string{"max_tokens", "max_output_tokens"}[i]])
			assert.NotContains(t, wire, "api_path")
			assert.NotContains(t, wire, []string{"input", "messages"}[i])
			params, _ := json.Marshal(wire)
			if wire["stream"] == true {
				w.Header().Set("Content-Type", "text/event-stream")
				if i == 0 {
					fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"stream\"}}]}\n\ndata: [DONE]\n\n")
				} else {
					fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"stream\"}\n\n")
					if !strings.Contains(string(params), "interrupt") {
						fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
					}
				}
				return
			}
			if strings.Contains(string(params), "data:image") {
				assert.Contains(t, string(params), []string{"image_url", "input_image"}[i])
				assert.Contains(t, string(params), "json_object")
			} else {
				assert.Contains(t, string(params), "json_schema")
				assert.Contains(t, string(params), "powerx_response")
			}
			if i == 0 {
				fmt.Fprint(w, `{"choices":[{"message":{"content":"reply"},"finish_reason":"stop"}]}`)
			} else {
				fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"reply"}]}]}`)
			}
		}))
		t.Cleanup(srv.Close)
		_, in := fixtureConnection(t, f, agent.ConnectionDraft{Provider: "openai", Primary: i == 0, BaseURL: srv.URL + "/gateway/v1/", APIKey: key, Policy: protocol.DefaultConnection(template)}, "llm")
		in.Policy = protocol.Policy{Protocol: template}
		in.Defaults = map[string]any{"temperature": 0, "max_tokens": 128}
		b, err := f.s.ai.settings.SaveBinding(f.ctx, mediaTestTenant, "dev", in)
		require.NoError(t, err)
		keys = append(keys, b.ModelKey)
		in.Modality = "vlm"
		_, err = f.s.ai.settings.SaveBinding(f.ctx, mediaTestTenant, "dev", in)
		require.NoError(t, err)
	}
	candidates := invokeSettingsCatalog(t, f, MediaCatalogCapability, map[string]any{"operation": settingsModelsOperation, "modality": "llm", "provider": "openai"})["result"].(SettingsModelCatalog)
	require.Len(t, candidates.Items, 2)
	for _, m := range candidates.Items {
		require.Equal(t, m.ModelKey, "openai/"+m.Model)
		require.Contains(t, keys, m.ModelKey)
	}
	items, err := f.s.ai.ListLLMModels(f.ctx, "dev", mediaTestTenant, "openai")
	require.NoError(t, err)
	var returned []string
	for _, m := range items {
		if m.Model == protocolTestModel && m.Configured {
			returned = append(returned, m.ModelKey)
		}
	}
	require.ElementsMatch(t, keys, returned)
	inputs := fixtureImageInputs(f)[:1]
	_, err = f.s.ai.LLMInvoke(f.ctx, "dev", mediaTestTenant, "openai/"+protocolTestModel, inputs, nil)
	requireMediaCode(t, err, "AI_MODEL_CONNECTION_AMBIGUOUS")
	for i, key := range keys {
		for _, field := range []string{"headers", "endpoint", "base_url", "api_path", "api_key", "model", "protocol"} {
			_, err = f.s.ai.LLMInvoke(f.ctx, "dev", mediaTestTenant, key, inputs, map[string]any{field: "override"})
			requireMediaCode(t, err, "AI_PARAMETER_INVALID")
		}
		out, err := f.s.ai.LLMInvoke(f.ctx, "dev", mediaTestTenant, key, inputs, map[string]any{"response_schema": map[string]any{"type": "object"}})
		require.NoError(t, err)
		require.Equal(t, "reply", out.Text)
		var stream strings.Builder
		answer, err := f.s.ai.LLMStream(f.ctx, "dev", mediaTestTenant, key, inputs, nil, func(delta string) { stream.WriteString(delta) })
		require.NoError(t, err)
		require.Equal(t, "stream", answer)
		require.Equal(t, answer, stream.String())
		vision, err := f.s.ai.VLMInvoke(f.ctx, "dev", mediaTestTenant, key, fixtureImageInputs(f), map[string]any{"json_mode": true})
		require.NoError(t, err)
		require.Equal(t, "reply", vision["text"])
		require.EqualValues(t, 3, counts[i].Load())
	}
	_, err = f.s.ai.LLMStream(f.ctx, "dev", mediaTestTenant, keys[1], []ContentItem{{Type: "text", Content: "interrupt"}}, nil, func(string) {})
	require.Error(t, err)
	require.EqualValues(t, 4, counts[1].Load(), "never resubmit a dropped stream")
	require.EqualValues(t, 3, counts[0].Load(), "no fallback to a different connection")
}

func TestProtocolBoundSpeechTask(t *testing.T) {
	f := newMediaFixture(t)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/v1/models" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"id": protocolTestModel}}})
			return
		}
		calls.Add(1)
		assert.Equal(t, "/v1/audio/speech", r.URL.Path)
		var wreq map[string]any
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&wreq))
		assert.Equal(t, map[string]any{"model": protocolTestModel, "voice": "artist", "input": "speak", "speed": 1.2, "response_format": "wav"}, wreq)
		w.Header().Set("Content-Type", "audio/wav")
		w.Header().Set("X-Request-Id", "speech-trace")
		_, _ = w.Write(f.voice)
	}))
	t.Cleanup(srv.Close)
	_, in := fixtureConnection(t, f, agent.ConnectionDraft{Provider: "openai", BaseURL: srv.URL, APIKey: "fixture", Policy: protocol.DefaultConnection("Speech")}, "audio_tts")
	in.Policy = protocol.Policy{Protocol: protocol.Speech}
	_, err := f.s.ai.settings.CheckBinding(f.ctx, mediaTestTenant, "dev", in)
	require.Error(t, err)
	in.Defaults = map[string]any{"voice": "artist", "format": "wav"}
	b, err := f.s.ai.settings.SaveBinding(f.ctx, mediaTestTenant, "dev", in)
	require.NoError(t, err)
	request := MediaSubmitInput{ModelKey: b.ModelKey, Capability: catalog.SpeechSynthesis, Inputs: []ContentItem{{Type: "text", Content: "speak"}}, Params: map[string]any{"speed": 5}, IdempotencyKey: uuid.NewString()}
	_, err = f.s.Submit(f.ctx, request)
	requireMediaCode(t, err, "AI_PARAMETER_INVALID")
	request.Params["speed"] = 1.2
	task, err := f.s.Submit(f.ctx, request)
	require.NoError(t, err)
	f.consume(t, f.s)
	done, err := f.s.Get(f.ctx, task.TaskUUID)
	require.NoError(t, err)
	require.Equal(t, "succeeded", done.Status, done.ErrorCode)
	require.Len(t, done.Assets, 1)
	require.Equal(t, "audio", done.Assets[0].Type)
	require.Equal(t, "speech-trace", done.ProviderTraceID)
	require.Equal(t, 200, done.ProviderStatus)
	require.EqualValues(t, 1, calls.Load())
}

func TestManagedConnectionBlocksUndeclaredLegacyOperations(t *testing.T) {
	f := newMediaFixture(t)
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/models" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"id": protocolTestModel}}})
			return
		}
		posts.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" {
			t.Error("undeclared protocol reached gateway")
			w.WriteHeader(400)
			return
		}
		fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}]}`)
	}))
	t.Cleanup(srv.Close)
	policy := protocol.DefaultConnection("Responses only")
	policy.Allowed = []string{protocol.Responses}
	_, in := fixtureConnection(t, f, agent.ConnectionDraft{Provider: "openai", Primary: true, APIKey: "fixture-only", Policy: policy, BaseURL: srv.URL}, "llm")
	base := []LLMModelItem{{Provider: in.Provider, Model: in.Model, Configured: true}}
	items, err := f.s.ai.textBindings(f.ctx, mediaTestTenant, "dev", in.Provider, base)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.False(t, items[0].Configured)
	inputs := fixtureImageInputs(f)[:1]
	key := "openai/" + protocolTestModel
	_, err = f.s.ai.LLMInvoke(f.ctx, "dev", mediaTestTenant, key, inputs, nil)
	requireMediaCode(t, err, "AI_PROTOCOL_NOT_ALLOWED")
	_, err = f.s.ai.LLMStream(f.ctx, "dev", mediaTestTenant, key, inputs, nil, func(string) {})
	requireMediaCode(t, err, "AI_PROTOCOL_NOT_ALLOWED")
	_, _, err = f.s.ai.mediaConfig(f.ctx, "dev", mediaTestTenant, &catalog.MediaModel{Provider: in.Provider, Model: catalog.ModelManifest{ID: in.Model, Operations: map[string]catalog.MediaOperation{catalog.SpeechSynthesis: {Driver: "openai"}}}}, catalog.SpeechSynthesis)
	requireMediaCode(t, err, "AI_MODEL_NOT_CONFIGURED")
	require.Zero(t, posts.Load())
	in.Policy = protocol.Policy{Protocol: protocol.Responses}
	_, err = f.s.ai.settings.SaveBinding(f.ctx, mediaTestTenant, "dev", in)
	require.NoError(t, err)
	result, err := f.s.ai.LLMInvoke(f.ctx, "dev", mediaTestTenant, key, inputs, nil)
	require.NoError(t, err)
	require.Equal(t, "ok", result.Text)
	require.EqualValues(t, 1, posts.Load())
}
