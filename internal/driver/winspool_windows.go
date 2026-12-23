//go:build windows

package driver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

const (
	winErrFileNotFound        syscall.Errno = 2
	winErrInsufficientBuffer  syscall.Errno = 122
	winErrServiceNotActive    syscall.Errno = 1062
	winErrRPCUnknownInterface syscall.Errno = 1717
	winErrRPCServerUnavail    syscall.Errno = 1722
	winErrEPTNotRegistered    syscall.Errno = 1753
	winErrInvalidPrinterName  syscall.Errno = 1801
	winErrPrinterDeleted      syscall.Errno = 1905

	maxUTF16StringLen = 32768
)

// printerInfo2W matches the Win32 PRINTER_INFO_2W ABI layout.
type printerInfo2W struct {
	pServerName         *uint16
	pPrinterName        *uint16
	pShareName          *uint16
	pPortName           *uint16
	pDriverName         *uint16
	pComment            *uint16
	pLocation           *uint16
	pDevMode            uintptr
	pSepFile            *uint16
	pPrintProcessor     *uint16
	pDatatype           *uint16
	pParameters         *uint16
	pSecurityDescriptor uintptr
	Attributes          uint32
	Priority            uint32
	DefaultPriority     uint32
	StartTime           uint32
	UntilTime           uint32
	Status              uint32
	cJobs               uint32
	AveragePPM          uint32
}

// docInfo1W matches the Win32 DOC_INFO_1W ABI layout.
type docInfo1W struct {
	pDocName    *uint16
	pOutputFile *uint16
	pDatatype   *uint16
}

type winspoolProcs struct {
	dll                *syscall.LazyDLL
	enumPrintersW      *syscall.LazyProc
	getDefaultPrinterW *syscall.LazyProc
	openPrinterW       *syscall.LazyProc
	closePrinter       *syscall.LazyProc
	startDocPrinterW   *syscall.LazyProc
	startPagePrinter   *syscall.LazyProc
	writePrinter       *syscall.LazyProc
	endPagePrinter     *syscall.LazyProc
	endDocPrinter      *syscall.LazyProc
	abortPrinter       *syscall.LazyProc
}

var (
	winspoolOnce    sync.Once
	loadedWinspool  *winspoolProcs
	winspoolLoadErr error
)

func loadWinspool() (*winspoolProcs, error) {
	winspoolOnce.Do(func() {
		sysDir, err := windowsSystemDirectory()
		if err != nil {
			winspoolLoadErr = fmt.Errorf("%w: resolve System32 directory: %v", ErrDriverUnavailable, err)
			return
		}

		dllPath := filepath.Join(sysDir, "winspool.drv")
		dll := syscall.NewLazyDLL(dllPath)
		if err := dll.Load(); err != nil {
			winspoolLoadErr = fmt.Errorf("%w: load %s: %v", ErrDriverUnavailable, dllPath, err)
			return
		}

		loadedWinspool = &winspoolProcs{
			dll:                dll,
			enumPrintersW:      dll.NewProc("EnumPrintersW"),
			getDefaultPrinterW: dll.NewProc("GetDefaultPrinterW"),
			openPrinterW:       dll.NewProc("OpenPrinterW"),
			closePrinter:       dll.NewProc("ClosePrinter"),
			startDocPrinterW:   dll.NewProc("StartDocPrinterW"),
			startPagePrinter:   dll.NewProc("StartPagePrinter"),
			writePrinter:       dll.NewProc("WritePrinter"),
			endPagePrinter:     dll.NewProc("EndPagePrinter"),
			endDocPrinter:      dll.NewProc("EndDocPrinter"),
			abortPrinter:       dll.NewProc("AbortPrinter"),
		}
	})
	return loadedWinspool, winspoolLoadErr
}

// windowsSystemDirectory queries kernel32.dll (a KnownDLL) for System32 so
// winspool.drv is loaded strictly by absolute path without DLL search hijacking.
func windowsSystemDirectory() (string, error) {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	getSystemDirW := kernel32.NewProc("GetSystemDirectoryW")

	buf := make([]uint16, 260)
	for attempt := 0; attempt < 2; attempt++ {
		r1, _, callErr := getSystemDirW.Call(
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
		)
		runtime.KeepAlive(buf)
		if r1 == 0 {
			return "", callErr
		}
		n := int(r1)
		if n < len(buf) {
			return syscall.UTF16ToString(buf[:n]), nil
		}
		buf = make([]uint16, n+1)
	}
	return "", errors.New("system directory path buffer too small")
}

// NewWindowsSpoolerAdapter constructs a WindowsSpoolerAdapter backed by winspool.drv
// and SumatraPDFStrategy with default binary discovery.
func NewWindowsSpoolerAdapter(logger *slog.Logger) *WindowsSpoolerAdapter {
	return NewWindowsSpoolerAdapterWithOptions(PlatformOptions{}, logger)
}

