package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"ansible-manager/internal/executor"
	"ansible-manager/internal/inventory"
	"ansible-manager/internal/shared"
)

type JobView struct {
	ID                 string         `json:"id"`
	Name               string         `json:"name"`
	Kind               string         `json:"kind"`
	TemplateID         string         `json:"template_id,omitempty"`
	TemplateName       string         `json:"template_name,omitempty"`
	ScheduleID         string         `json:"schedule_id,omitempty"`
	ProjectID          string         `json:"project_id,omitempty"`
	ProjectName        string         `json:"project_name,omitempty"`
	PlaybookID         string         `json:"playbook_id,omitempty"`
	PlaybookName       string         `json:"playbook_name,omitempty"`
	PlaybookEntrypoint string         `json:"playbook_entrypoint"`
	InventoryID        string         `json:"inventory_id,omitempty"`
	InventoryName      string         `json:"inventory_name,omitempty"`
	EnvironmentID      string         `json:"environment_id,omitempty"`
	EnvironmentName    string         `json:"environment_name,omitempty"`
	Environment        map[string]any `json:"environment_snapshot"`
	Status             string         `json:"status"`
	Priority           int            `json:"priority"`
	CreatedAt          string         `json:"created_at"`
	QueuedAt           string         `json:"queued_at"`
	StartingAt         string         `json:"starting_at,omitempty"`
	StartedAt          string         `json:"started_at,omitempty"`
	FinishedAt         string         `json:"finished_at,omitempty"`
	DurationSeconds    float64        `json:"duration_seconds"`
	TimeoutSeconds     int            `json:"timeout_seconds"`
	ExitCode           *int           `json:"exit_code,omitempty"`
	ProjectCommit      string         `json:"project_commit"`
	InventoryVersion   int            `json:"inventory_version"`
	TargetPattern      string         `json:"target_pattern"`
	Targets            []string       `json:"targets"`
	ExtraVars          map[string]any `json:"extra_vars"`
	Options            map[string]any `json:"options"`
	Recap              map[string]any `json:"recap"`
	Hosts              []string       `json:"hosts"`
	Error              string         `json:"error,omitempty"`
	CreatedBy          string         `json:"created_by,omitempty"`
	CreatedByName      string         `json:"created_by_name"`
	LastEventSeq       int64          `json:"last_event_seq"`
	CanCancel          bool           `json:"can_cancel"`
}

const jobSelect = `SELECT j.id,j.name,j.kind,COALESCE(j.template_id,''),COALESCE(t.name,''),COALESCE(j.schedule_id,''),
	COALESCE(j.project_id,''),COALESCE(p.name,''),COALESCE(j.playbook_id,''),COALESCE(pb.name,''),j.playbook_entrypoint,
	COALESCE(j.inventory_id,''),COALESCE(i.name,''),COALESCE(j.environment_id,''),COALESCE(e.name,''),
	j.environment_snapshot_json,j.status,j.priority,j.created_at,j.queued_at,COALESCE(j.starting_at,''),
	COALESCE(j.started_at,''),COALESCE(j.finished_at,''),j.timeout_seconds,j.exit_code,j.project_commit,
	j.inventory_version,j.target_pattern,j.targets_json,j.extra_vars_json,j.options_json,j.recap_json,j.hosts_json,
	j.error,COALESCE(j.created_by,''),j.created_by_name,j.last_event_seq
	FROM jobs j LEFT JOIN job_templates t ON t.id=j.template_id LEFT JOIN projects p ON p.id=j.project_id
	LEFT JOIN playbooks pb ON pb.id=j.playbook_id LEFT JOIN inventories i ON i.id=j.inventory_id
	LEFT JOIN environments e ON e.id=j.environment_id`

