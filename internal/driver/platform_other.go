//go:build !linux && !darwin

package driver

import "log/slog"

// NewPlatformDriver provides a temporary StubDriver fallback on platforms
// whose native driver adapter has not been implemented yet (e.g. Windows until TASK-183).
func NewPlatformDriver(logger *slog.Logger) PrinterDriver {
	return NewStubDriver("", logger)
}
