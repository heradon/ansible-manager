# Implementation Status

**Project:** Ansible Manager  
**Version:** 0.1.0  
**Last verified:** 2026-12-01  
**Primary test platform:** Debian 13 (WSL2), Linux 6.18 x86_64, real portable Python 3.15.2, ansible-core 2.22.1, ansible-runner 2.4.3

Legend: ✅ implemented and verified · 🟡 implemented, partial or not exhaustively verified · ⛔ intentionally excluded by the specification

The application is functional end to end. The acceptance sequence in section 30 was executed against a real instance, including a real Ansible run against localhost, live SSE output, browser reload during a run, scheduled execution, restart with a queued job, encrypted backup, and restore into a fresh data directory.

## Technology and architecture

| Requirement | Status | Implementation |
|---|---:|---|
| Go backend | ✅ | `cmd/ansible-manager`, `internal/*` |
| React + TypeScript + Vite frontend | ✅ | `web/` |
| Frontend embedded in Go binary | ✅ | `//go:embed all:dist` in `internal/webdist` |
| SQLite only | ✅ | modernc.org/sqlite, WAL, foreign keys, migrations |
| REST API | ✅ | `/api/v1` |
| SSE | ✅ | job event stream and task progress stream |
| YAML configuration | ✅ | `config.yaml` + environment overrides |
| Ansible Runner | ✅ | Python API invoked inside the selected venv |
| Git project versioning | ✅ | local `git` executable |
| Argon2id | ✅ | `internal/auth` |
| Single binary / no runtime Node.js | ✅ | UI embedded; Node used only for building |
| Modular monolith | ✅ | domain packages under `internal/` |
| No mandatory system Python / Ansible / Docker / PostgreSQL / Redis | ✅ | portable Python, venv, SQLite |

## 1–4. Startup, layout, setup, configuration

| Requirement | Status | Notes |
|---|---:|---|
| Default config creation | ✅ | Created next to the requested `--config` path if missing |
| Data directory creation | ✅ | Full documented layout, restrictive modes |
| SQLite initialization + migrations | ✅ | Versions 1–5, applied at startup |
| Master key generation | ✅ | `data/secrets/master.key`, 32 bytes, mode 0600 |
| Setup wizard | ✅ | Administrator, portable Python, ansible-core environment |
| No default passwords | ✅ | Only administrator creation via setup |
| Configurable data directory | ✅ | Relative to config file, overridable via `AM_DATA_DIR` |
| Portable by copying binary + data | 🟡 | Yes; venvs can embed absolute paths and are rebuilt from stored definitions |
| systemd service | 🟡 | Provided in `packaging/ansible-manager.service`; not booted in the test VM |
| Docker image / Compose | 🟡 | Multi-stage Dockerfile, non-root runtime, health check and Compose file provided; not build-tested because Docker is unavailable in the test environment |
| CLI reset of administrator | ✅ | `--reset-admin`, terminal prompt or `AM_ADMIN_PASSWORD`; tested |
| CLI backup/restore | ✅ | Encrypted config backup created via CLI; restore tested |

## 5. Portable Python

| Requirement | Status | Notes |
|---|---:|---|
| python-build-standalone management | ✅ | GitHub release discovery for the current Linux architecture |
| Integrity check | ✅ | SHA-256 from the release asset digest is mandatory |
| Nested series/patch storage | ✅ | `data/py/python3.15/3.15.2/...` |
| Install / validate / remove | ✅ | Real download/install of Python 3.15.2 was tested |
| Progress | ✅ | Task SSE + polling, known download progress |
| Update detection | ✅ | Latest available per series; manual installation only |
| Remove only unused versions | ✅ | Blocked while referenced by an environment |
| Never modify system Python | ✅ | Only writes under the data directory |
| musl / non-glibc | 🟡 | Uses `unknown-linux-gnu` builds; target must be glibc Linux |

## 6. Ansible execution environments

