package storagegov

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	coremodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/storage_governance"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func TestDatabaseMaintenanceNativePostgresRootTimeoutAndRecovery(t *testing.T) {
	s, _ := maintenanceNative(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	require.NoError(t, s.checkMaintenanceRoot(ctx, 7))
	pool, err := s.opts.DB.DB()
	require.NoError(t, err)
	lock, err := pool.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer lock.Rollback()
	// 只锁住本测试专属 schema 中的模拟账号表，强制触发一次真实的查询超时。
	table := pgx.Identifier{coremodel.PowerXSchema, "iam_user"}.Sanitize()
	_, err = lock.ExecContext(ctx, "LOCK TABLE "+table+" IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)
	short, stop := context.WithTimeout(ctx, 300*time.Millisecond)
	err = s.checkMaintenanceRoot(short, 7)
	require.ErrorIs(t, short.Err(), context.DeadlineExceeded)
	stop()
	require.Equal(t, 503, dto.StatusCode(err))
	require.Equal(t, maintenanceRootCheckUnavailable, dto.CodeOf(err))
	require.NoError(t, lock.Rollback())
	require.NoError(t, s.checkMaintenanceRoot(ctx, 7))
	_, err = pool.ExecContext(ctx, "UPDATE "+table+" SET is_root=false WHERE id=7")
	require.NoError(t, err)
	err = s.checkMaintenanceRoot(ctx, 7)
	require.Equal(t, 403, dto.StatusCode(err))
	require.Equal(t, maintenanceRootRevoked, dto.CodeOf(err))
}

func TestDatabaseMaintenanceRootLookup(t *testing.T) {
	s, _, _ := maintenanceFixture(t)
	r := repo.NewDatabaseMaintenanceRepository(s.opts.DB, "", "")
	require.NoError(t, s.opts.DB.Exec("CREATE TABLE iam_user (id INTEGER, is_root BOOLEAN, status INTEGER, deleted_at TEXT)").Error)
	require.NoError(t, s.opts.DB.Exec("INSERT INTO iam_user VALUES (0,true,1,NULL),(1,true,1,NULL),(2,false,1,NULL),(3,true,0,NULL),(4,true,1,'deleted')").Error)
	for actor := uint64(0); actor <= 5; actor++ {
		active, err := r.RootActive(t.Context(), actor)
		require.NoError(t, err)
		require.Equal(t, actor == 1, active)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	active, err := r.RootActive(cancelled, 1)
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, active)

	// Borrow the fixture's only connection. The active account remains valid
	// even when the next lookup times out waiting for a pool slot.
	s.maintenance.backend = r
	pool, err := s.opts.DB.DB()
	require.NoError(t, err)
	conn, err := pool.Conn(t.Context())
	require.NoError(t, err)
	before := pool.Stats().WaitCount
	check, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
	err = s.checkMaintenanceRoot(check, 1)
	stop()
	require.NoError(t, conn.Close())
	require.Greater(t, pool.Stats().WaitCount, before)
	require.Equal(t, maintenanceRootCheckUnavailable, dto.CodeOf(err))
	require.NoError(t, s.checkMaintenanceRoot(t.Context(), 1))
	require.Equal(t, "DATABASE_MAINTENANCE_ROOT_REVOKED", dto.CodeOf(s.checkMaintenanceRoot(t.Context(), 2)))
}

func TestDatabaseMaintenanceRootAPIFailsClosed(t *testing.T) {
	s, backend, _ := maintenanceFixture(t)
	for _, failure := range []error{context.DeadlineExceeded, errors.New("unreadable IAM record")} {
		backend.rootCheck = func(context.Context, uint64) (bool, error) { return true, failure }
		status, err := s.DatabaseMaintenance(controlRoot())
		require.Equal(t, 503, dto.StatusCode(err))
		require.Equal(t, maintenanceRootCheckUnavailable, dto.CodeOf(err))
		require.Nil(t, status.Snapshot)
		require.NotContains(t, err.Error(), failure.Error())
	}
	backend.rootCheck = nil
	backend.revoked.Store(true)
	_, err := s.DatabaseMaintenance(controlRoot())
	require.Equal(t, 403, dto.StatusCode(err))
	require.Equal(t, "DATABASE_MAINTENANCE_ROOT_REVOKED", dto.CodeOf(err))
}

func TestDatabaseMaintenanceRootCheckDoesNotMaskCommandFailure(t *testing.T) {
	unavailable := controlError(503, maintenanceRootCheckUnavailable)
	revoked := controlError(403, maintenanceRootRevoked)
	for _, failure := range []error{errors.New("unknown commit outcome"), &pgconn.PgError{Code: "42501"}, &pgconn.PgError{Code: "57014"}, revoked} {
		err, cause := maintenanceCommandResult(failure, unavailable)
		require.ErrorIs(t, err, failure)
		require.Nil(t, maintenancePause(err, cause))
	}
	err, cause := maintenanceCommandResult(nil, revoked)
	require.ErrorIs(t, err, revoked)
	require.Nil(t, maintenancePause(err, cause))
}

func TestDatabaseMaintenanceRootRecheck(t *testing.T) {
	for _, tc := range []struct {
		name   string
		start  bool
		revoke bool
		cancel bool
	}{
		{name: "before_admission", start: true},
		{name: "monitor_deadline"},
		{name: "revoked_while_waiting", revoke: true},
		{name: "cancelled_while_waiting", cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, backend, bus := maintenanceFixture(t)
				run := queueTimeoutWindow(t, s, DatabaseMaintenancePreview{})
				reviewer := reqctx.WithClaims(context.Background(), &reqctx.CoreXClaims{IsRoot: true, UserID: 8, Scope: "access"})
				var checks atomic.Int32
				backend.rootCheck = func(ctx context.Context, actor uint64) (bool, error) {
					if actor != run.Actor || !tc.start && backend.executed.Load() == 0 {
						return true, nil
					}
					switch checks.Add(1) {
					case 1:
						// Exhaust the actual check budget without cancelling the delivery.
						<-ctx.Done()
						return false, ctx.Err()
					case 2:
						return false, context.DeadlineExceeded
					default:
						return !tc.revoke, nil
					}
				}
				backend.onExecute = func(ctx context.Context) error {
					if !tc.start && backend.executed.Load() == 1 {
						<-ctx.Done()
						return ctx.Err()
					}
					return nil
				}
				start := time.Now()
				done := make(chan error, 1)
				go func() { done <- s.applyDatabaseMaintenance(t.Context(), maintenanceDelivery(s, run)) }()
				time.Sleep(6 * time.Second)
				synctest.Wait()
				waiting, err := s.DatabaseMaintenanceRun(reviewer, run.ID)
				require.NoError(t, err)
				require.Equal(t, "running", waiting.State)
				require.Equal(t, &DatabaseMaintenanceWait{Code: maintenanceRootCheckUnavailable}, waiting.Wait)
				require.Nil(t, waiting.Session)
				require.False(t, backend.active.Load())
				require.Zero(t, bus.completed.Load())
				previous := int32(1)
				if tc.start {
					previous = 0
					require.Empty(t, waiting.ReservationID)
				}
				require.Equal(t, previous, backend.executed.Load())
				time.Sleep(30 * time.Second)
				synctest.Wait()
				require.EqualValues(t, 2, checks.Load())
				require.Equal(t, previous, backend.executed.Load())
				if tc.cancel {
					_, err = s.CancelDatabaseMaintenance(reviewer, run.ID)
					require.NoError(t, err)
				}
				require.NoError(t, <-done)
				status, err := s.DatabaseMaintenance(reviewer)
				require.NoError(t, err)
				require.Nil(t, status.Active)
				require.Len(t, status.Runs, 1)
				final := status.Runs[0]
				require.Equal(t, run.ID, final.ID)
				require.Nil(t, final.Wait)
				require.EqualValues(t, 1, bus.completed.Load())
				require.EqualValues(t, 1, bus.acked.Load())
				if tc.revoke || tc.cancel {
					require.Equal(t, "cancelled", final.State)
					require.Equal(t, previous, backend.executed.Load())
					if tc.revoke {
						require.Equal(t, "DATABASE_MAINTENANCE_ROOT_REVOKED", final.Problem)
					} else {
						require.EqualValues(t, 2, checks.Load())
					}
					return
				}
				require.GreaterOrEqual(t, time.Since(start), time.Minute)
				require.Equal(t, "completed", final.State, final.Problem)
				require.Equal(t, previous+1, backend.executed.Load())
				require.Len(t, final.Steps, 1)
				snap, err := s.opts.Budget.Status(t.Context())
				require.NoError(t, err)
				require.Empty(t, snap.Active)
			})
		})
	}
}

