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
			// Verify no unquoted pipe exists in filter-only query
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
