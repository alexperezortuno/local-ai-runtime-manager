# LARM-FIX-002 — Diagnósticos de arranque del backend

## Resultado

Los fallos de arranque conservan `startup_error` y `startup_diagnostic` y ahora
añaden, de forma compatible, `startup_output_diagnostic` en el
`ProcessInstance`. El endpoint existente de procesos lo expone sin crear
endpoints de buffers:

```json
{
  "process_instance_id": "…",
  "startup_diagnostic": "BACKEND_EXITED",
  "startup_error": "startup_error",
  "startup_output_diagnostic": {
    "process_instance_id": "…",
    "source": "stderr",
    "capture_state": "complete",
    "message": "Unknown reasoning format: on",
    "definitive": true
  }
}
```

`source` es `stderr`, `stdout` o `none`. stderr tiene prioridad; stdout se
utiliza solo cuando stderr está vacío. `capture_state` distingue:

| Estado | Significado |
|---|---|
| `complete` | Ambos streams llegaron a EOF dentro del límite. |
| `partial` | El snapshot se obtuvo mientras el drenaje seguía activo. |
| `expired` | El drenaje alcanzó su límite y cerró los lectores. |
| `empty` | Captura completa sin bytes en ninguno de los streams. |
| `unavailable` | No hubo proceso/captura utilizable, por ejemplo, fallo de spawn. |

`truncated` continúa significando exclusivamente que el stream superó 64 KiB.
`definitive` solo es `true` para una captura completa, no truncada y con
mensaje. Una salida parcial, expirada o truncada no se presenta como causa
definitiva.

## Seguridad

El mensaje es una derivación de un máximo de 4096 bytes. Se eliminan ANSI/OSC y
caracteres de control, y se sustituyen valores asociados a autorización,
Bearer, tokens, contraseñas, secretos, API keys, credenciales y prompts. Los
buffers completos siguen siendo volátiles y nunca se escriben en journals ni se
devuelven por API.

La sanitización es heurística: no puede detectar secretos arbitrarios
codificados o sin marcadores reconocibles. En esos casos el consumidor debe
tratar el mensaje como no confiable; el error genérico original sigue
conservado.

## Ciclo de vida

El snapshot inicial se deriva sin esperar a `cmd.Wait()` ni al drenaje. Después,
una tarea acotada espera únicamente `drainDone` y actualiza el mismo
`ProcessInstanceID`. No bloquea `Start`, `watch`, `terminate` ni Recovery. La
actualización comprueba la identidad de instancia antes de persistir, por lo
que dos ciclos del mismo modelo no comparten diagnóstico.

No se modifica la semántica de terminación, identidad, ownership, Recovery,
Scheduler, leases, reintentos ni `log_file`.

## Validación real para el operador

No ejecutar con GGUF real sin autorización. En un checkout aislado y con una
configuración de validación ya preparada:

```bash
LARM_REAL_VALIDATION=1 \
LARM_REAL_VALIDATION_CONFIG=/ruta/config-validacion.yaml \
LARM_REAL_VALIDATION_MODEL=qwen3.8-27B \
go test ./internal/runtime -run TestOptInRealManagerCapturedOutput -count=1 -v
```

La prueba debe fallar el arranque de forma esperada y verificar:

- `ProcessInstanceID`, PID, PGID e identidad verificada;
- `startup_output_diagnostic.process_instance_id` igual al de la instancia;
- `source=stderr`, `capture_state=complete`, `definitive=true`;
- mensaje sanitizado que contiene `Unknown reasoning format: on`;
- `ExitCode=1`, `WaitError=nonzero_exit` y proceso ausente.

Registrar stdout/stderr y el journal solo según el procedimiento del operador.
Las demás validaciones formales del operador permanecen pendientes.
