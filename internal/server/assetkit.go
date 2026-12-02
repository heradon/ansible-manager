package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"ansible-manager/internal/assetkit"
	"ansible-manager/internal/inventory"
	"ansible-manager/internal/shared"
)

const (
	assetKitSource              = "ansible-manager"
	assetKitEnabledKey          = "assetkit_enabled"
	assetKitURLKey              = "assetkit_url"
	assetKitKeyKey              = "assetkit_api_key_enc"
	assetKitInventoriesKey      = "assetkit_inventory_ids"
	assetKitSSHUserKey          = "assetkit_ssh_user"
	assetKitSSHPortKey          = "assetkit_ssh_port"
	assetKitLastSyncKey         = "assetkit_last_sync_at"
	assetKitLastSuccessKey      = "assetkit_last_success_at"
	assetKitLastStatusKey       = "assetkit_last_status"
	assetKitLastMessageKey      = "assetkit_last_message"
	assetKitLastStatsKey        = "assetkit_last_stats"
	assetKitLastFactsAtKey      = "assetkit_last_facts_at"
	assetKitLastFactsMessageKey = "assetkit_last_facts_message"
)

type assetKitSettings struct {
	Enabled      bool
	URL          string
	APIKey       string
	InventoryIDs []string
	SSHUser      string
	SSHPort      int
	LastSyncAt   string
	LastSuccess  string
	LastStatus   string
	LastMessage  string
	LastStats    map[string]any
	LastFactsAt  string
	LastFactsMsg string
}

type assetKitView struct {
	Enabled          bool           `json:"enabled"`
	URL              string         `json:"url"`
	APIKeyConfigured bool           `json:"api_key_configured"`
	InventoryIDs     []string       `json:"inventory_ids"`
	SSHUser          string         `json:"ssh_user"`
	SSHPort          int            `json:"ssh_port"`
	LastSyncAt       string         `json:"last_sync_at"`
	LastSuccessAt    string         `json:"last_success_at"`
	LastStatus       string         `json:"last_status"`
	LastMessage      string         `json:"last_message"`
	LastStats        map[string]any `json:"last_stats,omitempty"`
	LastFactsAt      string         `json:"last_facts_at"`
	LastFactsMessage string         `json:"last_facts_message"`
}

type assetKitConfigRequest struct {
	Enabled      bool     `json:"enabled"`
	URL          string   `json:"url"`
	APIKey       string   `json:"api_key"`
	InventoryIDs []string `json:"inventory_ids"`
	SSHUser      string   `json:"ssh_user"`
	SSHPort      int      `json:"ssh_port"`
}

type assetKitSyncStats struct {
	Assets      int      `json:"assets"`
	Inventories int      `json:"inventories"`
	Added       int      `json:"added"`
	Updated     int      `json:"updated"`
	Removed     int      `json:"removed"`
	Skipped     int      `json:"skipped"`
	DurationMS  int64    `json:"duration_ms"`
	Details     []string `json:"details,omitempty"`
}

