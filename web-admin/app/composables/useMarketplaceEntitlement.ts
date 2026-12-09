import { onScopeDispose, ref, watch } from 'vue';
import { useMarketplaceService, type MarketEntitlement } from './api/services/marketplaceService';

export function useMarketplaceEntitlement(pluginID: () => string | undefined, tenantUUID: () => string | null | undefined) {
  const api = useMarketplaceService();
  const entitlement = ref<MarketEntitlement>();
  const loading = ref(false);
  let active: AbortController | undefined;

  async function refresh() {
    active?.abort();
    const id = pluginID();
    entitlement.value = undefined;
    loading.value = false;
    if (!id) return;
    const request = new AbortController();
    active = request;
    loading.value = true;
    try {
      const result = await api.entitlement(id, request.signal);
      if (!request.signal.aborted) entitlement.value = result;
    } catch {
      if (!request.signal.aborted) entitlement.value = { status: 'unavailable' };
    } finally {
      if (!request.signal.aborted) loading.value = false;
    }
  }

  watch([pluginID, tenantUUID], refresh, { flush: 'sync' });
  onScopeDispose(() => active?.abort());
  return { entitlement, loading, refresh };
}

export function marketplacePurchaseErrorKey(error: unknown) {
  if (!error || typeof error !== 'object') return;
  const response = error as { errorCode?: string; details?: { code?: string } };
  const code = typeof response.errorCode === 'string' ? response.errorCode : response.details?.code;
  switch (code) {
    case 'plugin_purchase_required': return 'plugins.purchase.not_purchased';
    case 'plugin_entitlement_inactive': return 'plugins.purchase.inactive';
    case 'plugin_purchase_unavailable':
    case 'installation_auth_required': return 'plugins.purchase.unavailable';
  }
}
