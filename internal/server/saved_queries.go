package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/guanjiall/LogLens/internal/logsql"
	"github.com/guanjiall/LogLens/internal/store"
)

const (
	maxSavedQueryNameRunes        = 80
	maxSavedQueryDescriptionRunes = 240
	maxSavedQueryFieldRunes       = 128
	maxSavedQueryKeywordRunes     = 256
)

// allowedSavedQueryPresets 定义已保存查询允许的时间预设白名单。
var allowedSavedQueryPresets = map[string]struct{}{
	"15m":    {},
	"1h":     {},
	"6h":     {},
	"12h":    {},
	"24h":    {},
	"3d":     {},
	"7d":     {},
	"custom": {},
}

// allowedSavedQueryLevels 定义已保存查询允许的日志级别白名单。
var allowedSavedQueryLevels = map[string]struct{}{
	"DEBUG": {},
	"INFO":  {},
	"WARN":  {},
	"ERROR": {},
	"FATAL": {},
}

// SavedQueryFilters 仅包含已保存查询与分享链接允许的白名单安全筛选字段。
type SavedQueryFilters struct {
	Preset     string `json:"preset,omitempty"`
	Start      string `json:"start,omitempty"`
	End        string `json:"end,omitempty"`
	Service    string `json:"service,omitempty"`
	Env        string `json:"env,omitempty"`
	Controller string `json:"controller,omitempty"`
	Method     string `json:"method,omitempty"`
	Level      string `json:"level,omitempty"`
	Keyword    string `json:"keyword,omitempty"`
}

// CreateSavedQueryRequest 定义 POST /api/saved-queries 的请求体结构。
type CreateSavedQueryRequest struct {
	Name        string             `json:"name"`
	Description string             `json:"description,omitempty"`
	Filters     *SavedQueryFilters `json:"filters"`
}

// SavedQueryItem 表示对外返回的已保存查询条目视图。
type SavedQueryItem struct {
	ID          int64             `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Filters     SavedQueryFilters `json:"filters"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

// SavedQueriesListResponse 定义 GET /api/saved-queries 的响应结构。
type SavedQueriesListResponse struct {
	Items []SavedQueryItem `json:"items"`
}

// CreateSavedQueryResponse 定义 POST /api/saved-queries 的响应结构。
type CreateSavedQueryResponse struct {
	Item SavedQueryItem `json:"item"`
}

// DeleteSavedQueryResponse 定义 DELETE /api/saved-queries/{id} 的响应结构。
type DeleteSavedQueryResponse struct {
	Status    string `json:"status"`
	DeletedID int64  `json:"deleted_id"`
}

// handleListSavedQueries 处理 GET /api/saved-queries，仅返回当前认证用户自己的已保存查询列表。
func (a *apiHandler) handleListSavedQueries(w http.ResponseWriter, r *http.Request) {
	actor, ok := authenticatedUserFromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}
	if a.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "store_unavailable", "查询存储未初始化")
		return
	}

	records, err := a.store.ListSavedQueriesByUser(r.Context(), actor.ID)
	if err != nil {
		a.logger.Error("failed to list saved queries", "error", err, "user_id", actor.ID)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "获取已保存查询失败")
		return
	}

	items := make([]SavedQueryItem, 0, len(records))
	for i := range records {
		item, parseErr := toSavedQueryItem(&records[i])
		if parseErr != nil {
			a.logger.Warn("skipping saved query with malformed filters_json", "error", parseErr, "saved_query_id", records[i].ID)
			continue
		}
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, SavedQueriesListResponse{Items: items})
}

