package crypto

import (
	"bytes"
	"crypto/rand"
	"testing"
)

func TestVaultRoundTrip(t *testing.T) {
	dir := t.TempDir()
	v, err := OpenVault(dir)
	if err != nil {
		t.Fatalf("OpenVault: %v", err)
	}
	secret := "P@ssw0rd!SQL#2025"
	enc, err := v.EncryptSecret(secret)
	if err != nil {
		t.Fatalf("EncryptSecret: %v", err)
	}
	if enc == secret {
		t.Fatal("secret was not encrypted")
	}

	v2, err := OpenVault(dir)
	if err != nil {
		t.Fatalf("re-open vault: %v", err)
	}
	dec, err := v2.DecryptSecret(enc)
	if err != nil {
		t.Fatalf("DecryptSecret: %v", err)
	}
	if dec != secret {
		t.Fatalf("expected %q, got %q", secret, dec)
	}
}

func TestStreamArchiveModes(t *testing.T) {
	// 2.5 MiB input spans multiple 1 MiB AES-256-GCM chunks.
	payload := make([]byte, 2*1024*1024+512*1024)
	for i := range payload {
		payload[i] = byte((i*31 + 17) % 251)
	}
	// Add compressible region
	for i := 0; i < 512*1024; i++ {
		payload[i] = 'A'
	}

	cases := []struct {
		name string
		opts ArchiveOptions
	}{
		{"raw", ArchiveOptions{}},
		{"gzip-only", ArchiveOptions{CompressGzip: true}},
		{"aes-only", ArchiveOptions{EncryptAES: true, Passphrase: "strong-passphrase-1"}},
		{"gzip-and-aes", ArchiveOptions{CompressGzip: true, EncryptAES: true, Passphrase: "strong-passphrase-2"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var archive bytes.Buffer
			res, err := StreamArchive(&archive, bytes.NewReader(payload), tc.opts)
			if err != nil {
				t.Fatalf("StreamArchive: %v", err)
			}
			if res.SourceBytes != int64(len(payload)) {
				t.Fatalf("source bytes mismatch: %d vs %d", res.SourceBytes, len(payload))
			}
			if res.SHA256 == "" {
				t.Fatal("missing SHA256")
			}

			var out bytes.Buffer
			n, err := StreamExtract(&out, bytes.NewReader(archive.Bytes()), tc.opts.EncryptAES, tc.opts.CompressGzip, tc.opts.Passphrase)
			if err != nil {
				t.Fatalf("StreamExtract: %v", err)
			}
			if n != int64(len(payload)) {
				t.Fatalf("extracted length mismatch: %d vs %d", n, len(payload))
			}
			if !bytes.Equal(out.Bytes(), payload) {
				t.Fatal("roundtrip content mismatch")
			}
		})
	}
}

func TestStreamArchiveWrongPassphraseAndTruncation(t *testing.T) {
	data := make([]byte, 128*1024)
	_, _ = rand.Read(data)

	var archive bytes.Buffer
	_, err := StreamArchive(&archive, bytes.NewReader(data), ArchiveOptions{
		CompressGzip: true,
		EncryptAES:   true,
		Passphrase:   "correct-horse-battery-staple",
	})
	if err != nil {
		t.Fatalf("StreamArchive: %v", err)
	}

	var out bytes.Buffer
	if _, err := StreamExtract(&out, bytes.NewReader(archive.Bytes()), true, true, "wrong-passphrase"); err == nil {
		t.Fatal("expected error with wrong passphrase")
	}

	// Truncate final authenticated EOF marker.
	truncated := archive.Bytes()[:archive.Len()-20]
	out.Reset()
	if _, err := StreamExtract(&out, bytes.NewReader(truncated), true, true, "correct-horse-battery-staple"); err == nil {
		t.Fatal("expected truncation error")
	}
}
