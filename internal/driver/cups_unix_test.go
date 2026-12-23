//go:build linux || darwin

package driver

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

type recordedCommand struct {
	name  string
	args  []string
	stdin []byte
}

type mockCommandRunner struct {
	calls  []recordedCommand
	result CommandResult
	err    error
	fn     func(ctx context.Context, name string, args []string, stdin []byte) (CommandResult, error)
}

func (m *mockCommandRunner) Run(ctx context.Context, name string, args []string, stdin io.Reader) (CommandResult, error) {
	var inBytes []byte
	if stdin != nil {
		var err error
		inBytes, err = io.ReadAll(stdin)
		if err != nil {
			return CommandResult{}, err
		}
	}
	copiedArgs := make([]string, len(args))
	copy(copiedArgs, args)
	m.calls = append(m.calls, recordedCommand{
		name:  name,
		args:  copiedArgs,
		stdin: inBytes,
	})
	if m.fn != nil {
		return m.fn(ctx, name, copiedArgs, inBytes)
	}
	return m.result, m.err
}

func TestCupsUnixAdapterDetectOS(t *testing.T) {
	a := NewCupsUnixAdapterWithRunner(&mockCommandRunner{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if got := a.DetectOS(); got != runtime.GOOS {
		t.Fatalf("DetectOS() = %q, want %q", got, runtime.GOOS)
	}
	if _, ok := NewDefaultDriver("", nil).(*CupsUnixAdapter); !ok {
		t.Fatalf("expected NewDefaultDriver(\"\") to return *CupsUnixAdapter on %s", runtime.GOOS)
	}
}

func TestCupsUnixAdapterListPrinters(t *testing.T) {
	ctx := context.Background()
	discardLogger := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Run("parses multiple statuses, indented lines, and case-insensitive default", func(t *testing.T) {
		stdout := strings.Join([]string{
			"printer POS-80 is idle.  enabled since Tue Dec 22 20:00:00 2026",
			"printer XP-365B now printing XP-365B-42.  enabled since Tue Dec 22 20:01:00 2026",
			"printer Backup-Thermal disabled since Tue Dec 22 19:00:00 2026 -",
			"\tPaused",
			"printer OddQueue warming up",
			"system default destination: xp-365b",
		}, "\r\n")

		runner := &mockCommandRunner{
			result: CommandResult{Stdout: []byte(stdout)},
		}
		a := NewCupsUnixAdapterWithRunner(runner, discardLogger)

		printers, err := a.ListPrinters(ctx)
		if err != nil {
			t.Fatalf("ListPrinters() unexpected error: %v", err)
		}
		if len(runner.calls) != 1 || runner.calls[0].name != "lpstat" || !reflect.DeepEqual(runner.calls[0].args, []string{"-p", "-d"}) {
			t.Fatalf("unexpected command calls: %+v", runner.calls)
		}

		want := []PrinterInfo{
			{Name: "POS-80", IsDefault: false, Status: "idle", DriverType: "cups"},
			{Name: "XP-365B", IsDefault: true, Status: "printing", DriverType: "cups"},
			{Name: "Backup-Thermal", IsDefault: false, Status: "disabled", DriverType: "cups"},
			{Name: "OddQueue", IsDefault: false, Status: "unknown", DriverType: "cups"},
		}
		if !reflect.DeepEqual(printers, want) {
			t.Fatalf("ListPrinters() = %+v, want %+v", printers, want)
		}
	})

	t.Run("no default destination leaves all IsDefault false", func(t *testing.T) {
		stdout := "printer POS-58 is idle.  enabled since Tue Dec 22 20:00:00 2026\nno system default destination\n"
		runner := &mockCommandRunner{
			result: CommandResult{Stdout: []byte(stdout)},
		}
		a := NewCupsUnixAdapterWithRunner(runner, discardLogger)

		printers, err := a.ListPrinters(ctx)
		if err != nil {
			t.Fatalf("ListPrinters() unexpected error: %v", err)
		}
		if len(printers) != 1 || printers[0].IsDefault || printers[0].Status != "idle" || printers[0].DriverType != "cups" {
			t.Fatalf("unexpected printers: %+v", printers)
		}
	})

	t.Run("zero destinations exit 1 returns empty non-nil slice", func(t *testing.T) {
		runner := &mockCommandRunner{
			result: CommandResult{
				Stdout: []byte("no system default destination\n"),
				Stderr: []byte("lpstat: No destinations added.\n"),
			},
			err: errors.New("exit status 1"),
		}
		a := NewCupsUnixAdapterWithRunner(runner, discardLogger)

		printers, err := a.ListPrinters(ctx)
		if err != nil {
			t.Fatalf("ListPrinters() unexpected error: %v", err)
		}
		if printers == nil || len(printers) != 0 {
			t.Fatalf("ListPrinters() = %#v, want empty non-nil slice", printers)
		}
	})

	t.Run("missing lpstat binary returns ErrDriverUnavailable", func(t *testing.T) {
		runner := &mockCommandRunner{err: exec.ErrNotFound}
		a := NewCupsUnixAdapterWithRunner(runner, discardLogger)

		if _, err := a.ListPrinters(ctx); !errors.Is(err, ErrDriverUnavailable) {
			t.Fatalf("err = %v, want ErrDriverUnavailable", err)
		}
	})

	t.Run("cups scheduler down returns ErrDriverUnavailable", func(t *testing.T) {
		cases := []string{
			"lpstat: Connection refused",
			"lpstat: scheduler is not running",
			"lpstat: Error - cannot connect to server",
		}
		for _, stderr := range cases {
			runner := &mockCommandRunner{
				result: CommandResult{Stderr: []byte(stderr)},
				err:    errors.New("exit status 1"),
			}
			a := NewCupsUnixAdapterWithRunner(runner, discardLogger)
			if _, err := a.ListPrinters(ctx); !errors.Is(err, ErrDriverUnavailable) {
				t.Fatalf("stderr=%q err = %v, want ErrDriverUnavailable", stderr, err)
			}
		}
	})

	t.Run("generic lpstat error is propagated without sentinel", func(t *testing.T) {
		runner := &mockCommandRunner{
			result: CommandResult{Stderr: []byte("lpstat: Forbidden")},
			err:    errors.New("exit status 1"),
		}
		a := NewCupsUnixAdapterWithRunner(runner, discardLogger)

		_, err := a.ListPrinters(ctx)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if errors.Is(err, ErrDriverUnavailable) || errors.Is(err, ErrPrinterNotFound) {
			t.Fatalf("unexpected sentinel error: %v", err)
		}
	})
}

func TestCupsUnixAdapterPrintRaw(t *testing.T) {
	ctx := context.Background()
	discardLogger := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Run("single copy ESC/POS and drawer pulse via stdin", func(t *testing.T) {
		payload := []byte{0x1B, 0x40, 'H', 'o', 'l', 'a', 0x1B, 0x70, 0x00, 0x19, 0xFA}
		runner := &mockCommandRunner{
			result: CommandResult{Stdout: []byte("request id is POS-80-12 (0 file(s))\n")},
		}
		a := NewCupsUnixAdapterWithRunner(runner, discardLogger)

		if err := a.PrintRaw(ctx, "POS-80", payload, 1); err != nil {
			t.Fatalf("PrintRaw() unexpected error: %v", err)
		}
		if len(runner.calls) != 1 {
			t.Fatalf("expected 1 lp call, got %d", len(runner.calls))
		}
		call := runner.calls[0]
		wantArgs := []string{"-d", "POS-80", "-o", "raw", "-"}
		if call.name != "lp" || !reflect.DeepEqual(call.args, wantArgs) {
			t.Fatalf("got cmd %s %v, want lp %v", call.name, call.args, wantArgs)
		}
		if !bytes.Equal(call.stdin, payload) {
			t.Fatalf("got stdin %x, want %x", call.stdin, payload)
		}
	})

	t.Run("multiple copies streamed in single atomic raw job", func(t *testing.T) {
		payload := []byte{0x1B, 0x40, 'T', 'K', '\n'}
		runner := &mockCommandRunner{}
		a := NewCupsUnixAdapterWithRunner(runner, discardLogger)

		if err := a.PrintRaw(ctx, "POS-80", payload, 3); err != nil {
			t.Fatalf("PrintRaw() unexpected error: %v", err)
		}
		if len(runner.calls) != 1 {
			t.Fatalf("expected 1 lp call for 3 copies, got %d", len(runner.calls))
		}
		wantStdin := bytes.Repeat(payload, 3)
		if !bytes.Equal(runner.calls[0].stdin, wantStdin) {
			t.Fatalf("got stdin %q, want %q", runner.calls[0].stdin, wantStdin)
		}
	})

	t.Run("validation rejects invalid inputs before executing lp", func(t *testing.T) {
		runner := &mockCommandRunner{}
		a := NewCupsUnixAdapterWithRunner(runner, discardLogger)

		cases := []struct {
			name    string
			printer string
			data    []byte
			copies  int
		}{
			{"zero copies", "POS-80", []byte("x"), 0},
			{"negative copies", "POS-80", []byte("x"), -2},
			{"empty data", "POS-80", nil, 1},
			{"empty printer", "", []byte("x"), 1},
			{"leading dash", "-bad", []byte("x"), 1},
			{"space", "POS 80", []byte("x"), 1},
			{"tab", "POS\t80", []byte("x"), 1},
			{"slash", "POS/80", []byte("x"), 1},
			{"hash", "POS#80", []byte("x"), 1},
			{"control char", "POS\n80", []byte("x"), 1},
			{"del char", "POS\x7f80", []byte("x"), 1},
		}

		for _, tc := range cases {
			if err := a.PrintRaw(ctx, tc.printer, tc.data, tc.copies); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("%s: err = %v, want ErrInvalidInput", tc.name, err)
			}
		}
		if len(runner.calls) != 0 {
			t.Fatalf("expected 0 lp calls on invalid input, got %d", len(runner.calls))
		}
	})

	t.Run("error classification", func(t *testing.T) {
		cases := []struct {
			name   string
			stderr string
			err    error
			want   error
		}{
			{
				name:   "does not exist",
				stderr: "lp: Error - The printer or class does not exist.",
				err:    errors.New("exit status 1"),
				want:   ErrPrinterNotFound,
			},
			{
				name:   "unknown destination",
				stderr: "lp: Error - unknown destination \"NOPE\".",
				err:    errors.New("exit status 1"),
				want:   ErrPrinterNotFound,
			},
			{
				name: "missing lp binary",
				err:  exec.ErrNotFound,
				want: ErrDriverUnavailable,
			},
			{
				name:   "scheduler down",
				stderr: "lp: Scheduler is not running.",
				err:    errors.New("exit status 1"),
				want:   ErrDriverUnavailable,
			},
		}
		for _, tc := range cases {
			runner := &mockCommandRunner{
				result: CommandResult{Stderr: []byte(tc.stderr)},
				err:    tc.err,
			}
			a := NewCupsUnixAdapterWithRunner(runner, discardLogger)
			if err := a.PrintRaw(ctx, "POS-80", []byte("data"), 1); !errors.Is(err, tc.want) {
				t.Fatalf("%s: err = %v, want %v", tc.name, err, tc.want)
			}
		}

		genericRunner := &mockCommandRunner{
			result: CommandResult{Stderr: []byte("lp: Permission denied")},
			err:    errors.New("exit status 1"),
		}
		a := NewCupsUnixAdapterWithRunner(genericRunner, discardLogger)
		err := a.PrintRaw(ctx, "POS-80", []byte("data"), 1)
		if err == nil || errors.Is(err, ErrPrinterNotFound) || errors.Is(err, ErrDriverUnavailable) {
			t.Fatalf("generic error unexpected: %v", err)
		}
	})
}

func TestCupsUnixAdapterPrintPdf(t *testing.T) {
	ctx := context.Background()
	discardLogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pdfBytes := []byte("%PDF-1.4\n%test\n%%EOF\n")

	t.Run("custom integer and decimal dimensions write and clean temp file on success", func(t *testing.T) {
		cases := []struct {
			name      string
			paper     PaperSize
			copies    int
			wantMedia string
		}{
			{"integer mm", PaperSize{WidthMM: 50, HeightMM: 25}, 2, "media=Custom.50x25mm"},
			{"decimal mm", PaperSize{WidthMM: 58.5, HeightMM: 40}, 1, "media=Custom.58.5x40mm"},
			{"omitted paper", PaperSize{}, 3, ""},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				tmpDir := t.TempDir()
				var seenPath string
				var seenContent []byte

				runner := &mockCommandRunner{
					fn: func(_ context.Context, name string, args []string, _ []byte) (CommandResult, error) {
						if name != "lp" {
							t.Fatalf("expected lp, got %q", name)
						}
						if len(args) < 2 || args[len(args)-2] != "--" {
							t.Fatalf("expected trailing -- <tmpfile>, got %v", args)
						}
						seenPath = args[len(args)-1]
						if filepath.Dir(seenPath) != tmpDir {
							t.Fatalf("temp file %q not created in tempDir %q", seenPath, tmpDir)
						}
						info, statErr := os.Stat(seenPath)
						if statErr != nil {
							t.Fatalf("temp file missing during lp invocation: %v", statErr)
						}
						if perm := info.Mode().Perm(); perm != 0o600 {
							t.Fatalf("temp file perm = %o, want 0600", perm)
						}
						var readErr error
						seenContent, readErr = os.ReadFile(seenPath)
						if readErr != nil {
							t.Fatalf("read temp file during lp invocation: %v", readErr)
						}
						return CommandResult{Stdout: []byte("request id is XP-365B-7 (1 file(s))\n")}, nil
					},
				}

				a := NewCupsUnixAdapterWithRunner(runner, discardLogger)
				a.tempDir = tmpDir

				if err := a.PrintPdf(ctx, "XP-365B", pdfBytes, tc.paper, tc.copies); err != nil {
					t.Fatalf("PrintPdf() unexpected error: %v", err)
				}
				if !bytes.Equal(seenContent, pdfBytes) {
					t.Fatalf("temp file content mismatch: got %q, want %q", seenContent, pdfBytes)
				}
				if _, err := os.Stat(seenPath); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("expected temp file %q to be deleted after PrintPdf, stat err = %v", seenPath, err)
				}

				gotArgs := runner.calls[0].args
				var wantArgs []string
				wantArgs = append(wantArgs, "-d", "XP-365B", "-n", string(rune('0'+tc.copies)))
				if tc.wantMedia != "" {
					wantArgs = append(wantArgs, "-o", tc.wantMedia)
				}
				wantArgs = append(wantArgs, "-o", "fit-to-page=false", "-o", "print-scaling=none", "--", seenPath)
				if !reflect.DeepEqual(gotArgs, wantArgs) {
					t.Fatalf("got args %v, want %v", gotArgs, wantArgs)
				}
			})
		}
	})

	t.Run("temp file is removed on lp error and maps ErrPrinterNotFound", func(t *testing.T) {
		tmpDir := t.TempDir()
		var seenPath string
		runner := &mockCommandRunner{
			fn: func(_ context.Context, _ string, args []string, _ []byte) (CommandResult, error) {
				seenPath = args[len(args)-1]
				return CommandResult{
					Stderr: []byte("lp: Error - The printer or class does not exist."),
				}, errors.New("exit status 1")
			},
		}
		a := NewCupsUnixAdapterWithRunner(runner, discardLogger)
		a.tempDir = tmpDir

		err := a.PrintPdf(ctx, "MissingPrinter", pdfBytes, PaperSize{WidthMM: 50, HeightMM: 25}, 1)
		if !errors.Is(err, ErrPrinterNotFound) {
			t.Fatalf("err = %v, want ErrPrinterNotFound", err)
		}
		if seenPath == "" {
			t.Fatal("expected lp to be invoked with temp file path")
		}
		if _, statErr := os.Stat(seenPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected temp file %q deleted on error, stat err = %v", seenPath, statErr)
		}
	})

	t.Run("validation rejects invalid inputs before creating temp file or running lp", func(t *testing.T) {
		tmpDir := t.TempDir()
		runner := &mockCommandRunner{}
		a := NewCupsUnixAdapterWithRunner(runner, discardLogger)
		a.tempDir = tmpDir

		cases := []struct {
			name    string
			printer string
			data    []byte
			paper   PaperSize
			copies  int
		}{
			{"zero copies", "XP-365B", pdfBytes, PaperSize{WidthMM: 50, HeightMM: 25}, 0},
			{"empty pdf", "XP-365B", nil, PaperSize{WidthMM: 50, HeightMM: 25}, 1},
			{"bad printer name", "-XP-365B", pdfBytes, PaperSize{WidthMM: 50, HeightMM: 25}, 1},
			{"partial width only", "XP-365B", pdfBytes, PaperSize{WidthMM: 50, HeightMM: 0}, 1},
			{"partial height only", "XP-365B", pdfBytes, PaperSize{WidthMM: 0, HeightMM: 25}, 1},
			{"negative width", "XP-365B", pdfBytes, PaperSize{WidthMM: -10, HeightMM: 25}, 1},
			{"negative height", "XP-365B", pdfBytes, PaperSize{WidthMM: 50, HeightMM: -1}, 1},
			{"NaN width", "XP-365B", pdfBytes, PaperSize{WidthMM: math.NaN(), HeightMM: 25}, 1},
			{"Inf height", "XP-365B", pdfBytes, PaperSize{WidthMM: 50, HeightMM: math.Inf(1)}, 1},
		}

		for _, tc := range cases {
			if err := a.PrintPdf(ctx, tc.printer, tc.data, tc.paper, tc.copies); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("%s: err = %v, want ErrInvalidInput", tc.name, err)
			}
		}
		if len(runner.calls) != 0 {
			t.Fatalf("expected 0 lp calls, got %d", len(runner.calls))
		}
		entries, err := os.ReadDir(tmpDir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("expected no temp files left behind, found %d", len(entries))
		}
	})
}

func TestWithPOSIXLocale(t *testing.T) {
	in := []string{
		"PATH=/usr/bin:/bin",
		"LC_ALL=es_AR.UTF-8",
		"LANG=es_AR.UTF-8",
		"LC_MESSAGES=es_AR.UTF-8",
		"HOME=/home/test",
	}

	got := withPOSIXLocale(in)
	want := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/home/test",
		"LC_ALL=C",
		"LANG=C",
		"LC_MESSAGES=C",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("withPOSIXLocale() = %v, want %v", got, want)
	}
}

func TestRepeatReader(t *testing.T) {
	data := []byte("ABCDE")
	r := newRepeatReader(data, 4)

	var out bytes.Buffer
	buf := make([]byte, 3)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			out.Write(buf[:n])
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("Read() unexpected error: %v", err)
		}
	}

	want := bytes.Repeat(data, 4)
	if !bytes.Equal(out.Bytes(), want) {
		t.Fatalf("repeatReader output = %q, want %q", out.Bytes(), want)
	}
}
