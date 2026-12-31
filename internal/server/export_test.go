package server

import (
	"context"
	"encoding/csv"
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

// newRawExportTestServer 创建不自动注入 Cookie/Origin 的真实路由处理器，用于严格校验 401/403、角色权限与导出限制。
func newRawExportTestServer(
	t *testing.T,
	vlURL string,
	exportMaxRows int,
	exportMaxBytes int,
) (http.Handler, *store.Store, time.Time) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "loglens-export-test.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open(): %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	cfg := config.Config{
		Addr:                 ":8080",
		VictoriaLogsURL:      vlURL,
		SQLitePath:           dbPath,
		LogLevel:             "info",
		Env:                  "test",
		QueryTimeout:         2 * time.Second,
		MaxConcurrentQueries: 8,
		TrustProxyHeaders:    false,
		SessionTTL:           24 * time.Hour,
		CookieSecure:         "auto",
		ExportMaxRows:        exportMaxRows,
		ExportMaxBytes:       exportMaxBytes,
	}

	handler := NewHandlerWithDeps(cfg, fstest.MapFS{}, testLogger(), Dependencies{
		VictoriaLogs: victorialogs.NewClient(victorialogs.Options{
			BaseURL:              vlURL,
			QueryTimeout:         2 * time.Second,
			MaxConcurrentQueries: 8,
		}),
		Store:             st,
		Now:               func() time.Time { return fixedNow },
		DisableLoginDelay: true,
		ExportMaxRows:     exportMaxRows,
		ExportMaxBytes:    exportMaxBytes,
	})
	return handler, st, fixedNow
}

func createTestSessionCookie(t *testing.T, st *store.Store, username, rawToken string, now time.Time) *http.Cookie {
	t.Helper()
	u, err := st.GetUserByUsername(context.Background(), username)
	if err != nil || u == nil {
		t.Fatalf("GetUserByUsername(%q): user=%+v err=%v", username, u, err)
	}
	if err := st.CreateSession(context.Background(), u.ID, HashSessionToken(rawToken), now, now.Add(24*time.Hour)); err != nil {
		t.Fatalf("CreateSession(%q): %v", username, err)
	}
	return &http.Cookie{Name: sessionCookieName, Value: rawToken}
}

func TestExportAndLogsQL_AuthAndCSRFEnforcement(t *testing.T) {
	vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer vlSrv.Close()

	h, st, now := newRawExportTestServer(t, vlSrv.URL, 100, 1024*1024)
	sessionCookie := createTestSessionCookie(t, st, store.DefaultLocalViewer, "synthetic-export-session-1", now)

	for _, endpoint := range []string{"/api/search/export", "/api/search/logsql"} {
		payload := `{"format":"json"}`
		if endpoint == "/api/search/logsql" {
			payload = `{}`
		}

		// 1. 未认证请求必须返回 401
		reqUnauth := httptest.NewRequest(http.MethodPost, endpoint, strings.NewReader(payload))
		reqUnauth.Header.Set("Content-Type", "application/json")
		recUnauth := httptest.NewRecorder()
		h.ServeHTTP(recUnauth, reqUnauth)
		if recUnauth.Code != http.StatusUnauthorized {
			t.Errorf("%s unauthenticated status = %d, want 401", endpoint, recUnauth.Code)
		}

		// 2. 缺失 Origin/Referer 且缺失 X-CSRF-Token 必须返回 403
		reqNoCSRF := httptest.NewRequest(http.MethodPost, endpoint, strings.NewReader(payload))
		reqNoCSRF.Header.Set("Content-Type", "application/json")
		reqNoCSRF.AddCookie(sessionCookie)
		recNoCSRF := httptest.NewRecorder()
		h.ServeHTTP(recNoCSRF, reqNoCSRF)
		if recNoCSRF.Code != http.StatusForbidden {
			t.Errorf("%s missing CSRF status = %d, want 403", endpoint, recNoCSRF.Code)
		}

		// 3. 携带错误 X-CSRF-Token 必须返回 403
		reqBadCSRF := httptest.NewRequest(http.MethodPost, endpoint, strings.NewReader(payload))
		reqBadCSRF.Header.Set("Content-Type", "application/json")
		reqBadCSRF.Header.Set("Origin", "http://"+reqBadCSRF.Host)
		reqBadCSRF.Header.Set(csrfHeaderName, "wrong-csrf-token")
		reqBadCSRF.AddCookie(sessionCookie)
		reqBadCSRF.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "expected-csrf-token"})
		recBadCSRF := httptest.NewRecorder()
		h.ServeHTTP(recBadCSRF, reqBadCSRF)
		if recBadCSRF.Code != http.StatusForbidden {
			t.Errorf("%s invalid CSRF token status = %d, want 403", endpoint, recBadCSRF.Code)
		}

		// 4. 携带合法会话与匹配的双重提交 CSRF 令牌应成功返回 200
		reqOK := httptest.NewRequest(http.MethodPost, endpoint, strings.NewReader(payload))
		reqOK.Header.Set("Content-Type", "application/json")
		reqOK.Header.Set("Origin", "http://"+reqOK.Host)
		reqOK.Header.Set(csrfHeaderName, "valid-csrf-token")
		reqOK.AddCookie(sessionCookie)
		reqOK.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "valid-csrf-token"})
		recOK := httptest.NewRecorder()
		h.ServeHTTP(recOK, reqOK)
		if recOK.Code != http.StatusOK {
			t.Errorf("%s valid auth+CSRF status = %d, want 200; body=%s", endpoint, recOK.Code, recOK.Body.String())
		}
	}
}

