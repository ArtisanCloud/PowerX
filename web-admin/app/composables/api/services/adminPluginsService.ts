import type { PluginInstallTask } from "~/utils/plugin-install-task";
import { useApiClient } from "../index";
import type { InstallInspection } from '~/utils/plugin-install-recovery';

export interface PluginProviderIdentity { id: string; authority: string }

export interface PluginInstallOrigin {
  type: 'local' | 'marketplace' | 'unknown';
  source_id?: string;
  channel?: string;
  sha256?: string;
  purchase_required?: boolean;
}

export type AdminPluginItem = {
  slug?: string;
  category?: string;
  installs?: number;
  downloadCount?: number;
  install_origin?: PluginInstallOrigin;
  provider?: PluginProviderIdentity;
  revision?: string;
  state?: string;
  id: string;
  name?: string;
  menus?: { title: string }[];
  version?: string;
  description?: string;
  author?: string;
  icon?: string;
  tags?: string[];
  isSystemInstalled?: boolean;
  isSystemEnabled?: boolean;
  systemStatus?: string;
  tenantEnabled?: boolean;
  tenantStatus?: string;
  purchase_required?: boolean;
  tenantInstance?: TenantPluginInstance | null;
};

export type TenantPluginInstance = {
  tenant_uuid: string;
  plugin_id: string;
  version: string;
  enabled: boolean;
  status?: string;
  drain_job_id?: string;
  config?: Record<string, unknown> & { client_id?: string };
  client_id?: string;
  clientId?: string;
  isEnabled?: boolean;
};

interface TenantCredentials {
  client_id?: string;
  clientId?: string;
  client_secret?: string;
  secret?: string;
  instance?: TenantPluginInstance;
}

export interface DrainBlocker {
  id?: number | string;
  task_id?: string;
  subscriber_id?: string;
  topic?: string;
  status?: string;
  error_message?: string;
  uuid?: string;
  name?: string;
  next_run_at?: string;
}

export interface DrainSummary {
  event_tasks?: DrainBlocker[];
  scheduler_jobs?: DrainBlocker[];
  event_task_count?: number;
  scheduler_job_count?: number;
}

export interface PluginDrainJob {
  id?: number | string;
  job_id?: string;
  plugin_id?: string;
  version?: string;
  status?: string;
  affected_tenant_count?: number;
  drained_tenant_count?: number;
  last_blocker_summary?: DrainSummary;
  LastBlockerSummary?: DrainSummary;
  last_blocker_json?: string | DrainSummary;
  LastBlockerJSON?: string | DrainSummary;
}

interface BlockerPage {
  items?: DrainBlocker[];
  pagination?: { total?: number; page?: number; page_size?: number; pageSize?: number };
}

type DrainList = PluginDrainJob[] | {
  items?: PluginDrainJob[];
  data?: { items?: PluginDrainJob[] };
};

type ResponseBody<T> = T | { data: T };
type PluginList<T> = T[] | { items?: T[]; list?: T[]; plugins?: T[] };
type VersionEntry = string | { version: string };
interface PluginStatus {
  state?: string;
  status?: string;
  version?: string;
  enabled?: boolean;
  isSystemEnabled?: boolean;
  availableVersions?: VersionEntry[];
  versions?: VersionEntry[];
  releases?: VersionEntry[];
}

function unwrap<T>(response: ResponseBody<T>): T {
  return response && typeof response === 'object' && 'data' in response
    ? response.data
    : response;
}

function listItems<T>(response: ResponseBody<PluginList<T>>): T[] {
  const data = unwrap(response);
  if (Array.isArray(data)) return data;
  for (const items of [data?.items, data?.list, data?.plugins]) {
    if (Array.isArray(items)) return items;
  }
  return [];
}

