package bootstrap

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ArtisanCloud/PowerX/config"
	"github.com/ArtisanCloud/PowerX/internal/app/shared"
	pmimpl "github.com/ArtisanCloud/PowerX/internal/infra/plugin/manager"
	"github.com/ArtisanCloud/PowerX/internal/infra/plugin/manager/router"
	"github.com/ArtisanCloud/PowerX/internal/infra/plugin/manager/supervisor"
	"github.com/ArtisanCloud/PowerX/internal/infra/plugin/runtimecredential"
	capservice "github.com/ArtisanCloud/PowerX/internal/service/capability_registry"
	"github.com/ArtisanCloud/PowerX/internal/service/event_fabric/autoseed"
	"github.com/ArtisanCloud/PowerX/internal/service/event_fabric/manifest"
	"github.com/ArtisanCloud/PowerX/internal/service/event_fabric/pluginbinding"
	settingservice "github.com/ArtisanCloud/PowerX/internal/service/setting"
	skillservice "github.com/ArtisanCloud/PowerX/internal/service/skills"
	"github.com/ArtisanCloud/PowerX/pkg/auth/middleware"
	tenantmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/tenant"
	skillrepo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/skills"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam"
	pm "github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/ArtisanCloud/PowerX/pkg/utils/logger"
	"github.com/gin-gonic/gin"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

// ---- 一个最小可跑的 Authorizer 占位实现 ----
// 生产请替换为 DB/gRPC 版本
type devAuthorizer struct{}

var superRoleCodes = map[iam.RoleCode]struct{}{
	iam.CodeSystemAdmin: {},
	iam.CodeRoleAdmin:   {},
}

func (devAuthorizer) Permissions(ctx context.Context, tenantID, userID uint64, pluginID string) ([]string, string, error) {
	// 开发期：只给读权限（按需改为 "*" 或 "note:*"）
	return []string{"*"}, "", nil
}
func (devAuthorizer) IsSuperAdmin(_ context.Context, _, _ uint64, roles []string) bool {
	for _, r := range roles {
		rc := iam.RoleCode(strings.ToLower(strings.TrimSpace(r)))
		if _, ok := superRoleCodes[rc]; ok {
			return true
		}
	}
	return false
}

func abs(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	wd, _ := os.Getwd()
	return filepath.Clean(filepath.Join(wd, p))
}

