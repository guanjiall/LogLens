package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/guanjiall/LogLens/internal/config"
	"github.com/guanjiall/LogLens/internal/store"
	"github.com/guanjiall/LogLens/internal/victorialogs"
)

func newTraceTestServer(t *testing.T, vlHandler http.HandlerFunc) (http.Handler, *store.Store, time.Time) {
	t.Helper()
	vlSrv := httptest.NewServer(vlHandler)
	t.Cleanup(vlSrv.Close)

	dbPath := filepath.Join(t.TempDir(), "traces-test.db")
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
	return h, st, fixedNow
}

func attachTestSessionCookie(t *testing.T, st *store.Store, fixedNow time.Time, username, token string, req *http.Request) {
	t.Helper()
	u, err := st.GetUserByUsername(context.Background(), username)
	if err != nil || u == nil {
		t.Fatalf("GetUserByUsername(%q): %v", username, err)
	}
	if err := st.CreateSession(context.Background(), u.ID, HashSessionToken(token), fixedNow, fixedNow.Add(24*time.Hour)); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
}

func TestTraceAPI_AuthRBACAndValidation(t *testing.T) {
	var (
		mu          sync.Mutex
		lastQuery   string
		queryCalled int
	)

	h, st, fixedNow := newTraceTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		mu.Lock()
		lastQuery = r.FormValue("query")
		queryCalled++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"_time":"2026-06-15T11:30:00.000Z","_msg":"订单创建成功","severity_text":"INFO","service.name":"order-service","app.controller":"OrderController","app.handler_method":"createOrder","http.route":"/api/v1/orders","http.request.method":"POST","http.response.status_code":"201","duration_ms":"120","trace_id":"4bf92f3577b34da6a3ce929d0e0e4736","span_id":"span-root-1","request_id":"req-1"}` + "\n"))
	})

	t.Run("未认证访问返回 401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/traces/4bf92f3577b34da6a3ce929d0e0e4736", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body = %s", rec.Code, rec.Body.String())
		}
	})

	for _, tc := range []struct {
		name     string
		username string
		token    string
	}{
		{name: "viewer 角色可正常读取返回 200", username: store.DefaultLocalViewer, token: "trace-viewer-token"},
		{name: "admin 角色可正常读取返回 200", username: store.DefaultLocalAdmin, token: "trace-admin-token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/traces/4bf92f3577b34da6a3ce929d0e0e4736", nil)
			attachTestSessionCookie(t, st, fixedNow, tc.username, tc.token, req)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
			}
			var resp TraceWaterfallResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal response: %v", err)
			}
			if resp.TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" || len(resp.Nodes) != 1 {
				t.Fatalf("unexpected trace response: %+v", resp)
			}
		})
	}

	mu.Lock()
	gotQuery := lastQuery
	mu.Unlock()
	if !strings.Contains(gotQuery, `trace_id:="4bf92f3577b34da6a3ce929d0e0e4736" | sort by (_time asc) | limit 500`) {
		t.Errorf("LogsQL query = %q, want safe trace_id filter with asc sort", gotQuery)
	}

	t.Run("非法 traceId 返回 400 且不触发 VictoriaLogs 查询", func(t *testing.T) {
		mu.Lock()
		beforeCount := queryCalled
		mu.Unlock()

		invalidPaths := []string{
			"/api/traces/",
			"/api/traces/%20%20",
			"/api/traces/trace%20with%20space",
			"/api/traces/bad%7Cstats",
			"/api/traces/quote%22inject",
		}
		for _, path := range invalidPaths {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			attachTestSessionCookie(t, st, fixedNow, store.DefaultLocalViewer, "trace-invalid-"+path, req)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("GET %s status = %d, want 400; body = %s", path, rec.Code, rec.Body.String())
			}
		}

		mu.Lock()
		afterCount := queryCalled
		mu.Unlock()
		if afterCount != beforeCount {
			t.Errorf("VictoriaLogs should not be queried for invalid traceId: before=%d after=%d", beforeCount, afterCount)
		}
	})
}

func TestTraceAPI_OrderingOffsetDurationAndErrorMarking(t *testing.T) {
	// 故意乱序返回 3 条记录，验证后端按时间正序排序、计算相对 offset_ms / total_duration_ms、
	// 提取父子 depth 并标记 ERROR / HTTP 5xx 节点。
	ndjson := strings.Join([]string{
		`{"_time":"2026-06-15T11:30:00.180Z","_msg":"订单创建失败","severity_text":"ERROR","service.name":"order-service","app.controller":"OrderController","app.controller_class":"com.demo.order.controller.OrderController","app.handler_method":"createOrder","http.route":"/api/v1/orders","http.request.method":"POST","http.response.status_code":"503","duration_ms":"320","trace_id":"trace-order-001","span_id":"span-root","request_id":"req-root","exception.type":"OrderCreationException","code.filepath":"OrderOrchestrator.java","code.lineno":"214"}`,
		`{"_time":"2026-06-15T11:30:00.000Z","_msg":"用户鉴权通过","severity_text":"INFO","service.name":"user-service","app.controller":"UserProfileController","app.handler_method":"getProfile","http.route":"/api/v1/users/u1/profile","http.request.method":"GET","http.response.status_code":"200","duration_ms":"25","trace_id":"trace-order-001","span_id":"span-user","parent_span_id":"span-root","request_id":"req-user"}`,
		`{"_time":"2026-06-15T11:30:00.050Z","_msg":"库存服务返回 504","severity_text":"WARN","service.name":"inventory-service","app.controller":"InventoryController","app.handler_method":"deductStock","http.route":"/api/v1/inventory/deduct","http.request.method":"POST","http.response.status_code":"504","duration_ms":"150","trace_id":"trace-order-001","span_id":"span-inv","parent_span_id":"span-root","request_id":"req-inv"}`,
	}, "\n") + "\n"

	h, st, fixedNow := newTraceTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(ndjson))
	})

	req := httptest.NewRequest(http.MethodGet, "/api/traces/trace-order-001", nil)
	attachTestSessionCookie(t, st, fixedNow, store.DefaultLocalViewer, "trace-order-token", req)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	var resp TraceWaterfallResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if resp.Summary.TotalNodes != 3 || resp.Summary.SpanCount != 3 {
		t.Errorf("total_nodes/span_count = %d/%d, want 3/3", resp.Summary.TotalNodes, resp.Summary.SpanCount)
	}
	if resp.Summary.ServiceCount != 3 {
		t.Errorf("service_count = %d, want 3", resp.Summary.ServiceCount)
	}
	if resp.Summary.ErrorCount != 2 {
		t.Errorf("error_count = %d, want 2 (1 ERROR + 1 HTTP 504)", resp.Summary.ErrorCount)
	}
	// 最晚节点 offset_ms=180 + duration_ms=320 => total_duration_ms = 500
	if resp.Summary.TotalDurationMS != 500 {
		t.Errorf("total_duration_ms = %d, want 500", resp.Summary.TotalDurationMS)
	}
	if resp.Completeness.Status != TraceStatusComplete || len(resp.Completeness.Hints) != 0 {
		t.Errorf("completeness = %+v, want complete with 0 hints", resp.Completeness)
	}

	// 验证正序与相对偏移
	wantOrder := []struct {
		spanID   string
		offsetMS int64
		depth    int
		isRoot   bool
		isError  bool
	}{
		{spanID: "span-user", offsetMS: 0, depth: 1, isRoot: false, isError: false},
		{spanID: "span-inv", offsetMS: 50, depth: 1, isRoot: false, isError: true},
		{spanID: "span-root", offsetMS: 180, depth: 0, isRoot: true, isError: true},
	}
	for i, wNode := range wantOrder {
		got := resp.Nodes[i]
		if got.SpanID != wNode.spanID || got.OffsetMS != wNode.offsetMS || got.Depth != wNode.depth || got.IsRoot != wNode.isRoot || got.IsError != wNode.isError {
			t.Errorf("node[%d] = %+v, want %+v", i, got, wNode)
		}
		if got.Log.TraceID != "trace-order-001" {
			t.Errorf("node[%d].log.trace_id = %q, want trace-order-001", i, got.Log.TraceID)
		}
	}
}

func TestTraceAPI_CompletenessHints(t *testing.T) {
	t.Run("完整链路返回 complete 且 hints 为空数组", func(t *testing.T) {
		ndjson := strings.Join([]string{
			`{"_time":"2026-06-15T11:30:00.000Z","_msg":"入口请求","severity_text":"INFO","service.name":"order-service","app.controller":"OrderController","app.handler_method":"createOrder","http.route":"/api/v1/orders","http.request.method":"POST","http.response.status_code":"201","duration_ms":"150","trace_id":"t-complete","span_id":"s-root"}`,
			`{"_time":"2026-06-15T11:30:00.030Z","_msg":"扣减库存","severity_text":"INFO","service.name":"inventory-service","app.controller":"InventoryController","app.handler_method":"deductStock","http.route":"/api/v1/inventory/deduct","http.request.method":"POST","http.response.status_code":"200","duration_ms":"45","trace_id":"t-complete","span_id":"s-child","parent_span_id":"s-root"}`,
		}, "\n") + "\n"

		resp := callTraceEndpoint(t, "t-complete", ndjson)
		if resp.Completeness.Status != TraceStatusComplete {
			t.Errorf("status = %q, want complete; hints = %+v", resp.Completeness.Status, resp.Completeness.Hints)
		}
		if resp.Completeness.Hints == nil || len(resp.Completeness.Hints) != 0 {
			t.Errorf("hints = %+v, want empty non-nil slice", resp.Completeness.Hints)
		}
	})

	t.Run("无入口与断链：全部节点均指向未知父 Span", func(t *testing.T) {
		ndjson := strings.Join([]string{
			`{"_time":"2026-06-15T11:30:00.000Z","_msg":"下游库存调用","severity_text":"INFO","service.name":"inventory-service","app.controller":"InventoryController","app.handler_method":"deductStock","http.route":"/api/v1/inventory/deduct","http.request.method":"POST","http.response.status_code":"200","duration_ms":"30","trace_id":"t-no-entry","span_id":"s-inv","parent_span_id":"s-missing-gateway"}`,
			`{"_time":"2026-06-15T11:30:00.040Z","_msg":"下游支付调用","severity_text":"INFO","service.name":"payment-service","app.controller":"PaymentController","app.handler_method":"chargeOrder","http.route":"/api/v1/payments/charge","http.request.method":"POST","http.response.status_code":"200","duration_ms":"60","trace_id":"t-no-entry","span_id":"s-pay","parent_span_id":"s-missing-gateway"}`,
		}, "\n") + "\n"

		resp := callTraceEndpoint(t, "t-no-entry", ndjson)
		if resp.Completeness.Status != TraceStatusIncomplete {
			t.Errorf("status = %q, want incomplete", resp.Completeness.Status)
		}
		assertHasHintCode(t, resp.Completeness.Hints, TraceHintMissingEntry, "无入口")
		assertHasHintCode(t, resp.Completeness.Hints, TraceHintBrokenChain, "断链")
	})

	t.Run("无出口：终端与根节点缺少 duration_ms 和响应状态码", func(t *testing.T) {
		ndjson := `{"_time":"2026-06-15T11:30:00.000Z","_msg":"开始创建订单后进程中断","severity_text":"ERROR","service.name":"order-service","app.controller":"OrderController","app.handler_method":"createOrder","http.route":"/api/v1/orders","http.request.method":"POST","trace_id":"t-no-exit","span_id":"s-root"}` + "\n"

		resp := callTraceEndpoint(t, "t-no-exit", ndjson)
		if resp.Completeness.Status != TraceStatusWarning {
			t.Errorf("status = %q, want warning; completeness = %+v", resp.Completeness.Status, resp.Completeness)
		}
		assertHasHintCode(t, resp.Completeness.Hints, TraceHintMissingExit, "无出口")
	})

	t.Run("断链：存在缺失 span_id 的节点", func(t *testing.T) {
		ndjson := strings.Join([]string{
			`{"_time":"2026-06-15T11:30:00.000Z","_msg":"入口日志","severity_text":"INFO","service.name":"order-service","app.controller":"OrderController","app.handler_method":"createOrder","http.route":"/api/v1/orders","http.request.method":"POST","http.response.status_code":"200","duration_ms":"80","trace_id":"t-broken-span","span_id":"s-root"}`,
			`{"_time":"2026-06-15T11:30:00.020Z","_msg":"缺少 span_id 的下游日志","severity_text":"INFO","service.name":"inventory-service","http.response.status_code":"200","duration_ms":"15","trace_id":"t-broken-span"}`,
		}, "\n") + "\n"

		resp := callTraceEndpoint(t, "t-broken-span", ndjson)
		if resp.Completeness.Status != TraceStatusIncomplete {
			t.Errorf("status = %q, want incomplete", resp.Completeness.Status)
		}
		assertHasHintCode(t, resp.Completeness.Hints, TraceHintBrokenChain, "断链")
	})

	t.Run("空链路返回干净空状态", func(t *testing.T) {
		resp := callTraceEndpoint(t, "t-empty-000", "")
		if resp.Completeness.Status != TraceStatusEmpty {
			t.Errorf("status = %q, want empty", resp.Completeness.Status)
		}
		if resp.Nodes == nil || len(resp.Nodes) != 0 {
			t.Errorf("nodes = %+v, want empty non-nil slice", resp.Nodes)
		}
		if resp.Summary.TotalNodes != 0 || resp.Summary.TotalDurationMS != 0 {
			t.Errorf("summary = %+v, want zeroed summary", resp.Summary)
		}
	})
}

func TestTraceAPI_VictoriaLogsErrorMapping(t *testing.T) {
	cases := []struct {
		name           string
		vlStatus       int
		wantHTTPStatus int
	}{
		{name: "400 参数错误映射", vlStatus: http.StatusBadRequest, wantHTTPStatus: http.StatusBadRequest},
		{name: "429 并发限流映射", vlStatus: http.StatusTooManyRequests, wantHTTPStatus: http.StatusTooManyRequests},
		{name: "503 服务不可用映射", vlStatus: http.StatusServiceUnavailable, wantHTTPStatus: http.StatusServiceUnavailable},
		{name: "504 查询超时映射", vlStatus: http.StatusGatewayTimeout, wantHTTPStatus: http.StatusGatewayTimeout},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, st, fixedNow := newTraceTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.vlStatus)
				_, _ = w.Write([]byte("upstream error"))
			})

			req := httptest.NewRequest(http.MethodGet, "/api/traces/trace-err-demo", nil)
			attachTestSessionCookie(t, st, fixedNow, store.DefaultLocalViewer, "trace-err-"+strconv.Itoa(tc.vlStatus), req)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tc.wantHTTPStatus {
				t.Errorf("status = %d, want %d; body = %s", rec.Code, tc.wantHTTPStatus, rec.Body.String())
			}
		})
	}
}

func callTraceEndpoint(t *testing.T, traceID, ndjson string) TraceWaterfallResponse {
	t.Helper()
	h, st, fixedNow := newTraceTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(ndjson))
	})
	req := httptest.NewRequest(http.MethodGet, "/api/traces/"+traceID, nil)
	attachTestSessionCookie(t, st, fixedNow, store.DefaultLocalViewer, "trace-token-"+traceID, req)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/traces/%s status = %d, want 200; body = %s", traceID, rec.Code, rec.Body.String())
	}
	var resp TraceWaterfallResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	return resp
}

func assertHasHintCode(t *testing.T, hints []TraceCompletenessHint, wantCode, wantLabel string) {
	t.Helper()
	for _, h := range hints {
		if h.Code == wantCode {
			if h.Label != wantLabel {
				t.Errorf("hint %q label = %q, want %q", wantCode, h.Label, wantLabel)
			}
			if strings.TrimSpace(h.Message) == "" {
				t.Errorf("hint %q message must not be empty", wantCode)
			}
			return
		}
	}
	t.Errorf("expected hint code %q (%s), got %+v", wantCode, wantLabel, hints)
}
