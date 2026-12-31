package server

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/guanjiall/LogLens/internal/logsql"
)

// TraceCompletenessStatus 表示链路完整性分析的总体状态。
type TraceCompletenessStatus string

const (
	TraceStatusComplete   TraceCompletenessStatus = "complete"
	TraceStatusWarning    TraceCompletenessStatus = "warning"
	TraceStatusIncomplete TraceCompletenessStatus = "incomplete"
	TraceStatusEmpty      TraceCompletenessStatus = "empty"
)

// 链路完整性提示编码常量。
const (
	TraceHintMissingEntry = "missing_entry"
	TraceHintMissingExit  = "missing_exit"
	TraceHintBrokenChain  = "broken_chain"
)

// TraceCompletenessHint 表示单条结构化链路完整性提示（无入口 / 无出口 / 断链）。
type TraceCompletenessHint struct {
	Code            string   `json:"code"`
	Label           string   `json:"label"`
	Severity        string   `json:"severity"`
	Message         string   `json:"message"`
	AffectedSpanIDs []string `json:"affected_span_ids,omitempty"`
}

// TraceCompleteness 表示单条 Trace 的完整性诊断结论与提示列表。
type TraceCompleteness struct {
	Status  TraceCompletenessStatus `json:"status"`
	Summary string                  `json:"summary"`
	Hints   []TraceCompletenessHint `json:"hints"`
}

// TraceSummary 表示单条 Trace 瀑布图的汇总统计指标。
type TraceSummary struct {
	TotalNodes      int    `json:"total_nodes"`
	SpanCount       int    `json:"span_count"`
	ServiceCount    int    `json:"service_count"`
	ErrorCount      int    `json:"error_count"`
	StartTime       string `json:"start_time,omitempty"`
	EndTime         string `json:"end_time,omitempty"`
	TotalDurationMS int64  `json:"total_duration_ms"`
}

// TraceWaterfallNode 表示瀑布图中的单个时间轴日志/Span 节点。
type TraceWaterfallNode struct {
	Index           int     `json:"index"`
	Time            string  `json:"_time"`
	Message         string  `json:"_msg"`
	SeverityText    string  `json:"severity_text,omitempty"`
	ServiceName     string  `json:"service.name,omitempty"`
	Controller      string  `json:"app.controller,omitempty"`
	ControllerClass string  `json:"app.controller_class,omitempty"`
	HandlerMethod   string  `json:"app.handler_method,omitempty"`
	HTTPRoute       string  `json:"http.route,omitempty"`
	HTTPMethod      string  `json:"http.request.method,omitempty"`
	HTTPStatusCode  *int    `json:"http.response.status_code,omitempty"`
	DurationMS      *int64  `json:"duration_ms,omitempty"`
	SpanID          string  `json:"span_id,omitempty"`
	ParentSpanID    string  `json:"parent_span_id,omitempty"`
	RequestID       string  `json:"request_id,omitempty"`
	ExceptionType   string  `json:"exception.type,omitempty"`
	CodeFilepath    string  `json:"code.filepath,omitempty"`
	CodeLineno      *int    `json:"code.lineno,omitempty"`
	OffsetMS        int64   `json:"offset_ms"`
	Depth           int     `json:"depth"`
	IsRoot          bool    `json:"is_root"`
	IsError         bool    `json:"is_error"`
	Log             LogItem `json:"log"`
}

// TraceWaterfallResponse 定义 GET /api/traces/{traceId} 接口返回的 JSON 响应体。
// Nodes 与 Completeness.Hints 保证始终序列化为非 nil 的 JSON 数组（[]）。
type TraceWaterfallResponse struct {
	TraceID      string               `json:"trace_id"`
	Summary      TraceSummary         `json:"summary"`
	Completeness TraceCompleteness    `json:"completeness"`
	Nodes        []TraceWaterfallNode `json:"nodes"`
	TookMS       int64                `json:"took_ms"`
}

func (a *apiHandler) handleGetTrace(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	if _, ok := authenticatedUserFromContext(r.Context()); !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}

	rawTraceID := r.PathValue("traceId")
	traceID, err := logsql.ValidateTraceID(rawTraceID)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	limit := logsql.DefaultTraceLimit
	if limitRaw := strings.TrimSpace(r.URL.Query().Get("limit")); limitRaw != "" {
		parsedLimit, parseErr := strconv.Atoi(limitRaw)
		if parseErr != nil || parsedLimit <= 0 {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "invalid limit: must be a positive integer")
			return
		}
		if parsedLimit > logsql.MaxTraceLimit {
			parsedLimit = logsql.MaxTraceLimit
		}
		limit = parsedLimit
	}

	queryStr, err := logsql.BuildTraceQuery(traceID, limit)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	rawRows, err := a.vl.Query(r.Context(), queryStr, limit)
	if err != nil {
		status, code, msg := mapVictoriaLogsError(err)
		writeAPIError(w, status, code, msg)
		return
	}

	items := make([]LogItem, 0, len(rawRows))
	for _, row := range rawRows {
		items = append(items, NormalizeLogRecord(row))
	}

	resp := buildTraceWaterfallResponse(traceID, items, time.Since(startedAt).Milliseconds())
	writeJSON(w, http.StatusOK, resp)
}

