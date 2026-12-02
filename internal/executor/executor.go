// Package executor implements the persistent job queue and the Ansible Runner
// based execution engine.
package executor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"ansible-manager/internal/config"
	"ansible-manager/internal/gitx"
	"ansible-manager/internal/runtime"
	"ansible-manager/internal/secret"
	"ansible-manager/internal/shared"
	"ansible-manager/internal/store"
)

type Job struct {
	ID                  string
	Name                string
	Kind                string
	TemplateID          string
	ProjectID           string
	PlaybookID          string
	InventoryID         string
	EnvironmentID       string
	ScheduleID          string
	CreatedBy           string
	CreatedByName       string
	Status              string
	Priority            int
	CreatedAt           string
	QueuedAt            string
	StartingAt          string
	StartedAt           string
	FinishedAt          string
	TimeoutSeconds      int
	ExitCode            *int
	ProjectCommit       string
	PlaybookEntrypoint  string
	InventoryVersion    int
	TargetPattern       string
	TargetsJSON         string
	ExtraVarsJSON       string
	OptionsJSON         string
	EnvironmentSnapshot string
	InventorySnapshot   string
	CredentialRefs      string
	RecapJSON           string
	HostsJSON           string
	RawLogPath          string
	LastEventSeq        int64
	RunnerPID           int
	CancelRequested     bool
	Error               string
}

type Options struct {
	Check         bool     `json:"check"`
	Diff          bool     `json:"diff"`
	Verbosity     int      `json:"verbosity"`
	CredentialIDs []string `json:"credential_ids"`
	TriggeredBy   string   `json:"triggered_by,omitempty"`
}

type Executor struct {
	DB      *store.Store
	Cfg     *config.Config
	Runtime *runtime.Runtime
	Git     *gitx.Client
	Vault   *secret.Vault
	Log     *slog.Logger
	Notify  func(ctx context.Context, event string, job Job)
	// OnJobFinished is called asynchronously after a job reaches a final state.
	// It is used by optional integrations and must never change job outcomes.
	OnJobFinished func(jobID string)

	rootCtx    context.Context
	rootCancel context.CancelFunc
	wg         sync.WaitGroup
	dispatchWG sync.WaitGroup

	mu      sync.Mutex
	running map[string]*runHandle
	wake    chan struct{}
	closing bool
}

type runHandle struct {
	cancel     context.CancelFunc
	mu         sync.Mutex
	pid        int
	started    bool
	finishOnce sync.Once
}

func (h *runHandle) setPID(pid int) {
	h.mu.Lock()
	h.pid = pid
	h.started = true
	h.mu.Unlock()
}

func (h *runHandle) kill(grace time.Duration) {
	h.mu.Lock()
	pid := h.pid
	h.mu.Unlock()
	if pid > 0 {
		terminateProcessGroup(pid, grace)
	}
	h.cancel()
}

func New(db *store.Store, cfg *config.Config, rt *runtime.Runtime, git *gitx.Client, vault *secret.Vault, log *slog.Logger) *Executor {
	ctx, cancel := context.WithCancel(context.Background())
	return &Executor{
		DB: db, Cfg: cfg, Runtime: rt, Git: git, Vault: vault, Log: log,
		rootCtx: ctx, rootCancel: cancel,
		running: map[string]*runHandle{}, wake: make(chan struct{}, 1),
	}
}

var ActiveStatuses = []string{"queued", "starting", "running"}

// Wake tells the dispatcher to look for queued jobs immediately.
func (e *Executor) Wake() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// Start recovers interrupted jobs and begins dispatching queued jobs.
func (e *Executor) Start(ctx context.Context) error {
	if err := e.recoverInterrupted(ctx); err != nil {
		return err
	}
	e.dispatchWG.Add(1)
	go e.dispatchLoop()
	go e.recoveryLoop()
	return nil
}

