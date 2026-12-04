# LARM-006.6.V2.3.6 — Validación operativa macOS arm64

Este procedimiento es opt-in y usa exclusivamente archivos bajo un directorio
temporal nuevo. No copia, edita ni elimina journals, stores o configuraciones
productivas. `REAL-05` (dos GGUF) queda diferido a V3. Linux amd64 queda
diferido y no bloquea esta validación.

La versión ejecutable y reutilizable de este procedimiento es
`scripts/validate-supervisor-runtime-macos.sh`. No contiene rutas personales,
no elimina la raíz de evidencia y acepta todos los parámetros operativos:

```bash
./scripts/validate-supervisor-runtime-macos.sh \
  --binary /ruta/absoluta/a/llama-server \
  --model /ruta/absoluta/al/modelo.gguf \
  --model-id gemma-4-E4B \
  --port 18090 \
  --backend-port 18060
```

El script genera `validation-report.md` bajo su raíz temporal. El operador debe
conservar esa raíz. `bash -n` y `--help` son las comprobaciones mínimas de
instalación; REAL-01 a REAL-04 requieren la ejecución opt-in con GGUF del
operador.

Los comandos siguientes no contienen valores pendientes: las variables se
calculan en los pasos anteriores y se comprueban antes de usarse. Ejecutar todo
desde la raíz del checkout:

```bash
cd /Users/odin/Projects/AI/local-ai-runtime-manager
set -euo pipefail
umask 077

export LARM_BINARY=/Users/odin/AI/runtime/bin/llama-server
export LARM_MODEL=/Users/odin/Projects/AI/local-ai-runtime-manager/models/GEMMA-4EB/gemma-4-E4B_q4_0-it.gguf
export LARM_MODEL_ID=gemma-4-E4B
export LARM_HOST=127.0.0.1
export LARM_PORT=18090
export LARM_BACKEND_HOST=127.0.0.1
export LARM_BACKEND_PORT=18060
export LARM_SUPERVISOR_ID=00000000-0000-4000-8000-000000000236
export LARM_UID="$(id -u)"

export LARM_ROOT="$(mktemp -d -t larm-006.6-v2.3.6.)"
chmod 700 "$LARM_ROOT"
export LARM_SUPERVISOR_DIR="$LARM_ROOT/supervisor"
mkdir -m 700 "$LARM_SUPERVISOR_DIR"
export LARM_HTTP="http://${LARM_HOST}:${LARM_PORT}"
export LARM_BACKEND_HTTP="http://${LARM_BACKEND_HOST}:${LARM_BACKEND_PORT}"
export LARM_JOURNAL="$LARM_ROOT/larm-recovery.json"
export LARM_LEGACY_CONFIG="$LARM_ROOT/legacy.yaml"
export LARM_SUPERVISED_CONFIG="$LARM_ROOT/supervised.yaml"
export LARM_SUPERVISOR_CONFIG="$LARM_ROOT/supervisor.yaml"
export LARM_ARGS_JSON="$LARM_ROOT/argument-vector.json"
export LARM_SUPERVISED_ARGS_JSON="$LARM_ROOT/supervised-argument-vector.json"
export LARM_ADMIN_SOCKET="$LARM_ROOT/admin.sock"
export LARM_ADMIN_PUBLIC="$LARM_ROOT/admin-public-keys.json"
export LARM_ADMIN_PRIVATE="$LARM_ROOT/admin-private-key.json"
export LARM_CAPABILITY="$LARM_ROOT/recovery-capability.json"

printf 'Evidence root: %s\n' "$LARM_ROOT"
```

El directorio `$LARM_ROOT` debe conservarse hasta terminar la revisión de
evidencia. No ejecutar `rm -rf`, `scripts/cleanup.sh` ni comandos equivalentes.

## 1. Preflight del binario, GGUF y puertos

```bash
for command in go jq curl shasum lsof; do
  command -v "$command" >/dev/null 2>&1 || {
    echo "BLOCKED: falta el comando requerido: $command" >&2
    exit 1
  }
done

test "$(uname -s)" = Darwin || {
  echo "BLOCKED: esta validación requiere macOS" >&2
  exit 1
}
test "$(uname -m)" = arm64 || {
  echo "BLOCKED: esta validación requiere macOS arm64" >&2
  exit 1
}
test -f go.mod
test -x "$LARM_BINARY" || {
  echo "BLOCKED: llama-server no es ejecutable: $LARM_BINARY" >&2
  exit 1
}
test -f "$LARM_MODEL" || {
  echo "BLOCKED: GGUF inexistente: $LARM_MODEL" >&2
  exit 1
}

for port in "$LARM_PORT" "$LARM_BACKEND_PORT"; do
  if lsof -nP -iTCP:"$port" -sTCP:LISTEN >/dev/null 2>&1; then
    echo "BLOCKED: el puerto TCP $port ya está en uso" >&2
    lsof -nP -iTCP:"$port" -sTCP:LISTEN >&2
    exit 1
  fi
done

"$LARM_BINARY" --version >"$LARM_ROOT/llama-server-version.txt" 2>&1 || {
  echo "BLOCKED: llama-server --version falló" >&2
  exit 1
}
stat -f '%Sp %Su:%Sg %z %N' "$LARM_BINARY" "$LARM_MODEL" \
  >"$LARM_ROOT/input-files.txt"
```

