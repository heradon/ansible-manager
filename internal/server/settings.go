package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"ansible-manager/internal/cron"
	"ansible-manager/internal/notify"
	"ansible-manager/internal/runtime"
	"ansible-manager/internal/version"
)

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ncfg, err := s.NotifySvc.Load(ctx)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	galaxyRaw, _ := s.DB.GetSetting(ctx, "galaxy_servers", "")
	servers, _ := runtime.ParseGalaxyServers(galaxyRaw)
	hostKey, _ := s.DB.GetSetting(ctx, "host_key_checking", "true")
	updateChecks, _ := s.DB.GetSetting(ctx, "update_check_enabled", "true")
	execRetention, _ := s.DB.GetSetting(ctx, "execution_retention_days", "")
	auditRetention, _ := s.DB.GetSetting(ctx, "audit_retention_days", "")
	defaultAuto := "false"
	if s.Cfg.Backup.Enabled {
		defaultAuto = "true"
	}
	backupAuto, _ := s.DB.GetSetting(ctx, "backup_auto_enabled", defaultAuto)
	backupCron, _ := s.DB.GetSetting(ctx, "backup_auto_cron", s.Cfg.Backup.ScheduleCron)
	backupKind, _ := s.DB.GetSetting(ctx, "backup_kind", s.Cfg.Backup.Kind)
	backupRetention, _ := s.DB.GetSetting(ctx, "backup_retention_days", "")
	passEnc, _ := s.DB.GetSetting(ctx, "backup_passphrase_enc", "")
	writeJSON(w, http.StatusOK, map[string]any{
		"version": version.Version,
		"config": map[string]any{
			"listen": s.Cfg.Listen, "data_dir": s.Cfg.DataDir, "base_url": s.Cfg.BaseURL,
			"log_level": s.Cfg.LogLevel, "log_format": s.Cfg.LogFormat, "timezone": s.Cfg.Timezone,
			"secure_cookies": s.Cfg.Session.SecureCookies, "session_ttl_hours": s.Cfg.Session.TTLHours,
			"max_parallel": s.Cfg.Execution.MaxParallel, "per_inventory_parallel": s.Cfg.Execution.PerInventoryParallel,
			"host_locks": s.Cfg.Execution.HostLocks, "default_timeout_seconds": s.Cfg.Execution.DefaultTimeoutSeconds,
			"schedule_missed_grace_minutes": s.Cfg.Execution.ScheduleMissedGraceMin,
			"retention_execution_days":      s.Cfg.Retention.ExecutionDays, "retention_audit_days": s.Cfg.Retention.AuditDays,
			"backup_directory": s.Cfg.Backup.Directory, "backup_retention_days": s.Cfg.Backup.RetentionDays,
		},
		"host_key_checking":        hostKey != "false",
		"galaxy_servers":           servers,
		"notifications":            notify.Sanitized(ncfg),
		"update_check_enabled":     updateChecks != "false",
		"execution_retention_days": execRetention,
		"audit_retention_days":     auditRetention,
		"backup": map[string]any{
			"auto_enabled": backupAuto == "true", "cron": backupCron, "kind": backupKind,
			"retention_days": backupRetention, "passphrase_configured": passEnc != "",
		},
	})
}

