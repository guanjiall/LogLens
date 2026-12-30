// 筛选状态、级联分面清理、直方图桶选区与方法下钻工具函数单元测试

import { describe, it } from 'node:test';
import assert from 'node:assert/strict';

import {
  applyBucketSelection,
  applyCascadingDropdownChange,
  applyMethodRankingDrilldown,
  buildFacetsRequest,
  buildHistogramRequest,
  buildSearchRequest,
  clearBucketSelection,
  computePresetTimeRange,
  createDefaultFilterState,
  formatErrorRate,
  reconcileFilterWithFacets,
} from './filters.ts';
import type { FacetsResponse, HistogramBucket, MethodRankingItem } from '../types/api.ts';

describe('时间预设与请求构建', () => {
  it('默认筛选状态使用最近 24h 时间范围', () => {
    const fixedNow = new Date('2026-06-15T12:00:00.000Z');
    const state = createDefaultFilterState(fixedNow);
    assert.equal(state.preset, '24h');
    assert.equal(state.end, '2026-06-15T12:00:00.000Z');
    assert.equal(state.start, '2026-06-14T12:00:00.000Z');
    assert.equal(state.bucketFilter, null);
  });

  it('快捷预设 15m / 7d 正确计算起止时间', () => {
    const fixedNow = new Date('2026-06-15T12:00:00.000Z');
    const r15 = computePresetTimeRange('15m', fixedNow);
    assert.equal(r15.start, '2026-06-15T11:45:00.000Z');
    assert.equal(r15.end, '2026-06-15T12:00:00.000Z');

    const r7d = computePresetTimeRange('7d', fixedNow);
    assert.equal(r7d.start, '2026-06-08T12:00:00.000Z');
    assert.equal(r7d.end, '2026-06-15T12:00:00.000Z');
  });

  it('buildFacetsRequest 不包含 keyword 字段，而 search 与 histogram 携带 keyword', () => {
    const base = createDefaultFilterState(new Date('2026-06-15T12:00:00.000Z'));
    const filter = {
      ...base,
      service: 'order-service',
      keyword: '订单创建失败',
    };
    const facetsReq = buildFacetsRequest(filter);
    assert.equal('keyword' in facetsReq, false);
    assert.equal(facetsReq.service, 'order-service');

    const histReq = buildHistogramRequest(filter);
    assert.equal(histReq.keyword, '订单创建失败');

    const searchReq = buildSearchRequest(filter, 50, 100);
    assert.equal(searchReq.keyword, '订单创建失败');
    assert.equal(searchReq.limit, 50);
    assert.equal(searchReq.offset, 100);
  });
});

describe('级联下拉与分面不兼容清理', () => {
  it('切换 service 时自动清空 controller 与 method', () => {
    const base = createDefaultFilterState(new Date('2026-06-15T12:00:00.000Z'));
    const selected = {
      ...base,
      env: 'prod',
      service: 'order-service',
      controller: 'OrderController',
      method: 'createOrder',
    };

    const next = applyCascadingDropdownChange(selected, 'service', 'payment-service');
    assert.equal(next.env, 'prod');
    assert.equal(next.service, 'payment-service');
    assert.equal(next.controller, '');
    assert.equal(next.method, '');
  });

  it('分面刷新后自动清理不在新候选列表中的子级选项', () => {
    const base = createDefaultFilterState(new Date('2026-06-15T12:00:00.000Z'));
    const selected = {
      ...base,
      service: 'order-service',
      controller: 'OrderController',
      method: 'legacyMethod',
    };

    const facets: FacetsResponse = {
      environments: [{ value: 'prod', hits: 100 }],
      services: [{ value: 'order-service', hits: 100 }],
      controllers: [{ value: 'OrderController', hits: 80 }],
      methods: [{ value: 'createOrder', hits: 50 }],
      levels: [{ value: 'ERROR', hits: 10 }],
      took_ms: 8,
      time_range: { start: base.start, end: base.end },
    };

    const { next, changed } = reconcileFilterWithFacets(selected, facets);
    assert.equal(changed, true);
    assert.equal(next.service, 'order-service');
    assert.equal(next.controller, 'OrderController');
    assert.equal(next.method, '');
  });
});

describe('直方图时间桶点击/拖选与一键恢复', () => {
  const buckets: HistogramBucket[] = [
    {
      timestamp: '2026-06-15T10:00:00Z',
      start: '2026-06-15T10:00:00Z',
      end: '2026-06-15T10:30:00Z',
      total: 40,
      error: 4,
      warn: 6,
      normal: 30,
      error_rate: 0.1,
    },
    {
      timestamp: '2026-06-15T10:30:00Z',
      start: '2026-06-15T10:30:00Z',
      end: '2026-06-15T11:00:00Z',
      total: 60,
      error: 12,
      warn: 8,
      normal: 40,
      error_rate: 0.2,
    },
    {
      timestamp: '2026-06-15T11:00:00Z',
      start: '2026-06-15T11:00:00Z',
      end: '2026-06-15T11:30:00Z',
      total: 50,
      error: 5,
      warn: 5,
      normal: 40,
      error_rate: 0.1,
    },
  ];

  it('单桶点击筛选到 [start, end]，连续拖选筛选到 [first.start, last.end]，清除后恢复原时间范围', () => {
    const initial = createDefaultFilterState(new Date('2026-06-15T12:00:00.000Z'));

    // 单桶点击
    const single = applyBucketSelection(initial, buckets, 1, 1);
    assert.equal(single.bucketFilter?.start, '2026-06-15T10:30:00Z');
    assert.equal(single.bucketFilter?.end, '2026-06-15T11:00:00Z');

    // 反向连续拖选（索引 2 -> 0）同样按先后排序
    const dragged = applyBucketSelection(single, buckets, 2, 0);
    assert.equal(dragged.bucketFilter?.start, '2026-06-15T10:00:00Z');
    assert.equal(dragged.bucketFilter?.end, '2026-06-15T11:30:00Z');
    // 仍保留最初未下钻前的 24h 时间范围
    assert.equal(dragged.bucketFilter?.previousPreset, '24h');
    assert.equal(dragged.bucketFilter?.previousStart, initial.start);

    // 一键清除恢复
    const restored = clearBucketSelection(dragged);
    assert.equal(restored.bucketFilter, null);
    assert.equal(restored.preset, '24h');
    assert.equal(restored.start, initial.start);
    assert.equal(restored.end, initial.end);
  });
});

describe('方法错误排行下钻与错误率格式化', () => {
  it('点击方法行自动填充 service / controller / method 并切换 level 为 ERROR', () => {
    const initial = createDefaultFilterState(new Date('2026-06-15T12:00:00.000Z'));
    const row: MethodRankingItem = {
      'service.name': 'order-service',
      'app.controller': 'OrderController',
      'app.controller_class': 'com.demo.order.controller.OrderController',
      'app.handler_method': 'createOrder',
      'app.handler_signature': 'OrderController.createOrder(CreateOrderRequest)',
      total: 120,
      error: 15,
      error_rate: 0.125,
    };

    const drilled = applyMethodRankingDrilldown(initial, row);
    assert.equal(drilled.service, 'order-service');
    assert.equal(drilled.controller, 'OrderController');
    assert.equal(drilled.method, 'createOrder');
    assert.equal(drilled.level, 'ERROR');
  });

  it('错误率百分比格式化边界值正确', () => {
    assert.equal(formatErrorRate(0), '0%');
    assert.equal(formatErrorRate(0.125), '12.5%');
    assert.equal(formatErrorRate(0.0004), '<0.1%');
    assert.equal(formatErrorRate(1), '100%');
  });
});
