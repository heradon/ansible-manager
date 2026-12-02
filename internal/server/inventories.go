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
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ansible-manager/internal/credentials"
	"ansible-manager/internal/inventory"
	"ansible-manager/internal/shared"
)

type inventoryView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Format      string `json:"format"`
	Version     int    `json:"version"`
	HostCount   int    `json:"host_count"`
	GroupCount  int    `json:"group_count"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

func inventorySummary(id, name, desc, format, content, created, updated string, version int) inventoryView {
	doc, err := inventory.ParseYAML([]byte(content))
	hosts, groups := 0, 0
	if err == nil {
		p := doc.Flatten()
		hosts = len(p.Hosts)
		groups = len(p.Groups) - 1 // exclude implicit "all"
		if groups < 0 {
			groups = 0
		}
	}
	return inventoryView{ID: id, Name: name, Description: desc, Format: format, Version: version,
		HostCount: hosts, GroupCount: groups, CreatedAt: created, UpdatedAt: updated}
}

func validDisplayName(s string) bool {
	if len(strings.TrimSpace(s)) < 1 || len(s) > 100 {
		return false
	}
	for _, r := range s {
		if !(r == ' ' || r == '.' || r == '_' || r == '-' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')) {
			return false
		}
	}
	return true
}

func parseInventoryContent(content, format string) (*inventory.Document, error) {
	if len(content) > 8<<20 {
		return nil, errors.New("inventory is too large (max 8 MB)")
	}
	switch strings.ToLower(format) {
	case "ini":
		return inventory.ParseINI([]byte(content))
	case "yaml", "yml", "":
		return inventory.ParseYAML([]byte(content))
	default:
		return nil, errors.New("format must be yaml or ini")
	}
}

func (s *Server) handleListInventories(w http.ResponseWriter, r *http.Request) {
	page, size, offset := pageParams(r)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	where := "1=1"
	args := []any{}
	if q != "" {
		where = `(name LIKE ? OR description LIKE ?)`
		like := "%" + q + "%"
		args = append(args, like, like)
	}
	var total int
	if err := s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM inventories WHERE `+where, args...).Scan(&total); err != nil {
		internalError(w, s.Log, err)
		return
	}
	args = append(args, size, offset)
	rows, err := s.DB.DB.QueryContext(r.Context(), `SELECT id,name,description,format,content,version,created_at,updated_at
		FROM inventories WHERE `+where+` ORDER BY name COLLATE NOCASE LIMIT ? OFFSET ?`, args...)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	defer rows.Close()
	items := []inventoryView{}
	for rows.Next() {
		var id, name, desc, format, content, created, updated string
		var version int
		if err := rows.Scan(&id, &name, &desc, &format, &content, &version, &created, &updated); err != nil {
			internalError(w, s.Log, err)
			return
		}
		items = append(items, inventorySummary(id, name, desc, format, content, created, updated, version))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "page": page, "page_size": size})
}

func (s *Server) inventoryContent(ctx context.Context, id string) (inventoryView, string, error) {
	var iv inventoryView
	var content string
	err := s.DB.DB.QueryRowContext(ctx, `SELECT id,name,description,format,content,version,created_at,updated_at FROM inventories WHERE id=?`, id).
		Scan(&iv.ID, &iv.Name, &iv.Description, &iv.Format, &content, &iv.Version, &iv.CreatedAt, &iv.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return iv, "", errors.New("inventory not found")
	}
	if err != nil {
		return iv, "", err
	}
	iv = inventorySummary(iv.ID, iv.Name, iv.Description, iv.Format, content, iv.CreatedAt, iv.UpdatedAt, iv.Version)
	return iv, content, nil
}

