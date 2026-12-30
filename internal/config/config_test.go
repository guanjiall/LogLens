package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	for _, key := range []string{
		"LOGLENS_ADDR",
		"LOGLENS_VICTORIALOGS_URL",
		"LOGLENS_SQLITE_PATH",
		"LOGLENS_LOG_LEVEL",
		"LOGLENS_ENV",
	} {
		t.Setenv(key, "")
	}

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if cfg.Addr != DefaultAddr {
		t.Errorf("Addr = %q, want %q", cfg.Addr, DefaultAddr)
	}
	if cfg.VictoriaLogsURL != DefaultVictoriaLogsURL {
		t.Errorf("VictoriaLogsURL = %q, want %q", cfg.VictoriaLogsURL, DefaultVictoriaLogsURL)
	}
	if cfg.SQLitePath != DefaultSQLitePath {
		t.Errorf("SQLitePath = %q, want %q", cfg.SQLitePath, DefaultSQLitePath)
	}
	if cfg.LogLevel != DefaultLogLevel {
		t.Errorf("LogLevel = %q, want %q", cfg.LogLevel, DefaultLogLevel)
	}
	if cfg.Env != DefaultEnv {
		t.Errorf("Env = %q, want %q", cfg.Env, DefaultEnv)
	}
}

func TestLoadEnvOverrides(t *testing.T) {
	t.Setenv("LOGLENS_ADDR", "127.0.0.1:9090")
	t.Setenv("LOGLENS_VICTORIALOGS_URL", "http://vl-internal:9428")
	t.Setenv("LOGLENS_SQLITE_PATH", "/tmp/loglens-test/app.db")
	t.Setenv("LOGLENS_LOG_LEVEL", "DEBUG")
	t.Setenv("LOGLENS_ENV", "production")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if cfg.Addr != "127.0.0.1:9090" {
		t.Errorf("Addr = %q, want %q", cfg.Addr, "127.0.0.1:9090")
	}
	if cfg.VictoriaLogsURL != "http://vl-internal:9428" {
		t.Errorf("VictoriaLogsURL = %q, want %q", cfg.VictoriaLogsURL, "http://vl-internal:9428")
	}
	if cfg.SQLitePath != "/tmp/loglens-test/app.db" {
		t.Errorf("SQLitePath = %q, want %q", cfg.SQLitePath, "/tmp/loglens-test/app.db")
	}
	if cfg.LogLevel != "debug" {
		t.Errorf("LogLevel = %q, want %q", cfg.LogLevel, "debug")
	}
	if cfg.Env != "production" {
		t.Errorf("Env = %q, want %q", cfg.Env, "production")
	}
}

func TestValidateRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
	}{
		{
			name: "invalid victoria logs URL",
			cfg: Config{
				Addr:            ":8080",
				VictoriaLogsURL: "not-a-url",
				SQLitePath:      "./data/loglens.db",
				LogLevel:        "info",
			},
		},
		{
			name: "invalid log level",
			cfg: Config{
				Addr:            ":8080",
				VictoriaLogsURL: "http://victorialogs:9428",
				SQLitePath:      "./data/loglens.db",
				LogLevel:        "verbose",
			},
		},
		{
			name: "empty sqlite path",
			cfg: Config{
				Addr:            ":8080",
				VictoriaLogsURL: "http://victorialogs:9428",
				SQLitePath:      "   ",
				LogLevel:        "info",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.cfg.Validate(); err == nil {
				t.Fatalf("Validate() expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestEnsureSQLiteDir(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "nested", "sqlite", "loglens.db")
	cfg := Config{SQLitePath: dbPath}

	if err := cfg.EnsureSQLiteDir(); err != nil {
		t.Fatalf("EnsureSQLiteDir() unexpected error: %v", err)
	}

	info, err := os.Stat(filepath.Dir(dbPath))
	if err != nil {
		t.Fatalf("expected sqlite dir to exist: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("expected %q to be a directory", filepath.Dir(dbPath))
	}

	// In-memory DSN should be a no-op
	memCfg := Config{SQLitePath: ":memory:"}
	if err := memCfg.EnsureSQLiteDir(); err != nil {
		t.Fatalf("EnsureSQLiteDir(:memory:) unexpected error: %v", err)
	}
}
