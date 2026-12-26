package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/catalog"
	dbmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/modeldiscovery"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/modelparams"
	dbsetting "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/setting"
	settingrepo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/setting"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"github.com/ArtisanCloud/PowerX/pkg/utils"
	"github.com/ArtisanCloud/PowerX/pkg/utils/logger"
	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// OnlineModelSyncRequest 只接受受保护管理页的目录操作，不接受任意 HTTP 代理参数。
type OnlineModelDraftConnection struct {
	AnthropicVersion string `json:"anthropic_version"`
	AzureDeployment  string `json:"azure_deployment"`
	BaseURL          string `json:"base_url"`
	APIKey           string `json:"api_key"`
	AuthMode         string `json:"auth_mode"`
	Organization     string `json:"organization"`
}

type OnlineModelSyncRequest struct {
	connectionID   string                      // 只由受保护的绑定服务传入，不与外部草稿连接混用。
	Connection     *OnlineModelDraftConnection `json:"connection,omitempty"`
	Env            string                      `json:"env"`
	Provider       string                      `json:"provider"`
	App            string                      `json:"app"`
	Modality       string                      `json:"modality"`
	Action         string                      `json:"action"`
	Revision       string                      `json:"revision"`
	Models         []string                    `json:"models"`
	ConfirmUnknown bool                        `json:"confirm_unknown"`
}
type OnlineCatalogModel struct {
	Operations       map[string]catalog.MediaOperation `json:"operations,omitempty"`
	ParameterProfile *modelparams.Profile              `json:"parameter_profile,omitempty"`
	ID               string                            `json:"id"`
	Label            string                            `json:"label"`
	Modalities       []string                          `json:"modalities"`
	Match            string                            `json:"match"`
	ManualModalities []string                          `json:"manual_modalities"`
	// ReportedModalities 只表达供应商声明，不等于已有可执行媒体合同。
	ReportedModalities []string             `json:"reported_modalities"`
	InputModalities    []string             `json:"input_modalities,omitempty"`
	OutputModalities   []string             `json:"output_modalities,omitempty"`
	ManualConfirmed    bool                 `json:"manual_confirmed,omitempty"`
	ReviewRequired     bool                 `json:"review_required,omitempty"`
	Vision             *catalog.VisionUsage `json:"vision,omitempty"`
}
type OnlineModelCatalog struct {
	Stale          bool                 `json:"stale,omitempty"`
	RefreshError   string               `json:"refresh_error,omitempty"`
	Provider       string               `json:"provider"`
	Env            string               `json:"env"`
	App            string               `json:"app"`
	Protocol       string               `json:"protocol"`
	Source         string               `json:"source"`
	UpdatedAt      string               `json:"updated_at"`
	Revision       string               `json:"revision"`
	Models         []OnlineCatalogModel `json:"models"`
	CorrectedCount int                  `json:"corrected_count,omitempty"`
}
type storedOnlineCatalog struct {
	OnlineModelCatalog
	Fingerprint string `json:"connection_fingerprint"`
}

func onlineCatalogKey(env, provider, app string) string {
	digest := sha256.Sum256([]byte(env + "\x00" + provider + "\x00" + app))
	return "ai.online_models." + hex.EncodeToString(digest[:])
}
func connectionFingerprint(in modeldiscovery.Input) string {
	in.Timeout = 0 // 查询期限不是连接身份；调整期限不废弃同一账号的目录。
	raw, _ := json.Marshal(in)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func syncError(status int, code string) error { return modeldiscovery.Error(status, code, nil) }

// savedCatalogConnection 读取同一租户、环境、供应商的一份凭据快照。
func (s *AgentSettingService) savedCatalogConnection(ctx context.Context, env, tenant, provider string) (modeldiscovery.Input, error) {
	in := modeldiscovery.Input{Provider: provider}
	if s == nil || s.db == nil || tenant == "" || env == "" {
		return in, syncError(409, "AI_SETTINGS_PROVIDER_NOT_CONFIGURED")
	}
	in.Timeout = s.modelDiscoveryTimeout
	cred, err := s.credRepo.FindByEquivalentScopeNameProvider(ctx, env, &tenant, utils.Slug(env+"-"+provider), provider)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return in, syncError(409, "AI_SETTINGS_PROVIDER_NOT_CONFIGURED")
	}
	if err != nil {
		return in, syncError(503, "AI_DEPENDENCY_UNAVAILABLE")
	}
	if supportedConnection(provider) && cred.Data[policyField] != nil {
		view, err := describeConnection(tenant, cred)
		if err != nil {
			return in, err
		}
		if !view.Policy.Enabled {
			return in, syncError(409, "AI_SETTINGS_PROVIDER_NOT_CONFIGURED")
		}
	}
	mode, _ := cred.Data["auth_mode"].(string)
	if strings.EqualFold(mode, "tc3") || strings.EqualFold(mode, "aksk") {
		return in, syncError(422, "AI_MODEL_SYNC_UNSUPPORTED")
	}
	in.Endpoint, in.APIKey, err = s.resolveConnFromCredential(ctx, env, &tenant, provider, cred, "", "")
	if err != nil {
		return in, syncError(409, "AI_MODEL_DISCOVERY_CONFIG_INVALID")
	}
	// 兼容服务的 Key 可选；存在时仍从当前连接解封并传递，不能因 auth=none 丢弃。
	if provider == "openai_compatible" {
		if cred.Data["__sealed"] != nil {
			secret := map[string]any{}
			if err := s.tks.UnsealSensitive(ctx, cred.Env, tenant, cred.Data, &secret); err != nil {
				return in, syncError(409, "AI_MODEL_DISCOVERY_CONFIG_INVALID")
			}
			in.APIKey, _ = secret["api_key"].(string)
		} else {
			in.APIKey, _ = cred.Data["api_key"].(string)
		}
	}
	in.Organization, _ = cred.Data["organization"].(string)
	in.AnthropicVersion, _ = cred.Data["anthropic_version"].(string)
	if deployment, _ := cred.Data["azure_deployment"].(string); strings.TrimSpace(deployment) != "" {
		return in, syncError(422, "AI_MODEL_SYNC_UNSUPPORTED")
	}
	return in, nil
}

