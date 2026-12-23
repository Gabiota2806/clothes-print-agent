//go:build windows

package instance

import (
	"errors"
	"fmt"
	"sync"

	"golang.org/x/sys/windows"
)

type windowsGuard struct {
	once   sync.Once
	handle windows.Handle
	err    error
}

func acquire(_ string) (Guard, error) {
	return acquireNamed(WindowsMutexName)
}

func acquireNamed(name string) (Guard, error) {
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, fmt.Errorf("encode mutex name: %w", err)
	}

	handle, err := windows.CreateMutex(nil, false, namePtr)
	if err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			if handle != 0 {
				_ = windows.CloseHandle(handle)
			}
			return nil, ErrAlreadyRunning
		}
		return nil, fmt.Errorf("create single-instance mutex: %w", err)
	}

	return &windowsGuard{handle: handle}, nil
}

func (g *windowsGuard) Close() error {
	g.once.Do(func() {
		if g.handle == 0 {
			return
		}
		g.err = windows.CloseHandle(g.handle)
		g.handle = 0
	})
	return g.err
}
