# LARM-FIX-006 — Clasificación de errores de arranque

## Resultado

LARM añade `ProcessInstance.backend_error_classification` como campo opcional
en el contrato existente. Se persiste junto con `startup_output_diagnostic` y
se expone automáticamente en:

- `GET /api/v1/processes`
- `GET /api/v1/processes/{process_instance_id}`

No hay endpoint nuevo, cambio de código HTTP, retry automático ni cambio en
Scheduler, Recovery o el ciclo de vida.

## Contrato

```json
{
  "process_instance_id": "00000000-0000-4000-8000-000000000001",
  "category": "permanent",
  "code": "invalid_argument_value",
  "retryable": false,
  "confidence": "high",
  "source": "mixed",
  "message": "The backend rejected an argument value.",
  "recommendation": "Review the configured backend arguments and use a supported value."
}
```

`retryable` es informativo. `true` indica potencial transitoriedad, `false`
que repetir sin cambios no se recomienda y `null` que la evidencia o las
condiciones externas no permiten decidir. Nunca autoriza un reintento.

## Catálogo

| Código | Categoría | Retryable |
|---|---|---|
| `unsupported_argument` | `permanent` | `false` |
| `invalid_argument_value` | `permanent` | `false` |
| `model_file_not_found` | `permanent` | `false` |
| `backend_binary_not_found` | `permanent` | `false` |
| `unsupported_model_architecture` | `permanent` | `false` |
| `invalid_model_format` | `permanent` | `false` |
| `permission_denied` | `permanent` | `false` |
| `address_in_use` | `transient` | `true` |
| `startup_timeout` | `transient` | `true` |
| `memory_exhausted` | `resource` | `null` |
| `gpu_memory_exhausted` | `resource` | `null` |
| `unknown_backend_error` | `unknown` | `null` |

La validación del contrato rechaza combinaciones inconsistentes de código,
categoría o `retryable`.

## Clasificación y prioridad

La función pura `classifyBackendError` usa, en este orden:

1. Errores estructurados de spawn, timeout y campos persistidos.
2. Patrones específicos del mensaje ya sanitizado.
3. Evidencia residual de fallo para `unknown_backend_error`; el exit code solo
   nunca identifica una causa raíz.

Patrones reconocidos:

- `Unknown argument`, `Unrecognized option` →
  `unsupported_argument`.
- `Unknown reasoning format`, `Invalid argument value` →
  `invalid_argument_value`.
- `model ... not found`, `failed to load/open model`, `no such file` asociado
  al modelo → `model_file_not_found`.
- spawn con `os.ErrNotExist` → `backend_binary_not_found`.
- `Unsupported model architecture` →
  `unsupported_model_architecture`.
- `Invalid model format` → `invalid_model_format`.
- `Permission denied` o spawn con `EACCES` → `permission_denied`.
- `Address already in use` → `address_in_use`.
- timeout estructurado o `startup_timeout` → `startup_timeout`.
- `Failed to allocate GPU buffer` → `gpu_memory_exhausted`; tiene prioridad
  sobre OOM genérico.
- `Out of memory`, `Cannot allocate memory`, `Memory allocation failed` →
  `memory_exhausted`.

Coincidencias incompatibles devuelven `unknown_backend_error`. Se ignoran
mensajes marcados como warning/información y patrones negados. Los patrones
son deliberadamente específicos; `error`, `failed` e `invalid` solos no
clasifican.

## Evidencia y confianza

| Evidencia | Confianza |
|---|---|
| Spawn/timeout estructurado o salida específica completa, no truncada y definitiva | `high` |
| Patrón específico en captura `partial`, `expired`, `truncated` o no definitiva | `medium` |
| Solo estado de fallo, exit code, captura `empty` o `unavailable` | `low` |

`complete` no garantiza por sí mismo una causa. La captura `empty` o
`unavailable` no inventa texto. La captura `partial`, `expired` y `truncated`
no se presenta como evidencia definitiva.

La clasificación inicial puede ser provisional. El mismo flujo de
`refreshStartupOutputDiagnostic` la actualiza cuando finaliza el drenaje. La
correlación exige el mismo `ProcessInstanceID`; un diagnóstico o clasificación
de menor calidad no reemplaza evidencia final.

## Seguridad

Solo se usa el derivado sanitizado de FIX-002. `message` y `recommendation`
son plantillas controladas; no incluyen stdout/stderr, rutas, argumentos ni
errores arbitrarios. La sanitización existente elimina ANSI, controles y
marcadores conocidos de secretos, pero sigue siendo heurística y no detecta
secretos codificados o incrustados sin marcadores.

## Históricos y arranque correcto

El campo es un puntero opcional. Journals anteriores se leen sin cambios y
mantienen ausencia de clasificación. Los arranques `READY` no reciben
clasificación; tampoco se clasifican errores de inferencia activa posteriores
al arranque.

## Validación

```bash
go test ./...
go test -race ./...
go vet ./...
git diff --check
```

No se ejecutan modelos GGUF reales. Las pruebas usan fixtures sintéticos y
backends simulados.
