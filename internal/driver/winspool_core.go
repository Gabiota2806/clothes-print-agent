package driver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// Win32 EnumPrintersW flags, PRINTER_ATTRIBUTE_*, and PRINTER_STATUS_* bitmasks.
const (
	winPrinterEnumLocal       uint32 = 0x00000002
	winPrinterEnumConnections uint32 = 0x00000004

	winPrinterAttrWorkOffline uint32 = 0x00000400

	winPrinterStatusPaused           uint32 = 0x00000001
	winPrinterStatusError            uint32 = 0x00000002
	winPrinterStatusPendingDeletion  uint32 = 0x00000004
	winPrinterStatusPaperJam         uint32 = 0x00000008
	winPrinterStatusPaperOut         uint32 = 0x00000010
	winPrinterStatusManualFeed       uint32 = 0x00000020
	winPrinterStatusPaperProblem     uint32 = 0x00000040
	winPrinterStatusOffline          uint32 = 0x00000080
	winPrinterStatusIOActive         uint32 = 0x00000100
	winPrinterStatusBusy             uint32 = 0x00000200
	winPrinterStatusPrinting         uint32 = 0x00000400
	winPrinterStatusOutputBinFull    uint32 = 0x00000800
	winPrinterStatusNotAvailable     uint32 = 0x00001000
	winPrinterStatusWaiting          uint32 = 0x00002000
	winPrinterStatusProcessing       uint32 = 0x00004000
	winPrinterStatusInitializing     uint32 = 0x00008000
	winPrinterStatusWarmingUp        uint32 = 0x00010000
	winPrinterStatusTonerLow         uint32 = 0x00020000
	winPrinterStatusNoToner          uint32 = 0x00040000
	winPrinterStatusPagePunt         uint32 = 0x00080000
	winPrinterStatusUserIntervention uint32 = 0x00100000
	winPrinterStatusOutOfMemory      uint32 = 0x00200000
	winPrinterStatusDoorOpen         uint32 = 0x00400000
	winPrinterStatusServerUnknown    uint32 = 0x00800000
	winPrinterStatusPowerSave        uint32 = 0x01000000

	winPrinterStatusErrorMask = winPrinterStatusError |
		winPrinterStatusPaperJam |
		winPrinterStatusPaperOut |
		winPrinterStatusPaperProblem |
		winPrinterStatusNoToner |
		winPrinterStatusUserIntervention |
		winPrinterStatusOutOfMemory |
		winPrinterStatusDoorOpen |
		winPrinterStatusOutputBinFull |
		winPrinterStatusPagePunt

	winPrinterStatusDisabledMask = winPrinterStatusPaused |
		winPrinterStatusOffline |
		winPrinterStatusNotAvailable |
		winPrinterStatusPendingDeletion

	winPrinterStatusPrintingMask = winPrinterStatusPrinting |
		winPrinterStatusProcessing |
		winPrinterStatusBusy |
		winPrinterStatusIOActive

	winPrinterStatusIdleAllowedMask = winPrinterStatusPowerSave |
		winPrinterStatusWaiting |
		winPrinterStatusInitializing |
		winPrinterStatusWarmingUp |
		winPrinterStatusTonerLow |
		winPrinterStatusManualFeed

	sumatraExitPrinterNotFound = 4
	windowsRawDocName          = "Clothes System RAW Job"
)

type winPrinterRecord struct {
	Name       string
	Attributes uint32
	Status     uint32
	Jobs       uint32
}

type winSpoolBackend interface {
	EnumPrinters(ctx context.Context) ([]winPrinterRecord, error)
	DefaultPrinter(ctx context.Context) (string, error)
	PrinterExists(ctx context.Context, printerName string) error
	WriteRawDocument(ctx context.Context, printerName, docName string, data []byte, copies int) error
}

// WindowsPDFPrinter defines the Strategy interface for silent PDF printing on Windows.
type WindowsPDFPrinter interface {
	PrintPDF(ctx context.Context, printerName string, data []byte, paper PaperSize, copies int) error
}

// WindowsSpoolerAdapter implements PrinterDriver on Windows via winspool.drv
// and a pluggable silent PDF printing strategy (SumatraPDFStrategy by default).
type WindowsSpoolerAdapter struct {
	spooler    winSpoolBackend
	pdfPrinter WindowsPDFPrinter
	logger     *slog.Logger
}

var _ PrinterDriver = (*WindowsSpoolerAdapter)(nil)

// NewWindowsSpoolerAdapterWithDeps constructs a WindowsSpoolerAdapter with injected
// spooler and PDF strategy collaborators so the orchestration logic can be unit-tested
// on any operating system.
func NewWindowsSpoolerAdapterWithDeps(spooler winSpoolBackend, pdfPrinter WindowsPDFPrinter, logger *slog.Logger) *WindowsSpoolerAdapter {
	if logger == nil {
		logger = slog.Default()
	}
	return &WindowsSpoolerAdapter{
		spooler:    spooler,
		pdfPrinter: pdfPrinter,
		logger:     logger,
	}
}

