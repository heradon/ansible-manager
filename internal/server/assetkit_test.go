package server

import "testing"

func TestAssetKitFactFields(t *testing.T) {
	facts := map[string]any{
		"ansible_memtotal_mb":          float64(8192),
		"ansible_processor_vcpus":      float64(8),
		"ansible_fqdn":                 "box.example.test",
		"ansible_distribution":         "Debian",
		"ansible_distribution_version": "13.6",
		"ansible_default_ipv4": map[string]any{
			"address":    "192.0.2.10",
			"macaddress": "aa:bb:cc:dd:ee:ff",
		},
		"ansible_system_vendor":  "Example",
		"ansible_product_name":   "Box",
		"ansible_product_serial": "SERIAL",
		"ansible_bios_version":   "1.2.3",
		"ansible_processor":      []any{"0", "GenuineIntel", "Xeon"},
	}
	fields := assetKitFactFields("physical_server", facts)
	checks := map[string]any{
		"ram_mb": 8192, "cpu_cores": 8, "os": "Debian", "os_version": "13.6", "fqdn": "box.example.test",
		"ip_address": "192.0.2.10", "mac_address": "aa:bb:cc:dd:ee:ff",
		"manufacturer": "Example", "model": "Box", "serial_number": "SERIAL",
		"firmware": "1.2.3", "cpu": "Xeon",
	}
	for key, want := range checks {
		if fields[key] != want {
			t.Errorf("field %s = %#v, want %#v", key, fields[key], want)
		}
	}
	vm := assetKitFactFields("virtual_machine", facts)
	if _, exists := vm["manufacturer"]; exists {
		t.Fatal("virtual machine should not receive physical-server fields")
	}
	container := assetKitFactFields("container", facts)
	if container["ip_address"] != "192.0.2.10" || container["mac_address"] != nil {
		t.Fatalf("unexpected container fields: %#v", container)
	}
	if got := assetKitFactFields("other", facts); got != nil {
		t.Fatalf("other type should not receive facts: %#v", got)
	}
}

func TestSoftwareRows(t *testing.T) {
	facts := map[string]any{
		"packages": map[string]any{
			"bash": []any{map[string]any{"name": "bash", "version": "5.2", "arch": "amd64"}},
			"curl": []any{map[string]any{"name": "curl", "version": "8.0", "arch": "amd64"}},
		},
	}
	rows := softwareRows(facts)
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %#v", rows)
	}
	if rows[0]["name"] != "bash" || rows[0]["version"] != "5.2" || rows[0]["architecture"] != "amd64" {
		t.Fatalf("unexpected row: %#v", rows[0])
	}
	fields := assetKitFactFields("physical_server", facts)
	if len(fields["installed_software"].([]map[string]any)) != 2 {
		t.Fatalf("installed_software not mapped: %#v", fields)
	}
}
