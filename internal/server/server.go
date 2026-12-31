package server

import (
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/guanjiall/LogLens/internal/alert"
	"github.com/guanjiall/LogLens/internal/config"
	"github.com/guanjiall/LogLens/internal/store"
	"github.com/guanjiall/LogLens/internal/victorialogs"
)

// Version 在构建时通过 -ldflags 注入。
var Version = "0.1.0-dev"

// Dependencies 向 HTTP 处理器注入可选的后端客户端与存储依赖。
type Dependencies struct {
	VictoriaLogs      *victorialogs.Client
	Store             *store.Store
	Now               func() time.Time
	LoginMaxFailures  int
	LoginWindow       time.Duration
	DisableLoginDelay bool
	ExportMaxRows     int
	ExportMaxBytes    int
	AlertEvaluator    *alert.Evaluator
}

type healthResponse struct {
	Status  string `json:"status"`
	Service string `json:"service"`
	Version string `json:"version"`
	Env     string `json:"env,omitempty"`
}

type errorResponse struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
}

// NewHandler 构造提供 /healthz、/api/* 以及内嵌 SPA 静态资源的 HTTP 处理器。
func NewHandler(cfg config.Config, webFS fs.FS, logger *slog.Logger) http.Handler {
	return NewHandlerWithDeps(cfg, webFS, logger, Dependencies{})
}

