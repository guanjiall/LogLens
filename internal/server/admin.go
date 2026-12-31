package server

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/guanjiall/LogLens/internal/store"
)

var usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9._-]{3,64}$`)

// CreateUserRequest 定义 POST /api/admin/users 创建用户请求体。
type CreateUserRequest struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Password    string `json:"password"`
	Role        string `json:"role"`
	Enabled     *bool  `json:"enabled,omitempty"`
}

// CreateUserResponse 定义 POST /api/admin/users 的响应结构。
type CreateUserResponse struct {
	User AuthUser `json:"user"`
}

// UpdateUserStatusRequest 定义 PATCH /api/admin/users/{id}/status 的请求体。
type UpdateUserStatusRequest struct {
	Enabled *bool `json:"enabled"`
}

// UpdateUserStatusResponse 定义 PATCH /api/admin/users/{id}/status 的响应结构。
type UpdateUserStatusResponse struct {
	User            AuthUser `json:"user"`
	RevokedSessions int64    `json:"revoked_sessions"`
}

// ResetPasswordRequest 定义 POST /api/admin/users/{id}/reset-password 的请求体。
type ResetPasswordRequest struct {
	NewPassword string `json:"new_password"`
}

// ResetPasswordResponse 定义 POST /api/admin/users/{id}/reset-password 的响应结构。
type ResetPasswordResponse struct {
	Status          string   `json:"status"`
	User            AuthUser `json:"user"`
	RevokedSessions int64    `json:"revoked_sessions"`
}

// ChangePasswordRequest 定义 POST /api/auth/change-password 的请求体。
type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

// AdminSessionItem 表示对外返回的安全活跃会话视图（绝不包含 token_hash 或明文令牌）。
type AdminSessionItem struct {
	ID            int64     `json:"id"`
	SessionPrefix string    `json:"session_prefix"`
	UserID        int64     `json:"user_id"`
	Username      string    `json:"username"`
	DisplayName   string    `json:"display_name"`
	Role          string    `json:"role"`
	IP            string    `json:"ip,omitempty"`
	UserAgent     string    `json:"user_agent,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	ExpiresAt     time.Time `json:"expires_at"`
	IsCurrent     bool      `json:"is_current"`
}

// AdminSessionsResponse 定义 GET /api/admin/sessions 的响应结构。
type AdminSessionsResponse struct {
	Sessions []AdminSessionItem `json:"sessions"`
}

// validateUsername 校验用户名格式（3-64 位字母、数字、点、下划线或连字符）。
func validateUsername(username string) error {
	username = strings.TrimSpace(username)
	if !usernamePattern.MatchString(username) {
		return fmt.Errorf("用户名须为 3-64 位，仅支持字母、数字及 . _ -")
	}
	return nil
}

// validateRole 校验角色值是否属于受支持的 admin / viewer 枚举。
func validateRole(role string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(role))
	if normalized != store.RoleAdmin && normalized != store.RoleViewer {
		return "", fmt.Errorf("角色仅支持 admin 或 viewer")
	}
	return normalized, nil
}

// validatePasswordStrength 校验密码强度（8-72 字节，且同时包含字母与数字）。
func validatePasswordStrength(password string) error {
	if len(password) < 8 {
		return fmt.Errorf("密码长度至少为 8 位，且需同时包含字母和数字")
	}
	// bcrypt 最大仅处理 72 字节，超长密码应显式拒绝以避免静默截断。
	if len([]byte(password)) > 72 {
		return fmt.Errorf("密码长度不能超过 72 字节")
	}
	hasLetter := false
	hasDigit := false
	for _, r := range password {
		if unicode.IsLetter(r) {
			hasLetter = true
		}
		if unicode.IsDigit(r) {
			hasDigit = true
		}
	}
	if !hasLetter || !hasDigit {
		return fmt.Errorf("密码强度不足：需至少 8 位且同时包含字母和数字")
	}
	return nil
}

