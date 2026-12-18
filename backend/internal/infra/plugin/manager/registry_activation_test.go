package manager

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestRegistryActivationTracksEnableNotBootstrap(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "plugins.json")
	registry := NewJSONRegistry(path)
	id, version := "com.example.routing", "1.0.0"
	desc := Descriptor{Manifest: plugin_mgr.Manifest{ID: id, Version: version}, Revision: uuid.NewString()}
	current := func() string {
		t.Helper()
		view, ok := registry.Get(ctx, id)
		require.True(t, ok)
		specific, ok := registry.GetVersion(ctx, id, view.Version)
		require.True(t, ok)
		require.Equal(t, specific.ActivationID, view.ActivationID)
		if view.ActivationID != "" {
			raw, err := json.Marshal(view)
			require.NoError(t, err)
			require.NotContains(t, string(raw), view.ActivationID)
			require.NotEqual(t, view.Revision, view.ActivationID)
		}
		return view.ActivationID
	}
	require.NoError(t, registry.Put(ctx, desc, plugin_mgr.StateInstalled))
	require.Empty(t, current())
	require.NoError(t, registry.UpdateState(ctx, id, version, plugin_mgr.StateEnabled))
	first := current()
	require.NotEmpty(t, first)
	require.NoError(t, registry.Save(ctx))
	registry = NewJSONRegistry(path)
	require.NoError(t, registry.Load(ctx))
	require.NoError(t, registry.Put(ctx, desc, plugin_mgr.StateEnabled))
	require.NoError(t, registry.UpdateState(ctx, id, version, plugin_mgr.StateEnabled))
	require.Equal(t, first, current())

	require.NoError(t, registry.UpdateState(ctx, id, version, plugin_mgr.StateDisabled))
	require.Empty(t, current())
	require.NoError(t, registry.UpdateState(ctx, id, version, plugin_mgr.StateEnabled))
	second := current()
	require.NotEmpty(t, second)
	require.NotEqual(t, first, second)
	desc.Revision = uuid.NewString()
	require.NoError(t, registry.Put(ctx, desc, plugin_mgr.StateEnabled))
	third := current()
	require.NotEmpty(t, third)
	require.NotEqual(t, second, third)

	other := desc
	other.Manifest.Version = "2.0.0"
	require.NoError(t, registry.Put(ctx, other, plugin_mgr.StateInstalled))
	require.Equal(t, third, current())
	require.NoError(t, registry.SetCurrent(ctx, id, other.Manifest.Version))
	require.Empty(t, current())
	old, ok := registry.GetVersion(ctx, id, version)
	require.True(t, ok)
	require.Empty(t, old.ActivationID)
	require.NoError(t, registry.SetCurrent(ctx, id, version))
	require.NotEmpty(t, current())
	require.NotEqual(t, third, current())
}
