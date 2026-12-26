package storagegov

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/storage_governance"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

// The pgx caller can return before PostgreSQL has finished handling its cancel.
type drainingMaintenanceBackend struct {
	*maintenanceFixtureBackend
	check func(context.Context, repo.MaintenanceSession, bool) (bool, error)
}

func (b *drainingMaintenanceBackend) SessionActive(ctx context.Context, session repo.MaintenanceSession, cancel bool) (bool, error) {
	return b.check(ctx, session, cancel)
}

func queueTimeoutWindow(t *testing.T, s *Service, input DatabaseMaintenancePreview) DatabaseMaintenanceRun {
	t.Helper()
	input.Mode = repo.IncrementalMaintenanceMode
	input.Tables = []string{repo.IncrementalMaintenanceTable}
	if input.WindowMinutes == 0 {
		input.WindowMinutes = 12
	}
	p, err := s.PreviewDatabaseMaintenance(controlRoot(), input)
	require.NoError(t, err)
	run, err := s.StartDatabaseMaintenanceRequest(controlRoot(), DatabaseMaintenanceRequest{
		RequestID: uuid.NewString(), PreviewID: p.ID, Confirm: true, ExclusiveLockConfirmed: true,
	})
	require.NoError(t, err)
	return run
}

func TestDatabaseMaintenanceWaitsForCancellingSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, backend, bus := maintenanceFixture(t)
		run := queueTimeoutWindow(t, s, DatabaseMaintenancePreview{})
		checks := 0
		var first repo.MaintenanceSession
		s.maintenance.backend = &drainingMaintenanceBackend{backend, func(_ context.Context, session repo.MaintenanceSession, cancel bool) (bool, error) {
			require.False(t, cancel)
			require.EqualValues(t, 1, backend.executed.Load())
			checks++
			if checks == 1 {
				first = session
				require.Equal(t, "px.dbmaint."+run.ID, first.Application)
				return true, nil
			}
			require.Equal(t, first, session)
			return false, nil
		}}
		backend.onExecute = func(context.Context) error {
			if backend.executed.Load() == 1 {
				return repo.ErrIncrementalWALProbeTimeout
			}
			require.GreaterOrEqual(t, checks, 2)
			return nil
		}
		start := time.Now()
		require.NoError(t, s.applyDatabaseMaintenance(t.Context(), maintenanceDelivery(s, run)))
		finished, err := s.DatabaseMaintenanceRun(controlRoot(), run.ID)
		require.NoError(t, err)
		require.Equal(t, "completed", finished.State, finished.Problem)
		require.GreaterOrEqual(t, time.Since(start), 30*time.Second)
		require.EqualValues(t, 2, backend.executed.Load())
		require.Len(t, finished.Steps, 1)
		require.EqualValues(t, 1, bus.completed.Load())
		require.EqualValues(t, 1, bus.acked.Load())
		snapshot, err := s.opts.Budget.Status(t.Context())
		require.NoError(t, err)
		require.Empty(t, snapshot.Active)
	})
}

func TestDatabaseMaintenanceWALProbeTimeoutRetainsDualSchedule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// 14:56 Beijing. Four minutes left cannot admit a recheck and a batch.
		time.Sleep(6*time.Hour + 56*time.Minute)
		s, backend, _ := maintenanceFixture(t)
		backend.snapshot.DatabaseBytes = 25<<30 + 193<<20
		afternoon, morning := 5*60, 18*60
		run := queueTimeoutWindow(t, s, DatabaseMaintenancePreview{
			TargetDatabaseBytes: 25 << 30, DailyStartUTCMinute: &afternoon, WindowMinutes: 120,
			OtherDailyWindow: &MaintenanceDailyWindow{StartUTCMinute: &morning, WindowMinutes: 240},
		})
		require.Equal(t, "queued", run.State)
		backend.onExecute = func(context.Context) error { return repo.ErrIncrementalWALProbeTimeout }
		require.NoError(t, s.applyDatabaseMaintenance(t.Context(), maintenanceDelivery(s, run)))
		receipt, err := s.DatabaseMaintenanceRun(controlRoot(), run.ID)
		require.NoError(t, err)
		require.Equal(t, "window_ended", receipt.State)
		require.Equal(t, maintenanceBudgetUnavailable, receipt.Problem)
		require.Nil(t, receipt.WALStop)
		require.Nil(t, receipt.Session)
		status, err := s.DatabaseMaintenance(controlRoot())
		require.NoError(t, err)
		require.NotNil(t, status.Active)
		next := *status.Active
		require.Equal(t, "scheduled", next.State)
		require.Equal(t, run.PlanID, next.PlanID)
		require.Equal(t, run.TargetDatabaseBytes, next.TargetDatabaseBytes)
		require.Equal(t, morning, *next.DailyStartUTCMinute)
		require.Equal(t, afternoon, *next.OtherDailyWindow.StartUTCMinute)
		require.Equal(t, 240, next.WindowMinutes)
		require.EqualValues(t, 1, backend.executed.Load())
		// Deliver the registered successor. A measured goal ends the plan.
		time.Sleep(time.Until(*next.WindowStartsAt))
		backend.onExecute = func(context.Context) error {
			backend.snapshot.DatabaseBytes = next.TargetDatabaseBytes
			return nil
		}
		require.NoError(t, s.applyDatabaseMaintenance(t.Context(), maintenanceDelivery(s, next)))
		status, err = s.DatabaseMaintenance(controlRoot())
		require.NoError(t, err)
		require.Nil(t, status.Active)
		require.Equal(t, "completed", status.Runs[0].State)
		require.EqualValues(t, 2, backend.executed.Load())
	})
}

