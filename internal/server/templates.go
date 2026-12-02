package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"ansible-manager/internal/inventory"
	"ansible-manager/internal/shared"
)

type TemplateParam struct {
	Key              string   `json:"key"`
	Label            string   `json:"label"`
	Type             string   `json:"type"`
	Required         bool     `json:"required"`
	OperatorEditable bool     `json:"operator_editable"`
	Default          any      `json:"default,omitempty"`
	Options          []string `json:"options,omitempty"`
	Description      string   `json:"description,omitempty"`
	ExtraVar         string   `json:"extra_var,omitempty"`
}

type JobTemplate struct {
	ID                       string          `json:"id"`
	Name                     string          `json:"name"`
	Description              string          `json:"description"`
	Category                 string          `json:"category"`
	ProjectID                string          `json:"project_id"`
	ProjectName              string          `json:"project_name"`
	PlaybookID               string          `json:"playbook_id"`
	PlaybookName             string          `json:"playbook_name"`
	PlaybookEntrypoint       string          `json:"playbook_entrypoint"`
	InventoryID              string          `json:"inventory_id,omitempty"`
	InventoryName            string          `json:"inventory_name,omitempty"`
	EnvironmentID            string          `json:"environment_id,omitempty"`
	EnvironmentName          string          `json:"environment_name,omitempty"`
	CredentialIDs            []string        `json:"credential_ids"`
	Params                   []TemplateParam `json:"params"`
	TargetHosts              string          `json:"target_hosts"`
	TargetGroups             []string        `json:"target_groups"`
	AllowInventoryOverride   bool            `json:"allow_inventory_override"`
	AllowTargetOverride      bool            `json:"allow_target_override"`
	AllowCheckMode           bool            `json:"allow_check_mode"`
	AllowDiffMode            bool            `json:"allow_diff_mode"`
	AllowVerbosity           bool            `json:"allow_verbosity"`
	AllowEnvironmentOverride bool            `json:"allow_environment_override"`
	DefaultVerbosity         int             `json:"default_verbosity"`
	TimeoutSeconds           int             `json:"timeout_seconds"`
	Instructions             string          `json:"instructions"`
	CreatedBy                string          `json:"created_by,omitempty"`
	CreatedAt                string          `json:"created_at"`
	UpdatedAt                string          `json:"updated_at"`
	Favorite                 bool            `json:"favorite"`
	CanRun                   bool            `json:"can_run"`
	CanSchedule              bool            `json:"can_schedule"`
	CanCancel                bool            `json:"can_cancel"`
}

var ansibleVarRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

func validateParams(params []TemplateParam) error {
	if len(params) > 50 {
		return errors.New("a template can define at most 50 parameters")
	}
	seen := map[string]bool{}
	for i := range params {
		p := &params[i]
		p.Key = strings.TrimSpace(p.Key)
		if !ansibleVarRe.MatchString(p.Key) {
			return fmt.Errorf("parameter key %q is not a valid Ansible variable name", p.Key)
		}
		if seen[p.Key] {
			return fmt.Errorf("duplicate parameter key %q", p.Key)
		}
		seen[p.Key] = true
		if strings.TrimSpace(p.Label) == "" {
			return fmt.Errorf("parameter %q needs a label", p.Key)
		}
		if p.ExtraVar == "" {
			p.ExtraVar = p.Key
		}
		if !ansibleVarRe.MatchString(p.ExtraVar) {
			return fmt.Errorf("parameter %q has an invalid extra variable name", p.Key)
		}
		switch p.Type {
		case "text", "textarea", "number", "checkbox", "select":
		default:
			return fmt.Errorf("parameter %q has unsupported type %q", p.Key, p.Type)
		}
		if p.Type == "select" {
			if len(p.Options) == 0 {
				return fmt.Errorf("select parameter %q needs options", p.Key)
			}
			if p.Default != nil {
				def := fmt.Sprint(p.Default)
				found := false
				for _, o := range p.Options {
					if o == def {
						found = true
					}
				}
				if !found {
					return fmt.Errorf("default value of %q is not one of its options", p.Key)
				}
			}
		}
		if p.Required && !p.OperatorEditable && p.Default == nil {
			return fmt.Errorf("required fixed parameter %q needs a default value", p.Key)
		}
		if p.Default != nil {
			if _, err := validateParamValue(*p, p.Default); err != nil {
				return fmt.Errorf("default value for %q is invalid: %w", p.Key, err)
			}
		}
	}
	return nil
}

