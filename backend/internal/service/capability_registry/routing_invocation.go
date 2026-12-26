package capability_registry

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	"github.com/ArtisanCloud/PowerX/internal/service/capability_registry/router"
	models "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
)

// RoutingInvocation is internal to Core. It deliberately has no HTTP method,
// address, arbitrary context or headers. All routing comes from the registry.
type RoutingInvocation struct {
	CapabilityID, Version, BindingDigest, Permission string
	Capability, Tenant, Run, Agent, Operation        uuid.UUID
	Arguments                                        RoutingArguments
	SkillPin                                         string
}

type RoutingArguments struct {
	Role          string
	Inputs        map[string]any
	Object        uuid.UUID
	ObjectVersion string
	Evidence      uuid.UUID
	Original      uuid.UUID
}

// Construct a fresh DTO for the exact published operation. Evidence and
// receipt reads accept a single reference, never the original business inputs.
func (call RoutingInvocation) body(record *models.CapabilityRecord) (map[string]any, error) {
	var policy struct {
		Binding struct {
			Role       string `json:"role"`
			Version    int    `json:"version"`
			Permission string `json:"permission_code"`
			Inspector  string `json:"inspect_capability_id"`
		} `json:"business_routing"`
	}
	args := call.Arguments
	if record == nil || call.Operation == uuid.Nil || call.Version == "" || call.Version != record.PluginVersion || call.Permission == "" ||
		json.Unmarshal(record.Policy, &policy) != nil || policy.Binding.Version != 1 || policy.Binding.Role != args.Role || policy.Binding.Permission != call.Permission ||
		(args.Object == uuid.Nil) != (args.ObjectVersion == "") || strings.TrimSpace(args.ObjectVersion) != args.ObjectVersion || len(args.ObjectVersion) > 256 {
		return nil, errRoutingBinding
	}
	body := map[string]any{"contract_version": 1, "operation_uuid": call.Operation.String(), "resource_version": call.Version}
	switch args.Role {
	case "prepare":
		if args.Object != uuid.Nil || args.Original != uuid.Nil ||
			args.Evidence != uuid.Nil || len(args.Inputs) != 1 {
			return nil, errRoutingBinding
		}
		if call.CapabilityID == spu.ListPrepare {
			n, ok := spu.Limit(args.Inputs)
			if !ok || call.Version != spu.ListVersion {
				return nil, errRoutingBinding
			}
			return map[string]any{"limit": n}, nil
		}
		code, _ := args.Inputs["spu_code"].(string)
		if call.CapabilityID != spu.Prepare || !spu.ValidCode(code) {
			return nil, errRoutingBinding
		}
		return map[string]any{"spu_code": code}, nil
	case "evidence":
		if args.Evidence == uuid.Nil || args.Original != uuid.Nil || args.Inputs != nil || args.Object != uuid.Nil {
			return nil, errRoutingBinding
		}
		body["evidence_ref"] = args.Evidence.String()
	case "receipt":
		if args.Original == uuid.Nil || args.Evidence != uuid.Nil || args.Inputs != nil || args.Object != uuid.Nil {
			return nil, errRoutingBinding
		}
		body["original_operation_uuid"] = args.Original.String()
	case "target", "resolver", "inspect":
		if args.Inputs == nil || args.Evidence != uuid.Nil || args.Original != uuid.Nil || (args.Object != uuid.Nil) != (policy.Binding.Inspector != "") {
			return nil, errRoutingBinding
		}
		body["inputs"] = args.Inputs
		if args.Object != uuid.Nil {
			body["object_uuid"], body["object_version"] = args.Object.String(), args.ObjectVersion
		}
	default:
		return nil, errRoutingBinding
	}
	return body, nil
}

var errRoutingBinding = errors.New("routing.binding_unavailable")
var coreAddress = regexp.MustCompile(`^core://[a-zA-Z0-9][a-zA-Z0-9._/-]{0,254}$`)

// RoutingBindingDigest pins one unambiguous, typed invocation contract.
// A change to its publisher, method, endpoint or policy invalidates the pin.
func RoutingBindingDigest(record *models.CapabilityRecord) (string, error) {
	_, hash, err := routingBinding(record)
	return hash, err
}

func routingBinding(record *models.CapabilityRecord) (string, string, error) {
	var protocols []models.ProtocolBinding
	var policy struct {
		Routing json.RawMessage `json:"business_routing"`
	}
	if record == nil || record.UUID == uuid.Nil || record.CapabilityID == "" || record.PluginID == "" || record.PluginVersion == "" || record.Status != "published" ||
		json.Unmarshal(record.Protocols, &protocols) != nil || json.Unmarshal(record.Policy, &policy) != nil || len(policy.Routing) == 0 {
		return "", "", errRoutingBinding
	}
	var endpoint, schema string
	for _, p := range protocols {
		if p.Channel != "core_internal" {
			continue
		}
		if endpoint != "" || p.Method != "INVOKE" || p.ActorContext != "service_actor" || p.ResourceScope != "tenant" || !coreAddress.MatchString(p.Endpoint) || strings.Contains(p.Endpoint, "..") || strings.Contains(strings.TrimPrefix(p.Endpoint, "core://"), "//") {
			return "", "", errRoutingBinding
		}
		endpoint, schema = p.Endpoint, p.SchemaRef
	}
	if endpoint == "" {
		return "", "", errRoutingBinding
	}
	raw, err := json.Marshal([]any{record.UUID, record.CapabilityID, record.PluginID, record.PluginVersion,
		record.CapabilitiesHash, record.ProtocolHash, endpoint, schema, record.Policy, record.Annotations})
	if err != nil {
		return "", "", errRoutingBinding
	}
	sum := sha256.Sum256(raw)
	return endpoint, hex.EncodeToString(sum[:]), nil
}

