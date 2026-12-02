// Package backup implements encrypted config and full backups, retention and
// CLI restore. The archive is a tar.gz stream encrypted with chunked
// AES-256-GCM using a key derived from the backup passphrase via scrypt.
package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/scrypt"

	"ansible-manager/internal/config"
	"ansible-manager/internal/shared"
	"ansible-manager/internal/store"
	"ansible-manager/internal/version"
)

var magic = []byte("AMBACKUP1\n\x00\x00\x00\x00\x00\x00")

const chunkSize = 1 << 20
const scryptN = 32768
const scryptR = 8
const scryptP = 1

type Manifest struct {
	Format      int    `json:"format"`
	Kind        string `json:"kind"`
	AppVersion  string `json:"app_version"`
	CreatedAt   string `json:"created_at"`
	Hostname    string `json:"hostname,omitempty"`
	Description string `json:"description"`
}

type CreateOptions struct {
	DB         *store.Store
	Cfg        *config.Config
	Kind       string
	Passphrase string
	OutputPath string
}

type BackupFile struct {
	Name      string
	Path      string
	SizeBytes int64
	CreatedAt string
	Kind      string
}

var allowedRoots = map[string]bool{
	"database.sqlite": true, "config.yaml": true, "secrets": true, "projects": true,
	"environments": true, "py": true, "executions": true, "logs": true,
	"credentials": true, "inventories": true, "manifest.json": true,
}

