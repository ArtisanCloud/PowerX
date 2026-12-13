package plugin_identity

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	cap "github.com/ArtisanCloud/PowerX/internal/service/capability_registry"
	tenantmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/tenant"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/stsproof"
)

const credentialSchema = "powerx.iam.plugin-identity-credential/v1"

var credentialPattern = regexp.MustCompile(`^pxic_v1_[A-Za-z0-9_-]{43}$`)

type identityCredential struct {
	Schema      string    `json:"schema"`
	AccessToken string    `json:"access_token"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// 仅在 Core 内部保存。凭证和原始票据都不进入缓存正文。
type identityGrant struct {
	PluginID   string
	TenantUUID string
	RuntimeJTI string
	ProofHash  string
	ExpiresAt  time.Time
}

func (s *Service) grantKey(token string) string {
	return "iam:identity-credential:v1:" + s.opts.Namespace + ":" + hash(token)
}

// 只有宿主启动的系统租户插件进程可以跨租户交换。目标始终由 Core 签发的票据确定。
func (s *Service) checkRuntime(ctx context.Context, grant *identityGrant) error {
	c := reqctx.GetClaims(ctx)
	if c == nil || c.Issuer != "powerx-sts" || c.Scope != "access" || c.IsRoot ||
		c.UserUUID != "" || c.MemberUUID != "" || c.PluginID != grant.PluginID || c.ID != grant.RuntimeJTI {
		return failure(403, "IAM_CONTEXT_PLUGIN_FORBIDDEN")
	}
	if err := stsproof.Verify(ctx, s.store, c); err != nil {
		if errors.Is(err, stsproof.ErrUnavailable) {
			return failure(503, "IAM_CONTEXT_UNAVAILABLE")
		}
		return failure(401, "IAM_CONTEXT_SERVICE_CREDENTIAL_INVALID")
	}
	if c.TenantUUID == grant.TenantUUID {
		return nil
	}
	runtimeTenant, err := s.repo.Tenant(ctx, c.TenantUUID)
	if err != nil {
		return failure(503, "IAM_CONTEXT_UNAVAILABLE")
	}
	if runtimeTenant.Key != tenantmodel.SystemTenantKey || runtimeTenant.Status != tenantmodel.TenantStatusActive {
		return failure(403, "IAM_CONTEXT_TENANT_FORBIDDEN")
	}
	return nil
}

// 外层 STS 证明调用的进程，内层凭证仅授权这一次身份解析。两端的授权实时复核。
func (s *Service) identityActor(ctx context.Context, grant *identityGrant) (string, error) {
	caller, err := s.serviceActor(ctx)
	if err != nil || grant == nil {
		return caller, err
	}
	if !s.clock().Before(grant.ExpiresAt) {
		return "", failure(401, "IAM_CONTEXT_SERVICE_CREDENTIAL_EXPIRED")
	}
	if err := s.checkRuntime(ctx, grant); err != nil {
		return "", err
	}
	if caller != grant.TenantUUID {
		target, err := cap.NewGrantStatusService(s.db).PluginSTSAccess(ctx, grant.TenantUUID, grant.PluginID)
		if err != nil {
			return "", serviceGrantError(err)
		}
		if !target.Granted[CapabilityID] {
			return "", failure(403, "IAM_CONTEXT_SERVICE_FORBIDDEN")
		}
	}
	return grant.TenantUUID, nil
}

func (s *Service) exchangeCredential(ctx context.Context, reference string, ws bool) (out identityCredential, err error) {
	var p proof
	defer func() { s.logRejected(ctx, "exchange", p, err) }()
	if !s.ready() {
		return out, failure(503, "IAM_CONTEXT_UNAVAILABLE")
	}
	c := reqctx.GetClaims(ctx)
	if c == nil || c.Issuer != "powerx-sts" || c.ExpiresAt == nil {
		return out, failure(401, "IAM_CONTEXT_SERVICE_CREDENTIAL_INVALID")
	}
	if ws {
		p, err = s.loadWSProof(ctx, WSQuery{Schema: WSQuerySchema, Handle: reference})
	} else {
		p, err = s.loadRequestProof(ctx, Query{Schema: QuerySchema, ContextTicket: reference})
	}
	if err != nil {
		return out, err
	}
	expires := s.clock().UTC().Add(30 * time.Second)
	if p.ExpiresAt.Before(expires) {
		expires = p.ExpiresAt
	}
	if c.ExpiresAt.Time.Before(expires) {
		expires = c.ExpiresAt.Time
	}
	grant := identityGrant{PluginID: p.PluginID, TenantUUID: p.TenantUUID, RuntimeJTI: c.ID, ProofHash: hash(reference), ExpiresAt: expires}
	if _, err = s.identityActor(ctx, &grant); err != nil {
		return out, err
	}
	if _, _, err = s.subject(ctx, p); err != nil {
		return out, err
	}
	raw, err := json.Marshal(grant)
	if err != nil {
		return out, failure(503, "IAM_CONTEXT_UNAVAILABLE")
	}
	random := make([]byte, 32)
	if _, err = rand.Read(random); err != nil {
		return out, failure(503, "IAM_CONTEXT_UNAVAILABLE")
	}
	token := "pxic_v1_" + base64.RawURLEncoding.EncodeToString(random)
	ttl := expires.Sub(s.clock())
	if ttl <= 0 {
		return out, failure(401, "IAM_CONTEXT_SERVICE_CREDENTIAL_EXPIRED")
	}
	if err = s.store.Set(ctx, s.grantKey(token), raw, ttl); err != nil {
		return out, failure(503, "IAM_CONTEXT_UNAVAILABLE")
	}
	return identityCredential{Schema: credentialSchema, AccessToken: token, ExpiresAt: expires}, nil
}

func (s *Service) loadGrant(ctx context.Context, token, reference string) (*identityGrant, error) {
	if !s.ready() {
		return nil, failure(503, "IAM_CONTEXT_UNAVAILABLE")
	}
	if !credentialPattern.MatchString(token) {
		return nil, failure(401, "IAM_CONTEXT_SERVICE_CREDENTIAL_INVALID")
	}
	raw, err := s.store.Get(ctx, s.grantKey(token))
	if err != nil {
		return nil, failure(503, "IAM_CONTEXT_UNAVAILABLE")
	}
	if len(raw) == 0 {
		return nil, failure(401, "IAM_CONTEXT_SERVICE_CREDENTIAL_EXPIRED")
	}
	var grant identityGrant
	if json.Unmarshal(raw, &grant) != nil || canonical(grant.TenantUUID) == "" || grant.PluginID == "" || grant.RuntimeJTI == "" {
		return nil, failure(503, "IAM_CONTEXT_UNAVAILABLE")
	}
	if grant.ProofHash != hash(reference) {
		return nil, failure(403, "IAM_CONTEXT_REQUEST_FORBIDDEN")
	}
	return &grant, nil
}