## 2. Helpers de timeout y compilación temporal

macOS no incluye el comando GNU `timeout`. Estos helpers ejecutan cada proceso
con un deadline explícito y solo señalizan el PID que ellos mismos capturaron:

```bash
run_with_timeout() {
  local seconds="$1"
  shift
  "$@" &
  local child=$!
  local i
  for ((i=0; i<seconds; i++)); do
    if ! kill -0 "$child" >/dev/null 2>&1; then
      local rc=0
      wait "$child" || rc=$?
      return "$rc"
    fi
    sleep 1
  done
  echo "TIMEOUT after ${seconds}s: $*" >&2
  kill -TERM "$child" >/dev/null 2>&1 || true
  sleep 2
  kill -0 "$child" >/dev/null 2>&1 && kill -KILL "$child" >/dev/null 2>&1 || true
  wait "$child" >/dev/null 2>&1 || true
  return 124
}

wait_for_dead() {
  local pid="$1"
  local seconds="$2"
  local i
  for ((i=0; i<seconds*10; i++)); do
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
  for ((i=0; i<seconds*10; i++)); do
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
  for ((i=0; i<seconds*10; i++)); do
    if grep -Fq "$text" "$file" 2>/dev/null; then
      return 0
    fi
    sleep 0.1
  done
  return 1
}

run_with_timeout 180 go build -o "$LARM_ROOT/larm" ./cmd/larm
run_with_timeout 180 go build -o "$LARM_ROOT/larm-process-supervisor" ./cmd/larm-process-supervisor
test -x "$LARM_ROOT/larm"
test -x "$LARM_ROOT/larm-process-supervisor"
"$LARM_ROOT/larm-process-supervisor" version \
  >"$LARM_ROOT/supervisor-version.txt" 2>&1
```

## 3. YAML legacy temporal y bootstrap del OwnerInstanceID

El bootstrap es legacy y tiene `keep_alive: false` para no iniciar el GGUF.
Todos los parámetros que afectan a `backend.Args` son ya los de la validación
supervisada; por tanto permite obtener el `ArgumentVector` exacto sin ejecutar
inferencia.

```bash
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

run_with_timeout 60 "$LARM_ROOT/larm" config validate \
  --config "$LARM_LEGACY_CONFIG" --format json \
  >"$LARM_ROOT/legacy-validate.json"
jq -e '.valid == true' "$LARM_ROOT/legacy-validate.json" >/dev/null

export LARM_BOOTSTRAP_LOG="$LARM_ROOT/bootstrap-larm.log"
LARM_CONFIG="$LARM_LEGACY_CONFIG" "$LARM_ROOT/larm" \
  -config "$LARM_LEGACY_CONFIG" >"$LARM_BOOTSTRAP_LOG" 2>&1 &
export LARM_BOOTSTRAP_PID=$!
wait_for_log "$LARM_BOOTSTRAP_LOG" "LARM listening" 30 || {
  cat "$LARM_BOOTSTRAP_LOG" >&2
  echo "BLOCKED: bootstrap legacy no inició a tiempo" >&2
  exit 1
}
kill -0 "$LARM_BOOTSTRAP_PID" >/dev/null 2>&1
kill -TERM "$LARM_BOOTSTRAP_PID"
wait_for_dead "$LARM_BOOTSTRAP_PID" 45 || {
  echo "BLOCKED: bootstrap legacy no terminó en 45s" >&2
  exit 1
}
wait "$LARM_BOOTSTRAP_PID"

test -f "$LARM_JOURNAL"
export LARM_OWNER_INSTANCE_ID="$(
  jq -er '.larm_instance_id | select(type == "string" and length > 0)' "$LARM_JOURNAL"
)"
jq -e '.clean_shutdown == true' "$LARM_JOURNAL" >/dev/null
printf 'OwnerInstanceID=%s\n' "$LARM_OWNER_INSTANCE_ID" \
  | tee "$LARM_ROOT/owner-instance-id.txt"
```

## 4. SHA-256 y `ArgumentVector` exacto

El digest usa el formato que valida `supervisorcontract` (`sha256:` más 64
hexadecimales minúsculos). `config args` no ejecuta el backend.

```bash
export LARM_BACKEND_SHA256="$(
  shasum -a 256 "$LARM_BINARY" | awk '{print "sha256:" $1}'
)"
[[ "$LARM_BACKEND_SHA256" =~ ^sha256:[0-9a-f]{64}$ ]] || {
  echo "BLOCKED: digest SHA-256 inválido: $LARM_BACKEND_SHA256" >&2
  exit 1
}
test "$(shasum -a 256 "$LARM_BINARY" | awk '{print "sha256:" $1}')" \
  = "$LARM_BACKEND_SHA256"

run_with_timeout 30 "$LARM_ROOT/larm" config args \
  --config "$LARM_LEGACY_CONFIG" --model "$LARM_MODEL_ID" --format json \
  >"$LARM_ARGS_JSON"
jq -e --arg binary "$LARM_BINARY" '
  .executable == $binary and
  (.args | type == "array" and length > 0) and
  (all(.args[]; . != "--mtp" and . != "--no-mtp"))
' "$LARM_ARGS_JSON" >/dev/null
jq -e 'any(.args[]; . == "--no-mmproj")' "$LARM_ARGS_JSON" >/dev/null
export LARM_ARGUMENT_VECTOR_JSON="$(
  jq -ce --arg binary "$LARM_BINARY" '[ $binary ] + .args' "$LARM_ARGS_JSON"
)"
printf '%s\n' "$LARM_ARGUMENT_VECTOR_JSON" \
  >"$LARM_ROOT/argument-vector.resolved.json"
```

