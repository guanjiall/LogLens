package server

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guanjiall/LogLens/internal/victorialogs"
)

func TestHistogramAPI_AdaptiveGranularityAndCounts(t *testing.T) {
	t.Run("adaptive bucket granularity across standard and custom ranges", func(t *testing.T) {
		cases := []struct {
			name        string
			start       string
			end         string
			wantStep    string
			wantSeconds int64
		}{
			{
				name:        "15m range uses 1m bucket",
				start:       "2026-06-15T11:45:00Z",
				end:         "2026-06-15T12:00:00Z",
				wantStep:    "1m",
				wantSeconds: 60,
			},
			{
				name:        "default 24h range uses 1h bucket",
				start:       "",
				end:         "",
				wantStep:    "1h",
				wantSeconds: 3600,
			},
			{
				name:        "7d range uses 6h bucket",
				start:       "2026-06-08T12:00:00Z",
				end:         "2026-06-15T12:00:00Z",
				wantStep:    "6h",
				wantSeconds: 21600,
			},
			{
				name:        "10d custom range uses 1d bucket",
				start:       "2026-06-05T12:00:00Z",
				end:         "2026-06-15T12:00:00Z",
				wantStep:    "1d",
				wantSeconds: 86400,
			},
			{
				name:        "4h custom range uses 15m bucket",
				start:       "2026-06-15T08:00:00Z",
				end:         "2026-06-15T12:00:00Z",
				wantStep:    "15m",
				wantSeconds: 900,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var capturedStep, capturedField string
				vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/select/logsql/hits" {
						t.Errorf("path = %q, want /select/logsql/hits", r.URL.Path)
					}
					_ = r.ParseForm()
					capturedStep = r.FormValue("step")
					capturedField = r.FormValue("field")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(`{"hits":[]}`))
				}))
				defer vlSrv.Close()

				h, _ := newTestHandler(t, vlSrv.URL, 2*time.Second, 8)
				payload, _ := json.Marshal(map[string]string{
					"start": tc.start,
					"end":   tc.end,
				})
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/search/histogram", bytes.NewReader(payload)))

				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
				}
				if capturedStep != tc.wantStep {
					t.Errorf("VictoriaLogs step = %q, want %q", capturedStep, tc.wantStep)
				}
				if capturedField != "severity_text" {
					t.Errorf("VictoriaLogs field = %q, want severity_text", capturedField)
				}

				var resp HistogramResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
					t.Fatalf("unmarshal HistogramResponse: %v", err)
				}
				if resp.Interval != tc.wantStep || resp.BucketSeconds != tc.wantSeconds {
					t.Errorf("got interval=%q seconds=%d, want %q/%d", resp.Interval, resp.BucketSeconds, tc.wantStep, tc.wantSeconds)
				}
			})
		}
	})

	t.Run("aggregates error+fatal, warn, normal, zero-total bucket without NaN, and Chinese keyword", func(t *testing.T) {
		var capturedQuery string
		vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseForm()
			capturedQuery = r.FormValue("query")
			w.WriteHeader(http.StatusOK)
			// 模拟乱序分组与含 0 计数时间桶的 VictoriaLogs /select/logsql/hits 响应
			_, _ = w.Write([]byte(`{
				"hits": [
					{
						"fields": {"severity_text": "ERROR"},
						"timestamps": ["2026-06-15T10:00:00Z", "2026-06-15T11:00:00Z", "2026-06-15T09:00:00Z"],
						"values": [3, 0, 2],
						"total": 5
					},
					{
						"fields": {"severity_text": "FATAL"},
						"timestamps": ["2026-06-15T10:00:00Z", "2026-06-15T11:00:00Z", "2026-06-15T09:00:00Z"],
						"values": [1, 0, 0],
						"total": 1
					},
					{
						"fields": {"severity_text": "WARN"},
						"timestamps": ["2026-06-15T10:00:00Z", "2026-06-15T11:00:00Z", "2026-06-15T09:00:00Z"],
						"values": [2, 0, 1],
						"total": 3
					},
					{
						"fields": {"severity_text": "INFO"},
						"timestamps": ["2026-06-15T10:00:00Z", "2026-06-15T11:00:00Z", "2026-06-15T09:00:00Z"],
						"values": [4, 0, 5],
						"total": 9
					},
					{
						"fields": {"severity_text": "DEBUG"},
						"timestamps": ["2026-06-15T10:00:00Z", "2026-06-15T11:00:00Z", "2026-06-15T09:00:00Z"],
						"values": [0, 0, 2],
						"total": 2
					}
				]
			}`))
		}))
		defer vlSrv.Close()

		h, _ := newTestHandler(t, vlSrv.URL, 2*time.Second, 8)
		body := `{
			"start": "2026-06-14T12:00:00Z",
			"end": "2026-06-15T12:00:00Z",
			"environment": "prod",
			"service": "order-service",
			"controller": "OrderController",
			"controller_class": "com.demo.order.controller.OrderController",
			"keyword": "订单创建失败 | delete"
		}`
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/search/histogram", strings.NewReader(body)))

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}

		// 验证中文字段与注入防护转义
		for _, want := range []string{
			`deployment.environment.name:="prod"`,
			`service.name:="order-service"`,
			`app.controller:="OrderController"`,
			`app.controller_class:="com.demo.order.controller.OrderController"`,
			`_msg:"订单创建失败 | delete"`,
		} {
			if !strings.Contains(capturedQuery, want) {
				t.Errorf("captured query %q missing %q", capturedQuery, want)
			}
		}

		var resp HistogramResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal HistogramResponse: %v", err)
		}

		if len(resp.Buckets) != 3 {
			t.Fatalf("len(buckets) = %d, want 3", len(resp.Buckets))
		}

		// 校验按时间升序排列
		if resp.Buckets[0].Start != "2026-06-15T09:00:00Z" || resp.Buckets[0].End != "2026-06-15T10:00:00Z" {
			t.Errorf("bucket[0] range = [%s, %s], want [09:00, 10:00]", resp.Buckets[0].Start, resp.Buckets[0].End)
		}
		if resp.Buckets[0].Error != 2 || resp.Buckets[0].Warn != 1 || resp.Buckets[0].Normal != 7 || resp.Buckets[0].Total != 10 {
			t.Errorf("bucket[0] counts = %+v, want error=2 warn=1 normal=7 total=10", resp.Buckets[0])
		}
		if math.Abs(resp.Buckets[0].ErrorRate-0.2) > 1e-9 {
			t.Errorf("bucket[0].error_rate = %v, want 0.2", resp.Buckets[0].ErrorRate)
		}

		// bucket[1] 包含 ERROR(3) + FATAL(1) = 4, WARN=2, INFO=4 => total=10, error_rate=0.4
		if resp.Buckets[1].Start != "2026-06-15T10:00:00Z" || resp.Buckets[1].Error != 4 || resp.Buckets[1].Warn != 2 || resp.Buckets[1].Normal != 4 || resp.Buckets[1].Total != 10 {
			t.Errorf("bucket[1] = %+v, want error=4 warn=2 normal=4 total=10", resp.Buckets[1])
		}
		if math.Abs(resp.Buckets[1].ErrorRate-0.4) > 1e-9 {
			t.Errorf("bucket[1].error_rate = %v, want 0.4", resp.Buckets[1].ErrorRate)
		}

		// bucket[2] 为 0 总数时间桶，error_rate 必须为 0 且不能为 NaN/Inf
		if resp.Buckets[2].Total != 0 || resp.Buckets[2].ErrorRate != 0 || math.IsNaN(resp.Buckets[2].ErrorRate) || math.IsInf(resp.Buckets[2].ErrorRate, 0) {
			t.Errorf("bucket[2] zero-total = %+v, want total=0 error_rate=0", resp.Buckets[2])
		}

		// 校验每个桶均满足 normal + warn + error == total
		for i, b := range resp.Buckets {
			if b.Normal+b.Warn+b.Error != b.Total {
				t.Errorf("bucket[%d] invariant violated: %d+%d+%d != %d", i, b.Normal, b.Warn, b.Error, b.Total)
			}
		}

		// 校验全局汇总字段
		if resp.Total != 20 || resp.ErrorTotal != 6 || resp.WarnTotal != 3 || resp.NormalTotal != 11 {
			t.Errorf("summary totals = (total=%d error=%d warn=%d normal=%d), want (20, 6, 3, 11)",
				resp.Total, resp.ErrorTotal, resp.WarnTotal, resp.NormalTotal)
		}
		if math.Abs(resp.ErrorRate-0.3) > 1e-9 {
			t.Errorf("summary error_rate = %v, want 0.3", resp.ErrorRate)
		}
	})
}

