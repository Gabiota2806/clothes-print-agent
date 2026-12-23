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
	"testing"
)

type mockWinSpoolBackend struct {
	records        []winPrinterRecord
	enumErr        error
	defaultName    string
	defaultErr     error
	existsErr      error
	existsCalls    []string
	writeRawErr    error
	writeRawCalls  []recordedRawWrite
	enumCallCount  int
	defaultCalls   int
	writeRawCalled bool
}

type recordedRawWrite struct {
	printerName string
	docName     string
	data        []byte
	copies      int
}

func (m *mockWinSpoolBackend) EnumPrinters(_ context.Context) ([]winPrinterRecord, error) {
	m.enumCallCount++
	if m.enumErr != nil {
		return nil, m.enumErr
	}
	return m.records, nil
}

func (m *mockWinSpoolBackend) DefaultPrinter(_ context.Context) (string, error) {
	m.defaultCalls++
	if m.defaultErr != nil {
		return "", m.defaultErr
	}
	return m.defaultName, nil
}

func (m *mockWinSpoolBackend) PrinterExists(_ context.Context, printerName string) error {
	m.existsCalls = append(m.existsCalls, printerName)
	return m.existsErr
}

func (m *mockWinSpoolBackend) WriteRawDocument(_ context.Context, printerName, docName string, data []byte, copies int) error {
	m.writeRawCalled = true
	copied := make([]byte, len(data))
	copy(copied, data)
	m.writeRawCalls = append(m.writeRawCalls, recordedRawWrite{
		printerName: printerName,
		docName:     docName,
		data:        copied,
		copies:      copies,
	})
	return m.writeRawErr
}

type mockPDFPrinter struct {
	calls []recordedPDFCall
	err   error
}

type recordedPDFCall struct {
	printerName string
	data        []byte
	paper       PaperSize
	copies      int
}

func (m *mockPDFPrinter) PrintPDF(_ context.Context, printerName string, data []byte, paper PaperSize, copies int) error {
	copied := make([]byte, len(data))
	copy(copied, data)
	m.calls = append(m.calls, recordedPDFCall{
		printerName: printerName,
		data:        copied,
		paper:       paper,
		copies:      copies,
	})
	return m.err
}

type mockSumatraRunner struct {
	calls  []recordedSumatraCall
	result sumatraResult
	err    error
	fn     func(ctx context.Context, binaryPath string, args []string) (sumatraResult, error)
}

type recordedSumatraCall struct {
	binaryPath string
	args       []string
}

func (m *mockSumatraRunner) Run(ctx context.Context, binaryPath string, args []string) (sumatraResult, error) {
	copiedArgs := make([]string, len(args))
	copy(copiedArgs, args)
	m.calls = append(m.calls, recordedSumatraCall{
		binaryPath: binaryPath,
		args:       copiedArgs,
	})
	if m.fn != nil {
		return m.fn(ctx, binaryPath, copiedArgs)
	}
	return m.result, m.err
}