const templateSelect = `SELECT t.id,t.name,t.description,t.category,t.project_id,p.name,t.playbook_id,pb.name,pb.entrypoint,
	COALESCE(t.inventory_id,''),COALESCE(i.name,''),COALESCE(t.environment_id,''),COALESCE(e.name,''),
	t.credential_ids_json,t.params_json,t.target_hosts,t.target_groups_json,t.allow_inventory_override,
	t.allow_target_override,t.allow_check_mode,t.allow_diff_mode,t.allow_verbosity,t.allow_environment_override,
	t.default_verbosity,t.timeout_seconds,t.instructions,COALESCE(t.created_by,''),t.created_at,t.updated_at
	FROM job_templates t JOIN projects p ON p.id=t.project_id JOIN playbooks pb ON pb.id=t.playbook_id
	LEFT JOIN inventories i ON i.id=t.inventory_id LEFT JOIN environments e ON e.id=t.environment_id`

func scanTemplate(row interface{ Scan(...any) error }) (JobTemplate, error) {
	var t JobTemplate
	var creds, params, groups string
	err := row.Scan(&t.ID, &t.Name, &t.Description, &t.Category, &t.ProjectID, &t.ProjectName, &t.PlaybookID, &t.PlaybookName,
		&t.PlaybookEntrypoint, &t.InventoryID, &t.InventoryName, &t.EnvironmentID, &t.EnvironmentName,
		&creds, &params, &t.TargetHosts, &groups, &t.AllowInventoryOverride, &t.AllowTargetOverride,
		&t.AllowCheckMode, &t.AllowDiffMode, &t.AllowVerbosity, &t.AllowEnvironmentOverride,
		&t.DefaultVerbosity, &t.TimeoutSeconds, &t.Instructions, &t.CreatedBy, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		return t, err
	}
	t.CredentialIDs = []string{}
	t.Params = []TemplateParam{}
	t.TargetGroups = []string{}
	_ = shared.DecodeJSON(creds, &t.CredentialIDs)
	_ = shared.DecodeJSON(params, &t.Params)
	_ = shared.DecodeJSON(groups, &t.TargetGroups)
	if t.CredentialIDs == nil {
		t.CredentialIDs = []string{}
	}
	if t.Params == nil {
		t.Params = []TemplateParam{}
	}
	if t.TargetGroups == nil {
		t.TargetGroups = []string{}
	}
	return t, nil
}

func (s *Server) canAccessTemplate(ctx context.Context, u User, templateID, capability string) bool {
	if u.Role == "admin" {
		return true
	}
	var view, run, schedule, cancel bool
	err := s.DB.DB.QueryRowContext(ctx, `SELECT can_view,can_run,can_schedule,can_cancel FROM template_permissions WHERE template_id=? AND user_id=?`, templateID, u.ID).
		Scan(&view, &run, &schedule, &cancel)
	if err != nil {
		return false
	}
	switch capability {
	case "view":
		return view
	case "run":
		return view && run
	case "schedule":
		return view && schedule
	case "cancel":
		return view && cancel
	}
	return false
}

func (s *Server) loadTemplate(ctx context.Context, id string) (JobTemplate, error) {
	row := s.DB.DB.QueryRowContext(ctx, templateSelect+` WHERE t.id=?`, id)
	t, err := scanTemplate(row)
	if errors.Is(err, sql.ErrNoRows) {
		return t, errors.New("job template not found")
	}
	return t, err
}

