# Ansible Manager

**Powerful underneath. Simple on the surface.**

A self-contained web application for managing Ansible projects, inventories, credentials, isolated runtimes and job execution. It is a deliberately small alternative to AWX and Semaphore: one Go binary, SQLite, an embedded React UI, no containers and no external services.

![Dashboard](screenshots/01-dashboard-light.png)

## What it does

- Manages portable **Python** interpreters from `python-build-standalone` without touching the system Python.
- Builds isolated **Ansible execution environments** (`venv`) with `ansible-core` and `ansible-runner`.
- Manages **static inventories** visually and as YAML/INI, including nested groups, host/group vars, imports, exports and SSH host-key acceptance from the inventory UI.
- Manages complete **Ansible projects** with an internal Git history, ZIP import, file editor and optional upstream Git sync.
- Encrypts **credentials** with AES-256-GCM and injects them into executions without exposing them through the API.
- Executes playbooks through **Ansible Runner** with structured events, live SSE output, persistent history, cancellation and timeouts.
- Provides a persistent **job queue** with priority, global/per-inventory concurrency and optional host locks.
- Schedules jobs with a graphical editor, timezones, missed-run protection and optional retries.
- Sends simple WebUI, SMTP and signed generic webhook notifications.
- Creates encrypted **config or full backups** and restores them from the CLI.
- Exposes a versioned **REST API**, API tokens, OpenAPI and an embedded Swagger UI.

## Requirements

Target platform: **Linux** (x86_64 or arm64) with glibc.

- Git (for project versioning and Git synchronization)
- OpenSSH client (for SSH targets)
- Optional: `sshpass` for password-based SSH authentication
- Optional: `ssh-agent`/`ssh-add` for passphrase-protected SSH keys
- Optional: `pywinrm` installed in an execution environment for Windows targets
- A reverse proxy such as nginx or Caddy if HTTPS is needed

No system Python, system Ansible, Node.js, Docker, PostgreSQL, Redis or Kubernetes is required at runtime.

## Build

Prerequisites for building only:

- Go 1.24+
- Node.js 20+ and pnpm 10+

```bash
cd web
pnpm install --frozen-lockfile
pnpm build

cd ..
CGO_ENABLED=0 go build -trimpath \
  -ldflags "-s -w -X ansible-manager/internal/version.Version=0.1.0" \
  -o ansible-manager ./cmd/ansible-manager
```

Or use the included Makefile:

```bash
make build          # current platform
make build-linux    # dist/ansible-manager-linux-amd64
make test
```

The React build is embedded into the Go binary via `//go:embed`; the resulting binary is the entire application.

## Docker

The repository contains a multi-stage `Dockerfile` and a `docker-compose.yml`. The runtime image is Debian-based, contains Git, OpenSSH, sshpass and curl, and runs as an unprivileged user (UID/GID 1000 by default).

### Build and start

```bash
docker compose up -d --build
```

Open http://localhost:8080 and complete the setup wizard.

The persistent data is stored in the named volume `ansible-manager-data`. The container health check uses `GET /api/v1/health`.

### Custom configuration

The image starts with `config.example.yaml` as `config.yaml`. For a custom configuration:

```bash
cp config.example.yaml config.yaml
# edit listen, timezone, execution limits, backup settings, ...
```

Uncomment the config bind mount in `docker-compose.yml`:

```yaml
volumes:
  - ansible-manager-data:/opt/ansible-manager/data
  - ./config.yaml:/opt/ansible-manager/config.yaml:ro
```

Then restart:

```bash
docker compose up -d
```

If you change `data_dir` in the custom config, also change the volume target in `docker-compose.yml` to the same path. If you change `listen`, adjust the published port and the health check accordingly.

### Bind-mounted data directory

If you replace the named volume with a host directory, prepare its ownership first:

```bash
mkdir -p data
sudo chown -R 1000:1000 data
```

and change the volume to:

```yaml
volumes:
  - ./data:/opt/ansible-manager/data
```

If you build with different `UID`/`GID` build arguments, use the same IDs for the data directory.

### Logs and updates

```bash
docker compose logs -f ansible-manager
docker compose build --pull
docker compose up -d
```

### Backup and restore in Docker

Backups can be created from the WebUI. For the CLI, stop the service first so the data lock is free:

```bash
docker compose stop
docker compose run --rm -it ansible-manager \
  --backup /opt/ansible-manager/data/backups/manual.ambackup \
  --backup-kind full
docker compose start ansible-manager
```

