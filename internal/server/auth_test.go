package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/guanjiall/LogLens/internal/config"
	"github.com/guanjiall/LogLens/internal/store"
	"github.com/guanjiall/LogLens/internal/victorialogs"
)

// createTestUserWithPassword 在测试 SQLite 存储中创建带有 bcrypt 哈希密码的合成用户。
func createTestUserWithPassword(t *testing.T, st *store.Store, username, password, role string, enabled bool) *store.User {
	t.Helper()
	hash, err := HashPassword(password)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	u, err := st.CreateUser(context.Background(), username, username, hash, role, enabled)
	if err != nil {
		t.Fatalf("CreateUser(%q): %v", username, err)
	}
	return u
}

// loginTestUser 通过 POST /api/auth/login 获取真实会话与 CSRF Cookie。
func loginTestUser(t *testing.T, h http.Handler, username, password string) []*http.Cookie {
	t.Helper()
	payload, _ := json.Marshal(LoginRequest{Username: username, Password: password})
	req := httptest.NewRequest(http.MethodPost, "http://example.com/api/auth/login", strings.NewReader(string(payload)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://example.com")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login(%q) status = %d, want 200; body = %s", username, rec.Code, rec.Body.String())
	}
	return rec.Result().Cookies()
}

// newAuthenticatedRequest 构造携带会话 Cookie 与同源 Origin 头的测试请求。
func newAuthenticatedRequest(method, target, body string, cookies []*http.Cookie) *http.Request {
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, "http://example.com"+target, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, "http://example.com"+target, nil)
	}
	req.Header.Set("Origin", "http://example.com")
	for _, c := range cookies {
		req.AddCookie(c)
		if c.Name == csrfCookieName {
			req.Header.Set(csrfHeaderName, c.Value)
		}
	}
	return req
}

func newAuthTestEnv(t *testing.T, trustProxyHeaders bool, cookieSecure string, nowFn func() time.Time) (http.Handler, *store.Store, func()) {
	t.Helper()
	vlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		switch r.URL.Path {
		case "/select/logsql/field_values":
			_, _ = w.Write([]byte(`{"values":[]}`))
		case "/select/logsql/hits":
			_, _ = w.Write([]byte(`{"hits":[]}`))
		}
	}))

	dbPath := filepath.Join(t.TempDir(), "auth-test.db")
	st, err := store.Open(dbPath)
	if err != nil {
		vlSrv.Close()
		t.Fatalf("store.Open: %v", err)
	}

	cfg := config.Config{
		Addr:                 ":8080",
		VictoriaLogsURL:      vlSrv.URL,
		SQLitePath:           dbPath,
		LogLevel:             "info",
		Env:                  "test",
		QueryTimeout:         2 * time.Second,
		MaxConcurrentQueries: 8,
		TrustProxyHeaders:    trustProxyHeaders,
		SessionTTL:           2 * time.Hour,
		CookieSecure:         cookieSecure,
	}

	h := NewHandlerWithDeps(cfg, fstest.MapFS{
		"dist/index.html": &fstest.MapFile{Data: []byte("<!doctype html><html><body>SPA</body></html>")},
	}, testLogger(), Dependencies{
		VictoriaLogs: victorialogs.NewClient(victorialogs.Options{
			BaseURL:              vlSrv.URL,
			QueryTimeout:         2 * time.Second,
			MaxConcurrentQueries: 8,
		}),
		Store:             st,
		Now:               nowFn,
		LoginMaxFailures:  3,
		LoginWindow:       time.Minute,
		DisableLoginDelay: true,
	})

	cleanup := func() {
		_ = st.Close()
		vlSrv.Close()
	}
	return h, st, cleanup
}

