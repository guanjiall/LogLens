package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/guanjiall/LogLens/internal/config"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestHealthzEndpoint(t *testing.T) {
	cfg := config.Config{
		Addr:            ":8080",
		VictoriaLogsURL: "http://victorialogs:9428",
		SQLitePath:      ":memory:",
		LogLevel:        "info",
		Env:             "test",
	}

	h := NewHandler(cfg, fstest.MapFS{}, testLogger())
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz status = %d, want %d", rec.Code, http.StatusOK)
	}

	var payload healthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode /healthz JSON: %v", err)
	}
	if payload.Status != "ok" || payload.Service != "loglens" {
		t.Errorf("unexpected health payload: %+v", payload)
	}
}

func TestAPIHealthEndpoint(t *testing.T) {
	cfg := config.Config{
		Addr:            ":8080",
		VictoriaLogsURL: "http://victorialogs:9428",
		SQLitePath:      ":memory:",
		LogLevel:        "info",
		Env:             "staging",
	}

	h := NewHandler(cfg, fstest.MapFS{}, testLogger())
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/health status = %d, want %d", rec.Code, http.StatusOK)
	}

	var payload healthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode /api/health JSON: %v", err)
	}
	if payload.Status != "ok" || payload.Service != "loglens" || payload.Env != "staging" || payload.Version == "" {
		t.Errorf("unexpected /api/health payload: %+v", payload)
	}
}

func TestEmbeddedSPAServingAndFallback(t *testing.T) {
	mockFS := fstest.MapFS{
		"dist/index.html":        &fstest.MapFile{Data: []byte("<!doctype html><html><body>LogLens SPA</body></html>")},
		"dist/assets/app.js":     &fstest.MapFile{Data: []byte("console.log('loglens');")},
		"dist/assets/styles.css": &fstest.MapFile{Data: []byte("body { color: #fff; }")},
	}

	cfg := config.Config{Env: "test"}
	h := NewHandler(cfg, mockFS, testLogger())

	t.Run("serves root index.html", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET / status = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "LogLens SPA") {
			t.Errorf("GET / body = %q, expected embedded index.html", rec.Body.String())
		}
	})

	t.Run("serves static asset", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/assets/app.js", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET /assets/app.js status = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "console.log('loglens')") {
			t.Errorf("unexpected asset body: %q", rec.Body.String())
		}
	})

	t.Run("client-side route falls back to index.html", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/logs/explore/123", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET /logs/explore/123 status = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "LogLens SPA") {
			t.Errorf("expected SPA fallback index.html, got %q", rec.Body.String())
		}
	})

	t.Run("unknown api route requires authentication and returns JSON 401 when unauthenticated", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/unknown", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("GET /api/v1/unknown status = %d, want 401", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
			t.Errorf("Content-Type = %q, want application/json", ct)
		}
	})
}

func TestUnbuiltFrontendFallback(t *testing.T) {
	emptyDist := fstest.MapFS{
		"dist/.gitkeep": &fstest.MapFile{Data: nil},
	}
	h := NewHandler(config.Config{Env: "test"}, emptyDist, testLogger())

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d when dist/index.html is absent", rec.Code, http.StatusServiceUnavailable)
	}
	if !strings.Contains(rec.Body.String(), "LogLens backend is running") {
		t.Errorf("unexpected fallback body: %q", rec.Body.String())
	}
}
