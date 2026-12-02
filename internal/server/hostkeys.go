package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"ansible-manager/internal/inventory"
)

// knownHostsMu serializes read-modify-write cycles for the service account's
// known_hosts file. Scans themselves run concurrently, but the file is updated
// once per request.
var knownHostsMu sync.Mutex

var sshTargetPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]*$`)

type inventoryHostKeyRequest struct {
	Hosts []string `json:"hosts"`
}

type inventoryHostKeyResult struct {
	Host         string           `json:"host"`
	Address      string           `json:"address,omitempty"`
	Port         int              `json:"port,omitempty"`
	OK           bool             `json:"ok"`
	Skipped      bool             `json:"skipped,omitempty"`
	Keys         int              `json:"keys,omitempty"`
	Fingerprints []string         `json:"fingerprints,omitempty"`
	Error        string           `json:"error,omitempty"`
	scanned      []scannedHostKey `json:"-"`
}

type sshHostTarget struct {
	Host       string
	Address    string
	Port       int
	SkipReason string
}

type scannedHostKey struct {
	HostToken   string
	KeyType     string
	KeyBlob     string
	Fingerprint string
}

// handleTrustInventoryHostKeys scans SSH host keys for selected inventory hosts
// and adds them to the service account's known_hosts file. The administrator
// explicitly chooses the hosts in the UI, so this is a trust-on-first-use
// operation; fingerprints are returned for verification.
func (s *Server) handleTrustInventoryHostKeys(w http.ResponseWriter, r *http.Request) {
	var req inventoryHostKeyRequest
	if r.ContentLength > 0 {
		if !decodeJSON(w, r, &req) {
			return
		}
	}
	_, content, err := s.inventoryContent(r.Context(), r.PathValue("id"))
	if err != nil {
		notFound(w, err.Error())
		return
	}
	doc, err := inventory.ParseYAML([]byte(content))
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	parsed := doc.Flatten()
	hosts := req.Hosts
	if len(hosts) == 0 {
		hosts = append([]string{}, parsed.HostOrder...)
	}
	if len(hosts) == 0 {
		badRequest(w, "inventory has no hosts")
		return
	}
	if len(hosts) > 200 {
		badRequest(w, "select at most 200 hosts per request")
		return
	}
	seen := map[string]bool{}
	for _, h := range hosts {
		if _, ok := parsed.Hosts[h]; !ok {
			badRequest(w, fmt.Sprintf("host %q does not exist in this inventory", h))
			return
		}
		if seen[h] {
			badRequest(w, fmt.Sprintf("host %q is listed more than once", h))
			return
		}
		seen[h] = true
	}

	targets := make([]sshHostTarget, len(hosts))
	for i, h := range hosts {
		targets[i] = resolveSSHHostTarget(parsed, h)
	}

	results := make([]inventoryHostKeyResult, len(hosts))
	var mu sync.Mutex
	sem := make(chan struct{}, 5)
	var wg sync.WaitGroup
	for i, target := range targets {
		if target.SkipReason != "" {
			results[i] = inventoryHostKeyResult{Host: target.Host, Address: target.Address, Port: target.Port, Skipped: true, Error: target.SkipReason}
			continue
		}
		wg.Add(1)
		go func(i int, target sshHostTarget) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-r.Context().Done():
				results[i] = inventoryHostKeyResult{Host: target.Host, Address: target.Address, Port: target.Port, Error: r.Context().Err().Error()}
				return
			}
			keys, scanErr := scanSSHHostKeys(r.Context(), target)
			result := inventoryHostKeyResult{Host: target.Host, Address: target.Address, Port: target.Port, Keys: len(keys), scanned: keys}
			for _, key := range keys {
				result.Fingerprints = append(result.Fingerprints, key.KeyType+" "+key.Fingerprint)
			}
			if scanErr != nil {
				result.Error = scanErr.Error()
			} else {
				result.OK = true
			}
			mu.Lock()
			results[i] = result
			mu.Unlock()
		}(i, target)
	}
	wg.Wait()

	trusted := 0
	for _, result := range results {
		if result.OK {
			trusted++
		}
	}
	knownHosts := ""
	if trusted > 0 {
		err = updateKnownHosts(results)
		if err != nil {
			for i := range results {
				if results[i].OK {
					results[i].OK = false
					results[i].Error = "could not write known_hosts: " + err.Error()
				}
			}
			trusted = 0
		} else if path, pathErr := knownHostsPath(); pathErr == nil {
			knownHosts = path
		}
	}
	failed := 0
	skipped := 0
	for _, result := range results {
		if result.Skipped {
			skipped++
		} else if !result.OK {
			failed++
		}
	}
	if trusted > 0 {
		u := currentUser(r)
		_ = s.DB.Audit(r.Context(), u.ID, u.Username, "inventory.host_keys.trust", "inventory", r.PathValue("id"),
			fmt.Sprintf("%d host(s) trusted", trusted))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"known_hosts": knownHosts,
		"results":     results,
		"trusted":     trusted,
		"failed":      failed,
		"skipped":     skipped,
	})
}

func resolveSSHHostTarget(parsed *inventory.Parsed, host string) sshHostTarget {
	target := sshHostTarget{Host: host, Address: host, Port: 22}
	if parsed == nil {
		target.SkipReason = "inventory could not be parsed"
		return target
	}
	vars := effectiveInventoryVars(parsed, host)
	conn := strings.ToLower(strings.TrimSpace(stringValue(vars["ansible_connection"])))
	switch conn {
	case "", "ssh", "smart", "paramiko", "libssh":
	case "local":
		target.SkipReason = "connection type local does not use SSH host keys"
		return target
	case "winrm", "psrp":
		target.SkipReason = "connection type " + conn + " does not use SSH host keys"
		return target
	default:
		target.SkipReason = "connection type " + conn + " is not an SSH connection"
		return target
	}
	if address := strings.TrimSpace(stringValue(vars["ansible_host"])); address != "" {
		target.Address = address
	} else if address := strings.TrimSpace(stringValue(vars["ansible_ssh_host"])); address != "" {
		target.Address = address
	}
	if portValue := stringValue(vars["ansible_port"]); portValue != "" {
		n, err := strconv.Atoi(strings.TrimSpace(portValue))
		if err != nil {
			target.SkipReason = "invalid SSH port"
			return target
		}
		target.Port = n
	} else if portValue := stringValue(vars["ansible_ssh_port"]); portValue != "" {
		n, err := strconv.Atoi(strings.TrimSpace(portValue))
		if err != nil {
			target.SkipReason = "invalid SSH port"
			return target
		}
		target.Port = n
	}
	if target.Port < 1 || target.Port > 65535 {
		target.SkipReason = "invalid SSH port"
		return target
	}
	if !validSSHTarget(target.Address) {
		target.SkipReason = "host address is not a valid SSH hostname or IP address"
	}
	return target
}

func effectiveInventoryVars(parsed *inventory.Parsed, host string) map[string]any {
	vars := map[string]any{}
	if all := parsed.Groups["all"]; all != nil {
		for k, v := range all.Vars {
			vars[k] = v
		}
	}
	h := parsed.Hosts[host]
	if h == nil {
		return vars
	}
	chains := map[string]bool{}
	for _, group := range h.Groups {
		for current := group; current != ""; {
			g := parsed.Groups[current]
			if g == nil {
				break
			}
			chains[current] = true
			current = g.Parent
		}
	}
	names := make([]string, 0, len(chains))
	for name := range chains {
		if name != "all" {
			names = append(names, name)
		}
	}
	sort.Slice(names, func(i, j int) bool {
		di, dj := strings.Count(names[i], "/"), strings.Count(names[j], "/")
		if di != dj {
			return di < dj
		}
		return names[i] < names[j]
	})
	for _, name := range names {
		if g := parsed.Groups[name]; g != nil {
			for k, v := range g.Vars {
				vars[k] = v
			}
		}
	}
	for k, v := range h.Variables {
		vars[k] = v
	}
	return vars
}

func stringValue(value any) string {
	if value == nil {
		return ""
	}
	switch v := value.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	default:
		return fmt.Sprint(v)
	}
}

func validSSHTarget(target string) bool {
	if target == "" || len(target) > 253 || strings.HasPrefix(target, "-") || !sshTargetPattern.MatchString(target) {
		return false
	}
	return true
}

func scanSSHHostKeys(ctx context.Context, target sshHostTarget) ([]scannedHostKey, error) {
	binary, err := exec.LookPath("ssh-keyscan")
	if err != nil {
		return nil, errors.New("ssh-keyscan is not installed (install openssh-client)")
	}
	scanCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	args := []string{"-T", "10"}
	if target.Port != 22 {
		args = append(args, "-p", strconv.Itoa(target.Port))
	}
	args = append(args, target.Address)
	cmd := exec.CommandContext(scanCtx, binary, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, runErr := cmd.CombinedOutput()
	keys := parseScannedHostKeys(string(out))
	if len(keys) == 0 {
		if scanCtx.Err() != nil {
			return nil, errors.New("SSH host key scan timed out")
		}
		message := strings.TrimSpace(string(out))
		if message == "" {
			message = "no SSH host keys received"
		}
		if runErr != nil {
			message = strings.TrimSpace(message + ": " + runErr.Error())
		}
		return nil, errors.New(sharedTruncate(message, 1000))
	}
	return keys, nil
}

func parseScannedHostKeys(output string) []scannedHostKey {
	seen := map[string]bool{}
	keys := []scannedHostKey{}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		hostToken, keyType, blob := fields[0], fields[1], fields[2]
		raw, err := base64.StdEncoding.DecodeString(blob)
		if err != nil || len(raw) == 0 {
			continue
		}
		fingerprint := "SHA256:" + base64.RawStdEncoding.EncodeToString(sha256Sum(raw))
		dedupe := hostToken + "\x00" + keyType + "\x00" + blob
		if seen[dedupe] {
			continue
		}
		seen[dedupe] = true
		keys = append(keys, scannedHostKey{HostToken: hostToken, KeyType: keyType, KeyBlob: blob, Fingerprint: fingerprint})
	}
	return keys
}

func sha256Sum(data []byte) []byte {
	sum := sha256.Sum256(data)
	return sum[:]
}

func updateKnownHosts(results []inventoryHostKeyResult) error {
	path, err := knownHostsPath()
	if err != nil {
		return err
	}
	knownHostsMu.Lock()
	defer knownHostsMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	existing, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	lines := strings.Split(strings.TrimSuffix(string(existing), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		lines = nil
	}
	for i := range results {
		if !results[i].OK {
			continue
		}
		keys := results[i].scanned
		if len(keys) == 0 {
			continue
		}
		scanToken := keys[0].HostToken
		kept := lines[:0]
		for _, line := range lines {
			if !knownHostsLineMatches(line, scanToken) {
				kept = append(kept, line)
			}
		}
		lines = kept
		for _, key := range keys {
			lines = append(lines, key.HostToken+" "+key.KeyType+" "+key.KeyBlob)
		}
	}
	if len(lines) == 0 {
		return errors.New("no host keys to write")
	}
	content := strings.Join(lines, "\n") + "\n"
	tmp, err := os.CreateTemp(filepath.Dir(path), ".known_hosts-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	_ = os.Chmod(path, 0o600)
	return nil
}

func knownHostsLineMatches(line, scanToken string) bool {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return false
	}
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return false
	}
	for _, token := range strings.Split(fields[0], ",") {
		if token == scanToken {
			return true
		}
	}
	return false
}

func knownHostsPath() (string, error) {
	// OpenSSH resolves ~/.ssh from the passwd database, not from $HOME.
	// Using the same home keeps the UI's trust action effective for the
	// subsequent Ansible/SSH child process.
	if u, err := user.Current(); err == nil && u.HomeDir != "" {
		return filepath.Join(u.HomeDir, ".ssh", "known_hosts"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("cannot determine the service user's home directory")
	}
	return filepath.Join(home, ".ssh", "known_hosts"), nil
}

func sharedTruncate(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit] + "…"
}