// deriveSafeSessionPrefix 生成仅供界面展示的非可逆会话标识，避免暴露任何 token_hash 原文或前缀。
func deriveSafeSessionPrefix(sessionID int64, tokenHash string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("loglens-session-display:%d:%s", sessionID, tokenHash)))
	return fmt.Sprintf("sid-%d-%s", sessionID, hex.EncodeToString(sum[:])[:8])
}

func parsePositivePathID(r *http.Request, param string) (int64, error) {
	raw := strings.TrimSpace(r.PathValue(param))
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("无效的目标 ID")
	}
	return id, nil
}

// handleAdminCreateUser 处理 POST /api/admin/users（仅 admin）：创建本地用户。
func (a *apiHandler) handleAdminCreateUser(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	actor, ok := authenticatedUserFromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}

	var req CreateUserRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "admin.user.create", "/api/admin/users", "", http.StatusBadRequest, time.Since(startedAt), "invalid_request")
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	username := strings.TrimSpace(req.Username)
	if err := validateUsername(username); err != nil {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "admin.user.create", "/api/admin/users", "target_user="+username, http.StatusBadRequest, time.Since(startedAt), "invalid_username")
		writeAPIError(w, http.StatusBadRequest, "invalid_username", err.Error())
		return
	}

	role, err := validateRole(req.Role)
	if err != nil {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "admin.user.create", "/api/admin/users", "target_user="+username, http.StatusBadRequest, time.Since(startedAt), "invalid_role")
		writeAPIError(w, http.StatusBadRequest, "invalid_role", err.Error())
		return
	}

	if err := validatePasswordStrength(req.Password); err != nil {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "admin.user.create", "/api/admin/users", "target_user="+username, http.StatusBadRequest, time.Since(startedAt), "weak_password")
		writeAPIError(w, http.StatusBadRequest, "weak_password", err.Error())
		return
	}

	displayName := strings.TrimSpace(req.DisplayName)
	if len(displayName) > 64 {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "admin.user.create", "/api/admin/users", "target_user="+username, http.StatusBadRequest, time.Since(startedAt), "invalid_request")
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "显示名称不能超过 64 个字符")
		return
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	passwordHash, err := HashPassword(req.Password)
	if err != nil {
		a.logger.Error("failed to hash password for new user", "error", err, "username", username)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "创建用户失败")
		return
	}

	created, err := a.store.CreateUser(r.Context(), username, displayName, passwordHash, role, enabled)
	if err != nil {
		if errors.Is(err, store.ErrDuplicateUsername) {
			a.recordAudit(r.Context(), actor.Username, actor.Role, "admin.user.create", "/api/admin/users", "target_user="+username, http.StatusConflict, time.Since(startedAt), "username_exists")
			writeAPIError(w, http.StatusConflict, "username_exists", "用户名已存在")
			return
		}
		a.logger.Error("failed to create user", "error", err, "username", username)
		a.recordAudit(r.Context(), actor.Username, actor.Role, "admin.user.create", "/api/admin/users", "target_user="+username, http.StatusInternalServerError, time.Since(startedAt), "internal_error")
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "创建用户失败")
		return
	}

	summary := fmt.Sprintf("target_user=%s target_id=%d role=%s enabled=%t", created.Username, created.ID, created.Role, created.Enabled)
	a.recordAudit(r.Context(), actor.Username, actor.Role, "admin.user.create", "/api/admin/users", summary, http.StatusCreated, time.Since(startedAt), "")
	writeJSON(w, http.StatusCreated, CreateUserResponse{User: toAuthUser(created)})
}

