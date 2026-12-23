package security

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func TestPairingSuccessAndValidate(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	tokensFile := filepath.Join(t.TempDir(), "tokens.json")

	mgr, err := NewPairingManager(PairingManagerOptions{
		TokensFile: tokensFile,
		Clock:      clock.Now,
	})
	if err != nil {
		t.Fatalf("NewPairingManager: %v", err)
	}

	if got := mgr.PairedCount(); got != 0 {
		t.Fatalf("expected initial PairedCount=0, got %d", got)
	}

	code, expiresAt := mgr.ActiveCode()
	if len(code) != 6 {
		t.Fatalf("expected 6-digit code, got %q", code)
	}
	if !expiresAt.Equal(clock.Now().Add(5 * time.Minute)) {
		t.Fatalf("unexpected expiry %v", expiresAt)
	}

	token, err := mgr.Pair(code, "POS Caja 1", "http://localhost:8000")
	if err != nil {
		t.Fatalf("Pair failed: %v", err)
	}
	if len(token) != 64 {
		t.Fatalf("expected 64-char hex token, got len=%d (%q)", len(token), token)
	}
	if _, err := hex.DecodeString(token); err != nil {
		t.Fatalf("expected valid hex token, got decode error: %v", err)
	}

	if got := mgr.PairedCount(); got != 1 {
		t.Fatalf("expected PairedCount=1, got %d", got)
	}
	if !mgr.ValidateToken(token) {
		t.Fatalf("expected newly paired token to validate")
	}
	if mgr.ValidateToken("") {
		t.Fatalf("expected empty token to be rejected")
	}
	if mgr.ValidateToken(strings.Repeat("0", 64)) {
		t.Fatalf("expected invalid token to be rejected")
	}
}

func TestPairingSingleUseCode(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	tokensFile := filepath.Join(t.TempDir(), "tokens.json")

	mgr, err := NewPairingManager(PairingManagerOptions{
		TokensFile: tokensFile,
		Clock:      clock.Now,
	})
	if err != nil {
		t.Fatalf("NewPairingManager: %v", err)
	}

	initialCode, _ := mgr.ActiveCode()
	if _, err := mgr.Pair(initialCode, "", "http://localhost"); err != nil {
		t.Fatalf("first Pair failed: %v", err)
	}

	newCode, _ := mgr.ActiveCode()
	if newCode == initialCode {
		t.Fatalf("expected active code to rotate after successful pair, stayed %q", newCode)
	}

	if _, err := mgr.Pair(initialCode, "Replay", "http://localhost"); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("expected ErrInvalidCode on code reuse, got %v", err)
	}
	if got := mgr.PairedCount(); got != 1 {
		t.Fatalf("expected PairedCount=1 after rejected replay, got %d", got)
	}
}

func TestPairingExpiredCode(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	tokensFile := filepath.Join(t.TempDir(), "tokens.json")

	mgr, err := NewPairingManager(PairingManagerOptions{
		TokensFile: tokensFile,
		Clock:      clock.Now,
	})
	if err != nil {
		t.Fatalf("NewPairingManager: %v", err)
	}

	code, _ := mgr.ActiveCode()
	clock.Advance(5*time.Minute + time.Second)

	if _, err := mgr.Pair(code, "Late", "http://localhost"); !errors.Is(err, ErrExpiredCode) {
		t.Fatalf("expected ErrExpiredCode, got %v", err)
	}
	if got := mgr.PairedCount(); got != 0 {
		t.Fatalf("expected PairedCount=0 after expired attempt, got %d", got)
	}
}

func TestPairingAntiBruteForce(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	tokensFile := filepath.Join(t.TempDir(), "tokens.json")

	mgr, err := NewPairingManager(PairingManagerOptions{
		TokensFile: tokensFile,
		Clock:      clock.Now,
	})
	if err != nil {
		t.Fatalf("NewPairingManager: %v", err)
	}

	validCode, _ := mgr.ActiveCode()
	wrongCode := "000000"
	if wrongCode == validCode {
		wrongCode = "999999"
	}

	for i := 1; i <= 4; i++ {
		if _, err := mgr.Pair(wrongCode, "Attacker", "http://localhost"); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("attempt %d: expected ErrInvalidCode, got %v", i, err)
		}
	}

	if _, err := mgr.Pair(wrongCode, "Attacker", "http://localhost"); !errors.Is(err, ErrTooManyAttempts) {
		t.Fatalf("attempt 5: expected ErrTooManyAttempts, got %v", err)
	}

	rotatedCode, _ := mgr.ActiveCode()
	if rotatedCode == validCode {
		t.Fatalf("expected code rotation after max failed attempts, stayed %q", rotatedCode)
	}

	if _, err := mgr.Pair(validCode, "Legit", "http://localhost"); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("expected old valid code to fail after rotation, got %v", err)
	}
}

