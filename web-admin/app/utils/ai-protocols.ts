import type {
  Binding,
  BindingScope,
  Candidate,
  CompatibleProvider,
  ConnectionDraft,
  Connections,
  ConnectionView,
  Limits,
  ModelDraft,
  ModelPolicy,
  Template,
  TrialKind,
} from "~/composables/api/services/aiProtocolService";

export const mib = 1024 * 1024;
export function copyProtocolValue<T>(value: T): T {
  return JSON.parse(JSON.stringify(value));
}
export function connectionDraft(
  info: Connections,
  provider: CompatibleProvider,
  view?: ConnectionView,
): ConnectionDraft {
  const primary = view?.primary ?? !info.connections.some((c) => c.primary);
  return {
    connection_uuid: view?.connection_uuid ?? "",
    connection_version: view?.connection_version ?? "",
    primary,
    provider,
    auth_scheme:
      view?.auth_scheme ??
      (view && provider === "openai_compatible" && !view.has_key
        ? "none"
        : "bearer"),
    api_key: "",
    organization: view?.organization ?? "",
    base_url:
      view?.base_url ??
      (provider === "openai" ? "https://api.openai.com/v1" : ""),
    policy: copyProtocolValue(
      view?.policy ?? {
        ...info.connection_defaults,
        gateway_type: provider === "openai" ? "openai" : "compatible",
      },
    ),
  };
}
export const allowedTemplates = (
  info: Connections,
  connection: ConnectionView,
  operation: Template["operation"],
) =>
  info.templates.filter(
    (t) =>
      t.operation === operation &&
      connection.policy.allowed_protocols.includes(t.id),
  );

export function pickImageLimits(connection: Limits): Limits {
  return {
    max_images: Math.min(8, connection.max_images),
    max_image_bytes: connection.max_image_bytes,
    max_total_image_bytes: connection.max_total_image_bytes,
    max_image_pixels: connection.max_image_pixels,
  };
}
export function modelDraft(
  scope: BindingScope,
  connection: ConnectionView,
  info: Connections,
  id: string,
  saved?: Binding,
  candidate?: Candidate,
): ModelDraft {
  let policy: ModelPolicy = { protocol: "" };
  if (saved) policy = copyProtocolValue(saved.policy);
  else if (scope.modality === "image") {
    if (candidate?.preset) policy = copyProtocolValue(candidate.preset);
    else
      policy = {
        protocol: "",
        formats: [...info.image_options.formats],
        qualities: ["auto", "low", "medium", "high"].filter((v) =>
          info.image_options.qualities.includes(v),
        ),
        sizes: info.image_options.sizes.filter((v) => v === "1024x1024"),
        max_count: 1,
      };
  } else {
    policy.protocol =
      allowedTemplates(
        info,
        connection,
        scope.modality === "audio_tts" ? "speech" : "chat",
      )[0]?.id ?? "";
  }
  return {
    ...scope,
    model: id,
    enabled: saved?.enabled ?? true,
    connection_version: connection.connection_version,
    version: saved?.version ?? 0,
    defaults: copyProtocolValue(saved?.defaults ?? {}),
    policy,
  };
}
export function toggleReference(
  draft: ModelDraft,
  edit: string,
  info: Connections,
  connection: ConnectionView,
) {
  const p = draft.policy;
  if (edit) {
    if (!p.edit_protocol)
      Object.assign(p, pickImageLimits(connection.policy), {
        input_formats: [...info.image_options.input_formats],
      });
    p.edit_protocol = edit;
  } else {
    delete p.edit_protocol;
    delete p.input_formats;
    delete p.max_images;
    delete p.max_image_bytes;
    delete p.max_total_image_bytes;
    delete p.max_image_pixels;
  }
}
export const trialKinds = (p: ModelPolicy) => {
  const kinds: TrialKind[] = [];
  if (p.protocol) kinds.push("text_to_image");
  if (p.edit_protocol) {
    kinds.push("image_edit");
    if ((p.max_images ?? 0) > 1) kinds.push("multi_reference");
  }
  return kinds;
};
export function protocolError(error: unknown) {
  const e = error as {
    data?: any;
    response?: { _data?: any };
    message?: string;
  };
  const body = e?.data ?? e?.response?._data;
  const code =
    String(
      body?.reason_code ||
        body?.error_code ||
        body?.message ||
        e?.message ||
        "",
    ).match(/\bAI_[A-Z0-9_]{1,80}\b/)?.[0] ?? "AI_REQUEST_FAILED";
  const name = String(body?.details?.field ?? body?.details?.parameter ?? "");
  return { code, field: /^[a-z_]{1,40}$/.test(name) ? name : "" };
}

export function checkTrialFiles(
  files: File[],
  policy: ModelPolicy,
  kind: TrialKind,
): string {
  if (kind === "text_to_image") return "";
  if (
    !files.length ||
    (kind === "image_edit" && files.length !== 1) ||
    (kind === "multi_reference" && files.length < 2) ||
    files.length > (policy.max_images ?? 0)
  )
    return "fileCount";
  if (
    files.some(
      (f) =>
        !f.type.startsWith("image/") ||
        !policy.input_formats?.includes(f.type.slice(6)),
    )
  )
    return "fileType";
  if (
    files.some((f) => !f.size || f.size > (policy.max_image_bytes ?? 0)) ||
    files.reduce((a, f) => a + f.size, 0) > (policy.max_total_image_bytes ?? 0)
  )
    return "fileSize";
  return "";
}
export function readTrialFile(
  file: File,
  signal: AbortSignal,
): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    const abort = () => reader.abort();
    if (signal.aborted) {
      reject(new Error("AI_INPUT_INVALID"));
      return;
    }
    signal.addEventListener("abort", abort, { once: true });
    reader.onloadend = () => {
      signal.removeEventListener("abort", abort);
      if (typeof reader.result === "string" && !signal.aborted)
        resolve(reader.result);
      else reject(new Error("AI_INPUT_INVALID"));
    };
    reader.readAsDataURL(file);
  });
}

// crypto.randomUUID is unavailable on some HTTP development hosts.
export function trialRequestID() {
  const random = crypto.getRandomValues(new Uint8Array(16));
  random[6] = (random[6]! & 15) | 64;
  random[8] = (random[8]! & 63) | 128;
  return Array.from(
    random,
    (n, i) =>
      ([4, 6, 8, 10].includes(i) ? "-" : "") + n.toString(16).padStart(2, "0"),
  ).join("");
}
