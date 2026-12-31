package server

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/guanjiall/LogLens/internal/config"
	"github.com/guanjiall/LogLens/internal/logsql"
	"github.com/guanjiall/LogLens/internal/store"
)

const (
	exportFormatJSON = "json"
	exportFormatCSV  = "csv"

	headerExportFormat      = "X-LogLens-Export-Format"
	headerExportRowCount    = "X-LogLens-Export-Row-Count"
	headerExportLimit       = "X-LogLens-Export-Limit"
	headerExportMaxBytes    = "X-LogLens-Export-Max-Bytes"
	headerExportTruncated   = "X-LogLens-Truncated"
	headerTruncationReason  = "X-LogLens-Truncation-Reason"
	maxAuditKeywordSummary  = 128
)

// exportPresetDurations 定义导出与复制 LogsQL 接口支持的快捷时间预设范围。
var exportPresetDurations = map[string]time.Duration{
	"15m": 15 * time.Minute,
	"1h":  time.Hour,
	"6h":  6 * time.Hour,
	"12h": 12 * time.Hour,
	"24h": 24 * time.Hour,
	"3d":  3 * 24 * time.Hour,
	"7d":  7 * 24 * time.Hour,
	"30d": 30 * 24 * time.Hour,
}

// csvExportColumns 定义 CSV 导出的规范字段列顺序。
var csvExportColumns = []string{
	logsql.FieldTime,
	logsql.FieldSeverity,
	logsql.FieldEnv,
	logsql.FieldService,
	logsql.FieldInstance,
	logsql.FieldController,
	logsql.FieldControllerClass,
	logsql.FieldMethod,
	logsql.FieldSignature,
	logsql.FieldHTTPRoute,
	logsql.FieldHTTPMethod,
	logsql.FieldHTTPStatusCode,
	logsql.FieldDurationMS,
	logsql.FieldRequestID,
	logsql.FieldTraceID,
	logsql.FieldSpanID,
	logsql.FieldParentSpanID,
	logsql.FieldMsg,
	logsql.FieldExceptionType,
	logsql.FieldExceptionMessage,
	logsql.FieldExceptionStacktrace,
	logsql.FieldCodeFilepath,
	logsql.FieldCodeLineno,
	"http.request",
	"http.response",
	"extra",
}

// ExportRequest 定义 POST /api/search/export 接口接收的 JSON 请求体。
type ExportRequest struct {
	TimeRange       string `json:"time_range"`
	Preset          string `json:"preset"`
	Start           string `json:"start"`
	End             string `json:"end"`
	From            string `json:"from"`
	To              string `json:"to"`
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
	Format          string `json:"format"`
	Limit           int    `json:"limit"`
}

// LogsQLRequest 定义 POST /api/search/logsql 接口接收的 JSON 请求体。
type LogsQLRequest struct {
	TimeRange       string `json:"time_range"`
	Preset          string `json:"preset"`
	Start           string `json:"start"`
	End             string `json:"end"`
	From            string `json:"from"`
	To              string `json:"to"`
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
}

// LogsQLResponse 定义 POST /api/search/logsql 接口返回的 JSON 响应体。
type LogsQLResponse struct {
	LogsQL    string            `json:"logsql"`
	TimeRange TimeRangeMetadata `json:"time_range"`
}

// handleSearchLogsQL 处理 POST /api/search/logsql，基于后端安全 LogsQL 构建器返回单一事实来源的查询语句。
func (a *apiHandler) handleSearchLogsQL(w http.ResponseWriter, r *http.Request) {
	if _, ok := authenticatedUserFromContext(r.Context()); !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}

	var req LogsQLRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	filter, err := a.buildValidatedFilterFromCommon(
		req.Start, req.End, req.From, req.To, req.TimeRange, req.Preset,
		req.Env, req.Environment,
		req.Service, req.Controller, req.ControllerClass, req.Method,
		req.Level, req.Keyword, req.TraceID, req.RequestID, req.Order,
	)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	displayQuery, err := logsql.BuildDisplayQuery(filter)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	writeJSON(w, http.StatusOK, LogsQLResponse{
		LogsQL: displayQuery,
		TimeRange: TimeRangeMetadata{
			Start: filter.Start.UTC().Format(time.RFC3339Nano),
			End:   filter.End.UTC().Format(time.RFC3339Nano),
		},
	})
}

