package capability_registry

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	tenants "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/tenant"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type retentionResult struct {
	trace m.InvocationTrace
	event m.CapabilityEventPublication
}

func retentionResultTest(t *testing.T) (*gorm.DB, string, RetentionCutoffs) {
	t.Helper()
	db := retentionDB(t)
	tenant := &tenants.Tenant{Key: "results", Name: "results"}
	require.NoError(t, db.Create(tenant).Error)
	now := time.Now().UTC().Truncate(time.Second)
	return db, tenant.UUID.String(), RetentionCutoffs{
		Success: now.AddDate(0, 0, -7), Failure: now.AddDate(0, 0, -90),
		Pending: now.Add(-24 * time.Hour), Quarantine: now.AddDate(0, 0, -1), Limit: 200,
	}
}

func technicalResult(t *testing.T, tenant string, at time.Time) retentionResult {
	t.Helper()
	trace := m.InvocationTrace{
		TenantUUID: tenant, TraceID: uuid.NewString(), RecordClass: m.InvocationAuditClass,
		CompletedAt: &at, Status: "completed", ProtocolUsed: "core_internal", PluginID: "corex.platform",
		CapabilityID:    "com.corex.runtime.taskqueue.service_consume",
		RequestPayload:  []byte(`{"body":{"operation":"dequeue","contract_version":"taskqueue.v2","tenant_key":"` + tenant + `"}}`),
		ResponsePayload: []byte(`{"_audit":{"mode":"bounded","version":1,"omitted":1},"contract_version":"taskqueue.v2","messages":{"_omitted":"content","size":0}}`),
	}
	event := m.CapabilityEventPublication{
		TenantUUID: tenant, TraceID: trace.TraceID, RecordClass: m.InvocationNotificationClass,
		Topic: "_topic.integration.gateway.invocation.succeeded", Status: "unrouted", Attempts: 1,
		TerminalAt: &at, PublishTime: &at, DeliveryReceipt: uuid.NewString(),
	}
	p := retentionResult{trace, event}
	p.syncPayload(t)
	return p
}

func (p *retentionResult) syncPayload(t *testing.T) {
	t.Helper()
	tr := p.trace
	raw, err := json.Marshal(map[string]any{
		"tenant_uuid": tr.TenantUUID, "trace_id": tr.TraceID, "plugin_id": tr.PluginID,
		"capability_id": tr.CapabilityID, "status": tr.Status, "protocol_used": tr.ProtocolUsed, "fallback_used": tr.FallbackUsed,
	})
	require.NoError(t, err)
	p.event.Payload = raw
}

func (p *retentionResult) save(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Create(&p.event).Error)
	p.trace.EventPublicationID = &p.event.UUID
	require.NoError(t, db.Create(&p.trace).Error)
}

func (p *retentionResult) check(t *testing.T, db *gorm.DB, retained bool) {
	t.Helper()
	for _, item := range []struct {
		value any
		id    uuid.UUID
	}{{&m.InvocationTrace{}, p.trace.UUID}, {&m.CapabilityEventPublication{}, p.event.UUID}} {
		var n int64
		require.NoError(t, db.Unscoped().Model(item.value).Where("uuid = ?", item.id).Count(&n).Error)
		require.Equal(t, retained, n == 1, "%T", item.value)
	}
}

func TestRetentionUnroutedUsesSuccessDeadlineForVerifiedPair(t *testing.T) {
	for _, expiryOnly := range []bool{false, true} {
		db, tenant, c := retentionResultTest(t)
		c.ExpiryOnly = expiryOnly
		r := NewRetentionRepository(db)
		old := c.Success.Add(-time.Hour)
		p := technicalResult(t, tenant, old)
		p.save(t, db)
		for _, apply := range []bool{false, true} {
			got, err := r.Batch(context.Background(), c, apply)
			require.NoError(t, err)
			require.Equal(t, RetentionBatch{Traces: 1, Events: 1}, got)
			p.check(t, db, !apply)
		}
		again, err := r.Batch(context.Background(), c, true)
		require.NoError(t, err)
		require.Zero(t, again)
	}
}

