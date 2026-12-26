package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/catalog"
	dbmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/drivers/config"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/protocol"
	model "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/ai"
	repository "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/ai"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"gorm.io/gorm"
)

const ConnectionMarker = "~px~"

type BindingScope struct {
	Provider       string `json:"provider"`
	ConnectionUUID string `json:"connection_uuid"`
	App            string `json:"app"`
	Modality       string `json:"modality"`
}
type BindingInput struct {
	BindingScope
	ConnectionVersion string          `json:"connection_version"`
	Model             string          `json:"model"`
	Version           int64           `json:"version"`
	Enabled           bool            `json:"enabled"`
	Policy            protocol.Policy `json:"policy"`
	Defaults          map[string]any  `json:"defaults"`
}
type BindingView struct {
	BindingInput
	BindingUUID  string                 `json:"binding_uuid,omitempty"`
	ModelKey     string                 `json:"model_key"`
	Effective    protocol.Policy        `json:"effective"`
	Operation    catalog.MediaOperation `json:"operation"`
	Discovered   bool                   `json:"discovered"`
	ConfigDigest string                 `json:"config_digest"`
	ReasonCode   string                 `json:"reason_code,omitempty"`
}
type BindingCandidate struct {
	ID       string           `json:"id"`
	Label    string           `json:"label"`
	Reported []string         `json:"reported_modalities,omitempty"`
	Preset   *protocol.Policy `json:"preset,omitempty"`
}
type ConnectionCatalog struct {
	Stale        bool               `json:"stale,omitempty"`
	RefreshError string             `json:"refresh_error,omitempty"`
	Connection   ConnectionView     `json:"connection"`
	UpdatedAt    string             `json:"updated_at,omitempty"`
	Models       []BindingCandidate `json:"models"`
	Bindings     []BindingView      `json:"bindings"`
}

func boundCatalogScope(tenant, env, provider, app, id string) string {
	if id == "" || id == PrimaryConnectionUUID(tenant, env, provider) {
		return app
	}
	return ConnectionMarker + id + "/" + app
}

func (scope BindingScope) validate(tenant, env string) error {
	if err := checkScope(tenant, env, scope.Provider); err != nil {
		return err
	}
	m, _ := catalog.GetGlobalAIRegister().Manifest(scope.Provider)
	if m == nil || !slices.Contains([]string{"llm", "vlm", "image", "audio_tts"}, scope.Modality) || !slices.Contains([]string{"openai", "openai_compatible"}, m.Drivers[scope.Modality]) {
		return syncError(422, "AI_DRIVER_UNSUPPORTED")
	}
	if _, ok := m.Apps[scope.App]; !ok && (scope.App != "" || len(m.Apps) != 0) {
		return syncError(422, "AI_SETTINGS_APP_INVALID")
	}
	_, err := credName(tenant, env, scope.Provider, scope.ConnectionUUID)
	return err
}

// ConnectionKey 对额外连接始终使用限定键。原始 model ID 内的斜线不拆分或改写。
func ConnectionKey(provider, id, app, native string) string {
	if app != "" {
		native = app + ":" + native
	}
	if id != "" {
		native = ConnectionMarker + id + "/" + native
	}
	return provider + "/" + native
}

type catalogReadMode uint8

const (
	cachedCatalog  catalogReadMode = iota // Checks and persistence must not perform network I/O.
	currentCatalog                        // First use or expiration.
	refreshCatalog                        // Explicit admin action.
)

