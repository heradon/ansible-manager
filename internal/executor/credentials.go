package executor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"ansible-manager/internal/credentials"
	"ansible-manager/internal/inventory"
	"ansible-manager/internal/secret"
)

type agentKey struct {
	Path       string
	Passphrase string
}

type credentialResolution struct {
	env        []string
	extraVars  map[string]any
	redactor   *secret.Redactor
	cleanup    func()
	vaultCount int
}

type loadedCredential struct {
	ID       string
	Name     string
	Type     string
	Fields   []credentials.Field
	Payload  map[string]any
	Scope    string // job, inventory, group, host
	Group    string
	Host     string
	Priority int
}

func (e *Executor) loadCredential(ctx context.Context, id string) (loadedCredential, error) {
	var c loadedCredential
	var encrypted, fieldsJSON string
	err := e.DB.DB.QueryRowContext(ctx, `SELECT c.id,c.name,c.type,c.encrypted_data,COALESCE(t.fields_json,'[]')
		FROM credentials c LEFT JOIN credential_types t ON t.id=c.type WHERE c.id=?`, id).
		Scan(&c.ID, &c.Name, &c.Type, &encrypted, &fieldsJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return c, fmt.Errorf("credential %s no longer exists", id)
	}
	if err != nil {
		return c, err
	}
	payload, err := e.Vault.DecryptJSON(encrypted)
	if err != nil {
		return c, fmt.Errorf("decrypt credential %q: %w", c.Name, err)
	}
	fields, err := credentials.ParseFields(fieldsJSON)
	if err != nil {
		return c, err
	}
	c.Payload = payload
	c.Fields = fields
	return c, nil
}

func (e *Executor) jobCredentialIDs(job Job) []string {
	raw := strings.TrimSpace(job.CredentialRefs)
	if raw == "" {
		return nil
	}
	var objects []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(raw), &objects); err == nil {
		out := make([]string, 0, len(objects))
		for _, o := range objects {
			if o.ID != "" {
				out = append(out, o.ID)
			}
		}
		return out
	}
	var stringsList []string
	if err := json.Unmarshal([]byte(raw), &stringsList); err == nil {
		return stringsList
	}
	return nil
}

