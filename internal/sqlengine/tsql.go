package sqlengine

import (
	"fmt"
	"path"
	"strings"
	"time"
)

// LogicalFile describes a database data/log file returned by RESTORE FILELISTONLY.
type LogicalFile struct {
	LogicalName  string `json:"logical_name"`
	PhysicalName string `json:"physical_name"`
	Type         string `json:"type"` // "D" (data), "L" (log), "F" (fulltext), "S" (filestream)
	Size         int64  `json:"size"`
}

// FileMove maps a logical database file name to its target physical path on Windows.
type FileMove struct {
	LogicalName string `json:"logical_name"`
	TargetPath  string `json:"target_path"`
	Type        string `json:"type"`
}

// BackupCommandOptions describes options for generating a BACKUP DATABASE / LOG statement.
type BackupCommandOptions struct {
	DatabaseName string
	BackupType   string // "FULL", "DIFF", "LOG"
	DiskPath     string
	BackupName   string
	Checksum     bool
	CopyOnly     bool
	SQLAlgo      string // "", "MSZIP", "ZSTD"
}

// RestoreStep describes one file in a multi-step restore sequence.
type RestoreStep struct {
	BackupType string
	DiskPath   string
	FileNumber int
}

// RestorePlanOptions describes options for generating a full RESTORE T-SQL plan.
type RestorePlanOptions struct {
	TargetDB      string
	Overwrite     bool
	SingleUser    bool
	TailLogBackup bool
	TailLogPath   string
	Steps         []RestoreStep
	FileMoves     []FileMove
	StopAt        *time.Time
}

// QuoteBracket safely quotes a SQL Server identifier using bracket escaping.
func QuoteBracket(ident string) string {
	return "[" + strings.ReplaceAll(ident, "]", "]]") + "]"
}

// QuoteNVarchar safely quotes a SQL Server Unicode string literal.
func QuoteNVarchar(val string) string {
	return "N'" + strings.ReplaceAll(val, "'", "''") + "'"
}

// BuildDiscoverySQL returns instance properties and all databases with size, recovery model, and last backups.
func BuildDiscoverySQL() string {
	return `
SELECT
  CAST(SERVERPROPERTY('ProductVersion') AS NVARCHAR(128)) AS product_version,
  CAST(SERVERPROPERTY('ProductMajorVersion') AS NVARCHAR(32)) AS major_version,
  CAST(SERVERPROPERTY('Edition') AS NVARCHAR(256)) AS edition,
  ISNULL(CAST(SERVERPROPERTY('EngineEdition') AS INT), 0) AS engine_edition,
  ISNULL(CAST(SERVERPROPERTY('InstanceDefaultDataPath') AS NVARCHAR(512)), N'') AS default_data_path,
  ISNULL(CAST(SERVERPROPERTY('InstanceDefaultLogPath') AS NVARCHAR(512)), N'') AS default_log_path,
  ISNULL(CAST(SERVERPROPERTY('InstanceDefaultBackupPath') AS NVARCHAR(512)), N'') AS default_backup_path;

WITH db_sizes AS (
  SELECT database_id, CAST(SUM(size) * 8.0 / 1024.0 AS FLOAT) AS size_mb
  FROM sys.master_files
  GROUP BY database_id
),
last_bkp AS (
  SELECT
    database_name,
    MAX(CASE WHEN type = 'D' AND is_copy_only = 0 THEN backup_finish_date END) AS last_full,
    MAX(CASE WHEN type = 'I' THEN backup_finish_date END) AS last_diff,
    MAX(CASE WHEN type = 'L' THEN backup_finish_date END) AS last_log
  FROM msdb.dbo.backupset
  GROUP BY database_name
)
SELECT
  d.name,
  d.recovery_model_desc,
  d.compatibility_level,
  ISNULL(s.size_mb, 0) AS size_mb,
  d.state_desc,
  CASE WHEN d.database_id <= 4 THEN 1 ELSE 0 END AS is_system,
  b.last_full,
  b.last_diff,
  b.last_log
FROM sys.databases d
LEFT JOIN db_sizes s ON s.database_id = d.database_id
LEFT JOIN last_bkp b ON b.database_name = d.name
WHERE d.name <> N'tempdb'
ORDER BY is_system ASC, d.name ASC;`
}

