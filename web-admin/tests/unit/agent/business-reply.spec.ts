import { mount } from "@vue/test-utils";
import { readonly, ref } from "vue";
import { afterEach, describe, expect, it, vi } from "vitest";
import MessageItem from "~/components/agent/MessageItem.vue";
import { businessReplyKey, businessReplyView, renderBusinessReply } from "~/utils/agent/businessReply";
import { normalizeHistoryMessageMeta } from "~/utils/agent/historyMessageMeta";
import { businessMeta, plannedBusinessMeta, productMeta } from "../../support/agentBusinessReply";
import zh from "../../../i18n/locales/zh.json";
import en from "../../../i18n/locales/en.json";
import ja from "../../../i18n/locales/ja.json";
import ko from "../../../i18n/locales/ko.json";

vi.mock("#imports", () => ({
  useI18n: () => ({
    locale: { value: "zh" },
    t: (key: string, args?: Record<string, number | string>) =>
      key.split(".").reduce((v, k) => v[k], zh as any).replace(/\{(\w+)\}/g, (_: string, k: string) => String(args?.[k])),
  }),
}));
vi.mock("~/stores/user", () => ({ useUserStore: () => ({ isRoot: true }) }));
vi.mock("~/components/agent/ThinkBlock.vue", () => ({ default: {} }));
vi.mock("~/components/agent/trace/AgentTraceReportModal.vue", () => ({ default: { template: "<div/>" } }));
vi.mock("~/components/agent/AgentMarkdown.vue", () => ({
  default: { props: ["source"], template: "<article>{{ source }}</article>" },
}));
afterEach(() => vi.unstubAllGlobals());

describe("requirement coverage", () => {
  const item = { role: "scope", stage: "ready", result: "unknown", optional: false, earlier: true };
  const example = plannedBusinessMeta([["productListUnsupported", "checkInput"]]);
  const meta = { ...example, business_reply: { ...example.business_reply, coverage: [
    item, { ...item, role: "window", stage: "unsupported", result: "unused", earlier: false },
    { ...item, role: "limit", stage: "dependency", result: "unused", optional: true },
  ] } };

  it("keeps the business answer first, and restores the same assessment without internal fields", async () => {
    vi.stubGlobal("ref", ref);
    vi.stubGlobal("readonly", readonly);
    const message = { id: "7", role: "assistant" as const, content: "private", done: true, timestamp: new Date(), metadata: meta };
    const view = mount(MessageItem, {
      props: { message },
      global: { stubs: { UButton: true, UIcon: true } },
    });
    expect(view.get("article").text()).toContain("最近更新");
    const details = view.get("details[data-coverage]");
    expect(details.get("summary").text()).toContain("3 项要求 · 已确认满足 0 项，1 项待核实");
    expect(details.text()).toContain("前置条件未满足");
    expect(details.text()).not.toMatch(/private|goal_|routing|sha256|window|scope|L5/);
    (details.element as HTMLDetailsElement).open = true;
    await view.setProps({ message: { ...message, metadata: normalizeHistoryMessageMeta(meta) as typeof meta } });
    expect(view.get("details").attributes("open")).toBeDefined();
    await view.setProps({ message: { ...message, id: "8" } });
    expect(view.get("details").attributes("open")).toBeUndefined();
    view.unmount();
  });

  it("omits unknown fields and contradictory claims, preserving the original safe answer", () => {
    for (const coverage of [null, [], Array(65).fill(item), [{ ...item, role: "private" }],
      [{ ...item, stage: "blocked", result: "met" }], [{ ...item, evidence: "raw" }]]) {
      const value = businessReplyView({ ...meta, business_reply: { ...meta.business_reply, coverage } }, key => key);
      expect(value?.coverage).toBeUndefined();
      expect(value?.text).toContain("productListUnsupported");
    }
    expect(businessReplyView({ ...meta, failure_stage: "execution" }, key => key)).toBeUndefined();
    const keys = (value: any): string[] => Object.entries(value).flatMap(([key, child]) =>
      typeof child === "string" ? [key] : keys(child).map(sub => key + "." + sub));
    for (const lang of [ja, ko, en]) expect(keys(lang.agent.chat.coverage)).toEqual(keys(zh.agent.chat.coverage));
  });
});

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
    ["productListLimit", "checkInput", "blocked", "1 到 10 件"],
    ["productListUnsupported", "checkInput", "blocked", "最近更新"],
    ["productListUnavailable", "review", "blocked", "无法核实"],
    ["productListUnverified", "review", "unknown", "没能核实这次商品查询"],
    ["readUnverified", "review", "unknown", "稍后再查"],
    ["dataConflict", "review", "blocked", "规则互相冲突"],
    ["missingData", "review", "blocked", "补齐相关记录"],
    ["accessChanged", "checkAccess", "blocked", "授权检查"],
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