func TestWindowsSpoolerAdapterDetectOS(t *testing.T) {
	a := NewWindowsSpoolerAdapterWithDeps(&mockWinSpoolBackend{}, &mockPDFPrinter{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if got := a.DetectOS(); got != runtime.GOOS {
		t.Fatalf("DetectOS() = %q, want %q", got, runtime.GOOS)
	}
}

func TestWindowsSpoolerAdapterListPrinters(t *testing.T) {
	ctx := context.Background()
	discardLogger := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Run("maps statuses, skips empty names, and matches default case-insensitively", func(t *testing.T) {
		backend := &mockWinSpoolBackend{
			records: []winPrinterRecord{
				{Name: "POS-80", Status: 0, Attributes: 0, Jobs: 0},
				{Name: "XP-365B", Status: winPrinterStatusPowerSave | winPrinterStatusWaiting, Attributes: 0, Jobs: 0},
				{Name: "LabelQueue", Status: 0, Attributes: 0, Jobs: 2},
				{Name: "PausedPOS", Status: winPrinterStatusPaused, Attributes: 0, Jobs: 0},
				{Name: "OfflinePOS", Status: 0, Attributes: winPrinterAttrWorkOffline, Jobs: 0},
				{Name: "PaperOutPOS", Status: winPrinterStatusPaperOut, Attributes: 0, Jobs: 0},
				{Name: "DoorOpenPOS", Status: winPrinterStatusDoorOpen, Attributes: 0, Jobs: 0},
				{Name: "ErrorPOS", Status: winPrinterStatusError, Attributes: 0, Jobs: 0},
				{Name: "UnknownPOS", Status: winPrinterStatusServerUnknown, Attributes: 0, Jobs: 0},
				{Name: "", Status: 0, Attributes: 0, Jobs: 0},
			},
			defaultName: "xp-365b",
		}
		a := NewWindowsSpoolerAdapterWithDeps(backend, &mockPDFPrinter{}, discardLogger)

		got, err := a.ListPrinters(ctx)
		if err != nil {
			t.Fatalf("ListPrinters() unexpected error: %v", err)
		}

		want := []PrinterInfo{
			{Name: "POS-80", IsDefault: false, Status: "idle", DriverType: "winspool"},
			{Name: "XP-365B", IsDefault: true, Status: "idle", DriverType: "winspool"},
			{Name: "LabelQueue", IsDefault: false, Status: "printing", DriverType: "winspool"},
			{Name: "PausedPOS", IsDefault: false, Status: "disabled", DriverType: "winspool"},
			{Name: "OfflinePOS", IsDefault: false, Status: "disabled", DriverType: "winspool"},
			{Name: "PaperOutPOS", IsDefault: false, Status: "error", DriverType: "winspool"},
			{Name: "DoorOpenPOS", IsDefault: false, Status: "error", DriverType: "winspool"},
			{Name: "ErrorPOS", IsDefault: false, Status: "error", DriverType: "winspool"},
			{Name: "UnknownPOS", IsDefault: false, Status: "unknown", DriverType: "winspool"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("ListPrinters() = %+v, want %+v", got, want)
		}
	})

	t.Run("zero printers returns empty non-nil slice", func(t *testing.T) {
		backend := &mockWinSpoolBackend{records: nil}
		a := NewWindowsSpoolerAdapterWithDeps(backend, &mockPDFPrinter{}, discardLogger)

		got, err := a.ListPrinters(ctx)
		if err != nil {
			t.Fatalf("ListPrinters() unexpected error: %v", err)
		}
		if got == nil || len(got) != 0 {
			t.Fatalf("ListPrinters() = %#v, want empty non-nil slice", got)
		}
	})

	t.Run("default printer lookup failure does not fail listing", func(t *testing.T) {
		backend := &mockWinSpoolBackend{
			records:    []winPrinterRecord{{Name: "Microsoft Print to PDF"}},
			defaultErr: errors.New("access denied"),
		}
		a := NewWindowsSpoolerAdapterWithDeps(backend, &mockPDFPrinter{}, discardLogger)

		got, err := a.ListPrinters(ctx)
		if err != nil {
			t.Fatalf("ListPrinters() unexpected error: %v", err)
		}
		if len(got) != 1 || got[0].IsDefault || got[0].Name != "Microsoft Print to PDF" {
			t.Fatalf("unexpected printers: %+v", got)
		}
	})

	t.Run("spooler unavailable and nil backend return ErrDriverUnavailable", func(t *testing.T) {
		backend := &mockWinSpoolBackend{enumErr: ErrDriverUnavailable}
		a := NewWindowsSpoolerAdapterWithDeps(backend, &mockPDFPrinter{}, discardLogger)
		if _, err := a.ListPrinters(ctx); !errors.Is(err, ErrDriverUnavailable) {
			t.Fatalf("err = %v, want ErrDriverUnavailable", err)
		}

		nilAdapter := NewWindowsSpoolerAdapterWithDeps(nil, nil, discardLogger)
		if _, err := nilAdapter.ListPrinters(ctx); !errors.Is(err, ErrDriverUnavailable) {
			t.Fatalf("nil backend err = %v, want ErrDriverUnavailable", err)
		}
	})
}

func TestWindowsSpoolerAdapterPrintRaw(t *testing.T) {
	ctx := context.Background()
	discardLogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	payload := []byte{0x1B, 0x40, 'H', 'o', 'l', 'a', 0x1B, 0x70, 0x00, 0x19, 0xFA}

	t.Run("accepts Windows names with spaces, parentheses, UNC paths, and accents", func(t *testing.T) {
		names := []string{
			"Microsoft Print to PDF",
			"XP-365B (Copy 1)",
			`\\CAJA1\POS-80`,
			"Ropería Cajón 1",
		}
		for _, name := range names {
			backend := &mockWinSpoolBackend{}
			a := NewWindowsSpoolerAdapterWithDeps(backend, &mockPDFPrinter{}, discardLogger)
			if err := a.PrintRaw(ctx, name, payload, 2); err != nil {
				t.Fatalf("PrintRaw(%q) unexpected error: %v", name, err)
			}
			if len(backend.writeRawCalls) != 1 {
				t.Fatalf("expected 1 write call for %q, got %d", name, len(backend.writeRawCalls))
			}
			call := backend.writeRawCalls[0]
			if call.printerName != name || call.docName != windowsRawDocName || call.copies != 2 || !bytes.Equal(call.data, payload) {
				t.Fatalf("unexpected raw call for %q: %+v", name, call)
			}
		}
	})

	t.Run("rejects invalid inputs before invoking spooler", func(t *testing.T) {
		backend := &mockWinSpoolBackend{}
		a := NewWindowsSpoolerAdapterWithDeps(backend, &mockPDFPrinter{}, discardLogger)

		cases := []struct {
			name    string
			printer string
			data    []byte
			copies  int
		}{
			{"zero copies", "POS-80", payload, 0},
			{"negative copies", "POS-80", payload, -1},
			{"empty data", "POS-80", nil, 1},
			{"empty printer", "", payload, 1},
			{"whitespace printer", "   ", payload, 1},
			{"nul char", "POS\x0080", payload, 1},
			{"newline char", "POS\n80", payload, 1},
			{"tab char", "POS\t80", payload, 1},
			{"del char", "POS\x7f80", payload, 1},
		}

		for _, tc := range cases {
			if err := a.PrintRaw(ctx, tc.printer, tc.data, tc.copies); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("%s: err = %v, want ErrInvalidInput", tc.name, err)
			}
		}
		if backend.writeRawCalled {
			t.Fatal("expected spooler not to be called on invalid input")
		}
	})

	t.Run("propagates ErrPrinterNotFound and ErrDriverUnavailable", func(t *testing.T) {
		for _, want := range []error{ErrPrinterNotFound, ErrDriverUnavailable} {
			backend := &mockWinSpoolBackend{writeRawErr: want}
			a := NewWindowsSpoolerAdapterWithDeps(backend, &mockPDFPrinter{}, discardLogger)
			if err := a.PrintRaw(ctx, "POS-80", payload, 1); !errors.Is(err, want) {
				t.Fatalf("err = %v, want %v", err, want)
			}
		}
	})
}

func TestWindowsSpoolerAdapterPrintPdf(t *testing.T) {
	ctx := context.Background()
	discardLogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pdfBytes := []byte("%PDF-1.4\n%%EOF\n")

	t.Run("missing printer fails before invoking PDF strategy", func(t *testing.T) {
		backend := &mockWinSpoolBackend{existsErr: ErrPrinterNotFound}
		pdfMock := &mockPDFPrinter{}
		a := NewWindowsSpoolerAdapterWithDeps(backend, pdfMock, discardLogger)

		err := a.PrintPdf(ctx, "Missing Printer", pdfBytes, PaperSize{WidthMM: 50, HeightMM: 25}, 1)
		if !errors.Is(err, ErrPrinterNotFound) {
			t.Fatalf("err = %v, want ErrPrinterNotFound", err)
		}
		if len(pdfMock.calls) != 0 {
			t.Fatalf("expected 0 PDF strategy calls when printer does not exist, got %d", len(pdfMock.calls))
		}
	})

	t.Run("existing printer delegates to PDF strategy", func(t *testing.T) {
		backend := &mockWinSpoolBackend{}
		pdfMock := &mockPDFPrinter{}
		a := NewWindowsSpoolerAdapterWithDeps(backend, pdfMock, discardLogger)
		paper := PaperSize{WidthMM: 50, HeightMM: 25}

		if err := a.PrintPdf(ctx, "XP-365B", pdfBytes, paper, 2); err != nil {
			t.Fatalf("PrintPdf() unexpected error: %v", err)
		}
		if !reflect.DeepEqual(backend.existsCalls, []string{"XP-365B"}) {
			t.Fatalf("existsCalls = %v, want [XP-365B]", backend.existsCalls)
		}
		if len(pdfMock.calls) != 1 || pdfMock.calls[0].printerName != "XP-365B" || pdfMock.calls[0].copies != 2 || pdfMock.calls[0].paper != paper {
			t.Fatalf("unexpected PDF strategy calls: %+v", pdfMock.calls)
		}
	})

	t.Run("invalid paper rejected before touching spooler", func(t *testing.T) {
		backend := &mockWinSpoolBackend{}
		pdfMock := &mockPDFPrinter{}
		a := NewWindowsSpoolerAdapterWithDeps(backend, pdfMock, discardLogger)

		cases := []PaperSize{
			{WidthMM: 50, HeightMM: 0},
			{WidthMM: 0, HeightMM: 25},
			{WidthMM: -10, HeightMM: 25},
			{WidthMM: math.NaN(), HeightMM: 25},
			{WidthMM: 50, HeightMM: math.Inf(1)},
		}
		for _, paper := range cases {
			if err := a.PrintPdf(ctx, "XP-365B", pdfBytes, paper, 1); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("paper=%+v err = %v, want ErrInvalidInput", paper, err)
			}
		}
		if len(backend.existsCalls) != 0 || len(pdfMock.calls) != 0 {
			t.Fatal("expected no backend or PDF strategy calls on invalid paper")
		}
	})
}

func TestSumatraPDFStrategy(t *testing.T) {
	ctx := context.Background()
	pdfBytes := []byte("%PDF-1.4\n%win-test\n%%EOF\n")

	t.Run("builds args and writes private temp file removed on success", func(t *testing.T) {
		cases := []struct {
			name         string
			paper        PaperSize
			copies       int
			wantSettings string
		}{
			{"integer mm and multiple copies", PaperSize{WidthMM: 50, HeightMM: 25}, 2, "noscale,paper=50mm x 25mm,2x"},
			{"decimal mm and single copy", PaperSize{WidthMM: 58.5, HeightMM: 40}, 1, "noscale,paper=58.5mm x 40mm"},
			{"omitted paper and multiple copies", PaperSize{}, 3, "noscale,3x"},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				tmpDir := t.TempDir()
				var seenPath string
				var seenBytes []byte

				runner := &mockSumatraRunner{
					fn: func(_ context.Context, binaryPath string, args []string) (sumatraResult, error) {
						if binaryPath != `C:\Sumatra\SumatraPDF.exe` {
							t.Fatalf("binaryPath = %q, want %q", binaryPath, `C:\Sumatra\SumatraPDF.exe`)
						}
						if len(args) != 6 {
							t.Fatalf("len(args) = %d (%v), want 6", len(args), args)
						}
						seenPath = args[5]
						if filepath.Dir(seenPath) != tmpDir {
							t.Fatalf("temp file %q not created in %q", seenPath, tmpDir)
						}
						info, statErr := os.Stat(seenPath)
						if statErr != nil {
							t.Fatalf("temp file missing during runner call: %v", statErr)
						}
						if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
							t.Fatalf("temp file perm = %o, want 0600", info.Mode().Perm())
						}
						var readErr error
						seenBytes, readErr = os.ReadFile(seenPath)
						if readErr != nil {
							t.Fatalf("read temp file: %v", readErr)
						}
						wantPrefix := []string{"-silent", "-print-to", "XP-365B", "-print-settings", tc.wantSettings}
						if !reflect.DeepEqual(args[:5], wantPrefix) {
							t.Fatalf("args[:5] = %v, want %v", args[:5], wantPrefix)
						}
						return sumatraResult{}, nil
					},
				}

				strategy := &SumatraPDFStrategy{
					runner:        runner,
					resolveBinary: func() (string, error) { return `C:\Sumatra\SumatraPDF.exe`, nil },
					tempDir:       tmpDir,
				}
				if err := strategy.PrintPDF(ctx, "XP-365B", pdfBytes, tc.paper, tc.copies); err != nil {
					t.Fatalf("PrintPDF() unexpected error: %v", err)
				}
				if !bytes.Equal(seenBytes, pdfBytes) {
					t.Fatalf("temp file content mismatch: got %q, want %q", seenBytes, pdfBytes)
				}
				if _, err := os.Stat(seenPath); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("expected temp file %q to be deleted, stat err = %v", seenPath, err)
				}
			})
		}
	})

	t.Run("exit code 4 maps to ErrPrinterNotFound and cleans temp file", func(t *testing.T) {
		tmpDir := t.TempDir()
		var seenPath string
		runner := &mockSumatraRunner{
			fn: func(_ context.Context, _ string, args []string) (sumatraResult, error) {
				seenPath = args[5]
				return sumatraResult{ExitCode: 4}, errors.New("exit status 4")
			},
		}
		strategy := &SumatraPDFStrategy{
			runner:        runner,
			resolveBinary: func() (string, error) { return "SumatraPDF.exe", nil },
			tempDir:       tmpDir,
		}
		if err := strategy.PrintPDF(ctx, "NoPrinter", pdfBytes, PaperSize{WidthMM: 50, HeightMM: 25}, 1); !errors.Is(err, ErrPrinterNotFound) {
			t.Fatalf("err = %v, want ErrPrinterNotFound", err)
		}
		if _, err := os.Stat(seenPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected temp file %q deleted on error, stat err = %v", seenPath, err)
		}
	})

	t.Run("exec.ErrNotFound maps to ErrDriverUnavailable and missing binary skips temp file", func(t *testing.T) {
		tmpDir := t.TempDir()
		missingStrategy := &SumatraPDFStrategy{
			runner:        &mockSumatraRunner{},
			resolveBinary: func() (string, error) { return "", ErrDriverUnavailable },
			tempDir:       tmpDir,
		}
		if err := missingStrategy.PrintPDF(ctx, "XP-365B", pdfBytes, PaperSize{}, 1); !errors.Is(err, ErrDriverUnavailable) {
			t.Fatalf("missing binary err = %v, want ErrDriverUnavailable", err)
		}
		entries, err := os.ReadDir(tmpDir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("expected no temp files when binary resolution fails, got %d", len(entries))
		}

		notFoundRunner := &mockSumatraRunner{err: exec.ErrNotFound}
		strategy := &SumatraPDFStrategy{
			runner:        notFoundRunner,
			resolveBinary: func() (string, error) { return "SumatraPDF.exe", nil },
			tempDir:       tmpDir,
		}
		if err := strategy.PrintPDF(ctx, "XP-365B", pdfBytes, PaperSize{}, 1); !errors.Is(err, ErrDriverUnavailable) {
			t.Fatalf("exec.ErrNotFound err = %v, want ErrDriverUnavailable", err)
		}
	})
}

