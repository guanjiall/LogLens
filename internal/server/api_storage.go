package server

import (
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/guanjiall/LogLens/internal/logsql"
	"github.com/guanjiall/LogLens/internal/victorialogs"
)

const (
	// 当 VictoriaLogs /metrics 不可用或未暴露存储指标时，按每条规范日志估算的平均存储占用（字节）。
	estimatedAvgBytesPerLog int64 = 512

	// 存储容量预警状态常量。
	StorageAlertLevelHealthy  = "healthy"
	StorageAlertLevelInfo     = "info"
	StorageAlertLevelWarning  = "warning"
	StorageAlertLevelCritical = "critical"

	// 存储数据来源常量。
	StorageSourceMetrics   = "victorialogs_metrics"
	StorageSourceEstimated = "estimated"

	// 保留策略只读说明文案。
	storageRetentionReadOnlyNote = "保留策略由 VictoriaLogs 服务端启动参数 -retentionPeriod 统一控制，LogLens 仅提供只读查看，不提供删除日志或修改保留期操作。"
	storageCapacityGuidance      = "如需降低磁盘占用或延长保留周期，请在 VictoriaLogs 服务端调整 -retentionPeriod 参数，或为存储卷扩容后重启服务。"
)

// StorageOverviewSummary 表示存储用量与保留策略的核心汇总指标。
type StorageOverviewSummary struct {
	TotalStorageBytes     int64  `json:"total_storage_bytes"`
	StorageMeasured       bool   `json:"storage_measured"`
	StorageSource         string `json:"storage_source"`
	FreeDiskSpaceBytes    *int64 `json:"free_disk_space_bytes,omitempty"`
	TotalLogs             int64  `json:"total_logs"`
	EarliestLogTime       string `json:"earliest_log_time"`
	LatestLogTime         string `json:"latest_log_time"`
	RetentionPeriod       string `json:"retention_period"`
	RetentionSource       string `json:"retention_source"`
	RetentionReadOnlyNote string `json:"retention_read_only_note"`
}

// StorageServiceItem 表示单个服务在所选时间窗口内的日志条数、占比及归因存储字节数。
type StorageServiceItem struct {
	ServiceName    string  `json:"service_name"`
	LogCount       int64   `json:"log_count"`
	SharePercent   float64 `json:"share_percent"`
	EstimatedBytes int64   `json:"estimated_bytes"`
}

// StorageDayItem 表示按天聚合的日志条数与占比趋势项。
type StorageDayItem struct {
	Date         string  `json:"date"`
	LogCount     int64   `json:"log_count"`
	SharePercent float64 `json:"share_percent"`
}

// StorageCapacityAlert 表示仅用于只读提示的容量预警信息（不触发任何删除或清理操作）。
type StorageCapacityAlert struct {
	Level         string   `json:"level"`
	Title         string   `json:"title"`
	Message       string   `json:"message"`
	UsagePercent  *float64 `json:"usage_percent,omitempty"`
	WarnBytes     int64    `json:"warn_bytes"`
	CapacityBytes int64    `json:"capacity_bytes"`
	Guidance      string   `json:"guidance"`
}

// StorageOverviewResponse 定义 GET /api/storage/overview 接口的只读 JSON 响应体。
// ByService 与 ByDay 始终序列化为非 nil 的 JSON 数组（[]），绝不返回 null，且绝不包含任何 VictoriaLogs 内部 URL、主机名或凭证。
type StorageOverviewResponse struct {
	Window        string                 `json:"window"`
	Summary       StorageOverviewSummary `json:"summary"`
	CapacityAlert StorageCapacityAlert   `json:"capacity_alert"`
	ByService     []StorageServiceItem   `json:"by_service"`
	ByDay         []StorageDayItem       `json:"by_day"`
	TookMS        int64                  `json:"took_ms"`
	TimeRange     TimeRangeMetadata      `json:"time_range"`
}

