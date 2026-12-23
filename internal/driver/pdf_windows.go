//go:build windows

package driver

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

const defaultWindowsPDFTimeout = 15 * time.Second

type windowsSumatraRunner struct {
	defaultTimeout time.Duration
}

func (r windowsSumatraRunner) Run(ctx context.Context, binaryPath string, args []string) (sumatraResult, error) {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline && r.defaultTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.defaultTimeout)
		defer cancel()
	}

	cmd := exec.CommandContext(ctx, binaryPath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	exitCode := 0
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		exitCode = exitErr.ExitCode()
	}

	return sumatraResult{
		Stdout:   stdout.Bytes(),
		Stderr:   stderr.Bytes(),
		ExitCode: exitCode,
	}, err
}

func newWindowsSumatraPDFStrategy(configuredPath string) *SumatraPDFStrategy {
	return &SumatraPDFStrategy{
		runner: windowsSumatraRunner{defaultTimeout: defaultWindowsPDFTimeout},
		resolveBinary: func() (string, error) {
			exePath, _ := os.Executable()
			candidates := windowsSumatraCandidates(exePath, os.Getenv)
			return resolveSumatraBinary(configuredPath, candidates, exec.LookPath, os.Stat)
		},
	}
}
