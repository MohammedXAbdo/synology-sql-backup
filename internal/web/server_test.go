package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"synosqlbackup/internal/backup"
	"synosqlbackup/internal/crypto"
	"synosqlbackup/internal/db"
	"synosqlbackup/internal/notify"
	"synosqlbackup/internal/updater"
)

func newTestServer(t *testing.T) (*Server, *db.Store, *crypto.Vault) {
	t.Helper()
	dir := t.TempDir()
	vault, err := crypto.OpenVault(dir)
	if err != nil {
		t.Fatalf("OpenVault: %v", err)
	}
	store, err := db.Open(dir)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	notifier := notify.NewDispatcher(store, vault)
	backupDir := filepath.Join(dir, "backups")
	manager := backup.NewManager(store, vault, notifier, backupDir)
	upd := updater.NewManager(dir, "1.4.0-0001", manager.HasRunningJobs, nil)
	return NewServer(store, vault, manager, notifier, upd, "1.4.0-0001"), store, vault
}

func TestCloneTaskFlows(t *testing.T) {
	srv, store, _ := newTestServer(t)
	h := srv.Handler()

	// Seed a server with a FULL recovery model database.
	dbSrv := &db.Server{
		Name:            "WIN-SQL2025-TEST",
		ConnectionMode:  "demo_lab",
		Host:            "10.0.0.10",
		SQLVersionName:  "SQL Server 2025",
		SQLMajorVersion: 17,
		SQLEdition:      "Enterprise Edition",
	}
	if err := store.CreateServer(dbSrv); err != nil {
		t.Fatalf("CreateServer: %v", err)
	}
	if err := store.UpsertDatabases(dbSrv.ID, []db.DatabaseInfo{
		{Name: "ERP_Main", RecoveryModel: "FULL", StateDesc: "ONLINE"},
	}); err != nil {
		t.Fatalf("UpsertDatabases: %v", err)
	}

	// Create source encrypted task with Diff, Log, and GFS retention.
	createReq := map[string]any{
		"name":                  "ERP Daily",
		"server_id":             dbSrv.ID,
		"database_selection":    "selected",
		"selected_databases":    []string{"ERP_Main"},
		"enabled":               true,
		"full_schedule":         map[string]any{"mode": "daily", "time": "02:00"},
		"diff_enabled":          true,
		"diff_schedule":         map[string]any{"mode": "interval_hours", "interval_minutes": 360},
		"log_enabled":           true,
		"log_schedule":          map[string]any{"mode": "interval_minutes", "interval_minutes": 30},
		"checksum":              true,
		"verify_only":           true,
		"copy_only":             false,
		"compression_mode":      "sql_zstd",
		"encryption_enabled":    true,
		"encryption_passphrase": "Secret#2025",
		"retention_mode":        "gfs",
		"retention_daily":       10,
		"retention_weekly":      4,
		"retention_monthly":     6,
		"notify_on_failure":     true,
		"notify_on_success":     false,
	}
	body, _ := json.Marshal(createReq)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/tasks", bytes.NewReader(body))
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create source task status=%d body=%s", rec.Code, rec.Body.String())
	}
	var createResp struct {
		Task db.BackupTask `json:"task"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("unmarshal createResp: %v", err)
	}
	srcID := createResp.Task.ID
	if err := store.UpdateTaskLastRun(srcID, "FULL", "2026-12-27T02:00:00Z"); err != nil {
		t.Fatalf("UpdateTaskLastRun: %v", err)
	}
	srcStored, err := store.GetTask(srcID)
	if err != nil {
		t.Fatalf("GetTask src: %v", err)
	}
	if srcStored.EncryptionPassphraseEnc == "" {
		t.Fatal("expected source task to have encrypted passphrase")
	}

	// 1. UI Clone flow: POST /api/tasks with source_task_id + encryption_enabled:true + blank passphrase.
	uiCloneReq := map[string]any{
		"name":               "ERP Daily Custom Clone",
		"server_id":          dbSrv.ID,
		"database_selection": "selected",
		"selected_databases": []string{"ERP_Main"},
		"enabled":            true,
		"full_schedule":      map[string]any{"mode": "daily", "time": "03:00"},
		"diff_enabled":       true,
		"diff_schedule":      map[string]any{"mode": "interval_hours", "interval_minutes": 360},
		"log_enabled":        true,
		"log_schedule":       map[string]any{"mode": "interval_minutes", "interval_minutes": 30},
		"checksum":           true,
		"verify_only":        true,
		"compression_mode":   "sql_zstd",
		"encryption_enabled": true,
		"source_task_id":     srcID,
		"retention_mode":     "gfs",
		"retention_daily":    10,
		"retention_weekly":   4,
		"retention_monthly":  6,
	}
	body, _ = json.Marshal(uiCloneReq)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/tasks", bytes.NewReader(body))
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("UI clone status=%d body=%s", rec.Code, rec.Body.String())
	}
	var uiCloneResp struct {
		Task db.BackupTask `json:"task"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &uiCloneResp); err != nil {
		t.Fatalf("unmarshal uiCloneResp: %v", err)
	}
	if uiCloneResp.Task.ID == srcID {
		t.Fatalf("cloned task reused source ID %s", srcID)
	}
	if !uiCloneResp.Task.HasEncryptionKey {
		t.Fatal("expected UI cloned task to preserve has_encryption_key=true")
	}
	if uiCloneResp.Task.LastFullRunAt != "" {
		t.Fatalf("expected clean last_full_run_at, got %q", uiCloneResp.Task.LastFullRunAt)
	}
	uiCloneStored, _ := store.GetTask(uiCloneResp.Task.ID)
	if uiCloneStored.EncryptionPassphraseEnc != srcStored.EncryptionPassphraseEnc {
		t.Fatal("expected UI cloned task to inherit exact EncryptionPassphraseEnc")
	}

	// 2. UI Clone flow with encryption disabled must NOT inherit EncryptionPassphraseEnc.
	unencReq := map[string]any{
		"name":               "ERP Daily Unencrypted",
		"server_id":          dbSrv.ID,
		"database_selection": "selected",
		"selected_databases": []string{"ERP_Main"},
		"enabled":            true,
		"full_schedule":      map[string]any{"mode": "daily", "time": "04:00"},
		"compression_mode":   "auto_smart",
		"encryption_enabled": false,
		"source_task_id":     srcID,
		"retention_mode":     "chains",
		"retention_chains":   5,
	}
	body, _ = json.Marshal(unencReq)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/tasks", bytes.NewReader(body))
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("unencrypted clone status=%d body=%s", rec.Code, rec.Body.String())
	}
	var unencResp struct {
		Task db.BackupTask `json:"task"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &unencResp)
	if unencResp.Task.HasEncryptionKey {
		t.Fatal("expected unencrypted clone to have has_encryption_key=false")
	}
	unencStored, _ := store.GetTask(unencResp.Task.ID)
	if unencStored.EncryptionPassphraseEnc != "" {
		t.Fatal("expected unencrypted clone to have empty EncryptionPassphraseEnc")
	}

	// 3. Direct API clone endpoint called twice with empty body.
	for i, wantName := range []string{"ERP Daily (Copy)", "ERP Daily (Copy 2)"} {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPost, "/api/tasks/"+srcID+"/clone", nil)
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("clone #%d status=%d body=%s", i+1, rec.Code, rec.Body.String())
		}
		var resp struct {
			Task db.BackupTask `json:"task"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal clone #%d: %v", i+1, err)
		}
		if resp.Task.Name != wantName {
			t.Fatalf("clone #%d name=%q, want %q", i+1, resp.Task.Name, wantName)
		}
		if resp.Task.ID == srcID {
			t.Fatalf("clone #%d reused source ID", i+1)
		}
		if !resp.Task.DiffEnabled || !resp.Task.LogEnabled || resp.Task.RetentionMode != "gfs" || resp.Task.RetentionDaily != 10 {
			t.Fatalf("clone #%d did not preserve schedule/retention: %+v", i+1, resp.Task)
		}
		if !resp.Task.HasEncryptionKey {
			t.Fatalf("clone #%d lost has_encryption_key", i+1)
		}
		if resp.Task.LastFullRunAt != "" {
			t.Fatalf("clone #%d kept last_full_run_at=%q", i+1, resp.Task.LastFullRunAt)
		}
		stored, _ := store.GetTask(resp.Task.ID)
		if stored.EncryptionPassphraseEnc != srcStored.EncryptionPassphraseEnc {
			t.Fatalf("clone #%d did not preserve EncryptionPassphraseEnc", i+1)
		}
	}

	// 4. Not found and bad JSON checks.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/tasks/nonexistent/clone", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for nonexistent clone, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/tasks/"+srcID+"/clone", bytes.NewBufferString("{bad")))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for malformed JSON clone, got %d", rec.Code)
	}
}

func TestNextCloneTaskNameSuffixes(t *testing.T) {
	existing := []db.BackupTask{
		{Name: "النظام الرئيسي - نسخة"},
		{Name: "النظام الرئيسي - نسخة (Copy)"},
		{Name: "ERP"},
		{Name: "ERP (Copy)"},
	}
	got := nextCloneTaskName("ERP (Copy)", existing)
	if got != "ERP (Copy 2)" {
		t.Fatalf("got %q, want %q", got, "ERP (Copy 2)")
	}
	gotAr := nextCloneTaskName("النظام الرئيسي - نسخة 2", existing)
	if gotAr != "النظام الرئيسي (Copy)" {
		t.Fatalf("got %q, want %q", gotAr, "النظام الرئيسي (Copy)")
	}
}
