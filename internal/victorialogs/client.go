package victorialogs

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultQueryTimeout         = 10 * time.Second
	defaultMaxConcurrentQueries = 16
	maxScannerLineBytes         = 4 * 1024 * 1024 // 4 MiB，用于容纳较长的异常堆栈或 HTTP 报文体
	maxErrorBodyBytes           = 2048
)

// Options 用于配置 VictoriaLogs HTTP 客户端。
type Options struct {
	BaseURL              string
	QueryTimeout         time.Duration
	MaxConcurrentQueries int
	HTTPClient           *http.Client
}

// FacetValue 表示 VictoriaLogs 返回的去重字段值及其命中次数。
type FacetValue struct {
	Value string `json:"value"`
	Hits  int64  `json:"hits"`
}

// HitsSeries 表示 VictoriaLogs /select/logsql/hits 返回的单个分组序列。
type HitsSeries struct {
	Fields     map[string]string
	Timestamps []string
	Values     []int64
	Total      int64
}

// Client 通过 HTTP 与仅限内网访问的 VictoriaLogs 实例通信。
type Client struct {
	baseURL      string
	httpClient   *http.Client
	queryTimeout time.Duration
	sem          chan struct{}
}

// NewClient 构造带有安全超时和并发默认限制的 VictoriaLogs HTTP 客户端。
func NewClient(opts Options) *Client {
	timeout := opts.QueryTimeout
	if timeout <= 0 {
		timeout = defaultQueryTimeout
	}
	maxConcurrent := opts.MaxConcurrentQueries
	if maxConcurrent <= 0 {
		maxConcurrent = defaultMaxConcurrentQueries
	}

	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{
			Transport: &http.Transport{
				MaxIdleConns:        maxConcurrent * 2,
				MaxIdleConnsPerHost: maxConcurrent * 2,
				IdleConnTimeout:     60 * time.Second,
			},
		}
	}

	return &Client{
		baseURL:      strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/"),
		httpClient:   httpClient,
		queryTimeout: timeout,
		sem:          make(chan struct{}, maxConcurrent),
	}
}

// Query 针对 /select/logsql/query 执行 LogsQL 查询并解析 NDJSON 响应。
// 空响应会返回非 nil 的空切片且不报错。
func (c *Client) Query(ctx context.Context, logsqlQuery string, limit int) ([]map[string]any, error) {
	if strings.TrimSpace(logsqlQuery) == "" {
		return nil, &Error{
			Kind:    KindInvalidQuery,
			Message: "logsql query must not be empty",
		}
	}

	form := url.Values{}
	form.Set("query", logsqlQuery)
	if limit > 0 {
		form.Set("limit", strconv.Itoa(limit))
	}

	body, err := c.doFormPost(ctx, "/select/logsql/query", form)
	if err != nil {
		return nil, err
	}

	rows := make([]map[string]any, 0)
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 0, 64*1024), maxScannerLineBytes)

	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var record map[string]any
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.UseNumber()
		if err := dec.Decode(&record); err != nil {
			return nil, &Error{
				Kind:    KindUnavailable,
				Message: "failed to decode VictoriaLogs JSON line response",
				Cause:   err,
			}
		}
		if record != nil {
			rows = append(rows, record)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, &Error{
			Kind:    KindUnavailable,
			Message: "failed reading VictoriaLogs response stream",
			Cause:   err,
		}
	}

	return rows, nil
}

// Count 执行 LogsQL 计数统计查询（例如 `<filter> | stats count() as total`）
// 并返回整数形式的总条数。
func (c *Client) Count(ctx context.Context, countQuery string) (int64, error) {
	rows, err := c.Query(ctx, countQuery, 1)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	raw, ok := rows[0]["total"]
	if !ok || raw == nil {
		return 0, nil
	}
	return parseInt64(raw)
}

type fieldValuesResponse struct {
	Values []struct {
		Value string `json:"value"`
		Hits  any    `json:"hits"`
	} `json:"values"`
}

// FieldValues 调用 /select/logsql/field_values 查询满足 filterQuery 的 fieldName 去重值列表。
// 当无匹配值时返回非 nil 的空切片。
func (c *Client) FieldValues(ctx context.Context, filterQuery, fieldName string, limit int) ([]FacetValue, error) {
	if strings.TrimSpace(filterQuery) == "" || strings.TrimSpace(fieldName) == "" {
		return nil, &Error{
			Kind:    KindInvalidQuery,
			Message: "filter query and field name are required",
		}
	}

	form := url.Values{}
	form.Set("query", filterQuery)
	form.Set("field", fieldName)
	if limit > 0 {
		form.Set("limit", strconv.Itoa(limit))
	}

	body, err := c.doFormPost(ctx, "/select/logsql/field_values", form)
	if err != nil {
		return nil, err
	}

	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return []FacetValue{}, nil
	}

	var parsed fieldValuesResponse
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&parsed); err != nil {
		return nil, &Error{
			Kind:    KindUnavailable,
			Message: "failed to decode VictoriaLogs field_values response",
			Cause:   err,
		}
	}

	result := make([]FacetValue, 0, len(parsed.Values))
	for _, item := range parsed.Values {
		val := strings.TrimSpace(item.Value)
		if val == "" {
			continue
		}
		hits, _ := parseInt64(item.Hits)
		result = append(result, FacetValue{
			Value: val,
			Hits:  hits,
		})
	}
	return result, nil
}

// StatsQuery 针对 /select/logsql/query 执行 LogsQL 聚合统计查询（不额外附加 form limit 参数，
// 以免与 LogsQL stats 管道内部的 limit 冲突）。空响应会返回非 nil 的空切片。
func (c *Client) StatsQuery(ctx context.Context, statsQuery string) ([]map[string]any, error) {
	return c.Query(ctx, statsQuery, 0)
}

