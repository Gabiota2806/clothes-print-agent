//go:build windows

package driver

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"runtime"
	"syscall"
	"testing"
	"unsafe"
)

func TestWindowsPlatformFactory(t *testing.T) {
	d := NewDefaultDriver("", nil)
	if _, ok := d.(*WindowsSpoolerAdapter); !ok {
		t.Fatalf("NewDefaultDriver(\"\") returned %T, want *WindowsSpoolerAdapter", d)
	}
	if got := d.DetectOS(); got != "windows" {
		t.Fatalf("DetectOS() = %q, want %q", got, "windows")
	}
}

func TestWin32StructABISizes(t *testing.T) {
	var wantPrinterInfo2 uintptr
	switch runtime.GOARCH {
	case "amd64", "arm64":
		wantPrinterInfo2 = 136
	case "386", "arm":
		wantPrinterInfo2 = 84
	default:
		t.Skipf("unsupported GOARCH %s", runtime.GOARCH)
	}

	if got := unsafe.Sizeof(printerInfo2W{}); got != wantPrinterInfo2 {
		t.Fatalf("sizeof(printerInfo2W) = %d, want %d on %s", got, wantPrinterInfo2, runtime.GOARCH)
	}

	wantDocInfo1 := 3 * unsafe.Sizeof(uintptr(0))
	if got := unsafe.Sizeof(docInfo1W{}); got != wantDocInfo1 {
		t.Fatalf("sizeof(docInfo1W) = %d, want %d on %s", got, wantDocInfo1, runtime.GOARCH)
	}
}

func TestUTF16PtrToString(t *testing.T) {
	if got := utf16PtrToString(nil); got != "" {
		t.Fatalf("utf16PtrToString(nil) = %q, want empty", got)
	}

	cases := []string{
		"POS-80",
		"Microsoft Print to PDF",
		"Ropería Ñandú ÁÉÍÓÚ",
	}
	for _, want := range cases {
		ptr, err := syscall.UTF16PtrFromString(want)
		if err != nil {
			t.Fatalf("UTF16PtrFromString(%q): %v", want, err)
		}
		if got := utf16PtrToString(ptr); got != want {
			t.Fatalf("utf16PtrToString(%q) = %q, want %q", want, got, want)
		}
		runtime.KeepAlive(ptr)
	}
}

func TestClassifyWinSpoolError(t *testing.T) {
	cases := []struct {
		err  error
		want error
	}{
		{winErrInvalidPrinterName, ErrPrinterNotFound},
		{winErrPrinterDeleted, ErrPrinterNotFound},
		{winErrRPCServerUnavail, ErrDriverUnavailable},
		{winErrServiceNotActive, ErrDriverUnavailable},
		{winErrEPTNotRegistered, ErrDriverUnavailable},
		{winErrRPCUnknownInterface, ErrDriverUnavailable},
	}

	for _, tc := range cases {
		got := classifyWinSpoolError("Op", "POS-80", tc.err)
		if !errors.Is(got, tc.want) {
			t.Fatalf("classifyWinSpoolError(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}

	generic := classifyWinSpoolError("Op", "POS-80", syscall.Errno(5))
	if errors.Is(generic, ErrPrinterNotFound) || errors.Is(generic, ErrDriverUnavailable) {
		t.Fatalf("unexpected sentinel for ACCESS_DENIED: %v", generic)
	}
}

func TestWindowsSpoolerAdapterLiveSmoke(t *testing.T) {
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	a := NewWindowsSpoolerAdapter(logger)

	printers, err := a.ListPrinters(ctx)
	if err != nil {
		if errors.Is(err, ErrDriverUnavailable) {
			t.Logf("Print Spooler unavailable on runner: %v", err)
			return
		}
		t.Fatalf("ListPrinters() unexpected error: %v", err)
	}
	if printers == nil {
		t.Fatal("ListPrinters() returned nil slice")
	}
	for _, p := range printers {
		if p.DriverType != "winspool" {
			t.Fatalf("unexpected DriverType %q for printer %q", p.DriverType, p.Name)
		}
	}

	err = a.PrintRaw(ctx, "__nonexistent_clothes_print_agent_test_printer__", []byte{0x1B, 0x40}, 1)
	if !errors.Is(err, ErrPrinterNotFound) && !errors.Is(err, ErrDriverUnavailable) {
		t.Fatalf("PrintRaw(nonexistent) err = %v, want ErrPrinterNotFound or ErrDriverUnavailable", err)
	}
}
