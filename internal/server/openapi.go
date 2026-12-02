package server

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"
)

func (s *Server) openAPISpec() map[string]any {
	paths := map[string]any{}
	add := func(p, method, summary, tag string, secured bool) {
		item, _ := paths[p].(map[string]any)
		if item == nil {
			item = map[string]any{}
			paths[p] = item
		}
		op := map[string]any{
			"summary": summary,
			"tags":    []string{tag},
			"responses": map[string]any{
				"200": map[string]any{"description": "Successful response"},
				"400": map[string]any{"description": "Invalid request"},
				"401": map[string]any{"description": "Authentication required"},
				"403": map[string]any{"description": "Forbidden"},
			},
		}
		if secured {
			op["security"] = []any{map[string]any{"cookieAuth": []string{}}, map[string]any{"bearerAuth": []string{}}}
		}
		if method != "get" && method != "delete" {
			op["requestBody"] = map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "object"}}}}
		}
		item[method] = op
	}
	add("/api/v1/health", "get", "Health check", "System", false)
	add("/api/v1/setup/status", "get", "Setup status", "System", false)
	add("/api/v1/setup", "post", "Create the first administrator", "System", false)
	add("/api/v1/auth/login", "post", "Log in with username and password", "Authentication", false)
	add("/api/v1/auth/logout", "post", "End the current session", "Authentication", true)
	add("/api/v1/auth/me", "get", "Current user and CSRF token", "Authentication", true)
	add("/api/v1/auth/password", "post", "Change own password", "Authentication", true)
	add("/api/v1/users", "get", "List users", "Users", true)
	add("/api/v1/users", "post", "Create a user", "Users", true)
	add("/api/v1/users/{id}", "patch", "Update a user", "Users", true)
	add("/api/v1/users/{id}", "delete", "Delete a user", "Users", true)
	add("/api/v1/api-tokens", "get", "List own API tokens", "API tokens", true)
	add("/api/v1/api-tokens", "post", "Create an API token (shown once)", "API tokens", true)
	add("/api/v1/api-tokens/{id}", "delete", "Revoke an API token", "API tokens", true)
	add("/api/v1/dashboard", "get", "Dashboard data", "Dashboard", true)
	add("/api/v1/search", "get", "Search templates, jobs and projects", "Dashboard", true)
	add("/api/v1/notifications", "get", "List own notifications", "Notifications", true)
	add("/api/v1/notifications/read", "post", "Mark notifications as read", "Notifications", true)
	add("/api/v1/settings", "get", "Get system settings", "Settings", true)
	add("/api/v1/settings", "put", "Update system settings", "Settings", true)
	add("/api/v1/integrations/assetkit", "get", "Get AssetKit integration settings", "Integrations", true)
	add("/api/v1/integrations/assetkit", "put", "Configure AssetKit synchronization", "Integrations", true)
	add("/api/v1/integrations/assetkit/test", "post", "Test the AssetKit connection", "Integrations", true)
	add("/api/v1/integrations/assetkit/sync", "post", "Synchronize enabled AssetKit assets into selected inventories", "Integrations", true)
	add("/api/v1/audit", "get", "List audit log entries", "Audit", true)
	add("/api/v1/credential-types", "get", "List credential types", "Credentials", true)
	add("/api/v1/credential-types", "post", "Create a custom credential type", "Credentials", true)
	add("/api/v1/credential-types/{id}", "patch", "Update a custom credential type", "Credentials", true)
	add("/api/v1/credential-types/{id}", "delete", "Delete a custom credential type", "Credentials", true)
	add("/api/v1/credentials", "get", "List credentials (no secrets)", "Credentials", true)
	add("/api/v1/credentials", "post", "Create a credential", "Credentials", true)
	add("/api/v1/credentials/{id}", "get", "Get credential metadata (no secrets)", "Credentials", true)
	add("/api/v1/credentials/{id}", "patch", "Update a credential", "Credentials", true)
	add("/api/v1/credentials/{id}", "delete", "Delete a credential", "Credentials", true)
	add("/api/v1/inventories", "get", "List inventories", "Inventories", true)
	add("/api/v1/inventories", "post", "Create an inventory", "Inventories", true)
	add("/api/v1/inventories/import", "post", "Import an INI or YAML inventory", "Inventories", true)
	add("/api/v1/inventories/{id}", "get", "Get inventory with parsed groups and hosts", "Inventories", true)
	add("/api/v1/inventories/{id}", "put", "Update inventory (optimistic locking)", "Inventories", true)
	add("/api/v1/inventories/{id}", "delete", "Delete an inventory", "Inventories", true)
	add("/api/v1/inventories/{id}/export", "get", "Export inventory as YAML or INI", "Inventories", true)
	add("/api/v1/inventories/{id}/validate", "post", "Validate with ansible-inventory", "Inventories", true)
	add("/api/v1/inventories/{id}/test", "post", "Test connectivity to one host", "Inventories", true)
	add("/api/v1/inventories/{id}/host-keys", "post", "Scan and trust SSH host keys for inventory hosts", "Inventories", true)
	add("/api/v1/inventories/{id}/credentials", "get", "List credential assignments", "Inventories", true)
	add("/api/v1/inventories/{id}/credentials", "put", "Replace credential assignments", "Inventories", true)
	add("/api/v1/projects", "get", "List projects", "Projects", true)
	add("/api/v1/projects", "post", "Create a project", "Projects", true)
	add("/api/v1/projects/import", "post", "Import a ZIP project", "Projects", true)
	add("/api/v1/projects/{id}", "get", "Get project", "Projects", true)
	add("/api/v1/projects/{id}", "patch", "Update project", "Projects", true)
	add("/api/v1/projects/{id}", "delete", "Delete project", "Projects", true)
	add("/api/v1/projects/{id}/files", "get", "List project files", "Projects", true)
	add("/api/v1/projects/{id}/file", "get", "Read a project file", "Projects", true)
	add("/api/v1/projects/{id}/file", "put", "Write a project file", "Projects", true)
	add("/api/v1/projects/{id}/file", "delete", "Delete a project file", "Projects", true)
	add("/api/v1/projects/{id}/directory", "post", "Create a project directory", "Projects", true)
	add("/api/v1/projects/{id}/upload", "post", "Upload project files", "Projects", true)
	add("/api/v1/projects/{id}/sync", "post", "Synchronize an external Git repository", "Projects", true)
	add("/api/v1/projects/{id}/git/log", "get", "Internal Git history", "Projects", true)
	add("/api/v1/projects/{id}/git/diff", "get", "Show commit diff", "Projects", true)
	add("/api/v1/projects/{id}/git/file", "get", "Read a file at a commit", "Projects", true)
	add("/api/v1/projects/{id}/git/restore", "post", "Restore a project version", "Projects", true)
	add("/api/v1/projects/{id}/syntax-check", "post", "Run ansible-playbook --syntax-check", "Projects", true)
	add("/api/v1/projects/{id}/playbooks", "get", "List registered playbooks", "Playbooks", true)
	add("/api/v1/projects/{id}/playbooks", "post", "Register a playbook entrypoint", "Playbooks", true)
	add("/api/v1/playbooks/{id}", "patch", "Update a playbook entrypoint", "Playbooks", true)
	add("/api/v1/playbooks/{id}", "delete", "Delete a playbook entrypoint", "Playbooks", true)
	add("/api/v1/python", "get", "Installed portable Python versions", "Runtime", true)
	add("/api/v1/python/available", "get", "Available portable Python versions", "Runtime", true)
	add("/api/v1/python/install", "post", "Install portable Python (async task)", "Runtime", true)
	add("/api/v1/python/{id}/validate", "post", "Validate a Python installation", "Runtime", true)
	add("/api/v1/python/{id}", "delete", "Remove an unused Python installation", "Runtime", true)
	add("/api/v1/python/check-updates", "post", "Check for Python updates", "Runtime", true)
	add("/api/v1/ansible/available", "get", "Available ansible-core versions", "Runtime", true)
	add("/api/v1/environments", "get", "List execution environments", "Environments", true)
	add("/api/v1/environments", "post", "Create execution environment (async)", "Environments", true)
	add("/api/v1/environments/{id}", "get", "Get execution environment", "Environments", true)
	add("/api/v1/environments/{id}", "patch", "Update or rebuild execution environment", "Environments", true)
	add("/api/v1/environments/{id}", "delete", "Delete execution environment", "Environments", true)
	add("/api/v1/environments/{id}/validate", "post", "Validate execution environment", "Environments", true)
	add("/api/v1/environments/{id}/rebuild", "post", "Rebuild execution environment", "Environments", true)
	add("/api/v1/environments/{id}/packages", "get", "List Python packages", "Environments", true)
	add("/api/v1/environments/{id}/packages", "post", "Install or update Python packages", "Environments", true)
	add("/api/v1/environments/{id}/packages/remove", "post", "Remove a Python package", "Environments", true)
	add("/api/v1/environments/{id}/packages/outdated", "get", "List outdated Python packages", "Environments", true)
	add("/api/v1/environments/{id}/snapshots", "get", "List dependency snapshots", "Environments", true)
	add("/api/v1/environments/{id}/snapshots/{snapshotID}/rollback", "post", "Roll back dependencies", "Environments", true)
	add("/api/v1/environments/{id}/galaxy", "get", "Installed Galaxy roles and collections", "Galaxy", true)
	add("/api/v1/environments/{id}/galaxy/search", "get", "Search Galaxy", "Galaxy", true)
	add("/api/v1/environments/{id}/galaxy/versions", "get", "List Galaxy versions", "Galaxy", true)
	add("/api/v1/environments/{id}/galaxy/install", "post", "Install Galaxy content", "Galaxy", true)
	add("/api/v1/environments/{id}/galaxy/remove", "post", "Remove Galaxy content", "Galaxy", true)
	add("/api/v1/environments/{id}/galaxy/requirements", "get", "Generate requirements.yml", "Galaxy", true)
	add("/api/v1/environments/{id}/galaxy/requirements", "post", "Install requirements.yml", "Galaxy", true)
	add("/api/v1/environments/{id}/updates", "get", "Check available runtime updates", "Environments", true)
	add("/api/v1/job-templates", "get", "List permitted job templates", "Job templates", true)
	add("/api/v1/job-templates", "post", "Create job template", "Job templates", true)
	add("/api/v1/job-templates/{id}", "get", "Get job template", "Job templates", true)
	add("/api/v1/job-templates/{id}", "patch", "Update job template", "Job templates", true)
	add("/api/v1/job-templates/{id}", "delete", "Delete job template", "Job templates", true)
	add("/api/v1/job-templates/{id}/run", "post", "Run job template", "Job templates", true)
	add("/api/v1/job-templates/{id}/permissions", "get", "Get template grants", "Job templates", true)
	add("/api/v1/job-templates/{id}/permissions", "put", "Replace template grants", "Job templates", true)
	add("/api/v1/job-templates/{id}/favorite", "post", "Mark template as favorite", "Job templates", true)
	add("/api/v1/job-templates/{id}/favorite", "delete", "Remove template favorite", "Job templates", true)
	add("/api/v1/template-categories", "get", "List template categories", "Job templates", true)
	add("/api/v1/jobs", "get", "List execution history", "Jobs", true)
	add("/api/v1/jobs", "post", "Direct playbook execution (admin)", "Jobs", true)
	add("/api/v1/jobs/{id}", "get", "Get job details", "Jobs", true)
	add("/api/v1/jobs/{id}/events", "get", "Get structured job events", "Jobs", true)
	add("/api/v1/jobs/{id}/events/stream", "get", "Live job events via server-sent events", "Jobs", true)
	add("/api/v1/jobs/{id}/log", "get", "Download raw job log", "Jobs", true)
	add("/api/v1/jobs/{id}/cancel", "post", "Cancel a job", "Jobs", true)
	add("/api/v1/schedules", "get", "List schedules", "Schedules", true)
	add("/api/v1/schedules", "post", "Create schedule", "Schedules", true)
	add("/api/v1/schedules/{id}", "get", "Get schedule", "Schedules", true)
	add("/api/v1/schedules/{id}", "patch", "Update schedule", "Schedules", true)
	add("/api/v1/schedules/{id}", "delete", "Delete schedule", "Schedules", true)
	add("/api/v1/tasks/{id}", "get", "Get async task status", "Tasks", true)
	add("/api/v1/tasks/{id}/events", "get", "Live async task progress (SSE)", "Tasks", true)
	add("/api/v1/backups", "get", "List backups", "Backups", true)
	add("/api/v1/backups", "post", "Create encrypted backup", "Backups", true)
	add("/api/v1/backups/{id}/download", "get", "Download encrypted backup", "Backups", true)
	add("/api/v1/backups/{id}", "delete", "Delete backup", "Backups", true)
	add("/api/v1/openapi.json", "get", "This OpenAPI document", "System", true)
	spec := map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{
			"title":       "Ansible Manager API",
			"version":     "1.0.0",
			"description": "REST API for ansible-manager. Cookie-authenticated state-changing requests require the X-CSRF-Token header returned by /api/v1/auth/me. API tokens use Authorization: Bearer <token> and do not require CSRF.",
		},
		"servers": []any{map[string]any{"url": "/"}},
		"components": map[string]any{
			"securitySchemes": map[string]any{
				"cookieAuth": map[string]any{"type": "apiKey", "in": "cookie", "name": sessionCookie},
				"bearerAuth": map[string]any{"type": "http", "scheme": "bearer"},
			},
		},
		"paths": paths,
	}
	return spec
}

