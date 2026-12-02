package runtime

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"ansible-manager/internal/shared"
)

var pipReqRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,100}(\s*\[[A-Za-z0-9,._-]+\])?\s*((==|>=|<=|~=|!=|>|<|===)\s*[A-Za-z0-9.*+!_-]+)?$`)
var pipNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,100}$`)

type OutdatedPackage struct {
	Name           string `json:"name"`
	Version        string `json:"version"`
	LatestVersion  string `json:"latest_version"`
	LatestFileType string `json:"latest_filetype,omitempty"`
}

type Snapshot struct {
	ID                string             `json:"id"`
	EnvironmentID     string             `json:"environment_id"`
	Kind              string             `json:"kind"`
	Label             string             `json:"label"`
	Path              string             `json:"path"`
	Freeze            []string           `json:"freeze"`
	GalaxyRoles       []GalaxyRole       `json:"galaxy_roles"`
	GalaxyCollections []GalaxyCollection `json:"galaxy_collections"`
	AnsibleVersion    string             `json:"ansible_version"`
	PythonVersionID   string             `json:"python_version_id"`
	RunnerVersion     string             `json:"runner_version"`
	CreatedAt         string             `json:"created_at"`
}

func (r *Runtime) envPaths(env Environment) (envDir, venv, venvPython string, err error) {
	envDir, err = r.ResolveDataRel(filepath.ToSlash(filepath.Join("environments", env.ID)))
	if err != nil {
		return
	}
	venv, err = r.ResolveDataRel(env.VenvPath)
	if err != nil {
		return
	}
	venvPython = filepath.Join(venv, "bin", "python")
	return
}

func (r *Runtime) ensureEnvMutable(ctx context.Context, envID string, lock bool) (func(), error) {
	release := func() {}
	if lock {
		release = r.LockEnvironment(envID)
	}
	active, err := r.activeJobsForEnv(ctx, envID)
	if err != nil {
		release()
		return nil, err
	}
	if active > 0 {
		release()
		return nil, fmt.Errorf("environment has %d active job(s); dependency changes are blocked until they finish", active)
	}
	return release, nil
}

// InstallPythonPackages installs or updates package requirements.
func (r *Runtime) InstallPythonPackages(ctx context.Context, envID string, specs []string) (Environment, error) {
	if len(specs) == 0 {
		return Environment{}, errors.New("at least one package requirement is required")
	}
	for _, s := range specs {
		s = strings.TrimSpace(s)
		if !pipReqRe.MatchString(s) || strings.HasPrefix(s, "-") {
			return Environment{}, fmt.Errorf("invalid or unsafe Python package requirement %q", s)
		}
	}
	env, err := r.Environment(ctx, envID)
	if err != nil {
		return env, err
	}
	release, err := r.ensureEnvMutable(ctx, envID, true)
	if err != nil {
		return env, err
	}
	defer release()
	if _, err := r.createSnapshot(ctx, env, "python", "before package installation"); err != nil {
		return env, fmt.Errorf("create rollback snapshot: %w", err)
	}
	_, _, venvPython, err := r.envPaths(env)
	if err != nil {
		return env, err
	}
	args := []string{"-m", "pip", "install", "--upgrade", "--no-input", "--disable-pip-version-check"}
	for _, s := range specs {
		args = append(args, strings.TrimSpace(s))
	}
	out, err := runCommand(ctx, 20*time.Minute, []string{"PIP_DISABLE_PIP_VERSION_CHECK=1"}, venvPython, args...)
	r.appendEnvLog(envID, "pip install "+strings.Join(specs, " "), out)
	if err != nil {
		return env, fmt.Errorf("pip install failed: %w: %s", err, lastLines(out, 1600))
	}
	return r.RefreshEnvironment(ctx, envID)
}