func (s *AgentSettingService) savedConnectionModels(ctx context.Context, tenant, env string, scope BindingScope, view ConnectionView, credential *dbmodel.AIProviderCredential, mode catalogReadMode) (*OnlineModelCatalog, error) {
	request := OnlineModelSyncRequest{Env: env, Provider: scope.Provider, App: scope.App, Modality: scope.Modality, Action: "refresh", connectionID: scope.ConnectionUUID}
	if mode == refreshCatalog {
		return s.SyncOnlineModels(ctx, tenant, request)
	}
	if mode == currentCatalog && view.Policy.Enabled {
		conn, err := s.discoveryInput(ctx, tenant, view, credential)
		if err != nil {
			return nil, err
		}
		snapshot, err := s.readConnectionCatalog(ctx, tenant, request, conn)
		if dto.CodeOf(err) == "AI_MODEL_SYNC_CONNECTION_CHANGED" {
			return nil, nil
		}
		return snapshot, err
	}
	key := boundCatalogScope(tenant, env, scope.Provider, scope.App, scope.ConnectionUUID)
	item, err := findOnlineCatalogSetting(ctx, s.settingRepo, tenant, env, scope.Provider, key, false)
	if err != nil {
		return nil, err
	}
	stored, err := decodeOnlineCatalog(item)
	if err != nil || stored == nil {
		return nil, err
	}
	conn, err := s.discoveryInput(ctx, tenant, view, credential)
	if err != nil {
		return nil, err
	}
	if stored.Fingerprint != connectionFingerprint(conn) {
		return nil, nil
	}
	return &stored.OnlineModelCatalog, nil
}

func bindingFromRow(r model.ModelBinding, view ConnectionView) (BindingInput, error) {
	in := BindingInput{BindingScope: BindingScope{r.Provider, r.ConnectionUUID, r.App, r.Modality}, ConnectionVersion: view.Version, Model: r.Model, Version: r.Version, Enabled: r.Enabled, Defaults: r.Defaults}
	if json.Unmarshal(r.Policy, &in.Policy) != nil {
		return in, configProblem(protocol.Invalid("policy"))
	}
	return in, nil
}

func resolveBinding(in BindingInput, view ConnectionView) (BindingView, error) {
	result := BindingView{BindingInput: in, ModelKey: ConnectionKey(in.Provider, view.UUID, in.App, in.Model)}
	if in.ConnectionVersion != view.Version {
		return result, syncError(409, "AI_CONNECTION_VERSION_CONFLICT")
	}
	if in.Model == "" || in.Model == "*" || strings.TrimSpace(in.Model) != in.Model || strings.HasPrefix(in.Model, ConnectionMarker) || strings.ContainsAny(in.Model, "\x00\r\n") || len(result.ModelKey) > 256 || in.Version < 0 {
		return result, configProblem(protocol.Invalid("model"))
	}
	policy, err := protocol.Resolve(in.Modality, in.Policy, view.Policy)
	if err != nil {
		return result, configProblem(err)
	}
	op := catalog.BoundOperation(in.Modality, policy)
	if field, reason := catalog.ValidateMediaParameters(op, in.Defaults); reason != "" {
		return result, &dto.AppError{HTTPCode: 422, Code: "AI_MODEL_DEFAULTS_INVALID", Message: "AI_MODEL_DEFAULTS_INVALID", Details: map[string]any{"parameter": field, "reason": reason}}
	}
	if voice, _ := in.Defaults["voice"].(string); in.Modality == "audio_tts" && !protocol.ValidVoice(voice) {
		return result, configProblem(protocol.Invalid("voice"))
	}
	if in.Defaults["background"] == "transparent" && in.Defaults["format"] != "png" && in.Defaults["format"] != "webp" {
		return result, configProblem(protocol.Invalid("background"))
	}
	result.Effective = policy
	result.Operation = op
	result.ConfigDigest = protocol.Digest([]any{in, policy})
	return result, nil
}

func (v BindingView) execution() *protocol.Execution {
	return &protocol.Execution{ConnectionUUID: v.ConnectionUUID, ConnectionVersion: v.ConnectionVersion, BindingUUID: v.BindingUUID, Version: v.Version, ConfigDigest: v.ConfigDigest, Provider: v.Provider, Model: v.Model, App: v.App, Modality: v.Modality, Policy: v.Effective}
}

func (s *AgentSettingService) ConnectionCatalog(ctx context.Context, tenant, env string, scope BindingScope, refresh bool) (*ConnectionCatalog, error) {
	mode := currentCatalog
	if refresh {
		mode = refreshCatalog
	}
	return s.connectionCatalog(ctx, tenant, env, scope, mode)
}

