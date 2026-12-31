// Trace 瀑布图工具函数与 API 辅助方法单元测试

import { describe, it } from 'node:test';
import assert from 'node:assert/strict';

import { ApiError, fetchTraceWaterfall } from '../api/client.ts';
import type { TraceCompleteness, TraceWaterfallNode, TraceWaterfallResponse } from '../types/api.ts';
import {
  buildTimeAxisTicks,
  computeWaterfallBarMetrics,
  formatTraceDuration,
  getCompletenessDisplay,
  isWaterfallNodeError,
  loadTraceWaterfall,
} from './traceWaterfall.ts';

describe('Trace 瀑布图时间条偏移与宽度计算', () => {
  it('按相对偏移与耗时准确计算百分比且不溢出 100%', () => {
    const m1 = computeWaterfallBarMetrics(0, 100, 500);
    assert.equal(m1.leftPct, 0);
    assert.equal(m1.widthPct, 20);
    assert.equal(m1.isInstant, false);
    assert.equal(m1.offsetLabel, '+0 ms');
    assert.equal(m1.durationLabel, '100 ms');

    const m2 = computeWaterfallBarMetrics(150, 250, 500);
    assert.equal(m2.leftPct, 30);
    assert.equal(m2.widthPct, 50);

    // 超出总耗时的边界情况自动截断，防止进度条溢出轨道
    const mOverflow = computeWaterfallBarMetrics(450, 200, 500);
    assert.ok(mOverflow.leftPct + mOverflow.widthPct <= 100);
  });

  it('耗时为 0 或未记录时保留最小可见宽度并标记瞬时节点', () => {
    const instant = computeWaterfallBarMetrics(200, 0, 1000);
    assert.equal(instant.isInstant, true);
    assert.equal(instant.leftPct, 20);
    assert.ok(instant.widthPct >= 1.5);
    assert.equal(instant.durationLabel, '0 ms');

    const missingDur = computeWaterfallBarMetrics(100, undefined, 1000);
    assert.equal(missingDur.isInstant, true);
    assert.equal(missingDur.durationLabel, '未记录耗时');
  });

  it('生成 5 等分时间轴刻度并格式化毫秒与秒级耗时', () => {
    assert.equal(formatTraceDuration(350), '350 ms');
    assert.equal(formatTraceDuration(2500), '2.50 s');
    const ticks = buildTimeAxisTicks(2000);
    assert.equal(ticks.length, 5);
    assert.equal(ticks[0].label, '0 ms');
    assert.equal(ticks[2].label, '1.00 s');
    assert.equal(ticks[4].label, '2.00 s');
  });
});

describe('ERROR 节点高亮识别', () => {
  const baseNode: TraceWaterfallNode = {
    index: 0,
    _time: '2026-06-15T11:30:00Z',
    _msg: '正常请求',
    severity_text: 'INFO',
    'service.name': 'order-service',
    'http.response.status_code': 200,
    duration_ms: 45,
    offset_ms: 0,
    depth: 0,
    is_root: true,
    is_error: false,
    log: { _time: '2026-06-15T11:30:00Z', _msg: '正常请求' },
  };

  it('根据 is_error、ERROR/FATAL 级别或 HTTP 5xx 正确高亮错误节点', () => {
    assert.equal(isWaterfallNodeError(baseNode), false);
    assert.equal(isWaterfallNodeError({ ...baseNode, is_error: true }), true);
    assert.equal(isWaterfallNodeError({ ...baseNode, severity_text: 'ERROR' }), true);
    assert.equal(isWaterfallNodeError({ ...baseNode, severity_text: 'FATAL' }), true);
    assert.equal(isWaterfallNodeError({ ...baseNode, 'http.response.status_code': 503 }), true);
    assert.equal(isWaterfallNodeError({ ...baseNode, 'http.response.status_code': 400 }), false);
  });
});

describe('链路完整性提示展示数据转换', () => {
  it('完整链路展示绿色完整状态且提示数组为空', () => {
    const completeness: TraceCompleteness = {
      status: 'complete',
      summary: '链路完整：已关联入口、父子 Span 与响应出口',
      hints: [],
    };
    const display = getCompletenessDisplay(completeness);
    assert.equal(display.variant, 'complete');
    assert.equal(display.badgeText, '链路完整');
    assert.equal(display.hints.length, 0);
  });

  it('不完整链路完整保留无入口、无出口与断链结构化提示', () => {
    const completeness: TraceCompleteness = {
      status: 'incomplete',
      summary: '检测到链路完整性提示（无入口、断链、无出口），共 3 项',
      hints: [
        {
          code: 'missing_entry',
          label: '无入口',
          severity: 'warning',
          message: '链路中未找到根 Span',
          affected_span_ids: ['span-inv'],
        },
        {
          code: 'broken_chain',
          label: '断链',
          severity: 'error',
          message: '存在未知父级 parent_span_id',
          affected_span_ids: ['span-inv'],
        },
        {
          code: 'missing_exit',
          label: '无出口',
          severity: 'warning',
          message: '末尾节点缺少 duration_ms',
        },
      ],
    };
    const display = getCompletenessDisplay(completeness);
    assert.equal(display.variant, 'incomplete');
    assert.equal(display.badgeText, '链路不完整');
    assert.deepEqual(
      display.hints.map((h) => h.label),
      ['无入口', '断链', '无出口'],
    );
    assert.equal(display.hints[1].severity, 'error');
    assert.deepEqual(display.hints[0].affectedSpanIds, ['span-inv']);
  });
});

describe('GET /api/traces/{traceId} API 封装与错误处理', () => {
  it('fetchTraceWaterfall 正确编码路径参数并解析响应', async () => {
    const originalFetch = globalThis.fetch;
    let capturedURL = '';
    let capturedMethod = '';

    const mockResponse: TraceWaterfallResponse = {
      trace_id: 'trace-demo-001',
      summary: {
        total_nodes: 1,
        span_count: 1,
        service_count: 1,
        error_count: 0,
        total_duration_ms: 88,
      },
      completeness: {
        status: 'complete',
        summary: '链路完整',
        hints: [],
      },
      nodes: [],
      took_ms: 5,
    };

    globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
      capturedURL = String(input);
      capturedMethod = init?.method || 'GET';
      return new Response(JSON.stringify(mockResponse), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }) as typeof fetch;

    try {
      const res = await fetchTraceWaterfall(' trace-demo-001 ');
      assert.equal(capturedMethod, 'GET');
      assert.equal(capturedURL, '/api/traces/trace-demo-001');
      assert.equal(res.trace_id, 'trace-demo-001');
      assert.equal(res.summary.total_duration_ms, 88);
    } finally {
      globalThis.fetch = originalFetch;
    }
  });

  it('loadTraceWaterfall 正确识别 401 未认证与空 traceId 错误', async () => {
    const emptyRes = await loadTraceWaterfall('   ');
    assert.equal(emptyRes.ok, false);
    if (!emptyRes.ok) {
      assert.equal(emptyRes.unauthorized, false);
    }

    const unauthRes = await loadTraceWaterfall('trace-401', async () => {
      throw new ApiError(401, 'unauthorized', '未登录或登录状态已失效');
    });
    assert.equal(unauthRes.ok, false);
    if (!unauthRes.ok) {
      assert.equal(unauthRes.unauthorized, true);
    }
  });
});