type timedLogItem struct {
	item         LogItem
	parsedTime   time.Time
	hasTime      bool
	parentSpanID string
}

// buildTraceWaterfallResponse 对同一 trace_id 的日志按时间正序排列，计算瀑布图时间轴偏移与总耗时，
// 并执行链路完整性分析（完整 / 无入口 / 无出口 / 断链 / 空状态）。
func buildTraceWaterfallResponse(traceID string, items []LogItem, tookMS int64) TraceWaterfallResponse {
	if len(items) == 0 {
		return TraceWaterfallResponse{
			TraceID: traceID,
			Summary: TraceSummary{
				TotalNodes:      0,
				SpanCount:       0,
				ServiceCount:    0,
				ErrorCount:      0,
				TotalDurationMS: 0,
			},
			Completeness: TraceCompleteness{
				Status:  TraceStatusEmpty,
				Summary: "未检索到该 trace_id 对应的链路日志",
				Hints:   []TraceCompletenessHint{},
			},
			Nodes:  []TraceWaterfallNode{},
			TookMS: tookMS,
		}
	}

	timed := make([]timedLogItem, len(items))
	for i, item := range items {
		t, ok := parseTraceTimestamp(item.Time)
		parentID := extractParentSpanID(item)
		if item.ParentSpanID == "" && parentID != "" {
			item.ParentSpanID = parentID
		}
		timed[i] = timedLogItem{
			item:         item,
			parsedTime:   t,
			hasTime:      ok,
			parentSpanID: parentID,
		}
	}

	// 按时间戳稳定升序排列，确保瀑布图严格遵循时间正序。
	sort.SliceStable(timed, func(i, j int) bool {
		if timed[i].hasTime && timed[j].hasTime {
			if !timed[i].parsedTime.Equal(timed[j].parsedTime) {
				return timed[i].parsedTime.Before(timed[j].parsedTime)
			}
		}
		return timed[i].item.Time < timed[j].item.Time
	})

	// 定位链路最早与最晚有效时间戳。
	var (
		startTime    time.Time
		endTime      time.Time
		hasStartTime bool
		startTimeStr string
		endTimeStr   string
	)
	for _, entry := range timed {
		if entry.hasTime {
			if !hasStartTime {
				startTime = entry.parsedTime
				endTime = entry.parsedTime
				startTimeStr = entry.item.Time
				endTimeStr = entry.item.Time
				hasStartTime = true
			} else {
				if entry.parsedTime.Before(startTime) {
					startTime = entry.parsedTime
					startTimeStr = entry.item.Time
				}
				if entry.parsedTime.After(endTime) {
					endTime = entry.parsedTime
					endTimeStr = entry.item.Time
				}
			}
		}
	}
	if !hasStartTime {
		startTimeStr = timed[0].item.Time
		endTimeStr = timed[len(timed)-1].item.Time
	}

	// 构造已知 span_id -> parent_span_id 映射，用于计算节点层级深度。
	parentBySpan := make(map[string]string, len(timed))
	knownSpans := make(map[string]bool, len(timed))
	for _, entry := range timed {
		sid := strings.TrimSpace(entry.item.SpanID)
		if sid != "" {
			knownSpans[sid] = true
			if _, exists := parentBySpan[sid]; !exists {
				parentBySpan[sid] = entry.parentSpanID
			}
		}
	}

	nodes := make([]TraceWaterfallNode, 0, len(timed))
	services := make(map[string]bool)
	errorCount := 0
	var maxSpanEndMS int64

	if hasStartTime {
		if diff := endTime.Sub(startTime).Milliseconds(); diff > maxSpanEndMS {
			maxSpanEndMS = diff
		}
	}

	for idx, entry := range timed {
		item := entry.item
		var offsetMS int64
		if hasStartTime && entry.hasTime {
			offsetMS = entry.parsedTime.Sub(startTime).Milliseconds()
			if offsetMS < 0 {
				offsetMS = 0
			}
		}

		durMS := int64(0)
		if item.DurationMS != nil && *item.DurationMS > 0 {
			durMS = *item.DurationMS
		}
		if offsetMS+durMS > maxSpanEndMS {
			maxSpanEndMS = offsetMS + durMS
		}

		isErr := isTraceNodeError(item)
		if isErr {
			errorCount++
		}
		if svc := strings.TrimSpace(item.ServiceName); svc != "" {
			services[svc] = true
		}

		spanID := strings.TrimSpace(item.SpanID)
		parentID := entry.parentSpanID
		isRoot := parentID == ""
		depth := computeSpanDepth(spanID, parentID, parentBySpan, knownSpans)

		nodes = append(nodes, TraceWaterfallNode{
			Index:           idx,
			Time:            item.Time,
			Message:         item.Message,
			SeverityText:    item.SeverityText,
			ServiceName:     item.ServiceName,
			Controller:      item.Controller,
			ControllerClass: item.ControllerClass,
			HandlerMethod:   item.HandlerMethod,
			HTTPRoute:       item.HTTPRoute,
			HTTPMethod:      item.HTTPMethod,
			HTTPStatusCode:  item.HTTPStatusCode,
			DurationMS:      item.DurationMS,
			SpanID:          spanID,
			ParentSpanID:    parentID,
			RequestID:       item.RequestID,
			ExceptionType:   item.ExceptionType,
			CodeFilepath:    item.CodeFilepath,
			CodeLineno:      item.CodeLineno,
			OffsetMS:        offsetMS,
			Depth:           depth,
			IsRoot:          isRoot,
			IsError:         isErr,
			Log:             item,
		})
	}

	completeness := analyzeTraceCompleteness(nodes, knownSpans)

	return TraceWaterfallResponse{
		TraceID: traceID,
		Summary: TraceSummary{
			TotalNodes:      len(nodes),
			SpanCount:       len(nodes),
			ServiceCount:    len(services),
			ErrorCount:      errorCount,
			StartTime:       startTimeStr,
			EndTime:         endTimeStr,
			TotalDurationMS: maxSpanEndMS,
		},
		Completeness: completeness,
		Nodes:        nodes,
		TookMS:       tookMS,
	}
}

