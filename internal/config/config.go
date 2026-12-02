// Package config loads and validates the YAML configuration of ansible-manager.
package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config is the complete persistent application configuration.
type Config struct {
	Listen    string `yaml:"listen" json:"listen"`
	DataDir   string `yaml:"data_dir" json:"data_dir"`
	BaseURL   string `yaml:"base_url" json:"base_url"`
	LogLevel  string `yaml:"log_level" json:"log_level"`
	LogFormat string `yaml:"log_format" json:"log_format"`
	Timezone  string `yaml:"timezone" json:"timezone"`
	// SourcePath is populated on load and never serialized.
	SourcePath string `yaml:"-" json:"-"`

	Session   SessionConfig   `yaml:"session" json:"session"`
	Execution ExecutionConfig `yaml:"execution" json:"execution"`
	Retention RetentionConfig `yaml:"retention" json:"retention"`
	Backup    BackupConfig    `yaml:"backup" json:"backup"`
	Security  SecurityConfig  `yaml:"security" json:"security"`
}

type SessionConfig struct {
	TTLHours      int  `yaml:"ttl_hours" json:"ttl_hours"`
	SecureCookies bool `yaml:"secure_cookies" json:"secure_cookies"`
}

type ExecutionConfig struct {
	MaxParallel            int  `yaml:"max_parallel" json:"max_parallel"`
	PerInventoryParallel   int  `yaml:"per_inventory_parallel" json:"per_inventory_parallel"`
	HostLocks              bool `yaml:"host_locks" json:"host_locks"`
	DefaultTimeoutSeconds  int  `yaml:"default_timeout_seconds" json:"default_timeout_seconds"`
	PollIntervalMillis     int  `yaml:"poll_interval_millis" json:"poll_interval_millis"`
	EventFlushMillis       int  `yaml:"event_flush_millis" json:"event_flush_millis"`
	CancelGraceSeconds     int  `yaml:"cancel_grace_seconds" json:"cancel_grace_seconds"`
	ScheduleMissedGraceMin int  `yaml:"schedule_missed_grace_minutes" json:"schedule_missed_grace_minutes"`
}

type RetentionConfig struct {
	ExecutionDays int `yaml:"execution_days" json:"execution_days"`
	AuditDays     int `yaml:"audit_days" json:"audit_days"`
}

type BackupConfig struct {
	Directory     string `yaml:"directory" json:"directory"`
	RetentionDays int    `yaml:"retention_days" json:"retention_days"`
	ScheduleCron  string `yaml:"schedule_cron" json:"schedule_cron"`
	Enabled       bool   `yaml:"enabled" json:"enabled"`
	Kind          string `yaml:"kind" json:"kind"`
}

type SecurityConfig struct {
	// TrustProxy enables X-Forwarded-Proto for cookie decisions. Only enable
	// this when the application is behind a trusted reverse proxy.
	TrustProxy bool `yaml:"trust_proxy" json:"trust_proxy"`
	// AllowedOrigins is optional. Same-origin is always enforced for
	// cookie-authenticated state-changing requests.
	AllowedOrigins     []string `yaml:"allowed_origins" json:"allowed_origins"`
	LoginMaxFailures   int      `yaml:"login_max_failures" json:"login_max_failures"`
	LoginWindowMinutes int      `yaml:"login_window_minutes" json:"login_window_minutes"`
	LoginLockMinutes   int      `yaml:"login_lock_minutes" json:"login_lock_minutes"`
}

// ConfigPath remembers where the active configuration came from.
type Loaded struct {
	*Config
	Path string
	// DataDirAbs is absolute and all runtime paths are derived from it.
	DataDirAbs string
}

const defaultConfig = `# ansible-manager configuration
listen: "0.0.0.0:8080"
# Relative paths are resolved relative to this file.
data_dir: "./data"
base_url: ""
log_level: "info"
log_format: "text"
timezone: "UTC"

session:
  ttl_hours: 24
  # Set to true when serving via HTTPS.
  secure_cookies: false

execution:
  max_parallel: 4
  per_inventory_parallel: 2
  host_locks: true
  default_timeout_seconds: 3600
  poll_interval_millis: 750
  event_flush_millis: 150
  cancel_grace_seconds: 10
  schedule_missed_grace_minutes: 60

retention:
  execution_days: 30
  audit_days: 180

backup:
  directory: "./data/backups"
  retention_days: 14
  schedule_cron: "0 2 * * *"
  enabled: false
  kind: "full"

security:
  trust_proxy: false
  allowed_origins: []
  login_max_failures: 5
  login_window_minutes: 15
  login_lock_minutes: 15
`

// Load reads (or creates) the config at path. Relative data dirs resolve
// relative to the config file. Environment variables AM_LISTEN and
// AM_DATA_DIR override the file for container/service setups.
func Load(path string) (*Loaded, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	created := false
	if _, err := os.Stat(absPath); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(absPath), 0o750); err != nil {
			return nil, err
		}
		if err := os.WriteFile(absPath, []byte(defaultConfig), 0o640); err != nil {
			return nil, fmt.Errorf("write default configuration: %w", err)
		}
		created = true
	} else if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return nil, err
	}
	cfg := &Config{}
	if err := yaml.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", absPath, err)
	}
	if v := os.Getenv("AM_LISTEN"); v != "" {
		cfg.Listen = v
	}
	if v := os.Getenv("AM_DATA_DIR"); v != "" {
		cfg.DataDir = v
	}
	if v := os.Getenv("AM_BASE_URL"); v != "" {
		cfg.BaseURL = v
	}
	if created {
		if b, err := yaml.Marshal(cfg); err == nil {
			_ = os.WriteFile(absPath, b, 0o640)
		}
	}
	if err := cfg.finalize(filepath.Dir(absPath)); err != nil {
		return nil, err
	}
	cfg.SourcePath = absPath
	return &Loaded{Config: cfg, Path: absPath, DataDirAbs: cfg.DataDir}, nil
}

