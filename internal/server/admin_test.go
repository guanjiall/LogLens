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

func TestAdmin_RBACAndUnauthenticatedAccess(t *testing.T) {
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h, st, cleanup := newAuthTestEnv(t, false, "auto", func() time.Time { return fixedNow })
	defer cleanup()

	viewer := createTestUserWithPassword(t, st, "rbac-viewer", "ViewerPass123!", store.RoleViewer, true)
	createTestUserWithPassword(t, st, "rbac-admin", "AdminPass123!", store.RoleAdmin, true)

	viewerCookies := loginTestUser(t, h, "rbac-viewer", "ViewerPass123!")

	adminEndpoints := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/admin/users", ""},
		{http.MethodPost, "/api/admin/users", `{"username":"newuser","password":"StrongPass123!","role":"viewer"}`},
		{http.MethodPatch, fmt.Sprintf("/api/admin/users/%d/status", viewer.ID), `{"enabled":false}`},
		{http.MethodPost, fmt.Sprintf("/api/admin/users/%d/reset-password", viewer.ID), `{"new_password":"NewStrong123!"}`},
		{http.MethodDelete, fmt.Sprintf("/api/admin/users/%d/sessions", viewer.ID), ""},
		{http.MethodGet, "/api/admin/sessions", ""},
		{http.MethodDelete, "/api/admin/sessions/1", ""},
		{http.MethodGet, "/api/admin/audit-logs", ""},
	}

	for _, tc := range adminEndpoints {
		// 未认证请求必须返回 401
		unauthReq := httptest.NewRequest(tc.method, "http://example.com"+tc.path, strings.NewReader(tc.body))
		unauthReq.Header.Set("Origin", "http://example.com")
		unauthRec := httptest.NewRecorder()
		h.ServeHTTP(unauthRec, unauthReq)
		if unauthRec.Code != http.StatusUnauthorized {
			t.Errorf("unauthenticated %s %s status = %d, want 401", tc.method, tc.path, unauthRec.Code)
		}

		// viewer 角色必须返回 403
		viewerReq := newAuthenticatedRequest(tc.method, tc.path, tc.body, viewerCookies)
		viewerRec := httptest.NewRecorder()
		h.ServeHTTP(viewerRec, viewerReq)
		if viewerRec.Code != http.StatusForbidden {
			t.Errorf("viewer %s %s status = %d, want 403; body = %s", tc.method, tc.path, viewerRec.Code, viewerRec.Body.String())
		}
	}

	// 未认证调用修改密码也必须返回 401
	unauthChangeReq := httptest.NewRequest(http.MethodPost, "http://example.com/api/auth/change-password", strings.NewReader(`{"current_password":"a","new_password":"StrongPass123!"}`))
	unauthChangeReq.Header.Set("Origin", "http://example.com")
	unauthChangeRec := httptest.NewRecorder()
	h.ServeHTTP(unauthChangeRec, unauthChangeReq)
	if unauthChangeRec.Code != http.StatusUnauthorized {
		t.Errorf("unauthenticated POST /api/auth/change-password status = %d, want 401", unauthChangeRec.Code)
	}
}

