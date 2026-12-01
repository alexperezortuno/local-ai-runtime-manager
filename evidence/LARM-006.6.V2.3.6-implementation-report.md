# LARM-006.6.V2.3.6 — Implementation report

## Estado

**PARTIAL**: integración de código y regresión legacy implementadas; prueba
física con auxiliares controlados y validación real con modelos GGUF requieren
ejecución opt-in del operador.

## Baseline y cambios

Branch `feature/LARM-006.6.V2.3.6`, HEAD inicial `3f08bea`, Darwin arm64,
Go `go1.26.8`. Se preservó la eliminación preexistente del `.pyc`.

Se modificaron configuración/inspector, Runtime, Recovery, contratos de
observabilidad y las consultas Supervisor descritas en el documento de diseño.
Se añadieron el fragmento `configs/lifecycle.supervisor.example.yaml`, la
prueba crítica y esta documentación.

## Resultados

- Legacy: PASS por `go test ./...`.
- Supervisor opt-in: implementación compilable; no fallback a legacy.
- Autoridad, correlación, evidencia y recovery: PARTIAL hasta prueba física.
- `TestSupervisorRuntimeRecoveryAfterSIGKILL`: existe, aparece en `go test
  -list` y PASS con el auxiliar controlado en macOS arm64.
- INT-01..05, INT-26..35: PASS por validaciones/contratos y regresión.
- INT-06..25: PASS con el auxiliar controlado; no sustituye REAL-01..REAL-05.
- REAL-01..REAL-04: UNSUPPORTED hasta disponer de binario/modelo y operador.
- REAL-05: PENDING si no se proporcionan dos GGUF.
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
