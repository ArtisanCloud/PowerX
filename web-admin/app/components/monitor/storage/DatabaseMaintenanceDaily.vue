<template>
  <div class="space-y-3 text-sm" data-testid="maintenance-daily-report">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <span class="text-muted">{{ t(prefix + 'zone', { zone }) }}</span>
      <UButton color="neutral" variant="outline" :loading="loading || reading" data-testid="maintenance-daily-refresh" @click="refresh">
        {{ t('storageGov.refresh') }}
      </UButton>
    </div>
    <UAlert v-if="failed || unavailable && !reading" color="error" :title="t('storageGov.dbMaintenance.requestFailed')" />
    <p v-else-if="loading || reading" role="status">{{ t('storageGov.loading') }}</p>
    <p v-else-if="!hasData" class="text-muted">{{ t('storageGov.samples.empty') }}</p>
    <template v-else>
      <div v-for="row in rows" :key="row.day" class="rounded-lg border border-default p-3 sm:grid sm:grid-cols-4 sm:gap-2" data-testid="maintenance-day">
        <div>
          <p class="font-medium">{{ new Date(row.day).toLocaleDateString(locale) }}</p>
          <p v-if="row.asOf" class="text-xs text-muted">{{ t(prefix + 'asOf', { time: new Date(row.asOf).toLocaleTimeString(locale) }) }}</p>
        </div>
        <dl v-for="metric in metrics" :key="metric" class="mt-2 flex flex-wrap justify-between gap-1 sm:mt-0 sm:block">
          <dt class="text-muted">{{ t(prefix + metric) }}</dt>
          <dd class="font-medium tabular-nums">{{ metric === 'net' ? signed(row.net) : bytes(row[metric]) }}</dd>
        </dl>
      </div>
      <p class="text-xs text-muted">{{ t(prefix + 'note') }}</p>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue';
import { useI18n } from 'vue-i18n';
import { useStorageGovernanceService, type StorageHistory } from '~/composables/api/services/storageGovernanceService';
import type { DatabaseMaintenanceRun } from '~/composables/api/services/storageDatabaseMaintenanceService';
import { databaseMaintenanceDays } from '~/utils/database-maintenance-daily';
import { formatStorageBytes as bytes } from '~/utils/storage-capacity';

const props = defineProps<{ runs: DatabaseMaintenanceRun[]; reading: boolean; unavailable: boolean }>();
const emit = defineEmits<{ refresh: [] }>();
const { t, locale } = useI18n();
const api = useStorageGovernanceService();
const prefix = 'storageGov.dbMaintenance.dailyStats.';
const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
const metrics = ['growth', 'reclaimed', 'net'] as const;
const points = shallowRef<StorageHistory['points']>([]);
const rows = computed(() => databaseMaintenanceDays(points.value, props.runs));
const hasData = computed(() => rows.value.some(row => row.asOf != null || row.reclaimed != null));
const signed = (v: number | null) => v == null ? bytes(null) : (v > 0 ? '+' : v < 0 ? '−' : '') + bytes(Math.abs(v));
const failed = ref(false), loading = ref(true);
let controller: AbortController | undefined;

async function refresh() {
  controller?.abort();
  const request = controller = new AbortController();
  loading.value = true;
  failed.value = false;
  emit('refresh');
  try {
    const history = await api.history(request.signal);
    if (!request.signal.aborted) points.value = history.points;
  } catch {
    if (!request.signal.aborted) failed.value = true;
  } finally {
    if (!request.signal.aborted) loading.value = false;
  }
}
onMounted(refresh);
onBeforeUnmount(() => controller?.abort());
</script>
