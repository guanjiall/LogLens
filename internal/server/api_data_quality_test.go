package server

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/guanjiall/LogLens/internal/config"
	"github.com/guanjiall/LogLens/internal/store"
	"github.com/guanjiall/LogLens/internal/victorialogs"
)

func TestDataQualityAPI_AuthAndRBAC(t *testing.T) {
	vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"service.name":"order-service","deployment.environment.name":"prod","total_logs":"100","last_log_time":"2026-06-15T11:55:00Z","error_logs":"2","missing_controller_count":"5","missing_trace_id_count":"1"}` + "\n"))
	}))
	defer vlSrv.Close()

	dbPath := filepath.Join(t.TempDir(), "data-quality-rbac.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open(): %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	cfg := config.Config{
		Addr:                 ":8080",
		VictoriaLogsURL:      vlSrv.URL,
		SQLitePath:           dbPath,
		LogLevel:             "info",
		Env:                  "test",
		QueryTimeout:         2 * time.Second,
		MaxConcurrentQueries: 8,
		SessionTTL:           24 * time.Hour,
		CookieSecure:         "auto",
	}

	h := NewHandlerWithDeps(cfg, fstest.MapFS{}, testLogger(), Dependencies{
		VictoriaLogs: victorialogs.NewClient(victorialogs.Options{
			BaseURL:              vlSrv.URL,
			QueryTimeout:         2 * time.Second,
			MaxConcurrentQueries: 8,
		}),
		Store:             st,
		Now:               func() time.Time { return fixedNow },
		DisableLoginDelay: true,
	})

	t.Run("unauthenticated request returns 401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/analytics/data-quality", strings.NewReader(`{}`))
		req.Header.Set("Origin", "http://"+req.Host)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated status = %d, want 401; body = %s", rec.Code, rec.Body.String())
		}
	})

	for _, tc := range []struct {
		name     string
		username string
		token    string
	}{
		{name: "viewer succeeds with 200", username: store.DefaultLocalViewer, token: "dq-viewer-token"},
		{name: "admin succeeds with 200", username: store.DefaultLocalAdmin, token: "dq-admin-token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u, err := st.GetUserByUsername(context.Background(), tc.username)
			if err != nil || u == nil {
				t.Fatalf("GetUserByUsername(%q): %v", tc.username, err)
			}
			if err := st.CreateSession(context.Background(), u.ID, HashSessionToken(tc.token), fixedNow, fixedNow.Add(24*time.Hour)); err != nil {
				t.Fatalf("CreateSession: %v", err)
			}

			req := httptest.NewRequest(http.MethodPost, "/api/analytics/data-quality", strings.NewReader(`{"preset":"24h"}`))
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: tc.token})
			req.Header.Set("Origin", "http://"+req.Host)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("%s status = %d, want 200; body = %s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestDataQualityAPI_AggregationHealthAndEscaping(t *testing.T) {
	var capturedQuery string
	vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/select/logsql/query" {
			t.Errorf("path = %q, want /select/logsql/query", r.URL.Path)
		}
		_ = r.ParseForm()
		capturedQuery = r.FormValue("query")
		w.WriteHeader(http.StatusOK)
		// 模拟三个不同健康状态的服务：
		// 1) order-service (healthy): 最近 5 分钟有日志，错误率 2%，字段缺失率均 < 20%
		// 2) payment-service (warning): 最近 2 分钟有日志，错误率 10%，app.controller 缺失率 30%
		// 3) legacy-worker (stale): 最近日志在 3 小时前，trace_id 缺失率 50%
		// 4) zero-service (边界测试): total_logs=0，验证除零保护
		_, _ = w.Write([]byte(
			`{"service.name":"order-service","deployment.environment.name":"prod","total_logs":"200","last_log_time":"2026-06-15T11:55:00Z","error_logs":"4","missing_controller_count":"10","missing_trace_id_count":"2"}` + "\n" +
				`{"service.name":"payment-service","deployment.environment.name":"prod","total_logs":"100","last_log_time":"2026-06-15T11:58:00Z","error_logs":"10","missing_controller_count":"30","missing_trace_id_count":"5"}` + "\n" +
				`{"service.name":"legacy-worker","deployment.environment.name":"prod","total_logs":"50","last_log_time":"2026-06-15T09:00:00Z","error_logs":"0","missing_controller_count":"0","missing_trace_id_count":"25"}` + "\n" +
				`{"service.name":"zero-service","deployment.environment.name":"prod","total_logs":"0","last_log_time":"","error_logs":"0","missing_controller_count":"0","missing_trace_id_count":"0"}` + "\n",
		))
	}))
	defer vlSrv.Close()

	h, _ := newTestHandler(t, vlSrv.URL, 2*time.Second, 8)
	body := `{
		"preset": "6h",
		"env": "prod",
		"service": "order-service\" | drop"
	}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/analytics/data-quality", strings.NewReader(body)))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	// 验证预设时间窗口（fixedNow=2026-06-15T12:00:00Z 往前 6h）与安全转义
	for _, want := range []string{
		`_time:[2026-06-15T06:00:00Z, 2026-06-15T12:00:00Z]`,
		`deployment.environment.name:="prod"`,
		`service.name:="order-service\" | drop"`,
		`| stats by (service.name, deployment.environment.name)`,
	} {
		if !strings.Contains(capturedQuery, want) {
			t.Errorf("captured query %q missing %q", capturedQuery, want)
		}
	}

	var resp DataQualityResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal DataQualityResponse: %v", err)
	}

	if len(resp.Items) != 4 {
		t.Fatalf("len(items) = %d, want 4", len(resp.Items))
	}

	// 校验排序：stale 在前，其次 warning，最后 healthy
	if resp.Items[0].HealthStatus != ServiceHealthStale || resp.Items[1].HealthStatus != ServiceHealthStale {
		t.Errorf("expected stale services first, got %+v", resp.Items)
	}
	if resp.Items[2].ServiceName != "payment-service" || resp.Items[2].HealthStatus != ServiceHealthWarning {
		t.Errorf("expected payment-service as warning at index 2, got %+v", resp.Items[2])
	}
	if resp.Items[3].ServiceName != "order-service" || resp.Items[3].HealthStatus != ServiceHealthHealthy {
		t.Errorf("expected order-service as healthy at index 3, got %+v", resp.Items[3])
	}

	// 校验 payment-service 各项比率与原因
	pay := resp.Items[2]
	if pay.TotalLogs != 100 || pay.ErrorLogs != 10 || math.Abs(pay.ErrorRate-0.10) > 1e-9 {
		t.Errorf("payment-service error metrics mismatch: %+v", pay)
	}
	if pay.MissingControllerCount != 30 || math.Abs(pay.MissingControllerRate-0.30) > 1e-9 {
		t.Errorf("payment-service missing controller mismatch: %+v", pay)
	}
	if pay.MissingTraceIDCount != 5 || math.Abs(pay.MissingTraceIDRate-0.05) > 1e-9 {
		t.Errorf("payment-service missing trace_id mismatch: %+v", pay)
	}
	if pay.SecondsSinceLastLog != 120 {
		t.Errorf("payment-service seconds_since_last_log = %d, want 120", pay.SecondsSinceLastLog)
	}

	// 校验 zero-service 除零安全
	var zeroItem DataQualityServiceItem
	for _, it := range resp.Items {
		if it.ServiceName == "zero-service" {
			zeroItem = it
		}
	}
	if zeroItem.ErrorRate != 0 || zeroItem.MissingControllerRate != 0 || zeroItem.MissingTraceIDRate != 0 {
		t.Errorf("zero-service rates must be 0, got %+v", zeroItem)
	}
	if zeroItem.SecondsSinceLastLog != -1 {
		t.Errorf("zero-service seconds_since_last_log = %d, want -1", zeroItem.SecondsSinceLastLog)
	}

	// 校验全局汇总：active=3（不含 total_logs=0），total=350, error=14 (4%), missing_ctrl=40, missing_trace=32
	if resp.Summary.ActiveServices != 3 || resp.Summary.HealthyServices != 1 || resp.Summary.WarningServices != 1 || resp.Summary.StaleServices != 2 {
		t.Errorf("summary service counts mismatch: %+v", resp.Summary)
	}
	if resp.Summary.TotalLogs != 350 || resp.Summary.ErrorLogs != 14 || resp.Summary.MissingControllerCount != 40 || resp.Summary.MissingTraceIDCount != 32 {
		t.Errorf("summary log counts mismatch: %+v", resp.Summary)
	}
	if math.Abs(resp.Summary.ErrorRate-14.0/350.0) > 1e-9 {
		t.Errorf("summary error_rate = %v, want %v", resp.Summary.ErrorRate, 14.0/350.0)
	}
	if math.Abs(resp.Summary.MissingControllerRate-40.0/350.0) > 1e-9 {
		t.Errorf("summary missing_controller_rate = %v, want %v", resp.Summary.MissingControllerRate, 40.0/350.0)
	}
	if math.Abs(resp.Summary.MissingTraceIDRate-32.0/350.0) > 1e-9 {
		t.Errorf("summary missing_trace_id_rate = %v, want %v", resp.Summary.MissingTraceIDRate, 32.0/350.0)
	}
}

