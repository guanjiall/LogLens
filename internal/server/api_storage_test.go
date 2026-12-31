package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/guanjiall/LogLens/internal/config"
	"github.com/guanjiall/LogLens/internal/store"
	"github.com/guanjiall/LogLens/internal/victorialogs"
)

func setupStorageTestServer(t *testing.T, vlHandler http.HandlerFunc, cfgOverride func(*config.Config)) (http.Handler, *store.Store, time.Time, string) {
	t.Helper()
	vlSrv := httptest.NewServer(vlHandler)
	t.Cleanup(vlSrv.Close)

	dbPath := filepath.Join(t.TempDir(), "storage-overview.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open(): %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	fixedNow := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	cfg := config.Config{
		Addr:                      ":8080",
		VictoriaLogsURL:           vlSrv.URL,
		SQLitePath:                dbPath,
		LogLevel:                  "info",
		Env:                       "test",
		QueryTimeout:              2 * time.Second,
		MaxConcurrentQueries:      8,
		SessionTTL:                24 * time.Hour,
		CookieSecure:              "auto",
		RetentionPeriod:           "14d",
		RetentionPeriodConfigured: true,
		StorageWarnBytes:          8 * 1024 * 1024 * 1024,
		StorageCapacityBytes:      10 * 1024 * 1024 * 1024,
	}
	if cfgOverride != nil {
		cfgOverride(&cfg)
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
	return h, st, fixedNow, vlSrv.URL
}

func issueStorageTestSession(t *testing.T, st *store.Store, username, token string, now time.Time) *http.Cookie {
	t.Helper()
	u, err := st.GetUserByUsername(context.Background(), username)
	if err != nil || u == nil {
		t.Fatalf("GetUserByUsername(%q): %v", username, err)
	}
	if err := st.CreateSession(context.Background(), u.ID, HashSessionToken(token), now, now.Add(24*time.Hour)); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return &http.Cookie{Name: sessionCookieName, Value: token}
}

func defaultSyntheticVLStorageHandler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/metrics" {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		_, _ = w.Write([]byte(`
vl_data_size_bytes{type="storage/partitions",path="/secret-internal-disk/vl"} 3221225472
vl_data_size_bytes{type="storage/indexdb",host="vl-internal-node-01:9428"} 1073741824
vl_free_disk_space_bytes{path="/secret-internal-disk/vl"} 21474836480
`))
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	q := r.FormValue("query")
	switch {
	case strings.Contains(q, "earliest_log_time"):
		_, _ = w.Write([]byte(`{"total_logs":"1000","earliest_log_time":"2026-12-17T01:02:03Z","latest_log_time":"2026-12-30T11:59:59Z"}` + "\n"))
	case strings.Contains(q, "stats by (service.name)"):
		_, _ = w.Write([]byte(`{"service.name":"order-service","log_count":"600"}` + "\n" +
			`{"service.name":"payment-service","log_count":"300"}` + "\n" +
			`{"service.name":"gateway-service","log_count":"100"}` + "\n"))
	case strings.Contains(q, "stats by (_time:1d)"):
		_, _ = w.Write([]byte(`{"_time":"2026-12-29T00:00:00Z","log_count":"700"}` + "\n" +
			`{"_time":"2026-12-28T00:00:00Z","log_count":"300"}` + "\n"))
	default:
		http.Error(w, "unexpected query", http.StatusBadRequest)
	}
}

func TestStorageOverviewAPI_AuthRBACAndReadOnlySecurity(t *testing.T) {
	h, st, fixedNow, vlURL := setupStorageTestServer(t, defaultSyntheticVLStorageHandler, nil)

	t.Run("unauthenticated request returns 401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/storage/overview", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body = %s", rec.Code, rec.Body.String())
		}
	})

	viewerCookie := issueStorageTestSession(t, st, store.DefaultLocalViewer, "storage-viewer-tok", fixedNow)
	adminCookie := issueStorageTestSession(t, st, store.DefaultLocalAdmin, "storage-admin-tok", fixedNow)

	for _, tc := range []struct {
		name   string
		cookie *http.Cookie
	}{
		{name: "viewer read access returns 200", cookie: viewerCookie},
		{name: "admin read access returns 200", cookie: adminCookie},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/storage/overview?window=14d", nil)
			req.AddCookie(tc.cookie)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
			}

			// 严格校验响应体中绝不泄露 VictoriaLogs 内部 URL、主机名、磁盘路径或凭证
			rawBody := rec.Body.String()
			for _, forbidden := range []string{
				vlURL,
				"127.0.0.1:",
				"vl-internal-node-01",
				"secret-internal-disk",
				"LOGLENS_VICTORIALOGS_URL",
				"vl_data_size_bytes",
			} {
				if strings.Contains(rawBody, forbidden) {
					t.Errorf("response body leaked internal detail %q: %s", forbidden, rawBody)
				}
			}
		})
	}

	t.Run("write operations for delete/cleanup/retention do not exist", func(t *testing.T) {
		writeCases := []struct {
			method string
			path   string
		}{
			{http.MethodPost, "/api/storage/overview"},
			{http.MethodPut, "/api/storage/overview"},
			{http.MethodPatch, "/api/storage/overview"},
			{http.MethodDelete, "/api/storage/overview"},
			{http.MethodPost, "/api/storage/cleanup"},
			{http.MethodDelete, "/api/storage/logs"},
			{http.MethodPut, "/api/storage/retention"},
			{http.MethodPatch, "/api/storage/retention"},
		}
		for _, tc := range writeCases {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`))
			req.AddCookie(adminCookie)
			req.Header.Set("Origin", "http://"+req.Host)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s status = %d, want 404 or 405", tc.method, tc.path, rec.Code)
			}
		}
	})
}

