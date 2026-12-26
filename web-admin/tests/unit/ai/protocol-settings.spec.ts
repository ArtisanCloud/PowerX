import en from "../../../i18n/locales/en.json";
import zh from "../../../i18n/locales/zh.json";
import ja from "../../../i18n/locales/ja.json";
import ko from "../../../i18n/locales/ko.json";
import { describe, expect, it } from "vitest";
import {
  consumeTrialEvents,
  decodeTask,
  type Connections,
  type ConnectionView,
  type TrialTask,
} from "~/composables/api/services/aiProtocolService";
import {
  modelDraft,
  connectionDraft,
  toggleReference,
  trialKinds,
  checkTrialFiles,
  protocolError,
  trialRequestID,
} from "~/utils/ai-protocols";

const id = "11111111-1111-4111-8111-111111111111";
const policy = {
  name: "Fixture",
  enabled: true,
  gateway_type: "litellm",
  max_images: 3,
  max_image_bytes: 1024,
  max_total_image_bytes: 2048,
  max_image_pixels: 1000,
  allowed_protocols: ["generate", "edit"],
  max_request_bytes: 65536,
  timeout_seconds: 60,
};
const connection: ConnectionView = {
  connection_uuid: id,
  connection_version: "v1",
  base_url: "https://gateway.invalid",
  organization: "",
  provider: "openai",
  primary: true,
  has_key: true,
  policy,
};
const info: Connections = {
  connection_defaults: policy,
  connections: [connection],
  templates: [],
  quota_targets: [],
  image_options: {
    ...policy,
    formats: ["png"],
    input_formats: ["png"],
    qualities: ["auto"],
    sizes: ["1024x1024"],
    max_count: 1,
  },
};
const task: TrialTask = {
  task_uuid: id,
  model_key: "openai/brand/new",
  contract_version: 2,
  capability: "image_generation",
  revision: 1,
  status: "queued",
};
const frame = (task: TrialTask) =>
  `event: status\r\nid: ${id}:${task.revision}\r\ndata: ${JSON.stringify(task)}\r\n\r\n`;
const stream = (message: string) =>
  new ReadableStream<Uint8Array>({
    start(ctrl) {
      const bytes = new TextEncoder().encode(message);
      for (let i = 0; i < bytes.length; i += 5)
        ctrl.enqueue(bytes.slice(i, i + 5));
      ctrl.close();
    },
  });
