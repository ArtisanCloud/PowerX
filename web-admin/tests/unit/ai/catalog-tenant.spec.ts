import { createPinia, setActivePinia } from "pinia";
import { expect, it, vi } from "vitest";
import { useAISettingsStore } from "~/stores/aiSettings";
import { useMe } from "~/composables/useMe";

const { get, issue, viewSwitch } = vi.hoisted(() => ({ get: vi.fn(), issue: vi.fn(), viewSwitch: vi.fn() }));
vi.mock("~/composables/api", () => ({ useApiClient: () => ({ get }) }));
vi.mock("~/composables/api/services/meService", () => ({
  useMeService: () => ({ switchTenant: issue }),
  useUserContext: () => ({ switchTenant: viewSwitch }),
}));

it("returns the new session from the tenant API and propagates failures", async () => {
  const data = { access_token: "test-only", context: { current_tenant_uuid: "next" } };
  issue.mockResolvedValueOnce({ data }).mockRejectedValueOnce(new Error("denied"));
  const me = useMe();
  await expect(me.switchTenant("next")).resolves.toEqual(data);
  await expect(me.switchTenant("other")).rejects.toThrow("denied");
  expect(viewSwitch).not.toHaveBeenCalled();
});

it("shows tenant recovery only for missing connections and clears it on retry", async () => {
  setActivePinia(createPinia());
  const store = useAISettingsStore();
  const load = () => store.fetchModels("openai", "llm", "dev");
  get.mockRejectedValueOnce({ errorCode: "AI_SETTINGS_PROVIDER_NOT_CONFIGURED" })
    .mockRejectedValueOnce(new Error("offline"))
    .mockResolvedValueOnce({ data: { models: ["openai/gpt-4o-mini"] } });
  await expect(load()).rejects.toBeDefined();
  expect(store.providerNotConfigured).toBe(true);
  await expect(load()).rejects.toThrow("offline");
  expect(store.providerNotConfigured).toBe(false);
  expect(store.modelsError).toBe(true);
  await load();
  expect(store.modelsError).toBe(false);
  expect(store.models).toEqual(["openai/gpt-4o-mini"]);
});
