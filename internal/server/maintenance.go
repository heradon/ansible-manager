package server

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"ansible-manager/internal/cron"
	"ansible-manager/internal/runtime"
	"ansible-manager/internal/shared"
)

// StartBackground starts periodic retention, Git sync, backup and update
// checks. It stops with ctx.
func (s *Server) StartBackground(ctx context.Context) {
	go s.retentionLoop(ctx)
	go s.projectSyncLoop(ctx)
	go s.backupScheduleLoop(ctx)
	go s.updateCheckLoop(ctx)
	go s.assetKitLoop(ctx)
}

func (s *Server) retentionLoop(ctx context.Context) {
	s.runRetention(ctx)
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stop:
			return
		case <-ticker.C:
			s.runRetention(ctx)
		}
	}
}

func (s *Server) runRetention(ctx context.Context) {
	execDays := s.Cfg.Retention.ExecutionDays
	if v, _ := s.DB.GetSetting(ctx, "execution_retention_days", ""); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			execDays = n
		}
	}
	auditDays := s.Cfg.Retention.AuditDays
	if v, _ := s.DB.GetSetting(ctx, "audit_retention_days", ""); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			auditDays = n
		}
	}
	cutoff := time.Now().Add(-time.Duration(execDays) * 24 * time.Hour).UTC().Format(time.RFC3339Nano)
	rows, err := s.DB.DB.QueryContext(ctx, `SELECT id FROM jobs WHERE status NOT IN ('queued','starting','running') AND COALESCE(finished_at,created_at) < ?`, cutoff)
	if err != nil {
		s.Log.Error("retention query failed", "error", err)
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		dir, err := s.Runtime.ResolveDataRel(filepath.Join("executions", id))
		if err == nil {
			if err := os.RemoveAll(dir); err != nil {
				s.Log.Warn("could not remove execution directory", "job", id, "error", err)
				continue
			}
		}
		if _, err := s.DB.DB.ExecContext(ctx, `DELETE FROM jobs WHERE id=?`, id); err != nil {
			s.Log.Error("retention delete job failed", "job", id, "error", err)
		}
	}
	auditCutoff := time.Now().Add(-time.Duration(auditDays) * 24 * time.Hour).UTC().Format(time.RFC3339Nano)
	_, _ = s.DB.DB.ExecContext(ctx, `DELETE FROM audit_log WHERE ts < ?`, auditCutoff)
	_, _ = s.DB.DB.ExecContext(ctx, `DELETE FROM login_attempts WHERE ts < ?`, time.Now().Add(-7*24*time.Hour).UTC().Format(time.RFC3339Nano))
	s.Tasks.Prune(24 * time.Hour)
}

func (s *Server) projectSyncLoop(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stop:
			return
		case <-ticker.C:
			s.checkProjectSyncs(ctx)
		}
	}
}

func (s *Server) checkProjectSyncs(ctx context.Context) {
	rows, err := s.DB.DB.QueryContext(ctx, `SELECT id,sync_cron,COALESCE(last_sync_at,created_at) FROM projects
		WHERE source_type='git' AND sync_enabled=1 AND sync_cron<>''`)
	if err != nil {
		return
	}
	type item struct {
		id, cron, last string
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.cron, &it.last); err == nil {
			items = append(items, it)
		}
	}
	rows.Close()
	loc, err := time.LoadLocation(s.Cfg.Timezone)
	if err != nil {
		loc = time.UTC
	}
	for _, it := range items {
		last, err := shared.ParseTime(it.last)
		if err != nil {
			continue
		}
		next, err := cron.NextCron(it.cron, last, loc)
		if err != nil {
			continue
		}
		if time.Now().UTC().Before(next) {
			continue
		}
		if err := s.syncProject(ctx, it.id); err != nil {
			s.Log.Error("scheduled git sync failed", "project", it.id, "error", err)
			s.systemNotify("project.sync_failed", "Git synchronisation failed",
				fmt.Sprintf("Project %s could not be synchronized: %s", it.id, err.Error()), "/projects/"+it.id)
		}
	}
}

func (s *Server) backupScheduleLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stop:
			return
		case <-ticker.C:
			s.checkScheduledBackup(ctx)
		}
	}
}