// handleCreateSavedQueries 处理 POST /api/saved-queries，校验名称与白名单筛选条件并写入当前用户名下。
func (a *apiHandler) handleCreateSavedQuery(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	actor, ok := authenticatedUserFromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}
	if a.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "store_unavailable", "查询存储未初始化")
		return
	}

	var req CreateSavedQueryRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "saved_query.create", "/api/saved-queries", "", http.StatusBadRequest, time.Since(startedAt), "invalid_request")
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	name, err := validateSavedQueryName(req.Name)
	if err != nil {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "saved_query.create", "/api/saved-queries", "", http.StatusBadRequest, time.Since(startedAt), "invalid_name")
		writeAPIError(w, http.StatusBadRequest, "invalid_name", err.Error())
		return
	}

	description, err := validateSavedQueryDescription(req.Description)
	if err != nil {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "saved_query.create", "/api/saved-queries", "name="+logsql.QuoteString(name), http.StatusBadRequest, time.Since(startedAt), "invalid_description")
		writeAPIError(w, http.StatusBadRequest, "invalid_description", err.Error())
		return
	}

	if req.Filters == nil {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "saved_query.create", "/api/saved-queries", "name="+logsql.QuoteString(name), http.StatusBadRequest, time.Since(startedAt), "invalid_filters")
		writeAPIError(w, http.StatusBadRequest, "invalid_filters", "缺少 filters 筛选条件对象")
		return
	}

	normalizedFilters, err := normalizeAndValidateSavedQueryFilters(*req.Filters)
	if err != nil {
		a.recordAudit(r.Context(), actor.Username, actor.Role, "saved_query.create", "/api/saved-queries", "name="+logsql.QuoteString(name), http.StatusBadRequest, time.Since(startedAt), "invalid_filters")
		writeAPIError(w, http.StatusBadRequest, "invalid_filters", err.Error())
		return
	}

	filtersBytes, err := json.Marshal(normalizedFilters)
	if err != nil {
		a.logger.Error("failed to marshal saved query filters", "error", err, "user_id", actor.ID)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "保存查询失败")
		return
	}

	created, err := a.store.CreateSavedQuery(r.Context(), actor.ID, name, description, string(filtersBytes))
	if err != nil {
		if errors.Is(err, store.ErrDuplicateSavedQueryName) {
			a.recordAudit(r.Context(), actor.Username, actor.Role, "saved_query.create", "/api/saved-queries", "name="+logsql.QuoteString(name), http.StatusConflict, time.Since(startedAt), "saved_query_name_exists")
			writeAPIError(w, http.StatusConflict, "saved_query_name_exists", "已存在同名的保存查询，请更换名称")
			return
		}
		a.logger.Error("failed to create saved query", "error", err, "user_id", actor.ID)
		a.recordAudit(r.Context(), actor.Username, actor.Role, "saved_query.create", "/api/saved-queries", "name="+logsql.QuoteString(name), http.StatusInternalServerError, time.Since(startedAt), "internal_error")
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "保存查询失败")
		return
	}

	item, err := toSavedQueryItem(created)
	if err != nil {
		a.logger.Error("failed to decode created saved query", "error", err, "saved_query_id", created.ID)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "保存查询失败")
		return
	}

	summary := fmt.Sprintf("saved_query_id=%d name=%s %s", item.ID, logsql.QuoteString(item.Name), summarizeSavedQueryFilters(item.Filters))
	a.recordAudit(r.Context(), actor.Username, actor.Role, "saved_query.create", "/api/saved-queries", strings.TrimSpace(summary), http.StatusCreated, time.Since(startedAt), "")
	writeJSON(w, http.StatusCreated, CreateSavedQueryResponse{Item: item})
}

// handleDeleteSavedQuery 处理 DELETE /api/saved-queries/{id}，仅允许删除当前认证用户自己拥有的查询。
func (a *apiHandler) handleDeleteSavedQuery(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	actor, ok := authenticatedUserFromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}
	if a.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "store_unavailable", "查询存储未初始化")
		return
	}

	queryID, err := parsePositivePathID(r, "id")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	resource := fmt.Sprintf("/api/saved-queries/%d", queryID)

	deleted, err := a.store.DeleteSavedQueryForUser(r.Context(), queryID, actor.ID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			a.recordAudit(r.Context(), actor.Username, actor.Role, "saved_query.delete", resource, fmt.Sprintf("saved_query_id=%d", queryID), http.StatusNotFound, time.Since(startedAt), "saved_query_not_found")
			writeAPIError(w, http.StatusNotFound, "saved_query_not_found", "已保存查询不存在或无权删除")
			return
		}
		a.logger.Error("failed to delete saved query", "error", err, "saved_query_id", queryID, "user_id", actor.ID)
		a.recordAudit(r.Context(), actor.Username, actor.Role, "saved_query.delete", resource, fmt.Sprintf("saved_query_id=%d", queryID), http.StatusInternalServerError, time.Since(startedAt), "internal_error")
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "删除已保存查询失败")
		return
	}

	summary := fmt.Sprintf("saved_query_id=%d name=%s", deleted.ID, logsql.QuoteString(deleted.Name))
	a.recordAudit(r.Context(), actor.Username, actor.Role, "saved_query.delete", resource, summary, http.StatusOK, time.Since(startedAt), "")
	writeJSON(w, http.StatusOK, DeleteSavedQueryResponse{
		Status:    "ok",
		DeletedID: deleted.ID,
	})
}

func validateSavedQueryName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", fmt.Errorf("查询名称不能为空")
	}
	if utf8.RuneCountInString(name) > maxSavedQueryNameRunes {
		return "", fmt.Errorf("查询名称不能超过 %d 个字符", maxSavedQueryNameRunes)
	}
	if containsControlChar(name) {
		return "", fmt.Errorf("查询名称不能包含控制字符或换行符")
	}
	return name, nil
}

func validateSavedQueryDescription(raw string) (string, error) {
	desc := strings.TrimSpace(raw)
	if utf8.RuneCountInString(desc) > maxSavedQueryDescriptionRunes {
		return "", fmt.Errorf("查询描述不能超过 %d 个字符", maxSavedQueryDescriptionRunes)
	}
	if containsControlChar(desc) {
		return "", fmt.Errorf("查询描述不能包含控制字符")
	}
	return desc, nil
}

