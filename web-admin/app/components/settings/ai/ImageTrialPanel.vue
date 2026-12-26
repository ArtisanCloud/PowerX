<template>
  <section class="space-y-4" data-testid="trial-panel">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <h2 class="font-semibold">{{ tr("verification") }}</h2>
      <UButton
        size="sm"
        variant="ghost"
        icon="i-heroicons-arrow-path"
        @click="emit('sync')"
        >{{ tr("refreshStatus") }}</UButton
      >
    </div>
    <div class="divide-y divide-default rounded-lg border border-default">
      <div
        v-for="kind in historyKinds"
        :key="kind"
        class="space-y-1 p-3"
        :data-testid="'trial-status-' + kind"
      >
        <div class="flex flex-wrap justify-between gap-2">
          <span class="text-sm font-medium">{{ tr(kind) }}</span>
          <UBadge
            variant="soft"
            :color="
              history(kind)?.verified
                ? 'success'
                : history(kind)?.status === 'failed'
                  ? 'error'
                  : history(kind)?.status === 'stale'
                    ? 'warning'
                    : 'neutral'
            "
            >{{ tr("state." + (history(kind)?.status ?? "untested")) }}</UBadge
          >
        </div>
        <p v-if="history(kind)" class="break-words text-xs text-muted">
          {{ templateName(history(kind)!.protocol) }} ·
          {{ formatTime(history(kind)!.updated_at) }} ·
          {{ history(kind)!.latency_ms }} ms
          <span v-if="history(kind)!.upstream_status">
            · HTTP {{ history(kind)!.upstream_status }}</span
          >
          <span
            v-if="history(kind)!.error_code"
            class="mt-1 block break-words text-error"
          >
            {{ errorText({ message: history(kind)!.error_code }) }}
          </span>
          <span
            v-if="
              history(kind)!.error_code &&
              history(kind)!.task_uuid &&
              history(kind)!.task_uuid !== task?.task_uuid
            "
            class="mt-1 block break-all font-mono"
            >{{ history(kind)!.task_uuid }}</span
          >
        </p>
      </div>
    </div>
    <UAlert
      v-if="blocked"
      color="warning"
      variant="soft"
      :title="tr('saveBeforeTrial')"
    />
    <template v-else-if="kinds.length">
      <fieldset class="space-y-4" :disabled="busy || !!pending">
        <UFormField :label="tr('trialType')">
          <USelect
            v-model="kind"
            class="w-full"
            :items="kinds.map((value) => ({ value, label: tr(value) }))"
            data-testid="trial-kind"
          />
        </UFormField>
        <UFormField
          v-if="kind !== 'text_to_image'"
          :label="tr('files')"
          :help="
            tr('fileHint', {
              count: kind === 'image_edit' ? 1 : (policy.max_images ?? 0),
              each: ((policy.max_image_bytes ?? 0) / mib).toFixed(2),
              total: ((policy.max_total_image_bytes ?? 0) / mib).toFixed(2),
            })
          "
        >
          <input
            :key="kind"
            type="file"
            :accept="policy.input_formats?.map((f) => 'image/' + f).join(',')"
            :multiple="kind === 'multi_reference'"
            class="block w-full min-w-0 text-sm file:mr-3 file:cursor-pointer file:rounded-md file:border-0 file:bg-elevated file:px-3 file:py-2 file:text-default"
            data-testid="trial-files"
            @change="
              files = Array.from(
                ($event.target as HTMLInputElement).files || [],
              )
            "
          />
          <ol
            v-if="files.length"
            class="list-inside list-decimal text-xs text-muted"
          >
            <li v-for="(file, i) in files" :key="i" class="break-all">
              {{ file.name }}
            </li>
          </ol>
          <p
            v-if="fileError && files.length"
            role="alert"
            class="text-sm text-error"
          >
            {{ tr(fileError) }}
          </p>
        </UFormField>
        <UFormField :label="tr('prompt')" required>
          <UTextarea
            v-model="prompt"
            class="w-full"
            :rows="3"
            :maxlength="2000"
            data-testid="trial-prompt"
          />
        </UFormField>
      </fieldset>
      <div class="flex flex-wrap items-center justify-between gap-3">
        <p class="text-xs text-warning">{{ tr("costHint") }}</p>
        <UButton
          v-if="pending"
          :loading="sending"
          :disabled="sending"
          @click="submit(pending)"
          data-testid="trial-recover"
          >{{ tr("recover") }}</UButton
        >
        <UButton
          v-else
          color="warning"
          icon="i-heroicons-play"
          :loading="sending || reading"
          :disabled="busy || !!fileError || !prompt.trim()"
          data-testid="trial-review"
          @click="confirmOpen = true"
          >{{ tr("run") }}</UButton
        >
      </div>
    </template>
    <UAlert
      v-if="failure || readError"
      color="error"
      variant="soft"
      :title="errorText(failure || readError)"
      :description="pending ? tr('recoveryHint') : undefined"
    />
    <div
      v-if="task || status !== 'idle'"
      class="space-y-2 rounded-lg bg-elevated/60 p-4 text-sm"
      aria-live="polite"
      data-testid="trial-progress"
    >
      <p v-if="task" class="break-all font-medium">
        {{ tr("state." + task.status) }} · {{ task.task_uuid }}
      </p>
      <p
        v-if="status !== 'idle'"
        :class="status === 'disconnected' ? 'text-error' : 'text-muted'"
      >
        {{ tr(status) }}
      </p>
      <UButton
        v-if="status === 'disconnected' && (task || resumeID)"
        variant="outline"
        @click="reconnect(task?.task_uuid || resumeID)"
        >{{ tr("reconnect") }}</UButton
      >
      <p v-if="task?.error_code" class="break-words text-error">
        {{ errorText({ message: task.error_code }) }}
      </p>
      <p
        v-for="asset in task?.assets || []"
        :key="asset.media_asset_uuid"
        class="break-all text-xs"
      >
        {{ tr("asset") }} · {{ asset.media_asset_uuid }}
      </p>
    </div>
    <UModal
      v-model:open="confirmOpen"
      :title="tr('confirmTitle')"
      :description="tr('confirmHint')"
    >
      <template #body>
        <div class="space-y-2 text-sm">
          <p class="break-all font-medium">
            {{ binding.model }} · {{ tr(kind) }}
          </p>
          <p class="break-all text-muted">
            {{ connectionName }} ·
            {{
              templateName(
                kind === "text_to_image"
                  ? policy.protocol
                  : policy.edit_protocol || "",
              )
            }}
          </p>
          <p v-if="files.length">
            {{ tr("references", { count: files.length }) }}
          </p>
          <p class="line-clamp-3 break-words">{{ prompt }}</p>
        </div>
      </template>
      <template #footer>
        <div class="flex w-full justify-end gap-3">
          <UButton variant="ghost" @click="confirmOpen = false">{{
            tr("cancel")
          }}</UButton>
          <UButton
            color="warning"
            :disabled="busy || blocked || !!fileError || !!pending"
            data-testid="trial-confirm"
            @click="start"
            >{{ tr("confirmRun") }}</UButton
          >
        </div>
      </template>
    </UModal>
  </section>