func BootstrapPlugin(ctx context.Context, deps *shared.Deps, cfg *config.Config, r *gin.Engine) (pm.Manager, error) {
	pluginAuth := middleware.APIKeyOrJwtMiddleware(
		deps.DB,
		[]byte(cfg.Auth.JWTSecret),
		cfg.Auth.Issuer,
		[]string{cfg.Auth.AudienceUser},
		[]string{"access"},
		nil,
		middleware.WithTenantHeaderPolicy(middleware.TenantHeaderPolicy{RequireUUID: cfg.Tenants.RequireUUID}),
	)
	dr := router.NewDynamicRouter(cfg.Plugin.BasePrefix, r, pluginAuth)
	if deps.PluginRequestIdentity != nil {
		dr.BindRequestIdentityIssuer(deps.PluginRequestIdentity)
	}
	tenantPluginSvc := deps.TenantPluginService()
	dr.BindTenantPluginGuard(tenantPluginSvc.RequireEnabled)
	dr.BindPluginPurchasePolicy(deps.PluginPurchaseRequired)
	dr.BindPluginUsageGuard(tenantPluginSvc.EnsurePluginAcceptsNewUsage)
	sup := supervisor.New()
	if cfg.Recovery.ReadOnly() {
		sup.SetPortRange(cfg.Recovery.PluginPortMin, cfg.Recovery.PluginPortMax)
	}
	skillDiscoverySvc := newPluginSkillDiscoveryService(deps)

	installedRoot := abs(cfg.Plugin.InstalledDir)
	registryFile := abs(cfg.Plugin.RegistryFile)

	var mgr pm.Manager
	mgr = pmimpl.New(pmimpl.Options{
		Enabled:       cfg.Plugin.Enabled,
		BasePrefix:    cfg.Plugin.BasePrefix,
		InstalledRoot: installedRoot,
		RegistryFile:  registryFile,
		CoreConfig:    cfg,
		Loader:        pmimpl.NewFSLoader(),
		Registry:      pmimpl.NewJSONRegistry(registryFile),
		HTTP:          dr,
		Supervisor:    sup,
		PostInstallManifest: func(ctx context.Context, manifest pm.Manifest) error {
			if err := syncPluginManifestPermissions(ctx, deps.DB, manifest); err != nil {
				return err
			}
			return tenantPluginSvc.SyncManifestRequiredCapabilities(ctx, manifest)
		},
		PostEnablePlugin: func(ctx context.Context, plugin pm.Plugin, apiBaseURL string) error {
			requiresDiscovery, err := pluginRequiresSkillDiscovery(plugin)
			if err != nil {
				return err
			}
			if !requiresDiscovery {
				logger.InfoF(ctx, "[plugin-enable] plugin=%s skip_plugin_skill_discovery=true", plugin.ID)
				return nil
			}
			if skillDiscoverySvc == nil {
				return fmt.Errorf("plugin skill discovery service unavailable")
			}
			discoveryToken, err := pmimpl.MintPluginAccessToken(mgr, plugin.ID)
			if err != nil {
				return fmt.Errorf("plugin skill discovery token: %w", err)
			}
			imported, err := skillDiscoverySvc.DiscoverAndImport(ctx, skillservice.DiscoverPluginSkillsInput{
				ProviderPluginID: plugin.ID,
				BaseURL:          apiBaseURL,
				BearerToken:      discoveryToken,
				Operator:         "plugin-enable",
				BundleURI:        fmt.Sprintf("plugin://%s/%s", plugin.ID, plugin.Version),
			})
			if err != nil {
				return err
			}
			logger.InfoF(ctx, "[plugin-enable] plugin=%s imported_plugin_skills=%d", plugin.ID, len(imported))
			return nil
		},
		PostUninstall: func(ctx context.Context, pluginID string) error {
			return syncPluginPermissionsRemoval(ctx, deps.DB, pluginID)
		},
		TenantInstanceCount: func(ctx context.Context, pluginID string) (int64, error) {
			return tenantPluginSvc.CountActiveByPlugin(ctx, pluginID)
		},
		TenantAccess: tenantPluginSvc.RequireEnabled,
		RuntimeCredential: func(ctx context.Context, pluginID string) (*pmimpl.PluginRuntimeCredential, error) {
			return ensurePluginRuntimeCredential(ctx, deps, cfg, pluginID)
		},
		PrepareEventFabric: func(ctx context.Context, plugin pm.Plugin, tenant, path string, provision bool, persist func(map[string]string) error) error {
			return preparePluginEventFabric(ctx, deps, plugin, tenant, path, provision, cfg.Plugin.EventFabricNamespaceOwners, persist)
		},
		PrepareRuntimeEnable: func(ctx context.Context, pluginID string) (func(context.Context) error, error) {
			return preparePluginRuntimeEnable(ctx, deps, pluginID)
		},
	})
	pmimpl.InitGlobal(mgr)
	if deps.CapabilityInvocationSvc != nil {
		deps.CapabilityInvocationSvc.BindPluginServiceTargetResolver(func(ctx context.Context, tenant, pluginID, version, requestPath string) (string, error) {
			p, err := mgr.Get(ctx, pluginID)
			if err := capservice.ValidatePluginServiceRuntime(p, version, err); err != nil {
				return "", err
			}
			return dr.ResolvePluginServiceTarget(ctx, tenant, pluginID, version, requestPath)
		})
	}
	if err := mgr.Bootstrap(ctx); err != nil {
		return nil, err
	}
	if !cfg.Plugin.Enabled {
		return mgr, nil
	}

	// ★ 绑定 Authorizer（issuer/ttl 可配）
	pmimpl.BindAuthorizer(dr, pluginIAMAuthorizer{db: deps.DB}, "powerx-auth", 60*time.Second)

	// ★ 为每个已知插件安装策略（基于 HTTPBasePath + RBAC.Resources）
	if list, err := mgr.List(ctx); err == nil {
		for _, p := range list {
			pol := pmimpl.PolicyFromPlugin(p)
			pmimpl.InstallPolicy(dr, p.ID, pol)
		}
	} else {
		logger.WarnF(ctx, "install policies: list failed: %v", err)
	}

	configurePluginInstallations(ctx, deps, cfg, mgr)
	return mgr, nil
}

