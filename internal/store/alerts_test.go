package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestAlertRulesAndEventsStore(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "alerts.db")

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("初始化 SQLite 存储失败: %v", err)
	}

	// 重复打开同一数据库验证 v6 迁移幂等性
	if err := st.Close(); err != nil {
		t.Fatalf("关闭存储失败: %v", err)
	}
	st, err = Open(dbPath)
	if err != nil {
		t.Fatalf("二次打开存储（验证迁移幂等性）失败: %v", err)
	}
	defer st.Close()

	// 1. 创建规则
	rule1, err := st.CreateAlertRule(ctx, AlertRule{
		Name:            "订单服务错误数激增",
		RuleType:        AlertRuleTypeErrorCount,
		Service:         "order-service",
		Env:             "prod",
		WindowMinutes:   5,
		Threshold:       10,
		CooldownMinutes: 15,
		WebhookURL:      "https://example.invalid/webhook/secret-token?key=abc",
		Enabled:         true,
	})
	if err != nil {
		t.Fatalf("创建告警规则失败: %v", err)
	}
	if rule1.ID <= 0 || !rule1.Enabled {
		t.Fatalf("创建后的规则状态异常: %+v", rule1)
	}

	rule2, err := st.CreateAlertRule(ctx, AlertRule{
		Name:            "支付关键词告警",
		RuleType:        AlertRuleTypeKeyword,
		Service:         "payment-service",
		Env:             "prod",
		Keyword:         "渠道超时",
		WindowMinutes:   10,
		Threshold:       3,
		CooldownMinutes: 5,
		WebhookURL:      "https://example.invalid/webhook",
		Enabled:         false,
	})
	if err != nil {
		t.Fatalf("创建第二条告警规则失败: %v", err)
	}

	// 2. 查询全部与仅启用规则
	allRules, err := st.ListAlertRules(ctx)
	if err != nil {
		t.Fatalf("列出告警规则失败: %v", err)
	}
	if len(allRules) != 2 {
		t.Fatalf("规则总数 = %d, 期望 2", len(allRules))
	}

	enabledRules, err := st.ListEnabledAlertRules(ctx)
	if err != nil {
		t.Fatalf("列出已启用告警规则失败: %v", err)
	}
	if len(enabledRules) != 1 || enabledRules[0].ID != rule1.ID {
		t.Fatalf("已启用规则列表异常: %+v", enabledRules)
	}

	// 3. 更新与切换状态
	rule1.Threshold = 25
	rule1.CooldownMinutes = 30
	updated, err := st.UpdateAlertRule(ctx, *rule1)
	if err != nil {
		t.Fatalf("更新告警规则失败: %v", err)
	}
	if updated.Threshold != 25 || updated.CooldownMinutes != 30 {
		t.Fatalf("更新后的规则字段不匹配: %+v", updated)
	}

	toggled, err := st.SetAlertRuleEnabled(ctx, rule2.ID, true)
	if err != nil || !toggled.Enabled {
		t.Fatalf("启用规则失败: err=%v, rule=%+v", err, toggled)
	}

	// 4. 更新评估与触发时间
	evalTime := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	if err := st.UpdateAlertRuleEvaluation(ctx, rule1.ID, evalTime, &evalTime); err != nil {
		t.Fatalf("更新评估与触发时间失败: %v", err)
	}
	reloaded, err := st.GetAlertRuleByID(ctx, rule1.ID)
	if err != nil || reloaded == nil || reloaded.LastEvaluatedAt == nil || reloaded.LastTriggeredAt == nil {
		t.Fatalf("重新加载规则时间戳失败: %+v, err=%v", reloaded, err)
	}

	// 5. 写入告警历史并验证倒序、分页与按 rule_id 筛选
	t1 := time.Date(2026, 6, 15, 12, 0, 1, 0, time.UTC)
	t2 := time.Date(2026, 6, 15, 12, 0, 2, 0, time.UTC)
	t3 := time.Date(2026, 6, 15, 12, 0, 3, 0, time.UTC)

	if _, err := st.RecordAlertEvent(ctx, AlertEvent{
		RuleID: rule1.ID, RuleName: rule1.Name, RuleType: rule1.RuleType,
		Status: AlertEventStatusFiring, MetricValue: 30, Threshold: 25,
		Summary: "第 1 条事件", WebhookStatusCode: 200, TriggeredAt: t1,
	}); err != nil {
		t.Fatalf("写入事件 1 失败: %v", err)
	}
	if _, err := st.RecordAlertEvent(ctx, AlertEvent{
		RuleID: rule2.ID, RuleName: rule2.Name, RuleType: rule2.RuleType,
		Status: AlertEventStatusTest, MetricValue: 3, Threshold: 3,
		Summary: "第 2 条测试事件", WebhookStatusCode: 200, TriggeredAt: t2,
	}); err != nil {
		t.Fatalf("写入事件 2 失败: %v", err)
	}
	if _, err := st.RecordAlertEvent(ctx, AlertEvent{
		RuleID: rule1.ID, RuleName: rule1.Name, RuleType: rule1.RuleType,
		Status: AlertEventStatusWebhookFailed, MetricValue: 40, Threshold: 25,
		Summary: "第 3 条推送失败事件", WebhookStatusCode: 500, WebhookError: "Webhook 返回 HTTP 500", TriggeredAt: t3,
	}); err != nil {
		t.Fatalf("写入事件 3 失败: %v", err)
	}

	page1, err := st.QueryAlertEvents(ctx, AlertEventQuery{Limit: 2, Offset: 0})
	if err != nil {
		t.Fatalf("分页查询历史失败: %v", err)
	}
	if page1.Total != 3 || len(page1.Items) != 2 {
		t.Fatalf("分页结果异常: total=%d, len=%d", page1.Total, len(page1.Items))
	}
	if page1.Items[0].Summary != "第 3 条推送失败事件" || page1.Items[1].Summary != "第 2 条测试事件" {
		t.Fatalf("告警历史未按最新时间倒序排列: %+v", page1.Items)
	}

	filtered, err := st.QueryAlertEvents(ctx, AlertEventQuery{RuleID: &rule1.ID, Limit: 10, Offset: 0})
	if err != nil {
		t.Fatalf("按 rule_id 筛选历史失败: %v", err)
	}
	if filtered.Total != 2 || len(filtered.Items) != 2 {
		t.Fatalf("按 rule_id 筛选结果异常: total=%d, len=%d", filtered.Total, len(filtered.Items))
	}

	// 6. 删除规则
	deleted, err := st.DeleteAlertRule(ctx, rule2.ID)
	if err != nil || deleted.ID != rule2.ID {
		t.Fatalf("删除规则失败: err=%v, deleted=%+v", err, deleted)
	}
}