func (s *Server) decorateTemplate(ctx context.Context, u User, t *JobTemplate) {
	t.Favorite = false
	_ = s.DB.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM favorites WHERE user_id=? AND template_id=?`, u.ID, t.ID).Scan(&t.Favorite)
	if u.Role == "admin" {
		t.CanRun, t.CanSchedule, t.CanCancel = true, true, true
	} else {
		_ = s.DB.DB.QueryRowContext(ctx, `SELECT can_view,can_run,can_schedule,can_cancel FROM template_permissions WHERE template_id=? AND user_id=?`, t.ID, u.ID).
			Scan(new(bool), &t.CanRun, &t.CanSchedule, &t.CanCancel)
	}
}

func (s *Server) handleListTemplates(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	page, size, offset := pageParams(r)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	category := strings.TrimSpace(r.URL.Query().Get("category"))
	favorite := r.URL.Query().Get("favorite") == "true"
	where := []string{}
	args := []any{}
	if u.Role != "admin" {
		where = append(where, `EXISTS (SELECT 1 FROM template_permissions tp WHERE tp.template_id=t.id AND tp.user_id=? AND tp.can_view=1)`)
		args = append(args, u.ID)
	}
	if q != "" {
		where = append(where, `(t.name LIKE ? OR t.description LIKE ? OR t.category LIKE ? OR p.name LIKE ? OR pb.name LIKE ?)`)
		like := "%" + q + "%"
		args = append(args, like, like, like, like, like)
	}
	if category != "" {
		where = append(where, `t.category=?`)
		args = append(args, category)
	}
	if favorite {
		where = append(where, `EXISTS (SELECT 1 FROM favorites f WHERE f.template_id=t.id AND f.user_id=?)`)
		args = append(args, u.ID)
	}
	clause := "1=1"
	if len(where) > 0 {
		clause = strings.Join(where, " AND ")
	}
	var total int
	countQuery := `SELECT COUNT(1) FROM job_templates t JOIN projects p ON p.id=t.project_id JOIN playbooks pb ON pb.id=t.playbook_id WHERE ` + clause
	if err := s.DB.DB.QueryRowContext(r.Context(), countQuery, args...).Scan(&total); err != nil {
		internalError(w, s.Log, err)
		return
	}
	queryArgs := append(append([]any{}, args...), size, offset)
	rows, err := s.DB.DB.QueryContext(r.Context(), `SELECT t.id FROM job_templates t JOIN projects p ON p.id=t.project_id JOIN playbooks pb ON pb.id=t.playbook_id
		WHERE `+clause+` ORDER BY t.category COLLATE NOCASE, t.name COLLATE NOCASE LIMIT ? OFFSET ?`, queryArgs...)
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
	items := []JobTemplate{}
	for _, id := range ids {
		t, err := s.loadTemplate(r.Context(), id)
		if err != nil {
			continue
		}
		s.decorateTemplate(r.Context(), u, &t)
		items = append(items, t)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "page": page, "page_size": pageSizeOrDefault(size)})
}

func pageSizeOrDefault(size int) int {
	if size <= 0 {
		return 25
	}
	return size
}

func (s *Server) handleGetTemplate(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	t, err := s.loadTemplate(r.Context(), r.PathValue("id"))
	if err != nil {
		notFound(w, err.Error())
		return
	}
	if !s.canAccessTemplate(r.Context(), u, t.ID, "view") {
		forbidden(w)
		return
	}
	s.decorateTemplate(r.Context(), u, &t)
	resp := map[string]any{"template": t}
	if u.Role == "admin" {
		creds, err := s.templateCredentials(r.Context(), t)
		if err == nil {
			resp["credentials"] = creds
		}
		perms, _ := s.getTemplatePermissions(r.Context(), t.ID)
		resp["permissions"] = perms
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) templateCredentials(ctx context.Context, t JobTemplate) ([]map[string]any, error) {
	out := []map[string]any{}
	for _, id := range t.CredentialIDs {
		var name, typ string
		err := s.DB.DB.QueryRowContext(ctx, `SELECT name,type FROM credentials WHERE id=?`, id).Scan(&name, &typ)
		if err != nil {
			continue
		}
		out = append(out, map[string]any{"id": id, "name": name, "type": typ})
	}
	return out, nil
}

type templateRequest struct {
	Name                     string          `json:"name"`
	Description              string          `json:"description"`
	Category                 string          `json:"category"`
	ProjectID                string          `json:"project_id"`
	PlaybookID               string          `json:"playbook_id"`
	InventoryID              string          `json:"inventory_id"`
	EnvironmentID            string          `json:"environment_id"`
	CredentialIDs            []string        `json:"credential_ids"`
	Params                   []TemplateParam `json:"params"`
	TargetHosts              string          `json:"target_hosts"`
	TargetGroups             []string        `json:"target_groups"`
	AllowInventoryOverride   bool            `json:"allow_inventory_override"`
	AllowTargetOverride      bool            `json:"allow_target_override"`
	AllowCheckMode           bool            `json:"allow_check_mode"`
	AllowDiffMode            bool            `json:"allow_diff_mode"`
	AllowVerbosity           bool            `json:"allow_verbosity"`
	AllowEnvironmentOverride bool            `json:"allow_environment_override"`
	DefaultVerbosity         int             `json:"default_verbosity"`
	TimeoutSeconds           int             `json:"timeout_seconds"`
	Instructions             string          `json:"instructions"`
}

func (s *Server) validateTemplateRequest(ctx context.Context, req *templateRequest) error {
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 120 {
		return errors.New("template name is required (max 120 characters)")
	}
	if req.Category == "" {
		req.Category = "General"
	}
	if len(req.Category) > 80 {
		return errors.New("category is too long")
	}
	var projectID, entrypoint string
	err := s.DB.DB.QueryRowContext(ctx, `SELECT project_id,entrypoint FROM playbooks WHERE id=?`, req.PlaybookID).Scan(&projectID, &entrypoint)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("playbook not found")
	}
	if err != nil {
		return err
	}
	if projectID != req.ProjectID {
		return errors.New("playbook does not belong to the selected project")
	}
	if req.InventoryID != "" {
		var n int
		if err := s.DB.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM inventories WHERE id=?`, req.InventoryID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return errors.New("inventory not found")
		}
	}
	if req.EnvironmentID != "" {
		var status string
		err := s.DB.DB.QueryRowContext(ctx, `SELECT status FROM environments WHERE id=?`, req.EnvironmentID).Scan(&status)
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("environment not found")
		}
		if err != nil {
			return err
		}
		if status != "ready" {
			return errors.New("selected execution environment is not ready")
		}
	}
	seen := map[string]bool{}
	for _, id := range req.CredentialIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		var n int
		if err := s.DB.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM credentials WHERE id=?`, id).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("credential %s not found", id)
		}
	}
	if err := validateParams(req.Params); err != nil {
		return err
	}
	if req.TargetHosts == "" {
		req.TargetHosts = "all"
	}
	if req.TimeoutSeconds == 0 {
		req.TimeoutSeconds = s.Cfg.Execution.DefaultTimeoutSeconds
	}
	if req.TimeoutSeconds < 10 || req.TimeoutSeconds > 86400 {
		return errors.New("timeout must be between 10 and 86400 seconds")
	}
	if req.DefaultVerbosity < 0 || req.DefaultVerbosity > 5 {
		return errors.New("verbosity must be between 0 and 5")
	}
	if req.InventoryID != "" {
		var content string
		if err := s.DB.DB.QueryRowContext(ctx, `SELECT content FROM inventories WHERE id=?`, req.InventoryID).Scan(&content); err != nil {
			return err
		}
		doc, err := inventory.ParseYAML([]byte(content))
		if err != nil {
			return errors.New("inventory is invalid")
		}
		pattern := req.TargetHosts
		if len(req.TargetGroups) > 0 {
			pattern = strings.Join(req.TargetGroups, ",")
			if req.TargetHosts != "" && req.TargetHosts != "all" {
				pattern += "," + req.TargetHosts
			}
		}
		if _, err := inventory.ResolveTargets(doc, pattern); err != nil {
			return fmt.Errorf("default target selection is invalid: %w", err)
		}
	}
	return nil
}

func (s *Server) handleCreateTemplate(w http.ResponseWriter, r *http.Request) {
	var req templateRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.validateTemplateRequest(r.Context(), &req); err != nil {
		badRequest(w, err.Error())
		return
	}
	credsJSON, _ := json.Marshal(req.CredentialIDs)
	paramsJSON, _ := json.Marshal(req.Params)
	groupsJSON, _ := json.Marshal(req.TargetGroups)
	var inv, env any
	if req.InventoryID != "" {
		inv = req.InventoryID
	}
	if req.EnvironmentID != "" {
		env = req.EnvironmentID
	}
	u := currentUser(r)
	id := shared.NewID()
	now := shared.Now()
	_, err := s.DB.DB.ExecContext(r.Context(), `INSERT INTO job_templates(id,name,description,category,project_id,playbook_id,inventory_id,environment_id,
		credential_ids_json,params_json,target_hosts,target_groups_json,allow_inventory_override,allow_target_override,allow_check_mode,
		allow_diff_mode,allow_verbosity,allow_environment_override,default_verbosity,timeout_seconds,instructions,created_by,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, req.Name, req.Description, req.Category, req.ProjectID, req.PlaybookID, inv, env, string(credsJSON), string(paramsJSON),
		req.TargetHosts, string(groupsJSON), boolInt(req.AllowInventoryOverride), boolInt(req.AllowTargetOverride),
		boolInt(req.AllowCheckMode), boolInt(req.AllowDiffMode), boolInt(req.AllowVerbosity), boolInt(req.AllowEnvironmentOverride),
		req.DefaultVerbosity, req.TimeoutSeconds, req.Instructions, u.ID, now, now)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "template.create", "job_template", id, "name="+req.Name)
	t, _ := s.loadTemplate(r.Context(), id)
	s.decorateTemplate(r.Context(), u, &t)
	writeJSON(w, http.StatusCreated, t)
}

