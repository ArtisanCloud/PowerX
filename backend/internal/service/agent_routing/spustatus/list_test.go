package spustatus

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func listScope(t *testing.T) (Access, listApproval, func(listApproval)) {
	t.Helper()
	live, a, path := testScope(t)
	live.Proof.Version = spu.ListVersion
	_, err := lookupList(live.Principal, time.Now())
	require.Error(t, err, "status grant cannot authorize a list")
	common := uuid.New()
	scope := listApproval{Principal: a.Principal, Reference: uuid.New(), RevisionNumber: 3, Expires: a.Expires,
		UserIDs: []uuid.UUID{uuid.New(), common, common}, AgentIDs: []uuid.UUID{common, uuid.New()}}
	write := func(row listApproval) {
		raw, err := json.Marshal(policy{Schema: grantsV2, Approvals: []approval{a}, Lists: []listApproval{row}})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, raw, 0600))
	}
	write(scope)
	g, err := lookupApproval(live.Principal, a.Code, time.Now())
	require.NoError(t, err)
	require.Equal(t, a, g)
	return live, scope, write
}

func TestSPUListIntersectionNoImplicitAccess(t *testing.T) {
	live, a, write := listScope(t)
	for _, mutate := range []func(*listApproval){
		func(b *listApproval) { b.UserIDs = nil },
		func(b *listApproval) { b.AgentIDs = nil },
		func(b *listApproval) { b.UserAll = true },
		func(b *listApproval) { b.AgentAll = true },
		func(b *listApproval) { b.AgentIDs = []uuid.UUID{uuid.Nil} },
		func(b *listApproval) { b.RevisionNumber = 0 },
		func(b *listApproval) { b.Expires = time.Now().UTC() },
		func(b *listApproval) { b.Tenant = uuid.New() },
		func(b *listApproval) { b.Agent = uuid.New() },
		func(b *listApproval) { b.Member = uuid.New() },
		func(b *listApproval) { b.User = uuid.New() },
		func(b *listApproval) { b.Installation = uuid.New() },
		func(b *listApproval) { b.Revision = "new" },
		func(b *listApproval) { b.Implementation = "" },
	} {
		b := a
		mutate(&b)
		write(b)
		_, err := lookupList(live.Principal, time.Now())
		require.Error(t, err)
	}
	b := a
	b.UserIDs, b.AgentIDs = []uuid.UUID{}, []uuid.UUID{}
	write(b)
	g, err := lookupList(live.Principal, time.Now())
	require.NoError(t, err)
	require.Equal(t, "explicit", g.Kind)
	require.Equal(t, []string{}, g.IDs)
	b.UserAll, b.AgentAll = true, true
	write(b)
	g, err = lookupList(live.Principal, time.Now())
	require.NoError(t, err)
	require.Equal(t, "tenant", g.Kind)
	require.Equal(t, []string{}, g.IDs)
	b.AgentAll = false
	b.AgentIDs = a.AgentIDs
	write(b)
	g, err = lookupList(live.Principal, time.Now())
	require.NoError(t, err)
	require.Equal(t, "explicit", g.Kind)
	require.Len(t, g.IDs, len(a.AgentIDs))
	b.UserAll = false
	for range 64 {
		id := uuid.New()
		b.UserIDs, b.AgentIDs = append(b.UserIDs, id), append(b.AgentIDs, id)
	}
	write(b)
	g, err = lookupList(live.Principal, time.Now())
	require.NoError(t, err)
	require.True(t, slices.IsSorted(g.IDs))
	require.Len(t, g.IDs, 64)
	b.UserIDs = append(b.UserIDs, a.AgentIDs[0])
	write(b)
	_, err = lookupList(live.Principal, time.Now())
	require.Error(t, err)
}

