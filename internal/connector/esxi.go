package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/vmware/govmomi"
	"github.com/vmware/govmomi/find"
	"github.com/vmware/govmomi/guest"
	"github.com/vmware/govmomi/view"
	"github.com/vmware/govmomi/vim25/mo"
	"github.com/vmware/govmomi/vim25/soap"
	"github.com/vmware/govmomi/vim25/types"

	"synosqlbackup/internal/crypto"
	"synosqlbackup/internal/db"
	"synosqlbackup/internal/sqlengine"
)

// ESXiConnector implements Mode 2: Agentless ESXi / vCenter API + VMware Tools Guest Operations.
// No SQL port (1433) or SMB port (445) needs to be exposed from the Windows Server VM.
type ESXiConnector struct {
	srv     *db.Server
	secrets ServerSecrets
}

func buildESXiURL(host, user, pass string) (*url.URL, error) {
	h := strings.TrimSpace(host)
	if h == "" {
		return nil, errors.New("ESXi / vCenter host is required")
	}
	if !strings.HasPrefix(h, "http://") && !strings.HasPrefix(h, "https://") {
		h = "https://" + h
	}
	u, err := soap.ParseURL(h)
	if err != nil {
		return nil, fmt.Errorf("invalid ESXi URL %q: %w", host, err)
	}
	u.User = url.UserPassword(user, pass)
	return u, nil
}

// ListESXiVMs connects to ESXi or vCenter and enumerates all VMs with VMware Tools status.
func ListESXiVMs(ctx context.Context, host, user, pass string, insecure bool) ([]VMInfo, error) {
	u, err := buildESXiURL(host, user, pass)
	if err != nil {
		return nil, err
	}
	c, err := govmomi.NewClient(ctx, u, insecure)
	if err != nil {
		return nil, fmt.Errorf("connect ESXi/vCenter %s: %w", u.Host, err)
	}
	defer func() { _ = c.Logout(ctx) }()

	m := view.NewManager(c.Client)
	v, err := m.CreateContainerView(ctx, c.ServiceContent.RootFolder, []string{"VirtualMachine"}, true)
	if err != nil {
		return nil, fmt.Errorf("create VM container view: %w", err)
	}
	defer func() { _ = v.Destroy(ctx) }()

	var vms []mo.VirtualMachine
	if err := v.Retrieve(ctx, []string{"VirtualMachine"}, []string{"name", "runtime.powerState", "guest"}, &vms); err != nil {
		return nil, fmt.Errorf("retrieve VMs: %w", err)
	}

	out := make([]VMInfo, 0, len(vms))
	for _, vm := range vms {
		tools := ""
		guestName := ""
		ip := ""
		if vm.Guest != nil {
			tools = string(vm.Guest.ToolsRunningStatus)
			guestName = vm.Guest.GuestFullName
			ip = vm.Guest.IpAddress
		}
		out = append(out, VMInfo{
			MoRef:              vm.Reference().Value,
			Name:               vm.Name,
			PowerState:         string(vm.Runtime.PowerState),
			GuestFullName:      guestName,
			ToolsRunningStatus: tools,
			IPAddress:          ip,
		})
	}
	return out, nil
}

func (e *ESXiConnector) connectVM(ctx context.Context) (*govmomi.Client, *guest.OperationsManager, *types.NamePasswordAuthentication, error) {
	u, err := buildESXiURL(e.srv.ESXiHost, e.srv.ESXiUser, e.secrets.ESXiPassword)
	if err != nil {
		return nil, nil, nil, err
	}
	c, err := govmomi.NewClient(ctx, u, e.srv.ESXiInsecure)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("connect ESXi/vCenter: %w", err)
	}

	var ref types.ManagedObjectReference
	if e.srv.VMMoRef != "" {
		ref = types.ManagedObjectReference{Type: "VirtualMachine", Value: e.srv.VMMoRef}
	} else {
		finder := find.NewFinder(c.Client, true)
		dc, dcErr := finder.DefaultDatacenter(ctx)
		if dcErr != nil {
			_ = c.Logout(ctx)
			return nil, nil, nil, fmt.Errorf("find ESXi datacenter: %w", dcErr)
		}
		finder.SetDatacenter(dc)
		vm, vmErr := finder.VirtualMachine(ctx, e.srv.VMName)
		if vmErr != nil {
			_ = c.Logout(ctx)
			return nil, nil, nil, fmt.Errorf("find VM %q: %w", e.srv.VMName, vmErr)
		}
		ref = vm.Reference()
	}

	ops := guest.NewOperationsManager(c.Client, ref)
	auth := &types.NamePasswordAuthentication{
		GuestAuthentication: types.GuestAuthentication{InteractiveSession: false},
		Username:            e.srv.GuestUser,
		Password:            e.secrets.GuestPassword,
	}
	return c, ops, auth, nil
}