func (s *Server) getInventoryAssignments(ctx context.Context, id string) ([]map[string]any, error) {
	rows, err := s.DB.DB.QueryContext(ctx, `SELECT ic.target_type,ic.target_name,ic.credential_id,c.name,c.type,ic.priority
		FROM inventory_credentials ic JOIN credentials c ON c.id=ic.credential_id WHERE ic.inventory_id=?
		ORDER BY ic.priority, c.name`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var targetType, targetName, credID, credName, credType string
		var priority int
		if err := rows.Scan(&targetType, &targetName, &credID, &credName, &credType, &priority); err != nil {
			return nil, err
		}
		items = append(items, map[string]any{"target_type": targetType, "target_name": targetName,
			"credential_id": credID, "credential_name": credName, "credential_type": credType, "priority": priority})
	}
	return items, rows.Err()
}

func (s *Server) handleGetInventory(w http.ResponseWriter, r *http.Request) {
	iv, content, err := s.inventoryContent(r.Context(), r.PathValue("id"))
	if err != nil {
		notFound(w, err.Error())
		return
	}
	doc, err := inventory.ParseYAML([]byte(content))
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	assignments, err := s.getInventoryAssignments(r.Context(), iv.ID)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"inventory": iv, "content": content, "parsed": doc.Flatten(), "model": doc, "credentials": assignments,
	})
}

type inventoryCreateRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Format      string `json:"format"`
	Content     string `json:"content"`
}

func (s *Server) handleCreateInventory(w http.ResponseWriter, r *http.Request) {
	var req inventoryCreateRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if !validDisplayName(req.Name) {
		badRequest(w, "inventory name must be 1-100 characters and contain only letters, digits, spaces, dots, underscores or dashes")
		return
	}
	doc, err := parseInventoryContent(req.Content, req.Format)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	content, err := doc.MarshalYAML()
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	id := shared.NewID()
	now := shared.Now()
	u := currentUser(r)
	_, err = s.DB.DB.ExecContext(r.Context(), `INSERT INTO inventories(id,name,description,format,content,version,created_by,created_at,updated_at)
		VALUES(?,?,?,?,?,1,?,?,?)`, id, req.Name, req.Description, "yaml", string(content), u.ID, now, now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			conflict(w, "an inventory with this name already exists")
			return
		}
		internalError(w, s.Log, err)
		return
	}
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "inventory.create", "inventory", id, "name="+req.Name)
	writeJSON(w, http.StatusCreated, inventorySummary(id, req.Name, req.Description, "yaml", string(content), now, now, 1))
}

type inventoryUpdateRequest struct {
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	Content         *string         `json:"content"`
	Model           json.RawMessage `json:"model"`
	ExpectedVersion int             `json:"expected_version"`
}

func (s *Server) handleUpdateInventory(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req inventoryUpdateRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	iv, current, err := s.inventoryContent(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	if req.ExpectedVersion == 0 {
		badRequest(w, "expected_version is required to prevent lost updates")
		return
	}
	if req.ExpectedVersion != iv.Version {
		writeError(w, http.StatusConflict, "version_conflict", "Inventory was modified by someone else. Reload before saving.", map[string]any{"current_version": iv.Version})
		return
	}
	if (req.Content == nil) == (len(req.Model) == 0) {
		badRequest(w, "provide either content or model, not both")
		return
	}
	var doc *inventory.Document
	if req.Content != nil {
		doc, err = inventory.ParseYAML([]byte(*req.Content))
	} else {
		doc, err = inventory.ParseModel(req.Model)
	}
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	canonical, err := doc.MarshalYAML()
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = iv.Name
	}
	if !validDisplayName(name) {
		badRequest(w, "invalid inventory name")
		return
	}
	res, err := s.DB.DB.ExecContext(r.Context(), `UPDATE inventories SET name=?,description=?,content=?,format='yaml',version=version+1,updated_at=?
		WHERE id=? AND version=?`, name, req.Description, string(canonical), shared.Now(), id, req.ExpectedVersion)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		writeError(w, http.StatusConflict, "version_conflict", "Inventory was modified by someone else. Reload before saving.", nil)
		return
	}
	_ = current
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "inventory.update", "inventory", id, "name="+name)
	updated, newContent, _ := s.inventoryContent(r.Context(), id)
	writeJSON(w, http.StatusOK, map[string]any{"inventory": updated, "content": newContent})
}

