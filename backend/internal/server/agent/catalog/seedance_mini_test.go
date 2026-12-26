package catalog

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSeedanceMiniVideoGenerationCatalog(t *testing.T) {
	r := NewRegistry()
	require.NoError(t, r.LoadByConfig(CatalogConfig{Dirs: []string{"../../../../config/agents/providers.d"}, FailIfEmpty: true}, nil))

	const key = "volcengine/seedance:doubao-seedance-2-0-mini-260615"
	var matches []MediaModel
	for _, model := range r.MediaModels("volcengine", "seedance", VideoGeneration) {
		if model.ModelKey() == key {
			matches = append(matches, model)
		}
	}
	require.Len(t, matches, 1)
	m := matches[0]
	require.Equal(t, "video", m.Modality)
	require.Equal(t, "https://ark.cn-beijing.volces.com", m.Model.Defaults["base_url"])
	require.Equal(t, "/api/v3/contents/generations/tasks", m.Model.Defaults["api_path_submit"])
	require.Equal(t, "/api/v3/contents/generations/tasks/%s", m.Model.Defaults["api_path_poll"])

	op := m.Model.Operations[VideoGeneration]
	require.True(t, op.Async)
	require.Equal(t, "volcengine", op.Driver)
	require.ElementsMatch(t, []string{"text", "image_url"}, op.InputTypes)
	require.Equal(t, 1, op.MaxImages)
	require.Zero(t, op.MaxVideos)
	defaults := MediaDefaults(&m.Model, VideoGeneration, nil)
	require.Equal(t, "720p", defaults["resolution"])
	require.EqualValues(t, 5, defaults["max_duration_sec"])
	for _, tc := range []struct {
		resolution string
		duration   int
		reason     string
	}{
		{"480p", 4, ""},
		{"720p", 15, ""},
		{"1080p", 5, "invalid_enum"},
		{"720p", 3, "out_of_range"},
		{"720p", 16, "out_of_range"},
	} {
		_, reason := ValidateMediaParameters(op, map[string]any{"resolution": tc.resolution, "max_duration_sec": tc.duration})
		require.Equal(t, tc.reason, reason, "%+v", tc)
	}
}
