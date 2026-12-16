package storagegov

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/storage_governance"
	"github.com/ArtisanCloud/PowerX/pkg/event_bus"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestDailyMaintenanceWindow(t *testing.T) {
	// 00:30 falls inside the previous day's 23:45–00:45 window.
	for _, tc := range []struct{ now, start string }{
		{"2026-12-09T00:30:00Z", "2026-12-08T23:45:00Z"},
		{"2026-12-09T00:45:00Z", "2026-12-09T23:45:00Z"},
		{"2026-12-09T23:45:00Z", "2026-12-09T23:45:00Z"},
		{"2026-12-10T07:46:00+08:00", "2026-12-09T23:45:00Z"},
	} {
		now, err := time.Parse(time.RFC3339, tc.now)
		if err != nil {
			t.Fatal(err)
		}
		start, end := dailyMaintenanceWindow(now, 23*60+45, 60)
		if start.Format(time.RFC3339) != tc.start || end.Sub(start) != time.Hour {
			t.Errorf("window at %s: %v to %v", tc.now, start, end)
		}
	}
}

func TestDatabaseMaintenanceDailyGoalContinuesAcrossDeliveries(t *testing.T) {
	s, backend, _ := maintenanceFixture(t)
	actor := controlRoot()
	now := time.Now().UTC()
	s.opts.Now = func() time.Time { return now }
	minute := now.Hour()*60 + now.Minute()
	target := backend.snapshot.DatabaseBytes - 1
	p, err := s.PreviewDatabaseMaintenance(actor, DatabaseMaintenancePreview{Mode: repo.IncrementalMaintenanceMode, Tables: []string{repo.IncrementalMaintenanceTable}, WindowMinutes: 60, TargetDatabaseBytes: target, DailyStartUTCMinute: &minute})
	require.NoError(t, err)
	first, err := s.StartDatabaseMaintenanceRequest(actor, DatabaseMaintenanceRequest{PreviewID: p.ID, RequestID: uuid.NewString(), Confirm: true, ExclusiveLockConfirmed: true})
	require.NoError(t, err)
	require.Equal(t, "queued", first.State)
	require.NoError(t, s.applyDatabaseMaintenance(actor, maintenanceDelivery(s, first)))
	receipt, err := s.DatabaseMaintenanceRun(actor, first.ID)
	require.NoError(t, err)
	require.Equal(t, "window_ended", receipt.State)
	status, err := s.DatabaseMaintenance(actor)
	require.NoError(t, err)
	require.NotNil(t, status.Active)
	next := *status.Active
	require.Equal(t, "scheduled", next.State)
	require.Equal(t, first.ID, next.PlanID)
	require.Equal(t, first.WindowStartsAt.AddDate(0, 0, 1), *next.WindowStartsAt)
	require.Equal(t, *next.WindowStartsAt, s.maintenanceMessage(next).VisibleAt)
	require.NoError(t, s.reconcileInterruptedMaintenance(actor))
	require.NoError(t, s.applyDatabaseMaintenance(actor, maintenanceDelivery(s, first)))
	require.Error(t, s.applyDatabaseMaintenance(actor, maintenanceDelivery(s, next)))
	require.EqualValues(t, 1, backend.executed.Load())
	now = *next.WindowStartsAt
	// The Redis delivery has a new transport ID after restart, bound to the same ledger job.
	item := maintenanceDelivery(s, next)
	item.Message.Metadata["taskbus_record_id"] = next.ID
	item.Message.Metadata["taskbus_record_tenant"] = maintenanceTenant
	item.Message.ID = next.ID + ":recover:" + uuid.NewString()
	backend.onExecute = func(context.Context) error { backend.snapshot.DatabaseBytes = target; return nil }
	require.NoError(t, s.applyDatabaseMaintenance(actor, item))
	status, err = s.DatabaseMaintenance(actor)
	require.NoError(t, err)
	require.Nil(t, status.Active)
	require.Len(t, status.Runs, 2)
	require.Equal(t, "completed", status.Runs[0].State)
	require.Equal(t, target, status.Runs[0].After.DatabaseBytes)
	require.EqualValues(t, 2, backend.executed.Load())
}