func (s *AgentSettingService) connectionCatalog(ctx context.Context, tenant, env string, scope BindingScope, mode catalogReadMode) (*ConnectionCatalog, error) {
	env = dbmodel.CanonicalAIEnvironment(env)
	if err := scope.validate(tenant, env); err != nil {
		return nil, err
	}
	view, credential, err := s.connection(ctx, tenant, env, scope.Provider, scope.ConnectionUUID)
	if err != nil {
		return nil, err
	}
	out := &ConnectionCatalog{Connection: view, Models: []BindingCandidate{}, Bindings: []BindingView{}}
	if view.Policy.Enabled || mode == refreshCatalog {
		snapshot, err := s.savedConnectionModels(ctx, tenant, env, scope, view, credential, mode)
		if err != nil {
			return nil, err
		}
		if snapshot != nil {
			for _, entry := range snapshot.Models {
				if entry.ID == "" || entry.ID == "*" || strings.HasPrefix(entry.ID, ConnectionMarker) {
					continue
				}
				candidate := BindingCandidate{ID: entry.ID, Label: entry.Label, Reported: entry.ReportedModalities}
				if scope.Modality == "image" {
					m := catalog.GetGlobalAIRegister().ProtocolModel("image", scope.Provider, scope.App, entry.ID)
					if m != nil {
						if op, ok := m.Operations[catalog.ImageGeneration]; ok && op.Driver == "openai" && op.EditProtocol != "" {
							preset := catalog.ImagePreset(op)
							candidate.Preset = &preset
						}
					}
				}
				out.Models = append(out.Models, candidate)
			}
			out.UpdatedAt, out.Stale, out.RefreshError = snapshot.UpdatedAt, snapshot.Stale, snapshot.RefreshError
		}
	}
	byID := map[string]bool{}
	for _, entry := range out.Models {
		byID[entry.ID] = true
	}
	rows, err := repository.NewModelBindingRepository(s.db).List(ctx, tenant, env, scope.Provider, scope.ConnectionUUID, scope.Modality)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.App != scope.App {
			continue
		}
		input, err := bindingFromRow(row, view)
		if err != nil {
			return nil, err
		}
		result, err := resolveBinding(input, view)
		if err != nil {
			result.ReasonCode = dto.CodeOf(err)
		}
		result.BindingUUID = row.UUID.String()
		result.Discovered = byID[row.Model]
		if !result.Discovered && result.ReasonCode == "" {
			result.ReasonCode = "AI_MODEL_NOT_IN_ONLINE_CATALOG"
		}
		out.Bindings = append(out.Bindings, result)
	}
	return out, nil
}

// CheckBinding 对应免费参数检查，只读当前连接的权威快照。
func (s *AgentSettingService) CheckBinding(ctx context.Context, tenant, env string, in BindingInput) (BindingView, error) {
	env = dbmodel.CanonicalAIEnvironment(env)
	if err := in.BindingScope.validate(tenant, env); err != nil {
		return BindingView{}, err
	}
	view, credential, err := s.connection(ctx, tenant, env, in.Provider, in.ConnectionUUID)
	if err != nil {
		return BindingView{}, err
	}
	if in.Defaults == nil {
		in.Defaults = map[string]any{}
	}
	result, err := resolveBinding(in, view)
	if err != nil {
		return result, err
	}
	snapshot, err := s.savedConnectionModels(ctx, tenant, env, in.BindingScope, view, credential, cachedCatalog)
	if err != nil {
		return result, err
	}
	if snapshot != nil {
		for _, entry := range snapshot.Models {
			if entry.ID == in.Model {
				if in.Enabled && in.Modality == "llm" && entry.ExcludesText() || in.Modality == "vlm" && resolveVisionUsage("", entry).Status == "unsupported" {
					return result, syncError(422, "AI_MODEL_CAPABILITY_UNSUPPORTED")
				}
				result.Discovered = true
				break
			}
		}
	}
	if !result.Discovered && (in.Enabled || in.Version == 0) {
		return result, syncError(422, "AI_MODEL_NOT_IN_ONLINE_CATALOG")
	}
	return result, nil
}