func decodeOnlineCatalog(item *dbsetting.TenantSetting) (*storedOnlineCatalog, error) {
	if item == nil {
		return nil, nil
	}
	var value storedOnlineCatalog
	if json.Unmarshal(item.ValueJSON, &value) != nil || value.Revision == "" || value.Models == nil {
		return nil, syncError(503, "AI_MODEL_SYNC_SNAPSHOT_INVALID")
	}
	return &value, nil
}

// Draft discovery never writes credentials or the active model profile.
func (s *AgentSettingService) onlineCatalogConnection(ctx context.Context, tenant string, in OnlineModelSyncRequest) (modeldiscovery.Input, error) {
	if in.connectionID != "" {
		return s.boundDiscovery(ctx, tenant, in.Env, in.Provider, in.connectionID)
	}
	if in.Connection == nil {
		return s.savedCatalogConnection(ctx, in.Env, tenant, in.Provider)
	}
	draft := in.Connection
	if strings.EqualFold(draft.AuthMode, "tc3") || strings.EqualFold(draft.AuthMode, "aksk") || strings.TrimSpace(draft.AzureDeployment) != "" {
		return modeldiscovery.Input{}, syncError(422, "AI_MODEL_SYNC_UNSUPPORTED")
	}
	base, err := ResolveFormBaseURL(in.Provider, draft.AuthMode, draft.BaseURL)
	if err != nil {
		return modeldiscovery.Input{}, connectionConfigError()
	}
	conn := modeldiscovery.Input{Provider: in.Provider, Endpoint: base, APIKey: strings.TrimSpace(draft.APIKey), Organization: strings.TrimSpace(draft.Organization), AnthropicVersion: strings.TrimSpace(draft.AnthropicVersion), Timeout: s.modelDiscoveryTimeout}
	// A blank secret can reuse only this provider's saved connection at the same origin/path.
	if conn.APIKey == "" {
		saved, e := s.savedCatalogConnection(ctx, in.Env, tenant, in.Provider)
		if e == nil && strings.TrimRight(saved.Endpoint, "/") == strings.TrimRight(base, "/") && saved.Organization == conn.Organization {
			conn.APIKey = saved.APIKey
			if conn.AnthropicVersion == "" {
				conn.AnthropicVersion = saved.AnthropicVersion
			}
		}
	}
	return conn, nil
}

