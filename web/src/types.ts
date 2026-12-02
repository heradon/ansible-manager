export type Role = "admin" | "operator" | "viewer";

export interface User {
  id: string;
  username: string;
  role: Role;
  active: boolean;
  csrf_token?: string;
  created_at?: string;
  updated_at?: string;
}

export interface SetupStatus {
  needs_setup: boolean;
  version: string;
  app: string;
}

export interface TaskEvent {
  seq: number;
  timestamp: string;
  message: string;
  progress: number;
}

export interface Task {
  id: string;
  kind: string;
  title: string;
  status: "running" | "success" | "failed";
  step: string;
  progress: number;
  result?: Record<string, unknown>;
  error?: string;
  created_at: string;
  finished_at?: string;
  events?: TaskEvent[];
}

export interface PythonRelease {
  series: string;
  version: string;
  release_tag: string;
  url: string;
  sha256: string;
  size: number;
  arch: string;
  installed_id?: string;
  installed: boolean;
  update_available: boolean;
}

export interface PythonVersion {
  id: string;
  series: string;
  version: string;
  path: string;
  status: string;
  sha256: string;
  source_url: string;
  size_bytes: number;
  installed_at?: string;
  error?: string;
  environment_count: number;
}

export interface AnsibleRelease {
  version: string;
  requires_python: string;
  installed?: boolean;
}

export interface Package {
  name: string;
  version: string;
}

export interface GalaxyRole {
  name: string;
  version: string;
}

export interface GalaxyCollection {
  name: string;
  version: string;
}

export interface Environment {
  id: string;
  name: string;
  description: string;
  python_version_id: string;
  python_version: string;
  python_series: string;
  ansible_version: string;
  runner_version: string;
  status: string;
  venv_path: string;
  packages: Package[];
  galaxy_roles: GalaxyRole[];
  galaxy_collections: GalaxyCollection[];
  build_error?: string;
  validated_at?: string;
  created_at: string;
  updated_at: string;
}

export interface Snapshot {
  id: string;
  environment_id: string;
  kind: string;
  label: string;
  path: string;
  freeze: string[];
  galaxy_roles: GalaxyRole[];
  galaxy_collections: GalaxyCollection[];
  ansible_version: string;
  created_at: string;
}

export interface OutdatedPackage {
  name: string;
  version: string;
  latest_version: string;
}

export interface GalaxySearchResult {
  name: string;
  namespace: string;
  version?: string;
  description?: string;
  requires_ansible?: string;
  download_count?: number;
  type: string;
}

export interface Inventory {
  id: string;
  name: string;
  description: string;
  format: string;
  version: number;
  host_count: number;
  group_count: number;
  created_at: string;
  updated_at: string;
}

export interface InventoryGroupModel {
  hosts?: Record<string, Record<string, unknown>>;
  vars?: Record<string, unknown>;
  children?: Record<string, InventoryGroupModel>;
}

export interface InventoryModel {
  all: InventoryGroupModel;
}

export interface ParsedGroup {
  name: string;
  parent?: string;
  path: string;
  vars: Record<string, unknown>;
  hosts: string[];
  children: string[];
}

export interface ParsedHost {
  name: string;
  variables: Record<string, unknown>;
  groups: string[];
  in_all: boolean;
}

export interface ParsedInventory {
  all_vars: Record<string, unknown>;
  groups: Record<string, ParsedGroup>;
  hosts: Record<string, ParsedHost>;
  host_order: string[];
  warnings: string[];
}

export interface InventoryCredentialAssignment {
  target_type: "inventory" | "group" | "host";
  target_name: string;
  credential_id: string;
  priority?: number;
  credential_name?: string;
  credential_type?: string;
}

export interface CredentialField {
  key: string;
  label: string;
  type: "text" | "password" | "textarea" | "number" | "checkbox" | "select";
  required: boolean;
  help?: string;
  purpose?: string;
  env_var?: string;
  extra_var?: string;
  default?: string;
  options?: string[];
}

export interface CredentialType {
  id: string;
  name: string;
  description: string;
  fields: CredentialField[];
  builtin: boolean;
  created_at?: string;
  usage?: number;
}

export interface Credential {
  id: string;
  name: string;
  type: string;
  type_name: string;
  description: string;
  public_data: Record<string, unknown>;
  configured: Record<string, boolean>;
  created_at: string;
  updated_at: string;
  usage: number;
}

export interface Project {
  id: string;
  name: string;
  description: string;
  source_type: "local" | "git";
  git_url: string;
  git_branch: string;
  git_credential_id?: string;
  sync_cron: string;
  sync_enabled: boolean;
  last_sync_at?: string;
  last_sync_error?: string;
  created_at: string;
  updated_at: string;
  head?: string;
  dirty: boolean;
  playbook_count: number;
  template_count: number;
  has_requirements: boolean;
}

export interface ProjectFile {
  path: string;
  name: string;
  is_dir: boolean;
  size: number;
  mod_time: string;
}

export interface GitCommit {
  hash: string;
  short: string;
  author: string;
  email: string;
  when: string;
  message: string;
}

