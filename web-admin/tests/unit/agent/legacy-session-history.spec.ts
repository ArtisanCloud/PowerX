import { flushPromises, mount } from "@vue/test-utils";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ref } from "vue";
import LegacySessionHistory from "~/components/agent/LegacySessionHistory.vue";
import { useChatSessions } from "~/composables/agent/useChatSessions";
import zh from "../../../i18n/locales/zh.json";

vi.mock("~/composables/agent/useChatSessions", () => ({ useChatSessions: vi.fn() }));
vi.mock("~/components/agent/MessageItem.vue", () => ({
  default: {
    props: { message: Object, readOnly: Boolean },
    template: '<article v-if="readOnly">{{ message.content }}</article>',
  },
}));

const listSessions = vi.fn();
const loadSessionMessages = vi.fn();
const sessionsByAgent = ref({ leader: [] as { id: number; title: string }[] });
function render() {
  return mount(LegacySessionHistory, {
    props: { agentId: "leader", tenantUuid: "tenant" },
    global: {
      stubs: {
        UModal: {
          props: ["open"],
          emits: ["update:open"],
          template: `<div>
            <div @click="$emit('update:open', !open)"><slot /></div>
            <section v-if="open"><slot name="body" /></section>
          </div>`,
        },
        UButton: { template: "<button><slot /></button>" },
        UInput: {
          props: ["modelValue"],
          emits: ["update:modelValue"],
          template: `<input :value="modelValue" @input="$emit('update:modelValue', $event.target.value)" />`,
        },
        UIcon: true,
        USkeleton: true,
      },
    },
  });
}

beforeEach(() => {
  listSessions.mockReset().mockResolvedValue(undefined);
  loadSessionMessages.mockReset();
  sessionsByAgent.value.leader = [
    { id: 19, title: "旧对话甲" },
    { id: 20, title: "旧对话乙" },
  ];
  vi.mocked(useChatSessions).mockReturnValue({
    sessionsByAgent,
    listSessions,
    loadSessionMessages,
  } as unknown as ReturnType<typeof useChatSessions>);
  vi.stubGlobal("useI18n", () => ({
    t: (key: string) => key.split(".").reduce((obj, k) => obj[k], zh as any),
  }));
});
afterEach(() => vi.unstubAllGlobals());

describe("legacy chat viewer", () => {
  it("loads only on demand and distinguishes a failed list from an empty one", async () => {
    sessionsByAgent.value.leader = [];
    listSessions.mockRejectedValueOnce(new Error("offline"));
    const view = render();
    expect(view.text()).toBe("旧版记录");
    expect(listSessions).not.toHaveBeenCalled();
    await view.get("button").trigger("click");
    await flushPromises();
    expect(listSessions).toHaveBeenCalledWith("leader", true);
    expect(view.get('[role="alert"]').text()).toContain("加载会话列表失败");
    await view.get('[role="alert"] button').trigger("click");
    await flushPromises();
    expect(view.get('[role="status"]').text()).toContain("此智能体没有旧版记录");
    expect(loadSessionMessages).not.toHaveBeenCalled();
    view.unmount();
  });

  it("preserves the search and ignores a slow response after switching records", async () => {
    let finish!: (rows: unknown[]) => void;
    loadSessionMessages
      .mockReturnValueOnce(new Promise((resolve) => { finish = resolve; }))
      .mockResolvedValueOnce([{ id: 201, role: "user", content: "第二条的内容" }]);
    const view = render();
    await view.get("button").trigger("click");
    await flushPromises();
    const input = view.get("input");
    await input.setValue("无结果");
    expect(view.text()).toContain("没有匹配的旧版记录");
    await input.setValue("旧对话");
    const [a, b] = view.findAll("section button");
    await a!.trigger("click");
    await b!.trigger("click");
    finish([{ id: 191, role: "user", content: "过期内容" }]);
    await flushPromises();
    expect(view.get("article").text()).toBe("第二条的内容");
    expect(view.text()).not.toContain("过期内容");
    expect(view.get("section button[aria-current=true]").text()).toBe("旧对话乙");
    const back = view.findAll("button").find((b) => b.text() === "返回列表")!;
    await back.trigger("click");
    expect(input.element.value).toBe("旧对话");
    expect(view.find("article").exists()).toBe(false);
    view.unmount();
  });

  it("retries the selected history read without resending a message", async () => {
    loadSessionMessages
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce([]);
    const view = render();
    await view.get("button").trigger("click");
    await flushPromises();
    await view.get("section button").trigger("click");
    await flushPromises();
    expect(view.get('[role="alert"]').text()).toContain("加载会话消息失败");
    await view.get('[role="alert"] button').trigger("click");
    await flushPromises();
    expect(loadSessionMessages.mock.calls).toEqual([[19, true], [19, true]]);
    expect(view.text()).toContain("这条记录没有消息");
    view.unmount();
  });
});
