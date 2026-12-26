import { afterEach, expect, it, vi } from "vitest";
import { computed, onMounted, reactive, ref, watch } from "vue";
import { flushPromises, mount } from "@vue/test-utils";
import Agents from "~/pages/settings/ai/agents.vue";

const { grants, save } = vi.hoisted(() => ({ grants: vi.fn(), save: vi.fn() }));
const agent = { id: 3, uuid: "agent-3", key: "craft", name: "打样", ownerPluginId: "com.example.craft", status: "active" };
const capability = (op: string) => ({
  capability_uuid: "uuid-" + op,
  capability_id: "craft." + op,
  permission_code: "craft.item:" + op,
  plugin_id: agent.ownerPluginId,
  display_name: op,
  tenant_enabled: true,
  agent_usable: true,
});

vi.mock("~/composables/agent/useAgentManager", () => ({
  useAgentManager: () => ({
    agents: ref([agent]),
    fetchAgents: vi.fn(),
    fetchGrantableCapabilities: async () => [capability("read"), capability("write")],
    fetchAgentGrants: grants,
    updateAgentGrants: save,
  }),
}));
vi.mock("~/composables/api/services/agentTeamService", () => ({
  useAgentTeamService: () => ({ listTeams: async () => ({ items: [] }) }),
}));
vi.mock("~/composables/api/services/metadataGovernanceService", () => ({
  useMetadataGovernanceService: () => ({
    listDictionaries: async () => ({ items: [{ uuid: "categories", namespace: "corex.agent.category" }] }),
    listDictionaryItems: async () => ({ items: [] }),
  }),
}));

const render = () => {
  for (const [key, fn] of Object.entries({ computed, ref, onMounted, reactive, watch })) vi.stubGlobal(key, fn);
  vi.stubGlobal("useI18n", () => ({ t: (key: string) => key, te: () => false, locale: ref("zh") }));
  vi.stubGlobal("useLocalePath", () => (url: string) => url);
  vi.stubGlobal("useToast", () => ({ add: vi.fn() }));
  return mount(Agents, {
    global: {
      stubs: {
        UCard: { template: "<section><slot /></section>" },
        UAvatar: true, UBadge: true, USelect: true, UInput: true, UAlert: { props: ["title"], template: "<div>{{title}}</div>" },
        UFormField: true, UTextarea: true, UPagination: true, UIcon: true,
        UButton: { template: "<button><slot /></button>" },
        UModal: { props: ["open"], template: '<div v-if="open" role="dialog"><slot name="body"/><footer><slot name="footer"/></footer></div>' },
        UTabs: {
          props: ["items", "modelValue"],
          template: `<nav><button v-for="item in items" :data-tab="item.value" :aria-selected="modelValue === item.value" @click="$emit('update:modelValue',item.value)">{{item.label}}</button></nav>`,
        },
        USwitch: {
          props: ["modelValue"],
          template: `<button role="switch" :aria-checked="modelValue" @click="$emit('update:modelValue',!modelValue)" />`,
        },
      },
    },
  });
};

afterEach(() => {
  vi.unstubAllGlobals();
  vi.resetAllMocks();
});

it.each([1440, 390])("托管 Agent 只回读精确授权，切换分组保留修改并只提交改动 (%i)", async (width) => {
  vi.stubGlobal("innerWidth", width);
  grants.mockResolvedValue([
    { ...capability("read"), agent_uuid: agent.uuid, status: "enabled" },
    { ...capability("write"), agent_uuid: "another-agent", status: "enabled" },
    { ...capability("write"), plugin_id: "other", agent_uuid: agent.uuid, status: "enabled" },
  ]);
  const page = render();
  try {
    await flushPromises();
    await page.get('[aria-label="agent.management.actions.permissions"]').trigger("click");
    await flushPromises();
    expect(page.get('[data-tab="own"]').attributes("aria-selected")).toBe("true");
    const read = () => page.get('[aria-label="craft.item:read"]');
    const write = () => page.get('[aria-label="craft.item:write"]');
    expect(read().attributes("aria-checked")).toBe("true");
    expect(write().attributes("aria-checked")).toBe("false");
    expect(write().attributes("disabled")).toBeUndefined();
    await write().trigger("click");
    await page.get('[data-tab="other"]').trigger("click");
    expect(page.find('[role="switch"]').exists()).toBe(false);
    await page.get('[data-tab="own"]').trigger("click");
    expect(write().attributes("aria-checked")).toBe("true");
    await write().trigger("click");
    expect(page.get("footer button:last-child").attributes("disabled")).toBeDefined();
    await read().trigger("click");
    await page.get("footer button:last-child").trigger("click");
    await flushPromises();
    expect(save).toHaveBeenCalledExactlyOnceWith(agent.uuid, [
      { capability_uuid: "uuid-read", permission_code: "craft.item:read", enabled: false },
    ]);
    expect(page.find('[role="dialog"]').exists()).toBe(false);
  } finally {
    page.unmount();
  }
});

it("授权加载失败时不显示旧勾选，重新打开后读取当前授权", async () => {
  grants.mockRejectedValueOnce(new Error("grant-load-error")).mockResolvedValueOnce([]);
  const page = render();
  try {
    await flushPromises();
    const open = () => page.get('[aria-label="agent.management.actions.permissions"]').trigger("click");
    await open();
    await flushPromises();
    expect(page.text()).toContain("grant-load-error");
    expect(page.get("footer button:last-child").attributes("disabled")).toBeDefined();
    await page.get("footer button:first-child").trigger("click");
    await open();
    await flushPromises();
    expect(page.text()).not.toContain("grant-load-error");
    expect(page.findAll('[aria-checked="false"]')).toHaveLength(2);
    expect(save).not.toHaveBeenCalled();
  } finally {
    page.unmount();
  }
});