func (s *AgentSettingService) SaveBinding(ctx context.Context, tenant, env string, in BindingInput) (BindingView, error) {
	env = dbmodel.CanonicalAIEnvironment(env)
	var saved BindingView
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		scoped := NewAgentSettingService(tx)
		checked, err := scoped.CheckBinding(ctx, tenant, env, in)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(in.Policy)
		if err != nil {
			return configProblem(protocol.Invalid("policy"))
		}
		row := model.ModelBinding{TenantUUID: tenant, Env: env, Provider: in.Provider, ConnectionUUID: in.ConnectionUUID, App: in.App, Model: in.Model, Modality: in.Modality, Version: in.Version, Policy: raw, Defaults: checked.Defaults, Enabled: in.Enabled}
		err = repository.NewModelBindingRepository(tx).Save(ctx, &row)
		if errors.Is(err, repository.ErrBindingConflict) {
			return syncError(409, "AI_BINDING_VERSION_CONFLICT")
		}
		if err != nil {
			return err
		}
		readback, err := scoped.connectionCatalog(ctx, tenant, env, in.BindingScope, cachedCatalog)
		if err != nil {
			return err
		}
		for _, v := range readback.Bindings {
			if v.Model == in.Model && v.Version == row.Version && v.ConnectionVersion == in.ConnectionVersion {
				saved = v
				return nil
			}
		}
		return syncError(409, "AI_BINDING_VERSION_CONFLICT")
	})
	return saved, err
}

// BindingModels 使用连接自己的目录、授权作用域和协议解析结果；禁用或失效的绑定也保留以阻止旧配置回退。
func (s *AgentSettingService) BindingModels(ctx context.Context, tenant, env, provider, app, modality string) ([]catalog.MediaModel, error) {
	env = dbmodel.CanonicalAIEnvironment(env)
	if provider != "" && !supportedConnection(provider) {
		return nil, nil
	}
	rows, err := repository.NewModelBindingRepository(s.db).List(ctx, tenant, env, provider, "", modality)
	if err != nil {
		return nil, err
	}
	return s.resolveBindingRows(ctx, tenant, env, app, modality, rows)
}

// 同一份解析逻辑用于全量目录及按选择器查询的单次执行。
func (s *AgentSettingService) resolveBindingRows(ctx context.Context, tenant, env, app, modality string, rows []model.ModelBinding) ([]catalog.MediaModel, error) {
	type source struct {
		view   ConnectionView
		seen   map[string]OnlineCatalogModel
		reason string
	}
	sources := map[string]source{}
	result := []catalog.MediaModel{}
	for _, r := range rows {
		if app != "" && app != r.App || modality == "" && r.Modality == "llm" {
			continue
		}
		capability := map[string]string{"image": catalog.ImageGeneration, "audio_tts": catalog.SpeechSynthesis, "vlm": catalog.VisionUnderstanding, "llm": "text_generation"}[r.Modality]
		if capability == "" {
			continue
		}
		scope := BindingScope{r.Provider, r.ConnectionUUID, r.App, r.Modality}
		key := r.Provider + "\x00" + r.ConnectionUUID + "\x00" + r.App
		src, ok := sources[key]
		if !ok {
			var err error
			src.seen = map[string]OnlineCatalogModel{}
			var credential *dbmodel.AIProviderCredential
			src.view, credential, err = s.connection(ctx, tenant, env, r.Provider, r.ConnectionUUID)
			if err == nil {
				var snapshot *OnlineModelCatalog
				snapshot, err = s.savedConnectionModels(ctx, tenant, env, scope, src.view, credential, currentCatalog)
				if err == nil && snapshot != nil {
					for _, entry := range snapshot.Models {
						src.seen[entry.ID] = entry
					}
				}
			}
			if err != nil {
				src.reason = dto.CodeOf(err)
				if src.reason == "" {
					return nil, err
				}
			}
			sources[key] = src
		}
		in, e := bindingFromRow(r, src.view)
		// Keep malformed saved declarations unavailable, without reviving old
		// defaults or hiding unrelated gateways from the same catalog.
		resolved := BindingView{BindingInput: in}
		if e == nil {
			resolved, e = resolveBinding(in, src.view)
		}
		entry, found := src.seen[r.Model]
		reason := src.reason
		if reason == "" {
			switch {
			case !r.Enabled:
				reason = "AI_MODEL_DISABLED"
			case !src.view.Policy.Enabled:
				reason = "AI_CONNECTION_DISABLED"
			case e != nil:
				reason = dto.CodeOf(e)
			case !found:
				reason = "AI_MODEL_NOT_IN_ONLINE_CATALOG"
			case r.Modality == "llm" && entry.ExcludesText(), r.Modality == "vlm" && resolveVisionUsage("", entry).Status == "unsupported":
				reason = "AI_MODEL_CAPABILITY_UNSUPPORTED"
			}
		}
		resolved.BindingUUID = r.UUID.String()
		plan := resolved.execution()
		plan.MaxRequestBytes = src.view.Policy.MaxRequestBytes
		plan.QuotaProfileID = src.view.Policy.QuotaProfileID
		op := resolved.Operation
		if op.InputTypes == nil {
			op = catalog.MediaOperation{Driver: "openai", InputTypes: []string{}, Parameters: map[string]catalog.ParameterSchema{}}
		}
		label := r.Model
		if src.view.Policy.Name != "" {
			label += " · " + src.view.Policy.Name
		}
		m := catalog.MediaModel{Provider: r.Provider, Modality: r.Modality, App: r.App, ConnectionUUID: r.ConnectionUUID, Binding: plan, BindingError: reason, Discovered: found, Model: catalog.ModelManifest{ID: r.Model, Label: label, Defaults: r.Defaults, Operations: map[string]catalog.MediaOperation{capability: op}}}
		if !src.view.Primary {
			m.QualifiedKey = ConnectionKey(r.Provider, r.ConnectionUUID, r.App, r.Model)
		}
		result = append(result, m)
	}
	return result, nil
}