func TestMethodRankingAPI_AggregationSortingAndChineseKeyword(t *testing.T) {
	var capturedQuery string
	vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/select/logsql/query" {
			t.Errorf("path = %q, want /select/logsql/query", r.URL.Path)
		}
		_ = r.ParseForm()
		capturedQuery = r.FormValue("query")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(
			`{"service.name":"order-service","app.controller":"OrderController","app.controller_class":"com.demo.order.controller.OrderController","app.handler_method":"createOrder","app.handler_signature":"OrderController#createOrder(CreateOrderRequest)","total":"100","error":"25"}` + "\n" +
				`{"service.name":"payment-service","app.controller":"PaymentController","app.controller_class":"com.demo.payment.controller.PaymentController","app.handler_method":"handleCallback","app.handler_signature":"PaymentController#handleCallback(CallbackRequest)","total":"10","error":"8"}` + "\n" +
				`{"service.name":"inventory-service","app.controller":"InventoryController","app.controller_class":"com.demo.inventory.controller.InventoryController","app.handler_method":"reserveStock","app.handler_signature":"InventoryController#reserveStock(ReserveRequest)","total":"200","error":"0"}` + "\n",
		))
	}))
	defer vlSrv.Close()

	h, _ := newTestHandler(t, vlSrv.URL, 2*time.Second, 8)

	t.Run("default sort_by=error orders by error desc and returns all 5 canonical fields", func(t *testing.T) {
		body := `{
			"env": "prod",
			"keyword": "支付回调验签异常",
			"limit": 2
		}`
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/methods/ranking", strings.NewReader(body)))

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(capturedQuery, `_msg:"支付回调验签异常"`) {
			t.Errorf("captured query %q missing Chinese keyword filter", capturedQuery)
		}

		var resp MethodRankingResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal MethodRankingResponse: %v", err)
		}
		if resp.SortBy != "error" || resp.Limit != 2 || len(resp.Items) != 2 {
			t.Fatalf("unexpected ranking metadata: sort_by=%q limit=%d len=%d", resp.SortBy, resp.Limit, len(resp.Items))
		}
		first := resp.Items[0]
		if first.ServiceName != "order-service" ||
			first.Controller != "OrderController" ||
			first.ControllerClass != "com.demo.order.controller.OrderController" ||
			first.HandlerMethod != "createOrder" ||
			first.HandlerSignature != "OrderController#createOrder(CreateOrderRequest)" {
			t.Errorf("first item canonical fields mismatch: %+v", first)
		}
		if first.Total != 100 || first.Error != 25 || math.Abs(first.ErrorRate-0.25) > 1e-9 {
			t.Errorf("first item metrics = %+v, want total=100 error=25 error_rate=0.25", first)
		}
		if resp.Items[1].HandlerMethod != "handleCallback" || math.Abs(resp.Items[1].ErrorRate-0.8) > 1e-9 {
			t.Errorf("second item = %+v, want handleCallback with error_rate=0.8", resp.Items[1])
		}
	})

	t.Run("sort_by=error_rate orders highest error_rate first", func(t *testing.T) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/methods/ranking", strings.NewReader(`{"sort_by":"error_rate"}`)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var resp MethodRankingResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(resp.Items) != 3 || resp.Items[0].HandlerMethod != "handleCallback" || resp.Items[1].HandlerMethod != "createOrder" || resp.Items[2].HandlerMethod != "reserveStock" {
			t.Errorf("unexpected error_rate sort order: %+v", resp.Items)
		}
	})

	t.Run("sort_by=total orders highest total first", func(t *testing.T) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/methods/ranking", strings.NewReader(`{"sort_by":"total"}`)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var resp MethodRankingResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(resp.Items) != 3 || resp.Items[0].HandlerMethod != "reserveStock" || resp.Items[1].HandlerMethod != "createOrder" || resp.Items[2].HandlerMethod != "handleCallback" {
			t.Errorf("unexpected total sort order: %+v", resp.Items)
		}
	})
}

