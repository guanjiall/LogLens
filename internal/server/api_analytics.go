package server

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/guanjiall/LogLens/internal/logsql"
	"github.com/guanjiall/LogLens/internal/victorialogs"
)

// HistogramRequest 定义 POST /api/search/histogram 接口接收的 JSON 请求体。
type HistogramRequest struct {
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
}

// HistogramBucket 表示直方图中的单个时间桶聚合结果。
// 保证 normal + warn + error == total，且 error_rate 始终为 [0, 1] 范围内的有限浮点数。
type HistogramBucket struct {
	Timestamp string  `json:"timestamp"`
	Start     string  `json:"start"`
	End       string  `json:"end"`
	Total     int64   `json:"total"`
	Error     int64   `json:"error"`
	Warn      int64   `json:"warn"`
	Normal    int64   `json:"normal"`
	ErrorRate float64 `json:"error_rate"`
}

// HistogramResponse 定义 POST /api/search/histogram 接口返回的 JSON 响应体。
// buckets 始终序列化为非 nil 的 JSON 数组（[]），绝不返回 null。
type HistogramResponse struct {
	Buckets       []HistogramBucket `json:"buckets"`
	Interval      string            `json:"interval"`
	BucketSeconds int64             `json:"bucket_seconds"`
	Total         int64             `json:"total"`
	ErrorTotal    int64             `json:"error_total"`
	WarnTotal     int64             `json:"warn_total"`
	NormalTotal   int64             `json:"normal_total"`
	ErrorRate     float64           `json:"error_rate"`
	TookMS        int64             `json:"took_ms"`
	TimeRange     TimeRangeMetadata `json:"time_range"`
}

// MethodRankingRequest 定义 POST /api/methods/ranking 接口接收的 JSON 请求体。
type MethodRankingRequest struct {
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
	Limit           int    `json:"limit"`
	SortBy          string `json:"sort_by"`
}

// MethodRankingItem 表示按服务、控制器与处理方法聚合后的错误排行条目。
// 返回五个规范分组字段，便于前端直接下钻检索该方法的 ERROR 日志。
type MethodRankingItem struct {
	ServiceName      string  `json:"service.name"`
	Controller       string  `json:"app.controller"`
	ControllerClass  string  `json:"app.controller_class"`
	HandlerMethod    string  `json:"app.handler_method"`
	HandlerSignature string  `json:"app.handler_signature"`
	Total            int64   `json:"total"`
	Error            int64   `json:"error"`
	ErrorRate        float64 `json:"error_rate"`
}

// MethodRankingResponse 定义 POST /api/methods/ranking 接口返回的 JSON 响应体。
// items 始终序列化为非 nil 的 JSON 数组（[]），绝不返回 null。
type MethodRankingResponse struct {
	Items     []MethodRankingItem `json:"items"`
	Limit     int                 `json:"limit"`
	SortBy    string              `json:"sort_by"`
	TookMS    int64               `json:"took_ms"`
	TimeRange TimeRangeMetadata   `json:"time_range"`
}

func (a *apiHandler) handleSearchHistogram(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	if _, ok := authenticatedUserFromContext(r.Context()); !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}

	var req HistogramRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	envVal, err := resolveEnvFilter(req.Env, req.Environment)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	start, end, err := logsql.ResolveTimeRange(req.Start, req.End, a.now())
	if err != nil {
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
	}, a.now())
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	interval := logsql.ResolveHistogramInterval(filter.Start, filter.End)
	filterQuery, err := logsql.BuildFilterQuery(filter)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	seriesList, err := a.vl.Hits(
		r.Context(),
		filterQuery,
		filter.Start,
		filter.End,
		interval.Label,
		[]string{logsql.FieldSeverity},
	)
	if err != nil {
		status, code, msg := mapVictoriaLogsError(err)
		writeAPIError(w, status, code, msg)
		return
	}

	buckets, totalCount, errorTotal, warnTotal, normalTotal := aggregateHistogramBuckets(seriesList, interval.Duration)

	writeJSON(w, http.StatusOK, HistogramResponse{
		Buckets:       buckets,
		Interval:      interval.Label,
		BucketSeconds: interval.Seconds,
		Total:         totalCount,
		ErrorTotal:    errorTotal,
		WarnTotal:     warnTotal,
		NormalTotal:   normalTotal,
		ErrorRate:     computeErrorRate(errorTotal, totalCount),
		TookMS:        time.Since(startedAt).Milliseconds(),
		TimeRange: TimeRangeMetadata{
			Start: filter.Start.UTC().Format(time.RFC3339Nano),
			End:   filter.End.UTC().Format(time.RFC3339Nano),
		},
	})
}

