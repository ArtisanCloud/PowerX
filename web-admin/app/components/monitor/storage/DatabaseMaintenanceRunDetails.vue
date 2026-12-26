<template>
  <div class="space-y-4" data-testid="database-maintenance-run">
    <div class="flex flex-wrap items-start justify-between gap-3">
      <div><p class="font-semibold">{{ t('storageGov.dbMaintenance.modes.' + run.mode) }} · {{ t('storageGov.dbMaintenance.states.' + run.state) }}</p><p class="mt-1 text-xs text-muted">{{ new Date(run.at).toLocaleString() }}</p></div>
      <UButton v-if="['scheduled', 'queued', 'running'].includes(run.state)" color="warning" variant="outline" :disabled="busy" data-testid="maintenance-cancel-run" @click="$emit('cancel', run)">{{ t('storageGov.dbMaintenance.cancelRun') }}</UButton>
      <UButton v-if="run.state === 'unconfirmed'" color="warning" :disabled="busy" data-testid="maintenance-review-run" @click="$emit('review', run)">{{ t('storageGov.dbMaintenance.review') }}</UButton>
    </div>
    <UAlert v-if="run.state === 'unconfirmed'" color="warning" :title="t('storageGov.dbMaintenance.unknownResult')" :description="t('storageGov.dbMaintenance.unknownHint')" />
    <p v-if="run.mode === 'incremental' && run.tables.length === 2" class="text-sm" data-testid="maintenance-rotation-plan">
      {{ t('storageGov.dbMaintenance.rotation') }}
    </p>
    <p v-if="run.target_database_bytes" class="text-sm">{{ t('storageGov.dbMaintenance.targetProgress', { current: bytes(currentBytes ?? (run.after ?? run.before).database_bytes), target: bytes(run.target_database_bytes) }) }}
      <span v-if="currentBytes != null && currentBytes > run.target_database_bytes" data-testid="maintenance-gap">
        {{ t('storageGov.dbMaintenance.dailyStats.gap', { size: bytes(currentBytes - run.target_database_bytes) }) }}
      </span>
    </p>
    <p v-if="run.other_daily_window && run.daily_start_utc_minute != null && run.window_minutes" class="text-sm tabular-nums" data-testid="maintenance-both-windows">
      {{ t('storageGov.dbMaintenance.dailySchedule') }} · {{ localWindow(run.daily_start_utc_minute, run.window_minutes) }} / {{ localWindow(run.other_daily_window.start_utc_minute, run.other_daily_window.window_minutes) }}
    </p>
    <p v-if="run.window_minutes" class="text-sm" data-testid="maintenance-round-plan">
      {{ t('storageGov.dbMaintenance.roundDuration') }} · {{ t('storageGov.dbMaintenance.durationMinutes', { count: run.round_minutes ?? 12 }) }}
    </p>
    <p v-if="run.state === 'scheduled' && run.window_starts_at" role="status" class="text-sm">{{ t('storageGov.dbMaintenance.nextWindow', { time: new Date(run.window_starts_at).toLocaleString() }) }}</p>
    <p v-if="run.window_ends_at && ['queued', 'running'].includes(run.state)" class="text-xs text-muted">
      {{ t('storageGov.dbMaintenance.windowEndsAt', { time: new Date(run.window_ends_at).toLocaleTimeString() }) }}
    </p>
    <p v-if="run.wait" role="status" class="text-sm text-warning">
      {{ t('storageGov.dbMaintenance.waiting.' + run.wait.code) }}
    </p>
    <p v-if="run.problem" role="alert" class="text-sm text-warning">{{ problemText(run.problem) }}</p>
    <p v-if="run.wal_stop" class="text-sm text-muted">
      {{ t('storageGov.dbMaintenance.walStop.detail', {
        phase: t('storageGov.dbMaintenance.walStop.' + run.wal_stop.phase),
        metric: t('storageGov.dbMaintenance.walStop.' + run.wal_stop.metric),
        observed: bytes(run.wal_stop.observed_bytes),
        limit: bytes(run.wal_stop.limit_bytes),
      }) }}
    </p>
    <ol v-if="run.steps.length" class="space-y-2" :aria-label="t('storageGov.dbMaintenance.progress')">
      <li v-for="step in run.steps" :key="step.table_id" class="rounded-lg border border-default p-3 text-sm">
        <div class="flex flex-wrap justify-between gap-2">
          <span>{{ tableLabel(step.table_id) }}</span><span>{{ stepLabel(step.state) }}</span>
        </div>
        <p v-if="step.incremental" class="mt-1 text-xs text-muted">
          {{ t('storageGov.dbMaintenance.incrementalProgress', { count: step.incremental.slices_completed, space: n(step.incremental.heap_reclaimed_bytes) }) }}
        </p>
        <p v-if="['completed', 'window_ended', 'target_unmet'].includes(run.state) && step.incremental_stop_reason" class="mt-1 text-xs text-muted">
          {{ t('storageGov.dbMaintenance.batchDetails.' + step.incremental_stop_reason) }}
        </p>
        <details v-if="step.incremental_batches?.length" class="mt-2 text-xs" data-testid="maintenance-batch-details">
          <summary class="cursor-pointer">{{ t('storageGov.dbMaintenance.batchDetails.title') }}</summary>
          <ol class="mt-2 max-h-64 space-y-2 overflow-y-auto text-muted">
            <li v-for="(batch, index) in step.incremental_batches" :key="index" class="flex flex-wrap gap-x-3 gap-y-1 border-t border-default pt-2 tabular-nums">
              <span v-if="batch.round">{{ t('storageGov.dbMaintenance.roundNumber', { number: batch.round }) }}</span>
              <span>{{ t('storageGov.dbMaintenance.batchDetails.batch', { number: n(index + 1), seconds: n(batch.elapsed_ms / 1000, { maximumFractionDigits: 2 }) }) }}</span>
              <span v-if="batch.vacuum_attempts > 1">{{ t('storageGov.dbMaintenance.batchDetails.retries', { count: n(batch.vacuum_attempts - 1) }) }}</span>
              <span v-if="batch.truncate_lock_waits">{{ t('storageGov.dbMaintenance.batchDetails.lockWaits', { count: n(batch.truncate_lock_waits) }) }}</span>
              <span v-if="batch.table_change_bytes !== undefined">{{ t('storageGov.dbMaintenance.batchDetails.change', { bytes: signedBytes(batch.table_change_bytes) }) }}</span>
              <span v-if="batch.deferred" class="text-warning">{{ t('storageGov.dbMaintenance.batchDetails.deferred') }}</span>
              <span v-else-if="batch.stop_phase" class="text-warning">{{ t('storageGov.dbMaintenance.batchDetails.' + batch.stop_phase) }}</span>
            </li>
          </ol>
        </details>
      </li>
    </ol>
    <p v-else-if="['queued', 'running'].includes(run.state)" class="text-sm text-muted">{{ t('storageGov.dbMaintenance.' + (run.state === 'queued' ? 'waitingQueue' : 'preparing')) }}</p>
    <template v-if="['completed', 'window_ended', 'target_unmet', 'cancelled', 'failed', 'unconfirmed', 'reviewed'].includes(run.state)">
      <div class="grid gap-3 sm:grid-cols-2">
        <div class="rounded-lg border border-default p-3"><p class="text-sm text-muted">{{ t('storageGov.dbMaintenance.tableChange') }}</p><p class="mt-1 font-semibold tabular-nums">{{ bytes(tableTotal(run.before)) }} → {{ bytes(run.after ? tableTotal(run.after) : undefined) }}</p><p v-if="run.mode === 'incremental' && run.after" class="mt-1 text-xs text-muted">{{ t('storageGov.dbMaintenance.tableNetChange', { bytes: netTableChange(run.before, run.after) }) }}</p></div>
        <div class="rounded-lg border border-default p-3"><p class="text-sm text-muted">{{ t('storageGov.dbMaintenance.databaseChange') }}</p><p class="mt-1 font-semibold tabular-nums">{{ bytes(run.before.database_bytes) }} → {{ bytes(run.after?.database_bytes) }}</p></div>
      </div>
      <p v-if="run.filesystem_available_before !== undefined" class="text-sm">{{ t('storageGov.dbMaintenance.diskChange') }}：{{ bytes(run.filesystem_available_before) }} → {{ bytes(run.filesystem_available_after) }}</p>
      <p class="text-xs text-muted">{{ t('storageGov.dbMaintenance.measuredHint') }}</p>
    </template>
    <details class="text-xs text-muted"><summary>{{ t('storageGov.dbMaintenance.receipt') }}</summary><p class="mt-2 break-all">{{ run.id }} · v{{ run.version }}</p></details>
  </div>
