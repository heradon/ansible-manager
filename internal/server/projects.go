package server

import (
	"archive/zip"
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
	"strconv"
	"strings"
	"time"

	"ansible-manager/internal/cron"
	"ansible-manager/internal/gitx"
	"ansible-manager/internal/inventory"
	"ansible-manager/internal/shared"
)

type projectView struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Description     string `json:"description"`
	SourceType      string `json:"source_type"`
	GitURL          string `json:"git_url"`
	GitBranch       string `json:"git_branch"`
	GitCredentialID string `json:"git_credential_id,omitempty"`
	SyncCron        string `json:"sync_cron"`
	SyncEnabled     bool   `json:"sync_enabled"`
	LastSyncAt      string `json:"last_sync_at,omitempty"`
	LastSyncError   string `json:"last_sync_error,omitempty"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
	Head            string `json:"head,omitempty"`
	Dirty           bool   `json:"dirty"`
	PlaybookCount   int    `json:"playbook_count"`
	TemplateCount   int    `json:"template_count"`
	HasRequirements bool   `json:"has_requirements"`
}

func (s *Server) projectDir(ctx context.Context, id string) (string, error) {
	var n int
	if err := s.DB.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM projects WHERE id=?`, id).Scan(&n); err != nil {
		return "", err
	}
	if n == 0 {
		return "", errors.New("project not found")
	}
	return s.Runtime.ResolveDataRel(filepath.ToSlash(filepath.Join("projects", id)))
}

