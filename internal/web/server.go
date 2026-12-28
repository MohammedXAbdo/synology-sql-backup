package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"synosqlbackup/internal/backup"
	"synosqlbackup/internal/connector"
	"synosqlbackup/internal/crypto"
	"synosqlbackup/internal/db"
	"synosqlbackup/internal/notify"
	"synosqlbackup/internal/updater"
)

//go:embed static
var staticFS embed.FS

// Server exposes the REST API and embedded bilingual Synology DSM Web UI.
type Server struct {
	store    *db.Store
	vault    *crypto.Vault
	manager  *backup.Manager
	notifier *notify.Dispatcher
	updater  *updater.Manager
	version  string
	mux      *http.ServeMux
}

func NewServer(store *db.Store, vault *crypto.Vault, manager *backup.Manager, notifier *notify.Dispatcher, upd *updater.Manager, version string) *Server {
	s := &Server{
		store:    store,
		vault:    vault,
		manager:  manager,
		notifier: notifier,
		updater:  upd,
		version:  version,
		mux:      http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.mux
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/overview", s.handleOverview)

	s.mux.HandleFunc("POST /api/esxi/discover-vms", s.handleESXiDiscoverVMs)
	s.mux.HandleFunc("POST /api/servers/test", s.handleTestServer)
	s.mux.HandleFunc("GET /api/servers", s.handleListServers)
	s.mux.HandleFunc("POST /api/servers", s.handleCreateServer)
	s.mux.HandleFunc("PUT /api/servers/{id}", s.handleUpdateServer)
	s.mux.HandleFunc("DELETE /api/servers/{id}", s.handleDeleteServer)
	s.mux.HandleFunc("POST /api/servers/{id}/sync", s.handleSyncServer)
	s.mux.HandleFunc("GET /api/servers/{id}/databases", s.handleListDatabases)

	s.mux.HandleFunc("POST /api/demo/seed", s.handleDemoSeed)

	s.mux.HandleFunc("GET /api/tasks", s.handleListTasks)
	s.mux.HandleFunc("POST /api/tasks", s.handleCreateTask)
	s.mux.HandleFunc("PUT /api/tasks/{id}", s.handleUpdateTask)
	s.mux.HandleFunc("DELETE /api/tasks/{id}", s.handleDeleteTask)
	s.mux.HandleFunc("POST /api/tasks/{id}/clone", s.handleCloneTask)
	s.mux.HandleFunc("POST /api/tasks/{id}/run", s.handleRunTask)

	s.mux.HandleFunc("GET /api/recovery/databases", s.handleRecoveryDatabases)
	s.mux.HandleFunc("GET /api/recovery/timeline", s.handleRecoveryTimeline)
	s.mux.HandleFunc("POST /api/recovery/plan", s.handleRecoveryPlan)
	s.mux.HandleFunc("POST /api/recovery/restore", s.handleRecoveryRestore)

	s.mux.HandleFunc("GET /api/backups/{id}/download", s.handleBackupDownload)
	s.mux.HandleFunc("POST /api/backups/{id}/pin", s.handleBackupPin)

	s.mux.HandleFunc("GET /api/jobs", s.handleListJobs)
	s.mux.HandleFunc("POST /api/jobs/clear", s.handleClearJobs)
	s.mux.HandleFunc("GET /api/jobs/{id}", s.handleGetJob)
	s.mux.HandleFunc("POST /api/jobs/{id}/cancel", s.handleCancelJob)

	s.mux.HandleFunc("GET /api/settings", s.handleGetSettings)
	s.mux.HandleFunc("PUT /api/settings", s.handlePutSettings)
	s.mux.HandleFunc("POST /api/settings/test-notification", s.handleTestNotification)

	s.mux.HandleFunc("GET /api/system/update/status", s.handleUpdateStatus)
	s.mux.HandleFunc("POST /api/system/update/check", s.handleUpdateCheck)
	s.mux.HandleFunc("POST /api/system/update/apply", s.handleUpdateApply)
	s.mux.HandleFunc("GET /api/system/update/spk", s.handleUpdateDownloadSPK)

	sub, _ := fs.Sub(staticFS, "static")
	fileServer := http.FileServer(http.FS(sub))
	s.mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/fonts/") || strings.HasSuffix(r.URL.Path, ".woff2") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		fileServer.ServeHTTP(w, r)
	}))
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":      "ok",
		"app":         "Active SQL Backup",
		"version":     s.version,
		"backup_root": s.manager.EffectiveBackupRoot(),
		"time":        time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	servers, _ := s.store.ListServers()
	dbs, _ := s.store.ListDatabases("")
	tasks, _ := s.store.ListTasks()
	backups, _ := s.store.ListBackupRecords("", "", false)
	jobs, _ := s.store.ListJobs(100)

	var totalStored, totalSource int64
	versionBreakdown := map[string]int{}
	dbSet := map[string]bool{}
	for _, d := range dbs {
		if !d.IsSystem {
			dbSet[d.ServerID+"::"+d.Name] = true
		}
	}
	for _, srv := range servers {
		if srv.SQLVersionName != "" {
			versionBreakdown[srv.SQLVersionName]++
		}
	}
	for _, b := range backups {
		totalStored += b.StoredSizeBytes
		totalSource += b.SourceSizeBytes
	}

	activeJobs := 0
	var activeJob *db.Job
	for i := range jobs {
		if jobs[i].Status == "running" {
			activeJobs++
			if activeJob == nil {
				jc := jobs[i]
				activeJob = &jc
			}
		}
	}
	recentJobs := jobs
	if len(recentJobs) > 12 {
		recentJobs = recentJobs[:12]
	}

	// Disk space on backup root via Statfs
	root := s.manager.EffectiveBackupRoot()
	var diskTotal, diskFree uint64
	var stat syscall.Statfs_t
	if err := syscall.Statfs(root, &stat); err == nil {
		diskTotal = stat.Blocks * uint64(stat.Bsize)
		diskFree = stat.Bavail * uint64(stat.Bsize)
	}

	// 7-day job outcome summary
	type dayStat struct {
		Date    string `json:"date"`
		Success int    `json:"success"`
		Failed  int    `json:"failed"`
	}
	dayMap := map[string]*dayStat{}
	now := time.Now().UTC()
	var daily []dayStat
	for i := 6; i >= 0; i-- {
		k := now.AddDate(0, 0, -i).Format("2006-01-02")
		ds := dayStat{Date: k}
		daily = append(daily, ds)
	}
	for i := range daily {
		dayMap[daily[i].Date] = &daily[i]
	}
	allJobs, _ := s.store.ListJobs(500)
	for _, j := range allJobs {
		if len(j.StartedAt) >= 10 {
			if ds, ok := dayMap[j.StartedAt[:10]]; ok {
				if j.Status == "completed" || j.Status == "warning" {
					ds.Success++
				} else if j.Status == "failed" {
					ds.Failed++
				}
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"version":            s.version,
		"backup_root":        root,
		"servers_count":      len(servers),
		"databases_count":    len(dbSet),
		"tasks_count":        len(tasks),
		"restore_points":     len(backups),
		"active_jobs":        activeJobs,
		"active_job":         activeJob,
		"stored_bytes":       totalStored,
		"source_bytes":       totalSource,
		"disk_total_bytes":   diskTotal,
		"disk_free_bytes":    diskFree,
		"version_breakdown":  versionBreakdown,
		"recent_jobs":        recentJobs,
		"daily_stats":        daily,
		"servers":            servers,
		"demo_available":     true,
	})
}

