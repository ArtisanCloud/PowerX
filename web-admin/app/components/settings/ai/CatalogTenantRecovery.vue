<template>
  <div class="mt-2 space-y-1 break-words text-sm" data-testid="ai-catalog-unconfigured">
    <p role="alert" class="text-error">
      {{ $t('settings.ai.catalog.missingConnection', { provider, tenant: tenantName || $t('settings.ai.catalog.thisTenant') }) }}
    </p>
    <div class="flex flex-wrap gap-2">
      <UButton v-if="user.isRoot" type="button" size="sm" variant="soft" data-testid="ai-change-tenant" @click="openPicker">
        {{ $t('settings.ai.catalog.changeTenant') }}
      </UButton>
      <UButton type="button" size="sm" variant="link" @click="emit('retry')">{{ $t('settings.ai.catalog.retry') }}</UButton>
    </div>
    <UModal v-if="user.isRoot" v-model:open="open" :title="$t('settings.ai.catalog.changeTenant')"
      :description="$t('settings.ai.catalog.switchWarning')" :dismissible="!busy" :close="!busy">
      <template #body>
        <UInput v-model="query" :disabled="busy" class="w-full" icon="i-heroicons-magnifying-glass"
          :aria-label="$t('settings.ai.catalog.searchTenant')" :placeholder="$t('settings.ai.catalog.searchTenant')" />
        <div v-if="loadFailed" role="alert" class="mt-3 text-error">
          {{ $t('organization.user.loadFailed') }}
          <UButton variant="link" @click="load">{{ $t('settings.ai.catalog.retry') }}</UButton>
        </div>
        <p v-else-if="loading" role="status" class="mt-3 text-muted">{{ $t('common.loading') }}</p>
        <p v-else-if="!choices.length" role="status" class="mt-3 text-muted">{{ $t('settings.ai.catalog.noOtherTenant') }}</p>
        <div v-else class="mt-3 max-h-56 space-y-1 overflow-y-auto">
          <button v-for="tenant in choices" :key="tenant.uuid" type="button" :disabled="busy" :aria-pressed="selected === tenant.uuid"
            class="flex w-full items-center justify-between gap-2 rounded-md p-2 text-left hover:bg-elevated aria-pressed:bg-primary/10"
            @click="selected = tenant.uuid">
            <span class="break-all">{{ tenant.name }}</span>
            <UIcon v-if="selected === tenant.uuid" name="i-heroicons-check" class="size-5 shrink-0 text-primary" />
          </button>
        </div>
        <p v-if="failed" role="alert" class="mt-2 text-error">{{ $t('settings.ai.catalog.switchFailed') }}</p>
      </template>
      <template #footer>
        <div class="flex w-full flex-wrap justify-end gap-2">
          <UButton color="neutral" variant="outline" :disabled="busy" @click="open = false">{{ $t('common.cancel') }}</UButton>
          <UButton :disabled="!selected || loading || busy" :loading="busy" data-testid="ai-confirm-tenant" @click="apply">
            {{ $t('settings.ai.catalog.switchAndReload') }}
          </UButton>
        </div>
      </template>
    </UModal>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { useTenantService, type Tenant } from '~/composables/api/services/tenantService';
import { useUserStore } from '~/stores/user';

defineProps<{ provider: string }>();
const emit = defineEmits<{ retry: [] }>();
const user = useUserStore();
const service = useTenantService();
const tenantName = computed(() => user.currentTenant?.tenant_name || resolvedName.value);
const resolvedName = ref('');
const open = ref(false), busy = ref(false), loading = ref(false);
const failed = ref(false), loadFailed = ref(false);
const query = ref(''), selected = ref('');
const choices = ref<Tenant[]>([]);
let revision = 0;

watch(() => user.currentTenantUuid, async (id, _, onCleanup) => {
  resolvedName.value = '';
  if (!id || !user.isRoot || user.currentTenant?.tenant_name) return;
  let stale = false;
  onCleanup(() => { stale = true; });
  try {
    const { data } = await service.getTenants({ tenant_uuid: id });
    if (!stale) resolvedName.value = data.items.find(t => t.uuid === id)?.name || '';
  } catch { /* A missing label must not block configuring this tenant. */ }
}, { immediate: true });

function openPicker() {
  query.value = '';
  open.value = true;
}
watch([open, query], ([visible], _, onCleanup) => {
  revision++;
  choices.value = [];
  selected.value = '';
  failed.value = loadFailed.value = false;
  if (!visible) return;
  loading.value = true;
  const timer = setTimeout(load, query.value ? 250 : 0);
  onCleanup(() => clearTimeout(timer));
});

async function load() {
  const request = ++revision;
  loading.value = true;
  loadFailed.value = false;
  try {
    const { data } = await service.getTenants({ q: query.value.trim() || undefined, page: 1, page_size: 50 });
    if (revision === request) choices.value = data.items.filter(t => t.uuid !== user.currentTenantUuid);
  } catch {
    if (revision === request) loadFailed.value = true;
  } finally {
    if (revision === request) loading.value = false;
  }
}

async function apply() {
  const id = selected.value;
  if (!user.isRoot || !id || busy.value || loading.value || !choices.value.some(t => t.uuid === id)) return;
  busy.value = true;
  failed.value = false;
  try {
    await user.switchTenant(id);
    if (user.currentTenantUuid !== id) throw new Error('Tenant mismatch');
    // Recreate all tenant-scoped forms and discard any credentials typed in the old session.
    window.location.reload();
  } catch {
    busy.value = false;
    failed.value = true;
  }
}
</script>