func (s *Server) viewProject(ctx context.Context, id string) (projectView, error) {
	var p projectView
	var gitCred, lastSync sql.NullString
	err := s.DB.DB.QueryRowContext(ctx, `SELECT id,name,description,source_type,git_url,git_branch,git_credential_id,sync_cron,sync_enabled,
		last_sync_at,last_sync_error,created_at,updated_at,
		(SELECT COUNT(1) FROM playbooks pb WHERE pb.project_id=p.id),
		(SELECT COUNT(1) FROM job_templates jt WHERE jt.project_id=p.id)
		FROM projects p WHERE id=?`, id).
		Scan(&p.ID, &p.Name, &p.Description, &p.SourceType, &p.GitURL, &p.GitBranch, &gitCred, &p.SyncCron, &p.SyncEnabled,
			&lastSync, &p.LastSyncError, &p.CreatedAt, &p.UpdatedAt, &p.PlaybookCount, &p.TemplateCount)
	if errors.Is(err, sql.ErrNoRows) {
		return p, errors.New("project not found")
	}
	if err != nil {
		return p, err
	}
	p.GitCredentialID = gitCred.String
	p.LastSyncAt = lastSync.String
	dir, err := s.Runtime.ResolveDataRel(filepath.ToSlash(filepath.Join("projects", id)))
	if err == nil {
		if head, dirty, gerr := s.Git.Status(ctx, dir); gerr == nil {
			p.Head = head
			p.Dirty = dirty
		}
		if _, err := os.Stat(filepath.Join(dir, "requirements.yml")); err == nil {
			p.HasRequirements = true
		}
	}
	return p, nil
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	page, size, offset := pageParams(r)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	where := "1=1"
	args := []any{}
	if q != "" {
		where = "(name LIKE ? OR description LIKE ? OR git_url LIKE ?)"
		like := "%" + q + "%"
		args = append(args, like, like, like)
	}
	var total int
	if err := s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM projects WHERE `+where, args...).Scan(&total); err != nil {
		internalError(w, s.Log, err)
		return
	}
	args = append(args, size, offset)
	rows, err := s.DB.DB.QueryContext(r.Context(), `SELECT id FROM projects WHERE `+where+` ORDER BY name COLLATE NOCASE LIMIT ? OFFSET ?`, args...)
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
	items := []projectView{}
	for _, id := range ids {
		if p, err := s.viewProject(r.Context(), id); err == nil {
			items = append(items, p)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "page": page, "page_size": size})
}

func (s *Server) handleGetProject(w http.ResponseWriter, r *http.Request) {
	p, err := s.viewProject(r.Context(), r.PathValue("id"))
	if err != nil {
		notFound(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, p)
}

type projectCreateRequest struct {
	Name            string `json:"name"`
	Description     string `json:"description"`
	SourceType      string `json:"source_type"`
	GitURL          string `json:"git_url"`
	GitBranch       string `json:"git_branch"`
	GitCredentialID string `json:"git_credential_id"`
	SyncCron        string `json:"sync_cron"`
	SyncEnabled     bool   `json:"sync_enabled"`
}

func (s *Server) gitAuth(ctx context.Context, credentialID string) (*gitx.Auth, error) {
	if credentialID == "" {
		return nil, nil
	}
	var typ, encrypted string
	err := s.DB.DB.QueryRowContext(ctx, `SELECT type,encrypted_data FROM credentials WHERE id=?`, credentialID).Scan(&typ, &encrypted)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("Git credential not found")
	}
	if err != nil {
		return nil, err
	}
	payload, err := s.Vault.DecryptJSON(encrypted)
	if err != nil {
		return nil, err
	}
	str := func(k string) string {
		if v, ok := payload[k]; ok && v != nil {
			return fmt.Sprint(v)
		}
		return ""
	}
	switch typ {
	case "git":
		return &gitx.Auth{Username: str("username"), Password: str("password")}, nil
	case "git_token":
		return &gitx.Auth{Username: "x-access-token", Password: str("token")}, nil
	case "ssh_key":
		if str("passphrase") != "" {
			return nil, errors.New("encrypted SSH keys are not supported for Git synchronisation; use an HTTPS token or an unencrypted key")
		}
		return &gitx.Auth{Username: str("username"), PrivateKey: str("private_key")}, nil
	default:
		return nil, errors.New("assigned credential is not a Git or SSH key credential")
	}
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	var req projectCreateRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if !validDisplayName(req.Name) {
		badRequest(w, "project name must be 1-100 characters and contain only letters, digits, spaces, dots, underscores or dashes")
		return
	}
	if req.SourceType == "" {
		req.SourceType = "local"
	}
	if req.SourceType != "local" && req.SourceType != "git" {
		badRequest(w, "source_type must be local or git")
		return
	}
	if req.SyncCron != "" {
		if err := cron.Validate(req.SyncCron); err != nil {
			badRequest(w, "invalid sync cron: "+err.Error())
			return
		}
	}
	var duplicate int
	_ = s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM projects WHERE name=? COLLATE NOCASE`, req.Name).Scan(&duplicate)
	if duplicate > 0 {
		conflict(w, "a project with this name already exists")
		return
	}
	id := shared.NewID()
	now := shared.Now()
	u := currentUser(r)
	var dir string
	var err error
	if req.SourceType == "git" {
		if err := gitx.ValidateRemoteURL(req.GitURL); err != nil {
			badRequest(w, err.Error())
			return
		}
		if req.GitBranch == "" {
			req.GitBranch = "main"
		}
		auth, err := s.gitAuth(r.Context(), req.GitCredentialID)
		if err != nil {
			badRequest(w, err.Error())
			return
		}
		tmp, err := os.MkdirTemp(filepath.Join(s.Cfg.DataDir, "tmp"), "project-clone-*")
		if err != nil {
			internalError(w, s.Log, err)
			return
		}
		defer os.RemoveAll(tmp)
		cloneDir := filepath.Join(tmp, "repo")
		cloneCtx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
		defer cancel()
		if err := s.Git.Clone(cloneCtx, req.GitURL, req.GitBranch, cloneDir, auth, filepath.Join(s.Cfg.DataDir, "tmp")); err != nil {
			writeError(w, http.StatusBadGateway, "git_clone_failed", "Git clone failed: "+err.Error(), nil)
			return
		}
		dir, err = s.Runtime.ResolveDataRel(filepath.ToSlash(filepath.Join("projects", id)))
		if err != nil {
			internalError(w, s.Log, err)
			return
		}
		if err := os.MkdirAll(filepath.Dir(dir), 0o750); err != nil {
			internalError(w, s.Log, err)
			return
		}
		if err := os.Rename(cloneDir, dir); err != nil {
			internalError(w, s.Log, err)
			return
		}
	} else {
		dir, err = s.Runtime.ResolveDataRel(filepath.ToSlash(filepath.Join("projects", id)))
		if err != nil {
			internalError(w, s.Log, err)
			return
		}
		if err := s.Git.EnsureRepo(r.Context(), dir); err != nil {
			internalError(w, s.Log, err)
			return
		}
		readme := fmt.Sprintf("# %s\n\nCreated with ansible-manager.\n", req.Name)
		if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte(readme), 0o640); err != nil {
			internalError(w, s.Log, err)
			return
		}
		if _, err := s.Git.CommitAll(r.Context(), dir, "Create project "+req.Name); err != nil {
			internalError(w, s.Log, err)
			return
		}
	}
	if err := s.Git.EnsureRepo(r.Context(), dir); err != nil {
		internalError(w, s.Log, err)
		return
	}
	var cred any
	if req.GitCredentialID != "" {
		cred = req.GitCredentialID
	}
	_, err = s.DB.DB.ExecContext(r.Context(), `INSERT INTO projects(id,name,description,source_type,git_url,git_branch,git_credential_id,sync_cron,sync_enabled,created_by,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, id, req.Name, req.Description, req.SourceType, req.GitURL, req.GitBranch,
		cred, req.SyncCron, boolInt(req.SyncEnabled), u.ID, now, now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			conflict(w, "a project with this name already exists")
			return
		}
		internalError(w, s.Log, err)
		return
	}
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "project.create", "project", id, "name="+req.Name+", source="+req.SourceType)
	p, _ := s.viewProject(r.Context(), id)
	writeJSON(w, http.StatusCreated, p)
}

type projectUpdateRequest struct {
	Name            *string `json:"name"`
	Description     *string `json:"description"`
	GitBranch       *string `json:"git_branch"`
	GitCredentialID *string `json:"git_credential_id"`
	SyncCron        *string `json:"sync_cron"`
	SyncEnabled     *bool   `json:"sync_enabled"`
}

func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, err := s.viewProject(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	var req projectUpdateRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	name := p.Name
	desc := p.Description
	branch := p.GitBranch
	credID := p.GitCredentialID
	syncCron := p.SyncCron
	syncEnabled := p.SyncEnabled
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
		if !validDisplayName(name) {
			badRequest(w, "invalid project name")
			return
		}
	}
	if req.Description != nil {
		desc = *req.Description
	}
	if req.GitBranch != nil {
		branch = strings.TrimSpace(*req.GitBranch)
		if branch == "" || strings.HasPrefix(branch, "-") || strings.ContainsAny(branch, " \t\r\n") {
			badRequest(w, "invalid Git branch")
			return
		}
	}
	if req.GitCredentialID != nil {
		credID = *req.GitCredentialID
		if credID != "" {
			if _, err := s.gitAuth(r.Context(), credID); err != nil {
				badRequest(w, err.Error())
				return
			}
		}
	}
	if req.SyncCron != nil {
		syncCron = strings.TrimSpace(*req.SyncCron)
		if syncCron != "" {
			if err := cron.Validate(syncCron); err != nil {
				badRequest(w, "invalid sync cron: "+err.Error())
				return
			}
		}
	}
	if req.SyncEnabled != nil {
		syncEnabled = *req.SyncEnabled
	}
	if syncEnabled && p.SourceType != "git" {
		badRequest(w, "automatic synchronisation is only available for Git projects")
		return
	}
	if syncEnabled && syncCron == "" {
		badRequest(w, "a cron expression is required for scheduled synchronisation")
		return
	}
	var cred any
	if credID != "" {
		cred = credID
	}
	_, err = s.DB.DB.ExecContext(r.Context(), `UPDATE projects SET name=?,description=?,git_branch=?,git_credential_id=?,sync_cron=?,sync_enabled=?,updated_at=? WHERE id=?`,
		name, desc, branch, cred, syncCron, boolInt(syncEnabled), shared.Now(), id)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			conflict(w, "a project with this name already exists")
			return
		}
		internalError(w, s.Log, err)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "project.update", "project", id, "name="+name)
	updated, _ := s.viewProject(r.Context(), id)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, err := s.viewProject(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	var templates int
	_ = s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM job_templates WHERE project_id=?`, id).Scan(&templates)
	if templates > 0 {
		conflict(w, "project is used by job templates and cannot be deleted")
		return
	}
	var active int
	_ = s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM jobs WHERE project_id=? AND status IN ('queued','starting','running')`, id).Scan(&active)
	if active > 0 {
		conflict(w, "project has active jobs and cannot be deleted")
		return
	}
	dir, _ := s.Runtime.ResolveDataRel(filepath.ToSlash(filepath.Join("projects", id)))
	_, err = s.DB.DB.ExecContext(r.Context(), `DELETE FROM projects WHERE id=?`, id)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		s.Log.Warn("project directory removal failed", "project", id, "error", err)
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "project.delete", "project", id, "name="+p.Name)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// Files ---------------------------------------------------------------------

type projectFile struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	IsDir   bool   `json:"is_dir"`
	Size    int64  `json:"size"`
	ModTime string `json:"mod_time"`
}

func (s *Server) handleProjectTree(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, err := s.viewProject(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	dir, err := s.projectDir(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	files := []projectFile{}
	truncated := false
	err = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == dir {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == ".git" || strings.HasPrefix(rel, ".git/") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		if len(files) >= 5000 {
			truncated = true
			return filepath.SkipAll
		}
		files = append(files, projectFile{Path: rel, Name: filepath.Base(rel), IsDir: d.IsDir(), Size: info.Size(), ModTime: shared.FormatTime(info.ModTime())})
		return nil
	})
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	writeJSON(w, http.StatusOK, map[string]any{"items": files, "truncated": truncated})
}

func (s *Server) safeProjectPath(projectDir, rel string, allowMissing bool) (string, error) {
	rel = strings.TrimSpace(strings.ReplaceAll(rel, "\\", "/"))
	rel = strings.TrimPrefix(rel, "./")
	if rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, "\x00") {
		return "", errors.New("invalid project path")
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("path escapes project")
	}
	parts := strings.Split(filepath.ToSlash(clean), "/")
	for _, part := range parts {
		if strings.EqualFold(part, ".git") {
			return "", errors.New("access to .git is not allowed")
		}
	}
	full := filepath.Join(projectDir, clean)
	absBase, _ := filepath.Abs(projectDir)
	absFull, _ := filepath.Abs(full)
	if absFull != absBase && !strings.HasPrefix(absFull, absBase+string(filepath.Separator)) {
		return "", errors.New("path escapes project")
	}
	// Walk existing parent components to reject symlink escapes.
	cur := projectDir
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			if allowMissing {
				return full, nil
			}
			return "", errors.New("path does not exist")
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("symbolic links are not accessible through the project editor")
		}
		if i < len(parts)-1 && !info.IsDir() {
			return "", errors.New("path component is not a directory")
		}
	}
	return full, nil
}

func (s *Server) handleGetProjectFile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	dir, err := s.projectDir(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	full, err := s.safeProjectPath(dir, r.URL.Query().Get("path"), false)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		notFound(w, "file not found")
		return
	}
	if info.Size() > 5<<20 {
		badRequest(w, "file is too large for the editor (max 5 MB)")
		return
	}
	data, err := os.ReadFile(full)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	if strings.ContainsRune(string(data), '\x00') {
		badRequest(w, "binary files cannot be edited in the web editor")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    filepath.ToSlash(strings.TrimPrefix(full, dir+string(filepath.Separator))),
		"content": string(data), "size": info.Size(), "mod_time": shared.FormatTime(info.ModTime()),
		"language": languageForPath(full),
	})
}

func languageForPath(p string) string {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".yml", ".yaml":
		return "yaml"
	case ".json":
		return "json"
	case ".conf", ".cfg", ".ini", ".properties":
		return "ini"
	case ".sh", ".bash":
		return "shell"
	case ".py":
		return "python"
	case ".md":
		return "markdown"
	default:
		return "text"
	}
}

type projectFileWrite struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

func (s *Server) handlePutProjectFile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req projectFileWrite
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Content) > 5<<20 {
		badRequest(w, "file is too large for the editor (max 5 MB)")
		return
	}
	dir, err := s.projectDir(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	full, err := s.safeProjectPath(dir, req.Path, true)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	var mode os.FileMode = 0o640
	if info, err := os.Stat(full); err == nil {
		if info.IsDir() {
			badRequest(w, "path is a directory")
			return
		}
		mode = info.Mode().Perm()
		if mode == 0 {
			mode = 0o640
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		internalError(w, s.Log, err)
		return
	}
	if err := shared.WriteFileAtomic(full, []byte(req.Content), mode); err != nil {
		internalError(w, s.Log, err)
		return
	}
	commit, err := s.Git.CommitAll(r.Context(), dir, "Edit "+req.Path)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "project.file.update", "project", id, "path="+req.Path+", commit="+commit)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "commit": commit})
}

func (s *Server) handleCreateProjectDir(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Path string `json:"path"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	dir, err := s.projectDir(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	full, err := s.safeProjectPath(dir, req.Path, true)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	if err := os.MkdirAll(full, 0o750); err != nil {
		internalError(w, s.Log, err)
		return
	}
	commit, _ := s.Git.CommitAll(r.Context(), dir, "Create directory "+req.Path)
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "project.directory.create", "project", id, "path="+req.Path)
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "path": filepath.ToSlash(req.Path), "commit": commit})
}

