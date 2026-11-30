# Configuration Inspector

## Uso

```bash
larm config validate --config configs/models.yaml
larm config inspect --config configs/models.yaml
larm config inspect --config configs/models.yaml --model qwen3.8-27B
larm config args --config configs/models.yaml --model qwen3.8-27B
```

Todos aceptan:

```text
--format text
--format json
```

El formato predeterminado es `text`. `LARM_CONFIG` se usa como ruta
predeterminada si no se proporciona `--config`.

## Comandos

### `validate`

Carga YAML, expande variables, aplica los mismos defaults y ejecuta los
validadores del arranque. No inicia LARM, no carga GGUF y no invoca el binario
configurado. Por esto una validación correcta no certifica compatibilidad con
una versión concreta de `llama-server`.

### `inspect`

Muestra la representación efectiva del loader o, con `--model`, el runtime y un
modelo registrado exacto. La sección `provenance` separa:

- `explicit_fields`: hojas presentes en YAML;
- `resolved_variables`: hojas cuyo YAML contenía `${VARIABLE}`;
- `defaults_applied`: defaults conocidos que no estaban explícitos.

Los valores del modelo no son decisiones posteriores del Runtime. Por ejemplo,
un `host` vacío del modelo permanece vacío en `inspect`; el host loopback que
`backend.Args` usa al construir el comando se ve en `config args`.

### `args`

Muestra `executable` y `args` como límites de argumentos individuales. El
generador es `internal/backend.Args`, compartido con `internal/runtime`; no se
ejecuta el resultado y no se llama a `--help` ni `--version`.

El contrato incluye:

```json
{
  "args": ["--host", "127.0.0.1"],
  "dynamic_args": [],
  "redacted": false,
  "redactions": [],
  "representation": "complete argument array; executable is not invoked"
}
```

`dynamic_args` identifica valores que Runtime tendría que decidir al arrancar.
Actualmente es vacío porque no hay transformaciones dinámicas adicionales.

## JSON y errores

stdout contiene solo JSON. Un error tiene esta forma:

```json
{
  "error": {
    "code": "model_not_found",
    "message": "model \"missing\" does not exist in the loaded configuration"
  }
}
```

Los códigos principales son `usage_error`, `configuration_invalid` y
`model_not_found`. Los errores de configuración retornan código `1`; los errores
de uso, `2`.

## Seguridad

Campos y argumentos con nombres habituales de token, contraseña, secreto,
credencial, autorización, API key o private key se reemplazan por
`<redacted>`. La salida indica cuándo deja de ser una representación íntegra
ejecutable. No se vuelca el entorno.

La detección no es un escáner semántico de secretos: no cubre nombres
arbitrarios, valores secretos incluidos en rutas ni `extra_args` sin un flag
reconocible. No se ejecutan shell commands ni se interpretan los argumentos.

## Ausencia de efectos secundarios

Los comandos solo leen el YAML, variables referenciadas, metadatos de archivos
y certificados TLS cuando la configuración los exige. No crean procesos,
listeners, sockets administrativos, leases, journals, archivos de idempotencia
ni logs persistentes, y pueden ejecutarse mientras otra instancia de LARM está
activa.

