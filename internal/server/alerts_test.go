package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guanjiall/LogLens/internal/store"
)

func TestAlertRulesAPI_UnauthenticatedReturns401(t *testing.T) {
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h, _, cleanup := newAuthTestEnv(t, false, "auto", func() time.Time { return fixedNow })
	defer cleanup()

	endpoints := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/alerts/rules", ""},
		{http.MethodPost, "/api/alerts/rules", `{"name":"test"}`},
		{http.MethodPut, "/api/alerts/rules/1", `{"name":"test"}`},
		{http.MethodPatch, "/api/alerts/rules/1", `{"name":"test"}`},
		{http.MethodDelete, "/api/alerts/rules/1", ""},
		{http.MethodPost, "/api/alerts/rules/1/toggle", `{}`},
		{http.MethodPost, "/api/alerts/rules/1/test", `{}`},
		{http.MethodGet, "/api/alerts/history", ""},
	}

	for _, tc := range endpoints {
		req := httptest.NewRequest(tc.method, "http://example.com"+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Origin", "http://example.com")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("未认证访问 %s %s 返回 %d，期望 401；body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestAlertRulesAPI_RBAC_CSRF_WebhookMasking_AndAuditSanitization(t *testing.T) {
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h, st, cleanup := newAuthTestEnv(t, false, "auto", func() time.Time { return fixedNow })
	defer cleanup()

	createTestUserWithPassword(t, st, "ops-admin", "AdminPass123!", store.RoleAdmin, true)
	createTestUserWithPassword(t, st, "read-viewer", "ViewerPass123!", store.RoleViewer, true)

	adminCookies := loginTestUser(t, h, "ops-admin", "AdminPass123!")
	viewerCookies := loginTestUser(t, h, "read-viewer", "ViewerPass123!")

	var webhookStatus atomic.Int32
	webhookStatus.Store(http.StatusOK)
	var webhookHits atomic.Int32
	webhookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		webhookHits.Add(1)
		w.WriteHeader(int(webhookStatus.Load()))
		if webhookStatus.Load() >= 400 {
			_, _ = w.Write([]byte("webhook failed"))
		}
	}))
	defer webhookSrv.Close()

	secretToken := "super_secret_webhook_token_987654"
	secretWebhookURL := fmt.Sprintf("%s/hooks/team/%s?access_token=%s", webhookSrv.URL, secretToken, secretToken)

	createBody := fmt.Sprintf(`{
		"name": "生产错误率过高告警",
		"rule_type": "error_rate",
		"service": "order-service",
		"env": "prod",
		"window_minutes": 5,
		"threshold": 12.5,
		"cooldown_minutes": 15,
		"webhook_url": %q,
		"enabled": true
	}`, secretWebhookURL)

	// 1. admin 缺少 CSRF 保护头（无 Origin/Referer 且无 X-CSRF-Token）、错误 X-CSRF-Token 或跨站 Origin 均必须返回 403
	noCSRFReq := httptest.NewRequest(http.MethodPost, "http://example.com/api/alerts/rules", strings.NewReader(createBody))
	noCSRFReq.Header.Set("Content-Type", "application/json")
	for _, c := range adminCookies {
		noCSRFReq.AddCookie(c)
	}
	noCSRFRec := httptest.NewRecorder()
	h.ServeHTTP(noCSRFRec, noCSRFReq)
	if noCSRFRec.Code != http.StatusForbidden {
		t.Fatalf("缺少 Origin 与 X-CSRF-Token 创建规则返回 %d，期望 403", noCSRFRec.Code)
	}

	badCSRFReq := httptest.NewRequest(http.MethodPost, "http://example.com/api/alerts/rules", strings.NewReader(createBody))
	badCSRFReq.Header.Set("Content-Type", "application/json")
	badCSRFReq.Header.Set("Origin", "http://example.com")
	badCSRFReq.Header.Set("X-CSRF-Token", "invalid-csrf-token")
	for _, c := range adminCookies {
		badCSRFReq.AddCookie(c)
	}
	badCSRFRec := httptest.NewRecorder()
	h.ServeHTTP(badCSRFRec, badCSRFReq)
	if badCSRFRec.Code != http.StatusForbidden {
		t.Fatalf("错误 X-CSRF-Token 创建规则返回 %d，期望 403", badCSRFRec.Code)
	}

	crossOriginReq := httptest.NewRequest(http.MethodPost, "http://example.com/api/alerts/rules", strings.NewReader(createBody))
	crossOriginReq.Header.Set("Content-Type", "application/json")
	crossOriginReq.Header.Set("Origin", "https://evil.example")
	for _, c := range adminCookies {
		crossOriginReq.AddCookie(c)
	}
	crossOriginRec := httptest.NewRecorder()
	h.ServeHTTP(crossOriginRec, crossOriginReq)
	if crossOriginRec.Code != http.StatusForbidden {
		t.Fatalf("跨站 Origin 创建规则返回 %d，期望 403", crossOriginRec.Code)
	}

	// 2. viewer 调用写接口必须返回 403
	viewerCreateRec := httptest.NewRecorder()
	h.ServeHTTP(viewerCreateRec, newAuthenticatedRequest(http.MethodPost, "/api/alerts/rules", createBody, viewerCookies))
	if viewerCreateRec.Code != http.StatusForbidden {
		t.Fatalf("viewer 创建告警规则返回 %d，期望 403", viewerCreateRec.Code)
	}

	// 3. admin 携带 CSRF Token 创建规则成功（201）
	createRec := httptest.NewRecorder()
	h.ServeHTTP(createRec, newAuthenticatedRequest(http.MethodPost, "/api/alerts/rules", createBody, adminCookies))
	if createRec.Code != http.StatusCreated {
		t.Fatalf("admin 创建告警规则返回 %d，期望 201；body=%s", createRec.Code, createRec.Body.String())
	}
	var createdResp AlertRuleMutationResponse
	if err := json.Unmarshal(createRec.Body.Bytes(), &createdResp); err != nil {
		t.Fatalf("解析创建响应失败: %v", err)
	}
	ruleID := createdResp.Item.ID
	if ruleID <= 0 || createdResp.Item.WebhookURL != secretWebhookURL {
		t.Fatalf("admin 创建返回的规则异常: %+v", createdResp.Item)
	}

	// 4. viewer 读取 GET /api/alerts/rules 返回 200，且 webhook_url 中的密钥已被脱敏
	viewerListRec := httptest.NewRecorder()
	h.ServeHTTP(viewerListRec, newAuthenticatedRequest(http.MethodGet, "/api/alerts/rules", "", viewerCookies))
	if viewerListRec.Code != http.StatusOK {
		t.Fatalf("viewer 获取规则列表返回 %d，期望 200", viewerListRec.Code)
	}
	var viewerList AlertRulesListResponse
	if err := json.Unmarshal(viewerListRec.Body.Bytes(), &viewerList); err != nil {
		t.Fatalf("解析 viewer 规则列表失败: %v", err)
	}
	if len(viewerList.Items) != 1 {
		t.Fatalf("viewer 应看到 1 条规则，实际 %d", len(viewerList.Items))
	}
	if strings.Contains(viewerList.Items[0].WebhookURL, secretToken) {
		t.Fatalf("viewer 响应泄露了 Webhook 密钥: %q", viewerList.Items[0].WebhookURL)
	}

	// 5. viewer 尝试更新、切换、测试、删除均返回 403
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPut, fmt.Sprintf("/api/alerts/rules/%d", ruleID), createBody},
		{http.MethodPost, fmt.Sprintf("/api/alerts/rules/%d/toggle", ruleID), `{"enabled":false}`},
		{http.MethodPost, fmt.Sprintf("/api/alerts/rules/%d/test", ruleID), `{}`},
		{http.MethodDelete, fmt.Sprintf("/api/alerts/rules/%d", ruleID), ""},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, newAuthenticatedRequest(tc.method, tc.path, tc.body, viewerCookies))
		if rec.Code != http.StatusForbidden {
			t.Errorf("viewer 调用 %s %s 返回 %d，期望 403", tc.method, tc.path, rec.Code)
		}
	}

	// 6. admin 更新规则（PUT）与切换状态（toggle）
	updateBody := fmt.Sprintf(`{
		"name": "生产错误率告警-已更新",
		"rule_type": "error_rate",
		"service": "order-service",
		"env": "prod",
		"window_minutes": 10,
		"threshold": 20,
		"cooldown_minutes": 30,
		"webhook_url": %q,
		"enabled": true
	}`, secretWebhookURL)
	updateRec := httptest.NewRecorder()
	h.ServeHTTP(updateRec, newAuthenticatedRequest(http.MethodPut, fmt.Sprintf("/api/alerts/rules/%d", ruleID), updateBody, adminCookies))
	if updateRec.Code != http.StatusOK {
		t.Fatalf("admin 更新规则返回 %d，期望 200；body=%s", updateRec.Code, updateRec.Body.String())
	}

	toggleRec := httptest.NewRecorder()
	h.ServeHTTP(toggleRec, newAuthenticatedRequest(http.MethodPost, fmt.Sprintf("/api/alerts/rules/%d/toggle", ruleID), `{"enabled":false}`, adminCookies))
	if toggleRec.Code != http.StatusOK {
		t.Fatalf("admin 切换状态返回 %d，期望 200；body=%s", toggleRec.Code, toggleRec.Body.String())
	}
	var toggledResp AlertRuleMutationResponse
	_ = json.Unmarshal(toggleRec.Body.Bytes(), &toggledResp)
	if toggledResp.Item.Enabled {
		t.Fatalf("规则应已停用，实际 enabled=true")
	}

	// 7. admin 测试发送（成功 200 与失败 502）
	testOKRec := httptest.NewRecorder()
	h.ServeHTTP(testOKRec, newAuthenticatedRequest(http.MethodPost, fmt.Sprintf("/api/alerts/rules/%d/test", ruleID), `{}`, adminCookies))
	if testOKRec.Code != http.StatusOK {
		t.Fatalf("admin 测试发送返回 %d，期望 200；body=%s", testOKRec.Code, testOKRec.Body.String())
	}
	var testOKResp TestAlertRuleResponse
	if err := json.Unmarshal(testOKRec.Body.Bytes(), &testOKResp); err != nil {
		t.Fatalf("解析测试发送响应失败: %v", err)
	}
	if !testOKResp.Delivered || testOKResp.StatusCode != http.StatusOK || testOKResp.Event == nil || testOKResp.Event.Status != store.AlertEventStatusTest {
		t.Fatalf("测试发送成功结果异常: %+v", testOKResp)
	}

	webhookStatus.Store(http.StatusBadGateway)
	testFailRec := httptest.NewRecorder()
	h.ServeHTTP(testFailRec, newAuthenticatedRequest(http.MethodPost, fmt.Sprintf("/api/alerts/rules/%d/test", ruleID), `{}`, adminCookies))
	if testFailRec.Code != http.StatusOK {
		t.Fatalf("admin 测试发送失败场景返回 %d，期望 200", testFailRec.Code)
	}
	var testFailResp TestAlertRuleResponse
	_ = json.Unmarshal(testFailRec.Body.Bytes(), &testFailResp)
	if testFailResp.Delivered || testFailResp.StatusCode != http.StatusBadGateway || testFailResp.Event == nil || testFailResp.Event.Status != store.AlertEventStatusWebhookFailed {
		t.Fatalf("测试发送失败结果异常: %+v", testFailResp)
	}
	if webhookHits.Load() != 2 {
		t.Fatalf("httptest Webhook 应被调用 2 次，实际 %d", webhookHits.Load())
	}

	// 8. viewer 查询 GET /api/alerts/history（分页 + rule_id 筛选）
	histRec := httptest.NewRecorder()
	h.ServeHTTP(histRec, newAuthenticatedRequest(http.MethodGet, fmt.Sprintf("/api/alerts/history?rule_id=%d&page=1&page_size=1", ruleID), "", viewerCookies))
	if histRec.Code != http.StatusOK {
		t.Fatalf("viewer 查询告警历史返回 %d，期望 200；body=%s", histRec.Code, histRec.Body.String())
	}
	var histResp AlertHistoryResponse
	if err := json.Unmarshal(histRec.Body.Bytes(), &histResp); err != nil {
		t.Fatalf("解析告警历史响应失败: %v", err)
	}
	if histResp.Total != 2 || len(histResp.Items) != 1 || !histResp.HasMore || histResp.TotalPages != 2 {
		t.Fatalf("告警历史分页元数据异常: %+v", histResp)
	}
	if histResp.Items[0].Status != store.AlertEventStatusWebhookFailed {
		t.Fatalf("告警历史应按最新倒序排列，首条状态=%q", histResp.Items[0].Status)
	}

	// 9. admin 删除规则
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, newAuthenticatedRequest(http.MethodDelete, fmt.Sprintf("/api/alerts/rules/%d", ruleID), "", adminCookies))
	if delRec.Code != http.StatusOK {
		t.Fatalf("admin 删除规则返回 %d，期望 200", delRec.Code)
	}

	// 10. 验证 audit_logs 包含 create/update/test/delete 记录、真实 actor/role，且绝不包含原始 Webhook 密钥
	auditEntries, err := st.ListAuditLogs(context.Background(), 50)
	if err != nil {
		t.Fatalf("查询审计日志失败: %v", err)
	}
	seenActions := map[string]bool{}
	for _, entry := range auditEntries {
		if strings.HasPrefix(entry.Action, "alert_rule.") {
			seenActions[entry.Action] = true
			if entry.Actor != "ops-admin" || entry.ActorRole != store.RoleAdmin {
				t.Errorf("审计记录操作者异常: actor=%q role=%q action=%q", entry.Actor, entry.ActorRole, entry.Action)
			}
		}
		if strings.Contains(entry.FilterSummary, secretToken) || strings.Contains(entry.Resource, secretToken) {
			t.Fatalf("审计日志泄露了原始 Webhook 密钥: action=%q summary=%q", entry.Action, entry.FilterSummary)
		}
	}
	for _, requiredAction := range []string{"alert_rule.create", "alert_rule.update", "alert_rule.test", "alert_rule.delete"} {
		if !seenActions[requiredAction] {
			t.Errorf("审计日志缺少期望动作 %q", requiredAction)
		}
	}
}