func (s *Server) handleDeleteProjectFile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rel := r.URL.Query().Get("path")
	dir, err := s.projectDir(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	full, err := s.safeProjectPath(dir, rel, false)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	info, err := os.Stat(full)
	if err != nil {
		notFound(w, "path not found")
		return
	}
	if info.IsDir() {
		if r.URL.Query().Get("recursive") != "true" {
			badRequest(w, "directory is not empty; pass recursive=true to delete it and its contents")
			return
		}
		err = os.RemoveAll(full)
	} else {
		err = os.Remove(full)
	}
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	commit, _ := s.Git.CommitAll(r.Context(), dir, "Delete "+rel)
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "project.file.delete", "project", id, "path="+rel)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "commit": commit})
}

func (s *Server) handleUploadProjectFiles(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	dir, err := s.projectDir(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		badRequest(w, "invalid upload: "+err.Error())
		return
	}
	targetDir := strings.TrimSpace(r.FormValue("dir"))
	files := r.MultipartForm.File["files"]
	if len(files) == 0 {
		badRequest(w, "at least one file is required")
		return
	}
	if len(files) > 100 {
		badRequest(w, "too many files in one upload (max 100)")
		return
	}
	var total int64
	written := []string{}
	for _, fh := range files {
		if fh.Size > 20<<20 {
			badRequest(w, "each uploaded file must be at most 20 MB")
			return
		}
		total += fh.Size
		if total > 50<<20 {
			badRequest(w, "upload exceeds the 50 MB total limit")
			return
		}
		name := filepath.Base(strings.ReplaceAll(fh.Filename, "\\", "/"))
		if name == "" || name == "." || name == ".." || strings.EqualFold(name, ".git") {
			badRequest(w, "invalid uploaded filename")
			return
		}
		rel := name
		if targetDir != "" {
			rel = filepath.ToSlash(filepath.Join(targetDir, name))
		}
		full, err := s.safeProjectPath(dir, rel, false)
		if err != nil {
			badRequest(w, err.Error())
			return
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			internalError(w, s.Log, err)
			return
		}
		src, err := fh.Open()
		if err != nil {
			internalError(w, s.Log, err)
			return
		}
		data, err := io.ReadAll(io.LimitReader(src, 20<<20+1))
		src.Close()
		if err != nil {
			internalError(w, s.Log, err)
			return
		}
		if err := os.WriteFile(full, data, 0o640); err != nil {
			internalError(w, s.Log, err)
			return
		}
		written = append(written, rel)
	}
	commit, err := s.Git.CommitAll(r.Context(), dir, "Upload files")
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "project.files.upload", "project", id, strings.Join(written, ", "))
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "files": written, "commit": commit})
}

