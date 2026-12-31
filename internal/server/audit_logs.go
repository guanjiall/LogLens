package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/guanjiall/LogLens/internal/store"
)

const (
	defaultAuditPageSize = 20
	maxAuditPageSize     = 200
)

// AdminAuditLogItem 表示对外返回的已脱敏审计日志条目（绝不泄露密码、令牌、会话哈希或敏感请求头）。
type AdminAuditLogItem struct {
	ID            int64     `json:"id"`
	Actor         string    `json:"actor"`
	ActorRole     string    `json:"actor_role"`
	Action        string    `json:"action"`
	Resource      string    `json:"resource"`
	FilterSummary string    `json:"filter_summary"`
	Details       string    `json:"details"`
	StatusCode    int       `json:"status_code"`
	ResultCount   int       `json:"result_count"`
	DurationMS    int64     `json:"duration_ms"`
	ErrorCode     string    `json:"error_code,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

// AuditLogFacets 表示审计日志筛选下拉所需的去重候选列表。
type AuditLogFacets struct {
	Actors  []string `json:"actors"`
	Actions []string `json:"actions"`
}

// AdminAuditLogsResponse 定义 GET /api/admin/audit-logs 的分页响应结构。
type AdminAuditLogsResponse struct {
	Items      []AdminAuditLogItem `json:"items"`
	Total      int                 `json:"total"`
	Limit      int                 `json:"limit"`
	Offset     int                 `json:"offset"`
	Page       int                 `json:"page"`
	PageSize   int                 `json:"page_size"`
	TotalPages int                 `json:"total_pages"`
	HasMore    bool                `json:"has_more"`
	Facets     AuditLogFacets      `json:"facets"`
}

var (
	// 匹配 Bearer / Basic 认证凭据
	auditBearerPattern = regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+([A-Za-z0-9._~+/=-]{4,})`)
	// 匹配 bcrypt 密码哈希
	auditBcryptPattern = regexp.MustCompile(`\$2[aby]\$\d{2}\$[./A-Za-z0-9]{20,}`)
	// 匹配三段式 JWT 令牌
	auditJWTPattern = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{6,}\.eyJ[A-Za-z0-9_-]{6,}\.[A-Za-z0-9_-]{6,}\b`)
	// 匹配 64 位 SHA-256 十六进制会话哈希（不误伤 32 位 trace_id 或 16 位 span_id）
	auditSHA256HexPattern = regexp.MustCompile(`\b[a-fA-F0-9]{64}\b`)

	// 敏感键名正则片段（严格避开普通数字型 session_id，仅覆盖密码、令牌、会话哈希与敏感请求头）
	auditSensitiveKeyExpr = `(?:[a-zA-Z0-9._-]*?(?:password|passwd|pwd|password_hash|token_hash|session_hash|session_token|csrf_token|access_token|refresh_token|api[_-]?key|x-api-token|x-csrf-token|authorization|set-cookie|cookie|loglens_session|loglens_csrf|secret|credential|private[_-]?key|token))`

	// 匹配带双引号或单引号值的敏感键值对（例如 password="xxx" 或 "authorization": "Bearer xxx"）
	auditQuotedKVPattern = regexp.MustCompile(`(?i)(["']?` + auditSensitiveKeyExpr + `["']?\s*[=:]\s*)(["'])([^"']*)(["'])`)
	// 匹配未加引号值的敏感键值对（例如 token=abc123 或 password=secret&foo=bar）
	auditUnquotedKVPattern = regexp.MustCompile(`(?i)(\b` + auditSensitiveKeyExpr + `\s*[=:]\s*)([^\s"'&,;\]})]+)`)
	// 匹配手机号与银行卡号键值对
	auditPhoneKVPattern = regexp.MustCompile(`(?i)(\b(?:phone|mobile|phone_number|mobile_phone)\s*[=:]\s*)(["']?)([0-9+\-\s]{7,20})(["']?)`)
	auditCardKVPattern  = regexp.MustCompile(`(?i)(\b(?:card_?no|card_?number|bank_?card|id_?card)\s*[=:]\s*)(["']?)([0-9A-Za-z\-]{8,24})(["']?)`)
)

// SanitizeAuditSummary 对审计日志摘要或详情文本执行防御性脱敏，
// 写时与读时均可调用，确保密码、令牌、会话哈希、Cookie、Authorization 等敏感值绝不泄露。
func SanitizeAuditSummary(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}

	// 若整体为 JSON 对象或数组，优先解析并复用递归脱敏逻辑后再执行文本级兜底脱敏。
	if (strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}")) ||
		(strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]")) {
		var parsed any
		dec := json.NewDecoder(strings.NewReader(trimmed))
		dec.UseNumber()
		if err := dec.Decode(&parsed); err == nil {
			masked := sanitizeAuditJSONAny(parsed, "")
			if b, err := json.Marshal(masked); err == nil {
				return sanitizeAuditPlainText(string(b))
			}
		}
	}

	return sanitizeAuditPlainText(trimmed)
}