type settingsPatch struct {
	HostKeyChecking        *bool                   `json:"host_key_checking"`
	GalaxyServers          *[]runtime.GalaxyServer `json:"galaxy_servers"`
	Notifications          *notify.Config          `json:"notifications"`
	ExecutionRetentionDays *int                    `json:"execution_retention_days"`
	AuditRetentionDays     *int                    `json:"audit_retention_days"`
	UpdateCheckEnabled     *bool                   `json:"update_check_enabled"`
	BackupPassphrase       *string                 `json:"backup_passphrase"`
	BackupAutoEnabled      *bool                   `json:"backup_auto_enabled"`
	BackupAutoCron         *string                 `json:"backup_auto_cron"`
	BackupKind             *string                 `json:"backup_kind"`
	BackupRetentionDays    *int                    `json:"backup_retention_days"`
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req settingsPatch
	if !decodeJSON(w, r, &req) {
		return
	}
	u := currentUser(r)
	ctx := r.Context()
	changed := []string{}
	if req.HostKeyChecking != nil {
		val := "true"
		if !*req.HostKeyChecking {
			val = "false"
		}
		if err := s.DB.SetSetting(ctx, "host_key_checking", val); err != nil {
			internalError(w, s.Log, err)
			return
		}
		changed = append(changed, "host_key_checking")
	}
	if req.GalaxyServers != nil {
		raw, _ := json.Marshal(*req.GalaxyServers)
		if _, err := runtime.ParseGalaxyServers(string(raw)); err != nil {
			badRequest(w, err.Error())
			return
		}
		if err := s.DB.SetSetting(ctx, "galaxy_servers", string(raw)); err != nil {
			internalError(w, s.Log, err)
			return
		}
		changed = append(changed, "galaxy_servers")
	}
	if req.Notifications != nil {
		existing, err := s.NotifySvc.Load(ctx)
		if err != nil {
			internalError(w, s.Log, err)
			return
		}
		cfg := *req.Notifications
		if cfg.Events == nil {
			cfg.Events = existing.Events
		}
		if cfg.SMTP.Password == "" {
			cfg.SMTP.PasswordEnc = existing.SMTP.PasswordEnc
		}
		if cfg.Webhook.Secret == "" {
			cfg.Webhook.SecretEnc = existing.Webhook.SecretEnc
		}
		if err := notify.Validate(cfg); err != nil {
			badRequest(w, err.Error())
			return
		}
		if err := s.NotifySvc.SaveConfig(ctx, cfg); err != nil {
			internalError(w, s.Log, err)
			return
		}
		changed = append(changed, "notifications")
	}
	if req.ExecutionRetentionDays != nil {
		if *req.ExecutionRetentionDays < 1 || *req.ExecutionRetentionDays > 3650 {
			badRequest(w, "execution retention must be between 1 and 3650 days")
			return
		}
		_ = s.DB.SetSetting(ctx, "execution_retention_days", strconv.Itoa(*req.ExecutionRetentionDays))
		changed = append(changed, "execution_retention_days")
	}
	if req.AuditRetentionDays != nil {
		if *req.AuditRetentionDays < 1 || *req.AuditRetentionDays > 3650 {
			badRequest(w, "audit retention must be between 1 and 3650 days")
			return
		}
		_ = s.DB.SetSetting(ctx, "audit_retention_days", strconv.Itoa(*req.AuditRetentionDays))
		changed = append(changed, "audit_retention_days")
	}
	if req.UpdateCheckEnabled != nil {
		val := "false"
		if *req.UpdateCheckEnabled {
			val = "true"
		}
		_ = s.DB.SetSetting(ctx, "update_check_enabled", val)
		changed = append(changed, "update_check_enabled")
	}
	if req.BackupPassphrase != nil {
		if *req.BackupPassphrase != "" {
			if len(*req.BackupPassphrase) < 10 {
				badRequest(w, "backup passphrase must be at least 10 characters")
				return
			}
			enc, err := s.Vault.Encrypt([]byte(*req.BackupPassphrase))
			if err != nil {
				internalError(w, s.Log, err)
				return
			}
			_ = s.DB.SetSetting(ctx, "backup_passphrase_enc", enc)
		} else {
			_, _ = s.DB.DB.ExecContext(ctx, `DELETE FROM settings WHERE key='backup_passphrase_enc'`)
		}
		changed = append(changed, "backup_passphrase")
	}
	if req.BackupAutoEnabled != nil {
		_ = s.DB.SetSetting(ctx, "backup_auto_enabled", map[bool]string{true: "true", false: "false"}[*req.BackupAutoEnabled])
		changed = append(changed, "backup_auto_enabled")
	}
	if req.BackupAutoCron != nil {
		if err := cron.Validate(*req.BackupAutoCron); err != nil {
			badRequest(w, "invalid backup cron: "+err.Error())
			return
		}
		_ = s.DB.SetSetting(ctx, "backup_auto_cron", strings.TrimSpace(*req.BackupAutoCron))
		changed = append(changed, "backup_auto_cron")
	}
	if req.BackupKind != nil {
		if *req.BackupKind != "full" && *req.BackupKind != "config" {
			badRequest(w, "backup_kind must be full or config")
			return
		}
		_ = s.DB.SetSetting(ctx, "backup_kind", *req.BackupKind)
		changed = append(changed, "backup_kind")
	}
	if req.BackupRetentionDays != nil {
		if *req.BackupRetentionDays < 1 || *req.BackupRetentionDays > 3650 {
			badRequest(w, "backup retention must be between 1 and 3650 days")
			return
		}
		_ = s.DB.SetSetting(ctx, "backup_retention_days", strconv.Itoa(*req.BackupRetentionDays))
		changed = append(changed, "backup_retention_days")
	}
	_ = s.DB.Audit(ctx, u.ID, u.Username, "settings.update", "settings", "", strings.Join(changed, ","))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "changed": changed})
}
