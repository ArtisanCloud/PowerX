package capability_registry

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	capmetrics "github.com/ArtisanCloud/PowerX/internal/observability/metrics"
	models "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/capability_registry"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/event_bus"
	"github.com/stretchr/testify/require"
)

type tierBus struct {
	event_bus.EventBus
	calls  int
	status string
	err    error
}

func (b *tierBus) PublishAcknowledged(_ string, _ interface{}, _ context.Context) (event_bus.PublicationReceipt, error) {
	b.calls++
	return event_bus.PublicationReceipt{Status: b.status, EventID: "receipt"}, b.err
}

func tierInput() InvocationAuditInput {
	in := idleInvocationForAudit()
	in.CapabilityID = "com.corex.iam.authorization_baseline.service_read"
	in.RequestPayload = map[string]any{"body": map[string]any{"operation": "read_member_baselines", "request": map[string]any{"schema": "powerx.iam.authorization-baseline-query/v1", "member_uuids": []string{"member"}, "permission_codes": []string{"read"}}}}
	in.ResponsePayload = map[string]any{"result": map[string]any{"schema": "powerx.iam.authorization-baseline-result/v1", "tenant_uuid": in.TenantUUID, "items": []any{map[string]any{"allowed": false, "status": "decided"}}}}
	return in
}

func TestTieredAuditReadPersistenceAndRecentStatus(t *testing.T) {
	db := newAuditMemoryDB(t)
	bus := &tierBus{status: "unrouted"}
	now := time.Now()
	a := NewAuditService(AuditServiceOptions{Tiered: true, EventBus: bus, TraceRepo: repo.NewInvocationTraceRepository(db), EventRepo: repo.NewCapabilityEventPublicationRepository(db), Clock: func() time.Time { return now }})
	s := &InvocationService{audit: a, traces: a.traces}
	in := tierInput()
	ctx := reqctx.WithTenantUUID(context.Background(), in.TenantUUID)
	before := capmetrics.ProcessInvocations.Snapshot()["authorization_baseline"]
	for i := 0; i < 100; i++ {
		in.TraceID = fmt.Sprint("test-", i)
		a.RecordInvocation(ctx, in)
	}
	after := capmetrics.ProcessInvocations.Snapshot()["authorization_baseline"]
	require.EqualValues(t, 100, after.Calls-before.Calls)
	require.EqualValues(t, 100, after.Aggregated-before.Aggregated)
	require.Equal(t, 100, bus.calls)
	var n int64
	for _, model := range []any{&models.InvocationTrace{}, &models.CapabilityEventPublication{}} {
		require.NoError(t, db.Model(model).Count(&n).Error)
		require.Zero(t, n)
	}
	record, err := s.GetTrace(ctx, in.TraceID)
	require.NoError(t, err)
	require.Empty(t, record.RequestPayload)
	require.Empty(t, record.ResponsePayload)
	require.False(t, record.EventPublished)
	_, err = a.recentTrace(ctx, "other-caller", in.TraceID)
	require.ErrorIs(t, err, repo.ErrInvocationTraceNotFound)
	_, err = s.GetTrace(reqctx.WithTenantUUID(ctx, "other"), in.TraceID)
	require.ErrorIs(t, err, repo.ErrInvocationTraceNotFound)
	now = now.Add(6 * time.Minute)
	_, err = s.GetTrace(ctx, in.TraceID)
	require.ErrorIs(t, err, repo.ErrInvocationTraceNotFound)
	for i, status := range []string{"published", "dispatched", "unconfirmed", "failed", "unrouted"} {
		bus.status = status
		bus.err = nil
		if status == "failed" {
			bus.err = errors.New("transport")
		}
		if status == "unrouted" {
			a.tiered = false
		}
		in.TraceID = fmt.Sprintf("stored-%d", i)
		a.RecordInvocation(ctx, in)
		var pub models.CapabilityEventPublication
		require.NoError(t, db.Where("trace_id = ?", in.TraceID).First(&pub).Error)
		require.Equal(t, status, pub.Status)
		trace, err := s.GetTrace(ctx, in.TraceID)
		require.NoError(t, err)
		require.NotNil(t, trace.EventPublicationID)
		require.Equal(t, 101+i, bus.calls)
	}
}
func TestTieredAuditConservativeClassification(t *testing.T) {
	for _, edit := range []func(*InvocationAuditInput){
		func(in *InvocationAuditInput) { in.Status = "denied" },
		func(in *InvocationAuditInput) { in.Status = "failed" },
		func(in *InvocationAuditInput) { in.ErrorSummary = "error" },
		func(in *InvocationAuditInput) { in.IdempotencyKey = "key" },
		func(in *InvocationAuditInput) { in.FallbackUsed = true },
		func(in *InvocationAuditInput) { in.CapabilityID = "payment" },
		func(in *InvocationAuditInput) { in.ResponsePayload = nil },
		func(in *InvocationAuditInput) {
			in.ResponsePayload["result"].(map[string]any)["items"] = []any{map[string]any{"status": "error"}}
		},
	} {
		in := tierInput()
		edit(&in)
		require.False(t, optionalInvocation(in))
	}
	in := tierInput()
	in.CapabilityID = "com.corex.iam.identity_context.service_read"
	for _, kind := range []string{"request", "ws"} {
		op := map[string]string{"request": "resolve_request_identity", "ws": "revalidate_ws_identity"}[kind]
		schema := "powerx.iam.plugin-" + kind + "-identity"
		body := map[string]any{"operation": op, "request": map[string]any{"schema": schema + "-query/v1"}}
		req := map[string]any{"body": body}
		res := map[string]any{"result": map[string]any{"schema": schema + "/v1", "tenant_uuid": in.TenantUUID}}
		in.verifiedIdentityRead = verifiedIdentityRead(in.CapabilityID, in.TenantUUID, req, res)
		in.ResponsePayload = redactIdentityTicketPayload(in.CapabilityID, res)
		require.True(t, optionalInvocation(in))
		require.False(t, verifiedIdentityRead(in.CapabilityID, "other", req, res))
		body["operation"] = "exchange_request_credential"
		require.False(t, verifiedIdentityRead(in.CapabilityID, in.TenantUUID, req, res))
	}
}
