// 管理员审计日志查看器前端单元测试：覆盖权限可见性、筛选参数、分页计算与 API 客户端交互

import { afterEach, describe, it } from 'node:test';
import assert from 'node:assert/strict';

import { fetchAdminAuditLogs, setUnauthorizedHandler } from '../api/client.ts';
import type { AdminAuditLogsResponse, AuthUser } from '../types/api.ts';
import {
  buildAuditLogsQuery,
  canAccessAuditLogs,
  computeAuditPagination,
  createDefaultAuditLogFilter,
  formatAuditActionLabel,
  getAuditStatusTone,
  loadAdminAuditLogs,
  splitRedactedSegments,
} from './auditLogs.ts';

const originalFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = originalFetch;
  setUnauthorizedHandler(null);
});

const adminUser: AuthUser = {
  id: 1,
  username: 'demo-admin',
  display_name: 'Demo Admin',
  role: 'admin',
  enabled: true,
};

const viewerUser: AuthUser = {
  id: 2,
  username: 'demo-viewer',
  display_name: 'Demo Viewer',
  role: 'viewer',
  enabled: true,
};

const sampleAuditResponse: AdminAuditLogsResponse = {
  items: [
    {
      id: 102,
      actor: 'demo-admin',
      actor_role: 'admin',
      action: 'admin.user.create',
      resource: '/api/admin/users',
      filter_summary: 'target_user=demo-viewer role=viewer enabled=true',
      details: 'target_user=demo-viewer role=viewer enabled=true',
      status_code: 201,
      result_count: 0,
      duration_ms: 18,
      created_at: '2026-06-15T12:10:00Z',
    },
    {
      id: 101,
      actor: 'demo-viewer',
      actor_role: 'viewer',
      action: 'logs.search',
      resource: '/api/search',
      filter_summary: 'service=order-service keyword="token=***REDACTED***"',
      details: 'service=order-service keyword="token=***REDACTED***"',
      status_code: 200,
      result_count: 25,
      duration_ms: 42,
      created_at: '2026-06-15T12:05:00Z',
    },
  ],
  total: 25,
  limit: 20,
  offset: 0,
  page: 1,
  page_size: 20,
  total_pages: 2,
  has_more: true,
  facets: {
    actors: ['demo-admin', 'demo-viewer'],
    actions: ['admin.user.create', 'logs.search'],
  },
};

describe('审计日志管理员专属可见性', () => {
  it('仅对已启用的 admin 角色开放审计日志入口', () => {
    assert.equal(canAccessAuditLogs(adminUser), true);
    assert.equal(canAccessAuditLogs(viewerUser), false);
    assert.equal(canAccessAuditLogs({ ...adminUser, enabled: false }), false);
    assert.equal(canAccessAuditLogs(null), false);
    assert.equal(canAccessAuditLogs(undefined), false);
  });
});