func TestPairingPersistenceAndSecurity(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	tokensFile := filepath.Join(t.TempDir(), "nested", "tokens.json")

	mgr, err := NewPairingManager(PairingManagerOptions{
		TokensFile: tokensFile,
		Clock:      clock.Now,
	})
	if err != nil {
		t.Fatalf("NewPairingManager: %v", err)
	}

	code, _ := mgr.ActiveCode()
	rawToken, err := mgr.Pair(code, "Chrome Desktop", "http://localhost:8000")
	if err != nil {
		t.Fatalf("Pair failed: %v", err)
	}

	info, err := os.Stat(tokensFile)
	if err != nil {
		t.Fatalf("stat tokens.json: %v", err)
	}
	if runtime.GOOS != "windows" {
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Fatalf("expected tokens.json mode 0600, got %04o", mode)
		}
	}

	contentBytes, err := os.ReadFile(tokensFile)
	if err != nil {
		t.Fatalf("read tokens.json: %v", err)
	}
	content := string(contentBytes)

	if strings.Contains(content, rawToken) {
		t.Fatalf("tokens.json must not contain plaintext raw token")
	}

	sum := sha256.Sum256([]byte(rawToken))
	expectedHash := hex.EncodeToString(sum[:])
	if !strings.Contains(content, expectedHash) {
		t.Fatalf("tokens.json must contain SHA-256 hash %s", expectedHash)
	}

	reloaded, err := NewPairingManager(PairingManagerOptions{
		TokensFile: tokensFile,
		Clock:      clock.Now,
	})
	if err != nil {
		t.Fatalf("reload NewPairingManager: %v", err)
	}
	if got := reloaded.PairedCount(); got != 1 {
		t.Fatalf("expected reloaded PairedCount=1, got %d", got)
	}
	if !reloaded.ValidateToken(rawToken) {
		t.Fatalf("expected reloaded manager to validate previously issued token")
	}
}

func TestPairingConcurrentValidateAndPair(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	tokensFile := filepath.Join(t.TempDir(), "tokens.json")

	mgr, err := NewPairingManager(PairingManagerOptions{
		TokensFile: tokensFile,
		Clock:      clock.Now,
	})
	if err != nil {
		t.Fatalf("NewPairingManager: %v", err)
	}

	seedCode, _ := mgr.ActiveCode()
	seedToken, err := mgr.Pair(seedCode, "Seed", "http://localhost")
	if err != nil {
		t.Fatalf("seed Pair failed: %v", err)
	}

	var wg sync.WaitGroup
	const workers = 16

	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				if !mgr.ValidateToken(seedToken) {
					t.Errorf("seed token unexpectedly failed validation")
				}
				_ = mgr.ValidateToken("deadbeef")
				_ = mgr.PairedCount()
			}
		}()
	}

	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				code, _ := mgr.ActiveCode()
				if tok, err := mgr.Pair(code, "Concurrent", "http://localhost"); err == nil {
					if !mgr.ValidateToken(tok) {
						t.Errorf("newly paired token unexpectedly failed validation")
					}
				}
			}
		}()
	}

	wg.Wait()
}

func TestPairingOnChangeCallbacks(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC))
	tokensFile := filepath.Join(t.TempDir(), "tokens.json")

	mgr, err := NewPairingManager(PairingManagerOptions{
		TokensFile: tokensFile,
		Clock:      clock.Now,
	})
	if err != nil {
		t.Fatalf("NewPairingManager: %v", err)
	}

	var (
		mu         sync.Mutex
		calls      int
		lastCode   string
		lastPaired int
	)
	mgr.SetOnChange(func() {
		// Calling read methods inside the callback verifies the mutex is unlocked before notifying.
		code, _ := mgr.ActiveCode()
		paired := mgr.PairedCount()
		mu.Lock()
		calls++
		lastCode = code
		lastPaired = paired
		mu.Unlock()
	})

	regenCode, _, err := mgr.RegenerateCode()
	if err != nil {
		t.Fatalf("RegenerateCode failed: %v", err)
	}
	mu.Lock()
	if calls != 1 || lastCode != regenCode || lastPaired != 0 {
		t.Fatalf("after RegenerateCode: calls=%d code=%q (want %q) paired=%d", calls, lastCode, regenCode, lastPaired)
	}
	mu.Unlock()

	if _, err := mgr.Pair(regenCode, "POS 1", "http://localhost:8000"); err != nil {
		t.Fatalf("Pair failed: %v", err)
	}
	mu.Lock()
	if calls != 2 || lastPaired != 1 || lastCode == regenCode {
		t.Fatalf("after Pair: calls=%d paired=%d lastCode=%q regenCode=%q", calls, lastPaired, lastCode, regenCode)
	}
	activeAfterPair := lastCode
	mu.Unlock()

	wrongCode := "000000"
	if wrongCode == activeAfterPair {
		wrongCode = "999999"
	}
	for i := 1; i <= 4; i++ {
		if _, err := mgr.Pair(wrongCode, "Attacker", "http://localhost"); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("attempt %d: expected ErrInvalidCode, got %v", i, err)
		}
	}
	mu.Lock()
	if calls != 2 {
		t.Fatalf("expected no callback before max attempts, got calls=%d", calls)
	}
	mu.Unlock()

	if _, err := mgr.Pair(wrongCode, "Attacker", "http://localhost"); !errors.Is(err, ErrTooManyAttempts) {
		t.Fatalf("attempt 5: expected ErrTooManyAttempts, got %v", err)
	}
	mu.Lock()
	if calls != 3 || lastCode == activeAfterPair || lastPaired != 1 {
		t.Fatalf("after ErrTooManyAttempts: calls=%d lastCode=%q activeAfterPair=%q paired=%d", calls, lastCode, activeAfterPair, lastPaired)
	}
	mu.Unlock()
}