func (s *Server) loadAssetKitSettings(ctx context.Context) (assetKitSettings, error) {
	var out assetKitSettings
	out.URL = "http://127.0.0.1:8081"
	out.SSHUser = "root"
	out.SSHPort = 22
	if value, _ := s.DB.GetSetting(ctx, assetKitURLKey, out.URL); strings.TrimSpace(value) != "" {
		out.URL = strings.TrimSpace(value)
	}
	if value, _ := s.DB.GetSetting(ctx, assetKitSSHUserKey, out.SSHUser); strings.TrimSpace(value) != "" {
		out.SSHUser = strings.TrimSpace(value)
	}
	if value, _ := s.DB.GetSetting(ctx, assetKitSSHPortKey, "22"); value != "" {
		if n, err := strconv.Atoi(value); err == nil && n > 0 && n < 65536 {
			out.SSHPort = n
		}
	}
	if value, _ := s.DB.GetSetting(ctx, assetKitEnabledKey, "false"); value == "true" {
		out.Enabled = true
	}
	if enc, _ := s.DB.GetSetting(ctx, assetKitKeyKey, ""); enc != "" {
		raw, err := s.Vault.Decrypt(enc)
		if err != nil {
			return out, errors.New("stored AssetKit API key cannot be decrypted")
		}
		out.APIKey = string(raw)
	}
	if raw, _ := s.DB.GetSetting(ctx, assetKitInventoriesKey, ""); raw != "" {
		_ = json.Unmarshal([]byte(raw), &out.InventoryIDs)
	}
	if out.InventoryIDs == nil {
		out.InventoryIDs = []string{}
	}
	out.LastSyncAt, _ = s.DB.GetSetting(ctx, assetKitLastSyncKey, "")
	out.LastSuccess, _ = s.DB.GetSetting(ctx, assetKitLastSuccessKey, "")
	out.LastStatus, _ = s.DB.GetSetting(ctx, assetKitLastStatusKey, "")
	out.LastMessage, _ = s.DB.GetSetting(ctx, assetKitLastMessageKey, "")
	out.LastStats = map[string]any{}
	if raw, _ := s.DB.GetSetting(ctx, assetKitLastStatsKey, ""); raw != "" {
		_ = json.Unmarshal([]byte(raw), &out.LastStats)
	}
	out.LastFactsAt, _ = s.DB.GetSetting(ctx, assetKitLastFactsAtKey, "")
	out.LastFactsMsg, _ = s.DB.GetSetting(ctx, assetKitLastFactsMessageKey, "")
	return out, nil
}

func (s *Server) assetKitView(ctx context.Context) (assetKitView, error) {
	cfg, err := s.loadAssetKitSettings(ctx)
	if err != nil {
		return assetKitView{}, err
	}
	return assetKitView{
		Enabled: cfg.Enabled, URL: cfg.URL, APIKeyConfigured: cfg.APIKey != "",
		InventoryIDs: cfg.InventoryIDs, SSHUser: cfg.SSHUser, SSHPort: cfg.SSHPort,
		LastSyncAt: cfg.LastSyncAt, LastSuccessAt: cfg.LastSuccess, LastStatus: cfg.LastStatus,
		LastMessage: cfg.LastMessage, LastStats: cfg.LastStats, LastFactsAt: cfg.LastFactsAt,
		LastFactsMessage: cfg.LastFactsMsg,
	}, nil
}