func TestExportAPI_ViewerAndAdminRolesWithAuditLogs(t *testing.T) {
	vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"_time":"2026-06-15T11:30:00Z","_msg":"订单创建成功","severity_text":"INFO","deployment.environment.name":"prod","service.name":"order-service","app.controller":"OrderController","app.handler_method":"createOrder"}` + "\n"))
	}))
	defer vlSrv.Close()

	h, st, now := newRawExportTestServer(t, vlSrv.URL, 100, 1024*1024)
	viewerCookie := createTestSessionCookie(t, st, store.DefaultLocalViewer, "synthetic-viewer-export-tok", now)
	adminCookie := createTestSessionCookie(t, st, store.DefaultLocalAdmin, "synthetic-admin-export-tok", now)

	cases := []struct {
		name     string
		cookie   *http.Cookie
		format   string
		wantUser string
		wantRole string
	}{
		{
			name:     "viewer exports json",
			cookie:   viewerCookie,
			format:   "json",
			wantUser: store.DefaultLocalViewer,
			wantRole: store.RoleViewer,
		},
		{
			name:     "admin exports csv",
			cookie:   adminCookie,
			format:   "csv",
			wantUser: store.DefaultLocalAdmin,
			wantRole: store.RoleAdmin,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"time_range":"24h","service":"order-service","keyword":"订单创建成功","format":"` + tc.format + `"}`
			req := httptest.NewRequest(http.MethodPost, "/api/search/export", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", "http://"+req.Host)
			req.Header.Set(csrfHeaderName, "csrf-role-test")
			req.AddCookie(tc.cookie)
			req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "csrf-role-test"})
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get(headerExportFormat); got != tc.format {
				t.Errorf("X-LogLens-Export-Format = %q, want %q", got, tc.format)
			}
			if got := rec.Header().Get(headerExportRowCount); got != "1" {
				t.Errorf("X-LogLens-Export-Row-Count = %q, want 1", got)
			}
		})
	}

	// 验证 SQLite audit_logs 中记录了真实操作者、角色、格式、导出条数与脱敏筛选摘要
	audits, err := st.ListAuditLogs(context.Background(), 10)
	if err != nil {
		t.Fatalf("ListAuditLogs: %v", err)
	}
	if len(audits) != 2 {
		t.Fatalf("expected 2 export audit logs, got %d", len(audits))
	}

	// ListAuditLogs 按创建时间倒序返回（最新在前）
	if audits[0].Action != "logs.export" || audits[0].Actor != store.DefaultLocalAdmin || audits[0].ActorRole != store.RoleAdmin || audits[0].ResultCount != 1 {
		t.Errorf("unexpected admin audit log: %+v", audits[0])
	}
	if !strings.Contains(audits[0].FilterSummary, "format=csv") || !strings.Contains(audits[0].FilterSummary, "service=order-service") {
		t.Errorf("unexpected admin filter_summary: %q", audits[0].FilterSummary)
	}

	if audits[1].Action != "logs.export" || audits[1].Actor != store.DefaultLocalViewer || audits[1].ActorRole != store.RoleViewer || audits[1].ResultCount != 1 {
		t.Errorf("unexpected viewer audit log: %+v", audits[1])
	}
	if !strings.Contains(audits[1].FilterSummary, "format=json") || !strings.Contains(audits[1].FilterSummary, "订单创建成功") {
		t.Errorf("unexpected viewer filter_summary: %q", audits[1].FilterSummary)
	}
}

