package driver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"runtime"
	"strings"
)

var (
	// ErrPrinterNotFound indicates the requested printer does not exist.
	ErrPrinterNotFound = errors.New("printer not found")
	// ErrInvalidInput indicates invalid print job arguments (copies or payload).
	ErrInvalidInput = errors.New("invalid driver input")
	// ErrDriverUnavailable indicates the OS printing subsystem or CLI tools are unavailable.
	ErrDriverUnavailable = errors.New("printer driver unavailable")
)

// PrinterInfo describes a discovered printer exposed by a PrinterDriver.
type PrinterInfo struct {
	Name       string `json:"name"`
	IsDefault  bool   `json:"is_default"`
	Status     string `json:"status"`
	DriverType string `json:"driver_type"`
}

// PaperSize specifies target paper dimensions in millimeters for PDF printing.
type PaperSize struct {
	WidthMM  float64 `json:"width_mm"`
	HeightMM float64 `json:"height_mm"`
}

// PrinterDriver abstracts OS-specific printer discovery and job dispatch.
type PrinterDriver interface {
	DetectOS() string
	ListPrinters(ctx context.Context) ([]PrinterInfo, error)
	PrintRaw(ctx context.Context, printerName string, data []byte, copies int) error
	PrintPdf(ctx context.Context, printerName string, data []byte, paper PaperSize, copies int) error
}

// PlatformOptions carries optional OS-specific driver settings.
type PlatformOptions struct {
	SumatraPath string
}

// NewDefaultDriver returns a StubDriver when stubPrinter is non-empty,
// otherwise delegates to the OS-native platform driver.
func NewDefaultDriver(stubPrinter string, logger *slog.Logger) PrinterDriver {
	return NewDefaultDriverWithOptions(stubPrinter, PlatformOptions{}, logger)
}

// NewDefaultDriverWithOptions returns a StubDriver when stubPrinter is non-empty,
// otherwise delegates to the OS-native platform driver configured with opts.
func NewDefaultDriverWithOptions(stubPrinter string, opts PlatformOptions, logger *slog.Logger) PrinterDriver {
	if trimmed := strings.TrimSpace(stubPrinter); trimmed != "" {
		return NewStubDriver(trimmed, logger)
	}
	return NewPlatformDriverWithOptions(opts, logger)
}

func validatePaperSize(paper PaperSize) error {
	if math.IsNaN(paper.WidthMM) || math.IsInf(paper.WidthMM, 0) ||
		math.IsNaN(paper.HeightMM) || math.IsInf(paper.HeightMM, 0) {
		return fmt.Errorf("%w: paper dimensions must be finite numbers", ErrInvalidInput)
	}
	if paper.WidthMM < 0 || paper.HeightMM < 0 {
		return fmt.Errorf("%w: paper dimensions must be non-negative", ErrInvalidInput)
	}
	if (paper.WidthMM > 0) != (paper.HeightMM > 0) {
		return fmt.Errorf("%w: both width_mm and height_mm must be provided together", ErrInvalidInput)
	}
	return nil
}

// StubDriver is an in-memory PrinterDriver used for development and testing.
type StubDriver struct {
	stubPrinter string
	logger      *slog.Logger
}

var _ PrinterDriver = (*StubDriver)(nil)

// NewStubDriver constructs a StubDriver exposing at most one virtual printer.
// When logger is nil, slog.Default() is used.
func NewStubDriver(stubPrinter string, logger *slog.Logger) *StubDriver {
	if logger == nil {
		logger = slog.Default()
	}
	return &StubDriver{
		stubPrinter: stubPrinter,
		logger:      logger,
	}
}

// DetectOS returns the current Go runtime operating system name.
func (d *StubDriver) DetectOS() string {
	return runtime.GOOS
}

// ListPrinters returns an empty non-nil slice when no stub printer is configured,
// or a single idle stub printer entry otherwise.
func (d *StubDriver) ListPrinters(_ context.Context) ([]PrinterInfo, error) {
	if d.stubPrinter == "" {
		return []PrinterInfo{}, nil
	}
	return []PrinterInfo{
		{
			Name:       d.stubPrinter,
			IsDefault:  true,
			Status:     "idle",
			DriverType: "stub",
		},
	}, nil
}

// PrintRaw validates input and printer existence, then logs the stub raw job.
func (d *StubDriver) PrintRaw(ctx context.Context, printerName string, data []byte, copies int) error {
	if copies < 1 || len(data) == 0 {
		return ErrInvalidInput
	}
	if d.stubPrinter == "" || printerName != d.stubPrinter {
		return ErrPrinterNotFound
	}
	d.log().InfoContext(ctx, "stub print raw job",
		"printer", printerName,
		"bytes", len(data),
		"copies", copies,
	)
	return nil
}

// PrintPdf validates input and printer existence, then logs the stub PDF job.
func (d *StubDriver) PrintPdf(ctx context.Context, printerName string, data []byte, paper PaperSize, copies int) error {
	if copies < 1 || len(data) == 0 {
		return ErrInvalidInput
	}
	if d.stubPrinter == "" || printerName != d.stubPrinter {
		return ErrPrinterNotFound
	}
	d.log().InfoContext(ctx, "stub print pdf job",
		"printer", printerName,
		"bytes", len(data),
		"copies", copies,
		"width_mm", paper.WidthMM,
		"height_mm", paper.HeightMM,
	)
	return nil
}

func (d *StubDriver) log() *slog.Logger {
	if d.logger != nil {
		return d.logger
	}
	return slog.Default()
}