func (s *Server) checkScheduledBackup(ctx context.Context) {
	defaultEnabled := "false"
	if s.Cfg.Backup.Enabled {
		defaultEnabled = "true"
	}
	enabled, _ := s.DB.GetSetting(ctx, "backup_auto_enabled", defaultEnabled)
	if enabled != "true" {
		return
	}
	expr, _ := s.DB.GetSetting(ctx, "backup_auto_cron", s.Cfg.Backup.ScheduleCron)
	loc, _ := time.LoadLocation(s.Cfg.Timezone)
	if loc == nil {
		loc = time.UTC
	}
	nextRaw, _ := s.DB.GetSetting(ctx, "backup_next_run_at", "")
	now := time.Now().UTC()
	if nextRaw == "" {
		next, err := cron.NextCron(expr, now, loc)
		if err != nil {
			s.Log.Error("invalid scheduled backup cron", "error", err)
			return
		}
		_ = s.DB.SetSetting(ctx, "backup_next_run_at", shared.FormatTime(next))
		return
	}
	next, err := shared.ParseTime(nextRaw)
	if err != nil || now.Before(next) {
		return
	}
	// Advance first so a failure cannot trigger a loop.
	following, err := cron.NextCron(expr, now, loc)
	if err == nil {
		_ = s.DB.SetSetting(ctx, "backup_next_run_at", shared.FormatTime(following))
	}
	go s.runScheduledBackup(context.Background())
}

func (s *Server) updateCheckLoop(ctx context.Context) {
	timer := time.NewTimer(2 * time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stop:
			return
		case <-timer.C:
			s.runUpdateCheck(ctx)
			timer.Reset(24 * time.Hour)
		}
	}
}

func (s *Server) runUpdateCheck(ctx context.Context) {
	enabled, _ := s.DB.GetSetting(ctx, "update_check_enabled", "true")
	if enabled == "false" {
		return
	}
	var findings []string
	availablePython, err := s.Runtime.AvailablePython(ctx, true)
	if err != nil {
		s.Log.Warn("automatic Python update check failed", "error", err)
	} else {
		installed, _ := s.Runtime.InstalledPython(ctx)
		for _, rel := range availablePython {
			for _, inst := range installed {
				if inst.Series == rel.Series && versionCompare(rel.Version, inst.Version) > 0 && rel.Version != inst.Version {
					findings = append(findings, fmt.Sprintf("Python %s → %s", inst.Version, rel.Version))
				}
			}
		}
	}
	envs, err := s.Runtime.Environments(ctx)
	if err == nil {
		availableAnsible, aerr := s.Runtime.AvailableAnsible(ctx)
		if aerr == nil {
			for _, env := range envs {
				for _, a := range availableAnsible {
					if versionCompare(a.Version, env.AnsibleVersion) > 0 && runtime.PythonSatisfies(env.PythonVersion, a.RequiresPython) {
						findings = append(findings, fmt.Sprintf("%s: ansible-core %s → %s", env.Name, env.AnsibleVersion, a.Version))
						break
					}
				}
			}
		}
		for _, env := range envs {
			if env.Status != "ready" {
				continue
			}
			if pkgs, err := s.Runtime.OutdatedPackages(ctx, env.ID); err == nil {
				for _, pkg := range pkgs {
					findings = append(findings, fmt.Sprintf("%s: %s %s → %s", env.Name, pkg.Name, pkg.Version, pkg.LatestVersion))
				}
			}
			if gx, err := s.Runtime.CheckGalaxyUpdates(ctx, env.ID); err == nil {
				for _, update := range gx {
					findings = append(findings, fmt.Sprintf("%s: %s %s → %s", env.Name, update.Name, update.Installed, update.Latest))
				}
			}
		}
	}
	// Deduplicate repeated notifications.
	hash := strings.Join(findings, "|")
	if len(findings) > 0 {
		last, _ := s.DB.GetSetting(ctx, "last_update_notice_hash", "")
		if last != hash {
			title := "Updates available for managed runtimes"
			body := strings.Join(findings, "\n")
			s.systemNotify("updates_available", title, body, "/environments")
			_ = s.DB.SetSetting(ctx, "last_update_notice_hash", hash)
			_ = s.DB.SetSetting(ctx, "last_update_check_at", shared.Now())
		}
	} else {
		_ = s.DB.SetSetting(ctx, "last_update_notice_hash", "")
	}
}

var _ = sql.ErrNoRows
var _ = nethttpStatus
var _ = os.Getenv

func nethttpStatus() int { return http.StatusOK }
