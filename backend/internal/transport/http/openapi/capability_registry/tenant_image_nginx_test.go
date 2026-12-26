package capability_registry

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/contract"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// With POWERX_TEST_NGINX_BINARY set, run a private foreground nginx on loopback.
// The baseline and candidate locations differ only in the inbound request budget.
// Real image decoding and adapter delivery are covered in TestBoundReferenceByteLimits.
func TestTenantImageNginxRequestBudget(t *testing.T) {
	binary := os.Getenv("POWERX_TEST_NGINX_BINARY")
	if binary == "" {
		t.Skip("set POWERX_TEST_NGINX_BINARY to the nginx executable")
	}
	require.True(t, filepath.IsAbs(binary))
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, _ := gin.CreateTestContext(w)
		ctx.Request = r
		var in capabilityInvokeRequest
		if err := decodeInvocationRequest(ctx, &in); err != nil {
			respondInvocationDecodeError(ctx, err)
			return
		}
		if in.CapabilityID != "com.corex.ai.image.invoke" || in.PreferredProtocol != "core_internal" || in.Payload["body"] == nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(core.Close)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())
	dir := t.TempDir()
	conf := fmt.Sprintf(`daemon off;
master_process off;
error_log stderr error;
pid nginx.pid;
events {}
http {
 access_log off;
 client_body_temp_path client-body;
 proxy_temp_path proxy;
 fastcgi_temp_path fastcgi;
 uwsgi_temp_path uwsgi;
 scgi_temp_path scgi;
 server {
  listen %s;
  location = /baseline { client_max_body_size 1m; proxy_pass %s; }
  location = /api/v1/tenant/invocations { client_max_body_size 32m; proxy_pass %s; }
 }
}
`, addr, core.URL, core.URL)
	path := filepath.Join(dir, "nginx.conf")
	require.NoError(t, os.WriteFile(path, []byte(conf), 0600))
	cmd := exec.Command(binary, "-p", dir+"/", "-c", path)
	cmd.Dir = dir
	var log bytes.Buffer
	cmd.Stderr = &log
	require.NoError(t, cmd.Start())
	t.Logf("test process pid=%d command=%v cwd=%s listener=%s upstream=%s", cmd.Process.Pid, cmd.Args, dir, addr, core.URL)
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		err := cmd.Wait()
		t.Logf("nginx pid=%d exit=%v stderr=%s", cmd.Process.Pid, err, log.String())
		require.NoError(t, err)
		released, err := net.Listen("tcp4", addr)
		require.NoError(t, err)
		require.NoError(t, released.Close())
	})
	require.Eventually(t, func() bool {
		c, err := net.DialTimeout("tcp4", addr, 100*time.Millisecond)
		if err != nil {
			return false
		}
		c.Close()
		return true
	}, 5*time.Second, 50*time.Millisecond)
	transport := &http.Transport{DisableKeepAlives: true}
	client := &http.Client{Transport: transport, Timeout: 30 * time.Second}
	t.Cleanup(transport.CloseIdleConnections)
	post := func(name, url string, body string, want int) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Expect", "100-continue")
		res, err := client.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		_, err = io.Copy(io.Discard, res.Body)
		require.NoError(t, err)
		t.Logf("%s bytes=%d status=%d", name, len(body), res.StatusCode)
		require.Equal(t, want, res.StatusCode, name)
	}
	envelope := func(count, size int) string {
		part := `{"type":"image_url","url":"data:image/png;base64,` + strings.Repeat("A", base64.StdEncoding.EncodedLen(size)) + `"}`
		return `{"capability_id":"com.corex.ai.image.invoke","preferred_protocol":"core_internal","payload":{"body":{"operation":"invoke","contract_version":2,"inputs":[{"type":"text","content":"example"}` + strings.Repeat(","+part, count) + `]}}}`
	}
	url := "http://" + addr + "/api/v1/tenant/invocations"
	sample := envelope(1, 889<<10)
	post("old gateway", "http://"+addr+"/baseline", sample, 413)
	post("candidate gateway", url, sample, 204)
	raw := envelope(4, 5<<20)
	post("20 MiB references", url, raw, 204)
	exact := raw + strings.Repeat(" ", contract.MediaRequestMaxBytes-len(raw))
	post("32 MiB including whitespace", url, exact, 204)
	post("32 MiB + 1 at nginx", url, exact+" ", 413)
	post("32 MiB + 1 at core", core.URL, exact+" ", 422)
}
