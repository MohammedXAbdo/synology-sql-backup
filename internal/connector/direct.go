package connector

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/hirochachacha/go-smb2"
	mssql "github.com/microsoft/go-mssqldb"
	_ "github.com/microsoft/go-mssqldb/integratedauth/ntlm"

	"synosqlbackup/internal/crypto"
	"synosqlbackup/internal/db"
	"synosqlbackup/internal/sqlengine"
)

// DirectConnector implements Mode 1: Agentless direct SQL Server TDS connection
// paired with either SMB2/3 pull/push or direct Synology UNC share writes.
type DirectConnector struct {
	srv        *db.Server
	secrets    ServerSecrets
	backupRoot string
}

func (d *DirectConnector) openSQL(ctx context.Context) (*sql.DB, error) {
	host := strings.TrimSpace(d.srv.Host)
	if host == "" {
		return nil, errors.New("SQL Server host/IP is required")
	}
	port := d.srv.SQLPort
	if port <= 0 {
		port = 1433
	}

	q := url.Values{}
	q.Set("database", "master")
	q.Set("connection timeout", "20")
	q.Set("app name", "SynoSQLBackup")
	if d.srv.TrustCert {
		q.Set("encrypt", "true")
		q.Set("TrustServerCertificate", "true")
	} else {
		q.Set("encrypt", "disable")
	}

	u := &url.URL{
		Scheme:   "sqlserver",
		RawQuery: q.Encode(),
	}
	if d.srv.SQLInstance != "" {
		u.Host = host
		u.Path = "/" + strings.TrimLeft(d.srv.SQLInstance, `\`)
	} else {
		u.Host = fmt.Sprintf("%s:%d", host, port)
	}

	if strings.EqualFold(d.srv.SQLAuthType, "windows") {
		user := d.srv.SQLUser
		if user != "" {
			q.Set("authenticator", "ntlm")
			q.Set("user id", user)
			q.Set("password", d.secrets.SQLPassword)
			u.RawQuery = q.Encode()
		}
		connector, err := mssql.NewConnector(u.String())
		if err != nil {
			return nil, fmt.Errorf("create NTLM SQL connector: %w", err)
		}
		conn := sql.OpenDB(connector)
		pingCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		if err := conn.PingContext(pingCtx); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("connect SQL Server (%s via NTLM): %w", u.Host, err)
		}
		return conn, nil
	}

	u.User = url.UserPassword(d.srv.SQLUser, d.secrets.SQLPassword)
	conn, err := sql.Open("sqlserver", u.String())
	if err != nil {
		return nil, fmt.Errorf("open SQL Server DSN: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := conn.PingContext(pingCtx); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("connect SQL Server (%s): %w", u.Host, err)
	}
	return conn, nil
}

func (d *DirectConnector) Discover(ctx context.Context) (*DiscoveryResult, error) {
	conn, err := d.openSQL(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	var machineName, prodVer, majorStr, edition, dataPath, logPath, bkpPath string
	var engineEd int
	err = conn.QueryRowContext(ctx, `
SELECT
  ISNULL(CAST(SERVERPROPERTY('MachineName') AS NVARCHAR(128)), N''),
  CAST(SERVERPROPERTY('ProductVersion') AS NVARCHAR(128)),
  CAST(SERVERPROPERTY('ProductMajorVersion') AS NVARCHAR(32)),
  CAST(SERVERPROPERTY('Edition') AS NVARCHAR(256)),
  ISNULL(CAST(SERVERPROPERTY('EngineEdition') AS INT), 0),
  ISNULL(CAST(SERVERPROPERTY('InstanceDefaultDataPath') AS NVARCHAR(512)), N''),
  ISNULL(CAST(SERVERPROPERTY('InstanceDefaultLogPath') AS NVARCHAR(512)), N''),
  ISNULL(CAST(SERVERPROPERTY('InstanceDefaultBackupPath') AS NVARCHAR(512)), N'')`).
		Scan(&machineName, &prodVer, &majorStr, &edition, &engineEd, &dataPath, &logPath, &bkpPath)
	if err != nil {
		return nil, fmt.Errorf("query SQL SERVERPROPERTY: %w", err)
	}
	vInfo := sqlengine.DetectVersion(prodVer, edition, engineEd)

	rows, err := conn.QueryContext(ctx, `
WITH db_sizes AS (
  SELECT database_id, CAST(SUM(size) * 8.0 / 1024.0 AS FLOAT) AS size_mb
  FROM sys.master_files GROUP BY database_id
),
last_bkp AS (
  SELECT database_name,
    MAX(CASE WHEN type = 'D' AND is_copy_only = 0 THEN backup_finish_date END) AS last_full,
    MAX(CASE WHEN type = 'I' THEN backup_finish_date END) AS last_diff,
    MAX(CASE WHEN type = 'L' THEN backup_finish_date END) AS last_log
  FROM msdb.dbo.backupset GROUP BY database_name
)
SELECT d.name, d.recovery_model_desc, d.compatibility_level, ISNULL(s.size_mb, 0),
       d.state_desc, CASE WHEN d.database_id <= 4 THEN 1 ELSE 0 END,
       b.last_full, b.last_diff, b.last_log
FROM sys.databases d
LEFT JOIN db_sizes s ON s.database_id = d.database_id
LEFT JOIN last_bkp b ON b.database_name = d.name
WHERE d.name <> N'tempdb'
ORDER BY 6 ASC, d.name ASC`)
	if err != nil {
		return nil, fmt.Errorf("query databases: %w", err)
	}
	defer rows.Close()

	var dbs []db.DatabaseInfo
	for rows.Next() {
		var di db.DatabaseInfo
		var isSys int
		var lf, ld, ll sql.NullTime
		if err := rows.Scan(&di.Name, &di.RecoveryModel, &di.CompatibilityLevel, &di.SizeMB, &di.StateDesc, &isSys, &lf, &ld, &ll); err != nil {
			return nil, err
		}
		di.IsSystem = isSys == 1
		di.DefaultDataPath = dataPath
		di.DefaultLogPath = logPath
		if lf.Valid {
			di.LastFullAt = lf.Time.UTC().Format(time.RFC3339)
		}
		if ld.Valid {
			di.LastDiffAt = ld.Time.UTC().Format(time.RFC3339)
		}
		if ll.Valid {
			di.LastLogAt = ll.Time.UTC().Format(time.RFC3339)
		}
		dbs = append(dbs, di)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return &DiscoveryResult{
		MachineName:     strings.TrimSpace(machineName),
		VersionInfo:     vInfo,
		DefaultDataPath: dataPath,
		DefaultLogPath:  logPath,
		DefaultBkpPath:  bkpPath,
		Databases:       dbs,
	}, nil
}

// TestSMB checks SMB2/3 reachability, NTLM auth, and share mount against the Windows host.
func (d *DirectConnector) TestSMB(defaultBackupPath string) error {
	staging := strings.TrimSpace(d.srv.StagingPath)
	if staging == "" {
		staging = strings.TrimSpace(defaultBackupPath)
	}
	shareName, _ := winPathToSMB(staging, d.srv.SMBShare)
	session, share, _, err := d.dialSMB(shareName)
	if err != nil {
		return err
	}
	_ = share.Umount()
	_ = session.Logoff()
	return nil
}

func (d *DirectConnector) dialSMB(shareOverride string) (*smb2.Session, *smb2.Share, string, error) {
	smbHost := strings.TrimSpace(d.srv.SMBHost)
	if smbHost == "" {
		smbHost = strings.TrimSpace(d.srv.Host)
	}
	smbPort := d.srv.SMBPort
	if smbPort <= 0 {
		smbPort = 445
	}
	user := d.srv.SMBUser
	if user == "" {
		user = d.srv.SQLUser
	}
	pass := d.secrets.SMBPassword
	if pass == "" {
		pass = d.secrets.SQLPassword
	}
	domain := d.srv.SMBDomain
	if domain == "" && strings.Contains(user, `\`) {
		parts := strings.SplitN(user, `\`, 2)
		domain = parts[0]
		user = parts[1]
	}

	conn, err := net.DialTimeout("tcp", fmt.Sprintf("%s:%d", smbHost, smbPort), 15*time.Second)
	if err != nil {
		return nil, nil, "", fmt.Errorf("dial SMB %s:%d: %w", smbHost, smbPort, err)
	}
	dialer := &smb2.Dialer{
		Initiator: &smb2.NTLMInitiator{
			User:     user,
			Password: pass,
			Domain:   domain,
		},
	}
	session, err := dialer.Dial(conn)
	if err != nil {
		_ = conn.Close()
		return nil, nil, "", fmt.Errorf("SMB2 NTLM auth to %s: %w", smbHost, err)
	}
	shareName := shareOverride
	if shareName == "" {
		shareName = strings.TrimSpace(d.srv.SMBShare)
	}
	if shareName == "" {
		shareName = "C$"
	}
	share, err := session.Mount(shareName)
	if err != nil {
		_ = session.Logoff()
		return nil, nil, "", fmt.Errorf("mount SMB share \\\\%s\\%s: %w", smbHost, shareName, err)
	}
	return session, share, shareName, nil
}

// winPathToSMB derives an SMB share name (e.g. "C$") and relative path when user leaves smb_share empty.
func winPathToSMB(winPath, configuredShare string) (shareName, relPath string) {
	p := strings.TrimSpace(winPath)
	if configuredShare != "" {
		// Trim drive prefix if present and let caller supply relative path if inside share root.
		if len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
			return configuredShare, strings.ReplaceAll(p[3:], `\`, "/")
		}
		return configuredShare, strings.TrimLeft(strings.ReplaceAll(p, `\`, "/"), "/")
	}
	if len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		drive := strings.ToUpper(string(p[0]))
		return drive + "$", strings.TrimLeft(strings.ReplaceAll(p[3:], `\`, "/"), "/")
	}
	return "C$", strings.TrimLeft(strings.ReplaceAll(p, `\`, "/"), "/")
}

func (d *DirectConnector) RunBackup(ctx context.Context, req BackupRequest) (*BackupResult, error) {
	started := time.Now().UTC()
	conn, err := d.openSQL(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	req.progress(JobProgress{Pct: 10, Phase: "connect", Step: "Querying SQL Server edition and backup paths", VerifyStatus: verifyInitial(req.VerifyOnly)})
	var prodVer, edition, bkpPath string
	var engineEd int
	if err := conn.QueryRowContext(ctx, `SELECT CAST(SERVERPROPERTY('ProductVersion') AS NVARCHAR(128)), CAST(SERVERPROPERTY('Edition') AS NVARCHAR(256)), ISNULL(CAST(SERVERPROPERTY('EngineEdition') AS INT), 0), ISNULL(CAST(SERVERPROPERTY('InstanceDefaultBackupPath') AS NVARCHAR(512)), N'')`).
		Scan(&prodVer, &edition, &engineEd, &bkpPath); err != nil {
		return nil, fmt.Errorf("query SQL properties: %w", err)
	}
	vInfo := sqlengine.DetectVersion(prodVer, edition, engineEd)
	sqlAlgo, nasGzip := sqlengine.ResolveCompression(req.CompressionMode, vInfo.Major, vInfo.Edition)

	stagingDir := strings.TrimSpace(d.srv.StagingPath)
	if stagingDir == "" {
		stagingDir = bkpPath
	}
	if stagingDir == "" {
		stagingDir = `C:\Windows\Temp`
	}

	tempFileName := fmt.Sprintf("synosql_%s_%s.bak", req.BackupType, uuid.NewString()[:8])
	useUNC := strings.EqualFold(d.srv.TransferMethod, "unc_push") && strings.TrimSpace(d.srv.UNCPath) != ""
	var sqlDiskPath string
	var localUNCDropPath string

	if useUNC {
		sqlDiskPath = strings.TrimRight(d.srv.UNCPath, `\`) + `\` + tempFileName
		localUNCDropPath = filepath.Join(d.backupRoot, "_unc_staging", tempFileName)
	} else {
		sqlDiskPath = strings.TrimRight(stagingDir, `\`) + `\` + tempFileName
	}

	req.progress(JobProgress{Pct: 20, Phase: "sql_backup", Step: "Running SQL Server BACKUP command", VerifyStatus: verifyInitial(req.VerifyOnly)})
	bkpSQL := sqlengine.BuildBackupSQL(sqlengine.BackupCommandOptions{
		DatabaseName: req.DatabaseName,
		BackupType:   req.BackupType,
		DiskPath:     sqlDiskPath,
		BackupName:   fmt.Sprintf("SynoSQLBackup %s %s", req.DatabaseName, req.BackupType),
		Checksum:     req.Checksum,
		CopyOnly:     req.CopyOnly,
		SQLAlgo:      sqlAlgo,
	})
	req.log("SQL", "Executing T-SQL: %s", bkpSQL)
	if _, err := conn.ExecContext(ctx, bkpSQL); err != nil {
		if sqlAlgo == "ZSTD" && (strings.Contains(strings.ToUpper(err.Error()), "ZSTD") || strings.Contains(strings.ToUpper(err.Error()), "ALGORITHM")) {
			req.log("WARN", "ZSTD syntax rejected by this build, falling back to standard native COMPRESSION...")
			sqlAlgo = "MSZIP"
			bkpSQL = sqlengine.BuildBackupSQL(sqlengine.BackupCommandOptions{
				DatabaseName: req.DatabaseName,
				BackupType:   req.BackupType,
				DiskPath:     sqlDiskPath,
				BackupName:   fmt.Sprintf("SynoSQLBackup %s %s", req.DatabaseName, req.BackupType),
				Checksum:     req.Checksum,
				CopyOnly:     req.CopyOnly,
				SQLAlgo:      sqlAlgo,
			})
			if _, err2 := conn.ExecContext(ctx, bkpSQL); err2 != nil {
				return nil, fmt.Errorf("SQL BACKUP failed: %w", err2)
			}
		} else {
			return nil, fmt.Errorf("SQL BACKUP failed: %w", err)
		}
	}
	req.log("OK", "SQL Server BACKUP completed on staging path %s", sqlDiskPath)

	// Clean up staged Windows temp file via SMB after transfer when using smb_pull.
	var smbSession *smb2.Session
	var smbShare *smb2.Share
	var smbRelPath string
	if !useUNC {
		shareName, rel := winPathToSMB(sqlDiskPath, d.srv.SMBShare)
		smbRelPath = rel
		var sErr error
		smbSession, smbShare, _, sErr = d.dialSMB(shareName)
		if sErr != nil {
			return nil, fmt.Errorf("backup succeeded on SQL Server at %s, but SMB transfer failed: %w", sqlDiskPath, sErr)
		}
		defer func() {
			_ = smbShare.Remove(smbRelPath)
			_ = smbShare.Umount()
			_ = smbSession.Logoff()
		}()
	}

	verified := false
	verifyStatus := "skipped"
	if req.VerifyOnly {
		verifyStatus = "running"
		req.progress(JobProgress{Pct: 48, Phase: "verify", Step: "Running RESTORE VERIFYONLY integrity check", VerifyStatus: "running", VerifyPct: 20})
		vSQL := sqlengine.BuildVerifyOnlySQL(sqlDiskPath, req.Checksum)
		req.log("VERIFY", "Executing: %s", vSQL)
		if _, err := conn.ExecContext(ctx, vSQL); err != nil {
			req.progress(JobProgress{Pct: 50, Phase: "verify", Step: "RESTORE VERIFYONLY failed", VerifyStatus: "failed", VerifyPct: 100})
			return nil, fmt.Errorf("RESTORE VERIFYONLY failed: %w", err)
		}
		verified = true
		verifyStatus = "passed"
		req.progress(JobProgress{Pct: 62, Phase: "verify", Step: "Backup integrity verified", VerifyStatus: "passed", VerifyPct: 100})
		req.log("OK", "RESTORE VERIFYONLY passed — backup set is valid")
	} else {
		req.log("VERIFY", "RESTORE VERIFYONLY skipped by task policy")
	}

	// Capture LSN metadata and logical file layout
	firstLSN, lastLSN, ckptLSN, dbBkpLSN, recModel := "", "", "", "", "FULL"
	compatLevel := vInfo.DefaultCompat
	if rows, err := conn.QueryContext(ctx, sqlengine.BuildHeaderOnlySQL(sqlDiskPath)); err == nil {
		if rows.Next() {
			if vals, err := scanRowAsMap(rows); err == nil {
				firstLSN = fmt.Sprint(vals["FirstLSN"])
				lastLSN = fmt.Sprint(vals["LastLSN"])
				ckptLSN = fmt.Sprint(vals["CheckpointLSN"])
				dbBkpLSN = fmt.Sprint(vals["DatabaseBackupLSN"])
				if rm, ok := vals["RecoveryModel"]; ok && rm != nil {
					recModel = fmt.Sprint(rm)
				}
			}
		}
		_ = rows.Close()
	}

	var logicalFiles []sqlengine.LogicalFile
	if rows, err := conn.QueryContext(ctx, sqlengine.BuildFileListOnlySQL(sqlDiskPath)); err == nil {
		for rows.Next() {
			if vals, err := scanRowAsMap(rows); err == nil {
				logicalFiles = append(logicalFiles, sqlengine.LogicalFile{
					LogicalName:  fmt.Sprint(vals["LogicalName"]),
					PhysicalName: fmt.Sprint(vals["PhysicalName"]),
					Type:         fmt.Sprint(vals["Type"]),
				})
			}
		}
		_ = rows.Close()
	}

	var res *crypto.ArchiveResult
	if useUNC {
		f, err := os.Open(localUNCDropPath)
		if err != nil {
			return nil, fmt.Errorf("UNC push completed at %s, wait/ensure NAS path %s matches share root: %w", sqlDiskPath, localUNCDropPath, err)
		}
		var totalSize int64
		if fi, sErr := f.Stat(); sErr == nil {
			totalSize = fi.Size()
		}
		req.log("STREAM", "Processing UNC backup stream (%d bytes)...", totalSize)
		req.progress(JobProgress{Pct: 66, Phase: "transfer", Step: "Archiving backup on Synology NAS", VerifyStatus: verifyStatus, VerifyPct: 100, BytesTotal: totalSize})
		pr := newProgressReader(f, totalSize, func(done, total, bps int64) {
			pct := 66
			if total > 0 {
				pct = 66 + int(float64(done)/float64(total)*30)
			}
			req.progress(JobProgress{Pct: min(pct, 96), Phase: "transfer", Step: "Archiving backup on Synology NAS", VerifyStatus: verifyStatus, VerifyPct: 100, BytesDone: done, BytesTotal: total, SpeedBps: bps})
		})
		res, err = writeStreamFile(req.DestFilePath, pr, crypto.ArchiveOptions{
			CompressGzip: nasGzip,
			EncryptAES:   req.EncryptAES,
			Passphrase:   req.Passphrase,
		})
		_ = f.Close()
		_ = os.Remove(localUNCDropPath)
		if err != nil {
			return nil, err
		}
	} else {
		rf, err := smbShare.Open(smbRelPath)
		if err != nil {
			return nil, fmt.Errorf("open staged SMB file %s: %w", smbRelPath, err)
		}
		var totalSize int64
		if fi, sErr := rf.Stat(); sErr == nil {
			totalSize = fi.Size()
		}
		req.log("STREAM", "Streaming backup over SMB2/3 (%d bytes)...", totalSize)
		req.progress(JobProgress{Pct: 66, Phase: "transfer", Step: "Streaming backup over SMB2/3 to Synology NAS", VerifyStatus: verifyStatus, VerifyPct: 100, BytesTotal: totalSize})
		pr := newProgressReader(rf, totalSize, func(done, total, bps int64) {
			pct := 66
			if total > 0 {
				pct = 66 + int(float64(done)/float64(total)*30)
			}
			req.progress(JobProgress{Pct: min(pct, 96), Phase: "transfer", Step: "Streaming backup over SMB2/3 to Synology NAS", VerifyStatus: verifyStatus, VerifyPct: 100, BytesDone: done, BytesTotal: total, SpeedBps: bps})
		})
		res, err = writeStreamFile(req.DestFilePath, pr, crypto.ArchiveOptions{
			CompressGzip: nasGzip,
			EncryptAES:   req.EncryptAES,
			Passphrase:   req.Passphrase,
		})
		_ = rf.Close()
		if err != nil {
			return nil, err
		}
	}

	req.progress(JobProgress{Pct: 98, Phase: "finalize", Step: "Finalizing backup catalog & SHA-256", VerifyStatus: verifyStatus, VerifyPct: 100, BytesDone: res.StoredBytes, BytesTotal: res.SourceBytes})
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
		FirstLSN:        firstLSN,
		LastLSN:         lastLSN,
		CheckpointLSN:   ckptLSN,
		DatabaseBkpLSN:  dbBkpLSN,
		RecoveryModel:   recModel,
		CompatLevel:     compatLevel,
		LogicalFiles:    logicalFiles,
		StartedAt:       started,
		CompletedAt:     time.Now().UTC(),
	}, nil
}

func verifyInitial(enabled bool) string {
	if enabled {
		return "pending"
	}
	return "skipped"
}

func (d *DirectConnector) RunRestore(ctx context.Context, req RestoreRequest) (*RestoreResult, error) {
	conn, err := d.openSQL(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	var bkpPath string
	_ = conn.QueryRowContext(ctx, `SELECT ISNULL(CAST(SERVERPROPERTY('InstanceDefaultBackupPath') AS NVARCHAR(512)), N'')`).Scan(&bkpPath)
	stagingDir := strings.TrimSpace(d.srv.StagingPath)
	if stagingDir == "" {
		stagingDir = bkpPath
	}
	if stagingDir == "" {
		stagingDir = `C:\Windows\Temp`
	}

	shareName, _ := winPathToSMB(stagingDir, d.srv.SMBShare)
	smbSession, smbShare, _, err := d.dialSMB(shareName)
	if err != nil {
		return nil, fmt.Errorf("connect SMB for restore staging: %w", err)
	}
	defer func() {
		_ = smbShare.Umount()
		_ = smbSession.Logoff()
	}()

	var cleanupRel []string
	defer func() {
		for _, r := range cleanupRel {
			_ = smbShare.Remove(r)
		}
	}()

	var steps []sqlengine.RestoreStep
	for i, src := range req.Chain {
		if req.Progressf != nil {
			pct := 10 + int(float64(i)/float64(max(len(req.Chain), 1))*50)
			req.Progressf(pct, fmt.Sprintf("Uploading step %d/%d (%s) to Windows SQL Server", i+1, len(req.Chain), src.Record.BackupType), 0)
		}
		tmpName := fmt.Sprintf("synosql_rst_%d_%s.bak", i+1, uuid.NewString()[:6])
		winPath := strings.TrimRight(stagingDir, `\`) + `\` + tmpName
		_, rel := winPathToSMB(winPath, d.srv.SMBShare)
		cleanupRel = append(cleanupRel, rel)

		rf, err := smbShare.Create(rel)
		if err != nil {
			return nil, fmt.Errorf("create staged SMB restore file %s: %w", rel, err)
		}
		localF, err := os.Open(src.Record.FilePath)
		if err != nil {
			_ = rf.Close()
			return nil, fmt.Errorf("open backup archive %s: %w", src.Record.FilePath, err)
		}
		nasGzip := src.Record.CompressionAlgo == "GZIP"
		_, extErr := crypto.StreamExtract(rf, localF, src.Record.Encrypted, nasGzip, src.Passphrase)
		_ = localF.Close()
		_ = rf.Close()
		if extErr != nil {
			return nil, fmt.Errorf("decrypt/stream %s: %w", src.Record.FileName, extErr)
		}
		steps = append(steps, sqlengine.RestoreStep{
			BackupType: src.Record.BackupType,
			DiskPath:   winPath,
			FileNumber: 1,
		})
	}

	tailPath := ""
	if req.TailLogBackup {
		tailPath = strings.TrimRight(stagingDir, `\`) + `\synosql_taillog_` + uuid.NewString()[:6] + `.trn`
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

	for i, stmt := range stmts {
		if req.Logf != nil {
			req.Logf("Executing T-SQL: %s", stmt)
		}
		if req.Progressf != nil {
			pct := 65 + int(float64(i)/float64(max(len(stmts), 1))*30)
			req.Progressf(pct, fmt.Sprintf("Applying restore statement %d/%d", i+1, len(stmts)), 0)
		}
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			return nil, fmt.Errorf("RESTORE step failed (%s): %w", stmt, err)
		}
	}

	if req.Progressf != nil {
		req.Progressf(100, "Restore complete", 0)
	}
	return &RestoreResult{
		ExecutedSQL: stmts,
		Summary:     fmt.Sprintf("Restored [%s] via %d step(s) onto %s", req.TargetDB, len(steps), d.srv.Name),
	}, nil
}

func scanRowAsMap(rows *sql.Rows) (map[string]any, error) {
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return nil, err
	}
	out := make(map[string]any, len(cols))
	for i, col := range cols {
		if b, ok := vals[i].([]byte); ok {
			out[col] = string(b)
		} else {
			out[col] = vals[i]
		}
	}
	return out, nil
}