// DetectOS returns the current Go runtime operating system name ("windows" on Windows).
func (a *WindowsSpoolerAdapter) DetectOS() string {
	return runtime.GOOS
}

// ListPrinters enumerates local and connected Windows printers and marks the default destination.
func (a *WindowsSpoolerAdapter) ListPrinters(ctx context.Context) ([]PrinterInfo, error) {
	if a.spooler == nil {
		return nil, fmt.Errorf("%w: winspool backend not initialized", ErrDriverUnavailable)
	}

	records, err := a.spooler.EnumPrinters(ctx)
	if err != nil {
		return nil, err
	}

	defaultName, defErr := a.spooler.DefaultPrinter(ctx)
	if defErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		a.log().WarnContext(ctx, "failed to resolve default Windows printer", "error", defErr)
		defaultName = ""
	}

	printers := make([]PrinterInfo, 0, len(records))
	for _, rec := range records {
		if rec.Name == "" {
			continue
		}
		printers = append(printers, PrinterInfo{
			Name:       rec.Name,
			IsDefault:  defaultName != "" && strings.EqualFold(rec.Name, defaultName),
			Status:     mapWinSpoolStatus(rec.Status, rec.Attributes, rec.Jobs),
			DriverType: "winspool",
		})
	}
	return printers, nil
}

// PrintRaw dispatches raw bytes (ESC/POS, TSPL, or cash drawer pulse) directly to WinSpool
// using datatype RAW.
func (a *WindowsSpoolerAdapter) PrintRaw(ctx context.Context, printerName string, data []byte, copies int) error {
	if copies < 1 || len(data) == 0 {
		return ErrInvalidInput
	}
	if err := validateWindowsPrinterName(printerName); err != nil {
		return err
	}
	if a.spooler == nil {
		return fmt.Errorf("%w: winspool backend not initialized", ErrDriverUnavailable)
	}

	if err := a.spooler.WriteRawDocument(ctx, printerName, windowsRawDocName, data, copies); err != nil {
		return err
	}

	a.log().InfoContext(ctx, "winspool raw print job queued",
		"printer", printerName,
		"bytes", len(data),
		"copies", copies,
	)
	return nil
}

// PrintPdf validates input, verifies that the destination printer exists in WinSpool,
// and delegates silent PDF printing to the configured WindowsPDFPrinter strategy.
func (a *WindowsSpoolerAdapter) PrintPdf(ctx context.Context, printerName string, data []byte, paper PaperSize, copies int) error {
	if copies < 1 || len(data) == 0 {
		return ErrInvalidInput
	}
	if err := validateWindowsPrinterName(printerName); err != nil {
		return err
	}
	if err := validatePaperSize(paper); err != nil {
		return err
	}
	if a.spooler == nil || a.pdfPrinter == nil {
		return fmt.Errorf("%w: windows pdf printing dependencies not initialized", ErrDriverUnavailable)
	}

	if err := a.spooler.PrinterExists(ctx, printerName); err != nil {
		return err
	}
	if err := a.pdfPrinter.PrintPDF(ctx, printerName, data, paper, copies); err != nil {
		return err
	}

	a.log().InfoContext(ctx, "winspool pdf print job queued",
		"printer", printerName,
		"bytes", len(data),
		"copies", copies,
		"width_mm", paper.WidthMM,
		"height_mm", paper.HeightMM,
	)
	return nil
}

func (a *WindowsSpoolerAdapter) log() *slog.Logger {
	if a.logger != nil {
		return a.logger
	}
	return slog.Default()
}

func validateWindowsPrinterName(name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("%w: printer name must not be empty", ErrInvalidInput)
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7F {
			return fmt.Errorf("%w: printer name contains disallowed control character", ErrInvalidInput)
		}
	}
	return nil
}

func mapWinSpoolStatus(status, attributes, jobs uint32) string {
	switch {
	case status&winPrinterStatusErrorMask != 0:
		return "error"
	case attributes&winPrinterAttrWorkOffline != 0 || status&winPrinterStatusDisabledMask != 0:
		return "disabled"
	case status&winPrinterStatusPrintingMask != 0 || jobs > 0:
		return "printing"
	case status == 0 || status&^winPrinterStatusIdleAllowedMask == 0:
		return "idle"
	default:
		return "unknown"
	}
}

type sumatraResult struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
}

type sumatraCommandRunner interface {
	Run(ctx context.Context, binaryPath string, args []string) (sumatraResult, error)
}

// SumatraPDFStrategy prints PDF documents silently using portable SumatraPDF.exe.
type SumatraPDFStrategy struct {
	runner        sumatraCommandRunner
	resolveBinary func() (string, error)
	tempDir       string
}

var _ WindowsPDFPrinter = (*SumatraPDFStrategy)(nil)