</template>
<script setup lang="ts">
import { useI18n } from 'vue-i18n';
import type { DatabaseMaintenanceRun, MaintenanceSnapshot, MaintenanceTableID } from '~/composables/api/services/storageDatabaseMaintenanceService';
import { formatStorageBytes as bytes } from '~/utils/storage-capacity';
const props = defineProps<{ run: DatabaseMaintenanceRun; busy?: boolean; currentBytes?: number }>();
defineEmits<{ cancel: [DatabaseMaintenanceRun]; review: [DatabaseMaintenanceRun] }>();
const { t, te, n } = useI18n();
function localWindow(start: number, duration: number) {
  const offset = new Date().getTimezoneOffset();
  function clock(minute: number) {
    const local = (minute - offset + 1440) % 1440;
    return [Math.floor(local / 60), local % 60].map(n => String(n).padStart(2, '0')).join(':');
  }
  return clock(start) + '–' + clock(start + duration);
}
const signedBytes = (value: number) => `${value > 0 ? '+' : value < 0 ? '−' : ''}${bytes(Math.abs(value))}`;
const tableLabel = (id: MaintenanceTableID) => t('storageGov.dbMaintenance.tables.' + id);
function tableTotal(snapshot: MaintenanceSnapshot) {
  const active = props.run.mode === 'incremental' && props.run.steps[0]?.table_id;
  return snapshot.tables.filter(row => active ? row.id === active : props.run.tables.includes(row.id))
    .reduce((total, row) => total + row.total_bytes, 0);
}
function stepLabel(state: DatabaseMaintenanceRun['steps'][number]['state']) {
  if (state === 'running' && !['running', 'cancel_requested'].includes(props.run.state)) {
    return t('storageGov.dbMaintenance.states.' + props.run.state);
  }
  return t('storageGov.dbMaintenance.stepStates.' + state);
}
function netTableChange(before: MaintenanceSnapshot, after: MaintenanceSnapshot) {
  const delta = tableTotal(after) - tableTotal(before);
  return (delta > 0 ? '+' : '') + n(delta);
}
const problemText = (code: string) => t(te('storageGov.dbMaintenance.problems.' + code) ? 'storageGov.dbMaintenance.problems.' + code : 'storageGov.dbMaintenance.requestFailed');
</script>
