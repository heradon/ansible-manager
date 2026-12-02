package secret

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestEncryptDecryptAndTamper(t *testing.T) {
	v, err := Open(filepath.Join(t.TempDir(), "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := v.Encrypt([]byte("highly secret value"))
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := v.Decrypt(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if string(decoded) != "highly secret value" {
		t.Fatal("round trip mismatch")
	}
	// Flip a bit in the authenticated ciphertext (not in the base64 text).
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, "v1:"))
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 1
	tampered := "v1:" + base64.StdEncoding.EncodeToString(raw)
	if _, err := v.Decrypt(tampered); err == nil {
		t.Fatal("tampered ciphertext accepted")
	}
}

func TestRedactor(t *testing.T) {
	r := NewRedactor()
	r.Add("secret-value", "another")
	got := r.Redact("log contains secret-value and another and secret-value")
	if strings.Contains(got, "secret-value") || strings.Contains(got, "another") {
		t.Fatalf("secret leaked: %s", got)
	}
	if !strings.Contains(got, "********") {
		t.Fatal("redaction marker missing")
	}
}

func TestKeyPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not expose POSIX permission bits the same way")
	}
	path := filepath.Join(t.TempDir(), "secrets", "master.key")
	v, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Fingerprint()) == 0 {
		t.Fatal("missing fingerprint")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("master key mode is %o", info.Mode().Perm())
	}
}
