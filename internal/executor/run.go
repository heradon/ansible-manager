package executor

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"ansible-manager/internal/inventory"
	"ansible-manager/internal/shared"
)

type invSnapshot struct {
	Version int    `json:"version"`
	Content string `json:"content"`
	Name    string `json:"name"`
	Format  string `json:"format"`
}

type runnerConfig struct {
	PrivateDataDir string `json:"private_data_dir"`
	ProjectDir     string `json:"project_dir"`
	Playbook       string `json:"playbook"`
	Inventory      string `json:"inventory"`
	ExtraVars      string `json:"extravars"`
	Limit          string `json:"limit"`
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

func stripANSI(s string) string {
	return ansiRe.ReplaceAllString(s, "")
}

func (e *Executor) execute(ctx context.Context, jobID string, h *runHandle) {
	job, err := e.LoadJob(ctx, jobID)
	if err != nil {
		e.Log.Error("load job failed", "job", jobID, "error", err)
		return
	}
	started := shared.Now()
	_, _ = e.DB.DB.Exec(`UPDATE jobs SET status='running', started_at=?, error='' WHERE id=?`, started, jobID)
	job.Status = "running"
	job.StartedAt = started

	finish := func(status, errMsg string, exitCode *int, recap, hosts string) {
		finished := shared.Now()
		if status == "" {
			status = "failed"
		}
		// Failures during application shutdown or explicit cancellation are
		// reported as interrupted/canceled, including failures in credential
		// or workspace preparation before the playbook process exists.
		if status == "failed" {
			if e.isClosing() {
				status = "interrupted"
				if errMsg == "" {
					errMsg = "Application stopped during execution"
				}
			} else {
				var requested int
				_ = e.DB.DB.QueryRow(`SELECT cancel_requested FROM jobs WHERE id=?`, jobID).Scan(&requested)
				if requested == 1 {
					status = "canceled"
					if errMsg == "" {
						errMsg = "Job canceled by user"
					}
				}
			}
		}
		_, _ = e.DB.DB.Exec(`UPDATE jobs SET status=?, finished_at=?, exit_code=?, error=?, recap_json=?, hosts_json=?,
			cancel_requested=0 WHERE id=?`, status, finished, exitCode, truncate(errMsg, 4000), recap, hosts, jobID)
		kind := "job." + status
		if status == "successful" {
			kind = "job.success"
		}
		e.notify(context.Background(), kind, jobID)
		e.Log.Info("job finished", "job", jobID, "status", status, "exit_code", exitCode)
		if e.OnJobFinished != nil {
			go e.OnJobFinished(jobID)
		}
	}
	// Cleanup any previous partial execution data for this new job.
	execDir := filepath.Join(e.Cfg.DataDir, "executions", jobID)
	_ = os.MkdirAll(execDir, 0o700)
	_ = os.Chmod(execDir, 0o700)
	logPath := filepath.Join(execDir, "stdout.log")
	sink, err := newEventSink(e, jobID, logPath, filepath.Join(execDir, "events.jsonl"), job.LastEventSeq, e.Vault.Global().Clone())
	if err != nil {
		finish("failed", "cannot open execution log: "+err.Error(), nil, "{}", "[]")
		return
	}
	defer sink.Close()
	sink.Add(map[string]any{"event": "ansible-manager.start", "stdout": "Job started by ansible-manager at " + started})
	// If the dispatcher claimed the job and the application was asked to stop
	// immediately afterwards, do not start a playbook.
	if e.isClosing() {
		sink.Add(map[string]any{"event": "ansible-manager.interrupted", "stdout": "Application shutdown before playbook start"})
		finish("interrupted", "Application stopped before the job started", nil, "{}", "[]")
		return
	}
	var cancelRequested bool
	_ = e.DB.DB.QueryRow(`SELECT cancel_requested FROM jobs WHERE id=?`, jobID).Scan(&cancelRequested)
	if cancelRequested {
		sink.Add(map[string]any{"event": "ansible-manager.canceled", "stdout": "Cancellation requested before playbook start"})
		finish("canceled", "Canceled before playbook start", nil, "{}", "[]")
		return
	}
	if job.EnvironmentID == "" || job.ProjectID == "" || job.InventoryID == "" {
		sink.Add(map[string]any{"event": "ansible-manager.error", "stdout": "Job is missing project, inventory or environment"})
		finish("failed", "Job is missing project, inventory or environment", nil, "{}", "[]")
		return
	}
	releaseEnv := e.Runtime.LockEnvironmentRead(job.EnvironmentID)
	defer releaseEnv()
	env, err := e.Runtime.Environment(ctx, job.EnvironmentID)
	if err != nil {
		sink.Add(rawError("Environment is unavailable: " + err.Error()))
		finish("failed", "environment unavailable: "+err.Error(), nil, "{}", "[]")
		return
	}
	if env.Status != "ready" {
		msg := "execution environment is not ready (status " + env.Status + ")"
		sink.Add(rawError(msg))
		finish("failed", msg, nil, "{}", "[]")
		return
	}
	venv, err := e.Runtime.ResolveDataRel(env.VenvPath)
	if err != nil {
		finish("failed", err.Error(), nil, "{}", "[]")
		return
	}
	venvPython := filepath.Join(venv, "bin", "python")
	if _, err := os.Stat(venvPython); err != nil {
		sink.Add(rawError("Environment Python is missing. Rebuild the environment after a migration or restore."))
		finish("failed", "environment Python is missing; rebuild required", nil, "{}", "[]")
		return
	}
	projectDir, err := e.Runtime.ResolveDataRel(filepath.ToSlash(filepath.Join("projects", job.ProjectID)))
	if err != nil {
		finish("failed", err.Error(), nil, "{}", "[]")
		return
	}
	tmpDir, err := os.MkdirTemp(filepath.Join(e.Cfg.DataDir, "tmp"), "run-"+job.ID+"-*")
	if err != nil {
		finish("failed", "create temp dir: "+err.Error(), nil, "{}", "[]")
		return
	}
	defer os.RemoveAll(tmpDir)
	_ = os.Chmod(tmpDir, 0o700)
	projectSnapshot := filepath.Join(tmpDir, "project")
	commit := job.ProjectCommit
	if commit == "" {
		commit, err = e.Git.Head(ctx, projectDir)
		if err != nil || commit == "" {
			finish("failed", "project has no committed version", nil, "{}", "[]")
			return
		}
		_, _ = e.DB.DB.Exec(`UPDATE jobs SET project_commit=? WHERE id=?`, commit, jobID)
		job.ProjectCommit = commit
	}
	if err := e.Git.ArchiveToDir(ctx, projectDir, commit, projectSnapshot); err != nil {
		sink.Add(rawError("Cannot create project snapshot: " + err.Error()))
		finish("failed", "project snapshot failed: "+err.Error(), nil, "{}", "[]")
		return
	}
	entry := strings.TrimPrefix(filepath.ToSlash(job.PlaybookEntrypoint), "/")
	playbookPath, err := shared.SafeJoin(projectSnapshot, entry)
	if err != nil || !strings.HasSuffix(strings.ToLower(playbookPath), ".yml") && !strings.HasSuffix(strings.ToLower(playbookPath), ".yaml") {
		sink.Add(rawError("Invalid playbook entrypoint"))
		finish("failed", "invalid playbook entrypoint", nil, "{}", "[]")
		return
	}
	if _, err := os.Stat(playbookPath); err != nil {
		sink.Add(rawError("Playbook entrypoint not found: " + job.PlaybookEntrypoint))
		finish("failed", "playbook entrypoint not found: "+job.PlaybookEntrypoint, nil, "{}", "[]")
		return
	}
	var snap invSnapshot
	if err := json.Unmarshal([]byte(job.InventorySnapshot), &snap); err != nil || snap.Content == "" {
		// Backwards-compatible fallback: the column may contain raw YAML.
		snap.Content = job.InventorySnapshot
		snap.Version = job.InventoryVersion
	}
	invDoc, err := inventory.ParseYAML([]byte(snap.Content))
	if err != nil {
		sink.Add(rawError("Inventory snapshot is invalid: " + err.Error()))
		finish("failed", "inventory snapshot invalid: "+err.Error(), nil, "{}", "[]")
		return
	}
	invDir := filepath.Join(tmpDir, "inventory")
	if err := os.MkdirAll(invDir, 0o700); err != nil {
		finish("failed", err.Error(), nil, "{}", "[]")
		return
	}
	credResult, err := e.resolveCredentials(ctx, job, invDoc, tmpDir)
	if err != nil {
		sink.Add(rawError("Credential preparation failed: " + err.Error()))
		finish("failed", "credential preparation failed: "+err.Error(), nil, "{}", "[]")
		return
	}
	defer credResult.cleanup()
	red := credResult.redactor
	sink.SetRedactor(red)
	invPath := filepath.Join(invDir, "hosts.yml")
	invYAML, err := invDoc.MarshalYAML()
	if err != nil {
		finish("failed", "serialize inventory: "+err.Error(), nil, "{}", "[]")
		return
	}
	if err := os.WriteFile(invPath, invYAML, 0o600); err != nil {
		finish("failed", err.Error(), nil, "{}", "[]")
		return
	}
	var extra map[string]any
	if err := json.Unmarshal([]byte(defaultJSON(job.ExtraVarsJSON, "{}")), &extra); err != nil {
		finish("failed", "invalid extra variables: "+err.Error(), nil, "{}", "[]")
		return
	}
	if extra == nil {
		extra = map[string]any{}
	}
	for k, v := range credResult.extraVars {
		extra[k] = v
	}
	extraPath := filepath.Join(invDir, "extra-vars.json")
	extraBytes, _ := json.Marshal(extra)
	if err := os.WriteFile(extraPath, extraBytes, 0o600); err != nil {
		finish("failed", err.Error(), nil, "{}", "[]")
		return
	}
	var targets []string
	_ = json.Unmarshal([]byte(job.TargetsJSON), &targets)
	if len(targets) == 0 {
		finish("failed", "no target hosts selected", nil, "{}", "[]")
		return
	}
	var opts Options
	_ = json.Unmarshal([]byte(job.OptionsJSON), &opts)
	// Ansible configuration and environment.
	envDir := filepath.Dir(venv)
	configPath := filepath.Join(envDir, "ansible.cfg")
	projectCfg := filepath.Join(projectSnapshot, "ansible.cfg")
	if _, err := os.Stat(projectCfg); err == nil {
		configPath = projectCfg
	} else if _, err := os.Stat(configPath); err != nil {
		configPath = filepath.Join(tmpDir, "ansible.cfg")
		hostKey := "True"
		if v, _ := e.DB.GetSetting(ctx, "host_key_checking", "true"); v == "false" {
			hostKey = "False"
		}
		cfg := "[defaults]\nhost_key_checking = " + hostKey + "\nretry_files_enabled = False\ninterpreter_python = auto_silent\n"
		_ = os.WriteFile(configPath, []byte(cfg), 0o600)
	}
	collectionsPath := filepath.Join(envDir, "galaxy", "collections")
	rolesPath := filepath.Join(envDir, "galaxy", "roles")
	procEnv := minimalEnv()
	venvBin := filepath.Join(venv, "bin")
	procEnv = setProcessEnv(procEnv, "PATH", venvBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	procEnv = append(procEnv,
		"ANSIBLE_CONFIG="+configPath,
		"ANSIBLE_COLLECTIONS_PATH="+collectionsPath,
		"ANSIBLE_ROLES_PATH="+rolesPath,
		"ANSIBLE_LOCAL_TEMP="+filepath.Join(tmpDir, "ansible-tmp"),
		"ANSIBLE_REMOTE_TEMP=/tmp/.ansible-${USER}",
		"ANSIBLE_FORCE_COLOR=0",
		"ANSIBLE_NOCOLOR=1",
		"ANSIBLE_STDOUT_CALLBACK=default",
		"ANSIBLE_RETRY_FILES_ENABLED=False",
		"ANSIBLE_HOST_KEY_CHECKING="+map[bool]string{true: "True", false: "False"}[hostKeySetting(ctx, e)],
		"PYTHONUNBUFFERED=1",
		"PYTHONDONTWRITEBYTECODE=1",
	)
	if opts.Check {
		procEnv = append(procEnv, "ANSIBLE_CHECK_MODE=True")
	}
	if opts.Diff {
		procEnv = append(procEnv, "ANSIBLE_DIFF_ALWAYS=True")
	}
	if opts.Verbosity > 0 {
		procEnv = append(procEnv, fmt.Sprintf("ANSIBLE_VERBOSITY=%d", minInt(opts.Verbosity, 5)))
	}
	procEnv = append(procEnv, credResult.env...)
	cfg := runnerConfig{
		PrivateDataDir: filepath.Join(tmpDir, "runner"),
		ProjectDir:     projectSnapshot,
		Playbook:       entry,
		Inventory:      invPath,
		ExtraVars:      extraPath,
		Limit:          strings.Join(targets, ","),
	}
	if err := os.MkdirAll(cfg.PrivateDataDir, 0o700); err != nil {
		finish("failed", err.Error(), nil, "{}", "[]")
		return
	}
	cfgPath := filepath.Join(tmpDir, "runner-config.json")
	cfgBytes, _ := json.Marshal(cfg)
	if err := os.WriteFile(cfgPath, cfgBytes, 0o600); err != nil {
		finish("failed", err.Error(), nil, "{}", "[]")
		return
	}
	scriptPath := filepath.Join(tmpDir, "am_runner.py")
	if err := os.WriteFile(scriptPath, []byte(runnerScript), 0o600); err != nil {
		finish("failed", err.Error(), nil, "{}", "[]")
		return
	}
	timeout := time.Duration(job.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = e.Cfg.DefaultTimeout()
	}
	runCtx, runCancel := context.WithTimeout(ctx, timeout)
	defer runCancel()
	cmd := exec.CommandContext(runCtx, venvPython, scriptPath, cfgPath)
	cmd.Dir = projectSnapshot
	cmd.Env = procEnv
	setProcessGroup(cmd)
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		finish("failed", err.Error(), nil, "{}", "[]")
		return
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		finish("failed", err.Error(), nil, "{}", "[]")
		return
	}
	if err := cmd.Start(); err != nil {
		sink.Add(rawError("Could not start Ansible Runner: " + err.Error()))
		finish("failed", "could not start ansible-runner: "+err.Error(), nil, "{}", "[]")
		return
	}
	h.setPID(cmd.Process.Pid)
	_, _ = e.DB.DB.Exec(`UPDATE jobs SET runner_pid=? WHERE id=?`, cmd.Process.Pid, jobID)
	sink.Add(map[string]any{"event": "ansible-manager.runner_started", "stdout": fmt.Sprintf("ansible-runner started (PID %d)", cmd.Process.Pid)})
	procDone := make(chan struct{})
	var killOnce sync.Once
	go func() {
		select {
		case <-runCtx.Done():
			killOnce.Do(func() {
				terminateProcessGroup(cmd.Process.Pid, time.Duration(e.Cfg.Execution.CancelGraceSeconds)*time.Second)
			})
		case <-procDone:
		}
	}()
	var waitErr error
	var stderrBuf strings.Builder
	var wg sync.WaitGroup
	wg.Add(2)
	var runnerDone struct {
		Status string `json:"status"`
		RC     int    `json:"rc"`
		Found  bool
	}
	go func() {
		defer wg.Done()
		scanner := bufio.NewScanner(stdoutPipe)
		scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.TrimSpace(line) == "" {
				continue
			}
			var raw map[string]any
			if err := json.Unmarshal([]byte(stripANSI(line)), &raw); err != nil {
				sink.AddText("stdout", line)
				continue
			}
			if done, ok := raw["__am_runner_done"].(bool); ok && done {
				runnerDone.Found = true
				runnerDone.Status, _ = raw["status"].(string)
				switch rc := raw["rc"].(type) {
				case float64:
					runnerDone.RC = int(rc)
				case int:
					runnerDone.RC = rc
				}
				continue
			}
			sink.Add(raw)
		}
		if err := scanner.Err(); err != nil {
			sink.AddText("stderr", "reading ansible-runner output: "+err.Error())
		}
	}()
	go func() {
		defer wg.Done()
		scanner := bufio.NewScanner(stderrPipe)
		scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			stderrBuf.WriteString(line + "\n")
			sink.AddText("stderr", line)
		}
	}()
	<-func() chan struct{} {
		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()
		return done
	}()
	waitErr = cmd.Wait()
	close(procDone)
	exitCode := 0
	if waitErr != nil {
		if ee, ok := waitErr.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			exitCode = -1
		}
	}
	if runnerDone.Found {
		exitCode = runnerDone.RC
	}
	sink.Flush()
	if err := writeJobFacts(cfg.PrivateDataDir, execDir); err != nil {
		sink.AddText("stderr", "facts export failed: "+err.Error())
	}
	// Determine final status.
	cancelCheck := 0
	_ = e.DB.DB.QueryRow(`SELECT cancel_requested FROM jobs WHERE id=?`).Scan(&cancelCheck)
	status := "failed"
	errMsg := ""
	timedOut := errors.Is(runCtx.Err(), context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded)
	switch {
	case e.isClosing():
		status = "interrupted"
		errMsg = "Application stopped during execution"
	case cancelCheck == 1:
		status = "canceled"
		errMsg = "Job canceled by user"
	case timedOut:
		status = "timeout"
		errMsg = fmt.Sprintf("Job timed out after %s", timeout)
	case waitErr == nil && exitCode == 0 && !statsFailed(sink):
		status = "successful"
	default:
		if waitErr != nil {
			errMsg = strings.TrimSpace(waitErr.Error())
		}
		if runnerDone.Found {
			errMsg = fmt.Sprintf("ansible-runner status %s (rc=%d)", runnerDone.Status, runnerDone.RC)
		}
		if stderr := strings.TrimSpace(stderrBuf.String()); stderr != "" {
			errMsg = shared.Truncate(errMsg+"\n"+stderr, 3500)
		}
	}
	recap := sink.RecapJSON()
	hosts := sink.HostsJSON(targets)
	if status == "successful" && recap == "" {
		recap = "{}"
	}
	if hostList := sink.Hosts(); len(hostList) > 0 {
		hosts = shared.MustJSON(hostList)
	}
	sink.Add(map[string]any{"event": "ansible-manager.finished", "event_data": map[string]any{"status": status, "exit_code": exitCode},
		"stdout": fmt.Sprintf("Job finished with status %s (exit code %d)", status, exitCode)})
	errMsg = credResult.redactor.Redact(errMsg)
	sink.Close()
	finish(status, errMsg, &exitCode, recap, hosts)
}

func rawError(msg string) map[string]any {
	return map[string]any{"event": "ansible-manager.error", "stdout": msg}
}

func hostKeySetting(ctx context.Context, e *Executor) bool {
	v, _ := e.DB.GetSetting(ctx, "host_key_checking", "true")
	return v != "false"
}

func minimalEnv() []string {
	keep := []string{"PATH", "HOME", "LANG", "LC_ALL", "TZ", "TMPDIR"}
	var out []string
	for _, k := range keep {
		if v, ok := os.LookupEnv(k); ok && v != "" {
			out = append(out, k+"="+v)
		}
	}
	if os.Getenv("HOME") == "" {
		out = append(out, "HOME=/tmp")
	}
	out = append(out, "TERM=dumb")
	return out
}

func setProcessEnv(env []string, key, value string) []string {
	prefix := key + "="
	for i, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			env[i] = prefix + value
			return env
		}
	}
	return append(env, prefix+value)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

var _ = strconv.Itoa
