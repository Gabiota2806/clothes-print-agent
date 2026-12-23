package security

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	defaultCodeTTL     = 5 * time.Minute
	defaultMaxAttempts = 5
	defaultTokenLabel  = "Browser"
	maxLabelRunes      = 100
	tokenByteLen       = 32
	tokenIDByteLen     = 8
	pairingCodeLimit   = 1_000_000
)

var (
	// ErrInvalidCode indicates the provided pairing code did not match the active code.
	ErrInvalidCode = errors.New("invalid pairing code")
	// ErrExpiredCode indicates the active pairing code has expired.
	ErrExpiredCode = errors.New("pairing code expired")
	// ErrTooManyAttempts indicates the maximum number of failed pairing attempts was reached and the code was rotated.
	ErrTooManyAttempts = errors.New("too many failed pairing attempts")
	// ErrInvalidToken indicates the provided bearer token is invalid or unrecognized.
	ErrInvalidToken = errors.New("invalid token")
)

// TokenRecord stores the hashed representation and metadata of a paired client token.
type TokenRecord struct {
	ID        string    `json:"id"`
	Label     string    `json:"label"`
	Origin    string    `json:"origin"`
	HashHex   string    `json:"hash_hex"`
	CreatedAt time.Time `json:"created_at"`
}

// PairingManagerOptions configures a PairingManager.
type PairingManagerOptions struct {
	TokensFile  string
	CodeTTL     time.Duration
	MaxAttempts int
	Clock       func() time.Time
}

// PairingManager manages single-use 6-digit pairing codes and persisted SHA-256 token hashes.
type PairingManager struct {
	mu             sync.RWMutex
	tokensFile     string
	codeTTL        time.Duration
	maxAttempts    int
	clock          func() time.Time
	code           string
	codeExpiresAt  time.Time
	failedAttempts int
	tokens         []TokenRecord
	onChange       func()
}

// NewPairingManager creates a PairingManager, loading any existing tokens file and generating an initial pairing code.
func NewPairingManager(opts PairingManagerOptions) (*PairingManager, error) {
	tokensFile := strings.TrimSpace(opts.TokensFile)
	if tokensFile == "" {
		return nil, errors.New("tokens file path is required")
	}

	codeTTL := opts.CodeTTL
	if codeTTL <= 0 {
		codeTTL = defaultCodeTTL
	}

	maxAttempts := opts.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = defaultMaxAttempts
	}

	clock := opts.Clock
	if clock == nil {
		clock = time.Now
	}

	tokens, err := loadTokensFile(tokensFile)
	if err != nil {
		return nil, err
	}

	m := &PairingManager{
		tokensFile:  tokensFile,
		codeTTL:     codeTTL,
		maxAttempts: maxAttempts,
		clock:       clock,
		tokens:      tokens,
	}

	if err := m.rotateCodeLocked(m.clock()); err != nil {
		return nil, fmt.Errorf("generate initial pairing code: %w", err)
	}

	return m, nil
}

// ActiveCode returns the currently active pairing code and its expiration timestamp.
func (m *PairingManager) ActiveCode() (code string, expiresAt time.Time) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.code, m.codeExpiresAt
}

// SetOnChange registers a callback invoked after pairing state changes
// (code regeneration, successful pairing, or rotation after max failed attempts).
// The callback is always invoked outside the manager's mutex lock.
func (m *PairingManager) SetOnChange(fn func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onChange = fn
}

func notifyChange(fn func()) {
	if fn != nil {
		fn()
	}
}

// RegenerateCode generates a fresh 6-digit pairing code, refreshes its TTL, and resets failed attempts.
func (m *PairingManager) RegenerateCode() (code string, expiresAt time.Time, err error) {
	m.mu.Lock()
	if err := m.rotateCodeLocked(m.clock()); err != nil {
		m.mu.Unlock()
		return "", time.Time{}, err
	}
	code = m.code
	expiresAt = m.codeExpiresAt
	cb := m.onChange
	m.mu.Unlock()

	notifyChange(cb)
	return code, expiresAt, nil
}

