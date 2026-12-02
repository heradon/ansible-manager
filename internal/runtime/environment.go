package runtime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"ansible-manager/internal/shared"
	"ansible-manager/internal/tasks"
)

type Package struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type GalaxyRole struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}
type GalaxyCollection struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type Environment struct {
	ID                string             `json:"id"`
	Name              string             `json:"name"`
	Description       string             `json:"description"`
	PythonVersionID   string             `json:"python_version_id"`
	PythonVersion     string             `json:"python_version"`
	PythonSeries      string             `json:"python_series"`
	AnsibleVersion    string             `json:"ansible_version"`
	RunnerVersion     string             `json:"runner_version"`
	Status            string             `json:"status"`
	VenvPath          string             `json:"venv_path"`
	Packages          []Package          `json:"packages"`
	GalaxyRoles       []GalaxyRole       `json:"galaxy_roles"`
	GalaxyCollections []GalaxyCollection `json:"galaxy_collections"`
	BuildError        string             `json:"build_error,omitempty"`
	ValidatedAt       string             `json:"validated_at,omitempty"`
	CreatedAt         string             `json:"created_at"`
	UpdatedAt         string             `json:"updated_at"`
}

type EnvironmentInput struct {
	Name            string `json:"name"`
	Description     string `json:"description"`
	PythonVersionID string `json:"python_version_id"`
	AnsibleVersion  string `json:"ansible_version"`
	RunnerVersion   string `json:"runner_version"`
}

var nameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9 ._-]{0,99}$`)

func validateDisplayName(name string) error {
	if !nameRe.MatchString(strings.TrimSpace(name)) {
		return errors.New("name must be 1-100 characters and contain only letters, digits, spaces, dots, underscores or dashes")
	}
	return nil
}

func envScan(row interface{ Scan(...any) error }) (Environment, error) {
	var e Environment
	var pkgs, roles, colls string
	err := row.Scan(&e.ID, &e.Name, &e.Description, &e.PythonVersionID, &e.PythonVersion, &e.PythonSeries,
		&e.AnsibleVersion, &e.RunnerVersion, &e.Status, &e.VenvPath, &pkgs, &roles, &colls,
		&e.BuildError, &e.ValidatedAt, &e.CreatedAt, &e.UpdatedAt)
	if err != nil {
		return e, err
	}
	e.Packages = []Package{}
	e.GalaxyRoles = []GalaxyRole{}
	e.GalaxyCollections = []GalaxyCollection{}
	_ = shared.DecodeJSON(pkgs, &e.Packages)
	_ = shared.DecodeJSON(roles, &e.GalaxyRoles)
	_ = shared.DecodeJSON(colls, &e.GalaxyCollections)
	return e, nil
}

const envSelect = `SELECT e.id,e.name,e.description,e.python_version_id,p.version,p.series,
	e.ansible_version,e.runner_version,e.status,e.venv_path,e.packages_json,e.galaxy_roles_json,
	e.galaxy_collections_json,e.build_error,COALESCE(e.validated_at,''),e.created_at,e.updated_at
	FROM environments e JOIN python_versions p ON p.id=e.python_version_id`

func (r *Runtime) Environments(ctx context.Context) ([]Environment, error) {
	rows, err := r.DB.DB.QueryContext(ctx, envSelect+` ORDER BY e.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Environment{}
	for rows.Next() {
		e, err := envScan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (r *Runtime) Environment(ctx context.Context, id string) (Environment, error) {
	row := r.DB.DB.QueryRowContext(ctx, envSelect+` WHERE e.id=?`, id)
	e, err := envScan(row)
	if errors.Is(err, sql.ErrNoRows) {
		return e, errors.New("environment not found")
	}
	return e, err
}

func (r *Runtime) activeJobsForEnv(ctx context.Context, id string) (int, error) {
	var n int
	err := r.DB.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM jobs WHERE environment_id=? AND status IN ('queued','starting','running')`, id).Scan(&n)
	return n, err
}

// CreateEnvironment validates the definition, creates the row and starts an
// asynchronous build task.
func (r *Runtime) CreateEnvironment(ctx context.Context, in EnvironmentInput) (*tasks.Task, string, error) {
	in.Name = strings.TrimSpace(in.Name)
	if err := validateDisplayName(in.Name); err != nil {
		return nil, "", err
	}
	if strings.TrimSpace(in.AnsibleVersion) == "" {
		return nil, "", errors.New("ansible version is required")
	}
	pv, err := r.PythonRow(ctx, in.PythonVersionID)
	if err != nil {
		return nil, "", err
	}
	if pv.Status != "installed" && pv.Status != "partial" {
		return nil, "", fmt.Errorf("Python %s is not installed successfully", pv.Version)
	}
	requires, err := r.AnsibleRequiresPython(ctx, in.AnsibleVersion)
	if err != nil {
		return nil, "", err
	}
	if requires != "" && !pythonSatisfies(pv.Version, requires) {
		return nil, "", fmt.Errorf("ansible-core %s requires Python %s, selected Python is %s", in.AnsibleVersion, requires, pv.Version)
	}
	var n int
	_ = r.DB.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM environments WHERE name=? COLLATE NOCASE`, in.Name).Scan(&n)
	if n > 0 {
		return nil, "", errors.New("an environment with this name already exists")
	}
	id := shared.NewID()
	venvRel := filepath.ToSlash(filepath.Join("environments", id, "venv"))
	now := shared.Now()
	_, err = r.DB.DB.ExecContext(ctx, `INSERT INTO environments(id,name,description,python_version_id,ansible_version,runner_version,status,venv_path,created_at,updated_at)
		VALUES(?,?,?,?,?,?,'creating',?,?,?)`, id, in.Name, in.Description, pv.ID, in.AnsibleVersion, in.RunnerVersion, venvRel, now, now)
	if err != nil {
		return nil, "", err
	}
	t := r.Tasks.Start("environment.create", "Create environment "+in.Name)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		err := r.buildEnvironment(ctx, id, true, t.ID)
		if err != nil {
			_, _ = r.DB.DB.Exec(`UPDATE environments SET status='error', build_error=?, updated_at=? WHERE id=?`, err.Error(), shared.Now(), id)
			r.Tasks.Finish(t.ID, map[string]any{"environment_id": id}, err)
			return
		}
		r.Tasks.Finish(t.ID, map[string]any{"environment_id": id}, nil)
	}()
	return t, id, nil
}

