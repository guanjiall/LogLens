// 日志详情工具函数单元测试：HTTP 树还原、脱敏保护、堆栈高亮、链路查询与全部字段提取

import { describe, it } from 'node:test';
import assert from 'node:assert/strict';

import type { LogItem } from '../types/api.ts';
import {
  buildTraceSearchRequest,
  extractAllFields,
  extractHttpSnapshots,
  isSameLogRecord,
  maskSensitiveData,
  parseStacktraceLines,
} from './logDetail.ts';

describe('HTTP 请求/响应快照还原与脱敏保护', () => {
  it('能从 VictoriaLogs 扁平化字段还原嵌套的 http.request 与 http.response 树', () => {
    const item = {
      _time: '2026-06-15T11:30:00Z',
      _msg: '订单创建失败',
      'http.request.method': 'POST',
      'http.response.status_code': 503,
      extra: {
        'http.request.path': '/api/v1/orders/ORD-1001',
        'http.request.headers.Content-Type': 'application/json',
        'http.request.headers.Authorization': 'Bearer demo-secret-token-123',
        'http.request.params.page': '1',
        'http.request.path_params.orderId': 'ORD-1001',
        'http.request.body.user.phone': '13800138000',
        'http.request.body.items': '[{"sku":"SKU-001","qty":2}]',
        'http.response.headers.Content-Type': 'application/json',
        'http.response.body.code': 'SERVICE_UNAVAILABLE',
      },
    } as LogItem;

    const { request, response, hasRequestParamsOrBody } = extractHttpSnapshots(item);
    assert.ok(request);
    assert.ok(response);
    assert.equal(hasRequestParamsOrBody, true);

    assert.equal(request.path, '/api/v1/orders/ORD-1001');
    const headers = request.headers as Record<string, unknown>;
    assert.equal(headers['Content-Type'], 'application/json');
    assert.equal(headers.Authorization, 'Bearer ***REDACTED***');

    const params = request.params as Record<string, unknown>;
    assert.equal(params.page, '1');
    const pathParams = request.path_params as Record<string, unknown>;
    assert.equal(pathParams.orderId, 'ORD-1001');

    const body = request.body as Record<string, unknown>;
    const user = body.user as Record<string, unknown>;
    assert.equal(user.phone, '138****8000');
    assert.deepEqual(body.items, [{ sku: 'SKU-001', qty: 2 }]);

    const respBody = response.body as Record<string, unknown>;
    assert.equal(respBody.code, 'SERVICE_UNAVAILABLE');
  });

  it('能解析 JSON 字符串格式的 http.request 与 http.response 并保留已脱敏值', () => {
    const item: LogItem = {
      _time: '2026-06-15T11:30:00Z',
      _msg: '支付回调验签异常',
      'http.request': JSON.stringify({
        path: '/api/v1/payments/callback',
        headers: { Authorization: 'Bearer ***REDACTED***' },
        body: { cardNo: '6222****8888', password: 'raw-password-demo' },
      }),
      'http.response': JSON.stringify({
        headers: { 'Content-Type': 'application/json' },
        body: { code: 'UNAUTHORIZED' },
      }),
    };

    const { request, response } = extractHttpSnapshots(item);
    assert.ok(request);
    assert.ok(response);
    const headers = request.headers as Record<string, unknown>;
    const body = request.body as Record<string, unknown>;
    assert.equal(headers.Authorization, 'Bearer ***REDACTED***');
    assert.equal(body.cardNo, '6222****8888');
    assert.equal(body.password, '***REDACTED***');
  });

  it('当请求体和参数均为空时正确标记 hasRequestParamsOrBody 为 false', () => {
    const item: LogItem = {
      _time: '2026-06-15T11:30:00Z',
      _msg: '库存查询成功',
      'http.request': {
        path: '/api/v1/inventory/SKU-DEMO-1000/availability',
        headers: { 'Content-Type': 'application/json' },
        body: {},
      },
    };
    const { request, hasRequestParamsOrBody } = extractHttpSnapshots(item);
    assert.ok(request);
    assert.equal(hasRequestParamsOrBody, false);
  });

  it('maskSensitiveData 对未脱敏敏感字段保持一致脱敏', () => {
    const masked = maskSensitiveData({
      token: 'abc-123',
      cardNo: '6222021001129999',
      safeField: 'hello',
    }) as Record<string, unknown>;
    assert.equal(masked.token, '***REDACTED***');
    assert.equal(masked.cardNo, '6222****9999');
    assert.equal(masked.safeField, 'hello');
  });
});

