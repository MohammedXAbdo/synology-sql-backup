package connector

import (
	"context"
	"io"
	"time"

	"synosqlbackup/internal/crypto"
	"synosqlbackup/internal/db"
	"synosqlbackup/internal/sqlengine"
)

// ServerSecrets holds decrypted credentials for a Server connection.
type ServerSecrets struct {
	SQLPassword   string
	SMBPassword   string
	ESXiPassword  string
	GuestPassword string
}

// VMInfo represents a virtual machine discovered from ESXi or vCenter.
type VMInfo struct {
	MoRef              string `json:"moref"`
	Name               string `json:"name"`
	PowerState         string `json:"power_state"`
	GuestFullName      string `json:"guest_full_name"`
	ToolsRunningStatus string `json:"tools_running_status"`
	IPAddress          string `json:"ip_address"`
}

// DiscoveryResult contains SQL Server instance metadata and discovered databases.
type DiscoveryResult struct {
	MachineName     string                `json:"machine_name,omitempty"`
	VersionInfo     sqlengine.VersionInfo `json:"version_info"`
	DefaultDataPath string                `json:"default_data_path"`
	DefaultLogPath  string                `json:"default_log_path"`
	DefaultBkpPath  string                `json:"default_backup_path"`
	Databases       []db.DatabaseInfo     `json:"databases"`
	TransferCheck   string                `json:"transfer_check,omitempty"`
	SMBWarning      string                `json:"smb_warning,omitempty"`
}

// BackupRequest specifies all parameters for one database backup run.
type BackupRequest struct {
	DatabaseName    string
	BackupType      string // FULL, DIFF, LOG
	Checksum        bool
	VerifyOnly      bool
	CopyOnly        bool
	CompressionMode string // auto_smart, sql_native, nas_gzip, none
	EncryptAES      bool
	Passphrase      string
	DestFilePath    string // Local Synology destination file path
	Logf            func(format string, args ...any)
	Progressf       func(pct int, step string, bytesDone int64)
}

// BackupResult holds backup metadata captured after streaming and verification.
type BackupResult struct {
	SQLAlgo         string
	Compressed      bool
	Encrypted       bool
	Verified        bool
	SourceSizeBytes int64
	StoredSizeBytes int64
	SHA256          string
	FirstLSN        string
	LastLSN         string
	CheckpointLSN   string
	DatabaseBkpLSN  string
	RecoveryModel   string
	CompatLevel     int
	LogicalFiles    []sqlengine.LogicalFile
	StartedAt       time.Time
	CompletedAt     time.Time
}

// RestoreFileSource represents one backup file in an ordered restore chain.
type RestoreFileSource struct {
	Record     db.BackupRecord
	Passphrase string
}

// RestoreRequest specifies all parameters for executing a database restore chain.
type RestoreRequest struct {
	TargetDB      string
	Overwrite     bool
	SingleUser    bool
	TailLogBackup bool
	FileMoves     []sqlengine.FileMove
	StopAt        *time.Time
	Chain         []RestoreFileSource
	Logf          func(format string, args ...any)
	Progressf     func(pct int, step string, bytesDone int64)
}

// RestoreResult holds the executed SQL statements and summary.
type RestoreResult struct {
	ExecutedSQL []string
	Summary     string
}

// Connector abstracts Agentless Direct Network, ESXi Guest Ops, and Demo Lab operations.
type Connector interface {
	Discover(ctx context.Context) (*DiscoveryResult, error)
	RunBackup(ctx context.Context, req BackupRequest) (*BackupResult, error)
	RunRestore(ctx context.Context, req RestoreRequest) (*RestoreResult, error)
}

// New returns the appropriate Connector implementation for srv.
func New(srv *db.Server, secrets ServerSecrets, store *db.Store, backupRoot string) Connector {
	switch srv.ConnectionMode {
	case "esxi_guest":
		return &ESXiConnector{srv: srv, secrets: secrets}
	case "demo_lab":
		return &SimulatorConnector{srv: srv, store: store, backupRoot: backupRoot}
	default:
		return &DirectConnector{srv: srv, secrets: secrets, backupRoot: backupRoot}
	}
}

// streamToDest opens dstPath, streams src through crypto.StreamArchive, and returns metrics.
func streamToDest(dstPath string, src io.Reader, opts crypto.ArchiveOptions) (*crypto.ArchiveResult, error) {
	return writeStreamFile(dstPath, src, opts)
}
