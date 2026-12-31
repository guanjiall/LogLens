// LogLens 后端 HTTP API 客户端封装（浏览器仅与 LogLens 后端通信，绝不直连 VictoriaLogs）

import type {
  APIErrorPayload,
  AdminAuditLogsQuery,
  AdminAuditLogsResponse,
  AdminSessionsResponse,
  AdminUsersResponse,
  AlertHistoryQuery,
  AlertHistoryResponse,
  AlertRuleMutationRequest,
  AlertRuleMutationResponse,
  AlertRulesListResponse,
  AuthResponse,
  ChangePasswordRequest,
  ChangePasswordResponse,
  CreateSavedQueryRequest,
  CreateSavedQueryResponse,
  CreateUserRequest,
  CreateUserResponse,
  DataQualityRequest,
  DataQualityResponse,
  DeleteAlertRuleResponse,
  DeleteSavedQueryResponse,
  ExportLogsRequest,
  ExportLogsResult,
  ExportTruncationReason,
  FacetsRequest,
  FacetsResponse,
  HealthResponse,
  HistogramRequest,
  HistogramResponse,
  LoginRequest,
  LogsQLRequest,
  LogsQLResponse,
  MethodRankingRequest,
  MethodRankingResponse,
  ResetPasswordRequest,
  ResetPasswordResponse,
  RevokeSessionResponse,
  RevokeUserSessionsResponse,
  SavedQueriesListResponse,
  SearchRequest,
  SearchResponse,
  StorageOverviewResponse,
  StorageWindow,
  TestAlertRuleResponse,
  ToggleAlertRuleRequest,
  TraceWaterfallResponse,
  UpdateUserStatusRequest,
  UpdateUserStatusResponse,
} from '../types/api.ts';

const CSRF_COOKIE_NAME = 'loglens_csrf';
const CSRF_HEADER_NAME = 'X-CSRF-Token';

// 全局 401 未认证回调：任意受保护接口返回 401 时触发，自动清空登录态并跳转至登录页
let unauthorizedHandler: (() => void) | null = null;

// 注册或注销全局 401 未认证回调
export function setUnauthorizedHandler(handler: (() => void) | null): void {
  unauthorizedHandler = handler;
}

// 从 Cookie 字符串读取指定键的值（兼容浏览器与 Node 单元测试环境）
export function readCookieValue(name: string, cookieSource?: string): string {
  const raw =
    cookieSource !== undefined
      ? cookieSource
      : typeof document !== 'undefined' && typeof document.cookie === 'string'
        ? document.cookie
        : '';
  if (!raw) {
    return '';
  }
  const prefix = `${name}=`;
  for (const part of raw.split(';')) {
    const trimmed = part.trim();
    if (trimmed.startsWith(prefix)) {
      return decodeURIComponent(trimmed.slice(prefix.length));
    }
  }
  return '';
}

// 统一封装后端 HTTP 接口错误，便于界面按状态码展示明确提示
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly detail: string;

  constructor(status: number, code: string, detail: string) {
    super(formatUserFriendlyError(status, code, detail));
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.detail = detail;
  }
}

// 根据 HTTP 状态码与后端错误码生成清晰的中文诊断文案
export function formatUserFriendlyError(status: number, code: string, detail: string): string {
  if (status === 401 && code === 'invalid_credentials') {
    return detail || '用户名或密码错误';
  }
  const suffix = detail ? `（${detail}）` : '';
  switch (status) {
    case 400:
      return `请求参数无效${suffix}`;
    case 401:
      return detail || '登录状态已失效，请重新登录';
    case 403:
      return `无权执行该操作${suffix}`;
    case 404:
      return `目标资源不存在${suffix}`;
    case 409:
      return `操作冲突${suffix}`;
    case 413:
      return detail || '导出结果超过大小上限，请缩小时间范围或补充筛选条件后重试';
    case 429:
      return code === 'rate_limited'
        ? detail || '登录尝试过于频繁，请稍后再试'
        : `查询并发已达上限，请稍后重试${suffix}`;
    case 503:
      return `VictoriaLogs 服务当前不可用，请检查后端连接状态${suffix}`;
    case 504:
      return `日志查询超时，请缩小时间范围或补充筛选条件后重试${suffix}`;
    default:
      if (status >= 500) {
        return `后端服务内部错误（HTTP ${status}${code ? ` / ${code}` : ''}）${suffix}`;
      }
      return `请求失败（HTTP ${status}）${suffix}`;
  }
}

// 判断是否为取消请求导致的异常
export function isAbortError(err: unknown): boolean {
  return err instanceof DOMException && err.name === 'AbortError';
}

