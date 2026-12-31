package server

import (
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/guanjiall/LogLens/internal/logsql"
)

const (
	// ServiceHealthHealthy 表示服务日志采集活跃且错误率、字段完整度均处于健康阈值内。
	ServiceHealthHealthy = "healthy"
	// ServiceHealthWarning 表示服务日志近期有写入，但错误率或规范字段缺失率偏高。
	ServiceHealthWarning = "warning"
	// ServiceHealthStale 表示服务在所选时间窗口末尾较长时间未产生新日志或无有效时间戳。
	ServiceHealthStale = "stale"

	// 健康状态判定阈值。
	dataQualityStaleThreshold           = time.Hour
	dataQualityErrorRateWarnThreshold   = 0.05
	dataQualityMissingFieldWarnThreshold = 0.20
)

// DataQualityRequest 定义 POST /api/analytics/data-quality 接口接收的 JSON 请求体。
type DataQualityRequest struct {
	Start       string `json:"start"`
	End         string `json:"end"`
	From        string `json:"from"`
	To          string `json:"to"`
	TimeRange   string `json:"time_range"`
	Preset      string `json:"preset"`
	Env         string `json:"env"`
	Environment string `json:"environment"`
	Service     string `json:"service"`
}

// DataQualitySummary 表示所选时间范围与筛选条件下的全局采集健康与数据质量汇总。
type DataQualitySummary struct {
	ActiveServices         int     `json:"active_services"`
	HealthyServices        int     `json:"healthy_services"`
	WarningServices        int     `json:"warning_services"`
	StaleServices          int     `json:"stale_services"`
	TotalLogs              int64   `json:"total_logs"`
	ErrorLogs              int64   `json:"error_logs"`
	ErrorRate              float64 `json:"error_rate"`
	MissingControllerCount int64   `json:"missing_controller_count"`
	MissingControllerRate  float64 `json:"missing_controller_rate"`
	MissingTraceIDCount    int64   `json:"missing_trace_id_count"`
	MissingTraceIDRate     float64 `json:"missing_trace_id_rate"`
}

// DataQualityServiceItem 表示单个服务（及可选环境维度）的采集健康与数据质量指标。
type DataQualityServiceItem struct {
	ServiceName            string   `json:"service.name"`
	Environment            string   `json:"deployment.environment.name,omitempty"`
	HealthStatus           string   `json:"health_status"`
	HealthReasons          []string `json:"health_reasons"`
	LastLogTime            string   `json:"last_log_time"`
	SecondsSinceLastLog    int64    `json:"seconds_since_last_log"`
	TotalLogs              int64    `json:"total_logs"`
	ErrorLogs              int64    `json:"error_logs"`
	ErrorRate              float64  `json:"error_rate"`
	MissingControllerCount int64    `json:"missing_controller_count"`
	MissingControllerRate  float64  `json:"missing_controller_rate"`
	MissingTraceIDCount    int64    `json:"missing_trace_id_count"`
	MissingTraceIDRate     float64  `json:"missing_trace_id_rate"`
}

// DataQualityResponse 定义 POST /api/analytics/data-quality 接口返回的 JSON 响应体。
// items 始终序列化为非 nil 的 JSON 数组（[]），绝不返回 null。
type DataQualityResponse struct {
	Summary   DataQualitySummary       `json:"summary"`
	Items     []DataQualityServiceItem `json:"items"`
	TookMS    int64                    `json:"took_ms"`
	TimeRange TimeRangeMetadata        `json:"time_range"`
}

