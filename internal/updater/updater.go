package updater

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultRepo is the official GitHub repository polled for new Active SQL Backup releases.
const DefaultRepo = "MohammedXAbdo/synology-sql-backup"

const maxBinaryBytes = 200 * 1024 * 1024 // 200 MiB safety bound for extracted binary
const maxChecksumsBytes = 64 * 1024      // 64 KiB safety bound for SHA256SUMS.txt

var (
	repoPattern     = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	spkVerPattern   = regexp.MustCompile(`^SynoSQLBackup_(?:x86_64|aarch64)_([0-9]+\.[0-9]+\.[0-9]+(?:-[0-9]+)?)\.spk$`)
	verPartsPattern = regexp.MustCompile(`^[vV]?(\d+)\.(\d+)\.(\d+)(?:-(\d+))?$`)
)

// CheckResult summarizes the latest release on GitHub relative to the running binary.
type CheckResult struct {
	CurrentVersion  string `json:"current_version"`
	LatestVersion   string `json:"latest_version"`
	TagName         string `json:"tag_name"`
	Repo            string `json:"repo"`
	Arch            string `json:"arch"`
	UpdateAvailable bool   `json:"update_available"`
	ReleaseURL      string `json:"release_url"`
	ReleaseNotes    string `json:"release_notes"`
	PublishedAt     string `json:"published_at"`
	AssetName       string `json:"asset_name"`
	AssetURL        string `json:"asset_url"`
	AssetSize       int64  `json:"asset_size"`
	HasChecksum     bool   `json:"has_checksum"`
	ChecksumURL     string `json:"checksum_url,omitempty"`
	CheckedAt       string `json:"checked_at"`
	StagedSPKReady  bool   `json:"staged_spk_ready"`
}

// ApplyStatus tracks progress of downloading, verifying, extracting, and restarting into an update.
type ApplyStatus struct {
	State         string `json:"state"` // idle | checking | downloading | verifying | restarting | completed | failed
	Pct           int    `json:"pct"`
	BytesDone     int64  `json:"bytes_done"`
	BytesTotal    int64  `json:"bytes_total"`
	TargetVersion string `json:"target_version"`
	Message       string `json:"message"`
	Error         string `json:"error,omitempty"`
	StagedSPKPath string `json:"staged_spk_path,omitempty"`
	UpdatedAt     string `json:"updated_at"`
}

// Manager handles GitHub release checks, verified SPK downloads, binary staging, and restart hooks.
type Manager struct {
	dataDir        string
	currentVersion string
	hasRunningJobs func() bool
	onRestart      func(stagedBin string)

	apiBaseURL   string
	apiClient    *http.Client
	dlClient     *http.Client
	restartDelay time.Duration

	mu         sync.Mutex
	lastCheck  *CheckResult
	status     ApplyStatus
	lastSPK    string
	bgChecking bool
}

// NewManager creates an updater Manager storing staged updates inside dataDir/updates.
func NewManager(dataDir, currentVersion string, hasRunningJobs func() bool, onRestart func(stagedBin string)) *Manager {
	return &Manager{
		dataDir:        dataDir,
		currentVersion: currentVersion,
		hasRunningJobs: hasRunningJobs,
		onRestart:      onRestart,
		apiBaseURL:     "https://api.github.com",
		apiClient:      &http.Client{Timeout: 15 * time.Second},
		dlClient:       &http.Client{Timeout: 10 * time.Minute},
		restartDelay:   800 * time.Millisecond,
		status: ApplyStatus{
			State:     "idle",
			UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		},
	}
}

// CurrentArchKey returns the SPK architecture key matching the running Go binary.
func CurrentArchKey() string {
	if runtime.GOARCH == "arm64" {
		return "aarch64"
	}
	return "x86_64"
}

// ValidateRepo ensures the GitHub repo string matches owner/repo format.
func ValidateRepo(repo string) (string, error) {
	r := strings.TrimSpace(repo)
	if r == "" {
		return DefaultRepo, nil
	}
	r = strings.TrimPrefix(r, "https://github.com/")
	r = strings.TrimPrefix(r, "http://github.com/")
	r = strings.TrimSuffix(r, ".git")
	r = strings.Trim(r, "/")
	if !repoPattern.MatchString(r) || strings.Contains(r, "..") {
		return "", fmt.Errorf("invalid GitHub repository %q (expected owner/repo)", repo)
	}
	return r, nil
}