func TestAdmin_CreateUserValidationDuplicateAndListFields(t *testing.T) {
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h, st, cleanup := newAuthTestEnv(t, false, "auto", func() time.Time { return fixedNow })
	defer cleanup()

	createTestUserWithPassword(t, st, "ops-admin", "AdminPass123!", store.RoleAdmin, true)
	adminCookies := loginTestUser(t, h, "ops-admin", "AdminPass123!")

	// 1. 创建 viewer 与 admin 用户成功
	for _, tc := range []struct {
		username string
		role     string
		pass     string
	}{
		{"demo-viewer-01", store.RoleViewer, "ViewerInit123!"},
		{"demo-admin-02", store.RoleAdmin, "AdminInit456!"},
	} {
		payload := fmt.Sprintf(`{"username":%q,"display_name":%q,"password":%q,"role":%q}`, tc.username, tc.username+"-display", tc.pass, tc.role)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, newAuthenticatedRequest(http.MethodPost, "/api/admin/users", payload, adminCookies))
		if rec.Code != http.StatusCreated {
			t.Fatalf("create user %q status = %d, want 201; body = %s", tc.username, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "password_hash") {
			t.Errorf("create user response leaked password_hash")
		}
		// 新建账号可立即登录
		_ = loginTestUser(t, h, tc.username, tc.pass)
	}

	// 2. 重复用户名返回 409 Conflict
	dupRec := httptest.NewRecorder()
	h.ServeHTTP(dupRec, newAuthenticatedRequest(http.MethodPost, "/api/admin/users", `{"username":"demo-viewer-01","password":"AnotherStrong123!","role":"viewer"}`, adminCookies))
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("duplicate username status = %d, want 409; body = %s", dupRec.Code, dupRec.Body.String())
	}

	// 3. 非法用户名、弱密码、非法角色返回 400 Bad Request
	invalidCases := []struct {
		name string
		body string
	}{
		{"short username", `{"username":"ab","password":"StrongPass123!","role":"viewer"}`},
		{"bad chars username", `{"username":"bad user!","password":"StrongPass123!","role":"viewer"}`},
		{"weak short password", `{"username":"valid-user-1","password":"abc1","role":"viewer"}`},
		{"digits only password", `{"username":"valid-user-2","password":"12345678","role":"viewer"}`},
		{"letters only password", `{"username":"valid-user-3","password":"onlyletters","role":"viewer"}`},
		{"invalid role", `{"username":"valid-user-4","password":"StrongPass123!","role":"superadmin"}`},
	}
	for _, tc := range invalidCases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, newAuthenticatedRequest(http.MethodPost, "/api/admin/users", tc.body, adminCookies))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400; body = %s", tc.name, rec.Code, rec.Body.String())
		}
	}

	// 4. GET /api/admin/users 返回完整字段且绝不泄露 password_hash
	listRec := httptest.NewRecorder()
	h.ServeHTTP(listRec, newAuthenticatedRequest(http.MethodGet, "/api/admin/users", "", adminCookies))
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/admin/users status = %d, want 200", listRec.Code)
	}
	rawBody := listRec.Body.String()
	if strings.Contains(rawBody, "password_hash") {
		t.Errorf("GET /api/admin/users must never expose password_hash")
	}
	var listResp AdminUsersResponse
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal AdminUsersResponse: %v", err)
	}
	foundCreated := false
	for _, u := range listResp.Users {
		if u.Username == "demo-viewer-01" {
			foundCreated = true
			if u.ID <= 0 || u.Role != store.RoleViewer || !u.Enabled || u.CreatedAt.IsZero() || u.UpdatedAt.IsZero() || u.LastLoginAt == nil {
				t.Errorf("unexpected listed user fields: %+v", u)
			}
		}
	}
	if !foundCreated {
		t.Errorf("expected demo-viewer-01 in GET /api/admin/users")
	}
}

func TestAdmin_EnableDisableUserAndSessionInvalidation(t *testing.T) {
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h, st, cleanup := newAuthTestEnv(t, false, "auto", func() time.Time { return fixedNow })
	defer cleanup()

	adminUser := createTestUserWithPassword(t, st, "sec-admin", "AdminPass123!", store.RoleAdmin, true)
	targetUser := createTestUserWithPassword(t, st, "target-viewer", "ViewerPass123!", store.RoleViewer, true)

	adminCookies := loginTestUser(t, h, "sec-admin", "AdminPass123!")
	viewerCookies := loginTestUser(t, h, "target-viewer", "ViewerPass123!")

	// 1. 管理员不能禁用自己（返回 400）
	selfDisableRec := httptest.NewRecorder()
	h.ServeHTTP(selfDisableRec, newAuthenticatedRequest(http.MethodPatch, fmt.Sprintf("/api/admin/users/%d/status", adminUser.ID), `{"enabled":false}`, adminCookies))
	if selfDisableRec.Code != http.StatusBadRequest {
		t.Fatalf("self-disable status = %d, want 400; body = %s", selfDisableRec.Code, selfDisableRec.Body.String())
	}

	// 2. 禁用目标用户：立即清理其所有活跃会话并阻止后续登录
	disableRec := httptest.NewRecorder()
	h.ServeHTTP(disableRec, newAuthenticatedRequest(http.MethodPatch, fmt.Sprintf("/api/admin/users/%d/status", targetUser.ID), `{"enabled":false}`, adminCookies))
	if disableRec.Code != http.StatusOK {
		t.Fatalf("disable user status = %d, want 200; body = %s", disableRec.Code, disableRec.Body.String())
	}
	var disableResp UpdateUserStatusResponse
	if err := json.Unmarshal(disableRec.Body.Bytes(), &disableResp); err != nil {
		t.Fatalf("unmarshal UpdateUserStatusResponse: %v", err)
	}
	if disableResp.User.Enabled || disableResp.RevokedSessions != 1 {
		t.Errorf("unexpected disable response: %+v", disableResp)
	}

	// 原会话立即返回 401
	meAfterDisable := httptest.NewRecorder()
	h.ServeHTTP(meAfterDisable, newAuthenticatedRequest(http.MethodGet, "/api/auth/me", "", viewerCookies))
	if meAfterDisable.Code != http.StatusUnauthorized {
		t.Fatalf("disabled user existing session status = %d, want 401", meAfterDisable.Code)
	}

	// 被禁用用户尝试重新登录返回 401
	loginDisabledReq := httptest.NewRequest(http.MethodPost, "http://example.com/api/auth/login", strings.NewReader(`{"username":"target-viewer","password":"ViewerPass123!"}`))
	loginDisabledReq.Header.Set("Origin", "http://example.com")
	loginDisabledRec := httptest.NewRecorder()
	h.ServeHTTP(loginDisabledRec, loginDisabledReq)
	if loginDisabledRec.Code != http.StatusUnauthorized {
		t.Fatalf("disabled user login status = %d, want 401", loginDisabledRec.Code)
	}

	// 3. 重新启用用户后恢复正常登录
	enableRec := httptest.NewRecorder()
	h.ServeHTTP(enableRec, newAuthenticatedRequest(http.MethodPatch, fmt.Sprintf("/api/admin/users/%d/status", targetUser.ID), `{"enabled":true}`, adminCookies))
	if enableRec.Code != http.StatusOK {
		t.Fatalf("re-enable user status = %d, want 200; body = %s", enableRec.Code, enableRec.Body.String())
	}
	_ = loginTestUser(t, h, "target-viewer", "ViewerPass123!")
}

