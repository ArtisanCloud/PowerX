import { isAgentResponseEnvelope } from "./responseEnvelope";

type RunTask = {
  task_id?: string;
  node_kind?: string;
  node_ref?: string;
  status?: string;
  reason_code?: string;
  failure_stage?: string;
  result?: { goal?: string; status?: string; reason?: string };
};

function decisionKey(task: RunTask): string | undefined {
  const goal = task.result;
  if (
    task.node_kind !== "business_routing" || task.failure_stage ||
    !goal?.goal || goal.goal !== task.task_id || goal.reason !== task.reason_code
  ) return;
  if (goal.status === "no_match" && goal.reason === "routing.no_candidate")
    return "agent.chat.businessReply.unsupported";
  if (goal.status === "clarify" && goal.reason === "routing.spu_code_required")
    return "agent.chat.businessReply.spuCodeRequired";
  if (goal.status !== "blocked") return;
  if (goal.reason === "routing.unavailable")
    return "agent.chat.businessReply.unavailable";
  // Missing and inaccessible objects are deliberately indistinguishable.
  if (goal.reason === "routing.object_denied")
    return "agent.chat.businessReply.noVisibleRecord";
}

function singleDecision(tasks: RunTask[]) {
  const goals = tasks.filter(task =>
    !(task?.node_ref === "response_planner" && task.status === "completed"),
  );
  if (goals.length !== 1 || !goals[0]) return;
  const task = goals[0];
  const key = decisionKey(task);
  if (key) return { task, key };
}

// The task event can arrive before the final reply. Keep the typing indicator
// in that interval without flashing a failed progress bar or showing a result.
export function awaitingBusinessReply(tasks: RunTask[]): boolean {
  const goals = tasks.filter(task =>
    !(task?.node_ref === "response_planner" && task.status === "completed"));
  return goals.length > 0 && goals.every(task => task?.node_kind === "business_routing" &&
    !task.failure_stage && !!task.task_id && task.result?.goal === task.task_id &&
    typeof task.reason_code === "string" && task.reason_code.startsWith("routing.") &&
    task.reason_code === task.result?.reason);
}

// A business decision is carried in the nested projection. The outer "failed"
// flag is also used for genuine transport errors, and verified_goal_* counts
// completed goals, never records in the user's data.
export function businessReplyKey(meta: Record<string, any>): string | undefined {
  if (hasFailure(meta) || "businessReply" in meta || "business_reply" in meta) return;

  const envelope = meta.responseEnvelope ?? meta.response_envelope;
  if (
    !isAgentResponseEnvelope(envelope) ||
    envelope.schema !== "powerx.agent.response/v4" ||
    envelope.kind !== "analysis" || envelope.outcome !== "needs_action"
  ) return;

  // Never replace a mixed answer, an approval or a report with evidence.
  const p = envelope.presentation;
  if (
    p.reported.length !== 1 || p.computed.length || p.conflicts.length ||
    p.hypotheses.length || p.actions.length || p.gaps.length > 1
  ) return;
  const state = meta.runState ?? meta.run_state;
  if (!Array.isArray(state?.tasks) || ["failed", "cancelled"].includes(state.status)) return;
  const tasks: RunTask[] = state.tasks;
  if (tasks.some(task => !task?.task_id || task.failure_stage)) return;
  const count = p.reported[0];
  if (count?.kind !== "quantity" || count.value !== "0") return;
  const task = tasks.find(item => count.key === `verified_${item.task_id}`);
  if (!task) return;

  // Durable snapshots expose only goal and reply codes, without the cause.
  // A completed scheduler step does not mean that a query ran.
  if (tasks.length === 2 && meta.outcome === "blocked" && task.status === "completed" &&
      tasks.some(item => item.task_id === "routing_reply" && item.status === "completed" &&
        item.reason_code === "routing.reply.blocked")) {
    if (task.reason_code === "routing.goal.no_match") return "agent.chat.businessReply.unsupported";
    if (task.reason_code === "routing.goal.blocked") return "agent.chat.businessReply.noAnswer";
  }

  const decision = singleDecision(tasks);
  if (!decision || decision.task !== task) return;
  const expected = task.result?.status === "clarify" ? "needs_input" : "blocked";
  if (meta.outcome === expected) return decision.key;
}

// Core chooses the outcome and next step. The client validates the v1
// companion and localizes the approved message, without dispatching actions.
const nextSteps: Record<string, string> = {
  result: "none",
  empty: "adjustFilters",
  unavailable: "review",
  unsupported: "rephrase",
  noVisibleRecord: "checkInput",
  spuCodeRequired: "provideInput",
  missingInput: "provideInput",
  ambiguous: "clarify",
  invalidInput: "checkInput",
  confirm: "confirm",
  approval: "wait",
  approvalBlocked: "reviewApproval",
  cancelled: "none",
  expired: "restart",
  accessChanged: "checkAccess",
  userRequired: "signIn",
  objectChanged: "review",
  waiting: "wait",
  skipped: "none",
  duplicate: "checkReceipt",
  unknown: "checkReceipt",
  busy: "wait",
  precheckFailed: "review",
  blocked: "none",
};

