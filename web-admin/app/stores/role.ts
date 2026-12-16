import { defineStore } from "pinia";
import { ref, computed, watch } from "vue";
import { useUserStore } from "~/stores/user";

import {
  useRoleService,
  type Role,
  type RoleListParams,
  type RoleCreateParams,
  type RoleUpdateParams,
  type CreateRoleWithPermsResponse,
} from "~/composables/api/services/roleService";

export const useRoleStore = defineStore("role", () => {
  const roleService = useRoleService();
  const user = useUserStore();
  const contextKey = computed(() =>
    JSON.stringify([user.contextSessionStamp?.sessionId, user.currentTenantUuid])
  );
  let generation = 0;
  let listRequest = 0;
  let detailRequest = 0;
  let lastQuery = "";

  // 状态
  const roles = ref<Role[]>([]);
  const currentRole = ref<Role | null>(null);
  const loading = ref(false);
  const error = ref<string | null>(null);
  const initialized = ref(false);
  const lastFetchTime = ref<number | null>(null);

  // 分页信息
  const pagination = ref({
    total: 0,
    page: 1,
    page_size: 20,
    pages: 1,
  });

  // 计算属性
  const systemRoles = computed(() =>
    roles.value.filter((role) => role.scope === "system")
  );

  const tenantRoles = computed(() =>
    roles.value.filter((role) => role.scope === "tenant")
  );

  const builtinRoles = computed(() =>
    roles.value.filter((role) => role.builtin)
  );

  const customRoles = computed(() =>
    roles.value.filter((role) => !role.builtin)
  );

  const isInitialized = computed(() => initialized.value);

  const needsRefresh = computed(() => !initialized.value);

  // 操作方法
  const fetchRoles = async (params?: RoleListParams) => {
    const request = ++listRequest;
    const query = JSON.stringify(params ?? {});
    if (query !== lastQuery) roles.value = [];
    initialized.value = false;
    loading.value = true;
    error.value = null;

    try {
      const response = await roleService.getRoles(params);
      if (request !== listRequest) return;

      if (response.code === 200 && response.data) {
        lastQuery = query;
        roles.value = response.data.items;
        pagination.value = response.data.pagination;
        initialized.value = true;
        lastFetchTime.value = Date.now();
      } else {
        throw new Error(response.message || "获取角色列表失败");
      }
    } catch (err) {
      if (request !== listRequest) return;
      roles.value = [];
      error.value = err instanceof Error ? err.message : "获取角色列表失败";
      console.error("获取角色列表失败:", err);
    } finally {
      if (request === listRequest) loading.value = false;
    }
  };

  const fetchRole = async (id: number) => {
    const request = ++detailRequest;
    loading.value = true;
    error.value = null;

    try {
      const response = await roleService.getRole(id);
      if (request !== detailRequest) return;

      if (response.code === 200 && response.data) {
        currentRole.value = response.data;
        return response.data;
      } else {
        throw new Error(response.message || "获取角色信息失败");
      }
    } catch (err) {
      if (request !== detailRequest) return;
      error.value = err instanceof Error ? err.message : "获取角色信息失败";
      console.error("获取角色信息失败:", err);
      throw err;
    } finally {
      if (request === detailRequest) loading.value = false;
    }
  };

  // ✅ 修正：只保留一个 createRole 定义，并带返回类型
  const createRole = async (
    data: RoleCreateParams
  ): Promise<CreateRoleWithPermsResponse> => {
    const started = generation;
    loading.value = true;
    error.value = null;

    try {
      const response = await roleService.createRole(data);

      if (response.code === 200 && response.data) {
        // 新的响应格式：{ role: Role, perm?: SetIDsResult }
        const result = "role" in response.data ? response.data : { role: response.data };
        if (started === generation) roles.value.push(result.role);
        return result;
      } else {
        throw new Error(response.message || "创建角色失败");
      }
    } catch (err) {
      error.value = err instanceof Error ? err.message : "创建角色失败";
      console.error("创建角色失败:", err);
      throw err;
    } finally {
      loading.value = false;
    }
  };

  const updateRole = async (id: number, data: RoleUpdateParams) => {
    loading.value = true;
    error.value = null;

    try {
      const response = await roleService.updateRole(id, data);

      if (response.code === 200) {
        // 更新本地状态
        const index = roles.value.findIndex((role) => role.id === id);
        if (index !== -1) {
          roles.value[index] = { ...roles.value[index], ...data };
        }

        // 如果当前角色是被更新的角色，也更新它
        if (currentRole.value?.id === id) {
          currentRole.value = { ...currentRole.value, ...data };
        }

        return true;
      } else {
        throw new Error(response.message || "更新角色失败");
      }
    } catch (err) {
      error.value = err instanceof Error ? err.message : "更新角色失败";
      throw err;
    } finally {
      loading.value = false;
    }
  };

  const deleteRole = async (id: number) => {
    loading.value = true;
    error.value = null;

    try {
      const response = await roleService.deleteRole(id);

      if (response.code === 200) {
        // 从本地状态中移除
        const index = roles.value.findIndex((role) => role.id === id);
        if (index !== -1) {
          roles.value.splice(index, 1);
        }

        // 如果删除的是当前角色，清空当前角色
        if (currentRole.value?.id === id) {
          currentRole.value = null;
        }

        // 更新分页信息
        pagination.value.total = Math.max(0, pagination.value.total - 1);

        return true;
      } else {
        throw new Error(response.message || "删除角色失败");
      }
    } catch (err) {
      error.value = err instanceof Error ? err.message : "删除角色失败";
      console.error("删除角色失败:", err);
      throw err;
    } finally {
      loading.value = false;
    }
  };

  // 确保已初始化（如果没有则自动加载）
  const ensureInitialized = async (params?: RoleListParams) => {
    if (!initialized.value || lastQuery !== JSON.stringify(params ?? {})) {
      await fetchRoles(params);
    }
  };

  // 强制刷新数据
  const forceRefresh = async (params?: RoleListParams) => {
    await fetchRoles(params);
  };

  // 重置状态
  const resetState = () => {
    generation++;
    listRequest++;
    detailRequest++;
    lastQuery = "";
    roles.value = [];
    currentRole.value = null;
    loading.value = false;
    error.value = null;
    initialized.value = false;
    lastFetchTime.value = null;
    pagination.value = {
      total: 0,
      page: 1,
      page_size: 20,
      pages: 1,
    };
  };

  // 切换租户或重新登录时立即清空，旧请求即使晚返回也不能覆盖新会话。
  watch(contextKey, resetState, { flush: "sync" });

  // 清除错误
  const clearError = () => {
    error.value = null;
  };

  return {
    // 状态
    roles,
    contextKey,
    currentRole,
    loading,
    error,
    pagination,
    initialized,
    lastFetchTime,

    // 计算属性
    systemRoles,
    tenantRoles,
    builtinRoles,
    customRoles,
    isInitialized,
    needsRefresh,

    // 方法
    fetchRoles,
    fetchRole,
    createRole,
    updateRole,
    deleteRole,
    ensureInitialized,
    forceRefresh,
    resetState,
    clearError,
  };
});