// MergeBindingModels 不按读库顺序选择连接。重名时连默认连接也必须使用限定键。
func MergeBindingModels(tenant, env string, base, bindings []catalog.MediaModel) []catalog.MediaModel {
	type identity struct{ provider, app, modality, model string }
	identityOf := func(m catalog.MediaModel) identity { return identity{m.Provider, m.App, m.Modality, m.Model.ID} }
	primary := map[identity]bool{}
	named := map[identity]bool{}
	for _, m := range bindings {
		if m.ConnectionUUID == PrimaryConnectionUUID(tenant, env, m.Provider) {
			primary[identityOf(m)] = true
		} else {
			named[identityOf(m)] = true
		}
	}
	result := make([]catalog.MediaModel, 0, len(base)+len(bindings))
	for _, m := range base {
		if primary[identityOf(m)] || strings.HasPrefix(m.Model.ID, ConnectionMarker) {
			continue
		}
		result = append(result, m)
	}
	result = append(result, bindings...)
	for i := range result {
		m := &result[i]
		if m.QualifiedKey == "" && named[identityOf(*m)] {
			m.QualifiedKey = ConnectionKey(m.Provider, PrimaryConnectionUUID(tenant, env, m.Provider), m.App, m.Model.ID)
			if m.Binding == nil {
				m.Model.Label += " · " + m.Provider
			}
		}
	}
	return result
}

func (s *AgentSettingService) ImagePresetExecution(tenant string, cred *dbmodel.AIProviderCredential, mc *config.ModelConfig, op catalog.MediaOperation, defaults map[string]any) error {
	view, err := describeConnection(tenant, cred)
	if err != nil {
		return err
	}
	p, err := protocol.Resolve("image", catalog.ImagePreset(op), view.Policy)
	if err != nil {
		return configProblem(err)
	}
	mc.Execution = &protocol.Execution{ConnectionUUID: view.UUID, ConnectionVersion: view.Version, Modality: "image", Provider: mc.Provider, Model: mc.Model, Policy: p, ConfigDigest: protocol.Digest([]any{view.Version, mc.Model, p, defaults}), MaxRequestBytes: view.Policy.MaxRequestBytes, QuotaProfileID: view.Policy.QuotaProfileID}
	mc.Timeout = time.Duration(view.Policy.TimeoutSeconds) * time.Second
	return nil
}
