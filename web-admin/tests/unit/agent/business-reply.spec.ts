import { mount } from "@vue/test-utils";
import { readonly, ref } from "vue";
import { afterEach, describe, expect, it, vi } from "vitest";
import MessageItem from "~/components/agent/MessageItem.vue";
import { businessReplyKey, renderBusinessReply } from "~/utils/agent/businessReply";
import { normalizeHistoryMessageMeta } from "~/utils/agent/historyMessageMeta";
import { businessMeta, plannedBusinessMeta } from "../../support/agentBusinessReply";
import zh from "../../../i18n/locales/zh.json";
import en from "../../../i18n/locales/en.json";
import ja from "../../../i18n/locales/ja.json";
import ko from "../../../i18n/locales/ko.json";

vi.mock("#imports", () => ({
  useI18n: () => ({
    locale: { value: "zh" },
    t: (key: string) => key.split(".").reduce((v, k) => v[k], zh as any),
  }),
}));
vi.mock("~/stores/user", () => ({ useUserStore: () => ({ isRoot: true }) }));
vi.mock("~/components/agent/ThinkBlock.vue", () => ({ default: {} }));
vi.mock("~/components/agent/trace/AgentTraceReportModal.vue", () => ({ default: { template: "<div/>" } }));
vi.mock("~/components/agent/AgentMarkdown.vue", () => ({
  default: { props: ["source"], template: "<article>{{ source }}</article>" },
}));
afterEach(() => vi.unstubAllGlobals());

describe("chat replies for a single business decision", () => {
  it.each([
    ["blocked", "routing.unavailable", "unavailable"],
    ["blocked", "routing.object_denied", "noVisibleRecord"],
    ["no_match", "routing.no_candidate", "unsupported"],
    ["clarify", "routing.spu_code_required", "spuCodeRequired"],
  ])("explains %s / %s using the same locale key after a reload", (status, reason, suffix) => {
    const meta = businessMeta(status, reason);
    const key = "agent.chat.businessReply." + suffix;
    expect(businessReplyKey(meta)).toBe(key);
    expect(businessReplyKey(normalizeHistoryMessageMeta(meta))).toBe(key);
    for (const locale of [zh, en, ja, ko]) {
      const reply = key.split(".").reduce((v, k) => v[k], locale as any);
      expect(reply).toBeTruthy();
      expect(reply).not.toMatch(/0|routing\.|执行失败/);
    }
  });

  it.each([
    ["routing.goal.no_match", "unsupported"],
    ["routing.goal.blocked", "noAnswer"],
  ])("respects the reduced information in durable %s snapshots", (reason_code, suffix) => {
    const meta = {
      ...businessMeta(),
      run_state: { status: "completed", tasks: [
        { task_id: "routing_reply", status: "completed", reason_code: "routing.reply.blocked" },
        { task_id: "goal_01", status: "completed", reason_code },
      ] },
    };
    expect(businessReplyKey(meta)).toBe("agent.chat.businessReply." + suffix);
    expect(businessReplyKey({ ...meta, outcome: "partial" })).toBeUndefined();
  });

  it("never suppresses real failures, results, uncertainty, approvals or mixed goals", () => {
    const meta = businessMeta();
    const envelope = meta.response_envelope;
    const record = envelope.presentation.reported[0]!;
    for (const other of [
      businessMeta("blocked", "routing.resolver_timeout"),
      businessMeta("unknown", "routing.reconciliation_required"),
      businessMeta("awaiting_approval", "routing.approval_required"),
      { ...meta, failure_stage: "execution" },
      { ...meta, responseEvidenceState: "unavailable" },
      { ...meta, outcome: "partial" },
      { ...meta, outcome: "completed" },
      { ...meta, response_envelope: { ...envelope, schema: "powerx.agent.response/v5" } },
      { ...meta, response_envelope: null },
      { ...meta, run_state: { tasks: [] } },
      { ...meta, run_state: { tasks: [...meta.run_state.tasks, { task_id: "more", status: "failed" }] } },
      { ...meta, run_state: { tasks: [null] } },
      ...[{ key: "product_count" }, { value: "1" }].map(change => ({
        ...meta, response_envelope: { ...envelope, presentation: {
          ...envelope.presentation, reported: [{ ...record, ...change }],
        } },
      })),
    ]) expect(businessReplyKey(other)).toBeUndefined();
  });

  it.each([true, false])("renders and copies the answer while keeping the trace (live isError=%s)", async isError => {
    vi.stubGlobal("ref", ref);
    vi.stubGlobal("readonly", readonly);
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    const meta = normalizeHistoryMessageMeta(businessMeta());
    const before = JSON.stringify(meta);
    const message = {
      id: "42", role: "assistant" as const, content: "目标 1 · 当前无法执行此操作",
      timestamp: new Date(), isError, done: true, metadata: meta,
    };
    const view = mount(MessageItem, {
      props: {
        message: { ...message, content: "", isError: false, done: false,
          isStreaming: true, isThinking: true, metadata: { runState: meta.runState } },
        fallbackTraceTenantUuid: "tenant", fallbackTraceSessionId: 8, fallbackTraceMessageId: 41,
      },
      global: { stubs: { UButton: { template: "<button><slot /></button>" }, UIcon: true } },
    });
    expect(view.text()).toContain("正在思考");
    expect(view.text()).not.toMatch(/执行过程|失败|已完成分析/);
    expect(view.find("article").exists()).toBe(false);
    await view.setProps({ message });
    const text = zh.agent.chat.businessReply.unavailable;
    expect(view.get("article").text()).toBe(text);
    expect(view.text()).not.toMatch(/执行过程|原文报告值|0 项|重试|复制追踪信息|目标 1/);
    expect(view.text()).toContain("追踪本轮");
    await view.findAll("button").find(b => b.text() === "复制")!.trigger("click");
    expect(writeText).toHaveBeenCalledWith(text);
    expect(JSON.stringify(meta)).toBe(before);
    await view.setProps({ message: { ...message, metadata: { ...meta, failure_stage: "verify" } } });
    expect(view.text()).toContain(zh.agent.response.executionFailed);
    expect(view.text()).toContain("执行过程");
    expect(view.text()).toContain("重试");
    view.unmount();
  });
});

