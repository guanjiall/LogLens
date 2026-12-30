package config

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultAddr                 = ":8080"
	DefaultVictoriaLogsURL      = "http://victorialogs:9428"
	DefaultSQLitePath           = "./data/loglens.db"
	DefaultLogLevel             = "info"
	DefaultEnv                  = "development"
	DefaultQueryTimeout         = 10 * time.Second
	DefaultMaxConcurrentQueries = 16
	MaxQueryTimeout             = 5 * time.Minute
	MaxAllowedConcurrentQueries = 1024
)

// Config holds runtime configuration for the LogLens server.
type Config struct {
	Addr                 string
	VictoriaLogsURL      string
	SQLitePath           string
	LogLevel             string
	Env                  string
	QueryTimeout         time.Duration
	MaxConcurrentQueries int
}

// Load reads configuration from environment variables with safe defaults.
func Load() (Config, error) {
	queryTimeout, err := envDurationOrDefault("LOGLENS_QUERY_TIMEOUT", DefaultQueryTimeout)
	if err != nil {
		return Config{}, err
	}

	maxConcurrent, err := envIntOrDefault("LOGLENS_MAX_CONCURRENT_QUERIES", DefaultMaxConcurrentQueries)
	if err != nil {
		return Config{}, err
	}

	cfg := Config{
		Addr:                 envOrDefault("LOGLENS_ADDR", DefaultAddr),
		VictoriaLogsURL:      envOrDefault("LOGLENS_VICTORIALOGS_URL", DefaultVictoriaLogsURL),
		SQLitePath:           envOrDefault("LOGLENS_SQLITE_PATH", DefaultSQLitePath),
		LogLevel:             strings.ToLower(envOrDefault("LOGLENS_LOG_LEVEL", DefaultLogLevel)),
		Env:                  strings.ToLower(envOrDefault("LOGLENS_ENV", DefaultEnv)),
		QueryTimeout:         queryTimeout,
		MaxConcurrentQueries: maxConcurrent,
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

	if c.QueryTimeout <= 0 || c.QueryTimeout > MaxQueryTimeout {
		return fmt.Errorf("LOGLENS_QUERY_TIMEOUT must be > 0 and <= %s, got %s", MaxQueryTimeout, c.QueryTimeout)
	}

	if c.MaxConcurrentQueries < 1 || c.MaxConcurrentQueries > MaxAllowedConcurrentQueries {
		return fmt.Errorf("LOGLENS_MAX_CONCURRENT_QUERIES must be between 1 and %d, got %d", MaxAllowedConcurrentQueries, c.MaxConcurrentQueries)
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

func envDurationOrDefault(key string, fallback time.Duration) (time.Duration, error) {
	val, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(val) == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(strings.TrimSpace(val))
	if err != nil {
		return 0, fmt.Errorf("%s must be a valid Go duration (e.g. 10s), got %q: %w", key, val, err)
	}
	return d, nil
}

func envIntOrDefault(key string, fallback int) (int, error) {
	val, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(val) == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(val))
	if err != nil {
		return 0, fmt.Errorf("%s must be a valid integer, got %q: %w", key, val, err)
	}
	return n, nil
}