// Create writes an encrypted archive at OutputPath.
func Create(ctx context.Context, opts CreateOptions) (int64, error) {
	if opts.Kind != "full" && opts.Kind != "config" {
		return 0, errors.New("backup kind must be full or config")
	}
	if len(opts.Passphrase) < 10 {
		return 0, errors.New("backup passphrase must be at least 10 characters")
	}
	staging, err := os.MkdirTemp(filepath.Join(opts.Cfg.DataDir, "tmp"), "backup-*")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(staging)
	if err := os.Chmod(staging, 0o700); err != nil {
		return 0, err
	}
	dbSnapshot := filepath.Join(staging, "database.sqlite")
	if err := opts.DB.VacuumInto(ctx, dbSnapshot); err != nil {
		return 0, err
	}
	_ = os.Chmod(dbSnapshot, 0o600)
	manifest := Manifest{
		Format: 1, Kind: opts.Kind, AppVersion: version.Version, CreatedAt: shared.Now(),
		Description: "ansible-manager encrypted backup",
	}
	if host, err := os.Hostname(); err == nil {
		manifest.Hostname = host
	}
	if err := os.MkdirAll(filepath.Dir(opts.OutputPath), 0o750); err != nil {
		return 0, err
	}
	tmpOut := opts.OutputPath + ".tmp"
	out, err := os.OpenFile(tmpOut, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	success := false
	defer func() {
		out.Close()
		if !success {
			_ = os.Remove(tmpOut)
		}
	}()
	if err := encryptStream(out, opts.Passphrase, func(w io.Writer) error {
		return writeArchive(w, opts, staging, manifest)
	}); err != nil {
		return 0, err
	}
	if err := out.Sync(); err != nil {
		return 0, err
	}
	if err := out.Close(); err != nil {
		return 0, err
	}
	if err := os.Rename(tmpOut, opts.OutputPath); err != nil {
		return 0, err
	}
	success = true
	info, err := os.Stat(opts.OutputPath)
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

func writeArchive(w io.Writer, opts CreateOptions, staging string, manifest Manifest) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	addBytes := func(name string, data []byte, mode int64) error {
		hdr := &tar.Header{Name: name, Mode: mode, Size: int64(len(data)), ModTime: time.Now(), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}
	mraw, _ := json.MarshalIndent(manifest, "", "  ")
	if err := addBytes("manifest.json", mraw, 0o600); err != nil {
		return err
	}
	dbData, err := os.Open(filepath.Join(staging, "database.sqlite"))
	if err != nil {
		return err
	}
	hdr, err := tar.FileInfoHeader(fileInfoOf(dbData), "")
	if err != nil {
		dbData.Close()
		return err
	}
	hdr.Name = "database.sqlite"
	hdr.Mode = 0o600
	if err := tw.WriteHeader(hdr); err != nil {
		dbData.Close()
		return err
	}
	if _, err := io.Copy(tw, dbData); err != nil {
		dbData.Close()
		return err
	}
	dbData.Close()
	if opts.Cfg.SourcePath != "" {
		raw, err := os.ReadFile(opts.Cfg.SourcePath)
		if err == nil {
			if err := addBytes("config.yaml", raw, 0o600); err != nil {
				return err
			}
		}
	}
	roots := []string{"secrets", "projects", "inputs", "credentials", "inventories"}
	if opts.Kind == "full" {
		roots = append(roots, "py", "environments", "executions", "logs")
	}
	for _, root := range roots {
		src := filepath.Join(opts.Cfg.DataDir, root)
		if root == "inputs" {
			continue
		}
		if _, err := os.Stat(src); err != nil {
			continue
		}
		if err := addTree(tw, opts.Cfg.DataDir, src, root); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

type simpleInfo struct {
	name string
	size int64
	mode os.FileMode
	mod  time.Time
	dir  bool
}

func (s simpleInfo) Name() string       { return s.name }
func (s simpleInfo) Size() int64        { return s.size }
func (s simpleInfo) Mode() os.FileMode  { return s.mode }
func (s simpleInfo) ModTime() time.Time { return s.mod }
func (s simpleInfo) IsDir() bool        { return s.dir }
func (s simpleInfo) Sys() any           { return nil }

func fileInfoOf(f *os.File) os.FileInfo {
	info, err := f.Stat()
	if err != nil {
		return simpleInfo{name: "database.sqlite", mode: 0o600, mod: time.Now()}
	}
	return info
}

func addTree(tw *tar.Writer, base, src, archiveRoot string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(base, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == ".lock" || strings.HasPrefix(rel, "tmp/") || strings.HasPrefix(rel, "backups/") {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		link := ""
		if info.Mode()&os.ModeSymlink != 0 {
			link, err = os.Readlink(path)
			if err != nil {
				return err
			}
		}
		hdr, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		hdr.Name = rel
		hdr.Uid = 0
		hdr.Gid = 0
		hdr.Uname = ""
		hdr.Gname = ""
		if info.IsDir() {
			if rel == archiveRoot {
				return nil
			}
			hdr.Name += "/"
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			if _, err := io.Copy(tw, f); err != nil {
				return err
			}
		}
		return nil
	})
}

// encryptStream writes magic, salt, then AES-GCM chunks.
func encryptStream(out io.Writer, passphrase string, produce func(io.Writer) error) error {
	if _, err := out.Write(magic); err != nil {
		return err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	if _, err := out.Write(salt); err != nil {
		return err
	}
	key, err := scrypt.Key([]byte(passphrase), salt, scryptN, scryptR, scryptP, 32)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	ew := &chunkEncryptWriter{w: out, gcm: gcm, index: 0}
	if err := produce(ew); err != nil {
		return err
	}
	return ew.Close()
}

type chunkEncryptWriter struct {
	w     io.Writer
	gcm   cipher.AEAD
	buf   []byte
	index uint64
}

func (w *chunkEncryptWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	total := len(p)
	for len(w.buf) >= chunkSize {
		if err := w.encryptChunk(w.buf[:chunkSize], false); err != nil {
			return 0, err
		}
		w.buf = w.buf[chunkSize:]
	}
	return total, nil
}

func (w *chunkEncryptWriter) Close() error {
	if len(w.buf) > 0 {
		if err := w.encryptChunk(w.buf, false); err != nil {
			return err
		}
		w.buf = nil
	}
	return w.encryptChunk(nil, true)
}

func (w *chunkEncryptWriter) encryptChunk(plain []byte, final bool) error {
	nonce := make([]byte, w.gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	aad := make([]byte, 9)
	binary.BigEndian.PutUint64(aad[:8], w.index)
	if final {
		aad[8] = 1
	}
	ct := w.gcm.Seal(nil, nonce, plain, aad)
	payload := append(nonce, ct...)
	var lenbuf [4]byte
	binary.BigEndian.PutUint32(lenbuf[:], uint32(len(payload)))
	if _, err := w.w.Write(lenbuf[:]); err != nil {
		return err
	}
	if _, err := w.w.Write(payload); err != nil {
		return err
	}
	w.index++
	return nil
}

// DecryptFile decrypts an archive to dst.
func DecryptFile(src, dst, passphrase string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	m := make([]byte, len(magic))
	if _, err := io.ReadFull(in, m); err != nil || string(m) != string(magic) {
		return errors.New("not an ansible-manager backup archive")
	}
	salt := make([]byte, 16)
	if _, err := io.ReadFull(in, salt); err != nil {
		return err
	}
	key, err := scrypt.Key([]byte(passphrase), salt, scryptN, scryptR, scryptP, 32)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	var lenbuf [4]byte
	var index uint64
	for {
		if _, err := io.ReadFull(in, lenbuf[:]); err != nil {
			return fmt.Errorf("truncated backup archive: %w", err)
		}
		n := binary.BigEndian.Uint32(lenbuf[:])
		if n < 12 || n > chunkSize+1024 {
			return errors.New("invalid encrypted chunk in backup")
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(in, payload); err != nil {
			return err
		}
		if len(payload) < gcm.NonceSize()+gcm.Overhead() {
			return errors.New("invalid encrypted chunk")
		}
		nonce, ct := payload[:gcm.NonceSize()], payload[gcm.NonceSize():]
		aad := make([]byte, 9)
		binary.BigEndian.PutUint64(aad[:8], index)
		plain, err := gcm.Open(nil, nonce, ct, aad)
		if err != nil {
			// Try final marker.
			if len(aad) == 9 {
				aad[8] = 1
				if p2, err2 := gcm.Open(nil, nonce, ct, aad); err2 == nil {
					if len(p2) == 0 {
						return out.Sync()
					}
					plain, err = p2, nil
				}
			}
		}
		if err != nil {
			return errors.New("backup decryption failed: wrong passphrase or corrupted archive")
		}
		if len(plain) == 0 {
			return out.Sync()
		}
		if _, err := out.Write(plain); err != nil {
			return err
		}
		index++
	}
}

// Restore decrypts and restores a backup into the configured data directory.
// The application must be stopped.
func Restore(ctx context.Context, cfg *config.Config, archivePath, passphrase string) error {
	if _, err := os.Stat(filepath.Join(cfg.DataDir, ".lock")); err == nil {
		return errors.New("the application appears to be running (data/.lock exists); stop it before restoring")
	}
	if len(passphrase) < 10 {
		return errors.New("backup passphrase is required")
	}
	work, err := os.MkdirTemp(filepath.Join(cfg.DataDir, "tmp"), "restore-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	tarPath := filepath.Join(work, "archive.tar.gz")
	if err := DecryptFile(archivePath, tarPath, passphrase); err != nil {
		return err
	}
	extractDir := filepath.Join(work, "content")
	if err := extractArchive(tarPath, extractDir); err != nil {
		return err
	}
	manifestRaw, err := os.ReadFile(filepath.Join(extractDir, "manifest.json"))
	if err != nil {
		return errors.New("backup has no manifest")
	}
	var manifest Manifest
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil || manifest.Format != 1 {
		return errors.New("unsupported backup manifest")
	}
	if manifest.Kind != "full" && manifest.Kind != "config" {
		return errors.New("unsupported backup kind")
	}
	if _, err := os.Stat(filepath.Join(extractDir, "database.sqlite")); err != nil {
		return errors.New("backup is missing database.sqlite")
	}
	if keyInfo, err := os.Stat(filepath.Join(extractDir, "secrets", "master.key")); err != nil || keyInfo.Size() != 32 {
		return errors.New("backup is missing a valid master key")
	}
	_ = ctx
	// Safety copy of replaceable paths.
	safety := filepath.Join(cfg.DataDir, ".pre-restore-"+time.Now().Format("20060102-150405"))
	if err := os.MkdirAll(safety, 0o700); err != nil {
		return err
	}
	replaced := []string{}
	rollback := func() {
		for _, name := range replaced {
			_ = os.RemoveAll(filepath.Join(cfg.DataDir, name))
			_ = os.Rename(filepath.Join(safety, name), filepath.Join(cfg.DataDir, name))
		}
	}
	restoreItem := func(name string) error {
		src := filepath.Join(extractDir, name)
		if _, err := os.Stat(src); err != nil {
			return nil
		}
		dst := filepath.Join(cfg.DataDir, name)
		if _, err := os.Stat(dst); err == nil {
			if err := os.Rename(dst, filepath.Join(safety, name)); err != nil {
				return err
			}
			replaced = append(replaced, name)
		}
		return os.Rename(src, dst)
	}
	// Database and keys must be restored first; directory roots follow.
	_ = os.Remove(filepath.Join(cfg.DataDir, "database.sqlite-wal"))
	_ = os.Remove(filepath.Join(cfg.DataDir, "database.sqlite-shm"))
	for _, name := range []string{"database.sqlite", "secrets", "projects", "environments", "py", "executions", "logs", "credentials", "inventories"} {
		if err := restoreItem(name); err != nil {
			rollback()
			return fmt.Errorf("restore %s failed: %w", name, err)
		}
	}
	_ = os.RemoveAll(safety)
	_ = os.Chmod(filepath.Join(cfg.DataDir, "database.sqlite"), 0o600)
	return nil
}

func extractArchive(archive, dest string) error {
	in, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer in.Close()
	gz, err := gzip.NewReader(in)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	absDest, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(absDest, 0o700); err != nil {
		return err
	}
	var total int64
	entries := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		entries++
		if entries > 500000 {
			return errors.New("backup archive contains too many entries")
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		if name == "" {
			continue
		}
		root := strings.SplitN(filepath.ToSlash(name), "/", 2)[0]
		if !allowedRoots[root] {
			return fmt.Errorf("backup contains unexpected path %q", hdr.Name)
		}
		if filepath.IsAbs(name) || strings.Contains(name, "\x00") {
			return fmt.Errorf("unsafe backup path %q", hdr.Name)
		}
		target := filepath.Join(absDest, filepath.Clean(name))
		if target != absDest && !strings.HasPrefix(target, absDest+string(filepath.Separator)) {
			return fmt.Errorf("backup path escapes destination: %q", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, os.FileMode(hdr.Mode)&0o777|0o700); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if hdr.Size < 0 || total+hdr.Size > 20<<30 {
				return errors.New("backup archive is too large")
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
				return err
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode)&0o777)
			if err != nil {
				return err
			}
			n, err := io.Copy(f, io.LimitReader(tr, hdr.Size+1))
			f.Close()
			if err != nil {
				return err
			}
			if n != hdr.Size {
				return errors.New("truncated file in backup archive")
			}
			total += n
		case tar.TypeSymlink:
			if !safeBackupLink(absDest, filepath.Dir(target), hdr.Linkname) {
				// Virtualenv symlinks embed absolute paths from the source data
				// directory. A restored environment must be rebuilt after a path
				// change anyway, so skip only these runtime-internal links
				// instead of failing the whole restore. Python distribution
				// links are normally relative and remain safe.
				if root == "environments" || root == "py" {
					continue
				}
				return fmt.Errorf("backup symlink %q points outside destination", hdr.Name)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
				return err
			}
			_ = os.Remove(target)
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported backup entry type for %q", hdr.Name)
		}
	}
	return nil
}

func safeBackupLink(root, dir, target string) bool {
	if filepath.IsAbs(target) {
		return false
	}
	resolved := filepath.Clean(filepath.Join(dir, target))
	root = filepath.Clean(root)
	return resolved == root || strings.HasPrefix(resolved, root+string(filepath.Separator))
}

// Cleanup removes expired backup files in dir.
func Cleanup(dir string, retentionDays int) ([]string, error) {
	if retentionDays <= 0 {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	cutoff := time.Now().Add(-time.Duration(retentionDays) * 24 * time.Hour)
	var removed []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".ambackup") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			if err := os.Remove(filepath.Join(dir, e.Name())); err == nil {
				removed = append(removed, e.Name())
			}
		}
	}
	sort.Strings(removed)
	return removed, nil
}

// List returns available backup archives.
func List(dir string) ([]BackupFile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []BackupFile{}, nil
		}
		return nil, err
	}
	out := []BackupFile{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".ambackup") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		kind := "full"
		if strings.Contains(e.Name(), "-config-") {
			kind = "config"
		}
		out = append(out, BackupFile{Name: e.Name(), Path: filepath.Join(dir, e.Name()), SizeBytes: info.Size(),
			CreatedAt: info.ModTime().UTC().Format(time.RFC3339), Kind: kind})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, nil
}

// PassphraseFromEnv reads the backup passphrase from a file or environment.
func PassphraseFromEnv(file string) (string, error) {
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(b)), nil
	}
	return os.Getenv("AM_BACKUP_PASSPHRASE"), nil
}

// HashFile returns a SHA-256 for integrity diagnostics.
func HashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