// BuildBackupSQL builds a safe BACKUP DATABASE / LOG T-SQL command for SQL Server 2016–2025.
func BuildBackupSQL(opts BackupCommandOptions) string {
	btype := strings.ToUpper(strings.TrimSpace(opts.BackupType))
	stmt := "BACKUP DATABASE"
	if btype == "LOG" {
		stmt = "BACKUP LOG"
	}

	var withParts []string
	if btype == "DIFF" {
		withParts = append(withParts, "DIFFERENTIAL")
	}
	if opts.CopyOnly && btype != "DIFF" {
		withParts = append(withParts, "COPY_ONLY")
	}
	withParts = append(withParts, "INIT", "FORMAT")
	if opts.Checksum {
		withParts = append(withParts, "CHECKSUM")
	}
	if opts.SQLAlgo == "ZSTD" {
		withParts = append(withParts, "COMPRESSION (ALGORITHM = ZSTD)")
	} else if opts.SQLAlgo == "MSZIP" {
		withParts = append(withParts, "COMPRESSION")
	} else if opts.SQLAlgo == "NO_COMPRESSION" {
		withParts = append(withParts, "NO_COMPRESSION")
	}
	if opts.BackupName != "" {
		withParts = append(withParts, "NAME = "+QuoteNVarchar(opts.BackupName))
	}
	withParts = append(withParts, "STATS = 10")

	return fmt.Sprintf("%s %s TO DISK = %s WITH %s;",
		stmt,
		QuoteBracket(opts.DatabaseName),
		QuoteNVarchar(opts.DiskPath),
		strings.Join(withParts, ", "),
	)
}

// BuildVerifyOnlySQL builds RESTORE VERIFYONLY to validate backup readability and checksums.
func BuildVerifyOnlySQL(diskPath string, checksum bool) string {
	if checksum {
		return fmt.Sprintf("RESTORE VERIFYONLY FROM DISK = %s WITH CHECKSUM, STATS = 10;", QuoteNVarchar(diskPath))
	}
	return fmt.Sprintf("RESTORE VERIFYONLY FROM DISK = %s WITH STATS = 10;", QuoteNVarchar(diskPath))
}

// BuildFileListOnlySQL builds RESTORE FILELISTONLY for extracting logical/physical file layout.
func BuildFileListOnlySQL(diskPath string) string {
	return fmt.Sprintf("RESTORE FILELISTONLY FROM DISK = %s;", QuoteNVarchar(diskPath))
}

// BuildHeaderOnlySQL builds RESTORE HEADERONLY for extracting LSN chain metadata.
func BuildHeaderOnlySQL(diskPath string) string {
	return fmt.Sprintf("RESTORE HEADERONLY FROM DISK = %s;", QuoteNVarchar(diskPath))
}