func scanJob(row interface{ Scan(...any) error }) (JobView, error) {
	var j JobView
	var envSnap, targets, extra, options, recap, hosts string
	err := row.Scan(&j.ID, &j.Name, &j.Kind, &j.TemplateID, &j.TemplateName, &j.ScheduleID, &j.ProjectID, &j.ProjectName,
		&j.PlaybookID, &j.PlaybookName, &j.PlaybookEntrypoint, &j.InventoryID, &j.InventoryName, &j.EnvironmentID,
		&j.EnvironmentName, &envSnap, &j.Status, &j.Priority, &j.CreatedAt, &j.QueuedAt, &j.StartingAt, &j.StartedAt,
		&j.FinishedAt, &j.TimeoutSeconds, &j.ExitCode, &j.ProjectCommit, &j.InventoryVersion, &j.TargetPattern,
		&targets, &extra, &options, &recap, &hosts, &j.Error, &j.CreatedBy, &j.CreatedByName, &j.LastEventSeq)
	if err != nil {
		return j, err
	}
	j.Environment = map[string]any{}
	j.Targets = []string{}
	j.ExtraVars = map[string]any{}
	j.Options = map[string]any{}
	j.Recap = map[string]any{}
	j.Hosts = []string{}
	_ = shared.DecodeJSON(envSnap, &j.Environment)
	_ = shared.DecodeJSON(targets, &j.Targets)
	_ = shared.DecodeJSON(extra, &j.ExtraVars)
	_ = shared.DecodeJSON(options, &j.Options)
	_ = shared.DecodeJSON(recap, &j.Recap)
	_ = shared.DecodeJSON(hosts, &j.Hosts)
	if j.Targets == nil {
		j.Targets = []string{}
	}
	if j.Hosts == nil {
		j.Hosts = []string{}
	}
	if j.ExtraVars == nil {
		j.ExtraVars = map[string]any{}
	}
	if j.Recap == nil {
		j.Recap = map[string]any{}
	}
	start, _ := shared.ParseTime(j.StartedAt)
	end, _ := shared.ParseTime(j.FinishedAt)
	if !start.IsZero() {
		if end.IsZero() {
			end = time.Now()
		}
		j.DurationSeconds = end.Sub(start).Seconds()
	}
	return j, nil
}

func (s *Server) loadJobView(ctx context.Context, id string) (JobView, error) {
	row := s.DB.DB.QueryRowContext(ctx, jobSelect+` WHERE j.id=?`, id)
	j, err := scanJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return j, errors.New("job not found")
	}
	return j, err
}

func (s *Server) canViewJob(ctx context.Context, u User, j JobView) bool {
	if u.Role == "admin" || j.CreatedBy == u.ID {
		return true
	}
	if j.TemplateID != "" && s.canAccessTemplate(ctx, u, j.TemplateID, "view") {
		return true
	}
	return false
}

