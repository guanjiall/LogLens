// 已保存查询 CRUD 辅助函数与分享链接序列化/解析/跨登录保留单元测试

import { describe, it } from 'node:test';
import assert from 'node:assert/strict';

import {
  buildShareableFilterURL,
  extractSavedQueryFilters,
  formatSavedQuerySummary,
  loadSavedQueries,
  parseShareableFilterSearch,
  savedQueryFiltersToFilterState,
  submitCreateSavedQuery,
  submitDeleteSavedQuery,
} from './savedQueries.ts';
import { createDefaultFilterState } from './filters.ts';
import { checkAuthSession, submitLogin } from './auth.ts';
import type { SavedQueryItem } from '../types/api.ts';

describe('分享链接序列化与安全解析', () => {
  it('正确序列化相对预设与多维度筛选条件，绝不携带敏感字段', () => {
    const fixedNow = new Date('2026-06-15T12:00:00.000Z');
    const state = {
      ...createDefaultFilterState(fixedNow),
      preset: '6h' as const,
      service: 'order-service',
      env: 'prod',
      controller: 'OrderController',
      method: 'createOrder',
      level: 'ERROR' as const,
      keyword: '订单创建失败',
    };

    const filters = extractSavedQueryFilters(state);
    assert.equal(filters.preset, '6h');
    assert.equal(filters.start, undefined);
    assert.equal(filters.end, undefined);

    const url = buildShareableFilterURL(filters, {
      origin: 'https://logs.example.test',
      pathname: '/',
    });
    const parsedUrl = new URL(url);
    assert.equal(parsedUrl.searchParams.get('preset'), '6h');
    assert.equal(parsedUrl.searchParams.get('service'), 'order-service');
    assert.equal(parsedUrl.searchParams.get('env'), 'prod');
    assert.equal(parsedUrl.searchParams.get('controller'), 'OrderController');
    assert.equal(parsedUrl.searchParams.get('method'), 'createOrder');
    assert.equal(parsedUrl.searchParams.get('level'), 'ERROR');
    assert.equal(parsedUrl.searchParams.get('keyword'), '订单创建失败');
    assert.equal(parsedUrl.searchParams.get('start'), null);
    assert.equal(parsedUrl.searchParams.get('end'), null);
  });

  it('自定义时间范围与直方图桶选区正确导出为 custom + start/end', () => {
    const fixedNow = new Date('2026-06-15T12:00:00.000Z');
    const state = {
      ...createDefaultFilterState(fixedNow),
      bucketFilter: {
        start: '2026-06-15T10:00:00.000Z',
        end: '2026-06-15T10:30:00.000Z',
        previousPreset: '24h' as const,
        previousStart: '2026-06-14T12:00:00.000Z',
        previousEnd: '2026-06-15T12:00:00.000Z',
      },
      service: 'payment-service',
    };

    const filters = extractSavedQueryFilters(state);
    assert.equal(filters.preset, 'custom');
    assert.equal(filters.start, '2026-06-15T10:00:00.000Z');
    assert.equal(filters.end, '2026-06-15T10:30:00.000Z');

    const url = buildShareableFilterURL(filters, {
      origin: 'https://logs.example.test',
      pathname: '/',
    });
    const parsed = parseShareableFilterSearch(new URL(url).search, fixedNow);
    assert.equal(parsed.hasFilterParams, true);
    assert.equal(parsed.filter.preset, 'custom');
    assert.equal(parsed.filter.start, '2026-06-15T10:00:00.000Z');
    assert.equal(parsed.filter.end, '2026-06-15T10:30:00.000Z');
    assert.equal(parsed.filter.service, 'payment-service');
  });

  it('解析分享链接时严格忽略未知及敏感参数（token/csrf/password/session/url）并清理 query string', () => {
    const fixedNow = new Date('2026-06-15T12:00:00.000Z');
    const maliciousSearch =
      '?preset=1h&service=order-service&level=error&keyword=timeout&token=secret-tok&csrf=bad-csrf&password=Pass123!&session=sid&username=admin&redirect=https://evil.test';

    const parsed = parseShareableFilterSearch(maliciousSearch, fixedNow);
    assert.equal(parsed.hasFilterParams, true);
    assert.equal(parsed.hasUnknownParams, true);
    assert.equal(parsed.filter.preset, '1h');
    assert.equal(parsed.filter.service, 'order-service');
    assert.equal(parsed.filter.level, 'ERROR');
    assert.equal(parsed.filter.keyword, 'timeout');
    assert.equal(parsed.filter.start, '2026-06-15T11:00:00.000Z');
    assert.equal(parsed.filter.end, '2026-06-15T12:00:00.000Z');

    // 清理后的 query string 绝不包含任何敏感参数
    assert.equal(parsed.sanitizedSearch.includes('token'), false);
    assert.equal(parsed.sanitizedSearch.includes('csrf'), false);
    assert.equal(parsed.sanitizedSearch.includes('password'), false);
    assert.equal(parsed.sanitizedSearch.includes('session'), false);
    assert.equal(parsed.sanitizedSearch.includes('username'), false);
    assert.equal(parsed.sanitizedSearch.includes('redirect'), false);
    assert.equal(parsed.sanitizedSearch.includes('service=order-service'), true);
  });

  it('非法的 preset / level / 倒序时间范围不会破坏默认筛选状态', () => {
    const fixedNow = new Date('2026-06-15T12:00:00.000Z');
    const parsed = parseShareableFilterSearch(
      '?preset=custom&start=2026-06-15T12:00:00Z&end=2026-06-15T10:00:00Z&level=TRACE',
      fixedNow,
    );
    assert.equal(parsed.hasFilterParams, false);
    assert.equal(parsed.filter.preset, '24h');
    assert.equal(parsed.filter.level, '');
  });

  it('未登录访问分享链接 -> 完成登录后，分享链接的筛选状态完整保留', async () => {
    const fixedNow = new Date('2026-06-15T12:00:00.000Z');
    const incomingSearch = '?preset=12h&env=prod&service=order-service&level=ERROR&keyword=库存不足';

    // 1. 页面加载时即解析分享链接参数
    const restored = parseShareableFilterSearch(incomingSearch, fixedNow);
    assert.equal(restored.hasFilterParams, true);

    // 2. 首次检查会话返回 401（未登录），此时仍持有已解析的筛选条件
    const authBeforeLogin = await checkAuthSession(async () => {
      throw new Error('401 unauthorized');
    });
    assert.equal(authBeforeLogin.status, 'unauthenticated');

    // 3. 用户完成登录，登录前后筛选条件未被清空或重置
    const loginResult = await submitLogin(
      { username: 'demo-viewer', password: 'DemoPassword123!' },
      async () => ({
        user: {
          id: 2,
          username: 'demo-viewer',
          display_name: 'Demo Viewer',
          role: 'viewer',
          enabled: true,
        },
      }),
    );
    assert.equal(loginResult.ok, true);
    assert.equal(restored.filter.preset, '12h');
    assert.equal(restored.filter.env, 'prod');
    assert.equal(restored.filter.service, 'order-service');
    assert.equal(restored.filter.level, 'ERROR');
    assert.equal(restored.filter.keyword, '库存不足');
  });
});

