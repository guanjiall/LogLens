package logsql

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// LogLens / VictoriaLogs 规范 Schema 字段名（与 PR 1 保持一致）。
const (
	// 低基数流字段（stream fields）。
	FieldEnv      = "deployment.environment.name"
	FieldService  = "service.name"
	FieldInstance = "service.instance.id"

	// 已索引的应用、HTTP、链路追踪、日志级别和异常字段。
	FieldController          = "app.controller"
	FieldControllerClass     = "app.controller_class"
	FieldMethod              = "app.handler_method"
	FieldSignature           = "app.handler_signature"
	FieldHTTPRoute           = "http.route"
	FieldHTTPMethod          = "http.request.method"
	FieldHTTPStatusCode      = "http.response.status_code"
	FieldRequestID           = "request_id"
	FieldTraceID             = "trace_id"
	FieldSpanID              = "span_id"
	FieldParentSpanID        = "parent_span_id"
	FieldSeverity            = "severity_text"
	FieldDurationMS          = "duration_ms"
	FieldTime                = "_time"
	FieldMsg                 = "_msg"
	FieldExceptionType       = "exception.type"
	FieldExceptionMessage    = "exception.message"
	FieldExceptionStacktrace = "exception.stacktrace"
	FieldCodeFilepath        = "code.filepath"
	FieldCodeLineno          = "code.lineno"
)

const (
	DefaultTimeRange = 24 * time.Hour
	MaxTimeRange     = 30 * 24 * time.Hour

	DefaultLimit = 50
	MaxLimit     = 500
	MaxOffset    = 10000

	DefaultTraceLimit = 500
	MaxTraceLimit     = 1000
	maxTraceIDRunes   = 128

	DefaultRankingLimit     = 20
	MaxRankingLimit         = 100
	maxRankingStatsRows     = 1000
	maxDataQualityStatsRows = 1000
	maxStorageServiceRows   = 200
	maxStorageDayRows       = 31

	DefaultStorageWindow = "14d"
	MaxStorageWindowDays = 30

	RankingSortError     = "error"
	RankingSortErrorRate = "error_rate"
	RankingSortTotal     = "total"

	SortOrderDesc = "desc"
	SortOrderAsc  = "asc"

	maxFieldRunes   = 256
	maxKeywordRunes = 512
)

// BucketInterval 表示根据查询时间跨度自适应计算出的直方图时间桶粒度。
type BucketInterval struct {
	Label    string
	Duration time.Duration
	Seconds  int64
}

var allowedLevels = map[string]bool{
	"":      true,
	"ALL":   true,
	"DEBUG": true,
	"INFO":  true,
	"WARN":  true,
	"ERROR": true,
	"FATAL": true,
}

// ValidationError 表示用户传入的搜索或分面参数不合法。
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string {
	if e.Field == "" {
		return e.Message
	}
	return fmt.Sprintf("invalid %s: %s", e.Field, e.Message)
}

// Filter 保存经过校验的结构化搜索参数，用于构造安全的 LogsQL 查询。
type Filter struct {
	Start           time.Time
	End             time.Time
	Env             string
	Service         string
	Controller      string
	ControllerClass string
	Method          string
	Level           string
	Keyword         string
	TraceID         string
	RequestID       string
	Order           string
	Limit           int
	Offset          int
}

// ResolveTimeRange 解析可选的 RFC3339 起止时间戳，应用安全默认值（最近 24 小时），
// 并强制校验 start < end 且最大时间跨度不超过 30 天。
func ResolveTimeRange(startRaw, endRaw string, now time.Time) (time.Time, time.Time, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	startRaw = strings.TrimSpace(startRaw)
	endRaw = strings.TrimSpace(endRaw)

	var (
		start time.Time
		end   time.Time
		err   error
	)

	if startRaw != "" {
		start, err = parseTimestamp(startRaw)
		if err != nil {
			return time.Time{}, time.Time{}, &ValidationError{
				Field:   "start",
				Message: "must be a valid RFC3339 timestamp",
			}
		}
	}

	if endRaw != "" {
		end, err = parseTimestamp(endRaw)
		if err != nil {
			return time.Time{}, time.Time{}, &ValidationError{
				Field:   "end",
				Message: "must be a valid RFC3339 timestamp",
			}
		}
	}

	switch {
	case start.IsZero() && end.IsZero():
		end = now
		start = end.Add(-DefaultTimeRange)
	case start.IsZero():
		start = end.Add(-DefaultTimeRange)
	case end.IsZero():
		end = now
	}

	if !start.Before(end) {
		return time.Time{}, time.Time{}, &ValidationError{
			Field:   "time_range",
			Message: "start must be strictly before end",
		}
	}

	if end.Sub(start) > MaxTimeRange {
		return time.Time{}, time.Time{}, &ValidationError{
			Field:   "time_range",
			Message: fmt.Sprintf("time range must not exceed %d days", int(MaxTimeRange/(24*time.Hour))),
		}
	}

	return start.UTC(), end.UTC(), nil
}

