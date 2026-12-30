package victorialogs

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestClientQuery_NDJSONAndEmpty(t *testing.T) {
	t.Run("parses multiple NDJSON lines", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/select/logsql/query" {
				t.Errorf("path = %q, want /select/logsql/query", r.URL.Path)
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{\"_time\":\"2026-06-15T10:00:00Z\",\"_msg\":\"订单创建失败\",\"service.name\":\"order-service\"}\n" +
				"{\"_time\":\"2026-06-15T09:59:00Z\",\"_msg\":\"支付回调验签异常\",\"service.name\":\"payment-service\"}\n"))
		}))
		defer srv.Close()

		client := NewClient(Options{BaseURL: srv.URL, QueryTimeout: 2 * time.Second})
		rows, err := client.Query(context.Background(), `_time:[2026-06-14T00:00:00Z, 2026-06-15T00:00:00Z]`, 50)
		if err != nil {
			t.Fatalf("Query() unexpected error: %v", err)
		}
		if len(rows) != 2 {
			t.Fatalf("len(rows) = %d, want 2", len(rows))
		}
		if rows[0]["_msg"] != "订单创建失败" {
			t.Errorf("rows[0][_msg] = %v, want 订单创建失败", rows[0]["_msg"])
		}
	})

	t.Run("empty body returns empty non-nil slice", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		client := NewClient(Options{BaseURL: srv.URL})
		rows, err := client.Query(context.Background(), `_time:[2026-06-14T00:00:00Z, 2026-06-15T00:00:00Z]`, 50)
		if err != nil {
			t.Fatalf("Query() unexpected error: %v", err)
		}
		if rows == nil || len(rows) != 0 {
			t.Fatalf("expected non-nil empty slice, got %#v", rows)
		}
	})
}

