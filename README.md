# clothes-print-agent

Agente local de impresión multiplataforma (Windows / Linux / macOS) para **Clothes System**. Expone una API HTTP local en `127.0.0.1:19191` con interfaz en bandeja del sistema (System Tray), protección de instancia única e instaladores automatizados para Windows y Linux (`CGO_ENABLED=0` en Linux y Windows).

## Filosofía: «Agente Tonto, Servidor Inteligente»

Toda la lógica de negocio, plantillas de tickets/etiquetas y generación de bytes ESC/POS o PDF vive en el servidor Laravel (`clothes-system`). Este agente únicamente:

1. Lista las impresoras disponibles en la máquina.
2. Verifica origen (CORS + Private Network Access) y autenticación por token.
3. Deduplica trabajos repetidos por `job_id` durante 3 segundos.
4. Entrega bytes crudos (`raw`), documentos PDF (`pdf`) o pulsos de cajón de dinero al driver local del sistema operativo.

## Arquitectura

```text
cmd/agent/              Entrypoint CLI, flags, logging slog y apagado graceful
internal/config/        Carga y validación de config.json, variables de entorno y bind estricto
internal/driver/        Interfaz PrinterDriver, factory por SO (build tags), CupsUnixAdapter (Linux/macOS vía CUPS), WindowsSpoolerAdapter (Windows vía WinSpool + SumatraPDF silencioso) y StubDriver
internal/instance/      Guardia de instancia única (flock en Unix, mutex nombrado Win32 en Windows)
internal/jobs/          Deduplicador en memoria por job_id (TTL de 3s, release en error)
internal/security/      Middleware CORS/PNA estricto y emparejamiento (código 6 dígitos + SHA-256 + hook OnChange)
internal/server/        Router HTTP /v1/* y validación estricta de payloads
internal/tray/          Controlador de bandeja (Adapter TrayBackend sobre fyne.io/systray, modo headless y Strategy Clipboard)
packaging/linux/        Unidad systemd --user, entrada .desktop, build-deb.sh e install.sh sin sudo
packaging/windows/      Script Inno Setup 6 (installer.iss) con auto-inicio HKCU y aviso de licencia SumatraPDF
```

## Endpoints HTTP

Todos los endpoints validan el header `Origin` antes del ruteo y responden `OPTIONS` con soporte **Private Network Access** (`Access-Control-Allow-Private-Network: true`).

| Método | Ruta | Auth | Descripción |
| --- | --- | --- | --- |
| `GET` | `/v1/health` | Opcional | Estado del agente, OS/arch, versión, `paired_count` y `authenticated` |
| `POST` | `/v1/pair` | No | Canjea un código de 6 dígitos (un solo uso, TTL 5 min) por un token |
| `GET` | `/v1/printers` | `X-Agent-Token` | Lista impresoras detectadas por el driver |
| `POST` | `/v1/print` | `X-Agent-Token` | Envía un trabajo `raw` o `pdf` en Base64 (máx. 10 MB, 1..60 copias) |
| `POST` | `/v1/drawer/open` | `X-Agent-Token` | Envía pulso ESC/POS (`1B 70 <pin> <on> <off>`) para abrir el cajón |

### Ejemplos

**Health:**

```bash
curl -H "Origin: http://localhost:8000" http://127.0.0.1:19191/v1/health
```

**Emparejamiento:**

```bash
curl -X POST http://127.0.0.1:19191/v1/pair \
  -H "Origin: http://localhost:8000" \
  -H "Content-Type: application/json" \
  -d '{"code":"123456","label":"Caja Principal"}'
```

**Impresión RAW:**

```bash
curl -X POST http://127.0.0.1:19191/v1/print \
  -H "Origin: http://localhost:8000" \
  -H "X-Agent-Token: <TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"job_id":"ticket-001","printer_name":"POS-80","format":"raw","content_base64":"G0BIb2xhCg==","copies":1}'
```

**Impresión PDF:**

```bash
curl -X POST http://127.0.0.1:19191/v1/print \
  -H "Origin: http://localhost:8000" \
  -H "X-Agent-Token: <TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"job_id":"etq-001","printer_name":"POS-80","format":"pdf","content_base64":"<PDF_BASE64>","copies":2,"paper":{"width_mm":80,"height_mm":200}}'
```

**Apertura de cajón:**

```bash
curl -X POST http://127.0.0.1:19191/v1/drawer/open \
  -H "Origin: http://localhost:8000" \
  -H "X-Agent-Token: <TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"printer_name":"POS-80","pin":0,"on_time":25,"off_time":250,"job_id":"drawer-001"}'
```

## Flags CLI

