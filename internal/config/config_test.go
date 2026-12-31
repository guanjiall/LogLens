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

func TestLoadAuthConfigAndValidation(t *testing.T) {
	t.Run("valid auth env overrides", func(t *testing.T) {
		t.Setenv("LOGLENS_ADMIN_USERNAME", "demo-admin")
		t.Setenv("LOGLENS_ADMIN_PASSWORD", "Synthetic-Pass-123!")
		t.Setenv("LOGLENS_SESSION_TTL", "12h")
		t.Setenv("LOGLENS_COOKIE_SECURE", "TRUE")

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if cfg.AdminUsername != "demo-admin" || cfg.AdminPassword != "Synthetic-Pass-123!" {
			t.Errorf("unexpected admin bootstrap config: username=%q", cfg.AdminUsername)
		}
		if cfg.SessionTTL != 12*time.Hour {
			t.Errorf("SessionTTL = %v, want 12h", cfg.SessionTTL)
		}
		if cfg.CookieSecure != "true" {
			t.Errorf("CookieSecure = %q, want true", cfg.CookieSecure)
		}
	})

	t.Run("rejects mismatched admin username and password", func(t *testing.T) {
		t.Setenv("LOGLENS_ADMIN_USERNAME", "demo-admin")
		t.Setenv("LOGLENS_ADMIN_PASSWORD", "")
		if _, err := Load(); err == nil {
			t.Fatal("expected error when only LOGLENS_ADMIN_USERNAME is set")
		}

		t.Setenv("LOGLENS_ADMIN_USERNAME", "")
		t.Setenv("LOGLENS_ADMIN_PASSWORD", "Synthetic-Pass-123!")
		if _, err := Load(); err == nil {
			t.Fatal("expected error when only LOGLENS_ADMIN_PASSWORD is set")
		}
	})

	t.Run("rejects invalid session ttl and cookie secure mode", func(t *testing.T) {
		t.Setenv("LOGLENS_ADMIN_USERNAME", "")
		t.Setenv("LOGLENS_ADMIN_PASSWORD", "")
		t.Setenv("LOGLENS_SESSION_TTL", "10s")
		if _, err := Load(); err == nil {
			t.Fatal("expected error when LOGLENS_SESSION_TTL < 1m")
		}

		t.Setenv("LOGLENS_SESSION_TTL", "24h")
		t.Setenv("LOGLENS_COOKIE_SECURE", "always")
		if _, err := Load(); err == nil {
			t.Fatal("expected error for invalid LOGLENS_COOKIE_SECURE")
		}
	})
}

func TestLoadExportLimitConfig(t *testing.T) {
	t.Run("defaults and valid overrides", func(t *testing.T) {
		t.Setenv("LOGLENS_EXPORT_MAX_ROWS", "")
		t.Setenv("LOGLENS_EXPORT_MAX_BYTES", "")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() defaults unexpected error: %v", err)
		}
		if cfg.ExportMaxRows != DefaultExportMaxRows {
			t.Errorf("ExportMaxRows = %d, want %d", cfg.ExportMaxRows, DefaultExportMaxRows)
		}
		if cfg.ExportMaxBytes != DefaultExportMaxBytes {
			t.Errorf("ExportMaxBytes = %d, want %d", cfg.ExportMaxBytes, DefaultExportMaxBytes)
		}

		t.Setenv("LOGLENS_EXPORT_MAX_ROWS", "5000")
		t.Setenv("LOGLENS_EXPORT_MAX_BYTES", "5242880")
		cfg, err = Load()
		if err != nil {
			t.Fatalf("Load() overrides unexpected error: %v", err)
		}
		if cfg.ExportMaxRows != 5000 {
			t.Errorf("ExportMaxRows = %d, want 5000", cfg.ExportMaxRows)
		}
		if cfg.ExportMaxBytes != 5242880 {
			t.Errorf("ExportMaxBytes = %d, want 5242880", cfg.ExportMaxBytes)
		}
	})

	t.Run("rejects out-of-range export limits", func(t *testing.T) {
		t.Setenv("LOGLENS_EXPORT_MAX_ROWS", "999999")
		if _, err := Load(); err == nil {
			t.Fatal("expected error for excessive LOGLENS_EXPORT_MAX_ROWS")
		}

		t.Setenv("LOGLENS_EXPORT_MAX_ROWS", "2000")
		t.Setenv("LOGLENS_EXPORT_MAX_BYTES", "100")
		if _, err := Load(); err == nil {
			t.Fatal("expected error for too small LOGLENS_EXPORT_MAX_BYTES")
		}
	})
}