func (a *apiHandler) handleMethodRanking(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	if _, ok := authenticatedUserFromContext(r.Context()); !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}

	var req MethodRankingRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	envVal, err := resolveEnvFilter(req.Env, req.Environment)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	start, end, err := logsql.ResolveTimeRange(req.Start, req.End, a.now())
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	limit, sortBy, err := logsql.NormalizeRankingOptions(req.Limit, req.SortBy)
	if err != nil {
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
	}, a.now())
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	rankingQuery, err := logsql.BuildMethodRankingQuery(filter, sortBy)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	rows, err := a.vl.StatsQuery(r.Context(), rankingQuery)
	if err != nil {
		status, code, msg := mapVictoriaLogsError(err)
		writeAPIError(w, status, code, msg)
		return
	}

	items := buildMethodRankingItems(rows, sortBy, limit)

	writeJSON(w, http.StatusOK, MethodRankingResponse{
		Items:  items,
		Limit:  limit,
		SortBy: sortBy,
		TookMS: time.Since(startedAt).Milliseconds(),
		TimeRange: TimeRangeMetadata{
			Start: filter.Start.UTC().Format(time.RFC3339Nano),
			End:   filter.End.UTC().Format(time.RFC3339Nano),
		},
	})
}

// resolveEnvFilter 兼容 env 与 environment 两个字段名；若同时传入但取值不一致则返回错误。
func resolveEnvFilter(env, environment string) (string, error) {
	e1 := strings.TrimSpace(env)
	e2 := strings.TrimSpace(environment)
	if e1 != "" && e2 != "" && e1 != e2 {
		return "", fmt.Errorf("invalid env: env and environment must match when both are provided")
	}
	if e1 != "" {
		return e1, nil
	}
	return e2, nil
}

// computeErrorRate 计算 [0, 1] 范围内的错误率；当总数为 0 时安全返回 0，避免出现 NaN 或 Inf。
func computeErrorRate(errorCount, totalCount int64) float64 {
	if totalCount <= 0 || errorCount <= 0 {
		return 0
	}
	if errorCount >= totalCount {
		return 1
	}
	return float64(errorCount) / float64(totalCount)
}

type bucketAccumulator struct {
	start  time.Time
	error  int64
	warn   int64
	normal int64
}

func aggregateHistogramBuckets(seriesList []victorialogs.HitsSeries, step time.Duration) ([]HistogramBucket, int64, int64, int64, int64) {
	byStart := make(map[int64]*bucketAccumulator)

	for _, series := range seriesList {
		severity := strings.ToUpper(strings.TrimSpace(series.Fields[logsql.FieldSeverity]))
		n := len(series.Timestamps)
		if len(series.Values) < n {
			n = len(series.Values)
		}
		for i := 0; i < n; i++ {
			ts, err := parseBucketTimestamp(series.Timestamps[i])
			if err != nil {
				continue
			}
			key := ts.UnixNano()
			acc, ok := byStart[key]
			if !ok {
				acc = &bucketAccumulator{start: ts}
				byStart[key] = acc
			}
			count := series.Values[i]
			if count < 0 {
				count = 0
			}
			switch severity {
			case "ERROR", "FATAL":
				acc.error += count
			case "WARN":
				acc.warn += count
			default:
				acc.normal += count
			}
		}
	}

	if len(byStart) == 0 {
		return []HistogramBucket{}, 0, 0, 0, 0
	}

	accs := make([]*bucketAccumulator, 0, len(byStart))
	for _, acc := range byStart {
		accs = append(accs, acc)
	}
	sort.Slice(accs, func(i, j int) bool {
		return accs[i].start.Before(accs[j].start)
	})

	buckets := make([]HistogramBucket, 0, len(accs))
	var totalAll, errorAll, warnAll, normalAll int64

	for _, acc := range accs {
		total := acc.error + acc.warn + acc.normal
		startStr := acc.start.UTC().Format(time.RFC3339Nano)
		endStr := acc.start.Add(step).UTC().Format(time.RFC3339Nano)

		buckets = append(buckets, HistogramBucket{
			Timestamp: startStr,
			Start:     startStr,
			End:       endStr,
			Total:     total,
			Error:     acc.error,
			Warn:      acc.warn,
			Normal:    acc.normal,
			ErrorRate: computeErrorRate(acc.error, total),
		})

		totalAll += total
		errorAll += acc.error
		warnAll += acc.warn
		normalAll += acc.normal
	}

	return buckets, totalAll, errorAll, warnAll, normalAll
}

