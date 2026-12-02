package store

import (
	"context"
	"database/sql"
	"fmt"

	"ansible-manager/internal/shared"
)

type migration struct {
	version int
	name    string
	sql     string
}

var migrations = []migration{
	{
		version: 1,
		name:    "initial schema",
		sql: `
CREATE TABLE IF NOT EXISTS users (
    id TEXT PRIMARY KEY,
    username TEXT NOT NULL UNIQUE COLLATE NOCASE,
    password_hash TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('admin','operator','viewer')),
    active INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    csrf_token TEXT NOT NULL,
    created_at TEXT NOT NULL,
    last_seen_at TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    ip TEXT NOT NULL DEFAULT '',
    user_agent TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions(expires_at);

CREATE TABLE IF NOT EXISTS api_tokens (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    token_prefix TEXT NOT NULL,
    token_hash TEXT NOT NULL UNIQUE,
    created_at TEXT NOT NULL,
    last_used_at TEXT,
    expires_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_api_tokens_user ON api_tokens(user_id);

CREATE TABLE IF NOT EXISTS login_attempts (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    ip TEXT NOT NULL,
    username TEXT NOT NULL,
    ok INTEGER NOT NULL,
    ts TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_login_attempts_lookup ON login_attempts(ip, username, ts);

CREATE TABLE IF NOT EXISTS audit_log (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    ts TEXT NOT NULL,
    user_id TEXT,
    username TEXT NOT NULL DEFAULT '',
    action TEXT NOT NULL,
    object_type TEXT NOT NULL DEFAULT '',
    object_id TEXT NOT NULL DEFAULT '',
    details TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_audit_ts ON audit_log(ts DESC);
CREATE INDEX IF NOT EXISTS idx_audit_object ON audit_log(object_type, object_id);

CREATE TABLE IF NOT EXISTS settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS credential_types (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    fields_json TEXT NOT NULL DEFAULT '[]',
    builtin INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS credentials (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE COLLATE NOCASE,
    type TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    encrypted_data TEXT NOT NULL,
    created_by TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_credentials_type ON credentials(type);

CREATE TABLE IF NOT EXISTS inventories (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE COLLATE NOCASE,
    description TEXT NOT NULL DEFAULT '',
    format TEXT NOT NULL DEFAULT 'yaml',
    content TEXT NOT NULL,
    version INTEGER NOT NULL DEFAULT 1,
    created_by TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS inventory_credentials (
    id TEXT PRIMARY KEY,
    inventory_id TEXT NOT NULL REFERENCES inventories(id) ON DELETE CASCADE,
    target_type TEXT NOT NULL CHECK (target_type IN ('inventory','group','host')),
    target_name TEXT NOT NULL DEFAULT '',
    credential_id TEXT NOT NULL REFERENCES credentials(id) ON DELETE CASCADE,
    priority INTEGER NOT NULL DEFAULT 0,
    UNIQUE(inventory_id, target_type, target_name, credential_id)
);
CREATE INDEX IF NOT EXISTS idx_inventory_creds_inv ON inventory_credentials(inventory_id);

CREATE TABLE IF NOT EXISTS projects (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE COLLATE NOCASE,
    description TEXT NOT NULL DEFAULT '',
    source_type TEXT NOT NULL DEFAULT 'local' CHECK (source_type IN ('local','git')),
    git_url TEXT NOT NULL DEFAULT '',
    git_branch TEXT NOT NULL DEFAULT 'main',
    git_credential_id TEXT REFERENCES credentials(id) ON DELETE SET NULL,
    sync_cron TEXT NOT NULL DEFAULT '',
    sync_enabled INTEGER NOT NULL DEFAULT 0,
    last_sync_at TEXT,
    last_sync_error TEXT NOT NULL DEFAULT '',
    created_by TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS playbooks (
    id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    entrypoint TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    category TEXT NOT NULL DEFAULT 'General',
    default_inventory_id TEXT REFERENCES inventories(id) ON DELETE SET NULL,
    default_environment_id TEXT REFERENCES environments(id) ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE(project_id, entrypoint)
);
CREATE INDEX IF NOT EXISTS idx_playbooks_project ON playbooks(project_id);

CREATE TABLE IF NOT EXISTS python_versions (
    id TEXT PRIMARY KEY,
    series TEXT NOT NULL,
    version TEXT NOT NULL,
    path TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'installing',
    source_url TEXT NOT NULL DEFAULT '',
    sha256 TEXT NOT NULL DEFAULT '',
    size_bytes INTEGER NOT NULL DEFAULT 0,
    installed_at TEXT,
    last_checked_at TEXT,
    error TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_python_series_version ON python_versions(series, version);

CREATE TABLE IF NOT EXISTS environments (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE COLLATE NOCASE,
    description TEXT NOT NULL DEFAULT '',
    python_version_id TEXT NOT NULL REFERENCES python_versions(id),
    ansible_version TEXT NOT NULL,
    runner_version TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'creating',
    venv_path TEXT NOT NULL,
    packages_json TEXT NOT NULL DEFAULT '[]',
    galaxy_roles_json TEXT NOT NULL DEFAULT '[]',
    galaxy_collections_json TEXT NOT NULL DEFAULT '[]',
    build_error TEXT NOT NULL DEFAULT '',
    validated_at TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_environments_python ON environments(python_version_id);

CREATE TABLE IF NOT EXISTS job_templates (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE COLLATE NOCASE,
    description TEXT NOT NULL DEFAULT '',
    category TEXT NOT NULL DEFAULT 'General',
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE RESTRICT,
    playbook_id TEXT NOT NULL REFERENCES playbooks(id) ON DELETE RESTRICT,
    inventory_id TEXT REFERENCES inventories(id) ON DELETE SET NULL,
    environment_id TEXT REFERENCES environments(id) ON DELETE SET NULL,
    credential_ids_json TEXT NOT NULL DEFAULT '[]',
    params_json TEXT NOT NULL DEFAULT '[]',
    target_hosts TEXT NOT NULL DEFAULT 'all',
    target_groups_json TEXT NOT NULL DEFAULT '[]',
    allow_inventory_override INTEGER NOT NULL DEFAULT 0,
    allow_target_override INTEGER NOT NULL DEFAULT 0,
    allow_check_mode INTEGER NOT NULL DEFAULT 1,
    allow_diff_mode INTEGER NOT NULL DEFAULT 1,
    allow_verbosity INTEGER NOT NULL DEFAULT 1,
    allow_environment_override INTEGER NOT NULL DEFAULT 0,
    default_verbosity INTEGER NOT NULL DEFAULT 0,
    timeout_seconds INTEGER NOT NULL DEFAULT 3600,
    instructions TEXT NOT NULL DEFAULT '',
    created_by TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS template_permissions (
    id TEXT PRIMARY KEY,
    template_id TEXT NOT NULL REFERENCES job_templates(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    can_view INTEGER NOT NULL DEFAULT 1,
    can_run INTEGER NOT NULL DEFAULT 0,
    can_schedule INTEGER NOT NULL DEFAULT 0,
    can_cancel INTEGER NOT NULL DEFAULT 0,
    UNIQUE(template_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_template_perms_user ON template_permissions(user_id);

CREATE TABLE IF NOT EXISTS favorites (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    template_id TEXT NOT NULL REFERENCES job_templates(id) ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    PRIMARY KEY(user_id, template_id)
);

CREATE TABLE IF NOT EXISTS schedules (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    template_id TEXT NOT NULL REFERENCES job_templates(id) ON DELETE CASCADE,
    created_by TEXT REFERENCES users(id) ON DELETE SET NULL,
    enabled INTEGER NOT NULL DEFAULT 1,
    schedule_type TEXT NOT NULL DEFAULT 'cron',
    cron TEXT NOT NULL DEFAULT '',
    timezone TEXT NOT NULL DEFAULT 'UTC',
    run_at TEXT NOT NULL DEFAULT '',
    next_run_at TEXT NOT NULL DEFAULT '',
    last_run_at TEXT,
    last_status TEXT NOT NULL DEFAULT '',
    retry_enabled INTEGER NOT NULL DEFAULT 0,
    retry_max INTEGER NOT NULL DEFAULT 0,
    retry_wait_seconds INTEGER NOT NULL DEFAULT 0,
    retry_count INTEGER NOT NULL DEFAULT 0,
    failure_count INTEGER NOT NULL DEFAULT 0,
    params_json TEXT NOT NULL DEFAULT '{}',
    options_json TEXT NOT NULL DEFAULT '{}',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_schedules_next ON schedules(enabled, next_run_at);

CREATE TABLE IF NOT EXISTS jobs (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    kind TEXT NOT NULL DEFAULT 'direct',
    template_id TEXT REFERENCES job_templates(id) ON DELETE SET NULL,
    project_id TEXT REFERENCES projects(id) ON DELETE SET NULL,
    playbook_id TEXT REFERENCES playbooks(id) ON DELETE SET NULL,
    inventory_id TEXT REFERENCES inventories(id) ON DELETE SET NULL,
    environment_id TEXT REFERENCES environments(id) ON DELETE SET NULL,
    schedule_id TEXT REFERENCES schedules(id) ON DELETE SET NULL,
    created_by TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_by_name TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL CHECK (status IN ('queued','starting','running','successful','failed','canceled','timeout','interrupted')),
    priority INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    queued_at TEXT NOT NULL,
    starting_at TEXT,
    started_at TEXT,
    finished_at TEXT,
    timeout_seconds INTEGER NOT NULL DEFAULT 3600,
    exit_code INTEGER,
    project_commit TEXT NOT NULL DEFAULT '',
    playbook_entrypoint TEXT NOT NULL DEFAULT '',
    inventory_version INTEGER NOT NULL DEFAULT 0,
    target_pattern TEXT NOT NULL DEFAULT 'all',
    targets_json TEXT NOT NULL DEFAULT '[]',
    extra_vars_json TEXT NOT NULL DEFAULT '{}',
    options_json TEXT NOT NULL DEFAULT '{}',
    environment_snapshot_json TEXT NOT NULL DEFAULT '{}',
    inventory_snapshot_json TEXT NOT NULL DEFAULT '{}',
    credential_refs_json TEXT NOT NULL DEFAULT '[]',
    recap_json TEXT NOT NULL DEFAULT '{}',
    hosts_json TEXT NOT NULL DEFAULT '[]',
    raw_log_path TEXT NOT NULL DEFAULT '',
    last_event_seq INTEGER NOT NULL DEFAULT 0,
    runner_pid INTEGER,
    cancel_requested INTEGER NOT NULL DEFAULT 0,
    error TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_jobs_queue ON jobs(status, priority DESC, created_at);
CREATE INDEX IF NOT EXISTS idx_jobs_created ON jobs(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_jobs_template ON jobs(template_id);
CREATE INDEX IF NOT EXISTS idx_jobs_inventory ON jobs(inventory_id);

CREATE TABLE IF NOT EXISTS job_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    job_id TEXT NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
    seq INTEGER NOT NULL,
    ts TEXT NOT NULL,
    kind TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT '',
    play TEXT NOT NULL DEFAULT '',
    task TEXT NOT NULL DEFAULT '',
    host TEXT NOT NULL DEFAULT '',
    stdout TEXT NOT NULL DEFAULT '',
    event_json TEXT NOT NULL DEFAULT '{}',
    UNIQUE(job_id, seq)
);
CREATE INDEX IF NOT EXISTS idx_job_events_job_seq ON job_events(job_id, seq);

CREATE TABLE IF NOT EXISTS notifications (
    id TEXT PRIMARY KEY,
    user_id TEXT REFERENCES users(id) ON DELETE CASCADE,
    level TEXT NOT NULL DEFAULT 'info',
    title TEXT NOT NULL,
    body TEXT NOT NULL DEFAULT '',
    link TEXT NOT NULL DEFAULT '',
    read INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_notifications_user ON notifications(user_id, read, created_at DESC);

CREATE TABLE IF NOT EXISTS backups (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    path TEXT NOT NULL,
    size_bytes INTEGER NOT NULL DEFAULT 0,
    kind TEXT NOT NULL DEFAULT 'full',
    status TEXT NOT NULL DEFAULT 'creating',
    error TEXT NOT NULL DEFAULT '',
    created_by TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS schema_migrations (
    version INTEGER PRIMARY KEY,
    name TEXT NOT NULL,
    applied_at TEXT NOT NULL
);
`,
	},
	{
		version: 2,
		name:    "environment dependency snapshots",
		sql: `
CREATE TABLE IF NOT EXISTS environment_snapshots (
    id TEXT PRIMARY KEY,
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK (kind IN ('python','galaxy','ansible')),
    label TEXT NOT NULL DEFAULT '',
    path TEXT NOT NULL,
    freeze_json TEXT NOT NULL DEFAULT '[]',
    galaxy_roles_json TEXT NOT NULL DEFAULT '[]',
    galaxy_collections_json TEXT NOT NULL DEFAULT '[]',
    ansible_version TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_env_snapshots_env ON environment_snapshots(environment_id, created_at DESC);
`,
	},
	{
		version: 3,
		name:    "scheduler retry state",
		sql: `
ALTER TABLE schedules ADD COLUMN retry_pending_at TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_schedules_retry ON schedules(enabled, retry_pending_at);
`,
	},
	{
		version: 4,
		name:    "search and join indexes",
		sql: `
CREATE INDEX IF NOT EXISTS idx_templates_name ON job_templates(name COLLATE NOCASE);
CREATE INDEX IF NOT EXISTS idx_templates_category ON job_templates(category COLLATE NOCASE);
CREATE INDEX IF NOT EXISTS idx_templates_project ON job_templates(project_id);
CREATE INDEX IF NOT EXISTS idx_templates_playbook ON job_templates(playbook_id);
CREATE INDEX IF NOT EXISTS idx_projects_name ON projects(name COLLATE NOCASE);
CREATE INDEX IF NOT EXISTS idx_inventories_name ON inventories(name COLLATE NOCASE);
CREATE INDEX IF NOT EXISTS idx_credentials_name ON credentials(name COLLATE NOCASE);
CREATE INDEX IF NOT EXISTS idx_jobs_schedule ON jobs(schedule_id);
CREATE INDEX IF NOT EXISTS idx_jobs_created_by ON jobs(created_by, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_jobs_finished ON jobs(status, finished_at);
CREATE INDEX IF NOT EXISTS idx_audit_user ON audit_log(user_id, ts DESC);
CREATE INDEX IF NOT EXISTS idx_notifications_unread ON notifications(user_id, read, created_at DESC);
`,
	},
	{
		version: 5,
		name:    "runtime version snapshots",
		sql: `
ALTER TABLE environment_snapshots ADD COLUMN python_version_id TEXT NOT NULL DEFAULT '';
ALTER TABLE environment_snapshots ADD COLUMN runner_version TEXT NOT NULL DEFAULT '';
`,
	},
}

