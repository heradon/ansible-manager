package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"ansible-manager/internal/shared"
)

var fqcnRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_]{0,63}\.[A-Za-z0-9_][A-Za-z0-9_]{0,63}$`)
var galaxyVersionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
var galaxyRoleRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)

type GalaxyServer struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

func (r *Runtime) galaxyServers(ctx context.Context) ([]GalaxyServer, error) {
	raw, err := r.DB.GetSetting(ctx, "galaxy_servers", "")
	if err != nil {
		return nil, err
	}
	return ParseGalaxyServers(raw)
}

// ParseGalaxyServers validates and normalizes a galaxy_servers setting.
func ParseGalaxyServers(raw string) ([]GalaxyServer, error) {
	if strings.TrimSpace(raw) == "" {
		return []GalaxyServer{{Name: "galaxy", URL: "https://galaxy.ansible.com"}}, nil
	}
	var servers []GalaxyServer
	if err := json.Unmarshal([]byte(raw), &servers); err != nil {
		return nil, fmt.Errorf("invalid galaxy_servers setting: %w", err)
	}
	out := []GalaxyServer{}
	for _, s := range servers {
		u, err := url.Parse(s.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return nil, fmt.Errorf("invalid Galaxy server URL %q", s.URL)
		}
		name := strings.TrimSpace(s.Name)
		if !regexp.MustCompile(`^[A-Za-z0-9_-]{1,50}$`).MatchString(name) {
			return nil, fmt.Errorf("invalid Galaxy server name %q", s.Name)
		}
		out = append(out, GalaxyServer{Name: name, URL: strings.TrimRight(s.URL, "/")})
	}
	if len(out) == 0 {
		out = append(out, GalaxyServer{Name: "galaxy", URL: "https://galaxy.ansible.com"})
	}
	return out, nil
}

// galaxyConfigFile creates a temporary ansible.cfg with the configured Galaxy
// servers. Secrets are never written here.
func (r *Runtime) galaxyConfigFile(ctx context.Context) (path string, cleanup func(), err error) {
	servers, err := r.galaxyServers(ctx)
	if err != nil {
		return "", func() {}, err
	}
	var b strings.Builder
	b.WriteString("[galaxy]\n")
	names := make([]string, 0, len(servers))
	for _, s := range servers {
		names = append(names, s.Name)
	}
	b.WriteString("server_list = " + strings.Join(names, ",") + "\n\n")
	for _, s := range servers {
		b.WriteString("[galaxy_server." + s.Name + "]\nurl=" + s.URL + "\n\n")
	}
	dir, err := os.MkdirTemp(filepath.Join(r.Cfg.DataDir, "tmp"), "galaxy-cfg-*")
	if err != nil {
		return "", func() {}, err
	}
	path = filepath.Join(dir, "ansible.cfg")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		os.RemoveAll(dir)
		return "", func() {}, err
	}
	return path, func() { os.RemoveAll(dir) }, nil
}

func (r *Runtime) readGalaxy(envDir string) ([]GalaxyRole, []GalaxyCollection) {
	roles := []GalaxyRole{}
	collections := []GalaxyCollection{}
	collRoot := filepath.Join(envDir, "galaxy", "collections", "ansible_collections")
	if entries, err := os.ReadDir(collRoot); err == nil {
		for _, ns := range entries {
			if !ns.IsDir() {
				continue
			}
			names, err := os.ReadDir(filepath.Join(collRoot, ns.Name()))
			if err != nil {
				continue
			}
			for _, name := range names {
				if !name.IsDir() {
					continue
				}
				version := ""
				manifest := filepath.Join(collRoot, ns.Name(), name.Name(), "MANIFEST.json")
				if raw, err := os.ReadFile(manifest); err == nil {
					var m struct {
						CollectionInfo struct {
							Version string `json:"version"`
						} `json:"collection_info"`
					}
					if json.Unmarshal(raw, &m) == nil {
						version = m.CollectionInfo.Version
					}
				}
				if version == "" {
					if raw, err := os.ReadFile(filepath.Join(collRoot, ns.Name(), name.Name(), "galaxy.yml")); err == nil {
						var y struct {
							Version string `yaml:"version"`
						}
						if yaml.Unmarshal(raw, &y) == nil {
							version = y.Version
						}
					}
				}
				collections = append(collections, GalaxyCollection{Name: ns.Name() + "." + name.Name(), Version: version})
			}
		}
	}
	roleRoot := filepath.Join(envDir, "galaxy", "roles")
	if entries, err := os.ReadDir(roleRoot); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			version := ""
			infoPath := filepath.Join(roleRoot, entry.Name(), "meta", ".galaxy_install_info")
			if raw, err := os.ReadFile(infoPath); err == nil {
				var info struct {
					Version string `yaml:"version"`
				}
				if yaml.Unmarshal(raw, &info) == nil {
					version = info.Version
				}
			}
			if version == "" {
				metaPath := filepath.Join(roleRoot, entry.Name(), "meta", "main.yml")
				if raw, err := os.ReadFile(metaPath); err == nil {
					var meta struct {
						GalaxyInfo struct {
							Version string `yaml:"version"`
						} `yaml:"galaxy_info"`
					}
					if yaml.Unmarshal(raw, &meta) == nil {
						version = meta.GalaxyInfo.Version
					}
				}
			}
			roles = append(roles, GalaxyRole{Name: entry.Name(), Version: version})
		}
	}
	sort.Slice(roles, func(i, j int) bool { return roles[i].Name < roles[j].Name })
	sort.Slice(collections, func(i, j int) bool { return collections[i].Name < collections[j].Name })
	return roles, collections
}

// InstallGalaxy installs a collection or role at an optional exact version.
func (r *Runtime) InstallGalaxy(ctx context.Context, envID, kind, name, version string) (Environment, error) {
	kind = strings.ToLower(kind)
	if kind != "collection" && kind != "role" {
		return Environment{}, errors.New("kind must be collection or role")
	}
	if kind == "collection" {
		if !fqcnRe.MatchString(name) {
			return Environment{}, errors.New("collection must be in namespace.name format")
		}
	} else if !galaxyRoleRe.MatchString(name) {
		return Environment{}, errors.New("invalid role name")
	}
	if version != "" && !galaxyVersionRe.MatchString(version) {
		return Environment{}, errors.New("invalid Galaxy version")
	}
	env, err := r.Environment(ctx, envID)
	if err != nil {
		return env, err
	}
	release, err := r.ensureEnvMutable(ctx, envID, true)
	if err != nil {
		return env, err
	}
	defer release()
	if _, err := r.createSnapshot(ctx, env, "galaxy", "before installing "+name); err != nil {
		return env, fmt.Errorf("create rollback snapshot: %w", err)
	}
	envDir, venv, _, err := r.envPaths(env)
	if err != nil {
		return env, err
	}
	cfg, cleanup, err := r.galaxyConfigFile(ctx)
	if err != nil {
		return env, err
	}
	defer cleanup()
	galaxyBin := filepath.Join(venv, "bin", "ansible-galaxy")
	envVars := []string{"ANSIBLE_CONFIG=" + cfg, "ANSIBLE_GALAXY_CACHE_DIR=" + filepath.Join(r.Cfg.DataDir, "tmp", "galaxy-cache")}
	var args []string
	spec := name
	if kind == "collection" {
		if version != "" {
			spec = name + "==" + version
		}
		args = []string{"collection", "install", spec, "-p", filepath.Join(envDir, "galaxy", "collections"), "--force", "--no-cache"}
	} else {
		if version != "" {
			spec = name + "," + version
		}
		args = []string{"role", "install", spec, "-p", filepath.Join(envDir, "galaxy", "roles"), "--force", "--no-cache"}
	}
	out, err := runCommand(ctx, 15*time.Minute, envVars, galaxyBin, args...)
	r.appendEnvLog(envID, "ansible-galaxy "+kind+" install "+spec, out)
	if err != nil {
		return env, fmt.Errorf("Galaxy installation failed: %w: %s", err, lastLines(out, 1600))
	}
	return r.RefreshEnvironment(ctx, envID)
}

// RemoveGalaxy deletes an installed collection or role.
func (r *Runtime) RemoveGalaxy(ctx context.Context, envID, kind, name string) (Environment, error) {
	kind = strings.ToLower(kind)
	if kind != "collection" && kind != "role" {
		return Environment{}, errors.New("kind must be collection or role")
	}
	env, err := r.Environment(ctx, envID)
	if err != nil {
		return env, err
	}
	release, err := r.ensureEnvMutable(ctx, envID, true)
	if err != nil {
		return env, err
	}
	defer release()
	if _, err := r.createSnapshot(ctx, env, "galaxy", "before removing "+name); err != nil {
		return env, fmt.Errorf("create rollback snapshot: %w", err)
	}
	envDir, _, _, err := r.envPaths(env)
	if err != nil {
		return env, err
	}
	var target string
	if kind == "collection" {
		if !fqcnRe.MatchString(name) {
			return env, errors.New("collection must be in namespace.name format")
		}
		bits := strings.SplitN(name, ".", 2)
		target = filepath.Join(envDir, "galaxy", "collections", "ansible_collections", bits[0], bits[1])
	} else {
		if !galaxyRoleRe.MatchString(name) {
			return env, errors.New("invalid role name")
		}
		target = filepath.Join(envDir, "galaxy", "roles", name)
	}
	if err := os.RemoveAll(target); err != nil {
		return env, err
	}
	return r.RefreshEnvironment(ctx, envID)
}

type GalaxySearchResult struct {
	Name            string `json:"name"`
	Namespace       string `json:"namespace"`
	Version         string `json:"version,omitempty"`
	Description     string `json:"description,omitempty"`
	RequiresAnsible string `json:"requires_ansible,omitempty"`
	DownloadCount   int    `json:"download_count,omitempty"`
	Type            string `json:"type"`
}

func (r *Runtime) GalaxySearch(ctx context.Context, envID, kind, query string) ([]GalaxySearchResult, map[string]any, error) {
	kind = strings.ToLower(kind)
	query = strings.TrimSpace(query)
	servers, err := r.galaxyServers(ctx)
	if err != nil {
		return nil, nil, err
	}
	base := servers[0].URL
	if kind == "collection" {
		ns, name := "", query
		if strings.Contains(query, ".") {
			bits := strings.SplitN(query, ".", 2)
			ns, name = bits[0], bits[1]
		}
		q := url.Values{}
		q.Set("limit", "25")
		if name != "" {
			q.Set("name", name)
		}
		if ns != "" {
			q.Set("namespace", ns)
		}
		endpoint := base + "/api/v3/plugin/ansible/content/published/collections/index/?" + q.Encode()
		var raw struct {
			Data []struct {
				Namespace      string `json:"namespace"`
				Name           string `json:"name"`
				HighestVersion struct {
					Version string `json:"version"`
				} `json:"highest_version"`
				DownloadCount int `json:"download_count"`
			} `json:"data"`
		}
		if err := r.getJSON(ctx, endpoint, &raw); err != nil {
			return nil, nil, err
		}
		out := []GalaxySearchResult{}
		for _, d := range raw.Data {
			out = append(out, GalaxySearchResult{Name: d.Name, Namespace: d.Namespace,
				Version: d.HighestVersion.Version, DownloadCount: d.DownloadCount, Type: "collection"})
		}
		return out, map[string]any{"source": servers[0], "query": query}, nil
	}
	if kind == "role" {
		q := url.Values{}
		q.Set("page_size", "25")
		q.Set("search", query)
		endpoint := base + "/api/v1/roles/?" + q.Encode()
		var raw struct {
			Results []struct {
				Username    string `json:"username"`
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"results"`
		}
		if err := r.getJSON(ctx, endpoint, &raw); err != nil {
			return nil, nil, err
		}
		out := []GalaxySearchResult{}
		for _, d := range raw.Results {
			out = append(out, GalaxySearchResult{Name: d.Name, Namespace: d.Username, Description: d.Description, Type: "role"})
		}
		return out, map[string]any{"source": servers[0], "query": query}, nil
	}
	return nil, nil, errors.New("kind must be collection or role")
}

