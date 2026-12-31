package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/guanjiall/LogLens/internal/store"
)

func TestAdminAuditLogs_RBACAccessControl(t *testing.T) {
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h, st, cleanup := newAuthTestEnv(t, false, "auto", func() time.Time { return fixedNow })
	defer cleanup()

	createTestUserWithPassword(t, st, "audit-viewer", "ViewerPass123!", store.RoleViewer, true)
	createTestUserWithPassword(t, st, "audit-admin", "AdminPass123!", store.RoleAdmin, true)

	viewerCookies := loginTestUser(t, h, "audit-viewer", "ViewerPass123!")
	adminCookies := loginTestUser(t, h, "audit-admin", "AdminPass123!")

	// 1. 未认证请求必须返回 401 Unauthorized
	unauthReq := httptest.NewRequest(http.MethodGet, "http://example.com/api/admin/audit-logs", nil)
	unauthRec := httptest.NewRecorder()
	h.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/admin/audit-logs status = %d, want 401", unauthRec.Code)
	}

	// 2. viewer 角色请求必须返回 403 Forbidden
	viewerRec := httptest.NewRecorder()
	h.ServeHTTP(viewerRec, newAuthenticatedRequest(http.MethodGet, "/api/admin/audit-logs", "", viewerCookies))
	if viewerRec.Code != http.StatusForbidden {
		t.Fatalf("viewer GET /api/admin/audit-logs status = %d, want 403; body = %s", viewerRec.Code, viewerRec.Body.String())
	}

	// 3. admin 角色请求返回 200 OK
	adminRec := httptest.NewRecorder()
	h.ServeHTTP(adminRec, newAuthenticatedRequest(http.MethodGet, "/api/admin/audit-logs", "", adminCookies))
	if adminRec.Code != http.StatusOK {
		t.Fatalf("admin GET /api/admin/audit-logs status = %d, want 200; body = %s", adminRec.Code, adminRec.Body.String())
	}

	var resp AdminAuditLogsResponse
	if err := json.Unmarshal(adminRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal AdminAuditLogsResponse: %v", err)
	}
	if resp.Total < 2 || len(resp.Items) < 2 {
		t.Fatalf("expected at least 2 login audit logs, got total=%d len=%d", resp.Total, len(resp.Items))
	}
}

