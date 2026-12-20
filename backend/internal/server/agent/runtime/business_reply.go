package runtime

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	aschema "github.com/ArtisanCloud/PowerX/internal/server/agent/schemas"
	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/evidence"
	flowschema "github.com/ArtisanCloud/PowerX/pkg/corex/flow/schemas"
)

// PlanBusiness deliberately uses verified outcomes, not natural language
// classification, to describe the result or request the next user action.
func (p *ResponsePlanner) PlanBusiness(run routing.Run, states []routing.Projection) (ResponsePlan, string, []string) {
	plan := ResponsePlan{RunID: run.ID.String(), ResponsePlanID: run.Revision.String(),
		ResponseMode: ResponseModeSkillExecution, ResponseIntents: []ResponseIntent{ResponseIntentSkillExecution},
		AnswerRequirements: []string{"verified_goal_outcomes"}}
	labels := make([]string, len(states))
	finished, skipped := 0, 0
	uncertain := false
	for i, state := range states {
		switch state.Status {
		case "completed":
			labels[i] = state.Value
			finished++
		case "skipped":
			labels[i] = "条件未满足，已跳过"
			if state.Reason == "routing.operation_exists" {
				labels[i] = "已存在相同操作，请查看原回执"
				uncertain = true
			} else if state.Reason == "routing.condition_false" {
				skipped++
			}
		case "awaiting_confirmation":
			labels[i], plan.NeedsClarification = "等待用户确认", true
		case "awaiting_approval":
			labels[i] = "等待独立审批"
		case "clarify":
			labels[i], plan.NeedsClarification = "请明确要办理的事项", true
			if state.Reason == "routing.spu_code_required" {
				labels[i] = "请提供完整的 SPU 编码"
			} else if state.Reason == "routing.missing_input" {
				labels[i] = "请补充所需信息"
			}
		case "unknown", "executing":
			labels[i], uncertain = "执行结果待核对，请勿重复提交", true
		case "ready", "waiting":
			labels[i] = "等待前置目标完成"
		case "no_match":
			labels[i] = "没有匹配的业务事项"
		case "denied":
			labels[i] = "操作已被拒绝"
		default:
			labels[i] = "当前无法执行此操作"
		}
	}
	outcome := "blocked"
	switch {
	case finished > 0 && finished+skipped == len(states):
		outcome = "completed"
	case finished > 0:
		outcome = "partial"
	case uncertain:
		outcome = "unknown"
	case plan.NeedsClarification:
		outcome = "needs_input"
		plan.ResponseMode = ResponseModeClarifyParams
	default:
		plan.ResponseMode = ResponseModeErrorExplain
		for _, state := range states {
			if state.Status == "awaiting_approval" {
				outcome = "awaiting_approval"
			}
		}
	}
	plan.Reason = "routing." + outcome
	return plan, outcome, labels
}

func businessReply(ctx context.Context, run routing.Run, states []routing.Projection) (*aschema.ExecutionResult, error) {
	if len(states) == 0 {
		return nil, routing.ErrDependency
	}
	plan, outcome, labels := NewResponsePlanner().PlanBusiness(run, states)
	draft := evidence.Draft{Schema: evidence.DraftSchema, Kind: "analysis", Data: []evidence.DraftDatum{},
		Calculations: []evidence.Calculation{}, Hypotheses: []string{}, Gaps: []string{}, Actions: []string{}}
	payload := map[string]any{}
	var sources []string
	var lines []string
	for i, state := range states {
		count := 0
		if state.Status == "completed" {
			count++
		}
		label := fmt.Sprintf("目标 %d · %s", i+1, labels[i])
		lines = append(lines, label)
		// Report the number of verified completions for each goal. No raw
		// provider payload is inserted in the response or evidence ledger.
		literal := strconv.Itoa(count)
		text := "已核验完成 " + literal + " 项"
		key := "verified_" + state.Goal
		payload[key] = text
		sources = append(sources, "/"+key)
		draft.Data = append(draft.Data, evidence.DraftDatum{Key: key, Label: label, Unit: "项", Scope: "已核验完成", Kind: "quantity",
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
	return &aschema.ExecutionResult{Success: true, StepID: routeReplyID,
		Data: flowschema.Result{"content": strings.Join(lines, "\n"), "response_envelope": envelope, "routing": states},
		Metadata: flowschema.Result{"outcome": outcome, "task_id": routeReplyID, "durable_response_verified": true,
			"response_plan": plan.ToDebugEvent(), "routing": states}}, nil
}
