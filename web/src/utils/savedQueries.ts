// 已保存查询与安全分享链接（URL Query Params）序列化、解析、校验及 CRUD 封装工具函数

import {
  createSavedQuery,
  deleteSavedQuery,
  fetchSavedQueries,
} from '../api/client.ts';
import type {
  FilterState,
  LogLevelFilter,
  SavedQueryFilters,
  SavedQueryItem,
  TimePreset,
} from '../types/api.ts';
import {
  computePresetTimeRange,
  createDefaultFilterState,
  formatShortDateTime,
} from './filters.ts';

// 允许出现在保存查询与分享链接中的安全白名单字段集合
export const ALLOWED_SHARE_QUERY_KEYS = [
  'preset',
  'start',
  'end',
  'service',
  'env',
  'controller',
  'method',
  'level',
  'keyword',
] as const;

const ALLOWED_PRESETS = new Set<TimePreset>([
  '15m',
  '1h',
  '6h',
  '12h',
  '24h',
  '3d',
  '7d',
  'custom',
]);

const ALLOWED_LEVELS = new Set<Exclude<LogLevelFilter, ''>>([
  'DEBUG',
  'INFO',
  'WARN',
  'ERROR',
  'FATAL',
]);

const MAX_NAME_LENGTH = 80;
const MAX_DESCRIPTION_LENGTH = 240;
const MAX_FIELD_LENGTH = 128;
const MAX_KEYWORD_LENGTH = 256;

// 清理控制字符并按最大长度截断，防止异常字符注入筛选状态
function sanitizeSafeString(raw: string | null | undefined, maxLen: number): string {
  if (!raw) {
    return '';
  }
  const cleaned = raw.replace(/[\u0000-\u001f\u007f]/g, '').trim();
  if (!cleaned) {
    return '';
  }
  return cleaned.length > maxLen ? cleaned.slice(0, maxLen) : cleaned;
}

// 校验并规范化 ISO8601 / RFC3339 时间字符串；非法时返回空字符串
function normalizeISOTimestamp(raw: string | null | undefined): string {
  if (!raw) {
    return '';
  }
  const trimmed = raw.trim();
  if (!trimmed) {
    return '';
  }
  const ms = Date.parse(trimmed);
  if (Number.isNaN(ms)) {
    return '';
  }
  return new Date(ms).toISOString();
}

// 从当前页面 FilterState 提取仅含白名单字段的 SavedQueryFilters（支持可选草稿关键词）
export function extractSavedQueryFilters(
  filter: FilterState,
  keywordDraft?: string,
): SavedQueryFilters {
  const out: SavedQueryFilters = {};

  if (filter.bucketFilter) {
    out.preset = 'custom';
    out.start = filter.bucketFilter.start;
    out.end = filter.bucketFilter.end;
  } else if (filter.preset === 'custom') {
    out.preset = 'custom';
    out.start = filter.start;
    out.end = filter.end;
  } else {
    out.preset = filter.preset;
  }

  const service = sanitizeSafeString(filter.service, MAX_FIELD_LENGTH);
  const env = sanitizeSafeString(filter.env, MAX_FIELD_LENGTH);
  const controller = sanitizeSafeString(filter.controller, MAX_FIELD_LENGTH);
  const method = sanitizeSafeString(filter.method, MAX_FIELD_LENGTH);
  const levelRaw = (filter.level || '').trim().toUpperCase();
  const keyword = sanitizeSafeString(
    keywordDraft !== undefined ? keywordDraft : filter.keyword,
    MAX_KEYWORD_LENGTH,
  );

  if (service) out.service = service;
  if (env) out.env = env;
  if (controller) out.controller = controller;
  if (method) out.method = method;
  if (ALLOWED_LEVELS.has(levelRaw as Exclude<LogLevelFilter, ''>)) {
    out.level = levelRaw as LogLevelFilter;
  }
  if (keyword) out.keyword = keyword;

  return out;
}