// handleDataQuality 处理 POST /api/analytics/data-quality，按服务统计最近日志时间、日志量、
// ERROR 率以及 app.controller / trace_id 缺失率，并计算健康状态与全局汇总。
func (a *apiHandler) handleDataQuality(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	if _, ok := authenticatedUserFromContext(r.Context()); !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}

	var req DataQualityRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	filter, err := a.buildValidatedFilterFromCommon(
		req.Start, req.End, req.From, req.To, req.TimeRange, req.Preset,
		req.Env, req.Environment,
		req.Service, "", "", "",
		"", "", "", "", "",
	)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	query, err := logsql.BuildDataQualityQuery(filter)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	rows, err := a.vl.StatsQuery(r.Context(), query)
	if err != nil {
		status, code, msg := mapVictoriaLogsError(err)
		writeAPIError(w, status, code, msg)
		return
	}

	items, summary := buildDataQualityReport(rows, filter.End)

	writeJSON(w, http.StatusOK, DataQualityResponse{
		Summary: summary,
		Items:   items,
		TookMS:  time.Since(startedAt).Milliseconds(),
		TimeRange: TimeRangeMetadata{
			Start: filter.Start.UTC().Format(time.RFC3339Nano),
			End:   filter.End.UTC().Format(time.RFC3339Nano),
		},
	})
}

// buildDataQualityReport 将 VictoriaLogs 按服务聚合的统计结果转换为结构化数据质量报告与全局汇总。
func buildDataQualityReport(rows []map[string]any, referenceTime time.Time) ([]DataQualityServiceItem, DataQualitySummary) {
	if referenceTime.IsZero() {
		referenceTime = time.Now().UTC()
	} else {
		referenceTime = referenceTime.UTC()
	}

	items := make([]DataQualityServiceItem, 0, len(rows))
	var summary DataQualitySummary

	for _, row := range rows {
		serviceName := strings.TrimSpace(asString(row[logsql.FieldService]))
		envName := strings.TrimSpace(asString(row[logsql.FieldEnv]))

		totalLogs := clampNonNegativeInt64(asInt64Ptr(row["total_logs"]))
		if totalLogs == 0 && serviceName == "" && envName == "" {
			continue
		}

		errorLogs := clampCountToTotal(clampNonNegativeInt64(asInt64Ptr(row["error_logs"])), totalLogs)
		missingCtrl := clampCountToTotal(clampNonNegativeInt64(asInt64Ptr(row["missing_controller_count"])), totalLogs)
		missingTrace := clampCountToTotal(clampNonNegativeInt64(asInt64Ptr(row["missing_trace_id_count"])), totalLogs)

		errorRate := computeSafeRate(errorLogs, totalLogs)
		missingCtrlRate := computeSafeRate(missingCtrl, totalLogs)
		missingTraceRate := computeSafeRate(missingTrace, totalLogs)

		rawLastTime := strings.TrimSpace(asString(row["last_log_time"]))
		lastTimeStr, secondsSince := resolveLastLogTime(rawLastTime, referenceTime)

		status, reasons := evaluateServiceHealth(
			totalLogs,
			secondsSince,
			errorRate,
			missingCtrlRate,
			missingTraceRate,
		)

		items = append(items, DataQualityServiceItem{
			ServiceName:            serviceName,
			Environment:            envName,
			HealthStatus:           status,
			HealthReasons:          reasons,
			LastLogTime:            lastTimeStr,
			SecondsSinceLastLog:    secondsSince,
			TotalLogs:              totalLogs,
			ErrorLogs:              errorLogs,
			ErrorRate:              errorRate,
			MissingControllerCount: missingCtrl,
			MissingControllerRate:  missingCtrlRate,
			MissingTraceIDCount:    missingTrace,
			MissingTraceIDRate:     missingTraceRate,
		})

		if totalLogs > 0 {
			summary.ActiveServices++
		}
		switch status {
		case ServiceHealthHealthy:
			summary.HealthyServices++
		case ServiceHealthWarning:
			summary.WarningServices++
		case ServiceHealthStale:
			summary.StaleServices++
		}
		summary.TotalLogs += totalLogs
		summary.ErrorLogs += errorLogs
		summary.MissingControllerCount += missingCtrl
		summary.MissingTraceIDCount += missingTrace
	}

	// 按健康严重程度（stale > warning > healthy）、错误率降序、日志量降序、服务名升序排列，便于优先关注异常服务。
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		ra, rb := healthStatusRank(a.HealthStatus), healthStatusRank(b.HealthStatus)
		if ra != rb {
			return ra < rb
		}
		if a.ErrorRate != b.ErrorRate {
			return a.ErrorRate > b.ErrorRate
		}
		if a.TotalLogs != b.TotalLogs {
			return a.TotalLogs > b.TotalLogs
		}
		if c := strings.Compare(a.ServiceName, b.ServiceName); c != 0 {
			return c < 0
		}
		return strings.Compare(a.Environment, b.Environment) < 0
	})

	summary.ErrorRate = computeSafeRate(summary.ErrorLogs, summary.TotalLogs)
	summary.MissingControllerRate = computeSafeRate(summary.MissingControllerCount, summary.TotalLogs)
	summary.MissingTraceIDRate = computeSafeRate(summary.MissingTraceIDCount, summary.TotalLogs)

	return items, summary
}

