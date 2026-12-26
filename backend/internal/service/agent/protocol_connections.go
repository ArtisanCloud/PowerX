package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/catalog"
	"github.com/ArtisanCloud/PowerX/internal/server/agent/contract"
	dbmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	repo "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/repository"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/connectionprobe"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/drivers/config"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/modeldiscovery"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/protocol"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"github.com/ArtisanCloud/PowerX/pkg/utils"
	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const namedConnectionPrefix = "px-connection-"
const policyField = "protocol_connection"

// ConnectionView 仅公开管理页必要的非敏感信息。禁止返回原始凭据 Data。
type ConnectionView struct {
	UUID         string              `json:"connection_uuid"`
	Version      string              `json:"connection_version"`
	Provider     string              `json:"provider"`
	Primary      bool                `json:"primary"`
	BaseURL      string              `json:"base_url"`
	Organization string              `json:"organization"`
	AuthScheme   string              `json:"auth_scheme"`
	HasKey       bool                `json:"has_key"`
	Policy       protocol.Connection `json:"policy"`
}
type ConnectionDraft struct {
	UUID         string              `json:"connection_uuid"`
	Version      string              `json:"connection_version"`
	Provider     string              `json:"provider"`
	Primary      bool                `json:"primary"`
	BaseURL      string              `json:"base_url"`
	APIKey       string              `json:"api_key"`
	Organization string              `json:"organization"`
	AuthScheme   string              `json:"auth_scheme"`
	Policy       protocol.Connection `json:"policy"`
}

// PrimaryConnectionUUID 保证历史 dev/default 别名复用同一身份，不从自增 ID 或凭据内容派生。
func PrimaryConnectionUUID(tenant, env, provider string) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("core://ai/provider-connection/"+strings.Join([]string{tenant, dbmodel.CanonicalAIEnvironment(env), provider}, "/"))).String()
}
func supportedConnection(provider string) bool {
	return provider == "openai" || provider == "openai_compatible"
}

func checkScope(tenant, env, provider string) error {
	if tenant == "" || env == "" || len(env) > 32 || strings.ContainsAny(env, "/\x00\r\n") || !supportedConnection(provider) || catalog.GetGlobalAIRegister().CanonicalProvider(provider) != provider {
		return connectionConfigError()
	}
	return nil
}
func configProblem(err error) error {
	var field protocol.FieldError
	if errors.As(err, &field) {
		return &dto.AppError{HTTPCode: 422, Code: "AI_MODEL_CONFIGURATION_INVALID", Message: "AI_MODEL_CONFIGURATION_INVALID", Details: map[string]any{"field": string(field)}}
	}
	return err
}

func credName(tenant, env, provider, id string) (string, error) {
	if id == PrimaryConnectionUUID(tenant, env, provider) {
		return utils.Slug(env + "-" + provider), nil
	}
	parsed, err := uuid.Parse(id)
	if err != nil || parsed == uuid.Nil || parsed.String() != id {
		return "", connectionConfigError()
	}
	return namedConnectionPrefix + id, nil
}
func stringField(values datatypes.JSONMap, key string) string {
	v, _ := values[key].(string)
	return strings.TrimSpace(v)
}

func describeConnection(tenant string, cred *dbmodel.AIProviderCredential) (ConnectionView, error) {
	view := ConnectionView{Provider: cred.Provider, Primary: true, BaseURL: stringField(cred.Data, "base_url"), Organization: stringField(cred.Data, "organization"), HasKey: cred.Data["__sealed"] != nil, Policy: protocol.DefaultConnection(cred.Name)}
	view.HasKey = view.HasKey || stringField(cred.Data, "api_key") != "" || stringField(cred.Data, "apiKey") != ""
	view.AuthScheme = "bearer"
	if cred.Provider == "openai_compatible" && !view.HasKey {
		view.AuthScheme = "none"
	}
	view.UUID = PrimaryConnectionUUID(tenant, cred.Env, cred.Provider)
	if strings.HasPrefix(cred.Name, namedConnectionPrefix) {
		view.UUID = strings.TrimPrefix(cred.Name, namedConnectionPrefix)
		view.Primary = false
	}
	name, err := credName(tenant, cred.Env, cred.Provider, view.UUID)
	if err != nil || name != cred.Name {
		return ConnectionView{}, connectionConfigError()
	}
	if view.BaseURL == "" {
		view.BaseURL, err = ResolveFormBaseURL(cred.Provider, "", "")
		if err != nil {
			return ConnectionView{}, err
		}
	}
	if stored, ok := cred.Data[policyField]; ok {
		raw, e := json.Marshal(stored)
		var policy protocol.Connection
		if e != nil || json.Unmarshal(raw, &policy) != nil || policy.Validate() != nil {
			return ConnectionView{}, configProblem(protocol.Invalid("connection"))
		}
		view.Policy = policy
	}
	if v, ok := cred.Data["image_edit_max_images"]; ok {
		raw, _ := json.Marshal(v)
		var n int
		if v == nil || json.Unmarshal(raw, &n) != nil || n < 0 || n > protocol.MaxImages {
			return ConnectionView{}, configProblem(protocol.Invalid("image_edit_max_images"))
		}
		view.Policy.MaxImages = min(view.Policy.MaxImages, n)
	}
	// 版本只以密文和连接配置计算，更新显示信息也保守地要求重新验证。
	view.Version = protocol.Digest([]any{view.UUID, cred.Env, view.BaseURL, cred.Data})
	return view, nil
}