describe("verified product lists", () => {
  function translate(key: string, args?: Record<string, number | string>) {
    return key.split(".").reduce((v, k) => v[k], zh as any)
      .replace(/\{(\w+)\}/g, (_: string, k: string) => String(args?.[k]));
  }

  it.each([[23, 10], [23, 3], [3, 10], [1, 1], [0, 10]])("summarizes %i visible products, limit %i", (total, limit) => {
    const meta = productMeta(total, limit);
    const reply = renderBusinessReply(meta, translate)!;
    expect(reply).toContain(total + " 件");
    expect(reply.match(/PX-TEST-/g)?.length ?? 0).toBe(Math.min(total, limit));
    expect(reply).not.toMatch(/执行过程|原文报告|已核验|目标|管理员|商品管理页|undefined/);
    expect(renderBusinessReply(normalizeHistoryMessageMeta(meta), translate)).toBe(reply);
    if (!total) expect(reply).toBe(zh.agent.chat.businessReply.productEmpty);
    for (const locale of [zh, en, ja, ko]) {
      const t = (key: string) => key.split(".").reduce((v, k) => v[k], locale as any);
      expect(renderBusinessReply(meta, t)).not.toMatch(/undefined|agent\.chat/);
    }
  });

  it("never shows any item for a count or calls an unavailable query empty", () => {
    expect(renderBusinessReply(productMeta(23, 1, true), translate)).toBe("你目前可以查看 23 件商品。");
    const denied = plannedBusinessMeta([["productListUnavailable", "review"]]);
    expect(renderBusinessReply(denied, translate)).not.toMatch(/0 件|可查看的商品有|PX-TEST-/);
  });

  it("rejects invalid totals, shapes, order, scope and untrusted fields", () => {
    const meta = productMeta(23, 2);
    const reply = meta.business_reply;
    const item = reply.items[0]!;
    const page = item.products;
    const first = page.items[0]!;
    for (const change of [
      { total: 22 }, { total: -1 }, { count_only: true }, { items: null }, { items: [] },
      { items: Array(11).fill(first) }, { items: [null] }, { scope_uuid: "private" },
      { items: page.items.slice().reverse() },
      { items: [{ ...first, updated_at: "2026-12-20T13:20:21.123456788Z" }, first] },
      ...[{ name: "X\nY" }, { name: "x".repeat(256) }, { status: "completed" }, { status: "constructor" },
          { spu_code: " A" }, { spu_code: "\u202e" }, { updated_at: "2026-02-30T12:34:56Z" },
          { updated_at: "not a date" }, { html: "<b>hi</b>" }].map(bad => ({ items: [{ ...first, ...bad }] })),
    ]) {
      const bad = { ...reply, items: [{ ...item, products: { ...page, ...change } }] };
      expect(renderBusinessReply({ ...meta, business_reply: bad }, translate)).toBeUndefined();
    }
    meta.response_envelope.presentation.reported[0]!.scope = "整个租户";
    expect(renderBusinessReply(meta, translate)).toBeUndefined();
  });

  it("renders untrusted names as text, copies the same facts and clears the old page on change", async () => {
    vi.stubGlobal("ref", ref);
    vi.stubGlobal("readonly", readonly);
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    const meta = productMeta(23, 3);
    const name = "<think>hidden</think> [gift](https://invalid.test) <img src=x>";
    meta.business_reply.items[0]!.products.items[0]!.name = name;
    const message = { id: "67", role: "assistant" as const, content: "private", timestamp: new Date(), done: true, metadata: meta };
    const view = mount(MessageItem, { props: { message },
      global: { stubs: { UButton: { template: "<button><slot /></button>" }, UIcon: true } } });
    const article = view.get("article");
    expect(article.get("p").text()).toBe("你目前可以查看 23 件商品。");
    expect(article.findAll("li")).toHaveLength(3);
    expect(article.get("time").attributes("datetime")).toBe("2026-12-20T13:20:21.123456789Z");
    expect(article.text()).toContain(name);
    expect(article.text()).toContain("审核中");
    expect(article.findAll("a, img, think, script")).toHaveLength(0);
    expect(view.text()).not.toMatch(/private|重试|已核验完成|执行过程/);
    await view.findAll("button").find(b => b.text() === "复制")!.trigger("click");
    expect(writeText).toHaveBeenCalledWith(renderBusinessReply(meta, translate));
    await view.setProps({ message: { ...message, metadata: productMeta(0) } });
    expect(view.findAll("li")).toHaveLength(0);
    expect(view.get("article").text()).toBe(zh.agent.chat.businessReply.productEmpty);
    meta.business_reply.items[0]!.products.total = 22;
    await view.setProps({ message: { ...message, metadata: meta } });
    expect(view.text()).toContain(zh.agent.response.evidenceUnavailable);
    expect(view.text()).not.toContain(name);
    view.unmount();
  });
});
