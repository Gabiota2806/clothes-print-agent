package instance

import (
	"errors"
	"testing"
)

func TestAcquireExclusiveAndRelease(t *testing.T) {
	dir := t.TempDir()

	g1, err := Acquire(dir)
	if err != nil {
		t.Fatalf("first Acquire failed: %v", err)
	}

	if g2, err := Acquire(dir); !errors.Is(err, ErrAlreadyRunning) {
		if g2 != nil {
			_ = g2.Close()
		}
		t.Fatalf("expected ErrAlreadyRunning on second Acquire, got %v", err)
	}

	if err := g1.Close(); err != nil {
		t.Fatalf("first Close failed: %v", err)
	}
	// Closing twice must be idempotent.
	if err := g1.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}

	g3, err := Acquire(dir)
	if err != nil {
		t.Fatalf("Acquire after Close failed: %v", err)
	}
	if err := g3.Close(); err != nil {
		t.Fatalf("third Close failed: %v", err)
	}
}
