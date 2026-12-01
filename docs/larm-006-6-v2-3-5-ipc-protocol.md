# IPC V2.3.5

El transporte es exclusivamente un Unix Domain Socket local. Cada frame es:

```text
uint32 big-endian length
length bytes: JSON Envelope
```

El límite es configurable y se valida antes de asignar el payload. Frames
incompletos, sobredimensionados, JSON inválido, `ProtocolVersion` incompatible
y `MessageType` desconocido se rechazan. La respuesta conserva
`IPCRequestID`.

El envelope contiene `ProtocolVersion`, `MessageType`, `IPCRequestID`,
`RuntimeSessionID`, `OwnerInstanceID`, `LARMRunID`, `SessionNonce`,
`Operation`, `Payload` y códigos de error. `HELLO` crea una sesión durable;
las operaciones físicas requieren autoridad activa, sesión y epoch coherentes.

Linux valida `SO_PEERCRED`; Darwin valida `getpeereid`. Esto es autenticación
cooperativa del peer y no aislamiento contra procesos same-UID. El socket se
crea sólo en un directorio privado, modo 0600, y no se elimina si ya existía:
un residual o socket ajeno requiere intervención explícita.

Los errores IPC son genéricos y no incluyen payloads, claves privadas,
environment, argv ni output. Diagnósticos exponen únicamente estado y tamaños
de captura, nunca el contenido capturado.