describe('审计日志筛选参数与分页计算', () => {
  it('根据预设时间范围与筛选条件构造查询参数', () => {
    const fixedNow = new Date('2026-06-15T12:00:00.000Z');
    const state = {
      ...createDefaultAuditLogFilter(),
      actor: 'demo-viewer',
      action: 'logs.search',
      timePreset: '1h' as const,
      page: 2,
      pageSize: 50,
    };
    const query = buildAuditLogsQuery(state, fixedNow);
    assert.equal(query.actor, 'demo-viewer');
    assert.equal(query.action, 'logs.search');
    assert.equal(query.start, '2026-06-15T11:00:00.000Z');
    assert.equal(query.end, '2026-06-15T12:00:00.000Z');
    assert.equal(query.page, 2);
    assert.equal(query.page_size, 50);
  });

  it('正确计算分页边界与起止记录序号', () => {
    const page1 = computeAuditPagination(45, 1, 20);
    assert.equal(page1.totalPages, 3);
    assert.equal(page1.canPrev, false);
    assert.equal(page1.canNext, true);
    assert.equal(page1.startIndex, 1);
    assert.equal(page1.endIndex, 20);

    const page3 = computeAuditPagination(45, 3, 20);
    assert.equal(page3.canPrev, true);
    assert.equal(page3.canNext, false);
    assert.equal(page3.startIndex, 41);
    assert.equal(page3.endIndex, 45);

    const empty = computeAuditPagination(0, 1, 20);
    assert.equal(empty.totalPages, 0);
    assert.equal(empty.canPrev, false);
    assert.equal(empty.canNext, false);
    assert.equal(empty.startIndex, 0);
    assert.equal(empty.endIndex, 0);
  });

  it('拆分脱敏占位符并映射操作中文名称与状态色调', () => {
    const segs = splitRedactedSegments('service=order-service token=***REDACTED*** ok');
    assert.equal(segs.length, 3);
    assert.equal(segs[1].redacted, true);
    assert.equal(segs[1].text, '***REDACTED***');

    assert.equal(formatAuditActionLabel('logs.search'), '日志检索');
    assert.equal(formatAuditActionLabel('admin.user.create'), '创建用户');
    assert.equal(getAuditStatusTone(200), 'ok');
    assert.equal(getAuditStatusTone(403), 'warn');
    assert.equal(getAuditStatusTone(500), 'err');
  });
});

describe('审计日志 API 客户端与错误状态处理', () => {
  it('携带筛选与分页参数请求 GET /api/admin/audit-logs', async () => {
    let capturedURL = '';
    let capturedMethod = '';
    globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
      capturedURL = String(input);
      capturedMethod = init?.method || '';
      return new Response(JSON.stringify(sampleAuditResponse), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }) as typeof fetch;

    const result = await loadAdminAuditLogs({
      actor: 'demo-viewer',
      action: 'logs.search',
      start: '2026-06-15T11:00:00Z',
      end: '2026-06-15T12:00:00Z',
      page: 1,
      page_size: 20,
    });

    assert.equal(capturedMethod, 'GET');
    assert.match(capturedURL, /^\/api\/admin\/audit-logs\?/);
    assert.match(capturedURL, /actor=demo-viewer/);
    assert.match(capturedURL, /action=logs\.search/);
    assert.match(capturedURL, /page=1/);
    assert.match(capturedURL, /page_size=20/);
    assert.equal(result.ok, true);
    if (result.ok) {
      assert.equal(result.data.total, 25);
      assert.equal(result.data.items.length, 2);
      assert.equal(result.data.items[0].id, 102);
    }
  });

  it('403 Forbidden 返回权限不足标识，401 Unauthorized 触发全局登出回调', async () => {
    globalThis.fetch = (async () =>
      new Response(JSON.stringify({ code: 'forbidden', error: '当前角色无权执行此操作' }), {
        status: 403,
        headers: { 'Content-Type': 'application/json' },
      })) as typeof fetch;

    const forbiddenRes = await loadAdminAuditLogs({ page: 1, page_size: 20 }, fetchAdminAuditLogs);
    assert.equal(forbiddenRes.ok, false);
    if (!forbiddenRes.ok) {
      assert.equal(forbiddenRes.forbidden, true);
      assert.equal(forbiddenRes.status, 403);
      assert.match(forbiddenRes.error, /无权执行该操作/);
    }

    let unauthTriggered = 0;
    setUnauthorizedHandler(() => {
      unauthTriggered += 1;
    });
    globalThis.fetch = (async () =>
      new Response(JSON.stringify({ code: 'unauthorized', error: '登录状态已失效' }), {
        status: 401,
        headers: { 'Content-Type': 'application/json' },
      })) as typeof fetch;

    const unauthRes = await loadAdminAuditLogs({ page: 1, page_size: 20 }, fetchAdminAuditLogs);
    assert.equal(unauthRes.ok, false);
    if (!unauthRes.ok) {
      assert.equal(unauthRes.unauthorized, true);
      assert.equal(unauthRes.status, 401);
    }
    assert.equal(unauthTriggered, 1);
  });
});
