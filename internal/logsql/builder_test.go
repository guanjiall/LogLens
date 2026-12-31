package logsql

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestResolveTimeRange(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	t.Run("defaults to last 24h when omitted", func(t *testing.T) {
		start, end, err := ResolveTimeRange("", "", now)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !end.Equal(now) {
			t.Errorf("end = %v, want %v", end, now)
		}
		if !start.Equal(now.Add(-24 * time.Hour)) {
			t.Errorf("start = %v, want %v", start, now.Add(-24*time.Hour))
		}
	})

	t.Run("valid explicit RFC3339 range", func(t *testing.T) {
		start, end, err := ResolveTimeRange("2026-06-14T00:00:00Z", "2026-06-15T00:00:00Z", now)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if end.Sub(start) != 24*time.Hour {
			t.Errorf("duration = %v, want 24h", end.Sub(start))
		}
	})

	t.Run("rejects start >= end", func(t *testing.T) {
		_, _, err := ResolveTimeRange("2026-06-15T12:00:00Z", "2026-06-15T12:00:00Z", now)
		var ve *ValidationError
		if !errors.As(err, &ve) {
			t.Fatalf("expected ValidationError, got %v", err)
		}
	})

	t.Run("rejects range exceeding 30 days", func(t *testing.T) {
		_, _, err := ResolveTimeRange("2026-05-01T00:00:00Z", "2026-06-15T00:00:00Z", now)
		var ve *ValidationError
		if !errors.As(err, &ve) {
			t.Fatalf("expected ValidationError, got %v", err)
		}
	})

	t.Run("rejects malformed timestamp", func(t *testing.T) {
		_, _, err := ResolveTimeRange("not-a-timestamp", "2026-06-15T00:00:00Z", now)
		var ve *ValidationError
		if !errors.As(err, &ve) {
			t.Fatalf("expected ValidationError, got %v", err)
		}
	})
}

func TestBuildSearchQuery_CanonicalAndChineseKeyword(t *testing.T) {
	start := time.Date(2026, 6, 14, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)

	q, err := BuildSearchQuery(Filter{
		Start:      start,
		End:        end,
		Env:        "prod",
		Service:    "order-service",
		Controller: "OrderController",
		Method:     "createOrder",
		Level:      "error",
		Keyword:    "订单创建失败",
		TraceID:    "4bf92f3577b34da6a3ce929d0e0e4736",
		RequestID:  "req-demo-123456",
		Limit:      25,
		Offset:     50,
	})
	if err != nil {
		t.Fatalf("BuildSearchQuery() unexpected error: %v", err)
	}

	wantSubstrings := []string{
		`_time:[2026-06-14T00:00:00Z, 2026-06-15T00:00:00Z]`,
		`deployment.environment.name:="prod"`,
		`service.name:="order-service"`,
		`app.controller:="OrderController"`,
		`app.handler_method:="createOrder"`,
		`severity_text:="ERROR"`,
		`trace_id:="4bf92f3577b34da6a3ce929d0e0e4736"`,
		`request_id:="req-demo-123456"`,
		`_msg:"订单创建失败"`,
		`| sort by (_time desc) | offset 50 | limit 25`,
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(q, want) {
			t.Errorf("query %q missing expected clause %q", q, want)
		}
	}
}

func TestBuildFilterQuery_InjectionPrevention(t *testing.T) {
	start := time.Date(2026, 6, 14, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name      string
		filter    Filter
		wantMatch string
	}{
		{
			name: "pipe injection in keyword",
			filter: Filter{
				Start:   start,
				End:     end,
				Keyword: `foo | delete`,
			},
			wantMatch: `_msg:"foo | delete"`,
		},
		{
			name: "quote and OR wildcard injection in service",
			filter: Filter{
				Start:   start,
				End:     end,
				Service: `order-service" OR *`,
			},
			wantMatch: `service.name:="order-service\" OR *"`,
		},
		{
			name: "backslash and quote escape attempt in controller",
			filter: Filter{
				Start:      start,
				End:        end,
				Controller: `OrderController\" | stats count()`,
			},
			wantMatch: `app.controller:="OrderController\\\" | stats count()"`,
		},
		{
			name: "colon and wildcard in keyword",
			filter: Filter{
				Start:   start,
				End:     end,
				Keyword: `支付回调验签异常: * | drop _msg`,
			},
			wantMatch: `_msg:"支付回调验签异常: * | drop _msg"`,
		},
		{
			name: "newline in keyword is escaped inside quotes",
			filter: Filter{
				Start:   start,
				End:     end,
				Keyword: "line1\n| delete",
			},
			wantMatch: `_msg:"line1\n| delete"`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			q, err := BuildFilterQuery(tc.filter)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !strings.Contains(q, tc.wantMatch) {
				t.Errorf("query = %q, want substring %q", q, tc.wantMatch)
			}
			// 验证纯过滤查询中不存在未加引号的管道符
			inQuote := false
			escaped := false
			for _, r := range q {
				if escaped {
					escaped = false
					continue
				}
				if r == '\\' && inQuote {
					escaped = true
					continue
				}
				if r == '"' {
					inQuote = !inQuote
					continue
				}
				if r == '|' && !inQuote {
					t.Errorf("found unquoted pipe in filter query: %q", q)
				}
			}
			if inQuote {
				t.Errorf("unbalanced quotes in query: %q", q)
			}
		})
	}
}

