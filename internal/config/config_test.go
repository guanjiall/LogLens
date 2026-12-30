package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	for _, key := range []string{
		"LOGLENS_ADDR",
		"LOGLENS_VICTORIALOGS_URL",
		"LOGLENS_SQLITE_PATH",
		"LOGLENS_LOG_LEVEL",
		"LOGLENS_ENV",
		"LOGLENS_QUERY_TIMEOUT",
		"LOGLENS_MAX_CONCURRENT_QUERIES",
		"LOGLENS_TRUST_PROXY_HEADERS",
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
	if cfg.QueryTimeout != DefaultQueryTimeout {
		t.Errorf("QueryTimeout = %v, want %v", cfg.QueryTimeout, DefaultQueryTimeout)
	}
	if cfg.MaxConcurrentQueries != DefaultMaxConcurrentQueries {
		t.Errorf("MaxConcurrentQueries = %d, want %d", cfg.MaxConcurrentQueries, DefaultMaxConcurrentQueries)
	}
	if cfg.TrustProxyHeaders != DefaultTrustProxyHeaders {
		t.Errorf("TrustProxyHeaders = %v, want %v", cfg.TrustProxyHeaders, DefaultTrustProxyHeaders)
	}
}

func TestLoadEnvOverrides(t *testing.T) {
	t.Setenv("LOGLENS_ADDR", "127.0.0.1:9090")
	t.Setenv("LOGLENS_VICTORIALOGS_URL", "http://vl-internal:9428")
	t.Setenv("LOGLENS_SQLITE_PATH", "/tmp/loglens-test/app.db")
	t.Setenv("LOGLENS_LOG_LEVEL", "DEBUG")
	t.Setenv("LOGLENS_ENV", "production")
	t.Setenv("LOGLENS_QUERY_TIMEOUT", "15s")
	t.Setenv("LOGLENS_MAX_CONCURRENT_QUERIES", "32")
	t.Setenv("LOGLENS_TRUST_PROXY_HEADERS", "true")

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
	if cfg.QueryTimeout != 15*time.Second {
		t.Errorf("QueryTimeout = %v, want 15s", cfg.QueryTimeout)
	}
	if cfg.MaxConcurrentQueries != 32 {
		t.Errorf("MaxConcurrentQueries = %d, want 32", cfg.MaxConcurrentQueries)
	}
	if !cfg.TrustProxyHeaders {
		t.Errorf("TrustProxyHeaders = %v, want true", cfg.TrustProxyHeaders)
	}
}

func TestLoadTrustProxyHeadersParsing(t *testing.T) {
	// 验证合法的布尔值均可正确解析
	validCases := []struct {
		raw  string
		want bool
	}{
		{raw: "true", want: true},
		{raw: "TRUE", want: true},
		{raw: "1", want: true},
		{raw: "false", want: false},
		{raw: "FALSE", want: false},
		{raw: "0", want: false},
		{raw: "  true  ", want: true},
	}
	for _, tc := range validCases {
		t.Run("valid_"+tc.raw, func(t *testing.T) {
			t.Setenv("LOGLENS_TRUST_PROXY_HEADERS", tc.raw)
			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load() with LOGLENS_TRUST_PROXY_HEADERS=%q unexpected error: %v", tc.raw, err)
			}
			if cfg.TrustProxyHeaders != tc.want {
				t.Errorf("TrustProxyHeaders = %v, want %v", cfg.TrustProxyHeaders, tc.want)
			}
		})
	}

	// 验证非布尔字符串将被严格拒绝
	for _, invalid := range []string{"yes", "no", "on", "off", "2", "invalid"} {
		t.Run("invalid_"+invalid, func(t *testing.T) {
			t.Setenv("LOGLENS_TRUST_PROXY_HEADERS", invalid)
			if _, err := Load(); err == nil {
				t.Fatalf("Load() with LOGLENS_TRUST_PROXY_HEADERS=%q expected error, got nil", invalid)
			}
		})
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
				Addr:                 ":8080",
				VictoriaLogsURL:      "http://victorialogs:9428",
				SQLitePath:           "   ",
				LogLevel:             "info",
				QueryTimeout:         DefaultQueryTimeout,
				MaxConcurrentQueries: DefaultMaxConcurrentQueries,
			},
		},
		{
			name: "non-positive query timeout",
			cfg: Config{
				Addr:                 ":8080",
				VictoriaLogsURL:      "http://victorialogs:9428",
				SQLitePath:           "./data/loglens.db",
				LogLevel:             "info",
				QueryTimeout:         0,
				MaxConcurrentQueries: DefaultMaxConcurrentQueries,
			},
		},
		{
			name: "excessive query timeout",
			cfg: Config{
				Addr:                 ":8080",
				VictoriaLogsURL:      "http://victorialogs:9428",
				SQLitePath:           "./data/loglens.db",
				LogLevel:             "info",
				QueryTimeout:         10 * time.Minute,
				MaxConcurrentQueries: DefaultMaxConcurrentQueries,
			},
		},
		{
			name: "invalid max concurrent queries",
			cfg: Config{
				Addr:                 ":8080",
				VictoriaLogsURL:      "http://victorialogs:9428",
				SQLitePath:           "./data/loglens.db",
				LogLevel:             "info",
				QueryTimeout:         DefaultQueryTimeout,
				MaxConcurrentQueries: 0,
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

	// 内存模式 DSN 应为空操作
	memCfg := Config{SQLitePath: ":memory:"}
	if err := memCfg.EnsureSQLiteDir(); err != nil {
		t.Fatalf("EnsureSQLiteDir(:memory:) unexpected error: %v", err)
	}
}
