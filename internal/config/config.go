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
	DefaultTrustProxyHeaders    = false
	DefaultSessionTTL           = 24 * time.Hour
	DefaultCookieSecure         = "auto"
	DefaultExportMaxRows        = 2000
	DefaultExportMaxBytes       = 10 * 1024 * 1024
	DefaultAlertEvalInterval    = time.Minute
	DefaultRetentionPeriod      = "14d"
	DefaultStorageWarnBytes     = int64(8 * 1024 * 1024 * 1024)  // 8 GiB
	DefaultStorageCapacityBytes = int64(10 * 1024 * 1024 * 1024) // 10 GiB
	MaxQueryTimeout             = 5 * time.Minute
	MaxAllowedConcurrentQueries = 1024
	MaxSessionTTL               = 30 * 24 * time.Hour
	MaxAllowedExportRows        = 50000
	MinAllowedExportBytes       = 256
	MaxAllowedExportBytes       = 100 * 1024 * 1024
	MaxAlertEvalInterval        = 24 * time.Hour
)

// Config 保存 LogLens 服务的运行时配置。
type Config struct {
	Addr                 string
	VictoriaLogsURL      string
	SQLitePath           string
	LogLevel             string
	Env                  string
	QueryTimeout         time.Duration
	MaxConcurrentQueries int
	// TrustProxyHeaders 控制是否信任受信任反向代理传入的转发头（如 X-Forwarded-Proto、X-Forwarded-For）。
	// 默认值为 false，且即使开启也绝不绕过应用层登录认证或允许伪造审计操作者身份。
	TrustProxyHeaders bool
	// AdminUsername 与 AdminPassword 用于在服务启动时创建初始管理员账号（若已存在则不覆盖）。
	// 切勿在任何日志或错误输出中打印 AdminPassword。
	AdminUsername string
	AdminPassword string
	// SessionTTL 控制登录会话在 SQLite 与 Cookie 中的默认有效时长。
	SessionTTL time.Duration
	// CookieSecure 控制会话 Cookie 的 Secure 属性策略：auto（按 HTTPS 自动开启）、true 或 false。
	CookieSecure string
	// ExportMaxRows 控制单次日志导出允许的最大行数上限。
	ExportMaxRows int
	// ExportMaxBytes 控制单次日志导出响应体的最大字节数上限。
	ExportMaxBytes int
	// AlertEvalInterval 控制后台告警规则周期评估间隔；设置为 0 表示关闭后台自动评估。
	AlertEvalInterval time.Duration
	// RetentionPeriod 用于在存储与保留策略只读视图中展示当前 VictoriaLogs 保留周期（如 14d、30d）。
	// 该字段仅用于只读展示，LogLens 不会修改 VictoriaLogs 服务端保留期配置。
	RetentionPeriod string
	// RetentionPeriodConfigured 标识 RetentionPeriod 是否通过环境变量显式配置。
	RetentionPeriodConfigured bool
	// StorageWarnBytes 控制存储容量预警阈值（字节）；设置为 0 表示不启用固定预警阈值。
	StorageWarnBytes int64
	// StorageCapacityBytes 控制存储容量参考上限（字节）；设置为 0 表示未配置容量上限。
	StorageCapacityBytes int64
}