// 将 SavedQueryFilters 还原为完整的页面 FilterState（相对预设动态按当前时间计算）
export function savedQueryFiltersToFilterState(
  filters: SavedQueryFilters,
  now: Date = new Date(),
): FilterState {
  const base = createDefaultFilterState(now);
  const rawPreset = (filters.preset || '').trim() as TimePreset;

  let preset: TimePreset = '24h';
  let start = base.start;
  let end = base.end;

  if (rawPreset === 'custom' || (!rawPreset && (filters.start || filters.end))) {
    const parsedStart = normalizeISOTimestamp(filters.start);
    const parsedEnd = normalizeISOTimestamp(filters.end);
    if (parsedStart && parsedEnd && Date.parse(parsedStart) < Date.parse(parsedEnd)) {
      preset = 'custom';
      start = parsedStart;
      end = parsedEnd;
    }
  } else if (rawPreset && ALLOWED_PRESETS.has(rawPreset)) {
    preset = rawPreset;
    const range = computePresetTimeRange(rawPreset, now);
    start = range.start;
    end = range.end;
  }

  const levelUpper = (filters.level || '').trim().toUpperCase();
  const level: LogLevelFilter = ALLOWED_LEVELS.has(levelUpper as Exclude<LogLevelFilter, ''>)
    ? (levelUpper as LogLevelFilter)
    : '';

  return {
    preset,
    start,
    end,
    bucketFilter: null,
    service: sanitizeSafeString(filters.service, MAX_FIELD_LENGTH),
    env: sanitizeSafeString(filters.env, MAX_FIELD_LENGTH),
    controller: sanitizeSafeString(filters.controller, MAX_FIELD_LENGTH),
    method: sanitizeSafeString(filters.method, MAX_FIELD_LENGTH),
    level,
    keyword: sanitizeSafeString(filters.keyword, MAX_KEYWORD_LENGTH),
  };
}

// 将白名单筛选条件序列化为 URLSearchParams（绝不写入任何敏感参数或未知字段）
export function buildShareableSearchParams(filters: SavedQueryFilters): URLSearchParams {
  const params = new URLSearchParams();

  const rawPreset = (filters.preset || '').trim() as TimePreset;
  if (rawPreset === 'custom') {
    const parsedStart = normalizeISOTimestamp(filters.start);
    const parsedEnd = normalizeISOTimestamp(filters.end);
    if (parsedStart && parsedEnd && Date.parse(parsedStart) < Date.parse(parsedEnd)) {
      params.set('preset', 'custom');
      params.set('start', parsedStart);
      params.set('end', parsedEnd);
    } else {
      params.set('preset', '24h');
    }
  } else if (rawPreset && ALLOWED_PRESETS.has(rawPreset)) {
    params.set('preset', rawPreset);
  } else {
    params.set('preset', '24h');
  }

  const service = sanitizeSafeString(filters.service, MAX_FIELD_LENGTH);
  const env = sanitizeSafeString(filters.env, MAX_FIELD_LENGTH);
  const controller = sanitizeSafeString(filters.controller, MAX_FIELD_LENGTH);
  const method = sanitizeSafeString(filters.method, MAX_FIELD_LENGTH);
  const levelUpper = (filters.level || '').trim().toUpperCase();
  const keyword = sanitizeSafeString(filters.keyword, MAX_KEYWORD_LENGTH);

  if (service) params.set('service', service);
  if (env) params.set('env', env);
  if (controller) params.set('controller', controller);
  if (method) params.set('method', method);
  if (ALLOWED_LEVELS.has(levelUpper as Exclude<LogLevelFilter, ''>)) {
    params.set('level', levelUpper);
  }
  if (keyword) params.set('keyword', keyword);

  return params;
}

// 构造完整的可分享链接（仅包含 origin + pathname + 白名单筛选 query params）
export function buildShareableFilterURL(
  filters: SavedQueryFilters,
  baseLocation?: { origin: string; pathname: string },
): string {
  const loc =
    baseLocation ??
    (typeof window !== 'undefined'
      ? { origin: window.location.origin, pathname: window.location.pathname }
      : { origin: '', pathname: '/' });
  const params = buildShareableSearchParams(filters);
  const qs = params.toString();
  const basePath = `${loc.origin}${loc.pathname || '/'}`;
  return qs ? `${basePath}?${qs}` : basePath;
}

