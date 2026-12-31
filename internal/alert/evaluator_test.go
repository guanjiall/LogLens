package alert

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guanjiall/LogLens/internal/store"
)

// fakeQueryClient 为告警评估器单测提供可控的 VictoriaLogs 查询桩。
type fakeQueryClient struct {
	mu            sync.Mutex
	statsRows     []map[string]any
	countVal      int64
	lastStatsQ    string
	lastCountQ    string
	queryCalls    int
	statsOverride func(query string) ([]map[string]any, error)
}

func (f *fakeQueryClient) StatsQuery(_ context.Context, statsQuery string) ([]map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastStatsQ = statsQuery
	f.queryCalls++
	if f.statsOverride != nil {
		return f.statsOverride(statsQuery)
	}
	return f.statsRows, nil
}

func (f *fakeQueryClient) Count(_ context.Context, countQuery string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastCountQ = countQuery
	f.queryCalls++
	return f.countVal, nil
}

func TestValidateAndMaskWebhookURL(t *testing.T) {
	// 合法地址（含本地 httptest 地址与占位地址）
	for _, valid := range []string{
		"https://example.invalid/webhook",
		"http://127.0.0.1:18080/hook?token=abc",
	} {
		if _, err := ValidateWebhookURL(valid); err != nil {
			t.Errorf("ValidateWebhookURL(%q) 期望合法，实际报错: %v", valid, err)
		}
	}

	// 非法地址
	for _, invalid := range []string{
		"",
		"ftp://example.invalid/webhook",
		"javascript:alert(1)",
		"https:///missing-host",
		"https://example.invalid/hook\nheader",
	} {
		if _, err := ValidateWebhookURL(invalid); err == nil {
			t.Errorf("ValidateWebhookURL(%q) 期望报错，实际通过", invalid)
		}
	}

	// 脱敏验证：不得暴露路径令牌、查询参数值或认证凭据
	raw := "https://user:pass@hooks.example.invalid/services/T000/B000/SECRET_TOKEN?access_token=xyz123&sign=secret"
	masked := MaskWebhookURL(raw)
	for _, forbidden := range []string{"user", "pass", "T000", "B000", "SECRET_TOKEN", "xyz123", "secret"} {
		if strings.Contains(masked, forbidden) {
			t.Errorf("MaskWebhookURL 泄露了敏感片段 %q，结果: %q", forbidden, masked)
		}
	}
	if !strings.Contains(masked, "hooks.example.invalid") || !strings.Contains(masked, "***") {
		t.Errorf("MaskWebhookURL 结果不符合预期: %q", masked)
	}
}

func TestEvaluator_AllThreeRuleTypesAndErrorRateZeroTotal(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("打开内存 SQLite 失败: %v", err)
	}
	defer st.Close()

	var (
		mu       sync.Mutex
		received []WebhookPayload
	)
	webhookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p WebhookPayload
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		received = append(received, p)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer webhookSrv.Close()

	// 创建 3 种规则
	rCount, err := st.CreateAlertRule(ctx, store.AlertRule{
		Name: "订单错误数告警", RuleType: store.AlertRuleTypeErrorCount,
		Service: "order-service", Env: "prod",
		WindowMinutes: 5, Threshold: 10, CooldownMinutes: 10,
		WebhookURL: webhookSrv.URL + "/count", Enabled: true,
	})
	if err != nil {
		t.Fatalf("创建 error_count 规则失败: %v", err)
	}
	rRate, err := st.CreateAlertRule(ctx, store.AlertRule{
		Name: "支付错误率告警", RuleType: store.AlertRuleTypeErrorRate,
		Service: "payment-service", Env: "prod",
		WindowMinutes: 5, Threshold: 15, CooldownMinutes: 10,
		WebhookURL: webhookSrv.URL + "/rate", Enabled: true,
	})
	if err != nil {
		t.Fatalf("创建 error_rate 规则失败: %v", err)
	}
	rKw, err := st.CreateAlertRule(ctx, store.AlertRule{
		Name: "中文关键词告警", RuleType: store.AlertRuleTypeKeyword,
		Service: "gateway-service", Env: "staging",
		Keyword: `数据库连接超时 "pool" | drop`,
		WindowMinutes: 10, Threshold: 2, CooldownMinutes: 10,
		WebhookURL: webhookSrv.URL + "/keyword", Enabled: true,
	})
	if err != nil {
		t.Fatalf("创建 keyword 规则失败: %v", err)
	}
	_ = rCount
	_ = rRate
	_ = rKw

	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	vl := &fakeQueryClient{
		statsOverride: func(q string) ([]map[string]any, error) {
			if strings.Contains(q, `service.name:="order-service"`) {
				return []map[string]any{{"total": json.Number("100"), "error_count": json.Number("12")}}, nil
			}
			// 先测试 total=0 时 error_rate 必须安全归零不触发
			return []map[string]any{{"total": json.Number("0"), "error_count": json.Number("0")}}, nil
		},
		countVal: 3,
	}

	eval := NewEvaluator(Options{
		Store: st,
		VL:    vl,
		Now:   func() time.Time { return fixedNow },
	})

	// 第 1 轮评估：order-service error_count(12>=10) 触发、gateway-service keyword(3>=2) 触发，
	// payment-service error_rate(total=0 -> 0% < 15%) 不触发。
	eval.EvaluateOnce(ctx)

	mu.Lock()
	gotCount := len(received)
	mu.Unlock()
	if gotCount != 2 {
		t.Fatalf("第 1 轮应触发 2 条 Webhook，实际触发 %d 条", gotCount)
	}
	if !strings.Contains(vl.lastCountQ, `_msg:"数据库连接超时 \"pool\" | drop"`) {
		t.Errorf("关键词查询未正确转义，实际查询: %q", vl.lastCountQ)
	}

	// 第 2 轮评估：给 payment-service 注入 20% 错误率（20/100 >= 15%），
	// 同时另外两条规则仍在 10 分钟静默期内，仅 payment-service 触发。
	vl.mu.Lock()
	vl.statsOverride = func(q string) ([]map[string]any, error) {
		if strings.Contains(q, `service.name:="payment-service"`) {
			return []map[string]any{{"total": json.Number("100"), "error_count": json.Number("20")}}, nil
		}
		return []map[string]any{{"total": json.Number("100"), "error_count": json.Number("15")}}, nil
	}
	vl.mu.Unlock()

	eval.EvaluateOnce(ctx)

	mu.Lock()
	gotCount = len(received)
	lastPayload := received[len(received)-1]
	mu.Unlock()
	if gotCount != 3 {
		t.Fatalf("第 2 轮累计应触发 3 条 Webhook，实际 %d 条", gotCount)
	}
	if lastPayload.RuleType != store.AlertRuleTypeErrorRate || lastPayload.MetricValue != 20 {
		t.Fatalf("error_rate 触发载荷异常: %+v", lastPayload)
	}
}

