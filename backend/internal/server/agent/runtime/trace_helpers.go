package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	agentschema "github.com/ArtisanCloud/PowerX/internal/server/agent/schemas"
	agenttrace "github.com/ArtisanCloud/PowerX/internal/service/agent_trace"
	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/evidence"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"github.com/google/uuid"
)

type traceRuntime struct {
	logger    agenttrace.AgentTraceLogger
	meta      agenttrace.AgentRunMeta
	startedAt time.Time
	seq       int
	starts    map[string]time.Time
	nodeSeq   map[string]int
}

func (e *Engine) newTraceRuntime(ctx context.Context, msg string, reqCfg *dto.ChatConfig, explicitFlow, transport string) (*traceRuntime, error) {
	logger := e.mgr.AgentTraceLogger()
	if logger == nil {
		return nil, nil
	}
	traceID := strings.TrimSpace(reqctx.GetTraceID(ctx))
	if traceID == "" {
		traceID = fmt.Sprintf("trace_%d", time.Now().UnixNano())
	}
	// RunStateSink 位于 Engine 外层。调用方必须先在 context 中声明本轮
	// run_id，确保 SSE、历史消息和落盘 Trace 使用同一个不可变运行标识。
	runID := firstTraceString(traceContextValue(ctx, "run_id"), traceContextValue(ctx, "runId"))
	if runID == "" {
		runID = fmt.Sprintf("run_%d", time.Now().UnixNano())
	}
	sessionID := firstTraceString(
		traceContextValue(ctx, "session_id"),
		traceContextValue(ctx, "sessionId"),
		traceValue(reqCfg, "session_id"),
		traceValue(reqCfg, "sessionId"),
	)
	messageID := firstTraceString(
		traceContextValue(ctx, "message_id"),
		traceContextValue(ctx, "messageId"),
		traceValue(reqCfg, "message_id"),
		traceValue(reqCfg, "messageId"),
	)
	agentID := firstTraceString(traceContextValue(ctx, "agent_id"), traceContextValue(ctx, "agentId"), traceValue(reqCfg, "agent_id"), traceValue(reqCfg, "agentId"), "system_default_agent")
	tenantUUID := strings.TrimSpace(reqctx.GetTenantUUID(ctx))
	if tenantUUID == "" {
		tenantUUID = firstTraceString(traceContextValue(ctx, "tenant_uuid"), traceContextValue(ctx, "tenantUuid"), traceValue(reqCfg, "tenant_uuid"), traceValue(reqCfg, "tenantUuid"))
	}
	meta := agenttrace.AgentRunMeta{
		TraceID:           traceID,
		RunID:             runID,
		TenantUUID:        tenantUUID,
		UserUUID:          strings.TrimSpace(reqctx.GetUserUUID(ctx)),
		AgentID:           agentID,
		SessionID:         sessionID,
		MessageID:         messageID,
		Channel:           firstTraceString(traceValue(reqCfg, "channel"), transport),
		UserMessageDigest: digestString(msg),
		Attributes: map[string]any{
			"explicit_flow":         strings.TrimSpace(explicitFlow),
			"transport":             transport,
			"env":                   strings.TrimSpace(reqctx.GetEnv(ctx)),
			"runtime_run_uuid":      contextString(ctx, "runtime_run_uuid"),
			"runtime_snapshot_uuid": contextString(ctx, "runtime_snapshot_uuid"),
		},
	}
	runCtx, err := logger.StartRun(ctx, meta)
	if err != nil {
		return nil, err
	}
	if runCtx != nil {
		meta = runCtx.Meta
	}
	return &traceRuntime{logger: logger, meta: meta, startedAt: time.Now().UTC(), starts: map[string]time.Time{}, nodeSeq: map[string]int{}}, nil
}

func (tr *traceRuntime) appendRunStateEvent(ctx context.Context, event string, payload any) {
	if tr == nil || tr.logger == nil {
		return
	}
	_ = tr.logger.AppendRunStateEvent(ctx, tr.meta, event, payload)
}

