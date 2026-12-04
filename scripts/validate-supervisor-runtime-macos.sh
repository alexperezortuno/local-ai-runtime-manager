#!/usr/bin/env bash
# LARM-006.6.V2.3.6 — automated operator validation for macOS arm64.
#
# This script uses only a new temporary evidence root. It never removes a
# journal or store and only signals processes whose identity it captured.

set -u
umask 077

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

LARM_BINARY=""
LARM_MODEL=""
LARM_MODEL_ID=""
LARM_PORT="18090"
LARM_BACKEND_PORT="18060"
LARM_HOST="127.0.0.1"
LARM_BACKEND_HOST="127.0.0.1"
LARM_UID="$(id -u)"
LARM_SUPERVISOR_ID="00000000-0000-4000-8000-000000000236"

usage() {
  cat <<'EOF'
Usage:
  scripts/validate-supervisor-runtime-macos.sh \
    --binary PATH \
    --model PATH \
    --model-id ID \
    [--port PORT] \
    [--backend-port PORT]

Options:
  --binary PATH       executable llama-server
  --model PATH        GGUF model file
  --model-id ID       model identifier in the temporary YAML
  --port PORT         temporary LARM port (default: 18090)
  --backend-port PORT temporary llama-server port (default: 18060)
  --help              show this help

The command must run from a macOS arm64 checkout with Go and jq installed.
REAL-05, Linux validation, model downloads, and production files are excluded.
EOF
}

die_usage() {
  printf 'ERROR: %s\n' "$*" >&2
  usage >&2
  exit 2
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    --binary|--model|--model-id|--port|--backend-port)
      [ "$#" -ge 2 ] || die_usage "$1 requires a value"
      case "$2" in
        -*|"") die_usage "$1 requires a non-empty value" ;;
      esac
      case "$1" in
        --binary) LARM_BINARY="$2" ;;
        --model) LARM_MODEL="$2" ;;
        --model-id) LARM_MODEL_ID="$2" ;;
        --port) LARM_PORT="$2" ;;
        --backend-port) LARM_BACKEND_PORT="$2" ;;
      esac
      shift 2
      ;;
    --help|-h)
      usage
      exit 0
      ;;
    *)
      die_usage "unknown option: $1"
      ;;
  esac
done

[ -n "$LARM_BINARY" ] || die_usage "--binary is required"
[ -n "$LARM_MODEL" ] || die_usage "--model is required"
[ -n "$LARM_MODEL_ID" ] || die_usage "--model-id is required"

case "$LARM_MODEL_ID" in
  *[!A-Za-z0-9._-]*) die_usage "--model-id contains unsupported characters" ;;
esac
case "$LARM_BINARY$LARM_MODEL" in
  *'
'*) die_usage "paths cannot contain newlines" ;;
esac
case "$LARM_BINARY$LARM_MODEL" in
  *'"'*) die_usage 'paths cannot contain double quotes' ;;
esac
for port in "$LARM_PORT" "$LARM_BACKEND_PORT"; do
  case "$port" in
    ''|*[!0-9]*) die_usage "port must be numeric: $port" ;;
  esac
  [ "$port" -ge 1 ] && [ "$port" -le 65535 ] ||
    die_usage "port out of range: $port"
done
[ "$LARM_PORT" != "$LARM_BACKEND_PORT" ] ||
  die_usage "--port and --backend-port must differ"

LARM_ROOT="$(mktemp -d -t larm-006.6-v2.3.6.)" || exit 1
chmod 700 "$LARM_ROOT"
LARM_SUPERVISOR_DIR="$LARM_ROOT/supervisor"
mkdir -m 700 "$LARM_SUPERVISOR_DIR"
LARM_HTTP="http://${LARM_HOST}:${LARM_PORT}"
LARM_BACKEND_HTTP="http://${LARM_BACKEND_HOST}:${LARM_BACKEND_PORT}"
LARM_JOURNAL="$LARM_ROOT/larm-recovery.json"
LARM_LEGACY_CONFIG="$LARM_ROOT/legacy.yaml"
LARM_SUPERVISED_CONFIG="$LARM_ROOT/supervised.yaml"
LARM_SUPERVISOR_CONFIG="$LARM_ROOT/supervisor.yaml"
LARM_ADMIN_SOCKET="$LARM_ROOT/admin.sock"
LARM_ADMIN_PUBLIC="$LARM_ROOT/admin-public-keys.json"
LARM_ADMIN_PRIVATE="$LARM_ROOT/admin-private-key.json"
LARM_CAPABILITY="$LARM_ROOT/recovery-capability.json"
REPORT="$LARM_ROOT/validation-report.md"

STARTED_AT="$(date +%s)"
CURRENT_STAGE="initialization"
VALIDATION_ABORT_REASON=""
REAL01_STATUS="BLOCKED"
REAL02_STATUS="BLOCKED"
REAL03_STATUS="BLOCKED"
REAL04_STATUS="BLOCKED"
REAL01_DURATION="-"
REAL02_DURATION="-"
REAL03_DURATION="-"
REAL04_DURATION="-"
REAL01_REASON="not executed"
REAL02_REASON="not executed"
REAL03_REASON="not executed"
REAL04_REASON="not executed"
FINAL_SHUTDOWN_STATUS="BLOCKED"
FINAL_SHUTDOWN_REASON="not executed"
FINAL_SHUTDOWN_DURATION="-"
SCENARIO_RESULT=""
SCENARIO_REASON=""
SCENARIO_STARTED_AT=0

LARM_REQUEST_ID="-"
LARM_STREAM_REQUEST_ID="-"
LARM_REAL04_REQUEST_ID="-"
LARM_PROCESS_INSTANCE_ID="-"
LARM_REAL03_PROCESS_ID="-"
LARM_FINAL_PROCESS_ID="-"
LARM_REAL02_EVIDENCE_ID="-"
LARM_REAL03_EVIDENCE_ID="-"
LARM_AUTHORITY_EPOCH_BEFORE="-"
LARM_REAL03_EPOCH_BEFORE_SIGKILL="-"
LARM_REAL03_EPOCH_AFTER_RESTART="-"
LARM_INTERRUPTED_SEMANTIC_STATE="-"
LARM_FINAL_RECOVERY_STATE="-"
LARM_PROTECTED_LEASES="[]"

LARM_PID=""
LARM_SUPERVISOR_PID=""
LARM_BOOTSTRAP_PID=""
LARM_STREAM_PID=""
LARM_BACKEND_PID=""
LARM_REAL03_BACKEND_PID=""
LARM_FINAL_BACKEND_PID=""
LARM_OWNER_INSTANCE_ID=""
LARM_STORE_ID=""
LARM_ARGUMENT_VECTOR_JSON=""
LARM_INCIDENT_ID=""
LARM_PLAN_ID=""
LARM_LOG=""
LARM_SUPERVISOR_LOG=""

log() {
  printf '%s\n' "$*" | tee -a "$LARM_ROOT/operator.log"
}

stage() {
  CURRENT_STAGE="$1"
  log ""
  log "=== $1 ==="
}

show_file_on_error() {
  local file="$1"
  [ -f "$file" ] || return 0
  [ -s "$file" ] || return 0
  log "--- $file ---"
  cat "$file" >&2
}

run_with_timeout() {
  local seconds="$1"
  shift
  local child
  local i
  local rc
  log "+ $*"
  "$@" &
  child=$!
  for i in $(seq 1 "$seconds"); do
    if ! kill -0 "$child" >/dev/null 2>&1; then
      rc=0
      wait "$child" || rc=$?
      return "$rc"
    fi
    sleep 1
  done
  log "TIMEOUT after ${seconds}s: $*"
  kill -TERM "$child" >/dev/null 2>&1 || true
  sleep 2
  if kill -0 "$child" >/dev/null 2>&1; then
    kill -KILL "$child" >/dev/null 2>&1 || true
  fi
  wait "$child" >/dev/null 2>&1 || true
  return 124
}

wait_for_dead() {
  local pid="$1"
  local seconds="$2"
  local i
  for i in $(seq 1 $((seconds * 10))); do
    if ! kill -0 "$pid" >/dev/null 2>&1 ||
      [[ "$(ps -p "$pid" -o stat= 2>/dev/null | tr -d ' ')" == Z* ]]; then
      return 0
    fi
    sleep 0.1
  done
  return 1
}

wait_for_http() {
  local url="$1"
  local seconds="$2"
  local i
  for i in $(seq 1 $((seconds * 10))); do
    if curl --silent --show-error --max-time 1 --fail "$url" >/dev/null 2>&1; then
      return 0
    fi
    sleep 0.1
  done
  return 1
}

wait_for_log() {
  local file="$1"
  local text="$2"
  local seconds="$3"
  local i
  for i in $(seq 1 $((seconds * 10))); do
    if grep -Fq "$text" "$file" 2>/dev/null; then
      return 0
    fi
    sleep 0.1
  done
  return 1
}

pid_command() {
  ps -p "$1" -o command= 2>/dev/null | sed 's/[[:space:]][[:space:]]*/ /g'
}

