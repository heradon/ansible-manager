package backup

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestEncryptedStreamRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.ambackup")
	var buf bytes.Buffer
	payload := bytes.Repeat([]byte("ansible-manager backup payload\n"), 10000)
	if err := encryptStream(&buf, "correct-passphrase", func(w io.Writer) error {
		_, err := w.Write(payload)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "decrypted")
	if err := DecryptFile(path, out, "correct-passphrase"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("decrypted payload mismatch")
	}
	if err := DecryptFile(path, out, "wrong-passphrase"); err == nil {
		t.Fatal("wrong passphrase accepted")
	}
}

func TestNotABackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not.ambackup")
	if err := os.WriteFile(path, []byte("definitely not a backup"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := DecryptFile(path, filepath.Join(t.TempDir(), "out"), "password123"); err == nil {
		t.Fatal("invalid file accepted")
	}
}
