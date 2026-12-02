package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ansible-manager/internal/backup"
	"ansible-manager/internal/shared"
)

func (s *Server) backupPassphrase(ctx context.Context, provided, kind string) (string, string, error) {
	if kind == "" {
		kind, _ = s.DB.GetSetting(ctx, "backup_kind", s.Cfg.Backup.Kind)
	}
	if kind != "full" && kind != "config" {
		return "", "", errors.New("backup kind must be full or config")
	}
	if provided != "" {
		return provided, kind, nil
	}
	if env := os.Getenv("AM_BACKUP_PASSPHRASE"); env != "" {
		return env, kind, nil
	}
	enc, _ := s.DB.GetSetting(ctx, "backup_passphrase_enc", "")
	if enc == "" {
		return "", "", errors.New("a backup passphrase is required (or configure one in settings)")
	}
	raw, err := s.Vault.Decrypt(enc)
	if err != nil {
		return "", "", errors.New("stored backup passphrase cannot be decrypted with the current master key")
	}
	return string(raw), kind, nil
}

func (s *Server) beginBackup(ctx context.Context, kind, passphrase, actorID string) (map[string]any, error) {
	s.backupMu.Lock()
	if s.backupRunning {
		s.backupMu.Unlock()
		return nil, errors.New("a backup is already running")
	}
	s.backupRunning = true
	s.backupMu.Unlock()
	if kind != "full" && kind != "config" {
		s.backupMu.Lock()
		s.backupRunning = false
		s.backupMu.Unlock()
		return nil, errors.New("invalid backup kind")
	}
	dir := s.Cfg.Backup.Directory
	if err := os.MkdirAll(dir, 0o750); err != nil {
		s.backupMu.Lock()
		s.backupRunning = false
		s.backupMu.Unlock()
		return nil, err
	}
	id := shared.NewID()
	name := fmt.Sprintf("%s-%s-%s.ambackup", time.Now().UTC().Format("20060102-150405"), kind, id[:8])
	path := filepath.Join(dir, name)
	now := shared.Now()
	var createdBy any
	if actorID != "" {
		createdBy = actorID
	}
	_, err := s.DB.DB.ExecContext(ctx, `INSERT INTO backups(id,name,path,size_bytes,kind,status,created_by,created_at)
		VALUES(?,?,?,0,?,'running',?,?)`, id, name, name, kind, createdBy, now)
	if err != nil {
		s.backupMu.Lock()
		s.backupRunning = false
		s.backupMu.Unlock()
		return nil, err
	}
	task := s.Tasks.Start("backup.create", "Create "+kind+" backup")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		defer cancel()
		defer func() {
			s.backupMu.Lock()
			s.backupRunning = false
			s.backupMu.Unlock()
		}()
		size, err := backup.Create(ctx, backup.CreateOptions{DB: s.DB, Cfg: s.Cfg, Kind: kind, Passphrase: passphrase, OutputPath: path})
		if err != nil {
			_, _ = s.DB.DB.Exec(`UPDATE backups SET status='failed', error=? WHERE id=?`, err.Error(), id)
			s.Tasks.Finish(task.ID, map[string]any{"backup_id": id}, err)
			s.Log.Error("backup failed", "backup", id, "error", err)
			return
		}
		_, _ = s.DB.DB.Exec(`UPDATE backups SET status='completed', size_bytes=? WHERE id=?`, size, id)
		retention := s.Cfg.Backup.RetentionDays
		if v, _ := s.DB.GetSetting(ctx, "backup_retention_days", ""); v != "" {
			fmt.Sscanf(v, "%d", &retention)
		}
		if removed, err := backup.Cleanup(dir, retention); err == nil && len(removed) > 0 {
			for _, name := range removed {
				_, _ = s.DB.DB.Exec(`DELETE FROM backups WHERE name=?`, name)
			}
		}
		s.Tasks.Finish(task.ID, map[string]any{"backup_id": id, "size_bytes": size, "name": name}, nil)
		s.Log.Info("backup completed", "backup", id, "size", size)
	}()
	return map[string]any{"id": id, "name": name, "kind": kind, "status": "running", "created_at": now, "task": task}, nil
}

func (s *Server) handleListBackups(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.DB.QueryContext(r.Context(), `SELECT id,name,path,size_bytes,kind,status,error,created_at FROM backups ORDER BY created_at DESC LIMIT 200`)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, name, path, kind, status, errMsg, created string
		var size int64
		if err := rows.Scan(&id, &name, &path, &size, &kind, &status, &errMsg, &created); err != nil {
			internalError(w, s.Log, err)
			return
		}
		items = append(items, map[string]any{"id": id, "name": name, "size_bytes": size, "kind": kind,
			"status": status, "error": errMsg, "created_at": created})
	}
	passEnc, _ := s.DB.GetSetting(r.Context(), "backup_passphrase_enc", "")
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "passphrase_configured": passEnc != "",
		"retention_days": s.Cfg.Backup.RetentionDays})
}

func (s *Server) handleCreateBackup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind       string `json:"kind"`
		Passphrase string `json:"passphrase"`
	}
	if r.ContentLength != 0 {
		if !decodeJSON(w, r, &req) {
			return
		}
	}
	pass, kind, err := s.backupPassphrase(r.Context(), req.Passphrase, req.Kind)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	u := currentUser(r)
	state, err := s.beginBackup(r.Context(), kind, pass, u.ID)
	if err != nil {
		conflict(w, err.Error())
		return
	}
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "backup.create", "backup", state["id"].(string), "kind="+kind)
	writeJSON(w, http.StatusAccepted, state)
}

func (s *Server) handleDownloadBackup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var name, status string
	if err := s.DB.DB.QueryRowContext(r.Context(), `SELECT name,status FROM backups WHERE id=?`, id).Scan(&name, &status); err != nil {
		notFound(w, "backup not found")
		return
	}
	if status != "completed" {
		conflict(w, "backup is not complete")
		return
	}
	path := filepath.Join(s.Cfg.Backup.Directory, filepath.Base(name))
	f, err := os.Open(path)
	if err != nil {
		notFound(w, "backup file not found")
		return
	}
	defer f.Close()
	info, _ := f.Stat()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filepath.Base(name)))
	if info != nil {
		http.ServeContent(w, r, filepath.Base(name), info.ModTime(), f)
	}
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "backup.download", "backup", id, "")
}

func (s *Server) handleDeleteBackup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var name, status string
	err := s.DB.DB.QueryRowContext(r.Context(), `SELECT name,status FROM backups WHERE id=?`, id).Scan(&name, &status)
	if errors.Is(err, sql.ErrNoRows) {
		notFound(w, "backup not found")
		return
	}
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	if status == "running" {
		conflict(w, "backup is still running")
		return
	}
	_ = os.Remove(filepath.Join(s.Cfg.Backup.Directory, filepath.Base(name)))
	_, _ = s.DB.DB.ExecContext(r.Context(), `DELETE FROM backups WHERE id=?`, id)
	u := currentUser(r)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "backup.delete", "backup", id, name)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) runScheduledBackup(ctx context.Context) {
	pass, kind, err := s.backupPassphrase(ctx, "", "")
	if err != nil {
		s.Log.Error("scheduled backup has no passphrase", "error", err)
		s.systemNotify("backup.failed", "Scheduled backup failed", err.Error(), "/settings")
		return
	}
	if _, err := s.beginBackup(ctx, kind, pass, ""); err != nil {
		s.Log.Error("scheduled backup failed to start", "error", err)
		s.systemNotify("backup.failed", "Scheduled backup failed", err.Error(), "/settings")
	}
}

var _ = strings.TrimSpace
