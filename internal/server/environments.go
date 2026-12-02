package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ansible-manager/internal/runtime"
	"ansible-manager/internal/shared"
)

func (s *Server) handlePythonOverview(w http.ResponseWriter, r *http.Request) {
	installed, err := s.Runtime.InstalledPython(r.Context())
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"installed": installed})
}

func (s *Server) handleAvailablePython(w http.ResponseWriter, r *http.Request) {
	force := r.URL.Query().Get("force") == "true"
	items, err := s.Runtime.AvailablePython(r.Context(), force)
	if err != nil {
		writeError(w, http.StatusBadGateway, "upstream_error", "Could not query available Python versions: "+err.Error(), nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleInstallPython(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Series  string `json:"series"`
		Version string `json:"version"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	releases, err := s.Runtime.AvailablePython(r.Context(), false)
	if err != nil {
		writeError(w, http.StatusBadGateway, "upstream_error", err.Error(), nil)
		return
	}
	var found *runtime.PythonRelease
	for i := range releases {
		if releases[i].Version == req.Version && (req.Series == "" || releases[i].Series == req.Series) {
			found = &releases[i]
			break
		}
	}
	if found == nil {
		badRequest(w, "the requested Python version is not available for this architecture")
		return
	}
	task, err := s.Runtime.InstallPython(*found)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "python.install", "python_version", found.Version, "")
	writeJSON(w, http.StatusAccepted, map[string]any{"task": task})
}

func (s *Server) handleValidatePython(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	version, err := s.Runtime.ValidatePython(r.Context(), id)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "python.validate", "python_version", id, version)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": version})
}

func (s *Server) handleRemovePython(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.Runtime.RemovePython(r.Context(), id); err != nil {
		writeError(w, http.StatusConflict, "python_in_use", err.Error(), nil)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "python.remove", "python_version", id, "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleCheckPythonUpdates(w http.ResponseWriter, r *http.Request) {
	updates, err := s.Runtime.CheckPythonUpdates(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "upstream_error", err.Error(), nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": updates})
}

func (s *Server) handleAvailableAnsible(w http.ResponseWriter, r *http.Request) {
	items, err := s.Runtime.AvailableAnsible(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "upstream_error", err.Error(), nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleListEnvironments(w http.ResponseWriter, r *http.Request) {
	items, err := s.Runtime.Environments(r.Context())
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleGetEnvironment(w http.ResponseWriter, r *http.Request) {
	env, err := s.Runtime.Environment(r.Context(), r.PathValue("id"))
	if err != nil {
		notFound(w, err.Error())
		return
	}
	snapshots, _ := s.Runtime.Snapshots(r.Context(), env.ID)
	writeJSON(w, http.StatusOK, map[string]any{"environment": env, "snapshots": snapshots})
}

func (s *Server) handleCreateEnvironment(w http.ResponseWriter, r *http.Request) {
	var in runtime.EnvironmentInput
	if !decodeJSON(w, r, &in) {
		return
	}
	task, id, err := s.Runtime.CreateEnvironment(r.Context(), in)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "environment.create", "environment", id, "name="+in.Name)
	writeJSON(w, http.StatusAccepted, map[string]any{"task": task, "environment_id": id})
}

func (s *Server) handleUpdateEnvironment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	current, err := s.Runtime.Environment(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	var in runtime.EnvironmentInput
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Name == "" {
		in.Name = current.Name
	}
	if in.Description == "" {
		in.Description = current.Description
	}
	if in.PythonVersionID == "" {
		in.PythonVersionID = current.PythonVersionID
	}
	if in.AnsibleVersion == "" {
		in.AnsibleVersion = current.AnsibleVersion
	}
	if in.RunnerVersion == "" {
		in.RunnerVersion = current.RunnerVersion
	}
	task, err := s.Runtime.UpdateEnvironment(r.Context(), id, in)
	if err != nil {
		writeError(w, http.StatusConflict, "environment_update_failed", err.Error(), nil)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "environment.update", "environment", id, "name="+in.Name)
	if task != nil {
		writeJSON(w, http.StatusAccepted, map[string]any{"task": task, "environment_id": id})
		return
	}
	env, _ := s.Runtime.Environment(r.Context(), id)
	writeJSON(w, http.StatusOK, map[string]any{"environment": env})
}

func (s *Server) handleDeleteEnvironment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var name string
	_ = s.DB.DB.QueryRowContext(r.Context(), `SELECT name FROM environments WHERE id=?`, id).Scan(&name)
	if err := s.Runtime.DeleteEnvironment(r.Context(), id); err != nil {
		writeError(w, http.StatusConflict, "environment_delete_failed", err.Error(), nil)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "environment.delete", "environment", id, "name="+name)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleValidateEnvironment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	info, err := s.Runtime.ValidateEnvironment(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation_failed", err.Error(), nil)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "environment.validate", "environment", id, "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "details": info})
}

func (s *Server) handleRebuildEnvironment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	task, err := s.Runtime.RebuildEnvironment(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusConflict, "rebuild_failed", err.Error(), nil)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "environment.rebuild", "environment", id, "")
	writeJSON(w, http.StatusAccepted, map[string]any{"task": task})
}

func (s *Server) handleEnvironmentLog(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	path := filepath.Join(s.Cfg.DataDir, "logs", "environment-"+id+".log")
	f, err := os.Open(path)
	if err != nil {
		notFound(w, "no installation log is available")
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="environment-%s.log"`, id))
	_, _ = io.Copy(w, f)
}

// Packages ------------------------------------------------------------------

func (s *Server) handleListPackages(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if r.URL.Query().Get("refresh") == "true" {
		env, err := s.Runtime.RefreshEnvironment(r.Context(), id)
		if err != nil {
			badRequest(w, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": env.Packages})
		return
	}
	env, err := s.Runtime.Environment(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": env.Packages})
}

func (s *Server) handleInstallPackages(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Packages []string `json:"packages"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	env, err := s.Runtime.InstallPythonPackages(r.Context(), id, req.Packages)
	if err != nil {
		writeError(w, http.StatusBadRequest, "pip_install_failed", err.Error(), nil)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "environment.packages.install", "environment", id, strings.Join(req.Packages, " "))
	writeJSON(w, http.StatusOK, map[string]any{"environment": env})
}

func (s *Server) handleRemovePackage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	env, err := s.Runtime.UninstallPythonPackage(r.Context(), id, req.Name)
	if err != nil {
		writeError(w, http.StatusBadRequest, "pip_remove_failed", err.Error(), nil)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "environment.packages.remove", "environment", id, req.Name)
	writeJSON(w, http.StatusOK, map[string]any{"environment": env})
}

func (s *Server) handleOutdatedPackages(w http.ResponseWriter, r *http.Request) {
	items, err := s.Runtime.OutdatedPackages(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadGateway, "pip_outdated_failed", err.Error(), nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleListSnapshots(w http.ResponseWriter, r *http.Request) {
	items, err := s.Runtime.Snapshots(r.Context(), r.PathValue("id"))
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleRollbackSnapshot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	snapID := r.PathValue("snapshotID")
	env, err := s.Runtime.RollbackSnapshot(r.Context(), id, snapID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "rollback_failed", err.Error(), nil)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "environment.rollback", "environment", id, "snapshot="+snapID)
	writeJSON(w, http.StatusOK, map[string]any{"environment": env})
}

// Galaxy --------------------------------------------------------------------

func (s *Server) handleGalaxyInstalled(w http.ResponseWriter, r *http.Request) {
	env, err := s.Runtime.RefreshEnvironment(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "refresh_failed", err.Error(), nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"roles": env.GalaxyRoles, "collections": env.GalaxyCollections})
}

func (s *Server) handleGalaxySearch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.Runtime.Environment(r.Context(), id); err != nil {
		notFound(w, err.Error())
		return
	}
	kind := r.URL.Query().Get("kind")
	query := r.URL.Query().Get("q")
	items, meta, err := s.Runtime.GalaxySearch(r.Context(), id, kind, query)
	if err != nil {
		writeError(w, http.StatusBadGateway, "galaxy_search_failed", err.Error(), nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "meta": meta})
}

func (s *Server) handleGalaxyVersions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	items, err := s.Runtime.GalaxyVersions(r.Context(), id, r.URL.Query().Get("kind"), r.URL.Query().Get("namespace"), r.URL.Query().Get("name"))
	if err != nil {
		writeError(w, http.StatusBadGateway, "galaxy_versions_failed", err.Error(), nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleGalaxyInstall(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Kind    string `json:"kind"`
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	env, err := s.Runtime.InstallGalaxy(r.Context(), id, req.Kind, req.Name, req.Version)
	if err != nil {
		writeError(w, http.StatusBadRequest, "galaxy_install_failed", err.Error(), nil)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "environment.galaxy.install", "environment", id, req.Kind+" "+req.Name+" "+req.Version)
	writeJSON(w, http.StatusOK, map[string]any{"environment": env})
}

func (s *Server) handleGalaxyRemove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	env, err := s.Runtime.RemoveGalaxy(r.Context(), id, req.Kind, req.Name)
	if err != nil {
		writeError(w, http.StatusBadRequest, "galaxy_remove_failed", err.Error(), nil)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "environment.galaxy.remove", "environment", id, req.Kind+" "+req.Name)
	writeJSON(w, http.StatusOK, map[string]any{"environment": env})
}

func (s *Server) handleGalaxyImportRequirements(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	contentType := r.Header.Get("Content-Type")
	var content []byte
	var err error
	switch {
	case strings.HasPrefix(contentType, "multipart/form-data"):
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			badRequest(w, "invalid multipart form: "+err.Error())
			return
		}
		file, _, ferr := r.FormFile("file")
		if ferr != nil {
			badRequest(w, "file is required")
			return
		}
		defer file.Close()
		content, err = io.ReadAll(io.LimitReader(file, 2<<20+1))
	case strings.HasPrefix(contentType, "application/json"):
		var req struct {
			Content string `json:"content"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		content = []byte(req.Content)
	default:
		content, err = io.ReadAll(io.LimitReader(r.Body, 2<<20+1))
	}
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	if len(content) == 0 {
		badRequest(w, "requirements.yml content is required")
		return
	}
	env, logs, err := s.Runtime.ImportGalaxyRequirements(r.Context(), id, content)
	if err != nil {
		writeError(w, http.StatusBadRequest, "requirements_install_failed", err.Error(), logs)
		return
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "environment.galaxy.requirements", "environment", id, "")
	writeJSON(w, http.StatusOK, map[string]any{"environment": env, "output": logs})
}

func (s *Server) handleGalaxyGenerateRequirements(w http.ResponseWriter, r *http.Request) {
	data, err := s.Runtime.GenerateRequirements(r.Context(), r.PathValue("id"))
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-yaml; charset=utf-8")
	_, _ = w.Write(data)
}

func (s *Server) handleEnvironmentUpdates(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	env, err := s.Runtime.Environment(r.Context(), id)
	if err != nil {
		notFound(w, err.Error())
		return
	}
	result := map[string]any{"environment": env, "ansible": nil, "python_packages": []any{}, "galaxy": []any{}}
	available, err := s.Runtime.AvailableAnsible(r.Context())
	if err == nil {
		for _, a := range available {
			if versionCompare(a.Version, env.AnsibleVersion) > 0 && runtime.PythonSatisfies(env.PythonVersion, a.RequiresPython) {
				result["ansible"] = a
				break
			}
		}
	}
	if pkgs, err := s.Runtime.OutdatedPackages(r.Context(), id); err == nil {
		result["python_packages"] = pkgs
	}
	if gx, err := s.Runtime.CheckGalaxyUpdates(r.Context(), id); err == nil {
		result["galaxy"] = gx
	}
	writeJSON(w, http.StatusOK, result)
}

func versionCompare(a, b string) int {
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var ai, bi int
		if i < len(pa) {
			fmt.Sscanf(pa[i], "%d", &ai)
		}
		if i < len(pb) {
			fmt.Sscanf(pb[i], "%d", &bi)
		}
		if ai < bi {
			return -1
		}
		if ai > bi {
			return 1
		}
	}
	return 0
}

var _ = sql.ErrNoRows
var _ = json.Marshal
var _ = errors.New
var _ = os.Getenv
var _ = sort.Strings
var _ = time.Second
var _ = shared.Now
