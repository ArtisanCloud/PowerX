import { beforeEach, expect, it, vi } from 'vitest';
import { mount } from '@vue/test-utils';
import { createI18n } from 'vue-i18n';
import zh from '../../../i18n/locales/zh.json';
import RunDetails from '~/components/monitor/storage/DatabaseMaintenanceRunDetails.vue';
import { decodeDatabaseMaintenanceRun, decodeDatabaseMaintenanceStatus, decodeMaintenanceSnapshot, useStorageDatabaseMaintenanceService } from '~/composables/api/services/storageDatabaseMaintenanceService';
import { clearMaintenanceIntent, readMaintenanceIntent, saveMaintenanceIntent, type MaintenanceIntent } from '~/utils/database-maintenance-intent';
import { maintenanceRun, maintenanceScope, maintenanceSnapshot } from './database-maintenance-fixture';
const api = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }));
vi.mock('~/composables/api/index', () => ({ useApiClient: () => api }));
beforeEach(() => vi.clearAllMocks());
it('keeps missing space observations unknown and rejects invalid table scope', () => {
  expect(decodeMaintenanceSnapshot(maintenanceSnapshot()).tables).toHaveLength(2);
  for (const bad of [{}, { ...maintenanceSnapshot(), database_bytes: undefined }, { ...maintenanceSnapshot(), tables: [maintenanceSnapshot().tables[0], maintenanceSnapshot().tables[0]] }]) expect(() => decodeMaintenanceSnapshot(bad)).toThrow('DATABASE_MAINTENANCE_RESPONSE_INVALID');
  expect(decodeDatabaseMaintenanceStatus({ scope_id: '', ready: false, worker_enabled: false, worker_running: false, runs: [] }).snapshot).toBeUndefined();
  expect(() => decodeDatabaseMaintenanceStatus({ scope_id: maintenanceScope, ready: true, worker_enabled: false, worker_running: false, runs: [] })).toThrow();
});
it('validates original identity, monotonic steps and measured results', () => {
  const run = maintenanceRun('completed'); expect(decodeDatabaseMaintenanceRun(run, run.id).after?.database_bytes).toBeLessThan(run.before.database_bytes);
  expect(() => decodeDatabaseMaintenanceRun(run, crypto.randomUUID())).toThrow();
  expect(() => decodeDatabaseMaintenanceRun({ ...run, steps: [] })).toThrow();
  expect(() => decodeDatabaseMaintenanceRun({ ...run, steps: [run.steps[0], run.steps[0]] })).toThrow();
  expect(() => decodeDatabaseMaintenanceRun({ ...run, filesystem_available_after: -1 })).toThrow();
  expect(decodeDatabaseMaintenanceRun(maintenanceRun('unconfirmed')).after).toBeUndefined();
});
it('accepts a single system table and validates measured incremental progress', () => {
  const run = { ...maintenanceRun(), mode: 'incremental' };
  expect(decodeDatabaseMaintenanceRun({ ...run, tables: ['capability-event-publications'] }).mode).toBe('incremental');
  expect(() => decodeDatabaseMaintenanceRun(run)).toThrow('DATABASE_MAINTENANCE_RESPONSE_INVALID');
  const auditRun = { ...run, tables: ['capability-invocation-traces'], steps: [{
    table_id: 'capability-invocation-traces', state: 'running', started_at: run.at,
    incremental: { slices_completed: 1, heap_reclaimed_bytes: 8388608 },
  }], state: 'running', preview_id: crypto.randomUUID() };
  expect(decodeDatabaseMaintenanceRun(auditRun).steps[0]?.incremental?.heap_reclaimed_bytes).toBe(8388608);
  expect(() => decodeDatabaseMaintenanceRun({ ...auditRun, steps: [{ ...auditRun.steps[0], incremental: { slices_completed: 1, heap_reclaimed_bytes: -1 } }] })).toThrow('DATABASE_MAINTENANCE_RESPONSE_INVALID');
  expect(() => decodeDatabaseMaintenanceRun({ ...run, tables: ['orders'] })).toThrow('DATABASE_MAINTENANCE_RESPONSE_INVALID');
});
it('preserves a measured WAL stop and accepts the historical receipt format', () => {
  const run = { ...maintenanceRun('failed'), mode: 'incremental', tables: ['capability-event-publications'],
    problem: 'DATABASE_MAINTENANCE_INCREMENTAL_WAL_BUDGET' };
  const stop = { phase: 'vacuum', metric: 'wal_file_bytes', observed_bytes: 864 * 2 ** 20, limit_bytes: 848 * 2 ** 20 };
  expect(decodeDatabaseMaintenanceRun(run).wal_stop).toBeUndefined();
  expect(decodeDatabaseMaintenanceRun({ ...run, wal_stop: stop }).wal_stop).toEqual(stop);
  expect(() => decodeDatabaseMaintenanceRun({ ...run, wal_stop: { ...stop, observed_bytes: stop.limit_bytes - 1 } })).toThrow();
  expect(() => decodeDatabaseMaintenanceRun({ ...run, wal_stop: { ...stop, metric: 'wal_quiet_interval_bytes' } })).toThrow();
});
it.each(['DATABASE_MAINTENANCE_BUDGET_UNAVAILABLE', 'DATABASE_MAINTENANCE_ROOT_CHECK_UNAVAILABLE'])('accepts %s only while waiting inside an approved window', (code) => {
  const run = maintenanceRun('running');
  const wait = { code };
  const scheduled = { ...run, mode: 'incremental', tables: ['capability-event-publications'],
    window_minutes: 60, window_ends_at: new Date(Date.parse(run.at) + 3_600_000).toISOString() };
  expect(decodeDatabaseMaintenanceRun({ ...scheduled, wait }).wait).toEqual(wait);
  expect(() => decodeDatabaseMaintenanceRun({ ...run, wait })).toThrow('DATABASE_MAINTENANCE_RESPONSE_INVALID');
  expect(() => decodeDatabaseMaintenanceRun({ ...scheduled, wait: { code: 'DATABASE_MAINTENANCE_ROOT_REVOKED' } })).toThrow('DATABASE_MAINTENANCE_RESPONSE_INVALID');
  expect(() => decodeDatabaseMaintenanceRun({ ...scheduled, state: 'cancelled', wait })).toThrow('DATABASE_MAINTENANCE_RESPONSE_INVALID');
});
it('shows a cancellable Root recheck and removes the wait message when the run resumes', async () => {
  const base = maintenanceRun('running');
  const run = decodeDatabaseMaintenanceRun({ ...base, mode: 'incremental', tables: ['capability-event-publications'],
    window_minutes: 60, window_ends_at: new Date(Date.parse(base.at) + 3_600_000).toISOString(),
    wait: { code: 'DATABASE_MAINTENANCE_ROOT_CHECK_UNAVAILABLE' } });
  const wrapper = mount(RunDetails, { props: { run }, global: {
    plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh } })],
    stubs: { UButton: { template: '<button><slot /></button>' }, UAlert: true },
  } });
  try {
    expect(wrapper.get('[role="status"]').text()).toContain('自动复查');
    expect(wrapper.find('[role="alert"]').exists()).toBe(false);
    expect(wrapper.get('[data-testid="maintenance-cancel-run"]').text()).toContain('取消');
    await wrapper.setProps({ run: { ...run, wait: undefined } });
    expect(wrapper.find('[role="status"]').exists()).toBe(false);
    await wrapper.setProps({ run: { ...run, state: 'cancelled', wait: undefined, problem: 'DATABASE_MAINTENANCE_ROOT_REVOKED' } });
    expect(wrapper.get('[role="alert"]').text()).toContain('Root 身份已失效');
    expect(wrapper.find('[data-testid="maintenance-cancel-run"]').exists()).toBe(false);
  } finally {
    wrapper.unmount();
  }
});
it('validates batch timings, retries and the failed slice even with no bytes reclaimed', () => {
  const run = { ...maintenanceRun('failed'), problem: 'DATABASE_MAINTENANCE_INCREMENTAL_NO_RECLAIM', mode: 'incremental', tables: ['capability-event-publications'] };
  const stopped = { elapsed_ms: 5316, vacuum_attempts: 3, heap_reclaimed_bytes: 0, table_change_bytes: 0, stop_phase: 'tail_not_truncated' };
  const step = { table_id: 'capability-event-publications', state: 'running', started_at: run.at, incremental_batches: [stopped] };
  expect(decodeDatabaseMaintenanceRun({ ...run, steps: [step] }).steps[0]?.incremental_batches).toEqual([stopped]);
  for (const batch of [{ ...stopped, elapsed_ms: -1 }, { ...stopped, vacuum_attempts: 4 }, { ...stopped, stop_phase: 'unknown' }, { ...stopped, heap_reclaimed_bytes: 1 }]) {
    expect(() => decodeDatabaseMaintenanceRun({ ...run, steps: [{ ...step, incremental_batches: [batch] }] })).toThrow();
  }
});
it('uses fixed maintenance contracts, no write retry, and the same request identity', async () => {
  const service = useStorageDatabaseMaintenanceService(), run = maintenanceRun('queued'), signal = new AbortController().signal;
  api.post.mockResolvedValue({ data: run });
  await service.start(run.id, run.preview_id!, true, signal);
  expect(api.post).toHaveBeenLastCalledWith('/admin/ops/storage/database-maintenance/runs', { request_id: run.id, preview_id: run.preview_id, exclusive_lock_confirmed: true, confirm: true }, expect.objectContaining({ signal, retry: 0, useGlobalLoading: false }));
  api.get.mockResolvedValue({ data: run }); await service.run(run.id, signal);
  expect(api.get).toHaveBeenLastCalledWith('/admin/ops/storage/database-maintenance/runs/' + run.id, expect.objectContaining({ retry: 0, signal }));
  api.post.mockResolvedValue({ data: { ...run, state: 'cancelled' } }); await service.cancel(run.id, run.preview_id, signal);
  expect(api.post).toHaveBeenLastCalledWith('/admin/ops/storage/database-maintenance/runs/' + run.id + '/cancellations', { confirm: true, preview_id: run.preview_id }, expect.objectContaining({ retry: 0, signal }));
});
it('keeps unresolved intent across reloads and isolates tenant and login identities', () => {
  const values = new Map<string, string>(), store = { getItem: (key: string) => values.get(key) ?? null, setItem: (key: string, value: string) => { values.set(key, value); }, removeItem: (key: string) => { values.delete(key); } };
  const identity = { sessionId: 'owned-login', tenantUuid: 'tenant-a' };
  const intent: MaintenanceIntent = { ...identity, version: 1, scopeId: maintenanceScope, requestId: crypto.randomUUID(), previewId: crypto.randomUUID(), exclusiveLockConfirmed: true, at: Date.now() };
  saveMaintenanceIntent(store, intent); expect(readMaintenanceIntent(store, identity)).toEqual(intent);
  expect(readMaintenanceIntent(store, { ...identity, tenantUuid: 'tenant-b' })).toBeUndefined(); expect(readMaintenanceIntent(store, { ...identity, sessionId: 'other-login' })).toBeUndefined();
  expect(() => saveMaintenanceIntent(store, { ...intent, requestId: crypto.randomUUID() })).toThrow('DATABASE_MAINTENANCE_RESULT_UNCONFIRMED');
  clearMaintenanceIntent(store, identity, crypto.randomUUID()); expect(readMaintenanceIntent(store, identity)).toEqual(intent);
  clearMaintenanceIntent(store, identity, intent.requestId); expect(readMaintenanceIntent(store, identity)).toBeUndefined();
  saveMaintenanceIntent(store, intent); values.set([...values.keys()][0]!, '{broken'); expect(() => readMaintenanceIntent(store, identity)).toThrow('DATABASE_MAINTENANCE_INTENT_INVALID'); expect(values.size).toBe(1);
});

