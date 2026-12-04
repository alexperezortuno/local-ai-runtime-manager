# LARM-006.6.V2.3.6 — Runtime & Recovery Integration

## Implementación

### FIX-001 — bloqueo falso por marcador dirty

La causa raíz era la condición de `internal/recovery/service.go` que trataba
`journal.clean_shutdown == false` y el incidente `JOURNAL_DIRTY` como bloqueo
suficiente, incluso cuando el store Scheduler estaba vacío, no había inferencias
pendientes o protegidas, no existía error de persistencia y Runtime había
atestiguado ausencia de procesos y transiciones. En ese caso
`Scheduler.RequestWithContext` devolvía `scheduler.ErrIdempotencyRecovery` antes
de intentar iniciar el backend.

FIX-001 conserva el marcador y el incidente como evidencia, pero permite la
atestación específica de store Scheduler vacío. Cualquier lease, reconciliación,
inferencia pendiente, proceso, transición, error de journal o admisión bloqueada
sigue siendo fail-closed. La prueba de regresión es
`TestOpenRecoversEmptySchedulerStoreWithOnlyDirtyJournalMarker`; fallaba antes
con `idempotent acquisition cannot be recovered after restart`.

El header `Idempotency-Key` no estaba soportado por el proxy OpenAI: sólo se
consume en `POST /api/v1/leases`, conforme al contrato documentado. El proxy
genera o acepta `X-LARM-Request-ID` como correlación de inferencia y usa la ruta
automática no idempotente del Scheduler.

La configuración nueva es (la convención real del loader coloca `lifecycle` a
nivel superior):

```yaml
lifecycle:
  mode: legacy # default; use supervisor only with explicit configuration
  supervisor:
    owner_instance_id: <journal-owner-uuid>
    supervisor_id: <stable-supervisor-uuid>
    store_id: <durable-store-uuid>
    socket_path: /absolute/path/supervisor.sock
    trust_manifest_path: /absolute/path/trust.json
    connect_timeout: 5s
    request_timeout: 10s
    scope: observed
```

La validación agregada usa `ValidateReport` (FIX-005). El Config Inspector
expone `lifecycle` y el modo efectivo. No se agregan flags de llama-server ni
se modifican `configs/models.yaml`.

Archivos principales:

- `internal/config/config.go`, `internal/config/validation.go`: configuración
  opt-in y fail-closed.
- `internal/runtime/supervisor_adapter.go`: adaptador, autoridad, spawn,
  SIGNAL, wait, evidencia y lock cooperativo.
- `internal/runtime/manager.go`, `reconciliation.go`, `state.go`: integración
  localizada y observabilidad.
- `internal/recovery/service.go`: solicitud de terminación a Runtime, nunca
  señal directa.
- `internal/supervisor/handler.go`, `lifecycle.go`: consulta de evidencia por
  ProcessInstanceID y negociación de policy.
- `internal/corecontract/types.go`: referencias de Supervisor y estados de
  evidencia/aceptación.
- `internal/runtime/supervisor_recovery_integration_test.go`: prueba crítica
  física opt-in.

## Compatibilidad legacy

`lifecycle` ausente y `lifecycle.mode: legacy` no construyen cliente UDS, no
adquieren autoridad y conservan spawn, wait, señales, health checks, Scheduler,
leases y ExecutionGate existentes.

Supervisor no disponible produce estado `UNAVAILABLE`/`RECOVERY_REQUIRED`; no
hay downgrade automático.

## Matriz INT-01 a INT-40

| ID | Resultado | Evidencia |
|---|---|---|
| INT-01..06 | PASS | loader, defaults legacy, pins de identidad y lock cooperativo |
| INT-07..14 | PASS | adapter, allowlist, argv exacto, health/readiness, diagnóstico y no-retry |
| INT-15 | PASS | Supervisor no disponible bloquea; no hay fallback |
| INT-16..23 | PASS | auxiliar de subprocess, SIGKILL de Runtime, epoch, wait y evidencia durable |
| INT-24..27 | PASS | correlación/evidencia insuficiente mantiene Recovery/UNKNOWN |
| INT-28..29 | PASS | reconciliación controlada y nueva admisión en el auxiliar |
| INT-30..32 | PASS | desaparición, reinicio y Store corrupto: fail-closed |
| INT-33..40 | PASS | regresión legacy, FIFO, leases, cancelación, SSE, embeddings, switching y shutdown |

PASS aquí significa prueba unitaria, simulada o subprocess controlado según el
caso; no equivale a inferencia real con GGUF.

La validación con modelos GGUF permanece separada y opt-in.

## Validaciones ejecutadas

- `go test ./...`: PASS.
- `go test ./internal/runtime -run TestSupervisorRuntimeRecoveryAfterSIGKILL -list .`:
  PASS; el nombre existe.
- `go test -race ./...`, `go vet ./...`, builds y `git diff --check`: deben
  ejecutarse en la validación final y se reportan en el implementation report.
- Linux amd64: DEFERRED; no es bloqueo operativo.
