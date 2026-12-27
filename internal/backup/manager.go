package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"synosqlbackup/internal/connector"
	"synosqlbackup/internal/crypto"
	"synosqlbackup/internal/db"
	"synosqlbackup/internal/notify"
	"synosqlbackup/internal/sqlengine"
)

// Manager orchestrates backup jobs, per-DB locking, LSN chain tracking, retention pruning,
// notifications, and Point-in-Time / Cross-Server restores.
type Manager struct {
	store      *db.Store
	vault      *crypto.Vault
	notifier   *notify.Dispatcher
	backupRoot string

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func NewManager(store *db.Store, vault *crypto.Vault, notifier *notify.Dispatcher, backupRoot string) *Manager {
	return &Manager{
		store:      store,
		vault:      vault,
		notifier:   notifier,
		backupRoot: backupRoot,
		locks:      make(map[string]*sync.Mutex),
	}
}

// EffectiveBackupRoot returns the configured backup root dir (or startup default).
func (m *Manager) EffectiveBackupRoot() string {
	var custom string
	if ok, _ := m.store.GetSetting("backup_root_dir", &custom); ok && strings.TrimSpace(custom) != "" {
		return strings.TrimSpace(custom)
	}
	return m.backupRoot
}

func (m *Manager) dbLock(serverID, dbName string) *sync.Mutex {
	key := serverID + "::" + strings.ToLower(dbName)
	m.mu.Lock()
	defer m.mu.Unlock()
	lk, ok := m.locks[key]
	if !ok {
		lk = &sync.Mutex{}
		m.locks[key] = lk
	}
	return lk
}

func (m *Manager) decryptSecrets(srv *db.Server) (connector.ServerSecrets, error) {
	sqlPass, err := m.vault.DecryptSecret(srv.SQLPasswordEnc)
	if err != nil {
		return connector.ServerSecrets{}, err
	}
	smbPass, err := m.vault.DecryptSecret(srv.SMBPasswordEnc)
	if err != nil {
		return connector.ServerSecrets{}, err
	}
	esxiPass, err := m.vault.DecryptSecret(srv.ESXiPasswordEnc)
	if err != nil {
		return connector.ServerSecrets{}, err
	}
	guestPass, err := m.vault.DecryptSecret(srv.GuestPassEnc)
	if err != nil {
		return connector.ServerSecrets{}, err
	}
	return connector.ServerSecrets{
		SQLPassword:   sqlPass,
		SMBPassword:   smbPass,
		ESXiPassword:  esxiPass,
		GuestPassword: guestPass,
	}, nil
}

// SyncServer tests connectivity, detects SQL Server 2016–2025 properties, and refreshes databases.
func (m *Manager) SyncServer(ctx context.Context, srv *db.Server) (*connector.DiscoveryResult, error) {
	secrets, err := m.decryptSecrets(srv)
	if err != nil {
		return nil, err
	}
	conn := connector.New(srv, secrets, m.store, m.EffectiveBackupRoot())
	disc, err := conn.Discover(ctx)
	srv.LastCheckedAt = time.Now().UTC().Format(time.RFC3339)
	if err != nil {
		srv.Status = "error"
		srv.LastError = err.Error()
		_ = m.store.UpdateServer(srv)
		return nil, err
	}
	srv.SQLVersionName = disc.VersionInfo.Name
	srv.SQLMajorVersion = disc.VersionInfo.Major
	srv.SQLBuild = disc.VersionInfo.ProductVer
	srv.SQLEdition = disc.VersionInfo.Edition
	srv.DefaultDataPath = disc.DefaultDataPath
	srv.DefaultLogPath = disc.DefaultLogPath
	srv.DefaultBkpPath = disc.DefaultBkpPath
	srv.Status = "online"
	if !disc.VersionInfo.Supported {
		srv.Status = "warning"
		srv.LastError = fmt.Sprintf("Detected %s; officially supported versions are SQL Server 2016–2025", disc.VersionInfo.Name)
	} else {
		srv.LastError = ""
	}
	_ = m.store.UpdateServer(srv)
	if err := m.store.UpsertDatabases(srv.ID, disc.Databases); err != nil {
		return disc, err
	}
	return disc, nil
}

// TestConnection tests credentials without mutating stored servers.
func (m *Manager) TestConnection(ctx context.Context, srv *db.Server, secrets connector.ServerSecrets) (*connector.DiscoveryResult, error) {
	conn := connector.New(srv, secrets, m.store, m.EffectiveBackupRoot())
	disc, err := conn.Discover(ctx)
	if err != nil {
		return nil, err
	}
	if srv.ConnectionMode == "direct_network" && strings.EqualFold(srv.TransferMethod, "smb_pull") {
		if srv.SMBUser == "" && strings.EqualFold(srv.SQLAuthType, "sql") {
			disc.SMBWarning = "تنبيه: اتصال SQL نجح، لكن لسحب ملفات الباك اب عبر SMB يجب إدخال مستخدم وباسورد الويندوز (مثل Administrator) في خانة SMB بالأسفل (وليس مستخدم SQL sa)."
		} else if dc, ok := conn.(*connector.DirectConnector); ok {
			if smbErr := dc.TestSMB(disc.DefaultBkpPath); smbErr != nil {
				disc.SMBWarning = fmt.Sprintf("اتصال SQL نجح لكن فحص SMB فشل: %v", smbErr)
			} else {
				disc.TransferCheck = "SMB OK"
			}
		}
	}
	return disc, nil
}

// TriggerTaskBackup starts an asynchronous backup job for task and requested backupType (FULL/DIFF/LOG).
func (m *Manager) TriggerTaskBackup(task *db.BackupTask, backupType string) (*db.Job, error) {
	btype := strings.ToUpper(strings.TrimSpace(backupType))
	if btype == "" {
		btype = "FULL"
	}
	if btype != "FULL" && btype != "DIFF" && btype != "LOG" {
		return nil, fmt.Errorf("invalid backup type %q (expected FULL, DIFF, or LOG)", btype)
	}

	srv, err := m.store.GetServer(task.ServerID)
	if err != nil {
		return nil, fmt.Errorf("load server %s: %w", task.ServerID, err)
	}

	job := &db.Job{
		ID:           "job-" + uuid.NewString()[:8],
		JobType:      "BACKUP",
		TaskID:       task.ID,
		ServerID:     srv.ID,
		ServerName:   srv.Name,
		DatabaseName: strings.Join(task.SelectedDatabases, ", "),
		BackupType:   btype,
		Status:       "running",
		ProgressPct:  5,
		CurrentStep:  "Initializing backup job",
		StartedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	if task.DatabaseSelection == "all_user" {
		job.DatabaseName = "ALL USER DBs"
	}
	if err := m.store.CreateJob(job); err != nil {
		return nil, err
	}

	go m.executeTaskBackup(job, task, srv, btype)
	return job, nil
}

func (m *Manager) appendLog(job *db.Job, format string, args ...any) {
	line := fmt.Sprintf("[%s] %s\n", time.Now().UTC().Format("15:04:05"), fmt.Sprintf(format, args...))
	job.LogsText += line
	_ = m.store.UpdateJob(job)
}

func (m *Manager) executeTaskBackup(job *db.Job, task *db.BackupTask, srv *db.Server, requestedType string) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
	defer cancel()

	var logMu sync.Mutex
	logf := func(format string, args ...any) {
		logMu.Lock()
		defer logMu.Unlock()
		m.appendLog(job, format, args...)
	}

	logf("Starting %s backup task %q on %s (%s)", requestedType, task.Name, srv.Name, srv.SQLVersionName)
	secrets, err := m.decryptSecrets(srv)
	if err != nil {
		m.finishJobFailed(job, task, srv, err)
		return
	}
	passphrase := ""
	if task.EncryptionEnabled {
		passphrase, err = m.vault.DecryptSecret(task.EncryptionPassphraseEnc)
		if err != nil || passphrase == "" {
			m.finishJobFailed(job, task, srv, errors.New("encryption is enabled on task but passphrase is missing or unreadable"))
			return
		}
	}

	// Determine target database list.
	allDBs, err := m.store.ListDatabases(srv.ID)
	if err != nil {
		m.finishJobFailed(job, task, srv, err)
		return
	}
	dbMeta := make(map[string]db.DatabaseInfo, len(allDBs))
	var targets []string
	for _, d := range allDBs {
		dbMeta[strings.ToLower(d.Name)] = d
		if task.DatabaseSelection == "all_user" && !d.IsSystem && strings.EqualFold(d.StateDesc, "ONLINE") {
			targets = append(targets, d.Name)
		}
	}
	if task.DatabaseSelection != "all_user" {
		targets = append(targets, task.SelectedDatabases...)
	}
	if len(targets) == 0 {
		m.finishJobFailed(job, task, srv, errors.New("no databases selected or discovered for this task"))
		return
	}

	conn := connector.New(srv, secrets, m.store, m.EffectiveBackupRoot())
	root := m.EffectiveBackupRoot()
	var warnings []string
	var totalBytes int64
	succeeded := 0

	for idx, dbName := range targets {
		lk := m.dbLock(srv.ID, dbName)
		lk.Lock()

		effectiveType := requestedType
		meta := dbMeta[strings.ToLower(dbName)]

		// Guardrail: Transaction Log backups cannot run against SIMPLE recovery model.
		if effectiveType == "LOG" && strings.EqualFold(meta.RecoveryModel, "SIMPLE") {
			msg := fmt.Sprintf("Skipped LOG backup for [%s]: recovery model is SIMPLE (switch to FULL to enable PITR)", dbName)
			logf("WARN: %s", msg)
			warnings = append(warnings, msg)
			lk.Unlock()
			continue
		}

		// Find latest non-copy-only FULL backup chain for DIFF/LOG.
		baseChainID := ""
		if effectiveType == "DIFF" || effectiveType == "LOG" {
			existing, _ := m.store.ListBackupRecords(srv.ID, dbName, false)
			for _, rec := range existing {
				if rec.BackupType == "FULL" && !rec.CopyOnly {
					baseChainID = rec.ChainID
					break
				}
			}
			if baseChainID == "" {
				logf("No prior FULL backup chain found for [%s]; auto-promoting %s to FULL", dbName, effectiveType)
				effectiveType = "FULL"
			}
		}

		ext := ".bak"
		switch effectiveType {
		case "DIFF":
			ext = ".dif"
		case "LOG":
			ext = ".trn"
		}
		_, nasGzip := sqlengine.ResolveCompression(task.CompressionMode, srv.SQLMajorVersion, srv.SQLEdition)
		if nasGzip {
			ext += ".gz"
		}
		if task.EncryptionEnabled {
			ext += ".enc"
		}

		ts := time.Now().UTC().Format("20060102_150405")
		fileName := fmt.Sprintf("%s_%s_%s%s", safePathSegment(dbName), ts, effectiveType, ext)
		destPath := filepath.Join(root, safePathSegment(srv.Name), safePathSegment(dbName), fileName)

		basePct := int(float64(idx) / float64(len(targets)) * 90)
		spanPct := max(90/len(targets), 1)
		progressf := func(localPct int, step string, bytesDone int64) {
			logMu.Lock()
			defer logMu.Unlock()
			job.ProgressPct = min(basePct+(localPct*spanPct)/100, 96)
			job.CurrentStep = fmt.Sprintf("[%s] %s", dbName, step)
			if bytesDone > 0 {
				job.BytesTransferred = totalBytes + bytesDone
			}
			_ = m.store.UpdateJob(job)
		}

		logf("Backing up [%s] (%s) -> %s", dbName, effectiveType, destPath)
		res, bErr := conn.RunBackup(ctx, connector.BackupRequest{
			DatabaseName:    dbName,
			BackupType:      effectiveType,
			Checksum:        task.Checksum,
			VerifyOnly:      task.VerifyOnly,
			CopyOnly:        task.CopyOnly,
			CompressionMode: task.CompressionMode,
			EncryptAES:      task.EncryptionEnabled,
			Passphrase:      passphrase,
			DestFilePath:    destPath,
			Logf:            logf,
			Progressf:       progressf,
		})
		if bErr != nil {
			lk.Unlock()
			m.finishJobFailed(job, task, srv, fmt.Errorf("database [%s]: %w", dbName, bErr))
			return
		}

		recID := "bkp-" + uuid.NewString()[:12]
		chainID := baseChainID
		if effectiveType == "FULL" {
			chainID = recID
		}
		compAlgo := "NONE"
		if nasGzip {
			compAlgo = "GZIP"
		} else if res.SQLAlgo != "" {
			compAlgo = res.SQLAlgo
		}
		logicalJSON, _ := json.Marshal(res.LogicalFiles)
		rec := &db.BackupRecord{
			ID:                 recID,
			TaskID:             task.ID,
			JobID:              job.ID,
			ServerID:           srv.ID,
			ServerName:         srv.Name,
			DatabaseName:       dbName,
			BackupType:         effectiveType,
			ChainID:            chainID,
			SQLMajorVersion:    srv.SQLMajorVersion,
			SQLVersionName:     srv.SQLVersionName,
			CompatibilityLevel: res.CompatLevel,
			RecoveryModel:      res.RecoveryModel,
			FirstLSN:           res.FirstLSN,
			LastLSN:            res.LastLSN,
			CheckpointLSN:      res.CheckpointLSN,
			DatabaseBackupLSN:  res.DatabaseBkpLSN,
			StartedAt:          res.StartedAt.Format(time.RFC3339),
			CompletedAt:        res.CompletedAt.Format(time.RFC3339),
			FilePath:           destPath,
			FileName:           fileName,
			SourceSizeBytes:    res.SourceSizeBytes,
			StoredSizeBytes:    res.StoredSizeBytes,
			SHA256:             res.SHA256,
			Compressed:         res.Compressed,
			CompressionAlgo:    compAlgo,
			Encrypted:          res.Encrypted,
			Verified:           res.Verified,
			CopyOnly:           task.CopyOnly && effectiveType != "DIFF",
			LogicalFilesJSON:   string(logicalJSON),
			Status:             "completed",
		}
		if err := m.store.InsertBackupRecord(rec); err != nil {
			lk.Unlock()
			m.finishJobFailed(job, task, srv, err)
			return
		}
		_ = m.store.UpdateDatabaseBackupTimestamp(srv.ID, dbName, effectiveType, rec.CompletedAt)
		totalBytes += res.StoredSizeBytes
		succeeded++
		logf("Completed [%s] %s: stored=%d bytes, algo=%s, encrypted=%v, verified=%v, sha256=%.12s...",
			dbName, effectiveType, res.StoredSizeBytes, compAlgo, res.Encrypted, res.Verified, res.SHA256)

		// Apply retention policy after every FULL backup.
		if effectiveType == "FULL" {
			pruned := m.applyRetention(srv.ID, dbName, task, logf)
			if pruned > 0 {
				logf("Retention pruned %d expired backup chain(s) for [%s]", pruned, dbName)
			}
		}
		lk.Unlock()
	}

	now := time.Now().UTC().Format(time.RFC3339)
	_ = m.store.UpdateTaskLastRun(task.ID, requestedType, now)
	job.CompletedAt = now
	job.ProgressPct = 100
	job.BytesTransferred = totalBytes
	if len(warnings) > 0 {
		job.Status = "warning"
		job.CurrentStep = "Completed with warnings"
		job.Summary = fmt.Sprintf("Backed up %d/%d DB(s), %d warning(s)", succeeded, len(targets), len(warnings))
	} else {
		job.Status = "completed"
		job.CurrentStep = "Completed"
		job.Summary = fmt.Sprintf("Backed up %d DB(s) (%s), %.2f MB stored", succeeded, requestedType, float64(totalBytes)/(1024*1024))
	}
	_ = m.store.UpdateJob(job)

	if task.NotifyOnSuccess && m.notifier != nil {
		m.notifier.Send(notify.Event{
			Title:    fmt.Sprintf("Backup %s: %s", job.Status, task.Name),
			Status:   job.Status,
			Server:   srv.Name,
			Database: job.DatabaseName,
			Message:  job.Summary,
		})
	}
}

func (m *Manager) finishJobFailed(job *db.Job, task *db.BackupTask, srv *db.Server, err error) {
	job.Status = "failed"
	job.ErrorMessage = err.Error()
	job.CurrentStep = "Failed"
	job.CompletedAt = time.Now().UTC().Format(time.RFC3339)
	m.appendLog(job, "ERROR: %v", err)

	if task != nil && task.NotifyOnFailure && m.notifier != nil {
		m.notifier.Send(notify.Event{
			Title:    fmt.Sprintf("Backup Failed: %s", task.Name),
			Status:   "failed",
			Server:   srv.Name,
			Database: job.DatabaseName,
			Message:  err.Error(),
		})
	}
}

func (m *Manager) applyRetention(serverID, dbName string, task *db.BackupTask, logf func(string, ...any)) int {
	recs, err := m.store.ListBackupRecords(serverID, dbName, false)
	if err != nil {
		return 0
	}
	chainRecs := make([]sqlengine.ChainRecord, 0, len(recs))
	for _, r := range recs {
		ts, _ := time.Parse(time.RFC3339, r.CompletedAt)
		chainRecs = append(chainRecs, sqlengine.ChainRecord{
			ID:                r.ID,
			DatabaseName:      r.DatabaseName,
			BackupType:        r.BackupType,
			ChainID:           r.ChainID,
			FirstLSN:          r.FirstLSN,
			LastLSN:           r.LastLSN,
			DatabaseBackupLSN: r.DatabaseBackupLSN,
			CompletedAt:       ts,
			CopyOnly:          r.CopyOnly,
			Status:            r.Status,
			Pinned:            r.Pinned,
			Verified:          r.Verified,
		})
	}
	policy := sqlengine.RetentionPolicy{
		Mode:    task.RetentionMode,
		Chains:  task.RetentionChains,
		Daily:   task.RetentionDaily,
		Weekly:  task.RetentionWeekly,
		Monthly: task.RetentionMonthly,
	}
	expired := sqlengine.ComputeExpiredChains(chainRecs, policy, time.Now().UTC())
	for _, cid := range expired {
		deleted, err := m.store.MarkChainDeleted(cid)
		if err != nil {
			logf("WARN: retention mark failed for chain %s: %v", cid, err)
			continue
		}
		for _, rec := range deleted {
			if rec.FilePath != "" {
				_ = os.Remove(rec.FilePath)
			}
		}
	}
	return len(expired)
}

// RestoreParams specifies inputs for Dry-Run planning and executing a Restore job.
type RestoreParams struct {
	SourceServerID   string               `json:"source_server_id"`
	SourceDatabase   string               `json:"source_database"`
	TargetRecordID   string               `json:"target_record_id"`
	StopAt           string               `json:"stop_at"` // RFC3339 optional
	TargetServerID   string               `json:"target_server_id"`
	TargetDatabase   string               `json:"target_database"`
	Overwrite        bool                 `json:"overwrite"`
	SingleUser       bool                 `json:"single_user"`
	TailLogBackup    bool                 `json:"tail_log_backup"`
	FileMoves        []sqlengine.FileMove `json:"file_moves"`
	CustomPassphrase string               `json:"passphrase"`
}

// RestorePlan holds the preview returned by BuildRestorePlan.
type RestorePlan struct {
	Chain            []db.BackupRecord    `json:"chain"`
	FileMoves        []sqlengine.FileMove `json:"file_moves"`
	SQLPreview       []string             `json:"sql_preview"`
	RequiresPassword bool                 `json:"requires_password"`
	SourceVersion    string               `json:"source_version"`
	TargetVersion    string               `json:"target_version"`
	CrossVersionOK   bool                 `json:"cross_version_ok"`
	CrossVersionMsg  string               `json:"cross_version_msg"`
	EffectiveStopAt  string               `json:"effective_stop_at"`
}

// BuildRestorePlan computes the PITR restore chain, file moves, cross-version validation, and T-SQL preview.
func (m *Manager) BuildRestorePlan(p RestoreParams) (*RestorePlan, error) {
	if p.TargetServerID == "" {
		p.TargetServerID = p.SourceServerID
	}
	if p.TargetDatabase == "" {
		p.TargetDatabase = p.SourceDatabase
	}
	srcSrv, err := m.store.GetServer(p.SourceServerID)
	if err != nil {
		return nil, fmt.Errorf("source server not found: %w", err)
	}
	tgtSrv, err := m.store.GetServer(p.TargetServerID)
	if err != nil {
		return nil, fmt.Errorf("target server not found: %w", err)
	}

	recs, err := m.store.ListBackupRecords(p.SourceServerID, p.SourceDatabase, false)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]db.BackupRecord, len(recs))
	chainInput := make([]sqlengine.ChainRecord, 0, len(recs))
	for _, r := range recs {
		byID[r.ID] = r
		ts, _ := time.Parse(time.RFC3339, r.CompletedAt)
		chainInput = append(chainInput, sqlengine.ChainRecord{
			ID:                r.ID,
			DatabaseName:      r.DatabaseName,
			BackupType:        r.BackupType,
			ChainID:           r.ChainID,
			FirstLSN:          r.FirstLSN,
			LastLSN:           r.LastLSN,
			DatabaseBackupLSN: r.DatabaseBackupLSN,
			CompletedAt:       ts,
			CopyOnly:          r.CopyOnly,
			Status:            r.Status,
			Pinned:            r.Pinned,
			Verified:          r.Verified,
		})
	}

	var stopAtPtr *time.Time
	if strings.TrimSpace(p.StopAt) != "" {
		parsed, err := parseFlexibleTime(p.StopAt)
		if err != nil {
			return nil, fmt.Errorf("invalid stop_at timestamp %q: %w", p.StopAt, err)
		}
		stopAtPtr = &parsed
	}

	resolved, err := sqlengine.ResolveRestoreChain(chainInput, p.TargetRecordID, stopAtPtr)
	if err != nil {
		return nil, err
	}

	var chainRecs []db.BackupRecord
	needsPass := false
	backupMajor := srcSrv.SQLMajorVersion
	backupVerName := srcSrv.SQLVersionName
	for _, cr := range resolved {
		r := byID[cr.ID]
		chainRecs = append(chainRecs, r)
		if r.Encrypted {
			needsPass = true
		}
		if r.SQLMajorVersion > backupMajor {
			backupMajor = r.SQLMajorVersion
			backupVerName = r.SQLVersionName
		}
	}

	// Cross-server SQL version compatibility validation (SQL 2016–2025).
	cvErr := sqlengine.ValidateCrossServerRestore(backupMajor, tgtSrv.SQLMajorVersion)
	cvOK := cvErr == nil
	cvMsg := ""
	if cvErr != nil {
		cvMsg = cvErr.Error()
	} else if tgtSrv.SQLMajorVersion > backupMajor && backupMajor > 0 {
		cvMsg = fmt.Sprintf("Upgrade restore supported: %s → %s", sqlengine.ReleaseName(backupMajor), sqlengine.ReleaseName(tgtSrv.SQLMajorVersion))
	}

	// Determine logical-to-physical file relocation mapping.
	moves := p.FileMoves
	if len(moves) == 0 && len(chainRecs) > 0 {
		var lfiles []sqlengine.LogicalFile
		_ = json.Unmarshal([]byte(chainRecs[0].LogicalFilesJSON), &lfiles)
		if len(lfiles) > 0 {
			moves = sqlengine.SuggestFileMoves(lfiles, p.TargetDatabase, tgtSrv.DefaultDataPath, tgtSrv.DefaultLogPath)
		}
	}

	var steps []sqlengine.RestoreStep
	for i, r := range chainRecs {
		steps = append(steps, sqlengine.RestoreStep{
			BackupType: r.BackupType,
			DiskPath:   fmt.Sprintf(`%s\synosql_rst_%d_%s`, defaultStaging(tgtSrv), i+1, r.FileName),
			FileNumber: 1,
		})
	}
	tailPath := ""
	if p.TailLogBackup && p.Overwrite {
		tailPath = fmt.Sprintf(`%s\%s_taillog.trn`, defaultStaging(tgtSrv), p.TargetDatabase)
	}
	preview := sqlengine.BuildRestorePlanSQL(sqlengine.RestorePlanOptions{
		TargetDB:      p.TargetDatabase,
		Overwrite:     p.Overwrite,
		SingleUser:    p.SingleUser,
		TailLogBackup: p.TailLogBackup,
		TailLogPath:   tailPath,
		Steps:         steps,
		FileMoves:     moves,
		StopAt:        stopAtPtr,
	})

	effStop := ""
	if stopAtPtr != nil {
		effStop = stopAtPtr.UTC().Format(time.RFC3339)
	}
	return &RestorePlan{
		Chain:            chainRecs,
		FileMoves:        moves,
		SQLPreview:       preview,
		RequiresPassword: needsPass,
		SourceVersion:    backupVerName,
		TargetVersion:    tgtSrv.SQLVersionName,
		CrossVersionOK:   cvOK,
		CrossVersionMsg:  cvMsg,
		EffectiveStopAt:  effStop,
	}, nil
}

