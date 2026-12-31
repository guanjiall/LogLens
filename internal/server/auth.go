package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/guanjiall/LogLens/internal/store"
)

const (
	// sessionCookieName 为服务端下发的 HttpOnly 会话 Cookie 名称。
	sessionCookieName = "loglens_session"
	// csrfCookieName 为前端读取并回传至 X-CSRF-Token 请求头的双重提交 Cookie 名称。
	csrfCookieName = "loglens_csrf"
	// csrfHeaderName 为写接口可选携带的 CSRF 令牌请求头名称。
	csrfHeaderName = "X-CSRF-Token"

	// unifiedLoginErrorMsg 登录失败统一提示，避免泄露用户名是否存在、密码错误或账号被禁用。
	unifiedLoginErrorMsg = "用户名或密码错误"

	defaultLoginMaxFailures = 5
	defaultLoginWindow      = time.Minute
)

// dummyPasswordHash 在用户不存在或未配置密码时用于执行等时 bcrypt 校验，降低时序侧信道风险。
var dummyPasswordHash = mustGenerateDummyBcryptHash()

func mustGenerateDummyBcryptHash() string {
	h, err := bcrypt.GenerateFromPassword([]byte("loglens-dummy-constant-time-check"), bcrypt.MinCost)
	if err != nil {
		return ""
	}
	return string(h)
}

type authContextKey struct{}
type sessionContextKey struct{}