func (s *Server) canCancelJob(ctx context.Context, u User, j JobView) bool {
	if !(j.Status == "queued" || j.Status == "starting" || j.Status == "running") {
		return false
	}
	if u.Role == "admin" {
		return true
	}
	if j.TemplateID != "" && s.canAccessTemplate(ctx, u, j.TemplateID, "cancel") {
		return true
	}
	return false
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	page, size, offset := pageParams(r)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	templateID := r.URL.Query().Get("template_id")
	projectID := r.URL.Query().Get("project_id")
	inventoryID := r.URL.Query().Get("inventory_id")
	kind := r.URL.Query().Get("kind")
	where := []string{}
	args := []any{}
	if u.Role != "admin" {
		where = append(where, `(j.created_by=? OR EXISTS (SELECT 1 FROM template_permissions tp WHERE tp.template_id=j.template_id AND tp.user_id=? AND tp.can_view=1))`)
		args = append(args, u.ID, u.ID)
	}
	if q != "" {
		where = append(where, `(j.name LIKE ? OR j.id LIKE ? OR j.playbook_entrypoint LIKE ? OR j.created_by_name LIKE ?)`)
		like := "%" + q + "%"
		args = append(args, like, like, like, like)
	}
	if status != "" {
		parts := strings.Split(status, ",")
		ph := []string{}
		for _, p := range parts {
			if strings.TrimSpace(p) == "" {
				continue
			}
			ph = append(ph, "?")
			args = append(args, strings.TrimSpace(p))
		}
		if len(ph) > 0 {
			where = append(where, `j.status IN (`+strings.Join(ph, ",")+`)`)
		}
	}
	if templateID != "" {
		where = append(where, `j.template_id=?`)
		args = append(args, templateID)
	}
	if projectID != "" {
		where = append(where, `j.project_id=?`)
		args = append(args, projectID)
	}
	if inventoryID != "" {
		where = append(where, `j.inventory_id=?`)
		args = append(args, inventoryID)
	}
	if kind != "" {
		where = append(where, `j.kind=?`)
		args = append(args, kind)
	}
	clause := "1=1"
	if len(where) > 0 {
		clause = strings.Join(where, " AND ")
	}
	var total int
	if err := s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM jobs j WHERE `+clause, args...).Scan(&total); err != nil {
		internalError(w, s.Log, err)
		return
	}
	queryArgs := append(append([]any{}, args...), size, offset)
	rows, err := s.DB.DB.QueryContext(r.Context(), `SELECT j.id FROM jobs j WHERE `+clause+` ORDER BY j.created_at DESC LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			internalError(w, s.Log, err)
			return
		}
		ids = append(ids, id)
	}
	rows.Close()
	items := []JobView{}
	for _, id := range ids {
		j, err := s.loadJobView(r.Context(), id)
		if err != nil {
			continue
		}
		j.CanCancel = s.canCancelJob(r.Context(), u, j)
		items = append(items, j)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "page": page, "page_size": pageSizeOrDefault(size)})
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	j, err := s.loadJobView(r.Context(), r.PathValue("id"))
	if err != nil {
		notFound(w, err.Error())
		return
	}
	if !s.canViewJob(r.Context(), u, j) {
		forbidden(w)
		return
	}
	j.CanCancel = s.canCancelJob(r.Context(), u, j)
	// The raw log path is an internal detail.
	writeJSON(w, http.StatusOK, j)
}

func jobEventsQuery(after int64, limit int, filters jobEventFilters) (string, []any) {
	where := []string{"job_id=?"}
	args := []any{filters.JobID, after}
	where = append(where, "seq > ?")
	if filters.Host != "" {
		where = append(where, "host=?")
		args = append(args, filters.Host)
	}
	if filters.Task != "" {
		where = append(where, "task LIKE ?")
		args = append(args, "%"+filters.Task+"%")
	}
	if filters.Status != "" {
		where = append(where, "status=?")
		args = append(args, filters.Status)
	}
	if filters.ErrorsOnly {
		where = append(where, "status IN ('failed','unreachable')")
	}
	if filters.Q != "" {
		where = append(where, "(stdout LIKE ? OR task LIKE ? OR host LIKE ?)")
		like := "%" + filters.Q + "%"
		args = append(args, like, like, like)
	}
	args = append(args, limit)
	return `SELECT seq,ts,kind,status,play,task,host,stdout,event_json FROM job_events WHERE ` + strings.Join(where, " AND ") + ` ORDER BY seq ASC LIMIT ?`, args
}

type jobEventFilters struct {
	JobID      string
	Host       string
	Task       string
	Status     string
	ErrorsOnly bool
	Q          string
}

