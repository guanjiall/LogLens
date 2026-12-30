// 筛选状态、时间范围计算、分面级联校验、直方图桶选区与格式化工具函数

import type {
  FacetsRequest,
  FacetsResponse,
  FilterState,
  HistogramBucket,
  HistogramRequest,
  LogLevelFilter,
  MethodRankingItem,
  MethodRankingRequest,
  RankingSortBy,
  SearchRequest,
  TimePreset,
} from '../types/api.ts';

// 快捷时间预设列表（顺序固定，默认 24h）
export const TIME_PRESETS: ReadonlyArray<{ value: Exclude<TimePreset, 'custom'>; label: string; ms: number }> = [
  { value: '15m', label: '15m', ms: 15 * 60 * 1000 },
  { value: '1h', label: '1h', ms: 60 * 60 * 1000 },
  { value: '6h', label: '6h', ms: 6 * 60 * 60 * 1000 },
  { value: '12h', label: '12h', ms: 12 * 60 * 60 * 1000 },
  { value: '24h', label: '24h', ms: 24 * 60 * 60 * 1000 },
  { value: '3d', label: '3d', ms: 3 * 24 * 60 * 60 * 1000 },
  { value: '7d', label: '7d', ms: 7 * 24 * 60 * 60 * 1000 },
];

// 日志级别下拉候选项（顺序固定）
export const LEVEL_OPTIONS: ReadonlyArray<{ value: LogLevelFilter; label: string }> = [
  { value: '', label: '全部级别 (All)' },
  { value: 'DEBUG', label: 'DEBUG' },
  { value: 'INFO', label: 'INFO' },
  { value: 'WARN', label: 'WARN' },
  { value: 'ERROR', label: 'ERROR' },
  { value: 'FATAL', label: 'FATAL' },
];

// 根据快捷预设与基准时间计算 UTC RFC3339 起止时间
export function computePresetTimeRange(
  preset: Exclude<TimePreset, 'custom'>,
  now: Date = new Date(),
): { start: string; end: string } {
  const entry = TIME_PRESETS.find((item) => item.value === preset) ?? TIME_PRESETS[4];
  const endMs = now.getTime();
  const startMs = endMs - entry.ms;
  return {
    start: new Date(startMs).toISOString(),
    end: new Date(endMs).toISOString(),
  };
}

// 构造默认筛选状态（默认最近 24h，所有维度不限）
export function createDefaultFilterState(now: Date = new Date()): FilterState {
  const { start, end } = computePresetTimeRange('24h', now);
  return {
    preset: '24h',
    start,
    end,
    bucketFilter: null,
    service: '',
    env: '',
    controller: '',
    method: '',
    level: '',
    keyword: '',
  };
}

// 将 ISO 时间字符串转换为本地 datetime-local 输入框格式（YYYY-MM-DDTHH:mm）
export function toDateTimeLocalValue(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) {
    return '';
  }
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

// 将 datetime-local 输入值解析为 UTC RFC3339 字符串；非法时返回 null
export function fromDateTimeLocalValue(localStr: string): string | null {
  if (!localStr || !localStr.trim()) {
    return null;
  }
  const d = new Date(localStr);
  if (Number.isNaN(d.getTime())) {
    return null;
  }
  return d.toISOString();
}

// 返回当前生效的查询时间窗口（若存在直方图时间桶选区则优先使用桶范围）
export function getEffectiveTimeRange(filter: FilterState): { start: string; end: string } {
  if (filter.bucketFilter) {
    return {
      start: filter.bucketFilter.start,
      end: filter.bucketFilter.end,
    };
  }
  return {
    start: filter.start,
    end: filter.end,
  };
}

// 构造 POST /api/search/facets 请求体（不携带 keyword 等不支持字段）
export function buildFacetsRequest(filter: FilterState): FacetsRequest {
  const { start, end } = getEffectiveTimeRange(filter);
  const req: FacetsRequest = { start, end };
  if (filter.env) req.env = filter.env;
  if (filter.service) req.service = filter.service;
  if (filter.controller) req.controller = filter.controller;
  if (filter.method) req.method = filter.method;
  if (filter.level) req.level = filter.level;
  return req;
}

