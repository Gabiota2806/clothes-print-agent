package instance

import "errors"

// WindowsMutexName must match AppMutex in packaging/windows/installer.iss.
const WindowsMutexName = "ClothesPrintAgentSingleInstanceMutex"

// ErrAlreadyRunning indicates another clothes-print-agent instance holds the lock.
var ErrAlreadyRunning = errors.New("clothes-print-agent is already running")

// Guard holds the single-instance lock until Close is called.
type Guard interface {
	Close() error
}

// Acquire attempts to acquire the single-instance lock for the agent.
// On Unix platforms it places an exclusive flock inside configDir.
// On Windows it acquires the named mutex WindowsMutexName.
func Acquire(configDir string) (Guard, error) {
	return acquire(configDir)
}
