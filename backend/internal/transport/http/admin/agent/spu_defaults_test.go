package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArtisanCloud/PowerX/internal/app/shared"
	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	adapter "github.com/ArtisanCloud/PowerX/internal/service/agent_routing/spustatus"
	model "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestSPUDefaultsHTTPEnableAndDisable(t *testing.T) {
	previous := model.PowerXSchema
	model.PowerXSchema = "main"
	t.Cleanup(func() { model.PowerXSchema = previous })
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	tenant, id := uuid.New(), uuid.New()
	require.NoError(t, db.Exec(`CREATE TABLE agents (id INTEGER PRIMARY KEY, uuid TEXT UNIQUE, env TEXT, tenant_uuid TEXT,
		key TEXT, owner_plugin_id TEXT, owner_tenant_uuid TEXT, managed_by_plugin BOOLEAN, status TEXT, updated_at DATETIME, deleted_at DATETIME)`).Error)
	require.NoError(t, db.Exec("INSERT INTO agents VALUES (1,?,'dev',?,?,?,?,true,'disabled',NULL,NULL)", id, tenant,
		spu.AgentKey, spu.Plugin, tenant).Error)
	h := NewAgentHandler(&shared.Deps{DB: db})
	path := filepath.Join(t.TempDir(), "defaults.json")
	t.Setenv(adapter.ScopeFileEnv, path)
	p := adapter.Preset{
		Principal: adapter.Principal{Env: "dev", Tenant: tenant, Agent: id, Installation: uuid.New(), Revision: "revision",
			Member: uuid.New(), User: uuid.New(), Implementation: spu.ListImage},
		Reference: uuid.New(), RevisionNumber: 1, UserIDs: []uuid.UUID{}, Products: []adapter.ApprovedProduct{},
	}
	body, err := json.Marshal(map[string]any{"schema": adapter.PresetSchema, "bindings": []adapter.Preset{p}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, body, 0600))
	call := func(method, suffix string, handler gin.HandlerFunc, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Params = gin.Params{{Key: "uuid", Value: id.String()}}
		c.Request = httptest.NewRequest(method, "/admin/agents/"+id.String()+suffix+"?env=dev", strings.NewReader(`{"status":"active"}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request = c.Request.WithContext(reqctx.WithEnv(reqctx.WithTenantUUID(c.Request.Context(), tenant.String()), "dev"))
		handler(c)
		require.Equal(t, want, w.Code, w.Body.String())
	}
	call(http.MethodPost, "/enable", h.EnableAgent, http.StatusForbidden)
	call(http.MethodPatch, "", h.UpdateAgent, http.StatusForbidden)
	var status string
	require.NoError(t, db.Raw("SELECT status FROM agents").Scan(&status).Error)
	require.Equal(t, "disabled", status)
	require.NoError(t, os.WriteFile(path, []byte(`{"invalid":true}`), 0600))
	call(http.MethodPost, "/enable", h.EnableAgent, http.StatusConflict)
	require.NoError(t, db.Exec("UPDATE agents SET status='active'").Error)
	call(http.MethodPost, "/disable", h.DisableAgent, http.StatusOK)
	require.NoError(t, db.Raw("SELECT status FROM agents").Scan(&status).Error)
	require.Equal(t, "disabled", status)
	require.NoError(t, db.Exec("UPDATE agents SET key='another-agent'").Error)
	call(http.MethodPost, "/enable", h.EnableAgent, http.StatusOK)
}
