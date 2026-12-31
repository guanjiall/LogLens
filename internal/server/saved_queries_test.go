package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/guanjiall/LogLens/internal/store"
)

func TestSavedQueries_UnauthenticatedAccessReturns401(t *testing.T) {
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h, _, cleanup := newAuthTestEnv(t, false, "auto", func() time.Time { return fixedNow })
	defer cleanup()

	endpoints := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/saved-queries", ""},
		{http.MethodPost, "/api/saved-queries", `{"name":"test","filters":{"preset":"24h"}}`},
		{http.MethodDelete, "/api/saved-queries/1", ""},
	}

	for _, tc := range endpoints {
		req := httptest.NewRequest(tc.method, "http://example.com"+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Origin", "http://example.com")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("unauthenticated %s %s status = %d, want 401; body = %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestSavedQueries_PerUserIsolationAndAuditLogs(t *testing.T) {
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h, st, cleanup := newAuthTestEnv(t, false, "auto", func() time.Time { return fixedNow })
	defer cleanup()

	createTestUserWithPassword(t, st, "alice-viewer", "ViewerPass123!", store.RoleViewer, true)
	createTestUserWithPassword(t, st, "bob-viewer", "ViewerPass123!", store.RoleViewer, true)
	createTestUserWithPassword(t, st, "ops-admin", "AdminPass123!", store.RoleAdmin, true)

	aliceCookies := loginTestUser(t, h, "alice-viewer", "ViewerPass123!")
	bobCookies := loginTestUser(t, h, "bob-viewer", "ViewerPass123!")
	adminCookies := loginTestUser(t, h, "ops-admin", "AdminPass123!")

	// 1. 用户 A（viewer）创建保存查询
	createPayload := `{
		"name": "生产订单错误排查",
		"description": "近 24 小时 prod 环境 order-service 错误日志",
		"filters": {
			"preset": "24h",
			"service": "order-service",
			"env": "prod",
			"controller": "OrderController",
			"method": "createOrder",
			"level": "error",
			"keyword": "订单创建失败"
		}
	}`
	createRec := httptest.NewRecorder()
	h.ServeHTTP(createRec, newAuthenticatedRequest(http.MethodPost, "/api/saved-queries", createPayload, aliceCookies))
	if createRec.Code != http.StatusCreated {
		t.Fatalf("alice create saved query status = %d, want 201; body = %s", createRec.Code, createRec.Body.String())
	}

	var createdResp CreateSavedQueryResponse
	if err := json.Unmarshal(createRec.Body.Bytes(), &createdResp); err != nil {
		t.Fatalf("unmarshal create response: %v", err)
	}
	if createdResp.Item.ID <= 0 || createdResp.Item.Name != "生产订单错误排查" {
		t.Fatalf("unexpected created item: %+v", createdResp.Item)
	}
	if createdResp.Item.Filters.Level != "ERROR" || createdResp.Item.Filters.Preset != "24h" {
		t.Fatalf("unexpected normalized filters: %+v", createdResp.Item.Filters)
	}

	// 2. 用户 A 可在 GET /api/saved-queries 中看到自己的查询
	listAliceRec := httptest.NewRecorder()
	h.ServeHTTP(listAliceRec, newAuthenticatedRequest(http.MethodGet, "/api/saved-queries", "", aliceCookies))
	if listAliceRec.Code != http.StatusOK {
		t.Fatalf("alice list status = %d, want 200", listAliceRec.Code)
	}
	var listAlice SavedQueriesListResponse
	if err := json.Unmarshal(listAliceRec.Body.Bytes(), &listAlice); err != nil {
		t.Fatalf("unmarshal alice list: %v", err)
	}
	if len(listAlice.Items) != 1 || listAlice.Items[0].ID != createdResp.Item.ID {
		t.Fatalf("unexpected alice list items: %+v", listAlice.Items)
	}

	// 3. 用户 B（viewer）与管理员（admin）均看不到用户 A 的查询，且无法删除用户 A 的查询
	for _, other := range []struct {
		name    string
		cookies []*http.Cookie
	}{
		{"bob-viewer", bobCookies},
		{"ops-admin", adminCookies},
	} {
		listRec := httptest.NewRecorder()
		h.ServeHTTP(listRec, newAuthenticatedRequest(http.MethodGet, "/api/saved-queries", "", other.cookies))
		if listRec.Code != http.StatusOK {
			t.Fatalf("%s list status = %d, want 200", other.name, listRec.Code)
		}
		var listResp SavedQueriesListResponse
		if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
			t.Fatalf("unmarshal %s list: %v", other.name, err)
		}
		if len(listResp.Items) != 0 {
			t.Errorf("%s should not see alice's saved queries, got %+v", other.name, listResp.Items)
		}

		delRec := httptest.NewRecorder()
		h.ServeHTTP(delRec, newAuthenticatedRequest(http.MethodDelete, fmt.Sprintf("/api/saved-queries/%d", createdResp.Item.ID), "", other.cookies))
		if delRec.Code != http.StatusNotFound && delRec.Code != http.StatusForbidden {
			t.Errorf("%s delete alice's query status = %d, want 404 or 403; body = %s", other.name, delRec.Code, delRec.Body.String())
		}
	}

	// 4. 用户 A 正常删除自己的保存查询
	delAliceRec := httptest.NewRecorder()
	h.ServeHTTP(delAliceRec, newAuthenticatedRequest(http.MethodDelete, fmt.Sprintf("/api/saved-queries/%d", createdResp.Item.ID), "", aliceCookies))
	if delAliceRec.Code != http.StatusOK {
		t.Fatalf("alice delete own query status = %d, want 200; body = %s", delAliceRec.Code, delAliceRec.Body.String())
	}

	// 5. 校验 audit_logs 已记录 saved_query.create 与 saved_query.delete 且包含真实 actor 与 actor_role
	audits, err := st.ListAuditLogs(context.Background(), 20)
	if err != nil {
		t.Fatalf("ListAuditLogs: %v", err)
	}
	var foundCreate, foundDelete bool
	for _, entry := range audits {
		if entry.Action == "saved_query.create" && entry.Actor == "alice-viewer" && entry.ActorRole == store.RoleViewer && entry.StatusCode == http.StatusCreated {
			foundCreate = true
		}
		if entry.Action == "saved_query.delete" && entry.Actor == "alice-viewer" && entry.ActorRole == store.RoleViewer && entry.StatusCode == http.StatusOK {
			foundDelete = true
		}
	}
	if !foundCreate {
		t.Errorf("expected saved_query.create audit log for alice-viewer (viewer)")
	}
	if !foundDelete {
		t.Errorf("expected saved_query.delete audit log for alice-viewer (viewer)")
	}
}

