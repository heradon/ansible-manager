# Acceptance scripts

`smoke-test.sh` exercises the complete core workflow against a disposable
running instance. It uses only `curl` and `jq`, and it is safe to re-run:
resources are looked up by their test names.

Start a disposable instance first (for example with
`AM_LISTEN=127.0.0.1:18080 ./ansible-manager --config /tmp/am-test/config.yaml`),
then run:

```bash
chmod +x scripts/smoke-test.sh
BASE=http://127.0.0.1:18080 ./scripts/smoke-test.sh
```

The script covers:

- first-start setup and operator creation
- portable Python installation
- execution environment creation
- static inventory creation
- local project, file and playbook registration
- encrypted credential storage and non-disclosure
- job template creation and operator sharing
- operator execution with live SSE stream
- structured event and console capture
- one-time scheduling
- encrypted configuration backup creation

Additional integration tests that were run during development (Galaxy/pip
snapshots and rollback, full backup/restore, restart/queue persistence,
cancellation/timeout, webhook signatures, ZIP Slip and role enforcement) are
documented in `IMPLEMENTATION_STATUS.md`. They use a disposable Debian/WSL
instance and are not part of the shipped script because they depend on local
paths and test fixtures.

Go unit tests cover password hashing, encryption/tamper detection, inventory
parsing/import/export, cron calculations, Python compatibility checks, the
encrypted backup stream and SQLite migrations:

```bash
go test ./...
```