La comprobación anterior debe mostrar `--no-mmproj` y no debe mostrar
`--mmproj`, `--mmproj-auto`, `--mtp` ni `--no-mtp`. El flag
`--no-mmproj` es la orden explícita de no usar mmproj; no se configura MTP.

## 5. YAML completo del Supervisor, provisioning y StoreID

La allowlist ata simultáneamente ID, path, digest y vector ordenado. El
`working_directory` del Runtime también queda allowlisted. El Supervisor se
provisiona una sola vez; `init` rechaza paths existentes.

```bash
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
  --config "$LARM_SUPERVISOR_CONFIG" \
  >"$LARM_ROOT/supervisor-validate.txt"
grep -Fxq valid "$LARM_ROOT/supervisor-validate.txt"

run_with_timeout 60 "$LARM_ROOT/larm-process-supervisor" init \
  --config "$LARM_SUPERVISOR_CONFIG" \
  >"$LARM_ROOT/supervisor-init.stdout" \
  2>"$LARM_ROOT/supervisor-init.stderr"

export LARM_STORE_ID="$(
  jq -er '.store_id | select(type == "string" and length > 0)' \
    "$LARM_SUPERVISOR_DIR/store/manifest.json"
)"
test -f "$LARM_SUPERVISOR_DIR/trust.json"
test -f "$LARM_SUPERVISOR_DIR/key.json"
printf 'SupervisorID=%s\nStoreID=%s\n' "$LARM_SUPERVISOR_ID" "$LARM_STORE_ID" \
  | tee "$LARM_ROOT/supervisor-identities.txt"
```

## 6. Clave administrativa temporal para la reconciliación

La reconciliación no tiene endpoint HTTP mutante. El CLI implementado usa el
Unix socket administrativo, identidad de peer y una capability Ed25519. Este
generador solo crea material bajo `$LARM_ROOT`; no modifica código productivo.

```bash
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
	write := func(path string, value any) {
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
  "$LARM_ADMIN_PUBLIC" "$LARM_ADMIN_PRIVATE" \
  >"$LARM_ROOT/admin-key-id.txt"
test "$(stat -f '%Lp' "$LARM_ADMIN_PUBLIC")" = 600
test "$(stat -f '%Lp' "$LARM_ADMIN_PRIVATE")" = 600
jq -e '.version == 1 and (.keys | length == 1)' "$LARM_ADMIN_PUBLIC" >/dev/null
jq -e '.version == 1 and .key_id == "operator-validation-key-v1"' \
  "$LARM_ADMIN_PRIVATE" >/dev/null
```

## 7. YAML completo de LARM supervisado

Este es el YAML usado en REAL-01 a REAL-04. `keep_alive: true` y `time_alive:
0m` conservan la semántica configurada; no implican MTP ni mmproj.

```bash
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
  --config "$LARM_SUPERVISED_CONFIG" --format json \
  >"$LARM_ROOT/supervised-validate.json"
jq -e '.valid == true' "$LARM_ROOT/supervised-validate.json" >/dev/null

run_with_timeout 30 "$LARM_ROOT/larm" config args \
  --config "$LARM_SUPERVISED_CONFIG" --model "$LARM_MODEL_ID" --format json \
  >"$LARM_SUPERVISED_ARGS_JSON"
jq -e --arg binary "$LARM_BINARY" --argjson expected "$LARM_ARGUMENT_VECTOR_JSON" '
  .executable == $binary and (([$binary] + .args) == $expected) and
  (all(.args[]; . != "--mtp" and . != "--no-mtp"))
' "$LARM_SUPERVISED_ARGS_JSON" >/dev/null
```

Si la comparación del vector falla, detenerse: el Supervisor no debe
provisionarse con un vector diferente al que emitirá LARM.

## 8. Arranque independiente del Supervisor y de LARM

El Supervisor y LARM se ejecutan como procesos background independientes, cada
uno con PID y log propios. No usar `pkill` ni `killall`.