func (tr *traceRuntime) withPlan(planID string) {
	if tr == nil {
		return
	}
	tr.meta.PlanID = strings.TrimSpace(planID)
}

func (tr *traceRuntime) withRuntimeRevision(revisionUUID uuid.UUID) {
	if tr == nil || revisionUUID == uuid.Nil {
		return
	}
	if tr.meta.Attributes == nil {
		tr.meta.Attributes = map[string]any{}
	}
	tr.meta.Attributes["runtime_plan_revision_uuid"] = revisionUUID.String()
}

func (tr *traceRuntime) applyExecutionMeta(mt agentschema.ExecutionMeta) agentschema.ExecutionMeta {
	if tr == nil {
		return mt
	}
	if mt.TraceID == "" {
		mt.TraceID = tr.meta.TraceID
	}
	if mt.Metadata == nil {
		mt.Metadata = map[string]any{}
	}
	mt.Metadata["trace_id"] = tr.meta.TraceID
	mt.Metadata["run_id"] = tr.meta.RunID
	mt.Metadata["tenant_uuid"] = tr.meta.TenantUUID
	mt.Metadata["user_uuid"] = tr.meta.UserUUID
	mt.Metadata["agent_id"] = tr.meta.AgentID
	mt.Metadata["session_id"] = tr.meta.SessionID
	mt.Metadata["message_id"] = tr.meta.MessageID
	mt.Metadata["plan_id"] = tr.meta.PlanID
	mt.Metadata["channel"] = tr.meta.Channel
	return mt
}

func (tr *traceRuntime) startNode(ctx context.Context, kind, ref string, attrs map[string]any) string {
	if tr == nil || tr.logger == nil {
		return ""
	}
	tr.seq++
	nodeID := firstTraceString(traceAttrString(attrs, "node_id"), fmt.Sprintf("%03d_%s", tr.seq, kind))
	now := time.Now().UTC()
	tr.starts[nodeID] = now
	tr.nodeSeq[nodeID] = tr.seq
	node := agenttrace.AgentTraceNode{
		AgentRunMeta: tr.meta,
		NodeID:       nodeID,
		NodeSeq:      tr.seq,
		NodeKind:     kind,
		NodeRef:      strings.TrimSpace(ref),
		InputSummary: cloneMap(attrs),
		Attributes:   cloneMap(attrs),
		StartedAt:    now,
	}
	node.ContextRef = traceAttrString(attrs, "context_ref_id")
	node.SkillID = traceAttrString(attrs, "skill_id")
	node.PluginID = traceAttrString(attrs, "plugin_id")
	node.CapabilityID = traceAttrString(attrs, "capability_id")
	node.ExecutorPath = traceAttrString(attrs, "executor_path")
	_ = tr.logger.StartNode(ctx, node)
	return nodeID
}

func (tr *traceRuntime) endNode(ctx context.Context, nodeID, kind, ref string, out map[string]any) {
	if tr == nil || tr.logger == nil || nodeID == "" {
		return
	}
	now := time.Now().UTC()
	_ = tr.logger.EndNode(ctx, agenttrace.AgentTraceNodeResult{
		AgentRunMeta:  tr.meta,
		NodeID:        nodeID,
		NodeSeq:       tr.nodeSeqFor(nodeID),
		NodeKind:      kind,
		NodeRef:       strings.TrimSpace(ref),
		OutputDigest:  digestAny(out),
		OutputSummary: cloneMap(out),
		StartedAt:     tr.starts[nodeID],
		EndedAt:       now,
	})
}