func TestRetentionUnroutedRollbackAndSeparateWindows(t *testing.T) {
	db, tenant, c := retentionResultTest(t)
	p := technicalResult(t, tenant, c.Success.Add(-time.Hour))
	p.save(t, db)
	r := NewRetentionRepository(db)
	ctx := context.Background()
	high, err := r.ScanHighwater(ctx)
	require.NoError(t, err)
	w := RetentionWindow{Before: RetentionPosition{Events: high.Events}, End: high, Highwater: high}
	stop := errors.New("rollback")
	err = db.Transaction(func(tx *gorm.DB) error {
		got, next, err := NewRetentionRepository(tx).BatchWindow(ctx, c, true, w)
		require.NoError(t, err)
		require.Equal(t, RetentionBatch{Traces: 1, Events: 1}, got)
		require.True(t, next.Complete)
		p.check(t, tx, false)
		return stop
	})
	require.ErrorIs(t, err, stop)
	p.check(t, db, true)
	w.Before.Events, w.End.Events, w.Highwater.Events = 0, 0, 0
	got, _, err := r.BatchWindow(ctx, c, true, w)
	require.NoError(t, err)
	require.Zero(t, got, "通知不能超出冻结上界")
	p.check(t, db, true)
}

func TestRetentionUnroutedPreservesUnprovenAndCriticalRows(t *testing.T) {
	db, tenant, c := retentionResultTest(t)
	old := c.Success.Add(-time.Hour)
	tests := map[string]func(*retentionResult){
		"recent completion":    func(p *retentionResult) { p.trace.CompletedAt = &c.Success },
		"recent publication":   func(p *retentionResult) { p.event.TerminalAt, p.event.PublishTime = &c.Success, &c.Success },
		"no completion":        func(p *retentionResult) { p.trace.CompletedAt = nil },
		"missing publish time": func(p *retentionResult) { p.event.PublishTime = nil },
		"missing receipt":      func(p *retentionResult) { p.event.DeliveryReceipt = "" },
		"invalid receipt":      func(p *retentionResult) { p.event.DeliveryReceipt = "unverified" },
		"zero receipt":         func(p *retentionResult) { p.event.DeliveryReceipt = uuid.Nil.String() },
		"retry":                func(p *retentionResult) { p.event.Attempts = 2 },
		"failed":               func(p *retentionResult) { p.event.Status = "failed" },
		"delivery error":       func(p *retentionResult) { p.event.LastError = "timeout" },
		"unconfirmed":          func(p *retentionResult) { p.event.Status = "unconfirmed" },
		"failed topic":         func(p *retentionResult) { p.event.Topic = "_topic.integration.gateway.invocation.failed" },
		"payment topic":        func(p *retentionResult) { p.event.Topic = "payment.succeeded" },
		"business event":       func(p *retentionResult) { p.event.RecordClass = "business_event" },
		"unclassified":         func(p *retentionResult) { p.trace.RecordClass = "legacy_unclassified" },
		"denied":               func(p *retentionResult) { p.trace.Status = "denied" },
		"error":                func(p *retentionResult) { p.trace.ErrorSummary = "denied" },
		"published":            func(p *retentionResult) { p.trace.EventPublished = true },
		"fallback":             func(p *retentionResult) { p.trace.FallbackUsed = true },
		"idempotent":           func(p *retentionResult) { p.trace.IdempotencyKey = "replay-key" },
		"other plugin":         func(p *retentionResult) { p.trace.PluginID = "business" },
		"other protocol":       func(p *retentionResult) { p.trace.ProtocolUsed = "http" },
		"security mutation":    func(p *retentionResult) { p.trace.CapabilityID = "com.corex.iam.permissions.service_write" },
		"unregistered": func(p *retentionResult) {
			p.trace.TenantUUID = uuid.NewString()
			p.event.TenantUUID = p.trace.TenantUUID
		},
		"cross tenant":   func(p *retentionResult) { p.event.TenantUUID = uuid.NewString() },
		"trace mismatch": func(p *retentionResult) { p.event.TraceID = uuid.NewString() },
		"body missing":   func(p *retentionResult) { p.trace.RequestPayload = []byte("{}") },
		"ack": func(p *retentionResult) {
			p.trace.RequestPayload = []byte(`{"body":{"operation":"ack","contract_version":"taskqueue.v2","tenant_key":"` + tenant + `"}}`)
		},
		"unrecognized reply": func(p *retentionResult) { p.trace.ResponsePayload = []byte(`{"messages":[]}`) },
		"raw message": func(p *retentionResult) {
			p.trace.ResponsePayload = []byte(`{"contract_version":"taskqueue.v2","messages":[{}]}`)
		},
		"unknown redaction": func(p *retentionResult) {
			p.trace.ResponsePayload = []byte(`{"contract_version":"taskqueue.v2","messages":{"_omitted":"content"}}`)
		},
	}
	protected := make(map[string]retentionResult)
	for name, alter := range tests {
		p := technicalResult(t, tenant, old)
		alter(&p)
		p.syncPayload(t)
		p.save(t, db)
		protected[name] = p
	}
	mismatch := technicalResult(t, tenant, old)
	mismatch.event.Payload = technicalResult(t, tenant, old).event.Payload
	mismatch.save(t, db)
	protected["payload mismatch"] = mismatch

	shared := technicalResult(t, tenant, old)
	shared.save(t, db)
	ref := technicalResult(t, uuid.NewString(), old).trace
	ref.EventPublicationID = &shared.event.UUID
	require.NoError(t, db.Create(&ref).Error)
	require.NoError(t, db.Delete(&ref).Error)
	protected["also referenced by a soft-deleted trace"] = shared

	unlinked := technicalResult(t, tenant, old).event
	require.NoError(t, db.Create(&unlinked).Error)
	valid := technicalResult(t, tenant, old)
	valid.save(t, db)
	repo := NewRetentionRepository(db)
	for _, apply := range []bool{false, true} {
		got, err := repo.Batch(context.Background(), c, apply)
		require.NoError(t, err)
		require.Equal(t, RetentionBatch{Traces: 1, Events: 1}, got)
		valid.check(t, db, !apply)
		for name, p := range protected {
			t.Run(name, func(t *testing.T) { p.check(t, db, true) })
		}
		require.NoError(t, db.Take(&m.CapabilityEventPublication{}, unlinked.ID).Error)
	}
}