func (s *Server) handleJobEvents(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	j, err := s.loadJobView(r.Context(), r.PathValue("id"))
	if err != nil {
		notFound(w, err.Error())
		return
	}
	if !s.canViewJob(r.Context(), u, j) {
		forbidden(w)
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	filters := jobEventFilters{JobID: j.ID, Host: r.URL.Query().Get("host"), Task: r.URL.Query().Get("task"),
		Status: r.URL.Query().Get("status"), Q: r.URL.Query().Get("q"),
		ErrorsOnly: r.URL.Query().Get("errors") == "true"}
	query, args := jobEventsQuery(after, limit+1, filters)
	rows, err := s.DB.DB.QueryContext(r.Context(), query, args...)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	defer rows.Close()
	events := []map[string]any{}
	hasMore := false
	var lastSeq int64 = after
	for rows.Next() {
		if len(events) == limit {
			hasMore = true
			break
		}
		var seq int64
		var ts, kind, status, play, task, host, stdout, raw string
		if err := rows.Scan(&seq, &ts, &kind, &status, &play, &task, &host, &stdout, &raw); err != nil {
			internalError(w, s.Log, err)
			return
		}
		var rawObj any
		if err := json.Unmarshal([]byte(raw), &rawObj); err != nil {
			rawObj = map[string]any{}
		}
		events = append(events, map[string]any{"seq": seq, "timestamp": ts, "kind": kind, "status": status,
			"play": play, "task": task, "host": host, "stdout": stdout, "event": rawObj})
		lastSeq = seq
	}
	// Update last seq for the UI even with filters.
	var globalLast int64
	_ = s.DB.DB.QueryRowContext(r.Context(), `SELECT COALESCE(MAX(seq),0) FROM job_events WHERE job_id=?`, j.ID).Scan(&globalLast)
	writeJSON(w, http.StatusOK, map[string]any{"items": events, "after": after, "last_seq": lastSeq,
		"job_last_seq": globalLast, "has_more": hasMore, "status": j.Status, "job_id": j.ID})
}

func (s *Server) handleJobStream(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	j, err := s.loadJobView(r.Context(), r.PathValue("id"))
	if err != nil {
		notFound(w, err.Error())
		return
	}
	if !s.canViewJob(r.Context(), u, j) {
		forbidden(w)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "sse_unsupported", "Streaming is not supported by this server", nil)
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	if last := r.Header.Get("Last-Event-ID"); last != "" {
		if n, err := strconv.ParseInt(last, 10, 64); err == nil && n > after {
			after = n
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "retry: 2000\n\n")
	flusher.Flush()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	poll := time.NewTicker(300 * time.Millisecond)
	defer poll.Stop()
	doneSent := false
	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			fmt.Fprint(w, ": heartbeat\n\n")
			flusher.Flush()
			continue
		case <-poll.C:
		}
		rows, err := s.DB.DB.QueryContext(r.Context(), `SELECT seq,ts,kind,status,play,task,host,stdout,event_json
			FROM job_events WHERE job_id=? AND seq>? ORDER BY seq ASC LIMIT 500`, j.ID, after)
		if err != nil {
			return
		}
		for rows.Next() {
			var seq int64
			var ts, kind, status, play, task, host, stdout, raw string
			if err := rows.Scan(&seq, &ts, &kind, &status, &play, &task, &host, &stdout, &raw); err != nil {
				rows.Close()
				return
			}
			var rawObj any
			if err := json.Unmarshal([]byte(raw), &rawObj); err != nil {
				rawObj = map[string]any{}
			}
			payload, _ := json.Marshal(map[string]any{"seq": seq, "timestamp": ts, "kind": kind, "status": status,
				"play": play, "task": task, "host": host, "stdout": stdout, "event": rawObj})
			fmt.Fprintf(w, "id: %d\nevent: ansible\ndata: %s\n\n", seq, payload)
			after = seq
		}
		rows.Close()
		flusher.Flush()
		var status string
		_ = s.DB.DB.QueryRowContext(r.Context(), `SELECT status FROM jobs WHERE id=?`, j.ID).Scan(&status)
		if isTerminalStatus(status) && !doneSent {
			var remaining int
			_ = s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM job_events WHERE job_id=? AND seq>?`, j.ID, after).Scan(&remaining)
			if remaining == 0 {
				fmt.Fprintf(w, "event: done\ndata: {\"status\":%q}\n\n", status)
				flusher.Flush()
				doneSent = true
				return
			}
		}
	}
}

func isTerminalStatus(status string) bool {
	switch status {
	case "successful", "failed", "canceled", "timeout", "interrupted":
		return true
	}
	return false
}

func (s *Server) handleJobLog(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	j, err := s.loadJobView(r.Context(), r.PathValue("id"))
	if err != nil {
		notFound(w, err.Error())
		return
	}
	if !s.canViewJob(r.Context(), u, j) {
		forbidden(w)
		return
	}
	var rel string
	if err := s.DB.DB.QueryRowContext(r.Context(), `SELECT raw_log_path FROM jobs WHERE id=?`, j.ID).Scan(&rel); err != nil {
		notFound(w, "no log available")
		return
	}
	path, err := s.Runtime.ResolveDataRel(rel)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	execRoot, _ := s.Runtime.ResolveDataRel("executions")
	absPath, _ := filepath.Abs(path)
	absRoot, _ := filepath.Abs(execRoot)
	if !strings.HasPrefix(absPath, absRoot+string(filepath.Separator)) {
		notFound(w, "log not available")
		return
	}
	f, err := os.Open(path)
	if err != nil {
		notFound(w, "log file is not available")
		return
	}
	defer f.Close()
	info, _ := f.Stat()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="job-%s.log"`, j.ID))
	if info != nil {
		http.ServeContent(w, r, "job.log", info.ModTime(), f)
		return
	}
	_, _ = io.Copy(w, f)
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	j, err := s.loadJobView(r.Context(), r.PathValue("id"))
	if err != nil {
		notFound(w, err.Error())
		return
	}
	if !s.canCancelJob(r.Context(), u, j) {
		forbidden(w)
		return
	}
	if err := s.Exec.Cancel(r.Context(), j.ID); err != nil {
		conflict(w, err.Error())
		return
	}
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "job.cancel", "job", j.ID, "status="+j.Status)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// Job creation --------------------------------------------------------------

