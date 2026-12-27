package connector

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/vmware/govmomi/vim25/soap"

	"synosqlbackup/internal/db"
)

func TestESXiGuestUploadParamsStrictServer(t *testing.T) {
	payload := []byte("Write-Output 'hello synosql'")
	expectedLen := int64(len(payload))

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			http.Error(w, "expected PUT", http.StatusInternalServerError)
			return
		}
		if r.ContentLength != expectedLen {
			http.Error(w, "Content-Length mismatch or zero", http.StatusInternalServerError)
			return
		}
		if !r.Close {
			http.Error(w, "expected Connection: close", http.StatusInternalServerError)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(body, payload) {
			http.Error(w, "body mismatch", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL + "/guestFile?id=1&token=abc")
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	client := soap.NewClient(u, true)

	// Old behavior (ContentLength=0, Close=false) fails on strict ESXi servers.
	broken := soap.DefaultUpload
	if err := client.Upload(context.Background(), bytes.NewReader(payload), u, &broken); err == nil {
		t.Fatal("expected broken zero-ContentLength upload to fail against strict server")
	}

	// Fixed uploadToGuest parameters pass strict ESXi checks.
	fixed := soap.DefaultUpload
	fixed.ContentLength = expectedLen
	fixed.Close = true
	if err := client.Upload(context.Background(), bytes.NewReader(payload), u, &fixed); err != nil {
		t.Fatalf("expected fixed upload to succeed, got: %v", err)
	}
}

func TestEncodePSBase64RoundTrip(t *testing.T) {
	src := "Write-Output 'مرحبا; P@ss$word\"123'"
	b64 := encodePSBase64(src)
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatalf("decode base64: %v", err)
	}
	if len(raw)%2 != 0 {
		t.Fatalf("expected even UTF-16LE byte count, got %d", len(raw))
	}
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(raw[i*2:])
	}
	got := string(utf16.Decode(units))
	if got != src {
		t.Fatalf("roundtrip mismatch:\n got: %q\nwant: %q", got, src)
	}
}

func TestPowerShellTemplatesSpecialCharsAndLocalTargets(t *testing.T) {
	pass := `P@ss;word'with"quotes$and\slash`
	cfg := psSQLConnConfig{
		Targets:   []string{"localhost", "192.168.1.244"},
		AuthType:  "sql",
		User:      "sa",
		Password:  pass,
		TrustCert: true,
	}

	disc := buildDiscoveryPS(cfg, `C:\Windows\Temp\out.json`)
	if !strings.Contains(disc, "SqlConnectionStringBuilder") {
		t.Fatal("expected discovery script to use SqlConnectionStringBuilder")
	}
	if !strings.Contains(disc, "machine_name") {
		t.Fatal("expected discovery script to return machine_name")
	}
	// Single quote in password must be doubled for single-quoted PowerShell literal.
	wantQuoted := `'P@ss;word''with"quotes$and\slash'`
	if !strings.Contains(disc, "$sqlPass = "+wantQuoted) {
		t.Fatalf("expected properly escaped password %s in discovery script", wantQuoted)
	}

	bkp := buildBackupPS(cfg, "BACKUP DATABASE [A] TO DISK = N'C:\\a.bak'", "", "RESTORE VERIFYONLY FROM DISK = N'C:\\a.bak' WITH CHECKSUM, STATS = 10;", "RESTORE HEADERONLY", "RESTORE FILELISTONLY", `C:\Windows\Temp\prog.json`, `C:\Windows\Temp\out.json`)
	if !strings.Contains(bkp, "Open-SynoSqlConnection") {
		t.Fatal("expected backup script to use Open-SynoSqlConnection")
	}
	if !strings.Contains(bkp, "$progressFile") || !strings.Contains(bkp, "add_InfoMessage") || !strings.Contains(bkp, "verify_status") {
		t.Fatal("expected backup script to include live progressFile, add_InfoMessage, and verify_status tracking")
	}
	if !strings.Contains(bkp, "$sqlPass = "+wantQuoted) {
		t.Fatalf("expected properly escaped password %s in backup script", wantQuoted)
	}
}

func TestCandidateSQLTargetsOrdering(t *testing.T) {
	tests := []struct {
		name string
		srv  db.Server
		want []string
	}{
		{
			name: "default port with external host prefers localhost first",
			srv:  db.Server{Host: "192.168.1.244", SQLPort: 1433},
			want: []string{"localhost", "127.0.0.1,1433", "192.168.1.244"},
		},
		{
			name: "default port with empty host",
			srv:  db.Server{Host: "", SQLPort: 1433},
			want: []string{"localhost", "127.0.0.1,1433"},
		},
		{
			name: "custom port with external host",
			srv:  db.Server{Host: "192.168.1.244", SQLPort: 14330},
			want: []string{"127.0.0.1,14330", "localhost,14330", "192.168.1.244,14330"},
		},
		{
			name: "named instance prefers local instance first",
			srv:  db.Server{Host: "192.168.1.244", SQLInstance: `\SQLEXPRESS`},
			want: []string{`localhost\SQLEXPRESS`, `.\SQLEXPRESS`, `192.168.1.244\SQLEXPRESS`},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := &ESXiConnector{srv: &tc.srv}
			got := e.candidateSQLTargets()
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRewriteESXiTransferURL(t *testing.T) {
	u, err := rewriteESXiTransferURL("https://*/guestFile?id=123&token=xyz", "https://192.168.1.241")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if u.Host != "192.168.1.241" {
		t.Fatalf("expected rewritten host 192.168.1.241, got %q", u.Host)
	}
}
