package ai

import (
	"testing"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/catalog"
	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	"github.com/stretchr/testify/require"
)

func TestSeedanceMiniUsesExactProfileAndArkV3(t *testing.T) {
	f := newMediaFixture(t)
	const native = "seedance:doubao-seedance-2-0-mini-260615"
	const key = "volcengine/" + native
	const capability = catalog.VideoGeneration
	lookup := func() []MediaModelItem {
		t.Helper()
		items, err := f.s.ai.ListMediaModels(f.ctx, "dev", mediaTestTenant, "volcengine", "seedance", capability)
		require.NoError(t, err)
		var found []MediaModelItem
		for _, item := range items {
			if item.ModelKey == key {
				found = append(found, item)
			}
		}
		return found
	}

	// 已有同供应商其他型号的画像，不能替代 Mini。
	require.Empty(t, lookup(), "unconfigured local models must not appear in the tenant catalog")
	_, err := f.s.ai.mediaModel(f.ctx, "dev", mediaTestTenant, key, capability)
	require.Error(t, err)
	require.NoError(t, f.db.Create(&agentmodel.AIModelProfile{
		Env: "dev", TenantUUID: ptr(mediaTestTenant), Modality: "video", Provider: "volcengine", Model: native,
	}).Error)
	matches := lookup()
	require.Len(t, matches, 1)
	item := matches[0]
	require.True(t, item.Configured)
	require.True(t, item.Available, item.ReasonCode)
	require.True(t, item.Operations[capability].Available)
	require.False(t, item.InferenceVerified)

	model, err := f.s.ai.mediaModel(f.ctx, "dev", mediaTestTenant, key, capability)
	require.NoError(t, err)
	cfg, _, err := f.s.ai.mediaConfig(f.ctx, "dev", mediaTestTenant, model, capability)
	require.NoError(t, err)
	require.Equal(t, "test-only", cfg.APIKey)
	require.Equal(t, "/api/v3/contents/generations/tasks", cfg.Extra["api_path_submit"])
	require.Equal(t, "/api/v3/contents/generations/tasks/%s", cfg.Extra["api_path_poll"])
	t.Logf("fixture endpoints: %s %s", f.provider.URL, f.mini.Addr())
}