// 构造 POST /api/search/histogram 请求体
export function buildHistogramRequest(filter: FilterState): HistogramRequest {
  const { start, end } = getEffectiveTimeRange(filter);
  const req: HistogramRequest = { start, end };
  if (filter.env) req.env = filter.env;
  if (filter.service) req.service = filter.service;
  if (filter.controller) req.controller = filter.controller;
  if (filter.method) req.method = filter.method;
  if (filter.level) req.level = filter.level;
  if (filter.keyword.trim()) req.keyword = filter.keyword.trim();
  return req;
}

// 构造 POST /api/methods/ranking 请求体
export function buildMethodRankingRequest(
  filter: FilterState,
  sortBy: RankingSortBy,
  limit = 15,
): MethodRankingRequest {
  const { start, end } = getEffectiveTimeRange(filter);
  const req: MethodRankingRequest = { start, end, sort_by: sortBy, limit };
  if (filter.env) req.env = filter.env;
  if (filter.service) req.service = filter.service;
  if (filter.controller) req.controller = filter.controller;
  if (filter.method) req.method = filter.method;
  if (filter.level) req.level = filter.level;
  if (filter.keyword.trim()) req.keyword = filter.keyword.trim();
  return req;
}

// 构造 POST /api/search 请求体
export function buildSearchRequest(
  filter: FilterState,
  limit = 50,
  offset = 0,
): SearchRequest {
  const { start, end } = getEffectiveTimeRange(filter);
  const req: SearchRequest = { start, end, limit, offset };
  if (filter.env) req.env = filter.env;
  if (filter.service) req.service = filter.service;
  if (filter.controller) req.controller = filter.controller;
  if (filter.method) req.method = filter.method;
  if (filter.level) req.level = filter.level;
  if (filter.keyword.trim()) req.keyword = filter.keyword.trim();
  return req;
}

// 当父级下拉变更时执行级联清空：
// env -> service -> controller -> method
export function applyCascadingDropdownChange(
  prev: FilterState,
  field: 'env' | 'service' | 'controller' | 'method',
  value: string,
): FilterState {
  if (prev[field] === value) {
    return prev;
  }
  switch (field) {
    case 'env':
      return {
        ...prev,
        env: value,
        service: '',
        controller: '',
        method: '',
      };
    case 'service':
      return {
        ...prev,
        service: value,
        controller: '',
        method: '',
      };
    case 'controller':
      return {
        ...prev,
        controller: value,
        method: '',
      };
    case 'method':
      return {
        ...prev,
        method: value,
      };
  }
}

// 根据最新返回的分面候选项自动清理不兼容的子级已选值
export function reconcileFilterWithFacets(
  filter: FilterState,
  facets: FacetsResponse,
): { next: FilterState; changed: boolean } {
  let service = filter.service;
  let controller = filter.controller;
  let method = filter.method;

  const hasValue = (list: ReadonlyArray<{ value: string }>, target: string) =>
    list.some((item) => item.value === target);

  if (service && !hasValue(facets.services, service)) {
    service = '';
    controller = '';
    method = '';
  }
  if (controller && !hasValue(facets.controllers, controller)) {
    controller = '';
    method = '';
  }
  if (method && !hasValue(facets.methods, method)) {
    method = '';
  }

  const changed =
    service !== filter.service ||
    controller !== filter.controller ||
    method !== filter.method;

  if (!changed) {
    return { next: filter, changed: false };
  }

  return {
    next: {
      ...filter,
      service,
      controller,
      method,
    },
    changed: true,
  };
}

// 应用直方图单桶点击或连续拖选时间范围，并保留原始时间范围以便一键恢复
export function applyBucketSelection(
  prev: FilterState,
  buckets: ReadonlyArray<HistogramBucket>,
  startIndex: number,
  endIndex: number,
): FilterState {
  if (buckets.length === 0) {
    return prev;
  }
  const minIdx = Math.max(0, Math.min(startIndex, endIndex));
  const maxIdx = Math.min(buckets.length - 1, Math.max(startIndex, endIndex));
  const firstBucket = buckets[minIdx];
  const lastBucket = buckets[maxIdx];
  if (!firstBucket || !lastBucket) {
    return prev;
  }

  const previousPreset = prev.bucketFilter ? prev.bucketFilter.previousPreset : prev.preset;
  const previousStart = prev.bucketFilter ? prev.bucketFilter.previousStart : prev.start;
  const previousEnd = prev.bucketFilter ? prev.bucketFilter.previousEnd : prev.end;

  return {
    ...prev,
    bucketFilter: {
      start: firstBucket.start,
      end: lastBucket.end,
      previousPreset,
      previousStart,
      previousEnd,
    },
  };
}