func (r *Runtime) GalaxyVersions(ctx context.Context, envID, kind, namespace, name string) ([]map[string]any, error) {
	servers, err := r.galaxyServers(ctx)
	if err != nil {
		return nil, err
	}
	base := servers[0].URL
	if kind == "collection" {
		if !fqcnRe.MatchString(namespace + "." + name) {
			return nil, errors.New("invalid collection name")
		}
		endpoint := fmt.Sprintf("%s/api/v3/plugin/ansible/content/published/collections/index/%s/%s/versions/?limit=100",
			base, url.PathEscape(namespace), url.PathEscape(name))
		var raw struct {
			Data []struct {
				Version         string `json:"version"`
				RequiresAnsible string `json:"requires_ansible"`
				CreatedAt       string `json:"created_at"`
			} `json:"data"`
		}
		if err := r.getJSON(ctx, endpoint, &raw); err != nil {
			return nil, err
		}
		out := make([]map[string]any, 0, len(raw.Data))
		for _, d := range raw.Data {
			out = append(out, map[string]any{"version": d.Version, "requires_ansible": d.RequiresAnsible, "created_at": d.CreatedAt})
		}
		return out, nil
	}
	if !galaxyRoleRe.MatchString(namespace) || !galaxyRoleRe.MatchString(name) {
		return nil, errors.New("invalid role name")
	}
	endpoint := fmt.Sprintf("%s/api/v1/roles/?username=%s&name=%s&page_size=20", base, url.QueryEscape(namespace), url.QueryEscape(name))
	var raw struct {
		Results []struct {
			SummaryFields struct {
				Versions []struct {
					Name    string `json:"name"`
					Version string `json:"version"`
				} `json:"versions"`
			} `json:"summary_fields"`
		} `json:"results"`
	}
	if err := r.getJSON(ctx, endpoint, &raw); err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for _, d := range raw.Results {
		for _, v := range d.SummaryFields.Versions {
			out = append(out, map[string]any{"version": v.Version, "release_date": v.Name})
		}
	}
	return out, nil
}

