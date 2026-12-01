# LARM-FIX-007 — Archivos temporales huérfanos

## Uso

```bash
larm maintenance inspect --config configs/models.yaml
larm maintenance inspect --config configs/models.yaml --format json
larm maintenance cleanup --config configs/models.yaml
larm maintenance cleanup --config configs/models.yaml --apply
```

`inspect` es read-only. `cleanup` es dry-run por defecto. `--apply` es una
autorización explícita, pero en esta versión devuelve rechazo porque no existe
una exclusión segura de toda instancia activa de LARM. No se elimina ningún
archivo con ninguno de estos comandos.

La salida JSON mantiene stdout exclusivamente como un documento JSON. Los
errores de carga de configuración también se emiten como JSON cuando se
solicita `--format json`.

## Alcance autorizado

El scanner deriva estas raíces del config cargado:

* `dirname(recovery.journal_path)`;
* `dirname(scheduler.idempotency_store)`.

Solo reconoce los patrones implementados realmente por LARM:

* `.larm-inference-journal-*`;
* `.larm-idempotency-*`;
* `.larm-recovery-operator-*`.

No recorre subdirectorios, no usa glob sobre el filesystem completo y no sigue
symlinks. Las rutas exactas de configuración, journals, leases/idempotencia,
modelos, logs, runtime binary, certificados, claves y socket administrativo
se registran como `protected` cuando existen, pero no son candidatos.

`.larm-capability-*` pertenece al cliente administrativo, que puede recibir un
path arbitrario y no tiene raíz derivable del config de `larm`. `.registry-*.tmp`
pertenece al coordinador separado y tampoco tiene una raíz configurada por este
comando. Ambos quedan inventariados en
[`evidence/LARM-FIX-007-design.md`](../evidence/LARM-FIX-007-design.md), pero
fuera del alcance operativo para evitar ampliar la autoridad del scanner.

## Clasificación

| Clase | Regla |
|---|---|
| `active` | Reservada para evidencia explícita de una operación activa; no se inventa en esta versión |
| `orphan` | Requiere ownership persistente, identidad de instancia y exclusión verificable; no se produce actualmente |
| `protected` | Persistencia, recuperación, auditoría, modelos, logs, credenciales o configuración |
| `unknown` | Temporal reconocido sin evidencia suficiente; incluye symlinks, hard links y tipos no regulares |

Solo `orphan` puede ser elegible. Por tanto `bytes_potential` y `eligible` son
cero con el contrato actual, incluso para temporales antiguos o vacíos.

## Qué hace y qué no hace

La inspección usa `ReadDir` y `Lstat`, no abre el contenido de los temporales,
no crea journals/leases, no inicia listeners y no ejecuta el backend. Registra
tamaño lógico, modificación, clasificación, motivo y la identidad física
observada (device, inode y número de enlaces cuando el sistema la expone).
Los resultados y errores se ordenan determinísticamente.

El tamaño lógico no equivale a espacio físico recuperado. No se reporta ningún
archivo como eliminado: `deleted` y `bytes_deleted` solo podrían aumentar
después de una eliminación confirmada, funcionalidad que está bloqueada.

## TOCTOU y exclusión

Una comprobación `Lstat` seguida de `os.Remove` no sería atómica contra
reemplazos, symlinks, hard links, cambios de permisos o creación concurrente.
Además, los nombres actuales no contienen PID, `LARMInstanceID`, start
identity, lease ni fingerprint. No existe un lock global aprobado que abarque
el proceso LARM y maintenance durante toda la operación. No se introdujo uno.

Por esas dos razones `cleanup --apply` rechaza la operación antes de intentar
eliminar. No se usa `rm -rf`, shell externo ni eliminación recursiva; tampoco
se eliminan directorios.

## Procedimiento de validación del operador

1. Ejecutar `maintenance inspect --format json` y conservar la salida.
2. Confirmar que las rutas y patrones están dentro de los directorios
   esperados y que journals, leases y configuración aparecen como `protected`.
3. Revisar `errors`, `rejection_reasons`, `eligible`, `bytes_potential`,
   `dry_run` y la identidad física registrada.
4. No interpretar antigüedad, tamaño o PID como ownership.
5. Si se necesita eliminación efectiva, abrir primero una revisión
   arquitectónica para definir ownership y exclusión; no sustituirla por una
   comprobación puntual.

El inventario, las ventanas de fallo y las limitaciones de macOS/Linux están
en [`evidence/LARM-FIX-007-design.md`](../evidence/LARM-FIX-007-design.md).
