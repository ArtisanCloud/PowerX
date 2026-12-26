<template>
  <form class="space-y-5" @submit.prevent="emit('save')" autocomplete="off">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h2 class="font-semibold">
          {{
            draft.connection_uuid ? tr("editConnection") : tr("newConnection")
          }}
        </h2>
        <p class="mt-1 text-sm text-muted">
          {{ draft.primary ? tr("primaryHint") : tr("namedHint") }}
        </p>
      </div>
      <USwitch
        v-model="draft.policy.enabled"
        :label="tr('enabled')"
        data-testid="connection-enabled"
      />
    </div>
    <div class="grid gap-4 md:grid-cols-2">
      <UFormField :label="tr('connectionName')" required>
        <UInput
          v-model="draft.policy.name"
          class="w-full"
          required
          :maxlength="128"
          placeholder="ArtisanCloud AI Gateway"
          data-testid="connection-name"
        />
      </UFormField>
      <UFormField :label="tr('gateway')">
        <USelect
          v-model="draft.policy.gateway_type"
          :items="gateways"
          class="w-full"
          data-testid="connection-gateway"
        />
      </UFormField>
      <UFormField
        class="md:col-span-2"
        label="API Base URL"
        :help="tr('urlHint')"
        required
      >
        <UInput
          v-model="draft.base_url"
          class="w-full"
          type="url"
          required
          placeholder="https://gateway.example.com/v1"
          data-testid="connection-url"
        />
      </UFormField>
      <UFormField
        :label="tr('authentication')"
        v-if="draft.provider === 'openai_compatible'"
        class="md:col-span-2"
      >
        <USelect
          :model-value="draft.auth_scheme"
          :items="authSchemes"
          class="w-full md:w-1/2"
          data-testid="connection-auth-scheme"
          @update:model-value="changeAuth"
        />
        <p
          v-if="draft.auth_scheme === 'none'"
          class="mt-2 text-sm"
          :class="saved?.has_key ? 'text-warning' : 'text-muted'"
        >
          {{ tr(saved?.has_key ? "forgetKey" : "withoutKey") }}
        </p>
      </UFormField>
      <UFormField
        v-if="draft.auth_scheme !== 'none'"
        label="API Key"
        :required="keyRequired"
        :help="
          changeNeedsKey
            ? tr('changeNeedsKey')
            : saved?.has_key
              ? tr('retainKey')
              : tr('keyHint')
        "
      >
        <UInput
          v-model="draft.api_key"
          class="w-full"
          type="password"
          :required="keyRequired"
          autocomplete="new-password"
          :placeholder="saved?.has_key ? '••••••••' : tr('enterKey')"
          data-testid="connection-key"
        />
      </UFormField>
      <UFormField :label="tr('organization')">
        <UInput
          v-model="draft.organization"
          :maxlength="256"
          class="w-full"
          placeholder="org-…"
        />
      </UFormField>
    </div>
    <details class="rounded-lg border border-default p-4">
      <summary class="cursor-pointer text-sm font-medium">
        {{ tr("connectionLimits") }}
      </summary>
      <div class="mt-4 space-y-4">
        <div class="grid gap-4 sm:grid-cols-2">
          <UFormField :label="tr('timeout')">
            <UInput
              type="number"
              :model-value="draft.policy.timeout_seconds"
              @update:model-value="
                draft.policy.timeout_seconds = Number($event)
              "
              :min="1"
              :max="info.connection_defaults.timeout_seconds"
              class="w-full"
            />
          </UFormField>
          <UFormField :label="tr('maxBody')">
            <UInput
              type="number"
              step="any"
              :model-value="draft.policy.max_request_bytes / mib"
              @update:model-value="
                draft.policy.max_request_bytes = Math.round(
                  Number($event) * mib,
                )
              "
              :min="0.0625"
              :max="info.connection_defaults.max_request_bytes / mib"
              class="w-full"
            />
          </UFormField>
        </div>
        <UFormField :label="tr('budget')" :help="tr('budgetHint')">
          <USelect
            class="w-full"
            :model-value="draft.policy.quota_profile_id || 'tenant'"
            :items="budgetItems"
            @update:model-value="
              draft.policy.quota_profile_id =
                $event === 'tenant' ? undefined : String($event)
            "
          />
        </UFormField>
        <UFormField :label="tr('allowed')" :help="tr('allowedHint')">
          <UCheckboxGroup
            v-model="draft.policy.allowed_protocols"
            :items="available"
            class="grid gap-2 sm:grid-cols-2"
          />
        </UFormField>
        <ProtocolLimits
          :value="draft.policy"
          :ceiling="info.connection_defaults"
          can-disable
        />
      </div>
    </details>
    <div
      class="flex flex-wrap items-center justify-end gap-2 border-t border-default pt-4"
    >
      <span class="mr-auto text-xs text-muted">{{ tr("probeHint") }}</span>
      <UButton
        variant="outline"
        type="button"
        icon="i-heroicons-signal"
        :loading="busy === 'probe'"
        :disabled="!valid || !!busy"
        data-testid="connection-probe"
        @click="emit('probe')"
        >{{ tr("probe") }}</UButton
      >
      <UButton
        type="submit"
        icon="i-heroicons-check"
        :loading="busy === 'saveConnection'"
        :disabled="!valid || !!busy"
        data-testid="connection-save"
        >{{ tr("saveConnection") }}</UButton
      >
    </div>
  </form>
</template>
<script setup lang="ts">
import { computed } from "vue";
import type {
  Connections,
  ConnectionDraft,
  ConnectionView,
} from "~/composables/api/services/aiProtocolService";
import { mib } from "~/utils/ai-protocols";
import { useProtocolLabels } from "~/composables/useProtocolLabels";
import ProtocolLimits from "./ProtocolLimits.vue";
const props = defineProps<{
  draft: ConnectionDraft;
  info: Connections;
  saved?: ConnectionView;
  busy: string;
}>();
const emit = defineEmits<{ probe: []; save: [] }>();
const { tr, templateName } = useProtocolLabels();
const gateways = computed(() => [
  { label: "OpenAI", value: "openai" },
  { label: "LiteLLM", value: "litellm" },
  { label: tr("compatible"), value: "compatible" },
]);
const budgetItems = computed(() => [
  { label: tr("tenantBudget"), value: "tenant" },
  ...(props.info.quota_targets ?? []).map((q) => ({
    label: q.name,
    value: q.uuid,
  })),
]);
const available = computed(() =>
  props.info.templates.map((t) => ({ label: templateName(t.id), value: t.id })),
);
const authSchemes = computed(() => [
  { value: "bearer", label: "Bearer · API Key" },
  { value: "none", label: tr("noAuth") },
]);
function changeAuth(value: unknown) {
  if (value !== "bearer" && value !== "none") return;
  props.draft.auth_scheme = value;
  if (value === "none") props.draft.api_key = "";
}
const normalized = (s: string) => s.trim().replace(/\/+$/, "");
const changeNeedsKey = computed(
  () =>
    !!props.saved?.has_key &&
    normalized(props.saved.base_url) !== normalized(props.draft.base_url),
);
const keyRequired = computed(
  () =>
    props.draft.auth_scheme !== "none" &&
    (changeNeedsKey.value || !props.saved?.has_key),
);
const valid = computed(
  () =>
    !!props.draft.policy.name.trim() &&
    !!props.draft.base_url.trim() &&
    props.draft.policy.allowed_protocols.length > 0 &&
    (!keyRequired.value || !!props.draft.api_key.trim()),
);
</script>
