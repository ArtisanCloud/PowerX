import type { MonitorLogConfig } from "../../composables/api/services/monitorService";

export function logDriverOptions(config?: MonitorLogConfig | null) {
  const channels = config?.output_channels?.length
    ? config.output_channels
    : config?.driver ? [config.driver] : [];
  return [...new Set(["auto", ...channels])];
}

export const invocationLabels: Record<string, string> = {
  authorization_baseline: "权限基线",
  identity_context: "身份查询",
  taskqueue: "任务队列",
  other: "其他调用",
};