Restore:

```bash
docker compose stop
docker compose run --rm -it ansible-manager \
  --restore /opt/ansible-manager/data/backups/manual.ambackup
docker compose start ansible-manager
```

The `ansible-manager` image has no Docker socket and does not require privileged mode.

## Quick start

```bash
mkdir /opt/ansible-manager
cp ansible-manager config.example.yaml /opt/ansible-manager/
cd /opt/ansible-manager
mv config.example.yaml config.yaml
./ansible-manager
```

Open `http://<host>:8080` and complete the setup wizard:

1. Create the first administrator. There are no default accounts or passwords.
2. Install a portable Python interpreter.
3. Create the first execution environment with an `ansible-core` version.
4. Continue to the dashboard.

The application creates all directories below the configured data directory on first start.

### Directory layout

```text
ansible-manager/
├── ansible-manager
├── config.yaml
└── data/
    ├── py/python3.13/<patch>/...  # portable Python interpreters
    ├── environments/<id>/venv/... # isolated Ansible environments
    ├── projects/<id>/...          # Git-versioned projects
    ├── inventories/
    ├── executions/<job-id>/...    # stdout.log and events.jsonl
    ├── credentials/
    ├── secrets/master.key         # 0600, not in SQLite
    ├── backups/
    ├── logs/
    ├── tmp/
    └── database.sqlite
```

All persistent paths are relative to `data_dir`. **`secrets/master.key` belongs with the data directory.** Without it, stored credentials and encrypted settings cannot be decrypted.

## Configuration

See [`config.example.yaml`](config.example.yaml). The most important settings:

| Setting | Description |
|---|---|
| `listen` | HTTP listen address, e.g. `127.0.0.1:8080` |
| `data_dir` | Persistent data directory; relative to the config file |
| `base_url` | Optional displayed public URL |
| `log_level` / `log_format` | `text` or `json` structured logs |
| `session.secure_cookies` | Set to true when serving over HTTPS |
| `execution.max_parallel` | Global concurrent job limit |
| `execution.per_inventory_parallel` | Limit per inventory |
| `execution.host_locks` | Prevent overlapping target-host access |
| `retention.execution_days` | Job history/log retention |
| `backup.*` | Defaults for scheduled encrypted backups |

Environment overrides: `AM_LISTEN`, `AM_DATA_DIR`, `AM_BASE_URL`, `AM_BACKUP_PASSPHRASE`.

Runtime settings such as host-key verification, Galaxy servers, notification channels, retention overrides and backup passphrases are managed by an administrator under **Settings** and stored in SQLite.

The application itself does **not** provide TLS. Use a reverse proxy and set `session.secure_cookies: true`.

## CLI

```bash
./ansible-manager --config /etc/ansible-manager/config.yaml
./ansible-manager --version

# Encrypted backup while the service is stopped
./ansible-manager --config config.yaml \
  --backup /var/backups/ansible-manager.ambackup \
  --backup-kind full \
  --passphrase-file /root/backup-passphrase

# Restore while the service is stopped
./ansible-manager --config config.yaml \
  --restore /var/backups/ansible-manager.ambackup \
  --passphrase-file /root/backup-passphrase

# Reset an administrator. Prompts on a terminal; AM_ADMIN_PASSWORD can be
# supplied for automation.
./ansible-manager --config config.yaml --reset-admin admin
```

The data directory is protected by a PID lock. A second instance refuses to start. `--restore` refuses to run while the lock is held.

## Runtime model

Each execution environment is an isolated virtual environment:

```text
data/environments/<id>/venv
data/environments/<id>/galaxy/collections
data/environments/<id>/galaxy/roles
```

A job snapshots the project at a Git commit into a temporary directory, materializes credentials and inventory there, and runs Ansible Runner with the selected environment's Python. Raw logs and redacted structured events are persisted. Temporary credential files are deleted after the job.

Environment changes are blocked while queued/running jobs reference the environment. Running jobs hold a shared environment lock.

If the data directory is moved, console-script shebangs inside venvs can become invalid. Open the environment and choose **Rebuild**; the venv is recreated from its stored definition and package list. Galaxy content is preserved.

## Credentials and precedence

Supported built-in credential types: SSH username/password, SSH private key, become password, Ansible Vault password, WinRM, Git username/password, Git token, API token. Custom credential types can map fields to environment variables or extra variables.

Assignment precedence during execution:

```text
host credentials > group credentials (root toward leaf) > inventory credentials
                > job/template credentials
```

