package connector

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf16"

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

func (e *ESXiConnector) resolveTransferURL(ctx context.Context, fm *guest.FileManager, raw string) (*url.URL, error) {
	u, err := fm.TransferURL(ctx, raw)
	if err == nil && u != nil && u.Hostname() != "*" && u.Hostname() != "" {
		return u, nil
	}
	return rewriteESXiTransferURL(raw, e.srv.ESXiHost)
}

// uploadToGuest transfers a stream to the guest using ESXi /guestFile HTTP PUT.
// Setting ContentLength to the exact size passed to InitiateFileTransferToGuest and Close=true
// avoids ESXi's 500 Internal Server Error on mismatched/zero Content-Length or Keep-Alive reuse.
func (e *ESXiConnector) uploadToGuest(ctx context.Context, c *govmomi.Client, fm *guest.FileManager, auth *types.NamePasswordAuthentication, guestPath string, src io.Reader, size int64) error {
	attr := types.GuestFileAttributes{}
	uploadRaw, err := fm.InitiateFileTransferToGuest(ctx, auth, guestPath, &attr, size, true)
	if err != nil {
		return fmt.Errorf("initiate file upload to guest: %w", err)
	}
	uploadURL, err := e.resolveTransferURL(ctx, fm, uploadRaw)
	if err != nil {
		return fmt.Errorf("invalid guest upload URL: %w", err)
	}
	p := soap.DefaultUpload
	p.ContentLength = size
	p.Close = true
	if err := c.Client.Upload(ctx, src, uploadURL, &p); err != nil {
		return fmt.Errorf("upload file to guest: %w", err)
	}
	return nil
}

// downloadFromGuest streams a file from inside the guest over ESXi /guestFile HTTPS.
func (e *ESXiConnector) downloadFromGuest(ctx context.Context, c *govmomi.Client, fm *guest.FileManager, auth *types.NamePasswordAuthentication, guestPath string) (io.ReadCloser, int64, error) {
	ftInfo, err := fm.InitiateFileTransferFromGuest(ctx, auth, guestPath)
	if err != nil {
		return nil, 0, fmt.Errorf("initiate file download from guest: %w", err)
	}
	dlURL, err := e.resolveTransferURL(ctx, fm, ftInfo.Url)
	if err != nil {
		return nil, 0, fmt.Errorf("invalid guest download URL: %w", err)
	}
	p := soap.DefaultDownload
	p.Close = true
	rc, n, err := c.Client.Download(ctx, dlURL, &p)
	if err != nil {
		return nil, n, fmt.Errorf("download file from guest: %w", err)
	}
	return rc, n, nil
}

// encodePSBase64 encodes a PowerShell script as UTF-16LE Base64 for -EncodedCommand.
func encodePSBase64(script string) string {
	units := utf16.Encode([]rune(script))
	buf := make([]byte, len(units)*2)
	for i, u := range units {
		binary.LittleEndian.PutUint16(buf[i*2:], u)
	}
	return base64.StdEncoding.EncodeToString(buf)
}