type serverPayload struct {
	ServerID       string `json:"server_id"`
	Name           string `json:"name"`
	ConnectionMode string `json:"connection_mode"`
	Host           string `json:"host"`
	SQLPort        int    `json:"sql_port"`
	SQLInstance    string `json:"sql_instance"`
	SQLAuthType    string `json:"sql_auth_type"`
	SQLUser        string `json:"sql_user"`
	SQLPassword    string `json:"sql_password"`
	TrustCert      bool   `json:"trust_cert"`
	TransferMethod string `json:"transfer_method"`
	SMBHost        string `json:"smb_host"`
	SMBPort        int    `json:"smb_port"`
	SMBShare       string `json:"smb_share"`
	SMBUser        string `json:"smb_user"`
	SMBPassword    string `json:"smb_password"`
	SMBDomain      string `json:"smb_domain"`
	UNCPath        string `json:"unc_path"`
	StagingPath    string `json:"staging_path"`
	ESXiHost       string `json:"esxi_host"`
	ESXiUser       string `json:"esxi_user"`
	ESXiPassword   string `json:"esxi_password"`
	ESXiInsecure   bool   `json:"esxi_insecure"`
	VMMoRef        string `json:"vm_moref"`
	VMName         string `json:"vm_name"`
	GuestUser      string `json:"guest_user"`
	GuestPassword  string `json:"guest_password"`
	SQLMajorVer    int    `json:"sql_major_version"`
	SQLEdition     string `json:"sql_edition"`
}