// 解析错误响应体并抛出 ApiError；当受保护接口返回 401 时触发全局未认证回调
async function parseErrorResponse(res: Response, triggerUnauthorized: boolean): Promise<never> {
  let code = '';
  let detail = '';
  try {
    const body = (await res.json()) as Partial<APIErrorPayload>;
    if (typeof body.code === 'string') {
      code = body.code;
    }
    if (typeof body.error === 'string') {
      detail = body.error;
    }
  } catch {
    // 响应体非 JSON 时回退到状态文本
    detail = res.statusText || '';
  }

  if (res.status === 401 && triggerUnauthorized && unauthorizedHandler) {
    unauthorizedHandler();
  }
  throw new ApiError(res.status, code, detail);
}

// 构造写请求头，自动从 Cookie 读取并附加 CSRF 双重提交令牌
function buildWriteHeaders(cookieSource?: string): Record<string, string> {
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
    Accept: 'application/json',
  };
  const csrfToken = readCookieValue(CSRF_COOKIE_NAME, cookieSource);
  if (csrfToken) {
    headers[CSRF_HEADER_NAME] = csrfToken;
  }
  return headers;
}

// 发送带 JSON 响应的通用请求；写请求自动携带 X-CSRF-Token 双重提交令牌
async function requestJSON<TRes>(
  method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE',
  path: string,
  payload?: unknown,
  signal?: AbortSignal,
  triggerUnauthorized = true,
): Promise<TRes> {
  const isWrite = method !== 'GET';
  const headers: Record<string, string> = isWrite
    ? buildWriteHeaders()
    : { Accept: 'application/json' };

  const init: RequestInit = {
    method,
    credentials: 'same-origin',
    headers,
    signal,
  };
  if (isWrite && payload !== undefined) {
    init.body = JSON.stringify(payload);
  }

  const res = await fetch(path, init);
  if (!res.ok) {
    return parseErrorResponse(res, triggerUnauthorized);
  }
  return (await res.json()) as TRes;
}

// 发送 JSON POST 请求到 LogLens 后端接口
async function postJSON<TReq, TRes>(
  path: string,
  payload: TReq,
  signal?: AbortSignal,
  triggerUnauthorized = true,
): Promise<TRes> {
  return requestJSON<TRes>('POST', path, payload, signal, triggerUnauthorized);
}

// 查询后端健康状态与运行环境（GET /api/health，公开接口）
export async function fetchHealth(signal?: AbortSignal): Promise<HealthResponse> {
  const res = await fetch('/api/health', {
    method: 'GET',
    credentials: 'same-origin',
    headers: { Accept: 'application/json' },
    signal,
  });
  if (!res.ok) {
    return parseErrorResponse(res, false);
  }
  return (await res.json()) as HealthResponse;
}

// 查询当前已认证会话用户信息（GET /api/auth/me）
export async function fetchCurrentUser(signal?: AbortSignal): Promise<AuthResponse> {
  const res = await fetch('/api/auth/me', {
    method: 'GET',
    credentials: 'same-origin',
    headers: { Accept: 'application/json' },
    signal,
  });
  if (!res.ok) {
    return parseErrorResponse(res, true);
  }
  return (await res.json()) as AuthResponse;
}

// 提交用户名密码登录（POST /api/auth/login）；登录接口 401 表示凭据错误，不触发全局跳出回调
export function loginWithCredentials(
  payload: LoginRequest,
  signal?: AbortSignal,
): Promise<AuthResponse> {
  return postJSON<LoginRequest, AuthResponse>('/api/auth/login', payload, signal, false);
}

// 注销当前登录会话（POST /api/auth/logout）
export async function logoutSession(signal?: AbortSignal): Promise<void> {
  const res = await fetch('/api/auth/logout', {
    method: 'POST',
    credentials: 'same-origin',
    headers: buildWriteHeaders(),
    signal,
  });
  if (!res.ok && res.status !== 401) {
    return parseErrorResponse(res, false);
  }
}

// 查询联动分面下拉候选项（POST /api/search/facets）
export function fetchFacets(
  payload: FacetsRequest,
  signal?: AbortSignal,
): Promise<FacetsResponse> {
  return postJSON<FacetsRequest, FacetsResponse>('/api/search/facets', payload, signal);
}

// 查询概览指标与按严重级别堆叠的时间分布直方图（POST /api/search/histogram）
export function fetchHistogram(
  payload: HistogramRequest,
  signal?: AbortSignal,
): Promise<HistogramResponse> {
  return postJSON<HistogramRequest, HistogramResponse>('/api/search/histogram', payload, signal);
}

