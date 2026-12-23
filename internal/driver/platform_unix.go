//go:build linux || darwin

package driver

import "log/slog"

// NewPlatformDriver returns the native CUPS-backed PrinterDriver for Linux and macOS.
func NewPlatformDriver(logger *slog.Logger) PrinterDriver {
	return NewPlatformDriverWithOptions(PlatformOptions{}, logger)
}

// NewPlatformDriverWithOptions returns the native CUPS-backed PrinterDriver for Linux and macOS.
func NewPlatformDriverWithOptions(_ PlatformOptions, logger *slog.Logger) PrinterDriver {
	return NewCupsUnixAdapter(logger)
}
