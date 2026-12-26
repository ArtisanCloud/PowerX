<template>
  <div class="space-y-5">
    <template v-if="section === 'abilities'">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 class="font-semibold">{{ tr("abilities") }}</h2>
          <p class="mt-1 text-sm text-muted">{{ tr("explicitHint") }}</p>
        </div>
        <USwitch
          v-model="draft.enabled"
          :label="tr('enabled')"
          data-testid="binding-enabled"
        />
      </div>
      <template v-if="draft.modality === 'image'">
        <div class="space-y-3 rounded-lg border border-default p-4">
          <UCheckbox
            :model-value="!!policy.protocol"
            :disabled="!generators.length && !policy.protocol"
            :label="tr('text_to_image')"
            data-testid="enable-generation"
            @update:model-value="
              policy.protocol = $event ? (generators[0]?.id ?? '') : ''
            "
          />
          <USelect
            v-if="policy.protocol"
            v-model="policy.protocol"
            class="w-full"
            :items="options(generators)"
            data-testid="generation-protocol"
          />
          <p v-if="!generators.length" class="text-sm text-warning">
            {{ tr("notAllowed") }}
          </p>
        </div>
        <div class="space-y-3 rounded-lg border border-default p-4">
          <UCheckbox
            :model-value="!!policy.edit_protocol"
            :disabled="
              (!editors.length || !connection.policy.max_images) &&
              !policy.edit_protocol
            "
            :label="tr('referenceEditing')"
            data-testid="enable-edits"
            @update:model-value="
              toggleReference(
                draft,
                $event ? (editors[0]?.id ?? '') : '',
                info,
                connection,
              )
            "
          />
          <template v-if="policy.edit_protocol">
            <USelect
              v-model="policy.edit_protocol"
              class="w-full"
              :items="options(editors)"
              data-testid="edit-protocol"
            />
            <UCheckbox
              :model-value="(policy.max_images ?? 0) > 1"
              :disabled="connection.policy.max_images < 2"
              :label="tr('multi_reference')"
              @update:model-value="
                policy.max_images = $event
                  ? Math.min(8, connection.policy.max_images)
                  : 1
              "
            />
            <UCheckbox disabled :model-value="false" :label="tr('mask')" />
          </template>
          <p
            v-if="!editors.length || !connection.policy.max_images"
            class="text-sm text-warning"
          >
            {{ tr("notAllowed") }}
          </p>
        </div>
        <UCheckbox
          :model-value="policy.transparent ?? false"
          :label="tr('transparent')"
          :description="tr('transparentHint')"
          @update:model-value="setTransparency(!!$event)"
        />
      </template>
      <template v-else>
        <UFormField :label="tr('protocol')" required>
          <USelect
            v-model="policy.protocol"
            class="w-full"
            :items="options(nonImage)"
            data-testid="text-protocol"
          />
        </UFormField>
        <p v-if="!nonImage.length" class="text-sm text-warning">
          {{ tr("notAllowed") }}
        </p>
        <UFormField
          v-if="draft.modality === 'audio_tts'"
          :label="tr('voice')"
          required
        >
          <UInput
            :model-value="String(draft.defaults.voice ?? '')"
            @update:model-value="draft.defaults.voice = String($event ?? '')"
            :maxlength="128"
            class="w-full"
            placeholder="alloy"
            data-testid="speech-voice"
          />
        </UFormField>
      </template>
      <details
        v-if="selected.length"
        class="rounded-lg bg-elevated/50 p-3"
        data-testid="protocol-mapping"
      >
        <summary class="cursor-pointer text-sm font-medium">
          {{ tr("mapping") }}
        </summary>
        <div
          v-for="item in selected"
          :key="item.id"
          class="mt-3 space-y-1 break-all text-xs"
        >
          <p class="font-semibold">{{ templateName(item.id) }}</p>
          <code
            >{{ item.method }} {{ item.path }} · {{ item.content_type }}</code
          >
          <p v-if="item.image_field">
            {{ tr("imageField") }} ·
            <code
              >{{ item.image_field
              }}{{ item.item_field ? "[]." + item.item_field : "" }}</code
            >
            · {{ item.encoding }}
          </p>
          <ul v-if="item.fields" class="flex flex-wrap gap-1.5 pt-1">
            <li
              v-for="(wire, input) in item.fields"
              :key="input"
              class="rounded border border-default bg-default px-1.5 py-0.5"
            >
              <code>{{ input === wire ? input : input + " → " + wire }}</code>
            </li>
          </ul>
        </div>
      </details>
    </template>
    <template v-else>
      <div>
        <h2 class="font-semibold">{{ tr("limits") }}</h2>
        <p class="mt-1 text-sm text-muted">{{ tr("defaultsHint") }}</p>
      </div>
      <template v-if="draft.modality === 'image'">
        <div
          v-for="item in imageFields"
          :key="item.key"
          class="grid gap-3 md:grid-cols-3"
        >
          <UFormField :label="tr(item.key)" class="min-w-0 md:col-span-2">
            <USelect
              multiple
              class="w-full"
              :model-value="policy[item.key] || []"
              :placeholder="tr('off')"
              :items="info.image_options[item.key]"
              @update:model-value="setAllowed(item.key, item.param, $event)"
            />
          </UFormField>
          <UFormField :label="tr('defaultValue')">
            <USelect
              class="w-full"
              :model-value="String(draft.defaults[item.param] ?? '__unset')"
              :items="defaultOptions(policy[item.key])"
              @update:model-value="setDefault(item.param, $event)"
            />
          </UFormField>
        </div>
        <div class="grid gap-4 sm:grid-cols-2">
          <UFormField :label="tr('count')">
            <UInput
              type="number"
              class="w-full"
              :min="1"
              :max="info.image_options.max_count"
              :model-value="policy.max_count || 1"
              @update:model-value="policy.max_count = Number($event)"
            />
          </UFormField>
          <UFormField :label="tr('defaultCount')">
            <UInput
              type="number"
              class="w-full"
              :min="1"
              :max="policy.max_count || 1"
              :model-value="Number(draft.defaults.n || 1)"
              @update:model-value="setNumber('n', $event)"
            />
          </UFormField>
        </div>
        <UFormField v-if="policy.transparent" :label="tr('background')">
          <USelect
            class="w-full"
            :model-value="String(draft.defaults.background ?? '__unset')"
            :items="defaultOptions(['auto', 'opaque', 'transparent'])"
            @update:model-value="setDefault('background', $event)"
          />
        </UFormField>
        <template v-if="policy.edit_protocol">
          <UFormField :label="tr('inputFormats')" required>
            <UCheckboxGroup
              v-model="policy.input_formats"
              :items="
                info.image_options.input_formats.map((value) => ({
                  label: value.toUpperCase(),
                  value,
                }))
              "
              orientation="horizontal"
            />
          </UFormField>
          <ProtocolLimits :value="policy" :ceiling="connection.policy" />
        </template>
      </template>
      <template v-else-if="draft.modality === 'audio_tts'">
        <UFormField :label="tr('speechFormat')">
          <USelect
            class="w-full"
            :model-value="String(draft.defaults.format ?? '__unset')"
            :items="defaultOptions(['mp3', 'wav', 'flac', 'aac', 'opus'])"
            @update:model-value="setDefault('format', $event)"
          />
        </UFormField>
        <UFormField :label="tr('speed')">
          <UInput
            class="w-full"
            type="number"
            :min="0.25"
            :max="4"
            :step="0.05"
            :model-value="numberValue('speed')"
            @update:model-value="setNumber('speed', $event)"
          />
        </UFormField>
      </template>
      <template v-else>
        <UFormField
          v-for="field in textParams"
          :key="field.name"
          :label="tr(field.name)"
        >
          <UInput
            type="number"
            class="w-full"
            :min="field.min"
            :max="field.max"
            :step="field.step"
            :placeholder="tr('noDefault')"
            :model-value="numberValue(field.name)"
            @update:model-value="setNumber(field.name, $event)"
          />
        </UFormField>
        <UCheckbox
          v-if="draft.modality === 'vlm'"
          :model-value="draft.defaults.json_mode === true"
          :label="tr('jsonMode')"
          @update:model-value="draft.defaults.json_mode = !!$event"
        />
      </template>
    </template>
  </div>