func normalizeAndValidateSavedQueryFilters(in SavedQueryFilters) (SavedQueryFilters, error) {
	out := SavedQueryFilters{
		Preset:     strings.TrimSpace(in.Preset),
		Start:      strings.TrimSpace(in.Start),
		End:        strings.TrimSpace(in.End),
		Service:    strings.TrimSpace(in.Service),
		Env:        strings.TrimSpace(in.Env),
		Controller: strings.TrimSpace(in.Controller),
		Method:     strings.TrimSpace(in.Method),
		Level:      strings.ToUpper(strings.TrimSpace(in.Level)),
		Keyword:    strings.TrimSpace(in.Keyword),
	}

	// 校验时间预设与自定义起止时间
	if out.Preset == "" {
		if out.Start != "" || out.End != "" {
			out.Preset = "custom"
		} else {
			out.Preset = "24h"
		}
	}
	if _, ok := allowedSavedQueryPresets[out.Preset]; !ok {
		return SavedQueryFilters{}, fmt.Errorf("不支持的时间范围预设 %q", out.Preset)
	}

	if out.Preset == "custom" {
		if out.Start == "" || out.End == "" {
			return SavedQueryFilters{}, fmt.Errorf("自定义时间范围必须同时提供 start 与 end")
		}
		startTime, err := parseStrictRFC3339(out.Start)
		if err != nil {
			return SavedQueryFilters{}, fmt.Errorf("无效的开始时间格式，需使用 RFC3339 时间戳")
		}
		endTime, err := parseStrictRFC3339(out.End)
		if err != nil {
			return SavedQueryFilters{}, fmt.Errorf("无效的结束时间格式，需使用 RFC3339 时间戳")
		}
		if !startTime.Before(endTime) {
			return SavedQueryFilters{}, fmt.Errorf("开始时间必须早于结束时间")
		}
		out.Start = startTime.UTC().Format(time.RFC3339Nano)
		out.End = endTime.UTC().Format(time.RFC3339Nano)
	} else {
		// 相对预设若附带了起止时间则校验格式合法性，存储时清空以避免应用时固化旧时间窗口
		if out.Start != "" {
			if _, err := parseStrictRFC3339(out.Start); err != nil {
				return SavedQueryFilters{}, fmt.Errorf("无效的开始时间格式，需使用 RFC3339 时间戳")
			}
		}
		if out.End != "" {
			if _, err := parseStrictRFC3339(out.End); err != nil {
				return SavedQueryFilters{}, fmt.Errorf("无效的结束时间格式，需使用 RFC3339 时间戳")
			}
		}
		out.Start = ""
		out.End = ""
	}

	if out.Level != "" {
		if _, ok := allowedSavedQueryLevels[out.Level]; !ok {
			return SavedQueryFilters{}, fmt.Errorf("不支持的日志级别 %q", out.Level)
		}
	}

	stringFields := []struct {
		name     string
		val      string
		maxRunes int
	}{
		{"service", out.Service, maxSavedQueryFieldRunes},
		{"env", out.Env, maxSavedQueryFieldRunes},
		{"controller", out.Controller, maxSavedQueryFieldRunes},
		{"method", out.Method, maxSavedQueryFieldRunes},
		{"keyword", out.Keyword, maxSavedQueryKeywordRunes},
	}
	for _, f := range stringFields {
		if utf8.RuneCountInString(f.val) > f.maxRunes {
			return SavedQueryFilters{}, fmt.Errorf("筛选字段 %s 长度不能超过 %d 个字符", f.name, f.maxRunes)
		}
		if containsControlChar(f.val) {
			return SavedQueryFilters{}, fmt.Errorf("筛选字段 %s 不能包含控制字符", f.name)
		}
	}

	return out, nil
}

func parseStrictRFC3339(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, raw)
}

func containsControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func toSavedQueryItem(rec *store.SavedQuery) (SavedQueryItem, error) {
	var filters SavedQueryFilters
	if err := json.Unmarshal([]byte(rec.FiltersJSON), &filters); err != nil {
		return SavedQueryItem{}, fmt.Errorf("unmarshal saved query filters: %w", err)
	}
	return SavedQueryItem{
		ID:          rec.ID,
		Name:        rec.Name,
		Description: rec.Description,
		Filters:     filters,
		CreatedAt:   rec.CreatedAt,
		UpdatedAt:   rec.UpdatedAt,
	}, nil
}

func summarizeSavedQueryFilters(f SavedQueryFilters) string {
	parts := make([]string, 0, 7)
	if f.Preset != "" {
		parts = append(parts, "preset="+f.Preset)
	}
	if f.Env != "" {
		parts = append(parts, "env="+f.Env)
	}
	if f.Service != "" {
		parts = append(parts, "service="+f.Service)
	}
	if f.Controller != "" {
		parts = append(parts, "controller="+f.Controller)
	}
	if f.Method != "" {
		parts = append(parts, "method="+f.Method)
	}
	if f.Level != "" {
		parts = append(parts, "level="+f.Level)
	}
	if f.Keyword != "" {
		parts = append(parts, "keyword="+logsql.QuoteString(f.Keyword))
	}
	return strings.Join(parts, " ")
}
