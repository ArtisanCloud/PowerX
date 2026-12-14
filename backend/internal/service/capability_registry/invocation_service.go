package capability_registry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"

	capmetrics "github.com/ArtisanCloud/PowerX/internal/observability/metrics"
	router "github.com/ArtisanCloud/PowerX/internal/service/capability_registry/router"
	auditpkg "github.com/ArtisanCloud/PowerX/pkg/corex/audit"
	models "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/capability_registry"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/event_bus"
	pxlog "github.com/ArtisanCloud/PowerX/pkg/utils/logger"
)

// InvocationServiceOptions 配置能力调用服务。
type InvocationServiceOptions struct {
	Catalog               *RegistryService
	Router                *router.Service
	TraceRepo             *repo.InvocationTraceRepository
	EventRepo             *repo.CapabilityEventPublicationRepository
	EventBus              event_bus.EventBus
	Auditor               auditpkg.Auditor
	Metrics               *capmetrics.CapabilityRegistryMetrics
	Audit                 *AuditService
	Clock                 func() time.Time
	VersionLock           VersionLock
	HTTPClient            *http.Client
	AIModalHTTPClient     *http.Client
	HTTPBaseURL           string
	GRPCConn              *grpc.ClientConn
	ModelVerifier         ModelKeyVerifier
	TenantAIEnvironment   TenantAIEnvironmentLookup
	CoreInvoker           CoreCapabilityInvoker
	ServiceIdentityIssuer ServiceInvocationIdentityIssuer
}

// InvocationService 负责触发能力调用并记录追踪。
type InvocationService struct {
	catalog               *RegistryService
	router                *router.Service
	traces                *repo.InvocationTraceRepository
	audit                 *AuditService
	versionLock           VersionLock
	modelVerifier         ModelKeyVerifier
	tenantAIEnvironment   TenantAIEnvironmentLookup
	now                   func() time.Time
	httpClient            *http.Client
	aiModalHTTPClient     *http.Client
	httpBaseURL           string
	grpcConn              *grpc.ClientConn
	coreInvoker           CoreCapabilityInvoker
	serviceIdentityIssuer ServiceInvocationIdentityIssuer
	pluginTargetMu        sync.RWMutex
	pluginTargetResolver  PluginServiceTargetResolver
}

// ModelKeyVerifier validates tenant-scoped model_key access.
type ModelKeyVerifier interface {
	VerifyModelKey(ctx context.Context, tenantUUID, env, modality, modelKey string) error
}

// CoreCapabilityInvoker handles service_actor Core capabilities without proxying
// through user-facing admin HTTP routes.
type CoreCapabilityInvoker interface {
	InvokeCoreCapability(ctx context.Context, in CoreCapabilityInvokeInput) (map[string]interface{}, error)
}

// CoreCapabilityInvokeInput describes an internal Core capability invocation.
type CoreCapabilityInvokeInput struct {
	CapabilityID string
	TenantUUID   string
	Method       string
	Endpoint     string
	// Env is resolved by Core before model verification for service LLM calls.
	Env     string
	Query   map[string]string
	Body    map[string]interface{}
	Payload map[string]interface{}
	// Context 仅包含调用方传入的参数，不混入 Selector 生成的路由元数据。
	Context map[string]interface{}
}

// RESTUpstreamError preserves the machine-readable error details returned by a
// Core REST capability. Callers must not have to parse a JSON fragment from an
// error string to identify a provider timeout.
type RESTUpstreamError struct {
	StatusCode    int
	Method        string
	Endpoint      string
	RemoteCode    string
	BusinessCode  string
	RemoteTraceID string
	Details       map[string]interface{}
	Cause         string
	// SafePlugin marks diagnostics sanitized by the service-ticket response parser.
	SafePlugin bool
}

func (e *RESTUpstreamError) PreserveStatus() bool {
	return e != nil && e.BusinessCode != "" && e.StatusCode >= 400 && (e.StatusCode < 500 || e.SafePlugin && e.StatusCode < 600)
}

func (e *RESTUpstreamError) Error() string {
	if e == nil {
		return "REST upstream invocation failed"
	}
	return fmt.Sprintf("proxy REST %s %s failed: status=%d code=%s cause=%s", e.Method, e.Endpoint, e.StatusCode, e.RemoteCode, e.Cause)
}

// InvocationFailureDetails exposes only structured remote diagnostics that
// are explicitly returned by the invoked capability.
func InvocationFailureDetails(err error) map[string]interface{} {
	var upstreamErr *RESTUpstreamError
	if !errors.As(err, &upstreamErr) || (len(upstreamErr.Details) == 0 && upstreamErr.BusinessCode == "" && upstreamErr.RemoteTraceID == "") {
		return nil
	}
	details := make(map[string]interface{}, len(upstreamErr.Details))
	for key, value := range upstreamErr.Details {
		details[key] = value
	}
	if upstreamErr.BusinessCode != "" {
		details["reason_code"] = upstreamErr.BusinessCode
		details["upstream_error_code"] = upstreamErr.BusinessCode
		details["upstream_status"] = upstreamErr.StatusCode
	}
	if upstreamErr.RemoteTraceID != "" {
		details["upstream_trace_id"] = upstreamErr.RemoteTraceID
	}
	return details
}

// InvocationInput 描述调用��求。
type InvocationInput struct {
	CapabilityID      string
	TenantUUID        string
	PreferredProtocol string
	IdempotencyKey    string
	TraceID           string
	Payload           map[string]interface{}
	Context           map[string]interface{}
	// ResolvedToolScope 是 Selector 解析后的内部路由元数据，不属于调用方 context。
	ResolvedToolScope string `json:"-"`
}

// InvocationResult 描述调用结果。
type InvocationResult struct {
	TraceID      string
	Status       string
	ProtocolUsed string
	FallbackUsed bool
	Result       map[string]interface{}
}