// SyncOnlineModels 抓取完整清单后原子保存；不会写源码目录或改变任何活动模型。
func (s *AgentSettingService) SyncOnlineModels(ctx context.Context, tenant string, in OnlineModelSyncRequest) (*OnlineModelCatalog, error) {
	reg := catalog.GetGlobalAIRegister()
	in.Env = dbmodel.CanonicalAIEnvironment(in.Env)
	in.App = strings.TrimSpace(in.App)
	in.Modality = catalog.NormalizeModality(in.Modality)
	in.Provider = reg.CanonicalProvider(in.Provider)
	manifest, ok := reg.Manifest(in.Provider)
	if !ok || manifest == nil || in.Env == "" || len(in.Env) > 32 || strings.TrimSpace(tenant) == "" {
		return nil, syncError(422, "AI_MODEL_SYNC_REQUEST_INVALID")
	}
	if in.App != "" {
		if _, ok := manifest.Apps[in.App]; !ok {
			return nil, syncError(422, "AI_SETTINGS_APP_INVALID")
		}
	} else if len(manifest.Apps) > 0 {
		return nil, syncError(422, "AI_SETTINGS_APP_REQUIRED")
	}
	if _, ok := modeldiscovery.ProviderSpec(in.Provider); !ok {
		return nil, syncError(422, "AI_MODEL_SYNC_UNSUPPORTED")
	}
	if in.Action != "refresh" && in.Action != "assign" && in.Action != "unassign" {
		return nil, syncError(422, "AI_MODEL_SYNC_REQUEST_INVALID")
	}
	if in.Action != "refresh" && (in.Revision == "" || len(in.Models) != 1 || (in.Modality != "llm" && in.Modality != "embedding") || manifest.Drivers[in.Modality] == "") {
		return nil, syncError(422, "AI_MODEL_SYNC_ASSIGNMENT_INVALID")
	}
	if in.Action == "assign" && !in.ConfirmUnknown {
		return nil, syncError(422, "AI_MODEL_SYNC_CONFIRMATION_REQUIRED")
	}
	conn, err := s.onlineCatalogConnection(ctx, tenant, in)
	if err != nil {
		return nil, err
	}
	fingerprint := connectionFingerprint(conn)
	var remote *modeldiscovery.Result
	if in.Action == "refresh" {
		remote, err = modeldiscovery.Fetch(ctx, conn)
		if err != nil {
			details := dto.DetailsOf(err)
			logger.WarnF(ctx, "[ai.settings] online model discovery failed tenant=%s env=%s provider=%s code=%s source=%v upstream_status=%v upstream_reason=%v", tenant, in.Env, in.Provider, dto.CodeOf(err), details["source"], details["upstream_status"], details["upstream_reason"])
			return nil, err
		}
	}
	var saved storedOnlineCatalog
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		repo := settingrepo.NewTenantSettingRepository(tx)
		scope := boundCatalogScope(tenant, in.Env, in.Provider, in.App, in.connectionID)
		key := onlineCatalogKey(in.Env, in.Provider, scope)
		item, e := findOnlineCatalogSetting(ctx, repo, tenant, in.Env, in.Provider, scope, true)
		if e != nil {
			return e
		}
		previous, e := decodeOnlineCatalog(item)
		if e != nil {
			return e
		}
		// 连接在抓取期间被改动，不能把旧账号的清单写入新连接。
		if in.Connection == nil {
			current, e := NewAgentSettingService(tx).onlineCatalogConnection(ctx, tenant, in)
			if e != nil {
				return e
			}
			if connectionFingerprint(current) != fingerprint {
				return syncError(409, "AI_MODEL_SYNC_CONNECTION_CHANGED")
			}
		}
		if in.Action == "refresh" {
			saved = storedOnlineCatalog{OnlineModelCatalog: OnlineModelCatalog{Provider: in.Provider, Env: in.Env, App: in.App, Protocol: remote.Protocol, Source: remote.Source, UpdatedAt: time.Now().UTC().Format(time.RFC3339), Models: []OnlineCatalogModel{}}, Fingerprint: fingerprint}
			manual := map[string]OnlineCatalogModel{}
			if previous != nil && previous.Fingerprint == fingerprint {
				for _, m := range previous.Models {
					manual[m.ID] = m
				}
			}
			for _, m := range remote.Models {
				if m.ID == "" || m.ID == "*" || strings.HasPrefix(m.ID, ConnectionMarker) {
					continue
				}
				entry := manual[m.ID]
				entry.ID, entry.Label, entry.ReportedModalities = m.ID, m.Label, m.Modalities
				entry.InputModalities, entry.OutputModalities = m.InputModalities, m.OutputModalities
				entry.ParameterProfile = m.ParameterProfile
				entry, corrected := classifyOnlineModel(reg, manifest, in.Provider, in.App, entry)
				if corrected {
					saved.CorrectedCount++
				}
				saved.Models = append(saved.Models, entry)
			}
		} else {
			if previous == nil || previous.Fingerprint != fingerprint || previous.Revision != in.Revision {
				return syncError(409, "AI_MODEL_SYNC_STALE")
			}
			saved = *previous
			saved.CorrectedCount = 0
			for i, entry := range saved.Models {
				classified, corrected := classifyOnlineModel(reg, manifest, in.Provider, in.App, entry)
				saved.Models[i] = classified
				if corrected {
					saved.CorrectedCount++
				}
			}
			requested := map[string]bool{}
			for _, id := range in.Models {
				requested[id] = true
			}
			for i := range saved.Models {
				entry := &saved.Models[i]
				if !requested[entry.ID] {
					continue
				}
				if len(entry.Modalities) > 0 {
					return syncError(422, "AI_MODEL_SYNC_ASSIGNMENT_INVALID")
				}
				if in.Action == "unassign" {
					if !containsModality(entry.ManualModalities, in.Modality) {
						return syncError(422, "AI_MODEL_SYNC_ASSIGNMENT_INVALID")
					}
					entry.ManualModalities = []string{}
					entry.ManualConfirmed, entry.ReviewRequired, entry.Match = false, false, "unmatched"
				} else {
					if len(entry.ReportedModalities) > 0 && !containsModality(entry.ReportedModalities, in.Modality) {
						return syncError(422, "AI_MODEL_SYNC_ASSIGNMENT_INVALID")
					}
					entry.ManualModalities = []string{in.Modality}
					entry.ManualConfirmed, entry.ReviewRequired, entry.Match = true, false, "manual"
				}
				delete(requested, entry.ID)
			}
			if len(requested) > 0 {
				return syncError(422, "AI_MODEL_SYNC_ASSIGNMENT_INVALID")
			}
		}
		saved.Env = in.Env
		saved.Revision = uuid.NewString()
		raw, e := json.Marshal(saved)
		if e != nil {
			return e
		}
		if e = repo.Upsert(ctx, &dbsetting.TenantSetting{TenantUUID: tenant, Key: key, ValueJSON: datatypes.JSON(raw), Group: "ai", Description: stringPointer("供应商在线模型清单；不含连接密钥"), Editable: false}); e != nil {
			return e
		}
		// 从存储回读，避免把内存中的结果误当成保存完成。
		readback, e := repo.GetByTenantAndKey(ctx, tenant, key)
		if e != nil {
			return e
		}
		authoritative, e := decodeOnlineCatalog(readback)
		if e != nil {
			return e
		}
		if authoritative == nil || authoritative.Revision != saved.Revision {
			return syncError(503, "AI_MODEL_SYNC_SAVE_FAILED")
		}
		saved = *authoritative
		return nil
	})
	if err != nil {
		return nil, err
	}
	logger.InfoF(ctx, "[ai.model_catalog] action=%s tenant=%s env=%s provider=%s app=%s models=%d actor_member=%d revision=%s", in.Action, tenant, in.Env, in.Provider, in.App, len(saved.Models), reqctx.GetMemberID(ctx), saved.Revision)
	enrichVisionUsage(in.Provider, saved.Models)
	return &saved.OnlineModelCatalog, nil
}

