package storagegovrepo

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"
)

func TestIncrementalMovePreservesCancellation(t *testing.T) {
	for _, err := range []error{
		context.Canceled,
		context.DeadlineExceeded,
		&pgconn.PgError{Code: "57014", Message: "canceling statement due to user request"},
		&pgconn.PgError{Code: "55P03", Message: "lock not available"},
	} {
		require.ErrorIs(t, incrementalUpdateError(context.Background(), nil, err), err)
	}
}

func TestIncrementalMoveRollsBackBeforeSmallerWindow(t *testing.T) {
	dsn := os.Getenv("POWERX_STORAGE_CONTROL_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := context.Background()
	db, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	defer db.Close()
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	defer conn.Close()
	_, err = conn.ExecContext(ctx, "CREATE TEMP TABLE move_probe (id int primary key, value int)")
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx, "INSERT INTO move_probe VALUES (1,0),(2,0)")
	require.NoError(t, err)
	tx, err := conn.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, "UPDATE move_probe SET value=1 WHERE id=1")
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, "SET LOCAL statement_timeout='50ms'")
	require.NoError(t, err)
	_, slow := tx.ExecContext(ctx, "UPDATE move_probe SET value=2 FROM pg_sleep(1) WHERE id=2")
	require.Error(t, slow)
	require.ErrorIs(t, incrementalUpdateError(ctx, tx, slow), ErrIncrementalLimit)
	// 已结束的事务无法再确认回滚，不能据此重新执行写入。
	require.ErrorIs(t, incrementalUpdateError(ctx, tx, slow), sql.ErrTxDone)
	var sum int
	err = conn.QueryRowContext(ctx, "SELECT SUM(value) FROM move_probe").Scan(&sum)
	require.NoError(t, err)
	require.Zero(t, sum)
	_, err = conn.ExecContext(ctx, "UPDATE move_probe SET value=2 WHERE id=2")
	require.NoError(t, err)
}

func TestIncrementalWindowFollowsBudgetAndMeasuredReclaim(t *testing.T) {
	require.EqualValues(t, 1024, incrementalPageLimit(32<<20, 1<<30))
	require.EqualValues(t, 8192, incrementalPageLimit(20<<30, 256<<20))
	require.EqualValues(t, 16384, incrementalPageLimit(20<<30, 384<<20))
	require.EqualValues(t, 4096, incrementalPagesForWAL(64<<20))
	require.EqualValues(t, 2048, incrementalPagesForWAL(32<<20))
	require.EqualValues(t, 1024, incrementalPagesForWAL(8<<20))
	net := int64(-64 << 20)
	b := MaintenanceIncrementalBatch{VacuumAttempts: 1, HeapReclaimedBytes: 64 << 20, TableChangeBytes: &net}
	require.EqualValues(t, 16384, growIncrementalWindow(8192, 16384, b))
	require.EqualValues(t, 8192, growIncrementalWindow(8192, 8192, b))
	b.VacuumAttempts = 2
	require.EqualValues(t, 4096, growIncrementalWindow(8192, 16384, b))
}