func TestDatabaseMaintenanceRootTimeoutPreservesPlan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(6*time.Hour + 56*time.Minute) // 14:56 in Beijing
		s, backend, _ := maintenanceFixture(t)
		backend.snapshot.DatabaseBytes = 19 << 30
		afternoon, morning, round := 5*60, 18*60, 12
		backend.candidate = func(string) (int64, error) { return 1 << 30, nil }
		preview, err := s.PreviewDatabaseMaintenance(controlRoot(), DatabaseMaintenancePreview{
			Mode: repo.IncrementalMaintenanceMode, RoundMinutes: &round,
			Tables:              []string{"capability-invocation-traces", repo.IncrementalMaintenanceTable},
			TargetDatabaseBytes: 15 << 30, DailyStartUTCMinute: &afternoon, WindowMinutes: 120,
			OtherDailyWindow: &MaintenanceDailyWindow{StartUTCMinute: &morning, WindowMinutes: 240},
		})
		require.NoError(t, err)
		run, err := s.StartDatabaseMaintenanceRequest(controlRoot(), DatabaseMaintenanceRequest{
			RequestID: uuid.NewString(), PreviewID: preview.ID, Confirm: true, ExclusiveLockConfirmed: true,
		})
		require.NoError(t, err)
		backend.rootCheck = func(context.Context, uint64) (bool, error) {
			if backend.executed.Load() == 1 {
				return false, context.DeadlineExceeded
			}
			return true, nil
		}
		backend.onExecute = func(ctx context.Context) error {
			<-ctx.Done()
			return context.Cause(ctx)
		}
		require.NoError(t, s.applyDatabaseMaintenance(t.Context(), maintenanceDelivery(s, run)))
		backend.rootCheck = nil
		status, err := s.DatabaseMaintenance(controlRoot())
		require.NoError(t, err)
		require.Len(t, status.Runs, 2)
		require.Equal(t, "window_ended", status.Runs[1].State)
		require.Equal(t, maintenanceRootCheckUnavailable, status.Runs[1].Problem)
		require.NotNil(t, status.Active)
		next := status.Active
		require.Equal(t, "scheduled", next.State)
		require.Equal(t, run.PlanID, next.PlanID)
		require.Equal(t, run.TargetDatabaseBytes, next.TargetDatabaseBytes)
		require.Equal(t, round, *next.RoundMinutes)
		require.ElementsMatch(t, run.Tables, next.Tables)
		require.Equal(t, morning, *next.DailyStartUTCMinute)
		require.Equal(t, afternoon, *next.OtherDailyWindow.StartUTCMinute)
		require.Equal(t, 240, next.WindowMinutes)
		require.EqualValues(t, 1, backend.executed.Load())
		// The next delivery checks the submitter again, even with an existing plan.
		time.Sleep(time.Until(*next.WindowStartsAt))
		backend.revoked.Store(true)
		require.NoError(t, s.applyDatabaseMaintenance(t.Context(), maintenanceDelivery(s, *next)))
		backend.revoked.Store(false)
		status, err = s.DatabaseMaintenance(controlRoot())
		require.NoError(t, err)
		require.Nil(t, status.Active)
		require.Equal(t, "DATABASE_MAINTENANCE_ROOT_REVOKED", status.Runs[0].Problem)
		require.EqualValues(t, 1, backend.executed.Load())
	})
}

