package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

// Store wraps a pure-Go SQLite database for Active SQL Backup metadata.
type Store struct {
	db *sql.DB
}

// Server represents a Windows Server VM / SQL Server instance configured for backup.
type Server struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	ConnectionMode  string `json:"connection_mode"` // direct_network | esxi_guest | demo_lab
	Host            string `json:"host"`
	SQLPort         int    `json:"sql_port"`
	SQLInstance     string `json:"sql_instance"`
	SQLAuthType     string `json:"sql_auth_type"` // sql | windows
	SQLUser         string `json:"sql_user"`
	SQLPasswordEnc  string `json:"-"`
	HasSQLPassword  bool   `json:"has_sql_password"`
	TrustCert       bool   `json:"trust_cert"`
	TransferMethod  string `json:"transfer_method"` // smb_pull | unc_push | esxi_tools
	SMBHost         string `json:"smb_host"`
	SMBPort         int    `json:"smb_port"`
	SMBShare        string `json:"smb_share"`
	SMBUser         string `json:"smb_user"`
	SMBPasswordEnc  string `json:"-"`
	HasSMBPassword  bool   `json:"has_smb_password"`
	SMBDomain       string `json:"smb_domain"`
	UNCPath         string `json:"unc_path"`
	StagingPath     string `json:"staging_path"`
	ESXiHost        string `json:"esxi_host"`
	ESXiUser        string `json:"esxi_user"`
	ESXiPasswordEnc string `json:"-"`
	HasESXiPassword bool   `json:"has_esxi_password"`
	ESXiInsecure    bool   `json:"esxi_insecure"`
	VMMoRef         string `json:"vm_moref"`
	VMName          string `json:"vm_name"`
	GuestUser       string `json:"guest_user"`
	GuestPassEnc    string `json:"-"`
	HasGuestPass    bool   `json:"has_guest_password"`
	SQLVersionName  string `json:"sql_version_name"`
	SQLMajorVersion int    `json:"sql_major_version"`
	SQLBuild        string `json:"sql_build"`
	SQLEdition      string `json:"sql_edition"`
	DefaultDataPath string `json:"default_data_path"`
	DefaultLogPath  string `json:"default_log_path"`
	DefaultBkpPath  string `json:"default_backup_path"`
	Status          string `json:"status"` // online | warning | error | pending
	LastError       string `json:"last_error"`
	LastCheckedAt   string `json:"last_checked_at"`
	CreatedAt       string `json:"created_at"`
	DatabaseCount   int    `json:"database_count"`
}

// DatabaseInfo describes a discovered SQL Server database on a Server.
type DatabaseInfo struct {
	ID                 string  `json:"id"`
	ServerID           string  `json:"server_id"`
	Name               string  `json:"name"`
	RecoveryModel      string  `json:"recovery_model"`
	CompatibilityLevel int     `json:"compatibility_level"`
	SizeMB             float64 `json:"size_mb"`
	StateDesc          string  `json:"state_desc"`
	IsSystem           bool    `json:"is_system"`
	DefaultDataPath    string  `json:"default_data_path"`
	DefaultLogPath     string  `json:"default_log_path"`
	LastFullAt         string  `json:"last_full_at"`
	LastDiffAt         string  `json:"last_diff_at"`
	LastLogAt          string  `json:"last_log_at"`
	UpdatedAt          string  `json:"updated_at"`
}

// ScheduleConfig describes when a Full, Differential, or Transaction Log backup runs.
type ScheduleConfig struct {
	Mode            string `json:"mode"`             // manual | daily | weekly | interval_hours | interval_minutes
	Time            string `json:"time,omitempty"`   // "HH:MM"
	Days            []int  `json:"days,omitempty"`   // 0=Sun..6=Sat
	IntervalMinutes int    `json:"interval_minutes"` // for interval_minutes / interval_hours
}

// BackupTask defines a configurable SQL backup policy.
type BackupTask struct {
	ID                      string         `json:"id"`
	Name                    string         `json:"name"`
	ServerID                string         `json:"server_id"`
	ServerName              string         `json:"server_name"`
	DatabaseSelection       string         `json:"database_selection"` // selected | all_user
	SelectedDatabases       []string       `json:"selected_databases"`
	Enabled                 bool           `json:"enabled"`
	FullSchedule            ScheduleConfig `json:"full_schedule"`
	DiffEnabled             bool           `json:"diff_enabled"`
	DiffSchedule            ScheduleConfig `json:"diff_schedule"`
	LogEnabled              bool           `json:"log_enabled"`
	LogSchedule             ScheduleConfig `json:"log_schedule"`
	Checksum                bool           `json:"checksum"`
	VerifyOnly              bool           `json:"verify_only"`
	CopyOnly                bool           `json:"copy_only"`
	CompressionMode         string         `json:"compression_mode"` // auto_smart | sql_native | nas_gzip | none
	EncryptionEnabled       bool           `json:"encryption_enabled"`
	EncryptionPassphraseEnc string         `json:"-"`
	HasEncryptionKey        bool           `json:"has_encryption_key"`
	RetentionMode           string         `json:"retention_mode"` // chains | gfs
	RetentionChains         int            `json:"retention_chains"`
	RetentionDaily          int            `json:"retention_daily"`
	RetentionWeekly         int            `json:"retention_weekly"`
	RetentionMonthly        int            `json:"retention_monthly"`
	NotifyOnFailure         bool           `json:"notify_on_failure"`
	NotifyOnSuccess         bool           `json:"notify_on_success"`
	LastFullRunAt           string         `json:"last_full_run_at"`
	LastDiffRunAt           string         `json:"last_diff_run_at"`
	LastLogRunAt            string         `json:"last_log_run_at"`
	CreatedAt               string         `json:"created_at"`
}