// UninstallPythonPackage removes one package.
func (r *Runtime) UninstallPythonPackage(ctx context.Context, envID, name string) (Environment, error) {
	if !pipNameRe.MatchString(name) {
		return Environment{}, errors.New("invalid package name")
	}
	env, err := r.Environment(ctx, envID)
	if err != nil {
		return env, err
	}
	release, err := r.ensureEnvMutable(ctx, envID, true)
	if err != nil {
		return env, err
	}
	defer release()
	if _, err := r.createSnapshot(ctx, env, "python", "before removing "+name); err != nil {
		return env, fmt.Errorf("create rollback snapshot: %w", err)
	}
	_, _, venvPython, err := r.envPaths(env)
	if err != nil {
		return env, err
	}
	out, err := runCommand(ctx, 5*time.Minute, nil, venvPython, "-m", "pip", "uninstall", "-y", "--disable-pip-version-check", name)
	r.appendEnvLog(envID, "pip uninstall "+name, out)
	if err != nil {
		return env, fmt.Errorf("pip uninstall failed: %w: %s", err, lastLines(out, 1000))
	}
	return r.RefreshEnvironment(ctx, envID)
}

// OutdatedPackages lists available Python package updates.
func (r *Runtime) OutdatedPackages(ctx context.Context, envID string) ([]OutdatedPackage, error) {
	env, err := r.Environment(ctx, envID)
	if err != nil {
		return nil, err
	}
	_, _, venvPython, err := r.envPaths(env)
	if err != nil {
		return nil, err
	}
	out, err := runCommand(ctx, 5*time.Minute, []string{"PIP_DISABLE_PIP_VERSION_CHECK=1"}, venvPython,
		"-m", "pip", "list", "--outdated", "--format=json", "--disable-pip-version-check")
	if err != nil {
		return nil, fmt.Errorf("pip list --outdated: %w: %s", err, lastLines(out, 1000))
	}
	var raw []OutdatedPackage
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return nil, fmt.Errorf("parse pip outdated output: %w: %s", err, lastLines(out, 500))
	}
	sort.Slice(raw, func(i, j int) bool { return strings.ToLower(raw[i].Name) < strings.ToLower(raw[j].Name) })
	return raw, nil
}

func (r *Runtime) appendEnvLog(envID, header, body string) {
	logPath := filepath.Join(r.Cfg.DataDir, "logs", "environment-"+envID+".log")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "\n--- %s: %s ---\n%s\n", shared.Now(), header, body)
}

