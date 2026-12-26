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

export function plannedBusinessMeta(
  items: Array<[kind: string, next: string, label?: string]> = [["unavailable", "review"]],
  outcome = "blocked",
) {
  const meta = businessMeta();
  const digest = "sha256:" + "a".repeat(64);
  const statuses: Record<string, string> = {
    result: "completed", productList: "completed", empty: "completed", spuCodeRequired: "clarify",
    confirm: "awaiting_confirmation", approval: "awaiting_approval",
    unknown: "unknown", readUnverified: "unknown", productListUnverified: "unknown", duplicate: "skipped",
  };
  const reported = items.map(([kind, , label], index) => {
    const key = "verified_goal_" + String(index + 1).padStart(2, "0");
    const value = ["empty", "result"].includes(kind) ? "1" : "0";
    return {
      key, kind: "quantity", value, label: label ?? "说明", unit: "项", scope: "已核验完成",
      source: { quote: "已核验完成 " + value + " 项", literal: value, pointer: "/" + key },
    };
  });
  return {
    ...meta, outcome, response_plan: { reason: "routing." + outcome },
    run_state: items.length === 1 && items[0]?.[0] === "unavailable" ? meta.run_state : {
      status: "completed", ended: true, tasks: [
        ...items.map(([kind], index) => ({
          task_id: "goal_" + String(index + 1).padStart(2, "0"),
          status: "completed", reason_code: "routing.goal." + (statuses[kind] ?? "blocked"),
        })),
        { task_id: "routing_reply", status: "completed", reason_code: "routing.reply." + outcome },
      ],
    },
    business_reply: {
      schema: "powerx.business-reply/v1", source_digest: digest, outcome,
      items: items.map(([kind, next], index) => ({
        goal: "goal_" + String(index + 1).padStart(2, "0"), kind, next,
      })),
    },
    response_envelope: {
      ...meta.response_envelope, source_digest: digest,
      outcome: outcome === "completed" ? "completed" : "needs_action",
      presentation: { ...meta.response_envelope.presentation, reported,
        gaps: outcome === "completed" ? [] : meta.response_envelope.presentation.gaps },
    },
  };
}

export function productMeta(total = 23, limit = 10, countOnly = false) {
  const meta = plannedBusinessMeta([["productList", "none"]], "completed");
  const key = "visible_goal_01";
  const value = String(total);
  const scope = "当前可见商品";
  const products = {
    total, count_only: countOnly,
    items: Array.from({ length: countOnly ? 0 : Math.min(total, limit) }, (_, i) => ({
      spu_code: "PX-TEST-" + (100 + i),
      name: (["帆布包", "旅行收纳袋", "帆布笔袋"] as const)[i] ?? "商品 " + (i + 1),
      updated_at: "2026-12-" + (20 - i) + "T13:20:21.123456789Z",
      status: ["published", "reviewing", "draft"][i % 3]!,
    })),
  };
  meta.response_envelope.presentation.reported[0] = {
    key, scope, kind: "quantity", value, label: scope, unit: "件",
    source: { quote: scope + " " + value + " 件", literal: value, pointer: "/" + key },
  };
  return {
    ...meta,
    business_reply: { ...meta.business_reply, items: [{ ...meta.business_reply.items[0]!, products }] },
  };
}