// Load 从环境变量加载配置，并为未设置的项应用安全默认值。
func Load() (Config, error) {
	queryTimeout, err := envDurationOrDefault("LOGLENS_QUERY_TIMEOUT", DefaultQueryTimeout)
	if err != nil {
		return Config{}, err
	}

	maxConcurrent, err := envIntOrDefault("LOGLENS_MAX_CONCURRENT_QUERIES", DefaultMaxConcurrentQueries)
	if err != nil {
		return Config{}, err
	}

	trustProxyHeaders, err := envBoolOrDefault("LOGLENS_TRUST_PROXY_HEADERS", DefaultTrustProxyHeaders)
	if err != nil {
		return Config{}, err
	}

	sessionTTL, err := envDurationOrDefault("LOGLENS_SESSION_TTL", DefaultSessionTTL)
	if err != nil {
		return Config{}, err
	}

	exportMaxRows, err := envIntOrDefault("LOGLENS_EXPORT_MAX_ROWS", DefaultExportMaxRows)
	if err != nil {
		return Config{}, err
	}

	exportMaxBytes, err := envIntOrDefault("LOGLENS_EXPORT_MAX_BYTES", DefaultExportMaxBytes)
	if err != nil {
		return Config{}, err
	}

	alertEvalInterval, err := envDurationOrDefault("LOGLENS_ALERT_EVAL_INTERVAL", DefaultAlertEvalInterval)
	if err != nil {
		return Config{}, err
	}

	retentionPeriod := DefaultRetentionPeriod
	retentionConfigured := false
	if rawRetention, ok := os.LookupEnv("LOGLENS_RETENTION_PERIOD"); ok && strings.TrimSpace(rawRetention) != "" {
		retentionPeriod = strings.TrimSpace(rawRetention)
		retentionConfigured = true
	}

	storageWarnBytes, err := envInt64OrDefault("LOGLENS_STORAGE_WARN_BYTES", DefaultStorageWarnBytes)
	if err != nil {
		return Config{}, err
	}

	storageCapacityBytes, err := envInt64OrDefault("LOGLENS_STORAGE_CAPACITY_BYTES", DefaultStorageCapacityBytes)
	if err != nil {
		return Config{}, err
	}

	adminPassword := ""
	if rawPassword, ok := os.LookupEnv("LOGLENS_ADMIN_PASSWORD"); ok && strings.TrimSpace(rawPassword) != "" {
		adminPassword = rawPassword
	}

	cfg := Config{
		Addr:                      envOrDefault("LOGLENS_ADDR", DefaultAddr),
		VictoriaLogsURL:           envOrDefault("LOGLENS_VICTORIALOGS_URL", DefaultVictoriaLogsURL),
		SQLitePath:                envOrDefault("LOGLENS_SQLITE_PATH", DefaultSQLitePath),
		LogLevel:                  strings.ToLower(envOrDefault("LOGLENS_LOG_LEVEL", DefaultLogLevel)),
		Env:                       strings.ToLower(envOrDefault("LOGLENS_ENV", DefaultEnv)),
		QueryTimeout:              queryTimeout,
		MaxConcurrentQueries:      maxConcurrent,
		TrustProxyHeaders:         trustProxyHeaders,
		AdminUsername:             envOrDefault("LOGLENS_ADMIN_USERNAME", ""),
		AdminPassword:             adminPassword,
		SessionTTL:                sessionTTL,
		CookieSecure:              strings.ToLower(envOrDefault("LOGLENS_COOKIE_SECURE", DefaultCookieSecure)),
		ExportMaxRows:             exportMaxRows,
		ExportMaxBytes:            exportMaxBytes,
		AlertEvalInterval:         alertEvalInterval,
		RetentionPeriod:           retentionPeriod,
		RetentionPeriodConfigured: retentionConfigured,
		StorageWarnBytes:          storageWarnBytes,
		StorageCapacityBytes:      storageCapacityBytes,
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate 校验必填配置项的格式与取值范围是否合法。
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

	hasAdminUser := strings.TrimSpace(c.AdminUsername) != ""
	hasAdminPass := strings.TrimSpace(c.AdminPassword) != ""
	if hasAdminUser != hasAdminPass {
		return fmt.Errorf("LOGLENS_ADMIN_USERNAME and LOGLENS_ADMIN_PASSWORD must both be set or both be empty")
	}

	if c.SessionTTL != 0 && (c.SessionTTL < time.Minute || c.SessionTTL > MaxSessionTTL) {
		return fmt.Errorf("LOGLENS_SESSION_TTL must be between 1m and %s, got %s", MaxSessionTTL, c.SessionTTL)
	}

	switch strings.ToLower(strings.TrimSpace(c.CookieSecure)) {
	case "", "auto", "true", "false":
	default:
		return fmt.Errorf("LOGLENS_COOKIE_SECURE must be one of auto, true, false; got %q", c.CookieSecure)
	}

	if c.ExportMaxRows != 0 && (c.ExportMaxRows < 1 || c.ExportMaxRows > MaxAllowedExportRows) {
		return fmt.Errorf("LOGLENS_EXPORT_MAX_ROWS must be between 1 and %d, got %d", MaxAllowedExportRows, c.ExportMaxRows)
	}

	if c.ExportMaxBytes != 0 && (c.ExportMaxBytes < MinAllowedExportBytes || c.ExportMaxBytes > MaxAllowedExportBytes) {
		return fmt.Errorf("LOGLENS_EXPORT_MAX_BYTES must be between %d and %d, got %d", MinAllowedExportBytes, MaxAllowedExportBytes, c.ExportMaxBytes)
	}

	if c.AlertEvalInterval < 0 || c.AlertEvalInterval > MaxAlertEvalInterval {
		return fmt.Errorf("LOGLENS_ALERT_EVAL_INTERVAL must be between 0s and %s, got %s", MaxAlertEvalInterval, c.AlertEvalInterval)
	}

	if strings.TrimSpace(c.RetentionPeriod) != "" {
		if !isValidRetentionPeriod(c.RetentionPeriod) {
			return fmt.Errorf("LOGLENS_RETENTION_PERIOD must be a valid VictoriaLogs retention period (e.g. 14d, 30d, 4w, 1y), got %q", c.RetentionPeriod)
		}
	}

	if c.StorageWarnBytes < 0 {
		return fmt.Errorf("LOGLENS_STORAGE_WARN_BYTES must be >= 0, got %d", c.StorageWarnBytes)
	}

	if c.StorageCapacityBytes < 0 {
		return fmt.Errorf("LOGLENS_STORAGE_CAPACITY_BYTES must be >= 0, got %d", c.StorageCapacityBytes)
	}

	if c.StorageWarnBytes > 0 && c.StorageCapacityBytes > 0 && c.StorageWarnBytes > c.StorageCapacityBytes {
		return fmt.Errorf("LOGLENS_STORAGE_WARN_BYTES (%d) must not exceed LOGLENS_STORAGE_CAPACITY_BYTES (%d)", c.StorageWarnBytes, c.StorageCapacityBytes)
	}

	return nil
}

// EnsureSQLiteDir 确保 SQLitePath 所在的父目录已创建。
// 内存模式 SQLite DSN（例如 ":memory:"）将被跳过。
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

func envInt64OrDefault(key string, fallback int64) (int64, error) {
	val, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(val) == "" {
		return fallback, nil
	}
	n, err := strconv.ParseInt(strings.TrimSpace(val), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be a valid 64-bit integer, got %q: %w", key, val, err)
	}
	return n, nil
}

// isValidRetentionPeriod 校验 VictoriaLogs 保留周期表达式格式（正整数加可选单位 h/d/w/y，或纯天数整数）。
func isValidRetentionPeriod(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 32 {
		return false
	}
	last := s[len(s)-1]
	numPart := s
	if last == 'h' || last == 'd' || last == 'w' || last == 'y' {
		numPart = s[:len(s)-1]
	}
	if numPart == "" {
		return false
	}
	val, err := strconv.ParseInt(numPart, 10, 64)
	return err == nil && val > 0
}

// envBoolOrDefault 严格按布尔值解析环境变量，非法值将返回校验错误。
func envBoolOrDefault(key string, fallback bool) (bool, error) {
	val, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(val) == "" {
		return fallback, nil
	}
	b, err := strconv.ParseBool(strings.TrimSpace(val))
	if err != nil {
		return false, fmt.Errorf("%s must be a valid boolean (true/false), got %q: %w", key, val, err)
	}
	return b, nil
}