describe('已保存查询 CRUD 与应用恢复工具', () => {
  it('创建前校验空名称与超长名称，合法提交返回新建条目', async () => {
    const emptyRes = await submitCreateSavedQuery('   ', '', { preset: '24h' });
    assert.equal(emptyRes.ok, false);

    const longRes = await submitCreateSavedQuery('a'.repeat(81), '', { preset: '24h' });
    assert.equal(longRes.ok, false);

    const createdItem: SavedQueryItem = {
      id: 7,
      name: '生产订单错误',
      description: '排查订单创建异常',
      filters: { preset: '24h', env: 'prod', service: 'order-service', level: 'ERROR' },
      created_at: '2026-06-15T12:00:00Z',
      updated_at: '2026-06-15T12:00:00Z',
    };
    const okRes = await submitCreateSavedQuery(
      ' 生产订单错误 ',
      ' 排查订单创建异常 ',
      createdItem.filters,
      async (payload) => {
        assert.equal(payload.name, '生产订单错误');
        assert.equal(payload.description, '排查订单创建异常');
        return { item: createdItem };
      },
    );
    assert.equal(okRes.ok, true);
    if (okRes.ok) {
      assert.equal(okRes.item.id, 7);
    }
  });

  it('列表加载、应用筛选恢复与删除流程正常工作', async () => {
    const sampleItem: SavedQueryItem = {
      id: 12,
      name: '支付接口超时',
      filters: {
        preset: '1h',
        env: 'prod',
        service: 'payment-service',
        controller: 'PaymentController',
        method: 'pay',
        level: 'WARN',
        keyword: 'timeout',
      },
      created_at: '2026-06-15T11:30:00Z',
      updated_at: '2026-06-15T11:30:00Z',
    };

    const listRes = await loadSavedQueries(async () => ({ items: [sampleItem] }));
    assert.equal(listRes.ok, true);
    if (listRes.ok) {
      assert.equal(listRes.items.length, 1);
      assert.equal(listRes.items[0].name, '支付接口超时');
    }

    const fixedNow = new Date('2026-06-15T12:00:00.000Z');
    const restored = savedQueryFiltersToFilterState(sampleItem.filters, fixedNow);
    assert.equal(restored.preset, '1h');
    assert.equal(restored.start, '2026-06-15T11:00:00.000Z');
    assert.equal(restored.end, '2026-06-15T12:00:00.000Z');
    assert.equal(restored.env, 'prod');
    assert.equal(restored.service, 'payment-service');
    assert.equal(restored.controller, 'PaymentController');
    assert.equal(restored.method, 'pay');
    assert.equal(restored.level, 'WARN');
    assert.equal(restored.keyword, 'timeout');

    const chips = formatSavedQuerySummary(sampleItem.filters);
    assert.deepEqual(chips, [
      '最近 1h',
      'env=prod',
      'service=payment-service',
      'controller=PaymentController',
      'method=pay',
      'level=WARN',
      '关键词: timeout',
    ]);

    const delRes = await submitDeleteSavedQuery(12, async (id) => ({
      status: 'ok',
      deleted_id: id,
    }));
    assert.equal(delRes.ok, true);
    if (delRes.ok) {
      assert.equal(delRes.deletedId, 12);
    }
  });
});
