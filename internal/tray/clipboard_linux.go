//go:build linux

package tray

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

const clipboardTimeout = 3 * time.Second

type clipboardCommand struct {
	name string
	args []string
}

type clipboardRunner interface {
	LookPath(file string) (string, error)
	RunWithInput(ctx context.Context, name string, args []string, stdin string) error
}

type execClipboardRunner struct{}

func (execClipboardRunner) LookPath(file string) (string, error) {
	return exec.LookPath(file)
}

func (execClipboardRunner) RunWithInput(ctx context.Context, name string, args []string, stdin string) error {
	ctx, cancel := context.WithTimeout(ctx, clipboardTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)

	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("%s failed: %w: %s", name, err, msg)
		}
		return fmt.Errorf("%s failed: %w", name, err)
	}
	return nil
}

type linuxClipboard struct {
	runner clipboardRunner
	getenv func(string) string
}

func newPlatformClipboard() Clipboard {
	return &linuxClipboard{
		runner: execClipboardRunner{},
		getenv: os.Getenv,
	}
}

func (c *linuxClipboard) WriteText(ctx context.Context, text string) error {
	candidates := c.candidates()
	var lastErr error
	foundAny := false

	for _, candidate := range candidates {
		path, err := c.runner.LookPath(candidate.name)
		if err != nil {
			continue
		}
		foundAny = true
		if err := c.runner.RunWithInput(ctx, path, candidate.args, text); err != nil {
			lastErr = err
			continue
		}
		return nil
	}

	if !foundAny {
		return ErrClipboardUnavailable
	}
	return lastErr
}

func (c *linuxClipboard) candidates() []clipboardCommand {
	wayland := ""
	if c.getenv != nil {
		wayland = strings.TrimSpace(c.getenv("WAYLAND_DISPLAY"))
	}

	if wayland != "" {
		return []clipboardCommand{
			{name: "wl-copy"},
			{name: "xclip", args: []string{"-selection", "clipboard"}},
			{name: "xsel", args: []string{"--clipboard", "--input"}},
		}
	}

	// On pure X11 sessions do not invoke wl-copy, as it fails without a Wayland compositor.
	return []clipboardCommand{
		{name: "xclip", args: []string{"-selection", "clipboard"}},
		{name: "xsel", args: []string{"--clipboard", "--input"}},
	}
}