func parseTimestamp(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

// NormalizeAndValidate 对 Filter 进行去空白、标准化、范围截断与合法性校验。
func NormalizeAndValidate(f Filter, now time.Time) (Filter, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}

	// 标准化时间范围
	if f.Start.IsZero() && f.End.IsZero() {
		f.End = now.UTC()
		f.Start = f.End.Add(-DefaultTimeRange)
	} else if f.Start.IsZero() {
		f.End = f.End.UTC()
		f.Start = f.End.Add(-DefaultTimeRange)
	} else if f.End.IsZero() {
		f.Start = f.Start.UTC()
		f.End = now.UTC()
	} else {
		f.Start = f.Start.UTC()
		f.End = f.End.UTC()
	}

	if !f.Start.Before(f.End) {
		return Filter{}, &ValidationError{
			Field:   "time_range",
			Message: "start must be strictly before end",
		}
	}
	if f.End.Sub(f.Start) > MaxTimeRange {
		return Filter{}, &ValidationError{
			Field:   "time_range",
			Message: fmt.Sprintf("time range must not exceed %d days", int(MaxTimeRange/(24*time.Hour))),
		}
	}

	f.Env = strings.TrimSpace(f.Env)
	f.Service = strings.TrimSpace(f.Service)
	f.Controller = strings.TrimSpace(f.Controller)
	f.ControllerClass = strings.TrimSpace(f.ControllerClass)
	f.Method = strings.TrimSpace(f.Method)
	f.TraceID = strings.TrimSpace(f.TraceID)
	f.RequestID = strings.TrimSpace(f.RequestID)
	f.Keyword = strings.TrimSpace(f.Keyword)
	f.Level = strings.ToUpper(strings.TrimSpace(f.Level))
	f.Order = strings.ToLower(strings.TrimSpace(f.Order))

	if f.Order == "" {
		f.Order = SortOrderDesc
	}
	if f.Order != SortOrderDesc && f.Order != SortOrderAsc {
		return Filter{}, &ValidationError{
			Field:   "order",
			Message: fmt.Sprintf("unsupported sort order %q (allowed: asc, desc)", f.Order),
		}
	}

	if err := validateExactField("env", f.Env); err != nil {
		return Filter{}, err
	}
	if err := validateExactField("service", f.Service); err != nil {
		return Filter{}, err
	}
	if err := validateExactField("controller", f.Controller); err != nil {
		return Filter{}, err
	}
	if err := validateExactField("controller_class", f.ControllerClass); err != nil {
		return Filter{}, err
	}
	if err := validateExactField("method", f.Method); err != nil {
		return Filter{}, err
	}
	if err := validateExactField("trace_id", f.TraceID); err != nil {
		return Filter{}, err
	}
	if err := validateExactField("request_id", f.RequestID); err != nil {
		return Filter{}, err
	}

	if !allowedLevels[f.Level] {
		return Filter{}, &ValidationError{
			Field:   "level",
			Message: fmt.Sprintf("unsupported severity level %q (allowed: DEBUG, INFO, WARN, ERROR, FATAL, ALL)", f.Level),
		}
	}
	if f.Level == "ALL" {
		f.Level = ""
	}

	if err := validateKeyword(f.Keyword); err != nil {
		return Filter{}, err
	}

	if f.Limit < 0 {
		return Filter{}, &ValidationError{
			Field:   "limit",
			Message: "must be >= 0",
		}
	}
	if f.Limit == 0 {
		f.Limit = DefaultLimit
	} else if f.Limit > MaxLimit {
		f.Limit = MaxLimit
	}

	if f.Offset < 0 {
		return Filter{}, &ValidationError{
			Field:   "offset",
			Message: "must be >= 0",
		}
	}
	if f.Offset > MaxOffset {
		return Filter{}, &ValidationError{
			Field:   "offset",
			Message: fmt.Sprintf("must not exceed %d", MaxOffset),
		}
	}

	return f, nil
}

