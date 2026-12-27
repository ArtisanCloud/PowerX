import { flushPromises, mount } from "@vue/test-utils";
import { afterEach, expect, it, vi } from "vitest";
import { nextTick, reactive } from "vue";
import AgentTraceReportModal from "~/components/agent/trace/AgentTraceReportModal.vue";
import RequirementGaps from "~/components/agent/trace/RequirementGaps.vue";
import zh from "../../../i18n/locales/zh.json";

const identity = reactive({ isRoot: true, user: { id: 2 }, currentTenantUuid: "tenant", currentMemberUuid: "member" });
const getReport = vi.fn();
vi.mock("~/stores/user", () => ({ useUserStore: () => identity }));
vi.mock("~/composables/api/services/agentTraceService", () => ({ useAgentTraceService: () => ({ getReport }) }));
vi.mock("~/components/agent/trace/TraceNodeDetails.vue", () => ({ default: { template: "<div />" } }));
vi.mock("~/components/agent/trace/TraceTimeline.vue", () => ({ default: { template: "<div />" } }));
vi.mock("#imports", () => ({
  useI18n: () => ({
    t: (key: string, args?: Record<string, number | string>) =>
      key.split(".").reduce((v, k) => v[k], zh as any).replace(/\{(\w+)\}/g, (_: string, k: string) => String(args?.[k])),
  }),
}));
afterEach(() => { vi.unstubAllGlobals(); getReport.mockReset(); identity.isRoot = true; });

const gap = { number: 3, category: "dependency", requires: [1, 2], affected: 2 };
it("rejects raw, out-of-range and duplicate diagnostics", async () => {
  const v = mount(RequirementGaps, { props: { authorized: true, gaps: [gap] } });
  expect(v.text()).toContain("依赖第 1, 2 项");
  for (const gaps of [[{ ...gap, text: "private" }], [{ ...gap, category: "private" }],
    [{ ...gap, requires: [3] }], [{ ...gap, number: 65 }], [gap, gap], []]) {
    await v.setProps({ gaps });
    expect(v.text()).toBe("");
  }
  v.unmount();
});

it("discards late reports and immediately removes details when Root access is lost", async () => {
  vi.stubGlobal("useI18n", () => ({ t: (key: string) => key }));
  const query = { tenant_uuid: "tenant", session_id: "session", message_id: "msg", run_id: "old" };
  let release!: (response: unknown) => void;
  getReport.mockImplementationOnce(() => new Promise(resolve => { release = resolve; }));
  getReport.mockResolvedValueOnce({ ...query, run_id: "new", requirement_gaps: [gap] });
  const modal = mount(AgentTraceReportModal, { props: { modelValue: true, query },
    global: { stubs: { UModal: { template: "<div><slot name='body'/></div>" }, UBadge: true, UAlert: true } } });
  await modal.setProps({ query: { ...query, run_id: "new" } });
  await flushPromises();
  expect(modal.text()).toContain("依赖受阻");
  release({ ...query, requirement_gaps: [{ ...gap, category: "capability" }] });
  await flushPromises();
  expect(modal.text()).toContain("依赖受阻");
  expect(modal.text()).not.toContain("缺少执行能力");
  identity.isRoot = false;
  await nextTick();
  expect(modal.find("[data-requirement-gaps]").exists()).toBe(false);
  expect(getReport).toHaveBeenCalledTimes(2);
  modal.unmount();
});