func (e *Executor) recoverInterrupted(ctx context.Context) error {
	rows, err := e.DB.DB.QueryContext(ctx, `SELECT id,runner_pid FROM jobs WHERE status IN ('starting','running')`)
	if err != nil {
		return err
	}
	type row struct {
		id  string
		pid int
	}
	var active []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.pid); err != nil {
			rows.Close()
			return err
		}
		active = append(active, r)
	}
	rows.Close()
	for _, r := range active {
		now := shared.Now()
		_, _ = e.DB.DB.ExecContext(ctx, `UPDATE jobs SET status='interrupted', finished_at=?, error=CASE WHEN error='' THEN 'Application stopped during execution' ELSE error END WHERE id=?`, now, r.id)
		e.appendSystemEvent(ctx, r.id, "interrupted", "Job was interrupted by an application restart or crash")
		e.Log.Warn("marked interrupted job", "job", r.id, "previous_pid", r.pid)
		// Best effort: terminate an orphaned ansible-runner process group if
		// its command line still references this job's temporary directory.
		if r.pid > 0 && processLooksLikeJob(r.pid, r.id) {
			terminateProcessGroup(r.pid, 5*time.Second)
		}
	}
	// Queued jobs stay queued and will be picked up by the dispatcher.
	return nil
}

func (e *Executor) appendSystemEvent(ctx context.Context, jobID, kind, message string) {
	var maxSeq int64
	_ = e.DB.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq),0) FROM job_events WHERE job_id=?`, jobID).Scan(&maxSeq)
	raw := fmt.Sprintf(`{"event":"%s","stdout":%q}`, kind, message)
	_, _ = e.DB.DB.ExecContext(ctx, `INSERT INTO job_events(job_id,seq,ts,kind,status,stdout,event_json) VALUES(?,?,?,?,?,?,?)`,
		jobID, maxSeq+1, shared.Now(), kind, "", message, raw)
	_, _ = e.DB.DB.ExecContext(ctx, `UPDATE jobs SET last_event_seq=? WHERE id=?`, maxSeq+1, jobID)
	path := filepath.Join(e.Cfg.DataDir, "executions", jobID, "stdout.log")
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err == nil {
		fmt.Fprintf(f, "[ansible-manager] %s: %s\n", shared.Now(), message)
		f.Close()
	}
}

func (e *Executor) dispatchLoop() {
	defer e.dispatchWG.Done()
	interval := time.Duration(e.Cfg.Execution.PollIntervalMillis) * time.Millisecond
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-e.rootCtx.Done():
			return
		case <-e.wake:
		case <-ticker.C:
		}
		if e.isClosing() {
			return
		}
		e.dispatchOnce(e.rootCtx)
	}
}

func (e *Executor) isClosing() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.closing
}

func (e *Executor) activeHandles() []*runHandle {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]*runHandle, 0, len(e.running))
	for _, h := range e.running {
		out = append(out, h)
	}
	return out
}

// runningByInventory returns counts and occupied host names.
func (e *Executor) runningByInventory(ctx context.Context) (map[string]int, map[string]bool, error) {
	rows, err := e.DB.DB.QueryContext(ctx, `SELECT inventory_id, targets_json FROM jobs WHERE status IN ('starting','running')`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	hosts := map[string]bool{}
	for rows.Next() {
		var inv sql.NullString
		var targets string
		if err := rows.Scan(&inv, &targets); err != nil {
			return nil, nil, err
		}
		counts[inv.String]++
		var list []string
		_ = json.Unmarshal([]byte(targets), &list)
		for _, h := range list {
			hosts[strings.ToLower(h)] = true
		}
	}
	return counts, hosts, rows.Err()
}

func (e *Executor) dispatchOnce(ctx context.Context) {
	rows, err := e.DB.DB.QueryContext(ctx, `SELECT id,COALESCE(inventory_id,''),targets_json FROM jobs WHERE status='queued' ORDER BY priority DESC, created_at ASC LIMIT 100`)
	if err != nil {
		e.Log.Error("queue query failed", "error", err)
		return
	}
	type candidate struct {
		id, inventory, targets string
	}
	var queued []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.inventory, &c.targets); err != nil {
			rows.Close()
			e.Log.Error("queue scan failed", "error", err)
			return
		}
		queued = append(queued, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		e.Log.Error("queue iteration failed", "error", err)
		return
	}
	if len(queued) == 0 {
		return
	}
	counts, busyHosts, err := e.runningByInventory(ctx)
	if err != nil {
		e.Log.Error("running count query failed", "error", err)
		return
	}
	active := len(e.activeHandles())
	// Include jobs marked starting/running but not in this process (e.g. a
	// stale transition) in the global limit.
	activeDB := 0
	_ = e.DB.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM jobs WHERE status IN ('starting','running')`).Scan(&activeDB)
	if activeDB > active {
		active = activeDB
	}
	for _, c := range queued {
		if e.isClosing() {
			return
		}
		if active >= e.Cfg.Execution.MaxParallel {
			return
		}
		if c.inventory != "" && counts[c.inventory] >= e.Cfg.Execution.PerInventoryParallel {
			continue
		}
		var targets []string
		_ = json.Unmarshal([]byte(c.targets), &targets)
		if e.Cfg.Execution.HostLocks && hostOverlap(targets, busyHosts) {
			continue
		}
		res, err := e.DB.DB.ExecContext(ctx, `UPDATE jobs SET status='starting', starting_at=? WHERE id=? AND status='queued'`, shared.Now(), c.id)
		if err != nil {
			e.Log.Error("claim job failed", "job", c.id, "error", err)
			continue
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			continue
		}
		for _, h := range targets {
			busyHosts[strings.ToLower(h)] = true
		}
		counts[c.inventory]++
		active++
		jobCtx, cancel := context.WithCancel(e.rootCtx)
		h := &runHandle{cancel: cancel}
		e.mu.Lock()
		e.running[c.id] = h
		e.mu.Unlock()
		e.wg.Add(1)
		go func(jobID string, h *runHandle) {
			defer e.wg.Done()
			defer func() {
				e.mu.Lock()
				delete(e.running, jobID)
				e.mu.Unlock()
				e.Wake()
			}()
			e.execute(jobCtx, jobID, h)
		}(c.id, h)
	}
}