func pluginRequiresSkillDiscovery(plugin pm.Plugin) (bool, error) {
	if strings.TrimSpace(plugin.Catalogs.AgentTools) != "" {
		return true, nil
	}
	root := strings.TrimSpace(plugin.Paths.Root)
	if root != "" {
		info, err := os.Stat(filepath.Join(root, "skills"))
		if err == nil && info.IsDir() {
			return true, nil
		}
	}
	if len(plugin.Agents) > 0 || len(plugin.Tools) > 0 {
		return false, fmt.Errorf("plugin %s declares legacy agents/tools but does not declare Agent Skill Bridge skills; add skills/ package or catalogs.agent_tools and expose GET /api/v1/plugin/skills", plugin.ID)
	}
	return false, nil
}

func newPluginSkillDiscoveryService(deps *shared.Deps) *skillservice.PluginSkillDiscoveryService {
	if deps == nil || deps.DB == nil {
		return nil
	}
	registryRepo := skillrepo.NewSkillRegistryRepository(deps.DB)
	bindingRepo := skillrepo.NewSkillCapabilityBindingRepository(deps.DB)
	traceRepo := skillrepo.NewSkillExecutionTraceRepository(deps.DB)
	auditRepo := skillrepo.NewSkillLifecycleAuditRepository(deps.DB)
	auditSvc := skillservice.NewAuditTraceService(traceRepo, auditRepo)
	importSvc := skillservice.NewImportService(registryRepo, auditSvc).
		WithCapabilityBindingRepository(bindingRepo)
	return skillservice.NewPluginSkillDiscoveryService(importSvc)
}

var runtimeCredentialMu sync.Mutex

