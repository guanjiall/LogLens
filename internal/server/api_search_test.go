package server

import (
	"bytes"
	"context"
	"encoding/json"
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

func newTestHandler(t *testing.T, vlURL string, timeout time.Duration, maxConc int) (http.Handler, *store.Store) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "loglens-test.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open(): %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cfg := config.Config{
		Addr:                 ":8080",
		VictoriaLogsURL:      vlURL,
		SQLitePath:           dbPath,
		LogLevel:             "info",
		Env:                  "test",
		QueryTimeout:         timeout,
		MaxConcurrentQueries: maxConc,
	}

	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h := NewHandlerWithDeps(cfg, fstest.MapFS{}, testLogger(), Dependencies{
		VictoriaLogs: victorialogs.NewClient(victorialogs.Options{
			BaseURL:              vlURL,
			QueryTimeout:         timeout,
			MaxConcurrentQueries: maxConc,
		}),
		Store: st,
		Now:   func() time.Time { return fixedNow },
	})
	return h, st
}

func TestSearchAPI_ChineseKeywordNormalizationAndAuditLog(t *testing.T) {
	var capturedQuery string
	vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("ParseForm: %v", err)
		}
		capturedQuery = r.FormValue("query")
		w.WriteHeader(http.StatusOK)
		// Simulate VictoriaLogs flattened JSON-line output for a canonical LogLens error entry
		_, _ = w.Write([]byte(`{"_time":"2026-06-15T11:30:00Z","_msg":"订单创建失败: Order creation failed for ORD-DEMO-000001","severity_text":"ERROR","deployment.environment.name":"prod","service.name":"order-service","service.instance.id":"order-service-pod-a1","app.controller":"OrderController","app.controller_class":"com.demo.order.controller.OrderController","app.handler_method":"createOrder","app.handler_signature":"OrderController#createOrder(CreateOrderRequest)","http.route":"/api/v1/orders","http.request.method":"POST","http.response.status_code":"503","duration_ms":"3210","request_id":"req-demo-abc123","trace_id":"4bf92f3577b34da6a3ce929d0e0e4736","span_id":"00f067aa0ba902b7","exception.type":"com.demo.order.exception.OrderCreationException","exception.message":"订单创建失败: unable to finalize order","exception.stacktrace":"OrderCreationException\n\tat OrderOrchestrator.java:214","code.filepath":"OrderOrchestrator.java","code.lineno":"214","http.request.path":"/api/v1/orders","http.request.headers.Content-Type":"application/json","http.request.headers.Authorization":"***MASKED***","http.request.body.orderId":"ORD-DEMO-000001","http.response.headers.Content-Type":"application/json","http.response.body.code":"SERVICE_UNAVAILABLE"}` + "\n"))
	}))
	defer vlSrv.Close()

	h, st := newTestHandler(t, vlSrv.URL, 2*time.Second, 8)

	body := `{
		"start": "2026-06-14T12:00:00Z",
		"end": "2026-06-15T12:00:00Z",
		"env": "prod",
		"service": "order-service",
		"controller": "OrderController",
		"method": "createOrder",
		"level": "ERROR",
		"keyword": "订单创建失败",
		"limit": 20
	}`
	req := httptest.NewRequest(http.MethodPost, "/api/search", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-LogLens-User", "demo-sre")
	req.Header.Set("X-LogLens-Role", "admin")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/search status = %d, body = %s", rec.Code, rec.Body.String())
	}

	// Verify safe LogsQL query sent to VictoriaLogs
	for _, want := range []string{
		`deployment.environment.name:="prod"`,
		`service.name:="order-service"`,
		`app.controller:="OrderController"`,
		`app.handler_method:="createOrder"`,
		`severity_text:="ERROR"`,
		`_msg:"订单创建失败"`,
		`| limit 21`,
	} {
		if !strings.Contains(capturedQuery, want) {
			t.Errorf("captured LogsQL %q missing %q", capturedQuery, want)
		}
	}

	var resp SearchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal SearchResponse: %v", err)
	}
	if len(resp.Items) != 1 || resp.Total != 1 || resp.HasMore {
		t.Fatalf("unexpected metadata: items=%d total=%d has_more=%v", len(resp.Items), resp.Total, resp.HasMore)
	}

	item := resp.Items[0]
	if item.ServiceName != "order-service" || item.Controller != "OrderController" || item.HandlerMethod != "createOrder" {
		t.Errorf("canonical fields mismatch: %+v", item)
	}
	if item.HTTPStatusCode == nil || *item.HTTPStatusCode != 503 {
		t.Errorf("HTTPStatusCode = %v, want 503", item.HTTPStatusCode)
	}
	if item.DurationMS == nil || *item.DurationMS != 3210 {
		t.Errorf("DurationMS = %v, want 3210", item.DurationMS)
	}
	if item.CodeLineno == nil || *item.CodeLineno != 214 {
		t.Errorf("CodeLineno = %v, want 214", item.CodeLineno)
	}
	if item.ExceptionType != "com.demo.order.exception.OrderCreationException" {
		t.Errorf("ExceptionType = %q", item.ExceptionType)
	}
	if item.HTTPRequest == nil || item.HTTPRequest.Path != "/api/v1/orders" {
		t.Fatalf("expected reconstructed http.request, got %+v", item.HTTPRequest)
	}
	if item.HTTPRequest.Headers["Authorization"] != "***MASKED***" {
		t.Errorf("http.request.headers.Authorization = %q", item.HTTPRequest.Headers["Authorization"])
	}
	reqBodyMap, ok := item.HTTPRequest.Body.(map[string]any)
	if !ok || reqBodyMap["orderId"] != "ORD-DEMO-000001" {
		t.Errorf("http.request.body = %#v, want map with orderId", item.HTTPRequest.Body)
	}
	if item.HTTPResponse == nil || item.HTTPResponse.Headers["Content-Type"] != "application/json" {
		t.Fatalf("expected reconstructed http.response, got %+v", item.HTTPResponse)
	}

	// Verify audit log was persisted in SQLite
	audits, err := st.ListAuditLogs(context.Background(), 10)
	if err != nil {
		t.Fatalf("ListAuditLogs: %v", err)
	}
	if len(audits) != 1 {
		t.Fatalf("expected 1 audit log, got %d", len(audits))
	}
	if audits[0].Actor != "demo-sre" || audits[0].ActorRole != "admin" || audits[0].StatusCode != 200 || audits[0].ResultCount != 1 {
		t.Errorf("unexpected audit log: %+v", audits[0])
	}
	if !strings.Contains(audits[0].FilterSummary, "订单创建失败") {
		t.Errorf("audit filter_summary = %q, expected keyword", audits[0].FilterSummary)
	}
}

