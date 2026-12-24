package connector

import (
	"fmt"
	"strings"
)

func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func buildPSConnectionString(host string, port int, instance, authType, user, pass string, trustCert bool) string {
	server := strings.TrimSpace(host)
	if server == "" {
		server = "localhost"
	}
	if instance != "" {
		server = server + `\` + instance
	} else if port > 0 && port != 1433 {
		server = fmt.Sprintf("%s,%d", server, port)
	}
	var parts []string
	parts = append(parts, "Server="+server)
	parts = append(parts, "Database=master")
	parts = append(parts, "Connection Timeout=30")
	if trustCert {
		parts = append(parts, "TrustServerCertificate=True")
	}
	if strings.EqualFold(authType, "windows") || (user == "" && pass == "") {
		parts = append(parts, "Integrated Security=True")
	} else {
		parts = append(parts, "User ID="+user)
		parts = append(parts, "Password="+pass)
	}
	return strings.Join(parts, ";")
}

// buildDiscoveryPS builds a pure-.NET System.Data.SqlClient PowerShell script that outputs JSON.
// Works out of the box on Windows Server 2016–2025 without sqlcmd or dbatools.
func buildDiscoveryPS(connStr, outJSON string) string {
	return fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$connStr = %s
$outFile = %s
$conn = New-Object System.Data.SqlClient.SqlConnection($connStr)
try {
  $conn.Open()
  $cmd = $conn.CreateCommand()
  $cmd.CommandTimeout = 60
  $cmd.CommandText = @"
SELECT
  CAST(SERVERPROPERTY('ProductVersion') AS NVARCHAR(128)) AS product_version,
  CAST(SERVERPROPERTY('ProductMajorVersion') AS NVARCHAR(32)) AS major_version,
  CAST(SERVERPROPERTY('Edition') AS NVARCHAR(256)) AS edition,
  ISNULL(CAST(SERVERPROPERTY('EngineEdition') AS INT), 0) AS engine_edition,
  ISNULL(CAST(SERVERPROPERTY('InstanceDefaultDataPath') AS NVARCHAR(512)), N'') AS default_data_path,
  ISNULL(CAST(SERVERPROPERTY('InstanceDefaultLogPath') AS NVARCHAR(512)), N'') AS default_log_path,
  ISNULL(CAST(SERVERPROPERTY('InstanceDefaultBackupPath') AS NVARCHAR(512)), N'') AS default_backup_path;
"@
  $r = $cmd.ExecuteReader()
  $info = @{}
  if ($r.Read()) {
    $info = @{
      product_version = [string]$r['product_version']
      major_version = [string]$r['major_version']
      edition = [string]$r['edition']
      engine_edition = [int]$r['engine_edition']
      default_data_path = [string]$r['default_data_path']
      default_log_path = [string]$r['default_log_path']
      default_backup_path = [string]$r['default_backup_path']
    }
  }
  $r.Close()

  $cmd2 = $conn.CreateCommand()
  $cmd2.CommandTimeout = 60
  $cmd2.CommandText = @"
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
SELECT d.name, d.recovery_model_desc, d.compatibility_level, ISNULL(s.size_mb, 0) AS size_mb,
       d.state_desc, CASE WHEN d.database_id <= 4 THEN 1 ELSE 0 END AS is_system,
       b.last_full, b.last_diff, b.last_log
FROM sys.databases d
LEFT JOIN db_sizes s ON s.database_id = d.database_id
LEFT JOIN last_bkp b ON b.database_name = d.name
WHERE d.name <> N'tempdb'
ORDER BY is_system ASC, d.name ASC;
"@
  $r2 = $cmd2.ExecuteReader()
  $dbs = @()
  while ($r2.Read()) {
    $lf = if ($r2['last_full'] -is [DBNull]) { '' } else { ([datetime]$r2['last_full']).ToUniversalTime().ToString('o') }
    $ld = if ($r2['last_diff'] -is [DBNull]) { '' } else { ([datetime]$r2['last_diff']).ToUniversalTime().ToString('o') }
    $ll = if ($r2['last_log'] -is [DBNull])  { '' } else { ([datetime]$r2['last_log']).ToUniversalTime().ToString('o') }
    $dbs += @{
      name = [string]$r2['name']
      recovery_model = [string]$r2['recovery_model_desc']
      compatibility_level = [int]$r2['compatibility_level']
      size_mb = [double]$r2['size_mb']
      state_desc = [string]$r2['state_desc']
      is_system = ([int]$r2['is_system'] -eq 1)
      last_full_at = $lf
      last_diff_at = $ld
      last_log_at = $ll
    }
  }
  $r2.Close()

  @{ instance = $info; databases = $dbs } | ConvertTo-Json -Depth 6 | Set-Content -Path $outFile -Encoding UTF8
} catch {
  @{ error = $_.Exception.Message } | ConvertTo-Json -Depth 4 | Set-Content -Path $outFile -Encoding UTF8
  exit 1
} finally {
  $conn.Close()
}
`, psQuote(connStr), psQuote(outJSON))
}