// ZIP import ----------------------------------------------------------------

func (s *Server) handleImportProject(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(80 << 20); err != nil {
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
		badRequest(w, "invalid project name")
		return
	}
	var dup int
	_ = s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM projects WHERE name=? COLLATE NOCASE`, name).Scan(&dup)
	if dup > 0 {
		conflict(w, "a project with this name already exists")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		badRequest(w, "ZIP file is required")
		return
	}
	defer file.Close()
	if !strings.HasSuffix(strings.ToLower(header.Filename), ".zip") {
		badRequest(w, "file must be a .zip archive")
		return
	}
	tmp, err := os.MkdirTemp(filepath.Join(s.Cfg.DataDir, "tmp"), "project-zip-*")
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	defer os.RemoveAll(tmp)
	zipPath := filepath.Join(tmp, "import.zip")
	out, err := os.OpenFile(zipPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	n, err := io.Copy(out, io.LimitReader(file, 80<<20+1))
	out.Close()
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	if n > 80<<20 {
		badRequest(w, "ZIP file is too large (max 80 MB)")
		return
	}
	extractDir := filepath.Join(tmp, "project")
	if err := extractProjectZip(zipPath, extractDir); err != nil {
		badRequest(w, err.Error())
		return
	}
	id := shared.NewID()
	dir, err := s.Runtime.ResolveDataRel(filepath.ToSlash(filepath.Join("projects", id)))
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o750); err != nil {
		internalError(w, s.Log, err)
		return
	}
	if err := os.Rename(extractDir, dir); err != nil {
		internalError(w, s.Log, err)
		return
	}
	if err := s.Git.EnsureRepo(r.Context(), dir); err != nil {
		_ = os.RemoveAll(dir)
		internalError(w, s.Log, err)
		return
	}
	if _, err := s.Git.CommitAll(r.Context(), dir, "Import project "+name); err != nil {
		_ = os.RemoveAll(dir)
		internalError(w, s.Log, err)
		return
	}
	now := shared.Now()
	u := currentUser(r)
	_, err = s.DB.DB.ExecContext(r.Context(), `INSERT INTO projects(id,name,description,source_type,git_branch,created_by,created_at,updated_at)
		VALUES(?,?,?,'local','main',?,?,?)`, id, name, desc, u.ID, now, now)
	if err != nil {
		_ = os.RemoveAll(dir)
		internalError(w, s.Log, err)
		return
	}
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "project.import", "project", id, "name="+name)
	p, _ := s.viewProject(r.Context(), id)
	writeJSON(w, http.StatusCreated, p)
}

func extractProjectZip(zipPath, dest string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("invalid ZIP archive: %w", err)
	}
	defer zr.Close()
	if len(zr.File) > 20000 {
		return errors.New("ZIP archive contains too many entries (max 20000)")
	}
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return err
	}
	absDest, _ := filepath.Abs(dest)
	var total int64
	count := 0
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		name = strings.TrimPrefix(name, "./")
		if name == "" || strings.HasSuffix(name, "/") {
			continue
		}
		if strings.HasPrefix(name, ".git/") || strings.EqualFold(name, ".git") || strings.Contains(name, "\x00") || strings.HasPrefix(name, "/") {
			continue
		}
		clean := filepath.Clean(filepath.FromSlash(name))
		if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("ZIP contains an unsafe path: %s", f.Name)
		}
		target := filepath.Join(absDest, clean)
		if target != absDest && !strings.HasPrefix(target, absDest+string(filepath.Separator)) {
			return fmt.Errorf("ZIP contains an unsafe path: %s", f.Name)
		}
		if f.FileInfo().Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("ZIP contains a symbolic link, which is not supported: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o750); err != nil {
				return err
			}
			continue
		}
		if f.UncompressedSize64 > 50<<20 {
			return fmt.Errorf("ZIP entry %s is too large", f.Name)
		}
		total += int64(f.UncompressedSize64)
		if total > 300<<20 {
			return errors.New("ZIP archive is too large after extraction (max 300 MB)")
		}
		count++
		if count > 20000 {
			return errors.New("too many files in ZIP archive")
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		mode := os.FileMode(0o640)
		if f.Mode()&0o111 != 0 {
			mode = 0o750
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			rc.Close()
			return err
		}
		_, err = io.Copy(out, io.LimitReader(rc, 50<<20+1))
		out.Close()
		rc.Close()
		if err != nil {
			return err
		}
	}
	if count == 0 {
		return errors.New("ZIP archive contains no files")
	}
	return nil
}

// Git history ---------------------------------------------------------------

func (s *Server) handleProjectLog(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	dir, err := s.projectDir(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	commits, err := s.Git.Log(r.Context(), dir, limit)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	head, dirty, _ := s.Git.Status(r.Context(), dir)
	writeJSON(w, http.StatusOK, map[string]any{"items": commits, "head": head, "dirty": dirty})
}

func (s *Server) handleProjectDiff(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	dir, err := s.projectDir(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	commit := r.URL.Query().Get("commit")
	if commit == "" {
		notFound(w, "commit is required")
		return
	}
	diff, err := s.Git.Diff(r.Context(), dir, commit, r.URL.Query().Get("path"))
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"commit": commit, "diff": diff})
}

func (s *Server) handleProjectFileAtCommit(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	dir, err := s.projectDir(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	commit := r.URL.Query().Get("commit")
	path := r.URL.Query().Get("path")
	if path == "" {
		badRequest(w, "path is required")
		return
	}
	data, err := s.Git.FileAt(r.Context(), dir, commit, path)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": path, "commit": commit, "content": string(data)})
}

func (s *Server) handleProjectRestore(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Commit string `json:"commit"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	dir, err := s.projectDir(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	newCommit, err := s.Git.Restore(r.Context(), dir, req.Commit)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "project.restore", "project", id, "from="+req.Commit+", to="+newCommit)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "commit": newCommit})
}

