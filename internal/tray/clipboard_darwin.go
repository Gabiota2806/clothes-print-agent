//go:build darwin

package tray

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const clipboardTimeout = 3 * time.Second

type darwinClipboard struct{}

func newPlatformClipboard() Clipboard {
	return darwinClipboard{}
}

func (darwinClipboard) WriteText(ctx context.Context, text string) error {
	path, err := exec.LookPath("pbcopy")
	if err != nil {
		return ErrClipboardUnavailable
	}

	ctx, cancel := context.WithTimeout(ctx, clipboardTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, path)
	cmd.Stdin = strings.NewReader(text)

	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("pbcopy failed: %w: %s", err, msg)
		}
		return fmt.Errorf("pbcopy failed: %w", err)
	}
	return nil
}