// NewHandlerWithDeps 使用显式传入的后端依赖构造 HTTP 处理器。
func NewHandlerWithDeps(cfg config.Config, webFS fs.FS, logger *slog.Logger, deps Dependencies) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}

	vlClient := deps.VictoriaLogs
	if vlClient == nil {
		vlClient = victorialogs.NewClient(victorialogs.Options{
			BaseURL:              cfg.VictoriaLogsURL,
			QueryTimeout:         cfg.QueryTimeout,
			MaxConcurrentQueries: cfg.MaxConcurrentQueries,
		})
	}

	sessionTTL := cfg.SessionTTL
	if sessionTTL <= 0 {
		sessionTTL = config.DefaultSessionTTL
	}
	cookieSecure := cfg.CookieSecure
	if strings.TrimSpace(cookieSecure) == "" {
		cookieSecure = config.DefaultCookieSecure
	}
	loginFailDelay := 150 * time.Millisecond
	if deps.DisableLoginDelay {
		loginFailDelay = 0
	}
	exportMaxRows := cfg.ExportMaxRows
	if deps.ExportMaxRows > 0 {
		exportMaxRows = deps.ExportMaxRows
	}
	if exportMaxRows <= 0 {
		exportMaxRows = config.DefaultExportMaxRows
	}
	exportMaxBytes := cfg.ExportMaxBytes
	if deps.ExportMaxBytes > 0 {
		exportMaxBytes = deps.ExportMaxBytes
	}
	if exportMaxBytes <= 0 {
		exportMaxBytes = config.DefaultExportMaxBytes
	}
	retentionPeriod := strings.TrimSpace(cfg.RetentionPeriod)
	retentionSource := "default"
	if retentionPeriod == "" {
		retentionPeriod = config.DefaultRetentionPeriod
	} else if cfg.RetentionPeriodConfigured {
		retentionSource = "env"
	} else {
		retentionSource = "config"
	}

	api := &apiHandler{
		vl:                   vlClient,
		store:                deps.Store,
		logger:               logger,
		nowFn:                deps.Now,
		trustProxyHeaders:    cfg.TrustProxyHeaders,
		sessionTTL:           sessionTTL,
		cookieSecure:         cookieSecure,
		loginLimiter:         newLoginRateLimiter(deps.LoginMaxFailures, deps.LoginWindow),
		loginFailDelay:       loginFailDelay,
		exportMaxRows:        exportMaxRows,
		exportMaxBytes:       exportMaxBytes,
		alertEvaluator:       deps.AlertEvaluator,
		retentionPeriod:      retentionPeriod,
		retentionSource:      retentionSource,
		storageWarnBytes:     cfg.StorageWarnBytes,
		storageCapacityBytes: cfg.StorageCapacityBytes,
	}

	// 健康检查处理器同时挂载在 /healthz（容器探针）与 /api/health（前端顶部状态栏）。
	healthHandler := func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, healthResponse{
			Status:  "ok",
			Service: "loglens",
			Version: Version,
			Env:     cfg.Env,
		})
	}

	// 受保护的只读与写接口中间件组合：
	// - requireViewerOrAdminRead：允许已登录的 viewer 或 admin 访问本人只读资源。
	// - requireViewerOrAdminWrite：仅允许已登录的 viewer 或 admin 访问日志查询与保存查询写接口，且强制 CSRF 校验。
	// - requireAdmin：仅允许已登录的 admin 访问管理类接口。
	requireViewerOrAdminRead := func(h http.HandlerFunc) http.Handler {
		return api.authMiddleware(
			api.requireRole(store.RoleViewer, store.RoleAdmin)(h),
		)
	}
	requireViewerOrAdminWrite := func(h http.HandlerFunc) http.Handler {
		return api.authMiddleware(
			api.requireRole(store.RoleViewer, store.RoleAdmin)(
				api.csrfMiddleware(true, h),
			),
		)
	}
	requireAuthWrite := func(h http.HandlerFunc) http.Handler {
		return api.authMiddleware(api.csrfMiddleware(true, h))
	}
	requireAdminRead := func(h http.HandlerFunc) http.Handler {
		return api.authMiddleware(api.requireRole(store.RoleAdmin)(h))
	}
	requireAdminWrite := func(h http.HandlerFunc) http.Handler {
		return api.authMiddleware(
			api.requireRole(store.RoleAdmin)(
				api.csrfMiddleware(true, h),
			),
		)
	}

	mux := http.NewServeMux()
	// 公开健康检查接口（无需认证）
	mux.HandleFunc("GET /healthz", healthHandler)
	mux.HandleFunc("GET /api/health", healthHandler)

	// 认证接口：登录接口公开（但拒绝跨站 Origin/Referer），登出、当前用户信息与修改密码强制认证
	mux.Handle("POST /api/auth/login", api.csrfMiddleware(false, http.HandlerFunc(api.handleLogin)))
	mux.Handle("POST /api/auth/logout", requireAuthWrite(api.handleLogout))
	mux.Handle("GET /api/auth/me", api.authMiddleware(http.HandlerFunc(api.handleMe)))
	mux.Handle("POST /api/auth/change-password", requireAuthWrite(api.handleChangePassword))

	// 日志查询、导出与分析接口（强制认证 + viewer/admin 角色 + CSRF 校验）
	mux.Handle("POST /api/search", requireViewerOrAdminWrite(api.handleSearch))
	mux.Handle("POST /api/search/logsql", requireViewerOrAdminWrite(api.handleSearchLogsQL))
	mux.Handle("POST /api/search/export", requireViewerOrAdminWrite(api.handleSearchExport))
	mux.Handle("POST /api/search/facets", requireViewerOrAdminWrite(api.handleSearchFacets))
	mux.Handle("POST /api/search/histogram", requireViewerOrAdminWrite(api.handleSearchHistogram))
	mux.Handle("POST /api/methods/ranking", requireViewerOrAdminWrite(api.handleMethodRanking))
	mux.Handle("POST /api/analytics/data-quality", requireViewerOrAdminWrite(api.handleDataQuality))

	// 链路追踪瀑布图与完整性分析只读接口（强制认证 + viewer/admin 角色）
	mux.Handle("GET /api/traces/{traceId}", requireViewerOrAdminRead(api.handleGetTrace))
	mux.Handle("GET /api/traces/{$}", requireViewerOrAdminRead(api.handleGetTrace))

	// 存储用量与保留策略只读接口（强制认证 + viewer/admin 角色；严禁注册任何删除、清理或修改保留期的写路由）
	mux.Handle("GET /api/storage/overview", requireViewerOrAdminRead(api.handleStorageOverview))

	// 已保存查询接口（按当前认证用户严格隔离，写接口强制 CSRF 校验）
	mux.Handle("GET /api/saved-queries", requireViewerOrAdminRead(api.handleListSavedQueries))
	mux.Handle("POST /api/saved-queries", requireViewerOrAdminWrite(api.handleCreateSavedQuery))
	mux.Handle("DELETE /api/saved-queries/{id}", requireViewerOrAdminWrite(api.handleDeleteSavedQuery))

	// 告警规则与告警历史接口（viewer/admin 只读，admin 具备增删改/启停/测试写权限并强制 CSRF 校验）
	mux.Handle("GET /api/alerts/rules", requireViewerOrAdminRead(api.handleListAlertRules))
	mux.Handle("POST /api/alerts/rules", requireAdminWrite(api.handleCreateAlertRule))
	mux.Handle("PUT /api/alerts/rules/{id}", requireAdminWrite(api.handleUpdateAlertRule))
	mux.Handle("PATCH /api/alerts/rules/{id}", requireAdminWrite(api.handleUpdateAlertRule))
	mux.Handle("DELETE /api/alerts/rules/{id}", requireAdminWrite(api.handleDeleteAlertRule))
	mux.Handle("POST /api/alerts/rules/{id}/toggle", requireAdminWrite(api.handleToggleAlertRule))
	mux.Handle("POST /api/alerts/rules/{id}/test", requireAdminWrite(api.handleTestAlertRule))
	mux.Handle("GET /api/alerts/history", requireViewerOrAdminRead(api.handleListAlertHistory))

	// 管理员专属接口（强制认证 + admin 角色，写接口附加 CSRF 校验）
	mux.Handle("GET /api/admin/users", requireAdminRead(api.handleAdminListUsers))
	mux.Handle("POST /api/admin/users", requireAdminWrite(api.handleAdminCreateUser))
	mux.Handle("PATCH /api/admin/users/{id}/status", requireAdminWrite(api.handleAdminUpdateUserStatus))
	mux.Handle("POST /api/admin/users/{id}/reset-password", requireAdminWrite(api.handleAdminResetPassword))
	mux.Handle("DELETE /api/admin/users/{id}/sessions", requireAdminWrite(api.handleAdminRevokeUserSessions))
	mux.Handle("GET /api/admin/sessions", requireAdminRead(api.handleAdminListSessions))
	mux.Handle("DELETE /api/admin/sessions/{id}", requireAdminWrite(api.handleAdminRevokeSession))
	mux.Handle("GET /api/admin/audit-logs", requireAdminRead(api.handleAdminListAuditLogs))

	// 其他所有未知 /api/* 路由同样要求认证：未认证返回 401，已认证返回 JSON 404，避免回退到 index.html。
	mux.Handle("/api/", api.authMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeAPIError(w, http.StatusNotFound, "not_found", "api endpoint not found")
	})))

	mux.Handle("/", newSPAHandler(webFS, logger))

	return requestLoggerMiddleware(logger, cfg.Env, mux)
}