func (s *Server) handleUpdateTemplate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req templateRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.validateTemplateRequest(r.Context(), &req); err != nil {
		badRequest(w, err.Error())
		return
	}
	credsJSON, _ := json.Marshal(req.CredentialIDs)
	paramsJSON, _ := json.Marshal(req.Params)
	groupsJSON, _ := json.Marshal(req.TargetGroups)
	var inv, env any
	if req.InventoryID != "" {
		inv = req.InventoryID
	}
	if req.EnvironmentID != "" {
		env = req.EnvironmentID
	}
	res, err := s.DB.DB.ExecContext(r.Context(), `UPDATE job_templates SET name=?,description=?,category=?,project_id=?,playbook_id=?,inventory_id=?,environment_id=?,
		credential_ids_json=?,params_json=?,target_hosts=?,target_groups_json=?,allow_inventory_override=?,allow_target_override=?,
		allow_check_mode=?,allow_diff_mode=?,allow_verbosity=?,allow_environment_override=?,default_verbosity=?,timeout_seconds=?,
		instructions=?,updated_at=? WHERE id=?`,
		req.Name, req.Description, req.Category, req.ProjectID, req.PlaybookID, inv, env, string(credsJSON), string(paramsJSON),
		req.TargetHosts, string(groupsJSON), boolInt(req.AllowInventoryOverride), boolInt(req.AllowTargetOverride),
		boolInt(req.AllowCheckMode), boolInt(req.AllowDiffMode), boolInt(req.AllowVerbosity), boolInt(req.AllowEnvironmentOverride),
		req.DefaultVerbosity, req.TimeoutSeconds, req.Instructions, shared.Now(), id)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		notFound(w, "job template not found")
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "template.update", "job_template", id, "name="+req.Name)
	t, _ := s.loadTemplate(r.Context(), id)
	s.decorateTemplate(r.Context(), u, &t)
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleDeleteTemplate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, err := s.loadTemplate(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	_, err = s.DB.DB.ExecContext(r.Context(), `DELETE FROM job_templates WHERE id=?`, id)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "template.delete", "job_template", id, "name="+t.Name)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type TemplatePermission struct {
	UserID      string `json:"user_id"`
	Username    string `json:"username"`
	CanView     bool   `json:"can_view"`
	CanRun      bool   `json:"can_run"`
	CanSchedule bool   `json:"can_schedule"`
	CanCancel   bool   `json:"can_cancel"`
}