func TestAdmin_ResetPasswordAndSelfChangePassword(t *testing.T) {
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h, st, cleanup := newAuthTestEnv(t, false, "auto", func() time.Time { return fixedNow })
	defer cleanup()

	adminUser := createTestUserWithPassword(t, st, "pwd-admin", "AdminPass123!", store.RoleAdmin, true)
	targetUser := createTestUserWithPassword(t, st, "pwd-viewer", "OldViewer123!", store.RoleViewer, true)

	adminCookies := loginTestUser(t, h, "pwd-admin", "AdminPass123!")
	viewerCookies1 := loginTestUser(t, h, "pwd-viewer", "OldViewer123!")

	// 1. 管理员不能通过 reset-password 接口直接重置本人密码
	selfResetRec := httptest.NewRecorder()
	h.ServeHTTP(selfResetRec, newAuthenticatedRequest(http.MethodPost, fmt.Sprintf("/api/admin/users/%d/reset-password", adminUser.ID), `{"new_password":"NewAdminPass99!"}`, adminCookies))
	if selfResetRec.Code != http.StatusBadRequest {
		t.Fatalf("self reset status = %d, want 400", selfResetRec.Code)
	}

	// 2. 弱密码重置返回 400
	weakResetRec := httptest.NewRecorder()
	h.ServeHTTP(weakResetRec, newAuthenticatedRequest(http.MethodPost, fmt.Sprintf("/api/admin/users/%d/reset-password", targetUser.ID), `{"new_password":"weak"}`, adminCookies))
	if weakResetRec.Code != http.StatusBadRequest {
		t.Fatalf("weak reset password status = %d, want 400", weakResetRec.Code)
	}

	// 3. 管理员重置目标用户密码 -> 旧会话立即失效，旧密码登录失败，新密码登录成功
	const adminResetSecret = "ResetViewer789!"
	resetRec := httptest.NewRecorder()
	h.ServeHTTP(resetRec, newAuthenticatedRequest(http.MethodPost, fmt.Sprintf("/api/admin/users/%d/reset-password", targetUser.ID), fmt.Sprintf(`{"new_password":%q}`, adminResetSecret), adminCookies))
	if resetRec.Code != http.StatusOK {
		t.Fatalf("reset password status = %d, want 200; body = %s", resetRec.Code, resetRec.Body.String())
	}

	// 旧会话立即 401
	oldSessRec := httptest.NewRecorder()
	h.ServeHTTP(oldSessRec, newAuthenticatedRequest(http.MethodGet, "/api/auth/me", "", viewerCookies1))
	if oldSessRec.Code != http.StatusUnauthorized {
		t.Fatalf("session after admin reset status = %d, want 401", oldSessRec.Code)
	}

	// 旧密码登录失败
	oldPassReq := httptest.NewRequest(http.MethodPost, "http://example.com/api/auth/login", strings.NewReader(`{"username":"pwd-viewer","password":"OldViewer123!"}`))
	oldPassReq.Header.Set("Origin", "http://example.com")
	oldPassRec := httptest.NewRecorder()
	h.ServeHTTP(oldPassRec, oldPassReq)
	if oldPassRec.Code != http.StatusUnauthorized {
		t.Fatalf("login with old password after reset status = %d, want 401", oldPassRec.Code)
	}

	// 新密码登录成功（模拟两个终端会话）
	viewerCookiesA := loginTestUser(t, h, "pwd-viewer", adminResetSecret)
	viewerCookiesB := loginTestUser(t, h, "pwd-viewer", adminResetSecret)

	// 4. 用户自助修改密码：错误的当前密码返回 400
	wrongCurrRec := httptest.NewRecorder()
	h.ServeHTTP(wrongCurrRec, newAuthenticatedRequest(http.MethodPost, "/api/auth/change-password", `{"current_password":"WrongCurr123!","new_password":"SelfNewPass456!"}`, viewerCookiesA))
	if wrongCurrRec.Code != http.StatusBadRequest {
		t.Fatalf("wrong current_password status = %d, want 400", wrongCurrRec.Code)
	}

	// 5. 合法自助修改密码：当前会话保持有效，其他会话失效，且可使用新密码重新登录
	const selfNewSecret = "SelfNewPass456!"
	changeRec := httptest.NewRecorder()
	h.ServeHTTP(changeRec, newAuthenticatedRequest(http.MethodPost, "/api/auth/change-password", fmt.Sprintf(`{"current_password":%q,"new_password":%q}`, adminResetSecret, selfNewSecret), viewerCookiesA))
	if changeRec.Code != http.StatusOK {
		t.Fatalf("self change-password status = %d, want 200; body = %s", changeRec.Code, changeRec.Body.String())
	}

	// 当前会话 A 仍然有效，其他会话 B 已失效
	meARec := httptest.NewRecorder()
	h.ServeHTTP(meARec, newAuthenticatedRequest(http.MethodGet, "/api/auth/me", "", viewerCookiesA))
	if meARec.Code != http.StatusOK {
		t.Fatalf("current session A after self change-password status = %d, want 200", meARec.Code)
	}
	meBRec := httptest.NewRecorder()
	h.ServeHTTP(meBRec, newAuthenticatedRequest(http.MethodGet, "/api/auth/me", "", viewerCookiesB))
	if meBRec.Code != http.StatusUnauthorized {
		t.Fatalf("other session B after self change-password status = %d, want 401", meBRec.Code)
	}

	// 使用新密码可正常登录
	_ = loginTestUser(t, h, "pwd-viewer", selfNewSecret)

	// 校验审计日志记录了真实操作者且绝不泄露任何密码明文
	audits, err := st.ListAuditLogs(context.Background(), 50)
	if err != nil {
		t.Fatalf("ListAuditLogs: %v", err)
	}
	foundResetAudit := false
	foundChangeAudit := false
	for _, entry := range audits {
		joined := entry.Actor + "|" + entry.Action + "|" + entry.Resource + "|" + entry.FilterSummary + "|" + entry.ErrorCode
		if strings.Contains(joined, adminResetSecret) || strings.Contains(joined, selfNewSecret) || strings.Contains(joined, "OldViewer123!") {
			t.Fatalf("audit log leaked plaintext password: %+v", entry)
		}
		if entry.Action == "admin.user.reset_password" && entry.StatusCode == http.StatusOK {
			foundResetAudit = true
			if entry.Actor != "pwd-admin" || entry.ActorRole != store.RoleAdmin {
				t.Errorf("reset audit actor = (%q, %q), want (pwd-admin, admin)", entry.Actor, entry.ActorRole)
			}
		}
		if entry.Action == "auth.change_password" && entry.StatusCode == http.StatusOK {
			foundChangeAudit = true
			if entry.Actor != "pwd-viewer" || entry.ActorRole != store.RoleViewer {
				t.Errorf("change-password audit actor = (%q, %q), want (pwd-viewer, viewer)", entry.Actor, entry.ActorRole)
			}
		}
	}
	if !foundResetAudit || !foundChangeAudit {
		t.Fatalf("missing expected audit logs: reset=%v change=%v", foundResetAudit, foundChangeAudit)
	}
}