</template>
<script setup lang="ts">
import { ref, computed, watch, shallowRef, onMounted } from "vue";
import type {
  TrialKind,
  Binding,
  Verification,
} from "~/composables/api/services/aiProtocolService";
import {
  checkTrialFiles,
  readTrialFile,
  mib,
  trialKinds,
  trialRequestID,
} from "~/utils/ai-protocols";
import { useProtocolLabels } from "~/composables/useProtocolLabels";
import { useImageTrial } from "~/composables/useImageTrial";
const props = defineProps<{
  binding: Binding;
  connectionName: string;
  env: string;
  blocked: boolean;
  historyItems: Verification[];
}>();
const emit = defineEmits<{ sync: [] }>();
const { tr, errorText, templateName, formatTime } = useProtocolLabels();
const {
  task,
  pending,
  sending,
  failure,
  active,
  status,
  reconnect,
  submit,
  signal,
} = useImageTrial(() => emit("sync"));
const policy = computed(() => props.binding.effective);
const kinds = computed(() => trialKinds(policy.value));
const historyKinds = computed(() =>
  Array.from(
    new Set([...kinds.value, ...props.historyItems.map((x) => x.kind)]),
  ),
);
const history = (kind: TrialKind) =>
  props.historyItems.find((x) => x.kind === kind);
const resumeID = computed(
  () =>
    props.historyItems.find(
      (r) => ["queued", "running"].includes(r.status) && r.task_uuid,
    )?.task_uuid || "",
);
const kind = ref<TrialKind>(kinds.value[0] ?? "text_to_image");
const prompt = ref(""),
  files = shallowRef<File[]>([]),
  reading = ref(false),
  confirmOpen = ref(false),
  readError = shallowRef<unknown>();
const fileError = computed(() =>
  checkTrialFiles(files.value, policy.value, kind.value),
);
const busy = computed(
  () =>
    active.value || sending.value || reading.value || status.value !== "idle",
);
watch(kind, () => {
  files.value = [];
  readError.value = undefined;
});
watch(
  () => props.blocked,
  (blocked) => {
    if (blocked) confirmOpen.value = false;
  },
);
onMounted(() => {
  if (resumeID.value) reconnect(resumeID.value);
});
async function start() {
  if (
    !confirmOpen.value ||
    busy.value ||
    pending.value ||
    props.blocked ||
    fileError.value ||
    !prompt.value.trim()
  )
    return;
  confirmOpen.value = false;
  reading.value = true;
  readError.value = undefined;
  try {
    const urls = await Promise.all(
      files.value.map((f) => readTrialFile(f, signal)),
    );
    if (signal.aborted || props.blocked) return;
    await submit({
      env: props.env,
      kind: kind.value,
      model_key: props.binding.model_key,
      binding_uuid: props.binding.binding_uuid,
      config_digest: props.binding.config_digest,
      confirm_cost: true,
      idempotency_key: trialRequestID(),
      inputs: [
        { type: "text", content: prompt.value.trim() },
        ...urls.map((url) => ({ type: "image_url" as const, url })),
      ],
    });
  } catch (err) {
    readError.value = err;
  } finally {
    reading.value = false;
  }
}
</script>
