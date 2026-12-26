import { test, expect, type Browser } from '@playwright/test';
import { createServer, request as proxyRequest, type ServerResponse } from 'node:http';
import { maintenanceRun, maintenanceScope, maintenanceSnapshot } from '../../unit/storage/database-maintenance-fixture';

// 真正的 Nuxt/API/SSE 浏览器链路；所有数据及事件均来自本测试，不连接日常数据库。
async function fixture(browser: Browser, baseURL: string, width: number) {
  const expiresAt = Date.now() + 3600000;
  const session = { version: 1, sessionId: 'maintenance-browser', revision: 1, status: 'active', accessToken: `header.${Buffer.from(JSON.stringify({ tid: 'maintenance-fixture', exp: Math.floor(expiresAt / 1000) })).toString('base64url')}.fixture`, refreshToken: 'fixture', tokenType: 'Bearer', expiresAt, scope: 'access', tenantUuid: 'maintenance-fixture' };
  const streams = new Set<ServerResponse>();
  const server = createServer((req, res) => {
    if (req.url?.includes('/runtime/events')) {
      res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' }); res.write(': connected\n\n'); streams.add(res); res.on('close', () => streams.delete(res)); return;
    }
    const target = new URL(req.url || '/', baseURL);
    const proxy = proxyRequest(target, { method: req.method, headers: { ...req.headers, host: target.host } }, response => { res.writeHead(response.statusCode || 502, response.headers); response.pipe(res); });
    proxy.on('error', () => { res.writeHead(502); res.end(); }); req.pipe(proxy);
  });
  await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
  const address = server.address(); if (!address || typeof address === 'string') throw new Error('SSE fixture unavailable');
  const origin = `http://127.0.0.1:${address.port}`;
  const context = await browser.newContext({ viewport: { width, height: 1000 }, colorScheme: width < 640 ? 'dark' : 'light', locale: 'zh-CN', timezoneId: 'Asia/Shanghai', storageState: { cookies: [], origins: [{ origin, localStorage: [{ name: 'powerx.session', value: JSON.stringify(session) }, { name: 'welcome_guide_completed', value: 'true' }, { name: 'powerx-color-mode', value: width < 640 ? 'dark' : 'light' }] }] } });
  const page = await context.newPage();
  const status = { scope_id: maintenanceScope, ready: true, worker_enabled: true, worker_running: true, snapshot: maintenanceSnapshot(), runs: [] as any[], active: undefined as any };
  const calls = { reads: 0, previews: [] as any[], starts: [] as any[], cancels: [] as any[], loseStart: false };
  let preview = maintenanceRun();
  await page.route('**/api/v1/admin/user/auth/me/context', route => route.fulfill({ json: { code: 200, data: { is_root: true, current_tenant_uuid: 'maintenance-fixture', current_member_id: 1, user: { id: 1, email: 'fixture@example.invalid', display_name: '维护验收 Root', status: 1 }, members: [{ tenant_uuid: 'maintenance-fixture', tenant_name: '受控验收', member_id: 1, is_admin: true }] } } }));
  await page.route('**/api/v1/admin/menus**', route => route.fulfill({ json: { code: 200, data: { categories: [{ id: 'ops', title: '监控中心', children: [{ id: 'storage', title: '存储治理', path: '/monitor/storage', origin: 'core', visible: true }] }] } } }));
  await page.route('**/api/v1/admin/ops/storage/**', async route => {
    const request = route.request(), path = new URL(request.url()).pathname.split('/storage/')[1];
    if (path === 'runtime/events') return route.continue();
    let data: any;
    if (path === 'overview') data = { mode: 'observe', cleanup_enabled: false, identity: { environment: 'dev', instance_id: 'fixture-install' }, observed_at: new Date().toISOString(), expires_at: new Date(Date.now() + 300000).toISOString(), filesystem: { id: 'disk', view: 'process_filesystem', state: 'observed', total_bytes: 120 * 2 ** 30, used_bytes: 90 * 2 ** 30, available_bytes: 30 * 2 ** 30, reserved_bytes: 0 }, resources: [], coverage: 'partial', unattributed_bytes: null, limitations: [], alerts: [] };
    else if (path === 'database-maintenance') { calls.reads++; data = status; }
    else if (path === 'database-maintenance/previews') { const input = request.postDataJSON(); calls.previews.push(input); preview = { ...maintenanceRun(), ...input }; data = preview; }
    else if (path === 'database-maintenance/runs') {
      const input = request.postDataJSON(); calls.starts.push(input);
      if (calls.loseStart) return route.abort('failed');
      const run = { ...maintenanceRun('queued', input.request_id), mode: preview.mode, preview_id: input.preview_id, tables: preview.tables };
      if (preview.window_minutes) {
        run.window_minutes = preview.window_minutes;
        run.round_minutes = preview.round_minutes;
        run.window_ends_at = new Date(Date.parse(run.at) + preview.window_minutes * 60_000).toISOString();
        run.target_database_bytes = preview.target_database_bytes;
        run.other_daily_window = preview.other_daily_window;
        if (preview.daily_start_utc_minute !== undefined) {
          const start = new Date(run.at);
          start.setUTCHours(Math.floor(preview.daily_start_utc_minute / 60), preview.daily_start_utc_minute % 60, 0, 0);
          if (start.getTime() <= Date.parse(run.at)) start.setUTCDate(start.getUTCDate() + 1);
          Object.assign(run, { state: 'scheduled', daily_start_utc_minute: preview.daily_start_utc_minute, plan_id: run.id, window_starts_at: start.toISOString(), window_ends_at: new Date(start.getTime() + preview.window_minutes * 60_000).toISOString() });
        }
      }
      status.runs = [run]; status.active = run; data = run;
    } else if (path?.endsWith('/cancellations')) {
      const input = request.postDataJSON(), id = path.split('/')[2]!; calls.cancels.push({ ...input, id });
      data = { ...maintenanceRun('cancelled', id), mode: preview.mode, preview_id: input.preview_id, tables: preview.tables };
      status.runs = [data]; status.active = undefined;
    } else if (path?.startsWith('database-maintenance/runs/')) {
      data = status.runs.find(row => path.endsWith(row.id));
      if (!data) return route.fulfill({ status: 404, json: { code: 404, message: 'DATABASE_MAINTENANCE_RUN_NOT_FOUND' } });
    } else return route.fulfill({ status: 503, json: { code: 503, message: 'CONTROLLED_FIXTURE_NOT_CONFIGURED' } });
    await route.fulfill({ json: { code: 200, data } });
  });
  async function choose(name: string, value: string) {
    const workspace = page.getByTestId('storage-workspace');
    if (width < 640) await workspace.locator('[data-section-select]').selectOption(value);
    else await workspace.getByRole('tab', { name, exact: true }).click();
  }
  async function open(ready = true) {
    await page.goto(`${origin}/monitor/storage`);
    await expect(page.getByTestId('storage-workspace')).toBeVisible();
    if (width < 640) { const collapse = page.getByRole('complementary').getByRole('button', { name: '收起', exact: true }).first(); const box = await collapse.boundingBox(); if (box && box.x >= 0) await collapse.click(); }
    await choose('数据库空间维护', 'databaseMaintenance');
    await expect(page.getByTestId('maintenance-preview')).toBeVisible();
    if (ready) await expect(page.getByTestId('maintenance-preview')).toBeEnabled();
  }
  return { page, context, status, calls, streams, choose, open,
    emit: () => { for (const res of streams) res.write('event: change\ndata: {}\n\n'); },
    disconnect: () => { for (const res of streams) res.end(); },
    close: async () => { await context.close(); for (const res of streams) res.end(); server.closeAllConnections(); await new Promise<void>(resolve => server.close(() => resolve())); },
  };
}