```bash
start_supervisor() {
  local label="$1"
  export LARM_SUPERVISOR_LOG="$LARM_ROOT/${label}-supervisor.log"
  "$LARM_ROOT/larm-process-supervisor" serve \
    --config "$LARM_SUPERVISOR_CONFIG" \
    >"$LARM_SUPERVISOR_LOG" 2>&1 &
  export LARM_SUPERVISOR_PID=$!
  wait_for_log "$LARM_SUPERVISOR_LOG" '"event":"serve"' 30 || {
    cat "$LARM_SUPERVISOR_LOG" >&2
    echo "BLOCKED: Supervisor no inició a tiempo" >&2
    exit 1
  }
  test -S "$LARM_SUPERVISOR_DIR/supervisor.sock"
  kill -0 "$LARM_SUPERVISOR_PID" >/dev/null 2>&1
  printf 'Supervisor PID=%s log=%s\n' "$LARM_SUPERVISOR_PID" "$LARM_SUPERVISOR_LOG"
}

start_larm() {
  local label="$1"
  local require_backend="$2"
  export LARM_LOG="$LARM_ROOT/${label}-larm.log"
  LARM_CONFIG="$LARM_SUPERVISED_CONFIG" "$LARM_ROOT/larm" \
    -config "$LARM_SUPERVISED_CONFIG" >"$LARM_LOG" 2>&1 &
  export LARM_PID=$!
  wait_for_log "$LARM_LOG" "LARM listening" 45 || {
    cat "$LARM_LOG" >&2
    echo "BLOCKED: LARM no inició a tiempo" >&2
    exit 1
  }
  wait_for_http "$LARM_HTTP/health" 45 || {
    cat "$LARM_LOG" >&2
    echo "BLOCKED: health de LARM no respondió" >&2
    exit 1
  }
  if [ "$require_backend" = "yes" ]; then
    wait_for_http "$LARM_BACKEND_HTTP/health" 180 || {
      cat "$LARM_LOG" >&2
      echo "BLOCKED: health de llama-server no respondió" >&2
      exit 1
    }
  fi
  kill -0 "$LARM_PID" >/dev/null 2>&1
  printf 'LARM PID=%s log=%s\n' "$LARM_PID" "$LARM_LOG"
}

start_supervisor real01
start_larm real01 yes

"$LARM_ROOT/larm" admin -socket "$LARM_ADMIN_SOCKET" -timeout 10s auth status \
  >"$LARM_ROOT/admin-status-real01.json"
```

## REAL-01 — Inferencia normal y `RequestID`

No enviar `Idempotency-Key`: ese header solo pertenece a
`POST /api/v1/leases`. La correlación de inferencia es `X-LARM-Request-ID`.

```bash
curl --silent --show-error --fail-with-body --max-time 900 \
  -D "$LARM_ROOT/real01.headers" \
  -o "$LARM_ROOT/real01.response.json" \
  -w '%{http_code}\n' \
  -X POST "$LARM_HTTP/v1/chat/completions" \
  -H 'Content-Type: application/json' \
  -d '{"model":"gemma-4-E4B","messages":[{"role":"user","content":"Responde exactamente OK."}],"stream":false}' \
  >"$LARM_ROOT/real01.http-status"

grep -Fxq 200 "$LARM_ROOT/real01.http-status"
jq -e '(.choices | length) > 0 and ((.choices[0].message.content // "") | length) > 0' \
  "$LARM_ROOT/real01.response.json" >/dev/null
export LARM_REQUEST_ID="$(
  awk 'BEGIN { IGNORECASE=1 } /^X-LARM-Request-ID:/ {
    gsub("\r", "", $2); print $2; exit
  }' "$LARM_ROOT/real01.headers"
)"
test -n "$LARM_REQUEST_ID"
curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/inferences/$LARM_REQUEST_ID" \
  >"$LARM_ROOT/real01-inference.json"
jq -e --arg id "$LARM_REQUEST_ID" '.request_id == $id' \
  "$LARM_ROOT/real01-inference.json" >/dev/null

curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/status" >"$LARM_ROOT/real01-status.json"
curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/processes" >"$LARM_ROOT/real01-processes.json"
curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/recovery/status" >"$LARM_ROOT/real01-recovery.json"

export LARM_AUTHORITY_EPOCH_BEFORE="$(
  jq -er '.authority_epoch | select(. > 0)' "$LARM_ROOT/real01-status.json"
)"
export LARM_PROCESS_INSTANCE_ID="$(
  jq -er --arg model "$LARM_MODEL_ID" '
    [.[] | select(.model_id == $model and .pid > 0)] | last | .process_instance_id
  ' "$LARM_ROOT/real01-processes.json"
)"
export LARM_BACKEND_PID="$(
  jq -er --arg id "$LARM_PROCESS_INSTANCE_ID" '
    .[] | select(.process_instance_id == $id) | .pid | select(. > 0)
  ' "$LARM_ROOT/real01-processes.json"
)"
jq -e '
  .state == "NORMAL" and
  .recovery_required == false and
  .admission_allowed == true and
  .pending_inference_count == 0 and
  .protected_lease_count == 0
' "$LARM_ROOT/real01-recovery.json" >/dev/null
kill -0 "$LARM_PID" >/dev/null 2>&1
kill -0 "$LARM_SUPERVISOR_PID" >/dev/null 2>&1
kill -0 "$LARM_BACKEND_PID" >/dev/null 2>&1
```

## REAL-02 — Shutdown controlado y evidencia

La señal se envía únicamente al PID de LARM capturado por el procedimiento.
LARM debe pedir al Supervisor `SIGTERM`, esperar `wait` y aceptar la atestación
física antes de terminar.

