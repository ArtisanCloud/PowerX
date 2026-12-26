package spustatus

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type transportFunc func(plugin_mgr.PinnedHTTPRequest) ([]byte, error)

func (f transportFunc) PinHTTP(context.Context, string, string, string) (plugin_mgr.PinnedHTTPIdentity, error) {
	return plugin_mgr.PinnedHTTPIdentity{}, errors.New("pin not supplied")
}

func (f transportFunc) InvokePinnedHTTP(_ context.Context, _ plugin_mgr.PinnedHTTPIdentity, in plugin_mgr.PinnedHTTPRequest) ([]byte, error) {
	return f(in)
}

func testScope(t *testing.T) (Access, approval, string) {
	t.Helper()
	p := Principal{Env: "dev", Tenant: uuid.New(), User: uuid.New(), Member: uuid.New(), Agent: uuid.New(),
		Installation: uuid.New(), Revision: "installed-a", Implementation: "sha256:" + strings.Repeat("a", 64)}
	live := Access{Principal: p, Proof: plugin_mgr.PinnedHTTPIdentity{PluginID: spu.Plugin, Version: spu.Version,
		ImplementationSHA256: p.Implementation, Generation: "generation-a"}}
	a := approval{Principal: p, Reference: uuid.New(), Code: "PX-DEMO-001", Expires: time.Now().UTC().Add(time.Hour)}
	raw, err := json.Marshal(policy{Schema: "powerx.ecommerce.spu-status-grants/v1", Approvals: []approval{a}})
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "scope.json")
	require.NoError(t, os.WriteFile(path, raw, 0600))
	t.Setenv(ScopeFileEnv, path)
	return live, a, path
}

func TestSPUStatusDelegationBindsOnlyFinalBytes(t *testing.T) {
	live, a, _ := testScope(t)
	key := uuid.NewString()
	f := NewForwarder("test-issuer", key)
	ctx := context.Background()
	obj := uuid.New()
	version := strings.Repeat("b", 64)
	for _, op := range spu.Operations() {
		r := Request{Version: spu.Version, ID: op.ID, Tenant: a.Tenant, Agent: a.Agent, Operation: uuid.New(), Code: a.Code}
		if op.ID == spu.Read {
			r.Object, r.ObjectVersion = obj, version
		}
		live.Runtime = transportFunc(func(in plugin_mgr.PinnedHTTPRequest) ([]byte, error) {
			require.Equal(t, spu.HTTPBase+op.Path(), in.Path)
			require.Equal(t, "POST", in.Method)
			require.Len(t, in.Headers, 1)
			bearer, ok := strings.CutPrefix(in.Headers["Authorization"], "Bearer ")
			require.True(t, ok)
			claims := jwt.MapClaims{}
			verified, err := jwt.ParseWithClaims(bearer, claims, func(*jwt.Token) (any, error) {
				return []byte(key), nil
			}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer("test-issuer"), jwt.WithAudience("plugin:"+spu.Plugin), jwt.WithExpirationRequired())
			require.NoError(t, err)
			require.True(t, verified.Valid)
			require.Equal(t, []any{"service"}, claims["plats"])
			require.Equal(t, []any{"plugin:" + spu.Plugin}, claims["aud"])
			require.Equal(t, a.Tenant.String(), claims["tid"])
			require.Equal(t, []any{op.LocalPermission}, claims["permission_codes"])
			require.NotEmpty(t, claims["sub"])
			require.LessOrEqual(t, claims["exp"].(float64)-claims["iat"].(float64), 10.0)
			for _, k := range []string{"uid", "mid", "is_root", "uid_n", "mid_n", "roles", "email"} {
				require.NotContains(t, claims, k)
			}
			body := map[string]any{"contract_version": 1, "operation_uuid": r.Operation.String(), "resource_version": spu.Version, "inputs": map[string]string{"spu_code": a.Code}}
			if op.ID == spu.Prepare {
				require.NotContains(t, claims, "business_routing")
				require.True(t, spu.Match(in.Body, body["inputs"]))
				return json.Marshal(map[string]any{"ready_to_execute": true, "capability_request": map[string]any{"capability_id": spu.Read, "payload": body["inputs"]}})
			}
			require.Equal(t, map[string]any{
				"agent_key": spu.AgentKey, "agent_uuid": a.Agent.String(), "user_uuid": a.User.String(), "capability_id": op.ID,
				"operation_uuid": r.Operation.String(), "body_sha256": spu.Digest(in.Body), "granted_spu_code": a.Code,
				"agent_allowed": true, "user_allowed": true,
			}, claims["business_routing"])
			if op.ID == spu.Inspect {
				require.True(t, spu.Match(in.Body, body))
				return json.Marshal(map[string]any{"tenant_uuid": a.Tenant, "object_uuid": obj, "object_version": version, "allowed": true,
					"minimum": map[string]any{"effect": "read", "risk": "low", "approval": false, "confirmation": false}})
			}
			body["object_uuid"], body["object_version"] = obj, version
			require.True(t, spu.Match(in.Body, body))
			return json.Marshal(map[string]any{"tenant_uuid": a.Tenant, "object_uuid": obj, "operation_uuid": r.Operation,
				"receipt_uuid": uuid.New(), "value": "draft", "status": "completed"})
		})
		checks := 0
		out, err := f.Invoke(ctx, r, func(context.Context) (Access, error) { checks++; return live, nil })
		require.NoError(t, err)
		require.Equal(t, 2, checks)
		require.NotNil(t, out)
		require.NotContains(t, out, "capability_request")
	}
}

