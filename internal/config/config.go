package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// Config holds runtime configuration for Active SQL Backup.
type Config struct {
	ListenAddr string
	DataDir    string
	BackupDir  string
	Port       int
	Version    string
}

// DefaultVersion is overridden at build time via -ldflags.
var DefaultVersion = "1.4.0-0001"

// Load builds configuration from environment variables and optional DSM paths,
// falling back to writable directories so DSM 7 non-root sandboxes always start cleanly.
func Load(listenFlag, dataDirFlag, backupDirFlag string) (*Config, error) {
	port := 9850
	if p := os.Getenv("SYNOSQL_PORT"); p != "" {
		if parsed, err := strconv.Atoi(p); err == nil && parsed > 0 && parsed <= 65535 {
			port = parsed
		}
	}

	listen := listenFlag
	if listen == "" {
		if env := os.Getenv("SYNOSQL_LISTEN"); env != "" {
			listen = env
		} else {
			listen = fmt.Sprintf(":%d", port)
		}
	}

	dataDir := dataDirFlag
	if dataDir == "" {
		if env := os.Getenv("SYNOSQL_DATA_DIR"); env != "" {
			dataDir = env
		} else if pkgVar := os.Getenv("SYNOPKG_PKGVAR"); pkgVar != "" {
			dataDir = filepath.Join(pkgVar, "data")
		} else {
			dataDir = "./data"
		}
	}

	backupDir := backupDirFlag
	if backupDir == "" {
		if env := os.Getenv("SYNOSQL_BACKUP_DIR"); env != "" {
			backupDir = env
		} else if pkgVar := os.Getenv("SYNOPKG_PKGVAR"); pkgVar != "" {
			backupDir = filepath.Join(pkgVar, "backups")
		} else {
			backupDir = filepath.Join(dataDir, "backups")
		}
	}

	absData, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("resolve data dir: %w", err)
	}
	if err := os.MkdirAll(absData, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir %s: %w", absData, err)
	}

	absBackup, err := filepath.Abs(backupDir)
	if err != nil {
		absBackup = filepath.Join(absData, "backups")
	}
	if !ensureWritableDir(absBackup) {
		fallback := filepath.Join(absData, "backups")
		if err := os.MkdirAll(fallback, 0o750); err != nil {
			return nil, fmt.Errorf("create fallback backup dir %s: %w", fallback, err)
		}
		absBackup = fallback
	}

	return &Config{
		ListenAddr: listen,
		DataDir:    absData,
		BackupDir:  absBackup,
		Port:       port,
		Version:    DefaultVersion,
	}, nil
}

func ensureWritableDir(dir string) bool {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return false
	}
	probe := filepath.Join(dir, fmt.Sprintf(".synosql-write-probe-%d", os.Getpid()))
	f, err := os.OpenFile(probe, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return false
	}
	_ = f.Close()
	_ = os.Remove(probe)
	return true
}