```bash
export LARM_REAL02_PROCESS_ID="$LARM_PROCESS_INSTANCE_ID"
kill -TERM "$LARM_PID"
wait_for_dead "$LARM_PID" 60 || {
  echo "BLOCKED: LARM no terminó después de SIGTERM" >&2
  exit 1
}
wait "$LARM_PID"

if kill -0 "$LARM_BACKEND_PID" >/dev/null 2>&1; then
  echo "FAIL: llama-server continúa vivo después del shutdown de LARM" >&2
  exit 1
fi

jq -e --arg process "$LARM_REAL02_PROCESS_ID" '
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
' "$LARM_JOURNAL" >/dev/null

kill -TERM "$LARM_SUPERVISOR_PID"
wait_for_dead "$LARM_SUPERVISOR_PID" 30 || {
  echo "BLOCKED: Supervisor no terminó después de SIGTERM" >&2
  exit 1
}
wait "$LARM_SUPERVISOR_PID"
test ! -e "$LARM_SUPERVISOR_DIR/supervisor.sock"
```

`GET_PROCESS` y `GET_EVIDENCE` son operaciones IPC internas del Supervisor,
pero `larm-process-supervisor` solo implementa `init`, `validate`, `serve` y
`version`; no existe un CLI distribuido para emitir esas operaciones. Por ello
no se inventa un comando IPC: en REAL-02 la aceptación se verifica desde el
journal temporal, que contiene la evidencia física aceptada por Runtime y su
correlación, y en REAL-03 se verifica además mediante
`GET /api/v1/processes/{process_instance_id}`.

La comprobación automatizada de REAL-02 y REAL-03 compara siempre el valor de
`termination_evidence_id` con `evidence[].evidence_id`. También exige
`evidence[].process_instance_id == ProcessInstanceID` y
`evidence[].subject_id == ProcessInstanceID`; `ProcessInstanceID` nunca se usa
como `EvidenceID`.

## Preparación de REAL-03

Se inicia de nuevo el mismo Supervisor y LARM con el mismo Store y journal.
Esto no reinicializa ni edita ninguna evidencia.

```bash
start_supervisor real03
start_larm real03 yes

curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/recovery/status" >"$LARM_ROOT/real03-pre-recovery.json"
jq -e '.state == "NORMAL" and .recovery_required == false' \
  "$LARM_ROOT/real03-pre-recovery.json" >/dev/null
```

## REAL-03 — Inferencia activa, `SIGKILL` de LARM, supervivencia y Recovery

El stream debe seguir vivo al capturar el RequestID. Si termina antes de la
señal, el resultado es `BLOCKED` y no se debe marcar PASS: el escenario exige
una inferencia activa real. La acreditación exige simultáneamente
`RequestID` UUIDv4, `stream=true`, `admission_state=ACCEPTED`,
`process_assignment=ASSIGNED`, `process_instance_id` correlacionado,
`transport_state=HEADERS_RECEIVED`, `semantic_state=NOT_EVALUATED`,
`sse.headers_received=true`, `sse.first_chunk=true`, `sse.chunk_count > 0`,
lease `ACTIVE` con el mismo `lease_id`, proceso `READY` y cliente `curl`
activo inmediatamente antes de la señal.