// handleAdminUpdateUserStatus 处理 PATCH /api/admin/users/{id}/status（仅 admin）：启用或禁用用户。
func (a *apiHandler) handleAdminUpdateUserStatus(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	actor, ok := authenticatedUserFromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}

	targetID, err := parsePositivePathID(r, "id")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	var req UpdateUserStatusRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if req.Enabled == nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "缺少 enabled 参数")
		return
	}

	enabled := *req.Enabled
	action := "admin.user.enable"
	if !enabled {
		action = "admin.user.disable"
	}
	resource := fmt.Sprintf("/api/admin/users/%d/status", targetID)

	// 禁止管理员禁用自身账号，防止系统失去可用管理员。
	if targetID == actor.ID && !enabled {
		a.recordAudit(r.Context(), actor.Username, actor.Role, action, resource, fmt.Sprintf("target_id=%d", targetID), http.StatusBadRequest, time.Since(startedAt), "self_disable_forbidden")
		writeAPIError(w, http.StatusBadRequest, "self_disable_forbidden", "不能禁用当前登录的管理员账号")
		return
	}

	updated, revokedSessions, err := a.store.SetUserEnabledByID(r.Context(), targetID, enabled)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			a.recordAudit(r.Context(), actor.Username, actor.Role, action, resource, fmt.Sprintf("target_id=%d", targetID), http.StatusNotFound, time.Since(startedAt), "user_not_found")
			writeAPIError(w, http.StatusNotFound, "user_not_found", "目标用户不存在")
			return
		}
		a.logger.Error("failed to update user enabled status", "error", err, "target_user_id", targetID)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "更新用户状态失败")
		return
	}

	summary := fmt.Sprintf("target_user=%s target_id=%d enabled=%t revoked_sessions=%d", updated.Username, updated.ID, updated.Enabled, revokedSessions)
	a.recordAudit(r.Context(), actor.Username, actor.Role, action, resource, summary, http.StatusOK, time.Since(startedAt), "")
	writeJSON(w, http.StatusOK, UpdateUserStatusResponse{
		User:            toAuthUser(updated),
		RevokedSessions: revokedSessions,
	})
}

// handleAdminResetPassword 处理 POST /api/admin/users/{id}/reset-password（仅 admin）：重置他人密码并立即踢下线。
func (a *apiHandler) handleAdminResetPassword(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	actor, ok := authenticatedUserFromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}

	targetID, err := parsePositivePathID(r, "id")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	resource := fmt.Sprintf("/api/admin/users/%d/reset-password", targetID)

	if targetID == actor.ID {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "admin.user.reset_password", resource, fmt.Sprintf("target_id=%d", targetID), http.StatusBadRequest, time.Since(startedAt), "self_reset_forbidden")
		writeAPIError(w, http.StatusBadRequest, "self_reset_forbidden", "修改本人密码请使用个人修改密码功能")
		return
	}

	var req ResetPasswordRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := validatePasswordStrength(req.NewPassword); err != nil {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "admin.user.reset_password", resource, fmt.Sprintf("target_id=%d", targetID), http.StatusBadRequest, time.Since(startedAt), "weak_password")
		writeAPIError(w, http.StatusBadRequest, "weak_password", err.Error())
		return
	}

	targetUser, err := a.store.GetUserByID(r.Context(), targetID)
	if err != nil {
		a.logger.Error("failed to query target user for password reset", "error", err, "target_user_id", targetID)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "重置密码失败")
		return
	}
	if targetUser == nil {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "admin.user.reset_password", resource, fmt.Sprintf("target_id=%d", targetID), http.StatusNotFound, time.Since(startedAt), "user_not_found")
		writeAPIError(w, http.StatusNotFound, "user_not_found", "目标用户不存在")
		return
	}

	passwordHash, err := HashPassword(req.NewPassword)
	if err != nil {
		a.logger.Error("failed to hash reset password", "error", err, "target_user_id", targetID)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "重置密码失败")
		return
	}

	revokedSessions, err := a.store.UpdateUserPasswordByID(r.Context(), targetID, passwordHash, true, "")
	if err != nil {
		a.logger.Error("failed to persist reset password", "error", err, "target_user_id", targetID)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "重置密码失败")
		return
	}

	updatedUser, err := a.store.GetUserByID(r.Context(), targetID)
	if err != nil || updatedUser == nil {
		updatedUser = targetUser
	}

	summary := fmt.Sprintf("target_user=%s target_id=%d revoked_sessions=%d", updatedUser.Username, updatedUser.ID, revokedSessions)
	a.recordAudit(r.Context(), actor.Username, actor.Role, "admin.user.reset_password", resource, summary, http.StatusOK, time.Since(startedAt), "")
	writeJSON(w, http.StatusOK, ResetPasswordResponse{
		Status:          "ok",
		User:            toAuthUser(updatedUser),
		RevokedSessions: revokedSessions,
	})
}

