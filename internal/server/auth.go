package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"ansible-manager/internal/auth"
	"ansible-manager/internal/executor"
	"ansible-manager/internal/shared"
	"ansible-manager/internal/version"
)

var usernameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{2,31}$`)

func passwordHashToken(token string) string { return auth.HashToken(token) }

var dummyHashOnce sync.Once
var dummyHash string

func dummyPasswordHash() string {
	dummyHashOnce.Do(func() {
		dummyHash, _ = auth.HashPassword("this-is-only-a-timing-placeholder")
	})
	return dummyHash
}

func (s *Server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	var n int
	if err := s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM users`).Scan(&n); err != nil {
		internalError(w, s.Log, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"needs_setup": n == 0,
		"version":     version.Version,
		"app":         "Ansible Manager",
	})
}

type setupRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	var count int
	if err := s.DB.DB.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM users`).Scan(&count); err != nil {
		internalError(w, s.Log, err)
		return
	}
	if count > 0 {
		conflict(w, "setup has already been completed")
		return
	}
	var req setupRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if !usernameRe.MatchString(req.Username) {
		badRequest(w, "username must be 3-32 characters (letters, digits, dot, underscore, dash)")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	id := shared.NewID()
	now := shared.Now()
	err = s.DB.Tx(r.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(r.Context(), `INSERT INTO users(id,username,password_hash,role,active,created_at,updated_at)
			VALUES(?,?,?,'admin',1,?,?)`, id, req.Username, hash, now, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `INSERT INTO settings(key,value,updated_at) VALUES('setup_completed','true',?)
			ON CONFLICT(key) DO UPDATE SET value='true',updated_at=excluded.updated_at`, now); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	token, csrf, err := s.createSession(r.Context(), id, r)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	s.setSessionCookie(w, token)
	_ = s.DB.Audit(r.Context(), id, req.Username, "setup.completed", "user", id, "")
	writeJSON(w, http.StatusCreated, map[string]any{
		"user":       User{ID: id, Username: req.Username, Role: "admin", Active: true},
		"csrf_token": csrf,
	})
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	var req loginRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	ip := clientIP(r, s.Cfg.Security.TrustProxy)
	if s.loginLocked(r.Context(), ip, req.Username) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "Too many failed login attempts. Try again later.", nil)
		return
	}
	var id, hash, role, username string
	var active bool
	err := s.DB.DB.QueryRowContext(r.Context(), `SELECT id,username,password_hash,role,active FROM users WHERE username=? COLLATE NOCASE`, req.Username).
		Scan(&id, &username, &hash, &role, &active)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			internalError(w, s.Log, err)
			return
		}
		// Timing mitigation.
		_, _ = auth.VerifyPassword(dummyPasswordHash(), req.Password)
		s.recordLoginAttempt(r.Context(), ip, req.Username, false)
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "Invalid username or password", nil)
		return
	}
	ok, err := auth.VerifyPassword(hash, req.Password)
	if err != nil || !ok {
		s.recordLoginAttempt(r.Context(), ip, req.Username, false)
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "Invalid username or password", nil)
		return
	}
	if !active {
		s.recordLoginAttempt(r.Context(), ip, req.Username, false)
		writeError(w, http.StatusForbidden, "account_disabled", "This account is disabled", nil)
		return
	}
	if auth.NeedsRehash(hash) {
		if newHash, err := auth.HashPassword(req.Password); err == nil {
			_, _ = s.DB.DB.ExecContext(r.Context(), `UPDATE users SET password_hash=?,updated_at=? WHERE id=?`, newHash, shared.Now(), id)
		}
	}
	s.recordLoginAttempt(r.Context(), ip, req.Username, true)
	token, csrf, err := s.createSession(r.Context(), id, r)
	if err != nil {
		internalError(w, s.Log, err)
		return
	}
	s.setSessionCookie(w, token)
	_ = s.DB.Audit(r.Context(), id, username, "auth.login", "user", id, "")
	writeJSON(w, http.StatusOK, map[string]any{
		"user":       User{ID: id, Username: username, Role: role, Active: active},
		"csrf_token": csrf,
	})
}

func (s *Server) loginLocked(ctx context.Context, ip, username string) bool {
	window := time.Now().Add(-time.Duration(s.Cfg.Security.LoginWindowMinutes) * time.Minute).UTC().Format(time.RFC3339Nano)
	var byIP, byUser int
	_ = s.DB.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM login_attempts WHERE ok=0 AND ip=? AND ts>?`, ip, window).Scan(&byIP)
	_ = s.DB.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM login_attempts WHERE ok=0 AND username=? COLLATE NOCASE AND ts>?`, username, window).Scan(&byUser)
	max := s.Cfg.Security.LoginMaxFailures
	if byIP < max && byUser < max {
		return false
	}
	var last sql.NullString
	_ = s.DB.DB.QueryRowContext(ctx, `SELECT MAX(ts) FROM login_attempts WHERE ok=0 AND (ip=? OR username=? COLLATE NOCASE)`, ip, username).Scan(&last)
	if last.Valid {
		if t, err := shared.ParseTime(last.String); err == nil {
			lockUntil := t.Add(time.Duration(s.Cfg.Security.LoginLockMinutes) * time.Minute)
			if time.Now().After(lockUntil) {
				return false
			}
		}
	}
	return true
}

func (s *Server) recordLoginAttempt(ctx context.Context, ip, username string, ok bool) {
	username = strings.TrimSpace(username)
	if len(username) > 100 {
		username = username[:100]
	}
	val := 0
	if ok {
		val = 1
	}
	_, _ = s.DB.DB.ExecContext(ctx, `INSERT INTO login_attempts(ip,username,ok,ts) VALUES(?,?,?,?)`, ip, username, val, shared.Now())
	if ok {
		_, _ = s.DB.DB.ExecContext(ctx, `DELETE FROM login_attempts WHERE ok=0 AND (ip=? OR username=? COLLATE NOCASE)`, ip, username)
	}
	// Bounded cleanup.
	_, _ = s.DB.DB.ExecContext(ctx, `DELETE FROM login_attempts WHERE ts < ?`, time.Now().Add(-24*time.Hour).UTC().Format(time.RFC3339Nano))
}

func (s *Server) createSession(ctx context.Context, userID string, r *http.Request) (string, string, error) {
	for i := 0; i < 3; i++ {
		token, hash, err := auth.NewSessionToken()
		if err != nil {
			return "", "", err
		}
		csrf, err := auth.NewCSRFToken()
		if err != nil {
			return "", "", err
		}
		now := time.Now().UTC()
		expires := now.Add(time.Duration(s.Cfg.Session.TTLHours) * time.Hour)
		_, err = s.DB.DB.ExecContext(ctx, `INSERT INTO sessions(id,user_id,csrf_token,created_at,last_seen_at,expires_at,ip,user_agent)
			VALUES(?,?,?,?,?,?,?,?)`, hash, userID, csrf, shared.FormatTime(now), shared.FormatTime(now),
			shared.FormatTime(expires), clientIP(r, s.Cfg.Security.TrustProxy), shared.Truncate(r.UserAgent(), 500))
		if err == nil {
			return token, csrf, nil
		}
		if !strings.Contains(err.Error(), "UNIQUE") {
			return "", "", err
		}
	}
	return "", "", errors.New("could not create unique session")
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	s.closeSession(r.Context(), r)
	s.clearSessionCookie(w)
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "auth.logout", "user", u.ID, "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"user":       u,
		"csrf_token": u.CSRF,
		"version":    version.Version,
	})
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var req changePasswordRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	var hash string
	if err := s.DB.DB.QueryRowContext(r.Context(), `SELECT password_hash FROM users WHERE id=?`, u.ID).Scan(&hash); err != nil {
		internalError(w, s.Log, err)
		return
	}
	ok, err := auth.VerifyPassword(hash, req.CurrentPassword)
	if err != nil || !ok {
		writeError(w, http.StatusBadRequest, "invalid_password", "Current password is incorrect", nil)
		return
	}
	newHash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	if _, err := s.DB.DB.ExecContext(r.Context(), `UPDATE users SET password_hash=?,updated_at=? WHERE id=?`, newHash, shared.Now(), u.ID); err != nil {
		internalError(w, s.Log, err)
		return
	}
	// Invalidate all other sessions for this user, keeping the current cookie
	// session usable.
	var keep string
	if c, err := r.Cookie(sessionCookie); err == nil {
		keep = auth.HashToken(c.Value)
	}
	if keep != "" {
		_, _ = s.DB.DB.ExecContext(r.Context(), `DELETE FROM sessions WHERE user_id=? AND id<>?`, u.ID, keep)
	} else {
		_, _ = s.DB.DB.ExecContext(r.Context(), `DELETE FROM sessions WHERE user_id=?`, u.ID)
	}
	_ = s.DB.Audit(r.Context(), u.ID, u.Username, "auth.password_changed", "user", u.ID, "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) jobNotify(ctx context.Context, event string, job executor.Job) {
	_ = ctx
	if s.Notifier != nil {
		go func() {
			nctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			s.Notifier.JobFinished(nctx, job)
		}()
	}
	if s.Scheduler != nil {
		go func() {
			nctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			s.Scheduler.OnJobFinished(nctx, job)
		}()
	}
	_ = event
}

func (s *Server) systemNotify(event, title, body, link string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if s.Notifier != nil {
		s.Notifier.System(ctx, event, title, body, link)
	}
}

var _ = fmt.Sprint
