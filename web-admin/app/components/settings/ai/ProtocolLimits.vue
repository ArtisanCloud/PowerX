<template>
  <div class="grid gap-4 sm:grid-cols-2">
    <UFormField
      v-for="field in fields"
      :key="field.key"
      :label="tr(field.key)"
      :help="tr('ceiling', { value: ceiling[field.key] / field.scale })"
    >
      <UInput
        type="number"
        :data-testid="(canDisable ? 'connection-' : 'protocol-') + field.key"
        class="w-full"
        :min="field.min"
        :max="ceiling[field.key] / field.scale"
        :step="field.scale === 1 ? 1 : 'any'"
        :model-value="(value[field.key] ?? 0) / field.scale"
        @update:model-value="
          value[field.key] = Math.round(Number($event) * field.scale)
        "
      />
    </UFormField>
  </div>
</template>
<script setup lang="ts">
import type { Limits } from "~/composables/api/services/aiProtocolService";
import { mib } from "~/utils/ai-protocols";
import { useProtocolLabels } from "~/composables/useProtocolLabels";
const props = defineProps<{
  value: Partial<Limits>;
  ceiling: Limits;
  canDisable?: boolean;
}>();
const { tr } = useProtocolLabels();
const fields = [
  { key: "max_images", scale: 1, min: props.canDisable ? 0 : 1 },
  { key: "max_image_pixels", scale: 1, min: 1 },
  { key: "max_image_bytes", scale: mib, min: 1 / mib },
  { key: "max_total_image_bytes", scale: mib, min: 1 / mib },
] as const;
</script>