// LoginRequest 定义 POST /api/auth/login 接口接收的 JSON 请求体。
type LoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// AuthUser 表示对外返回的安全用户视图（不包含 password_hash）。
type AuthUser struct {
	ID          int64      `json:"id"`
	Username    string     `json:"username"`
	DisplayName string     `json:"display_name"`
	Role        string     `json:"role"`
	Enabled     bool       `json:"enabled"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	LastLoginAt *time.Time `json:"last_login_at,omitempty"`
}

// AuthResponse 定义 /api/auth/login 与 /api/auth/me 的响应结构。
type AuthResponse struct {
	User AuthUser `json:"user"`
}

// AdminUsersResponse 定义 GET /api/admin/users 的响应结构。
type AdminUsersResponse struct {
	Users []AuthUser `json:"users"`
}

// HashPassword 使用 bcrypt 对明文密码进行安全哈希（纯 Go 实现，兼容 CGO_ENABLED=0）。
func HashPassword(password string) (string, error) {
	if strings.TrimSpace(password) == "" {
		return "", fmt.Errorf("password must not be empty")
	}
	hashed, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("hash password: %w", err)
	}
	return string(hashed), nil
}

// VerifyPassword 使用 bcrypt 校验明文密码是否匹配哈希；
// 若哈希为空仍会执行一次假校验以减少响应耗时差异。
func VerifyPassword(hash, password string) bool {
	if strings.TrimSpace(hash) == "" || password == "" {
		if dummyPasswordHash != "" {
			_ = bcrypt.CompareHashAndPassword([]byte(dummyPasswordHash), []byte(password))
		}
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// HashSessionToken 计算会话明文令牌的 SHA-256 十六进制摘要，仅将摘要持久化到 SQLite。
func HashSessionToken(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

func generateRandomToken(byteLen int) (string, error) {
	buf := make([]byte, byteLen)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate random token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func contextWithUser(ctx context.Context, u *store.User) context.Context {
	return context.WithValue(ctx, authContextKey{}, u)
}

func contextWithSession(ctx context.Context, s *store.Session) context.Context {
	return context.WithValue(ctx, sessionContextKey{}, s)
}

// authenticatedUserFromContext 从请求上下文中提取经过会话认证的真实用户。
func authenticatedUserFromContext(ctx context.Context) (*store.User, bool) {
	u, ok := ctx.Value(authContextKey{}).(*store.User)
	if !ok || u == nil {
		return nil, false
	}
	return u, true
}

// authenticatedSessionFromContext 从请求上下文中提取当前请求关联的真实会话。
func authenticatedSessionFromContext(ctx context.Context) (*store.Session, bool) {
	s, ok := ctx.Value(sessionContextKey{}).(*store.Session)
	if !ok || s == nil {
		return nil, false
	}
	return s, true
}

func toAuthUser(u *store.User) AuthUser {
	return AuthUser{
		ID:          u.ID,
		Username:    u.Username,
		DisplayName: u.DisplayName,
		Role:        u.Role,
		Enabled:     u.Enabled,
		CreatedAt:   u.CreatedAt,
		UpdatedAt:   u.UpdatedAt,
		LastLoginAt: u.LastLoginAt,
	}
}

// loginRateLimiter 基于滑动窗口对登录失败按客户端 IP 与用户名维度进行防爆破限流。
type loginRateLimiter struct {
	mu          sync.Mutex
	maxFailures int
	window      time.Duration
	attempts    map[string][]time.Time
}

func newLoginRateLimiter(maxFailures int, window time.Duration) *loginRateLimiter {
	if maxFailures <= 0 {
		maxFailures = defaultLoginMaxFailures
	}
	if window <= 0 {
		window = defaultLoginWindow
	}
	return &loginRateLimiter{
		maxFailures: maxFailures,
		window:      window,
		attempts:    make(map[string][]time.Time),
	}
}

func (l *loginRateLimiter) isBlocked(keys []string, now time.Time) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	cutoff := now.Add(-l.window)
	for _, key := range keys {
		if key == "" {
			continue
		}
		recent := filterRecentTimes(l.attempts[key], cutoff)
		if len(recent) == 0 {
			delete(l.attempts, key)
			continue
		}
		l.attempts[key] = recent
		if len(recent) >= l.maxFailures {
			return true
		}
	}
	return false
}

func (l *loginRateLimiter) recordFailure(keys []string, now time.Time) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	cutoff := now.Add(-l.window)
	for _, key := range keys {
		if key == "" {
			continue
		}
		recent := filterRecentTimes(l.attempts[key], cutoff)
		recent = append(recent, now)
		l.attempts[key] = recent
	}
}

func (l *loginRateLimiter) reset(keys []string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	for _, key := range keys {
		if key != "" {
			delete(l.attempts, key)
		}
	}
}

func filterRecentTimes(times []time.Time, cutoff time.Time) []time.Time {
	if len(times) == 0 {
		return nil
	}
	kept := times[:0]
	for _, ts := range times {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	return kept
}

func clientIP(r *http.Request, trustProxyHeaders bool) string {
	if trustProxyHeaders {
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			parts := strings.Split(xff, ",")
			if len(parts) > 0 && strings.TrimSpace(parts[0]) != "" {
				return strings.TrimSpace(parts[0])
			}
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

// isSecureRequest 判断当前响应是否应为 Cookie 设置 Secure 标志。
func isSecureRequest(r *http.Request, cookieSecureMode string, trustProxyHeaders bool) bool {
	switch strings.ToLower(strings.TrimSpace(cookieSecureMode)) {
	case "true":
		return true
	case "false":
		return false
	default:
		if r.TLS != nil {
			return true
		}
		if trustProxyHeaders && strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
			return true
		}
		return false
	}
}

func setAuthCookies(w http.ResponseWriter, r *http.Request, sessionToken, csrfToken string, expiresAt time.Time, ttl time.Duration, cookieSecureMode string, trustProxyHeaders bool) {
	secure := isSecureRequest(r, cookieSecureMode, trustProxyHeaders)
	maxAge := int(ttl.Seconds())
	if maxAge < 0 {
		maxAge = 0
	}

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    sessionToken,
		Path:     "/",
		Expires:  expiresAt.UTC(),
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookieName,
		Value:    csrfToken,
		Path:     "/",
		Expires:  expiresAt.UTC(),
		MaxAge:   maxAge,
		HttpOnly: false,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func clearAuthCookies(w http.ResponseWriter, r *http.Request, cookieSecureMode string, trustProxyHeaders bool) {
	secure := isSecureRequest(r, cookieSecureMode, trustProxyHeaders)
	expired := time.Unix(0, 0).UTC()

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		Expires:  expired,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookieName,
		Value:    "",
		Path:     "/",
		Expires:  expired,
		MaxAge:   -1,
		HttpOnly: false,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// authMiddleware 强制校验会话 Cookie；未登录、会话过期或用户已禁用时均返回 401 Unauthorized。
// 即使 LOGLENS_TRUST_PROXY_HEADERS=true，也绝不通过客户端或代理请求头绕过应用登录。
func (a *apiHandler) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.store == nil {
			writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
			return
		}

		cookie, err := r.Cookie(sessionCookieName)
		if err != nil || strings.TrimSpace(cookie.Value) == "" {
			writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
			return
		}

		tokenHash := HashSessionToken(cookie.Value)
		sess, user, err := a.store.GetSessionWithUser(r.Context(), tokenHash)
		if err != nil {
			a.logger.Error("failed to load session from sqlite", "error", err)
			writeAPIError(w, http.StatusInternalServerError, "internal_error", "认证服务暂时不可用")
			return
		}
		if sess == nil || user == nil {
			writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
			return
		}

		now := a.now()
		if !now.Before(sess.ExpiresAt) {
			_ = a.store.DeleteSessionByTokenHash(r.Context(), tokenHash)
			clearAuthCookies(w, r, a.cookieSecure, a.trustProxyHeaders)
			writeAPIError(w, http.StatusUnauthorized, "unauthorized", "登录会话已过期，请重新登录")
			return
		}
		if !user.Enabled {
			writeAPIError(w, http.StatusUnauthorized, "unauthorized", "账号已被禁用")
			return
		}

		ctx := contextWithUser(r.Context(), user)
		ctx = contextWithSession(ctx, sess)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// requireRole 构造 RBAC 角色校验中间件，仅允许指定角色访问目标接口。
func (a *apiHandler) requireRole(allowedRoles ...string) func(http.Handler) http.Handler {
	allowed := make(map[string]struct{}, len(allowedRoles))
	for _, role := range allowedRoles {
		allowed[strings.ToLower(strings.TrimSpace(role))] = struct{}{}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			user, ok := authenticatedUserFromContext(r.Context())
			if !ok {
				writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
				return
			}
			if _, ok := allowed[strings.ToLower(strings.TrimSpace(user.Role))]; !ok {
				writeAPIError(w, http.StatusForbidden, "forbidden", "当前角色无权执行此操作")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// csrfMiddleware 对基于 Cookie 的写请求（POST/PUT/PATCH/DELETE）实施同源与 CSRF 令牌校验。
// 当 requireOriginOrToken 为 true（已认证写接口）时：
// 1. 拒绝 Sec-Fetch-Site: cross-site；
// 2. 若携带 Origin 或 Referer，必须与当前 Host 严格同源；
// 3. 若携带 X-CSRF-Token，必须与 loglens_csrf Cookie 常量时间一致；
// 4. 若同时缺失 Origin 与 Referer，则必须提供合法的 X-CSRF-Token 双重提交令牌。
func (a *apiHandler) csrfMiddleware(requireOriginOrToken bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			next.ServeHTTP(w, r)
			return
		}

		if err := validateCSRF(r, requireOriginOrToken); err != nil {
			writeAPIError(w, http.StatusForbidden, "csrf_rejected", err.Error())
			return
		}
		next.ServeHTTP(w, r)
	})
}

func validateCSRF(r *http.Request, requireOriginOrToken bool) error {
	if secFetchSite := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")); secFetchSite != "" {
		if strings.EqualFold(secFetchSite, "cross-site") {
			return fmt.Errorf("cross-site request blocked by CSRF protection")
		}
	}

	hasOriginOrReferer := false
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		hasOriginOrReferer = true
		if !isSameOriginHeader(origin, r.Host) {
			return fmt.Errorf("invalid request Origin header")
		}
	} else if referer := strings.TrimSpace(r.Header.Get("Referer")); referer != "" {
		hasOriginOrReferer = true
		if !isSameOriginHeader(referer, r.Host) {
			return fmt.Errorf("invalid request Referer header")
		}
	}

	csrfHeader := strings.TrimSpace(r.Header.Get(csrfHeaderName))
	if csrfHeader != "" {
		if !verifyDoubleSubmitCSRFToken(r, csrfHeader) {
			return fmt.Errorf("invalid CSRF token")
		}
		return nil
	}

	if requireOriginOrToken && !hasOriginOrReferer {
		return fmt.Errorf("missing same-origin header or CSRF token")
	}
	return nil
}

func isSameOriginHeader(rawURL, requestHost string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if strings.TrimSpace(u.Host) == "" || strings.TrimSpace(requestHost) == "" {
		return false
	}
	return strings.EqualFold(u.Host, requestHost)
}

func verifyDoubleSubmitCSRFToken(r *http.Request, headerToken string) bool {
	cookie, err := r.Cookie(csrfCookieName)
	if err != nil {
		return false
	}
	cookieToken := strings.TrimSpace(cookie.Value)
	if cookieToken == "" || len(cookieToken) != len(headerToken) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(cookieToken), []byte(headerToken)) == 1
}

// handleLogin 处理 POST /api/auth/login 登录认证请求。
func (a *apiHandler) handleLogin(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	if a.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "auth_unavailable", "认证存储未初始化")
		return
	}

	var req LoginRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	username := strings.TrimSpace(req.Username)
	password := req.Password
	if username == "" || password == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "请输入用户名和密码")
		return
	}

	now := a.now()
	ip := clientIP(r, a.trustProxyHeaders)
	rateKeys := []string{"ip:" + ip, "user:" + strings.ToLower(username)}
	if a.loginLimiter != nil && a.loginLimiter.isBlocked(rateKeys, now) {
		a.recordAuthAudit(r.Context(), username, "", "auth.login", "/api/auth/login", http.StatusTooManyRequests, time.Since(startedAt), "rate_limited")
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "登录尝试过于频繁，请稍后再试")
		return
	}

	user, err := a.store.GetUserByUsername(r.Context(), username)
	if err != nil {
		a.logger.Error("failed to query user during login", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "认证服务暂时不可用")
		return
	}

	passwordHash := ""
	if user != nil {
		passwordHash = user.PasswordHash
	}
	passwordMatched := VerifyPassword(passwordHash, password)

	if user == nil || !user.Enabled || !passwordMatched {
		if a.loginLimiter != nil {
			a.loginLimiter.recordFailure(rateKeys, now)
		}
		if a.loginFailDelay > 0 {
			time.Sleep(a.loginFailDelay)
		}
		a.recordAuthAudit(r.Context(), username, "", "auth.login", "/api/auth/login", http.StatusUnauthorized, time.Since(startedAt), "invalid_credentials")
		writeAPIError(w, http.StatusUnauthorized, "invalid_credentials", unifiedLoginErrorMsg)
		return
	}

	if a.loginLimiter != nil {
		a.loginLimiter.reset(rateKeys)
	}

	rawSessionToken, err := generateRandomToken(32)
	if err != nil {
		a.logger.Error("failed to generate session token", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "创建会话失败")
		return
	}
	csrfToken, err := generateRandomToken(24)
	if err != nil {
		a.logger.Error("failed to generate csrf token", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "创建会话失败")
		return
	}

	ttl := a.sessionTTL
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	expiresAt := now.Add(ttl)

	if err := a.store.CreateSessionWithMeta(
		r.Context(),
		user.ID,
		HashSessionToken(rawSessionToken),
		ip,
		truncateUserAgent(r.UserAgent()),
		now,
		expiresAt,
	); err != nil {
		a.logger.Error("failed to persist session", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "创建会话失败")
		return
	}
	if err := a.store.UpdateUserLastLogin(r.Context(), user.ID, now); err != nil {
		a.logger.Warn("failed to update user last_login_at", "error", err, "user_id", user.ID)
	} else {
		loginTime := now
		user.LastLoginAt = &loginTime
	}

	setAuthCookies(w, r, rawSessionToken, csrfToken, expiresAt, ttl, a.cookieSecure, a.trustProxyHeaders)
	a.recordAuthAudit(r.Context(), user.Username, user.Role, "auth.login", "/api/auth/login", http.StatusOK, time.Since(startedAt), "")

	writeJSON(w, http.StatusOK, AuthResponse{
		User: toAuthUser(user),
	})
}

// handleLogout 处理 POST /api/auth/logout 登出请求，销毁 SQLite 会话并清理 Cookie。
func (a *apiHandler) handleLogout(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	user, ok := authenticatedUserFromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}

	if cookie, err := r.Cookie(sessionCookieName); err == nil && strings.TrimSpace(cookie.Value) != "" {
		if err := a.store.DeleteSessionByTokenHash(r.Context(), HashSessionToken(cookie.Value)); err != nil {
			a.logger.Warn("failed to delete session during logout", "error", err)
		}
	}

	clearAuthCookies(w, r, a.cookieSecure, a.trustProxyHeaders)
	a.recordAuthAudit(r.Context(), user.Username, user.Role, "auth.logout", "/api/auth/logout", http.StatusOK, time.Since(startedAt), "")

	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleMe 处理 GET /api/auth/me 请求，返回当前已登录用户的基本信息与角色。
func (a *apiHandler) handleMe(w http.ResponseWriter, r *http.Request) {
	user, ok := authenticatedUserFromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}
	writeJSON(w, http.StatusOK, AuthResponse{
		User: toAuthUser(user),
	})
}

// handleAdminListUsers 处理 GET /api/admin/users（仅 admin 角色可访问），返回本地用户摘要列表。
func (a *apiHandler) handleAdminListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := a.store.ListUsers(r.Context())
	if err != nil {
		a.logger.Error("failed to list users", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "查询用户列表失败")
		return
	}

	items := make([]AuthUser, 0, len(users))
	for i := range users {
		items = append(items, toAuthUser(&users[i]))
	}
	writeJSON(w, http.StatusOK, AdminUsersResponse{Users: items})
}

func (a *apiHandler) recordAuthAudit(
	ctx context.Context,
	actor, role, action, resource string,
	statusCode int,
	duration time.Duration,
	errorCode string,
) {
	a.recordAudit(ctx, actor, role, action, resource, "", statusCode, duration, errorCode)
}

// recordAudit 向 SQLite audit_logs 写入带脱敏摘要的认证/管理审计日志（严禁写入明文密码、令牌或令牌哈希）。
func (a *apiHandler) recordAudit(
	ctx context.Context,
	actor, role, action, resource, summary string,
	statusCode int,
	duration time.Duration,
	errorCode string,
) {
	if a.store == nil {
		return
	}
	if strings.TrimSpace(actor) == "" {
		actor = "anonymous"
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()

	if err := a.store.RecordAuditLog(auditCtx, store.AuditLogEntry{
		Actor:         actor,
		ActorRole:     role,
		Action:        action,
		Resource:      SanitizeAuditResource(resource),
		FilterSummary: SanitizeAuditSummary(summary),
		StatusCode:    statusCode,
		DurationMS:    duration.Milliseconds(),
		ErrorCode:     errorCode,
	}); err != nil {
		a.logger.Warn("failed to record auth audit log", "error", err, "action", action)
	}
}

func truncateUserAgent(ua string) string {
	ua = strings.TrimSpace(ua)
	if len(ua) > 256 {
		return ua[:256]
	}
	return ua
}