func (s *Server) handleGetAssetKit(w http.ResponseWriter, r *http.Request) {
	view, err := s.assetKitView(r.Context())
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handlePutAssetKit(w http.ResponseWriter, r *http.Request) {
	var req assetKitConfigRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	req.SSHUser = strings.TrimSpace(req.SSHUser)
	if req.SSHUser == "" {
		req.SSHUser = "root"
	}
	if req.SSHPort == 0 {
		req.SSHPort = 22
	}
	if _, err := assetkit.New(req.URL, ""); err != nil {
		badRequest(w, err.Error())
		return
	}
	if req.SSHPort < 1 || req.SSHPort > 65535 {
		badRequest(w, "SSH port must be between 1 and 65535")
		return
	}
	seen := map[string]bool{}
	ids := make([]string, 0, len(req.InventoryIDs))
	for _, id := range req.InventoryIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		var n int
		if err := s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM inventories WHERE id=?`, id).Scan(&n); err != nil {
			internalError(w, s.Log, err)
			return
		}
		if n == 0 {
			badRequest(w, "selected inventory no longer exists")
			return
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if req.Enabled && len(ids) == 0 {
		badRequest(w, "select at least one inventory when AssetKit sync is enabled")
		return
	}
	hasKey := false
	if req.APIKey != "" {
		enc, err := s.Vault.Encrypt([]byte(req.APIKey))
		if err != nil {
			internalError(w, s.Log, err)
			return
		}
		if err := s.DB.SetSetting(r.Context(), assetKitKeyKey, enc); err != nil {
			internalError(w, s.Log, err)
			return
		}
		hasKey = true
	} else {
		value, _ := s.DB.GetSetting(r.Context(), assetKitKeyKey, "")
		hasKey = value != ""
	}
	if req.Enabled && !hasKey {
		badRequest(w, "an AssetKit API key is required before enabling the integration")
		return
	}
	rawIDs, _ := json.Marshal(ids)
	updates := map[string]string{
		assetKitEnabledKey:     map[bool]string{true: "true", false: "false"}[req.Enabled],
		assetKitURLKey:         req.URL,
		assetKitInventoriesKey: string(rawIDs),
		assetKitSSHUserKey:     req.SSHUser,
		assetKitSSHPortKey:     strconv.Itoa(req.SSHPort),
	}
	for key, value := range updates {
		if err := s.DB.SetSetting(r.Context(), key, value); err != nil {
			internalError(w, s.Log, err)
			return
		}
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "assetkit.settings.update", "settings", "", "AssetKit integration settings updated")
	view, err := s.assetKitView(r.Context())
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleTestAssetKit(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.loadAssetKitSettings(r.Context())
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	if cfg.APIKey == "" {
		badRequest(w, "no AssetKit API key configured")
		return
	}
	client, err := assetkit.New(cfg.URL, cfg.APIKey)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	info, err := client.Ping(ctx)
	if err != nil {
		writeError(w, http.StatusBadGateway, "assetkit_unreachable", err.Error(), nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "info": info})
}

func (s *Server) handleSyncAssetKit(w http.ResponseWriter, r *http.Request) {
	stats, err := s.runAssetKitSync(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "assetkit_sync_failed", err.Error(), stats)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "stats": stats})
}

func (s *Server) runAssetKitSync(ctx context.Context) (assetKitSyncStats, error) {
	start := time.Now()
	stats := assetKitSyncStats{}
	s.assetKitMu.Lock()
	defer s.assetKitMu.Unlock()
	cfg, err := s.loadAssetKitSettings(ctx)
	if err != nil {
		s.recordAssetKitSync(ctx, "error", err.Error(), stats)
		return stats, err
	}
	if !cfg.Enabled {
		return stats, errors.New("AssetKit integration is disabled")
	}
	if cfg.APIKey == "" {
		return stats, errors.New("AssetKit API key is missing")
	}
	if len(cfg.InventoryIDs) == 0 {
		return stats, errors.New("no inventories selected for AssetKit sync")
	}
	stats, err = s.performAssetKitSync(ctx, cfg)
	stats.DurationMS = time.Since(start).Milliseconds()
	if err != nil {
		s.recordAssetKitSync(ctx, "error", err.Error(), stats)
		return stats, err
	}
	s.recordAssetKitSync(ctx, "success", fmt.Sprintf("%d assets, %d added, %d updated, %d removed", stats.Assets, stats.Added, stats.Updated, stats.Removed), stats)
	return stats, nil
}

func (s *Server) recordAssetKitSync(ctx context.Context, status, message string, stats assetKitSyncStats) {
	now := shared.Now()
	_ = s.DB.SetSetting(ctx, assetKitLastSyncKey, now)
	_ = s.DB.SetSetting(ctx, assetKitLastStatusKey, status)
	_ = s.DB.SetSetting(ctx, assetKitLastMessageKey, truncateText(message, 1000))
	if status == "success" {
		_ = s.DB.SetSetting(ctx, assetKitLastSuccessKey, now)
	}
	raw, _ := json.Marshal(stats)
	_ = s.DB.SetSetting(ctx, assetKitLastStatsKey, string(raw))
}

func (s *Server) assetKitLoop(ctx context.Context) {
	timer := time.NewTimer(45 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stop:
			return
		case <-timer.C:
			if cfg, err := s.loadAssetKitSettings(ctx); err == nil && cfg.Enabled && cfg.APIKey != "" && len(cfg.InventoryIDs) > 0 {
				if _, err := s.runAssetKitSync(ctx); err != nil {
					s.Log.Warn("AssetKit automatic sync failed", "error", err)
				}
			}
			timer.Reset(5 * time.Minute)
		}
	}
}

type assetKitSyncedAsset struct {
	Asset      assetkit.Asset
	ExternalID string
}

func (s *Server) performAssetKitSync(ctx context.Context, cfg assetKitSettings) (assetKitSyncStats, error) {
	stats := assetKitSyncStats{}
	client, err := assetkit.New(cfg.URL, cfg.APIKey)
	if err != nil {
		return stats, err
	}
	assets, err := client.ListAssets(ctx)
	if err != nil {
		return stats, err
	}
	enabled := make([]assetkit.Asset, 0, len(assets))
	for _, asset := range assets {
		if assetkit.Enabled(asset) {
			enabled = append(enabled, asset)
		}
	}
	stats.Assets = len(enabled)
	synced := make([]assetKitSyncedAsset, 0, len(enabled))
	fetchFailed := false
	for _, asset := range enabled {
		detail, err := client.GetAsset(ctx, asset.ID)
		if err != nil {
			fetchFailed = true
			stats.Skipped++
			stats.Details = append(stats.Details, fmt.Sprintf("Asset %s could not be read: %v", asset.Name, err))
			continue
		}
		externalID := ""
		for _, identifier := range detail.ExternalIdentifiers {
			if identifier.Source == assetKitSource && identifier.ExternalID != "" {
				externalID = identifier.ExternalID
				break
			}
		}
		if externalID == "" {
			externalID = detail.ID
			if err := client.AddIdentifier(ctx, detail.ID, assetKitSource, externalID); err != nil {
				fetchFailed = true
				stats.Skipped++
				stats.Details = append(stats.Details, fmt.Sprintf("Asset %s: could not add external identifier: %v", detail.Name, err))
				continue
			}
		}
		synced = append(synced, assetKitSyncedAsset{Asset: detail, ExternalID: externalID})
	}
	allowRemove := !fetchFailed
	for _, inventoryID := range cfg.InventoryIDs {
		changed, added, updated, removed, err := s.applyAssetKitInventory(ctx, cfg, inventoryID, synced, allowRemove)
		if err != nil {
			return stats, fmt.Errorf("inventory %s: %w", inventoryID, err)
		}
		stats.Inventories++
		stats.Added += added
		stats.Updated += updated
		stats.Removed += removed
		if changed {
			stats.Details = append(stats.Details, fmt.Sprintf("Inventory %s synchronized", inventoryID))
		}
	}
	return stats, nil
}

func (s *Server) applyAssetKitInventory(ctx context.Context, cfg assetKitSettings, inventoryID string, assets []assetKitSyncedAsset, allowRemove bool) (bool, int, int, int, error) {
	var content, name string
	var version int
	err := s.DB.DB.QueryRowContext(ctx, `SELECT name,content,version FROM inventories WHERE id=?`, inventoryID).Scan(&name, &content, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return false, 0, 0, 0, errors.New("inventory not found")
	}
	if err != nil {
		return false, 0, 0, 0, err
	}
	doc, err := inventory.ParseYAML([]byte(content))
	if err != nil {
		return false, 0, 0, 0, fmt.Errorf("parse inventory: %w", err)
	}
	if doc.All == nil {
		doc.All = &inventory.Group{Hosts: map[string]map[string]any{}, Vars: map[string]any{}, Children: map[string]*inventory.Group{}}
	}
	if doc.All.Hosts == nil {
		doc.All.Hosts = map[string]map[string]any{}
	}
	groups := assetKitGroups(doc.All)
	locations := map[string][]map[string]any{}
	managedIDs := map[string]string{}
	for _, group := range groups {
		for host, vars := range group.Hosts {
			if vars == nil {
				vars = map[string]any{}
				group.Hosts[host] = vars
			}
			locations[host] = append(locations[host], vars)
			if id, ok := vars["assetkit_asset_id"].(string); ok && id != "" {
				managedIDs[id] = host
			}
		}
	}
	used := map[string]bool{}
	added, updated, removed := 0, 0, 0
	for _, item := range assets {
		asset := item.Asset
		ip := assetkit.AssetIP(asset)
		desired := strings.TrimSpace(asset.Name)
		if desired == "" {
			desired = ip
		}
		if desired == "" {
			desired = asset.ID
		}
		if strings.ContainsAny(desired, " \t\r\n,") && ip != "" {
			desired = ip
		}
		host := managedIDs[asset.ID]
		if host == "" {
			host = desired
			if vars := locations[host]; len(vars) > 0 {
				if existingID, _ := vars[0]["assetkit_asset_id"].(string); existingID != "" && existingID != asset.ID {
					host = desired + "-" + shortAssetID(asset.ID)
				}
			}
		}
		for n := 2; n < 100; n++ {
			vars := locations[host]
			if len(vars) == 0 || managedIDs[asset.ID] == host {
				break
			}
			if existingID, _ := vars[0]["assetkit_asset_id"].(string); existingID == "" || existingID == asset.ID {
				break
			}
			host = fmt.Sprintf("%s-%d", desired, n)
		}
		varsList := locations[host]
		isNew := len(varsList) == 0
		if isNew {
			varsList = []map[string]any{{}}
			doc.All.Hosts[host] = varsList[0]
			locations[host] = varsList
			added++
		}
		hostChanged := false
		for _, vars := range varsList {
			before := cloneVars(vars)
			vars["assetkit_managed"] = true
			vars["assetkit_asset_id"] = asset.ID
			vars["assetkit_external_id"] = item.ExternalID
			vars["assetkit_status"] = asset.Status
			vars["assetkit_tags"] = asset.Tags
			vars["assetkit_asset_type"] = asset.AssetType
			if asset.LastInventoryAt != nil && *asset.LastInventoryAt != "" {
				vars["assetkit_last_inventory_at"] = *asset.LastInventoryAt
			}
			if ip != "" {
				vars["ansible_host"] = ip
			}
			if _, ok := vars["ansible_user"]; !ok || strings.TrimSpace(stringValue(vars["ansible_user"])) == "" {
				if cfg.SSHUser != "" {
					vars["ansible_user"] = cfg.SSHUser
				}
			}
			if _, ok := vars["ansible_port"]; !ok || stringValue(vars["ansible_port"]) == "" {
				if cfg.SSHPort > 0 {
					vars["ansible_port"] = cfg.SSHPort
				}
			}
			if !isNew && !reflect.DeepEqual(before, vars) {
				hostChanged = true
			}
		}
		used[asset.ID] = true
		if !isNew && hostChanged {
			updated++
		}
	}
	if allowRemove {
		for _, group := range groups {
			for host, vars := range group.Hosts {
				managed, _ := vars["assetkit_managed"].(bool)
				id, _ := vars["assetkit_asset_id"].(string)
				if managed && id != "" && !used[id] {
					delete(group.Hosts, host)
					removed++
				}
			}
		}
	}
	if added == 0 && updated == 0 && removed == 0 {
		return false, 0, 0, 0, nil
	}
	encoded, err := doc.MarshalYAML()
	if err != nil {
		return false, added, updated, removed, err
	}
	if bytes.Equal(encoded, []byte(content)) {
		return false, 0, 0, 0, nil
	}
	result, err := s.DB.DB.ExecContext(ctx, `UPDATE inventories SET content=?,version=version+1,updated_at=? WHERE id=? AND version=?`,
		string(encoded), shared.Now(), inventoryID, version)
	if err != nil {
		return false, added, updated, removed, err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return false, added, updated, removed, errors.New("inventory was changed concurrently; retry")
	}
	u := currentUserFromContext(ctx)
	if u != nil {
		_ = s.DB.Audit(ctx, u.ID, u.Username, "inventory.assetkit.sync", "inventory", inventoryID, fmt.Sprintf("name=%s added=%d updated=%d removed=%d", name, added, updated, removed))
	}
	return true, added, updated, removed, nil
}

func currentUserFromContext(ctx context.Context) *User {
	u, _ := ctx.Value(userKey).(*User)
	return u
}

func assetKitGroups(root *inventory.Group) []*inventory.Group {
	if root == nil {
		return nil
	}
	groups := []*inventory.Group{root}
	for _, child := range root.Children {
		groups = append(groups, assetKitGroups(child)...)
	}
	return groups
}

func cloneVars(vars map[string]any) map[string]any {
	out := make(map[string]any, len(vars))
	for key, value := range vars {
		out[key] = value
	}
	return out
}

func shortAssetID(id string) string {
	id = strings.ReplaceAll(id, "-", "")
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func truncateText(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit] + "…"
}

// AssetKitJobFinished is invoked asynchronously by the executor after a job
// reaches a final state. Fact export is best effort and never changes the job.
func (s *Server) AssetKitJobFinished(jobID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cfg, err := s.loadAssetKitSettings(ctx)
	if err != nil || !cfg.Enabled || cfg.APIKey == "" || len(cfg.InventoryIDs) == 0 {
		return
	}
	var inventoryID string
	if err := s.DB.DB.QueryRowContext(ctx, `SELECT COALESCE(inventory_id,'') FROM jobs WHERE id=?`, jobID).Scan(&inventoryID); err != nil || inventoryID == "" {
		return
	}
	selected := false
	for _, id := range cfg.InventoryIDs {
		if id == inventoryID {
			selected = true
			break
		}
	}
	if !selected {
		return
	}
	factsPath, err := s.Runtime.ResolveDataRel(filepath.Join("executions", jobID, "facts.json"))
	if err != nil {
		return
	}
	raw, err := os.ReadFile(factsPath)
	if err != nil {
		return
	}
	factsByHost := map[string]map[string]any{}
	if json.Unmarshal(raw, &factsByHost) != nil || len(factsByHost) == 0 {
		return
	}
	var content string
	if err := s.DB.DB.QueryRowContext(ctx, `SELECT content FROM inventories WHERE id=?`, inventoryID).Scan(&content); err != nil {
		return
	}
	doc, err := inventory.ParseYAML([]byte(content))
	if err != nil {
		return
	}
	hosts := map[string]map[string]any{}
	for _, group := range assetKitGroups(doc.All) {
		for host, vars := range group.Hosts {
			if existing := hosts[host]; existing != nil {
				continue
			}
			hosts[host] = vars
		}
	}
	client, err := assetkit.New(cfg.URL, cfg.APIKey)
	if err != nil {
		s.recordAssetKitFacts(ctx, "error", err.Error())
		return
	}
	pushed, failed := 0, 0
	var lastErr string
	for host, facts := range factsByHost {
		vars := hosts[host]
		if vars == nil {
			continue
		}
		externalID, _ := vars["assetkit_external_id"].(string)
		assetType, _ := vars["assetkit_asset_type"].(string)
		if externalID == "" || assetType == "" {
			continue
		}
		fields := assetKitFactFields(assetType, facts)
		if len(fields) == 0 {
			continue
		}
		if _, err := client.UpsertFields(ctx, assetKitSource, externalID, fields); err != nil {
			failed++
			lastErr = fmt.Sprintf("%s: %v", host, err)
			s.Log.Warn("AssetKit fact update failed", "job", jobID, "host", host, "error", err)
			continue
		}
		pushed++
	}
	status := "success"
	message := fmt.Sprintf("%d host(s) updated with facts", pushed)
	if failed > 0 {
		status = "partial"
		message = fmt.Sprintf("%d host(s) updated, %d failed: %s", pushed, failed, lastErr)
	}
	s.recordAssetKitFacts(ctx, status, message)
}

func (s *Server) recordAssetKitFacts(ctx context.Context, status, message string) {
	_ = s.DB.SetSetting(ctx, assetKitLastFactsAtKey, shared.Now())
	_ = s.DB.SetSetting(ctx, assetKitLastFactsMessageKey, truncateText(status+": "+message, 1000))
}

func assetKitFactFields(assetType string, facts map[string]any) map[string]any {
	fields := map[string]any{}
	addString := func(key, factKey string) {
		if value := factString(facts[factKey]); value != "" {
			fields[key] = value
		}
	}
	addInt := func(key, factKey string) {
		if value, ok := factInt(facts[factKey]); ok {
			fields[key] = value
		}
	}
	switch assetType {
	case "physical_server":
		addString("fqdn", "ansible_fqdn")
		addString("os", "ansible_distribution")
		addString("os_version", "ansible_distribution_version")
		addString("manufacturer", "ansible_system_vendor")
		addString("model", "ansible_product_name")
		addString("serial_number", "ansible_product_serial")
		addString("firmware", "ansible_bios_version")
		addInt("ram_mb", "ansible_memtotal_mb")
		addInt("cpu_cores", "ansible_processor_vcpus")
		if value := processorText(facts["ansible_processor"]); value != "" {
			fields["cpu"] = value
		}
	case "virtual_machine":
		addString("fqdn", "ansible_fqdn")
		addString("os", "ansible_distribution")
		addString("os_version", "ansible_distribution_version")
		addInt("ram_mb", "ansible_memtotal_mb")
		addInt("cpu_cores", "ansible_processor_vcpus")
	case "container":
		// Container assets do not expose CPU/RAM fields in the default
		// AssetKit template; only the network address and software inventory
		// are populated.
		if fqdn := factString(facts["ansible_fqdn"]); fqdn != "" {
			fields["fqdn"] = fqdn
		}
		if address := factDefaultIPv4(facts, "address"); address != "" {
			fields["ip_address"] = address
		}
		if software := softwareRows(facts); len(software) > 0 {
			fields["installed_software"] = software
		}
		return fields
	default:
		return nil
	}
	if software := softwareRows(facts); len(software) > 0 {
		fields["installed_software"] = software
	}
	if address := factDefaultIPv4(facts, "address"); address != "" {
		fields["ip_address"] = address
	}
	if mac := factDefaultIPv4(facts, "macaddress"); mac != "" {
		fields["mac_address"] = mac
	}
	return fields
}

func softwareRows(facts map[string]any) []map[string]any {
	raw, ok := facts["packages"].(map[string]any)
	if !ok {
		return nil
	}
	seen := map[string]bool{}
	rows := []map[string]any{}
	for fallbackName, value := range raw {
		packages, ok := value.([]any)
		if !ok {
			if single, ok := value.(map[string]any); ok {
				packages = []any{single}
			} else {
				continue
			}
		}
		for _, item := range packages {
			pkg, ok := item.(map[string]any)
			if !ok {
				continue
			}
			name := factString(pkg["name"])
			if name == "" {
				name = fallbackName
			}
			version := factString(pkg["version"])
			if name == "" || version == "" {
				continue
			}
			architecture := factString(pkg["arch"])
			if architecture == "" {
				architecture = factString(pkg["architecture"])
			}
			key := name + "\x00" + version + "\x00" + architecture
			if seen[key] {
				continue
			}
			seen[key] = true
			rows = append(rows, map[string]any{"name": name, "version": version, "architecture": architecture})
			if len(rows) >= 10000 {
				break
			}
		}
		if len(rows) >= 10000 {
			break
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		ni, nj := factString(rows[i]["name"]), factString(rows[j]["name"])
		if ni != nj {
			return ni < nj
		}
		vi, vj := factString(rows[i]["version"]), factString(rows[j]["version"])
		if vi != vj {
			return vi < vj
		}
		return factString(rows[i]["architecture"]) < factString(rows[j]["architecture"])
	})
	return rows
}

func factString(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	default:
		return ""
	}
}

func factInt(value any) (int, bool) {
	switch typed := value.(type) {
	case float64:
		return int(typed), true
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(typed))
		return n, err == nil
	default:
		return 0, false
	}
}

func factDefaultIPv4(facts map[string]any, key string) string {
	value, _ := facts["ansible_default_ipv4"].(map[string]any)
	if value == nil {
		return ""
	}
	return factString(value[key])
}

func processorText(value any) string {
	list, ok := value.([]any)
	if !ok {
		return factString(value)
	}
	seen := map[string]bool{}
	parts := []string{}
	for _, item := range list {
		text := factString(item)
		if text == "" {
			continue
		}
		if _, err := strconv.Atoi(strings.TrimSpace(text)); err == nil {
			continue
		}
		lower := strings.ToLower(text)
		if lower == "genuineintel" || lower == "authenticamd" {
			continue
		}
		if !seen[text] {
			seen[text] = true
			parts = append(parts, text)
		}
	}
	return truncateText(strings.Join(parts, ", "), 500)
}