func TestAuth_UnauthenticatedProtectedEndpointsReturn401(t *testing.T) {
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h, _, cleanup := newAuthTestEnv(t, false, "auto", func() time.Time { return fixedNow })
	defer cleanup()

	// 公开端点无需登录即可访问
	for _, path := range []string{"/healthz", "/api/health", "/"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("public GET %s status = %d, want 200", path, rec.Code)
		}
	}

	// 所有受保护 /api/* 端点在未认证时必须返回 401
	protected := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/search", `{}`},
		{http.MethodPost, "/api/search/facets", `{}`},
		{http.MethodPost, "/api/search/histogram", `{}`},
		{http.MethodPost, "/api/methods/ranking", `{}`},
		{http.MethodGet, "/api/auth/me", ""},
		{http.MethodPost, "/api/auth/logout", ""},
		{http.MethodGet, "/api/admin/users", ""},
		{http.MethodGet, "/api/v1/unknown", ""},
	}

	for _, tc := range protected {
		req := httptest.NewRequest(tc.method, "http://example.com"+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Origin", "http://example.com")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("unauthenticated %s %s status = %d, want 401; body = %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestAuth_LoginFailuresRateLimitExpiredAndLogout(t *testing.T) {
	currentNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h, st, cleanup := newAuthTestEnv(t, false, "auto", func() time.Time { return currentNow })
	defer cleanup()

	createTestUserWithPassword(t, st, "demo-admin", "Strong-Demo-Pass-1!", store.RoleAdmin, true)
	createTestUserWithPassword(t, st, "disabled-user", "Strong-Demo-Pass-2!", store.RoleViewer, false)

	// 错误密码、不存在用户名、已禁用账号均返回 401 且错误文案完全一致（不泄露账号状态）
	failureCases := []struct {
		name     string
		username string
		password string
		ip       string
	}{
		{"wrong password", "demo-admin", "Wrong-Pass!", "198.51.100.1:1234"},
		{"unknown username", "nonexistent-user", "Strong-Demo-Pass-1!", "198.51.100.2:1234"},
		{"disabled user", "disabled-user", "Strong-Demo-Pass-2!", "198.51.100.3:1234"},
	}

	for _, tc := range failureCases {
		t.Run(tc.name, func(t *testing.T) {
			payload, _ := json.Marshal(LoginRequest{Username: tc.username, Password: tc.password})
			req := httptest.NewRequest(http.MethodPost, "http://example.com/api/auth/login", strings.NewReader(string(payload)))
			req.RemoteAddr = tc.ip
			req.Header.Set("Origin", "http://example.com")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s status = %d, want 401; body = %s", tc.name, rec.Code, rec.Body.String())
			}
			var errResp errorResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
				t.Fatalf("unmarshal errorResponse: %v", err)
			}
			if errResp.Code != "invalid_credentials" || errResp.Error != unifiedLoginErrorMsg {
				t.Errorf("%s error = (%q, %q), want (invalid_credentials, %q)", tc.name, errResp.Code, errResp.Error, unifiedLoginErrorMsg)
			}
		})
	}

	// 登录限流：同一 IP 连续失败达到阈值（3 次）后返回 429
	t.Run("rate limit after repeated failures", func(t *testing.T) {
		for i := 0; i < 3; i++ {
			req := httptest.NewRequest(http.MethodPost, "http://example.com/api/auth/login", strings.NewReader(`{"username":"brute-target","password":"wrong"}`))
			req.RemoteAddr = "198.51.100.99:5555"
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("attempt %d status = %d, want 401", i+1, rec.Code)
			}
		}
		req := httptest.NewRequest(http.MethodPost, "http://example.com/api/auth/login", strings.NewReader(`{"username":"brute-target","password":"wrong"}`))
		req.RemoteAddr = "198.51.100.99:5555"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("4th failed attempt status = %d, want 429; body = %s", rec.Code, rec.Body.String())
		}
	})

	// 正常登录：校验 Cookie 属性、SQLite 仅存哈希而非明文、/api/auth/me 返回用户信息
	cookies := loginTestUser(t, h, "demo-admin", "Strong-Demo-Pass-1!")
	var sessionCookie *http.Cookie
	for _, c := range cookies {
		if c.Name == sessionCookieName {
			sessionCookie = c
		}
	}
	if sessionCookie == nil || sessionCookie.Value == "" {
		t.Fatalf("expected %s cookie to be set", sessionCookieName)
	}
	if !sessionCookie.HttpOnly || sessionCookie.SameSite != http.SameSiteLaxMode || sessionCookie.Path != "/" {
		t.Errorf("unexpected session cookie flags: HttpOnly=%v SameSite=%v Path=%q", sessionCookie.HttpOnly, sessionCookie.SameSite, sessionCookie.Path)
	}

	// 验证数据库中仅存储 Token 哈希，查明文查不到、查 SHA-256 哈希可查到
	if sessPlain, _, _ := st.GetSessionWithUser(context.Background(), sessionCookie.Value); sessPlain != nil {
		t.Fatalf("plaintext session token must NEVER be stored in SQLite")
	}
	if sessHashed, _, err := st.GetSessionWithUser(context.Background(), HashSessionToken(sessionCookie.Value)); err != nil || sessHashed == nil {
		t.Fatalf("expected hashed session in SQLite, got sess=%+v err=%v", sessHashed, err)
	}

	// /api/auth/me 正常返回当前登录用户
	meRec := httptest.NewRecorder()
	h.ServeHTTP(meRec, newAuthenticatedRequest(http.MethodGet, "/api/auth/me", "", cookies))
	if meRec.Code != http.StatusOK {
		t.Fatalf("GET /api/auth/me status = %d, want 200; body = %s", meRec.Code, meRec.Body.String())
	}
	var meResp AuthResponse
	if err := json.Unmarshal(meRec.Body.Bytes(), &meResp); err != nil {
		t.Fatalf("unmarshal AuthResponse: %v", err)
	}
	if meResp.User.Username != "demo-admin" || meResp.User.Role != store.RoleAdmin {
		t.Errorf("unexpected /api/auth/me user: %+v", meResp.User)
	}

	// 登出后原会话失效，再次访问返回 401
	logoutRec := httptest.NewRecorder()
	h.ServeHTTP(logoutRec, newAuthenticatedRequest(http.MethodPost, "/api/auth/logout", "", cookies))
	if logoutRec.Code != http.StatusOK {
		t.Fatalf("POST /api/auth/logout status = %d, want 200; body = %s", logoutRec.Code, logoutRec.Body.String())
	}
	afterLogoutRec := httptest.NewRecorder()
	h.ServeHTTP(afterLogoutRec, newAuthenticatedRequest(http.MethodGet, "/api/auth/me", "", cookies))
	if afterLogoutRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/auth/me after logout status = %d, want 401", afterLogoutRec.Code)
	}

	// 会话过期后访问返回 401
	cookies2 := loginTestUser(t, h, "demo-admin", "Strong-Demo-Pass-1!")
	currentNow = currentNow.Add(3 * time.Hour)
	expiredRec := httptest.NewRecorder()
	h.ServeHTTP(expiredRec, newAuthenticatedRequest(http.MethodGet, "/api/auth/me", "", cookies2))
	if expiredRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/auth/me after expiration status = %d, want 401", expiredRec.Code)
	}
}