export interface Playbook {
  id: string;
  project_id: string;
  name: string;
  entrypoint: string;
  description: string;
  category: string;
  default_inventory_id?: string;
  default_environment_id?: string;
  created_at: string;
  updated_at: string;
}

export interface TemplateParam {
  key: string;
  label: string;
  type: "text" | "textarea" | "number" | "checkbox" | "select";
  required: boolean;
  operator_editable: boolean;
  default?: unknown;
  options?: string[];
  description?: string;
  extra_var?: string;
}

export interface JobTemplate {
  id: string;
  name: string;
  description: string;
  category: string;
  project_id: string;
  project_name: string;
  playbook_id: string;
  playbook_name: string;
  playbook_entrypoint: string;
  inventory_id?: string;
  inventory_name?: string;
  environment_id?: string;
  environment_name?: string;
  credential_ids: string[];
  params: TemplateParam[];
  target_hosts: string;
  target_groups: string[];
  allow_inventory_override: boolean;
  allow_target_override: boolean;
  allow_check_mode: boolean;
  allow_diff_mode: boolean;
  allow_verbosity: boolean;
  allow_environment_override: boolean;
  default_verbosity: number;
  timeout_seconds: number;
  instructions: string;
  created_by?: string;
  created_at: string;
  updated_at: string;
  favorite: boolean;
  can_run: boolean;
  can_schedule: boolean;
  can_cancel: boolean;
}

export interface TemplatePermission {
  user_id: string;
  username: string;
  can_view: boolean;
  can_run: boolean;
  can_schedule: boolean;
  can_cancel: boolean;
}

export type JobStatus =
  | "queued"
  | "starting"
  | "running"
  | "successful"
  | "failed"
  | "canceled"
  | "timeout"
  | "interrupted";

export interface Job {
  id: string;
  name: string;
  kind: string;
  template_id?: string;
  template_name?: string;
  schedule_id?: string;
  project_id?: string;
  project_name?: string;
  playbook_id?: string;
  playbook_name?: string;
  playbook_entrypoint: string;
  inventory_id?: string;
  inventory_name?: string;
  environment_id?: string;
  environment_name?: string;
  environment_snapshot: Record<string, unknown>;
  status: JobStatus;
  priority: number;
  created_at: string;
  queued_at: string;
  starting_at?: string;
  started_at?: string;
  finished_at?: string;
  duration_seconds: number;
  timeout_seconds: number;
  exit_code?: number;
  project_commit: string;
  inventory_version: number;
  target_pattern: string;
  targets: string[];
  extra_vars: Record<string, unknown>;
  options: Record<string, unknown>;
  recap: Record<string, unknown>;
  hosts: string[];
  error?: string;
  created_by?: string;
  created_by_name: string;
  last_event_seq: number;
  can_cancel: boolean;
}

export interface JobEvent {
  seq: number;
  timestamp: string;
  kind: string;
  status: string;
  play: string;
  task: string;
  host: string;
  stdout: string;
  event: Record<string, unknown>;
}

export interface JobEventsResponse {
  items: JobEvent[];
  after: number;
  last_seq: number;
  job_last_seq: number;
  has_more: boolean;
  status: JobStatus;
}

export interface Schedule {
  id: string;
  name: string;
  template_id: string;
  template_name: string;
  created_by: string;
  created_by_name: string;
  enabled: boolean;
  schedule_type: "once" | "cron";
  cron: string;
  timezone: string;
  run_at?: string;
  next_run_at?: string;
  last_run_at?: string;
  last_status?: string;
  retry_enabled: boolean;
  retry_max: number;
  retry_wait_seconds: number;
  retry_count: number;
  failure_count: number;
  retry_pending_at?: string;
  params: Record<string, unknown>;
  options: ScheduleOptions;
  created_at: string;
  updated_at: string;
}

export interface ScheduleOptions {
  check: boolean;
  diff: boolean;
  verbosity: number;
  priority?: number;
  inventory_id: string;
  environment_id: string;
  target_hosts: string;
  target_groups: string[];
}

export interface Notification {
  id: string;
  level: string;
  title: string;
  body: string;
  link: string;
  read: boolean;
  created_at: string;
}

export interface GalaxyUpdate {
  name: string;
  kind: string;
  installed: string;
  latest: string;
  requires_ansible?: string;
  compatible: boolean;
}

export interface Backup {
  id: string;
  name: string;
  size_bytes: number;
  kind: string;
  status: string;
  error?: string;
  created_at: string;
}

export interface DashboardData {
  counts: { running: number; queued: number; successful: number; failed: number };
  recent_jobs: Job[];
  upcoming: Schedule[];
  quick_launch: JobTemplate[];
  notifications: Notification[];
  status_counts: Record<string, number>;
  server_time: string;
}

export interface SettingsData {
  version: string;
  config: Record<string, unknown>;
  host_key_checking: boolean;
  galaxy_servers: { name: string; url: string }[];
  notifications: Record<string, unknown>;
  update_check_enabled: boolean;
  execution_retention_days: string;
  audit_retention_days: string;
  backup: Record<string, unknown>;
}

export interface Page<T> {
  items: T[];
  total?: number;
  page?: number;
  page_size?: number;
}