func (s *Server) handleDeleteInventory(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	iv, _, err := s.inventoryContent(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	_, err = s.DB.DB.ExecContext(r.Context(), `DELETE FROM inventories WHERE id=?`, id)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "inventory.delete", "inventory", id, "name="+iv.Name)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleImportInventory(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(12 << 20); err != nil {
		badRequest(w, "invalid multipart form: "+err.Error())
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	desc := r.FormValue("description")
	if name == "" {
		badRequest(w, "name is required")
		return
	}
	if !validDisplayName(name) {
		badRequest(w, "invalid inventory name")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		badRequest(w, "file is required")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 8<<20))
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	format := strings.ToLower(r.FormValue("format"))
	if format == "" {
		ext := strings.ToLower(filepath.Ext(header.Filename))
		if ext == ".ini" {
			format = "ini"
		} else {
			format = "yaml"
		}
	}
	doc, err := parseInventoryContent(string(data), format)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	canonical, err := doc.MarshalYAML()
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	id := shared.NewID()
	now := shared.Now()
	u := currentUser(r)
	_, err = s.DB.DB.ExecContext(r.Context(), `INSERT INTO inventories(id,name,description,format,content,version,created_by,created_at,updated_at)
		VALUES(?,?,?,'yaml',?,1,?,?,?)`, id, name, desc, string(canonical), u.ID, now, now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			conflict(w, "an inventory with this name already exists")
			return
		}
		internalError(w, s.Log, err)
		return
	}
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "inventory.import", "inventory", id, "name="+name)
	writeJSON(w, http.StatusCreated, inventorySummary(id, name, desc, "yaml", string(canonical), now, now, 1))
}

func (s *Server) handleExportInventory(w http.ResponseWriter, r *http.Request) {
	iv, content, err := s.inventoryContent(r.Context(), r.PathValue("id"))
	if err != nil {
		notFound(w, err.Error())
		return
	}
	doc, err := inventory.ParseYAML([]byte(content))
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	format := strings.ToLower(r.URL.Query().Get("format"))
	if format == "" {
		format = "yaml"
	}
	var out []byte
	var contentType, filename string
	switch format {
	case "yaml", "yml":
		out = []byte(content)
		contentType = "application/x-yaml; charset=utf-8"
		filename = safeFilename(iv.Name) + ".yml"
	case "ini":
		out, err = doc.ExportINI()
		contentType = "text/plain; charset=utf-8"
		filename = safeFilename(iv.Name) + ".ini"
	default:
		badRequest(w, "format must be yaml or ini")
		return
	}
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	_, _ = w.Write(out)
}

func safeFilename(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	return b.String()
}

type inventoryValidateRequest struct {
	EnvironmentID string `json:"environment_id"`
}

func (s *Server) selectReadyEnvironment(ctx context.Context, id string) (string, error) {
	var venvRel, status string
	if id == "" {
		err := s.DB.DB.QueryRowContext(ctx, `SELECT venv_path,status FROM environments ORDER BY created_at LIMIT 1`).Scan(&venvRel, &status)
		if errors.Is(err, sql.ErrNoRows) {
			return "", errors.New("no execution environment is available; create one first")
		}
		if err != nil {
			return "", err
		}
	} else {
		err := s.DB.DB.QueryRowContext(ctx, `SELECT venv_path,status FROM environments WHERE id=?`, id).Scan(&venvRel, &status)
		if errors.Is(err, sql.ErrNoRows) {
			return "", errors.New("environment not found")
		}
		if err != nil {
			return "", err
		}
	}
	if status != "ready" {
		return "", errors.New("execution environment is not ready")
	}
	venv, err := s.Runtime.ResolveDataRel(venvRel)
	if err != nil {
		return "", err
	}
	return venv, nil
}