func ensurePluginRuntimeCredential(ctx context.Context, deps *shared.Deps, cfg *config.Config, pluginID string) (*pmimpl.PluginRuntimeCredential, error) {
	runtimeCredentialMu.Lock()
	defer runtimeCredentialMu.Unlock()
	pluginID = strings.TrimSpace(pluginID)
	if pluginID == "" {
		return nil, fmt.Errorf("plugin_id required")
	}
	if deps == nil || deps.DB == nil {
		return nil, fmt.Errorf("database dependency missing")
	}
	if deps.TenantSvc == nil || deps.TenantSvc.Repo == nil {
		return nil, fmt.Errorf("tenant service unavailable")
	}
	if cfg == nil || strings.TrimSpace(cfg.Plugin.InstalledDir) == "" {
		return nil, fmt.Errorf("plugin runtime config missing")
	}
	credentialPath, err := runtimecredential.Path(abs(cfg.Plugin.InstalledDir), pluginID)
	if err != nil {
		return nil, err
	}
	systemTenant, err := deps.TenantSvc.Repo.EnsureSystemTenant(ctx)
	if err != nil {
		return nil, fmt.Errorf("ensure system tenant: %w", err)
	}
	systemTenantUUID := strings.TrimSpace(systemTenant.UUID.String())
	if systemTenantUUID == "" {
		return nil, fmt.Errorf("%s tenant uuid missing", tenantmodel.SystemTenantKey)
	}

	var clientID, clientSecret string
	err = deps.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		credSvc := settingservice.NewPluginInstanceConfigService(&shared.Deps{DB: tx})
		var err error
		clientID, clientSecret, err = credSvc.EnsureCredentials(ctx, systemTenantUUID, pluginID, &settingservice.ClientCredential{
			AllowedAudiences: []string{"powerx:api"}, AllowedScopes: []string{"access"},
		})
		if err != nil {
			return fmt.Errorf("ensure plugin runtime credential: %w", err)
		}
		if strings.TrimSpace(clientSecret) == "" {
			clientSecret, err = loadInstalledPluginClientSecret(ctx, credSvc, cfg, systemTenantUUID, pluginID, clientID)
			if err != nil {
				return fmt.Errorf("load installed plugin runtime credential: %w", err)
			}
		}
		if err := credSvc.ValidateStoredClientCredential(ctx, systemTenantUUID, pluginID, clientID, clientSecret, "powerx:api", "access", ""); err != nil {
			return fmt.Errorf("verify plugin runtime credential: %w", err)
		}
		// 明文写入失败时，事务回滚首次创建的 hash；不留下无法恢复的孤立凭证记录。
		if err := runtimecredential.Write(credentialPath, runtimecredential.Credential{
			TenantUUID: systemTenantUUID, ClientID: clientID, ClientSecret: clientSecret,
		}); err != nil {
			return fmt.Errorf("persist plugin runtime credential: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	return &pmimpl.PluginRuntimeCredential{
		TenantUUID:     systemTenantUUID,
		ClientID:       clientID,
		ClientSecret:   clientSecret,
		GRPCAddress:    resolvePluginRuntimeGRPCAddress(cfg),
		STSAudience:    "powerx:api",
		STSScope:       "access",
		GatewayBaseURL: resolvePluginRuntimeGatewayBaseURL(cfg),
	}, nil
}

func loadInstalledPluginClientSecret(ctx context.Context, credSvc *settingservice.PluginInstanceConfigService, cfg *config.Config, tenantUUID, pluginID, clientID string) (string, error) {
	if credSvc == nil {
		return "", fmt.Errorf("plugin credential service unavailable")
	}
	installedRoot := ""
	if cfg != nil {
		installedRoot = strings.TrimSpace(cfg.Plugin.InstalledDir)
	}
	if installedRoot == "" {
		return "", fmt.Errorf("plugin installed directory missing")
	}
	credentialPath, err := runtimecredential.Path(abs(installedRoot), pluginID)
	if err != nil {
		return "", err
	}
	reasons := make([]string, 0)
	if saved, err := runtimecredential.Read(credentialPath); err == nil {
		if saved.TenantUUID != tenantUUID || saved.ClientID != clientID {
			reasons = append(reasons, "durable credential identity mismatch")
		} else if err := credSvc.ValidateStoredClientCredential(ctx, tenantUUID, pluginID, clientID, saved.ClientSecret, "powerx:api", "access", ""); err == nil {
			return saved.ClientSecret, nil
		} else {
			reasons = append(reasons, "durable credential rejected: "+err.Error())
		}
	} else if !os.IsNotExist(err) {
		reasons = append(reasons, "durable credential file unreadable or invalid")
	}
	pattern := filepath.Join(abs(installedRoot), pluginID, "*", "config", "host-values.yaml")
	candidates, err := filepath.Glob(pattern)
	if err != nil {
		return "", fmt.Errorf("scan installed host-values: %w", err)
	}
	if len(candidates) == 0 {
		reasons = append(reasons, "host-values.yaml missing")
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return fileModTime(candidates[i]).After(fileModTime(candidates[j]))
	})
	for _, candidate := range candidates {
		secret, err := readSTSClientSecretFromHostValues(candidate, clientID)
		if err != nil {
			reasons = append(reasons, candidate+": "+err.Error())
			continue
		}
		if err := credSvc.ValidateStoredClientCredential(ctx, tenantUUID, pluginID, clientID, secret, "powerx:api", "access", ""); err == nil {
			return secret, nil
		} else {
			reasons = append(reasons, candidate+": "+err.Error())
		}
	}
	return "", fmt.Errorf("PLUGIN_RUNTIME_CREDENTIAL_UNAVAILABLE: plugin=%s tenant_uuid=%s: %s; use database repair-plugin-runtime-credentials to preview recovery", pluginID, tenantUUID, strings.Join(reasons, "; "))
}