describe('异常堆栈解析与主错误文件/行号高亮', () => {
  it('准确识别命中 code.filepath:code.lineno 的堆栈帧', () => {
    const stack = [
      'com.demo.order.exception.OrderCreationException: unable to finalize order ORD-DEMO-100001',
      '\tat com.demo.order.service.OrderOrchestrator.createOrder(OrderOrchestrator.java:214)',
      '\tat com.demo.order.controller.OrderController.createOrder(OrderController.java:64)',
    ].join('\n');

    const lines = parseStacktraceLines(stack, 'src/main/java/OrderOrchestrator.java', 214);
    assert.equal(lines.length, 3);
    assert.equal(lines[0].isHeader, true);
    assert.equal(lines[0].isPrimaryMatch, false);
    assert.equal(lines[1].isPrimaryMatch, true);
    assert.equal(lines[2].isPrimaryMatch, false);
  });

  it('空堆栈返回空数组', () => {
    assert.deepEqual(parseStacktraceLines('', 'A.java', 10), []);
  });
});

describe('链路日志查询构造与当前日志识别', () => {
  it('使用 trace_id 与 order=asc 构造按时间正序的检索请求', () => {
    const item: LogItem = {
      _time: '2026-06-15T11:30:00.000Z',
      _msg: '订单创建失败',
      trace_id: '4bf92f3577b34da6a3ce929d0e0e4736',
    };
    const req = buildTraceSearchRequest(item);
    assert.ok(req);
    assert.equal(req.trace_id, '4bf92f3577b34da6a3ce929d0e0e4736');
    assert.equal(req.order, 'asc');
    assert.equal(req.start, '2026-06-15T10:30:00.000Z');
    assert.equal(req.end, '2026-06-15T12:30:00.000Z');
  });

  it('缺少 trace_id 时返回 null', () => {
    const req = buildTraceSearchRequest({ _time: '2026-06-15T11:30:00Z', _msg: 'no trace' });
    assert.equal(req, null);
  });

  it('isSameLogRecord 根据时间戳与 span_id 准确识别当前日志', () => {
    const a: LogItem = {
      _time: '2026-06-15T11:30:00Z',
      _msg: 'A',
      trace_id: 't1',
      span_id: 's1',
    };
    const b: LogItem = {
      _time: '2026-06-15T11:30:00Z',
      _msg: 'A',
      trace_id: 't1',
      span_id: 's1',
    };
    const c: LogItem = {
      _time: '2026-06-15T11:30:00Z',
      _msg: 'C',
      trace_id: 't1',
      span_id: 's2',
    };
    assert.equal(isSameLogRecord(a, b), true);
    assert.equal(isSameLogRecord(a, c), false);
  });
});

describe('全部字段提取', () => {
  it('同时返回规范字段与原始扩展字段并保持脱敏', () => {
    const item: LogItem = {
      _time: '2026-06-15T11:30:00Z',
      _msg: '用户登录鉴权失败',
      severity_text: 'ERROR',
      'service.name': 'user-service',
      'code.filepath': 'UserAuthService.java',
      'code.lineno': 93,
      extra: {
        'custom.region': 'cn-east',
        'custom.api_key': 'raw-secret-key',
      },
    };

    const fields = extractAllFields(item);
    const canonicalKeys = fields.filter((f) => f.category === 'canonical').map((f) => f.key);
    const rawEntries = fields.filter((f) => f.category === 'raw');

    assert.ok(canonicalKeys.includes('service.name'));
    assert.ok(canonicalKeys.includes('code.filepath'));
    assert.ok(canonicalKeys.includes('code.lineno'));
    assert.equal(rawEntries.length, 2);

    const apiKeyField = rawEntries.find((f) => f.key === 'custom.api_key');
    assert.equal(apiKeyField?.displayValue, '***REDACTED***');
  });
});
