package sqlengine

import (
	"fmt"
	"strconv"
	"strings"
)

// VersionInfo describes a detected Microsoft SQL Server release.
type VersionInfo struct {
	Major         int    `json:"major"`
	ProductVer    string `json:"product_version"`
	Name          string `json:"name"`
	Edition       string `json:"edition"`
	Supported     bool   `json:"supported"`
	NativeComp    bool   `json:"native_compression"`
	SupportsZSTD  bool   `json:"supports_zstd"`
	DefaultCompat int    `json:"default_compat"`
}

// ParseMajorVersion extracts the integer major version (13..17+) from strings like "17.0.5035.5".
func ParseMajorVersion(productVersion string) int {
	productVersion = strings.TrimSpace(productVersion)
	if productVersion == "" {
		return 0
	}
	parts := strings.Split(productVersion, ".")
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0
	}
	return major
}

// ReleaseName maps SQL Server major version numbers to human-friendly names.
func ReleaseName(major int) string {
	switch major {
	case 13:
		return "SQL Server 2016"
	case 14:
		return "SQL Server 2017"
	case 15:
		return "SQL Server 2019"
	case 16:
		return "SQL Server 2022"
	case 17:
		return "SQL Server 2025"
	default:
		if major > 17 {
			return fmt.Sprintf("SQL Server (v%d.x)", major)
		}
		if major > 0 {
			return fmt.Sprintf("SQL Server Legacy (v%d.x)", major)
		}
		return "Unknown SQL Server"
	}
}

// DefaultCompatLevel returns the default compatibility level for a SQL Server major version.
func DefaultCompatLevel(major int) int {
	switch major {
	case 13:
		return 130
	case 14:
		return 140
	case 15:
		return 150
	case 16:
		return 160
	case 17:
		return 170
	default:
		if major > 17 {
			return major * 10
		}
		return 0
	}
}

// SupportsNativeCompression reports whether the SQL Server edition supports BACKUP ... WITH COMPRESSION.
// Express Edition throws error 1844 when WITH COMPRESSION is used.
func SupportsNativeCompression(edition string, engineEdition int) bool {
	if engineEdition == 4 { // Express Edition
		return false
	}
	ed := strings.ToLower(edition)
	if strings.Contains(ed, "express") {
		return false
	}
	return true
}

// SupportsZSTD reports whether the SQL Server release supports ZSTD native backup compression (SQL Server 2025 / 17.x).
func SupportsZSTD(majorVersion int, edition string, engineEdition int) bool {
	return majorVersion >= 17 && SupportsNativeCompression(edition, engineEdition)
}

// DetectVersion builds a VersionInfo descriptor and validates SQL Server 2016–2025 support.
func DetectVersion(productVersion, edition string, engineEdition int) VersionInfo {
	major := ParseMajorVersion(productVersion)
	return VersionInfo{
		Major:         major,
		ProductVer:    strings.TrimSpace(productVersion),
		Name:          ReleaseName(major),
		Edition:       strings.TrimSpace(edition),
		Supported:     major >= 13,
		NativeComp:    SupportsNativeCompression(edition, engineEdition),
		SupportsZSTD:  SupportsZSTD(major, edition, engineEdition),
		DefaultCompat: DefaultCompatLevel(major),
	}
}

// ResolveCompression determines whether to use SQL native compression (ZSTD, MSZIP, or explicit NO_COMPRESSION)
// and/or Synology NAS-side streaming Gzip based on user task policy and SQL edition.
func ResolveCompression(requestedMode string, major int, edition string) (sqlAlgo string, nasGzip bool) {
	nativeOK := SupportsNativeCompression(edition, 0)
	zstdOK := SupportsZSTD(major, edition, 0)

	switch strings.ToLower(strings.TrimSpace(requestedMode)) {
	case "none":
		if nativeOK {
			return "NO_COMPRESSION", false
		}
		return "", false
	case "nas_gzip":
		if nativeOK {
			return "NO_COMPRESSION", true
		}
		return "", true
	case "sql_zstd":
		if zstdOK {
			return "ZSTD", false
		}
		if nativeOK {
			return "MSZIP", false
		}
		// Express fallback prevents SQL Server error 1844.
		return "", true
	case "sql_native":
		if nativeOK {
			return "MSZIP", false
		}
		// Express fallback prevents SQL Server error 1844.
		return "", true
	case "auto_smart", "":
		if zstdOK {
			return "ZSTD", false
		}
		if nativeOK {
			return "MSZIP", false
		}
		return "", true
	default:
		if nativeOK {
			return "MSZIP", false
		}
		return "", true
	}
}

// ValidateCrossServerRestore verifies that restoring a backup from backupMajor onto targetMajor is supported.
// SQL Server allows upgrades (e.g. 2016 -> 2022 -> 2025) and rejects downgrades (e.g. 2025 -> 2019).
func ValidateCrossServerRestore(backupMajor, targetMajor int) error {
	if backupMajor < 13 && backupMajor != 0 {
		return fmt.Errorf("backup is from unsupported SQL Server major version %d (supported: 2016/13 to 2025/17)", backupMajor)
	}
	if targetMajor == 0 || backupMajor == 0 {
		return nil
	}
	if targetMajor < backupMajor {
		return fmt.Errorf(
			"cannot restore %s (v%d) backup onto older %s (v%d); target SQL Server must be equal or newer / لا يمكن استرجاع نسخة %s على إصدار أقدم %s",
			ReleaseName(backupMajor), backupMajor, ReleaseName(targetMajor), targetMajor,
			ReleaseName(backupMajor), ReleaseName(targetMajor),
		)
	}
	return nil
}