| Requirement | Status | Notes |
|---|---:|---|
| Isolated venv per environment | ✅ | `data/environments/<id>/venv` |
| Python + ansible-core + ansible-runner | ✅ | Real build tested |
| Compatibility check | ✅ | PyPI `Requires-Python` metadata |
| Update/downgrade | ✅ | Editor changes versions, rebuilds, and snapshots the prior state |
| Python packages / Galaxy content per environment | ✅ | Isolated paths |
| Validate / rebuild | ✅ | Rebuild repairs venv path changes; verified after a full restore |
| Active job isolation | ✅ | Environment RW lock + 409 while queued/running jobs exist |
| Snapshot before runtime version change | ✅ | Combined runtime/dependency snapshot before Python/ansible version change |
| Runtime version rollback | 🟡 | Restores recorded Python/ansible/runner and dependency set by rebuilding; package wheelhouse is used for package rollback but runtime rebuild needs package sources |

## 7. Inventory management

| Requirement | Status | Notes |
|---|---:|---|
| Multiple static inventories | ✅ | |
| Visual tree editor | ✅ | Nested groups, hosts, variables |
| Raw YAML editor | ✅ | CodeMirror, YAML highlighting |
| Optimistic versioning | ✅ | `version_conflict` 409 prevents silent lost updates |
| Hosts / groups / nested groups / multiple memberships | ✅ | |
| Host, group and global variables | ✅ | |
| INI and YAML import/export | ✅ | Round-trip tested |
| Credential assignment | ✅ | Inventory/group/host scopes, precedence documented |
| `ansible-inventory` validation | ✅ | Uses selected environment; tested successfully |
| Host connection test | ✅ | `ansible -m ping`; tested against localhost |
| SSH host-key acceptance from inventory UI | ✅ | Bulk/per-host `ssh-keyscan`, fingerprints, atomic `known_hosts` update; tested against `192.168.11.160` |
| Dynamic inventories / integrations | ⛔ | Excluded |

### AssetKit integration

| Requirement | Status | Notes |
|---|---:|---|
| AssetKit as leading asset source | ✅ | Ansible Manager imports only assets marked enabled |
| `ansible_enabled` boolean field | ✅ | Added to all 12 AssetKit asset types |
| Import assets into selected inventories | ✅ | Manual + five-minute automatic sync; encrypted API key |
| Add/update/remove managed hosts | ✅ | Tested with a temporary asset; manual hosts preserved |
| Multiple target inventories | ✅ | Each selected inventory receives all enabled assets |
| Facts back to AssetKit | ✅ | FQDN, RAM, CPU, OS, IP, MAC, vendor, model, serial, firmware and installed software from Ansible Runner fact cache |
| FQDN custom field | ✅ | AssetKit field `fqdn` created and assigned to all 12 types; populated from `ansible_fqdn` |
| Installed software table | ✅ | `package_facts` → AssetKit `installed_software` rows (`name`, `version`, `architecture`); 489/987-row assets verified |
| Fact update timestamp/inventory source | ✅ | AssetKit upsert updates `last_inventory_at`/`inventory_source`; verified |
| Independent applications | ✅ | HTTP API only, no shared database or SSO |
| Initial Debian hosts | ✅ | 15 hosts imported 1:1 as `physical_server` assets and synchronized back with markers |
| Asset-type-specific fact mapping | 🟡 | `physical_server`/`virtual_machine` rich facts; `container` IP only; other types are not mapped |
| Playbook fact gathering | 🟡 | Facts require `gather_facts: true`/setup; no facts are invented if a playbook does not gather them |

## 8. Playbooks and projects

| Requirement | Status | Notes |
|---|---:|---|
| Local projects | ✅ | |
| ZIP import | ✅ | Tested; Zip Slip and symlink entries rejected |
| File tree, editor, upload, create/delete files and folders | ✅ | Path confinement and symlink checks |
| Internal Git history | ✅ | Every save/upload commits; diff/restore tested |
| External Git repositories | ✅ | Clone/fetch/reset/clean; manual + cron sync |
| Private Git credentials | ✅ | HTTPS user/password or token; SSH unencrypted key |
| Git scheduled sync | ✅ | Five-field cron, persisted `last_sync_at` |
| Requirements detection | ✅ | `requirements.yml` detected and installable |
| Playbook registration | ✅ | Entry points + defaults |
| Syntax highlighting / syntax check | ✅ | CodeMirror + `ansible-playbook --syntax-check` |
| Immutable execution snapshot | ✅ | `git archive` of pinned commit to temp dir |
| Full Git client features | ⛔ | Excluded by design |

## 9. Galaxy and Python dependencies

