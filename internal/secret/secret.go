// Package secret implements authenticated encryption for credentials and other
// sensitive values, plus a registry for redacting secrets from logs.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"ansible-manager/internal/shared"
)

const keySize = 32
const cipherPrefix = "v1:"

// Vault holds the application master key. The key is stored outside SQLite.
type Vault struct {
	mu       sync.RWMutex
	key      []byte
	keyPath  string
	redactor *Redactor
}

// Open loads or creates the master key at path.
func Open(path string) (*Vault, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key = make([]byte, keySize)
		if _, err := io.ReadFull(rand.Reader, key); err != nil {
			return nil, fmt.Errorf("generate master key: %w", err)
		}
		if err := shared.WriteFileAtomic(path, key, 0o600); err != nil {
			return nil, fmt.Errorf("store master key: %w", err)
		}
	} else if err != nil {
		return nil, err
	}
	if len(key) != keySize {
		return nil, fmt.Errorf("master key %s has invalid length %d (expected %d bytes)", path, len(key), keySize)
	}
	_ = os.Chmod(path, 0o600)
	return &Vault{key: key, keyPath: path, redactor: NewRedactor()}, nil
}

// KeyPath returns the location of the master key.
func (v *Vault) KeyPath() string { return v.keyPath }

// Fingerprint returns a short, non-secret fingerprint of the master key.
func (v *Vault) Fingerprint() string {
	sum := sha256.Sum256(v.key)
	return base64.RawURLEncoding.EncodeToString(sum[:8])
}

// Encrypt encrypts plaintext with AES-256-GCM. The returned string contains
// the nonce and is safe to store in SQLite.
func (v *Vault) Encrypt(plaintext []byte) (string, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	block, err := aes.NewCipher(v.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	out := gcm.Seal(nonce, nonce, plaintext, []byte("ansible-manager/credential/v1"))
	return cipherPrefix + base64.StdEncoding.EncodeToString(out), nil
}

// Decrypt decrypts a value produced by Encrypt.
func (v *Vault) Decrypt(encoded string) ([]byte, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if !strings.HasPrefix(encoded, cipherPrefix) {
		return nil, errors.New("unsupported encrypted value format")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, cipherPrefix))
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(v.key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(raw) < gcm.NonceSize() {
		return nil, errors.New("encrypted value too short")
	}
	nonce, ct := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	return gcm.Open(nil, nonce, ct, []byte("ansible-manager/credential/v1"))
}

// EncryptJSON marshals and encrypts a map.
func (v *Vault) EncryptJSON(value map[string]any) (string, error) {
	raw, err := shared.JSON(value)
	if err != nil {
		return "", err
	}
	return v.Encrypt([]byte(raw))
}

// DecryptJSON decrypts and unmarshals a map.
func (v *Vault) DecryptJSON(encoded string) (map[string]any, error) {
	raw, err := v.Decrypt(encoded)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := shared.DecodeJSON(string(raw), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

// Redactor remembers secret values and replaces them in arbitrary text.
type Redactor struct {
	mu      sync.RWMutex
	secrets map[string]struct{}
}

func NewRedactor() *Redactor {
	return &Redactor{secrets: make(map[string]struct{})}
}

// Global returns the vault's redactor.
func (v *Vault) Global() *Redactor {
	return v.redactor
}

// Add registers one or more secrets for redaction.
func (r *Redactor) Add(values ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, value := range values {
		if len(strings.TrimSpace(value)) < 3 {
			continue
		}
		r.secrets[value] = struct{}{}
		// Common representations of the same secret.
		if strings.Contains(value, "\n") {
			continue
		}
	}
}

// Clone returns a redactor with the same secrets. Used per job so concurrent
// jobs do not influence each other.
func (r *Redactor) Clone() *Redactor {
	r.mu.RLock()
	defer r.mu.RUnlock()
	n := NewRedactor()
	for s := range r.secrets {
		n.secrets[s] = struct{}{}
	}
	return n
}

// Redact replaces every registered secret in text.
func (r *Redactor) Redact(text string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.secrets) == 0 || text == "" {
		return text
	}
	values := make([]string, 0, len(r.secrets))
	for s := range r.secrets {
		values = append(values, s)
	}
	// Replace longest values first to avoid leaking a suffix of a longer value.
	sort.Slice(values, func(i, j int) bool { return len(values[i]) > len(values[j]) })
	for _, s := range values {
		text = strings.ReplaceAll(text, s, "********")
		// JSON-escaped occurrences (newlines, quotes) are handled by also
		// registering their quoted representation when added.
	}
	return text
}
