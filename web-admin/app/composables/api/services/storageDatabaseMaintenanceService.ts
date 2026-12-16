import { useApiClient } from '../index';
import type { ApiRequestConfig } from '../types/types';

export const databaseMaintenanceTables = ['capability-event-publications', 'capability-invocation-traces'] as const;
export type MaintenanceTableID = typeof databaseMaintenanceTables[number];
export type MaintenanceMode = 'reuse' | 'compact' | 'incremental';
export type MaintenanceState = 'preview' | 'consumed' | 'scheduled' | 'window_ended' | 'target_unmet' | 'queued' | 'running' | 'cancel_requested' | 'cancelled' | 'completed' | 'failed' | 'unconfirmed' | 'reviewed';
export interface MaintenanceTable {
  id: MaintenanceTableID; oid: number; heap_bytes: number; index_bytes: number; total_bytes: number;
  live_rows_estimate: number; dead_rows_estimate: number; can_maintain: boolean; indexes_valid: boolean; default_tablespace: boolean; incremental_problem?: string;
}
export interface MaintenanceSnapshot {
  database_oid: number; database_fingerprint: string; database_bytes: number; local_disk_verified: boolean;
  wal_budget_bytes: number; rewrite_safe: boolean; incremental_problem?: string; tables: MaintenanceTable[];
}
const incrementalStopPhases = ['checks', 'measurement', 'eligibility', 'relocation', 'vacuum', 'tail_refilled', 'tail_not_truncated', 'table_not_smaller'] as const;
const incrementalStopReasons = ['time_budget', 'batch_limit', 'target_reached'] as const;
export interface MaintenanceIncrementalBatch {
  round?: number;
  deferred?: true;
  elapsed_ms: number;
  vacuum_attempts: number;
  truncate_lock_waits?: number;
  heap_reclaimed_bytes: number;
  table_change_bytes?: number;
  stop_phase?: typeof incrementalStopPhases[number];
}
export interface OtherDailyWindow { start_utc_minute: number; window_minutes: number }
export function validWindowPair(start: number, minutes: number, other: OtherDailyWindow): boolean {
  if (!other || !Number.isInteger(other.start_utc_minute) || other.start_utc_minute < 0 || other.start_utc_minute >= 1440 ||
      !Number.isInteger(other.window_minutes) || other.window_minutes < 12 || minutes + other.window_minutes > 480) return false;
  const distance = (other.start_utc_minute - start + 1440) % 1440;
  return minutes <= distance && other.window_minutes <= 1440 - distance;
}
export interface DatabaseMaintenanceRun {
  other_daily_window?: OtherDailyWindow;
  id: string; version: number; scope_id: string; state: MaintenanceState; mode: MaintenanceMode; actor: number;
  at: string; updated_at: string; expires_at?: string; preview_id?: string; tables: MaintenanceTableID[];
  before: MaintenanceSnapshot; after?: MaintenanceSnapshot; peak_bytes: number;
  daily_start_utc_minute?: number; window_starts_at?: string; plan_id?: string;
  window_minutes?: number; round_minutes?: number; window_ends_at?: string; target_database_bytes?: number;
  steps: {
    incremental?: { slices_completed: number; heap_reclaimed_bytes: number };
    incremental_batches?: MaintenanceIncrementalBatch[];
    incremental_stop_reason?: typeof incrementalStopReasons[number];
    table_id: MaintenanceTableID; state: 'running' | 'completed'; started_at: string; finished_at?: string;
  }[];
  problem?: string; cancelled_by?: number; reviewed_by?: number;
  wal_stop?: {
    phase: 'relocation' | 'vacuum';
    metric: 'wal_file_bytes' | 'wal_quiet_interval_bytes';
    observed_bytes: number;
    limit_bytes: number;
  };
  wait?: { code: 'DATABASE_MAINTENANCE_SPACE_INSUFFICIENT' | 'DATABASE_MAINTENANCE_BUDGET_UNAVAILABLE' | 'DATABASE_MAINTENANCE_INCREMENTAL_WAL_BUDGET' | 'DATABASE_MAINTENANCE_LOCK_TIMEOUT' | 'DATABASE_MAINTENANCE_INCREMENTAL_LONG_TRANSACTION' };
  filesystem_available_before?: number; filesystem_available_after?: number;
}
export interface DatabaseMaintenanceStatus {
  scope_id: string; ready: boolean; worker_enabled: boolean; worker_running: boolean; problem?: string;
  snapshot?: MaintenanceSnapshot; active?: DatabaseMaintenanceRun; runs: DatabaseMaintenanceRun[];
}
const uuid = (v: unknown): v is string => typeof v === 'string' && /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(v);
const digest = (v: unknown) => typeof v === 'string' && /^[0-9a-f]{64}$/.test(v);
const size = (v: unknown): v is number => Number.isSafeInteger(v) && (v as number) >= 0;
const time = (v: unknown): v is string => typeof v === 'string' && Number.isFinite(Date.parse(v));
const table = (v: unknown): v is MaintenanceTableID => databaseMaintenanceTables.includes(v as MaintenanceTableID);
const unwrap = (raw: any) => raw && typeof raw === 'object' && 'data' in raw ? raw.data : raw;
function invalid(): never { throw new Error('DATABASE_MAINTENANCE_RESPONSE_INVALID'); }
function validIncrementalBatches(step: DatabaseMaintenanceRun['steps'][number], mode: MaintenanceMode, hasWindow: boolean): boolean {
  const batches = step.incremental_batches;
  if (step.incremental_stop_reason !== undefined && (mode !== 'incremental' || !incrementalStopReasons.includes(step.incremental_stop_reason))) return false;
  if (batches === undefined) return step.incremental_stop_reason === undefined ||
    hasWindow && ['time_budget', 'target_reached'].includes(step.incremental_stop_reason);
  if (mode !== 'incremental' || !Array.isArray(batches) || !batches.length || batches.length > (hasWindow ? 512 : 64)) return false;
  let slices = 0, reclaimed = 0, round = 1;
  for (const [index, batch] of batches.entries()) {
    if (!batch || !size(batch.elapsed_ms) || !size(batch.vacuum_attempts) || batch.vacuum_attempts > 3 || !size(batch.heap_reclaimed_bytes) ||
        batch.truncate_lock_waits !== undefined && (!size(batch.truncate_lock_waits) || batch.truncate_lock_waits > batch.vacuum_attempts) ||
        batch.table_change_bytes !== undefined && !Number.isSafeInteger(batch.table_change_bytes)) return false;
    if (hasWindow) {
      if (!size(batch.round) || batch.round < round || batch.round > round + (index > 0 ? 1 : 0)) return false;
      round = batch.round;
    } else if (batch.round !== undefined) return false;
    if (batch.deferred !== undefined && (!hasWindow || batch.deferred !== true || !batch.stop_phase)) return false;
    if (batch.stop_phase !== undefined) {
      if (!incrementalStopPhases.includes(batch.stop_phase) ||
          !batch.deferred && (index !== batches.length - 1 || step.incremental_stop_reason !== undefined)) return false;
    } else if (!batch.vacuum_attempts || !batch.heap_reclaimed_bytes || batch.table_change_bytes === undefined || batch.table_change_bytes >= 0) return false;
    if (batch.heap_reclaimed_bytes > 0) {
      slices++;
      reclaimed += batch.heap_reclaimed_bytes;
    }
  }
  return slices === (step.incremental?.slices_completed ?? 0) && reclaimed === (step.incremental?.heap_reclaimed_bytes ?? 0);
}
export function decodeMaintenanceSnapshot(raw: unknown): MaintenanceSnapshot {
  const d: any = raw;
  if (!d || !digest(d.database_fingerprint) || !size(d.database_oid) || !d.database_oid || !size(d.database_bytes) || !size(d.wal_budget_bytes) ||
      typeof d.local_disk_verified !== 'boolean' || typeof d.rewrite_safe !== 'boolean' || !Array.isArray(d.tables) || d.tables.length !== 2 ||
      d.incremental_problem !== undefined && typeof d.incremental_problem !== 'string' ||
      new Set(d.tables.map((x: any) => x.id)).size !== 2 || !d.tables.every((x: any) => x && table(x.id) && size(x.oid) && x.oid > 0 &&
        ['heap_bytes', 'index_bytes', 'total_bytes', 'live_rows_estimate', 'dead_rows_estimate'].every(k => size(x[k])) && x.total_bytes >= x.heap_bytes + x.index_bytes &&
        (x.incremental_problem === undefined || typeof x.incremental_problem === 'string') &&
        ['can_maintain', 'indexes_valid', 'default_tablespace'].every(k => typeof x[k] === 'boolean'))) invalid();
  return d;
}
export function decodeDatabaseMaintenanceRun(raw: unknown, expectedID?: string): DatabaseMaintenanceRun {
  const d: any = unwrap(raw);
  if (!d || !uuid(d.id) || expectedID && d.id !== expectedID || !size(d.version) || !d.version || !digest(d.scope_id) ||
      !['preview', 'consumed', 'scheduled', 'window_ended', 'target_unmet', 'queued', 'running', 'cancel_requested', 'cancelled', 'completed', 'failed', 'unconfirmed', 'reviewed'].includes(d.state) ||
      !['reuse', 'compact', 'incremental'].includes(d.mode) || !size(d.actor) || !d.actor || !time(d.at) || !time(d.updated_at) || Date.parse(d.updated_at) < Date.parse(d.at) ||
      !Array.isArray(d.tables) || !d.tables.length || d.tables.length > 2 || !d.tables.every(table) || new Set(d.tables).size !== d.tables.length || !size(d.peak_bytes) ||
      d.expires_at !== undefined && (!time(d.expires_at) || Date.parse(d.expires_at) <= Date.parse(d.at)) || d.state === 'preview' && !d.expires_at ||
      d.preview_id !== undefined && !uuid(d.preview_id) || d.state !== 'preview' && d.state !== 'consumed' && !uuid(d.preview_id) ||
      !Array.isArray(d.steps) || d.steps.length > d.tables.length || new Set(d.steps.map((x: any) => x.table_id)).size !== d.steps.length ||
      !d.steps.every((x: any) => x && d.tables.includes(x.table_id) && ['running', 'completed'].includes(x.state) && time(x.started_at) &&
        (x.state === 'completed' ? time(x.finished_at) && Date.parse(x.finished_at) >= Date.parse(x.started_at) : x.finished_at === undefined) &&
        (x.incremental === undefined || d.mode === 'incremental' && x.incremental &&
          size(x.incremental.slices_completed) && x.incremental.slices_completed > 0 &&
          size(x.incremental.heap_reclaimed_bytes) && x.incremental.heap_reclaimed_bytes > 0) &&
        validIncrementalBatches(x, d.mode, d.window_minutes !== undefined)) ||
      ['filesystem_available_before', 'filesystem_available_after'].some(k => d[k] !== undefined && !size(d[k]))) invalid();
  const daily = d.daily_start_utc_minute !== undefined;
  if (d.mode === 'incremental' && (d.steps.length > 1 ||
      d.steps.length === 1 && d.steps[0].table_id !== d.tables[0] ||
      d.tables.length === 2 && !daily && !(d.state === 'cancelled' && !d.steps.length))) invalid();
  if (daily) {
    if (!size(d.daily_start_utc_minute) || d.daily_start_utc_minute >= 1440 || !d.target_database_bytes || !d.window_minutes) invalid();
    if (['preview', 'consumed'].includes(d.state)) {
      if (d.plan_id !== undefined || d.window_starts_at !== undefined) invalid();
    } else {
      if (!uuid(d.plan_id) || !time(d.window_starts_at)) invalid();
      const start = new Date(d.window_starts_at);
      if (start.getUTCHours() * 60 + start.getUTCMinutes() !== d.daily_start_utc_minute || start.getUTCSeconds() || start.getUTCMilliseconds()) invalid();
    }
  } else if (d.plan_id !== undefined || d.window_starts_at !== undefined || ['scheduled', 'window_ended'].includes(d.state)) invalid();
  if (d.round_minutes !== undefined && (!d.window_minutes || !size(d.round_minutes) || d.round_minutes < 5 ||
      d.round_minutes > d.window_minutes || d.round_minutes > (d.other_daily_window?.window_minutes ?? d.window_minutes))) invalid();
  if (d.window_minutes !== undefined) {
    if (d.mode !== 'incremental' || !size(d.window_minutes) || d.window_minutes < 12 || d.window_minutes > 480 ||
        d.target_database_bytes !== undefined && (!size(d.target_database_bytes) || d.target_database_bytes > 2 ** 50)) invalid();
    if (['preview', 'consumed'].includes(d.state) ? d.window_ends_at !== undefined :
      !time(d.window_ends_at) || Date.parse(d.window_ends_at) !== Date.parse(d.window_starts_at ?? d.at) + d.window_minutes * 60_000) invalid();
  } else if (d.window_ends_at !== undefined || d.target_database_bytes !== undefined) invalid();
  if (d.other_daily_window !== undefined && (!daily ||
      !validWindowPair(d.daily_start_utc_minute, d.window_minutes, d.other_daily_window))) invalid();
  if (d.wait !== undefined && (!d.wait || !d.window_ends_at || !['running', 'cancel_requested'].includes(d.state) ||
      !['DATABASE_MAINTENANCE_SPACE_INSUFFICIENT', 'DATABASE_MAINTENANCE_BUDGET_UNAVAILABLE', 'DATABASE_MAINTENANCE_INCREMENTAL_WAL_BUDGET', 'DATABASE_MAINTENANCE_LOCK_TIMEOUT', 'DATABASE_MAINTENANCE_INCREMENTAL_LONG_TRANSACTION'].includes(d.wait.code))) invalid();
  if (d.wal_stop !== undefined) {
    const stop = d.wal_stop;
    if (d.mode !== 'incremental' || d.problem !== 'DATABASE_MAINTENANCE_INCREMENTAL_WAL_BUDGET' ||
        !stop || !['relocation', 'vacuum'].includes(stop.phase) ||
        !(stop.metric === 'wal_file_bytes' || stop.metric === 'wal_quiet_interval_bytes' && stop.phase === 'relocation') ||
        !size(stop.observed_bytes) || !size(stop.limit_bytes) || !stop.limit_bytes || stop.observed_bytes < stop.limit_bytes) invalid();
  }
  decodeMaintenanceSnapshot(d.before); if (d.after !== undefined) decodeMaintenanceSnapshot(d.after);
  const reached = d.target_database_bytes > 0 && d.after && d.after.database_bytes <= d.target_database_bytes;
  if (d.state === 'completed' && !reached && (d.steps.length !== d.tables.length || d.steps.some((x: any) => x.state !== 'completed'))) invalid();
  if (d.state === 'completed' && d.target_database_bytes > 0 && !reached) return { ...d, state: 'target_unmet' };
  return d;
}
export function decodeDatabaseMaintenanceStatus(raw: unknown): DatabaseMaintenanceStatus {
  const d: any = unwrap(raw);
  if (!d || typeof d.ready !== 'boolean' || typeof d.worker_enabled !== 'boolean' || typeof d.worker_running !== 'boolean' ||
      typeof d.scope_id !== 'string' || d.scope_id !== '' && !digest(d.scope_id) || !Array.isArray(d.runs) || d.runs.length > 100 ||
      d.ready && (!d.worker_enabled || !d.worker_running || !digest(d.scope_id) || !d.snapshot)) invalid();
  if (d.snapshot) decodeMaintenanceSnapshot(d.snapshot);
  const runs = d.runs.map((x: unknown) => decodeDatabaseMaintenanceRun(x));
  if (new Set(runs.map((x: DatabaseMaintenanceRun) => x.id)).size !== runs.length || runs.some((x: DatabaseMaintenanceRun) => x.scope_id !== d.scope_id)) invalid();
  if (d.active) { decodeDatabaseMaintenanceRun(d.active); if (d.active.scope_id !== d.scope_id || !['scheduled', 'queued', 'running', 'cancel_requested', 'unconfirmed'].includes(d.active.state)) invalid(); }
  return { ...d, runs };
}
export function useStorageDatabaseMaintenanceService() {
  const api = useApiClient(), path = '/admin/ops/storage/database-maintenance';
  const config = (signal?: AbortSignal) => ({ signal, retry: 0, timeout: 15000, useGlobalLoading: false } as ApiRequestConfig);
  return {
    async status(signal?: AbortSignal) { return decodeDatabaseMaintenanceStatus(await api.get(path, config(signal))); },
    async preview(mode: MaintenanceMode, tables: MaintenanceTableID[], signal?: AbortSignal, plan?: { window_minutes: number; round_minutes?: number; target_database_bytes?: number; daily_start_utc_minute?: number; other_daily_window?: OtherDailyWindow }) {
      const result = decodeDatabaseMaintenanceRun(await api.post(path + '/previews', { mode, tables, ...plan }, config(signal)));
      if (result.round_minutes !== plan?.round_minutes ||
          result.other_daily_window?.start_utc_minute !== plan?.other_daily_window?.start_utc_minute ||
          result.other_daily_window?.window_minutes !== plan?.other_daily_window?.window_minutes) invalid();
      return result;
    },
    async start(request_id: string, preview_id: string, exclusive_lock_confirmed: boolean, signal?: AbortSignal) {
      return decodeDatabaseMaintenanceRun(await api.post(path + '/runs', { request_id, preview_id, exclusive_lock_confirmed, confirm: true }, config(signal)), request_id);
    },
    async run(id: string, signal?: AbortSignal) { return decodeDatabaseMaintenanceRun(await api.get(path + '/runs/' + encodeURIComponent(id), config(signal)), id); },
    async cancel(id: string, previewID?: string, signal?: AbortSignal) {
      return decodeDatabaseMaintenanceRun(await api.post(path + '/runs/' + encodeURIComponent(id) + '/cancellations', { confirm: true, ...(previewID ? { preview_id: previewID } : {}) }, config(signal)), id);
    },
    async review(id: string, signal?: AbortSignal) { return decodeDatabaseMaintenanceRun(await api.post(path + '/runs/' + encodeURIComponent(id) + '/reviews', { confirm: true }, config(signal)), id); },
  };
}
