// 存储用量与保留策略前端单元测试：覆盖字节/百分比格式化、容量预警映射、API 封装、401 回调以及组件只读渲染验证

import { afterEach, describe, it } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { fetchStorageOverview, setUnauthorizedHandler } from '../api/client.ts';
import type { StorageOverviewResponse } from '../types/api.ts';
import {
  computeDayBarHeightPercent,
  formatBytes,
  formatSharePercent,
  formatStorageLogCount,
  formatStorageTime,
  getCapacityAlertMeta,
  getMaxDailyLogCount,
  getRetentionSourceLabel,
  getStorageSourceLabel,
  loadStorageOverview,
  STORAGE_WINDOWS,
} from './storage.ts';

const originalFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = originalFetch;
  setUnauthorizedHandler(null);
});

const sampleOverview: StorageOverviewResponse = {
  window: '14d',
  summary: {
    total_storage_bytes: 9_126_805_504, // 8.5 GiB
    storage_measured: true,
    storage_source: 'victorialogs_metrics',
    free_disk_space_bytes: 21_474_836_480,
    total_logs: 125000,
    earliest_log_time: '2026-12-17T00:15:00Z',
    latest_log_time: '2026-12-30T11:58:00Z',
    retention_period: '14d',
    retention_source: 'env',
    retention_read_only_note: '保留策略由 VictoriaLogs 服务端启动参数 -retentionPeriod 统一控制。',
  },
  capacity_alert: {
    level: 'warning',
    title: '存储容量已触发预警阈值',
    message: '当前存储使用率为 85.0%，建议在 VictoriaLogs 服务端规划 -retentionPeriod 或扩容。',
    usage_percent: 85.0,
    warn_bytes: 8_589_934_592,
    capacity_bytes: 10_737_418_240,
    guidance: '如需降低磁盘占用，请在 VictoriaLogs 服务端调整 -retentionPeriod 或扩容数据卷。',
  },
  by_service: [
    {
      service_name: 'order-service',
      log_count: 75000,
      share_percent: 60.0,
      estimated_bytes: 5_476_083_302,
    },
    {
      service_name: 'payment-service',
      log_count: 50000,
      share_percent: 40.0,
      estimated_bytes: 3_650_722_202,
    },
  ],
  by_day: [
    { date: '2026-12-29', log_count: 50000, share_percent: 40.0 },
    { date: '2026-12-30', log_count: 75000, share_percent: 60.0 },
  ],
  took_ms: 24,
  time_range: {
    start: '2026-12-16T12:00:00Z',
    end: '2026-12-30T12:00:00Z',
  },
};

describe('存储用量与保留策略格式化工具', () => {
  it('正确格式化字节数并防异常数值', () => {
    assert.equal(formatBytes(0), '0 B');
    assert.equal(formatBytes(-100), '0 B');
    assert.equal(formatBytes(Number.NaN), '0 B');
    assert.equal(formatBytes(512), '512 B');
    assert.equal(formatBytes(1024), '1.00 KB');
    assert.equal(formatBytes(15 * 1024 * 1024), '15.0 MB');
    assert.equal(formatBytes(8.5 * 1024 * 1024 * 1024), '8.50 GB');
    assert.equal(formatBytes(2 * 1024 * 1024 * 1024 * 1024), '2.00 TB');
  });

  it('正确格式化占比百分比与日志计数', () => {
    assert.equal(formatSharePercent(0), '0.0%');
    assert.equal(formatSharePercent(-5), '0.0%');
    assert.equal(formatSharePercent(Number.NaN), '0.0%');
    assert.equal(formatSharePercent(42.36), '42.4%');
    assert.equal(formatSharePercent(150), '100.0%');

    assert.equal(formatStorageLogCount(0), '0');
    assert.equal(formatStorageLogCount(-1), '0');
    assert.equal(formatStorageLogCount(125000), '125,000');
  });

  it('正确格式化时间与容量预警元数据', () => {
    assert.equal(formatStorageTime(''), '暂无数据');
    assert.equal(formatStorageTime('not-a-date'), 'not-a-date');
    assert.match(formatStorageTime('2026-12-30T11:58:00Z'), /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/);

    assert.deepEqual(getCapacityAlertMeta('healthy'), { label: '容量健康', tone: 'healthy' });
    assert.deepEqual(getCapacityAlertMeta('info'), { label: '只读提示', tone: 'info' });
    assert.deepEqual(getCapacityAlertMeta('warning'), { label: '容量预警', tone: 'warning' });
    assert.deepEqual(getCapacityAlertMeta('critical'), { label: '容量告急', tone: 'critical' });

    assert.equal(getStorageSourceLabel('victorialogs_metrics', true), 'VictoriaLogs 实测');
    assert.equal(getStorageSourceLabel('estimated', false), '基于日志条数估算');
    assert.equal(getRetentionSourceLabel('env'), '服务端环境变量配置');
    assert.equal(getRetentionSourceLabel('default'), '系统默认参考值');
  });

  it('支持标准时间窗口与按天柱状图高度计算', () => {
    assert.deepEqual(
      STORAGE_WINDOWS.map((w) => w.value),
      ['7d', '14d', '30d'],
    );
    assert.equal(getMaxDailyLogCount(sampleOverview.by_day), 75000);
    assert.equal(getMaxDailyLogCount([]), 0);
    assert.equal(computeDayBarHeightPercent(0, 100), 0);
    assert.equal(computeDayBarHeightPercent(1, 1000), 4);
    assert.equal(computeDayBarHeightPercent(75000, 75000), 100);
  });
});

