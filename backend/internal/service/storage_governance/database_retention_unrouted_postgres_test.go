package storagegov

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	capm "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	tenants "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/tenant"
	caprepo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/capability_registry"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func seedUnroutedNative(t *testing.T, db *gorm.DB, tenant string, at time.Time) capm.CapabilityEventPublication {
	t.Helper()
	tr := capm.InvocationTrace{
		TenantUUID: tenant, TraceID: uuid.NewString(), RecordClass: capm.InvocationAuditClass,
		CompletedAt: &at, Status: "completed", ProtocolUsed: "core_internal", PluginID: "corex.platform",
		CapabilityID:    "com.corex.runtime.taskqueue.service_consume",
		RequestPayload:  []byte(`{"body":{"operation":"dequeue","contract_version":"taskqueue.v2","tenant_key":"` + tenant + `"}}`),
		ResponsePayload: []byte(`{"_audit":{"mode":"bounded","version":1,"omitted":1},"contract_version":"taskqueue.v2","messages":{"_omitted":"content","size":0}}`),
	}
	payload, err := json.Marshal(map[string]any{
		"tenant_uuid": tenant, "trace_id": tr.TraceID, "capability_id": tr.CapabilityID, "status": tr.Status,
		"plugin_id": tr.PluginID, "protocol_used": tr.ProtocolUsed, "fallback_used": false,
	})
	require.NoError(t, err)
	ev := capm.CapabilityEventPublication{
		TenantUUID: tenant, TraceID: tr.TraceID, RecordClass: capm.InvocationNotificationClass,
		Topic: "_topic.integration.gateway.invocation.succeeded", Status: "unrouted", Attempts: 1,
		TerminalAt: &at, PublishTime: &at, DeliveryReceipt: uuid.NewString(), Payload: payload,
	}
	require.NoError(t, db.Create(&ev).Error)
	tr.EventPublicationID = &ev.UUID
	require.NoError(t, db.Create(&tr).Error)
	return ev
}

func TestDatabaseRetentionNativeUnroutedLocksPreviewAndScheduledRetry(t *testing.T) {
	s, apply, db := retentionNative(t)
	ctx := controlRoot()
	p := adoptRetentionNative(t, s, apply)
	p = enableRetentionNative(t, s, apply, p.Revision)
	tenant := &tenants.Tenant{Key: uuid.NewString(), Name: "owned notification retention"}
	require.NoError(t, db.Create(tenant).Error)
	at := s.opts.Now().UTC().AddDate(0, 0, -p.SuccessDays-1)
	locked := seedUnroutedNative(t, db, tenant.UUID.String(), at)
	seedUnroutedNative(t, db, tenant.UUID.String(), at)
	seedUnroutedNative(t, db, tenant.UUID.String(), at)
	failed := seedUnroutedNative(t, db, tenant.UUID.String(), at)
	require.NoError(t, db.Model(&failed).Update("status", "failed").Error)
	checkRows := func(n int64) {
		t.Helper()
		for _, model := range []any{&capm.InvocationTrace{}, &capm.CapabilityEventPublication{}} {
			var actual int64
			require.NoError(t, db.Unscoped().Model(model).Count(&actual).Error)
			require.Equal(t, n, actual)
		}
	}
	preview, err := s.PreviewDatabaseRetention(ctx, p.Revision)
	require.NoError(t, err)
	require.Equal(t, caprepo.RetentionBatch{Traces: 3, Events: 3}, preview.Counts)
	checkRows(4)

	// 升级前预览即使仍在五分钟有效期内、有同样的版本和窗口，也不能授权扩大清理范围。
	row, err := s.retentionLedger().Get(ctx, db, preview.ID)
	require.NoError(t, err)
	require.NoError(t, db.Model(row).Update("version", 1).Error)
	_, err = s.RunConfirmedDatabaseRetention(ctx, p.Revision, uuid.NewString(), preview.ID)
	require.Equal(t, "DATABASE_RETENTION_PREVIEW_EXPIRED", dto.CodeOf(err))
	checkRows(4)

	preview, err = s.PreviewDatabaseRetention(ctx, p.Revision)
	require.NoError(t, err)
	lock := db.Begin()
	require.NoError(t, lock.Error)
	defer lock.Rollback()
	require.NoError(t, lock.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&capm.CapabilityEventPublication{}, locked.ID).Error)
	key := uuid.NewString()
	run, err := s.RunConfirmedDatabaseRetention(ctx, p.Revision, key, preview.ID)
	require.NoError(t, err)
	require.Equal(t, caprepo.RetentionBatch{Traces: 2, Events: 2}, run.Counts)
	checkRows(2)
	require.NoError(t, lock.Rollback().Error)
	replay, err := s.RunConfirmedDatabaseRetention(ctx, p.Revision, key, preview.ID)
	require.NoError(t, err)
	require.Equal(t, run.Counts, replay.Counts)
	checkRows(2)

	s.runDatabaseRetentionCycle(context.Background(), func(e error) { t.Errorf("scheduled retention: %v", e) })
	checkRows(1)
	require.NoError(t, db.Take(&capm.CapabilityEventPublication{}, failed.ID).Error)
	require.NoError(t, db.Where("event_publication_id = ?", failed.UUID).Take(&capm.InvocationTrace{}).Error)
}
