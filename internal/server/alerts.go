package server

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/guanjiall/LogLens/internal/alert"
	"github.com/guanjiall/LogLens/internal/logsql"
	"github.com/guanjiall/LogLens/internal/store"
)

const (
	maxAlertRuleNameRunes    = 100
	maxAlertRuleFieldRunes   = 128
	maxAlertRuleKeywordRunes = 256
	maxAlertWindowMinutes    = 7 * 24 * 60 // 最长支持 7 天时间窗口
	maxAlertCooldownMinutes  = 7 * 24 * 60 // 最长支持 7 天静默期
)

// AlertRuleItem 表示对外返回的告警规则视图；对 viewer 角色会自动脱敏 webhook_url。
type AlertRuleItem struct {
	ID              int64      `json:"id"`
	Name            string     `json:"name"`
	RuleType        string     `json:"rule_type"`
	Service         string     `json:"service"`
	Env             string     `json:"env"`
	Keyword         string     `json:"keyword"`
	WindowMinutes   int        `json:"window_minutes"`
	Threshold       float64    `json:"threshold"`
	CooldownMinutes int        `json:"cooldown_minutes"`
	WebhookURL      string     `json:"webhook_url"`
	Enabled         bool       `json:"enabled"`
	LastEvaluatedAt *time.Time `json:"last_evaluated_at,omitempty"`
	LastTriggeredAt *time.Time `json:"last_triggered_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// AlertRulesListResponse 定义 GET /api/alerts/rules 的响应结构。
type AlertRulesListResponse struct {
	Items []AlertRuleItem `json:"items"`
}

// AlertRuleMutationRequest 定义创建或更新告警规则的请求体结构。
type AlertRuleMutationRequest struct {
	Name            string  `json:"name"`
	RuleType        string  `json:"rule_type"`
	Service         string  `json:"service"`
	Env             string  `json:"env"`
	Keyword         string  `json:"keyword"`
	WindowMinutes   int     `json:"window_minutes"`
	Threshold       float64 `json:"threshold"`
	CooldownMinutes int     `json:"cooldown_minutes"`
	WebhookURL      string  `json:"webhook_url"`
	Enabled         *bool   `json:"enabled"`
}

// AlertRuleMutationResponse 定义创建、更新、切换启用状态接口的响应结构。
type AlertRuleMutationResponse struct {
	Item AlertRuleItem `json:"item"`
}

// ToggleAlertRuleRequest 定义 POST /api/alerts/rules/{id}/toggle 的可选请求体结构。
type ToggleAlertRuleRequest struct {
	Enabled *bool `json:"enabled"`
}

// DeleteAlertRuleResponse 定义 DELETE /api/alerts/rules/{id} 的响应结构。
type DeleteAlertRuleResponse struct {
	Status    string `json:"status"`
	DeletedID int64  `json:"deleted_id"`
}

// TestAlertRuleResponse 定义 POST /api/alerts/rules/{id}/test 的响应结构。
type TestAlertRuleResponse struct {
	Delivered  bool              `json:"delivered"`
	StatusCode int               `json:"status_code"`
	Error      string            `json:"error,omitempty"`
	Event      *store.AlertEvent `json:"event"`
}

// AlertHistoryResponse 定义 GET /api/alerts/history 的分页响应结构。
type AlertHistoryResponse struct {
	Items      []store.AlertEvent `json:"items"`
	Total      int                `json:"total"`
	Limit      int                `json:"limit"`
	Offset     int                `json:"offset"`
	Page       int                `json:"page"`
	PageSize   int                `json:"page_size"`
	TotalPages int                `json:"total_pages"`
	HasMore    bool               `json:"has_more"`
}

// handleListAlertRules 处理 GET /api/alerts/rules（viewer 与 admin 可读；viewer 自动脱敏 webhook_url）。
func (a *apiHandler) handleListAlertRules(w http.ResponseWriter, r *http.Request) {
	actor, ok := authenticatedUserFromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}
	if a.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "store_unavailable", "告警规则存储未初始化")
		return
	}

	records, err := a.store.ListAlertRules(r.Context())
	if err != nil {
		a.logger.Error("failed to list alert rules", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "获取告警规则列表失败")
		return
	}

	maskWebhook := actor.Role != store.RoleAdmin
	items := make([]AlertRuleItem, 0, len(records))
	for i := range records {
		items = append(items, toAlertRuleItem(&records[i], maskWebhook))
	}
	writeJSON(w, http.StatusOK, AlertRulesListResponse{Items: items})
}

// handleCreateAlertRule 处理 POST /api/alerts/rules（仅 admin + CSRF）。
func (a *apiHandler) handleCreateAlertRule(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	actor, ok := authenticatedUserFromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}
	if a.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "store_unavailable", "告警规则存储未初始化")
		return
	}

	var req AlertRuleMutationRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "alert_rule.create", "/api/alerts/rules", "", http.StatusBadRequest, time.Since(startedAt), "invalid_request")
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	rule, err := normalizeAndValidateAlertRule(req, true)
	if err != nil {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "alert_rule.create", "/api/alerts/rules", "", http.StatusBadRequest, time.Since(startedAt), "invalid_alert_rule")
		writeAPIError(w, http.StatusBadRequest, "invalid_alert_rule", err.Error())
		return
	}

	created, err := a.store.CreateAlertRule(r.Context(), rule)
	if err != nil {
		a.logger.Error("failed to create alert rule", "error", err)
		a.recordAudit(r.Context(), actor.Username, actor.Role, "alert_rule.create", "/api/alerts/rules", summarizeAlertRuleForAudit(&rule), http.StatusInternalServerError, time.Since(startedAt), "internal_error")
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "创建告警规则失败")
		return
	}

	a.recordAudit(r.Context(), actor.Username, actor.Role, "alert_rule.create", "/api/alerts/rules", summarizeAlertRuleForAudit(created), http.StatusCreated, time.Since(startedAt), "")
	writeJSON(w, http.StatusCreated, AlertRuleMutationResponse{
		Item: toAlertRuleItem(created, false),
	})
}

// handleUpdateAlertRule 处理 PUT / PATCH /api/alerts/rules/{id}（仅 admin + CSRF）。
func (a *apiHandler) handleUpdateAlertRule(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	actor, ok := authenticatedUserFromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}
	if a.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "store_unavailable", "告警规则存储未初始化")
		return
	}

	ruleID, err := parsePositivePathID(r, "id")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	resource := fmt.Sprintf("/api/alerts/rules/%d", ruleID)

	existing, err := a.store.GetAlertRuleByID(r.Context(), ruleID)
	if err != nil {
		a.logger.Error("failed to load alert rule for update", "error", err, "rule_id", ruleID)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "查询告警规则失败")
		return
	}
	if existing == nil {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "alert_rule.update", resource, fmt.Sprintf("rule_id=%d", ruleID), http.StatusNotFound, time.Since(startedAt), "alert_rule_not_found")
		writeAPIError(w, http.StatusNotFound, "alert_rule_not_found", "告警规则不存在")
		return
	}

	var req AlertRuleMutationRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "alert_rule.update", resource, fmt.Sprintf("rule_id=%d", ruleID), http.StatusBadRequest, time.Since(startedAt), "invalid_request")
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	rule, err := normalizeAndValidateAlertRule(req, existing.Enabled)
	if err != nil {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "alert_rule.update", resource, fmt.Sprintf("rule_id=%d", ruleID), http.StatusBadRequest, time.Since(startedAt), "invalid_alert_rule")
		writeAPIError(w, http.StatusBadRequest, "invalid_alert_rule", err.Error())
		return
	}
	rule.ID = ruleID

	updated, err := a.store.UpdateAlertRule(r.Context(), rule)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			a.recordAudit(r.Context(), actor.Username, actor.Role, "alert_rule.update", resource, fmt.Sprintf("rule_id=%d", ruleID), http.StatusNotFound, time.Since(startedAt), "alert_rule_not_found")
			writeAPIError(w, http.StatusNotFound, "alert_rule_not_found", "告警规则不存在")
			return
		}
		a.logger.Error("failed to update alert rule", "error", err, "rule_id", ruleID)
		a.recordAudit(r.Context(), actor.Username, actor.Role, "alert_rule.update", resource, summarizeAlertRuleForAudit(&rule), http.StatusInternalServerError, time.Since(startedAt), "internal_error")
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "更新告警规则失败")
		return
	}

	a.recordAudit(r.Context(), actor.Username, actor.Role, "alert_rule.update", resource, summarizeAlertRuleForAudit(updated), http.StatusOK, time.Since(startedAt), "")
	writeJSON(w, http.StatusOK, AlertRuleMutationResponse{
		Item: toAlertRuleItem(updated, false),
	})
}

// handleToggleAlertRule 处理 POST /api/alerts/rules/{id}/toggle（仅 admin + CSRF）。
func (a *apiHandler) handleToggleAlertRule(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	actor, ok := authenticatedUserFromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}
	if a.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "store_unavailable", "告警规则存储未初始化")
		return
	}

	ruleID, err := parsePositivePathID(r, "id")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	resource := fmt.Sprintf("/api/alerts/rules/%d/toggle", ruleID)

	existing, err := a.store.GetAlertRuleByID(r.Context(), ruleID)
	if err != nil {
		a.logger.Error("failed to load alert rule for toggle", "error", err, "rule_id", ruleID)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "查询告警规则失败")
		return
	}
	if existing == nil {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "alert_rule.update", resource, fmt.Sprintf("rule_id=%d", ruleID), http.StatusNotFound, time.Since(startedAt), "alert_rule_not_found")
		writeAPIError(w, http.StatusNotFound, "alert_rule_not_found", "告警规则不存在")
		return
	}

	targetEnabled := !existing.Enabled
	if r.Body != nil && r.ContentLength != 0 {
		var req ToggleAlertRuleRequest
		if err := decodeJSONBody(w, r, &req); err != nil && !errors.Is(err, io.EOF) {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if req.Enabled != nil {
			targetEnabled = *req.Enabled
		}
	}

	updated, err := a.store.SetAlertRuleEnabled(r.Context(), ruleID, targetEnabled)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeAPIError(w, http.StatusNotFound, "alert_rule_not_found", "告警规则不存在")
			return
		}
		a.logger.Error("failed to toggle alert rule", "error", err, "rule_id", ruleID)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "切换告警规则状态失败")
		return
	}

	a.recordAudit(r.Context(), actor.Username, actor.Role, "alert_rule.update", resource, summarizeAlertRuleForAudit(updated), http.StatusOK, time.Since(startedAt), "")
	writeJSON(w, http.StatusOK, AlertRuleMutationResponse{
		Item: toAlertRuleItem(updated, false),
	})
}

// handleDeleteAlertRule 处理 DELETE /api/alerts/rules/{id}（仅 admin + CSRF）。
func (a *apiHandler) handleDeleteAlertRule(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	actor, ok := authenticatedUserFromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}
	if a.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "store_unavailable", "告警规则存储未初始化")
		return
	}

	ruleID, err := parsePositivePathID(r, "id")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	resource := fmt.Sprintf("/api/alerts/rules/%d", ruleID)

	deleted, err := a.store.DeleteAlertRule(r.Context(), ruleID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			a.recordAudit(r.Context(), actor.Username, actor.Role, "alert_rule.delete", resource, fmt.Sprintf("rule_id=%d", ruleID), http.StatusNotFound, time.Since(startedAt), "alert_rule_not_found")
			writeAPIError(w, http.StatusNotFound, "alert_rule_not_found", "告警规则不存在")
			return
		}
		a.logger.Error("failed to delete alert rule", "error", err, "rule_id", ruleID)
		a.recordAudit(r.Context(), actor.Username, actor.Role, "alert_rule.delete", resource, fmt.Sprintf("rule_id=%d", ruleID), http.StatusInternalServerError, time.Since(startedAt), "internal_error")
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "删除告警规则失败")
		return
	}

	a.recordAudit(r.Context(), actor.Username, actor.Role, "alert_rule.delete", resource, summarizeAlertRuleForAudit(deleted), http.StatusOK, time.Since(startedAt), "")
	writeJSON(w, http.StatusOK, DeleteAlertRuleResponse{
		Status:    "ok",
		DeletedID: deleted.ID,
	})
}

// handleTestAlertRule 处理 POST /api/alerts/rules/{id}/test（仅 admin + CSRF）：
// 向目标规则 Webhook 发送测试 JSON 载荷，记录 alert_events 与 audit_logs，并返回推送结果。
func (a *apiHandler) handleTestAlertRule(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	actor, ok := authenticatedUserFromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}
	if a.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "store_unavailable", "告警规则存储未初始化")
		return
	}

	ruleID, err := parsePositivePathID(r, "id")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	resource := fmt.Sprintf("/api/alerts/rules/%d/test", ruleID)

	rule, err := a.store.GetAlertRuleByID(r.Context(), ruleID)
	if err != nil {
		a.logger.Error("failed to load alert rule for test", "error", err, "rule_id", ruleID)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "查询告警规则失败")
		return
	}
	if rule == nil {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "alert_rule.test", resource, fmt.Sprintf("rule_id=%d", ruleID), http.StatusNotFound, time.Since(startedAt), "alert_rule_not_found")
		writeAPIError(w, http.StatusNotFound, "alert_rule_not_found", "告警规则不存在")
		return
	}

	evaluator := a.alertEvaluator
	if evaluator == nil {
		evaluator = alert.NewEvaluator(alert.Options{
			Store:  a.store,
			VL:     a.vl,
			Logger: a.logger,
			Now:    a.now,
		})
	}

	ev, res, err := evaluator.SendTestAlert(r.Context(), rule)
	if err != nil {
		a.logger.Error("failed to record test alert event", "error", err, "rule_id", ruleID)
		a.recordAudit(r.Context(), actor.Username, actor.Role, "alert_rule.test", resource, summarizeAlertRuleForAudit(rule), http.StatusInternalServerError, time.Since(startedAt), "internal_error")
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "记录测试告警事件失败")
		return
	}

	errCode := ""
	if !res.Delivered {
		errCode = "webhook_delivery_failed"
	}
	summary := fmt.Sprintf("%s delivered=%t webhook_status=%d", summarizeAlertRuleForAudit(rule), res.Delivered, res.StatusCode)
	a.recordAudit(r.Context(), actor.Username, actor.Role, "alert_rule.test", resource, summary, http.StatusOK, time.Since(startedAt), errCode)

	writeJSON(w, http.StatusOK, TestAlertRuleResponse{
		Delivered:  res.Delivered,
		StatusCode: res.StatusCode,
		Error:      res.Error,
		Event:      ev,
	})
}

// handleListAlertHistory 处理 GET /api/alerts/history（viewer 与 admin 可读），
// 支持 limit/offset 或 page/page_size 分页与可选 rule_id 筛选，按 triggered_at DESC, id DESC 排序。
func (a *apiHandler) handleListAlertHistory(w http.ResponseWriter, r *http.Request) {
	if _, ok := authenticatedUserFromContext(r.Context()); !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}
	if a.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "store_unavailable", "告警历史存储未初始化")
		return
	}

	q := r.URL.Query()
	limit, offset, page, err := parseAuditPagination(q)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_pagination", err.Error())
		return
	}

	var ruleIDPtr *int64
	if rawRuleID := strings.TrimSpace(q.Get("rule_id")); rawRuleID != "" {
		parsedID, parseErr := strconv.ParseInt(rawRuleID, 10, 64)
		if parseErr != nil || parsedID <= 0 {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "rule_id 必须为正整数")
			return
		}
		ruleIDPtr = &parsedID
	}

	res, err := a.store.QueryAlertEvents(r.Context(), store.AlertEventQuery{
		RuleID: ruleIDPtr,
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		a.logger.Error("failed to query alert history", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "查询告警历史失败")
		return
	}

	totalPages := 0
	if res.Total > 0 {
		totalPages = (res.Total + limit - 1) / limit
	}
	hasMore := offset+len(res.Items) < res.Total

	writeJSON(w, http.StatusOK, AlertHistoryResponse{
		Items:      res.Items,
		Total:      res.Total,
		Limit:      limit,
		Offset:     offset,
		Page:       page,
		PageSize:   limit,
		TotalPages: totalPages,
		HasMore:    hasMore,
	})
}

func normalizeAndValidateAlertRule(req AlertRuleMutationRequest, defaultEnabled bool) (store.AlertRule, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return store.AlertRule{}, fmt.Errorf("规则名称不能为空")
	}
	if utf8.RuneCountInString(name) > maxAlertRuleNameRunes {
		return store.AlertRule{}, fmt.Errorf("规则名称不能超过 %d 个字符", maxAlertRuleNameRunes)
	}
	if containsControlChar(name) {
		return store.AlertRule{}, fmt.Errorf("规则名称不能包含控制字符或换行符")
	}

	ruleType := strings.ToLower(strings.TrimSpace(req.RuleType))
	switch ruleType {
	case store.AlertRuleTypeErrorCount, store.AlertRuleTypeErrorRate, store.AlertRuleTypeKeyword:
	default:
		return store.AlertRule{}, fmt.Errorf("不支持的规则类型 %q（仅支持 error_count、error_rate、keyword）", req.RuleType)
	}

	service := strings.TrimSpace(req.Service)
	if utf8.RuneCountInString(service) > maxAlertRuleFieldRunes {
		return store.AlertRule{}, fmt.Errorf("服务名不能超过 %d 个字符", maxAlertRuleFieldRunes)
	}
	if containsControlChar(service) {
		return store.AlertRule{}, fmt.Errorf("服务名不能包含控制字符")
	}

	env := strings.TrimSpace(req.Env)
	if utf8.RuneCountInString(env) > maxAlertRuleFieldRunes {
		return store.AlertRule{}, fmt.Errorf("环境名不能超过 %d 个字符", maxAlertRuleFieldRunes)
	}
	if containsControlChar(env) {
		return store.AlertRule{}, fmt.Errorf("环境名不能包含控制字符")
	}

	keyword := strings.TrimSpace(req.Keyword)
	if ruleType == store.AlertRuleTypeKeyword {
		if keyword == "" {
			return store.AlertRule{}, fmt.Errorf("关键词告警规则必须填写关键词")
		}
		if utf8.RuneCountInString(keyword) > maxAlertRuleKeywordRunes {
			return store.AlertRule{}, fmt.Errorf("关键词不能超过 %d 个字符", maxAlertRuleKeywordRunes)
		}
		if containsControlChar(keyword) {
			return store.AlertRule{}, fmt.Errorf("关键词不能包含控制字符")
		}
	} else {
		keyword = ""
	}

	if req.WindowMinutes <= 0 || req.WindowMinutes > maxAlertWindowMinutes {
		return store.AlertRule{}, fmt.Errorf("时间窗口必须为 1 ~ %d 分钟之间的正整数", maxAlertWindowMinutes)
	}

	if math.IsNaN(req.Threshold) || math.IsInf(req.Threshold, 0) || req.Threshold < 0 {
		return store.AlertRule{}, fmt.Errorf("阈值必须为大于等于 0 的有效数字")
	}
	if ruleType == store.AlertRuleTypeErrorRate && req.Threshold > 100 {
		return store.AlertRule{}, fmt.Errorf("ERROR 率告警阈值必须在 0 ~ 100 之间")
	}

	if req.CooldownMinutes < 0 || req.CooldownMinutes > maxAlertCooldownMinutes {
		return store.AlertRule{}, fmt.Errorf("静默期必须为 0 ~ %d 分钟之间的整数", maxAlertCooldownMinutes)
	}

	webhookURL, err := alert.ValidateWebhookURL(req.WebhookURL)
	if err != nil {
		return store.AlertRule{}, err
	}

	enabled := defaultEnabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	return store.AlertRule{
		Name:            name,
		RuleType:        ruleType,
		Service:         service,
		Env:             env,
		Keyword:         keyword,
		WindowMinutes:   req.WindowMinutes,
		Threshold:       req.Threshold,
		CooldownMinutes: req.CooldownMinutes,
		WebhookURL:      webhookURL,
		Enabled:         enabled,
	}, nil
}

func toAlertRuleItem(rec *store.AlertRule, maskWebhook bool) AlertRuleItem {
	webhook := rec.WebhookURL
	if maskWebhook {
		webhook = alert.MaskWebhookURL(webhook)
	}
	return AlertRuleItem{
		ID:              rec.ID,
		Name:            rec.Name,
		RuleType:        rec.RuleType,
		Service:         rec.Service,
		Env:             rec.Env,
		Keyword:         rec.Keyword,
		WindowMinutes:   rec.WindowMinutes,
		Threshold:       rec.Threshold,
		CooldownMinutes: rec.CooldownMinutes,
		WebhookURL:      webhook,
		Enabled:         rec.Enabled,
		LastEvaluatedAt: rec.LastEvaluatedAt,
		LastTriggeredAt: rec.LastTriggeredAt,
		CreatedAt:       rec.CreatedAt,
		UpdatedAt:       rec.UpdatedAt,
	}
}

// summarizeAlertRuleForAudit 构造安全的审计日志摘要；严禁写入包含路径令牌或查询参数的原始 Webhook URL。
func summarizeAlertRuleForAudit(rule *store.AlertRule) string {
	if rule == nil {
		return ""
	}
	parts := make([]string, 0, 7)
	if rule.ID > 0 {
		parts = append(parts, fmt.Sprintf("rule_id=%d", rule.ID))
	}
	if rule.Name != "" {
		parts = append(parts, "name="+logsql.QuoteString(rule.Name))
	}
	if rule.RuleType != "" {
		parts = append(parts, "type="+rule.RuleType)
	}
	if rule.Service != "" {
		parts = append(parts, "service="+rule.Service)
	}
	if rule.Env != "" {
		parts = append(parts, "env="+rule.Env)
	}
	parts = append(parts, fmt.Sprintf("enabled=%t", rule.Enabled))
	if host := alert.WebhookHost(rule.WebhookURL); host != "" {
		parts = append(parts, "webhook_host="+host)
	}
	return strings.Join(parts, " ")
}
