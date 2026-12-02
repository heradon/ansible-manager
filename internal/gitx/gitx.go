// Package gitx wraps the local git executable for project history and
// repository synchronisation. It deliberately implements only the small set
// of operations the application needs.
package gitx

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type Client struct {
	Home   string
	LogDir string
}

type Auth struct {
	Username   string
	Password   string
	PrivateKey string
	Passphrase string
}

type Commit struct {
	Hash    string `json:"hash"`
	Short   string `json:"short"`
	Author  string `json:"author"`
	Email   string `json:"email"`
	When    string `json:"when"`
	Message string `json:"message"`
}

var safeRefRe = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)

func (c *Client) baseEnv() []string {
	env := []string{
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Ansible Manager",
		"GIT_AUTHOR_EMAIL=ansible-manager@localhost",
		"GIT_COMMITTER_NAME=Ansible Manager",
		"GIT_COMMITTER_EMAIL=ansible-manager@localhost",
		"LC_ALL=C",
	}
	if c.Home != "" {
		env = append(env, "HOME="+c.Home)
	}
	return env
}

func (c *Client) run(ctx context.Context, dir string, timeout time.Duration, env []string, args ...string) (string, error) {
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(), append(c.baseEnv(), env...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if cctx.Err() == context.DeadlineExceeded {
		return string(out), fmt.Errorf("git command timed out")
	}
	if err != nil {
		return string(out), fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// Available checks whether git is installed.
func (c *Client) Available(ctx context.Context) (string, error) {
	out, err := c.run(ctx, "", 15*time.Second, nil, "--version")
	return strings.TrimSpace(out), err
}

// EnsureRepo initializes a repository and makes an initial commit if needed.
func (c *Client) EnsureRepo(ctx context.Context, dir string) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); errors.Is(err, os.ErrNotExist) {
		if _, err := c.run(ctx, dir, 30*time.Second, nil, "init", "-b", "main"); err != nil {
			return err
		}
		if _, err := c.run(ctx, dir, 30*time.Second, nil, "config", "user.name", "Ansible Manager"); err != nil {
			return err
		}
		if _, err := c.run(ctx, dir, 30*time.Second, nil, "config", "user.email", "ansible-manager@localhost"); err != nil {
			return err
		}
	}
	return nil
}

// Head returns the current commit hash, or an empty string for an empty repo.
func (c *Client) Head(ctx context.Context, dir string) (string, error) {
	out, err := c.run(ctx, dir, 30*time.Second, nil, "rev-parse", "HEAD")
	if err != nil {
		if strings.Contains(err.Error(), "unknown revision") || strings.Contains(err.Error(), "ambiguous argument") {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// Status returns the short HEAD and whether the working tree has changes.
func (c *Client) Status(ctx context.Context, dir string) (string, bool, error) {
	head, err := c.Head(ctx, dir)
	if err != nil {
		return "", false, err
	}
	out, err := c.run(ctx, dir, 30*time.Second, nil, "status", "--porcelain")
	if err != nil {
		return head, false, err
	}
	return head, strings.TrimSpace(out) != "", nil
}

// CommitAll stages all files and commits. If there is nothing to commit, the
// current HEAD is returned.
func (c *Client) CommitAll(ctx context.Context, dir, message string) (string, error) {
	if _, err := c.run(ctx, dir, 30*time.Second, nil, "add", "-A", "--", "."); err != nil {
		return "", err
	}
	status, err := c.run(ctx, dir, 30*time.Second, nil, "status", "--porcelain")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(status) == "" {
		return c.Head(ctx, dir)
	}
	if _, err := c.run(ctx, dir, 60*time.Second, nil, "commit", "-m", message); err != nil {
		return "", err
	}
	return c.Head(ctx, dir)
}

// Log returns the latest commits.
func (c *Client) Log(ctx context.Context, dir string, limit int) ([]Commit, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	out, err := c.run(ctx, dir, 60*time.Second, nil, "log", "--format=%H%x1f%h%x1f%an%x1f%ae%x1f%aI%x1f%s%x1e", "-n", fmt.Sprint(limit))
	if err != nil {
		if strings.Contains(err.Error(), "does not have any commits") || strings.Contains(err.Error(), "unknown revision") {
			return []Commit{}, nil
		}
		return nil, err
	}
	var commits []Commit
	for _, rec := range strings.Split(out, "\x1e") {
		rec = strings.TrimSpace(rec)
		if rec == "" {
			continue
		}
		parts := strings.Split(rec, "\x1f")
		if len(parts) < 6 {
			continue
		}
		commits = append(commits, Commit{Hash: parts[0], Short: parts[1], Author: parts[2], Email: parts[3], When: parts[4], Message: parts[5]})
	}
	return commits, nil
}

// Diff returns a unified diff for one commit (or one file in it).
func (c *Client) Diff(ctx context.Context, dir, commit, filePath string) (string, error) {
	if !safeRefRe.MatchString(commit) {
		return "", errors.New("invalid commit reference")
	}
	args := []string{"show", "--format=fuller", "--no-color", commit}
	if filePath != "" {
		clean, err := safeRel(filePath)
		if err != nil {
			return "", err
		}
		args = append(args, "--", clean)
	}
	out, err := c.run(ctx, dir, 60*time.Second, nil, args...)
	if len(out) > 2<<20 {
		out = out[:2<<20] + "\n… diff truncated …\n"
	}
	return out, err
}

// FileAt returns a file's content at a commit.
func (c *Client) FileAt(ctx context.Context, dir, commit, filePath string) ([]byte, error) {
	if !safeRefRe.MatchString(commit) {
		return nil, errors.New("invalid commit reference")
	}
	clean, err := safeRel(filePath)
	if err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, "git", "show", commit+":"+clean)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), c.baseEnv()...)
	out, err := cmd.Output()
	if len(out) > 5<<20 {
		return nil, errors.New("file is too large")
	}
	if err != nil {
		return nil, fmt.Errorf("file not found in commit: %w", err)
	}
	return out, nil
}

// Restore restores all files from a commit and commits the restored state.
func (c *Client) Restore(ctx context.Context, dir, commit string) (string, error) {
	if !safeRefRe.MatchString(commit) {
		return "", errors.New("invalid commit reference")
	}
	if _, err := c.run(ctx, dir, 60*time.Second, nil, "restore", "--source", commit, "--worktree", "--staged", ":/"); err != nil {
		return "", err
	}
	return c.CommitAll(ctx, dir, "Restore project version "+shortHash(commit))
}

func shortHash(h string) string {
	if len(h) > 8 {
		return h[:8]
	}
	return h
}

// ArchiveToDir exports a commit to a directory without relying on a shell.
func (c *Client) ArchiveToDir(ctx context.Context, dir, commit, dest string) error {
	if !safeRefRe.MatchString(commit) {
		return errors.New("invalid commit reference")
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(cctx, "git", "archive", "--format=tar", commit)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), c.baseEnv()...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	extractErr := extractTarStream(stdout, dest)
	if extractErr != nil {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
		return extractErr
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("git archive: %w: %s", err, stderr.String())
	}
	return nil
}

func extractTarStream(r io.Reader, dest string) error {
	absDest, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(absDest, 0o700); err != nil {
		return err
	}
	tr := tar.NewReader(r)
	var total int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		if name == "" || name == "." {
			continue
		}
		if filepath.IsAbs(name) || strings.Contains(name, "\x00") {
			return fmt.Errorf("unsafe path in git archive: %q", hdr.Name)
		}
		target := filepath.Join(absDest, filepath.Clean(name))
		if target != absDest && !strings.HasPrefix(target, absDest+string(filepath.Separator)) {
			return fmt.Errorf("git archive escapes destination: %q", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o750); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if hdr.Size < 0 || total+hdr.Size > 2<<30 {
				return errors.New("git archive is too large")
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
				return err
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode)&0o777)
			if err != nil {
				return err
			}
			n, err := io.Copy(f, tr)
			f.Close()
			if err != nil {
				return err
			}
			total += n
		case tar.TypeSymlink:
			// Reject symlinks in execution snapshots to keep paths contained.
			return fmt.Errorf("project contains unsupported symlink %q", hdr.Name)
		case tar.TypeXGlobalHeader, tar.TypeXHeader:
			continue
		default:
			return fmt.Errorf("unsupported entry in git archive: %q", hdr.Name)
		}
	}
	return nil
}