// handleSearchExport 处理 POST /api/search/export，执行受限行数与受限字节数的脱敏日志导出（JSON / CSV）。
func (a *apiHandler) handleSearchExport(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	user, ok := authenticatedUserFromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}
	actor, role := user.Username, user.Role

	var req ExportRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		a.recordExportAudit(r.Context(), actor, role, "", http.StatusBadRequest, 0, time.Since(startedAt), "invalid_request")
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format != exportFormatJSON && format != exportFormatCSV {
		a.recordExportAudit(r.Context(), actor, role, "format="+format, http.StatusBadRequest, 0, time.Since(startedAt), "invalid_format")
		writeAPIError(w, http.StatusBadRequest, "invalid_format", "导出格式仅支持 json 或 csv")
		return
	}

	if req.Limit < 0 {
		a.recordExportAudit(r.Context(), actor, role, "format="+format, http.StatusBadRequest, 0, time.Since(startedAt), "invalid_request")
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "limit 必须大于等于 0")
		return
	}

	filter, err := a.buildValidatedFilterFromCommon(
		req.Start, req.End, req.From, req.To, req.TimeRange, req.Preset,
		req.Env, req.Environment,
		req.Service, req.Controller, req.ControllerClass, req.Method,
		req.Level, req.Keyword, req.TraceID, req.RequestID, req.Order,
	)
	if err != nil {
		a.recordExportAudit(r.Context(), actor, role, "format="+format, http.StatusBadRequest, 0, time.Since(startedAt), "invalid_request")
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	maxRows := a.effectiveExportMaxRows()
	if req.Limit > 0 && req.Limit < maxRows {
		maxRows = req.Limit
	}
	maxBytes := a.effectiveExportMaxBytes()

	// 拉取 maxRows+1 条记录，以便准确判断是否触及最大导出行数上限。
	fetchLimit := maxRows + 1
	queryStr, err := logsql.BuildExportQuery(filter, fetchLimit)
	if err != nil {
		summary := summarizeExportFilter(filter, format, 0, false)
		a.recordExportAudit(r.Context(), actor, role, summary, http.StatusBadRequest, 0, time.Since(startedAt), "invalid_request")
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	rawRows, err := a.vl.Query(r.Context(), queryStr, fetchLimit)
	if err != nil {
		status, code, msg := mapVictoriaLogsError(err)
		summary := summarizeExportFilter(filter, format, 0, false)
		a.recordExportAudit(r.Context(), actor, role, summary, status, 0, time.Since(startedAt), code)
		writeAPIError(w, status, code, msg)
		return
	}

	rowTruncated := false
	if len(rawRows) > maxRows {
		rowTruncated = true
		rawRows = rawRows[:maxRows]
	}

	items := make([]LogItem, 0, len(rawRows))
	for _, row := range rawRows {
		items = append(items, MaskLogItem(NormalizeLogRecord(row)))
	}

	var (
		payload       []byte
		exportedCount int
		byteTruncated bool
		contentType   string
		ext           string
	)

	switch format {
	case exportFormatJSON:
		payload, exportedCount, byteTruncated, err = encodeJSONExport(items, maxBytes)
		contentType = "application/json; charset=utf-8"
		ext = "json"
	case exportFormatCSV:
		payload, exportedCount, byteTruncated, err = encodeCSVExport(items, maxBytes)
		contentType = "text/csv; charset=utf-8"
		ext = "csv"
	}
	if err != nil {
		summary := summarizeExportFilter(filter, format, 0, true)
		a.recordExportAudit(r.Context(), actor, role, summary, http.StatusRequestEntityTooLarge, 0, time.Since(startedAt), "export_size_limit_exceeded")
		writeAPIError(w, http.StatusRequestEntityTooLarge, "export_size_limit_exceeded", err.Error())
		return
	}

	truncated := rowTruncated || byteTruncated
	truncationReason := ""
	switch {
	case rowTruncated && byteTruncated:
		truncationReason = "row_and_byte_limit"
	case rowTruncated:
		truncationReason = "row_limit"
	case byteTruncated:
		truncationReason = "byte_limit"
	}

	filename := fmt.Sprintf("loglens-export-%s.%s", a.now().UTC().Format("20060102-150405"), ext)
	summary := summarizeExportFilter(filter, format, exportedCount, truncated)
	a.recordExportAudit(r.Context(), actor, role, summary, http.StatusOK, exportedCount, time.Since(startedAt), "")

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(headerExportFormat, format)
	w.Header().Set(headerExportRowCount, strconv.Itoa(exportedCount))
	w.Header().Set(headerExportLimit, strconv.Itoa(maxRows))
	w.Header().Set(headerExportMaxBytes, strconv.Itoa(maxBytes))
	w.Header().Set(headerExportTruncated, strconv.FormatBool(truncated))
	if truncationReason != "" {
		w.Header().Set(headerTruncationReason, truncationReason)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}

func (a *apiHandler) effectiveExportMaxRows() int {
	if a.exportMaxRows > 0 {
		return a.exportMaxRows
	}
	return config.DefaultExportMaxRows
}

func (a *apiHandler) effectiveExportMaxBytes() int {
	if a.exportMaxBytes > 0 {
		return a.exportMaxBytes
	}
	return config.DefaultExportMaxBytes
}

func (a *apiHandler) buildValidatedFilterFromCommon(
	startRaw, endRaw, fromRaw, toRaw, timeRangeRaw, presetRaw string,
	envRaw, environmentRaw string,
	service, controller, controllerClass, method string,
	level, keyword, traceID, requestID, order string,
) (logsql.Filter, error) {
	resolvedStartRaw, err := resolveTimeAlias("start", "from", startRaw, fromRaw)
	if err != nil {
		return logsql.Filter{}, err
	}
	resolvedEndRaw, err := resolveTimeAlias("end", "to", endRaw, toRaw)
	if err != nil {
		return logsql.Filter{}, err
	}

	now := a.now()
	var start, end time.Time

	presetVal := strings.ToLower(strings.TrimSpace(timeRangeRaw))
	if presetVal == "" {
		presetVal = strings.ToLower(strings.TrimSpace(presetRaw))
	}

	if resolvedStartRaw == "" && resolvedEndRaw == "" && presetVal != "" && presetVal != "custom" {
		dur, ok := exportPresetDurations[presetVal]
		if !ok {
			return logsql.Filter{}, &logsql.ValidationError{
				Field:   "time_range",
				Message: fmt.Sprintf("unsupported time_range preset %q (allowed: 15m, 1h, 6h, 12h, 24h, 3d, 7d, 30d)", presetVal),
			}
		}
		end = now.UTC()
		start = end.Add(-dur)
	} else {
		start, end, err = logsql.ResolveTimeRange(resolvedStartRaw, resolvedEndRaw, now)
		if err != nil {
			return logsql.Filter{}, err
		}
	}

	envVal, err := resolveEnvFilter(envRaw, environmentRaw)
	if err != nil {
		return logsql.Filter{}, err
	}

	return logsql.NormalizeAndValidate(logsql.Filter{
		Start:           start,
		End:             end,
		Env:             envVal,
		Service:         service,
		Controller:      controller,
		ControllerClass: controllerClass,
		Method:          method,
		Level:           level,
		Keyword:         keyword,
		TraceID:         traceID,
		RequestID:       requestID,
		Order:           order,
	}, now)
}

func resolveTimeAlias(primaryName, aliasName, primaryVal, aliasVal string) (string, error) {
	p := strings.TrimSpace(primaryVal)
	a := strings.TrimSpace(aliasVal)
	if p != "" && a != "" && p != a {
		return "", &logsql.ValidationError{
			Field:   primaryName,
			Message: fmt.Sprintf("%s and %s must match when both are provided", primaryName, aliasName),
		}
	}
	if p != "" {
		return p, nil
	}
	return a, nil
}

// encodeJSONExport 将脱敏后的日志增量编码为合法 JSON 数组，并严格遵守 maxBytes 字节数上限。
func encodeJSONExport(items []LogItem, maxBytes int) ([]byte, int, bool, error) {
	if len(items) == 0 {
		empty := []byte("[]\n")
		if len(empty) > maxBytes {
			return nil, 0, true, fmt.Errorf("导出大小上限过小，无法生成 JSON 文件")
		}
		return empty, 0, false, nil
	}

	var buf bytes.Buffer
	buf.WriteString("[\n")
	exported := 0
	truncated := false
	closingLen := len("\n]\n")

	for _, item := range items {
		encoded, err := json.Marshal(item)
		if err != nil {
			return nil, 0, false, fmt.Errorf("序列化导出 JSON 失败: %w", err)
		}
		sepLen := 0
		if exported > 0 {
			sepLen = len(",\n")
		}
		if buf.Len()+sepLen+len(encoded)+closingLen > maxBytes {
			if exported == 0 {
				return nil, 0, true, fmt.Errorf("单条日志体积超过导出大小上限（%d 字节），请缩小筛选范围后重试", maxBytes)
			}
			truncated = true
			break
		}
		if exported > 0 {
			buf.WriteString(",\n")
		}
		buf.Write(encoded)
		exported++
	}

	buf.WriteString("\n]\n")
	return buf.Bytes(), exported, truncated, nil
}

// encodeCSVExport 将脱敏后的日志增量编码为符合 RFC 4180 且具备公式注入防护的 CSV 内容，
// 并严格遵守 maxBytes 字节数上限。
func encodeCSVExport(items []LogItem, maxBytes int) ([]byte, int, bool, error) {
	var buf bytes.Buffer
	headerBuf := &bytes.Buffer{}
	hw := csv.NewWriter(headerBuf)
	if err := hw.Write(csvExportColumns); err != nil {
		return nil, 0, false, fmt.Errorf("生成 CSV 表头失败: %w", err)
	}
	hw.Flush()
	if err := hw.Error(); err != nil {
		return nil, 0, false, fmt.Errorf("刷新 CSV 表头失败: %w", err)
	}

	if headerBuf.Len() > maxBytes {
		return nil, 0, true, fmt.Errorf("导出大小上限（%d 字节）过小，无法写入 CSV 表头", maxBytes)
	}
	buf.Write(headerBuf.Bytes())

	exported := 0
	truncated := false
	var rowBuf bytes.Buffer

	for _, item := range items {
		rowBuf.Reset()
		rw := csv.NewWriter(&rowBuf)
		if err := rw.Write(logItemToCSVRow(item)); err != nil {
			return nil, 0, false, fmt.Errorf("生成 CSV 数据行失败: %w", err)
		}
		rw.Flush()
		if err := rw.Error(); err != nil {
			return nil, 0, false, fmt.Errorf("刷新 CSV 数据行失败: %w", err)
		}

		if buf.Len()+rowBuf.Len() > maxBytes {
			if exported == 0 {
				return nil, 0, true, fmt.Errorf("单条日志体积超过导出大小上限（%d 字节），请缩小筛选范围后重试", maxBytes)
			}
			truncated = true
			break
		}
		buf.Write(rowBuf.Bytes())
		exported++
	}

	return buf.Bytes(), exported, truncated, nil
}

func logItemToCSVRow(item LogItem) []string {
	statusCode := ""
	if item.HTTPStatusCode != nil {
		statusCode = strconv.Itoa(*item.HTTPStatusCode)
	}
	durationMS := ""
	if item.DurationMS != nil {
		durationMS = strconv.FormatInt(*item.DurationMS, 10)
	}
	codeLineno := ""
	if item.CodeLineno != nil {
		codeLineno = strconv.Itoa(*item.CodeLineno)
	}

	reqJSON := ""
	if item.HTTPRequest != nil {
		if b, err := json.Marshal(item.HTTPRequest); err == nil {
			reqJSON = string(b)
		}
	}
	respJSON := ""
	if item.HTTPResponse != nil {
		if b, err := json.Marshal(item.HTTPResponse); err == nil {
			respJSON = string(b)
		}
	}
	extraJSON := ""
	if len(item.Extra) > 0 {
		if b, err := json.Marshal(item.Extra); err == nil {
			extraJSON = string(b)
		}
	}

	rawCols := []string{
		item.Time,
		item.SeverityText,
		item.Environment,
		item.ServiceName,
		item.InstanceID,
		item.Controller,
		item.ControllerClass,
		item.HandlerMethod,
		item.HandlerSignature,
		item.HTTPRoute,
		item.HTTPMethod,
		statusCode,
		durationMS,
		item.RequestID,
		item.TraceID,
		item.SpanID,
		item.ParentSpanID,
		item.Message,
		item.ExceptionType,
		item.ExceptionMessage,
		item.ExceptionStacktrace,
		item.CodeFilepath,
		codeLineno,
		reqJSON,
		respJSON,
		extraJSON,
	}

	out := make([]string, len(rawCols))
	for i, cell := range rawCols {
		out[i] = sanitizeCSVCell(cell)
	}
	return out
}

// sanitizeCSVCell 对 CSV 单元格执行公式注入防护：
// 若单元格以 '='、'+'、'-'、'@'、'\t' 或 '\r' 开头，则在前面添加单引号前缀进行中和，
// 防止在 Excel / LibreOffice / Google Sheets 中被当作公式执行。
func sanitizeCSVCell(cell string) string {
	if cell == "" {
		return ""
	}
	switch cell[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + cell
	default:
		return cell
	}
}

func summarizeExportFilter(f logsql.Filter, format string, exportedRows int, truncated bool) string {
	parts := make([]string, 0, 12)
	if format != "" {
		parts = append(parts, "format="+format)
	}
	parts = append(parts, fmt.Sprintf("rows=%d", exportedRows))
	if truncated {
		parts = append(parts, "truncated=true")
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
		kw := f.Keyword
		runes := []rune(kw)
		if len(runes) > maxAuditKeywordSummary {
			kw = string(runes[:maxAuditKeywordSummary]) + "..."
		}
		parts = append(parts, "keyword="+logsql.QuoteString(kw))
	}
	if f.Order == logsql.SortOrderAsc {
		parts = append(parts, "order=asc")
	}
	return strings.Join(parts, " ")
}

func (a *apiHandler) recordExportAudit(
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
		Action:        "logs.export",
		Resource:      "/api/search/export",
		FilterSummary: SanitizeAuditSummary(filterSummary),
		StatusCode:    statusCode,
		ResultCount:   resultCount,
		DurationMS:    duration.Milliseconds(),
		ErrorCode:     errorCode,
	}); err != nil {
		a.logger.Warn("failed to record export audit log", "error", err)
	}
}