func TestAdminAuditLogs_FilteringPaginationAndReverseOrder(t *testing.T) {
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h, st, cleanup := newAuthTestEnv(t, false, "auto", func() time.Time { return fixedNow })
	defer cleanup()

	createTestUserWithPassword(t, st, "ops-admin", "AdminPass123!", store.RoleAdmin, true)
	adminCookies := loginTestUser(t, h, "ops-admin", "AdminPass123!")

	ctx := context.Background()
	base := time.Date(2026, 6, 10, 8, 0, 0, 0, time.UTC)

	// 写入具有明确时间顺序与同秒并列 ID 的合成审计记录
	seedEntries := []store.AuditLogEntry{
		{
			Actor:         "demo-alice",
			ActorRole:     store.RoleViewer,
			Action:        "logs.search",
			Resource:      "/api/search",
			FilterSummary: "service=order-service level=ERROR",
			StatusCode:    200,
			ResultCount:   18,
			DurationMS:    42,
			CreatedAt:     base,
		},
		{
			Actor:         "demo-alice",
			ActorRole:     store.RoleViewer,
			Action:        "logs.export",
			Resource:      "/api/search/export",
			FilterSummary: "format=csv service=order-service",
			StatusCode:    200,
			ResultCount:   100,
			DurationMS:    125,
			CreatedAt:     base.Add(10 * time.Minute),
		},
		{
			Actor:         "demo-bob",
			ActorRole:     store.RoleAdmin,
			Action:        "admin.user.create",
			Resource:      "/api/admin/users",
			FilterSummary: "target_user=demo-charlie role=viewer enabled=true",
			StatusCode:    201,
			DurationMS:    15,
			CreatedAt:     base.Add(20 * time.Minute),
		},
		{
			Actor:         "demo-alice",
			ActorRole:     store.RoleViewer,
			Action:        "logs.search",
			Resource:      "/api/search",
			FilterSummary: "service=payment-service level=WARN",
			StatusCode:    200,
			ResultCount:   5,
			DurationMS:    19,
			CreatedAt:     base.Add(20 * time.Minute), // 与上一条相同时间，校验 id DESC 兜底
		},
		{
			Actor:         "demo-bob",
			ActorRole:     store.RoleAdmin,
			Action:        "admin.session.revoke",
			Resource:      "/api/admin/sessions/9",
			FilterSummary: "target_user=demo-alice session_id=9",
			StatusCode:    200,
			DurationMS:    11,
			CreatedAt:     base.Add(30 * time.Minute),
		},
	}
	for _, entry := range seedEntries {
		if err := st.RecordAuditLog(ctx, entry); err != nil {
			t.Fatalf("RecordAuditLog(%s): %v", entry.Action, err)
		}
	}

	// 1. 按时间范围筛选 + 验证严格倒序（created_at DESC, id DESC）
	rangePath := "/api/admin/audit-logs?start=2026-06-10T08:00:00Z&end=2026-06-10T08:30:00Z&limit=10&offset=0"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, newAuthenticatedRequest(http.MethodGet, rangePath, "", adminCookies))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200; body = %s", rangePath, rec.Code, rec.Body.String())
	}
	var rangeResp AdminAuditLogsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &rangeResp); err != nil {
		t.Fatalf("unmarshal rangeResp: %v", err)
	}
	if rangeResp.Total != 5 || len(rangeResp.Items) != 5 {
		t.Fatalf("expected 5 records in time range, got total=%d len=%d", rangeResp.Total, len(rangeResp.Items))
	}
	for i := 1; i < len(rangeResp.Items); i++ {
		prev := rangeResp.Items[i-1]
		curr := rangeResp.Items[i]
		if prev.CreatedAt.Before(curr.CreatedAt) {
			t.Fatalf("items not reverse chronological at %d: prev=%v curr=%v", i, prev.CreatedAt, curr.CreatedAt)
		}
		if prev.CreatedAt.Equal(curr.CreatedAt) && prev.ID <= curr.ID {
			t.Fatalf("equal timestamps not sorted by id DESC at %d: prev.ID=%d curr.ID=%d", i, prev.ID, curr.ID)
		}
	}
	// 相同时间戳的两条（base+20m）应先返回后写入的 demo-alice/logs.search，再返回 demo-bob/admin.user.create
	if rangeResp.Items[1].Actor != "demo-alice" || rangeResp.Items[2].Actor != "demo-bob" {
		t.Errorf("unexpected tie-break order at equal created_at: [1]=%s/%s [2]=%s/%s",
			rangeResp.Items[1].Actor, rangeResp.Items[1].Action,
			rangeResp.Items[2].Actor, rangeResp.Items[2].Action,
		)
	}

	// 2. 按 actor + action 组合筛选
	comboPath := "/api/admin/audit-logs?actor=demo-alice&action=logs.search"
	comboRec := httptest.NewRecorder()
	h.ServeHTTP(comboRec, newAuthenticatedRequest(http.MethodGet, comboPath, "", adminCookies))
	if comboRec.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200", comboPath, comboRec.Code)
	}
	var comboResp AdminAuditLogsResponse
	if err := json.Unmarshal(comboRec.Body.Bytes(), &comboResp); err != nil {
		t.Fatalf("unmarshal comboResp: %v", err)
	}
	if comboResp.Total != 2 || len(comboResp.Items) != 2 {
		t.Fatalf("expected 2 records for demo-alice + logs.search, got total=%d len=%d", comboResp.Total, len(comboResp.Items))
	}
	if !strings.Contains(comboResp.Items[0].FilterSummary, "payment-service") ||
		!strings.Contains(comboResp.Items[1].FilterSummary, "order-service") {
		t.Errorf("unexpected order in filtered results: %+v", comboResp.Items)
	}

	// 3. 分页校验：page / page_size 与 limit / offset
	page1Rec := httptest.NewRecorder()
	h.ServeHTTP(page1Rec, newAuthenticatedRequest(http.MethodGet, "/api/admin/audit-logs?start=2026-06-10T08:00:00Z&end=2026-06-10T08:30:00Z&page=1&page_size=2", "", adminCookies))
	var page1 AdminAuditLogsResponse
	if err := json.Unmarshal(page1Rec.Body.Bytes(), &page1); err != nil {
		t.Fatalf("unmarshal page1: %v", err)
	}
	if page1.Total != 5 || page1.Page != 1 || page1.PageSize != 2 || page1.TotalPages != 3 || !page1.HasMore || len(page1.Items) != 2 {
		t.Fatalf("unexpected page1 metadata: %+v", page1)
	}

	page3Rec := httptest.NewRecorder()
	h.ServeHTTP(page3Rec, newAuthenticatedRequest(http.MethodGet, "/api/admin/audit-logs?start=2026-06-10T08:00:00Z&end=2026-06-10T08:30:00Z&limit=2&offset=4", "", adminCookies))
	var page3 AdminAuditLogsResponse
	if err := json.Unmarshal(page3Rec.Body.Bytes(), &page3); err != nil {
		t.Fatalf("unmarshal page3: %v", err)
	}
	if page3.Total != 5 || page3.Limit != 2 || page3.Offset != 4 || page3.Page != 3 || page3.HasMore || len(page3.Items) != 1 {
		t.Fatalf("unexpected page3 metadata: %+v", page3)
	}
	if page3.Items[0].ID != rangeResp.Items[4].ID {
		t.Errorf("page3 item ID = %d, want oldest record ID %d", page3.Items[0].ID, rangeResp.Items[4].ID)
	}

	// 4. 分面 facets 包含已知操作人与操作类型
	if len(page1.Facets.Actors) == 0 || len(page1.Facets.Actions) == 0 {
		t.Errorf("expected non-empty facets, got %+v", page1.Facets)
	}

	// 5. 非法时间与非法分页参数必须返回 400 Bad Request
	invalidURLs := []string{
		"/api/admin/audit-logs?start=not-a-time",
		"/api/admin/audit-logs?end=invalid-ts",
		"/api/admin/audit-logs?start=2026-06-15T12:00:00Z&end=2026-06-15T11:00:00Z",
		"/api/admin/audit-logs?limit=0",
		"/api/admin/audit-logs?offset=-1",
		"/api/admin/audit-logs?page=0",
		"/api/admin/audit-logs?page_size=-5",
	}
	for _, u := range invalidURLs {
		badRec := httptest.NewRecorder()
		h.ServeHTTP(badRec, newAuthenticatedRequest(http.MethodGet, u, "", adminCookies))
		if badRec.Code != http.StatusBadRequest {
			t.Errorf("GET %s status = %d, want 400; body = %s", u, badRec.Code, badRec.Body.String())
		}
	}
}

