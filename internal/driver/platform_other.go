//go:build !linux && !darwin && !windows

package driver

import "log/slog"

// NewPlatformDriver provides a StubDriver fallback on platforms
// without a native driver adapter.
func NewPlatformDriver(logger *slog.Logger) PrinterDriver {
	return NewPlatformDriverWithOptions(PlatformOptions{}, logger)
}

// NewPlatformDriverWithOptions provides a StubDriver fallback on platforms
// without a native driver adapter.
func NewPlatformDriverWithOptions(_ PlatformOptions, logger *slog.Logger) PrinterDriver {
	return NewStubDriver("", logger)
}
