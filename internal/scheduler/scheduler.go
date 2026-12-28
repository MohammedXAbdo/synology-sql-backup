package scheduler

import (
	"context"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"synosqlbackup/internal/backup"
	"synosqlbackup/internal/db"
)

// Scheduler checks enabled backup tasks every 30 seconds and triggers Full, Diff, or Log runs.
type Scheduler struct {
	store   *db.Store
	manager *backup.Manager
}

func New(store *db.Store, manager *backup.Manager) *Scheduler {
	return &Scheduler{store: store, manager: manager}
}

func (s *Scheduler) Start(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.tick(now)
		}
	}
}

func (s *Scheduler) tick(now time.Time) {
	tasks, err := s.store.ListTasks()
	if err != nil {
		return
	}
	for i := range tasks {
		t := tasks[i]
		if !t.Enabled {
			continue
		}
		if _, running := s.manager.IsTaskRunning(t.ID); running {
			continue
		}
		if isDue(t.FullSchedule, t.LastFullRunAt, t.CreatedAt, now) {
			if _, err := s.manager.TriggerTaskBackup(&t, "FULL"); err != nil {
				log.Printf("scheduler FULL error for task %s: %v", t.Name, err)
			}
			continue
		}
		if t.DiffEnabled && isDue(t.DiffSchedule, t.LastDiffRunAt, t.CreatedAt, now) {
			if _, err := s.manager.TriggerTaskBackup(&t, "DIFF"); err != nil {
				log.Printf("scheduler DIFF error for task %s: %v", t.Name, err)
			}
			continue
		}
		if t.LogEnabled && isDue(t.LogSchedule, t.LastLogRunAt, t.CreatedAt, now) {
			if _, err := s.manager.TriggerTaskBackup(&t, "LOG"); err != nil {
				log.Printf("scheduler LOG error for task %s: %v", t.Name, err)
			}
		}
	}
}

func isDue(cfg db.ScheduleConfig, lastRunISO, createdAtISO string, now time.Time) bool {
	var lastRun time.Time
	if lastRunISO != "" {
		lastRun, _ = time.Parse(time.RFC3339, lastRunISO)
	}
	baseline := lastRun
	if baseline.IsZero() && createdAtISO != "" {
		baseline, _ = time.Parse(time.RFC3339, createdAtISO)
	}

	switch strings.ToLower(strings.TrimSpace(cfg.Mode)) {
	case "daily":
		hr, min, ok := parseHHMM(cfg.Time)
		if !ok {
			return false
		}
		if now.Hour() != hr || now.Minute() != min {
			return false
		}
		return lastRun.IsZero() || now.Sub(lastRun) > 2*time.Minute
	case "weekly":
		hr, min, ok := parseHHMM(cfg.Time)
		if !ok {
			return false
		}
		if len(cfg.Days) > 0 {
			if !slices.Contains(cfg.Days, int(now.Weekday())) {
				return false
			}
		} else if now.Weekday() != time.Sunday {
			return false
		}
		if now.Hour() != hr || now.Minute() != min {
			return false
		}
		return lastRun.IsZero() || now.Sub(lastRun) > 2*time.Minute
	case "interval_hours":
		mins := cfg.IntervalMinutes
		if mins <= 0 {
			mins = 360
		}
		if baseline.IsZero() {
			return false
		}
		return now.Sub(baseline) >= time.Duration(mins)*time.Minute
	case "interval_minutes":
		mins := cfg.IntervalMinutes
		if mins <= 0 {
			mins = 30
		}
		if baseline.IsZero() {
			return false
		}
		return now.Sub(baseline) >= time.Duration(mins)*time.Minute
	default:
		return false
	}
}

func parseHHMM(s string) (int, int, bool) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 0, 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, false
	}
	return h, m, true
}
