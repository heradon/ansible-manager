package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"ansible-manager/internal/auth"
	"ansible-manager/internal/shared"
)

type userView struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	Role      string `json:"role"`
	Active    bool   `json:"active"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.DB.QueryContext(r.Context(), `SELECT id,username,role,active,created_at,updated_at FROM users ORDER BY username COLLATE NOCASE`)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	defer rows.Close()
	items := []userView{}
	for rows.Next() {
		var u userView
		if err := rows.Scan(&u.ID, &u.Username, &u.Role, &u.Active, &u.CreatedAt, &u.UpdatedAt); err != nil {
			internalError(w, s.Log, err)
			return
		}
		items = append(items, u)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

type createUserRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Role     string `json:"role"`
}

func validRole(role string) bool {
	return role == "admin" || role == "operator" || role == "viewer"
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var req createUserRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if !usernameRe.MatchString(req.Username) {
		badRequest(w, "username must be 3-32 characters (letters, digits, dot, underscore, dash)")
		return
	}
	if !validRole(req.Role) {
		badRequest(w, "role must be admin, operator or viewer")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	id := shared.NewID()
	now := shared.Now()
	_, err = s.DB.DB.ExecContext(r.Context(), `INSERT INTO users(id,username,password_hash,role,active,created_at,updated_at)
		VALUES(?,?,?,?,1,?,?)`, id, req.Username, hash, req.Role, now, now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			conflict(w, "username already exists")
			return
		}
		internalError(w, s.Log, err)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "user.create", "user", id, "role="+req.Role)
	writeJSON(w, http.StatusCreated, userView{ID: id, Username: req.Username, Role: req.Role, Active: true, CreatedAt: now, UpdatedAt: now})
}

type updateUserRequest struct {
	Role     *string `json:"role"`
	Active   *bool   `json:"active"`
	Password *string `json:"password"`
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	actor := currentUser(r)
	var req updateUserRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	var u userView
	err := s.DB.DB.QueryRowContext(r.Context(), `SELECT id,username,role,active,created_at,updated_at FROM users WHERE id=?`, id).
		Scan(&u.ID, &u.Username, &u.Role, &u.Active, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		notFound(w, "user not found")
		return
	}
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	newRole := u.Role
	newActive := u.Active
	if req.Role != nil {
		if !validRole(*req.Role) {
			badRequest(w, "invalid role")
			return
		}
		newRole = *req.Role
	}
	if req.Active != nil {
		newActive = *req.Active
	}
	if u.Role == "admin" && (newRole != "admin" || !newActive) {
		var admins int
		if err := s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM users WHERE role='admin' AND active=1`).Scan(&admins); err != nil {
			internalError(w, s.Log, err)
			return
		}
		if admins <= 1 {
			conflict(w, "the last active administrator cannot be demoted or disabled")
			return
		}
	}
	if id == actor.ID && (!newActive || newRole != actor.Role) {
		conflict(w, "you cannot change your own role or disable your own account")
		return
	}
	var newHash string
	if req.Password != nil && *req.Password != "" {
		newHash, err = auth.HashPassword(*req.Password)
		if err != nil {
			badRequest(w, err.Error())
			return
		}
	}
	err = s.DB.Tx(r.Context(), func(tx *sql.Tx) error {
		if newHash != "" {
			if _, err := tx.ExecContext(r.Context(), `UPDATE users SET role=?,active=?,password_hash=?,updated_at=? WHERE id=?`, newRole, boolInt(newActive), newHash, shared.Now(), id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(r.Context(), `DELETE FROM sessions WHERE user_id=?`, id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(r.Context(), `DELETE FROM api_tokens WHERE user_id=?`, id); err != nil {
				return err
			}
		} else {
			if _, err := tx.ExecContext(r.Context(), `UPDATE users SET role=?,active=?,updated_at=? WHERE id=?`, newRole, boolInt(newActive), shared.Now(), id); err != nil {
				return err
			}
			if !newActive {
				if _, err := tx.ExecContext(r.Context(), `DELETE FROM sessions WHERE user_id=?`, id); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	details := "role=" + newRole + ", active=" + boolString(newActive)
	if newHash != "" {
		details += ", password_reset=true"
	}
	_ = s.DB.Audit(r.Context(), actor.ID, actor.Username, "user.update", "user", id, details)
	u.Role, u.Active = newRole, newActive
	u.UpdatedAt = shared.Now()
	writeJSON(w, http.StatusOK, u)
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	actor := currentUser(r)
	if id == actor.ID {
		conflict(w, "you cannot delete your own account")
		return
	}
	var role string
	var active bool
	err := s.DB.DB.QueryRowContext(r.Context(), `SELECT role,active FROM users WHERE id=?`, id).Scan(&role, &active)
	if errors.Is(err, sql.ErrNoRows) {
		notFound(w, "user not found")
		return
	}
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	if role == "admin" && active {
		var admins int
		if err := s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM users WHERE role='admin' AND active=1`).Scan(&admins); err != nil {
			internalError(w, s.Log, err)
			return
		}
		if admins <= 1 {
			conflict(w, "the last active administrator cannot be deleted")
			return
		}
	}
	err = s.DB.Tx(r.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(r.Context(), `DELETE FROM schedules WHERE created_by=?`, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(r.Context(), `DELETE FROM users WHERE id=?`, id)
		return err
	})
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	_ = s.DB.Audit(r.Context(), actor.ID, actor.Username, "user.delete", "user", id, "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
func boolString(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

// API tokens -----------------------------------------------------------------

type tokenView struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Prefix     string `json:"prefix"`
	CreatedAt  string `json:"created_at"`
	LastUsedAt string `json:"last_used_at,omitempty"`
	ExpiresAt  string `json:"expires_at,omitempty"`
}

func (s *Server) handleListTokens(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	rows, err := s.DB.DB.QueryContext(r.Context(), `SELECT id,name,token_prefix,created_at,COALESCE(last_used_at,''),COALESCE(expires_at,'')
		FROM api_tokens WHERE user_id=? ORDER BY created_at DESC`, u.ID)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	defer rows.Close()
	items := []tokenView{}
	for rows.Next() {
		var t tokenView
		if err := rows.Scan(&t.ID, &t.Name, &t.Prefix, &t.CreatedAt, &t.LastUsedAt, &t.ExpiresAt); err != nil {
			internalError(w, s.Log, err)
			return
		}
		items = append(items, t)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

type createTokenRequest struct {
	Name        string `json:"name"`
	ExpiresDays int    `json:"expires_days"`
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var req createTokenRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 100 {
		badRequest(w, "token name is required (max 100 characters)")
		return
	}
	if req.ExpiresDays < 0 || req.ExpiresDays > 3650 {
		badRequest(w, "expires_days must be between 0 and 3650")
		return
	}
	token, hash, prefix, err := auth.NewAPIToken()
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	id := shared.NewID()
	now := shared.Now()
	var expires any
	if req.ExpiresDays > 0 {
		expires = shared.FormatTime(time.Now().Add(time.Duration(req.ExpiresDays) * 24 * time.Hour))
	}
	_, err = s.DB.DB.ExecContext(r.Context(), `INSERT INTO api_tokens(id,user_id,name,token_prefix,token_hash,created_at,expires_at)
		VALUES(?,?,?,?,?,?,?)`, id, u.ID, req.Name, prefix, hash, now, expires)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "api_token.create", "api_token", id, "name="+req.Name)
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": id, "name": req.Name, "prefix": prefix, "token": token,
		"created_at": now, "expires_at": expires,
	})
}

func (s *Server) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	id := r.PathValue("id")
	res, err := s.DB.DB.ExecContext(r.Context(), `DELETE FROM api_tokens WHERE id=? AND user_id=?`, id, u.ID)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		notFound(w, "token not found")
		return
	}
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "api_token.revoke", "api_token", id, "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// Audit ----------------------------------------------------------------------

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	page, size, offset := pageParams(r)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	action := strings.TrimSpace(r.URL.Query().Get("action"))
	object := strings.TrimSpace(r.URL.Query().Get("object_type"))
	where := []string{"1=1"}
	args := []any{}
	if q != "" {
		where = append(where, `(username LIKE ? OR action LIKE ? OR object_type LIKE ? OR object_id LIKE ? OR details LIKE ?)`)
		like := "%" + q + "%"
		args = append(args, like, like, like, like, like)
	}
	if action != "" {
		where = append(where, `action=?`)
		args = append(args, action)
	}
	if object != "" {
		where = append(where, `object_type=?`)
		args = append(args, object)
	}
	clause := strings.Join(where, " AND ")
	var total int
	if err := s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM audit_log WHERE `+clause, args...).Scan(&total); err != nil {
		internalError(w, s.Log, err)
		return
	}
	query := `SELECT id,ts,COALESCE(user_id,''),username,action,object_type,object_id,details FROM audit_log WHERE ` + clause + ` ORDER BY id DESC LIMIT ? OFFSET ?`
	args = append(args, size, offset)
	rows, err := s.DB.DB.QueryContext(r.Context(), query, args...)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id int64
		var ts, userID, username, action, objectType, objectID, details string
		if err := rows.Scan(&id, &ts, &userID, &username, &action, &objectType, &objectID, &details); err != nil {
			internalError(w, s.Log, err)
			return
		}
		items = append(items, map[string]any{"id": id, "timestamp": ts, "user_id": userID, "username": username,
			"action": action, "object_type": objectType, "object_id": objectID, "details": details})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "page": page, "page_size": size})
}

func (s *Server) audit(ctx context.Context, r *http.Request, action, objectType, objectID, details string) {
	u := currentUser(r)
	_ = s.DB.Audit(ctx, u.ID, u.Username, action, objectType, objectID, details)
}