func (e *ESXiConnector) runGuestPS(ctx context.Context, c *govmomi.Client, ops *guest.OperationsManager, auth *types.NamePasswordAuthentication, script string, outJSON string) ([]byte, error) {
	fm, err := ops.FileManager(ctx)
	if err != nil {
		return nil, fmt.Errorf("guest FileManager: %w", err)
	}
	pm, err := ops.ProcessManager(ctx)
	if err != nil {
		return nil, fmt.Errorf("guest ProcessManager: %w", err)
	}

	scriptPath := fmt.Sprintf(`C:\Windows\Temp\synosql_%s.ps1`, uuid.NewString()[:8])
	defer func() {
		_ = fm.DeleteFile(ctx, auth, scriptPath)
		_ = fm.DeleteFile(ctx, auth, outJSON)
	}()

	scriptBytes := []byte(script)
	attr := types.GuestFileAttributes{}
	uploadRaw, err := fm.InitiateFileTransferToGuest(ctx, auth, scriptPath, &attr, int64(len(scriptBytes)), true)
	if err != nil {
		return nil, fmt.Errorf("initiate script upload to guest: %w", err)
	}
	uploadURL, err := rewriteESXiTransferURL(uploadRaw, e.srv.ESXiHost)
	if err != nil {
		return nil, fmt.Errorf("invalid guest upload URL: %w", err)
	}
	p := soap.DefaultUpload
	if err := c.Client.Upload(ctx, bytes.NewReader(scriptBytes), uploadURL, &p); err != nil {
		return nil, fmt.Errorf("upload PowerShell script to guest: %w", err)
	}

	spec := types.GuestProgramSpec{
		ProgramPath: `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`,
		Arguments:   fmt.Sprintf(`-NoProfile -NonInteractive -ExecutionPolicy Bypass -File "%s"`, scriptPath),
	}
	pid, err := pm.StartProgram(ctx, auth, &spec)
	if err != nil {
		return nil, fmt.Errorf("start PowerShell inside VM: %w", err)
	}

	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
		procs, err := pm.ListProcesses(ctx, auth, []int64{pid})
		if err != nil {
			continue
		}
		if len(procs) > 0 && procs[0].EndTime != nil {
			break
		}
	}

	ftInfo, err := fm.InitiateFileTransferFromGuest(ctx, auth, outJSON)
	if err != nil {
		return nil, fmt.Errorf("download guest result JSON: %w", err)
	}
	dlURL, err := rewriteESXiTransferURL(ftInfo.Url, e.srv.ESXiHost)
	if err != nil {
		return nil, fmt.Errorf("invalid guest download URL: %w", err)
	}
	rc, _, err := c.Client.Download(ctx, dlURL, &soap.DefaultDownload)
	if err != nil {
		return nil, fmt.Errorf("fetch guest JSON: %w", err)
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		return nil, err
	}
	// Strip UTF-8 BOM emitted by PowerShell 5.1 Set-Content -Encoding UTF8.
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	return data, nil
}

// rewriteESXiTransferURL replaces "*" hostnames returned by ESXi with the real ESXi host.
func rewriteESXiTransferURL(raw, esxiHost string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if u.Hostname() == "*" || u.Hostname() == "" {
		cleanHost := strings.TrimPrefix(strings.TrimPrefix(esxiHost, "https://"), "http://")
		cleanHost = strings.TrimRight(strings.Split(cleanHost, "/")[0], "/")
		u.Host = cleanHost
	}
	return u, nil
}