func safeRel(p string) (string, error) {
	p = strings.ReplaceAll(p, "\\", "/")
	p = strings.TrimPrefix(p, "./")
	if p == "" || strings.HasPrefix(p, "/") {
		return "", errors.New("invalid path")
	}
	clean := filepath.ToSlash(filepath.Clean(p))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "\x00") {
		return "", errors.New("path escapes project")
	}
	for _, part := range strings.Split(clean, "/") {
		if part == ".git" {
			return "", errors.New("access to .git is not allowed")
		}
	}
	return clean, nil
}

// ValidateRemoteURL rejects unsafe transports and option injection.
func ValidateRemoteURL(raw string) error {
	if raw == "" || strings.HasPrefix(raw, "-") || strings.ContainsAny(raw, "\x00\r\n") {
		return errors.New("invalid Git URL")
	}
	if strings.Contains(raw, "::") {
		return errors.New("Git transport helpers are not allowed")
	}
	if strings.HasPrefix(raw, "git@") || strings.HasPrefix(raw, "ssh://") || strings.HasPrefix(raw, "git://") ||
		strings.HasPrefix(raw, "https://") || strings.HasPrefix(raw, "http://") {
		if strings.HasPrefix(raw, "http://") {
			// Plain HTTP is accepted for internal servers but flagged in the UI.
			return nil
		}
		return nil
	}
	return errors.New("Git URL must use https, ssh or git transport")
}

