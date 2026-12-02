#!/usr/bin/env bash
# End-to-end smoke test for a running ansible-manager instance.
# Requires curl and jq. Run against a disposable data directory.
set -euo pipefail

BASE="${BASE:-http://127.0.0.1:18080}"
ADMIN_USER="${ADMIN_USER:-admin}"
ADMIN_PASS="${ADMIN_PASS:-TestPassword123!}"
OP_USER="${OP_USER:-op1}"
OP_PASS="${OP_PASS:-OperatorPass123!}"
COOKIE="$(mktemp)"
OP_COOKIE="$(mktemp)"
trap 'rm -f "$COOKIE" "$OP_COOKIE"' EXIT

say() { printf '\n\033[1;36m== %s ==\033[0m\n' "$*"; }
fail() { printf '\033[1;31mFAIL: %s\033[0m\n' "$*"; exit 1; }

status="$(curl -fsS "$BASE/api/v1/setup/status")"
if [ "$(echo "$status" | jq -r .needs_setup)" = "true" ]; then
  say "Setup administrator"
  curl -fsS -c "$COOKIE" -H 'Content-Type: application/json' \
    -d "{\"username\":\"$ADMIN_USER\",\"password\":\"$ADMIN_PASS\"}" \
    "$BASE/api/v1/setup" >/dev/null
else
  say "Login administrator"
  curl -fsS -c "$COOKIE" -H 'Content-Type: application/json' \
    -d "{\"username\":\"$ADMIN_USER\",\"password\":\"$ADMIN_PASS\"}" \
    "$BASE/api/v1/auth/login" >/dev/null
fi

CSRF="$(curl -fsS -b "$COOKIE" "$BASE/api/v1/auth/me" | jq -r .csrf_token)"
[ -n "$CSRF" ] && [ "$CSRF" != "null" ] || fail "no CSRF token"

api() {
  local method="$1" path="$2" data="${3:-}"
  if [ -n "$data" ]; then
    curl -fsS -b "$COOKIE" -H "X-CSRF-Token: $CSRF" -H 'Content-Type: application/json' -X "$method" -d "$data" "$BASE$path"
  else
    curl -fsS -b "$COOKIE" -H "X-CSRF-Token: $CSRF" -X "$method" "$BASE$path"
  fi
}
opapi() {
  local method="$1" path="$2" data="${3:-}"
  if [ -n "$data" ]; then
    curl -fsS -b "$OP_COOKIE" -H "X-CSRF-Token: $OP_CSRF" -H 'Content-Type: application/json' -X "$method" -d "$data" "$BASE$path"
  else
    curl -fsS -b "$OP_COOKIE" -H "X-CSRF-Token: $OP_CSRF" -X "$method" "$BASE$path"
  fi
}

wait_task() {
  local id="$1" tries=0
  while [ $tries -lt 360 ]; do
    local t; t="$(curl -fsS -b "$COOKIE" "$BASE/api/v1/tasks/$id")"
    local state; state="$(echo "$t" | jq -r .status)"
    printf '\r  task: %-8s %s                    ' "$state" "$(echo "$t" | jq -r .step | cut -c1-80)"
    if [ "$state" = "success" ]; then echo; echo "$t"; return 0; fi
    if [ "$state" = "failed" ]; then echo; echo "$t" | jq .; return 1; fi
    sleep 2; tries=$((tries+1))
  done
  return 1
}

say "Create operator"
if ! curl -fsS -b "$COOKIE" "$BASE/api/v1/users" | jq -e --arg u "$OP_USER" '.items[] | select(.username==$u)' >/dev/null; then
  api POST /api/v1/users "{\"username\":\"$OP_USER\",\"password\":\"$OP_PASS\",\"role\":\"operator\"}" >/dev/null
fi

say "Install portable Python"
PY_JSON="$(curl -fsS -b "$COOKIE" "$BASE/api/v1/python")"
if [ "$(echo "$PY_JSON" | jq '.installed | length')" = "0" ]; then
  AV="$(curl -fsS -b "$COOKIE" "$BASE/api/v1/python/available")"
  SERIES="$(echo "$AV" | jq -r '.items[0].series')"
  VERSION="$(echo "$AV" | jq -r '.items[0].version')"
  echo "  installing Python $VERSION ($SERIES)"
  TASK="$(api POST /api/v1/python/install "{\"series\":\"$SERIES\",\"version\":\"$VERSION\"}" | jq -r .task.id)"
  wait_task "$TASK" >/dev/null || fail "Python installation failed"
fi
PY_ID="$(curl -fsS -b "$COOKIE" "$BASE/api/v1/python" | jq -r '.installed[] | select(.status=="installed") | .id' | head -1)"
[ -n "$PY_ID" ] || fail "no installed Python"