// 查询方法错误排行（POST /api/methods/ranking）
export function fetchMethodRanking(
  payload: MethodRankingRequest,
  signal?: AbortSignal,
): Promise<MethodRankingResponse> {
  return postJSON<MethodRankingRequest, MethodRankingResponse>(
    '/api/methods/ranking',
    payload,
    signal,
  );
}

// 查询采集健康与数据质量指标（POST /api/analytics/data-quality）
export function fetchDataQuality(
  payload: DataQualityRequest,
  signal?: AbortSignal,
): Promise<DataQualityResponse> {
  return postJSON<DataQualityRequest, DataQualityResponse>(
    '/api/analytics/data-quality',
    payload,
    signal,
  );
}

// 查询日志列表（POST /api/search）
export function fetchLogs(
  payload: SearchRequest,
  signal?: AbortSignal,
): Promise<SearchResponse> {
  return postJSON<SearchRequest, SearchResponse>('/api/search', payload, signal);
}

// 获取由后端安全构造器生成的标准 LogsQL 查询语句（POST /api/search/logsql）
export function fetchSafeLogsQL(
  payload: LogsQLRequest,
  signal?: AbortSignal,
): Promise<LogsQLResponse> {
  return postJSON<LogsQLRequest, LogsQLResponse>('/api/search/logsql', payload, signal);
}

// 导出当前筛选条件对应的脱敏日志（POST /api/search/export），自动携带 CSRF 令牌并解析截断响应头
export async function exportLogs(
  payload: ExportLogsRequest,
  signal?: AbortSignal,
): Promise<ExportLogsResult> {
  const headers = buildWriteHeaders();
  headers.Accept = payload.format === 'csv' ? 'text/csv, application/json' : 'application/json';

  const res = await fetch('/api/search/export', {
    method: 'POST',
    credentials: 'same-origin',
    headers,
    body: JSON.stringify(payload),
    signal,
  });

  if (!res.ok) {
    return parseErrorResponse(res, true);
  }

  const blob = await res.blob();
  const contentDisposition = res.headers.get('Content-Disposition');
  const parsedFilename = extractFilenameFromHeader(contentDisposition, payload.format);
  const rowCount = parseNonNegativeHeaderInt(res.headers.get('X-LogLens-Export-Row-Count'));
  const exportLimit = parseNonNegativeHeaderInt(res.headers.get('X-LogLens-Export-Limit'));
  const maxBytes = parseNonNegativeHeaderInt(res.headers.get('X-LogLens-Export-Max-Bytes'));
  const truncated = (res.headers.get('X-LogLens-Truncated') || '').toLowerCase() === 'true';
  const rawReason = (res.headers.get('X-LogLens-Truncation-Reason') || '').trim();
  const truncationReason: ExportTruncationReason =
    rawReason === 'row_limit' || rawReason === 'byte_limit' || rawReason === 'row_and_byte_limit'
      ? rawReason
      : '';

  return {
    blob,
    filename: parsedFilename,
    format: payload.format,
    rowCount,
    exportLimit,
    maxBytes,
    truncated,
    truncationReason,
  };
}

function parseNonNegativeHeaderInt(raw: string | null): number {
  if (!raw) {
    return 0;
  }
  const n = Number.parseInt(raw.trim(), 10);
  return Number.isFinite(n) && n > 0 ? n : 0;
}

function extractFilenameFromHeader(header: string | null, format: ExportLogsRequest['format']): string {
  if (header) {
    const match = /filename="?([^";\r\n]+)"?/i.exec(header);
    if (match?.[1]) {
      return match[1].trim();
    }
  }
  const now = new Date();
  const pad = (v: number) => String(v).padStart(2, '0');
  const stamp = `${now.getUTCFullYear()}${pad(now.getUTCMonth() + 1)}${pad(now.getUTCDate())}-${pad(now.getUTCHours())}${pad(now.getUTCMinutes())}${pad(now.getUTCSeconds())}`;
  return `loglens-export-${stamp}.${format}`;
}

// 修改当前登录用户密码（POST /api/auth/change-password）
export function changeOwnPassword(
  payload: ChangePasswordRequest,
  signal?: AbortSignal,
): Promise<ChangePasswordResponse> {
  return requestJSON<ChangePasswordResponse>('POST', '/api/auth/change-password', payload, signal);
}

// 管理员获取用户列表（GET /api/admin/users）
export function fetchAdminUsers(signal?: AbortSignal): Promise<AdminUsersResponse> {
  return requestJSON<AdminUsersResponse>('GET', '/api/admin/users', undefined, signal);
}

