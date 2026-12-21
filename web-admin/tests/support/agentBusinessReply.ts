// Same public task/response shape as a Core business reply. No tenant data.
export function businessMeta(status = "blocked", reason = "routing.unavailable") {
  const goal = "goal_01";
  const outcome = status === "clarify" ? "needs_input" : "blocked";
  const task = {
    task_id: goal, node_kind: "business_routing", node_ref: goal,
    status: status === "no_match" ? "skipped" : status === "clarify" ? "awaiting_params" : "failed",
    reason_code: reason, result: { goal, status, reason, version: 1 },
  };
  return {
    run_id: "run_synthetic_business_decision",
    outcome,
    response_plan: { reason: "routing." + outcome },
    run_state: { tasks: [
      { task_id: "response_planner", node_kind: "llm", node_ref: "response_planner", status: "completed" },
      task,
    ] },
    response_envelope: {
      schema: "powerx.agent.response/v4", kind: "analysis", outcome: "needs_action",
      presentation: {
        reported: [{
          key: "verified_" + goal, kind: "quantity", value: "0", unit: "项",
          label: "目标 1 · 当前无法执行此操作", scope: "已核验完成",
          source: { quote: "已核验完成 0 项", literal: "0", pointer: "/verified_" + goal },
        }],
        computed: [], conflicts: [], hypotheses: [], actions: [],
        gaps: ["部分业务目标尚未完成，请查看各项目标的状态"],
      },
    },
  };
}
