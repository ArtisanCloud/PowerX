package main

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/catalog"
	am "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/protocol"
	"github.com/ArtisanCloud/PowerX/internal/service/agent"
	core "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	aimodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/ai"
	"github.com/ArtisanCloud/PowerX/pkg/crypto"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	glog "gorm.io/gorm/logger"
)

func migrationFixture(t *testing.T) *gorm.DB {
	t.Helper()
	previousKey := crypto.GetGlobalKeyB64()
	require.NoError(t, crypto.SetGlobalKeyB64(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))))
	t.Cleanup(func() { require.NoError(t, crypto.SetGlobalKeyB64(previousKey)) })
	previousSchema := core.PowerXSchema
	previousRegistry := catalog.GlobalAIRegister
	core.PowerXSchema = "main"
	reg := catalog.NewRegistry()
	require.NoError(t, reg.LoadByConfig(catalog.CatalogConfig{Dirs: []string{"../../config/agents/providers.d"}, FailIfEmpty: true}, nil))
	catalog.GlobalAIRegister = reg
	t.Cleanup(func() { core.PowerXSchema = previousSchema; catalog.GlobalAIRegister = previousRegistry })
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: glog.Default.LogMode(glog.Silent)})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	require.NoError(t, db.AutoMigrate(&aimodel.ModelBinding{}))
	for _, sql := range []string{
		`CREATE TABLE iam_tenant_key_pairs(id integer primary key, created_at datetime, updated_at datetime, deleted_at datetime, env text, tenant_uuid text, k_id text, alg text, public_pem text, enc_private text, active boolean)`,
		`CREATE TABLE ai_provider_credentials(id integer primary key, created_at datetime, updated_at datetime, deleted_at datetime, env text, tenant_uuid text, name text, provider text, auth_scheme text, data text)`,
		`CREATE TABLE cfg_tenant_settings(id integer primary key, created_at datetime, updated_at datetime, deleted_at datetime, tenant_uuid text, key text, value_json text, "group" text, description text, editable boolean, UNIQUE(tenant_uuid,key))`,
		`CREATE TABLE ai_model_profiles(id integer primary key, created_at datetime, updated_at datetime, deleted_at datetime, env text, tenant_uuid text, modality text, provider text, model text, label text, defaults text, cap_cache text, tags text)`,
	} {
		require.NoError(t, db.Exec(sql).Error)
	}
	return db
}

func TestMigrationUsesSelectedProfileAndOfflinePlan(t *testing.T) {
	db := migrationFixture(t)
	ctx := context.Background()
	sel := selection{Tenant: uuid.NewString(), Env: "dev", Provider: "openai", Model: "openai/gpt-image-2.6-flare"}
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "GET" || r.URL.Path != "/v1/models" {
			t.Error("unexpected upstream request")
			w.WriteHeader(400)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"openai/gpt-image-2.6-flare"},{"id":"openai/gpt-image-2.6-lookalike"}]}`)
	}))
	defer server.Close()
	svc := agent.NewAgentSettingService(db)
	require.NoError(t, svc.SaveCredentialOnly(ctx, sel.Env, &sel.Tenant, &am.AIProviderCredential{Name: "dev-openai", Provider: sel.Provider, Data: datatypes.JSONMap{"api_key": "fixture-key", "base_url": server.URL + "/v1"}}))
	_, err := svc.SyncOnlineModels(ctx, sel.Tenant, agent.OnlineModelSyncRequest{Provider: sel.Provider, Modality: "image", Env: sel.Env, Action: "refresh"})
	require.NoError(t, err)
	originalCalls := calls.Load()
	require.Positive(t, originalCalls)
	var sealed string
	require.NoError(t, db.Raw("select data from ai_provider_credentials").Scan(&sealed).Error)
	require.NotContains(t, sealed, "fixture-key")
	count := func(n int64) {
		t.Helper()
		var c int64
		require.NoError(t, db.Model(&aimodel.ModelBinding{}).Count(&c).Error)
		require.Equal(t, n, c)
	}
	expectError := func(s selection, hash, key, code string) {
		t.Helper()
		_, err := migrate(ctx, db, s, hash, key)
		require.Error(t, err)
		require.Equal(t, code, dto.CodeOf(err), err.Error())
	}
	profile := &am.AIModelProfile{TenantUUID: &sel.Tenant, Env: sel.Env, Provider: sel.Provider, Model: sel.Model, Modality: "image", Tags: datatypes.JSONSlice[string]{"image"}, Defaults: datatypes.JSONMap{"size": "1024x1024", "format": "png", "quality": "auto", "promptHint": ""}}
	require.NoError(t, db.Create(profile).Error)
	expectError(sel, "conf", "", "AI_MIGRATION_PROFILE_NOT_SELECTED")
	require.NoError(t, db.Exec("UPDATE ai_model_profiles SET tags=? WHERE id=?", `["image","online-usage-selected"]`, profile.ID).Error)
	preview, err := migrate(ctx, db, sel, "conf", "")
	require.NoError(t, err)
	require.Equal(t, "preview", preview.Status)
	require.Equal(t, "openai/"+sel.Model, preview.ModelKey)
	require.Equal(t, protocol.Generate, preview.Policy.Protocol)
	require.Equal(t, protocol.EditMultipart, preview.Policy.EditProtocol)
	require.Len(t, preview.Plan, 64)
	expectError(sel, "different", preview.Plan, "AI_MIGRATION_PLAN_CHANGED")
	expectError(sel, "conf", strings.Repeat("0", 64), "AI_MIGRATION_PLAN_CHANGED")
	other := sel
	other.Tenant = uuid.NewString()
	expectError(other, "conf", preview.Plan, "AI_MIGRATION_PROFILE_NOT_SELECTED")
	other = sel
	other.Env = "default"
	expectError(other, "conf", preview.Plan, "AI_MIGRATION_SCOPE_INVALID")
	other = sel
	other.Model = "openai/gpt-image-2.6-lookalike"
	require.NoError(t, db.Exec("update ai_model_profiles set model=? where id=?", other.Model, profile.ID).Error)
	expectError(other, "conf", "", "AI_MIGRATION_PRESET_UNAVAILABLE")
	require.NoError(t, db.Exec("update ai_model_profiles set model=? where id=?", sel.Model, profile.ID).Error)
	count(0)
	saved, err := migrate(ctx, db, sel, "conf", preview.Plan)
	require.NoError(t, err)
	require.Equal(t, "created", saved.Status)
	require.EqualValues(t, 1, saved.Version)
	require.NotEmpty(t, saved.Binding)
	again, err := migrate(ctx, db, sel, "conf", preview.Plan)
	require.NoError(t, err)
	require.Equal(t, "unchanged", again.Status)
	require.Equal(t, saved.Binding, again.Binding)
	require.NoError(t, db.Exec("update ai_model_bindings set enabled=false,version=2").Error)
	expectError(sel, "conf", preview.Plan, "AI_MIGRATION_BINDING_EXISTS")
	count(1)
	var remaining int64
	require.NoError(t, db.Model(&aimodel.ModelBinding{}).Where("enabled=false and version=2").Count(&remaining).Error)
	require.EqualValues(t, 1, remaining)
	var after string
	require.NoError(t, db.Raw("select data from ai_provider_credentials").Scan(&after).Error)
	require.Equal(t, sealed, after)
	require.Equal(t, originalCalls, calls.Load())
}