func TestDatabaseMaintenanceRootTimeoutDoesNotReplayUnverifiedSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, backend, _ := maintenanceFixture(t)
		minute := 0
		run := queueTimeoutWindow(t, s, DatabaseMaintenancePreview{
			TargetDatabaseBytes: backend.snapshot.DatabaseBytes - 1, DailyStartUTCMinute: &minute,
		})
		s.maintenance.backend = &drainingMaintenanceBackend{backend, func(context.Context, repo.MaintenanceSession, bool) (bool, error) {
			return false, context.DeadlineExceeded
		}}
		backend.rootCheck = func(context.Context, uint64) (bool, error) {
			if backend.active.Load() && backend.executed.Load() == 1 {
				return false, context.DeadlineExceeded
			}
			return true, nil
		}
		backend.onExecute = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
		require.NoError(t, s.applyDatabaseMaintenance(t.Context(), maintenanceDelivery(s, run)))
		status, err := s.DatabaseMaintenance(controlRoot())
		require.NoError(t, err)
		require.Len(t, status.Runs, 1)
		require.Equal(t, "unconfirmed", status.Runs[0].State)
		require.Nil(t, status.Runs[0].Wait)
		require.NotNil(t, status.Runs[0].Session)
		require.EqualValues(t, 1, backend.executed.Load())
		snap, err := s.opts.Budget.Status(t.Context())
		require.NoError(t, err)
		require.Len(t, snap.Active, 1)
	})
}
