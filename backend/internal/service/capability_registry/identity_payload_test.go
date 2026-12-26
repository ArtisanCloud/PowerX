package capability_registry

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIdentityTicketTraceRedactionDoesNotMutateExecution(t *testing.T) {
	original := map[string]interface{}{"body": map[string]interface{}{"operation": "resolve_request_identity", "request": map[string]interface{}{"context_ticket": "opaque-secret", "schema": "v1"}}}
	redacted := redactIdentityTicketPayload("com.corex.iam.identity_context.service_read", original)
	get := func(x map[string]interface{}) any {
		return x["body"].(map[string]interface{})["request"].(map[string]interface{})["context_ticket"]
	}
	require.Equal(t, "[REDACTED]", get(redacted))
	require.Equal(t, "opaque-secret", get(original))
}

func TestServiceInvocationTicketIsNeverPersistedInAudit(t *testing.T) {
	original := map[string]interface{}{"body": map[string]interface{}{"operation": "resolve_service_invocation", "request": map[string]interface{}{"invocation_ticket": "private-service-ticket"}}}
	redacted := redactIdentityTicketPayload("com.corex.iam.identity_context.service_read", original)
	require.Equal(t, "[REDACTED]", redacted["body"].(map[string]interface{})["request"].(map[string]interface{})["invocation_ticket"])
	require.Equal(t, "private-service-ticket", original["body"].(map[string]interface{})["request"].(map[string]interface{})["invocation_ticket"])
}

func TestWSHandleResponseStructIsRedactedWithoutMutation(t *testing.T) {
	result := struct {
		Handle string `json:"ws_revalidation_handle"`
		Tenant string `json:"tenant_uuid"`
	}{Handle: "server-only-proof", Tenant: "tenant"}
	original := map[string]interface{}{"payload": map[string]interface{}{"result": result}}
	copy := redactIdentityTicketPayload("com.corex.iam.identity_context.service_read", original)
	redacted := copy["payload"].(map[string]interface{})["result"].(map[string]interface{})
	require.Equal(t, "[REDACTED]", redacted["ws_revalidation_handle"])
	require.Equal(t, "server-only-proof", result.Handle)
	require.Equal(t, "tenant", redacted["tenant_uuid"])
}

func TestRuntimeIdentityTraceRedactsGrantAndCrossTenantResult(t *testing.T) {
	const capability = "com.corex.iam.identity_context.service_read"
	for _, schema := range []string{"powerx.iam.plugin-request-identity/v1", "powerx.iam.plugin-ws-identity/v1"} {
		result := map[string]any{"schema": schema, "tenant_uuid": "other-tenant", "member_uuid": "private-member", "permissions": []string{"private:read"}}
		body := map[string]any{"access_token": "credential", "request": map[string]any{"context_ticket": "ticket"}}
		trace := redactIdentityTicketPayload(capability, map[string]any{"body": body, "result": result})
		require.Equal(t, "[REDACTED]", trace["body"].(map[string]any)["access_token"])
		require.Equal(t, map[string]any{"schema": schema, "identity_payload_redacted": true}, trace["result"])
		require.Equal(t, "credential", body["access_token"])
		require.Equal(t, "private-member", result["member_uuid"])
	}
}

func TestIdentityTraceRedactsCaseInsensitiveJSONFields(t *testing.T) {
	for _, key := range []string{"ACCESS_TOKEN", "Context_Ticket", "WS_Revalidation_Handle", "INVOCATION_TICKET"} {
		input := map[string]any{key: "secret"}
		trace := redactIdentityTicketPayload("com.corex.iam.identity_context.service_read", input)
		require.Equal(t, "[REDACTED]", trace[key])
		require.Equal(t, "secret", input[key])
	}
}
