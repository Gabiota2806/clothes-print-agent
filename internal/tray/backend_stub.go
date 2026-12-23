//go:build !linux && !windows && !(darwin && cgo)

package tray

import "log/slog"

// NewPlatformBackend falls back to HeadlessBackend on targets built without native tray support
// (for example, CGO_ENABLED=0 cross-builds targeting darwin/arm64).
func NewPlatformBackend(_ bool, _ *slog.Logger) (TrayBackend, bool) {
	return NewHeadlessBackend(), false
}