// StartRestore validates the restore plan and runs it asynchronously as a tracked Job.
func (m *Manager) StartRestore(p RestoreParams) (*db.Job, error) {
	if p.TargetServerID == "" {
		p.TargetServerID = p.SourceServerID
	}
	if p.TargetDatabase == "" {
		p.TargetDatabase = p.SourceDatabase
	}
	plan, err := m.BuildRestorePlan(p)
	if err != nil {
		return nil, err
	}
	if !plan.CrossVersionOK {
		return nil, errors.New(plan.CrossVersionMsg)
	}
	tgtSrv, err := m.store.GetServer(p.TargetServerID)
	if err != nil {
		return nil, err
	}

	job := &db.Job{
		ID:           "job-" + uuid.NewString()[:8],
		JobType:      "RESTORE",
		ServerID:     tgtSrv.ID,
		ServerName:   tgtSrv.Name,
		DatabaseName: p.TargetDatabase,
		BackupType:   fmt.Sprintf("%d-STEP", len(plan.Chain)),
		Status:       "running",
		ProgressPct:  5,
		CurrentStep:  "Preparing restore chain",
		StartedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	if err := m.store.CreateJob(job); err != nil {
		return nil, err
	}

	go m.executeRestore(job, tgtSrv, p, plan)
	return job, nil
}

func (m *Manager) executeRestore(job *db.Job, tgtSrv *db.Server, p RestoreParams, plan *RestorePlan) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
	defer cancel()

	var logMu sync.Mutex
	logf := func(format string, args ...any) {
		logMu.Lock()
		defer logMu.Unlock()
		m.appendLog(job, format, args...)
	}
	progressf := func(pct int, step string, bytesDone int64) {
		logMu.Lock()
		defer logMu.Unlock()
		job.ProgressPct = pct
		job.CurrentStep = step
		if bytesDone > 0 {
			job.BytesTransferred = bytesDone
		}
		_ = m.store.UpdateJob(job)
	}

	logf("Starting restore of [%s] -> %s.[%s] (%d step(s))", p.SourceDatabase, tgtSrv.Name, p.TargetDatabase, len(plan.Chain))
	secrets, err := m.decryptSecrets(tgtSrv)
	if err != nil {
		m.finishJobFailed(job, nil, tgtSrv, err)
		return
	}

	// Resolve decryption passphrase per backup record (custom override or stored task key).
	var sources []connector.RestoreFileSource
	for _, rec := range plan.Chain {
		pass := p.CustomPassphrase
		if rec.Encrypted && pass == "" && rec.TaskID != "" {
			if t, tErr := m.store.GetTask(rec.TaskID); tErr == nil && t.EncryptionPassphraseEnc != "" {
				pass, _ = m.vault.DecryptSecret(t.EncryptionPassphraseEnc)
			}
		}
		sources = append(sources, connector.RestoreFileSource{Record: rec, Passphrase: pass})
	}

	var stopAtPtr *time.Time
	if plan.EffectiveStopAt != "" {
		if t, tErr := time.Parse(time.RFC3339, plan.EffectiveStopAt); tErr == nil {
			stopAtPtr = &t
		}
	}

	lk := m.dbLock(tgtSrv.ID, p.TargetDatabase)
	lk.Lock()
	defer lk.Unlock()

	conn := connector.New(tgtSrv, secrets, m.store, m.EffectiveBackupRoot())
	res, err := conn.RunRestore(ctx, connector.RestoreRequest{
		TargetDB:      p.TargetDatabase,
		Overwrite:     p.Overwrite,
		SingleUser:    p.SingleUser,
		TailLogBackup: p.TailLogBackup,
		FileMoves:     plan.FileMoves,
		StopAt:        stopAtPtr,
		Chain:         sources,
		Logf:          logf,
		Progressf:     progressf,
	})
	if err != nil {
		m.finishJobFailed(job, nil, tgtSrv, err)
		return
	}

	job.Status = "completed"
	job.ProgressPct = 100
	job.CurrentStep = "Restore complete"
	job.Summary = res.Summary
	job.CompletedAt = time.Now().UTC().Format(time.RFC3339)
	logf("SUCCESS: %s", res.Summary)
}

