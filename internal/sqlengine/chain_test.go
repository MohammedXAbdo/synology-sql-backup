package sqlengine

import (
	"strings"
	"testing"
	"time"
)

func TestVersionsAndCompression(t *testing.T) {
	v25 := DetectVersion("17.0.5035.5", "Enterprise Edition (64-bit)", 3)
	if !v25.Supported || !v25.SupportsZSTD || v25.Name != "SQL Server 2025" || v25.DefaultCompat != 170 {
		t.Fatalf("unexpected SQL 2025 detection: %+v", v25)
	}
	algo, gz := ResolveCompression("auto_smart", 17, "Enterprise Edition")
	if algo != "ZSTD" || gz {
		t.Fatalf("expected ZSTD native on SQL 2025 Enterprise, got algo=%q gz=%v", algo, gz)
	}
	algo, gz = ResolveCompression("sql_zstd", 17, "Enterprise Edition")
	if algo != "ZSTD" || gz {
		t.Fatalf("expected ZSTD for sql_zstd on SQL 2025 Enterprise, got algo=%q gz=%v", algo, gz)
	}
	algo, gz = ResolveCompression("sql_native", 17, "Enterprise Edition")
	if algo != "MSZIP" || gz {
		t.Fatalf("expected MSZIP for sql_native on SQL 2025 Enterprise, got algo=%q gz=%v", algo, gz)
	}
	algo, gz = ResolveCompression("none", 17, "Enterprise Edition")
	if algo != "NO_COMPRESSION" || gz {
		t.Fatalf("expected NO_COMPRESSION for none on Enterprise, got algo=%q gz=%v", algo, gz)
	}
	algo, gz = ResolveCompression("nas_gzip", 17, "Enterprise Edition")
	if algo != "NO_COMPRESSION" || !gz {
		t.Fatalf("expected NO_COMPRESSION + gzip for nas_gzip on Enterprise, got algo=%q gz=%v", algo, gz)
	}
	algo, gz = ResolveCompression("none", 16, "Express Edition (64-bit)")
	if algo != "" || gz {
		t.Fatalf("expected empty algo (no NO_COMPRESSION) for none on Express, got algo=%q gz=%v", algo, gz)
	}

	// Express edition cannot use native WITH COMPRESSION (error 1844)
	algo, gz = ResolveCompression("sql_native", 16, "Express Edition (64-bit)")
	if algo != "" || !gz {
		t.Fatalf("expected NAS gzip fallback on Express, got algo=%q gz=%v", algo, gz)
	}

	if err := ValidateCrossServerRestore(13, 17); err != nil {
		t.Fatalf("expected 2016->2025 upgrade restore allowed, got %v", err)
	}
	if err := ValidateCrossServerRestore(17, 15); err == nil {
		t.Fatal("expected 2025->2019 downgrade restore blocked")
	}
	if err := ValidateCrossServerRestore(12, 16); err == nil {
		t.Fatal("expected SQL 2014 backup rejected as unsupported (<2016)")
	}
}

func TestBuildBackupAndRestoreSQL(t *testing.T) {
	bkp := BuildBackupSQL(BackupCommandOptions{
		DatabaseName: "ERP]Prod",
		BackupType:   "FULL",
		DiskPath:     `C:\Backups\ERP's.bak`,
		BackupName:   "ERP Full",
		Checksum:     true,
		CopyOnly:     true,
		SQLAlgo:      "ZSTD",
	})
	if !strings.Contains(bkp, "[ERP]]Prod]") || !strings.Contains(bkp, "N'C:\\Backups\\ERP''s.bak'") || !strings.Contains(bkp, "COMPRESSION (ALGORITHM = ZSTD)") || !strings.Contains(bkp, "COPY_ONLY") || !strings.Contains(bkp, "CHECKSUM") {
		t.Fatalf("unexpected backup SQL: %s", bkp)
	}
	noComp := BuildBackupSQL(BackupCommandOptions{
		DatabaseName: "ERP",
		BackupType:   "FULL",
		DiskPath:     `C:\Backups\ERP.bak`,
		SQLAlgo:      "NO_COMPRESSION",
	})
	if !strings.Contains(noComp, "NO_COMPRESSION") {
		t.Fatalf("expected NO_COMPRESSION in SQL: %s", noComp)
	}

	// SingleUser without Overwrite must not emit SET MULTI_USER
	noOverwrite := BuildRestorePlanSQL(RestorePlanOptions{
		TargetDB:   "ERP_New",
		Overwrite:  false,
		SingleUser: true,
		Steps:      []RestoreStep{{BackupType: "FULL", DiskPath: `C:\tmp\full.bak`}},
	})
	if len(noOverwrite) != 1 || strings.Contains(noOverwrite[0], "MULTI_USER") {
		t.Fatalf("expected single statement without MULTI_USER, got %v", noOverwrite)
	}

	stopAt := time.Date(2026, 12, 24, 14, 30, 15, 0, time.UTC)
	stmts := BuildRestorePlanSQL(RestorePlanOptions{
		TargetDB:   "ERP_Restore",
		Overwrite:  false,
		SingleUser: false,
		Steps: []RestoreStep{
			{BackupType: "FULL", DiskPath: `C:\tmp\full.bak`},
			{BackupType: "DIFF", DiskPath: `C:\tmp\diff.dif`},
			{BackupType: "LOG", DiskPath: `C:\tmp\log1.trn`},
			{BackupType: "LOG", DiskPath: `C:\tmp\log2.trn`},
		},
		FileMoves: SuggestFileMoves([]LogicalFile{
			{LogicalName: "ERP_Data", PhysicalName: `D:\SQL\ERP.mdf`, Type: "D"},
			{LogicalName: "ERP_Log", PhysicalName: `E:\SQL\ERP_log.ldf`, Type: "L"},
		}, "ERP_Restore", `F:\Data`, `G:\Logs`),
		StopAt: &stopAt,
	})
	if len(stmts) != 4 {
		t.Fatalf("expected 4 restore statements, got %d: %v", len(stmts), stmts)
	}
	if !strings.Contains(stmts[0], "NORECOVERY") || !strings.Contains(stmts[0], `MOVE N'ERP_Data' TO N'F:\Data\ERP_Restore.mdf'`) {
		t.Fatalf("unexpected FULL step SQL: %s", stmts[0])
	}
	if !strings.Contains(stmts[1], "NORECOVERY") {
		t.Fatalf("unexpected DIFF step SQL: %s", stmts[1])
	}
	if !strings.Contains(stmts[2], "NORECOVERY") {
		t.Fatalf("unexpected LOG1 step SQL: %s", stmts[2])
	}
	if !strings.Contains(stmts[3], "RECOVERY") || !strings.Contains(stmts[3], "STOPAT = N'2026-12-24T14:30:15'") {
		t.Fatalf("unexpected final LOG step SQL: %s", stmts[3])
	}
}

