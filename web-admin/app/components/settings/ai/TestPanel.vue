<template>
  <div
    class="rounded-lg border border-[var(--border-color)] bg-[var(--card-bg)]"
  >
    <div
      class="px-4 py-3 border-b border-[var(--border-color)] font-medium text-[var(--text-primary)]"
    >
      {{ $t("settings.ai.connectionTest.title") }}
    </div>
    <div class="p-4 space-y-3">
      <div class="text-sm text-[var(--text-secondary)] [overflow-wrap:anywhere]">
        {{ $t("settings.ai.connectionTest.currentTarget", { title: currentTitle, provider: currentState.provider || "—", model: currentState.model || "—" }) }}
      </div>
      <div class="flex flex-wrap items-center gap-2">
        <UButton
          icon="i-heroicons-wifi"
          color="primary"
          size="sm"
          class="whitespace-nowrap"
          :disabled="disabled || connectionSupported === false || connectionTesting || quickTesting || !currentState.provider"
          :loading="connectionTesting"
          @click="onTestConnection?.()"
        >
          {{ $t("settings.ai.connectionTest.connection") }}
        </UButton>
        <p class="w-full text-xs text-[var(--text-secondary)]">{{ $t("settings.ai.connectionTest.hint") }}</p>
        <div v-if="prompt !== undefined && !quickCallValidates" class="w-full space-y-2 border-t border-[var(--border-color)] pt-3">
          <div class="flex flex-wrap items-center justify-between gap-1">
            <label :for="promptId" class="text-sm font-medium">{{ $t("settings.ai.connectionTest.prompt") }}</label>
            <button type="button" class="text-xs text-primary hover:underline disabled:opacity-50"
              :disabled="disabled || connectionTesting || quickTesting" data-testid="ai-reset-prompt"
              @click="$emit('resetPrompt')">{{ $t("settings.ai.connectionTest.resetPrompt") }}</button>
          </div>
          <textarea :id="promptId" v-model="prompt" rows="3" data-testid="ai-test-prompt"
            :disabled="disabled || connectionTesting || quickTesting"
            :aria-describedby="promptId + '-hint'"
            class="block w-full resize-y rounded-md border border-[var(--border-color)] bg-[var(--card-bg)] px-3 py-2 text-sm text-[var(--text-primary)] focus-visible:outline-2 focus-visible:outline-primary disabled:opacity-60" />
          <p :id="promptId + '-hint'" class="text-xs text-[var(--text-secondary)]">
            {{ $t(prompt.trim() ? "settings.ai.connectionTest.promptHint" : "settings.ai.connectionTest.promptRequired") }}
          </p>
        </div>
        <UButton
          data-testid="ai-run-test"
          icon="i-heroicons-command-line"
          variant="ghost"
          size="sm"
          class="whitespace-nowrap"
          :disabled="disabled || connectionTesting || quickTesting || !currentState.provider || !String(currentState.model || '').trim() || (!quickCallValidates && prompt !== undefined && !prompt.trim())"
          :loading="quickTesting"
          @click="onTestQuickCall?.()"
        >
          {{ $t(quickCallValidates ? "settings.ai.connectionTest.validate" : "settings.ai.connectionTest.quickCall") }}
        </UButton>
      </div>
      <UButton v-if="onTestVision" type="button" icon="i-heroicons-photo" size="sm" variant="soft"
        data-testid="ai-vision-trial" :disabled="disabled || connectionTesting || quickTesting || !currentState.provider || !String(currentState.model || '').trim()"
        @click="onTestVision()">{{ $t('settings.ai.visionTrial.open') }}</UButton>
      <p v-if="connectionSupported === false" role="status" class="text-xs text-warning">{{ $t("settings.ai.connectionTest.errors.AI_CONNECTION_PROBE_UNSUPPORTED") }}</p>
      <p v-if="!String(currentState.model || '').trim()" class="text-xs text-[var(--text-secondary)]">
        {{ $t("settings.ai.connectionTest.selectModelBeforeRun") }}
      </p>
      <div v-if="disabled && disabledReason" class="text-xs text-[var(--text-secondary)]">
        {{ disabledReason }}
      </div>
      <div
        class="rounded-md border border-[var(--border-color)] bg-[var(--bg-secondary)] p-3 min-h-[80px] text-xs text-[var(--text-secondary)]"
        role="status"
        aria-live="polite"
        :aria-busy="connectionTesting || quickTesting"
      >
        <template v-if="connectionTesting || quickTesting">
          {{ $t(connectionTesting ? "settings.ai.connectionTest.connecting" : quickCallValidates ? "settings.ai.connectionTest.checking" : "settings.ai.connectionTest.calling") }}
        </template>
        <template v-else-if="lastTestMessage">
          <div class="font-medium text-[var(--text-primary)] mb-1">
            {{ $t("settings.ai.connectionTest.result") }}
          </div>
          <div class="whitespace-pre-wrap [overflow-wrap:anywhere]">{{ lastTestMessage }}</div>
          <details
            v-if="lastTestDetail"
            class="mt-2 rounded border border-[var(--border-color)] bg-[var(--card-bg)] p-2"
          >
            <summary class="cursor-pointer select-none text-[var(--text-primary)]">
              {{ $t("settings.ai.connectionTest.details") }}
            </summary>
            <pre class="mt-2 whitespace-pre-wrap break-all">{{ lastTestDetail }}</pre>
          </details>
        </template>
        <template v-else>
          <div class="text-[var(--text-secondary)]">{{ $t("settings.ai.connectionTest.empty") }}</div>
        </template>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { useId } from "vue";

const promptId = useId();
const prompt = defineModel<string>("prompt");
defineEmits<{ resetPrompt: [] }>();

withDefaults(defineProps<{
  currentTitle: string;
  currentState: {
    provider: string;
    model: string;
    apiKey?: string;
    baseURL?: string;
    region?: string;
    organization?: string;
  };
  lastTestMessage?: string;
  lastTestDetail?: string;
  disabled?: boolean;
  disabledReason?: string;
  connectionTesting?: boolean;
  connectionSupported?: boolean;
  quickTesting?: boolean;
  quickCallValidates?: boolean;
  onTestConnection?: () => void;
  onTestQuickCall?: () => void;
  onTestVision?: () => void;
}>(), { connectionSupported: true });
</script>
