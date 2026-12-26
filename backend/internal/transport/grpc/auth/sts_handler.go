package authgrpc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	commonv1 "github.com/ArtisanCloud/PowerX/api/grpc/gen/go/common/v1"
	stsv1 "github.com/ArtisanCloud/PowerX/api/grpc/gen/go/powerx/auth/sts/v1"

	"github.com/ArtisanCloud/PowerX/internal/app/shared"
	"github.com/ArtisanCloud/PowerX/internal/service/setting"
	"github.com/ArtisanCloud/PowerX/pkg/cache"
	tenantrepo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/tenant"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/stsproof"
	"gorm.io/gorm"
)

type STSServiceServer struct {
	stsv1.UnimplementedSTSServiceServer
	issuer        string
	ring          *KeyRing
	cred          *setting.PluginInstanceConfigService
	tenantRepo    *tenantrepo.TenantRepository
	issuanceStore cache.ICache
}

func NewSTSServiceServer(deps *shared.Deps) *STSServiceServer {
	return NewSTSServiceServerWithRing(deps, NewDefaultKeyRing(deps))
}
func NewSTSServiceServerWithRing(deps *shared.Deps, ring *KeyRing) *STSServiceServer {
	// 默认 issuer（gRPC 验证不校验 issuer，仅用于回显）
	issuer := "powerx-sts"
	srv := &STSServiceServer{issuer: issuer, ring: ring, issuanceStore: cache.GetCache()}
	if deps != nil {
		srv.cred = setting.NewPluginInstanceConfigService(deps)
		if deps.TenantSvc != nil && deps.TenantSvc.Repo != nil {
			srv.tenantRepo = deps.TenantSvc.Repo
		} else if deps.DB != nil {
			srv.tenantRepo = tenantrepo.NewTenantRepository(deps.DB)
		}
	}
	return srv
}

/******** meta helpers ********/
func okMeta(ctx context.Context, reqID string) *commonv1.ResponseMeta {
	if reqID == "" {
		reqID = reqctx.GetTraceID(ctx)
	}
	return &commonv1.ResponseMeta{Code: 200, Message: "success", Timestamp: time.Now().Unix(), RequestId: reqID}
}
func badMeta(ctx context.Context, code int32, msg, reqID string) *commonv1.ResponseMeta {
	return &commonv1.ResponseMeta{Code: code, Message: msg, Timestamp: time.Now().Unix(), RequestId: reqID}
}