func TestDatabaseMaintenanceWindowCanCloseDuringSessionExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Hour - 50*time.Millisecond)
		s, backend, _ := maintenanceFixture(t)
		minute := 0
		run := queueTimeoutWindow(t, s, DatabaseMaintenancePreview{
			TargetDatabaseBytes: backend.snapshot.DatabaseBytes - 1, DailyStartUTCMinute: &minute, WindowMinutes: 60,
		})
		backend.onExecute = func(context.Context) error { return repo.ErrIncrementalWALProbeTimeout }
		checks := 0
		s.maintenance.backend = &drainingMaintenanceBackend{backend, func(_ context.Context, _ repo.MaintenanceSession, cancel bool) (bool, error) {
			require.False(t, cancel)
			checks++
			return checks == 1, nil
		}}
		require.NoError(t, s.applyDatabaseMaintenance(t.Context(), maintenanceDelivery(s, run)))
		status, err := s.DatabaseMaintenance(controlRoot())
		require.NoError(t, err)
		require.NotNil(t, status.Active)
		require.Equal(t, "scheduled", status.Active.State)
		require.Equal(t, run.PlanID, status.Active.PlanID)
		require.Equal(t, *run.WindowStartsAt, status.Active.WindowStartsAt.AddDate(0, 0, -1))
		require.Equal(t, 2, checks)
		require.EqualValues(t, 1, backend.executed.Load())
	})
}

func TestDatabaseMaintenanceWALProbeCannotReplayUnverifiedSession(t *testing.T) {
	for _, failedLookup := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			s, backend, _ := maintenanceFixture(t)
			run := queueTimeoutWindow(t, s, DatabaseMaintenancePreview{})
			backend.onExecute = func(context.Context) error { return repo.ErrIncrementalWALProbeTimeout }
			checks := 0
			s.maintenance.backend = &drainingMaintenanceBackend{backend, func(_ context.Context, _ repo.MaintenanceSession, cancel bool) (bool, error) {
				require.False(t, cancel)
				checks++
				if failedLookup {
					return false, errors.New("cannot verify old session")
				}
				return true, nil
			}}
			started := time.Now()
			require.NoError(t, s.applyDatabaseMaintenance(t.Context(), maintenanceDelivery(s, run)))
			receipt, err := s.DatabaseMaintenanceRun(controlRoot(), run.ID)
			require.NoError(t, err)
			require.Equal(t, "unconfirmed", receipt.State)
			require.NotNil(t, receipt.Session)
			require.Nil(t, receipt.Wait)
			require.EqualValues(t, 1, backend.executed.Load())
			if failedLookup {
				require.Equal(t, 1, checks)
			} else {
				require.Greater(t, checks, 1)
				require.Equal(t, 3*time.Second, time.Since(started))
			}
			snapshot, err := s.opts.Budget.Status(t.Context())
			require.NoError(t, err)
			require.Len(t, snapshot.Active, 1)
		})
	}
}

func TestDatabaseMaintenanceCancelDuringWALProbeWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, backend, _ := maintenanceFixture(t)
		minute := 0
		run := queueTimeoutWindow(t, s, DatabaseMaintenancePreview{
			TargetDatabaseBytes: backend.snapshot.DatabaseBytes - 1, DailyStartUTCMinute: &minute, WindowMinutes: 60,
		})
		backend.onExecute = func(context.Context) error { return repo.ErrIncrementalWALProbeTimeout }
		done := make(chan error, 1)
		go func() { done <- s.applyDatabaseMaintenance(t.Context(), maintenanceDelivery(s, run)) }()
		synctest.Wait()
		waiting, err := s.DatabaseMaintenanceRun(controlRoot(), run.ID)
		require.NoError(t, err)
		require.Nil(t, waiting.Session)
		require.Equal(t, &DatabaseMaintenanceWait{Code: maintenanceBudgetUnavailable}, waiting.Wait)
		_, err = s.CancelDatabaseMaintenance(controlRoot(), run.ID)
		require.NoError(t, err)
		require.NoError(t, <-done)
		status, err := s.DatabaseMaintenance(controlRoot())
		require.NoError(t, err)
		require.Nil(t, status.Active)
		require.Equal(t, "cancelled", status.Runs[0].State)
		require.EqualValues(t, 1, backend.executed.Load())
	})
}