describe("controlled model configuration", () => {
  it("keeps key placeholders and saved secrets out of the submitted draft", () => {
    const copy = connectionDraft(info, "openai", connection);
    expect(copy.api_key).toBe("");
    expect(copy).not.toHaveProperty("has_key");
    copy.policy.allowed_protocols.pop();
    expect(policy.allowed_protocols).toHaveLength(2);
    expect(connectionDraft(info, "openai").primary).toBe(false);
  });
  it("requires new keys by default and preserves explicit keyless connections", () => {
    expect(connectionDraft(info, "openai").auth_scheme).toBe("bearer");
    expect(connectionDraft(info, "openai_compatible").auth_scheme).toBe(
      "bearer",
    );
    const unkeyed = {
      ...connection,
      provider: "openai_compatible" as const,
      has_key: false,
    };
    expect(
      connectionDraft(info, "openai_compatible", unkeyed).auth_scheme,
    ).toBe("none");
    expect(
      connectionDraft(info, "openai_compatible", {
        ...unkeyed,
        auth_scheme: "bearer",
      }).auth_scheme,
    ).toBe("bearer");
  });
  it("keeps all locale keys and interpolation variables synchronized", () => {
    function signature(value: unknown): unknown {
      if (typeof value === "string") {
        expect(value.trim()).not.toBe("");
        return (value.match(/\{[^}]+\}/g) ?? []).sort();
      }
      return Object.fromEntries(
        Object.entries(value as Record<string, unknown>).map(([key, child]) => [
          key,
          signature(child),
        ]),
      );
    }
    const expected = signature(zh.settings.ai.protocols);
    for (const locale of [en, ja, ko]) {
      expect(signature(locale.settings.ai.protocols)).toEqual(expected);
    }
  });
  it("never enables an edit protocol by model name and only uses server ceilings", () => {
    const draft = modelDraft(
      { provider: "openai", connection_uuid: id, app: "", modality: "image" },
      connection,
      info,
      "gpt-image-2.6-flare",
    );
    expect(trialKinds(draft.policy)).toEqual([]);
    toggleReference(draft, "edit", info, connection);
    expect(trialKinds(draft.policy)).toEqual(["image_edit", "multi_reference"]);
    expect(draft.policy.max_images).toBe(3);
    const file = new File(["data"], "one.png", { type: "image/png" });
    expect(checkTrialFiles([file], draft.policy, "multi_reference")).toBe(
      "fileCount",
    );
    expect(checkTrialFiles([file, file], draft.policy, "multi_reference")).toBe(
      "",
    );
    expect(
      checkTrialFiles(
        [file],
        { ...draft.policy, max_image_bytes: 3 },
        "image_edit",
      ),
    ).toBe("fileSize");
    expect(
      checkTrialFiles(
        [file],
        { ...draft.policy, input_formats: ["jpeg"] },
        "image_edit",
      ),
    ).toBe("fileType");
    toggleReference(draft, "", info, connection);
    expect(draft.policy).not.toHaveProperty("max_images");
    expect(draft.policy).not.toHaveProperty("edit_protocol");
  });
  it("generates fresh idempotency keys and only displays safe error codes", () => {
    const one = trialRequestID();
    expect(one).toMatch(
      /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/,
    );
    expect(trialRequestID()).not.toBe(one);
    expect(
      protocolError({
        data: {
          error_code: "AI_MODEL_CONFIGURATION_INVALID",
          details: { field: "max_images" },
        },
        message: "sensitive",
      }),
    ).toEqual({ code: "AI_MODEL_CONFIGURATION_INVALID", field: "max_images" });
    expect(protocolError(new Error("secret"))).toEqual({
      code: "AI_REQUEST_FAILED",
      field: "",
    });
  });
});
describe("Media v2 task events", () => {
  it("handles split frames, duplicate revisions, keepalives and terminal status", async () => {
    const states: string[] = [];
    const feed =
      frame(task) +
      ": keepalive\n\n" +
      frame(task) +
      frame({ ...task, status: "running", revision: 3 }) +
      frame({ ...task, status: "succeeded", revision: 4 });
    await consumeTrialEvents(
      stream(feed),
      id,
      new AbortController().signal,
      (item) => states.push(item.status),
    );
    expect(states).toEqual(["queued", "running", "succeeded"]);
  });
  it("fails closed on revoked access, wrong identity or incomplete streams", async () => {
    expect(() =>
      decodeTask({ ...task, capability: "speech_synthesis" }),
    ).toThrow("AI_PROTOCOL_RESPONSE_INVALID");
    for (const [message, reason] of [
      [
        frame({ ...task, task_uuid: trialRequestID() }),
        "AI_PROTOCOL_RESPONSE_INVALID",
      ],
      ["event: error\ndata: {}\n\n", "AI_EVENT_ACCESS_REVOKED"],
      [frame(task), "AI_EVENT_RECONNECT"],
    ] as const) {
      await expect(
        consumeTrialEvents(
          stream(message),
          id,
          new AbortController().signal,
          () => {},
        ),
      ).rejects.toThrow(reason);
    }
  });
  it("releases an idle stream on session change without polling", async () => {
    let cancelled = false;
    const controller = new AbortController();
    const source = new ReadableStream<Uint8Array>({
      cancel() {
        cancelled = true;
      },
    });
    const pending = consumeTrialEvents(source, id, controller.signal, () => {});
    controller.abort();
    await pending;
    expect(cancelled).toBe(true);
  });
});