function exactFields(value: any, keys: string[]) {
  return !!value && typeof value === "object" && !Array.isArray(value) &&
    Object.keys(value).length === keys.length &&
    keys.every(key => Object.prototype.hasOwnProperty.call(value, key));
}

function hasFailure(meta: Record<string, any>) {
  const state = meta.runState ?? meta.run_state;
  return meta.failureStage || meta.failure_stage ||
    meta.responseEvidenceState === "unavailable" ||
    meta.response_evidence_state === "unavailable" ||
    ["failed", "cancelled"].includes(state?.status) ||
    ["failed", "cancelled"].includes(meta.status);
}

function businessLines(meta: Record<string, any>, reply: any, t: (key: string) => string) {
  const envelope = meta.responseEnvelope ?? meta.response_envelope;
  if (hasFailure(meta) || !isAgentResponseEnvelope(envelope) ||
      envelope.schema !== "powerx.agent.response/v4" || envelope.kind !== "analysis" ||
      !exactFields(reply, ["schema", "source_digest", "outcome", "items"]) ||
      reply.schema !== "powerx.business-reply/v1" || reply.outcome !== meta.outcome ||
      !["completed", "partial", "needs_input", "unknown", "blocked", "awaiting_approval"].includes(reply.outcome) ||
      typeof reply.source_digest !== "string" || !/^sha256:[0-9a-f]{64}$/.test(reply.source_digest) ||
      reply.source_digest !== envelope.source_digest ||
      !Array.isArray(reply.items) || !reply.items.length || reply.items.length > 32) return;

  const p = envelope.presentation;
  const complete = reply.outcome === "completed";
  if (p.reported.length !== reply.items.length || p.computed.length || p.conflicts.length ||
      p.actions.length || p.hypotheses.length || p.gaps.length !== (complete ? 0 : 1) ||
      envelope.outcome !== (complete ? "completed" : "needs_action")) return;

  const state = meta.runState ?? meta.run_state;
  const tasks: RunTask[] = state?.tasks ?? [];
  if (!Array.isArray(tasks) || tasks.some(task => !task?.task_id || task.failure_stage ||
      task.status === "cancelled" || (task.status === "failed" &&
        (task.node_kind !== "business_routing" || task.result?.goal !== task.task_id ||
         task.reason_code !== task.result?.reason)))) return;
  const barrier = tasks.find(task => task.task_id === "routing_reply");
  if (barrier) {
    if (barrier.status !== "completed" || barrier.reason_code !== "routing.reply." + reply.outcome) return;
  } else if (meta.response_plan?.reason !== "routing." + reply.outcome) return;
  const lines: string[] = [];
  let finished = 0;
  for (const [i, item] of reply.items.entries()) {
    const record = p.reported[i];
    const goal = "goal_" + String(i + 1).padStart(2, "0");
    if (!exactFields(item, ["goal", "kind", "next"]) || item.goal !== goal ||
        typeof item.kind !== "string" || !Object.prototype.hasOwnProperty.call(nextSteps, item.kind) ||
        item.next !== nextSteps[item.kind]) return;
    const verified = item.kind === "result" || item.kind === "empty";
    if (verified) finished++;
    const count = verified ? "1" : "0";
    if (!record || record.key !== "verified_" + goal || record.scope !== "已核验完成" ||
        record.unit !== "项" || record.kind !== "quantity" || record.value !== count ||
        record.source?.literal !== count || record.source.pointer !== "/" + record.key ||
        record.source.quote !== "已核验完成 " + count + " 项" ||
        typeof record.label !== "string" || !record.label.trim()) return;
    const line = item.kind === "result" ? record.label : t("agent.chat.businessReply." + item.kind);
    lines.push(reply.items.length === 1 ? line : `${i + 1}. ${line}`);
  }
  // A request for input cannot hide an uncertain operation.
  const kinds: string[] = reply.items.map((item: { kind: string }) => item.kind);
  const has = (...values: string[]) => kinds.some(kind => values.includes(kind));
  let expected = "blocked";
  if (finished) {
    expected = kinds.every(kind => ["result", "empty", "skipped"].includes(kind))
      ? "completed" : "partial";
  } else if (has("unknown", "busy", "duplicate")) expected = "unknown";
  else if (has("confirm", "ambiguous", "missingInput", "spuCodeRequired")) expected = "needs_input";
  else if (has("approval")) expected = "awaiting_approval";
  if (reply.outcome !== expected) return;
  return lines.join("\n");
}

export function renderBusinessReply(meta: Record<string, any>, t: (key: string) => string) {
  if (!meta || typeof meta !== "object") return;
  if ("businessReply" in meta || "business_reply" in meta)
    return businessLines(meta, meta.businessReply ?? meta.business_reply, t);
  // Only legacy history lacks the v1 companion. A malformed new reply must
  // never be silently downgraded to the old guess based on a single task.
  const key = businessReplyKey(meta);
  return key ? t(key) : undefined;
}