func validateExactField(name, val string) error {
	if val == "" {
		return nil
	}
	if !utf8.ValidString(val) {
		return &ValidationError{Field: name, Message: "must be valid UTF-8"}
	}
	if utf8.RuneCountInString(val) > maxFieldRunes {
		return &ValidationError{
			Field:   name,
			Message: fmt.Sprintf("must not exceed %d characters", maxFieldRunes),
		}
	}
	for _, r := range val {
		if r < 0x20 || r == 0x7f {
			return &ValidationError{
				Field:   name,
				Message: "must not contain control characters or newlines",
			}
		}
	}
	return nil
}

func validateKeyword(val string) error {
	if val == "" {
		return nil
	}
	if !utf8.ValidString(val) {
		return &ValidationError{Field: "keyword", Message: "must be valid UTF-8"}
	}
	if utf8.RuneCountInString(val) > maxKeywordRunes {
		return &ValidationError{
			Field:   "keyword",
			Message: fmt.Sprintf("must not exceed %d characters", maxKeywordRunes),
		}
	}
	for _, r := range val {
		if r == 0x00 || r == 0x7f || (r < 0x20 && r != '\t' && r != '\n' && r != '\r') {
			return &ValidationError{
				Field:   "keyword",
				Message: "must not contain control characters",
			}
		}
	}
	return nil
}

// QuoteString 将任意字符串安全编码为 LogsQL 双引号字面量。
// 所有 LogsQL 元字符（引号、反斜杠、管道符、冒号、通配符、布尔运算符以及空白/换行符）
// 都会在引号字面量内部被安全转义或隔离，避免注入风险。
func QuoteString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// BuildFilterQuery 构造不包含排序、分页或统计管道的 LogsQL 过滤表达式。
// 适用于 /select/logsql/field_values，并作为检索与计数查询的基础表达式。
func BuildFilterQuery(f Filter) (string, error) {
	nf, err := NormalizeAndValidate(f, time.Now().UTC())
	if err != nil {
		return "", err
	}
	return buildFilterExpr(nf), nil
}

// BuildSearchQuery 构造按时间倒序排列并带分页的完整 LogsQL 检索查询。
func BuildSearchQuery(f Filter) (string, error) {
	nf, err := NormalizeAndValidate(f, time.Now().UTC())
	if err != nil {
		return "", err
	}
	return buildSearchExpr(nf, nf.Limit), nil
}

// BuildSearchQueryWithLimit 使用显式拉取条数上限构造检索查询
// （例如传入 limit+1，以便尽可能在不额外查询的情况下判断是否还有更多数据 has_more）。
func BuildSearchQueryWithLimit(f Filter, fetchLimit int) (string, error) {
	nf, err := NormalizeAndValidate(f, time.Now().UTC())
	if err != nil {
		return "", err
	}
	if fetchLimit <= 0 {
		fetchLimit = nf.Limit
	}
	if fetchLimit > MaxLimit+1 {
		fetchLimit = MaxLimit + 1
	}
	return buildSearchExpr(nf, fetchLimit), nil
}

// BuildDisplayQuery 构造面向用户复制展示的安全 LogsQL 查询语句（包含过滤条件与排序，不含内部分页 limit/offset）。
func BuildDisplayQuery(f Filter) (string, error) {
	nf, err := NormalizeAndValidate(f, time.Now().UTC())
	if err != nil {
		return "", err
	}
	order := SortOrderDesc
	if nf.Order == SortOrderAsc {
		order = SortOrderAsc
	}
	return fmt.Sprintf("%s | sort by (_time %s)", buildFilterExpr(nf), order), nil
}

// BuildExportQuery 构造用于日志导出的安全 LogsQL 查询语句，使用显式导出行数上限（允许超过常规分页 MaxLimit）。
func BuildExportQuery(f Filter, maxRows int) (string, error) {
	if maxRows <= 0 {
		return "", &ValidationError{
			Field:   "limit",
			Message: "export limit must be > 0",
		}
	}
	// 导出始终从第 0 条匹配记录开始，避免受分页 offset 限制。
	f.Offset = 0
	f.Limit = DefaultLimit
	nf, err := NormalizeAndValidate(f, time.Now().UTC())
	if err != nil {
		return "", err
	}
	return buildSearchExpr(nf, maxRows), nil
}