/******** Exchange ********/
func (s *STSServiceServer) Exchange(ctx context.Context, req *stsv1.ExchangeRequest) (*stsv1.ExchangeResponse, error) {
	// 1) 鉴别调用方：优先 client_credentials（plugin_id + tenant_uuid）
	var subject string
	var tenantID uint64
	var tenantUUID string
	var pluginID string
	if cid, sec := req.GetClientId(), req.GetClientSecret(); cid != "" && sec != "" {
		// 解析 client_id（格式：<pluginID>.<tenantUUID>，兼容旧的 tenantID 格式）
		pID, tenantUUIDToken, tenantIDToken, perr := parseClientID(cid)
		if perr != nil {
			return &stsv1.ExchangeResponse{Meta: badMeta(ctx, 400, "invalid client_id format", req.GetCtx().GetRequestId())}, nil
		}
		resolveTenant := func() error {
			switch {
			case tenantUUIDToken != "":
				id, uuidStr, err := s.lookupTenantByUUID(ctx, tenantUUIDToken)
				if err != nil {
					return err
				}
				tenantID = id
				tenantUUID = uuidStr
			case tenantIDToken != 0:
				id, uuidStr, err := s.lookupTenantByID(ctx, tenantIDToken)
				if err != nil {
					return err
				}
				tenantID = id
				tenantUUID = uuidStr
			default:
				return errors.New("tenant identifier missing")
			}
			return nil
		}
		if err := resolveTenant(); err != nil {
			return &stsv1.ExchangeResponse{Meta: badMeta(ctx, 400, err.Error(), req.GetCtx().GetRequestId())}, nil
		}
		pluginID = pID

		// 校验凭证与能力约束
		if s.cred == nil {
			return &stsv1.ExchangeResponse{Meta: badMeta(ctx, 500, "sts not initialized", req.GetCtx().GetRequestId())}, nil
		}
		wantAud := req.GetAudience()
		wantScope := req.GetScope()
		if err := s.cred.VerifyClient(ctx, tenantUUID, pluginID, cid, sec, wantAud, wantScope, ""); err != nil {
			return &stsv1.ExchangeResponse{Meta: badMeta(ctx, 401, "invalid client credentials", req.GetCtx().GetRequestId())}, nil
		}
		subject = "client:" + cid
	} else if req.GetSubjectToken() != "" {
		// 预留：基于 subject_token 的交换（未实现）
		subject = "subject_token"
	} else {
		return &stsv1.ExchangeResponse{Meta: badMeta(ctx, 400, "missing subject_token or client credentials", req.GetCtx().GetRequestId())}, nil
	}

	// 2) audience/scope/ttl
	aud := req.GetAudience()
	if aud == "" {
		aud = "powerx:api"
	}
	scope := req.GetScope()
	if scope == "" {
		scope = "access"
	}
	ttl := time.Duration(req.GetTtlSeconds())
	if ttl <= 0 {
		ttl = 300
	}
	ttlDur := ttl * time.Second

	// 3) 代办主体 → CoreXClaims
	if a := req.GetActor(); a != nil {
		if uuidStr := strings.TrimSpace(a.GetTenantUuid()); uuidStr != "" {
			// 客户端凭据只证明其注册租户。跨租户请求须由 IAM 按网关票据核实。
			if pluginID != "" && !strings.EqualFold(uuidStr, tenantUUID) {
				return &stsv1.ExchangeResponse{Meta: badMeta(ctx, 403, "STS_ACTOR_TENANT_MISMATCH", req.GetCtx().GetRequestId())}, nil
			}
			id, resolvedUUID, err := s.lookupTenantByUUID(ctx, uuidStr)
			if err != nil {
				return &stsv1.ExchangeResponse{Meta: badMeta(ctx, 400, err.Error(), req.GetCtx().GetRequestId())}, nil
			}
			tenantID = id
			tenantUUID = resolvedUUID
		}
		switch a.GetKind() {
		case stsv1.ActorKind_ACTOR_KIND_USER:
			_ = a.GetUserId()
		case stsv1.ActorKind_ACTOR_KIND_CUSTOMER:
			_ = a.GetMemberId()
		}
	}

	if tenantID == 0 || tenantUUID == "" {
		return &stsv1.ExchangeResponse{Meta: badMeta(ctx, 400, "tenant_uuid required", req.GetCtx().GetRequestId())}, nil
	}

	// 4) 构造并签发 JWT（使用 KeyRing 的 HS256 key，并附带 kid，便于 gRPC 拦截器验证）
	now := time.Now()
	claims := &reqctx.CoreXClaims{
		TenantUUID: tenantUUID,
		TenantID:   tenantID,
		Scope:      scope,
		PluginID:   pluginID,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        uuid.NewString(),
			Issuer:    s.issuer,
			Subject:   subject,
			Audience:  []string{aud},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(ttlDur)),
		},
	}
	// 选择 kid & key：按 Actor 决定 kid；若无则取 default
	kid := s.ring.ResolveKIDForActor(req.GetActor())
	key := s.ring.GetHSByKID(kid)
	if len(key) == 0 {
		kid = "default"
		key = s.ring.GetHSByKID("default")
	}
	if len(key) == 0 {
		return &stsv1.ExchangeResponse{Meta: badMeta(ctx, 500, "no signing key", req.GetCtx().GetRequestId())}, nil
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	tok.Header["kid"] = kid
	ss, err := tok.SignedString(key)
	if err != nil {
		return &stsv1.ExchangeResponse{Meta: badMeta(ctx, 500, "sign failed: "+err.Error(), req.GetCtx().GetRequestId())}, nil
	}
	// 共享 JWT 验签密钥不能证明令牌经过了 Core 的凭据交换。
	// 已配置的缓存故障时拒绝签发；没有缓存的 legacy fixture 保持原入口行为，
	// 但其令牌不能用于需要签发证明的新服务能力。
	if store := s.issuanceStore; store != nil && pluginID != "" {
		if err := stsproof.Record(ctx, store, claims); err != nil {
			return &stsv1.ExchangeResponse{Meta: badMeta(ctx, 503, "STS_ISSUANCE_UNAVAILABLE", req.GetCtx().GetRequestId())}, nil
		}
	}

	return &stsv1.ExchangeResponse{
		Meta: okMeta(ctx, req.GetCtx().GetRequestId()),
		Data: &stsv1.ExchangeData{
			AccessToken: ss,
			TokenType:   "Bearer",
			ExpiresIn:   int64(ttlDur.Seconds()),
			Audience:    aud,
			Scope:       scope,
			Issuer:      s.issuer,
			Subject:     subject,
			IssuedAt:    now.Unix(),
		},
	}, nil
}