func TestRetentionUnroutedChecksReadSchemasAndTenant(t *testing.T) {
	db, tenant, c := retentionResultTest(t)
	old := c.Success.Add(-time.Hour)
	baseline := func(errors, unknown int) retentionResult {
		p := technicalResult(t, tenant, old)
		p.trace.CapabilityID = baselineRead
		p.trace.RequestPayload = []byte(`{"schema":"powerx.iam.authorization-baseline-query/v1","operation":"read_member_baselines"}`)
		res, err := json.Marshal(map[string]any{
			"schema": "powerx.iam.authorization-baseline-result/v1", "tenant_uuid": tenant, "error_count": errors, "unknown_count": unknown,
		})
		require.NoError(t, err)
		p.trace.ResponsePayload = res
		p.syncPayload(t)
		return p
	}
	identity := func(operation, schema, resultTenant string) retentionResult {
		p := technicalResult(t, tenant, old)
		p.trace.CapabilityID = identityRead
		p.trace.RequestPayload = []byte(`{"body":{"operation":"` + operation + `","request":{"schema":"powerx.iam.plugin-` + schema + `-identity-query/v1"}}}`)
		p.trace.ResponsePayload = []byte(`{"result":{"schema":"powerx.iam.plugin-` + schema + `-identity/v1","tenant_uuid":"` + resultTenant + `"}}`)
		p.syncPayload(t)
		return p
	}
	expired := []retentionResult{baseline(0, 0), identity("resolve_request_identity", "request", tenant), identity("revalidate_ws_identity", "ws", tenant)}
	preserved := []retentionResult{baseline(1, 0), baseline(0, 1), identity("resolve_request_identity", "ws", tenant), identity("resolve_request_identity", "request", uuid.NewString())}
	for i := range expired {
		expired[i].save(t, db)
	}
	for i := range preserved {
		preserved[i].save(t, db)
	}
	got, err := NewRetentionRepository(db).Batch(context.Background(), c, true)
	require.NoError(t, err)
	require.Equal(t, RetentionBatch{Traces: 3, Events: 3}, got)
	for _, p := range expired {
		p.check(t, db, false)
	}
	for _, p := range preserved {
		p.check(t, db, true)
	}
}

func TestRetentionUnroutedBoundedMixedScan(t *testing.T) {
	db, tenant, c := retentionResultTest(t)
	c.ExpiryOnly = true
	c.Limit = 2
	old := c.Success.Add(-time.Hour)
	ctx := context.Background()
	r := NewRetentionRepository(db)
	// 先有一个普通过期通知。成对处理用完通知额度时，它不能被游标略过。
	independent := technicalResult(t, tenant, old).event
	independent.Status = "published"
	require.NoError(t, db.Create(&independent).Error)
	ordinary := technicalResult(t, tenant, old).trace
	require.NoError(t, db.Create(&ordinary).Error)
	bad := technicalResult(t, tenant, old)
	bad.event.Payload = []byte(`{}`)
	bad.save(t, db)
	var pairs []retentionResult
	for range 5 {
		p := technicalResult(t, tenant, old)
		p.save(t, db)
		pairs = append(pairs, p)
	}
	high, err := r.ScanHighwater(ctx)
	require.NoError(t, err)
	var pos RetentionPosition
	var total RetentionBatch
	for i := 0; i < 10 && pos != high; i++ {
		w, err := r.ScanWindow(ctx, pos, high)
		require.NoError(t, err)
		preview, plan, err := r.BatchWindow(ctx, c, false, w)
		require.NoError(t, err)
		got, progress, err := r.BatchWindow(ctx, c, true, w)
		require.NoError(t, err)
		require.Equal(t, preview, got)
		require.Equal(t, plan, progress)
		require.True(t, progress.Valid())
		require.NotEqual(t, pos, progress.Next)
		require.LessOrEqual(t, got.Events, int64(c.Limit))
		require.LessOrEqual(t, got.Traces, int64(c.Limit))
		pos = progress.Next
		total.Events += got.Events
		total.Traces += got.Traces
	}
	require.Equal(t, high, pos)
	require.Equal(t, RetentionBatch{Traces: 6, Events: 6}, total)
	bad.check(t, db, true)
	for _, p := range pairs {
		p.check(t, db, false)
	}
}

