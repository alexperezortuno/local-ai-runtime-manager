# Runtime logging

LARM has two optional startup flags:

```bash
larm --config configs/models.yaml --log-tps
larm --config configs/models.yaml --log-model-switch
```

Flags are disabled by default, independent, and may be combined. Existing YAML
files remain valid.

## Performance records

With `--log-tps`, LARM writes one JSON record named `INFERENCE_PERFORMANCE` for
each terminal inference. It can contain `timestamp`, `request_id`, `lease_id`,
`process_instance_id`, `model_id`, `alias`, `model_file`, token counts,
`prompt_tps`, `generation_tps`, `prompt_duration_ms`, `generation_duration_ms`,
`ttft_ms`, `duration_ms`, `stream`, `outcome`, and `metrics_source`.
`model_file` is a GGUF basename. Prompts, completions, credentials, and
headers are never logged.

Example:

```json
{"event":"INFERENCE_PERFORMANCE","request_id":"...","model_id":"code-fast","model_file":"code.gguf","completion_tokens":42,"generation_tps":31.2,"stream":true,"outcome":"succeeded","metrics_source":"derived"}
```

The proxy preserves response bytes and does not poll llama-server. SSE parsing
keeps only the current line and timing values. Non-stream responses are copied
unchanged after extracting their JSON usage. Cancelled, interrupted, failed,
or malformed responses emit their outcome and only observed metrics.

## Metrics source and accuracy

The current integration has no separate llama-server metrics endpoint. When a
response includes `usage` and/or `timings` fields, LARM uses explicit
`prompt_n`, `prompt_ms`, `prompt_per_second`, `predicted_n`, `predicted_ms`,
and `predicted_per_second` values when valid. `metrics_source` is
`llama.cpp` for native rates. If completion tokens and the measured
first-byte-to-terminal interval exist, LARM derives generation TPS and labels
it `derived`. It never estimates tokens from characters and never uses total
request time as generation time. Missing values are omitted.

Prompt duration and prompt TPS are unavailable when the backend does not report
them. Older backends may therefore produce only duration, TTFT, or outcome.

## Model switch records

With `--log-model-switch`, records use:

`MODEL_SWITCH_BEGIN`, `MODEL_UNLOADING`, `MODEL_UNLOADED`, `MODEL_LOADING`,
`MODEL_READY`, `MODEL_SWITCH_COMPLETED`, and `MODEL_SWITCH_FAILED`.

Records include switch identity, previous and next model IDs, aliases and GGUF
basenames, lease ID when available, reason, durations, and outcome. Initial
loading uses `switch_reason: initial_load`. A completed event is emitted only
after the existing runtime `Start` operation returns READY. Reuse of an already
READY model emits nothing. Scheduler activation is the common source for
legacy and Supervisor lifecycle modes, so concurrent reuse does not create
duplicate switches.

## Limitations and operator validation

These logs are process logs, not a database, metrics server, or Prometheus
source. They are best-effort diagnostics and do not alter inference states,
FIFO, leases, Recovery, Supervisor, or ExecutionGate contracts.

Automated validation:

```bash
go test ./...
go test -race ./...
go vet ./...
```

Manual validation with a configured local llama-server:

```bash
go build -o ./bin/larm ./cmd/larm
./bin/larm --config configs/models.yaml --log-tps --log-model-switch
curl -sS http://127.0.0.1:8090/v1/chat/completions \
  -H 'content-type: application/json' \
  -d '{"model":"code-fast","messages":[{"role":"user","content":"ping"}],"stream":false}'
```

Run a second request with `stream:true`, then switch to another configured
model. Inspect only sanitized JSON records in the LARM process log. This is
real inference validation and requires an operator-provided llama-server and
GGUF files.
