package runtime

import (
	"context"
	"encoding/json"
	"testing"

	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	"github.com/ArtisanCloud/PowerX/internal/service/agent_run"
	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/evidence"
	contract "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestBusinessReplyGuidance(t *testing.T) {
	run := routing.Run{Scope: routing.Scope{Tenant: uuid.New()}, ID: uuid.New(), Revision: uuid.New()}
	for _, tc := range []struct{ status, reason, kind, next, outcome string }{
		{"completed", "receipt_verified", "result", "none", "completed"},
		{"completed", "empty_result", "empty", "adjustFilters", "completed"},
		{"blocked", "unavailable", "unavailable", "review", "blocked"},
		{"no_match", "no_candidate", "unsupported", "rephrase", "blocked"},
		{"blocked", "object_denied", "noVisibleRecord", "checkInput", "blocked"},
		{"clarify", "spu_code_required", "spuCodeRequired", "provideInput", "needs_input"},
		{"clarify", "missing_input", "missingInput", "provideInput", "needs_input"},
		{"clarify", "ambiguous", "ambiguous", "clarify", "needs_input"},
		{"clarify", "requirement_revision", "ambiguous", "clarify", "needs_input"},
		{"skipped", "requirement_revised", "skipped", "none", "blocked"},
		{"blocked", "invalid_input", "invalidInput", "checkInput", "blocked"},
		{"awaiting_confirmation", "confirmation_required", "confirm", "confirm", "needs_input"},
		{"awaiting_approval", "approval_required", "approval", "wait", "awaiting_approval"},
		{"denied", "approval_invalid", "approvalBlocked", "reviewApproval", "blocked"},
		{"denied", "confirmation_rejected", "cancelled", "none", "blocked"},
		{"denied", "expired", "expired", "restart", "blocked"},
		{"denied", "revoked", "accessChanged", "checkAccess", "blocked"},
		{"denied", "user_required", "userRequired", "signIn", "blocked"},
		{"denied", "object_changed", "objectChanged", "review", "blocked"},
		{"waiting", "prerequisite_pending", "waiting", "wait", "blocked"},
		{"skipped", "condition_false", "skipped", "none", "blocked"},
		{"skipped", "operation_exists", "duplicate", "checkReceipt", "unknown"},
		{"unknown", "reconciliation_required", "unknown", "checkReceipt", "unknown"},
		{"executing", "invocation_started", "busy", "wait", "unknown"},
		{"blocked", "resolver_invalid", "precheckFailed", "review", "blocked"},
		{"blocked", "resolver_denied", "blocked", "none", "blocked"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			ctx := evidence.WithLedger(context.Background())
			p := routing.Projection{Goal: "goal_01", Status: tc.status, Reason: "routing." + tc.reason}
			if p.Status == "completed" {
				p.Value = "已核验的公开值"
			}
			result, err := businessReply(ctx, run, []routing.Projection{p})
			require.NoError(t, err)
			require.NoError(t, evidence.Verify(ctx, result.Data["response_envelope"]))
			message := result.Data["content"].(string)
			for _, private := range []string{"已核验完成", "目标 1", "routing.", "管理员"} {
				require.NotContains(t, message, private)
			}
			if tc.kind == "empty" {
				require.Contains(t, message, "没有找到符合")
			} else {
				require.NotContains(t, message, "没有找到符合")
			}
			if tc.kind == "unavailable" {
				require.NotContains(t, message, "权限")
			}
			view := result.Data["business_reply"].(businessReplyView)
			require.Equal(t, tc.outcome, view.Outcome)
			require.Equal(t, []contract.BusinessReplyItem{{Goal: "goal_01", Kind: tc.kind, Next: tc.next}}, view.Items)
			final := map[string]any{"data": result.Data, "metadata": result.Metadata, "success": tc.outcome == "completed"}
			meta := extractAssistantTraceMeta(final)
			require.Equal(t, view, meta["business_reply"])
			require.Equal(t, message, extractAssistantText(final))
			var forged map[string]any
			raw, err := json.Marshal(final)
			require.NoError(t, err)
			require.NoError(t, json.Unmarshal(raw, &forged))
			require.NotContains(t, extractAssistantTraceMeta(forged), "business_reply")
		})
	}
}

func TestBusinessReplyPartialAndIntegrity(t *testing.T) {
	ctx := evidence.WithLedger(context.Background())
	id := uuid.New()
	run := routing.Run{Scope: routing.Scope{Tenant: uuid.New()}, ID: id, Revision: businessRevision(id)}
	scope := agent_run.Snapshot{TenantUUID: run.Tenant.String(), RunID: id.String()}
	states := []routing.Projection{
		{Goal: "goal_01", Status: "completed", Reason: "routing.receipt_verified", Value: "草稿"},
		{Goal: "goal_02", Status: "clarify", Reason: "routing.spu_code_required"},
		{Goal: "goal_03", Status: "unknown", Reason: "routing.reconciliation_required"},
	}
	out, err := businessReply(ctx, run, states)
	require.NoError(t, err)
	require.Equal(t, "partial", out.Metadata["outcome"])
	report := out.Data["response_envelope"].(map[string]any)
	raw, content, err := restoreBusinessReply(ctx, scope, out, report)
	require.NoError(t, err)
	require.NotEmpty(t, raw)
	require.Contains(t, content, "1. 草稿")
	require.Contains(t, content, "2. 请提供完整的 SPU 编码")
	require.Contains(t, content, "3. 我还无法确认")
	require.Contains(t, content, "不要重复提交")
	bad := scope
	bad.TenantUUID = uuid.NewString()
	_, _, err = restoreBusinessReply(ctx, bad, out, report)
	require.Error(t, err)
	for key, replacement := range map[string]any{
		"content": "invented", "routing": states[:1], "business_reply": map[string]any{"schema": "other"},
	} {
		original := out.Data[key]
		out.Data[key] = replacement
		_, _, err = restoreBusinessReply(ctx, scope, out, report)
		require.Error(t, err)
		out.Data[key] = original
	}
	for _, wrong := range []routing.Projection{
		{Goal: "goal_01", Status: "completed", Reason: "routing.receipt_verified"},
		{Goal: "goal_01", Status: "completed", Reason: "routing.unavailable", Value: "invented"},
		{Goal: "goal_01", Status: "blocked", Reason: "routing.object_denied", Value: "private"},
		{Goal: "goal_01", Status: "blocked", Reason: "routing.unknown"},
		{Goal: "goal_02", Status: "blocked", Reason: "routing.unavailable"},
	} {
		_, err := businessReply(ctx, run, []routing.Projection{wrong})
		require.Error(t, err)
	}
}