func TestSearchAPI_PaginationHasMoreAndTotal(t *testing.T) {
	vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		q := r.FormValue("query")
		w.WriteHeader(http.StatusOK)
		if strings.Contains(q, "stats count()") {
			_, _ = w.Write([]byte("{\"total\":\"42\"}\n"))
			return
		}
		// Return 3 rows for limit=2 (limit+1 fetch)
		_, _ = w.Write([]byte(
			"{\"_time\":\"2026-06-15T11:30:00Z\",\"_msg\":\"支付回调验签异常 1\"}\n" +
				"{\"_time\":\"2026-06-15T11:29:00Z\",\"_msg\":\"支付回调验签异常 2\"}\n" +
				"{\"_time\":\"2026-06-15T11:28:00Z\",\"_msg\":\"支付回调验签异常 3\"}\n",
		))
	}))
	defer vlSrv.Close()

	h, _ := newTestHandler(t, vlSrv.URL, 2*time.Second, 8)
	req := httptest.NewRequest(http.MethodPost, "/api/search", strings.NewReader(`{"keyword":"支付回调验签异常","limit":2}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp SearchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Items) != 2 || !resp.HasMore || resp.Total != 42 {
		t.Errorf("got items=%d has_more=%v total=%d, want 2/true/42", len(resp.Items), resp.HasMore, resp.Total)
	}
}

func TestSearchAPI_EmptyResultsReturnsEmptyArraysNeverNull(t *testing.T) {
	vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if r.URL.Path == "/select/logsql/field_values" {
			_, _ = w.Write([]byte(`{"values":[]}`))
		}
	}))
	defer vlSrv.Close()

	h, _ := newTestHandler(t, vlSrv.URL, 2*time.Second, 8)

	// POST /api/search empty
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/search", strings.NewReader(`{}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/search status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Errorf("expected \"items\":[] in raw JSON, got: %s", rec.Body.String())
	}

	// POST /api/search/facets empty
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/api/search/facets", strings.NewReader(`{}`)))
	if rec2.Code != http.StatusOK {
		t.Fatalf("POST /api/search/facets status = %d, want 200", rec2.Code)
	}
	raw := rec2.Body.String()
	for _, field := range []string{`"environments":[]`, `"services":[]`, `"controllers":[]`, `"methods":[]`, `"levels":[]`} {
		if !strings.Contains(raw, field) {
			t.Errorf("expected %s in raw facets JSON, got: %s", field, raw)
		}
	}
}