// handleChangePassword 处理 POST /api/auth/change-password（任意已认证用户）：校验当前密码并修改自身密码。
func (a *apiHandler) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	actor, ok := authenticatedUserFromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}

	var req ChangePasswordRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if req.CurrentPassword == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "请输入当前密码")
		return
	}
	if err := validatePasswordStrength(req.NewPassword); err != nil {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "auth.change_password", "/api/auth/change-password", "", http.StatusBadRequest, time.Since(startedAt), "weak_password")
		writeAPIError(w, http.StatusBadRequest, "weak_password", err.Error())
		return
	}
	if req.CurrentPassword == req.NewPassword {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "auth.change_password", "/api/auth/change-password", "", http.StatusBadRequest, time.Since(startedAt), "same_password")
		writeAPIError(w, http.StatusBadRequest, "same_password", "新密码不能与当前密码相同")
		return
	}

	// 从数据库重新加载最新密码哈希并校验当前密码。
	latestUser, err := a.store.GetUserByID(r.Context(), actor.ID)
	if err != nil || latestUser == nil {
		a.logger.Error("failed to load user for password change", "error", err, "user_id", actor.ID)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "修改密码失败")
		return
	}
	if !VerifyPassword(latestUser.PasswordHash, req.CurrentPassword) {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "auth.change_password", "/api/auth/change-password", "", http.StatusBadRequest, time.Since(startedAt), "invalid_current_password")
		writeAPIError(w, http.StatusBadRequest, "invalid_current_password", "当前密码不正确")
		return
	}

	newHash, err := HashPassword(req.NewPassword)
	if err != nil {
		a.logger.Error("failed to hash new password", "error", err, "user_id", actor.ID)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "修改密码失败")
		return
	}

	keepTokenHash := ""
	if currentSess, hasSess := authenticatedSessionFromContext(r.Context()); hasSess {
		keepTokenHash = currentSess.TokenHash
	}
	revokedOthers, err := a.store.UpdateUserPasswordByID(r.Context(), actor.ID, newHash, false, keepTokenHash)
	if err != nil {
		a.logger.Error("failed to update user password", "error", err, "user_id", actor.ID)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "修改密码失败")
		return
	}

	summary := fmt.Sprintf("user_id=%d revoked_other_sessions=%d", actor.ID, revokedOthers)
	a.recordAudit(r.Context(), actor.Username, actor.Role, "auth.change_password", "/api/auth/change-password", summary, http.StatusOK, time.Since(startedAt), "")
	writeJSON(w, http.StatusOK, map[string]any{
		"status":                 "ok",
		"revoked_other_sessions": revokedOthers,
	})
}

// handleAdminListSessions 处理 GET /api/admin/sessions（仅 admin）：列出当前所有活跃会话。
func (a *apiHandler) handleAdminListSessions(w http.ResponseWriter, r *http.Request) {
	currentSess, _ := authenticatedSessionFromContext(r.Context())

	sessions, err := a.store.ListActiveSessions(r.Context(), a.now())
	if err != nil {
		a.logger.Error("failed to list active sessions", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "查询在线会话失败")
		return
	}

	items := make([]AdminSessionItem, 0, len(sessions))
	for _, s := range sessions {
		items = append(items, AdminSessionItem{
			ID:            s.ID,
			SessionPrefix: deriveSafeSessionPrefix(s.ID, s.TokenHash),
			UserID:        s.UserID,
			Username:      s.Username,
			DisplayName:   s.DisplayName,
			Role:          s.Role,
			IP:            s.IP,
			UserAgent:     s.UserAgent,
			CreatedAt:     s.CreatedAt,
			ExpiresAt:     s.ExpiresAt,
			IsCurrent:     currentSess != nil && s.ID == currentSess.ID,
		})
	}
	writeJSON(w, http.StatusOK, AdminSessionsResponse{Sessions: items})
}