// NewWindowsSpoolerAdapterWithOptions constructs a WindowsSpoolerAdapter backed by
// winspool.drv and SumatraPDFStrategy configured with opts.
func NewWindowsSpoolerAdapterWithOptions(opts PlatformOptions, logger *slog.Logger) *WindowsSpoolerAdapter {
	return NewWindowsSpoolerAdapterWithDeps(
		&nativeWinSpoolBackend{},
		newWindowsSumatraPDFStrategy(opts.SumatraPath),
		logger,
	)
}

type nativeWinSpoolBackend struct{}

var _ winSpoolBackend = (*nativeWinSpoolBackend)(nil)

func (b *nativeWinSpoolBackend) EnumPrinters(ctx context.Context) ([]winPrinterRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	procs, err := loadWinspool()
	if err != nil {
		return nil, err
	}

	flags := uintptr(winPrinterEnumLocal | winPrinterEnumConnections)
	var cbNeeded uint32
	var returned uint32

	r1, _, callErr := procs.enumPrintersW.Call(
		flags,
		0,
		2,
		0,
		0,
		uintptr(unsafe.Pointer(&cbNeeded)),
		uintptr(unsafe.Pointer(&returned)),
	)
	if r1 != 0 {
		if cbNeeded == 0 {
			return []winPrinterRecord{}, nil
		}
	} else if !errors.Is(callErr, winErrInsufficientBuffer) {
		return nil, classifyWinSpoolError("EnumPrintersW", "", callErr)
	}

	if cbNeeded == 0 {
		return []winPrinterRecord{}, nil
	}

	buf := make([]byte, cbNeeded)
	r1, _, callErr = procs.enumPrintersW.Call(
		flags,
		0,
		2,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		uintptr(unsafe.Pointer(&cbNeeded)),
		uintptr(unsafe.Pointer(&returned)),
	)
	if r1 == 0 {
		runtime.KeepAlive(buf)
		return nil, classifyWinSpoolError("EnumPrintersW", "", callErr)
	}
	if returned == 0 {
		runtime.KeepAlive(buf)
		return []winPrinterRecord{}, nil
	}

	entrySize := unsafe.Sizeof(printerInfo2W{})
	if uintptr(len(buf)) < uintptr(returned)*entrySize {
		runtime.KeepAlive(buf)
		return nil, fmt.Errorf("EnumPrintersW returned truncated buffer (%d bytes for %d entries)", len(buf), returned)
	}

	entries := unsafe.Slice((*printerInfo2W)(unsafe.Pointer(&buf[0])), int(returned))
	records := make([]winPrinterRecord, 0, len(entries))
	for i := range entries {
		records = append(records, winPrinterRecord{
			Name:       utf16PtrToString(entries[i].pPrinterName),
			Attributes: entries[i].Attributes,
			Status:     entries[i].Status,
			Jobs:       entries[i].cJobs,
		})
	}
	runtime.KeepAlive(buf)
	return records, nil
}

func (b *nativeWinSpoolBackend) DefaultPrinter(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	procs, err := loadWinspool()
	if err != nil {
		return "", err
	}

	var cch uint32
	r1, _, callErr := procs.getDefaultPrinterW.Call(
		0,
		uintptr(unsafe.Pointer(&cch)),
	)
	if r1 == 0 {
		if errors.Is(callErr, winErrFileNotFound) {
			return "", nil
		}
		if !errors.Is(callErr, winErrInsufficientBuffer) {
			return "", classifyWinSpoolError("GetDefaultPrinterW", "", callErr)
		}
	}
	if cch == 0 {
		return "", nil
	}

	buf := make([]uint16, cch)
	r1, _, callErr = procs.getDefaultPrinterW.Call(
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&cch)),
	)
	if r1 == 0 {
		runtime.KeepAlive(buf)
		if errors.Is(callErr, winErrFileNotFound) {
			return "", nil
		}
		return "", classifyWinSpoolError("GetDefaultPrinterW", "", callErr)
	}
	name := syscall.UTF16ToString(buf)
	runtime.KeepAlive(buf)
	return name, nil
}

func (b *nativeWinSpoolBackend) PrinterExists(ctx context.Context, printerName string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	procs, err := loadWinspool()
	if err != nil {
		return err
	}

	h, err := openPrinter(procs, printerName)
	if err != nil {
		return err
	}
	_, _, _ = procs.closePrinter.Call(uintptr(h))
	return nil
}