// PackageSourceSiteURL returns the GitHub Pages base URL hosting the DSM 7 Package Source for repo.
func PackageSourceSiteURL(repo string) string {
	clean, err := ValidateRepo(repo)
	if err != nil {
		clean = DefaultRepo
	}
	parts := strings.SplitN(clean, "/", 2)
	if len(parts) != 2 {
		parts = strings.SplitN(DefaultRepo, "/", 2)
	}
	return fmt.Sprintf("https://%s.github.io/%s/", strings.ToLower(parts[0]), parts[1])
}

// PackageSourceURL returns the architecture-specific Synology DSM 7 Package Source index.json URL.
func PackageSourceURL(repo, arch string) string {
	key := "x86_64"
	switch strings.ToLower(strings.TrimSpace(arch)) {
	case "aarch64", "arm64":
		key = "aarch64"
	}
	return PackageSourceSiteURL(repo) + key + "/index.json"
}

// CompareVersions compares two versions in X.Y.Z or X.Y.Z-NNNN format (optional leading v).
// Returns -1 if a < b, 0 if a == b, and 1 if a > b. Missing build suffix defaults to 1.
func CompareVersions(a, b string) int {
	pa := parseVersionParts(a)
	pb := parseVersionParts(b)
	for i := 0; i < 4; i++ {
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	return 0
}

func parseVersionParts(v string) [4]int {
	v = strings.TrimSpace(v)
	m := verPartsPattern.FindStringSubmatch(v)
	if len(m) == 0 {
		return [4]int{}
	}
	maj, _ := strconv.Atoi(m[1])
	min, _ := strconv.Atoi(m[2])
	pat, _ := strconv.Atoi(m[3])
	bld := 1
	if m[4] != "" {
		if parsed, err := strconv.Atoi(m[4]); err == nil {
			bld = parsed
		}
	}
	return [4]int{maj, min, pat, bld}
}

func extractSPKVersion(assetName, tagName string) string {
	if m := spkVerPattern.FindStringSubmatch(filepath.Base(assetName)); len(m) == 2 {
		return m[1]
	}
	t := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(tagName), "v"), "V")
	if t != "" && !strings.Contains(t, "-") {
		return t + "-0001"
	}
	return t
}

func (m *Manager) updatesDir() string {
	return filepath.Join(m.dataDir, "updates")
}

// LastCheck returns the most recent cached CheckResult, if any.
func (m *Manager) LastCheck() *CheckResult {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lastCheck == nil {
		return nil
	}
	cp := *m.lastCheck
	cp.StagedSPKReady = m.hasStagedSPKLocked()
	return &cp
}

// Status returns a copy of the current update ApplyStatus.
func (m *Manager) Status() ApplyStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

// LatestSPKPath returns the path to the most recently downloaded SPK archive, if present.
func (m *Manager) LatestSPKPath() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lastSPK != "" {
		if st, err := os.Stat(m.lastSPK); err == nil && !st.IsDir() {
			return m.lastSPK
		}
	}
	entries, err := os.ReadDir(m.updatesDir())
	if err != nil {
		return ""
	}
	var newest string
	var newestTime time.Time
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".spk") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if newest == "" || info.ModTime().After(newestTime) {
			newest = filepath.Join(m.updatesDir(), e.Name())
			newestTime = info.ModTime()
		}
	}
	return newest
}

func (m *Manager) hasStagedSPKLocked() bool {
	if m.lastSPK != "" {
		if st, err := os.Stat(m.lastSPK); err == nil && !st.IsDir() {
			return true
		}
	}
	if m.lastCheck != nil && m.lastCheck.AssetName != "" {
		p := filepath.Join(m.updatesDir(), filepath.Base(m.lastCheck.AssetName))
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return true
		}
	}
	return false
}

func (m *Manager) setStatus(fn func(s *ApplyStatus)) {
	m.mu.Lock()
	fn(&m.status)
	m.status.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	m.mu.Unlock()
}

// LastCheckAge returns the elapsed time since the last completed check, or -1 if none.
func (m *Manager) LastCheckAge() time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lastCheck == nil || m.lastCheck.CheckedAt == "" {
		return -1
	}
	t, err := time.Parse(time.RFC3339, m.lastCheck.CheckedAt)
	if err != nil {
		return -1
	}
	return time.Since(t)
}

