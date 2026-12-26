package plugin_mgr

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/pluginpermission"
)

// ------- 安装与运行期公共类型 -------

type InstallOptions struct {
	// InstallationRevision/Progress are host-only TaskBus checkpoints. They are
	// never decoded from an installation HTTP body or plugin manifest.
	RequireAbsent        bool                                        `json:"-" yaml:"-"`
	InstallationRevision string                                      `json:"-" yaml:"-"`
	Progress             func(context.Context, string, Plugin) error `json:"-" yaml:"-"`
	// LocalUpload 仅由本地 multipart 上传入口设置，兼容原有 force 上传流程。
	// 市场及 URL 安装不能通过请求体启用此模式。
	LocalUpload           bool
	Provider              ProviderIdentity
	ExpectedRevision      string
	ConfirmLegacyProvider bool
	// Marketplace 在写入安装目录前核对包身份与下载大小。
	ExpectedPluginID string
	ExpectedVersion  string
	ExpectedSize     int64
	// DownloadVerified 仅由宿主市场入口设置，在真实文件校验后、进入安装器前持久化结果。
	DownloadVerified func(context.Context, DownloadVerification) error `json:"-" yaml:"-"`
	RunMigrations    bool
	VerifyChecksum   bool
	VerifySignature  bool
	Force            bool
	AutoEnable       bool
	HostConfigSeed   *HostConfig
	Metadata         InstallMetadata
	// Origin 由宿主安装入口设置，不能从 manifest 或客户端 metadata 推断。
	Origin InstallOrigin
}

type DownloadVerification struct {
	SHA256 string
	Size   int64
}

// ProviderIdentity 用发布者标识及其签发域确认插件身份，独立于包的安装来源。
// 本地包由执行导入的 Root 信任其声明；市场入口仅使用服务端目录的 owner_dev_id。
type ProviderIdentity struct {
	ID        string `yaml:"id" json:"id"`
	Authority string `yaml:"authority" json:"authority"`
}

// Normalized 拒绝无法定位签发域的发布者身份；空值用于兼容旧安装包。
func (p ProviderIdentity) Normalized() ProviderIdentity {
	u, err := url.Parse(strings.TrimSpace(p.Authority))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.TrimSpace(p.ID) == "" {
		return ProviderIdentity{}
	}
	u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	return ProviderIdentity{ID: strings.TrimSpace(p.ID), Authority: strings.TrimRight(u.String(), "/")}
}

// Known 表示已经记录可比较的发布者身份，不代表已完成包签名校验。
func (p ProviderIdentity) Known() bool { return p.Normalized().ID != "" }

// SameProvider 比较签发域内的发布者，不能用 author 或下载来源代替。
func (p ProviderIdentity) SameProvider(other ProviderIdentity) bool {
	a, b := p.Normalized(), other.Normalized()
	return a.ID != "" && a == b
}

// InstallOrigin 是版本级来源凭据；老记录没有来源时必须保持 unknown。
type InstallOrigin struct {
	Type             string `json:"type"`
	SourceID         string `json:"source_id,omitempty"`
	Channel          string `json:"channel,omitempty"`
	SHA256           string `json:"sha256,omitempty"`
	OS               string `json:"os,omitempty"`
	Arch             string `json:"arch,omitempty"`
	PurchaseRequired bool   `json:"purchase_required,omitempty"`
}

// Normalized 将缺失或无法确认的来源明确表示为 unknown。
func (o InstallOrigin) Normalized() InstallOrigin {
	if o.Type != "local" && o.Type != "marketplace" {
		return InstallOrigin{Type: "unknown", PurchaseRequired: o.PurchaseRequired}
	}
	if o.Type == "marketplace" && o.SourceID == "" {
		return InstallOrigin{Type: "unknown", PurchaseRequired: o.PurchaseRequired}
	}
	if o.Type == "local" {
		o.SourceID = "local"
	}
	return o
}

// SameSource 只有可确认的类型和来源标识均一致时才返回 true。
func (o InstallOrigin) SameSource(other InstallOrigin) bool {
	a, b := o.Normalized(), other.Normalized()
	return a.Type != "unknown" && a.Type == b.Type && a.SourceID == b.SourceID
}

// InstallMetadata 记录一次安装请求携带的额外上下文。
type InstallMetadata struct {
	Scope                 string             `json:"scope"`
	Namespace             string             `json:"namespace"`
	ReleaseChannel        string             `json:"release_channel"`
	DeprecatedEnvironment json.RawMessage    `json:"environment,omitempty"`
	AutoUpdate            bool               `json:"auto_update"`
	Permissions           InstallPermissions `json:"permissions"`
	Notes                 string             `json:"notes"`
}

