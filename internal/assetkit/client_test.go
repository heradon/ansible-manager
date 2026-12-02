package assetkit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEnabled(t *testing.T) {
	for _, tc := range []struct {
		value any
		want  bool
	}{
		{true, true}, {false, false}, {"true", true}, {"false", false}, {float64(1), true}, {nil, false},
	} {
		if got := Enabled(Asset{Fields: map[string]any{"ansible_enabled": tc.value}}); got != tc.want {
			t.Errorf("Enabled(%v)=%v, want %v", tc.value, got, tc.want)
		}
	}
}

func TestClientListAndUpsert(t *testing.T) {
	var upserted map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Fatal("missing bearer token")
		}
		switch {
		case r.URL.Path == "/api/v1/assets" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(AssetPage{Items: []Asset{{
				ID: "a1", Name: "web1", AssetType: "physical_server",
				Fields: map[string]any{"ansible_enabled": true},
			}}, Total: 1, Page: 1, PerPage: 200, Pages: 1})
		case r.URL.Path == "/api/v1/assets/upsert" && r.Method == http.MethodPost:
			_ = json.NewDecoder(r.Body).Decode(&upserted)
			_ = json.NewEncoder(w).Encode(Asset{ID: "a1", Name: "web1"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client, err := New(server.URL, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	assets, err := client.ListAssets(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(assets) != 1 || assets[0].ID != "a1" || !Enabled(assets[0]) {
		t.Fatalf("unexpected assets: %+v", assets)
	}
	if _, err := client.UpsertFields(context.Background(), "ansible-manager", "web1", map[string]any{"ram_mb": 4096}); err != nil {
		t.Fatal(err)
	}
	if upserted["source"] != "ansible-manager" || upserted["external_id"] != "web1" {
		t.Fatalf("unexpected upsert body: %#v", upserted)
	}
}

func TestInvalidURL(t *testing.T) {
	for _, value := range []string{"", "localhost:8081", "ftp://example.com", "http://"} {
		if _, err := New(value, "x"); err == nil {
			t.Fatalf("URL %q accepted", value)
		}
	}
}

func TestAPIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"bad token"}}`))
	}))
	defer server.Close()
	client, _ := New(server.URL, "wrong")
	_, err := client.Ping(context.Background())
	if err == nil || !strings.Contains(err.Error(), "bad token") {
		t.Fatalf("unexpected error: %v", err)
	}
}
