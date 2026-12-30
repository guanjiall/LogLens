package seed

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client ingests JSON-line logs into VictoriaLogs.
type Client struct {
	BaseURL    string
	HTTPClient *http.Client
	BatchSize  int
}

// NewClient creates a VictoriaLogs ingestion client.
func NewClient(baseURL string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		HTTPClient: &http.Client{
			Timeout: 15 * time.Second,
		},
		BatchSize: 100,
	}
}

// IngestURL builds the VictoriaLogs /insert/jsonline endpoint URL with strict stream fields.
func (c *Client) IngestURL() (string, error) {
	u, err := url.Parse(c.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("invalid VictoriaLogs URL %q", c.BaseURL)
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/insert/jsonline"
	q := u.Query()
	q.Set("_stream_fields", strings.Join(StreamFields, ","))
	q.Set("_time_field", TimeField)
	q.Set("_msg_field", MsgField)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// WaitReady polls VictoriaLogs /health until it responds 200 OK or timeout expires.
func (c *Client) WaitReady(ctx context.Context, timeout time.Duration) error {
	healthURL := c.BaseURL + "/health"
	deadline := time.Now().Add(timeout)

	var lastErr error
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
		if err != nil {
			return fmt.Errorf("create health request: %w", err)
		}
		resp, err := c.HTTPClient.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil
			}
			lastErr = fmt.Errorf("health check returned status %d", resp.StatusCode)
		} else {
			lastErr = err
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("VictoriaLogs not ready at %s after %s: %w", healthURL, timeout, lastErr)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(1 * time.Second):
		}
	}
}

// Ingest encodes entries as JSON lines and sends them in batches to VictoriaLogs.
func (c *Client) Ingest(ctx context.Context, entries []LogEntry) (int, error) {
	ingestURL, err := c.IngestURL()
	if err != nil {
		return 0, err
	}

	batchSize := c.BatchSize
	if batchSize <= 0 {
		batchSize = 100
	}

	totalSent := 0
	for start := 0; start < len(entries); start += batchSize {
		end := start + batchSize
		if end > len(entries) {
			end = len(entries)
		}
		batch := entries[start:end]

		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		for _, entry := range batch {
			if err := enc.Encode(entry); err != nil {
				return totalSent, fmt.Errorf("encode log entry: %w", err)
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, ingestURL, &buf)
		if err != nil {
			return totalSent, fmt.Errorf("create ingest request: %w", err)
		}
		req.Header.Set("Content-Type", "application/stream+json")

		resp, err := c.HTTPClient.Do(req)
		if err != nil {
			return totalSent, fmt.Errorf("post batch to VictoriaLogs: %w", err)
		}
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return totalSent, fmt.Errorf("VictoriaLogs returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
		}
		totalSent += len(batch)
	}

	return totalSent, nil
}
