package db

import (
	"testing"
	"time"
)

func TestStoreCRUD(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	srv := &Server{
		Name:            "WIN-SQL2025-VM",
		ConnectionMode:  "esxi_guest",
		ESXiHost:        "192.168.10.10",
		VMName:          "SQL2025-ERP",
		SQLVersionName:  "SQL Server 2025",
		SQLMajorVersion: 17,
		Status:          "online",
	}
	if err := s.CreateServer(srv); err != nil {
		t.Fatalf("CreateServer: %v", err)
	}

	if err := s.UpsertDatabases(srv.ID, []DatabaseInfo{
		{Name: "ERP_Prod", RecoveryModel: "FULL", CompatibilityLevel: 170, SizeMB: 1024.5, StateDesc: "ONLINE"},
		{Name: "master", RecoveryModel: "SIMPLE", CompatibilityLevel: 170, SizeMB: 10, StateDesc: "ONLINE", IsSystem: true},
	}); err != nil {
		t.Fatalf("UpsertDatabases: %v", err)
	}

	gotSrv, err := s.GetServer(srv.ID)
	if err != nil {
		t.Fatalf("GetServer: %v", err)
	}
	if gotSrv.DatabaseCount != 1 {
		t.Fatalf("expected 1 user DB count, got %d", gotSrv.DatabaseCount)
	}

	task := &BackupTask{
		Name:              "ERP Nightly",
		ServerID:          srv.ID,
		DatabaseSelection: "selected",
		SelectedDatabases: []string{"ERP_Prod"},
		Enabled:           true,
		FullSchedule:      ScheduleConfig{Mode: "daily", Time: "02:00"},
		DiffEnabled:       true,
		DiffSchedule:      ScheduleConfig{Mode: "interval_hours", IntervalMinutes: 360},
		LogEnabled:        true,
		LogSchedule:       ScheduleConfig{Mode: "interval_minutes", IntervalMinutes: 30},
		Checksum:          true,
		VerifyOnly:        true,
		CompressionMode:   "auto_smart",
		EncryptionEnabled: true,
		RetentionMode:     "gfs",
		RetentionDaily:    7,
		RetentionWeekly:   4,
		RetentionMonthly:  3,
	}
	if err := s.CreateTask(task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	rec := &BackupRecord{
		TaskID:          task.ID,
		ServerID:        srv.ID,
		ServerName:      srv.Name,
		DatabaseName:    "ERP_Prod",
		BackupType:      "FULL",
		SQLMajorVersion: 17,
		SQLVersionName:  "SQL Server 2025",
		StartedAt:       now,
		CompletedAt:     now,
		FilePath:        "/tmp/erp.bak",
		FileName:        "erp.bak",
		Verified:        true,
	}
	if err := s.InsertBackupRecord(rec); err != nil {
		t.Fatalf("InsertBackupRecord: %v", err)
	}

	list, err := s.ListBackupRecords(srv.ID, "ERP_Prod", false)
	if err != nil || len(list) != 1 {
		t.Fatalf("expected 1 backup record, got %d (err=%v)", len(list), err)
	}

	if err := s.SetSetting("language", "ar"); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	var lang string
	found, err := s.GetSetting("language", &lang)
	if err != nil || !found || lang != "ar" {
		t.Fatalf("expected setting ar, got %q (found=%v err=%v)", lang, found, err)
	}
}

func TestJobProgressAndLifecycle(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	j1 := &Job{
		ID:               "job-run1",
		JobType:          "BACKUP",
		ServerName:       "Main ERP",
		DatabaseName:     "ERP_Prod",
		BackupType:       "FULL",
		Status:           "running",
		ProgressPct:      48,
		CurrentStep:      "Verifying backup",
		BytesTransferred: 1024,
		BytesTotal:       4096,
		SpeedBps:         512,
		Phase:            "verify",
		VerifyStatus:     "running",
		VerifyPct:        60,
	}
	if err := s.CreateJob(j1); err != nil {
		t.Fatalf("CreateJob j1: %v", err)
	}
	got, err := s.GetJob("job-run1")
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}
	if got.Phase != "verify" || got.VerifyStatus != "running" || got.VerifyPct != 60 || got.BytesTotal != 4096 || got.SpeedBps != 512 {
		t.Fatalf("unexpected job fields: %+v", got)
	}

	j1.VerifyStatus = "passed"
	j1.VerifyPct = 100
	j1.Status = "completed"
	j1.Phase = "done"
	j1.ProgressPct = 100
	if err := s.UpdateJob(j1); err != nil {
		t.Fatalf("UpdateJob: %v", err)
	}

	j2 := &Job{
		ID:           "job-stale",
		JobType:      "BACKUP",
		ServerName:   "Main ERP",
		DatabaseName: "ERP_Prod",
		BackupType:   "DIFF",
		Status:       "running",
		ProgressPct:  5,
		Phase:        "queued",
		VerifyStatus: "pending",
	}
	if err := s.CreateJob(j2); err != nil {
		t.Fatalf("CreateJob j2: %v", err)
	}

	// ClearFinishedJobs removes completed j1 and keeps running j2.
	cleared, err := s.ClearFinishedJobs()
	if err != nil || cleared != 1 {
		t.Fatalf("expected 1 cleared finished job, got %d (err=%v)", cleared, err)
	}

	// CleanupStaleRunningJobs marks leftover running j2 as failed on restart.
	cleaned, err := s.CleanupStaleRunningJobs()
	if err != nil || cleaned != 1 {
		t.Fatalf("expected 1 stale job cleaned, got %d (err=%v)", cleaned, err)
	}
	stale, err := s.GetJob("job-stale")
	if err != nil {
		t.Fatalf("GetJob stale: %v", err)
	}
	if stale.Status != "failed" || stale.Phase != "done" || stale.CompletedAt == "" {
		t.Fatalf("unexpected cleaned stale job: %+v", stale)
	}
}