```bash
curl --silent --show-error --no-buffer --max-time 900 \
  -D "$LARM_ROOT/real03-stream.headers" \
  -o "$LARM_ROOT/real03-stream.body" \
  -X POST "$LARM_HTTP/v1/chat/completions" \
  -H 'Content-Type: application/json' \
  -d '{"model":"gemma-4-E4B","messages":[{"role":"user","content":"Escribe una respuesta muy larga y determinista, con una línea numerada por cada número del 1 al 10000. No resumas y continúa hasta completar la tarea."}],"stream":true}' \
  >"$LARM_ROOT/real03-stream.curl.stdout" \
  2>"$LARM_ROOT/real03-stream.curl.stderr" &
export LARM_STREAM_PID=$!

export LARM_STREAM_REQUEST_ID=""
for ((i=0; i<200; i++)); do
  LARM_STREAM_REQUEST_ID="$(
    awk 'BEGIN { IGNORECASE=1 } /^X-LARM-Request-ID:/ {
      gsub("\r", "", $2); print $2; exit
    }' "$LARM_ROOT/real03-stream.headers" 2>/dev/null || true
  )"
  test -n "$LARM_STREAM_REQUEST_ID" && break
  if ! kill -0 "$LARM_STREAM_PID" >/dev/null 2>&1; then
    cat "$LARM_ROOT/real03-stream.curl.stderr" >&2 || true
    echo "BLOCKED: el stream terminó antes de quedar activo" >&2
    exit 1
  fi
  sleep 0.1
done
test -n "$LARM_STREAM_REQUEST_ID" || {
  echo "BLOCKED: no se obtuvo X-LARM-Request-ID en 20s" >&2
  exit 1
}
kill -0 "$LARM_STREAM_PID" >/dev/null 2>&1 || {
  echo "BLOCKED: el stream ya no estaba activo al acreditar la inferencia" >&2
  exit 1
}
printf '%s\n' "$LARM_STREAM_REQUEST_ID" >"$LARM_ROOT/real03-request-id.txt"

curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/inferences/$LARM_STREAM_REQUEST_ID" \
  >"$LARM_ROOT/real03-inference-before-kill.json"
curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/processes" >"$LARM_ROOT/real03-processes-before-kill.json"
export LARM_REAL03_PROCESS_ID="$(
  jq -er --arg model "$LARM_MODEL_ID" '
    [.[] | select(.model_id == $model and .pid > 0)] | last | .process_instance_id
  ' "$LARM_ROOT/real03-processes-before-kill.json"
)"
export LARM_REAL03_BACKEND_PID="$(
  jq -er --arg id "$LARM_REAL03_PROCESS_ID" '
    .[] | select(.process_instance_id == $id) | .pid | select(. > 0)
  ' "$LARM_ROOT/real03-processes-before-kill.json"
)"

# Recheck all active-inference evidence, then capture the epoch as the last
# HTTP observation immediately before SIGKILL. Do not accept a completed
# stream; report BLOCKED instead.
curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/inferences/$LARM_STREAM_REQUEST_ID" \
  >"$LARM_ROOT/real03-inference-before-kill.json"
curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/leases/$(jq -r '.lease_id' "$LARM_ROOT/real03-inference-before-kill.json")" \
  >"$LARM_ROOT/real03-lease-before-kill.json"
jq -e --arg id "$LARM_STREAM_REQUEST_ID" --arg model "$LARM_MODEL_ID" --arg process "$LARM_REAL03_PROCESS_ID" '
  .request_id == $id and .model_id == $model and .stream == true and
  .admission_state == "ACCEPTED" and .process_assignment == "ASSIGNED" and
  .process_instance_id == $process and .transport_state == "HEADERS_RECEIVED" and
  .semantic_state == "NOT_EVALUATED" and
  (.sse != null and .sse.headers_received and .sse.first_chunk and
   .sse.chunk_count > 0 and (.sse.eof | not) and
   (.sse.client_disconnected | not))
' "$LARM_ROOT/real03-inference-before-kill.json" >/dev/null
jq -e --arg lease "$(jq -r '.lease_id' "$LARM_ROOT/real03-inference-before-kill.json")" \
  --arg model "$LARM_MODEL_ID" \
  '.lease_id == $lease and .model == $model and .state == "ACTIVE"' \
  "$LARM_ROOT/real03-lease-before-kill.json" >/dev/null
kill -0 "$LARM_STREAM_PID" >/dev/null 2>&1
curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/status" >"$LARM_ROOT/real03-status-before-sigkill.json"
export LARM_REAL03_EPOCH_BEFORE_SIGKILL="$(
  jq -er '.authority_epoch | select(. > 0)' \
    "$LARM_ROOT/real03-status-before-sigkill.json"
)"
kill -0 "$LARM_STREAM_PID" >/dev/null 2>&1
export LARM_PID_BEFORE_SIGKILL="$LARM_PID"
kill -KILL "$LARM_PID_BEFORE_SIGKILL"
wait_for_dead "$LARM_PID_BEFORE_SIGKILL" 20 || {
  echo "BLOCKED: LARM no murió tras SIGKILL" >&2
  exit 1
}
wait "$LARM_PID_BEFORE_SIGKILL" >/dev/null 2>&1 || true
wait_for_dead "$LARM_STREAM_PID" 30 || {
  kill -TERM "$LARM_STREAM_PID" >/dev/null 2>&1 || true
  wait "$LARM_STREAM_PID" >/dev/null 2>&1 || true
}

kill -0 "$LARM_SUPERVISOR_PID" >/dev/null 2>&1
kill -0 "$LARM_REAL03_BACKEND_PID" >/dev/null 2>&1
wait_for_http "$LARM_BACKEND_HTTP/health" 30
if curl --silent --show-error --max-time 3 "$LARM_HTTP/health" >/dev/null 2>&1; then
  echo "FAIL: LARM sigue respondiendo después de SIGKILL" >&2
  exit 1
fi
```

Reiniciar solo LARM, conservar el Supervisor vivo y comprobar el nuevo epoch de
autoridad. El proceso backend sobreviviente no se adopta como un proceso nuevo;
se reconcilia mediante la identidad persistida y el Supervisor estable.

```bash
start_larm real03-restart no

curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/status" >"$LARM_ROOT/real03-restart-status.json"
curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/recovery/status" >"$LARM_ROOT/real03-restart-recovery.json"
jq -e --argjson previous "$LARM_REAL03_EPOCH_BEFORE_SIGKILL" '
  .lifecycle_mode == "supervisor" and
  .supervisor_availability == "READY" and
  (.authority_epoch > $previous) and
  .recovery_required == true
' "$LARM_ROOT/real03-restart-status.json" >/dev/null
jq -e '
  .state == "RECOVERY_REQUIRED" and
  .recovery_required == true and
  .admission_allowed == false
' "$LARM_ROOT/real03-restart-recovery.json" >/dev/null

curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/processes/$LARM_REAL03_PROCESS_ID" \
  >"$LARM_ROOT/real03-process-before-reconciliation.json"
jq -e --arg id "$LARM_REAL03_PROCESS_ID" '
  .process_instance_id == $id and
  .state == "RECOVERY_REQUIRED" and
  .process_identity_status == "VERIFIED" and
  .ownership_status == "UNKNOWN" and
  .pid > 0 and .pgid > 0 and
  (.start_identity | length) > 0 and
  (.registration_id | length) > 0 and
  (.supervisor_id | length) > 0 and
  (.supervisor_instance_id | length) > 0 and
  .authority_epoch > 0
' "$LARM_ROOT/real03-process-before-reconciliation.json" >/dev/null
```

## 9. Reconciliación exacta mediante el CLI implementado

No se señala el PID desde el operador. Primero se obtienen el incidente y el
plan reales mediante endpoints de solo lectura; después se usa el CLI
`larm admin auth issue` y `larm admin recovery execute`, que son las interfaces
implementadas para la capability y la ejecución.