// handleStorageOverview 处理 GET /api/storage/overview 只读请求。
// 要求已登录（viewer 或 admin 均可访问），绝不提供任何日志删除、存储清理或修改保留期的写操作。
func (a *apiHandler) handleStorageOverview(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	if _, ok := authenticatedUserFromContext(r.Context()); !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录状态已失效")
		return
	}

	window, start, end, err := logsql.ResolveStorageWindow(r.URL.Query().Get("window"), a.now())
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	boundsQuery, err := logsql.BuildStorageTimeBoundsQuery(start, end)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	byServiceQuery, err := logsql.BuildStorageByServiceQuery(start, end)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	byDayQuery, err := logsql.BuildStorageByDayQuery(start, end)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	// 并行执行 3 个只读 LogsQL 统计查询与 1 个只读 /metrics 探测。
	// 其中 /metrics 失败或缺失指标时优雅降级，不阻断接口返回。
	var (
		boundsRows    []map[string]any
		boundsErr     error
		byServiceRows []map[string]any
		byServiceErr  error
		byDayRows     []map[string]any
		byDayErr      error
		vlMetrics     victorialogs.StorageMetrics
		metricsErr    error
	)

	var wg sync.WaitGroup
	wg.Add(4)

	go func() {
		defer wg.Done()
		boundsRows, boundsErr = a.vl.StatsQuery(r.Context(), boundsQuery)
	}()
	go func() {
		defer wg.Done()
		byServiceRows, byServiceErr = a.vl.StatsQuery(r.Context(), byServiceQuery)
	}()
	go func() {
		defer wg.Done()
		byDayRows, byDayErr = a.vl.StatsQuery(r.Context(), byDayQuery)
	}()
	go func() {
		defer wg.Done()
		vlMetrics, metricsErr = a.vl.FetchStorageMetrics(r.Context())
	}()

	wg.Wait()

	// 核心日志统计查询发生上游故障时，按统一规范映射为 503/504/429/400。
	for _, queryErr := range []error{boundsErr, byServiceErr, byDayErr} {
		if queryErr != nil {
			status, code, msg := mapVictoriaLogsError(queryErr)
			writeAPIError(w, status, code, msg)
			return
		}
	}

	totalLogs, earliestTime, latestTime := parseStorageTimeBounds(boundsRows)
	byService := buildStorageServiceItems(byServiceRows, totalLogs, 0)
	byDay := buildStorageDayItems(byDayRows, totalLogs)

	// 若 time_bounds 返回 0 但服务/按天统计有记录（极少数兼容场景），自动回填总量避免占比异常。
	if totalLogs == 0 && len(byService) > 0 {
		for _, item := range byService {
			totalLogs += item.LogCount
		}
		byService = buildStorageServiceItems(byServiceRows, totalLogs, 0)
		byDay = buildStorageDayItems(byDayRows, totalLogs)
	}

	// 确定总存储占用字节数与数据来源（优先采用 VictoriaLogs /metrics 实测值，失败时优雅降级为估算值）。
	var (
		totalStorageBytes int64
		storageMeasured   bool
		storageSource     string
		freeDiskPtr       *int64
	)
	if metricsErr == nil && vlMetrics.HasDataSize {
		totalStorageBytes = vlMetrics.DataSizeBytes
		storageMeasured = true
		storageSource = StorageSourceMetrics
		if vlMetrics.HasFreeDiskSpace {
			freeVal := vlMetrics.FreeDiskSpaceBytes
			freeDiskPtr = &freeVal
		}
	} else {
		if metricsErr != nil {
			a.logger.Debug("VictoriaLogs /metrics unavailable, falling back to estimated storage bytes")
		}
		totalStorageBytes = totalLogs * estimatedAvgBytesPerLog
		storageMeasured = false
		storageSource = StorageSourceEstimated
	}

	// 根据最终总存储占用为各服务计算按日志量占比归因的估算字节数。
	if totalStorageBytes > 0 && totalLogs > 0 {
		byService = buildStorageServiceItems(byServiceRows, totalLogs, totalStorageBytes)
	}

	capacityAlert := evaluateStorageCapacityAlert(
		totalStorageBytes,
		storageMeasured,
		a.storageWarnBytes,
		a.storageCapacityBytes,
	)

	writeJSON(w, http.StatusOK, StorageOverviewResponse{
		Window: window,
		Summary: StorageOverviewSummary{
			TotalStorageBytes:     totalStorageBytes,
			StorageMeasured:       storageMeasured,
			StorageSource:         storageSource,
			FreeDiskSpaceBytes:    freeDiskPtr,
			TotalLogs:             totalLogs,
			EarliestLogTime:       earliestTime,
			LatestLogTime:         latestTime,
			RetentionPeriod:       a.retentionPeriod,
			RetentionSource:       a.retentionSource,
			RetentionReadOnlyNote: storageRetentionReadOnlyNote,
		},
		CapacityAlert: capacityAlert,
		ByService:     byService,
		ByDay:         byDay,
		TookMS:        time.Since(startedAt).Milliseconds(),
		TimeRange: TimeRangeMetadata{
			Start: start.UTC().Format(time.RFC3339Nano),
			End:   end.UTC().Format(time.RFC3339Nano),
		},
	})
}