it('limits automatic table selection to daily plans with a target and one active table', () => {
  const run = { ...maintenanceRun(), mode: 'incremental', daily_start_utc_minute: 1080, window_minutes: 60, target_database_bytes: 30 * 2 ** 30 };
  expect(decodeDatabaseMaintenanceRun(run).tables).toHaveLength(2);
  expect(() => decodeDatabaseMaintenanceRun({ ...run, daily_start_utc_minute: undefined })).toThrow();
  expect(() => decodeDatabaseMaintenanceRun({ ...run, target_database_bytes: 0 })).toThrow();
  expect(() => decodeDatabaseMaintenanceRun({ ...run, steps: [{ table_id: run.tables[1], state: 'running', started_at: run.at }] })).toThrow();
});

it('allows non-overlapping daily windows with a combined maximum of eight hours', () => {
  const plan = { ...maintenanceRun(), mode: 'incremental', target_database_bytes: 25 * 2 ** 30,
    daily_start_utc_minute: 1080, window_minutes: 240, other_daily_window: { start_utc_minute: 420, window_minutes: 120 } };
  expect(decodeDatabaseMaintenanceRun(plan).other_daily_window).toEqual(plan.other_daily_window);
  expect(decodeDatabaseMaintenanceRun({ ...plan, round_minutes: 20 }).round_minutes).toBe(20);
  for (const round_minutes of [null, 0, 4, 5.1, '10', 121, 241]) {
    expect(() => decodeDatabaseMaintenanceRun({ ...plan, round_minutes })).toThrow();
  }
  expect(() => decodeDatabaseMaintenanceRun({ ...maintenanceRun(), round_minutes: 12 })).toThrow();
  for (const other_daily_window of [null, {}, { start_utc_minute: 420, window_minutes: 241 },
    { start_utc_minute: 1440, window_minutes: 120 }, { start_utc_minute: 1150, window_minutes: 120 },
    { start_utc_minute: 1079, window_minutes: 120 }]) {
    expect(() => decodeDatabaseMaintenanceRun({ ...plan, other_daily_window })).toThrow();
  }
  expect(() => decodeDatabaseMaintenanceRun({ ...plan, daily_start_utc_minute: undefined })).toThrow();
});

it('refuses a preview that silently dropped the requested round duration', async () => {
  const plan = { window_minutes: 60 };
  api.post.mockResolvedValue({ ...maintenanceRun(), mode: 'incremental', ...plan });
  await expect(useStorageDatabaseMaintenanceService().preview('incremental', ['capability-event-publications'], undefined,
    { ...plan, round_minutes: 20 })).rejects.toThrow('DATABASE_MAINTENANCE_RESPONSE_INVALID');
});

it('refuses a preview that silently dropped the requested second window', async () => {
  const plan = { target_database_bytes: 25 * 2 ** 30, daily_start_utc_minute: 1080, window_minutes: 240 };
  api.post.mockResolvedValue({ ...maintenanceRun(), mode: 'incremental', ...plan });
  await expect(useStorageDatabaseMaintenanceService().preview('incremental', ['capability-event-publications'], undefined,
    { ...plan, other_daily_window: { start_utc_minute: 420, window_minutes: 120 } })).rejects.toThrow('DATABASE_MAINTENANCE_RESPONSE_INVALID');
});
