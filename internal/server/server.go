// Package server implements the REST API and serves the embedded web UI.
package server

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"ansible-manager/internal/config"
	"ansible-manager/internal/executor"
	"ansible-manager/internal/gitx"
	"ansible-manager/internal/notify"
	"ansible-manager/internal/runtime"
	"ansible-manager/internal/secret"
	"ansible-manager/internal/shared"
	"ansible-manager/internal/store"
	"ansible-manager/internal/tasks"
	"ansible-manager/internal/version"
	"ansible-manager/internal/webdist"
)

type Server struct {
	Cfg     *config.Config
	DB      *store.Store
	Vault   *secret.Vault
	Runtime *runtime.Runtime
	Exec    *executor.Executor
	Git     *gitx.Client
	Tasks   *tasks.Manager
	Log     *slog.Logger
	WebFS   fs.FS
	Started time.Time

	Notifier  JobNotifier
	NotifySvc *notify.Notifier
	Scheduler ScheduleRunner

	setupMu       sync.Mutex
	loginMu       sync.Mutex
	backupMu      sync.Mutex
	assetKitMu    sync.Mutex
	backupRunning bool
	handler       http.Handler
	closeOnce     sync.Once
	stop          chan struct{}
}

// JobNotifier is implemented by the notification service.
type JobNotifier interface {
	JobFinished(ctx context.Context, job executor.Job)
	System(ctx context.Context, event, title, body, link string)
}

// ScheduleRunner is implemented by the scheduler. Kept as an interface to
// avoid a package cycle.
type ScheduleRunner interface {
	OnJobFinished(ctx context.Context, job executor.Job)
	Start(ctx context.Context) error
	Stop()
}

type User struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
	Active   bool   `json:"active"`
	CSRF     string `json:"-"`
}

type ctxKey int

const userKey ctxKey = 1

type apiErrorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Details any    `json:"details,omitempty"`
	} `json:"error"`
}

const sessionCookie = "am_session"

func New(cfg *config.Config, db *store.Store, vault *secret.Vault, rt *runtime.Runtime, ex *executor.Executor, git *gitx.Client, tm *tasks.Manager, log *slog.Logger) *Server {
	s := &Server{Cfg: cfg, DB: db, Vault: vault, Runtime: rt, Exec: ex, Git: git, Tasks: tm, Log: log, Started: time.Now(), stop: make(chan struct{})}
	s.NotifySvc = notify.New(db, vault, log)
	s.Notifier = s.NotifySvc
	s.WebFS = webdist.FS()
	s.Exec.Notify = s.jobNotify
	s.handler = s.buildMux()
	return s
}

func (s *Server) Handler() http.Handler { return s.handler }

