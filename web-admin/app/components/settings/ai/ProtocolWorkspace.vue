<template>
  <div
    class="grid min-w-0 gap-5 lg:grid-cols-4"
    data-testid="protocol-workspace"
  >
    <aside
      class="min-w-0 space-y-4 rounded-xl border border-default bg-default p-4 lg:self-start"
    >
      <UFormField :label="tr('env')"
        ><USelect
          :model-value="env"
          :items="envOptions"
          :disabled="!!busy"
          class="w-full"
          @update:model-value="emit('env', String($event))"
      /></UFormField>
      <UFormField :label="tr('provider')"
        ><USelect
          :model-value="provider"
          :items="providers"
          :disabled="!!busy"
          class="w-full"
          data-testid="protocol-provider"
          @update:model-value="switchProvider($event as CompatibleProvider)"
      /></UFormField>
      <UFormField v-if="info" :label="tr('connection')">
        <USelect
          :model-value="connection?.connection_uuid || 'new'"
          :items="connectionItems"
          :disabled="!!busy"
          class="w-full"
          data-testid="protocol-connection"
          @update:model-value="chooseConnection(String($event))"
        />
      </UFormField>
      <div class="border-t border-default pt-3">
        <nav :aria-label="tr('title')" class="flex flex-wrap gap-1 lg:flex-col">
          <button
            v-for="page in pages"
            :key="page.id"
            type="button"
            :aria-current="section === page.id ? 'page' : undefined"
            :disabled="!page.available || !!busy"
            :data-testid="'protocol-tab-' + page.id"
            class="flex items-center gap-2 rounded-md px-3 py-2.5 text-left text-sm font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-40"
            :class="
              section === page.id
                ? 'bg-primary/10 text-primary'
                : 'text-muted hover:bg-elevated hover:text-default'
            "
            @click="go(page.id)"
          >
            <UIcon :name="page.icon" class="size-4 shrink-0" />{{ tr(page.id) }}
            <span
              v-if="
                (page.id === 'connection' && connectionDirty) ||
                (page.id === 'abilities' && bindingDirty)
              "
              :title="tr('unsaved')"
              class="ml-auto size-1.5 rounded-full bg-warning"
            />
          </button>
        </nav>
      </div>
      <div v-if="connection" class="space-y-2 text-xs text-muted">
        <p class="truncate" :title="connection.base_url">
          {{ connection.base_url }}
        </p>
        <UBadge
          :color="connection.policy.enabled ? 'success' : 'neutral'"
          variant="soft"
          >{{ tr(connection.policy.enabled ? "enabled" : "disabled") }}</UBadge
        >
        <UBadge
          v-if="connection.primary"
          class="ml-2"
          color="neutral"
          variant="outline"
          >{{ tr("primary") }}</UBadge
        >
      </div>
      <UButton
        v-if="info && connection"
        class="w-full"
        variant="outline"
        icon="i-heroicons-plus"
        :disabled="!!busy"
        data-testid="connection-new"
        @click="chooseConnection('new')"
        >{{ tr("newConnection") }}</UButton
      >
    </aside>
    <section
      class="min-w-0 space-y-5 rounded-xl border border-default bg-default p-4 sm:p-6 lg:col-span-3 lg:self-start"
    >
      <div v-if="!info && busy" class="space-y-4" role="status">
        <USkeleton class="h-6 w-1/4" /><USkeleton class="h-32 w-full" />
        <p class="text-sm text-muted">{{ tr("loading") }}</p>
      </div>
      <UAlert
        v-if="error"
        color="error"
        variant="soft"
        :title="error"
        icon="i-heroicons-exclamation-circle"
        role="alert"
        data-testid="protocol-error"
      >
        <template #actions
          ><UButton
            size="sm"
            variant="outline"
            :disabled="!!busy"
            @click="reload"
            >{{ tr("reload") }}</UButton
          ></template
        >
      </UAlert>
      <UAlert
        v-else-if="notice"
        color="success"
        variant="soft"
        :title="notice"
        icon="i-heroicons-check-circle"
        data-testid="protocol-notice"
      />
      <template v-if="info && draftConnection">
        <fieldset
          v-show="section === 'connection'"
          :disabled="!!busy"
          class="min-w-0"
        >
          <ProtocolConnectionForm
            :key="connection?.connection_uuid || provider"
            :draft="draftConnection"
            :info="info"
            :saved="connection"
            :busy="busy"
            @probe="probe"
            @save="saveConnection"
          />
        </fieldset>
        <div
          v-if="connection"
          v-show="section !== 'connection'"
          class="space-y-5"
        >
          <UAlert
            v-if="connectionDirty"
            color="warning"
            variant="soft"
            :title="tr('connectionDirty')"
          />
          <div class="space-y-3 border-b border-default pb-5">
            <div class="flex flex-wrap items-end gap-3">
              <UFormField class="w-full sm:w-40" :label="tr('purpose')">
                <USelect
                  class="w-full"
                  :model-value="modality"
                  :items="modalities"
                  :disabled="!!busy"
                  data-testid="protocol-modality"
                  @update:model-value="
                    switchModality($event as ProtocolModality)
                  "
                />
              </UFormField>
              <UFormField class="w-full min-w-0 sm:flex-1" :label="tr('model')">
                <USelectMenu
                  :model-value="model || undefined"
                  :items="modelItems"
                  value-key="value"
                  :search-input="{ placeholder: tr('search') }"
                  class="w-full"
                  :placeholder="tr('selectModel')"
                  :disabled="!!busy || !modelItems.length"
                  data-testid="protocol-model"
                  @update:model-value="pickModel(String($event))"
                />
              </UFormField>
              <UButton
                icon="i-heroicons-arrow-path"
                variant="outline"
                :loading="busy === 'refresh'"
                :disabled="
                  !!busy || !connection.policy.enabled || connectionDirty
                "
                data-testid="protocol-refresh"
                @click="loadCatalog(true)"
                >{{ tr("refresh") }}</UButton
              >
            </div>
            <div class="flex flex-wrap items-center gap-2 text-xs text-muted">
              <span v-if="workspace?.catalog.updated_at">{{
                tr("updated", {
                  count: workspace.catalog.models.length,
                  time: formatTime(workspace.catalog.updated_at),
                })
              }}</span>
              <UBadge v-if="candidate" color="info" variant="soft">{{
                tr("discovered")
              }}</UBadge>
              <UBadge
                v-if="saved"
                :color="saved.enabled ? 'success' : 'neutral'"
                variant="soft"
                >{{ tr(saved.enabled ? "configured" : "disabled") }} · v{{
                  saved.version
                }}</UBadge
              >
              <UBadge v-if="candidate?.preset && !saved" variant="outline">{{
                tr("preset")
              }}</UBadge>
              <UBadge v-if="bindingDirty" color="warning" variant="subtle">{{
                tr("unsaved")
              }}</UBadge>
            </div>
            <p
              v-if="workspace?.catalog.stale"
              role="status"
              class="text-sm text-warning"
              data-testid="protocol-catalog-stale"
            >
              {{ $t("settings.ai.onlineModels.stale", { time: formatTime(workspace.catalog.updated_at || "") }) }}
            </p>
            <p v-if="saved?.reason_code" class="break-all text-sm text-warning">
              {{ errorText(new Error(saved.reason_code)) }}
            </p>
          </div>
          <p v-if="!draft" class="py-10 text-center text-sm text-muted">
            {{
              tr(
                busy
                  ? "loading"
                  : !connection.policy.enabled
                    ? "disabledHint"
                    : modelItems.length
                      ? "selectModel"
                      : "empty",
              )
            }}
          </p>
          <template v-if="draft">
            <fieldset
              v-if="section === 'abilities' || section === 'limits'"
              :disabled="!!busy"
              class="min-w-0 space-y-5"
            >
              <ProtocolModelForm
                :info="info"
                :connection="connection"
                :draft="draft"
                :section="section"
              />
              <div
                v-if="effective?.edit_protocol"
                class="rounded-lg bg-elevated/60 p-3 text-xs leading-relaxed text-muted"
                data-testid="protocol-effective"
              >
                <p class="font-medium text-default">{{ tr("effective") }}</p>
                {{
                  tr("fileHint", {
                    count: effective.max_images ?? 0,
                    each: ((effective.max_image_bytes ?? 0) / mib).toFixed(2),
                    total: (
                      (effective.max_total_image_bytes ?? 0) / mib
                    ).toFixed(2),
                  })
                }}
                · {{ effective.max_image_pixels }} px
              </div>
              <div
                class="flex flex-wrap items-center justify-end gap-2 border-t border-default pt-4"
              >
                <UButton
                  variant="ghost"
                  class="mr-auto"
                  :disabled="!!busy"
                  @click="resetModel"
                  >{{ tr("reset") }}</UButton
                >
                <UButton
                  variant="outline"
                  :disabled="!canCheck || !!busy"
                  :loading="busy === 'check'"
                  data-testid="protocol-check"
                  @click="bind(false)"
                  >{{ tr("check") }}</UButton
                >
                <UButton
                  icon="i-heroicons-check"
                  :disabled="!canCheck || !!busy || !bindingDirty"
                  :loading="busy === 'save'"
                  data-testid="protocol-save"
                  @click="bind(true)"
                  >{{ tr("saveBinding") }}</UButton
                >
              </div>
            </fieldset>
            <ImageTrialPanel
              v-if="saved && modality === 'image'"
              v-show="section === 'verification'"
              :key="saved.binding_uuid + saved.config_digest"
              :binding="saved"
              :env="env"
              :connection-name="connection.policy.name"
              :blocked="
                bindingDirty ||
                connectionDirty ||
                !saved.enabled ||
                !!saved.reason_code ||
                !!busy
              "
              :history-items="
                workspace?.verifications?.[saved.binding_uuid] || []
              "
              @sync="syncVerification"
            />
          </template>
        </div>
      </template>
    </section>
  </div>
