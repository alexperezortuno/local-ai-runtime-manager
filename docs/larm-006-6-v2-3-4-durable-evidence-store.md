# LARM-006.6.V2.3.4 — Durable Evidence Store

`internal/supervisorstore` implementa un Store durable, cooperativo y
append-only para los contratos de `internal/supervisorcontract`.

## Uso

```go
store, err := supervisorstore.Initialize(
    "/private/path/supervisor-store",
    supervisorcontract.SupervisorID("...uuid-v4..."),
    supervisorstore.Options{},
)
defer store.Close()

result, err := store.Commit(supervisorstore.RecordInput{
    RecordType: supervisorstore.RecordSupervisorIdentity,
    RecordID:   "...uuid-v4...",
    Timestamp:  suppliedUTC,
    Payload:    supervisorstore.SupervisorIdentity{...},
})
```

`Open` solo abre un Store ya existente. No crea un directorio vacío. El Store
debe cerrarse y reabrirse después de `ErrCommitUncertain`; no se reintenta el
commit ciegamente.

## Garantías

- frames length-prefixed con CRC y envelope versionado;
- hash-chain `PreviousDigest`/`RecordDigest`;
- `File.Sync` antes de publicar estado;
- `flock` sobre `store.lock`, estable frente a cambios del journal;
- límites de 16 MiB por envelope y 8 MiB por payload;
- replay determinista y rechazo fail-closed de tipos desconocidos;
- preservación de evidencia aunque la correlación esté abierta;
- índices reconstruidos desde journal, no solo memoria;
- sin compactación, garbage collection ni eliminación de evidencia.

## No hace

El Store no inicia procesos, no ejecuta señales o `wait`, no obtiene identidades
físicas del OS, no abre sockets, no integra Runtime/Scheduler/Recovery,
no administra leases y no convierte evidencia física en aceptación semántica.

## Validación focalizada

```bash
go test ./internal/supervisorstore -count=1
```

La compatibilidad Linux se comprobó mediante compilación cruzada; no equivale a
ejecución real de tests Linux.
