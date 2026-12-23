package storagegov

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	budget "github.com/ArtisanCloud/PowerX/internal/infra/storage_budget"
	"github.com/ArtisanCloud/PowerX/internal/service/event_fabric/task_queue"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/storage_governance"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"github.com/ArtisanCloud/PowerX/pkg/event_bus"
	"github.com/ArtisanCloud/PowerX/pkg/utils/logger"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

// StartDatabaseMaintenance 启动当前安装的正式 TaskBus 消费者，不创建第二套队列。
func (s *Service) StartDatabaseMaintenance(ctx context.Context, onError func(error)) {
	if s.maintenance == nil || !s.opts.ControlWorkerEnabled || !s.opts.DatabaseRetentionAllowed || s.maintenance.queue == nil {
		return
	}
	s.maintenance.once.Do(func() {
		s.maintenance.started.Store(true)
		go func() {
			defer close(s.maintenance.done)
			if e := s.maintenanceReady(ctx); e != nil {
				if onError != nil {
					onError(e)
				}
				return
			}
			// 老进程可能在任一已记录步骤中退出；只标记待核对，绝不恢复成 queued 重做。
			if e := s.reconcileInterruptedMaintenance(ctx); e != nil {
				if onError != nil {
					onError(e)
				}
				return
			}
			recoverNeeded := true
			for ctx.Err() == nil {
				select {
				case <-s.maintenance.wake:
					recoverNeeded = true
				default:
				}
				if recoverNeeded {
					if e := s.maintenance.queue.Recover(ctx, maintenanceTenant, s.maintenanceSubscriber()); e != nil {
						if onError != nil {
							onError(maintenanceError(e))
						}
						if !controlBackoff(ctx) {
							return
						}
						continue
					}
					recoverNeeded = false
				}
				deliveries, e := s.maintenance.queue.Dequeue(ctx, maintenanceTenant, s.maintenanceSubscriber(), "storage-maintenance-v1", s.opts.Identity.InstanceID, 1, 5*time.Second)
				if e != nil {
					if ctx.Err() != nil {
						return
					}
					recoverNeeded = true
					if onError != nil {
						onError(maintenanceError(e))
					}
					if !controlBackoff(ctx) {
						return
					}
					continue
				}
				for _, item := range deliveries {
					if e = s.applyDatabaseMaintenance(ctx, item); e != nil {
						if ctx.Err() != nil {
							return
						}
						_ = s.maintenance.queue.Reject(ctx, item, "DATABASE_MAINTENANCE_DELIVERY_UNCONFIRMED", false)
						if onError != nil {
							onError(maintenanceError(e))
						}
					}
				}
			}
		}()
	})
}
func (s *Service) reconcileInterruptedMaintenance(ctx context.Context) error {
	row, e := s.maintenanceLedger().Active(ctx, s.opts.DB)
	if e != nil {
		if errors.Is(e, gorm.ErrRecordNotFound) {
			return nil
		}
		return e
	}
	v, e := decodeMaintenance(row, s.opts.Control.opts.Scope.ID())
	if e != nil {
		return e
	}
	if v.State == "running" || v.State == "cancel_requested" {
		_, e = s.maintenanceChange(ctx, v.ID, func(x *DatabaseMaintenanceRun) error {
			if x.State == "running" || x.State == "cancel_requested" {
				x.State = "unconfirmed"
				x.Wait = nil
				x.Problem = "DATABASE_MAINTENANCE_INTERRUPTED"
			}
			return nil
		})
	}
	return e
}

