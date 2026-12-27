package connector

import (
	"fmt"
	"strings"
)

func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func psStringArray(items []string) string {
	quoted := make([]string, 0, len(items))
	for _, s := range items {
		quoted = append(quoted, psQuote(s))
	}
	return "@(" + strings.Join(quoted, ", ") + ")"
}

// buildSQLAuthConfig holds SQL Server connection parameters passed safely via SqlConnectionStringBuilder.
type psSQLConnConfig struct {
	Targets   []string
	AuthType  string
	User      string
	Password  string
	TrustCert bool
}

func psSQLHelper(cfg psSQLConnConfig) string {
	integrated := strings.EqualFold(cfg.AuthType, "windows") || (cfg.User == "" && cfg.Password == "")
	trust := "$false"
	if cfg.TrustCert {
		trust = "$true"
	}
	intSec := "$false"
	if integrated {
		intSec = "$true"
	}
	return fmt.Sprintf(`$targets = %s
$sqlUser = %s
$sqlPass = %s
$useIntegrated = %s
$trustCert = %s

function Open-SynoSqlConnection {
  $lastErr = $null
  foreach ($ds in $targets) {
    $b = New-Object System.Data.SqlClient.SqlConnectionStringBuilder
    $b['Data Source'] = $ds
    $b['Initial Catalog'] = 'master'
    $b['Connect Timeout'] = 20
    $b['TrustServerCertificate'] = $trustCert
    if ($useIntegrated) {
      $b['Integrated Security'] = $true
    } else {
      $b['User ID'] = $sqlUser
      $b['Password'] = $sqlPass
    }
    $c = New-Object System.Data.SqlClient.SqlConnection($b.ConnectionString)
    try {
      $c.Open()
      return $c
    } catch {
      $lastErr = $_.Exception.Message
      try { $c.Dispose() } catch {}
    }
  }
  throw "SQL connection failed (tried $($targets -join ', ')): $lastErr"
}

function Safe-Str($v) { if ($v -is [DBNull] -or $null -eq $v) { '' } else { [string]$v } }
function Safe-Int($v) { if ($v -is [DBNull] -or $null -eq $v) { 0 } else { [int]$v } }
function Safe-Int64($v) { if ($v -is [DBNull] -or $null -eq $v) { [int64]0 } else { [int64]$v } }
`, psStringArray(cfg.Targets), psQuote(cfg.User), psQuote(cfg.Password), intSec, trust)
}