// WithAuth prepares askpass and SSH key files, returning environment and cleanup.
func (c *Client) WithAuth(ctx context.Context, dir string, a *Auth) ([]string, func(), error) {
	cleanupFuncs := []func(){}
	cleanup := func() {
		for i := len(cleanupFuncs) - 1; i >= 0; i-- {
			cleanupFuncs[i]()
		}
	}
	if a == nil {
		return nil, cleanup, nil
	}
	tmp, err := os.MkdirTemp(dir, "git-auth-*")
	if err != nil {
		return nil, cleanup, err
	}
	_ = os.Chmod(tmp, 0o700)
	cleanupFuncs = append(cleanupFuncs, func() { os.RemoveAll(tmp) })
	env := []string{}
	username := a.Username
	password := a.Password
	if a.PrivateKey != "" {
		keyPath := filepath.Join(tmp, "id_key")
		if err := os.WriteFile(keyPath, []byte(a.PrivateKey), 0o600); err != nil {
			cleanup()
			return nil, func() {}, err
		}
		cmd := "ssh -i " + shellQuote(keyPath) + " -o IdentitiesOnly=yes"
		if a.Passphrase != "" {
			_ = a.Passphrase
		}
		env = append(env, "GIT_SSH_COMMAND="+cmd)
	}
	if password != "" {
		if username == "" {
			username = "x-access-token"
		}
		askpass := filepath.Join(tmp, "askpass.sh")
		script := "#!/bin/sh\ncase \"$1\" in\n*[Uu]sername*) printf '%s\\n' \"$AM_GIT_USERNAME\" ;;\n*) printf '%s\\n' \"$AM_GIT_PASSWORD\" ;;\nesac\n"
		if err := os.WriteFile(askpass, []byte(script), 0o700); err != nil {
			cleanup()
			return nil, func() {}, err
		}
		env = append(env, "GIT_ASKPASS="+askpass, "AM_GIT_USERNAME="+username, "AM_GIT_PASSWORD="+password)
	}
	return env, cleanup, nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Clone clones a remote repository into dir.
func (c *Client) Clone(ctx context.Context, url, branch, dir string, auth *Auth, tmpBase string) error {
	if err := ValidateRemoteURL(url); err != nil {
		return err
	}
	if branch == "" {
		branch = "main"
	}
	if !safeRefRe.MatchString(branch) || strings.HasPrefix(branch, "-") {
		return errors.New("invalid branch name")
	}
	env, cleanup, err := c.WithAuth(ctx, tmpBase, auth)
	if err != nil {
		return err
	}
	defer cleanup()
	args := []string{"clone", "--branch", branch, "--single-branch", "--", url, dir}
	_, err = c.run(ctx, "", 10*time.Minute, env, args...)
	return err
}

// Sync fetches the configured branch and resets the working tree to it.
func (c *Client) Sync(ctx context.Context, dir, branch string, auth *Auth) error {
	if branch == "" {
		branch = "main"
	}
	if !safeRefRe.MatchString(branch) || strings.HasPrefix(branch, "-") {
		return errors.New("invalid branch name")
	}
	env, cleanup, err := c.WithAuth(ctx, filepath.Dir(dir), auth)
	if err != nil {
		return err
	}
	defer cleanup()
	if _, err := c.run(ctx, dir, 10*time.Minute, env, "fetch", "--prune", "origin", branch); err != nil {
		return err
	}
	if _, err := c.run(ctx, dir, time.Minute, nil, "reset", "--hard", "FETCH_HEAD"); err != nil {
		return err
	}
	if _, err := c.run(ctx, dir, time.Minute, nil, "clean", "-fdx"); err != nil {
		return err
	}
	return nil
}

// SetRemote updates origin without exposing credentials in the URL.
func (c *Client) SetRemote(ctx context.Context, dir, url string) error {
	if err := ValidateRemoteURL(url); err != nil {
		return err
	}
	_, err := c.run(ctx, dir, time.Minute, nil, "remote", "set-url", "origin", url)
	return err
}