func appendUnique(values []string, value string) []string {
	for _, v := range values {
		if v == value {
			return values
		}
	}
	return append(values, value)
}

func (s *AgentSettingService) ensureTenantModelExists(ctx context.Context, env string, tenant *string, mod, provider, model string) error {
	reg := catalog.GetGlobalAIRegister()
	provider = reg.CanonicalProvider(provider)
	app, id := splitAppModel(reg, provider, model)
	if id == "" || id == "*" {
		return syncError(422, "AI_MODEL_NOT_IN_ONLINE_CATALOG")
	}
	if _, supported := modeldiscovery.ProviderSpec(provider); !supported || tenant == nil || s == nil || s.db == nil {
		return ensureModelExists(mod, provider, model)
	}
	snapshot, err := s.tenantOnlineCatalog(ctx, env, tenant, mod, provider, app)
	if dto.CodeOf(err) == "AI_MODEL_SYNC_UNSUPPORTED" {
		return ensureModelExists(mod, provider, model)
	}
	if err != nil {
		return err
	}
	for _, entry := range snapshot.Models {
		if entry.ID != id {
			continue
		}
		if mod == "llm" && entry.ExcludesText() {
			return syncError(422, "AI_MODEL_CAPABILITY_UNSUPPORTED")
		}
		if mod == "vlm" {
			usage := resolveVisionUsage(provider, entry)
			if usage.Status == "unsupported" {
				return &dto.AppError{HTTPCode: 422, Code: usage.Reason, Message: usage.Reason, Details: map[string]any{"provider": provider, "model": id, "modality": mod, "vision": usage}}
			}
		}
		if manifest, ok := reg.Manifest(provider); ok && manifest.Drivers[mod] != "" {
			return nil
		}
		return syncError(422, "AI_DRIVER_UNSUPPORTED")
	}
	return syncError(422, "AI_MODEL_NOT_IN_ONLINE_CATALOG")
}

func stringPointer(value string) *string { return &value }