export interface ParsedShareableURLResult {
  hasFilterParams: boolean;
  hasUnknownParams: boolean;
  filters: SavedQueryFilters;
  filter: FilterState;
  sanitizedSearch: string;
}

// 解析并校验 URL query string：仅接受白名单安全筛选字段，自动忽略或剔除未知及敏感参数
export function parseShareableFilterSearch(
  search: string,
  now: Date = new Date(),
): ParsedShareableURLResult {
  const allowedSet = new Set<string>(ALLOWED_SHARE_QUERY_KEYS);
  const params = new URLSearchParams(search.startsWith('?') ? search.slice(1) : search);

  let hasUnknownParams = false;
  for (const key of params.keys()) {
    if (!allowedSet.has(key)) {
      hasUnknownParams = true;
    }
  }

  const rawPreset = sanitizeSafeString(params.get('preset'), 16) as TimePreset;
  const rawStart = normalizeISOTimestamp(params.get('start'));
  const rawEnd = normalizeISOTimestamp(params.get('end'));
  const service = sanitizeSafeString(params.get('service'), MAX_FIELD_LENGTH);
  const env = sanitizeSafeString(params.get('env'), MAX_FIELD_LENGTH);
  const controller = sanitizeSafeString(params.get('controller'), MAX_FIELD_LENGTH);
  const method = sanitizeSafeString(params.get('method'), MAX_FIELD_LENGTH);
  const levelRaw = sanitizeSafeString(params.get('level'), 16).toUpperCase();
  const level: LogLevelFilter = ALLOWED_LEVELS.has(levelRaw as Exclude<LogLevelFilter, ''>)
    ? (levelRaw as LogLevelFilter)
    : '';
  const keyword = sanitizeSafeString(params.get('keyword'), MAX_KEYWORD_LENGTH);

  const filters: SavedQueryFilters = {};
  let hasFilterParams = false;

  const hasValidCustomRange = Boolean(rawStart && rawEnd && Date.parse(rawStart) < Date.parse(rawEnd));

  if (rawPreset === 'custom') {
    if (hasValidCustomRange) {
      filters.preset = 'custom';
      filters.start = rawStart;
      filters.end = rawEnd;
      hasFilterParams = true;
    }
  } else if (rawPreset && ALLOWED_PRESETS.has(rawPreset)) {
    filters.preset = rawPreset;
    hasFilterParams = true;
  } else if (!rawPreset && hasValidCustomRange) {
    filters.preset = 'custom';
    filters.start = rawStart;
    filters.end = rawEnd;
    hasFilterParams = true;
  }

  if (service) {
    filters.service = service;
    hasFilterParams = true;
  }
  if (env) {
    filters.env = env;
    hasFilterParams = true;
  }
  if (controller) {
    filters.controller = controller;
    hasFilterParams = true;
  }
  if (method) {
    filters.method = method;
    hasFilterParams = true;
  }
  if (level) {
    filters.level = level;
    hasFilterParams = true;
  }
  if (keyword) {
    filters.keyword = keyword;
    hasFilterParams = true;
  }

  const filter = hasFilterParams
    ? savedQueryFiltersToFilterState(filters, now)
    : createDefaultFilterState(now);

  const sanitizedSearch = hasFilterParams
    ? `?${buildShareableSearchParams(filters).toString()}`
    : '';

  return {
    hasFilterParams,
    hasUnknownParams,
    filters,
    filter,
    sanitizedSearch,
  };
}