func (s *Server) buildMux() http.Handler {
	mux := http.NewServeMux()

	// Public and authentication endpoints.
	mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	mux.HandleFunc("GET /api/v1/setup/status", s.handleSetupStatus)
	mux.HandleFunc("POST /api/v1/setup", s.handleSetup)
	mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/v1/auth/logout", s.require(s.handleLogout))
	mux.HandleFunc("GET /api/v1/auth/me", s.require(s.handleMe))
	mux.HandleFunc("POST /api/v1/auth/password", s.require(s.handleChangePassword))

	// Users, tokens, audit.
	mux.HandleFunc("GET /api/v1/users", s.adminOnly(s.handleListUsers))
	mux.HandleFunc("POST /api/v1/users", s.adminOnly(s.handleCreateUser))
	mux.HandleFunc("PATCH /api/v1/users/{id}", s.adminOnly(s.handleUpdateUser))
	mux.HandleFunc("DELETE /api/v1/users/{id}", s.adminOnly(s.handleDeleteUser))
	mux.HandleFunc("GET /api/v1/api-tokens", s.require(s.handleListTokens))
	mux.HandleFunc("POST /api/v1/api-tokens", s.require(s.handleCreateToken))
	mux.HandleFunc("DELETE /api/v1/api-tokens/{id}", s.require(s.handleRevokeToken))
	mux.HandleFunc("GET /api/v1/audit", s.adminOnly(s.handleAudit))

	// Dashboard, search, notifications, settings.
	mux.HandleFunc("GET /api/v1/dashboard", s.require(s.handleDashboard))
	mux.HandleFunc("GET /api/v1/search", s.require(s.handleSearch))
	mux.HandleFunc("GET /api/v1/notifications", s.require(s.handleListNotifications))
	mux.HandleFunc("POST /api/v1/notifications/read", s.require(s.handleReadNotifications))
	mux.HandleFunc("GET /api/v1/settings", s.adminOnly(s.handleGetSettings))
	mux.HandleFunc("PUT /api/v1/settings", s.adminOnly(s.handleUpdateSettings))
	mux.HandleFunc("GET /api/v1/integrations/assetkit", s.adminOnly(s.handleGetAssetKit))
	mux.HandleFunc("PUT /api/v1/integrations/assetkit", s.adminOnly(s.handlePutAssetKit))
	mux.HandleFunc("POST /api/v1/integrations/assetkit/test", s.adminOnly(s.handleTestAssetKit))
	mux.HandleFunc("POST /api/v1/integrations/assetkit/sync", s.adminOnly(s.handleSyncAssetKit))

	// Credentials and types.
	mux.HandleFunc("GET /api/v1/credential-types", s.adminOnly(s.handleListCredentialTypes))
	mux.HandleFunc("POST /api/v1/credential-types", s.adminOnly(s.handleCreateCredentialType))
	mux.HandleFunc("PATCH /api/v1/credential-types/{id}", s.adminOnly(s.handleUpdateCredentialType))
	mux.HandleFunc("DELETE /api/v1/credential-types/{id}", s.adminOnly(s.handleDeleteCredentialType))
	mux.HandleFunc("GET /api/v1/credentials", s.adminOnly(s.handleListCredentials))
	mux.HandleFunc("POST /api/v1/credentials", s.adminOnly(s.handleCreateCredential))
	mux.HandleFunc("GET /api/v1/credentials/{id}", s.adminOnly(s.handleGetCredential))
	mux.HandleFunc("PATCH /api/v1/credentials/{id}", s.adminOnly(s.handleUpdateCredential))
	mux.HandleFunc("DELETE /api/v1/credentials/{id}", s.adminOnly(s.handleDeleteCredential))

	// Inventories.
	mux.HandleFunc("GET /api/v1/inventories", s.adminOnly(s.handleListInventories))
	mux.HandleFunc("POST /api/v1/inventories", s.adminOnly(s.handleCreateInventory))
	mux.HandleFunc("POST /api/v1/inventories/import", s.adminOnly(s.handleImportInventory))
	mux.HandleFunc("GET /api/v1/inventories/{id}", s.adminOnly(s.handleGetInventory))
	mux.HandleFunc("PUT /api/v1/inventories/{id}", s.adminOnly(s.handleUpdateInventory))
	mux.HandleFunc("DELETE /api/v1/inventories/{id}", s.adminOnly(s.handleDeleteInventory))
	mux.HandleFunc("GET /api/v1/inventories/{id}/export", s.adminOnly(s.handleExportInventory))
	mux.HandleFunc("POST /api/v1/inventories/{id}/validate", s.adminOnly(s.handleValidateInventory))
	mux.HandleFunc("POST /api/v1/inventories/{id}/test", s.adminOnly(s.handleTestHost))
	mux.HandleFunc("POST /api/v1/inventories/{id}/host-keys", s.adminOnly(s.handleTrustInventoryHostKeys))
	mux.HandleFunc("GET /api/v1/inventories/{id}/credentials", s.adminOnly(s.handleGetInventoryCredentials))
	mux.HandleFunc("PUT /api/v1/inventories/{id}/credentials", s.adminOnly(s.handleSetInventoryCredentials))

	// Projects, files, Git and playbooks.
	mux.HandleFunc("GET /api/v1/projects", s.adminOnly(s.handleListProjects))
	mux.HandleFunc("POST /api/v1/projects", s.adminOnly(s.handleCreateProject))
	mux.HandleFunc("POST /api/v1/projects/import", s.adminOnly(s.handleImportProject))
	mux.HandleFunc("GET /api/v1/projects/{id}", s.adminOnly(s.handleGetProject))
	mux.HandleFunc("PATCH /api/v1/projects/{id}", s.adminOnly(s.handleUpdateProject))
	mux.HandleFunc("DELETE /api/v1/projects/{id}", s.adminOnly(s.handleDeleteProject))
	mux.HandleFunc("GET /api/v1/projects/{id}/files", s.adminOnly(s.handleProjectTree))
	mux.HandleFunc("GET /api/v1/projects/{id}/file", s.adminOnly(s.handleGetProjectFile))
	mux.HandleFunc("PUT /api/v1/projects/{id}/file", s.adminOnly(s.handlePutProjectFile))
	mux.HandleFunc("DELETE /api/v1/projects/{id}/file", s.adminOnly(s.handleDeleteProjectFile))
	mux.HandleFunc("POST /api/v1/projects/{id}/directory", s.adminOnly(s.handleCreateProjectDir))
	mux.HandleFunc("POST /api/v1/projects/{id}/upload", s.adminOnly(s.handleUploadProjectFiles))
	mux.HandleFunc("POST /api/v1/projects/{id}/sync", s.adminOnly(s.handleSyncProject))
	mux.HandleFunc("GET /api/v1/projects/{id}/git/log", s.adminOnly(s.handleProjectLog))
	mux.HandleFunc("GET /api/v1/projects/{id}/git/diff", s.adminOnly(s.handleProjectDiff))
	mux.HandleFunc("GET /api/v1/projects/{id}/git/file", s.adminOnly(s.handleProjectFileAtCommit))
	mux.HandleFunc("POST /api/v1/projects/{id}/git/restore", s.adminOnly(s.handleProjectRestore))
	mux.HandleFunc("POST /api/v1/projects/{id}/syntax-check", s.adminOnly(s.handleSyntaxCheck))
	mux.HandleFunc("GET /api/v1/projects/{id}/playbooks", s.adminOnly(s.handleListPlaybooks))
	mux.HandleFunc("POST /api/v1/projects/{id}/playbooks", s.adminOnly(s.handleCreatePlaybook))
	mux.HandleFunc("PATCH /api/v1/playbooks/{id}", s.adminOnly(s.handleUpdatePlaybook))
	mux.HandleFunc("DELETE /api/v1/playbooks/{id}", s.adminOnly(s.handleDeletePlaybook))

	// Python and environments.
	mux.HandleFunc("GET /api/v1/python", s.adminOnly(s.handlePythonOverview))
	mux.HandleFunc("GET /api/v1/python/available", s.adminOnly(s.handleAvailablePython))
	mux.HandleFunc("POST /api/v1/python/install", s.adminOnly(s.handleInstallPython))
	mux.HandleFunc("POST /api/v1/python/{id}/validate", s.adminOnly(s.handleValidatePython))
	mux.HandleFunc("DELETE /api/v1/python/{id}", s.adminOnly(s.handleRemovePython))
	mux.HandleFunc("POST /api/v1/python/check-updates", s.adminOnly(s.handleCheckPythonUpdates))
	mux.HandleFunc("GET /api/v1/ansible/available", s.adminOnly(s.handleAvailableAnsible))
	mux.HandleFunc("GET /api/v1/environments", s.adminOnly(s.handleListEnvironments))
	mux.HandleFunc("POST /api/v1/environments", s.adminOnly(s.handleCreateEnvironment))
	mux.HandleFunc("GET /api/v1/environments/{id}", s.adminOnly(s.handleGetEnvironment))
	mux.HandleFunc("PATCH /api/v1/environments/{id}", s.adminOnly(s.handleUpdateEnvironment))
	mux.HandleFunc("DELETE /api/v1/environments/{id}", s.adminOnly(s.handleDeleteEnvironment))
	mux.HandleFunc("POST /api/v1/environments/{id}/validate", s.adminOnly(s.handleValidateEnvironment))
	mux.HandleFunc("POST /api/v1/environments/{id}/rebuild", s.adminOnly(s.handleRebuildEnvironment))
	mux.HandleFunc("GET /api/v1/environments/{id}/log", s.adminOnly(s.handleEnvironmentLog))
	mux.HandleFunc("GET /api/v1/environments/{id}/packages", s.adminOnly(s.handleListPackages))
	mux.HandleFunc("POST /api/v1/environments/{id}/packages", s.adminOnly(s.handleInstallPackages))
	mux.HandleFunc("POST /api/v1/environments/{id}/packages/remove", s.adminOnly(s.handleRemovePackage))
	mux.HandleFunc("GET /api/v1/environments/{id}/packages/outdated", s.adminOnly(s.handleOutdatedPackages))
	mux.HandleFunc("GET /api/v1/environments/{id}/snapshots", s.adminOnly(s.handleListSnapshots))
	mux.HandleFunc("POST /api/v1/environments/{id}/snapshots/{snapshotID}/rollback", s.adminOnly(s.handleRollbackSnapshot))
	mux.HandleFunc("GET /api/v1/environments/{id}/galaxy", s.adminOnly(s.handleGalaxyInstalled))
	mux.HandleFunc("GET /api/v1/environments/{id}/galaxy/search", s.adminOnly(s.handleGalaxySearch))
	mux.HandleFunc("GET /api/v1/environments/{id}/galaxy/versions", s.adminOnly(s.handleGalaxyVersions))
	mux.HandleFunc("POST /api/v1/environments/{id}/galaxy/install", s.adminOnly(s.handleGalaxyInstall))
	mux.HandleFunc("POST /api/v1/environments/{id}/galaxy/remove", s.adminOnly(s.handleGalaxyRemove))
	mux.HandleFunc("POST /api/v1/environments/{id}/galaxy/requirements", s.adminOnly(s.handleGalaxyImportRequirements))
	mux.HandleFunc("GET /api/v1/environments/{id}/galaxy/requirements", s.adminOnly(s.handleGalaxyGenerateRequirements))
	mux.HandleFunc("GET /api/v1/environments/{id}/updates", s.adminOnly(s.handleEnvironmentUpdates))

	// Job templates and sharing.
	mux.HandleFunc("GET /api/v1/job-templates", s.require(s.handleListTemplates))
	mux.HandleFunc("POST /api/v1/job-templates", s.adminOnly(s.handleCreateTemplate))
	mux.HandleFunc("GET /api/v1/job-templates/{id}", s.require(s.handleGetTemplate))
	mux.HandleFunc("PATCH /api/v1/job-templates/{id}", s.adminOnly(s.handleUpdateTemplate))
	mux.HandleFunc("DELETE /api/v1/job-templates/{id}", s.adminOnly(s.handleDeleteTemplate))
	mux.HandleFunc("POST /api/v1/job-templates/{id}/run", s.require(s.handleRunTemplate))
	mux.HandleFunc("GET /api/v1/job-templates/{id}/permissions", s.adminOnly(s.handleGetTemplatePermissions))
	mux.HandleFunc("PUT /api/v1/job-templates/{id}/permissions", s.adminOnly(s.handleSetTemplatePermissions))
	mux.HandleFunc("POST /api/v1/job-templates/{id}/favorite", s.require(s.handleFavorite))
	mux.HandleFunc("DELETE /api/v1/job-templates/{id}/favorite", s.require(s.handleUnfavorite))
	mux.HandleFunc("GET /api/v1/template-categories", s.require(s.handleCategories))
	mux.HandleFunc("GET /api/v1/run-options", s.require(s.handleRunOptions))
	mux.HandleFunc("GET /api/v1/run-options/targets", s.require(s.handleRunTargets))

	// Jobs, history and live output.
	mux.HandleFunc("GET /api/v1/jobs", s.require(s.handleListJobs))
	mux.HandleFunc("POST /api/v1/jobs", s.adminOnly(s.handleDirectRun))
	mux.HandleFunc("GET /api/v1/jobs/{id}", s.require(s.handleGetJob))
	mux.HandleFunc("GET /api/v1/jobs/{id}/events", s.require(s.handleJobEvents))
	mux.HandleFunc("GET /api/v1/jobs/{id}/events/stream", s.require(s.handleJobStream))
	mux.HandleFunc("GET /api/v1/jobs/{id}/log", s.require(s.handleJobLog))
	mux.HandleFunc("POST /api/v1/jobs/{id}/cancel", s.require(s.handleCancelJob))

	// Schedules.
	mux.HandleFunc("GET /api/v1/schedules", s.require(s.handleListSchedules))
	mux.HandleFunc("POST /api/v1/schedules", s.require(s.handleCreateSchedule))
	mux.HandleFunc("GET /api/v1/schedules/{id}", s.require(s.handleGetSchedule))
	mux.HandleFunc("PATCH /api/v1/schedules/{id}", s.require(s.handleUpdateSchedule))
	mux.HandleFunc("DELETE /api/v1/schedules/{id}", s.require(s.handleDeleteSchedule))

	// Tasks (progress) and backups.
	mux.HandleFunc("GET /api/v1/tasks/{id}", s.require(s.handleGetTask))
	mux.HandleFunc("GET /api/v1/tasks/{id}/events", s.require(s.handleTaskEvents))
	mux.HandleFunc("GET /api/v1/backups", s.adminOnly(s.handleListBackups))
	mux.HandleFunc("POST /api/v1/backups", s.adminOnly(s.handleCreateBackup))
	mux.HandleFunc("GET /api/v1/backups/{id}/download", s.adminOnly(s.handleDownloadBackup))
	mux.HandleFunc("DELETE /api/v1/backups/{id}", s.adminOnly(s.handleDeleteBackup))

	// API documentation.
	mux.HandleFunc("GET /api/v1/openapi.json", s.require(s.handleOpenAPI))
	mux.HandleFunc("GET /api/v1/docs", s.handleSwaggerUI)

	// Embedded UI.
	mux.HandleFunc("GET /swagger/", s.handleSwaggerAssets)
	mux.HandleFunc("/", s.handleSPA)

	return s.securityHeaders(s.logRequests(s.authenticate(mux)))
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok", "version": version.Version, "time": shared.Now(),
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}
func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = 200
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += n
	return n, err
}
func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if strings.HasPrefix(r.URL.Path, "/api/") {
			s.Log.Info("http request", "method", r.Method, "path", r.URL.Path, "status", rec.status,
				"duration_ms", time.Since(start).Milliseconds(), "bytes", rec.bytes,
				"remote", clientIP(r, s.Cfg.Security.TrustProxy))
		}
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
			h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		} else {
			h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'self'; frame-ancestors 'none'")
		}
		next.ServeHTTP(w, r)
	})
}

func clientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if v := r.Header.Get("X-Forwarded-For"); v != "" {
			parts := strings.Split(v, ",")
			return strings.TrimSpace(parts[0])
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(true)
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string, details any) {
	var body apiErrorBody
	body.Error.Code = code
	body.Error.Message = message
	body.Error.Details = details
	writeJSON(w, status, body)
}

func badRequest(w http.ResponseWriter, message string) {
	writeError(w, http.StatusBadRequest, "invalid_request", message, nil)
}

func notFound(w http.ResponseWriter, message string) {
	if message == "" {
		message = "not found"
	}
	writeError(w, http.StatusNotFound, "not_found", message, nil)
}

func forbidden(w http.ResponseWriter) {
	writeError(w, http.StatusForbidden, "forbidden", "You do not have permission to perform this action", nil)
}

func conflict(w http.ResponseWriter, message string) {
	writeError(w, http.StatusConflict, "conflict", message, nil)
}

func internalError(w http.ResponseWriter, log *slog.Logger, err error) {
	log.Error("internal server error", "error", err)
	writeError(w, http.StatusInternalServerError, "internal_error", "An internal error occurred", nil)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		badRequest(w, "request body is required")
		return false
	}
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 4<<20))
	if err := dec.Decode(dst); err != nil {
		badRequest(w, "invalid JSON: "+err.Error())
		return false
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		badRequest(w, "request body must contain exactly one JSON object")
		return false
	}
	return true
}