func TestIncrementalResumesWithSmallerBatchAfterWALProtection(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
	defer cancel()
	resume := &MaintenanceIncrementalResume{pages: 4096}
	plan := MaintenanceIncrementalPlan{Until: time.Now().Add(time.Hour), Resume: resume}
	stop := &IncrementalWALStop{Phase: "relocation", Metric: "wal_file_bytes"}
	var attempted []int64
	var reclaimed bool
	targetReached := func(context.Context) (bool, error) { return reclaimed, nil }
	runSlice := func(_ context.Context, batch *MaintenanceIncrementalBatch) error {
		attempted = append(attempted, resume.pages)
		batch.TailPages = resume.pages
		if len(attempted) < 3 {
			return stop
		}
		reclaimed = true
		batch.HeapReclaimedBytes = batch.TailPages * incrementalBlockBytes
		return nil
	}
	var reports []MaintenanceIncrementalReport
	report := func(result MaintenanceIncrementalReport) error {
		reports = append(reports, result)
		return nil
	}

	for _, pages := range []int64{4096, 2048} {
		err := runIncrementalRounds(ctx, 64, plan, targetReached, runSlice, report)
		require.ErrorIs(t, err, stop)
		var stopped *IncrementalBatchStop
		require.ErrorAs(t, err, &stopped)
		require.Equal(t, pages, stopped.Batch.TailPages)
		require.Empty(t, reports)
	}
	require.NoError(t, runIncrementalRounds(ctx, 64, plan, targetReached, runSlice, report))
	require.Equal(t, []int64{4096, 2048, 1024}, attempted)
	require.Len(t, reports, 2)
	require.EqualValues(t, 1024, reports[0].Batch.TailPages)
	require.EqualValues(t, 8<<20, reports[0].Batch.HeapReclaimedBytes)
	require.Equal(t, "target_reached", reports[1].StopReason)
}

func TestIncrementalLegacyNotificationRequiresUntouchedMatchingEnvelope(t *testing.T) {
	dsn := os.Getenv("POWERX_STORAGE_CONTROL_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := context.Background()
	db, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	defer db.Close()
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	defer conn.Close()
	_, err = conn.ExecContext(ctx, `CREATE TEMP TABLE notification_probe (
 record_class varchar, status varchar, terminal_at timestamptz, deleted_at timestamptz,
 topic varchar, attempts bigint, publish_time timestamptz, delivery_receipt varchar,
 last_error text, trace_id varchar, tenant_uuid char(36), payload jsonb
)`)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx, `INSERT INTO notification_probe VALUES (
 'legacy_unclassified','pending',NULL,NULL,'_topic.integration.gateway.invocation.succeeded',
 0,NULL,'','','trace-fixture','a0000000-0000-0000-0000-000000000001',
 '{"trace_id":"trace-fixture","tenant_uuid":"a0000000-0000-0000-0000-000000000001","status":"completed"}')
`)
	require.NoError(t, err)
	for _, tc := range []struct {
		name    string
		changes string
		canMove bool
	}{
		{name: "untouched", canMove: true},
		{name: "old_null_error", changes: "last_error=NULL", canMove: true},
		{name: "attempted", changes: "attempts=1"},
		{name: "delivered", changes: "delivery_receipt='receipt'"},
		{name: "published_at", changes: "publish_time=now()"},
		{name: "delivery_error", changes: "last_error='prior failure'"},
		{name: "unknown_topic", changes: "topic='orders.created'"},
		{name: "mismatched_trace", changes: "trace_id='another-trace'"},
		{name: "mismatched_tenant", changes: "tenant_uuid='b0000000-0000-0000-0000-000000000001'"},
		{name: "no_identity", changes: "payload=payload-'trace_id'"},
		{name: "not_terminal_result", changes: `payload=jsonb_set(payload,'{status}','"running"')`},
		{name: "already_terminal_notice", changes: "terminal_at=now(),status='quarantined'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, err := conn.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer tx.Rollback()
			if tc.changes != "" {
				_, err = tx.ExecContext(ctx, "UPDATE notification_probe SET "+tc.changes)
				require.NoError(t, err)
			}
			var allowed bool
			err = tx.QueryRowContext(ctx, "SELECT "+incrementalNotificationEligible+
				" FROM notification_probe AS entry WHERE "+incrementalRange,
				incrementalTID(0), incrementalTID(1), "capability_invocation_notification").Scan(&allowed)
			require.NoError(t, err)
			require.Equal(t, tc.canMove, allowed)
		})
	}
}

