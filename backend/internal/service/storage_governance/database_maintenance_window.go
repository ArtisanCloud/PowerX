package storagegov

import (
	"context"
	"errors"
	"strings"
	"time"

	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/storage_governance"
	"github.com/ArtisanCloud/PowerX/pkg/event_bus"
	"github.com/google/uuid"
)

// An explicit UTC minute binds future windows to a fixed daily schedule.
// The first window can already be open, including one that crossed midnight.
func dailyMaintenanceWindow(now time.Time, minuteUTC, durationMinutes int) (start, end time.Time) {
	now = now.UTC()
	start = time.Date(now.Year(), now.Month(), now.Day(), minuteUTC/60, minuteUTC%60, 0, 0, time.UTC)
	if start.After(now) {
		start = start.AddDate(0, 0, -1)
	}
	duration := time.Duration(durationMinutes) * time.Minute
	if !now.Before(start.Add(duration)) {
		start = start.AddDate(0, 0, 1)
	}
	return start, start.Add(duration)
}

func validDailyMinute(minute *int, target int64) bool {
	return minute == nil || target > 0 && *minute >= 0 && *minute < 24*60
}

// Compare both distances around midnight, including windows crossing UTC days.
// Keep the existing eight-hour ceiling across the entire daily plan.
func validOtherWindow(start *int, minutes int, other *MaintenanceDailyWindow) bool {
	if other == nil {
		return true
	}
	if start == nil || other.StartUTCMinute == nil || *other.StartUTCMinute < 0 || *other.StartUTCMinute >= 1440 ||
		other.WindowMinutes < 12 || other.WindowMinutes > maintenanceMaximumWindowMinutes-minutes {
		return false
	}
	distance := (*other.StartUTCMinute - *start + 1440) % 1440
	return minutes <= distance && other.WindowMinutes <= 1440-distance
}

func (v DatabaseMaintenanceRun) windowStart() time.Time {
	if v.WindowStartsAt != nil {
		return *v.WindowStartsAt
	}
	return v.At
}

// Omission preserves the default pace of existing plans. A round must fit either window.
func validRoundMinutes(minutes *int, window int, other *MaintenanceDailyWindow) bool {
	return minutes == nil || *minutes >= 5 && *minutes <= window && (other == nil || *minutes <= other.WindowMinutes)
}

func (v DatabaseMaintenanceRun) validSchedule() bool {
	if !validRoundMinutes(v.RoundMinutes, v.WindowMinutes, v.OtherDailyWindow) {
		return false
	}
	if !validDailyMinute(v.DailyStartUTCMinute, v.TargetDatabaseBytes) || !validOtherWindow(v.DailyStartUTCMinute, v.WindowMinutes, v.OtherDailyWindow) {
		return false
	}
	if v.DailyStartUTCMinute == nil {
		return v.PlanID == "" && v.WindowStartsAt == nil && v.State != "scheduled" && v.State != "window_ended" && v.RecoveryWAL == nil
	}
	if v.State == "preview" || v.State == "consumed" {
		return v.PlanID == "" && v.WindowStartsAt == nil
	}
	if !validTargetUUID(v.PlanID) || v.WindowStartsAt == nil || v.WindowEndsAt == nil {
		return false
	}
	start := v.WindowStartsAt.UTC()
	return start.Hour()*60+start.Minute() == *v.DailyStartUTCMinute && start.Second() == 0 && start.Nanosecond() == 0
}

func (v *DatabaseMaintenanceRun) setDailyWindow(at time.Time) {
	start, end := dailyMaintenanceWindow(at, *v.DailyStartUTCMinute, v.WindowMinutes)
	if other := v.OtherDailyWindow; other != nil {
		// dailyMaintenanceWindow returns an open window, otherwise the next one.
		otherStart, otherEnd := dailyMaintenanceWindow(at, *other.StartUTCMinute, other.WindowMinutes)
		if otherStart.Before(start) {
			v.OtherDailyWindow = &MaintenanceDailyWindow{StartUTCMinute: v.DailyStartUTCMinute, WindowMinutes: v.WindowMinutes}
			v.DailyStartUTCMinute, v.WindowMinutes = other.StartUTCMinute, other.WindowMinutes
			start, end = otherStart, otherEnd
		}
	}
	v.WindowStartsAt, v.WindowEndsAt = &start, &end
	if start.After(v.At) {
		v.State = "scheduled"
	} else {
		v.State = "queued"
	}
}