// TriggerBackgroundCheck starts a silent GitHub update check in the background if none is running
// and the cached check for repo is older than maxAge. Returns true if a check goroutine was launched.
func (m *Manager) TriggerBackgroundCheck(repo string, maxAge time.Duration) bool {
	cleanRepo, err := ValidateRepo(repo)
	if err != nil {
		cleanRepo = DefaultRepo
	}
	m.mu.Lock()
	applying := m.status.State == "checking" || m.status.State == "downloading" ||
		m.status.State == "verifying" || m.status.State == "restarting"
	if applying || m.bgChecking {
		m.mu.Unlock()
		return false
	}
	if m.lastCheck != nil && strings.EqualFold(m.lastCheck.Repo, cleanRepo) && m.lastCheck.CheckedAt != "" && maxAge > 0 {
		if ts, err := time.Parse(time.RFC3339, m.lastCheck.CheckedAt); err == nil && time.Since(ts) < maxAge {
			m.mu.Unlock()
			return false
		}
	}
	m.bgChecking = true
	m.mu.Unlock()

	go func() {
		defer func() {
			m.mu.Lock()
			m.bgChecking = false
			m.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, _ = m.CheckLatest(ctx, cleanRepo)
	}()
	return true
}

// StartAutoCheck periodically triggers silent update checks until ctx is canceled.
func (m *Manager) StartAutoCheck(ctx context.Context, initialDelay, interval time.Duration, repoFn func() string) {
	if initialDelay <= 0 {
		initialDelay = 5 * time.Second
	}
	if interval <= 0 {
		interval = 6 * time.Hour
	}
	getRepo := func() string {
		if repoFn != nil {
			if r := strings.TrimSpace(repoFn()); r != "" {
				return r
			}
		}
		return DefaultRepo
	}

	timer := time.NewTimer(initialDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
		m.TriggerBackgroundCheck(getRepo(), interval/2)
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.TriggerBackgroundCheck(getRepo(), interval/2)
		}
	}
}

