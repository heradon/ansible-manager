package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"ansible-manager/internal/inventory"
	"ansible-manager/internal/scheduler"
	"ansible-manager/internal/shared"
)

type scheduleOptions struct {
	Check         bool     `json:"check"`
	Diff          bool     `json:"diff"`
	Verbosity     int      `json:"verbosity"`
	Priority      int      `json:"priority"`
	InventoryID   string   `json:"inventory_id"`
	EnvironmentID string   `json:"environment_id"`
	TargetHosts   string   `json:"target_hosts"`
	TargetGroups  []string `json:"target_groups"`
}

func (s *Server) scheduleVisible(u User, sch scheduler.Schedule) bool {
	return u.Role == "admin" || sch.CreatedBy == u.ID
}

func (s *Server) canManageSchedule(ctx context.Context, u User, sch scheduler.Schedule) bool {
	if u.Role == "admin" {
		return true
	}
	if sch.CreatedBy != u.ID || u.Role == "viewer" {
		return false
	}
	return s.canAccessTemplate(ctx, u, sch.TemplateID, "schedule")
}

func (s *Server) handleListSchedules(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if u.Role == "viewer" {
		forbidden(w)
		return
	}
	where := ""
	args := []any{}
	if u.Role != "admin" {
		where = "s.created_by=?"
		args = append(args, u.ID)
	}
	items, err := scheduler.List(r.Context(), s.DB, where, args...)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleGetSchedule(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	sch, err := scheduler.Load(r.Context(), s.DB, r.PathValue("id"))
	if err != nil {
		notFound(w, err.Error())
		return
	}
	if !s.scheduleVisible(u, sch) {
		forbidden(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"schedule": sch, "can_manage": s.canManageSchedule(r.Context(), u, sch)})
}

type scheduleRequest struct {
	Name             string          `json:"name"`
	TemplateID       string          `json:"template_id"`
	Enabled          bool            `json:"enabled"`
	ScheduleType     string          `json:"schedule_type"`
	Cron             string          `json:"cron"`
	Timezone         string          `json:"timezone"`
	RunAt            string          `json:"run_at"`
	RetryEnabled     bool            `json:"retry_enabled"`
	RetryMax         int             `json:"retry_max"`
	RetryWaitSeconds int             `json:"retry_wait_seconds"`
	Params           map[string]any  `json:"params"`
	Options          scheduleOptions `json:"options"`
}

func validateRetry(req scheduleRequest) error {
	if !req.RetryEnabled {
		return nil
	}
	if req.RetryMax < 1 || req.RetryMax > 10 {
		return errors.New("retry_max must be between 1 and 10 when retries are enabled")
	}
	if req.RetryWaitSeconds < 10 || req.RetryWaitSeconds > 86400 {
		return errors.New("retry_wait_seconds must be between 10 and 86400")
	}
	return nil
}

func (s *Server) validateScheduleRun(ctx context.Context, t JobTemplate, params map[string]any, opt scheduleOptions) error {
	if _, err := buildExtraVars(t, params); err != nil {
		return err
	}
	if opt.Check && !t.AllowCheckMode {
		return errors.New("check mode is not allowed for this template")
	}
	if opt.Diff && !t.AllowDiffMode {
		return errors.New("diff mode is not allowed for this template")
	}
	if opt.Verbosity < 0 || opt.Verbosity > 5 {
		return errors.New("verbosity must be between 0 and 5")
	}
	if opt.InventoryID != "" && opt.InventoryID != t.InventoryID && !t.AllowInventoryOverride {
		return errors.New("inventory override is not allowed for this template")
	}
	if opt.EnvironmentID != "" && opt.EnvironmentID != t.EnvironmentID && !t.AllowEnvironmentOverride {
		return errors.New("environment override is not allowed for this template")
	}
	inventoryID := t.InventoryID
	if opt.InventoryID != "" {
		inventoryID = opt.InventoryID
	}
	if inventoryID == "" {
		return errors.New("template has no inventory")
	}
	if opt.EnvironmentID != "" {
		var st string
		if err := s.DB.DB.QueryRowContext(ctx, `SELECT status FROM environments WHERE id=?`, opt.EnvironmentID).Scan(&st); err != nil || st != "ready" {
			return errors.New("selected environment is not ready")
		}
	}
	if opt.TargetHosts != "" || len(opt.TargetGroups) > 0 {
		if !t.AllowTargetOverride {
			return errors.New("target override is not allowed for this template")
		}
	}
	pattern := t.defaultPattern()
	if opt.TargetHosts != "" || len(opt.TargetGroups) > 0 {
		pattern = opt.TargetHosts
		if len(opt.TargetGroups) > 0 {
			pattern = strings.Join(opt.TargetGroups, ",")
			if opt.TargetHosts != "" && opt.TargetHosts != "all" {
				pattern += "," + opt.TargetHosts
			}
		}
	}
	var content string
	if err := s.DB.DB.QueryRowContext(ctx, `SELECT content FROM inventories WHERE id=?`, inventoryID).Scan(&content); err != nil {
		return errors.New("inventory not found")
	}
	doc, err := inventory.ParseYAML([]byte(content))
	if err != nil {
		return errors.New("inventory is invalid")
	}
	targets, err := inventory.ResolveTargets(doc, pattern)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return errors.New("target selection resolves to no hosts")
	}
	return nil
}

