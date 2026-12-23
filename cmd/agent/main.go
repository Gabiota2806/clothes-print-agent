package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/Gabiota2806/clothes-print-agent/internal/config"
	"github.com/Gabiota2806/clothes-print-agent/internal/driver"
	"github.com/Gabiota2806/clothes-print-agent/internal/jobs"
	"github.com/Gabiota2806/clothes-print-agent/internal/security"
	"github.com/Gabiota2806/clothes-print-agent/internal/server"
)

func main() {
	var (
		configDir       string
		allowedOrigins  string
		allowDevTunnels bool
		stubPrinter     string
		sumatraPath     string
		showVersion     bool
	)

	flag.StringVar(&configDir, "config-dir", "", "Directory containing config.json and tokens.json")
	flag.StringVar(&allowedOrigins, "allowed-origins", "", "Comma-separated list of additional allowed CORS origins")
	flag.BoolVar(&allowDevTunnels, "allow-dev-tunnels", false, "Allow https://*.trycloudflare.com origins for dev tunnels")
	flag.StringVar(&stubPrinter, "stub-printer", "", "Expose a virtual stub printer with the given name")
	flag.StringVar(&sumatraPath, "sumatra-path", "", "Optional explicit path to SumatraPDF.exe on Windows")
	flag.BoolVar(&showVersion, "version", false, "Print version and exit")
	flag.Parse()

	if showVersion {
		fmt.Println(config.Version)
		return
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	cfg, err := config.Load(config.LoadOptions{
		ConfigDir:       configDir,
		AllowedOrigins:  parseCSV(allowedOrigins),
		AllowDevTunnels: allowDevTunnels,
		StubPrinter:     stubPrinter,
		SumatraPath:     sumatraPath,
	})
	if err != nil {
		logger.Error("failed to load configuration", "error", err)
		os.Exit(1)
	}

	pairing, err := security.NewPairingManager(security.PairingManagerOptions{
		TokensFile:  cfg.TokensFile,
		CodeTTL:     cfg.PairingCodeTTL,
		MaxAttempts: cfg.MaxPairingAttempts,
	})
	if err != nil {
		logger.Error("failed to initialize pairing manager", "error", err)
		os.Exit(1)
	}

	dedup := jobs.NewDeduplicator(cfg.DeduplicationTTL, nil)
	originMatcher := security.NewOriginMatcher(cfg.AllowedOrigins)
	drv := driver.NewDefaultDriverWithOptions(cfg.StubPrinter, driver.PlatformOptions{
		SumatraPath: cfg.SumatraPath,
	}, logger)
	driverMode := "native"
	if cfg.StubPrinter != "" {
		driverMode = "stub"
	}

	handler := server.NewHandler(server.Dependencies{
		Driver:        drv,
		Pairing:       pairing,
		Deduplicator:  dedup,
		OriginMatcher: originMatcher,
		Version:       config.Version,
		Logger:        logger,
	})

	ln, err := net.Listen("tcp4", cfg.ListenAddr)
	if err != nil {
		logger.Error("failed to bind TCP listener", "listen_addr", cfg.ListenAddr, "error", err)
		os.Exit(1)
	}

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	code, expiresAt := pairing.ActiveCode()
	logger.Info("clothes-print-agent started",
		"listen_addr", cfg.ListenAddr,
		"version", config.Version,
		"os", drv.DetectOS(),
		"arch", runtime.GOARCH,
		"driver_mode", driverMode,
		"pairing_code", code,
		"pairing_code_expires_at", expiresAt.Format(time.RFC3339),
		"paired_count", pairing.PairedCount(),
		"allow_dev_tunnels", cfg.AllowDevTunnels,
		"stub_printer", cfg.StubPrinter,
	)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		if serveErr := srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
		}
		close(errCh)
	}()

	select {
	case serveErr := <-errCh:
		if serveErr != nil {
			logger.Error("HTTP server error", "error", serveErr)
			os.Exit(1)
		}
	case <-ctx.Done():
		logger.Info("shutting down gracefully")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Error("graceful shutdown failed", "error", err)
			os.Exit(1)
		}
	}
}

func parseCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}