// BackupRecord represents one completed/deleted backup file stored on Synology.
type BackupRecord struct {
	ID                 string `json:"id"`
	TaskID             string `json:"task_id"`
	JobID              string `json:"job_id"`
	ServerID           string `json:"server_id"`
	ServerName         string `json:"server_name"`
	DatabaseName       string `json:"database_name"`
	BackupType         string `json:"backup_type"` // FULL | DIFF | LOG
	ChainID            string `json:"chain_id"`
	SQLMajorVersion    int    `json:"sql_major_version"`
	SQLVersionName     string `json:"sql_version_name"`
	CompatibilityLevel int    `json:"compatibility_level"`
	RecoveryModel      string `json:"recovery_model"`
	FirstLSN           string `json:"first_lsn"`
	LastLSN            string `json:"last_lsn"`
	CheckpointLSN      string `json:"checkpoint_lsn"`
	DatabaseBackupLSN  string `json:"database_backup_lsn"`
	StartedAt          string `json:"started_at"`
	CompletedAt        string `json:"completed_at"`
	FilePath           string `json:"file_path"`
	FileName           string `json:"file_name"`
	SourceSizeBytes    int64  `json:"source_size_bytes"`
	StoredSizeBytes    int64  `json:"stored_size_bytes"`
	SHA256             string `json:"sha256"`
	Compressed         bool   `json:"compressed"`
	CompressionAlgo    string `json:"compression_algo"` // ZSTD | MSZIP | GZIP | NONE
	Encrypted          bool   `json:"encrypted"`
	Verified           bool   `json:"verified"`
	CopyOnly           bool   `json:"copy_only"`
	LogicalFilesJSON   string `json:"logical_files_json"`
	Status             string `json:"status"` // completed | deleted | failed
	Pinned             bool   `json:"pinned"`
}

// Job tracks live execution progress and logs for Backup, Restore, Verify, and Retention operations.
type Job struct {
	ID               string `json:"id"`
	JobType          string `json:"job_type"` // BACKUP | RESTORE | VERIFY | RETENTION
	TaskID           string `json:"task_id"`
	ServerID         string `json:"server_id"`
	ServerName       string `json:"server_name"`
	DatabaseName     string `json:"database_name"`
	BackupType       string `json:"backup_type"`
	Status           string `json:"status"` // running | completed | warning | failed
	ProgressPct      int    `json:"progress_pct"`
	CurrentStep      string `json:"current_step"`
	BytesTransferred int64  `json:"bytes_transferred"`
	BytesTotal       int64  `json:"bytes_total"`
	SpeedBps         int64  `json:"speed_bps"`
	Phase            string `json:"phase"`         // queued | connect | sql_backup | verify | transfer | finalize | done
	VerifyStatus     string `json:"verify_status"` // pending | running | passed | skipped | failed
	VerifyPct        int    `json:"verify_pct"`
	Summary          string `json:"summary"`
	ErrorMessage     string `json:"error_message"`
	LogsText         string `json:"logs_text"`
	StartedAt        string `json:"started_at"`
	CompletedAt      string `json:"completed_at"`
}

// Open initializes the SQLite database inside dataDir and runs schema migrations.
func Open(dataDir string) (*Store, error) {
	dbPath := filepath.Join(dataDir, "synosqlbackup.db")
	sqlDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", dbPath, err)
	}
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
	}
	for _, p := range pragmas {
		if _, err := sqlDB.Exec(p); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("apply pragma %s: %w", p, err)
		}
	}

	s := &Store{db: sqlDB}
	if err := s.migrate(); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the underlying database connection.
