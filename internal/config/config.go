package config

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	DefaultAddr             = ":8080"
	DefaultVictoriaLogsURL  = "http://victorialogs:9428"
	DefaultSQLitePath       = "./data/loglens.db"
	DefaultLogLevel         = "info"
	DefaultEnv              = "development"
)

// Config holds runtime configuration for the LogLens server.
type Config struct {
	Addr             string
	VictoriaLogsURL  string
	SQLitePath       string
	LogLevel         string
	Env              string
}

// Load reads configuration from environment variables with safe defaults.
func Load() (Config, error) {
	cfg := Config{
		Addr:             envOrDefault("LOGLENS_ADDR", DefaultAddr),
		VictoriaLogsURL:  envOrDefault("LOGLENS_VICTORIALOGS_URL", DefaultVictoriaLogsURL),
		SQLitePath:       envOrDefault("LOGLENS_SQLITE_PATH", DefaultSQLitePath),
		LogLevel:         strings.ToLower(envOrDefault("LOGLENS_LOG_LEVEL", DefaultLogLevel)),
		Env:              strings.ToLower(envOrDefault("LOGLENS_ENV", DefaultEnv)),
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate checks that required configuration fields are well-formed.
func (c Config) Validate() error {
	if strings.TrimSpace(c.Addr) == "" {
		return fmt.Errorf("LOGLENS_ADDR must not be empty")
	}

	u, err := url.Parse(c.VictoriaLogsURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("LOGLENS_VICTORIALOGS_URL must be a valid http(s) URL, got %q", c.VictoriaLogsURL)
	}

	if strings.TrimSpace(c.SQLitePath) == "" {
		return fmt.Errorf("LOGLENS_SQLITE_PATH must not be empty")
	}

	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("LOGLENS_LOG_LEVEL must be one of debug, info, warn, error; got %q", c.LogLevel)
	}

	return nil
}

// EnsureSQLiteDir ensures the parent directory for SQLitePath exists.
// In-memory SQLite DSNs (e.g. ":memory:") are skipped.
func (c Config) EnsureSQLiteDir() error {
	if c.SQLitePath == ":memory:" || strings.HasPrefix(c.SQLitePath, "file::memory:") {
		return nil
	}
	dir := filepath.Dir(c.SQLitePath)
	if dir == "" || dir == "." {
		return nil
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("create sqlite data directory %q: %w", dir, err)
	}
	return nil
}

func envOrDefault(key, fallback string) string {
	if val, ok := os.LookupEnv(key); ok && strings.TrimSpace(val) != "" {
		return strings.TrimSpace(val)
	}
	return fallback
}
