import { describe, expect, it } from "vitest";
import { logDriverOptions } from "../../../app/components/monitor/logDrivers";
import type { MonitorLogConfig } from "../../../app/composables/api/services/monitorService";

describe("log sources", () => {
  it("does not offer unconfigured sources while loading", () => {
    expect(logDriverOptions(null)).toEqual(["auto"]);
  });
  it("uses server order without duplicates and supports legacy configuration", () => {
    const config = { driver: "journald", output_channels: ["journald", "otlp", "loki", "journald"] } as MonitorLogConfig;
    expect(logDriverOptions(config)).toEqual(["auto", "journald", "otlp", "loki"]);
    expect(logDriverOptions({ ...config, output_channels: undefined })).toEqual(["auto", "journald"]);
  });
});
