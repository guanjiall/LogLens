// 日志详情抽屉纯工具函数：HTTP 请求/响应树还原、敏感字段脱敏保护、异常堆栈高亮、链路查询构建与全部字段提取

import type { LogItem, SearchRequest } from '../types/api.ts';

const REDACTED_VALUE = '***REDACTED***';
const REDACTED_BEARER_VALUE = 'Bearer ***REDACTED***';

// 规范字段展示顺序（与 LogLens Schema 保持一致）
export const CANONICAL_FIELD_ORDER: ReadonlyArray<string> = [
  '_time',
  '_msg',
  'severity_text',
  'deployment.environment.name',
  'service.name',
  'service.instance.id',
  'app.controller',
  'app.controller_class',
  'app.handler_method',
  'app.handler_signature',
  'http.route',
  'http.request.method',
  'http.response.status_code',
  'duration_ms',
  'request_id',
  'trace_id',
  'span_id',
  'parent_span_id',
  'exception.type',
  'exception.message',
  'exception.stacktrace',
  'code.filepath',
  'code.lineno',
  'http.request',
  'http.response',
];

const STRICT_SENSITIVE_TOKENS = [
  'password',
  'passwd',
  'token',
  'secret',
  'authorization',
  'cookie',
  'apikey',
  'api_key',
  'x-api-key',
];

// 判断值是否已经过脱敏处理，避免重复脱敏破坏原有占位符
function isAlreadyMasked(value: string): boolean {
  const trimmed = value.trim();
  return (
    trimmed.includes('***') ||
    trimmed.includes('****') ||
    /REDACTED|MASKED/i.test(trimmed)
  );
}

function isStrictSensitiveKey(lowerKey: string): boolean {
  if (!lowerKey) {
    return false;
  }
  return STRICT_SENSITIVE_TOKENS.some((tok) => lowerKey.includes(tok));
}

function maskPhoneValue(value: string): string {
  const digits = value.trim();
  if (isAlreadyMasked(digits)) {
    return value;
  }
  if (digits.length < 7) {
    return REDACTED_VALUE;
  }
  return `${digits.slice(0, 3)}****${digits.slice(-4)}`;
}

function maskCardNoValue(value: string): string {
  const clean = value.trim();
  if (isAlreadyMasked(clean)) {
    return value;
  }
  if (clean.length < 8) {
    return REDACTED_VALUE;
  }
  return `${clean.slice(0, 4)}****${clean.slice(-4)}`;
}

// 按字段名对字符串执行防御性脱敏，确保绝不暴露未脱敏敏感字段
function maskStringByKey(key: string, value: string): string {
  const lower = key.trim().toLowerCase();
  if (!lower) {
    return value;
  }
  if (lower === 'authorization') {
    if (isAlreadyMasked(value)) {
      return value;
    }
    if (value.trim().toLowerCase().startsWith('bearer ')) {
      return REDACTED_BEARER_VALUE;
    }
    return REDACTED_VALUE;
  }
  if (
    lower === 'phone' ||
    lower === 'mobile' ||
    lower === 'phonenumber' ||
    lower === 'phone_number'
  ) {
    return maskPhoneValue(value);
  }
  if (
    lower === 'cardno' ||
    lower === 'card_no' ||
    lower === 'cardnumber' ||
    lower === 'card_number'
  ) {
    return maskCardNoValue(value);
  }
  if (isStrictSensitiveKey(lower)) {
    return isAlreadyMasked(value) ? value : REDACTED_VALUE;
  }
  return value;
}

// 递归对任意结构化数据应用防御性脱敏，保留原有脱敏结果
export function maskSensitiveData(value: unknown, parentKey = ''): unknown {
  if (value === null || value === undefined) {
    return value;
  }
  if (typeof value === 'string') {
    return maskStringByKey(parentKey, value);
  }
  if (Array.isArray(value)) {
    return value.map((item) => maskSensitiveData(item, parentKey));
  }
  if (isPlainObject(value)) {
    const out: Record<string, unknown> = {};
    for (const [k, v] of Object.entries(value)) {
      out[k] = maskSensitiveData(v, k);
    }
    return out;
  }
  if (isStrictSensitiveKey(parentKey.trim().toLowerCase())) {
    return REDACTED_VALUE;
  }
  return value;
}