// Pair validates the pairing code and, on success, mints, persists, and returns a new 256-bit hex token.
func (m *PairingManager) Pair(code, label, origin string) (rawToken string, err error) {
	m.mu.Lock()

	now := m.clock()
	if now.After(m.codeExpiresAt) {
		m.mu.Unlock()
		return "", ErrExpiredCode
	}

	if subtle.ConstantTimeCompare([]byte(code), []byte(m.code)) != 1 {
		m.failedAttempts++
		if m.failedAttempts >= m.maxAttempts {
			if rotErr := m.rotateCodeLocked(now); rotErr != nil {
				m.code = ""
				m.failedAttempts = 0
				cb := m.onChange
				m.mu.Unlock()
				notifyChange(cb)
				return "", fmt.Errorf("rotate pairing code after max attempts: %w", rotErr)
			}
			cb := m.onChange
			m.mu.Unlock()
			notifyChange(cb)
			return "", ErrTooManyAttempts
		}
		m.mu.Unlock()
		return "", ErrInvalidCode
	}

	rawToken, err = generateRandomHex(tokenByteLen)
	if err != nil {
		m.mu.Unlock()
		return "", fmt.Errorf("generate token: %w", err)
	}

	id, err := generateRandomHex(tokenIDByteLen)
	if err != nil {
		m.mu.Unlock()
		return "", fmt.Errorf("generate token id: %w", err)
	}

	sum := sha256.Sum256([]byte(rawToken))
	hashHex := hex.EncodeToString(sum[:])

	rec := TokenRecord{
		ID:        id,
		Label:     normalizeLabel(label),
		Origin:    strings.TrimSpace(origin),
		HashHex:   hashHex,
		CreatedAt: now.UTC(),
	}

	prevLen := len(m.tokens)
	m.tokens = append(m.tokens, rec)

	if err := m.persistTokensLocked(); err != nil {
		m.tokens[prevLen] = TokenRecord{}
		m.tokens = m.tokens[:prevLen]
		m.mu.Unlock()
		return "", fmt.Errorf("persist tokens: %w", err)
	}

	if err := m.rotateCodeLocked(now); err != nil {
		m.code = ""
		m.failedAttempts = 0
		cb := m.onChange
		m.mu.Unlock()
		notifyChange(cb)
		return rawToken, fmt.Errorf("rotate pairing code after pairing: %w", err)
	}

	cb := m.onChange
	m.mu.Unlock()
	notifyChange(cb)
	return rawToken, nil
}

// ValidateToken verifies rawToken against all persisted SHA-256 token hashes in constant time.
func (m *PairingManager) ValidateToken(rawToken string) bool {
	if rawToken == "" {
		return false
	}

	sum := sha256.Sum256([]byte(rawToken))
	candidate := []byte(hex.EncodeToString(sum[:]))

	m.mu.RLock()
	defer m.mu.RUnlock()

	var matched int
	for i := range m.tokens {
		matched |= subtle.ConstantTimeCompare(candidate, []byte(m.tokens[i].HashHex))
	}
	return matched == 1
}

// PairedCount returns the number of persisted client tokens.
func (m *PairingManager) PairedCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.tokens)
}

func (m *PairingManager) rotateCodeLocked(now time.Time) error {
	newCode, err := generatePairingCode(m.code)
	if err != nil {
		return err
	}
	m.code = newCode
	m.codeExpiresAt = now.Add(m.codeTTL)
	m.failedAttempts = 0
	return nil
}

func (m *PairingManager) persistTokensLocked() error {
	dir := filepath.Dir(m.tokensFile)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	payload, err := json.MarshalIndent(m.tokens, "", "  ")
	if err != nil {
		return err
	}
	payload = append(payload, '\n')

	tmp, err := os.CreateTemp(dir, ".tokens-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}

	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		return err
	}

	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}

	if err := tmp.Close(); err != nil {
		return err
	}

	if err := os.Rename(tmpPath, m.tokensFile); err != nil {
		return err
	}

	cleanup = false
	return nil
}

func loadTokensFile(path string) ([]TokenRecord, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []TokenRecord{}, nil
		}
		return nil, fmt.Errorf("read tokens file: %w", err)
	}

	if len(strings.TrimSpace(string(data))) == 0 {
		return []TokenRecord{}, nil
	}

	var tokens []TokenRecord
	if err := json.Unmarshal(data, &tokens); err != nil {
		return nil, fmt.Errorf("parse tokens file: %w", err)
	}
	if tokens == nil {
		tokens = []TokenRecord{}
	}
	return tokens, nil
}

func generatePairingCode(exclude string) (string, error) {
	maxVal := big.NewInt(pairingCodeLimit)
	for {
		n, err := rand.Int(rand.Reader, maxVal)
		if err != nil {
			return "", err
		}
		code := fmt.Sprintf("%06d", n.Int64())
		if code != exclude {
			return code, nil
		}
	}
}

func generateRandomHex(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func normalizeLabel(label string) string {
	trimmed := strings.TrimSpace(label)
	if trimmed == "" {
		return defaultTokenLabel
	}
	runes := []rune(trimmed)
	if len(runes) > maxLabelRunes {
		return string(runes[:maxLabelRunes])
	}
	return trimmed
}