func TestSPUStatusScopeAndRevocation(t *testing.T) {
	live, a, path := testScope(t)
	f := NewForwarder("test-issuer", uuid.NewString())
	r := Request{Version: spu.Version, ID: spu.Read, Tenant: a.Tenant, Agent: a.Agent, Code: a.Code, Object: uuid.New(), Operation: uuid.New(), ObjectVersion: strings.Repeat("a", 64)}
	var sent int
	live.Runtime = transportFunc(func(in plugin_mgr.PinnedHTTPRequest) ([]byte, error) {
		sent++
		require.NoError(t, os.Remove(path))
		return json.Marshal(map[string]any{"tenant_uuid": a.Tenant, "object_uuid": r.Object, "operation_uuid": r.Operation,
			"receipt_uuid": uuid.New(), "value": "draft", "status": "completed"})
	})
	ctx := context.Background()
	recheck := func(context.Context) (Access, error) { return live, nil }
	require.NoError(t, r.CheckDisclosure(ctx, recheck))
	for _, mutate := range []func(*Access){
		func(l *Access) { l.User = uuid.New() }, func(l *Access) { l.Member = uuid.New() },
		func(l *Access) { l.Agent = uuid.New() }, func(l *Access) { l.Tenant = uuid.New() },
		func(l *Access) { l.Env = "prod" }, func(l *Access) { l.Revision = "replaced" },
		func(l *Access) { l.Installation = uuid.New() }, func(l *Access) { l.Proof.Version = "0.4.14" },
		func(l *Access) { l.Proof.ImplementationSHA256 = "" },
	} {
		altered := live
		mutate(&altered)
		_, err := f.Invoke(ctx, r, func(context.Context) (Access, error) { return altered, nil })
		require.ErrorIs(t, err, spu.ErrUnavailable)
	}
	for _, code := range []string{"PX-DEMO-0010", "PX-DEMO-00", "px-demo-001", "*", a.Code + " ", "a\u0000b", "\ufffd", strings.Repeat("界", 121)} {
		other := r
		other.Code = code
		_, err := f.Invoke(ctx, other, recheck)
		require.ErrorIs(t, err, spu.ErrUnavailable)
	}
	require.Zero(t, sent)
	out, err := f.Invoke(ctx, r, recheck)
	require.ErrorIs(t, err, spu.ErrUnavailable)
	require.Nil(t, out)
	require.Equal(t, 1, sent)
	require.Error(t, r.CheckDisclosure(ctx, recheck))
	_, err = f.Invoke(ctx, r, recheck)
	require.Error(t, err)
	require.Equal(t, 1, sent)
}

func TestSPUStatusNoForwardedDecisionOrMalformedResponse(t *testing.T) {
	r := Request{Version: spu.Version, ID: spu.Prepare, Code: "PX-DEMO-001"}
	for _, raw := range []string{
		`{"ready_to_execute":true,"capability_request":{"capability_id":"other","payload":{"spu_code":"PX-DEMO-001"}}}`,
		`{"ready_to_execute":true,"ready_to_execute":false}`,
		`{"ready_to_execute":true,"url":"https://example.invalid"}`,
	} {
		out, err := r.result([]byte(raw))
		require.Nil(t, out)
		require.Error(t, err)
	}
	r = Request{Version: spu.Version, ID: spu.Read, Tenant: uuid.New(), Operation: uuid.New(), Object: uuid.New()}
	for key, bad := range map[string]any{"operation_uuid": uuid.New(), "tenant_uuid": uuid.New(), "object_uuid": uuid.New(), "receipt_uuid": uuid.Nil, "status": "draft", "value": "other", "token": "forbidden"} {
		response := map[string]any{"tenant_uuid": r.Tenant, "operation_uuid": r.Operation, "object_uuid": r.Object, "receipt_uuid": uuid.New(), "status": "completed", "value": "draft"}
		response[key] = bad
		raw, err := json.Marshal(response)
		require.NoError(t, err)
		out, err := r.result(raw)
		require.ErrorIs(t, err, spu.ErrUnavailable)
		require.Nil(t, out)
	}
}