// NewInvocationService 构造调用服务实例。
func NewInvocationService(opts InvocationServiceOptions) *InvocationService {
	if opts.Catalog == nil {
		panic("capability invocation service requires catalog service")
	}
	clock := opts.Clock
	if clock == nil {
		clock = time.Now
	}
	audit := opts.Audit
	if audit == nil {
		audit = NewAuditService(AuditServiceOptions{
			EventRepo: opts.EventRepo,
			TraceRepo: opts.TraceRepo,
			EventBus:  opts.EventBus,
			Auditor:   opts.Auditor,
			Metrics:   opts.Metrics,
			Clock:     clock,
		})
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}
	aiModalHTTPClient := opts.AIModalHTTPClient
	if aiModalHTTPClient == nil {
		aiModalHTTPClient = httpClient
	}
	return &InvocationService{
		catalog:               opts.Catalog,
		router:                opts.Router,
		traces:                opts.TraceRepo,
		audit:                 audit,
		versionLock:           opts.VersionLock,
		modelVerifier:         opts.ModelVerifier,
		tenantAIEnvironment:   opts.TenantAIEnvironment,
		now:                   clock,
		httpClient:            httpClient,
		aiModalHTTPClient:     aiModalHTTPClient,
		httpBaseURL:           strings.TrimSuffix(strings.TrimSpace(opts.HTTPBaseURL), "/"),
		grpcConn:              opts.GRPCConn,
		coreInvoker:           opts.CoreInvoker,
		serviceIdentityIssuer: opts.ServiceIdentityIssuer,
	}
}

// VersionLock 描述版本锁执行器行为，用于校验 capabilities_hash。
type VersionLock interface {
	Enforce(ctx context.Context, tenantUUID, capabilityID, hash string) error
	IsUpgradeError(err error) bool
}

// ErrManualUpgradeRequired 表示能力调用前需要管理员确认升级。
var ErrManualUpgradeRequired = errors.New("capability manual upgrade required")

// prepareInvocation is the common admission, live grant, publication, model and
// version gate for both ordinary and streaming calls.
func (s *InvocationService) prepareInvocation(ctx context.Context, in InvocationInput) (context.Context, *models.CapabilityRecord, error) {
	if s == nil {
		return ctx, nil, errors.New("invocation service unavailable")
	}
	if s.router == nil {
		return ctx, nil, errors.New("invocation router unavailable")
	}
	if err := s.audit.checkStorageAdmission(ctx); err != nil {
		return ctx, nil, err
	}
	capabilityID := strings.TrimSpace(in.CapabilityID)
	tenantUUID := strings.TrimSpace(in.TenantUUID)
	if capabilityID == "" || tenantUUID == "" {
		return ctx, nil, errors.New("capability_id and tenant_uuid are required")
	}
	if ServiceCredential(ctx) {
		access, err := s.catalog.credentialAccess.CurrentAccess(ctx)
		if err != nil {
			return ctx, nil, err
		}
		if err = access.Require(capabilityID); err != nil {
			return ctx, nil, err
		}
		if tenantUUID != reqctx.GetTenantUUID(ctx) {
			return ctx, nil, &DirectGrantError{403}
		}
		ctx = context.WithValue(ctx, callerContextKey{}, access.Subject)
	}

	view, err := s.catalog.GetCapability(ctx, capabilityID, false)
	if err != nil {
		return ctx, nil, err
	}
	record := view.Record
	if record == nil {
		return ctx, nil, fmt.Errorf("capability %s not found", capabilityID)
	}
	if !strings.EqualFold(strings.TrimSpace(record.Status), "published") {
		return ctx, nil, fmt.Errorf("capability %s is not published", capabilityID)
	}
	if claims := reqctx.GetClaims(ctx); claims != nil && claims.Issuer == "powerx-sts" &&
		(capabilityID == "com.corex.ai.llm.invoke" || capabilityID == "com.corex.ai.llm.stream") {
		env, err := ResolveSTSLLMEnvironment(ctx, tenantUUID, extractQueryString(in.Payload, "env"), s.tenantAIEnvironment)
		if err != nil {
			return ctx, nil, err
		}
		ctx = context.WithValue(ctx, resolvedLLMEnvironmentKey{}, env)
	}
	if s.modelVerifier != nil && strings.HasPrefix(strings.ToLower(capabilityID), "com.corex.ai.") {
		modality := extractStringFromBody(in.Payload, "modality")
		modelKey := extractStringFromBody(in.Payload, "model_key")
		if modelKey == "" {
			modelKey = extractString(in.Payload, "model_key")
		}
		if modality == "" {
			modality = defaultModalityForCapability(capabilityID)
		}
		if !shouldSkipModelKeyVerification(capabilityID, in.Payload, modelKey) {
			if modelKey == "" && strings.Contains(strings.ToLower(capabilityID), ".stream") {
				return ctx, nil, fmt.Errorf("model_key required")
			}
			env := resolvedLLMEnvironment(ctx)
			if env == "" {
				env = extractQueryString(in.Payload, "env")
			}
			if err := s.modelVerifier.VerifyModelKey(ctx, tenantUUID, env, modality, modelKey); err != nil {
				return ctx, nil, err
			}
		}
	}

	if s.versionLock != nil && strings.TrimSpace(record.CapabilitiesHash) != "" {
		if err := s.versionLock.Enforce(ctx, tenantUUID, capabilityID, strings.TrimSpace(record.CapabilitiesHash)); err != nil {
			if s.versionLock.IsUpgradeError(err) {
				return ctx, nil, fmt.Errorf("%w: %v", ErrManualUpgradeRequired, err)
			}
			return ctx, nil, err
		}
	}

	return ctx, record, nil
}