func TestDatabaseMaintenanceGoalOutcomes(t *testing.T) {
	minute := 0
	for _, tc := range []struct {
		state                      string
		observed                   int64
		measured, retry, cancelled bool
		expected                   string
	}{
		{"completed", 40, true, false, false, "window_ended"},
		{"completed", 40, true, false, true, "cancelled"},
		{"completed", 30, true, false, true, "completed"},
		{"completed", 0, false, false, false, "failed"},
		{"failed", 40, true, true, false, "window_ended"},
		{"failed", 40, true, false, false, "failed"},
		{"unconfirmed", 40, true, false, false, "unconfirmed"},
	} {
		v := DatabaseMaintenanceRun{State: tc.state, TargetDatabaseBytes: 30, DailyStartUTCMinute: &minute}
		if tc.measured {
			v.After = &repo.MaintenanceSnapshot{DatabaseBytes: tc.observed}
		}
		v.resolveWindowOutcome(tc.retry, tc.cancelled)
		require.Equal(t, tc.expected, v.State)
	}
	legacy := DatabaseMaintenanceRun{State: "completed", TargetDatabaseBytes: 30, After: &repo.MaintenanceSnapshot{DatabaseBytes: 40}}
	require.Equal(t, "target_unmet", legacy.measuredOutcome().State)
	require.Equal(t, "completed", legacy.State)
}

func TestDatabaseMaintenanceTaskBusSchedulesAndRecoversDailyGoal(t *testing.T) {
	t.Run("single", func(t *testing.T) { testMaintenanceWindowsOnTaskBus(t, false) })
	t.Run("two", func(t *testing.T) { testMaintenanceWindowsOnTaskBus(t, true) })
}

func testMaintenanceWindowsOnTaskBus(t *testing.T, two bool) {
	s, backend, _ := maintenanceFixture(t)
	db, queue := ownedControlPostgres(t)
	s.opts.DB = db
	ctrl, err := NewControlService(db, ControlOptions{Scope: s.opts.Control.opts.Scope, Queue: queue})
	require.NoError(t, err)
	s.opts.Control = ctrl
	s.maintenance.queue = &maintenanceFixtureBus{db: db, register: queue.Register}
	ctx := controlRoot()
	now := time.Now().UTC()
	minute := now.Hour()*60 + now.Minute()
	input := DatabaseMaintenancePreview{Mode: repo.IncrementalMaintenanceMode, Tables: []string{repo.IncrementalMaintenanceTable}, WindowMinutes: 60, TargetDatabaseBytes: backend.snapshot.DatabaseBytes - 1, DailyStartUTCMinute: &minute}
	if two {
		second := (minute + 360) % 1440
		input.OtherDailyWindow = &MaintenanceDailyWindow{&second, 120}
		pace := 20
		input.RoundMinutes = &pace
	}
	preview, err := s.PreviewDatabaseMaintenance(ctx, input)
	require.NoError(t, err)
	require.Equal(t, input.RoundMinutes, preview.RoundMinutes)
	first, err := s.StartDatabaseMaintenanceRequest(ctx, DatabaseMaintenanceRequest{RequestID: uuid.NewString(), PreviewID: preview.ID, Confirm: true, ExclusiveLockConfirmed: true})
	require.NoError(t, err)

	// Simulate loss of the Redis transport after durable registration, then boot the real queue driver.
	s.maintenance.queue = queue
	sub := s.maintenanceSubscriber()
	require.NoError(t, queue.Recover(ctx, maintenanceTenant, sub))
	items, err := queue.Dequeue(ctx, maintenanceTenant, sub, "daily-window", "worker", 1, time.Second)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.NotEqual(t, first.ID, items[0].Message.ID)
	backend.onExecute = func(context.Context) error { return repo.ErrIncrementalProtected }
	require.NoError(t, s.applyDatabaseMaintenance(ctx, items[0]))
	receipt, err := s.DatabaseMaintenanceRun(ctx, first.ID)
	require.NoError(t, err)
	require.Equal(t, "window_ended", receipt.State)
	require.Equal(t, "DATABASE_MAINTENANCE_INCREMENTAL_PROTECTED_TAIL", receipt.Problem)
	status, err := s.DatabaseMaintenance(ctx)
	require.NoError(t, err)
	require.NotNil(t, status.Active)
	require.Equal(t, "scheduled", status.Active.State)
	require.Equal(t, first.ID, status.Active.PlanID)
	require.Equal(t, input.RoundMinutes, status.Active.RoundMinutes)
	require.Equal(t, first.TargetDatabaseBytes, status.Active.TargetDatabaseBytes)
	require.Equal(t, first.Tables, status.Active.Tables)
	if two {
		require.Equal(t, first.WindowStartsAt.Add(6*time.Hour), *status.Active.WindowStartsAt)
		require.Equal(t, 120, status.Active.WindowMinutes)
		require.NotNil(t, status.Active.OtherDailyWindow)
		require.Equal(t, minute, *status.Active.OtherDailyWindow.StartUTCMinute)
	} else {
		require.Equal(t, first.WindowStartsAt.AddDate(0, 0, 1), *status.Active.WindowStartsAt)
	}
	task, err := queue.Status(ctx, maintenanceTenant, sub, status.Active.ID)
	require.NoError(t, err)
	var pending event_bus.TaskMessage
	require.NoError(t, json.Unmarshal([]byte(task.Payload), &pending))
	require.Equal(t, *status.Active.WindowStartsAt, pending.VisibleAt)
	require.NoError(t, queue.Recover(ctx, maintenanceTenant, sub))
	early, err := queue.Dequeue(ctx, maintenanceTenant, sub, "daily-window", "worker", 1, time.Second)
	require.NoError(t, err)
	require.Empty(t, early)
	cancelled, err := s.CancelDatabaseMaintenance(ctx, status.Active.ID)
	require.NoError(t, err)
	require.Equal(t, "cancelled", cancelled.State)
	require.EqualValues(t, 1, backend.executed.Load())
}