func TestIncrementalTailExcludesProtectedPage(t *testing.T) {
	dsn := os.Getenv("POWERX_STORAGE_CONTROL_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := context.Background()
	db, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	defer db.Close()
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	defer conn.Close()
	_, err = conn.ExecContext(ctx, `CREATE TEMP TABLE suf_probe (record_class varchar, completed_at timestamptz, deleted_at timestamptz, status varchar, request_payload text, response_payload text)`)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx, `INSERT INTO suf_probe VALUES ('legacy_unclassified',now(),NULL,'success',NULL,NULL)`)
	require.NoError(t, err)
	table := MaintenanceTable{ID: incrementalAuditTable}
	// A protected row on the final page still prevents any move. With an
	// empty suffix no earlier FSM capacity is required, even if the protected page is full.
	_, err = incrementalTailStart(ctx, conn, "pg_temp.suf_probe", "unused", table, 0, 1)
	require.ErrorIs(t, err, ErrIncrementalProtected)
	_, err = conn.ExecContext(ctx, `ALTER TABLE suf_probe ALTER COLUMN request_payload SET STORAGE PLAIN`)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx, `INSERT INTO suf_probe SELECT 'capability_invocation_audit',now(),NULL,'success',repeat('x',6000),NULL FROM generate_series(1,2000)`)
	require.NoError(t, err)
	var end int64
	require.NoError(t, conn.QueryRowContext(ctx, `SELECT pg_relation_size('pg_temp.suf_probe')/8192`).Scan(&end))
	_, err = conn.ExecContext(ctx, `DELETE FROM suf_probe WHERE record_class='capability_invocation_audit'`)
	require.NoError(t, err)
	start, err := incrementalTailStart(ctx, conn, "pg_temp.suf_probe", "unused", table, 0, end)
	require.NoError(t, err)
	require.EqualValues(t, 1, start)
	_, err = conn.ExecContext(ctx, `DELETE FROM suf_probe`)
	require.NoError(t, err)
	start, err = incrementalTailStart(ctx, conn, "pg_temp.suf_probe", "unused", table, 0, end)
	require.NoError(t, err)
	require.Zero(t, start)
}

func TestIncrementalHealthyVacuumSurvivesRoundBoundary(t *testing.T) {
	for _, tc := range []struct {
		name string
		pace time.Duration
		want []int
	}{
		{"default", 0, []int{1, 1, 2}},
		{"five minutes", 5 * time.Minute, []int{1, 2, 3}},
		{"twenty minutes", 20 * time.Minute, []int{1, 1, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 4*time.Hour)
				defer cancel()
				end, _ := ctx.Deadline()
				progress := &MaintenanceIncrementalResume{pages: 4096}
				plan := MaintenanceIncrementalPlan{Until: end, RoundDuration: tc.pace, Resume: progress}
				// Reproduce the three growing slices, including the final VACUUM.
				durations := []int{166874, 238965, 314100}
				var rounds []int
				err := runIncrementalRounds(ctx, 64, plan,
					func(context.Context) (bool, error) { return len(rounds) == len(durations), nil },
					func(work context.Context, batch *MaintenanceIncrementalBatch) error {
						batch.TailPages = progress.pages
						time.Sleep(time.Duration(durations[len(rounds)]) * time.Millisecond)
						return work.Err()
					}, func(r MaintenanceIncrementalReport) error {
						if r.Batch == nil {
							require.Equal(t, "target_reached", r.StopReason)
						} else {
							rounds = append(rounds, r.Batch.Round)
							progress.pages *= 2
						}
						return nil
					})
				require.NoError(t, err)
				require.Equal(t, tc.want, rounds)
			})
		})
	}
}

