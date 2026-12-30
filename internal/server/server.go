package server

import (
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/guanjiall/LogLens/internal/config"
	"github.com/guanjiall/LogLens/internal/store"
	"github.com/guanjiall/LogLens/internal/victorialogs"
)

// Version 在构建时通过 -ldflags 注入。
var Version = "0.1.0-dev"

// Dependencies 向 HTTP 处理器注入可选的后端客户端与存储依赖。
type Dependencies struct {
	VictoriaLogs *victorialogs.Client
	Store        *store.Store
	Now          func() time.Time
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

	api := &apiHandler{
		vl:                vlClient,
		store:             deps.Store,
		logger:            logger,
		nowFn:             deps.Now,
		trustProxyHeaders: cfg.TrustProxyHeaders,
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

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", healthHandler)
	mux.HandleFunc("GET /api/health", healthHandler)

	mux.HandleFunc("POST /api/search", api.handleSearch)
	mux.HandleFunc("POST /api/search/facets", api.handleSearchFacets)
	mux.HandleFunc("POST /api/search/histogram", api.handleSearchHistogram)
	mux.HandleFunc("POST /api/methods/ranking", api.handleMethodRanking)

	// 为后续 PR 4-6 的接口预留 /api/* 命名空间，避免未知 API 路由回退到 index.html。
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeAPIError(w, http.StatusNotFound, "not_found", "api endpoint not found")
	})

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
