package ai

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/catalog"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/protocol"
	"github.com/ArtisanCloud/PowerX/internal/service/agent"
	cap "github.com/ArtisanCloud/PowerX/internal/service/capability_registry"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/ai"
	"github.com/stretchr/testify/require"
)

// A real ancillary chunk (including CRC) produces exactly the requested byte
// length without trailing bytes. The marker detects a change in upload order.
func referencePNG(t *testing.T, original []byte, size int, marker byte) []byte {
	t.Helper()
	end := len(original) - 12
	require.Equal(t, "IEND", string(original[end+4:end+8]))
	const key = "Comment\x00"
	n := size - len(original) - 12
	require.Greater(t, n, len(key))
	buf := make([]byte, 0, size)
	buf = append(buf, original[:end]...)
	buf = binary.BigEndian.AppendUint32(buf, uint32(n))
	buf = append(buf, "tEXt"...)
	buf = append(buf, key...)
	buf = append(buf, bytes.Repeat([]byte{marker}, n-len(key))...)
	buf = binary.BigEndian.AppendUint32(buf, crc32.ChecksumIEEE(buf[end+4:]))
	buf = append(buf, original[end:]...)
	require.Len(t, buf, size)
	_, err := png.Decode(bytes.NewReader(buf))
	require.NoError(t, err)
	return buf
}

func TestBoundReferenceByteLimits(t *testing.T) {
	if testing.Short() {
		t.Skip("20 MiB round trip")
	}
	f := newMediaFixture(t)
	var calls atomic.Int32
	const size = protocol.MaxImageBytes
	originals := make([][]byte, 4)
	for i := range originals {
		originals[i] = referencePNG(t, f.png, size, 'a'+byte(i))
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/v1/models" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"id": protocolTestModel}}})
			return
		}
		calls.Add(1)
		if r.Method != "POST" || r.URL.Path != "/v1/images/edits" || r.ParseMultipartForm(1<<20) != nil {
			t.Error("expected one multipart edit")
			w.WriteHeader(400)
			return
		}
		defer r.MultipartForm.RemoveAll()
		parts := r.MultipartForm.File["image[]"]
		if len(parts) != len(originals) || r.FormValue("model") != protocolTestModel {
			t.Error("invalid submitted files or model")
			w.WriteHeader(400)
			return
		}
		for i, part := range parts {
			file, err := part.Open()
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			data, err := io.ReadAll(file)
			_ = file.Close()
			if err != nil || !bytes.Equal(data, originals[i]) {
				t.Errorf("reference %d changed", i)
				w.WriteHeader(400)
				return
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"b64_json": base64.StdEncoding.EncodeToString(f.png)}}})
	}))
	t.Cleanup(upstream.Close)
	_, draft := fixtureConnection(t, f, agent.ConnectionDraft{Provider: "openai", APIKey: "fixture", BaseURL: upstream.URL, Policy: protocol.DefaultConnection("limits")}, "image")
	draft.Policy = fixturePolicy(protocol.EditMultipart)
	b, err := f.s.ai.settings.SaveBinding(f.ctx, mediaTestTenant, "dev", draft)
	require.NoError(t, err)
	ctx, gateway, _ := referenceServiceKey(t, f)
	invoke := func(key string, files ...[]byte) (*MediaTaskView, error) {
		inputs := []ContentItem{{Type: "text", Content: "reference order"}}
		for _, file := range files {
			inputs = append(inputs, ContentItem{Type: "image_url", URL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(file)})
		}
		result, err := gateway.Invoke(ctx, cap.InvocationInput{CapabilityID: InvokeCapability(catalog.ImageGeneration), TenantUUID: mediaTestTenant, PreferredProtocol: "core_internal", Payload: map[string]any{"body": map[string]any{"operation": "invoke", "contract_version": 2, "model_key": b.ModelKey, "idempotency_key": key, "inputs": inputs}}})
		if err != nil {
			return nil, err
		}
		return result.Result["result"].(*MediaTaskView), nil
	}
	_, err = invoke("one-byte-over-single", referencePNG(t, f.png, size+1, 'z'))
	requireMediaCode(t, err, "AI_INPUT_LIMIT_EXCEEDED")
	// Five individually valid images, one byte above the aggregate budget.
	_, err = invoke("one-byte-over-total", originals[0], originals[1], originals[2], referencePNG(t, f.png, size-len(f.png)+1, 'y'), f.png)
	requireMediaCode(t, err, "AI_INPUT_LIMIT_EXCEEDED")
	var count int64
	require.NoError(t, f.db.Model(&m.MediaTask{}).Count(&count).Error)
	require.Zero(t, count)
	require.Zero(t, calls.Load())
	task, err := invoke("exactly-20-mib", originals...)
	require.NoError(t, err)
	require.Equal(t, "queued", task.Status)
	f.consume(t, f.s)
	done, err := f.s.Get(ctx, task.TaskUUID)
	require.NoError(t, err)
	require.Equal(t, "succeeded", done.Status, done.ErrorCode)
	require.Len(t, done.Assets, 1)
	require.NotEmpty(t, done.Assets[0].MediaAssetUUID)
	require.EqualValues(t, 1, calls.Load())
}