```bash
curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/recovery/incidents" \
  >"$LARM_ROOT/real03-incidents.json"

export LARM_INCIDENT_ID="$(
  jq -er '
    [ .[] | select(.status == "READY_FOR_REVIEW" and
      (.recovery_plan_id | type == "string" and length > 0)) ]
    | first | .incident_id
  ' "$LARM_ROOT/real03-incidents.json"
)"
export LARM_PLAN_ID="$(
  jq -er --arg incident "$LARM_INCIDENT_ID" '
    .[] | select(.incident_id == $incident) | .recovery_plan_id
  ' "$LARM_ROOT/real03-incidents.json"
)"
test -n "$LARM_INCIDENT_ID"
test -n "$LARM_PLAN_ID"

curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/recovery/incidents/$LARM_INCIDENT_ID" \
  >"$LARM_ROOT/real03-incident.json"
curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/recovery/incidents/$LARM_INCIDENT_ID/plan" \
  >"$LARM_ROOT/real03-plan.json"
jq -e --arg incident "$LARM_INCIDENT_ID" --arg plan "$LARM_PLAN_ID" \
  --arg process "$LARM_REAL03_PROCESS_ID" '
  .incident_id == $incident and
  .plan_id == $plan and
  .safety_classification == "SAFE_TO_RESOLVE" and
  ((.process_instance_ids | index($process)) != null)
' "$LARM_ROOT/real03-plan.json" >/dev/null

"$LARM_ROOT/larm" admin \
  -socket "$LARM_ADMIN_SOCKET" \
  -private-key "$LARM_ADMIN_PRIVATE" \
  -out "$LARM_CAPABILITY" \
  -capability-ttl 5m \
  -timeout 15s \
  auth issue "$LARM_INCIDENT_ID" "$LARM_PLAN_ID" \
  >"$LARM_ROOT/real03-capability-issue.json"
test -f "$LARM_CAPABILITY"
test "$(stat -f '%Lp' "$LARM_CAPABILITY")" = 600

"$LARM_ROOT/larm" admin \
  -socket "$LARM_ADMIN_SOCKET" \
  -capability-file "$LARM_CAPABILITY" \
  -timeout 30s \
  recovery execute \
  >"$LARM_ROOT/real03-reconciliation.json"
jq -e '.result == "RECONCILED"' "$LARM_ROOT/real03-reconciliation.json" >/dev/null
```

Si no existe un incidente `READY_FOR_REVIEW` o el plan no es
`SAFE_TO_RESOLVE`, el resultado es `BLOCKED`: no emitir una capability ni
forzar la reconciliación. Si el CLI rechaza la capability, conservar su salida
y el audit log como evidencia del bloqueo.

## 10. Evidencia física, leases y Recovery NORMAL

```bash
curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/processes/$LARM_REAL03_PROCESS_ID" \
  >"$LARM_ROOT/real03-process-after-reconciliation.json"
curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/recovery/status" \
  >"$LARM_ROOT/real03-recovery-after-reconciliation.json"
curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/recovery/leases" \
  >"$LARM_ROOT/real03-leases-after-reconciliation.json"
curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/recovery/audit" \
  >"$LARM_ROOT/real03-audit.json"

jq -e --arg id "$LARM_REAL03_PROCESS_ID" '
  .process_instance_id == $id and
  .state == "TERMINATED_VERIFIED" and
  .termination_status == "TERMINATED_VERIFIED" and
  .process_identity_status == "VERIFIED" and
  .ownership_status == "OWNED_VERIFIED" and
  .physical_evidence_state == "PHYSICAL_TERMINATION_ATTESTED" and
  .acceptance_state == "PROCESS_TERMINATION_VERIFIED" and
  .integrity_state == "INTEGRITY_KNOWN" and
  (.termination_evidence_id | length) > 0 and
  (.termination_evidence_id as $evidence |
    any(.evidence[];
      .evidence_id == $evidence and
      .process_instance_id == $id and
      .subject_id == $id and
      .type == "PROCESS_TERMINATION_VERIFIED" and
      .result == "SUCCESS" and
      .process_absent == true and .process_identity_verified == true))
' "$LARM_ROOT/real03-process-after-reconciliation.json" >/dev/null

jq -e '
  .state == "NORMAL" and
  .recovery_required == false and
  .admission_allowed == true and
  .pending_inference_count == 0 and
  .protected_lease_count == 0
' "$LARM_ROOT/real03-recovery-after-reconciliation.json" >/dev/null

jq -e '
  all(.[]; .protected == false and .recovery_state == "NORMAL")
' "$LARM_ROOT/real03-leases-after-reconciliation.json" >/dev/null

jq -e '
  any(.[]; .action == "RECONCILIATION_COMPLETED" and .result == "RECONCILED")
' "$LARM_ROOT/real03-audit.json" >/dev/null

curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/inferences/$LARM_STREAM_REQUEST_ID" \
  >"$LARM_ROOT/real03-inference-after-reconciliation.json"
jq -e --arg id "$LARM_STREAM_REQUEST_ID" \
  '.semantic_state == "UNKNOWN" and .request_id == $id' \
  "$LARM_ROOT/real03-inference-after-reconciliation.json" >/dev/null

if kill -0 "$LARM_REAL03_BACKEND_PID" >/dev/null 2>&1; then
  echo "FAIL: el backend sobrevivió la caída de LARM y no fue terminado por Recovery" >&2
  exit 1
fi
```