func pageParams(r *http.Request) (page, size int, offset int) {
	page, _ = strconv.Atoi(r.URL.Query().Get("page"))
	size, _ = strconv.Atoi(r.URL.Query().Get("page_size"))
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 25
	}
	if size > 200 {
		size = 200
	}
	return page, size, (page - 1) * size
}

func (s *Server) require(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, _ := r.Context().Value(userKey).(User)
		if u.ID == "" {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "Authentication required", nil)
			return
		}
		h(w, r)
	}
}

func (s *Server) adminOnly(h http.HandlerFunc) http.HandlerFunc {
	return s.require(func(w http.ResponseWriter, r *http.Request) {
		u, _ := r.Context().Value(userKey).(User)
		if u.Role != "admin" {
			forbidden(w)
			return
		}
		h(w, r)
	})
}

func currentUser(r *http.Request) User {
	u, _ := r.Context().Value(userKey).(User)
	return u
}

// authenticate resolves sessions and API tokens. It does not reject anonymous
// requests; require/adminOnly enforce authorization.
func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		public := map[string]bool{
			"GET /api/v1/health": true, "GET /api/v1/setup/status": true,
			"POST /api/v1/setup": true, "POST /api/v1/auth/login": true,
		}
		key := r.Method + " " + r.URL.Path
		isAPI := strings.HasPrefix(r.URL.Path, "/api/v1/")
		if !isAPI || public[key] {
			next.ServeHTTP(w, r)
			return
		}
		authed := false
		if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
			token := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
			if u, csrf, ok := s.lookupAPIToken(r.Context(), token); ok {
				u.CSRF = csrf
				r = r.WithContext(context.WithValue(r.Context(), userKey, u))
				authed = true
			}
		}
		if !authed {
			if c, err := r.Cookie(sessionCookie); err == nil {
				if u, ok := s.lookupSession(r.Context(), c.Value); ok {
					r = r.WithContext(context.WithValue(r.Context(), userKey, u))
					authed = true
					// CSRF protection for cookie-authenticated state changes.
					if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
						header := r.Header.Get("X-CSRF-Token")
						if header == "" || subtle.ConstantTimeCompare([]byte(header), []byte(u.CSRF)) != 1 {
							writeError(w, http.StatusForbidden, "csrf_failed", "Missing or invalid CSRF token", nil)
							return
						}
						if !sameOrigin(r) {
							writeError(w, http.StatusForbidden, "origin_mismatch", "Cross-origin request rejected", nil)
							return
						}
					}
				}
			}
		}
		if !authed {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "Authentication required", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		origin = r.Header.Get("Referer")
	}
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	host := r.Host
	return strings.EqualFold(u.Host, host)
}