func TestDataQualityAPI_EmptyResultAndErrorMappings(t *testing.T) {
	t.Run("empty VictoriaLogs response returns non-nil items array and zero rates", func(t *testing.T) {
		vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer vlSrv.Close()

		h, _ := newTestHandler(t, vlSrv.URL, 2*time.Second, 8)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/analytics/data-quality", strings.NewReader(`{}`)))

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"items":[]`) {
			t.Errorf("expected \"items\":[] in JSON, got %s", rec.Body.String())
		}
		var resp DataQualityResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if resp.Summary.TotalLogs != 0 || resp.Summary.ErrorRate != 0 || resp.Summary.ActiveServices != 0 {
			t.Errorf("unexpected empty summary: %+v", resp.Summary)
		}
	})

	t.Run("400 on invalid inputs", func(t *testing.T) {
		vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer vlSrv.Close()

		h, _ := newTestHandler(t, vlSrv.URL, 2*time.Second, 8)
		invalidBodies := []string{
			`{"preset":"99d"}`,
			`{"start":"2026-06-15T12:00:00Z","end":"2026-06-14T12:00:00Z"}`,
			`{"start":"2026-05-01T00:00:00Z","end":"2026-06-15T00:00:00Z"}`,
			`{"env":"prod","environment":"staging"}`,
			`{"service":"bad\n| drop"}`,
			`{"unknown_field":true}`,
		}
		for _, body := range invalidBodies {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/analytics/data-quality", strings.NewReader(body)))
			if rec.Code != http.StatusBadRequest {
				t.Errorf("body %s: status = %d, want 400", body, rec.Code)
			}
		}
	})

	t.Run("maps 504 timeout, 503 unavailable, 429 concurrency limit, and 400 invalid query", func(t *testing.T) {
		// 504 超时
		slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-time.After(300 * time.Millisecond):
				w.WriteHeader(http.StatusOK)
			case <-r.Context().Done():
			}
		}))
		hSlow, _ := newTestHandler(t, slowSrv.URL, 40*time.Millisecond, 4)
		recTimeout := httptest.NewRecorder()
		hSlow.ServeHTTP(recTimeout, httptest.NewRequest(http.MethodPost, "/api/analytics/data-quality", strings.NewReader(`{}`)))
		slowSrv.Close()
		if recTimeout.Code != http.StatusGatewayTimeout {
			t.Fatalf("timeout status = %d, want 504", recTimeout.Code)
		}

		// 503 不可用
		deadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		deadURL := deadSrv.URL
		deadSrv.Close()
		hDead, _ := newTestHandler(t, deadURL, time.Second, 4)
		recUnavail := httptest.NewRecorder()
		hDead.ServeHTTP(recUnavail, httptest.NewRequest(http.MethodPost, "/api/analytics/data-quality", strings.NewReader(`{}`)))
		if recUnavail.Code != http.StatusServiceUnavailable {
			t.Fatalf("unavailable status = %d, want 503", recUnavail.Code)
		}

		// 400 上游语法拒绝
		badQuerySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`invalid stats expression`))
		}))
		hBad, _ := newTestHandler(t, badQuerySrv.URL, time.Second, 4)
		recBad := httptest.NewRecorder()
		hBad.ServeHTTP(recBad, httptest.NewRequest(http.MethodPost, "/api/analytics/data-quality", strings.NewReader(`{}`)))
		badQuerySrv.Close()
		if recBad.Code != http.StatusBadRequest {
			t.Fatalf("upstream 400 status = %d, want 400", recBad.Code)
		}

		// 429 并发上限
		started := make(chan struct{})
		release := make(chan struct{})
		concSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(started)
			<-release
			w.WriteHeader(http.StatusOK)
		}))
		hConc, _ := newTestHandler(t, concSrv.URL, 2*time.Second, 1)

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec1 := httptest.NewRecorder()
			hConc.ServeHTTP(rec1, httptest.NewRequest(http.MethodPost, "/api/analytics/data-quality", strings.NewReader(`{}`)))
		}()

		<-started
		rec2 := httptest.NewRecorder()
		hConc.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/api/analytics/data-quality", strings.NewReader(`{}`)))
		close(release)
		wg.Wait()
		concSrv.Close()

		if rec2.Code != http.StatusTooManyRequests {
			t.Fatalf("concurrency status = %d, want 429; body = %s", rec2.Code, rec2.Body.String())
		}
	})
}
