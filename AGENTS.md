# Relay

## Antes de editar

- Si están disponibles, leé `brief.md`, `design.md` y `plan.md` en `.spec/relay/`. Identificá el punto, sus dependencias y los criterios de aceptación que vas a comprobar.
- Para ejecutar el plan aprobado, usá `sdd-implement`. Respetá el orden de los puntos y la política de commits del flujo que te invoca.
- Revisá el estado de Git y preservá los cambios ajenos. Limitá cada cambio al punto en curso.
- Escribí los mensajes de commit en inglés. Mantené `.spec/` fuera de Git.

## Arquitectura

- Mantené un único ejecutable en Go para Windows y Linux. Usá Bubble Tea v2 para la terminal y el mismo binario en modo servidor para el MCP interno.
- Centralizá las decisiones de sesión, selección y escritura en el coordinador. Usá el mismo recorrido para la terminal y el MCP. Aislá los comandos, formatos y capacidades de cada CLI en su adaptador.
- Usá las suscripciones autenticadas de Claude Code, Codex y Antigravity. Conservá sus permisos, reglas, skills y servidores MCP. No copies instalaciones, guardes credenciales ni modifiques la configuración permanente de las CLI.
- Descubrí los modelos en cada harness. Priorizá la elección puntual sobre la de sesión y esta sobre los valores predeterminados. Si se agota la cuota, pausá la tarea hasta que el usuario decida cómo continuar.
- Permití un solo escritor por proyecto, incluido el orquestador. Serializá también las operaciones cuya ejecución de solo lectura no puedas garantizar. Usá el directorio compartido sin worktrees.

## Verificación

- Antes de ampliar la interfaz, demostrá la delegación entre proveedores con y sin `sdd-implement`. Verificá el modelo efectivo y la vuelta del resultado al hilo original.
- Probá el comportamiento local con procesos simulados y repositorios temporales. Reservá las suscripciones reales para comprobar integraciones.
- Cuando exista el módulo Go, ejecutá las pruebas del cambio. Para validar el conjunto, corré `go test ./...`, `go vet ./...` y `go build ./cmd/relay`.
- Registrá por separado los resultados de Windows y Linux. Indicá qué integraciones quedaron sin verificar. Una compilación cruzada por sí sola no demuestra que la terminal funcione en el sistema de destino.