| Flag | Default | Descripción |
| --- | --- | --- |
| `--config-dir` | Dir. de config del SO (`clothes-print-agent`) | Carpeta donde residen `config.json` y `tokens.json` |
| `--allowed-origins` | `""` | Lista separada por comas de orígenes CORS adicionales |
| `--allow-dev-tunnels` | `false` | Permite orígenes `https://*.trycloudflare.com` |
| `--stub-printer` | `""` | Expone una impresora virtual stub con el nombre indicado (si se omite, usa automáticamente el driver nativo CUPS en Linux/macOS o WinSpool en Windows) |
| `--sumatra-path` | `""` | Ruta explícita opcional a `SumatraPDF.exe` para impresión PDF silenciosa en Windows |
| `--headless` | `false` | Ejecuta el agente sin ícono en la bandeja del sistema (también se activa automáticamente si no hay sesión gráfica/D-Bus) |
| `--version` | `false` | Imprime la versión compilada y finaliza |

## Variables de entorno

- `AGENT_ALLOWED_ORIGINS`: orígenes CORS adicionales separados por coma.
- `AGENT_ALLOW_DEV_TUNNELS`: si vale `true`, habilita `https://*.trycloudflare.com`.
- `AGENT_SUMATRA_PATH`: ruta explícita opcional a `SumatraPDF.exe` en Windows (sobrescrita por `--sumatra-path`).
- `AGENT_HEADLESS`: si vale `true`, desactiva la bandeja del sistema.

## Formato de `config.json`

Ubicado en `--config-dir` (por defecto `<UserConfigDir>/clothes-print-agent/config.json`):

```json
{
  "listen_addr": "127.0.0.1:19191",
  "allowed_origins": [
    "https://mi-roperia.example.com"
  ],
  "allow_dev_tunnels": false,
  "sumatra_path": ""
}
```

## Seguridad

- **Loopback estricto**: `config.ValidateListenAddr` y `net.Listen("tcp4", ...)` obligan a escuchar exclusivamente en `127.0.0.1` (por defecto `127.0.0.1:19191`).
- **CORS y PNA**: solo se aceptan orígenes configurados exactamente o con wildcard de subdominio válido (se rechazan `*` y `null`). Cualquier origen no autorizado recibe `403 origin_forbidden` antes de llegar al router.
- **Tokens con SHA-256**: el agente nunca almacena tokens en texto plano. `tokens.json` se escribe de forma atómica con permisos `0600` guardando únicamente el hash SHA-256 y se valida en tiempo constante (`crypto/subtle`).
- **Códigos de emparejamiento**: 6 dígitos aleatorios (`crypto/rand`), TTL de 5 minutos, un solo uso y rotación automática tras 5 intentos fallidos.
- **Límites de payload**: 64 KiB en `/v1/pair` y `/v1/drawer/open`, 10 MiB en `/v1/print`, máximo 60 copias por trabajo.

## Desarrollo, pruebas y compilación

```bash
# Ejecutar pruebas con race detector
go test -v -race ./...

# Análisis estático
go vet ./...

# Ejecutar en modo desarrollo con impresora stub
go run ./cmd/agent --stub-printer POS-80 --allow-dev-tunnels

# Build local
go build -o bin/clothes-print-agent ./cmd/agent

# Compilación cruzada (CGO_ENABLED=0)
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags "-H=windowsgui" -o bin/clothes-print-agent-windows-amd64.exe ./cmd/agent
CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -o bin/clothes-print-agent-linux-amd64 ./cmd/agent
CGO_ENABLED=0 GOOS=darwin  GOARCH=arm64 go build -o bin/clothes-print-agent-darwin-arm64 ./cmd/agent
```

## Instalación en equipos de mostrador (Releases)

Los artefactos se publican con nombres estables en GitHub Releases (`releases/latest/download/`) junto con `SHA256SUMS.txt`:

- **Windows 10/11 (`.exe` sin UAC):** `clothes-print-agent-windows-amd64-setup.exe` (instalador Inno Setup por usuario en `%LOCALAPPDATA%\ClothesPrintAgent`, auto-inicio en `HKCU\...\Run` y `tools\SumatraPDF.exe` incluido para etiquetas PDF silenciosas).
- **Linux Mint / Ubuntu (`.deb`):** `clothes-print-agent-linux-amd64.deb` (`sudo apt install ./clothes-print-agent-linux-amd64.deb` — instala `/usr/bin/clothes-print-agent`, servicio `systemd --user` global y recomienda `cups-client` + `xclip | xsel | wl-clipboard`).
- **Linux portable sin `sudo`:** `install-linux.sh` (instala en `~/.local/bin/clothes-print-agent` y habilita `systemd --user`; soporta `--uninstall`).

## Bandeja del Sistema (System Tray)

- Muestra estado del servicio (`Activo`, `127.0.0.1:19191` y cantidad de navegadores vinculados).
- **Copiar código:** copia el código de 6 dígitos al portapapeles (auto-renueva si venció o le quedan menos de 30 s).
- **Generar nuevo código:** fuerza la rotación manual del código de vinculación.
- **Impresoras detectadas:** submenú dinámico (hasta 20 entradas) + acción **Actualizar impresoras**.
- **Salir:** apaga ordenadamente el servidor HTTP local y cierra el ícono.
