// Package runtime manages portable Python interpreters, isolated Ansible
// execution environments, Python packages and Galaxy content.
package runtime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"ansible-manager/internal/config"
	"ansible-manager/internal/shared"
	"ansible-manager/internal/store"
	"ansible-manager/internal/tasks"
)

type Runtime struct {
	DB    *store.Store
	Cfg   *config.Config
	Tasks *tasks.Manager
	Log   *slog.Logger
	HTTP  *http.Client

	pythonMu    sync.Mutex
	pythonCache []PythonRelease
	pythonAt    time.Time
	buildLocks  sync.Map
	envLocks    sync.Map
}

// LockEnvironment acquires an exclusive dependency-mutation lock. The returned
// function releases it. Running jobs hold a shared lock for their lifetime.
func (r *Runtime) LockEnvironment(id string) func() {
	v, _ := r.envLocks.LoadOrStore(id, &sync.RWMutex{})
	mu := v.(*sync.RWMutex)
	mu.Lock()
	return mu.Unlock
}

// LockEnvironmentRead is held by a starting/running job so dependency
// changes cannot modify its environment.
func (r *Runtime) LockEnvironmentRead(id string) func() {
	v, _ := r.envLocks.LoadOrStore(id, &sync.RWMutex{})
	mu := v.(*sync.RWMutex)
	mu.RLock()
	return mu.RUnlock
}

var httpClientShort = http.Client{Timeout: 60 * time.Second}

func httpNewRequest(ctx context.Context, url string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ansible-manager")
	req.Header.Set("Accept", "application/json")
	return req, nil
}

func New(db *store.Store, cfg *config.Config, tm *tasks.Manager, log *slog.Logger) *Runtime {
	return &Runtime{
		DB:    db,
		Cfg:   cfg,
		Tasks: tm,
		Log:   log,
		HTTP:  &http.Client{Timeout: 30 * time.Minute},
	}
}

// ResolveDataRel turns a path stored relative to the data directory into an
// absolute path. Absolute paths are rejected for data-directory content.
func (r *Runtime) ResolveDataRel(rel string) (string, error) {
	if rel == "" {
		return "", errors.New("empty data path")
	}
	if filepath.IsAbs(rel) {
		// Older versions may have stored absolute paths. Only accept them if
		// they are inside the configured data directory.
		absBase, _ := filepath.Abs(r.Cfg.DataDir)
		absPath, err := filepath.Abs(rel)
		if err != nil {
			return "", err
		}
		if absPath == absBase || strings.HasPrefix(absPath, absBase+string(filepath.Separator)) {
			return absPath, nil
		}
		return "", fmt.Errorf("path %q is outside the data directory", rel)
	}
	return shared.SafeJoin(r.Cfg.DataDir, rel)
}

func (r *Runtime) DataRel(abs string) (string, error) {
	base, err := filepath.Abs(r.Cfg.DataDir)
	if err != nil {
		return "", err
	}
	full, err := filepath.Abs(abs)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(base, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q is outside data directory", abs)
	}
	return filepath.ToSlash(rel), nil
}

// PythonRelease describes one downloadable python-build-standalone asset.
type PythonRelease struct {
	Series      string `json:"series"`
	Version     string `json:"version"`
	ReleaseTag  string `json:"release_tag"`
	URL         string `json:"url"`
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
	Arch        string `json:"arch"`
	InstalledID string `json:"installed_id,omitempty"`
	Installed   bool   `json:"installed"`
	Update      bool   `json:"update_available"`
}

type githubRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name   string `json:"name"`
		Size   int64  `json:"size"`
		Digest string `json:"digest"`
		URL    string `json:"browser_download_url"`
	} `json:"assets"`
}

var pythonAssetRe = regexp.MustCompile(`^cpython-(\d+\.\d+\.\d+)\+(\d+)-([a-z0-9_]+)-unknown-linux-gnu-install_only\.tar\.gz$`)

func archName() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	case "386":
		return "i686"
	case "ppc64le":
		return "ppc64le"
	case "s390x":
		return "s390x"
	default:
		return runtime.GOARCH
	}
}

