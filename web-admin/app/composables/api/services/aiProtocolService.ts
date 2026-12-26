import { useApiClient } from "../index";
import { ApiEndpoints } from "../config";
import type { ApiResponse } from "../types/types";

export type ProtocolModality = "image" | "llm" | "vlm" | "audio_tts";
export type CompatibleProvider = "openai" | "openai_compatible";
export interface Limits {
  max_images: number;
  max_image_bytes: number;
  max_total_image_bytes: number;
  max_image_pixels: number;
}
export interface ConnectionPolicy extends Limits {
  enabled: boolean;
  name: string;
  timeout_seconds: number;
  gateway_type: string;
  allowed_protocols: string[];
  max_request_bytes: number;
  quota_profile_id?: string;
}
export interface ProbeResult {
  endpoint_reachable: boolean;
  api_key_verified: boolean;
  authentication: string;
}
export interface ConnectionData {
  auth_scheme?: "bearer" | "none";
  connection_uuid: string;
  connection_version: string;
  provider: CompatibleProvider;
  primary: boolean;
  base_url: string;
  organization: string;
  policy: ConnectionPolicy;
}
export interface ConnectionDraft extends ConnectionData {
  api_key: string;
}
export interface ConnectionView extends ConnectionData {
  has_key: boolean;
}
export interface Template {
  id: string;
  operation: "text_to_image" | "image_edit" | "chat" | "speech";
  method: "POST";
  path: string;
  content_type: string;
  fields?: Record<string, string>;
  image_field?: string;
  item_field?: string;
  preserve_order?: boolean;
  encoding?: string;
}
export interface ImageOptions extends Limits {
  input_formats: string[];
  formats: string[];
  qualities: string[];
  sizes: string[];
  max_count: number;
}
export interface Connections {
  connections: ConnectionView[];
  templates: Template[];
  image_options: ImageOptions;
  connection_defaults: ConnectionPolicy;
  quota_targets: { name: string; uuid: string }[];
}
export interface BindingScope {
  provider: CompatibleProvider;
  connection_uuid: string;
  app: string;
  modality: ProtocolModality;
}
export interface ModelPolicy extends Partial<ImageOptions> {
  protocol: string;
  edit_protocol?: string;
  transparent?: boolean;
}
export interface ModelDraft extends BindingScope {
  connection_version: string;
  version: number;
  model: string;
  enabled: boolean;
  defaults: Record<string, string | number | boolean>;
  policy: ModelPolicy;
}
export interface Binding extends ModelDraft {
  binding_uuid: string;
  model_key: string;
  discovered: boolean;
  effective: ModelPolicy;
  config_digest: string;
  reason_code?: string;
}
export type TrialKind = "text_to_image" | "image_edit" | "multi_reference";
export interface Verification {
  kind: TrialKind;
  status: string;
  verified: boolean;
  protocol: string;
  upstream_status?: number;
  latency_ms: number;
  updated_at: string;
  error_code?: string;
  task_uuid?: string;
}
export interface Candidate {
  id: string;
  label: string;
  reported_modalities?: string[];
  preset?: ModelPolicy;
}
export interface Workspace {
  catalog: {
    connection: ConnectionView;
    models: Candidate[];
    updated_at?: string;
    stale?: boolean;
    refresh_error?: string;
    bindings: Binding[];
  };
  verifications: Record<string, Verification[]>;
}
export interface Trial {
  env: string;
  kind: TrialKind;
  config_digest: string;
  binding_uuid: string;
  model_key: string;
  idempotency_key: string;
  confirm_cost: true;
  inputs: (
    | { type: "text"; content: string }
    | { type: "image_url"; url: string }
  )[];
}
export interface TrialTask {
  contract_version: 2;
  task_uuid: string;
  model_key: string;
  capability: "image_generation";
  revision: number;
  status: "queued" | "running" | "succeeded" | "failed" | "cancelled";
  error_code?: string;
  upstream_status?: number;
  assets?: { media_asset_uuid: string }[];
}
const invalid = (): never => {
  throw new Error("AI_PROTOCOL_RESPONSE_INVALID");
};
const uuid = /^[a-f\d]{8}-[a-f\d]{4}-[a-f\d]{4}-[a-f\d]{4}-[a-f\d]{12}$/i;
const validID = (value: string) => (uuid.test(value) ? value : invalid());
export function decodeTask(value: unknown, id?: string): TrialTask {
  const task = value as TrialTask;
  if (
    !task ||
    !uuid.test(task.task_uuid) ||
    (id && task.task_uuid !== id) ||
    task.contract_version !== 2 ||
    !Number.isSafeInteger(task.revision) ||
    task.revision < 1 ||
    task.capability !== "image_generation" ||
    !task.model_key ||
    !["queued", "running", "succeeded", "failed", "cancelled"].includes(
      task.status,
    )
  )
    invalid();
  return task;
}
export const isTerminal = (task: TrialTask) =>
  ["succeeded", "failed", "cancelled"].includes(task.status);

