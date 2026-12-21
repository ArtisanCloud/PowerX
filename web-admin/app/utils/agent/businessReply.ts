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
  return !!singleDecision(tasks);
}

// A business decision is carried in the nested projection. The outer "failed"
// flag is also used for genuine transport errors, and verified_goal_* counts
// completed goals, never records in the user's data.
export function businessReplyKey(meta: Record<string, any>): string | undefined {
  if (
    meta.failureStage || meta.failure_stage ||
    meta.responseEvidenceState === "unavailable" ||
    meta.response_evidence_state === "unavailable"
  ) return;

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
