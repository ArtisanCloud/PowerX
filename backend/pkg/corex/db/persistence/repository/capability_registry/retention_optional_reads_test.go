package capability_registry

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	tenants "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/tenant"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRetentionOptionalReads(t *testing.T) {
	db := retentionDB(t)
	ctx := context.Background()
	repo := NewRetentionRepository(db)
	tenant := &tenants.Tenant{Key: "reads", Name: "reads"}
	require.NoError(t, db.Create(tenant).Error)
	id := tenant.UUID.String()
	now := time.Now().UTC().Truncate(time.Second)
	old := now.AddDate(0, 0, -10)
	cut := RetentionCutoffs{Success: now.AddDate(0, 0, -7), Failure: now.AddDate(0, 0, -90), Pending: now.Add(-24 * time.Hour), Quarantine: now.Add(-24 * time.Hour), Limit: 200}
	encode := func(v any) []byte { b, err := json.Marshal(v); require.NoError(t, err); return b }
	makePair := func(kind string) (m.InvocationTrace, m.CapabilityEventPublication) {
		tr := m.InvocationTrace{TraceID: uuid.NewString(), TenantUUID: id, RecordClass: m.InvocationAuditClass, CompletedAt: &old, PluginID: "corex.platform", ProtocolUsed: "core_internal", Status: "completed", CapabilityID: "com.corex.runtime.taskqueue.service_consume"}
		tr.RequestPayload = encode(map[string]any{"body": map[string]string{"operation": "dequeue", "contract_version": "taskqueue.v2", "tenant_key": id}})
		tr.ResponsePayload = []byte(`{"contract_version":"taskqueue.v2","messages":{"_omitted":"content","size":0}}`)
		switch kind {
		case "iam", "unknown":
			tr.CapabilityID = "com.corex.iam.authorization_baseline.service_read"
			tr.RequestPayload = []byte(`{"operation":"read_member_baselines","schema":"powerx.iam.authorization-baseline-query/v1","member_count":2,"permission_count":1}`)
			summary := map[string]any{"schema": "powerx.iam.authorization-baseline-result/v1", "tenant_uuid": id, "detail_omitted": true, "item_count": 2, "allowed_count": 1, "denied_count": 1, "error_count": 0, "unknown_count": 0}
			if kind == "unknown" {
				summary["unknown_count"] = 1
			}
			tr.ResponsePayload = encode(summary)
		case "array":
			tr.ResponsePayload = []byte(`{"contract_version":"taskqueue.v2","messages":[]}`)
		case "message":
			tr.ResponsePayload = []byte(`{"contract_version":"taskqueue.v2","messages":{"_omitted":"content","size":1}}`)
		case "security":
			tr.CapabilityID = "com.corex.iam.permission.write"
		case "recent":
			tr.CompletedAt = &cut.Success
		case "fallback":
			tr.FallbackUsed = true
		case "error":
			tr.ErrorSummary = "transport failure"
		case "idempotent":
			tr.IdempotencyKey = "key"
		case "legacy":
			tr.RecordClass = "legacy_unclassified"
		}
		payload := map[string]any{"tenant_uuid": id, "plugin_id": tr.PluginID, "capability_id": tr.CapabilityID, "trace_id": tr.TraceID, "status": "completed", "protocol_used": "core_internal", "fallback_used": false}
		ep := m.CapabilityEventPublication{TenantUUID: id, TraceID: tr.TraceID, Topic: "_topic.integration.gateway.invocation.succeeded", RecordClass: m.InvocationNotificationClass, Attempts: 1, Status: "unrouted", PublishTime: &old, TerminalAt: &old, DeliveryReceipt: uuid.NewString()}
		switch kind {
		case "retry":
			ep.Attempts = 2
		case "failed":
			ep.Status = "failed"
		case "unconfirmed":
			ep.Status = "unconfirmed"
			ep.TerminalAt = nil
		case "foreign":
			ep.TenantUUID = uuid.NewString()
		case "trace":
			ep.TraceID = uuid.NewString()
		case "payload":
			payload["status"] = "failed"
		case "topic":
			ep.Topic = "business.order"
		case "receipt":
			ep.DeliveryReceipt = "not-verified"
		case "publish":
			ep.PublishTime = nil
		case "recent_event":
			ep.TerminalAt = &cut.Success
			ep.PublishTime = &cut.Success
		case "last_error":
			ep.LastError = "failed"
		}
		ep.Payload = encode(payload)
		require.NoError(t, db.Create(&ep).Error)
		tr.EventPublicationID = &ep.UUID
		require.NoError(t, db.Create(&tr).Error)
		if kind == "shared" {
			require.NoError(t, db.Create(&m.InvocationTrace{TenantUUID: uuid.NewString(), TraceID: "unknown", Status: "pending", EventPublicationID: &ep.UUID}).Error)
		}
		return tr, ep
	}
	for _, kind := range []string{"unknown", "message", "security", "recent", "fallback", "error", "idempotent", "legacy", "retry", "failed", "unconfirmed", "foreign", "trace", "payload", "topic", "receipt", "publish", "recent_event", "last_error", "shared"} {
		makePair(kind)
	}
	ok, ep := makePair("empty")
	makePair("iam")
	makePair("array")
	assertPresent := func(present int64) {
		var n int64
		require.NoError(t, db.Unscoped().Model(&m.InvocationTrace{}).Where("uuid=?", ok.UUID).Count(&n).Error)
		require.Equal(t, present, n)
		require.NoError(t, db.Unscoped().Model(&m.CapabilityEventPublication{}).Where("uuid=?", ep.UUID).Count(&n).Error)
		require.Equal(t, present, n)
	}
	longer := cut
	longer.Success = now.AddDate(0, 0, -14)
	counts, err := repo.Batch(ctx, longer, false)
	require.NoError(t, err)
	require.Equal(t, RetentionBatch{}, counts)
	counts, err = repo.Batch(ctx, cut, false)
	require.NoError(t, err)
	require.Equal(t, RetentionBatch{Traces: 3, Events: 3}, counts)
	assertPresent(1)
	if db.Dialector.Name() == "postgres" {
		// 其他事务正在处理通知时，两条记录都跳过；释放锁后可由下一轮复查。
		holder := db.Begin()
		require.NoError(t, holder.Error)
		t.Cleanup(func() { holder.Rollback() })
		require.NoError(t, holder.Exec("SELECT 1 FROM "+ep.TableName()+" WHERE uuid=? FOR UPDATE", ep.UUID).Error)
		tx := db.Begin()
		require.NoError(t, tx.Error)
		t.Cleanup(func() { tx.Rollback() })
		skipped, err := NewRetentionRepository(tx).Batch(ctx, cut, true)
		require.NoError(t, err)
		require.Equal(t, RetentionBatch{Traces: 2, Events: 2}, skipped)
		require.NoError(t, tx.Rollback().Error)
		require.NoError(t, holder.Rollback().Error)
		assertPresent(1)
	}
	// 模拟通知删除失败，整批连同已经删除的审计一起回滚。
	const hook = "test:fail_notification_delete"
	require.NoError(t, db.Callback().Delete().Before("gorm:delete").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Model.(*m.CapabilityEventPublication); ok {
			tx.AddError(gorm.ErrInvalidTransaction)
		}
	}))
	_, err = repo.Batch(ctx, cut, true)
	require.ErrorIs(t, err, gorm.ErrInvalidTransaction)
	require.NoError(t, db.Callback().Delete().Remove(hook))
	assertPresent(1)
	cut.Limit = 2
	cut.ExpiryOnly = true
	high, err := repo.ScanHighwater(ctx)
	require.NoError(t, err)
	pos := RetentionPosition{Events: high.Events}
	var total RetentionBatch
	for i := 0; i < 25 && pos != high; i++ {
		w, err := repo.ScanWindow(ctx, pos, high)
		require.NoError(t, err)
		batch, progress, err := repo.BatchWindow(ctx, cut, true, w)
		require.NoError(t, err)
		require.True(t, progress.Valid())
		require.Greater(t, progress.Next.Traces, pos.Traces)
		require.LessOrEqual(t, batch.Traces, int64(2))
		require.Equal(t, batch.Traces, batch.Events)
		total.Traces += batch.Traces
		total.Events += batch.Events
		pos = progress.Next
	}
	require.Equal(t, high, pos)
	require.Equal(t, counts, total)
	assertPresent(0)
	var left int64
	require.NoError(t, db.Unscoped().Model(&m.CapabilityEventPublication{}).Count(&left).Error)
	require.EqualValues(t, 20, left)
	cut.Limit = 200
	again, err := repo.Batch(ctx, cut, true)
	require.NoError(t, err)
	require.Equal(t, RetentionBatch{}, again)
	// 普通异常到期后仍应由原失败期限处理，不能因本次白名单而永远保留。
	cut.Failure = old.Add(time.Hour)
	expired, err := repo.Batch(ctx, cut, true)
	require.NoError(t, err)
	require.Positive(t, expired.Events)
	require.Positive(t, expired.Traces)
}