func hostOverlap(targets []string, busy map[string]bool) bool {
	for _, h := range targets {
		if busy[strings.ToLower(h)] {
			return true
		}
	}
	return false
}

// Enqueue inserts a queued job. The caller builds the job row.
func (e *Executor) Enqueue(ctx context.Context, job Job) error {
	now := shared.Now()
	status := job.Status
	if status == "" {
		status = "queued"
	}
	options := job.OptionsJSON
	if options == "" {
		options = "{}"
	}
	_, err := e.DB.DB.ExecContext(ctx, `INSERT INTO jobs(id,name,kind,template_id,project_id,playbook_id,inventory_id,environment_id,
		schedule_id,created_by,created_by_name,status,priority,created_at,queued_at,timeout_seconds,project_commit,
		playbook_entrypoint,inventory_version,target_pattern,targets_json,extra_vars_json,options_json,
		environment_snapshot_json,inventory_snapshot_json,credential_refs_json,raw_log_path)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		job.ID, job.Name, job.Kind, nullStr(job.TemplateID), nullStr(job.ProjectID), nullStr(job.PlaybookID),
		nullStr(job.InventoryID), nullStr(job.EnvironmentID), nullStr(job.ScheduleID),
		nullStr(job.CreatedBy), job.CreatedByName, status, job.Priority, now, now,
		defaultTimeout(job.TimeoutSeconds, e.Cfg), job.ProjectCommit, job.PlaybookEntrypoint,
		job.InventoryVersion, job.TargetPattern, defaultJSON(job.TargetsJSON, "[]"),
		defaultJSON(job.ExtraVarsJSON, "{}"), options, defaultJSON(job.EnvironmentSnapshot, "{}"),
		defaultJSON(job.InventorySnapshot, "{}"), defaultJSON(job.CredentialRefs, "[]"),
		filepath.ToSlash(filepath.Join("executions", job.ID, "stdout.log")))
	if err != nil {
		return err
	}
	e.Wake()
	return nil
}

func defaultTimeout(v int, cfg *config.Config) int {
	if v <= 0 {
		return cfg.Execution.DefaultTimeoutSeconds
	}
	return v
}

func defaultJSON(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

func nullStr(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// Cancel handles queued and running job cancellation.
func (e *Executor) Cancel(ctx context.Context, jobID string) error {
	var status string
	if err := e.DB.DB.QueryRowContext(ctx, `SELECT status FROM jobs WHERE id=?`, jobID).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("job not found")
		}
		return err
	}
	switch status {
	case "queued":
		res, err := e.DB.DB.ExecContext(ctx, `UPDATE jobs SET status='canceled', finished_at=?, error='Canceled before start' WHERE id=? AND status='queued'`, shared.Now(), jobID)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return errors.New("job is no longer queued")
		}
		e.appendSystemEvent(ctx, jobID, "canceled", "Job canceled before execution")
		e.notify(ctx, "job.canceled", jobID)
		return nil
	case "starting", "running":
		_, err := e.DB.DB.ExecContext(ctx, `UPDATE jobs SET cancel_requested=1 WHERE id=?`, jobID)
		if err != nil {
			return err
		}
		e.mu.Lock()
		h := e.running[jobID]
		e.mu.Unlock()
		if h != nil {
			h.kill(time.Duration(e.Cfg.Execution.CancelGraceSeconds) * time.Second)
		}
		e.Wake()
		return nil
	default:
		return fmt.Errorf("job is already %s", status)
	}
}

func (e *Executor) notify(ctx context.Context, event, jobID string) {
	if e.Notify == nil {
		return
	}
	job, err := e.LoadJob(ctx, jobID)
	if err != nil {
		return
	}
	e.Notify(ctx, event, job)
}

// Stop gracefully stops the executor. Running jobs are interrupted and their
// process groups terminated.
func (e *Executor) Stop(ctx context.Context) error {
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return nil
	}
	e.closing = true
	e.mu.Unlock()
	e.rootCancel()
	for _, h := range e.activeHandles() {
		h.kill(time.Duration(e.Cfg.Execution.CancelGraceSeconds) * time.Second)
	}
	done := make(chan struct{})
	go func() {
		e.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		e.Log.Warn("executor shutdown timed out")
	}
	e.dispatchWG.Wait()
	return nil
}

// LoadJob loads a job row.
func (e *Executor) LoadJob(ctx context.Context, id string) (Job, error) {
	row := e.DB.DB.QueryRowContext(ctx, `SELECT id,name,kind,COALESCE(template_id,''),COALESCE(project_id,''),COALESCE(playbook_id,''),
		COALESCE(inventory_id,''),COALESCE(environment_id,''),COALESCE(schedule_id,''),COALESCE(created_by,''),created_by_name,
		status,priority,created_at,queued_at,COALESCE(starting_at,''),COALESCE(started_at,''),COALESCE(finished_at,''),
		timeout_seconds,exit_code,project_commit,playbook_entrypoint,inventory_version,target_pattern,targets_json,
		extra_vars_json,options_json,environment_snapshot_json,inventory_snapshot_json,credential_refs_json,recap_json,
		hosts_json,raw_log_path,last_event_seq,COALESCE(runner_pid,0),cancel_requested,error
		FROM jobs WHERE id=?`, id)
	var j Job
	err := row.Scan(&j.ID, &j.Name, &j.Kind, &j.TemplateID, &j.ProjectID, &j.PlaybookID, &j.InventoryID,
		&j.EnvironmentID, &j.ScheduleID, &j.CreatedBy, &j.CreatedByName, &j.Status, &j.Priority,
		&j.CreatedAt, &j.QueuedAt, &j.StartingAt, &j.StartedAt, &j.FinishedAt, &j.TimeoutSeconds, &j.ExitCode,
		&j.ProjectCommit, &j.PlaybookEntrypoint, &j.InventoryVersion, &j.TargetPattern, &j.TargetsJSON,
		&j.ExtraVarsJSON, &j.OptionsJSON, &j.EnvironmentSnapshot, &j.InventorySnapshot, &j.CredentialRefs,
		&j.RecapJSON, &j.HostsJSON, &j.RawLogPath, &j.LastEventSeq, &j.RunnerPID, &j.CancelRequested, &j.Error)
	if err != nil {
		return j, err
	}
	return j, nil
}

// RunningJobIDs returns currently active job IDs.
func (e *Executor) RunningJobIDs() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, 0, len(e.running))
	for id := range e.running {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (e *Executor) recoveryLoop() {
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-e.rootCtx.Done():
			return
		case <-ticker.C:
			cutoff := time.Now().Add(-24 * time.Hour).UTC().Format(time.RFC3339Nano)
			_, _ = e.DB.DB.Exec(`DELETE FROM sessions WHERE expires_at < ?`, cutoff)
		}
	}
}

var _ = fmt.Sprintf