func TestAnalyticsAPIs_EmptyResultsNeverNull(t *testing.T) {
	vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if r.URL.Path == "/select/logsql/hits" {
			_, _ = w.Write([]byte(`{"hits":[]}`))
		}
	}))
	defer vlSrv.Close()

	h, _ := newTestHandler(t, vlSrv.URL, 2*time.Second, 8)

	recHist := httptest.NewRecorder()
	h.ServeHTTP(recHist, httptest.NewRequest(http.MethodPost, "/api/search/histogram", strings.NewReader(`{}`)))
	if recHist.Code != http.StatusOK {
		t.Fatalf("POST /api/search/histogram status = %d, want 200", recHist.Code)
	}
	if !strings.Contains(recHist.Body.String(), `"buckets":[]`) {
		t.Errorf("expected \"buckets\":[] in raw JSON, got: %s", recHist.Body.String())
	}

	recRank := httptest.NewRecorder()
	h.ServeHTTP(recRank, httptest.NewRequest(http.MethodPost, "/api/methods/ranking", strings.NewReader(`{}`)))
	if recRank.Code != http.StatusOK {
		t.Fatalf("POST /api/methods/ranking status = %d, want 200", recRank.Code)
	}
	if !strings.Contains(recRank.Body.String(), `"items":[]`) {
		t.Errorf("expected \"items\":[] in raw JSON, got: %s", recRank.Body.String())
	}
}

