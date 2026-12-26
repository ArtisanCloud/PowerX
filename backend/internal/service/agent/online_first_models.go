package agent

import (
	"context"
	"strings"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/catalog"
	dbmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	ollamadriver "github.com/ArtisanCloud/PowerX/internal/server/ai/drivers/ollama"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/modeldiscovery"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
)

// TenantModelCatalog 在原有型号数组之外提供目录来源与供应商声明。
type TenantModelCatalog struct {
	Stale        bool                 `json:"stale,omitempty"`
	RefreshError string               `json:"refresh_error,omitempty"`
	Models       []string             `json:"models"`
	Source       string               `json:"catalog_source"`
	UpdatedAt    string               `json:"updated_at,omitempty"`
	URL          string               `json:"source,omitempty"`
	Items        []OnlineCatalogModel `json:"items,omitempty"`
}

// ModelCatalogForTenant 使用一次读取返回的型号和元数据，避免并发刷新时拼接不同连接的快照。
func (s *AgentSettingService) ModelCatalogForTenant(ctx context.Context, env string, tenant *string, modality, provider, app, baseURL string) (*TenantModelCatalog, error) {
	reg := catalog.GetGlobalAIRegister()
	provider = reg.CanonicalProvider(strings.TrimSpace(provider))
	app = strings.ToLower(strings.TrimSpace(app))
	modality = catalog.NormalizeModality(modality)
	out, err := s.modelCatalogEntries(ctx, env, tenant, modality, provider, app, baseURL)
	if err != nil {
		return nil, err
	}
	if out.Source == "online" {
		enrichVisionUsage(provider, out.Items)
	}
	enrichParameterProfiles(provider, out.Items)
	enrichImageOperations(reg, provider, app, modality, out.Items)
	return out, nil
}

// TextCatalogEntries reads the same saved connection without building the
// administration form's per-model parameter and media schemas on each chat.
func (s *AgentSettingService) TextCatalogEntries(ctx context.Context, env, tenant, provider, app string) ([]OnlineCatalogModel, error) {
	view, err := s.modelCatalogEntries(ctx, env, &tenant, "llm", provider, app, "")
	if err != nil {
		return nil, err
	}
	return view.Items, nil
}

func (s *AgentSettingService) modelCatalogEntries(ctx context.Context, env string, tenant *string, modality, provider, app, baseURL string) (*TenantModelCatalog, error) {
	reg := catalog.GetGlobalAIRegister()
	env = dbmodel.CanonicalAIEnvironment(env)
	out := &TenantModelCatalog{Models: []string{}, Source: "local"}
	switch {
	case provider == "ollama" && strings.TrimSpace(baseURL) != "":
		// An explicit instance address is an unsaved preview, never a cache key.
		baseURL = strings.TrimSpace(baseURL)
		models, err := ollamadriver.ListModels(ctx, baseURL, modality)
		if err != nil {
			return nil, err
		}
		out.Source, out.Models = "instance", models
	default:
		snapshot, err := s.tenantOnlineCatalog(ctx, env, tenant, modality, provider, app)
		if err != nil && dto.CodeOf(err) != "AI_MODEL_SYNC_UNSUPPORTED" {
			return nil, err
		}
		if snapshot != nil {
			out.Source, out.UpdatedAt, out.URL = "online", snapshot.UpdatedAt, snapshot.Source
			out.Stale, out.RefreshError = snapshot.Stale, snapshot.RefreshError
			for _, entry := range snapshot.Models {
				if entry.ID == "" || entry.ID == "*" || strings.HasPrefix(entry.ID, ConnectionMarker) {
					continue
				}
				if provider == "ollama" && !containsModality(entry.ReportedModalities, modality) {
					continue
				}
				out.Models = append(out.Models, entry.ID)
				out.Items = append(out.Items, entry)
			}
		} else if tenant != nil && *tenant != "" {
			// 无发现协议的连接（含 Azure deployment）仅保留租户已配置的型号。
			profiles, err := s.ListProfiles(ctx, env, tenant, modality)
			if err != nil {
				return nil, err
			}
			for _, profile := range profiles {
				if profile.TenantUUID == nil || *profile.TenantUUID != *tenant || reg.CanonicalProvider(profile.Provider) != provider {
					continue
				}
				scope, id := splitAppModel(reg, provider, profile.Model)
				if scope == app && id != "" && id != "*" {
					out.Models = appendUnique(out.Models, id)
				}
			}
		}
	}
	if out.Source != "online" {
		for _, id := range out.Models {
			out.Items = append(out.Items, OnlineCatalogModel{ID: id})
		}
	}
	return out, nil
}