export function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

// 尝试解析可能是 JSON 对象或数组的字符串，解析失败则原样返回
export function parseMaybeJSON(value: unknown): unknown {
  if (typeof value !== 'string') {
    return value;
  }
  const trimmed = value.trim();
  if (
    (trimmed.startsWith('{') && trimmed.endsWith('}')) ||
    (trimmed.startsWith('[') && trimmed.endsWith(']'))
  ) {
    try {
      return JSON.parse(trimmed) as unknown;
    } catch {
      return value;
    }
  }
  return value;
}

// 将点分路径键（例如 body.user.name）写入嵌套对象
function insertDottedKey(target: Record<string, unknown>, dottedKey: string, value: unknown): void {
  const parts = dottedKey.split('.').filter(Boolean);
  if (parts.length === 0) {
    return;
  }
  let curr: Record<string, unknown> = target;
  for (let i = 0; i < parts.length - 1; i += 1) {
    const part = parts[i];
    const existing = curr[part];
    if (!isPlainObject(existing)) {
      curr[part] = {};
    }
    curr = curr[part] as Record<string, unknown>;
  }
  curr[parts[parts.length - 1]] = parseMaybeJSON(value);
}

// 判断值是否为实质非空内容（排除 null、undefined、空字符串、空对象、空数组）
export function hasMeaningfulValue(value: unknown): boolean {
  if (value === null || value === undefined) {
    return false;
  }
  if (typeof value === 'string') {
    return value.trim().length > 0;
  }
  if (Array.isArray(value)) {
    return value.length > 0;
  }
  if (isPlainObject(value)) {
    return Object.keys(value).length > 0;
  }
  return true;
}

export interface ExtractedHttpSnapshots {
  request: Record<string, unknown> | null;
  response: Record<string, unknown> | null;
  hasRequestParamsOrBody: boolean;
}

// 将单个前缀下的嵌套或扁平字段合并为干净的 JSON 树
function buildSnapshotObject(
  directValue: unknown,
  rawEntries: ReadonlyArray<[string, unknown]>,
  prefix: 'http.request.' | 'http.response.',
  ignoredKeys: ReadonlySet<string>,
): Record<string, unknown> | null {
  const result: Record<string, unknown> = {};

  const parsedDirect = parseMaybeJSON(directValue);
  if (isPlainObject(parsedDirect)) {
    for (const [k, v] of Object.entries(parsedDirect)) {
      if (v !== undefined && v !== null) {
        result[k] = parseMaybeJSON(v);
      }
    }
  } else if (parsedDirect !== undefined && parsedDirect !== null && parsedDirect !== '') {
    result.raw = parsedDirect;
  }

  for (const [k, v] of rawEntries) {
    if (!k.startsWith(prefix) || ignoredKeys.has(k)) {
      continue;
    }
    const subKey = k.slice(prefix.length);
    if (!subKey) {
      continue;
    }
    // headers 下的键名可能包含点号，需直接作为 headers 的直接子键保留
    if (subKey.startsWith('headers.')) {
      const headerName = subKey.slice('headers.'.length);
      if (headerName) {
        if (!isPlainObject(result.headers)) {
          result.headers = {};
        }
        (result.headers as Record<string, unknown>)[headerName] = v;
      }
      continue;
    }
    insertDottedKey(result, subKey, v);
  }

  if (Object.keys(result).length === 0) {
    return null;
  }

  return maskSensitiveData(result) as Record<string, unknown>;
}