func TestResolveSumatraBinary(t *testing.T) {
	touch := func(t *testing.T, path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", path, err)
		}
		if err := os.WriteFile(path, []byte("exe"), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	t.Run("explicit valid path wins", func(t *testing.T) {
		root := t.TempDir()
		explicit := filepath.Join(root, "custom", "SumatraPDF.exe")
		touch(t, explicit)
		other := filepath.Join(root, "SumatraPDF.exe")
		touch(t, other)

		got, err := resolveSumatraBinary(explicit, []string{other}, nil, os.Stat)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != explicit {
			t.Fatalf("got %q, want %q", got, explicit)
		}
	})

	t.Run("explicit invalid path fails fast without fallback", func(t *testing.T) {
		root := t.TempDir()
		other := filepath.Join(root, "SumatraPDF.exe")
		touch(t, other)

		_, err := resolveSumatraBinary(filepath.Join(root, "missing.exe"), []string{other}, func(string) (string, error) {
			return other, nil
		}, os.Stat)
		if !errors.Is(err, ErrDriverUnavailable) {
			t.Fatalf("err = %v, want ErrDriverUnavailable", err)
		}
	})

	t.Run("cascade checks exe dir, tools dir, env dirs, then LookPath", func(t *testing.T) {
		root := t.TempDir()
		exePath := filepath.Join(root, "app", "agent.exe")
		localApp := filepath.Join(root, "localappdata")
		progFiles := filepath.Join(root, "progfiles")
		env := map[string]string{
			"LOCALAPPDATA": localApp,
			"ProgramFiles": progFiles,
		}
		candidates := windowsSumatraCandidates(exePath, func(k string) string { return env[k] })

		pathBin := filepath.Join(root, "from-path", "SumatraPDF.exe")
		touch(t, pathBin)

		got, err := resolveSumatraBinary("", candidates, func(name string) (string, error) {
			if name == "SumatraPDF.exe" {
				return pathBin, nil
			}
			return "", exec.ErrNotFound
		}, os.Stat)
		if err != nil || got != pathBin {
			t.Fatalf("LookPath fallback got (%q, %v), want (%q, nil)", got, err, pathBin)
		}

		progBin := filepath.Join(progFiles, "SumatraPDF", "SumatraPDF.exe")
		touch(t, progBin)
		if got, err = resolveSumatraBinary("", candidates, nil, os.Stat); err != nil || got != progBin {
			t.Fatalf("ProgramFiles got (%q, %v), want (%q, nil)", got, err, progBin)
		}

		localBin := filepath.Join(localApp, "SumatraPDF", "SumatraPDF.exe")
		touch(t, localBin)
		if got, err = resolveSumatraBinary("", candidates, nil, os.Stat); err != nil || got != localBin {
			t.Fatalf("LOCALAPPDATA got (%q, %v), want (%q, nil)", got, err, localBin)
		}

		toolsBin := filepath.Join(root, "app", "tools", "SumatraPDF.exe")
		touch(t, toolsBin)
		if got, err = resolveSumatraBinary("", candidates, nil, os.Stat); err != nil || got != toolsBin {
			t.Fatalf("tools dir got (%q, %v), want (%q, nil)", got, err, toolsBin)
		}

		exeDirBin := filepath.Join(root, "app", "SumatraPDF.exe")
		touch(t, exeDirBin)
		if got, err = resolveSumatraBinary("", candidates, nil, os.Stat); err != nil || got != exeDirBin {
			t.Fatalf("exe dir got (%q, %v), want (%q, nil)", got, err, exeDirBin)
		}
	})

	t.Run("nothing found returns ErrDriverUnavailable", func(t *testing.T) {
		_, err := resolveSumatraBinary("", []string{filepath.Join(t.TempDir(), "nope.exe")}, func(string) (string, error) {
			return "", exec.ErrNotFound
		}, os.Stat)
		if !errors.Is(err, ErrDriverUnavailable) {
			t.Fatalf("err = %v, want ErrDriverUnavailable", err)
		}
	})
}
