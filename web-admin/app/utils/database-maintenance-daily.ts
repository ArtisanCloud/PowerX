import type { StorageHistory } from '~/composables/api/services/storageGovernanceService';
import type { DatabaseMaintenanceRun } from '~/composables/api/services/storageDatabaseMaintenanceService';

// Allow one missed five-minute observation at a day boundary.
const tolerance = 10 * 60_000;

export function databaseMaintenanceDays(points: StorageHistory['points'], runs: DatabaseMaintenanceRun[], now = new Date()) {
  const samples = points.flatMap(p => {
    const at = Date.parse(p.observed_at);
    return p.database_bytes == null || p.database_problem || !(at <= now.getTime())
      ? [] : [{ at, size: p.database_bytes }];
  }).sort((a, b) => a.at - b.at);

  // An incremental step is cumulative. Adding its individual batches again would double count.
  const receipts = runs.flatMap(run => {
    if (run.mode !== 'incremental') return [];
    return run.steps.flatMap(step => {
      // Failed/cancelled windows can retain measured slices on an unfinished step.
      const stopped = run.state === 'failed' || run.state === 'cancelled';
      const end = step.finished_at ?? (stopped ? run.updated_at : undefined);
      if (!end || !step.incremental) return [];
      return [{ at: Date.parse(end), bytes: step.incremental.heap_reclaimed_bytes }];
    });
  });

  // Use calendar boundaries, including 23/25-hour days in the browser's time zone.
  const midnight = (offset: number) => new Date(now.getFullYear(), now.getMonth(), now.getDate() - offset).getTime();
  return Array.from({ length: 7 }, (_, i) => {
    const day = midnight(i), end = midnight(i - 1);
    const within = samples.filter(s => s.at >= day && s.at < end);
    const before = samples.filter(s => s.at < day).at(-1);
    const last = within.at(-1);
    const baseline = before && day - before.at <= tolerance ? before : undefined;
    const closing = last && (!i || end - last.at <= tolerance) ? last : undefined;
    const net = baseline && closing ? closing.size - baseline.size : null;

    // Positive occupancy deltas measure observed expansion only. Reused pages are invisible.
    let growth: number | null = null;
    if (baseline && closing) {
      growth = 0;
      let previous = baseline;
      for (const current of within) {
        if (current.at - previous.at > tolerance) { growth = null; break; }
        growth += Math.max(0, current.size - previous.size);
        previous = current;
      }
    }
    const completed = receipts.filter(r => r.at >= day && r.at < end && r.at <= now.getTime());
    const reclaimed = completed.length ? completed.reduce((sum, r) => sum + r.bytes, 0) : null;
    return { day, asOf: last?.at, growth, net, reclaimed };
  });
}
