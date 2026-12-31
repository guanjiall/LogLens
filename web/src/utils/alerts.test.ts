// 告警规则前端单元测试：覆盖表单校验与载荷构造、admin/viewer 权限判定、测试发送反馈、告警历史格式化与 CSRF/401/403 API 交互

import { afterEach, describe, it } from 'node:test';
import assert from 'node:assert/strict';

import {
  createAlertRule,
  fetchAlertHistory,
  fetchAlertRules,
  setUnauthorizedHandler,
  testAlertRule,
} from '../api/client.ts';
import type { AlertRuleItem, AuthUser, TestAlertRuleResponse } from '../types/api.ts';
import {
  alertRuleToFormDraft,
  canManageAlertRules,
  createEmptyAlertRuleDraft,
  formatAlertMetricValue,
  formatAlertRuleScope,
  formatTestSendFeedback,
  getAlertEventStatusMeta,
  getAlertRuleTypeMeta,
  loadAlertHistory,
  loadAlertRules,
  submitAlertRuleForm,
  SYNTHETIC_WEBHOOK_PLACEHOLDER,
  validateAndBuildAlertRulePayload,
} from './alerts.ts';

const originalFetch = globalThis.fetch;
const originalDocument = (globalThis as { document?: unknown }).document;

afterEach(() => {
  globalThis.fetch = originalFetch;
  setUnauthorizedHandler(null);
  if (originalDocument === undefined) {
    delete (globalThis as { document?: unknown }).document;
  } else {
    (globalThis as { document?: unknown }).document = originalDocument;
  }
});

const adminUser: AuthUser = {
  id: 1,
  username: 'ops-admin',
  display_name: 'Ops Admin',
  role: 'admin',
  enabled: true,
};

const viewerUser: AuthUser = {
  id: 2,
  username: 'read-viewer',
  display_name: 'Read Viewer',
  role: 'viewer',
  enabled: true,
};

const sampleRule: AlertRuleItem = {
  id: 7,
  name: '生产订单错误率告警',
  rule_type: 'error_rate',
  service: 'order-service',
  env: 'prod',
  keyword: '',
  window_minutes: 5,
  threshold: 12.5,
  cooldown_minutes: 15,
  webhook_url: 'https://example.invalid/webhook',
  enabled: true,
  created_at: '2026-06-15T10:00:00Z',
  updated_at: '2026-06-15T10:00:00Z',
};

describe('告警规则权限判定与展示格式化', () => {
  it('区分 admin 管理权限与 viewer 只读权限', () => {
    assert.equal(canManageAlertRules(adminUser), true);
    assert.equal(canManageAlertRules(viewerUser), false);
    assert.equal(canManageAlertRules({ ...adminUser, enabled: false }), false);
    assert.equal(canManageAlertRules(null), false);
  });

  it('正确映射规则类型、告警事件状态、指标值与作用域文案', () => {
    assert.equal(getAlertRuleTypeMeta('error_count').label, 'ERROR 数量');
    assert.equal(getAlertRuleTypeMeta('error_rate').label, 'ERROR 率');
    assert.equal(getAlertRuleTypeMeta('keyword').label, '关键词');

    assert.equal(getAlertEventStatusMeta('firing').label, '告警触发');
    assert.equal(getAlertEventStatusMeta('test').label, '测试发送');
    assert.equal(getAlertEventStatusMeta('webhook_failed').label, '推送失败');

    assert.equal(formatAlertMetricValue('error_count', 12), '12 条');
    assert.equal(formatAlertMetricValue('error_rate', 12.5), '12.5%');
    assert.equal(formatAlertRuleScope('order-service', 'prod'), '服务: order-service · 环境: prod');
    assert.equal(formatAlertRuleScope('', ''), '全部服务 / 全部环境');
  });

  it('格式化测试发送成功与失败反馈文案', () => {
    const okRes: TestAlertRuleResponse = {
      delivered: true,
      status_code: 200,
      event: {
        id: 1,
        rule_id: 7,
        rule_name: '生产订单错误率告警',
        rule_type: 'error_rate',
        status: 'test',
        metric_value: 12.5,
        threshold: 12.5,
        summary: '测试告警发送',
        webhook_status_code: 200,
        triggered_at: '2026-06-15T12:00:00Z',
      },
    };
    const okMsg = formatTestSendFeedback(okRes, sampleRule.name);
    assert.equal(okMsg.level, 'success');
    assert.match(okMsg.message, /HTTP 200/);

    const failRes: TestAlertRuleResponse = {
      ...okRes,
      delivered: false,
      status_code: 502,
      error: 'Webhook 返回 HTTP 502',
      event: { ...okRes.event, status: 'webhook_failed', webhook_status_code: 502 },
    };
    const failMsg = formatTestSendFeedback(failRes, sampleRule.name);
    assert.equal(failMsg.level, 'error');
    assert.match(failMsg.message, /HTTP 502/);
  });
});