// 生成用于在保存弹窗和已保存列表展示的紧凑筛选条件标签数组
export function formatSavedQuerySummary(filters: SavedQueryFilters): string[] {
  const chips: string[] = [];
  if (filters.preset === 'custom' && filters.start && filters.end) {
    chips.push(`${formatShortDateTime(filters.start)} ~ ${formatShortDateTime(filters.end)}`);
  } else if (filters.preset && filters.preset !== 'custom') {
    chips.push(`最近 ${filters.preset}`);
  } else {
    chips.push('最近 24h');
  }

  if (filters.env) chips.push(`env=${filters.env}`);
  if (filters.service) chips.push(`service=${filters.service}`);
  if (filters.controller) chips.push(`controller=${filters.controller}`);
  if (filters.method) chips.push(`method=${filters.method}`);
  if (filters.level) chips.push(`level=${filters.level}`);
  if (filters.keyword) chips.push(`关键词: ${filters.keyword}`);

  return chips;
}

// 校验保存查询表单输入（名称必填且不超过 80 字，描述不超过 240 字）
export function validateSavedQueryForm(name: string, description: string): string | null {
  const trimmedName = name.trim();
  if (!trimmedName) {
    return '请输入查询名称';
  }
  if (trimmedName.length > MAX_NAME_LENGTH) {
    return `查询名称不能超过 ${MAX_NAME_LENGTH} 个字符`;
  }
  if (/[\u0000-\u001f\u007f]/.test(trimmedName)) {
    return '查询名称不能包含换行或控制字符';
  }
  const trimmedDesc = description.trim();
  if (trimmedDesc.length > MAX_DESCRIPTION_LENGTH) {
    return `查询描述不能超过 ${MAX_DESCRIPTION_LENGTH} 个字符`;
  }
  return null;
}

// 加载当前用户的已保存查询列表
export async function loadSavedQueries(
  fetcher: typeof fetchSavedQueries = fetchSavedQueries,
  signal?: AbortSignal,
): Promise<{ ok: true; items: SavedQueryItem[] } | { ok: false; error: string }> {
  try {
    const res = await fetcher(signal);
    return { ok: true, items: Array.isArray(res.items) ? res.items : [] };
  } catch (err: unknown) {
    return {
      ok: false,
      error: err instanceof Error ? err.message : '加载已保存查询失败',
    };
  }
}

// 提交创建已保存查询请求
export async function submitCreateSavedQuery(
  name: string,
  description: string,
  filters: SavedQueryFilters,
  creator: typeof createSavedQuery = createSavedQuery,
): Promise<{ ok: true; item: SavedQueryItem } | { ok: false; error: string }> {
  const validationErr = validateSavedQueryForm(name, description);
  if (validationErr) {
    return { ok: false, error: validationErr };
  }
  try {
    const res = await creator({
      name: name.trim(),
      description: description.trim() || undefined,
      filters,
    });
    return { ok: true, item: res.item };
  } catch (err: unknown) {
    return {
      ok: false,
      error: err instanceof Error ? err.message : '保存查询失败',
    };
  }
}

// 提交删除已保存查询请求
export async function submitDeleteSavedQuery(
  id: number,
  deleter: typeof deleteSavedQuery = deleteSavedQuery,
): Promise<{ ok: true; deletedId: number } | { ok: false; error: string }> {
  try {
    const res = await deleter(id);
    return { ok: true, deletedId: res.deleted_id };
  } catch (err: unknown) {
    return {
      ok: false,
      error: err instanceof Error ? err.message : '删除已保存查询失败',
    };
  }
}

// 将分享链接复制到系统剪贴板（优先使用 Clipboard API，非 HTTPS 环境回退到隐藏 textarea）
export async function copyTextToClipboard(text: string): Promise<boolean> {
  try {
    if (typeof navigator !== 'undefined' && navigator.clipboard && navigator.clipboard.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // 回退到 execCommand 复制方案
  }
  if (typeof document === 'undefined') {
    return false;
  }
  try {
    const textarea = document.createElement('textarea');
    textarea.value = text;
    textarea.setAttribute('readonly', 'true');
    textarea.style.position = 'fixed';
    textarea.style.opacity = '0';
    document.body.appendChild(textarea);
    textarea.select();
    const ok = document.execCommand('copy');
    document.body.removeChild(textarea);
    return ok;
  } catch {
    return false;
  }
}