// buildBackupPS generates the PowerShell script that executes BACKUP, optional VERIFYONLY,
// HEADERONLY, and FILELISTONLY inside the Windows guest VM and writes metadata JSON.
func buildBackupPS(connStr, backupSQL, fallbackBackupSQL, verifySQL, headerSQL, fileListSQL, outJSON string) string {
	return fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$connStr = %s
$outFile = %s
$backupSQL = %s
$fallbackSQL = %s
$verifySQL = %s
$headerSQL = %s
$fileListSQL = %s
$conn = New-Object System.Data.SqlClient.SqlConnection($connStr)
try {
  $conn.Open()
  $usedFallback = $false
  $cmd = $conn.CreateCommand()
  $cmd.CommandTimeout = 0
  $cmd.CommandText = $backupSQL
  try {
    [void]$cmd.ExecuteNonQuery()
  } catch {
    if ($fallbackSQL -ne '' -and $_.Exception.Message -match 'ZSTD|ALGORITHM') {
      $usedFallback = $true
      $cmd.CommandText = $fallbackSQL
      [void]$cmd.ExecuteNonQuery()
    } else {
      throw
    }
  }

  $verified = $false
  if ($verifySQL -ne '') {
    $vcmd = $conn.CreateCommand()
    $vcmd.CommandTimeout = 0
    $vcmd.CommandText = $verifySQL
    [void]$vcmd.ExecuteNonQuery()
    $verified = $true
  }

  $hcmd = $conn.CreateCommand()
  $hcmd.CommandTimeout = 300
  $hcmd.CommandText = $headerSQL
  $hr = $hcmd.ExecuteReader()
  $header = @{}
  if ($hr.Read()) {
    $header = @{
      first_lsn = [string]$hr['FirstLSN']
      last_lsn = [string]$hr['LastLSN']
      checkpoint_lsn = [string]$hr['CheckpointLSN']
      database_backup_lsn = [string]$hr['DatabaseBackupLSN']
      recovery_model = [string]$hr['RecoveryModel']
      compatibility_level = [int]$hr['CompatibilityLevel']
      backup_size = [int64]$hr['BackupSize']
    }
  }
  $hr.Close()

  $fcmd = $conn.CreateCommand()
  $fcmd.CommandTimeout = 300
  $fcmd.CommandText = $fileListSQL
  $fr = $fcmd.ExecuteReader()
  $files = @()
  while ($fr.Read()) {
    $files += @{
      logical_name = [string]$fr['LogicalName']
      physical_name = [string]$fr['PhysicalName']
      type = [string]$fr['Type']
      size = [int64]$fr['Size']
    }
  }
  $fr.Close()

  @{ used_fallback = $usedFallback; verified = $verified; header = $header; files = $files } | ConvertTo-Json -Depth 6 | Set-Content -Path $outFile -Encoding UTF8
} catch {
  @{ error = $_.Exception.Message } | ConvertTo-Json -Depth 4 | Set-Content -Path $outFile -Encoding UTF8
  exit 1
} finally {
  $conn.Close()
}
`, psQuote(connStr), psQuote(outJSON), psQuote(backupSQL), psQuote(fallbackBackupSQL), psQuote(verifySQL), psQuote(headerSQL), psQuote(fileListSQL))
}

// buildRestorePS executes a list of ordered T-SQL restore statements inside the Windows guest VM.
func buildRestorePS(connStr string, stmts []string, outJSON string) string {
	var quoted []string
	for _, s := range stmts {
		quoted = append(quoted, psQuote(s))
	}
	arr := "@(" + strings.Join(quoted, ", ") + ")"
	return fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$connStr = %s
$outFile = %s
$stmts = %s
$conn = New-Object System.Data.SqlClient.SqlConnection($connStr)
try {
  $conn.Open()
  $idx = 0
  foreach ($sql in $stmts) {
    $idx++
    $cmd = $conn.CreateCommand()
    $cmd.CommandTimeout = 0
    $cmd.CommandText = $sql
    [void]$cmd.ExecuteNonQuery()
  }
  @{ ok = $true; steps_executed = $idx } | ConvertTo-Json -Depth 4 | Set-Content -Path $outFile -Encoding UTF8
} catch {
  @{ ok = $false; error = $_.Exception.Message } | ConvertTo-Json -Depth 4 | Set-Content -Path $outFile -Encoding UTF8
  exit 1
} finally {
  $conn.Close()
}
`, psQuote(connStr), psQuote(outJSON), arr)
}
