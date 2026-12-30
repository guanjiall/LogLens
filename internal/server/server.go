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
)

// Version is set at build time via -ldflags.
var Version = "0.1.0-dev"

type healthResponse struct {
	Status  string `json:"status"`
	Service string `json:"service"`
	Version string `json:"version"`
}

type errorResponse struct {
	Error string `json:"error"`
}

// NewHandler constructs the HTTP handler serving /healthz, /api/*, and the embedded SPA.
func NewHandler(cfg config.Config, webFS fs.FS, logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, healthResponse{
			Status:  "ok",
			Service: "loglens",
			Version: Version,
		})
	})

	// Reserve /api/* namespace for upcoming PR 2-6 endpoints instead of falling back to index.html.
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, errorResponse{
			Error: "api endpoint not found",
		})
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

		// Client-side SPA routing fallback to index.html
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
