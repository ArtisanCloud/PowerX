package spustatus

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func presetScope(t *testing.T) (Access, Preset, string) {
	t.Helper()
	live, a, path := testScope(t)
	live.Implementation, live.Proof.ImplementationSHA256, live.Proof.Version = spu.ListImage, spu.ListImage, spu.ListVersion
	id := uuid.New()
	p := Preset{Principal: live.Principal, Reference: a.Reference, RevisionNumber: 1,
		UserIDs: []uuid.UUID{id, uuid.New()}, Products: []ApprovedProduct{{id, a.Code}, {uuid.New(), "PX-DEMO-0010"}}}
	raw, err := json.Marshal(presetFile{PresetSchema, []Preset{p}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0600))
	live.PresetReady = func(ref uuid.UUID) bool { return ref == p.Reference }
	return live, p, path
}

func TestSPUDefaultsRequireExactPrivateApproval(t *testing.T) {
	_, p, path := presetScope(t)
	now := time.Now().AddDate(0, 1, 0)
	grant, err := lookupList(p.Principal, now)
	require.NoError(t, err)
	require.True(t, grant.preset)
	require.Equal(t, "explicit", grant.Kind)
	require.Equal(t, []string{p.UserIDs[0].String()}, grant.IDs)
	item, err := lookupApproval(p.Principal, p.Products[0].Code, now)
	require.NoError(t, err)
	require.Equal(t, p.UserIDs[0], item.object)
	_, err = lookupApproval(p.Principal, p.Products[1].Code, now)
	require.Error(t, err)
	for _, change := range []func(*Principal){
		func(a *Principal) { a.Tenant = uuid.New() }, func(a *Principal) { a.User = uuid.New() },
		func(a *Principal) { a.Agent = uuid.New() }, func(a *Principal) { a.Member = uuid.New() },
		func(a *Principal) { a.Env = "elsewhere" }, func(a *Principal) { a.Installation = uuid.New() },
		func(a *Principal) { a.Revision += "-changed" }, func(a *Principal) { a.Implementation = "sha256:" + strings.Repeat("a", 64) },
	} {
		q := p.Principal
		change(&q)
		_, err = lookupList(q, now)
		require.Error(t, err)
		_, err = lookupApproval(q, p.Products[0].Code, now)
		require.Error(t, err)
	}
	require.NoError(t, os.Chmod(path, 0644))
	_, err = readPolicy()
	require.Error(t, err)
	require.NoError(t, os.Chmod(path, 0600))
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	for _, invalid := range []string{
		strings.Replace(string(raw), `"bindings":`, `"schema":"`+PresetSchema+`","bindings":`, 1),
		strings.Replace(string(raw), `"scope_revision":`, `"user_all":true,"scope_revision":`, 1),
		strings.Replace(string(raw), `"scope_revision":1`, `"scope_revision":0`, 1),
		strings.Replace(string(raw), p.Products[1].Code, p.Products[0].Code, 1),
		strings.Replace(string(raw), p.UserIDs[1].String(), p.UserIDs[0].String(), 1),
		strings.Replace(string(raw), spu.ListImage, "sha256:"+strings.Repeat("a", 64), 1),
	} {
		_, err = parsePresets([]byte(invalid))
		require.Error(t, err)
	}
	for _, change := range []func(*Preset){
		func(a *Preset) { a.Products = nil }, func(a *Preset) { a.UserIDs = nil },
		func(a *Preset) { a.Reference = uuid.Nil },
		func(a *Preset) { a.UserIDs = make([]uuid.UUID, spu.MaxScopeSize+1) },
	} {
		q := p
		change(&q)
		raw, err := json.Marshal(presetFile{PresetSchema, []Preset{q}})
		require.NoError(t, err)
		_, err = parsePresets(raw)
		require.Error(t, err)
	}
	q := p
	q.Reference = uuid.New()
	raw, err = json.Marshal(presetFile{PresetSchema, []Preset{p, q}})
	require.NoError(t, err)
	_, err = parsePresets(raw)
	require.Error(t, err)
	p.UserIDs = []uuid.UUID{}
	raw, err = json.Marshal(presetFile{PresetSchema, []Preset{p}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0600))
	empty, err := lookupList(p.Principal, now)
	require.NoError(t, err)
	require.Empty(t, empty.IDs)
	require.Equal(t, "explicit", empty.Kind)
	_, err = lookupApproval(p.Principal, p.Products[0].Code, now)
	require.Error(t, err)
}

func TestSPUDefaultsCheckObjectAndRevocationBeforeDisclosure(t *testing.T) {
	live, p, path := presetScope(t)
	ctx := context.Background()
	check := func(context.Context) (Access, error) { return live, nil }
	req := Request{ID: spu.Read, Version: spu.ListVersion, Code: p.Products[0].Code, Operation: uuid.New(),
		Tenant: p.Tenant, Agent: p.Agent, ObjectVersion: strings.Repeat("b", 64), Object: p.UserIDs[0]}
	forward := NewForwarder("test", uuid.NewString())
	calls := 0
	live.Runtime = transportFunc(func(plugin_mgr.PinnedHTTPRequest) ([]byte, error) {
		calls++
		return json.Marshal(map[string]any{"allowed": true, "tenant_uuid": p.Tenant, "object_uuid": uuid.New(), "object_version": req.ObjectVersion,
			"minimum": map[string]any{"effect": "read", "risk": "low", "approval": false, "confirmation": false}})
	})
	require.NoError(t, req.CheckDisclosure(ctx, check))
	bad := req
	bad.Object = uuid.New()
	require.Error(t, bad.CheckDisclosure(ctx, check))
	_, err := forward.Invoke(ctx, bad, check)
	require.Error(t, err)
	require.Zero(t, calls)
	bad = req
	bad.ID, bad.Object, bad.ObjectVersion = spu.Inspect, uuid.Nil, ""
	_, err = forward.Invoke(ctx, bad, check)
	require.Error(t, err)
	require.Equal(t, 1, calls)
	live.Runtime = transportFunc(func(plugin_mgr.PinnedHTTPRequest) ([]byte, error) {
		live.PresetReady = nil
		return json.Marshal(map[string]any{"status": "completed", "tenant_uuid": p.Tenant, "operation_uuid": req.Operation,
			"object_uuid": req.Object, "receipt_uuid": uuid.New(), "value": "draft"})
	})
	_, err = forward.Invoke(ctx, req, check)
	require.Error(t, err)
	require.Error(t, req.CheckDisclosure(ctx, check))
	live.PresetReady = func(uuid.UUID) bool { return true }
	require.NoError(t, os.Remove(path))
	require.Error(t, req.CheckDisclosure(ctx, check))
}