Connection variables are materialized per host into a temporary inventory. Vault/become passwords and custom environment variables are applied to the process. Known secret values are redacted from persisted events, console logs and API responses. Credentials are never returned by the API.

**Limitations:** password SSH requires `sshpass`; WinRM requires `pywinrm`; encrypted SSH keys use a temporary `ssh-agent`. SSH host keys are verified by default and use the service account's `known_hosts`. Ansible playbooks can deliberately leak secrets; absolute protection is impossible.

### SSH host keys

Administrators can initialize the service account's `known_hosts` directly from an inventory:

1. Open an inventory.
2. Click **SSH host keys** (all hosts) or the fingerprint icon next to a host.
3. Select the SSH hosts and choose **Accept selected keys**.

The server runs `ssh-keyscan`, shows the returned SHA-256 fingerprints, removes stale plain entries for the same `host:port`, and updates `~/.ssh/known_hosts` atomically with mode `0600`. Non-SSH hosts (`local`, WinRM, PSRP) are skipped. Users should compare the fingerprints with the target before trusting them. Hosts using a non-standard SSH port from `ansible_port`/`ansible_ssh_port` are handled.

## AssetKit integration

AssetKit remains the leading asset system and Ansible Manager remains an independent execution platform. The two applications only exchange data through their HTTP APIs; there is no shared database or SSO.

Configure it under **Settings → Asset management**:

- AssetKit URL (for example `http://127.0.0.1:8081`)
- A write-scoped AssetKit API key (`ak_...`)
- One or more Ansible inventories that should receive the assets
- Default SSH user and port for newly created hosts

The API key is encrypted with the application's AES-256-GCM vault. A manual **Sync now** button and a five-minute background synchronization are available.

AssetKit assets are imported when they have the boolean custom field `ansible_enabled` set to true. The integration adds the field to asset types and derives:

- host alias from the asset name (falling back to the IP address)
- `ansible_host` from AssetKit field `ip_address`
- `ansible_user` / `ansible_port` defaults for new hosts
- `assetkit_managed`, `assetkit_asset_id`, `assetkit_external_id`, `assetkit_status`, `assetkit_tags` and `assetkit_last_inventory_at` host variables

Manual hosts are never removed. A host is removed only when it was previously marked `assetkit_managed` and its asset is no longer enabled. If several inventories are selected, every enabled asset is synchronized into each selected inventory.

After a job in a selected inventory, Ansible Manager reads the runner fact cache and pushes the relevant facts back through AssetKit's upsert API. The asset gets `fqdn`, `ram_mb`, `cpu_cores`, `cpu`, `os`, `os_version`, `ip_address`, `mac_address`, `manufacturer`, `model`, `serial_number` and `firmware` where the AssetKit type supports those fields. When the playbook runs `package_facts`, the complete installed package list is written to AssetKit's `installed_software` table (`name`, `version`, `architecture`). AssetKit updates `last_inventory_at`/`inventory_source`. Facts require the playbook to gather facts (`gather_facts: true` or an explicit setup task); jobs in non-selected inventories are ignored.

Limitations: fact pushes are mapped for `physical_server` and `virtual_machine` (and IP only for `container`) asset types. The initial 15 hosts of the Debian inventory were seeded into AssetKit as `physical_server`; change the asset type in AssetKit if a host is actually a VM or container.

## Projects and Git

- Local projects get an internal Git repository. Every editor save/upload creates a commit.
- ZIP import rejects path traversal, symlinks and oversized archives.
- External Git repositories can be synchronized manually or by a five-field cron expression.
- Private HTTPS repositories use stored Git/Git-token credentials. SSH URLs use the service user's SSH configuration or an unencrypted key credential.
- Jobs use an immutable archive of a specific commit; later file edits or syncs cannot alter a running job.
- No branch/merge/rebase client is provided.

## Job execution

The persistent queue supports priorities, global and per-inventory concurrency, host locks, cancellation, timeouts and restart recovery. Jobs already running when the process stops are marked **Interrupted** and are never silently restarted. Queued jobs survive restarts.

Live output is available through SSE:

```text
GET /api/v1/jobs/{id}/events/stream?after=<seq>
```

The browser loads stored events first, then connects. SSE `id:` values are monotonic sequences, and reconnects use `Last-Event-ID`/`after`, so a refresh does not lose or duplicate events. Execution does not depend on an open browser connection.

No fake percentage progress is shown. Progress bars are only used for operations with a known total (downloads, tasks).

## API