// Migrate applies all pending schema migrations.
func (s *Store) Migrate(ctx context.Context) ([]string, error) {
	if _, err := s.DB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`); err != nil {
		return nil, err
	}
	var applied []string
	for _, m := range migrations {
		var n int
		if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM schema_migrations WHERE version = ?`, m.version).Scan(&n); err != nil {
			return nil, err
		}
		if n > 0 {
			continue
		}
		err := s.Tx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, m.sql); err != nil {
				return fmt.Errorf("migration %d (%s): %w", m.version, m.name, err)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version,name,applied_at) VALUES(?,?,?)`,
				m.version, m.name, shared.Now()); err != nil {
				return err
			}
			return nil
		})
		if err != nil {
			return applied, err
		}
		applied = append(applied, fmt.Sprintf("%d: %s", m.version, m.name))
	}
	if err := s.seedCredentialTypes(ctx); err != nil {
		return applied, err
	}
	return applied, nil
}

type builtinCredentialType struct {
	ID, Name, Description, Fields string
}

var builtinCredentialTypes = []builtinCredentialType{
	{
		ID: "ssh_password", Name: "SSH username and password",
		Description: "Password based SSH authentication.",
		Fields:      `[{"key":"username","label":"Username","type":"text","required":true,"purpose":"connection"},{"key":"password","label":"Password","type":"password","required":true,"purpose":"secret"},{"key":"become_password","label":"Become password (optional)","type":"password","required":false,"purpose":"become"}]`,
	},
	{
		ID: "ssh_key", Name: "SSH private key",
		Description: "Private key based SSH authentication.",
		Fields:      `[{"key":"username","label":"Username","type":"text","required":true,"purpose":"connection"},{"key":"private_key","label":"Private key (PEM/OpenSSH)","type":"textarea","required":true,"purpose":"ssh_key"},{"key":"passphrase","label":"Key passphrase (optional)","type":"password","required":false,"purpose":"secret"},{"key":"become_password","label":"Become password (optional)","type":"password","required":false,"purpose":"become"}]`,
	},
	{
		ID: "become_password", Name: "Become password",
		Description: "Privilege escalation password.",
		Fields:      `[{"key":"password","label":"Become password","type":"password","required":true,"purpose":"become"}]`,
	},
	{
		ID: "vault_password", Name: "Ansible Vault password",
		Description: "Password used to decrypt Ansible Vault files.",
		Fields:      `[{"key":"password","label":"Vault password","type":"password","required":true,"purpose":"vault"}]`,
	},
	{
		ID: "winrm", Name: "Windows / WinRM",
		Description: "Username and password for Windows targets.",
		Fields:      `[{"key":"username","label":"Username","type":"text","required":true,"purpose":"connection"},{"key":"password","label":"Password","type":"password","required":true,"purpose":"secret"},{"key":"port","label":"Port (optional)","type":"number","required":false,"purpose":"extra_var"},{"key":"transport","label":"Transport (optional)","type":"text","required":false,"purpose":"extra_var"}]`,
	},
	{
		ID: "git", Name: "Git username and password",
		Description: "HTTPS Git authentication with username and password/token.",
		Fields:      `[{"key":"username","label":"Username","type":"text","required":true,"purpose":"git_user"},{"key":"password","label":"Password or access token","type":"password","required":true,"purpose":"git_password"}]`,
	},
	{
		ID: "git_token", Name: "Git access token",
		Description: "HTTPS Git access token, used as password with the x-access-token username.",
		Fields:      `[{"key":"token","label":"Access token","type":"password","required":true,"purpose":"git_password"}]`,
	},
	{
		ID: "api_token", Name: "API token",
		Description: "Generic bearer token for extra variables or environment.",
		Fields:      `[{"key":"token","label":"Token","type":"password","required":true,"purpose":"secret"}]`,
	},
}

func (s *Store) seedCredentialTypes(ctx context.Context) error {
	for _, t := range builtinCredentialTypes {
		_, err := s.DB.ExecContext(ctx, `INSERT INTO credential_types(id,name,description,fields_json,builtin,created_at)
			VALUES(?,?,?,?,1,?)
			ON CONFLICT(id) DO UPDATE SET name=excluded.name, description=excluded.description, fields_json=excluded.fields_json, builtin=1`,
			t.ID, t.Name, t.Description, t.Fields, shared.Now())
		if err != nil {
			return err
		}
	}
	return nil
}