func TestStorageOverviewAPI_AggregationAndMetrics(t *testing.T) {
	h, st, fixedNow, _ := setupStorageTestServer(t, defaultSyntheticVLStorageHandler, nil)
	cookie := issueStorageTestSession(t, st, store.DefaultLocalViewer, "storage-agg-tok", fixedNow)

	req := httptest.NewRequest(http.MethodGet, "/api/storage/overview?window=7d", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	var resp StorageOverviewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}

	if resp.Window != "7d" {
		t.Errorf("window = %q, want 7d", resp.Window)
	}
	if !resp.Summary.StorageMeasured || resp.Summary.StorageSource != StorageSourceMetrics {
		t.Errorf("unexpected storage source: measured=%v source=%q", resp.Summary.StorageMeasured, resp.Summary.StorageSource)
	}
	wantBytes := int64(3221225472 + 1073741824) // 4 GiB
	if resp.Summary.TotalStorageBytes != wantBytes {
		t.Errorf("TotalStorageBytes = %d, want %d", resp.Summary.TotalStorageBytes, wantBytes)
	}
	if resp.Summary.FreeDiskSpaceBytes == nil || *resp.Summary.FreeDiskSpaceBytes != 21474836480 {
		t.Errorf("unexpected FreeDiskSpaceBytes: %v", resp.Summary.FreeDiskSpaceBytes)
	}
	if resp.Summary.TotalLogs != 1000 {
		t.Errorf("TotalLogs = %d, want 1000", resp.Summary.TotalLogs)
	}
	if resp.Summary.EarliestLogTime != "2026-12-17T01:02:03Z" || resp.Summary.LatestLogTime != "2026-12-30T11:59:59Z" {
		t.Errorf("unexpected time bounds: earliest=%q latest=%q", resp.Summary.EarliestLogTime, resp.Summary.LatestLogTime)
	}
	if resp.Summary.RetentionPeriod != "14d" || resp.Summary.RetentionSource != "env" {
		t.Errorf("unexpected retention info: period=%q source=%q", resp.Summary.RetentionPeriod, resp.Summary.RetentionSource)
	}

	// 验证按服务占比与降序排列
	if len(resp.ByService) != 3 {
		t.Fatalf("len(ByService) = %d, want 3", len(resp.ByService))
	}
	if resp.ByService[0].ServiceName != "order-service" || resp.ByService[0].SharePercent != 60 {
		t.Errorf("ByService[0] = %+v, want order-service 60%%", resp.ByService[0])
	}
	if resp.ByService[1].ServiceName != "payment-service" || resp.ByService[1].SharePercent != 30 {
		t.Errorf("ByService[1] = %+v, want payment-service 30%%", resp.ByService[1])
	}
	if resp.ByService[2].ServiceName != "gateway-service" || resp.ByService[2].SharePercent != 10 {
		t.Errorf("ByService[2] = %+v, want gateway-service 10%%", resp.ByService[2])
	}

	// 验证按天趋势按日期升序排列
	if len(resp.ByDay) != 2 {
		t.Fatalf("len(ByDay) = %d, want 2", len(resp.ByDay))
	}
	if resp.ByDay[0].Date != "2026-12-28" || resp.ByDay[0].LogCount != 300 || resp.ByDay[0].SharePercent != 30 {
		t.Errorf("ByDay[0] = %+v, want 2026-12-28 count=300 share=30", resp.ByDay[0])
	}
	if resp.ByDay[1].Date != "2026-12-29" || resp.ByDay[1].LogCount != 700 || resp.ByDay[1].SharePercent != 70 {
		t.Errorf("ByDay[1] = %+v, want 2026-12-29 count=700 share=70", resp.ByDay[1])
	}

	// 4 GiB / 10 GiB = 40% -> healthy
	if resp.CapacityAlert.Level != StorageAlertLevelHealthy {
		t.Errorf("CapacityAlert.Level = %q, want healthy", resp.CapacityAlert.Level)
	}
	if resp.CapacityAlert.UsagePercent == nil || *resp.CapacityAlert.UsagePercent != 40 {
		t.Errorf("UsagePercent = %v, want 40", resp.CapacityAlert.UsagePercent)
	}
}