func TestLoadStorageRetentionConfig(t *testing.T) {
	t.Run("defaults and valid overrides", func(t *testing.T) {
		t.Setenv("LOGLENS_RETENTION_PERIOD", "")
		t.Setenv("LOGLENS_STORAGE_WARN_BYTES", "")
		t.Setenv("LOGLENS_STORAGE_CAPACITY_BYTES", "")

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() storage defaults unexpected error: %v", err)
		}
		if cfg.RetentionPeriod != DefaultRetentionPeriod {
			t.Errorf("RetentionPeriod = %q, want %q", cfg.RetentionPeriod, DefaultRetentionPeriod)
		}
		if cfg.RetentionPeriodConfigured {
			t.Errorf("RetentionPeriodConfigured = true, want false")
		}
		if cfg.StorageWarnBytes != DefaultStorageWarnBytes {
			t.Errorf("StorageWarnBytes = %d, want %d", cfg.StorageWarnBytes, DefaultStorageWarnBytes)
		}
		if cfg.StorageCapacityBytes != DefaultStorageCapacityBytes {
			t.Errorf("StorageCapacityBytes = %d, want %d", cfg.StorageCapacityBytes, DefaultStorageCapacityBytes)
		}

		t.Setenv("LOGLENS_RETENTION_PERIOD", "30d")
		t.Setenv("LOGLENS_STORAGE_WARN_BYTES", "2147483648")
		t.Setenv("LOGLENS_STORAGE_CAPACITY_BYTES", "4294967296")

		cfg, err = Load()
		if err != nil {
			t.Fatalf("Load() storage overrides unexpected error: %v", err)
		}
		if cfg.RetentionPeriod != "30d" || !cfg.RetentionPeriodConfigured {
			t.Errorf("unexpected RetentionPeriod=%q configured=%v", cfg.RetentionPeriod, cfg.RetentionPeriodConfigured)
		}
		if cfg.StorageWarnBytes != 2147483648 {
			t.Errorf("StorageWarnBytes = %d, want 2147483648", cfg.StorageWarnBytes)
		}
		if cfg.StorageCapacityBytes != 4294967296 {
			t.Errorf("StorageCapacityBytes = %d, want 4294967296", cfg.StorageCapacityBytes)
		}
	})

	t.Run("rejects invalid retention and storage thresholds", func(t *testing.T) {
		t.Setenv("LOGLENS_RETENTION_PERIOD", "0d")
		if _, err := Load(); err == nil {
			t.Fatal("expected error for LOGLENS_RETENTION_PERIOD=0d")
		}

		t.Setenv("LOGLENS_RETENTION_PERIOD", "14d;rm -rf /")
		if _, err := Load(); err == nil {
			t.Fatal("expected error for malformed LOGLENS_RETENTION_PERIOD")
		}

		t.Setenv("LOGLENS_RETENTION_PERIOD", "14d")
		t.Setenv("LOGLENS_STORAGE_WARN_BYTES", "-1")
		if _, err := Load(); err == nil {
			t.Fatal("expected error for negative LOGLENS_STORAGE_WARN_BYTES")
		}

		t.Setenv("LOGLENS_STORAGE_WARN_BYTES", "2000")
		t.Setenv("LOGLENS_STORAGE_CAPACITY_BYTES", "1000")
		if _, err := Load(); err == nil {
			t.Fatal("expected error when warn bytes exceed capacity bytes")
		}
	})
}


