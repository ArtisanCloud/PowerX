package storagegov

import (
	"strings"
	"time"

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

func (v DatabaseMaintenanceRun) windowStart() time.Time {
	if v.WindowStartsAt != nil {
		return *v.WindowStartsAt
	}
	return v.At
}

func (v DatabaseMaintenanceRun) validSchedule() bool {
	if !validDailyMinute(v.DailyStartUTCMinute, v.TargetDatabaseBytes) {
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
		WindowMinutes: v.WindowMinutes, TargetDatabaseBytes: v.TargetDatabaseBytes,
		DailyStartUTCMinute: v.DailyStartUTCMinute, RecoveryWAL: v.WALStop, Steps: []DatabaseMaintenanceStep{},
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
