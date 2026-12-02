package executor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writeFactCache(t *testing.T, privateData, host string, facts map[string]any) {
	t.Helper()
	dir := filepath.Join(privateData, "artifacts", "run", "fact_cache")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(facts)
	envelope, _ := json.Marshal(map[string]string{"__payload__": string(payload)})
	if err := os.WriteFile(filepath.Join(dir, "s1_"+host), envelope, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestWriteJobFactsFactCache(t *testing.T) {
	root := t.TempDir()
	privateData := filepath.Join(root, "runner")
	writeFactCache(t, privateData, "192.0.2.10", map[string]any{
		"ansible_memtotal_mb":     float64(4096),
		"ansible_processor_vcpus": float64(4),
		"ansible_distribution":    "Debian",
		"ansible_default_ipv4":    map[string]any{"address": "192.0.2.10"},
		"ansible_env":             map[string]any{"SECRET": "must-not-be-stored"},
		"installed_packages":      []any{"huge"},
		"packages":                map[string]any{"bash": []any{map[string]any{"name": "bash", "version": "5.2", "arch": "amd64"}}},
	})
	execDir := filepath.Join(root, "execution")
	if err := writeJobFacts(privateData, execDir); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(execDir, "facts.json"))
	if err != nil {
		t.Fatal(err)
	}
	var facts map[string]map[string]any
	if err := json.Unmarshal(raw, &facts); err != nil {
		t.Fatal(err)
	}
	if facts["192.0.2.10"]["ansible_distribution"] != "Debian" {
		t.Fatalf("facts not extracted: %v", facts)
	}
	if _, exists := facts["192.0.2.10"]["ansible_env"]; exists {
		t.Fatal("unlisted/sensitive fact was stored")
	}
	if facts["192.0.2.10"]["packages"] == nil {
		t.Fatal("package facts were not retained")
	}
}