func (v DatabaseMaintenanceRun) nextDailyWindow(now time.Time) DatabaseMaintenanceRun {
	// Start a fresh bounded delivery. Never copy sessions, counters or disk reservations.
	next := DatabaseMaintenanceRun{ID: uuid.NewString(), Version: 1, PlanID: v.PlanID,
		ScopeID: v.ScopeID, Actor: v.Actor, PreviewID: v.PreviewID, Mode: v.Mode, Tables: v.Tables,
		At: now, UpdatedAt: now, Before: *v.After, PeakBytes: v.PeakBytes,
		RoundMinutes: v.RoundMinutes, WindowMinutes: v.WindowMinutes, TargetDatabaseBytes: v.TargetDatabaseBytes,
		DailyStartUTCMinute: v.DailyStartUTCMinute, OtherDailyWindow: v.OtherDailyWindow, RecoveryWAL: v.WALStop, Steps: []DatabaseMaintenanceStep{},
	}
	if len(v.Tables) == 2 && len(v.Steps) == 1 {
		switch v.Problem {
		case "DATABASE_MAINTENANCE_INCREMENTAL_PROTECTED_TAIL", "DATABASE_MAINTENANCE_INCREMENTAL_NO_HEADROOM", "DATABASE_MAINTENANCE_INCREMENTAL_NO_RECLAIM":
			next.DeferTable = v.Steps[0].TableID
		}
	}
	if next.RecoveryWAL == nil && v.Session == nil {
		next.RecoveryWAL = v.RecoveryWAL
	}
	anchor := now
	if v.WindowEndsAt.After(anchor) {
		anchor = *v.WindowEndsAt
	}
	next.setDailyWindow(anchor)
	return next
}

func (v DatabaseMaintenanceRun) measuredOutcome() DatabaseMaintenanceRun {
	if v.State == "completed" && v.TargetDatabaseBytes > 0 && (v.After == nil || v.After.DatabaseBytes > v.TargetDatabaseBytes) {
		v.State = "target_unmet"
	}
	return v
}

func maintenanceDeliveryMatches(msg event_bus.TaskMessage, id string) bool {
	record := msg.Metadata["taskbus_record_id"]
	tenant := msg.Metadata["taskbus_record_tenant"]
	if record == "" {
		return msg.ID == id && (tenant == "" || tenant == maintenanceTenant)
	}
	suffix, recovered := strings.CutPrefix(msg.ID, id+":recover:")
	return record == id && tenant == maintenanceTenant && (msg.ID == id || recovered && validTargetUUID(suffix))
}

func (v *DatabaseMaintenanceRun) resolveWindowOutcome(retryWindow, cancelled bool) {
	goalUnmet := v.TargetDatabaseBytes > 0 && (v.After == nil || v.After.DatabaseBytes > v.TargetDatabaseBytes)
	if cancelled && v.State != "unconfirmed" && (v.State != "completed" || goalUnmet) {
		v.State = "cancelled"
		return
	}
	if v.TargetDatabaseBytes == 0 || (v.State != "completed" && !retryWindow) {
		return
	}
	switch {
	case v.After == nil:
		v.State, v.Problem = "failed", "DATABASE_MAINTENANCE_OBSERVATION_UNAVAILABLE"
	case v.After.DatabaseBytes <= v.TargetDatabaseBytes:
		v.State, v.Problem, v.WALStop = "completed", "", nil
	case v.DailyStartUTCMinute != nil:
		v.State = "window_ended"
	default:
		v.State = "target_unmet"
	}
}

// A daily plan can authorize both known tables. Each SQL session still
// receives exactly one table and keeps its own WAL baseline and receipts.
func validMaintenanceScope(mode string, ids []string) bool {
	return repo.ValidMaintenanceRequest(mode, ids) ||
		mode == repo.IncrementalMaintenanceMode && len(ids) == 2 && repo.ValidMaintenanceTables(ids) &&
			repo.ValidMaintenanceRequest(mode, ids[:1]) && repo.ValidMaintenanceRequest(mode, ids[1:])
}

func localTailStop(err error) bool {
	return errors.Is(err, repo.ErrIncrementalProtected) || errors.Is(err, repo.ErrIncrementalCapacity) || errors.Is(err, repo.ErrIncrementalNoReclaim)
}

// Recheck before every window. Prefer the larger usable free-space estimate,
// giving the other table priority for one window after a failed truncation.
func (s *Service) rankMaintenanceTables(ctx context.Context, snap repo.MaintenanceSnapshot, ids []string, deferTable string) error {
	best := -1
	var free int64
	var blocked error
	for i, id := range ids {
		score, err := s.maintenance.backend.CheckIncremental(ctx, snap, id)
		if err != nil {
			if !localTailStop(err) {
				return err
			}
			blocked = err
			continue
		}
		if best < 0 || ids[best] == deferTable || id != deferTable && score > free {
			best, free = i, score
		}
	}
	if best < 0 {
		return blocked
	}
	ids[0], ids[best] = ids[best], ids[0]
	return nil
}