// PrintPDF writes the PDF payload to a private temporary file (0600), closes the
// descriptor before launching SumatraPDF (required on Windows to avoid file locks),
// and removes the temporary file unconditionally before returning.
func (s *SumatraPDFStrategy) PrintPDF(ctx context.Context, printerName string, data []byte, paper PaperSize, copies int) error {
	if copies < 1 || len(data) == 0 {
		return ErrInvalidInput
	}
	if err := validateWindowsPrinterName(printerName); err != nil {
		return err
	}
	if err := validatePaperSize(paper); err != nil {
		return err
	}
	if s.runner == nil || s.resolveBinary == nil {
		return fmt.Errorf("%w: SumatraPDF strategy not initialized", ErrDriverUnavailable)
	}

	binaryPath, err := s.resolveBinary()
	if err != nil {
		return err
	}

	tmpFile, err := os.CreateTemp(s.tempDir, "clothes-print-*.pdf")
	if err != nil {
		return fmt.Errorf("create temp pdf file: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer func() {
		_ = os.Remove(tmpPath)
	}()

	if _, writeErr := tmpFile.Write(data); writeErr != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("write temp pdf file: %w", writeErr)
	}
	if closeErr := tmpFile.Close(); closeErr != nil {
		return fmt.Errorf("close temp pdf file: %w", closeErr)
	}

	args := buildSumatraPrintArgs(printerName, paper, copies, tmpPath)
	res, runErr := s.runner.Run(ctx, binaryPath, args)
	if runErr != nil {
		if errors.Is(runErr, exec.ErrNotFound) {
			return fmt.Errorf("%w: SumatraPDF binary not found: %v", ErrDriverUnavailable, runErr)
		}
		if res.ExitCode == sumatraExitPrinterNotFound {
			return fmt.Errorf("%w: %s", ErrPrinterNotFound, printerName)
		}
		detail := strings.TrimSpace(string(res.Stderr))
		if detail != "" {
			return fmt.Errorf("SumatraPDF print failed (exit %d): %w: %s", res.ExitCode, runErr, detail)
		}
		return fmt.Errorf("SumatraPDF print failed (exit %d): %w", res.ExitCode, runErr)
	}

	return nil
}

func buildSumatraPrintArgs(printerName string, paper PaperSize, copies int, pdfPath string) []string {
	settings := []string{"noscale"}
	if paper.WidthMM > 0 && paper.HeightMM > 0 {
		settings = append(settings, fmt.Sprintf(
			"paper=%smm x %smm",
			strconv.FormatFloat(paper.WidthMM, 'f', -1, 64),
			strconv.FormatFloat(paper.HeightMM, 'f', -1, 64),
		))
	}
	if copies > 1 {
		settings = append(settings, fmt.Sprintf("%dx", copies))
	}

	return []string{
		"-silent",
		"-print-to", printerName,
		"-print-settings", strings.Join(settings, ","),
		pdfPath,
	}
}

func windowsSumatraCandidates(exePath string, getenv func(string) string) []string {
	candidates := make([]string, 0, 5)
	if trimmedExe := strings.TrimSpace(exePath); trimmedExe != "" {
		exeDir := filepath.Dir(trimmedExe)
		candidates = append(candidates,
			filepath.Join(exeDir, "SumatraPDF.exe"),
			filepath.Join(exeDir, "tools", "SumatraPDF.exe"),
		)
	}
	if getenv != nil {
		if localAppData := strings.TrimSpace(getenv("LOCALAPPDATA")); localAppData != "" {
			candidates = append(candidates, filepath.Join(localAppData, "SumatraPDF", "SumatraPDF.exe"))
		}
		if programFiles := strings.TrimSpace(getenv("ProgramFiles")); programFiles != "" {
			candidates = append(candidates, filepath.Join(programFiles, "SumatraPDF", "SumatraPDF.exe"))
		}
		if programFilesX86 := strings.TrimSpace(getenv("ProgramFiles(x86)")); programFilesX86 != "" {
			candidates = append(candidates, filepath.Join(programFilesX86, "SumatraPDF", "SumatraPDF.exe"))
		}
	}
	return candidates
}

func resolveSumatraBinary(
	configuredPath string,
	candidates []string,
	lookPath func(string) (string, error),
	stat func(string) (os.FileInfo, error),
) (string, error) {
	if stat == nil {
		stat = os.Stat
	}

	if explicit := strings.TrimSpace(configuredPath); explicit != "" {
		info, err := stat(explicit)
		if err != nil {
			return "", fmt.Errorf("%w: configured SumatraPDF path %q unavailable: %v", ErrDriverUnavailable, explicit, err)
		}
		if info.IsDir() {
			return "", fmt.Errorf("%w: configured SumatraPDF path %q is a directory", ErrDriverUnavailable, explicit)
		}
		return explicit, nil
	}

	for _, candidate := range candidates {
		trimmed := strings.TrimSpace(candidate)
		if trimmed == "" {
			continue
		}
		info, err := stat(trimmed)
		if err == nil && !info.IsDir() {
			return trimmed, nil
		}
	}

	if lookPath != nil {
		if found, err := lookPath("SumatraPDF.exe"); err == nil && strings.TrimSpace(found) != "" {
			info, statErr := stat(found)
			if statErr == nil && !info.IsDir() {
				return found, nil
			}
		}
	}

	return "", fmt.Errorf("%w: SumatraPDF.exe not found; place it next to the agent or configure --sumatra-path", ErrDriverUnavailable)
}