type templateRunRequest struct {
	Params        map[string]any `json:"params"`
	InventoryID   string         `json:"inventory_id"`
	EnvironmentID string         `json:"environment_id"`
	TargetHosts   string         `json:"target_hosts"`
	TargetGroups  []string       `json:"target_groups"`
	Check         bool           `json:"check"`
	Diff          bool           `json:"diff"`
	Verbosity     int            `json:"verbosity"`
	Priority      int            `json:"priority"`
}

func (s *Server) ensureProjectCheckpoint(ctx context.Context, projectID string) (string, error) {
	dir, err := s.projectDir(ctx, projectID)
	if err != nil {
		return "", err
	}
	head, dirty, err := s.Git.Status(ctx, dir)
	if err != nil {
		return "", err
	}
	if dirty {
		head, err = s.Git.CommitAll(ctx, dir, "Internal checkpoint before execution")
		if err != nil {
			return "", err
		}
	}
	if head == "" {
		head, err = s.Git.CommitAll(ctx, dir, "Initial project snapshot")
		if err != nil {
			return "", err
		}
	}
	if head == "" {
		return "", errors.New("project has no committed version")
	}
	return head, nil
}

func (s *Server) createTemplateJob(ctx context.Context, t JobTemplate, actor User, req templateRunRequest, kind, scheduleID string) (string, error) {
	if !s.canAccessTemplate(ctx, actor, t.ID, "run") {
		return "", errors.New("you are not allowed to run this job template")
	}
	if req.Params == nil {
		req.Params = map[string]any{}
	}
	extraVars, err := buildExtraVars(t, req.Params)
	if err != nil {
		return "", err
	}
	inventoryID := t.InventoryID
	if req.InventoryID != "" && req.InventoryID != t.InventoryID {
		if !t.AllowInventoryOverride {
			return "", errors.New("inventory override is not allowed for this template")
		}
		inventoryID = req.InventoryID
	}
	if inventoryID == "" {
		return "", errors.New("no inventory selected")
	}
	envID := t.EnvironmentID
	if req.EnvironmentID != "" && req.EnvironmentID != t.EnvironmentID {
		if !t.AllowEnvironmentOverride {
			return "", errors.New("environment override is not allowed for this template")
		}
		envID = req.EnvironmentID
	}
	if envID == "" {
		return "", errors.New("no execution environment selected")
	}
	if req.Check && !t.AllowCheckMode {
		return "", errors.New("check mode is not allowed for this template")
	}
	if req.Diff && !t.AllowDiffMode {
		return "", errors.New("diff mode is not allowed for this template")
	}
	if req.Verbosity != 0 && req.Verbosity != t.DefaultVerbosity && !t.AllowVerbosity {
		return "", errors.New("verbosity override is not allowed")
	}
	if req.Verbosity < 0 || req.Verbosity > 5 {
		return "", errors.New("verbosity must be between 0 and 5")
	}
	if req.Priority != 0 && actor.Role != "admin" {
		return "", errors.New("only administrators can set job priority")
	}
	if req.Priority < -100 || req.Priority > 100 {
		return "", errors.New("priority must be between -100 and 100")
	}
	if req.Verbosity == 0 {
		req.Verbosity = t.DefaultVerbosity
	}
	pattern := t.defaultPattern()
	if req.TargetHosts != "" || len(req.TargetGroups) > 0 {
		if !t.AllowTargetOverride {
			return "", errors.New("target override is not allowed for this template")
		}
		pattern = strings.TrimSpace(req.TargetHosts)
		if len(req.TargetGroups) > 0 {
			pattern = strings.Join(req.TargetGroups, ",")
			if req.TargetHosts != "" && req.TargetHosts != "all" {
				pattern += "," + req.TargetHosts
			}
		}
		if pattern == "" {
			pattern = "all"
		}
	}
	var invName, invContent string
	var invVersion int
	err = s.DB.DB.QueryRowContext(ctx, `SELECT name,content,version FROM inventories WHERE id=?`, inventoryID).Scan(&invName, &invContent, &invVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("inventory not found")
	}
	if err != nil {
		return "", err
	}
	doc, err := inventory.ParseYAML([]byte(invContent))
	if err != nil {
		return "", errors.New("inventory is invalid: " + err.Error())
	}
	targets, err := inventory.ResolveTargets(doc, pattern)
	if err != nil {
		return "", err
	}
	if len(targets) == 0 {
		return "", errors.New("target selection resolves to no hosts")
	}
	var envStatus, ansibleVersion, runnerVersion, pythonVersion, envName string
	err = s.DB.DB.QueryRowContext(ctx, `SELECT e.status,e.ansible_version,e.runner_version,p.version,e.name
		FROM environments e JOIN python_versions p ON p.id=e.python_version_id WHERE e.id=?`, envID).
		Scan(&envStatus, &ansibleVersion, &runnerVersion, &pythonVersion, &envName)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("environment not found")
	}
	if err != nil {
		return "", err
	}
	if envStatus != "ready" {
		return "", errors.New("execution environment is not ready")
	}
	commit, err := s.ensureProjectCheckpoint(ctx, t.ProjectID)
	if err != nil {
		return "", err
	}
	var credRefs []map[string]string
	var credIDs []string
	for _, credID := range t.CredentialIDs {
		var name, typ string
		err := s.DB.DB.QueryRowContext(ctx, `SELECT name,type FROM credentials WHERE id=?`, credID).Scan(&name, &typ)
		if err != nil {
			return "", fmt.Errorf("assigned credential %s is missing", credID)
		}
		credRefs = append(credRefs, map[string]string{"id": credID, "name": name, "type": typ})
		credIDs = append(credIDs, credID)
	}
	if credRefs == nil {
		credRefs = []map[string]string{}
	}
	jobID := shared.NewID()
	opts := map[string]any{"check": req.Check, "diff": req.Diff, "verbosity": req.Verbosity,
		"credential_ids": credIDs, "triggered_by": kind}
	optsJSON, _ := json.Marshal(opts)
	refsJSON, _ := json.Marshal(credRefs)
	invSnap, _ := json.Marshal(map[string]any{"version": invVersion, "content": invContent, "name": invName, "format": "yaml"})
	envSnap, _ := json.Marshal(map[string]any{"id": envID, "name": envName, "python_version": pythonVersion,
		"ansible_version": ansibleVersion, "runner_version": runnerVersion})
	extraJSON, _ := json.Marshal(extraVars)
	targetsJSON, _ := json.Marshal(targets)
	job := executor.Job{
		ID: jobID, Name: t.Name, Kind: kind, TemplateID: t.ID, ScheduleID: scheduleID,
		ProjectID: t.ProjectID, PlaybookID: t.PlaybookID, InventoryID: inventoryID, EnvironmentID: envID,
		CreatedBy: actor.ID, CreatedByName: actor.Username, Priority: req.Priority, TimeoutSeconds: t.TimeoutSeconds,
		ProjectCommit: commit, PlaybookEntrypoint: t.PlaybookEntrypoint, InventoryVersion: invVersion,
		TargetPattern: pattern, TargetsJSON: string(targetsJSON), ExtraVarsJSON: string(extraJSON),
		OptionsJSON: string(optsJSON), EnvironmentSnapshot: string(envSnap), InventorySnapshot: string(invSnap),
		CredentialRefs: string(refsJSON),
	}
	if err := s.Exec.Enqueue(ctx, job); err != nil {
		return "", err
	}
	_ = s.DB.Audit(ctx, actor.ID, actor.Username, "job.start", "job", jobID, "template="+t.ID+", kind="+kind)
	return jobID, nil
}