// buildDiscoveryPS builds a pure-.NET System.Data.SqlClient PowerShell script that outputs JSON.
// Uses SqlConnectionStringBuilder so special characters in passwords never break parsing, and tries
// local candidate targets first inside Windows Server 2016–2025 VMs.
func buildDiscoveryPS(cfg psSQLConnConfig, outJSON string) string {
	return fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$outFile = %s
%s
$conn = $null
try {
  $conn = Open-SynoSqlConnection
  $cmd = $conn.CreateCommand()
  $cmd.CommandTimeout = 60
  $cmd.CommandText = @"
SELECT
  ISNULL(CAST(SERVERPROPERTY('MachineName') AS NVARCHAR(128)), N'') AS machine_name,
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
      machine_name = Safe-Str $r['machine_name']
      product_version = Safe-Str $r['product_version']
      major_version = Safe-Str $r['major_version']
      edition = Safe-Str $r['edition']
      engine_edition = Safe-Int $r['engine_edition']
      default_data_path = Safe-Str $r['default_data_path']
      default_log_path = Safe-Str $r['default_log_path']
      default_backup_path = Safe-Str $r['default_backup_path']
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
      name = Safe-Str $r2['name']
      recovery_model = Safe-Str $r2['recovery_model_desc']
      compatibility_level = Safe-Int $r2['compatibility_level']
      size_mb = [double]$r2['size_mb']
      state_desc = Safe-Str $r2['state_desc']
      is_system = ((Safe-Int $r2['is_system']) -eq 1)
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
  if ($null -ne $conn) { $conn.Close() }
}
`, psQuote(outJSON), psSQLHelper(cfg))
}

// buildBackupPS generates the PowerShell script that executes BACKUP, optional VERIFYONLY,
// HEADERONLY, and FILELISTONLY inside the Windows guest VM, streaming live progress/logs to progressJSON.
func buildBackupPS(cfg psSQLConnConfig, backupSQL, fallbackBackupSQL, verifySQL, headerSQL, fileListSQL, progressJSON, outJSON string) string {
	return fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$outFile = %s
$progressFile = %s
$backupSQL = %s
$fallbackSQL = %s
$verifySQL = %s
$headerSQL = %s
$fileListSQL = %s
%s
$script:synoLogs = @()
$script:curPhase = 'sql_backup'
$script:sqlPct = 0
$script:verifyStatus = if ($verifySQL -ne '') { 'pending' } else { 'skipped' }
$script:verifyPct = if ($verifySQL -ne '') { 0 } else { 100 }
$script:curStep = 'Starting SQL Server backup'

function Write-SynoProgress {
  if ($progressFile -eq '') { return }
  try {
    $payload = @{
      phase = $script:curPhase
      sql_pct = $script:sqlPct
      verify_status = $script:verifyStatus
      verify_pct = $script:verifyPct
      step = $script:curStep
      logs = $script:synoLogs
    } | ConvertTo-Json -Depth 4 -Compress
    [System.IO.File]::WriteAllText($progressFile, $payload, [System.Text.Encoding]::UTF8)
  } catch {}
}

function Add-SynoLog($level, $msg) {
  $ts = (Get-Date).ToUniversalTime().ToString('o')
  $script:synoLogs += @{ ts = $ts; level = $level; msg = [string]$msg }
  if ($script:synoLogs.Count -gt 120) {
    $script:synoLogs = $script:synoLogs[($script:synoLogs.Count - 120)..($script:synoLogs.Count - 1)]
  }
  Write-SynoProgress
}

$conn = $null
try {
  $script:curPhase = 'connect'
  $script:curStep = 'Connecting to SQL Server inside VM'
  Add-SynoLog 'INIT' 'Connecting to SQL Server inside VM...'
  $conn = Open-SynoSqlConnection
  $conn.FireInfoMessageEventOnUserErrors = $false
  $conn.add_InfoMessage({
    param($sender, $eventArgs)
    foreach ($e in $eventArgs.Errors) {
      $m = [string]$e.Message
      if ($m -match '(\d+)\s+percent') {
        $pct = [int]$matches[1]
        if ($script:curPhase -eq 'sql_backup') {
          $script:sqlPct = $pct
          $script:curStep = "SQL Server BACKUP: $pct%%"
          Write-SynoProgress
        } elseif ($script:curPhase -eq 'verify') {
          $script:verifyPct = $pct
          $script:curStep = "RESTORE VERIFYONLY: $pct%%"
          Write-SynoProgress
        }
      } elseif ($m -match 'processed|valid|successfully') {
        Add-SynoLog $(if ($script:curPhase -eq 'verify') { 'VERIFY' } else { 'SQL' }) $m
      }
    }
  })

  $usedFallback = $false
  $script:curPhase = 'sql_backup'
  $script:sqlPct = 5
  $script:curStep = 'Executing SQL Server BACKUP'
  Add-SynoLog 'SQL' 'Running SQL Server BACKUP command...'
  $cmd = $conn.CreateCommand()
  $cmd.CommandTimeout = 0
  $cmd.CommandText = $backupSQL
  try {
    [void]$cmd.ExecuteNonQuery()
  } catch {
    if ($fallbackSQL -ne '' -and $_.Exception.Message -match 'ZSTD|ALGORITHM') {
      $usedFallback = $true
      Add-SynoLog 'WARN' 'ZSTD algorithm not accepted on this build; falling back to native COMPRESSION'
      $cmd.CommandText = $fallbackSQL
      [void]$cmd.ExecuteNonQuery()
    } else {
      throw
    }
  }
  $script:sqlPct = 100
  Add-SynoLog 'OK' 'SQL Server BACKUP finished on guest staging disk'

  $verified = $false
  if ($verifySQL -ne '') {
    $script:curPhase = 'verify'
    $script:verifyStatus = 'running'
    $script:verifyPct = 5
    $script:curStep = 'Running RESTORE VERIFYONLY integrity check'
    Add-SynoLog 'VERIFY' 'Starting RESTORE VERIFYONLY integrity check...'
    $vcmd = $conn.CreateCommand()
    $vcmd.CommandTimeout = 0
    $vcmd.CommandText = $verifySQL
    [void]$vcmd.ExecuteNonQuery()
    $verified = $true
    $script:verifyStatus = 'passed'
    $script:verifyPct = 100
    Add-SynoLog 'OK' 'RESTORE VERIFYONLY passed — backup set is valid'
  } else {
    $script:verifyStatus = 'skipped'
    $script:verifyPct = 100
    Add-SynoLog 'VERIFY' 'RESTORE VERIFYONLY skipped by task policy'
  }

  $script:curPhase = 'metadata'
  $script:curStep = 'Reading backup header & LSN metadata'
  Write-SynoProgress
  $hcmd = $conn.CreateCommand()
  $hcmd.CommandTimeout = 300
  $hcmd.CommandText = $headerSQL
  $hr = $hcmd.ExecuteReader()
  $header = @{}
  if ($hr.Read()) {
    $header = @{
      first_lsn = Safe-Str $hr['FirstLSN']
      last_lsn = Safe-Str $hr['LastLSN']
      checkpoint_lsn = Safe-Str $hr['CheckpointLSN']
      database_backup_lsn = Safe-Str $hr['DatabaseBackupLSN']
      recovery_model = Safe-Str $hr['RecoveryModel']
      compatibility_level = Safe-Int $hr['CompatibilityLevel']
      backup_size = Safe-Int64 $hr['BackupSize']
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
      logical_name = Safe-Str $fr['LogicalName']
      physical_name = Safe-Str $fr['PhysicalName']
      type = Safe-Str $fr['Type']
      size = Safe-Int64 $fr['Size']
    }
  }
  $fr.Close()

  @{ used_fallback = $usedFallback; verified = $verified; header = $header; files = $files } | ConvertTo-Json -Depth 6 | Set-Content -Path $outFile -Encoding UTF8
} catch {
  if ($script:curPhase -eq 'verify') {
    $script:verifyStatus = 'failed'
  }
  Add-SynoLog 'ERROR' $_.Exception.Message
  @{ error = $_.Exception.Message } | ConvertTo-Json -Depth 4 | Set-Content -Path $outFile -Encoding UTF8
  exit 1
} finally {
  if ($null -ne $conn) { $conn.Close() }
}
`, psQuote(outJSON), psQuote(progressJSON), psQuote(backupSQL), psQuote(fallbackBackupSQL), psQuote(verifySQL), psQuote(headerSQL), psQuote(fileListSQL), psSQLHelper(cfg))
}

// buildRestorePS executes a list of ordered T-SQL restore statements inside the Windows guest VM.
func buildRestorePS(cfg psSQLConnConfig, stmts []string, outJSON string) string {
	return fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$outFile = %s
$stmts = %s
%s
$conn = $null
try {
  $conn = Open-SynoSqlConnection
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
  if ($null -ne $conn) { $conn.Close() }
}
`, psQuote(outJSON), psStringArray(stmts), psSQLHelper(cfg))
}
