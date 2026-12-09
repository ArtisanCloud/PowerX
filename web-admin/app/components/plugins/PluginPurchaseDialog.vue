<template>
  <UModal v-model:open="open" :title="name || t('plugins.purchase.view')" :description="t('plugins.purchase.tenantStatus')" :dismissible="!enabling" :close="!enabling">
    <template #body>
      <PluginPurchaseStatus :entitlement="entitlement" :loading="loading" :disabled="enabling" @refresh="refresh" />
      <UAlert v-if="actionError" class="mt-3" color="error" :title="actionError" />
    </template>
    <template #footer>
      <UButton color="neutral" variant="ghost" :disabled="enabling" @click="open = false">{{ t('plugins.remoteMarket.close') }}</UButton>
      <UButton v-if="canEnable" :disabled="entitlement?.status !== 'entitled'" :loading="enabling" @click="enable">
        {{ t('plugins.purchase.enable') }}
      </UButton>
    </template>
  </UModal>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue';
import { useAdminPluginsService } from '~/composables/api/services/adminPluginsService';
import { marketplacePurchaseErrorKey, useMarketplaceEntitlement } from '~/composables/useMarketplaceEntitlement';
import PluginPurchaseStatus from './PluginPurchaseStatus.vue';

const open = defineModel<boolean>('open', { required: true });
const props = defineProps<{ pluginId?: string; name?: string; tenantUuid?: string | null; canEnable?: boolean }>();
const emit = defineEmits<{ enabled: [] }>();
const { t } = useI18n();
const api = useAdminPluginsService();
const enabling = ref(false);
const actionError = ref('');
const { entitlement, loading, refresh } = useMarketplaceEntitlement(
  () => open.value ? props.pluginId : undefined,
  () => props.tenantUuid,
);

watch([open, () => props.pluginId], () => { actionError.value = ''; });
watch(() => props.tenantUuid, () => { open.value = false; });

async function enable() {
  const { pluginId, tenantUuid } = props;
  if (!props.canEnable || !pluginId || entitlement.value?.status !== 'entitled' || enabling.value) return;
  enabling.value = true;
  actionError.value = '';
  try {
    await api.setTenantEnabled(pluginId, true);
    if (tenantUuid !== props.tenantUuid || pluginId !== props.pluginId) return;
    open.value = false;
    emit('enabled');
  } catch (error) {
    if (tenantUuid !== props.tenantUuid || pluginId !== props.pluginId) return;
    const key = marketplacePurchaseErrorKey(error);
    actionError.value = key ? t(key) : error instanceof Error ? error.message : t('plugins.remoteMarket.unknownError');
    await refresh();
  } finally {
    enabling.value = false;
  }
}
</script>