// External Git sync ---------------------------------------------------------

func (s *Server) syncProject(ctx context.Context, id string) error {
	p, err := s.viewProject(ctx, id)
	if err != nil {
		return err
	}
	if p.SourceType != "git" {
		return errors.New("project is not linked to a Git repository")
	}
	dir, err := s.projectDir(ctx, id)
	if err != nil {
		return err
	}
	auth, err := s.gitAuth(ctx, p.GitCredentialID)
	if err != nil {
		_, _ = s.DB.DB.ExecContext(ctx, `UPDATE projects SET last_sync_error=?, last_sync_at=? WHERE id=?`, err.Error(), shared.Now(), id)
		return err
	}
	syncCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if err := s.Git.Sync(syncCtx, dir, p.GitBranch, auth); err != nil {
		_, _ = s.DB.DB.ExecContext(ctx, `UPDATE projects SET last_sync_error=?, last_sync_at=? WHERE id=?`, err.Error(), shared.Now(), id)
		s.Log.Error("git sync failed", "project", id, "error", err)
		return err
	}
	_, _ = s.DB.DB.ExecContext(ctx, `UPDATE projects SET last_sync_error='', last_sync_at=?, updated_at=? WHERE id=?`, shared.Now(), shared.Now(), id)
	return nil
}

