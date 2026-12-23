package tray

import (
	"context"
	"errors"
)

// ErrClipboardUnavailable indicates no supported clipboard backend or CLI utility is available.
var ErrClipboardUnavailable = errors.New("clipboard utility unavailable")

// Clipboard writes plain text to the operating system clipboard.
type Clipboard interface {
	WriteText(ctx context.Context, text string) error
}

// NewClipboard returns the platform-native Clipboard implementation.
func NewClipboard() Clipboard {
	return newPlatformClipboard()
}