// 生图选项直接来自可执行合同，不把 LLM 参数推测或旧在线快照当成生图 Schema。
func enrichImageOperations(reg *catalog.Registry, provider, app, modality string, entries []OnlineCatalogModel) {
	if modality != "image" {
		return
	}
	for i := range entries {
		model := reg.ProtocolModel(modality, provider, app, entries[i].ID)
		if model != nil {
			if operation, ok := model.Operations[catalog.ImageGeneration]; ok {
				entries[i].Operations = map[string]catalog.MediaOperation{catalog.ImageGeneration: operation}
			}
		}
	}
}

// TenantModelManifest 不向全局目录添加租户型号；只在当前连接目录内解析驱动参数。
func (s *AgentSettingService) TenantModelManifest(ctx context.Context, env string, tenant *string, modality, provider, model string) (*catalog.ModelManifest, error) {
	if err := s.ensureTenantModelExists(ctx, env, tenant, modality, provider, model); err != nil {
		return nil, err
	}
	reg := catalog.GetGlobalAIRegister()
	provider = reg.CanonicalProvider(provider)
	app, id := splitAppModel(reg, provider, model)
	manifest := reg.ProtocolModel(modality, provider, app, id)
	if manifest == nil {
		return nil, &dto.AppError{HTTPCode: 422, Code: "AI_DRIVER_UNSUPPORTED", Message: "AI_DRIVER_UNSUPPORTED"}
	}
	return manifest, nil
}

func modalityForMediaCapability(capability string) string {
	switch capability {
	case catalog.VisionUnderstanding:
		return "vlm"
	case catalog.ImageGeneration:
		return "image"
	case catalog.SpeechSynthesis:
		return "audio_tts"
	case catalog.VideoGeneration:
		return "video"
	}
	return ""
}

// MediaModelsForTenant 让服务能力目录使用与设置页相同的租户在线型号来源。
func (s *AgentSettingService) MediaModelsForTenant(ctx context.Context, env string, tenant *string, provider, app, capability string) ([]catalog.MediaModel, error) {
	reg := catalog.GetGlobalAIRegister()
	providers := reg.Providers("")
	if provider != "" {
		providers = []catalog.ProviderItem{{ID: reg.CanonicalProvider(provider)}}
	}
	type profileKey struct{ provider, modality, model string }
	var configured map[profileKey]bool
	result := []catalog.MediaModel{}
	for _, p := range providers {
		if _, online := modeldiscovery.ProviderSpec(p.ID); !online {
			if tenant == nil || *tenant == "" {
				continue
			}
			if configured == nil {
				profiles, err := s.ListProfiles(ctx, env, tenant, "vlm", "image", "audio_tts", "video")
				if err != nil {
					return nil, err
				}
				configured = make(map[profileKey]bool, len(profiles))
				for _, profile := range profiles {
					if profile.TenantUUID != nil && *profile.TenantUUID == *tenant {
						configured[profileKey{reg.CanonicalProvider(profile.Provider), profile.Modality, profile.Model}] = true
					}
				}
			}
			for _, model := range reg.MediaModels(p.ID, app, capability) {
				id := model.Model.ID
				if id == "" || id == "*" {
					continue
				}
				if model.App != "" {
					id = model.App + ":" + id
				}
				if configured[profileKey{p.ID, model.Modality, id}] {
					result = append(result, model)
				}
			}
			continue
		}
		manifest, ok := reg.Manifest(p.ID)
		if !ok {
			continue
		}
		modalities := []string{"vlm", "image", "audio_tts", "video"}
		if capability != "" {
			modalities = []string{modalityForMediaCapability(capability)}
		}
		for _, modality := range modalities {
			if modality == "" || manifest.Drivers[modality] == "" {
				continue
			}
			view, err := s.ModelCatalogForTenant(ctx, env, tenant, modality, p.ID, app, "")
			if err != nil {
				// 没有配置的供应商没有可查询的在线型号；不能回填本地示例。
				if dto.CodeOf(err) == "AI_SETTINGS_PROVIDER_NOT_CONFIGURED" {
					continue
				}
				return nil, err
			}
			for _, entry := range view.Items {
				model := reg.ProtocolModel(modality, p.ID, app, entry.ID)
				if model == nil || len(model.Operations) == 0 {
					continue
				}
				model.Tags = append([]string{}, model.Tags...)
				var vision *catalog.VisionUsage
				if containsModality(entry.ReportedModalities, modality) {
					model.Tags = append(model.Tags, "provider-usage")
				}
				if modality == "vlm" {
					vision = entry.Vision
				}
				result = append(result, catalog.MediaModel{Provider: p.ID, App: app, Modality: modality, Model: *model, Vision: vision, Discovered: view.Source == "online"})
			}
		}
	}
	return result, nil
}