func (e *Executor) resolveCredentials(ctx context.Context, job Job, doc *inventory.Document, tmpDir string) (*credentialResolution, error) {
	res := &credentialResolution{
		extraVars: map[string]any{},
		redactor:  e.Vault.Global().Clone(),
		cleanup:   func() {},
	}
	var all []loadedCredential
	// Explicit/template credentials are defaults for all selected hosts.
	for _, id := range e.jobCredentialIDs(job) {
		c, err := e.loadCredential(ctx, id)
		if err != nil {
			return nil, err
		}
		c.Scope = "job"
		all = append(all, c)
	}
	rows, err := e.DB.DB.QueryContext(ctx, `SELECT credential_id,target_type,target_name,priority
		FROM inventory_credentials WHERE inventory_id=? ORDER BY priority ASC`, job.InventoryID)
	if err != nil {
		return nil, err
	}
	type assignment struct {
		id, targetType, targetName string
		priority                   int
	}
	var assigns []assignment
	for rows.Next() {
		var a assignment
		if err := rows.Scan(&a.id, &a.targetType, &a.targetName, &a.priority); err != nil {
			rows.Close()
			return nil, err
		}
		assigns = append(assigns, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, a := range assigns {
		c, err := e.loadCredential(ctx, a.id)
		if err != nil {
			return nil, err
		}
		c.Scope = a.targetType
		c.Priority = a.priority
		switch a.targetType {
		case "group":
			c.Group = a.targetName
		case "host":
			c.Host = a.targetName
		case "inventory":
		default:
			return nil, fmt.Errorf("invalid credential assignment scope %q", a.targetType)
		}
		all = append(all, c)
	}
	// Order scopes: job, inventory, groups root->leaf, host. This defines the
	// documented precedence: host > group > inventory > job template default.
	parsed := doc.Flatten()
	parent := map[string]string{}
	depth := map[string]int{}
	for name, g := range parsed.Groups {
		parent[name] = g.Parent
		if name == "all" {
			depth[name] = 0
		}
	}
	var calcDepth func(string, int)
	calcDepth = func(name string, d int) {
		depth[name] = d
		if d > 50 {
			return
		}
		for child := range parsed.Groups {
			if parent[child] == name && child != name {
				calcDepth(child, d+1)
			}
		}
	}
	calcDepth("all", 0)
	sort.SliceStable(all, func(i, j int) bool {
		rank := func(scope string) int {
			switch scope {
			case "job":
				return 0
			case "inventory":
				return 1
			case "group":
				return 2
			case "host":
				return 4
			}
			return 3
		}
		ri, rj := rank(all[i].Scope), rank(all[j].Scope)
		if ri != rj {
			return ri < rj
		}
		if all[i].Scope == "group" && all[i].Group != all[j].Group {
			return depth[all[i].Group] < depth[all[j].Group]
		}
		return all[i].Priority < all[j].Priority
	})
	var targets []string
	_ = json.Unmarshal([]byte(job.TargetsJSON), &targets)
	targetSet := map[string]bool{}
	for _, h := range targets {
		targetSet[h] = true
	}
	if len(targetSet) == 0 {
		return nil, errors.New("no target hosts")
	}
	hostVars := map[string]map[string]any{}
	for _, h := range targets {
		hostVars[h] = map[string]any{}
	}
	// Locate host maps in the inventory document.
	hostMaps := map[string]map[string]any{}
	var collectHosts func(g *inventory.Group)
	collectHosts = func(g *inventory.Group) {
		if g == nil {
			return
		}
		for h, vars := range g.Hosts {
			if targetSet[h] {
				if vars == nil {
					vars = map[string]any{}
					g.Hosts[h] = vars
				}
				hostMaps[h] = vars
			}
		}
		for _, child := range g.Children {
			collectHosts(child)
		}
	}
	collectHosts(doc.All)
	// Ancestor groups by host (used for group-scoped credentials).
	hostAncestors := map[string]map[string]bool{}
	for h := range targetSet {
		hostAncestors[h] = map[string]bool{"all": true}
		if ph, ok := parsed.Hosts[h]; ok {
			for _, g := range ph.Groups {
				cur := g
				for cur != "" {
					hostAncestors[h][cur] = true
					cur = parent[cur]
				}
			}
		}
	}
	// Agent keys with passphrases.
	var agentKeys []agentKey
	for _, c := range all {
		scopedHosts := []string{}
		switch c.Scope {
		case "job", "inventory":
			scopedHosts = targets
		case "group":
			for h := range targetSet {
				if hostAncestors[h][c.Group] {
					scopedHosts = append(scopedHosts, h)
				}
			}
		case "host":
			if targetSet[c.Host] {
				scopedHosts = []string{c.Host}
			}
		}
		sort.Strings(scopedHosts)
		if len(scopedHosts) == 0 && (c.Scope == "group" || c.Scope == "host") {
			continue
		}
		for _, f := range c.Fields {
			v, ok := c.Payload[f.Key]
			if !ok {
				continue
			}
			if f.Type == "password" || f.Purpose == "secret" || f.Purpose == "vault" || f.Purpose == "become" || f.Purpose == "ssh_key" {
				res.redactor.Add(fmt.Sprint(v))
			}
		}
		setAll := func(key string, val any) {
			for _, h := range scopedHosts {
				hostVars[h][key] = val
			}
		}
		secretString := func(key string) string {
			v, ok := c.Payload[key]
			if !ok || v == nil {
				return ""
			}
			return fmt.Sprint(v)
		}
		switch c.Type {
		case "ssh_password":
			user := secretString("username")
			pass := secretString("password")
			if user != "" {
				setAll("ansible_user", user)
			}
			if pass != "" {
				setAll("ansible_password", pass)
				setAll("ansible_connection", "ssh")
			}
			if become := secretString("become_password"); become != "" {
				setAll("ansible_become_password", become)
			}
		case "ssh_key":
			if user := secretString("username"); user != "" {
				setAll("ansible_user", user)
			}
			key := secretString("private_key")
			if key != "" {
				keyPath := filepath.Join(tmpDir, "keys", sanitizeFile(c.ID)+".key")
				if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
					return nil, err
				}
				if err := os.WriteFile(keyPath, []byte(key), 0o600); err != nil {
					return nil, err
				}
				setAll("ansible_ssh_private_key_file", keyPath)
				setAll("ansible_connection", "ssh")
				if pass := secretString("passphrase"); pass != "" {
					agentKeys = append(agentKeys, agentKey{Path: keyPath, Passphrase: pass})
				}
			}
			if become := secretString("become_password"); become != "" {
				setAll("ansible_become_password", become)
			}
		case "become_password":
			if become := secretString("password"); become != "" {
				setAll("ansible_become_password", become)
			}
		case "vault_password":
			if v := secretString("password"); v != "" {
				res.vaultCount++
				res.env = setEnv(res.env, "ANSIBLE_VAULT_PASSWORD_FILE", filepath.Join(tmpDir, "vault-password"))
				if err := os.WriteFile(filepath.Join(tmpDir, "vault-password"), []byte(v+"\n"), 0o600); err != nil {
					return nil, err
				}
				res.redactor.Add(v)
			}
		case "winrm":
			if user := secretString("username"); user != "" {
				setAll("ansible_user", user)
			}
			if pass := secretString("password"); pass != "" {
				setAll("ansible_password", pass)
				setAll("ansible_connection", "winrm")
			}
			if port := secretString("port"); port != "" {
				if n, err := strconv.Atoi(port); err == nil {
					setAll("ansible_port", n)
				}
			}
			if transport := secretString("transport"); transport != "" {
				setAll("ansible_winrm_transport", transport)
			}
			setAll("ansible_connection", "winrm")
		case "git", "git_token":
			// Git credentials are used for project synchronisation, not for
			// target host connections.
		case "api_token":
			if token := secretString("token"); token != "" {
				res.extraVars["api_token"] = token
			}
		default:
			for _, f := range c.Fields {
				val, ok := c.Payload[f.Key]
				if !ok {
					continue
				}
				switch f.Purpose {
				case "env":
					if f.EnvVar != "" {
						res.env = setEnv(res.env, f.EnvVar, fmt.Sprint(val))
					}
				case "extra_var":
					name := f.ExtraVar
					if name == "" {
						name = f.Key
					}
					res.extraVars[name] = val
				default:
					if f.Type == "password" {
						res.extraVars[f.Key] = val
					}
				}
			}
		}
	}
	for h, vars := range hostMaps {
		for k, v := range hostVars[h] {
			vars[k] = v
		}
	}
	if len(agentKeys) > 0 {
		env, cleanup, err := startSSHAgent(ctx, tmpDir, agentKeys)
		if err != nil {
			return nil, fmt.Errorf("prepare SSH key passphrase agent: %w", err)
		}
		res.env = append(res.env, env...)
		res.cleanup = cleanup
	}
	return res, nil
}

func sanitizeFile(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "key"
	}
	return b.String()
}

