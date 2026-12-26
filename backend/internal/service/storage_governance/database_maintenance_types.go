package storagegov

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/storage_governance"
	"github.com/ArtisanCloud/PowerX/pkg/event_bus"
	"gorm.io/gorm"
)

// DatabaseMaintenanceBackend 隔离 PostgreSQL 自动提交操作，测试不使用日常数据库。
type DatabaseMaintenanceBackend interface {
	Inspect(context.Context) (repo.MaintenanceSnapshot, error)
	CheckIncremental(context.Context, repo.MaintenanceSnapshot, string) (int64, error)
	IncrementalTransactionReady(context.Context) (bool, error)
	IncrementalRecoveryReady(context.Context, *repo.IncrementalWALStop, int64) (bool, error)
	Execute(context.Context, string, string, repo.MaintenanceSnapshot, []string, int64, func(string, repo.MaintenanceSession) error, func(string) error, func(context.Context) error, func(repo.MaintenanceIncrementalReport) error, ...repo.MaintenanceIncrementalPlan) error
	SessionActive(context.Context, repo.MaintenanceSession, bool) (bool, error)
	RootActive(context.Context, uint64) (bool, error)
}
type maintenanceTaskBus interface {
	Register(context.Context, *gorm.DB, event_bus.TaskMessage) error
	Enqueue(context.Context, event_bus.TaskMessage) error
	Recover(context.Context, string, string) error
	Dequeue(context.Context, string, string, string, string, int64, time.Duration) ([]event_bus.StreamTaskDelivery, error)
	Apply(context.Context, event_bus.StreamTaskDelivery, func(*gorm.DB) error) error
	Complete(context.Context, event_bus.StreamTaskDelivery, func(*gorm.DB) error) error
	Renew(context.Context, event_bus.StreamTaskDelivery) error
	Ack(context.Context, event_bus.StreamTaskDelivery) error
	Reject(context.Context, event_bus.StreamTaskDelivery, string, bool) error
}
type databaseMaintenance struct {
	backend DatabaseMaintenanceBackend
	queue   maintenanceTaskBus
	once    sync.Once
	started atomic.Bool
	done    chan struct{}
	wake    chan struct{}
}
type DatabaseMaintenanceStep struct {
	TableID               string                               `json:"table_id"`
	State                 string                               `json:"state"`
	StartedAt             time.Time                            `json:"started_at"`
	FinishedAt            *time.Time                           `json:"finished_at,omitempty"`
	Incremental           *repo.MaintenanceIncrementalProgress `json:"incremental,omitempty"`
	IncrementalBatches    []repo.MaintenanceIncrementalBatch   `json:"incremental_batches,omitempty"`
	IncrementalStopReason string                               `json:"incremental_stop_reason,omitempty"`
}

func (s *DatabaseMaintenanceStep) recordIncrementalBatch(batch repo.MaintenanceIncrementalBatch) {
	s.IncrementalBatches = append(s.IncrementalBatches, batch)
	if batch.HeapReclaimedBytes == 0 {
		return
	}
	if s.Incremental == nil {
		s.Incremental = &repo.MaintenanceIncrementalProgress{}
	}
	s.Incremental.SlicesCompleted++
	s.Incremental.HeapReclaimedBytes += batch.HeapReclaimedBytes
}

const maintenanceMaximumWindowMinutes = 8 * 60

func validMaintenanceWindow(mode string, minutes int, targetBytes int64) bool {
	if minutes == 0 && targetBytes == 0 {
		return true // Older previews and receipts authorize one round.
	}
	return mode == repo.IncrementalMaintenanceMode && minutes >= 12 && minutes <= maintenanceMaximumWindowMinutes &&
		targetBytes >= 0 && targetBytes <= 1<<50
}

type DatabaseMaintenanceWait struct {
	Code string                   `json:"code"`
	WAL  *repo.IncrementalWALStop `json:"wal,omitempty"`
}

// The primary fields describe the current delivery. The other window is
// carried forward under the same plan, never registered as a parallel job.
type MaintenanceDailyWindow struct {
	StartUTCMinute *int `json:"start_utc_minute"`
	WindowMinutes  int  `json:"window_minutes"`
}

