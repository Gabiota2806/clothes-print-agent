package driver

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestStubDriverDetectOS(t *testing.T) {
	d := NewStubDriver("", nil)
	if got := d.DetectOS(); got != runtime.GOOS {
		t.Fatalf("DetectOS() = %q, want %q", got, runtime.GOOS)
	}
}

func TestStubDriverListPrinters(t *testing.T) {
	ctx := context.Background()

	t.Run("empty returns non-nil slice", func(t *testing.T) {
		d := NewStubDriver("", nil)
		printers, err := d.ListPrinters(ctx)
		if err != nil {
			t.Fatalf("ListPrinters() unexpected error: %v", err)
		}
		if printers == nil {
			t.Fatal("ListPrinters() returned nil slice, want non-nil empty slice")
		}
		if len(printers) != 0 {
			t.Fatalf("len(ListPrinters()) = %d, want 0", len(printers))
		}
	})

	t.Run("populated returns configured stub printer", func(t *testing.T) {
		d := NewStubDriver("ThermalStub-80mm", nil)
		printers, err := d.ListPrinters(ctx)
		if err != nil {
			t.Fatalf("ListPrinters() unexpected error: %v", err)
		}
		if len(printers) != 1 {
			t.Fatalf("len(ListPrinters()) = %d, want 1", len(printers))
		}
		got := printers[0]
		if got.Name != "ThermalStub-80mm" || !got.IsDefault || got.Status != "idle" || got.DriverType != "stub" {
			t.Fatalf("unexpected printer info: %+v", got)
		}
	})
}

func TestStubDriverPrintRaw(t *testing.T) {
	ctx := context.Background()

	t.Run("validation errors", func(t *testing.T) {
		d := NewStubDriver("Stub1", nil)
		if err := d.PrintRaw(ctx, "Stub1", []byte("data"), 0); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("copies=0 err = %v, want ErrInvalidInput", err)
		}
		if err := d.PrintRaw(ctx, "Stub1", nil, 1); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("empty data err = %v, want ErrInvalidInput", err)
		}
	})

	t.Run("printer not found", func(t *testing.T) {
		empty := NewStubDriver("", nil)
		if err := empty.PrintRaw(ctx, "Stub1", []byte("ESC"), 1); !errors.Is(err, ErrPrinterNotFound) {
			t.Fatalf("no stub printer err = %v, want ErrPrinterNotFound", err)
		}
		d := NewStubDriver("Stub1", nil)
		if err := d.PrintRaw(ctx, "Other", []byte("ESC"), 1); !errors.Is(err, ErrPrinterNotFound) {
			t.Fatalf("wrong printer err = %v, want ErrPrinterNotFound", err)
		}
	})

	t.Run("success logs job", func(t *testing.T) {
		var buf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&buf, nil))
		d := NewStubDriver("Stub1", logger)
		if err := d.PrintRaw(ctx, "Stub1", []byte("hello"), 2); err != nil {
			t.Fatalf("PrintRaw() unexpected error: %v", err)
		}
		if !strings.Contains(buf.String(), "stub print raw job") {
			t.Fatalf("expected log message, got %q", buf.String())
		}
	})
}

func TestStubDriverPrintPdf(t *testing.T) {
	ctx := context.Background()
	paper := PaperSize{WidthMM: 80, HeightMM: 120}

	t.Run("validation errors", func(t *testing.T) {
		d := NewStubDriver("Stub1", nil)
		if err := d.PrintPdf(ctx, "Stub1", []byte("%PDF"), paper, -1); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("copies=-1 err = %v, want ErrInvalidInput", err)
		}
		if err := d.PrintPdf(ctx, "Stub1", []byte{}, paper, 1); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("empty data err = %v, want ErrInvalidInput", err)
		}
	})

	t.Run("printer not found", func(t *testing.T) {
		empty := NewStubDriver("", nil)
		if err := empty.PrintPdf(ctx, "Stub1", []byte("%PDF"), paper, 1); !errors.Is(err, ErrPrinterNotFound) {
			t.Fatalf("no stub printer err = %v, want ErrPrinterNotFound", err)
		}
		d := NewStubDriver("Stub1", nil)
		if err := d.PrintPdf(ctx, "Other", []byte("%PDF"), paper, 1); !errors.Is(err, ErrPrinterNotFound) {
			t.Fatalf("wrong printer err = %v, want ErrPrinterNotFound", err)
		}
	})

	t.Run("success with nil logger and custom logger", func(t *testing.T) {
		dNil := NewStubDriver("Stub1", nil)
		if err := dNil.PrintPdf(ctx, "Stub1", []byte("%PDF-1.4"), paper, 1); err != nil {
			t.Fatalf("PrintPdf() with nil logger unexpected error: %v", err)
		}

		var buf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&buf, nil))
		d := NewStubDriver("Stub1", logger)
		if err := d.PrintPdf(ctx, "Stub1", []byte("%PDF-1.4"), paper, 3); err != nil {
			t.Fatalf("PrintPdf() unexpected error: %v", err)
		}
		if !strings.Contains(buf.String(), "stub print pdf job") {
			t.Fatalf("expected log message, got %q", buf.String())
		}
	})
}

func TestNewDefaultDriver(t *testing.T) {
	t.Run("non-empty stub printer selects StubDriver", func(t *testing.T) {
		d := NewDefaultDriver("  Stub-POS  ", nil)
		stub, ok := d.(*StubDriver)
		if !ok {
			t.Fatalf("expected *StubDriver, got %T", d)
		}
		printers, err := stub.ListPrinters(context.Background())
		if err != nil {
			t.Fatalf("ListPrinters() unexpected error: %v", err)
		}
		if len(printers) != 1 || printers[0].Name != "Stub-POS" || printers[0].DriverType != "stub" {
			t.Fatalf("unexpected stub printers: %+v", printers)
		}
	})

	t.Run("empty stub printer delegates to native platform driver", func(t *testing.T) {
		d := NewDefaultDriver("   ", nil)
		expected := NewPlatformDriver(nil)
		if reflect.TypeOf(d) != reflect.TypeOf(expected) {
			t.Fatalf("NewDefaultDriver(\"\") returned %T, want %T", d, expected)
		}
		if got := d.DetectOS(); got != runtime.GOOS {
			t.Fatalf("DetectOS() = %q, want %q", got, runtime.GOOS)
		}
	})
}