func TestSPUListDelegationAndDisclosure(t *testing.T) {
	live, scope, write := listScope(t)
	key := uuid.NewString()
	ctx := context.Background()
	forward := NewForwarder("core", key)
	ids := []string{scope.AgentIDs[0].String()}
	raw, err := json.Marshal([]any{"0.4.16", live.Tenant.String(), "powerx:business-routing", live.User.String(),
		live.Agent.String(), scope.Reference.String(), 3, "explicit", ids})
	require.NoError(t, err)
	version := spu.Digest(raw)
	var revoked bool
	var sends int
	recheck := func(context.Context) (Access, error) { return live, nil }
	request := Request{Tenant: live.Tenant, Agent: live.Agent, Version: spu.ListVersion, Limit: 3}
	for _, id := range []string{spu.ListPrepare, spu.ListInspect, spu.ListRead} {
		request.ID, request.Operation = id, uuid.New()
		op, ok := spu.LookupAt(id, spu.ListVersion)
		require.True(t, ok)
		if id == spu.ListRead {
			request.Object, request.ObjectVersion = scope.Reference, version
		}
		live.Runtime = transportFunc(func(in plugin_mgr.PinnedHTTPRequest) ([]byte, error) {
			sends++
			require.Equal(t, "POST", in.Method)
			require.Equal(t, "/api/v1/plugin/commerce/spu-list/"+strings.TrimPrefix(id, spu.ListPrefix), in.Path)
			claims := jwt.MapClaims{}
			tok, err := jwt.ParseWithClaims(strings.TrimPrefix(in.Headers["Authorization"], "Bearer "), claims,
				func(*jwt.Token) (any, error) { return []byte(key), nil },
				jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer("core"), jwt.WithAudience("plugin:"+spu.Plugin), jwt.WithExpirationRequired())
			require.NoError(t, err)
			require.True(t, tok.Valid)
			require.Equal(t, []any{op.LocalPermission}, claims["permission_codes"])
			require.Equal(t, []any{"service"}, claims["plats"])
			require.Equal(t, live.Tenant.String(), claims["tid"])
			require.Equal(t, "powerx:business-routing", claims["sub"])
			require.LessOrEqual(t, claims["exp"].(float64)-claims["iat"].(float64), 10.0)
			require.NotContains(t, claims, "uid")
			inputs := map[string]int{"limit": 3}
			if id == spu.ListPrepare {
				require.NotContains(t, claims, "business_routing")
				require.True(t, spu.Match(in.Body, inputs))
				return json.Marshal(map[string]any{"ready_to_execute": true,
					"capability_request": map[string]any{"capability_id": spu.ListRead, "payload": inputs}})
			}
			grant, _ := json.Marshal(claims["business_routing"])
			require.True(t, spu.Match(grant, map[string]any{
				"agent_key": spu.AgentKey, "user_uuid": live.User, "agent_uuid": live.Agent, "tenant_uuid": live.Tenant,
				"user_allowed": true, "agent_allowed": true, "scope_kind": "explicit", "scope_uuid": scope.Reference,
				"scope_revision": 3, "granted_spu_uuids": ids, "agent_all": false, "user_all": false,
				"body_sha256": spu.Digest(in.Body), "operation_uuid": request.Operation, "capability_id": id,
			}))
			body := map[string]any{"operation_uuid": request.Operation, "resource_version": spu.ListVersion, "contract_version": 1, "inputs": inputs}
			if id == spu.ListInspect {
				require.True(t, spu.Match(in.Body, body))
				return json.Marshal(map[string]any{"allowed": true, "scope_uuid": scope.Reference, "tenant_uuid": live.Tenant,
					"scope_version": version, "minimum": map[string]any{"effect": "read", "risk": "low", "approval": false, "confirmation": false}})
			}
			body["scope_uuid"], body["scope_version"] = scope.Reference, version
			require.True(t, spu.Match(in.Body, body))
			if revoked {
				scope.RevisionNumber++
				write(scope)
			}
			return json.Marshal(map[string]any{"status": "completed", "operation_uuid": request.Operation, "receipt_uuid": uuid.New(),
				"scope_uuid": scope.Reference, "scope_version": version, "tenant_uuid": live.Tenant, "total": 0, "items": []any{}})
		})
		out, err := forward.Invoke(ctx, request, recheck)
		require.NoError(t, err)
		if id == spu.ListRead {
			require.Equal(t, r.Products{Items: []r.Product{}}, out["products"])
			require.NoError(t, request.CheckDisclosure(ctx, recheck))
		}
	}
	require.Equal(t, 3, sends)
	revoked = true
	out, err := forward.Invoke(ctx, request, recheck)
	require.Error(t, err)
	require.Nil(t, out)
	require.Error(t, request.CheckDisclosure(ctx, recheck))
	_, err = forward.Invoke(ctx, request, recheck)
	require.Error(t, err)
	require.Equal(t, 4, sends)
}