func TestIncrementalKeepsProvenSizeNearWindowEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Minute)
		defer cancel()
		end, _ := ctx.Deadline()
		progress := &MaintenanceIncrementalResume{pages: 4096}
		plan := MaintenanceIncrementalPlan{Until: end, RoundDuration: 5 * time.Minute, Resume: progress}
		var rounds []int
		var reason string
		err := runIncrementalRounds(ctx, 64, plan,
			func(context.Context) (bool, error) { return false, nil },
			func(work context.Context, batch *MaintenanceIncrementalBatch) error {
				require.EqualValues(t, 4096, progress.pages)
				batch.TailPages = progress.pages
				time.Sleep(5*time.Minute + 10*time.Second)
				return work.Err()
			}, func(r MaintenanceIncrementalReport) error {
				if r.Batch == nil {
					reason = r.StopReason
				} else {
					rounds = append(rounds, r.Batch.Round)
					progress.pages *= 2
				}
				return nil
			})
		require.NoError(t, err)
		require.Equal(t, []int{1, 2}, rounds)
		require.Equal(t, "time_budget", reason)
	})
}

func TestIncrementalPacingRespectsHardStop(t *testing.T) {
	for _, manual := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Minute)
			defer cancel()
			want := context.DeadlineExceeded
			if manual {
				time.AfterFunc(7*time.Minute, cancel)
				want = context.Canceled
			}
			end, _ := ctx.Deadline()
			err := runIncrementalRounds(ctx, 64, MaintenanceIncrementalPlan{Until: end, RoundDuration: 5 * time.Minute},
				func(context.Context) (bool, error) { return false, nil },
				func(work context.Context, batch *MaintenanceIncrementalBatch) error {
					<-work.Done()
					return work.Err()
				}, func(MaintenanceIncrementalReport) error {
					t.Fatal("cancelled work cannot be counted as complete")
					return nil
				})
			require.ErrorIs(t, err, want)
			require.ErrorIs(t, ctx.Err(), want)
		})
	}
}

func TestIncrementalContinuesAfterRoundTimeBudget(t *testing.T) {
	for _, tt := range []struct {
		name       string
		continuous bool
		targetAt   int
		wantRounds []int
		wantStop   string
	}{
		{"legacy request", false, 0, []int{0, 0}, "time_budget"},
		{"continue to target", true, 3, []int{1, 1, 2}, "target_reached"},
		{"continue until approved window", true, 0, []int{1, 1, 2}, "time_budget"},
		{"target already reached", true, -1, nil, "target_reached"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 19*time.Minute)
				defer cancel()
				var rounds []int
				var reason string
				var deadlines []time.Time
				targetReached := func(context.Context) (bool, error) {
					return tt.targetAt == -1 || tt.targetAt > 0 && tt.targetAt == len(rounds), nil
				}
				runSlice := func(ctx context.Context, _ *MaintenanceIncrementalBatch) error {
					deadline, ok := ctx.Deadline()
					require.True(t, ok)
					deadlines = append(deadlines, deadline)
					time.Sleep(5 * time.Minute)
					return ctx.Err()
				}
				report := func(report MaintenanceIncrementalReport) error {
					if report.Batch != nil {
						require.EqualValues(t, (5 * time.Minute).Milliseconds(), report.Batch.ElapsedMS)
						rounds = append(rounds, report.Batch.Round)
					} else {
						reason = report.StopReason
					}
					return nil
				}
				var plan MaintenanceIncrementalPlan
				if tt.continuous {
					plan.Until, _ = ctx.Deadline()
				}
				require.NoError(t, runIncrementalRounds(ctx, 64, plan, targetReached, runSlice, report))
				require.Equal(t, tt.wantRounds, rounds)
				require.Equal(t, tt.wantStop, reason)
				if len(deadlines) == 3 {
					windowEnd, _ := ctx.Deadline()
					require.Equal(t, deadlines[0], deadlines[1])
					require.Equal(t, windowEnd, deadlines[2])
				}
			})
		})
	}
}