// extractParentSpanID 优先读取规范字段 parent_span_id，若为空则回退检查 extra 中的常见扩展键名。
func extractParentSpanID(item LogItem) string {
	if s := strings.TrimSpace(item.ParentSpanID); s != "" {
		return s
	}
	if len(item.Extra) == 0 {
		return ""
	}
	for _, key := range []string{"parent_span_id", "parentSpanId", "trace.parent_span_id", "parent_id"} {
		if val, ok := item.Extra[key]; ok {
			if s := strings.TrimSpace(asString(val)); s != "" {
				return s
			}
		}
	}
	return ""
}

func parseTraceTimestamp(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return t.UTC(), true
	}
	if t, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return t.UTC(), true
	}
	return time.Time{}, false
}

func isTraceNodeError(item LogItem) bool {
	sev := strings.ToUpper(strings.TrimSpace(item.SeverityText))
	if sev == "ERROR" || sev == "FATAL" {
		return true
	}
	if item.HTTPStatusCode != nil && *item.HTTPStatusCode >= 500 {
		return true
	}
	return false
}

// computeSpanDepth 沿 parent_span_id 链计算节点在瀑布图中的嵌套深度（防环保护，上限 16 层）。
func computeSpanDepth(spanID, parentID string, parentBySpan map[string]string, knownSpans map[string]bool) int {
	if parentID == "" || !knownSpans[parentID] {
		return 0
	}
	visited := map[string]bool{}
	if spanID != "" {
		visited[spanID] = true
	}
	depth := 0
	curr := parentID
	for curr != "" && depth < 16 {
		if visited[curr] {
			break
		}
		visited[curr] = true
		depth++
		next, ok := parentBySpan[curr]
		if !ok || next == "" || !knownSpans[next] {
			break
		}
		curr = next
	}
	return depth
}

func hasHTTPOrControllerEntry(node TraceWaterfallNode) bool {
	return strings.TrimSpace(node.Controller) != "" ||
		strings.TrimSpace(node.HTTPRoute) != "" ||
		strings.TrimSpace(node.HTTPMethod) != ""
}

