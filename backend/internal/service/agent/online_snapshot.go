package agent

import (
	"context"
	"fmt"
	"sync"
	"time"

	dbmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/modeldiscovery"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"golang.org/x/sync/singleflight"
)

// 目录仅在被访问时刷新，无后台轮询。手动刷新不受窗口和短暂故障退避限制。
const catalogRefreshAfter = 6 * time.Hour
const catalogRetryAfter = time.Minute

var catalogReads singleflight.Group

type catalogRetry struct {
	until time.Time
	code  string
}

var catalogRetries = struct {
	sync.Mutex
	pending map[string]catalogRetry
}{pending: make(map[string]catalogRetry)}

func transientCatalogFailure(err error) bool {
	switch dto.CodeOf(err) {
	case "AI_MODEL_DISCOVERY_TIMEOUT", "AI_MODEL_DISCOVERY_UNREACHABLE":
		return true
	case "AI_MODEL_DISCOVERY_UPSTREAM_FAILED":
		status, _ := dto.DetailsOf(err)["upstream_status"].(int)
		return status == 408 || status == 429 || status >= 500 && status < 600
	}
	return false
}

func (s *AgentSettingService) tenantOnlineCatalog(ctx context.Context, env string, tenant *string, modality, provider, app string) (*OnlineModelCatalog, error) {
	if _, supported := modeldiscovery.ProviderSpec(provider); !supported {
		return nil, nil
	}
	if s == nil || s.db == nil || tenant == nil || *tenant == "" {
		return nil, syncError(409, "AI_SETTINGS_PROVIDER_NOT_CONFIGURED")
	}
	in := OnlineModelSyncRequest{Provider: provider, App: app, Env: dbmodel.CanonicalAIEnvironment(env), Modality: modality, Action: "refresh"}
	conn, err := s.savedCatalogConnection(ctx, in.Env, *tenant, provider)
	if err != nil {
		return nil, err
	}
	return s.readConnectionCatalog(ctx, *tenant, in, conn)
}

// readConnectionCatalog 只复用同一租户、环境、应用、连接和凭据的快照。
// 仅网络故障可以退回原快照。认证失败、连接发生变更或合法的空目录都不走回退。
func (s *AgentSettingService) readConnectionCatalog(ctx context.Context, tenant string, in OnlineModelSyncRequest, conn modeldiscovery.Input) (*OnlineModelCatalog, error) {
	scope := boundCatalogScope(tenant, in.Env, in.Provider, in.App, in.connectionID)
	fingerprint := connectionFingerprint(conn)
	read := func() (*OnlineModelCatalog, error) {
		item, err := findOnlineCatalogSetting(ctx, s.settingRepo, tenant, in.Env, in.Provider, scope, false)
		if err != nil {
			return nil, err
		}
		snapshot, err := decodeOnlineCatalog(item)
		if err != nil || snapshot == nil {
			return nil, err
		}
		if snapshot.Fingerprint != fingerprint {
			// A managed binding may be reused only after an explicit refresh on the
			// changed gateway. Reading through the legacy primary path must not
			// accidentally reactivate it.
			if in.connectionID != "" {
				return nil, syncError(409, "AI_MODEL_SYNC_CONNECTION_CHANGED")
			}
			if supportedConnection(in.Provider) {
				_, credential, e := s.connection(ctx, tenant, in.Env, in.Provider, PrimaryConnectionUUID(tenant, in.Env, in.Provider))
				if e != nil {
					return nil, e
				}
				if credential.Data[policyField] != nil {
					return nil, syncError(409, "AI_MODEL_SYNC_CONNECTION_CHANGED")
				}
			}
			return nil, nil
		}
		return &snapshot.OnlineModelCatalog, nil
	}
	saved, err := read()
	if err != nil {
		return nil, err
	}
	if saved != nil {
		if at, e := time.Parse(time.RFC3339, saved.UpdatedAt); e == nil && time.Since(at) < catalogRefreshAfter {
			return saved, nil
		}
	}
	key := fmt.Sprintf("%p/%s/%s/%s", s.db.Statement.ConnPool, tenant, onlineCatalogKey(in.Env, in.Provider, scope), fingerprint)
	if saved != nil {
		key += "/" + saved.Revision
		catalogRetries.Lock()
		retry := catalogRetries.pending[key]
		catalogRetries.Unlock()
		if time.Now().Before(retry.until) {
			saved.Stale, saved.RefreshError = true, retry.code
			return saved, nil
		}
	}
	_, err, _ = catalogReads.Do(key, func() (any, error) {
		_, e := s.SyncOnlineModels(ctx, tenant, in)
		return nil, e
	})
	if err != nil {
		code := dto.CodeOf(err)
		if ctx.Err() != nil || saved == nil || !transientCatalogFailure(err) {
			return nil, err
		}
		current, e := s.onlineCatalogConnection(ctx, tenant, in)
		if e != nil || connectionFingerprint(current) != fingerprint {
			return nil, syncError(409, "AI_MODEL_SYNC_CONNECTION_CHANGED")
		}
		// 退避记录不包含密钥、型号或业务数据，并且只对应失败时的快照版本。
		catalogRetries.Lock()
		if len(catalogRetries.pending) >= 512 {
			for k, entry := range catalogRetries.pending {
				if !time.Now().Before(entry.until) {
					delete(catalogRetries.pending, k)
				}
			}
		}
		if len(catalogRetries.pending) < 512 {
			catalogRetries.pending[key] = catalogRetry{time.Now().Add(catalogRetryAfter), code}
		}
		catalogRetries.Unlock()
		saved.Stale, saved.RefreshError = true, code
		return saved, nil
	}
	// 不共享同一可变模型切片。读取结果时再核对指纹，不能把并发变更后的目录给旧连接。
	fresh, err := read()
	if err == nil && fresh == nil {
		return nil, syncError(409, "AI_MODEL_SYNC_CONNECTION_CHANGED")
	}
	return fresh, err
}