func setEnv(env []string, key, value string) []string {
	prefix := key + "="
	for i, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			env[i] = prefix + value
			return env
		}
	}
	return append(env, prefix+value)
}

func startSSHAgent(ctx context.Context, tmpDir string, keys []agentKey) ([]string, func(), error) {
	// This helper is intentionally small and relies on OpenSSH's ssh-agent and
	// ssh-add. It is only invoked when an encrypted private key is configured.
	agentCmd := exec.CommandContext(ctx, "ssh-agent", "-s")
	out, err := agentCmd.Output()
	if err != nil {
		return nil, func() {}, errors.New("ssh-agent is required for encrypted SSH private keys")
	}
	sock, pid := "", ""
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "SSH_AUTH_SOCK=") {
			sock = strings.TrimSuffix(strings.TrimPrefix(line, "SSH_AUTH_SOCK="), ";")
		}
		if strings.HasPrefix(line, "SSH_AGENT_PID=") {
			pid = strings.TrimSuffix(strings.TrimPrefix(line, "SSH_AGENT_PID="), ";")
		}
	}
	if sock == "" || pid == "" {
		return nil, func() {}, errors.New("could not parse ssh-agent output")
	}
	cleanup := func() {
		if n, err := strconv.Atoi(pid); err == nil && n > 1 {
			_ = exec.Command("kill", strconv.Itoa(n)).Run()
		}
	}
	for _, key := range keys {
		askpass := filepath.Join(tmpDir, "ssh-askpass.sh")
		script := "#!/bin/sh\nprintf '%s\\n' \"$AM_SSH_KEY_PASSPHRASE\"\n"
		if err := os.WriteFile(askpass, []byte(script), 0o700); err != nil {
			cleanup()
			return nil, func() {}, err
		}
		cmd := exec.CommandContext(ctx, "ssh-add", "-q", key.Path)
		cmd.Env = append(os.Environ(),
			"SSH_AUTH_SOCK="+sock,
			"SSH_ASKPASS="+askpass,
			"SSH_ASKPASS_REQUIRE=force",
			"DISPLAY=:0",
			"AM_SSH_KEY_PASSPHRASE="+key.Passphrase,
		)
		cmd.Stdin = nil
		if err := cmd.Run(); err != nil {
			cleanup()
			return nil, func() {}, fmt.Errorf("ssh-add failed (wrong passphrase or unsupported key): %w", err)
		}
	}
	return []string{"SSH_AUTH_SOCK=" + sock, "SSH_AGENT_PID=" + pid}, cleanup, nil
}