func newSPAHandler(webFS fs.FS, logger *slog.Logger) http.Handler {
	var distFS fs.FS
	if webFS != nil {
		if sub, err := fs.Sub(webFS, "dist"); err == nil {
			distFS = sub
		} else {
			distFS = webFS
		}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}

		if distFS == nil || !fileExists(distFS, "index.html") {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`<!doctype html><html lang="en"><head><meta charset="utf-8"><title>LogLens</title></head><body><h1>LogLens backend is running</h1><p>Frontend assets are not built yet. Run <code>make build</code> or <code>cd web &amp;&amp; npm run build</code>.</p></body></html>`))
			return
		}

		cleaned := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if cleaned == "" {
			cleaned = "index.html"
		}

		if fileExists(distFS, cleaned) {
			http.FileServer(http.FS(distFS)).ServeHTTP(w, r)
			return
		}

		// 客户端 SPA 路由回退到 index.html
		indexBytes, err := fs.ReadFile(distFS, "index.html")
		if err != nil {
			logger.Error("failed to read embedded index.html", "error", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(indexBytes)
	})
}

func fileExists(fsys fs.FS, name string) bool {
	if name == "" || name == "." {
		return false
	}
	info, err := fs.Stat(fsys, name)
	if err != nil {
		return false
	}
	return !info.IsDir()
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeAPIError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorResponse{
		Error: message,
		Code:  code,
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func requestLoggerMiddleware(logger *slog.Logger, env string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		logger.Debug("http request",
			"env", env,
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}
