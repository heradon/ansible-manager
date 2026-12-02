# Outgoing webhook format

Ansible Manager sends exactly one `POST` per enabled event to the configured
webhook URL. The payload is fixed; custom payload templates are intentionally
not supported.

Headers:

```text
Content-Type: application/json
User-Agent: ansible-manager
X-AM-Signature: sha256=<hex hmac>   # only when a secret is configured
```

The signature is `HMAC-SHA256(secret, raw_request_body)` hex encoded.

Payload:

```json
{
  "event": "job_failed",
  "timestamp": "2026-12-01T12:34:56.123456789Z",
  "title": "Job Linux updates failed",
  "message": "Playbook linux/update.yml finished with status failed. …",
  "link": "/jobs/5f0d...",
  "job": {
    "id": "5f0d...",
    "name": "Linux updates",
    "status": "failed",
    "kind": "template",
    "template_id": "…",
    "project_id": "…",
    "inventory_id": "…",
    "environment_id": "…",
    "playbook": "linux/update.yml",
    "created_by": "…",
    "error": "non-zero return code",
    "exit_code": 2,
    "started_at": "2026-12-01T12:30:00Z",
    "finished_at": "2026-12-01T12:34:56Z"
  }
}
```

The `job` object is omitted for system events such as a missed schedule or an
available update.

Supported `event` values:

- `job_success`
- `job_failed`
- `job_canceled`
- `job_timeout`
- `hosts_unreachable`
- `schedule_missed`
- `schedule_failed`
- `project.sync_failed`
- `backup.failed`
- `updates_available`

Non-2xx responses and network errors are logged. They never change the status
of an Ansible job.