func TestNormalizeAndValidate_RejectsInvalidInputs(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name   string
		filter Filter
	}{
		{
			name:   "invalid severity level",
			filter: Filter{Level: "CRITICAL"},
		},
		{
			name:   "newline in service field",
			filter: Filter{Service: "order-service\n| delete"},
		},
		{
			name:   "null byte in keyword",
			filter: Filter{Keyword: "order\x00failed"},
		},
		{
			name:   "negative limit",
			filter: Filter{Limit: -1},
		},
		{
			name:   "negative offset",
			filter: Filter{Offset: -5},
		},
		{
			name:   "offset exceeds maximum",
			filter: Filter{Offset: MaxOffset + 1},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NormalizeAndValidate(tc.filter, now)
			var ve *ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("expected ValidationError for %s, got %v", tc.name, err)
			}
		})
	}
}

func TestNormalizeAndValidate_LimitClampingAndLevelAll(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	nf, err := NormalizeAndValidate(Filter{
		Level: "all",
		Limit: 9999,
	}, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if nf.Level != "" {
		t.Errorf("Level = %q, want empty for ALL", nf.Level)
	}
	if nf.Limit != MaxLimit {
		t.Errorf("Limit = %d, want clamped %d", nf.Limit, MaxLimit)
	}

	nfDefault, err := NormalizeAndValidate(Filter{}, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if nfDefault.Limit != DefaultLimit {
		t.Errorf("default Limit = %d, want %d", nfDefault.Limit, DefaultLimit)
	}
}

func TestResolveHistogramInterval(t *testing.T) {
	base := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name        string
		span        time.Duration
		wantLabel   string
		wantSeconds int64
	}{
		{name: "5m custom range", span: 5 * time.Minute, wantLabel: "1m", wantSeconds: 60},
		{name: "exact 15m", span: 15 * time.Minute, wantLabel: "1m", wantSeconds: 60},
		{name: "45m custom range", span: 45 * time.Minute, wantLabel: "5m", wantSeconds: 300},
		{name: "exact 1h", span: time.Hour, wantLabel: "5m", wantSeconds: 300},
		{name: "3h custom range", span: 3 * time.Hour, wantLabel: "15m", wantSeconds: 900},
		{name: "exact 6h", span: 6 * time.Hour, wantLabel: "15m", wantSeconds: 900},
		{name: "exact 12h", span: 12 * time.Hour, wantLabel: "30m", wantSeconds: 1800},
		{name: "exact 24h default", span: 24 * time.Hour, wantLabel: "1h", wantSeconds: 3600},
		{name: "2d custom range", span: 48 * time.Hour, wantLabel: "3h", wantSeconds: 10800},
		{name: "exact 3d", span: 72 * time.Hour, wantLabel: "3h", wantSeconds: 10800},
		{name: "5d custom range", span: 5 * 24 * time.Hour, wantLabel: "6h", wantSeconds: 21600},
		{name: "exact 7d", span: 7 * 24 * time.Hour, wantLabel: "6h", wantSeconds: 21600},
		{name: "14d custom range", span: 14 * 24 * time.Hour, wantLabel: "1d", wantSeconds: 86400},
		{name: "max 30d", span: 30 * 24 * time.Hour, wantLabel: "1d", wantSeconds: 86400},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveHistogramInterval(base.Add(-tc.span), base)
			if got.Label != tc.wantLabel || got.Seconds != tc.wantSeconds {
				t.Errorf("ResolveHistogramInterval(%v) = %+v, want label=%s seconds=%d",
					tc.span, got, tc.wantLabel, tc.wantSeconds)
			}
			if got.Duration != time.Duration(tc.wantSeconds)*time.Second {
				t.Errorf("Duration = %v, want %v", got.Duration, time.Duration(tc.wantSeconds)*time.Second)
			}
		})
	}
}