func (s *Service) applyDatabaseMaintenance(ctx context.Context, item event_bus.StreamTaskDelivery) error {
	var in struct {
		ScopeID string `json:"scope_id"`
		RunID   string `json:"run_id"`
	}
	x := json.NewDecoder(bytes.NewReader(item.Message.Payload))
	x.DisallowUnknownFields()
	if x.Decode(&in) != nil || x.Decode(new(any)) != io.EOF || in.ScopeID != s.opts.Control.opts.Scope.ID() || !validTargetUUID(in.RunID) || !maintenanceDeliveryMatches(item.Message, in.RunID) || item.Message.TenantKey != maintenanceTenant || item.Message.SubscriberID != s.maintenanceSubscriber() || item.Message.Topic != maintenanceTopic {
		return controlError(400, "DATABASE_MAINTENANCE_DELIVERY_INVALID")
	}
	row, e := s.maintenanceLedger().Get(ctx, s.opts.DB, in.RunID)
	if e != nil {
		return e
	}
	v, e := decodeMaintenance(row, in.ScopeID)
	if e != nil {
		return e
	}
	if v.State == "running" || v.State == "cancel_requested" {
		// 同一任务的活跃投递不能被第二个消费者提前 ACK 或重做。
		if v.Session != nil {
			active, e := s.maintenance.backend.SessionActive(ctx, *v.Session, false)
			if e != nil {
				return e
			}
			if active {
				return repo.ErrMaintenanceBusy
			}
		}
		if _, e = s.maintenanceDeliveryChange(ctx, item, v.ID, true, func(x *DatabaseMaintenanceRun) error {
			x.State = "unconfirmed"
			x.Wait = nil
			x.Problem = "DATABASE_MAINTENANCE_INTERRUPTED"
			return nil
		}); e != nil {
			return e
		}
		return s.maintenance.queue.Ack(ctx, item)
	}
	if v.State != "queued" && v.State != "scheduled" {
		if e = s.maintenance.queue.Complete(ctx, item, func(*gorm.DB) error { return nil }); e != nil && !errors.Is(e, taskqueue.ErrTaskTerminal) {
			return e
		}
		return s.maintenance.queue.Ack(ctx, item)
	}
	if v.WindowStartsAt != nil && s.opts.Now().Before(*v.WindowStartsAt) {
		return controlError(409, "DATABASE_MAINTENANCE_WINDOW_NOT_OPEN")
	}
	if e = s.executeDatabaseMaintenance(ctx, item, v); e != nil {
		return e
	}
	return s.maintenance.queue.Ack(ctx, item)
}

// maintenanceDeliveryChange 让步骤和终态受正式 TaskBus 租约约束；提交后才推送变更。
func (s *Service) maintenanceDeliveryChange(ctx context.Context, item event_bus.StreamTaskDelivery, id string, complete bool, fn func(*DatabaseMaintenanceRun) error) (DatabaseMaintenanceRun, error) {
	var out DatabaseMaintenanceRun
	apply := s.maintenance.queue.Apply
	if complete {
		apply = s.maintenance.queue.Complete
	}
	e := apply(ctx, item, func(tx *gorm.DB) error {
		var e error
		out, e = s.maintenanceChangeTx(ctx, tx, id, fn)
		return e
	})
	if e == nil {
		s.PublishChange("database_maintenance_changed")
	}
	return out, e
}

