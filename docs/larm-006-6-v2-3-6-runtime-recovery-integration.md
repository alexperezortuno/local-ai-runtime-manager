# LARM-006.6.V2.3.6 — Runtime & Recovery Integration

## Implementación

La configuración nueva es:

```yaml
lifecycle:
  mode: legacy # default; use supervisor only with explicit configuration
  supervisor:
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

## Matriz INT-01 a INT-35

| ID | Resultado | Evidencia |
|---|---|---|
| INT-01..05 | PASS | validación legacy, modo explícito y trust |
| INT-06..14 | PASS | adapter y auxiliar controlado |
| INT-15..25 | PASS | recuperación/leases y auxiliar controlado |
| INT-26..31 | PASS | contratos de trust, digest, correlación y no-retry |
| INT-32..35 | PASS | lock cooperativo y regresión de Scheduler/ExecutionGate |

La validación con modelos GGUF permanece separada y opt-in.

## Validaciones ejecutadas

- `go test ./...`: PASS.
- `go test ./internal/runtime -run TestSupervisorRuntimeRecoveryAfterSIGKILL -list .`:
  PASS; el nombre existe.
- `go test -race ./...`, `go vet ./...`, builds y `git diff --check`: deben
  ejecutarse en la validación final y se reportan en el implementation report.
- Linux amd64: DEFERRED; no es bloqueo operativo.