func (e *ESXiConnector) Discover(ctx context.Context) (*DiscoveryResult, error) {
	c, ops, auth, err := e.connectVM(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Logout(ctx) }()

	sqlHost := e.srv.Host
	if sqlHost == "" {
		sqlHost = "localhost"
	}
	connStr := buildPSConnectionString(sqlHost, e.srv.SQLPort, e.srv.SQLInstance, e.srv.SQLAuthType, e.srv.SQLUser, e.secrets.SQLPassword, e.srv.TrustCert)
	outJSON := fmt.Sprintf(`C:\Windows\Temp\synosql_disc_%s.json`, uuid.NewString()[:8])
	raw, err := e.runGuestPS(ctx, c, ops, auth, buildDiscoveryPS(connStr, outJSON), outJSON)
	if err != nil {
		return nil, err
	}

	var resp struct {
		Error    string `json:"error"`
		Instance struct {
			ProductVersion string `json:"product_version"`
			Edition        string `json:"edition"`
			EngineEdition  int    `json:"engine_edition"`
			DefaultData    string `json:"default_data_path"`
			DefaultLog     string `json:"default_log_path"`
			DefaultBkp     string `json:"default_backup_path"`
		} `json:"instance"`
		Databases []db.DatabaseInfo `json:"databases"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("parse guest discovery JSON: %w (raw: %s)", err, string(raw))
	}
	if resp.Error != "" {
		return nil, fmt.Errorf("guest SQL discovery error: %s", resp.Error)
	}
	vInfo := sqlengine.DetectVersion(resp.Instance.ProductVersion, resp.Instance.Edition, resp.Instance.EngineEdition)
	for i := range resp.Databases {
		resp.Databases[i].DefaultDataPath = resp.Instance.DefaultData
		resp.Databases[i].DefaultLogPath = resp.Instance.DefaultLog
	}
	return &DiscoveryResult{
		VersionInfo:     vInfo,
		DefaultDataPath: resp.Instance.DefaultData,
		DefaultLogPath:  resp.Instance.DefaultLog,
		DefaultBkpPath:  resp.Instance.DefaultBkp,
		Databases:       resp.Databases,
	}, nil
}

func (e *ESXiConnector) RunBackup(ctx context.Context, req BackupRequest) (*BackupResult, error) {
	started := time.Now().UTC()
	c, ops, auth, err := e.connectVM(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Logout(ctx) }()

	sqlHost := e.srv.Host
	if sqlHost == "" {
		sqlHost = "localhost"
	}
	connStr := buildPSConnectionString(sqlHost, e.srv.SQLPort, e.srv.SQLInstance, e.srv.SQLAuthType, e.srv.SQLUser, e.secrets.SQLPassword, e.srv.TrustCert)
	staging := e.srv.StagingPath
	if staging == "" {
		staging = e.srv.DefaultBkpPath
	}
	if staging == "" {
		staging = `C:\Windows\Temp`
	}
	guestBkpPath := strings.TrimRight(staging, `\`) + fmt.Sprintf(`\synosql_%s_%s.bak`, req.BackupType, uuid.NewString()[:8])

	sqlAlgo, nasGzip := sqlengine.ResolveCompression(req.CompressionMode, e.srv.SQLMajorVersion, e.srv.SQLEdition)
	bkpSQL := sqlengine.BuildBackupSQL(sqlengine.BackupCommandOptions{
		DatabaseName: req.DatabaseName,
		BackupType:   req.BackupType,
		DiskPath:     guestBkpPath,
		BackupName:   fmt.Sprintf("SynoSQLBackup %s %s", req.DatabaseName, req.BackupType),
		Checksum:     req.Checksum,
		CopyOnly:     req.CopyOnly,
		SQLAlgo:      sqlAlgo,
	})
	fallbackSQL := ""
	if sqlAlgo == "ZSTD" {
		fallbackSQL = sqlengine.BuildBackupSQL(sqlengine.BackupCommandOptions{
			DatabaseName: req.DatabaseName,
			BackupType:   req.BackupType,
			DiskPath:     guestBkpPath,
			BackupName:   fmt.Sprintf("SynoSQLBackup %s %s", req.DatabaseName, req.BackupType),
			Checksum:     req.Checksum,
			CopyOnly:     req.CopyOnly,
			SQLAlgo:      "MSZIP",
		})
	}
	verifySQL := ""
	if req.VerifyOnly {
		verifySQL = sqlengine.BuildVerifyOnlySQL(guestBkpPath, req.Checksum)
	}

	if req.Progressf != nil {
		req.Progressf(20, "Executing SQL backup inside ESXi VM via VMware Tools", 0)
	}
	if req.Logf != nil {
		req.Logf("Running via ESXi Guest Operations on VM %s: %s", e.srv.VMName, bkpSQL)
	}

	fm, err := ops.FileManager(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = fm.DeleteFile(ctx, auth, guestBkpPath)
	}()

	outJSON := fmt.Sprintf(`C:\Windows\Temp\synosql_bkp_%s.json`, uuid.NewString()[:8])
	script := buildBackupPS(connStr, bkpSQL, fallbackSQL, verifySQL, sqlengine.BuildHeaderOnlySQL(guestBkpPath), sqlengine.BuildFileListOnlySQL(guestBkpPath), outJSON)
	raw, err := e.runGuestPS(ctx, c, ops, auth, script, outJSON)
	if err != nil {
		return nil, err
	}

	var resp struct {
		Error        string `json:"error"`
		UsedFallback bool   `json:"used_fallback"`
		Verified     bool   `json:"verified"`
		Header       struct {
			FirstLSN       string `json:"first_lsn"`
			LastLSN        string `json:"last_lsn"`
			CheckpointLSN  string `json:"checkpoint_lsn"`
			DatabaseBkpLSN string `json:"database_backup_lsn"`
			RecoveryModel  string `json:"recovery_model"`
			CompatLevel    int    `json:"compatibility_level"`
		} `json:"header"`
		Files []sqlengine.LogicalFile `json:"files"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("parse guest backup metadata: %w", err)
	}
	if resp.Error != "" {
		return nil, fmt.Errorf("guest SQL backup error: %s", resp.Error)
	}
	if resp.UsedFallback {
		sqlAlgo = "MSZIP"
	}

	if req.Progressf != nil {
		req.Progressf(65, "Downloading backup over ESXi HTTPS channel", 0)
	}
	ftInfo, err := fm.InitiateFileTransferFromGuest(ctx, auth, guestBkpPath)
	if err != nil {
		return nil, fmt.Errorf("initiate backup download from ESXi guest: %w", err)
	}
	dlURL, err := rewriteESXiTransferURL(ftInfo.Url, e.srv.ESXiHost)
	if err != nil {
		return nil, fmt.Errorf("invalid guest backup download URL: %w", err)
	}
	rc, _, err := c.Client.Download(ctx, dlURL, &soap.DefaultDownload)
	if err != nil {
		return nil, fmt.Errorf("download backup from ESXi guest: %w", err)
	}
	defer rc.Close()

	res, err := writeStreamFile(req.DestFilePath, rc, crypto.ArchiveOptions{
		CompressGzip: nasGzip,
		EncryptAES:   req.EncryptAES,
		Passphrase:   req.Passphrase,
	})
	if err != nil {
		return nil, err
	}

	if req.Progressf != nil {
		req.Progressf(98, "ESXi backup stream finalized", res.StoredBytes)
	}
	return &BackupResult{
		SQLAlgo:         sqlAlgo,
		Compressed:      sqlAlgo != "" || nasGzip,
		Encrypted:       req.EncryptAES,
		Verified:        resp.Verified,
		SourceSizeBytes: res.SourceBytes,
		StoredSizeBytes: res.StoredBytes,
		SHA256:          res.SHA256,
		FirstLSN:        resp.Header.FirstLSN,
		LastLSN:         resp.Header.LastLSN,
		CheckpointLSN:   resp.Header.CheckpointLSN,
		DatabaseBkpLSN:  resp.Header.DatabaseBkpLSN,
		RecoveryModel:   resp.Header.RecoveryModel,
		CompatLevel:     resp.Header.CompatLevel,
		LogicalFiles:    resp.Files,
		StartedAt:       started,
		CompletedAt:     time.Now().UTC(),
	}, nil
}