func fileModTime(path string) time.Time {
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

func readSTSClientSecretFromHostValues(path string, clientID string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return "", fmt.Errorf("host-values unreadable or empty")
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return "", fmt.Errorf("host-values invalid YAML")
	}
	env, ok := doc["env"].(map[string]any)
	if !ok {
		return "", fmt.Errorf("host-values env missing")
	}
	id, ok := env["POWERX_STS_CLIENT_ID"].(string)
	if !ok || strings.TrimSpace(id) == "" {
		return "", fmt.Errorf("host-values POWERX_STS_CLIENT_ID missing")
	}
	if strings.TrimSpace(id) != strings.TrimSpace(clientID) {
		return "", fmt.Errorf("host-values client_id mismatch")
	}
	secret, ok := env["POWERX_STS_CLIENT_SECRET"].(string)
	if !ok || strings.TrimSpace(secret) == "" {
		return "", fmt.Errorf("host-values POWERX_STS_CLIENT_SECRET missing")
	}
	return strings.TrimSpace(secret), nil
}

func resolvePluginRuntimeGatewayBaseURL(cfg *config.Config) string {
	// 必须与 Host 配置的内部回连优先级一致；凭证注入不能用公网地址覆盖内部地址。
	for _, key := range []string{"POWERX_INTERNAL_GATEWAY_BASE_URL", "POWERX_HTTP_PROXY_BASE", "POWERX_GATEWAY_BASE_URL"} {
		if baseURL := strings.TrimSpace(os.Getenv(key)); baseURL != "" {
			return strings.TrimRight(baseURL, "/")
		}
	}
	if cfg == nil || cfg.Server.Port <= 0 {
		return ""
	}
	host := "127.0.0.1"
	if h := strings.TrimSpace(cfg.Server.Host); h != "" && h != "0.0.0.0" && h != "::" {
		host = h
	}
	return fmt.Sprintf("http://%s:%d", host, cfg.Server.Port)
}

func resolvePluginRuntimeGRPCAddress(cfg *config.Config) string {
	if addr := strings.TrimSpace(os.Getenv("POWERX_GRPC_UPSTREAM_ADDRESS")); addr != "" {
		return addr
	}
	if addr := strings.TrimSpace(os.Getenv("POWERX_GRPC_PROXY_ADDR")); addr != "" {
		return addr
	}
	host := "127.0.0.1"
	port := 9001
	if cfg != nil {
		if h := strings.TrimSpace(cfg.Server.GRPC.Host); h != "" && h != "0.0.0.0" && h != "::" {
			host = h
		}
		if cfg.Server.GRPC.Port > 0 {
			port = cfg.Server.GRPC.Port
		}
	}
	return fmt.Sprintf("%s:%d", host, port)
}