// Invoke 触发能力调用并记录追踪。
func (s *InvocationService) Invoke(ctx context.Context, in InvocationInput) (InvocationResult, error) {
	var result InvocationResult
	traceID := strings.TrimSpace(in.TraceID)
	if traceID == "" {
		traceID = uuid.NewString()
	}
	result.TraceID = traceID

	ctx, record, err := s.prepareInvocation(ctx, in)
	if err != nil {
		return result, err
	}
	capabilityID := strings.TrimSpace(in.CapabilityID)
	tenantUUID := strings.TrimSpace(in.TenantUUID)

	payloadBytes, err := json.Marshal(in.Payload)
	if err != nil {
		return result, fmt.Errorf("invalid payload: %w", err)
	}
	stickyKey := extractStickyKey(in.Context)

	start := s.now()
	routerResult, invokeErr := s.router.Invoke(ctx, router.InvokeRequest{
		CapabilityID:      capabilityID,
		TenantUUID:        tenantUUID,
		Payload:           payloadBytes,
		StickyKey:         stickyKey,
		PreferredProtocol: strings.TrimSpace(in.PreferredProtocol),
	})
	latency := s.now().Sub(start)

	responseMap := decodeJSONPayload(routerResult.Payload)
	if invokeErr == nil && routerResult.FallbackUsed && hasServiceTicketBinding(record) {
		invokeErr = pluginServiceError(503, "CAPABILITY_SERVICE_FALLBACK_FORBIDDEN")
	}
	if invokeErr != nil {
		result.Status = "failed"
		result.ProtocolUsed = routerResult.Transport
		result.FallbackUsed = routerResult.FallbackUsed
		if s.audit != nil {
			s.audit.RecordInvocation(ctx, InvocationAuditInput{
				TraceID:           traceID,
				TenantUUID:        tenantUUID,
				PluginID:          record.PluginID,
				CapabilityID:      capabilityID,
				PreferredProtocol: in.PreferredProtocol,
				ProtocolUsed:      routerResult.Transport,
				FallbackUsed:      routerResult.FallbackUsed,
				Status:            result.Status,
				IdempotencyKey:    strings.TrimSpace(in.IdempotencyKey),
				RequestPayload:    redactIdentityTicketPayload(in.CapabilityID, in.Payload),
				ResponsePayload:   redactIdentityTicketPayload(in.CapabilityID, responseMap),
				ErrorSummary:      invokeErr.Error(),
				Latency:           latency,
			})
		}
		return result, invokeErr
	}

	result.Status = "completed"
	result.ProtocolUsed = routerResult.Transport
	result.FallbackUsed = routerResult.FallbackUsed

	if !routerResult.FallbackUsed {
		if payload, err := s.executeAdapterCall(ctx, routerResult, in, traceID); err != nil {
			result.Status = "failed"
			result.Result = responseMap
			if s.audit != nil {
				s.audit.RecordInvocation(ctx, InvocationAuditInput{
					TraceID:           traceID,
					TenantUUID:        tenantUUID,
					PluginID:          record.PluginID,
					CapabilityID:      capabilityID,
					PreferredProtocol: in.PreferredProtocol,
					ProtocolUsed:      routerResult.Transport,
					FallbackUsed:      routerResult.FallbackUsed,
					Status:            result.Status,
					IdempotencyKey:    strings.TrimSpace(in.IdempotencyKey),
					RequestPayload:    redactIdentityTicketPayload(in.CapabilityID, in.Payload),
					ResponsePayload:   redactIdentityTicketPayload(in.CapabilityID, responseMap),
					ErrorSummary:      err.Error(),
					Latency:           latency,
				})
			}
			return result, err
		} else if payload != nil {
			responseMap = payload
		} else {
			err := fmt.Errorf("capability adapter %s returned empty response", strings.TrimSpace(routerResult.Transport))
			result.Status = "failed"
			result.Result = responseMap
			if s.audit != nil {
				s.audit.RecordInvocation(ctx, InvocationAuditInput{
					TraceID:           traceID,
					TenantUUID:        tenantUUID,
					PluginID:          record.PluginID,
					CapabilityID:      capabilityID,
					PreferredProtocol: in.PreferredProtocol,
					ProtocolUsed:      routerResult.Transport,
					FallbackUsed:      routerResult.FallbackUsed,
					Status:            result.Status,
					IdempotencyKey:    strings.TrimSpace(in.IdempotencyKey),
					RequestPayload:    redactIdentityTicketPayload(in.CapabilityID, in.Payload),
					ResponsePayload:   redactIdentityTicketPayload(in.CapabilityID, responseMap),
					ErrorSummary:      err.Error(),
					Latency:           latency,
				})
			}
			return result, err
		}
	}

	result.Result = responseMap

	if s.audit != nil {
		s.audit.RecordInvocation(ctx, InvocationAuditInput{
			verifiedIdentityRead: verifiedIdentityRead(capabilityID, tenantUUID, in.Payload, responseMap),
			TraceID:              traceID,
			TenantUUID:           tenantUUID,
			PluginID:             record.PluginID,
			CapabilityID:         capabilityID,
			PreferredProtocol:    in.PreferredProtocol,
			ProtocolUsed:         routerResult.Transport,
			FallbackUsed:         routerResult.FallbackUsed,
			Status:               result.Status,
			IdempotencyKey:       strings.TrimSpace(in.IdempotencyKey),
			RequestPayload:       redactIdentityTicketPayload(in.CapabilityID, in.Payload),
			ResponsePayload:      redactIdentityTicketPayload(in.CapabilityID, responseMap),
			Latency:              latency,
		})
	}

	return result, nil
}

// GetTrace 根据 trace_id 查询调用记录。
func (s *InvocationService) GetTrace(ctx context.Context, traceID string) (*models.InvocationTrace, error) {
	if s == nil || s.traces == nil {
		return nil, errors.New("invocation trace repository unavailable")
	}
	if ServiceCredential(ctx) {
		access, err := s.catalog.credentialAccess.CurrentAccess(ctx)
		if err != nil {
			return nil, err
		}
		record, err := s.traces.GetByCaller(ctx, reqctx.GetTenantUUID(ctx), access.Subject, traceID)
		if errors.Is(err, repo.ErrInvocationTraceNotFound) && access.Subject != "" {
			record, err = s.audit.recentTrace(ctx, access.Subject, traceID)
		}
		if err != nil {
			return nil, err
		}
		if err = access.Require(record.CapabilityID); err != nil {
			return nil, err
		}
		return record, nil
	}
	record, err := s.traces.GetByTraceID(ctx, traceID)
	if errors.Is(err, repo.ErrInvocationTraceNotFound) {
		return s.audit.recentTrace(ctx, callerSubject(ctx), traceID)
	}
	return record, err
}

