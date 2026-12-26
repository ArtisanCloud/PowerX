package plugin_identity

import (
	"bytes"
	"context"
	"encoding/json"
	"io"

	cap "github.com/ArtisanCloud/PowerX/internal/service/capability_registry"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
)

func Decode(raw []byte, out any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(out) != nil || d.Decode(&struct{}{}) != io.EOF {
		return failure(400, "IAM_CONTEXT_INVALID_ARGUMENT")
	}
	return nil
}

type Invoker struct{ Service *Service }

func (i *Invoker) InvokeCoreCapability(ctx context.Context, in cap.CoreCapabilityInvokeInput) (map[string]interface{}, error) {
	if in.CapabilityID != CapabilityID {
		return nil, cap.ErrCoreCapabilityNotHandled
	}
	if in.Endpoint != Endpoint || in.Method != "INVOKE" || len(in.Query) > 0 {
		return nil, failure(400, "IAM_CONTEXT_INVALID_ARGUMENT")
	}
	for key := range in.Payload {
		if key != "body" && key != "method" && key != "endpoint" {
			return nil, failure(400, "IAM_CONTEXT_INVALID_ARGUMENT")
		}
	}
	raw, err := json.Marshal(in.Body)
	if err != nil {
		return nil, failure(400, "IAM_CONTEXT_INVALID_ARGUMENT")
	}
	var request struct {
		Operation   string          `json:"operation"`
		Request     json.RawMessage `json:"request"`
		AccessToken json.RawMessage `json:"access_token"`
	}
	if err = Decode(raw, &request); err != nil {
		return nil, err
	}
	if request.Operation == "resolve_service_invocation" {
		if len(in.Context) != 0 || request.AccessToken != nil {
			return nil, failure(400, "IAM_SERVICE_INVOCATION_INVALID_ARGUMENT")
		}
		for key := range in.Payload {
			if key != "body" {
				return nil, failure(400, "IAM_SERVICE_INVOCATION_INVALID_ARGUMENT")
			}
		}
		var query ServiceInvocationQuery
		if err = Decode(request.Request, &query); err != nil {
			return nil, err
		}
		result, err := i.Service.ResolveServiceInvocation(ctx, query)
		if err != nil {
			return nil, err
		}
		if result.TenantUUID != in.TenantUUID {
			return nil, failure(403, "IAM_SERVICE_INVOCATION_TENANT_FORBIDDEN")
		}
		return map[string]interface{}{"result": result}, nil
	}
	if in.TenantUUID == "" || in.TenantUUID != reqctx.GetTenantUUID(ctx) {
		return nil, failure(403, "IAM_CONTEXT_TENANT_FORBIDDEN")
	}
	var query Query
	var wsQuery WSQuery
	var reference string
	var ws bool
	switch request.Operation {
	case "resolve_request_identity", "exchange_request_credential":
		if err = Decode(request.Request, &query); err != nil || query.Schema != QuerySchema {
			return nil, failure(400, "IAM_CONTEXT_INVALID_ARGUMENT")
		}
		reference = query.ContextTicket
	case "revalidate_ws_identity", "exchange_ws_credential":
		if err = Decode(request.Request, &wsQuery); err != nil || wsQuery.Schema != WSQuerySchema {
			return nil, failure(400, "IAM_CONTEXT_INVALID_ARGUMENT")
		}
		ws = true
		reference = wsQuery.Handle
	default:
		return nil, failure(400, "IAM_CONTEXT_INVALID_ARGUMENT")
	}

	exchange := request.Operation == "exchange_request_credential" || request.Operation == "exchange_ws_credential"
	if exchange || request.AccessToken != nil {
		// 交换与使用只允许固定的 typed body，调用方不能附加身份或路由参数。
		if len(in.Context) != 0 || len(in.Payload) != 1 || in.Payload["body"] == nil {
			return nil, failure(400, "IAM_CONTEXT_INVALID_ARGUMENT")
		}
	}
	if exchange {
		if request.AccessToken != nil {
			return nil, failure(400, "IAM_CONTEXT_INVALID_ARGUMENT")
		}
		credential, err := i.Service.exchangeCredential(ctx, reference, ws)
		if err != nil {
			return nil, err
		}
		return map[string]interface{}{"result": credential}, nil
	}
	var grant *identityGrant
	expectedTenant := in.TenantUUID
	if request.AccessToken != nil {
		var token string
		if json.Unmarshal(request.AccessToken, &token) != nil || token == "" {
			return nil, failure(400, "IAM_CONTEXT_INVALID_ARGUMENT")
		}
		grant, err = i.Service.loadGrant(ctx, token, reference)
		if err != nil {
			return nil, err
		}
		expectedTenant = grant.TenantUUID
	}
	var result Result
	if ws {
		result, err = i.Service.revalidateWS(ctx, wsQuery, false, grant)
	} else {
		result, err = i.Service.resolve(ctx, query, false, grant)
	}
	if err != nil {
		return nil, err
	}
	if result.TenantUUID != expectedTenant {
		return nil, failure(403, "IAM_CONTEXT_TENANT_FORBIDDEN")
	}
	return map[string]interface{}{"result": result}, nil
}
