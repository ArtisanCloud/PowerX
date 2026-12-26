package capability_registry

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	queueRead    = "com.corex.runtime.taskqueue.service_consume"
	baselineRead = "com.corex.iam.authorization_baseline.service_read"
	identityRead = "com.corex.iam.identity_context.service_read"
)

// 只在一对一的技术调用链上缩短保留期。单凭 unrouted 不足以证明成功。
type unroutedResult struct {
	TraceKey, EventKey                int64
	TenantUUID, TraceID, CapabilityID string
	DeliveryReceipt                   string
	RequestPayload, ResponsePayload   datatypes.JSON
	Payload                           datatypes.JSON
}

func knownRetentionFields(value map[string]any, allowed ...string) bool {
	for key := range value {
		if !slices.Contains(allowed, key) {
			return false
		}
	}
	return true
}

func (r unroutedResult) verified() bool {
	for _, value := range []string{r.TenantUUID, r.DeliveryReceipt} {
		id, err := uuid.Parse(value)
		if err != nil || id == uuid.Nil || id.String() != value {
			return false
		}
	}
	var p, req, res map[string]any
	if strings.TrimSpace(r.TraceID) == "" || json.Unmarshal(r.Payload, &p) != nil ||
		!knownRetentionFields(p, "tenant_uuid", "trace_id", "capability_id", "plugin_id", "protocol_used", "preferred_protocol", "latency_ms", "status", "fallback_used") ||
		p["tenant_uuid"] != r.TenantUUID || p["trace_id"] != r.TraceID || p["capability_id"] != r.CapabilityID ||
		p["plugin_id"] != "corex.platform" || p["protocol_used"] != "core_internal" ||
		p["status"] != "completed" || p["fallback_used"] != false ||
		json.Unmarshal(r.RequestPayload, &req) != nil || json.Unmarshal(r.ResponsePayload, &res) != nil {
		return false
	}
	body, _ := req["body"].(map[string]any)
	switch r.CapabilityID {
	case queueRead:
		if !knownRetentionFields(req, "_audit", "body") || !knownRetentionFields(res, "_audit", "contract_version", "messages") ||
			!knownRetentionFields(body, "operation", "contract_version", "tenant_key", "subscriber_id", "worker_id", "wait_timeout_ms", "max_items") ||
			body["operation"] != "dequeue" || body["contract_version"] != "taskqueue.v2" ||
			body["tenant_key"] != r.TenantUUID || res["contract_version"] != "taskqueue.v2" {
			return false
		}
		// bounded 快照的 size 不代表消息数量。只按已完成的 dequeue 技术日志到期，
		// 不推断空队列、业务处理成功或消息已确认，不操作队列或业务事件。
		switch messages := res["messages"].(type) {
		case []any:
			return len(messages) == 0
		case map[string]any:
			audit, _ := res["_audit"].(map[string]any)
			omitted, _ := audit["omitted"].(float64)
			_, sized := messages["size"].(float64)
			return audit["version"] == float64(1) && audit["mode"] == "bounded" && omitted > 0 &&
				len(messages) == 2 && sized && messages["_omitted"] == "content"
		}
	case baselineRead:
		return knownRetentionFields(req, "_audit", "operation", "schema", "member_count", "permission_count", "query_digest") &&
			knownRetentionFields(res, "_audit", "schema", "tenant_uuid", "plugin_id", "allowed_count", "denied_count", "error_count", "unknown_count", "item_count", "decision_digest", "detail_omitted", "evaluated_at") &&
			req["operation"] == "read_member_baselines" && req["schema"] == "powerx.iam.authorization-baseline-query/v1" &&
			res["schema"] == "powerx.iam.authorization-baseline-result/v1" && res["tenant_uuid"] == r.TenantUUID &&
			res["error_count"] == float64(0) && res["unknown_count"] == float64(0)
	case identityRead:
		request, _ := body["request"].(map[string]any)
		result, _ := res["result"].(map[string]any)
		if !knownRetentionFields(req, "_audit", "body") || !knownRetentionFields(body, "operation", "request") ||
			!knownRetentionFields(res, "_audit", "result") || result["tenant_uuid"] != r.TenantUUID || result["error"] != nil {
			return false
		}
		return (body["operation"] == "resolve_request_identity" && request["schema"] == "powerx.iam.plugin-request-identity-query/v1" && result["schema"] == "powerx.iam.plugin-request-identity/v1") ||
			(body["operation"] == "revalidate_ws_identity" && request["schema"] == "powerx.iam.plugin-ws-identity-query/v1" && result["schema"] == "powerx.iam.plugin-ws-identity/v1")
	}
	return false
}