func (s *Server) handleRunTemplate(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	t, err := s.loadTemplate(r.Context(), r.PathValue("id"))
	if err != nil {
		notFound(w, err.Error())
		return
	}
	if !s.canAccessTemplate(r.Context(), u, t.ID, "run") {
		forbidden(w)
		return
	}
	var req templateRunRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	jobID, err := s.createTemplateJob(r.Context(), t, u, req, "template", "")
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	j, _ := s.loadJobView(r.Context(), jobID)
	j.CanCancel = s.canCancelJob(r.Context(), u, j)
	writeJSON(w, http.StatusCreated, j)
}

type directRunRequest struct {
	Name           string         `json:"name"`
	ProjectID      string         `json:"project_id"`
	PlaybookID     string         `json:"playbook_id"`
	InventoryID    string         `json:"inventory_id"`
	EnvironmentID  string         `json:"environment_id"`
	TargetHosts    string         `json:"target_hosts"`
	TargetGroups   []string       `json:"target_groups"`
	ExtraVars      map[string]any `json:"extra_vars"`
	CredentialIDs  []string       `json:"credential_ids"`
	Check          bool           `json:"check"`
	Diff           bool           `json:"diff"`
	Verbosity      int            `json:"verbosity"`
	TimeoutSeconds int            `json:"timeout_seconds"`
	Priority       int            `json:"priority"`
}

