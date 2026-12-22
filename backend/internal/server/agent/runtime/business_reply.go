package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	aschema "github.com/ArtisanCloud/PowerX/internal/server/agent/schemas"
	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	"github.com/ArtisanCloud/PowerX/internal/service/agent_run"
	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/evidence"
	contract "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	flowschema "github.com/ArtisanCloud/PowerX/pkg/corex/flow/schemas"
	"github.com/ArtisanCloud/PowerX/pkg/utils"
	"github.com/google/uuid"
)

// The private type distinguishes a planner reply from plugin JSON.
type businessReplyView contract.BusinessReply

// BusinessGuidance keeps the visible text in the verified report only.
type BusinessGuidance struct {
	contract.BusinessReplyItem
	Text string
}

func businessGuidance(state routing.Projection) BusinessGuidance {
	item := func(kind, next, text string) BusinessGuidance {
		return BusinessGuidance{BusinessReplyItem: contract.BusinessReplyItem{Goal: state.Goal, Kind: kind, Next: next}, Text: text}
	}
	switch state.Status + "/" + state.Reason {
	case "completed/routing.receipt_verified":
		return item("result", "none", state.Value)
	case "completed/routing.empty_result":
		return item("empty", "adjustFilters", "没有找到符合这些条件的记录。你可以换个条件再查。")
	case "blocked/routing.unavailable":
		return item("unavailable", "review", "这次请求没有执行，我还无法确认结果。你可以先到对应的业务页面查看。")
	case "no_match/routing.no_candidate":
		return item("unsupported", "rephrase", "我暂时处理不了这个请求。你可以换个说法，或者试试其他智能体。")
	case "blocked/routing.object_denied":
		return item("noVisibleRecord", "checkInput", "我没法确认这条记录，请核对一下查询条件。")
	case "clarify/routing.spu_code_required":
		return item("spuCodeRequired", "provideInput", "请提供完整的 SPU 编码，我再帮你查商品状态。")
	case "clarify/routing.missing_input":
		return item("missingInput", "provideInput", "请补充所需信息，比如要查询的记录编号。")
	case "clarify/routing.ambiguous":
		return item("ambiguous", "clarify", "你想先处理哪件事？请说一下具体对象和要做的操作。")
	case "blocked/routing.invalid_input":
		return item("invalidInput", "checkInput", "我还没能处理这个请求。请核对一下提供的信息是否完整、格式是否正确。")
	case "awaiting_confirmation/routing.confirmation_required":
		return item("confirm", "confirm", "这项操作还没执行。请先核对操作内容，再通过确认入口决定是否继续。")
	case "awaiting_approval/routing.approval_required":
		return item("approval", "wait", "这项操作正在等待独立审批，暂时不用重复提交。")
	case "denied/routing.approval_invalid", "denied/routing.approval_unavailable":
		return item("approvalBlocked", "reviewApproval", "这项操作需要有效的审批，当前没有执行。请先核对审批状态。")
	case "denied/routing.confirmation_rejected":
		return item("cancelled", "none", "已取消这项操作，没有执行。")
	case "denied/routing.expired":
		return item("expired", "restart", "这个请求已过期，没有执行。需要的话，请重新发起。")
	case "denied/routing.revoked", "blocked/routing.revoked":
		return item("accessChanged", "checkAccess", "当前无法通过授权检查，这项操作没有执行。请确认你仍可使用这项功能。")
	case "denied/routing.user_required":
		return item("userRequired", "signIn", "这项操作需要由你本人确认或提交审批。请登录后再操作。")
	case "denied/routing.object_changed":
		return item("objectChanged", "review", "我没能再次核实这条记录，已经停止操作。请核对最新信息后再决定是否继续。")
	case "waiting/routing.prerequisite_pending", "ready/routing.selected", "ready/routing.confirmed":
		return item("waiting", "wait", "这一步要等前面的事项处理完才能继续。")
	case "skipped/routing.condition_false":
		return item("skipped", "none", "执行条件没有满足，已跳过这一步。")
	case "skipped/routing.operation_exists":
		return item("duplicate", "checkReceipt", "相同的操作已经提交过了。请先查看原来的回执，不要重复提交。")
	case "unknown/routing.reconciliation_required":
		return item("unknown", "checkReceipt", "我还无法确认这项操作是否完成。请先核对执行记录，不要重复提交。")
	case "executing/routing.invocation_started":
		return item("busy", "wait", "这项操作还在处理中，暂时不用重复提交。")
	case "blocked/routing.resolver_invalid", "blocked/routing.resolver_timeout", "blocked/routing.resolver_budget",
		"blocked/routing.invalid_selection", "blocked/routing.decision_invalid", "blocked/routing.unknown_choice", "blocked/routing.policy_invalid":
		return item("precheckFailed", "review", "我没能完成执行前的检查，当前无法执行此操作。")
	case "blocked/routing.resolver_denied", "blocked/routing.unknown_action":
		return item("blocked", "none", "当前无法执行此操作，这次没有提交。")
	default:
		// Unknown status/reason pairs must not imply success, absence,
		// permission failure or a safe retry.
		return BusinessGuidance{}
	}
}