// 仅补充尚未达到失败期限的区间。先限制候选数量再解析快照，解析失败也推进游标。
func verifiedUnrouted(tx *gorm.DB, keys []int64, c RetentionCutoffs, apply bool, progress *RetentionProgress) (map[int64]unroutedResult, error) {
	if len(keys) == 0 || !c.Success.After(c.Failure) || c.Failure.IsZero() || progress.Window.Highwater.Events == 0 {
		return nil, nil
	}
	trace, event := m.InvocationTrace{}.TableName(), m.CapabilityEventPublication{}.TableName()
	q := registered(tx.Table(trace+" AS tr"), "tr").
		Select("tr.id AS trace_key, ep.id AS event_key, tr.tenant_uuid, tr.trace_id, tr.capability_id, ep.delivery_receipt, ep.payload, tr.request_payload, tr.response_payload").
		Joins("JOIN "+event+" AS ep ON ep.uuid=tr.event_publication_id AND ep.tenant_uuid=tr.tenant_uuid AND ep.trace_id=tr.trace_id").
		Where("tr.id IN ? AND ep.id <= ?", keys, progress.Window.Highwater.Events).
		Where("tr.uuid <> ? AND ep.uuid <> ?", uuid.Nil, uuid.Nil).
		Where("tr.deleted_at IS NULL AND ep.deleted_at IS NULL AND tr.record_class=? AND ep.record_class=?", m.InvocationAuditClass, m.InvocationNotificationClass).
		Where("tr.status='completed' AND tr.completed_at < ? AND ep.terminal_at >= tr.completed_at", c.Success).
		Where("tr.plugin_id='corex.platform' AND tr.protocol_used='core_internal' AND tr.capability_id IN ?", []string{queueRead, baselineRead, identityRead}).
		Where("NOT tr.fallback_used AND NOT tr.event_published AND COALESCE(tr.fallback_reason,'')='' AND COALESCE(tr.error_summary,'')='' AND COALESCE(tr.idempotency_key,'')=''").
		Where("ep.status='unrouted' AND ep.topic='_topic.integration.gateway.invocation.succeeded' AND ep.attempts=1 AND COALESCE(ep.last_error,'')=''").
		Where("ep.terminal_at=ep.publish_time AND ep.terminal_at >= ? AND ep.terminal_at < ?", c.Failure, c.Success).
		Where("NOT EXISTS (SELECT 1 FROM " + trace + " AS other WHERE other.event_publication_id=ep.uuid LIMIT 1 OFFSET 1)")
	if apply {
		// 锁住内连接的两端，任意一端在用时整组跳过。
		q = q.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})
	}
	var rows []unroutedResult
	if err := q.Order("tr.id").Limit(c.Limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == c.Limit {
		progress.Next.Traces = rows[len(rows)-1].TraceKey
	}
	verified := make(map[int64]unroutedResult, len(rows))
	for _, row := range rows {
		if row.verified() {
			verified[row.TraceKey] = row
		}
	}
	return verified, nil
}

// 两端已锁定。删除后再次检查所有引用（含软删除和跨租户），任何偏差均回滚。
func deleteUnrouted(tx *gorm.DB, pairs []unroutedResult) error {
	traces, events := make([][]any, 0, len(pairs)), make([][]any, 0, len(pairs))
	for _, p := range pairs {
		traces = append(traces, []any{p.TenantUUID, p.TraceKey})
		events = append(events, []any{p.TenantUUID, p.EventKey})
	}
	n := int64(len(pairs))
	del := tx.Unscoped().Where("(tenant_uuid,id) IN ?", traces).Delete(&m.InvocationTrace{})
	if del.Error != nil {
		return del.Error
	}
	if del.RowsAffected != n {
		return errors.New("retention_trace_changed")
	}
	del = tx.Unscoped().Where("(tenant_uuid,id) IN ?", events).
		Where("NOT EXISTS (SELECT 1 FROM " + m.InvocationTrace{}.TableName() + " AS ref WHERE ref.event_publication_id=" + m.CapabilityEventPublication{}.TableName() + ".uuid)").
		Delete(&m.CapabilityEventPublication{})
	if del.Error != nil {
		return del.Error
	}
	if del.RowsAffected != n {
		return errors.New("retention_publication_changed")
	}
	return nil
}
