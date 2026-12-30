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
	maxScannerLineBytes         = 4 * 1024 * 1024 // 4 MiB for long stacktraces / HTTP bodies
	maxErrorBodyBytes           = 2048
)

// Options configures a VictoriaLogs HTTP client.
type Options struct {
	BaseURL              string
	QueryTimeout         time.Duration
	MaxConcurrentQueries int
	HTTPClient           *http.Client
}

// FacetValue represents a distinct field value and its hit count returned by VictoriaLogs.
type FacetValue struct {
	Value string `json:"value"`
	Hits  int64  `json:"hits"`
}

// Client communicates with an internal-only VictoriaLogs instance over HTTP.
type Client struct {
	baseURL      string
	httpClient   *http.Client
	queryTimeout time.Duration
	sem          chan struct{}
}

// NewClient constructs a VictoriaLogs HTTP client with safe timeout and concurrency defaults.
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

// Query executes a LogsQL query against /select/logsql/query and parses the NDJSON response.
// An empty response returns an empty non-nil slice and no error.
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

// Count executes a LogsQL count stats query (e.g. `<filter> | stats count() as total`)
// and returns the integer total.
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

// FieldValues queries /select/logsql/field_values for distinct values of fieldName
// matching filterQuery. Returns an empty non-nil slice when no values match.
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

func (c *Client) doFormPost(ctx context.Context, endpointPath string, form url.Values) ([]byte, error) {
	if c.baseURL == "" {
		return nil, &Error{
			Kind:    KindUnavailable,
			Message: "VictoriaLogs base URL is not configured",
		}
	}

	// Enforce max concurrent queries via non-blocking semaphore.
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