describe('告警规则表单校验与载荷构造', () => {
  it('校验必填项、关键词规则、ERROR 率范围与 Webhook URL', () => {
    const base = createEmptyAlertRuleDraft('prod', 'order-service');
    assert.equal(validateAndBuildAlertRulePayload(base).ok, false);

    // 关键词类型缺少关键词应报错
    const missingKw = {
      ...base,
      name: '支付超时告警',
      rule_type: 'keyword' as const,
      webhook_url: SYNTHETIC_WEBHOOK_PLACEHOLDER,
    };
    const missingKwRes = validateAndBuildAlertRulePayload(missingKw);
    assert.equal(missingKwRes.ok, false);
    assert.match(missingKwRes.error, /关键词/);

    // ERROR 率超过 100 应报错
    const badRate = {
      ...base,
      name: '错误率越界',
      rule_type: 'error_rate' as const,
      threshold: '120',
      webhook_url: SYNTHETIC_WEBHOOK_PLACEHOLDER,
    };
    assert.equal(validateAndBuildAlertRulePayload(badRate).ok, false);

    // 非法协议 Webhook 应报错
    const badWebhook = {
      ...base,
      name: '非法协议',
      webhook_url: 'ftp://example.invalid/webhook',
    };
    assert.equal(validateAndBuildAlertRulePayload(badWebhook).ok, false);

    // 合法关键词规则应成功构造规范载荷
    const valid = validateAndBuildAlertRulePayload({
      ...missingKw,
      keyword: ' 渠道超时 ',
      window_minutes: '10',
      threshold: '3',
      cooldown_minutes: '20',
    });
    assert.equal(valid.ok, true);
    if (valid.ok) {
      assert.deepEqual(valid.payload, {
        name: '支付超时告警',
        rule_type: 'keyword',
        service: 'order-service',
        env: 'prod',
        keyword: '渠道超时',
        window_minutes: 10,
        threshold: 3,
        cooldown_minutes: 20,
        webhook_url: SYNTHETIC_WEBHOOK_PLACEHOLDER,
        enabled: true,
      });
    }
  });

  it('从已有规则转换为编辑表单草稿时保留全部字段', () => {
    const draft = alertRuleToFormDraft(sampleRule);
    assert.equal(draft.name, sampleRule.name);
    assert.equal(draft.rule_type, 'error_rate');
    assert.equal(draft.window_minutes, '5');
    assert.equal(draft.threshold, '12.5');
    assert.equal(draft.cooldown_minutes, '15');
    assert.equal(draft.webhook_url, SYNTHETIC_WEBHOOK_PLACEHOLDER);
  });
});

describe('告警规则与历史 API 交互（含 CSRF 与 401/403 处理）', () => {
  it('写请求自动附加 X-CSRF-Token，读请求正确拼接 rule_id 与分页参数', async () => {
    (globalThis as { document?: unknown }).document = {
      cookie: 'loglens_csrf=csrf-token-demo-123',
    };

    const calls: Array<{ url: string; method: string; csrfHeader: string | null }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const headers = new Headers(init?.headers);
      calls.push({
        url: String(input),
        method: init?.method || 'GET',
        csrfHeader: headers.get('X-CSRF-Token'),
      });
      if (String(input).startsWith('/api/alerts/history')) {
        return new Response(
          JSON.stringify({
            items: [],
            total: 0,
            limit: 20,
            offset: 0,
            page: 1,
            page_size: 20,
            total_pages: 0,
            has_more: false,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (String(input).endsWith('/test')) {
        return new Response(
          JSON.stringify({
            delivered: true,
            status_code: 200,
            event: {
              id: 1,
              rule_id: 7,
              rule_name: sampleRule.name,
              rule_type: sampleRule.rule_type,
              status: 'test',
              metric_value: 12.5,
              threshold: 12.5,
              summary: '测试告警发送',
              webhook_status_code: 200,
              triggered_at: '2026-06-15T12:00:00Z',
            },
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ item: sampleRule }), {
        status: 201,
        headers: { 'Content-Type': 'application/json' },
      });
    }) as typeof fetch;

    const createRes = await submitAlertRuleForm(alertRuleToFormDraft(sampleRule), null, {
      create: createAlertRule,
    });
    assert.equal(createRes.ok, true);

    await testAlertRule(7);
    const histRes = await loadAlertHistory({ rule_id: 7, page: 2, page_size: 10 }, fetchAlertHistory);
    assert.equal(histRes.ok, true);

    assert.equal(calls[0]?.method, 'POST');
    assert.equal(calls[0]?.csrfHeader, 'csrf-token-demo-123');
    assert.equal(calls[1]?.url, '/api/alerts/rules/7/test');
    assert.equal(calls[1]?.csrfHeader, 'csrf-token-demo-123');
    assert.equal(calls[2]?.url, '/api/alerts/history?rule_id=7&page=2&page_size=10');
    assert.equal(calls[2]?.csrfHeader, null);
  });

  it('处理 401 未认证回调与 403 权限不足响应', async () => {
    let unauthorizedTriggered = false;
    setUnauthorizedHandler(() => {
      unauthorizedTriggered = true;
    });

    globalThis.fetch = (async () =>
      new Response(JSON.stringify({ error: '未登录或登录状态已失效', code: 'unauthorized' }), {
        status: 401,
        headers: { 'Content-Type': 'application/json' },
      })) as typeof fetch;

    const unauthRes = await loadAlertRules(fetchAlertRules);
    assert.equal(unauthRes.ok, false);
    if (!unauthRes.ok) {
      assert.equal(unauthRes.unauthorized, true);
    }
    assert.equal(unauthorizedTriggered, true);

    globalThis.fetch = (async () =>
      new Response(JSON.stringify({ error: '需要管理员权限', code: 'forbidden' }), {
        status: 403,
        headers: { 'Content-Type': 'application/json' },
      })) as typeof fetch;

    const forbiddenRes = await submitAlertRuleForm(alertRuleToFormDraft(sampleRule), null, {
      create: createAlertRule,
    });
    assert.equal(forbiddenRes.ok, false);
    if (!forbiddenRes.ok) {
      assert.equal(forbiddenRes.forbidden, true);
      assert.match(forbiddenRes.error, /无权执行该操作/);
    }
  });
});