func (s *Service) executeDatabaseMaintenance(ctx context.Context, item event_bus.StreamTaskDelivery, v DatabaseMaintenanceRun) error {
	// running 在任何外部 SQL 之前持久化。队列重投只核对终态，不重复执行。
	var e error
	v, e = s.maintenanceDeliveryChange(ctx, item, v.ID, false, func(x *DatabaseMaintenanceRun) error {
		if x.State != "queued" && x.State != "scheduled" {
			return repo.ErrRevisionConflict
		}
		x.State = "running"
		return nil
	})
	if e != nil {
		return e
	}
	deadline := time.Now().Add(32 * time.Minute)
	reservationTTL := 35 * time.Minute
	var plan repo.MaintenanceIncrementalPlan
	if v.WindowEndsAt != nil {
		deadline = *v.WindowEndsAt
		reservationTTL = time.Duration(v.WindowMinutes)*time.Minute + 3*time.Minute
		plan = repo.MaintenanceIncrementalPlan{Until: deadline, TargetDatabaseBytes: v.TargetDatabaseBytes, Resume: &repo.MaintenanceIncrementalResume{}}
		if v.RoundMinutes != nil {
			plan.RoundDuration = time.Duration(*v.RoundMinutes) * time.Minute
		}
	}
	timed, stopTimeout := context.WithDeadline(ctx, deadline)
	defer stopTimeout()
	run, stopRun := context.WithCancelCause(timed)
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-run.Done():
				return
			case <-tick.C:
				check, cancel := context.WithTimeout(run, 2*time.Second)
				e := s.maintenance.queue.Renew(check, item)
				cancel()
				if e != nil {
					stopRun(controlError(409, "DATABASE_MAINTENANCE_DELIVERY_LEASE_LOST"))
					return
				}
			}
		}
	}()
	defer func() { stopRun(nil); <-heartbeatDone }()
	finalState := "failed"
	problem := ""
	var lease *budget.Lease
	retryWindow := false
	finish := func(cause error) error {
		if cause != nil && problem == "" {
			problem = dto.CodeOf(maintenanceError(cause))
			if problem == "" {
				problem = "DATABASE_MAINTENANCE_FAILED"
			}
		}
		measure, stopMeasure := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		after, measureError := s.maintenance.backend.Inspect(measure)
		var available *int64
		if v.Before.LocalDiskVerified {
			if snap, e := s.opts.Budget.Status(measure); e == nil {
				available = &snap.AvailableBytes
			}
		}
		stopMeasure()
		persist, stop := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
		defer stop()
		var successor *DatabaseMaintenanceRun
		saveError := s.maintenance.queue.Complete(persist, item, func(tx *gorm.DB) error {
			receipt, err := s.maintenanceChangeTx(persist, tx, v.ID, func(x *DatabaseMaintenanceRun) error {
				cancelled := x.State == "cancel_requested"
				x.State = finalState
				x.Wait = nil
				x.Problem = problem
				var batchStop *repo.IncrementalBatchStop
				if len(x.Steps) == 1 && errors.As(cause, &batchStop) {
					x.Steps[0].recordIncrementalBatch(batchStop.Batch)
				}
				var walStop *repo.IncrementalWALStop
				if problem == "DATABASE_MAINTENANCE_INCREMENTAL_WAL_BUDGET" && errors.As(cause, &walStop) {
					x.WALStop = walStop
				}
				if measureError == nil && repo.SameMaintenanceTarget(x.Before, after, x.Tables) {
					x.After = &after
				}
				x.FilesystemAvailableAfter = available
				x.resolveWindowOutcome(retryWindow, cancelled)
				return nil
			})
			if err != nil || receipt.State != "window_ended" {
				return err
			}
			next := receipt.nextDailyWindow(s.opts.Now().UTC())
			if err = s.maintenanceLedger().Create(persist, tx, maintenanceRow(next)); err != nil {
				return err
			}
			successor = &next
			return s.maintenance.queue.Register(persist, tx, s.maintenanceMessage(next))
		})
		if saveError == nil {
			if successor != nil {
				s.dispatchMaintenance(persist, *successor)
			}
			s.PublishChange("database_maintenance_changed")
		}
		if lease != nil && finalState != "unconfirmed" && saveError == nil {
			if releaseError := lease.Release(persist); releaseError != nil {
				return releaseError
			}
		}
		return saveError
	}
	if v.WindowEndsAt != nil && !time.Now().Before(*v.WindowEndsAt) {
		retryWindow = true
		return finish(controlError(409, "DATABASE_MAINTENANCE_WINDOW_EXPIRED"))
	}
	check, stopCheck := context.WithTimeout(run, 5*time.Second)
	e = s.checkMaintenanceRoot(check, v.Actor)
	stopCheck()
	if e != nil {
		if dto.CodeOf(e) != maintenanceRootCheckUnavailable || v.WindowEndsAt == nil {
			return finish(e)
		}
		if run.Err() != nil {
			retryWindow = ctx.Err() == nil && errors.Is(context.Cause(run), context.DeadlineExceeded)
			return finish(e)
		}
		// No reservation or SQL session exists yet. A fresh grant is required
		// before inspection, admission and the normal per-command checks.
		pause := &DatabaseMaintenanceWait{Code: maintenanceRootCheckUnavailable}
		if err := s.recordMaintenanceWait(run, item, v.ID, pause, nil); err != nil {
			return finish(err)
		}
		ready, waitErr := s.waitForMaintenanceRecovery(run, v, nil, pause)
		if waitErr != nil {
			return finish(waitErr)
		}
		if !ready {
			retryWindow = true
			return finish(e)
		}
	}
	if e = s.maintenanceGate(run); e != nil {
		retryWindow = dto.CodeOf(e) == maintenanceBudgetUnavailable
		return finish(e)
	}
	actual, e := s.maintenance.backend.Inspect(run)
	if e != nil {
		return finish(e)
	}
	if !repo.SameMaintenanceTarget(v.Before, actual, v.Tables) {
		return finish(repo.ErrMaintenanceTarget)
	}
	if v.TargetDatabaseBytes > 0 && actual.DatabaseBytes <= v.TargetDatabaseBytes {
		finalState = "completed"
		return finish(nil)
	}
	peak, e := maintenanceRequirement(v.Mode, actual, v.Tables, v.WindowEndsAt != nil)
	if e != nil {
		return finish(e)
	}
	ordered := append([]string(nil), v.Tables...)
	rotation := v.Mode == repo.IncrementalMaintenanceMode && len(ordered) == 2
	if rotation {
		// 长事务期间无法采样，保留已授权的顺序，由执行器按原策略等待并复查。
		if err := s.rankMaintenanceTables(run, actual, ordered, v.DeferTable); err != nil && !errors.Is(err, repo.ErrIncrementalLongTransaction) {
			retryWindow = localTailStop(err)
			return finish(err)
		}
	}
	if v.RecoveryWAL != nil {
		ready, checkErr := s.maintenance.backend.IncrementalRecoveryReady(run, v.RecoveryWAL, v.PeakBytes)
		if checkErr != nil {
			return finish(checkErr)
		}
		if !ready {
			retryWindow = true
			return finish(v.RecoveryWAL)
		}
	}
	if peak > v.PeakBytes {
		return finish(controlError(409, "DATABASE_MAINTENANCE_PREVIEW_STALE"))
	}
	lease, e = s.opts.Budget.ReserveReclamation(run, maintenanceOperation(v.Mode), v.PeakBytes, reservationTTL)
	if e != nil {
		if errors.Is(e, budget.ErrBusy) || errors.Is(e, context.DeadlineExceeded) {
			retryWindow = true
			return finish(controlError(503, maintenanceBudgetUnavailable))
		}
		problem = maintenanceSpaceInsufficient
		retryWindow = errors.Is(e, budget.ErrInsufficient)
		return finish(e)
	}
	snapshot, e := s.opts.Budget.Status(run)
	if e != nil {
		retryWindow = true
		return finish(controlError(503, maintenanceBudgetUnavailable))
	}
	v, e = s.maintenanceDeliveryChange(run, item, v.ID, false, func(x *DatabaseMaintenanceRun) error {
		x.Wait = nil
		x.ReservationID = lease.ID()
		x.Tables = ordered
		if x.Mode == repo.IncrementalMaintenanceMode {
			x.Before = actual
		}
		if x.Before.LocalDiskVerified {
			x.FilesystemAvailableBefore = &snapshot.AvailableBytes
		}
		return nil
	})
	if e != nil {
		finalState = "unconfirmed"
		return finish(e)
	}
	executionTables := v.Tables
	if rotation {
		executionTables = v.Tables[:1]
	}
	var lastSession *repo.MaintenanceSession
	attempt := func() (error, error) {
		lastSession = nil
		command, cancelCommand := context.WithCancelCause(run)
		defer cancelCommand(nil)
		done := make(chan struct{})
		monitorDone := make(chan struct{})
		go func() {
			defer close(monitorDone)
			tick := time.NewTicker(time.Second)
			defer tick.Stop()
			for {
				select {
				case <-done:
					return
				case <-command.Done():
					return
				case <-tick.C:
					check, stop := context.WithTimeout(command, 2*time.Second)
					checkError := s.maintenanceSafety(check, v, lease.ID())
					stop()
					if checkError != nil {
						cancelCommand(checkError)
						return
					}
				}
			}
		}()
		var incrementalStopReason string
		err := s.maintenance.backend.Execute(command, v.ID, v.Mode, v.Before, executionTables, v.PeakBytes, func(id string, session repo.MaintenanceSession) error {
			if e := s.maintenanceSafety(command, v, lease.ID()); e != nil {
				return e
			}
			_, e := s.maintenanceDeliveryChange(command, item, v.ID, false, func(x *DatabaseMaintenanceRun) error {
				if x.State == "cancel_requested" {
					return controlError(409, "DATABASE_MAINTENANCE_CANCELLED")
				}
				if x.State != "running" {
					return repo.ErrRevisionConflict
				}
				x.Session = &session
				lastSession = &session
				x.Wait = nil
				if len(x.Steps) == 0 || x.Mode != repo.IncrementalMaintenanceMode {
					x.Steps = append(x.Steps, DatabaseMaintenanceStep{TableID: id, State: "running", StartedAt: s.opts.Now().UTC()})
				}
				return nil
			})
			return e
		}, func(id string) error {
			_, e := s.maintenanceDeliveryChange(command, item, v.ID, false, func(x *DatabaseMaintenanceRun) error {
				for i := range x.Steps {
					if x.Steps[i].TableID == id && x.Steps[i].State == "running" {
						now := s.opts.Now().UTC()
						x.Steps[i].State = "completed"
						x.Steps[i].FinishedAt = &now
						x.Steps[i].IncrementalStopReason = incrementalStopReason
						return nil
					}
				}
				return ErrStateUnavailable
			})
			return e
		}, func(ctx context.Context) error {
			return s.maintenanceSafety(ctx, v, lease.ID())
		}, func(report repo.MaintenanceIncrementalReport) error {
			if report.Batch == nil {
				incrementalStopReason = report.StopReason
				return nil
			}
			_, e := s.maintenanceDeliveryChange(command, item, v.ID, false, func(x *DatabaseMaintenanceRun) error {
				if x.State == "cancel_requested" {
					return controlError(409, "DATABASE_MAINTENANCE_CANCELLED")
				}
				if x.State != "running" || len(x.Steps) != 1 || x.Steps[0].State != "running" {
					return repo.ErrRevisionConflict
				}
				x.Steps[0].recordIncrementalBatch(*report.Batch)
				return nil
			})
			return e
		}, plan)
		close(done)
		<-monitorDone
		return maintenanceCommandResult(err, context.Cause(command))
	}
	var commandCause error
	for {
		e, commandCause = attempt()
		if errors.Is(e, repo.ErrIncrementalWALProbeTimeout) {
			logger.WarnF(logger.WithLogFields(ctx, map[string]any{
				"run_id": v.ID, "table_id": executionTables[0], "phase": "vacuum", "check": "wal_file_bytes",
			}), "database maintenance cancelled VACUUM after WAL probe timeout")
		}
		if e == nil || v.WindowEndsAt == nil || run.Err() != nil {
			break
		}
		pause := maintenancePause(e, commandCause)
		if pause == nil {
			break
		}
		// The window limits SQL work. Read-only reconciliation may finish just
		// after it closes, but no new attempt can outlive run.
		if lastSession != nil && !s.maintenanceSessionReleased(ctx, *lastSession) {
			finalState = "unconfirmed"
			problem = "DATABASE_MAINTENANCE_RESULT_UNCONFIRMED"
			return finish(e)
		}
		lastSession = nil
		if run.Err() != nil {
			commandCause = context.Cause(run)
			break
		}
		if err := s.recordMaintenanceWait(run, item, v.ID, pause, e); err != nil {
			return finish(err)
		}
		ready, waitErr := s.waitForMaintenanceRecovery(run, v, lease, pause)
		if errors.Is(waitErr, repo.ErrIncrementalUnsupported) {
			return finish(waitErr)
		}
		if waitErr != nil {
			commandCause = waitErr
			e = waitErr
			break
		}
		if !ready {
			retryWindow = true
			commandCause = nil
			if pause.WAL != nil {
				e = pause.WAL
			} else {
				e = controlError(409, pause.Code)
			}
			break
		}
	}
	if e == nil {
		finalState = "completed"
	} else {
		var pgError *pgconn.PgError
		switch {
		case ctx.Err() != nil:
			finalState = "unconfirmed"
			problem = "DATABASE_MAINTENANCE_INTERRUPTED"
		case commandCause != nil:
			finalState = "cancelled"
			problem = dto.CodeOf(maintenanceError(commandCause))
			if problem == "DATABASE_MAINTENANCE_DELIVERY_LEASE_LOST" {
				finalState = "unconfirmed"
			}
		case errors.As(e, &pgError):
			if pgError.Code == "57014" {
				problem = "DATABASE_MAINTENANCE_COMMAND_CANCELLED"
			} else if pgError.Code == "55P03" {
				problem = maintenanceLockTimeout
			} else {
				problem = "DATABASE_MAINTENANCE_COMMAND_FAILED"
			}
		case dto.CodeOf(e) != "" || errors.Is(e, repo.ErrMaintenanceTarget) || errors.Is(e, repo.ErrMaintenanceBusy) || errors.Is(e, repo.ErrMaintenanceDisk) || repo.IncrementalMaintenanceError(e):
			finalState = "failed"
		default:
			finalState = "unconfirmed"
			problem = "DATABASE_MAINTENANCE_RESULT_UNCONFIRMED"
		}
	}
	interruptedCode := dto.CodeOf(commandCause)
	if commandCause == nil {
		interruptedCode = dto.CodeOf(e)
	}
	checkInterrupted := interruptedCode == maintenanceBudgetUnavailable || interruptedCode == maintenanceRootCheckUnavailable
	windowExpired := !s.opts.Now().Before(deadline) &&
		(errors.Is(commandCause, context.DeadlineExceeded) ||
			checkInterrupted && errors.Is(context.Cause(run), context.DeadlineExceeded))
	retryTail := finalState == "failed" && (errors.Is(e, repo.ErrIncrementalProtected) || rotation && localTailStop(e))
	if v.DailyStartUTCMinute != nil && ctx.Err() == nil && (windowExpired || retryTail) {
		if lastSession != nil && !s.maintenanceSessionReleased(ctx, *lastSession) {
			finalState, problem = "unconfirmed", "DATABASE_MAINTENANCE_RESULT_UNCONFIRMED"
			return finish(e)
		}
		retryWindow = true
		if windowExpired {
			finalState, problem = "failed", "DATABASE_MAINTENANCE_WINDOW_EXPIRED"
		}
	}
	return finish(e)
}