func TestFacetsAPI_LinksMethodsToSelectedControllerAndService(t *testing.T) {
	queriesByField := make(map[string]string)
	var mu sync.Mutex

	vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		field := r.FormValue("field")
		query := r.FormValue("query")
		mu.Lock()
		queriesByField[field] = query
		mu.Unlock()

		w.WriteHeader(http.StatusOK)
		switch field {
		case "deployment.environment.name":
			_, _ = w.Write([]byte(`{"values":[{"value":"prod","hits":120},{"value":"staging","hits":30}]}`))
		case "service.name":
			_, _ = w.Write([]byte(`{"values":[{"value":"order-service","hits":80},{"value":"payment-service","hits":40}]}`))
		case "app.controller":
			_, _ = w.Write([]byte(`{"values":[{"value":"OrderController","hits":80}]}`))
		case "app.handler_method":
			_, _ = w.Write([]byte(`{"values":[{"value":"createOrder","hits":55},{"value":"cancelOrder","hits":25}]}`))
		case "severity_text":
			_, _ = w.Write([]byte(`{"values":[{"value":"INFO","hits":60},{"value":"ERROR","hits":20}]}`))
		}
	}))
	defer vlSrv.Close()

	h, _ := newTestHandler(t, vlSrv.URL, 2*time.Second, 8)
	payload := `{"env":"prod","service":"order-service","controller":"OrderController"}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/search/facets", strings.NewReader(payload)))

	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/search/facets status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var resp FacetsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal FacetsResponse: %v", err)
	}
	if len(resp.Methods) != 2 || resp.Methods[0].Value != "createOrder" {
		t.Errorf("unexpected methods facets: %+v", resp.Methods)
	}

	// Verify methods facet query is strictly linked to selected env, service, and controller
	methodQuery := queriesByField["app.handler_method"]
	for _, want := range []string{
		`deployment.environment.name:="prod"`,
		`service.name:="order-service"`,
		`app.controller:="OrderController"`,
	} {
		if !strings.Contains(methodQuery, want) {
			t.Errorf("methods facet query %q missing %q", methodQuery, want)
		}
	}

	// Verify controllers facet query is scoped to env+service, NOT controller itself
	ctrlQuery := queriesByField["app.controller"]
	if strings.Contains(ctrlQuery, "app.controller:=") {
		t.Errorf("controllers facet query should not filter by controller itself: %q", ctrlQuery)
	}
}

func TestSearchAPI_ErrorStatusMappings(t *testing.T) {
	t.Run("400 on invalid time range and injection control chars", func(t *testing.T) {
		vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer vlSrv.Close()

		h, _ := newTestHandler(t, vlSrv.URL, 2*time.Second, 8)
		cases := []string{
			`{"start":"2026-06-15T12:00:00Z","end":"2026-06-14T12:00:00Z"}`,
			`{"level":"SUPER_CRITICAL"}`,
			`{"service":"order-service\n| delete"}`,
			`{"unknown_field":true}`,
		}
		for _, body := range cases {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/search", strings.NewReader(body)))
			if rec.Code != http.StatusBadRequest {
				t.Errorf("body %s: status = %d, want 400", body, rec.Code)
			}
		}
	})

	t.Run("403 on unauthorized role", func(t *testing.T) {
		vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer vlSrv.Close()

		h, st := newTestHandler(t, vlSrv.URL, 2*time.Second, 8)
		req := httptest.NewRequest(http.MethodPost, "/api/search", strings.NewReader(`{}`))
		req.Header.Set("X-LogLens-Role", "guest")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
		audits, _ := st.ListAuditLogs(context.Background(), 5)
		if len(audits) != 1 || audits[0].StatusCode != http.StatusForbidden {
			t.Errorf("expected forbidden audit log, got %+v", audits)
		}
	})

	t.Run("504 on VictoriaLogs query timeout", func(t *testing.T) {
		vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-time.After(300 * time.Millisecond):
				w.WriteHeader(http.StatusOK)
			case <-r.Context().Done():
			}
		}))
		defer vlSrv.Close()

		h, _ := newTestHandler(t, vlSrv.URL, 40*time.Millisecond, 4)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/search", strings.NewReader(`{}`)))

		if rec.Code != http.StatusGatewayTimeout {
			t.Fatalf("status = %d, want 504; body = %s", rec.Code, rec.Body.String())
		}
		var errResp errorResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
			t.Fatalf("unmarshal error: %v", err)
		}
		if errResp.Code != string(victorialogs.KindTimeout) {
			t.Errorf("error code = %q, want %q", errResp.Code, victorialogs.KindTimeout)
		}
	})

	t.Run("503 on VictoriaLogs unavailable", func(t *testing.T) {
		vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		closedURL := vlSrv.URL
		vlSrv.Close()

		h, _ := newTestHandler(t, closedURL, time.Second, 4)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/search", strings.NewReader(`{}`)))

		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503; body = %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("429 on concurrency limit exceeded", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(started)
			<-release
			w.WriteHeader(http.StatusOK)
		}))
		defer vlSrv.Close()

		h, _ := newTestHandler(t, vlSrv.URL, 2*time.Second, 1)

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec1 := httptest.NewRecorder()
			h.ServeHTTP(rec1, httptest.NewRequest(http.MethodPost, "/api/search", bytes.NewReader([]byte(`{}`))))
		}()

		<-started
		rec2 := httptest.NewRecorder()
		h.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/api/search", bytes.NewReader([]byte(`{}`))))
		close(release)
		wg.Wait()

		if rec2.Code != http.StatusTooManyRequests {
			t.Fatalf("status = %d, want 429; body = %s", rec2.Code, rec2.Body.String())
		}
	})
}
