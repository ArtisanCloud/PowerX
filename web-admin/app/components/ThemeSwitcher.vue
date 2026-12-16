<script setup lang="ts">
import { usePluginBridge } from "~/composables/usePluginBridge";

defineProps<{ showLabel?: boolean }>();

const { t } = useI18n();
const colorMode = useColorMode();
const { public: config } = useRuntimeConfig();
usePluginBridge();

const themes = [
  { key: "light", icon: "i-heroicons-sun" },
  { key: "dark", icon: "i-heroicons-moon" },
  { key: "system", icon: "i-heroicons-computer-desktop" },
] as const;
const active = computed(() => themes.find(theme => theme.key === colorMode.preference) ?? themes[2]);
const items = computed(() => themes.map(theme => ({
  label: t(`header.theme.${theme.key}`),
  icon: theme.icon,
  type: "checkbox" as const,
  checked: active.value.key === theme.key,
  onSelect: () => { colorMode.preference = theme.key; },
})));
</script>

<template>
  <UDropdownMenu v-if="config.enableThemeSwitch && !config.forceTheme" :items="items" :content="{ align: 'end' }">
    <UButton
      variant="ghost"
      size="sm"
      :icon="active.icon"
      :label="showLabel ? t(`header.theme.${active.key}`) : undefined"
      :aria-label="t('header.theme.label')"
      :title="t('header.theme.label')"
    />
  </UDropdownMenu>
</template>