for (const width of [1440, 390, 320]) test(`native maintenance confirmation, push and preserved draft at ${width}px`, async ({ browser, baseURL }, info) => {
  const f = await fixture(browser, baseURL!, width), page = f.page;
  const incremental = width !== 320;
  const mode = incremental ? 'incremental' : 'compact';
  const label = incremental ? '分批物理缩容' : '物理缩容（归还磁盘）';
  const table = width === 1440 ? 'capability-event-publications' : 'capability-invocation-traces';
  const supportedSnapshot = () => {
    const snapshot = maintenanceSnapshot();
    return { ...snapshot, tables: snapshot.tables.map(row => ({ ...row, incremental_problem: '' })) };
  };
  const notifications = page.getByTestId('maintenance-table-capability-event-publications');
  try {
    f.status.snapshot = supportedSnapshot();
    await f.open();
    const modeSelect = page.getByTestId('maintenance-mode');
    await expect(modeSelect).toContainText('分批物理缩容');
    await expect(notifications).toBeChecked();
    await expect(page.getByTestId('maintenance-window')).toContainText('60 分钟');
    expect(f.calls.previews).toHaveLength(0);
    expect(f.calls.starts).toHaveLength(0);
    if (!incremental) {
      await modeSelect.click();
      await page.getByRole('option', { name: label, exact: true }).click();
      await notifications.uncheck();
    }
    const chosenTable = page.getByTestId('maintenance-table-' + table);
    if (incremental) {
      await chosenTable.check();
      await page.getByTestId('maintenance-window').click();
      await page.getByRole('option', { name: '240 分钟', exact: true }).click();
      await page.getByTestId('maintenance-target').fill('30');
    }
    await f.choose('容量概览', 'overview'); await f.choose('数据库空间维护', 'databaseMaintenance');
    if (incremental) {
      await expect(chosenTable).toBeChecked();
      await expect(page.getByTestId('maintenance-window')).toContainText('240 分钟');
      await expect(page.getByTestId('maintenance-target')).toHaveValue('30');
      await expect(chosenTable).toBeEnabled();
      await expect(page.getByRole('radio')).toHaveCount(2);
      await expect.poll(() => f.streams.size).toBe(1);
      const snapshot = supportedSnapshot();
      f.status.snapshot = { ...snapshot, tables: snapshot.tables.map(row => row.id === table
        ? { ...row, incremental_problem: 'DATABASE_MAINTENANCE_INCREMENTAL_FSM_REQUIRED' }
        : row) };
      f.emit();
      await expect(page.getByTestId('maintenance-preview')).toBeDisabled();
      await expect(page.getByRole('status').filter({ hasText: 'pg_freespacemap' })).toBeVisible();
      f.status.snapshot = supportedSnapshot();
      f.emit();
      await expect(page.getByTestId('maintenance-preview')).toBeEnabled();
    } else {
      await expect(notifications).not.toBeChecked();
    }
    await expect(page.getByTestId('maintenance-mode')).toContainText(label);
    await page.getByTestId('maintenance-preview').click();
    const plan = incremental ? { window_minutes: 240, round_minutes: 12, target_database_bytes: 30 * 2 ** 30, daily_start_utc_minute: 18 * 60 } : {};
    await expect.poll(() => f.calls.previews).toEqual([{ mode, tables: [table], ...plan }]);
    if (incremental) await expect(page.getByTestId('maintenance-preview-detail')).toContainText('30 GiB');
    await expect(page.getByTestId('maintenance-start')).toBeDisabled();
    await page.getByTestId('maintenance-confirm').click(); await expect(page.getByTestId('maintenance-start')).toBeDisabled();
    await page.getByTestId('maintenance-confirm-lock').click();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true);
    await page.screenshot({ path: info.outputPath(`maintenance-confirm-${width}.png`), fullPage: true });
    // The receipt renders before start() finishes its one status reconciliation.
    const beforeStart = f.calls.reads;
    const reconciled = page.waitForResponse(response => response.url().endsWith('/admin/ops/storage/database-maintenance')
      && response.request().method() === 'GET' && response.ok());
    await page.getByTestId('maintenance-start').click();
    await reconciled;
    expect(f.calls.reads).toBe(beforeStart + 1);
    await expect(page.getByTestId('database-maintenance-run')).toContainText(incremental ? '下次自动开始于' : '等待执行');
    expect(f.calls.starts).toHaveLength(1); expect(f.calls.starts[0].exclusive_lock_confirmed).toBe(true);
    await expect.poll(() => f.streams.size).toBe(1);
    if (width === 1440) {
      const beforeReconnect = f.calls.reads; f.disconnect();
      await expect.poll(() => f.calls.reads).toBe(beforeReconnect + 1);
      await expect(page.getByTestId('database-maintenance-run')).toContainText(incremental ? '下次自动开始于' : '等待执行');
    }
    const reads = f.calls.reads; await page.waitForTimeout(1600); expect(f.calls.reads).toBe(reads);
    if (incremental) {
      const paused = {
        ...f.status.active!, state: 'running' as const, version: 5,
        wait: { code: 'DATABASE_MAINTENANCE_INCREMENTAL_WAL_BUDGET' as const },
      };
      f.status.active = paused;
      f.status.runs = [paused];
      f.emit();
      await expect(page.getByTestId('database-maintenance-run')).toContainText('等待 WAL 压力缓解');
      const waitingForLock = { ...paused, version: 6, wait: { code: 'DATABASE_MAINTENANCE_LOCK_TIMEOUT' as const } };
      f.status.active = waitingForLock;
      f.status.runs = [waitingForLock];
      f.emit();
      await expect(page.getByTestId('database-maintenance-run')).toContainText('等待表锁释放');
      const waitingForTransaction = { ...paused, version: 7, wait: { code: 'DATABASE_MAINTENANCE_INCREMENTAL_LONG_TRANSACTION' as const } };
      f.status.active = waitingForTransaction;
      f.status.runs = [waitingForTransaction];
      f.emit();
      await expect(page.getByTestId('database-maintenance-run')).toContainText('等待长事务结束');
      await expect(page.getByTestId('maintenance-cancel-run')).toBeVisible();
      expect(f.calls.starts).toHaveLength(1);
    }
    const partial = width === 390;
    const done = { ...maintenanceRun('completed', f.calls.starts[0].request_id), mode, tables: [table], version: 8, preview_id: f.calls.starts[0].preview_id };
    if (incremental) {
      Object.assign(done, plan, { plan_id: done.id, window_starts_at: f.status.active!.window_starts_at, window_ends_at: f.status.active!.window_ends_at });
    }
    done.steps = done.steps.filter(row => done.tables.includes(row.table_id)).map(step => {
      const batches: NonNullable<typeof step.incremental_batches> = [{ round: 1, elapsed_ms: 8250, vacuum_attempts: 2, truncate_lock_waits: 1, heap_reclaimed_bytes: 8388608, table_change_bytes: -8388608 }];
      if (partial) batches.push({ round: 2, elapsed_ms: 14324, vacuum_attempts: 1, heap_reclaimed_bytes: 0, stop_phase: 'vacuum' });
      else batches.push({ round: 2, elapsed_ms: 8000, vacuum_attempts: 1, heap_reclaimed_bytes: 16777216, table_change_bytes: -16777216 });
      const incrementalProgress = incremental ? {
        incremental: partial ? { slices_completed: 1, heap_reclaimed_bytes: 8388608 } : { slices_completed: 2, heap_reclaimed_bytes: 25165824 },
        incremental_batches: batches,
        ...(partial ? {} : { incremental_stop_reason: 'time_budget' as const }),
      } : {};
      return { ...step, ...incrementalProgress, ...(partial ? { state: 'running' as const, finished_at: undefined } : {}) };
    });
    if (partial) {
      done.state = 'failed';
      done.problem = 'DATABASE_MAINTENANCE_INCREMENTAL_WAL_BUDGET';
      done.wal_stop = { phase: 'vacuum', metric: 'wal_file_bytes', observed_bytes: 848 * 2 ** 20, limit_bytes: 848 * 2 ** 20 };
    }
    const finalLabel = partial ? '执行停止' : '已完成';
    f.status.runs = [done]; f.status.active = undefined; f.status.snapshot = supportedSnapshot(); f.emit();
    const receipt = page.getByTestId('database-maintenance-run');
    await expect(receipt).toContainText(finalLabel);
    await expect(receipt).toContainText('选定表占用变化');
    if (incremental) {
      await expect(receipt).toContainText(partial ? '已完成 1 批' : '已完成 2 批');
      const batchDetails = receipt.getByTestId('maintenance-batch-details');
      await expect(batchDetails.getByText('重试 1 次')).toBeHidden();
      await batchDetails.getByText('查看每批结果').click();
      await expect(batchDetails).toContainText('重试 1 次');
      await expect(batchDetails).toContainText('有 1 次尝试等过截短锁');
      await expect(batchDetails).toContainText('表占用 −8 MiB');
      await expect(batchDetails).toContainText('第 2 轮');
      if (partial) await expect(batchDetails).toContainText('清理索引或截短表尾时停止');
      else await expect(receipt).toContainText('维护窗口剩余时间不足以开始下一批');
    }
    if (partial) {
      await expect(receipt).not.toContainText('正在整理');
      await expect(receipt).toContainText('清理索引与截断阶段检测到WAL 文件占用为 848 MiB，上限为 848 MiB');
    }
    await expect.poll(() => f.calls.reads).toBe(reads + (incremental ? 4 : 1));
    await page.getByTestId('maintenance-history').click(); await expect(page.getByRole('dialog')).toContainText(finalLabel); await page.keyboard.press('Escape'); await expect(page.getByRole('dialog')).toBeHidden();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true);
    await page.screenshot({ path: info.outputPath(`maintenance-completed-${width}.png`), fullPage: true });
    if (width === 1440) {
      await page.evaluate(() => { const session = JSON.parse(localStorage.getItem('powerx.session')!); session.sessionId = 'replacement-fixture-session'; localStorage.setItem('powerx.session', JSON.stringify(session)); window.dispatchEvent(new CustomEvent('powerx:auth-session-changed')); });
      await expect.poll(() => f.streams.size).toBe(0);
      await expect(page.getByTestId('database-maintenance-run')).toHaveCount(0);
    } else { await page.goto(`${baseURL}/`); await expect.poll(() => f.streams.size).toBe(0); }
  } finally { await f.close(); }
});

