#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 3 ]]; then
  echo "Usage: $0 <version> <binary-path> <output-deb-path>" >&2
  exit 1
fi

RAW_VERSION="$1"
BIN_PATH="$2"
OUTPUT_DEB="$3"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
ICON_PATH="${REPO_ROOT}/internal/tray/assets/icon.png"
SERVICE_PATH="${SCRIPT_DIR}/clothes-print-agent.service"
DESKTOP_PATH="${SCRIPT_DIR}/clothes-print-agent.desktop"

if [[ ! -f "${BIN_PATH}" ]]; then
  echo "Error: binary not found at ${BIN_PATH}" >&2
  exit 1
fi
if [[ ! -f "${ICON_PATH}" ]]; then
  echo "Error: icon not found at ${ICON_PATH}" >&2
  exit 1
fi

# Sanitize Debian version (strip leading 'v', keep valid Debian chars).
DEB_VERSION="${RAW_VERSION#v}"
DEB_VERSION="$(echo "${DEB_VERSION}" | sed 's/[^0-9A-Za-z.+~-]/./g')"
if [[ -z "${DEB_VERSION}" || ! "${DEB_VERSION}" =~ ^[0-9] ]]; then
  DEB_VERSION="0.0.0-${DEB_VERSION:-dev}"
fi

STAGE="$(mktemp -d)"
chmod 0755 "${STAGE}"
trap 'rm -rf "${STAGE}"' EXIT

install -d -m 0755 \
  "${STAGE}/DEBIAN" \
  "${STAGE}/usr/bin" \
  "${STAGE}/usr/lib/systemd/user" \
  "${STAGE}/usr/share/applications" \
  "${STAGE}/usr/share/icons/hicolor/64x64/apps"

install -m 0755 "${BIN_PATH}" "${STAGE}/usr/bin/clothes-print-agent"
install -m 0644 "${SERVICE_PATH}" "${STAGE}/usr/lib/systemd/user/clothes-print-agent.service"
install -m 0644 "${DESKTOP_PATH}" "${STAGE}/usr/share/applications/clothes-print-agent.desktop"
install -m 0644 "${ICON_PATH}" "${STAGE}/usr/share/icons/hicolor/64x64/apps/clothes-print-agent.png"

cat > "${STAGE}/DEBIAN/control" <<EOF
Package: clothes-print-agent
Version: ${DEB_VERSION}
Section: utils
Priority: optional
Architecture: amd64
Maintainer: Gabriel Pineda <gabrielp2806@gmail.com>
Recommends: cups-client, xclip | xsel | wl-clipboard
Homepage: https://github.com/Gabiota2806/clothes-print-agent
Description: Local thermal printing bridge for Clothes System
 Lightweight loopback HTTP service (127.0.0.1:19191) with system tray UI
 that forwards ESC/POS RAW and exact-millimeter PDF print jobs to CUPS.
EOF

cat > "${STAGE}/DEBIAN/postinst" <<'EOF'
#!/bin/sh
set -e

if command -v systemctl >/dev/null 2>&1; then
  systemctl --global enable clothes-print-agent.service >/dev/null 2>&1 || true

  if [ -n "${SUDO_USER:-}" ] && [ "${SUDO_USER}" != "root" ]; then
    USER_UID="$(id -u "${SUDO_USER}" 2>/dev/null || true)"
    if [ -n "${USER_UID}" ] && [ -S "/run/user/${USER_UID}/bus" ]; then
      su - "${SUDO_USER}" -c "XDG_RUNTIME_DIR=/run/user/${USER_UID} DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/${USER_UID}/bus systemctl --user daemon-reload && XDG_RUNTIME_DIR=/run/user/${USER_UID} DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/${USER_UID}/bus systemctl --user restart clothes-print-agent.service" >/dev/null 2>&1 || true
    fi
  fi
fi

if command -v gtk-update-icon-cache >/dev/null 2>&1; then
  gtk-update-icon-cache -q -t -f /usr/share/icons/hicolor >/dev/null 2>&1 || true
fi

exit 0
EOF
chmod 0755 "${STAGE}/DEBIAN/postinst"

cat > "${STAGE}/DEBIAN/prerm" <<'EOF'
#!/bin/sh
set -e

if command -v systemctl >/dev/null 2>&1; then
  if [ -n "${SUDO_USER:-}" ] && [ "${SUDO_USER}" != "root" ]; then
    USER_UID="$(id -u "${SUDO_USER}" 2>/dev/null || true)"
    if [ -n "${USER_UID}" ] && [ -S "/run/user/${USER_UID}/bus" ]; then
      su - "${SUDO_USER}" -c "XDG_RUNTIME_DIR=/run/user/${USER_UID} DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/${USER_UID}/bus systemctl --user stop clothes-print-agent.service" >/dev/null 2>&1 || true
    fi
  fi

  if [ "${1:-}" = "remove" ]; then
    systemctl --global disable clothes-print-agent.service >/dev/null 2>&1 || true
  fi
fi

exit 0
EOF
chmod 0755 "${STAGE}/DEBIAN/prerm"

mkdir -p "$(dirname "${OUTPUT_DEB}")"
dpkg-deb --root-owner-group --build "${STAGE}" "${OUTPUT_DEB}"
echo "Built Debian package: ${OUTPUT_DEB}"