func TestClientCountAndFieldValues(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/select/logsql/query":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{\"total\":\"128\"}\n"))
		case "/select/logsql/field_values":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"values":[{"value":"OrderController","hits":42},{"value":"","hits":3},{"value":"PaymentController","hits":"17"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewClient(Options{BaseURL: srv.URL})

	total, err := client.Count(context.Background(), `_time:[2026-06-14T00:00:00Z, 2026-06-15T00:00:00Z] | stats count() as total`)
	if err != nil {
		t.Fatalf("Count() unexpected error: %v", err)
	}
	if total != 128 {
		t.Errorf("total = %d, want 128", total)
	}

	vals, err := client.FieldValues(context.Background(), `_time:[2026-06-14T00:00:00Z, 2026-06-15T00:00:00Z]`, "app.controller", 100)
	if err != nil {
		t.Fatalf("FieldValues() unexpected error: %v", err)
	}
	if len(vals) != 2 {
		t.Fatalf("len(vals) = %d, want 2 (empty value filtered)", len(vals))
	}
	if vals[0].Value != "OrderController" || vals[0].Hits != 42 {
		t.Errorf("vals[0] = %+v, want OrderController/42", vals[0])
	}
	if vals[1].Value != "PaymentController" || vals[1].Hits != 17 {
		t.Errorf("vals[1] = %+v, want PaymentController/17", vals[1])
	}
}

func TestClientHitsAndStatsQuery(t *testing.T) {
	t.Run("parses multi-series hits response", func(t *testing.T) {
		var gotStep, gotField, gotQuery string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/select/logsql/hits" {
				t.Errorf("path = %q, want /select/logsql/hits", r.URL.Path)
			}
			_ = r.ParseForm()
			gotStep = r.FormValue("step")
			gotField = r.FormValue("field")
			gotQuery = r.FormValue("query")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{
				"hits": [
					{
						"fields": {"severity_text": "ERROR"},
						"timestamps": ["2026-06-15T10:00:00Z", "2026-06-15T11:00:00Z"],
						"values": [3, "5"],
						"total": 8
					},
					{
						"fields": {"severity_text": "INFO"},
						"timestamps": ["2026-06-15T10:00:00Z", "2026-06-15T11:00:00Z"],
						"values": [10, 20],
						"total": 30
					}
				]
			}`))
		}))
		defer srv.Close()

		client := NewClient(Options{BaseURL: srv.URL})
		start := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
		end := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		series, err := client.Hits(context.Background(), `_time:[2026-06-15T10:00:00Z, 2026-06-15T12:00:00Z]`, start, end, "1h", []string{"severity_text"})
		if err != nil {
			t.Fatalf("Hits() unexpected error: %v", err)
		}
		if gotStep != "1h" || gotField != "severity_text" || gotQuery == "" {
			t.Errorf("unexpected form params: step=%q field=%q query=%q", gotStep, gotField, gotQuery)
		}
		if len(series) != 2 {
			t.Fatalf("len(series) = %d, want 2", len(series))
		}
		if series[0].Fields["severity_text"] != "ERROR" || len(series[0].Values) != 2 || series[0].Values[1] != 5 || series[0].Total != 8 {
			t.Errorf("unexpected series[0]: %+v", series[0])
		}
	})

	t.Run("empty hits returns non-nil empty slice", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"hits":[]}`))
		}))
		defer srv.Close()

		client := NewClient(Options{BaseURL: srv.URL})
		series, err := client.Hits(context.Background(), `_time:1h`, time.Time{}, time.Time{}, "5m", []string{"severity_text"})
		if err != nil {
			t.Fatalf("Hits() unexpected error: %v", err)
		}
		if series == nil || len(series) != 0 {
			t.Fatalf("expected non-nil empty slice, got %#v", series)
		}
	})

	t.Run("StatsQuery omits form limit parameter", func(t *testing.T) {
		var hasLimit bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseForm()
			_, hasLimit = r.Form["limit"]
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"service.name":"order-service","total":"10","error":"2"}` + "\n"))
		}))
		defer srv.Close()

		client := NewClient(Options{BaseURL: srv.URL})
		rows, err := client.StatsQuery(context.Background(), `_time:1h | stats by (service.name) count() as total`)
		if err != nil {
			t.Fatalf("StatsQuery() unexpected error: %v", err)
		}
		if hasLimit {
			t.Errorf("StatsQuery should not send form limit parameter")
		}
		if len(rows) != 1 || rows[0]["service.name"] != "order-service" {
			t.Errorf("unexpected StatsQuery rows: %+v", rows)
		}
	})
}

func TestClientErrorMapping(t *testing.T) {
	t.Run("timeout maps to 504", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-time.After(300 * time.Millisecond):
				w.WriteHeader(http.StatusOK)
			case <-r.Context().Done():
			}
		}))
		defer srv.Close()

		client := NewClient(Options{BaseURL: srv.URL, QueryTimeout: 40 * time.Millisecond})
		_, err := client.Query(context.Background(), `_time:1h`, 10)
		var vlErr *Error
		if !errors.As(err, &vlErr) {
			t.Fatalf("expected *Error, got %v", err)
		}
		if vlErr.Kind != KindTimeout || vlErr.HTTPStatus() != http.StatusGatewayTimeout {
			t.Errorf("got kind=%s status=%d, want timeout/504", vlErr.Kind, vlErr.HTTPStatus())
		}
	})

	t.Run("unavailable server maps to 503", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		closedURL := srv.URL
		srv.Close()

		client := NewClient(Options{BaseURL: closedURL, QueryTimeout: time.Second})
		_, err := client.Query(context.Background(), `_time:1h`, 10)
		var vlErr *Error
		if !errors.As(err, &vlErr) {
			t.Fatalf("expected *Error, got %v", err)
		}
		if vlErr.Kind != KindUnavailable || vlErr.HTTPStatus() != http.StatusServiceUnavailable {
			t.Errorf("got kind=%s status=%d, want unavailable/503", vlErr.Kind, vlErr.HTTPStatus())
		}
	})

	t.Run("concurrency limit maps to 429", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(started)
			<-release
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		client := NewClient(Options{
			BaseURL:              srv.URL,
			QueryTimeout:         2 * time.Second,
			MaxConcurrentQueries: 1,
		})

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = client.Query(context.Background(), `_time:1h`, 10)
		}()

		<-started
		_, err := client.Query(context.Background(), `_time:1h`, 10)
		close(release)
		wg.Wait()

		var vlErr *Error
		if !errors.As(err, &vlErr) {
			t.Fatalf("expected *Error, got %v", err)
		}
		if vlErr.Kind != KindTooManyRequests || vlErr.HTTPStatus() != http.StatusTooManyRequests {
			t.Errorf("got kind=%s status=%d, want too_many_requests/429", vlErr.Kind, vlErr.HTTPStatus())
		}
	})

	t.Run("upstream 400 and 403 map accurately", func(t *testing.T) {
		cases := []struct {
			status   int
			wantKind ErrorKind
			wantHTTP int
		}{
			{http.StatusBadRequest, KindInvalidQuery, http.StatusBadRequest},
			{http.StatusForbidden, KindForbidden, http.StatusForbidden},
		}

		for _, tc := range cases {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "upstream error", tc.status)
			}))
			client := NewClient(Options{BaseURL: srv.URL})
			_, err := client.Query(context.Background(), `_time:1h`, 10)
			srv.Close()

			var vlErr *Error
			if !errors.As(err, &vlErr) {
				t.Fatalf("status %d: expected *Error, got %v", tc.status, err)
			}
			if vlErr.Kind != tc.wantKind || vlErr.HTTPStatus() != tc.wantHTTP {
				t.Errorf("status %d: got kind=%s http=%d, want %s/%d",
					tc.status, vlErr.Kind, vlErr.HTTPStatus(), tc.wantKind, tc.wantHTTP)
			}
		}
	})
}
