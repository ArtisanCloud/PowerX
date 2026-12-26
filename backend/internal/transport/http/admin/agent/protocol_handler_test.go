package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ArtisanCloud/PowerX/internal/app/shared"
	"github.com/ArtisanCloud/PowerX/internal/server/agent/catalog"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/protocol"
	agentsvc "github.com/ArtisanCloud/PowerX/internal/service/agent"
	aisvc "github.com/ArtisanCloud/PowerX/internal/service/ai"
	core "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/crypto"
	"github.com/gin-gonic/gin"
	"github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestProtocolAdminHTTPGuardsAndSealedConnection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	originalKey := crypto.GetGlobalKeyB64()
	require.NoError(t, crypto.SetGlobalKeyB64(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))))
	t.Cleanup(func() { require.NoError(t, crypto.SetGlobalKeyB64(originalKey)) })
	old, oldSchema := catalog.GlobalAIRegister, core.PowerXSchema
	core.PowerXSchema = "main"
	catalog.GlobalAIRegister = catalog.NewRegistry()
	t.Cleanup(func() { catalog.GlobalAIRegister = old; core.PowerXSchema = oldSchema })
	require.NoError(t, catalog.GlobalAIRegister.LoadByConfig(catalog.CatalogConfig{Dirs: []string{"../../../../../config/agents/providers.d"}, FailIfEmpty: true}, nil))
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	conn, err := pool.Conn(context.Background())
	require.NoError(t, err)
	require.NoError(t, conn.Raw(func(raw any) error {
		return raw.(*sqlite3.SQLiteConn).RegisterFunc("NOW", func() string { return time.Now().UTC().Format("2006-01-02 15:04:05") }, false)
	}))
	require.NoError(t, conn.Close())
	t.Cleanup(func() { _ = pool.Close() })
	for _, stmt := range []string{
		`CREATE TABLE iam_tenant_key_pairs(id integer primary key,created_at datetime,updated_at datetime,deleted_at datetime,env text,tenant_uuid text,k_id text,alg text,public_pem text,enc_private text,active boolean)`,
		`CREATE TABLE ai_provider_credentials(id integer primary key,created_at datetime,updated_at datetime,deleted_at datetime,env text,tenant_uuid text,name text,provider text,auth_scheme text,data text,UNIQUE(env,tenant_uuid,name,provider))`,
		`CREATE TABLE agent_provider_profiles(id integer primary key,deleted_at datetime,tenant_uuid text,env text,uuid text,name text)`,
	} {
		require.NoError(t, db.Exec(stmt).Error)
	}
	engine := gin.New()
	RegisterAPIRoutes(engine.Group("/public"), engine.Group("/api/v1"), &shared.Deps{DB: db})
	const tenant = "11111111-1111-4111-8111-111111111111"
	const key = "test-credential-value"
	const endpoint = "/api/v1/admin/agents/settings/"
	ctx := reqctx.WithTenantUUID(context.Background(), tenant)
	root := reqctx.WithClaims(ctx, &reqctx.CoreXClaims{IsRoot: true, TenantUUID: tenant})
	service := reqctx.WithClaims(root, &reqctx.CoreXClaims{IsRoot: true, TenantUUID: tenant, Platforms: []string{"api_key"}})
	claims := &reqctx.CoreXClaims{IsRoot: true, TenantUUID: tenant}
	claims.Issuer = "powerx-sts"
	sts := reqctx.WithClaims(root, claims)
	request := func(ctx context.Context, method, path string, body []byte, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, endpoint+path, bytes.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.NotContains(t, w.Body.String(), key)
		require.NotContains(t, w.Body.String(), "__sealed")
		require.Equal(t, want, w.Code, method+" "+path+" "+w.Body.String())
		return w
	}
	for _, route := range []string{"GET connections", "POST connections/probe", "PUT connections", "GET model-bindings", "POST model-bindings/refresh", "POST model-bindings/check", "PUT model-bindings", "POST model-bindings/trials"} {
		method, path, _ := strings.Cut(route, " ")
		for _, actor := range []context.Context{ctx, sts, service} {
			w := request(actor, method, path, nil, 403)
			require.Contains(t, w.Body.String(), "AI_MODEL_SYNC_ADMIN_REQUIRED")
		}
	}
	for _, bad := range []string{"", "{} {}", `{"api_key":"test-credential-value","headers":{}}`, `{"tenant_uuid":"other"}`, `{"policy":{"endpoint":"/outside"}}`} {
		request(root, http.MethodPut, "connections?env=dev", []byte(bad), 400)
	}
	request(root, http.MethodPut, "connections?env=dev", []byte(`{"api_key":"`+strings.Repeat("z", 128<<10)+`"}`), 413)
	request(root, http.MethodPut, "model-bindings?env=dev", []byte(`{"policy":{"path":"custom"}}`), 400)
	request(root, http.MethodPost, "model-bindings/trials", []byte(`{"env":"dev","protocol":"custom"}`), 400)
	draft := agentsvc.ConnectionDraft{Provider: "openai", APIKey: key, BaseURL: "https://gateway.invalid/api/v1", Policy: protocol.DefaultConnection("fixture"), Primary: true}
	raw, err := json.Marshal(draft)
	require.NoError(t, err)
	w := request(root, http.MethodPut, "connections?env=default", raw, 200)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Contains(t, w.Body.String(), agentsvc.PrimaryConnectionUUID(tenant, "dev", "openai"))
	var stored string
	require.NoError(t, db.Raw("SELECT data FROM ai_provider_credentials").Scan(&stored).Error)
	require.NotContains(t, stored, key)
	require.Contains(t, stored, "__sealed")
	w = request(root, http.MethodGet, "connections?env=dev&provider=openai", nil, 200)
	require.Contains(t, w.Body.String(), `"has_key":true`)
	require.Contains(t, w.Body.String(), protocol.EditMultipart)
	request(root, http.MethodPut, "connections?env=dev", raw, 409)
	w = request(root, http.MethodGet, "connections?env=prod&provider=openai", nil, 200)
	require.Contains(t, w.Body.String(), `"connections":[]`)
}

func TestProtocolTrialEnvelopeBoundary(t *testing.T) {
	const tenant = "11111111-1111-4111-8111-111111111111"
	const path = "/api/v1/admin/agents/settings/model-bindings/trials"
	// At the boundary the handler must still require cost confirmation.
	// A trailing byte must fail in the decoder even without Content-Length.
	const prefix = `{"env":"dev","confirm_cost":false}`
	data := prefix + strings.Repeat(" ", protocol.MaxRequestBytes-len(prefix)+1)
	h := &AgentSettingHandler{media: &aisvc.MediaRuntime{}}
	for _, tc := range []struct {
		size, status int
		code         string
	}{
		{protocol.MaxRequestBytes, 403, "AI_TRIAL_CONFIRMATION_REQUIRED"},
		{protocol.MaxRequestBytes + 1, 413, "AI_INPUT_LIMIT_EXCEEDED"},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		ctx := reqctx.WithTenantUUID(context.Background(), tenant)
		c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(data[:tc.size])).WithContext(ctx)
		c.Request.ContentLength = -1
		h.submitProtocolTrial(c)
		require.Equal(t, tc.status, w.Code)
		require.Contains(t, w.Body.String(), tc.code)
	}
}