func TestEvaluator_CooldownAndWebhookFailureRecording(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("打开内存 SQLite 失败: %v", err)
	}
	defer st.Close()

	var (
		statusCode atomic.Int32
		hitCount   atomic.Int32
	)
	statusCode.Store(http.StatusOK)

	webhookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitCount.Add(1)
		code := int(statusCode.Load())
		w.WriteHeader(code)
		if code >= 400 {
			_, _ = w.Write([]byte("upstream webhook rejected"))
		}
	}))
	defer webhookSrv.Close()

	rule, err := st.CreateAlertRule(ctx, store.AlertRule{
		Name: "冷却期测试规则", RuleType: store.AlertRuleTypeErrorCount,
		Service: "billing-service", Env: "prod",
		WindowMinutes: 5, Threshold: 5, CooldownMinutes: 10,
		WebhookURL: webhookSrv.URL, Enabled: true,
	})
	if err != nil {
		t.Fatalf("创建规则失败: %v", err)
	}

	currentNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	vl := &fakeQueryClient{
		statsRows: []map[string]any{{"total": json.Number("50"), "error_count": json.Number("8")}},
	}
	eval := NewEvaluator(Options{
		Store: st,
		VL:    vl,
		Now:   func() time.Time { return currentNow },
	})

	// T+0m：首次触发成功
	eval.EvaluateOnce(ctx)
	if hitCount.Load() != 1 {
		t.Fatalf("T+0m 应触发 1 次 Webhook，实际 %d", hitCount.Load())
	}

	// T+5m（静默期内）：不应重复触发
	currentNow = currentNow.Add(5 * time.Minute)
	eval.EvaluateOnce(ctx)
	if hitCount.Load() != 1 {
		t.Fatalf("静默期内不应重复发送 Webhook，实际调用次数 %d", hitCount.Load())
	}

	// T+10m（静默期结束）且 Webhook 返回 500：应再次触发并记录 webhook_failed
	statusCode.Store(http.StatusInternalServerError)
	currentNow = currentNow.Add(5 * time.Minute)
	eval.EvaluateOnce(ctx)
	if hitCount.Load() != 2 {
		t.Fatalf("静默期过期后应再次发送 Webhook，实际调用次数 %d", hitCount.Load())
	}

	// 查询 alert_events 验证记录完整性
	hist, err := st.QueryAlertEvents(ctx, store.AlertEventQuery{RuleID: &rule.ID, Limit: 10})
	if err != nil {
		t.Fatalf("查询告警历史失败: %v", err)
	}
	if hist.Total != 2 {
		t.Fatalf("历史记录数 = %d，期望 2", hist.Total)
	}
	if hist.Items[0].Status != store.AlertEventStatusWebhookFailed || hist.Items[0].WebhookStatusCode != 500 {
		t.Fatalf("最新事件应为 webhook_failed(500)，实际: %+v", hist.Items[0])
	}
	if hist.Items[1].Status != store.AlertEventStatusFiring || hist.Items[1].WebhookStatusCode != 200 {
		t.Fatalf("首次事件应为 firing(200)，实际: %+v", hist.Items[1])
	}
}

func TestEvaluator_StartAndGracefulStop(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("打开内存 SQLite 失败: %v", err)
	}
	defer st.Close()

	vl := &fakeQueryClient{}
	eval := NewEvaluator(Options{
		Store:    st,
		VL:       vl,
		Interval: 15 * time.Millisecond,
	})

	ctx, cancel := context.WithCancel(context.Background())
	eval.Start(ctx)
	time.Sleep(40 * time.Millisecond)
	cancel()
	eval.Stop()
	// 再次调用 Stop 应安全幂等
	eval.Stop()
}
