package updater

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.2.0-0001", "1.3.0-0001", -1},
		{"v1.3.0", "1.3.0-0001", 0},
		{"1.3.0-0002", "1.3.0-0001", 1},
		{"1.10.0-0001", "1.2.0-0001", 1},
		{"v1.3.1", "1.3.0-0005", 1},
		{"1.3.0-0001", "1.3.0-0001", 0},
	}
	for _, tc := range cases {
		got := CompareVersions(tc.a, tc.b)
		if got != tc.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestValidateRepo(t *testing.T) {
	if r, err := ValidateRepo(""); err != nil || r != DefaultRepo {
		t.Fatalf("empty repo should default to %q, got %q err=%v", DefaultRepo, r, err)
	}
	if r, err := ValidateRepo("https://github.com/octocat/hello-world.git"); err != nil || r != "octocat/hello-world" {
		t.Fatalf("expected cleaned repo, got %q err=%v", r, err)
	}
	if _, err := ValidateRepo("../evil"); err == nil {
		t.Fatal("expected invalid repo to be rejected")
	}
}

func buildSyntheticSPK(t *testing.T, ver string) []byte {
	t.Helper()
	var pkgBuf bytes.Buffer
	gzw := gzip.NewWriter(&pkgBuf)
	inner := tar.NewWriter(gzw)
	binScript := []byte(fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"%s\"; fi\n", ver))
	if err := inner.WriteHeader(&tar.Header{
		Name: "./bin/synosqlbackup",
		Mode: 0o755,
		Size: int64(len(binScript)),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := inner.Write(binScript); err != nil {
		t.Fatal(err)
	}
	if err := inner.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatal(err)
	}

	var spkBuf bytes.Buffer
	outer := tar.NewWriter(&spkBuf)
	pkgBytes := pkgBuf.Bytes()
	if err := outer.WriteHeader(&tar.Header{
		Name: "package.tgz",
		Mode: 0o644,
		Size: int64(len(pkgBytes)),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := outer.Write(pkgBytes); err != nil {
		t.Fatal(err)
	}
	if err := outer.Close(); err != nil {
		t.Fatal(err)
	}
	return spkBuf.Bytes()
}

func TestCheckAndApplyEndToEnd(t *testing.T) {
	const newVer = "1.4.0-0001"
	arch := CurrentArchKey()
	assetName := fmt.Sprintf("SynoSQLBackup_%s_%s.spk", arch, newVer)
	spkData := buildSyntheticSPK(t, newVer)
	sum := sha256.Sum256(spkData)
	goodHash := hex.EncodeToString(sum[:])

	var badChecksum bool
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/MohammedXAbdo/synology-sql-backup/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":     "v1.4.0",
				"html_url":     srv.URL + "/releases/tag/v1.4.0",
				"body":         "Synthetic test release",
				"published_at": "2026-12-28T00:00:00Z",
				"assets": []map[string]any{
					{
						"name":                 assetName,
						"size":                 len(spkData),
						"browser_download_url": srv.URL + "/download/" + assetName,
					},
					{
						"name":                 "SHA256SUMS.txt",
						"size":                 128,
						"browser_download_url": srv.URL + "/download/SHA256SUMS.txt",
					},
				},
			})
		case "/download/" + assetName:
			_, _ = w.Write(spkData)
		case "/download/SHA256SUMS.txt":
			h := goodHash
			if badChecksum {
				h = strings.Repeat("0", 64)
			}
			_, _ = fmt.Fprintf(w, "%s  %s\n", h, assetName)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. Checksum mismatch must fail cleanly
	tmpDir := t.TempDir()
	badChecksum = true
	mBad := NewManager(tmpDir, "1.3.0-0001", nil, nil)
	mBad.apiBaseURL = srv.URL
	mBad.restartDelay = 0
	if err := mBad.StartApply(DefaultRepo); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := mBad.Status()
		if st.State == "failed" {
			if !strings.Contains(st.Error, "SHA-256") {
				t.Fatalf("expected SHA-256 failure, got: %s", st.Error)
			}
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if mBad.Status().State != "failed" {
		t.Fatalf("expected failed status on checksum mismatch, got %+v", mBad.Status())
	}

	// 2. Successful check + apply + restart callback
	badChecksum = false
	tmpGood := t.TempDir()
	restarted := make(chan string, 1)
	m := NewManager(tmpGood, "1.3.0-0001", nil, func(stagedBin string) {
		restarted <- stagedBin
	})
	m.apiBaseURL = srv.URL
	m.restartDelay = 0

	res, err := m.CheckLatest(context.Background(), DefaultRepo)
	if err != nil {
		t.Fatal(err)
	}
	if !res.UpdateAvailable || res.LatestVersion != newVer || res.AssetName != assetName {
		t.Fatalf("unexpected check result: %+v", res)
	}
	if err := m.StartApply(DefaultRepo); err != nil {
		t.Fatal(err)
	}

	select {
	case binPath := <-restarted:
		if _, err := os.Stat(binPath); err != nil {
			t.Fatalf("staged binary missing: %v", err)
		}
		verBytes, err := os.ReadFile(filepath.Join(tmpGood, "updates", "VERSION"))
		if err != nil {
			t.Fatalf("VERSION file missing: %v", err)
		}
		if strings.TrimSpace(string(verBytes)) != newVer {
			t.Fatalf("unexpected VERSION file content: %q", string(verBytes))
		}
		if m.LatestSPKPath() == "" {
			t.Fatal("expected LatestSPKPath to point to downloaded SPK")
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for restart callback, status=%+v", m.Status())
	}

	// 3. Refuse update when a job is running
	mBusy := NewManager(t.TempDir(), "1.3.0-0001", func() bool { return true }, nil)
	if err := mBusy.StartApply(DefaultRepo); err == nil {
		t.Fatal("expected StartApply to fail when backup/restore job is running")
	}
}

func TestPackageSourceURLs(t *testing.T) {
	if got := PackageSourceSiteURL("MohammedXAbdo/synology-sql-backup"); got != "https://mohammedxabdo.github.io/synology-sql-backup/" {
		t.Fatalf("site url=%q", got)
	}
	if got := PackageSourceURL("MohammedXAbdo/synology-sql-backup", "amd64"); got != "https://mohammedxabdo.github.io/synology-sql-backup/x86_64/index.json" {
		t.Fatalf("x86 url=%q", got)
	}
	if got := PackageSourceURL("MohammedXAbdo/synology-sql-backup", "arm64"); got != "https://mohammedxabdo.github.io/synology-sql-backup/aarch64/index.json" {
		t.Fatalf("arm64 url=%q", got)
	}
	if got := PackageSourceURL("bad/../repo", "aarch64"); got != "https://mohammedxabdo.github.io/synology-sql-backup/aarch64/index.json" {
		t.Fatalf("fallback url=%q", got)
	}
}

func TestBackgroundAutoCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name":     "v1.5.1",
			"html_url":     "https://example.com/releases/v1.5.1",
			"published_at": "2026-12-28T10:00:00Z",
			"assets": []map[string]any{
				{
					"name":                 fmt.Sprintf("SynoSQLBackup_%s_1.5.1-0001.spk", CurrentArchKey()),
					"size":                 1234,
					"browser_download_url": "https://example.com/download.spk",
				},
			},
		})
	}))
	defer srv.Close()

	m := NewManager(t.TempDir(), "1.5.0-0001", nil, nil)
	m.apiBaseURL = srv.URL

	if age := m.LastCheckAge(); age != -1 {
		t.Fatalf("expected initial LastCheckAge=-1, got %v", age)
	}
	if started := m.TriggerBackgroundCheck(DefaultRepo, 30*time.Minute); !started {
		t.Fatal("expected first background check to start")
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if lc := m.LastCheck(); lc != nil && lc.LatestVersion == "1.5.1-0001" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	lc := m.LastCheck()
	if lc == nil || !lc.UpdateAvailable || lc.LatestVersion != "1.5.1-0001" {
		t.Fatalf("unexpected LastCheck after background check: %+v", lc)
	}
	if age := m.LastCheckAge(); age < 0 {
		t.Fatalf("expected non-negative LastCheckAge, got %v", age)
	}
	if started := m.TriggerBackgroundCheck(DefaultRepo, 30*time.Minute); started {
		t.Fatal("expected background check within maxAge to be skipped")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		m.StartAutoCheck(ctx, 10*time.Millisecond, 25*time.Millisecond, func() string { return DefaultRepo })
		close(done)
	}()
	time.Sleep(35 * time.Millisecond)
	cancel()
	<-done
}