func (s *Server) handleCreateSchedule(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if u.Role == "viewer" {
		forbidden(w)
		return
	}
	var req scheduleRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 120 {
		badRequest(w, "schedule name is required (max 120 characters)")
		return
	}
	t, err := s.loadTemplate(r.Context(), req.TemplateID)
	if err != nil {
		badRequest(w, "job template not found")
		return
	}
	if !s.canAccessTemplate(r.Context(), u, t.ID, "schedule") {
		forbidden(w)
		return
	}
	if !s.canAccessTemplate(r.Context(), u, t.ID, "run") {
		forbidden(w)
		return
	}
	if req.ScheduleType == "" {
		req.ScheduleType = "cron"
	}
	if req.Timezone == "" {
		req.Timezone = s.Cfg.Timezone
	}
	if err := validateRetry(req); err != nil {
		badRequest(w, err.Error())
		return
	}
	if req.Options.Priority != 0 && u.Role != "admin" {
		forbidden(w)
		return
	}
	if req.Options.Priority < -100 || req.Options.Priority > 100 {
		badRequest(w, "priority must be between -100 and 100")
		return
	}
	now := time.Now().UTC()
	next, err := scheduler.ComputeNext(req.ScheduleType, req.Cron, req.Timezone, req.RunAt, now)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	if err := s.validateScheduleRun(r.Context(), t, req.Params, req.Options); err != nil {
		badRequest(w, err.Error())
		return
	}
	paramsJSON, _ := json.Marshal(req.Params)
	optionsJSON, _ := json.Marshal(req.Options)
	if req.Params == nil {
		paramsJSON = []byte("{}")
	}
	id := shared.NewID()
	ts := shared.Now()
	nextStr := ""
	if req.Enabled {
		nextStr = shared.FormatTime(next)
	}
	_, err = s.DB.DB.ExecContext(r.Context(), `INSERT INTO schedules(id,name,template_id,created_by,enabled,schedule_type,cron,timezone,run_at,
		next_run_at,retry_enabled,retry_max,retry_wait_seconds,params_json,options_json,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, req.Name, t.ID, u.ID, boolInt(req.Enabled), req.ScheduleType,
		req.Cron, req.Timezone, req.RunAt, nextStr, boolInt(req.RetryEnabled), req.RetryMax, req.RetryWaitSeconds,
		string(paramsJSON), string(optionsJSON), ts, ts)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "schedule.create", "schedule", id, "template="+t.ID+", name="+req.Name)
	sch, _ := scheduler.Load(r.Context(), s.DB, id)
	writeJSON(w, http.StatusCreated, map[string]any{"schedule": sch})
}

func (s *Server) handleUpdateSchedule(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	id := r.PathValue("id")
	existing, err := scheduler.Load(r.Context(), s.DB, id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	if !s.canManageSchedule(r.Context(), u, existing) {
		forbidden(w)
		return
	}
	var req scheduleRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 120 {
		badRequest(w, "schedule name is required (max 120 characters)")
		return
	}
	if req.TemplateID == "" {
		req.TemplateID = existing.TemplateID
	}
	t, err := s.loadTemplate(r.Context(), req.TemplateID)
	if err != nil {
		badRequest(w, "job template not found")
		return
	}
	if !s.canAccessTemplate(r.Context(), u, t.ID, "schedule") {
		forbidden(w)
		return
	}
	if req.ScheduleType == "" {
		req.ScheduleType = "cron"
	}
	if req.Timezone == "" {
		req.Timezone = s.Cfg.Timezone
	}
	if err := validateRetry(req); err != nil {
		badRequest(w, err.Error())
		return
	}
	if req.Options.Priority != 0 && u.Role != "admin" {
		forbidden(w)
		return
	}
	if req.Options.Priority < -100 || req.Options.Priority > 100 {
		badRequest(w, "priority must be between -100 and 100")
		return
	}
	now := time.Now().UTC()
	next, err := scheduler.ComputeNext(req.ScheduleType, req.Cron, req.Timezone, req.RunAt, now)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	if err := s.validateScheduleRun(r.Context(), t, req.Params, req.Options); err != nil {
		badRequest(w, err.Error())
		return
	}
	paramsJSON, _ := json.Marshal(req.Params)
	optionsJSON, _ := json.Marshal(req.Options)
	if req.Params == nil {
		paramsJSON = []byte("{}")
	}
	nextStr := ""
	if req.Enabled {
		nextStr = shared.FormatTime(next)
	}
	_, err = s.DB.DB.ExecContext(r.Context(), `UPDATE schedules SET name=?,template_id=?,enabled=?,schedule_type=?,cron=?,timezone=?,run_at=?,
		next_run_at=?,retry_enabled=?,retry_max=?,retry_wait_seconds=?,retry_count=0,retry_pending_at='',params_json=?,options_json=?,updated_at=?
		WHERE id=?`, req.Name, t.ID, boolInt(req.Enabled), req.ScheduleType, req.Cron, req.Timezone, req.RunAt, nextStr,
		boolInt(req.RetryEnabled), req.RetryMax, req.RetryWaitSeconds, string(paramsJSON), string(optionsJSON), shared.Now(), id)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "schedule.update", "schedule", id, "name="+req.Name)
	sch, _ := scheduler.Load(r.Context(), s.DB, id)
	writeJSON(w, http.StatusOK, map[string]any{"schedule": sch})
}

func (s *Server) handleDeleteSchedule(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	id := r.PathValue("id")
	sch, err := scheduler.Load(r.Context(), s.DB, id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	if !s.canManageSchedule(r.Context(), u, sch) {
		forbidden(w)
		return
	}
	_, err = s.DB.DB.ExecContext(r.Context(), `DELETE FROM schedules WHERE id=?`, id)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "schedule.delete", "schedule", id, "name="+sch.Name)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// EnqueueScheduledJob is the scheduler callback and re-checks permissions.
func (s *Server) EnqueueScheduledJob(ctx context.Context, sch scheduler.Schedule) (string, error) {
	var username, role string
	var active bool
	if err := s.DB.DB.QueryRowContext(ctx, `SELECT username,role,active FROM users WHERE id=?`, sch.CreatedBy).Scan(&username, &role, &active); err != nil {
		return "", errors.New("schedule owner no longer exists")
	}
	if !active {
		return "", errors.New("schedule owner is disabled")
	}
	actor := User{ID: sch.CreatedBy, Username: username, Role: role, Active: true}
	if role == "viewer" {
		return "", errors.New("schedule owner is a viewer and cannot run jobs")
	}
	t, err := s.loadTemplate(ctx, sch.TemplateID)
	if err != nil {
		return "", fmt.Errorf("job template unavailable: %w", err)
	}
	if !s.canAccessTemplate(ctx, actor, t.ID, "schedule") || !s.canAccessTemplate(ctx, actor, t.ID, "run") {
		return "", errors.New("schedule owner is no longer permitted to run this template")
	}
	var params map[string]any
	var opt scheduleOptions
	_ = json.Unmarshal([]byte(sch.ParamsJSON), &params)
	_ = json.Unmarshal([]byte(sch.OptionsJSON), &opt)
	if params == nil {
		params = map[string]any{}
	}
	req := templateRunRequest{Params: params, InventoryID: opt.InventoryID, EnvironmentID: opt.EnvironmentID,
		TargetHosts: opt.TargetHosts, TargetGroups: opt.TargetGroups, Check: opt.Check, Diff: opt.Diff, Verbosity: opt.Verbosity, Priority: opt.Priority}
	return s.createTemplateJob(ctx, t, actor, req, "scheduled", sch.ID)
}

var _ = sql.ErrNoRows