func TestAuth_SecureCookieOverHTTPS(t *testing.T) {
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h, st, cleanup := newAuthTestEnv(t, true, "auto", func() time.Time { return fixedNow })
	defer cleanup()

	createTestUserWithPassword(t, st, "tls-admin", "Strong-Demo-Pass-3!", store.RoleAdmin, true)

	// 场景 1：直接 TLS 请求下 Cookie 必须带 Secure 标志
	reqTLS := httptest.NewRequest(http.MethodPost, "https://example.com/api/auth/login", strings.NewReader(`{"username":"tls-admin","password":"Strong-Demo-Pass-3!"}`))
	reqTLS.TLS = &tls.ConnectionState{}
	reqTLS.Header.Set("Origin", "https://example.com")
	recTLS := httptest.NewRecorder()
	h.ServeHTTP(recTLS, reqTLS)
	if recTLS.Code != http.StatusOK {
		t.Fatalf("TLS login status = %d, want 200", recTLS.Code)
	}
	for _, c := range recTLS.Result().Cookies() {
		if c.Name == sessionCookieName && !c.Secure {
			t.Errorf("expected Secure=true for TLS login session cookie")
		}
	}

	// 场景 2：受信任代理传入 X-Forwarded-Proto: https 时 Cookie 必须带 Secure 标志
	reqProxy := httptest.NewRequest(http.MethodPost, "http://example.com/api/auth/login", strings.NewReader(`{"username":"tls-admin","password":"Strong-Demo-Pass-3!"}`))
	reqProxy.Header.Set("X-Forwarded-Proto", "https")
	reqProxy.Header.Set("Origin", "http://example.com")
	recProxy := httptest.NewRecorder()
	h.ServeHTTP(recProxy, reqProxy)
	if recProxy.Code != http.StatusOK {
		t.Fatalf("proxy HTTPS login status = %d, want 200", recProxy.Code)
	}
	for _, c := range recProxy.Result().Cookies() {
		if c.Name == sessionCookieName && !c.Secure {
			t.Errorf("expected Secure=true when trusted proxy sends X-Forwarded-Proto: https")
		}
	}
}

