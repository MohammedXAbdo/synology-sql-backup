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
