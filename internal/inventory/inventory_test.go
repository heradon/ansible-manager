package inventory

import (
	"strings"
	"testing"
)

const sample = `all:
  vars:
    timezone: UTC
  hosts:
    bastion:
      ansible_host: 192.0.2.10
  children:
    webservers:
      hosts:
        web1:
          http_port: 80
        web2: {}
      vars:
        role: web
      children:
        webservers_canary:
          hosts:
            web3: {}
    databases:
      hosts:
        db1: {}
`

func TestParseNestedInventory(t *testing.T) {
	doc, err := ParseYAML([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	parsed := doc.Flatten()
	if len(parsed.Hosts) != 5 {
		t.Fatalf("expected 5 hosts, got %d", len(parsed.Hosts))
	}
	if parsed.Groups["webservers_canary"] == nil {
		t.Fatal("nested group missing")
	}
	targets, err := ResolveTargets(doc, "webservers")
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 3 {
		t.Fatalf("expected 3 webserver hosts, got %v", targets)
	}
	targets, err = ResolveTargets(doc, "webservers:&webservers_canary")
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 1 || targets[0] != "web3" {
		t.Fatalf("intersection failed: %v", targets)
	}
	targets, err = ResolveTargets(doc, "all,!webservers")
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 2 {
		t.Fatalf("exclusion failed: %v", targets)
	}
}

func TestINIRoundTrip(t *testing.T) {
	ini := `[webservers]
web1 ansible_host=192.0.2.11 http_port=8080

[webservers:vars]
role=web

[all:vars]
timezone=UTC
`
	doc, err := ParseINI([]byte(ini))
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.HostNames()) != 1 {
		t.Fatalf("expected 1 host, got %v", doc.HostNames())
	}
	out, err := doc.ExportINI()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "web1") || !strings.Contains(string(out), "[webservers:vars]") {
		t.Fatalf("unexpected INI output:\n%s", out)
	}
	reparsed, err := ParseINI(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(reparsed.HostNames()) != 1 {
		t.Fatal("INI round trip lost hosts")
	}
}

func TestInvalidInventoryRejected(t *testing.T) {
	if _, err := ParseYAML([]byte("all:\n  unexpected: {}\n")); err == nil {
		t.Fatal("unsupported key accepted")
	}
	if _, err := ParseYAML([]byte("all:\n  children:\n    all: {}\n")); err == nil {
		t.Fatal("nested all group accepted")
	}
}