</template>
<script setup lang="ts">
import {
  computed,
  ref,
  shallowRef,
  watch,
  onBeforeUnmount,
  onMounted,
} from "vue";
import type {
  Binding,
  ModelDraft,
  CompatibleProvider,
  ProtocolModality,
  ConnectionDraft,
  BindingScope,
  Connections,
  Workspace,
} from "~/composables/api/services/aiProtocolService";
import { useAIProtocolService } from "~/composables/api/services/aiProtocolService";
import {
  connectionDraft,
  modelDraft,
  copyProtocolValue,
  mib,
} from "~/utils/ai-protocols";
import { useProtocolLabels } from "~/composables/useProtocolLabels";
import ProtocolConnectionForm from "./ProtocolConnectionForm.vue";
import ProtocolModelForm from "./ProtocolModelForm.vue";
import ImageTrialPanel from "./ImageTrialPanel.vue";
type Section = "connection" | "abilities" | "limits" | "verification";
const props = defineProps<{
  env: string;
  envOptions: { label: string; value: string }[];
  initialProvider: string;
  initialModality: string;
  initialModel: string;
}>();
const emit = defineEmits<{ env: [value: string]; changed: [] }>();
const { tr, errorText, formatTime } = useProtocolLabels();
const api = useAIProtocolService();
const controller = new AbortController();
const { signal } = controller;
const providers = [
  { value: "openai", label: "OpenAI" },
  { value: "openai_compatible", label: "OpenAI Compatible" },
];
const provider = ref<CompatibleProvider>(
  props.initialProvider === "openai_compatible"
    ? "openai_compatible"
    : "openai",
);
const modalities = computed(() =>
  ["image", "llm", "vlm", "audio_tts"].map((value) => ({
    value,
    label: tr(value),
  })),
);
const modality = ref<ProtocolModality>(
  (modalities.value.some((m) => m.value === props.initialModality)
    ? props.initialModality
    : "image") as ProtocolModality,
);
const section = ref<Section>("connection");
const info = shallowRef<Connections>();
const draftConnection = ref<ConnectionDraft>();
const connection = computed(() =>
  info.value?.connections.find(
    (c) => c.connection_uuid === draftConnection.value?.connection_uuid,
  ),
);
const workspace = shallowRef<Workspace>();
const model = ref("");
const draft = ref<ModelDraft>();
const checked = shallowRef<Binding>();
const busy = ref(""),
  error = ref(""),
  notice = ref("");
