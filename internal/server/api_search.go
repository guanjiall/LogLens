package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/guanjiall/LogLens/internal/logsql"
	"github.com/guanjiall/LogLens/internal/store"
	"github.com/guanjiall/LogLens/internal/victorialogs"
)

const (
	maxSearchRequestBytes = 64 * 1024
	defaultFacetLimit     = 200
)

// SearchRequest 定义 POST /api/search 接口接收的 JSON 请求体。
type SearchRequest struct {
	Start           string `json:"start"`
	End             string `json:"end"`
	Env             string `json:"env"`
	Environment     string `json:"environment"`
	Service         string `json:"service"`
	Controller      string `json:"controller"`
	ControllerClass string `json:"controller_class"`
	Method          string `json:"method"`
	Level           string `json:"level"`
	Keyword         string `json:"keyword"`
	TraceID         string `json:"trace_id"`
	RequestID       string `json:"request_id"`
	Order           string `json:"order"`
	Limit           int    `json:"limit"`
	Offset          int    `json:"offset"`
}

// TimeRangeMetadata 返回应用于本次查询的规范 UTC 时间范围。
type TimeRangeMetadata struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// SearchResponse 定义 POST /api/search 接口返回的 JSON 响应体。
type SearchResponse struct {
	Items     []LogItem         `json:"items"`
	Total     int64             `json:"total"`
	HasMore   bool              `json:"has_more"`
	Limit     int               `json:"limit"`
	Offset    int               `json:"offset"`
	TookMS    int64             `json:"took_ms"`
	TimeRange TimeRangeMetadata `json:"time_range"`
}

// FacetsRequest 定义 POST /api/search/facets 接口接收的 JSON 请求体。
type FacetsRequest struct {
	Start      string `json:"start"`
	End        string `json:"end"`
	Env        string `json:"env"`
	Service    string `json:"service"`
	Controller string `json:"controller"`
	Method     string `json:"method"`
	Level      string `json:"level"`
}

// FacetsResponse 定义 POST /api/search/facets 接口返回的 JSON 响应体。
// 所有分面切片均保证序列化为非 nil 的 JSON 数组（[]），绝不返回 null。
type FacetsResponse struct {
	Environments []victorialogs.FacetValue `json:"environments"`
	Services     []victorialogs.FacetValue `json:"services"`
	Controllers  []victorialogs.FacetValue `json:"controllers"`
	Methods      []victorialogs.FacetValue `json:"methods"`
	Levels       []victorialogs.FacetValue `json:"levels"`
	TookMS       int64                     `json:"took_ms"`
	TimeRange    TimeRangeMetadata         `json:"time_range"`
}

type apiHandler struct {
	vl                *victorialogs.Client
	store             *store.Store
	logger            *slog.Logger
	nowFn             func() time.Time
	trustProxyHeaders bool
}

func (a *apiHandler) now() time.Time {
	if a.nowFn != nil {
		return a.nowFn().UTC()
	}
	return time.Now().UTC()
}

