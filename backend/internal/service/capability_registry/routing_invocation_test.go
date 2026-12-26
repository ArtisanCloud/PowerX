package capability_registry

import (
	"encoding/json"
	"testing"

	models "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestRoutingBoundProtocol(t *testing.T) {
	r := &models.CapabilityRecord{UUID: uuid.New(), CapabilityID: "org.test.sample", PluginID: "org.test", PluginVersion: "1.0", Status: "published",
		Policy: []byte(`{"business_routing":{"version":1,"role":"target","permission_code":"sample:read"}}`)}
	p := models.ProtocolBinding{Channel: "core_internal", Method: "INVOKE", Endpoint: "core://fixture/check", ActorContext: "service_actor", ResourceScope: "tenant"}
	bind := func(items ...models.ProtocolBinding) (string, error) {
		b, err := json.Marshal(items)
		require.NoError(t, err)
		r.Protocols = b
		return RoutingBindingDigest(r)
	}
	good, err := bind(p)
	require.NoError(t, err)
	require.Len(t, good, 64)
	_, err = bind(p, p)
	require.ErrorIs(t, err, errRoutingBinding)
	for _, mutate := range []func(*models.ProtocolBinding){
		func(p *models.ProtocolBinding) { p.Channel = "rest" },
		func(p *models.ProtocolBinding) { p.Method = "GET" },
		func(p *models.ProtocolBinding) { p.ActorContext = "admin_user" },
		func(p *models.ProtocolBinding) { p.ResourceScope = "system" },
		func(p *models.ProtocolBinding) { p.Endpoint = "https://fixture/check" },
		func(p *models.ProtocolBinding) { p.Endpoint = "core://fixture/../check" },
		func(p *models.ProtocolBinding) { p.Endpoint = "core://fixture//check" },
		func(p *models.ProtocolBinding) { p.Endpoint = "core://fixture/check?target=hidden" },
	} {
		bad := p
		mutate(&bad)
		_, err := bind(bad)
		require.ErrorIs(t, err, errRoutingBinding)
	}
	p.SchemaRef = "other"
	changed, err := bind(p)
	require.NoError(t, err)
	require.NotEqual(t, good, changed)
	r.Status = "disabled"
	_, err = bind(p)
	require.ErrorIs(t, err, errRoutingBinding)
}

func TestRoutingArgumentsStrictRoles(t *testing.T) {
	call := RoutingInvocation{Operation: uuid.New(), Version: "1.0", Permission: "sample:read"}
	record := &models.CapabilityRecord{PluginVersion: "1.0"}
	proof, orig, object := uuid.New(), uuid.New(), uuid.New()
	params := map[string]any{"key": "private"}
	for _, tc := range []struct {
		role, field string
		valid       RoutingArguments
	}{
		{"receipt", "original_operation_uuid", RoutingArguments{Role: "receipt", Original: orig}},
		{"evidence", "evidence_ref", RoutingArguments{Role: "evidence", Evidence: proof}},
		{"inspect", "inputs", RoutingArguments{Role: "inspect", Inputs: params}},
		{"resolver", "inputs", RoutingArguments{Role: "resolver", Inputs: params}},
		{"target", "inputs", RoutingArguments{Role: "target", Inputs: params, Object: object, ObjectVersion: "v1"}},
	} {
		t.Run(tc.role, func(t *testing.T) {
			binding := map[string]any{"version": 1, "role": tc.role, "permission_code": call.Permission}
			if tc.role == "target" {
				binding["inspect_capability_id"] = "org.test.inspect"
			}
			data, err := json.Marshal(map[string]any{"business_routing": binding})
			require.NoError(t, err)
			record.Policy = data
			call.Arguments = tc.valid
			body, err := call.body(record)
			require.NoError(t, err)
			require.Contains(t, body, tc.field)
			require.Equal(t, call.Operation.String(), body["operation_uuid"])
			if tc.role == "receipt" || tc.role == "evidence" {
				require.Len(t, body, 4)
				require.NotContains(t, body, "inputs")
			}
			for _, mutate := range []func(*RoutingInvocation){
				func(c *RoutingInvocation) { c.Permission = "other" },
				func(c *RoutingInvocation) { c.Version = "2.0" },
				func(c *RoutingInvocation) { c.Arguments.Role = "proxy" },
				func(c *RoutingInvocation) { c.Arguments.Object = object; c.Arguments.ObjectVersion = "" },
				func(c *RoutingInvocation) { c.Arguments = RoutingArguments{Role: tc.role} },
				func(c *RoutingInvocation) { c.Arguments.Inputs = params; c.Arguments.Original = orig },
				func(c *RoutingInvocation) { c.Arguments.Inputs = params; c.Arguments.Evidence = proof },
			} {
				bad := call
				mutate(&bad)
				_, err = bad.body(record)
				require.ErrorIs(t, err, errRoutingBinding)
			}
		})
	}
}