const connectionBaseline = ref(""),
  bindingBaseline = ref("");
const connectionDirty = computed(
  () =>
    !!draftConnection.value &&
    JSON.stringify(draftConnection.value) !== connectionBaseline.value,
);
const bindingDirty = computed(
  () =>
    !!draft.value &&
    (!saved.value || JSON.stringify(draft.value) !== bindingBaseline.value),
);
const saved = computed(() =>
  workspace.value?.catalog.bindings.find((b) => b.model === model.value),
);
const candidate = computed(() =>
  workspace.value?.catalog.models.find((m) => m.id === model.value),
);
const effective = computed(
  () =>
    checked.value?.effective ??
    (!bindingDirty.value ? saved.value?.effective : undefined),
);
const canCheck = computed(
  () =>
    !!connection.value?.policy.enabled &&
    !connectionDirty.value &&
    !!draft.value &&
    (!!draft.value.policy.protocol || !!draft.value.policy.edit_protocol),
);
const connectionItems = computed(() => [
  ...(info.value?.connections.map((c) => ({
    label: c.policy.name + (c.primary ? " · " + tr("primary") : ""),
    value: c.connection_uuid,
  })) ?? []),
  { label: "+ " + tr("newConnection"), value: "new" },
]);
const modelItems = computed(() => {
  const online = new Set(workspace.value?.catalog.models.map((m) => m.id) ?? []);
  // Preserve access to saved bindings for disabling/review. Never offer them as discoveries.
  const saved = workspace.value?.catalog.bindings.map((b) => b.model) ?? [];
  return Array.from(new Set([...saved, ...online])).map((value) => ({
    value,
    label: online.has(value) ? value : tr("missingModel", { model: value }),
  }));
});
const pages = computed(() => {
  const all: { id: Section; icon: string; available: boolean }[] = [
    { id: "connection", icon: "i-heroicons-link", available: true },
    {
      id: "abilities",
      icon: "i-heroicons-cube",
      available: !!connection.value,
    },
    {
      id: "limits",
      icon: "i-heroicons-adjustments-horizontal",
      available: !!draft.value,
    },
  ];
  if (modality.value === "image")
    all.push({
      id: "verification",
      icon: "i-heroicons-check-badge",
      available: !!saved.value,
    });
  return all;
});
function scope(): BindingScope {
  return {
    provider: provider.value,
    modality: modality.value,
    app: "",
    connection_uuid: connection.value!.connection_uuid,
  };
}
function feedback() {
  notice.value = "";
  error.value = "";
}
watch(
  [draftConnection, draft],
  () => {
    feedback();
    checked.value = undefined;
  },
  { deep: true, flush: "sync" },
);
function go(next: Section) {
  section.value = next;
  feedback();
}
async function execute(name: string, work: () => Promise<void>) {
  if (busy.value || signal.aborted) return;
  busy.value = name;
  feedback();
  try {
    await work();
  } catch (err) {
    if (!signal.aborted) error.value = errorText(err);
  } finally {
    busy.value = "";
  }
}
// In-memory only. The parent re-keys this component on environment, tenant or login changes.
// Never store credentials, image files or a trial request in this cache.
const drafts = new Map<string, ModelDraft>();
function draftKey(d: ModelDraft) {
  return JSON.stringify([
    d.provider,
    d.connection_uuid,
    d.connection_version,
    d.app,
    d.modality,
    d.model,
    d.version,
  ]);
}
function rememberModel() {
  const value = draft.value;
  if (!value) return;
  const key = draftKey(value);
  drafts.delete(key);
  if (JSON.stringify(value) !== bindingBaseline.value)
    drafts.set(key, copyProtocolValue(value));
}
function resetModel() {
  if (draft.value) drafts.delete(draftKey(draft.value));
  if (!model.value || !connection.value || !info.value) {
    draft.value = undefined;
    return;
  }
  draft.value = modelDraft(
    scope(),
    connection.value,
    info.value,
    model.value,
    saved.value,
    candidate.value,
  );
  bindingBaseline.value = JSON.stringify(draft.value);
}
function pickModel(id: string) {
  rememberModel();
  draft.value = undefined;
  model.value = id;
  resetModel();
  if (draft.value) {
    const restored = drafts.get(draftKey(draft.value));
    if (restored) draft.value = copyProtocolValue(restored);
  }
  if (!saved.value && section.value === "verification")
    section.value = "abilities";
}
async function readCatalog(refresh = false, prefer = "") {
  const next = await api.workspace(props.env, scope(), refresh, signal);
  if (signal.aborted) return;
  if (
    next.catalog.connection.connection_version !==
    connection.value?.connection_version
  )
    throw new Error("AI_CONNECTION_VERSION_CONFLICT");
  const keep = !!model.value && !!draft.value && bindingDirty.value;
  const previous = saved.value;
  workspace.value = next;
  if (keep) {
    if (previous?.version !== saved.value?.version)
      throw new Error("AI_BINDING_VERSION_CONFLICT");
    return;
  }
  const match = modelItems.value.find(
    (x) => x.value === (prefer || model.value),
  );
  pickModel(
    match?.value ??
      next.catalog.bindings[0]?.model ??
      (modelItems.value.length === 1 ? modelItems.value[0]!.value : ""),
  );
}
function loadCatalog(refresh: boolean) {
  return execute(refresh ? "refresh" : "read", async () => {
    await readCatalog(refresh);
    if (refresh)
      notice.value = tr("refreshed", {
        count: workspace.value?.catalog.models.length ?? 0,
      });
  });
}
async function selectConnection(id: string, prefer = "") {
  if (!info.value) return;
  rememberModel();
  const view = info.value.connections.find((c) => c.connection_uuid === id);
  draftConnection.value = connectionDraft(info.value, provider.value, view);
  connectionBaseline.value = JSON.stringify(draftConnection.value);
  workspace.value = undefined;
  model.value = "";
  draft.value = undefined;
  section.value = view ? "abilities" : "connection";
  if (view) await readCatalog(false, prefer);
}
function chooseConnection(id: string) {
  return execute("read", () => selectConnection(id));
}
async function init(initial = false) {
  await execute("list", async () => {
    const id = draftConnection.value?.connection_uuid;
    const prefer = initial ? props.initialModel : model.value;
    const list = await api.list(props.env, provider.value, signal);
    if (signal.aborted) return;
    info.value = list;
    const current =
      list.connections.find((c) => c.connection_uuid === id) ??
      list.connections.find((c) => c.primary) ??
      list.connections[0];
    await selectConnection(current?.connection_uuid ?? "new", prefer);
  });
}
function switchProvider(next: CompatibleProvider) {
  if (provider.value === next) return;
  rememberModel();
  provider.value = next;
  info.value = undefined;
  draftConnection.value = undefined;
  draft.value = undefined;
  workspace.value = undefined;
  model.value = "";
  section.value = "connection";
  void init();
}
function switchModality(next: ProtocolModality) {
  if (next === modality.value) return;
  rememberModel();
  modality.value = next;
  draft.value = undefined;
  workspace.value = undefined;
  model.value = "";
  section.value = "abilities";
  void loadCatalog(false);
}
function reload() {
  void init();
}
function probe() {
  void execute("probe", async () => {
    const result = await api.probe(props.env, draftConnection.value!, signal);
    if (!result.endpoint_reachable)
      throw new Error("AI_CONNECTION_UNREACHABLE");
    notice.value = tr(result.api_key_verified ? "authenticated" : "reachable");
  });
}
function saveConnection() {
  void execute("saveConnection", async () => {
    const result = await api.saveConnection(
      props.env,
      draftConnection.value!,
      signal,
    );
    if (signal.aborted || !info.value) return;
    draftConnection.value!.api_key = "";
    info.value = {
      ...info.value,
      connections: [
        ...info.value.connections.filter(
          (c) => c.connection_uuid !== result.connection_uuid,
        ),
        result,
      ],
    };
    emit("changed");
    await selectConnection(result.connection_uuid, model.value);
    notice.value = tr("connectionSaved");
  });
}
function bind(save: boolean) {
  void execute(save ? "save" : "check", async () => {
    const input = copyProtocolValue(draft.value!);
    const result = await api.bind(props.env, input, save, signal);
    if (signal.aborted) return;
    if (save) {
      emit("changed");
      if (workspace.value) {
        workspace.value = {
          ...workspace.value,
          catalog: {
            ...workspace.value.catalog,
            bindings: [
              ...workspace.value.catalog.bindings.filter(
                (v) => v.model !== result.model,
              ),
              result,
            ],
          },
        };
      }
      resetModel();
      await readCatalog(false, result.model);
      notice.value = tr("bindingSaved", { version: result.version });
    } else {
      checked.value = result;
      notice.value = tr("valid");
    }
  });
}
async function syncVerification() {
  if (!connection.value) return;
  const current = scope();
  try {
    const next = await api.workspace(props.env, current, false, signal);
    if (
      signal.aborted ||
      connection.value?.connection_uuid !== current.connection_uuid ||
      modality.value !== current.modality ||
      !workspace.value
    )
      return;
    const same =
      next.catalog.bindings.find((b) => b.model === model.value)
        ?.config_digest === saved.value?.config_digest;
    if (!same) throw new Error("AI_BINDING_VERSION_CONFLICT");
    workspace.value = { ...workspace.value, verifications: next.verifications };
  } catch (err) {
    if (!signal.aborted) error.value = errorText(err);
  }
}
onMounted(() => void init(true));
onBeforeUnmount(() => {
  controller.abort();
  drafts.clear();
});
</script>
