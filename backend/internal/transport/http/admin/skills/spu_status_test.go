package skills

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/ArtisanCloud/PowerX/internal/app/shared"
	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	skillservice "github.com/ArtisanCloud/PowerX/internal/service/skills"
	"github.com/ArtisanCloud/PowerX/pkg/auth/middleware"
	model "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	skillmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/skills"
	skillrepo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/skills"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSPUStatusPluginRegistrySync(t *testing.T) {
	before := model.PowerXSchema
	model.PowerXSchema = "main"
	t.Cleanup(func() { model.PowerXSchema = before })
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{DisableForeignKeyConstraintWhenMigrating: true, Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	require.NoError(t, db.AutoMigrate(&skillmodel.SkillRegistryRecord{}, &skillmodel.SkillCapabilityBinding{}))
	repo := skillrepo.NewSkillRegistryRepository(db)
	imports := skillservice.NewImportService(repo, nil).WithCapabilityBindingRepository(skillrepo.NewSkillCapabilityBindingRepository(db))
	router := gin.New()
	router.POST("/admin/skills/plugin-registry/:skillId/sync", newPluginRegistryHandler(imports).Sync)
	send := func(raw []byte) int {
		request := httptest.NewRequest(http.MethodPost, "/admin/skills/plugin-registry/"+spu.Skill+"/sync", bytes.NewReader(raw))
		request.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		router.ServeHTTP(out, request)
		return out.Code
	}
	raw, err := os.ReadFile("../../../../service/agent_routing/spustatus/testdata/0.4.15/" + spu.SkillSyncPath)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, send(raw))
	latest, err := repo.GetLatestPublished(context.Background(), spu.Skill)
	require.NoError(t, err)
	require.Equal(t, spu.Version, latest.Version)
	require.Equal(t, "sha256:"+spu.Digest(latest.ManifestJSON), latest.Checksum)
	require.Equal(t, spu.RegistryChecksum, latest.Checksum)
	// An enable/restart discovers only the public executor representation.
	// It must not replace a reviewed registry version or block other Skills.
	var item skillservice.PluginSkillManifest
	require.NoError(t, json.Unmarshal(raw, &item))
	discover := func(items ...skillservice.PluginSkillManifest) ([]*skillmodel.SkillRegistryRecord, error) {
		router := skillservice.NewPluginSkillDiscoveryService(imports)
		router.WithHTTPClient(&http.Client{Transport: statusDiscoveryTransport(func(req *http.Request) (*http.Response, error) {
			require.Equal(t, "/api/v1/plugin/skills", req.URL.Path)
			data, err := json.Marshal(map[string]any{"items": items})
			require.NoError(t, err)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(data))}, nil
		})})
		return router.DiscoverAndImport(context.Background(), skillservice.DiscoverPluginSkillsInput{BaseURL: "https://plugin.invalid", ProviderPluginID: spu.Plugin})
	}
	ordinary := item
	ordinary.SkillID = "com.powerx.plugins.ecommerce.example"
	ordinary.Executor.Capability = "com.powerx.plugins.ecommerce.example.read"
	ordinary.Executor.PrepareCapability = "com.powerx.plugins.ecommerce.example.prepare"
	ordinary.Executor.ActionMap = map[string]string{"lookup": ordinary.Executor.Capability}
	saved, err := discover(item, ordinary)
	require.NoError(t, err)
	require.Len(t, saved, 1)
	require.Equal(t, ordinary.SkillID, saved[0].SkillID)
	item.Executor.ActionMap = map[string]string{"lookup": ordinary.Executor.Capability}
	_, err = discover(item)
	require.ErrorIs(t, err, spu.ErrUnavailable)
	var req map[string]any
	require.NoError(t, json.Unmarshal(raw, &req))
	req["checksum"] = "sha256:" + strings.Repeat("0", 64)
	tampered, err := json.Marshal(req)
	require.NoError(t, err)
	require.GreaterOrEqual(t, send(tampered), http.StatusBadRequest)
	delete(req, "checksum")
	req["provider"] = "com.example.other"
	tampered, err = json.Marshal(req)
	require.NoError(t, err)
	require.GreaterOrEqual(t, send(tampered), http.StatusBadRequest)
	unchanged, err := repo.GetLatestPublished(context.Background(), spu.Skill)
	require.NoError(t, err)
	require.Equal(t, latest.Checksum, unchanged.Checksum)
}

type statusDiscoveryTransport func(*http.Request) (*http.Response, error)

func (f statusDiscoveryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestSPUStatusAdmissionHTTPRejectsUntrustedInput(t *testing.T) {
	router := gin.New()
	group := router.Group("/admin/skills", middleware.AdminOnlyMiddleware(), rootOnlyMiddleware())
	registerRoutingAdmission(group, &shared.Deps{})
	path := "/admin/skills/" + spu.Skill + "/routing-admission"
	hash := "sha256:" + strings.Repeat("a", 64)
	param := "?implementation_sha256=" + hash
	owner := reqctx.WithIsRoot(reqctx.WithClaims(context.Background(), &reqctx.CoreXClaims{IsRoot: true}), true)
	send := func(ctx context.Context, method, uri, body string, want int) {
		t.Helper()
		request := httptest.NewRequest(method, uri, strings.NewReader(body)).WithContext(ctx)
		request.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		router.ServeHTTP(out, request)
		require.Equal(t, want, out.Code)
		if want != http.StatusUnauthorized {
			require.Equal(t, "no-store", out.Header().Get("Cache-Control"))
		}
		require.NotContains(t, out.Body.String(), hash)
	}
	send(context.Background(), "GET", path+param, "", http.StatusUnauthorized)
	for _, uri := range []string{path, path + param + "&implementation_sha256=" + hash, path + param + "&tenant_uuid=x"} {
		send(owner, "GET", uri, "", http.StatusBadRequest)
	}
	send(owner, "GET", strings.Replace(path, spu.Skill, "unregistered", 1)+param, "", http.StatusNotFound)
	send(reqctx.WithSubject(owner, "service_actor"), "GET", path+param, "", http.StatusForbidden)
	send(reqctx.WithAuthenticatedAPIKeyHash(owner, "test"), "GET", path+param, "", http.StatusForbidden)
	for _, stage := range []string{"capabilities", "definition", "routing"} {
		fields := `"stage":"` + stage + `","implementation_sha256":"` + hash + `","review_sha256":"` + hash + `"`
		send(owner, "PUT", path, "{"+fields+"}", http.StatusForbidden)
		send(owner, "PUT", path+param, "{"+fields+"}", http.StatusBadRequest)
		for _, extra := range []string{`,"tenant_uuid":"other"`, `,"stage":"routing"`, `,"grant":true`, `,"agent_uuid":"other"`, `,"headers":{}`, `,"url":"https://invalid"`} {
			send(owner, "PUT", path, "{"+fields+extra+"}", http.StatusBadRequest)
		}
	}
	send(owner, "PUT", path, `{"stage":"active","implementation_sha256":"","review_sha256":""}`, http.StatusBadRequest)
	send(owner, "PUT", path, strings.Repeat(" ", 1025), http.StatusBadRequest)
}
