//go:build windows

package tray

import (
	"context"
	"fmt"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	cfUnicodeText  = 13
	gmemMoveable   = 0x0002
	openRetries    = 5
	openRetryDelay = 20 * time.Millisecond
)

var (
	clipboardUser32   = windows.NewLazySystemDLL("user32.dll")
	clipboardKernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procOpenClipboard    = clipboardUser32.NewProc("OpenClipboard")
	procCloseClipboard   = clipboardUser32.NewProc("CloseClipboard")
	procEmptyClipboard   = clipboardUser32.NewProc("EmptyClipboard")
	procSetClipboardData = clipboardUser32.NewProc("SetClipboardData")

	procGlobalAlloc   = clipboardKernel32.NewProc("GlobalAlloc")
	procGlobalLock    = clipboardKernel32.NewProc("GlobalLock")
	procGlobalUnlock  = clipboardKernel32.NewProc("GlobalUnlock")
	procGlobalFree    = clipboardKernel32.NewProc("GlobalFree")
	procRtlMoveMemory = clipboardKernel32.NewProc("RtlMoveMemory")
)

type windowsClipboard struct{}

func newPlatformClipboard() Clipboard {
	return windowsClipboard{}
}

func (windowsClipboard) WriteText(_ context.Context, text string) error {
	utf16, err := windows.UTF16FromString(text)
	if err != nil {
		return fmt.Errorf("encode clipboard text: %w", err)
	}

	var opened uintptr
	var openErr error
	for attempt := 0; attempt < openRetries; attempt++ {
		opened, _, openErr = procOpenClipboard.Call(0)
		if opened != 0 {
			break
		}
		time.Sleep(openRetryDelay)
	}
	if opened == 0 {
		return fmt.Errorf("open clipboard: %w", openErr)
	}
	defer procCloseClipboard.Call()

	if r, _, err := procEmptyClipboard.Call(); r == 0 {
		return fmt.Errorf("empty clipboard: %w", err)
	}

	byteLen := uintptr(len(utf16) * 2)
	hMem, _, err := procGlobalAlloc.Call(gmemMoveable, byteLen)
	if hMem == 0 {
		return fmt.Errorf("allocate clipboard memory: %w", err)
	}

	ptr, _, err := procGlobalLock.Call(hMem)
	if ptr == 0 {
		procGlobalFree.Call(hMem)
		return fmt.Errorf("lock clipboard memory: %w", err)
	}

	procRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&utf16[0])), byteLen)
	runtime.KeepAlive(utf16)
	procGlobalUnlock.Call(hMem)

	if r, _, err := procSetClipboardData.Call(cfUnicodeText, hMem); r == 0 {
		procGlobalFree.Call(hMem)
		return fmt.Errorf("set clipboard data: %w", err)
	}

	// Ownership of hMem transfers to the OS once SetClipboardData succeeds.
	return nil
}