// SanitizeAuditResource 对审计日志中的资源路径执行脱敏，防止查询参数携带敏感值。
func SanitizeAuditResource(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	return sanitizeAuditPlainText(trimmed)
}

func sanitizeAuditJSONAny(val any, key string) any {
	masked := maskSensitiveAny(val, key)
	switch typed := masked.(type) {
	case string:
		return sanitizeAuditPlainText(typed)
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, v := range typed {
			out[k] = sanitizeAuditJSONAny(v, k)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, elem := range typed {
			out[i] = sanitizeAuditJSONAny(elem, key)
		}
		return out
	default:
		return masked
	}
}

func sanitizeAuditPlainText(text string) string {
	if text == "" {
		return ""
	}

	out := auditBearerPattern.ReplaceAllStringFunc(text, func(match string) string {
		parts := auditBearerPattern.FindStringSubmatch(match)
		if len(parts) < 3 {
			return redactedValue
		}
		if isAlreadyMasked(parts[2]) {
			return match
		}
		return parts[1] + " " + redactedValue
	})

	out = auditBcryptPattern.ReplaceAllString(out, redactedValue)
	out = auditJWTPattern.ReplaceAllString(out, redactedValue)
	out = auditSHA256HexPattern.ReplaceAllString(out, redactedValue)

	// 处理带引号的敏感键值对
	out = auditQuotedKVPattern.ReplaceAllStringFunc(out, func(match string) string {
		parts := auditQuotedKVPattern.FindStringSubmatch(match)
		if len(parts) < 5 {
			return match
		}
		prefix, openQuote, val, closeQuote := parts[1], parts[2], parts[3], parts[4]
		if openQuote != closeQuote || strings.TrimSpace(val) == "" || isAlreadyMasked(val) {
			return match
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(val)), "bearer ") {
			return prefix + openQuote + redactedBearerValue + closeQuote
		}
		return prefix + openQuote + redactedValue + closeQuote
	})

	// 处理未带引号的敏感键值对
	out = auditUnquotedKVPattern.ReplaceAllStringFunc(out, func(match string) string {
		parts := auditUnquotedKVPattern.FindStringSubmatch(match)
		if len(parts) < 3 {
			return match
		}
		prefix, val := parts[1], parts[2]
		if strings.TrimSpace(val) == "" || isAlreadyMasked(val) {
			return match
		}
		lowerVal := strings.ToLower(strings.TrimSpace(val))
		if lowerVal == "bearer" || lowerVal == "basic" {
			return match
		}
		return prefix + redactedValue
	})

	// 处理手机号与卡号键值对
	out = auditPhoneKVPattern.ReplaceAllStringFunc(out, func(match string) string {
		parts := auditPhoneKVPattern.FindStringSubmatch(match)
		if len(parts) < 5 {
			return match
		}
		return parts[1] + parts[2] + maskPhoneValue(parts[3]) + parts[4]
	})
	out = auditCardKVPattern.ReplaceAllStringFunc(out, func(match string) string {
		parts := auditCardKVPattern.FindStringSubmatch(match)
		if len(parts) < 5 {
			return match
		}
		return parts[1] + parts[2] + maskCardNoValue(parts[3]) + parts[4]
	})

	return out
}