func (a *apiHandler) handleSearch(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	actor, role, err := extractActor(r, a.trustProxyHeaders)
	if err != nil {
		a.recordSearchAudit(r.Context(), actor, role, "", http.StatusForbidden, 0, time.Since(startedAt), "forbidden")
		writeAPIError(w, http.StatusForbidden, "forbidden", err.Error())
		return
	}

	var req SearchRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		a.recordSearchAudit(r.Context(), actor, role, "", http.StatusBadRequest, 0, time.Since(startedAt), "invalid_request")
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	start, end, err := logsql.ResolveTimeRange(req.Start, req.End, a.now())
	if err != nil {
		a.recordSearchAudit(r.Context(), actor, role, "", http.StatusBadRequest, 0, time.Since(startedAt), "invalid_request")
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	envVal, err := resolveEnvFilter(req.Env, req.Environment)
	if err != nil {
		a.recordSearchAudit(r.Context(), actor, role, "", http.StatusBadRequest, 0, time.Since(startedAt), "invalid_request")
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	filter, err := logsql.NormalizeAndValidate(logsql.Filter{
		Start:           start,
		End:             end,
		Env:             envVal,
		Service:         req.Service,
		Controller:      req.Controller,
		ControllerClass: req.ControllerClass,
		Method:          req.Method,
		Level:           req.Level,
		Keyword:         req.Keyword,
		TraceID:         req.TraceID,
		RequestID:       req.RequestID,
		Order:           req.Order,
		Limit:           req.Limit,
		Offset:          req.Offset,
	}, a.now())
	if err != nil {
		a.recordSearchAudit(r.Context(), actor, role, "", http.StatusBadRequest, 0, time.Since(startedAt), "invalid_request")
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	filterSummary := summarizeFilter(filter)

	// 拉取 limit+1 条记录，以便准确判断是否还有更多数据（has_more）。
	fetchLimit := filter.Limit + 1
	queryStr, err := logsql.BuildSearchQueryWithLimit(filter, fetchLimit)
	if err != nil {
		a.recordSearchAudit(r.Context(), actor, role, filterSummary, http.StatusBadRequest, 0, time.Since(startedAt), "invalid_request")
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	rawRows, err := a.vl.Query(r.Context(), queryStr, fetchLimit)
	if err != nil {
		status, code, msg := mapVictoriaLogsError(err)
		a.recordSearchAudit(r.Context(), actor, role, filterSummary, status, 0, time.Since(startedAt), code)
		writeAPIError(w, status, code, msg)
		return
	}

	hasMore := false
	if len(rawRows) > filter.Limit {
		hasMore = true
		rawRows = rawRows[:filter.Limit]
	}

	total := int64(len(rawRows))
	if hasMore || filter.Offset > 0 {
		countQuery, countErr := logsql.BuildCountQuery(filter)
		if countErr == nil {
			counted, err := a.vl.Count(r.Context(), countQuery)
			if err != nil {
				status, code, msg := mapVictoriaLogsError(err)
				a.recordSearchAudit(r.Context(), actor, role, filterSummary, status, 0, time.Since(startedAt), code)
				writeAPIError(w, status, code, msg)
				return
			}
			total = counted
		}
	}

	items := make([]LogItem, 0, len(rawRows))
	for _, row := range rawRows {
		items = append(items, NormalizeLogRecord(row))
	}

	tookMS := time.Since(startedAt).Milliseconds()
	a.recordSearchAudit(r.Context(), actor, role, filterSummary, http.StatusOK, len(items), time.Since(startedAt), "")

	writeJSON(w, http.StatusOK, SearchResponse{
		Items:   items,
		Total:   total,
		HasMore: hasMore,
		Limit:   filter.Limit,
		Offset:  filter.Offset,
		TookMS:  tookMS,
		TimeRange: TimeRangeMetadata{
			Start: filter.Start.UTC().Format(time.RFC3339Nano),
			End:   filter.End.UTC().Format(time.RFC3339Nano),
		},
	})
}

func (a *apiHandler) handleSearchFacets(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	_, _, err := extractActor(r, a.trustProxyHeaders)
	if err != nil {
		writeAPIError(w, http.StatusForbidden, "forbidden", err.Error())
		return
	}

	var req FacetsRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	start, end, err := logsql.ResolveTimeRange(req.Start, req.End, a.now())
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	validated, err := logsql.NormalizeAndValidate(logsql.Filter{
		Start:      start,
		End:        end,
		Env:        req.Env,
		Service:    req.Service,
		Controller: req.Controller,
		Method:     req.Method,
		Level:      req.Level,
	}, a.now())
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	type facetSpec struct {
		field  string
		filter logsql.Filter
	}

	// 层级分面作用域：
	// - environments：限定在时间范围内
	// - services：限定在时间范围 + env 内
	// - controllers：限定在时间范围 + env + service 内
	// - methods：与已选 env + service + controller 联动过滤
	// - levels：限定在时间范围 + env + service + controller + method 内
	specs := []facetSpec{
		{
			field: logsql.FieldEnv,
			filter: logsql.Filter{
				Start: validated.Start,
				End:   validated.End,
			},
		},
		{
			field: logsql.FieldService,
			filter: logsql.Filter{
				Start: validated.Start,
				End:   validated.End,
				Env:   validated.Env,
			},
		},
		{
			field: logsql.FieldController,
			filter: logsql.Filter{
				Start:   validated.Start,
				End:     validated.End,
				Env:     validated.Env,
				Service: validated.Service,
			},
		},
		{
			field: logsql.FieldMethod,
			filter: logsql.Filter{
				Start:      validated.Start,
				End:        validated.End,
				Env:        validated.Env,
				Service:    validated.Service,
				Controller: validated.Controller,
			},
		},
		{
			field: logsql.FieldSeverity,
			filter: logsql.Filter{
				Start:      validated.Start,
				End:        validated.End,
				Env:        validated.Env,
				Service:    validated.Service,
				Controller: validated.Controller,
				Method:     validated.Method,
			},
		},
	}

	results := make([][]victorialogs.FacetValue, len(specs))
	for i, spec := range specs {
		q, err := logsql.BuildFilterQuery(spec.filter)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		vals, err := a.vl.FieldValues(r.Context(), q, spec.field, defaultFacetLimit)
		if err != nil {
			status, code, msg := mapVictoriaLogsError(err)
			writeAPIError(w, status, code, msg)
			return
		}
		if vals == nil {
			vals = []victorialogs.FacetValue{}
		}
		results[i] = vals
	}

	writeJSON(w, http.StatusOK, FacetsResponse{
		Environments: results[0],
		Services:     results[1],
		Controllers:  results[2],
		Methods:      results[3],
		Levels:       results[4],
		TookMS:       time.Since(startedAt).Milliseconds(),
		TimeRange: TimeRangeMetadata{
			Start: validated.Start.UTC().Format(time.RFC3339Nano),
			End:   validated.End.UTC().Format(time.RFC3339Nano),
		},
	})
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	limited := http.MaxBytesReader(w, r.Body, maxSearchRequestBytes)
	dec := json.NewDecoder(limited)
	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return fmt.Errorf("invalid JSON request body: %w", err)
	}
	// 确保 JSON 对象后不存在多余的尾随内容
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return fmt.Errorf("request body must contain a single JSON object")
	}
	return nil
}

// extractActor 解析当前请求的操作者身份与角色。
// 当 trustProxyHeaders 为 false（默认）时，完全忽略 X-LogLens-User 与 X-LogLens-Role 请求头，
// 始终使用本地查看者身份与角色，避免客户端伪造管理员权限或审计操作者。
// 当 trustProxyHeaders 为 true（位于受信任反向代理之后）时，读取并校验这两个请求头。
func extractActor(r *http.Request, trustProxyHeaders bool) (string, string, error) {
	if !trustProxyHeaders {
		return store.DefaultLocalViewer, store.RoleViewer, nil
	}

	actor := strings.TrimSpace(r.Header.Get("X-LogLens-User"))
	if actor == "" {
		actor = store.DefaultLocalViewer
	}
	role := strings.ToLower(strings.TrimSpace(r.Header.Get("X-LogLens-Role")))
	if role == "" {
		role = store.RoleViewer
	}
	if role != store.RoleViewer && role != store.RoleAdmin {
		return actor, role, fmt.Errorf("role %q is not authorized to query logs", role)
	}
	return actor, role, nil
}

func mapVictoriaLogsError(err error) (int, string, string) {
	var vlErr *victorialogs.Error
	if errors.As(err, &vlErr) {
		return vlErr.HTTPStatus(), string(vlErr.Kind), vlErr.Message
	}
	return http.StatusServiceUnavailable, string(victorialogs.KindUnavailable), "VictoriaLogs service is unavailable"
}

func summarizeFilter(f logsql.Filter) string {
	parts := make([]string, 0, 9)
	if f.Env != "" {
		parts = append(parts, "env="+f.Env)
	}
	if f.Service != "" {
		parts = append(parts, "service="+f.Service)
	}
	if f.Controller != "" {
		parts = append(parts, "controller="+f.Controller)
	}
	if f.ControllerClass != "" {
		parts = append(parts, "controller_class="+f.ControllerClass)
	}
	if f.Method != "" {
		parts = append(parts, "method="+f.Method)
	}
	if f.Level != "" {
		parts = append(parts, "level="+f.Level)
	}
	if f.TraceID != "" {
		parts = append(parts, "trace_id="+f.TraceID)
	}
	if f.RequestID != "" {
		parts = append(parts, "request_id="+f.RequestID)
	}
	if f.Keyword != "" {
		parts = append(parts, "keyword="+logsql.QuoteString(f.Keyword))
	}
	if f.Order == logsql.SortOrderAsc {
		parts = append(parts, "order=asc")
	}
	parts = append(parts, fmt.Sprintf("limit=%d", f.Limit))
	if f.Offset > 0 {
		parts = append(parts, fmt.Sprintf("offset=%d", f.Offset))
	}
	return strings.Join(parts, " ")
}

func (a *apiHandler) recordSearchAudit(
	ctx context.Context,
	actor, role, filterSummary string,
	statusCode, resultCount int,
	duration time.Duration,
	errorCode string,
) {
	if a.store == nil {
		return
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()

	if err := a.store.RecordAuditLog(auditCtx, store.AuditLogEntry{
		Actor:         actor,
		ActorRole:     role,
		Action:        "logs.search",
		Resource:      "/api/search",
		FilterSummary: filterSummary,
		StatusCode:    statusCode,
		ResultCount:   resultCount,
		DurationMS:    duration.Milliseconds(),
		ErrorCode:     errorCode,
	}); err != nil {
		a.logger.Warn("failed to record search audit log", "error", err)
	}
}
