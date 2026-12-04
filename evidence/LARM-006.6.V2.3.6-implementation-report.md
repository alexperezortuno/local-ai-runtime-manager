# LARM-006.6.V2.3.6 — Implementation report

## Estado

**PARTIAL**: la integración opt-in, las regresiones automatizadas y el
escenario físico controlado pasan en macOS arm64. No se ejecutó inferencia real
con GGUF en esta sesión; Linux queda diferido.

## Baseline

- Branch: `feature/LARM-006.6.V2.3.6--VAL-08`
- HEAD: `2f6ee7a` (`fix(supervisor): update ActiveProcesses to exclude completed children`)
- Plataforma: Darwin arm64
- Go: `go1.26.8 darwin/arm64`
- `DECISIONS.md`: ausente en este checkout.
- Working tree inicial: eliminación preexistente de
  `tests/integration/two_clients/__pycache__/test_runner.cpython-314.pyc`;
  se conserva.

## Implementación

Runtime mantiene autoridad semántica y Supervisor mantiene ownership físico.
`internal/runtime/supervisor_adapter.go` delega REGISTER, SPAWN, SIGNAL, wait y
evidencia por IPC sin conservar un `os.Process` local ni adoptar procesos.
`backend.Args` sigue siendo la única fuente del argv.

La configuración opt-in se agrega en la sección superior `lifecycle`; ausencia
de la sección conserva legacy. En modo Supervisor se validan socket,
`owner_instance_id`, `supervisor_id`, `store_id`, trust manifest, timeouts y
scope. La identidad de owner se obtiene del journal y el pin configurado debe
coincidir. No se inicializan Store, claves ni Supervisor desde Runtime.

Startup crea sesión/run nuevos, hace handshake, valida capabilities, trust,
SupervisorID/StoreID y adquiere o transfiere autoridad con epoch nuevo.
La intención de spawn y la identidad física se persisten antes de READY.
Recovery solo solicita a Runtime una terminación; nunca señala directamente.

La aceptación valida firma Ed25519, digest, key activa o retenida no revocada,
owner, Supervisor estable, correlación, identidad física, wait y scope.
La aceptación de terminación no modifica la atestación física histórica.
`UNKNOWN` semántico no se convierte en éxito. SIGNAL incierto no reintenta.

## Archivos modificados

- `internal/config/config.go`
- `internal/config/validation.go`
- `internal/config/validation_test.go`
- `internal/configcli/cli.go`
- `internal/runtime/supervisor_adapter.go`
- `internal/runtime/supervisor_recovery_integration_test.go`
- `internal/supervisor/handler.go`
- `internal/supervisor/lifecycle.go`
- `configs/lifecycle.supervisor.example.yaml`
- `evidence/LARM-006.6.V2.3.6-design.md`
- `docs/larm-006-6-v2-3-6-runtime-recovery-integration.md`
- `docs/larm-006-6-v2-3-6-operator-validation.md`

La base previa también incluye la integración Runtime/Recovery, FIX-001 y sus
tests, que no se revirtieron.

## Compatibilidad y riesgos

Legacy, Scheduler FIFO, leases, heartbeat, expiración, cancelación, SSE,
embeddings, model switching, APIs existentes, ExecutionGate y diagnósticos se
mantienen aditivos. No se modificaron `configs/models.yaml`, `backend.Args`,
journals productivos ni modelos.

No se implementó adopción física, `CONFINED`, cgroup v2, aislamiento contra
procesos hostiles same-UID, reinicio automático, fallback legacy ni garantía
exactly-once física de SIGNAL. Estas son limitaciones deliberadas del contrato.

## Matriz INT-01–INT-40

| IDs | Resultado | Tipo/evidencia |
|---|---|---|
| INT-01..06 | PASS | unitarias de loader, defaults, pins y exclusión cooperativa |
| INT-07..14 | PASS | unitarias/subprocess: argv, spawn, READY, diagnóstico, SIGNAL |
| INT-15 | PASS | Supervisor ausente bloquea; no fallback |
| INT-16..23 | PASS | subprocess controlado: SIGKILL, epoch, wait y evidencia durable |
| INT-24..27 | PASS | contratos: correlación/evidencia insuficiente preserva Recovery/UNKNOWN |
| INT-28..29 | PASS | reconciliación controlada y nueva admisión |
| INT-30..32 | PASS | desaparición/reinicio/store corrupto fail-closed |
| INT-33..40 | PASS | regresión legacy, FIFO, leases, cancelación, SSE, embeddings, switching y shutdown |

El PASS de esta tabla no equivale a una inferencia real con GGUF.

## Resultados verificables

PASS:

```text
go test ./...
go test -race ./...
go vet ./...
git diff --check
go build -o <destino-temporal> ./cmd/larm
go build -o <destino-temporal> ./cmd/larm-process-supervisor
LARM_PHYSICAL_INTEGRATION=1 go test ./internal/runtime \
  -run '^TestSupervisorRuntimeRecoveryAfterSIGKILL$' -count=1 -v
```

La prueba controlada terminó con Supervisor y backend vivos tras SIGKILL de
Runtime, nuevo epoch, SIGNAL autorizado, wait real, evidencia firmada,
reconciliación y nueva ejecución.

REAL-01..REAL-05: **DEFERRED**; requieren ejecución y resultados del operador.
Linux amd64: **DEFERRED** y no bloquea la plataforma objetivo.

## Bloqueos y cierre

No queda un defecto bloqueante conocido en Supervisor, IPC, Store o contratos
para el escenario controlado. El cierre global es **PARTIAL** por la
validación real de inferencia pendiente.
