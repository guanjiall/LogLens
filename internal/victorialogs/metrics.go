package victorialogs

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
)

const (
	// 限制读取 VictoriaLogs /metrics 响应的最大字节数，防止异常大响应耗尽内存。
	maxMetricsBodyBytes = 4 * 1024 * 1024
)

// StorageMetrics 保存从 VictoriaLogs /metrics 白名单提取的存储与磁盘字节指标。
// 严格丢弃所有标签（如 path、host、instance）及原始指标文本，避免任何内部配置泄露。
type StorageMetrics struct {
	DataSizeBytes      int64
	FreeDiskSpaceBytes int64
	HasDataSize        bool
	HasFreeDiskSpace   bool
	MetricName         string
}

// FetchStorageMetrics 以只读方式请求 VictoriaLogs /metrics 并仅提取白名单内的存储容量指标。
// 绝不在错误消息中暴露 VictoriaLogs 内部 URL、主机名或原始指标文本。
func (c *Client) FetchStorageMetrics(ctx context.Context) (StorageMetrics, error) {
	if c.baseURL == "" {
		return StorageMetrics{}, &Error{
			Kind:    KindUnavailable,
			Message: "VictoriaLogs base URL is not configured",
		}
	}

	// 复用客户端并发查询信号量，防止 /metrics 请求绕过并发保护。
	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	default:
		return StorageMetrics{}, &Error{
			Kind:    KindTooManyRequests,
			Message: "too many concurrent log queries; please retry shortly",
		}
	}

	reqCtx, cancel := context.WithTimeout(ctx, c.queryTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, c.baseURL+"/metrics", nil)
	if err != nil {
		return StorageMetrics{}, &Error{
			Kind:    KindInvalidQuery,
			Message: "failed to construct VictoriaLogs metrics request",
		}
	}
	req.Header.Set("Accept", "text/plain; version=0.0.4, text/plain")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return StorageMetrics{}, classifyTransportError(reqCtx, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		switch resp.StatusCode {
		case http.StatusBadRequest, http.StatusUnprocessableEntity:
			return StorageMetrics{}, &Error{
				Kind:    KindInvalidQuery,
				Message: "VictoriaLogs rejected metrics request",
			}
		case http.StatusUnauthorized, http.StatusForbidden:
			return StorageMetrics{}, &Error{
				Kind:    KindForbidden,
				Message: "VictoriaLogs metrics access denied",
			}
		case http.StatusTooManyRequests:
			return StorageMetrics{}, &Error{
				Kind:    KindTooManyRequests,
				Message: "VictoriaLogs metrics rate limit exceeded",
			}
		case http.StatusGatewayTimeout, http.StatusRequestTimeout:
			return StorageMetrics{}, &Error{
				Kind:    KindTimeout,
				Message: "VictoriaLogs metrics request timed out",
			}
		default:
			return StorageMetrics{}, &Error{
				Kind:    KindUnavailable,
				Message: "VictoriaLogs metrics endpoint is unavailable",
			}
		}
	}

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxMetricsBodyBytes))
	if readErr != nil {
		return StorageMetrics{}, classifyTransportError(reqCtx, readErr)
	}

	return parseStorageMetricsText(body), nil
}

// parseStorageMetricsText 解析 Prometheus 文本格式指标，仅聚合白名单内的存储字节与剩余磁盘空间指标。
func parseStorageMetricsText(body []byte) StorageMetrics {
	// 按指标名分别累计，确保按优先级选取最准确的 VictoriaLogs 数据目录占用指标，避免重复叠加。
	dataSizeSums := map[string]float64{}
	dataSizeSeen := map[string]bool{}
	freeDiskVals := map[string]float64{}
	freeDiskSeen := map[string]bool{}

	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 0, 16*1024), 512*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		name, val, ok := parsePrometheusSampleLine(line)
		if !ok || math.IsNaN(val) || math.IsInf(val, 0) || val < 0 {
			continue
		}

		switch name {
		case "vl_data_size_bytes", "vm_data_size_bytes", "vl_storage_size_bytes":
			dataSizeSums[name] += val
			dataSizeSeen[name] = true
		case "vl_free_disk_space_bytes", "vm_free_disk_space_bytes":
			// 存在多条路径指标时取最小可用空间作为保守值，绝不保留路径标签。
			if !freeDiskSeen[name] || val < freeDiskVals[name] {
				freeDiskVals[name] = val
				freeDiskSeen[name] = true
			}
		}
	}

	var result StorageMetrics
	for _, candidate := range []string{"vl_data_size_bytes", "vm_data_size_bytes", "vl_storage_size_bytes"} {
		if dataSizeSeen[candidate] {
			result.DataSizeBytes = safeFloatToInt64(dataSizeSums[candidate])
			result.HasDataSize = true
			result.MetricName = candidate
			break
		}
	}

	for _, candidate := range []string{"vl_free_disk_space_bytes", "vm_free_disk_space_bytes"} {
		if freeDiskSeen[candidate] {
			result.FreeDiskSpaceBytes = safeFloatToInt64(freeDiskVals[candidate])
			result.HasFreeDiskSpace = true
			break
		}
	}

	return result
}

// parsePrometheusSampleLine 从单行 Prometheus 指标样本中提取指标名与数值，自动跳过标签花括号内容。
func parsePrometheusSampleLine(line string) (string, float64, bool) {
	// 定位指标名结束位置（空格、制表符或左花括号）。
	idx := 0
	for idx < len(line) {
		ch := line[idx]
		if ch == '{' || ch == ' ' || ch == '\t' {
			break
		}
		idx++
	}
	if idx == 0 || idx >= len(line) {
		return "", 0, false
	}
	metricName := line[:idx]
	rest := line[idx:]

	// 若包含标签集合 `{...}`，安全跳过（兼容带转义引号的标签值）。
	if strings.HasPrefix(rest, "{") {
		inQuotes := false
		escaped := false
		closedAt := -1
		for i := 1; i < len(rest); i++ {
			ch := rest[i]
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' && inQuotes {
				escaped = true
				continue
			}
			if ch == '"' {
				inQuotes = !inQuotes
				continue
			}
			if ch == '}' && !inQuotes {
				closedAt = i
				break
			}
		}
		if closedAt < 0 {
			return "", 0, false
		}
		rest = rest[closedAt+1:]
	}

	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return "", 0, false
	}
	val, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return "", 0, false
	}
	return metricName, val, true
}

func safeFloatToInt64(v float64) int64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0
	}
	if v >= float64(math.MaxInt64) {
		return math.MaxInt64
	}
	return int64(math.Round(v))
}
