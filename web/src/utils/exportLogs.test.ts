// 日志导出（JSON/CSV）与复制安全 LogsQL 前端单元测试

import { describe, it } from 'node:test';
import assert from 'node:assert/strict';

import { ApiError, exportLogs, setUnauthorizedHandler } from '../api/client.ts';
import type { ExportLogsRequest, LogsQLRequest } from '../types/api.ts';
import { createDefaultFilterState } from './filters.ts';
import {
  buildExportRequest,
  executeCopyLogsQL,
  executeLogExport,
  formatExportFeedback,
} from './exportLogs.ts';

describe('日志导出请求构造与 JSON/CSV 导出流程', () => {
  it('正确构造 JSON 与 CSV 导出请求，支持直方图桶时间窗口与草稿关键词', () => {
    const fixedNow = new Date('2026-06-15T12:00:00.000Z');
    const state = {
      ...createDefaultFilterState(fixedNow),
      env: 'prod',
      service: 'order-service',
      controller: 'OrderController',
      method: 'createOrder',
      level: 'ERROR' as const,
      keyword: '旧关键词',
      bucketFilter: {
        start: '2026-06-15T10:00:00.000Z',
        end: '2026-06-15T11:00:00.000Z',
        previousPreset: '24h' as const,
        previousStart: '2026-06-14T12:00:00.000Z',
        previousEnd: '2026-06-15T12:00:00.000Z',
      },
    };

    const req = buildExportRequest(state, 'csv', '  订单创建失败  ');
    assert.equal(req.format, 'csv');
    assert.equal(req.start, '2026-06-15T10:00:00.000Z');
    assert.equal(req.end, '2026-06-15T11:00:00.000Z');
    assert.equal(req.env, 'prod');
    assert.equal(req.service, 'order-service');
    assert.equal(req.controller, 'OrderController');
    assert.equal(req.method, 'createOrder');
    assert.equal(req.level, 'ERROR');
    assert.equal(req.keyword, '订单创建失败');
  });

  it('执行 JSON 与 CSV 导出时正确触发下载并返回成功文案', async () => {
    const fixedNow = new Date('2026-06-15T12:00:00.000Z');
    const filter = {
      ...createDefaultFilterState(fixedNow),
      service: 'payment-service',
    };

    const receivedRequests: ExportLogsRequest[] = [];
    const downloadedFiles: string[] = [];

    for (const fmt of ['json', 'csv'] as const) {
      const outcome = await executeLogExport(filter, fmt, {
        exporter: async (req) => {
          receivedRequests.push(req);
          return {
            blob: new Blob(['[]'], { type: fmt === 'json' ? 'application/json' : 'text/csv' }),
            filename: `loglens-export-20260615-120000.${fmt}`,
            format: fmt,
            rowCount: 18,
            exportLimit: 2000,
            maxBytes: 10 * 1024 * 1024,
            truncated: false,
            truncationReason: '',
          };
        },
        downloader: (_blob, filename) => {
          downloadedFiles.push(filename);
        },
      });

      assert.equal(outcome.ok, true);
      if (outcome.ok) {
        assert.equal(outcome.level, 'success');
        assert.match(outcome.message, /已导出 18 条/);
      }
    }

    assert.deepEqual(
      receivedRequests.map((r) => r.format),
      ['json', 'csv'],
    );
    assert.deepEqual(downloadedFiles, [
      'loglens-export-20260615-120000.json',
      'loglens-export-20260615-120000.csv',
    ]);
  });

  it('触发行数上限或体积上限截断时返回明确的简体中文告警提示', () => {
    const rowWarn = formatExportFeedback({
      format: 'json',
      rowCount: 2000,
      exportLimit: 2000,
      maxBytes: 10 * 1024 * 1024,
      truncated: true,
      truncationReason: 'row_limit',
    });
    assert.equal(rowWarn.level, 'warning');
    assert.match(rowWarn.message, /最大导出行数上限/);
    assert.match(rowWarn.message, /2,000/);

    const byteWarn = formatExportFeedback({
      format: 'csv',
      rowCount: 350,
      exportLimit: 2000,
      maxBytes: 10 * 1024 * 1024,
      truncated: true,
      truncationReason: 'byte_limit',
    });
    assert.equal(byteWarn.level, 'warning');
    assert.match(byteWarn.message, /体积上限/);
    assert.match(byteWarn.message, /10 MB/);
  });

  it('导出返回 413 超限时返回清晰的错误状态', async () => {
    const filter = createDefaultFilterState(new Date('2026-06-15T12:00:00.000Z'));
    const outcome = await executeLogExport(filter, 'json', {
      exporter: async () => {
        throw new ApiError(413, 'export_size_limit_exceeded', '单条日志体积超过导出大小上限');
      },
      downloader: () => {
        assert.fail('超限失败时不应触发浏览器下载');
      },
    });

    assert.equal(outcome.ok, false);
    if (!outcome.ok) {
      assert.equal(outcome.unauthorized, false);
      assert.equal(outcome.status, 413);
      assert.match(outcome.message, /超过导出大小上限/);
    }
  });

  it('exportLogs 携带 X-CSRF-Token 并在收到 401 时触发全局未认证回调跳转登录页', async () => {
    const originalFetch = globalThis.fetch;
    const originalDocument = (globalThis as { document?: { cookie?: string } }).document;
    let unauthorizedTriggered = false;
    let capturedHeaders: Record<string, string> = {};

    setUnauthorizedHandler(() => {
      unauthorizedTriggered = true;
    });
    (globalThis as { document?: { cookie?: string } }).document = {
      cookie: 'loglens_csrf=synthetic-csrf-token-value',
    };
    globalThis.fetch = (async (_input: unknown, init?: RequestInit) => {
      capturedHeaders = (init?.headers as Record<string, string>) || {};
      return new Response(
        JSON.stringify({ code: 'unauthorized', error: '未登录或登录状态已失效' }),
        {
          status: 401,
          headers: { 'Content-Type': 'application/json' },
        },
      );
    }) as typeof fetch;

    try {
      const filter = createDefaultFilterState(new Date('2026-06-15T12:00:00.000Z'));
      const outcome = await executeLogExport(filter, 'json', {
        exporter: exportLogs,
        downloader: () => {},
      });

      assert.equal(capturedHeaders['X-CSRF-Token'], 'synthetic-csrf-token-value');
      assert.equal(unauthorizedTriggered, true);
      assert.equal(outcome.ok, false);
      if (!outcome.ok) {
        assert.equal(outcome.unauthorized, true);
        assert.equal(outcome.status, 401);
      }
    } finally {
      globalThis.fetch = originalFetch;
      (globalThis as { document?: { cookie?: string } }).document = originalDocument;
      setUnauthorizedHandler(null);
    }
  });
});