func (r *Runtime) getJSON(ctx context.Context, endpoint string, out any) error {
	req, err := httpNewRequest(ctx, endpoint)
	if err != nil {
		return err
	}
	resp, err := httpClientShort.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return fmt.Errorf("Galaxy API returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}

// ImportGalaxyRequirements installs collections and roles from a
// requirements.yml document.
func (r *Runtime) ImportGalaxyRequirements(ctx context.Context, envID string, content []byte) (Environment, []string, error) {
	if len(content) > 2<<20 {
		return Environment{}, nil, errors.New("requirements file is too large")
	}
	var parsed struct {
		Collections []any `yaml:"collections"`
		Roles       []any `yaml:"roles"`
	}
	if err := yaml.Unmarshal(content, &parsed); err != nil {
		return Environment{}, nil, fmt.Errorf("invalid requirements YAML: %w", err)
	}
	if len(parsed.Collections) == 0 && len(parsed.Roles) == 0 {
		return Environment{}, nil, errors.New("requirements file contains no collections or roles")
	}
	env, err := r.Environment(ctx, envID)
	if err != nil {
		return env, nil, err
	}
	release, err := r.ensureEnvMutable(ctx, envID, true)
	if err != nil {
		return env, nil, err
	}
	defer release()
	if _, err := r.createSnapshot(ctx, env, "galaxy", "before requirements import"); err != nil {
		return env, nil, fmt.Errorf("create rollback snapshot: %w", err)
	}
	envDir, venv, _, err := r.envPaths(env)
	if err != nil {
		return env, nil, err
	}
	cfg, cleanup, err := r.galaxyConfigFile(ctx)
	if err != nil {
		return env, nil, err
	}
	defer cleanup()
	tmp, err := os.MkdirTemp(filepath.Join(r.Cfg.DataDir, "tmp"), "requirements-*")
	if err != nil {
		return env, nil, err
	}
	defer os.RemoveAll(tmp)
	reqPath := filepath.Join(tmp, "requirements.yml")
	if err := os.WriteFile(reqPath, content, 0o600); err != nil {
		return env, nil, err
	}
	galaxyBin := filepath.Join(venv, "bin", "ansible-galaxy")
	envVars := []string{"ANSIBLE_CONFIG=" + cfg, "ANSIBLE_GALAXY_CACHE_DIR=" + filepath.Join(r.Cfg.DataDir, "tmp", "galaxy-cache")}
	logs := []string{}
	if len(parsed.Collections) > 0 {
		out, err := runCommand(ctx, 20*time.Minute, envVars, galaxyBin, "collection", "install", "-r", reqPath, "-p", filepath.Join(envDir, "galaxy", "collections"), "--force")
		r.appendEnvLog(envID, "requirements collections", out)
		logs = append(logs, out)
		if err != nil {
			return env, logs, fmt.Errorf("install collections from requirements: %w: %s", err, lastLines(out, 1600))
		}
	}
	if len(parsed.Roles) > 0 {
		out, err := runCommand(ctx, 20*time.Minute, envVars, galaxyBin, "role", "install", "-r", reqPath, "-p", filepath.Join(envDir, "galaxy", "roles"), "--force")
		r.appendEnvLog(envID, "requirements roles", out)
		logs = append(logs, out)
		if err != nil {
			return env, logs, fmt.Errorf("install roles from requirements: %w: %s", err, lastLines(out, 1600))
		}
	}
	if err := os.WriteFile(filepath.Join(envDir, "requirements.yml"), content, 0o640); err != nil {
		r.Log.Warn("could not save requirements.yml", "environment", envID, "error", err)
	}
	refreshed, err := r.RefreshEnvironment(ctx, envID)
	return refreshed, logs, err
}

// GenerateRequirements renders installed Galaxy content as requirements.yml.
func (r *Runtime) GenerateRequirements(ctx context.Context, envID string) ([]byte, error) {
	env, err := r.RefreshEnvironment(ctx, envID)
	if err != nil {
		return nil, err
	}
	collections := make([]map[string]string, 0, len(env.GalaxyCollections))
	for _, c := range env.GalaxyCollections {
		collections = append(collections, map[string]string{"name": c.Name, "version": c.Version})
	}
	roles := make([]map[string]string, 0, len(env.GalaxyRoles))
	for _, role := range env.GalaxyRoles {
		roles = append(roles, map[string]string{"name": role.Name, "version": role.Version})
	}
	doc := map[string]any{}
	if len(collections) > 0 {
		doc["collections"] = collections
	}
	if len(roles) > 0 {
		doc["roles"] = roles
	}
	header := "# Generated by ansible-manager from environment " + env.Name + "\n"
	raw, err := yaml.Marshal(doc)
	if err != nil {
		return nil, err
	}
	return append([]byte(header), raw...), nil
}

type GalaxyUpdate struct {
	Name            string `json:"name"`
	Kind            string `json:"kind"`
	Installed       string `json:"installed"`
	Latest          string `json:"latest"`
	RequiresAnsible string `json:"requires_ansible,omitempty"`
	Compatible      bool   `json:"compatible"`
}

// CheckGalaxyUpdates queries the primary Galaxy server for newer versions.
func (r *Runtime) CheckGalaxyUpdates(ctx context.Context, envID string) ([]GalaxyUpdate, error) {
	env, err := r.RefreshEnvironment(ctx, envID)
	if err != nil {
		return nil, err
	}
	servers, err := r.galaxyServers(ctx)
	if err != nil {
		return nil, err
	}
	base := servers[0].URL
	out := []GalaxyUpdate{}
	for _, c := range env.GalaxyCollections {
		bits := strings.SplitN(c.Name, ".", 2)
		if len(bits) != 2 {
			continue
		}
		endpoint := fmt.Sprintf("%s/api/v3/plugin/ansible/content/published/collections/index/%s/%s/versions/?limit=1",
			base, url.PathEscape(bits[0]), url.PathEscape(bits[1]))
		var raw struct {
			Data []struct {
				Version         string `json:"version"`
				RequiresAnsible string `json:"requires_ansible"`
			} `json:"data"`
		}
		if err := r.getJSON(ctx, endpoint, &raw); err != nil {
			r.Log.Warn("galaxy update check failed", "collection", c.Name, "error", err)
			continue
		}
		if len(raw.Data) > 0 && versionGreater(raw.Data[0].Version, c.Version) {
			compatible := true
			if raw.Data[0].RequiresAnsible != "" {
				compatible = pythonSatisfies(env.AnsibleVersion, raw.Data[0].RequiresAnsible)
			}
			out = append(out, GalaxyUpdate{Name: c.Name, Kind: "collection", Installed: c.Version,
				Latest: raw.Data[0].Version, RequiresAnsible: raw.Data[0].RequiresAnsible, Compatible: compatible})
		}
	}
	return out, nil
}

func ensureWithin(base, target string) error {
	absBase, _ := filepath.Abs(base)
	absTarget, _ := filepath.Abs(target)
	if absTarget != absBase && !strings.HasPrefix(absTarget, absBase+string(filepath.Separator)) {
		return errors.New("path escapes base directory")
	}
	return nil
}

var _ = shared.Now