describe('存储用量只读 API 调用封装', () => {
  it('成功调用 GET /api/storage/overview 并传递 window 参数', async () => {
    let capturedURL = '';
    let capturedMethod = '';
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      capturedURL = String(input);
      capturedMethod = init?.method || 'GET';
      return new Response(JSON.stringify(sampleOverview), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }) as typeof fetch;

    const result = await loadStorageOverview('30d', fetchStorageOverview);
    assert.equal(result.ok, true);
    if (result.ok) {
      assert.equal(result.data.summary.retention_period, '14d');
      assert.equal(result.data.by_service.length, 2);
      assert.equal(result.data.capacity_alert.level, 'warning');
    }
    assert.equal(capturedMethod, 'GET');
    assert.equal(capturedURL, '/api/storage/overview?window=30d');
  });

  it('401 响应触发全局未认证回调并返回 unauthorized=true', async () => {
    let unauthorizedTriggered = false;
    setUnauthorizedHandler(() => {
      unauthorizedTriggered = true;
    });
    globalThis.fetch = (async () =>
      new Response(JSON.stringify({ code: 'unauthorized', error: '未登录' }), {
        status: 401,
        headers: { 'Content-Type': 'application/json' },
      })) as typeof fetch;

    const result = await loadStorageOverview('14d', fetchStorageOverview);
    assert.equal(result.ok, false);
    if (!result.ok) {
      assert.equal(result.status, 401);
      assert.equal(result.unauthorized, true);
    }
    assert.equal(unauthorizedTriggered, true);
  });

  it('503 上游错误返回友好错误提示', async () => {
    globalThis.fetch = (async () =>
      new Response(JSON.stringify({ code: 'victorialogs_unavailable', error: 'VictoriaLogs service is unavailable' }), {
        status: 503,
        headers: { 'Content-Type': 'application/json' },
      })) as typeof fetch;

    const result = await loadStorageOverview('7d', fetchStorageOverview);
    assert.equal(result.ok, false);
    if (!result.ok) {
      assert.equal(result.status, 503);
      assert.equal(result.unauthorized, false);
      assert.match(result.error, /暂不可用|不可用/);
    }
  });
});

describe('StorageRetentionDrawer 严格只读与关键区块校验', () => {
  it('包含汇总卡、服务占比、按天趋势、保留说明及空态/错误态，且不包含任何写操作按钮', () => {
    const dir = path.dirname(fileURLToPath(import.meta.url));
    const drawerPath = path.resolve(dir, '../components/StorageRetentionDrawer.tsx');
    const source = fs.readFileSync(drawerPath, 'utf-8');

    // 验证关键只读展示区块均已实现
    assert.match(source, /总存储占用/);
    assert.match(source, /窗口内日志总量/);
    assert.match(source, /当前保留策略/);
    assert.match(source, /最早 \/ 最新日志时间/);
    assert.match(source, /按服务日志占比/);
    assert.match(source, /按天日志量趋势/);
    assert.match(source, /保留策略说明（只读）/);
    assert.match(source, /-retentionPeriod/);
    assert.match(source, /导入历史日志前请先确认保留期/);

    // 严格校验不包含删除、清理或修改保留期的按钮与写操作请求
    const buttonMatches = source.match(/<button[\s\S]*?<\/button>/g) ?? [];
    assert.ok(buttonMatches.length > 0, 'expected read-only navigation/refresh buttons');
    for (const btn of buttonMatches) {
      assert.doesNotMatch(btn, /删除|清理|清空|修改保留|保存保留/);
    }
    assert.doesNotMatch(source, /method:\s*['"](POST|PUT|PATCH|DELETE)['"]/i);
  });
});