say "Create execution environment"
ENVS="$(curl -fsS -b "$COOKIE" "$BASE/api/v1/environments")"
ENV_ID="$(echo "$ENVS" | jq -r '.items[] | select(.name=="Default") | .id' | head -1)"
if [ -z "$ENV_ID" ]; then
  ANS="$(curl -fsS -b "$COOKIE" "$BASE/api/v1/ansible/available")"
  ANS_VER="$(echo "$ANS" | jq -r '.items[0].version')"
  echo "  ansible-core $ANS_VER"
  TASK="$(api POST /api/v1/environments "{\"name\":\"Default\",\"description\":\"Smoke test\",\"python_version_id\":\"$PY_ID\",\"ansible_version\":\"$ANS_VER\",\"runner_version\":\"\"}" | jq -r .task.id)"
  wait_task "$TASK" >/dev/null || fail "environment build failed"
  ENV_ID="$(curl -fsS -b "$COOKIE" "$BASE/api/v1/environments" | jq -r '.items[] | select(.name=="Default") | .id' | head -1)"
fi
echo "  environment=$ENV_ID"

say "Create inventory"
INV_ID="$(curl -fsS -b "$COOKIE" "$BASE/api/v1/inventories?q=Smoke" | jq -r '.items[] | select(.name=="Smoke Inventory") | .id' | head -1)"
if [ -z "$INV_ID" ]; then
  CONTENT=$(cat <<'YAML'
all:
  hosts:
    localhost:
      ansible_connection: local
  vars: {}
  children:
    webservers:
      hosts:
        localhost: {}
      vars:
        http_port: 80
      children: {}
YAML
)
  BODY="$(jq -n --arg c "$CONTENT" '{name:"Smoke Inventory",description:"Created by smoke test",format:"yaml",content:$c}')"
  INV_ID="$(api POST /api/v1/inventories "$BODY" | jq -r .id)"
fi
echo "  inventory=$INV_ID"

say "Create project and playbook"
PROJ_ID="$(curl -fsS -b "$COOKIE" "$BASE/api/v1/projects?q=Smoke" | jq -r '.items[] | select(.name=="Smoke Project") | .id' | head -1)"
if [ -z "$PROJ_ID" ]; then
  PROJ_ID="$(api POST /api/v1/projects '{"name":"Smoke Project","description":"Created by smoke test","source_type":"local"}' | jq -r .id)"
fi
PLAYBOOK=$(cat <<'YAML'
---
- name: Smoke test
  hosts: all
  gather_facts: false
  tasks:
    - name: Show a message
      ansible.builtin.debug:
        msg: "Hello from ansible-manager"
    - name: Simulate work
      ansible.builtin.command: sleep 2
      changed_when: false
    - name: Show target group variable
      ansible.builtin.debug:
        var: http_port
YAML
)
FILE_BODY="$(jq -n --arg c "$PLAYBOOK" '{path:"site.yml",content:$c}')"
api PUT "/api/v1/projects/$PROJ_ID/file" "$FILE_BODY" >/dev/null
PB_ID="$(curl -fsS -b "$COOKIE" "$BASE/api/v1/projects/$PROJ_ID/playbooks" | jq -r '.items[] | select(.entrypoint=="site.yml") | .id' | head -1)"
if [ -z "$PB_ID" ]; then
  PB_ID="$(api POST "/api/v1/projects/$PROJ_ID/playbooks" "{\"name\":\"Smoke Playbook\",\"entrypoint\":\"site.yml\",\"description\":\"Smoke test\",\"category\":\"Testing\",\"default_inventory_id\":\"$INV_ID\",\"default_environment_id\":\"$ENV_ID\"}" | jq -r .id)"
fi
echo "  project=$PROJ_ID playbook=$PB_ID"

say "Create credential and verify it is write-only"
CRED_ID="$(curl -fsS -b "$COOKIE" "$BASE/api/v1/credentials" | jq -r '.items[] | select(.name=="Smoke Vault") | .id' | head -1)"
if [ -z "$CRED_ID" ]; then
  CRED_ID="$(api POST /api/v1/credentials '{"name":"Smoke Vault","description":"Encryption test","type":"vault_password","data":{"password":"super-secret-vault-value"}}' | jq -r .id)"
fi
if curl -fsS -b "$COOKIE" "$BASE/api/v1/credentials/$CRED_ID" | grep -q 'super-secret-vault-value'; then
  fail "credential secret leaked through API"
fi
echo "  credential=$CRED_ID (secret not exposed)"

say "Create and share job template"
TPL_ID="$(curl -fsS -b "$COOKIE" "$BASE/api/v1/job-templates" | jq -r '.items[] | select(.name=="Smoke Run") | .id' | head -1)"
if [ -z "$TPL_ID" ]; then
  TPL_BODY="$(jq -n --arg p "$PROJ_ID" --arg pb "$PB_ID" --arg i "$INV_ID" --arg e "$ENV_ID" --arg c "$CRED_ID" '{
    name:"Smoke Run", description:"Runs the smoke playbook", category:"Testing",
    project_id:$p, playbook_id:$pb, inventory_id:$i, environment_id:$e,
    credential_ids:[$c], target_hosts:"all", target_groups:[], allow_target_override:true,
    allow_check_mode:true, allow_diff_mode:true, allow_verbosity:true,
    allow_inventory_override:true, allow_environment_override:true,
    default_verbosity:1, timeout_seconds:300, instructions:"Smoke test instructions.",
    params:[{"key":"message","label":"Message","type":"text","required":false,"operator_editable":true,"default":"hello","extra_var":"message"}]
  }')"
  TPL_ID="$(api POST /api/v1/job-templates "$TPL_BODY" | jq -r .id)"