func TestDatabaseMaintenanceDailyRotation(t *testing.T) {
	s, b, _ := maintenanceFixture(t)
	ctx := controlRoot()
	now := time.Now().UTC()
	s.opts.Now = func() time.Time { return now }
	minute := now.Hour()*60 + now.Minute()
	const audit = "capability-invocation-traces"
	const notices = repo.IncrementalMaintenanceTable
	in := DatabaseMaintenancePreview{Mode: repo.IncrementalMaintenanceMode, Tables: []string{notices, audit}, WindowMinutes: 60, TargetDatabaseBytes: b.snapshot.DatabaseBytes - 1}
	_, err := s.PreviewDatabaseMaintenance(ctx, in)
	require.Error(t, err)
	in.DailyStartUTCMinute = &minute
	b.candidate = func(id string) (int64, error) {
		if id == audit {
			return 15 << 30, nil
		}
		return 1 << 30, nil
	}
	preview, err := s.PreviewDatabaseMaintenance(ctx, in)
	require.NoError(t, err)
	require.Equal(t, []string{audit, notices}, preview.Tables)
	first, err := s.StartDatabaseMaintenanceRequest(ctx, DatabaseMaintenanceRequest{PreviewID: preview.ID, RequestID: uuid.NewString(), Confirm: true, ExclusiveLockConfirmed: true})
	require.NoError(t, err)
	b.onExecute = func(context.Context) error { return repo.ErrIncrementalNoReclaim }
	require.NoError(t, s.applyDatabaseMaintenance(ctx, maintenanceDelivery(s, first)))
	receipt, err := s.DatabaseMaintenanceRun(ctx, first.ID)
	require.NoError(t, err)
	require.Equal(t, "window_ended", receipt.State)
	require.Len(t, receipt.Steps, 1)
	require.Equal(t, audit, receipt.Steps[0].TableID)
	status, err := s.DatabaseMaintenance(ctx)
	require.NoError(t, err)
	require.NotNil(t, status.Active)
	next := *status.Active
	require.Equal(t, audit, next.DeferTable)
	require.Equal(t, first.PlanID, next.PlanID)
	now = *next.WindowStartsAt
	b.onExecute = func(context.Context) error { b.snapshot.DatabaseBytes = in.TargetDatabaseBytes; return nil }
	require.NoError(t, s.applyDatabaseMaintenance(ctx, maintenanceDelivery(s, next)))
	last, err := s.DatabaseMaintenanceRun(ctx, next.ID)
	require.NoError(t, err)
	require.Equal(t, "completed", last.State)
	require.Len(t, last.Steps, 1)
	require.Equal(t, notices, last.Steps[0].TableID)
	require.EqualValues(t, 2, b.executed.Load())
	status, err = s.DatabaseMaintenance(ctx)
	require.NoError(t, err)
	require.Nil(t, status.Active)
}

