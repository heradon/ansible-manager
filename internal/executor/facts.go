package executor

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// factKeys is deliberately a small allow-list. Runner artifacts can contain
// large and sensitive fact structures; only the fields needed by the asset
// integration are persisted.
var factKeys = []string{
	"ansible_memtotal_mb",
	"ansible_processor_vcpus",
	"ansible_processor_cores",
	"ansible_processor",
	"ansible_distribution",
	"ansible_distribution_version",
	"ansible_default_ipv4",
	"ansible_system_vendor",
	"ansible_product_name",
	"ansible_product_serial",
	"ansible_bios_version",
	"ansible_fqdn",
	"packages",
}

type runnerFactEvent struct {
	Event     string `json:"event"`
	EventData struct {
		Host         string         `json:"host"`
		Res          map[string]any `json:"res"`
		AnsibleFacts map[string]any `json:"ansible_facts"`
	} `json:"event_data"`
}

// writeJobFacts extracts facts from ansible-runner's job_events and stores a
// small, stable fact document next to the job's stdout. It is best effort: a
// failed extraction never changes the result of an Ansible job.
func writeJobFacts(privateDataDir, execDir string) error {
	artifacts := filepath.Join(privateDataDir, "artifacts")
	facts := map[string]map[string]any{}
	err := filepath.WalkDir(artifacts, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		if strings.Contains(filepath.ToSlash(path), "/fact_cache/") {
			raw, err := os.ReadFile(path)
			if err != nil || len(raw) > 8<<20 {
				return nil
			}
			var envelope struct {
				Payload string `json:"__payload__"`
			}
			if json.Unmarshal(raw, &envelope) != nil || envelope.Payload == "" {
				return nil
			}
			var rawFacts map[string]any
			if json.Unmarshal([]byte(envelope.Payload), &rawFacts) != nil {
				return nil
			}
			host := strings.TrimPrefix(entry.Name(), "s1_")
			if host == "" {
				host = strings.TrimSpace(factString(rawFacts["ansible_hostname"]))
			}
			if host != "" {
				facts[host] = selectedFacts(rawFacts)
			}
			return nil
		}
		if !strings.HasSuffix(entry.Name(), ".json") || !strings.Contains(filepath.ToSlash(path), "/job_events/") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil || len(raw) > 8<<20 {
			return nil
		}
		var event runnerFactEvent
		if json.Unmarshal(raw, &event) != nil || event.Event != "runner_on_ok" {
			return nil
		}
		source := event.EventData.Res
		if source == nil {
			source = event.EventData.AnsibleFacts
		}
		rawFacts, _ := source["ansible_facts"].(map[string]any)
		if len(rawFacts) == 0 {
			rawFacts = event.EventData.AnsibleFacts
		}
		if len(rawFacts) == 0 {
			return nil
		}
		host := strings.TrimSpace(event.EventData.Host)
		if host == "" {
			if value, ok := rawFacts["ansible_hostname"].(string); ok {
				host = strings.TrimSpace(value)
			}
		}
		if host == "" {
			return nil
		}
		facts[host] = selectedFacts(rawFacts)
		return nil
	})
	if err != nil {
		return err
	}
	for host, values := range facts {
		if len(values) == 0 {
			delete(facts, host)
		}
	}
	if len(facts) == 0 {
		return nil
	}
	if err := os.MkdirAll(execDir, 0o700); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(facts, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(execDir, "facts.json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func selectedFacts(rawFacts map[string]any) map[string]any {
	selected := map[string]any{}
	for _, key := range factKeys {
		if value, ok := rawFacts[key]; ok && value != nil {
			selected[key] = value
		}
	}
	return selected
}

func factString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		return ""
	}
}