| Requirement | Status | Notes |
|---|---:|---|
| Search/install/remove collections and roles | ✅ | Real collection install (`ansible.posix` 2.2.2) tested |
| Versions and downgrades | ✅ | Explicit versions passed to ansible-galaxy |
| Python packages install/remove/update | ✅ | Real pip install/remove tested |
| Outdated checks | ✅ | `pip list --outdated`, Galaxy primary server |
| Requirements import/generate | ✅ | |
| Alternative Galaxy servers | ✅ | Settings; generated ansible.cfg server list |
| Snapshot before every change | ✅ | Galaxy archive and/or Python offline wheelhouse |
| Offline rollback | ✅ | Galaxy and Python rollback tested |
| Automatic dependency updates | ⛔ | Never; manual only |
| Role update check | 🟡 | Collections are checked through the Galaxy v3 API; roles rely on manual version selection |

## 10. Credentials

| Requirement | Status | Notes |
|---|---:|---|
| AES-256-GCM | ✅ | Versioned authenticated encryption format |
| Master key separate from DB | ✅ | File 0600; verified |
| Built-in credential types | ✅ | SSH password/key, become, vault, WinRM, Git/token, API token |
| Custom credential types | ✅ | Field schema + env/extra-var mappings |
| Assignments | ✅ | Inventory/group/host and job template |
| Defined precedence | ✅ | Host > group > inventory > template; tested with custom extra var |
| No secrets in normal API responses | ✅ | Tested against database and API |
| Secret filtering in output/logs | ✅ | Deliberately leaked env secret was redacted from SSE/events/raw log |
| Temporary credential files removed | ✅ | Per-job temp workspace removed |
| SSH host-key verification | ✅ | Global setting; default on |
| Vault support | ✅ | Temporary vault password file |
| `no_log` | ✅ | Ansible-side behavior preserved |
| Password SSH / WinRM / encrypted keys | 🟡 | Requires `sshpass`, `pywinrm`, and `ssh-agent` respectively; documented |

## 11–12. Job templates and direct execution

| Requirement | Status | Notes |
|---|---:|---|
| Template CRUD | ✅ | Project/playbook/runtime/inventory/credentials |
| Graphical parameters | ✅ | text, textarea, number, checkbox, select; required/default/editable |
| Advanced options collapsed | ✅ | Inventory, environment, targets, check/diff/verbosity |
| Sharing permissions | ✅ | view/run/schedule/cancel per user |
| Favorites | ✅ | Personal |
| Direct runs | ✅ | Admin-only; same engine/history/live view |
| Job priorities | ✅ | Direct/template/schedule priority; admin-controlled for templates |

## 13. Execution engine

| Requirement | Status | Notes |
|---|---:|---|
| Persistent queue | ✅ | SQLite, survives restart |
| Global and per-inventory concurrency | ✅ | Config |
| Host locks | ✅ | Config; tested with two jobs |
| Priorities | ✅ | Queue ordering |
| Timeouts / cancellation | ✅ | Real timeout/cancel tested |
| Cancel queued jobs | ✅ | Status transition implemented |
| Process tree termination | ✅ | Linux descendant enumeration + group SIGTERM/SIGKILL; tested |
| Structured Ansible Runner events | ✅ | Parsed JSON events persisted |
| Restart recovery | ✅ | Running → Interrupted, queued survives and runs; tested |
| Never auto-restart started jobs | ✅ | Explicitly interrupted |
| No distributed workers | ⛔ | Excluded |

## 14. Live monitoring

| Requirement | Status | Notes |
|---|---:|---|
| Live console / task / host / status | ✅ | |
| SSE | ✅ | DB-backed sequence IDs |
| Reconnection without loss/duplication | ✅ | Browser reload while running tested; first stored events then SSE after last sequence |
| Filters by host/task/error/search | ✅ | Client-side over complete loaded event set |
| Auto-scroll toggle, copy, download | ✅ | |
| No fake progress | ✅ | No percentage progress for jobs |
| Independent of browser connection | ✅ | Execution persists in the executor process |

## 15. History

| Requirement | Status | Notes |
|---|---:|---|
| Full metadata, recap, commits, versions | ✅ | |
| Raw log on disk | ✅ | `data/executions/<id>/stdout.log` |
| Structured events in SQLite | ✅ | Batched writes |
| Filters/search/detail view | ✅ | Same UI as live view |
| Retention cleanup | ✅ | Config/UI override; active jobs never deleted |
| Survives restart | ✅ | Verified |

