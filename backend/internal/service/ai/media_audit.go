package ai

import (
	"context"
	"encoding/json"
	"time"

	auditsvc "github.com/ArtisanCloud/PowerX/pkg/corex/audit"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/ai"
	auditmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/audit"
	"gorm.io/datatypes"
)

func (s *MediaRuntime) SetAudit(audit auditsvc.Service) { s.audit = audit }
func (s *MediaRuntime) auditMedia(ctx context.Context, row *m.MediaTask, operation string) {
	if s.audit == nil || row == nil {
		return
	}
	meta, _ := json.Marshal(map[string]any{"task_uuid": row.UUID.String(), "trace_id": row.TraceID, "subject": row.Subject, "capability": row.Capability, "status": row.Status, "revision": row.Revision, "binding_uuid": row.BindingUUID, "config_digest": row.ConfigDigest, "protocol": row.ProtocolID, "trial": row.TrialKind, "error_code": row.ErrorCode, "upstream_status": row.ProviderStatus, "latency_ms": row.ProviderLatencyMS})
	outcome := "SUCCESS"
	if row.Status == "failed" {
		outcome = "FAILURE"
	}
	_ = s.audit.Emit(ctx, &auditmodel.AuditEvent{OccurredAt: time.Now().UTC(), TenantUUID: row.TenantUUID, Source: "ai.media", Operation: operation, ResourceType: "ai.media.task", ResourceID: row.UUID.String(), Outcome: outcome, Severity: "INFO", Meta: datatypes.JSON(meta)})
}