// 管理员创建新用户（POST /api/admin/users）
export function createAdminUser(
  payload: CreateUserRequest,
  signal?: AbortSignal,
): Promise<CreateUserResponse> {
  return requestJSON<CreateUserResponse>('POST', '/api/admin/users', payload, signal);
}

// 管理员启用或禁用用户（PATCH /api/admin/users/{id}/status）
export function updateAdminUserStatus(
  userId: number,
  payload: UpdateUserStatusRequest,
  signal?: AbortSignal,
): Promise<UpdateUserStatusResponse> {
  return requestJSON<UpdateUserStatusResponse>(
    'PATCH',
    `/api/admin/users/${userId}/status`,
    payload,
    signal,
  );
}

// 管理员重置他人密码并使对方会话失效（POST /api/admin/users/{id}/reset-password）
export function resetAdminUserPassword(
  userId: number,
  payload: ResetPasswordRequest,
  signal?: AbortSignal,
): Promise<ResetPasswordResponse> {
  return requestJSON<ResetPasswordResponse>(
    'POST',
    `/api/admin/users/${userId}/reset-password`,
    payload,
    signal,
  );
}

// 管理员获取所有在线会话列表（GET /api/admin/sessions）
export function fetchAdminSessions(signal?: AbortSignal): Promise<AdminSessionsResponse> {
  return requestJSON<AdminSessionsResponse>('GET', '/api/admin/sessions', undefined, signal);
}

// 管理员强制指定会话下线（DELETE /api/admin/sessions/{id}）
export function revokeAdminSession(
  sessionId: number,
  signal?: AbortSignal,
): Promise<RevokeSessionResponse> {
  return requestJSON<RevokeSessionResponse>(
    'DELETE',
    `/api/admin/sessions/${sessionId}`,
    undefined,
    signal,
  );
}

// 管理员强制指定用户的全部会话下线（DELETE /api/admin/users/{id}/sessions）
export function revokeAdminUserSessions(
  userId: number,
  signal?: AbortSignal,
): Promise<RevokeUserSessionsResponse> {
  return requestJSON<RevokeUserSessionsResponse>(
    'DELETE',
    `/api/admin/users/${userId}/sessions`,
    undefined,
    signal,
  );
}

// 管理员分页查询已脱敏的审计日志（GET /api/admin/audit-logs，仅 admin 可访问）
export function fetchAdminAuditLogs(
  query: AdminAuditLogsQuery = {},
  signal?: AbortSignal,
): Promise<AdminAuditLogsResponse> {
  const params = new URLSearchParams();
  if (query.actor && query.actor.trim()) {
    params.set('actor', query.actor.trim());
  }
  if (query.action && query.action.trim()) {
    params.set('action', query.action.trim());
  }
  if (query.start && query.start.trim()) {
    params.set('start', query.start.trim());
  }
  if (query.end && query.end.trim()) {
    params.set('end', query.end.trim());
  }
  if (typeof query.page === 'number' && Number.isFinite(query.page) && query.page > 0) {
    params.set('page', String(Math.floor(query.page)));
  }
  if (
    typeof query.page_size === 'number' &&
    Number.isFinite(query.page_size) &&
    query.page_size > 0
  ) {
    params.set('page_size', String(Math.floor(query.page_size)));
  }
  if (typeof query.limit === 'number' && Number.isFinite(query.limit) && query.limit > 0) {
    params.set('limit', String(Math.floor(query.limit)));
  }
  if (typeof query.offset === 'number' && Number.isFinite(query.offset) && query.offset >= 0) {
    params.set('offset', String(Math.floor(query.offset)));
  }
  const qs = params.toString();
  const path = qs ? `/api/admin/audit-logs?${qs}` : '/api/admin/audit-logs';
  return requestJSON<AdminAuditLogsResponse>('GET', path, undefined, signal);
}

// 获取当前认证用户的已保存查询列表（GET /api/saved-queries）
export function fetchSavedQueries(signal?: AbortSignal): Promise<SavedQueriesListResponse> {
  return requestJSON<SavedQueriesListResponse>('GET', '/api/saved-queries', undefined, signal);
}

// 保存当前筛选条件为个人查询（POST /api/saved-queries）
export function createSavedQuery(
  payload: CreateSavedQueryRequest,
  signal?: AbortSignal,
): Promise<CreateSavedQueryResponse> {
  return requestJSON<CreateSavedQueryResponse>('POST', '/api/saved-queries', payload, signal);
}

// 删除当前认证用户的指定已保存查询（DELETE /api/saved-queries/{id}）
export function deleteSavedQuery(
  id: number,
  signal?: AbortSignal,
): Promise<DeleteSavedQueryResponse> {
  return requestJSON<DeleteSavedQueryResponse>(
    'DELETE',
    `/api/saved-queries/${id}`,
    undefined,
    signal,
  );
}