// PostgreSQL may still be handling a pgx cancellation when Execute returns.
// Recheck only the same session within the original three-second budget.
// A failed lookup never proves the old command exited.
func (s *Service) maintenanceSessionReleased(ctx context.Context, session repo.MaintenanceSession) bool {
	check, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for delay := 100 * time.Millisecond; check.Err() == nil; delay = min(2*delay, 500*time.Millisecond) {
		active, err := s.maintenance.backend.SessionActive(check, session, false)
		if err != nil || !active {
			return err == nil && check.Err() == nil
		}
		select {
		case <-check.Done():
			return false
		case <-time.After(delay):
		}
	}
	return false
}

const (
	maintenanceSpaceInsufficient = "DATABASE_MAINTENANCE_SPACE_INSUFFICIENT"
	maintenanceBudgetUnavailable = "DATABASE_MAINTENANCE_BUDGET_UNAVAILABLE"
	maintenanceLockTimeout       = "DATABASE_MAINTENANCE_LOCK_TIMEOUT"
)

func isMaintenanceSafetyWait(code string) bool {
	return code == maintenanceSpaceInsufficient || code == maintenanceBudgetUnavailable || code == maintenanceRootCheckUnavailable
}

// A concurrent Root check must not turn a confirmed revocation or an
// unrelated SQL failure (including an unknown commit outcome) into a retry.
func maintenanceCommandResult(err, cause error) (error, error) {
	if dto.CodeOf(err) == maintenanceRootRevoked {
		return err, err
	}
	if err == nil && dto.CodeOf(cause) == maintenanceRootRevoked {
		return cause, cause
	}
	if dto.CodeOf(cause) == maintenanceRootCheckUnavailable && err != nil &&
		dto.CodeOf(err) != maintenanceRootCheckUnavailable && !errors.Is(err, context.Canceled) {
		return err, nil
	}
	return err, cause
}