type hitsResponse struct {
	Hits []struct {
		Fields     map[string]string `json:"fields"`
		Timestamps []string          `json:"timestamps"`
		Values     []any             `json:"values"`
		Total      any               `json:"total"`
	} `json:"hits"`
}

// Hits 调用 VictoriaLogs /select/logsql/hits 接口按时间步长与可选分组字段统计日志命中分布。
// 当无匹配日志时返回非 nil 的空切片且不报错。
func (c *Client) Hits(ctx context.Context, filterQuery string, start, end time.Time, step string, fields []string) ([]HitsSeries, error) {
	if strings.TrimSpace(filterQuery) == "" {
		return nil, &Error{
			Kind:    KindInvalidQuery,
			Message: "filter query must not be empty",
		}
	}
	if strings.TrimSpace(step) == "" {
		return nil, &Error{
			Kind:    KindInvalidQuery,
			Message: "histogram step must not be empty",
		}
	}

	form := url.Values{}
	form.Set("query", filterQuery)
	if !start.IsZero() {
		form.Set("start", start.UTC().Format(time.RFC3339Nano))
	}
	if !end.IsZero() {
		form.Set("end", end.UTC().Format(time.RFC3339Nano))
	}
	form.Set("step", strings.TrimSpace(step))
	for _, field := range fields {
		f := strings.TrimSpace(field)
		if f != "" {
			form.Add("field", f)
		}
	}

	body, err := c.doFormPost(ctx, "/select/logsql/hits", form)
	if err != nil {
		return nil, err
	}

	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return []HitsSeries{}, nil
	}

	var parsed hitsResponse
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&parsed); err != nil {
		return nil, &Error{
			Kind:    KindUnavailable,
			Message: "failed to decode VictoriaLogs hits response",
			Cause:   err,
		}
	}

	result := make([]HitsSeries, 0, len(parsed.Hits))
	for _, item := range parsed.Hits {
		vals := make([]int64, len(item.Values))
		for i, rawVal := range item.Values {
			n, _ := parseInt64(rawVal)
			if n < 0 {
				n = 0
			}
			vals[i] = n
		}
		total, _ := parseInt64(item.Total)
		if total < 0 {
			total = 0
		}
		fieldsCopy := make(map[string]string, len(item.Fields))
		for k, v := range item.Fields {
			fieldsCopy[k] = v
		}
		result = append(result, HitsSeries{
			Fields:     fieldsCopy,
			Timestamps: item.Timestamps,
			Values:     vals,
			Total:      total,
		})
	}
	return result, nil
}

func (c *Client) doFormPost(ctx context.Context, endpointPath string, form url.Values) ([]byte, error) {
	if c.baseURL == "" {
		return nil, &Error{
			Kind:    KindUnavailable,
			Message: "VictoriaLogs base URL is not configured",
		}
	}

	// 通过非阻塞信号量强制执行最大并发查询数限制。
	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	default:
		return nil, &Error{
			Kind:    KindTooManyRequests,
			Message: "too many concurrent log queries; please retry shortly",
		}
	}

	reqCtx, cancel := context.WithTimeout(ctx, c.queryTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, c.baseURL+endpointPath, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, &Error{
			Kind:    KindInvalidQuery,
			Message: "failed to construct VictoriaLogs request",
			Cause:   err,
		}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, classifyTransportError(reqCtx, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		body, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			return nil, classifyTransportError(reqCtx, readErr)
		}
		return body, nil
	}

	errSnippet, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	msg := strings.TrimSpace(string(errSnippet))
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}

	switch resp.StatusCode {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return nil, &Error{
			Kind:    KindInvalidQuery,
			Message: fmt.Sprintf("VictoriaLogs rejected query: %s", msg),
		}
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, &Error{
			Kind:    KindForbidden,
			Message: fmt.Sprintf("VictoriaLogs access denied: %s", msg),
		}
	case http.StatusTooManyRequests:
		return nil, &Error{
			Kind:    KindTooManyRequests,
			Message: fmt.Sprintf("VictoriaLogs rate limit exceeded: %s", msg),
		}
	case http.StatusGatewayTimeout, http.StatusRequestTimeout:
		return nil, &Error{
			Kind:    KindTimeout,
			Message: fmt.Sprintf("VictoriaLogs query timed out: %s", msg),
		}
	default:
		return nil, &Error{
			Kind:    KindUnavailable,
			Message: fmt.Sprintf("VictoriaLogs returned HTTP %d: %s", resp.StatusCode, msg),
		}
	}
}

func classifyTransportError(ctx context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &Error{
			Kind:    KindTimeout,
			Message: "VictoriaLogs query timed out",
			Cause:   err,
		}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return &Error{
			Kind:    KindTimeout,
			Message: "VictoriaLogs query timed out",
			Cause:   err,
		}
	}
	return &Error{
		Kind:    KindUnavailable,
		Message: "VictoriaLogs service is unavailable",
		Cause:   err,
	}
}

func parseInt64(v any) (int64, error) {
	switch val := v.(type) {
	case int64:
		return val, nil
	case int:
		return int64(val), nil
	case float64:
		return int64(val), nil
	case json.Number:
		if i, err := val.Int64(); err == nil {
			return i, nil
		}
		f, err := val.Float64()
		return int64(f), err
	case string:
		s := strings.TrimSpace(val)
		if s == "" {
			return 0, nil
		}
		return strconv.ParseInt(s, 10, 64)
	default:
		return 0, nil
	}
}
