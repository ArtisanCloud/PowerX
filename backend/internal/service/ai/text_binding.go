package ai

import (
	"context"
	"strings"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/catalog"
	aiconfig "github.com/ArtisanCloud/PowerX/internal/server/ai/drivers/config"
	agent "github.com/ArtisanCloud/PowerX/internal/service/agent"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
)

// Normalizes only public business parameter aliases. Address, auth and transport
// overrides cannot be passed through to the concrete client.
func (s *Service) boundTextConfig(ctx context.Context, tenant, env string, bound *catalog.MediaModel, inputs []ContentItem, params map[string]any) (*aiconfig.ModelConfig, string, error) {
	for _, item := range inputs {
		if (item.Type != "" && item.Type != "text") || item.URL != "" {
			return nil, "", MediaError(422, "AI_INPUT_UNSUPPORTED")
		}
	}
	system, prompt := BuildLLMPrompts(inputs)
	if strings.TrimSpace(prompt) == "" {
		return nil, "", ErrPromptRequired
	}
	values := map[string]any{}
	for key, value := range params {
		switch key {
		case "response_schema", "response_format", "strip_thinking":
			continue
		case "maxTokens":
			key = "max_tokens"
		case "topP":
			key = "top_p"
		}
		if _, exists := values[key]; exists {
			return nil, "", ErrInvalidLLMParams
		}
		values[key] = value
	}
	mc, err := s.settings.TextConfig(ctx, tenant, env, bound, values)
	if err != nil {
		return nil, "", err
	}
	mc.SystemPrompt = strings.TrimSpace(system)
	applyResponseSchema(mc, params)
	if _, ok := params["response_schema"]; ok && len(mc.ResponseSchema) == 0 {
		return nil, "", ErrInvalidLLMParams
	}
	if err = applyResponseFormat(mc, params); err != nil {
		return nil, "", err
	}
	return mc, prompt, nil
}

func (s *Service) textBindings(ctx context.Context, tenant, env, provider string, legacy []LLMModelItem) ([]LLMModelItem, error) {
	rows, err := s.settings.BindingModels(ctx, tenant, env, provider, "", "llm")
	if err != nil {
		return nil, err
	}
	// Legacy and managed entries may coexist for the same provider.
	// Keep a denied primary from masking an independent, valid second connection.
	allowed := map[string]bool{}
	for i := range legacy {
		p := normalizeProviderKey(s.catalog, legacy[i].Provider)
		if !legacy[i].Configured {
			continue
		}
		if _, checked := allowed[p]; !checked {
			allowed[p] = s.settings.CheckLegacyChat(ctx, tenant, env, p) == nil
		}
		legacy[i].Configured = allowed[p]
	}
	if len(rows) == 0 {
		return legacy, nil
	}
	needsProfiles := false
	primary, named := map[string]bool{}, map[string]bool{}
	for _, row := range rows {
		key := agent.ConnectionKey(row.Provider, "", row.App, row.Model.ID)
		if row.Binding.QuotaProfileID != "" {
			needsProfiles = true
		}
		if row.QualifiedKey == "" {
			primary[key] = true
		} else {
			named[key] = true
		}
	}
	gate, err := s.settings.LoadQuotaGate(ctx, tenant, env, needsProfiles)
	if err != nil {
		return nil, err
	}
	out := make([]LLMModelItem, 0, len(rows)+len(legacy))
	for _, item := range legacy {
		canonical := normalizeProviderKey(s.catalog, item.Provider)
		key := canonical + "/" + item.Model
		if primary[key] || strings.HasPrefix(item.Model, agent.ConnectionMarker) {
			continue
		}
		if named[key] {
			item.ModelKey = agent.ConnectionKey(canonical, agent.PrimaryConnectionUUID(tenant, env, canonical), "", item.Model)
		}
		out = append(out, item)
	}
	for _, row := range agent.MergeBindingModels(tenant, env, nil, rows) {
		if row.BindingError == "AI_MODEL_NOT_IN_ONLINE_CATALOG" || row.Model.ID == "*" {
			// Retain the binding in settings and in primary/named conflict checks only.
			continue
		}
		available := row.BindingError == "" && gate.Check(row.Binding) == nil
		out = append(out, LLMModelItem{ModelKey: row.ModelKey(), Modality: "llm", Capabilities: []string{textGenerationCapability}, Provider: row.Provider, Model: row.Model.ID, Label: row.Model.Label, Source: "tenant_profile", Configured: available, ProfileConfigured: true, Defaults: copyDefaults(row.Model.Defaults)})
	}
	return out, nil
}

// AI Settings v1 requires model_key == provider + "/" + model for these two
// providers. Use the connection-qualified selector as model, and label as display text.
func (s *Service) settingsTextCandidates(ctx context.Context, tenant, env, provider, app string, base []string, baseErr error) ([]SettingsCatalogModel, error) {
	var legacy []LLMModelItem
	for _, id := range base {
		legacy = append(legacy, LLMModelItem{Provider: provider, Model: id, Label: id, ModelKey: agent.ConnectionKey(provider, "", app, id), Configured: true})
	}
	items, err := s.textBindings(ctx, tenant, env, provider, legacy)
	if err != nil {
		return nil, err
	}
	if baseErr != nil && (len(items) == 0 || !catalogConnectionFailure(baseErr)) {
		return nil, baseErr
	}
	result := make([]SettingsCatalogModel, 0, len(items))
	for _, item := range items {
		if !item.Configured {
			continue
		}
		id := item.Model
		if app == "" {
			id = strings.TrimPrefix(item.ModelKey, provider+"/")
		}
		result = append(result, SettingsCatalogModel{Provider: provider, Model: id, Label: item.Label, ModelKey: item.ModelKey})
	}
	return result, nil
}
func catalogConnectionFailure(err error) bool {
	code := dto.CodeOf(err)
	return code == "AI_SETTINGS_PROVIDER_NOT_CONFIGURED" || strings.HasPrefix(code, "AI_MODEL_DISCOVERY_") || strings.HasPrefix(code, "AI_MODEL_SYNC_") || code == "AI_CONNECTION_DISABLED"
}
