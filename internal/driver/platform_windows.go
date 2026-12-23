//go:build windows

package driver

import "log/slog"

// NewPlatformDriver returns the native WinSpool-backed PrinterDriver for Windows.
func NewPlatformDriver(logger *slog.Logger) PrinterDriver {
	return NewPlatformDriverWithOptions(PlatformOptions{}, logger)
}

// NewPlatformDriverWithOptions returns the native WinSpool-backed PrinterDriver
// for Windows configured with opts.
func NewPlatformDriverWithOptions(opts PlatformOptions, logger *slog.Logger) PrinterDriver {
	return NewWindowsSpoolerAdapterWithOptions(opts, logger)
}
