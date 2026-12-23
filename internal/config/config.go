package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Version is injected at build time via -ldflags.
var Version = "0.1.0-dev"

// DefaultProductionOrigins is a comma-separated list of production origins
// injectable at build time via -ldflags.
var DefaultProductionOrigins = ""

const (
	DefaultListenAddr         = "127.0.0.1:19191"
	DefaultPairingCodeTTL     = 5 * time.Minute
	DefaultDeduplicationTTL   = 3 * time.Second
	DefaultMaxPairingAttempts = 5
	MaxPrintBodyBytes         = 10 << 20
	MaxSmallBodyBytes         = 64 << 10
	MaxCopies                 = 60
	DevTunnelOriginPattern    = "https://*.trycloudflare.com"
)

var loopbackV4 = netip.MustParseAddr("127.0.0.1")

// Config holds the resolved runtime configuration for the print agent.
type Config struct {
	ListenAddr         string
	AllowedOrigins     []string
	AllowDevTunnels    bool
	ConfigDir          string
	TokensFile         string
	PairingCodeTTL     time.Duration
	DeduplicationTTL   time.Duration
	MaxPairingAttempts int
	StubPrinter        string
	SumatraPath        string
	Headless           bool
}

// LoadOptions supplies explicit overrides when loading Config.
type LoadOptions struct {
	ConfigDir       string
	ListenAddr      string
	AllowedOrigins  []string
	AllowDevTunnels bool
	StubPrinter     string
	SumatraPath     string
	Headless        bool
}

type fileConfig struct {
	ListenAddr      string   `json:"listen_addr"`
	AllowedOrigins  []string `json:"allowed_origins"`
	AllowDevTunnels bool     `json:"allow_dev_tunnels"`
	SumatraPath     string   `json:"sumatra_path"`
	Headless        bool     `json:"headless"`
}

// ValidateListenAddr ensures addr binds strictly to IPv4 loopback 127.0.0.1
// on a valid TCP port (1..65535).
func ValidateListenAddr(addr string) error {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid listen address %q: %w", addr, err)
	}

	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("invalid port %q in listen address %q: must be 1..65535", portStr, addr)
	}

	ip, err := netip.ParseAddr(host)
	if err != nil || ip != loopbackV4 {
		return fmt.Errorf("listen address %q must bind strictly to 127.0.0.1", addr)
	}

	return nil
}

// DefaultAllowedOrigins returns the built-in localhost origins plus any
// comma-separated origins configured via DefaultProductionOrigins.
func DefaultAllowedOrigins() []string {
	base := []string{
		"http://localhost",
		"http://localhost:80",
		"http://localhost:8000",
		"http://127.0.0.1",
		"http://127.0.0.1:80",
		"http://127.0.0.1:8000",
	}

	extra := splitOrigins(DefaultProductionOrigins)
	return normalizeAndDedupe(append(base, extra...))
}

// Load resolves agent configuration from defaults, optional config.json,
// environment variables, and explicit LoadOptions.
func Load(opts LoadOptions) (Config, error) {
	configDir := strings.TrimSpace(opts.ConfigDir)
	if configDir == "" {
		baseDir, err := os.UserConfigDir()
		if err != nil {
			return Config{}, fmt.Errorf("resolve user config dir: %w", err)
		}
		configDir = filepath.Join(baseDir, "clothes-print-agent")
	}

	fc, err := readConfigFile(filepath.Join(configDir, "config.json"))
	if err != nil {
		return Config{}, err
	}

	listenAddr := DefaultListenAddr
	if v := strings.TrimSpace(fc.ListenAddr); v != "" {
		listenAddr = v
	}
	if v := strings.TrimSpace(opts.ListenAddr); v != "" {
		listenAddr = v
	}
	if err := ValidateListenAddr(listenAddr); err != nil {
		return Config{}, err
	}

	envAllowDevTunnels := strings.EqualFold(strings.TrimSpace(os.Getenv("AGENT_ALLOW_DEV_TUNNELS")), "true")
	allowDevTunnels := fc.AllowDevTunnels || opts.AllowDevTunnels || envAllowDevTunnels

	envHeadless := strings.EqualFold(strings.TrimSpace(os.Getenv("AGENT_HEADLESS")), "true")
	headless := fc.Headless || opts.Headless || envHeadless

	var rawOrigins []string
	rawOrigins = append(rawOrigins, DefaultAllowedOrigins()...)
	rawOrigins = append(rawOrigins, fc.AllowedOrigins...)
	rawOrigins = append(rawOrigins, splitOrigins(os.Getenv("AGENT_ALLOWED_ORIGINS"))...)
	rawOrigins = append(rawOrigins, opts.AllowedOrigins...)
	if allowDevTunnels {
		rawOrigins = append(rawOrigins, DevTunnelOriginPattern)
	}

	sumatraPath := strings.TrimSpace(fc.SumatraPath)
	if v := strings.TrimSpace(os.Getenv("AGENT_SUMATRA_PATH")); v != "" {
		sumatraPath = v
	}
	if v := strings.TrimSpace(opts.SumatraPath); v != "" {
		sumatraPath = v
	}

	return Config{
		ListenAddr:         listenAddr,
		AllowedOrigins:     normalizeAndDedupe(rawOrigins),
		AllowDevTunnels:    allowDevTunnels,
		ConfigDir:          configDir,
		TokensFile:         filepath.Join(configDir, "tokens.json"),
		PairingCodeTTL:     DefaultPairingCodeTTL,
		DeduplicationTTL:   DefaultDeduplicationTTL,
		MaxPairingAttempts: DefaultMaxPairingAttempts,
		StubPrinter:        strings.TrimSpace(opts.StubPrinter),
		SumatraPath:        sumatraPath,
		Headless:           headless,
	}, nil
}

func readConfigFile(path string) (fileConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fileConfig{}, nil
		}
		return fileConfig{}, fmt.Errorf("read config file %q: %w", path, err)
	}

	var fc fileConfig
	if err := json.Unmarshal(data, &fc); err != nil {
		return fileConfig{}, fmt.Errorf("parse config file %q: %w", path, err)
	}
	return fc, nil
}

func splitOrigins(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	return strings.Split(raw, ",")
}

func normalizeAndDedupe(origins []string) []string {
	seen := make(map[string]struct{}, len(origins))
	out := make([]string, 0, len(origins))
	for _, raw := range origins {
		normalized := strings.TrimRight(strings.TrimSpace(raw), "/")
		if normalized == "" {
			continue
		}
		if _, exists := seen[normalized]; exists {
			continue
		}
		seen[normalized] = struct{}{}
		out = append(out, normalized)
	}
	return out
}