// The server emits an initial snapshot on subscribe and reports the latest revision
// on reconnect. Ignore heartbeats and release the transport on all terminal paths.
export async function consumeTrialEvents(
  stream: ReadableStream<Uint8Array>,
  id: string,
  signal: AbortSignal,
  receive: (task: TrialTask) => void,
) {
  const reader = stream.getReader(),
    decoder = new TextDecoder();
  let pending = "",
    revision = 0;
  const cancel = () => {
    void reader.cancel().catch(() => {});
  };
  signal.addEventListener("abort", cancel, { once: true });
  try {
    while (!signal.aborted) {
      const { value, done } = await reader.read();
      if (signal.aborted) return;
      if (done) break;
      pending = (pending + decoder.decode(value, { stream: true })).replace(
        /\r\n/g,
        "\n",
      );
      if (pending.length > 1024 * 1024) invalid();
      let end: number;
      while ((end = pending.indexOf("\n\n")) !== -1) {
        const frame = pending.slice(0, end);
        pending = pending.slice(end + 2);
        const lines = frame.split("\n");
        const name = lines
          .find((line) => line.startsWith("event:"))
          ?.slice(6)
          .trim();
        if (name === "error") throw new Error("AI_EVENT_ACCESS_REVOKED");
        if (name === "reconnect") throw new Error("AI_EVENT_RECONNECT");
        if (name !== "status") continue;
        const task = decodeTask(
          JSON.parse(
            lines
              .filter((line) => line.startsWith("data:"))
              .map((line) => line.slice(5))
              .join("\n"),
          ),
          id,
        );
        if (task.revision <= revision) continue;
        revision = task.revision;
        receive(task);
        if (isTerminal(task)) return;
      }
    }
    if (!signal.aborted) throw new Error("AI_EVENT_RECONNECT");
  } finally {
    signal.removeEventListener("abort", cancel);
    await reader.cancel().catch(() => {});
    reader.releaseLock();
  }
}

export function useAIProtocolService() {
  const api = useApiClient();
  const root = ApiEndpoints.ADMIN_AGENTS.PROTOCOL_CONNECTIONS,
    bindings = ApiEndpoints.ADMIN_AGENTS.MODEL_BINDINGS;
  const options = (signal: AbortSignal) => ({
    useGlobalLoading: false,
    useGlobalError: false,
    retry: 0,
    timeout: 30000,
    signal,
  });
  const unwrap = async <T>(result: Promise<ApiResponse<T>>): Promise<T> => {
    const data = (await result).data;
    if (!data) invalid();
    return data as T;
  };
  const query = (env: string, scope?: BindingScope) =>
    "?" + new URLSearchParams({ env, ...scope }).toString();
  return {
    async list(env: string, provider: CompatibleProvider, signal: AbortSignal) {
      const list = await unwrap<Connections>(
        api.get<ApiResponse<Connections>>(
          root + query(env) + "&provider=" + encodeURIComponent(provider),
          options(signal),
        ),
      );
      if (
        !Array.isArray(list.connections) ||
        !Array.isArray(list.templates) ||
        !list.connection_defaults ||
        !list.image_options
      )
        invalid();
      return list;
    },
    probe: (env: string, draft: ConnectionDraft, signal: AbortSignal) =>
      unwrap<ProbeResult>(
        api.post<ApiResponse<ProbeResult>>(
          root + "/probe" + query(env),
          draft,
          options(signal),
        ),
      ),
    saveConnection: (
      env: string,
      draft: ConnectionDraft,
      signal: AbortSignal,
    ) =>
      unwrap<ConnectionView>(
        api.put<ApiResponse<ConnectionView>>(
          root + query(env),
          draft,
          options(signal),
        ),
      ),
    async workspace(
      env: string,
      scope: BindingScope,
      refresh: boolean,
      signal: AbortSignal,
    ) {
      const data = await unwrap<Workspace>(
        refresh
          ? api.post<ApiResponse<Workspace>>(
              bindings + "/refresh" + query(env),
              scope,
              options(signal),
            )
          : api.get<ApiResponse<Workspace>>(
              bindings + query(env, scope),
              options(signal),
            ),
      );
      if (
        data.catalog?.connection?.connection_uuid !== scope.connection_uuid ||
        !Array.isArray(data.catalog?.bindings) ||
        !Array.isArray(data.catalog.models)
      )
        invalid();
      return data;
    },
    bind: (
      env: string,
      draft: ModelDraft,
      save: boolean,
      signal: AbortSignal,
    ) =>
      unwrap<Binding>(
        save
          ? api.put<ApiResponse<Binding>>(
              bindings + query(env),
              draft,
              options(signal),
            )
          : api.post<ApiResponse<Binding>>(
              bindings + "/check" + query(env),
              draft,
              options(signal),
            ),
      ),
    async submit(data: Trial, signal: AbortSignal) {
      if (!data.confirm_cost) throw new Error("AI_TRIAL_CONFIRMATION_REQUIRED");
      const result = await unwrap<TrialTask>(
        api.post<ApiResponse<TrialTask>>(bindings + "/trials", data, {
          ...options(signal),
          timeout: 120000,
        }),
      );
      if (result.model_key !== data.model_key) invalid();
      return decodeTask(result);
    },
    async task(id: string, signal: AbortSignal) {
      return decodeTask(
        await unwrap<TrialTask>(
          api.get<ApiResponse<TrialTask>>(
            "/ai/media/tasks/" + validID(id),
            options(signal),
          ),
        ),
        id,
      );
    },
    async subscribe(
      id: string,
      revision: number,
      signal: AbortSignal,
      receive: (task: TrialTask) => void,
    ) {
      const headers: Record<string, string> = { Accept: "text/event-stream" };
      if (revision > 0) headers["Last-Event-ID"] = id + ":" + revision;
      const stream = await api.get<ReadableStream<Uint8Array>>(
        "/ai/media/tasks/" + validID(id) + "/events",
        { ...options(signal), timeout: 0, headers, responseType: "stream" },
      );
      return consumeTrialEvents(stream, id, signal, receive);
    },
  };
}