// AvailablePython returns the latest available patch per Python series for
// the current Linux architecture. Results are cached briefly.
func (r *Runtime) AvailablePython(ctx context.Context, force bool) ([]PythonRelease, error) {
	r.pythonMu.Lock()
	defer r.pythonMu.Unlock()
	if !force && time.Since(r.pythonAt) < 15*time.Minute && r.pythonCache != nil {
		return r.enrichPython(ctx, r.pythonCache)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"https://api.github.com/repos/astral-sh/python-build-standalone/releases/latest", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ansible-manager")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("query python-build-standalone releases: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("python-build-standalone API returned HTTP %d", resp.StatusCode)
	}
	var rel githubRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, err
	}
	arch := archName()
	bySeries := map[string]PythonRelease{}
	for _, a := range rel.Assets {
		m := pythonAssetRe.FindStringSubmatch(a.Name)
		if m == nil || m[3] != arch {
			continue
		}
		sha := strings.TrimPrefix(a.Digest, "sha256:")
		if sha == "" {
			// Integrity verification is mandatory; skip assets without a
			// published SHA-256 digest.
			continue
		}
		version := m[1]
		series := version[:strings.LastIndex(version, ".")]
		cur, exists := bySeries[series]
		if !exists || versionGreater(version, cur.Version) {
			bySeries[series] = PythonRelease{
				Series: series, Version: version, ReleaseTag: rel.TagName,
				URL: a.URL, SHA256: sha, Size: a.Size, Arch: arch,
			}
		}
	}
	if len(bySeries) == 0 {
		return nil, fmt.Errorf("no python-build-standalone %s assets found in release %s", arch, rel.TagName)
	}
	out := make([]PythonRelease, 0, len(bySeries))
	for _, v := range bySeries {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return versionGreater(out[i].Series, out[j].Series) })
	r.pythonCache = out
	r.pythonAt = time.Now()
	return r.enrichPython(ctx, out)
}

func (r *Runtime) enrichPython(ctx context.Context, releases []PythonRelease) ([]PythonRelease, error) {
	rows, err := r.DB.DB.QueryContext(ctx, `SELECT id,series,version,status FROM python_versions`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	installed := map[string]struct {
		ID, Status string
	}{}
	for rows.Next() {
		var id, series, version, status string
		if err := rows.Scan(&id, &series, &version, &status); err != nil {
			return nil, err
		}
		installed[version] = struct {
			ID, Status string
		}{id, status}
	}
	out := make([]PythonRelease, len(releases))
	copy(out, releases)
	for i := range out {
		if in, ok := installed[out[i].Version]; ok {
			out[i].InstalledID = in.ID
			out[i].Installed = in.Status == "installed" || in.Status == "valid"
		}
		// An update is available if an older patch of this series is installed.
		for version, in := range installed {
			if strings.HasPrefix(version, out[i].Series+".") && version != out[i].Version && in.Status == "installed" {
				out[i].Update = true
			}
		}
	}
	return out, nil
}

func versionGreater(a, b string) bool {
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var ai, bi int
		if i < len(pa) {
			ai, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			bi, _ = strconv.Atoi(pb[i])
		}
		if ai != bi {
			return ai > bi
		}
	}
	return false
}

// InstallPython downloads, verifies and installs one release. Progress is
// exposed through the returned task.
func (r *Runtime) InstallPython(release PythonRelease) (*tasks.Task, error) {
	if runtime.GOOS != "linux" {
		return nil, errors.New("portable Python installation is supported on Linux only")
	}
	relPath := filepath.ToSlash(filepath.Join("py", "python"+release.Series, release.Version))
	target, err := r.ResolveDataRel(relPath)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(target, "bin", "python3")); err == nil {
		return nil, errors.New("this Python version is already installed")
	}
	id := shared.NewID()
	_, err = r.DB.DB.Exec(`INSERT INTO python_versions(id,series,version,path,status,source_url,sha256,size_bytes,last_checked_at)
		VALUES(?,?,?,?,'installing',?,?,?,?)`, id, release.Series, release.Version, relPath,
		release.URL, release.SHA256, release.Size, shared.Now())
	if err != nil {
		return nil, err
	}
	t := r.Tasks.Start("python.install", fmt.Sprintf("Install Python %s", release.Version))
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		err := r.installPython(ctx, id, release, relPath, target, t.ID)
		if err != nil {
			_, _ = r.DB.DB.Exec(`UPDATE python_versions SET status='error', error=? WHERE id=?`, err.Error(), id)
			r.Log.Error("python installation failed", "version", release.Version, "error", err)
			r.Tasks.Finish(t.ID, map[string]any{"python_version_id": id}, err)
			return
		}
		_, _ = r.DB.DB.Exec(`UPDATE python_versions SET status='installed', installed_at=?, error='' WHERE id=?`, shared.Now(), id)
		r.Tasks.Finish(t.ID, map[string]any{"python_version_id": id, "version": release.Version}, nil)
	}()
	return t, nil
}