func TestExportAPI_InvalidFormatReturns400(t *testing.T) {
	vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer vlSrv.Close()

	h, _ := newTestHandler(t, vlSrv.URL, 2*time.Second, 8)
	for _, invalidFmt := range []string{"", "xml", "xlsx", "parquet"} {
		req := httptest.NewRequest(http.MethodPost, "/api/search/export", strings.NewReader(`{"format":"`+invalidFmt+`"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("format=%q status = %d, want 400; body=%s", invalidFmt, rec.Code, rec.Body.String())
		}
	}
}

func TestExportAPI_MaskingPreservedInJSONAndCSVAndFormulaProtection(t *testing.T) {
	// 构造包含未脱敏敏感字段（Authorization、Cookie、Set-Cookie、X-Api-Token、password、token、secret、phone、cardNo）
	// 以及 CSV 公式注入特征（=、+、-、@、\t、\r）与 RFC 4180 特殊字符（逗号、引号、换行）的合成测试日志。
	syntheticRows := []string{
		`{"_time":"2026-06-15T11:30:00Z","_msg":"=HYPERLINK(\"http://evil.test\",\"订单异常,请检查\")","severity_text":"ERROR","deployment.environment.name":"prod","service.name":"order-service","service.instance.id":"order-pod-1","app.controller":"OrderController","app.controller_class":"com.demo.order.OrderController","app.handler_method":"createOrder","app.handler_signature":"OrderController#createOrder(Req)","http.route":"/api/v1/orders","http.request.method":"POST","http.response.status_code":"500","duration_ms":"450","request_id":"req-mask-1","trace_id":"trace-mask-1","span_id":"span-1","exception.type":"OrderException","exception.message":"+SUM(1,2)","exception.stacktrace":"line1\nline2","code.filepath":"OrderController.java","code.lineno":"88","http.request.path":"/api/v1/orders","http.request.headers.Authorization":"Bearer synthetic-raw-jwt-secret","http.request.headers.Cookie":"session=synthetic-cookie-val","http.request.headers.X-Api-Token":"synthetic-api-token-val","http.request.body.password":"SyntheticPass999","http.request.body.phone":"13800138000","http.request.body.cardNo":"6222021234567890","http.response.headers.Set-Cookie":"sid=synthetic-resp-cookie","http.response.body.secret":"synthetic-resp-secret","http.response.body.token":"synthetic-resp-token","raw_api_token":"synthetic-extra-token","raw_phone":"13912345678"}`,
		`{"_time":"2026-06-15T11:29:00Z","_msg":"-2+3*cmd","severity_text":"WARN","service.name":"payment-service","app.controller":"@PaymentController","app.handler_method":"\tpayOrder","exception.message":"\rInjected"}`,
	}

	vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		for _, row := range syntheticRows {
			_, _ = w.Write([]byte(row + "\n"))
		}
	}))
	defer vlSrv.Close()

	h, _ := newTestHandler(t, vlSrv.URL, 2*time.Second, 8)

	forbiddenLeaks := []string{
		"synthetic-raw-jwt-secret",
		"synthetic-cookie-val",
		"synthetic-api-token-val",
		"SyntheticPass999",
		"13800138000",
		"6222021234567890",
		"synthetic-resp-cookie",
		"synthetic-resp-secret",
		"synthetic-resp-token",
		"synthetic-extra-token",
		"13912345678",
	}

	// 1. JSON 导出校验
	reqJSON := httptest.NewRequest(http.MethodPost, "/api/search/export", strings.NewReader(`{"format":"json"}`))
	reqJSON.Header.Set("Content-Type", "application/json")
	recJSON := httptest.NewRecorder()
	h.ServeHTTP(recJSON, reqJSON)
	if recJSON.Code != http.StatusOK {
		t.Fatalf("JSON export status = %d, body = %s", recJSON.Code, recJSON.Body.String())
	}
	jsonRaw := recJSON.Body.String()
	for _, leak := range forbiddenLeaks {
		if strings.Contains(jsonRaw, leak) {
			t.Errorf("JSON export leaked sensitive value %q", leak)
		}
	}
	var exportedItems []LogItem
	if err := json.Unmarshal(recJSON.Body.Bytes(), &exportedItems); err != nil {
		t.Fatalf("unmarshal exported JSON: %v", err)
	}
	if len(exportedItems) != 2 {
		t.Fatalf("exported JSON items = %d, want 2", len(exportedItems))
	}
	first := exportedItems[0]
	if first.HTTPRequest == nil || first.HTTPRequest.Headers["Authorization"] != redactedBearerValue {
		t.Errorf("Authorization = %q, want %q", first.HTTPRequest.Headers["Authorization"], redactedBearerValue)
	}
	if first.HTTPRequest.Headers["Cookie"] != redactedValue || first.HTTPRequest.Headers["X-Api-Token"] != redactedValue {
		t.Errorf("expected Cookie and X-Api-Token redacted, got %+v", first.HTTPRequest.Headers)
	}
	reqBody, _ := first.HTTPRequest.Body.(map[string]any)
	if reqBody["password"] != redactedValue || reqBody["phone"] != "138****8000" || reqBody["cardNo"] != "6222****7890" {
		t.Errorf("unexpected masked request body: %+v", reqBody)
	}
	if first.HTTPResponse == nil || first.HTTPResponse.Headers["Set-Cookie"] != redactedValue {
		t.Errorf("expected Set-Cookie redacted, got %+v", first.HTTPResponse)
	}
	respBody, _ := first.HTTPResponse.Body.(map[string]any)
	if respBody["secret"] != redactedValue || respBody["token"] != redactedValue {
		t.Errorf("unexpected masked response body: %+v", respBody)
	}
	if first.Extra["raw_api_token"] != redactedValue || first.Extra["raw_phone"] != "139****5678" {
		t.Errorf("unexpected masked extra fields: %+v", first.Extra)
	}

	// 2. CSV 导出校验（含敏感字段脱敏、RFC 4180 转义与公式注入中和）
	reqCSV := httptest.NewRequest(http.MethodPost, "/api/search/export", strings.NewReader(`{"format":"csv"}`))
	reqCSV.Header.Set("Content-Type", "application/json")
	recCSV := httptest.NewRecorder()
	h.ServeHTTP(recCSV, reqCSV)
	if recCSV.Code != http.StatusOK {
		t.Fatalf("CSV export status = %d, body = %s", recCSV.Code, recCSV.Body.String())
	}
	csvRaw := recCSV.Body.String()
	for _, leak := range forbiddenLeaks {
		if strings.Contains(csvRaw, leak) {
			t.Errorf("CSV export leaked sensitive value %q", leak)
		}
	}

	reader := csv.NewReader(strings.NewReader(csvRaw))
	records, err := reader.ReadAll()
	if err != nil {
		t.Fatalf("csv.ReadAll(): %v", err)
	}
	if len(records) != 3 { // 1 表头 + 2 数据行
		t.Fatalf("CSV row count = %d, want 3", len(records))
	}
	colIdx := make(map[string]int, len(records[0]))
	for i, name := range records[0] {
		colIdx[name] = i
	}

	// 验证所有 6 种 CSV 公式注入起始字符均已通过单引号前缀中和
	row1 := records[1]
	row2 := records[2]
	if !strings.HasPrefix(row1[colIdx["_msg"]], "'=HYPERLINK(") {
		t.Errorf("expected '=' formula neutralized in _msg, got %q", row1[colIdx["_msg"]])
	}
	if !strings.HasPrefix(row1[colIdx["exception.message"]], "'+SUM(1,2)") {
		t.Errorf("expected '+' formula neutralized in exception.message, got %q", row1[colIdx["exception.message"]])
	}
	if !strings.HasPrefix(row2[colIdx["_msg"]], "'-2+3*cmd") {
		t.Errorf("expected '-' formula neutralized in _msg, got %q", row2[colIdx["_msg"]])
	}
	if !strings.HasPrefix(row2[colIdx["app.controller"]], "'@PaymentController") {
		t.Errorf("expected '@' formula neutralized in app.controller, got %q", row2[colIdx["app.controller"]])
	}
	if !strings.HasPrefix(row2[colIdx["app.handler_method"]], "'\tpayOrder") {
		t.Errorf("expected '\\t' formula neutralized in app.handler_method, got %q", row2[colIdx["app.handler_method"]])
	}
	if !strings.HasPrefix(row2[colIdx["exception.message"]], "'\rInjected") {
		t.Errorf("expected '\\r' formula neutralized in exception.message, got %q", row2[colIdx["exception.message"]])
	}
}

func TestExportAPI_RowLimitAndByteSizeLimitEnforcement(t *testing.T) {
	// 返回 4 条日志以触发行数上限与字节上限
	vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		rows := []string{
			`{"_time":"2026-06-15T11:30:04Z","_msg":"订单日志条目 1 - ` + strings.Repeat("A", 80) + `","severity_text":"INFO","service.name":"order-service"}`,
			`{"_time":"2026-06-15T11:30:03Z","_msg":"订单日志条目 2 - ` + strings.Repeat("B", 80) + `","severity_text":"INFO","service.name":"order-service"}`,
			`{"_time":"2026-06-15T11:30:02Z","_msg":"订单日志条目 3 - ` + strings.Repeat("C", 80) + `","severity_text":"INFO","service.name":"order-service"}`,
			`{"_time":"2026-06-15T11:30:01Z","_msg":"订单日志条目 4 - ` + strings.Repeat("D", 80) + `","severity_text":"INFO","service.name":"order-service"}`,
		}
		for _, row := range rows {
			_, _ = w.Write([]byte(row + "\n"))
		}
	}))
	defer vlSrv.Close()

	// 1. 行数上限截断测试（exportMaxRows=2，上游返回 4 条 -> 截断为 2 条并带截断响应头）
	t.Run("row limit truncation", func(t *testing.T) {
		h, st, now := newRawExportTestServer(t, vlSrv.URL, 2, 1024*1024)
		cookie := createTestSessionCookie(t, st, store.DefaultLocalViewer, "tok-row-limit", now)

		req := httptest.NewRequest(http.MethodPost, "/api/search/export", strings.NewReader(`{"format":"json"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://"+req.Host)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if rec.Header().Get(headerExportTruncated) != "true" {
			t.Errorf("X-LogLens-Truncated = %q, want true", rec.Header().Get(headerExportTruncated))
		}
		if rec.Header().Get(headerTruncationReason) != "row_limit" {
			t.Errorf("X-LogLens-Truncation-Reason = %q, want row_limit", rec.Header().Get(headerTruncationReason))
		}
		if rec.Header().Get(headerExportRowCount) != "2" || rec.Header().Get(headerExportLimit) != "2" {
			t.Errorf("unexpected row headers: count=%q limit=%q", rec.Header().Get(headerExportRowCount), rec.Header().Get(headerExportLimit))
		}
		var items []LogItem
		if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
			t.Fatalf("truncated JSON must still be valid: %v", err)
		}
		if len(items) != 2 {
			t.Errorf("len(items) = %d, want 2", len(items))
		}
	})

	// 2. 字节大小上限截断测试（exportMaxRows=10，exportMaxBytes=460 -> 仅允许写出前 1~2 条，保持合法 JSON）
	t.Run("byte size limit truncation", func(t *testing.T) {
		h, st, now := newRawExportTestServer(t, vlSrv.URL, 10, 460)
		cookie := createTestSessionCookie(t, st, store.DefaultLocalViewer, "tok-byte-limit", now)

		req := httptest.NewRequest(http.MethodPost, "/api/search/export", strings.NewReader(`{"format":"json"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://"+req.Host)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if rec.Body.Len() > 460 {
			t.Errorf("response bytes = %d, exceeded max 460", rec.Body.Len())
		}
		if rec.Header().Get(headerExportTruncated) != "true" {
			t.Errorf("X-LogLens-Truncated = %q, want true", rec.Header().Get(headerExportTruncated))
		}
		if rec.Header().Get(headerTruncationReason) != "byte_limit" {
			t.Errorf("X-LogLens-Truncation-Reason = %q, want byte_limit", rec.Header().Get(headerTruncationReason))
		}
		var items []LogItem
		if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
			t.Fatalf("byte-truncated JSON must still be valid: %v", err)
		}
		if len(items) == 0 || len(items) >= 4 {
			t.Errorf("expected partial truncation between 1 and 3 rows, got %d", len(items))
		}
	})

	// 3. 单条记录超出字节上限时返回 413 Request Entity Too Large
	t.Run("single row exceeds byte limit returns 413", func(t *testing.T) {
		h, st, now := newRawExportTestServer(t, vlSrv.URL, 10, 120)
		cookie := createTestSessionCookie(t, st, store.DefaultLocalViewer, "tok-byte-413", now)

		req := httptest.NewRequest(http.MethodPost, "/api/search/export", strings.NewReader(`{"format":"json"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://"+req.Host)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want 413; body=%s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "export_size_limit_exceeded") {
			t.Errorf("expected export_size_limit_exceeded error code, got %s", rec.Body.String())
		}
	})
}

func TestSearchAndLogsQLEndpoint_SafeLogsQLGeneration(t *testing.T) {
	vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer vlSrv.Close()

	h, _ := newTestHandler(t, vlSrv.URL, 2*time.Second, 8)

	// 1. 验证 POST /api/search 响应包含 logsql 字段
	searchBody := `{
		"start": "2026-06-14T12:00:00Z",
		"end": "2026-06-15T12:00:00Z",
		"env": "prod",
		"service": "order-service",
		"controller": "OrderController",
		"method": "createOrder",
		"level": "ERROR",
		"keyword": "订单创建失败 \"timeout\" | drop"
	}`
	recSearch := httptest.NewRecorder()
	h.ServeHTTP(recSearch, httptest.NewRequest(http.MethodPost, "/api/search", strings.NewReader(searchBody)))
	if recSearch.Code != http.StatusOK {
		t.Fatalf("POST /api/search status = %d, body = %s", recSearch.Code, recSearch.Body.String())
	}
	var searchResp SearchResponse
	if err := json.Unmarshal(recSearch.Body.Bytes(), &searchResp); err != nil {
		t.Fatalf("unmarshal SearchResponse: %v", err)
	}
	if searchResp.LogsQL == "" {
		t.Fatal("expected non-empty logsql in POST /api/search response")
	}

	// 2. 验证 POST /api/search/logsql 与 /api/search 返回完全一致的安全转义 LogsQL（支持 from/to 别名）
	logsqlBody := `{
		"from": "2026-06-14T12:00:00Z",
		"to": "2026-06-15T12:00:00Z",
		"env": "prod",
		"service": "order-service",
		"controller": "OrderController",
		"method": "createOrder",
		"level": "ERROR",
		"keyword": "订单创建失败 \"timeout\" | drop"
	}`
	recLogsQL := httptest.NewRecorder()
	h.ServeHTTP(recLogsQL, httptest.NewRequest(http.MethodPost, "/api/search/logsql", strings.NewReader(logsqlBody)))
	if recLogsQL.Code != http.StatusOK {
		t.Fatalf("POST /api/search/logsql status = %d, body = %s", recLogsQL.Code, recLogsQL.Body.String())
	}
	var logsqlResp LogsQLResponse
	if err := json.Unmarshal(recLogsQL.Body.Bytes(), &logsqlResp); err != nil {
		t.Fatalf("unmarshal LogsQLResponse: %v", err)
	}

	if logsqlResp.LogsQL != searchResp.LogsQL {
		t.Errorf("LogsQL mismatch:\n/api/search/logsql: %s\n/api/search:        %s", logsqlResp.LogsQL, searchResp.LogsQL)
	}
	for _, want := range []string{
		`deployment.environment.name:="prod"`,
		`service.name:="order-service"`,
		`app.controller:="OrderController"`,
		`app.handler_method:="createOrder"`,
		`severity_text:="ERROR"`,
		`_msg:"订单创建失败 \"timeout\" | drop"`,
		`| sort by (_time desc)`,
	} {
		if !strings.Contains(logsqlResp.LogsQL, want) {
			t.Errorf("LogsQL %q missing %q", logsqlResp.LogsQL, want)
		}
	}
}