func TestResolveRestoreChainAndPITR(t *testing.T) {
	base := time.Date(2026, 12, 24, 2, 0, 0, 0, time.UTC)
	records := []ChainRecord{
		{ID: "f1", DatabaseName: "ERP", BackupType: "FULL", ChainID: "f1", CompletedAt: base, Status: "completed"},
		{ID: "l1", DatabaseName: "ERP", BackupType: "LOG", ChainID: "f1", CompletedAt: base.Add(1 * time.Hour), Status: "completed"},
		{ID: "d1", DatabaseName: "ERP", BackupType: "DIFF", ChainID: "f1", CompletedAt: base.Add(4 * time.Hour), Status: "completed"},
		{ID: "l2", DatabaseName: "ERP", BackupType: "LOG", ChainID: "f1", CompletedAt: base.Add(5 * time.Hour), Status: "completed"},
		{ID: "l3", DatabaseName: "ERP", BackupType: "LOG", ChainID: "f1", CompletedAt: base.Add(6 * time.Hour), Status: "completed"},
		{ID: "l4", DatabaseName: "ERP", BackupType: "LOG", ChainID: "f1", CompletedAt: base.Add(7 * time.Hour), Status: "completed"},
	}

	targetTS := base.Add(5*time.Hour + 30*time.Minute)
	chain, err := ResolveRestoreChain(records, "", &targetTS)
	if err != nil {
		t.Fatalf("ResolveRestoreChain PITR: %v", err)
	}
	gotIDs := make([]string, len(chain))
	for i, c := range chain {
		gotIDs[i] = c.ID
	}
	// Expect f1 -> d1 -> l2 -> l3 (stops at l3 covering 07:30!)
	want := "f1,d1,l2,l3"
	if strings.Join(gotIDs, ",") != want {
		t.Fatalf("expected %s, got %s", want, strings.Join(gotIDs, ","))
	}

	// Specific LOG record l2
	chain2, err := ResolveRestoreChain(records, "l2", nil)
	if err != nil {
		t.Fatalf("ResolveRestoreChain target l2: %v", err)
	}
	if len(chain2) != 3 || chain2[0].ID != "f1" || chain2[1].ID != "d1" || chain2[2].ID != "l2" {
		t.Fatalf("unexpected chain2: %+v", chain2)
	}

	// Broken chain detection
	broken := []ChainRecord{
		{ID: "l9", DatabaseName: "ERP", BackupType: "LOG", ChainID: "missing-full", CompletedAt: base, Status: "completed"},
	}
	if _, err := ResolveRestoreChain(broken, "l9", nil); err == nil {
		t.Fatal("expected error for broken chain")
	}
}

func TestComputeExpiredChainsGFS(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	var records []ChainRecord
	// 10 daily chains
	for i := 0; i < 10; i++ {
		id := "f" + time.Date(2026, 12, 24-i, 2, 0, 0, 0, time.UTC).Format("20060102")
		records = append(records, ChainRecord{
			ID:          id,
			BackupType:  "FULL",
			ChainID:     id,
			CompletedAt: now.AddDate(0, 0, -i),
			Status:      "completed",
			Pinned:      i == 9, // pin oldest
		})
	}
	// Keep 3 chains -> expect 6 expired (pinned i==9 must be preserved)
	expired := ComputeExpiredChains(records, RetentionPolicy{Mode: "chains", Chains: 3}, now)
	if len(expired) != 6 {
		t.Fatalf("expected 6 expired chains, got %d: %v", len(expired), expired)
	}
	for _, id := range expired {
		if id == "f20261215" {
			t.Fatal("pinned chain was marked expired")
		}
	}

	// GFS: keep 2 daily, 2 weekly, 1 monthly
	expiredGFS := ComputeExpiredChains(records, RetentionPolicy{Mode: "gfs", Daily: 2, Weekly: 2, Monthly: 1}, now)
	if len(expiredGFS) == 0 {
		t.Fatal("expected GFS to expire older un-tagged chains")
	}
}