describe('复制后端生成的安全 LogsQL', () => {
  it('调用后端 /api/search/logsql 并复制精确转义后的 LogsQL 查询语句', async () => {
    const filter = {
      ...createDefaultFilterState(new Date('2026-06-15T12:00:00.000Z')),
      env: 'prod',
      service: 'order-service',
      controller: 'OrderController',
      method: 'createOrder',
      level: 'ERROR' as const,
      keyword: '订单创建失败',
    };

    let capturedReq: LogsQLRequest | null = null;
    let copiedText = '';
    const backendLogsQL =
      '_time:[2026-06-14T12:00:00Z, 2026-06-15T12:00:00Z] deployment.environment.name:="prod" service.name:="order-service" app.controller:="OrderController" app.handler_method:="createOrder" severity_text:="ERROR" _msg:"订单创建失败" | sort by (_time desc)';

    const outcome = await executeCopyLogsQL(filter, {
      fetcher: async (req) => {
        capturedReq = req;
        return {
          logsql: backendLogsQL,
          time_range: {
            start: '2026-06-14T12:00:00Z',
            end: '2026-06-15T12:00:00Z',
          },
        };
      },
      copier: async (text) => {
        copiedText = text;
        return true;
      },
    });

    assert.equal(outcome.ok, true);
    assert.ok(capturedReq !== null);
    assert.equal((capturedReq as LogsQLRequest).controller, 'OrderController');
    assert.equal((capturedReq as LogsQLRequest).keyword, '订单创建失败');
    assert.equal(copiedText, backendLogsQL);
    if (outcome.ok) {
      assert.equal(outcome.logsql, backendLogsQL);
      assert.match(outcome.message, /已复制/);
    }
  });

  it('复制 LogsQL 遇到 401 时返回 unauthorized=true', async () => {
    const filter = createDefaultFilterState(new Date('2026-06-15T12:00:00.000Z'));
    const outcome = await executeCopyLogsQL(filter, {
      fetcher: async () => {
        throw new ApiError(401, 'unauthorized', '未登录或登录状态已失效');
      },
      copier: async () => true,
    });

    assert.equal(outcome.ok, false);
    if (!outcome.ok) {
      assert.equal(outcome.unauthorized, true);
      assert.equal(outcome.status, 401);
    }
  });
});