func (r *Runtime) installPython(ctx context.Context, id string, release PythonRelease, relPath, target, taskID string) error {
	tmpRoot := filepath.Join(r.Cfg.DataDir, "tmp")
	work, err := os.MkdirTemp(tmpRoot, "py-install-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	archive := filepath.Join(work, "python.tar.gz")
	r.Tasks.Update(taskID, "Downloading "+release.URL, 1)
	if err := r.downloadVerified(ctx, release.URL, archive, release.SHA256, release.Size, func(done, total int64) {
		if total > 0 {
			p := int(done * 55 / total)
			r.Tasks.Update(taskID, fmt.Sprintf("Downloading Python %s (%.0f%%)", release.Version, float64(done)*100/float64(total)), p)
		}
	}); err != nil {
		return err
	}
	r.Tasks.Update(taskID, "Verifying checksum completed", 58)
	extractDir := filepath.Join(work, "extract")
	if err := os.MkdirAll(extractDir, 0o700); err != nil {
		return err
	}
	r.Tasks.Update(taskID, "Extracting Python distribution", 62)
	if err := extractTarGz(archive, extractDir, 1<<30, 200000); err != nil {
		return fmt.Errorf("extract Python archive: %w", err)
	}
	src := filepath.Join(extractDir, "python")
	if _, err := os.Stat(filepath.Join(src, "bin", "python3")); err != nil {
		return errors.New("downloaded archive does not contain python/bin/python3")
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		return err
	}
	_ = os.RemoveAll(target)
	if err := os.Rename(src, target); err != nil {
		// Cross-device rename can fail if tmp is on another filesystem.
		if err := copyTree(src, target); err != nil {
			return err
		}
	}
	_ = os.Chmod(target, 0o750)
	r.Tasks.Update(taskID, "Validating interpreter", 90)
	out, err := runCommand(ctx, 60*time.Second, nil, filepath.Join(target, "bin", "python3"), "--version")
	if err != nil {
		return fmt.Errorf("interpreter validation failed: %w: %s", err, strings.TrimSpace(out))
	}
	got := strings.TrimSpace(out)
	if !strings.Contains(got, release.Version) {
		return fmt.Errorf("interpreter reports %q, expected %s", got, release.Version)
	}
	r.Tasks.Update(taskID, "Python "+got+" installed", 100)
	r.Log.Info("installed portable Python", "version", release.Version, "path", relPath)
	return nil
}

// RemovePython removes an unused interpreter installation.
func (r *Runtime) RemovePython(ctx context.Context, id string) error {
	var relPath, version string
	if err := r.DB.DB.QueryRowContext(ctx, `SELECT path,version FROM python_versions WHERE id=?`, id).Scan(&relPath, &version); err != nil {
		return err
	}
	var deps int
	if err := r.DB.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM environments WHERE python_version_id=?`, id).Scan(&deps); err != nil {
		return err
	}
	if deps > 0 {
		return fmt.Errorf("Python %s is used by %d execution environment(s) and cannot be removed", version, deps)
	}
	path, err := r.ResolveDataRel(relPath)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(path); err != nil {
		return err
	}
	_, err = r.DB.DB.ExecContext(ctx, `DELETE FROM python_versions WHERE id=?`, id)
	return err
}

// ValidatePython checks an installed interpreter.
func (r *Runtime) ValidatePython(ctx context.Context, id string) (string, error) {
	var relPath string
	if err := r.DB.DB.QueryRowContext(ctx, `SELECT path FROM python_versions WHERE id=?`, id).Scan(&relPath); err != nil {
		return "", err
	}
	path, err := r.ResolveDataRel(relPath)
	if err != nil {
		return "", err
	}
	python := filepath.Join(path, "bin", "python3")
	out, err := runCommand(ctx, 30*time.Second, nil, python, "--version")
	if err != nil {
		return "", fmt.Errorf("python validation failed: %w: %s", err, strings.TrimSpace(out))
	}
	status := "installed"
	if _, statErr := os.Stat(filepath.Join(path, "bin", "pip3")); statErr != nil {
		status = "partial"
	}
	_, _ = r.DB.DB.ExecContext(ctx, `UPDATE python_versions SET status=?, error='', last_checked_at=? WHERE id=?`, status, shared.Now(), id)
	return strings.TrimSpace(out), nil
}

// CheckPythonUpdates compares installed patch versions with available ones.
func (r *Runtime) CheckPythonUpdates(ctx context.Context) ([]PythonRelease, error) {
	available, err := r.AvailablePython(ctx, true)
	if err != nil {
		return nil, err
	}
	var out []PythonRelease
	for _, rel := range available {
		var n int
		if err := r.DB.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM python_versions WHERE series=? AND version<>? AND status='installed'`,
			rel.Series, rel.Version).Scan(&n); err != nil {
			return nil, err
		}
		if n > 0 && !rel.Installed {
			rel.Update = true
			out = append(out, rel)
		}
	}
	return out, nil
}

