//go:build linux || darwin

package driver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const defaultCUPSCommandTimeout = 15 * time.Second

// CommandResult captures the standard output and error streams of an executed command.
type CommandResult struct {
	Stdout []byte
	Stderr []byte
}

// CommandRunner abstracts subprocess execution so CupsUnixAdapter can be unit-tested without CUPS.
type CommandRunner interface {
	Run(ctx context.Context, name string, args []string, stdin io.Reader) (CommandResult, error)
}

type execCommandRunner struct {
	defaultTimeout time.Duration
}

func (r execCommandRunner) Run(ctx context.Context, name string, args []string, stdin io.Reader) (CommandResult, error) {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline && r.defaultTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.defaultTimeout)
		defer cancel()
	}

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = withPOSIXLocale(cmd.Environ())
	cmd.Stdin = stdin

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	return CommandResult{
		Stdout: stdout.Bytes(),
		Stderr: stderr.Bytes(),
	}, err
}

// withPOSIXLocale replaces LC_ALL, LANG, and LC_MESSAGES with "C" so CUPS CLI output
// stays deterministic regardless of the host system locale (e.g. es_AR.UTF-8).
func withPOSIXLocale(env []string) []string {
	out := make([]string, 0, len(env)+3)
	for _, entry := range env {
		if strings.HasPrefix(entry, "LC_ALL=") ||
			strings.HasPrefix(entry, "LANG=") ||
			strings.HasPrefix(entry, "LC_MESSAGES=") {
			continue
		}
		out = append(out, entry)
	}
	return append(out, "LC_ALL=C", "LANG=C", "LC_MESSAGES=C")
}

// CupsUnixAdapter implements PrinterDriver on Linux and macOS using CUPS CLI tools (lpstat and lp).
type CupsUnixAdapter struct {
	runner  CommandRunner
	logger  *slog.Logger
	tempDir string
}

var _ PrinterDriver = (*CupsUnixAdapter)(nil)

// NewCupsUnixAdapter constructs a CupsUnixAdapter backed by real OS command execution.
func NewCupsUnixAdapter(logger *slog.Logger) *CupsUnixAdapter {
	return NewCupsUnixAdapterWithRunner(nil, logger)
}

// NewCupsUnixAdapterWithRunner constructs a CupsUnixAdapter with an injectable CommandRunner.
// When runner is nil, execCommandRunner with a 15-second default timeout is used.
// When logger is nil, slog.Default() is used.
func NewCupsUnixAdapterWithRunner(runner CommandRunner, logger *slog.Logger) *CupsUnixAdapter {
	if runner == nil {
		runner = execCommandRunner{defaultTimeout: defaultCUPSCommandTimeout}
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &CupsUnixAdapter{
		runner: runner,
		logger: logger,
	}
}

// DetectOS returns the current Go runtime operating system name ("linux" or "darwin").
func (a *CupsUnixAdapter) DetectOS() string {
	return runtime.GOOS
}

// ListPrinters discovers configured CUPS printers and default destination via "lpstat -p -d".
func (a *CupsUnixAdapter) ListPrinters(ctx context.Context) ([]PrinterInfo, error) {
	res, err := a.runner.Run(ctx, "lpstat", []string{"-p", "-d"}, nil)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, fmt.Errorf("%w: lpstat binary not found: %v", ErrDriverUnavailable, err)
		}

		combinedLower := strings.ToLower(string(res.Stderr) + "\n" + string(res.Stdout))
		if strings.Contains(combinedLower, "no destinations added") {
			return []PrinterInfo{}, nil
		}
		if isCUPSUnavailable(combinedLower) {
			return nil, formatWrappedError(ErrDriverUnavailable, "cups scheduler unavailable", err, res.Stderr)
		}
		return nil, formatCommandError("lpstat failed", err, res.Stderr)
	}

	return parseLpstatOutput(string(res.Stdout)), nil
}

// PrintRaw sends raw bytes (ESC/POS, TSPL, or cash drawer pulse) to CUPS via "lp -d <printer> -o raw -".
// Copies are streamed atomically over stdin without duplicating the payload in memory.
func (a *CupsUnixAdapter) PrintRaw(ctx context.Context, printerName string, data []byte, copies int) error {
	if copies < 1 || len(data) == 0 {
		return ErrInvalidInput
	}
	if err := validatePrinterName(printerName); err != nil {
		return err
	}

	args := []string{"-d", printerName, "-o", "raw", "-"}
	res, err := a.runner.Run(ctx, "lp", args, newRepeatReader(data, copies))
	if err != nil {
		return classifyLpError(printerName, res.Stderr, err)
	}

	a.log().InfoContext(ctx, "cups raw print job queued",
		"printer", printerName,
		"bytes", len(data),
		"copies", copies,
		"cups_output", strings.TrimSpace(string(res.Stdout)),
	)
	return nil
}