fi
echo "  template=$TPL_ID"
OP_ID="$(curl -fsS -b "$COOKIE" "$BASE/api/v1/users" | jq -r --arg u "$OP_USER" '.items[] | select(.username==$u) | .id')"
api PUT "/api/v1/job-templates/$TPL_ID/permissions" "{\"items\":[{\"user_id\":\"$OP_ID\",\"username\":\"$OP_USER\",\"can_view\":true,\"can_run\":true,\"can_schedule\":true,\"can_cancel\":true}]}" >/dev/null

say "Login as operator"
curl -fsS -c "$OP_COOKIE" -H 'Content-Type: application/json' -d "{\"username\":\"$OP_USER\",\"password\":\"$OP_PASS\"}" "$BASE/api/v1/auth/login" >/dev/null
OP_CSRF="$(curl -fsS -b "$OP_COOKIE" "$BASE/api/v1/auth/me" | jq -r .csrf_token)"
curl -fsS -b "$OP_COOKIE" "$BASE/api/v1/job-templates" | jq -e --arg id "$TPL_ID" '.items[] | select(.id==$id)' >/dev/null || fail "operator cannot see shared template"

say "Operator starts template"
JOB_ID="$(opapi POST "/api/v1/job-templates/$TPL_ID/run" '{"params":{"message":"smoke hello"},"check":false,"diff":false,"verbosity":2}' | jq -r .id)"
echo "  job=$JOB_ID"
# Start SSE capture in background.
timeout 30 curl -sS -N -b "$OP_COOKIE" "$BASE/api/v1/jobs/$JOB_ID/events/stream?after=0" > sse.log 2>/dev/null &
SSE_PID=$!
TRIES=0
while [ $TRIES -lt 180 ]; do
  JOB="$(curl -fsS -b "$OP_COOKIE" "$BASE/api/v1/jobs/$JOB_ID")"
  ST="$(echo "$JOB" | jq -r .status)"
  printf '\r  job: %-12s events=%s          ' "$ST" "$(echo "$JOB" | jq -r .last_event_seq)"
  case "$ST" in successful|failed|canceled|timeout|interrupted) break;; esac
  sleep 1; TRIES=$((TRIES+1))
done
echo
wait $SSE_PID 2>/dev/null || true
[ "$(echo "$JOB" | jq -r .status)" = "successful" ] || { echo "$JOB" | jq .; fail "job did not succeed"; }
EVENTS="$(curl -fsS -b "$OP_COOKIE" "$BASE/api/v1/jobs/$JOB_ID/events?limit=2000")"
echo "$EVENTS" | jq -e '.items[] | select(.stdout | contains("Hello from ansible-manager"))' >/dev/null || fail "job output not captured"
echo "$EVENTS" | jq -e '.items[] | select(.status=="ok")' >/dev/null || fail "no ok events captured"
[ -s sse.log ] || fail "SSE stream returned no data"

say "Create one-time schedule"
RUN_AT="$(date -u -d '+15 seconds' +%Y-%m-%dT%H:%M:%SZ)"
SCHED_BODY="$(jq -n --arg t "$TPL_ID" --arg r "$RUN_AT" '{name:"Smoke schedule",template_id:$t,enabled:true,schedule_type:"once",cron:"",timezone:"UTC",run_at:$r,retry_enabled:false,retry_max:0,retry_wait_seconds:0,params:{message:"scheduled"},options:{check:false,diff:false,verbosity:0,inventory_id:"",environment_id:"",target_hosts:"",target_groups:[]}}')"
SCHED_ID="$(opapi POST /api/v1/schedules "$SCHED_BODY" | jq -r .schedule.id)"
echo "  schedule=$SCHED_ID run_at=$RUN_AT"

say "Create encrypted backup through the API"
api PUT /api/v1/settings '{"backup_passphrase":"smoke-backup-passphrase"}' >/dev/null
TASK="$(api POST /api/v1/backups '{"kind":"config","passphrase":""}' | jq -r .task.id)"
wait_task "$TASK" >/dev/null || fail "backup failed"
curl -fsS -b "$COOKIE" "$BASE/api/v1/backups" | jq -e '.items[] | select(.status=="completed")' >/dev/null || fail "no completed backup"

say "SMOKE TEST PASSED"
echo "JOB_ID=$JOB_ID"
echo "SCHEDULE_ID=$SCHED_ID"
echo "TPL_ID=$TPL_ID"
echo "INV_ID=$INV_ID"

