package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"synosqlbackup/internal/crypto"
	"synosqlbackup/internal/db"
	"synosqlbackup/internal/sqlengine"
)

// SimulatorConnector provides a realistic, opt-in Lab Simulator (ESXi 8 + Windows Server VMs
// with SQL Server 2016, 2022, and 2025) that writes real compressed/encrypted backup files to disk.
type SimulatorConnector struct {
	srv        *db.Server
	store      *db.Store
	backupRoot string
}

func (s *SimulatorConnector) Discover(ctx context.Context) (*DiscoveryResult, error) {
	major := s.srv.SQLMajorVersion
	if major == 0 {
		major = 17
	}
	prodVer := s.srv.SQLBuild
	if prodVer == "" {
		switch major {
		case 13:
			prodVer = "13.0.6300.2"
		case 14:
			prodVer = "14.0.3465.1"
		case 15:
			prodVer = "15.0.4385.2"
		case 16:
			prodVer = "16.0.4150.1"
		default:
			prodVer = "17.0.5035.5"
		}
	}
	edition := s.srv.SQLEdition
	if edition == "" {
		edition = "Enterprise Edition (64-bit)"
	}
	vInfo := sqlengine.DetectVersion(prodVer, edition, 3)
	if strings.Contains(strings.ToLower(edition), "express") {
		vInfo = sqlengine.DetectVersion(prodVer, edition, 4)
	}

	dataPath := s.srv.DefaultDataPath
	if dataPath == "" {
		dataPath = `D:\SQLData`
	}
	logPath := s.srv.DefaultLogPath
	if logPath == "" {
		logPath = `E:\SQLLogs`
	}
	bkpPath := s.srv.DefaultBkpPath
	if bkpPath == "" {
		bkpPath = `F:\SQLBackups`
	}

	// Preserve existing databases (including newly restored ones!) or return realistic defaults.
	existing, _ := s.store.ListDatabases(s.srv.ID)
	if len(existing) == 0 {
		compat := sqlengine.DefaultCompatLevel(major)
		switch major {
		case 17:
			existing = []db.DatabaseInfo{
				{Name: "ERP_Production", RecoveryModel: "FULL", CompatibilityLevel: compat, SizeMB: 14820.5, StateDesc: "ONLINE", DefaultDataPath: dataPath, DefaultLogPath: logPath},
				{Name: "Finance_Ledger", RecoveryModel: "FULL", CompatibilityLevel: compat, SizeMB: 6240.0, StateDesc: "ONLINE", DefaultDataPath: dataPath, DefaultLogPath: logPath},
			}
		case 16:
			existing = []db.DatabaseInfo{
				{Name: "HR_Payroll", RecoveryModel: "FULL", CompatibilityLevel: compat, SizeMB: 3180.2, StateDesc: "ONLINE", DefaultDataPath: dataPath, DefaultLogPath: logPath},
				{Name: "POS_Transactions", RecoveryModel: "FULL", CompatibilityLevel: compat, SizeMB: 8940.8, StateDesc: "ONLINE", DefaultDataPath: dataPath, DefaultLogPath: logPath},
			}
		default:
			existing = []db.DatabaseInfo{
				{Name: "CRM_Legacy", RecoveryModel: "FULL", CompatibilityLevel: compat, SizeMB: 4410.6, StateDesc: "ONLINE", DefaultDataPath: dataPath, DefaultLogPath: logPath},
				{Name: "Archive_Reports", RecoveryModel: "SIMPLE", CompatibilityLevel: compat, SizeMB: 1290.0, StateDesc: "ONLINE", DefaultDataPath: dataPath, DefaultLogPath: logPath},
			}
		}
		existing = append(existing, db.DatabaseInfo{
			Name: "master", RecoveryModel: "SIMPLE", CompatibilityLevel: compat, SizeMB: 14.0, StateDesc: "ONLINE", IsSystem: true, DefaultDataPath: dataPath, DefaultLogPath: logPath,
		})
	}

	return &DiscoveryResult{
		VersionInfo:     vInfo,
		DefaultDataPath: dataPath,
		DefaultLogPath:  logPath,
		DefaultBkpPath:  bkpPath,
		Databases:       existing,
	}, nil
}