test('lost start response survives reload and cancels the original request', async ({ browser, baseURL }) => {
  const f = await fixture(browser, baseURL!, 1440), page = f.page;
  try {
    await f.open(); f.calls.loseStart = true;
    await page.getByTestId('maintenance-preview').click();
    await page.getByTestId('maintenance-confirm').click();
    await page.getByTestId('maintenance-confirm-lock').click();
    await page.getByTestId('maintenance-start').click();
    await expect(page.getByTestId('maintenance-start')).toBeDisabled(); await expect.poll(() => f.calls.starts.length).toBe(1);
    await expect(page.getByRole('dialog')).toContainText('核对原任务'); await page.keyboard.press('Escape');
    await f.open(false); await expect(page.getByTestId('maintenance-pending')).toBeVisible();
    await expect(page.getByTestId('maintenance-preview')).toBeDisabled();
    await page.getByTestId('maintenance-cancel-pending').click();
    await expect(page.getByTestId('database-maintenance-run')).toContainText('已取消');
    expect(f.calls.starts).toHaveLength(1); expect(f.calls.cancels).toHaveLength(1);
    expect(f.calls.cancels[0]).toMatchObject({ id: f.calls.starts[0].request_id, preview_id: f.calls.starts[0].preview_id, confirm: true });
    await expect(page.getByTestId('maintenance-pending')).toHaveCount(0);
  } finally { await f.close(); }
});