// parseClientID: 约定 client_id = "<pluginID>.<tenantUUID>"，兼容 legacy "<pluginID>.<tenantID>"
func parseClientID(cid string) (pluginID string, tenantUUID string, tenantID uint64, err error) {
	parts := strings.Split(cid, ".")
	if len(parts) < 2 {
		return "", "", 0, errors.New("invalid")
	}
	suffix := parts[len(parts)-1]
	pluginID = strings.Join(parts[:len(parts)-1], ".")
	if pluginID == "" || strings.TrimSpace(suffix) == "" {
		return "", "", 0, errors.New("invalid")
	}
	if _, parseErr := uuid.Parse(suffix); parseErr == nil {
		return pluginID, suffix, 0, nil
	}
	var legacyID uint64
	for i := 0; i < len(suffix); i++ {
		if suffix[i] < '0' || suffix[i] > '9' {
			return "", "", 0, errors.New("invalid")
		}
		legacyID = legacyID*10 + uint64(suffix[i]-'0')
	}
	if legacyID == 0 {
		return "", "", 0, errors.New("invalid")
	}
	return pluginID, "", legacyID, nil
}

func (s *STSServiceServer) lookupTenantByID(ctx context.Context, id uint64) (uint64, string, error) {
	if id == 0 {
		return 0, "", errors.New("tenant id required")
	}
	if s.tenantRepo == nil {
		return 0, "", errors.New("tenant repository unavailable")
	}
	tenant, err := s.tenantRepo.GetByID(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, "", fmt.Errorf("tenant id %d not found", id)
		}
		return 0, "", err
	}
	uuid := strings.TrimSpace(tenant.UUID.String())
	if uuid == "" {
		return 0, "", fmt.Errorf("tenant id %d missing uuid", id)
	}
	return tenant.ID, uuid, nil
}

func (s *STSServiceServer) lookupTenantByUUID(ctx context.Context, uuid string) (uint64, string, error) {
	if uuid = strings.TrimSpace(uuid); uuid == "" {
		return 0, "", errors.New("tenant_uuid required")
	}
	if s.tenantRepo == nil {
		return 0, "", errors.New("tenant repository unavailable")
	}
	tenant, err := s.tenantRepo.GetByUUID(ctx, uuid)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, "", fmt.Errorf("tenant uuid %s not found", uuid)
		}
		return 0, "", err
	}
	return tenant.ID, tenant.UUID.String(), nil
}

/******** Introspect（可选） ********/
func (s *STSServiceServer) Introspect(ctx context.Context, req *stsv1.IntrospectRequest) (*stsv1.IntrospectResponse, error) {
	claims, _ := s.parseByKID(req.GetAccessToken())
	if claims == nil {
		return &stsv1.IntrospectResponse{Meta: okMeta(ctx, ""), Data: &stsv1.IntrospectData{Active: false}}, nil
	}
	aud := ""
	if len(claims.Audience) > 0 {
		aud = claims.Audience[0]
	}
	return &stsv1.IntrospectResponse{
		Meta: okMeta(ctx, ""),
		Data: &stsv1.IntrospectData{
			Active:   true,
			Audience: aud,
			Issuer:   claims.Issuer,
			Subject:  claims.Subject,
			Exp:      claims.ExpiresAt.Time.Unix(),
			Scope:    claims.Scope,
		},
	}, nil
}

// 先按 header.kid 取 key 解析；失败则兜底多密钥尝试
func (s *STSServiceServer) parseByKID(tokenStr string) (*reqctx.CoreXClaims, error) {
	if strings.TrimSpace(tokenStr) == "" {
		return nil, jwt.ErrTokenMalformed
	}
	parser := jwt.NewParser(jwt.WithValidMethods([]string{"HS256"}))

	// 方案 A：一次 Parse，Keyfunc 根据 kid 决定 key
	t, err := parser.ParseWithClaims(tokenStr, &reqctx.CoreXClaims{}, func(token *jwt.Token) (interface{}, error) {
		if kidRaw, ok := token.Header["kid"]; ok {
			if kid, ok := kidRaw.(string); ok && kid != "" {
				if k := s.ring.GetHSByKID(kid); len(k) > 0 {
					return k, nil
				}
			}
		}
		// 没有 kid 就给一个任意 key（会失败，然后再走 B 兜底）
		if k := s.ring.FirstHS(); len(k) > 0 {
			return k, nil
		}
		return []byte(""), nil
	})
	if err == nil && t != nil {
		if c, ok := t.Claims.(*reqctx.CoreXClaims); ok && t.Valid {
			return c, nil
		}
	}

	// 方案 B：兜底多密钥尝试
	for _, k := range s.ring.AllHS() {
		if tt, e := parser.ParseWithClaims(tokenStr, &reqctx.CoreXClaims{}, func(token *jwt.Token) (interface{}, error) {
			return k, nil
		}); e == nil && tt != nil && tt.Valid {
			if c, ok := tt.Claims.(*reqctx.CoreXClaims); ok {
				return c, nil
			}
		}
	}
	return nil, jwt.ErrTokenInvalidClaims
}
