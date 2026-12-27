package scheduler

import (
	"testing"
	"time"

	"synosqlbackup/internal/db"
)

func TestIsDuePreventsImmediateRunaway(t *testing.T) {
	created := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	createdISO := created.Format(time.RFC3339)

	diffCfg := db.ScheduleConfig{Mode: "interval_hours", IntervalMinutes: 360}
	if isDue(diffCfg, "", createdISO, created.Add(30*time.Second)) {
		t.Fatal("new task DIFF must not trigger 30s after creation")
	}
	if isDue(diffCfg, "", createdISO, created.Add(5*time.Hour+59*time.Minute)) {
		t.Fatal("DIFF must not trigger before 6h elapsed from creation")
	}
	if !isDue(diffCfg, "", createdISO, created.Add(6*time.Hour)) {
		t.Fatal("expected DIFF due once 6h elapsed from creation")
	}
	if isDue(diffCfg, "", "", created.Add(time.Minute)) {
		t.Fatal("interval schedule with neither lastRun nor createdAt must not fire immediately")
	}

	logCfg := db.ScheduleConfig{Mode: "interval_minutes", IntervalMinutes: 30}
	if isDue(logCfg, "", createdISO, created.Add(30*time.Second)) {
		t.Fatal("new task LOG must not trigger 30s after creation")
	}
	if !isDue(logCfg, "", createdISO, created.Add(30*time.Minute)) {
		t.Fatal("expected LOG due after 30m elapsed")
	}

	// Daily schedule fires once at exact HH:MM, not again 30s later.
	dailyCfg := db.ScheduleConfig{Mode: "daily", Time: "02:00"}
	at0200 := time.Date(2026, 12, 27, 2, 0, 10, 0, time.UTC)
	if !isDue(dailyCfg, "", createdISO, at0200) {
		t.Fatal("expected daily schedule due at 02:00")
	}
	if isDue(dailyCfg, at0200.Format(time.RFC3339), createdISO, at0200.Add(30*time.Second)) {
		t.Fatal("daily schedule must not re-fire 30s later")
	}
}