func TestAuth_RBACAuditActorAndNoHeaderSpoofing(t *testing.T) {
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	// 即便 LOGLENS_TRUST_PROXY_HEADERS=true，也绝不能绕过应用登录、越权或伪造审计操作者
	h, st, cleanup := newAuthTestEnv(t, true, "auto", func() time.Time { return fixedNow })
	defer cleanup()

	createTestUserWithPassword(t, st, "real-viewer", "Viewer-Pass-123!", store.RoleViewer, true)
	createTestUserWithPassword(t, st, "real-admin", "Admin-Pass-123!", store.RoleAdmin, true)

	// 1. 未登录时伪造 X-LogLens-User / X-LogLens-Role 仍必须返回 401
	spoofUnauth := httptest.NewRequest(http.MethodPost, "http://example.com/api/search", strings.NewReader(`{}`))
	spoofUnauth.Header.Set("Origin", "http://example.com")
	spoofUnauth.Header.Set("X-LogLens-User", "spoofed-admin")
	spoofUnauth.Header.Set("X-LogLens-Role", "admin")
	recUnauth := httptest.NewRecorder()
	h.ServeHTTP(recUnauth, spoofUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated request with spoofed headers status = %d, want 401", recUnauth.Code)
	}

	// 2. viewer 登录后可查询日志，但伪造 X-LogLens-Role: admin 无法越权访问管理员接口
	viewerCookies := loginTestUser(t, h, "real-viewer", "Viewer-Pass-123!")

	viewerSearchReq := newAuthenticatedRequest(http.MethodPost, "/api/search", `{}`, viewerCookies)
	viewerSearchReq.Header.Set("X-LogLens-User", "spoofed-admin")
	viewerSearchReq.Header.Set("X-LogLens-Role", "admin")
	viewerSearchRec := httptest.NewRecorder()
	h.ServeHTTP(viewerSearchRec, viewerSearchReq)
	if viewerSearchRec.Code != http.StatusOK {
		t.Fatalf("viewer POST /api/search status = %d, want 200; body = %s", viewerSearchRec.Code, viewerSearchRec.Body.String())
	}

	viewerAdminReq := newAuthenticatedRequest(http.MethodGet, "/api/admin/users", "", viewerCookies)
	viewerAdminReq.Header.Set("X-LogLens-User", "spoofed-admin")
	viewerAdminReq.Header.Set("X-LogLens-Role", "admin")
	viewerAdminRec := httptest.NewRecorder()
	h.ServeHTTP(viewerAdminRec, viewerAdminReq)
	if viewerAdminRec.Code != http.StatusForbidden {
		t.Fatalf("viewer GET /api/admin/users with spoofed admin header status = %d, want 403", viewerAdminRec.Code)
	}

	// 校验审计日志记录的是会话真实用户 real-viewer / viewer，而非伪造的 spoofed-admin / admin
	audits, err := st.ListAuditLogs(context.Background(), 10)
	if err != nil {
		t.Fatalf("ListAuditLogs: %v", err)
	}
	foundSearchAudit := false
	for _, entry := range audits {
		if entry.Action == "logs.search" {
			foundSearchAudit = true
			if entry.Actor != "real-viewer" || entry.ActorRole != store.RoleViewer {
				t.Errorf("search audit = (actor=%q, role=%q), want (real-viewer, viewer)", entry.Actor, entry.ActorRole)
			}
		}
	}
	if !foundSearchAudit {
		t.Fatalf("expected logs.search audit entry")
	}

	// 3. admin 登录后可正常访问管理员接口
	adminCookies := loginTestUser(t, h, "real-admin", "Admin-Pass-123!")
	adminUsersRec := httptest.NewRecorder()
	h.ServeHTTP(adminUsersRec, newAuthenticatedRequest(http.MethodGet, "/api/admin/users", "", adminCookies))
	if adminUsersRec.Code != http.StatusOK {
		t.Fatalf("admin GET /api/admin/users status = %d, want 200; body = %s", adminUsersRec.Code, adminUsersRec.Body.String())
	}
	if strings.Contains(adminUsersRec.Body.String(), "password_hash") {
		t.Errorf("admin users response must never contain password_hash")
	}
}