func (s *AgentSettingService) Connections(ctx context.Context, tenant, env, provider string) ([]ConnectionView, error) {
	if err := checkScope(tenant, env, provider); err != nil {
		return nil, err
	}
	creds, err := s.credRepo.ListByEquivalentScope(ctx, env, &tenant)
	if err != nil {
		return nil, err
	}
	result := []ConnectionView{}
	for i := range creds {
		c := &creds[i]
		if c.Provider != provider || (!strings.HasPrefix(c.Name, namedConnectionPrefix) && c.Name != utils.Slug(c.Env+"-"+provider)) {
			continue
		}
		view, err := describeConnection(tenant, c)
		if err != nil {
			return nil, err
		}
		result = append(result, view)
	}
	return result, nil
}

func (s *AgentSettingService) connection(ctx context.Context, tenant, env, provider, id string) (ConnectionView, *dbmodel.AIProviderCredential, error) {
	if err := checkScope(tenant, env, provider); err != nil {
		return ConnectionView{}, nil, err
	}
	name, err := credName(tenant, env, provider, id)
	if err != nil {
		return ConnectionView{}, nil, err
	}
	c, err := s.credRepo.FindByEquivalentScopeNameProvider(ctx, env, &tenant, name, provider)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ConnectionView{}, nil, syncError(404, "AI_CONNECTION_NOT_FOUND")
	}
	if err != nil {
		return ConnectionView{}, nil, err
	}
	v, err := describeConnection(tenant, c)
	if err == nil && v.UUID != id {
		return ConnectionView{}, nil, syncError(404, "AI_CONNECTION_NOT_FOUND")
	}
	return v, c, err
}

func (s *AgentSettingService) unsealConnection(ctx context.Context, tenant string, c *dbmodel.AIProviderCredential) (string, error) {
	if c.Provider == "openai_compatible" && c.Data["__sealed"] == nil && stringField(c.Data, "api_key") == "" {
		return "", nil
	}
	secret := map[string]any{}
	if err := s.tks.UnsealSensitive(ctx, c.Env, tenant, c.Data, &secret); err != nil || stringField(secret, "api_key") == "" {
		return "", syncError(409, "AI_MODEL_NOT_CONFIGURED")
	}
	return stringField(secret, "api_key"), nil
}