func (s *SimulatorConnector) RunBackup(ctx context.Context, req BackupRequest) (*BackupResult, error) {
	started := time.Now().UTC()
	vInit := verifyInitial(req.VerifyOnly)
	req.log("INIT", "[LAB] Connecting to ESXi VM %s (%s)...", s.srv.VMName, s.srv.SQLVersionName)
	req.progress(JobProgress{Pct: 10, Phase: "connect", Step: "Connecting to SQL Server inside Lab VM", VerifyStatus: vInit})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(150 * time.Millisecond):
	}

	sqlAlgo, nasGzip := sqlengine.ResolveCompression(req.CompressionMode, s.srv.SQLMajorVersion, s.srv.SQLEdition)
	bkpSQL := sqlengine.BuildBackupSQL(sqlengine.BackupCommandOptions{
		DatabaseName: req.DatabaseName,
		BackupType:   req.BackupType,
		DiskPath:     fmt.Sprintf(`%s\%s_%s.bak`, s.srv.DefaultBkpPath, req.DatabaseName, started.Format("20060102_150405")),
		BackupName:   fmt.Sprintf("SynoSQLBackup %s %s", req.DatabaseName, req.BackupType),
		Checksum:     req.Checksum,
		CopyOnly:     req.CopyOnly,
		SQLAlgo:      sqlAlgo,
	})
	req.log("SQL", "[LAB] Executing T-SQL: %s", bkpSQL)
	req.progress(JobProgress{Pct: 22, Phase: "sql_backup", Step: "SQL Server BACKUP: 35%", VerifyStatus: vInit})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(180 * time.Millisecond):
	}
	req.progress(JobProgress{Pct: 40, Phase: "sql_backup", Step: "SQL Server BACKUP: 100%", VerifyStatus: vInit})
	req.log("OK", "[LAB] SQL Server BACKUP completed on VM staging disk")

	// Build a realistic structured payload that behaves cleanly under compression, AES-256-GCM, and browser download.
	baseLSN := fmt.Sprintf("420000%04d00001", time.Now().Unix()%9000+1000)
	lastLSN := fmt.Sprintf("420000%04d00048", time.Now().Unix()%9000+1000)
	logicalFiles := []sqlengine.LogicalFile{
		{LogicalName: req.DatabaseName + "_Data", PhysicalName: fmt.Sprintf(`%s\%s.mdf`, s.srv.DefaultDataPath, req.DatabaseName), Type: "D", Size: 256 * 1024 * 1024},
		{LogicalName: req.DatabaseName + "_Log", PhysicalName: fmt.Sprintf(`%s\%s_log.ldf`, s.srv.DefaultLogPath, req.DatabaseName), Type: "L", Size: 64 * 1024 * 1024},
	}
	payloadHeader, _ := json.MarshalIndent(map[string]any{
		"format":            "SYNOSQLBACKUP_LAB_MDF_STREAM",
		"server":            s.srv.Name,
		"sql_version":       s.srv.SQLVersionName,
		"sql_major_version": s.srv.SQLMajorVersion,
		"database":          req.DatabaseName,
		"backup_type":       req.BackupType,
		"compression_algo":  sqlAlgo,
		"nas_gzip":          nasGzip,
		"encrypted":         req.EncryptAES,
		"checksum":          req.Checksum,
		"first_lsn":         baseLSN,
		"last_lsn":          lastLSN,
		"logical_files":     logicalFiles,
		"created_at":        started.Format(time.RFC3339),
	}, "", "  ")

	var raw bytes.Buffer
	raw.Write(payloadHeader)
	raw.WriteString("\n--- SQL PAGE STREAM ---\n")
	// Add deterministic compressible data (~256KB for FULL, ~64KB for DIFF, ~32KB for LOG)
	repeats := 2000
	switch req.BackupType {
	case "DIFF":
		repeats = 500
	case "LOG":
		repeats = 240
	}
	block := bytes.Repeat([]byte("SYNOSQL_TAPE_PAGE_HEADER_CHECKSUM_OK_2016_2025|"), 3)
	for i := 0; i < repeats; i++ {
		raw.Write(block)
		raw.WriteByte('\n')
	}

	verified := false
	verifyStatus := "skipped"
	if req.VerifyOnly {
		verifyStatus = "running"
		req.log("VERIFY", "[LAB] Executing: %s", sqlengine.BuildVerifyOnlySQL("backup.bak", req.Checksum))
		for _, vp := range []int{35, 75, 100} {
			req.progress(JobProgress{
				Pct:          44 + vp*18/100,
				Phase:        "verify",
				Step:         fmt.Sprintf("RESTORE VERIFYONLY: %d%%", vp),
				VerifyStatus: "running",
				VerifyPct:    vp,
			})
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(140 * time.Millisecond):
			}
		}
		req.log("OK", "[LAB] The backup set on file 1 is valid — CHECKSUM verified.")
		verified = true
		verifyStatus = "passed"
		req.progress(JobProgress{Pct: 62, Phase: "verify", Step: "Backup integrity verified", VerifyStatus: "passed", VerifyPct: 100})
	} else {
		req.log("VERIFY", "[LAB] RESTORE VERIFYONLY skipped by task policy")
	}

	totalBytes := int64(raw.Len())
	req.log("STREAM", "[LAB] Streaming backup archive (%d bytes) to Synology NAS...", totalBytes)
	req.progress(JobProgress{Pct: 72, Phase: "transfer", Step: "Streaming backup to Synology NAS storage", VerifyStatus: verifyStatus, VerifyPct: 100, BytesDone: totalBytes / 2, BytesTotal: totalBytes, SpeedBps: totalBytes * 2})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(150 * time.Millisecond):
	}

	res, err := writeStreamFile(req.DestFilePath, &raw, crypto.ArchiveOptions{
		CompressGzip: nasGzip,
		EncryptAES:   req.EncryptAES,
		Passphrase:   req.Passphrase,
	})
	if err != nil {
		return nil, err
	}

	req.progress(JobProgress{Pct: 95, Phase: "finalize", Step: "Finalizing backup catalog and LSN metadata", VerifyStatus: verifyStatus, VerifyPct: 100, BytesDone: res.StoredBytes, BytesTotal: res.SourceBytes, SpeedBps: res.SourceBytes * 3})

	recoveryModel := "FULL"
	compat := sqlengine.DefaultCompatLevel(s.srv.SQLMajorVersion)
	if dbs, err := s.store.ListDatabases(s.srv.ID); err == nil {
		for _, d := range dbs {
			if strings.EqualFold(d.Name, req.DatabaseName) {
				recoveryModel = d.RecoveryModel
				compat = d.CompatibilityLevel
				break
			}
		}
	}

	time.Sleep(120 * time.Millisecond)
	sqlComp := sqlAlgo == "ZSTD" || sqlAlgo == "MSZIP"
	storedAlgo := ""
	if sqlComp {
		storedAlgo = sqlAlgo
	}
	return &BackupResult{
		SQLAlgo:         storedAlgo,
		Compressed:      sqlComp || nasGzip,
		Encrypted:       req.EncryptAES,
		Verified:        verified,
		SourceSizeBytes: res.SourceBytes,
		StoredSizeBytes: res.StoredBytes,
		SHA256:          res.SHA256,
		FirstLSN:        baseLSN,
		LastLSN:         lastLSN,
		CheckpointLSN:   baseLSN,
		DatabaseBkpLSN:  baseLSN,
		RecoveryModel:   recoveryModel,
		CompatLevel:     compat,
		LogicalFiles:    logicalFiles,
		StartedAt:       started,
		CompletedAt:     time.Now().UTC(),
	}, nil
}