func TestSPUListRejectsIncompleteAndInflatedReceipts(t *testing.T) {
	g := delegation{approval: approval{Reference: uuid.New()}, Kind: "explicit", IDs: []string{uuid.NewString()}, Version: strings.Repeat("a", 64)}
	req := Request{ID: spu.ListRead, Version: spu.ListVersion, Tenant: uuid.New(), Object: g.Reference, ObjectVersion: g.Version, Operation: uuid.New(), Limit: 1}
	item := r.Product{Code: "PX-1", Name: "<a>只作文本</a>", Status: "reviewing", Updated: "2026-12-01T08:00:00.123Z"}
	receipt := func() map[string]any {
		return map[string]any{"tenant_uuid": req.Tenant, "scope_uuid": req.Object, "scope_version": req.ObjectVersion,
			"operation_uuid": req.Operation, "receipt_uuid": uuid.New(), "status": "completed", "total": 1, "items": []r.Product{item}}
	}
	data, _ := json.Marshal(receipt())
	page, err := req.listResult(data, g)
	require.NoError(t, err)
	require.Equal(t, r.Products{Items: []r.Product{item}, Total: 1}, page["products"])
	for _, key := range []string{"tenant_uuid", "scope_uuid", "scope_version", "operation_uuid", "receipt_uuid", "status", "total", "items"} {
		for _, value := range []any{nil, uuid.NewString(), false} {
			bad := receipt()
			bad[key] = value
			data, _ := json.Marshal(bad)
			if key == "receipt_uuid" && value != nil && value != false {
				continue
			}
			_, err := req.listResult(data, g)
			require.Error(t, err, key)
		}
	}
	for _, invalid := range []any{-1, 0, 2, 0.5, "1", nil} {
		bad := receipt()
		bad["total"] = invalid
		data, _ := json.Marshal(bad)
		_, err := req.listResult(data, g)
		require.Error(t, err)
	}
	bad := receipt()
	delete(bad, "total")
	bad["items"] = []any{}
	data, _ = json.Marshal(bad)
	_, err = req.listResult(data, g)
	require.Error(t, err)
}

func TestSPUListLostResponseUsesSameOperation(t *testing.T) {
	for _, mode := range []string{"recovered", "rejected", "revoked", "lost_twice", "invalid"} {
		t.Run(mode, func(t *testing.T) {
			live, scope, write := listScope(t)
			grant, err := lookupList(live.Principal, time.Now())
			require.NoError(t, err)
			req := Request{Tenant: live.Tenant, Agent: live.Agent, Version: spu.ListVersion, Limit: 3, ID: spu.ListRead,
				Operation: uuid.New(), Object: grant.Reference, ObjectVersion: grant.Version}
			receipt := uuid.New()
			var first plugin_mgr.PinnedHTTPRequest
			sends := 0
			live.Runtime = transportFunc(func(in plugin_mgr.PinnedHTTPRequest) ([]byte, error) {
				sends++
				if sends == 1 {
					first = in
					switch mode {
					case "rejected":
						return nil, spu.ErrUnavailable
					case "invalid":
						return []byte("{}"), nil
					case "revoked":
						scope.RevisionNumber++
						write(scope)
					}
					return nil, io.ErrUnexpectedEOF
				}
				require.Equal(t, first, in)
				if mode == "lost_twice" {
					return nil, io.EOF
				}
				return json.Marshal(map[string]any{"status": "completed", "operation_uuid": req.Operation, "receipt_uuid": receipt,
					"scope_uuid": grant.Reference, "scope_version": grant.Version, "tenant_uuid": live.Tenant, "total": 0, "items": []any{}})
			})
			out, err := NewForwarder("core", uuid.NewString()).Invoke(context.Background(), req,
				func(context.Context) (Access, error) { return live, nil })
			if mode == "recovered" {
				require.NoError(t, err)
				require.Equal(t, receipt, out["receipt_uuid"])
				require.Equal(t, 2, sends)
			} else {
				require.Error(t, err)
				require.Nil(t, out)
				if mode == "lost_twice" {
					require.Equal(t, 2, sends)
				} else {
					require.Equal(t, 1, sends)
				}
			}
		})
	}
}