func (s *AgentSettingService) prepareConnectionDraft(ctx context.Context, tenant, env string, d *ConnectionDraft) (*dbmodel.AIProviderCredential, error) {
	if err := checkScope(tenant, env, d.Provider); err != nil {
		return nil, err
	}
	d.BaseURL = strings.TrimRight(strings.TrimSpace(d.BaseURL), "/")
	d.Organization = strings.TrimSpace(d.Organization)
	d.Policy.Name = strings.TrimSpace(d.Policy.Name)
	d.APIKey = strings.TrimSpace(d.APIKey)
	if d.Policy.Name == "" || len(d.Policy.Name) > 128 || !slices.Contains([]string{"openai", "litellm", "compatible"}, d.Policy.Gateway) || len(d.Organization) > 256 || strings.ContainsAny(d.Policy.Name+d.Organization+d.APIKey, "\r\n\x00") || isSecretPlaceholder(d.APIKey) {
		return nil, connectionConfigError()
	}
	if err := d.Policy.Validate(); err != nil {
		return nil, configProblem(err)
	}
	if d.Policy.QuotaProfileID != "" {
		targets, err := s.QuotaTargets(ctx, tenant, env)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(targets, func(q QuotaTarget) bool { return q.ID == d.Policy.QuotaProfileID }) {
			return nil, configProblem(protocol.Invalid("quota_profile_id"))
		}
	}
	u, err := url.Parse(d.BaseURL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(d.BaseURL, "#\\") || len(d.BaseURL) > 2048 {
		return nil, connectionConfigError()
	}
	if d.AuthScheme != "" && d.AuthScheme != "bearer" && (d.AuthScheme != "none" || d.Provider != "openai_compatible" || d.APIKey != "") {
		return nil, configProblem(protocol.Invalid("auth_scheme"))
	}
	if d.APIKey != "" {
		d.AuthScheme = "bearer"
	}
	if d.UUID == "" {
		if d.AuthScheme == "" {
			d.AuthScheme = "none"
		}
		if d.Version != "" || d.APIKey == "" && (d.Provider != "openai_compatible" || d.AuthScheme == "bearer") {
			return nil, connectionConfigError()
		}
		d.UUID = uuid.NewString()
		if d.Primary {
			d.UUID = PrimaryConnectionUUID(tenant, env, d.Provider)
		}
		return nil, nil
	}
	v, old, err := s.connection(ctx, tenant, env, d.Provider, d.UUID)
	if err != nil {
		return nil, err
	}
	if d.Version == "" || v.Version != d.Version || v.Primary != d.Primary {
		return nil, syncError(409, "AI_CONNECTION_VERSION_CONFLICT")
	}
	if d.AuthScheme == "" {
		d.AuthScheme = v.AuthScheme
	}
	if d.AuthScheme == "none" {
		return old, nil
	}
	if !v.HasKey && d.APIKey == "" {
		return nil, syncError(422, "AI_CONNECTION_KEY_REQUIRED")
	}
	// 绝不将已保存的密钥转发到新地址，连通性测试也执行相同检查。
	if d.APIKey == "" && strings.TrimRight(v.BaseURL, "/") != d.BaseURL && v.HasKey {
		return nil, syncError(422, "AI_CONNECTION_KEY_REQUIRED")
	}
	return old, nil
}

// ProbeConnectionDraft 不保存凭据、状态或画像。
func (s *AgentSettingService) ProbeConnectionDraft(ctx context.Context, tenant, env string, d ConnectionDraft) (*connectionprobe.Result, error) {
	old, err := s.prepareConnectionDraft(ctx, tenant, env, &d)
	if err != nil {
		return nil, err
	}
	if d.AuthScheme == "bearer" && d.APIKey == "" && old != nil {
		d.APIKey, err = s.unsealConnection(ctx, tenant, old)
		if err != nil {
			return nil, err
		}
	}
	return connectionprobe.Verify(ctx, connectionprobe.Input{Provider: d.Provider, Endpoint: d.BaseURL, APIKey: d.APIKey, Organization: d.Organization, Strategy: connectionprobe.Models})
}

func (s *AgentSettingService) SaveConnection(ctx context.Context, tenant, env string, d ConnectionDraft) (ConnectionView, error) {
	env = dbmodel.CanonicalAIEnvironment(env)
	old, err := s.prepareConnectionDraft(ctx, tenant, env, &d)
	if err != nil {
		return ConnectionView{}, err
	}
	name, err := credName(tenant, env, d.Provider, d.UUID)
	if err != nil {
		return ConnectionView{}, err
	}
	data := datatypes.JSONMap{"base_url": d.BaseURL, "organization": d.Organization, policyField: d.Policy}
	c := &dbmodel.AIProviderCredential{Env: env, TenantUUID: &tenant, Name: name, Provider: d.Provider, AuthScheme: d.AuthScheme, Data: data}
	if old != nil {
		for _, field := range []string{"image_edit_max_images", "image_edit_api_path"} {
			if v, ok := old.Data[field]; ok {
				data[field] = v
			}
		}
		if d.AuthScheme == "bearer" && d.APIKey == "" {
			if old.Data["__sealed"] == nil {
				// 老环境没有可继承的密文，要求管理员明确更新，防止空保存清除旧凭据。
				return ConnectionView{}, syncError(422, "AI_CONNECTION_KEY_REQUIRED")
			}
			if err = s.inheritCredentialForEnvironment(ctx, env, &tenant, c, old); err != nil {
				return ConnectionView{}, connectionConfigError()
			}
		}
	}
	if d.APIKey != "" {
		data["api_key"] = d.APIKey
		c.Data, err = s.tks.SealSensitive(ctx, env, tenant, data, "api_key")
		if err != nil {
			return ConnectionView{}, syncError(503, "AI_CONNECTION_CREDENTIAL_SAVE_FAILED")
		}
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return repo.NewAIProviderCredentialRepository(tx).StoreConnection(ctx, c, func(current *dbmodel.AIProviderCredential) error {
			if current == nil {
				if old == nil || old.Env != env {
					return nil
				}
			} else if old != nil {
				v, e := describeConnection(tenant, current)
				if e == nil && v.Version == d.Version {
					return nil
				}
			}
			return syncError(409, "AI_CONNECTION_VERSION_CONFLICT")
		})
	})
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		err = syncError(409, "AI_CONNECTION_VERSION_CONFLICT")
	}
	if err != nil {
		return ConnectionView{}, err
	}
	view, _, err := s.connection(ctx, tenant, env, d.Provider, d.UUID)
	return view, err
}