func (c *Config) finalize(baseDir string) error {
	if strings.TrimSpace(c.Listen) == "" {
		c.Listen = "0.0.0.0:8080"
	}
	if _, _, err := net.SplitHostPort(c.Listen); err != nil && !strings.HasPrefix(c.Listen, "unix:") {
		return fmt.Errorf("listen must be host:port: %w", err)
	}
	c.DataDir = expandPath(c.DataDir)
	if !filepath.IsAbs(c.DataDir) {
		c.DataDir = filepath.Join(baseDir, c.DataDir)
	}
	c.DataDir = filepath.Clean(c.DataDir)
	if c.Session.TTLHours <= 0 {
		c.Session.TTLHours = 24
	}
	if c.Execution.MaxParallel <= 0 {
		c.Execution.MaxParallel = 4
	}
	if c.Execution.PerInventoryParallel <= 0 {
		c.Execution.PerInventoryParallel = c.Execution.MaxParallel
	}
	if c.Execution.DefaultTimeoutSeconds <= 0 {
		c.Execution.DefaultTimeoutSeconds = 3600
	}
	if c.Execution.PollIntervalMillis < 100 {
		c.Execution.PollIntervalMillis = 750
	}
	if c.Execution.EventFlushMillis < 50 {
		c.Execution.EventFlushMillis = 150
	}
	if c.Execution.CancelGraceSeconds < 1 {
		c.Execution.CancelGraceSeconds = 10
	}
	if c.Execution.ScheduleMissedGraceMin <= 0 {
		c.Execution.ScheduleMissedGraceMin = 60
	}
	if c.Retention.ExecutionDays <= 0 {
		c.Retention.ExecutionDays = 30
	}
	if c.Retention.AuditDays <= 0 {
		c.Retention.AuditDays = 180
	}
	if c.Backup.Directory == "" {
		c.Backup.Directory = filepath.Join(c.DataDir, "backups")
	} else {
		c.Backup.Directory = expandPath(c.Backup.Directory)
		if !filepath.IsAbs(c.Backup.Directory) {
			c.Backup.Directory = filepath.Join(baseDir, c.Backup.Directory)
		}
	}
	if c.Backup.RetentionDays <= 0 {
		c.Backup.RetentionDays = 14
	}
	if c.Backup.ScheduleCron == "" {
		c.Backup.ScheduleCron = "0 2 * * *"
	}
	if c.Backup.Kind != "config" {
		c.Backup.Kind = "full"
	}
	if c.LogLevel == "" {
		c.LogLevel = "info"
	}
	if c.LogFormat == "" {
		c.LogFormat = "text"
	}
	if c.Timezone == "" {
		c.Timezone = "UTC"
	}
	if _, err := time.LoadLocation(c.Timezone); err != nil {
		return fmt.Errorf("invalid timezone %q: %w", c.Timezone, err)
	}
	if c.Security.LoginMaxFailures <= 0 {
		c.Security.LoginMaxFailures = 5
	}
	if c.Security.LoginWindowMinutes <= 0 {
		c.Security.LoginWindowMinutes = 15
	}
	if c.Security.LoginLockMinutes <= 0 {
		c.Security.LoginLockMinutes = 15
	}
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	return nil
}

func expandPath(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return os.ExpandEnv(p)
}

// EnsureDirectories creates the complete data directory layout. It is safe to
// call repeatedly and applies restrictive permissions.
func (c *Config) EnsureDirectories() error {
	dirs := []string{
		c.DataDir,
		filepath.Join(c.DataDir, "py"),
		filepath.Join(c.DataDir, "environments"),
		filepath.Join(c.DataDir, "projects"),
		filepath.Join(c.DataDir, "inventories"),
		filepath.Join(c.DataDir, "executions"),
		filepath.Join(c.DataDir, "credentials"),
		filepath.Join(c.DataDir, "secrets"),
		filepath.Join(c.DataDir, "backups"),
		filepath.Join(c.DataDir, "tmp"),
		filepath.Join(c.DataDir, "logs"),
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
		_ = os.Chmod(dir, 0o750)
	}
	for _, dir := range []string{c.DataDir, filepath.Join(c.DataDir, "secrets"), filepath.Join(c.DataDir, "credentials")} {
		_ = os.Chmod(dir, 0o700)
	}
	return nil
}

// DefaultTimeout returns the configured default execution timeout.
func (c *Config) DefaultTimeout() time.Duration {
	return time.Duration(c.Execution.DefaultTimeoutSeconds) * time.Second
}

// Port returns the listen port for diagnostics.
func (c *Config) Port() int {
	_, p, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(p)
	return n
}
