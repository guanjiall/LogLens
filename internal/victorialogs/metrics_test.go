package victorialogs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFetchStorageMetrics(t *testing.T) {
	t.Run("parses allowlisted VictoriaLogs storage metrics and ignores labels", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/metrics" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/plain; version=0.0.4")
			_, _ = w.Write([]byte(`
# HELP vl_data_size_bytes Data size in bytes
# TYPE vl_data_size_bytes gauge
vl_data_size_bytes{type="storage/partitions",path="/internal/secret/path"} 1.5e+08
vl_data_size_bytes{type="storage/indexdb"} 50000000
vm_data_size_bytes{type="storage/legacy"} 999999999
vl_free_disk_space_bytes{path="/internal/secret/path"} 4294967296
go_memstats_alloc_bytes 12345678
vl_secret_internal_token{token="super-secret-token"} 1
`))
		}))
		defer ts.Close()

		client := NewClient(Options{
			BaseURL:              ts.URL,
			QueryTimeout:         2 * time.Second,
			MaxConcurrentQueries: 4,
		})

		metrics, err := client.FetchStorageMetrics(context.Background())
		if err != nil {
			t.Fatalf("FetchStorageMetrics() unexpected error: %v", err)
		}
		if !metrics.HasDataSize {
			t.Fatal("expected HasDataSize = true")
		}
		// 仅累加优先级最高的 vl_data_size_bytes（150,000,000 + 50,000,000），不与 vm_data_size_bytes 重复叠加
		if metrics.DataSizeBytes != 200000000 {
			t.Errorf("DataSizeBytes = %d, want 200000000", metrics.DataSizeBytes)
		}
		if metrics.MetricName != "vl_data_size_bytes" {
			t.Errorf("MetricName = %q, want vl_data_size_bytes", metrics.MetricName)
		}
		if !metrics.HasFreeDiskSpace || metrics.FreeDiskSpaceBytes != 4294967296 {
			t.Errorf("FreeDiskSpaceBytes = %d (has=%v), want 4294967296", metrics.FreeDiskSpaceBytes, metrics.HasFreeDiskSpace)
		}
	})

	t.Run("falls back to vm_data_size_bytes when vl_data_size_bytes is absent", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("vm_data_size_bytes{type=\"storage/small\"} 1048576\nvm_data_size_bytes{type=\"storage/big\"} 2097152\n"))
		}))
		defer ts.Close()

		client := NewClient(Options{BaseURL: ts.URL})
		metrics, err := client.FetchStorageMetrics(context.Background())
		if err != nil {
			t.Fatalf("FetchStorageMetrics() unexpected error: %v", err)
		}
		if !metrics.HasDataSize || metrics.DataSizeBytes != 3145728 || metrics.MetricName != "vm_data_size_bytes" {
			t.Errorf("unexpected metrics: %+v", metrics)
		}
	})

	t.Run("maps upstream HTTP error without leaking internal URL", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "internal backend http://secret-vl:9428 failed", http.StatusServiceUnavailable)
		}))
		defer ts.Close()

		client := NewClient(Options{BaseURL: ts.URL})
		_, err := client.FetchStorageMetrics(context.Background())
		if err == nil {
			t.Fatal("expected error for 503 response")
		}
		vlErr, ok := err.(*Error)
		if !ok {
			t.Fatalf("expected *Error, got %T", err)
		}
		if vlErr.HTTPStatus() != http.StatusServiceUnavailable {
			t.Errorf("HTTPStatus() = %d, want 503", vlErr.HTTPStatus())
		}
		if strings.Contains(vlErr.Message, "secret-vl") || strings.Contains(vlErr.Message, ts.URL) {
			t.Errorf("error message leaked internal host/URL: %q", vlErr.Message)
		}
	})
}