// CheckLatest queries GitHub Releases API for the latest published release of repo.
func (m *Manager) CheckLatest(ctx context.Context, repo string) (*CheckResult, error) {
	cleanRepo, err := ValidateRepo(repo)
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/repos/%s/releases/latest", strings.TrimRight(m.apiBaseURL, "/"), cleanRepo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "SynoSQLBackup/"+m.currentVersion)

	resp, err := m.apiClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("connect to GitHub releases: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("GitHub API returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var rel struct {
		TagName     string `json:"tag_name"`
		HTMLURL     string `json:"html_url"`
		Body        string `json:"body"`
		PublishedAt string `json:"published_at"`
		Assets      []struct {
			Name               string `json:"name"`
			Size               int64  `json:"size"`
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2*1024*1024)).Decode(&rel); err != nil {
		return nil, fmt.Errorf("parse GitHub release JSON: %w", err)
	}

	archKey := CurrentArchKey()
	prefix := fmt.Sprintf("SynoSQLBackup_%s_", archKey)
	var assetName, assetURL, checksumURL string
	var assetSize int64
	for _, a := range rel.Assets {
		if strings.HasPrefix(a.Name, prefix) && strings.HasSuffix(a.Name, ".spk") {
			assetName = a.Name
			assetURL = a.BrowserDownloadURL
			assetSize = a.Size
		} else if a.Name == "SHA256SUMS.txt" {
			checksumURL = a.BrowserDownloadURL
		}
	}

	latestVer := extractSPKVersion(assetName, rel.TagName)
	notes := strings.TrimSpace(rel.Body)
	if len(notes) > 1200 {
		notes = notes[:1200] + "..."
	}

	res := &CheckResult{
		CurrentVersion:  m.currentVersion,
		LatestVersion:   latestVer,
		TagName:         rel.TagName,
		Repo:            cleanRepo,
		Arch:            archKey,
		UpdateAvailable: latestVer != "" && CompareVersions(latestVer, m.currentVersion) > 0,
		ReleaseURL:      rel.HTMLURL,
		ReleaseNotes:    notes,
		PublishedAt:     rel.PublishedAt,
		AssetName:       assetName,
		AssetURL:        assetURL,
		AssetSize:       assetSize,
		HasChecksum:     checksumURL != "",
		ChecksumURL:     checksumURL,
		CheckedAt:       time.Now().UTC().Format(time.RFC3339),
	}

	m.mu.Lock()
	m.lastCheck = res
	resCopy := *res
	resCopy.StagedSPKReady = m.hasStagedSPKLocked()
	m.mu.Unlock()
	return &resCopy, nil
}

// StartApply begins an asynchronous download, checksum verification, extraction, and restart.
func (m *Manager) StartApply(repo string) error {
	cleanRepo, err := ValidateRepo(repo)
	if err != nil {
		return err
	}
	if m.hasRunningJobs != nil && m.hasRunningJobs() {
		return errors.New("cannot update while backup or restore jobs are running / لا يمكن التحديث أثناء تشغيل عملية نسخ أو استرجاع")
	}

	m.mu.Lock()
	switch m.status.State {
	case "checking", "downloading", "verifying", "restarting":
		m.mu.Unlock()
		return errors.New("an update is already in progress")
	}
	m.status = ApplyStatus{
		State:     "checking",
		Pct:       5,
		Message:   "Checking GitHub for the latest release...",
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	m.mu.Unlock()

	go m.runApply(cleanRepo)
	return nil
}

func (m *Manager) runApply(repo string) {
	fail := func(err error) {
		m.setStatus(func(s *ApplyStatus) {
			s.State = "failed"
			s.Error = err.Error()
			s.Message = err.Error()
		})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	info, err := m.CheckLatest(ctx, repo)
	if err != nil {
		fail(err)
		return
	}
	if info.AssetURL == "" || info.AssetName == "" {
		fail(fmt.Errorf("release %s does not include an SPK package for architecture %s", info.TagName, info.Arch))
		return
	}

	safeName := filepath.Base(info.AssetName)
	updDir := m.updatesDir()
	binDir := filepath.Join(updDir, "bin")
	if err := os.MkdirAll(binDir, 0o750); err != nil {
		fail(fmt.Errorf("create updates dir: %w", err))
		return
	}

	m.setStatus(func(s *ApplyStatus) {
		s.State = "checking"
		s.Pct = 8
		s.TargetVersion = info.LatestVersion
		s.BytesTotal = info.AssetSize
		s.Message = fmt.Sprintf("Preparing download for v%s (%s)...", info.LatestVersion, safeName)
	})

	expectedSHA := ""
	if info.HasChecksum && info.ChecksumURL != "" {
		expectedSHA, err = m.fetchExpectedChecksum(ctx, info.ChecksumURL, safeName)
		if err != nil {
			fail(fmt.Errorf("fetch SHA256SUMS.txt: %w", err))
			return
		}
	}

	partPath := filepath.Join(updDir, safeName+".part")
	finalSPK := filepath.Join(updDir, safeName)
	if err := m.downloadAndHash(ctx, info.AssetURL, partPath, info.AssetSize, expectedSHA); err != nil {
		_ = os.Remove(partPath)
		fail(err)
		return
	}
	if err := os.Rename(partPath, finalSPK); err != nil {
		_ = os.Remove(partPath)
		fail(fmt.Errorf("commit downloaded SPK: %w", err))
		return
	}

	m.mu.Lock()
	m.lastSPK = finalSPK
	m.mu.Unlock()

	m.setStatus(func(s *ApplyStatus) {
		s.State = "verifying"
		s.Pct = 80
		s.StagedSPKPath = finalSPK
		s.Message = "Extracting binary from SPK package..."
	})

	newBin := filepath.Join(binDir, "synosqlbackup.new")
	finalBin := filepath.Join(binDir, "synosqlbackup")
	if err := extractBinaryFromSPK(finalSPK, newBin); err != nil {
		_ = os.Remove(newBin)
		fail(fmt.Errorf("extract binary from SPK: %w", err))
		return
	}
	if err := os.Chmod(newBin, 0o755); err != nil {
		_ = os.Remove(newBin)
		fail(fmt.Errorf("chmod extracted binary: %w", err))
		return
	}

	m.setStatus(func(s *ApplyStatus) {
		s.State = "verifying"
		s.Pct = 92
		s.Message = "Verifying extracted binary (--version)..."
	})

	vCtx, vCancel := context.WithTimeout(ctx, 5*time.Second)
	out, err := exec.CommandContext(vCtx, newBin, "--version").Output()
	vCancel()
	if err != nil {
		_ = os.Remove(newBin)
		fail(fmt.Errorf("extracted binary failed --version check: %w", err))
		return
	}
	gotVer := strings.TrimSpace(string(out))
	if gotVer != info.LatestVersion && !strings.Contains(gotVer, info.LatestVersion) {
		_ = os.Remove(newBin)
		fail(fmt.Errorf("version mismatch: expected %s, binary reported %q", info.LatestVersion, gotVer))
		return
	}

	if err := os.Rename(newBin, finalBin); err != nil {
		_ = os.Remove(newBin)
		fail(fmt.Errorf("install staged binary: %w", err))
		return
	}
	verFile := filepath.Join(updDir, "VERSION")
	if err := os.WriteFile(verFile, []byte(info.LatestVersion+"\n"), 0o640); err != nil {
		fail(fmt.Errorf("write staged VERSION file: %w", err))
		return
	}

	if m.onRestart != nil {
		m.setStatus(func(s *ApplyStatus) {
			s.State = "restarting"
			s.Pct = 100
			s.StagedSPKPath = finalSPK
			s.Message = fmt.Sprintf("Update v%s verified — restarting service...", info.LatestVersion)
		})
		if m.restartDelay > 0 {
			time.Sleep(m.restartDelay)
		}
		m.onRestart(finalBin)
		return
	}

	m.setStatus(func(s *ApplyStatus) {
		s.State = "completed"
		s.Pct = 100
		s.StagedSPKPath = finalSPK
		s.Message = fmt.Sprintf("Update v%s staged successfully.", info.LatestVersion)
	})
}

func (m *Manager) fetchExpectedChecksum(ctx context.Context, url, assetName string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "SynoSQLBackup/"+m.currentVersion)
	resp, err := m.apiClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	scanner := bufio.NewScanner(io.LimitReader(resp.Body, maxChecksumsBytes))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		name := filepath.Base(strings.TrimPrefix(fields[1], "*"))
		if name == assetName {
			return strings.ToLower(fields[0]), nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("checksum entry for %s not found in SHA256SUMS.txt", assetName)
}

func (m *Manager) downloadAndHash(ctx context.Context, url, dstPath string, expectedSize int64, expectedSHA string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "SynoSQLBackup/"+m.currentVersion)

	resp, err := m.dlClient.Do(req)
	if err != nil {
		return fmt.Errorf("download SPK: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download SPK returned HTTP %d", resp.StatusCode)
	}

	total := resp.ContentLength
	if total <= 0 {
		total = expectedSize
	}

	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return fmt.Errorf("create temp SPK file: %w", err)
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	buf := make([]byte, 64*1024)
	var done int64
	lastTick := time.Now()
	m.setStatus(func(s *ApplyStatus) {
		s.State = "downloading"
		s.Pct = 10
		s.BytesTotal = total
		s.Message = "Downloading SPK package from GitHub..."
	})

	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := f.Write(buf[:n]); wErr != nil {
				return fmt.Errorf("write SPK chunk: %w", wErr)
			}
			_, _ = h.Write(buf[:n])
			done += int64(n)
			if time.Since(lastTick) >= 120*time.Millisecond || rErr == io.EOF {
				pct := 10
				if total > 0 {
					pct = 10 + int(float64(done)/float64(total)*65)
				}
				if pct > 75 {
					pct = 75
				}
				m.setStatus(func(s *ApplyStatus) {
					s.Pct = pct
					s.BytesDone = done
					s.BytesTotal = total
				})
				lastTick = time.Now()
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			return fmt.Errorf("read SPK stream: %w", rErr)
		}
	}

	if err := f.Close(); err != nil {
		return err
	}

	if expectedSHA != "" {
		got := hex.EncodeToString(h.Sum(nil))
		if !strings.EqualFold(got, expectedSHA) {
			return fmt.Errorf("SHA-256 verification failed (expected %s, got %s)", expectedSHA, got)
		}
	}
	return nil
}

func extractBinaryFromSPK(spkPath, outBinPath string) error {
	f, err := os.Open(spkPath)
	if err != nil {
		return err
	}
	defer f.Close()

	outer := tar.NewReader(f)
	for {
		hdr, err := outer.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read SPK tar: %w", err)
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		if name != "package.tgz" {
			continue
		}

		gz, err := gzip.NewReader(outer)
		if err != nil {
			return fmt.Errorf("open package.tgz gzip: %w", err)
		}
		defer gz.Close()

		inner := tar.NewReader(gz)
		for {
			ih, err := inner.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return fmt.Errorf("read package.tgz tar: %w", err)
			}
			iname := strings.TrimPrefix(ih.Name, "./")
			if iname != "bin/synosqlbackup" {
				continue
			}

			out, err := os.OpenFile(outBinPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
			if err != nil {
				return err
			}
			n, copyErr := io.Copy(out, io.LimitReader(inner, maxBinaryBytes+1))
			closeErr := out.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
			if n > maxBinaryBytes {
				return errors.New("extracted binary exceeds maximum permitted size")
			}
			return nil
		}
		return errors.New("bin/synosqlbackup not found inside package.tgz")
	}
	return errors.New("package.tgz not found inside SPK archive")
}
