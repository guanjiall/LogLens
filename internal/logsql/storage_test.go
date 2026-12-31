package logsql

import (
	"strings"
	"testing"
	"time"
)

func TestResolveStorageWindow(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name     string
		raw      string
		wantWin  string
		wantDays int
		wantErr  bool
	}{
		{name: "空值默认 14d", raw: "", wantWin: "14d", wantDays: 14},
		{name: "7d 窗口", raw: "7d", wantWin: "7d", wantDays: 7},
		{name: "大写 14D 归一化", raw: " 14D ", wantWin: "14d", wantDays: 14},
		{name: "最大上限 30d", raw: "30d", wantWin: "30d", wantDays: 30},
		{name: "超过上限 31d 拒绝", raw: "31d", wantErr: true},
		{name: "超过上限 90d 拒绝", raw: "90d", wantErr: true},
		{name: "非法注入字符拒绝", raw: "7d | delete", wantErr: true},
		{name: "非法单位拒绝", raw: "24h", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			win, start, end, err := ResolveStorageWindow(tc.raw, now)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ResolveStorageWindow(%q) expected error, got nil", tc.raw)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveStorageWindow(%q) unexpected error: %v", tc.raw, err)
			}
			if win != tc.wantWin {
				t.Errorf("window = %q, want %q", win, tc.wantWin)
			}
			if !end.Equal(now) {
				t.Errorf("end = %v, want %v", end, now)
			}
			wantStart := now.Add(-time.Duration(tc.wantDays) * 24 * time.Hour)
			if !start.Equal(wantStart) {
				t.Errorf("start = %v, want %v", start, wantStart)
			}
		})
	}
}

func TestBuildStorageQueries(t *testing.T) {
	end := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	start := end.Add(-14 * 24 * time.Hour)

	boundsQ, err := BuildStorageTimeBoundsQuery(start, end)
	if err != nil {
		t.Fatalf("BuildStorageTimeBoundsQuery unexpected error: %v", err)
	}
	if !strings.Contains(boundsQ, "min(_time) as earliest_log_time") || !strings.Contains(boundsQ, "max(_time) as latest_log_time") {
		t.Errorf("unexpected time bounds query: %s", boundsQ)
	}

	byServiceQ, err := BuildStorageByServiceQuery(start, end)
	if err != nil {
		t.Fatalf("BuildStorageByServiceQuery unexpected error: %v", err)
	}
	if !strings.Contains(byServiceQ, "stats by (service.name) count() as log_count") || !strings.Contains(byServiceQ, "sort by (log_count desc)") {
		t.Errorf("unexpected by-service query: %s", byServiceQ)
	}

	byDayQ, err := BuildStorageByDayQuery(start, end)
	if err != nil {
		t.Fatalf("BuildStorageByDayQuery unexpected error: %v", err)
	}
	if !strings.Contains(byDayQ, "stats by (_time:1d) count() as log_count") || !strings.Contains(byDayQ, "sort by (_time asc)") {
		t.Errorf("unexpected by-day query: %s", byDayQ)
	}

	// 验证超过 30 天的时间跨度会被严格拒绝
	tooWideStart := end.Add(-31 * 24 * time.Hour)
	if _, err := BuildStorageByServiceQuery(tooWideStart, end); err == nil {
		t.Fatal("expected error for time range exceeding 30 days")
	}
	if _, err := BuildStorageByDayQuery(end, start); err == nil {
		t.Fatal("expected error when start >= end")
	}
}
