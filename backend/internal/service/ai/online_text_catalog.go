package ai

import (
	"context"
	"sort"
	"strings"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/catalog"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/modeldiscovery"
	agent "github.com/ArtisanCloud/PowerX/internal/service/agent"
)

// primaryTextModels supplies both the plugin picker and the unbound invocation path.
// Model IDs are exact upstream strings. Only provider aliases are canonicalized.
// Named connections and explicit protocol bindings are resolved separately.
func (s *Service) primaryTextModels(ctx context.Context, env, tenant, filter string) ([]LLMModelItem, error) {
	reg := s.catalog
	if reg == nil {
		reg = catalog.GetGlobalAIRegister()
	}
	filter = normalizeProviderKey(reg, filter)
	creds, err := s.settings.ListCredentials(ctx, env, &tenant)
	if err != nil {
		return nil, err
	}
	profiles, err := s.profiles.ListByEquivalentScope(ctx, env, &tenant, "llm")
	if err != nil {
		return nil, err
	}
	saved := map[string]map[string]dbModelProfileView{}
	for _, row := range profiles {
		if row.TenantUUID == nil || *row.TenantUUID != tenant {
			continue
		}
		p := toProfileView(row)
		provider := normalizeProviderKey(reg, p.Provider)
		if saved[provider] == nil {
			saved[provider] = map[string]dbModelProfileView{}
		}
		saved[provider][p.Model] = p
	}

	items := []LLMModelItem{}
	seen := map[string]bool{}
	for _, credential := range creds {
		provider := normalizeProviderKey(reg, credential.Provider)
		if provider == "" || filter != "" && filter != provider || seen[provider] {
			continue
		}
		seen[provider] = true
		_, discoverable := modeldiscovery.ProviderSpec(provider)
		var healthy, checked bool
		add := func(model, label string, confirmed bool) {
			if model == "" || model == "*" || strings.HasPrefix(model, agent.ConnectionMarker) {
				return
			}
			profile, configured := saved[provider][model]
			if !configured && !confirmed {
				return
			}
			// A gateway may reuse a built-in media ID for its own text model.
			// The online declaration or the tenant's explicit selection wins.
			caps := []string{textGenerationCapability}
			if !discoverable {
				var ok bool
				caps, ok = textModelProfileCapabilities(reg, profile)
				if !ok {
					return
				}
			}
			source, available := "tenant_profile", true
			if !configured {
				if !checked {
					healthy, checked = s.allowUnprofiled(ctx, env, tenant, "llm", provider), true
				}
				source, available = "provider_catalog", healthy
			}
			if profile.Label != "" {
				label = profile.Label
			}
			if strings.TrimSpace(label) == "" {
				label = model
			}
			items = append(items, LLMModelItem{
				ModelKey: agent.ConnectionKey(provider, "", "", model), Provider: provider, Model: model, Label: label,
				Modality: "llm", Capabilities: caps, Source: source, Configured: available,
				ProfileConfigured: configured, Defaults: profile.Defaults, Tags: profile.Tags,
			})
		}
		if !discoverable {
			// Deployment-only protocols have no enumeration API. Never invent models.
			for id := range saved[provider] {
				add(id, "", false)
			}
			continue
		}
		manifest, ok := reg.Manifest(provider)
		if !ok || manifest.Drivers["llm"] == "" {
			continue
		}
		apps := []string{""}
		if len(manifest.Apps) != 0 {
			apps = nil
			for name := range manifest.Apps {
				apps = append(apps, name)
			}
			sort.Strings(apps)
		}
		for _, app := range apps {
			entries, err := s.settings.TextCatalogEntries(ctx, env, tenant, provider, app)
			if err != nil {
				// An unavailable connection must not hide an independent gateway.
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if catalogConnectionFailure(err) {
					continue
				}
				return nil, err
			}
			for _, entry := range entries {
				if entry.ID == "" || entry.ID == "*" || entry.ExcludesText() {
					continue
				}
				id := entry.ID
				if app != "" {
					id = app + ":" + id
				}
				add(id, entry.Label, entry.ConfirmsText())
			}
		}
	}
	return items, nil
}

func (s *Service) primaryTextDefaults(ctx context.Context, env, tenant, provider, model string) (map[string]any, error) {
	items, err := s.primaryTextModels(ctx, env, tenant, provider)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if item.Model == model && item.Configured {
			return item.Defaults, nil
		}
	}
	return nil, ErrModelNotConfigured
}