// BuildCountQuery 构造用于返回匹配日志总条数的 LogsQL 统计查询。
func BuildCountQuery(f Filter) (string, error) {
	nf, err := NormalizeAndValidate(f, time.Now().UTC())
	if err != nil {
		return "", err
	}
	return buildFilterExpr(nf) + " | stats count() as total", nil
}

// ResolveHistogramInterval 根据查询时间范围跨度自适应选择直方图时间桶粒度：
// <= 15m -> 1m, <= 1h -> 5m, <= 6h -> 15m, <= 12h -> 30m,
// <= 24h -> 1h, <= 3d -> 3h, <= 7d -> 6h, > 7d (最多 30d) -> 1d。
func ResolveHistogramInterval(start, end time.Time) BucketInterval {
	span := end.Sub(start)
	switch {
	case span <= 15*time.Minute:
		return BucketInterval{Label: "1m", Duration: time.Minute, Seconds: 60}
	case span <= time.Hour:
		return BucketInterval{Label: "5m", Duration: 5 * time.Minute, Seconds: 300}
	case span <= 6*time.Hour:
		return BucketInterval{Label: "15m", Duration: 15 * time.Minute, Seconds: 900}
	case span <= 12*time.Hour:
		return BucketInterval{Label: "30m", Duration: 30 * time.Minute, Seconds: 1800}
	case span <= 24*time.Hour:
		return BucketInterval{Label: "1h", Duration: time.Hour, Seconds: 3600}
	case span <= 3*24*time.Hour:
		return BucketInterval{Label: "3h", Duration: 3 * time.Hour, Seconds: 10800}
	case span <= 7*24*time.Hour:
		return BucketInterval{Label: "6h", Duration: 6 * time.Hour, Seconds: 21600}
	default:
		return BucketInterval{Label: "1d", Duration: 24 * time.Hour, Seconds: 86400}
	}
}

// NormalizeRankingOptions 校验并标准化方法错误排行的 limit 与 sort_by 参数。
func NormalizeRankingOptions(limit int, sortBy string) (int, string, error) {
	if limit < 0 {
		return 0, "", &ValidationError{
			Field:   "limit",
			Message: "must be >= 0",
		}
	}
	if limit == 0 {
		limit = DefaultRankingLimit
	} else if limit > MaxRankingLimit {
		limit = MaxRankingLimit
	}

	normalizedSort := strings.ToLower(strings.TrimSpace(sortBy))
	if normalizedSort == "" {
		normalizedSort = RankingSortError
	}
	switch normalizedSort {
	case RankingSortError, RankingSortErrorRate, RankingSortTotal:
		return limit, normalizedSort, nil
	default:
		return 0, "", &ValidationError{
			Field:   "sort_by",
			Message: fmt.Sprintf("unsupported sort_by %q (allowed: error, error_rate, total)", normalizedSort),
		}
	}
}

// BuildMethodRankingQuery 构造按规范控制器与方法维度聚合 total 与 error 数的安全 LogsQL 统计查询。
func BuildMethodRankingQuery(f Filter, sortBy string) (string, error) {
	nf, err := NormalizeAndValidate(f, time.Now().UTC())
	if err != nil {
		return "", err
	}
	_, normalizedSort, err := NormalizeRankingOptions(DefaultRankingLimit, sortBy)
	if err != nil {
		return "", err
	}

	filterExpr := buildFilterExpr(nf)
	if nf.Method == "" {
		// 仅聚合包含规范处理器方法字段的日志，过滤掉无方法归属的杂项日志。
		filterExpr += " " + FieldMethod + ":*"
	}

	sortClause := "error desc, total desc"
	if normalizedSort == RankingSortTotal {
		sortClause = "total desc, error desc"
	}

	return fmt.Sprintf(
		`%s | stats by (%s, %s, %s, %s, %s) count() as total, count() if (%s:in("ERROR", "FATAL")) as error | sort by (%s) | limit %d`,
		filterExpr,
		FieldService,
		FieldController,
		FieldControllerClass,
		FieldMethod,
		FieldSignature,
		FieldSeverity,
		sortClause,
		maxRankingStatsRows,
	), nil
}