type DatabaseMaintenanceRun struct {
	RoundMinutes              *int                      `json:"round_minutes,omitempty"`
	OtherDailyWindow          *MaintenanceDailyWindow   `json:"other_daily_window,omitempty"`
	DeferTable                string                    `json:"defer_table,omitempty"`
	DailyStartUTCMinute       *int                      `json:"daily_start_utc_minute,omitempty"`
	RecoveryWAL               *repo.IncrementalWALStop  `json:"recovery_wal,omitempty"`
	PlanID                    string                    `json:"plan_id,omitempty"`
	WindowStartsAt            *time.Time                `json:"window_starts_at,omitempty"`
	Wait                      *DatabaseMaintenanceWait  `json:"wait,omitempty"`
	WindowMinutes             int                       `json:"window_minutes,omitempty"`
	WindowEndsAt              *time.Time                `json:"window_ends_at,omitempty"`
	TargetDatabaseBytes       int64                     `json:"target_database_bytes,omitempty"`
	ID                        string                    `json:"id"`
	Version                   int64                     `json:"version"`
	ScopeID                   string                    `json:"scope_id"`
	State                     string                    `json:"state"`
	Mode                      string                    `json:"mode"`
	Actor                     uint64                    `json:"actor"`
	At                        time.Time                 `json:"at"`
	UpdatedAt                 time.Time                 `json:"updated_at"`
	ExpiresAt                 *time.Time                `json:"expires_at,omitempty"`
	PreviewID                 string                    `json:"preview_id,omitempty"`
	Tables                    []string                  `json:"tables"`
	Before                    repo.MaintenanceSnapshot  `json:"before"`
	After                     *repo.MaintenanceSnapshot `json:"after,omitempty"`
	PeakBytes                 int64                     `json:"peak_bytes"`
	ReservationID             string                    `json:"reservation_id,omitempty"`
	Session                   *repo.MaintenanceSession  `json:"session,omitempty"`
	Steps                     []DatabaseMaintenanceStep `json:"steps"`
	Problem                   string                    `json:"problem,omitempty"`
	WALStop                   *repo.IncrementalWALStop  `json:"wal_stop,omitempty"`
	CancelledBy               uint64                    `json:"cancelled_by,omitempty"`
	ReviewedBy                uint64                    `json:"reviewed_by,omitempty"`
	FilesystemAvailableBefore *int64                    `json:"filesystem_available_before,omitempty"`
	FilesystemAvailableAfter  *int64                    `json:"filesystem_available_after,omitempty"`
}
type DatabaseMaintenanceStatus struct {
	ScopeID       string                    `json:"scope_id"`
	Ready         bool                      `json:"ready"`
	WorkerEnabled bool                      `json:"worker_enabled"`
	WorkerRunning bool                      `json:"worker_running"`
	Problem       string                    `json:"problem,omitempty"`
	Snapshot      *repo.MaintenanceSnapshot `json:"snapshot,omitempty"`
	Active        *DatabaseMaintenanceRun   `json:"active,omitempty"`
	Runs          []DatabaseMaintenanceRun  `json:"runs"`
}
type DatabaseMaintenancePreview struct {
	RoundMinutes        *int                    `json:"round_minutes,omitempty"`
	OtherDailyWindow    *MaintenanceDailyWindow `json:"other_daily_window,omitempty"`
	DailyStartUTCMinute *int                    `json:"daily_start_utc_minute,omitempty"`
	WindowMinutes       int                     `json:"window_minutes,omitempty"`
	TargetDatabaseBytes int64                   `json:"target_database_bytes,omitempty"`
	Mode                string                  `json:"mode"`
	Tables              []string                `json:"tables"`
}
type DatabaseMaintenanceRequest struct {
	RequestID              string `json:"request_id"`
	PreviewID              string `json:"preview_id"`
	Confirm                bool   `json:"confirm"`
	ExclusiveLockConfirmed bool   `json:"exclusive_lock_confirmed"`
}