func (s *InvocationService) executeAdapterCall(ctx context.Context, routerResult router.InvokeResult, in InvocationInput, traceID string) (map[string]interface{}, error) {
	if payload, handled, err := s.invokeTrustedPluginService(ctx, routerResult, in, traceID); handled {
		return payload, err
	}
	transport := strings.ToLower(strings.TrimSpace(routerResult.Transport))
	if transport == "" {
		transport = strings.ToLower(strings.TrimSpace(in.PreferredProtocol))
	}

	if s.coreInvoker != nil {
		if corePayload, ok, err := s.invokeCoreCapability(ctx, in, routerResult); ok || err != nil {
			return corePayload, err
		}
	}

	switch transport {
	case "core_internal":
		return nil, fmt.Errorf("core_internal adapter selected for unsupported capability %q", strings.TrimSpace(in.CapabilityID))
	case "http", "rest":
		if s.httpClient == nil || s.httpBaseURL == "" {
			return nil, errors.New("rest adapter selected but HTTP client/base URL is not configured")
		}
		invokePayload := wrapPluginCapabilityInvokePayload(in, routerResult.Endpoint, routerResult.Labels)
		restPayload, err := buildRESTInvokePayloadWithDefaults(invokePayload, routerResult.Endpoint, routerResult.Labels)
		if err != nil {
			return nil, err
		}
		useAIMultimodalTimeout := shouldUseAIMultimodalTimeout(in.CapabilityID, routerResult.Endpoint, routerResult.Labels, in.Payload)
		return s.invokeREST(ctx, in.CapabilityID, restPayload, traceID, useAIMultimodalTimeout)
	case "grpc":
		if s.grpcConn == nil {
			return nil, errors.New("grpc adapter selected but gRPC connection is not configured")
		}
		grpcPayload, err := buildGRPCInvokePayloadWithDefaults(in.Payload, routerResult.Endpoint, routerResult.Labels)
		if err != nil {
			return nil, err
		}
		return s.invokeGRPC(ctx, grpcPayload)
	default:
		return nil, fmt.Errorf("unsupported capability adapter transport %q", transport)
	}
}

func (s *InvocationService) invokeCoreCapability(ctx context.Context, in InvocationInput, routerResult router.InvokeResult) (map[string]interface{}, bool, error) {
	if s == nil || s.coreInvoker == nil {
		return nil, false, nil
	}
	method := strings.ToUpper(strings.TrimSpace(getString(in.Payload["method"])))
	if method == "" {
		method = strings.ToUpper(strings.TrimSpace(getLabel(routerResult.Labels, "method")))
	}
	endpoint := strings.TrimSpace(getString(in.Payload["endpoint"]))
	if endpoint == "" {
		endpoint = strings.TrimSpace(routerResult.Endpoint)
	}
	body := map[string]interface{}{}
	if rawBody, ok := toStringAnyMap(in.Payload["body"]); ok {
		body = rawBody
	}
	query := mapStringString(in.Payload["query"])
	if method == "" || endpoint == "" {
		return nil, false, nil
	}
	payload, err := s.coreInvoker.InvokeCoreCapability(ctx, CoreCapabilityInvokeInput{
		CapabilityID: strings.TrimSpace(in.CapabilityID),
		TenantUUID:   strings.TrimSpace(in.TenantUUID),
		Method:       method,
		Endpoint:     endpoint,
		Query:        query,
		Body:         body,
		Payload:      in.Payload,
		Context:      in.Context,
	})
	if err != nil {
		if errors.Is(err, ErrCoreCapabilityNotHandled) {
			return nil, false, nil
		}
		return nil, true, err
	}
	return payload, true, nil
}

// ErrCoreCapabilityNotHandled lets a Core invoker decline a capability so the
// selected protocol adapter can handle it.
var ErrCoreCapabilityNotHandled = errors.New("core capability not handled")

func wrapPluginCapabilityInvokePayload(in InvocationInput, endpoint string, labels map[string]string) map[string]interface{} {
	raw := in.Payload
	if len(raw) == 0 || !isPluginCapabilityInvokeEndpoint(endpoint) || hasPluginCapabilityInvokeEnvelope(raw) {
		return raw
	}
	method := strings.ToUpper(strings.TrimSpace(getString(raw["method"])))
	if method == "" {
		method = strings.ToUpper(strings.TrimSpace(getLabel(labels, "method")))
	}
	if method == "" {
		method = http.MethodPost
	}
	action := firstNonEmptyString(
		getString(raw["action"]),
		getString(raw["operation"]),
		getString(raw["intent"]),
	)
	preferredProtocol := firstNonEmptyString(
		getString(raw["preferredProtocol"]),
		getString(raw["preferred_protocol"]),
		strings.TrimSpace(in.PreferredProtocol),
		"agent",
	)
	metadata := map[string]interface{}{
		"capability_id": strings.TrimSpace(in.CapabilityID),
	}
	// 插件的通用调用 envelope 保留原有 tool_scope；typed Core binding
	// 则只接收原始 Context，继续严格校验调用方不能附加代理参数。
	if scope := strings.TrimSpace(in.ResolvedToolScope); scope != "" {
		metadata["tool_scope"] = scope
	}
	for k, v := range in.Context {
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		if _, exists := metadata[key]; exists {
			continue
		}
		metadata[key] = v
	}
	return map[string]interface{}{
		"method":   method,
		"endpoint": strings.TrimSpace(endpoint),
		"headers":  mapStringString(raw["headers"]),
		"query":    mapStringString(raw["query"]),
		"body": map[string]interface{}{
			"capabilityId":      strings.TrimSpace(in.CapabilityID),
			"action":            action,
			"preferredProtocol": preferredProtocol,
			"payload":           stripEnvelopeKeys(raw),
			"metadata":          metadata,
		},
	}
}

func isPluginCapabilityInvokeEndpoint(endpoint string) bool {
	target := strings.TrimSpace(endpoint)
	if target == "" {
		return false
	}
	if parsed, err := url.Parse(target); err == nil && strings.TrimSpace(parsed.Path) != "" {
		target = parsed.Path
	}
	target = strings.ToLower(strings.TrimRight(strings.TrimSpace(target), "/"))
	return strings.HasSuffix(target, "/integration/capabilities/invoke")
}

