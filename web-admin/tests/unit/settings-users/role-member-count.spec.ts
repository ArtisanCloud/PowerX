import { createPinia, setActivePinia } from "pinia";
import { reactive } from "vue";
import { beforeEach, expect, it, vi } from "vitest";
import { directMemberCountLabel } from "~/utils/managedRole";
import { useRoleStore } from "~/stores/role";

const user = reactive({ contextSessionStamp: { sessionId: "first" }, currentTenantUuid: "a" });
const api = { getRoles: vi.fn(), createRole: vi.fn(), getRole: vi.fn() };
vi.mock("~/stores/user", () => ({ useUserStore: () => user }));
vi.mock("~/composables/api/services/roleService", () => ({ useRoleService: () => api }));

const page = (count: number) => ({
  code: 200,
  data: { items: [{ id: 1, member_count: count }], pagination: { page: 1, total: 1 } },
});
beforeEach(() => {
  setActivePinia(createPinia());
  user.currentTenantUuid = "a";
  user.contextSessionStamp.sessionId = "first";
  vi.resetAllMocks();
});

it("distinguishes zero, unknown, and system roles", () => {
  const t = (key: string, params: Record<string, number>) => String(params.count ?? key);
  expect(directMemberCountLabel({ member_count: 0 }, t)).toBe("0");
  expect(directMemberCountLabel({ member_count: 5 }, t)).toBe("5");
  expect(directMemberCountLabel({ member_count: null }, t)).toBe("—");
  expect(directMemberCountLabel({}, t)).toBe("—");
  expect(directMemberCountLabel({ scope: "system", member_count: 4 }, t)).toBe("organization.permission.notApplicable");
});

it("refreshes after a mutation and never reuses a different query", async () => {
  const store = useRoleStore();
  api.getRoles.mockResolvedValueOnce(page(1)).mockResolvedValueOnce(page(2)).mockResolvedValueOnce(page(0));
  await store.ensureInitialized();
  store.resetState();
  await store.ensureInitialized();
  expect(store.roles[0]?.member_count).toBe(2);
  await store.ensureInitialized({ page: 2 });
  expect(store.roles[0]?.member_count).toBe(0);
  expect(api.getRoles).toHaveBeenCalledTimes(3);
});

it("rejects late lists and details after switching tenants and signing back in", async () => {
  const store = useRoleStore();
  let finish!: (value: unknown) => void;
  api.getRoles.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
  api.getRole.mockResolvedValueOnce({ code: 200, data: { member_count: 9 } });
  const old = store.fetchRoles();
  const detail = store.fetchRole(1);
  user.currentTenantUuid = "b";
  api.getRoles.mockResolvedValueOnce(page(0));
  await store.fetchRoles();
  finish(page(9));
  await Promise.all([old, detail]);
  expect(store.roles[0]?.member_count).toBe(0);
  expect(store.currentRole).toBeNull();
  user.contextSessionStamp.sessionId = "new";
  expect(store.roles).toEqual([]);
  expect(store.initialized).toBe(false);
});
