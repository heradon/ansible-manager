package runtime

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"ansible-manager/internal/shared"
)

const maxCommandOutput = 8 << 20

// runCommand executes a program with structured arguments and no shell. It
// returns combined output, truncated to a sane size.
func runCommand(ctx context.Context, timeout time.Duration, env []string, name string, args ...string) (string, error) {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin = nil
	out, err := cmd.CombinedOutput()
	if len(out) > maxCommandOutput {
		out = append([]byte("… output truncated …\n"), out[len(out)-maxCommandOutput:]...)
	}
	if ctx.Err() == context.DeadlineExceeded {
		return string(out), fmt.Errorf("command timed out after %s", timeout)
	}
	return string(out), err
}

// hashWriter is a small helper that exposes the SHA-256 sum.
type hashWriter struct {
	h interface {
		Write([]byte) (int, error)
		Sum([]byte) []byte
	}
}

func newSHA256() *hashWriter {
	return &hashWriter{h: sha256.New()}
}

func (h *hashWriter) Write(p []byte) (int, error) { return h.h.Write(p) }
func (h *hashWriter) SumHex() string              { return hex.EncodeToString(h.h.Sum(nil)) }

// extractTarGz extracts a tar.gz safely, rejecting absolute paths, traversal,
// links escaping the destination and special device entries. It limits total
// bytes and entry count.
func extractTarGz(archivePath, dest string, maxBytes int64, maxEntries int) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	absDest, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(absDest, 0o700); err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	var total int64
	entries := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		entries++
		if entries > maxEntries {
			return fmt.Errorf("archive contains more than %d entries", maxEntries)
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		if name == "" || name == "." {
			continue
		}
		if strings.Contains(name, "\x00") || filepath.IsAbs(name) {
			return fmt.Errorf("unsafe archive path %q", hdr.Name)
		}
		target := filepath.Join(absDest, filepath.Clean(name))
		if target != absDest && !strings.HasPrefix(target, absDest+string(filepath.Separator)) {
			return fmt.Errorf("archive entry escapes destination: %q", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, os.FileMode(hdr.Mode)&0o777|0o700); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if hdr.Size < 0 || total+hdr.Size > maxBytes {
				return fmt.Errorf("archive exceeds maximum extraction size of %d bytes", maxBytes)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode)&0o777)
			if err != nil {
				return err
			}
			n, err := io.Copy(out, io.LimitReader(tr, hdr.Size+1))
			if err != nil {
				out.Close()
				return err
			}
			if n != hdr.Size {
				out.Close()
				return fmt.Errorf("short read for archive entry %q", hdr.Name)
			}
			if err := out.Close(); err != nil {
				return err
			}
			total += n
		case tar.TypeSymlink:
			if !safeLinkTarget(absDest, filepath.Dir(target), hdr.Linkname) {
				return fmt.Errorf("symlink %q points outside extraction directory", hdr.Name)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
				return err
			}
			_ = os.Remove(target)
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				return err
			}
		case tar.TypeLink:
			linkTarget := filepath.Join(absDest, filepath.Clean(strings.TrimPrefix(hdr.Linkname, "./")))
			if linkTarget != absDest && !strings.HasPrefix(linkTarget, absDest+string(filepath.Separator)) {
				return fmt.Errorf("hard link %q points outside extraction directory", hdr.Name)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
				return err
			}
			_ = os.Remove(target)
			if err := os.Link(linkTarget, target); err != nil {
				return err
			}
		case tar.TypeXGlobalHeader, tar.TypeXHeader:
			continue
		default:
			return fmt.Errorf("unsupported archive entry type for %q", hdr.Name)
		}
	}
	return nil
}

func safeLinkTarget(root, linkDir, linkTarget string) bool {
	if filepath.IsAbs(linkTarget) {
		return false
	}
	resolved := filepath.Clean(filepath.Join(linkDir, linkTarget))
	root = filepath.Clean(root)
	return resolved == root || strings.HasPrefix(resolved, root+string(filepath.Separator))
}

// rewriteVenvPaths repairs absolute paths embedded in console scripts and
// activation files after a venv directory has been renamed.
func rewriteVenvPaths(venvDir, oldPrefix, newPrefix string) error {
	oldBytes := []byte(oldPrefix)
	return filepath.WalkDir(venvDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() > 2<<20 || info.Size() < int64(len(oldBytes)) {
			return nil
		}
		switch filepath.Ext(path) {
		case ".so", ".pyc", ".pyo":
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(data, oldBytes) {
			data = bytes.ReplaceAll(data, oldBytes, []byte(newPrefix))
			if err := shared.WriteFileAtomic(path, data, info.Mode().Perm()); err != nil {
				return err
			}
		}
		return nil
	})
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm()|0o700)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if !safeLinkTarget(dst, filepath.Dir(target), link) {
				return fmt.Errorf("refusing to copy symlink escaping target: %s", path)
			}
			_ = os.Remove(target)
			return os.Symlink(link, target)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("refusing to copy special file %s", path)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		if err := out.Close(); err != nil {
			return err
		}
		return nil
	})
}
