package logsql

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateTraceID(t *testing.T) {
	validCases := []string{
		"4bf92f3577b34da6a3ce929d0e0e4736",
		"trace-demo-001",
		"trace_2026_06_15.01:abc",
		"A1B2C3D4-E5F6-7890-ABCD-EF1234567890",
	}
	for _, tc := range validCases {
		got, err := ValidateTraceID(tc)
		if err != nil {
			t.Errorf("ValidateTraceID(%q) unexpected error: %v", tc, err)
		}
		if got != tc {
			t.Errorf("ValidateTraceID(%q) = %q, want %q", tc, got, tc)
		}
	}

	invalidCases := []struct {
		name string
		raw  string
	}{
		{name: "空字符串", raw: ""},
		{name: "纯空白", raw: "   "},
		{name: "包含空格", raw: "trace 123"},
		{name: "前导空格", raw: " trace-1"},
		{name: "尾随空格", raw: "trace-1 "},
		{name: "包含管道符注入", raw: `abc" | stats count()`},
		{name: "包含引号", raw: `trace"123`},
		{name: "包含反斜杠", raw: `trace\123`},
		{name: "包含换行符", raw: "trace\n123"},
		{name: "包含斜杠", raw: "trace/123"},
		{name: "超过最大长度", raw: strings.Repeat("a", maxTraceIDRunes+1)},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ValidateTraceID(tc.raw)
			if err == nil {
				t.Fatalf("ValidateTraceID(%q) expected error, got nil", tc.raw)
			}
			var ve *ValidationError
			if !errors.As(err, &ve) {
				t.Errorf("expected *ValidationError, got %T: %v", err, err)
			}
		})
	}
}

func TestBuildTraceQuery(t *testing.T) {
	t.Run("默认限制与按时间正序构造安全 LogsQL", func(t *testing.T) {
		q, err := BuildTraceQuery("4bf92f3577b34da6a3ce929d0e0e4736", 0)
		if err != nil {
			t.Fatalf("BuildTraceQuery() unexpected error: %v", err)
		}
		want := `trace_id:="4bf92f3577b34da6a3ce929d0e0e4736" | sort by (_time asc) | limit 500`
		if q != want {
			t.Errorf("BuildTraceQuery() = %q, want %q", q, want)
		}
	})

	t.Run("超上限 limit 自动截断至 MaxTraceLimit", func(t *testing.T) {
		q, err := BuildTraceQuery("trace-demo-999", 5000)
		if err != nil {
			t.Fatalf("BuildTraceQuery() unexpected error: %v", err)
		}
		want := `trace_id:="trace-demo-999" | sort by (_time asc) | limit 1000`
		if q != want {
			t.Errorf("BuildTraceQuery() = %q, want %q", q, want)
		}
	})

	t.Run("负数 limit 与非法 trace_id 返回校验错误", func(t *testing.T) {
		if _, err := BuildTraceQuery("trace-demo-1", -1); err == nil {
			t.Error("expected error for negative limit")
		}
		if _, err := BuildTraceQuery("bad|pipe", 100); err == nil {
			t.Error("expected error for invalid trace_id")
		}
	})
}
