//go:build !linux && !windows && !darwin

package tray

import "context"

type noopClipboard struct{}

func newPlatformClipboard() Clipboard {
	return noopClipboard{}
}

func (noopClipboard) WriteText(_ context.Context, _ string) error {
	return ErrClipboardUnavailable
}