// 从 LogItem（含规范化嵌套字段、extra 或 VictoriaLogs 原始扁平键）提取完整的 http.request 与 http.response JSON 树
export function extractHttpSnapshots(item: LogItem): ExtractedHttpSnapshots {
  const rawEntries: Array<[string, unknown]> = [];
  for (const [k, v] of Object.entries(item as unknown as Record<string, unknown>)) {
    if (k !== 'extra' && k !== 'http.request' && k !== 'http.response') {
      rawEntries.push([k, v]);
    }
  }
  if (isPlainObject(item.extra)) {
    for (const [k, v] of Object.entries(item.extra)) {
      rawEntries.push([k, v]);
    }
  }

  const request = buildSnapshotObject(
    item['http.request'],
    rawEntries,
    'http.request.',
    new Set(['http.request.method']),
  );
  const response = buildSnapshotObject(
    item['http.response'],
    rawEntries,
    'http.response.',
    new Set(['http.response.status_code']),
  );

  const hasRequestParamsOrBody = Boolean(
    request &&
      (hasMeaningfulValue(request.body) ||
        hasMeaningfulValue(request.params) ||
        hasMeaningfulValue(request.path_params)),
  );

  return {
    request,
    response,
    hasRequestParamsOrBody,
  };
}

export interface StacktraceLine {
  index: number;
  text: string;
  isPrimaryMatch: boolean;
  isFileMatch: boolean;
  isHeader: boolean;
}

// 解析异常堆栈并标记命中主错误文件与行号（code.filepath:code.lineno）的帧
export function parseStacktraceLines(
  stacktrace?: string,
  filepath?: string,
  lineno?: number,
): StacktraceLine[] {
  if (!stacktrace || !stacktrace.trim()) {
    return [];
  }

  const cleanFile = (filepath || '').trim();
  const baseName = cleanFile ? cleanFile.split(/[\\/]/).pop() || cleanFile : '';
  const hasLine = typeof lineno === 'number' && Number.isFinite(lineno) && lineno > 0;
  const fullTarget = cleanFile && hasLine ? `${cleanFile}:${lineno}` : '';
  const baseTarget = baseName && hasLine ? `${baseName}:${lineno}` : '';

  const lines = stacktrace.replace(/\r\n/g, '\n').split('\n');
  return lines.map((text, idx) => {
    const trimmed = text.trim();
    const isPrimaryMatch = Boolean(
      (fullTarget && text.includes(fullTarget)) || (baseTarget && text.includes(baseTarget)),
    );
    const isFileMatch =
      !isPrimaryMatch &&
      Boolean((cleanFile && text.includes(cleanFile)) || (baseName && text.includes(baseName)));
    const isHeader =
      idx === 0 ||
      trimmed.startsWith('Caused by:') ||
      trimmed.startsWith('Suppressed:');

    return {
      index: idx + 1,
      text,
      isPrimaryMatch,
      isFileMatch,
      isHeader,
    };
  });
}

// 为链路日志标签页构造安全的 POST /api/search 请求（按 trace_id 精确过滤且按时间正序排列）
export function buildTraceSearchRequest(
  item: LogItem,
  fallbackRange?: { start: string; end: string },
  limit = 200,
): SearchRequest | null {
  const traceId = (item.trace_id || '').trim();
  if (!traceId) {
    return null;
  }

  const maxSpanMs = 29 * 24 * 60 * 60 * 1000;
  const padMs = 60 * 60 * 1000; // 前后扩展 1 小时覆盖跨服务链路
  const itemMs = Date.parse(item._time);

  let startMs: number;
  let endMs: number;

  if (!Number.isNaN(itemMs)) {
    startMs = itemMs - padMs;
    endMs = itemMs + padMs;
    if (fallbackRange) {
      const fbStart = Date.parse(fallbackRange.start);
      const fbEnd = Date.parse(fallbackRange.end);
      if (!Number.isNaN(fbStart) && fbStart < startMs && endMs - fbStart <= maxSpanMs) {
        startMs = fbStart;
      }
      if (!Number.isNaN(fbEnd) && fbEnd > endMs && fbEnd - startMs <= maxSpanMs) {
        endMs = fbEnd;
      }
    }
  } else if (fallbackRange) {
    return {
      start: fallbackRange.start,
      end: fallbackRange.end,
      trace_id: traceId,
      order: 'asc',
      limit,
      offset: 0,
    };
  } else {
    return {
      trace_id: traceId,
      order: 'asc',
      limit,
      offset: 0,
    };
  }

  return {
    start: new Date(startMs).toISOString(),
    end: new Date(endMs).toISOString(),
    trace_id: traceId,
    order: 'asc',
    limit,
    offset: 0,
  };
}