for (const width of [1440, 390]) test(`daily rotation requires explicit selection at ${width}px`, async ({ browser, baseURL }, info) => {
  const f = await fixture(browser, baseURL!, width), page = f.page;
  try {
    for (const row of f.status.snapshot.tables) row.incremental_problem = '';
    await f.open();
    const rotate = page.getByTestId('maintenance-rotation');
    await expect(rotate).toHaveCount(0);
    await page.getByTestId('maintenance-target').fill('30');
    await expect(rotate).not.toBeChecked();
    await rotate.check();
    const pace = page.getByTestId('maintenance-round');
    await expect(pace).toContainText('12 分钟');
    await pace.click();
    await page.getByRole('option', { name: '20 分钟', exact: true }).click();
    await page.getByTestId('maintenance-window').click();
    await page.getByRole('option', { name: '240 分钟', exact: true }).click();
    await expect(page.getByTestId('maintenance-second-start')).toHaveCount(0);
    await page.getByTestId('maintenance-second-enable').click();
    const second = page.getByTestId('maintenance-second-start');
    await expect(second).toHaveValue('15:00');
    await second.fill('04:00');
    await expect(page.getByTestId('maintenance-second-error')).toBeVisible();
    await expect(page.getByTestId('maintenance-preview')).toBeDisabled();
    await second.fill('15:00');
    await f.choose('容量概览', 'overview');
    await f.choose('数据库空间维护', 'databaseMaintenance');
    await expect(rotate).toBeChecked();
    await expect(second).toHaveValue('15:00');
    await expect(pace).toContainText('20 分钟');
    await expect(page.getByTestId('maintenance-second-duration')).toContainText('120 分钟');
    await page.getByTestId('maintenance-preview').click();
    await expect(page.getByTestId('maintenance-preview-detail')).toContainText('能力调用审计');
    await expect(page.getByTestId('maintenance-preview-detail')).toContainText('调用结果通知');
    await expect(page.getByTestId('maintenance-second-preview')).toContainText('15:00 UTC+08:00 · 120 分钟');
    await expect(page.getByTestId('maintenance-round-preview')).toContainText('20 分钟');
    expect(f.calls.previews[0].round_minutes).toBe(20);
    expect(f.calls.previews[0].other_daily_window).toEqual({ start_utc_minute: 420, window_minutes: 120 });
    await page.screenshot({ animations: 'disabled', path: info.outputPath(`schedule-${width}.png`) });
    expect(f.calls.previews[0].tables).toEqual(['capability-event-publications', 'capability-invocation-traces']);
    await page.getByTestId('maintenance-confirm').click();
    await page.getByTestId('maintenance-confirm-lock').click();
    await page.getByTestId('maintenance-start').click();
    await expect(page.getByTestId('maintenance-rotation-plan')).toBeVisible();
    await expect(page.getByTestId('maintenance-round-plan')).toContainText('20 分钟');
    await expect(page.getByTestId('maintenance-both-windows')).toContainText('02:00–06:00 / 15:00–17:00');
    await expect(page.getByTestId('database-maintenance-run')).toContainText('下次自动开始于');
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true);
    expect(f.calls.starts).toHaveLength(1);
  } finally { await f.close(); }
});