func maintenancePause(err, cause error) *DatabaseMaintenanceWait {
	safetyError := err
	if cause != nil {
		safetyError = cause
	}
	if code := dto.CodeOf(safetyError); isMaintenanceSafetyWait(code) {
		return &DatabaseMaintenanceWait{Code: code}
	}
	// The WAL budget could not be measured. Do not manufacture a threshold
	// breach or assume space is available. Execute rechecks the original limit.
	if cause == nil && errors.Is(err, repo.ErrIncrementalWALProbeTimeout) {
		return &DatabaseMaintenanceWait{Code: maintenanceBudgetUnavailable}
	}
	if cause == nil && errors.Is(err, repo.ErrIncrementalTableLock) {
		return &DatabaseMaintenanceWait{Code: maintenanceLockTimeout}
	}
	if cause == nil && errors.Is(err, repo.ErrIncrementalLongTransaction) {
		return &DatabaseMaintenanceWait{Code: repo.IncrementalLongTransactionCode}
	}
	var wal *repo.IncrementalWALStop
	if cause == nil && errors.As(err, &wal) {
		return &DatabaseMaintenanceWait{Code: "DATABASE_MAINTENANCE_INCREMENTAL_WAL_BUDGET", WAL: wal}
	}
	return nil
}

// The caller must have confirmed that any previous SQL session has exited.
func (s *Service) recordMaintenanceWait(ctx context.Context, item event_bus.StreamTaskDelivery, id string, pause *DatabaseMaintenanceWait, cause error) error {
	_, err := s.maintenanceDeliveryChange(ctx, item, id, false, func(x *DatabaseMaintenanceRun) error {
		if x.State == "cancel_requested" {
			return controlError(409, "DATABASE_MAINTENANCE_CANCELLED")
		}
		if x.State != "running" {
			return repo.ErrRevisionConflict
		}
		x.Session = nil
		x.Wait = pause
		var stopped *repo.IncrementalBatchStop
		if len(x.Steps) == 1 && errors.As(cause, &stopped) {
			stopped.Batch.Deferred = true
			x.Steps[0].recordIncrementalBatch(stopped.Batch)
		}
		return nil
	})
	if err == nil && pause.Code == maintenanceRootCheckUnavailable {
		logger.WarnF(logger.WithLogFields(ctx, map[string]any{
			"run_id": id, "check": "submitter_root", "reason": pause.Code,
		}), "database maintenance paused pending Root verification")
	}
	return err
}