// evaluateServiceHealth 根据最近日志距今时长、ERROR 率与规范字段缺失率判定服务健康状态。
func evaluateServiceHealth(
	totalLogs int64,
	secondsSinceLastLog int64,
	errorRate float64,
	missingControllerRate float64,
	missingTraceIDRate float64,
) (string, []string) {
	reasons := make([]string, 0, 4)

	isStale := totalLogs <= 0 ||
		secondsSinceLastLog < 0 ||
		time.Duration(secondsSinceLastLog)*time.Second > dataQualityStaleThreshold
	if isStale {
		reasons = append(reasons, "stale_logs")
	}
	if errorRate >= dataQualityErrorRateWarnThreshold {
		reasons = append(reasons, "high_error_rate")
	}
	if missingControllerRate >= dataQualityMissingFieldWarnThreshold {
		reasons = append(reasons, "missing_controller")
	}
	if missingTraceIDRate >= dataQualityMissingFieldWarnThreshold {
		reasons = append(reasons, "missing_trace_id")
	}

	if isStale {
		return ServiceHealthStale, reasons
	}
	if len(reasons) > 0 {
		return ServiceHealthWarning, reasons
	}
	return ServiceHealthHealthy, reasons
}

func healthStatusRank(status string) int {
	switch status {
	case ServiceHealthStale:
		return 0
	case ServiceHealthWarning:
		return 1
	default:
		return 2
	}
}

// resolveLastLogTime 解析 VictoriaLogs 返回的最近日志时间戳，并计算距参考时间点的秒数。
// 若时间戳缺失或无法解析，返回空字符串或原值并将秒数置为 -1。
func resolveLastLogTime(raw string, referenceTime time.Time) (string, int64) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", -1
	}

	var parsed time.Time
	var err error
	if parsed, err = time.Parse(time.RFC3339Nano, trimmed); err != nil {
		if parsed, err = time.Parse(time.RFC3339, trimmed); err != nil {
			return trimmed, -1
		}
	}

	parsedUTC := parsed.UTC()
	delta := referenceTime.Sub(parsedUTC)
	if delta < 0 {
		delta = 0
	}
	return parsedUTC.Format(time.RFC3339Nano), int64(delta / time.Second)
}

func clampNonNegativeInt64(ptr *int64) int64 {
	if ptr == nil || *ptr < 0 {
		return 0
	}
	return *ptr
}

func clampCountToTotal(count, total int64) int64 {
	if count <= 0 || total <= 0 {
		return 0
	}
	if count > total {
		return total
	}
	return count
}

// computeSafeRate 计算 [0, 1] 范围内的有限比率；分母为 0 时安全返回 0，避免 NaN/Inf。
func computeSafeRate(numerator, denominator int64) float64 {
	if denominator <= 0 || numerator <= 0 {
		return 0
	}
	if numerator >= denominator {
		return 1
	}
	rate := float64(numerator) / float64(denominator)
	if math.IsNaN(rate) || math.IsInf(rate, 0) {
		return 0
	}
	return rate
}