func (e *ESXiConnector) candidateSQLTargets() []string {
	var targets []string
	seen := map[string]bool{}
	add := func(t string) {
		t = strings.TrimSpace(t)
		k := strings.ToLower(t)
		if t != "" && !seen[k] {
			seen[k] = true
			targets = append(targets, t)
		}
	}

	inst := strings.TrimLeft(strings.TrimSpace(e.srv.SQLInstance), `\`)
	port := e.srv.SQLPort
	if port <= 0 {
		port = 1433
	}
	host := strings.TrimSpace(e.srv.Host)

	// Prefer local Shared Memory / Named Pipes / loopback inside the VM first so backups succeed
	// even if TCP/IP on the external NIC is disabled or bound differently.
	if inst != "" {
		add(`localhost\` + inst)
		add(`.\` + inst)
		if host != "" && !strings.EqualFold(host, "localhost") {
			add(host + `\` + inst)
		}
	} else {
		if port == 1433 {
			add("localhost")
			add("127.0.0.1,1433")
		} else {
			add(fmt.Sprintf("127.0.0.1,%d", port))
			add(fmt.Sprintf("localhost,%d", port))
		}
		if host != "" && !strings.EqualFold(host, "localhost") && host != "127.0.0.1" {
			if port == 1433 {
				add(host)
			} else {
				add(fmt.Sprintf("%s,%d", host, port))
			}
		}
	}
	return targets
}

func (e *ESXiConnector) sqlConnConfig() psSQLConnConfig {
	return psSQLConnConfig{
		Targets:   e.candidateSQLTargets(),
		AuthType:  e.srv.SQLAuthType,
		User:      e.srv.SQLUser,
		Password:  e.secrets.SQLPassword,
		TrustCert: e.srv.TrustCert,
	}
}

func (e *ESXiConnector) runGuestPS(ctx context.Context, c *govmomi.Client, ops *guest.OperationsManager, auth *types.NamePasswordAuthentication, scriptBuilder func(progJSON, outJSON string) string, onProgress func([]byte)) ([]byte, error) {
	fm, err := ops.FileManager(ctx)
	if err != nil {
		return nil, fmt.Errorf("guest FileManager: %w", err)
	}
	pm, err := ops.ProcessManager(ctx)
	if err != nil {
		return nil, fmt.Errorf("guest ProcessManager: %w", err)
	}

	outJSON, tmpErr := fm.CreateTemporaryFile(ctx, auth, "synosql-out-", ".json", "")
	if tmpErr != nil || outJSON == "" {
		outJSON = fmt.Sprintf(`C:\Windows\Temp\synosql_out_%s.json`, uuid.NewString()[:8])
	}
	scriptPath, sTmpErr := fm.CreateTemporaryFile(ctx, auth, "synosql-", ".ps1", "")
	if sTmpErr != nil || scriptPath == "" {
		scriptPath = fmt.Sprintf(`C:\Windows\Temp\synosql_%s.ps1`, uuid.NewString()[:8])
	}
	progJSON := ""
	if onProgress != nil {
		pPath, pTmpErr := fm.CreateTemporaryFile(ctx, auth, "synosql-prog-", ".json", "")
		if pTmpErr != nil || pPath == "" {
			progJSON = fmt.Sprintf(`C:\Windows\Temp\synosql_prog_%s.json`, uuid.NewString()[:8])
		} else {
			progJSON = pPath
		}
	}
	defer func() {
		bgCtx, bgCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer bgCancel()
		_ = fm.DeleteFile(bgCtx, auth, scriptPath)
		_ = fm.DeleteFile(bgCtx, auth, outJSON)
		if progJSON != "" {
			_ = fm.DeleteFile(bgCtx, auth, progJSON)
		}
	}()

	script := scriptBuilder(progJSON, outJSON)
	scriptBytes := []byte(script)

	const psExe = `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	var spec types.GuestProgramSpec
	if upErr := e.uploadToGuest(ctx, c, fm, auth, scriptPath, bytes.NewReader(scriptBytes), int64(len(scriptBytes))); upErr == nil {
		spec = types.GuestProgramSpec{
			ProgramPath: psExe,
			Arguments:   fmt.Sprintf(`-NoProfile -NonInteractive -ExecutionPolicy Bypass -File "%s"`, scriptPath),
		}
	} else {
		// Resilient fallback: execute inline UTF-16LE Base64 script when /guestFile HTTP PUT is blocked by ESXi/proxy.
		b64 := encodePSBase64(script)
		spec = types.GuestProgramSpec{
			ProgramPath: psExe,
			Arguments:   "-NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand " + b64,
		}
	}

	pid, err := pm.StartProgram(ctx, auth, &spec)
	if err != nil {
		return nil, fmt.Errorf("start PowerShell inside VM: %w", err)
	}

	readProg := func() {
		if onProgress == nil || progJSON == "" {
			return
		}
		prc, _, pErr := e.downloadFromGuest(ctx, c, fm, auth, progJSON)
		if pErr != nil {
			return
		}
		pdata, rErr := io.ReadAll(io.LimitReader(prc, 256*1024))
		_ = prc.Close()
		if rErr == nil && len(pdata) > 0 {
			onProgress(bytes.TrimPrefix(pdata, []byte{0xEF, 0xBB, 0xBF}))
		}
	}

	var exitCode int32
	pollCount := 0
	for {
		select {
		case <-ctx.Done():
			_ = pm.TerminateProcess(context.Background(), auth, pid)
			return nil, ctx.Err()
		case <-time.After(750 * time.Millisecond):
		}
		pollCount++
		if pollCount%2 == 0 {
			readProg()
		}
		procs, err := pm.ListProcesses(ctx, auth, []int64{pid})
		if err != nil {
			continue
		}
		if len(procs) > 0 && procs[0].EndTime != nil {
			exitCode = procs[0].ExitCode
			break
		}
	}
	readProg()

	rc, _, err := e.downloadFromGuest(ctx, c, fm, auth, outJSON)
	if err != nil {
		return nil, fmt.Errorf("fetch guest result JSON (PowerShell exit code %d): %w", exitCode, err)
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

	cfg := e.sqlConnConfig()
	raw, err := e.runGuestPS(ctx, c, ops, auth, func(_, outJSON string) string {
		return buildDiscoveryPS(cfg, outJSON)
	}, nil)
	if err != nil {
		return nil, err
	}

	var resp struct {
		Error    string `json:"error"`
		Instance struct {
			MachineName    string `json:"machine_name"`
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
		MachineName:     strings.TrimSpace(resp.Instance.MachineName),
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

	cfg := e.sqlConnConfig()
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

	vInit := verifyInitial(req.VerifyOnly)
	req.progress(JobProgress{Pct: 12, Phase: "connect", Step: "Executing SQL backup inside ESXi VM via VMware Tools", VerifyStatus: vInit})
	req.log("SQL", "Running via ESXi Guest Operations on VM %s: %s", e.srv.VMName, bkpSQL)

	fm, err := ops.FileManager(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		bgCtx, bgCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer bgCancel()
		_ = fm.DeleteFile(bgCtx, auth, guestBkpPath)
	}()

	seenLogs := 0
	var lastVerifyStatus = vInit
	var lastVerifyPct = 0
	if !req.VerifyOnly {
		lastVerifyPct = 100
	}
	onGuestProg := func(pdata []byte) {
		var gp struct {
			Phase        string `json:"phase"`
			SQLPct       int    `json:"sql_pct"`
			VerifyStatus string `json:"verify_status"`
			VerifyPct    int    `json:"verify_pct"`
			Step         string `json:"step"`
			Logs         []struct {
				TS    string `json:"ts"`
				Level string `json:"level"`
				Msg   string `json:"msg"`
			} `json:"logs"`
		}
		if err := json.Unmarshal(pdata, &gp); err != nil {
			return
		}
		for i := seenLogs; i < len(gp.Logs); i++ {
			lvl := gp.Logs[i].Level
			if lvl == "" {
				lvl = "SQL"
			}
			req.log(lvl, "%s", gp.Logs[i].Msg)
		}
		if len(gp.Logs) > seenLogs {
			seenLogs = len(gp.Logs)
		}
		vs := gp.VerifyStatus
		if vs == "" {
			vs = lastVerifyStatus
		}
		vp := gp.VerifyPct
		if vs == "passed" || vs == "skipped" {
			vp = 100
		}
		lastVerifyStatus = vs
		lastVerifyPct = vp

		pct := 14
		phase := gp.Phase
		switch gp.Phase {
		case "connect":
			pct = 12
		case "sql_backup":
			pct = 14 + min(max(gp.SQLPct, 0), 100)*30/100
		case "verify":
			pct = 45 + min(max(vp, 0), 100)*17/100
		case "metadata":
			pct = 64
			phase = "verify"
		}
		step := gp.Step
		if step == "" {
			step = "Executing SQL Server backup inside VM"
		}
		req.progress(JobProgress{
			Pct:          pct,
			Phase:        phase,
			Step:         step,
			VerifyStatus: vs,
			VerifyPct:    vp,
		})
	}

	raw, err := e.runGuestPS(ctx, c, ops, auth, func(progJSON, outJSON string) string {
		return buildBackupPS(cfg, bkpSQL, fallbackSQL, verifySQL, sqlengine.BuildHeaderOnlySQL(guestBkpPath), sqlengine.BuildFileListOnlySQL(guestBkpPath), progJSON, outJSON)
	}, onGuestProg)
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
	if resp.Verified {
		lastVerifyStatus = "passed"
		lastVerifyPct = 100
	} else if !req.VerifyOnly {
		lastVerifyStatus = "skipped"
		lastVerifyPct = 100
	}

	req.progress(JobProgress{Pct: 65, Phase: "transfer", Step: "Downloading backup over ESXi HTTPS channel", VerifyStatus: lastVerifyStatus, VerifyPct: lastVerifyPct})
	rc, totalBytes, err := e.downloadFromGuest(ctx, c, fm, auth, guestBkpPath)
	if err != nil {
		return nil, fmt.Errorf("download backup from ESXi guest: %w", err)
	}
	defer rc.Close()
	req.log("STREAM", "Downloading backup over ESXi HTTPS (%d bytes)...", totalBytes)

	pr := newProgressReader(rc, totalBytes, func(done, total, bps int64) {
		pct := 65
		if total > 0 {
			pct = 65 + int(float64(done)/float64(total)*32)
		}
		req.progress(JobProgress{
			Pct:          min(pct, 97),
			Phase:        "transfer",
			Step:         "Downloading backup over ESXi HTTPS channel",
			VerifyStatus: lastVerifyStatus,
			VerifyPct:    lastVerifyPct,
			BytesDone:    done,
			BytesTotal:   total,
			SpeedBps:     bps,
		})
	})

	res, err := writeStreamFile(req.DestFilePath, pr, crypto.ArchiveOptions{
		CompressGzip: nasGzip,
		EncryptAES:   req.EncryptAES,
		Passphrase:   req.Passphrase,
	})
	if err != nil {
		return nil, err
	}

	req.progress(JobProgress{Pct: 98, Phase: "finalize", Step: "ESXi backup stream finalized", VerifyStatus: lastVerifyStatus, VerifyPct: lastVerifyPct, BytesDone: res.StoredBytes, BytesTotal: res.SourceBytes})
	sqlComp := sqlAlgo == "ZSTD" || sqlAlgo == "MSZIP"
	storedAlgo := ""
	if sqlComp {
		storedAlgo = sqlAlgo
	}
	return &BackupResult{
		SQLAlgo:         storedAlgo,
		Compressed:      sqlComp || nasGzip,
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
		rf, openErr := os.Open(localName)
		if openErr != nil {
			_ = os.Remove(localName)
			return nil, openErr
		}
		upErr := e.uploadToGuest(ctx, c, fm, auth, guestPath, rf, sz)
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
	cfg := e.sqlConnConfig()

	if req.Progressf != nil {
		req.Progressf(70, "Running RESTORE inside ESXi VM via VMware Tools", 0)
	}
	raw, err := e.runGuestPS(ctx, c, ops, auth, func(_, outJSON string) string {
		return buildRestorePS(cfg, stmts, outJSON)
	}, nil)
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
	if req.Progressf != nil {
		req.Progressf(100, "Restore complete", 0)
	}
	return &RestoreResult{
		ExecutedSQL: stmts,
		Summary:     fmt.Sprintf("Restored [%s] via ESXi VMware Tools (%d step(s))", req.TargetDB, len(steps)),
	}, nil
}