func (s *Service) waitForMaintenanceRecovery(ctx context.Context, v DatabaseMaintenanceRun, lease *budget.Lease, pause *DatabaseMaintenanceWait) (bool, error) {
	const recheck = 30 * time.Second
	const minimumBatch = 4 * time.Minute
	timer := time.NewTimer(recheck)
	defer timer.Stop()
	for time.Until(*v.WindowEndsAt) >= minimumBatch+recheck {
		select {
		case <-ctx.Done():
			return false, context.Cause(ctx)
		case <-timer.C:
		}
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		var err error
		if lease == nil {
			err = s.maintenanceRunGuard(check, v)
		} else {
			err = s.maintenanceSafety(check, v, lease.ID())
		}
		if isMaintenanceSafetyWait(dto.CodeOf(err)) {
			cancel()
			timer.Reset(recheck)
			continue
		}
		ready := err == nil
		if ready && pause.WAL != nil {
			ready, err = s.maintenance.backend.IncrementalRecoveryReady(check, pause.WAL, v.PeakBytes)
		} else if ready && pause.Code == repo.IncrementalLongTransactionCode {
			ready, err = s.maintenance.backend.IncrementalTransactionReady(check)
		}
		cancel()
		if ready || err != nil {
			return ready, err
		}
		timer.Reset(recheck)
	}
	return false, nil
}