func (b *nativeWinSpoolBackend) WriteRawDocument(ctx context.Context, printerName, docName string, data []byte, copies int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	procs, err := loadWinspool()
	if err != nil {
		return err
	}

	h, err := openPrinter(procs, printerName)
	if err != nil {
		return err
	}
	defer func() {
		_, _, _ = procs.closePrinter.Call(uintptr(h))
	}()

	docNamePtr, err := syscall.UTF16PtrFromString(docName)
	if err != nil {
		return fmt.Errorf("%w: invalid document name: %v", ErrInvalidInput, err)
	}
	rawTypePtr, err := syscall.UTF16PtrFromString("RAW")
	if err != nil {
		return fmt.Errorf("%w: invalid datatype: %v", ErrInvalidInput, err)
	}

	docInfo := docInfo1W{
		pDocName:  docNamePtr,
		pDatatype: rawTypePtr,
	}

	jobID, _, callErr := procs.startDocPrinterW.Call(
		uintptr(h),
		1,
		uintptr(unsafe.Pointer(&docInfo)),
	)
	runtime.KeepAlive(docNamePtr)
	runtime.KeepAlive(rawTypePtr)
	runtime.KeepAlive(&docInfo)
	if jobID == 0 {
		return classifyWinSpoolError("StartDocPrinterW", printerName, callErr)
	}

	abort := true
	defer func() {
		if abort {
			_, _, _ = procs.abortPrinter.Call(uintptr(h))
		}
	}()

	r1, _, callErr := procs.startPagePrinter.Call(uintptr(h))
	if r1 == 0 {
		return classifyWinSpoolError("StartPagePrinter", printerName, callErr)
	}

	pageOpen := true
	defer func() {
		if pageOpen {
			_, _, _ = procs.endPagePrinter.Call(uintptr(h))
		}
	}()

	for copyIdx := 0; copyIdx < copies; copyIdx++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		offset := 0
		for offset < len(data) {
			if err := ctx.Err(); err != nil {
				return err
			}
			var written uint32
			remaining := data[offset:]
			r1, _, callErr = procs.writePrinter.Call(
				uintptr(h),
				uintptr(unsafe.Pointer(&remaining[0])),
				uintptr(len(remaining)),
				uintptr(unsafe.Pointer(&written)),
			)
			runtime.KeepAlive(data)
			if r1 == 0 {
				return classifyWinSpoolError("WritePrinter", printerName, callErr)
			}
			if written == 0 {
				return fmt.Errorf("WritePrinter wrote 0 bytes to %s", printerName)
			}
			offset += int(written)
		}
	}

	pageOpen = false
	if r1, _, callErr := procs.endPagePrinter.Call(uintptr(h)); r1 == 0 {
		return classifyWinSpoolError("EndPagePrinter", printerName, callErr)
	}

	if r1, _, callErr := procs.endDocPrinter.Call(uintptr(h)); r1 == 0 {
		return classifyWinSpoolError("EndDocPrinter", printerName, callErr)
	}

	abort = false
	return nil
}

func openPrinter(procs *winspoolProcs, printerName string) (syscall.Handle, error) {
	namePtr, err := syscall.UTF16PtrFromString(printerName)
	if err != nil {
		return 0, fmt.Errorf("%w: invalid printer name: %v", ErrInvalidInput, err)
	}

	var handle syscall.Handle
	r1, _, callErr := procs.openPrinterW.Call(
		uintptr(unsafe.Pointer(namePtr)),
		uintptr(unsafe.Pointer(&handle)),
		0,
	)
	runtime.KeepAlive(namePtr)
	if r1 == 0 {
		return 0, classifyWinSpoolError("OpenPrinterW", printerName, callErr)
	}
	return handle, nil
}

func utf16PtrToString(p *uint16) string {
	if p == nil {
		return ""
	}
	var units []uint16
	base := unsafe.Pointer(p)
	for i := 0; i < maxUTF16StringLen; i++ {
		ch := *(*uint16)(unsafe.Add(base, uintptr(i)*2))
		if ch == 0 {
			break
		}
		units = append(units, ch)
	}
	return syscall.UTF16ToString(units)
}

func classifyWinSpoolError(op, printerName string, err error) error {
	switch {
	case errors.Is(err, winErrInvalidPrinterName), errors.Is(err, winErrPrinterDeleted):
		if printerName != "" {
			return fmt.Errorf("%w: %s", ErrPrinterNotFound, printerName)
		}
		return ErrPrinterNotFound
	case errors.Is(err, winErrRPCServerUnavail),
		errors.Is(err, winErrServiceNotActive),
		errors.Is(err, winErrEPTNotRegistered),
		errors.Is(err, winErrRPCUnknownInterface):
		return fmt.Errorf("%w: %s: %v", ErrDriverUnavailable, op, err)
	default:
		if printerName != "" {
			return fmt.Errorf("%s failed for %q: %w", op, printerName, err)
		}
		return fmt.Errorf("%s failed: %w", op, err)
	}
}
