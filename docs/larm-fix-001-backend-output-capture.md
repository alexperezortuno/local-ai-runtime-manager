# LARM-FIX-001 — Captura interna de stdout/stderr del backend

## Alcance

`internal/runtime.startProcess` conecta stdout y stderr de cada backend a
capturas independientes en memoria. La captura se configura antes de
`cmd.Start()` y no cambia los argumentos de `llama-server`, incluido
`--log-file`.

La consulta interna es:

```go
Manager.CapturedOutput(processInstanceID)
```

Devuelve dos copias independientes, identificadas por
`ProcessInstanceID`, `ModelID`, PID y stream (`stdout` o `stderr`). No existe
un endpoint HTTP ni un volcado automático en journals, logs generales o
respuestas.

## Límites y retención

- Capacidad: 64 KiB por stream y por proceso.
- Cuando se supera el límite se conservan los bytes más recientes y
  `Truncated` queda en `true`.
- Cada lectura devuelve una copia; el consumidor no puede modificar el buffer
  interno.
- Durante la ejecución se consulta el proceso activo.
- Después de terminar se conserva como máximo el último proceso terminal por
  modelo. El siguiente ciclo de ese modelo libera la captura anterior.
- La retención máxima queda acotada por la cantidad de modelos configurados;
  los ciclos repetidos no acumulan buffers.

No se añade ninguna propiedad YAML.

## Concurrencia y `cmd.Wait()`

Cada stream usa un `os.Pipe()` explícito: el extremo `*os.File` de escritura se
asigna a `cmd.Stdout` o `cmd.Stderr` y un lector propio alimenta el writer
limitado con `sync.RWMutex`. Las escrituras y snapshots concurrentes son
seguras. El writer nunca escribe a disco.

`cmd.Wait()` continúa ejecutándose una sola vez en la goroutine supervisora.
Como los destinos son archivos explícitos, `os/exec` no instala copiadores
internos y el resultado de `cmd.Wait()` se publica al finalizar el líder. La
captura se drena en paralelo durante como máximo 100 ms después de ese
resultado. La evidencia de terminación sigue dependiendo de la identidad
verificada, `Wait()` y la observación del grupo/descendientes; la salida
capturada no autoriza señales, recovery ni estados terminales.

`CapturedOutput` puede ser parcial mientras el drenaje está pendiente. Si un
descendiente conserva un descriptor, se cierran los lectores al vencer el
límite y el estado interno de captura queda `expired`; esto no se expone en
HTTP ni journals. `Truncated` solo significa superar 64 KiB y no se usa como
evidencia de terminación física.

## Seguridad

stdout y stderr son datos no confiables. LARM no los interpreta como
instrucciones, identidad, evidencia de terminación ni autorización de
Recovery. Pueden contener prompts, respuestas, credenciales o información
operativa; por eso permanecen en memoria, no se persisten y no se publican
automáticamente. El operador debe tratarlos como sensibles.

## Validación automatizada

Las pruebas de `internal/runtime/process_output_test.go` cubren salida de
ambos streams, fallo inmediato con `Unknown reasoning format: on`, truncado,
alto volumen, snapshots concurrentes, procesos sin salida, descendientes con
descriptores heredados y retención por ciclos.

## Validación real pendiente

La ejecución con un GGUF Qwen3.8-27B requiere intervención del operador para
evitar tocar `configs/models.yaml` y una instancia de producción. Debe usarse
una copia temporal de la configuración, con journal, puertos y `log_file`
temporales y exclusivos. La consulta de `CapturedOutput` es interna y no se
expone por HTTP; la verificación debe realizarse desde un componente de
Runtime instrumentado o un depurador autorizado, sin copiar el contenido a
logs persistentes.