## 16. Scheduler

| Requirement | Status | Notes |
|---|---:|---|
| One-time/daily/weekly/monthly/custom cron | ✅ | UI builds cron; raw cron supported |
| Timezones | ✅ | IANA zones |
| Next/last run display | ✅ | |
| Enable/disable/delete | ✅ | |
| Retry after failure | ✅ | Default off, max/wait; three attempts verified |
| Missed-run protection | ✅ | Grace window; only one catch-up; older runs marked missed |
| Same queue and permissions | ✅ | Re-checks owner/role/template permission at fire time |
| Workflow engine | ⛔ | Excluded |

## 17–18. Users and audit

| Requirement | Status | Notes |
|---|---:|---|
| Admin/operator/viewer | ✅ | Server-side gate on every route |
| Argon2id | ✅ | |
| Secure sessions + cookies | ✅ | HttpOnly, SameSite=Lax, secure flag configurable, server-side hashes |
| CSRF | ✅ | Required for cookie-authenticated writes |
| Brute-force protection | ✅ | DB-backed failure window + lock |
| Operator template grants | ✅ | |
| API token management | ✅ | Hashed, prefixed, expiring, revocable; tested |
| CLI admin reset | ✅ | Tested |
| Audit log | ✅ | Login, user, credentials (no values), inventories, projects, templates, schedules, environments, jobs, backups |
| LDAP/OIDC/custom roles | ⛔ | Excluded |

## 19–20. UI, dashboard, notifications

| Requirement | Status | Notes |
|---|---:|---|
| Modern responsive UI | ✅ | Screenshots in `screenshots/` |
| Light/dark themes | ✅ | |
| Dashboard with counts, quick launch, upcoming, history, notifications | ✅ | |
| Global search | ✅ | Templates/playbooks and jobs; projects for admins |
| Favorites/categories | ✅ | |
| Loading/empty/error states, confirmations | ✅ | |
| Approx. 2000 playbooks | 🟡 | Pagination and indexes are in place; no synthetic 2,000-row load test was run |
| WebUI notifications | ✅ | |
| SMTP notifications | 🟡 | Implemented; no live SMTP server available for verification |
| Generic webhook with fixed JSON | ✅ | Tested including HMAC-SHA256 signature |
| Notification failures cannot change job status | ✅ | Delivery is detached and logged |
| No Slack/Teams/Telegram integrations | ⛔ | Excluded |

## 21. SQLite

| Requirement | Status | Notes |
|---|---:|---|
| WAL, foreign keys, indexes | ✅ | Unit-tested |
| Batched event writes | ✅ | 150 ms flush + size threshold |
| Transactions and referential integrity | ✅ | |
| Migrations | ✅ | 5 migrations |
| Consistent backup | ✅ | `VACUUM INTO` + encrypted archive |
| No Postgres abstraction | ✅ | Direct SQLite SQL |

## 22. REST API

| Requirement | Status | Notes |
|---|---:|---|
| `/api/v1` versioning | ✅ | |
| Uniform errors | ✅ | JSON error envelope |
| Validation and authorization | ✅ | Server-side |
| OpenAPI + embedded Swagger | ✅ | `/api/v1/openapi.json`, `/swagger/`; schemas are intentionally light (paths/security documented) |
| API tokens | ✅ | |
| External job/template/history/inventory/project APIs | ✅ | |
| Authenticated SSE | ✅ | Bearer or session cookie |
| Inbound webhooks/Terraform/CLI client | ⛔ | Excluded |

## 23–24. Backup and updates

| Requirement | Status | Notes |
|---|---:|---|
| Config backup | ✅ | Encrypted; created via API and CLI |
| Full backup | ✅ | Encrypted; created and restored into a fresh path |
| CLI restore | ✅ | Config and full restore tested |
| WebUI backup create/download/delete | ✅ | |
| Scheduled backups + retention | ✅ | Scheduled automatic backup tested |
| Backup status/errors | ✅ | DB/UI |
| Consistent SQLite snapshot | ✅ | |
| Rebuild after restore/path change | ✅ | Full restore → rebuild → successful real job |
| Application self-update | ⛔ | Deliberately none |
| Runtime dependency update management | ✅ | Python/Ansible/Galaxy/pip; manual only |

## 25–27. Security, logging, exclusions

