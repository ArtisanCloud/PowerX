package shared

import (
	"context"
	"fmt"
	"net/http"
	"time"

	market "github.com/ArtisanCloud/PowerX/internal/infra/plugin/marketplace"
	pluginservice "github.com/ArtisanCloud/PowerX/internal/service/plugin"
	marketsvc "github.com/ArtisanCloud/PowerX/internal/service/plugin_marketplace"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/ArtisanCloud/PowerX/pkg/utils/logger"
)

// TenantPluginService supplies the host's purchase policy to tenant lifecycle and runtime checks.
func (d *Deps) TenantPluginService() *pluginservice.TenantPluginInstanceService {
	return pluginservice.NewTenantPluginInstanceService(d.DB).WithEntitlementCheck(d.RequirePluginEntitlement)
}

// RequirePluginEntitlement uses the active installation record to select the issuing market.
func (d *Deps) RequirePluginEntitlement(ctx context.Context, tenantUUID, pluginID string) error {
	p, err := installedPluginForEntitlement(ctx, pluginID)
	if err != nil {
		return err
	}
	return d.PluginMarketplace.RequireEntitlement(ctx, tenantUUID, p)
}

// PluginPurchaseRequired reports whether a public route must enter through tenant authentication.
func (d *Deps) PluginPurchaseRequired(ctx context.Context, pluginID string) (bool, error) {
	p, err := installedPluginForEntitlement(ctx, pluginID)
	return p.InstallOrigin.PurchaseRequired, err
}

func installedPluginForEntitlement(ctx context.Context, pluginID string) (plugin_mgr.Plugin, error) {
	if mgr := plugin_mgr.CurrentPluginManager(); mgr != nil {
		p, err := mgr.Get(ctx, pluginID)
		if err == nil || plugin_mgr.IsCode(err, plugin_mgr.CodeNotFound) {
			// Local debug hosts can mount without an installation record.
			return p, nil
		}
	}
	return plugin_mgr.Plugin{}, dto.NewErrorWithCode(http.StatusServiceUnavailable, "PLUGIN_RUNTIME_UNAVAILABLE", "无法读取宿主插件安装记录", nil)
}

func newPluginMarketplace(opts *DepsOptions) *marketsvc.Service {
	client := market.NewClient(opts.PluginMarketplaceAPI, opts.PluginMarketplaceToken, &http.Client{Timeout: 20 * time.Second})
	service := marketsvc.NewService(client, opts.RuntimeIdentity.Version, func(ctx context.Context) ([]plugin_mgr.Plugin, error) {
		if opts.RuntimeIdentity.Manager == nil {
			return nil, fmt.Errorf("plugin manager unavailable")
		}
		mgr, err := opts.RuntimeIdentity.Manager()
		if err != nil {
			return nil, err
		}
		return mgr.List(ctx)
	})
	if err := service.ConfigureDeployment(opts.ProductInformation, opts.PluginMarketplacePublicSite); err != nil {
		logger.WarnF(context.Background(), "plugin.marketplace.public_site_url 无效，已暂停网址关联；实例登记与本地安装可继续")
	}
	if client.Configured() {
		store, err := market.OpenDistributionStore(opts.PluginMarketplaceStateDirectory, client.SourceID(), opts.EnvironmentID)
		service.ConfigureDistribution(store, opts.PluginMarketplaceEnrollment, opts.PluginMarketplaceHeartbeat, err)
	}
	return service
}