// parseStorageTimeBounds 从时间范围聚合结果中提取总日志数与规范化 UTC 最早/最新日志时间。
func parseStorageTimeBounds(rows []map[string]any) (int64, string, string) {
	if len(rows) == 0 {
		return 0, "", ""
	}
	row := rows[0]
	totalLogs := clampNonNegativeInt64(asInt64Ptr(row["total_logs"]))
	earliest := normalizeStorageTimestamp(asString(row["earliest_log_time"]))
	latest := normalizeStorageTimestamp(asString(row["latest_log_time"]))
	if totalLogs == 0 {
		return 0, "", ""
	}
	return totalLogs, earliest, latest
}

// buildStorageServiceItems 聚合按服务维度的日志条数、占比百分比与归因存储字节数，按日志量降序排列。
func buildStorageServiceItems(rows []map[string]any, totalLogs int64, totalStorageBytes int64) []StorageServiceItem {
	counts := make(map[string]int64, len(rows))
	var sumLogs int64

	for _, row := range rows {
		cnt := clampNonNegativeInt64(asInt64Ptr(row["log_count"]))
		if cnt <= 0 {
			continue
		}
		serviceName := strings.TrimSpace(asString(row[logsql.FieldService]))
		if serviceName == "" {
			serviceName = "(未标记服务)"
		}
		counts[serviceName] += cnt
		sumLogs += cnt
	}

	denom := totalLogs
	if denom <= 0 {
		denom = sumLogs
	}

	items := make([]StorageServiceItem, 0, len(counts))
	for name, cnt := range counts {
		share := computeSafePercent(cnt, denom)
		var estBytes int64
		if totalStorageBytes > 0 && denom > 0 {
			estBytes = int64(math.Round(float64(totalStorageBytes) * (float64(cnt) / float64(denom))))
		}
		items = append(items, StorageServiceItem{
			ServiceName:    name,
			LogCount:       cnt,
			SharePercent:   share,
			EstimatedBytes: estBytes,
		})
	}

	// 按日志条数降序排列，条数相同时按服务名字典序升序排列，保证结果确定性。
	sort.Slice(items, func(i, j int) bool {
		if items[i].LogCount != items[j].LogCount {
			return items[i].LogCount > items[j].LogCount
		}
		return strings.Compare(items[i].ServiceName, items[j].ServiceName) < 0
	})

	return items
}

// buildStorageDayItems 聚合按天维度的日志条数与占比趋势，按 UTC 日期（YYYY-MM-DD）升序排列。
func buildStorageDayItems(rows []map[string]any, totalLogs int64) []StorageDayItem {
	byDate := make(map[string]int64, len(rows))
	var sumLogs int64

	for _, row := range rows {
		cnt := clampNonNegativeInt64(asInt64Ptr(row["log_count"]))
		if cnt <= 0 {
			continue
		}
		rawDay := strings.TrimSpace(asString(row[logsql.FieldTime]))
		if rawDay == "" {
			rawDay = strings.TrimSpace(asString(row["date"]))
		}
		dayKey := normalizeStorageDay(rawDay)
		if dayKey == "" {
			continue
		}
		byDate[dayKey] += cnt
		sumLogs += cnt
	}

	denom := totalLogs
	if denom <= 0 {
		denom = sumLogs
	}

	dates := make([]string, 0, len(byDate))
	for d := range byDate {
		dates = append(dates, d)
	}
	sort.Strings(dates)

	items := make([]StorageDayItem, 0, len(dates))
	for _, d := range dates {
		cnt := byDate[d]
		items = append(items, StorageDayItem{
			Date:         d,
			LogCount:     cnt,
			SharePercent: computeSafePercent(cnt, denom),
		})
	}
	return items
}