// StartPluginAutoRestore 在宿主服务完成初始化后异步恢复插件。
func StartPluginAutoRestore(ctx context.Context, mgr pm.Manager, cfg *config.Config) {
	if mgr == nil || cfg == nil || !cfg.Plugin.Enabled {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	list, err := mgr.List(ctx)
	if err != nil {
		logger.WarnF(ctx, "auto-restore: list failed: %v", err)
		return
	}
	enabledPlugins := make([]pm.Plugin, 0, len(list))
	for _, p := range list {
		logger.InfoF(ctx, "boot state: id=%s ver=%s state=%s", p.ID, p.Version, p.State)
		if p.State == pm.StateEnabled {
			enabledPlugins = append(enabledPlugins, p)
		}
	}
	parallelism := resolvePluginAutoRestoreParallelism(cfg.Plugin.AutoRestoreParallelism)
	if parallelism > len(enabledPlugins) {
		parallelism = len(enabledPlugins)
	}

	logger.InfoF(ctx, "auto-restore scanned=%d enabled=%d parallelism=%d", len(list), len(enabledPlugins), parallelism)
	if len(enabledPlugins) == 0 {
		return
	}
	go runAutoRestoreWorkers(ctx, mgr, enabledPlugins, parallelism)
}

func runAutoRestoreWorkers(ctx context.Context, mgr pm.Manager, enabledPlugins []pm.Plugin, parallelism int) {
	if parallelism <= 1 || len(enabledPlugins) <= 1 {
		for _, p := range enabledPlugins {
			if err := mgr.Enable(ctx, p.ID); err != nil {
				logger.WarnF(ctx, "auto-restore failed: id=%s err=%v", p.ID, err)
			} else {
				logger.InfoF(ctx, "auto-restore ok: id=%s", p.ID)
			}
		}
		return
	}
	jobs := make(chan pm.Plugin, len(enabledPlugins))
	var wg sync.WaitGroup
	for i := 0; i < parallelism; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for p := range jobs {
				if err := mgr.Enable(ctx, p.ID); err != nil {
					logger.WarnF(ctx, "auto-restore failed: id=%s err=%v", p.ID, err)
				} else {
					logger.InfoF(ctx, "auto-restore ok: id=%s", p.ID)
				}
			}
		}()
	}
	for _, p := range enabledPlugins {
		jobs <- p
	}
	close(jobs)
	wg.Wait()
}

func resolvePluginAutoRestoreParallelism(cfgValue int) int {
	// 优先级：env > config.yaml > default(1)
	n := cfgValue
	if n < 1 {
		n = 1
	}

	// 兼容项目前缀环境变量与历史变量
	raw := strings.TrimSpace(os.Getenv("CORE_X_PLUGIN_AUTORESTORE_PARALLELISM"))
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("PX_PLUGIN_AUTORESTORE_PARALLELISM"))
	}
	if raw != "" {
		if envN, err := strconv.Atoi(raw); err == nil && envN > 0 {
			n = envN
		}
	}

	// 防止误配置过大并发导致本机抖动
	if n > 8 {
		return 8
	}
	return n
}

func seedPluginEventFabric(ctx context.Context, deps *shared.Deps, tenantUUID, pluginID string) error {
	if deps == nil || deps.EventFabric == nil || deps.EventFabric.Seeder == nil {
		return nil
	}
	manager := pmimpl.GetPluginManager()
	if manager == nil {
		return fmt.Errorf("plugin manager is not initialized")
	}
	plugin, err := manager.Get(ctx, pluginID)
	if err != nil {
		return fmt.Errorf("load plugin %s: %w", pluginID, err)
	}
	if pluginbinding.Declared(plugin) {
		return fmt.Errorf("EVENT_FABRIC_INSTALL_PREPARATION_REQUIRED: use explicit tenant activation")
	}
	manifestPath, err := autoseed.ResolveManifestPath(plugin)
	if err != nil {
		return fmt.Errorf("resolve event manifest: %w", err)
	}
	if manifestPath == "" {
		logger.DebugF(ctx, "[plugin-bootstrap] no event_fabric manifest found for plugin=%s", pluginID)
		return nil
	}

	file, err := os.Open(manifestPath)
	if err != nil {
		return fmt.Errorf("open %s: %w", manifestPath, err)
	}
	defer file.Close()

	doc, err := manifest.Parse(file)
	if err != nil {
		return fmt.Errorf("parse %s: %w", manifestPath, err)
	}

	seedCtx := manifest.SeedContext{
		TenantUUID:    tenantUUID,
		PluginID:      plugin.ID,
		PluginVersion: plugin.Version,
		Operator:      "plugin-bootstrap",
		Variables:     autoseed.BuildSeedVariables(plugin),
	}
	if _, err := deps.EventFabric.Seeder.ApplyManifest(ctx, doc, seedCtx); err != nil {
		return err
	}
	logger.InfoF(ctx, "[plugin-bootstrap] event_fabric seeded plugin=%s tenant=%s manifest=%s", pluginID, tenantUUID, manifestPath)
	return nil
}