func (s *Server) handleESXiDiscoverVMs(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ESXiHost     string `json:"esxi_host"`
		ESXiUser     string `json:"esxi_user"`
		ESXiPassword string `json:"esxi_password"`
		ESXiInsecure bool   `json:"esxi_insecure"`
		ServerID     string `json:"server_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request JSON")
		return
	}
	if req.ESXiPassword == "" && req.ServerID != "" {
		if existing, err := s.store.GetServer(req.ServerID); err == nil {
			req.ESXiPassword, _ = s.vault.DecryptSecret(existing.ESXiPasswordEnc)
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	vms, err := connector.ListESXiVMs(ctx, req.ESXiHost, req.ESXiUser, req.ESXiPassword, req.ESXiInsecure)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"vms": vms})
}

func (s *Server) payloadToServer(p serverPayload, existing *db.Server) (*db.Server, connector.ServerSecrets, error) {
	srv := &db.Server{}
	if existing != nil {
		*srv = *existing
	}
	srv.ConnectionMode = p.ConnectionMode
	if srv.ConnectionMode == "" {
		srv.ConnectionMode = "direct_network"
	}
	srv.Host = strings.TrimSpace(p.Host)
	srv.SQLPort = p.SQLPort
	if srv.SQLPort <= 0 {
		srv.SQLPort = 1433
	}
	srv.SQLInstance = strings.TrimSpace(p.SQLInstance)
	srv.SQLAuthType = p.SQLAuthType
	if srv.SQLAuthType == "" {
		srv.SQLAuthType = "sql"
	}
	srv.SQLUser = strings.TrimSpace(p.SQLUser)
	srv.TrustCert = p.TrustCert
	srv.TransferMethod = p.TransferMethod
	if srv.TransferMethod == "" {
		if srv.ConnectionMode == "esxi_guest" {
			srv.TransferMethod = "esxi_tools"
		} else {
			srv.TransferMethod = "smb_pull"
		}
	}
	srv.ESXiHost = strings.TrimSpace(p.ESXiHost)
	srv.ESXiUser = strings.TrimSpace(p.ESXiUser)
	srv.ESXiInsecure = p.ESXiInsecure
	srv.VMMoRef = strings.TrimSpace(p.VMMoRef)
	srv.VMName = strings.TrimSpace(p.VMName)

	srv.Name = strings.TrimSpace(p.Name)
	if srv.Name == "" {
		if srv.ConnectionMode == "esxi_guest" {
			if srv.VMName != "" {
				srv.Name = srv.VMName
			} else if srv.ESXiHost != "" {
				srv.Name = srv.ESXiHost
			} else {
				srv.Name = "SQL-VM"
			}
		} else {
			if srv.Host != "" {
				if srv.SQLInstance != "" {
					srv.Name = srv.Host + `\` + srv.SQLInstance
				} else {
					srv.Name = srv.Host
				}
			} else {
				srv.Name = "SQL-Server"
			}
		}
	}
	srv.SMBHost = strings.TrimSpace(p.SMBHost)
	srv.SMBPort = p.SMBPort
	if srv.SMBPort <= 0 {
		srv.SMBPort = 445
	}
	srv.SMBShare = strings.TrimSpace(p.SMBShare)
	srv.SMBUser = strings.TrimSpace(p.SMBUser)
	srv.SMBDomain = strings.TrimSpace(p.SMBDomain)
	srv.UNCPath = strings.TrimSpace(p.UNCPath)
	srv.StagingPath = strings.TrimSpace(p.StagingPath)
	srv.GuestUser = strings.TrimSpace(p.GuestUser)
	if p.SQLMajorVer > 0 {
		srv.SQLMajorVersion = p.SQLMajorVer
	}
	if p.SQLEdition != "" {
		srv.SQLEdition = p.SQLEdition
	}

	var secrets connector.ServerSecrets
	var err error
	if p.SQLPassword != "" {
		srv.SQLPasswordEnc, err = s.vault.EncryptSecret(p.SQLPassword)
		if err != nil {
			return nil, secrets, err
		}
		secrets.SQLPassword = p.SQLPassword
	} else if existing != nil {
		secrets.SQLPassword, _ = s.vault.DecryptSecret(existing.SQLPasswordEnc)
	}
	if p.SMBPassword != "" {
		srv.SMBPasswordEnc, err = s.vault.EncryptSecret(p.SMBPassword)
		if err != nil {
			return nil, secrets, err
		}
		secrets.SMBPassword = p.SMBPassword
	} else if existing != nil {
		secrets.SMBPassword, _ = s.vault.DecryptSecret(existing.SMBPasswordEnc)
	}
	if p.ESXiPassword != "" {
		srv.ESXiPasswordEnc, err = s.vault.EncryptSecret(p.ESXiPassword)
		if err != nil {
			return nil, secrets, err
		}
		secrets.ESXiPassword = p.ESXiPassword
	} else if existing != nil {
		secrets.ESXiPassword, _ = s.vault.DecryptSecret(existing.ESXiPasswordEnc)
	}
	if p.GuestPassword != "" {
		srv.GuestPassEnc, err = s.vault.EncryptSecret(p.GuestPassword)
		if err != nil {
			return nil, secrets, err
		}
		secrets.GuestPassword = p.GuestPassword
	} else if existing != nil {
		secrets.GuestPassword, _ = s.vault.DecryptSecret(existing.GuestPassEnc)
	}
	return srv, secrets, nil
}

func (s *Server) handleTestServer(w http.ResponseWriter, r *http.Request) {
	var p serverPayload
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}
	var existing *db.Server
	if strings.TrimSpace(p.ServerID) != "" {
		existing, _ = s.store.GetServer(strings.TrimSpace(p.ServerID))
	}
	srv, secrets, err := s.payloadToServer(p, existing)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	disc, err := s.manager.TestConnection(ctx, srv, secrets)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, disc)
}

func (s *Server) handleListServers(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListServers()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if list == nil {
		list = []db.Server{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": list})
}

func (s *Server) handleCreateServer(w http.ResponseWriter, r *http.Request) {
	var p serverPayload
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}
	srv, _, err := s.payloadToServer(p, nil)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.CreateServer(srv); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	disc, syncErr := s.manager.SyncServer(ctx, srv)
	srv, _ = s.store.GetServer(srv.ID)
	if strings.TrimSpace(p.Name) == "" && disc != nil && disc.MachineName != "" && srv != nil {
		if srv.ConnectionMode == "direct_network" && srv.Host != "" {
			srv.Name = fmt.Sprintf("%s (%s)", disc.MachineName, srv.Host)
		} else if srv.ConnectionMode == "esxi_guest" && srv.VMName == "" {
			srv.Name = disc.MachineName
		}
		_ = s.store.UpdateServer(srv)
	}
	resp := map[string]any{"server": srv}
	if disc != nil {
		resp["discovery"] = disc
	}
	if syncErr != nil {
		resp["sync_warning"] = syncErr.Error()
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) handleUpdateServer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	existing, err := s.store.GetServer(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "Server not found")
		return
	}
	var p serverPayload
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}
	srv, _, err := s.payloadToServer(p, existing)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.UpdateServer(srv); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"server": srv})
}

func (s *Server) handleDeleteServer(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteServer(r.PathValue("id")); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSyncServer(w http.ResponseWriter, r *http.Request) {
	srv, err := s.store.GetServer(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "Server not found")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	disc, err := s.manager.SyncServer(ctx, srv)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	srv, _ = s.store.GetServer(srv.ID)
	writeJSON(w, http.StatusOK, map[string]any{"server": srv, "discovery": disc})
}

func (s *Server) handleListDatabases(w http.ResponseWriter, r *http.Request) {
	dbs, err := s.store.ListDatabases(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if dbs == nil {
		dbs = []db.DatabaseInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"databases": dbs})
}

// handleDemoSeed explicitly seeds the optional Lab Simulator environment (ESXi 8 + SQL 2016/2022/2025 VMs).
func (s *Server) handleDemoSeed(w http.ResponseWriter, r *http.Request) {
	existing, _ := s.store.ListServers()
	for _, srv := range existing {
		if srv.ConnectionMode == "demo_lab" {
			writeJSON(w, http.StatusOK, map[string]any{"message": "Demo lab already loaded", "servers": existing})
			return
		}
	}

	demoServers := []db.Server{
		{
			Name:            "WIN-SQL2025-ERP",
			ConnectionMode:  "demo_lab",
			Host:            "10.10.20.25",
			SQLPort:         1433,
			SQLAuthType:     "sql",
			SQLUser:         "sa",
			TransferMethod:  "esxi_tools",
			ESXiHost:        "esxi-01.lab.local",
			ESXiUser:        "root",
			VMMoRef:         "vm-2025",
			VMName:          "WIN2025-SQL2025-ERP",
			GuestUser:       `CORP\sqlbackup`,
			SQLVersionName:  "SQL Server 2025",
			SQLMajorVersion: 17,
			SQLBuild:        "17.0.5035.5",
			SQLEdition:      "Enterprise Edition (64-bit)",
			DefaultDataPath: `D:\SQLData`,
			DefaultLogPath:  `E:\SQLLogs`,
			DefaultBkpPath:  `F:\SQLBackups`,
			Status:          "online",
		},
		{
			Name:            "WIN-SQL2022-HR",
			ConnectionMode:  "demo_lab",
			Host:            "10.10.20.22",
			SQLPort:         1433,
			SQLAuthType:     "windows",
			SQLUser:         `CORP\sqlbackup`,
			TransferMethod:  "smb_pull",
			SMBHost:         "10.10.20.22",
			SMBShare:        "SQLStage$",
			SQLVersionName:  "SQL Server 2022",
			SQLMajorVersion: 16,
			SQLBuild:        "16.0.4150.1",
			SQLEdition:      "Standard Edition (64-bit)",
			DefaultDataPath: `D:\SQL2022\Data`,
			DefaultLogPath:  `E:\SQL2022\Logs`,
			DefaultBkpPath:  `F:\SQL2022\Backups`,
			Status:          "online",
		},
		{
			Name:            "WIN-SQL2016-CRM",
			ConnectionMode:  "demo_lab",
			Host:            "10.10.20.16",
			SQLPort:         1433,
			SQLInstance:     "SQLEXPRESS",
			SQLAuthType:     "sql",
			SQLUser:         "backup_svc",
			TransferMethod:  "esxi_tools",
			ESXiHost:        "esxi-01.lab.local",
			ESXiUser:        "root",
			VMMoRef:         "vm-2016",
			VMName:          "WIN2016-SQL2016-CRM",
			GuestUser:       "Administrator",
			SQLVersionName:  "SQL Server 2016",
			SQLMajorVersion: 13,
			SQLBuild:        "13.0.6300.2",
			SQLEdition:      "Express Edition (64-bit)",
			DefaultDataPath: `C:\SQL2016\DATA`,
			DefaultLogPath:  `C:\SQL2016\LOG`,
			DefaultBkpPath:  `C:\SQL2016\Backup`,
			Status:          "online",
		},
	}

	ctx := r.Context()
	for i := range demoServers {
		if err := s.store.CreateServer(&demoServers[i]); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		_, _ = s.manager.SyncServer(ctx, &demoServers[i])
	}

	all, _ := s.store.ListServers()
	writeJSON(w, http.StatusCreated, map[string]any{"servers": all})
}

// ---------- Tasks ----------

type taskPayload struct {
	Name                 string            `json:"name"`
	ServerID             string            `json:"server_id"`
	DatabaseSelection    string            `json:"database_selection"`
	SelectedDatabases    []string          `json:"selected_databases"`
	Enabled              bool              `json:"enabled"`
	FullSchedule         db.ScheduleConfig `json:"full_schedule"`
	DiffEnabled          bool              `json:"diff_enabled"`
	DiffSchedule         db.ScheduleConfig `json:"diff_schedule"`
	LogEnabled           bool              `json:"log_enabled"`
	LogSchedule          db.ScheduleConfig `json:"log_schedule"`
	Checksum             bool              `json:"checksum"`
	VerifyOnly           bool              `json:"verify_only"`
	CopyOnly             bool              `json:"copy_only"`
	CompressionMode      string            `json:"compression_mode"`
	EncryptionEnabled    bool              `json:"encryption_enabled"`
	EncryptionPassphrase string            `json:"encryption_passphrase"`
	SourceTaskID         string            `json:"source_task_id,omitempty"`
	RetentionMode        string            `json:"retention_mode"`
	RetentionChains      int               `json:"retention_chains"`
	RetentionDaily       int               `json:"retention_daily"`
	RetentionWeekly      int               `json:"retention_weekly"`
	RetentionMonthly     int               `json:"retention_monthly"`
	NotifyOnFailure      bool              `json:"notify_on_failure"`
	NotifyOnSuccess      bool              `json:"notify_on_success"`
}

func (s *Server) payloadToTask(p taskPayload, existing *db.BackupTask) (*db.BackupTask, error) {
	t := &db.BackupTask{}
	if existing != nil {
		*t = *existing
	}
	t.Name = strings.TrimSpace(p.Name)
	if t.Name == "" || p.ServerID == "" {
		return nil, fmt.Errorf("task name and server_id are required")
	}
	t.ServerID = p.ServerID
	t.DatabaseSelection = p.DatabaseSelection
	if t.DatabaseSelection == "" {
		t.DatabaseSelection = "selected"
	}
	t.SelectedDatabases = p.SelectedDatabases
	if t.DatabaseSelection == "selected" && len(t.SelectedDatabases) == 0 {
		return nil, fmt.Errorf("يرجى اختيار قاعدة بيانات واحدة على الأقل / Select at least one database")
	}
	t.Enabled = p.Enabled
	t.FullSchedule = p.FullSchedule
	if t.FullSchedule.Mode == "" {
		t.FullSchedule = db.ScheduleConfig{Mode: "daily", Time: "02:00"}
	}
	if strings.EqualFold(t.FullSchedule.Mode, "weekly") && len(t.FullSchedule.Days) == 0 {
		t.FullSchedule.Days = []int{5}
	}
	t.DiffEnabled = p.DiffEnabled
	t.DiffSchedule = p.DiffSchedule
	if t.DiffEnabled && t.DiffSchedule.Mode == "" {
		t.DiffSchedule = db.ScheduleConfig{Mode: "interval_hours", IntervalMinutes: 360}
	}
	t.LogEnabled = p.LogEnabled
	t.LogSchedule = p.LogSchedule
	if t.LogEnabled && t.LogSchedule.Mode == "" {
		t.LogSchedule = db.ScheduleConfig{Mode: "interval_minutes", IntervalMinutes: 30}
	}
	if allSimple, _ := s.inspectTaskRecoveryModels(t); allSimple {
		t.LogEnabled = false
	}
	t.Checksum = p.Checksum
	t.VerifyOnly = p.VerifyOnly
	t.CopyOnly = p.CopyOnly
	if t.DiffEnabled || t.LogEnabled {
		t.CopyOnly = false
	}
	if strings.EqualFold(t.FullSchedule.Mode, "manual") && !t.DiffEnabled && !t.LogEnabled {
		t.Enabled = false
	}
	t.CompressionMode = p.CompressionMode
	if t.CompressionMode == "" {
		t.CompressionMode = "auto_smart"
	}
	t.EncryptionEnabled = p.EncryptionEnabled
	if p.EncryptionPassphrase != "" {
		enc, err := s.vault.EncryptSecret(p.EncryptionPassphrase)
		if err != nil {
			return nil, err
		}
		t.EncryptionPassphraseEnc = enc
	} else if existing == nil && t.EncryptionEnabled && strings.TrimSpace(p.SourceTaskID) != "" {
		if src, err := s.store.GetTask(strings.TrimSpace(p.SourceTaskID)); err == nil && src != nil && src.EncryptionPassphraseEnc != "" {
			t.EncryptionPassphraseEnc = src.EncryptionPassphraseEnc
		}
	}
	if t.EncryptionEnabled && t.EncryptionPassphraseEnc == "" {
		return nil, fmt.Errorf("encryption passphrase is required when encryption is enabled")
	}
	t.RetentionMode = p.RetentionMode
	if t.RetentionMode == "" {
		t.RetentionMode = "chains"
	}
	t.RetentionChains = p.RetentionChains
	if t.RetentionChains <= 0 {
		t.RetentionChains = 7
	}
	t.RetentionDaily = p.RetentionDaily
	t.RetentionWeekly = p.RetentionWeekly
	t.RetentionMonthly = p.RetentionMonthly
	t.NotifyOnFailure = p.NotifyOnFailure
	t.NotifyOnSuccess = p.NotifyOnSuccess
	return t, nil
}

func (s *Server) inspectTaskRecoveryModels(t *db.BackupTask) (allSimple bool, simpleDBs []string) {
	dbs, err := s.store.ListDatabases(t.ServerID)
	if err != nil || len(dbs) == 0 {
		return false, nil
	}
	byName := make(map[string]db.DatabaseInfo, len(dbs))
	var matched []db.DatabaseInfo
	for _, d := range dbs {
		byName[strings.ToLower(d.Name)] = d
		if t.DatabaseSelection == "all_user" && !d.IsSystem && strings.EqualFold(d.StateDesc, "ONLINE") {
			matched = append(matched, d)
		}
	}
	if t.DatabaseSelection != "all_user" {
		for _, name := range t.SelectedDatabases {
			if d, ok := byName[strings.ToLower(name)]; ok {
				matched = append(matched, d)
			}
		}
	}
	if len(matched) == 0 {
		return false, nil
	}
	for _, d := range matched {
		if strings.EqualFold(d.RecoveryModel, "SIMPLE") {
			simpleDBs = append(simpleDBs, d.Name)
		}
	}
	return len(simpleDBs) == len(matched), simpleDBs
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListTasks()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	type taskView struct {
		db.BackupTask
		CanRunLog  bool     `json:"can_run_log"`
		CanRunDiff bool     `json:"can_run_diff"`
		ManualOnly bool     `json:"manual_only"`
		SimpleDBs  []string `json:"simple_dbs,omitempty"`
	}
	out := make([]taskView, 0, len(list))
	for i := range list {
		tk := list[i]
		allSimple, simpleDBs := s.inspectTaskRecoveryModels(&tk)
		out = append(out, taskView{
			BackupTask: tk,
			CanRunLog:  !allSimple,
			CanRunDiff: !tk.CopyOnly,
			ManualOnly: strings.EqualFold(tk.FullSchedule.Mode, "manual") && !tk.DiffEnabled && !tk.LogEnabled,
			SimpleDBs:  simpleDBs,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": out})
}

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	var p taskPayload
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}
	t, err := s.payloadToTask(p, nil)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.CreateTask(t); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	t, _ = s.store.GetTask(t.ID)
	writeJSON(w, http.StatusCreated, map[string]any{"task": t})
}

func (s *Server) handleUpdateTask(w http.ResponseWriter, r *http.Request) {
	existing, err := s.store.GetTask(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "Task not found")
		return
	}
	var p taskPayload
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}
	t, err := s.payloadToTask(p, existing)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.UpdateTask(t); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	t, _ = s.store.GetTask(t.ID)
	writeJSON(w, http.StatusOK, map[string]any{"task": t})
}

func (s *Server) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteTask(r.PathValue("id")); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

var cloneSuffixRe = regexp.MustCompile(`(?i)(?:\s*\(copy(?:\s+\d+)?\)|\s*-\s*نسخة(?:\s+\d+)?)$`)

func nextCloneTaskName(baseName string, existing []db.BackupTask) string {
	stem := strings.TrimSpace(cloneSuffixRe.ReplaceAllString(strings.TrimSpace(baseName), ""))
	if stem == "" {
		stem = strings.TrimSpace(baseName)
	}
	used := make(map[string]bool, len(existing))
	for _, tk := range existing {
		used[strings.ToLower(strings.TrimSpace(tk.Name))] = true
	}
	candidate := stem + " (Copy)"
	if !used[strings.ToLower(candidate)] {
		return candidate
	}
	for i := 2; ; i++ {
		candidate = fmt.Sprintf("%s (Copy %d)", stem, i)
		if !used[strings.ToLower(candidate)] {
			return candidate
		}
	}
}

func (s *Server) handleCloneTask(w http.ResponseWriter, r *http.Request) {
	src, err := s.store.GetTask(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "Task not found")
		return
	}
	var req struct {
		Name    string `json:"name"`
		Enabled *bool  `json:"enabled"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "Invalid JSON")
			return
		}
	}
	cloneName := strings.TrimSpace(req.Name)
	if cloneName == "" {
		all, _ := s.store.ListTasks()
		cloneName = nextCloneTaskName(src.Name, all)
	}
	enabled := src.Enabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	var selDBs []string
	if len(src.SelectedDatabases) > 0 {
		selDBs = append([]string(nil), src.SelectedDatabases...)
	}
	fullSched := src.FullSchedule
	if len(src.FullSchedule.Days) > 0 {
		fullSched.Days = append([]int(nil), src.FullSchedule.Days...)
	}
	p := taskPayload{
		Name:              cloneName,
		ServerID:          src.ServerID,
		DatabaseSelection: src.DatabaseSelection,
		SelectedDatabases: selDBs,
		Enabled:           enabled,
		FullSchedule:      fullSched,
		DiffEnabled:       src.DiffEnabled,
		DiffSchedule:      src.DiffSchedule,
		LogEnabled:        src.LogEnabled,
		LogSchedule:       src.LogSchedule,
		Checksum:          src.Checksum,
		VerifyOnly:        src.VerifyOnly,
		CopyOnly:          src.CopyOnly,
		CompressionMode:   src.CompressionMode,
		EncryptionEnabled: src.EncryptionEnabled,
		SourceTaskID:      src.ID,
		RetentionMode:     src.RetentionMode,
		RetentionChains:   src.RetentionChains,
		RetentionDaily:    src.RetentionDaily,
		RetentionWeekly:   src.RetentionWeekly,
		RetentionMonthly:  src.RetentionMonthly,
		NotifyOnFailure:   src.NotifyOnFailure,
		NotifyOnSuccess:   src.NotifyOnSuccess,
	}
	cloned, err := s.payloadToTask(p, nil)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.CreateTask(cloned); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cloned, _ = s.store.GetTask(cloned.ID)
	writeJSON(w, http.StatusCreated, map[string]any{"task": cloned})
}