func hasPluginCapabilityInvokeEnvelope(raw map[string]interface{}) bool {
	if len(raw) == 0 {
		return false
	}
	if strings.TrimSpace(getString(raw["capabilityId"])) != "" || strings.TrimSpace(getString(raw["capability_id"])) != "" {
		return true
	}
	if body, ok := toStringAnyMap(raw["body"]); ok {
		return strings.TrimSpace(getString(body["capabilityId"])) != "" || strings.TrimSpace(getString(body["capability_id"])) != ""
	}
	return false
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if s := strings.TrimSpace(value); s != "" {
			return s
		}
	}
	return ""
}

type restInvokePayload struct {
	Method   string
	Endpoint string
	Headers  map[string]string
	Query    map[string]string
	Body     interface{}
}

type grpcInvokePayload struct {
	Service string
	Method  string
	Headers map[string]string
	Body    map[string]interface{}
}

func buildRESTInvokePayload(raw map[string]interface{}) (restInvokePayload, error) {
	return buildRESTInvokePayloadWithDefaults(raw, "", nil)
}

func buildRESTInvokePayloadWithDefaults(raw map[string]interface{}, defaultEndpoint string, labels map[string]string) (restInvokePayload, error) {
	if len(raw) == 0 {
		return restInvokePayload{}, errors.New("payload required for REST invocation")
	}
	method := strings.ToUpper(strings.TrimSpace(getString(raw["method"])))
	if method == "" {
		method = strings.ToUpper(strings.TrimSpace(getLabel(labels, "method")))
	}
	if method == "" {
		return restInvokePayload{}, errors.New("REST invocation requires method")
	}
	endpoint := strings.TrimSpace(getString(raw["endpoint"]))
	if endpoint == "" {
		endpoint = strings.TrimSpace(defaultEndpoint)
	}
	if endpoint == "" {
		return restInvokePayload{}, errors.New("payload.endpoint required for REST invocation")
	}
	endpoint = applyRESTPathParams(endpoint, raw)
	headers := mapStringString(raw["headers"])
	query := mapStringString(raw["query"])

	var body interface{}
	if b, ok := raw["body"]; ok {
		body = mergeBodyWithTopLevel(raw, b)
	} else if method != http.MethodGet && method != http.MethodHead {
		body = stripEnvelopeKeys(raw)
	}

	return restInvokePayload{
		Method:   method,
		Endpoint: endpoint,
		Headers:  headers,
		Query:    query,
		Body:     body,
	}, nil
}

func buildGRPCInvokePayload(raw map[string]interface{}) (grpcInvokePayload, error) {
	return buildGRPCInvokePayloadWithDefaults(raw, "", nil)
}

func buildGRPCInvokePayloadWithDefaults(raw map[string]interface{}, endpoint string, labels map[string]string) (grpcInvokePayload, error) {
	if len(raw) == 0 {
		return grpcInvokePayload{}, errors.New("payload required for gRPC invocation")
	}
	service := strings.TrimSpace(getString(raw["endpoint"]))
	if service == "" {
		service = strings.TrimSpace(endpoint)
	}
	if service == "" {
		return grpcInvokePayload{}, errors.New("payload.endpoint required for gRPC invocation")
	}
	method := strings.TrimSpace(getString(raw["rpc"]))
	if method == "" {
		method = strings.TrimSpace(getLabel(labels, "rpc"))
	}
	if method == "" {
		return grpcInvokePayload{}, errors.New("payload.rpc required for gRPC invocation")
	}

	body := map[string]interface{}{}
	switch val := raw["body"].(type) {
	case map[string]interface{}:
		body = val
	case map[string]string:
		body = make(map[string]interface{}, len(val))
		for k, v := range val {
			body[k] = v
		}
	case nil:
		body = stripEnvelopeKeys(raw)
	default:
		return grpcInvokePayload{}, errors.New("payload.body for gRPC invocation must be an object")
	}

	return grpcInvokePayload{
		Service: service,
		Method:  method,
		Headers: mapStringString(raw["headers"]),
		Body:    body,
	}, nil
}

