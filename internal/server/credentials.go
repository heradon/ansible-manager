package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"ansible-manager/internal/credentials"
	"ansible-manager/internal/shared"
)

type credentialTypeView struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Fields      []credentials.Field `json:"fields"`
	Builtin     bool                `json:"builtin"`
	CreatedAt   string              `json:"created_at,omitempty"`
	Usage       int                 `json:"usage"`
}

func (s *Server) handleListCredentialTypes(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.DB.QueryContext(r.Context(), `SELECT t.id,t.name,t.description,t.fields_json,t.builtin,t.created_at,
		(SELECT COUNT(1) FROM credentials c WHERE c.type=t.id) FROM credential_types t ORDER BY t.builtin DESC, t.name`)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	defer rows.Close()
	items := []credentialTypeView{}
	for rows.Next() {
		var item credentialTypeView
		var fields string
		if err := rows.Scan(&item.ID, &item.Name, &item.Description, &fields, &item.Builtin, &item.CreatedAt, &item.Usage); err != nil {
			internalError(w, s.Log, err)
			return
		}
		item.Fields, _ = credentials.ParseFields(fields)
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

type credentialTypeRequest struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Fields      []credentials.Field `json:"fields"`
}

func (s *Server) handleCreateCredentialType(w http.ResponseWriter, r *http.Request) {
	var req credentialTypeRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	t := credentials.Type{ID: req.ID, Name: req.Name, Description: req.Description, Fields: req.Fields}
	if err := credentials.ValidateType(t); err != nil {
		badRequest(w, err.Error())
		return
	}
	raw, _ := json.Marshal(t.Fields)
	now := shared.Now()
	_, err := s.DB.DB.ExecContext(r.Context(), `INSERT INTO credential_types(id,name,description,fields_json,builtin,created_at)
		VALUES(?,?,?,?,0,?)`, t.ID, t.Name, t.Description, string(raw), now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			conflict(w, "a credential type with this id already exists")
			return
		}
		internalError(w, s.Log, err)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "credential_type.create", "credential_type", t.ID, "")
	writeJSON(w, http.StatusCreated, credentialTypeView{ID: t.ID, Name: t.Name, Description: t.Description, Fields: t.Fields, CreatedAt: now})
}

func (s *Server) handleUpdateCredentialType(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var builtin bool
	if err := s.DB.DB.QueryRowContext(r.Context(), `SELECT builtin FROM credential_types WHERE id=?`, id).Scan(&builtin); err != nil {
		notFound(w, "credential type not found")
		return
	}
	if builtin {
		conflict(w, "built-in credential types cannot be modified")
		return
	}
	var req credentialTypeRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	t := credentials.Type{ID: id, Name: req.Name, Description: req.Description, Fields: req.Fields}
	if err := credentials.ValidateType(t); err != nil {
		badRequest(w, err.Error())
		return
	}
	raw, _ := json.Marshal(t.Fields)
	_, err := s.DB.DB.ExecContext(r.Context(), `UPDATE credential_types SET name=?,description=?,fields_json=? WHERE id=?`,
		t.Name, t.Description, string(raw), id)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "credential_type.update", "credential_type", id, "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDeleteCredentialType(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var builtin bool
	var usage int
	err := s.DB.DB.QueryRowContext(r.Context(), `SELECT builtin,(SELECT COUNT(1) FROM credentials WHERE type=?) FROM credential_types WHERE id=?`, id, id).Scan(&builtin, &usage)
	if errors.Is(err, sql.ErrNoRows) {
		notFound(w, "credential type not found")
		return
	}
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	if builtin {
		conflict(w, "built-in credential types cannot be deleted")
		return
	}
	if usage > 0 {
		conflict(w, fmt.Sprintf("credential type is used by %d credential(s)", usage))
		return
	}
	_, _ = s.DB.DB.ExecContext(r.Context(), `DELETE FROM credential_types WHERE id=?`, id)
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "credential_type.delete", "credential_type", id, "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type credentialView struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Type        string          `json:"type"`
	TypeName    string          `json:"type_name"`
	Description string          `json:"description"`
	PublicData  map[string]any  `json:"public_data"`
	Configured  map[string]bool `json:"configured"`
	CreatedAt   string          `json:"created_at"`
	UpdatedAt   string          `json:"updated_at"`
	Usage       int             `json:"usage"`
}

