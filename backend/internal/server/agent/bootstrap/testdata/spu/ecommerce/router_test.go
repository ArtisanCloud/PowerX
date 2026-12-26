package router

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/ArtisanCloud/PowerXPlugin/plugins/com-powerx-plugin-ecommerce/backend/internal/config"
	"github.com/ArtisanCloud/PowerXPlugin/plugins/com-powerx-plugin-ecommerce/backend/internal/shared/app"
	"github.com/ArtisanCloud/PowerXPlugin/plugins/com-powerx-plugin-ecommerce/backend/tests/testutil"
	"github.com/stretchr/testify/require"
)

// TestCoreSPUWire is compiled as a test overlay only. Private pipes, no
// listeners, no live config. Forward verified Core bytes to the real router.
func TestCoreSPUWire(t *testing.T) {
	t.Setenv("COMMERCE_TEST_POSTGRES_DSN", "")
	requests := os.NewFile(3, "unit-input")
	responses := os.NewFile(4, "unit-output")
	require.NotNil(t, requests)
	require.NotNil(t, responses)
	defer requests.Close()
	defer responses.Close()
	dec, enc := json.NewDecoder(io.LimitReader(requests, 1<<20)), json.NewEncoder(responses)
	var key string
	require.NoError(t, dec.Decode(&key))
	require.Len(t, key, 36)
	engine, _ := configurationRouter(t, config.ProviderModeDelegated, func(deps *app.Deps) {
		t.Setenv("POWERX_SECURITY_JWT_SECRET", key)
		deps.Config.Context.HMACSecret = key
		testutil.SeedSPUStatus(t, deps.DB)
	})
	require.NoError(t, enc.Encode("ready"))
	for {
		var item struct {
			Path, Bearer string
			Body         []byte
		}
		if err := dec.Decode(&item); err == io.EOF {
			return
		} else {
			require.NoError(t, err)
		}
		switch item.Path {
		case "/api/v1/plugin/commerce/spu-status/prepare", "/api/v1/plugin/commerce/spu-status/inspect", "/api/v1/plugin/commerce/spu-status/read":
		case "/api/v1/plugin/commerce/spu-list/prepare", "/api/v1/plugin/commerce/spu-list/inspect", "/api/v1/plugin/commerce/spu-list/read":
		default:
			t.Fatal("unexpected operation")
		}
		req := httptest.NewRequest("POST", item.Path, bytes.NewReader(item.Body))
		req.Header.Set("Authorization", item.Bearer)
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		engine.ServeHTTP(res, req)
		require.NoError(t, enc.Encode(struct {
			Status int
			Body   []byte
		}{res.Code, res.Body.Bytes()}))
	}
}
