# Process Lifecycle Supervisor V2.3.5

## Uso

```bash
go build ./cmd/larm-process-supervisor
larm-process-supervisor init --config configs/supervisor.example.yaml
larm-process-supervisor validate --config configs/supervisor.example.yaml
larm-process-supervisor serve --config configs/supervisor.example.yaml
larm-process-supervisor version
```

`init` rechaza cualquier path existente. `validate` no abre el Store, ejecuta
procesos ni crea sockets. `serve` requiere un Store válido y permanece en
foreground. El shutdown administrativo se rechaza mientras haya procesos
activos; SIGKILL del Supervisor produce pérdida de observación no recuperable
por un Supervisor posterior.

La configuración es independiente de `configs/models.yaml`. Los paths del
ejemplo son ilustrativos: cree un directorio privado para el socket y cambie
los paths antes de uso real. No se versionan credenciales.

## API operativa

El cliente reutilizable está en `internal/supervisoripc.Client`. Las
operaciones soportadas son `HELLO`, `GET_CAPABILITIES`, `GET_STATUS`,
`ACQUIRE_AUTHORITY`, `BEGIN_AUTHORITY_TRANSFER`,
`COMPLETE_AUTHORITY_TRANSFER`, `REGISTER`, `SPAWN`, `SIGNAL`, `GET_PROCESS`,
`LIST_PROCESSES`, `GET_EVIDENCE`, `BIND_CORRELATION`, `CLOSE_CORRELATION`,
`ACKNOWLEDGE`, `GET_CHECKPOINT` y `GET_DIAGNOSTICS`.

No existe `EXEC`, shell, HTTP, TCP ni señal por PID arbitrario. La desconexión
del cliente no mata procesos.

## Pruebas focalizadas

```bash
go test ./internal/supervisor
go test ./internal/supervisoripc
go test ./internal/supervisorstore
go test ./internal/supervisorcontract
go test -race ./internal/supervisor ./internal/supervisoripc
```

No se ejecuta `llama-server` ni ningún modelo GGUF.
