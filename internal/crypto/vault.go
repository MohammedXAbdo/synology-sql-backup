package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const encPrefix = "enc:v1:"

// Vault encrypts and decrypts sensitive configuration secrets (SQL, SMB, ESXi, SMTP,
// and task passphrases) using a 32-byte master key stored with 0600 permissions.
type Vault struct {
	aead cipher.AEAD
}

// OpenVault loads or creates the master key file inside dataDir.
func OpenVault(dataDir string) (*Vault, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create vault dir: %w", err)
	}
	keyPath := filepath.Join(dataDir, ".master.key")
	key, err := os.ReadFile(keyPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read master key: %w", err)
		}
		key = make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, key); err != nil {
			return nil, fmt.Errorf("generate master key: %w", err)
		}
		encoded := base64.StdEncoding.EncodeToString(key)
		if err := os.WriteFile(keyPath, []byte(encoded+"\n"), 0o600); err != nil {
			return nil, fmt.Errorf("write master key: %w", err)
		}
	} else {
		decoded, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(key)))
		if decErr != nil || len(decoded) != 32 {
			if len(key) == 32 {
				decoded = key
			} else {
				return nil, errors.New("corrupt master key file (expected 32-byte base64 key)")
			}
		}
		key = decoded
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("init AES cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("init GCM: %w", err)
	}
	return &Vault{aead: aead}, nil
}

// EncryptSecret encrypts plaintext into an "enc:v1:<base64>" token.
// Empty strings return empty strings so optional secrets stay empty.
func (v *Vault) EncryptSecret(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("generate nonce: %w", err)
	}
	sealed := v.aead.Seal(nonce, nonce, []byte(plaintext), nil)
	return encPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptSecret decrypts an "enc:v1:<base64>" token.
// Empty strings return empty strings.
func (v *Vault) DecryptSecret(token string) (string, error) {
	if token == "" {
		return "", nil
	}
	if !strings.HasPrefix(token, encPrefix) {
		return "", errors.New("invalid encrypted secret format")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(token, encPrefix))
	if err != nil {
		return "", fmt.Errorf("decode secret: %w", err)
	}
	ns := v.aead.NonceSize()
	if len(raw) < ns {
		return "", errors.New("ciphertext too short")
	}
	nonce, ciphertext := raw[:ns], raw[ns:]
	plain, err := v.aead.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", fmt.Errorf("decrypt secret failed: %w", err)
	}
	return string(plain), nil
}