func TestDatabaseMaintenanceRotationRechecksBothTails(t *testing.T) {
	s, b, _ := maintenanceFixture(t)
	ctx := controlRoot()
	const audit = "capability-invocation-traces"
	ids := []string{audit, repo.IncrementalMaintenanceTable}
	for _, stop := range []error{repo.ErrIncrementalProtected, repo.ErrIncrementalCapacity, repo.ErrIncrementalNoReclaim, repo.ErrMaintenanceTarget, repo.ErrIncrementalUnsupported} {
		b.candidate = func(id string) (int64, error) {
			if id == audit {
				return 0, stop
			}
			return 1, nil
		}
		order := append([]string(nil), ids...)
		err := s.rankMaintenanceTables(ctx, b.snapshot, order, "")
		if stop == repo.ErrMaintenanceTarget || stop == repo.ErrIncrementalUnsupported {
			require.ErrorIs(t, err, stop)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, repo.IncrementalMaintenanceTable, order[0])
	}
	minute := 1080
	for _, tables := range [][]string{{audit, audit}, {audit, "orders"}} {
		_, err := s.PreviewDatabaseMaintenance(ctx, DatabaseMaintenancePreview{Mode: repo.IncrementalMaintenanceMode, Tables: tables, WindowMinutes: 60, TargetDatabaseBytes: 1, DailyStartUTCMinute: &minute})
		require.Error(t, err)
	}
}

func TestTwoMaintenanceWindowsValidateCircularOverlap(t *testing.T) {
	start, midnight, close, same, previous, invalid := 1380, 0, 60, 1380, 1370, 1440
	require.True(t, validOtherWindow(&start, 120, nil))
	require.True(t, validOtherWindow(&start, 120, &MaintenanceDailyWindow{&close, 360}))
	for _, other := range []*MaintenanceDailyWindow{
		{nil, 60}, {&invalid, 60}, {&same, 60}, {&midnight, 60}, {&previous, 12}, {&close, 11}, {&close, 361},
	} {
		require.False(t, validOtherWindow(&start, 120, other))
	}
	require.False(t, validOtherWindow(nil, 120, &MaintenanceDailyWindow{&close, 60}))
}

func TestTwoMaintenanceWindowsChooseOpenOrNext(t *testing.T) {
	night, afternoon := 1080, 420
	for _, tc := range []struct {
		now, start, next string
		minutes          int
	}{
		{"2026-12-15T07:38:00Z", "2026-12-15T07:00:00Z", "2026-12-15T18:00:00Z", 120},
		{"2026-12-15T09:00:00Z", "2026-12-15T18:00:00Z", "2026-12-16T07:00:00Z", 240},
		{"2026-12-15T18:00:00Z", "2026-12-15T18:00:00Z", "2026-12-16T07:00:00Z", 240},
		{"2026-12-15T22:00:00Z", "2026-12-16T07:00:00Z", "2026-12-16T18:00:00Z", 120},
	} {
		now, err := time.Parse(time.RFC3339, tc.now)
		require.NoError(t, err)
		run := DatabaseMaintenanceRun{At: now, PlanID: uuid.NewString(), TargetDatabaseBytes: 25 << 30,
			DailyStartUTCMinute: &night, WindowMinutes: 240, OtherDailyWindow: &MaintenanceDailyWindow{&afternoon, 120},
			After: &repo.MaintenanceSnapshot{}}
		run.setDailyWindow(now)
		require.True(t, run.validSchedule())
		require.Equal(t, tc.start, run.WindowStartsAt.Format(time.RFC3339))
		require.Equal(t, tc.minutes, run.WindowMinutes)
		next := run.nextDailyWindow(now)
		require.True(t, next.validSchedule())
		require.Equal(t, tc.next, next.WindowStartsAt.Format(time.RFC3339))
		require.Equal(t, 360-tc.minutes, next.WindowMinutes)
		require.Equal(t, run.PlanID, next.PlanID)
		require.Equal(t, run.TargetDatabaseBytes, next.TargetDatabaseBytes)
		require.Equal(t, tc.start, run.WindowStartsAt.Format(time.RFC3339))
	}
}

func TestDatabaseMaintenanceRoundDurationBounds(t *testing.T) {
	other := &MaintenanceDailyWindow{WindowMinutes: 60}
	require.True(t, validRoundMinutes(nil, 0, nil))
	for _, minutes := range []int{-1, 0, 4, 5, 12, 60, 61, 120, 121} {
		require.Equal(t, minutes >= 5 && minutes <= 60, validRoundMinutes(&minutes, 120, other))
		require.Equal(t, minutes >= 5 && minutes <= 120, validRoundMinutes(&minutes, 120, nil))
		require.False(t, validRoundMinutes(&minutes, 0, nil))
	}
}