// handleAdminListAuditLogs 处理 GET /api/admin/audit-logs（仅 admin）：
// 按操作人、操作类型与时间范围倒序分页返回已脱敏的审计日志。
func (a *apiHandler) handleAdminListAuditLogs(w http.ResponseWriter, r *http.Request) {
	if a.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "store_unavailable", "审计日志存储未初始化")
		return
	}

	q := r.URL.Query()
	actor := strings.TrimSpace(q.Get("actor"))
	action := strings.TrimSpace(q.Get("action"))

	startTime, err := parseOptionalAuditTime(q.Get("start"), "start")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_time_range", err.Error())
		return
	}
	endTime, err := parseOptionalAuditTime(q.Get("end"), "end")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_time_range", err.Error())
		return
	}
	if startTime != nil && endTime != nil && startTime.After(*endTime) {
		writeAPIError(w, http.StatusBadRequest, "invalid_time_range", "开始时间不能晚于结束时间")
		return
	}

	limit, offset, page, err := parseAuditPagination(q)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_pagination", err.Error())
		return
	}

	res, err := a.store.QueryAuditLogs(r.Context(), store.AuditLogQuery{
		Actor:  actor,
		Action: action,
		Start:  startTime,
		End:    endTime,
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		a.logger.Error("failed to query admin audit logs", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "查询审计日志失败")
		return
	}

	items := make([]AdminAuditLogItem, 0, len(res.Items))
	for _, entry := range res.Items {
		sanitizedSummary := SanitizeAuditSummary(entry.FilterSummary)
		sanitizedResource := SanitizeAuditResource(entry.Resource)
		items = append(items, AdminAuditLogItem{
			ID:            entry.ID,
			Actor:         entry.Actor,
			ActorRole:     entry.ActorRole,
			Action:        entry.Action,
			Resource:      sanitizedResource,
			FilterSummary: sanitizedSummary,
			Details:       sanitizedSummary,
			StatusCode:    entry.StatusCode,
			ResultCount:   entry.ResultCount,
			DurationMS:    entry.DurationMS,
			ErrorCode:     entry.ErrorCode,
			CreatedAt:     entry.CreatedAt,
		})
	}

	totalPages := 0
	if res.Total > 0 {
		totalPages = (res.Total + limit - 1) / limit
	}
	hasMore := offset+len(items) < res.Total

	writeJSON(w, http.StatusOK, AdminAuditLogsResponse{
		Items:      items,
		Total:      res.Total,
		Limit:      limit,
		Offset:     offset,
		Page:       page,
		PageSize:   limit,
		TotalPages: totalPages,
		HasMore:    hasMore,
		Facets: AuditLogFacets{
			Actors:  res.Actors,
			Actions: res.Actions,
		},
	})
}

func parseOptionalAuditTime(raw, field string) (*time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		return nil, fmt.Errorf("参数 %s 时间格式无效，请使用 RFC3339 格式", field)
	}
	utc := parsed.UTC()
	return &utc, nil
}

func parseAuditPagination(q interface{ Get(string) string }) (limit, offset, page int, err error) {
	rawPage := strings.TrimSpace(q.Get("page"))
	rawPageSize := strings.TrimSpace(q.Get("page_size"))
	rawLimit := strings.TrimSpace(q.Get("limit"))
	rawOffset := strings.TrimSpace(q.Get("offset"))

	limit = defaultAuditPageSize
	offset = 0
	page = 1

	// 支持 page/page_size 以及 limit/offset 两种分页风格
	if rawPage != "" || rawPageSize != "" {
		if rawPageSize != "" {
			v, parseErr := strconv.Atoi(rawPageSize)
			if parseErr != nil || v <= 0 {
				return 0, 0, 0, fmt.Errorf("page_size 必须为正整数")
			}
			limit = v
		}
		if limit > maxAuditPageSize {
			limit = maxAuditPageSize
		}
		if rawPage != "" {
			v, parseErr := strconv.Atoi(rawPage)
			if parseErr != nil || v <= 0 {
				return 0, 0, 0, fmt.Errorf("page 必须为正整数")
			}
			page = v
		}
		offset = (page - 1) * limit
		return limit, offset, page, nil
	}

	if rawLimit != "" {
		v, parseErr := strconv.Atoi(rawLimit)
		if parseErr != nil || v <= 0 {
			return 0, 0, 0, fmt.Errorf("limit 必须为正整数")
		}
		limit = v
		if limit > maxAuditPageSize {
			limit = maxAuditPageSize
		}
	}
	if rawOffset != "" {
		v, parseErr := strconv.Atoi(rawOffset)
		if parseErr != nil || v < 0 {
			return 0, 0, 0, fmt.Errorf("offset 不能为负数")
		}
		offset = v
	}
	page = (offset / limit) + 1
	return limit, offset, page, nil
}