func TestAdmin_SessionsListKickOfflineAndNoTokenLeak(t *testing.T) {
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h, st, cleanup := newAuthTestEnv(t, false, "auto", func() time.Time { return fixedNow })
	defer cleanup()

	createTestUserWithPassword(t, st, "sess-admin", "AdminPass123!", store.RoleAdmin, true)
	viewer := createTestUserWithPassword(t, st, "sess-viewer", "ViewerPass123!", store.RoleViewer, true)

	adminCookies := loginTestUser(t, h, "sess-admin", "AdminPass123!")
	viewerCookies := loginTestUser(t, h, "sess-viewer", "ViewerPass123!")

	var viewerRawToken string
	for _, c := range viewerCookies {
		if c.Name == sessionCookieName {
			viewerRawToken = c.Value
		}
	}
	viewerTokenHash := HashSessionToken(viewerRawToken)

	// 1. 列出在线会话：绝不泄露 token_hash 或原始 session cookie
	listRec := httptest.NewRecorder()
	h.ServeHTTP(listRec, newAuthenticatedRequest(http.MethodGet, "/api/admin/sessions", "", adminCookies))
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/admin/sessions status = %d, want 200; body = %s", listRec.Code, listRec.Body.String())
	}
	rawBody := listRec.Body.String()
	if strings.Contains(rawBody, "token_hash") || strings.Contains(rawBody, viewerRawToken) || strings.Contains(rawBody, viewerTokenHash) || strings.Contains(rawBody, viewerTokenHash[:12]) {
		t.Fatalf("sessions list leaked sensitive token material: %s", rawBody)
	}

	var listResp AdminSessionsResponse
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal AdminSessionsResponse: %v", err)
	}
	if len(listResp.Sessions) != 2 {
		t.Fatalf("len(sessions) = %d, want 2", len(listResp.Sessions))
	}

	var viewerSessionID int64
	currentCount := 0
	for _, s := range listResp.Sessions {
		if s.IsCurrent {
			currentCount++
			if s.Username != "sess-admin" {
				t.Errorf("is_current session belongs to %q, want sess-admin", s.Username)
			}
		}
		if s.Username == "sess-viewer" {
			viewerSessionID = s.ID
			if s.SessionPrefix == "" || s.UserID != viewer.ID || s.Role != store.RoleViewer {
				t.Errorf("unexpected viewer session item: %+v", s)
			}
		}
	}
	if currentCount != 1 || viewerSessionID == 0 {
		t.Fatalf("unexpected session markers: currentCount=%d viewerSessionID=%d", currentCount, viewerSessionID)
	}

	// 2. 强制踢下线 viewer 会话 -> 后续携带该 Cookie 的请求立即返回 401
	kickRec := httptest.NewRecorder()
	h.ServeHTTP(kickRec, newAuthenticatedRequest(http.MethodDelete, fmt.Sprintf("/api/admin/sessions/%d", viewerSessionID), "", adminCookies))
	if kickRec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/admin/sessions/%d status = %d, want 200; body = %s", viewerSessionID, kickRec.Code, kickRec.Body.String())
	}

	afterKickRec := httptest.NewRecorder()
	h.ServeHTTP(afterKickRec, newAuthenticatedRequest(http.MethodGet, "/api/auth/me", "", viewerCookies))
	if afterKickRec.Code != http.StatusUnauthorized {
		t.Fatalf("kicked session subsequent request status = %d, want 401", afterKickRec.Code)
	}

	// 3. 批量踢下线某用户全部会话
	viewerCookies2 := loginTestUser(t, h, "sess-viewer", "ViewerPass123!")
	viewerCookies3 := loginTestUser(t, h, "sess-viewer", "ViewerPass123!")
	revokeAllRec := httptest.NewRecorder()
	h.ServeHTTP(revokeAllRec, newAuthenticatedRequest(http.MethodDelete, fmt.Sprintf("/api/admin/users/%d/sessions", viewer.ID), "", adminCookies))
	if revokeAllRec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/admin/users/%d/sessions status = %d, want 200", viewer.ID, revokeAllRec.Code)
	}
	for i, cookies := range [][]*http.Cookie{viewerCookies2, viewerCookies3} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, newAuthenticatedRequest(http.MethodGet, "/api/auth/me", "", cookies))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("viewer session %d after revoke-all status = %d, want 401", i+2, rec.Code)
		}
	}

	// 4. 校验审计日志包含踢下线记录且不泄露令牌或哈希
	audits, err := st.ListAuditLogs(context.Background(), 50)
	if err != nil {
		t.Fatalf("ListAuditLogs: %v", err)
	}
	foundKick := false
	foundRevokeAll := false
	for _, entry := range audits {
		if strings.Contains(entry.FilterSummary, viewerRawToken) || strings.Contains(entry.FilterSummary, viewerTokenHash) {
			t.Fatalf("audit log leaked session token or hash: %+v", entry)
		}
		if entry.Action == "admin.session.revoke" && entry.Actor == "sess-admin" && entry.ActorRole == store.RoleAdmin {
			foundKick = true
		}
		if entry.Action == "admin.user.revoke_sessions" && entry.Actor == "sess-admin" && entry.ActorRole == store.RoleAdmin {
			foundRevokeAll = true
		}
	}
	if !foundKick || !foundRevokeAll {
		t.Fatalf("missing session revocation audit logs: kick=%v revokeAll=%v", foundKick, foundRevokeAll)
	}
}