// 判断两条日志记录是否为同一条（用于在链路日志时间轴与主表格中标识当前选中日志）
export function isSameLogRecord(a: LogItem | null, b: LogItem | null): boolean {
  if (!a || !b) {
    return false;
  }
  if (a === b) {
    return true;
  }
  if (a._time !== b._time) {
    return false;
  }
  if (a.span_id && b.span_id) {
    return a.span_id === b.span_id && (a.trace_id || '') === (b.trace_id || '');
  }
  if (a.request_id && b.request_id) {
    return a.request_id === b.request_id && (a['service.name'] || '') === (b['service.name'] || '');
  }
  return (a['service.name'] || '') === (b['service.name'] || '') && a._msg === b._msg;
}

export interface LogFieldEntry {
  key: string;
  value: unknown;
  displayValue: string;
  copyValue: string;
  category: 'canonical' | 'raw';
}

function formatFieldStrings(value: unknown): { displayValue: string; copyValue: string } {
  if (value === null) {
    return { displayValue: 'null', copyValue: 'null' };
  }
  if (typeof value === 'string') {
    return { displayValue: value, copyValue: value };
  }
  if (typeof value === 'number' || typeof value === 'boolean') {
    const str = String(value);
    return { displayValue: str, copyValue: str };
  }
  const pretty = JSON.stringify(value, null, 2);
  const compact = JSON.stringify(value);
  return {
    displayValue: compact.length <= 160 ? compact : pretty,
    copyValue: pretty,
  };
}

// 提取日志的全部规范字段与原始扩展字段，供“全部字段”标签页展示与检索
export function extractAllFields(item: LogItem): LogFieldEntry[] {
  const entries: LogFieldEntry[] = [];
  const seen = new Set<string>();
  const record = item as unknown as Record<string, unknown>;
  const { request, response } = extractHttpSnapshots(item);

  for (const key of CANONICAL_FIELD_ORDER) {
    let val: unknown;
    if (key === 'http.request') {
      val = request ?? undefined;
    } else if (key === 'http.response') {
      val = response ?? undefined;
    } else {
      val = record[key];
    }

    if (val === undefined || val === '') {
      continue;
    }

    const safeVal = maskSensitiveData(val, key);
    const { displayValue, copyValue } = formatFieldStrings(safeVal);
    entries.push({
      key,
      value: safeVal,
      displayValue,
      copyValue,
      category: 'canonical',
    });
    seen.add(key);
  }

  // 收集 extra 中的所有原始扩展字段（按字段名排序）
  const rawMap: Record<string, unknown> = {};
  if (isPlainObject(item.extra)) {
    for (const [k, v] of Object.entries(item.extra)) {
      if (!seen.has(k) && v !== undefined) {
        rawMap[k] = v;
      }
    }
  }
  // 兼容顶层直接附带的非规范字段
  for (const [k, v] of Object.entries(record)) {
    if (k === 'extra' || seen.has(k) || v === undefined) {
      continue;
    }
    rawMap[k] = v;
  }

  const rawKeys = Object.keys(rawMap).sort((a, b) => a.localeCompare(b));
  for (const key of rawKeys) {
    const safeVal = maskSensitiveData(rawMap[key], key);
    const { displayValue, copyValue } = formatFieldStrings(safeVal);
    entries.push({
      key,
      value: safeVal,
      displayValue,
      copyValue,
      category: 'raw',
    });
  }

  return entries;
}

// 兼容 HTTP 与 HTTPS 环境的剪贴板复制工具
export async function copyTextToClipboard(text: string): Promise<boolean> {
  try {
    if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // 忽略并尝试降级方案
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
