//go:build windows || (darwin && cgo)

package tray

import "log/slog"

func canStartSystray(_ *slog.Logger) bool {
	return true
}
