import { expect, it } from 'vitest';
import { databaseMaintenanceDays } from '~/utils/database-maintenance-daily';
import { maintenanceRun } from './database-maintenance-fixture';

const now = new Date(2026, 11, 14, 0, 12);
const time = (minutes: number) => new Date(2026, 11, 14, 0, minutes).toISOString();
const p = (minutes: number, size: number | null) => ({
  observed_at: time(minutes), database_bytes: size, used_bytes: null, available_bytes: null, coverage: 'partial',
});

it('separates observed increases from signed net growth and ignores future points', () => {
  const points = [p(10, 82), p(5, 120), p(-4, 100), p(0, 110), p(15, 123)];
  const days = databaseMaintenanceDays(points, [], now);
  expect(days).toHaveLength(7);
  expect(days[0]).toMatchObject({ growth: 20, net: -18, reclaimed: null });
  expect(days[1]?.net).toBeNull();
});

it('does not bridge missing days, stale boundaries or invalid database measurements', () => {
  for (const baseline of [p(-1441, 20), p(-11, 20), p(-3, null), { ...p(-1, 20), database_problem: 'unavailable' }]) {
    expect(databaseMaintenanceDays([baseline, p(4, 20)], [], now)[0]).toMatchObject({ growth: null, net: null });
  }
  expect(databaseMaintenanceDays([p(-5, 20), p(9, 20)], [], now)[0]).toMatchObject({ growth: null, net: 0 });
  expect(databaseMaintenanceDays([p(-5, 20), p(2, 20)], [], now)[0]).toMatchObject({ growth: 0, net: 0 });
  expect(databaseMaintenanceDays([p(-1445, 20), p(-15, 10)], [], now)[1]?.net).toBeNull();
});

it('counts completed steps once on their finish date, even if the target was missed', () => {
  const run = maintenanceRun('completed');
  run.at = time(-800);
  run.mode = 'incremental';
  run.state = 'window_ended';
  run.steps = [{ ...run.steps[0]!, started_at: time(-2), finished_at: time(1),
    incremental: { slices_completed: 1, heap_reclaimed_bytes: 40 },
    incremental_batches: [{ elapsed_ms: 500, vacuum_attempts: 1, heap_reclaimed_bytes: 40 }] }];
  const days = databaseMaintenanceDays([], [run, { ...run, id: crypto.randomUUID(), state: 'target_unmet' },
    { ...run, mode: 'reuse' }, { ...run, state: 'running', steps: [{ ...run.steps[0]!, state: 'running', finished_at: undefined }] }], now);
  expect(days[0]).toMatchObject({ reclaimed: 80, net: null, growth: null });
  expect(days[1]?.reclaimed).toBeNull();
});

it('includes measured partial results for cancelled or failed windows without counting an active step', () => {
  const run = maintenanceRun('cancelled');
  run.at = time(-800);
  run.updated_at = time(3);
  run.mode = 'incremental';
  run.steps = [{ table_id: run.tables[0]!, state: 'running', started_at: time(1),
    incremental: { slices_completed: 16, heap_reclaimed_bytes: 760602624 } }];
  for (const state of ['failed', 'cancelled', 'running', 'unconfirmed'] as const) {
    const [day] = databaseMaintenanceDays([], [{ ...run, state }], now);
    expect(day?.reclaimed).toBe(['failed', 'cancelled'].includes(state) ? 760602624 : null);
  }
});
