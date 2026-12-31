// 采集健康与数据质量前端单元测试：覆盖比率格式化、相对时间、健康状态映射、服务下钻与 API 交互

import { afterEach, describe, it } from 'node:test';
import assert from 'node:assert/strict';

import { fetchDataQuality, setUnauthorizedHandler } from '../api/client.ts';
import type { DataQualityResponse, DataQualityServiceItem } from '../types/api.ts';
import { createDefaultFilterState } from './filters.ts';
import {
  applyServiceHealthDrilldown,
  buildDataQualityRequest,
  DATA_QUALITY_PRESETS,
  formatDataQualityRate,
  formatExactLogTime,
  formatHealthReason,
  formatRelativeLogTime,
  getHealthStatusMeta,
  getRateSeverityTone,
  loadDataQuality,
} from './dataQuality.ts';

const originalFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = originalFetch;
  setUnauthorizedHandler(null);
});

const sampleServiceItem: DataQualityServiceItem = {
  'service.name': 'payment-service',
  'deployment.environment.name': 'prod',
  health_status: 'warning',
  health_reasons: ['high_error_rate', 'missing_controller'],
  last_log_time: '2026-06-15T11:55:00Z',
  seconds_since_last_log: 300,
  total_logs: 100,
  error_logs: 12,
  error_rate: 0.12,
  missing_controller_count: 25,
  missing_controller_rate: 0.25,
  missing_trace_id_count: 3,
  missing_trace_id_rate: 0.03,
};

const sampleResponse: DataQualityResponse = {
  summary: {
    active_services: 2,
    healthy_services: 1,
    warning_services: 1,
    stale_services: 0,
    total_logs: 300,
    error_logs: 14,
    error_rate: 14 / 300,
    missing_controller_count: 30,
    missing_controller_rate: 0.1,
    missing_trace_id_count: 5,
    missing_trace_id_rate: 5 / 300,
  },
  items: [sampleServiceItem],
  took_ms: 18,
  time_range: {
    start: '2026-06-14T12:00:00Z',
    end: '2026-06-15T12:00:00Z',
  },
};

describe('采集健康与数据质量格式化与状态映射', () => {
  it('支持标准时间预设并构造干净的请求体', () => {
    assert.deepEqual(
      DATA_QUALITY_PRESETS.map((p) => p.value),
      ['15m', '1h', '6h', '24h', '3d', '7d'],
    );
    assert.deepEqual(buildDataQualityRequest('24h'), { preset: '24h' });
    assert.deepEqual(buildDataQualityRequest('6h', ' prod ', ' order-service '), {
      preset: '6h',
      env: 'prod',
      service: 'order-service',
    });
  });

  it('安全格式化比率并处理 0、NaN 与越界值', () => {
    assert.equal(formatDataQualityRate(0), '0.0%');
    assert.equal(formatDataQualityRate(0.125), '12.5%');
    assert.equal(formatDataQualityRate(1), '100.0%');
    assert.equal(formatDataQualityRate(1.5), '100.0%');
    assert.equal(formatDataQualityRate(-0.2), '0.0%');
    assert.equal(formatDataQualityRate(Number.NaN), '0.0%');

    assert.equal(getRateSeverityTone(0.01, 0.05), 'ok');
    assert.equal(getRateSeverityTone(0.06, 0.05), 'warn');
    assert.equal(getRateSeverityTone(0.15, 0.05), 'err');
  });

  it('格式化相对日志时间、精确时间与健康状态/原因文案', () => {
    const now = new Date('2026-06-15T12:00:00Z');
    assert.equal(formatRelativeLogTime('2026-06-15T11:59:30Z', 30, now), '刚刚');
    assert.equal(formatRelativeLogTime('2026-06-15T11:55:00Z', 300, now), '5 分钟前');
    assert.equal(formatRelativeLogTime('2026-06-15T09:00:00Z', 10800, now), '3 小时前');
    assert.equal(formatRelativeLogTime('2026-06-13T12:00:00Z', 172800, now), '2 天前');
    assert.equal(formatRelativeLogTime('', -1, now), '无日志记录');

    assert.equal(formatExactLogTime(''), '-');
    assert.match(formatExactLogTime('2026-06-15T11:55:00Z'), /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/);

    assert.deepEqual(getHealthStatusMeta('healthy'), { label: '正常', tone: 'healthy' });
    assert.deepEqual(getHealthStatusMeta('warning'), { label: '告警', tone: 'warning' });
    assert.deepEqual(getHealthStatusMeta('stale'), { label: '静默', tone: 'stale' });

    assert.equal(formatHealthReason('stale_logs'), '超过 1 小时无新日志');
    assert.equal(formatHealthReason('high_error_rate'), 'ERROR 率 >= 5%');
    assert.equal(formatHealthReason('missing_controller'), 'app.controller 缺失率 >= 20%');
    assert.equal(formatHealthReason('missing_trace_id'), 'trace_id 缺失率 >= 20%');
  });
});

describe('采集健康服务下钻与 API 调用', () => {
  it('点击服务行时重置细粒度条件并按目标服务与环境更新主检索筛选状态', () => {
    const fixedNow = new Date('2026-06-15T12:00:00.000Z');
    const prev = {
      ...createDefaultFilterState(fixedNow),
      controller: 'OldController',
      method: 'oldMethod',
      level: 'ERROR' as const,
      keyword: 'timeout',
    };

    const next = applyServiceHealthDrilldown(prev, sampleServiceItem, '6h', fixedNow);
    assert.equal(next.preset, '6h');
    assert.equal(next.start, '2026-06-15T06:00:00.000Z');
    assert.equal(next.end, '2026-06-15T12:00:00.000Z');
    assert.equal(next.service, 'payment-service');
    assert.equal(next.env, 'prod');
    assert.equal(next.controller, '');
    assert.equal(next.method, '');
    assert.equal(next.level, '');
    assert.equal(next.keyword, '');
    assert.equal(next.bucketFilter, null);
  });

  it('发送 POST /api/analytics/data-quality 请求并解析返回指标', async () => {
    let capturedURL = '';
    let capturedMethod = '';
    let capturedBody = '';
    globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
      capturedURL = String(input);
      capturedMethod = init?.method || '';
      capturedBody = typeof init?.body === 'string' ? init.body : '';
      return new Response(JSON.stringify(sampleResponse), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }) as typeof fetch;

    const result = await loadDataQuality(buildDataQualityRequest('24h', 'prod'));
    assert.equal(capturedURL, '/api/analytics/data-quality');
    assert.equal(capturedMethod, 'POST');
    assert.deepEqual(JSON.parse(capturedBody), { preset: '24h', env: 'prod' });
    assert.equal(result.ok, true);
    if (result.ok) {
      assert.equal(result.data.summary.active_services, 2);
      assert.equal(result.data.items.length, 1);
      assert.equal(result.data.items[0]['service.name'], 'payment-service');
    }
  });

  it('401 未认证响应触发全局登出回调并标记 unauthorized', async () => {
    let unauthCalls = 0;
    setUnauthorizedHandler(() => {
      unauthCalls += 1;
    });
    globalThis.fetch = (async () =>
      new Response(JSON.stringify({ code: 'unauthorized', error: '登录状态已失效' }), {
        status: 401,
        headers: { 'Content-Type': 'application/json' },
      })) as typeof fetch;

    const res = await loadDataQuality({ preset: '24h' }, fetchDataQuality);
    assert.equal(res.ok, false);
    if (!res.ok) {
      assert.equal(res.status, 401);
      assert.equal(res.unauthorized, true);
    }
    assert.equal(unauthCalls, 1);
  });
});