</template>
<script setup lang="ts">
import { computed } from "vue";
import { allowedTemplates, toggleReference } from "~/utils/ai-protocols";
import type {
  ModelDraft,
  Connections,
  ConnectionView,
  Template,
} from "~/composables/api/services/aiProtocolService";
import { useProtocolLabels } from "~/composables/useProtocolLabels";
import ProtocolLimits from "./ProtocolLimits.vue";
const props = defineProps<{
  section: "abilities" | "limits";
  draft: ModelDraft;
  info: Connections;
  connection: ConnectionView;
}>();
const { tr, templateName } = useProtocolLabels();
const policy = computed(() => props.draft.policy);
const templates = (op: Template["operation"]) =>
  allowedTemplates(props.info, props.connection, op);
const editors = computed(() => templates("image_edit"));
const generators = computed(() => templates("text_to_image"));
const nonImage = computed(() =>
  templates(props.draft.modality === "audio_tts" ? "speech" : "chat"),
);
const options = (templates: Template[]) =>
  templates.map((t) => ({ value: t.id, label: templateName(t.id) }));
const selected = computed(() =>
  props.info.templates.filter((t) =>
    [policy.value.protocol, policy.value.edit_protocol].includes(t.id),
  ),
);
const imageFields = [
  { key: "sizes", param: "size" },
  { key: "qualities", param: "quality" },
  { key: "formats", param: "format" },
] as const;
const textParams = [
  { name: "max_tokens", min: 1, max: 128000, step: 1 },
  { name: "temperature", min: 0, max: 2, step: 0.01 },
  { name: "top_p", min: 0, max: 1, step: 0.01 },
];
function defaultOptions(values?: string[]) {
  return [
    { label: tr("noDefault"), value: "__unset" },
    ...(values ?? []).map((value) => ({ label: value, value })),
  ];
}
function setAllowed(
  key: "sizes" | "qualities" | "formats",
  param: string,
  items: unknown,
) {
  const values = Array.isArray(items) ? items : [];
  policy.value[key] = values;
  if (!values.includes(props.draft.defaults[param]))
    delete props.draft.defaults[param];
}
function setTransparency(on: boolean) {
  policy.value.transparent = on;
  if (!on) delete props.draft.defaults.background;
}
function setDefault(param: string, value: unknown) {
  if (value === "__unset" || value == null) delete props.draft.defaults[param];
  else props.draft.defaults[param] = String(value);
}
const numberValue = (param: string) =>
  typeof props.draft.defaults[param] === "number"
    ? Number(props.draft.defaults[param])
    : "";
function setNumber(key: string, value: unknown) {
  if (value === "" || value == null) delete props.draft.defaults[key];
  else props.draft.defaults[key] = Number(value);
}
</script>