func TestNormalizeRankingOptions(t *testing.T) {
	t.Run("defaults and clamping", func(t *testing.T) {
		limit, sortBy, err := NormalizeRankingOptions(0, "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if limit != DefaultRankingLimit || sortBy != RankingSortError {
			t.Errorf("got (%d, %q), want (%d, %q)", limit, sortBy, DefaultRankingLimit, RankingSortError)
		}

		clamped, sortRate, err := NormalizeRankingOptions(500, " ERROR_RATE ")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if clamped != MaxRankingLimit || sortRate != RankingSortErrorRate {
			t.Errorf("got (%d, %q), want (%d, %q)", clamped, sortRate, MaxRankingLimit, RankingSortErrorRate)
		}
	})

	t.Run("rejects invalid limit and sort_by", func(t *testing.T) {
		if _, _, err := NormalizeRankingOptions(-1, "error"); err == nil {
			t.Errorf("expected error for negative limit")
		}
		if _, _, err := NormalizeRankingOptions(10, "latency"); err == nil {
			t.Errorf("expected error for unsupported sort_by")
		}
	})
}

func TestBuildMethodRankingQuery_CanonicalAndInjectionPrevention(t *testing.T) {
	start := time.Date(2026, 6, 14, 12, 0, 0, 0, time.UTC)
	end := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	q, err := BuildMethodRankingQuery(Filter{
		Start:           start,
		End:             end,
		Env:             "prod",
		Service:         "payment-service",
		Controller:      "PaymentController",
		ControllerClass: "com.demo.payment.controller.PaymentController",
		Keyword:         `支付回调验签异常 | delete`,
	}, RankingSortError)
	if err != nil {
		t.Fatalf("BuildMethodRankingQuery() unexpected error: %v", err)
	}

	wantClauses := []string{
		`deployment.environment.name:="prod"`,
		`service.name:="payment-service"`,
		`app.controller:="PaymentController"`,
		`app.controller_class:="com.demo.payment.controller.PaymentController"`,
		`_msg:"支付回调验签异常 | delete"`,
		`app.handler_method:*`,
		`| stats by (service.name, app.controller, app.controller_class, app.handler_method, app.handler_signature) count() as total, count() if (severity_text:in("ERROR", "FATAL")) as error`,
		`| sort by (error desc, total desc)`,
	}
	for _, want := range wantClauses {
		if !strings.Contains(q, want) {
			t.Errorf("ranking query %q missing %q", q, want)
		}
	}

	// 指定具体 method 时不应重复附加 app.handler_method:*，且按 total 排序应切换 sort 子句
	qByTotal, err := BuildMethodRankingQuery(Filter{
		Start:  start,
		End:    end,
		Method: "handleCallback",
	}, RankingSortTotal)
	if err != nil {
		t.Fatalf("BuildMethodRankingQuery(total) unexpected error: %v", err)
	}
	if strings.Contains(qByTotal, `app.handler_method:*`) {
		t.Errorf("expected no redundant app.handler_method:* when method is specified: %q", qByTotal)
	}
	if !strings.Contains(qByTotal, `| sort by (total desc, error desc)`) {
		t.Errorf("expected total desc sort clause, got %q", qByTotal)
	}
}

func TestBuildSearchQuery_OrderAndTraceID(t *testing.T) {
	start := time.Date(2026, 6, 14, 12, 0, 0, 0, time.UTC)
	end := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	qAsc, err := BuildSearchQuery(Filter{
		Start:   start,
		End:     end,
		TraceID: "4bf92f3577b34da6a3ce929d0e0e4736",
		Order:   "ASC",
		Limit:   100,
	})
	if err != nil {
		t.Fatalf("BuildSearchQuery(asc) unexpected error: %v", err)
	}
	if !strings.Contains(qAsc, `trace_id:="4bf92f3577b34da6a3ce929d0e0e4736"`) {
		t.Errorf("expected trace_id exact filter in query %q", qAsc)
	}
	if !strings.Contains(qAsc, `| sort by (_time asc)`) {
		t.Errorf("expected ascending sort clause in query %q", qAsc)
	}

	qDefault, err := BuildSearchQuery(Filter{
		Start: start,
		End:   end,
	})
	if err != nil {
		t.Fatalf("BuildSearchQuery(default) unexpected error: %v", err)
	}
	if !strings.Contains(qDefault, `| sort by (_time desc)`) {
		t.Errorf("expected default descending sort clause in query %q", qDefault)
	}

	if _, err := BuildSearchQuery(Filter{
		Start: start,
		End:   end,
		Order: "asc | delete",
	}); err == nil {
		t.Errorf("expected validation error for invalid order parameter")
	}
}