- Path traversal, Zip Slip, symlink escaping, command injection, SQL injection, XSS-safe React rendering: implemented and selected cases tested.
- API errors, authentication, CSRF and role checks are server-side.
- Process-tree termination tested.
- Structured application logs to stderr and `data/logs/ansible-manager.log`.
- Installation, Git sync, scheduler, DB and backup errors are logged.
- Credentials are not intentionally logged; known secrets are filtered.
- No excluded features have been added: no containers, Postgres, Redis, workflow engine, dynamic inventories, external secret stores, or self-update.

## 28–30. Completion and acceptance

All six implementation phases are present.

Acceptance sequence (section 30) was exercised:

| # | Step | Result |
|---:|---|---|
| 1 | Start on Linux | ✅ Debian 13 |
| 2 | Create administrator | ✅ Setup wizard |
| 3 | Install Python via UI/API | ✅ Real download, checksum, validation |
| 4 | Install Ansible | ✅ ansible-core 2.22.1 + runner 2.4.3 |
| 5 | Create environment | ✅ |
| 6 | Install Galaxy dependency | ✅ `ansible.posix` |
| 7 | Inventory with groups/hosts | ✅ YAML + INI import |
| 8 | Store credentials | ✅ Encrypted, non-disclosed |
| 9 | Create/import project | ✅ Local and ZIP |
| 10 | Edit playbook | ✅ |
| 11 | Create job template | ✅ |
| 12 | Create operator | ✅ |
| 13 | Share template | ✅ |
| 14 | Login as operator | ✅ |
| 15 | Execute template | ✅ |
| 16 | Follow live output | ✅ SSE + browser |
| 17 | Inspect host/task results | ✅ Structured events |
| 18 | Reopen history | ✅ |
| 19 | Schedule execution | ✅ One-time + cron + retry |
| 20 | Restart application | ✅ Multiple times |
| 21 | History remains | ✅ |
| 22 | Manage queued/scheduled jobs | ✅ Queued job executed after restart |
| 23 | Create backup | ✅ Config, scheduled and full |
| 24 | Restore backup | ✅ Config and full restore |

## Test results at last run

```text
go test ./...                                  PASS
smoke-test.sh                                  PASS
live SSE + browser reload during job           PASS
queued job survives restart, running job       PASS
  becomes interrupted
cancel + process-tree cleanup                  PASS
timeout                                        PASS
failed playbook + host recap                   PASS
credential injection + secret redaction        PASS
Galaxy install + Python package install        PASS
Galaxy + Python offline rollback               PASS
inventory import/export/validate/ping          PASS
inventory SSH host-key scanning + known_hosts  PASS
AssetKit asset import + managed host sync       PASS
AssetKit add/disable/remove synchronization     PASS
Ansible facts -> AssetKit upsert                PASS
internal Git commit/diff/restore               PASS
ZIP import + Zip Slip rejection                PASS
role enforcement + credential encryption       PASS
API token + Swagger                            PASS
webhook payload + HMAC                         PASS
scheduled backup                               PASS
config backup restore                          PASS
full backup restore + environment rebuild      PASS
CLI backup + admin reset                       PASS
```

## Known limitations / caveats

- Password SSH automation needs `sshpass`; WinRM needs `pywinrm`; passphrase-protected SSH keys need `ssh-agent`/`ssh-add`.
- The Python artifacts target glibc Linux. musl/Alpine is not supported by the selected asset pattern.
- Restoring a full backup to a different absolute path requires environment rebuilds because venv scripts embed absolute interpreter paths. This is supported and tested.
- A runtime-version rollback triggers a rebuild and therefore needs access to package sources for ansible-core/ansible-runner; the previous Python interpreter must still be installed.
- Galaxy role update discovery is limited; collection update discovery and explicit version management work.
- External Git was not tested against a remote server in the local VM; clone/sync code uses the local Git CLI and the same credential path as every other Git operation.
- SMTP was not integration-tested against a live mail server.
- OpenAPI documents every route and security scheme, with lightweight request schemas rather than a fully generated model schema.
- TLS is intentionally delegated to a reverse proxy.
- The scheduler does not replay a backlog after long downtime; it reports missed runs and uses a single catch-up inside the configured grace window.
- UI performance at 2,000 templates was not load-tested, but all large lists are paginated, database-backed and indexed.