func (s *Service) maintenanceRunGuard(ctx context.Context, v DatabaseMaintenanceRun) error {
	if e := s.maintenanceGate(ctx); e != nil {
		return e
	}
	row, e := s.maintenanceLedger().Get(ctx, s.opts.DB, v.ID)
	if e != nil {
		return controlError(503, "DATABASE_MAINTENANCE_LEDGER_UNAVAILABLE")
	}
	current, e := decodeMaintenance(row, v.ScopeID)
	if e != nil {
		return e
	}
	if current.State == "cancel_requested" {
		return controlError(409, "DATABASE_MAINTENANCE_CANCELLED")
	}
	if current.State != "running" {
		return controlError(409, "DATABASE_MAINTENANCE_RESULT_UNCONFIRMED")
	}
	return s.checkMaintenanceRoot(ctx, v.Actor)
}

func (s *Service) maintenanceSafety(ctx context.Context, v DatabaseMaintenanceRun, leaseID string) error {
	if e := s.maintenanceRunGuard(ctx, v); e != nil {
		return e
	}
	snap, e := s.opts.Budget.Status(ctx)
	if e != nil {
		return controlError(503, maintenanceBudgetUnavailable)
	}
	return maintenanceBudgetSafety(snap, v.Mode, leaseID)
}

func maintenanceBudgetSafety(snap budget.Snapshot, mode, leaseID string) error {
	var own int64
	found := false
	for _, r := range snap.Active {
		if r.ID == leaseID {
			own = r.PeakBytes - r.WrittenBytes
			found = true
		}
	}
	if !found {
		return controlError(409, "DATABASE_MAINTENANCE_LEASE_UNCONFIRMED")
	}
	floor := snap.CriticalFreeBytes
	switch mode {
	case "compact":
		floor += 1 << 30
	case repo.IncrementalMaintenanceMode:
		floor += 64 << 20
	}
	if snap.AvailableBytes-(snap.ReservedBytes-own) < floor {
		return controlError(409, "DATABASE_MAINTENANCE_SPACE_INSUFFICIENT")
	}
	return nil
}