func TestAnalyticsAPIs_ErrorMappingsAndTrustProxyHeaders(t *testing.T) {
	endpoints := []string{"/api/search/histogram", "/api/methods/ranking"}

	t.Run("400 on invalid inputs", func(t *testing.T) {
		vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer vlSrv.Close()

		h, _ := newTestHandler(t, vlSrv.URL, 2*time.Second, 8)
		invalidBodies := []string{
			`{"start":"2026-06-15T12:00:00Z","end":"2026-06-14T12:00:00Z"}`,
			`{"start":"2026-05-01T00:00:00Z","end":"2026-06-15T00:00:00Z"}`,
			`{"env":"prod","environment":"staging"}`,
			`{"controller_class":"com.demo\n| delete"}`,
			`{"unknown_field":1}`,
		}
		for _, ep := range endpoints {
			for _, body := range invalidBodies {
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, ep, strings.NewReader(body)))
				if rec.Code != http.StatusBadRequest {
					t.Errorf("%s body %s: status = %d, want 400", ep, body, rec.Code)
				}
			}
		}

		// ranking 专属非法 sort_by 与负 limit 校验
		for _, body := range []string{`{"sort_by":"invalid"}`, `{"limit":-5}`} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/methods/ranking", strings.NewReader(body)))
			if rec.Code != http.StatusBadRequest {
				t.Errorf("/api/methods/ranking body %s: status = %d, want 400", body, rec.Code)
			}
		}
	})

	t.Run("default trust_proxy_headers=false ignores invalid role, true returns 403", func(t *testing.T) {
		vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			if r.URL.Path == "/select/logsql/hits" {
				_, _ = w.Write([]byte(`{"hits":[]}`))
			}
		}))
		defer vlSrv.Close()

		hDefault, _ := newTestHandlerWithTrustProxy(t, vlSrv.URL, 2*time.Second, 8, false)
		hTrusted, _ := newTestHandlerWithTrustProxy(t, vlSrv.URL, 2*time.Second, 8, true)

		for _, ep := range endpoints {
			reqDefault := httptest.NewRequest(http.MethodPost, ep, strings.NewReader(`{}`))
			reqDefault.Header.Set("X-LogLens-Role", "guest")
			recDefault := httptest.NewRecorder()
			hDefault.ServeHTTP(recDefault, reqDefault)
			if recDefault.Code != http.StatusOK {
				t.Errorf("%s (trust=false): status = %d, want 200", ep, recDefault.Code)
			}

			reqTrusted := httptest.NewRequest(http.MethodPost, ep, strings.NewReader(`{}`))
			reqTrusted.Header.Set("X-LogLens-Role", "guest")
			recTrusted := httptest.NewRecorder()
			hTrusted.ServeHTTP(recTrusted, reqTrusted)
			if recTrusted.Code != http.StatusForbidden {
				t.Errorf("%s (trust=true): status = %d, want 403", ep, recTrusted.Code)
			}
		}
	})

	t.Run("504 timeout, 503 unavailable, 429 concurrency limit", func(t *testing.T) {
		for _, ep := range endpoints {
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
			hSlow.ServeHTTP(recTimeout, httptest.NewRequest(http.MethodPost, ep, strings.NewReader(`{}`)))
			slowSrv.Close()
			if recTimeout.Code != http.StatusGatewayTimeout {
				t.Fatalf("%s timeout status = %d, want 504", ep, recTimeout.Code)
			}
			var errResp errorResponse
			if err := json.Unmarshal(recTimeout.Body.Bytes(), &errResp); err != nil || errResp.Code != string(victorialogs.KindTimeout) {
				t.Errorf("%s timeout error code = %q, want %q", ep, errResp.Code, victorialogs.KindTimeout)
			}

			// 503 不可达
			deadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
			deadURL := deadSrv.URL
			deadSrv.Close()
			hDead, _ := newTestHandler(t, deadURL, time.Second, 4)
			recUnavail := httptest.NewRecorder()
			hDead.ServeHTTP(recUnavail, httptest.NewRequest(http.MethodPost, ep, strings.NewReader(`{}`)))
			if recUnavail.Code != http.StatusServiceUnavailable {
				t.Fatalf("%s unavailable status = %d, want 503", ep, recUnavail.Code)
			}

			// 429 并发上限
			started := make(chan struct{})
			release := make(chan struct{})
			concSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(started)
				<-release
				w.WriteHeader(http.StatusOK)
				if r.URL.Path == "/select/logsql/hits" {
					_, _ = w.Write([]byte(`{"hits":[]}`))
				}
			}))
			hConc, _ := newTestHandler(t, concSrv.URL, 2*time.Second, 1)

			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				rec1 := httptest.NewRecorder()
				hConc.ServeHTTP(rec1, httptest.NewRequest(http.MethodPost, ep, strings.NewReader(`{}`)))
			}()

			<-started
			rec2 := httptest.NewRecorder()
			hConc.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, ep, strings.NewReader(`{}`)))
			close(release)
			wg.Wait()
			concSrv.Close()

			if rec2.Code != http.StatusTooManyRequests {
				t.Fatalf("%s concurrency status = %d, want 429; body = %s", ep, rec2.Code, rec2.Body.String())
			}
		}
	})
}
