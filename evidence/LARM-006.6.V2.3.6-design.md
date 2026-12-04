# LARM-006.6.V2.3.6 — Design

## Resultado

Runtime conserva la autoridad semántica y Scheduler/Recovery siguen siendo los
dueños de inferencias y leases. En modo `supervisor`, Runtime delega únicamente
el ciclo físico al Supervisor por UDS. El modo omitido o `legacy` mantiene el
camino histórico.

## Baseline

- Branch: `feature/LARM-006.6.V2.3.6--VAL-08`
- HEAD: `2f6ee7a` (`fix(supervisor): update ActiveProcesses to exclude completed children`)
- Plataforma: Darwin arm64
- Go: `go1.26.8 darwin/arm64`
- Working tree inicial: eliminación preexistente de
  `tests/integration/two_clients/__pycache__/test_runner.cpython-314.pyc`;
  se conserva.
- `DECISIONS.md`: no existe en este checkout.

## Adaptador

`internal/runtime/supervisor_adapter.go` implementa el adaptador opt-in:

1. carga y valida TrustManifest;
2. adquiere el lock cooperativo del Runtime;
3. realiza HELLO, negocia políticas/capacidades y adquiere o transfiere
   autoridad;
4. registra SpawnSpec construido con `backend.Args`;
5. solicita SPAWN y consulta identidad física;
6. usa health checks existentes para publicar READY;
7. construye SignalAuthorization, solicita SIGNAL y consulta wait/evidencia;
8. valida Ed25519, digest, identidad, correlación, wait y scope antes de
   persistir aceptación;
9. valida OwnerInstanceID, SupervisorID, StoreID y trust key (incluidas claves
   retenidas no revocadas);
10. reconoce el registro sólo después de la aceptación durable.

La configuración real usa `lifecycle` como sección de nivel superior, conforme
al loader existente. En modo `supervisor` exige los pins
`owner_instance_id`, `supervisor_id` y `store_id`; el modo omitido o `legacy`
no los evalúa.

No se mantiene un `os.Process` local para hijos del Supervisor. No hay adopción
física: la reconstrucción posterior sólo reusa referencias durables para
consultar o solicitar una terminación autorizada.

## Autoridad y recuperación

`OwnerInstanceID` proviene del journal de inferencias y permanece estable.
Cada Runtime obtiene un `LARMRunID`, `RuntimeSessionID` y `AuthorityEpoch`
nuevos. Un journal con procesos no reconciliados bloquea admisión; el nuevo
Runtime hace transferencia de autoridad, consulta evidencia durable y Recovery
puede pedir a Runtime una terminación autorizada. `UNKNOWN` semántico nunca se
convierte en `COMPLETED`.

## Crash consistency

| Ventana | Estado después de reinicio |
|---|---|
| intención Runtime → REGISTER | intención durable; no se repite spawn incierto |
| REGISTER → persistencia Runtime | correlación pendiente; fail-closed |
| SPAWN → identidad | `SPAWN_COMMIT_UNKNOWN`; no retry ciego |
| SIGNAL_ATTEMPTED → syscall | señal durable; se relee Supervisor |
| syscall → SIGNAL_RESULT | resultado físico incierto; no se repite SIGNAL |
| wait → evidencia | polling acotado y relectura durable |
| evidencia → aceptación | evidencia permanece; aceptación pendiente |
| aceptación → ACKNOWLEDGE | aceptación idempotente y ACK posterior |
| aceptación → Registry/Scheduler | Recovery avanza por fases existentes |
| Scheduler → lease | sólo `ReconcileLease` libera recursos |

La disponibilidad posterior del Supervisor no invalida evidencia durable ya
validada. `ROLLBACK_NOT_DEMONSTRABLE` se acepta sólo según la policy actual;
`INTEGRITY_KNOWN` no bloquea por sí solo.