func (s *Server) lookupSession(ctx context.Context, token string) (User, bool) {
	hash := authHash(token)
	var u User
	var csrf, expires string
	err := s.DB.DB.QueryRowContext(ctx, `SELECT u.id,u.username,u.role,u.active,s.csrf_token,s.expires_at
		FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.id=?`, hash).
		Scan(&u.ID, &u.Username, &u.Role, &u.Active, &csrf, &expires)
	if err != nil || !u.Active {
		return User{}, false
	}
	exp, err := shared.ParseTime(expires)
	if err != nil || exp.Before(time.Now()) {
		_, _ = s.DB.DB.ExecContext(ctx, `DELETE FROM sessions WHERE id=?`, hash)
		return User{}, false
	}
	u.CSRF = csrf
	_, _ = s.DB.DB.ExecContext(ctx, `UPDATE sessions SET last_seen_at=? WHERE id=? AND last_seen_at < ?`,
		shared.Now(), hash, time.Now().Add(-5*time.Minute).UTC().Format(time.RFC3339Nano))
	return u, true
}

func authHash(token string) string {
	// Implemented in auth.go to keep this file focused on HTTP plumbing.
	return passwordHashToken(token)
}

func (s *Server) lookupAPIToken(ctx context.Context, token string) (User, string, bool) {
	if !strings.HasPrefix(token, "am_") {
		return User{}, "", false
	}
	hash := authHash(token)
	var u User
	var expires sql.NullString
	err := s.DB.DB.QueryRowContext(ctx, `SELECT u.id,u.username,u.role,u.active,t.expires_at
		FROM api_tokens t JOIN users u ON u.id=t.user_id WHERE t.token_hash=?`, hash).
		Scan(&u.ID, &u.Username, &u.Role, &u.Active, &expires)
	if err != nil || !u.Active {
		return User{}, "", false
	}
	if expires.Valid && expires.String != "" {
		exp, err := shared.ParseTime(expires.String)
		if err != nil || exp.Before(time.Now()) {
			return User{}, "", false
		}
	}
	_, _ = s.DB.DB.ExecContext(ctx, `UPDATE api_tokens SET last_used_at=? WHERE token_hash=?`, shared.Now(), hash)
	return u, "", true
}

func (s *Server) closeSession(ctx context.Context, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		_, _ = s.DB.DB.ExecContext(ctx, `DELETE FROM sessions WHERE id=?`, authHash(c.Value))
	}
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/", HttpOnly: true,
		Secure: s.Cfg.Session.SecureCookies, SameSite: http.SameSiteLaxMode,
		Expires: time.Now().Add(time.Duration(s.Cfg.Session.TTLHours) * time.Hour),
		MaxAge:  s.Cfg.Session.TTLHours * 3600,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", HttpOnly: true,
		Secure: s.Cfg.Session.SecureCookies, SameSite: http.SameSiteLaxMode, MaxAge: -1})
}

// close shuts down background loops.
func (s *Server) Close() {
	s.closeOnce.Do(func() { close(s.stop) })
}
