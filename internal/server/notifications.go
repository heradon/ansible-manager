package server

import (
	"database/sql"
	"net/http"
	"strconv"
)

func (s *Server) handleListNotifications(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	page, size, offset := pageParams(r)
	unreadOnly := r.URL.Query().Get("unread") == "true"
	where := "user_id=?"
	args := []any{u.ID}
	if unreadOnly {
		where += " AND read=0"
	}
	var total, unread int
	_ = s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM notifications WHERE user_id=?`, u.ID).Scan(&total)
	_ = s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM notifications WHERE user_id=? AND read=0`, u.ID).Scan(&unread)
	args = append(args, size, offset)
	rows, err := s.DB.DB.QueryContext(r.Context(), `SELECT id,level,title,body,link,read,created_at FROM notifications
		WHERE `+where+` ORDER BY created_at DESC LIMIT ? OFFSET ?`, args...)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, level, title, body, link, created string
		var read bool
		if err := rows.Scan(&id, &level, &title, &body, &link, &read, &created); err != nil {
			internalError(w, s.Log, err)
			return
		}
		items = append(items, map[string]any{"id": id, "level": level, "title": title, "body": body,
			"link": link, "read": read, "created_at": created})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "unread": unread, "page": page, "page_size": size})
}

func (s *Server) handleReadNotifications(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var req struct {
		IDs []string `json:"ids"`
		All bool     `json:"all"`
	}
	if r.ContentLength != 0 {
		if !decodeJSON(w, r, &req) {
			return
		}
	}
	if req.All {
		_, err := s.DB.DB.ExecContext(r.Context(), `UPDATE notifications SET read=1 WHERE user_id=?`, u.ID)
		if err != nil {
			internalError(w, s.Log, err)
			return
		}
	} else {
		if len(req.IDs) == 0 || len(req.IDs) > 500 {
			badRequest(w, "provide notification ids or all=true")
			return
		}
		for _, id := range req.IDs {
			_, _ = s.DB.DB.ExecContext(r.Context(), `UPDATE notifications SET read=1 WHERE id=? AND user_id=?`, id, u.ID)
		}
	}
	var unread int
	_ = s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM notifications WHERE user_id=? AND read=0`, u.ID).Scan(&unread)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "unread": unread})
}

var _ = sql.ErrNoRows
var _ = strconv.Itoa
