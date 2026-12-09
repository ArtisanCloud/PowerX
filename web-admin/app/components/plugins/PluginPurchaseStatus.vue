<template>
  <section class="rounded-lg border border-[var(--border-color)] p-4" :aria-busy="loading" data-testid="plugin-purchase-status">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div>
        <p class="text-sm font-medium">{{ t('plugins.purchase.tenantStatus') }}</p>
        <p class="mt-1 text-sm text-[var(--text-secondary)]" role="status">{{ status }}</p>
        <p v-if="price" class="mt-1 text-sm font-medium">{{ t('plugins.purchase.price', { price }) }}</p>
      </div>
      <UButton size="sm" color="neutral" variant="outline" :loading="loading" :disabled="disabled" @click="emit('refresh')">
        {{ t('plugins.purchase.refresh') }}
      </UButton>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue';
import type { MarketEntitlement } from '~/composables/api/services/marketplaceService';

const props = defineProps<{ entitlement?: MarketEntitlement; loading: boolean; disabled?: boolean }>();
const emit = defineEmits<{ refresh: [] }>();
const { t, locale } = useI18n();
const status = computed(() => {
  if (props.loading) return t('plugins.purchase.loading');
  const state = props.entitlement?.status;
  return t(`plugins.purchase.${state === 'free' || !state ? 'unavailable' : state}`);
});
const price = computed(() => {
  const offer = props.entitlement?.offer;
  if (!offer || offer.currency !== 'CNY' || !Number.isSafeInteger(offer.amount_minor) || offer.amount_minor <= 0) return '';
  return new Intl.NumberFormat(locale?.value, { style: 'currency', currency: offer.currency }).format(offer.amount_minor / 100);
});
</script>