// BuildDataQualityQuery 构造按服务与环境维度聚合采集健康与数据质量指标的安全 LogsQL 统计查询，
// 返回日志总量、最近日志时间、ERROR/FATAL 数、app.controller 缺失数与 trace_id 缺失数。
func BuildDataQualityQuery(f Filter) (string, error) {
	nf, err := NormalizeAndValidate(f, time.Now().UTC())
	if err != nil {
		return "", err
	}

	filterExpr := buildFilterExpr(nf)
	return fmt.Sprintf(
		`%s | stats by (%s, %s) count() as total_logs, max(%s) as last_log_time, count() if (%s:in("ERROR", "FATAL")) as error_logs, count() if (%s:"") as missing_controller_count, count() if (%s:"") as missing_trace_id_count | sort by (total_logs desc) | limit %d`,
		filterExpr,
		FieldService,
		FieldEnv,
		FieldTime,
		FieldSeverity,
		FieldController,
		FieldTraceID,
		maxDataQualityStatsRows,
	), nil
}

// BuildAlertErrorStatsQuery 构造用于评估 ERROR 数量与 ERROR 率告警规则的安全 LogsQL 统计查询。
// 单次查询同时返回窗口内的总日志数（total）与 ERROR/FATAL 日志数（error_count），
// 并严格按规范字段 service.name 与 deployment.environment.name 进行转义过滤。
func BuildAlertErrorStatsQuery(start, end time.Time, service, env string) (string, error) {
	nf, err := NormalizeAndValidate(Filter{
		Start:   start,
		End:     end,
		Service: service,
		Env:     env,
	}, end)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(
		`%s | stats count() as total, count() if (%s:in("ERROR", "FATAL")) as error_count`,
		buildFilterExpr(nf),
		FieldSeverity,
	), nil
}