func TestAdmin_CSRFEnforcementOnNewWriteEndpoints(t *testing.T) {
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h, st, cleanup := newAuthTestEnv(t, false, "auto", func() time.Time { return fixedNow })
	defer cleanup()

	createTestUserWithPassword(t, st, "csrf-admin", "AdminPass123!", store.RoleAdmin, true)
	target := createTestUserWithPassword(t, st, "csrf-target", "ViewerPass123!", store.RoleViewer, true)

	adminCookies := loginTestUser(t, h, "csrf-admin", "AdminPass123!")

	endpoints := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/admin/users", `{"username":"csrf-new","password":"StrongPass123!","role":"viewer"}`},
		{http.MethodPatch, fmt.Sprintf("/api/admin/users/%d/status", target.ID), `{"enabled":false}`},
		{http.MethodPost, fmt.Sprintf("/api/admin/users/%d/reset-password", target.ID), `{"new_password":"NewStrong123!"}`},
		{http.MethodDelete, fmt.Sprintf("/api/admin/users/%d/sessions", target.ID), ""},
		{http.MethodDelete, "/api/admin/sessions/1", ""},
		{http.MethodPost, "/api/auth/change-password", `{"current_password":"AdminPass123!","new_password":"NewAdminPass123!"}`},
	}

	for _, ep := range endpoints {
		// 1. 跨站 Origin 必须返回 403
		reqCross := httptest.NewRequest(ep.method, "http://example.com"+ep.path, strings.NewReader(ep.body))
		reqCross.Header.Set("Origin", "https://evil.example")
		for _, c := range adminCookies {
			reqCross.AddCookie(c)
		}
		recCross := httptest.NewRecorder()
		h.ServeHTTP(recCross, reqCross)
		if recCross.Code != http.StatusForbidden {
			t.Errorf("%s %s cross-origin status = %d, want 403", ep.method, ep.path, recCross.Code)
		}

		// 2. 缺失 Origin/Referer 且缺失 X-CSRF-Token 必须返回 403
		reqMissing := httptest.NewRequest(ep.method, "http://example.com"+ep.path, strings.NewReader(ep.body))
		for _, c := range adminCookies {
			reqMissing.AddCookie(c)
		}
		recMissing := httptest.NewRecorder()
		h.ServeHTTP(recMissing, reqMissing)
		if recMissing.Code != http.StatusForbidden {
			t.Errorf("%s %s missing CSRF status = %d, want 403", ep.method, ep.path, recMissing.Code)
		}

		// 3. 错误的 X-CSRF-Token 必须返回 403
		reqBad := httptest.NewRequest(ep.method, "http://example.com"+ep.path, strings.NewReader(ep.body))
		reqBad.Header.Set("Origin", "http://example.com")
		reqBad.Header.Set(csrfHeaderName, "forged-token")
		for _, c := range adminCookies {
			reqBad.AddCookie(c)
		}
		recBad := httptest.NewRecorder()
		h.ServeHTTP(recBad, reqBad)
		if recBad.Code != http.StatusForbidden {
			t.Errorf("%s %s forged X-CSRF-Token status = %d, want 403", ep.method, ep.path, recBad.Code)
		}
	}
}