// InstallPermissions 描述插件在安装阶段声明的最小权限需求。
type InstallPermissions struct {
	Network bool `json:"network"`
	Storage bool `json:"storage"`
	Files   bool `json:"files"`
}

type InstallSource struct {
	LocalFile string
	RemoteURL string
	SHA256    string
	Signature string
}

type CatalogSpec struct {
	Capabilities string `yaml:"capabilities,omitempty" json:"capabilities,omitempty"`
	Exposure     string `yaml:"exposure,omitempty" json:"exposure,omitempty"`
	AgentTools   string `yaml:"agent_tools,omitempty" json:"agent_tools,omitempty"`
	Events       string `yaml:"events,omitempty" json:"events,omitempty"`
	RBAC         string `yaml:"rbac,omitempty" json:"rbac,omitempty"`
}

type MenuOriginType string

const (
	OriginSystem MenuOriginType = "system"
	OriginPlugin MenuOriginType = "plugin"
)

type SlotKey string

const (
	SlotRoot      SlotKey = "group.root"
	SlotPlugins   SlotKey = "group.plugins"
	SlotSettings  SlotKey = "core.settings"
	SlotDashboard SlotKey = "core.dashboard"
	SlotWorkflow  SlotKey = "core.workflow"
	SlotAgent     SlotKey = "core.agent"
	SlotCustom    SlotKey = "group.custom"
)

type MenuKey string

const (
	KeyPlugins        MenuKey = "plugins"
	KeySettings       MenuKey = "settings"
	KeyDashboard      MenuKey = "dashboard"
	KeyWorkflow       MenuKey = "workflow"
	KeyMedia          MenuKey = "media"
	KeyAgent          MenuKey = "agent"
	KeyKnowledgeSpace MenuKey = "knowledge_space"

	KeyUserManagement             MenuKey = "user_management"
	KeyRoleManagement             MenuKey = "role_management"
	KeySystemConfig               MenuKey = "system_config"
	KeyMetadataGovernance         MenuKey = "metadata_governance"
	KeyAISettings                 MenuKey = "ai_settings"
	KeyAISettingsModel            MenuKey = "ai_settings_model"
	KeyAISettingsCost             MenuKey = "ai_settings_cost"
	KeyAISettingsContextOptimizer MenuKey = "ai_settings_context_optimizer"
	KeyAISettingsAgentAccess      MenuKey = "ai_settings_agent_access"
	KeyAISettingsRegistry         MenuKey = "ai_settings_registry"
)

type PluginState string

const (
	StateInstalled PluginState = "installed" // 未启用
	StateEnabled   PluginState = "enabled"
	StateDisabled  PluginState = "disabled"
)

// 运行期模型（用于对外返回）
type Plugin struct {
	// ActivationID 只用于宿主内部区分两次启用，不代替安装修订或对外授权。
	ActivationID              string                            `json:"-" yaml:"-"`
	DataLifecycle             map[string]DatasetObservationSpec `json:"-"`
	NotificationPresentations []NotificationPresentationSpec    `json:"notification_presentations,omitempty"`
	Provider                  ProviderIdentity                  `json:"provider"`
	Revision                  string                            `json:"revision"`
	ID                        string                            `json:"id"`
	Version                   string                            `json:"version"`
	State                     PluginState                       `json:"state"`

	// 这些来自 manifest：
	Name                 string       `json:"name"`
	Description          string       `json:"description"`
	Metadata             Metadata     `json:"metadata"` // ✅ 建议用值类型，避免 nil
	Catalogs             CatalogSpec  `json:"catalogs,omitempty"`
	RequiredCapabilities []string     `json:"required_capabilities,omitempty"`
	Exposure             ExposureSpec `json:"exposure,omitempty"`

	Runtime     RuntimeSpec      `json:"runtime"`
	Frontend    FrontendSpec     `json:"frontend"`
	Endpoints   EndpointSpec     `json:"endpoints"`
	RBAC        RBACSpec         `json:"rbac"`
	Events      EventSpec        `json:"events"`
	Backend     *BackendSpec     `json:"backend,omitempty"`
	Routes      *RouteSpec       `json:"routes,omitempty"`
	Permissions []PermissionSpec `json:"permissions,omitempty"`
	Agents      []AgentSpec      `json:"agents,omitempty"`
	Tools       []ToolSpec       `json:"tools,omitempty"`
	Workflows   []WorkflowSpec   `json:"workflows,omitempty"`

	Paths InstalledPaths `json:"paths"`

	HostConfig      *HostConfig      `json:"host_config,omitempty"`
	Migration       *MigrationRecord `json:"migration,omitempty"`
	InstallMetadata InstallMetadata  `json:"install_metadata,omitempty"`
	InstallOrigin   InstallOrigin    `json:"install_origin"`
}

