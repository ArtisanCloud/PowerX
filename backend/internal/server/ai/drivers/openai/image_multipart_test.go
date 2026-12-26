package openai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/contract"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/drivers/config"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/protocol"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFlareReferenceWireAndTextRoute(t *testing.T) {
	images := [][]byte{referencePNG(t, 20), referencePNG(t, 190)}
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "Bearer fixture-only", r.Header.Get("Authorization"))
		assert.Equal(t, http.MethodPost, r.Method)
		switch r.URL.Path {
		case "/v1/images/edits":
			if !assert.NoError(t, r.ParseMultipartForm(1<<20)) {
				return
			}
			assert.Equal(t, map[string][]string{
				"model": {"openai/gpt-image-2.6-flare"}, "prompt": {"fixture"}, "size": {"1024x1024"},
				"quality": {"auto"}, "n": {"1"}, "output_format": {"webp"}, "background": {"opaque"}, "output_compression": {"0"},
			}, r.MultipartForm.Value)
			assert.Len(t, r.MultipartForm.File, 1)
			files := r.MultipartForm.File["image[]"]
			if !assert.Len(t, files, 2) {
				return
			}
			for i, file := range files {
				assert.Equal(t, "image/png", file.Header.Get("Content-Type"))
				reader, err := file.Open()
				if !assert.NoError(t, err) {
					return
				}
				data, err := io.ReadAll(reader)
				reader.Close()
				assert.NoError(t, err)
				assert.Equal(t, images[i], data)
			}
		case "/v1/images/generations":
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
			var body openAIImageReq
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			assert.Equal(t, "openai/gpt-image-2.6-flare", body.Model)
			assert.Empty(t, body.Images)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": base64.StdEncoding.EncodeToString(images[0])}}})
	}))
	defer server.Close()
	in := referenceRequest(server.URL+"/v1", referencePart(images[0]), contract.ContentPart{Type: contract.ContentTypeImageBase64, Text: base64.StdEncoding.EncodeToString(images[1])})
	mc := in.Runtime["config"].(*config.ModelConfig)
	mc.Provider, mc.Model = "openai", "openai/gpt-image-2.6-flare"
	mc.Execution = testImageExecution(mc.Provider, mc.Model, protocol.EditMultipart)
	in.Prompt, in.Format = "fixture", "webp"
	in.Runtime["background"], in.Runtime["output_compression"] = "opaque", 0
	client := NewImageClient("openai")
	out, err := client.Generate(context.Background(), in)
	require.NoError(t, err)
	require.Equal(t, images[0], out.Images[0])
	in.RefImages = nil
	_, err = client.Generate(context.Background(), in)
	require.NoError(t, err)
	require.EqualValues(t, 2, calls.Load())
}

func TestFlareEditRejectsUnsafeInputsAndNeverRetries(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "/v1/images/edits", r.URL.Path)
		w.Header().Set("Location", "/other")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	in := referenceRequest(server.URL, referencePart(referencePNG(t, 1)))
	mc := in.Runtime["config"].(*config.ModelConfig)
	client := NewImageClient("openai")
	for _, pair := range [][2]string{{"openai", "openai/gpt-image-2.6-flare-extra"}, {"openai", "gpt-image-2.6-flare"}, {"other", "openai/gpt-image-2.6-flare"}} {
		mc.Provider, mc.Model = pair[0], pair[1]
		requireImageCode(t, client.Validate(in), "AI_INPUT_UNSUPPORTED")
	}
	mc.Provider, mc.Model = "openai", "openai/gpt-image-2.6-flare"
	mc.Execution = testImageExecution(mc.Provider, mc.Model, protocol.EditMultipart)
	mc.Extra = map[string]any{"image_edit_max_images": 0}
	requireImageCode(t, client.Validate(in), "AI_INPUT_UNSUPPORTED")
	mc.Extra = nil
	in.Quality = "invalid"
	requireImageCode(t, client.Validate(in), "AI_PARAMETER_INVALID")
	in.Quality = "auto"
	require.Zero(t, calls.Load())
	_, err := client.Generate(context.Background(), in)
	require.Error(t, err)
	require.EqualValues(t, 1, calls.Load())
}
