# LARM-006.6.V2.3.6 — Operator validation

La validación con llama-server es opt-in y nunca descarga modelos ni modifica
el journal/configuración productivos.

## Preparación

```bash
export LARM_BINARY=/absolute/path/to/llama-server
export LARM_MODEL=/absolute/path/to/model.gguf
export LARM_ROOT="$(mktemp -d)"
chmod 700 "$LARM_ROOT"
mkdir -m 700 "$LARM_ROOT/supervisor"
export LARM_CONFIG="$LARM_ROOT/runtime.yaml"
```

Construir los binarios:

```bash
go build -o "$LARM_ROOT/larm" ./cmd/larm
go build -o "$LARM_ROOT/larm-process-supervisor" ./cmd/larm-process-supervisor
```

Primero cree el journal temporal con una ejecución legacy controlada (sin
peticiones) y cierre esa instancia con Ctrl-C. Lea su owner estable:

```bash
LARM_CONFIG="$LARM_CONFIG" "$LARM_ROOT/larm" &
export LARM_BOOTSTRAP_PID=$!
# esperar el log "LARM listening", luego:
kill -TERM "$LARM_BOOTSTRAP_PID"
wait "$LARM_BOOTSTRAP_PID"
export LARM_OWNER_INSTANCE_ID="$(jq -r '.larm_instance_id' "$LARM_CONFIG.recovery.json")"
```

Provisionar un Supervisor independiente usando una configuración temporal
derivada de `configs/supervisor.example.yaml`. Use un `supervisor_id` UUID
estable, el owner leído del journal, y rutas bajo `$LARM_ROOT`. La allowlist
debe contener el digest SHA-256 real de `$LARM_BINARY`, el `ArgumentVector`
exacto emitido por:

```bash
"$LARM_ROOT/larm" config args --config /absolute/path/to/runtime.yaml --model MODEL --format json
```

Inicialice una sola vez y obtenga el StoreID:

```bash
"$LARM_ROOT/larm-process-supervisor" init --config "$LARM_ROOT/supervisor.yaml"
export LARM_STORE_ID="$(jq -r '.store_id' "$LARM_ROOT/supervisor/manifest.json")"
export LARM_SUPERVISOR_ID="$(awk -F'"' '/^supervisor_id:/ {print $2}' "$LARM_ROOT/supervisor.yaml")"
```

Complete el YAML temporal de LARM con `lifecycle.mode: supervisor`,
`owner_instance_id: $LARM_OWNER_INSTANCE_ID`,
`supervisor_id: $LARM_SUPERVISOR_ID`, `store_id: $LARM_STORE_ID`,
`socket_path` y `trust_manifest_path`. `lifecycle.supervisor` no contiene la
clave privada. No copiar journals productivos.

## REAL-01 a REAL-05

Usar dos puertos libres y un YAML temporal con `lifecycle.mode: supervisor`.

```bash
"$LARM_ROOT/larm-process-supervisor" serve --config "$LARM_ROOT/supervisor.yaml"
LARM_CONFIG="$LARM_CONFIG" "$LARM_ROOT/larm" &
export LARM_PID=$!
```

Comprobar REAL-01 con un chat completion OpenAI-compatible contra el puerto
temporal, sin `Idempotency-Key` (ese header sólo aplica a
`POST /api/v1/leases`). Por ejemplo:

```bash
curl -sS -X POST "http://127.0.0.1:${LARM_PORT:-8090}/v1/chat/completions" \
  -H 'Content-Type: application/json' \
  -d '{"model":"MODEL","messages":[{"role":"user","content":"responde OK"}]}'
```

Confirmar una respuesta real no vacía y guardar el `X-LARM-Request-ID`. REAL-02
se valida con shutdown controlado y `GET_PROCESS`/`GET_EVIDENCE`.
Para REAL-03, acreditar primero actividad real (respuesta streaming o endpoint
de backend observado), ejecutar `kill -KILL <PID-de-larm>`, comprobar que el
Supervisor y llama-server siguen vivos, reiniciar LARM con el mismo journal,
terminar el backend mediante Recovery/Runtime y verificar evidencia firmada.
REAL-04 repite un chat completion después de la reconciliación y sólo se marca
PASS si el operador confirma esa inferencia real. REAL-05 requiere dos modelos
GGUF y dos puertos; queda pendiente si el operador no los entrega. No borrar,
reinicializar ni editar journals o stores para hacer pasar la prueba.

`keep_alive` y `time_alive` conservan su semántica existente: no fuerzan el
cierre del backend durante una lease protegida y `time_alive` solo permite la
expiración que ya aplicaba al lifecycle legacy. El cierre controlado es:

```bash
kill -TERM "$LARM_PID"
wait "$LARM_PID"
```

No usar `pkill`, `killall`, `sudo` ni señales contra procesos no identificados
por el operador.

La prueba controlada equivalente disponible en el checkout es:

```bash
LARM_PHYSICAL_INTEGRATION=1 go test ./internal/runtime \
  -run '^TestSupervisorRuntimeRecoveryAfterSIGKILL$' -count=1 -v
```

Sin `LARM_PHYSICAL_INTEGRATION=1` el caso se reporta `UNSUPPORTED`, nunca como
PASS físico. La validación Linux amd64 permanece DEFERRED.