type PythonVersionRow struct {
	ID          string `json:"id"`
	Series      string `json:"series"`
	Version     string `json:"version"`
	Path        string `json:"path"`
	Status      string `json:"status"`
	SHA256      string `json:"sha256"`
	SourceURL   string `json:"source_url"`
	SizeBytes   int64  `json:"size_bytes"`
	InstalledAt string `json:"installed_at,omitempty"`
	Error       string `json:"error,omitempty"`
	EnvCount    int    `json:"environment_count"`
}

func (r *Runtime) InstalledPython(ctx context.Context) ([]PythonVersionRow, error) {
	rows, err := r.DB.DB.QueryContext(ctx, `SELECT p.id,p.series,p.version,p.path,p.status,p.sha256,p.source_url,p.size_bytes,
		COALESCE(p.installed_at,''),p.error,
		(SELECT COUNT(1) FROM environments e WHERE e.python_version_id=p.id)
		FROM python_versions p ORDER BY p.series DESC, p.version DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PythonVersionRow{}
	for rows.Next() {
		var p PythonVersionRow
		if err := rows.Scan(&p.ID, &p.Series, &p.Version, &p.Path, &p.Status, &p.SHA256, &p.SourceURL, &p.SizeBytes, &p.InstalledAt, &p.Error, &p.EnvCount); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (r *Runtime) PythonRow(ctx context.Context, id string) (PythonVersionRow, error) {
	var p PythonVersionRow
	err := r.DB.DB.QueryRowContext(ctx, `SELECT p.id,p.series,p.version,p.path,p.status,p.sha256,p.source_url,p.size_bytes,
		COALESCE(p.installed_at,''),p.error,
		(SELECT COUNT(1) FROM environments e WHERE e.python_version_id=p.id)
		FROM python_versions p WHERE p.id=?`, id).
		Scan(&p.ID, &p.Series, &p.Version, &p.Path, &p.Status, &p.SHA256, &p.SourceURL, &p.SizeBytes, &p.InstalledAt, &p.Error, &p.EnvCount)
	if errors.Is(err, sql.ErrNoRows) {
		return p, fmt.Errorf("Python version not found")
	}
	return p, err
}

func (r *Runtime) downloadVerified(ctx context.Context, url, dst, expectedSHA string, expectedSize int64, progress func(int64, int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "ansible-manager")
	resp, err := r.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download returned HTTP %d", resp.StatusCode)
	}
	if expectedSize > 0 && resp.ContentLength > 0 && resp.ContentLength != expectedSize {
		return fmt.Errorf("download size %d does not match expected %d", resp.ContentLength, expectedSize)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	h := newSHA256()
	buf := make([]byte, 128*1024)
	var total int64
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				return werr
			}
			h.Write(buf[:n])
			total += int64(n)
			if progress != nil {
				progress(total, resp.ContentLength)
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			f.Close()
			return rerr
		}
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	sum := h.SumHex()
	if !strings.EqualFold(sum, expectedSHA) {
		_ = os.Remove(dst)
		return fmt.Errorf("SHA-256 mismatch: got %s, expected %s", sum, expectedSHA)
	}
	return nil
}