// 清除直方图时间桶筛选并恢复下钻前的时间范围
export function clearBucketSelection(prev: FilterState): FilterState {
  if (!prev.bucketFilter) {
    return prev;
  }
  return {
    ...prev,
    preset: prev.bucketFilter.previousPreset,
    start: prev.bucketFilter.previousStart,
    end: prev.bucketFilter.previousEnd,
    bucketFilter: null,
  };
}

// 点击方法错误排行某一行时，一键填充 service / controller / method 并将级别切换为 ERROR
export function applyMethodRankingDrilldown(
  prev: FilterState,
  item: MethodRankingItem,
): FilterState {
  return {
    ...prev,
    service: item['service.name'] || prev.service,
    controller: item['app.controller'] || '',
    method: item['app.handler_method'] || '',
    level: 'ERROR',
  };
}

// 格式化错误率为百分比字符串（例如 0.125 -> "12.5%"，0 -> "0%"）
export function formatErrorRate(rate: number): string {
  if (!Number.isFinite(rate) || rate <= 0) {
    return '0%';
  }
  const pct = Math.min(100, Math.max(0, rate * 100));
  if (pct >= 99.95) {
    return '100%';
  }
  if (pct < 0.1) {
    return '<0.1%';
  }
  return `${pct.toFixed(1)}%`;
}

// 格式化紧凑数字（用于直方图柱顶标签，如 1250 -> "1.3k"）
export function formatCompactCount(count: number): string {
  if (!Number.isFinite(count) || count <= 0) {
    return '0';
  }
  if (count >= 1_000_000) {
    return `${(count / 1_000_000).toFixed(1)}M`;
  }
  if (count >= 10_000) {
    return `${(count / 1_000).toFixed(1)}k`;
  }
  if (count >= 1_000) {
    return `${(count / 1_000).toFixed(1)}k`;
  }
  return String(Math.round(count));
}

// 格式化日志表格时间列（YYYY-MM-DD HH:mm:ss.SSS）
export function formatLogTimestamp(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) {
    return iso || '-';
  }
  const pad = (n: number, len = 2) => String(n).padStart(len, '0');
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}.${pad(d.getMilliseconds(), 3)}`;
}

// 格式化简短时间窗口（用于时间桶标签、Tooltip 与筛选提示）
export function formatShortDateTime(iso: string, includeDate = true): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) {
    return iso || '-';
  }
  const pad = (n: number) => String(n).padStart(2, '0');
  const timePart = `${pad(d.getHours())}:${pad(d.getMinutes())}`;
  if (!includeDate) {
    return timePart;
  }
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${timePart}`;
}

// 组合 Controller.method 显示文本
export function formatControllerMethod(controller?: string, method?: string): string {
  const c = (controller || '').trim();
  const m = (method || '').trim();
  if (c && m) {
    return `${c}.${m}()`;
  }
  if (c) {
    return c;
  }
  if (m) {
    return `${m}()`;
  }
  return '-';
}

// 根据日志严重级别返回统一样式分类
export function getSeverityVariant(severity?: string): 'error' | 'warn' | 'info' | 'debug' {
  const upper = (severity || '').toUpperCase();
  if (upper === 'ERROR' || upper === 'FATAL') {
    return 'error';
  }
  if (upper === 'WARN' || upper === 'WARNING') {
    return 'warn';
  }
  if (upper === 'INFO') {
    return 'info';
  }
  return 'debug';
}

// 根据 HTTP 状态码返回颜色分类
export function getStatusVariant(status?: number): 'ok' | 'warn' | 'error' | 'neutral' {
  if (typeof status !== 'number' || Number.isNaN(status)) {
    return 'neutral';
  }
  if (status >= 500) {
    return 'error';
  }
  if (status >= 400) {
    return 'warn';
  }
  if (status >= 200 && status < 300) {
    return 'ok';
  }
  return 'neutral';
}
