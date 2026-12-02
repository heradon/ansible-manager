package server

import (
	"context"
	"net/http"
	"strings"
	"time"

	"ansible-manager/internal/scheduler"
)

func (s *Server) jobPermissionWhere(u User) (string, []any) {
	if u.Role == "admin" {
		return "1=1", nil
	}
	return `(j.created_by=? OR EXISTS (SELECT 1 FROM template_permissions tp WHERE tp.template_id=j.template_id AND tp.user_id=? AND tp.can_view=1))`, []any{u.ID, u.ID}
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	ctx := r.Context()
	clause, args := s.jobPermissionWhere(u)
	statusCounts := map[string]int{}
	rows, err := s.DB.DB.QueryContext(ctx, `SELECT j.status,COUNT(1) FROM jobs j WHERE `+clause+` GROUP BY j.status`, args...)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err == nil {
			statusCounts[st] = n
		}
	}
	rows.Close()
	recentIDs := []string{}
	rows, err = s.DB.DB.QueryContext(ctx, `SELECT j.id FROM jobs j WHERE `+clause+` ORDER BY j.created_at DESC LIMIT 8`, args...)
	if err == nil {
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err == nil {
				recentIDs = append(recentIDs, id)
			}
		}
		rows.Close()
	}
	recent := []JobView{}
	for _, id := range recentIDs {
		if j, err := s.loadJobView(ctx, id); err == nil {
			j.CanCancel = s.canCancelJob(ctx, u, j)
			recent = append(recent, j)
		}
	}
	// Upcoming schedules.
	upcoming := []scheduler.Schedule{}
	if u.Role != "viewer" {
		where := ""
		sargs := []any{}
		if u.Role != "admin" {
			where = "s.created_by=?"
			sargs = append(sargs, u.ID)
		}
		all, err := scheduler.List(ctx, s.DB, where, sargs...)
		if err == nil {
			now := sharedNow()
			for _, sch := range all {
				if !sch.Enabled || sch.NextRunAt == "" {
					continue
				}
				if t, err := time.Parse(time.RFC3339Nano, sch.NextRunAt); err == nil && t.After(now) {
					upcoming = append(upcoming, sch)
					if len(upcoming) >= 5 {
						break
					}
				}
			}
		}
	}
	// Favorite and quick-launch templates.
	templateIDs := []string{}
	tquery := `SELECT t.id FROM job_templates t`
	targs := []any{}
	if u.Role == "admin" {
		tquery += ` LEFT JOIN favorites f ON f.template_id=t.id AND f.user_id=? ORDER BY (f.template_id IS NOT NULL) DESC, t.name COLLATE NOCASE LIMIT 6`
		targs = append(targs, u.ID)
	} else {
		tquery += ` JOIN template_permissions tp ON tp.template_id=t.id AND tp.user_id=? AND tp.can_view=1
			LEFT JOIN favorites f ON f.template_id=t.id AND f.user_id=? WHERE tp.can_run=1
			ORDER BY (f.template_id IS NOT NULL) DESC, t.name COLLATE NOCASE LIMIT 6`
		targs = append(targs, u.ID, u.ID)
	}
	rows, err = s.DB.DB.QueryContext(ctx, tquery, targs...)
	if err == nil {
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err == nil {
				templateIDs = append(templateIDs, id)
			}
		}
		rows.Close()
	}
	quick := []JobTemplate{}
	for _, id := range templateIDs {
		if t, err := s.loadTemplate(ctx, id); err == nil {
			s.decorateTemplate(ctx, u, &t)
			quick = append(quick, t)
		}
	}
	notifications := s.listNotificationItems(ctx, u.ID, 6)
	writeJSON(w, http.StatusOK, map[string]any{
		"counts": map[string]int{
			"running":    statusCounts["running"] + statusCounts["starting"],
			"queued":     statusCounts["queued"],
			"successful": statusCounts["successful"],
			"failed":     statusCounts["failed"] + statusCounts["timeout"],
		},
		"recent_jobs":   recent,
		"upcoming":      upcoming,
		"quick_launch":  quick,
		"notifications": notifications,
		"status_counts": statusCounts,
		"server_time":   sharedNow().UTC().Format(time.RFC3339),
	})
}

func (s *Server) listNotificationItems(ctx context.Context, userID string, limit int) []map[string]any {
	rows, err := s.DB.DB.QueryContext(ctx, `SELECT id,level,title,body,link,read,created_at FROM notifications
		WHERE user_id=? ORDER BY created_at DESC LIMIT ?`, userID, limit)
	if err != nil {
		return []map[string]any{}
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, level, title, body, link, created string
		var read bool
		if err := rows.Scan(&id, &level, &title, &body, &link, &read, &created); err != nil {
			return items
		}
		items = append(items, map[string]any{"id": id, "level": level, "title": title, "body": body,
			"link": link, "read": read, "created_at": created})
	}
	return items
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) < 2 {
		badRequest(w, "search query must contain at least 2 characters")
		return
	}
	like := "%" + q + "%"
	ctx := r.Context()
	// Templates.
	templates := []JobTemplate{}
	tquery := `SELECT t.id FROM job_templates t JOIN projects p ON p.id=t.project_id JOIN playbooks pb ON pb.id=t.playbook_id
		WHERE (t.name LIKE ? OR t.description LIKE ? OR t.category LIKE ? OR p.name LIKE ? OR pb.name LIKE ?)`
	targs := []any{like, like, like, like, like}
	if u.Role != "admin" {
		tquery += ` AND EXISTS (SELECT 1 FROM template_permissions tp WHERE tp.template_id=t.id AND tp.user_id=? AND tp.can_view=1)`
		targs = append(targs, u.ID)
	}
	tquery += ` ORDER BY t.name COLLATE NOCASE LIMIT 10`
	if rows, err := s.DB.DB.QueryContext(ctx, tquery, targs...); err == nil {
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err == nil {
				if t, err := s.loadTemplate(ctx, id); err == nil {
					s.decorateTemplate(ctx, u, &t)
					templates = append(templates, t)
				}
			}
		}
		rows.Close()
	}
	// Jobs.
	clause, jargs := s.jobPermissionWhere(u)
	searchArgs := append(append([]any{}, jargs...), like, like, like)
	jobIDs := []string{}
	rows, err := s.DB.DB.QueryContext(ctx, `SELECT j.id FROM jobs j WHERE `+clause+` AND (j.name LIKE ? OR j.id LIKE ? OR j.playbook_entrypoint LIKE ?)
		ORDER BY j.created_at DESC LIMIT 10`, searchArgs...)
	if err == nil {
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err == nil {
				jobIDs = append(jobIDs, id)
			}
		}
		rows.Close()
	}
	jobs := []JobView{}
	for _, id := range jobIDs {
		if j, err := s.loadJobView(ctx, id); err == nil {
			j.CanCancel = s.canCancelJob(ctx, u, j)
			jobs = append(jobs, j)
		}
	}
	// Projects and playbooks are administrative configuration; include them
	// only for administrators.
	projects := []map[string]any{}
	if u.Role == "admin" {
		rows, err := s.DB.DB.QueryContext(ctx, `SELECT id,name,description FROM projects WHERE name LIKE ? OR description LIKE ? ORDER BY name LIMIT 10`, like, like)
		if err == nil {
			for rows.Next() {
				var id, name, desc string
				if err := rows.Scan(&id, &name, &desc); err == nil {
					projects = append(projects, map[string]any{"id": id, "name": name, "description": desc})
				}
			}
			rows.Close()
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": templates, "jobs": jobs, "projects": projects, "query": q})
}

func sharedNow() time.Time { return time.Now().UTC() }