func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS servers (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  connection_mode TEXT NOT NULL,
  host TEXT DEFAULT '',
  sql_port INTEGER DEFAULT 1433,
  sql_instance TEXT DEFAULT '',
  sql_auth_type TEXT DEFAULT 'sql',
  sql_user TEXT DEFAULT '',
  sql_password_enc TEXT DEFAULT '',
  trust_cert INTEGER DEFAULT 1,
  transfer_method TEXT DEFAULT 'smb_pull',
  smb_host TEXT DEFAULT '',
  smb_port INTEGER DEFAULT 445,
  smb_share TEXT DEFAULT '',
  smb_user TEXT DEFAULT '',
  smb_password_enc TEXT DEFAULT '',
  smb_domain TEXT DEFAULT '',
  unc_path TEXT DEFAULT '',
  staging_path TEXT DEFAULT '',
  esxi_host TEXT DEFAULT '',
  esxi_user TEXT DEFAULT '',
  esxi_password_enc TEXT DEFAULT '',
  esxi_insecure INTEGER DEFAULT 1,
  vm_moref TEXT DEFAULT '',
  vm_name TEXT DEFAULT '',
  guest_user TEXT DEFAULT '',
  guest_password_enc TEXT DEFAULT '',
  sql_version_name TEXT DEFAULT '',
  sql_major_version INTEGER DEFAULT 0,
  sql_build TEXT DEFAULT '',
  sql_edition TEXT DEFAULT '',
  default_data_path TEXT DEFAULT '',
  default_log_path TEXT DEFAULT '',
  default_backup_path TEXT DEFAULT '',
  status TEXT DEFAULT 'pending',
  last_error TEXT DEFAULT '',
  last_checked_at TEXT DEFAULT '',
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS databases (
  id TEXT PRIMARY KEY,
  server_id TEXT NOT NULL,
  name TEXT NOT NULL,
  recovery_model TEXT DEFAULT 'FULL',
  compatibility_level INTEGER DEFAULT 0,
  size_mb REAL DEFAULT 0,
  state_desc TEXT DEFAULT 'ONLINE',
  is_system INTEGER DEFAULT 0,
  default_data_path TEXT DEFAULT '',
  default_log_path TEXT DEFAULT '',
  last_full_at TEXT DEFAULT '',
  last_diff_at TEXT DEFAULT '',
  last_log_at TEXT DEFAULT '',
  updated_at TEXT NOT NULL,
  UNIQUE(server_id, name),
  FOREIGN KEY(server_id) REFERENCES servers(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS backup_tasks (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  server_id TEXT NOT NULL,
  database_selection TEXT NOT NULL DEFAULT 'selected',
  selected_databases_json TEXT NOT NULL DEFAULT '[]',
  enabled INTEGER NOT NULL DEFAULT 1,
  full_schedule_json TEXT NOT NULL DEFAULT '{}',
  diff_enabled INTEGER NOT NULL DEFAULT 0,
  diff_schedule_json TEXT NOT NULL DEFAULT '{}',
  log_enabled INTEGER NOT NULL DEFAULT 0,
  log_schedule_json TEXT NOT NULL DEFAULT '{}',
  checksum INTEGER NOT NULL DEFAULT 1,
  verify_only INTEGER NOT NULL DEFAULT 1,
  copy_only INTEGER NOT NULL DEFAULT 0,
  compression_mode TEXT NOT NULL DEFAULT 'auto_smart',
  encryption_enabled INTEGER NOT NULL DEFAULT 0,
  encryption_passphrase_enc TEXT DEFAULT '',
  retention_mode TEXT NOT NULL DEFAULT 'chains',
  retention_chains INTEGER NOT NULL DEFAULT 7,
  retention_daily INTEGER NOT NULL DEFAULT 7,
  retention_weekly INTEGER NOT NULL DEFAULT 4,
  retention_monthly INTEGER NOT NULL DEFAULT 3,
  notify_on_failure INTEGER NOT NULL DEFAULT 1,
  notify_on_success INTEGER NOT NULL DEFAULT 0,
  last_full_run_at TEXT DEFAULT '',
  last_diff_run_at TEXT DEFAULT '',
  last_log_run_at TEXT DEFAULT '',
  created_at TEXT NOT NULL,
  FOREIGN KEY(server_id) REFERENCES servers(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS backup_records (
  id TEXT PRIMARY KEY,
  task_id TEXT DEFAULT '',
  job_id TEXT DEFAULT '',
  server_id TEXT NOT NULL,
  server_name TEXT NOT NULL,
  database_name TEXT NOT NULL,
  backup_type TEXT NOT NULL,
  chain_id TEXT NOT NULL,
  sql_major_version INTEGER DEFAULT 0,
  sql_version_name TEXT DEFAULT '',
  compatibility_level INTEGER DEFAULT 0,
  recovery_model TEXT DEFAULT '',
  first_lsn TEXT DEFAULT '',
  last_lsn TEXT DEFAULT '',
  checkpoint_lsn TEXT DEFAULT '',
  database_backup_lsn TEXT DEFAULT '',
  started_at TEXT NOT NULL,
  completed_at TEXT NOT NULL,
  file_path TEXT NOT NULL,
  file_name TEXT NOT NULL,
  source_size_bytes INTEGER DEFAULT 0,
  stored_size_bytes INTEGER DEFAULT 0,
  sha256 TEXT DEFAULT '',
  compressed INTEGER DEFAULT 0,
  compression_algo TEXT DEFAULT 'NONE',
  encrypted INTEGER DEFAULT 0,
  verified INTEGER DEFAULT 0,
  copy_only INTEGER DEFAULT 0,
  logical_files_json TEXT DEFAULT '[]',
  status TEXT NOT NULL DEFAULT 'completed',
  pinned INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_backup_records_srv_db ON backup_records(server_id, database_name, completed_at);
CREATE INDEX IF NOT EXISTS idx_backup_records_chain ON backup_records(chain_id);

CREATE TABLE IF NOT EXISTS jobs (
  id TEXT PRIMARY KEY,
  job_type TEXT NOT NULL,
  task_id TEXT DEFAULT '',
  server_id TEXT DEFAULT '',
  server_name TEXT DEFAULT '',
  database_name TEXT DEFAULT '',
  backup_type TEXT DEFAULT '',
  status TEXT NOT NULL,
  progress_pct INTEGER DEFAULT 0,
  current_step TEXT DEFAULT '',
  bytes_transferred INTEGER DEFAULT 0,
  bytes_total INTEGER DEFAULT 0,
  speed_bps INTEGER DEFAULT 0,
  phase TEXT DEFAULT '',
  verify_status TEXT DEFAULT '',
  verify_pct INTEGER DEFAULT 0,
  summary TEXT DEFAULT '',
  error_message TEXT DEFAULT '',
  logs_text TEXT DEFAULT '',
  started_at TEXT NOT NULL,
  completed_at TEXT DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_jobs_started_at ON jobs(started_at DESC);

CREATE TABLE IF NOT EXISTS settings (
  key TEXT PRIMARY KEY,
  value_json TEXT NOT NULL
);
`
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("migrate schema: %w", err)
	}
	alterStmts := []string{
		"ALTER TABLE jobs ADD COLUMN phase TEXT DEFAULT ''",
		"ALTER TABLE jobs ADD COLUMN verify_status TEXT DEFAULT ''",
		"ALTER TABLE jobs ADD COLUMN verify_pct INTEGER DEFAULT 0",
		"ALTER TABLE jobs ADD COLUMN bytes_total INTEGER DEFAULT 0",
		"ALTER TABLE jobs ADD COLUMN speed_bps INTEGER DEFAULT 0",
	}
	for _, stmt := range alterStmts {
		if _, err := s.db.Exec(stmt); err != nil {
			if !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
				return fmt.Errorf("alter jobs schema (%s): %w", stmt, err)
			}
		}
	}
	return nil
}

func nowISO() string { return time.Now().UTC().Format(time.RFC3339) }
func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ---------- Servers ----------

func (s *Store) CreateServer(srv *Server) error {
	if srv.ID == "" {
		srv.ID = "srv-" + uuid.NewString()[:8]
	}
	if srv.CreatedAt == "" {
		srv.CreatedAt = nowISO()
	}
	if srv.SQLPort <= 0 {
		srv.SQLPort = 1433
	}
	if srv.SMBPort <= 0 {
		srv.SMBPort = 445
	}
	if srv.Status == "" {
		srv.Status = "pending"
	}
	_, err := s.db.Exec(`
INSERT INTO servers (
  id, name, connection_mode, host, sql_port, sql_instance, sql_auth_type, sql_user, sql_password_enc, trust_cert,
  transfer_method, smb_host, smb_port, smb_share, smb_user, smb_password_enc, smb_domain, unc_path, staging_path,
  esxi_host, esxi_user, esxi_password_enc, esxi_insecure, vm_moref, vm_name, guest_user, guest_password_enc,
  sql_version_name, sql_major_version, sql_build, sql_edition, default_data_path, default_log_path, default_backup_path,
  status, last_error, last_checked_at, created_at
) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		srv.ID, srv.Name, srv.ConnectionMode, srv.Host, srv.SQLPort, srv.SQLInstance, srv.SQLAuthType, srv.SQLUser, srv.SQLPasswordEnc, boolInt(srv.TrustCert),
		srv.TransferMethod, srv.SMBHost, srv.SMBPort, srv.SMBShare, srv.SMBUser, srv.SMBPasswordEnc, srv.SMBDomain, srv.UNCPath, srv.StagingPath,
		srv.ESXiHost, srv.ESXiUser, srv.ESXiPasswordEnc, boolInt(srv.ESXiInsecure), srv.VMMoRef, srv.VMName, srv.GuestUser, srv.GuestPassEnc,
		srv.SQLVersionName, srv.SQLMajorVersion, srv.SQLBuild, srv.SQLEdition, srv.DefaultDataPath, srv.DefaultLogPath, srv.DefaultBkpPath,
		srv.Status, srv.LastError, srv.LastCheckedAt, srv.CreatedAt,
	)
	return err
}

func (s *Store) UpdateServer(srv *Server) error {
	_, err := s.db.Exec(`
UPDATE servers SET
  name=?, connection_mode=?, host=?, sql_port=?, sql_instance=?, sql_auth_type=?, sql_user=?, sql_password_enc=?, trust_cert=?,
  transfer_method=?, smb_host=?, smb_port=?, smb_share=?, smb_user=?, smb_password_enc=?, smb_domain=?, unc_path=?, staging_path=?,
  esxi_host=?, esxi_user=?, esxi_password_enc=?, esxi_insecure=?, vm_moref=?, vm_name=?, guest_user=?, guest_password_enc=?,
  sql_version_name=?, sql_major_version=?, sql_build=?, sql_edition=?, default_data_path=?, default_log_path=?, default_backup_path=?,
  status=?, last_error=?, last_checked_at=?
WHERE id=?`,
		srv.Name, srv.ConnectionMode, srv.Host, srv.SQLPort, srv.SQLInstance, srv.SQLAuthType, srv.SQLUser, srv.SQLPasswordEnc, boolInt(srv.TrustCert),
		srv.TransferMethod, srv.SMBHost, srv.SMBPort, srv.SMBShare, srv.SMBUser, srv.SMBPasswordEnc, srv.SMBDomain, srv.UNCPath, srv.StagingPath,
		srv.ESXiHost, srv.ESXiUser, srv.ESXiPasswordEnc, boolInt(srv.ESXiInsecure), srv.VMMoRef, srv.VMName, srv.GuestUser, srv.GuestPassEnc,
		srv.SQLVersionName, srv.SQLMajorVersion, srv.SQLBuild, srv.SQLEdition, srv.DefaultDataPath, srv.DefaultLogPath, srv.DefaultBkpPath,
		srv.Status, srv.LastError, srv.LastCheckedAt, srv.ID,
	)
	return err
}

func (s *Store) DeleteServer(id string) error {
	_, err := s.db.Exec(`DELETE FROM servers WHERE id=?`, id)
	return err
}

func (s *Store) GetServer(id string) (*Server, error) {
	row := s.db.QueryRow(`
SELECT s.id, s.name, s.connection_mode, s.host, s.sql_port, s.sql_instance, s.sql_auth_type, s.sql_user, s.sql_password_enc, s.trust_cert,
       s.transfer_method, s.smb_host, s.smb_port, s.smb_share, s.smb_user, s.smb_password_enc, s.smb_domain, s.unc_path, s.staging_path,
       s.esxi_host, s.esxi_user, s.esxi_password_enc, s.esxi_insecure, s.vm_moref, s.vm_name, s.guest_user, s.guest_password_enc,
       s.sql_version_name, s.sql_major_version, s.sql_build, s.sql_edition, s.default_data_path, s.default_log_path, s.default_backup_path,
       s.status, s.last_error, s.last_checked_at, s.created_at,
       (SELECT COUNT(1) FROM databases d WHERE d.server_id = s.id AND d.is_system = 0) AS db_cnt
FROM servers s WHERE s.id = ?`, id)
	return scanServer(row)
}

func (s *Store) ListServers() ([]Server, error) {
	rows, err := s.db.Query(`
SELECT s.id, s.name, s.connection_mode, s.host, s.sql_port, s.sql_instance, s.sql_auth_type, s.sql_user, s.sql_password_enc, s.trust_cert,
       s.transfer_method, s.smb_host, s.smb_port, s.smb_share, s.smb_user, s.smb_password_enc, s.smb_domain, s.unc_path, s.staging_path,
       s.esxi_host, s.esxi_user, s.esxi_password_enc, s.esxi_insecure, s.vm_moref, s.vm_name, s.guest_user, s.guest_password_enc,
       s.sql_version_name, s.sql_major_version, s.sql_build, s.sql_edition, s.default_data_path, s.default_log_path, s.default_backup_path,
       s.status, s.last_error, s.last_checked_at, s.created_at,
       (SELECT COUNT(1) FROM databases d WHERE d.server_id = s.id AND d.is_system = 0) AS db_cnt
FROM servers s ORDER BY s.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Server
	for rows.Next() {
		srv, err := scanServer(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *srv)
	}
	return list, rows.Err()
}

type scanner interface {
	Scan(dest ...any) error
}

func scanServer(r scanner) (*Server, error) {
	var srv Server
	var trustCert, esxiInsecure int
	err := r.Scan(
		&srv.ID, &srv.Name, &srv.ConnectionMode, &srv.Host, &srv.SQLPort, &srv.SQLInstance, &srv.SQLAuthType, &srv.SQLUser, &srv.SQLPasswordEnc, &trustCert,
		&srv.TransferMethod, &srv.SMBHost, &srv.SMBPort, &srv.SMBShare, &srv.SMBUser, &srv.SMBPasswordEnc, &srv.SMBDomain, &srv.UNCPath, &srv.StagingPath,
		&srv.ESXiHost, &srv.ESXiUser, &srv.ESXiPasswordEnc, &esxiInsecure, &srv.VMMoRef, &srv.VMName, &srv.GuestUser, &srv.GuestPassEnc,
		&srv.SQLVersionName, &srv.SQLMajorVersion, &srv.SQLBuild, &srv.SQLEdition, &srv.DefaultDataPath, &srv.DefaultLogPath, &srv.DefaultBkpPath,
		&srv.Status, &srv.LastError, &srv.LastCheckedAt, &srv.CreatedAt, &srv.DatabaseCount,
	)
	if err != nil {
		return nil, err
	}
	srv.TrustCert = trustCert == 1
	srv.ESXiInsecure = esxiInsecure == 1
	srv.HasSQLPassword = srv.SQLPasswordEnc != ""
	srv.HasSMBPassword = srv.SMBPasswordEnc != ""
	srv.HasESXiPassword = srv.ESXiPasswordEnc != ""
	srv.HasGuestPass = srv.GuestPassEnc != ""
	return &srv, nil
}

// ---------- Databases ----------

func (s *Store) UpsertDatabases(serverID string, dbs []DatabaseInfo) error {
	now := nowISO()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.Prepare(`
INSERT INTO databases (
  id, server_id, name, recovery_model, compatibility_level, size_mb, state_desc, is_system,
  default_data_path, default_log_path, last_full_at, last_diff_at, last_log_at, updated_at
) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(server_id, name) DO UPDATE SET
  recovery_model=excluded.recovery_model,
  compatibility_level=excluded.compatibility_level,
  size_mb=excluded.size_mb,
  state_desc=excluded.state_desc,
  is_system=excluded.is_system,
  default_data_path=excluded.default_data_path,
  default_log_path=excluded.default_log_path,
  last_full_at=CASE WHEN excluded.last_full_at <> '' THEN excluded.last_full_at ELSE databases.last_full_at END,
  last_diff_at=CASE WHEN excluded.last_diff_at <> '' THEN excluded.last_diff_at ELSE databases.last_diff_at END,
  last_log_at=CASE WHEN excluded.last_log_at <> '' THEN excluded.last_log_at ELSE databases.last_log_at END,
  updated_at=excluded.updated_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, d := range dbs {
		id := d.ID
		if id == "" {
			id = "db-" + uuid.NewString()[:8]
		}
		if _, err := stmt.Exec(
			id, serverID, d.Name, d.RecoveryModel, d.CompatibilityLevel, d.SizeMB, d.StateDesc, boolInt(d.IsSystem),
			d.DefaultDataPath, d.DefaultLogPath, d.LastFullAt, d.LastDiffAt, d.LastLogAt, now,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) UpdateDatabaseBackupTimestamp(serverID, dbName, backupType, ts string) error {
	var col string
	switch backupType {
	case "FULL":
		col = "last_full_at"
	case "DIFF":
		col = "last_diff_at"
	case "LOG":
		col = "last_log_at"
	default:
		return nil
	}
	_, err := s.db.Exec(fmt.Sprintf(`UPDATE databases SET %s=?, updated_at=? WHERE server_id=? AND name=?`, col), ts, nowISO(), serverID, dbName)
	return err
}

func (s *Store) ListDatabases(serverID string) ([]DatabaseInfo, error) {
	query := `SELECT id, server_id, name, recovery_model, compatibility_level, size_mb, state_desc, is_system, default_data_path, default_log_path, last_full_at, last_diff_at, last_log_at, updated_at FROM databases`
	var rows *sql.Rows
	var err error
	if serverID != "" {
		rows, err = s.db.Query(query+` WHERE server_id=? ORDER BY is_system ASC, name ASC`, serverID)
	} else {
		rows, err = s.db.Query(query + ` ORDER BY server_id, is_system ASC, name ASC`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []DatabaseInfo
	for rows.Next() {
		var d DatabaseInfo
		var isSys int
		if err := rows.Scan(&d.ID, &d.ServerID, &d.Name, &d.RecoveryModel, &d.CompatibilityLevel, &d.SizeMB, &d.StateDesc, &isSys, &d.DefaultDataPath, &d.DefaultLogPath, &d.LastFullAt, &d.LastDiffAt, &d.LastLogAt, &d.UpdatedAt); err != nil {
			return nil, err
		}
		d.IsSystem = isSys == 1
		list = append(list, d)
	}
	return list, rows.Err()
}

// ---------- Backup Tasks ----------

func (s *Store) CreateTask(t *BackupTask) error {
	if t.ID == "" {
		t.ID = "tsk-" + uuid.NewString()[:8]
	}
	if t.CreatedAt == "" {
		t.CreatedAt = nowISO()
	}
	if t.DatabaseSelection == "" {
		t.DatabaseSelection = "selected"
	}
	if t.CompressionMode == "" {
		t.CompressionMode = "auto_smart"
	}
	if t.RetentionMode == "" {
		t.RetentionMode = "chains"
	}
	if t.RetentionChains <= 0 {
		t.RetentionChains = 7
	}
	selJSON, _ := json.Marshal(t.SelectedDatabases)
	fullJSON, _ := json.Marshal(t.FullSchedule)
	diffJSON, _ := json.Marshal(t.DiffSchedule)
	logJSON, _ := json.Marshal(t.LogSchedule)

	_, err := s.db.Exec(`
INSERT INTO backup_tasks (
  id, name, server_id, database_selection, selected_databases_json, enabled,
  full_schedule_json, diff_enabled, diff_schedule_json, log_enabled, log_schedule_json,
  checksum, verify_only, copy_only, compression_mode, encryption_enabled, encryption_passphrase_enc,
  retention_mode, retention_chains, retention_daily, retention_weekly, retention_monthly,
  notify_on_failure, notify_on_success, last_full_run_at, last_diff_run_at, last_log_run_at, created_at
) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		t.ID, t.Name, t.ServerID, t.DatabaseSelection, string(selJSON), boolInt(t.Enabled),
		string(fullJSON), boolInt(t.DiffEnabled), string(diffJSON), boolInt(t.LogEnabled), string(logJSON),
		boolInt(t.Checksum), boolInt(t.VerifyOnly), boolInt(t.CopyOnly), t.CompressionMode, boolInt(t.EncryptionEnabled), t.EncryptionPassphraseEnc,
		t.RetentionMode, t.RetentionChains, t.RetentionDaily, t.RetentionWeekly, t.RetentionMonthly,
		boolInt(t.NotifyOnFailure), boolInt(t.NotifyOnSuccess), t.LastFullRunAt, t.LastDiffRunAt, t.LastLogRunAt, t.CreatedAt,
	)
	return err
}

func (s *Store) UpdateTask(t *BackupTask) error {
	selJSON, _ := json.Marshal(t.SelectedDatabases)
	fullJSON, _ := json.Marshal(t.FullSchedule)
	diffJSON, _ := json.Marshal(t.DiffSchedule)
	logJSON, _ := json.Marshal(t.LogSchedule)

	_, err := s.db.Exec(`
UPDATE backup_tasks SET
  name=?, server_id=?, database_selection=?, selected_databases_json=?, enabled=?,
  full_schedule_json=?, diff_enabled=?, diff_schedule_json=?, log_enabled=?, log_schedule_json=?,
  checksum=?, verify_only=?, copy_only=?, compression_mode=?, encryption_enabled=?, encryption_passphrase_enc=?,
  retention_mode=?, retention_chains=?, retention_daily=?, retention_weekly=?, retention_monthly=?,
  notify_on_failure=?, notify_on_success=?
WHERE id=?`,
		t.Name, t.ServerID, t.DatabaseSelection, string(selJSON), boolInt(t.Enabled),
		string(fullJSON), boolInt(t.DiffEnabled), string(diffJSON), boolInt(t.LogEnabled), string(logJSON),
		boolInt(t.Checksum), boolInt(t.VerifyOnly), boolInt(t.CopyOnly), t.CompressionMode, boolInt(t.EncryptionEnabled), t.EncryptionPassphraseEnc,
		t.RetentionMode, t.RetentionChains, t.RetentionDaily, t.RetentionWeekly, t.RetentionMonthly,
		boolInt(t.NotifyOnFailure), boolInt(t.NotifyOnSuccess), t.ID,
	)
	return err
}

func (s *Store) UpdateTaskLastRun(taskID, backupType, ts string) error {
	col := "last_full_run_at"
	switch backupType {
	case "DIFF":
		col = "last_diff_run_at"
	case "LOG":
		col = "last_log_run_at"
	}
	_, err := s.db.Exec(fmt.Sprintf(`UPDATE backup_tasks SET %s=? WHERE id=?`, col), ts, taskID)
	return err
}

func (s *Store) DeleteTask(id string) error {
	_, err := s.db.Exec(`DELETE FROM backup_tasks WHERE id=?`, id)
	return err
}

func (s *Store) GetTask(id string) (*BackupTask, error) {
	row := s.db.QueryRow(`
SELECT t.id, t.name, t.server_id, IFNULL(s.name,''), t.database_selection, t.selected_databases_json, t.enabled,
       t.full_schedule_json, t.diff_enabled, t.diff_schedule_json, t.log_enabled, t.log_schedule_json,
       t.checksum, t.verify_only, t.copy_only, t.compression_mode, t.encryption_enabled, t.encryption_passphrase_enc,
       t.retention_mode, t.retention_chains, t.retention_daily, t.retention_weekly, t.retention_monthly,
       t.notify_on_failure, t.notify_on_success, t.last_full_run_at, t.last_diff_run_at, t.last_log_run_at, t.created_at
FROM backup_tasks t LEFT JOIN servers s ON s.id = t.server_id WHERE t.id = ?`, id)
	return scanTask(row)
}

func (s *Store) ListTasks() ([]BackupTask, error) {
	rows, err := s.db.Query(`
SELECT t.id, t.name, t.server_id, IFNULL(s.name,''), t.database_selection, t.selected_databases_json, t.enabled,
       t.full_schedule_json, t.diff_enabled, t.diff_schedule_json, t.log_enabled, t.log_schedule_json,
       t.checksum, t.verify_only, t.copy_only, t.compression_mode, t.encryption_enabled, t.encryption_passphrase_enc,
       t.retention_mode, t.retention_chains, t.retention_daily, t.retention_weekly, t.retention_monthly,
       t.notify_on_failure, t.notify_on_success, t.last_full_run_at, t.last_diff_run_at, t.last_log_run_at, t.created_at
FROM backup_tasks t LEFT JOIN servers s ON s.id = t.server_id ORDER BY t.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []BackupTask
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *t)
	}
	return list, rows.Err()
}

func scanTask(r scanner) (*BackupTask, error) {
	var t BackupTask
	var selJSON, fullJSON, diffJSON, logJSON string
	var enabled, diffEn, logEn, checksum, verifyOnly, copyOnly, encEn, nFail, nSucc int
	err := r.Scan(
		&t.ID, &t.Name, &t.ServerID, &t.ServerName, &t.DatabaseSelection, &selJSON, &enabled,
		&fullJSON, &diffEn, &diffJSON, &logEn, &logJSON,
		&checksum, &verifyOnly, &copyOnly, &t.CompressionMode, &encEn, &t.EncryptionPassphraseEnc,
		&t.RetentionMode, &t.RetentionChains, &t.RetentionDaily, &t.RetentionWeekly, &t.RetentionMonthly,
		&nFail, &nSucc, &t.LastFullRunAt, &t.LastDiffRunAt, &t.LastLogRunAt, &t.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	t.Enabled = enabled == 1
	t.DiffEnabled = diffEn == 1
	t.LogEnabled = logEn == 1
	t.Checksum = checksum == 1
	t.VerifyOnly = verifyOnly == 1
	t.CopyOnly = copyOnly == 1
	t.EncryptionEnabled = encEn == 1
	t.HasEncryptionKey = t.EncryptionPassphraseEnc != ""
	t.NotifyOnFailure = nFail == 1
	t.NotifyOnSuccess = nSucc == 1
	_ = json.Unmarshal([]byte(selJSON), &t.SelectedDatabases)
	_ = json.Unmarshal([]byte(fullJSON), &t.FullSchedule)
	_ = json.Unmarshal([]byte(diffJSON), &t.DiffSchedule)
	_ = json.Unmarshal([]byte(logJSON), &t.LogSchedule)
	if t.SelectedDatabases == nil {
		t.SelectedDatabases = []string{}
	}
	return &t, nil
}

// ---------- Backup Records ----------

func (s *Store) InsertBackupRecord(b *BackupRecord) error {
	if b.ID == "" {
		b.ID = "bkp-" + uuid.NewString()[:12]
	}
	if b.ChainID == "" {
		b.ChainID = b.ID
	}
	if b.Status == "" {
		b.Status = "completed"
	}
	if b.LogicalFilesJSON == "" {
		b.LogicalFilesJSON = "[]"
	}
	_, err := s.db.Exec(`
INSERT INTO backup_records (
  id, task_id, job_id, server_id, server_name, database_name, backup_type, chain_id,
  sql_major_version, sql_version_name, compatibility_level, recovery_model,
  first_lsn, last_lsn, checkpoint_lsn, database_backup_lsn, started_at, completed_at,
  file_path, file_name, source_size_bytes, stored_size_bytes, sha256,
  compressed, compression_algo, encrypted, verified, copy_only, logical_files_json, status, pinned
) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		b.ID, b.TaskID, b.JobID, b.ServerID, b.ServerName, b.DatabaseName, b.BackupType, b.ChainID,
		b.SQLMajorVersion, b.SQLVersionName, b.CompatibilityLevel, b.RecoveryModel,
		b.FirstLSN, b.LastLSN, b.CheckpointLSN, b.DatabaseBackupLSN, b.StartedAt, b.CompletedAt,
		b.FilePath, b.FileName, b.SourceSizeBytes, b.StoredSizeBytes, b.SHA256,
		boolInt(b.Compressed), b.CompressionAlgo, boolInt(b.Encrypted), boolInt(b.Verified), boolInt(b.CopyOnly), b.LogicalFilesJSON, b.Status, boolInt(b.Pinned),
	)
	return err
}

func (s *Store) GetBackupRecord(id string) (*BackupRecord, error) {
	row := s.db.QueryRow(`
SELECT id, task_id, job_id, server_id, server_name, database_name, backup_type, chain_id,
       sql_major_version, sql_version_name, compatibility_level, recovery_model,
       first_lsn, last_lsn, checkpoint_lsn, database_backup_lsn, started_at, completed_at,
       file_path, file_name, source_size_bytes, stored_size_bytes, sha256,
       compressed, compression_algo, encrypted, verified, copy_only, logical_files_json, status, pinned
FROM backup_records WHERE id=?`, id)
	return scanBackupRecord(row)
}

func (s *Store) ListBackupRecords(serverID, dbName string, includeDeleted bool) ([]BackupRecord, error) {
	q := `SELECT id, task_id, job_id, server_id, server_name, database_name, backup_type, chain_id,
       sql_major_version, sql_version_name, compatibility_level, recovery_model,
       first_lsn, last_lsn, checkpoint_lsn, database_backup_lsn, started_at, completed_at,
       file_path, file_name, source_size_bytes, stored_size_bytes, sha256,
       compressed, compression_algo, encrypted, verified, copy_only, logical_files_json, status, pinned
FROM backup_records WHERE 1=1`
	var args []any
	if serverID != "" {
		q += ` AND server_id=?`
		args = append(args, serverID)
	}
	if dbName != "" {
		q += ` AND database_name=?`
		args = append(args, dbName)
	}
	if !includeDeleted {
		q += ` AND status='completed'`
	}
	q += ` ORDER BY completed_at DESC`

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []BackupRecord
	for rows.Next() {
		b, err := scanBackupRecord(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *b)
	}
	return list, rows.Err()
}

func (s *Store) MarkChainDeleted(chainID string) ([]BackupRecord, error) {
	rows, err := s.db.Query(`
SELECT id, task_id, job_id, server_id, server_name, database_name, backup_type, chain_id,
       sql_major_version, sql_version_name, compatibility_level, recovery_model,
       first_lsn, last_lsn, checkpoint_lsn, database_backup_lsn, started_at, completed_at,
       file_path, file_name, source_size_bytes, stored_size_bytes, sha256,
       compressed, compression_algo, encrypted, verified, copy_only, logical_files_json, status, pinned
FROM backup_records WHERE chain_id=? AND status='completed'`, chainID)
	if err != nil {
		return nil, err
	}
	var list []BackupRecord
	for rows.Next() {
		b, err := scanBackupRecord(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		list = append(list, *b)
	}
	_ = rows.Close()

	if _, err := s.db.Exec(`UPDATE backup_records SET status='deleted' WHERE chain_id=?`, chainID); err != nil {
		return nil, err
	}
	return list, nil
}

func (s *Store) SetBackupPinned(id string, pinned bool) error {
	_, err := s.db.Exec(`UPDATE backup_records SET pinned=? WHERE id=?`, boolInt(pinned), id)
	return err
}

func scanBackupRecord(r scanner) (*BackupRecord, error) {
	var b BackupRecord
	var comp, enc, ver, copyOnly, pinned int
	err := r.Scan(
		&b.ID, &b.TaskID, &b.JobID, &b.ServerID, &b.ServerName, &b.DatabaseName, &b.BackupType, &b.ChainID,
		&b.SQLMajorVersion, &b.SQLVersionName, &b.CompatibilityLevel, &b.RecoveryModel,
		&b.FirstLSN, &b.LastLSN, &b.CheckpointLSN, &b.DatabaseBackupLSN, &b.StartedAt, &b.CompletedAt,
		&b.FilePath, &b.FileName, &b.SourceSizeBytes, &b.StoredSizeBytes, &b.SHA256,
		&comp, &b.CompressionAlgo, &enc, &ver, &copyOnly, &b.LogicalFilesJSON, &b.Status, &pinned,
	)
	if err != nil {
		return nil, err
	}
	b.Compressed = comp == 1
	b.Encrypted = enc == 1
	b.Verified = ver == 1
	b.CopyOnly = copyOnly == 1
	b.Pinned = pinned == 1
	return &b, nil
}

// ---------- Jobs ----------

func (s *Store) CreateJob(j *Job) error {
	if j.ID == "" {
		j.ID = "job-" + uuid.NewString()[:8]
	}
	if j.StartedAt == "" {
		j.StartedAt = nowISO()
	}
	if j.Status == "" {
		j.Status = "running"
	}
	_, err := s.db.Exec(`
INSERT INTO jobs (
  id, job_type, task_id, server_id, server_name, database_name, backup_type, status,
  progress_pct, current_step, bytes_transferred, bytes_total, speed_bps, phase, verify_status, verify_pct,
  summary, error_message, logs_text, started_at, completed_at
) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		j.ID, j.JobType, j.TaskID, j.ServerID, j.ServerName, j.DatabaseName, j.BackupType, j.Status,
		j.ProgressPct, j.CurrentStep, j.BytesTransferred, j.BytesTotal, j.SpeedBps, j.Phase, j.VerifyStatus, j.VerifyPct,
		j.Summary, j.ErrorMessage, j.LogsText, j.StartedAt, j.CompletedAt,
	)
	return err
}

func (s *Store) UpdateJob(j *Job) error {
	_, err := s.db.Exec(`
UPDATE jobs SET status=?, progress_pct=?, current_step=?, bytes_transferred=?, bytes_total=?, speed_bps=?,
  phase=?, verify_status=?, verify_pct=?, summary=?, error_message=?, logs_text=?, completed_at=?
WHERE id=?`,
		j.Status, j.ProgressPct, j.CurrentStep, j.BytesTransferred, j.BytesTotal, j.SpeedBps,
		j.Phase, j.VerifyStatus, j.VerifyPct, j.Summary, j.ErrorMessage, j.LogsText, j.CompletedAt, j.ID,
	)
	return err
}

func (s *Store) GetJob(id string) (*Job, error) {
	row := s.db.QueryRow(`
SELECT id, job_type, task_id, server_id, server_name, database_name, backup_type, status,
       progress_pct, current_step, bytes_transferred, bytes_total, speed_bps, phase, verify_status, verify_pct,
       summary, error_message, logs_text, started_at, completed_at
FROM jobs WHERE id=?`, id)
	var j Job
	err := row.Scan(&j.ID, &j.JobType, &j.TaskID, &j.ServerID, &j.ServerName, &j.DatabaseName, &j.BackupType, &j.Status,
		&j.ProgressPct, &j.CurrentStep, &j.BytesTransferred, &j.BytesTotal, &j.SpeedBps, &j.Phase, &j.VerifyStatus, &j.VerifyPct,
		&j.Summary, &j.ErrorMessage, &j.LogsText, &j.StartedAt, &j.CompletedAt)
	if err != nil {
		return nil, err
	}
	return &j, nil
}

func (s *Store) ListJobs(limit int) ([]Job, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.Query(`
SELECT id, job_type, task_id, server_id, server_name, database_name, backup_type, status,
       progress_pct, current_step, bytes_transferred, bytes_total, speed_bps, phase, verify_status, verify_pct,
       summary, error_message, logs_text, started_at, completed_at
FROM jobs ORDER BY started_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Job
	for rows.Next() {
		var j Job
		if err := rows.Scan(&j.ID, &j.JobType, &j.TaskID, &j.ServerID, &j.ServerName, &j.DatabaseName, &j.BackupType, &j.Status,
			&j.ProgressPct, &j.CurrentStep, &j.BytesTransferred, &j.BytesTotal, &j.SpeedBps, &j.Phase, &j.VerifyStatus, &j.VerifyPct,
			&j.Summary, &j.ErrorMessage, &j.LogsText, &j.StartedAt, &j.CompletedAt); err != nil {
			return nil, err
		}
		list = append(list, j)
	}
	return list, rows.Err()
}

// CleanupStaleRunningJobs marks any jobs left in "running" state from a previous crash/upgrade as failed.
func (s *Store) CleanupStaleRunningJobs() (int64, error) {
	res, err := s.db.Exec(`
UPDATE jobs SET status='failed', phase='done', current_step='Interrupted by service restart',
  summary='Interrupted by service restart / upgrade', error_message='Interrupted by service restart',
  completed_at=?
WHERE status='running'`, nowISO())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ClearFinishedJobs removes all completed, warning, and failed jobs while keeping active running jobs.
func (s *Store) ClearFinishedJobs() (int64, error) {
	res, err := s.db.Exec(`DELETE FROM jobs WHERE status <> 'running'`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ---------- Settings ----------

func (s *Store) SetSetting(key string, val any) error {
	b, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO settings (key, value_json) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json`, key, string(b))
	return err
}

func (s *Store) GetSetting(key string, out any) (bool, error) {
	var raw string
	err := s.db.QueryRow(`SELECT value_json FROM settings WHERE key=?`, key).Scan(&raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if err := json.Unmarshal([]byte(raw), out); err != nil {
		return false, err
	}
	return true, nil
}