export const useAdminPluginsService = () => {
  const api = useApiClient();
  const base = "/admin/plugins";
  const listTenantInstances = async (): Promise<TenantPluginInstance[]> =>
    listItems(await api.get<ResponseBody<PluginList<TenantPluginInstance>>>(`${base}/tenant-instances`));

  return {
    createInstallation: async (input: Record<string, unknown>, signal?: AbortSignal): Promise<PluginInstallTask> =>
      unwrap(await api.post<ResponseBody<PluginInstallTask>>(`${base}/installations`, input, { signal, useGlobalLoading: false, useGlobalError: false })),
    uploadInstallation: async (id: string, body: FormData, signal: AbortSignal): Promise<PluginInstallTask> =>
      unwrap(await api.put<ResponseBody<PluginInstallTask>>(`${base}/installations/${encodeURIComponent(id)}/package`, body, { signal, timeout: 0, useGlobalLoading: false, useGlobalError: false })),
    getInstallationTask: async (id: string, signal?: AbortSignal): Promise<PluginInstallTask> =>
      unwrap(await api.get<ResponseBody<PluginInstallTask>>(`${base}/installations/${encodeURIComponent(id)}`, { signal, useGlobalLoading: false, useGlobalError: false })),
    listInstallationTasks: async (signal?: AbortSignal): Promise<PluginInstallTask[]> =>
      listItems(await api.get<ResponseBody<PluginList<PluginInstallTask>>>(`${base}/installations`, { signal, useGlobalLoading: false, useGlobalError: false })),
    discardInstallationSource: async (id: string, signal?: AbortSignal): Promise<PluginInstallTask> =>
      unwrap(await api.delete<ResponseBody<PluginInstallTask>>(`${base}/installations/${encodeURIComponent(id)}/source`, { signal, useGlobalLoading: false, useGlobalError: false })),
    installationEvents: (id: string, signal: AbortSignal) => api.stream(`${base}/installations/${encodeURIComponent(id)}/events`, signal),
    // 兼容旧版直返数组，以及不同版本的分页字段。
    getMarketplace: async (): Promise<AdminPluginItem[]> =>
      listItems(await api.get<ResponseBody<PluginList<AdminPluginItem>>>(`${base}/marketplace/plugins`)),
    list: async (): Promise<AdminPluginItem[]> =>
      listItems(await api.get<ResponseBody<PluginList<AdminPluginItem>>>(`${base}/`)),

    // 系统启用/停用（启用可能耗时，单独放宽超时时间）
    enable: (id: string, expected?: { expected_version: string; expected_revision: string }) =>
      api.post(`${base}/${encodeURIComponent(id)}/enable`, expected, {
        timeout: 120000, // 120s 防止启动耗时导致超时
        retry: 0,
      }),
    inspectInstallation: async (id: string, signal?: AbortSignal): Promise<InstallInspection> => {
      const data = unwrap(await api.get<ResponseBody<InstallInspection>>(`${base}/${encodeURIComponent(id)}/tenant_config`, { signal, retry: 0, useGlobalLoading: false }));
      if (!data || data.plugin_id !== id || !data.installation || typeof data.installation.ready !== 'boolean') throw new Error('PLUGIN_INSTALL_STATE_INVALID');
      return data;
    },
    disable: (id: string) =>
      api.post(`${base}/${encodeURIComponent(id)}/disable`, undefined, {
        timeout: 120000,
      }),

    // 安装（从 URL）
    installFromUrl: (payload: { url: string; sha256?: string; enable?: boolean; force?: boolean; expected_revision?: string; confirm_legacy_provider?: boolean; metadata?: Record<string, unknown> }) =>
      api.post(`${base}/install/url`, payload, {
        timeout: 120000, // 构建/解压/启用可能超过默认 30s
        retry: 0,
      }),

    // 本地安装（文件上传）
    installFromLocal: (formData: FormData) =>
      api.upload(`${base}/install/local`, formData, {
        timeout: 120000, // 大包上传 + 安装流程可能超过默认 30s
        retry: 0,
      }),

    // 卸载（可扩展 purge 等参数）
    uninstall: async (id: string, payload?: Record<string, unknown>) =>
      unwrap(
        await api.post<ResponseBody<{ id?: string; version?: string; purge?: boolean }>>(
          `${base}/${encodeURIComponent(id)}/uninstall`,
          payload || {},
          { timeout: 120000 } // 卸载可能较慢，放宽超时
        )
      ),

    createDrainJob: async (id: string, payload?: { version?: string; reason?: string; mode?: string }) =>
      unwrap(
        await api.post<ResponseBody<PluginDrainJob & { job?: PluginDrainJob }>>(
          `${base}/${encodeURIComponent(id)}/drain`,
          payload || {},
          { timeout: 120000 }
        )
      ),
    listDrainJobs: async (id: string, params?: Record<string, unknown>) =>
      unwrap(await api.get<ResponseBody<DrainList>>(`${base}/${encodeURIComponent(id)}/drain`, { params })),
    refreshDrainJob: async (jobId: string) =>
      unwrap(await api.post<unknown>(`${base}/drain/${encodeURIComponent(jobId)}/refresh`, {}, { timeout: 120000 })),
    listDrainBlockers: async (
      id: string,
      params?: { kind?: "event_task" | "scheduler_job"; page?: number; page_size?: number }
    ) =>
      unwrap(await api.get<ResponseBody<BlockerPage>>(`${base}/${encodeURIComponent(id)}/drain/blockers`, { params })),
    cancelDrainBlockers: async (id: string, payload?: { reason?: string; event_task_ids?: number[]; scheduler_job_uuids?: string[] }) =>
      unwrap(
        await api.post<ResponseBody<{ cancelled_event_tasks?: number; cancelled_scheduler_jobs?: number }>>(
          `${base}/${encodeURIComponent(id)}/drain/cancel_blockers`,
          payload || {},
          { timeout: 120000 }
        )
      ),

    // 运行状态/日志
    status: async (id: string) => unwrap(await api.get<ResponseBody<PluginStatus | string>>(`${base}/${encodeURIComponent(id)}/status`)),
    logs: async (id: string, params?: Record<string, unknown>) => unwrap(await api.get<unknown>(`${base}/${encodeURIComponent(id)}/logs`, { params })),

    // 重启与切换版本
    restart: async (id: string) => unwrap(await api.post<unknown>(`${base}/${encodeURIComponent(id)}/restart`)),
    switchVersion: async (id: string, version: string, payload?: Record<string, unknown>) =>
      unwrap(await api.post<unknown>(`${base}/${encodeURIComponent(id)}/switch_version`, { version, ...(payload || {}) })),

    // 租户级
    listTenantInstances,
    getTenantConfig: async (id: string) => {
      const rows = await listTenantInstances();
      return rows.find((row: TenantPluginInstance) => row.plugin_id === id) || null;
    },
    setTenantEnabled: async (id: string, enabled: boolean) => {
      const endpoint = enabled ? "enable" : "disable";
      return unwrap(await api.post<ResponseBody<TenantCredentials>>(`${base}/tenant-instances/${encodeURIComponent(id)}/${endpoint}`, {}));
    },
    getCredentials: async (id: string) => unwrap(await api.get<unknown>(`${base}/${encodeURIComponent(id)}/credentials`)),
    rotateCredentials: async (id: string) => unwrap(await api.post<ResponseBody<TenantCredentials>>(`${base}/${encodeURIComponent(id)}/credentials/rotate`)),
    deleteTenantConfig: (id: string) => api.delete(`${base}/${encodeURIComponent(id)}/tenant_config`),
  };
};
