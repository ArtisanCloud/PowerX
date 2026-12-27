<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "#imports";
import type { RequirementResult } from "~/utils/agent/businessReply";

const props = defineProps<{ items: RequirementResult[] }>();
const { t } = useI18n();
const prefix = "agent.chat.coverage.";
const summary = computed(() => {
  const total = props.items.length;
  const met = props.items.filter(item => item.result === "met").length;
  const unknown = props.items.filter(item => ["unknown", "unchecked"].includes(item.result)).length;
  return t(prefix + "summary", { total, met }) + (unknown ? t(prefix + "pending", { unknown }) : "");
});
</script>

<template>
  <details data-coverage class="max-w-2xl text-sm [overflow-wrap:anywhere]">
    <summary class="cursor-pointer rounded py-1 font-medium text-primary-700 focus-visible:outline-2 dark:text-primary-300">
      {{ summary }}
    </summary>
    <ol class="mt-1 divide-y divide-gray-200 dark:divide-gray-700">
      <li v-for="(item, i) in items" :key="i" class="py-2">
        <div class="flex flex-wrap items-baseline gap-x-2">
          <strong>{{ i + 1 }}. {{ t(prefix + 'role.' + item.role) }}</strong>
          <span v-if="item.earlier" class="text-xs">{{ t(prefix + 'earlier') }}</span>
          <span v-if="item.optional" class="text-xs">{{ t(prefix + 'optional') }}</span>
        </div>
        <div class="text-gray-600 dark:text-gray-300">
          {{ t(prefix + 'stage.' + item.stage) }}
          <span v-if="item.result !== 'excluded'"> · {{ t(prefix + 'result.' + item.result) }}</span>
        </div>
      </li>
    </ol>
  </details>
</template>
