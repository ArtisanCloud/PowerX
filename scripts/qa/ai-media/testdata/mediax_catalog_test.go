package director_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ai "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/powerx/ai"
	"github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/provider"
	dto "github.com/ArtisanCloud/PowerXPlugin/plugins/com-powerx-plugin-mediax-studio/backend/internal/domain/directorcontract"
	auth "github.com/ArtisanCloud/PowerXPlugin/plugins/com-powerx-plugin-mediax-studio/backend/internal/middleware"
	director "github.com/ArtisanCloud/PowerXPlugin/plugins/com-powerx-plugin-mediax-studio/backend/internal/services/creation/director"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Keep the plugin's actual service, database migrations, Framework validation
// and parameter checks. Only the transport reads a recorded Core response.
type coreCatalog struct {
	director.MediaAI
	models    ai.MediaModelCatalog
	providers ai.MediaProviderCatalog
}

func (c coreCatalog) ListMediaProviders(_ context.Context, _ string) (*ai.MediaProviderCatalog, error) {
	return &c.providers, nil
}
func (c coreCatalog) ListMediaModels(_ context.Context, _ ai.MediaCatalogFilter) (*ai.MediaModelCatalog, error) {
	return &c.models, nil
}

func TestPowerXBoundImageCatalog(t *testing.T) {
	var c coreCatalog
	for name, target := range map[string]any{"providers.json": &c.providers, "models.json": &c.models} {
		raw, err := os.ReadFile(filepath.Join(os.Getenv("POWERX_TEST_MEDIA_CATALOG_DIR"), name))
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, target))
	}
	require.NoError(t, c.providers.Validate())
	require.NoError(t, c.models.Validate())
	db, _ := database(t)
	tenant, actor := uuid.NewString(), uuid.NewString()
	ctx := auth.ContextWithTenantUuid(context.Background(), tenant)
	service := director.NewMediaService(db, c, nil, provider.ModeDelegated, "")
	const stage = "storyboard_image"
	directory, err := service.Directory(ctx, tenant, stage, "openai_compatible")
	require.NoError(t, err)
	require.Len(t, directory.Models, 2)
	require.NotEqual(t, directory.Models[0].ModelKey, directory.Models[1].ModelKey)
	var limits []int
	for _, model := range directory.Models {
		require.True(t, strings.HasSuffix(model.ModelKey, "/"+model.Model))
		op := model.Operations[ai.ImageGeneration]
		require.True(t, model.Configured && model.Available && op.Available)
		require.Contains(t, op.InputTypes, "image_url")
		require.EqualValues(t, 5<<20, *op.MaxImageBytes)
		require.EqualValues(t, 20<<20, *op.MaxTotalImageBytes)
		require.EqualValues(t, 36000000, *op.MaxImagePixels)
		limits = append(limits, op.MaxImages)
		cfg, err := service.MediaSettings(ctx, tenant)
		require.NoError(t, err)
		cfg.Stages[stage] = dto.MediaConfig{Provider: model.Provider, ModelKey: model.ModelKey, Parameters: map[string]any{"quality": "high", "format": "png"}}
		saved, err := service.SaveMediaSettings(ctx, tenant, actor, dto.UpdateMediaSettings{ExpectedRevision: cfg.Revision, Stages: cfg.Stages})
		require.NoError(t, err)
		require.Equal(t, model.ModelKey, saved.Stages[stage].ModelKey)
		require.Equal(t, "high", saved.Stages[stage].Parameters["quality"])
	}
	require.ElementsMatch(t, []int{2, 3}, limits)
}
