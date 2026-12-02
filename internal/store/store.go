// Package store owns SQLite setup, migrations and a few cross-cutting data
// access helpers. Domain queries live with the HTTP/domain packages.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ansible-manager/internal/shared"

	_ "modernc.org/sqlite"
)

type Store struct {
	DB      *sql.DB
	path    string
	dataDir string
}

// Open initializes SQLite in WAL mode.
func Open(dataDir string) (*Store, error) {
	path := filepath.Join(dataDir, "database.sqlite")
	opts := url.Values{}
	opts.Add("_pragma", "journal_mode(WAL)")
	opts.Add("_pragma", "synchronous(NORMAL)")
	opts.Add("_pragma", "busy_timeout(10000)")
	opts.Add("_pragma", "foreign_keys(ON)")
	opts.Add("_pragma", "temp_store(MEMORY)")
	dsn := "file:" + filepath.ToSlash(path) + "?" + opts.Encode()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// A small pool is sufficient for this application. SQLite serializes
	// writes; WAL allows concurrent readers.
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(4)
	db.SetConnMaxLifetime(30 * time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("open database: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
		_ = err
	}
	s := &Store{DB: db, path: path, dataDir: dataDir}
	return s, nil
}

func (s *Store) Path() string { return s.path }

func (s *Store) Close() error { return s.DB.Close() }

// Tx executes fn in a transaction, rolling back on error or panic.
func (s *Store) Tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
	}()
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// VacuumInto creates a transactionally consistent database snapshot.
func (s *Store) VacuumInto(ctx context.Context, destination string) error {
	if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		return err
	}
	_ = os.Remove(destination)
	quoted := strings.ReplaceAll(destination, "'", "''")
	_, err := s.DB.ExecContext(ctx, "VACUUM INTO '"+quoted+"'")
	if err != nil {
		return fmt.Errorf("sqlite vacuum into: %w", err)
	}
	return nil
}

// Settings returns all settings as a string map.
func (s *Store) Settings(ctx context.Context) (map[string]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// GetSetting returns a setting value, or fallback if unset.
func (s *Store) GetSetting(ctx context.Context, key, fallback string) (string, error) {
	var v string
	err := s.DB.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return fallback, nil
	}
	return v, err
}

// SetSetting upserts a setting.
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO settings(key,value,updated_at) VALUES(?,?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
		key, value, shared.Now())
	return err
}

// Audit writes an audit entry. Failures are returned but callers may log them.
func (s *Store) Audit(ctx context.Context, userID, username, action, objectType, objectID, details string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO audit_log(ts,user_id,username,action,object_type,object_id,details)
		VALUES(?,?,?,?,?,?,?)`, shared.Now(), userID, username, action, objectType, objectID, details)
	return err
}

// Exists reports whether a row exists.
func (s *Store) Exists(ctx context.Context, table, id string) (bool, error) {
	allowed := map[string]bool{
		"users": true, "credentials": true, "inventories": true, "projects": true,
		"environments": true, "python_versions": true, "job_templates": true,
		"playbooks": true, "schedules": true, "jobs": true,
	}
	if !allowed[table] {
		return false, fmt.Errorf("unsupported table %q", table)
	}
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM `+table+` WHERE id = ?`, id).Scan(&n)
	return n > 0, err
}
