package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestValidateListenAddr(t *testing.T) {
	tests := []struct {
		name    string
		addr    string
		wantErr bool
	}{
		{name: "accepts loopback default", addr: "127.0.0.1:19191", wantErr: false},
		{name: "accepts loopback custom port", addr: "127.0.0.1:8080", wantErr: false},
		{name: "rejects wildcard ipv4", addr: "0.0.0.0:19191", wantErr: true},
		{name: "rejects empty host", addr: ":19191", wantErr: true},
		{name: "rejects wildcard ipv6", addr: "[::]:19191", wantErr: true},
		{name: "rejects lan ip", addr: "192.168.1.5:19191", wantErr: true},
		{name: "rejects ipv6 loopback", addr: "[::1]:19191", wantErr: true},
		{name: "rejects hostname", addr: "localhost:19191", wantErr: true},
		{name: "rejects port zero", addr: "127.0.0.1:0", wantErr: true},
		{name: "rejects port above range", addr: "127.0.0.1:70000", wantErr: true},
		{name: "rejects missing port", addr: "127.0.0.1", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateListenAddr(tc.addr)
			if tc.wantErr && err == nil {
				t.Fatalf("ValidateListenAddr(%q) expected error, got nil", tc.addr)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("ValidateListenAddr(%q) unexpected error: %v", tc.addr, err)
			}
		})
	}
}

func TestLoadReadsConfigFileAndNormalizesOrigins(t *testing.T) {
	t.Setenv("AGENT_ALLOWED_ORIGINS", "")
	t.Setenv("AGENT_ALLOW_DEV_TUNNELS", "")

	dir := t.TempDir()
	cfgJSON := `{
		"listen_addr": "127.0.0.1:19200",
		"allowed_origins": ["https://app.example.com/", " http://localhost:8000/ ", "https://app.example.com"],
		"allow_dev_tunnels": false
	}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(cfgJSON), 0o600); err != nil {
		t.Fatalf("write config.json: %v", err)
	}

	cfg, err := Load(LoadOptions{ConfigDir: dir})
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}

	if cfg.ListenAddr != "127.0.0.1:19200" {
		t.Fatalf("ListenAddr = %q, want %q", cfg.ListenAddr, "127.0.0.1:19200")
	}
	if cfg.ConfigDir != dir {
		t.Fatalf("ConfigDir = %q, want %q", cfg.ConfigDir, dir)
	}
	if cfg.TokensFile != filepath.Join(dir, "tokens.json") {
		t.Fatalf("TokensFile = %q, want %q", cfg.TokensFile, filepath.Join(dir, "tokens.json"))
	}
	if cfg.AllowDevTunnels {
		t.Fatalf("AllowDevTunnels = true, want false")
	}
	if slices.Contains(cfg.AllowedOrigins, DevTunnelOriginPattern) {
		t.Fatalf("AllowedOrigins should not contain %q when AllowDevTunnels is false", DevTunnelOriginPattern)
	}

	count := 0
	for _, o := range cfg.AllowedOrigins {
		if o == "https://app.example.com" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected https://app.example.com exactly once, got %d in %v", count, cfg.AllowedOrigins)
	}
}

func TestLoadEnvAllowedOrigins(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AGENT_ALLOWED_ORIGINS", " https://one.example.com/ , https://two.example.com , ")
	t.Setenv("AGENT_ALLOW_DEV_TUNNELS", "")

	cfg, err := Load(LoadOptions{ConfigDir: dir})
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}

	for _, want := range []string{"https://one.example.com", "https://two.example.com"} {
		if !slices.Contains(cfg.AllowedOrigins, want) {
			t.Fatalf("AllowedOrigins %v missing %q", cfg.AllowedOrigins, want)
		}
	}
}

func TestLoadAllowDevTunnels(t *testing.T) {
	t.Run("disabled by default", func(t *testing.T) {
		t.Setenv("AGENT_ALLOWED_ORIGINS", "")
		t.Setenv("AGENT_ALLOW_DEV_TUNNELS", "")

		cfg, err := Load(LoadOptions{ConfigDir: t.TempDir()})
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.AllowDevTunnels {
			t.Fatalf("AllowDevTunnels = true, want false")
		}
		if slices.Contains(cfg.AllowedOrigins, DevTunnelOriginPattern) {
			t.Fatalf("AllowedOrigins unexpectedly contains %q", DevTunnelOriginPattern)
		}
	})

	t.Run("enabled via option", func(t *testing.T) {
		t.Setenv("AGENT_ALLOWED_ORIGINS", "")
		t.Setenv("AGENT_ALLOW_DEV_TUNNELS", "")

		cfg, err := Load(LoadOptions{
			ConfigDir:       t.TempDir(),
			AllowDevTunnels: true,
		})
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if !cfg.AllowDevTunnels {
			t.Fatalf("AllowDevTunnels = false, want true")
		}
		if !slices.Contains(cfg.AllowedOrigins, DevTunnelOriginPattern) {
			t.Fatalf("AllowedOrigins %v missing %q", cfg.AllowedOrigins, DevTunnelOriginPattern)
		}
	})

	t.Run("enabled via config file", func(t *testing.T) {
		t.Setenv("AGENT_ALLOWED_ORIGINS", "")
		t.Setenv("AGENT_ALLOW_DEV_TUNNELS", "")

		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"allow_dev_tunnels": true}`), 0o600); err != nil {
			t.Fatalf("write config.json: %v", err)
		}

		cfg, err := Load(LoadOptions{ConfigDir: dir})
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if !cfg.AllowDevTunnels {
			t.Fatalf("AllowDevTunnels = false, want true")
		}
		if !slices.Contains(cfg.AllowedOrigins, DevTunnelOriginPattern) {
			t.Fatalf("AllowedOrigins %v missing %q", cfg.AllowedOrigins, DevTunnelOriginPattern)
		}
	})

	t.Run("enabled via env", func(t *testing.T) {
		t.Setenv("AGENT_ALLOWED_ORIGINS", "")
		t.Setenv("AGENT_ALLOW_DEV_TUNNELS", "true")

		cfg, err := Load(LoadOptions{ConfigDir: t.TempDir()})
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if !cfg.AllowDevTunnels {
			t.Fatalf("AllowDevTunnels = false, want true")
		}
		if !slices.Contains(cfg.AllowedOrigins, DevTunnelOriginPattern) {
			t.Fatalf("AllowedOrigins %v missing %q", cfg.AllowedOrigins, DevTunnelOriginPattern)
		}
	})
}