func (s *Server) getTemplatePermissions(ctx context.Context, templateID string) ([]TemplatePermission, error) {
	rows, err := s.DB.DB.QueryContext(ctx, `SELECT tp.user_id,u.username,tp.can_view,tp.can_run,tp.can_schedule,tp.can_cancel
		FROM template_permissions tp JOIN users u ON u.id=tp.user_id WHERE tp.template_id=? ORDER BY u.username`, templateID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []TemplatePermission{}
	for rows.Next() {
		var p TemplatePermission
		if err := rows.Scan(&p.UserID, &p.Username, &p.CanView, &p.CanRun, &p.CanSchedule, &p.CanCancel); err != nil {
			return nil, err
		}
		items = append(items, p)
	}
	return items, rows.Err()
}

func (s *Server) handleGetTemplatePermissions(w http.ResponseWriter, r *http.Request) {
	items, err := s.getTemplatePermissions(r.Context(), r.PathValue("id"))
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleSetTemplatePermissions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.loadTemplate(r.Context(), id); err != nil {
		notFound(w, err.Error())
		return
	}
	var req struct {
		Items []TemplatePermission `json:"items"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	for i := range req.Items {
		p := &req.Items[i]
		if p.CanRun || p.CanSchedule || p.CanCancel {
			p.CanView = true
		}
		if p.CanSchedule {
			p.CanRun = true
		}
		if p.CanCancel {
			p.CanView = true
		}
		var role string
		err := s.DB.DB.QueryRowContext(r.Context(), `SELECT role FROM users WHERE id=?`, p.UserID).Scan(&role)
		if err != nil {
			badRequest(w, "user not found")
			return
		}
		if role == "admin" {
			badRequest(w, "administrators already have full access and do not need explicit grants")
			return
		}
	}
	err := s.DB.Tx(r.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(r.Context(), `DELETE FROM template_permissions WHERE template_id=?`, id); err != nil {
			return err
		}
		for _, p := range req.Items {
			if !p.CanView {
				continue
			}
			if _, err := tx.ExecContext(r.Context(), `INSERT INTO template_permissions(id,template_id,user_id,can_view,can_run,can_schedule,can_cancel)
				VALUES(?,?,?,?,?,?,?)`, shared.NewID(), id, p.UserID, boolInt(p.CanView), boolInt(p.CanRun), boolInt(p.CanSchedule), boolInt(p.CanCancel)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "template.permissions.update", "job_template", id, fmt.Sprintf("%d grants", len(req.Items)))
	items, _ := s.getTemplatePermissions(r.Context(), id)
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleRunOptions(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	inventories := []map[string]any{}
	rows, err := s.DB.DB.QueryContext(r.Context(), `SELECT id,name,description FROM inventories ORDER BY name COLLATE NOCASE`)
	if err == nil {
		for rows.Next() {
			var id, name, desc string
			if err := rows.Scan(&id, &name, &desc); err == nil {
				inventories = append(inventories, map[string]any{"id": id, "name": name, "description": desc})
			}
		}
		rows.Close()
	}
	environments := []map[string]any{}
	rows, err = s.DB.DB.QueryContext(r.Context(), `SELECT id,name,status,ansible_version FROM environments WHERE status='ready' ORDER BY name COLLATE NOCASE`)
	if err == nil {
		for rows.Next() {
			var id, name, status, ansible string
			if err := rows.Scan(&id, &name, &status, &ansible); err == nil {
				environments = append(environments, map[string]any{"id": id, "name": name, "status": status, "ansible_version": ansible})
			}
		}
		rows.Close()
	}
	_ = u
	writeJSON(w, http.StatusOK, map[string]any{"inventories": inventories, "environments": environments})
}

func (s *Server) handleRunTargets(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	inventoryID := r.URL.Query().Get("inventory_id")
	templateID := r.URL.Query().Get("template_id")
	if inventoryID == "" {
		badRequest(w, "inventory_id is required")
		return
	}
	if u.Role != "admin" {
		if templateID == "" || !s.canAccessTemplate(r.Context(), u, templateID, "view") {
			forbidden(w)
			return
		}
	}
	var content string
	if err := s.DB.DB.QueryRowContext(r.Context(), `SELECT content FROM inventories WHERE id=?`, inventoryID).Scan(&content); err != nil {
		notFound(w, "inventory not found")
		return
	}
	doc, err := inventory.ParseYAML([]byte(content))
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	parsed := doc.Flatten()
	groups := []map[string]any{}
	for name, g := range parsed.Groups {
		if name == "all" {
			continue
		}
		groups = append(groups, map[string]any{"name": name, "parent": g.Parent, "host_count": len(g.Hosts)})
	}
	hosts := []map[string]any{}
	for _, name := range parsed.HostOrder {
		h := parsed.Hosts[name]
		groupsForHost := append([]string{}, h.Groups...)
		hosts = append(hosts, map[string]any{"name": name, "groups": groupsForHost})
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i]["name"].(string) < groups[j]["name"].(string) })
	writeJSON(w, http.StatusOK, map[string]any{"groups": groups, "hosts": hosts})
}

func (s *Server) handleFavorite(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	id := r.PathValue("id")
	if !s.canAccessTemplate(r.Context(), u, id, "view") {
		forbidden(w)
		return
	}
	_, err := s.DB.DB.ExecContext(r.Context(), `INSERT OR IGNORE INTO favorites(user_id,template_id,created_at) VALUES(?,?,?)`, u.ID, id, shared.Now())
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleUnfavorite(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	_, err := s.DB.DB.ExecContext(r.Context(), `DELETE FROM favorites WHERE user_id=? AND template_id=?`, u.ID, r.PathValue("id"))
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleCategories(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	where := ""
	args := []any{}
	if u.Role != "admin" {
		where = ` AND EXISTS (SELECT 1 FROM template_permissions tp WHERE tp.template_id=t.id AND tp.user_id=? AND tp.can_view=1)`
		args = append(args, u.ID)
	}
	rows, err := s.DB.DB.QueryContext(r.Context(), `SELECT category,COUNT(1) FROM job_templates t WHERE 1=1`+where+` GROUP BY category ORDER BY category COLLATE NOCASE`, args...)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var c string
		var n int
		if err := rows.Scan(&c, &n); err != nil {
			internalError(w, s.Log, err)
			return
		}
		items = append(items, map[string]any{"name": c, "count": n})
	}
	sort.Slice(items, func(i, j int) bool { return items[i]["name"].(string) < items[j]["name"].(string) })
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// run request validation helpers -------------------------------------------

func (t JobTemplate) defaultPattern() string {
	if len(t.TargetGroups) > 0 {
		pattern := strings.Join(t.TargetGroups, ",")
		if t.TargetHosts != "" && t.TargetHosts != "all" {
			pattern += "," + t.TargetHosts
		}
		return pattern
	}
	if t.TargetHosts == "" {
		return "all"
	}
	return t.TargetHosts
}

func validateParamValue(p TemplateParam, v any) (any, error) {
	switch p.Type {
	case "text":
		s, ok := v.(string)
		if !ok || len(s) > 10000 {
			return nil, fmt.Errorf("%s must be text (max 10000 characters)", p.Label)
		}
		return s, nil
	case "textarea":
		s, ok := v.(string)
		if !ok || len(s) > 200000 {
			return nil, fmt.Errorf("%s must be text (max 200000 characters)", p.Label)
		}
		return s, nil
	case "number":
		switch n := v.(type) {
		case float64:
			return n, nil
		case json.Number:
			return n.Float64()
		}
		return nil, fmt.Errorf("%s must be a number", p.Label)
	case "checkbox":
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("%s must be a boolean", p.Label)
		}
		return b, nil
	case "select":
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("%s must be one of the allowed options", p.Label)
		}
		for _, o := range p.Options {
			if o == s {
				return s, nil
			}
		}
		return nil, fmt.Errorf("%s must be one of the allowed options", p.Label)
	}
	return nil, fmt.Errorf("unsupported parameter type")
}

func buildExtraVars(t JobTemplate, input map[string]any) (map[string]any, error) {
	out := map[string]any{}
	for _, p := range t.Params {
		value, provided := input[p.Key]
		if provided && !p.OperatorEditable {
			return nil, fmt.Errorf("parameter %q cannot be changed by operators", p.Label)
		}
		if !provided {
			if p.Default != nil {
				value = p.Default
			} else if p.Required {
				return nil, fmt.Errorf("parameter %q is required", p.Label)
			} else {
				continue
			}
		}
		v, err := validateParamValue(p, value)
		if err != nil {
			return nil, err
		}
		name := p.ExtraVar
		if name == "" {
			name = p.Key
		}
		out[name] = v
	}
	for k := range input {
		found := false
		for _, p := range t.Params {
			if p.Key == k {
				found = true
			}
		}
		if !found {
			return nil, fmt.Errorf("unknown parameter %q", k)
		}
	}
	return out, nil
}

var _ = strconv.Itoa
var _ = time.Second