// UpdateEnvironment updates metadata and optionally rebuilds when the Python
// or Ansible version changes.
func (r *Runtime) UpdateEnvironment(ctx context.Context, id string, in EnvironmentInput) (*tasks.Task, error) {
	old, err := r.Environment(ctx, id)
	if err != nil {
		return nil, err
	}
	active, err := r.activeJobsForEnv(ctx, id)
	if err != nil {
		return nil, err
	}
	if active > 0 {
		return nil, fmt.Errorf("environment has %d active job(s); wait for them to finish", active)
	}
	if in.Name == "" {
		in.Name = old.Name
	}
	if err := validateDisplayName(in.Name); err != nil {
		return nil, err
	}
	var dup int
	_ = r.DB.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM environments WHERE name=? COLLATE NOCASE AND id<>?`, in.Name, id).Scan(&dup)
	if dup > 0 {
		return nil, errors.New("an environment with this name already exists")
	}
	if in.PythonVersionID == "" {
		in.PythonVersionID = old.PythonVersionID
	}
	if in.AnsibleVersion == "" {
		in.AnsibleVersion = old.AnsibleVersion
	}
	if in.RunnerVersion == "" {
		in.RunnerVersion = old.RunnerVersion
	}
	rebuild := in.PythonVersionID != old.PythonVersionID || in.AnsibleVersion != old.AnsibleVersion || in.RunnerVersion != old.RunnerVersion
	if rebuild {
		pv, err := r.PythonRow(ctx, in.PythonVersionID)
		if err != nil {
			return nil, err
		}
		requires, err := r.AnsibleRequiresPython(ctx, in.AnsibleVersion)
		if err != nil {
			return nil, err
		}
		if requires != "" && !pythonSatisfies(pv.Version, requires) {
			return nil, fmt.Errorf("ansible-core %s requires Python %s, selected Python is %s", in.AnsibleVersion, requires, pv.Version)
		}
	}
	release := r.LockEnvironment(id)
	if rebuild && old.Status == "ready" {
		// Preserve the previous runtime and dependency state before changing
		// Python or Ansible. Snapshot creation is intentionally synchronous so
		// the update is not applied if a rollback point cannot be secured.
		if _, err := r.createSnapshot(ctx, old, "ansible", "before runtime update"); err != nil {
			release()
			return nil, fmt.Errorf("could not create rollback snapshot: %w", err)
		}
	}
	_, err = r.DB.DB.ExecContext(ctx, `UPDATE environments SET name=?,description=?,python_version_id=?,ansible_version=?,runner_version=?,updated_at=? WHERE id=?`,
		in.Name, in.Description, in.PythonVersionID, in.AnsibleVersion, in.RunnerVersion, shared.Now(), id)
	if err != nil {
		release()
		return nil, err
	}
	if !rebuild {
		release()
		return nil, nil
	}
	t := r.Tasks.Start("environment.rebuild", "Rebuild environment "+in.Name)
	go func() {
		defer release()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		_, _ = r.DB.DB.Exec(`UPDATE environments SET status='building', build_error='' WHERE id=?`, id)
		err := r.buildEnvironment(ctx, id, false, t.ID)
		if err != nil {
			_, _ = r.DB.DB.Exec(`UPDATE environments SET status='error', build_error=?, updated_at=? WHERE id=?`, err.Error(), shared.Now(), id)
			r.Tasks.Finish(t.ID, map[string]any{"environment_id": id}, err)
			return
		}
		r.Tasks.Finish(t.ID, map[string]any{"environment_id": id}, nil)
	}()
	return t, nil
}

// RebuildEnvironment recreates the venv from its stored definition.
func (r *Runtime) RebuildEnvironment(ctx context.Context, id string) (*tasks.Task, error) {
	env, err := r.Environment(ctx, id)
	if err != nil {
		return nil, err
	}
	active, err := r.activeJobsForEnv(ctx, id)
	if err != nil {
		return nil, err
	}
	if active > 0 {
		return nil, fmt.Errorf("environment has %d active job(s); wait for them to finish", active)
	}
	release := r.LockEnvironment(id)
	t := r.Tasks.Start("environment.rebuild", "Rebuild environment "+env.Name)
	go func() {
		defer release()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		_, _ = r.DB.DB.Exec(`UPDATE environments SET status='building', build_error='' WHERE id=?`, id)
		err := r.buildEnvironment(ctx, id, false, t.ID)
		if err != nil {
			_, _ = r.DB.DB.Exec(`UPDATE environments SET status='error', build_error=?, updated_at=? WHERE id=?`, err.Error(), shared.Now(), id)
			r.Tasks.Finish(t.ID, map[string]any{"environment_id": id}, err)
			return
		}
		r.Tasks.Finish(t.ID, map[string]any{"environment_id": id}, nil)
	}()
	return t, nil
}

func (r *Runtime) buildEnvironment(ctx context.Context, id string, fresh bool, taskID string) error {
	env, err := r.Environment(ctx, id)
	if err != nil {
		return err
	}
	pv, err := r.PythonRow(ctx, env.PythonVersionID)
	if err != nil {
		return err
	}
	pyPath, err := r.ResolveDataRel(pv.Path)
	if err != nil {
		return err
	}
	python := filepath.Join(pyPath, "bin", "python3")
	if _, err := os.Stat(python); err != nil {
		return fmt.Errorf("Python interpreter is missing at %s", python)
	}
	envDir, err := r.ResolveDataRel(filepath.ToSlash(filepath.Join("environments", id)))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(envDir, 0o750); err != nil {
		return err
	}
	var savedPackages []Package
	if !fresh {
		savedPackages = env.Packages
	}
	venvPath := filepath.Join(envDir, "venv")
	newPath := filepath.Join(envDir, "venv.new")
	oldPath := filepath.Join(envDir, "venv.old")
	buildPath := newPath
	if fresh {
		// Fresh environments are created directly at their final path so the
		// console-script shebangs are correct from the start. A new venv
		// built at a temporary path would embed "venv.new" in every shebang.
		buildPath = venvPath
		_ = os.RemoveAll(venvPath)
	}
	_ = os.RemoveAll(newPath)
	_ = os.RemoveAll(oldPath)
	r.Tasks.Update(taskID, "Creating isolated Python virtual environment", 10)
	logPath := filepath.Join(r.Cfg.DataDir, "logs", "environment-"+id+".log")
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	fmt.Fprintf(logf, "\n=== build %s python %s ansible %s ===\n", shared.Now(), pv.Version, env.AnsibleVersion)
	out, err := runCommand(ctx, 5*time.Minute, nil, python, "-m", "venv", buildPath)
	fmt.Fprint(logf, out)
	if err != nil {
		return fmt.Errorf("create venv: %w: %s", err, lastLines(out, 800))
	}
	venvPython := filepath.Join(buildPath, "bin", "python")
	baseEnv := []string{"PIP_DISABLE_PIP_VERSION_CHECK=1", "PIP_NO_INPUT=1", "PYTHONUNBUFFERED=1"}
	specs := []string{"ansible-core==" + env.AnsibleVersion}
	if env.RunnerVersion != "" {
		specs = append(specs, "ansible-runner=="+env.RunnerVersion)
	} else {
		specs = append(specs, "ansible-runner")
	}
	r.Tasks.Update(taskID, "Installing Ansible Core and Ansible Runner", 25)
	args := append([]string{"install", "--no-input", "--disable-pip-version-check"}, specs...)
	out, err = runCommand(ctx, 20*time.Minute, baseEnv, venvPython, append([]string{"-m", "pip"}, args...)...)
	fmt.Fprint(logf, out)
	if err != nil {
		return fmt.Errorf("install ansible packages: %w: %s", err, lastLines(out, 1600))
	}
	if len(savedPackages) > 0 && !fresh {
		var extra []string
		for _, p := range savedPackages {
			switch strings.ToLower(p.Name) {
			case "ansible", "ansible-core", "ansible-runner", "pip", "setuptools", "wheel":
				continue
			}
			extra = append(extra, p.Name+"=="+p.Version)
		}
		if len(extra) > 0 {
			r.Tasks.Update(taskID, "Restoring additional Python packages", 55)
			cmdArgs := append([]string{"-m", "pip", "install", "--no-input", "--disable-pip-version-check"}, extra...)
			out, err = runCommand(ctx, 15*time.Minute, baseEnv, venvPython, cmdArgs...)
			fmt.Fprint(logf, out)
			if err != nil {
				return fmt.Errorf("restore Python packages: %w: %s", err, lastLines(out, 1600))
			}
		}
	}
	r.Tasks.Update(taskID, "Validating environment", 72)
	out, err = runCommand(ctx, 2*time.Minute, nil, filepath.Join(buildPath, "bin", "ansible"), "--version")
	fmt.Fprint(logf, out)
	if err != nil {
		return fmt.Errorf("ansible validation failed: %w: %s", err, lastLines(out, 800))
	}
	out, err = runCommand(ctx, time.Minute, nil, venvPython, "-c", "import ansible_runner, json; print(json.dumps({'ok': True}))")
	if err != nil {
		return fmt.Errorf("ansible-runner validation failed: %w: %s", err, strings.TrimSpace(out))
	}
	if err := os.MkdirAll(filepath.Join(envDir, "galaxy", "collections"), 0o750); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(envDir, "galaxy", "roles"), 0o750); err != nil {
		return err
	}
	if !fresh {
		// Replace the venv only after successful validation, then repair the
		// absolute paths embedded in console scripts and activation files.
		if _, err := os.Stat(venvPath); err == nil {
			if err := os.Rename(venvPath, oldPath); err != nil {
				return err
			}
		}
		if err := os.Rename(newPath, venvPath); err != nil {
			_ = os.Rename(oldPath, venvPath)
			return err
		}
		_ = os.RemoveAll(oldPath)
		if err := rewriteVenvPaths(venvPath, newPath, venvPath); err != nil {
			return fmt.Errorf("repair venv paths: %w", err)
		}
		venvPython = filepath.Join(venvPath, "bin", "python")
		if out, err := runCommand(ctx, 2*time.Minute, nil, filepath.Join(venvPath, "bin", "ansible"), "--version"); err != nil {
			return fmt.Errorf("rebuilt venv validation failed: %w: %s", err, lastLines(out, 800))
		}
	}
	packages, _ := r.readPackages(ctx, venvPython)
	runnerVersion := ""
	for _, p := range packages {
		if strings.EqualFold(p.Name, "ansible-runner") {
			runnerVersion = p.Version
		}
	}
	pkgsJSON := shared.MustJSON(packages)
	roles, collections := r.readGalaxy(envDir)
	if !fresh && len(env.GalaxyRoles) > 0 && len(roles) == 0 {
		roles = env.GalaxyRoles
	}
	if !fresh && len(env.GalaxyCollections) > 0 && len(collections) == 0 {
		collections = env.GalaxyCollections
	}
	_, err = r.DB.DB.ExecContext(ctx, `UPDATE environments SET status='ready', venv_path=?, packages_json=?, galaxy_roles_json=?,
		galaxy_collections_json=?, runner_version=?, build_error='', validated_at=?, updated_at=? WHERE id=?`,
		filepath.ToSlash(filepath.Join("environments", id, "venv")), pkgsJSON, shared.MustJSON(roles), shared.MustJSON(collections),
		runnerVersion, shared.Now(), shared.Now(), id)
	if err != nil {
		return err
	}
	if err := r.writeEnvironmentDefinition(ctx, id); err != nil {
		r.Log.Warn("could not write environment definition", "environment", id, "error", err)
	}
	r.Tasks.Update(taskID, "Environment validated and ready", 100)
	r.Log.Info("environment built", "environment", env.Name, "ansible", env.AnsibleVersion)
	return nil
}

func lastLines(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

func (r *Runtime) readPackages(ctx context.Context, venvPython string) ([]Package, error) {
	out, err := runCommand(ctx, 2*time.Minute, []string{"PIP_DISABLE_PIP_VERSION_CHECK=1"}, venvPython, "-m", "pip", "list", "--format=json", "--disable-pip-version-check")
	if err != nil {
		return nil, fmt.Errorf("pip list: %w: %s", err, lastLines(out, 500))
	}
	var raw []struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return nil, fmt.Errorf("parse pip list: %w", err)
	}
	pkgs := make([]Package, 0, len(raw))
	for _, p := range raw {
		pkgs = append(pkgs, Package{Name: p.Name, Version: p.Version})
	}
	sort.Slice(pkgs, func(i, j int) bool { return strings.ToLower(pkgs[i].Name) < strings.ToLower(pkgs[j].Name) })
	return pkgs, nil
}

// RefreshEnvironment re-reads package and Galaxy state.
func (r *Runtime) RefreshEnvironment(ctx context.Context, id string) (Environment, error) {
	env, err := r.Environment(ctx, id)
	if err != nil {
		return env, err
	}
	venv, err := r.ResolveDataRel(env.VenvPath)
	if err != nil {
		return env, err
	}
	vePython := filepath.Join(venv, "bin", "python")
	envDir := filepath.Dir(venv)
	packages, err := r.readPackages(ctx, vePython)
	if err != nil {
		return env, err
	}
	roles, collections := r.readGalaxy(envDir)
	_, err = r.DB.DB.ExecContext(ctx, `UPDATE environments SET packages_json=?,galaxy_roles_json=?,galaxy_collections_json=? WHERE id=?`,
		shared.MustJSON(packages), shared.MustJSON(roles), shared.MustJSON(collections), id)
	if err != nil {
		return env, err
	}
	return r.Environment(ctx, id)
}

func (r *Runtime) writeEnvironmentDefinition(ctx context.Context, id string) error {
	env, err := r.Environment(ctx, id)
	if err != nil {
		return err
	}
	def := map[string]any{
		"id": env.ID, "name": env.Name, "description": env.Description,
		"python_version_id": env.PythonVersionID, "python_version": env.PythonVersion,
		"ansible_version": env.AnsibleVersion, "runner_version": env.RunnerVersion,
		"packages": env.Packages, "galaxy_roles": env.GalaxyRoles,
		"galaxy_collections": env.GalaxyCollections, "written_at": shared.Now(),
	}
	envDir, _ := r.ResolveDataRel(filepath.ToSlash(filepath.Join("environments", id)))
	return shared.WriteFileAtomic(filepath.Join(envDir, "environment.json"), []byte(shared.MustJSON(def)), 0o600)
}

// ValidateEnvironment executes version checks in the venv.
func (r *Runtime) ValidateEnvironment(ctx context.Context, id string) (map[string]string, error) {
	env, err := r.Environment(ctx, id)
	if err != nil {
		return nil, err
	}
	venv, err := r.ResolveDataRel(env.VenvPath)
	if err != nil {
		return nil, err
	}
	python := filepath.Join(venv, "bin", "python")
	ansible := filepath.Join(venv, "bin", "ansible")
	pyOut, err := runCommand(ctx, time.Minute, nil, python, "--version")
	if err != nil {
		return nil, fmt.Errorf("venv Python invalid (a path change after migration requires a rebuild): %w: %s", err, strings.TrimSpace(pyOut))
	}
	ansOut, err := runCommand(ctx, time.Minute, nil, ansible, "--version")
	if err != nil {
		return nil, fmt.Errorf("ansible executable invalid: %w: %s", err, strings.TrimSpace(ansOut))
	}
	runnerOut, err := runCommand(ctx, time.Minute, nil, python, "-c", "import ansible_runner; print(ansible_runner.__version__)")
	if err != nil {
		return nil, fmt.Errorf("ansible-runner import failed: %w: %s", err, strings.TrimSpace(runnerOut))
	}
	_, _ = r.DB.DB.ExecContext(ctx, `UPDATE environments SET status='ready', validated_at=?, build_error='' WHERE id=?`, shared.Now(), id)
	return map[string]string{
		"python":         strings.TrimSpace(pyOut),
		"ansible":        firstLine(ansOut),
		"ansible_runner": strings.TrimSpace(runnerOut),
	}, nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

// DeleteEnvironment removes an unused environment.
func (r *Runtime) DeleteEnvironment(ctx context.Context, id string) error {
	env, err := r.Environment(ctx, id)
	if err != nil {
		return err
	}
	release := r.LockEnvironment(id)
	defer release()
	active, err := r.activeJobsForEnv(ctx, id)
	if err != nil {
		return err
	}
	if active > 0 {
		return fmt.Errorf("environment has %d active job(s) and cannot be deleted", active)
	}
	envDir, err := r.ResolveDataRel(filepath.ToSlash(filepath.Join("environments", id)))
	if err != nil {
		return err
	}
	if err := os.RemoveAll(envDir); err != nil {
		return err
	}
	_, err = r.DB.DB.ExecContext(ctx, `DELETE FROM environments WHERE id=?`, id)
	_ = env
	return err
}

// Python requirement helpers -------------------------------------------------

type pypiResponse struct {
	Info struct {
		Version string `json:"version"`
	} `json:"info"`
	Releases map[string][]struct {
		RequiresPython string `json:"requires_python"`
		Yanked         bool   `json:"yanked"`
	} `json:"releases"`
}

type AnsibleRelease struct {
	Version        string `json:"version"`
	RequiresPython string `json:"requires_python"`
	Installed      bool   `json:"installed,omitempty"`
}

func (r *Runtime) pypi(ctx context.Context, pkg string) (*pypiResponse, error) {
	req, err := httpNewRequest(ctx, "https://pypi.org/pypi/"+pkg+"/json")
	if err != nil {
		return nil, err
	}
	resp, err := (&httpClientShort).Do(req)
	if err != nil {
		return nil, fmt.Errorf("query PyPI for %s: %w", pkg, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("PyPI returned HTTP %d for %s", resp.StatusCode, pkg)
	}
	var out pypiResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return &out, nil
}

// AvailableAnsible lists stable ansible-core releases.
func (r *Runtime) AvailableAnsible(ctx context.Context) ([]AnsibleRelease, error) {
	data, err := r.pypi(ctx, "ansible-core")
	if err != nil {
		return nil, err
	}
	out := []AnsibleRelease{}
	for version, files := range data.Releases {
		if !validPyVersion(version) || len(files) == 0 {
			continue
		}
		requires := ""
		for _, f := range files {
			if f.RequiresPython != "" {
				requires = f.RequiresPython
			}
			if f.Yanked {
				requires = ""
				break
			}
		}
		if requires == "" && files[0].Yanked {
			continue
		}
		out = append(out, AnsibleRelease{Version: version, RequiresPython: requires})
	}
	sort.Slice(out, func(i, j int) bool { return semverGreater(out[i].Version, out[j].Version) })
	if len(out) > 120 {
		out = out[:120]
	}
	return out, nil
}

func validPyVersion(v string) bool {
	if strings.ContainsAny(v, "-+aAbBrc") {
		return false
	}
	parts := strings.Split(v, ".")
	if len(parts) < 2 {
		return false
	}
	for _, p := range parts {
		if _, err := strconv.Atoi(p); err != nil {
			return false
		}
	}
	return true
}

func semverGreater(a, b string) bool { return versionGreater(a, b) }

// AnsibleRequiresPython returns the requires-python constraint for a version.
func (r *Runtime) AnsibleRequiresPython(ctx context.Context, version string) (string, error) {
	data, err := r.pypi(ctx, "ansible-core")
	if err != nil {
		return "", err
	}
	if files, ok := data.Releases[version]; ok {
		for _, f := range files {
			if f.RequiresPython != "" {
				return f.RequiresPython, nil
			}
		}
		return "", nil
	}
	return "", fmt.Errorf("ansible-core %s was not found on PyPI", version)
}

// PythonSatisfies evaluates common Requires-Python specifiers.
func PythonSatisfies(pyVersion, spec string) bool { return pythonSatisfies(pyVersion, spec) }

// pythonSatisfies evaluates common Requires-Python specifiers.
func pythonSatisfies(pyVersion, spec string) bool {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return true
	}
	py := parseVer(pyVersion)
	for _, raw := range strings.Split(spec, ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		op := ""
		for _, candidate := range []string{">=", "<=", "!=", "~=", ">", "<", "==", "==="} {
			if strings.HasPrefix(raw, candidate) {
				op = candidate
				raw = strings.TrimSpace(strings.TrimPrefix(raw, candidate))
				break
			}
		}
		if op == "" {
			continue
		}
		if strings.Contains(raw, "*") {
			if op == "==" || op == "!=" {
				prefix := strings.TrimSuffix(raw, ".*")
				match := versionPrefix(py, prefix)
				if op == "==" && !match || op == "!=" && match {
					return false
				}
			}
			continue
		}
		want := parseVer(raw)
		cmp := compareVer(py, want)
		ok := false
		switch op {
		case ">=":
			ok = cmp >= 0
		case "<=":
			ok = cmp <= 0
		case ">":
			ok = cmp > 0
		case "<":
			ok = cmp < 0
		case "==", "===":
			ok = cmp == 0
		case "!=":
			ok = cmp != 0
		case "~=":
			ok = cmp >= 0 && py[0] == want[0]
		}
		if !ok {
			return false
		}
	}
	return true
}

func parseVer(v string) [3]int {
	var out [3]int
	parts := strings.Split(strings.SplitN(v, "+", 2)[0], ".")
	for i := 0; i < 3 && i < len(parts); i++ {
		out[i], _ = strconv.Atoi(parts[i])
	}
	return out
}

func compareVer(a, b [3]int) int {
	for i := 0; i < 3; i++ {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	return 0
}

func versionPrefix(v [3]int, prefix string) bool {
	parts := strings.Split(prefix, ".")
	for i, p := range parts {
		if i >= 3 {
			break
		}
		n, _ := strconv.Atoi(p)
		if v[i] != n {
			return false
		}
	}
	return true
}