// analyzeTraceCompleteness 分析链路完整性并输出简体中文结构化提示（无入口 / 无出口 / 断链）。
func analyzeTraceCompleteness(nodes []TraceWaterfallNode, knownSpans map[string]bool) TraceCompleteness {
	hints := make([]TraceCompletenessHint, 0, 3)

	rootIndices := make([]int, 0, 2)
	hasEntrySpan := false
	missingParentIDs := make([]string, 0)
	missingParentSeen := make(map[string]bool)
	orphanSpanIDs := make([]string, 0)
	missingSpanIDCount := 0

	for i, node := range nodes {
		if node.ParentSpanID == "" {
			rootIndices = append(rootIndices, i)
		} else if !knownSpans[node.ParentSpanID] {
			if !missingParentSeen[node.ParentSpanID] {
				missingParentSeen[node.ParentSpanID] = true
				missingParentIDs = append(missingParentIDs, node.ParentSpanID)
			}
			if node.SpanID != "" {
				orphanSpanIDs = append(orphanSpanIDs, node.SpanID)
			}
		}
		if hasHTTPOrControllerEntry(node) {
			hasEntrySpan = true
		}
		if node.SpanID == "" {
			missingSpanIDCount++
		}
	}

	// 1. 无入口检测：所有节点均带有 parent_span_id（缺少根 Span），或链路中不存在任何 HTTP/控制器入口节点。
	if len(rootIndices) == 0 {
		hints = append(hints, TraceCompletenessHint{
			Code:            TraceHintMissingEntry,
			Label:           "无入口",
			Severity:        "warning",
			Message:         "链路中未找到根 Span（所有节点均包含 parent_span_id），可能缺少网关或入口服务日志。",
			AffectedSpanIDs: orphanSpanIDs,
		})
	} else if !hasEntrySpan {
		hints = append(hints, TraceCompletenessHint{
			Code:     TraceHintMissingEntry,
			Label:    "无入口",
			Severity: "warning",
			Message:  "链路中缺少入口控制器或 HTTP 请求上下文（app.controller / http.route 均为空）。",
		})
	}

	// 2. 断链检测：存在 parent_span_id 指向链路内不存在的 span_id，或存在日志缺失 span_id。
	if len(missingParentIDs) > 0 || missingSpanIDCount > 0 {
		parts := make([]string, 0, 2)
		if len(missingParentIDs) > 0 {
			sample := missingParentIDs
			if len(sample) > 3 {
				sample = sample[:3]
			}
			parts = append(parts, fmt.Sprintf("存在 %d 个未知父级 parent_span_id（如 %s）未在当前链路中出现", len(missingParentIDs), strings.Join(sample, "、")))
		}
		if missingSpanIDCount > 0 {
			parts = append(parts, fmt.Sprintf("有 %d 条日志缺少 span_id 字段，无法建立完整父子关系", missingSpanIDCount))
		}
		hints = append(hints, TraceCompletenessHint{
			Code:            TraceHintBrokenChain,
			Label:           "断链",
			Severity:        "error",
			Message:         strings.Join(parts, "；") + "。",
			AffectedSpanIDs: orphanSpanIDs,
		})
	}

	// 3. 无出口检测：根 Span 或终端节点缺少 duration_ms，或具备 HTTP 上下文的根/终端节点缺少响应状态码。
	exitIssues := make([]string, 0, 2)
	exitAffected := make([]string, 0, 2)
	checkedIndices := make(map[int]bool)

	checkExitNode := func(idx int, roleLabel string) {
		if checkedIndices[idx] {
			return
		}
		checkedIndices[idx] = true
		n := nodes[idx]
		missingDur := n.DurationMS == nil
		missingStatus := hasHTTPOrControllerEntry(n) && n.HTTPStatusCode == nil
		if missingDur || missingStatus {
			missingFields := make([]string, 0, 2)
			if missingDur {
				missingFields = append(missingFields, "duration_ms")
			}
			if missingStatus {
				missingFields = append(missingFields, "http.response.status_code")
			}
			exitIssues = append(exitIssues, fmt.Sprintf("%s缺少 %s", roleLabel, strings.Join(missingFields, " / ")))
			if n.SpanID != "" {
				exitAffected = append(exitAffected, n.SpanID)
			}
		}
	}

	for _, rIdx := range rootIndices {
		checkExitNode(rIdx, "根 Span")
	}
	checkExitNode(len(nodes)-1, "末尾节点")

	if len(exitIssues) > 0 {
		hints = append(hints, TraceCompletenessHint{
			Code:            TraceHintMissingExit,
			Label:           "无出口",
			Severity:        "warning",
			Message:         fmt.Sprintf("链路可能未正常收尾（%s），请排查请求超时、进程中断或出口日志漏报。", strings.Join(exitIssues, "；")),
			AffectedSpanIDs: exitAffected,
		})
	}

	if len(hints) == 0 {
		return TraceCompleteness{
			Status:  TraceStatusComplete,
			Summary: "链路完整：已关联入口、父子 Span 与响应出口",
			Hints:   hints,
		}
	}

	labels := make([]string, 0, len(hints))
	hasSevere := false
	for _, h := range hints {
		labels = append(labels, h.Label)
		if h.Severity == "error" {
			hasSevere = true
		}
	}
	status := TraceStatusWarning
	if hasSevere || len(hints) >= 2 {
		status = TraceStatusIncomplete
	}

	return TraceCompleteness{
		Status:  status,
		Summary: fmt.Sprintf("检测到链路完整性提示（%s），共 %d 项", strings.Join(labels, "、"), len(hints)),
		Hints:   hints,
	}
}
