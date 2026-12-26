package plugin_marketplace

import (
	"context"
	"net/http"
	"time"

	market "github.com/ArtisanCloud/PowerX/internal/infra/plugin/marketplace"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
)

// Entitlement queries Marketplace for this host and tenant. Each decision is live so
// revocation applies to the next request or revalidated WebSocket message.
func (s *Service) Entitlement(ctx context.Context, id, tenantUUID string) (market.Entitlement, error) {
	if !validID.MatchString(id) {
		return market.Entitlement{}, invalid("插件 ID 无效")
	}
	tenantUUID, err := reqctx.CanonicalTenantUUID(tenantUUID)
	if err != nil {
		return market.Entitlement{}, invalid("授权查询需要有效的当前租户 UUID")
	}
	if s == nil || s.client == nil || !s.client.Configured() {
		return market.Entitlement{}, &market.Error{Status: 503, Code: "plugin_purchase_unavailable", Message: "暂时无法核实插件授权"}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	result, err := s.client.Entitlement(ctx, id, tenantUUID)
	if s.distribution != nil {
		s.distribution.authenticationError(err)
	}
	if err != nil {
		return market.Entitlement{}, err
	}
	switch result.Status {
	case "free", "not_purchased", "pending_payment", "entitled", "inactive", "unavailable":
		return result, nil
	default:
		return market.Entitlement{}, &market.Error{Status: 502, Code: "MARKETPLACE_INVALID_RESPONSE", Message: "Marketplace 返回了未知的插件授权状态"}
	}
}

// RequireEntitlement allows a paid installation only on the market that issued it.
func (s *Service) RequireEntitlement(ctx context.Context, tenantUUID string, p plugin_mgr.Plugin) error {
	if !p.InstallOrigin.PurchaseRequired {
		return nil
	}
	if s == nil || s.client == nil || !p.InstallOrigin.SameSource(s.Origin()) {
		return purchaseUnavailable()
	}
	result, err := s.Entitlement(ctx, p.ID, tenantUUID)
	if err != nil {
		return purchaseUnavailable()
	}
	switch result.Status {
	case "entitled":
		return nil
	case "not_purchased", "pending_payment":
		return dto.NewErrorWithCode(http.StatusForbidden, "plugin_purchase_required", "当前租户须先购买此插件", nil)
	case "inactive":
		return dto.NewErrorWithCode(http.StatusForbidden, "plugin_entitlement_inactive", "当前租户的插件授权已失效", nil)
	default:
		return purchaseUnavailable()
	}
}

func purchaseUnavailable() error {
	return dto.NewErrorWithCode(http.StatusServiceUnavailable, "plugin_purchase_unavailable", "暂时无法核实插件授权，请稍后重试", nil)
}

// PurchaseDenied reports a confirmed tenant denial, separate from a failed lookup.
func PurchaseDenied(err error) bool {
	switch dto.CodeOf(err) {
	case "plugin_purchase_required", "plugin_entitlement_inactive":
		return true
	default:
		return false
	}
}