type MigrationStatus string

const (
	MigrationStatusUnknown MigrationStatus = ""
	MigrationStatusSuccess MigrationStatus = "success"
	MigrationStatusFailed  MigrationStatus = "failed"
	MigrationStatusSkipped MigrationStatus = "skipped"
)

type MigrationRecord struct {
	Entry      string          `json:"entry"`
	Args       []string        `json:"args,omitempty"`
	WorkDir    string          `json:"workdir,omitempty"`
	Once       bool            `json:"once,omitempty"`
	Timeout    string          `json:"timeout,omitempty"`
	Hash       string          `json:"hash,omitempty"`
	LastStatus MigrationStatus `json:"last_status,omitempty"`
	ExecutedAt *time.Time      `json:"executed_at,omitempty"`
	LastError  string          `json:"last_error,omitempty"`
}

// ------- 运行形态 -------

type RuntimeKind string

const (
	RuntimeKindProcess RuntimeKind = "process" // 后端子进程
	RuntimeKindStatic  RuntimeKind = "static"  // 仅静态前端
	RuntimeKindRemote  RuntimeKind = "remote"  // 预留：远端服务
)

type HealthCheckSpec struct {
	HTTPPath string `yaml:"http"     json:"http"`     // e.g. "/healthz"
	Interval string `yaml:"interval" json:"interval"` // e.g. "5s"
	Timeout  string `yaml:"timeout"  json:"timeout"`  // e.g. "2s"
}

type RuntimeSpec struct {
	PinExecutable bool              `yaml:"pin_executable,omitempty" json:"pin_executable,omitempty"`
	Kind          RuntimeKind       `yaml:"kind"            json:"kind"`
	Entry         string            `yaml:"entry"           json:"entry"` // process 必填
	Args          []string          `yaml:"args"            json:"args"`
	Env           map[string]string `yaml:"env"             json:"env"` // "KEY=VALUE"
	Health        HealthCheckSpec   `yaml:"health"         json:"health"`
	RemoteBaseURL string            `yaml:"remote_base_url" json:"remote_base_url"` // remote 预留
}

// BackendSpec 记录插件后端进程在安装时代码声明的信息
type BackendSpec struct {
	Entry  string `yaml:"entry"  json:"entry"`
	Port   int    `yaml:"port"   json:"port"`
	Health string `yaml:"health" json:"health"`
}

// ------- Endpoints -------

type EndpointSpec struct {
	HTTPBasePath string   `yaml:"http_base_path" json:"http_base_path"` // e.g. "/v1"
	GRPC         GRPCSpec `yaml:"grpc"           json:"grpc"`
}

type GRPCSpec struct {
	Enabled  bool   `yaml:"enabled"   json:"enabled"`
	ProtoDir string `yaml:"proto_dir" json:"proto_dir"`
}

// ------- 前端 -------

type FrontendKind string

const (
	FrontendKindStatic  FrontendKind = "static"  // 宿主直挂静态资源
	FrontendKindProxy   FrontendKind = "proxy"   // 宿主反代到插件已有 Admin 服务（同后端或远端）
	FrontendKindProcess FrontendKind = "process" // 宿主启动一个独立的 Admin 进程（如 Nuxt/Nitro）
)

type FrontendSpec struct {
	Admin FrontendAdminSpec `yaml:"admin" json:"admin"`
}

type FrontendAdminSpec struct {
	Kind          FrontendKind `yaml:"kind"            json:"kind"`                // static | proxy | process
	StaticDir     string       `yaml:"static_dir"      json:"static_dir"`          // kind=static 必填
	ProxyBasePath string       `yaml:"proxy_base_path" json:"proxy_base_path"`     // kind=proxy 可选（与后端共端口时使用）
	Process       *RuntimeSpec `yaml:"process,omitempty" json:"process,omitempty"` // kind=process 必填（描述 Nuxt/Nitro 进程）
	Menus         []MenuItem   `yaml:"menus"           json:"menus"`
	I18n          *I18nSpec    `yaml:"i18n,omitempty"  json:"i18n,omitempty"`
}