func credentialPublic(typeID string, fields []credentials.Field, payload map[string]any) (map[string]any, map[string]bool) {
	public := map[string]any{}
	configured := map[string]bool{}
	for _, f := range fields {
		v, ok := payload[f.Key]
		if !ok || v == nil || fmt.Sprint(v) == "" {
			continue
		}
		configured[f.Key] = true
		if f.Type != "password" && f.Purpose != "ssh_key" && f.Purpose != "secret" && f.Purpose != "vault" && f.Purpose != "become" {
			switch t := v.(type) {
			case string, bool, float64, int:
				public[f.Key] = t
			}
		}
	}
	if typeID == "api_token" {
		public = map[string]any{}
	}
	return public, configured
}

func (s *Server) handleListCredentials(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.DB.QueryContext(r.Context(), `SELECT c.id,c.name,c.type,t.name,c.description,c.encrypted_data,c.created_at,c.updated_at,t.fields_json,
		(SELECT COUNT(1) FROM inventory_credentials ic WHERE ic.credential_id=c.id)
		FROM credentials c JOIN credential_types t ON t.id=c.type ORDER BY c.name COLLATE NOCASE`)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	defer rows.Close()
	items := []credentialView{}
	for rows.Next() {
		var c credentialView
		var encrypted, fieldsJSON string
		if err := rows.Scan(&c.ID, &c.Name, &c.Type, &c.TypeName, &c.Description, &encrypted, &c.CreatedAt, &c.UpdatedAt, &fieldsJSON, &c.Usage); err != nil {
			internalError(w, s.Log, err)
			return
		}
		fields, _ := credentials.ParseFields(fieldsJSON)
		payload, err := s.Vault.DecryptJSON(encrypted)
		if err == nil {
			c.PublicData, c.Configured = credentialPublic(c.Type, fields, payload)
		}
		items = append(items, c)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) credentialViewByID(r *http.Request, id string) (credentialView, error) {
	var c credentialView
	var encrypted, fieldsJSON string
	err := s.DB.DB.QueryRowContext(r.Context(), `SELECT c.id,c.name,c.type,t.name,c.description,c.encrypted_data,c.created_at,c.updated_at,t.fields_json,
		(SELECT COUNT(1) FROM inventory_credentials ic WHERE ic.credential_id=c.id)
		FROM credentials c JOIN credential_types t ON t.id=c.type WHERE c.id=?`, id).
		Scan(&c.ID, &c.Name, &c.Type, &c.TypeName, &c.Description, &encrypted, &c.CreatedAt, &c.UpdatedAt, &fieldsJSON, &c.Usage)
	if errors.Is(err, sql.ErrNoRows) {
		return c, errors.New("credential not found")
	}
	if err != nil {
		return c, err
	}
	fields, _ := credentials.ParseFields(fieldsJSON)
	payload, err := s.Vault.DecryptJSON(encrypted)
	if err != nil {
		return c, err
	}
	c.PublicData, c.Configured = credentialPublic(c.Type, fields, payload)
	return c, nil
}

func (s *Server) handleGetCredential(w http.ResponseWriter, r *http.Request) {
	c, err := s.credentialViewByID(r, r.PathValue("id"))
	if err != nil {
		notFound(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, c)
}

type credentialRequest struct {
	Name        string         `json:"name"`
	Type        string         `json:"type"`
	Description string         `json:"description"`
	Data        map[string]any `json:"data"`
}

func (s *Server) credentialFields(typeID string) ([]credentials.Field, error) {
	var raw string
	err := s.DB.DB.QueryRow(`SELECT fields_json FROM credential_types WHERE id=?`, typeID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("credential type not found")
	}
	if err != nil {
		return nil, err
	}
	return credentials.ParseFields(raw)
}

func (s *Server) handleCreateCredential(w http.ResponseWriter, r *http.Request) {
	var req credentialRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 100 {
		badRequest(w, "credential name is required (max 100 characters)")
		return
	}
	fields, err := s.credentialFields(req.Type)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	payload, err := credentials.ValidatePayload(fields, req.Data)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	encrypted, err := s.Vault.EncryptJSON(payload)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	id := shared.NewID()
	now := shared.Now()
	u := currentUser(r)
	_, err = s.DB.DB.ExecContext(r.Context(), `INSERT INTO credentials(id,name,type,description,encrypted_data,created_by,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?)`, id, req.Name, req.Type, req.Description, encrypted, u.ID, now, now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			conflict(w, "a credential with this name already exists")
			return
		}
		internalError(w, s.Log, err)
		return
	}
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "credential.create", "credential", id, "name="+req.Name+", type="+req.Type)
	c, err := s.viewCredentialByID(r, id)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) viewCredentialByID(r *http.Request, id string) (credentialView, error) {
	return s.credentialViewByID(r, id)
}