func (s *InvocationService) invokeREST(ctx context.Context, capabilityID string, payload restInvokePayload, traceID string, useAIMultimodalTimeout bool) (map[string]interface{}, error) {
	target := applyRESTPathParams(payload.Endpoint, bodyMapForPathParams(payload.Body))
	if !strings.HasPrefix(strings.ToLower(target), "http://") && !strings.HasPrefix(strings.ToLower(target), "https://") {
		target = strings.TrimRight(s.httpBaseURL, "/") + "/" + strings.TrimLeft(target, "/")
	}
	parsed, err := url.Parse(target)
	if err != nil {
		return nil, fmt.Errorf("invalid endpoint %s: %w", payload.Endpoint, err)
	}
	values := parsed.Query()
	for k, v := range payload.Query {
		values.Set(k, v)
	}
	if env := resolvedLLMEnvironment(ctx); env != "" {
		values.Set("env", env)
	}
	parsed.RawQuery = values.Encode()

	var bodyReader io.Reader
	if payload.Body != nil && payload.Method != http.MethodGet && payload.Method != http.MethodHead {
		raw, err := json.Marshal(payload.Body)
		if err != nil {
			return nil, fmt.Errorf("encode REST body failed: %w", err)
		}
		bodyReader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, payload.Method, parsed.String(), bodyReader)
	if err != nil {
		return nil, fmt.Errorf("build REST request failed: %w", err)
	}
	hasContentType := false
	for k, v := range payload.Headers {
		if strings.TrimSpace(v) == "" {
			continue
		}
		req.Header.Set(k, v)
		if strings.EqualFold(k, "Content-Type") {
			hasContentType = true
		}
	}
	if payload.Body != nil && !hasContentType {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/json")
	}
	if req.Header.Get("Authorization") == "" {
		if authz := firstRESTContextString(ctx, "authorization", "Authorization"); authz != "" {
			req.Header.Set("Authorization", authz)
		}
	}
	if traceID != "" && req.Header.Get("X-Trace-Id") == "" {
		req.Header.Set("X-Trace-Id", traceID)
	}
	if tenantUUID := strings.TrimSpace(extractCtxString(ctx, "tenant_uuid")); tenantUUID != "" && req.Header.Get("X-Tenant-UUID") == "" {
		req.Header.Set("X-Tenant-UUID", tenantUUID)
	}

	httpClient := s.selectRESTHTTPClient(capabilityID, payload.Endpoint, useAIMultimodalTimeout)
	requestStartedAt := time.Now()
	modelKey := extractModelKeyFromRESTPayload(payload)
	provider := extractProviderFromRESTPayload(payload)
	timeoutMs := int64(0)
	if httpClient != nil && httpClient.Timeout > 0 {
		timeoutMs = httpClient.Timeout.Milliseconds()
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		elapsedMs := time.Since(requestStartedAt).Milliseconds()
		pxlog.WarnF(
			ctx,
			"[capability_registry.invoke] rest_proxy_failed capability_id=%s method=%s upstream_url=%s provider=%s model_key=%s trace_id=%s request_id=%s tenant_uuid=%s use_ai_modal_timeout=%t client_timeout_ms=%d elapsed_ms=%d timeout_source=%s error=%v",
			strings.TrimSpace(capabilityID),
			strings.ToUpper(strings.TrimSpace(payload.Method)),
			sanitizeURLForLog(parsed),
			provider,
			modelKey,
			strings.TrimSpace(traceID),
			extractCtxString(ctx, "request_id"),
			extractCtxString(ctx, "tenant_uuid"),
			useAIMultimodalTimeout,
			timeoutMs,
			elapsedMs,
			classifyTimeoutSource(ctx, err),
			err,
		)
		return nil, fmt.Errorf("proxy REST request failed: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read REST response failed: %w", err)
	}
	elapsedMs := time.Since(requestStartedAt).Milliseconds()
	if resp.StatusCode >= 500 {
		pxlog.WarnF(
			ctx,
			"[capability_registry.invoke] rest_proxy_upstream_5xx capability_id=%s method=%s upstream_url=%s upstream_status_code=%d provider=%s model_key=%s trace_id=%s request_id=%s tenant_uuid=%s use_ai_modal_timeout=%t client_timeout_ms=%d elapsed_ms=%d",
			strings.TrimSpace(capabilityID),
			strings.ToUpper(strings.TrimSpace(payload.Method)),
			sanitizeURLForLog(parsed),
			resp.StatusCode,
			provider,
			modelKey,
			strings.TrimSpace(traceID),
			extractCtxString(ctx, "request_id"),
			extractCtxString(ctx, "tenant_uuid"),
			useAIMultimodalTimeout,
			timeoutMs,
			elapsedMs,
		)
	}
	if resp.StatusCode >= 400 {
		return nil, newRESTUpstreamError(resp.StatusCode, payload.Method, parsed.Path, respBytes)
	}
	if len(respBytes) == 0 {
		return map[string]interface{}{
			"status": resp.Status,
		}, nil
	}
	var out interface{}
	if err := json.Unmarshal(respBytes, &out); err != nil {
		return map[string]interface{}{
			"raw":    string(respBytes),
			"status": resp.Status,
		}, nil
	}
	if m, ok := out.(map[string]interface{}); ok {
		return m, nil
	}
	return map[string]interface{}{
		"value":  out,
		"status": resp.Status,
	}, nil
}

func newRESTUpstreamError(statusCode int, method, endpoint string, raw []byte) error {
	remote := struct {
		ErrorCode string                 `json:"error_code"`
		TraceID   string                 `json:"trace_id"`
		Message   string                 `json:"message"`
		Error     string                 `json:"error"`
		Details   map[string]interface{} `json:"details"`
	}{}
	decodeErr := json.Unmarshal(raw, &remote)
	businessCode := strings.TrimSpace(remote.ErrorCode)
	if decodeErr != nil || !validRESTBusinessCode(businessCode) {
		businessCode = ""
	}
	cause := strings.TrimSpace(remote.Error)
	if cause == "" {
		cause = strings.TrimSpace(remote.Message)
	}
	if cause == "" {
		cause = strings.TrimSpace(string(raw))
	}
	if len(cause) > 512 {
		cause = cause[:512]
	}
	remoteCode := businessCode
	if remoteCode == "" {
		remoteCode = strings.TrimSpace(remote.Message)
	}
	return &RESTUpstreamError{
		StatusCode:    statusCode,
		Method:        strings.ToUpper(strings.TrimSpace(method)),
		Endpoint:      strings.TrimSpace(endpoint),
		RemoteCode:    remoteCode,
		BusinessCode:  businessCode,
		RemoteTraceID: strings.TrimSpace(remote.TraceID),
		Details:       remote.Details,
		Cause:         cause,
	}
}

func validRESTBusinessCode(code string) bool {
	if len(code) < 3 || len(code) > 128 {
		return false
	}
	for i, ch := range code {
		if ch >= 'A' && ch <= 'Z' {
			continue
		}
		if i > 0 && (ch == '_' || ch >= '0' && ch <= '9') {
			continue
		}
		return false
	}
	return true
}

func firstRESTContextString(ctx context.Context, keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(extractCtxString(ctx, key)); value != "" {
			return value
		}
	}
	return ""
}

func applyRESTPathParams(endpoint string, raw map[string]interface{}) string {
	result := strings.TrimSpace(endpoint)
	if result == "" || len(raw) == 0 || !strings.Contains(result, "{") {
		return result
	}
	for key, value := range raw {
		name := strings.TrimSpace(key)
		if name == "" {
			continue
		}
		placeholder := "{" + name + "}"
		if !strings.Contains(result, placeholder) {
			continue
		}
		replacement := url.PathEscape(strings.TrimSpace(fmt.Sprint(value)))
		result = strings.ReplaceAll(result, placeholder, replacement)
	}
	return result
}

func bodyMapForPathParams(body interface{}) map[string]interface{} {
	out, ok := toStringAnyMap(body)
	if !ok {
		return nil
	}
	return out
}

func (s *InvocationService) selectRESTHTTPClient(capabilityID, endpoint string, useAIMultimodalTimeout bool) *http.Client {
	if s == nil {
		return &http.Client{Timeout: 20 * time.Second}
	}
	if (useAIMultimodalTimeout || isAIMultimodalCapability(capabilityID, endpoint)) && s.aiModalHTTPClient != nil {
		return s.aiModalHTTPClient
	}
	if s.httpClient != nil {
		return s.httpClient
	}
	return &http.Client{Timeout: 20 * time.Second}
}