// ValidateTraceID 严格校验 trace_id 参数，拒绝空值、空白字符、控制字符及潜在 LogsQL 注入字符。
// 仅允许字母、数字以及连字符（-）、下划线（_）、点号（.）、冒号（:）。
func ValidateTraceID(raw string) (string, error) {
	if raw == "" {
		return "", &ValidationError{
			Field:   "trace_id",
			Message: "trace_id must not be empty",
		}
	}
	if !utf8.ValidString(raw) {
		return "", &ValidationError{
			Field:   "trace_id",
			Message: "trace_id must be valid UTF-8",
		}
	}
	if utf8.RuneCountInString(raw) > maxTraceIDRunes {
		return "", &ValidationError{
			Field:   "trace_id",
			Message: fmt.Sprintf("trace_id must not exceed %d characters", maxTraceIDRunes),
		}
	}
	for _, r := range raw {
		isAllowed := (r >= 'a' && r <= 'z') ||
			(r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') ||
			r == '-' || r == '_' || r == '.' || r == ':'
		if !isAllowed {
			return "", &ValidationError{
				Field:   "trace_id",
				Message: "trace_id contains invalid characters (allowed: letters, digits, '-', '_', '.', ':')",
			}
		}
	}
	return raw, nil
}

// BuildTraceQuery 构造按 trace_id 精确检索并按时间正序返回的 LogsQL 链路查询语句。
func BuildTraceQuery(traceID string, limit int) (string, error) {
	validID, err := ValidateTraceID(traceID)
	if err != nil {
		return "", err
	}
	if limit < 0 {
		return "", &ValidationError{
			Field:   "limit",
			Message: "must be >= 0",
		}
	}
	if limit == 0 {
		limit = DefaultTraceLimit
	} else if limit > MaxTraceLimit {
		limit = MaxTraceLimit
	}
	return fmt.Sprintf(
		"%s:=%s | sort by (_time asc) | limit %d",
		FieldTraceID,
		QuoteString(validID),
		limit,
	), nil
}

// BuildAlertKeywordCountQuery 构造用于评估关键词命中告警规则的安全 LogsQL 计数查询。
// 关键词将通过 QuoteString 严格转义（安全支持中文、引号、反斜杠与管道符，防止 LogsQL 注入）。
func BuildAlertKeywordCountQuery(start, end time.Time, service, env, keyword string) (string, error) {
	trimmedKeyword := strings.TrimSpace(keyword)
	if trimmedKeyword == "" {
		return "", &ValidationError{
			Field:   "keyword",
			Message: "keyword is required for keyword alert rule",
		}
	}
	nf, err := NormalizeAndValidate(Filter{
		Start:   start,
		End:     end,
		Service: service,
		Env:     env,
		Keyword: trimmedKeyword,
	}, end)
	if err != nil {
		return "", err
	}
	return buildFilterExpr(nf) + " | stats count() as total", nil
}

// ResolveStorageWindow 解析并校验存储用量统计的时间窗口参数（支持 7d / 14d / 30d，默认 14d，最大 30d）。
func ResolveStorageWindow(raw string, now time.Time) (string, time.Time, time.Time, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	window := strings.ToLower(strings.TrimSpace(raw))
	if window == "" {
		window = DefaultStorageWindow
	}

	var days int
	switch window {
	case "7d":
		days = 7
	case "14d":
		days = 14
	case "30d":
		days = 30
	default:
		return "", time.Time{}, time.Time{}, &ValidationError{
			Field:   "window",
			Message: fmt.Sprintf("unsupported storage window %q (allowed: 7d, 14d, 30d; max %dd)", window, MaxStorageWindowDays),
		}
	}

	end := now
	start := end.Add(-time.Duration(days) * 24 * time.Hour)
	return window, start.UTC(), end.UTC(), nil
}

// BuildStorageTimeBoundsQuery 构造统计时间窗口内日志总量与最早/最新日志时间的安全 LogsQL 查询。
func BuildStorageTimeBoundsQuery(start, end time.Time) (string, error) {
	nf, err := NormalizeAndValidate(Filter{
		Start: start,
		End:   end,
	}, end)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(
		"%s | stats count() as total_logs, min(%s) as earliest_log_time, max(%s) as latest_log_time",
		buildFilterExpr(nf),
		FieldTime,
		FieldTime,
	), nil
}

// BuildStorageByServiceQuery 构造按服务名称（service.name）聚合日志量的安全 LogsQL 查询，按日志量降序返回。
func BuildStorageByServiceQuery(start, end time.Time) (string, error) {
	nf, err := NormalizeAndValidate(Filter{
		Start: start,
		End:   end,
	}, end)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(
		"%s | stats by (%s) count() as log_count | sort by (log_count desc) | limit %d",
		buildFilterExpr(nf),
		FieldService,
		maxStorageServiceRows,
	), nil
}

// BuildStorageByDayQuery 构造按天（_time:1d）聚合日志量趋势的安全 LogsQL 查询，按日期升序返回。
func BuildStorageByDayQuery(start, end time.Time) (string, error) {
	nf, err := NormalizeAndValidate(Filter{
		Start: start,
		End:   end,
	}, end)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(
		"%s | stats by (%s:1d) count() as log_count | sort by (%s asc) | limit %d",
		buildFilterExpr(nf),
		FieldTime,
		FieldTime,
		maxStorageDayRows,
	), nil
}

func buildFilterExpr(f Filter) string {
	parts := make([]string, 0, 10)

	parts = append(parts, fmt.Sprintf("%s:[%s, %s]",
		FieldTime,
		f.Start.UTC().Format(time.RFC3339Nano),
		f.End.UTC().Format(time.RFC3339Nano),
	))

	if f.Env != "" {
		parts = append(parts, FieldEnv+":="+QuoteString(f.Env))
	}
	if f.Service != "" {
		parts = append(parts, FieldService+":="+QuoteString(f.Service))
	}
	if f.Controller != "" {
		parts = append(parts, FieldController+":="+QuoteString(f.Controller))
	}
	if f.ControllerClass != "" {
		parts = append(parts, FieldControllerClass+":="+QuoteString(f.ControllerClass))
	}
	if f.Method != "" {
		parts = append(parts, FieldMethod+":="+QuoteString(f.Method))
	}
	if f.Level != "" {
		parts = append(parts, FieldSeverity+":="+QuoteString(f.Level))
	}
	if f.TraceID != "" {
		parts = append(parts, FieldTraceID+":="+QuoteString(f.TraceID))
	}
	if f.RequestID != "" {
		parts = append(parts, FieldRequestID+":="+QuoteString(f.RequestID))
	}
	if f.Keyword != "" {
		// 在 _msg 上使用带引号的短语过滤，安全支持中英文关键词检索，
		// 同时防止管道符或运算符注入。
		parts = append(parts, FieldMsg+":"+QuoteString(f.Keyword))
	}

	return strings.Join(parts, " ")
}

func buildSearchExpr(f Filter, limit int) string {
	var b strings.Builder
	b.WriteString(buildFilterExpr(f))
	order := SortOrderDesc
	if f.Order == SortOrderAsc {
		order = SortOrderAsc
	}
	b.WriteString(fmt.Sprintf(" | sort by (_time %s)", order))
	if f.Offset > 0 {
		b.WriteString(fmt.Sprintf(" | offset %d", f.Offset))
	}
	b.WriteString(fmt.Sprintf(" | limit %d", limit))
	return b.String()
}