// 获取告警规则列表（GET /api/alerts/rules；viewer 与 admin 均可访问，viewer 仅返回脱敏后的 webhook_url）
export function fetchAlertRules(signal?: AbortSignal): Promise<AlertRulesListResponse> {
  return requestJSON<AlertRulesListResponse>('GET', '/api/alerts/rules', undefined, signal);
}

// 管理员新建告警规则（POST /api/alerts/rules）
export function createAlertRule(
  payload: AlertRuleMutationRequest,
  signal?: AbortSignal,
): Promise<AlertRuleMutationResponse> {
  return requestJSON<AlertRuleMutationResponse>('POST', '/api/alerts/rules', payload, signal);
}

// 管理员更新告警规则（PUT /api/alerts/rules/{id}）
export function updateAlertRule(
  id: number,
  payload: AlertRuleMutationRequest,
  signal?: AbortSignal,
): Promise<AlertRuleMutationResponse> {
  return requestJSON<AlertRuleMutationResponse>('PUT', `/api/alerts/rules/${id}`, payload, signal);
}

// 管理员删除告警规则（DELETE /api/alerts/rules/{id}）
export function deleteAlertRule(
  id: number,
  signal?: AbortSignal,
): Promise<DeleteAlertRuleResponse> {
  return requestJSON<DeleteAlertRuleResponse>(
    'DELETE',
    `/api/alerts/rules/${id}`,
    undefined,
    signal,
  );
}

// 管理员切换告警规则启用状态（POST /api/alerts/rules/{id}/toggle）
export function toggleAlertRule(
  id: number,
  payload: ToggleAlertRuleRequest,
  signal?: AbortSignal,
): Promise<AlertRuleMutationResponse> {
  return requestJSON<AlertRuleMutationResponse>(
    'POST',
    `/api/alerts/rules/${id}/toggle`,
    payload,
    signal,
  );
}

// 管理员发送告警规则测试 Webhook（POST /api/alerts/rules/{id}/test）
export function testAlertRule(
  id: number,
  signal?: AbortSignal,
): Promise<TestAlertRuleResponse> {
  return requestJSON<TestAlertRuleResponse>('POST', `/api/alerts/rules/${id}/test`, {}, signal);
}

// 分页查询告警历史记录（GET /api/alerts/history；viewer 与 admin 均可访问）
export function fetchAlertHistory(
  query: AlertHistoryQuery = {},
  signal?: AbortSignal,
): Promise<AlertHistoryResponse> {
  const params = new URLSearchParams();
  if (typeof query.rule_id === 'number' && Number.isFinite(query.rule_id) && query.rule_id > 0) {
    params.set('rule_id', String(Math.floor(query.rule_id)));
  }
  if (typeof query.page === 'number' && Number.isFinite(query.page) && query.page > 0) {
    params.set('page', String(Math.floor(query.page)));
  }
  if (
    typeof query.page_size === 'number' &&
    Number.isFinite(query.page_size) &&
    query.page_size > 0
  ) {
    params.set('page_size', String(Math.floor(query.page_size)));
  }
  if (typeof query.limit === 'number' && Number.isFinite(query.limit) && query.limit > 0) {
    params.set('limit', String(Math.floor(query.limit)));
  }
  if (typeof query.offset === 'number' && Number.isFinite(query.offset) && query.offset >= 0) {
    params.set('offset', String(Math.floor(query.offset)));
  }
  const qs = params.toString();
  const path = qs ? `/api/alerts/history?${qs}` : '/api/alerts/history';
  return requestJSON<AlertHistoryResponse>('GET', path, undefined, signal);
}

// 查询指定 trace_id 的链路瀑布图与完整性提示（GET /api/traces/{traceId}；viewer 与 admin 均可访问）
export function fetchTraceWaterfall(
  traceId: string,
  signal?: AbortSignal,
): Promise<TraceWaterfallResponse> {
  const encoded = encodeURIComponent(traceId.trim());
  return requestJSON<TraceWaterfallResponse>('GET', `/api/traces/${encoded}`, undefined, signal);
}

// 查询存储用量与保留策略只读概览（GET /api/storage/overview；viewer 与 admin 均可只读访问）
export function fetchStorageOverview(
  window: StorageWindow = '14d',
  signal?: AbortSignal,
): Promise<StorageOverviewResponse> {
  const params = new URLSearchParams();
  params.set('window', window);
  return requestJSON<StorageOverviewResponse>(
    'GET',
    `/api/storage/overview?${params.toString()}`,
    undefined,
    signal,
  );
}