// PlanBusiness describes only verified outcomes. Partial replies preserve
// every independent goal, including any outstanding receipt checks.
func (p *ResponsePlanner) PlanBusiness(run routing.Run, states []routing.Projection) (ResponsePlan, string, []BusinessGuidance) {
	plan := ResponsePlan{RunID: run.ID.String(), ResponsePlanID: run.Revision.String(),
		ResponseMode: ResponseModeSkillExecution, ResponseIntents: []ResponseIntent{ResponseIntentSkillExecution},
		AnswerRequirements: []string{"verified_goal_outcomes"}}
	items := make([]BusinessGuidance, len(states))
	codes := make([]contract.BusinessReplyItem, len(states))
	for i, state := range states {
		items[i] = businessGuidance(state)
		codes[i] = items[i].BusinessReplyItem
	}
	outcome, needsInput := contract.BusinessOutcome(codes)
	plan.NeedsClarification = needsInput
	switch outcome {
	case "needs_input":
		plan.ResponseMode = ResponseModeClarifyParams
	case "blocked":
		plan.ResponseMode = ResponseModeErrorExplain
	}
	plan.Reason = "routing." + outcome
	return plan, outcome, items
}

func businessReply(ctx context.Context, run routing.Run, states []routing.Projection) (*aschema.ExecutionResult, error) {
	if len(states) == 0 || len(states) > 32 {
		return nil, routing.ErrDependency
	}
	plan, outcome, items := NewResponsePlanner().PlanBusiness(run, states)
	draft := evidence.Draft{Schema: evidence.DraftSchema, Kind: "analysis", Data: []evidence.DraftDatum{},
		Calculations: []evidence.Calculation{}, Hypotheses: []string{}, Gaps: []string{}, Actions: []string{}}
	payload := map[string]any{}
	var sources []string
	var lines []string
	view := businessReplyView{Schema: contract.BusinessReplySchema, Outcome: outcome}
	for i, state := range states {
		item := items[i]
		if state.Goal != fmt.Sprintf("goal_%02d", i+1) || strings.TrimSpace(item.Text) == "" ||
			(state.Status == "completed") != (state.Value != "") {
			return nil, routing.ErrDependency
		}
		line := item.Text
		if len(states) > 1 {
			line = fmt.Sprintf("%d. %s", i+1, line)
		}
		lines = append(lines, line)
		view.Items = append(view.Items, item.BusinessReplyItem)
		// The quantity counts verified goals, never records. Bind the
		// guidance and public text to the same evidence source digest.
		literal := "0"
		if state.Status == "completed" {
			literal = "1"
		}
		text := "已核验完成 " + literal + " 项"
		key := "verified_" + state.Goal
		payload[key] = text + "\n" + item.Kind + "\n" + item.Next + "\n" + item.Text
		sources = append(sources, "/"+key)
		draft.Data = append(draft.Data, evidence.DraftDatum{Key: key, Label: item.Text, Unit: "项", Scope: "已核验完成", Kind: "quantity",
			Source: evidence.Source{Pointer: "/" + key, Quote: text, Literal: literal}})
	}
	if outcome != "completed" {
		draft.Gaps = append(draft.Gaps, "部分业务目标尚未完成，请查看各项目标的状态")
	}
	envelope, err := evidence.Compile(ctx, draft, payload, sources, run.Tenant.String(), run.Revision.String(), run.ID.String())
	if err != nil {
		return nil, err
	}
	if err := evidence.Verify(ctx, envelope); err != nil {
		return nil, err
	}
	view.SourceDigest, _ = envelope["source_digest"].(string)
	raw, err := json.Marshal(view)
	if err != nil {
		return nil, err
	}
	if _, err := contract.DecodeBusinessReply(raw); err != nil {
		return nil, err
	}
	return &aschema.ExecutionResult{Success: true, StepID: routeReplyID,
		Data: flowschema.Result{"content": strings.Join(lines, "\n"), "response_envelope": envelope, "business_reply": view, "routing": states},
		Metadata: flowschema.Result{"outcome": outcome, "task_id": routeReplyID, "durable_response_verified": true,
			"response_plan": plan.ToDebugEvent(), "routing": states}}, nil
}

// Worker artifacts are decoded into maps, losing the planner's Go types.
// Rebuild the public view from the checksum-checked projections and verify
// both the report and the companion before copying them into session history.
// No selector, provider, approval or business operation is run on this path.
func restoreBusinessReply(ctx context.Context, snapshot agent_run.Snapshot, out *aschema.ExecutionResult, report map[string]any) (json.RawMessage, string, error) {
	tenant, err := uuid.Parse(snapshot.TenantUUID)
	if err != nil || out.Metadata["task_id"] != routeReplyID || out.Metadata["durable_response_verified"] != true {
		return nil, "", routing.ErrDependency
	}
	id, err := uuid.Parse(snapshot.RunID)
	if err != nil {
		return nil, "", routing.ErrDependency
	}
	var states []routing.Projection
	raw, err := json.Marshal(out.Data["routing"])
	if err != nil || utils.DecodeStrictJSON(raw, &states) != nil {
		return nil, "", routing.ErrDependency
	}
	run := routing.Run{Scope: routing.Scope{Tenant: tenant}, ID: id, Revision: businessRevision(id)}
	verified, err := businessReply(evidence.WithLedger(ctx), run, states)
	if err != nil || !reflect.DeepEqual(verified.Data["response_envelope"], report) ||
		verified.Metadata["outcome"] != out.Metadata["outcome"] || verified.Data["content"] != out.Data["content"] {
		return nil, "", routing.ErrDependency
	}
	raw, err = json.Marshal(out.Data["business_reply"])
	if err != nil {
		return nil, "", err
	}
	view, err := contract.DecodeBusinessReply(raw)
	if err != nil || !reflect.DeepEqual(businessReplyView(view), verified.Data["business_reply"]) {
		return nil, "", routing.ErrDependency
	}
	return raw, verified.Data["content"].(string), nil
}
