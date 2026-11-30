# LARM-FIX-004 — Configuración de reasoning

## Contrato

Los tres campos son opcionales y no tienen defaults de LARM:

| Campo YAML | Valores aceptados | Argumento generado |
|---|---|---|
| `reasoning` | `on`, `off`, `auto` | `--reasoning <valor>` |
| `reasoning_format` | `auto`, `none`, `deepseek`, `deepseek-legacy` | `--reasoning-format <valor>` |
| `reasoning_effort` | `low`, `medium`, `high` | `--reasoning-effort <valor>` |

Por ejemplo:

```yaml
reasoning: "on"
reasoning_format: "deepseek"
reasoning_effort: "medium"
```

produce, en ese orden:

```text
--reasoning on --reasoning-format deepseek --reasoning-effort medium
```

La ausencia de un campo no genera su flag. LARM no infiere esfuerzo o formato,
no consulta capacidades del backend y no ejecuta procesos durante la
generación de argumentos.

## Diferencias semánticas

- `--reasoning` controla activación (`on`, `off`, `auto`).
- `--reasoning-format` selecciona la representación del razonamiento (`auto`,
  `none`, `deepseek` o `deepseek-legacy`).
- `--reasoning-effort` selecciona el nivel (`low`, `medium` o `high`).

No son intercambiables. La lista es el contrato que LARM valida, no una
afirmación de que todas las versiones de `llama-server` soporten todos los
flags o valores. La compatibilidad del binario debe verificarse por separado.

## Compatibilidad legacy

Antes de FIX-004, `reasoning` se serializaba como `--reasoning-format`; además,
`off` se convertía en `none`. Para no convertir silenciosamente un valor de
formato conocido, `reasoning: none`, `deepseek` y `deepseek-legacy` siguen
generando `--reasoning-format` y aparecen en `warnings`.

`reasoning: on`, que antes producía el error del backend
`Unknown reasoning format: on`, ahora significa activación y genera
`--reasoning on`. `off` y `auto` adoptan también la semántica nueva y el
Inspector advierte el cambio. Para conservar explícitamente los contratos
anteriores:

```yaml
reasoning_format: "none" # equivalente al antiguo reasoning: off
reasoning_format: "auto" # equivalente al antiguo reasoning: auto
```

No se reescriben archivos YAML automáticamente.

## `extra_args`

Los argumentos reasoning-only siguen siendo válidos cuando no existe el campo
tipado correspondiente:

```yaml
extra_args:
  - "--reasoning"
  - "on"
  - "--reasoning-effort=medium"
```

Si existe el campo tipado equivalente, LARM devuelve un conflicto explícito.
Se detectan tanto las formas separadas como `--flag=value`. La detección separa
el nombre del flag antes de comparar, por lo que no confunde un texto dentro
del valor de otro argumento. La política previa para flags no relacionados con
reasoning no cambia.

## Configuration Inspector

Los tres comandos reutilizan `backend.Args`, el único generador usado por
Runtime:

```bash
larm config validate --config PATH --format json
larm config inspect --config PATH --model MODEL --format json
larm config args --config PATH --model MODEL --format json
```

`validate`, `inspect` y `args` exponen `warnings` como array JSON. En texto se
muestran como líneas/valores `WARNING`. En modo JSON stdout sigue conteniendo
únicamente un documento JSON. Estos comandos son read-only y no invocan
`llama-server`, ni siquiera `--help`.

## Migración

1. Ejecutar `config inspect --format json` y revisar `warnings`.
2. Cambiar formatos legacy a `reasoning_format`.
3. Decidir de forma explícita si `off`/`auto` deben ser activación o formato.
4. Ejecutar `config args` y verificar que cada flag aparece una sola vez.
5. Probar el binario concreto del operador fuera de LARM siguiendo su contrato
   de versión; LARM no hace detección automática.

La configuración de producción no se modifica automáticamente.

