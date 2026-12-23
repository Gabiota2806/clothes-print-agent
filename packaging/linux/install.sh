#!/usr/bin/env bash
set -euo pipefail

REPO="Gabiota2806/clothes-print-agent"
BASE_URL="https://github.com/${REPO}/releases/latest/download"
BIN_NAME="clothes-print-agent"
ASSET_NAME="clothes-print-agent-linux-amd64"

INSTALL_DIR="${HOME}/.local/bin"
SYSTEMD_DIR="${HOME}/.config/systemd/user"
DESKTOP_DIR="${HOME}/.local/share/applications"
BIN_DEST="${INSTALL_DIR}/${BIN_NAME}"
SERVICE_DEST="${SYSTEMD_DIR}/${BIN_NAME}.service"
DESKTOP_DEST="${DESKTOP_DIR}/${BIN_NAME}.desktop"

if [[ "${1:-}" == "--uninstall" ]]; then
  if command -v systemctl >/dev/null 2>&1; then
    systemctl --user disable --now "${BIN_NAME}.service" >/dev/null 2>&1 || true
  fi
  rm -f "${BIN_DEST}" "${SERVICE_DEST}" "${DESKTOP_DEST}"
  if command -v systemctl >/dev/null 2>&1; then
    systemctl --user daemon-reload >/dev/null 2>&1 || true
  fi
  echo "Clothes Print Agent desinstalado correctamente."
  exit 0
fi

LOCAL_BIN="${1:-}"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "${TMP_DIR}"' EXIT

if [[ -n "${LOCAL_BIN}" ]]; then
  if [[ ! -f "${LOCAL_BIN}" ]]; then
    echo "Error: archivo no encontrado: ${LOCAL_BIN}" >&2
    exit 1
  fi
  SOURCE_BIN="${LOCAL_BIN}"
else
  echo "Descargando ${ASSET_NAME} desde GitHub Releases..."
  curl -fsSL "${BASE_URL}/${ASSET_NAME}" -o "${TMP_DIR}/${ASSET_NAME}"
  curl -fsSL "${BASE_URL}/SHA256SUMS.txt" -o "${TMP_DIR}/SHA256SUMS.txt"

  echo "Verificando checksum SHA-256..."
  (
    cd "${TMP_DIR}"
    grep -F " ${ASSET_NAME}" SHA256SUMS.txt | sha256sum -c -
  )
  SOURCE_BIN="${TMP_DIR}/${ASSET_NAME}"
fi

mkdir -p "${INSTALL_DIR}" "${SYSTEMD_DIR}" "${DESKTOP_DIR}"
install -m 0755 "${SOURCE_BIN}" "${BIN_DEST}"

cat > "${SERVICE_DEST}" <<EOF
[Unit]
Description=Clothes Print Agent - Local Thermal Printer Bridge
Documentation=https://github.com/${REPO}
After=network.target

[Service]
Type=simple
ExecStart=%h/.local/bin/${BIN_NAME}
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
EOF

cat > "${DESKTOP_DEST}" <<EOF
[Desktop Entry]
Type=Application
Name=Clothes Print Agent
Comment=Agente local de impresión térmica para Clothes System
Exec=${BIN_DEST}
Terminal=false
Categories=Utility;Office;
StartupNotify=false
EOF

if command -v systemctl >/dev/null 2>&1; then
  systemctl --user daemon-reload
  systemctl --user enable --now "${BIN_NAME}.service"
  echo "Servicio systemd --user habilitado e iniciado."
else
  echo "Advertencia: systemctl no está disponible. Ejecutá ${BIN_DEST} manualmente." >&2
fi

echo "Instalación completada en ${BIN_DEST}"
