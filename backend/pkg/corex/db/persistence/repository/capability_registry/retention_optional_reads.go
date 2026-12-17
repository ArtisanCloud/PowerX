package capability_registry

import (
	"encoding/json"
	"errors"

	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 仅在本次事务中证明一对调用与通知可以一起过期。无人订阅不等于投递成功。
type optionalReadPair struct {
	TraceKey, EventKey                                 int64
	TenantUUID, TraceID, CapabilityID, DeliveryReceipt string
	RequestPayload, ResponsePayload, Payload           []byte
}

func (p optionalReadPair) verified() bool {
	receipt, err := uuid.Parse(p.DeliveryReceipt)
	if err != nil || receipt == uuid.Nil || receipt.String() != p.DeliveryReceipt || receipt.Version() != 4 || receipt.Variant() != uuid.RFC4122 {
		return false
	}
	var req, res, event map[string]any
	if json.Unmarshal(p.Payload, &event) != nil || json.Unmarshal(p.RequestPayload, &req) != nil || json.Unmarshal(p.ResponsePayload, &res) != nil {
		return false
	}
	_, hasError := event["error"]
	_, hasKey := event["idempotency_key"]
	if p.TraceID == "" || event["tenant_uuid"] != p.TenantUUID || event["trace_id"] != p.TraceID ||
		event["capability_id"] != p.CapabilityID || event["plugin_id"] != "corex.platform" ||
		event["protocol_used"] != "core_internal" || event["status"] != "completed" || event["fallback_used"] != false ||
		hasError || hasKey {
		return false
	}
	switch p.CapabilityID {
	case "com.corex.runtime.taskqueue.service_consume":
		body, _ := req["body"].(map[string]any)
		if body["operation"] != "dequeue" || body["contract_version"] != "taskqueue.v2" || body["tenant_key"] != p.TenantUUID || res["contract_version"] != "taskqueue.v2" {
			return false
		}
		// 旧审计会将空数组脱敏成带有精确长度的占位对象。
		switch messages := res["messages"].(type) {
		case []any:
			return len(messages) == 0
		case map[string]any:
			return len(messages) == 2 && messages["_omitted"] == "content" && messages["size"] == float64(0)
		}
	case "com.corex.iam.authorization_baseline.service_read":
		// 只认 Core 生成的无错误、无未知结果的完整查询摘要。拒绝项是查询结果。
		members, _ := req["member_count"].(float64)
		permissions, _ := req["permission_count"].(float64)
		allow, okA := res["allowed_count"].(float64)
		deny, okD := res["denied_count"].(float64)
		return req["operation"] == "read_member_baselines" && req["schema"] == "powerx.iam.authorization-baseline-query/v1" &&
			res["schema"] == "powerx.iam.authorization-baseline-result/v1" && res["tenant_uuid"] == p.TenantUUID &&
			res["detail_omitted"] == true && res["error_count"] == float64(0) && res["unknown_count"] == float64(0) &&
			members >= 1 && members <= 100 && permissions >= 1 && permissions <= 10 && members == float64(int(members)) && permissions == float64(int(permissions)) &&
			okA && okD && allow >= 0 && deny >= 0 && allow == float64(int(allow)) && deny == float64(int(deny)) &&
			allow+deny == members*permissions && res["item_count"] == allow+deny
	}
	return false
}

// expireOptionalReads 仅补充成功期限已到、异常期限未到的记录。
// 原来的异常路径仍负责其余 unrouted，独立通知永远不能走短期限。
func expireOptionalReads(tx *gorm.DB, c RetentionCutoffs, apply bool, keys []int64, progress *RetentionProgress, out *RetentionBatch) error {
	if len(keys) == 0 || !c.Failure.Before(c.Success) {
		return nil
	}
	room := c.Limit - int(max(out.Traces, out.Events))
	tr, ep := m.InvocationTrace{}.TableName(), m.CapabilityEventPublication{}.TableName()
	q := registered(tx.Table(tr+" AS tr"), "tr").
		Joins("JOIN "+ep+" AS ep ON ep.uuid=tr.event_publication_id AND ep.tenant_uuid=tr.tenant_uuid AND ep.trace_id=tr.trace_id").
		Where("tr.id IN ? AND tr.id<=? AND ep.id<=?", keys, progress.Next.Traces, progress.Window.Highwater.Events).
		Where("tr.deleted_at IS NULL AND tr.record_class=? AND tr.status='completed' AND tr.completed_at < ?", m.InvocationAuditClass, c.Success).
		Where("tr.plugin_id='corex.platform' AND tr.protocol_used='core_internal' AND tr.capability_id IN ?", []string{"com.corex.runtime.taskqueue.service_consume", "com.corex.iam.authorization_baseline.service_read"}).
		Where("tr.fallback_used=false AND tr.fallback_reason='' AND tr.event_published=false AND tr.error_summary='' AND tr.idempotency_key=''").
		Where("ep.deleted_at IS NULL AND ep.record_class=? AND ep.topic=? AND ep.status='unrouted'", m.InvocationNotificationClass, "_topic.integration.gateway.invocation.succeeded").
		Where("ep.attempts=1 AND ep.last_error='' AND ep.publish_time=ep.terminal_at AND ep.terminal_at>=? AND ep.terminal_at<?", c.Failure, c.Success).
		Where("NOT EXISTS (SELECT 1 FROM " + tr + " AS other WHERE other.event_publication_id=ep.uuid AND other.id<>tr.id)")
	if apply {
		q = q.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})
	}
	var rows []optionalReadPair
	if err := q.Select("tr.id AS trace_key,ep.id AS event_key,tr.tenant_uuid,tr.trace_id,tr.capability_id,ep.delivery_receipt,tr.request_payload,tr.response_payload,ep.payload").
		Order("tr.id").Limit(room + 1).Find(&rows).Error; err != nil {
		return err
	}
	// 共享本批上限。按已核验的主键推进，避免缺少证据的行堵住后续批次。
	if len(rows) > room {
		progress.Next.Traces = rows[room].TraceKey - 1
		rows = rows[:room]
	}
	// 将主键和租户成对绑定，避免每条记录都往返数据库；两表按同一批次提交。
	traceKeys, eventKeys := make([][]any, 0, len(rows)), make([][]any, 0, len(rows))
	for _, p := range rows {
		if p.verified() {
			traceKeys = append(traceKeys, []any{p.TraceKey, p.TenantUUID})
			eventKeys = append(eventKeys, []any{p.EventKey, p.TenantUUID})
		}
	}
	count := int64(len(traceKeys))
	if apply && count > 0 {
		result := tx.Unscoped().Where("(id,tenant_uuid) IN ?", traceKeys).Delete(&m.InvocationTrace{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != count {
			return errors.New("retention_trace_changed")
		}
		// 删除前再次检查其他引用。任何一条落空均回滚，不能遗留孤立通知。
		result = tx.Unscoped().Where("(id,tenant_uuid) IN ?", eventKeys).
			Where("NOT EXISTS (SELECT 1 FROM " + tr + " AS ref WHERE ref.event_publication_id=" + ep + ".uuid)").Delete(&m.CapabilityEventPublication{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != count {
			return errors.New("retention_publication_changed")
		}
	}
	out.Traces += count
	out.Events += count
	return nil
}