func TestBuildDisplayQueryAndExportQuery(t *testing.T) {
	start := time.Date(2026, 6, 14, 12, 0, 0, 0, time.UTC)
	end := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	f := Filter{
		Start:           start,
		End:             end,
		Env:             "prod",
		Service:         "order-service",
		Controller:      "OrderController",
		ControllerClass: "com.demo.order.controller.OrderController",
		Method:          "createOrder",
		Level:           "ERROR",
		Keyword:         `订单创建失败 "timeout" | drop`,
		Order:           "desc",
	}

	displayQ, err := BuildDisplayQuery(f)
	if err != nil {
		t.Fatalf("BuildDisplayQuery() unexpected error: %v", err)
	}
	for _, want := range []string{
		`deployment.environment.name:="prod"`,
		`service.name:="order-service"`,
		`app.controller:="OrderController"`,
		`app.controller_class:="com.demo.order.controller.OrderController"`,
		`app.handler_method:="createOrder"`,
		`severity_text:="ERROR"`,
		`_msg:"订单创建失败 \"timeout\" | drop"`,
		`| sort by (_time desc)`,
	} {
		if !strings.Contains(displayQ, want) {
			t.Errorf("BuildDisplayQuery() = %q, missing %q", displayQ, want)
		}
	}
	if strings.Contains(displayQ, "| limit") || strings.Contains(displayQ, "| offset") {
		t.Errorf("BuildDisplayQuery() should not include pagination limit/offset, got %q", displayQ)
	}

	exportQ, err := BuildExportQuery(f, 2001)
	if err != nil {
		t.Fatalf("BuildExportQuery() unexpected error: %v", err)
	}
	if !strings.Contains(exportQ, "| limit 2001") {
		t.Errorf("BuildExportQuery() = %q, expected | limit 2001", exportQ)
	}
	if strings.Contains(exportQ, "| offset") {
		t.Errorf("BuildExportQuery() should not include offset, got %q", exportQ)
	}

	if _, err := BuildExportQuery(f, 0); err == nil {
		t.Errorf("BuildExportQuery(0) expected validation error, got nil")
	}
}

func TestBuildDataQualityQuery_EscapingAndSafety(t *testing.T) {
	start := time.Date(2026, 6, 14, 12, 0, 0, 0, time.UTC)
	end := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	q, err := BuildDataQualityQuery(Filter{
		Start:   start,
		End:     end,
		Env:     `prod" | drop`,
		Service: `order-service" OR *`,
	})
	if err != nil {
		t.Fatalf("BuildDataQualityQuery() unexpected error: %v", err)
	}

	wantClauses := []string{
		`_time:[2026-06-14T12:00:00Z, 2026-06-15T12:00:00Z]`,
		`deployment.environment.name:="prod\" | drop"`,
		`service.name:="order-service\" OR *"`,
		`| stats by (service.name, deployment.environment.name)`,
		`count() as total_logs`,
		`max(_time) as last_log_time`,
		`count() if (severity_text:in("ERROR", "FATAL")) as error_logs`,
		`count() if (app.controller:"") as missing_controller_count`,
		`count() if (trace_id:"") as missing_trace_id_count`,
		`| sort by (total_logs desc) | limit 1000`,
	}
	for _, want := range wantClauses {
		if !strings.Contains(q, want) {
			t.Errorf("BuildDataQualityQuery() = %q, missing %q", q, want)
		}
	}

	// 包含控制字符或换行符的 env/service 必须被拒绝
	if _, err := BuildDataQualityQuery(Filter{
		Start:   start,
		End:     end,
		Service: "order-service\n| delete",
	}); err == nil {
		t.Errorf("expected validation error for newline in service")
	}
}