func TestRetentionUnroutedRespectsConfiguredCutoffsAndLongRetention(t *testing.T) {
	db, tenant, c := retentionResultTest(t)
	c.ExpiryOnly = true
	c.Success = c.Success.AddDate(0, 0, -23)
	young := technicalResult(t, tenant, c.Success.Add(time.Hour))
	young.save(t, db)
	aged := technicalResult(t, tenant, c.Failure.Add(-time.Hour))
	aged.event.DeliveryReceipt = ""
	aged.save(t, db)
	got, err := NewRetentionRepository(db).Batch(context.Background(), c, true)
	require.NoError(t, err)
	require.Equal(t, RetentionBatch{Traces: 1, Events: 1}, got)
	aged.check(t, db, false)
	young.check(t, db, true)
}

func TestRetentionUnroutedNewReferenceRollsBackWholeBatch(t *testing.T) {
	db, tenant, c := retentionResultTest(t)
	old := c.Success.Add(-time.Hour)
	first := technicalResult(t, tenant, old)
	second := technicalResult(t, tenant, old)
	first.save(t, db)
	second.save(t, db)
	// 模拟审计已删、通知删除前出现第二处引用。即使另一组已命中也不能提交半批。
	ref := technicalResult(t, tenant, old).trace
	ref.EventPublicationID = &second.event.UUID
	seen := false
	require.NoError(t, db.Callback().Delete().Before("gorm:delete").Register("test:new_publication_ref", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*m.CapabilityEventPublication); ok && !seen {
			seen = true
			tx.AddError(tx.Session(&gorm.Session{NewDB: true}).Create(&ref).Error)
		}
	}))
	out, err := NewRetentionRepository(db).Batch(context.Background(), c, true)
	require.True(t, seen)
	require.EqualError(t, err, "retention_publication_changed")
	require.Zero(t, out)
	first.check(t, db, true)
	second.check(t, db, true)
}

func TestRetentionUnroutedMalformedAndExtendedEvidence(t *testing.T) {
	tenant := uuid.NewString()
	p := technicalResult(t, tenant, time.Now())
	row := unroutedResult{
		TenantUUID: tenant, TraceID: p.trace.TraceID, CapabilityID: p.trace.CapabilityID,
		DeliveryReceipt: p.event.DeliveryReceipt, Payload: p.event.Payload,
		RequestPayload: p.trace.RequestPayload, ResponsePayload: p.trace.ResponsePayload,
	}
	require.True(t, row.verified())
	for _, raw := range []string{
		`null`, `{"messages":`, `{"contract_version":"taskqueue.v2","messages":null}`,
		`{"contract_version":"taskqueue.v2","messages":[],"error":"denied"}`,
		`{"contract_version":"taskqueue.v2","messages":[],"unknown":1}`,
		`{"contract_version":"taskqueue.v2","messages":{"_omitted":"content","size":0},"_audit":{"mode":"bounded","version":1,"omitted":0}}`,
		`{"contract_version":"taskqueue.v2","messages":{"_omitted":"content","size":0,"extra":0},"_audit":{"mode":"bounded","version":1,"omitted":1}}`,
	} {
		invalid := row
		invalid.ResponsePayload = []byte(raw)
		require.False(t, invalid.verified(), raw)
	}
	row.ResponsePayload = []byte(`{"contract_version":"taskqueue.v2","messages":[]}`)
	require.True(t, row.verified())
	row.Payload = append(row.Payload[:len(row.Payload)-1], []byte(`,"idempotency_key":"retain"}`)...)
	require.False(t, row.verified())
}