func (s *Server) handleSyncProject(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, err := s.viewProject(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	if p.SourceType != "git" {
		badRequest(w, "project is not linked to a Git repository")
		return
	}
	u := currentUser(r)
	if err := s.syncProject(r.Context(), id); err != nil {
		_ = s.DB.Audit(r.Context(), u.ID, u.Username, "project.sync.failed", "project", id, err.Error())
		writeError(w, http.StatusBadGateway, "git_sync_failed", "Git synchronisation failed: "+err.Error(), nil)
		return
	}
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "project.sync", "project", id, "branch="+p.GitBranch)
	updated, _ := s.viewProject(r.Context(), id)
	writeJSON(w, http.StatusOK, updated)
}

// Syntax check --------------------------------------------------------------

func (s *Server) handleSyntaxCheck(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		PlaybookID    string `json:"playbook_id"`
		EnvironmentID string `json:"environment_id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	dir, err := s.projectDir(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	var entry string
	if req.PlaybookID != "" {
		err := s.DB.DB.QueryRowContext(r.Context(), `SELECT entrypoint FROM playbooks WHERE id=? AND project_id=?`, req.PlaybookID, id).Scan(&entry)
		if err != nil {
			notFound(w, "playbook not found")
			return
		}
	} else {
		badRequest(w, "playbook_id is required")
		return
	}
	full, err := s.safeProjectPath(dir, entry, false)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	venv, err := s.selectReadyEnvironment(r.Context(), req.EnvironmentID)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	envDir := filepath.Dir(venv)
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(venv, "bin", "ansible-playbook"), "--syntax-check", full, "-i", "localhost,")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "ANSIBLE_NOCOLOR=1", "ANSIBLE_FORCE_COLOR=0",
		"ANSIBLE_COLLECTIONS_PATH="+filepath.Join(envDir, "galaxy", "collections"),
		"ANSIBLE_ROLES_PATH="+filepath.Join(envDir, "galaxy", "roles"),
		"ANSIBLE_HOST_KEY_CHECKING=False")
	out, runErr := cmd.CombinedOutput()
	result := map[string]any{"ok": runErr == nil, "output": shared.Truncate(string(out), 30000)}
	writeJSON(w, http.StatusOK, result)
}

// Playbooks -----------------------------------------------------------------

type playbookView struct {
	ID                   string `json:"id"`
	ProjectID            string `json:"project_id"`
	Name                 string `json:"name"`
	Entrypoint           string `json:"entrypoint"`
	Description          string `json:"description"`
	Category             string `json:"category"`
	DefaultInventoryID   string `json:"default_inventory_id,omitempty"`
	DefaultEnvironmentID string `json:"default_environment_id,omitempty"`
	CreatedAt            string `json:"created_at"`
	UpdatedAt            string `json:"updated_at"`
}

func (s *Server) handleListPlaybooks(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.viewProject(r.Context(), id); err != nil {
		notFound(w, err.Error())
		return
	}
	rows, err := s.DB.DB.QueryContext(r.Context(), `SELECT id,project_id,name,entrypoint,description,category,
		COALESCE(default_inventory_id,''),COALESCE(default_environment_id,''),created_at,updated_at
		FROM playbooks WHERE project_id=? ORDER BY name COLLATE NOCASE`, id)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	defer rows.Close()
	items := []playbookView{}
	for rows.Next() {
		var p playbookView
		if err := rows.Scan(&p.ID, &p.ProjectID, &p.Name, &p.Entrypoint, &p.Description, &p.Category, &p.DefaultInventoryID, &p.DefaultEnvironmentID, &p.CreatedAt, &p.UpdatedAt); err != nil {
			internalError(w, s.Log, err)
			return
		}
		items = append(items, p)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

type playbookRequest struct {
	Name                 string `json:"name"`
	Entrypoint           string `json:"entrypoint"`
	Description          string `json:"description"`
	Category             string `json:"category"`
	DefaultInventoryID   string `json:"default_inventory_id"`
	DefaultEnvironmentID string `json:"default_environment_id"`
}

func (s *Server) validatePlaybookRequest(r *http.Request, projectID string, req playbookRequest) (string, error) {
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 120 {
		return "", errors.New("playbook name is required (max 120 characters)")
	}
	entry := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(req.Entrypoint)), "/")
	if entry == "" || !(strings.HasSuffix(strings.ToLower(entry), ".yml") || strings.HasSuffix(strings.ToLower(entry), ".yaml")) {
		return "", errors.New("entrypoint must be a .yml or .yaml file within the project")
	}
	dir, err := s.projectDir(r.Context(), projectID)
	if err != nil {
		return "", err
	}
	full, err := s.safeProjectPath(dir, entry, false)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		return "", fmt.Errorf("entrypoint %q does not exist in the project", entry)
	}
	if req.DefaultInventoryID != "" {
		var n int
		if err := s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM inventories WHERE id=?`, req.DefaultInventoryID).Scan(&n); err != nil {
			return "", err
		}
		if n == 0 {
			return "", errors.New("default inventory not found")
		}
	}
	if req.DefaultEnvironmentID != "" {
		var n int
		if err := s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM environments WHERE id=?`, req.DefaultEnvironmentID).Scan(&n); err != nil {
			return "", err
		}
		if n == 0 {
			return "", errors.New("default environment not found")
		}
	}
	return entry, nil
}

func (s *Server) handleCreatePlaybook(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	var req playbookRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	entry, err := s.validatePlaybookRequest(r, projectID, req)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	if req.Category == "" {
		req.Category = "General"
	}
	id := shared.NewID()
	now := shared.Now()
	var inv, env any
	if req.DefaultInventoryID != "" {
		inv = req.DefaultInventoryID
	}
	if req.DefaultEnvironmentID != "" {
		env = req.DefaultEnvironmentID
	}
	_, err = s.DB.DB.ExecContext(r.Context(), `INSERT INTO playbooks(id,project_id,name,entrypoint,description,category,default_inventory_id,default_environment_id,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, id, projectID, req.Name, entry, req.Description, req.Category, inv, env, now, now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			conflict(w, "a playbook with this entrypoint is already registered")
			return
		}
		internalError(w, s.Log, err)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "playbook.create", "playbook", id, "project="+projectID+", entry="+entry)
	p := playbookView{ID: id, ProjectID: projectID, Name: req.Name, Entrypoint: entry, Description: req.Description,
		Category: req.Category, DefaultInventoryID: req.DefaultInventoryID, DefaultEnvironmentID: req.DefaultEnvironmentID,
		CreatedAt: now, UpdatedAt: now}
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) handleUpdatePlaybook(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var projectID, currentName, currentEntry, currentDesc, currentCat, currentInv, currentEnv string
	err := s.DB.DB.QueryRowContext(r.Context(), `SELECT project_id,name,entrypoint,description,category,COALESCE(default_inventory_id,''),COALESCE(default_environment_id,'')
		FROM playbooks WHERE id=?`, id).Scan(&projectID, &currentName, &currentEntry, &currentDesc, &currentCat, &currentInv, &currentEnv)
	if errors.Is(err, sql.ErrNoRows) {
		notFound(w, "playbook not found")
		return
	}
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	var req playbookRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Name == "" {
		req.Name = currentName
	}
	if req.Entrypoint == "" {
		req.Entrypoint = currentEntry
	}
	if req.Description == "" {
		req.Description = currentDesc
	}
	if req.Category == "" {
		req.Category = currentCat
	}
	if req.DefaultInventoryID == "" {
		req.DefaultInventoryID = currentInv
	}
	if req.DefaultEnvironmentID == "" {
		req.DefaultEnvironmentID = currentEnv
	}
	entry, err := s.validatePlaybookRequest(r, projectID, req)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	var inv, env any
	if req.DefaultInventoryID != "" {
		inv = req.DefaultInventoryID
	}
	if req.DefaultEnvironmentID != "" {
		env = req.DefaultEnvironmentID
	}
	_, err = s.DB.DB.ExecContext(r.Context(), `UPDATE playbooks SET name=?,entrypoint=?,description=?,category=?,default_inventory_id=?,default_environment_id=?,updated_at=? WHERE id=?`,
		req.Name, entry, req.Description, req.Category, inv, env, shared.Now(), id)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			conflict(w, "a playbook with this entrypoint is already registered")
			return
		}
		internalError(w, s.Log, err)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "playbook.update", "playbook", id, "name="+req.Name)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDeletePlaybook(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var templates int
	_ = s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM job_templates WHERE playbook_id=?`, id).Scan(&templates)
	if templates > 0 {
		conflict(w, "playbook is used by one or more job templates")
		return
	}
	res, err := s.DB.DB.ExecContext(r.Context(), `DELETE FROM playbooks WHERE id=?`, id)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		notFound(w, "playbook not found")
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "playbook.delete", "playbook", id, "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

var _ = json.Marshal
var _ = inventory.ParseYAML