// PrintPdf writes the PDF payload to a private temporary file (0600), closes it before
// invoking "lp", and removes it unconditionally on return.
func (a *CupsUnixAdapter) PrintPdf(ctx context.Context, printerName string, data []byte, paper PaperSize, copies int) error {
	if copies < 1 || len(data) == 0 {
		return ErrInvalidInput
	}
	if err := validatePrinterName(printerName); err != nil {
		return err
	}
	if err := validatePaperSize(paper); err != nil {
		return err
	}

	tmpFile, err := os.CreateTemp(a.tempDir, "clothes-print-*.pdf")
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

	args := []string{"-d", printerName, "-n", strconv.Itoa(copies)}
	if paper.WidthMM > 0 && paper.HeightMM > 0 {
		media := fmt.Sprintf(
			"media=Custom.%sx%smm",
			strconv.FormatFloat(paper.WidthMM, 'f', -1, 64),
			strconv.FormatFloat(paper.HeightMM, 'f', -1, 64),
		)
		args = append(args, "-o", media)
	}
	args = append(args, "-o", "fit-to-page=false", "-o", "print-scaling=none", "--", tmpPath)

	res, err := a.runner.Run(ctx, "lp", args, nil)
	if err != nil {
		return classifyLpError(printerName, res.Stderr, err)
	}

	a.log().InfoContext(ctx, "cups pdf print job queued",
		"printer", printerName,
		"bytes", len(data),
		"copies", copies,
		"width_mm", paper.WidthMM,
		"height_mm", paper.HeightMM,
		"cups_output", strings.TrimSpace(string(res.Stdout)),
	)
	return nil
}

func (a *CupsUnixAdapter) log() *slog.Logger {
	if a.logger != nil {
		return a.logger
	}
	return slog.Default()
}

func parseLpstatOutput(stdout string) []PrinterInfo {
	const (
		printerPrefix = "printer "
		defaultPrefix = "system default destination:"
	)

	printers := make([]PrinterInfo, 0)
	defaultName := ""

	normalized := strings.ReplaceAll(stdout, "\r\n", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		if line == "" {
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			continue
		}

		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}

		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, defaultPrefix) {
			defaultName = strings.TrimSpace(trimmed[len(defaultPrefix):])
			continue
		}

		if strings.HasPrefix(lower, printerPrefix) {
			rest := strings.TrimSpace(trimmed[len(printerPrefix):])
			name, stateText := splitFirstToken(rest)
			if name == "" {
				continue
			}
			printers = append(printers, PrinterInfo{
				Name:       name,
				Status:     mapCUPSStatus(stateText),
				DriverType: "cups",
			})
		}
	}

	if defaultName != "" {
		for i := range printers {
			if strings.EqualFold(printers[i].Name, defaultName) {
				printers[i].IsDefault = true
			}
		}
	}

	return printers
}

func splitFirstToken(s string) (string, string) {
	idx := strings.IndexAny(s, " \t")
	if idx < 0 {
		return s, ""
	}
	return s[:idx], strings.TrimSpace(s[idx+1:])
}

func mapCUPSStatus(stateText string) string {
	lower := strings.ToLower(stateText)
	switch {
	case strings.Contains(lower, "is idle"):
		return "idle"
	case strings.Contains(lower, "now printing"):
		return "printing"
	case strings.Contains(lower, "disabled"):
		return "disabled"
	default:
		return "unknown"
	}
}

func validatePrinterName(name string) error {
	if name == "" || strings.HasPrefix(name, "-") {
		return fmt.Errorf("%w: invalid printer name", ErrInvalidInput)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c < 0x20 || c == 0x7F || c == ' ' || c == '\t' || c == '/' || c == '#' {
			return fmt.Errorf("%w: printer name contains disallowed character", ErrInvalidInput)
		}
	}
	return nil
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

func classifyLpError(printerName string, stderr []byte, err error) error {
	if errors.Is(err, exec.ErrNotFound) {
		return fmt.Errorf("%w: lp binary not found: %v", ErrDriverUnavailable, err)
	}

	stderrLower := strings.ToLower(string(stderr))
	if strings.Contains(stderrLower, "does not exist") || strings.Contains(stderrLower, "unknown destination") {
		return fmt.Errorf("%w: %s", ErrPrinterNotFound, printerName)
	}
	if isCUPSUnavailable(stderrLower) {
		return formatWrappedError(ErrDriverUnavailable, "cups scheduler unavailable", err, stderr)
	}
	return formatCommandError("lp failed", err, stderr)
}

func isCUPSUnavailable(lowerText string) bool {
	return strings.Contains(lowerText, "connection refused") ||
		strings.Contains(lowerText, "scheduler is not running") ||
		strings.Contains(lowerText, "cannot connect") ||
		strings.Contains(lowerText, "bad file descriptor") ||
		strings.Contains(lowerText, "no such file or directory")
}

func formatWrappedError(sentinel error, contextMsg string, err error, stderr []byte) error {
	detail := strings.TrimSpace(string(stderr))
	if detail != "" {
		return fmt.Errorf("%w: %s: %s (%v)", sentinel, contextMsg, detail, err)
	}
	return fmt.Errorf("%w: %s: %v", sentinel, contextMsg, err)
}

func formatCommandError(contextMsg string, err error, stderr []byte) error {
	detail := strings.TrimSpace(string(stderr))
	if detail != "" {
		return fmt.Errorf("%s: %w: %s", contextMsg, err, detail)
	}
	return fmt.Errorf("%s: %w", contextMsg, err)
}

// repeatReader streams data exactly copies times without allocating a duplicated buffer.
type repeatReader struct {
	data      []byte
	remaining int
	offset    int
}

func newRepeatReader(data []byte, copies int) *repeatReader {
	return &repeatReader{
		data:      data,
		remaining: copies,
	}
}

func (r *repeatReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.remaining <= 0 || len(r.data) == 0 {
		return 0, io.EOF
	}

	written := 0
	for written < len(p) && r.remaining > 0 {
		n := copy(p[written:], r.data[r.offset:])
		written += n
		r.offset += n
		if r.offset >= len(r.data) {
			r.offset = 0
			r.remaining--
		}
	}

	return written, nil
}
