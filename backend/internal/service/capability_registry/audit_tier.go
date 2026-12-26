package capability_registry

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	capmetrics "github.com/ArtisanCloud/PowerX/internal/observability/metrics"
	models "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/capability_registry"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
)

// Only verified internal reads can avoid durable evidence. A negative permission
// value in a successful baseline lookup is data, not a denied invocation.
func optionalInvocation(in InvocationAuditInput) bool {
	if in.PluginID != "corex.platform" || in.ProtocolUsed != "core_internal" || in.Status != "completed" || in.ErrorSummary != "" || in.FallbackUsed || in.IdempotencyKey != "" || in.TraceID == "" || len(in.TraceID) > 128 {
		return false
	}
	tenant, err := uuid.Parse(in.TenantUUID)
	if err != nil || tenant == uuid.Nil || tenant.String() != in.TenantUUID {
		return false
	}
	if in.CapabilityID == realtimeStreamID {
		end, ok := in.ResponsePayload["stream_end"].(subscriptionEnd)
		return ok && (end == "reconnect" || end == "caller_canceled")
	}
	if in.CapabilityID == "com.corex.iam.identity_context.service_read" {
		return in.verifiedIdentityRead
	}
	if in.CapabilityID == "com.corex.iam.authorization_baseline.service_read" {
		_, summary, ok := baselineAuditSummary(in)
		var counts struct {
			Errors  *int `json:"error_count"`
			Unknown *int `json:"unknown_count"`
		}
		return ok && json.Unmarshal(summary, &counts) == nil && counts.Errors != nil && *counts.Errors == 0 && counts.Unknown != nil && *counts.Unknown == 0
	}
	return false
}

// Check the tenant before the audit redactor intentionally discards all
// identity fields. Only this boolean is passed alongside the redacted copy.
func verifiedIdentityRead(id, tenant string, request, response map[string]any) bool {
	if id != "com.corex.iam.identity_context.service_read" {
		return false
	}
	body := request["body"]
	result := response["result"]
	if auditString(auditField(result, "tenant_uuid")) != tenant {
		return false
	}
	operation := auditString(auditField(body, "operation"))
	requestSchema := auditString(auditField(auditField(body, "request"), "schema"))
	resultSchema := auditString(auditField(result, "schema"))
	return (operation == "resolve_request_identity" && requestSchema == "powerx.iam.plugin-request-identity-query/v1" && resultSchema == "powerx.iam.plugin-request-identity/v1") ||
		(operation == "revalidate_ws_identity" && requestSchema == "powerx.iam.plugin-ws-identity-query/v1" && resultSchema == "powerx.iam.plugin-ws-identity/v1")
}

// Keep only short-lived status metadata for the existing trace lookup API.
// Each instance owns its cache. No body, access token or decision is cached.
type recentStatus struct {
	at                                time.Time
	tenant, caller, trace, capability string
	latency                           int
}
type recentInvocations struct {
	mu      sync.Mutex
	entries []recentStatus
	next    int
}

const recentLimit = 2048

func (a *AuditService) aggregate(ctx context.Context, in InvocationAuditInput) {
	capmetrics.ProcessInvocations.Aggregated(in.CapabilityID)
	metric := in
	metric.TraceID = ""
	a.emitInvocationMetric(ctx, metric, nil)
	caller := callerSubject(ctx)
	if in.CapabilityID == "com.corex.runtime.taskqueue.service_consume" || len(caller) > 512 || in.TraceID == "" || len(in.TraceID) > 128 {
		return
	}
	item := recentStatus{a.now(), in.TenantUUID, caller, in.TraceID, in.CapabilityID, int(in.Latency / time.Millisecond)}
	cache := &a.recent
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if len(cache.entries) < recentLimit {
		cache.entries = append(cache.entries, item)
	} else {
		cache.entries[cache.next] = item
	}
	cache.next = (cache.next + 1) % recentLimit
}
func (a *AuditService) recentTrace(ctx context.Context, caller, trace string) (*models.InvocationTrace, error) {
	tenant := reqctx.GetTenantUUID(ctx)
	if a != nil && tenant != "" && trace != "" {
		cache := &a.recent
		cache.mu.Lock()
		defer cache.mu.Unlock()
		cutoff := a.now().Add(-5 * time.Minute)
		for i := 0; i < len(cache.entries); i++ {
			row := cache.entries[(cache.next+len(cache.entries)-1-i)%len(cache.entries)]
			if row.at.After(cutoff) && row.tenant == tenant && row.caller == caller && row.trace == trace {
				return &models.InvocationTrace{TenantUUID: tenant, CallerSubject: caller, TraceID: trace, CapabilityID: row.capability, PluginID: "corex.platform", ProtocolUsed: "core_internal", Status: "completed", CompletedAt: &row.at, LatencyMS: row.latency}, nil
			}
		}
	}
	return nil, repo.ErrInvocationTraceNotFound
}