describe("Core business reply v1", () => {
  const translate = (key: string) => key.split(".").reduce((v, k) => v[k], zh as any);

  it.each([
    ["empty", "adjustFilters", "completed", "没有找到符合这些条件的记录"],
    ["unavailable", "review", "blocked", "请求没有执行"],
    ["noVisibleRecord", "checkInput", "blocked", "没法确认这条记录"],
    ["spuCodeRequired", "provideInput", "needs_input", "完整的 SPU 编码"],
    ["confirm", "confirm", "needs_input", "确认"],
    ["approval", "wait", "awaiting_approval", "等待独立审批"],
    ["duplicate", "checkReceipt", "unknown", "不要重复提交"],
    ["unknown", "checkReceipt", "unknown", "不要重复提交"],
  ])("shows %s consistently in the final event and history", (kind, next, outcome, text) => {
    const meta = plannedBusinessMeta([[kind, next]], outcome);
    const answer = renderBusinessReply(meta, translate);
    expect(answer).toContain(text);
    expect(answer).not.toMatch(/管理员|0 项|1 项|执行失败|routing\./);
    expect(renderBusinessReply(normalizeHistoryMessageMeta(meta), translate)).toBe(answer);
    for (const locale of [zh, en, ja, ko]) {
      const reply = renderBusinessReply(meta, key => key.split(".").reduce((v, k) => v[k], locale as any));
      expect(reply).toBeTruthy();
    }
  });

  it("keeps verified facts and next steps together without markdown or retry", async () => {
    vi.stubGlobal("ref", ref);
    vi.stubGlobal("readonly", readonly);
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    const meta = plannedBusinessMeta([
      ["result", "none", "**草稿**"], ["spuCodeRequired", "provideInput"], ["unknown", "checkReceipt"],
    ], "partial");
    const visible = ["1. **草稿**", "2. " + zh.agent.chat.businessReply.spuCodeRequired,
      "3. " + zh.agent.chat.businessReply.unknown].join("\n");
    expect(renderBusinessReply(meta, translate)).toBe(visible);
    const view = mount(MessageItem, {
      props: { message: { id: "43", role: "assistant" as const, content: "private", done: true,
        isError: true, timestamp: new Date(), metadata: meta } },
      global: { stubs: { UButton: { template: "<button><slot /></button>" }, UIcon: true } },
    });
    expect(view.get("article").text()).toBe(visible);
    expect(view.text()).not.toMatch(/private|重试|0 项|1 项|执行过程/);
    await view.findAll("button").find(b => b.text() === "复制")!.trigger("click");
    expect(writeText).toHaveBeenCalledWith(visible);
    view.unmount();
  });

  it("rejects individually valid hints that contradict the collective outcome", () => {
    const pending: [string, string] = ["spuCodeRequired", "provideInput"];
    const unknown: [string, string] = ["unknown", "checkReceipt"];
    expect(renderBusinessReply(plannedBusinessMeta([unknown, pending], "needs_input"), translate)).toBeUndefined();
    expect(renderBusinessReply(plannedBusinessMeta([pending, unknown], "unknown"), translate)).toContain("不要重复提交");
    expect(renderBusinessReply(plannedBusinessMeta([["approval", "wait"]], "blocked"), translate)).toBeUndefined();
    const done: [string, string][] = [["empty", "adjustFilters"], ["skipped", "none"]];
    expect(renderBusinessReply(plannedBusinessMeta(done, "partial"), translate)).toBeUndefined();
    expect(renderBusinessReply(plannedBusinessMeta(done, "completed"), translate)).toContain("已跳过");
  });

  it("will not disguise a fault or a forged, mismatched or unsupported reply", () => {
    const meta = plannedBusinessMeta();
    const view = meta.business_reply;
    const record = meta.response_envelope.presentation.reported[0]!;
    for (const bad of [
      { failure_stage: "execution" }, { responseEvidenceState: "unavailable" },
      { run_state: { status: "failed" } },
      { run_state: { tasks: [{ task_id: "real", status: "failed" }] } },
      { run_state: { tasks: [{ task_id: "routing_reply", status: "completed", reason_code: "routing.reply.completed" }] } },
      { business_reply: null }, { business_reply: { ...view, schema: "powerx.business-reply/v2" } },
      { business_reply: { ...view, source_digest: "sha256:" + "b".repeat(64) } },
      { business_reply: { ...view, text: "private" } }, { business_reply: { ...view, items: [null] } },
      ...[{ goal: "goal_02" }, { kind: "empty", next: "adjustFilters" }, { next: "retry" },
          { kind: "constructor" }, { extra: 1 }].map(change => ({
        business_reply: { ...view, items: [{ ...view.items[0], ...change }] },
      })),
      ...[{ value: "1" }, { source: null }, { key: "product_count" }].map(change => ({
        response_envelope: { ...meta.response_envelope, presentation: {
          ...meta.response_envelope.presentation, reported: [{ ...record, ...change }],
        } },
      })),
    ]) expect(renderBusinessReply({ ...meta, ...bad }, translate)).toBeUndefined();
  });
});