// ResolvePassphraseForRecord returns the custom passphrase or falls back to the owning task's decrypted passphrase.
func (m *Manager) ResolvePassphraseForRecord(rec *db.BackupRecord, provided string) string {
	if provided != "" {
		return provided
	}
	if rec.TaskID != "" {
		if t, err := m.store.GetTask(rec.TaskID); err == nil && t.EncryptionPassphraseEnc != "" {
			if dec, dErr := m.vault.DecryptSecret(t.EncryptionPassphraseEnc); dErr == nil {
				return dec
			}
		}
	}
	return ""
}

func defaultStaging(srv *db.Server) string {
	if strings.TrimSpace(srv.StagingPath) != "" {
		return strings.TrimRight(srv.StagingPath, `\`)
	}
	if strings.TrimSpace(srv.DefaultBkpPath) != "" {
		return strings.TrimRight(srv.DefaultBkpPath, `\`)
	}
	return `C:\Windows\Temp`
}

func safePathSegment(s string) string {
	r := strings.NewReplacer(`\`, "_", "/", "_", ":", "_", "*", "_", "?", "_", `"`, "_", "<", "_", ">", "_", "|", "_", " ", "_")
	out := r.Replace(strings.TrimSpace(s))
	if out == "" {
		return "default"
	}
	return out
}

func parseFlexibleTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	layouts := []string{
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04:05",
	}
	for _, l := range layouts {
		if t, err := time.Parse(l, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized timestamp format")
}