// evaluateStorageCapacityAlert 根据当前存储占用、实测标志及预警/上限阈值计算只读容量预警级别与中文指引。
func evaluateStorageCapacityAlert(
	totalStorageBytes int64,
	storageMeasured bool,
	warnBytes int64,
	capacityBytes int64,
) StorageCapacityAlert {
	alert := StorageCapacityAlert{
		Level:         StorageAlertLevelHealthy,
		WarnBytes:     warnBytes,
		CapacityBytes: capacityBytes,
		Guidance:      storageCapacityGuidance,
	}

	var usagePct float64
	hasUsagePct := false
	if capacityBytes > 0 {
		rawPct := (float64(totalStorageBytes) / float64(capacityBytes)) * 100
		if !math.IsNaN(rawPct) && !math.IsInf(rawPct, 0) && rawPct >= 0 {
			usagePct = math.Round(rawPct*100) / 100
			hasUsagePct = true
			pctCopy := usagePct
			alert.UsagePercent = &pctCopy
		}
	}

	sourceSuffix := ""
	if !storageMeasured {
		sourceSuffix = "（当前为基于日志条数的估算值，未获取到 VictoriaLogs 实测磁盘指标）"
	}

	// 严重告警：已达到或超过容量上限，或使用率 >= 95%。
	if capacityBytes > 0 && (totalStorageBytes >= capacityBytes || (hasUsagePct && usagePct >= 95)) {
		alert.Level = StorageAlertLevelCritical
		alert.Title = "存储容量已接近或达到上限"
		alert.Message = fmt.Sprintf(
			"当前存储使用率已达 %.1f%%%s，请尽快在 VictoriaLogs 服务端调小 -retentionPeriod 或扩容数据卷。",
			usagePct,
			sourceSuffix,
		)
		return alert
	}

	// 预警：达到自定义预警阈值，或容量使用率 >= 80%。
	if (warnBytes > 0 && totalStorageBytes >= warnBytes) || (hasUsagePct && usagePct >= 80) {
		alert.Level = StorageAlertLevelWarning
		alert.Title = "存储容量已触发预警阈值"
		if hasUsagePct {
			alert.Message = fmt.Sprintf(
				"当前存储使用率为 %.1f%%%s，建议评估日志写入增速并在 VictoriaLogs 服务端规划 -retentionPeriod 或扩容。",
				usagePct,
				sourceSuffix,
			)
		} else {
			alert.Message = fmt.Sprintf(
				"当前存储占用已达到预设预警阈值%s，建议在 VictoriaLogs 服务端规划 -retentionPeriod 或扩容。",
				sourceSuffix,
			)
		}
		return alert
	}

	// 信息提示：未获取到实测指标，或未配置任何容量/预警阈值。
	if !storageMeasured {
		alert.Level = StorageAlertLevelInfo
		alert.Title = "当前展示为估算存储占用"
		alert.Message = "未能读取 VictoriaLogs /metrics 存储字节指标，已自动降级为基于日志条数的估算值。"
		return alert
	}
	if warnBytes <= 0 && capacityBytes <= 0 {
		alert.Level = StorageAlertLevelInfo
		alert.Title = "未配置容量预警阈值"
		alert.Message = "当前仅展示只读存储统计；如需容量预警，可在服务端环境变量配置 LOGLENS_STORAGE_WARN_BYTES 与 LOGLENS_STORAGE_CAPACITY_BYTES。"
		return alert
	}

	// 健康状态。
	alert.Level = StorageAlertLevelHealthy
	alert.Title = "存储容量处于健康范围"
	if hasUsagePct {
		alert.Message = fmt.Sprintf("当前存储使用率为 %.1f%%，处于安全阈值以内。", usagePct)
	} else {
		alert.Message = "当前存储占用低于预警阈值，系统运行平稳。"
	}
	return alert
}

// computeSafePercent 计算 [0, 100] 范围内保留两位小数的安全百分比，分母为 0 时返回 0。
func computeSafePercent(part, total int64) float64 {
	if total <= 0 || part <= 0 {
		return 0
	}
	pct := (float64(part) / float64(total)) * 100
	if math.IsNaN(pct) || math.IsInf(pct, 0) {
		return 0
	}
	if pct > 100 {
		pct = 100
	}
	return math.Round(pct*100) / 100
}

// normalizeStorageTimestamp 将 VictoriaLogs 返回的时间戳标准化为 UTC RFC3339Nano 格式。
func normalizeStorageTimestamp(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "0" || trimmed == "NaN" {
		return ""
	}
	if parsed, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return parsed.UTC().Format(time.RFC3339Nano)
	}
	if parsed, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return parsed.UTC().Format(time.RFC3339Nano)
	}
	return trimmed
}

// normalizeStorageDay 将按天聚合桶的时间戳或日期字符串标准化为 YYYY-MM-DD（UTC）。
func normalizeStorageDay(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if parsed, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return parsed.UTC().Format("2006-01-02")
	}
	if parsed, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return parsed.UTC().Format("2006-01-02")
	}
	if parsed, err := time.Parse("2006-01-02", trimmed); err == nil {
		return parsed.UTC().Format("2006-01-02")
	}
	if len(trimmed) >= 10 {
		if parsed, err := time.Parse("2006-01-02", trimmed[:10]); err == nil {
			return parsed.UTC().Format("2006-01-02")
		}
	}
	return ""
}
