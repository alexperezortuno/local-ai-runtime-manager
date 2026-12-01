# LARM-006.6.V2.3.3 — Contratos del Process Lifecycle Supervisor

Este documento describe la superficie contractual pura implementada en
`internal/supervisorcontract`. No activa un Supervisor ni cambia el Runtime
actual.

## Organización

El paquete es independiente de `internal/corecontract`: los contratos
históricos de Runtime, Registry, Scheduler y Recovery no se modifican y el
paquete nuevo no importa componentes operativos. Esta separación evita ciclos
y evita presentar un `PID`, un `PGID` o el `RequestID` de inferencia como
autoridad del futuro protocolo.

Los valores `OwnerInstanceID`, `LARMRunID`, `ProcessInstanceID`,
`RegistrationID`, `SupervisorID`, `SupervisorInstanceID`, `RuntimeSessionID`,
`AuthorizationID`, `TransferID`, `IPCRequestID`, `AuthorityEpoch`,
`SupervisorSequence`, `KeyGeneration` y los fingerprints son tipos distintos.
Todos los IDs nuevos son UUIDv4; los nonces son de 32 bytes.

## Contratos e invariantes

- `RuntimeAuthorityRecord` y `AuthorityTransfer` modelan epochs monotónicos.
  Un epoch anterior queda fenced, uno futuro es desconocido y
  `TRANSFER_PENDING` bloquea una nueva operación física.
- `RuntimeSession` y `ProtocolEnvelope` vinculan owner, run, sesión, nonce,
  versión y `IPCRequestID`.
- `SpawnRegistration` separa el registro del proceso del `SpawnSpec`.
  `ArgumentVector` se conserva en orden y nunca se reconstruye por `ModelID`.
- `SpawnSpec` valida paths absolutos, límites, UTF-8, shell, `PATH`, allowlists,
  environment, working directory, digest y scope. La validación no abre ni
  ejecuta el binario y no elimina TOCTOU.
- `SIGNAL_AUTHORIZED`, `SIGNAL_ATTEMPTED`, `SIGNAL_RESULT` y
  `SIGNAL_COMMIT_UNKNOWN` son estados separados. Un commit incierto no se
  reintenta automáticamente y una autorización consumida no ejecuta otra
  syscall.
- `LEADER_ONLY`, `OBSERVED` y `CONFINED` son perfiles inmutables por
  registro. `OBSERVED` exige opt-in y enumeración completa declarada.
  `CONFINED` exige cgroup v2 sellado/verificable en Linux y es rechazado en
  macOS común. No existe downgrade automático.
- `PHYSICAL_TERMINATION_ATTESTED` es un hecho físico firmado. No equivale a
  `PROCESS_TERMINATION_VERIFIED`; la aceptación exige correlación cerrada y
  referencias de Registry, Scheduler, Runtime y journals.
- La atestación durable permanece histórica cuando la disponibilidad posterior
  del Supervisor se pierde.
- Integridad, firma, continuidad, actualidad, rollback y revocación son
  propiedades independientes. `INTEGRITY_KNOWN` no bloquea por sí solo en un
  perfil cooperativo; un perfil con freshness independiente bloquea si no puede
  demostrarla. Un rollback conocido, integridad inválida o clave revocada
  bloquean aceptación garantizada.
- Todos los digests usan SHA-256 con domain separation y representación
  determinista; los mapas se ordenan y los argumentos no se reordenan.

## Límites deliberados

Los validadores son puros: no usan `time.Now`, locks, sockets, IPC,
autenticación OS, persistencia, `kill`, `wait`, enumeración de procesos,
cgroups ni filesystem. No demuestran unicidad histórica, exclusión
concurrente, ownership físico, ausencia de descendientes nunca observados,
TOCTOU, anti-rollback simultáneo sin ancla externa ni exactly-once físico de
SIGNAL. Tampoco persisten argv/environment completos ni hashes simples de
secretos.

## Validación focalizada

```bash
go test ./internal/supervisorcontract
```

La suite de este paquete incluye fixtures Ed25519 únicamente para verificar
firmas; no genera ni instala claves de producción.