func TestAdminAuditLogs_SensitiveDataSanitization(t *testing.T) {
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h, st, cleanup := newAuthTestEnv(t, false, "auto", func() time.Time { return fixedNow })
	defer cleanup()

	createTestUserWithPassword(t, st, "sec-admin", "AdminPass123!", store.RoleAdmin, true)
	adminCookies := loginTestUser(t, h, "sec-admin", "AdminPass123!")

	// 直接向 SQLite 写入含多种敏感参数的模拟历史记录，验证读取序列化时被彻底脱敏。
	rawSecrets := []string{
		"SuperSecretPass999!",
		"tok_demo_sensitive_xyz789",
		"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c",
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"$2a$10$syntheticBcryptHashValueForAuditTest123456789012345",
		"sess_cookie_value_998877",
	}
	dirtySummary := `service=order-service password=SuperSecretPass999! token="tok_demo_sensitive_xyz789" ` +
		`Authorization="Bearer ` + rawSecrets[2] + `" ` +
		`session_hash=` + rawSecrets[3] + ` ` +
		`password_hash=` + rawSecrets[4] + ` ` +
		`Cookie=loglens_session=sess_cookie_value_998877 ` +
		`session_id=42 target_user=demo-viewer`

	if err := st.RecordAuditLog(context.Background(), store.AuditLogEntry{
		Actor:         "sec-admin",
		ActorRole:     store.RoleAdmin,
		Action:        "logs.search",
		Resource:      "/api/search?api_key=demo_secret_key_123",
		FilterSummary: dirtySummary,
		StatusCode:    200,
		DurationMS:    25,
		CreatedAt:     fixedNow.Add(time.Minute),
	}); err != nil {
		t.Fatalf("RecordAuditLog(dirty): %v", err)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, newAuthenticatedRequest(http.MethodGet, "/api/admin/audit-logs?actor=sec-admin&action=logs.search", "", adminCookies))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/admin/audit-logs status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	bodyStr := rec.Body.String()
	for _, secret := range append(rawSecrets, "demo_secret_key_123") {
		if strings.Contains(bodyStr, secret) {
			t.Errorf("audit logs API leaked sensitive secret %q in response: %s", secret, bodyStr)
		}
	}

	var resp AdminAuditLogsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal AdminAuditLogsResponse: %v", err)
	}
	if len(resp.Items) != 1 {
		t.Fatalf("len(resp.Items) = %d, want 1", len(resp.Items))
	}
	item := resp.Items[0]
	if !strings.Contains(item.FilterSummary, redactedValue) {
		t.Errorf("expected redacted placeholder in filter_summary, got %q", item.FilterSummary)
	}
	if item.Details != item.FilterSummary {
		t.Errorf("expected details to match sanitized filter_summary")
	}
	// 非敏感业务参数应正常保留（如 service、session_id、target_user）
	if !strings.Contains(item.FilterSummary, "service=order-service") ||
		!strings.Contains(item.FilterSummary, "session_id=42") ||
		!strings.Contains(item.FilterSummary, "target_user=demo-viewer") {
		t.Errorf("non-sensitive fields should be preserved, got %q", item.FilterSummary)
	}
	if strings.Contains(item.Resource, "demo_secret_key_123") || !strings.Contains(item.Resource, redactedValue) {
		t.Errorf("resource query param should be redacted, got %q", item.Resource)
	}

	// 验证 SanitizeAuditSummary 对 JSON 格式摘要也能安全递归脱敏
	jsonSummary := `{"service":"payment-service","password":"MyPassword123!","headers":{"Authorization":"Bearer tok_live_99999"},"phone":"13800138000"}`
	sanitizedJSON := SanitizeAuditSummary(jsonSummary)
	if strings.Contains(sanitizedJSON, "MyPassword123!") || strings.Contains(sanitizedJSON, "tok_live_99999") || strings.Contains(sanitizedJSON, "13800138000") {
		t.Errorf("JSON audit summary leaked sensitive values: %s", sanitizedJSON)
	}
	if !strings.Contains(sanitizedJSON, "payment-service") || !strings.Contains(sanitizedJSON, "138****8000") {
		t.Errorf("JSON audit summary lost non-sensitive or masked fields: %s", sanitizedJSON)
	}
}