pid_matches() {
  local pid="$1"
  local expected="$2"
  local command
  command="$(pid_command "$pid")"
  [ -n "$command" ] || return 1
  case "$command" in
    *"$expected"*) return 0 ;;
    *) return 1 ;;
  esac
}

safe_signal() {
  local pid="$1"
  local expected="$2"
  local signal="$3"
  if ! kill -0 "$pid" >/dev/null 2>&1; then
    return 0
  fi
  if ! pid_matches "$pid" "$expected"; then
    log "REFUSED signal ${signal} to pid ${pid}: captured identity no longer matches ${expected}"
    return 1
  fi
  log "signal ${signal} pid=${pid} identity=$(pid_command "$pid")"
  kill "-${signal}" "$pid"
}

curl_get() {
  local path="$1"
  local output="$2"
  local stderr_file="${output}.stderr"
  if ! curl --silent --show-error --fail --max-time 15 \
    "$LARM_HTTP$path" >"$output" 2>"$stderr_file"; then
    show_file_on_error "$stderr_file"
    return 1
  fi
  return 0
}

valid_request_id() {
  printf '%s\n' "$1" | jq -e 'test("^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$")' >/dev/null 2>&1
}

scenario_begin() {
  local name="$1"
  SCENARIO_RESULT=""
  SCENARIO_REASON=""
  SCENARIO_STARTED_AT="$(date +%s)"
  log ""
  log "--- $name ---"
}

scenario_pass() {
  SCENARIO_RESULT="PASS"
  SCENARIO_REASON="$1"
}

scenario_fail() {
  SCENARIO_RESULT="FAIL"
  SCENARIO_REASON="$1"
  log "FAIL: $1"
}

scenario_block() {
  SCENARIO_RESULT="BLOCKED"
  SCENARIO_REASON="$1"
  log "BLOCKED: $1"
}

scenario_finish() {
  local name="$1"
  local end
  local duration
  end="$(date +%s)"
  duration=$((end - SCENARIO_STARTED_AT))
  case "$name" in
    REAL-01) REAL01_STATUS="$SCENARIO_RESULT"; REAL01_REASON="$SCENARIO_REASON"; REAL01_DURATION="${duration}s" ;;
    REAL-02) REAL02_STATUS="$SCENARIO_RESULT"; REAL02_REASON="$SCENARIO_REASON"; REAL02_DURATION="${duration}s" ;;
    REAL-03) REAL03_STATUS="$SCENARIO_RESULT"; REAL03_REASON="$SCENARIO_REASON"; REAL03_DURATION="${duration}s" ;;
    REAL-04) REAL04_STATUS="$SCENARIO_RESULT"; REAL04_REASON="$SCENARIO_REASON"; REAL04_DURATION="${duration}s" ;;
  esac
  log "$name=$SCENARIO_RESULT duration=${duration}s"
}