func parseBucketTimestamp(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func buildMethodRankingItems(rows []map[string]any, sortBy string, limit int) []MethodRankingItem {
	items := make([]MethodRankingItem, 0, len(rows))
	for _, row := range rows {
		serviceName := strings.TrimSpace(asString(row[logsql.FieldService]))
		controller := strings.TrimSpace(asString(row[logsql.FieldController]))
		controllerClass := strings.TrimSpace(asString(row[logsql.FieldControllerClass]))
		handlerMethod := strings.TrimSpace(asString(row[logsql.FieldMethod]))
		handlerSignature := strings.TrimSpace(asString(row[logsql.FieldSignature]))

		if serviceName == "" && controller == "" && controllerClass == "" && handlerMethod == "" && handlerSignature == "" {
			continue
		}

		var totalCount int64
		if p := asInt64Ptr(row["total"]); p != nil && *p > 0 {
			totalCount = *p
		}
		var errorCount int64
		if p := asInt64Ptr(row["error"]); p != nil && *p > 0 {
			errorCount = *p
		}
		if errorCount > totalCount && totalCount > 0 {
			errorCount = totalCount
		}

		items = append(items, MethodRankingItem{
			ServiceName:      serviceName,
			Controller:       controller,
			ControllerClass:  controllerClass,
			HandlerMethod:    handlerMethod,
			HandlerSignature: handlerSignature,
			Total:            totalCount,
			Error:            errorCount,
			ErrorRate:        computeErrorRate(errorCount, totalCount),
		})
	}

	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		switch sortBy {
		case logsql.RankingSortErrorRate:
			if a.ErrorRate != b.ErrorRate {
				return a.ErrorRate > b.ErrorRate
			}
			if a.Error != b.Error {
				return a.Error > b.Error
			}
			if a.Total != b.Total {
				return a.Total > b.Total
			}
		case logsql.RankingSortTotal:
			if a.Total != b.Total {
				return a.Total > b.Total
			}
			if a.Error != b.Error {
				return a.Error > b.Error
			}
			if a.ErrorRate != b.ErrorRate {
				return a.ErrorRate > b.ErrorRate
			}
		default:
			if a.Error != b.Error {
				return a.Error > b.Error
			}
			if a.ErrorRate != b.ErrorRate {
				return a.ErrorRate > b.ErrorRate
			}
			if a.Total != b.Total {
				return a.Total > b.Total
			}
		}
		return compareMethodIdentity(a, b) < 0
	})

	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return items
}

func compareMethodIdentity(a, b MethodRankingItem) int {
	if c := strings.Compare(a.ServiceName, b.ServiceName); c != 0 {
		return c
	}
	if c := strings.Compare(a.Controller, b.Controller); c != 0 {
		return c
	}
	if c := strings.Compare(a.ControllerClass, b.ControllerClass); c != 0 {
		return c
	}
	if c := strings.Compare(a.HandlerMethod, b.HandlerMethod); c != 0 {
		return c
	}
	return strings.Compare(a.HandlerSignature, b.HandlerSignature)
}
