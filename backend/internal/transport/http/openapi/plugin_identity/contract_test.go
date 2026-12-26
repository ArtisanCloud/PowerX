package plugin_identity

import (
	"context"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/stretchr/testify/require"
)

func TestFormalRequestIdentityContract(t *testing.T) {
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	loader.ReadFromURIFunc = openapi3.ReadFromFile
	doc, err := loader.LoadFromFile("../../../../../../specs/018-plugin-request-identity/contracts/identity-context.openapi.yaml")
	require.NoError(t, err)
	require.NoError(t, doc.Validate(context.Background()))
	operation := doc.Components.Schemas["TypedIdentityOperation"].Value
	for _, test := range []struct{ exchange, resolve, schema, key, prefix string }{
		{"exchange_request_credential", "resolve_request_identity", "powerx.iam.plugin-request-identity-query/v1", "context_ticket", "pxctx_v1_"},
		{"exchange_ws_credential", "revalidate_ws_identity", "powerx.iam.plugin-ws-identity-query/v1", "ws_revalidation_handle", "pxwsi_v1_"},
	} {
		request := map[string]any{"schema": test.schema, test.key: test.prefix + strings.Repeat("a", 43)}
		body := map[string]any{"operation": test.exchange, "request": request}
		require.NoError(t, operation.VisitJSON(body))
		body["access_token"] = "pxic_v1_" + strings.Repeat("b", 43)
		require.Error(t, operation.VisitJSON(body))
		body["operation"] = test.resolve
		require.NoError(t, operation.VisitJSON(body))
		request["tenant_uuid"] = "11111111-1111-4111-8111-111111111111"
		require.Error(t, operation.VisitJSON(body))
	}
}