write_report() {
  local global="PASS"
  local final_recovery="-"
  local residual="none"
  [ "$REAL01_STATUS" = "PASS" ] || global="FAIL"
  [ "$REAL02_STATUS" = "PASS" ] || global="FAIL"
  [ "$REAL03_STATUS" = "PASS" ] || global="FAIL"
  [ "$REAL04_STATUS" = "PASS" ] || global="FAIL"
  [ "$FINAL_SHUTDOWN_STATUS" = "PASS" ] || global="FAIL"
  if [ -f "$LARM_ROOT/real03-recovery-after-reconciliation.json" ]; then
    final_recovery="$(jq -r '.state // "-"' "$LARM_ROOT/real03-recovery-after-reconciliation.json" 2>/dev/null || printf '%s' "-")"
  elif [ -f "$LARM_ROOT/real03-restart-recovery.json" ]; then
    final_recovery="$(jq -r '.state // "-"' "$LARM_ROOT/real03-restart-recovery.json" 2>/dev/null || printf '%s' "-")"
  fi
  if [ -s "$LARM_ROOT/residual-processes.txt" ]; then
    residual="$(cat "$LARM_ROOT/residual-processes.txt")"
  fi
  LARM_FINAL_RECOVERY_STATE="$final_recovery"
  cat >"$REPORT" <<EOF
# LARM-006.6.V2.3.6 — Validation report

## Result

- Global result: **${global}**
- Current stage: ${CURRENT_STAGE}
- Abort reason: ${VALIDATION_ABORT_REASON:-none}
- Evidence root: \`${LARM_ROOT}\`
- No production journal, store, configuration, private key, or capability content is included here.

## Scenarios

| Scenario | Result | Duration | Reason |
|---|---|---:|---|
| REAL-01 | ${REAL01_STATUS} | ${REAL01_DURATION} | ${REAL01_REASON} |
| REAL-02 | ${REAL02_STATUS} | ${REAL02_DURATION} | ${REAL02_REASON} |
| REAL-03 | ${REAL03_STATUS} | ${REAL03_DURATION} | ${REAL03_REASON} |
| REAL-04 | ${REAL04_STATUS} | ${REAL04_DURATION} | ${REAL04_REASON} |

## Correlation

- REAL-01 RequestID: \`${LARM_REQUEST_ID}\`
- REAL-03 RequestID: \`${LARM_STREAM_REQUEST_ID}\`
- REAL-04 RequestID: \`${LARM_REAL04_REQUEST_ID}\`
- REAL-01 ProcessInstanceID: \`${LARM_PROCESS_INSTANCE_ID}\`
- REAL-03 ProcessInstanceID: \`${LARM_REAL03_PROCESS_ID}\`
- Final ProcessInstanceID: \`${LARM_FINAL_PROCESS_ID}\`
- REAL-02 EvidenceID: \`${LARM_REAL02_EVIDENCE_ID}\`
- REAL-03 EvidenceID: \`${LARM_REAL03_EVIDENCE_ID}\`
- AuthorityEpoch before REAL-01: \`${LARM_AUTHORITY_EPOCH_BEFORE}\`
- AuthorityEpoch immediately before REAL-03 SIGKILL: \`${LARM_REAL03_EPOCH_BEFORE_SIGKILL}\`
- AuthorityEpoch after REAL-03 restart: \`${LARM_REAL03_EPOCH_AFTER_RESTART}\`

## Recovery and inference

- Final observed Recovery state: \`${LARM_FINAL_RECOVERY_STATE}\`
- Protected leases pending: \`${LARM_PROTECTED_LEASES}\`
- Interrupted REAL-03 semantic state: \`${LARM_INTERRUPTED_SEMANTIC_STATE}\`
- Final shutdown: **${FINAL_SHUTDOWN_STATUS}** (${FINAL_SHUTDOWN_DURATION}); ${FINAL_SHUTDOWN_REASON}

## Residuals

${residual}

If a captured LARM, Supervisor, or stream process remains, verify its command
with \`ps -p PID -o command=\` and send \`kill -TERM PID\` only when the command
still contains this evidence root. A captured backend must be closed through
its owning Runtime/Supervisor process, not by signaling an unknown PID. Do not
signal an unknown listener. Do not use \`pkill\`, \`killall\`, or \`sudo\`.

## Evidence files

All logs, JSON responses, journals, stores, and generated temporary
configuration files remain under:

\`${LARM_ROOT}\`
EOF
}

cleanup_owned_processes() {
  local pid
  local command
  for pid in "$LARM_STREAM_PID" "$LARM_PID" "$LARM_BOOTSTRAP_PID" "$LARM_SUPERVISOR_PID"; do
    [ -n "$pid" ] || continue
    if kill -0 "$pid" >/dev/null 2>&1; then
      command="$(pid_command "$pid")"
      case "$command" in
        *"$LARM_ROOT"*) safe_signal "$pid" "$LARM_ROOT" TERM >/dev/null 2>&1 || true ;;
        *) log "not signaling residual pid=${pid}: identity is outside evidence root" ;;
      esac
      wait_for_dead "$pid" 10 || true
    fi
  done
}

capture_residuals() {
  local pid
  local command
  local label
  local expected
  : >"$LARM_ROOT/residual-processes.txt"
  for label in stream larm bootstrap supervisor backend-real01 backend-real03 backend-final; do
    case "$label" in
      stream) pid="$LARM_STREAM_PID"; expected="curl" ;;
      larm) pid="$LARM_PID"; expected="$LARM_ROOT/larm" ;;
      bootstrap) pid="$LARM_BOOTSTRAP_PID"; expected="$LARM_ROOT/larm" ;;
      supervisor) pid="$LARM_SUPERVISOR_PID"; expected="$LARM_ROOT/larm-process-supervisor" ;;
      backend-real01) pid="$LARM_BACKEND_PID"; expected="$LARM_BINARY" ;;
      backend-real03) pid="$LARM_REAL03_BACKEND_PID"; expected="$LARM_BINARY" ;;
      backend-final) pid="$LARM_FINAL_BACKEND_PID"; expected="$LARM_BINARY" ;;
    esac
    [ -n "$pid" ] || continue
    if kill -0 "$pid" >/dev/null 2>&1; then
      command="$(pid_command "$pid")"
      if pid_matches "$pid" "$expected"; then
        printf 'captured-temporary-process label=%s pid=%s command=%s\n' "$label" "$pid" "$command" >>"$LARM_ROOT/residual-processes.txt"
      else
        printf 'identity-changed-not-signaled label=%s pid=%s\n' "$label" "$pid" >>"$LARM_ROOT/residual-processes.txt"
      fi
    fi
  done
  for port in "$LARM_PORT" "$LARM_BACKEND_PORT"; do
    if lsof -nP -iTCP:"$port" -sTCP:LISTEN >/dev/null 2>&1; then
      printf 'listener port=%s state=present; inspect without signaling unknown processes\n' "$port" >>"$LARM_ROOT/residual-processes.txt"
    fi
  done
}

on_exit() {
  local rc="$?"
  trap - EXIT INT TERM
  cleanup_owned_processes
  capture_residuals
  write_report
  log "validation report: $REPORT"
  if [ "$rc" -eq 0 ] &&
    [ "$REAL01_STATUS" = "PASS" ] &&
    [ "$REAL02_STATUS" = "PASS" ] &&
    [ "$REAL03_STATUS" = "PASS" ] &&
    [ "$REAL04_STATUS" = "PASS" ] &&
    [ "$FINAL_SHUTDOWN_STATUS" = "PASS" ]; then
    exit 0
  fi
  exit 1
}

on_signal() {
  VALIDATION_ABORT_REASON="operator interrupted validation during ${CURRENT_STAGE}"
  log "BLOCKED: ${VALIDATION_ABORT_REASON}"
  exit 130
}

trap on_exit EXIT
trap on_signal INT TERM

stage "1. Preflight"
for command in go jq curl shasum lsof awk grep sed stat ps; do
  command -v "$command" >/dev/null 2>&1 || {
    VALIDATION_ABORT_REASON="required command is missing: $command"
    log "BLOCKED: $VALIDATION_ABORT_REASON"
    exit 1
  }
done
[ "$(uname -s)" = "Darwin" ] || {
  VALIDATION_ABORT_REASON="this validation requires macOS"
  log "BLOCKED: $VALIDATION_ABORT_REASON"
  exit 1
}
[ "$(uname -m)" = "arm64" ] || {
  VALIDATION_ABORT_REASON="this validation requires macOS arm64"
  log "BLOCKED: $VALIDATION_ABORT_REASON"
  exit 1
}
[ -f "$REPO_ROOT/go.mod" ] || {
  VALIDATION_ABORT_REASON="go.mod not found at repository root"
  log "BLOCKED: $VALIDATION_ABORT_REASON"
  exit 1
}
[ -x "$LARM_BINARY" ] || {
  VALIDATION_ABORT_REASON="backend binary is not executable: $LARM_BINARY"
  log "BLOCKED: $VALIDATION_ABORT_REASON"
  exit 1
}
[ -f "$LARM_MODEL" ] || {
  VALIDATION_ABORT_REASON="GGUF model does not exist: $LARM_MODEL"
  log "BLOCKED: $VALIDATION_ABORT_REASON"
  exit 1
}
for port in "$LARM_PORT" "$LARM_BACKEND_PORT"; do
  if lsof -nP -iTCP:"$port" -sTCP:LISTEN >/dev/null 2>&1; then
    VALIDATION_ABORT_REASON="temporary port is already in use: $port"
    lsof -nP -iTCP:"$port" -sTCP:LISTEN >&2 || true
    log "BLOCKED: $VALIDATION_ABORT_REASON"
    exit 1
  fi
done
if ! "$LARM_BINARY" --version >"$LARM_ROOT/llama-server-version.txt" 2>&1; then
  VALIDATION_ABORT_REASON="backend --version failed"
  show_file_on_error "$LARM_ROOT/llama-server-version.txt"
  log "BLOCKED: $VALIDATION_ABORT_REASON"
  exit 1
fi
stat -f '%Sp %Su:%Sg %z %N' "$LARM_BINARY" "$LARM_MODEL" >"$LARM_ROOT/input-files.txt"
log "Evidence root: $LARM_ROOT"

stage "2. Temporary directory"
log "Temporary directory created with mode 700: $LARM_ROOT"

stage "3. Temporary compilation"
if ! (cd "$REPO_ROOT" && run_with_timeout 180 go build -o "$LARM_ROOT/larm" ./cmd/larm); then
  VALIDATION_ABORT_REASON="LARM compilation failed"
  exit 1
fi
if ! (cd "$REPO_ROOT" && run_with_timeout 180 go build -o "$LARM_ROOT/larm-process-supervisor" ./cmd/larm-process-supervisor); then
  VALIDATION_ABORT_REASON="Supervisor compilation failed"
  exit 1
fi
[ -x "$LARM_ROOT/larm" ] && [ -x "$LARM_ROOT/larm-process-supervisor" ] || {
  VALIDATION_ABORT_REASON="compiled binaries are not executable"
  exit 1
}
if ! run_with_timeout 30 "$LARM_ROOT/larm-process-supervisor" version \
  >"$LARM_ROOT/supervisor-version.txt" 2>&1; then
  VALIDATION_ABORT_REASON="Supervisor version command failed"
  show_file_on_error "$LARM_ROOT/supervisor-version.txt"
  exit 1
fi

stage "4. Legacy bootstrap"
cat >"$LARM_LEGACY_CONFIG" <<EOF
server:
  host: "$LARM_HOST"
  port: $LARM_PORT
  lan:
    enabled: false
runtime:
  backend: "llamacpp"
  binary: "$LARM_BINARY"
  startup_timeout: "180s"
  shutdown_timeout: "30s"
lifecycle:
  mode: "legacy"
scheduler:
  max_active_models: 1
  max_queue_size: 16
  lease_ttl: "10m"
  heartbeat_interval: "30s"
  max_lease_duration: "2h"
  idempotency_store: "$LARM_ROOT/legacy-idempotency.json"
capacity:
  shadow_mode: true
  system_margin_percent: 10
  gpu_margin_percent: 10
  admission:
    enabled: false
    on_insufficient: "wait"
    on_unknown: "allow"
    wait_timeout: "5m"
    reevaluation_interval: "2s"
    max_snapshot_age: "6s"
proxy:
  queue_wait_timeout: "5m"
  inference_timeout: "15m"
  backend_connect_timeout: "5s"
  stream_idle_timeout: "2m"
  inference_max_terminal_records: 1000
recovery:
  journal_path: "$LARM_JOURNAL"
  durability: "sync"
  max_records: 10000
admin:
  enabled: false
  socket_path: "$LARM_ROOT/legacy-admin.sock"
  public_key_path: "$LARM_ROOT/legacy-admin-public-keys.json"
  allowed_uid: $LARM_UID
  audience: "larm-admin"
  capability_ttl: "5m"
models:
  "$LARM_MODEL_ID":
    path: "$LARM_MODEL"
    host: "$LARM_BACKEND_HOST"
    port: $LARM_BACKEND_PORT
    context: 8192
    batch: 512
    ubatch: 256
    gpu_layers: "all"
    device: "MTL0"
    cache_type_k: "q8_0"
    cache_type_v: "q8_0"
    parallel: 1
    flash_attn: "on"
    temperature: 0.8
    top_p: 0.95
    top_k: 64
    no_mmproj: true
    keep_alive: false
    time_alive: "0m"
    extra_args: []
EOF
if ! run_with_timeout 60 "$LARM_ROOT/larm" config validate \
  --config "$LARM_LEGACY_CONFIG" --format json >"$LARM_ROOT/legacy-validate.json"; then
  show_file_on_error "$LARM_ROOT/legacy-validate.json"
  VALIDATION_ABORT_REASON="legacy configuration validation failed"
  exit 1
fi
jq -e '.valid == true' "$LARM_ROOT/legacy-validate.json" >/dev/null || {
  VALIDATION_ABORT_REASON="legacy configuration was rejected"
  exit 1
}
LARM_LOG="$LARM_ROOT/bootstrap-larm.log"
LARM_CONFIG="$LARM_LEGACY_CONFIG" "$LARM_ROOT/larm" -config "$LARM_LEGACY_CONFIG" \
  >"$LARM_LOG" 2>&1 &
LARM_BOOTSTRAP_PID=$!
if ! wait_for_log "$LARM_LOG" "LARM listening" 30; then
  cat "$LARM_LOG" >&2
  VALIDATION_ABORT_REASON="legacy bootstrap did not start"
  exit 1
fi
safe_signal "$LARM_BOOTSTRAP_PID" "$LARM_ROOT/larm" TERM || {
  VALIDATION_ABORT_REASON="refused to stop legacy bootstrap because identity was unsafe"
  exit 1
}
wait_for_dead "$LARM_BOOTSTRAP_PID" 45 || {
  VALIDATION_ABORT_REASON="legacy bootstrap did not stop in 45 seconds"
  exit 1
}
wait "$LARM_BOOTSTRAP_PID" >/dev/null 2>&1 || true
[ -f "$LARM_JOURNAL" ] || {
  VALIDATION_ABORT_REASON="legacy bootstrap did not create its temporary journal"
  exit 1
}
if ! LARM_OWNER_INSTANCE_ID="$(jq -er '.larm_instance_id | select(type == "string" and length > 0)' "$LARM_JOURNAL")"; then
  VALIDATION_ABORT_REASON="OwnerInstanceID missing from temporary journal"
  exit 1
fi
jq -e '.clean_shutdown == true' "$LARM_JOURNAL" >/dev/null || {
  VALIDATION_ABORT_REASON="legacy bootstrap journal is not clean"
  exit 1
}
printf 'OwnerInstanceID=%s\n' "$LARM_OWNER_INSTANCE_ID" >"$LARM_ROOT/owner-instance-id.txt"

stage "5. Supervisor provisioning"
if ! LARM_BACKEND_SHA256="$(shasum -a 256 "$LARM_BINARY" | awk '{print "sha256:" $1}')"; then
  VALIDATION_ABORT_REASON="backend digest failed"
  exit 1
fi
case "$LARM_BACKEND_SHA256" in
  sha256:????????????????????????????????????????????????????????????????) ;;
  *) VALIDATION_ABORT_REASON="backend digest has invalid format"; exit 1 ;;
esac
if ! run_with_timeout 30 "$LARM_ROOT/larm" config args \
  --config "$LARM_LEGACY_CONFIG" --model "$LARM_MODEL_ID" --format json \
  >"$LARM_ROOT/argument-vector.json"; then
  show_file_on_error "$LARM_ROOT/argument-vector.json"
  VALIDATION_ABORT_REASON="legacy argument vector could not be resolved"
  exit 1
fi
jq -e --arg binary "$LARM_BINARY" '
  .executable == $binary and
  (.args | type == "array" and length > 0) and
  (all(.args[]; . != "--mtp" and . != "--no-mtp")) and
  any(.args[]; . == "--no-mmproj")
' "$LARM_ROOT/argument-vector.json" >/dev/null || {
  VALIDATION_ABORT_REASON="resolved argument vector failed its safety checks"
  exit 1
}
if ! LARM_ARGUMENT_VECTOR_JSON="$(jq -ce --arg binary "$LARM_BINARY" '[ $binary ] + .args' "$LARM_ROOT/argument-vector.json")"; then
  VALIDATION_ABORT_REASON="argument vector JSON could not be serialized"
  exit 1
fi
printf '%s\n' "$LARM_ARGUMENT_VECTOR_JSON" >"$LARM_ROOT/argument-vector.resolved.json"
cat >"$LARM_SUPERVISOR_CONFIG" <<EOF
supervisor_id: "$LARM_SUPERVISOR_ID"
owner_instance_id: "$LARM_OWNER_INSTANCE_ID"
socket_path: "$LARM_SUPERVISOR_DIR/supervisor.sock"
store_path: "$LARM_SUPERVISOR_DIR/store"
trust_manifest_path: "$LARM_SUPERVISOR_DIR/trust.json"
signing_key_path: "$LARM_SUPERVISOR_DIR/key.json"
policy_version: "supervisor-policy-v1"
executable_allowlist:
  - id: "llama-server"
    path: "$LARM_BINARY"
    digests:
      - "$LARM_BACKEND_SHA256"
    args:
      - $LARM_ARGUMENT_VECTOR_JSON
environment_allowlist: []
working_directory_allowlist:
  - "$LARM_ROOT"
scope_policy:
  mode: "OBSERVED"
  explicit_opt_in: true
  policy_version: "scope-v1"
  require_enumeration: true
  require_cgroup_v2: false
ipc_limits:
  max_connections: 16
  max_frame_bytes: 1048576
  max_in_flight: 16
connection_timeout: 10s
request_timeout: 30s
output_capture:
  max_bytes: 1048576
  drain_grace: 1s
observation_interval: 100ms
shutdown_policy: "reject_with_active_processes"
EOF
run_with_timeout 30 "$LARM_ROOT/larm-process-supervisor" validate \
  --config "$LARM_SUPERVISOR_CONFIG" >"$LARM_ROOT/supervisor-validate.txt" || {
  show_file_on_error "$LARM_ROOT/supervisor-validate.txt"
  VALIDATION_ABORT_REASON="Supervisor configuration validation failed"
  exit 1
}
grep -Fxq valid "$LARM_ROOT/supervisor-validate.txt" || {
  VALIDATION_ABORT_REASON="Supervisor did not report valid configuration"
  exit 1
}
run_with_timeout 60 "$LARM_ROOT/larm-process-supervisor" init \
  --config "$LARM_SUPERVISOR_CONFIG" >"$LARM_ROOT/supervisor-init.stdout" \
  2>"$LARM_ROOT/supervisor-init.stderr" || {
  cat "$LARM_ROOT/supervisor-init.stderr" >&2
  VALIDATION_ABORT_REASON="Supervisor provisioning failed"
  exit 1
}
if ! LARM_STORE_ID="$(jq -er '.store_id | select(type == "string" and length > 0)' "$LARM_SUPERVISOR_DIR/store/manifest.json")"; then
  VALIDATION_ABORT_REASON="Supervisor StoreID missing"
  exit 1
fi
[ -f "$LARM_SUPERVISOR_DIR/trust.json" ] && [ -f "$LARM_SUPERVISOR_DIR/key.json" ] || {
  VALIDATION_ABORT_REASON="Supervisor trust or signing material missing"
  exit 1
}
printf 'SupervisorID=%s\nStoreID=%s\n' "$LARM_SUPERVISOR_ID" "$LARM_STORE_ID" >"$LARM_ROOT/supervisor-identities.txt"

stage "6. Administrative configuration"
cat >"$LARM_ROOT/admin-keygen.go" <<'EOF'
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
)

func main() {
	if len(os.Args) != 3 {
		panic("usage: admin-keygen public.json private.json")
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	const keyID = "operator-validation-key-v1"
	publicDoc := struct {
		Version int               `json:"version"`
		Keys    map[string]string `json:"keys"`
	}{1, map[string]string{keyID: base64.RawStdEncoding.EncodeToString(public)}}
	privateDoc := struct {
		Version int    `json:"version"`
		KeyID   string `json:"key_id"`
		Private string `json:"private_key"`
	}{1, keyID, base64.RawStdEncoding.EncodeToString(private)}
	write := func(path string, value interface{}) {
		data, err := json.Marshal(value)
		if err != nil {
			panic(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			panic(err)
		}
		if err := os.Chmod(path, 0600); err != nil {
			panic(err)
		}
	}
	write(os.Args[1], publicDoc)
	write(os.Args[2], privateDoc)
	fmt.Println(keyID)
}
EOF
run_with_timeout 30 go run "$LARM_ROOT/admin-keygen.go" \
  "$LARM_ADMIN_PUBLIC" "$LARM_ADMIN_PRIVATE" >"$LARM_ROOT/admin-key-id.txt" || {
  show_file_on_error "$LARM_ROOT/admin-key-id.txt"
  VALIDATION_ABORT_REASON="temporary administrative key generation failed"
  exit 1
}
[ "$(stat -f '%Lp' "$LARM_ADMIN_PUBLIC")" = "600" ] &&
  [ "$(stat -f '%Lp' "$LARM_ADMIN_PRIVATE")" = "600" ] || {
  VALIDATION_ABORT_REASON="temporary administrative key permissions are unsafe"
  exit 1
}
if ! jq -e '.version == 1 and (.keys | length == 1)' "$LARM_ADMIN_PUBLIC" >/dev/null; then
  VALIDATION_ABORT_REASON="temporary administrative public key is invalid"
  exit 1
fi
if ! jq -e '.version == 1 and .key_id == "operator-validation-key-v1"' "$LARM_ADMIN_PRIVATE" >/dev/null; then
  VALIDATION_ABORT_REASON="temporary administrative private key is invalid"
  exit 1
fi

stage "7. Supervised configuration"
cat >"$LARM_SUPERVISED_CONFIG" <<EOF
server:
  host: "$LARM_HOST"
  port: $LARM_PORT
  lan:
    enabled: false
runtime:
  backend: "llamacpp"
  binary: "$LARM_BINARY"
  startup_timeout: "180s"
  shutdown_timeout: "30s"
lifecycle:
  mode: "supervisor"
  supervisor:
    owner_instance_id: "$LARM_OWNER_INSTANCE_ID"
    supervisor_id: "$LARM_SUPERVISOR_ID"
    store_id: "$LARM_STORE_ID"
    socket_path: "$LARM_SUPERVISOR_DIR/supervisor.sock"
    trust_manifest_path: "$LARM_SUPERVISOR_DIR/trust.json"
    connect_timeout: "5s"
    request_timeout: "10s"
    scope: "observed"
    executable_id: "llama-server"
    policy_version: "supervisor-policy-v1"
    working_directory: "$LARM_ROOT"
    environment: {}
scheduler:
  max_active_models: 1
  max_queue_size: 16
  lease_ttl: "10m"
  heartbeat_interval: "30s"
  max_lease_duration: "2h"
  idempotency_store: "$LARM_ROOT/supervised-idempotency.json"
capacity:
  shadow_mode: true
  system_margin_percent: 10
  gpu_margin_percent: 10
  admission:
    enabled: false
    on_insufficient: "wait"
    on_unknown: "allow"
    wait_timeout: "5m"
    reevaluation_interval: "2s"
    max_snapshot_age: "6s"
proxy:
  queue_wait_timeout: "5m"
  inference_timeout: "15m"
  backend_connect_timeout: "5s"
  stream_idle_timeout: "2m"
  inference_max_terminal_records: 1000
recovery:
  journal_path: "$LARM_JOURNAL"
  durability: "sync"
  max_records: 10000
admin:
  enabled: true
  socket_path: "$LARM_ADMIN_SOCKET"
  public_key_path: "$LARM_ADMIN_PUBLIC"
  allowed_uid: $LARM_UID
  audience: "larm-admin"
  capability_ttl: "5m"
models:
  "$LARM_MODEL_ID":
    path: "$LARM_MODEL"
    host: "$LARM_BACKEND_HOST"
    port: $LARM_BACKEND_PORT
    context: 8192
    batch: 512
    ubatch: 256
    gpu_layers: "all"
    device: "MTL0"
    cache_type_k: "q8_0"
    cache_type_v: "q8_0"
    parallel: 1
    flash_attn: "on"
    temperature: 0.8
    top_p: 0.95
    top_k: 64
    no_mmproj: true
    keep_alive: true
    time_alive: "0m"
    extra_args: []
EOF
run_with_timeout 60 "$LARM_ROOT/larm" config validate \
  --config "$LARM_SUPERVISED_CONFIG" --format json >"$LARM_ROOT/supervised-validate.json" || {
  show_file_on_error "$LARM_ROOT/supervised-validate.json"
  VALIDATION_ABORT_REASON="supervised configuration validation failed"
  exit 1
}
jq -e '.valid == true' "$LARM_ROOT/supervised-validate.json" >/dev/null || {
  VALIDATION_ABORT_REASON="supervised configuration was rejected"
  exit 1
}
run_with_timeout 30 "$LARM_ROOT/larm" config args \
  --config "$LARM_SUPERVISED_CONFIG" --model "$LARM_MODEL_ID" --format json \
  >"$LARM_ROOT/supervised-argument-vector.json" || {
  VALIDATION_ABORT_REASON="supervised argument vector failed"
  exit 1
}
jq -e --arg binary "$LARM_BINARY" --argjson expected "$LARM_ARGUMENT_VECTOR_JSON" '
  .executable == $binary and (([$binary] + .args) == $expected) and
  (all(.args[]; . != "--mtp" and . != "--no-mtp"))
' "$LARM_ROOT/supervised-argument-vector.json" >/dev/null || {
  VALIDATION_ABORT_REASON="supervised argument vector differs from legacy vector"
  exit 1
}

start_supervisor() {
  local label="$1"
  LARM_SUPERVISOR_LOG="$LARM_ROOT/${label}-supervisor.log"
  "$LARM_ROOT/larm-process-supervisor" serve --config "$LARM_SUPERVISOR_CONFIG" \
    >"$LARM_SUPERVISOR_LOG" 2>&1 &
  LARM_SUPERVISOR_PID=$!
  if ! wait_for_log "$LARM_SUPERVISOR_LOG" '"event":"serve"' 30; then
    cat "$LARM_SUPERVISOR_LOG" >&2
    return 1
  fi
  if [ ! -S "$LARM_SUPERVISOR_DIR/supervisor.sock" ]; then
    cat "$LARM_SUPERVISOR_LOG" >&2
    return 1
  fi
  kill -0 "$LARM_SUPERVISOR_PID" >/dev/null 2>&1
}

start_larm() {
  local label="$1"
  local require_backend="$2"
  LARM_LOG="$LARM_ROOT/${label}-larm.log"
  LARM_CONFIG="$LARM_SUPERVISED_CONFIG" "$LARM_ROOT/larm" \
    -config "$LARM_SUPERVISED_CONFIG" >"$LARM_LOG" 2>&1 &
  LARM_PID=$!
  if ! wait_for_log "$LARM_LOG" "LARM listening" 45; then
    cat "$LARM_LOG" >&2
    return 1
  fi
  if ! wait_for_http "$LARM_HTTP/health" 45; then
    cat "$LARM_LOG" >&2
    return 1
  fi
  if [ "$require_backend" = "yes" ] &&
    ! wait_for_http "$LARM_BACKEND_HTTP/health" 180; then
    cat "$LARM_LOG" >&2
    return 1
  fi
  kill -0 "$LARM_PID" >/dev/null 2>&1
}

stage "8. REAL-01"
scenario_begin REAL-01
if ! start_supervisor real01; then
  scenario_block "Supervisor did not start"
else
  if ! start_larm real01 yes; then
    scenario_block "normal startup did not become healthy"
  elif ! "$LARM_ROOT/larm" admin -socket "$LARM_ADMIN_SOCKET" -timeout 10s auth status \
    >"$LARM_ROOT/admin-status-real01.json" 2>"$LARM_ROOT/admin-status-real01.stderr"; then
    cat "$LARM_ROOT/admin-status-real01.stderr" >&2
    scenario_fail "administrative status failed"
  else
    if ! curl --silent --show-error --fail-with-body --max-time 900 \
      -D "$LARM_ROOT/real01.headers" -o "$LARM_ROOT/real01.response.json" \
      -w '%{http_code}\n' -X POST "$LARM_HTTP/v1/chat/completions" \
      -H 'Content-Type: application/json' \
      -d "{\"model\":\"$LARM_MODEL_ID\",\"messages\":[{\"role\":\"user\",\"content\":\"Responde exactamente OK.\"}],\"stream\":false}" \
      >"$LARM_ROOT/real01.http-status" 2>"$LARM_ROOT/real01.curl.stderr"; then
      show_file_on_error "$LARM_ROOT/real01.curl.stderr"
      scenario_block "REAL-01 inference request failed"
    elif ! grep -Fxq 200 "$LARM_ROOT/real01.http-status" ||
      ! jq -e '(.choices | length) > 0 and ((.choices[0].message.content // "") | length) > 0' "$LARM_ROOT/real01.response.json" >/dev/null; then
      scenario_fail "REAL-01 response was not a successful completion"
    else
      LARM_REQUEST_ID="$(awk 'BEGIN { IGNORECASE=1 } /^X-LARM-Request-ID:/ { gsub("\r", "", $2); print $2; exit }' "$LARM_ROOT/real01.headers")"
      if [ -z "$LARM_REQUEST_ID" ] || ! valid_request_id "$LARM_REQUEST_ID"; then
        scenario_fail "REAL-01 RequestID missing"
      elif ! curl_get "/api/v1/inferences/$LARM_REQUEST_ID" "$LARM_ROOT/real01-inference.json" ||
        ! jq -e --arg id "$LARM_REQUEST_ID" '.request_id == $id' "$LARM_ROOT/real01-inference.json" >/dev/null; then
        scenario_fail "REAL-01 inference registry correlation failed"
      elif ! curl_get "/api/v1/status" "$LARM_ROOT/real01-status.json" ||
        ! curl_get "/api/v1/processes" "$LARM_ROOT/real01-processes.json" ||
        ! curl_get "/api/v1/recovery/status" "$LARM_ROOT/real01-recovery.json"; then
        scenario_block "REAL-01 diagnostics could not be collected"
      elif ! LARM_AUTHORITY_EPOCH_BEFORE="$(jq -er '.authority_epoch | select(. > 0)' "$LARM_ROOT/real01-status.json")"; then
        scenario_fail "REAL-01 AuthorityEpoch missing"
      elif ! LARM_PROCESS_INSTANCE_ID="$(jq -er --arg model "$LARM_MODEL_ID" '[.[] | select(.model_id == $model and .pid > 0)] | last | .process_instance_id' "$LARM_ROOT/real01-processes.json")" ||
        ! LARM_BACKEND_PID="$(jq -er --arg id "$LARM_PROCESS_INSTANCE_ID" '.[] | select(.process_instance_id == $id) | .pid | select(. > 0)' "$LARM_ROOT/real01-processes.json")"; then
        scenario_fail "REAL-01 ProcessInstanceID or backend PID missing"
      elif ! jq -e '.state == "NORMAL" and .recovery_required == false and .admission_allowed == true and .pending_inference_count == 0 and .protected_lease_count == 0' "$LARM_ROOT/real01-recovery.json" >/dev/null ||
        ! kill -0 "$LARM_PID" >/dev/null 2>&1 ||
        ! kill -0 "$LARM_SUPERVISOR_PID" >/dev/null 2>&1 ||
        ! kill -0 "$LARM_BACKEND_PID" >/dev/null 2>&1; then
        scenario_fail "REAL-01 runtime, Recovery, or process liveness check failed"
      else
        scenario_pass "normal inference, registry correlation, and NORMAL Recovery verified"
      fi
    fi
  fi
fi
scenario_finish REAL-01
[ "$REAL01_STATUS" = "PASS" ] || exit 1

stage "9. REAL-02"
scenario_begin REAL-02
LARM_REAL02_PROCESS_ID="$LARM_PROCESS_INSTANCE_ID"
if ! safe_signal "$LARM_PID" "$LARM_ROOT/larm" TERM; then
  scenario_fail "refused SIGTERM because LARM identity was unsafe"
elif ! wait_for_dead "$LARM_PID" 60; then
  scenario_block "LARM did not stop after controlled SIGTERM"
else
  wait "$LARM_PID" >/dev/null 2>&1 || true
  if kill -0 "$LARM_BACKEND_PID" >/dev/null 2>&1; then
    scenario_fail "backend remained alive after LARM shutdown"
  elif ! jq -e --arg process "$LARM_REAL02_PROCESS_ID" '
    .clean_shutdown == true and
    any(.processes[];
      .process_instance_id == $process and
      .state == "TERMINATED_VERIFIED" and
      .termination_status == "TERMINATED_VERIFIED" and
      .process_identity_status == "VERIFIED" and
      .ownership_status == "OWNED_VERIFIED" and
      .physical_evidence_state == "PHYSICAL_TERMINATION_ATTESTED" and
      .acceptance_state == "PROCESS_TERMINATION_VERIFIED" and
      .integrity_state == "INTEGRITY_KNOWN" and
      (.termination_evidence_id as $evidence |
        any(.evidence[];
          .evidence_id == $evidence and
          .process_instance_id == $process and
          .subject_id == $process and
          .type == "PROCESS_TERMINATION_VERIFIED" and
          .result == "SUCCESS" and
          .process_absent == true and
          .process_identity_verified == true))
    )
  ' "$LARM_JOURNAL" >/dev/null; then
    scenario_fail "REAL-02 physical evidence or EvidenceID correlation failed"
  else
    if ! LARM_REAL02_EVIDENCE_ID="$(jq -er --arg process "$LARM_REAL02_PROCESS_ID" '.processes[] | select(.process_instance_id == $process) | .termination_evidence_id' "$LARM_JOURNAL")"; then
      scenario_fail "REAL-02 termination EvidenceID could not be extracted"
    elif ! safe_signal "$LARM_SUPERVISOR_PID" "$LARM_ROOT/larm-process-supervisor" TERM ||
      ! wait_for_dead "$LARM_SUPERVISOR_PID" 30; then
      scenario_block "Supervisor did not stop after controlled SIGTERM"
    elif [ -e "$LARM_SUPERVISOR_DIR/supervisor.sock" ]; then
      scenario_fail "Supervisor socket remained after shutdown"
    else
      wait "$LARM_SUPERVISOR_PID" >/dev/null 2>&1 || true
      scenario_pass "controlled shutdown and correlated physical termination evidence verified"
    fi
  fi
fi
scenario_finish REAL-02
[ "$REAL02_STATUS" = "PASS" ] || exit 1

stage "10. REAL-03"
scenario_begin REAL-03
if ! start_supervisor real03; then
  scenario_block "Supervisor did not restart for REAL-03"
elif ! start_larm real03 yes; then
  scenario_block "normal startup before REAL-03 did not become healthy"
elif ! curl_get "/api/v1/recovery/status" "$LARM_ROOT/real03-pre-recovery.json"; then
  scenario_block "pre-REAL-03 Recovery query failed"
elif ! jq -e '.state == "NORMAL" and .recovery_required == false' "$LARM_ROOT/real03-pre-recovery.json" >/dev/null; then
  scenario_fail "pre-REAL-03 Recovery was not NORMAL"
else
  curl --silent --show-error --no-buffer --max-time 900 \
    -D "$LARM_ROOT/real03-stream.headers" -o "$LARM_ROOT/real03-stream.body" \
    -X POST "$LARM_HTTP/v1/chat/completions" \
    -H 'Content-Type: application/json' \
    -d "{\"model\":\"$LARM_MODEL_ID\",\"messages\":[{\"role\":\"user\",\"content\":\"Escribe una respuesta muy larga y determinista, con una línea numerada por cada número del 1 al 10000. No resumas y continúa hasta completar la tarea.\"}],\"stream\":true}" \
    >"$LARM_ROOT/real03-stream.curl.stdout" 2>"$LARM_ROOT/real03-stream.curl.stderr" &
  LARM_STREAM_PID=$!
  LARM_STREAM_REQUEST_ID=""
  LARM_REAL03_PROCESS_ID="$(curl_get "/api/v1/processes" "$LARM_ROOT/real03-processes-start.json" &&
    jq -er --arg model "$LARM_MODEL_ID" '[.[] | select(.model_id == $model and .pid > 0)] | last | .process_instance_id' "$LARM_ROOT/real03-processes-start.json")" || true
  LARM_REAL03_BACKEND_PID="$(jq -er --arg id "$LARM_REAL03_PROCESS_ID" '.[] | select(.process_instance_id == $id) | .pid | select(. > 0)' "$LARM_ROOT/real03-processes-start.json" 2>/dev/null)" || true
  if [ -z "$LARM_REAL03_PROCESS_ID" ] || [ -z "$LARM_REAL03_BACKEND_PID" ]; then
    scenario_fail "REAL-03 ProcessInstanceID or backend PID missing before stream"
  else
    real03_activity="0"
    for i in $(seq 1 200); do
      LARM_STREAM_REQUEST_ID="$(awk 'BEGIN { IGNORECASE=1 } /^X-LARM-Request-ID:/ { gsub("\r", "", $2); print $2; exit }' "$LARM_ROOT/real03-stream.headers" 2>/dev/null || true)"
      if [ -n "$LARM_STREAM_REQUEST_ID" ] && valid_request_id "$LARM_STREAM_REQUEST_ID"; then
        printf '%s\n' "$LARM_STREAM_REQUEST_ID" >"$LARM_ROOT/real03-request-id.txt"
        curl_get "/api/v1/inferences/$LARM_STREAM_REQUEST_ID" "$LARM_ROOT/real03-inference-poll.json" >>"$LARM_ROOT/real03-poll-errors.log" 2>&1 || true
        curl_get "/api/v1/leases/$(jq -r '.lease_id // empty' "$LARM_ROOT/real03-inference-poll.json" 2>/dev/null)" "$LARM_ROOT/real03-lease-poll.json" >>"$LARM_ROOT/real03-poll-errors.log" 2>&1 || true
        if jq -e --arg id "$LARM_STREAM_REQUEST_ID" --arg model "$LARM_MODEL_ID" --arg process "$LARM_REAL03_PROCESS_ID" '
          .request_id == $id and .model_id == $model and .stream == true and
          .lease_id != "" and .admission_state == "ACCEPTED" and
          .process_assignment == "ASSIGNED" and .process_instance_id == $process and
          .transport_state == "HEADERS_RECEIVED" and
          .semantic_state == "NOT_EVALUATED" and
          (.sse != null and .sse.headers_received == true and
           .sse.first_chunk == true and .sse.chunk_count > 0 and
           .sse.client_disconnected == false and .sse.eof == false)
        ' "$LARM_ROOT/real03-inference-poll.json" >/dev/null &&
          jq -e --arg lease "$(jq -r '.lease_id' "$LARM_ROOT/real03-inference-poll.json")" --arg model "$LARM_MODEL_ID" '.lease_id == $lease and .model == $model and .state == "ACTIVE"' "$LARM_ROOT/real03-lease-poll.json" >/dev/null &&
          kill -0 "$LARM_STREAM_PID" >/dev/null 2>&1; then
          real03_activity="1"
          break
        fi
        if jq -e '.transport_state == "COMPLETED" or .transport_state == "FAILED" or .transport_state == "UNKNOWN" or .semantic_state == "SUCCEEDED" or .semantic_state == "FAILED" or .semantic_state == "TRUNCATED" or (.sse != null and (.sse.eof == true or .sse.truncated == true or .sse.client_disconnected == true))' "$LARM_ROOT/real03-inference-poll.json" >/dev/null 2>&1; then
          break
        fi
      fi
      if ! kill -0 "$LARM_STREAM_PID" >/dev/null 2>&1; then
        break
      fi
      sleep 0.1
    done
    if [ "$real03_activity" != "1" ]; then
      show_file_on_error "$LARM_ROOT/real03-stream.curl.stderr"
      show_file_on_error "$LARM_ROOT/real03-poll-errors.log"
      scenario_block "REAL-03 inference ended or never proved RequestID, SSE activity, active Registry state, active lease, and active streaming client"
    else
      curl_get "/api/v1/inferences/$LARM_STREAM_REQUEST_ID" "$LARM_ROOT/real03-inference-before-kill.json" &&
        curl_get "/api/v1/leases/$(jq -r '.lease_id' "$LARM_ROOT/real03-inference-before-kill.json")" "$LARM_ROOT/real03-lease-before-kill.json" &&
        curl_get "/api/v1/processes" "$LARM_ROOT/real03-processes-before-kill.json" || true
      if ! jq -e --arg id "$LARM_STREAM_REQUEST_ID" --arg model "$LARM_MODEL_ID" --arg process "$LARM_REAL03_PROCESS_ID" '
        .request_id == $id and .model_id == $model and .stream == true and
        .admission_state == "ACCEPTED" and .process_assignment == "ASSIGNED" and
        .process_instance_id == $process and .transport_state == "HEADERS_RECEIVED" and
        .semantic_state == "NOT_EVALUATED" and
        (.sse != null and .sse.headers_received and .sse.first_chunk and .sse.chunk_count > 0 and
         (.sse.eof | not) and (.sse.client_disconnected | not))
      ' "$LARM_ROOT/real03-inference-before-kill.json" >/dev/null ||
        ! jq -e --arg lease "$(jq -r '.lease_id' "$LARM_ROOT/real03-inference-before-kill.json")" --arg model "$LARM_MODEL_ID" '.lease_id == $lease and .model == $model and .state == "ACTIVE"' "$LARM_ROOT/real03-lease-before-kill.json" >/dev/null ||
        ! kill -0 "$LARM_STREAM_PID" >/dev/null 2>&1 ||
        ! jq -e --arg process "$LARM_REAL03_PROCESS_ID" '[.[] | select(.process_instance_id == $process and .state == "READY" and .ownership_status == "OWNED_VERIFIED")] | length == 1' "$LARM_ROOT/real03-processes-before-kill.json" >/dev/null; then
        scenario_block "REAL-03 inference ended before SIGKILL; result is BLOCKED"
      elif ! curl_get "/api/v1/status" "$LARM_ROOT/real03-status-before-sigkill.json" ||
        ! LARM_REAL03_EPOCH_BEFORE_SIGKILL="$(jq -er '.authority_epoch | select(. > 0)' "$LARM_ROOT/real03-status-before-sigkill.json")"; then
        scenario_fail "AuthorityEpoch could not be captured immediately before SIGKILL"
      elif ! kill -0 "$LARM_STREAM_PID" >/dev/null 2>&1 ||
        ! safe_signal "$LARM_PID" "$LARM_ROOT/larm" KILL; then
        scenario_block "streaming client or LARM identity was not safe immediately before SIGKILL"
      elif ! wait_for_dead "$LARM_PID" 20; then
        scenario_block "LARM did not die after SIGKILL"
      else
        wait "$LARM_PID" >/dev/null 2>&1 || true
        wait_for_dead "$LARM_STREAM_PID" 30 || {
          safe_signal "$LARM_STREAM_PID" "curl" TERM >/dev/null 2>&1 || true
          wait "$LARM_STREAM_PID" >/dev/null 2>&1 || true
        }
        if ! kill -0 "$LARM_SUPERVISOR_PID" >/dev/null 2>&1 ||
          ! kill -0 "$LARM_REAL03_BACKEND_PID" >/dev/null 2>&1 ||
          ! wait_for_http "$LARM_BACKEND_HTTP/health" 30; then
          scenario_fail "Supervisor or backend did not survive LARM SIGKILL"
        elif curl --silent --show-error --max-time 3 "$LARM_HTTP/health" >/dev/null 2>&1; then
          scenario_fail "LARM remained healthy after SIGKILL"
        elif ! start_larm real03-restart no; then
          scenario_block "Recovery startup did not expose LARM health"
        elif ! curl_get "/api/v1/status" "$LARM_ROOT/real03-restart-status.json" ||
          ! curl_get "/api/v1/recovery/status" "$LARM_ROOT/real03-restart-recovery.json"; then
          scenario_block "Recovery diagnostics could not be queried after restart"
        elif ! LARM_REAL03_EPOCH_AFTER_RESTART="$(jq -er --argjson previous "$LARM_REAL03_EPOCH_BEFORE_SIGKILL" '.authority_epoch | select(. > $previous)' "$LARM_ROOT/real03-restart-status.json")"; then
          scenario_fail "AuthorityEpoch did not increase after Recovery startup"
        elif ! jq -e '.lifecycle_mode == "supervisor" and .supervisor_availability == "READY" and .recovery_required == true' "$LARM_ROOT/real03-restart-status.json" >/dev/null ||
          ! jq -e '.state == "RECOVERY_REQUIRED" and .recovery_required == true and .admission_allowed == false' "$LARM_ROOT/real03-restart-recovery.json" >/dev/null; then
          scenario_fail "Recovery startup state was not RECOVERY_REQUIRED"
        elif ! curl_get "/api/v1/processes/$LARM_REAL03_PROCESS_ID" "$LARM_ROOT/real03-process-before-reconciliation.json"; then
          scenario_block "pre-reconciliation process query failed"
        elif ! jq -e --arg id "$LARM_REAL03_PROCESS_ID" '.process_instance_id == $id and .state == "RECOVERY_REQUIRED" and .process_identity_status == "VERIFIED" and .ownership_status == "UNKNOWN" and .pid > 0 and .pgid > 0 and (.start_identity | length) > 0 and (.registration_id | length) > 0 and (.supervisor_id | length) > 0 and (.supervisor_instance_id | length) > 0 and .authority_epoch > 0' "$LARM_ROOT/real03-process-before-reconciliation.json" >/dev/null; then
          scenario_fail "pre-reconciliation process identity was not verified"
        else
          curl_get "/api/v1/recovery/incidents" "$LARM_ROOT/real03-incidents.json" || true
          LARM_INCIDENT_ID="$(jq -er '[.[] | select(.status == "READY_FOR_REVIEW" and (.recovery_plan_id | type == "string" and length > 0))] | first | .incident_id' "$LARM_ROOT/real03-incidents.json" 2>/dev/null)" || true
          LARM_PLAN_ID="$(jq -er --arg incident "$LARM_INCIDENT_ID" '.[] | select(.incident_id == $incident) | .recovery_plan_id' "$LARM_ROOT/real03-incidents.json" 2>/dev/null)" || true
          if [ -z "$LARM_INCIDENT_ID" ] || [ -z "$LARM_PLAN_ID" ]; then
            scenario_block "no READY_FOR_REVIEW Recovery incident and plan were available"
          elif ! curl_get "/api/v1/recovery/incidents/$LARM_INCIDENT_ID" "$LARM_ROOT/real03-incident.json" ||
            ! curl_get "/api/v1/recovery/incidents/$LARM_INCIDENT_ID/plan" "$LARM_ROOT/real03-plan.json" ||
            ! jq -e --arg incident "$LARM_INCIDENT_ID" --arg plan "$LARM_PLAN_ID" --arg process "$LARM_REAL03_PROCESS_ID" '.incident_id == $incident and .plan_id == $plan and .safety_classification == "SAFE_TO_RESOLVE" and ((.process_instance_ids | index($process)) != null)' "$LARM_ROOT/real03-plan.json" >/dev/null; then
            scenario_block "Recovery incident or plan was not SAFE_TO_RESOLVE"
          elif ! "$LARM_ROOT/larm" admin -socket "$LARM_ADMIN_SOCKET" -private-key "$LARM_ADMIN_PRIVATE" -out "$LARM_CAPABILITY" -capability-ttl 5m -timeout 15s auth issue "$LARM_INCIDENT_ID" "$LARM_PLAN_ID" >"$LARM_ROOT/real03-capability-issue.json" 2>"$LARM_ROOT/real03-capability-issue.stderr"; then
            cat "$LARM_ROOT/real03-capability-issue.stderr" >&2
            scenario_block "administrative capability issuance was rejected"
          elif ! "$LARM_ROOT/larm" admin -socket "$LARM_ADMIN_SOCKET" -capability-file "$LARM_CAPABILITY" -timeout 30s recovery execute >"$LARM_ROOT/real03-reconciliation.json" 2>"$LARM_ROOT/real03-reconciliation.stderr"; then
            cat "$LARM_ROOT/real03-reconciliation.stderr" >&2
            scenario_block "authorized Recovery reconciliation was rejected"
          elif ! jq -e '.result == "RECONCILED"' "$LARM_ROOT/real03-reconciliation.json" >/dev/null; then
            scenario_fail "Recovery reconciliation did not report RECONCILED"
          elif ! curl_get "/api/v1/processes/$LARM_REAL03_PROCESS_ID" "$LARM_ROOT/real03-process-after-reconciliation.json" ||
            ! curl_get "/api/v1/recovery/status" "$LARM_ROOT/real03-recovery-after-reconciliation.json" ||
            ! curl_get "/api/v1/recovery/leases" "$LARM_ROOT/real03-leases-after-reconciliation.json" ||
            ! curl_get "/api/v1/recovery/audit" "$LARM_ROOT/real03-audit.json" ||
            ! curl_get "/api/v1/inferences/$LARM_STREAM_REQUEST_ID" "$LARM_ROOT/real03-inference-after-reconciliation.json"; then
            scenario_block "post-reconciliation evidence query failed"
          elif ! jq -e --arg id "$LARM_REAL03_PROCESS_ID" '
            .process_instance_id == $id and .state == "TERMINATED_VERIFIED" and
            .termination_status == "TERMINATED_VERIFIED" and
            .process_identity_status == "VERIFIED" and .ownership_status == "OWNED_VERIFIED" and
            .physical_evidence_state == "PHYSICAL_TERMINATION_ATTESTED" and
            .acceptance_state == "PROCESS_TERMINATION_VERIFIED" and .integrity_state == "INTEGRITY_KNOWN" and
            (.termination_evidence_id | length) > 0 and
            (.termination_evidence_id as $evidence |
              any(.evidence[];
                .evidence_id == $evidence and
                .process_instance_id == $id and .subject_id == $id and
                .type == "PROCESS_TERMINATION_VERIFIED" and .result == "SUCCESS" and
                .process_absent == true and .process_identity_verified == true))
          ' "$LARM_ROOT/real03-process-after-reconciliation.json" >/dev/null; then
            scenario_fail "REAL-03 EvidenceID did not correlate with ProcessInstanceID"
          elif ! jq -e '.state == "NORMAL" and .recovery_required == false and .admission_allowed == true and .pending_inference_count == 0 and .protected_lease_count == 0' "$LARM_ROOT/real03-recovery-after-reconciliation.json" >/dev/null ||
            ! jq -e 'all(.[]; .protected == false and .recovery_state == "NORMAL")' "$LARM_ROOT/real03-leases-after-reconciliation.json" >/dev/null ||
            ! jq -e 'any(.[]; .action == "RECONCILIATION_COMPLETED" and .result == "RECONCILED")' "$LARM_ROOT/real03-audit.json" >/dev/null; then
            scenario_fail "Recovery NORMAL, protected leases, or audit completion check failed"
          else
            LARM_REAL03_EVIDENCE_ID="$(jq -er '.termination_evidence_id' "$LARM_ROOT/real03-process-after-reconciliation.json")"
            LARM_INTERRUPTED_SEMANTIC_STATE="$(jq -er '.semantic_state' "$LARM_ROOT/real03-inference-after-reconciliation.json")"
            LARM_PROTECTED_LEASES="$(jq -c '[.[] | select(.protected == true)]' "$LARM_ROOT/real03-leases-after-reconciliation.json")"
            if [ "$LARM_INTERRUPTED_SEMANTIC_STATE" != "UNKNOWN" ]; then
              scenario_fail "interrupted inference semantic_state was ${LARM_INTERRUPTED_SEMANTIC_STATE}; UNKNOWN was required"
            elif kill -0 "$LARM_REAL03_BACKEND_PID" >/dev/null 2>&1; then
              scenario_fail "backend survived authorized Recovery reconciliation"
            else
              scenario_pass "active streaming inference, epoch transition, correlated evidence, Recovery, and UNKNOWN semantics verified"
            fi
          fi
        fi
      fi
    fi
  fi
fi
scenario_finish REAL-03
[ "$REAL03_STATUS" = "PASS" ] || exit 1

stage "11. REAL-04"
scenario_begin REAL-04
if ! jq -e '.state == "NORMAL" and .recovery_required == false' "$LARM_ROOT/real03-recovery-after-reconciliation.json" >/dev/null; then
  scenario_block "REAL-04 admission was attempted without Recovery NORMAL"
elif ! curl --silent --show-error --fail-with-body --max-time 900 \
  -D "$LARM_ROOT/real04.headers" -o "$LARM_ROOT/real04.response.json" \
  -w '%{http_code}\n' -X POST "$LARM_HTTP/v1/chat/completions" \
  -H 'Content-Type: application/json' \
  -d "{\"model\":\"$LARM_MODEL_ID\",\"messages\":[{\"role\":\"user\",\"content\":\"Responde exactamente RECOVERED.\"}],\"stream\":false}" \
  >"$LARM_ROOT/real04.http-status" 2>"$LARM_ROOT/real04.curl.stderr"; then
  show_file_on_error "$LARM_ROOT/real04.curl.stderr"
  scenario_block "REAL-04 inference request failed"
else
  LARM_REAL04_REQUEST_ID="$(awk 'BEGIN { IGNORECASE=1 } /^X-LARM-Request-ID:/ { gsub("\r", "", $2); print $2; exit }' "$LARM_ROOT/real04.headers")"
  if ! grep -Fxq 200 "$LARM_ROOT/real04.http-status" ||
    ! jq -e '(.choices | length) > 0 and ((.choices[0].message.content // "") | length) > 0' "$LARM_ROOT/real04.response.json" >/dev/null ||
    [ -z "$LARM_REAL04_REQUEST_ID" ] ||
    ! valid_request_id "$LARM_REAL04_REQUEST_ID" ||
    ! curl_get "/api/v1/inferences/$LARM_REAL04_REQUEST_ID" "$LARM_ROOT/real04-inference.json" ||
    ! jq -e --arg id "$LARM_REAL04_REQUEST_ID" '.request_id == $id and .semantic_state == "SUCCEEDED"' "$LARM_ROOT/real04-inference.json" >/dev/null; then
    scenario_fail "REAL-04 response, RequestID, or semantic SUCCEEDED check failed"
  else
    scenario_pass "new inference admitted after Recovery NORMAL"
  fi
fi
scenario_finish REAL-04

stage "12. Shutdown and cleanup verification"
SCENARIO_STARTED_AT="$(date +%s)"
if curl_get "/api/v1/processes" "$LARM_ROOT/final-processes-before-shutdown.json"; then
  LARM_FINAL_PROCESS_ID="$(jq -er --arg model "$LARM_MODEL_ID" '[.[] | select(.model_id == $model and .pid > 0)] | last | .process_instance_id' "$LARM_ROOT/final-processes-before-shutdown.json" 2>/dev/null)" || LARM_FINAL_PROCESS_ID=""
  LARM_FINAL_BACKEND_PID="$(jq -er --arg id "$LARM_FINAL_PROCESS_ID" '.[] | select(.process_instance_id == $id) | .pid | select(. > 0)' "$LARM_ROOT/final-processes-before-shutdown.json" 2>/dev/null)" || LARM_FINAL_BACKEND_PID=""
fi
if [ "$REAL04_STATUS" = "PASS" ] && [ -n "$LARM_FINAL_PROCESS_ID" ] &&
  safe_signal "$LARM_PID" "$LARM_ROOT/larm" TERM &&
  wait_for_dead "$LARM_PID" 60; then
  wait "$LARM_PID" >/dev/null 2>&1 || true
  if [ -n "$LARM_FINAL_BACKEND_PID" ] && kill -0 "$LARM_FINAL_BACKEND_PID" >/dev/null 2>&1; then
    FINAL_SHUTDOWN_STATUS="FAIL"
    FINAL_SHUTDOWN_REASON="final backend remained alive"
  elif ! jq -e --arg process "$LARM_FINAL_PROCESS_ID" '
    .clean_shutdown == true and
    any(.processes[];
      .process_instance_id == $process and .state == "TERMINATED_VERIFIED" and
      .termination_evidence_id != null and .acceptance_state == "PROCESS_TERMINATION_VERIFIED" and
      (.termination_evidence_id as $evidence |
        any(.evidence[]; .evidence_id == $evidence and .process_instance_id == $process and .subject_id == $process))
    )
  ' "$LARM_JOURNAL" >/dev/null; then
    FINAL_SHUTDOWN_STATUS="FAIL"
    FINAL_SHUTDOWN_REASON="final journal evidence or correlation check failed"
  elif ! safe_signal "$LARM_SUPERVISOR_PID" "$LARM_ROOT/larm-process-supervisor" TERM ||
    ! wait_for_dead "$LARM_SUPERVISOR_PID" 30; then
    FINAL_SHUTDOWN_STATUS="BLOCKED"
    FINAL_SHUTDOWN_REASON="Supervisor did not stop safely"
  elif [ -e "$LARM_SUPERVISOR_DIR/supervisor.sock" ] || [ -e "$LARM_ADMIN_SOCKET" ]; then
    FINAL_SHUTDOWN_STATUS="FAIL"
    FINAL_SHUTDOWN_REASON="shutdown sockets remained"
  else
    wait "$LARM_SUPERVISOR_PID" >/dev/null 2>&1 || true
    FINAL_SHUTDOWN_STATUS="PASS"
    FINAL_SHUTDOWN_REASON="captured LARM and Supervisor stopped; evidence and sockets verified"
  fi
else
  FINAL_SHUTDOWN_STATUS="BLOCKED"
  FINAL_SHUTDOWN_REASON="REAL-04 failed or final process identity was unavailable"
fi
FINAL_SHUTDOWN_DURATION="$(( $(date +%s) - SCENARIO_STARTED_AT ))s"
log "shutdown=$FINAL_SHUTDOWN_STATUS duration=$FINAL_SHUTDOWN_DURATION"

CURRENT_STAGE="final report"
exit 0