func TestAuth_CSRFProtectionAndSameOriginCORS(t *testing.T) {
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h, st, cleanup := newAuthTestEnv(t, false, "auto", func() time.Time { return fixedNow })
	defer cleanup()

	createTestUserWithPassword(t, st, "csrf-viewer", "Viewer-Pass-123!", store.RoleViewer, true)
	cookies := loginTestUser(t, h, "csrf-viewer", "Viewer-Pass-123!")

	writeEndpoints := []string{
		"/api/search",
		"/api/search/facets",
		"/api/search/histogram",
		"/api/methods/ranking",
		"/api/auth/logout",
	}

	for _, ep := range writeEndpoints {
		// 1. 跨站 Origin 必须返回 403
		reqCrossOrigin := httptest.NewRequest(http.MethodPost, "http://example.com"+ep, strings.NewReader(`{}`))
		reqCrossOrigin.Header.Set("Origin", "https://evil.example")
		for _, c := range cookies {
			reqCrossOrigin.AddCookie(c)
		}
		recCrossOrigin := httptest.NewRecorder()
		h.ServeHTTP(recCrossOrigin, reqCrossOrigin)
		if recCrossOrigin.Code != http.StatusForbidden {
			t.Errorf("%s cross-origin Origin status = %d, want 403", ep, recCrossOrigin.Code)
		}
		if acao := recCrossOrigin.Header().Get("Access-Control-Allow-Origin"); acao != "" {
			t.Errorf("%s unexpectedly set Access-Control-Allow-Origin=%q", ep, acao)
		}

		// 2. 跨站 Referer 必须返回 403
		reqCrossRef := httptest.NewRequest(http.MethodPost, "http://example.com"+ep, strings.NewReader(`{}`))
		reqCrossRef.Header.Set("Referer", "https://evil.example/phish")
		for _, c := range cookies {
			reqCrossRef.AddCookie(c)
		}
		recCrossRef := httptest.NewRecorder()
		h.ServeHTTP(recCrossRef, reqCrossRef)
		if recCrossRef.Code != http.StatusForbidden {
			t.Errorf("%s cross-origin Referer status = %d, want 403", ep, recCrossRef.Code)
		}

		// 3. 缺失 Origin/Referer 且未携带 X-CSRF-Token 必须返回 403
		reqNoHeaders := httptest.NewRequest(http.MethodPost, "http://example.com"+ep, strings.NewReader(`{}`))
		for _, c := range cookies {
			reqNoHeaders.AddCookie(c)
		}
		recNoHeaders := httptest.NewRecorder()
		h.ServeHTTP(recNoHeaders, reqNoHeaders)
		if recNoHeaders.Code != http.StatusForbidden {
			t.Errorf("%s missing Origin/Referer/CSRF token status = %d, want 403", ep, recNoHeaders.Code)
		}

		// 4. 伪造错误的 X-CSRF-Token 即使同源也必须返回 403
		reqBadCSRF := httptest.NewRequest(http.MethodPost, "http://example.com"+ep, strings.NewReader(`{}`))
		reqBadCSRF.Header.Set("Origin", "http://example.com")
		reqBadCSRF.Header.Set(csrfHeaderName, "invalid-csrf-token")
		for _, c := range cookies {
			reqBadCSRF.AddCookie(c)
		}
		recBadCSRF := httptest.NewRecorder()
		h.ServeHTTP(recBadCSRF, reqBadCSRF)
		if recBadCSRF.Code != http.StatusForbidden {
			t.Errorf("%s invalid X-CSRF-Token status = %d, want 403", ep, recBadCSRF.Code)
		}
	}

	// 5. 仅携带合法双重提交 X-CSRF-Token（即使省略 Origin/Referer）可正常通过
	reqValidCSRF := httptest.NewRequest(http.MethodPost, "http://example.com/api/search", strings.NewReader(`{}`))
	for _, c := range cookies {
		reqValidCSRF.AddCookie(c)
		if c.Name == csrfCookieName {
			reqValidCSRF.Header.Set(csrfHeaderName, c.Value)
		}
	}
	recValidCSRF := httptest.NewRecorder()
	h.ServeHTTP(recValidCSRF, reqValidCSRF)
	if recValidCSRF.Code != http.StatusOK {
		t.Errorf("valid double-submit CSRF token status = %d, want 200; body = %s", recValidCSRF.Code, recValidCSRF.Body.String())
	}
}