// SuggestFileMoves generates automatic Windows physical file paths when restoring
// a database under a new name or onto another SQL Server instance.
func SuggestFileMoves(files []LogicalFile, targetDB, defaultDataDir, defaultLogDir string) []FileMove {
	dataDir := normalizeWinDir(defaultDataDir)
	if dataDir == "" {
		dataDir = `C:\Program Files\Microsoft SQL Server\MSSQL\DATA`
	}
	logDir := normalizeWinDir(defaultLogDir)
	if logDir == "" {
		logDir = dataDir
	}

	safeDB := sanitizeFileName(targetDB)
	moves := make([]FileMove, 0, len(files))
	dataIdx := 0
	logIdx := 0

	for _, f := range files {
		ext := strings.ToLower(path.Ext(strings.ReplaceAll(f.PhysicalName, `\`, "/")))
		var target string
		switch strings.ToUpper(f.Type) {
		case "L":
			if ext == "" {
				ext = ".ldf"
			}
			if logIdx == 0 {
				target = fmt.Sprintf(`%s\%s_log%s`, logDir, safeDB, ext)
			} else {
				target = fmt.Sprintf(`%s\%s_log_%d%s`, logDir, safeDB, logIdx+1, ext)
			}
			logIdx++
		case "S":
			target = fmt.Sprintf(`%s\%s_fs_%d`, dataDir, safeDB, dataIdx+1)
			dataIdx++
		default:
			if ext == "" {
				if dataIdx == 0 {
					ext = ".mdf"
				} else {
					ext = ".ndf"
				}
			}
			if dataIdx == 0 {
				target = fmt.Sprintf(`%s\%s%s`, dataDir, safeDB, ext)
			} else {
				target = fmt.Sprintf(`%s\%s_%d%s`, dataDir, safeDB, dataIdx+1, ext)
			}
			dataIdx++
		}
		moves = append(moves, FileMove{
			LogicalName: f.LogicalName,
			TargetPath:  target,
			Type:        f.Type,
		})
	}
	return moves
}

// BuildRestorePlanSQL builds the ordered list of T-SQL statements for restoring
// a Full + optional Diff + ordered Log chain (including STOPAT Point-in-Time).
func BuildRestorePlanSQL(opts RestorePlanOptions) []string {
	var stmts []string
	targetQuoted := QuoteBracket(opts.TargetDB)
	targetLit := QuoteNVarchar(opts.TargetDB)

	if opts.Overwrite && opts.TailLogBackup && opts.TailLogPath != "" {
		stmts = append(stmts, fmt.Sprintf(
			"IF DB_ID(%s) IS NOT NULL AND EXISTS (SELECT 1 FROM sys.databases WHERE name = %s AND recovery_model_desc <> N'SIMPLE' AND state_desc = N'ONLINE') BACKUP LOG %s TO DISK = %s WITH NORECOVERY, NO_TRUNCATE, INIT;",
			targetLit, targetLit, targetQuoted, QuoteNVarchar(opts.TailLogPath),
		))
	}

	if opts.Overwrite && opts.SingleUser {
		stmts = append(stmts, fmt.Sprintf(
			"IF DB_ID(%s) IS NOT NULL ALTER DATABASE %s SET SINGLE_USER WITH ROLLBACK IMMEDIATE;",
			targetLit, targetQuoted,
		))
	}

	for i, step := range opts.Steps {
		isLast := i == len(opts.Steps)-1
		fileNum := step.FileNumber
		if fileNum <= 0 {
			fileNum = 1
		}
		btype := strings.ToUpper(step.BackupType)

		var withParts []string
		withParts = append(withParts, fmt.Sprintf("FILE = %d", fileNum))

		if btype == "FULL" {
			for _, mv := range opts.FileMoves {
				if mv.LogicalName != "" && mv.TargetPath != "" {
					withParts = append(withParts, fmt.Sprintf("MOVE %s TO %s", QuoteNVarchar(mv.LogicalName), QuoteNVarchar(mv.TargetPath)))
				}
			}
			if opts.Overwrite || len(opts.FileMoves) > 0 {
				withParts = append(withParts, "REPLACE")
			}
		}

		if isLast {
			withParts = append(withParts, "RECOVERY")
			if btype == "LOG" && opts.StopAt != nil {
				withParts = append(withParts, "STOPAT = "+QuoteNVarchar(opts.StopAt.UTC().Format("2006-01-02T15:04:05")))
			}
		} else {
			withParts = append(withParts, "NORECOVERY")
		}
		withParts = append(withParts, "STATS = 10")

		verb := "RESTORE DATABASE"
		if btype == "LOG" {
			verb = "RESTORE LOG"
		}
		stmts = append(stmts, fmt.Sprintf("%s %s FROM DISK = %s WITH %s;",
			verb, targetQuoted, QuoteNVarchar(step.DiskPath), strings.Join(withParts, ", "),
		))
	}

	if opts.Overwrite && opts.SingleUser {
		stmts = append(stmts, fmt.Sprintf(
			"IF DB_ID(%s) IS NOT NULL ALTER DATABASE %s SET MULTI_USER;",
			targetLit, targetQuoted,
		))
	}
	return stmts
}

func normalizeWinDir(p string) string {
	p = strings.TrimSpace(p)
	p = strings.TrimRight(p, `\/`)
	return p
}

func sanitizeFileName(name string) string {
	replacer := strings.NewReplacer(
		`\`, "_", "/", "_", ":", "_", "*", "_", "?", "_",
		`"`, "_", "<", "_", ">", "_", "|", "_", " ", "_",
	)
	out := replacer.Replace(strings.TrimSpace(name))
	if out == "" {
		return "restored_db"
	}
	return out
}
