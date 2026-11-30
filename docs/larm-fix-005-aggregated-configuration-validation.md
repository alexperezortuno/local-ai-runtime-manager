# LARM-FIX-005 — Validación agregada de configuración

## Contrato

El loader expone:

```go
type ValidationIssue struct {
    Code    string `json:"code"`
    Path    string `json:"path"`
    Message string `json:"message"`
}

type ValidationReport struct {
    Errors   []ValidationIssue `json:"errors"`
    Warnings []ValidationIssue `json:"warnings"`
}
```

`Config.ValidateReport` aplica primero los defaults existentes y después
evalúa reglas independientes. `Config.Validate`, `Load` y `LoadReadOnly`
conservan sus firmas públicas y devuelven `ValidationError` cuando el informe
contiene errores.

Las rutas usan nombres YAML con índices de arrays y claves de modelo entre
comillas: `models["qwen3.8-27B"].context` y
`models["gpt-oss-20B"].extra_args[2]`. `$file` identifica el archivo completo
cuando no existe una estructura confiable.

Los códigos son estables y no contienen valores de configuración. Los mensajes
mantienen frases históricas donde era importante para consumidores existentes.

## Fases y dependencias

1. `os.ReadFile`, expansión `${VARIABLE}` y decodificación `yaml.v3`.
2. Defaults dependientes de la ruta y overrides `LARM_HOST`, `LARM_PORT` y
   `LARM_BINARY`.
3. Validación semántica agregada de server, LAN/auth/TLS, runtime, scheduler,
   capacity, proxy, recovery, admin y todos los modelos.
4. Warnings legacy de reasoning.
5. Solo con semántica válida, el loader de arranque puede ejecutar la
   comprobación existente de opciones del backend mediante `--help`.
6. Cuando las rutas TLS son confiables, se valida la pareja certificado/clave.

Un fallo de lectura, YAML o tipos termina la fase antes de crear un `Config`
confiable; no se fabrican errores semánticos secundarios. Un error semántico
no impide reportar otros campos o modelos independientes. La inspección nunca
ejecuta el backend.

## JSON y CLI

Una validación correcta conserva `valid: true`, `warnings: []` como textos y
las notas `BACKEND_PROBE NOT_PERFORMED`/compatibilidad. Añade:

```json
{
  "validation": {"errors": [], "warnings": []},
  "summary": {"errors": 0, "warnings": 1}
}
```

Ante errores se conserva el objeto singular:

```json
{
  "error": {"code": "configuration_invalid", "message": "..."},
  "errors": [{"code": "...", "path": "...", "message": "..."}],
  "warnings": ["..."],
  "validation": {"errors": [], "warnings": []},
  "summary": {"errors": 1, "warnings": 0}
}
```

`inspect` y `args` rechazan una configuración global inválida y devuelven el
mismo conjunto de diagnósticos; no producen una representación parcial ni
argumentos ejecutables. En texto `validate` imprime `VALID`, `CONFIG`,
diagnósticos y `SUMMARY` en stdout. El código de salida es cero solo sin
errores; warnings solos siguen siendo permitidos.

## Seguridad y efectos secundarios

Los diagnósticos sustituyen valores suministrados por variables de entorno
antes de que lleguen al error de `Load`, y la CLI aplica además la política de
redacción de FIX-003 para YAML y `extra_args`. No se vuelca el YAML, el
entorno, tokens, passwords o API keys. La limitación conocida es que un secreto
arbitrario escrito literalmente dentro de una ruta o de un argumento no puede
identificarse semánticamente.

La validación read-only solo lee el archivo, archivos de modelo/binario y
certificados cuando corresponde. No crea journals, idempotency stores,
listeners, procesos backend ni estado global mutable. El arranque llama a
`config.Load` antes de abrir journal, crear `Manager`, `Scheduler` o listeners.

## Compatibilidad

No se agregaron parámetros YAML ni reglas nuevas: las reglas provienen de
`Config.Validate`, `validateLAN`, reasoning FIX-004, conflictos de
`extra_args` y la comprobación de opciones llama.cpp ya existente. La
compatibilidad real del backend sigue separada y no se certifica mediante
`config validate`.