func TestLoadRejectsInvalidListenAddr(t *testing.T) {
	t.Setenv("AGENT_ALLOWED_ORIGINS", "")
	t.Setenv("AGENT_ALLOW_DEV_TUNNELS", "")

	_, err := Load(LoadOptions{
		ConfigDir:  t.TempDir(),
		ListenAddr: "0.0.0.0:19191",
	})
	if err == nil {
		t.Fatal("Load() expected error for 0.0.0.0:19191, got nil")
	}
}

func TestLoadSumatraPathPrecedence(t *testing.T) {
	t.Setenv("AGENT_ALLOWED_ORIGINS", "")
	t.Setenv("AGENT_ALLOW_DEV_TUNNELS", "")

	t.Run("defaults to empty", func(t *testing.T) {
		t.Setenv("AGENT_SUMATRA_PATH", "")
		cfg, err := Load(LoadOptions{ConfigDir: t.TempDir()})
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.SumatraPath != "" {
			t.Fatalf("SumatraPath = %q, want empty", cfg.SumatraPath)
		}
	})

	t.Run("config file value is trimmed", func(t *testing.T) {
		t.Setenv("AGENT_SUMATRA_PATH", "")
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"sumatra_path": "  C:\\Tools\\SumatraPDF.exe  "}`), 0o600); err != nil {
			t.Fatalf("write config.json: %v", err)
		}

		cfg, err := Load(LoadOptions{ConfigDir: dir})
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.SumatraPath != `C:\Tools\SumatraPDF.exe` {
			t.Fatalf("SumatraPath = %q, want %q", cfg.SumatraPath, `C:\Tools\SumatraPDF.exe`)
		}
	})

	t.Run("env overrides config file", func(t *testing.T) {
		t.Setenv("AGENT_SUMATRA_PATH", `  D:\Env\SumatraPDF.exe  `)
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"sumatra_path": "C:\\File\\SumatraPDF.exe"}`), 0o600); err != nil {
			t.Fatalf("write config.json: %v", err)
		}

		cfg, err := Load(LoadOptions{ConfigDir: dir})
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.SumatraPath != `D:\Env\SumatraPDF.exe` {
			t.Fatalf("SumatraPath = %q, want %q", cfg.SumatraPath, `D:\Env\SumatraPDF.exe`)
		}
	})

	t.Run("option overrides env and config file", func(t *testing.T) {
		t.Setenv("AGENT_SUMATRA_PATH", `D:\Env\SumatraPDF.exe`)
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"sumatra_path": "C:\\File\\SumatraPDF.exe"}`), 0o600); err != nil {
			t.Fatalf("write config.json: %v", err)
		}

		cfg, err := Load(LoadOptions{
			ConfigDir:   dir,
			SumatraPath: `  E:\Flag\SumatraPDF.exe  `,
		})
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.SumatraPath != `E:\Flag\SumatraPDF.exe` {
			t.Fatalf("SumatraPath = %q, want %q", cfg.SumatraPath, `E:\Flag\SumatraPDF.exe`)
		}
	})
}

func TestLoadHeadlessMode(t *testing.T) {
	t.Run("defaults to false", func(t *testing.T) {
		t.Setenv("AGENT_HEADLESS", "")
		cfg, err := Load(LoadOptions{ConfigDir: t.TempDir()})
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.Headless {
			t.Fatal("Headless = true, want false")
		}
	})

	t.Run("enabled via config file", func(t *testing.T) {
		t.Setenv("AGENT_HEADLESS", "")
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"headless": true}`), 0o600); err != nil {
			t.Fatalf("write config.json: %v", err)
		}
		cfg, err := Load(LoadOptions{ConfigDir: dir})
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if !cfg.Headless {
			t.Fatal("Headless = false, want true")
		}
	})

	t.Run("enabled via env", func(t *testing.T) {
		t.Setenv("AGENT_HEADLESS", "true")
		cfg, err := Load(LoadOptions{ConfigDir: t.TempDir()})
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if !cfg.Headless {
			t.Fatal("Headless = false, want true")
		}
	})

	t.Run("enabled via option", func(t *testing.T) {
		t.Setenv("AGENT_HEADLESS", "")
		cfg, err := Load(LoadOptions{ConfigDir: t.TempDir(), Headless: true})
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if !cfg.Headless {
			t.Fatal("Headless = false, want true")
		}
	})
}