// ConfigForExecution 在提交和消费端按同一个连接 UUID、版本取密钥，不重新选择路由或型号。
func (s *AgentSettingService) ConfigForExecution(ctx context.Context, tenant, env string, plan *protocol.Execution) (*config.ModelConfig, error) {
	view, c, err := s.connection(ctx, tenant, env, plan.Provider, plan.ConnectionUUID)
	if err != nil {
		return nil, err
	}
	if !view.Policy.Enabled || view.Version != plan.ConnectionVersion {
		return nil, syncError(409, "AI_CONNECTION_VERSION_UNAVAILABLE")
	}
	key, err := s.unsealConnection(ctx, tenant, c)
	if err != nil {
		return nil, err
	}
	mc := &config.ModelConfig{Provider: view.Provider, Model: plan.Model, Execution: plan, Endpoint: view.BaseURL, Organization: view.Organization, APIKey: key, Timeout: time.Duration(view.Policy.TimeoutSeconds) * time.Second, Extra: map[string]any{}}
	if plan.BindingUUID != "" {
		return mc, nil
	}
	// Recreate the same administrator-controlled legacy manifest data as
	// BuildModelConfig. The worker checks its digest before any network I/O.
	if extras := s.buildModelExtras(contract.ModImage, plan.Provider, plan.Model); len(extras) > 0 {
		if stringField(c.Data, "base_url") != "" {
			delete(extras, "base_url")
		}
		mc.Extra = extras
	}
	for _, key := range []string{"image_edit_api_path", "image_edit_max_images"} {
		if v, ok := c.Data[key]; ok {
			mc.Extra[key] = v
		}
	}
	return mc, nil
}

func (s *AgentSettingService) boundDiscovery(ctx context.Context, tenant, env, provider, id string) (modeldiscovery.Input, error) {
	view, c, err := s.connection(ctx, tenant, env, provider, id)
	if err != nil {
		return modeldiscovery.Input{}, err
	}
	return s.discoveryInput(ctx, tenant, view, c)
}

func (s *AgentSettingService) discoveryInput(ctx context.Context, tenant string, view ConnectionView, c *dbmodel.AIProviderCredential) (modeldiscovery.Input, error) {
	if !view.Policy.Enabled {
		return modeldiscovery.Input{}, syncError(409, "AI_CONNECTION_DISABLED")
	}
	key, err := s.unsealConnection(ctx, tenant, c)
	if err != nil {
		return modeldiscovery.Input{}, err
	}
	return modeldiscovery.Input{Provider: view.Provider, Endpoint: view.BaseURL, APIKey: key, Organization: view.Organization, Timeout: s.modelDiscoveryTimeout}, nil
}

// saveLegacyCredential keeps the historical form usable for other modalities. Once a
// connection is managed here, only an explicit versioned save may change that connection.
func saveLegacyCredential(ctx context.Context, tx *gorm.DB, c *dbmodel.AIProviderCredential) error {
	r := repo.NewAIProviderCredentialRepository(tx)
	if strings.HasPrefix(c.Name, namedConnectionPrefix) || c.Data[policyField] != nil {
		return syncError(409, "AI_CONNECTION_VERSION_REQUIRED")
	}
	if !supportedConnection(c.Provider) || c.TenantUUID == nil {
		return r.UpsertByScopeNameProvider(ctx, c.Env, c.TenantUUID, c)
	}
	return r.StoreConnection(ctx, c, func(old *dbmodel.AIProviderCredential) error {
		if old == nil {
			return nil
		}
		if old.Data[policyField] != nil {
			for _, field := range []string{"base_url", "organization", "__sealed"} {
				if field == "__sealed" {
					if protocol.Digest(c.Data[field]) != protocol.Digest(old.Data[field]) {
						return syncError(409, "AI_CONNECTION_VERSION_REQUIRED")
					}
				} else if current, ok := c.Data[field]; ok && current != nil && strings.TrimRight(stringField(c.Data, field), "/") != strings.TrimRight(stringField(old.Data, field), "/") {
					return syncError(409, "AI_CONNECTION_VERSION_REQUIRED")
				}
			}
			c.Data = old.Data
			c.AuthScheme = old.AuthScheme
			return nil
		}
		for _, field := range []string{"image_edit_max_images", "image_edit_api_path"} {
			if v, ok := old.Data[field]; ok {
				if _, present := c.Data[field]; !present {
					c.Data[field] = v
				}
			}
		}
		return nil
	})
}