// createSnapshot stores a restore point. For Python snapshots it downloads a
// wheelhouse so restore does not depend on future package availability.
func (r *Runtime) createSnapshot(ctx context.Context, env Environment, kind, label string) (Snapshot, error) {
	s := Snapshot{ID: shared.NewID(), EnvironmentID: env.ID, Kind: kind, Label: label,
		Freeze: []string{}, GalaxyRoles: env.GalaxyRoles, GalaxyCollections: env.GalaxyCollections,
		AnsibleVersion: env.AnsibleVersion, PythonVersionID: env.PythonVersionID, RunnerVersion: env.RunnerVersion,
		CreatedAt: shared.Now()}
	envDir, _, venvPython, err := r.envPaths(env)
	if err != nil {
		return s, err
	}
	snapDir := filepath.Join(envDir, "snapshots", s.ID)
	if err := os.MkdirAll(snapDir, 0o700); err != nil {
		return s, err
	}
	if kind == "python" || kind == "ansible" {
		freezeOut, err := runCommand(ctx, 2*time.Minute, nil, venvPython, "-m", "pip", "freeze", "--disable-pip-version-check")
		if err != nil {
			return s, fmt.Errorf("pip freeze: %w", err)
		}
		for _, line := range strings.Split(strings.TrimSpace(freezeOut), "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, "#") {
				s.Freeze = append(s.Freeze, line)
			}
		}
		reqFile := filepath.Join(snapDir, "requirements.txt")
		if err := os.WriteFile(reqFile, []byte(strings.Join(s.Freeze, "\n")+"\n"), 0o600); err != nil {
			return s, err
		}
		wheelhouse := filepath.Join(snapDir, "wheelhouse")
		if err := os.MkdirAll(wheelhouse, 0o700); err != nil {
			return s, err
		}
		out, err := runCommand(ctx, 20*time.Minute, []string{"PIP_DISABLE_PIP_VERSION_CHECK=1"}, venvPython,
			"-m", "pip", "download", "--dest", wheelhouse, "-r", reqFile, "--disable-pip-version-check")
		if err != nil {
			return s, fmt.Errorf("pip download for offline rollback failed: %w: %s", err, lastLines(out, 1400))
		}
	}
	if kind == "galaxy" || kind == "ansible" {
		galaxy := filepath.Join(envDir, "galaxy")
		if _, err := os.Stat(galaxy); err == nil {
			if err := archiveDirectory(galaxy, filepath.Join(snapDir, "galaxy.tar.gz")); err != nil {
				return s, err
			}
		}
	}
	rel, err := r.DataRel(snapDir)
	if err != nil {
		return s, err
	}
	s.Path = rel
	_, err = r.DB.DB.ExecContext(ctx, `INSERT INTO environment_snapshots(id,environment_id,kind,label,path,freeze_json,galaxy_roles_json,galaxy_collections_json,ansible_version,python_version_id,runner_version,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, s.ID, env.ID, kind, label, rel, shared.MustJSON(s.Freeze),
		shared.MustJSON(s.GalaxyRoles), shared.MustJSON(s.GalaxyCollections), s.AnsibleVersion, s.PythonVersionID, s.RunnerVersion, s.CreatedAt)
	if err != nil {
		_ = os.RemoveAll(snapDir)
		return s, err
	}
	return s, nil
}

// CreateSnapshotForAnsible creates a combined snapshot before Ansible changes.
func (r *Runtime) CreateSnapshotForAnsible(ctx context.Context, envID, label string) (Snapshot, error) {
	env, err := r.Environment(ctx, envID)
	if err != nil {
		return Snapshot{}, err
	}
	return r.createSnapshot(ctx, env, "ansible", label)
}

func (r *Runtime) Snapshots(ctx context.Context, envID string) ([]Snapshot, error) {
	rows, err := r.DB.DB.QueryContext(ctx, `SELECT id,environment_id,kind,label,path,freeze_json,galaxy_roles_json,galaxy_collections_json,ansible_version,python_version_id,runner_version,created_at
		FROM environment_snapshots WHERE environment_id=? ORDER BY created_at DESC`, envID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Snapshot{}
	for rows.Next() {
		s := Snapshot{}
		var freeze, roles, colls string
		if err := rows.Scan(&s.ID, &s.EnvironmentID, &s.Kind, &s.Label, &s.Path, &freeze, &roles, &colls, &s.AnsibleVersion, &s.PythonVersionID, &s.RunnerVersion, &s.CreatedAt); err != nil {
			return nil, err
		}
		_ = shared.DecodeJSON(freeze, &s.Freeze)
		_ = shared.DecodeJSON(roles, &s.GalaxyRoles)
		_ = shared.DecodeJSON(colls, &s.GalaxyCollections)
		if s.Freeze == nil {
			s.Freeze = []string{}
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (r *Runtime) snapshotByID(ctx context.Context, envID, snapID string) (Snapshot, error) {
	var s Snapshot
	var freeze, roles, colls string
	err := r.DB.DB.QueryRowContext(ctx, `SELECT id,environment_id,kind,label,path,freeze_json,galaxy_roles_json,galaxy_collections_json,ansible_version,python_version_id,runner_version,created_at
		FROM environment_snapshots WHERE id=? AND environment_id=?`, snapID, envID).
		Scan(&s.ID, &s.EnvironmentID, &s.Kind, &s.Label, &s.Path, &freeze, &roles, &colls, &s.AnsibleVersion, &s.PythonVersionID, &s.RunnerVersion, &s.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return s, errors.New("snapshot not found")
	}
	if err != nil {
		return s, err
	}
	_ = shared.DecodeJSON(freeze, &s.Freeze)
	_ = shared.DecodeJSON(roles, &s.GalaxyRoles)
	_ = shared.DecodeJSON(colls, &s.GalaxyCollections)
	return s, nil
}

// RollbackSnapshot restores Python packages and/or Galaxy content.
func (r *Runtime) RollbackSnapshot(ctx context.Context, envID, snapID string) (Environment, error) {
	s, err := r.snapshotByID(ctx, envID, snapID)
	if err != nil {
		return Environment{}, err
	}
	env, err := r.Environment(ctx, envID)
	if err != nil {
		return env, err
	}
	release, err := r.ensureEnvMutable(ctx, envID, true)
	if err != nil {
		return env, err
	}
	defer release()
	snapDir, err := r.ResolveDataRel(s.Path)
	if err != nil {
		return env, err
	}
	runtimeChanged := s.Kind == "ansible" && s.PythonVersionID != "" &&
		(s.PythonVersionID != env.PythonVersionID || s.AnsibleVersion != env.AnsibleVersion || s.RunnerVersion != env.RunnerVersion)
	if runtimeChanged {
		if _, err := r.PythonRow(ctx, s.PythonVersionID); err != nil {
			return env, fmt.Errorf("snapshot requires a Python version that is no longer installed: %w", err)
		}
		packages := packagesFromFreeze(s.Freeze)
		_, err = r.DB.DB.ExecContext(ctx, `UPDATE environments SET python_version_id=?,ansible_version=?,runner_version=?,packages_json=?,status='building',build_error='',updated_at=? WHERE id=?`,
			s.PythonVersionID, s.AnsibleVersion, s.RunnerVersion, shared.MustJSON(packages), shared.Now(), env.ID)
		if err != nil {
			return env, err
		}
		t := r.Tasks.Start("environment.rollback", "Restore runtime snapshot")
		buildCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
		defer cancel()
		buildErr := r.buildEnvironment(buildCtx, env.ID, false, t.ID)
		if buildErr != nil {
			_, _ = r.DB.DB.ExecContext(ctx, `UPDATE environments SET status='error', build_error=?, updated_at=? WHERE id=?`, buildErr.Error(), shared.Now(), env.ID)
			r.Tasks.Finish(t.ID, map[string]any{"environment_id": env.ID}, buildErr)
			return env, buildErr
		}
		r.Tasks.Finish(t.ID, map[string]any{"environment_id": env.ID}, nil)
		env, err = r.Environment(ctx, env.ID)
		if err != nil {
			return env, err
		}
	} else if s.Kind == "python" || s.Kind == "ansible" {
		if err := r.rollbackPython(ctx, env, snapDir, s); err != nil {
			return env, err
		}
	}
	if s.Kind == "galaxy" || s.Kind == "ansible" {
		if err := r.rollbackGalaxy(ctx, env, snapDir); err != nil {
			return env, err
		}
	}
	return r.RefreshEnvironment(ctx, envID)
}

func packagesFromFreeze(freeze []string) []Package {
	out := []Package{}
	for _, line := range freeze {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "-e ") {
			continue
		}
		parts := strings.SplitN(line, "==", 2)
		if len(parts) != 2 {
			continue
		}
		out = append(out, Package{Name: strings.TrimSpace(parts[0]), Version: strings.TrimSpace(parts[1])})
	}
	return out
}

func (r *Runtime) rollbackPython(ctx context.Context, env Environment, snapDir string, s Snapshot) error {
	_, _, venvPython, err := r.envPaths(env)
	if err != nil {
		return err
	}
	wheelhouse := filepath.Join(snapDir, "wheelhouse")
	reqFile := filepath.Join(snapDir, "requirements.txt")
	if _, err := os.Stat(reqFile); err != nil {
		return errors.New("snapshot is missing its frozen requirements")
	}
	if _, err := os.Stat(wheelhouse); err != nil {
		return errors.New("snapshot is missing its offline wheelhouse")
	}
	// Remove packages that did not exist at snapshot time.
	currentOut, err := runCommand(ctx, 2*time.Minute, nil, venvPython, "-m", "pip", "freeze", "--disable-pip-version-check")
	if err != nil {
		return err
	}
	wanted := map[string]bool{}
	for _, line := range s.Freeze {
		wanted[normalizePkg(line)] = true
	}
	var extras []string
	for _, line := range strings.Split(currentOut, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "-") {
			continue
		}
		if !wanted[normalizePkg(line)] {
			extras = append(extras, normalizePkg(line))
		}
	}
	if len(extras) > 0 {
		args := append([]string{"-m", "pip", "uninstall", "-y", "--disable-pip-version-check"}, extras...)
		out, err := runCommand(ctx, 5*time.Minute, nil, venvPython, args...)
		r.appendEnvLog(env.ID, "rollback uninstall extras", out)
		if err != nil {
			return fmt.Errorf("remove packages absent from snapshot: %w: %s", err, lastLines(out, 1000))
		}
	}
	out, err := runCommand(ctx, 20*time.Minute, []string{"PIP_DISABLE_PIP_VERSION_CHECK=1"}, venvPython,
		"-m", "pip", "install", "--no-index", "--find-links", wheelhouse, "--force-reinstall",
		"-r", reqFile, "--disable-pip-version-check")
	r.appendEnvLog(env.ID, "rollback python packages", out)
	if err != nil {
		return fmt.Errorf("offline package rollback failed: %w: %s", err, lastLines(out, 1600))
	}
	return nil
}

func normalizePkg(freezeLine string) string {
	line := strings.TrimSpace(freezeLine)
	if i := strings.IndexAny(line, "=<>!~ [;"); i >= 0 {
		line = line[:i]
	}
	return strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(line, "_", "-"), ".", "-"))
}

func (r *Runtime) rollbackGalaxy(ctx context.Context, env Environment, snapDir string) error {
	archive := filepath.Join(snapDir, "galaxy.tar.gz")
	if _, err := os.Stat(archive); err != nil {
		return errors.New("snapshot is missing its Galaxy archive")
	}
	envDir := filepath.Dir(filepath.Dir(snapDir))
	// snapDir is <env>/snapshots/<id>, so envDir resolves two levels up.
	if filepath.Base(filepath.Dir(snapDir)) != "snapshots" {
		envDir, _ = r.ResolveDataRel(filepath.ToSlash(filepath.Join("environments", env.ID)))
	}
	tmp, err := os.MkdirTemp(filepath.Join(r.Cfg.DataDir, "tmp"), "galaxy-restore-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := extractTarGz(archive, tmp, 2<<30, 200000); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(tmp, "galaxy")); err != nil {
		return errors.New("Galaxy snapshot has an unexpected structure")
	}
	_ = os.RemoveAll(filepath.Join(envDir, "galaxy"))
	if err := os.Rename(filepath.Join(tmp, "galaxy"), filepath.Join(envDir, "galaxy")); err != nil {
		if err := copyTree(filepath.Join(tmp, "galaxy"), filepath.Join(envDir, "galaxy")); err != nil {
			return err
		}
	}
	return nil
}

// archiveDirectory writes a gzip tar archive rooted at the directory content.
func archiveDirectory(src, dst string) error {
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	_ = f.Chmod(0o600)
	gz := gzip.NewWriter(f)
	defer gz.Close()
	tw := tar.NewWriter(gz)
	defer tw.Close()
	root, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	return filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == "." {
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
		hdr.Name = filepath.ToSlash(filepath.Join("galaxy", rel))
		if info.IsDir() {
			hdr.Name += "/"
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			in, err := os.Open(path)
			if err != nil {
				return err
			}
			defer in.Close()
			if _, err := io.Copy(tw, in); err != nil {
				return err
			}
		}
		return nil
	})
}