func TestSavedQueries_ValidationDuplicateAndCSRF(t *testing.T) {
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h, st, cleanup := newAuthTestEnv(t, false, "auto", func() time.Time { return fixedNow })
	defer cleanup()

	createTestUserWithPassword(t, st, "val-viewer", "ViewerPass123!", store.RoleViewer, true)
	cookies := loginTestUser(t, h, "val-viewer", "ViewerPass123!")

	// 1. 输入校验失败场景均返回 400
	invalidPayloads := []struct {
		name    string
		payload string
	}{
		{"空名称", `{"name":"   ","filters":{"preset":"24h"}}`},
		{"超长名称", fmt.Sprintf(`{"name":%q,"filters":{"preset":"24h"}}`, strings.Repeat("a", 81))},
		{"缺少 filters", `{"name":"无条件"}`},
		{"未知顶层字段", `{"name":"非法字段","unknown_top":"x","filters":{"preset":"24h"}}`},
		{"未知筛选字段", `{"name":"非法筛选字段","filters":{"preset":"24h","token":"secret"}}`},
		{"不支持的 preset", `{"name":"非法预设","filters":{"preset":"30d"}}`},
		{"不支持的 level", `{"name":"非法级别","filters":{"preset":"24h","level":"TRACE"}}`},
		{"自定义时间缺少 end", `{"name":"缺少结束时间","filters":{"preset":"custom","start":"2026-06-15T10:00:00Z"}}`},
		{"自定义时间 start>=end", `{"name":"倒序时间","filters":{"preset":"custom","start":"2026-06-15T12:00:00Z","end":"2026-06-15T11:00:00Z"}}`},
		{"非法时间戳格式", `{"name":"非法时间","filters":{"preset":"custom","start":"not-a-time","end":"2026-06-15T12:00:00Z"}}`},
	}

	for _, tc := range invalidPayloads {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, newAuthenticatedRequest(http.MethodPost, "/api/saved-queries", tc.payload, cookies))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400; body = %s", tc.name, rec.Code, rec.Body.String())
		}
	}

	// 2. 正常创建自定义时间范围的保存查询
	validCustom := `{
		"name": "自定义窗口排查",
		"filters": {
			"preset": "custom",
			"start": "2026-06-15T10:00:00Z",
			"end": "2026-06-15T11:00:00Z",
			"service": "payment-service"
		}
	}`
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, newAuthenticatedRequest(http.MethodPost, "/api/saved-queries", validCustom, cookies))
	if rec1.Code != http.StatusCreated {
		t.Fatalf("valid custom query status = %d, want 201; body = %s", rec1.Code, rec1.Body.String())
	}
	var created CreateSavedQueryResponse
	_ = json.Unmarshal(rec1.Body.Bytes(), &created)

	// 3. 同一用户重名返回 409 Conflict
	recDup := httptest.NewRecorder()
	h.ServeHTTP(recDup, newAuthenticatedRequest(http.MethodPost, "/api/saved-queries", validCustom, cookies))
	if recDup.Code != http.StatusConflict {
		t.Errorf("duplicate saved query name status = %d, want 409; body = %s", recDup.Code, recDup.Body.String())
	}

	// 4. CSRF 保护校验：POST 与 DELETE 缺失 Origin/Referer/X-CSRF-Token 或跨站 Origin 时必须返回 403
	csrfPostReq := httptest.NewRequest(http.MethodPost, "http://example.com/api/saved-queries", strings.NewReader(`{"name":"csrf-test","filters":{"preset":"1h"}}`))
	for _, c := range cookies {
		csrfPostReq.AddCookie(c)
	}
	csrfPostRec := httptest.NewRecorder()
	h.ServeHTTP(csrfPostRec, csrfPostReq)
	if csrfPostRec.Code != http.StatusForbidden {
		t.Errorf("POST without CSRF/Origin status = %d, want 403", csrfPostRec.Code)
	}

	csrfDelReq := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("http://example.com/api/saved-queries/%d", created.Item.ID), nil)
	csrfDelReq.Header.Set("Origin", "https://evil.example.net")
	for _, c := range cookies {
		csrfDelReq.AddCookie(c)
	}
	csrfDelRec := httptest.NewRecorder()
	h.ServeHTTP(csrfDelRec, csrfDelReq)
	if csrfDelRec.Code != http.StatusForbidden {
		t.Errorf("DELETE with cross-origin header status = %d, want 403", csrfDelRec.Code)
	}
}