func (tr *traceRuntime) failNode(ctx context.Context, nodeID, kind, ref string, err error) {
	if tr == nil || tr.logger == nil || nodeID == "" {
		return
	}
	now := time.Now().UTC()
	summary := ""
	if err != nil {
		summary = err.Error()
	}
	code, stage := "AGENT_RUNTIME_NODE_FAILED", ""
	if failure, ok := evidence.FailureDetails(err); ok {
		code, stage = failure.Code, failure.Stage
	}
	_ = tr.logger.FailNode(ctx, agenttrace.AgentTraceNodeFailure{
		AgentTraceNodeResult: agenttrace.AgentTraceNodeResult{
			AgentRunMeta:  tr.meta,
			NodeID:        nodeID,
			NodeSeq:       tr.nodeSeqFor(nodeID),
			NodeKind:      kind,
			NodeRef:       strings.TrimSpace(ref),
			StartedAt:     tr.starts[nodeID],
			EndedAt:       now,
			OutputSummary: map[string]any{"failure_stage": stage},
		},
		ErrorCode:    code,
		ErrorSummary: summary,
	})
}

func (tr *traceRuntime) nodeSeqFor(nodeID string) int {
	if tr == nil || strings.TrimSpace(nodeID) == "" {
		return 0
	}
	if seq, ok := tr.nodeSeq[nodeID]; ok && seq > 0 {
		return seq
	}
	return tr.seq
}

func (tr *traceRuntime) complete(ctx context.Context, status string, finalText string, runErr error) {
	if tr == nil || tr.logger == nil {
		return
	}
	if status == "" {
		status = agenttrace.RunStatusCompleted
	}
	result := agenttrace.AgentRunResult{
		AgentRunMeta:        tr.meta,
		Status:              status,
		FinalResponseDigest: digestString(finalText),
		StartedAt:           tr.startedAt,
		EndedAt:             time.Now().UTC(),
	}
	if strings.HasPrefix(tr.meta.PlanID, routePlanPrefix) {
		// AgentRunResult has its own serialized attributes. Only project
		// these fields, never the original request or a provider error.
		result.Attributes = map[string]any{
			"outcome":                    tr.meta.Attributes["outcome"],
			"runtime_plan_revision_uuid": tr.meta.Attributes["runtime_plan_revision_uuid"],
		}
	}
	if runErr != nil {
		result.ErrorCode = "AGENT_RUNTIME_FAILED"
		result.ErrorSummary = runErr.Error()
		if strings.HasPrefix(tr.meta.PlanID, routePlanPrefix) {
			result.ErrorSummary = "routing.failed"
		}
	}
	_ = tr.logger.CompleteRun(ctx, result)
}

func traceMetaMap(tr *traceRuntime) map[string]any {
	if tr == nil {
		return nil
	}
	return map[string]any{
		"tenant_uuid": tr.meta.TenantUUID,
		"trace_id":    tr.meta.TraceID,
		"run_id":      tr.meta.RunID,
		"session_id":  tr.meta.SessionID,
		"message_id":  tr.meta.MessageID,
		"plan_id":     tr.meta.PlanID,
	}
}

func mergeTraceMetadata(dst map[string]any, tr *traceRuntime) map[string]any {
	if dst == nil {
		dst = map[string]any{}
	}
	for k, v := range traceMetaMap(tr) {
		dst[k] = v
	}
	return dst
}

func traceValue(cfg *dto.ChatConfig, key string) string {
	if cfg == nil {
		return ""
	}
	raw, _ := json.Marshal(cfg)
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(m[key]))
}

func traceContextValue(ctx context.Context, key string) string {
	if ctx == nil || strings.TrimSpace(key) == "" {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(ctx.Value(key)))
}

func firstTraceString(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" && strings.TrimSpace(v) != "<nil>" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func traceAttrString(attrs map[string]any, key string) string {
	if attrs == nil {
		return ""
	}
	return firstTraceString(fmt.Sprint(attrs[key]))
}

func digestString(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(v))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func digestAny(v any) string {
	if v == nil {
		return ""
	}
	data, err := json.Marshal(v)
	if err != nil {
		return digestString(fmt.Sprint(v))
	}
	return digestString(string(data))
}

func cloneMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		if strings.TrimSpace(k) == "" {
			continue
		}
		out[k] = v
	}
	return out
}