func (s *Server) handleRunTask(w http.ResponseWriter, r *http.Request) {
	t, err := s.store.GetTask(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "Task not found")
		return
	}
	var req struct {
		BackupType string `json:"backup_type"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	job, err := s.manager.TriggerTaskBackup(t, req.BackupType)
	if err != nil {
		if errors.Is(err, backup.ErrTaskAlreadyRunning) && job != nil {
			writeJSON(w, http.StatusOK, map[string]any{"job": job, "already_running": true})
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
}

// ---------- Recovery ----------

func (s *Server) handleRecoveryDatabases(w http.ResponseWriter, r *http.Request) {
	recs, err := s.store.ListBackupRecords("", "", false)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	type dbEntry struct {
		ServerID       string `json:"server_id"`
		ServerName     string `json:"server_name"`
		DatabaseName   string `json:"database_name"`
		SQLVersionName string `json:"sql_version_name"`
		SQLMajor       int    `json:"sql_major_version"`
		Count          int    `json:"restore_points"`
		LatestAt       string `json:"latest_at"`
		OldestAt       string `json:"oldest_at"`
		TotalBytes     int64  `json:"total_bytes"`
		HasEncrypted   bool   `json:"has_encrypted"`
	}
	idx := map[string]*dbEntry{}
	var order []string
	for _, b := range recs {
		k := b.ServerID + "::" + b.DatabaseName
		e, ok := idx[k]
		if !ok {
			e = &dbEntry{
				ServerID:       b.ServerID,
				ServerName:     b.ServerName,
				DatabaseName:   b.DatabaseName,
				SQLVersionName: b.SQLVersionName,
				SQLMajor:       b.SQLMajorVersion,
				LatestAt:       b.CompletedAt,
				OldestAt:       b.CompletedAt,
			}
			idx[k] = e
			order = append(order, k)
		}
		e.Count++
		e.TotalBytes += b.StoredSizeBytes
		if b.Encrypted {
			e.HasEncrypted = true
		}
		if b.CompletedAt > e.LatestAt {
			e.LatestAt = b.CompletedAt
		}
		if b.CompletedAt < e.OldestAt {
			e.OldestAt = b.CompletedAt
		}
	}
	out := make([]dbEntry, 0, len(order))
	for _, k := range order {
		out = append(out, *idx[k])
	}
	writeJSON(w, http.StatusOK, map[string]any{"databases": out})
}

func (s *Server) handleRecoveryTimeline(w http.ResponseWriter, r *http.Request) {
	serverID := r.URL.Query().Get("server_id")
	dbName := r.URL.Query().Get("database")
	if serverID == "" || dbName == "" {
		writeError(w, http.StatusBadRequest, "server_id and database are required")
		return
	}
	recs, err := s.store.ListBackupRecords(serverID, dbName, false)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if recs == nil {
		recs = []db.BackupRecord{}
	}
	var minTime, maxTime string
	for _, b := range recs {
		if minTime == "" || b.CompletedAt < minTime {
			minTime = b.CompletedAt
		}
		if maxTime == "" || b.CompletedAt > maxTime {
			maxTime = b.CompletedAt
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"server_id": serverID,
		"database":  dbName,
		"min_time":  minTime,
		"max_time":  maxTime,
		"records":   recs,
	})
}

func (s *Server) handleRecoveryPlan(w http.ResponseWriter, r *http.Request) {
	var p backup.RestoreParams
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}
	plan, err := s.manager.BuildRestorePlan(p)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) handleRecoveryRestore(w http.ResponseWriter, r *http.Request) {
	var p backup.RestoreParams
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}
	job, err := s.manager.StartRestore(p)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
}

func (s *Server) handleBackupDownload(w http.ResponseWriter, r *http.Request) {
	rec, err := s.store.GetBackupRecord(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "Backup record not found")
		return
	}
	f, err := os.Open(rec.FilePath)
	if err != nil {
		writeError(w, http.StatusNotFound, "Backup file missing on disk")
		return
	}
	defer f.Close()

	decrypt := r.URL.Query().Get("decrypt") == "true" || r.URL.Query().Get("decrypt") == "1"
	if decrypt && (rec.Encrypted || rec.CompressionAlgo == "GZIP") {
		pass := s.manager.ResolvePassphraseForRecord(rec, r.Header.Get("X-Backup-Passphrase"))
		cleanName := strings.TrimSuffix(strings.TrimSuffix(rec.FileName, ".enc"), ".gz")
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filepath.Base(cleanName)))
		_, err := crypto.StreamExtract(w, f, rec.Encrypted, rec.CompressionAlgo == "GZIP", pass)
		if err != nil {
			// Headers already committed; log silently
			_ = err
		}
		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filepath.Base(rec.FileName)))
	if rec.StoredSizeBytes > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(rec.StoredSizeBytes, 10))
	}
	_, _ = io.Copy(w, f)
}

func (s *Server) handleBackupPin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Pinned bool `json:"pinned"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if err := s.store.SetBackupPinned(r.PathValue("id"), req.Pinned); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pinned": req.Pinned})
}