- Base path: `/api/v1/`
- OpenAPI document: `/api/v1/openapi.json`
- Swagger UI: `/swagger/`
- Authentication: session cookie (with `X-CSRF-Token`) or `Authorization: Bearer am_...`
- API tokens are user-bound, revocable and inherit the user's role. Plaintext tokens are shown once.
- SSE endpoints support the same authentication. Browsers use the session cookie; external clients may use bearer authentication where their HTTP client supports custom headers.

Common examples:

```bash
# Log in and retain the session
curl -c cookies.txt -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"…"}' \
  http://localhost:8080/api/v1/auth/login

# Start a job template with an API token
curl -H "Authorization: Bearer am_…" \
  -H 'Content-Type: application/json' \
  -d '{"params":{"message":"hello"}}' \
  http://localhost:8080/api/v1/job-templates/<id>/run
```

## Backups

All backups are encrypted with **scrypt + AES-256-GCM** using a passphrase.

- **Config backup:** SQLite snapshot, master key, configuration, projects/Git history. Runtime environments are rebuilt from definitions.
- **Full backup:** additionally portable Python, venvs, Galaxy content, execution histories/logs/output.

SQLite is snapshotted with `VACUUM INTO`, not by copying an active database. Restore must happen with the service stopped. A full restore after changing the data path requires rebuilding environments.

Scheduled backups use the passphrase stored (encrypted) in settings or `AM_BACKUP_PASSPHRASE`; retention is configurable.

## systemd

Install the binary in `/opt/ansible-manager`, configuration in `/etc/ansible-manager/config.yaml`, and data in `/var/lib/ansible-manager`:

```bash
sudo useradd --system --home /var/lib/ansible-manager --shell /usr/sbin/nologin ansible-manager
sudo install -d -o ansible-manager -g ansible-manager -m 0700 /var/lib/ansible-manager
sudo install -d -m 0750 /etc/ansible-manager /opt/ansible-manager
sudo cp dist/ansible-manager-linux-amd64 /opt/ansible-manager/ansible-manager
sudo cp config.example.yaml /etc/ansible-manager/config.yaml
# edit data_dir: /var/lib/ansible-manager and listen
sudo cp packaging/ansible-manager.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now ansible-manager
```

See [`packaging/ansible-manager.service`](packaging/ansible-manager.service).

## Tests

Unit tests:

```bash
go test ./...
```

End-to-end scripts against a disposable instance are in [`scripts/`](scripts/README.md), including:

- setup, Python installation, environment creation
- inventory/project/template/operator execution
- live SSE output and browser reconnect
- persistent queue across restart
- cancellation, timeout and process-tree cleanup
- encrypted credentials and secret redaction
- Galaxy/Python dependency snapshots and rollback
- config/full backup creation and restore
- optional SMTP/webhook delivery

The tested acceptance environment was Debian 13 under WSL2 with a real portable Python 3.15.2 and ansible-core 2.22.1.

## Security notes

- Argon2id password hashes; server-side sessions and authorization.
- CSRF token and same-origin check for cookie-authenticated state changes.
- Login rate limiting.
- AES-256-GCM encryption of credential payloads; master key stored separately with mode `0600`.
- Path traversal, Zip Slip, symlink escape, command injection and SQL injection defenses.
- Structured process execution without a shell.
- Ansible output is treated as untrusted and escaped by React.
- Credential files live only in temporary directories and are removed after a job.
- `no_log` is respected by Ansible; known secrets are additionally redacted.
- Ansible playbooks execute arbitrary code on the controller by design. Editing playbooks and direct runs are administrative privileges. venvs are dependency isolation, not a security sandbox.

## Known limitations

- Python installation is Linux-only and depends on downloadable `python-build-standalone` artifacts. Downloads require a SHA-256 digest from the release.
- Galaxy update checks cover installed collections; role update checks are limited by legacy Galaxy metadata. Manual version selection covers both.
- Automatic update checks for Python packages use `pip list --outdated` and therefore require network access.
- SMTP notification delivery is implemented but not covered by an automated integration test.
- External Git synchronization supports HTTPS/SSH/git transports; no full Git client, branches/merges or push is provided.
- Full backup archives can be large (all interpreters and venvs).
- Restoring on a different absolute path requires a runtime rebuild because venv scripts embed absolute paths.
- The application has no self-update feature by design.

See [`IMPLEMENTATION_STATUS.md`](IMPLEMENTATION_STATUS.md) for the requirement-by-requirement status.