// RoutingDispatcher has a private, typed plugin port. The general Invoker
// and CoreCapabilityMux never receive service credentials or this port.
type RoutingDispatcher struct {
	service *InvocationService
	plugin  func(context.Context, RoutingInvocation) (map[string]any, error)
}

// WithRoutingPlugin attaches the trusted host implementation only to the
// business router. It does not change the shared, generic invocation service.
func (s *InvocationService) WithRoutingPlugin(invoke func(context.Context, RoutingInvocation) (map[string]any, error)) RoutingDispatcher {
	return RoutingDispatcher{service: s, plugin: invoke}
}

// InvokeRoutingCapability retains the original, non-plugin entry point.
func (s *InvocationService) InvokeRoutingCapability(ctx context.Context, call RoutingInvocation) (map[string]any, error) {
	return s.WithRoutingPlugin(nil).InvokeRoutingCapability(ctx, call)
}

// InvokeRoutingCapability shares the normal publication, live credential,
// version lock and tenant adapter gates. A fallback, REST or generic proxy
// cannot take over the business operation. Audit retains references only.
func (d RoutingDispatcher) InvokeRoutingCapability(ctx context.Context, call RoutingInvocation) (map[string]any, error) {
	s := d.service
	if s == nil || s.coreInvoker == nil || call.Tenant == uuid.Nil || call.Tenant.String() != reqctx.GetTenantUUID(ctx) ||
		call.Run == uuid.Nil || call.Agent == uuid.Nil || call.Operation == uuid.Nil || call.Capability == uuid.Nil || call.Permission == "" {
		return nil, errRoutingBinding
	}
	ctx, record, err := s.prepareInvocation(ctx, InvocationInput{CapabilityID: call.CapabilityID, TenantUUID: call.Tenant.String(), PreferredProtocol: "core_internal"})
	if err != nil {
		return nil, errRoutingBinding
	}
	endpoint, hash, err := routingBinding(record)
	if err != nil || hash != call.BindingDigest || record.UUID != call.Capability || record.PluginVersion != call.Version || record.CapabilityID != call.CapabilityID {
		return nil, errRoutingBinding
	}
	body, err := call.body(record)
	if err != nil {
		return nil, err
	}
	start := s.now()
	audit := InvocationAuditInput{TraceID: call.Operation.String(), TenantUUID: call.Tenant.String(), PluginID: record.PluginID, CapabilityID: record.CapabilityID,
		PreferredProtocol: "core_internal", Status: "failed", IdempotencyKey: call.Operation.String(), ErrorSummary: "routing.invocation_failed"}
	defer func() {
		audit.Latency = s.now().Sub(start)
		s.audit.RecordInvocation(ctx, audit)
	}()
	selected, err := s.router.Invoke(ctx, router.InvokeRequest{CapabilityID: call.CapabilityID, TenantUUID: call.Tenant.String(), PreferredProtocol: "core_internal"})
	audit.ProtocolUsed, audit.FallbackUsed = selected.Transport, selected.FallbackUsed
	if err != nil || selected.Error != nil || selected.FallbackUsed || selected.Transport != "core_internal" || selected.Endpoint != endpoint ||
		(selected.Labels["method"] != "" && selected.Labels["method"] != "INVOKE") {
		return nil, errRoutingBinding
	}
	var result map[string]any
	if _, reserved := spu.Lookup(call.CapabilityID); reserved {
		op, ok := spu.LookupAt(call.CapabilityID, call.Version)
		if !ok || d.plugin == nil || call.SkillPin == "" || !op.Matches(record) || op.Role != call.Arguments.Role || op.Permission() != call.Permission ||
			endpoint != op.Protocol().Endpoint || len(call.Arguments.Inputs) != 1 || ServiceCredential(ctx) {
			return nil, errRoutingBinding
		}
		result, err = d.plugin(ctx, call)
	} else {
		result, err = s.coreInvoker.InvokeCoreCapability(ctx, CoreCapabilityInvokeInput{
			CapabilityID: record.CapabilityID, TenantUUID: call.Tenant.String(), Env: reqctx.GetEnv(ctx),
			Method: "INVOKE", Endpoint: endpoint, Body: body, Payload: map[string]any{"body": body},
			Context: map[string]any{"agent_uuid": call.Agent.String(), "run_id": call.Run.String(), "permission_code": call.Permission},
		})
	}
	if err != nil || result == nil {
		return nil, errRoutingBinding
	}
	audit.Status, audit.ErrorSummary = "completed", ""
	return result, nil
}
