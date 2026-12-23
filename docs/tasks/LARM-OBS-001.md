# LARM-OBS-001 — Runtime Performance and Model Switch Logging

## Status

Implemented. Observability is opt-in at process startup and does not add YAML
properties, API fields, scheduler semantics, or backend requests.

## CLI

```text
larm --config configs/models.yaml --log-tps
larm --config configs/models.yaml --log-model-switch
larm --config configs/models.yaml --log-tps --log-model-switch
```

Both flags default to `false` and are independent.

## Implementation

- `cmd/larm/main.go` parses flags.
- `internal/observability/logger.go` emits synchronized JSON records through the
  existing standard logger.
- `internal/api/proxy.go` emits one performance record after each terminal
  inference.
- `internal/inference/timing.go` extracts explicit usage and llama.cpp timing
  fields.
- `internal/inference/sse.go` extracts timing from each SSE data line while
  retaining only parser state.
- `internal/scheduler/scheduler.go` observes existing activation, eviction,
  start, and READY operations. It supports both runtime lifecycle modes because
  both use Scheduler activation.

## Validation

Automated:

```bash
go test ./...
go test -race ./...
go vet ./...
```

No real GGUF inference is part of automated tests.