func (s *Server) handleValidateInventory(w http.ResponseWriter, r *http.Request) {
	var req inventoryValidateRequest
	if r.ContentLength > 0 {
		if !decodeJSON(w, r, &req) {
			return
		}
	}
	iv, content, err := s.inventoryContent(r.Context(), r.PathValue("id"))
	if err != nil {
		notFound(w, err.Error())
		return
	}
	venv, err := s.selectReadyEnvironment(r.Context(), req.EnvironmentID)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	tmp, err := os.MkdirTemp(filepath.Join(s.Cfg.DataDir, "tmp"), "inventory-validate-*")
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	defer os.RemoveAll(tmp)
	path := filepath.Join(tmp, "hosts.yml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		internalError(w, s.Log, err)
		return
	}
	cfgPath := filepath.Join(tmp, "ansible.cfg")
	if err := os.WriteFile(cfgPath, []byte("[defaults]\nhost_key_checking = False\n"), 0o600); err != nil {
		internalError(w, s.Log, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(venv, "bin", "ansible-inventory"), "-i", path, "--list")
	cmd.Env = append(os.Environ(), "ANSIBLE_CONFIG="+cfgPath, "ANSIBLE_NOCOLOR=1", "ANSIBLE_HOST_KEY_CHECKING=False")
	out, runErr := cmd.CombinedOutput()
	result := map[string]any{"valid": runErr == nil, "inventory": iv.Name, "output": shared.Truncate(string(out), 20000)}
	if runErr != nil {
		result["error"] = runErr.Error()
	}
	writeJSON(w, http.StatusOK, result)
}

// Inventory credential assignments ------------------------------------------

type inventoryCredentialAssignment struct {
	TargetType   string `json:"target_type"`
	TargetName   string `json:"target_name"`
	CredentialID string `json:"credential_id"`
	Priority     int    `json:"priority"`
}

func (s *Server) handleGetInventoryCredentials(w http.ResponseWriter, r *http.Request) {
	if _, _, err := s.inventoryContent(r.Context(), r.PathValue("id")); err != nil {
		notFound(w, err.Error())
		return
	}
	items, err := s.getInventoryAssignments(r.Context(), r.PathValue("id"))
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleSetInventoryCredentials(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, content, err := s.inventoryContent(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	var req struct {
		Assignments []inventoryCredentialAssignment `json:"assignments"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	doc, err := inventory.ParseYAML([]byte(content))
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	parsed := doc.Flatten()
	seen := map[string]bool{}
	for _, a := range req.Assignments {
		switch a.TargetType {
		case "inventory":
			a.TargetName = ""
		case "group":
			if _, ok := parsed.Groups[a.TargetName]; !ok {
				badRequest(w, fmt.Sprintf("group %q does not exist in this inventory", a.TargetName))
				return
			}
		case "host":
			if _, ok := parsed.Hosts[a.TargetName]; !ok {
				badRequest(w, fmt.Sprintf("host %q does not exist in this inventory", a.TargetName))
				return
			}
		default:
			badRequest(w, "target_type must be inventory, group or host")
			return
		}
		var n int
		_ = s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM credentials WHERE id=?`, a.CredentialID).Scan(&n)
		if n == 0 {
			badRequest(w, "credential not found")
			return
		}
		key := a.TargetType + "\x00" + a.TargetName + "\x00" + a.CredentialID
		if seen[key] {
			badRequest(w, "duplicate credential assignment")
			return
		}
		seen[key] = true
	}
	err = s.DB.Tx(r.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(r.Context(), `DELETE FROM inventory_credentials WHERE inventory_id=?`, id); err != nil {
			return err
		}
		for _, a := range req.Assignments {
			if _, err := tx.ExecContext(r.Context(), `INSERT INTO inventory_credentials(id,inventory_id,target_type,target_name,credential_id,priority)
				VALUES(?,?,?,?,?,?)`, shared.NewID(), id, a.TargetType, a.TargetName, a.CredentialID, a.Priority); err != nil {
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
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "inventory.credentials.update", "inventory", id, fmt.Sprintf("%d assignments", len(req.Assignments)))
	items, _ := s.getInventoryAssignments(r.Context(), id)
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// Connection test ------------------------------------------------------------

type inventoryTestRequest struct {
	Host          string `json:"host"`
	EnvironmentID string `json:"environment_id"`
	CredentialID  string `json:"credential_id"`
}

func (s *Server) handleTestHost(w http.ResponseWriter, r *http.Request) {
	var req inventoryTestRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	_, content, err := s.inventoryContent(r.Context(), r.PathValue("id"))
	if err != nil {
		notFound(w, err.Error())
		return
	}
	doc, err := inventory.ParseYAML([]byte(content))
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	parsed := doc.Flatten()
	if _, ok := parsed.Hosts[req.Host]; !ok {
		badRequest(w, "host does not exist in this inventory")
		return
	}
	if strings.HasPrefix(req.Host, "-") || strings.ContainsAny(req.Host, " \t\r\n,") {
		badRequest(w, "host name cannot be used for a connection test")
		return
	}
	venv, err := s.selectReadyEnvironment(r.Context(), req.EnvironmentID)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	tmp, err := os.MkdirTemp(filepath.Join(s.Cfg.DataDir, "tmp"), "inventory-test-*")
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	defer os.RemoveAll(tmp)
	hostVars := map[string]any{}
	if h, ok := parsed.Hosts[req.Host]; ok {
		for k, v := range h.Variables {
			hostVars[k] = v
		}
	}
	var redactorValues []string
	credID := req.CredentialID
	if credID == "" {
		credID = s.pickInventoryCredential(r.Context(), r.PathValue("id"), req.Host, parsed)
	}
	vaultPassword := ""
	if credID != "" {
		var typ, encrypted, fieldsJSON string
		if err := s.DB.DB.QueryRowContext(r.Context(), `SELECT c.type,c.encrypted_data,t.fields_json FROM credentials c
			JOIN credential_types t ON t.id=c.type WHERE c.id=?`, credID).Scan(&typ, &encrypted, &fieldsJSON); err == nil {
			payload, derr := s.Vault.DecryptJSON(encrypted)
			if derr != nil {
				internalError(w, s.Log, derr)
				return
			}
			fields, _ := credentials.ParseFields(fieldsJSON)
			for _, f := range fields {
				if v, ok := payload[f.Key]; ok && (f.Type == "password" || f.Purpose == "ssh_key" || f.Purpose == "secret" || f.Purpose == "vault" || f.Purpose == "become") {
					redactorValues = append(redactorValues, fmt.Sprint(v))
				}
			}
			str := func(k string) string {
				if v, ok := payload[k]; ok && v != nil {
					return fmt.Sprint(v)
				}
				return ""
			}
			switch typ {
			case "ssh_password":
				hostVars["ansible_user"] = str("username")
				hostVars["ansible_password"] = str("password")
				hostVars["ansible_connection"] = "ssh"
				if v := str("become_password"); v != "" {
					hostVars["ansible_become_password"] = v
				}
			case "ssh_key":
				hostVars["ansible_user"] = str("username")
				keyPath := filepath.Join(tmp, "key")
				if err := os.WriteFile(keyPath, []byte(str("private_key")), 0o600); err != nil {
					internalError(w, s.Log, err)
					return
				}
				hostVars["ansible_ssh_private_key_file"] = keyPath
				hostVars["ansible_connection"] = "ssh"
				if v := str("passphrase"); v != "" {
					redactorValues = append(redactorValues, v)
					// Testing encrypted keys requires an agent; the full
					// executor supports it. Fail with a clear explanation.
					writeJSON(w, http.StatusOK, map[string]any{"ok": false, "output": "Connection tests with encrypted SSH keys require running a job; use an unencrypted key for the test or run a playbook."})
					return
				}
			case "winrm":
				hostVars["ansible_user"] = str("username")
				hostVars["ansible_password"] = str("password")
				hostVars["ansible_connection"] = "winrm"
			case "vault_password":
				vaultPassword = str("password")
			case "become_password":
				hostVars["ansible_become_password"] = str("password")
			}
		}
	}
	// write materialized inventory
	host := parsed.Hosts[req.Host]
	_ = host
	for k, v := range hostVars {
		setVarDeep(doc.All, req.Host, k, v)
	}
	invBytes, err := doc.MarshalYAML()
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	invPath := filepath.Join(tmp, "hosts.yml")
	if err := os.WriteFile(invPath, invBytes, 0o600); err != nil {
		internalError(w, s.Log, err)
		return
	}
	env := append(os.Environ(), "ANSIBLE_NOCOLOR=1", "ANSIBLE_DEPRECATION_WARNINGS=False", "ANSIBLE_HOST_KEY_CHECKING="+map[bool]string{true: "True", false: "False"}[s.hostKeyCheck(r.Context())])
	if vaultPassword != "" {
		vp := filepath.Join(tmp, "vault")
		_ = os.WriteFile(vp, []byte(vaultPassword+"\n"), 0o600)
		env = append(env, "ANSIBLE_VAULT_PASSWORD_FILE="+vp)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	start := time.Now()
	cmd := exec.CommandContext(ctx, filepath.Join(venv, "bin", "ansible"), req.Host, "-i", invPath, "-m", "ping")
	cmd.Env = env
	out, runErr := cmd.CombinedOutput()
	output := string(out)
	for _, sec := range redactorValues {
		if len(sec) >= 3 {
			output = strings.ReplaceAll(output, sec, "********")
		}
	}
	result := map[string]any{"ok": runErr == nil, "host": req.Host, "output": shared.Truncate(output, 20000),
		"duration_ms": time.Since(start).Milliseconds()}
	if runErr != nil {
		result["error"] = runErr.Error()
	}
	writeJSON(w, http.StatusOK, result)
}

func setVarDeep(g *inventory.Group, host, key string, value any) {
	if g == nil {
		return
	}
	if _, ok := g.Hosts[host]; ok {
		g.Hosts[host][key] = value
	}
	for _, child := range g.Children {
		setVarDeep(child, host, key, value)
	}
}

func (s *Server) hostKeyCheck(ctx context.Context) bool {
	v, _ := s.DB.GetSetting(ctx, "host_key_checking", "true")
	return v != "false"
}

func (s *Server) pickInventoryCredential(ctx context.Context, inventoryID, host string, parsed *inventory.Parsed) string {
	// Build group ancestry for the host.
	ancestors := map[string]bool{"all": true}
	if h, ok := parsed.Hosts[host]; ok {
		for _, g := range h.Groups {
			cur := g
			for cur != "" {
				ancestors[cur] = true
				cur = parsed.Groups[cur].Parent
			}
		}
	}
	rows, err := s.DB.DB.QueryContext(ctx, `SELECT target_type,target_name,credential_id,priority FROM inventory_credentials WHERE inventory_id=? ORDER BY priority DESC`, inventoryID)
	if err != nil {
		return ""
	}
	defer rows.Close()
	type assign struct {
		tt, tn, cid string
		prio        int
	}
	var all []assign
	for rows.Next() {
		var a assign
		if err := rows.Scan(&a.tt, &a.tn, &a.cid, &a.prio); err != nil {
			return ""
		}
		all = append(all, a)
	}
	best, bestRank := "", -1
	for _, a := range all {
		rank := -1
		switch a.tt {
		case "host":
			if a.tn == host {
				rank = 300
			}
		case "group":
			if ancestors[a.tn] {
				rank = 200
			}
		case "inventory":
			rank = 100
		}
		if rank >= 0 {
			rank += a.prio
			if rank > bestRank {
				best, bestRank = a.cid, rank
			}
		}
	}
	return best
}

var _ = sort.Strings