// ---------- Jobs ----------

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if l := r.URL.Query().Get("limit"); l != "" {
		if parsed, err := strconv.Atoi(l); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	list, err := s.store.ListJobs(limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if list == nil {
		list = []db.Job{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": list})
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	j, err := s.store.GetJob(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "Job not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": j})
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.manager.CancelJob(id); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (s *Server) handleClearJobs(w http.ResponseWriter, r *http.Request) {
	deleted, err := s.store.ClearFinishedJobs()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": deleted})
}

// ---------- Settings ----------

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	lang := "ar"
	_, _ = s.store.GetSetting("language", &lang)

	var smtpCfg notify.SMTPConfig
	_, _ = s.store.GetSetting("smtp_config", &smtpCfg)
	smtpCfg.HasPassword = smtpCfg.PasswordEnc != ""
	smtpCfg.PasswordEnc = ""
	smtpCfg.Password = ""

	var tgCfg notify.TelegramConfig
	_, _ = s.store.GetSetting("telegram_config", &tgCfg)
	tgCfg.HasToken = tgCfg.BotTokenEnc != ""
	tgCfg.BotTokenEnc = ""
	tgCfg.BotToken = ""

	var whCfg notify.WebhookConfig
	_, _ = s.store.GetSetting("webhook_config", &whCfg)

	ghRepo := updater.DefaultRepo
	if ok, _ := s.store.GetSetting("github_repo", &ghRepo); !ok || strings.TrimSpace(ghRepo) == "" {
		ghRepo = updater.DefaultRepo
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"backup_root_dir": s.manager.EffectiveBackupRoot(),
		"language":        lang,
		"github_repo":     ghRepo,
		"smtp_config":     smtpCfg,
		"telegram_config": tgCfg,
		"webhook_config":  whCfg,
	})
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BackupRootDir  string                 `json:"backup_root_dir"`
		Language       string                 `json:"language"`
		GitHubRepo     string                 `json:"github_repo"`
		SMTPConfig     *notify.SMTPConfig     `json:"smtp_config"`
		TelegramConfig *notify.TelegramConfig `json:"telegram_config"`
		WebhookConfig  *notify.WebhookConfig  `json:"webhook_config"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}
	if strings.TrimSpace(req.BackupRootDir) != "" {
		if err := os.MkdirAll(req.BackupRootDir, 0o750); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("Cannot create backup directory: %v", err))
			return
		}
		_ = s.store.SetSetting("backup_root_dir", strings.TrimSpace(req.BackupRootDir))
	}
	if req.Language == "ar" || req.Language == "en" {
		_ = s.store.SetSetting("language", req.Language)
	}
	if strings.TrimSpace(req.GitHubRepo) != "" {
		cleanRepo, err := updater.ValidateRepo(req.GitHubRepo)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		_ = s.store.SetSetting("github_repo", cleanRepo)
	}
	if req.SMTPConfig != nil {
		var prev notify.SMTPConfig
		_, _ = s.store.GetSetting("smtp_config", &prev)
		if req.SMTPConfig.Password != "" {
			req.SMTPConfig.PasswordEnc, _ = s.vault.EncryptSecret(req.SMTPConfig.Password)
		} else {
			req.SMTPConfig.PasswordEnc = prev.PasswordEnc
		}
		req.SMTPConfig.Password = ""
		_ = s.store.SetSetting("smtp_config", req.SMTPConfig)
	}
	if req.TelegramConfig != nil {
		var prev notify.TelegramConfig
		_, _ = s.store.GetSetting("telegram_config", &prev)
		if req.TelegramConfig.BotToken != "" {
			req.TelegramConfig.BotTokenEnc, _ = s.vault.EncryptSecret(req.TelegramConfig.BotToken)
		} else {
			req.TelegramConfig.BotTokenEnc = prev.BotTokenEnc
		}
		req.TelegramConfig.BotToken = ""
		_ = s.store.SetSetting("telegram_config", req.TelegramConfig)
	}
	if req.WebhookConfig != nil {
		_ = s.store.SetSetting("webhook_config", req.WebhookConfig)
	}
	s.handleGetSettings(w, r)
}

func (s *Server) handleTestNotification(w http.ResponseWriter, r *http.Request) {
	errs := s.notifier.Send(notify.Event{
		Title:    "Test Notification / رسالة اختبار",
		Status:   "test",
		Server:   "Synology NAS",
		Database: "ALL",
		Message:  "Active SQL Backup notification channel is working properly.",
	})
	if len(errs) > 0 {
		msgs := make([]string, len(errs))
		for i, e := range errs {
			msgs[i] = e.Error()
		}
		writeError(w, http.StatusBadGateway, strings.Join(msgs, "; "))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------- GitHub Self-Update ----------

func (s *Server) effectiveGitHubRepo() string {
	var repo string
	if ok, _ := s.store.GetSetting("github_repo", &repo); ok && strings.TrimSpace(repo) != "" {
		if clean, err := updater.ValidateRepo(repo); err == nil {
			return clean
		}
	}
	return updater.DefaultRepo
}

func (s *Server) handleUpdateStatus(w http.ResponseWriter, r *http.Request) {
	arch := updater.CurrentArchKey()
	repo := s.effectiveGitHubRepo()
	if s.updater != nil && r.URL.Query().Get("auto") == "1" {
		s.updater.TriggerBackgroundCheck(repo, 30*time.Minute)
	}
	resp := map[string]any{
		"current_version":         s.version,
		"arch":                    arch,
		"github_repo":             repo,
		"package_source_url":      updater.PackageSourceURL(repo, arch),
		"package_source_x86_url":  updater.PackageSourceURL(repo, "x86_64"),
		"package_source_arm_url":  updater.PackageSourceURL(repo, "aarch64"),
		"package_source_site_url": updater.PackageSourceSiteURL(repo),
		"auto_check_enabled":      true,
	}
	if s.updater != nil {
		resp["last_check"] = s.updater.LastCheck()
		resp["apply"] = s.updater.Status()
		resp["staged_spk_ready"] = s.updater.LatestSPKPath() != ""
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if s.updater == nil {
		writeError(w, http.StatusServiceUnavailable, "Updater is not configured")
		return
	}
	var req struct {
		GitHubRepo string `json:"github_repo"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	repo := s.effectiveGitHubRepo()
	if strings.TrimSpace(req.GitHubRepo) != "" {
		clean, err := updater.ValidateRepo(req.GitHubRepo)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		repo = clean
		_ = s.store.SetSetting("github_repo", clean)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	res, err := s.updater.CheckLatest(ctx, repo)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleUpdateApply(w http.ResponseWriter, r *http.Request) {
	if s.updater == nil {
		writeError(w, http.StatusServiceUnavailable, "Updater is not configured")
		return
	}
	var req struct {
		GitHubRepo string `json:"github_repo"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	repo := s.effectiveGitHubRepo()
	if strings.TrimSpace(req.GitHubRepo) != "" {
		clean, err := updater.ValidateRepo(req.GitHubRepo)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		repo = clean
		_ = s.store.SetSetting("github_repo", clean)
	}
	if err := s.updater.StartApply(repo); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"apply": s.updater.Status()})
}

func (s *Server) handleUpdateDownloadSPK(w http.ResponseWriter, r *http.Request) {
	if s.updater == nil {
		writeError(w, http.StatusServiceUnavailable, "Updater is not configured")
		return
	}
	spkPath := s.updater.LatestSPKPath()
	if spkPath == "" {
		writeError(w, http.StatusNotFound, "No downloaded SPK package available yet")
		return
	}
	f, err := os.Open(spkPath)
	if err != nil {
		writeError(w, http.StatusNotFound, "Downloaded SPK file missing on disk")
		return
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil {
		w.Header().Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filepath.Base(spkPath)))
	_, _ = io.Copy(w, f)
}

