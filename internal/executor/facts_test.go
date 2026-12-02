package executor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteJobFacts(t *testing.T) {
	root := t.TempDir()
	privateData := filepath.Join(root, "runner")
	events := filepath.Join(privateData, "artifacts", "123", "job_events")
	if err := os.MkdirAll(events, 0o700); err != nil {
		t.Fatal(err)
	}
	event := map[string]any{
		"event": "runner_on_ok",
		"event_data": map[string]any{
			"host": "192.0.2.10",
			"res": map[string]any{
				"ansible_facts": map[string]any{
					"ansible_memtotal_mb":        float64(4096),
					"ansible_processor_vcpus":    float64(4),
					"ansible_distribution":       "Debian",
					"ansible_default_ipv4":       map[string]any{"address": "192.0.2.10", "macaddress": "aa:bb:cc:dd:ee:ff"},
					"ansible_env":                map[string]any{"SECRET": "must-not-be-stored"},
					"ansible_installed_packages": []any{"huge"},
				},
			},
		},
	}
	raw, _ := json.Marshal(event)
	if err := os.WriteFile(filepath.Join(events, "1.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	execDir := filepath.Join(root, "execution")
	if err := writeJobFacts(privateData, execDir); err != nil {
		t.Fatal(err)
	}
	stored, err := os.ReadFile(filepath.Join(execDir, "facts.json"))
	if err != nil {
		t.Fatal(err)
	}
	var facts map[string]map[string]any
	if err := json.Unmarshal(stored, &facts); err != nil {
		t.Fatal(err)
	}
	if facts["192.0.2.10"]["ansible_distribution"] != "Debian" {
		t.Fatalf("facts not extracted: %v", facts)
	}
	if _, exists := facts["192.0.2.10"]["ansible_env"]; exists {
		t.Fatal("unlisted/sensitive fact was stored")
	}
}

func TestWriteJobFactsNoEvents(t *testing.T) {
	root := t.TempDir()
	privateData := filepath.Join(root, "runner")
	if err := os.MkdirAll(privateData, 0o700); err != nil {
		t.Fatal(err)
	}
	execDir := filepath.Join(root, "execution")
	if err := writeJobFacts(privateData, execDir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(execDir, "facts.json")); !os.IsNotExist(err) {
		t.Fatal("facts file should not be created without events")
	}
}