func (s *SimulatorConnector) RunRestore(ctx context.Context, req RestoreRequest) (*RestoreResult, error) {
	if req.Logf != nil {
		req.Logf("[LAB] Preparing restore onto %s (%s)...", s.srv.Name, s.srv.SQLVersionName)
	}
	var steps []sqlengine.RestoreStep
	for i, src := range req.Chain {
		if req.Progressf != nil {
			pct := 15 + int(float64(i)/float64(max(len(req.Chain), 1))*60)
			req.Progressf(pct, fmt.Sprintf("Decrypting & verifying step %d/%d (%s)", i+1, len(req.Chain), src.Record.BackupType), 0)
		}
		// Actually read & verify/decrypt the stored backup file so wrong passphrases fail authentically!
		f, err := os.Open(src.Record.FilePath)
		if err != nil {
			return nil, fmt.Errorf("open backup file %s: %w", src.Record.FileName, err)
		}
		nasGzip := src.Record.CompressionAlgo == "GZIP"
		_, extractErr := crypto.StreamExtract(io.Discard, f, src.Record.Encrypted, nasGzip, src.Passphrase)
		_ = f.Close()
		if extractErr != nil {
			return nil, fmt.Errorf("failed to decrypt/extract %s: %w", src.Record.FileName, extractErr)
		}
		if req.Logf != nil {
			req.Logf("[LAB] Verified & staged %s (%s)", src.Record.FileName, src.Record.BackupType)
		}
		steps = append(steps, sqlengine.RestoreStep{
			BackupType: src.Record.BackupType,
			DiskPath:   fmt.Sprintf(`%s\restore_%d_%s`, s.srv.DefaultBkpPath, i+1, filepath.Base(src.Record.FileName)),
			FileNumber: 1,
		})
	}

	tailPath := ""
	if req.TailLogBackup {
		tailPath = fmt.Sprintf(`%s\%s_taillog.trn`, s.srv.DefaultBkpPath, req.TargetDB)
	}
	stmts := sqlengine.BuildRestorePlanSQL(sqlengine.RestorePlanOptions{
		TargetDB:      req.TargetDB,
		Overwrite:     req.Overwrite,
		SingleUser:    req.SingleUser,
		TailLogBackup: req.TailLogBackup,
		TailLogPath:   tailPath,
		Steps:         steps,
		FileMoves:     req.FileMoves,
		StopAt:        req.StopAt,
	})
	for _, stmt := range stmts {
		if req.Logf != nil {
			req.Logf("[LAB] Executed T-SQL: %s", stmt)
		}
	}

	// Register restored database in simulator inventory when restoring as a new DB.
	if !req.Overwrite {
		compat := sqlengine.DefaultCompatLevel(s.srv.SQLMajorVersion)
		_ = s.store.UpsertDatabases(s.srv.ID, []db.DatabaseInfo{{
			Name:               req.TargetDB,
			RecoveryModel:      "FULL",
			CompatibilityLevel: compat,
			SizeMB:             512.0,
			StateDesc:          "ONLINE",
			DefaultDataPath:    s.srv.DefaultDataPath,
			DefaultLogPath:     s.srv.DefaultLogPath,
		}})
	}
	if req.Progressf != nil {
		req.Progressf(100, "Restore completed successfully", 0)
	}
	return &RestoreResult{
		ExecutedSQL: stmts,
		Summary:     fmt.Sprintf("Restored [%s] via %d step(s) on %s", req.TargetDB, len(steps), s.srv.Name),
	}, nil
}

func writeStreamFile(dstPath string, src io.Reader, opts crypto.ArchiveOptions) (*crypto.ArchiveResult, error) {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o750); err != nil {
		return nil, fmt.Errorf("create destination directory: %w", err)
	}
	tmpPath := dstPath + ".part"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return nil, fmt.Errorf("create backup file: %w", err)
	}
	res, err := crypto.StreamArchive(f, src, opts)
	closeErr := f.Close()
	if err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return nil, closeErr
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("commit backup file: %w", err)
	}
	return res, nil
}