type MenuItem struct {
	ID               string     `yaml:"id"    json:"id"`
	Route            string     `yaml:"route" json:"route"` // 相对 admin 根，如 "/", "/reports"
	Path             string     `yaml:"path"  json:"path"`
	Title            string     `yaml:"title" json:"title"`
	TitleI18n        *MenuLabel `yaml:"title_i18n,omitempty" json:"title_i18n,omitempty"`
	Icon             string     `yaml:"icon"  json:"icon"`
	Order            int        `yaml:"order" json:"order"`
	Slot             SlotKey    `yaml:"slot" json:"slot"`
	Visible          *bool      `yaml:"visible" json:"visible"`
	RequiredPolicies []string   `yaml:"required_policies,omitempty" json:"required_policies,omitempty"`
	Children         []MenuItem `yaml:"children,omitempty" json:"children,omitempty"`
}

type MenuLabel struct {
	Namespace string `yaml:"namespace,omitempty" json:"namespace,omitempty"`
	Key       string `yaml:"key" json:"key"`
	Default   string `yaml:"default,omitempty" json:"default,omitempty"`
}

// ------- RBAC / Events -------

type RBACSpec struct {
	Resources []RBACResource `yaml:"resources" json:"resources"`
}

type ExposureSpec struct {
	Channels []ExposureChannel `yaml:"channels" json:"channels"`
}

type ExposureChannel struct {
	Type       string         `yaml:"type" json:"type"`
	Method     string         `yaml:"method,omitempty" json:"method,omitempty"`
	Entrypoint string         `yaml:"entrypoint" json:"entrypoint"`
	Auth       string         `yaml:"auth" json:"auth"`
	Capability string         `yaml:"capability,omitempty" json:"capability,omitempty"`
	RBAC       string         `yaml:"rbac,omitempty" json:"rbac,omitempty"`
	Purpose    string         `yaml:"purpose,omitempty" json:"purpose,omitempty"`
	Security   map[string]any `yaml:"security,omitempty" json:"security,omitempty"`
}

type PermissionSpec struct {
	Resource               string                      `yaml:"resource" json:"resource"`
	Actions                []string                    `yaml:"actions"  json:"actions"`
	Path                   string                      `yaml:"path,omitempty" json:"path,omitempty"`
	Description            string                      `yaml:"description,omitempty" json:"description,omitempty"`
	Label                  string                      `yaml:"label,omitempty" json:"label,omitempty"`
	Module                 string                      `yaml:"module,omitempty" json:"module,omitempty"`
	Type                   string                      `yaml:"type,omitempty" json:"type,omitempty"`
	PermissionCode         string                      `yaml:"permission_code,omitempty" json:"permission_code,omitempty"`
	Action                 string                      `yaml:"action,omitempty" json:"action,omitempty"`
	MenuPath               []string                    `yaml:"menu_path,omitempty" json:"menu_path,omitempty"`
	PagePermissionCodes    []string                    `yaml:"page_permission_codes,omitempty" json:"page_permission_codes,omitempty"`
	BusinessPermissionCode string                      `yaml:"business_permission_code,omitempty" json:"business_permission_code,omitempty"`
	AuthorizationBaseline  bool                        `yaml:"authorization_baseline,omitempty" json:"authorization_baseline,omitempty"`
	TitleI18n              map[string]string           `yaml:"title_i18n,omitempty" json:"title_i18n,omitempty"`
	DescriptionI18n        map[string]string           `yaml:"description_i18n,omitempty" json:"description_i18n,omitempty"`
	RiskLevel              string                      `yaml:"risk_level,omitempty" json:"risk_level,omitempty"`
	DataScope              string                      `yaml:"data_scope,omitempty" json:"data_scope,omitempty"`
	DefaultRoleGrants      []string                    `yaml:"default_role_grants,omitempty" json:"default_role_grants,omitempty"`
	ProtocolBindings       []PermissionProtocolBinding `yaml:"protocol_bindings,omitempty" json:"protocol_bindings,omitempty"`
	Independent            bool                        `yaml:"independent,omitempty" json:"independent,omitempty"`
	AllowAPIKey            bool                        `yaml:"allow_api_key,omitempty" json:"allow_api_key,omitempty"`
	APIKey                 *APIKeyPermissionSpec       `yaml:"api_key,omitempty" json:"api_key,omitempty"`
}

type PermissionProtocolBinding struct {
	Channel       string `yaml:"channel,omitempty" json:"channel,omitempty"`
	Method        string `yaml:"method,omitempty" json:"method,omitempty"`
	Path          string `yaml:"path,omitempty" json:"path,omitempty"`
	RPC           string `yaml:"rpc,omitempty" json:"rpc,omitempty"`
	Tool          string `yaml:"tool,omitempty" json:"tool,omitempty"`
	ActorContext  string `yaml:"actor_context,omitempty" json:"actor_context,omitempty"`
	ResourceScope string `yaml:"resource_scope,omitempty" json:"resource_scope,omitempty"`
}