func TestDatabaseMaintenancePauseNeedsPositiveProbeEvidence(t *testing.T) {
	require.Nil(t, maintenancePause(context.DeadlineExceeded, nil))
	require.Nil(t, maintenancePause(context.Canceled, nil))
	require.Nil(t, maintenancePause(&pgconn.PgError{Code: "57014"}, nil))
	for _, cause := range []error{
		context.Canceled, context.DeadlineExceeded,
		controlError(409, "DATABASE_MAINTENANCE_CANCELLED"),
		controlError(409, "DATABASE_MAINTENANCE_DELIVERY_LEASE_LOST"),
		controlError(403, "DATABASE_MAINTENANCE_ROOT_REVOKED"),
	} {
		require.Nil(t, maintenancePause(repo.ErrIncrementalWALProbeTimeout, cause))
	}
}

func TestDatabaseMaintenanceReviewAndResumeDualPlan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(5*time.Hour + 7*time.Minute) // 13:07 Beijing
		s, b, _ := maintenanceFixture(t)
		root := controlRoot()
		morning, afternoon, round := 18*60, 5*60, 12
		plan := DatabaseMaintenancePreview{
			Mode: repo.IncrementalMaintenanceMode, TargetDatabaseBytes: 25 << 30,
			Tables:              []string{"capability-invocation-traces", repo.IncrementalMaintenanceTable},
			DailyStartUTCMinute: &afternoon, WindowMinutes: 120, RoundMinutes: &round,
			OtherDailyWindow: &MaintenanceDailyWindow{StartUTCMinute: &morning, WindowMinutes: 240},
		}
		b.snapshot.DatabaseBytes = plan.TargetDatabaseBytes + 194<<20
		b.candidate = func(id string) (int64, error) {
			if id != repo.IncrementalMaintenanceTable {
				return 0, repo.ErrIncrementalCapacity
			}
			return 1 << 30, nil
		}
		request := func() DatabaseMaintenanceRequest {
			p, err := s.PreviewDatabaseMaintenance(root, plan)
			require.NoError(t, err)
			return DatabaseMaintenanceRequest{PreviewID: p.ID, RequestID: uuid.NewString(), Confirm: true, ExclusiveLockConfirmed: true}
		}
		old, err := s.StartDatabaseMaintenanceRequest(root, request())
		require.NoError(t, err)
		b.onExecute = func(context.Context) error { return errors.New("connection lost") }
		require.NoError(t, s.applyDatabaseMaintenance(t.Context(), maintenanceDelivery(s, old)))
		prior, err := s.DatabaseMaintenanceRun(root, old.ID)
		require.NoError(t, err)
		require.Equal(t, "unconfirmed", prior.State)
		require.NotNil(t, prior.Session)

		// A later release cannot replay the unknown command or override its reservation.
		time.Sleep(2*24*time.Hour + 9*time.Hour)
		req := request()
		_, err = s.StartDatabaseMaintenanceRequest(root, req)
		require.Equal(t, "DATABASE_MAINTENANCE_BUSY", dto.CodeOf(err))
		b.active.Store(true)
		_, err = s.ReviewDatabaseMaintenance(root, old.ID)
		require.ErrorIs(t, err, repo.ErrMaintenanceBusy)
		b.active.Store(false)
		reviewed, err := s.ReviewDatabaseMaintenance(root, old.ID)
		require.NoError(t, err)
		require.Equal(t, "reviewed", reviewed.State)
		for range 2 {
			next, err := s.StartDatabaseMaintenanceRequest(root, req)
			require.NoError(t, err)
			require.Equal(t, req.RequestID, next.PlanID)
			require.Equal(t, "scheduled", next.State)
		}
		status, err := s.DatabaseMaintenance(root)
		require.NoError(t, err)
		require.Len(t, status.Runs, 2)
		require.NotNil(t, status.Active)
		next := *status.Active
		require.Equal(t, req.RequestID, next.ID)
		require.Equal(t, morning, *next.DailyStartUTCMinute)
		require.Equal(t, 240, next.WindowMinutes)
		require.Equal(t, afternoon, *next.OtherDailyWindow.StartUTCMinute)
		require.Equal(t, 120, next.OtherDailyWindow.WindowMinutes)
		require.Equal(t, plan.TargetDatabaseBytes, next.TargetDatabaseBytes)
		require.Equal(t, round, *next.RoundMinutes)
		require.ElementsMatch(t, plan.Tables, next.Tables)
		require.EqualValues(t, 1, b.executed.Load())

		time.Sleep(time.Until(*next.WindowStartsAt))
		b.onExecute = func(context.Context) error {
			if b.executed.Load() == 2 {
				return repo.ErrIncrementalWALProbeTimeout
			}
			b.snapshot.DatabaseBytes = plan.TargetDatabaseBytes
			return nil
		}
		require.NoError(t, s.applyDatabaseMaintenance(t.Context(), maintenanceDelivery(s, next)))
		status, err = s.DatabaseMaintenance(root)
		require.NoError(t, err)
		require.Nil(t, status.Active)
		require.Equal(t, "completed", status.Runs[0].State)
		require.Len(t, status.Runs[0].Steps, 1)
		require.Equal(t, repo.IncrementalMaintenanceTable, status.Runs[0].Steps[0].TableID)
		require.EqualValues(t, 3, b.executed.Load())
	})
}