func sanitizeURLForLog(u *url.URL) string {
	if u == nil {
		return ""
	}
	return strings.TrimSpace(u.Scheme + "://" + u.Host + u.Path)
}

func classifyTimeoutSource(ctx context.Context, err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "context_deadline_exceeded"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "transport_timeout"
	}
	if ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "request_context_deadline"
	}
	return "non_timeout_error"
}

func extractModelKeyFromRESTPayload(payload restInvokePayload) string {
	if payload.Body == nil {
		return ""
	}
	bodyMap, ok := payload.Body.(map[string]interface{})
	if !ok {
		return ""
	}
	return strings.TrimSpace(extractString(bodyMap, "model_key"))
}

func extractProviderFromRESTPayload(payload restInvokePayload) string {
	if payload.Body == nil {
		return ""
	}
	bodyMap, ok := payload.Body.(map[string]interface{})
	if !ok {
		return ""
	}
	return strings.TrimSpace(extractString(bodyMap, "provider"))
}

func extractCtxString(ctx context.Context, key string) string {
	if ctx == nil || strings.TrimSpace(key) == "" {
		return ""
	}
	value := ctx.Value(key)
	if value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

func shouldUseAIMultimodalTimeout(capabilityID, endpoint string, labels map[string]string, payload map[string]interface{}) bool {
	if isAIMultimodalCapability(capabilityID, endpoint) {
		return true
	}
	if isAILabels(labels) {
		return true
	}
	if isAIPayload(payload) {
		return true
	}
	return false
}

func isAIMultimodalCapability(capabilityID, endpoint string) bool {
	lowerCapability := strings.ToLower(strings.TrimSpace(capabilityID))
	if strings.HasPrefix(lowerCapability, "com.corex.ai.") {
		return true
	}
	if endpoint == "" {
		return false
	}
	target := strings.TrimSpace(endpoint)
	if parsed, err := url.Parse(target); err == nil && strings.TrimSpace(parsed.Path) != "" {
		target = parsed.Path
	}
	target = strings.ToLower(strings.TrimSpace(target))
	return strings.HasPrefix(target, "/ai/")
}

func isAILabels(labels map[string]string) bool {
	if len(labels) == 0 {
		return false
	}
	toolScope := strings.ToLower(strings.TrimSpace(getLabel(labels, "tool_scope")))
	intent := strings.ToLower(strings.TrimSpace(getLabel(labels, "intent")))
	if strings.HasPrefix(toolScope, "ai.") || toolScope == "ai" {
		return true
	}
	if strings.HasPrefix(intent, "ai.") || intent == "ai" {
		return true
	}
	return false
}

func isAIPayload(payload map[string]interface{}) bool {
	if len(payload) == 0 {
		return false
	}
	body, _ := toStringAnyMap(payload["body"])
	if body == nil {
		body = payload
	}
	if strings.TrimSpace(extractString(body, "model_key")) != "" {
		return true
	}
	if strings.TrimSpace(extractString(body, "modality")) != "" {
		return true
	}
	if strings.TrimSpace(extractString(body, "model")) != "" {
		if _, hasMessages := body["messages"]; hasMessages {
			return true
		}
		if _, hasInput := body["input"]; hasInput {
			return true
		}
	}
	return false
}

func (s *InvocationService) invokeGRPC(ctx context.Context, payload grpcInvokePayload) (map[string]interface{}, error) {
	if s.grpcConn == nil {
		return nil, errors.New("grpc proxy unavailable")
	}
	serviceName := protoreflect.FullName(payload.Service)
	desc, err := protoregistry.GlobalFiles.FindDescriptorByName(serviceName)
	if err != nil {
		return nil, fmt.Errorf("grpc service %s not registered: %w", payload.Service, err)
	}
	serviceDesc, ok := desc.(protoreflect.ServiceDescriptor)
	if !ok {
		return nil, fmt.Errorf("%s is not a gRPC service", payload.Service)
	}
	methodDesc := serviceDesc.Methods().ByName(protoreflect.Name(payload.Method))
	if methodDesc == nil {
		return nil, fmt.Errorf("grpc method %s not found in %s", payload.Method, payload.Service)
	}

	reqMsg := dynamicpb.NewMessage(methodDesc.Input())
	requestBytes, err := json.Marshal(payload.Body)
	if err != nil {
		return nil, fmt.Errorf("encode gRPC body failed: %w", err)
	}
	if err := protojson.Unmarshal(requestBytes, reqMsg); err != nil {
		return nil, fmt.Errorf("decode gRPC body failed: %w", err)
	}

	respMsg := dynamicpb.NewMessage(methodDesc.Output())
	md := metadata.New(nil)
	for k, v := range payload.Headers {
		if strings.TrimSpace(v) == "" {
			continue
		}
		md.Append(k, v)
	}
	ctx = metadata.NewOutgoingContext(ctx, md)

	fullMethod := fmt.Sprintf("/%s/%s", payload.Service, payload.Method)
	if err := s.grpcConn.Invoke(ctx, fullMethod, reqMsg, respMsg); err != nil {
		return nil, fmt.Errorf("grpc invoke %s failed: %w", fullMethod, err)
	}

	respBytes, err := protojson.MarshalOptions{EmitUnpopulated: true}.Marshal(respMsg)
	if err != nil {
		return nil, fmt.Errorf("encode gRPC response failed: %w", err)
	}
	var out map[string]interface{}
	if err := json.Unmarshal(respBytes, &out); err != nil {
		return nil, fmt.Errorf("decode gRPC response failed: %w", err)
	}
	return out, nil
}

func mapStringString(v interface{}) map[string]string {
	result := make(map[string]string)
	switch typed := v.(type) {
	case map[string]interface{}:
		for key, value := range typed {
			result[key] = fmt.Sprint(value)
		}
	case map[string]string:
		for key, value := range typed {
			result[key] = value
		}
	}
	return result
}

func getString(v interface{}) string {
	switch typed := v.(type) {
	case string:
		return typed
	case fmt.Stringer:
		return typed.String()
	case json.Number:
		return typed.String()
	default:
		if typed == nil {
			return ""
		}
		return fmt.Sprint(typed)
	}
}

func extractString(m map[string]interface{}, key string) string {
	if len(m) == 0 {
		return ""
	}
	if value, ok := m[key]; ok {
		return strings.TrimSpace(getString(value))
	}
	return ""
}

func extractStringFromBody(payload map[string]interface{}, key string) string {
	if len(payload) == 0 {
		return ""
	}
	body, ok := payload["body"]
	if !ok || body == nil {
		return ""
	}
	switch typed := body.(type) {
	case map[string]interface{}:
		return extractString(typed, key)
	default:
		return ""
	}
}

func extractQueryString(payload map[string]interface{}, key string) string {
	if len(payload) == 0 {
		return ""
	}
	query, ok := payload["query"]
	if !ok || query == nil {
		return ""
	}
	switch typed := query.(type) {
	case map[string]interface{}:
		return extractString(typed, key)
	default:
		return ""
	}
}

func getLabel(labels map[string]string, key string) string {
	if len(labels) == 0 {
		return ""
	}
	return strings.TrimSpace(labels[key])
}

func stripEnvelopeKeys(raw map[string]interface{}) map[string]interface{} {
	if len(raw) == 0 {
		return nil
	}
	result := make(map[string]interface{}, len(raw))
	for k, v := range raw {
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "method", "endpoint", "headers", "query", "body", "rpc", "stream":
			continue
		default:
			result[k] = v
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func mergeBodyWithTopLevel(raw map[string]interface{}, body interface{}) interface{} {
	if len(raw) == 0 || body == nil {
		return body
	}
	bodyMap, ok := toStringAnyMap(body)
	if !ok {
		return body
	}
	merged := make(map[string]interface{}, len(bodyMap)+len(raw))
	for k, v := range bodyMap {
		merged[k] = v
	}
	for k, v := range raw {
		key := strings.ToLower(strings.TrimSpace(k))
		switch key {
		case "method", "endpoint", "headers", "query", "body", "rpc", "stream":
			continue
		}
		if _, exists := merged[k]; exists {
			continue
		}
		merged[k] = v
	}
	return merged
}

func toStringAnyMap(v interface{}) (map[string]interface{}, bool) {
	switch typed := v.(type) {
	case map[string]interface{}:
		return typed, true
	default:
		return nil, false
	}
}

func defaultModalityForCapability(capabilityID string) string {
	lower := strings.ToLower(strings.TrimSpace(capabilityID))
	if strings.Contains(lower, "llm") {
		return "llm"
	}
	if strings.Contains(lower, "image") {
		return "image"
	}
	if strings.Contains(lower, "video") {
		return "video"
	}
	if strings.Contains(lower, "tts") {
		return "audio_tts"
	}
	if strings.Contains(lower, "embedding") || strings.Contains(lower, "embeddings") {
		return "embedding"
	}
	if strings.Contains(lower, "multimodal") {
		return "mixed"
	}
	return ""
}

func isModelListCapability(capabilityID string) bool {
	lower := strings.ToLower(strings.TrimSpace(capabilityID))
	return lower == "com.corex.ai.llm.models/list"
}

func shouldSkipModelKeyVerification(capabilityID string, payload map[string]interface{}, modelKey string) bool {
	// 媒体 v2 在固定 Core binding 内校验型号能力、配置和可信租户环境；
	// 任务读取/取消使用 task_uuid，不能套用旧的 env query + model_key 验证器。
	switch strings.ToLower(strings.TrimSpace(capabilityID)) {
	case "com.corex.ai.llm.active_model.read":
		return true
	case "com.corex.ai.connection.test":
		// 只读连接探测不要求型号；严格 DTO 与租户配置由固定 Core binding 校验。
		return true
	case "com.corex.ai.vlm.invoke", "com.corex.ai.image.invoke", "com.corex.ai.video.invoke", "com.corex.ai.tts.invoke", "com.corex.ai.media.tasks.read", "com.corex.ai.media.tasks.cancel":
		return true
	}
	// Catalog reads select available tenant configuration; they are not model
	// invocations. Their access boundary is the granted catalog capability, not
	// an individual model_key. Keep this an exact allowlist so no other AI
	// capability can bypass model ownership verification.
	if isAIModelCatalogReadCapability(capabilityID) {
		return true
	}
	if strings.TrimSpace(modelKey) != "" {
		return false
	}
	if isModelListCapability(capabilityID) {
		return true
	}
	method := strings.ToUpper(strings.TrimSpace(extractString(payload, "method")))
	if method == "" {
		method = http.MethodGet
	}
	if method != http.MethodGet && method != http.MethodHead {
		return false
	}
	endpoint := strings.TrimSpace(extractString(payload, "endpoint"))
	if endpoint == "" {
		return false
	}
	return isLLMModelsListEndpoint(endpoint)
}

func isAIModelCatalogReadCapability(capabilityID string) bool {
	switch strings.ToLower(strings.TrimSpace(capabilityID)) {
	case "com.corex.ai.catalog.providers.read", "com.corex.ai.catalog.models.read":
		return true
	default:
		return false
	}
}

func isLLMModelsListEndpoint(endpoint string) bool {
	target := strings.TrimSpace(endpoint)
	if target == "" {
		return false
	}
	if parsed, err := url.Parse(target); err == nil && strings.TrimSpace(parsed.Path) != "" {
		target = parsed.Path
	}
	target = strings.TrimRight(strings.ToLower(strings.TrimSpace(target)), "/")
	return strings.HasSuffix(target, "/ai/llm/models")
}

func extractStickyKey(ctx map[string]interface{}) string {
	if len(ctx) == 0 {
		return ""
	}
	const workflowKey = "workflow_instance_id"
	if value, ok := ctx[workflowKey]; ok {
		if str, ok := value.(string); ok {
			return strings.TrimSpace(str)
		}
	}
	return ""
}

func decodeJSONPayload(data []byte) map[string]interface{} {
	if len(data) == 0 {
		return nil
	}
	var out map[string]interface{}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil
	}
	return out
}