func (s *Server) handleUpdateCredential(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req credentialRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	var typ string
	var encrypted string
	err := s.DB.DB.QueryRowContext(r.Context(), `SELECT type,encrypted_data FROM credentials WHERE id=?`, id).Scan(&typ, &encrypted)
	if errors.Is(err, sql.ErrNoRows) {
		notFound(w, "credential not found")
		return
	}
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	if req.Type != "" && req.Type != typ {
		badRequest(w, "credential type cannot be changed; create a new credential instead")
		return
	}
	fields, err := s.credentialFields(typ)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	existing, err := s.Vault.DecryptJSON(encrypted)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	merged := map[string]any{}
	for k, v := range existing {
		merged[k] = v
	}
	for k, v := range req.Data {
		if v == nil {
			continue
		}
		if str, ok := v.(string); ok && str == "" {
			continue
		}
		merged[k] = v
	}
	payload, err := credentials.ValidatePayload(fields, merged)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	encrypted, err = s.Vault.EncryptJSON(payload)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		_ = s.DB.DB.QueryRowContext(r.Context(), `SELECT name FROM credentials WHERE id=?`, id).Scan(&name)
	}
	description := req.Description
	_, err = s.DB.DB.ExecContext(r.Context(), `UPDATE credentials SET name=?,description=?,encrypted_data=?,updated_at=? WHERE id=?`,
		name, description, encrypted, shared.Now(), id)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			conflict(w, "a credential with this name already exists")
			return
		}
		internalError(w, s.Log, err)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "credential.update", "credential", id, "name="+name)
	c, err := s.credentialViewByID(r, id)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) handleDeleteCredential(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var name string
	err := s.DB.DB.QueryRowContext(r.Context(), `SELECT name FROM credentials WHERE id=?`, id).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		notFound(w, "credential not found")
		return
	}
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	// Refuse deletion while templates or active jobs reference it.
	rows, err := s.DB.DB.QueryContext(r.Context(), `SELECT id,credential_ids_json FROM job_templates`)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	var templates []string
	for rows.Next() {
		var tid, raw string
		if err := rows.Scan(&tid, &raw); err != nil {
			rows.Close()
			internalError(w, s.Log, err)
			return
		}
		var ids []string
		if json.Unmarshal([]byte(raw), &ids) == nil {
			for _, cid := range ids {
				if cid == id {
					templates = append(templates, tid)
				}
			}
		}
	}
	rows.Close()
	if len(templates) > 0 {
		conflict(w, "credential is assigned to one or more job templates")
		return
	}
	var active int
	_ = s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM jobs WHERE status IN ('queued','starting','running') AND credential_refs_json LIKE ?`, "%"+id+"%").Scan(&active)
	if active > 0 {
		conflict(w, "credential is referenced by an active job")
		return
	}
	_, err = s.DB.DB.ExecContext(r.Context(), `DELETE FROM credentials WHERE id=?`, id)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "credential.delete", "credential", id, "name="+name)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