for (const width of [1440, 390]) test(`daily compaction measurements and current gap at ${width}px`, async ({ browser, baseURL }, info) => {
  const f = await fixture(browser, baseURL!, width), page = f.page;
  const gib = 2 ** 30;
  let reads = 0;
  try {
    f.status.snapshot.database_bytes = 37 * gib;
    const scheduled = maintenanceRun('scheduled');
    const start = new Date();
    start.setUTCHours(18, 0, 0, 0);
    start.setUTCDate(start.getUTCDate() + 1);
    Object.assign(scheduled, { mode: 'incremental', tables: [scheduled.tables[0]], target_database_bytes: 30 * gib,
      daily_start_utc_minute: 1080, window_minutes: 60, window_starts_at: start.toISOString(),
      window_ends_at: new Date(+start + 3600000).toISOString(), plan_id: scheduled.id });
    const previous = maintenanceRun('completed');
    previous.mode = 'incremental';
    previous.tables = previous.tables.slice(0, 1);
    previous.steps = [{ ...previous.steps[0]!, incremental: { slices_completed: 1, heap_reclaimed_bytes: gib } }];
    f.status.active = scheduled;
    f.status.runs = [scheduled, previous];
    const points = await page.evaluate(() => {
      const midnight = new Date().setHours(0, 0, 0, 0);
      return Array.from({ length: 289 }, (_, i) => ({ observed_at: new Date(midnight - (289 - i) * 300000).toISOString(),
        database_bytes: (i === 0 ? 38 : i === 1 ? 39 : 37) * 2 ** 30, used_bytes: null, available_bytes: null, coverage: 'partial' }));
    });
    await page.route('**/api/v1/admin/ops/storage/history', route => {
      reads++;
      return route.fulfill({ json: { code: 200, data: reads === 1 ? {} : { state: 'occupancy_only', rate_basis: 'ingress_not_instrumented',
        daily_increment_bytes: null, sample_count: points.length, expected_samples: 4032, missing_samples: 4032 - points.length,
        metric_changes: 0, unavailable_samples: 0, window_days: 14, points } } });
    });
    await f.open(false);
    await expect(page.getByTestId('maintenance-gap')).toContainText('7 GiB');
    await expect(page.getByTestId('database-maintenance-run')).toContainText('最近实测 37 GiB');
    await page.getByTestId('maintenance-target').fill('25');
    expect(reads).toBe(0);
    await page.getByTestId('maintenance-daily').click();
    const report = page.getByTestId('maintenance-daily-report');
    await expect(report.getByText('请求未完成', { exact: false })).toBeVisible();
    await expect(report.getByTestId('maintenance-daily-refresh')).toBeEnabled();
    await expect.poll(() => reads).toBe(1);
    await expect(report.getByTestId('maintenance-day')).toHaveCount(0);
    await report.getByTestId('maintenance-daily-refresh').click();
    const days = report.getByTestId('maintenance-day');
    await expect(days).toHaveCount(7);
    await expect(days.first()).toContainText('表回收量1 GiB');
    await expect(days.nth(1)).toContainText('观测增长1 GiB');
    await expect(days.nth(1)).toContainText('全库净变化−1 GiB');
    expect(await report.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
    await page.screenshot({ path: info.outputPath(`daily-report-${width}.png`) });
    await page.keyboard.press('Escape');
    await expect(report).toHaveCount(0);
    await expect(page.getByTestId('maintenance-target')).toHaveValue('25');
    expect(reads).toBe(2);
    expect(f.calls.starts).toHaveLength(0);
  } finally { await f.close(); }
});
