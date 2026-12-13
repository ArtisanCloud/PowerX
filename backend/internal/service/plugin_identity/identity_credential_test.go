package plugin_identity

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	cap "github.com/ArtisanCloud/PowerX/internal/service/capability_registry"
	core "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	cm "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	sm "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/setting"
	tm "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/tenant"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/stsproof"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func (f fixture) runtimeContext(t *testing.T, key string) context.Context {
	t.Helper()
	id := uuid.New()
	require.NoError(t, f.db.Create(&tm.Tenant{PowerUUIDModel: core.PowerUUIDModel{UUID: id}, Key: key, Name: key, Status: tm.TenantStatusActive}).Error)
	require.NoError(t, f.db.Create(&cm.CapabilityRegistration{CapabilityID: CapabilityID, TenantUUID: id.String(), ContractRef: "v1", Status: "published", Version: 1, RoutingPolicyID: uuid.New()}).Error)
	cred, err := json.Marshal(map[string]any{"client_id": "runtime", "allowed_capabilities": []string{CapabilityID}})
	require.NoError(t, err)
	require.NoError(t, f.db.Create(&sm.PluginInstanceConfig{TenantUUID: id.String(), PluginID: f.plugin, Key: "auth.credentials", Enabled: true, ValueJSON: cred}).Error)
	claims := reqctx.CoreXClaims{TenantUUID: id.String(), PluginID: f.plugin, Scope: "access", RegisteredClaims: jwt.RegisteredClaims{
		ID: uuid.NewString(), Issuer: "powerx-sts", Subject: "client:runtime", Audience: []string{"powerx:api"},
		IssuedAt: jwt.NewNumericDate(time.Now()), ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
	}}
	ctx := reqctx.WithClaims(reqctx.WithTenantUUID(context.Background(), id.String()), &claims)
	require.NoError(t, stsproof.Record(ctx, f.store, &claims))
	return ctx
}

func (f fixture) identityCall(ctx context.Context, operation string, request any, token string) (any, error) {
	body := map[string]any{"operation": operation, "request": request}
	if token != "" {
		body["access_token"] = token
	}
	out, err := (&Invoker{Service: f.s}).InvokeCoreCapability(ctx, cap.CoreCapabilityInvokeInput{
		CapabilityID: CapabilityID, Endpoint: Endpoint, Method: "INVOKE", TenantUUID: reqctx.GetTenantUUID(ctx), Body: body, Payload: map[string]any{"body": body},
	})
	return out["result"], err
}

func TestRuntimeCredentialUsesOnlyTicketTenant(t *testing.T) {
	f := newFixture(t, false)
	ctx := f.runtimeContext(t, tm.SystemTenantKey)
	q := query(f.issue(t, "http"))
	_, err := f.identityCall(ctx, "resolve_request_identity", q, "")
	require.Equal(t, "IAM_CONTEXT_TENANT_FORBIDDEN", dto.CodeOf(err))
	issued, err := f.identityCall(ctx, "exchange_request_credential", q, "")
	require.NoError(t, err)
	grant := issued.(identityCredential)
	require.Regexp(t, credentialPattern, grant.AccessToken)
	require.Equal(t, credentialSchema, grant.Schema)
	require.True(t, grant.ExpiresAt.After(time.Now()) && !grant.ExpiresAt.After(time.Now().Add(30*time.Second)))
	stored, err := f.store.Get(ctx, f.s.grantKey(grant.AccessToken))
	require.NoError(t, err)
	require.NotContains(t, string(stored), grant.AccessToken)
	require.NotContains(t, string(stored), q.ContextTicket)
	value, err := f.identityCall(ctx, "resolve_request_identity", q, grant.AccessToken)
	require.NoError(t, err)
	require.Equal(t, f.tenant, value.(Result).TenantUUID)
	require.Equal(t, f.user.UserUUID, value.(Result).UserUUID)
	require.NotEqual(t, f.tenant, reqctx.GetTenantUUID(ctx))

	_, err = f.identityCall(ctx, "resolve_request_identity", query(f.issue(t, "http")), grant.AccessToken)
	require.Equal(t, "IAM_CONTEXT_REQUEST_FORBIDDEN", dto.CodeOf(err))
	_, err = f.identityCall(ctx, "exchange_request_credential", map[string]string{"schema": QuerySchema, "context_ticket": q.ContextTicket, "tenant_uuid": f.tenant}, "")
	require.Equal(t, 400, dto.StatusCode(err))
	_, err = f.identityCall(ctx, "exchange_request_credential", q, grant.AccessToken)
	require.Equal(t, 400, dto.StatusCode(err))
	_, err = f.identityCall(ctx, "resolve_request_identity", q, "invalid")
	require.Equal(t, 401, dto.StatusCode(err))
	_, err = f.identityCall(f.svc, "exchange_request_credential", q, "")
	require.Equal(t, 401, dto.StatusCode(err))
	other := f.runtimeContext(t, "different-tenant")
	_, err = f.identityCall(other, "exchange_request_credential", q, "")
	require.Equal(t, "IAM_CONTEXT_TENANT_FORBIDDEN", dto.CodeOf(err))
	second := *reqctx.GetClaims(ctx)
	second.ID = uuid.NewString()
	other = reqctx.WithClaims(ctx, &second)
	_, err = f.identityCall(other, "exchange_request_credential", q, "")
	require.Equal(t, 401, dto.StatusCode(err))
	require.NoError(t, stsproof.Record(other, f.store, &second))
	_, err = f.identityCall(other, "resolve_request_identity", q, grant.AccessToken)
	require.Equal(t, 403, dto.StatusCode(err))
	f.s.clock = func() time.Time { return grant.ExpiresAt }
	_, err = f.identityCall(ctx, "resolve_request_identity", q, grant.AccessToken)
	require.Equal(t, "IAM_CONTEXT_SERVICE_CREDENTIAL_EXPIRED", dto.CodeOf(err))
}

func TestRuntimeCredentialWSAndRevocation(t *testing.T) {
	f := newFixture(t, false)
	ctx := f.runtimeContext(t, tm.SystemTenantKey)
	q := query(f.issue(t, "ws_upgrade"))
	first, err := f.identityCall(ctx, "exchange_request_credential", q, "")
	require.NoError(t, err)
	initial, err := f.identityCall(ctx, "resolve_request_identity", q, first.(identityCredential).AccessToken)
	require.NoError(t, err)
	ws := wsQuery(initial.(Result))
	require.NotEmpty(t, ws.Handle)
	_, err = f.identityCall(ctx, "revalidate_ws_identity", ws, first.(identityCredential).AccessToken)
	require.Equal(t, 403, dto.StatusCode(err))
	now := time.Now()
	f.s.clock = func() time.Time { return now.Add(70 * time.Second) }
	second, err := f.identityCall(ctx, "exchange_ws_credential", ws, "")
	require.NoError(t, err)
	token := second.(identityCredential).AccessToken
	refreshed, err := f.identityCall(ctx, "revalidate_ws_identity", ws, token)
	require.NoError(t, err)
	require.Equal(t, f.tenant, refreshed.(Result).TenantUUID)
	require.NoError(t, f.db.Model(&sm.PluginInstanceConfig{}).Where("tenant_uuid = ? AND plugin_id = ?", f.tenant, f.plugin).Update("enabled", false).Error)
	_, err = f.identityCall(ctx, "revalidate_ws_identity", ws, token)
	require.Equal(t, 403, dto.StatusCode(err))
	_, err = f.identityCall(ctx, "exchange_ws_credential", ws, "")
	require.Equal(t, 403, dto.StatusCode(err))
}