type APIKeyPermissionSpec = pluginpermission.APIKeySpec

type RBACResource struct {
	Resource string   `yaml:"resource" json:"resource"` // e.g. "hello.report"
	Actions  []string `yaml:"actions"  json:"actions"`  // e.g. ["view","export"]
}

type EventSpec struct {
	Publish   []string `yaml:"publish"   json:"publish"`
	Subscribe []string `yaml:"subscribe" json:"subscribe"`
}

type RouteSpec struct {
	BasePath      string                `yaml:"basePath"       json:"basePath"`
	AdminManifest string                `yaml:"adminManifest" json:"adminManifest"`
	RBAC          string                `yaml:"rbac"          json:"rbac"`
	Permissions   []RoutePermissionSpec `yaml:"permissions,omitempty" json:"permissions,omitempty"`
}

type RoutePermissionSpec struct {
	Method     string          `yaml:"method" json:"method"`
	Path       string          `yaml:"path" json:"path"`
	Permission RoutePermission `yaml:"permission" json:"permission"`
}

type RoutePermission struct {
	Resource string `yaml:"resource" json:"resource"`
	Action   string `yaml:"action" json:"action"`
}

type I18nSpec struct {
	Dir              string   `yaml:"dir" json:"dir"`
	Format           string   `yaml:"format,omitempty" json:"format,omitempty"`
	DefaultNamespace string   `yaml:"default_namespace,omitempty" json:"default_namespace,omitempty"`
	Namespaces       []string `yaml:"namespaces,omitempty" json:"namespaces,omitempty"`
	Locales          []string `yaml:"locales,omitempty" json:"locales,omitempty"`
}

type AgentSpec struct {
	ID           string   `yaml:"id"           json:"id"`
	PluginID     string   `yaml:"plugin_id"    json:"plugin_id"`
	Name         string   `yaml:"name"         json:"name"`
	Description  string   `yaml:"description"  json:"description"`
	DefaultTools []string `yaml:"default_tools" json:"default_tools"`
}

type JSONSchema map[string]any

type ToolSpec struct {
	ID           string     `yaml:"id"            json:"id"`
	PluginID     string     `yaml:"plugin_id"     json:"plugin_id"`
	Name         string     `yaml:"name"          json:"name"`
	Description  string     `yaml:"description"   json:"description"`
	Transport    string     `yaml:"transport"     json:"transport"`
	Endpoint     string     `yaml:"endpoint"      json:"endpoint"`
	Method       string     `yaml:"method"        json:"method"`
	RBACResource string     `yaml:"rbac_resource" json:"rbac_resource"`
	InputSchema  JSONSchema `yaml:"input_schema"  json:"input_schema"`
	OutputSchema JSONSchema `yaml:"output_schema" json:"output_schema"`
}

type WorkflowSpec struct {
	ID          string `yaml:"id"          json:"id"`
	Name        string `yaml:"name"        json:"name"`
	Description string `yaml:"description" json:"description"`
}

// HostConfig 记录宿主为插件生成的环境变量映射及落盘位置
type HostConfig struct {
	ValuesFile  string            `json:"values_file"`
	Values      map[string]string `json:"values"`
	GeneratedAt time.Time         `json:"generated_at"`
	Spec        map[string]any    `json:"spec,omitempty"`
}

// ------- 安装后的真实落地路径（宿主填充） -------

type InstalledPaths struct {
	Root                 string `json:"root"`               // plugins/installed/<id>/<ver>
	FrontendAdminDir     string `json:"frontend_admin_dir"` // .../frontend/admin
	FrontendAdminI18nDir string `json:"frontend_admin_i18n_dir,omitempty"`
	Entry                string `json:"entry"`          // .../backend/bin/xxx
	PublicDir            string `json:"public_dir"`     // .../public
	MigrationsDir        string `json:"migrations_dir"` // .../migrations
	MigrationsEntry      string `json:"migrations_entry"`
	MigrationsWorkDir    string `json:"migrations_workdir"`
	ContractsOpenAPI     string `json:"contracts_openapi"`   // .../contracts/openapi.yaml
	ContractsProtoDir    string `json:"contracts_proto_dir"` // .../contracts/proto
	ConfigDir            string `json:"config_dir"`
	HostValuesFile       string `json:"host_values_file"`
}