El `GET /api/v1/processes/{id}` anterior es la verificación HTTP implementada
del estado Runtime. La atestación firmada original también queda preservada en
`$LARM_JOURNAL`; no se reescribe el Store ni se elimina la evidencia del
Supervisor.

## REAL-04 — Nueva inferencia después de Recovery

La nueva admisión solo se intenta después de comprobar `Recovery NORMAL`.

```bash
curl --silent --show-error --fail-with-body --max-time 900 \
  -D "$LARM_ROOT/real04.headers" \
  -o "$LARM_ROOT/real04.response.json" \
  -w '%{http_code}\n' \
  -X POST "$LARM_HTTP/v1/chat/completions" \
  -H 'Content-Type: application/json' \
  -d '{"model":"gemma-4-E4B","messages":[{"role":"user","content":"Responde exactamente RECOVERED."}],"stream":false}' \
  >"$LARM_ROOT/real04.http-status"

grep -Fxq 200 "$LARM_ROOT/real04.http-status"
jq -e '(.choices | length) > 0 and ((.choices[0].message.content // "") | length) > 0' \
  "$LARM_ROOT/real04.response.json" >/dev/null
export LARM_REAL04_REQUEST_ID="$(
  awk 'BEGIN { IGNORECASE=1 } /^X-LARM-Request-ID:/ {
    gsub("\r", "", $2); print $2; exit
  }' "$LARM_ROOT/real04.headers"
)"
test -n "$LARM_REAL04_REQUEST_ID"
curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/inferences/$LARM_REAL04_REQUEST_ID" \
  >"$LARM_ROOT/real04-inference.json"
jq -e --arg id "$LARM_REAL04_REQUEST_ID" '
  .request_id == $id and .semantic_state == "SUCCEEDED"
' "$LARM_ROOT/real04-inference.json" >/dev/null
```

## Shutdown final y cleanup comprobable

No se eliminan los archivos de evidencia. El cleanup aceptado consiste en
terminar los procesos identificados, comprobar que el backend desapareció, que
el journal quedó limpio y que el socket del Supervisor fue retirado por su
propio shutdown.

```bash
curl --silent --show-error --fail --max-time 15 \
  "$LARM_HTTP/api/v1/processes" >"$LARM_ROOT/final-processes-before-shutdown.json"
export LARM_FINAL_PROCESS_ID="$(
  jq -er --arg model "$LARM_MODEL_ID" '
    [.[] | select(.model_id == $model and .pid > 0)] | last | .process_instance_id
  ' "$LARM_ROOT/final-processes-before-shutdown.json"
)"
export LARM_FINAL_BACKEND_PID="$(
  jq -er --arg id "$LARM_FINAL_PROCESS_ID" '
    .[] | select(.process_instance_id == $id) | .pid | select(. > 0)
  ' "$LARM_ROOT/final-processes-before-shutdown.json"
)"

kill -TERM "$LARM_PID"
wait_for_dead "$LARM_PID" 60 || {
  echo "BLOCKED: shutdown final de LARM excedió 60s" >&2
  exit 1
}
wait "$LARM_PID"
if kill -0 "$LARM_FINAL_BACKEND_PID" >/dev/null 2>&1; then
  echo "FAIL: backend final continúa vivo" >&2
  exit 1
fi

jq -e --arg process "$LARM_FINAL_PROCESS_ID" '
  .clean_shutdown == true and
  all(.processes[];
    .state == "TERMINATED_VERIFIED" or .state == "FAILED" or
    .process_instance_id != $process)
  and
  any(.processes[];
    .process_instance_id == $process and
    .state == "TERMINATED_VERIFIED" and
    .termination_evidence_id != null and
    .acceptance_state == "PROCESS_TERMINATION_VERIFIED" and
    (.termination_evidence_id as $evidence |
      any(.evidence[];
        .evidence_id == $evidence and
        .process_instance_id == $process and
        .subject_id == $process))
' "$LARM_JOURNAL" >/dev/null

kill -TERM "$LARM_SUPERVISOR_PID"
wait_for_dead "$LARM_SUPERVISOR_PID" 30 || {
  echo "BLOCKED: shutdown final del Supervisor excedió 30s" >&2
  exit 1
}
wait "$LARM_SUPERVISOR_PID"
test ! -e "$LARM_SUPERVISOR_DIR/supervisor.sock"
test ! -e "$LARM_ADMIN_SOCKET"

printf 'VALIDATION_EVIDENCE_ROOT=%s\n' "$LARM_ROOT"
printf 'REAL-01=%s\n' "$LARM_REQUEST_ID"
printf 'REAL-03=%s\n' "$LARM_STREAM_REQUEST_ID"
printf 'REAL-04=%s\n' "$LARM_REAL04_REQUEST_ID"
```

Un fallo de preflight, timeout, hash, allowlist, evidencia, lease o estado
`Recovery` se reporta como `BLOCKED`/`FAIL`, nunca como PASS. No ejecutar
REAL-05 ni la validación Linux en este procedimiento.