func TestIncrementalDoesNotContinueAfterBatchProtection(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
	defer cancel()
	attempts := 0
	err := runIncrementalRounds(ctx, 1, MaintenanceIncrementalPlan{Until: time.Now().Add(time.Hour)}, func(context.Context) (bool, error) { return false, nil },
		func(_ context.Context, batch *MaintenanceIncrementalBatch) error {
			attempts++
			batch.StopPhase = "vacuum"
			return ErrIncrementalNoReclaim
		}, func(MaintenanceIncrementalReport) error {
			t.Fatal("an unsuccessful batch cannot schedule another round")
			return nil
		})
	require.ErrorIs(t, err, ErrIncrementalNoReclaim)
	require.Equal(t, 1, attempts)
}

func TestIncrementalRelocationRetriesAfterTableLockReleased(t *testing.T) {
	dsn := os.Getenv("POWERX_STORAGE_CONTROL_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	db, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	defer db.Close()
	name := pgx.Identifier{"public", "lock_retry_" + uuid.NewString()}.Sanitize()
	_, err = db.ExecContext(ctx, `CREATE TABLE `+name+` (
		id integer PRIMARY KEY, deleted_at timestamptz, record_class varchar(64), status varchar(32),
		topic varchar(256), payload jsonb NOT NULL, terminal_at timestamptz
	) WITH (autovacuum_enabled=false)`)
	require.NoError(t, err)
	defer db.ExecContext(context.Background(), `DROP TABLE `+name)
	_, err = db.ExecContext(ctx, `INSERT INTO `+name+`
		SELECT n, NULL, 'capability_invocation_notification', 'published',
		       '_topic.integration.gateway.invocation.succeeded', to_jsonb(repeat(md5(n::text), 12)), now()
		FROM generate_series(1,1100) AS n`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `DELETE FROM `+name+` WHERE id <= 1000`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `VACUUM (TRUNCATE FALSE) `+name)
	require.NoError(t, err)
	var table MaintenanceTable
	table.ID = IncrementalMaintenanceTable
	err = db.QueryRowContext(ctx, `SELECT oid, pg_relation_filenode(oid), pg_relation_size(oid), pg_total_relation_size(oid)
		FROM pg_class WHERE oid = to_regclass($1)`, name).Scan(&table.OID, &table.filenode, &table.HeapBytes, &table.TotalBytes)
	require.NoError(t, err)
	end := table.HeapBytes / incrementalBlockBytes
	require.Greater(t, end, int64(1))
	var tailRows int
	countTail := `SELECT count(*) FROM ` + name + ` WHERE ctid >= $1::tid`
	require.NoError(t, db.QueryRowContext(ctx, countTail, incrementalTID(end-1)).Scan(&tailRows))
	require.Positive(t, tailRows)
	digestRows := `SELECT md5(string_agg(entry::text, '' ORDER BY id)) FROM ` + name + ` AS entry`
	var before string
	require.NoError(t, db.QueryRowContext(ctx, digestRows).Scan(&before))

	holder, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer holder.Rollback()
	_, err = holder.ExecContext(ctx, `LOCK TABLE `+name+` IN SHARE UPDATE EXCLUSIVE MODE`)
	require.NoError(t, err)
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	defer conn.Close()

	wait, stop := context.WithTimeout(ctx, time.Second)
	err = prepareIncrementalTail(wait, conn, name, table, end-1, end, func() error { return nil }, func() error { return nil }, 1<<30)
	stop()
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorIs(t, err, ErrIncrementalTableLock)

	checks := 0
	err = prepareIncrementalTail(ctx, conn, name, table, end-1, end, func() error {
		checks++
		if checks == 2 {
			return holder.Rollback()
		}
		return nil
	}, func() error { return nil }, 1<<30)
	require.NoError(t, err)
	require.Equal(t, 2, checks)
	require.NoError(t, db.QueryRowContext(ctx, countTail, incrementalTID(end-1)).Scan(&tailRows))
	require.Zero(t, tailRows)
	var after string
	require.NoError(t, db.QueryRowContext(ctx, digestRows).Scan(&after))
	require.Equal(t, before, after)
}
