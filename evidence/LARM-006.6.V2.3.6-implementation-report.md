# LARM-006.6.V2.3.6 — Implementation report

## Estado

**PARTIAL**: FIX-001 y su regresión automatizada están implementados. VAL-05
físico con llama-server/GGUF quedó validado; REAL-05 y cualquier validación
física no ejecutada permanecen pendientes.

## Baseline y cambios

Branch `feature/LARM-006.6.V2.3.6`, HEAD inicial `3f08bea`, Darwin arm64,
Go `go1.26.8`. Se preservó la eliminación preexistente del `.pyc`.

Se modificaron configuración/inspector, Runtime, Recovery, contratos de
observabilidad y las consultas Supervisor descritas en el documento de diseño.
Se añadieron el fragmento `configs/lifecycle.supervisor.example.yaml`, la
prueba crítica y esta documentación.

FIX-001 modificó `internal/recovery/service.go` y añadió
`internal/recovery/empty_scheduler_recovery_test.go`. La recuperación del
Supervisor también reutiliza evidencia física durable después de reinicio en
`internal/supervisor/lifecycle.go` y
`internal/runtime/supervisor_adapter.go`, con regresión en
`internal/supervisor/supervisor_test.go`. La causa era confundir un marcador
dirty aislado del journal con estado físico ambiguo: la comprobación de store
vacío no podía atestiguar Recovery cuando el journal de inferencias no había
sido marcado limpio, aunque no contenía registros ni procesos pendientes.
El proxy OpenAI no usa `Idempotency-Key`; ese header sigue limitado a
`POST /api/v1/leases`.

## Resultados

- Legacy: PASS por `go test ./...`.
- Supervisor opt-in: implementación compilable; no fallback a legacy.
- Autoridad, correlación, evidencia y recovery: PARTIAL hasta prueba física.
- `TestSupervisorRuntimeRecoveryAfterSIGKILL`: existe, aparece en `go test
  -list` y PASS con el auxiliar controlado en macOS arm64.
- `TestOpenRecoversEmptySchedulerStoreWithOnlyDirtyJournalMarker`: PASS; la
  reproducción previa devolvía `scheduler.ErrIdempotencyRecovery` sin procesos,
  inferencias ni registros Scheduler pendientes.
- INT-01..05, INT-26..35: PASS por validaciones/contratos y regresión.
- INT-06..25: PASS con el auxiliar controlado; no sustituye REAL-01..REAL-05.
- REAL-01..REAL-04: ejecución física parcial; VAL-05 PASS con binario/modelo y
  operador local.
- REAL-05: PENDING si no se proporcionan dos GGUF.
- VAL-05: PASS; SSE 200 con 8 chunks, contenido reconstruido `VAL-05-OK`,
  `data: [DONE]`, health backend HTTP 200, proceso Supervisor-owned y
  terminación `TERMINATED_VERIFIED`. Evidencia:
  `/private/var/folders/zr/hnnn53p16qb_vh8tl5c73k2c0000gn/T/larm-fix-001.iXXhwA/VAL-05-final/`.
- Linux amd64: DEFERRED.

## Limitaciones conocidas

No se implementó adopción física, `CONFINED`, aislamiento hostil same-UID,
cleanup efectivo FIX-007 ni garantía exactly-once física de SIGNAL. La prueba
de actividad real no usa sleeps como evidencia única: usa el marcador del
backend controlado o streaming del operador.

## Comandos finales

```bash
go test ./...
go test -race ./...
go vet ./...
git diff --check
go build ./cmd/larm
go build ./cmd/larm-process-supervisor
go test ./internal/runtime -run TestSupervisorRuntimeRecoveryAfterSIGKILL -list .
```

La validación física REAL-01/REAL-04 debe usar una petición OpenAI sin
`Idempotency-Key` (o una lease creada por `/api/v1/leases`); no se debe usar un
UUID nuevo en ese header para diagnosticar el proxy. No se declarará inferencia
real PASS sin evidencia de respuesta exitosa de `llama-server`; VAL-05 ya cuenta
con esa evidencia.
