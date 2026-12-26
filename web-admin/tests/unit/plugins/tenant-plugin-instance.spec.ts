import { flushPromises, mount } from "@vue/test-utils";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { computed, nextTick, onMounted, ref, watch } from "vue";
import PluginsMarket from "~/pages/plugins/market.vue";

const marketplaceMock = vi.fn();
const entitlementMock = vi.fn();
const setTenantEnabledMock = vi.fn();

vi.mock("~/stores/user", () => ({
  useUserStore: () => ({
    isRoot: false,
    isCurrentTenantAdmin: true,
  }),
}));

vi.mock("~/composables/api/services/adminPluginsService", () => ({
  useAdminPluginsService: () => ({
    getMarketplace: marketplaceMock,
    setTenantEnabled: setTenantEnabledMock,
  }),
}));
vi.mock("~/composables/api/services/marketplaceService", () => ({
  useMarketplaceService: () => ({ entitlement: entitlementMock }),
}));

vi.mock("#imports", () => ({
  definePageMeta: vi.fn(),
  useI18n: () => ({ t: (key: string) => key }),
}));

function mountMarket() {
  return mount(PluginsMarket, {
    global: {
      mocks: {
        $t: (key: string) => key,
      },
      stubs: {
        UIcon: { template: "<i />" },
        UInput: {
          props: ["modelValue"],
          emits: ["update:modelValue"],
          template:
            "<input :value='modelValue' @input=\"$emit('update:modelValue', $event.target.value)\" />",
        },
        USelect: {
          props: ["modelValue", "items"],
          emits: ["update:modelValue"],
          template:
            "<select :value='modelValue' @change=\"$emit('update:modelValue', $event.target.value)\"><option v-for='item in items' :key='item' :value='item'>{{ item }}</option></select>",
        },
        UPagination: { template: "<nav />" },
        UBadge: { template: "<span><slot /></span>" },
        UAlert: { props: ["title"], template: "<p>{{ title }}</p>" },
        UModal: { props: ["open"], template: "<section v-if='open' role='dialog'><slot name='body'/><slot name='footer'/></section>" },
        UButton: {
          props: ["to", "variant", "size", "icon", "color", "disabled", "loading"],
          emits: ["click"],
          template: "<button :disabled='disabled || loading' @click=\"$emit('click', $event)\"><slot /></button>",
        },
        InstallDialog: {
          props: ["modelValue", "plugin"],
          emits: ["update:modelValue", "installed"],
          template: "<div />",
        },
        PluginCard: {
          props: [
            "plugin",
            "isSystemInstalled",
            "isSystemEnabled",
            "systemStatus",
            "isTenantEnabled",
            "tenantStatus",
            "canInstall",
            "canManageTenant",
          ],
          emits: ["install", "toggle-tenant", "view-entitlement"],
          template:
            "<article class='plugin-card' :data-id='plugin.id' :data-system-enabled='String(isSystemEnabled)' :data-tenant-enabled='String(isTenantEnabled)' :data-tenant-status='tenantStatus || \"\"'><span>{{ plugin.name }}</span><button v-if='plugin.purchaseRequired' @click=\"$emit('view-entitlement', plugin)\">View access</button></article>",
        },
      },
    },
  });
}

describe("插件市场租户实例状态", () => {
beforeEach(() => {
  marketplaceMock.mockReset();
  setTenantEnabledMock.mockReset();
  entitlementMock.mockReset();
  vi.stubGlobal("definePageMeta", vi.fn());
  vi.stubGlobal("ref", ref);
  vi.stubGlobal("computed", computed);
  vi.stubGlobal("watch", watch);
  vi.stubGlobal("onMounted", onMounted);
  vi.stubGlobal("useI18n", () => ({ t: (key: string) => key }));
  vi.stubGlobal("useState", <T,>(_key: string, init: () => T) => ref(init()));
});

  it("必须区分全局插件包已启用和当前租户实例已启用", async () => {
    marketplaceMock.mockResolvedValue([
      {
        id: "com.powerx.plugins.scrm",
        name: "SCRM",
        version: "0.1.0",
        description: "SCRM plugin",
        author: "PowerX",
        category: "SCRM",
        tags: [],
        isSystemInstalled: true,
        isSystemEnabled: true,
        systemStatus: "enabled",
        tenantInstance: {
          plugin_id: "com.powerx.plugins.scrm",
          version: "0.1.0",
          enabled: false,
          status: "disabled",
        },
      },
    ]);

    const wrapper = mountMarket();
    await flushPromises();
    await flushPromises();
    await nextTick();

    const card = wrapper.find("[data-id='com.powerx.plugins.scrm']");
    expect(card.exists()).toBe(true);
    expect(card.attributes("data-system-enabled")).toBe("true");
    expect(card.attributes("data-tenant-enabled")).toBe("false");
    expect(card.attributes("data-tenant-status")).toBe("disabled");
  });

  it("lets the current tenant enable the shared plugin only after verifying its purchase", async () => {
    marketplaceMock.mockResolvedValue([{
      id: "com.powerx.plugins.paid", name: "Paid Plugin", purchase_required: true,
      isSystemInstalled: true, isSystemEnabled: true, tenantEnabled: false,
    }]);
    entitlementMock.mockResolvedValueOnce({ status: "pending_payment" }).mockResolvedValueOnce({ status: "entitled" });
    const wrapper = mountMarket();
    await flushPromises();
    await wrapper.findAll("button").find(button => button.text() === "View access")!.trigger("click");
    await flushPromises();
    const dialog = wrapper.get('[role="dialog"]');
    expect(dialog.text()).toContain("plugins.purchase.pending_payment");
    const action = dialog.findAll("button").find(button => button.text() === "plugins.purchase.enable")!;
    expect(action.attributes("disabled")).toBeDefined();
    await dialog.findAll("button").find(button => button.text() === "plugins.purchase.refresh")!.trigger("click");
    await flushPromises();
    expect(action.attributes("disabled")).toBeUndefined();
    await action.trigger("click");
    await flushPromises();
    expect(setTenantEnabledMock).toHaveBeenCalledExactlyOnceWith("com.powerx.plugins.paid", true);
    expect(wrapper.find('[role="dialog"]').exists()).toBe(false);
    wrapper.unmount();
  });
});