func TestStorageOverviewAPI_EmptyResultsAndMetricsFallback(t *testing.T) {
	vlHandler := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/metrics" {
			// 模拟 /metrics 不可用，验证优雅降级且不阻断接口
			http.Error(w, "metrics disabled", http.StatusServiceUnavailable)
			return
		}
		// 所有 LogsQL 查询均返回空结果
		w.WriteHeader(http.StatusOK)
	}

	h, st, fixedNow, _ := setupStorageTestServer(t, vlHandler, nil)
	cookie := issueStorageTestSession(t, st, store.DefaultLocalViewer, "storage-empty-tok", fixedNow)

	req := httptest.NewRequest(http.MethodGet, "/api/storage/overview", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	raw := rec.Body.String()
	if !strings.Contains(raw, `"by_service":[]`) {
		t.Errorf("expected non-nil empty JSON array for by_service, got: %s", raw)
	}
	if !strings.Contains(raw, `"by_day":[]`) {
		t.Errorf("expected non-nil empty JSON array for by_day, got: %s", raw)
	}

	var resp StorageOverviewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if resp.Summary.StorageMeasured || resp.Summary.StorageSource != StorageSourceEstimated {
		t.Errorf("expected estimated fallback, got measured=%v source=%q", resp.Summary.StorageMeasured, resp.Summary.StorageSource)
	}
	if resp.Summary.TotalLogs != 0 || resp.Summary.TotalStorageBytes != 0 {
		t.Errorf("expected zero totals, got logs=%d bytes=%d", resp.Summary.TotalLogs, resp.Summary.TotalStorageBytes)
	}
	if resp.CapacityAlert.Level != StorageAlertLevelInfo {
		t.Errorf("CapacityAlert.Level = %q, want info when metrics unavailable", resp.CapacityAlert.Level)
	}
}

func TestEvaluateStorageCapacityAlertLevels(t *testing.T) {
	capBytes := int64(10 * 1024 * 1024 * 1024)
	warnBytes := int64(8 * 1024 * 1024 * 1024)

	healthy := evaluateStorageCapacityAlert(3*1024*1024*1024, true, warnBytes, capBytes)
	if healthy.Level != StorageAlertLevelHealthy {
		t.Errorf("healthy level = %q, want healthy", healthy.Level)
	}

	warning := evaluateStorageCapacityAlert(8*1024*1024*1024+512, true, warnBytes, capBytes)
	if warning.Level != StorageAlertLevelWarning {
		t.Errorf("warning level = %q, want warning", warning.Level)
	}

	critical := evaluateStorageCapacityAlert(96*capBytes/100, true, warnBytes, capBytes)
	if critical.Level != StorageAlertLevelCritical {
		t.Errorf("critical level = %q, want critical", critical.Level)
	}

	infoUnmeasured := evaluateStorageCapacityAlert(1024, false, warnBytes, capBytes)
	if infoUnmeasured.Level != StorageAlertLevelInfo {
		t.Errorf("unmeasured info level = %q, want info", infoUnmeasured.Level)
	}

	infoNoThreshold := evaluateStorageCapacityAlert(1024, true, 0, 0)
	if infoNoThreshold.Level != StorageAlertLevelInfo {
		t.Errorf("no-threshold info level = %q, want info", infoNoThreshold.Level)
	}
}

func TestStorageOverviewAPI_UpstreamErrorMappingAndWindowValidation(t *testing.T) {
	t.Run("rejects invalid window with 400", func(t *testing.T) {
		h, st, fixedNow, _ := setupStorageTestServer(t, defaultSyntheticVLStorageHandler, nil)
		cookie := issueStorageTestSession(t, st, store.DefaultLocalViewer, "storage-win-tok", fixedNow)

		req := httptest.NewRequest(http.MethodGet, "/api/storage/overview?window=90d", nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
		}
	})

	errorCases := []struct {
		name           string
		upstreamStatus int
		wantStatus     int
	}{
		{name: "maps 503 unavailable", upstreamStatus: http.StatusServiceUnavailable, wantStatus: http.StatusServiceUnavailable},
		{name: "maps 504 timeout", upstreamStatus: http.StatusGatewayTimeout, wantStatus: http.StatusGatewayTimeout},
		{name: "maps 429 too many requests", upstreamStatus: http.StatusTooManyRequests, wantStatus: http.StatusTooManyRequests},
		{name: "maps 400 invalid query", upstreamStatus: http.StatusBadRequest, wantStatus: http.StatusBadRequest},
	}

	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			h, st, fixedNow, _ := setupStorageTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/metrics" {
					w.WriteHeader(http.StatusOK)
					return
				}
				http.Error(w, "upstream error", tc.upstreamStatus)
			}, nil)
			cookie := issueStorageTestSession(t, st, store.DefaultLocalViewer, "storage-err-tok", fixedNow)

			req := httptest.NewRequest(http.MethodGet, "/api/storage/overview?window=14d", nil)
			req.AddCookie(cookie)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body = %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
}
