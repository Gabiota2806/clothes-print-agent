//go:build linux || darwin

package instance

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

type unixGuard struct {
	once sync.Once
	file *os.File
	err  error
}

func acquire(configDir string) (Guard, error) {
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return nil, fmt.Errorf("create config dir for lock: %w", err)
	}

	lockPath := filepath.Join(configDir, "agent.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, ErrAlreadyRunning
		}
		return nil, fmt.Errorf("acquire file lock: %w", err)
	}

	return &unixGuard{file: f}, nil
}

func (g *unixGuard) Close() error {
	g.once.Do(func() {
		if g.file == nil {
			return
		}
		unlockErr := syscall.Flock(int(g.file.Fd()), syscall.LOCK_UN)
		closeErr := g.file.Close()
		g.file = nil
		g.err = errors.Join(unlockErr, closeErr)
	})
	return g.err
}
