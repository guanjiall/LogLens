package logsql

import (
	"strings"
	"testing"
	"time"
)

func TestBuildAlertErrorStatsQuery(t *testing.T) {
	start := time.Date(2026, 6, 15, 11, 55, 0, 0, time.UTC)
	end := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	q, err := BuildAlertErrorStatsQuery(start, end, "order-service", "prod")
	if err != nil {
		t.Fatalf("BuildAlertErrorStatsQuery 意外报错: %v", err)
	}

	for _, want := range []string{
		`_time:[2026-06-15T11:55:00Z, 2026-06-15T12:00:00Z]`,
		`deployment.environment.name:="prod"`,
		`service.name:="order-service"`,
		`| stats count() as total, count() if (severity_text:in("ERROR", "FATAL")) as error_count`,
	} {
		if !strings.Contains(q, want) {
			t.Errorf("生成的 LogsQL 缺少期望片段 %q，实际: %q", want, q)
		}
	}

	// 不指定 service 和 env 时也应生成合法查询
	qAll, err := BuildAlertErrorStatsQuery(start, end, "", "")
	if err != nil {
		t.Fatalf("BuildAlertErrorStatsQuery(空作用域) 意外报错: %v", err)
	}
	if strings.Contains(qAll, "service.name") || strings.Contains(qAll, "deployment.environment.name") {
		t.Errorf("空作用域不应包含 service/env 过滤条件，实际: %q", qAll)
	}
}

func TestBuildAlertKeywordCountQuery_SafeEscaping(t *testing.T) {
	start := time.Date(2026, 6, 15, 11, 55, 0, 0, time.UTC)
	end := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	// 包含中文、双引号、反斜杠与管道符注入尝试
	rawKeyword := `支付网关超时 "E500" \ | delete_all`
	q, err := BuildAlertKeywordCountQuery(start, end, "payment-service", "staging", rawKeyword)
	if err != nil {
		t.Fatalf("BuildAlertKeywordCountQuery 意外报错: %v", err)
	}

	wantKeywordFragment := `_msg:"支付网关超时 \"E500\" \\ | delete_all"`
	if !strings.Contains(q, wantKeywordFragment) {
		t.Errorf("关键词未按安全规则转义：期望包含 %q，实际: %q", wantKeywordFragment, q)
	}
	if !strings.Contains(q, `service.name:="payment-service"`) {
		t.Errorf("缺少服务作用域过滤，实际: %q", q)
	}
	if !strings.Contains(q, `deployment.environment.name:="staging"`) {
		t.Errorf("缺少环境作用域过滤，实际: %q", q)
	}
	if !strings.HasSuffix(q, ` | stats count() as total`) {
		t.Errorf("缺少计数统计管道后缀，实际: %q", q)
	}

	// 空关键词必须被拒绝
	if _, err := BuildAlertKeywordCountQuery(start, end, "payment-service", "staging", "   "); err == nil {
		t.Fatalf("空关键词应返回校验错误")
	}
}