func (s *Server) handleOpenAPI(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.openAPISpec())
}

func (s *Server) handleSwaggerUI(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/swagger/", http.StatusSeeOther)
}

func (s *Server) handleSwaggerAssets(w http.ResponseWriter, r *http.Request) {
	sub, err := fs.Sub(s.WebFS, "swagger")
	if err != nil {
		notFound(w, "API documentation is not embedded in this build")
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, "/swagger/")
	if rel == "" || rel == "index.html" {
		data, err := fs.ReadFile(sub, "index.html")
		if err != nil {
			notFound(w, "API documentation is not embedded in this build")
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeContent(w, r, "index.html", time.Now(), bytes.NewReader(data))
		return
	}
	http.StripPrefix("/swagger/", http.FileServer(http.FS(sub))).ServeHTTP(w, r)
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		notFound(w, "API endpoint not found")
		return
	}
	if r.URL.Path == "/swagger" {
		http.Redirect(w, r, "/swagger/", http.StatusSeeOther)
		return
	}
	clean := path.Clean("/" + strings.TrimPrefix(r.URL.Path, "/"))
	rel := strings.TrimPrefix(clean, "/")
	if rel == "" {
		rel = "index.html"
	}
	data, err := fs.ReadFile(s.WebFS, rel)
	if err != nil || rel == "index.html" {
		data, err = fs.ReadFile(s.WebFS, "index.html")
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "ui_missing", "The embedded web UI is missing from this build", nil)
			return
		}
		rel = "index.html"
	}
	ctype := mime.TypeByExtension(path.Ext(rel))
	if ctype == "" {
		ctype = http.DetectContentType(data)
	}
	w.Header().Set("Content-Type", ctype)
	if strings.HasPrefix(rel, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	http.ServeContent(w, r, rel, time.Now(), bytes.NewReader(data))
}

var _ = json.Marshal