func (e *ESXiConnector) RunRestore(ctx context.Context, req RestoreRequest) (*RestoreResult, error) {
	c, ops, auth, err := e.connectVM(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Logout(ctx) }()

	fm, err := ops.FileManager(ctx)
	if err != nil {
		return nil, err
	}

	staging := e.srv.StagingPath
	if staging == "" {
		staging = e.srv.DefaultBkpPath
	}
	if staging == "" {
		staging = `C:\Windows\Temp`
	}

	var guestFiles []string
	defer func() {
		for _, gf := range guestFiles {
			_ = fm.DeleteFile(ctx, auth, gf)
		}
	}()

	var steps []sqlengine.RestoreStep
	for i, src := range req.Chain {
		if req.Progressf != nil {
			pct := 10 + int(float64(i)/float64(max(len(req.Chain), 1))*50)
			req.Progressf(pct, fmt.Sprintf("Decrypting & uploading step %d/%d to ESXi VM", i+1, len(req.Chain)), 0)
		}
		tmpLocal, err := os.CreateTemp("", "synosql-esxi-rst-*.bak")
		if err != nil {
			return nil, err
		}
		localName := tmpLocal.Name()
		localF, err := os.Open(src.Record.FilePath)
		if err != nil {
			_ = tmpLocal.Close()
			_ = os.Remove(localName)
			return nil, err
		}
		nasGzip := src.Record.CompressionAlgo == "GZIP"
		sz, extErr := crypto.StreamExtract(tmpLocal, localF, src.Record.Encrypted, nasGzip, src.Passphrase)
		_ = localF.Close()
		_ = tmpLocal.Close()
		if extErr != nil {
			_ = os.Remove(localName)
			return nil, fmt.Errorf("extract %s: %w", src.Record.FileName, extErr)
		}

		guestPath := strings.TrimRight(staging, `\`) + fmt.Sprintf(`\synosql_rst_%d_%s.bak`, i+1, uuid.NewString()[:6])
		guestFiles = append(guestFiles, guestPath)
		attr := types.GuestFileAttributes{}
		upRaw, err := fm.InitiateFileTransferToGuest(ctx, auth, guestPath, &attr, sz, true)
		if err != nil {
			_ = os.Remove(localName)
			return nil, fmt.Errorf("initiate upload to ESXi VM: %w", err)
		}
		upURL, err := rewriteESXiTransferURL(upRaw, e.srv.ESXiHost)
		if err != nil {
			_ = os.Remove(localName)
			return nil, fmt.Errorf("invalid guest upload URL: %w", err)
		}
		rf, _ := os.Open(localName)
		p := soap.Upload{ContentLength: sz, Type: "application/octet-stream"}
		upErr := c.Client.Upload(ctx, rf, upURL, &p)
		_ = rf.Close()
		_ = os.Remove(localName)
		if upErr != nil {
			return nil, fmt.Errorf("upload restore file to ESXi VM: %w", upErr)
		}
		steps = append(steps, sqlengine.RestoreStep{
			BackupType: src.Record.BackupType,
			DiskPath:   guestPath,
			FileNumber: 1,
		})
	}

	tailPath := ""
	if req.TailLogBackup {
		tailPath = strings.TrimRight(staging, `\`) + `\synosql_taillog_` + uuid.NewString()[:6] + `.trn`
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
	sqlHost := e.srv.Host
	if sqlHost == "" {
		sqlHost = "localhost"
	}
	connStr := buildPSConnectionString(sqlHost, e.srv.SQLPort, e.srv.SQLInstance, e.srv.SQLAuthType, e.srv.SQLUser, e.secrets.SQLPassword, e.srv.TrustCert)
	outJSON := fmt.Sprintf(`C:\Windows\Temp\synosql_rst_%s.json`, uuid.NewString()[:8])

	if req.Progressf != nil {
		req.Progressf(70, "Running RESTORE inside ESXi VM via VMware Tools", 0)
	}
	raw, err := e.runGuestPS(ctx, c, ops, auth, buildRestorePS(connStr, stmts, outJSON), outJSON)
	if err != nil {
		return nil, err
	}
	var resp struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("parse restore response: %w", err)
	}
	if !resp.OK {
		return nil, fmt.Errorf("guest SQL restore error: %s", resp.Error)
	}
	_ = http.StatusOK
	if req.Progressf != nil {
		req.Progressf(100, "Restore complete", 0)
	}
	return &RestoreResult{
		ExecutedSQL: stmts,
		Summary:     fmt.Sprintf("Restored [%s] via ESXi VMware Tools (%d step(s))", req.TargetDB, len(steps)),
	}, nil
}
