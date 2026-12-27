<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "#imports";

const props = defineProps<{ gaps: unknown; authorized: boolean }>();
const { t } = useI18n();
const prefix = "agent.chat.coverage.";
const categories = ["access", "data", "conflict", "dependency", "version", "unsupported",
  "field", "rule", "object", "capability", "input", "unavailable"];
const ordinal = (n: number) => Number.isInteger(n) && n > 0 && n <= 64;
const rows = computed(() => {
  if (!props.authorized || !Array.isArray(props.gaps) || props.gaps.length > 64) return [];
  const seen = new Set<number>();
  const result = [];
  for (const item of props.gaps) {
    if (!item || Object.keys(item).length !== 4 || !ordinal(item.number) || seen.has(item.number) ||
        !categories.includes(item.category) || !Array.isArray(item.requires) || item.requires.length > 63 ||
        !item.requires.every((n: number) => ordinal(n) && n !== item.number) ||
        !Number.isInteger(item.affected) || item.affected < 0 || item.affected > 63) return [];
    seen.add(item.number);
    result.push({ number: item.number, category: item.category, depends: item.requires.join(", "), affected: item.affected });
  }
  return result;
});
</script>

<template>
  <details v-if="rows.length" data-requirement-gaps class="min-w-0 text-sm [overflow-wrap:anywhere]">
    <summary class="cursor-pointer rounded py-1 font-medium text-primary-700 focus-visible:outline-2 dark:text-primary-300">
      {{ t(prefix + 'gaps', { count: rows.length }) }}
    </summary>
    <ol class="divide-y divide-gray-200 dark:divide-gray-700">
      <li v-for="row in rows" :key="row.number" class="flex flex-wrap items-baseline gap-x-4 py-2">
        <strong>{{ t(prefix + 'item', { number: row.number }) }} · {{ t(prefix + 'category.' + row.category) }}</strong>
        <span v-if="row.depends">{{ t(prefix + 'depends', { numbers: row.depends }) }}</span>
        <span>{{ t(prefix + 'affected', { count: row.affected }) }}</span>
      </li>
    </ol>
  </details>
</template>
