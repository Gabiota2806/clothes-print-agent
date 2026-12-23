//go:build linux

package tray

import (
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/godbus/dbus/v5"
)

func canStartSystray(logger *slog.Logger) bool {
	hasDisplay := strings.TrimSpace(os.Getenv("DISPLAY")) != "" || strings.TrimSpace(os.Getenv("WAYLAND_DISPLAY")) != ""
	if !hasDisplay {
		logger.Info("no graphical desktop session detected; falling back to headless mode")
		return false
	}

	busAddr := strings.TrimSpace(os.Getenv("DBUS_SESSION_BUS_ADDRESS"))
	if busAddr == "" {
		uidBus := fmt.Sprintf("/run/user/%d/bus", os.Getuid())
		if _, err := os.Stat(uidBus); err != nil {
			logger.Info("no session D-Bus socket detected; falling back to headless mode", "path", uidBus)
			return false
		}
	}

	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		logger.Warn("unable to connect to session D-Bus; falling back to headless mode", "error", err)
		return false
	}
	_ = conn.Close()
	return true
}