func (s *Server) handleDirectRun(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var req directRunRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Verbosity < 0 || req.Verbosity > 5 {
		badRequest(w, "verbosity must be between 0 and 5")
		return
	}
	if req.TimeoutSeconds == 0 {
		req.TimeoutSeconds = s.Cfg.Execution.DefaultTimeoutSeconds
	}
	if req.TimeoutSeconds < 10 || req.TimeoutSeconds > 86400 {
		badRequest(w, "timeout must be between 10 and 86400 seconds")
		return
	}
	if req.Priority < -100 || req.Priority > 100 {
		badRequest(w, "priority must be between -100 and 100")
		return
	}
	var projectID, entrypoint, playbookName string
	err := s.DB.DB.QueryRowContext(r.Context(), `SELECT project_id,entrypoint,name FROM playbooks WHERE id=?`, req.PlaybookID).Scan(&projectID, &entrypoint, &playbookName)
	if errors.Is(err, sql.ErrNoRows) {
		badRequest(w, "playbook not found")
		return
	}
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	if projectID != req.ProjectID {
		badRequest(w, "playbook does not belong to project")
		return
	}
	pattern := strings.TrimSpace(req.TargetHosts)
	if len(req.TargetGroups) > 0 {
		pattern = strings.Join(req.TargetGroups, ",")
		if req.TargetHosts != "" && req.TargetHosts != "all" {
			pattern += "," + req.TargetHosts
		}
	}
	if pattern == "" {
		pattern = "all"
	}
	var invName, invContent string
	var invVersion int
	err = s.DB.DB.QueryRowContext(r.Context(), `SELECT name,content,version FROM inventories WHERE id=?`, req.InventoryID).Scan(&invName, &invContent, &invVersion)
	if errors.Is(err, sql.ErrNoRows) {
		badRequest(w, "inventory not found")
		return
	}
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	doc, err := inventory.ParseYAML([]byte(invContent))
	if err != nil {
		badRequest(w, "inventory is invalid: "+err.Error())
		return
	}
	targets, err := inventory.ResolveTargets(doc, pattern)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	if len(targets) == 0 {
		badRequest(w, "target selection resolves to no hosts")
		return
	}
	var envStatus, ansibleVersion, runnerVersion, pythonVersion, envName string
	err = s.DB.DB.QueryRowContext(r.Context(), `SELECT e.status,e.ansible_version,e.runner_version,p.version,e.name
		FROM environments e JOIN python_versions p ON p.id=e.python_version_id WHERE e.id=?`, req.EnvironmentID).
		Scan(&envStatus, &ansibleVersion, &runnerVersion, &pythonVersion, &envName)
	if errors.Is(err, sql.ErrNoRows) {
		badRequest(w, "environment not found")
		return
	}
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	if envStatus != "ready" {
		badRequest(w, "execution environment is not ready")
		return
	}
	commit, err := s.ensureProjectCheckpoint(r.Context(), projectID)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	if req.ExtraVars == nil {
		req.ExtraVars = map[string]any{}
	}
	extraJSON, err := json.Marshal(req.ExtraVars)
	if err != nil || len(extraJSON) > 1<<20 {
		badRequest(w, "extra_vars must be valid JSON and at most 1 MB")
		return
	}
	var credRefs []map[string]string
	seen := map[string]bool{}
	for _, credID := range req.CredentialIDs {
		if credID == "" || seen[credID] {
			continue
		}
		seen[credID] = true
		var name, typ string
		if err := s.DB.DB.QueryRowContext(r.Context(), `SELECT name,type FROM credentials WHERE id=?`, credID).Scan(&name, &typ); err != nil {
			badRequest(w, "credential not found: "+credID)
			return
		}
		credRefs = append(credRefs, map[string]string{"id": credID, "name": name, "type": typ})
	}
	if credRefs == nil {
		credRefs = []map[string]string{}
	}
	jobID := shared.NewID()
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = playbookName
	}
	opts := map[string]any{"check": req.Check, "diff": req.Diff, "verbosity": req.Verbosity,
		"credential_ids": req.CredentialIDs, "triggered_by": "direct"}
	optsJSON, _ := json.Marshal(opts)
	refsJSON, _ := json.Marshal(credRefs)
	invSnap, _ := json.Marshal(map[string]any{"version": invVersion, "content": invContent, "name": invName, "format": "yaml"})
	envSnap, _ := json.Marshal(map[string]any{"id": req.EnvironmentID, "name": envName, "python_version": pythonVersion,
		"ansible_version": ansibleVersion, "runner_version": runnerVersion})
	targetsJSON, _ := json.Marshal(targets)
	if err := s.Exec.Enqueue(r.Context(), executor.Job{
		ID: jobID, Name: name, Kind: "direct", ProjectID: projectID, PlaybookID: req.PlaybookID,
		InventoryID: req.InventoryID, EnvironmentID: req.EnvironmentID, CreatedBy: u.ID, CreatedByName: u.Username,
		Priority: req.Priority, TimeoutSeconds: req.TimeoutSeconds, ProjectCommit: commit, PlaybookEntrypoint: entrypoint,
		InventoryVersion: invVersion, TargetPattern: pattern, TargetsJSON: string(targetsJSON),
		ExtraVarsJSON: string(extraJSON), OptionsJSON: string(optsJSON), EnvironmentSnapshot: string(envSnap),
		InventorySnapshot: string(invSnap), CredentialRefs: string(refsJSON),
	}); err != nil {
		internalError(w, s.Log, err)
		return
	}
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "job.start", "job", jobID, "direct run of "+entrypoint)
	j, _ := s.loadJobView(r.Context(), jobID)
	j.CanCancel = true
	writeJSON(w, http.StatusCreated, j)
}
