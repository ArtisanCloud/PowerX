package skills

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	skillservice "github.com/ArtisanCloud/PowerX/internal/service/skills"
	model "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	skillmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/skills"
	skillrepo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/skills"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestSkillCoverageSyncReceipt(t *testing.T) {
	before := model.PowerXSchema
	model.PowerXSchema = "main"
	t.Cleanup(func() { model.PowerXSchema = before })
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	require.NoError(t, db.AutoMigrate(&skillmodel.SkillRegistryRecord{}))
	repo := skillrepo.NewSkillRegistryRepository(db)
	router := gin.New()
	router.POST("/:skillId", newPluginRegistryHandler(skillservice.NewImportService(repo, nil)).Sync)
	send := func(raw []byte) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/example.inventory", bytes.NewReader(raw))
		request.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		router.ServeHTTP(out, request)
		return out
	}
	raw, err := os.ReadFile("../../../../service/skills/testdata/skill_coverage_v1.json")
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(raw, &m))
	exec := m["executor"].(map[string]any)
	for i := 0; i < 2; i++ {
		out := send(raw)
		require.Equal(t, http.StatusOK, out.Code, out.Body.String())
		require.Contains(t, out.Body.String(), exec["coverage_sha256"])
	}
	delete(exec, "coverage_sha256")
	missing, err := json.Marshal(m)
	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, send(missing).Code)
	exec["type"] = "capability"
	delete(m["input_schema"].(map[string]any), "x-powerx-coverage")
	legacy, err := json.Marshal(m)
	require.NoError(t, err)
	require.Equal(t, http.StatusConflict, send(legacy).Code)
	saved, err := repo.GetLatestPublished(context.Background(), "example.inventory")
	require.NoError(t, err)
	require.Contains(t, string(saved.ManifestJSON), "coverage_sha256")
}