// handleAdminRevokeSession 处理 DELETE /api/admin/sessions/{id}（仅 admin）：强制指定会话下线。
func (a *apiHandler) handleAdminRevokeSession(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	actor, ok := authenticatedUserFromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}
	currentSess, _ := authenticatedSessionFromContext(r.Context())

	sessionID, err := parsePositivePathID(r, "id")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	resource := fmt.Sprintf("/api/admin/sessions/%d", sessionID)

	targetSess, err := a.store.GetSessionByID(r.Context(), sessionID)
	if err != nil {
		a.logger.Error("failed to query session before revoke", "error", err, "session_id", sessionID)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "踢下线失败")
		return
	}
	if targetSess == nil {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "admin.session.revoke", resource, fmt.Sprintf("session_id=%d", sessionID), http.StatusNotFound, time.Since(startedAt), "session_not_found")
		writeAPIError(w, http.StatusNotFound, "session_not_found", "目标会话不存在或已失效")
		return
	}

	deleted, err := a.store.DeleteSessionByID(r.Context(), sessionID)
	if err != nil {
		a.logger.Error("failed to delete session", "error", err, "session_id", sessionID)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "踢下线失败")
		return
	}
	if !deleted {
		writeAPIError(w, http.StatusNotFound, "session_not_found", "目标会话不存在或已失效")
		return
	}

	revokedCurrent := currentSess != nil && currentSess.ID == sessionID
	if revokedCurrent {
		clearAuthCookies(w, r, a.cookieSecure, a.trustProxyHeaders)
	}

	summary := fmt.Sprintf("target_user=%s target_user_id=%d session_id=%d is_current=%t", targetSess.Username, targetSess.UserID, sessionID, revokedCurrent)
	a.recordAudit(r.Context(), actor.Username, actor.Role, "admin.session.revoke", resource, summary, http.StatusOK, time.Since(startedAt), "")
	writeJSON(w, http.StatusOK, map[string]any{
		"status":             "ok",
		"revoked_session_id": sessionID,
		"revoked_current":    revokedCurrent,
	})
}

// handleAdminRevokeUserSessions 处理 DELETE /api/admin/users/{id}/sessions（仅 admin）：强制指定用户全部会话下线。
func (a *apiHandler) handleAdminRevokeUserSessions(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	actor, ok := authenticatedUserFromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}

	targetID, err := parsePositivePathID(r, "id")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	resource := fmt.Sprintf("/api/admin/users/%d/sessions", targetID)

	targetUser, err := a.store.GetUserByID(r.Context(), targetID)
	if err != nil {
		a.logger.Error("failed to query user before revoking sessions", "error", err, "target_user_id", targetID)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "清理用户会话失败")
		return
	}
	if targetUser == nil {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "admin.user.revoke_sessions", resource, fmt.Sprintf("target_id=%d", targetID), http.StatusNotFound, time.Since(startedAt), "user_not_found")
		writeAPIError(w, http.StatusNotFound, "user_not_found", "目标用户不存在")
		return
	}

	revokedCount, err := a.store.DeleteSessionsByUserID(r.Context(), targetID)
	if err != nil {
		a.logger.Error("failed to delete user sessions", "error", err, "target_user_id", targetID)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "清理用户会话失败")
		return
	}

	revokedCurrent := targetID == actor.ID
	if revokedCurrent {
		clearAuthCookies(w, r, a.cookieSecure, a.trustProxyHeaders)
	}

	summary := fmt.Sprintf("target_user=%s target_id=%d revoked_sessions=%d", targetUser.Username, targetUser.ID, revokedCount)
	a.recordAudit(r.Context(), actor.Username, actor.Role, "admin.user.revoke_sessions", resource, summary, http.StatusOK, time.Since(startedAt), "")
	writeJSON(w, http.StatusOK, map[string]any{
		"status":           "ok",
		"revoked_sessions": revokedCount,
		"revoked_current":  revokedCurrent,
	})
}
