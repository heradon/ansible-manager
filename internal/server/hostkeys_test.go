package server

import (
	"encoding/base64"
	"strings"
	"testing"

	"ansible-manager/internal/inventory"
)

func testInventory(t *testing.T) *inventory.Parsed {
	t.Helper()
	doc, err := inventory.ParseYAML([]byte(`all:
  vars:
    ansible_port: 2222
  children:
    web:
      hosts:
        web1:
          ansible_host: 192.0.2.10
        web2:
          ansible_host: 192.0.2.11
          ansible_port: 2200
    local:
      vars:
        ansible_connection: local
      hosts:
        localhost: {}
    windows:
      vars:
        ansible_connection: winrm
      hosts:
        win1: {}
    broken:
      hosts:
        bad:
          ansible_host: "-oProxyCommand=bad"
`))
	if err != nil {
		t.Fatal(err)
	}
	return doc.Flatten()
}

func TestResolveSSHHostTarget(t *testing.T) {
	parsed := testInventory(t)
	target := resolveSSHHostTarget(parsed, "web1")
	if target.SkipReason != "" || target.Address != "192.0.2.10" || target.Port != 2222 {
		t.Fatalf("unexpected target: %+v", target)
	}
	target = resolveSSHHostTarget(parsed, "web2")
	if target.Port != 2200 {
		t.Fatalf("host port override not applied: %+v", target)
	}
	target = resolveSSHHostTarget(parsed, "localhost")
	if target.SkipReason == "" {
		t.Fatal("local connection should be skipped")
	}
	target = resolveSSHHostTarget(parsed, "win1")
	if !strings.Contains(target.SkipReason, "winrm") {
		t.Fatalf("winrm skip reason missing: %q", target.SkipReason)
	}
	target = resolveSSHHostTarget(parsed, "bad")
	if target.SkipReason == "" {
		t.Fatal("unsafe target should be rejected")
	}
}

func TestEffectiveInventoryVars(t *testing.T) {
	parsed := testInventory(t)
	vars := effectiveInventoryVars(parsed, "web2")
	if stringValue(vars["ansible_host"]) != "192.0.2.11" {
		t.Fatalf("host var not applied: %v", vars)
	}
	if stringValue(vars["ansible_port"]) != "2200" {
		t.Fatalf("host port should override group port: %v", vars["ansible_port"])
	}
}

func TestParseScannedHostKeys(t *testing.T) {
	blob := base64.StdEncoding.EncodeToString([]byte("test-host-key-blob"))
	out := "# comment\n192.0.2.10 ssh-ed25519 " + blob + "\n192.0.2.10 ssh-ed25519 " + blob + "\n"
	keys := parseScannedHostKeys(out)
	if len(keys) != 1 {
		t.Fatalf("expected one deduplicated key, got %d", len(keys))
	}
	if keys[0].HostToken != "192.0.2.10" || keys[0].KeyType != "ssh-ed25519" {
		t.Fatalf("unexpected key: %+v", keys[0])
	}
	if !strings.HasPrefix(keys[0].Fingerprint, "SHA256:") {
		t.Fatalf("unexpected fingerprint: %s", keys[0].Fingerprint)
	}
}

func TestKnownHostsLineMatches(t *testing.T) {
	if !knownHostsLineMatches("192.0.2.10 ssh-ed25519 AAAA", "192.0.2.10") {
		t.Fatal("plain host entry not matched")
	}
	if !knownHostsLineMatches("[192.0.2.10]:2222 ssh-ed25519 AAAA", "[192.0.2.10]:2222") {
		t.Fatal("non-standard port entry not matched")
	}
	if knownHostsLineMatches("192.0.2.11 ssh-ed25519 AAAA", "192.0.2.10") {
		t.Fatal("different host matched")
	}
	if knownHostsLineMatches("# 192.0.2.10 comment", "192.0.2.10") {
		t.Fatal("comment matched")
	}
}
