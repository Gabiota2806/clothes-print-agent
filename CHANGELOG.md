# Changelog

Todos los cambios notables en `clothes-print-agent` se documentan en este archivo.

El formato sigue [Keep a Changelog](https://keepachangelog.com/es-ES/1.1.0/).

## [Unreleased]

### Added
- **Adaptador WinSpool Windows (`TASK-183` / `VC-291`)**:
  - `WindowsSpoolerAdapter` (`internal/driver/winspool_core.go`, `internal/driver/winspool_windows.go`, `internal/driver/platform_windows.go`, build tag `//go:build windows`) con carga segura de `System32\winspool.drv` vía `kernel32.dll` (`GetSystemDirectoryW`) manteniendo `0` dependencias externas en `go.mod`.
  - Descubrimiento de impresoras locales y de red (`EnumPrintersW` Level 2 `PRINTER_INFO_2W` con `PRINTER_ENUM_LOCAL | PRINTER_ENUM_CONNECTIONS` + `GetDefaultPrinterW`), mapeo de `PRINTER_STATUS_*` / `WORK_OFFLINE` / `cJobs` a estados normalizados (`idle`, `printing`, `disabled`, `error`, `unknown`) y validación de nombres Windows (espacios, paréntesis, rutas UNC y UTF-8).
  - Impresión RAW atómica (`OpenPrinterW`, `StartDocPrinterW` datatype `RAW`, `StartPagePrinter`, bucle de `WritePrinter` por copia con manejo de escrituras parciales, `EndPagePrinter`, `EndDocPrinter` y `AbortPrinter` ante fallo intermedio).
  - Estrategia silenciosa PDF `SumatraPDFStrategy` (`internal/driver/pdf_windows.go`, interfaz `WindowsPDFPrinter`, `-silent -print-to "<printer>" -print-settings "noscale[,paper=<W>mm x <H>mm][,<N>x]"` con `SysProcAttr{HideWindow: true}`), archivo temporal privado (`0600`) cerrado antes de ejecutar y eliminado con `defer`, y resolución en cascada configurable (`--sumatra-path`, `AGENT_SUMATRA_PATH`, `config.json` `sumatra_path`).
  - Suites de pruebas multiplataforma (`internal/driver/winspool_core_test.go`) y nativas Windows (`internal/driver/winspool_windows_test.go`) + workflow CI `.github/workflows/ci.yml` (`ubuntu-latest`, `windows-latest` y `cross-build`).
- **Adaptador CUPS Linux/macOS (`TASK-182` / `VC-290`)**:
  - `CupsUnixAdapter` (`internal/driver/cups_unix.go`, build tag `//go:build linux || darwin`) con interfaz `CommandRunner` inyectable y `execCommandRunner` con timeout por defecto (`15 s`) bajo locale POSIX (`LC_ALL=C`, `LANG=C`, `LC_MESSAGES=C`) para garantizar parsing determinista en hosts no ingleses (ej. `es_AR.UTF-8`).
  - Descubrimiento de impresoras vía `lpstat -p -d`: manejo de `0` destinos sin error (`[]PrinterInfo{}`), normalización de estados (`idle`, `printing`, `disabled`, `unknown`) y detección case-insensitive de la impresora predeterminada (`DriverType: "cups"`).
  - Impresión RAW atómica vía `stdin` (`lp -d <printer> -o raw -`) usando `repeatReader` para transmitir `N` copias sin duplicar el payload en memoria ni crear archivos temporales.
  - Impresión PDF (`lp -d <printer> -n <copies> [-o media=Custom.<W>x<H>mm] -o fit-to-page=false -o print-scaling=none -- <tmpfile>`) mediante archivo temporal privado (`0600`) cerrado antes de invocar `lp` y eliminado siempre con `defer os.Remove`.
  - Factory nativa por build tags (`NewDefaultDriver` / `NewPlatformDriver` en `platform_unix.go` y `platform_other.go`) conectada en `cmd/agent/main.go` (override explícito con `--stub-printer`), validación de nombres de impresora/dimensiones de papel y clasificación de `ErrPrinterNotFound` / `ErrDriverUnavailable`.
  - Suite unitaria Go (`internal/driver/cups_unix_test.go`) con mocks de `lpstat`/`lp` y verificación de compilación cruzada (`linux/amd64`, `darwin/arm64`, `windows/amd64`).
- **Núcleo HTTP Loopback y Seguridad (`TASK-181` / `VC-289`)**:
  - Configuración (`internal/config`): validación estricta que obliga a escuchar exclusivamente en `127.0.0.1:19191` (`tcp4`), carga desde `config.json`, variables de entorno (`AGENT_ALLOWED_ORIGINS`, `AGENT_ALLOW_DEV_TUNNELS`) y flags CLI (`--config-dir`, `--allowed-origins`, `--allow-dev-tunnels`, `--stub-printer`, `--version`).
  - Contrato de drivers (`internal/driver`): interfaz `PrinterDriver`, tipos `PrinterInfo` / `PaperSize`, errores sentinela y `StubDriver` para pruebas locales.
  - Middleware CORS y Private Network Access (`internal/security/cors_pna.go`): allowlist estricta de `Origin` (`403` si falta, es `null` o no coincide), soporte opcional de `https://*.trycloudflare.com` bajo flag dev, y preflight `OPTIONS` `204` con `Access-Control-Allow-Private-Network: true`.
  - Emparejamiento y tokens (`internal/security/pairing.go`): código de 6 dígitos (`crypto/rand`, TTL 5 min, uso único, rotación tras 5 intentos fallidos), emisión de `X-Agent-Token` de 256 bits persistido únicamente como hash SHA-256 en `tokens.json` (`0600` atómico) y verificación en tiempo constante.
  - Deduplicación idempotente (`internal/jobs/deduplicator.go`): ventana TTL de 3 segundos thread-safe con detección en vuelo y liberación inmediata (`Release`) ante fallo del driver.
  - Servidor HTTP (`internal/server/router.go` y `cmd/agent/main.go`): endpoints `GET /v1/health`, `POST /v1/pair`, `GET /v1/printers`, `POST /v1/print` (tope 10 MiB, `raw`/`pdf`, `1..60` copias) y `POST /v1/drawer/open` (pulso `ESC p`), con apagado elegante en `SIGINT`/`SIGTERM`.
  - Suite de pruebas unitarias Go (`go test -race ./...`) cubriendo seguridad CORS/PNA, emparejamiento, deduplicación y contratos HTTP.
